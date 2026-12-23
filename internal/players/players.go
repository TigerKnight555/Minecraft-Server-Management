// Package players verwaltet Whitelist, Operatoren und Sperren. Gelesen wird
// aus den Dateien des Servers, geändert über seine eigenen Befehle: Er
// speichert die Listen selbst und sofort (Test mit Minecraft 26.3).
package players

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
)

type Service struct {
	DataDir string
	Exec    func(ctx context.Context, cmd string) (string, error) // RCON
	Wait    time.Duration                                         // Pause zwischen zwei Blicken in die Datei (0 = 300 ms)

	mu sync.Mutex // eine Änderung nach der anderen
}

// Player ist eine Zeile im Dashboard.
type Player struct {
	UUID        string    `json:"uuid,omitempty"`
	Name        string    `json:"name"`
	Online      bool      `json:"online"`
	Whitelisted bool      `json:"whitelisted"`
	Op          bool      `json:"op"`
	Banned      bool      `json:"banned"`
	BanReason   string    `json:"banReason,omitempty"`
	LastSeen    time.Time `json:"lastSeen,omitzero"` // letztes Speichern seines Spielstands
}

type Status struct {
	Online      bool     `json:"online"`
	WhitelistOn bool     `json:"whitelistOn"`
	Players     []Player `json:"players"`
	Missing     []string `json:"missing"` // bekannt, aber weder auf der Whitelist noch gesperrt
	Unnamed     int      `json:"unnamed"` // Spielstände, deren Namen der Server nicht mehr kennt
}

var (
	// ErrOffline: Ohne laufenden Server lässt sich nichts ändern.
	ErrOffline = errors.New("der Minecraft-Server ist nicht erreichbar")

	// Der Punkt steht vor Namen von Bedrock-Spielern (Floodgate). Alles andere
	// bleibt draußen, vor allem Selektoren wie @a.
	reName = regexp.MustCompile(`^\.?[A-Za-z0-9_]{1,16}$`)
	reList = regexp.MustCompile(`(?s)players online:(.*)`)
)

