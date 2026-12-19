package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mods"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/packpub"
)

// handleModpackStatus liefert den letzten Modrinth-Modpack-Stand fürs Dashboard.
func (s *Server) handleModpackStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.modpack.Status())
}

// handleModsList returns the cached entries of a profile (runs a check first
// if the cache is empty).
func (s *Server) handleModsList(w http.ResponseWriter, r *http.Request) {
	profile := r.URL.Query().Get("profile")
	if profile == "" {
		profile = "server"
	}
	entries := s.modmgr.Entries(profile)
	if entries == nil {
		entries = []mods.Entry{}
	}
	if profile == mods.ProfileClient && s.basepack != nil {
		entries = s.decorateClient(entries)
	}
	writeJSON(w, http.StatusOK, entries)
}

func (s *Server) mcVersion() string {
	if s.collector != nil {
		if v := s.collector.MCVersion(); v != "" {
			return v
		}
	}
	return s.fallbackMCVersion
}

// handleModsCheck runs a Modrinth update check for one profile.
func (s *Server) handleModsCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Profile string `json:"profile"`
	}
	json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req)
	if req.Profile == "" {
		req.Profile = "server"
	}
	version := s.mcVersion()
	if version == "" {
		// lieber ehrlich ablehnen als mit leerer Version "alles aktuell" melden
		httpError(w, http.StatusConflict, "Minecraft-Version unbekannt (Server startet noch?) — Check in 1–2 Minuten wiederholen")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	entries, err := s.modmgr.CheckUpdates(ctx, req.Profile, version)
	if err != nil {
		s.log.Error("mod check failed", "profile", req.Profile, "err", err)
		httpError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.audit(r.Context(), "mods.check", req.Profile)
	writeJSON(w, http.StatusOK, entries)
}

// handleModsStage downloads selected updates into staging.
func (s *Server) handleModsStage(w http.ResponseWriter, r *http.Request) {
	if s.upgradeRunning(w) {
		return
	}
	var req struct {
		Profile   string   `json:"profile"`
		Filenames []string `json:"filenames"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Profile == "" {
		req.Profile = "server"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	n, err := s.modmgr.Stage(ctx, req.Profile, req.Filenames)
	if err != nil {
		s.audit(r.Context(), "mods.stage.failed", fmt.Sprintf("profile=%s err=%s", req.Profile, err))
		httpError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.audit(r.Context(), "mods.stage", fmt.Sprintf("profile=%s count=%d", req.Profile, n))
	writeJSON(w, http.StatusOK, map[string]int{"staged": n})
}

// handleModsApply swaps staged files in and — for the server profile —
// restarts the Minecraft container so the new mods load.
func (s *Server) handleModsApply(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Profile string `json:"profile"`
		Restart bool   `json:"restart"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if s.upgradeRunning(w) {
		return
	}
	if req.Profile == "" {
		req.Profile = "server"
	}
	if req.Restart && req.Profile == mods.ProfileServer && s.sched != nil {
		s.startAnnouncedApply(w, r)
		return
	}
	label, n, err := s.modmgr.ApplyStaged(req.Profile)
	if err != nil {
		s.audit(r.Context(), "mods.apply.failed", fmt.Sprintf("profile=%s err=%s", req.Profile, err))
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	s.audit(r.Context(), "mods.apply", fmt.Sprintf("profile=%s count=%d backup=%s", req.Profile, n, label))
	s.bus.Publish(events.Event{
		Type: events.TypeModsApplied, Severity: events.SevSuccess,
		Title: "🔧 Server-Mods aktualisiert",
		Fields: []events.Field{
			{Name: "Profil", Value: req.Profile},
			{Name: "Anzahl", Value: fmt.Sprint(n)},
			{Name: "Backup", Value: label},
		},
	})

	restarted := false
	if req.Restart && req.Profile == "server" && s.controller != nil {
		for _, ct := range s.collector.Containers() {
			if s.managed[ct.Name] && ct.Name == s.mcContainer {
				if err := s.controller.RestartContainer(r.Context(), ct.ID); err != nil {
					s.audit(r.Context(), "container.restart.failed", "container="+ct.Name+" err="+err.Error())
					httpError(w, http.StatusBadGateway, "Mods eingesetzt, aber Neustart fehlgeschlagen: "+err.Error())
					return
				}
				s.audit(r.Context(), "container.restart", "container="+ct.Name+" (mod apply)")
				restarted = true
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"applied": n, "backup": label, "restarted": restarted})
}

// handleModsRollback restores the newest backup set.
func (s *Server) handleModsRollback(w http.ResponseWriter, r *http.Request) {
	if s.upgradeRunning(w) {
		return
	}
	var req struct {
		Profile string `json:"profile"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Profile == "" {
		req.Profile = "server"
	}
	n, err := s.modmgr.Rollback(req.Profile)
	if err != nil {
		s.audit(r.Context(), "mods.rollback.failed", fmt.Sprintf("profile=%s err=%s", req.Profile, err))
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	s.audit(r.Context(), "mods.rollback", fmt.Sprintf("profile=%s restored=%d", req.Profile, n))
	s.bus.Publish(events.Event{
		Type: events.TypeModsRollback, Severity: events.SevWarn,
		Title: "↩️ Mod-Update zurückgenommen",
		Fields: []events.Field{
			{Name: "Profil", Value: req.Profile},
			{Name: "Wiederhergestellt", Value: fmt.Sprint(n)},
		},
	})
	writeJSON(w, http.StatusOK, map[string]int{"restored": n})
}

// handlePublishClientPack verschickt das Client-Paket sofort (Knopf im
// Mods-Tab). ?channel=dropbox|modrinth wählt einen Kanal, ohne Parameter
// alle eingerichteten. Der Knopf erzwingt den Versand auch bei
// unverändertem Inhalt.
func (s *Server) handlePublishClientPack(w http.ResponseWriter, r *http.Request) {
	channel := r.URL.Query().Get("channel")
	switch channel {
	case "", "dropbox", "modrinth":
	default:
		httpError(w, http.StatusBadRequest, "unbekannter Versandweg "+channel)
		return
	}
	if !s.packs.Ready(channel) {
		msg := packpub.ErrNotReady.Error()
		switch channel {
		case "dropbox":
			msg = "Dropbox nicht konfiguriert — App-Key/Secret/Refresh-Token im Einstellungen-Tab hinterlegen"
		case "modrinth":
			msg = "Modrinth-Modpack nicht eingerichtet — Projekt und Token im Einstellungen-Tab hinterlegen"
		}
		httpError(w, http.StatusConflict, msg)
		return
	}
	if s.packs.Busy() {
		httpError(w, http.StatusConflict, "das Client-Paket wird gerade schon verschickt — die Meldung kommt gleich in Discord")
		return
	}
	var names []string
	label := "alle"
	if channel != "" {
		names = []string{channel}
		label = channel
	}
	s.audit(r.Context(), "mods.publish", "client-pack versand gestartet ("+label+")")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
		defer cancel()
		if err := s.publishPack(ctx, names, true); err != nil {
			s.audit(ctx, "mods.publish.failed", err.Error())
		} else {
			s.audit(ctx, "mods.publish.ok", "client-pack veröffentlicht ("+label+")")
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{
		"message": "Versand gestartet — das Ergebnis kommt als Discord-Meldung (und ins Audit-Log).",
	})
}

// handleVersionUpgrade kicks off the one-click MC version bump. Läuft
// asynchron; Fortschritt via Status-Endpoint + Discord-Meldungen.
func (s *Server) handleVersionUpgrade(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if s.maintActive != nil && s.maintActive() {
		httpError(w, http.StatusConflict, "Wartungsfenster aktiv — Upgrade danach starten")
		return
	}
	if err := s.upgrader.Start(req.Version); err != nil {
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	s.audit(r.Context(), "version.upgrade", "ziel="+req.Version)
	writeJSON(w, http.StatusAccepted, map[string]string{
		"message": "Update auf " + req.Version + " gestartet — Fortschritt siehe Kachel und Discord.",
	})
}

func (s *Server) handleVersionUpgradeStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": s.upgrader.Status()})
}

// handleVersionWatch returns the last readiness check.
func (s *Server) handleVersionWatch(w http.ResponseWriter, r *http.Request) {
	last := s.watcher.Last()
	if last == nil {
		writeJSON(w, http.StatusOK, map[string]any{"checked": nil})
		return
	}
	writeJSON(w, http.StatusOK, last)
}

// handleVersionWatchCheck triggers a readiness check now. Optionaler Body
// {"version":"…"} wählt die Zielversion (leer = neueste).
func (s *Server) handleVersionWatchCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Version string `json:"version"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			httpError(w, http.StatusBadRequest, "invalid json")
			return
		}
	}
	target := strings.TrimSpace(req.Version)
	version := s.mcVersion()
	if version == "" {
		httpError(w, http.StatusConflict, "Minecraft-Version unbekannt (Server startet noch?) — Check in 1–2 Minuten wiederholen")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	// Inventar erst auffrischen (wie der Tageslauf): nach einem Rollback oder
	// MSM-Neustart ist der Cache leer, der Check meldete dann „Server-Mods
	// 0/0" und das Update wurde verweigert (WSL-Test 2026-11-12)
	if s.modmgr != nil {
		for _, p := range s.modmgr.Profiles() {
			s.modmgr.CheckUpdates(ctx, p.Name, version)
		}
	}
	status, err := s.watcher.Check(ctx, version, target)
	if errors.Is(err, mods.ErrUnknownTarget) {
		httpError(w, http.StatusBadRequest, "Minecraft "+target+" ist keine neuere Release als "+version+" — bitte aus der Liste wählen")
		return
	}
	if err != nil {
		httpError(w, http.StatusBadGateway, err.Error())
		return
	}
	// gewählte Zielversion für die täglichen Läufe merken; die neueste ist
	// der Standard und braucht keine Marke
	if status.Target() == status.LatestVersion {
		s.watcher.SetTarget("")
	} else {
		s.watcher.SetTarget(status.Target())
	}
	s.watcher.SetLast(status)
	s.audit(r.Context(), "version-watch.check", status.Target())
	writeJSON(w, http.StatusOK, status)
}
