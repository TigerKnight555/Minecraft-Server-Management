package api

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/jvmstats"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/perfreport"
)

// PerfSource liefert den Leistungs-Stand (jvmstats.Monitor).
type PerfSource interface {
	Current() jvmstats.Status
	Lags(ctx context.Context, since time.Time, limit int) ([]jvmstats.LagEvent, error)
}

const maxLags = 500

// handlePerf: aktueller Stand — Kacheln, Top-15-Thread-Gruppen, Verfügbarkeit.
func (s *Server) handlePerf(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.perf.Current())
}

// handlePerfLags: /api/perf/lags?days=7 — Lag-Protokoll, neueste zuerst.
func (s *Server) handlePerfLags(w http.ResponseWriter, r *http.Request) {
	days := 7
	if d := r.URL.Query().Get("days"); d != "" {
		n, err := strconv.Atoi(d)
		if err != nil || n < 1 || n > 30 {
			httpError(w, http.StatusBadRequest, "invalid days parameter")
			return
		}
		days = n
	}
	since := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	lags, err := s.perf.Lags(r.Context(), since, maxLags)
	if err != nil {
		s.log.Error("lag query failed", "err", err)
		httpError(w, http.StatusInternalServerError, "query failed")
		return
	}
	if lags == nil {
		lags = []jvmstats.LagEvent{}
	}
	writeJSON(w, http.StatusOK, lags)
}

// PerfHistory liefert die Daten für die Auswertung nach Spielerzahl.
type PerfHistory interface {
	PerfMinutes(ctx context.Context) ([]perfreport.Minute, error)
	PerfChanges(ctx context.Context) ([]perfreport.Change, error)
}

// handlePerfReport: /api/perf/report?change=ID — Auswertung nach Spielerzahl
// und Vergleich vor/nach einer Änderung (ohne ID: die neueste).
func (s *Server) handlePerfReport(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("change"), 10, 64)
	minutes, err := s.perfHistory.PerfMinutes(r.Context())
	if err == nil {
		var changes []perfreport.Change
		if changes, err = s.perfHistory.PerfChanges(r.Context()); err == nil {
			writeJSON(w, http.StatusOK, perfreport.Build(minutes, changes, s.distances(r.Context()), time.Now(), id))
			return
		}
	}
	s.log.Error("perf report failed", "err", err)
	httpError(w, http.StatusInternalServerError, "Die Auswertung ist gerade nicht lesbar")
}

// distances liest Sicht- und Simulationsweite für den Rat in der Auswertung.
func (s *Server) distances(ctx context.Context) (out perfreport.Settings) {
	if s.serverSettings == nil {
		return out
	}
	props, err := s.serverSettings.Values(ctx)
	if err != nil {
		s.log.Warn("server settings not readable for perf report", "err", err)
		return out
	}
	for _, p := range props {
		n, err := strconv.Atoi(p.Value)
		if err != nil {
			continue
		}
		switch p.Key {
		case "view-distance":
			out.View = &perfreport.Setting{Value: n, Locked: p.Locked}
		case "simulation-distance":
			out.Simulation = &perfreport.Setting{Value: n, Locked: p.Locked}
		}
	}
	return out
}
