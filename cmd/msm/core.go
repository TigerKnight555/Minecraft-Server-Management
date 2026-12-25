package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mcsettings"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mock"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/modpack"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/notify"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/scheduler"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/settings"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/storage"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/upgrade"
)

// startCore: Sammler, Event-Bus, Einstellungen, Discord und Routinen.
func (a *app) startCore() error {
	ctx := a.ctx
	a.coll = collector.New(collector.Config{
		MCContainerName: a.mcName,
	}, a.docker, a.mc, a.host, a.wan, a.store, a.log)
	go a.coll.Run(ctx)

	// Event-Bus + Notifier (Phase 4.1). Der Notifier läuft immer und liest
	// die Webhooks über den Einstellungen-Store — Änderungen im Dashboard
	// wirken sofort, ohne konfigurierten Webhook verpufft die Zustellung.
	a.bus = events.New()
	if _, err := notify.ParseWebhooks(os.Getenv("MSM_DISCORD_WEBHOOKS"), os.Getenv("MSM_DISCORD_WEBHOOK_URL")); err != nil {
		return fmt.Errorf("discord webhook config invalid: %w", err)
	}

	// kleiner persistenter Key/Value-Store (app_state): überlebt Reboots,
	// genutzt für Ankündigungs-Marken und das reboot.notify-Flag
	if sq, ok := a.store.(*storage.SQLite); ok {
		a.kvGet = func(key string) string { v, _ := sq.GetAppState(ctx, key); return v }
		a.kvSet = func(key, value string) { sq.SetAppState(ctx, key, value) }
	}

	// Einstellungen-Store: Dashboard-Werte (SQLite) gewinnen gegen die .env.
	// Im Mock-Modus genügt eine In-Memory-Map.
	if a.kvGet == nil {
		mem := map[string]string{}
		var memMu sync.Mutex
		a.kvGet = func(key string) string { memMu.Lock(); defer memMu.Unlock(); return mem[key] }
		a.kvSet = func(key, value string) { memMu.Lock(); defer memMu.Unlock(); mem[key] = value }
	}
	a.cfg = settings.New(a.kvGet, a.kvSet)

	// zuletzt gesehene MC-Version überlebt Neustarts — MC_VERSION in der
	// MSM-Umgebung ist nach einem Ein-Klick-Update veraltet
	a.coll.SetVersionStore(
		func() string { return a.kvGet("mc.version") },
		func(v string) { a.kvSet("mc.version", v) })

	a.notifier = notify.NewDiscord(a.cfg.DiscordHooks, a.log)
	a.notifier.RouteFor = a.cfg.RouteFor
	{
		ch, _ := a.bus.Subscribe(64)
		go a.notifier.Run(ctx, ch)
	}
	a.log.Info("discord notifier running", "webhooks", len(a.cfg.DiscordHooks()))

	a.sched = scheduler.New(a.admin.(scheduler.RoutineStore), a.rcon, a.controller, a.coll, a.log)
	a.sched.SetBus(a.bus)
	a.sched.SetStateStore(a.kvSet)
	a.sched.SetStateReader(a.kvGet)
	a.sched.SetMCStatus(a.mcState)
	return nil
}

// startBackup: Backup, zweites Ziel und Wiederherstellen einzelner Dateien.
func (a *app) startBackup() {
	ctx := a.ctx
	// Backup (Phase 4.3): restic läuft als vordefinierter, gestoppter
	// Compose-Service — MSM startet ihn nur (Socket-Proxy erlaubt kein
	// create/exec) und überwacht den Exit-Code. Stop/Start des MC-Servers
	// rund ums Backup übernimmt die Scheduler-Kette.
	a.selfBackup = &backup.Self{Get: a.kvGet, Set: a.kvSet, Bus: a.bus, Log: a.log}
	if sq, ok := a.store.(*storage.SQLite); ok {
		// Compose hängt das Volume in mc-backup unter /msm/data ein
		a.selfBackup.Dir = filepath.Join(filepath.Dir(envOr("MSM_DB_PATH", "/data/msm.db")), "backup")
		a.selfBackup.Copy = sq.CopyTo
	}
	if bd, ok := a.docker.(backup.Docker); ok {
		runner := backup.New(bd, a.coll, envOr("MSM_BACKUP_CONTAINER", "mc-backup"), a.log)
		runner.Self = a.selfBackup
		a.second = backup.NewSecond(bd, a.coll, "mc-backup2", a.log)
		a.second.Get, a.second.Set, a.second.Bus = a.kvGet, a.kvSet, a.bus
		a.second.Resume(ctx)
		runner.Second = a.second
		a.sched.SetBackupRunner(runner)
		if sq, ok := a.store.(backup.FreshnessStore); ok {
			go backup.WatchFreshness(ctx, sq, a.bus, 26*time.Hour, a.log)
		}
		// Einzeldatei-Restore (Phase 4.4): Job-Skript-Übergabe an mc-restore
		jobDir := envOr("MSM_RESTORE_JOB_DIR", "/job")
		if a.mock {
			jobDir = filepath.Join(os.TempDir(), "msm-mock")
		}
		a.restore = backup.NewRestore(bd, a.coll, envOr("MSM_RESTORE_CONTAINER", "mc-restore"), jobDir, a.log)
		a.restore.AddSecond(backup.SecondRestoreContainer, a.second)
	}
}

