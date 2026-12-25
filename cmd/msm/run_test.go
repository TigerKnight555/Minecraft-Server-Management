package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Kein Test verlässt den Rechner: alles außer localhost läuft ins Leere.
func TestMain(m *testing.M) {
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY"} {
		os.Setenv(k, "http://127.0.0.1:1")
	}
	for _, k := range []string{"NO_PROXY", "MSM_RCON_PASSWORD", "MSM_DISCORD_WEBHOOKS", "MSM_DISCORD_WEBHOOK_URL"} {
		os.Unsetenv(k)
	}
	os.Exit(m.Run())
}

// startEnv zeigt alle Pfade und Adressen auf Testordner und tote Ports.
func startEnv(t *testing.T) (dir string) {
	t.Helper()
	dir = t.TempDir()
	for k, v := range map[string]string{
		"TMPDIR": dir, "TMP": dir, // Ablage des Mock-Modus
		"MSM_DB_PATH":         filepath.Join(dir, "msm.db"),
		"MSM_MC_DATA_DIR":     filepath.Join(dir, "mc"),
		"MSM_SERVER_MODS_DIR": filepath.Join(dir, "mc", "mods"),
		"MSM_CLIENT_PACK_DIR": filepath.Join(dir, "pack"),
		"MSM_RESTORE_JOB_DIR": filepath.Join(dir, "job"),
		"MSM_HOST_SIGNAL_DIR": filepath.Join(dir, "signal"),
		"MSM_HOST_PROC":       filepath.Join(dir, "proc"),
		"MSM_DOCKER_HOST":     "http://127.0.0.1:1",
		"MSM_QUERY_ADDR":      "127.0.0.1:1",
		"MSM_RCON_ADDR":       "127.0.0.1:1",
		"MSM_PING_TARGETS":    "127.0.0.1",
	} {
		t.Setenv(k, v)
	}
	return dir
}

// MSM startet, antwortet und beendet sich sauber. „ohne RCON“ stürzte von
// v1.14.0 bis v1.19.0 beim Start ab und blieb dabei hängen.
func TestRunStartsAndStops(t *testing.T) {
	for _, tc := range []struct {
		name, rcon string
		mock       bool
	}{{"Mock-Modus", "", true}, {"echt ohne RCON", "", false}, {"echt mit RCON", "test", false}} {
		t.Run(tc.name, func(t *testing.T) {
			startEnv(t)
			t.Setenv("MSM_RCON_PASSWORD", tc.rcon)
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := l.Addr().String()
			l.Close()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- run(ctx, addr, tc.mock, slog.New(slog.NewTextHandler(io.Discard, nil))) }()
			for deadline := time.Now().Add(20 * time.Second); runHealthcheck(addr) != 0; time.Sleep(20 * time.Millisecond) {
				select {
				case err := <-done:
					t.Fatalf("beendet statt gestartet: %v", err)
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("antwortet nicht")
				}
			}
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("beendet sich nicht")
			}
		})
	}
}

// Ein Startfehler nennt die Ursache und lässt nichts hängen.
func TestRunReportsStartError(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	startEnv(t)
	t.Setenv("MSM_DISCORD_WEBHOOKS", "{kaputt")
	if err := run(context.Background(), "127.0.0.1:0", false, log); err == nil || !strings.Contains(err.Error(), "webhook") {
		t.Errorf("err = %v", err)
	}
	t.Setenv("MSM_DISCORD_WEBHOOKS", "")
	t.Setenv("MSM_DB_PATH", filepath.Join(t.TempDir(), "fehlt", "msm.db"))
	if err := run(context.Background(), "127.0.0.1:0", false, log); err == nil || !strings.Contains(err.Error(), "sqlite") {
		t.Errorf("err = %v", err)
	}
	startEnv(t)
	if err := run(context.Background(), "127.0.0.1:-1", true, log); err == nil || !strings.Contains(err.Error(), "http server") {
		t.Errorf("err = %v", err)
	}
}
