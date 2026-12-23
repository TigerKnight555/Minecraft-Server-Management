package backup

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
)

// Ganze Welt zurücksetzen. Der Ablauf hält die Ausfallzeit kurz und wirft
// nichts weg: Die Welt aus dem Backup entsteht neben der laufenden und wird
// geprüft, erst dann stoppt der Server und die Ordner werden getauscht. Die
// bisherige Welt bleibt liegen, bis der Nutzer sie löscht oder zurückholt.
// Alles liegt im Job-Verzeichnis: selbe Platte (Tausch = Umbenennen), vom
// Backup ausgeschlossen, für MSM lesbar.
const (
	worldNewDir  = "welt-neu"    // im Aufbau, wird aufgeräumt
	worldPrevDir = "welt-vorher" // Rettungskopie
	worldBase    = "/data/.msm-restore/"
	WorldTask    = "Welt zurücksetzen" // Name in Sperren und Anzeigen
)

const stageWorld = browseHead + `T=` + worldBase + worldNewDir + `
rm -rf "$T"
S=%s
NEED=%d
if [ "$NEED" -eq 0 ]; then
  NEED=$(restic stats "$S" --no-lock --mode restore-size --json | sed -n 's/.*"total_size":\([0-9]*\).*/\1/p')
  NEED=$((NEED / 1024))
fi
set -- $(df -Pk /data | tail -n 1)
if [ $(($4 - NEED)) -lt 5242880 ]; then
  echo "` + noSpace + `$4"
  echo "` + endMarker + `"
  exit 0
fi
mkdir -p "$T"
export GOMAXPROCS=2
if ! nice -n 10 restic restore "$S" --no-lock --target "$T" --include /data/world --verify; then
  rm -rf "$T"
  exit 1
fi
if [ ! -f "$T/data/world/level.dat" ]; then
  rm -rf "$T"
  echo "In diesem Backup ist keine Welt enthalten."
  exit 3
fi
chmod a+rx "$T" "$T/data"
find "$T/data/world" -type d -exec chmod a+rx {} +
find "$T/data/world" -type f -exec chmod a+r {} +
echo "` + endMarker + `"
`

// Läuft nur bei gestopptem Server. Nie löschen, bevor beide Umbenennungen
// durch sind.
const swapWorld = browseHead + `N=` + worldBase + worldNewDir + `
O=` + worldBase + worldPrevDir + `
[ -f "$N/data/world/level.dat" ]
[ ! -e "$O" ]
if [ -e /data/world ]; then mv /data/world "$O"; fi
if ! mv "$N/data/world" /data/world; then
  if [ -e "$O" ]; then mv "$O" /data/world; fi
  exit 1
fi
rm -rf "$N"
echo "` + endMarker + `"
`

const undoWorld = browseHead + `N=` + worldBase + worldNewDir + `
O=` + worldBase + worldPrevDir + `
[ -f "$O/level.dat" ]
rm -rf "$N"
if [ -e /data/world ]; then mv /data/world "$N"; fi
if ! mv "$O" /data/world; then
  if [ -e "$N" ]; then mv "$N" /data/world; fi
  exit 1
fi
rm -rf "$N"
echo "` + endMarker + `"
`

const dropWorld = browseHead + "rm -rf " + worldBase + "%s\necho \"" + endMarker + "\"\n"

var errRestoring = errors.New("die Welt oder die Server-Einstellungen werden gerade geändert — bitte danach erneut versuchen")

// World setzt die ganze Welt auf ein Backup zurück.
type World struct {
	Restore *Restore
	Bus     *events.Bus
	Log     *slog.Logger
	Get     func(string) string
	Set     func(string, string)

	// Reserve sperrt Routinen, Updates und Mod-Änderungen für die Dauer.
	Reserve func(name string) (release func(), err error)
	SetDown func(bool) // Ausfall ist gewollt (Down-Wächter)

	MC      func() collector.MCStatus
	Inspect func(context.Context) (collector.ContainerDetail, error)
	Start   func(context.Context) error
	Stop    func(context.Context) error
	Exec    func(ctx context.Context, cmd string) error // RCON
	DataDir string                                      // Serverdaten, nur lesend

	WarnMinutes   int
	WarnStep      time.Duration
	PollStep      time.Duration
	OnlineTimeout time.Duration

	mu     sync.Mutex
	active bool
	step   string
}