// openGameData: Serverdaten von Minecraft und daraus die Loader-Version.
func (a *app) openGameData() error {
	ctx := a.ctx
	// Spielerliste fürs Restore-Dropdown: MC-Datenverzeichnis read-only
	a.mcDataDir = envOr("MSM_MC_DATA_DIR", "/mc/data")
	if a.mock {
		dir, err := mock.CreateFakeWorld(filepath.Join(os.TempDir(), "msm-mock"))
		if err != nil {
			return fmt.Errorf("mock world failed: %w", err)
		}
		a.mcDataDir = dir
		a.rcon.(*mock.RCON).DataDir = dir
	}
	loaderWatch := &modpack.LoaderWatch{DataDir: a.mcDataDir, Get: a.kvGet, Set: a.kvSet, Log: a.log,
		Audit: func(action, detail string) error { return a.admin.Audit(ctx, action, detail) }}
	a.coll.SetLoader(loaderWatch.Current)
	return nil
}

// startRestoreTest prüft monatlich, ob sich ein Backup zurückspielen lässt;
// Meldungen gehen nur an den Admin-Webhook.
func (a *app) startRestoreTest() {
	ctx := a.ctx
	if a.restore != nil {
		a.restoreTest = &backup.Tester{
			Restore: a.restore, Bus: a.bus, Log: a.log, Get: a.kvGet, Set: a.kvSet,
			Enabled: a.cfg.RestoreTest,
			Busy: func() bool {
				return a.sched.Busy() != "" || a.upgradeActive() || a.maintActive()
			},
			Players: func() int { return a.mcState().PlayersOnline },
		}
		if sq, ok := a.store.(*storage.SQLite); ok {
			a.restoreTest.LastBackup = func(ctx context.Context) (time.Time, bool, error) {
				return sq.LastOKRunForKind(ctx, "backup")
			}
		}
		go a.restoreTest.Run(ctx)
	}
}

// startWorld: Welt zurücksetzen und Server-Einstellungen.
func (a *app) startWorld() {
	ctx := a.ctx
	if bd, ok := a.docker.(backup.Docker); ok && a.restore != nil {
		a.world = &backup.World{
			Restore: a.restore, Bus: a.bus, Log: a.log, Get: a.kvGet, Set: a.kvSet,
			Reserve: a.sched.Reserve, SetDown: a.sched.SetExpectedDown,
			MC: a.mcState, DataDir: a.mcDataDir,
			Inspect: func(ctx context.Context) (collector.ContainerDetail, error) {
				return bd.InspectContainer(ctx, upgrade.ResolveID(a.coll, a.mcName))
			},
			Start: func(ctx context.Context) error {
				return a.controller.StartContainer(ctx, upgrade.ResolveID(a.coll, a.mcName))
			},
			Stop: func(ctx context.Context) error {
				return a.controller.StopContainer(ctx, upgrade.ResolveID(a.coll, a.mcName))
			},
			Exec: func(ctx context.Context, cmd string) error {
				_, err := a.rconExec(ctx, cmd)
				return err
			},
			WarnMinutes: 5, WarnStep: time.Minute, PollStep: 5 * time.Second, OnlineTimeout: 20 * time.Minute,
		}
		go a.world.Resume(ctx)
		a.serverSettings = &mcsettings.Service{World: a.world, Exec: a.rconExec, Bus: a.bus, Log: a.log, Get: a.kvGet, Set: a.kvSet,
			Failed: func(reason string) {
				if err := a.admin.Audit(context.WithoutCancel(ctx), storage.ActionServerPropsFailed, reason); err != nil {
					a.log.Error("audit write failed", "err", err)
				}
			}}
		go a.serverSettings.Resume(ctx)
		go a.serverSettings.Watch(ctx)
	}
}
