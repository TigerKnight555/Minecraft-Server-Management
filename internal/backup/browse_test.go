package backup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const steve = "069a79f4-44e9-4726-a5be-fca90e38aaf5"

// Echte Ausgabe von restic 0.18.1 (gekürzt): vier Backups, nach dem dritten
// ist die Welt auf das neue Ablageformat umgezogen.
const browseLog = jobMarker + `
{"time":"2020-01-01T04:00:00Z","id":"00000000"}
` + jobMarker + `
[
{"time":"2026-12-19T04:00:00Z","tree":"ba","paths":["/data"],"summary":{"backup_start":"2026-12-19T04:00:00Z","backup_end":"2026-12-19T04:01:35Z","data_added_packed":1209,"total_files_processed":7,"total_bytes_processed":5000},"id":"378ea5027a18","short_id":"378ea502"},
{"time":"2026-12-20T04:00:00Z","id":"681ab492e1d8"},
{"time":"2026-12-21T04:00:00Z","id":"1885058f8f98"},
{"time":"2026-12-22T04:00:00Z","id":"4002f7e7a456"}]
### dir /data/world/players/data
[
{"matches":[{"path":"/data/world/playerdata/S.dat","mtime":"2026-12-20T20:30:15.5Z","size":7},{"path":"/data/world/players/data/S.dat","mtime":"2026-12-21T19:00:00Z","size":9}],"hits":2,"snapshot":"4002f7e7a456"},
{"matches":[{"path":"/data/world/playerdata/S.dat","mtime":"2026-12-20T20:30:15.5Z","size":7}],"hits":1,"snapshot":"1885058f8f98"},
{"matches":[{"path":"/data/world/playerdata/S.dat","mtime":"2026-12-18T21:00:00Z","size":5}],"hits":1,"snapshot":"681ab492e1d8"},
{"matches":[{"path":"/data/world/playerdata/S.dat","mtime":"2026-12-18T21:00:00Z","size":5}],"hits":1,"snapshot":"378ea5027a18"}]
` + endMarker + "\n"

func TestSnapshotsNewestFirstAndCached(t *testing.T) {
	d := &fakeDocker{logs: browseLog}
	r, dir := newRestoreRunner(t, d)
	list, err := r.Snapshots(context.Background(), false)
	if err != nil || len(list) != 4 || list[0].ID != "4002f7e7a456" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if o := list[3]; o.Size != 5000 || o.Added != 1209 || o.Files != 7 || o.Seconds != 95 {
		t.Errorf("ältestes = %+v", o)
	}
	script, _ := os.ReadFile(filepath.Join(dir, "run.sh"))
	if !strings.Contains(string(script), "--no-lock") || strings.Contains(string(script), "restic restore") {
		t.Errorf("script:\n%s", script)
	}
	d.logs = "kaputt"
	if _, err := r.Snapshots(context.Background(), false); err != nil {
		t.Errorf("Merker nicht benutzt: %v", err)
	}
	if _, err := r.Snapshots(context.Background(), true); err == nil || !strings.Contains(err.Error(), "unvollständig") {
		t.Errorf("abgeschnittene Ausgabe akzeptiert: %v", err)
	}
}

func TestVersionsGroupsIdenticalStates(t *testing.T) {
	r, _ := newRestoreRunner(t, &fakeDocker{logs: browseLog})
	v, err := r.Versions(context.Background(), steve)
	if err != nil || len(v) != 3 {
		t.Fatalf("versions = %+v, %v", v, err)
	}
	if v[0].Size != 9 { // zwei Ablageorte: der heute benutzte zählt
		t.Errorf("neuester Stand = %+v", v[0])
	}
	if v[2].Snapshot != "681ab492e1d8" || v[2].Backups != 2 || !v[2].Saved.Equal(time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC)) {
		t.Errorf("ältester Stand = %+v", v[2])
	}
}

func TestRestoreFromChosenSnapshot(t *testing.T) {
	r, dir := newRestoreRunner(t, &fakeDocker{})
	if _, err := r.RestorePlayer(context.Background(), steve, "681ab492e1d8"); err != nil {
		t.Fatal(err)
	}
	script, _ := os.ReadFile(filepath.Join(dir, "run.sh"))
	if !strings.Contains(string(script), "restic restore 681ab492e1d8 --no-lock --target") || strings.Contains(string(script), "%!") {
		t.Errorf("script:\n%s", script)
	}
	for _, bad := range []string{"latest; rm -rf /", "$(id)", "ABCDEF12", "abc"} {
		if _, err := r.RestorePlayer(context.Background(), steve, bad); err == nil {
			t.Errorf("Backup-ID %q angenommen", bad)
		}
	}
}

func TestJobsRunOneAfterAnother(t *testing.T) {
	r, _ := newRestoreRunner(t, &fakeDocker{logs: browseLog})
	r.job <- struct{}{} // belegt
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := r.Versions(ctx, steve); err != context.DeadlineExceeded {
		t.Errorf("err = %v, want warten bis Abbruch", err)
	}
}
