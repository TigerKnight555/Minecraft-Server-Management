package backup_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mock"
)

const mcID = "aaaa000000000000"

type rig struct {
	*backup.World
	docker   *mock.Docker
	dir      string
	starts   int
	badStart int // so viele Starts kommen nicht hoch
	players  int
	said     []string
	reserved bool
	ev       <-chan events.Event
}

func newRig(t *testing.T) *rig {
	t.Helper()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError + 1}))
	g := &rig{docker: mock.NewDocker(), dir: t.TempDir()}
	g.docker.JobDir, g.docker.Delay = g.dir, 0
	restore := backup.NewRestore(g.docker, nil, "mc-restore", g.dir, log)
	restore.PollStep = time.Millisecond
	bus := events.New()
	ch, stop := bus.Subscribe(8)
	t.Cleanup(stop)
	g.ev = ch
	kv := map[string]string{}
	g.World = &backup.World{
		Restore: restore, Bus: bus, Log: log,
		Get: func(k string) string { return kv[k] }, Set: func(k, v string) { kv[k] = v },
		Reserve: func(string) (func(), error) {
			if g.reserved {
				return nil, errors.New("belegt")
			}
			g.reserved = true
			return func() { g.reserved = false }, nil
		},
		SetDown: func(bool) {}, DataDir: filepath.Join(g.dir, "data"),
		MC: func() collector.MCStatus {
			return collector.MCStatus{Time: time.Now(), Online: g.starts > g.badStart, PlayersOnline: g.players}
		},
		Inspect: func(ctx context.Context) (collector.ContainerDetail, error) {
			return g.docker.InspectContainer(ctx, mcID)
		},
		Start:       func(ctx context.Context) error { g.starts++; return g.docker.StartContainer(ctx, mcID) },
		Stop:        func(ctx context.Context) error { return g.docker.StopContainer(ctx, mcID) },
		Exec:        func(_ context.Context, c string) error { g.said = append(g.said, c); return nil },
		WarnMinutes: 2, WarnStep: time.Millisecond, PollStep: time.Millisecond, OnlineTimeout: 50 * time.Millisecond,
	}
	g.write(t, "alt")
	return g
}

func (g *rig) marker() string { return filepath.Join(g.dir, "data", "world", "stand.txt") }

