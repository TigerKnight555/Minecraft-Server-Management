package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
)

// Restore-Test: holt einmal im Monat das neueste Backup vollständig in einen
// Testordner, prüft die Welt darin und räumt wieder auf. Der Ordner liegt im
// Job-Verzeichnis: mc-restore schreibt ihn, MSM liest ihn, und das Backup
// schließt ihn aus. Die echte Welt wird nie angefasst.
//
// Bewusst KEINE Routine: deren Fehler gehen als routine.failed an alle
// Webhooks, auch an den Spieler-Channel. Ergebnisse laufen nur über
// admin.*-Ereignisse.

const (
	testDirName = "test" // unter dem Job-Verzeichnis
	testTarget  = "/data/.msm-restore/" + testDirName
	noSpace     = "### kein-platz "

	testEvery      = 30 * 24 * time.Hour
	testRetryAfter = 7 * 24 * time.Hour
	testMaxHours   = 3

	StateOK      = "ok"
	StateFailed  = "failed"
	StateBlocked = "blocked" // nicht prüfbar (Platz)
)

// Nach dem Test müssen mind. 5 GB und ein Achtel der Platte frei bleiben:
// eine volle Platte ließe Minecraft abstürzen, und ab 90 % meldete der
// Ressourcen-Wächter das im Spieler-Channel. --no-lock: der Test darf das
// nächste Backup nicht blockieren (forget --prune braucht exklusiven Zugriff).
const testScript = browseHead + `T=` + testTarget + `
rm -rf "$T"
NEED=%d
set -- $(df -Pk /data | tail -n 1)
if [ $(($4 - NEED)) -lt $(($2 / 8)) ] || [ $(($4 - NEED)) -lt 5242880 ]; then
  echo "` + noSpace + `$4"
  echo "` + endMarker + `"
  exit 0
fi
mkdir -p "$T"
export GOMAXPROCS=2
if ! nice -n 19 timeout %d restic restore %s --no-lock --target "$T" --verify; then
  rm -rf "$T"
  exit 1
fi
chmod a+rx "$T" "$T/data"
find "$T/data/world" -type d -exec chmod a+rx {} +
find "$T/data/world" -type f -exec chmod a+r {} +
echo "` + endMarker + `"
`

const testCleanup = browseHead + "rm -rf " + testTarget + "\necho \"" + endMarker + "\"\n"

var noSpaceRe = regexp.MustCompile(noSpace + `(\d+)`)

// errBusy: der Container arbeitet schon — kein Urteil über das Backup.
var errBusy = errors.New("läuft bereits")

var errTesting = errors.New("der Restore-Test läuft gerade — bitte in ein paar Minuten erneut versuchen")

// TestResult is the outcome of one restore test.
type TestResult struct {
	Time    time.Time `json:"time"`
	State   string    `json:"state"`
	Message string    `json:"message"`
	Backup  time.Time `json:"backup"` // geprüftes Backup
	Seconds int64     `json:"seconds"`
}

