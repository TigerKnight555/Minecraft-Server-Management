package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/hostctl"
)

type fakeSignal struct {
	mu       sync.Mutex
	tags     []string
	result   *hostctl.SelfUpdateResult
	rollback bool
}

func (f *fakeSignal) SelfUpdateResult() *hostctl.SelfUpdateResult { return f.result }
func (f *fakeSignal) CanRollBack() bool                           { return f.rollback }

func (f *fakeSignal) RequestSelfUpdate(tag string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tags = append(f.tags, tag)
	return nil
}

func tagServer(t *testing.T, names ...string) *httptest.Server {
	t.Helper()
	type tag struct {
		Name string `json:"name"`
	}
	var tags []tag
	for _, n := range names {
		tags = append(tags, tag{Name: n})
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/tags") {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(tags)
	}))
}

func TestCheckFindsHighestSemver(t *testing.T) {
	// absichtlich unsortiert + ein nicht-semver-Tag
	srv := tagServer(t, "v1.2.0", "experiment", "v1.10.1", "v1.9.9")
	defer srv.Close()
	c := New("o/r", "", "v1.2.0", &fakeSignal{})
	c.SetAPIBase(srv.URL)

	st, err := c.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Latest != "v1.10.1" || !st.Newer {
		t.Fatalf("status = %+v, want v1.10.1 als neuer", st)
	}
}

func TestCheckCurrentIsLatest(t *testing.T) {
	srv := tagServer(t, "v1.2.0", "v1.1.0")
	defer srv.Close()
	c := New("o/r", "", "v1.2.0", &fakeSignal{})
	c.SetAPIBase(srv.URL)
	st, _ := c.Check(context.Background())
	if st.Newer {
		t.Fatalf("status = %+v, want kein Update (läuft schon)", st)
	}
}

func TestDevBuildAlwaysUpdatable(t *testing.T) {
	srv := tagServer(t, "v0.1.0")
	defer srv.Close()
	// dev-Build (git-Hash) gilt als älter als jeder echte Tag
	c := New("o/r", "", "3aa2222", &fakeSignal{})
	c.SetAPIBase(srv.URL)
	st, _ := c.Check(context.Background())
	if !st.Newer {
		t.Fatalf("status = %+v, want Update erlaubt für dev-Build", st)
	}
}

func TestApplyGuards(t *testing.T) {
	srv := tagServer(t, "v2.0.0")
	defer srv.Close()
	sig := &fakeSignal{}
	c := New("o/r", "", "v1.0.0", sig)
	c.SetAPIBase(srv.URL)

	if err := c.Apply(context.Background(), "v2.0.0"); err == nil || !strings.Contains(err.Error(), "kein Versions-Check") {
		t.Errorf("apply ohne Check: %v", err)
	}
	c.Check(context.Background())
	if err := c.Apply(context.Background(), "v9.9.9"); err == nil || !strings.Contains(err.Error(), "nicht der geprüfte") {
		t.Errorf("falscher Tag akzeptiert: %v", err)
	}
	if err := c.Apply(context.Background(), `v2.0.0"; rm -rf`); err == nil {
		t.Error("injection-Tag akzeptiert")
	}
	if err := c.Apply(context.Background(), "v2.0.0"); err != nil {
		t.Fatalf("gültiger Apply: %v", err)
	}
	if len(sig.tags) != 1 || sig.tags[0] != "v2.0.0" {
		t.Errorf("signale = %v", sig.tags)
	}
}

func TestSemverParsing(t *testing.T) {
	cases := []struct {
		a, b string
		aGEb bool
	}{
		{"v1.2.3", "v1.2.2", true},
		{"1.2.3", "v1.2.3", true},
		{"v2.0.0-rc1", "v2.0.0", true}, // Suffix wird ignoriert
		{"v1.9.0", "v1.10.0", false},
		{"abc123", "v0.0.1", false}, // dev-Build < jeder Tag
	}
	for _, c := range cases {
		if got := newerOrEqual(c.a, c.b); got != c.aGEb {
			t.Errorf("newerOrEqual(%q,%q) = %v, want %v", c.a, c.b, got, c.aGEb)
		}
	}
}

