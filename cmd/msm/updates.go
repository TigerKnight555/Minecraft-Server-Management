package main

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/basepack"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/hostctl"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/modnews"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/modrinth"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mods"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/selfupdate"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/storage"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/upgrade"
)

// startMods: Mod-Verwaltung, Mod-Neuigkeiten und Basis-Modpack.
func (a *app) startMods() {
	a.loader = envOr("MSM_LOADER", "fabric")
	a.modmgr = mods.NewManager(a.modAPI, a.loader, a.modProfiles)
	a.sched.SetStagedApplier(a.modmgr)
	// Mod-Neuigkeiten (Hinzufügen/Entfernen): sammelt angewendete
	// Änderungen und meldet sie nach dem nächsten Neustart in Discord
	a.news = modnews.New(a.kvGet, a.kvSet, a.bus, func() bool { return a.mcState().Online }, a.log)
	a.modmgr.SetChangeHook(a.news.OnApply)
	// Basis-Modpack (nur mit echtem Modrinth-Client)
	if mrc, ok := a.modAPI.(*modrinth.Client); ok && a.clientPackRoot != "" {
		a.bp = basepack.New(mrc, a.modmgr, a.clientPackRoot, a.kvGet, a.kvSet,
			func(c []mods.Change) { a.news.OnApply(mods.ProfileClient, c) }, a.log)
		a.modmgr.SetPinned(func(profile, filename string) bool {
			return profile == mods.ProfileClient && a.bp.Pinned(filename)
		})
	}
	a.news.SetPendingServer(func() map[string]bool {
		out := map[string]bool{}
		for _, e := range a.modmgr.Entries(mods.ProfileServer) {
			if e.Pending == "" {
				continue
			}
			if e.ProjectID != "" {
				out[e.ProjectID] = true
			} else {
				out[e.Name] = true
			}
		}
		return out
	})
}

// startVersionWatch sucht nach neuen Minecraft-Versionen.
func (a *app) startVersionWatch() {
	ctx := a.ctx
	a.watcher = mods.NewWatcher(a.modAPI, a.modmgr, a.loader)
	if a.bp != nil {
		a.watcher.SetBasepack(a.bp.Ready)
	}
	a.watcher.SetBus(a.bus)
	if a.kvGet != nil {
		a.watcher.SetAnnounceStore(a.kvGet, a.kvSet)
	}
	go func() {
		// Erster Lauf direkt nach dem (Host-)Start: kurz auf die LIVE-Version
		// warten. Die gespeicherte Version stimmt nach einem bewussten
		// Rückschritt (Backup-Restore auf ältere Version) nicht — der Watch
		// hielte die Welt dann 24 h lang für neuer, als sie ist.
		wait := time.NewTimer(5 * time.Minute)
		defer wait.Stop()
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
	waitLive:
		for !a.mcState().Online {
			select {
			case <-ctx.Done():
				return
			case <-wait.C:
				break waitLive
			case <-tick.C:
			}
		}
		a.watcher.Run(ctx, func() string {
			if v := a.coll.MCVersion(); v != "" {
				return v
			}
			return os.Getenv("MC_VERSION")
		})
	}()
}

// startSelfUpdate: Updates von MSM selbst.
func (a *app) startSelfUpdate() {
	ctx := a.ctx
	// MSM-Selbst-Update (Entscheidung #15): Checker fragt GitHub nach dem
	// neuesten Release-Tag; der Klick geht als Signaldatei an den Host-Helfer
	a.updater = selfupdate.New(envOr("MSM_UPDATE_REPO", "TigerKnight555/Minecraft-Server-Management"),
		os.Getenv("MSM_GITHUB_TOKEN"), version, hostctl.NewSignaler(a.signalDir))
	if sq, ok := a.store.(*storage.SQLite); ok {
		// neben der Datenbank: der Host-Helfer sucht die Kopie dort
		dbCopy := filepath.Join(filepath.Dir(envOr("MSM_DB_PATH", "/data/msm.db")), "update-backup.db")
		a.updater.Backup = func(ctx context.Context) error { return sq.CopyTo(ctx, dbCopy) }
	}
	go a.updater.Report(ctx, a.bus, a.kvGet, a.kvSet)
	go a.updater.Run(ctx)
	// Versionswechsel nur ins Log — Dashboard-Interna gehören nicht in den
	// Spieler-Channel (Erfolg sieht der Admin an der Versionsanzeige im Tab)
	if prev := a.kvGet("msm.version"); prev != "" && prev != version {
		a.log.Info("msm aktualisiert", "von", prev, "auf", version)
	}
	a.kvSet("msm.version", version)
}