// TestNewest restores the newest backup into the test folder and checks it.
// Ein Fehler heißt „kein Urteil" (belegt/abgebrochen); ein schlechtes Backup
// steht im Ergebnis.
func (r *Restore) TestNewest(ctx context.Context) (res TestResult, err error) {
	started := time.Now()
	finish := func(state, format string, a ...any) (TestResult, error) {
		if ctx.Err() != nil {
			return TestResult{}, ctx.Err()
		}
		res.Time, res.State, res.Message = time.Now(), state, fmt.Sprintf(format, a...)
		res.Seconds = int64(time.Since(started).Seconds())
		return res, nil
	}

	snaps, err := r.Snapshots(ctx, true)
	switch {
	case errors.Is(err, errBusy) || errors.Is(err, errTesting) || errors.Is(err, errRestoring):
		return res, err
	case err != nil:
		return finish(StateFailed, "Das Backup-Archiv ist nicht lesbar: %v", err)
	case len(snaps) == 0:
		return finish(StateFailed, "Es gibt noch kein Backup, das geprüft werden könnte.")
	}
	s := snaps[0]
	res.Backup = s.Time
	if s.Size == 0 {
		return finish(StateBlocked, "Die Größe des Backups ist unbekannt. Ohne sie startet der Test nicht, weil er die Festplatte füllen könnte.")
	}

	if !r.testing.CompareAndSwap(false, true) {
		return res, errTesting
	}
	defer r.testing.Store(false)
	defer r.cleanTest(ctx)

	script := fmt.Sprintf(testScript, s.Size/1024, testMaxHours*3600, s.ID)
	logs, _, err := r.runJob(ctx, script, "restore-test", r.PollStep, testMaxHours*time.Hour+15*time.Minute)
	if errors.Is(err, errBusy) {
		return res, err
	}
	if err != nil {
		return finish(StateFailed, "Das Backup ließ sich nicht vollständig wiederherstellen: %v", err)
	}
	if m := noSpaceRe.FindStringSubmatch(logs); m != nil {
		free, _ := strconv.ParseInt(m[1], 10, 64)
		return finish(StateBlocked, "Zu wenig Platz auf der Festplatte: Der Test braucht %s und eine Reserve, frei sind %s.", gb(s.Size), gb(free*1024))
	}
	if !strings.Contains(logs, endMarker) {
		return finish(StateFailed, "Die Ausgabe der Wiederherstellung ist unvollständig.")
	}
	check, err := CheckWorld(filepath.Join(r.jobDir, testDirName, "data", "world"))
	if err != nil {
		return finish(StateFailed, "Die Dateien ließen sich wiederherstellen, aber die Welt ist nicht brauchbar: %v", err)
	}
	if n := len(check.Broken); n > 0 {
		return finish(StateFailed, "%d von %d Weltdateien sind beschädigt, z. B. %s. Das Archiv selbst ist heil, der Schaden steckt also vermutlich schon in der laufenden Welt.",
			n, check.Regions, check.Broken[0])
	}
	return finish(StateOK, "%s vollständig wiederhergestellt, %d Weltdateien und %d Spielerstände geprüft.", gb(s.Size), check.Regions, check.Players)
}

func gb(b int64) string {
	if b < 1<<30 {
		return fmt.Sprintf("%d MB", b>>20)
	}
	return strings.Replace(fmt.Sprintf("%.1f GB", float64(b)/(1<<30)), ".", ",", 1)
}

func (r *Restore) testLeftover() bool {
	_, err := os.Stat(filepath.Join(r.jobDir, testDirName))
	return err == nil
}

// cleanTest removes the test folder (gehört root, MSM darf es nicht selbst).
// Scheitert es, räumt der Tester beim nächsten Takt auf.
func (r *Restore) cleanTest(ctx context.Context) {
	if !r.testLeftover() {
		return
	}
	if _, _, err := r.fileJob(ctx, false, testCleanup, "testordner aufräumen", min(r.PollStep, time.Second), r.Timeout); err != nil {
		r.log.Warn("restore test cleanup failed", "err", err)
	}
}

// Tester decides when the restore test runs and reports its result.
type Tester struct {
	Restore *Restore
	Bus     *events.Bus
	Log     *slog.Logger
	Get     func(key string) string
	Set     func(key, value string)

	Enabled    func() bool
	Busy       func() bool                                    // Routine, Update oder Wartung aktiv
	Players    func() int                                     // gerade online
	LastBackup func(context.Context) (time.Time, bool, error) // nil = kein automatischer Lauf

	mu      sync.Mutex
	running bool
	note    string // warum der letzte Lauf kein Ergebnis hat
}

const testStateKey = "backup.restoretest"

type testState struct {
	Last   *TestResult `json:"last,omitempty"`
	LastOK time.Time   `json:"lastOk"`
}

// TestStatus is the dashboard view.
type TestStatus struct {
	Running bool        `json:"running"`
	Last    *TestResult `json:"last,omitempty"`
	LastOK  time.Time   `json:"lastOk"`
	Next    time.Time   `json:"next"` // frühestens; vergangen = nach dem nächsten Backup
	Note    string      `json:"note,omitempty"`
}

func (t *Tester) state() (s testState) {
	json.Unmarshal([]byte(t.Get(testStateKey)), &s)
	return s
}

func (s testState) next() time.Time {
	if s.Last == nil {
		return time.Time{}
	}
	if s.Last.State == StateOK {
		return s.Last.Time.Add(testEvery)
	}
	return s.Last.Time.Add(testRetryAfter)
}

