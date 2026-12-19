package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mock"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mods"
)

func watchServer(t *testing.T) (*Server, *mods.Watcher) {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest":
			io.WriteString(w, `{"latest":{"release":"1.21.11"},"versions":[
 {"id":"1.21.11","type":"release"},{"id":"1.21.10","type":"release"},{"id":"1.21.9","type":"release"}]}`)
		case "/fabric":
			io.WriteString(w, `[{"version":"1.21.11","stable":true},{"version":"1.21.10","stable":true}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(up.Close)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := mods.NewManager(nil, "fabric", nil)
	w := mods.NewWatcher(mock.NewModrinth(), mgr, "fabric")
	w.SetEndpoints(up.URL+"/manifest", up.URL+"/fabric")
	return New(Deps{ModManager: mgr, Watcher: w, FallbackMCVersion: "1.21.9", Log: log}), w
}

func TestVersionWatchCheckTarget(t *testing.T) {
	srv, w := watchServer(t)

	// ohne Body: neueste, keine Marke
	rec := bpDo(srv, "POST", "/api/version-watch/check", "")
	if rec.Code != 200 {
		t.Fatalf("ohne Body = %d %s", rec.Code, rec.Body)
	}
	var st mods.WatchStatus
	json.Unmarshal(rec.Body.Bytes(), &st)
	if st.TargetVersion != "1.21.11" || len(st.Candidates) != 2 || w.Target() != "" {
		t.Errorf("status %+v, Target() %q", st, w.Target())
	}

	// ältere Wahl: geprüft und gemerkt
	rec = bpDo(srv, "POST", "/api/version-watch/check", `{"version":"1.21.10"}`)
	json.Unmarshal(rec.Body.Bytes(), &st)
	if rec.Code != 200 || st.TargetVersion != "1.21.10" || w.Target() != "1.21.10" {
		t.Errorf("Wahl 1.21.10: %d target %q Target() %q", rec.Code, st.TargetVersion, w.Target())
	}

	// unbekannt → 400, Marke bleibt
	if rec := bpDo(srv, "POST", "/api/version-watch/check", `{"version":"1.21.9"}`); rec.Code != 400 {
		t.Errorf("unbekannt = %d", rec.Code)
	}
	if w.Target() != "1.21.10" {
		t.Errorf("Target() nach Fehler = %q", w.Target())
	}

	// neueste gewählt → Marke gelöscht
	bpDo(srv, "POST", "/api/version-watch/check", `{"version":"1.21.11"}`)
	if w.Target() != "" {
		t.Errorf("Target() nach neuester = %q", w.Target())
	}
}
