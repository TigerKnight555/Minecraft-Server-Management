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
	db := map[string]string{"settings.dropbox.key": "oldkey", "settings.dropbox.secret": "oldsecret", "settings.dropbox.token": "oldtoken"}
	store := settings.New(func(k string) string { return db[k] }, func(k, v string) { db[k] = v })
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	var gotKey, gotSecret string
	srv := New(Deps{Settings: store, Log: log, DropboxExchange: func(_ context.Context, key, secret, code string) (dropbox.Linked, error) {
		gotKey, gotSecret = key, secret
		if code != "GOOD" {
			return dropbox.Linked{}, &dropbox.LinkError{Step: "code", Msg: "Code abgelaufen"}
		}
		return dropbox.Linked{RefreshToken: "newtoken", Account: "Simon S"}, nil
	}})
	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/settings/dropbox/connect", strings.NewReader(body)))
		return rec
	}

	// Fehler: Schritt im Body, nichts gespeichert
	rec := post(`{"appKey":"newkey","appSecret":"newsecret","code":"OLD"}`)
	if rec.Code != 502 || !strings.Contains(rec.Body.String(), `"step":"code"`) {
		t.Fatalf("fehler: %d %s", rec.Code, rec.Body)
	}
	if db["settings.dropbox.key"] != "oldkey" || db["settings.dropbox.token"] != "oldtoken" {
		t.Fatalf("bei Fehler gespeichert: %v", db)
	}

	// leere Key/Secret: gespeicherte nehmen
	rec = post(`{"code":"GOOD"}`)
	if rec.Code != 200 || gotKey != "oldkey" || gotSecret != "oldsecret" || db["settings.dropbox.token"] != "newtoken" {
		t.Fatalf("fallback: %d key=%q secret=%q db=%v", rec.Code, gotKey, gotSecret, db)
	}

	// neue Key/Secret: alle drei gespeichert, Token nicht in der Antwort-Meldung
	rec = post(`{"appKey":" newkey ","appSecret":"newsecret","code":"GOOD"}`)
	if rec.Code != 200 || db["settings.dropbox.key"] != "newkey" || db["settings.dropbox.secret"] != "newsecret" {
		t.Fatalf("neu: %d db=%v", rec.Code, db)
	}
	if !strings.Contains(rec.Body.String(), "Simon S") {
		t.Errorf("antwort ohne Konto: %s", rec.Body)
	}
}
