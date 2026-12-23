// Package mcsettings ändert Minecraft-Einstellungen: Schwierigkeit und
// Spielregeln sofort über RCON, server.properties mit einem Neustart.
package mcsettings

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Prop ist ein änderbarer Eintrag in server.properties. Bewusst nicht dabei:
// Ports, RCON, Weltname, Seed, Online-Modus — damit sperrt man MSM aus,
// erzeugt eine neue Welt oder öffnet den Server für Fremde.
type Prop struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Kind    string `json:"kind"` // int, bool, text
	Min     int    `json:"min"`
	Max     int    `json:"max"`
	Unit    string `json:"unit,omitempty"`
	Hint    string `json:"hint,omitempty"`
	Default string `json:"-"` // Minecrafts Standard, falls der Eintrag fehlt
	env     string // Variable des itzg-Images, die ihn beim Start überschreibt
}

var Props = []Prop{
	{Key: "max-players", Label: "Höchstzahl der Spieler", Kind: "int", Min: 1, Max: 500, Default: "20", env: "MAX_PLAYERS"},
	{Key: "motd", Label: "Text in der Serverliste", Kind: "text", Max: 200, Hint: "Höchstens zwei Zeilen. Farben mit § und einem Zeichen, z. B. §a für Grün.", Default: "A Minecraft Server", env: "MOTD"},
	{Key: "view-distance", Label: "Sichtweite", Kind: "int", Min: 3, Max: 32, Unit: "Chunks", Hint: "Mehr kostet Arbeitsspeicher und Rechenzeit.", Default: "10", env: "VIEW_DISTANCE"},
	{Key: "simulation-distance", Label: "Simulationsweite", Kind: "int", Min: 3, Max: 32, Unit: "Chunks", Hint: "So weit um Spieler herum leben Tiere, Pflanzen und Maschinen. Größter Hebel gegen Lags.", Default: "10", env: "SIMULATION_DISTANCE"},
	{Key: "spawn-protection", Label: "Spawn-Schutz", Kind: "int", Min: 0, Max: 1000, Unit: "Blöcke", Hint: "Hier dürfen nur Operatoren bauen. 0 = aus. Ohne Operatoren wirkt der Schutz nicht.", Default: "16", env: "SPAWN_PROTECTION"},
	{Key: "allow-flight", Label: "Fliegen erlauben", Kind: "bool", Hint: "Aus: Minecraft wirft Spieler raus, die durch Mods oder Ruckler zu lange schweben.", Default: "false", env: "ALLOW_FLIGHT"},
	{Key: "player-idle-timeout", Label: "Untätige Spieler trennen nach", Kind: "int", Min: 0, Max: 1440, Unit: "Minuten", Hint: "0 = nie.", Default: "0", env: "PLAYER_IDLE_TIMEOUT"},
}

const difficultyKey = "difficulty"

// check bringt einen Wert in die gespeicherte Form.
func (p Prop) check(v string) (string, error) {
	switch p.Kind {
	case "bool":
		if v != "true" && v != "false" {
			return "", fmt.Errorf("%s: nur an oder aus", p.Label)
		}
	case "int":
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < p.Min || n > p.Max {
			return "", fmt.Errorf("%s: erlaubt sind ganze Zahlen von %d bis %d", p.Label, p.Min, p.Max)
		}
		return strconv.Itoa(n), nil
	default:
		v = strings.TrimRight(strings.ReplaceAll(v, "\r\n", "\n"), "\n")
		if !utf8.ValidString(v) || utf8.RuneCountInString(v) > p.Max || strings.Count(v, "\n") > 1 {
			return "", fmt.Errorf("%s: höchstens %d Zeichen in zwei Zeilen", p.Label, p.Max)
		}
		for _, r := range v {
			if r < ' ' && r != '\n' {
				return "", fmt.Errorf("%s: enthält Steuerzeichen", p.Label)
			}
		}
	}
	return v, nil
}

// readProps liest server.properties (Java-Format, eine Zeile je Eintrag).
func readProps(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || line[0] == '#' || line[0] == '!' {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			out[unescape(k)] = unescape(v)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("server.properties ist leer")
	}
	return out, nil
}

func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	var units []uint16 // Zeichen außerhalb der BMP stehen als zwei \u-Folgen da
	flush := func() {
		b.WriteString(string(utf16.Decode(units)))
		units = nil
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			flush()
			b.WriteByte(s[i])
			continue
		}
		i++
		if s[i] == 'u' && i+4 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+5], 16, 16); err == nil {
				units = append(units, uint16(n))
				i += 4
				continue
			}
		}
		flush()
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		default:
			b.WriteByte(s[i])
		}
	}
	flush()
	return b.String()
}

func escape(s string) string {
	var b strings.Builder
	for i, r := range s {
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\\', r == ' ' && i == 0:
			b.WriteString(`\` + string(r))
		case r < 0x7f:
			b.WriteRune(r)
		default:
			for _, u := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(&b, `\u%04X`, u)
			}
		}
	}
	return b.String()
}

// lockedBy: Das itzg-Image schreibt gesetzte Variablen bei jedem Start in die
// Datei. Solche Werte hier zu ändern bliebe wirkungslos.
func lockedBy(env []string, name, key string) bool {
	vars := map[string]string{}
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		vars[k] = v
	}
	if strings.EqualFold(vars["OVERRIDE_SERVER_PROPERTIES"], "false") || strings.EqualFold(vars["SKIP_SERVER_PROPERTIES"], "true") {
		return false
	}
	if vars[name] != "" {
		return true
	}
	for _, line := range strings.Split(vars["CUSTOM_SERVER_PROPERTIES"], "\n") {
		if k, _, ok := strings.Cut(strings.TrimSpace(line), "="); ok && k == key {
			return true
		}
	}
	return false
}
