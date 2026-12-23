package mcsettings

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Rule ist eine Spielregel. Minecraft hat die Namen mit 1.21.11 umbenannt;
// Old ist der frühere (leer = gab es nicht).
type Rule struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Hint  string `json:"hint,omitempty"`
	Kind  string `json:"kind"` // bool, int
	Min   int    `json:"min"`
	Max   int    `json:"max"`
	Unit  string `json:"unit,omitempty"`
	old   string
}

var Rules = []Rule{
	{ID: "keep_inventory", Label: "Inventar nach dem Tod behalten", Kind: "bool", old: "keepInventory"},
	{ID: "pvp", Label: "Spieler können sich gegenseitig verletzen", Kind: "bool"},
	{ID: "mob_griefing", Label: "Creeper und Endermen verändern die Welt", Hint: "Aus: Auch Dorfbewohner ernten nicht mehr und Schafe fressen kein Gras.", Kind: "bool", old: "mobGriefing"},
	{ID: "spawn_monsters", Label: "Monster erscheinen", Kind: "bool"},
	{ID: "spawn_phantoms", Label: "Phantome erscheinen", Kind: "bool", old: "doInsomnia"},
	{ID: "advance_time", Label: "Tag und Nacht wechseln", Kind: "bool", old: "doDaylightCycle"},
	{ID: "advance_weather", Label: "Wetter wechselt", Kind: "bool", old: "doWeatherCycle"},
	{ID: "immediate_respawn", Label: "Sofort wiederbeleben, ohne Todesbildschirm", Kind: "bool", old: "doImmediateRespawn"},
	{ID: "players_sleeping_percentage", Label: "So viele Spieler müssen schlafen", Hint: "0 = einer genügt. Über 100 lässt sich die Nacht nicht überspringen.", Kind: "int", Min: 0, Max: 101, Unit: "%", old: "playersSleepingPercentage"},
}

// Difficulties in der Reihenfolge des Spiels.
var Difficulties = []string{"peaceful", "easy", "normal", "hard"}

var (
	reRule       = regexp.MustCompile(`(?:currently|now) set to:? ?(\S+)`)
	reDifficulty = regexp.MustCompile(`(?i)difficulty is (\w+)`)
)

// ErrOffline: ohne laufenden Server gibt es nichts zu lesen oder zu setzen.
var ErrOffline = errors.New("der Minecraft-Server ist nicht erreichbar")

func (s *Service) rule(ctx context.Context, r Rule, value string) (string, bool, error) {
	for _, name := range []string{"minecraft:" + r.ID, r.old} {
		if name == "minecraft:" {
			continue
		}
		if name == "" {
			break
		}
		out, err := s.Exec(ctx, strings.TrimSpace("gamerule "+name+" "+value))
		if err != nil {
			return "", false, fmt.Errorf("%w: %v", ErrOffline, err)
		}
		if m := reRule.FindStringSubmatch(out); m != nil {
			return m[1], true, nil
		}
	}
	return "", false, nil // diese Version kennt die Regel nicht
}

func (s *Service) difficulty(ctx context.Context) (string, error) {
	out, err := s.Exec(ctx, "difficulty")
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrOffline, err)
	}
	if m := reDifficulty.FindStringSubmatch(out); m != nil && slices.Contains(Difficulties, strings.ToLower(m[1])) {
		return strings.ToLower(m[1]), nil
	}
	return "", fmt.Errorf("unerwartete Antwort vom Server: %.100s", out)
}

// SetRule ändert eine Spielregel sofort. Minecraft speichert sie in der Welt.
func (s *Service) SetRule(ctx context.Context, id, value string) (Rule, error) {
	i := slices.IndexFunc(Rules, func(r Rule) bool { return r.ID == id })
	if i < 0 {
		return Rule{}, errors.New("unbekannte Spielregel")
	}
	r := Rules[i]
	value, err := Prop{Label: r.Label, Kind: r.Kind, Min: r.Min, Max: r.Max}.check(value)
	if err != nil {
		return r, err
	}
	got, known, err := s.rule(ctx, r, value)
	switch {
	case err != nil:
		return r, err
	case !known:
		return r, errors.New("der Server hat die Änderung nicht angenommen")
	case got != value:
		return r, fmt.Errorf("der Server meldet weiterhin „%s“", got)
	}
	return r, nil
}

// SetDifficulty wirkt sofort. Dauerhaft wird sie erst durch MSM: Minecraft
// vergisst /difficulty beim Neustart und nimmt den Wert aus
// server.properties. Der Eintrag dort hält aber auch nicht, weil Minecraft die
// Datei z. B. bei /whitelist on aus dem Speicher neu schreibt (Test mit 26.3).
// Deshalb merkt sich MSM die Wahl, siehe keep.
func (s *Service) SetDifficulty(ctx context.Context, value string) error {
	if !slices.Contains(Difficulties, value) {
		return errors.New("unbekannte Schwierigkeit")
	}
	if s.Active() {
		return errRunning
	}
	s.diffMu.Lock()
	defer s.diffMu.Unlock()
	if err := s.sendDifficulty(ctx, value); err != nil {
		return err
	}
	det, _ := s.World.Inspect(ctx)
	s.change(func(st *state) { st.Difficulty, st.Started = value, det.StartedAt })
	// Zusätzlich in die Datei, dann stimmt sie meist schon beim Hochfahren
	if s.World.Restore.Available() {
		go func() {
			if err := s.write(context.WithoutCancel(ctx), map[string]string{difficultyKey: value}); err != nil {
				s.Log.Info("difficulty not written to server.properties", "err", err)
			}
		}()
	}
	return nil
}

func (s *Service) sendDifficulty(ctx context.Context, value string) error {
	out, err := s.Exec(ctx, "difficulty "+value)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrOffline, err)
	}
	if got, err := s.difficulty(ctx); err != nil {
		return err
	} else if got != value {
		return fmt.Errorf("der Server hat die Schwierigkeit nicht geändert: %.100s", out)
	}
	return nil
}

// Watch hält die gewählte Schwierigkeit über Neustarts hinweg.
func (s *Service) Watch(ctx context.Context) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Keep(ctx)
		}
	}
}

// Keep ist ein Takt von Watch. Weicht der Server nach einem Neustart ab,
// gilt die gemerkte Wahl. Weicht er ohne Neustart ab, hat sie jemand im Spiel
// geändert, und das ist die neue Wahl.
func (s *Service) Keep(ctx context.Context) {
	if s.load().Difficulty == "" || s.Active() || !s.World.MC().Online {
		return
	}
	s.diffMu.Lock()
	defer s.diffMu.Unlock()
	st := s.load()
	before, err := s.World.Inspect(ctx)
	if err != nil || !before.Running {
		return
	}
	live, err := s.difficulty(ctx)
	if err != nil {
		return // fährt noch hoch
	}
	if after, err := s.World.Inspect(ctx); err != nil || !after.StartedAt.Equal(before.StartedAt) {
		return // gerade neu gestartet, nächster Takt
	}
	restarted := !before.StartedAt.Equal(st.Started)
	if live != st.Difficulty && restarted {
		if err := s.sendDifficulty(ctx, st.Difficulty); err != nil {
			s.Log.Warn("difficulty not restored", "err", err)
			return
		}
		s.Log.Info("difficulty restored after restart", "from", live, "to", st.Difficulty)
		live = st.Difficulty
	}
	if live != st.Difficulty || restarted {
		s.change(func(st *state) { st.Difficulty, st.Started = live, before.StartedAt })
	}
}
