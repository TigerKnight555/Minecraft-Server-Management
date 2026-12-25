package mcsettings_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mcsettings"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mock"
)

const mcID = "aaaa000000000000"

type rig struct {
	*mcsettings.Service
	docker           *mock.Docker
	rcon             *mock.RCON
	file             string
	starts, badStart int
	players          int
	env              []string
	started          time.Time
	reserved         atomic.Bool
	ev               <-chan events.Event
	kv               sync.Map
}

func newRig(t *testing.T) *rig {
	t.Helper()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError + 1}))
	dir := t.TempDir()
	data, err := mock.CreateFakeWorld(dir)
	if err != nil {
		t.Fatal(err)
	}
	g := &rig{docker: mock.NewDocker(), rcon: mock.NewRCON(), file: filepath.Join(data, "server.properties"), started: time.Unix(1000, 0)}
	g.docker.JobDir = dir
	restore := backup.NewRestore(g.docker, nil, "mc-restore", dir, log)
	restore.PollStep = time.Millisecond
	bus := events.New()
	ch, stop := bus.Subscribe(8)
	t.Cleanup(stop)
	g.ev = ch
	get := func(k string) string { v, _ := g.kv.Load(k); s, _ := v.(string); return s }
	set := func(k, v string) { g.kv.Store(k, v) }
	world := &backup.World{
		Restore: restore, Bus: bus, Log: log, Get: get, Set: set, DataDir: data,
		Reserve: func(string) (func(), error) {
			if !g.reserved.CompareAndSwap(false, true) {
				return nil, errors.New("belegt")
			}
			return func() { g.reserved.Store(false) }, nil
		},
		SetDown: func(bool) {},
		MC: func() collector.MCStatus {
			return collector.MCStatus{Time: time.Now(), Online: g.starts >= g.badStart, PlayersOnline: g.players}
		},
		Inspect: func(ctx context.Context) (collector.ContainerDetail, error) {
			det, err := g.docker.InspectContainer(ctx, mcID)
			det.Env, det.StartedAt = g.env, g.started
			return det, err
		},
		Start:       func(ctx context.Context) error { g.starts++; return g.docker.StartContainer(ctx, mcID) },
		Stop:        func(ctx context.Context) error { return g.docker.StopContainer(ctx, mcID) },
		WarnMinutes: 2, WarnStep: time.Millisecond, PollStep: time.Millisecond, OnlineTimeout: 50 * time.Millisecond,
	}
	g.Service = &mcsettings.Service{World: world, Exec: g.rcon.Exec, Bus: bus, Log: log, Get: get, Set: set}
	return g
}

func (g *rig) text(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(g.file)
	if err != nil {
		t.Fatal(err)
	}
	return "\n" + string(b)
}

func (g *rig) apply(t *testing.T, values map[string]string) mcsettings.Status {
	t.Helper()
	if _, err := g.Apply(context.Background(), values); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1000 && g.Active(); i++ {
		time.Sleep(2 * time.Millisecond)
	}
	if g.Active() || g.reserved.Load() {
		t.Fatal("läuft noch oder Sperre nicht frei")
	}
	return g.Progress()
}

