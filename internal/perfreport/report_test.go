package perfreport

import (
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)

func play(from time.Time, n, players int, cpu, mspt float64) (out []Minute) {
	for i := range n {
		out = append(out, Minute{Time: from.Add(time.Duration(i) * time.Minute), Players: players, CPU: &cpu, MSPT: &mspt})
	}
	return out
}

func join(parts ...[]Minute) (out []Minute) {
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func days(n int) time.Time { return now.Add(-time.Duration(n) * 24 * time.Hour) }

func TestVerdictOverloadedWithAdvice(t *testing.T) {
	min := join(play(days(9), 60, 1, 58, 28), play(days(8), 60, 3, 100, 49), play(days(7), 60, 5, 100, 69), play(days(6), 5, 7, 100, 90))
	r := Build(min, nil, Settings{&Setting{32, false}, &Setting{16, false}}, now, 0)
	if r.Verdict.Title != "Ab 3 Spielern ist der Server überlastet" || r.Verdict.Goto != "server" ||
		!strings.Contains(r.Verdict.Text, "Vorschlag: Sichtweite von 32 auf 10 und Simulationsweite von 16 auf 8 senken.") {
		t.Errorf("verdict = %+v", r.Verdict)
	}
	if len(r.Levels) != 4 || r.Levels[0].State != "good" || r.Levels[1].State != "full" || r.Levels[3].State != "few" {
		t.Errorf("levels = %+v", r.Levels)
	}
	// schon niedrig: kein Rat, der nichts bringt
	r = Build(min, nil, Settings{&Setting{10, false}, &Setting{8, false}}, now, 0)
	if r.Verdict.Goto != "" || !strings.Contains(r.Verdict.Text, "spark") {
		t.Errorf("verdict = %+v", r.Verdict)
	}
	// festgelegt in Docker: der Tab kann es nicht ändern
	r = Build(min, nil, Settings{&Setting{32, true}, nil}, now, 0)
	if r.Verdict.Goto != "" || !strings.Contains(r.Verdict.Text, "Docker-Konfiguration") {
		t.Errorf("verdict = %+v", r.Verdict)
	}
}

func TestVerdictOther(t *testing.T) {
	for _, c := range []struct {
		min   []Minute
		state string
		title string
	}{
		{nil, "few", "Noch zu wenig gemessen"},
		{play(days(2), 40, 2, 50, 20), "good", "Der Server läuft flüssig"},
		{play(days(2), 40, 1, 85, 30), "tight", "Ab 1 Spieler wird es knapp"},
		// knapp bei 2, voll bei 4: das Schlimmere zählt
		{join(play(days(3), 40, 2, 85, 30), play(days(2), 40, 4, 99, 60)), "full", "Ab 4 Spielern ist der Server überlastet"},
	} {
		if v := Build(c.min, nil, Settings{}, now, 0).Verdict; v.State != c.state || v.Title != c.title {
			t.Errorf("verdict = %+v, want %s %q", v, c.state, c.title)
		}
	}
	v := Build(play(days(2), 40, 2, 40, 60), nil, Settings{&Setting{32, false}, nil}, now, 0).Verdict
	if v.State != "full" || v.Goto != "" || !strings.Contains(v.Text, "Lag-Protokoll") {
		t.Errorf("Tick lang, Kern frei: %+v", v)
	}
}

func TestCompareAroundChange(t *testing.T) {
	ch := []Change{{ID: 4, Time: days(5), Text: "Sichtweite: 10"}}
	min := join(
		play(days(10), 60, 3, 100, 49), play(days(9), 60, 5, 100, 69), play(days(8), 60, 1, 58, 28),
		play(days(5), 9, 3, 100, 500), // Vorwarnung und Neustart zählen nicht
		play(days(4), 60, 3, 70, 31), play(days(3), 12, 5, 80, 38), play(days(2), 60, 1, 57, 27))
	r := Build(min, ch, Settings{}, now, 0)
	if r.Selected != 4 || len(r.Compare) != 3 {
		t.Fatalf("report = %+v", r)
	}
	for i, want := range []string{"same", "better", "few"} {
		if r.Compare[i].Result != want {
			t.Errorf("row %d = %+v, want %s", i, r.Compare[i], want)
		}
	}
	if *r.Compare[1].After.MSPT != 31 || r.Compare[1].After.Minutes != 60 {
		t.Errorf("Neustart mitgezählt: %+v", r.Compare[1].After)
	}
	// Tabelle und Ergebnis gelten nur für die Zeit seit der Änderung
	if !r.Changed || r.Verdict.State != "good" {
		t.Errorf("verdict = %+v", r.Verdict)
	}
	if v := Build(min[:180], ch, Settings{}, now, 0); v.Verdict.State != "few" || len(v.Levels) != 0 || len(v.Compare) != 3 {
		t.Errorf("direkt nach der Änderung = %+v", v)
	}
}

func TestChangesWithoutPlayBetweenAreOne(t *testing.T) {
	ch := []Change{
		{ID: 1, Time: days(20), Text: "A"},
		{ID: 2, Time: days(10), Text: "B"}, {ID: 3, Time: days(10).Add(time.Hour), Text: "C"},
	}
	min := join(play(days(25), 60, 2, 50, 40), play(days(15), 60, 2, 50, 30), play(days(5), 60, 2, 50, 20))
	r := Build(min, ch, Settings{}, now, 0)
	if len(r.Changes) != 2 || r.Changes[0].Text != "B, dann C" || r.Selected != 3 ||
		*r.Compare[0].Before.MSPT != 30 || *r.Compare[0].After.MSPT != 20 {
		t.Errorf("report = %+v", r)
	}
	r = Build(min, ch, Settings{}, now, 1)
	if r.Selected != 1 || *r.Compare[0].Before.MSPT != 40 || *r.Compare[0].After.MSPT != 30 {
		t.Errorf("ältere Änderung = %+v", r)
	}
}
