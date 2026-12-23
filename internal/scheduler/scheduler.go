// Package scheduler runs routines (stage 1 of the concept's Routinen &
// Wartungsfenster): cron-triggered RCON commands, container restarts and
// announced restarts with player warnings. Invariant: routines never fail
// silently — every run is recorded, failures land in the log and the run
// history.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mods"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/storage"
)

// RoutineStore is the persistence the scheduler needs.
type RoutineStore interface {
	ListRoutines(ctx context.Context) ([]storage.Routine, error)
	GetRoutine(ctx context.Context, id int64) (storage.Routine, error)
	RecordRun(ctx context.Context, run storage.RoutineRun) error
	// SettleRoutine: alle Termine bis dahin sind erledigt (siehe catchup.go)
	SettleRoutine(ctx context.Context, id int64, until time.Time) error
}

// resolver maps container names to IDs (the collector already knows them).
type resolver interface {
	Containers() []collector.Container
}

// StagedApplier swaps staged mod updates into the live directory
// (mods.Manager satisfies this).
type StagedApplier interface {
	ApplyStaged(profile string) (string, int, error)
}

// BackupRunner performs one backup cycle (backup.Runner satisfies this).
type BackupRunner interface {
	Run(ctx context.Context) (string, error)
}

// RebootSignaler requests a host reboot (hostctl.Signaler satisfies this).
type RebootSignaler interface {
	RequestReboot() error
}

// errSkipped marks a run that was intentionally not executed because a
// condition held (e.g. players online). Not a failure — the run history
// records it as OK with the reason.
type errSkipped struct{ reason string }

func (e errSkipped) Error() string { return e.reason }

type Scheduler struct {
	store      RoutineStore
	rcon       collector.RCONClient
	controller collector.ContainerController
	containers resolver
	log        *slog.Logger
	bus        *events.Bus // optional; nil bus is a safe no-op

	// stage-2 deps, all optional (setters); routines that need them fail
	// with a clear message instead of silently degrading
	mcStatus func() collector.MCStatus
	applier  StagedApplier
	backup   BackupRunner
	reboot   RebootSignaler
	// maintActive: Routinen laufen nicht in Wartungsfenster hinein —
	// sichtbar übersprungen, nie still
	maintActive func() bool
	// stateSet persistiert Kleinigkeiten über Reboots (app_state in SQLite)
	stateSet func(key, value string)
	stateGet func(key string) string

	emptySince time.Time // seit wann niemand spielt (nur RunCatchUp)
	wasOnline  bool      // antwortete Minecraft beim letzten Takt (nur RunCatchUp)
	resuming   time.Time // seit wann ein abgebrochener Lauf aufgeräumt wird (nur RunCatchUp)

	// warnStep is 1 minute in production; tests shrink it.
	warnStep time.Duration

	mu      sync.Mutex
	cron    *cron.Cron
	entries map[int64]cron.EntryID
	ctx     context.Context

	// expectedDown is true while a chain intentionally has the MC server
	// stopped — der Down-Wächter (Phase 4.7) schlägt dann keinen Alarm.
	expectedDown atomic.Bool

	// active is the name of the server routine running right now. Zwei
	// Ketten am selben Server dürfen nie überlappen — im WSL-Test
	// (2026-11-10) startete eine Ansage-Routine den Server mitten in der
	// Backup-Kette neu, gesichert wurde dann eine laufende Welt.
	active      atomic.Pointer[string]
	upgradeBusy func() bool
	diagnose    func(ctx context.Context) string
}

// StagedRollbacker restores exactly one backup set (mods.Manager).
type StagedRollbacker interface {
	RollbackLabel(profile, label string) (int, error)
}

// SetStartDiagnosis wires a lookup that explains why the server did not
// come up (z. B. „Fabric hat den Start abgelehnt …" aus dem MC-Log).
func (s *Scheduler) SetStartDiagnosis(f func(ctx context.Context) string) { s.diagnose = f }

// SetUpgradeCheck wires the MC-upgrade state: während eines Versionssprungs
// werden Server-Routinen übersprungen (der Sprung stoppt/baut den Server).
func (s *Scheduler) SetUpgradeCheck(f func() bool) { s.upgradeBusy = f }

// Busy returns the name of the server routine currently running ("" = none).
func (s *Scheduler) Busy() string {
	if p := s.active.Load(); p != nil {
		return *p
	}
	return ""
}

