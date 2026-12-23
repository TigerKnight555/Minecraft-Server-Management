package api

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/scheduler"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/storage"
)

// AdminStore is the persistence surface for Phase-2 features.
type AdminStore interface {
	Audit(ctx context.Context, action, detail string) error
	RecentAudit(ctx context.Context, before int64, limit int) ([]storage.AuditEntry, error)
	ListRoutines(ctx context.Context) ([]storage.Routine, error)
	GetRoutine(ctx context.Context, id int64) (storage.Routine, error)
	CreateRoutine(ctx context.Context, r storage.Routine) (int64, error)
	UpdateRoutine(ctx context.Context, r storage.Routine) error
	DeleteRoutine(ctx context.Context, id int64) error
	RecentRuns(ctx context.Context, limit int) ([]storage.RoutineRun, error)
	// Soll-Zustand (Phase 4.5): nur explizite Nutzer-Aktionen setzen ihn
	SetDesiredState(ctx context.Context, container, state string) error
	// Wartungsfenster (Phase 4.6)
	CreateWindow(ctx context.Context, w storage.MaintenanceWindow) (int64, error)
	ListWindows(ctx context.Context) ([]storage.MaintenanceWindow, error)
	EndWindowNow(ctx context.Context, id int64) error
	DeleteWindow(ctx context.Context, id int64) error
}

func (s *Server) audit(ctx context.Context, action, detail string) {
	if s.admin == nil {
		return
	}
	if err := s.admin.Audit(ctx, action, detail); err != nil {
		s.log.Error("audit write failed", "action", action, "err", err)
	}
}

