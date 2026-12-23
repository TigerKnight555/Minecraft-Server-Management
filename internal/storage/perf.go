package storage

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/perfreport"
)

// perfRetention: Minuten mit Spielern bleiben ein Jahr, damit ein Vergleich vor
// und nach einer Änderung nicht am Ende der Minutenwerte (30 Tage) scheitert.
const perfRetention = 365 * 24 * time.Hour

func (s *SQLite) migratePerf() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS perf_minutes (
	ts      INTEGER PRIMARY KEY, -- unix seconds, truncated to the minute
	players INTEGER NOT NULL,
	cpu     REAL, -- Server-Thread
	mspt    REAL
);`)
	return err
}

// keepPerf übernimmt neue Minuten mit Spielern aus den Minutenwerten, beim
// ersten Mal alle vorhandenen. Die letzten Minuten werden noch einmal gelesen,
// weil Messwerte leicht verspätet ankommen.
func (s *SQLite) keepPerf(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
INSERT OR REPLACE INTO perf_minutes(ts, players, cpu, mspt)
SELECT p.ts, CAST(ROUND(p.value) AS INTEGER), c.value, m.value
FROM samples_minute p
LEFT JOIN samples_minute c ON c.series = 'jvm.thread.server.cpu' AND c.ts = p.ts
LEFT JOIN samples_minute m ON m.series = 'mc.mspt' AND m.ts = p.ts
WHERE p.series = 'mc.players' AND p.value >= 0.5
  AND p.ts >= (SELECT COALESCE(MAX(ts), 0) FROM perf_minutes) - 300`)
	return err
}

// PerfMinutes liefert alle Minuten mit Spielern, älteste zuerst.
func (s *SQLite) PerfMinutes(ctx context.Context) ([]perfreport.Minute, error) {
	if err := s.keepPerf(ctx); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT ts, players, cpu, mspt FROM perf_minutes ORDER BY ts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []perfreport.Minute
	for rows.Next() {
		var ts int64
		var m perfreport.Minute
		var cpu, mspt sql.NullFloat64
		if err := rows.Scan(&ts, &m.Players, &cpu, &mspt); err != nil {
			return nil, err
		}
		m.Time = time.Unix(ts, 0)
		if cpu.Valid {
			m.CPU = &cpu.Float64
		}
		if mspt.Valid {
			m.MSPT = &mspt.Float64
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// PerfChanges liefert die Änderungen an Sicht- und Simulationsweite des letzten
// Jahres, älteste zuerst.
func (s *SQLite) PerfChanges(ctx context.Context) ([]perfreport.Change, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, ts, action, detail FROM audit_log
WHERE action IN (?, ?) AND ts >= ? ORDER BY id`, ActionServerProps, ActionServerPropsFailed, time.Now().Add(-perfRetention).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var log []AuditEntry
	for rows.Next() {
		var e AuditEntry
		var ts int64
		if err := rows.Scan(&e.ID, &ts, &e.Action, &e.Detail); err != nil {
			return nil, err
		}
		e.Time = time.Unix(ts, 0)
		log = append(log, e)
	}
	return PerfChangesFrom(log), rows.Err()
}

const (
	ActionServerProps       = "server.props"
	ActionServerPropsFailed = "server.props.failed" // die Änderung davor gilt nicht
)

// PerfChangesFrom sucht im Audit (älteste zuerst) die Änderungen, die Leistung
// kosten oder bringen. Zurückgenommene fehlen.
func PerfChangesFrom(log []AuditEntry) []perfreport.Change {
	var out []perfreport.Change
	last := false // gehört der letzte Eintrag von server.props zu out?
	for _, e := range log {
		switch e.Action {
		case ActionServerPropsFailed:
			if last {
				out = out[:len(out)-1]
			}
			last = false
		case ActionServerProps:
			last = strings.Contains(e.Detail, "Sichtweite: ") || strings.Contains(e.Detail, "Simulationsweite: ")
			if last {
				out = append(out, perfreport.Change{ID: e.ID, Time: e.Time, Text: e.Detail})
			}
		}
	}
	return out
}