// Reserve claims the server for a task outside the scheduler (Welt
// zurücksetzen): bis zum Freigeben laufen keine Server-Routine, kein
// Minecraft-Update und kein „Anwenden + Neustart".
func (s *Scheduler) Reserve(name string) (release func(), err error) {
	if !s.active.CompareAndSwap(nil, &name) {
		return nil, fmt.Errorf("gerade läuft „%s“ — bitte danach erneut versuchen", s.Busy())
	}
	if s.upgradeBusy != nil && s.upgradeBusy() {
		s.active.Store(nil)
		return nil, errors.New("gerade läuft ein Minecraft-Update — bitte danach erneut versuchen")
	}
	return func() { s.active.Store(nil) }, nil
}

// SetExpectedDown marks a downtime caused by such a task as intended.
func (s *Scheduler) SetExpectedDown(down bool) { s.expectedDown.Store(down) }

// TouchesServer reports whether a routine kind stops/restarts the server
// (und damit exklusiv laufen muss). Reine RCON-Befehle laufen frei.
func TouchesServer(kind string) bool { return kind != "rcon" }

// ExpectedDown reports whether a routine currently keeps the server down.
func (s *Scheduler) ExpectedDown() bool { return s.expectedDown.Load() }

func New(store RoutineStore, rcon collector.RCONClient, controller collector.ContainerController, containers resolver, log *slog.Logger) *Scheduler {
	return &Scheduler{
		store:      store,
		rcon:       rcon,
		controller: controller,
		containers: containers,
		log:        log,
		warnStep:   time.Minute,
		entries:    make(map[int64]cron.EntryID),
	}
}

// SetBus wires the event bus; routine outcomes are published there.
func (s *Scheduler) SetBus(b *events.Bus) { s.bus = b }

// SetMCStatus wires the Minecraft state source (player conditions, watchdog).
func (s *Scheduler) SetMCStatus(f func() collector.MCStatus) { s.mcStatus = f }

// SetStagedApplier wires the mod manager for "apply staged on restart".
func (s *Scheduler) SetStagedApplier(a StagedApplier) { s.applier = a }

// SetBackupRunner wires the restic backup orchestration (kind "backup").
func (s *Scheduler) SetBackupRunner(b BackupRunner) { s.backup = b }

// SetRebootSignaler wires the host-reboot signal file (kind "host-reboot").
func (s *Scheduler) SetRebootSignaler(r RebootSignaler) { s.reboot = r }

// SetMaintenanceCheck wires the maintenance-window state (Phase 4.6).
func (s *Scheduler) SetMaintenanceCheck(f func() bool) { s.maintActive = f }

// SetStateStore wires small persisted key/values (z. B. reboot.notify).
func (s *Scheduler) SetStateStore(set func(key, value string)) { s.stateSet = set }

// Start loads all enabled routines and begins scheduling; Reload picks up
// changes after CRUD operations.
func (s *Scheduler) Start(ctx context.Context) error {
	s.mu.Lock()
	s.ctx = ctx
	s.mu.Unlock()
	if err := s.Reload(ctx); err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		s.mu.Lock()
		if s.cron != nil {
			s.cron.Stop()
		}
		s.mu.Unlock()
	}()
	return nil
}

