package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/perfreport"
)

// Diagnose-Bericht: alles für die Fehlersuche als Textdatei. Zugangsdaten und
// IP-Adressen werden am Ende über den ganzen Text verdeckt.

// Umgebungsvariablen von mc-fabric, deren Wert harmlos ist. Alle anderen
// zeigen nur ihren Namen, auch wenn später neue dazukommen.
var plainEnv = regexp.MustCompile(`^(TZ|TYPE|VERSION|JAVA_VERSION|(INIT_|MAX_)?MEMORY|JVM_(XX_)?OPTS|USE_\w+_FLAGS|FABRIC_LOADER_VERSION|ENABLE_(QUERY|RCON)|(QUERY|RCON|SERVER)_PORT|VIEW_DISTANCE|SIMULATION_DISTANCE|MAX_PLAYERS|DIFFICULTY|UID|GID)$`)

var secretEnv = regexp.MustCompile(`PASSWORD|TOKEN|SECRET|KEY`)

var (
	reAnsi     = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
	reWebhook  = regexp.MustCompile(`(/api/webhooks/)[^\s"']+`)
	reUserinfo = regexp.MustCompile(`://[^/@\s"']+@`)
	reIPv4     = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	reIPv6     = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{1,4}:){7}[0-9a-f]{1,4}\b|\b(?:[0-9a-f]{1,4}:){1,6}(?::[0-9a-f]{1,4}){1,6}\b|\b(?:[0-9a-f]{1,4}:){2,7}:`)
	reAuth     = regexp.MustCompile(`(?i)((?:bearer|basic)\s+|(?:password|passwort|token|secret|rlkey|api_?key)["']?\s*[:=]\s*["']?)([^\s"',;&()]{6,})`)
)

func (s *Server) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	now := time.Now()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="msm-diagnose-`+now.Format("2006-01-02-1504")+`.txt"`)
	var secrets []string
	if s.secrets != nil {
		secrets = s.secrets()
	}
	text, more := s.diagnostics(ctx, now)
	fmt.Fprint(w, redact(text, append(secrets, more...)))
}

// redact verdeckt bekannte Zugangsdaten und alles, was danach aussieht.
func redact(text string, secrets []string) string {
	text = reAnsi.ReplaceAllString(text, "")
	// längste zuerst, sonst bleibt der Rest eines längeren Werts stehen
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	for _, v := range secrets {
		if len(v) < 4 {
			continue // würde halbe Wörter ersetzen
		}
		text = strings.ReplaceAll(text, v, "(verdeckt)")
		text = strings.ReplaceAll(text, url.QueryEscape(v), "(verdeckt)")
	}
	text = reWebhook.ReplaceAllString(text, "${1}(verdeckt)")
	text = reUserinfo.ReplaceAllString(text, "://(verdeckt)@")
	text = reAuth.ReplaceAllString(text, "${1}(verdeckt)")
	text = reIPv6.ReplaceAllString(text, "(IP verdeckt)")
	return reIPv4.ReplaceAllString(text, "(IP verdeckt)")
}

