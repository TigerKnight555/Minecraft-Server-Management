package api

import "net/http"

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