func TestDifficultySurvivesRestart(t *testing.T) {
	g, ctx := newRig(t), context.Background()
	live := func() string { return g.Status(ctx).Difficulty }
	g.Exec(ctx, "difficulty normal")
	g.Keep(ctx)
	if live() != "normal" {
		t.Error("ohne Wahl in MSM darf nichts passieren")
	}
	if err := g.SetDifficulty(ctx, "hard; stop"); err == nil {
		t.Error("ungültiger Wert angenommen")
	}
	if err := g.SetDifficulty(ctx, "hard"); err != nil || live() != "hard" {
		t.Fatalf("%v, %s", err, live())
	}
	for i := 0; i < 500 && !strings.Contains(g.text(t), "\ndifficulty=hard\n"); i++ {
		time.Sleep(2 * time.Millisecond)
	}
	if !strings.Contains(g.text(t), "\ndifficulty=hard\n") {
		t.Error("nicht in der Datei")
	}
	// Neustart, Minecraft kommt mit dem alten Wert hoch
	g.started = g.started.Add(time.Minute)
	g.Exec(ctx, "difficulty easy")
	if g.Keep(ctx); live() != "hard" {
		t.Errorf("nach Neustart %s", live())
	}
	// im Spiel geändert: gilt, auch über den nächsten Neustart
	g.Exec(ctx, "difficulty peaceful")
	if g.Keep(ctx); live() != "peaceful" {
		t.Errorf("Änderung im Spiel überschrieben: %s", live())
	}
	g.started = g.started.Add(time.Minute)
	g.Exec(ctx, "difficulty easy")
	if g.Keep(ctx); live() != "peaceful" {
		t.Errorf("zweiter Neustart %s", live())
	}
	// ein Neustart durch MSM schreibt sie mit
	if g.apply(t, map[string]string{"max-players": "7"}); !strings.Contains(g.text(t), "\ndifficulty=peaceful\n") {
		t.Error("fehlt nach Apply in der Datei")
	}
}

func TestRules(t *testing.T) {
	g, ctx := newRig(t), context.Background()
	if _, err := g.SetRule(ctx, "keep_inventory", "false"); err != nil {
		t.Fatal(err)
	}
	for _, r := range g.Status(ctx).Rules {
		if r.ID == "keep_inventory" && r.Value != "false" {
			t.Errorf("%+v", r)
		}
	}
	for id, v := range map[string]string{"keep_inventory": "ja", "players_sleeping_percentage": "500", "op Steve": "true"} {
		if _, err := g.SetRule(ctx, id, v); err == nil {
			t.Errorf("%s=%s angenommen", id, v)
		}
	}
	// ältere Versionen: alter Name, andere Antwort; Unbekanntes fehlt
	g.Exec = func(_ context.Context, c string) (string, error) {
		switch c {
		case "gamerule keepInventory":
			return "Gamerule keepInventory is currently set to: true", nil
		case "difficulty":
			return "The difficulty is Hard", nil
		}
		return "Incorrect argument for command", nil
	}
	if st := g.Status(ctx); len(st.Rules) != 1 || st.Rules[0].Value != "true" || st.Difficulty != "hard" {
		t.Errorf("%+v", st.Rules)
	}
	g.Exec = func(context.Context, string) (string, error) { return "", errors.New("refused") }
	if st := g.Status(ctx); st.Online || len(st.Props) == 0 {
		t.Errorf("offline: %+v", st)
	}
	if _, err := g.SetRule(ctx, "pvp", "true"); !errors.Is(err, mcsettings.ErrOffline) {
		t.Errorf("err = %v", err)
	}
}

func TestApplyRestartsWithWarning(t *testing.T) {
	g := newRig(t)
	g.players = 1
	st := g.apply(t, map[string]string{"max-players": "7", "motd": "Grüße §aGrün 🎄\nZeile \\ 2", "view-distance": "10"})
	if !st.Last.OK || g.starts != 1 {
		t.Fatalf("%+v starts=%d", st.Last, g.starts)
	}
	text := g.text(t)
	if !strings.Contains(text, "\nmax-players=7\n") || !strings.Contains(text, `motd=Gr\u00FC\u00DFe \u00A7aGr\u00FCn \uD83C\uDF84\nZeile \\ 2`) {
		t.Errorf("Datei: %s", text)
	}
	for _, p := range g.Status(context.Background()).Props {
		if p.Key == "motd" && p.Value != "Grüße §aGrün 🎄\nZeile \\ 2" {
			t.Errorf("motd gelesen als %q", p.Value)
		}
	}
	said := strings.Join(g.rcon.Commands(), "|")
	if !strings.Contains(said, "in 2 Minute") || !strings.Contains(said, "save-all") {
		t.Errorf("gesagt: %s", said)
	}
	if ev := <-g.ev; ev.Type != events.TypeRoutineOK {
		t.Errorf("event = %s", ev.Type)
	}
}

