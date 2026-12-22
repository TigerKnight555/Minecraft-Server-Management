package api

import (
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mock"
)

func TestBackupBrowserRoutes(t *testing.T) {
	srv, _, cancel := testServer(t)
	defer cancel()
	time.Sleep(150 * time.Millisecond) // MC-Status einmal abgefragt
	dataDir, err := mock.CreateFakeWorld(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv.mcDataDir = dataDir
	srv.restore = backup.NewRestore(mock.NewDocker(), nil, "mc-restore", t.TempDir(), slog.New(slog.NewTextHandler(os.Stderr, nil)))
	srv.restore.PollStep = 5 * time.Millisecond

	call := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}
	const steve, alex = "069a79f4-44e9-4726-a5be-fca90e38aaf5", "853c80ef-3c37-49fd-aa49-938b674adae6"
	for _, tc := range []struct {
		method, path, body string
		code               int
		want               string
	}{
		{"GET", "/api/backup/snapshots", "", 200, `"seconds":95`},
		{"GET", "/api/backup/versions?uuid=" + alex, "", 200, `"backups":3`},
		{"GET", "/api/backup/versions?uuid=x", "", 400, "UUID"},
		{"POST", "/api/backup/restore-player", `{"uuid":"` + alex + `","snapshot":"abc;rm"}`, 400, "Backup-ID"},
		{"POST", "/api/backup/restore-player", `{"uuid":"` + steve + `"}`, 409, "Steve ist gerade online"},
		{"POST", "/api/backup/restore-player", `{"uuid":"` + alex + `","snapshot":"ab12cd34"}`, 200, "wiederhergestellt"},
	} {
		if rec := call(tc.method, tc.path, tc.body); rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s %s %s = %d %.200s", tc.method, tc.path, tc.body, rec.Code, rec.Body)
		}
	}
}
