package mods_test

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mock"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mods"
)

// recordingAPI merkt, für welche MC-Versionen die Mod-Bereitschaft
// abgefragt wurde.
type recordingAPI struct {
	*mock.Modrinth
	mu       sync.Mutex
	versions map[string]bool
}

func (r *recordingAPI) ProjectSupports(ctx context.Context, projectID, loader, mc string) (bool, error) {
	r.mu.Lock()
	r.versions[mc] = true
	r.mu.Unlock()
	return r.Modrinth.ProjectSupports(ctx, projectID, loader, mc)
}

// Manifest wie bei Mojang: neueste zuerst, Snapshots dazwischen.
const targetManifest = `{"latest":{"release":"1.21.11"},"versions":[
 {"id":"25w03a","type":"snapshot"},
 {"id":"1.21.11","type":"release"},
 {"id":"1.21.11-rc1","type":"snapshot"},
 {"id":"1.21.10","type":"release"},
 {"id":"1.21.9","type":"release"},
 {"id":"1.21.8","type":"release"},
 {"id":"1.21.7","type":"release"}]}`

func targetWatcher(t *testing.T, fabric string) (*mods.Watcher, *recordingAPI) {
	t.Helper()
	mgr, _, _ := setup(t)
	ctx := context.Background()
	mgr.CheckUpdates(ctx, "server", "1.21.8")
	mgr.CheckUpdates(ctx, "client", "1.21.8")
	api := &recordingAPI{Modrinth: mock.NewModrinth(), versions: map[string]bool{}}
	w := mods.NewWatcher(api, mgr, "fabric")
	srv := newJSONServer(t, map[string]string{"/manifest": targetManifest, "/fabric": fabric})
	w.SetEndpoints(srv+"/manifest", srv+"/fabric")
	return w, api
}

// Kandidaten: nur Releases, nur neuer als die laufende, neueste zuerst;
// ohne Wahl ist die neueste das Ziel.
func TestCheckCandidatesAndDefaultTarget(t *testing.T) {
	w, api := targetWatcher(t, `[{"version":"1.21.11","stable":true}]`)
	st, err := w.Check(context.Background(), "1.21.8", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"1.21.11", "1.21.10", "1.21.9"}
	if !reflect.DeepEqual(st.Candidates, want) {
		t.Errorf("candidates = %v, want %v", st.Candidates, want)
	}
	if st.TargetVersion != "1.21.11" || st.Target() != "1.21.11" {
		t.Errorf("target = %q, want 1.21.11", st.TargetVersion)
	}
	if !st.LoaderReady || !api.versions["1.21.11"] || len(api.versions) != 1 {
		t.Errorf("loader %v, abgefragt %v — want nur 1.21.11", st.LoaderReady, api.versions)
	}
}

// Gewählte Zielversion: Loader, Mods und Basis-Pack für genau diese.
func TestCheckWithChosenTarget(t *testing.T) {
	w, api := targetWatcher(t, `[{"version":"1.21.11","stable":true},{"version":"1.21.10","stable":true}]`)
	var bpAsked string
	w.SetBasepack(func(_ context.Context, mc string) (string, bool, bool, error) {
		bpAsked = mc
		return "FO", true, true, nil
	})
	st, err := w.Check(context.Background(), "1.21.8", "1.21.10")
	if err != nil {
		t.Fatal(err)
	}
	if st.TargetVersion != "1.21.10" || st.LatestVersion != "1.21.11" || !st.NewerAvailable {
		t.Errorf("status = target %q latest %q newer %v", st.TargetVersion, st.LatestVersion, st.NewerAvailable)
	}
	if !st.LoaderReady || bpAsked != "1.21.10" {
		t.Errorf("loader %v, basepack gefragt für %q — want 1.21.10", st.LoaderReady, bpAsked)
	}
	if !api.versions["1.21.10"] || api.versions["1.21.11"] {
		t.Errorf("mods abgefragt für %v, want nur 1.21.10", api.versions)
	}
}