// diagnostics liefert den Bericht und die Zugangsdaten von mc-fabric, die
// darin (etwa im Log) noch vorkommen können.
func (s *Server) diagnostics(ctx context.Context, now time.Time) (report string, secrets []string) {
	var b strings.Builder
	section := func(title string) { fmt.Fprintf(&b, "\n===== %s =====\n", title) }
	line := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	stamp := func(t time.Time) string {
		if t.IsZero() {
			return "nie"
		}
		return t.Local().Format("02.01.2006 15:04:05")
	}

	line("MSM-Diagnose vom %s", stamp(now))
	line("Zugangsdaten und IP-Adressen sind verdeckt. Spielernamen stehen weiter in den Logs.")
	if s.selfupdate != nil {
		st := s.selfupdate.Status()
		line("MSM %s, neueste Version %s", st.Current, orDash(st.Latest))
		if st.Result != nil {
			line("Letztes Update: %s nach %s: %s", st.Result.State, st.Result.To, st.Result.Message)
		}
	}

	section("Was ist los?")
	for _, i := range s.attention(ctx, now) {
		line("[%s] %s: %s", i.Level, i.Title, i.Detail)
	}

	snap := s.collector.Snapshot()
	section("Minecraft")
	mc := snap.MC
	line("Online: %t, Version %s, Fabric-Loader %s", mc.Online, orDash(mc.Version), orDash(mc.Loader))
	line("Spieler: %d von %d, TPS %.1f, MSPT %.1f", mc.PlayersOnline, mc.PlayersMax, mc.TPS, mc.MSPT)
	if s.serverSettings != nil {
		props, err := s.serverSettings.Values(ctx)
		if err != nil {
			line("Einstellungen nicht lesbar: %v", err)
		}
		for _, p := range props {
			line("%s = %s", p.Key, strings.ReplaceAll(p.Value, "\n", " / "))
		}
	}

	section("Rechner")
	h, gib := snap.Host, float64(1<<30)
	line("CPU %.0f %%, Last %.2f / %.2f / %.2f, läuft seit %s", h.CPUPercent, h.Load1, h.Load5, h.Load15, time.Duration(h.UptimeSec)*time.Second)
	line("RAM %.1f von %.1f GiB, Festplatte %.0f von %.0f GiB, NAS erreichbar: %t",
		float64(h.MemUsed)/gib, float64(h.MemTotal)/gib, float64(h.DiskUsed)/gib, float64(h.DiskTotal)/gib, h.NASOnline)

	section("Container")
	d, _ := s.docker.(logReader)
	for _, c := range snap.Containers {
		line("%-16s %-10s %s (%s)", c.Name, c.State, c.Status, c.Image)
		if d == nil || c.Name != s.mcContainer {
			continue
		}
		det, err := d.InspectContainer(ctx, c.ID)
		if err != nil {
			line("  nicht lesbar: %v", err)
			continue
		}
		line("  gestartet %s, automatische Neustarts %d, letzter Exit-Code %d", stamp(det.StartedAt), det.RestartCount, det.ExitCode)
		for _, e := range det.Env {
			name, value, _ := strings.Cut(e, "=")
			if !plainEnv.MatchString(name) {
				if secretEnv.MatchString(name) {
					secrets = append(secrets, value)
				}
				value = "(gesetzt)"
			}
			line("  %s=%s", name, value)
		}
	}

	if s.modmgr != nil {
		for _, p := range s.modmgr.Profiles() {
			section("Mods: " + p.Name)
			for _, e := range s.modmgr.Entries(p.Name) {
				line("%s/%s  %s %s %s", e.Category, e.Filename, e.Name, e.Version, e.Pending)
			}
			// ohne Update-Prüfung sind die Einträge leer, die Dateien zählen
			if len(s.modmgr.Entries(p.Name)) == 0 {
				files, _ := filepath.Glob(filepath.Join(p.Dirs["mods"], "*.jar"))
				for _, f := range files {
					line("%s", filepath.Base(f))
				}
			}
		}
	}

	if s.perf != nil {
		section("Leistung")
		if s.perfHistory != nil {
			minutes, err := s.perfHistory.PerfMinutes(ctx)
			changes, err2 := s.perfHistory.PerfChanges(ctx)
			if err != nil || err2 != nil {
				line("Auswertung nicht lesbar: %v %v", err, err2)
			} else {
				r := perfreport.Build(minutes, changes, s.distances(ctx), now, 0)
				line("%s. %s", r.Verdict.Title, r.Verdict.Text)
				for _, l := range r.Levels {
					line("%d Spieler: %d min, Server-Thread %s %%, MSPT %s", l.Players, l.Minutes, num(l.CPU), num(l.MSPT))
				}
			}
		}
		lags, err := s.perf.Lags(ctx, now.Add(-7*24*time.Hour), 20)
		if err != nil {
			line("Lag-Protokoll nicht lesbar: %v", err)
		}
		for _, l := range lags {
			line("Lag %s, %s, MSPT %.0f, GC %.0f ms, %d Spieler: %s", stamp(l.Start), l.End.Sub(l.Start), l.WorstMSPT, l.MaxGCPauseMs, l.Players, l.Diagnosis)
		}
	}

	if s.admin != nil {
		section("Routinen")
		routines, err := s.admin.ListRoutines(ctx)
		if err != nil {
			line("nicht lesbar: %v", err)
		}
		names := map[int64]string{}
		for _, r := range routines {
			names[r.ID] = r.Name
			line("%s: %s, %s, an: %t", r.Name, r.Kind, r.Cron, r.Enabled)
		}
		runs, err := s.admin.RecentRuns(ctx, 20)
		if err != nil {
			line("Läufe nicht lesbar: %v", err)
		}
		for _, r := range runs {
			line("%s  %s  ok: %t  %s", stamp(r.Time), names[r.RoutineID], r.OK, r.Message)
		}
		section("Audit")
		log, err := s.admin.RecentAudit(ctx, 0, 50)
		if err != nil {
			line("nicht lesbar: %v", err)
		}
		for _, e := range log {
			line("%s  %s  %s", stamp(e.Time), e.Action, e.Detail)
		}
	}

	if d != nil {
		for _, l := range []struct {
			name string
			tail int
		}{{s.mcContainer, 300}, {"msm", 200}, {"mc-backup", 60}} {
			for _, c := range snap.Containers {
				if c.Name != l.name {
					continue
				}
				section("Log: " + l.name)
				text, err := d.LogsSince(ctx, c.ID, time.Time{}, l.tail)
				if err != nil {
					line("nicht lesbar: %v", err)
				}
				line("%s", text)
			}
		}
	}
	if s.mcDataDir != "" {
		if name, at := latestCrash(s.mcDataDir); name != "" {
			section("Letzter Absturzbericht: " + name + ", " + stamp(at))
			data, err := os.ReadFile(filepath.Join(s.mcDataDir, "crash-reports", name))
			if err != nil {
				line("nicht lesbar: %v", err)
			}
			lines := strings.Split(string(data), "\n")
			line("%s", strings.Join(lines[:min(len(lines), 150)], "\n"))
		}
	}
	return b.String(), secrets
}

func orDash(s string) string {
	if s == "" {
		return "unbekannt"
	}
	return s
}

func num(v *float64) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf("%.0f", *v)
}
