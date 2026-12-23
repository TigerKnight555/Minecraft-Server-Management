// Package perfreport wertet die Leistung nach Spielerzahl aus und vergleicht
// sie vor und nach einer Änderung der Server-Einstellungen.
package perfreport

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	MinMinutes = 30                  // darunter ist ein Wert kein Ergebnis
	window     = 30 * 24 * time.Hour // Zeitraum der Tabelle nach Spielerzahl
	settle     = 10 * time.Minute    // Vorwarnung und Neustart nach einer Änderung

	cpuFull, cpuTight   = 95.0, 80.0
	msptFull, msptTight = 50.0, 40.0

	// Werte, die MSM vorschlägt
	goodView, goodSim = 10, 8
)

// Minute ist eine Minute mit Spielern. nil = nicht gemessen.
type Minute struct {
	Time    time.Time
	Players int
	CPU     *float64 // Server-Thread in % eines Kerns
	MSPT    *float64
}

// Change ist eine Änderung der Server-Einstellungen aus dem Audit.
type Change struct {
	ID   int64     `json:"id"`
	Time time.Time `json:"time"`
	Text string    `json:"text"`

	first time.Time // erste Änderung, wenn mehrere zusammengefasst sind
}

// Setting ist ein aktueller Wert; Locked = in der Docker-Konfiguration festgelegt.
type Setting struct {
	Value  int
	Locked bool
}

// Settings: nil = nicht lesbar.
type Settings struct{ View, Simulation *Setting }

// Stats sind Mediane. State: few, good, tight, full.
type Stats struct {
	Minutes int      `json:"minutes"`
	CPU     *float64 `json:"cpu"`
	MSPT    *float64 `json:"mspt"`
	State   string   `json:"state"`
}

type Level struct {
	Players int `json:"players"`
	Stats
}

// Row vergleicht eine Spielerzahl. Result: few, better, same, worse.
type Row struct {
	Players int    `json:"players"`
	Before  Stats  `json:"before"`
	After   Stats  `json:"after"`
	Result  string `json:"result"`
}

// Verdict ist das Ergebnis in Klartext. Goto nennt den passenden Tab.
type Verdict struct {
	State string `json:"state"` // wie Stats.State
	Title string `json:"title"`
	Text  string `json:"text"`
	Goto  string `json:"goto,omitempty"`
}

type Report struct {
	Since    time.Time `json:"since"`
	Changed  bool      `json:"changed"` // Since folgt auf eine Änderung
	Levels   []Level   `json:"levels"`
	Verdict  Verdict   `json:"verdict"`
	Changes  []Change  `json:"changes"` // neueste zuerst
	Selected int64     `json:"selected,omitempty"`
	Compare  []Row     `json:"compare"`
}

// Build erwartet minutes und changes zeitlich aufsteigend. selected ist die ID
// der Änderung für den Vergleich; unbekannt oder 0 = die neueste.
func Build(minutes []Minute, changes []Change, set Settings, now time.Time, selected int64) Report {
	changes = group(minutes, changes)
	r := Report{Since: now.Add(-window), Levels: []Level{}, Changes: []Change{}, Compare: []Row{}}
	// Werte von vor der letzten Änderung sagen nichts über den Stand jetzt
	if n := len(changes); n > 0 {
		if t := changes[n-1].Time.Add(settle); t.After(r.Since) {
			r.Since, r.Changed = t, true
		}
	}
	current := byPlayers(minutes, r.Since, now)
	for _, p := range keys(current) {
		r.Levels = append(r.Levels, Level{p, current[p]})
	}
	r.Verdict = verdict(r.Levels, r.Changed, set)

	pick := len(changes) - 1
	for i := pick; i >= 0; i-- {
		r.Changes = append(r.Changes, changes[i])
		if changes[i].ID == selected {
			pick = i
		}
	}
	if pick < 0 {
		return r
	}
	r.Selected = changes[pick].ID
	var from time.Time
	to := now
	if pick > 0 {
		from = changes[pick-1].Time.Add(settle)
	}
	if pick+1 < len(changes) {
		to = changes[pick+1].first
	}
	before := byPlayers(minutes, from, changes[pick].first)
	after := byPlayers(minutes, changes[pick].Time.Add(settle), to)
	both := map[int]Stats{}
	for p, s := range before {
		both[p] = s
	}
	for p, s := range after {
		both[p] = s
	}
	for _, p := range keys(both) {
		b, a := orFew(before[p]), orFew(after[p])
		r.Compare = append(r.Compare, Row{p, b, a, compare(b, a)})
	}
	return r
}

// group fasst Änderungen zusammen, zwischen denen kaum gespielt wurde: wer
// erst die eine und dann die andere Weite umstellt, will beide zusammen messen.
func group(minutes []Minute, changes []Change) []Change {
	var out []Change
	for _, c := range changes {
		c.first = c.Time
		if n := len(out); n > 0 && played(minutes, out[n-1].Time.Add(settle), c.Time) < MinMinutes {
			c.first = out[n-1].first
			c.Text = out[n-1].Text + ", dann " + c.Text
			out[n-1] = c
			continue
		}
		out = append(out, c)
	}
	return out
}

func played(minutes []Minute, from, to time.Time) (n int) {
	for _, m := range minutes {
		if !m.Time.Before(from) && m.Time.Before(to) {
			n++
		}
	}
	return n
}