func (g *rig) write(t *testing.T, s string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(g.marker()), 0o755)
	if err := os.WriteFile(g.marker(), []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// read: "" = die Welt aus dem Backup (die hat keine stand.txt)
func (g *rig) read() string { b, _ := os.ReadFile(g.marker()); return string(b) }

func (g *rig) wait(t *testing.T) backup.WorldStatus {
	t.Helper()
	for i := 0; i < 1000 && g.Active(); i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if g.Active() || g.reserved {
		t.Fatal("läuft noch oder Sperre nicht freigegeben")
	}
	return g.Status()
}

func (g *rig) running() bool {
	d, _ := g.docker.InspectContainer(context.Background(), mcID)
	return d.Running
}

var snap = backup.Snapshot{ID: "ab12cd34", Time: time.Date(2026, 12, 20, 4, 0, 0, 0, time.Local), Size: 1 << 30}

func TestWorldResetUndoDiscard(t *testing.T) {
	g, ctx := newRig(t), context.Background()
	g.players = 1
	if err := g.Begin(ctx, g.Restore, snap); err != nil {
		t.Fatal(err)
	}
	if err := g.Begin(ctx, g.Restore, snap); err == nil {
		t.Error("zweiter Lauf angenommen")
	}
	st := g.wait(t)
	if !st.Last.OK || !strings.Contains(st.Last.Message, "20.12.2026") || g.read() != "" || !g.running() {
		t.Fatalf("%+v, stand %q", st.Last, g.read())
	}
	if len(g.said) != 3 || !strings.Contains(g.said[0], "2 Minute(n)") || g.said[2] != "save-all" {
		t.Errorf("Warnungen = %q", g.said)
	}
	if st.Rescue == nil || !st.Rescue.Backup.Equal(snap.Time) {
		t.Fatalf("rescue = %+v", st.Rescue)
	}
	if ev := <-g.ev; events.AdminOnly(ev.Type) {
		t.Error("Spieler müssen vom Zurücksetzen erfahren")
	}
	if err := g.Begin(ctx, g.Restore, snap); err == nil {
		t.Error("die Original-Welt würde überschrieben")
	}

	if err := g.Undo(ctx); err != nil {
		t.Fatal(err)
	}
	if st := g.wait(t); !st.Last.OK || st.Rescue != nil || g.read() != "alt" || !g.running() {
		t.Errorf("undo: %+v, stand %q", st, g.read())
	}

	g.Begin(ctx, g.Restore, snap)
	g.wait(t)
	if err := g.Discard(ctx); err != nil {
		t.Fatal(err)
	}
	if st := g.wait(t); st.Rescue != nil || g.read() != "" {
		t.Errorf("discard: %+v", st)
	}
	if g.Undo(ctx) == nil {
		t.Error("undo ohne Rettungskopie")
	}
}

func TestWorldResetServerDoesNotStart(t *testing.T) {
	g := newRig(t)
	g.badStart = 1
	g.Begin(context.Background(), g.Restore, snap)
	st := g.wait(t)
	if st.Last.OK || !strings.Contains(st.Last.Message, "vorherige Welt ist wieder da") || st.Rescue != nil || g.read() != "alt" || !g.running() {
		t.Errorf("%+v, stand %q", st, g.read())
	}
	if ev := <-g.ev; !events.AdminOnly(ev.Type) {
		t.Errorf("%s geht an Spieler", ev.Type)
	}
}

func TestWorldResetStoppedServerStaysOff(t *testing.T) {
	g := newRig(t)
	g.docker.StopContainer(context.Background(), mcID)
	g.Begin(context.Background(), g.Restore, snap)
	if st := g.wait(t); !st.Last.OK || g.starts != 0 || g.running() || g.read() != "" {
		t.Errorf("%+v starts=%d", st.Last, g.starts)
	}
}

func TestWorldResetFailsBeforeTouchingServer(t *testing.T) {
	g := newRig(t)
	g.reserved = true
	if g.Begin(context.Background(), g.Restore, snap) == nil || g.Active() {
		t.Error("trotz Sperre gestartet")
	}
	g.reserved = false
	g.Stop = func(context.Context) error { return errors.New("klemmt") }
	g.Begin(context.Background(), g.Restore, snap)
	st := g.wait(t)
	if st.Last.OK || !strings.Contains(st.Last.Message, "unverändert") || g.read() != "alt" || st.Rescue != nil {
		t.Errorf("%+v", st)
	}
	if _, err := os.Stat(filepath.Join(g.dir, "welt-neu")); err == nil {
		t.Error("halb aufgebaute Welt liegt noch da")
	}
}

func TestWorldResume(t *testing.T) {
	g := newRig(t)
	ctx := context.Background()
	g.docker.StopContainer(ctx, mcID)
	g.Set("backup.world", `{"down":true}`)
	// Abbruch zwischen den beiden Umbenennungen
	os.Rename(filepath.Join(g.dir, "data", "world"), filepath.Join(g.dir, "welt-vorher"))
	os.MkdirAll(filepath.Join(g.dir, "welt-neu", "data", "world"), 0o755)
	g.docker.JobDir = g.dir
	g.Resume(ctx)
	if g.read() != "alt" || !g.running() || g.Status().Rescue != nil {
		t.Errorf("stand %q, läuft %v, %+v", g.read(), g.running(), g.Status())
	}
	if _, err := os.Stat(filepath.Join(g.dir, "welt-neu")); err == nil {
		t.Error("welt-neu liegt noch da")
	}
}

func TestDataVersion(t *testing.T) {
	dir := t.TempDir()
	if backup.DataVersion(dir) != 0 {
		t.Error("ohne level.dat unbekannt")
	}
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	z.Write([]byte("\x0a\x00\x00\x0a\x00\x04Data\x03\x00\x0bDataVersion\x00\x00\x12\x34\x00\x00"))
	z.Close()
	os.WriteFile(filepath.Join(dir, "level.dat"), b.Bytes(), 0o644)
	if v := backup.DataVersion(dir); v != 0x1234 {
		t.Errorf("version = %x", v)
	}
}
