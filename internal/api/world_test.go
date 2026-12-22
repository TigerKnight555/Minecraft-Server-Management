package api

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mock"
)

func TestWorldRoutes(t *testing.T) {
	srv, _, cancel := testServer(t)
	defer cancel()
	d := mock.NewDocker()
	d.JobDir, d.Delay = t.TempDir(), 0
	if err := os.MkdirAll(filepath.Join(d.JobDir, "data", "world"), 0o755); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	srv.restore = backup.NewRestore(d, nil, "mc-restore", d.JobDir, log)
	srv.restore.PollStep = time.Millisecond
	kv := map[string]string{}
	hold := make(chan struct{})
	srv.world = &backup.World{
		Restore: srv.restore, Bus: events.New(), Log: log,
		Get: func(k string) string { return kv[k] }, Set: func(k, v string) { kv[k] = v },
		Reserve: func(string) (func(), error) { return func() {}, nil }, SetDown: func(bool) {},
		MC: func() collector.MCStatus { return collector.MCStatus{} },
		// gestoppter Server; hält den Lauf an, bis der Test ihn freigibt
		Inspect: func(context.Context) (collector.ContainerDetail, error) {
			<-hold
			return collector.ContainerDetail{}, nil
		},
	}
	srv.mcContainer = "mc-fabric"
	h := srv.Handler()
	check := func(method, path, body string, code int, want string) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		if rec.Code != code || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s %s %s = %d %.200s", method, path, body, rec.Code, rec.Body)
		}
	}
	idle := func() {
		for i := 0; i < 1000 && srv.world.Active(); i++ {
			time.Sleep(5 * time.Millisecond)
		}
	}
	snaps, err := srv.restore.Snapshots(context.Background(), true)
	if err != nil || len(snaps) == 0 {
		t.Fatal(snaps, err)
	}

	check("GET", "/api/backup/world", "", 200, `"active":false`)
	check("POST", "/api/backup/world", `{"snapshot":"x;rm"}`, 400, "Backup-ID")
	check("POST", "/api/backup/world", `{"snapshot":"0123abcd"}`, 404, "nicht mehr")
	check("POST", "/api/backup/world/undo", "", 409, "keine vorherige Welt")
	check("POST", "/api/backup/world", `{"snapshot":"`+snaps[0].ID+`"}`, 202, `"active":true`)
	check("POST", "/api/containers/mc-fabric/start", "", 409, "zurückgesetzt")
	close(hold)
	idle()
	check("GET", "/api/backup/world", "", 200, `"rescue"`)
	check("POST", "/api/backup/world/discard", "", 202, `"active":false`)
}
