package api

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/upgrade"
)

// startPatience: so lange darf ein Start dauern, bevor MSM im Log nach einem
// Fehler sucht. Große Welten und Mod-Pakete brauchen Minuten.
const startPatience = 10 * time.Minute

type logReader interface {
	InspectContainer(ctx context.Context, id string) (collector.ContainerDetail, error)
	LogsSince(ctx context.Context, id string, since time.Time, tail int) (string, error)
}

var (
	reRunStart = regexp.MustCompile(`(?m)^.*\[init\] Running as uid`) // erste Zeile jedes Laufs (itzg-Image)
	reReady    = regexp.MustCompile(`: Done \(\d`)                    // Server nimmt Spieler an
	// /stop, RCON oder docker stop
	reStopped = regexp.MustCompile(`Stopping the server|Stopping with rcon-cli`)
)

// startProblem sucht den Grund, warum Minecraft nicht antwortet. "" = keiner
// bekannt oder der Start läuft noch. crashing = Docker startet den Server nach
// Abstürzen immer wieder neu.
func (s *Server) startProblem(ctx context.Context, id string, now time.Time) (reason string, crashing bool) {
	d, ok := s.docker.(logReader)
	if !ok {
		return "", false
	}
	det, err := d.InspectContainer(ctx, id)
	if err != nil {
		s.log.Warn("start problem: inspect failed", "err", err)
		return "", false
	}
	// zwischen zwei Startversuchen meldet Docker weiter „running"
	ended := !det.Running || det.FinishedAt.After(det.StartedAt)
	fresh := now.Sub(det.StartedAt) < startPatience
	// RestartCount zählt auch jedes /stop seit Wochen, er allein beweist nichts
	restarted := det.RestartCount > 0 && (ended || fresh)
	if !ended && fresh && !restarted {
		return "", false
	}
	since := det.StartedAt
	if restarted {
		// der Fehler steht im Lauf davor; der jetzige ist oft erst Sekunden alt
		since = det.FinishedAt.Add(-startPatience)
	}
	logs, err := d.LogsSince(ctx, id, since, 3000)
	if err != nil {
		s.log.Warn("start problem: logs failed", "err", err)
		return "", false
	}
	if m := reStopped.FindAllStringIndex(logs, -1); m != nil {
		logs = logs[m[len(m)-1][1]:] // was vor einem gewollten Stopp war, zählt nicht
	}
	starts := len(reRunStart.FindAllString(logs, -1))
	if restarted {
		reason = upgrade.Diagnose(logs)
		return reason, reason != "" || starts >= 2
	}
	if !ended && (starts == 0 || reReady.MatchString(logs)) {
		return "", false // der Start hat geklappt, der Server hängt aus anderem Grund
	}
	return upgrade.Diagnose(logs), false
}

// recentChanges nennt, was sich in den letzten 24 Stunden am Server geändert
// hat: nach einem Startfehler ist das die erste Spur.
func (s *Server) recentChanges(ctx context.Context, now time.Time) string {
	const visible = 24 * time.Hour
	var out []string
	if s.mcDataDir != "" {
		var newest time.Time
		files, _ := filepath.Glob(filepath.Join(s.mcDataDir, "mods", "*.jar"))
		for _, f := range files {
			if info, err := os.Stat(f); err == nil && info.ModTime().After(newest) {
				newest = info.ModTime()
			}
		}
		if now.Sub(newest) < visible {
			out = append(out, "Server-Mods ("+when(newest, now)+")")
		}
	}
	if s.admin != nil {
		log, err := s.admin.RecentAudit(ctx, 0, 100)
		if err != nil {
			s.log.Warn("start problem: audit failed", "err", err)
		}
		seen := map[string]bool{}
		for _, e := range log {
			if now.Sub(e.Time) > visible {
				continue
			}
			text := ""
			switch e.Action {
			case "loader.changed":
				text = "Fabric-Loader " + strings.Replace(strings.TrimPrefix(e.Detail, "von="), " auf=", " → ", 1)
			case "server.props":
				text = e.Detail
			case "version.upgrade":
				text = "Minecraft-Update auf " + strings.TrimPrefix(e.Detail, "ziel=")
			case "mods.rollback":
				text = "Mods zurückgerollt"
			default:
				continue
			}
			if seen[text] || len(out) == 5 {
				continue
			}
			seen[text] = true
			out = append(out, text+" ("+when(e.Time, now)+")")
		}
	}
	if len(out) == 0 {
		return ""
	}
	return "Zuletzt geändert: " + strings.Join(out, "; ") + "."
}