type entry struct {
	UUID   string `json:"uuid"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// list liest eine Liste des Servers. Fehlt sie, ist sie leer. Der Server
// könnte sie gerade schreiben, deshalb zählt erst der dritte Fehler.
func (s *Service) list(file string) (out []entry, err error) {
	for try := 0; ; try++ {
		var data []byte
		data, err = os.ReadFile(filepath.Join(s.DataDir, file))
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err == nil {
			out = nil
			if err = json.Unmarshal(data, &out); err == nil {
				return out, nil
			}
		}
		if try == 2 {
			return nil, fmt.Errorf("%s ist nicht lesbar: %w", file, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (s *Service) whitelistOn() (bool, error) {
	data, err := os.ReadFile(filepath.Join(s.DataDir, "server.properties"))
	if err != nil {
		return false, fmt.Errorf("server.properties ist nicht lesbar: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "white-list=true" {
			return true, nil
		}
	}
	return false, nil
}

// read baut die Übersicht aus den Dateien, ohne den Server zu fragen.
func (s *Service) read() (Status, error) {
	st := Status{Players: []Player{}, Missing: []string{}}
	var err error
	if st.WhitelistOn, err = s.whitelistOn(); err != nil {
		return st, err
	}
	byUUID := map[string]*Player{}
	get := func(e entry) *Player {
		id := strings.ToLower(e.UUID)
		p := byUUID[id]
		if p == nil {
			p = &Player{UUID: id}
			byUUID[id] = p
		}
		if p.Name == "" {
			p.Name = e.Name
		}
		return p
	}
	// Wer noch nie da war, hat keinen Spielstand; ohne Welt gibt es keine Liste.
	known, err := backup.ListPlayers(s.DataDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return st, err
	}
	for _, k := range known {
		get(entry{UUID: k.UUID, Name: k.Name}).LastSeen = k.LastSaved
	}
	for file, mark := range map[string]func(*Player, entry){
		"whitelist.json":      func(p *Player, _ entry) { p.Whitelisted = true },
		"ops.json":            func(p *Player, _ entry) { p.Op = true },
		"banned-players.json": func(p *Player, e entry) { p.Banned, p.BanReason = true, e.Reason },
	} {
		entries, err := s.list(file)
		if err != nil {
			return st, err
		}
		for _, e := range entries {
			mark(get(e), e)
		}
	}
	for _, p := range byUUID {
		if p.Name == "" {
			st.Unnamed++
			continue
		}
		st.Players = append(st.Players, *p)
	}
	return st, nil
}

// Status liest die Listen und fragt den Server, wer gerade spielt.
func (s *Service) Status(ctx context.Context) (Status, error) {
	st, err := s.read()
	if err != nil {
		return st, err
	}
	if out, err := s.Exec(ctx, "list"); err == nil {
		st.Online = true
		if m := reList.FindStringSubmatch(out); m != nil {
			for _, name := range strings.Split(m[1], ",") {
				if name = strings.TrimSpace(name); name == "" {
					continue
				}
				if p := find(st.Players, name); p != nil {
					p.Online = true
				} else { // zum ersten Mal da, noch kein Spielstand
					st.Players = append(st.Players, Player{Name: name, Online: true})
				}
			}
		}
	}
	sort.Slice(st.Players, func(i, j int) bool {
		a, b := st.Players[i], st.Players[j]
		if a.Online != b.Online {
			return a.Online
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	for _, p := range st.Players {
		if !p.Whitelisted && !p.Banned {
			st.Missing = append(st.Missing, p.Name)
		}
	}
	return st, nil
}

func find(list []Player, name string) *Player {
	for i := range list {
		if strings.EqualFold(list[i].Name, name) {
			return &list[i]
		}
	}
	return nil
}

// action: cmd ist der Serverbefehl, done prüft das Ergebnis in den Dateien.
type action struct {
	cmd  string
	done func(Player) bool
}

var actions = map[string]action{
	"whitelist-add":    {"whitelist add", func(p Player) bool { return p.Whitelisted }},
	"whitelist-remove": {"whitelist remove", func(p Player) bool { return !p.Whitelisted }},
	"op":               {"op", func(p Player) bool { return p.Op }},
	"deop":             {"deop", func(p Player) bool { return !p.Op }},
	"ban":              {"ban", func(p Player) bool { return p.Banned }},
	"pardon":           {"pardon", func(p Player) bool { return !p.Banned }},
	"kick":             {"kick", nil}, // steht in keiner Datei, siehe Change
}

// Change führt eine Änderung an einem Spieler aus und prüft sie nach.
func (s *Service) Change(ctx context.Context, what, name, reason string) error {
	act, ok := actions[what]
	if !ok {
		return errors.New("unbekannte Aktion")
	}
	if !reName.MatchString(name) {
		return errors.New("ungültiger Name: erlaubt sind Buchstaben ohne Umlaute, Ziffern und _, höchstens 16 Zeichen")
	}
	reason = strings.TrimSpace(reason)
	if !utf8.ValidString(reason) || utf8.RuneCountInString(reason) > 100 || strings.ContainsFunc(reason, unicode.IsControl) {
		return errors.New("der Grund darf höchstens 100 Zeichen in einer Zeile haben")
	}
	cmd := act.cmd + " " + name
	if reason != "" && (what == "ban" || what == "kick") {
		cmd += " " + reason
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out, err := s.Exec(ctx, cmd)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrOffline, err)
	}
	switch {
	case strings.Contains(out, "does not exist"):
		return fmt.Errorf("Minecraft kennt keinen Spieler „%s“. Prüfe die Schreibweise und ob der Server Internet hat", name)
	case what == "kick" && strings.HasPrefix(out, "Kicked "):
		return nil
	case what == "kick" && strings.Contains(out, "No player was found"):
		return fmt.Errorf("%s ist nicht mehr online", name)
	case what == "kick":
		return refused(out)
	}
	return s.verify(out, func(st Status) bool {
		p := find(st.Players, name)
		if p == nil {
			p = &Player{}
		}
		return act.done(*p)
	})
}

// Whitelist schaltet die Whitelist. add kommt vorher auf die Liste; klappt das
// bei einem Spieler nicht, bleibt sie aus, sonst wäre er ausgesperrt. added
// nennt die Eingetragenen, auch wenn es danach scheitert.
func (s *Service) Whitelist(ctx context.Context, on bool, add []string) (added []string, err error) {
	if on {
		var failed []string
		for _, name := range slices.Compact(slices.Sorted(slices.Values(add))) {
			err := s.Change(ctx, "whitelist-add", name, "")
			if errors.Is(err, ErrOffline) {
				return added, err
			}
			if err != nil {
				failed = append(failed, name)
				continue
			}
			added = append(added, name)
		}
		if len(failed) > 0 {
			return added, fmt.Errorf("Die Whitelist bleibt aus, diese Spieler ließen sich nicht eintragen: %s", strings.Join(failed, ", "))
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out, err := s.Exec(ctx, "whitelist "+map[bool]string{true: "on", false: "off"}[on])
	if err != nil {
		return added, fmt.Errorf("%w: %v", ErrOffline, err)
	}
	return added, s.verify(out, func(st Status) bool { return st.WhitelistOn == on })
}

func refused(out string) error {
	return fmt.Errorf("der Server hat die Änderung nicht angenommen: %.150s", out)
}

func (s *Service) verify(out string, done func(Status) bool) error {
	wait := s.Wait
	if wait == 0 {
		wait = 300 * time.Millisecond
	}
	for try := 0; ; try++ {
		st, err := s.read()
		if err == nil && done(st) {
			return nil
		}
		if try == 5 {
			if err != nil {
				return err
			}
			return refused(out)
		}
		time.Sleep(wait)
	}
}