// WorldResult is the outcome of the last run.
type WorldResult struct {
	Time    time.Time `json:"time"`
	OK      bool      `json:"ok"`
	Message string    `json:"message"`
}

// WorldRescue beschreibt die noch vorhandene vorherige Welt.
type WorldRescue struct {
	Since  time.Time `json:"since"`  // wann zurückgesetzt wurde
	Backup time.Time `json:"backup"` // auf welchen Stand
}

// WorldStatus is the dashboard view.
type WorldStatus struct {
	Active bool         `json:"active"`
	Step   string       `json:"step,omitempty"`
	Last   *WorldResult `json:"last,omitempty"`
	Rescue *WorldRescue `json:"rescue,omitempty"`
}

const worldKey = "backup.world"

type worldState struct {
	Last   *WorldResult `json:"last,omitempty"`
	Rescue *WorldRescue `json:"rescue,omitempty"`
	Down   bool         `json:"down,omitempty"`
	// Zuletzt kam die Welt vom zweiten Ziel: Dann ist das NAS vielleicht weg,
	// also auch Tauschen, Rückgängig und Aufräumen über dessen Container.
	Second bool `json:"second,omitempty"`
}

func (w *World) load() (s worldState) {
	json.Unmarshal([]byte(w.Get(worldKey)), &s)
	return s
}

func (w *World) save(s worldState) {
	b, _ := json.Marshal(s)
	w.Set(worldKey, string(b))
}

func (w *World) path(dir string) string { return filepath.Join(w.Restore.jobDir, dir) }

func (w *World) has(dir string) bool {
	_, err := os.Stat(w.path(dir))
	return err == nil
}

// Status: ob es eine Rettungskopie gibt, sagt der Ordner, nicht der Speicher.
func (w *World) Status() WorldStatus {
	s := w.load()
	w.mu.Lock()
	st := WorldStatus{Active: w.active, Step: w.step, Last: s.Last}
	w.mu.Unlock()
	if info, err := os.Stat(w.path(worldPrevDir)); err == nil {
		if st.Rescue = s.Rescue; st.Rescue == nil {
			st.Rescue = &WorldRescue{Since: info.ModTime()}
		}
	}
	return st
}

// Active reports whether a run is in progress (nil-safe).
func (w *World) Active() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.active
}

func (w *World) setStep(s string) {
	w.mu.Lock()
	w.step = s
	w.mu.Unlock()
	w.Log.Info("world restore", "step", s)
}

// begin reserves everything a run needs.
func (w *World) begin() (func(), error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.active {
		return nil, errRestoring
	}
	if w.Restore.testing.Load() {
		return nil, errTesting
	}
	release, err := w.Reserve(WorldTask)
	if err != nil {
		return nil, err
	}
	w.active, w.step = true, "Vorbereitung"
	w.Restore.restoring.Store(true)
	return func() {
		w.Restore.restoring.Store(false)
		w.mu.Lock()
		w.active, w.step = false, ""
		w.mu.Unlock()
		release()
	}, nil
}

// Begin starts resetting the world to a backup in the background. src ist
// w.Restore oder dessen Second.
func (w *World) Begin(ctx context.Context, src *Restore, s Snapshot) error {
	if err := src.Blocked(); err != nil {
		return err
	}
	if w.has(worldPrevDir) {
		return errors.New("die Welt von vor dem letzten Zurücksetzen liegt noch da — erst rückgängig machen oder löschen")
	}
	end, err := w.begin()
	if err != nil {
		return err
	}
	st := w.load()
	st.Second = src != w.Restore
	w.save(st)
	go func() {
		defer end()
		note, err := w.reset(ctx, src, s)
		if w.has(worldNewDir) { // Abbruch vor dem Tausch
			w.job(ctx, fmt.Sprintf(dropWorld, worldNewDir), "aufräumen", w.Restore.Timeout)
		}
		when := s.Time.Local().Format("02.01.2006, 15:04 Uhr")
		w.finish(err, "Die Welt hat wieder den Stand vom "+when+"."+note,
			"Die Welt hat wieder den Stand vom "+when+". Alles, was danach gebaut oder gesammelt wurde, ist nicht mehr da.")
	}()
	return nil
}

