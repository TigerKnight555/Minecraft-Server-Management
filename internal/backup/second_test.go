package backup

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
)

type containerList []collector.Container

func (c containerList) Containers() []collector.Container { return c }

func newSecond(t *testing.T, d *fakeDocker, configured bool) (*Second, <-chan events.Event) {
	t.Helper()
	list := containerList{{ID: "x", Name: "mc-backup"}}
	if configured {
		list = append(list, collector.Container{ID: "y", Name: "mc-backup2"})
	}
	s := NewSecond(d, list, "mc-backup2", testLogger())
	s.PollStep, s.Timeout = time.Millisecond, time.Second
	kv := map[string]string{}
	s.Get, s.Set = func(k string) string { return kv[k] }, func(k, v string) { kv[k] = v }
	s.Bus = events.New()
	ch, cancel := s.Bus.Subscribe(8)
	t.Cleanup(cancel)
	return s, ch
}

func (s *Second) waitIdle(t *testing.T) SecondStatus {
	t.Helper()
	for range 1000 {
		if st := s.Status(); !st.Running {
			return st
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("läuft noch")
	return SecondStatus{}
}

func TestSecondOnlyWhenConfigured(t *testing.T) {
	d := &fakeDocker{}
	s, _ := newSecond(t, d, false)
	s.AfterBackup(context.Background())
	if s.Status().Configured || s.Start(context.Background()) == nil || d.started {
		t.Error("ohne Container darf nichts laufen")
	}
	(*Second)(nil).AfterBackup(context.Background())
}

func TestSecondAfterBackupReportsOnceToAdmin(t *testing.T) {
	d := &fakeDocker{logs: "### msm-kopie-start\nmsm-kopie: nas\n### msm-kopie-start\nmsm-kopie: laufwerk\n"}
	s, ch := newSecond(t, d, true)
	run := newRunner(d)
	run.Second = s
	if _, err := run.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := s.waitIdle(t)
	if st.State != SelfOK || st.LastOK == nil {
		t.Fatalf("status = %+v", st)
	}
	d.mu.Lock()
	d.exitCode = 91
	d.mu.Unlock()
	for range 2 {
		s.AfterBackup(context.Background())
		st = s.waitIdle(t)
	}
	if st.State != SelfFailed || st.LastOK == nil || !strings.Contains(st.Message, "nicht eingehängt") {
		t.Errorf("status = %+v", st)
	}
	if ev := <-ch; !events.AdminOnly(ev.Type) {
		t.Errorf("%s geht an Spieler", ev.Type)
	}
	if e := event(ch); e != "" {
		t.Errorf("zweimal gemeldet: %s", e)
	}
	// gescheitertes Backup: nichts kopieren
	d.mu.Lock()
	d.exitCode = 1
	d.mu.Unlock()
	before := s.load().Time
	run.Run(context.Background())
	if !s.waitIdle(t).Time.Equal(before) {
		t.Error("nach gescheitertem Backup kopiert")
	}
}

func TestSecondResume(t *testing.T) {
	d := &fakeDocker{started: true}
	s, _ := newSecond(t, d, true)
	s.Resume(context.Background())
	if s.Status().Running {
		t.Error("ohne offenen Lauf nichts fortsetzen")
	}
	at := time.Now().Add(-time.Minute)
	s.save(secondState{Started: &at})
	s.Resume(context.Background())
	if st := s.waitIdle(t); st.State != SelfOK || s.load().Started != nil {
		t.Errorf("status = %+v", st)
	}
}
