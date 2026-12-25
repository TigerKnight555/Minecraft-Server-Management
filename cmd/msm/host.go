package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/hostctl"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/jvmstats"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/maintenance"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/storage"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/upgrade"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/watchers"
)

// startHostControl: Neustart des Hosts über den Host-Helfer.
func (a *app) startHostControl() {
	// Host-Reboot (Phase 4.5): Signaldatei für den systemd-Watcher auf dem
	// Host (deploy/host-watcher/) + Soll-Zustand-Abgleich nach jedem Start.
	a.signalDir = envOr("MSM_HOST_SIGNAL_DIR", "/host-signal")
	if a.mock {
		a.signalDir = filepath.Join(os.TempDir(), "msm-mock")
	}
	a.sched.SetRebootSignaler(hostctl.NewSignaler(a.signalDir))
}

// startPerf: Tab „Leistung“.
func (a *app) startPerf() {
	ctx := a.ctx
	// Leistung-Tab: Java-Threads über das Host-procfs, Heap/GC aus dem
	// GC-Log, Lag-Protokoll. Fester 5-s-Takt, auch ohne Zuschauer.
	var lagStore jvmstats.LagStore
	if sq, ok := a.store.(*storage.SQLite); ok {
		lagStore = sq
	}
	a.perf = jvmstats.NewMonitor(jvmstats.Config{
		ProcRoot:  envOr("MSM_HOST_PROC", "/host/proc"),
		GCLogPath: filepath.Join(a.mcDataDir, "logs", "gc.log"),
		MC:        a.mcState,
		InitPID: func(ctx context.Context) (int, error) {
			in, ok := a.docker.(interface {
				InspectContainer(context.Context, string) (collector.ContainerDetail, error)
			})
			if !ok {
				return 0, errors.New("Docker-Inspect nicht verfügbar")
			}
			det, err := in.InspectContainer(ctx, upgrade.ResolveID(a.coll, a.mcName))
			if err != nil {
				return 0, err
			}
			if !det.Running || det.Pid == 0 {
				return 0, errors.New("Container läuft nicht")
			}
			return det.Pid, nil
		},
	}, a.coll, lagStore, a.log)
	a.perfDone = make(chan struct{})
	go func() { defer close(a.perfDone); a.perf.Run(ctx) }()
}

// startReconciler stellt nach einem Neustart den Soll-Zustand her.
func (a *app) startReconciler() {
	ctx := a.ctx
	if ds, ok := a.admin.(hostctl.DesiredStore); ok {
		rec := hostctl.NewReconciler(ds, a.controller, a.coll, a.mcState, a.hostState, a.bus, a.mcName, a.log)
		if a.kvGet != nil {
			rec.SetStateStore(a.kvGet, a.kvSet)
		}
		go rec.Run(ctx)
	}
}

// startMaintenance: Wartungsfenster.
func (a *app) startMaintenance() {
	ctx := a.ctx
	// Wartungsfenster (Phase 4.6): stumme Alarme + Banner + Routinen-Skip
	if ms, ok := a.admin.(maintenance.Store); ok {
		a.maint = maintenance.New(ms, a.controller, a.coll, a.rcon, a.mcState, a.bus, a.mcName, a.log)
		go a.maint.Run(ctx)
		a.sched.SetMaintenanceCheck(a.maint.Active)
		if a.notifier != nil {
			a.notifier.Mute = a.maint.Active
		}
	}
}

// startWatchers: Internet und Ressourcen; Absturz und Ausfall folgen in
// startLateWatchers.
func (a *app) startWatchers() {
	ctx := a.ctx
	// Wächter (Phase 4.7): Crash-Reports, unerwarteter Ausfall, Internet-
	// Hysterese, Ressourcen-Schwellwerte — melden nur, greifen nie ein
	a.crashWatch = watchers.NewCrash(a.mcDataDir, a.bus, a.log)
	a.netWatch = watchers.NewNet(func() collector.WANSample { return a.coll.Snapshot().WAN }, a.bus)
	a.netWatch.Limits = a.cfg.Limits
	go a.netWatch.Run(ctx)
	resources := watchers.NewResource(a.hostState, a.bus)
	resources.Limits = a.cfg.Limits
	go resources.Run(ctx)
}

// startLateWatchers: was den Upgrade-Zustand kennen muss.
func (a *app) startLateWatchers() {
	ctx := a.ctx
	// Down-Wächter erst jetzt: er muss den Upgrade-Zustand kennen, sonst
	// meldet er ein geplantes Update als „unerwartet offline". Und er urteilt
	// nach echter Minecraft-Erreichbarkeit, nicht nach Container-Status —
	// sonst gibt es Entwarnungen mitten in einer Absturzschleife.
	if in, ok := a.docker.(interface {
		InspectContainer(context.Context, string) (collector.ContainerDetail, error)
	}); ok {
		a.crashWatch.WithRestartCount(func(ctx context.Context) (int, error) {
			det, err := in.InspectContainer(ctx, upgrade.ResolveID(a.coll, a.mcName))
			return det.RestartCount, err
		}, a.plannedDown)
	}
	go a.sched.RunCatchUp(ctx) // erst hier: Upgrade- und Wartungsprüfung sind verdrahtet
	go a.crashWatch.Run(ctx)
	go watchers.NewDown(a.coll, a.mcName,
		// Wartungsfenster zählt als geplanter Ausfall — sonst folgte auf
		// „✅ Wartung beendet" noch ein „✅ Server läuft wieder" (WSL-Test)
		a.plannedDown,
		a.desiredStopped, a.bus).
		WithMCOnline(func() bool { return a.mcState().Online }).
		Run(ctx)
}
