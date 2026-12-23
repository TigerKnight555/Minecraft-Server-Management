package scheduler

import (
	"context"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/storage"
)

// Verpasste Läufe nachholen: MSM war zur geplanten Zeit aus, der Lauf wurde
// übersprungen oder mittendrin abgebrochen. Fehlgeschlagene Läufe zählen
// nicht, die sind gemeldet.
const (
	catchUpQuiet = 10 * time.Minute // so lange muss der Server leer sein
	catchUpAhead = 2 * time.Hour    // so nah am nächsten eigenen Termin lohnt es nicht
	catchUpClear = 30 * time.Minute // so viel Abstand zu anderen Server-Routinen
	catchUpGrace = 2 * time.Minute  // erst dann gilt ein Termin als verpasst

	downKey = "routine.down" // Container, den eine Routine gestoppt hat
)

// CanCatchUp: Ein Host-Reboot könnte sich endlos wiederholen, ein
// RCON-Befehl passt meist nur zu seiner Uhrzeit.
func CanCatchUp(kind string) bool { return kind == "backup" || kind == "announce-restart" }

// SetStateReader wires reading back what SetStateStore persisted.
func (s *Scheduler) SetStateReader(get func(key string) string) { s.stateGet = get }

// Missed returns the latest slot of a routine that still has to be caught up
// (zero = keiner).
func (s *Scheduler) Missed(r storage.Routine, now time.Time) time.Time {
	if !r.Enabled || !r.CatchUp || !CanCatchUp(r.Kind) || r.Settled.IsZero() || s.Busy() == r.Name {
		return time.Time{}
	}
	sched, err := cron.ParseStandard(r.Cron)
	if err != nil {
		return time.Time{}
	}
	var slot time.Time
	for next, n := sched.Next(r.Settled), 0; !next.IsZero() && next.Before(now.Add(-catchUpGrace)) && n < 100_000; n++ {
		slot, next = next, sched.Next(next)
	}
	return slot
}

// RunCatchUp läuft neben dem Zeitplan.
func (s *Scheduler) RunCatchUp(ctx context.Context) {
	s.emptySince = time.Now()
	if s.stateGet != nil && s.stateGet(downKey) != "" {
		s.resuming = time.Now()
		s.expectedDown.Store(true) // kein Fehlalarm, MSM startet ihn gleich
	}
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.resumeServer(ctx)
			s.catchUp(ctx, time.Now())
		}
	}
}

func (s *Scheduler) backupRunning(ctx context.Context) bool {
	b, ok := s.backup.(interface{ Running(context.Context) bool })
	return ok && b.Running(ctx)
}

// catchUp ist ein Takt: holt höchstens einen Lauf nach.
func (s *Scheduler) catchUp(ctx context.Context, now time.Time) {
	if s.mcStatus == nil {
		return
	}
	st := s.mcStatus()
	// nach dem Hochfahren sollen Spieler erst einmal beitreten können
	cameUp := st.Online && !s.wasOnline
	s.wasOnline = st.Online
	if st.PlayersOnline > 0 {
		s.emptySince = time.Time{}
		return
	}
	if s.emptySince.IsZero() || cameUp {
		s.emptySince = now
	}
	if now.Sub(s.emptySince) < catchUpQuiet || s.Busy() != "" ||
		s.maintActive != nil && s.maintActive() || s.upgradeBusy != nil && s.upgradeBusy() {
		return
	}
	routines, err := s.store.ListRoutines(ctx)
	if err != nil {
		s.log.Error("catch-up: list routines failed", "err", err)
		return
	}
	for _, r := range routines {
		slot := s.Missed(r, now)
		if slot.IsZero() || !s.roomFor(r, routines, now) {
			continue
		}
		if s.containerRunning(r.Payload) {
			// fährt hoch oder antwortet nicht: Dann ist auch unbekannt, wer spielt
			if !st.Online || now.Sub(st.Time) > 2*time.Minute {
				continue
			}
		} else if r.Kind != "backup" {
			continue // einen absichtlich gestoppten Server nicht starten
		}
		if s.backupRunning(ctx) {
			return // der abgebrochene Lauf sichert noch
		}
		// Vorher abhaken: Reißt der Lauf MSM mit, gibt es keine Schleife.
		if err := s.store.SettleRoutine(ctx, r.ID, now); err != nil {
			s.log.Error("catch-up: settle failed", "routine", r.Name, "err", err)
			return
		}
		run := r
		run.WarnMinutes, run.WaitForEmpty, run.SkipIfPlayersOnline = 0, false, true
		s.log.Info("catching up routine", "name", r.Name, "slot", slot)
		if s.run(ctx, run, slot) { // jemand kam dazwischen
			if err := s.store.SettleRoutine(ctx, r.ID, r.Settled); err != nil {
				s.log.Error("catch-up: unsettle failed", "routine", r.Name, "err", err)
			}
		}
		s.emptySince = time.Time{}
		return
	}
}

// roomFor: genug Abstand zum eigenen und zu anderen Terminen am Server.
func (s *Scheduler) roomFor(r storage.Routine, all []storage.Routine, now time.Time) bool {
	for _, o := range all {
		gap := catchUpClear
		if o.ID == r.ID {
			gap = catchUpAhead
		} else if !o.Enabled || !TouchesServer(o.Kind) {
			continue
		}
		if next, ok := NextRun(o.Cron, now); ok && next.Sub(now) < gap {
			return false
		}
	}
	return true
}

// stopServer merkt sich den Stopp, damit resumeServer den Server auch dann
// wieder startet, wenn MSM bis zum Start nicht durchhält.
func (s *Scheduler) stopServer(ctx context.Context, id, name string) error {
	s.setState(downKey, name)
	if err := s.controller.StopContainer(ctx, id); err != nil {
		if ctx.Err() == nil {
			s.setState(downKey, "")
		}
		return err
	}
	return nil
}

func (s *Scheduler) startServer(ctx context.Context, id string) error {
	err := s.controller.StartContainer(ctx, id)
	if err == nil {
		s.setState(downKey, "")
	}
	return err
}

func (s *Scheduler) setState(key, value string) {
	if s.stateSet != nil {
		s.stateSet(key, value)
	}
}

// resumeServer beendet, was ein abgebrochener Lauf offen ließ: Minecraft ist
// gestoppt und niemand startet es mehr. Ein noch laufendes Backup darf erst
// fertig werden.
func (s *Scheduler) resumeServer(ctx context.Context) {
	if s.stateGet == nil {
		return
	}
	name := s.stateGet(downKey)
	if name == "" && !s.resuming.IsZero() && s.Busy() == "" &&
		(s.mcStatus != nil && s.mcStatus().Online || time.Since(s.resuming) > catchUpQuiet) {
		s.resuming = time.Time{}
		s.expectedDown.Store(false)
	}
	if name == "" || s.Busy() != "" || s.backupRunning(ctx) {
		return
	}
	if s.upgradeBusy != nil && s.upgradeBusy() || s.maintActive != nil && s.maintActive() {
		return
	}
	id, err := s.resolve(name)
	if err != nil {
		return
	}
	if s.containerRunning(name) {
		s.setState(downKey, "")
		return
	}
	if err := s.startServer(ctx, id); err != nil {
		s.log.Error("start after interrupted routine failed", "container", name, "err", err)
		return
	}
	s.resuming = time.Now()
	s.log.Info("server started after interrupted routine", "container", name)
}
