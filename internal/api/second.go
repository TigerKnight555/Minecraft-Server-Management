package api

import (
	"net/http"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
)

func (s *Server) handleSecondStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.second.Status())
}

func (s *Server) handleSecondStart(w http.ResponseWriter, r *http.Request) {
	if err := s.second.Start(r.Context()); err != nil {
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	s.audit(r.Context(), "backup.second", "von Hand gestartet")
	writeJSON(w, http.StatusAccepted, s.second.Status())
}

// restoreFrom picks the archive to restore from: "" = NAS, "second" = zweites
// Backup-Ziel. false = Antwort ist schon geschrieben.
func (s *Server) restoreFrom(w http.ResponseWriter, target string) (*backup.Restore, bool) {
	switch {
	case target == "":
		return s.restore, true
	case target != "second":
		httpError(w, http.StatusBadRequest, "unbekanntes Backup-Ziel")
	case !s.restore.SecondAvailable():
		httpError(w, http.StatusConflict, "MSM kann noch nicht vom zweiten Ziel wiederherstellen. Führe einmal auf dem Server aus: "+backup.SecondSetupCommand)
	default:
		return s.restore.Second, true
	}
	return nil, false
}

func targetDetail(target string) string {
	if target == "" {
		return ""
	}
	return " ziel=" + target
}