// handleContainerAction is POST /api/containers/{name}/{action}.
// Only allowlisted containers may be controlled (MSM_MANAGED_CONTAINERS).
func (s *Server) handleContainerAction(w http.ResponseWriter, r *http.Request) {
	if s.controller == nil {
		httpError(w, http.StatusServiceUnavailable, "Container-Steuerung nicht konfiguriert")
		return
	}
	name := r.PathValue("name")
	action := r.PathValue("action")

	if !s.managed[name] {
		httpError(w, http.StatusForbidden, "Container nicht in der Verwaltungs-Allowlist (MSM_MANAGED_CONTAINERS)")
		return
	}
	var id string
	for _, c := range s.collector.Containers() {
		if c.Name == name {
			id = c.ID
			break
		}
	}
	if id == "" {
		httpError(w, http.StatusNotFound, "unbekannter Container")
		return
	}
	// ein Start mitten im Tausch ließe Minecraft in halbe Ordner schreiben
	if busy := s.serverRebuilt(); busy != "" && name == s.mcContainer {
		httpError(w, http.StatusConflict, busy+" — bitte warten, bis das fertig ist")
		return
	}

	var err error
	switch action {
	case "start":
		err = s.controller.StartContainer(r.Context(), id)
	case "stop":
		err = s.controller.StopContainer(r.Context(), id)
	case "restart":
		err = s.controller.RestartContainer(r.Context(), id)
	default:
		httpError(w, http.StatusBadRequest, "unbekannte Aktion")
		return
	}
	detail := fmt.Sprintf("container=%s", name)
	if err != nil {
		s.audit(r.Context(), "container."+action+".failed", detail+" err="+err.Error())
		s.log.Error("container action failed", "action", action, "container", name, "err", err)
		httpError(w, http.StatusBadGateway, "Aktion fehlgeschlagen: "+err.Error())
		return
	}
	// Nutzer-Intention persistieren: der Boot-Abgleich stellt genau diesen
	// Zustand nach jedem Host-Reboot wieder her (bewusst gestoppt bleibt aus)
	if s.admin != nil {
		desired := map[string]string{"start": "running", "restart": "running", "stop": "stopped"}[action]
		if err := s.admin.SetDesiredState(r.Context(), name, desired); err != nil {
			s.log.Error("soll-zustand speichern fehlgeschlagen", "container", name, "err", err)
		}
	}
	s.audit(r.Context(), "container."+action, detail)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListRoutines(w http.ResponseWriter, r *http.Request) {
	routines, err := s.admin.ListRoutines(r.Context())
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// next = nächster Lauf; fehlt bei abgeschalteten Routinen
	type routineView struct {
		storage.Routine
		Next   *time.Time `json:"next,omitempty"`
		Missed *time.Time `json:"missed,omitempty"` // wird nachgeholt
	}
	out := make([]routineView, 0, len(routines))
	for _, rt := range routines {
		v := routineView{Routine: rt}
		if next, ok := scheduler.NextRun(rt.Cron, time.Now()); ok && rt.Enabled {
			v.Next = &next
		}
		if s.sched != nil {
			if slot := s.sched.Missed(rt, time.Now()); !slot.IsZero() {
				v.Missed = &slot
			}
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func validateRoutine(rt *storage.Routine) string {
	rt.Name = strings.TrimSpace(rt.Name)
	rt.Payload = strings.TrimSpace(rt.Payload)
	if rt.Name == "" {
		return "Name fehlt"
	}
	if err := scheduler.ValidateCron(rt.Cron); err != nil {
		return "ungültiger Zeitplan: " + err.Error()
	}
	switch rt.Kind {
	case "rcon":
		if rt.Payload == "" {
			return "RCON-Befehl fehlt"
		}
	case "restart", "announce-restart":
		if rt.Payload == "" {
			return "Container-Name fehlt"
		}
		if rt.WarnMinutes < 0 || rt.WarnMinutes > 60 {
			return "Vorwarnzeit muss zwischen 0 und 60 Minuten liegen"
		}
	case "backup", "host-reboot":
		// Payload = Minecraft-Container (wird für Snapshot bzw. Reboot gestoppt)
		if rt.Payload == "" {
			return "Container-Name fehlt (der Minecraft-Container)"
		}
		if rt.WarnMinutes < 0 || rt.WarnMinutes > 60 {
			return "Vorwarnzeit muss zwischen 0 und 60 Minuten liegen"
		}
		if rt.Kind == "host-reboot" && (rt.ApplyStaged || rt.WatchdogMinutes != 0) {
			return "Update-Einspielen und Watchdog gehören zur Backup-Routine, nicht zum Host-Reboot"
		}
	default:
		return "unbekannter Typ (rcon, restart, announce-restart, backup, host-reboot)"
	}
	stage2OK := rt.Kind == "announce-restart" || rt.Kind == "backup" || rt.Kind == "host-reboot"
	if !stage2OK && (rt.SkipIfPlayersOnline || rt.WaitForEmpty || rt.ApplyStaged || rt.WatchdogMinutes != 0) {
		return "Bedingungen, Update-Einspielen und Watchdog gibt es nur bei angekündigtem Neustart, Backup und Host-Reboot"
	}
	if rt.CatchUp && !scheduler.CanCatchUp(rt.Kind) {
		return "Nachholen gibt es nur bei Backup und angekündigtem Neustart"
	}
	if rt.WatchdogMinutes < 0 || rt.WatchdogMinutes > 30 {
		return "Watchdog muss zwischen 0 und 30 Minuten liegen"
	}
	rt.WaitDeadline = strings.TrimSpace(rt.WaitDeadline)
	if rt.WaitDeadline != "" {
		if !rt.WaitForEmpty {
			return "Warte-Frist ohne 'auf leeren Server warten' ergibt keinen Sinn"
		}
		if _, err := time.Parse("15:04", rt.WaitDeadline); err != nil {
			return "Warte-Frist muss HH:MM sein (z. B. 06:00)"
		}
	}
	return ""
}

func (s *Server) handleCreateRoutine(w http.ResponseWriter, r *http.Request) {
	var rt storage.Routine
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&rt); err != nil {
		httpError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if msg := validateRoutine(&rt); msg != "" {
		httpError(w, http.StatusBadRequest, msg)
		return
	}
	id, err := s.admin.CreateRoutine(r.Context(), rt)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	rt.ID = id
	s.audit(r.Context(), "routine.create", rt.Name)
	s.reloadScheduler(r.Context())
	writeJSON(w, http.StatusCreated, rt)
}

func (s *Server) handleUpdateRoutine(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		httpError(w, http.StatusBadRequest, "invalid id")
		return
	}
	var rt storage.Routine
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&rt); err != nil {
		httpError(w, http.StatusBadRequest, "invalid json")
		return
	}
	rt.ID = id
	if msg := validateRoutine(&rt); msg != "" {
		httpError(w, http.StatusBadRequest, msg)
		return
	}
	if err := s.admin.UpdateRoutine(r.Context(), rt); err != nil {
		httpError(w, http.StatusNotFound, "Routine nicht gefunden")
		return
	}
	s.audit(r.Context(), "routine.update", rt.Name)
	s.reloadScheduler(r.Context())
	writeJSON(w, http.StatusOK, rt)
}

// routineName: im Audit hilft der Name, nicht die Nummer.
func (s *Server) routineName(ctx context.Context, id int64) string {
	if rt, err := s.admin.GetRoutine(ctx, id); err == nil && rt.Name != "" {
		return rt.Name
	}
	return strconv.FormatInt(id, 10)
}

func (s *Server) handleDeleteRoutine(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		httpError(w, http.StatusBadRequest, "invalid id")
		return
	}
	name := s.routineName(r.Context(), id)
	if err := s.admin.DeleteRoutine(r.Context(), id); err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r.Context(), "routine.delete", name)
	s.reloadScheduler(r.Context())
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleRunRoutine triggers a routine immediately, detached from the request
// so long announce sequences survive the HTTP round trip.
func (s *Server) handleRunRoutine(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		httpError(w, http.StatusBadRequest, "invalid id")
		return
	}
	if s.sched == nil {
		httpError(w, http.StatusServiceUnavailable, "Scheduler nicht aktiv")
		return
	}
	if rt, err := s.admin.GetRoutine(r.Context(), id); err == nil && scheduler.TouchesServer(rt.Kind) {
		if busy := s.sched.Busy(); busy != "" {
			httpError(w, http.StatusConflict, "es läuft gerade „"+busy+"“ — bitte warten, bis das fertig ist")
			return
		}
		if s.upgradeActive != nil && s.upgradeActive() {
			httpError(w, http.StatusConflict, "Minecraft-Update läuft — Routinen sind so lange gesperrt")
			return
		}
	}
	s.audit(r.Context(), "routine.run-now", s.routineName(r.Context(), id))
	go s.sched.RunNow(context.Background(), id)
	writeJSON(w, http.StatusAccepted, map[string]bool{"started": true})
}

