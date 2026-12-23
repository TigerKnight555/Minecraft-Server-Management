package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
)

// Second kopiert das Backup-Archiv nach jedem gelungenen Backup auf ein
// zweites Ziel (USB-Platte, zweites NAS). Eigener Container: Minecraft läuft
// dabei längst wieder, und ein Fehler berührt das eigentliche Backup nicht.
// Eingerichtet heißt: der Container ist angelegt.
type Second struct {
	Docker     Docker
	Containers resolver
	Container  string
	Get        func(string) string
	Set        func(string, string)
	Bus        *events.Bus
	Log        *slog.Logger

	Timeout  time.Duration // die erste Kopie überträgt das ganze Archiv
	PollStep time.Duration

	restoreContainer string      // siehe Restore.AddSecond
	reading          func() bool // jemand liest gerade vom zweiten Ziel

	mu      sync.Mutex
	running bool
}

const (
	secondKey = "backup.second"

	// SecondSetupCommand legt die Container an (vorher MSM_BACKUP2_PATH setzen).
	SecondSetupCommand = "docker compose --profile backup2 up -d --no-start mc-backup2 " + SecondRestoreContainer
)

func NewSecond(docker Docker, containers resolver, container string, log *slog.Logger) *Second {
	return &Second{
		Docker: docker, Containers: containers, Container: container, Log: log,
		Timeout: 24 * time.Hour, PollStep: 10 * time.Second,
	}
}

// SecondStatus is the dashboard view. State "" = noch nie gelaufen.
type SecondStatus struct {
	Configured bool       `json:"configured"`
	Restore    bool       `json:"restore"` // MSM kann von dort wiederherstellen
	Running    bool       `json:"running"`
	State      string     `json:"state"`
	Time       time.Time  `json:"time"`
	LastOK     *time.Time `json:"lastOk,omitempty"`
	Message    string     `json:"message,omitempty"`
	Command    string     `json:"command"`
}

type secondState struct {
	State   string     `json:"state"`
	Time    time.Time  `json:"time"`
	LastOK  *time.Time `json:"lastOk,omitempty"`
	Message string     `json:"message,omitempty"`
	Started *time.Time `json:"started,omitempty"` // Lauf ohne Ergebnis (MSM-Neustart)
}

func (s *Second) load() (st secondState) {
	json.Unmarshal([]byte(s.Get(secondKey)), &st)
	return st
}

func (s *Second) save(st secondState) {
	b, _ := json.Marshal(st)
	s.Set(secondKey, string(b))
}

func (s *Second) id() (string, bool) { return s.find(s.Container) }

func (s *Second) find(name string) (string, bool) {
	for _, c := range s.Containers.Containers() {
		if c.Name == name {
			return c.ID, true
		}
	}
	return "", false
}

func (s *Second) copying() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// Status returns the current state and the last result.
func (s *Second) Status() SecondStatus {
	_, ok := s.id()
	_, restore := s.find(s.restoreContainer)
	st := s.load()
	s.mu.Lock()
	defer s.mu.Unlock()
	return SecondStatus{
		Configured: ok, Restore: restore, Running: s.running, State: st.State, Time: st.Time,
		LastOK: st.LastOK, Message: st.Message, Command: SecondSetupCommand,
	}
}

// AfterBackup starts a copy if a second target is set up (nil-safe).
func (s *Second) AfterBackup(ctx context.Context) {
	if s == nil {
		return
	}
	if _, ok := s.id(); !ok {
		return
	}
	if err := s.Start(ctx); err != nil {
		s.Log.Warn("second backup not started", "err", err)
	}
}

// Start copies in the background.
func (s *Second) Start(ctx context.Context) error {
	id, ok := s.id()
	if !ok {
		return errors.New("es ist noch kein zweites Backup-Ziel eingerichtet")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return errors.New("die Kopie auf das zweite Ziel läuft bereits")
	}
	s.running = true
	go s.run(context.WithoutCancel(ctx), id, nil)
	return nil
}

// Resume picks up a copy that was running when MSM restarted.
func (s *Second) Resume(ctx context.Context) {
	started := s.load().Started
	if started == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		s.running = true
		// Name statt ID: die Container-Liste ist beim Start noch leer
		go s.run(ctx, s.Container, started)
	}
}

func (s *Second) run(ctx context.Context, id string, resumed *time.Time) {
	defer func() {
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
	}()
	msg := ""
	started := time.Now()
	if resumed != nil {
		started = *resumed
	} else {
		// die Kopie räumt am Ende alte Backups weg, erst zu Ende lesen lassen
		for s.reading != nil && s.reading() {
			time.Sleep(s.PollStep)
		}
		started = time.Now()
		st := s.load()
		st.Started = &started
		s.save(st)
		if err := s.Docker.StartContainer(ctx, id); err != nil {
			msg = "Der Kopier-Container startet nicht. Ist das Laufwerk angeschlossen? " + err.Error()
		}
	}
	if msg == "" {
		det, err := superviseJob(ctx, s.Docker, s.Log, id, started, s.Timeout, s.PollStep)
		switch {
		case ctx.Err() != nil:
			return // MSM beendet sich, Resume macht weiter
		case err != nil:
			msg = err.Error()
		case det.ExitCode != 0:
			logs, _ := s.Docker.TailLogs(ctx, id, 200)
			msg = secondError(det.ExitCode, logs)
		}
	}
	s.record(msg)
}

func (s *Second) record(problem string) {
	prev := s.load()
	st := secondState{State: SelfOK, Time: time.Now(), LastOK: prev.LastOK, Message: problem}
	if problem == "" {
		st.LastOK = &st.Time
	} else {
		st.State = SelfFailed
		s.Log.Error("second backup failed", "err", problem)
	}
	s.save(st)
	if problem != "" && prev.State != SelfFailed {
		s.Bus.Publish(events.Event{
			Type: events.TypeSecondBackupFailed, Severity: events.SevError,
			Title:   "💾 Zweites Backup hat nicht geklappt",
			Message: "Das normale Backup ist in Ordnung, aber die Kopie auf das zweite Ziel fehlt. " + problem,
		})
	}
}

var reSecond = regexp.MustCompile(`(?m)^msm-kopie: (\w+)\s*$`)

func secondError(code int, logs string) string {
	// Der Container wird wiederverwendet: nur der letzte Lauf zählt
	if i := strings.LastIndex(logs, "### msm-kopie-start"); i >= 0 {
		logs = logs[i:]
	}
	if m := lastMatch(reSecond, logs); m != nil {
		switch m[1] {
		case "laufwerk":
			return "Das zweite Ziel liegt auf derselben Platte wie die Serverdaten. Wahrscheinlich ist das Laufwerk nicht eingehängt."
		case "nas":
			return "Das zweite Ziel ist dasselbe Laufwerk wie das erste Backup. Es muss ein eigenes Gerät sein."
		case "quelle":
			return "Das erste Backup-Archiv ist nicht lesbar. Ist das NAS erreichbar?"
		}
	}
	return fmt.Sprintf("restic meldet Fehler %d: %s", code, tailSummary(logs, 300))
}