func TestApplyRollsBackWhenServerDoesNotStart(t *testing.T) {
	g := newRig(t)
	before := g.text(t)
	g.badStart = 2 // erst der zweite Start klappt
	failed := ""
	g.Failed = func(reason string) { failed = reason }
	st := g.apply(t, map[string]string{"max-players": "7"})
	if st.Last.OK || !strings.Contains(st.Last.Message, "alten Einstellungen sind wieder da") || g.text(t) != before || g.starts != 2 {
		t.Errorf("%+v starts=%d\n%s", st.Last, g.starts, g.text(t))
	}
	if failed != st.Last.Message {
		t.Errorf("Audit erfährt nichts vom Fehlschlag: %q", failed)
	}
	if ev := <-g.ev; !events.AdminOnly(ev.Type) {
		t.Errorf("%s geht an Spieler", ev.Type)
	}
}

func TestApplyDescribesChange(t *testing.T) {
	g := newRig(t)
	g.docker.StopContainer(context.Background(), mcID)
	g.apply(t, map[string]string{"view-distance": "32"})
	changes, err := g.Apply(context.Background(), map[string]string{"view-distance": "12", "allow-flight": "true"})
	if err != nil || changes != "Sichtweite: 32 → 12, Fliegen erlauben: an" {
		t.Errorf("%q, %v", changes, err)
	}
	for i := 0; i < 1000 && g.Active(); i++ {
		time.Sleep(2 * time.Millisecond)
	}
}

func TestApplyWhileServerIsOff(t *testing.T) {
	g := newRig(t)
	g.docker.StopContainer(context.Background(), mcID)
	if st := g.apply(t, map[string]string{"allow-flight": "true"}); !st.Last.OK || g.starts != 0 || !strings.Contains(g.text(t), "\nallow-flight=true\n") {
		t.Errorf("%+v starts=%d", st.Last, g.starts)
	}
}

func TestApplyRejects(t *testing.T) {
	g, ctx := newRig(t), context.Background()
	g.env = []string{"VIEW_DISTANCE=10", "CUSTOM_SERVER_PROPERTIES=a=b\nallow-flight=false"}
	before := g.text(t)
	for _, v := range []map[string]string{
		{"max-players": "0"}, {"max-players": "x"}, {"view-distance": "12"}, {"allow-flight": "true"},
		{"motd": "a\nb\nc"}, {"motd": "a\x00"}, {"rcon.password": "x"}, {"level-seed": "1"}, {"max-players": "20"}, {},
	} {
		if _, err := g.Apply(ctx, v); err == nil {
			t.Errorf("%v angenommen", v)
		}
	}
	g.reserved.Store(true)
	if _, err := g.Apply(ctx, map[string]string{"max-players": "7"}); err == nil {
		t.Error("trotz Sperre gestartet")
	}
	if g.text(t) != before {
		t.Error("Datei verändert")
	}
	// das Image rührt die Datei nicht an, dann ist auch nichts festgelegt
	g.reserved.Store(false)
	g.env = []string{"VIEW_DISTANCE=10", "OVERRIDE_SERVER_PROPERTIES=false"}
	if st := g.apply(t, map[string]string{"view-distance": "12"}); !st.Last.OK {
		t.Errorf("%+v", st.Last)
	}
}

func TestResumeStartsServerAgain(t *testing.T) {
	g := newRig(t)
	g.Set("server.settings", `{"down":true}`)
	g.Resume(context.Background())
	if g.starts != 1 || g.reserved.Load() || strings.Contains(g.Get("server.settings"), `"down"`) {
		t.Errorf("starts=%d kv=%s", g.starts, g.Get("server.settings"))
	}
}
