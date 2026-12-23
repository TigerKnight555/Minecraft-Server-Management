package storage

import (
	"context"
	"testing"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
)

func TestPerfMinutesOutliveMinuteSamples(t *testing.T) {
	s := openTestDB(t)
	ctx := context.Background()
	old := time.Now().Add(-31 * 24 * time.Hour).Truncate(time.Minute)
	minute := func(at time.Time, players, cpu float64, mspt ...float64) {
		smp := []collector.Sample{{Series: "mc.players", Time: at, Value: players}, {Series: "jvm.thread.server.cpu", Time: at, Value: cpu}}
		for _, v := range mspt {
			smp = append(smp, collector.Sample{Series: "mc.mspt", Time: at, Value: v})
		}
		if err := s.WriteSamples(ctx, smp); err != nil {
			t.Fatal(err)
		}
	}
	minute(old, 3, 100, 49)
	minute(old.Add(time.Minute), 0, 1, 1)
	minute(old.Add(2*time.Minute), 2, 60)
	// Prune übernimmt die Minuten, bevor es die Messwerte löscht
	if err := s.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	s.db.QueryRow(`SELECT COUNT(*) FROM samples_minute`).Scan(&left)
	if left != 0 {
		t.Fatalf("%d Minutenwerte übrig", left)
	}
	now := time.Now().Truncate(time.Minute)
	minute(now, 1, 50, 20)
	got, err := s.PerfMinutes(ctx)
	if err != nil || len(got) != 3 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if !got[0].Time.Equal(old) || got[0].Players != 3 || *got[0].CPU != 100 || *got[0].MSPT != 49 || got[1].MSPT != nil || got[2].Players != 1 {
		t.Errorf("got %+v", got)
	}
	// die laufende Minute wächst noch
	minute(now, 1, 70, 40)
	if got, _ = s.PerfMinutes(ctx); len(got) != 3 || *got[2].MSPT != 30 {
		t.Errorf("laufende Minute nicht nachgezogen: %+v", got)
	}
	// nach einem Jahr ist Schluss
	s.db.Exec(`UPDATE perf_minutes SET ts = ts - ? WHERE players = 3`, 340*24*3600)
	s.Prune(ctx)
	if got, _ = s.PerfMinutes(ctx); len(got) != 2 {
		t.Errorf("nach einem Jahr: %+v", got)
	}
}

func TestPerfChanges(t *testing.T) {
	s := openTestDB(t)
	ctx := context.Background()
	for _, e := range [][2]string{
		{"server.props", "Sichtweite: 32 → 10"},
		{"server.props", "Höchstzahl der Spieler: 20 → 10"},
		{"server.props.failed", "nur die Spielerzahl kam nicht an"},
		{"rcon", "say Sichtweite: 3"},
		{"server.props", "Simulationsweite: 8"},
		{"server.props", "Sichtweite: 10 → 32"},
		{"server.props.failed", "startet nicht"},
	} {
		if err := s.Audit(ctx, e[0], e[1]); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.PerfChanges(ctx)
	if err != nil || len(got) != 2 || got[0].Text != "Sichtweite: 32 → 10" || got[1].Text != "Simulationsweite: 8" {
		t.Errorf("got %+v, %v", got, err)
	}
}
