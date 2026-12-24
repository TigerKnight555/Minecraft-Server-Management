package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mock"
)

func TestDiagnosticsHidesSecrets(t *testing.T) {
	srv, _, cancel := testServer(t)
	defer cancel()
	time.Sleep(150 * time.Millisecond)
	d := srv.docker.(*mock.Docker)
	d.MCLog = "\x1b[32mSteve[/203.0.113.7:51234] logged in\x1b[0m\n" +
		"Kex[/[2001:db8:1:2:3:4:5:6]:51234] logged in\n" +
		"https://discord.com/api/webhooks/123/fremd-abc\n" +
		"kopiere nach https://nutzer:fremdpass@nas.local/x\n" +
		"Authorization: Bearer fremdtoken123\n" +
		"MY_TOKEN=fremdtoken456 {\"refresh_token\":\"fremdtoken789\"} https://x.y/f?rlkey=fremdkey12&dl=1\n" +
		"Alex[/[2001:db8::7]:4711] und Bo[/[fe80::1]:4711] am 12:00:01, rcon mock-rcon\n" +
		"rcon geheim/wort+1 und geheim%2Fwort%2B1\n" +
		"[12:00:01] [main/INFO]: Loading Minecraft 26.2 with Fabric Loader 0.20.1"
	srv.mcContainer = "mc-fabric"
	srv.secrets = func() []string { return []string{"", "ab", "geheim/wort+1"} }
	srv.mcDataDir = t.TempDir()
	os.MkdirAll(filepath.Join(srv.mcDataDir, "crash-reports"), 0o755)
	os.WriteFile(filepath.Join(srv.mcDataDir, "crash-reports", "crash-1.txt"), []byte("Description: Ticking entity"), 0o644)

	rec := get(srv.Handler(), "/api/diagnostics")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Disposition"), "msm-diagnose-") {
		t.Fatalf("status %d, %v", rec.Code, rec.Header())
	}
	for _, bad := range []string{"203.0.113.7", "2001:db8", "fremd-abc", "fremdpass", "fremdtoken", "fremdkey", "fe80", "geheim", "mock-rcon", "\x1b"} {
		if strings.Contains(body, bad) {
			t.Errorf("%q steht im Bericht", bad)
		}
	}
	for _, want := range []string{"Steve[/", "[12:00:01] [main/INFO]: Loading Minecraft 26.2", "am 12:00:01, rcon (verdeckt)", "RCON_PASSWORD=(gesetzt)", "VIEW_DISTANCE=10",
		"Ticking entity", "===== Audit =====", "===== Was ist los? ====="} {
		if !strings.Contains(body, want) {
			t.Errorf("%q fehlt:\n%s", want, body)
		}
	}
}