func (t *Tester) Status() TestStatus {
	s := t.state()
	t.mu.Lock()
	defer t.mu.Unlock()
	return TestStatus{Running: t.running, Last: s.Last, LastOK: s.LastOK, Next: s.next(), Note: t.note}
}

// Run checks every ten minutes whether a test is due.
func (t *Tester) Run(ctx context.Context) {
	tick := time.NewTicker(10 * time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if t.Busy() {
			continue
		}
		// Rest eines Tests, den ein Neustart unterbrochen hat
		if !t.Status().Running && t.Restore.testLeftover() {
			t.Restore.cleanTest(ctx)
		}
		if t.due(ctx, time.Now()) {
			if err := t.Start(ctx); err != nil {
				t.Log.Warn("restore test not started", "err", err)
			}
		}
	}
}

// due: Test überfällig, seit dem letzten Versuch gab es ein neues Backup,
// und es stört niemanden — keiner online oder das Backup lief eben erst.
func (t *Tester) due(ctx context.Context, now time.Time) bool {
	if t.LastBackup == nil || !t.Enabled() {
		return false
	}
	s := t.state()
	if now.Before(s.next()) {
		return false
	}
	last, found, err := t.LastBackup(ctx)
	if err != nil || !found || (s.Last != nil && !last.After(s.Last.Time)) {
		return false
	}
	return t.Players() == 0 || now.Sub(last) < time.Hour
}

// Start runs one test in the background.
func (t *Tester) Start(ctx context.Context) error {
	if t.Busy() {
		return errors.New("gerade läuft eine Routine, ein Update oder eine Wartung — bitte danach erneut versuchen")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.running {
		return errors.New("der Restore-Test läuft bereits")
	}
	t.running, t.note = true, ""
	go t.run(ctx)
	return nil
}

func (t *Tester) run(ctx context.Context) {
	started := time.Now()
	res, err := t.Restore.TestNewest(ctx)
	note := ""
	if err != nil {
		note = "Der letzte Versuch wurde abgebrochen: " + err.Error()
	} else if res.State == StateFailed && t.disturbed(ctx, started) {
		// ein gleichzeitiges Backup räumt im Archiv auf — kein Beweis für
		// ein schlechtes Backup, also kein Alarm
		note = "Der letzte Versuch wurde von einem anderen Ablauf gestört und wird nach dem nächsten Backup wiederholt."
	}
	if note != "" {
		t.Log.Warn("restore test without result", "err", err, "message", res.Message)
	} else {
		s := t.state()
		wasBad := s.Last != nil && s.Last.State != StateOK
		s.Last = &res
		if res.State == StateOK {
			s.LastOK = res.Time
		}
		b, _ := json.Marshal(s)
		t.Set(testStateKey, string(b))
		t.report(res, wasBad)
	}
	t.mu.Lock()
	t.running, t.note = false, note
	t.mu.Unlock()
}

func (t *Tester) disturbed(ctx context.Context, since time.Time) bool {
	if t.Busy() {
		return true
	}
	if t.LastBackup == nil {
		return false
	}
	last, found, err := t.LastBackup(ctx)
	return err == nil && found && last.After(since)
}

// report: nur Probleme und die Entwarnung danach — Stille heißt alles gut.
func (t *Tester) report(res TestResult, wasBad bool) {
	ev := events.Event{Type: events.TypeRestoreTestFailed, Message: res.Message}
	switch {
	case res.State == StateFailed:
		ev.Severity, ev.Title = events.SevError, "🧪 Restore-Test fehlgeschlagen"
	case res.State == StateBlocked:
		ev.Severity, ev.Title = events.SevWarn, "🧪 Restore-Test nicht möglich"
	case wasBad:
		ev.Type, ev.Severity, ev.Title = events.TypeRestoreTestOK, events.SevSuccess, "🧪 Restore-Test wieder in Ordnung"
	default:
		return
	}
	if !res.Backup.IsZero() {
		ev.Fields = []events.Field{{Name: "Geprüftes Backup", Value: res.Backup.Local().Format("02.01.2006 15:04")}}
	}
	t.Bus.Publish(ev)
}
