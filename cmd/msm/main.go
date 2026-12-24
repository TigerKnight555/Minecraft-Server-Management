// MSM — Minecraft Server Management dashboard.
//
// Phase 1 (Sichtbarkeit) + Phase 2 (Kontrolle): Dashboard, Log-Streaming,
// RCON-Konsole, Container-Aktionen, Routinen-Scheduler, Login.
// Konfiguration via Flags und Environment:
//
//	MSM_ADDR                listen address              (default :8080)
//	MSM_DOCKER_HOST         socket proxy base URL       (default http://socket-proxy:2375)
//	MSM_DB_PATH             sqlite file                 (default /data/msm.db)
//	MSM_QUERY_ADDR          minecraft query host:port   (default mc-fabric:25565)
//	MSM_RCON_ADDR           minecraft rcon host:port    (default mc-fabric:25575)
//	MSM_RCON_PASSWORD       rcon password               (no default; rcon disabled without it)
//	MSM_HOST_PROC           mounted host /proc          (default /host/proc)
//	MSM_NAS_PATH            NAS mountpoint to check     (empty disables the check)
//	MSM_PING_TARGETS        comma separated             (default 1.1.1.1,9.9.9.9)
//	MSM_ADMIN_PASSWORD_HASH argon2id hash for login     (empty = kein Login! nur dev)
//	MSM_MANAGED_CONTAINERS  comma separated allowlist for start/stop/restart
//	MSM_BACKUP_CONTAINER    pre-created restic compose service  (default mc-backup)
//	MSM_RESTORE_CONTAINER   pre-created restore compose service (default mc-restore)
//	MSM_RESTORE_JOB_DIR     shared job dir for restore scripts  (default /job)
//	MSM_MC_DATA_DIR         read-only MC data mount: player list, GC log logs/gc.log (default /mc/data)
//	MSM_HOST_SIGNAL_DIR     shared dir for host watcher signal files (default /host-signal)
//	MSM_DISCORD_WEBHOOK_URL one Discord webhook, receives every event
//	MSM_DISCORD_WEBHOOKS    JSON list with per-webhook event filters, wins over
//	                        the single URL: [{"name":"admin","url":"https://...",
//	                        "events":["routine.","mods.","version."]}]
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	// Zeitzonendaten einbetten: TZ=Europe/Berlin funktioniert damit auch im
	// distroless-Image ohne /usr/share/zoneinfo — Cron-Zeiten, Warte-Fristen
	// und Wartungsfenster rechnen sonst in UTC (Learning 12)
	_ "time/tzdata"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/api"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/auth"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/basepack"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/dockerclient"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/dropbox"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/hostctl"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/hostmetrics"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/jvmstats"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/maintenance"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mcquery"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mcrcon"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mcsettings"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mcstatus"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mock"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/modnews"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/modpack"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/modrinth"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mods"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/netcheck"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/notify"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/packpub"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/players"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/scheduler"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/selfupdate"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/settings"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/storage"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/upgrade"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/watchers"
	"github.com/TigerKnight555/Minecraft-Server-Management/web"
)

