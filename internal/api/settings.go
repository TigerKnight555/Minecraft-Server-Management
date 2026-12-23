package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/dropbox"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/modpack"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/notify"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/settings"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/watchers"
)

// handleGetSettings returns status AND plaintext values — bewusste
// Nutzer-Entscheidung: konfigurierte Werte sind im Dashboard immer sichtbar
// (LAN-only, hinter Login). Der Status liefert weiterhin die Quelle.
func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"view":   s.settings.View(),
		"values": s.settings.Values(),
	})
}

// handleSaveSettings persists changed fields. Konvention: Feld fehlt (null)
// = unverändert; leerer String = löschen (→ .env-Fallback greift wieder).
func (s *Server) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DiscordWebhook *string `json:"discordWebhook"`
		DiscordAdmin   *string `json:"discordAdminWebhook"`
		DropboxKey     *string `json:"dropboxKey"`
		DropboxSecret  *string `json:"dropboxSecret"`
		DropboxToken   *string `json:"dropboxToken"`

		ModrinthProject      *string `json:"modrinthProject"`
		ModrinthToken        *string `json:"modrinthToken"`
		ModrinthStartVersion *string `json:"modrinthStartVersion"`

		AutoPublish *bool `json:"autoPublish"`
		RestoreTest *bool `json:"restoreTest"`

		Limits        *watchers.Limits  `json:"limits"`
		DiscordRoutes map[string]string `json:"discordRoutes"` // nur geänderte Gruppen
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid json")
		return
	}
	// Unveränderte Felder überspringen: das UI zeigt die wirksamen Werte
	// (auch aus der .env) und schickte sie früher alle mit. Folge: ein
	// .env-Webhook, der die Prüfung nicht besteht (alte discordapp.com-URL,
	// Test-Attrappe), blockierte das Speichern der Dropbox-Daten komplett —
	// und jeder Speichervorgang kopierte .env-Werte in die DB (überstimmte
	// damit z. B. die MSM_DISCORD_WEBHOOKS-Aufteilung).
	current := s.settings.Values()
	changed := func(ptr *string, field string) (string, bool) {
		if ptr == nil {
			return "", false
		}
		v := strings.TrimSpace(*ptr)
		return v, v != current[field]
	}
	// Phase 1: alle Werte prüfen und Schreibvorgänge sammeln — noch nichts
	// speichern. Eine ungültige Eingabe lässt so nichts halb gespeichert zurück.
	var writes []func()
	if v, ok := changed(req.DiscordWebhook, "discordWebhook"); ok {
		if v != "" && !validWebhook(v) {
			httpError(w, http.StatusBadRequest, "Webhook-URL muss mit https://discord.com/api/webhooks/ beginnen")
			return
		}
		writes = append(writes, func() {
			s.settings.Set(settings.KeyDiscordWebhook, v)
			s.audit(r.Context(), "settings.discord", "webhook geändert (Wert nicht protokolliert)")
		})
	}
	if v, ok := changed(req.DiscordAdmin, "discordAdminWebhook"); ok {
		if v != "" && !validWebhook(v) {
			httpError(w, http.StatusBadRequest, "Admin-Webhook-URL muss mit https://discord.com/api/webhooks/ beginnen")
			return
		}
		writes = append(writes, func() {
			s.settings.Set(settings.KeyDiscordAdmin, v)
			s.audit(r.Context(), "settings.discord", "admin-webhook geändert (Wert nicht protokolliert)")
		})
	}
	// derselbe Webhook für beide: Admin-Meldungen landeten bei den Spielern
	player, admin := current["discordWebhook"], current["discordAdminWebhook"]
	if v, ok := changed(req.DiscordWebhook, "discordWebhook"); ok {
		player = v
	}
	if v, ok := changed(req.DiscordAdmin, "discordAdminWebhook"); ok {
		admin = v
	}
	if (req.DiscordWebhook != nil || req.DiscordAdmin != nil) && admin != "" && notify.SameWebhook(player, admin) {
		httpError(w, http.StatusBadRequest, "Der Admin-Webhook muss zu einem anderen Channel gehören als der für die Spieler")
		return
	}
	if v, ok := changed(req.ModrinthStartVersion, "modrinthStartVersion"); ok {
		if v != "" && !modpack.ValidVersion(v) {
			httpError(w, http.StatusBadRequest, "Startversion muss die Form 1.0.0 haben")
			return
		}
		writes = append(writes, func() {
			s.settings.Set(settings.KeyModrinthStart, v)
			s.audit(r.Context(), "settings.modrinth", "startversion="+v)
		})
	}
	collect := func(ptr *string, field, key, category, name string) {
		if v, ok := changed(ptr, field); ok {
			writes = append(writes, func() {
				s.settings.Set(key, v)
				s.audit(r.Context(), category, name+" geändert (Wert nicht protokolliert)")
			})
		}
	}
	// von Hand geänderte Dropbox-Daten sind kein Dialog-Zugang (PKCE) mehr
	for f, ptr := range map[string]*string{"dropboxKey": req.DropboxKey, "dropboxSecret": req.DropboxSecret, "dropboxToken": req.DropboxToken} {
		if _, ok := changed(ptr, f); ok {
			writes = append(writes, func() { s.settings.Set(settings.KeyDropboxPKCE, "") })
			break
		}
	}
	collect(req.DropboxKey, "dropboxKey", settings.KeyDropboxKey, "settings.dropbox", "app-key")
	collect(req.DropboxSecret, "dropboxSecret", settings.KeyDropboxSecret, "settings.dropbox", "app-secret")
	collect(req.DropboxToken, "dropboxToken", settings.KeyDropboxToken, "settings.dropbox", "refresh-token")
	collect(req.ModrinthProject, "modrinthProject", settings.KeyModrinthProject, "settings.modrinth", "projekt")
	collect(req.ModrinthToken, "modrinthToken", settings.KeyModrinthToken, "settings.modrinth", "token")
	if req.AutoPublish != nil && *req.AutoPublish != s.settings.AutoPublish() {
		on := *req.AutoPublish
		writes = append(writes, func() {
			s.settings.SetAutoPublish(on)
			s.audit(r.Context(), "settings.clientpack", fmt.Sprintf("autoversand=%v", on))
		})
	}
	if req.RestoreTest != nil && *req.RestoreTest != s.settings.RestoreTest() {
		on := *req.RestoreTest
		writes = append(writes, func() {
			s.settings.SetRestoreTest(on)
			s.audit(r.Context(), "settings.backup", fmt.Sprintf("restore-test=%v", on))
		})
	}

	if req.Limits != nil && *req.Limits != s.settings.Limits() {
		l := *req.Limits
		if err := l.Check(); err != nil {
			httpError(w, http.StatusBadRequest, err.Error())
			return
		}
		writes = append(writes, func() {
			s.settings.SetLimits(l)
			s.audit(r.Context(), "settings.limits", fmt.Sprintf("festplatte=%d%% speicher=%d%% ping=%dms verlust=%d%% lags=%d", l.DiskPct, l.MemPct, l.RTTMs, l.LossPct, l.Lags))
		})
	}
	if len(req.DiscordRoutes) > 0 {
		routes := s.settings.DiscordRoutes()
		var changes []string
		for _, g := range notify.Groups {
			route, ok := req.DiscordRoutes[g.ID]
			if !ok || route == routes[g.ID] {
				continue
			}
			if !notify.ValidRoute(route) {
				httpError(w, http.StatusBadRequest, "unbekannte Zustellung für „"+g.Label+"“")
				return
			}
			if (route == notify.RouteAdmin || route == notify.RouteBoth) && !s.settings.AdminChannel() {
				httpError(w, http.StatusBadRequest, "Dafür muss zuerst ein Admin-Webhook eingetragen und gespeichert sein")
				return
			}
			routes[g.ID] = route
			changes = append(changes, g.Label+": "+map[string]string{"players": "Spieler", "admin": "Admin", "both": "beide", "off": "aus"}[route])
		}
		if len(changes) > 0 {
			writes = append(writes, func() {
				s.settings.SetDiscordRoutes(routes)
				s.audit(r.Context(), "settings.discord.routes", strings.Join(changes, ", "))
			})
		}
	}

	// Phase 2: erst nach vollständiger Prüfung persistieren.
	for _, write := range writes {
		write()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"view":   s.settings.View(),
		"values": s.settings.Values(),
	})
}

