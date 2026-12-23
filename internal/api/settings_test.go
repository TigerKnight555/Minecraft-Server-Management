package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/dropbox"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/settings"
)

func settingsServer(t *testing.T) (*Server, map[string]string) {
	t.Helper()
	db := map[string]string{}
	store := settings.New(func(k string) string { return db[k] }, func(k, v string) { db[k] = v })
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	return New(Deps{Settings: store, Log: log}), db
}

func putSettings(srv *Server, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("PUT", "/api/settings", strings.NewReader(body)))
	return rec
}

// Regression (2026-11-08): das UI schickt alle Felder mit, auch den
// .env-Webhook. Bestand der die Prüfung nicht (alte discordapp.com-URL,
// Test-Attrappe), ließen sich die Dropbox-Daten gar nicht speichern.
func TestSaveSettingsIgnoresUnchangedEnvWebhook(t *testing.T) {
	t.Setenv("MSM_DISCORD_WEBHOOK_URL", "http://webhook-sink:8000/hook")
	srv, db := settingsServer(t)

	rec := putSettings(srv, `{"discordWebhook":"http://webhook-sink:8000/hook","dropboxKey":"k","dropboxSecret":"s","dropboxToken":"r"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	if db[settings.KeyDropboxKey] != "k" || db[settings.KeyDropboxSecret] != "s" || db[settings.KeyDropboxToken] != "r" {
		t.Errorf("dropbox nicht gespeichert: %v", db)
	}
	// .env-Wert darf nicht in die DB kopiert werden (überstimmte sonst
	// dauerhaft die .env, inkl. MSM_DISCORD_WEBHOOKS-Aufteilung)
	if _, ok := db[settings.KeyDiscordWebhook]; ok {
		t.Errorf("unveränderter .env-Webhook in DB kopiert: %q", db[settings.KeyDiscordWebhook])
	}
}

func TestSaveSettingsWebhookValidation(t *testing.T) {
	srv, db := settingsServer(t)
	for url, want := range map[string]int{
		"https://discord.com/api/webhooks/1/x":        http.StatusOK,
		"https://discordapp.com/api/webhooks/1/y":     http.StatusOK,
		"https://canary.discord.com/api/webhooks/1/z": http.StatusOK,
		"https://evil.example/api/webhooks/1/x":       http.StatusBadRequest,
		"http://discord.com/api/webhooks/1/x":         http.StatusBadRequest,
	} {
		rec := putSettings(srv, `{"discordWebhook":"`+url+`"}`)
		if rec.Code != want {
			t.Errorf("%s: status = %d, want %d", url, rec.Code, want)
		}
		if want == http.StatusOK && db[settings.KeyDiscordWebhook] != url {
			t.Errorf("%s: nicht gespeichert (%q)", url, db[settings.KeyDiscordWebhook])
		}
	}
}

func TestSaveModrinthSettings(t *testing.T) {
	srv, db := settingsServer(t)
	rec := putSettings(srv, `{"modrinthProject":" mein-pack ","modrinthToken":"mrp_x","modrinthStartVersion":"1.2.0"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	if db[settings.KeyModrinthProject] != "mein-pack" || db[settings.KeyModrinthToken] != "mrp_x" || db[settings.KeyModrinthStart] != "1.2.0" {
		t.Errorf("db = %v", db)
	}
	if rec := putSettings(srv, `{"modrinthStartVersion":"v1"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("ungültige Startversion: status = %d", rec.Code)
	}
}

// Ungültige Startversion darf nichts speichern — auch nicht den (geänderten)
// Discord-Webhook oder das Modrinth-Projekt, die im selben Request stehen.
func TestSaveSettingsRejectsWithoutPartialSave(t *testing.T) {
	srv, db := settingsServer(t)
	rec := putSettings(srv, `{"discordWebhook":"https://discord.com/api/webhooks/1/new","modrinthProject":"p","modrinthStartVersion":"v1"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body = %s", rec.Code, rec.Body)
	}
	if db[settings.KeyDiscordWebhook] != "" {
		t.Errorf("webhook trotz 400 gespeichert: %q", db[settings.KeyDiscordWebhook])
	}
	if db[settings.KeyModrinthProject] != "" {
		t.Errorf("modrinth-projekt trotz 400 gespeichert: %q", db[settings.KeyModrinthProject])
	}
}

func TestSaveModrinthStartVersionClears(t *testing.T) {
	srv, db := settingsServer(t)
	if rec := putSettings(srv, `{"modrinthStartVersion":"1.2.0"}`); rec.Code != http.StatusOK {
		t.Fatalf("setzen: status = %d, body = %s", rec.Code, rec.Body)
	}
	if rec := putSettings(srv, `{"modrinthStartVersion":""}`); rec.Code != http.StatusOK {
		t.Fatalf("leeren: status = %d, body = %s", rec.Code, rec.Body)
	}
	if v := db[settings.KeyModrinthStart]; v != "" {
		t.Errorf("startversion nach Leeren = %q, want leer", v)
	}
}

func TestSaveAutoPublish(t *testing.T) {
	srv, db := settingsServer(t)
	rec := putSettings(srv, `{"autoPublish":false}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"autoPublish":false`) {
		t.Fatalf("aus = %d %s", rec.Code, rec.Body)
	}
	if db[settings.KeyAutoPublish] != "off" {
		t.Errorf("db = %q", db[settings.KeyAutoPublish])
	}
	// Feld fehlt = unverändert
	if rec := putSettings(srv, `{}`); rec.Code != http.StatusOK || db[settings.KeyAutoPublish] != "off" {
		t.Errorf("leerer Request änderte den Wert: %q", db[settings.KeyAutoPublish])
	}
	if rec := putSettings(srv, `{"autoPublish":true}`); rec.Code != http.StatusOK || db[settings.KeyAutoPublish] != "" {
		t.Errorf("an = %d, db = %q", rec.Code, db[settings.KeyAutoPublish])
	}
}

func TestDropboxTestRoute(t *testing.T) {
	store := settings.New(func(string) string { return "" }, func(string, string) {})
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	var fail error
	srv := New(Deps{Settings: store, Log: log, DropboxCheck: func(context.Context) (string, error) {
		if fail != nil {
			return "", fail
		}
		return "Verbunden mit Dropbox-Konto „X“", nil
	}})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/settings/dropbox/test", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Verbunden") {
		t.Fatalf("ok: %d %s", rec.Code, rec.Body)
	}
	fail = errors.New("Refresh-Token ungültig")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/settings/dropbox/test", nil))
	if rec.Code != 502 || !strings.Contains(rec.Body.String(), "Refresh-Token ungültig") {
		t.Fatalf("fehler: %d %s", rec.Code, rec.Body)
	}
	// ohne Dropbox-Client keine Route
	rec = httptest.NewRecorder()
	New(Deps{Settings: store, Log: log}).Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/settings/dropbox/test", nil))
	if rec.Code == 200 || rec.Code == 502 {
		t.Errorf("ohne Client: %d", rec.Code)
	}
}

func TestDropboxConnectRoute(t *testing.T) {
	t.Setenv("MSM_DROPBOX_APP_SECRET", "env-secret-einer-anderen-app")
	db := map[string]string{"settings.dropbox.key": "oldkey12", "settings.dropbox.secret": "oldsecret", "settings.dropbox.token": "oldtoken"}
	store := settings.New(func(k string) string { return db[k] }, func(k, v string) { db[k] = v })
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	srv := New(Deps{Settings: store, Log: log, DropboxExchange: func(_ context.Context, key, verifier, code string) (dropbox.Linked, error) {
		if code != "GOOD" || verifier != "V" {
			return dropbox.Linked{}, &dropbox.LinkError{Step: "code", Msg: "Code ungültig"}
		}
		return dropbox.Linked{RefreshToken: "newtoken", Account: "Test Konto"}, nil
	}})
	post := func(path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/settings/dropbox/"+path, strings.NewReader(body)))
		return rec
	}

	if rec := post("start", `{"appKey":" newkey123 "}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), "client_id=newkey123") || !strings.Contains(rec.Body.String(), "verifier") {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	if rec := post("start", `{"appKey":"kein key"}`); rec.Code != 502 || !strings.Contains(rec.Body.String(), `"step":"app"`) {
		t.Fatalf("start falsch: %d %s", rec.Code, rec.Body)
	}

	// Fehler: Schritt im Body, alter Zugang bleibt
	rec := post("connect", `{"appKey":"newkey123","verifier":"V","code":"OLD"}`)
	if rec.Code != 502 || !strings.Contains(rec.Body.String(), `"step":"code"`) || store.DropboxConfig().RefreshToken != "oldtoken" {
		t.Fatalf("fehler: %d %s", rec.Code, rec.Body)
	}

	// Erfolg: ohne Secret vollständig, auch wenn die .env noch eins hat
	rec = post("connect", `{"appKey":"newkey123","verifier":"V","code":" GOOD "}`)
	want := dropbox.Config{AppKey: "newkey123", RefreshToken: "newtoken", PKCE: true}
	if cfg := store.DropboxConfig(); rec.Code != 200 || cfg != want || !cfg.Complete() {
		t.Fatalf("erfolg: %d %+v", rec.Code, cfg)
	}

	// unverändertes Speichern lässt den Zugang in Ruhe, Handeingabe ersetzt ihn
	putSettings(srv, `{"dropboxKey":"newkey123","dropboxSecret":"","dropboxToken":"newtoken"}`)
	if store.DropboxConfig() != want {
		t.Errorf("nach Speichern: %+v", store.DropboxConfig())
	}
	putSettings(srv, `{"dropboxKey":"newkey123","dropboxSecret":"hand","dropboxToken":"handtoken"}`)
	if cfg := store.DropboxConfig(); cfg.PKCE || cfg.AppSecret != "hand" {
		t.Errorf("nach Handeingabe: %+v", cfg)
	}
}

func TestAdminWebhookMustDiffer(t *testing.T) {
	t.Setenv("MSM_DISCORD_WEBHOOK_URL", "")
	t.Setenv("MSM_DISCORD_WEBHOOKS", "")
	srv, _, cancel := testServer(t)
	defer cancel()
	db := map[string]string{}
	srv.settings = settings.New(func(k string) string { return db[k] }, func(k, v string) { db[k] = v })
	const player, admin = "https://discord.com/api/webhooks/1/x", "https://discord.com/api/webhooks/2/y"

	if rec := putSettings(srv, `{"discordWebhook":"`+player+`","discordAdminWebhook":"https://discordapp.com/api/webhooks/1/x"}`); rec.Code != http.StatusBadRequest || len(db) != 0 {
		t.Errorf("gleicher Webhook: %d, db %v", rec.Code, db)
	}
	if rec := putSettings(srv, `{"discordWebhook":"`+player+`","discordAdminWebhook":"`+admin+`","restoreTest":false}`); rec.Code != http.StatusOK {
		t.Fatalf("speichern: %d %s", rec.Code, rec.Body)
	}
	if v := srv.settings.View(); !v.AdminChannel || v.RestoreTest {
		t.Errorf("view = %+v", v)
	}
	if rec := putSettings(srv, `{"discordWebhook":"`+admin+`"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("Spieler-Webhook auf Admin-Channel: %d", rec.Code)
	}
}

func TestSaveLimitsAndRoutes(t *testing.T) {
	srv, db := settingsServer(t)
	for _, tc := range []struct {
		body string
		code int
	}{
		{`{"limits":{"disk":30,"mem":95,"rtt":80,"loss":2,"lags":3}}`, 400},
		{`{"limits":{"disk":80}}`, 400}, // unvollständig
		{`{"limits":{"disk":80,"mem":95,"rtt":80,"loss":2,"lags":3}}`, 200},
		{`{"discordRoutes":{"resources":"admin"}}`, 400}, // noch kein Admin-Webhook
		{`{"discordRoutes":{"resources":"quatsch"}}`, 400},
		{`{"discordRoutes":{"mods":"off"}}`, 200},
		{`{"discordAdminWebhook":"https://discord.com/api/webhooks/2/y"}`, 200},
		{`{"discordRoutes":{"resources":"admin"}}`, 200},
	} {
		if rec := putSettings(srv, tc.body); rec.Code != tc.code {
			t.Errorf("%s = %d %s, want %d", tc.body, rec.Code, rec.Body, tc.code)
		}
	}
	if srv.settings.Limits().DiskPct != 80 || db[settings.KeyDiscordRoutes] != `{"mods":"off","resources":"admin"}` {
		t.Errorf("db = %v", db)
	}
}