// Undo brings back the world from before the last reset.
func (w *World) Undo(ctx context.Context) error {
	if !w.has(worldPrevDir) {
		return errors.New("es gibt keine vorherige Welt mehr")
	}
	end, err := w.begin()
	if err != nil {
		return err
	}
	go func() {
		defer end()
		const msg = "Die Welt von vor dem Zurücksetzen ist wieder da."
		w.finish(w.exchange(ctx, undoWorld, func() { w.setRescue(nil) }), msg, msg)
	}()
	return nil
}

// Discard deletes the previous world for good.
func (w *World) Discard(ctx context.Context) error {
	if !w.has(worldPrevDir) {
		return errors.New("es gibt keine vorherige Welt mehr")
	}
	end, err := w.begin()
	if err != nil {
		return err
	}
	defer end()
	w.setStep("Lösche die vorherige Welt")
	if err := w.job(ctx, fmt.Sprintf(dropWorld, worldPrevDir), "vorherige Welt löschen", w.Restore.Timeout); err != nil {
		return err
	}
	w.setRescue(nil)
	return nil
}

// Resume brings things in order after MSM was restarted mid-run: halb
// aufgebaute Welt weg, und ein Server, den MSM gestoppt hatte, wieder an.
func (w *World) Resume(ctx context.Context) {
	for w.has(worldNewDir) || w.load().Down {
		if end, err := w.begin(); err == nil {
			err = w.resume(ctx)
			end()
			if err == nil {
				return
			}
			w.Log.Warn("world restore resume failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(w.PollStep * 6):
		}
	}
}

func (w *World) resume(ctx context.Context) error {
	w.setStep("Räume nach einer Unterbrechung auf")
	if w.load().Down {
		// Abbruch genau zwischen den Umbenennungen: ohne Weltordner würde
		// Minecraft eine neue Welt anlegen
		if _, err := os.Stat(filepath.Join(w.DataDir, "world")); os.IsNotExist(err) && w.has(worldPrevDir) {
			if err := w.job(ctx, undoWorld, "vorherige Welt zurückholen", w.Restore.Timeout); err != nil {
				return err
			}
			w.setRescue(nil)
		}
		if err := w.Start(ctx); err != nil {
			return err
		}
		w.markDown(false)
	}
	if w.has(worldNewDir) {
		return w.job(ctx, fmt.Sprintf(dropWorld, worldNewDir), "aufräumen", w.Restore.Timeout)
	}
	return nil
}

// markDown merkt sich über einen MSM-Neustart hinweg, dass MSM den Server
// gestoppt hat und wieder starten muss.
func (w *World) markDown(down bool) {
	s := w.load()
	s.Down = down
	w.save(s)
}

func (w *World) setRescue(r *WorldRescue) {
	s := w.load()
	s.Rescue = r
	w.save(s)
}

func (w *World) finish(err error, okMsg, playerMsg string) {
	res := &WorldResult{Time: time.Now(), OK: err == nil, Message: okMsg}
	ev := events.Event{Type: events.TypeRestoreOK, Severity: events.SevSuccess, Title: "♻️ Welt zurückgesetzt", Message: playerMsg}
	if err != nil {
		w.Log.Error("world restore failed", "err", err)
		res.Message = err.Error()
		ev = events.Event{Type: events.TypeWorldRestoreFailed, Severity: events.SevError, Title: "⚠️ Welt zurücksetzen hat nicht geklappt", Message: res.Message}
	}
	s := w.load()
	s.Last = res
	w.save(s)
	w.Bus.Publish(ev)
}

func (w *World) job(ctx context.Context, script, what string, timeout time.Duration) error {
	logs, _, err := w.Restore.fileJob(ctx, w.load().Second, script, what, min(w.Restore.PollStep, time.Second), timeout)
	return complete(logs, what, err)
}

func complete(logs, what string, err error) error {
	if err == nil && !strings.Contains(logs, endMarker) {
		err = fmt.Errorf("%s: Ausgabe unvollständig", what)
	}
	return err
}

// reset: aufbauen, prüfen, tauschen. note ergänzt die Erfolgsmeldung.
func (w *World) reset(ctx context.Context, src *Restore, s Snapshot) (note string, err error) {
	const untouched = " Der Server lief weiter, es wurde nichts verändert."
	w.setStep("Hole die Welt aus dem Backup (der Server läuft weiter)")
	const what = "welt aus dem Backup holen"
	logs, _, err := src.repoJob(ctx, fmt.Sprintf(stageWorld, s.ID, s.Size/1024), what, min(src.PollStep, time.Second), testMaxHours*time.Hour)
	if err = complete(logs, what, err); err != nil {
		return "", fmt.Errorf("Die Welt ließ sich nicht aus dem Backup holen.%s Grund: %w", untouched, err)
	}
	if m := noSpaceRe.FindStringSubmatch(logs); m != nil {
		free, _ := strconv.ParseInt(m[1], 10, 64)
		return "", fmt.Errorf("Zu wenig Platz auf der Festplatte: Frei sind %s, gebraucht werden bis zu %s und 5 GB Reserve.%s", gb(free*1024), gb(s.Size), untouched)
	}

	w.setStep("Prüfe die Welt")
	staged := filepath.Join(w.path(worldNewDir), "data", "world")
	check, err := CheckWorld(staged)
	if err != nil {
		return "", fmt.Errorf("Die Welt in diesem Backup ist nicht brauchbar: %w.%s", err, untouched)
	}
	if n := len(check.Broken); n > 0 {
		note = fmt.Sprintf(" Achtung: %d von %d Weltdateien waren schon im Backup beschädigt.", n, check.Regions)
	}
	was, now := DataVersion(staged), DataVersion(filepath.Join(w.DataDir, "world"))
	if was > now && now > 0 {
		return "", fmt.Errorf("Dieses Backup stammt von einer neueren Minecraft-Version, der jetzige Server kann es nicht öffnen.%s", untouched)
	}
	err = w.exchange(ctx, swapWorld, func() { w.setRescue(&WorldRescue{Since: time.Now(), Backup: s.Time}) })
	return note, err
}

// exchange stoppt den Server, tauscht die Ordner und startet ihn wieder.
// Startet er nach dem Zurücksetzen nicht, kommt die vorherige Welt zurück.
func (w *World) exchange(ctx context.Context, script string, swapped func()) error {
	det, err := w.Inspect(ctx)
	if err != nil {
		return fmt.Errorf("Der Zustand des Servers ist nicht lesbar, es wurde nichts getauscht: %w", err)
	}
	wasRunning := det.Running
	if wasRunning {
		w.warn(ctx)
	}
	w.SetDown(true)
	defer w.SetDown(false)

	if wasRunning {
		w.setStep("Stoppe den Server")
		w.markDown(true)
		defer w.markDown(false)
		if err := w.Stop(ctx); err != nil {
			return w.restart(ctx, fmt.Errorf("Der Server ließ sich nicht stoppen, die Welt ist unverändert: %w", err))
		}
	}
	// Nie Ordner tauschen, während Minecraft hineinschreibt
	if det, err := w.Inspect(ctx); err != nil {
		return fmt.Errorf("Der Zustand des Servers ist nach dem Stoppen nicht lesbar, die Welt ist unverändert: %w", err)
	} else if det.Running {
		return errors.New("Der Server läuft wieder, obwohl er gestoppt sein sollte. Die Welt ist unverändert")
	}
	w.setStep("Tausche die Welt")
	if err := w.job(ctx, script, "welt tauschen", w.Restore.Timeout); err != nil {
		err = fmt.Errorf("Der Tausch der Welt ist gescheitert: %w", err)
		if wasRunning {
			return w.restart(ctx, err)
		}
		return err
	}
	swapped()
	if !wasRunning {
		return nil
	}
	w.setStep("Starte den Server")
	startErr := w.startAndWait(ctx)
	if startErr == nil {
		return nil
	}
	if script != swapWorld {
		return fmt.Errorf("Die vorherige Welt liegt wieder an ihrem Platz, aber der Server startet nicht: %w", startErr)
	}

	w.setStep("Server startet nicht, hole die vorherige Welt zurück")
	cause := fmt.Errorf("Der Server startet mit der Welt aus dem Backup nicht (%w).", startErr)
	if err := w.Stop(ctx); err != nil {
		return fmt.Errorf("%w Er ließ sich auch nicht stoppen: %v. Die vorherige Welt ist noch da: Tab „Backups“, „Rückgängig machen“", cause, err)
	}
	if err := w.job(ctx, undoWorld, "vorherige Welt zurückholen", w.Restore.Timeout); err != nil {
		return fmt.Errorf("%w Die vorherige Welt ließ sich nicht zurückholen: %v. Sie liegt im Ordner .msm-restore/%s", cause, err, worldPrevDir)
	}
	w.setRescue(nil)
	if err := w.startAndWait(ctx); err != nil {
		return fmt.Errorf("%w Die vorherige Welt ist zurück, aber auch damit startet der Server nicht: %v", cause, err)
	}
	return fmt.Errorf("%w Die vorherige Welt ist wieder da und der Server läuft", cause)
}

func (w *World) restart(ctx context.Context, cause error) error {
	if err := w.startAndWait(ctx); err != nil {
		return fmt.Errorf("%w. Der Server läuft danach nicht: %v", cause, err)
	}
	return fmt.Errorf("%w. Der Server läuft wieder", cause)
}

func (w *World) warn(ctx context.Context) {
	if w.MC().PlayersOnline > 0 {
		for m := w.WarnMinutes; m >= 1; m-- {
			w.setStep(fmt.Sprintf("Warne die Spieler, Stopp in %d min", m))
			if err := w.Exec(ctx, fmt.Sprintf("say §cDie Welt wird in %d Minute(n) auf ein Backup zurückgesetzt! Was du jetzt noch baust, geht verloren.", m)); err != nil {
				w.Log.Warn("world restore warning failed", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(w.WarnStep):
			}
		}
	}
	if err := w.Exec(ctx, "save-all"); err != nil {
		w.Log.Warn("save-all before world restore failed", "err", err)
	}
}

// startAndWait gilt erst als gelungen, wenn Minecraft antwortet.
func (w *World) startAndWait(ctx context.Context) error {
	started := time.Now()
	if err := w.Start(ctx); err != nil {
		return err
	}
	base := -1
	for deadline := started.Add(w.OnlineTimeout); time.Now().Before(deadline); {
		if st := w.MC(); st.Online && st.Time.After(started) {
			return nil
		}
		if det, err := w.Inspect(ctx); err == nil {
			if base < 0 {
				base = det.RestartCount
			}
			if det.RestartCount-base >= 3 {
				return errors.New("er stürzt beim Start immer wieder ab")
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(w.PollStep):
		}
	}
	return fmt.Errorf("er antwortet nach %d Minuten nicht", int(w.OnlineTimeout.Minutes()))
}

// DataVersion liest die Minecraft-Datenversion einer Welt (0 = unbekannt).
func DataVersion(world string) int32 {
	f, err := os.Open(filepath.Join(world, "level.dat"))
	if err != nil {
		return 0
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return 0
	}
	data, _ := io.ReadAll(io.LimitReader(z, 16<<20))
	key := []byte("\x03\x00\x0bDataVersion") // NBT: Int, Namenslänge 11, Name
	i := bytes.Index(data, key)
	if i < 0 || len(data) < i+len(key)+4 {
		return 0
	}
	return int32(binary.BigEndian.Uint32(data[i+len(key):]))
}
