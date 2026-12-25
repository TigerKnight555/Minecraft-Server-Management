package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/api"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/basepack"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/dropbox"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/hostctl"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/jvmstats"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/maintenance"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mcsettings"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/modnews"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/modpack"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mods"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/notify"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/packpub"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/scheduler"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/selfupdate"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/settings"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/storage"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/upgrade"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/watchers"
)

// app hält die Bauteile von MSM. Die start*-Methoden bauen und verdrahten sie
// in der Reihenfolge von run: spätere greifen auf frühere zu.
type app struct {
	ctx  context.Context
	stop context.CancelFunc
	log  *slog.Logger
	addr string
	mock bool

	// Quellen (mockSources, realSources)
	docker      collector.DockerClient
	controller  collector.ContainerController
	mc          collector.MCStatusSource
	rcon        collector.RCONClient // nil ohne MSM_RCON_PASSWORD
	host        collector.HostMetricsSource
	wan         collector.WANChecker
	store       collector.Store
	admin       api.AdminStore
	perfHistory api.PerfHistory
	db          *storage.SQLite // nil im Mock-Modus
	modAPI      mods.ModrinthAPI
	modProfiles []mods.Profile

	clientPackRoot string // Wurzel des Client-Pakets; leer im Mock-Modus
	mcDataDir      string
	mcName         string // Container des Minecraft-Servers
	signalDir      string
	loader         string

	coll     *collector.Collector
	bus      *events.Bus
	kvGet    func(key string) string
	kvSet    func(key, value string)
	cfg      *settings.Store
	notifier *notify.Discord
	sched    *scheduler.Scheduler

	// nil, wenn die Docker-Quelle keine Backup-Container steuern kann
	restore        *backup.Restore
	second         *backup.Second
	restoreTest    *backup.Tester
	world          *backup.World
	serverSettings *mcsettings.Service
	upgrader       *upgrade.Orchestrator
	selfBackup     *backup.Self

	perf       *jvmstats.Monitor
	perfDone   chan struct{}
	maint      *maintenance.Manager
	crashWatch *watchers.Crash
	netWatch   *watchers.Net
	updater    *selfupdate.Checker

	modmgr  *mods.Manager
	news    *modnews.Announcer
	bp      *basepack.Service // nur mit echtem Modrinth-Client
	watcher *mods.Watcher

	clientDirs map[string]string
	dbx        *dropbox.Client
	mpChannel  *modpack.Channel // nur mit echtem Modrinth-Client
	packs      *packpub.Publisher
}

// run baut MSM auf und bedient das Dashboard, bis ctx endet.
func run(ctx context.Context, addr string, mockMode bool, log *slog.Logger) error {
	a := &app{log: log, addr: addr, mock: mockMode, mcName: envOr("MSM_MC_CONTAINER", "mc-fabric")}
	a.ctx, a.stop = context.WithCancel(ctx)
	defer a.close()

	sources := a.realSources
	if mockMode {
		sources = a.mockSources
	}
	if err := sources(); err != nil {
		return err
	}
	if err := a.startCore(); err != nil {
		return err
	}
	a.startBackup()
	if err := a.openGameData(); err != nil {
		return err
	}
	a.startHostControl()
	a.startPerf()
	a.startReconciler()
	a.startMaintenance()
	a.startWatchers()
	if err := a.sched.Start(a.ctx); err != nil {
		return fmt.Errorf("scheduler start failed: %w", err)
	}
	a.startMods()
	a.startVersionWatch()
	a.startSelfUpdate()
	a.setupUpgrade()
	a.startRestoreTest()
	a.startWorld()
	a.startLateWatchers()
	a.startPacks()
	return a.serve()
}

// close beendet die Hintergrundarbeit und schließt zuletzt die Datenbank: der
// Leistungs-Monitor speichert beim Beenden noch den offenen Lag. Läuft auch
// nach einem Absturz in run — ohne stop liefe der Monitor weiter und MSM bliebe
// hängen, statt sich zu beenden und neu zu starten.
func (a *app) close() {
	a.stop()
	if a.perfDone != nil {
		<-a.perfDone
	}
	if a.db != nil {
		a.db.Close()
	}
}

// rconExec: ohne MSM_RCON_PASSWORD ist rcon nil — Fehler melden statt abstürzen.
func (a *app) rconExec(ctx context.Context, cmd string) (string, error) {
	if a.rcon == nil {
		return "", errors.New("RCON ist nicht eingerichtet (MSM_RCON_PASSWORD fehlt)")
	}
	return a.rcon.Exec(ctx, cmd)
}

func (a *app) mcState() collector.MCStatus     { return a.coll.Snapshot().MC }
func (a *app) hostState() collector.HostSample { return a.coll.Snapshot().Host }
func (a *app) upgradeActive() bool             { return a.upgrader != nil && a.upgrader.Active() }
func (a *app) maintActive() bool               { return a.maint != nil && a.maint.Active() }
func (a *app) plannedDown() bool {
	return a.sched.ExpectedDown() || a.upgradeActive() || a.maintActive()
}

// desiredStopped: der Nutzer hat den Minecraft-Server selbst gestoppt.
func (a *app) desiredStopped() bool {
	if ds, ok := a.admin.(hostctl.DesiredStore); ok {
		states, err := ds.ListDesiredStates(context.Background())
		if err == nil {
			for _, st := range states {
				if st.Container == a.mcName && st.State == "stopped" {
					return true
				}
			}
		}
	}
	return false
}