// Snapshot, ältere/laufende oder unbekannte Version → ErrUnknownTarget.
func TestCheckRejectsUnknownTarget(t *testing.T) {
	w, _ := targetWatcher(t, `[]`)
	for _, v := range []string{"1.21.11-rc1", "25w03a", "1.21.8", "1.21.7", "9.9"} {
		if _, err := w.Check(context.Background(), "1.21.8", v); !errors.Is(err, mods.ErrUnknownTarget) {
			t.Errorf("%s: err = %v, want ErrUnknownTarget", v, err)
		}
	}
	// Server schon auf der neuesten: jede Wahl ist unbekannt, ohne Wahl ok
	if _, err := w.Check(context.Background(), "1.21.11", "1.21.10"); !errors.Is(err, mods.ErrUnknownTarget) {
		t.Errorf("aktuell + Ziel: err = %v, want ErrUnknownTarget", err)
	}
	if st, err := w.Check(context.Background(), "1.21.11", ""); err != nil || st.NewerAvailable {
		t.Errorf("aktuell: st %+v err %v", st, err)
	}
}

// Laufende Version nicht im Manifest → nur die neueste ist sicher neuer.
func TestCheckCandidatesUnknownCurrent(t *testing.T) {
	w, _ := targetWatcher(t, `[]`)
	st, err := w.Check(context.Background(), "1.21.8-custom", "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(st.Candidates, []string{"1.21.11"}) {
		t.Errorf("candidates = %v, want [1.21.11]", st.Candidates)
	}
}

// CheckTarget: gemerkte Wahl gilt; ist sie keine Kandidatin mehr, wird sie
// verworfen und die neueste geprüft.
func TestCheckTargetKeepsOrDropsChoice(t *testing.T) {
	w, _ := targetWatcher(t, `[]`)
	ctx := context.Background()
	w.SetTarget("1.21.10")
	st, err := w.CheckTarget(ctx, "1.21.8")
	if err != nil || st.TargetVersion != "1.21.10" {
		t.Fatalf("st %+v err %v, want Ziel 1.21.10", st, err)
	}
	// Update auf 1.21.10 erledigt → Wahl ist keine Kandidatin mehr
	st, err = w.CheckTarget(ctx, "1.21.10")
	if err != nil || st.TargetVersion != "1.21.11" {
		t.Fatalf("st %+v err %v, want Ziel 1.21.11", st, err)
	}
	if w.Target() != "" {
		t.Errorf("Target() = %q, want verworfen", w.Target())
	}
}

// Discord „Version bereit" nur für die neueste Release.
func TestNoReadyMessageForOlderTarget(t *testing.T) {
	mgr, _, _ := setup(t)
	w := mods.NewWatcher(mock.NewModrinth(), mgr, "fabric")
	bus := events.New()
	ch, cancel := bus.Subscribe(16)
	defer cancel()
	w.SetBus(bus)

	st := watchStatus("1.22", true, 3, 3)
	st.TargetVersion = "1.21.12"
	w.SetLast(st)
	if got := drain(ch); len(got) != 0 {
		t.Fatalf("älteres Ziel: events = %+v, want keine", got)
	}
	st = watchStatus("1.22", true, 3, 3)
	st.TargetVersion = "1.22"
	w.SetLast(st)
	if got := drain(ch); len(got) != 1 {
		t.Fatalf("neuestes Ziel: events = %d, want 1", len(got))
	}
}

