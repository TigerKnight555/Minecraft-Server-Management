package backup

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Backup-Browser: listet Snapshots und die darin enthaltenen Stände eines
// Spielers. Läuft als Job im mc-restore-Container (einziger Zugang zum
// Repo); das Job-Verzeichnis ist dort read-only, die Antwort kommt deshalb
// über das Container-Log — ein Eintrag je Zeile, weil Docker lange Zeilen
// zerteilt. --no-lock: Lesen soll weder am laufenden prune scheitern noch
// Sperren auf dem NAS hinterlassen.

// Snapshot is one backup in the restic repository.
type Snapshot struct {
	ID      string    `json:"id"`
	Time    time.Time `json:"time"`
	Size    int64     `json:"size"`  // gesicherte Datenmenge
	Added   int64     `json:"added"` // davon neu im Repo belegt
	Files   int64     `json:"files"`
	Seconds int64     `json:"seconds"`
}

// Version is one distinct state of a player file. Snapshot is the newest
// backup containing it, Backups counts how many do.
type Version struct {
	Snapshot string    `json:"snapshot"`
	Backup   time.Time `json:"backup"`
	Saved    time.Time `json:"saved"` // wann der Server die Datei geschrieben hat
	Size     int64     `json:"size"`
	Backups  int       `json:"backups"`
}

// SnapshotCacheFor: so lange gilt die Liste, bevor der Job neu läuft.
const SnapshotCacheFor = 5 * time.Minute

var snapshotRe = regexp.MustCompile(`^[0-9a-f]{8,64}$`)

// ValidSnapshot reports whether s is a restic snapshot id (landet im Skript).
func ValidSnapshot(s string) bool { return snapshotRe.MatchString(s) }

const (
	endMarker = "### msm-job-ende" // fehlt er, war das Log abgeschnitten
	dirMarker = "### dir "

	listSnapshots = `restic snapshots --no-lock --path /data --json > /tmp/msm-snapshots
sed 's/{"time":/\n&/g' /tmp/msm-snapshots
echo
`
)

const browseHead = "set -eu\necho \"" + jobMarker + "\"\n"

const findPlayer = `U="%s"
if [ -d /data/world/players/data ]; then echo "` + dirMarker + `/data/world/players/data"; else echo "` + dirMarker + `/data/world/playerdata"; fi
restic find --no-lock --path /data --json "/data/world/players/data/$U.dat" "/data/world/playerdata/$U.dat" > /tmp/msm-find
sed 's/{"matches":/\n&/g' /tmp/msm-find
echo
`

// Snapshots lists all backups, newest first. Das Ergebnis wird kurz
// gemerkt; refresh erzwingt einen neuen Lauf.
func (r *Restore) Snapshots(ctx context.Context, refresh bool) ([]Snapshot, error) {
	r.cacheMu.Lock()
	list, at := r.cached, r.cachedAt
	r.cacheMu.Unlock()
	if !refresh && !at.IsZero() && time.Since(at) < SnapshotCacheFor {
		return list, nil
	}
	logs, err := r.browse(ctx, listSnapshots)
	if err != nil {
		return nil, err
	}
	list, err = parseSnapshots(logs)
	if err != nil {
		return nil, err
	}
	r.remember(list)
	return list, nil
}

// Versions lists the distinct states of a player file, newest first.
func (r *Restore) Versions(ctx context.Context, uuid string) ([]Version, error) {
	uuid = strings.TrimSpace(uuid)
	if !uuidRe.MatchString(uuid) {
		return nil, fmt.Errorf("ungültige Spieler-UUID %q", uuid)
	}
	logs, err := r.browse(ctx, listSnapshots+fmt.Sprintf(findPlayer, uuid))
	if err != nil {
		return nil, err
	}
	snaps, err := parseSnapshots(logs)
	if err != nil {
		return nil, err
	}
	r.remember(snaps)
	return parseVersions(logs, snaps)
}

func (r *Restore) remember(list []Snapshot) {
	r.cacheMu.Lock()
	r.cached, r.cachedAt = list, time.Now()
	r.cacheMu.Unlock()
}

func (r *Restore) browse(ctx context.Context, body string) (string, error) {
	if err := r.occupied(); err != nil {
		return "", err
	}
	script := browseHead + body + "echo \"" + endMarker + "\"\n"
	logs, _, err := r.repoJob(ctx, script, "backups lesen", min(r.PollStep, time.Second), r.Timeout)
	if err != nil {
		return "", err
	}
	if !strings.Contains(logs, endMarker) {
		return "", fmt.Errorf("backups lesen: Ausgabe unvollständig — bitte erneut versuchen")
	}
	return logs, nil
}

func parseSnapshots(logs string) ([]Snapshot, error) {
	out := []Snapshot{}
	for line := range strings.Lines(logs) {
		if !strings.HasPrefix(line, `{"time":`) {
			continue
		}
		var s struct {
			ID      string    `json:"id"`
			Time    time.Time `json:"time"`
			Summary struct {
				Start time.Time `json:"backup_start"`
				End   time.Time `json:"backup_end"`
				Files int64     `json:"total_files_processed"`
				Size  int64     `json:"total_bytes_processed"`
				Added int64     `json:"data_added_packed"`
			} `json:"summary"` // fehlt bei Snapshots älterer restic-Versionen
		}
		// Decoder statt Unmarshal: hinter dem Objekt steht noch "," oder "]"
		if err := json.NewDecoder(strings.NewReader(line)).Decode(&s); err != nil || !ValidSnapshot(s.ID) {
			return nil, fmt.Errorf("backup-liste nicht lesbar: %.80q", line)
		}
		out = append(out, Snapshot{
			ID: s.ID, Time: s.Time, Size: s.Summary.Size, Added: s.Summary.Added, Files: s.Summary.Files,
			Seconds: int64(s.Summary.End.Sub(s.Summary.Start).Seconds()),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out, nil
}

func parseVersions(logs string, snaps []Snapshot) ([]Version, error) {
	type match struct {
		Path  string    `json:"path"`
		MTime time.Time `json:"mtime"`
		Size  int64     `json:"size"`
	}
	dir := ""
	bySnap := map[string]match{}
	for line := range strings.Lines(logs) {
		if d, ok := strings.CutPrefix(line, dirMarker); ok {
			dir = strings.TrimSpace(d)
			continue
		}
		if !strings.HasPrefix(line, `{"matches":`) {
			continue
		}
		var f struct {
			Matches  []match `json:"matches"`
			Snapshot string  `json:"snapshot"`
		}
		if err := json.NewDecoder(strings.NewReader(line)).Decode(&f); err != nil {
			return nil, fmt.Errorf("spielerstände nicht lesbar: %.80q", line)
		}
		for i, m := range f.Matches {
			// beide Ablageorte im Snapshot: wie restoreScript gewinnt der
			// Ordner, den die Welt jetzt benutzt
			if i == 0 || strings.HasPrefix(m.Path, dir+"/") {
				bySnap[f.Snapshot] = m
			}
		}
	}
	out := []Version{}
	index := map[string]int{}
	for _, s := range snaps { // neueste zuerst -> erster Treffer ist der neueste
		m, ok := bySnap[s.ID]
		if !ok {
			continue
		}
		key := fmt.Sprint(m.MTime.UnixNano(), m.Size)
		if i, ok := index[key]; ok {
			out[i].Backups++
			continue
		}
		index[key] = len(out)
		out = append(out, Version{Snapshot: s.ID, Backup: s.Time, Saved: m.MTime, Size: m.Size, Backups: 1})
	}
	return out, nil
}