// handleModrinthTest prüft Token + Projekt („Verbindung prüfen").
func (s *Server) handleModrinthTest(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	msg, err := s.modpack.Check(ctx)
	if err != nil {
		s.audit(r.Context(), "settings.modrinth.test", "fehlgeschlagen: "+err.Error())
		httpError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.audit(r.Context(), "settings.modrinth.test", "ok")
	writeJSON(w, http.StatusOK, map[string]string{"message": msg})
}

// handleDropboxTest prüft die Dropbox-Verbindung ohne Upload (Token frisch
// einlösen, Rechte, Konto).
func (s *Server) handleDropboxTest(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	msg, err := s.dropboxCheck(ctx)
	if err != nil {
		s.audit(r.Context(), "settings.dropbox.test", "fehlgeschlagen: "+err.Error())
		httpError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.audit(r.Context(), "settings.dropbox.test", "ok")
	writeJSON(w, http.StatusOK, map[string]string{"message": msg})
}

// dropboxLinkError antwortet mit Meldung und Dialog-Schritt ("app", "code",
// "network"), an dem sich der Fehler beheben lässt.
func dropboxLinkError(w http.ResponseWriter, err error) {
	step := ""
	var le *dropbox.LinkError
	if errors.As(err, &le) {
		step = le.Step
	}
	writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error(), "step": step})
}