// setupUpgrade: Minecraft-Update per Klick.
func (a *app) setupUpgrade() {
	ctx := a.ctx
	// Ein-Klick-MC-Upgrade: MSM orchestriert, der Host-Helfer erledigt den
	// privilegierten Schritt (MC_VERSION setzen + Container neu erstellen)
	if bd, ok := a.docker.(backup.Docker); ok {
		bkRunner := backup.New(bd, a.coll, envOr("MSM_BACKUP_CONTAINER", "mc-backup"), a.log)
		bkRunner.Self = a.selfBackup
		bkRunner.Second = a.second
		upgradeSignal := hostctl.NewSignaler(a.signalDir)
		a.upgrader = upgrade.New(a.rcon, a.controller, a.coll, a.mcState, bkRunner, a.modmgr,
			a.watcher, upgradeSignal, a.bus, a.mcName, a.log)
		// Rückmeldung des Host-Helfers: gescheiterter Container-Neubau
		a.upgrader.HostFailure = upgradeSignal.UpgradeFailure
		// Java-Hinweis: Zielversion verlangt Java N, Image liefert Java M —
		// das Start-Event nennt den Wechsel; das neue Image holt der
		// Host-Watcher beim Sprung (docker compose pull mc-fabric).
		if insp, ok := a.docker.(upgrade.Inspector); ok {
			a.upgrader.JavaProbe = upgrade.NewImageJavaProbe(insp, a.coll, a.mcName)
			// Watchdog: Absturzschleife früh erkennen statt 25 min zu warten
			a.upgrader.Inspect = func(ctx context.Context) (collector.ContainerDetail, error) {
				return insp.InspectContainer(ctx, upgrade.ResolveID(a.coll, a.mcName))
			}
		}
		// Watchdog-Diagnose: Ursache aus dem Container-Log lesen
		if lt, ok := a.docker.(interface {
			TailLogs(context.Context, string, int) (string, error)
		}); ok {
			a.upgrader.TailLogs = func(ctx context.Context, lines int) (string, error) {
				return lt.TailLogs(ctx, upgrade.ResolveID(a.coll, a.mcName), lines)
			}
			// gleiche Diagnose für den Rückfall nach gescheitertem Einspielen
			a.sched.SetStartDiagnosis(func(ctx context.Context) string {
				logs, err := lt.TailLogs(ctx, upgrade.ResolveID(a.coll, a.mcName), 400)
				if err != nil {
					return ""
				}
				return upgrade.Diagnose(logs)
			})
		}
		// Rückfall auf die alte Version, wenn der Sprung scheitert und die
		// Welt nachweislich unangetastet ist (Learning 19)
		a.upgrader.ModRollback = a.modmgr.RollbackLabel
		a.upgrader.ModSeal = a.modmgr.SealLabel
		if a.bp != nil {
			a.upgrader.BasepackReady = a.bp.Ready
			a.upgrader.BasepackSwitch = a.bp.SwitchMC
			a.upgrader.Pinned = func(profile, filename string) bool {
				return profile == mods.ProfileClient && a.bp.Pinned(filename)
			}
		}
		// Routinen und Versionssprung schließen sich gegenseitig aus
		a.upgrader.RoutineBusy = a.sched.Busy
		a.sched.SetUpgradeCheck(a.upgrader.Active)
		a.upgrader.PendingChanges = func() bool {
			return a.modmgr.HasStaged(mods.ProfileServer) || a.modmgr.HasStaged(mods.ProfileClient)
		}
		// nach dem Sprung Versions-Watch + Mod-Inventar sofort auffrischen —
		// sonst zeigt die Kachel bis zum Tageslauf „Update verfügbar" für die
		// gerade installierte Version (WSL-Test 2026-11-09)
		a.upgrader.OnSuccess = func(_ context.Context, version string) {
			go func() {
				rctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
				defer cancel()
				for _, p := range a.modmgr.Profiles() {
					a.modmgr.CheckUpdates(rctx, p.Name, version)
				}
				// Ziel erreicht — gewählte Zielversion verfällt, ab jetzt
				// wieder die neueste prüfen
				if _, err := a.watcher.Choose(rctx, version, ""); err != nil {
					a.log.Warn("versions-watch nach update fehlgeschlagen", "err", err)
				}
			}()
		}
	}
}
