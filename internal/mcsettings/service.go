package mcsettings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
)

// TaskName steht in Sperren und Anzeigen.
const TaskName = "Server-Einstellungen ändern"

var errRunning = errors.New("die Server-Einstellungen werden gerade geändert — bitte danach erneut versuchen")

// Service liest und ändert die Einstellungen. Stoppen, Starten und den
// Schreibzugriff auf die Serverdaten (mc-restore) leiht er sich von World:
// MSM selbst darf dort nur lesen.
type Service struct {
	World *backup.World
	Exec  func(ctx context.Context, cmd string) (string, error) // RCON
	Bus   *events.Bus
	Log   *slog.Logger
	Get   func(string) string
	Set   func(string, string)

	Failed func(reason string) // Änderung nicht übernommen, fürs Audit (nil = egal)

	diffMu  sync.Mutex // Schwierigkeit setzen und nachziehen
	writeMu sync.Mutex // eine Übergabedatei
	stateMu sync.Mutex

	mu     sync.Mutex
	active bool
	step   string
}

const stateKey = "server.settings"

// Result is the outcome of the last change with a restart.
type Result struct {
	Time    time.Time `json:"time"`
	OK      bool      `json:"ok"`
	Message string    `json:"message"`
}

type state struct {
	Last *Result `json:"last,omitempty"`
	Down bool    `json:"down,omitempty"` // MSM hat den Server gestoppt und muss ihn starten

	Difficulty string    `json:"difficulty,omitempty"` // in MSM gewählt; leer = MSM hält sich raus
	Started    time.Time `json:"started"`              // Serverstart, für den sie schon gilt
}

// RuleValue and PropValue are rows in the dashboard.
type RuleValue struct {
	Rule
	Value string `json:"value"`
}

type PropValue struct {
	Prop
	Value  string `json:"value"`
	Locked bool   `json:"locked"` // von der Docker-Konfiguration festgelegt
}

// Status is the dashboard view.
type Status struct {
	Online     bool        `json:"online"`
	Difficulty string      `json:"difficulty,omitempty"`
	Rules      []RuleValue `json:"rules"`
	Props      []PropValue `json:"props"`
	PropsError string      `json:"propsError,omitempty"`
	Icon       Icon        `json:"icon"`
	CanEdit    bool        `json:"canEdit"` // mc-restore ist da
	Players    int         `json:"players"`
	Active     bool        `json:"active"`
	Step       string      `json:"step,omitempty"`
	Last       *Result     `json:"last,omitempty"`
}

func (s *Service) load() (st state) {
	json.Unmarshal([]byte(s.Get(stateKey)), &st)
	return st
}

func (s *Service) change(f func(*state)) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	st := s.load()
	f(&st)
	b, _ := json.Marshal(st)
	s.Set(stateKey, string(b))
}

func (s *Service) file() string { return filepath.Join(s.World.DataDir, "server.properties") }

func (s *Service) env(ctx context.Context) ([]string, error) {
	det, err := s.World.Inspect(ctx)
	return det.Env, err
}

// Active reports whether a change with a restart is running (nil-safe).
func (s *Service) Active() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active
}

// Progress is the cheap part of the status: ohne Fragen an den Server.
func (s *Service) Progress() Status {
	mc := s.World.MC()
	s.mu.Lock()
	defer s.mu.Unlock()
	return Status{Online: mc.Online, Players: mc.PlayersOnline, Active: s.active, Step: s.step, Last: s.load().Last}
}

// Status fragt den laufenden Server und liest server.properties.
func (s *Service) Status(ctx context.Context) Status {
	st := s.Progress()
	st.CanEdit = s.World.Restore.Available()
	st.Icon = s.icon(ctx)
	st.Rules, st.Props = []RuleValue{}, []PropValue{}
	if st.Online && !st.Active {
		if d, err := s.difficulty(ctx); err != nil {
			s.Log.Warn("difficulty not readable", "err", err)
			st.Online = !errors.Is(err, ErrOffline)
		} else {
			st.Difficulty = d
		}
		for _, r := range Rules {
			if !st.Online {
				break
			}
			v, known, err := s.rule(ctx, r, "")
			if err != nil {
				st.Online = false
			} else if known {
				st.Rules = append(st.Rules, RuleValue{r, v})
			}
		}
	}
	if props, err := s.Values(ctx); err != nil {
		st.PropsError = err.Error()
	} else {
		st.Props = props
	}
	return st
}

// Values liest die änderbaren Einträge aus server.properties.
func (s *Service) Values(ctx context.Context) ([]PropValue, error) {
	file, err := readProps(s.file())
	if err != nil {
		return nil, fmt.Errorf("server.properties ist nicht lesbar: %w", err)
	}
	env, err := s.env(ctx)
	if err != nil {
		return nil, fmt.Errorf("Der Minecraft-Container ist nicht lesbar: %w", err)
	}
	out := []PropValue{}
	for _, p := range Props {
		v, ok := file[p.Key]
		if !ok {
			v = p.Default
		}
		out = append(out, PropValue{p, v, lockedBy(env, p.env, p.Key)})
	}
	return out, nil
}