// Reload rebuilds the cron table from the store.
func (s *Scheduler) Reload(ctx context.Context) error {
	routines, err := s.store.ListRoutines(ctx)
	if err != nil {
		return fmt.Errorf("list routines: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cron != nil {
		s.cron.Stop()
	}
	s.cron = cron.New()
	s.entries = make(map[int64]cron.EntryID)
	for _, r := range routines {
		if !r.Enabled {
			continue
		}
		id, err := s.cron.AddFunc(r.Cron, func() { s.RunNow(s.ctx, r.ID) })
		if err != nil {
			// invalid cron must be visible, not silent
			s.log.Error("routine has invalid cron, skipped", "routine", r.Name, "cron", r.Cron, "err", err)
			s.store.RecordRun(context.Background(), storage.RoutineRun{
				RoutineID: r.ID, Time: time.Now(), OK: false,
				Message: "ungültiger Cron-Ausdruck: " + r.Cron,
			})
			continue
		}
		s.entries[r.ID] = id
	}
	s.cron.Start()
	return nil
}

// ValidateCron checks an expression without scheduling it.
func ValidateCron(expr string) error {
	_, err := cron.ParseStandard(expr)
	return err
}

// NextRun returns when an expression fires next (false = ungültig oder nie).
func NextRun(expr string, now time.Time) (time.Time, bool) {
	sched, err := cron.ParseStandard(expr)
	if err != nil {
		return time.Time{}, false
	}
	next := sched.Next(now)
	return next, !next.IsZero()
}

// RunNow executes one routine immediately (used by cron and the "jetzt
// ausführen" button). Always records the outcome.
func (s *Scheduler) RunNow(ctx context.Context, routineID int64) {
	if ctx == nil {
		ctx = context.Background()
	}
	r, err := s.store.GetRoutine(ctx, routineID)
	if err != nil {
		s.log.Error("routine vanished", "id", routineID, "err", err)
		return
	}
	s.run(ctx, r, time.Time{})
}

// RunAdhoc executes a routine definition that is not stored (z. B.
// „Anwenden + Neustart" im Mods-Tab) — gleiche Kette, gleiche Meldungen,
// aber kein Historien-Eintrag (ID 0). Läuft synchron.
func (s *Scheduler) RunAdhoc(ctx context.Context, r storage.Routine) {
	if ctx == nil {
		ctx = context.Background()
	}
	r.ID = 0
	s.run(ctx, r, time.Time{})
}

// run: missed ist der verpasste Termin, den dieser Lauf nachholt (zero =
// normaler Lauf). Meldet, ob der Lauf übersprungen wurde.
func (s *Scheduler) run(ctx context.Context, r storage.Routine, missed time.Time) (wasSkipped bool) {
	var err error
	s.log.Info("routine started", "name", r.Name, "kind", r.Kind)
	var msg string
	affected := true
	exclusive := TouchesServer(r.Kind)
	name := r.Name
	switch {
	case s.maintActive != nil && s.maintActive():
		err = errSkipped{reason: "Wartungsfenster aktiv"}
	case exclusive && s.upgradeBusy != nil && s.upgradeBusy():
		err = errSkipped{reason: "Minecraft-Update läuft"}
	case exclusive && !s.active.CompareAndSwap(nil, &name):
		err = errSkipped{reason: "andere Aufgabe läuft gerade („" + s.Busy() + "“)"}
	default:
		msg, affected, err = s.execute(ctx, r)
		if exclusive {
			s.active.Store(nil)
		}
	}
	if err != nil && ctx.Err() != nil && r.CatchUp && missed.IsZero() {
		s.log.Warn("routine interrupted, will be caught up", "name", r.Name, "err", err)
		return false
	}
	run := storage.RoutineRun{RoutineID: r.ID, Time: time.Now(), OK: err == nil, Message: msg}
	var skipped errSkipped
	// Discord-Texte spielertauglich halten (der Channel ist für alle) —
	// die technische Meldung bleibt in der Historie und im Details-Feld
	switch {
	case errors.As(err, &skipped):
		// Bedingung griff — kein Fehler, aber sichtbar (nie stilles Ausfallen)
		run.OK = true
		run.Message = "übersprungen: " + skipped.reason
		s.log.Info("routine skipped", "name", r.Name, "reason", skipped.reason)
		wasSkipped = true
		if !missed.IsZero() {
			break // vom Nachholen wissen die Spieler nichts
		}
		s.bus.Publish(events.Event{
			Type: events.TypeRoutineSkipped, Severity: events.SevInfo,
			Title:   "⏭️ " + r.Name + " verschoben",
			Message: friendlySkipReason(skipped.reason),
		})
	case err != nil:
		run.Message = err.Error()
		s.log.Error("routine failed", "name", r.Name, "err", err)
		typ := events.TypeRoutineFailed
		if r.Kind == "backup" {
			typ = events.TypeBackupFailed // eigener Typ fürs Discord-Routing
		}
		// nur versprechen, was stimmt: nach gescheitertem Rückfall ist der
		// Server offline (WSL-Test 2026-11-10)
		head := "Der Server sollte trotzdem laufen — Details fürs Admin-Auge unten."
		if TouchesServer(r.Kind) && s.mcStatus != nil && !s.mcStatus().Online {
			head = "Der Server ist gerade offline — der Admin ist informiert, Details unten."
		}
		s.bus.Publish(events.Event{
			Type: typ, Severity: events.SevError,
			Title:   "⚠️ " + r.Name + " fehlgeschlagen",
			Message: head,
			Fields:  []events.Field{{Name: "Details", Value: err.Error()}},
		})
	default:
		s.log.Info("routine finished", "name", r.Name)
		if !affected {
			break // niemand war online — leere Nächte bleiben im Discord still
		}
		typ := events.TypeRoutineOK
		if r.Kind == "backup" {
			typ = events.TypeBackupOK
		}
		s.bus.Publish(events.Event{
			Type: typ, Severity: events.SevSuccess,
			Title:   "✅ " + r.Name + " abgeschlossen",
			Message: friendlyOutcome(r.Kind),
			Fields:  []events.Field{{Name: "Details", Value: msg}},
		})
	}
	if r.ID == 0 {
		return // Ad-hoc-Lauf: keine Historie
	}
	if !missed.IsZero() {
		run.Message = "nachgeholt (geplant " + missed.Format("02.01. 15:04") + "): " + run.Message
	}
	if !wasSkipped && ctx.Err() == nil {
		if err := s.store.SettleRoutine(ctx, r.ID, run.Time); err != nil {
			s.log.Error("settle routine failed", "routine", r.Name, "err", err)
		}
	}
	if err := s.store.RecordRun(ctx, run); err != nil {
		s.log.Error("record run failed", "routine", r.Name, "err", err)
	}
	return
}

// NextApply returns the earliest enabled routine that applies staged mod
// changes (announce-restart/backup mit ApplyStaged) — für den Hinweis
// „Wird aktiv: …" im Mods-Tab.
func (s *Scheduler) NextApply(ctx context.Context, now time.Time) (string, time.Time, bool, error) {
	routines, err := s.store.ListRoutines(ctx)
	if err != nil {
		return "", time.Time{}, false, err
	}
	var (
		name string
		at   time.Time
		ok   bool
	)
	for _, r := range routines {
		if !r.Enabled || !r.ApplyStaged || (r.Kind != "announce-restart" && r.Kind != "backup") {
			continue
		}
		sched, err := cron.ParseStandard(r.Cron)
		if err != nil {
			continue
		}
		next := sched.Next(now)
		if !ok || next.Before(at) {
			name, at, ok = r.Name, next, true
		}
	}
	return name, at, ok, nil
}

// playersAffected reports whether anyone is on the server right now — nur
// dann werden Erfolgs-Meldungen zu Backup/Neustart gepostet (Nutzerwunsch:
// leere Nächte bleiben im Discord still; Fehler kommen immer).
func (s *Scheduler) playersAffected() bool {
	return s.mcStatus != nil && s.mcStatus().PlayersOnline > 0
}

// execute returns the outcome message plus whether players were affected
// (online at chain start) — steuert, ob die Erfolgs-Meldung gepostet wird.
func (s *Scheduler) execute(ctx context.Context, r storage.Routine) (string, bool, error) {
	switch r.Kind {
	case "rcon":
		if s.rcon == nil {
			return "", false, fmt.Errorf("rcon nicht konfiguriert")
		}
		out, err := s.rcon.Exec(ctx, r.Payload)
		if err != nil {
			return "", false, fmt.Errorf("rcon %q: %w", r.Payload, err)
		}
		// reine Admin-Aufgabe — Erfolg gehört nicht in den Spieler-Channel
		return truncate(out, 200), false, nil

	case "restart":
		affected := s.playersAffected()
		id, err := s.resolve(r.Payload)
		if err != nil {
			return "", affected, err
		}
		if err := s.controller.RestartContainer(ctx, id); err != nil {
			return "", affected, fmt.Errorf("restart %s: %w", r.Payload, err)
		}
		return "Container neugestartet", affected, nil

	case "announce-restart":
		// Flag für den Down-Wächter: dieser Ausfall ist gewollt
		s.expectedDown.Store(true)
		defer s.expectedDown.Store(false)
		affected := s.playersAffected()
		msg, err := s.announceRestart(ctx, r)
		return msg, affected, err

	case "backup":
		s.expectedDown.Store(true)
		defer s.expectedDown.Store(false)
		affected := s.playersAffected()
		msg, err := s.backupChain(ctx, r)
		return msg, affected, err

	case "host-reboot":
		s.expectedDown.Store(true)
		defer s.expectedDown.Store(false)
		affected := s.playersAffected()
		msg, err := s.hostReboot(ctx, r, affected)
		return msg, affected, err

	default:
		return "", false, fmt.Errorf("unbekannter Routinentyp %q", r.Kind)
	}
}

// announceRestart is the stage-2 step chain (Konzept: Routinen &
// Wartungsfenster): Bedingungen → Warnungen → save-all → Stop →
// optional gestagte Updates → Start → Watchdog. Ohne gesetzte
// Stufe-2-Felder verhält es sich exakt wie Stufe 1 (warnen → restart).
func (s *Scheduler) announceRestart(ctx context.Context, r storage.Routine) (string, error) {
	id, err := s.resolve(r.Payload)
	if err != nil {
		return "", err
	}

	// --- Bedingungen ---
	if r.SkipIfPlayersOnline {
		if s.mcStatus == nil {
			return "", fmt.Errorf("bedingung 'Spieler online' braucht den MC-Status (nicht verdrahtet)")
		}
		if n := s.mcStatus().PlayersOnline; n > 0 {
			return "", errSkipped{reason: fmt.Sprintf("%d Spieler online", n)}
		}
	}
	if r.WaitForEmpty {
		if err := s.waitForEmpty(ctx, r); err != nil {
			return "", err
		}
	}

	// --- Warnungen ---
	if s.rcon != nil && r.WarnMinutes > 0 {
		for m := r.WarnMinutes; m >= 1; m-- {
			warn := fmt.Sprintf("say §cServer-Neustart in %d Minute(n)!", m)
			if _, err := s.rcon.Exec(ctx, warn); err != nil {
				// server may be down; keep going, the restart still matters
				s.log.Warn("warn announce failed", "err", err)
			}
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(s.warnStep):
			}
		}
		s.rcon.Exec(ctx, "say §cServer startet jetzt neu!")
	}

	// --- Welt sichern, bevor irgendetwas stoppt ---
	if s.rcon != nil {
		if _, err := s.rcon.Exec(ctx, "save-all"); err != nil {
			s.log.Warn("save-all before restart failed", "err", err)
		}
	}

	var steps []string
	applied := "" // Backup-Label der eingespielten Änderungen (für den Rückfall)
	if r.ApplyStaged {
		// expliziter Stop → Tausch → Start, damit die neuen Mods sicher
		// erst nach vollständigem Herunterfahren im Verzeichnis liegen
		if s.applier == nil {
			return "", fmt.Errorf("'Updates einspielen' braucht die Mod-Verwaltung (nicht verdrahtet)")
		}
		if err := s.stopServer(ctx, id, r.Payload); err != nil {
			return "", fmt.Errorf("stop %s: %w", r.Payload, err)
		}
		label, n, err := s.applier.ApplyStaged("server")
		if err == nil && n > 0 {
			applied = label
		}
		switch {
		case errors.Is(err, mods.ErrNothingStaged):
			steps = append(steps, "keine gestagten Updates")
		case err != nil:
			// Server nicht liegen lassen: trotz Fehlschlag wieder starten
			if startErr := s.startServer(ctx, id); startErr != nil {
				return "", fmt.Errorf("updates einspielen: %v; start danach AUCH fehlgeschlagen: %w", err, startErr)
			}
			// ApplyStaged kann mittendrin abbrechen — kein „alter Stand" versprechen
			return "", fmt.Errorf("Änderungen nur teilweise eingespielt — Details im Log; Rollback im Mods-Tab möglich: %w", err)
		default:
			steps = append(steps, fmt.Sprintf("%d Updates eingespielt (Backup %s)", n, label))
		}
		if err := s.startServer(ctx, id); err != nil {
			return "", fmt.Errorf("start %s: %w", r.Payload, err)
		}
	} else {
		if err := s.controller.RestartContainer(ctx, id); err != nil {
			return "", fmt.Errorf("restart %s: %w", r.Payload, err)
		}
	}
	steps = append([]string{fmt.Sprintf("Neustart nach %d min Vorwarnung", r.WarnMinutes)}, steps...)

	// --- Watchdog: erst fertig, wenn der Server wieder antwortet ---
	if r.WatchdogMinutes > 0 {
		timeout := time.Duration(r.WatchdogMinutes) * time.Minute
		if err := s.watchdog(ctx, timeout); err != nil {
			if applied != "" {
				return "", s.revertApplied(ctx, id, applied, timeout)
			}
			return "", err
		}
		steps = append(steps, "Watchdog: Server wieder online")
	}
	return strings.Join(steps, "; "), nil
}