func TestApplyBacksUpAndBlocksSecondRun(t *testing.T) {
	srv := tagServer(t, "v2.0.0")
	defer srv.Close()
	ctx := context.Background()
	sig := &fakeSignal{rollback: true}
	c := New("o/r", "", "v1.0.0", sig)
	c.SetAPIBase(srv.URL)
	c.Check(ctx)

	c.Backup = func(context.Context) error { return errors.New("voll") }
	if err := c.Apply(ctx, "v2.0.0"); err == nil || len(sig.tags) != 0 {
		t.Errorf("ohne Datenbank-Kopie gestartet: %v, %v", err, sig.tags)
	}
	saved := 0
	c.Backup = func(context.Context) error { saved++; return nil }
	sig.result = &hostctl.SelfUpdateResult{State: "running", To: "v2.0.0", Time: time.Now()}
	if err := c.Apply(ctx, "v2.0.0"); err == nil || saved != 0 {
		t.Errorf("zweites Update angenommen (%v) oder Kopie überschrieben (%d)", err, saved)
	}
	sig.result.Time = time.Now().Add(-2 * time.Hour) // hängengeblieben
	if err := c.Apply(ctx, "v2.0.0"); err != nil || saved != 1 || len(sig.tags) != 1 {
		t.Errorf("err=%v saved=%d tags=%v", err, saved, sig.tags)
	}
}

func TestReportOnceAndOnlyToAdmin(t *testing.T) {
	bus := events.New()
	ch, stop := bus.Subscribe(8)
	defer stop()
	kv := map[string]string{}
	get, set := func(k string) string { return kv[k] }, func(k, v string) { kv[k] = v }
	sig := &fakeSignal{}
	c := New("o/r", "", "v1.0.0", sig)
	for _, state := range []string{"", "running", "ok"} {
		if state != "" {
			sig.result = &hostctl.SelfUpdateResult{State: state, Time: time.Unix(1, 0)}
		}
		c.reportOnce(bus, get, set)
	}
	if len(ch) != 0 {
		t.Fatalf("%d Meldungen ohne Fehler", len(ch))
	}
	sig.result = &hostctl.SelfUpdateResult{State: "rolledback", To: "v2.0.0", Time: time.Unix(2, 0), Message: "Grund"}
	c.reportOnce(bus, get, set)
	c.reportOnce(bus, get, set)
	if len(ch) != 1 {
		t.Fatalf("%d Meldungen, want 1", len(ch))
	}
	if ev := <-ch; !events.AdminOnly(ev.Type) || ev.Message != "Grund" {
		t.Errorf("event = %+v", ev)
	}
}

func TestCheckCollectsReleaseNotes(t *testing.T) {
	broken := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/tags") {
			w.Write([]byte(`[{"name":"v1.3.0"},{"name":"v1.10.0"},{"name":"v1.2.0"}]`))
			return
		}
		if broken {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Write([]byte(`[{"tag_name":"v1.3.0","name":"drei","body":"b3"},{"tag_name":"v2.0.0","draft":true},{"tag_name":"v1.10.0","name":"zehn","body":"b10"},{"tag_name":"v1.2.0"},{"tag_name":"v1.1.0"},{"tag_name":"test"}]`))
	}))
	defer srv.Close()
	tags := func(current string) string {
		c := New("o/r", "", current, &fakeSignal{})
		c.SetAPIBase(srv.URL)
		st, err := c.Check(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, n := range st.Notes {
			out = append(out, n.Tag)
		}
		return strings.Join(out, " ")
	}
	for current, want := range map[string]string{"v1.2.0": "v1.10.0 v1.3.0", "v1.10.0": "", "abc1234": "v1.10.0"} {
		if got := tags(current); got != want {
			t.Errorf("%s: %q, want %q", current, got, want)
		}
	}
	broken = true // ohne Texte bleibt das Update möglich
	if got := tags("v1.2.0"); got != "" {
		t.Errorf("got %q", got)
	}
}
