package mock

import (
	"context"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/perfreport"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/storage"
)

// PerfMinutes spielt Abende vor und nach einer Änderung der Sichtweite vor.
func (s *Store) PerfMinutes(context.Context) ([]perfreport.Minute, error) {
	var out []perfreport.Minute
	for _, e := range []struct {
		days, minutes, players int
		cpu, mspt              float64
	}{
		{20, 400, 1, 58, 28}, {19, 200, 2, 58, 28}, {18, 179, 3, 100, 49}, {17, 152, 4, 100, 63}, {16, 206, 5, 100, 69},
		{6, 120, 1, 41, 19}, {5, 95, 3, 72, 31}, {4, 61, 4, 88, 42}, {3, 12, 5, 90, 44},
	} {
		start := time.Now().Add(-time.Duration(e.days) * 24 * time.Hour)
		for i := range e.minutes {
			out = append(out, perfreport.Minute{Time: start.Add(time.Duration(i) * time.Minute), Players: e.players, CPU: &e.cpu, MSPT: &e.mspt})
		}
	}
	return out, nil
}

func (s *Store) PerfChanges(context.Context) ([]perfreport.Change, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	demo := perfreport.Change{ID: -1, Time: time.Now().Add(-10 * 24 * time.Hour), Text: "Sichtweite: 32 → 10, Simulationsweite: 16 → 8"}
	return append([]perfreport.Change{demo}, storage.PerfChangesFrom(s.AuditLog)...), nil
}
