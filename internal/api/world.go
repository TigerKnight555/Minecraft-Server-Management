package api

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
)

func (s *Server) handleWorldStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.world.Status())
}

// handleWorldReset resets the whole world to one backup (läuft im
// Hintergrund weiter; der Fortschritt steht im Status).
func (s *Server) handleWorldReset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Snapshot string `json:"snapshot"`
		Target   string `json:"target"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil || !backup.ValidSnapshot(req.Snapshot) {
		httpError(w, http.StatusBadRequest, "ungültige Backup-ID")
		return
	}
	src, ok := s.restoreFrom(w, req.Target)
	if !ok {
		return
	}
	list, err := src.Snapshots(r.Context(), false)
	if err != nil {
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	for _, snap := range list {
		if snap.ID == req.Snapshot {
			s.worldAction(w, r, "backup.world.reset", "backup="+snap.ID+targetDetail(req.Target), func(ctx context.Context) error { return s.world.Begin(ctx, src, snap) })
			return
		}
	}
	httpError(w, http.StatusNotFound, "dieses Backup gibt es nicht mehr — bitte die Liste neu laden")
}

func (s *Server) handleWorldUndo(w http.ResponseWriter, r *http.Request) {
	s.worldAction(w, r, "backup.world.undo", "", s.world.Undo)
}

func (s *Server) handleWorldDiscard(w http.ResponseWriter, r *http.Request) {
	s.worldAction(w, r, "backup.world.discard", "", s.world.Discard)
}

func (s *Server) worldAction(w http.ResponseWriter, r *http.Request, action, detail string, run func(context.Context) error) {
	// überlebt den Request: der Browser darf zugehen
	if err := run(context.WithoutCancel(r.Context())); err != nil {
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	s.audit(r.Context(), action, detail)
	writeJSON(w, http.StatusAccepted, s.world.Status())
}