// Die Datei wird überschrieben statt ersetzt: Besitzer und Rechte bleiben.
const (
	patchFile   = "server-einstellungen.txt"
	writeScript = `F=/data/server.properties
D=/data/.msm-restore
umask 077
awk 'NR==FNR{k=$0; sub(/=.*/,"",k); v[k]=$0; next} {k=$0; sub(/=.*/,"",k)} (k in v){if(!d[k]++) print v[k]; next} {print} END{for(k in v) if(!d[k]) print v[k]}' /job/` + patchFile + ` "$F" > "$D/server.properties.neu"
[ -s "$D/server.properties.neu" ]
cp -p "$F" "$D/server.properties.vorher"
cat "$D/server.properties.neu" > "$F"
rm -f "$D/server.properties.neu"
`
	revertScript = `cat /data/.msm-restore/server.properties.vorher > /data/server.properties
`
)

// write trägt Werte in server.properties ein.
func (s *Service) write(ctx context.Context, values map[string]string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var lines []string
	for k, v := range values {
		lines = append(lines, k+"="+escape(v))
	}
	sort.Strings(lines)
	if err := s.World.Restore.JobFile(patchFile, strings.Join(lines, "\n")+"\n"); err != nil {
		return err
	}
	return s.World.Restore.Script(ctx, writeScript, "server.properties schreiben")
}

// Apply schreibt geänderte Werte und startet den Server neu, im Hintergrund.
// changes beschreibt die Änderungen fürs Audit.
func (s *Service) Apply(ctx context.Context, values map[string]string) (changes string, err error) {
	if !s.World.Restore.Available() {
		return "", errors.New("dafür braucht MSM den Container mc-restore (Backups einrichten)")
	}
	file, err := readProps(s.file())
	if err != nil {
		return "", fmt.Errorf("server.properties ist nicht lesbar: %w", err)
	}
	env, err := s.env(ctx)
	if err != nil {
		return "", fmt.Errorf("der Minecraft-Container ist nicht lesbar: %w", err)
	}
	todo, seen := map[string]string{}, 0
	var list []string
	for _, p := range Props {
		v, ok := values[p.Key]
		if !ok {
			continue
		}
		seen++
		if v, err = p.check(v); err != nil {
			return "", err
		}
		old, ok := file[p.Key]
		if !ok {
			old = p.Default
		}
		if v == old {
			continue
		}
		if lockedBy(env, p.env, p.Key) {
			return "", fmt.Errorf("%s ist in der Docker-Konfiguration festgelegt (%s)", p.Label, p.env)
		}
		todo[p.Key] = v
		show := strings.ReplaceAll(v, "\n", " / ")
		if p.Kind == "bool" {
			show = map[string]string{"true": "an", "false": "aus"}[v]
		}
		if p.Kind == "int" {
			show = old + " → " + v
		}
		list = append(list, p.Label+": "+show)
	}
	if seen != len(values) {
		return "", errors.New("unbekannte Einstellung")
	}
	if len(todo) == 0 {
		return "", errors.New("es ist nichts geändert")
	}
	if d := s.load().Difficulty; d != "" {
		todo[difficultyKey] = d
	}
	end, err := s.begin()
	if err != nil {
		return "", err
	}
	go func() {
		defer end()
		restarted, err := s.run(ctx, todo)
		s.finish(restarted, err)
	}()
	return strings.Join(list, ", "), nil
}

func (s *Service) begin() (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active {
		return nil, errRunning
	}
	release, err := s.World.Reserve(TaskName)
	if err != nil {
		return nil, err
	}
	free, err := s.World.Restore.Exclusive()
	if err != nil {
		release()
		return nil, err
	}
	s.active, s.step = true, "Vorbereitung"
	return func() {
		free()
		s.mu.Lock()
		s.active, s.step = false, ""
		s.mu.Unlock()
		release()
	}, nil
}

func (s *Service) setStep(step string) {
	s.mu.Lock()
	s.step = step
	s.mu.Unlock()
	s.Log.Info("server settings", "step", step)
}