func byPlayers(minutes []Minute, from, to time.Time) map[int]Stats {
	count, cpu, mspt := map[int]int{}, map[int][]float64{}, map[int][]float64{}
	for _, m := range minutes {
		if m.Players < 1 || m.Time.Before(from) || !m.Time.Before(to) || (m.CPU == nil && m.MSPT == nil) {
			continue
		}
		count[m.Players]++
		if m.CPU != nil {
			cpu[m.Players] = append(cpu[m.Players], *m.CPU)
		}
		if m.MSPT != nil {
			mspt[m.Players] = append(mspt[m.Players], *m.MSPT)
		}
	}
	out := map[int]Stats{}
	for p, n := range count {
		s := Stats{Minutes: n, CPU: median(cpu[p]), MSPT: median(mspt[p])}
		s.State = state(s)
		out[p] = s
	}
	return out
}

func state(s Stats) string {
	over := func(cpu, mspt float64) bool {
		return (s.CPU != nil && *s.CPU >= cpu) || (s.MSPT != nil && *s.MSPT >= mspt)
	}
	switch {
	case s.Minutes < MinMinutes:
		return "few"
	case over(cpuFull, msptFull):
		return "full"
	case over(cpuTight, msptTight):
		return "tight"
	}
	return "good"
}

func orFew(s Stats) Stats {
	if s.State == "" {
		s.State = "few"
	}
	return s
}

// compare: unter 10 % Unterschied gilt als gleich, das schwankt von allein.
func compare(b, a Stats) string {
	if b.State == "few" || a.State == "few" {
		return "few"
	}
	x, y := b.MSPT, a.MSPT
	if x == nil || y == nil {
		x, y = b.CPU, a.CPU
	}
	switch {
	case x == nil || y == nil:
		return "few"
	case *y <= *x*0.9:
		return "better"
	case *y >= *x*1.1:
		return "worse"
	}
	return "same"
}

func verdict(levels []Level, changed bool, set Settings) Verdict {
	var worst *Level
	most := 0
	for i := range levels {
		l := &levels[i]
		if l.State == "few" {
			continue
		}
		most = l.Players
		if l.State == "full" && (worst == nil || worst.State != "full") || l.State == "tight" && worst == nil {
			worst = l
		}
	}
	switch {
	case most == 0 && changed:
		return Verdict{State: "few", Title: "Nach der letzten Änderung noch zu wenig gemessen",
			Text: fmt.Sprintf("Ein Ergebnis gibt es, sobald mindestens %d Minuten mit Spielern gemessen sind.", MinMinutes)}
	case most == 0:
		return Verdict{State: "few", Title: "Noch zu wenig gemessen",
			Text: fmt.Sprintf("Ein Ergebnis gibt es, sobald mindestens %d Minuten mit Spielern gemessen sind.", MinMinutes)}
	case worst == nil:
		return Verdict{State: "good", Title: "Der Server läuft flüssig", Text: "Gemessen mit bis zu " + players(most) + "."}
	}
	v := Verdict{State: worst.State, Title: "Ab " + players(worst.Players) + " ist der Server überlastet"}
	if worst.State == "tight" {
		v.Title = "Ab " + players(worst.Players) + " wird es knapp"
	}
	if worst.CPU != nil && *worst.CPU < cpuTight {
		v.Text = "Ein Tick dauert lange, obwohl der Server-Thread nicht voll ist. Die Ursache steht am ehesten im Lag-Protokoll unten."
		return v
	}
	v.Text = "Der Server-Thread rechnet die ganze Spielwelt auf einem einzigen Prozessorkern. "
	if worst.State == "full" {
		v.Text += "Dieser Kern ist voll. "
	} else {
		v.Text += "Dieser Kern hat kaum noch Luft. "
	}
	var advice []string
	locked := false
	for _, x := range []struct {
		s    *Setting
		name string
		good int
	}{{set.View, "Sichtweite", goodView}, {set.Simulation, "Simulationsweite", goodSim}} {
		if x.s != nil && x.s.Value > x.good {
			advice = append(advice, fmt.Sprintf("%s von %d auf %d", x.name, x.s.Value, x.good))
			locked = locked || x.s.Locked
		}
	}
	switch {
	case set.View == nil && set.Simulation == nil:
		v.Text += "Die aktuelle Sichtweite und Simulationsweite sind gerade nicht lesbar."
	case len(advice) == 0:
		v.Text += "Sichtweite und Simulationsweite sind schon niedrig. Was den Kern belegt, zeigt eine Messung mit spark: /spark profiler start --timeout 120, während jemand die Welt erkundet."
	default:
		v.Text += "Vorschlag: " + strings.Join(advice, " und ") + " senken."
		if locked {
			v.Text += " Festgelegt ist das in der Docker-Konfiguration, ändern lässt es sich nur dort."
		} else {
			v.Goto = "server"
		}
	}
	return v
}

func players(n int) string {
	if n == 1 {
		return "1 Spieler"
	}
	return fmt.Sprintf("%d Spielern", n)
}

func keys(m map[int]Stats) []int {
	out := make([]int, 0, len(m))
	for p := range m {
		out = append(out, p)
	}
	sort.Ints(out)
	return out
}

func median(v []float64) *float64 {
	if len(v) == 0 {
		return nil
	}
	sort.Float64s(v)
	m := v[len(v)/2]
	if len(v)%2 == 0 {
		m = (m + v[len(v)/2-1]) / 2
	}
	return &m
}