// backupChain is the nightly maintenance chain (Nutzer-Entscheidung
// 2026-07-18): das Backup läuft bei GESTOPPTEM Server, damit während des
// Snapshots garantiert keine Dateiänderungen stattfinden — und der
// integrierte Start ersetzt zugleich den nächtlichen Neustart.
//
// Läuft der Server: Bedingungen → Warnungen → save-all → Stop → Snapshot →
// optional gestagte Updates → Start → Watchdog. Ist er (bewusst) gestoppt:
// nur Snapshot, KEIN Start — MSM macht keinen Zustand kaputt, den jemand
// absichtlich hergestellt hat.
func (s *Scheduler) backupChain(ctx context.Context, r storage.Routine) (string, error) {
	if s.backup == nil {
		return "", fmt.Errorf("backup-Runner nicht verdrahtet (MSM_BACKUP_CONTAINER prüfen)")
	}
	id, err := s.resolve(r.Payload)
	if err != nil {
		return "", fmt.Errorf("minecraft-Container: %w", err)
	}
	running := s.containerRunning(r.Payload)

	var steps []string
	if running {
		if r.SkipIfPlayersOnline {
			if s.mcStatus == nil {
				return "", fmt.Errorf("bedingung 'Spieler online' braucht den MC-Status (nicht verdrahtet)")
			}
			if n := s.mcStatus().PlayersOnline; n > 0 {
				return "", errSkipped{reason: fmt.Sprintf("%d Spieler online", n)}
			}
		}
		if r.WaitForEmpty {
			if err := s.waitForEmpty(ctx, r); err != nil {
				return "", err
			}
		}
		if s.rcon != nil && r.WarnMinutes > 0 {
			for m := r.WarnMinutes; m >= 1; m-- {
				warn := fmt.Sprintf("say §cServer-Neustart mit Backup in %d Minute(n)!", m)
				if _, err := s.rcon.Exec(ctx, warn); err != nil {
					s.log.Warn("warn announce failed", "err", err)
				}
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				case <-time.After(s.warnStep):
				}
			}
			s.rcon.Exec(ctx, "say §cServer startet jetzt neu!")
		}
		if s.rcon != nil {
			if _, err := s.rcon.Exec(ctx, "save-all"); err != nil {
				s.log.Warn("save-all before backup failed", "err", err)
			}
		}
		if err := s.stopServer(ctx, id, r.Payload); err != nil {
			return "", fmt.Errorf("stop %s: %w", r.Payload, err)
		}
		steps = append(steps, "Server gestoppt")
	} else {
		steps = append(steps, "Server war bereits gestoppt (bleibt aus)")
	}

	msg, backupErr := s.backup.Run(ctx)
	if backupErr == nil {
		steps = append(steps, msg)
	}

	// gestagte Updates nur einspielen, wenn das Backup gelungen ist —
	// Pflicht-Backup vor Update (Konzept: Mod-Verwaltung)
	applied := ""
	if backupErr == nil && r.ApplyStaged && running {
		if s.applier == nil {
			backupErr = fmt.Errorf("'Updates einspielen' braucht die Mod-Verwaltung (nicht verdrahtet)")
		} else {
			label, n, err := s.applier.ApplyStaged("server")
			if err == nil && n > 0 {
				applied = label
			}
			switch {
			case errors.Is(err, mods.ErrNothingStaged):
				steps = append(steps, "keine gestagten Updates")
			case err != nil:
				backupErr = fmt.Errorf("Änderungen nur teilweise eingespielt — Details im Log; Rollback im Mods-Tab möglich: %w", err)
			default:
				steps = append(steps, fmt.Sprintf("%d Updates eingespielt (Backup %s)", n, label))
			}
		}
	}

	// Server IMMER wieder starten, wenn wir ihn gestoppt haben — auch wenn
	// Backup oder Update-Tausch fehlgeschlagen sind
	if running {
		if err := s.startServer(ctx, id); err != nil {
			if backupErr != nil {
				return "", fmt.Errorf("%v; Start danach AUCH fehlgeschlagen: %w", backupErr, err)
			}
			return "", fmt.Errorf("start %s nach Backup: %w", r.Payload, err)
		}
		steps = append(steps, "Server gestartet")
		if backupErr == nil && r.WatchdogMinutes > 0 {
			timeout := time.Duration(r.WatchdogMinutes) * time.Minute
			if err := s.watchdog(ctx, timeout); err != nil {
				if applied != "" {
					return "", s.revertApplied(ctx, id, applied, timeout)
				}
				return "", err
			}
			steps = append(steps, "Watchdog: Server wieder online")
		}
	}
	if backupErr != nil {
		return "", fmt.Errorf("%w (Server-Status: %s)", backupErr, steps[len(steps)-1])
	}
	return strings.Join(steps, "; "), nil
}

