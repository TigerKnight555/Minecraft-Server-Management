package api

import (
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mock"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/players"
)

func TestPlayerRoutes(t *testing.T) {
	dir, err := mock.CreateFakeWorld(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rcon, store := mock.NewRCON(), mock.NewStore()
	rcon.DataDir = dir
	srv := New(Deps{Log: slog.New(slog.NewTextHandler(os.Stderr, nil)), Admin: store, Players: &players.Service{DataDir: dir, Exec: rcon.Exec}})
	for _, tc := range []struct {
		method, body string
		code         int
	}{
		{"POST", `{"action":"ban","name":"Alex","reason":"Test"}`, 200},
		{"POST", `{"action":"whitelist-on","add":["Steve"]}`, 200},
		{"POST", `{"action":"whitelist-on","add":["Alex","Gibtsnicht"]}`, 400},
		{"POST", `{"action":"op","name":"@a"}`, 400},
		{"POST", `{`, 400},
		{"GET", ``, 200},
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(tc.method, "/api/players", strings.NewReader(tc.body)))
		if rec.Code != tc.code {
			t.Errorf("%s = %d %s", tc.body, rec.Code, rec.Body)
		}
	}
	if len(store.AuditLog) != 3 || store.AuditLog[2].Detail != "whitelist-add Alex" || store.AuditLog[0].Detail != "ban Alex: Test" || store.AuditLog[1].Detail != "whitelist-on: Steve" {
		t.Errorf("audit = %+v", store.AuditLog)
	}
}
