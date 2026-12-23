package backup_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mock"
)

// deadNAS: Docker kann mc-restore nicht starten, weil der NAS-Ordner fehlt.
type deadNAS struct {
	*mock.Docker
	dead string
	log  string // ersetzt die Ausgabe von mc-restore2
}

func (d *deadNAS) StartContainer(ctx context.Context, id string) error {
	if id == d.dead {
		return errors.New("bind source path does not exist: /mnt/mc-backups")
	}
	return d.Docker.StartContainer(ctx, id)
}

func (d *deadNAS) TailLogs(ctx context.Context, id string, n int) (string, error) {
	if d.log != "" && id == "mc-restore2" {
		return d.log, nil
	}
	return d.Docker.TailLogs(ctx, id, n)
}

type all struct{ *mock.Docker }

func (a all) Containers() []collector.Container {
	l, _ := a.ListContainers(context.Background())
	return l
}

func secondRig(t *testing.T) (*rig, *deadNAS, *backup.Second) {
	t.Helper()
	g := newRig(t)
	d := &deadNAS{Docker: g.docker, dead: "mc-restore"}
	r := backup.NewRestore(d, all{g.docker}, "mc-restore", g.dir, g.Log)
	r.PollStep = time.Millisecond
	kv := map[string]string{}
	c := backup.NewSecond(d, all{g.docker}, "mc-backup2", g.Log)
	c.PollStep, c.Bus = time.Millisecond, events.New()
	c.Get, c.Set = func(k string) string { return kv[k] }, func(k, v string) { kv[k] = v }
	r.AddSecond(backup.SecondRestoreContainer, c)
	g.Restore = r
	return g, d, c
}

// NAS weg: alles bis zum Rückgängigmachen läuft über das zweite Ziel.
func TestWorldFromSecondTargetWithDeadNAS(t *testing.T) {
	g, _, c := secondRig(t)
	ctx := context.Background()
	if !c.Status().Restore {
		t.Fatal("Wiederherstellen nicht angeboten")
	}
	if _, err := g.Restore.Snapshots(ctx, true); err == nil {
		t.Fatal("totes NAS lesbar")
	}
	list, err := g.Restore.Second.Snapshots(ctx, true)
	if err != nil || len(list) == 0 {
		t.Fatal(list, err)
	}
	if err := g.Begin(ctx, g.Restore.Second, list[0]); err != nil {
		t.Fatal(err)
	}
	if st := g.wait(t); !st.Last.OK || g.read() != "" || st.Rescue == nil {
		t.Fatalf("%+v", st.Last)
	}
	if err := g.Undo(ctx); err != nil {
		t.Fatal(err)
	}
	if st := g.wait(t); !st.Last.OK || g.read() != "alt" {
		t.Fatalf("%+v", st.Last)
	}
	for _, a := range g.docker.ActionLog() {
		if a == "start:mc-restore" {
			t.Error("mc-restore gestartet")
		}
	}
}

// Startet ein Container nicht, übernimmt der andere die reinen Dateiarbeiten.
func TestFileJobsUseOtherContainer(t *testing.T) {
	g, d, _ := secondRig(t)
	d.log = "### msm-restore-job\n### msm-job-ende\n"
	if err := g.Restore.Script(context.Background(), "true\n", "test"); err != nil {
		t.Error(err)
	}
	d.dead = "mc-restore2"
	ctx := context.Background()
	list, err := g.Restore.Snapshots(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	g.Begin(ctx, g.Restore.Second, list[0])
	if st := g.wait(t); st.Last.OK || g.read() != "alt" || !strings.Contains(st.Last.Message, "nichts verändert") {
		t.Errorf("%+v", st.Last)
	}
}

func TestSecondTargetNotMounted(t *testing.T) {
	g, d, _ := secondRig(t)
	d.log = "### msm-restore-job\nmsm-ziel: fehlt\n"
	if _, err := g.Restore.Second.Snapshots(context.Background(), true); err == nil {
		t.Error("leeres Ziel gilt als lesbar")
	}
}

// Kopieren und Lesen vom zweiten Ziel schließen sich aus.
func TestCopyBlocksRestore(t *testing.T) {
	g, _, c := secondRig(t)
	ctx := context.Background()
	c.PollStep = 300 * time.Millisecond
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	const id = "0123456789abcdef"
	if _, err := g.Restore.Second.Snapshots(ctx, true); err == nil || !strings.Contains(err.Error(), "Kopie") {
		t.Errorf("err = %v", err)
	}
	if err := g.Begin(ctx, g.Restore.Second, backup.Snapshot{ID: id}); err == nil || g.Active() {
		t.Errorf("err = %v", err)
	}
	for i := 0; i < 500 && c.Status().Running; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := g.Restore.Second.Snapshots(ctx, true); err != nil {
		t.Error(err)
	}
}