// hostReboot is the nightly host reboot (Phase 4.5): Bedingungen →
// Warnungen → save-all → Container-Stopp → Signaldatei. Den eigentlichen
// Reboot führt der systemd-Watcher auf dem Host aus; MSM stirbt dabei mit.
// Nach dem Boot übernimmt der hostctl-Reconciler (Soll-Zustand + „wieder
// online"-Meldung — ihr Ausbleiben ist der Alarm).
func (s *Scheduler) hostReboot(ctx context.Context, r storage.Routine, affected bool) (string, error) {
	if s.reboot == nil {
		return "", fmt.Errorf("host-Reboot nicht verdrahtet (MSM_HOST_SIGNAL_DIR + Host-Watcher prüfen)")
	}
	id, err := s.resolve(r.Payload)
	if err != nil {
		return "", fmt.Errorf("minecraft-Container: %w", err)
	}
	if s.containerRunning(r.Payload) {
		if r.SkipIfPlayersOnline {
			if s.mcStatus == nil {
				return "", fmt.Errorf("bedingung 'Spieler online' braucht den MC-Status (nicht verdrahtet)")
			}
			if n := s.mcStatus().PlayersOnline; n > 0 {
				return "", errSkipped{reason: fmt.Sprintf("%d Spieler online", n)}
			}
		}
		if r.WaitForEmpty {
			if err := s.waitForEmpty(ctx, r); err != nil {
				return "", err
			}
		}
		if s.rcon != nil && r.WarnMinutes > 0 {
			for m := r.WarnMinutes; m >= 1; m-- {
				warn := fmt.Sprintf("say §cServer-Neustart (Host-Reboot) in %d Minute(n)!", m)
				if _, err := s.rcon.Exec(ctx, warn); err != nil {
					s.log.Warn("warn announce failed", "err", err)
				}
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				case <-time.After(s.warnStep):
				}
			}
			s.rcon.Exec(ctx, "say §cServer startet jetzt neu!")
		}
		if s.rcon != nil {
			if _, err := s.rcon.Exec(ctx, "save-all"); err != nil {
				s.log.Warn("save-all before reboot failed", "err", err)
			}
		}
		// expliziter Stopp mit vollem Grace-Timeout — deterministischer als
		// das Container-Stoppen beim System-Shutdown; restart:always bringt
		// den Server nach dem Boot von selbst wieder hoch
		if err := s.controller.StopContainer(ctx, id); err != nil {
			return "", fmt.Errorf("stop %s: %w", r.Payload, err)
		}
	}
	// Merker für den Boot-Abgleich: nur wenn Spieler betroffen waren, gibt
	// es nach dem Boot die „wieder online"-Meldung (übersteht den Reboot)
	if s.stateSet != nil {
		val := ""
		if affected {
			val = "1"
		}
		s.stateSet("reboot.notify", val)
	}
	if err := s.reboot.RequestReboot(); err != nil {
		// Server nicht liegen lassen: ohne Reboot muss er wieder hoch
		if startErr := s.controller.StartContainer(ctx, id); startErr != nil {
			return "", fmt.Errorf("%v; Start danach AUCH fehlgeschlagen: %w", err, startErr)
		}
		return "", fmt.Errorf("%w (Server läuft wieder)", err)
	}
	if affected {
		s.bus.Publish(events.Event{
			Type: events.TypeSystemReboot, Severity: events.SevInfo,
			Title:   "🔄 Server-Neustart läuft",
			Message: "Der Server macht seinen geplanten Neustart und ist in wenigen Minuten wieder da. Meldung folgt, sobald er wieder online ist.",
		})
	}
	return "Reboot angefordert (Signaldatei geschrieben)", nil
}

