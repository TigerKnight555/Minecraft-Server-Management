package backup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
)

const testLog = jobMarker + `
{"time":"2026-12-22T04:00:00Z","id":"4002f7e7a456","summary":{"total_bytes_processed":2147483648}}
` + endMarker + "\n"

func newTester(t *testing.T, d *fakeDocker) (*Tester, string, <-chan events.Event) {
	t.Helper()
	r, dir := newRestoreRunner(t, d)
	kv := map[string]string{}
	bus := events.New()
	ch, cancel := bus.Subscribe(8)
	t.Cleanup(cancel)
	return &Tester{
		Restore: r, Bus: bus, Log: testLogger(),
		Get: func(k string) string { return kv[k] }, Set: func(k, v string) { kv[k] = v },
		Enabled: func() bool { return true }, Busy: func() bool { return false }, Players: func() int { return 0 },
	}, filepath.Join(dir, testDirName, "data", "world"), ch
}

func event(ch <-chan events.Event) string {
	select {
	case ev := <-ch:
		return ev.Type + " " + ev.Title
	default:
		return ""
	}
}

func TestRestoreTestReportsOnlyProblemsAndRecovery(t *testing.T) {
	d := &fakeDocker{logs: testLog}
	tt, world, ch := newTester(t, d)
	if err := WriteSampleWorld(world); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	tt.run(ctx)
	st := tt.Status()
	if st.Last == nil || st.Last.State != StateOK || !strings.Contains(st.Last.Message, "2,0 GB") || st.LastOK.IsZero() {
		t.Fatalf("status = %+v / %+v", st, st.Last)
	}
	if e := event(ch); e != "" {
		t.Errorf("Erfolg gemeldet: %q", e)
	}

	region := filepath.Join(world, "region", "r.0.0.mca")
	good, _ := os.ReadFile(region)
	os.WriteFile(region, good[:len(good)-4], 0o644)
	tt.run(ctx)
	if st := tt.Status(); st.Last.State != StateFailed || !strings.Contains(st.Last.Message, "region/r.0.0.mca") {
		t.Errorf("beschädigte Welt: %+v", st.Last)
	}
	if e := event(ch); !strings.HasPrefix(e, events.TypeRestoreTestFailed) {
		t.Errorf("event = %q", e)
	}

	d.logs = jobMarker + "\n" + noSpace + "1048576\n" + strings.TrimPrefix(testLog, jobMarker)
	tt.run(ctx)
	if st := tt.Status(); st.Last.State != StateBlocked || !strings.Contains(st.Last.Message, "frei sind 1,0 GB") {
		t.Errorf("kein Platz: %+v", st.Last)
	}
	event(ch)

	d.logs = testLog
	os.WriteFile(region, good, 0o644)
	tt.run(ctx)
	if e := event(ch); !strings.HasPrefix(e, events.TypeRestoreTestOK) {
		t.Errorf("Entwarnung = %q", e)
	}
}

func TestRestoreTestDisturbedByBackupIsNoVerdict(t *testing.T) {
	tt, _, ch := newTester(t, &fakeDocker{logs: testLog}) // keine Welt -> Fehlschlag
	tt.LastBackup = func(context.Context) (time.Time, bool, error) { return time.Now().Add(time.Minute), true, nil }
	tt.run(context.Background())
	if st := tt.Status(); st.Last != nil || st.Note == "" || event(ch) != "" {
		t.Errorf("status = %+v", st)
	}
}

func TestRestoreTestContainerBusyIsNoVerdict(t *testing.T) {
	tt, _, ch := newTester(t, &fakeDocker{running: true})
	tt.run(context.Background())
	if st := tt.Status(); st.Last != nil || !strings.Contains(st.Note, "läuft bereits") || event(ch) != "" {
		t.Errorf("status = %+v", st)
	}
}

func TestRestoreTestDue(t *testing.T) {
	now := time.Date(2026, 12, 22, 4, 30, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		last    *TestResult
		backup  time.Duration // vor now
		players int
		want    bool
	}{
		"nie getestet":                  {nil, 20 * time.Minute, 0, true},
		"Spieler online, Backup alt":    {nil, 5 * time.Hour, 2, false},
		"Spieler online, Backup frisch": {nil, 20 * time.Minute, 2, true},
		"vor 10 Tagen ok":               {&TestResult{State: StateOK, Time: now.AddDate(0, 0, -10)}, time.Minute, 0, false},
		"vor 31 Tagen ok":               {&TestResult{State: StateOK, Time: now.AddDate(0, 0, -31)}, time.Minute, 0, true},
		"vor 8 Tagen Fehler":            {&TestResult{State: StateFailed, Time: now.AddDate(0, 0, -8)}, time.Minute, 0, true},
		"kein neues Backup seither":     {&TestResult{State: StateFailed, Time: now.AddDate(0, 0, -8)}, 9 * 24 * time.Hour, 0, false},
	} {
		tt, _, _ := newTester(t, &fakeDocker{})
		tt.LastBackup = func(context.Context) (time.Time, bool, error) { return now.Add(-tc.backup), true, nil }
		tt.Players = func() int { return tc.players }
		if tc.last != nil {
			tt.Set(testStateKey, `{"last":{"state":"`+tc.last.State+`","time":"`+tc.last.Time.Format(time.RFC3339)+`"}}`)
		}
		if got := tt.due(context.Background(), now); got != tc.want {
			t.Errorf("%s: due = %v", name, got)
		}
	}
}

func TestOtherJobsRefusedDuringTest(t *testing.T) {
	r, _ := newRestoreRunner(t, &fakeDocker{logs: browseLog})
	r.testing.Store(true)
	if _, err := r.RestorePlayer(context.Background(), steve, ""); err != errTesting {
		t.Errorf("restore: %v", err)
	}
	if _, err := r.Versions(context.Background(), steve); err != errTesting {
		t.Errorf("versions: %v", err)
	}
}
