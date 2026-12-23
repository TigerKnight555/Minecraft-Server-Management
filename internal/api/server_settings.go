package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mcsettings"
)

// serverRebuilt nennt den laufenden Vorgang, der den Server gerade stoppt und
// startet ("" = keiner). Eingriffe von außen kämen ihm in die Quere.
func (s *Server) serverRebuilt() string {
	switch {
	case s.world.Active():
		return "die Welt wird gerade zurückgesetzt"
	case s.serverSettings.Active():
		return "die Server-Einstellungen werden gerade geändert"
	}
	return ""
}

// handleServerSettings: ?progress=1 liefert nur den Ablauf, ohne den Server
// zu fragen (für die Anzeige während des Neustarts).
func (s *Server) handleServerSettings(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("progress") != "" {
		writeJSON(w, http.StatusOK, s.serverSettings.Progress())
		return
	}
	writeJSON(w, http.StatusOK, s.serverSettings.Status(r.Context()))
}

// handleServerLive ändert Schwierigkeit oder eine Spielregel, ohne Neustart.
func (s *Server) handleServerLive(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID    string `json:"id"` // "difficulty" oder Spielregel
		Value string `json:"value"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "ungültige Eingabe")
		return
	}
	// ein Browser-Abbruch soll das Speichern der Schwierigkeit nicht kappen
	ctx := context.WithoutCancel(r.Context())
	label, err := "Schwierigkeit", error(nil)
	if req.ID == "difficulty" {
		err = s.serverSettings.SetDifficulty(ctx, req.Value)
	} else {
		var rule mcsettings.Rule
		rule, err = s.serverSettings.SetRule(ctx, req.ID, req.Value)
		label = rule.Label
	}
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, mcsettings.ErrOffline) {
			code = http.StatusServiceUnavailable
		}
		httpError(w, code, err.Error())
		return
	}
	s.audit(r.Context(), "server.live", label+": "+req.Value)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleServerProps schreibt server.properties und startet den Server neu
// (läuft im Hintergrund weiter; der Fortschritt steht im Status).
func (s *Server) handleServerProps(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Values map[string]string `json:"values"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "ungültige Eingabe")
		return
	}
	if s.maintActive != nil && s.maintActive() {
		httpError(w, http.StatusConflict, "Wartungsfenster aktiv — Neustart jetzt nicht möglich")
		return
	}
	changes, err := s.serverSettings.Apply(context.WithoutCancel(r.Context()), req.Values)
	if err != nil {
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	s.audit(r.Context(), "server.props", changes)
	writeJSON(w, http.StatusAccepted, s.serverSettings.Progress())
}