// version wird beim Docker-Build via ldflags gesetzt (git describe --tags).
var version = "dev"

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	var (
		addr        = flag.String("addr", envOr("MSM_ADDR", ":8080"), "listen address")
		mockMode    = flag.Bool("mock", false, "run with fake data sources (no docker/minecraft needed)")
		healthcheck = flag.Bool("healthcheck", false, "probe the running instance and exit (for docker HEALTHCHECK)")
		hashPass    = flag.String("hash-password", "", "print the argon2id hash for the given password and exit")
	)
	flag.Parse()

	if *hashPass != "" {
		hash, err := auth.HashPassword(*hashPass)
		if err != nil {
			fmt.Fprintln(os.Stderr, "hash failed:", err)
			os.Exit(1)
		}
		fmt.Println(hash)
		return
	}
	if *healthcheck {
		os.Exit(runHealthcheck(*addr))
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var (
		docker      collector.DockerClient
		controller  collector.ContainerController
		mc          collector.MCStatusSource
		rcon        collector.RCONClient
		host        collector.HostMetricsSource
		wan         collector.WANChecker
		store       collector.Store
		admin       api.AdminStore
		perfHistory api.PerfHistory
		modAPI      mods.ModrinthAPI
		modProfiles []mods.Profile
		// Wurzel des Client-Pakets; leer im Mock-Modus
		clientPackRoot string
	)

	if *mockMode {
		log.Info("running in MOCK mode — all data is fake")
		md := mock.NewDocker()
		ms := mock.NewStore()
		docker, controller = md, md
		mc, rcon, host, wan = mock.NewMC(), mock.NewRCON(), mock.NewHost(), mock.NewWAN()
		store, admin, perfHistory = ms, ms, ms
		modAPI = mock.NewModrinth()
		profiles, err := mock.CreateFakeProfiles(filepath.Join(os.TempDir(), "msm-mock"))
		if err != nil {
			log.Error("mock profiles failed", "err", err)
			os.Exit(1)
		}
		modProfiles = profiles
	} else {
		dc := dockerclient.New(envOr("MSM_DOCKER_HOST", "http://socket-proxy:2375"))
		docker, controller = dc, dc
		host = hostmetrics.New(envOr("MSM_HOST_PROC", "/host/proc"), "/", os.Getenv("MSM_NAS_PATH"))
		wan = netcheck.New(strings.Split(envOr("MSM_PING_TARGETS", "1.1.1.1,9.9.9.9"), ","), envOr("MSM_HOST_PROC", "/host/proc"))

		query := mcquery.New(envOr("MSM_QUERY_ADDR", "mc-fabric:25565"))
		if pw := os.Getenv("MSM_RCON_PASSWORD"); pw != "" {
			rcon = mcrcon.New(envOr("MSM_RCON_ADDR", "mc-fabric:25575"), pw)
		} else {
			log.Warn("MSM_RCON_PASSWORD not set — rcon console and TPS disabled")
		}
		mc = mcstatus.New(query, rcon)

		dbPath := envOr("MSM_DB_PATH", "/data/msm.db")
		sq, err := storage.Open(dbPath)
		if err != nil {
			log.Error("open sqlite failed", "path", dbPath, "err", err)
			os.Exit(1)
		}
		defer sq.Close()
		store, admin, perfHistory = sq, sq, sq
		go pruneLoop(ctx, sq, log)

		modAPI = modrinth.New()
		serverMods := envOr("MSM_SERVER_MODS_DIR", "/mc/mods")
		clientPackRoot = envOr("MSM_CLIENT_PACK_DIR", "/mc/client-pack")
		modProfiles = []mods.Profile{
			{Name: "server", Dirs: map[string]string{"mods": serverMods}},
			{Name: "client", Dirs: map[string]string{
				"mods":          filepath.Join(clientPackRoot, "mods"),
				"shaderpacks":   filepath.Join(clientPackRoot, "shaderpacks"),
				"resourcepacks": filepath.Join(clientPackRoot, "resourcepacks"),
			}},
		}
	}

	coll := collector.New(collector.Config{
		MCContainerName: envOr("MSM_MC_CONTAINER", "mc-fabric"),
	}, docker, mc, host, wan, store, log)
	go coll.Run(ctx)

	// Event-Bus + Notifier (Phase 4.1). Der Notifier läuft immer und liest
	// die Webhooks über den Einstellungen-Store — Änderungen im Dashboard
	// wirken sofort, ohne konfigurierten Webhook verpufft die Zustellung.
	bus := events.New()
	if _, err := notify.ParseWebhooks(os.Getenv("MSM_DISCORD_WEBHOOKS"), os.Getenv("MSM_DISCORD_WEBHOOK_URL")); err != nil {
		log.Error("discord webhook config invalid", "err", err)
		os.Exit(1)
	}

	// kleiner persistenter Key/Value-Store (app_state): überlebt Reboots,
	// genutzt für Ankündigungs-Marken und das reboot.notify-Flag
	var kvGet func(key string) string
	var kvSet func(key, value string)
	if sq, ok := store.(*storage.SQLite); ok {
		kvGet = func(key string) string { v, _ := sq.GetAppState(ctx, key); return v }
		kvSet = func(key, value string) { sq.SetAppState(ctx, key, value) }
	}

	// Einstellungen-Store: Dashboard-Werte (SQLite) gewinnen gegen die .env.
	// Im Mock-Modus genügt eine In-Memory-Map.
	if kvGet == nil {
		mem := map[string]string{}
		var memMu sync.Mutex
		kvGet = func(key string) string { memMu.Lock(); defer memMu.Unlock(); return mem[key] }
		kvSet = func(key, value string) { memMu.Lock(); defer memMu.Unlock(); mem[key] = value }
	}
	cfg := settings.New(kvGet, kvSet)

	// zuletzt gesehene MC-Version überlebt Neustarts — MC_VERSION in der
	// MSM-Umgebung ist nach einem Ein-Klick-Update veraltet
	coll.SetVersionStore(
		func() string { return kvGet("mc.version") },
		func(v string) { kvSet("mc.version", v) })

	notifier := notify.NewDiscord(cfg.DiscordHooks, log)
	notifier.RouteFor = cfg.RouteFor
	{
		ch, _ := bus.Subscribe(64)
		go notifier.Run(ctx, ch)
	}
	log.Info("discord notifier running", "webhooks", len(cfg.DiscordHooks()))

	// ohne MSM_RCON_PASSWORD ist rcon nil: Fehler melden statt abstürzen
	rconExec := func(ctx context.Context, cmd string) (string, error) {
		if rcon == nil {
			return "", errors.New("RCON ist nicht eingerichtet (MSM_RCON_PASSWORD fehlt)")
		}
		return rcon.Exec(ctx, cmd)
	}
	sched := scheduler.New(admin.(scheduler.RoutineStore), rcon, controller, coll, log)
	sched.SetBus(bus)
	sched.SetStateStore(kvSet)
	sched.SetStateReader(kvGet)
	mcState := func() collector.MCStatus { return coll.Snapshot().MC }
	sched.SetMCStatus(mcState)

	// Backup (Phase 4.3): restic läuft als vordefinierter, gestoppter
	// Compose-Service — MSM startet ihn nur (Socket-Proxy erlaubt kein
	// create/exec) und überwacht den Exit-Code. Stop/Start des MC-Servers
	// rund ums Backup übernimmt die Scheduler-Kette.
	var restore *backup.Restore
	var second *backup.Second
	selfBackup := &backup.Self{Get: kvGet, Set: kvSet, Bus: bus, Log: log}
	if sq, ok := store.(*storage.SQLite); ok {
		// Compose hängt das Volume in mc-backup unter /msm/data ein
		selfBackup.Dir = filepath.Join(filepath.Dir(envOr("MSM_DB_PATH", "/data/msm.db")), "backup")
		selfBackup.Copy = sq.CopyTo
	}
	if bd, ok := docker.(backup.Docker); ok {
		runner := backup.New(bd, coll, envOr("MSM_BACKUP_CONTAINER", "mc-backup"), log)
		runner.Self = selfBackup
		second = backup.NewSecond(bd, coll, "mc-backup2", log)
		second.Get, second.Set, second.Bus = kvGet, kvSet, bus
		second.Resume(ctx)
		runner.Second = second
		sched.SetBackupRunner(runner)
		if sq, ok := store.(backup.FreshnessStore); ok {
			go backup.WatchFreshness(ctx, sq, bus, 26*time.Hour, log)
		}
		// Einzeldatei-Restore (Phase 4.4): Job-Skript-Übergabe an mc-restore
		jobDir := envOr("MSM_RESTORE_JOB_DIR", "/job")
		if *mockMode {
			jobDir = filepath.Join(os.TempDir(), "msm-mock")
		}
		restore = backup.NewRestore(bd, coll, envOr("MSM_RESTORE_CONTAINER", "mc-restore"), jobDir, log)
		restore.AddSecond(backup.SecondRestoreContainer, second)
	}
	// Spielerliste fürs Restore-Dropdown: MC-Datenverzeichnis read-only
	mcDataDir := envOr("MSM_MC_DATA_DIR", "/mc/data")
	if *mockMode {
		dir, err := mock.CreateFakeWorld(filepath.Join(os.TempDir(), "msm-mock"))
		if err != nil {
			log.Error("mock world failed", "err", err)
			os.Exit(1)
		}
		mcDataDir = dir
		rcon.(*mock.RCON).DataDir = dir
	}
	loaderWatch := &modpack.LoaderWatch{DataDir: mcDataDir, Get: kvGet, Set: kvSet, Log: log,
		Audit: func(action, detail string) error { return admin.Audit(ctx, action, detail) }}
	coll.SetLoader(loaderWatch.Current)

	// Host-Reboot (Phase 4.5): Signaldatei für den systemd-Watcher auf dem
	// Host (deploy/host-watcher/) + Soll-Zustand-Abgleich nach jedem Start.
	signalDir := envOr("MSM_HOST_SIGNAL_DIR", "/host-signal")
	if *mockMode {
		signalDir = filepath.Join(os.TempDir(), "msm-mock")
	}
	sched.SetRebootSignaler(hostctl.NewSignaler(signalDir))
	hostState := func() collector.HostSample { return coll.Snapshot().Host }
	mcName := envOr("MSM_MC_CONTAINER", "mc-fabric")

	// Leistung-Tab: Java-Threads über das Host-procfs, Heap/GC aus dem
	// GC-Log, Lag-Protokoll. Fester 5-s-Takt, auch ohne Zuschauer.
	var lagStore jvmstats.LagStore
	if sq, ok := store.(*storage.SQLite); ok {
		lagStore = sq
	}
	perf := jvmstats.NewMonitor(jvmstats.Config{
		ProcRoot:  envOr("MSM_HOST_PROC", "/host/proc"),
		GCLogPath: filepath.Join(mcDataDir, "logs", "gc.log"),
		MC:        func() collector.MCStatus { return coll.Snapshot().MC },
		InitPID: func(ctx context.Context) (int, error) {
			in, ok := docker.(interface {
				InspectContainer(context.Context, string) (collector.ContainerDetail, error)
			})
			if !ok {
				return 0, errors.New("Docker-Inspect nicht verfügbar")
			}
			det, err := in.InspectContainer(ctx, upgrade.ResolveID(coll, mcName))
			if err != nil {
				return 0, err
			}
			if !det.Running || det.Pid == 0 {
				return 0, errors.New("Container läuft nicht")
			}
			return det.Pid, nil
		},
	}, coll, lagStore, log)
	perfDone := make(chan struct{})
	go func() { defer close(perfDone); perf.Run(ctx) }()
	// vor sq.Close (defer, LIFO): der Monitor speichert beim Beenden noch den offenen Lag
	// stop zuerst: nach einem Absturz in main liefe der Monitor sonst weiter und
	// MSM bliebe hängen, statt sich zu beenden und neu zu starten
	defer func() { stop(); <-perfDone }()
	if ds, ok := admin.(hostctl.DesiredStore); ok {
		rec := hostctl.NewReconciler(ds, controller, coll, mcState, hostState, bus, mcName, log)
		if kvGet != nil {
			rec.SetStateStore(kvGet, kvSet)
		}
		go rec.Run(ctx)
	}

	// Wartungsfenster (Phase 4.6): stumme Alarme + Banner + Routinen-Skip
	var maint *maintenance.Manager
	if ms, ok := admin.(maintenance.Store); ok {
		maint = maintenance.New(ms, controller, coll, rcon, mcState, bus, mcName, log)
		go maint.Run(ctx)
		sched.SetMaintenanceCheck(maint.Active)
		if notifier != nil {
			notifier.Mute = maint.Active
		}
	}

	// Wächter (Phase 4.7): Crash-Reports, unerwarteter Ausfall, Internet-
	// Hysterese, Ressourcen-Schwellwerte — melden nur, greifen nie ein
	crashWatch := watchers.NewCrash(mcDataDir, bus, log)
	desiredStopped := func() bool {
		if ds, ok := admin.(hostctl.DesiredStore); ok {
			states, err := ds.ListDesiredStates(context.Background())
			if err == nil {
				for _, st := range states {
					if st.Container == mcName && st.State == "stopped" {
						return true
					}
				}
			}
		}
		return false
	}
	// NewDown startet weiter unten — er braucht den Upgrade-Orchestrator,
	// um während eines Versionssprungs zu schweigen.
	netWatch := watchers.NewNet(func() collector.WANSample { return coll.Snapshot().WAN }, bus)
	netWatch.Limits = cfg.Limits
	go netWatch.Run(ctx)
	resources := watchers.NewResource(hostState, bus)
	resources.Limits = cfg.Limits
	go resources.Run(ctx)
	if err := sched.Start(ctx); err != nil {
		log.Error("scheduler start failed", "err", err)
		os.Exit(1)
	}

	loader := envOr("MSM_LOADER", "fabric")
	modmgr := mods.NewManager(modAPI, loader, modProfiles)
	sched.SetStagedApplier(modmgr)
	// Mod-Neuigkeiten (Hinzufügen/Entfernen): sammelt angewendete
	// Änderungen und meldet sie nach dem nächsten Neustart in Discord
	news := modnews.New(kvGet, kvSet, bus, func() bool { return mcState().Online }, log)
	modmgr.SetChangeHook(news.OnApply)
	// Basis-Modpack (nur mit echtem Modrinth-Client)
	var bp *basepack.Service
	if mrc, ok := modAPI.(*modrinth.Client); ok && clientPackRoot != "" {
		bp = basepack.New(mrc, modmgr, clientPackRoot, kvGet, kvSet,
			func(c []mods.Change) { news.OnApply(mods.ProfileClient, c) }, log)
		modmgr.SetPinned(func(profile, filename string) bool {
			return profile == mods.ProfileClient && bp.Pinned(filename)
		})
	}
	news.SetPendingServer(func() map[string]bool {
		out := map[string]bool{}
		for _, e := range modmgr.Entries(mods.ProfileServer) {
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
	watcher := mods.NewWatcher(modAPI, modmgr, loader)
	if bp != nil {
		watcher.SetBasepack(bp.Ready)
	}
	watcher.SetBus(bus)
	if kvGet != nil {
		watcher.SetAnnounceStore(kvGet, kvSet)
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
		for !mcState().Online {
			select {
			case <-ctx.Done():
				return
			case <-wait.C:
				break waitLive
			case <-tick.C:
			}
		}
		watcher.Run(ctx, func() string {
			if v := coll.MCVersion(); v != "" {
				return v
			}
			return os.Getenv("MC_VERSION")
		})
	}()

	// MSM-Selbst-Update (Entscheidung #15): Checker fragt GitHub nach dem
	// neuesten Release-Tag; der Klick geht als Signaldatei an den Host-Helfer
	updater := selfupdate.New(envOr("MSM_UPDATE_REPO", "TigerKnight555/Minecraft-Server-Management"),
		os.Getenv("MSM_GITHUB_TOKEN"), version, hostctl.NewSignaler(signalDir))
	if sq, ok := store.(*storage.SQLite); ok {
		// neben der Datenbank: der Host-Helfer sucht die Kopie dort
		dbCopy := filepath.Join(filepath.Dir(envOr("MSM_DB_PATH", "/data/msm.db")), "update-backup.db")
		updater.Backup = func(ctx context.Context) error { return sq.CopyTo(ctx, dbCopy) }
	}
	go updater.Report(ctx, bus, kvGet, kvSet)
	go updater.Run(ctx)
	// Versionswechsel nur ins Log — Dashboard-Interna gehören nicht in den
	// Spieler-Channel (Erfolg sieht der Admin an der Versionsanzeige im Tab)
	if prev := kvGet("msm.version"); prev != "" && prev != version {
		log.Info("msm aktualisiert", "von", prev, "auf", version)
	}
	kvSet("msm.version", version)

	// Ein-Klick-MC-Upgrade: MSM orchestriert, der Host-Helfer erledigt den
	// privilegierten Schritt (MC_VERSION setzen + Container neu erstellen)
	var upgrader *upgrade.Orchestrator
	if bd, ok := docker.(backup.Docker); ok {
		bkRunner := backup.New(bd, coll, envOr("MSM_BACKUP_CONTAINER", "mc-backup"), log)
		bkRunner.Self = selfBackup
		bkRunner.Second = second
		upgradeSignal := hostctl.NewSignaler(signalDir)
		upgrader = upgrade.New(rcon, controller, coll, mcState, bkRunner, modmgr,
			watcher, upgradeSignal, bus, mcName, log)
		// Rückmeldung des Host-Helfers: gescheiterter Container-Neubau
		upgrader.HostFailure = upgradeSignal.UpgradeFailure
		// Java-Hinweis: Zielversion verlangt Java N, Image liefert Java M —
		// das Start-Event nennt den Wechsel; das neue Image holt der
		// Host-Watcher beim Sprung (docker compose pull mc-fabric).
		if insp, ok := docker.(upgrade.Inspector); ok {
			upgrader.JavaProbe = upgrade.NewImageJavaProbe(insp, coll, mcName)
			// Watchdog: Absturzschleife früh erkennen statt 25 min zu warten
			upgrader.Inspect = func(ctx context.Context) (collector.ContainerDetail, error) {
				return insp.InspectContainer(ctx, upgrade.ResolveID(coll, mcName))
			}
		}
		// Watchdog-Diagnose: Ursache aus dem Container-Log lesen
		if lt, ok := docker.(interface {
			TailLogs(context.Context, string, int) (string, error)
		}); ok {
			upgrader.TailLogs = func(ctx context.Context, lines int) (string, error) {
				return lt.TailLogs(ctx, upgrade.ResolveID(coll, mcName), lines)
			}
			// gleiche Diagnose für den Rückfall nach gescheitertem Einspielen
			sched.SetStartDiagnosis(func(ctx context.Context) string {
				logs, err := lt.TailLogs(ctx, upgrade.ResolveID(coll, mcName), 400)
				if err != nil {
					return ""
				}
				return upgrade.Diagnose(logs)
			})
		}
		// Rückfall auf die alte Version, wenn der Sprung scheitert und die
		// Welt nachweislich unangetastet ist (Learning 19)
		upgrader.ModRollback = modmgr.RollbackLabel
		upgrader.ModSeal = modmgr.SealLabel
		if bp != nil {
			upgrader.BasepackReady = bp.Ready
			upgrader.BasepackSwitch = bp.SwitchMC
			upgrader.Pinned = func(profile, filename string) bool {
				return profile == mods.ProfileClient && bp.Pinned(filename)
			}
		}
		// Routinen und Versionssprung schließen sich gegenseitig aus
		upgrader.RoutineBusy = sched.Busy
		sched.SetUpgradeCheck(upgrader.Active)
		upgrader.PendingChanges = func() bool {
			return modmgr.HasStaged(mods.ProfileServer) || modmgr.HasStaged(mods.ProfileClient)
		}
		// nach dem Sprung Versions-Watch + Mod-Inventar sofort auffrischen —
		// sonst zeigt die Kachel bis zum Tageslauf „Update verfügbar" für die
		// gerade installierte Version (WSL-Test 2026-11-09)
		upgrader.OnSuccess = func(_ context.Context, version string) {
			go func() {
				rctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
				defer cancel()
				for _, p := range modmgr.Profiles() {
					modmgr.CheckUpdates(rctx, p.Name, version)
				}
				// Ziel erreicht — gewählte Zielversion verfällt, ab jetzt
				// wieder die neueste prüfen
				if _, err := watcher.Choose(rctx, version, ""); err != nil {
					log.Warn("versions-watch nach update fehlgeschlagen", "err", err)
				}
			}()
		}
	}

	// Down-Wächter erst jetzt: er muss den Upgrade-Zustand kennen, sonst
	// meldet er ein geplantes Update als „unerwartet offline". Und er urteilt
	// nach echter Minecraft-Erreichbarkeit, nicht nach Container-Status —
	// sonst gibt es Entwarnungen mitten in einer Absturzschleife.
	upgradeActive := func() bool { return upgrader != nil && upgrader.Active() }
	plannedDown := func() bool { return sched.ExpectedDown() || upgradeActive() || (maint != nil && maint.Active()) }

	// Monatlicher Restore-Test; Meldungen gehen nur an den Admin-Webhook
	var restoreTest *backup.Tester
	if restore != nil {
		restoreTest = &backup.Tester{
			Restore: restore, Bus: bus, Log: log, Get: kvGet, Set: kvSet,
			Enabled: cfg.RestoreTest,
			Busy: func() bool {
				return sched.Busy() != "" || upgradeActive() || (maint != nil && maint.Active())
			},
			Players: func() int { return mcState().PlayersOnline },
		}
		if sq, ok := store.(*storage.SQLite); ok {
			restoreTest.LastBackup = func(ctx context.Context) (time.Time, bool, error) {
				return sq.LastOKRunForKind(ctx, "backup")
			}
		}
		go restoreTest.Run(ctx)
	}
	// Ganze Welt auf ein Backup zurücksetzen
	var world *backup.World
	var serverSettings *mcsettings.Service
	if bd, ok := docker.(backup.Docker); ok && restore != nil {
		world = &backup.World{
			Restore: restore, Bus: bus, Log: log, Get: kvGet, Set: kvSet,
			Reserve: sched.Reserve, SetDown: sched.SetExpectedDown,
			MC: mcState, DataDir: mcDataDir,
			Inspect: func(ctx context.Context) (collector.ContainerDetail, error) {
				return bd.InspectContainer(ctx, upgrade.ResolveID(coll, mcName))
			},
			Start: func(ctx context.Context) error {
				return controller.StartContainer(ctx, upgrade.ResolveID(coll, mcName))
			},
			Stop: func(ctx context.Context) error {
				return controller.StopContainer(ctx, upgrade.ResolveID(coll, mcName))
			},
			Exec: func(ctx context.Context, cmd string) error {
				_, err := rconExec(ctx, cmd)
				return err
			},
			WarnMinutes: 5, WarnStep: time.Minute, PollStep: 5 * time.Second, OnlineTimeout: 20 * time.Minute,
		}
		go world.Resume(ctx)
		serverSettings = &mcsettings.Service{World: world, Exec: rconExec, Bus: bus, Log: log, Get: kvGet, Set: kvSet,
			Failed: func(reason string) {
				if err := admin.Audit(context.WithoutCancel(ctx), storage.ActionServerPropsFailed, reason); err != nil {
					log.Error("audit write failed", "err", err)
				}
			}}
		go serverSettings.Resume(ctx)
		go serverSettings.Watch(ctx)
	}
	if in, ok := docker.(interface {
		InspectContainer(context.Context, string) (collector.ContainerDetail, error)
	}); ok {
		crashWatch.WithRestartCount(func(ctx context.Context) (int, error) {
			det, err := in.InspectContainer(ctx, upgrade.ResolveID(coll, mcName))
			return det.RestartCount, err
		}, plannedDown)
	}
	go sched.RunCatchUp(ctx) // erst hier: Upgrade- und Wartungsprüfung sind verdrahtet
	go crashWatch.Run(ctx)
	go watchers.NewDown(coll, mcName,
		// Wartungsfenster zählt als geplanter Ausfall — sonst folgte auf
		// „✅ Wartung beendet" noch ein „✅ Server läuft wieder" (WSL-Test)
		plannedDown,
		desiredStopped, bus).
		WithMCOnline(func() bool { return mcState().Online }).
		Run(ctx)

	// Dropbox (Phase 4.8): Client liest die Credentials dynamisch aus dem
	// Einstellungen-Store (.env als Fallback) — konfigurierbar im Dashboard.
	dbx := dropbox.NewDynamic(cfg.DropboxConfig)
	var clientDirs map[string]string
	for _, p := range modProfiles {
		if p.Name == mods.ProfileClient {
			clientDirs = p.Dirs
		}
	}
	// Modrinth-Modpack (zweiter Versandweg): nur mit echtem Modrinth-Client,
	// im Mock-Modus bleibt der Kanal aus
	var mpChannel *modpack.Channel
	if mrc, ok := modAPI.(*modrinth.Client); ok && clientDirs != nil {
		mpChannel = modpack.New(mrc, cfg.ModrinthConfig, clientDirs, mcDataDir,
			func() string { return mcState().Version }, kvGet, kvSet, log)
	}
	var bpRoot string
	bpConfigs := func() []string { return nil }
	bpContent := func() map[string]bool { return nil }
	if bp != nil {
		bpRoot = bp.Root()
		bpConfigs = bp.WrittenConfigs
		bpContent = bp.OverrideFiles
		if mpChannel != nil {
			mpChannel.SetBasepack(bpRoot, bp.WrittenConfigs, bp.IndexFiles)
		}
	}
	channels := []packpub.Channel{dropbox.Channel{C: dbx, Dirs: clientDirs, Root: bpRoot, Extra: bpConfigs}}
	if mpChannel != nil {
		channels = append(channels, mpChannel)
	}
	// Versandwege für das Client-Paket (packpub): Dropbox und Modrinth; jeder
	// Kanal merkt sich seinen zuletzt verschickten Stand selbst
	packs := packpub.New(func() string { return packFingerprint(clientDirs, bpRoot, bpConfigs(), bpContent()) }, kvGet, kvSet, bus, log, channels...)
	// runPack ist der einzige Weg zum Paket-Versand (Button, MC-Update,
	// Mod-Neuigkeiten); announced = eine 📦-Meldung ging an die Spieler.
	// „Paket veraltet" wird erst gelöscht, wenn JEDER eingerichtete Kanal den
	// aktuellen Stand hat (packs.Current) — egal ob dieser Lauf alle Kanäle
	// oder nur einen (Knopf ?channel=…) betraf. Ein gescheiterter Kanal wird
	// beim nächsten Neustart nachgeholt, aktuelle überspringt packpub.
	runPack := func(ctx context.Context, channels []string, force bool) (bool, error) {
		if clientDirs == nil {
			return false, fmt.Errorf("kein Client-Profil konfiguriert")
		}
		gen := news.BeginPublish()
		announced, err := packs.RunReport(ctx, channels, force)
		if err != nil {
			return announced, err
		}
		if packs.Current() {
			news.Published(gen)
		}
		return announced, nil
	}
	publishPack := func(ctx context.Context, channels []string, force bool) error {
		_, err := runPack(ctx, channels, force)
		return err
	}
	if upgrader != nil && clientDirs != nil {
		// nach dem Ein-Klick-MC-Update das Client-Paket verteilen — nur wenn
		// ein Versandweg eingerichtet ist. published=true nur, wenn wirklich
		// eine 📦-Meldung kam (sonst kein „Download-Link findet ihr …").
		upgrader.Publish = func(ctx context.Context) (bool, error) {
			if !packs.Ready("") || !cfg.AutoPublish() {
				return false, nil // Feature aus oder Autoversand abgeschaltet — kein Fehler
			}
			return runPack(ctx, nil, false)
		}
	}
	// Autoversand nach Neustart nur, wenn nicht abgeschaltet (Einstellungen);
	// sonst „Das neue Mod-Paket verteilt der Admin." und der Knopf im Mods-Tab
	news.SetPublisher(func() bool { return packs.Ready("") && cfg.AutoPublish() }, func(ctx context.Context) error {
		return publishPack(ctx, nil, false)
	})
	if clientDirs != nil {
		news.SetFingerprint(func() string { return packFingerprint(clientDirs, bpRoot, bpConfigs(), bpContent()) })
	}
	news.SetBusy(upgradeActive)
	go news.Run(ctx)

	passwordHash := os.Getenv("MSM_ADMIN_PASSWORD_HASH")
	if passwordHash == "" && !*mockMode {
		log.Warn("MSM_ADMIN_PASSWORD_HASH not set — dashboard runs WITHOUT login (nur für Entwicklung akzeptabel)")
	}
	authmgr := auth.NewManager(passwordHash, log)
	if authmgr.Enabled() {
		authmgr.Persist(func() string { return kvGet("auth.sessions") }, func(v string) { kvSet("auth.sessions", v) })
	}

	frontend, err := web.Dist()
	if err != nil {
		log.Error("embedded frontend unavailable", "err", err)
		os.Exit(1)
	}

	managed := strings.Split(envOr("MSM_MANAGED_CONTAINERS", "mc-fabric"), ",")
	srv := &http.Server{
		Addr: *addr,
		Handler: api.New(api.Deps{
			Collector:      coll,
			Docker:         docker,
			Controller:     controller,
			RCON:           rcon,
			Store:          store,
			Admin:          admin,
			Scheduler:      sched,
			Auth:           authmgr,
			ModManager:     modmgr,
			Watcher:        watcher,
			Restore:        restore,
			RestoreTest:    restoreTest,
			World:          world,
			ServerSettings: serverSettings,
			Players:        &players.Service{DataDir: mcDataDir, Exec: rconExec},
			Second:         second,
			SelfBackup:     selfBackup,
			MCDataDir:      mcDataDir,
			MaintActive: func() bool {
				return maint != nil && maint.Active()
			},
			Packs:             packs,
			Modpack:           mpChannel,
			DropboxCheck:      dbx.Check,
			DropboxExchange:   dbx.Exchange,
			Basepack:          bp,
			PublishPack:       publishPack,
			Upgrader:          upgrader,
			Settings:          cfg,
			DiscordTest:       notifier.Test,
			SelfUpdate:        updater,
			MCContainer:       envOr("MSM_MC_CONTAINER", "mc-fabric"),
			FallbackMCVersion: os.Getenv("MC_VERSION"),
			Managed:           managed,
			Bus:               bus,
			Frontend:          frontend,
			Perf:              perf,
			PerfHistory:       perfHistory,
			Secrets:           func() []string { return append(cfg.Secrets(), envSecrets(os.Environ())...) },
			NetDegraded:       netWatch.Degraded,
			NASConfigured:     *mockMode || os.Getenv("MSM_NAS_PATH") != "",
			Log:               log,
		}).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()

	log.Info("msm listening", "addr", *addr, "version", version, "mock", *mockMode, "login", authmgr.Enabled())
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("http server failed", "err", err)
		os.Exit(1)
	}
}

// runHealthcheck probes /healthz of the running instance; used as docker
// HEALTHCHECK since the distroless image has no shell or curl.
func runHealthcheck(addr string) int {
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + addr + "/healthz")
	if err != nil {
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

// envSecrets liefert die Werte aller Umgebungsvariablen, deren Name nach
// Zugangsdaten klingt.
func envSecrets(env []string) (out []string) {
	for _, e := range env {
		name, value, _ := strings.Cut(e, "=")
		for _, word := range []string{"PASSWORD", "TOKEN", "SECRET", "KEY", "WEBHOOK"} {
			if strings.Contains(name, word) {
				out = append(out, value)
				break
			}
		}
	}
	return out
}

func pruneLoop(ctx context.Context, s *storage.SQLite, log *slog.Logger) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.Prune(ctx); err != nil {
				log.Error("prune failed", "err", err)
			}
		}
	}
}

// hashCache keeps content hashes of pack files per path; ein Eintrag gilt,
// solange Größe und Änderungszeit gleich sind (Fingerprint läuft oft).
var hashCache = struct {
	sync.Mutex
	m map[string]cachedHash
}{m: map[string]cachedHash{}}

type cachedHash struct {
	size  int64
	mtime time.Time
	hash  string
}

// contentHash returns a short sha256 of the file (gestreamt, gecacht).
func contentHash(full string, info os.FileInfo) (string, bool) {
	hashCache.Lock()
	c, ok := hashCache.m[full]
	hashCache.Unlock()
	if ok && c.size == info.Size() && c.mtime.Equal(info.ModTime()) {
		return c.hash, true
	}
	f, err := os.Open(full)
	if err != nil {
		return "", false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", false
	}
	sum := fmt.Sprintf("%x", h.Sum(nil)[:8])
	hashCache.Lock()
	hashCache.m[full] = cachedHash{size: info.Size(), mtime: info.ModTime(), hash: sum}
	hashCache.Unlock()
	return sum, true
}

// packFingerprint hashes the client pack listing (Kategorie, Name, Größe).
// Reicht, um „inhaltlich wie zuletzt verschickt" zu erkennen, ohne alle
// Dateien zu lesen. Dateien in content ("<Kategorie>/<Datei>", mitgelieferte
// Basis-Pack-Dateien mit gleichbleibendem Namen) gehen mit Inhalts-Hash ein.
func packFingerprint(dirs map[string]string, root string, extra []string, content map[string]bool) string {
	var lines []string
	for cat, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			line := fmt.Sprintf("%s/%s/%d", cat, e.Name(), info.Size())
			if content[cat+"/"+e.Name()] && info.Mode().IsRegular() {
				if h, ok := contentHash(filepath.Join(dir, e.Name()), info); ok {
					line += "/" + h
				}
			}
			lines = append(lines, line)
		}
	}
	for _, rel := range extra {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if info, err := os.Lstat(full); err != nil || !info.Mode().IsRegular() {
			continue
		}
		b, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		h := sha256.Sum256(b)
		lines = append(lines, fmt.Sprintf("extra/%s/%d/%x", rel, len(b), h[:8]))
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}