// --- Wartungsfenster (Phase 4.6) ---

func (s *Server) handleListWindows(w http.ResponseWriter, r *http.Request) {
	windows, err := s.admin.ListWindows(r.Context())
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if windows == nil {
		windows = []storage.MaintenanceWindow{}
	}
	active := s.maintActive != nil && s.maintActive()
	writeJSON(w, http.StatusOK, map[string]any{"windows": windows, "active": active})
}

func (s *Server) handleCreateWindow(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  string `json:"name"`
		Start string `json:"start"` // "2026-07-19T09:00" (datetime-local)
		End   string `json:"end"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		httpError(w, http.StatusBadRequest, "Name fehlt")
		return
	}
	start, err1 := time.ParseInLocation("2006-01-02T15:04", req.Start, time.Local)
	end, err2 := time.ParseInLocation("2006-01-02T15:04", req.End, time.Local)
	if err1 != nil || err2 != nil {
		httpError(w, http.StatusBadRequest, "Start/Ende müssen als JJJJ-MM-TTTHH:MM kommen")
		return
	}
	if !end.After(start) {
		httpError(w, http.StatusBadRequest, "Ende muss nach dem Start liegen")
		return
	}
	if end.Before(time.Now()) {
		httpError(w, http.StatusBadRequest, "Fenster liegt komplett in der Vergangenheit")
		return
	}
	id, err := s.admin.CreateWindow(r.Context(), storage.MaintenanceWindow{Name: req.Name, Start: start, End: end})
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r.Context(), "maintenance.create", fmt.Sprintf("%s %s–%s", req.Name, start.Format("02.01. 15:04"), end.Format("15:04")))
	s.bus.Publish(events.Event{
		Type: events.TypeMaintAnnounce, Severity: events.SevInfo,
		Title: "Wartungsfenster angekündigt: " + req.Name,
		Message: fmt.Sprintf("Der Server ist am %s von %s bis %s offline.",
			start.Format("02.01.2006"), start.Format("15:04"), end.Format("15:04")),
	})
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

func (s *Server) windowName(ctx context.Context, id int64) string {
	windows, _ := s.admin.ListWindows(ctx)
	for _, w := range windows {
		if w.ID == id && w.Name != "" {
			return w.Name
		}
	}
	return strconv.FormatInt(id, 10)
}

func (s *Server) handleEndWindow(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		httpError(w, http.StatusBadRequest, "invalid id")
		return
	}
	name := s.windowName(r.Context(), id)
	if err := s.admin.EndWindowNow(r.Context(), id); err != nil {
		httpError(w, http.StatusNotFound, "Fenster nicht gefunden oder schon beendet")
		return
	}
	s.audit(r.Context(), "maintenance.end-now", name)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteWindow(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		httpError(w, http.StatusBadRequest, "invalid id")
		return
	}
	name := s.windowName(r.Context(), id)
	if err := s.admin.DeleteWindow(r.Context(), id); err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r.Context(), "maintenance.delete", name)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleListPlayers returns the restorable players (playerdata scan +
// usercache names) for the restore dropdown.
func (s *Server) handleListPlayers(w http.ResponseWriter, r *http.Request) {
	players, err := backup.ListPlayers(s.mcDataDir)
	if err != nil {
		s.log.Error("player list failed", "err", err)
		httpError(w, http.StatusInternalServerError, "Spielerliste nicht lesbar: "+err.Error())
		return
	}
	if players == nil {
		players = []backup.Player{}
	}
	writeJSON(w, http.StatusOK, players)
}

// handleListSnapshots lists all backups (?refresh=1 = nicht aus dem Merker).
func (s *Server) handleListSnapshots(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	src, ok := s.restoreFrom(w, r.URL.Query().Get("target"))
	if !ok {
		return
	}
	list, err := src.Snapshots(ctx, r.URL.Query().Get("refresh") == "1")
	if err != nil {
		s.log.Error("snapshot list failed", "err", err)
		httpError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// handlePlayerVersions lists the states of one player across all backups.
func (s *Server) handlePlayerVersions(w http.ResponseWriter, r *http.Request) {
	uuid := r.URL.Query().Get("uuid")
	if !backup.ValidUUID(uuid) {
		httpError(w, http.StatusBadRequest, "ungültige Spieler-UUID")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	src, ok := s.restoreFrom(w, r.URL.Query().Get("target"))
	if !ok {
		return
	}
	versions, err := src.Versions(ctx, uuid)
	if err != nil {
		s.log.Error("player versions failed", "uuid", uuid, "err", err)
		httpError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, versions)
}

// handleRestoreTestStatus / handleRestoreTestStart: Restore-Test.
func (s *Server) handleSelfBackupStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.selfBackup.Status())
}

func (s *Server) handleRestoreTestStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.restoreTest.Status())
}

func (s *Server) handleRestoreTestStart(w http.ResponseWriter, r *http.Request) {
	// überlebt den Request: der Test dauert Minuten
	if err := s.restoreTest.Start(context.WithoutCancel(r.Context())); err != nil {
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	s.audit(r.Context(), "backup.restoretest", "von Hand gestartet")
	writeJSON(w, http.StatusAccepted, s.restoreTest.Status())
}

// playerName resolves a UUID via the usercache ("" = unbekannt).
func (s *Server) playerName(uuid string) string {
	players, err := backup.ListPlayers(s.mcDataDir)
	if err != nil {
		return ""
	}
	for _, p := range players {
		if strings.EqualFold(p.UUID, uuid) {
			return p.Name
		}
	}
	return ""
}

// handleRestorePlayer restores one player's data file from the chosen
// backup (snapshot leer = neuestes). Synchronous — the browser waits.
func (s *Server) handleRestorePlayer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UUID     string `json:"uuid"`
		Snapshot string `json:"snapshot"`
		Target   string `json:"target"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid json")
		return
	}
	// Eingabefehler sind kein Restore-Fehlschlag: 400, kein Discord-Alarm
	if !backup.ValidUUID(req.UUID) {
		httpError(w, http.StatusBadRequest, "ungültige Spieler-UUID (erwartet Format mit Bindestrichen, z. B. 069a79f4-44e9-4726-a5be-fca90e38aaf5)")
		return
	}
	if req.Snapshot != "" && !backup.ValidSnapshot(req.Snapshot) {
		httpError(w, http.StatusBadRequest, "ungültige Backup-ID")
		return
	}
	src, ok := s.restoreFrom(w, req.Target)
	if !ok {
		return
	}
	name := s.playerName(req.UUID)
	who := req.UUID
	if name != "" {
		who = name
		// online überschriebe der Server die Datei beim nächsten Speichern
		if slices.Contains(s.collector.Snapshot().MC.Players, name) {
			httpError(w, http.StatusConflict, name+" ist gerade online — der Spieler muss zuerst den Server verlassen")
			return
		}
	}
	detail := "spieler=" + who + " uuid=" + req.UUID + " backup=" + cmp.Or(req.Snapshot, "latest") + targetDetail(req.Target)
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Minute)
	defer cancel()
	msg, err := src.RestorePlayer(ctx, req.UUID, req.Snapshot)
	if err != nil {
		s.audit(r.Context(), "backup.restore.failed", detail+" err="+err.Error())
		s.bus.Publish(events.Event{
			Type: events.TypeRestoreFailed, Severity: events.SevError,
			Title:   "⚠️ Spielerstand-Wiederherstellung fehlgeschlagen",
			Message: "Info für den Admin — Details unten.",
			Fields:  []events.Field{{Name: "Spieler", Value: who}, {Name: "Details", Value: err.Error()}},
		})
		httpError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.audit(r.Context(), "backup.restore", detail)
	s.bus.Publish(events.Event{
		Type: events.TypeRestoreOK, Severity: events.SevSuccess,
		Title:   "♻️ Spielerstand wiederhergestellt",
		Message: "Ein Spielerstand wurde aus dem Backup zurückgeholt.",
		Fields:  []events.Field{{Name: "Spieler", Value: who}, {Name: "Details", Value: msg}},
	})
	writeJSON(w, http.StatusOK, map[string]string{"message": msg})
}

func (s *Server) handleRecentRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := s.admin.RecentRuns(r.Context(), 50)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if runs == nil {
		runs = []storage.RoutineRun{}
	}
	writeJSON(w, http.StatusOK, runs)
}

// handleAudit returns 200 entries, newest first; ?before=<id> blättert zurück.
func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	entries, err := s.admin.RecentAudit(r.Context(), before, 200)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if entries == nil {
		entries = []storage.AuditEntry{}
	}
	writeJSON(w, http.StatusOK, entries)
}

func (s *Server) reloadScheduler(ctx context.Context) {
	if s.sched == nil {
		return
	}
	if err := s.sched.Reload(ctx); err != nil {
		s.log.Error("scheduler reload failed", "err", err)
	}
}
