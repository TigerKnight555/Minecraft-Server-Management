package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/players"
)

func (s *Server) handlePlayers(w http.ResponseWriter, r *http.Request) {
	st, err := s.players.Status(r.Context())
	if err != nil {
		s.log.Error("player lists unreadable", "err", err)
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// handlePlayerChange ändert einen Spieler oder schaltet die Whitelist
// (whitelist-on trägt vorher die Namen aus add ein).
func (s *Server) handlePlayerChange(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string   `json:"action"`
		Name   string   `json:"name"`
		Reason string   `json:"reason"`
		Add    []string `json:"add"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "ungültige Eingabe")
		return
	}
	// halb eingetragene Listen vermeiden, wenn der Browser abbricht
	ctx := context.WithoutCancel(r.Context())
	detail := req.Action
	var err error
	switch req.Action {
	case "whitelist-on":
		var added []string
		added, err = s.players.Whitelist(ctx, true, req.Add)
		names := strings.Join(added, ", ")
		if names != "" && err != nil { // eingetragen sind sie trotzdem
			s.audit(r.Context(), "player", "whitelist-add "+names)
		} else if names != "" {
			detail += ": " + names
		}
	case "whitelist-off":
		_, err = s.players.Whitelist(ctx, false, nil)
	default:
		err = s.players.Change(ctx, req.Action, req.Name, req.Reason)
		detail += " " + req.Name
		if reason := strings.TrimSpace(req.Reason); reason != "" {
			detail += ": " + reason
		}
	}
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, players.ErrOffline) {
			code = http.StatusServiceUnavailable
		}
		httpError(w, code, err.Error())
		return
	}
	s.audit(r.Context(), "player", detail)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
