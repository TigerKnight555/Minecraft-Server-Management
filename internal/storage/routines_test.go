package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestCatchUpColumns(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	backup, _ := s.CreateRoutine(ctx, Routine{Name: "b", Cron: "0 4 * * *", Kind: "backup", Enabled: true})
	restart, _ := s.CreateRoutine(ctx, Routine{Name: "r", Cron: "0 5 * * *", Kind: "announce-restart", Enabled: true})
	// Stand vor v1.16.0 nachstellen
	for _, c := range []string{"catch_up", "settled"} {
		if _, err := s.db.Exec("ALTER TABLE routines DROP COLUMN " + c); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	for range 2 { // der zweite Start ändert nichts mehr
		if s, err = Open(path); err != nil {
			t.Fatal(err)
		}
		b, _ := s.GetRoutine(ctx, backup)
		r, _ := s.GetRoutine(ctx, restart)
		if !b.CatchUp || r.CatchUp || time.Since(b.Settled) > time.Minute {
			t.Fatalf("%+v %+v", b, r)
		}
		defer s.Close()
	}

	old := time.Unix(1000, 0)
	settled := func() bool { r, _ := s.GetRoutine(ctx, backup); return r.Settled.Equal(old) }
	b, _ := s.GetRoutine(ctx, backup)
	s.SettleRoutine(ctx, backup, old)
	b.Name, b.WarnMinutes = "neu", 3
	if err := s.UpdateRoutine(ctx, b); err != nil || !settled() {
		t.Error("Umbenennen vergisst den verpassten Lauf", err)
	}
	b.Cron = "0 6 * * *"
	if err := s.UpdateRoutine(ctx, b); err != nil || settled() {
		t.Error("neuer Zeitplan würde alte Termine nachholen", err)
	}
	s.SettleRoutine(ctx, backup, old)
	b.CatchUp = false
	s.UpdateRoutine(ctx, b)
	if r, _ := s.GetRoutine(ctx, backup); r.CatchUp || settled() || r.Cron != "0 6 * * *" || r.Name != "neu" {
		t.Errorf("%+v", r)
	}
}
