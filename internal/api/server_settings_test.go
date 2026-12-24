package api

import (
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mcsettings"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mock"
)

func TestServerSettingsRoutes(t *testing.T) {
	srv := New(Deps{Log: slog.New(slog.NewTextHandler(os.Stderr, nil))})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("PUT", "/api/server-settings/live", strings.NewReader(`{}`)))
	if rec.Code == 200 {
		t.Error("Route ohne Dienst aktiv")
	}
	if srv.serverRebuilt() != "" {
		t.Error("ohne Dienste darf nichts gesperrt sein")
	}
	store := mock.NewStore()
	srv = New(Deps{Log: slog.New(slog.NewTextHandler(os.Stderr, nil)), Admin: store, ServerSettings: &mcsettings.Service{Exec: mock.NewRCON().Exec}, MaintActive: func() bool { return true }})
	for _, tc := range []struct {
		method, path, body string
		code               int
	}{
		{"PUT", "/api/server-settings/live", `{"id":"pvp","value":"false"}`, 200},
		{"PUT", "/api/server-settings/live", `{"id":"stop","value":"x"}`, 400},
		{"POST", "/api/server-settings/props", `{"values":{"max-players":"7"}}`, 409}, // Wartungsfenster
		{"PUT", "/api/server-settings/icon", "", 400},
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		if rec.Code != tc.code {
			t.Errorf("%s = %d %s, want %d", tc.body, rec.Code, rec.Body, tc.code)
		}
	}
	if len(store.AuditLog) != 1 || store.AuditLog[0].Detail != "Spieler können sich gegenseitig verletzen: false" {
		t.Errorf("audit = %+v", store.AuditLog)
	}
}
