package backup

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
)

// Self sichert MSM selbst mit: Datenbank, .env und Client-Paket landen bei
// jedem Backup in einem eigenen restic-Snapshot (Host "msm"). Die laufende
// Datenbank kann restic nicht stimmig lesen, deshalb legt MSM vorher eine
// Kopie an. Ein Fehler hier lässt das Welt-Backup unangetastet.
type Self struct {
	Dir  string                                       // Ordner für die Kopie; restic liest genau diesen
	Copy func(ctx context.Context, path string) error // nil = keine Datenbank (Mock)
	Get  func(string) string
	Set  func(string, string)
	Bus  *events.Bus
	Log  *slog.Logger
}

const (
	SelfOK      = "ok"
	SelfFailed  = "failed"
	SelfMissing = "missing" // Backup-Container stammt noch von vor dieser Funktion

	selfKey = "backup.self"

	// SelfSetupCommand legt den Backup-Container mit den neuen Pfaden an.
	SelfSetupCommand = "docker compose --profile backup up -d --no-start mc-backup"
)

// SelfStatus is the outcome of the last run. State "" = noch kein Backup.
type SelfStatus struct {
	State   string     `json:"state"`
	Time    time.Time  `json:"time"`
	LastOK  *time.Time `json:"lastOk,omitempty"`
	Message string     `json:"message,omitempty"`
	Command string     `json:"command,omitempty"` // auf dem Server auszuführen
}

// Status returns the stored outcome of the last backup.
func (s *Self) Status() SelfStatus {
	var st SelfStatus
	json.Unmarshal([]byte(s.Get(selfKey)), &st) // leer oder kaputt = noch nichts bekannt
	return st
}

func (s *Self) copyPath() string { return filepath.Join(s.Dir, "msm.db") }

// prepare legt die Datenbank-Kopie an.
func (s *Self) prepare(ctx context.Context) error {
	if s.Copy == nil {
		return nil
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	return s.Copy(ctx, s.copyPath())
}

// cleanup entfernt die Kopie: sie enthält Zugangsdaten und belegt Platz.
func (s *Self) cleanup() {
	if s.Copy == nil {
		return
	}
	if err := os.Remove(s.copyPath()); err != nil && !os.IsNotExist(err) {
		s.Log.Warn("db copy cleanup failed", "err", err)
	}
}

// der Backup-Container schreibt den Exit-Code als letzte Zeile
var reSelf = regexp.MustCompile(`(?m)^msm-sicherung: (\d+)\s*$`)

// record wertet den Lauf aus. worldOK: das Welt-Backup selbst gelang —
// sonst (z. B. NAS weg) meldet sich schon das Backup, einmal reicht.
func (s *Self) record(prepErr error, logs string, worldOK bool) {
	prev := s.Status()
	st := SelfStatus{State: SelfOK, Time: time.Now(), LastOK: prev.LastOK}
	switch m := lastMatch(reSelf, logs); {
	case m == nil && !worldOK:
		return
	case m == nil:
		st.State, st.Command = SelfMissing, SelfSetupCommand
		st.Message = "Der Backup-Container kennt die MSM-Daten noch nicht und muss einmal neu angelegt werden."
	case prepErr != nil:
		st.State, st.Message = SelfFailed, "Die Datenbank ließ sich nicht kopieren: "+prepErr.Error()
	case m[1] == "90":
		st.State, st.Message = SelfFailed, "Datenbank-Kopie oder .env war für das Backup nicht lesbar."
	case m[1] != "0":
		if !worldOK {
			return
		}
		st.State, st.Message = SelfFailed, fmt.Sprintf("restic meldet Fehler %s. Details zeigt auf dem Server: docker logs mc-backup", m[1])
	default:
		st.LastOK = &st.Time
	}
	b, _ := json.Marshal(st)
	s.Set(selfKey, string(b))
	if st.State == SelfFailed && prev.State != SelfFailed && s.Bus != nil {
		s.Bus.Publish(events.Event{
			Type: events.TypeSelfBackupFailed, Severity: events.SevError,
			Title:   "💾 MSM-Daten nicht mitgesichert",
			Message: "Das Backup der Welt hat geklappt, aber Einstellungen und Routinen von MSM fehlen darin. " + st.Message,
		})
	}
}
