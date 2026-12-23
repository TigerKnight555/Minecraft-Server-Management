package scheduler

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mock"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/storage"
)

type busyBackup struct {
	fakeBackup
	running bool
	during  func()
}

func (b *busyBackup) Running(context.Context) bool { return b.running }
func (b *busyBackup) Run(ctx context.Context) (string, error) {
	if b.during != nil {
		b.during()
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return b.fakeBackup.Run(ctx)
}

type catchRig struct {
	*Scheduler
	store   *mock.Store
	docker  *mock.Docker
	rcon    *mock.RCON
	players atomic.Int32
	online  atomic.Bool
	backup  *busyBackup
	kv      map[string]string
	id      int64
	now     time.Time
}

// newCatchRig: Backup um 4 Uhr, zuletzt gestern erledigt, jetzt ist es 14 Uhr.
func newCatchRig(t *testing.T, mut func(*storage.Routine)) *catchRig {
	t.Helper()
	g := &catchRig{kv: map[string]string{}, backup: &busyBackup{}}
	g.Scheduler, g.store, g.docker, g.rcon = setup(t)
	g.containers = &fakeResolver{state: "running"}
	g.now = time.Date(2026, 12, 23, 14, 0, 0, 0, time.Local)
	g.online.Store(true)
	g.SetMCStatus(func() collector.MCStatus {
		return collector.MCStatus{Time: g.now, Online: g.online.Load(), PlayersOnline: int(g.players.Load())}
	})
	g.SetBackupRunner(g.backup)
	g.SetStateStore(func(k, v string) { g.kv[k] = v })
	g.SetStateReader(func(k string) string { return g.kv[k] })
	r := storage.Routine{Name: "Nacht", Cron: "0 4 * * *", Kind: "backup", Payload: "mc-fabric", Enabled: true, CatchUp: true,
		WarnMinutes: 5, WaitForEmpty: true, Settled: g.now.Add(-24 * time.Hour)}
	if mut != nil {
		mut(&r)
	}
	g.id, _ = g.store.CreateRoutine(context.Background(), r)
	return g
}

// pass: so viele Minuten vergehen.
func (g *catchRig) pass(minutes int) {
	for range minutes {
		g.now = g.now.Add(time.Minute)
		g.catchUp(context.Background(), g.now)
	}
}

func (g *catchRig) runs() []storage.RoutineRun {
	runs, _ := g.store.RecentRuns(context.Background(), 10)
	return runs
}

func (g *catchRig) missed() time.Time {
	r, _ := g.store.GetRoutine(context.Background(), g.id)
	return g.Missed(r, g.now)
}

func TestCatchUpWaitsForEmptyServer(t *testing.T) {
	g := newCatchRig(t, nil)
	if got := g.missed(); got.Hour() != 4 || got.Day() != 23 {
		t.Fatalf("missed = %v", got)
	}
	g.players.Store(1)
	g.pass(30)
	g.players.Store(0)
	g.pass(10)
	g.players.Store(1) // kurz bevor es losgeht, kommt jemand
	g.pass(1)
	g.players.Store(0)
	g.pass(10)
	if len(g.runs()) != 0 {
		t.Fatalf("zu früh: %+v", g.runs())
	}
	g.pass(1)
	runs := g.runs()
	if len(runs) != 1 || !runs[0].OK || !strings.HasPrefix(runs[0].Message, "nachgeholt (geplant 23.12. 04:00): ") {
		t.Fatalf("runs = %+v", runs)
	}
	if said := strings.Join(g.rcon.Commands(), "|"); strings.Contains(said, "say") {
		t.Errorf("auf leerem Server gewarnt: %s", said)
	}
	if g.pass(60); len(g.runs()) != 1 || !g.missed().IsZero() {
		t.Errorf("doppelt nachgeholt: %+v", g.runs())
	}
}

func TestQuietTimeStartsWhenServerIsUp(t *testing.T) {
	g := newCatchRig(t, nil)
	g.online.Store(false)
	g.pass(9)
	g.online.Store(true)
	if g.pass(10); len(g.runs()) != 0 {
		t.Errorf("Hochfahren zählt als Ruhezeit: %+v", g.runs())
	}
	if g.pass(1); len(g.runs()) != 1 {
		t.Errorf("%+v", g.runs())
	}
}

func TestCatchUpHoldsBack(t *testing.T) {
	yes := func() bool { return true }
	for name, prep := range map[string]func(*catchRig){
		"aus":               func(g *catchRig) { g.store.Routines[0].CatchUp = false },
		"Routine aus":       func(g *catchRig) { g.store.Routines[0].Enabled = false },
		"nichts verpasst":   func(g *catchRig) { g.store.Routines[0].Settled = g.now.Add(-time.Hour) },
		"nächster Lauf nah": func(g *catchRig) { g.store.Routines[0].Cron = "0 4,16 * * *" },
		"andere Routine nah": func(g *catchRig) {
			g.store.CreateRoutine(context.Background(), storage.Routine{Name: "Reboot", Cron: "35 14 * * *", Kind: "host-reboot", Enabled: true})
		},
		"Wartung":           func(g *catchRig) { g.SetMaintenanceCheck(yes) },
		"Minecraft-Update":  func(g *catchRig) { g.SetUpgradeCheck(yes) },
		"Backup läuft noch": func(g *catchRig) { g.backup.running = true },
		"Server fährt hoch": func(g *catchRig) { g.online.Store(false) },
		"Host-Reboot":       func(g *catchRig) { g.store.Routines[0].Kind = "host-reboot" },
		"Neustart, Server aus": func(g *catchRig) {
			g.store.Routines[0].Kind = "announce-restart"
			g.containers = &fakeResolver{state: "exited"}
		},
		"andere Aufgabe": func(g *catchRig) { g.Reserve("Welt zurücksetzen") },
	} {
		g := newCatchRig(t, nil)
		prep(g)
		g.pass(20)
		if len(g.runs()) != 0 || len(g.docker.ActionLog()) != 0 {
			t.Errorf("%s: %+v %v", name, g.runs(), g.docker.ActionLog())
		}
	}
}

// Gestoppter Server: Backup ja, starten nein.
func TestCatchUpBackupLeavesStoppedServerOff(t *testing.T) {
	g := newCatchRig(t, nil)
	g.containers = &fakeResolver{state: "exited"}
	g.online.Store(false)
	g.pass(12)
	if len(g.runs()) != 1 || len(g.docker.ActionLog()) != 0 {
		t.Errorf("%+v %v", g.runs(), g.docker.ActionLog())
	}
}

func TestSkippedRunIsCaughtUpFailedIsNot(t *testing.T) {
	g := newCatchRig(t, func(r *storage.Routine) { r.SkipIfPlayersOnline = true; r.WaitForEmpty = false })
	g.players.Store(2)
	g.RunNow(context.Background(), g.id)
	if g.missed().IsZero() {
		t.Error("übersprungener Lauf gilt als erledigt")
	}
	g.players.Store(0)
	g.backup.err = context.DeadlineExceeded
	g.pass(60)
	if runs := g.runs(); len(runs) != 2 || runs[0].OK || !g.missed().IsZero() {
		t.Errorf("Fehler wird wiederholt: %+v", runs)
	}
}

// Jemand kommt zwischen Prüfung und Stopp: später noch einmal, ohne Meldung.
func TestCatchUpRetriesWhenPlayerJoinsLate(t *testing.T) {
	g := newCatchRig(t, nil)
	bus := events.New()
	ch, stop := bus.Subscribe(4)
	defer stop()
	g.SetBus(bus)
	asked := 0
	g.SetMCStatus(func() collector.MCStatus {
		st := collector.MCStatus{Time: g.now, Online: true}
		if asked++; g.Busy() != "" && len(g.runs()) == 0 {
			st.PlayersOnline = 1
		}
		return st
	})
	g.pass(11)
	if runs := g.runs(); len(runs) != 1 || !strings.Contains(runs[0].Message, "übersprungen") || g.missed().IsZero() {
		t.Fatalf("%+v", runs)
	}
	if g.pass(12); len(g.runs()) != 2 || !g.missed().IsZero() {
		t.Errorf("%+v", g.runs())
	}
	if len(ch) != 0 {
		t.Errorf("Discord-Meldung: %+v", <-ch)
	}
}

// MSM wird mitten im Backup beendet: Der Server kommt wieder hoch, der Lauf
// gilt als verpasst.
func TestInterruptedBackupResumes(t *testing.T) {
	g := newCatchRig(t, func(r *storage.Routine) { r.WarnMinutes = 0; r.WaitForEmpty = false })
	ctx, cancel := context.WithCancel(context.Background())
	g.backup.during = cancel
	g.controller = ctxController{g.docker}
	g.RunNow(ctx, g.id)
	if g.kv[downKey] != "mc-fabric" || len(g.runs()) != 0 || g.missed().IsZero() {
		t.Fatalf("kv=%v runs=%+v missed=%v", g.kv, g.runs(), g.missed())
	}
	// neuer Start von MSM
	g.containers = &fakeResolver{state: "exited"}
	g.backup.during, g.backup.running = nil, true
	g.resumeServer(context.Background())
	if n := len(g.docker.ActionLog()); n != 1 {
		t.Fatalf("gestartet, während das Backup läuft: %v", g.docker.ActionLog())
	}
	g.backup.running = false
	g.resumeServer(context.Background())
	if log := g.docker.ActionLog(); len(log) != 2 || log[1] != "start:abc123" || g.kv[downKey] != "" {
		t.Errorf("%v kv=%v", log, g.kv)
	}
}

// ctxController scheitert wie das echte Docker an einem abgebrochenen ctx.
type ctxController struct{ *mock.Docker }

func (c ctxController) StartContainer(ctx context.Context, id string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return c.Docker.StartContainer(ctx, id)
}