// run: warnen, stoppen, schreiben, starten. Startet der Server mit den neuen
// Werten nicht, kommt die alte Datei zurück.
func (s *Service) run(ctx context.Context, values map[string]string) (restarted bool, err error) {
	w := s.World
	det, err := w.Inspect(ctx)
	if err != nil {
		return false, fmt.Errorf("Der Zustand des Servers ist nicht lesbar, es wurde nichts geändert: %w", err)
	}
	if !det.Running {
		s.setStep("Speichere die Einstellungen")
		if err := s.write(ctx, values); err != nil {
			return false, fmt.Errorf("Die Einstellungen ließen sich nicht speichern: %w", err)
		}
		return false, nil
	}
	played := w.MC().PlayersOnline > 0
	s.warn(ctx)
	w.SetDown(true)
	defer w.SetDown(false)
	s.setStep("Stoppe den Server")
	s.change(func(st *state) { st.Down = true })
	defer s.change(func(st *state) { st.Down = false })
	if err := w.Stop(ctx); err != nil {
		return false, s.restart(ctx, fmt.Errorf("Der Server ließ sich nicht stoppen, die Einstellungen sind unverändert: %w", err))
	}
	s.setStep("Speichere die Einstellungen")
	if err := s.write(ctx, values); err != nil {
		return false, s.restart(ctx, fmt.Errorf("Die Einstellungen ließen sich nicht speichern: %w", err))
	}
	s.setStep("Starte den Server")
	startErr := w.StartAndWait(ctx)
	if startErr == nil {
		if played { // sonst bleibt Discord still
			s.Bus.Publish(events.Event{Type: events.TypeRoutineOK, Severity: events.SevSuccess,
				Title: "✅ Server neu gestartet", Message: "Neustart fertig, der Server ist wieder da."})
		}
		return true, nil
	}
	s.setStep("Server startet nicht, hole die alten Einstellungen zurück")
	cause := fmt.Errorf("Der Server startet mit den neuen Einstellungen nicht (%w).", startErr)
	if err := w.Stop(ctx); err != nil {
		return false, fmt.Errorf("%w Er ließ sich auch nicht stoppen: %v", cause, err)
	}
	if err := w.Restore.Script(ctx, revertScript, "server.properties zurückholen"); err != nil {
		return false, fmt.Errorf("%w Die alte Datei ließ sich nicht zurückholen: %v. Sie liegt unter .msm-restore/server.properties.vorher", cause, err)
	}
	if err := w.StartAndWait(ctx); err != nil {
		return false, fmt.Errorf("%w Die alten Einstellungen sind zurück, aber auch damit startet der Server nicht: %v", cause, err)
	}
	return false, fmt.Errorf("%w Die alten Einstellungen sind wieder da und der Server läuft", cause)
}

func (s *Service) restart(ctx context.Context, cause error) error {
	if err := s.World.StartAndWait(ctx); err != nil {
		return fmt.Errorf("%w. Der Server läuft danach nicht: %v", cause, err)
	}
	return fmt.Errorf("%w. Der Server läuft wieder", cause)
}

func (s *Service) warn(ctx context.Context) {
	w := s.World
	if w.MC().PlayersOnline > 0 {
		for m := w.WarnMinutes; m >= 1; m-- {
			s.setStep(fmt.Sprintf("Warne die Spieler, Neustart in %d min", m))
			if _, err := s.Exec(ctx, fmt.Sprintf("say §eDer Server startet in %d Minute(n) kurz neu.", m)); err != nil {
				s.Log.Warn("restart warning failed", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(w.WarnStep):
			}
		}
	}
	if _, err := s.Exec(ctx, "save-all"); err != nil {
		s.Log.Warn("save-all before restart failed", "err", err)
	}
}

func (s *Service) finish(restarted bool, err error) {
	res := &Result{Time: time.Now(), OK: err == nil, Message: "Gespeichert. Die Einstellungen gelten ab dem nächsten Start."}
	if restarted {
		res.Message = "Gespeichert, der Server läuft mit den neuen Einstellungen."
	}
	if err != nil {
		s.Log.Error("server settings failed", "err", err)
		res.Message = err.Error()
		if s.Failed != nil {
			s.Failed(res.Message)
		}
		s.Bus.Publish(events.Event{Type: events.TypeServerSettingsFailed, Severity: events.SevError,
			Title: "⚠️ Server-Einstellungen nicht übernommen", Message: res.Message})
	}
	s.change(func(st *state) { st.Last = res })
}

// Resume startet einen Server wieder, den MSM vor seinem eigenen Neustart
// gestoppt hatte.
func (s *Service) Resume(ctx context.Context) {
	for s.load().Down {
		if end, err := s.begin(); err == nil {
			s.setStep("Starte den Server nach einer Unterbrechung")
			err = s.World.Start(ctx)
			if err == nil {
				s.change(func(st *state) {
					st.Down = false
					st.Last = &Result{Time: time.Now(), Message: "MSM wurde mittendrin neu gestartet. Der Server läuft wieder, bitte prüfe die Werte."}
				})
			}
			end()
			if err == nil {
				return
			}
			s.Log.Warn("server settings resume failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.World.PollStep * 6):
		}
	}
}