// containerRunning checks the collector's view of a container state.
func (s *Scheduler) containerRunning(name string) bool {
	if s.containers == nil {
		return false
	}
	for _, c := range s.containers.Containers() {
		if (c.Name == name || c.ID == name) && c.State == "running" {
			return true
		}
	}
	return false
}

// waitForEmpty polls until no players are online, at most until the
// routine's deadline ("HH:MM", empty = 60 min from now). Reaching the
// deadline does NOT abort — the restart then proceeds (concept: "auf leeren
// Server warten, max. bis 06:00").
func (s *Scheduler) waitForEmpty(ctx context.Context, r storage.Routine) error {
	if s.mcStatus == nil {
		return fmt.Errorf("bedingung 'auf leeren Server warten' braucht den MC-Status (nicht verdrahtet)")
	}
	deadline := time.Now().Add(time.Hour)
	if r.WaitDeadline != "" {
		t, err := time.ParseInLocation("15:04", r.WaitDeadline, time.Local)
		if err != nil {
			return fmt.Errorf("ungültige Warte-Frist %q (erwartet HH:MM)", r.WaitDeadline)
		}
		now := time.Now()
		deadline = time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, time.Local)
		if deadline.Before(now) {
			deadline = deadline.Add(24 * time.Hour) // Frist ist heute vorbei → morgen
		}
	}
	for time.Now().Before(deadline) {
		if s.mcStatus().PlayersOnline == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.warnStep):
		}
	}
	s.log.Info("wait-for-empty deadline reached, proceeding anyway")
	return nil
}