// handleDropboxStart liefert den Freigabe-Link samt PKCE-Verifier; der
// Browser schickt den Verifier mit dem Code zurück.
func (s *Server) handleDropboxStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AppKey string `json:"appKey"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid json")
		return
	}
	start, err := dropbox.StartAuth(strings.TrimSpace(req.AppKey))
	if err != nil {
		dropboxLinkError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, start)
}

// handleDropboxConnect schließt den Verbindungs-Dialog ab: Code einlösen,
// prüfen und erst dann speichern. Bei Fehlern bleibt der alte Zugang.
func (s *Server) handleDropboxConnect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AppKey   string `json:"appKey"`
		Verifier string `json:"verifier"`
		Code     string `json:"code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid json")
		return
	}
	key := strings.TrimSpace(req.AppKey)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	linked, err := s.dropboxExchange(ctx, key, req.Verifier, strings.TrimSpace(req.Code))
	if err != nil {
		s.audit(r.Context(), "settings.dropbox.connect", "fehlgeschlagen: "+err.Error())
		dropboxLinkError(w, err)
		return
	}
	s.settings.SetDropboxLink(key, linked.RefreshToken)
	s.audit(r.Context(), "settings.dropbox.connect", "verbunden mit konto „"+linked.Account+"“ (werte nicht protokolliert)")
	writeJSON(w, http.StatusOK, map[string]any{
		"message": "Verbunden mit Dropbox-Konto „" + linked.Account + "“",
		"view":    s.settings.View(),
		"values":  s.settings.Values(),
	})
}

// validWebhook accepts Discord webhook URLs incl. the legacy discordapp.com
// domain and the ptb/canary clients — Discord liefert alle weiterhin aus.
func validWebhook(v string) bool {
	for _, host := range []string{"discord.com", "discordapp.com", "ptb.discord.com", "canary.discord.com"} {
		if strings.HasPrefix(v, "https://"+host+"/api/webhooks/") {
			return true
		}
	}
	return false
}

// handleSelfUpdateStatus returns current/latest MSM version; ?check=1
// erzwingt einen frischen GitHub-Abruf (sonst letzter Stand).
func (s *Server) handleSelfUpdateStatus(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("check") == "1" {
		st, err := s.selfupdate.Check(r.Context())
		if err != nil {
			writeJSON(w, http.StatusOK, st) // Fehler steht im Status, UI zeigt ihn
			return
		}
		writeJSON(w, http.StatusOK, st)
		return
	}
	writeJSON(w, http.StatusOK, s.selfupdate.Status())
}

// handleSelfUpdateApply signals the host helper to update MSM to the tag.
func (s *Server) handleSelfUpdateApply(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Tag string `json:"tag"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if s.world.Active() {
		httpError(w, http.StatusConflict, "die Welt wird gerade zurückgesetzt — bitte danach aktualisieren")
		return
	}
	if err := s.selfupdate.Apply(r.Context(), req.Tag); err != nil {
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	// bewusst KEINE Discord-Meldung: das Dashboard kennen die Spieler nicht,
	// der Admin sitzt beim Klick ohnehin davor (Audit + Log reichen)
	s.audit(r.Context(), "system.selfupdate", "tag="+req.Tag)
	s.log.Info("selbst-update angestoßen", "tag", req.Tag)
	writeJSON(w, http.StatusAccepted, map[string]string{
		"message": "Update auf " + req.Tag + " angestoßen. Das Bauen dauert ein paar Minuten, danach ist das Dashboard kurz weg.",
	})
}

// handleTestDiscord sends a test embed to the currently effective webhook
// (?target=admin: nur an den Admin-Channel).
func (s *Server) handleTestDiscord(w http.ResponseWriter, r *http.Request) {
	if len(s.settings.DiscordHooks()) == 0 {
		httpError(w, http.StatusConflict, "kein Webhook konfiguriert")
		return
	}
	ev := events.Event{
		Type:     events.TypeRoutineFailed, // "*"-Filter erreicht jeden Webhook; Fehltyp egal für den Test
		Severity: events.SevInfo,
		Title:    "🔔 Testnachricht vom MSM-Dashboard",
		Message:  "Wenn du das liest, funktioniert die Discord-Anbindung. Gesendet: " + time.Now().Format("15:04:05"),
		Time:     time.Now(),
	}
	if r.URL.Query().Get("target") == "admin" {
		if !s.settings.AdminChannel() {
			httpError(w, http.StatusConflict, "kein Admin-Webhook konfiguriert")
			return
		}
		ev.Type = events.TypeAdminTest
		ev.Title = "🔔 Testnachricht für den Admin-Channel"
		ev.Message = "Hier landen Meldungen, die nur den Admin angehen. Gesendet: " + time.Now().Format("15:04:05")
	}
	if s.discordTest == nil {
		s.bus.Publish(ev)
		s.audit(r.Context(), "settings.discord.test", "testnachricht gesendet")
		writeJSON(w, http.StatusOK, map[string]string{"message": "Testnachricht verschickt — im Discord-Channel nachsehen."})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if err := s.discordTest(ctx, ev); err != nil {
		s.audit(r.Context(), "settings.discord.test", "fehlgeschlagen: "+err.Error())
		httpError(w, http.StatusBadGateway, "Discord hat die Testnachricht nicht angenommen — "+err.Error())
		return
	}
	s.audit(r.Context(), "settings.discord.test", "testnachricht zugestellt")
	writeJSON(w, http.StatusOK, map[string]string{"message": "Testnachricht zugestellt — im Discord-Channel nachsehen."})
}
