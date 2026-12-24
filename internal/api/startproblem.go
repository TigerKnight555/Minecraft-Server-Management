package api

import (
	"context"
	"os"
	"path/filepath"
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

// startProblem sucht den Grund, warum Minecraft nicht antwortet. "" = keiner
// bekannt oder der Start läuft noch. crashes = automatische Neustarts durch
// Docker seit dem letzten gewollten Start.
func (s *Server) startProblem(ctx context.Context, id string, now time.Time) (reason string, crashes int) {
	d, ok := s.docker.(logReader)
	if !ok {
		return "", 0
	}
	det, err := d.InspectContainer(ctx, id)
	if err != nil {
		s.log.Warn("start problem: inspect failed", "err", err)
		return "", 0
	}
	if det.Running && det.RestartCount == 0 && now.Sub(det.StartedAt) < startPatience {
		return "", 0
	}
	since := det.StartedAt
	if det.RestartCount > 0 {
		// der Fehler steht im Lauf davor; der jetzige ist oft erst Sekunden alt
		since = det.FinishedAt.Add(-startPatience)
	}
	logs, err := d.LogsSince(ctx, id, since, 400)
	if err != nil {
		s.log.Warn("start problem: logs failed", "err", err)
		return "", det.RestartCount
	}
	return upgrade.Diagnose(logs), det.RestartCount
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
			if now.Sub(e.Time) > visible || seen[e.Action] {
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
			seen[e.Action] = true
			out = append(out, text+" ("+when(e.Time, now)+")")
		}
	}
	if len(out) == 0 {
		return ""
	}
	return "Zuletzt geändert: " + strings.Join(out, "; ") + "."
}