// watchdog waits until the Minecraft server reports online again. Failure is
// a routine failure — the concept's "kein stilles Ausfallen" applies to the
// restart's outcome, not just its start.
func (s *Scheduler) watchdog(ctx context.Context, timeout time.Duration) error {
	if s.mcStatus == nil {
		return fmt.Errorf("watchdog braucht den MC-Status (nicht verdrahtet)")
	}
	start := time.Now()
	deadline := start.Add(timeout)
	for time.Now().Before(deadline) {
		// nur Messungen zählen, die NACH dem Neustart erhoben wurden — der
		// Collector-Cache kann sonst noch den alten "online"-Stand zeigen
		if st := s.mcStatus(); st.Online && st.Time.After(start) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.warnStep / 4):
		}
	}
	return fmt.Errorf("watchdog: Server nach %s nicht wieder online — bitte prüfen!", timeout)
}

func (s *Scheduler) resolve(name string) (string, error) {
	if s.containers != nil {
		for _, c := range s.containers.Containers() {
			if c.Name == name || c.ID == name {
				return c.ID, nil
			}
		}
	}
	if name != "" {
		// fall back to the raw name — docker accepts names too
		return name, nil
	}
	return "", fmt.Errorf("kein Container angegeben")
}

// friendlyOutcome is the player-facing one-liner per routine kind.
func friendlyOutcome(kind string) string {
	switch kind {
	case "backup":
		return "Backup erstellt, der Server läuft wieder — viel Spaß!"
	case "announce-restart":
		return "Neustart fertig, der Server ist wieder da."
	case "host-reboot":
		return "Neustart eingeleitet — der Server ist in wenigen Minuten wieder da."
	default:
		return "Alles erledigt."
	}
}