// Choose merkt eine ältere Wahl, löscht sie bei der neuesten und lässt sie
// bei einem Fehler unverändert.
func TestChooseRemembersTarget(t *testing.T) {
	w, _ := targetWatcher(t, `[]`)
	ctx := context.Background()
	if _, err := w.Choose(ctx, "1.21.8", "1.21.9"); err != nil || w.Target() != "1.21.9" || w.Last().TargetVersion != "1.21.9" {
		t.Fatalf("Wahl 1.21.9: err %v Target() %q", err, w.Target())
	}
	if _, err := w.Choose(ctx, "1.21.8", "25w03a"); !errors.Is(err, mods.ErrUnknownTarget) || w.Target() != "1.21.9" {
		t.Fatalf("Snapshot: err %v Target() %q", err, w.Target())
	}
	if _, err := w.Choose(ctx, "1.21.8", ""); err != nil || w.Target() != "" {
		t.Fatalf("neueste: err %v Target() %q", err, w.Target())
	}
}

// Laufende Version neuer als die neueste Release: kein Update, kein Downgrade.
func TestCheckCurrentNewerThanLatest(t *testing.T) {
	w, _ := targetWatcher(t, `[]`)
	st, err := w.Check(context.Background(), "25w03a", "")
	if err != nil || st.NewerAvailable || len(st.Candidates) != 0 {
		t.Fatalf("st %+v err %v, want kein Update", st, err)
	}
	if _, err := w.Check(context.Background(), "25w03a", "1.21.11"); !errors.Is(err, mods.ErrUnknownTarget) {
		t.Errorf("Downgrade-Ziel: err = %v", err)
	}
}

// Manifest ohne neueste Release ist ein Upstream-Fehler, keine falsche Wahl.
func TestCheckEmptyLatestIsUpstreamError(t *testing.T) {
	mgr, _, _ := setup(t)
	w := mods.NewWatcher(mock.NewModrinth(), mgr, "fabric")
	srv := newJSONServer(t, map[string]string{"/manifest": `{"latest":{}}`, "/fabric": `[]`})
	w.SetEndpoints(srv+"/manifest", srv+"/fabric")
	_, err := w.Check(context.Background(), "1.21.8", "1.21.9")
	if err == nil || errors.Is(err, mods.ErrUnknownTarget) {
		t.Errorf("err = %v, want Upstream-Fehler", err)
	}
}

type flakyAPI struct{ *mock.Modrinth }

func (f flakyAPI) ProjectSupports(_ context.Context, projectID, _, _ string) (bool, error) {
	if projectID == "proj-1" {
		return false, errors.New("503")
	}
	return projectID != "proj-0", nil
}

// Jeder Mod, der in „18/21" fehlt, muss auch genannt sein: derselbe Mod auf
// Server und Client ebenso wie eine fehlgeschlagene Abfrage.
func TestEveryMissingModIsNamed(t *testing.T) {
	mgr, _, _ := setup(t)
	ctx := context.Background()
	mgr.CheckUpdates(ctx, "server", "1.21.11")
	mgr.CheckUpdates(ctx, "client", "1.21.11")
	w := mods.NewWatcher(flakyAPI{mock.NewModrinth()}, mgr, "fabric")
	srv := newJSONServer(t, map[string]string{
		"/manifest": `{"latest":{"release":"1.22"}}`,
		"/fabric":   `[{"version":"1.22","stable":true}]`,
	})
	w.SetEndpoints(srv+"/manifest", srv+"/fabric")
	st, err := w.Check(ctx, "1.21.11", "")
	if err != nil {
		t.Fatal(err)
	}
	named, both := map[string]int{}, false
	for _, list := range []map[string][]string{st.Stragglers, st.Unchecked} {
		for _, profiles := range list {
			both = both || len(profiles) == 2
			for _, p := range profiles {
				named[p]++
			}
		}
	}
	for _, p := range st.Profiles {
		if named[p.Profile] != p.Total-p.Ready {
			t.Errorf("%s: %d/%d bereit, aber %d genannt", p.Profile, p.Ready, p.Total, named[p.Profile])
		}
	}
	if !both || len(st.Unchecked) == 0 {
		t.Errorf("Testvoraussetzung: Mod in beiden Profilen und ein Abfragefehler: %+v / %+v", st.Stragglers, st.Unchecked)
	}
}