// friendlySkipReason macht aus dem technischen Skip-Grund einen Spieler-Satz.
func friendlySkipReason(reason string) string {
	switch {
	case strings.Contains(reason, "Spieler online"):
		return "Es sind gerade Spieler online — der Lauf wurde verschoben, damit niemand rausfliegt."
	case strings.Contains(reason, "Wartungsfenster"):
		return "Gerade läuft eine Wartung — der Lauf wurde übersprungen."
	case strings.Contains(reason, "Minecraft-Update"):
		return "Gerade läuft ein Minecraft-Update — der Lauf wurde übersprungen."
	case strings.Contains(reason, "andere Aufgabe"):
		return "Am Server läuft gerade schon eine andere Aufgabe — dieser Lauf wurde übersprungen."
	default:
		return reason
	}
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// revertApplied is the fallback when the server does not come back after
// staged changes were applied: Stop → genau diesen Backup-Satz zurück →
// Start → Watchdog. Vorher blieb der Server in einer Absturzschleife
// liegen (WSL-Test 2026-11-10: eine für 1.21.11 gebaute Datei auf 26.3 →
// „Incompatible mods found!"), über Nacht bis der Admin aufwacht.
// Liefert immer einen Fehler — die Routine gilt als fehlgeschlagen, die
// Meldung sagt, ob der alte Stand wieder läuft.
func (s *Scheduler) revertApplied(ctx context.Context, id, label string, timeout time.Duration) error {
	cause := "Server kam mit den neuen Mod-Änderungen nicht hoch"
	if s.diagnose != nil {
		if d := s.diagnose(ctx); d != "" {
			cause += " (" + d + ")"
		}
	}
	rb, ok := s.applier.(StagedRollbacker)
	if !ok {
		return fmt.Errorf("%s — automatischer Rückfall nicht verfügbar, Rollback im Mods-Tab", cause)
	}
	s.log.Warn("server nach einspielen nicht online — rückfall", "label", label)
	if err := s.controller.StopContainer(ctx, id); err != nil {
		return fmt.Errorf("%s; Stopp für den Rückfall fehlgeschlagen: %w", cause, err)
	}
	n, rbErr := rb.RollbackLabel("server", label)
	if err := s.controller.StartContainer(ctx, id); err != nil {
		return fmt.Errorf("%s; Start nach dem Rückfall fehlgeschlagen: %w", cause, err)
	}
	if rbErr != nil {
		return fmt.Errorf("%s; Rückfall fehlgeschlagen: %v — bitte im Mods-Tab prüfen", cause, rbErr)
	}
	if err := s.watchdog(ctx, timeout); err != nil {
		return fmt.Errorf("%s; %d Änderung(en) automatisch zurückgenommen, aber der Server ist auch danach nicht online — bitte prüfen", cause, n)
	}
	return fmt.Errorf("%s — %d Änderung(en) automatisch zurückgenommen, der Server läuft wieder mit dem alten Stand", cause, n)
}
