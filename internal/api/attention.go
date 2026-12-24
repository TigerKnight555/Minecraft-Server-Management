package api

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mods"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/notify"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/scheduler"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/storage"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/watchers"
)

// „Was ist los?": sammelt alles, was gerade Aufmerksamkeit braucht. Reine
// Auswertung vorhandener Daten — löst nichts aus und verschickt nichts.

// Stufen, wichtigste zuerst.
const (
	levelError = "error" // etwas ist kaputt
	levelWarn  = "warn"  // bald ansehen
	levelBusy  = "busy"  // läuft gerade
	levelInfo  = "info"  // gut zu wissen
)

var levelRank = map[string]int{levelError: 0, levelWarn: 1, levelBusy: 2, levelInfo: 3}

type attentionItem struct {
	ID     string `json:"id"`
	Level  string `json:"level"`
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	Tab    string `json:"tab,omitempty"` // Tab im Dashboard, der weiterhilft
}

const (
	// ein Backup darf nach dem geplanten Start so lange auf sich warten
	// lassen (Laufzeit, „auf leeren Server warten")
	backupGrace  = 6 * time.Hour
	crashVisible = 24 * time.Hour
	lagWindow    = time.Hour
	windowAhead  = 48 * time.Hour
)

func (s *Server) handleAttention(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"items": s.attention(r.Context(), time.Now())})
}

func (s *Server) attention(ctx context.Context, now time.Time) []attentionItem {
	items := []attentionItem{}
	add := func(level, id, tab, title, detail string) {
		if r := []rune(detail); len(r) > 500 {
			detail = string(r[:500]) + "…"
		}
		items = append(items, attentionItem{ID: id, Level: level, Title: title, Detail: detail, Tab: tab})
	}
	unreadable := func(what string, err error) {
		s.log.Warn("attention: source unreadable", "source", what, "err", err)
		add(levelWarn, "unreadable."+what, "", what+" konnte nicht geprüft werden", err.Error())
	}

	planned := s.attentionRunning(ctx, now, add, unreadable)
	s.attentionServer(ctx, now, planned, add, unreadable)
	s.attentionBackups(ctx, now, add, unreadable)
	s.attentionUpdates(ctx, now, add)

	sort.SliceStable(items, func(i, j int) bool { return levelRank[items[i].Level] < levelRank[items[j].Level] })
	return items
}

type addFunc = func(level, id, tab, title, detail string)
type failFunc = func(what string, err error)

// attentionRunning meldet laufende Vorgänge; true = der Server darf gerade
// aus sein.
func (s *Server) attentionRunning(ctx context.Context, now time.Time, add addFunc, fail failFunc) (planned bool) {
	if s.upgrader != nil && s.upgrader.Active() {
		planned = true
		add(levelBusy, "upgrade", "", "Minecraft-Update läuft", s.upgrader.Status())
	}
	if s.sched != nil {
		if name := s.sched.Busy(); name != "" {
			planned = true
			if s.serverSettings.Active() {
				add(levelBusy, "server.settings", "server", "Server-Einstellungen werden geändert", s.serverSettings.Progress().Step)
			} else if s.world.Active() {
				add(levelBusy, "world", "backups", "Die Welt wird zurückgesetzt", s.world.Status().Step)
			} else {
				add(levelBusy, "routine", "routines", "„"+name+"“ läuft gerade", "")
			}
		}
		planned = planned || s.sched.ExpectedDown()
	}
	if s.restoreTest != nil && s.restoreTest.Status().Running {
		add(levelBusy, "restoretest", "backups", "Restore-Test läuft", "")
	}
	if s.packs != nil && s.packs.Busy() {
		add(levelBusy, "publish", "mods", "Client-Paket wird verschickt", "")
	}
	active := s.maintActive != nil && s.maintActive()
	planned = planned || active
	if s.admin == nil {
		return planned
	}
	windows, err := s.admin.ListWindows(ctx)
	if err != nil {
		fail("Wartungsfenster", err)
	}
	for _, win := range windows {
		switch {
		case win.Ended || win.End.Before(now):
		case !win.Start.After(now):
			add(levelBusy, fmt.Sprintf("maintenance.%d", win.ID), "routines", "Wartung: "+win.Name, "Voraussichtlich bis "+when(win.End, now))
		case win.Start.Sub(now) < windowAhead:
			add(levelInfo, fmt.Sprintf("maintenance.%d", win.ID), "routines", "Wartung geplant: "+win.Name, "Beginnt "+when(win.Start, now))
		}
	}
	return planned
}

func (s *Server) attentionServer(ctx context.Context, now time.Time, planned bool, add addFunc, fail failFunc) {
	snap := s.collector.Snapshot()
	if !snap.MC.Time.IsZero() && !snap.MC.Online && !planned {
		running, id := false, ""
		for _, c := range snap.Containers {
			if c.Name == s.mcContainer {
				running, id = c.State == "running", c.ID
			}
		}
		onPurpose := !running && s.stoppedOnPurpose(ctx)
		reason, crashes := "", 0
		if id != "" && !onPurpose {
			reason, crashes = s.startProblem(ctx, id, now)
			if reason == "" && crashes < 2 {
				crashes = 0 // ein einzelner Neustart kann auch /stop gewesen sein
			}
		}
		if reason != "" || crashes > 0 {
			reason = strings.TrimSpace(reason + " " + s.recentChanges(ctx, now))
		}
		switch {
		case running && crashes > 0:
			if reason == "" {
				reason = "Die Ursache steht im Log unten."
			}
			add(levelError, "server.crashing", "", "Minecraft ist abgestürzt und startet neu", reason)
		case reason != "" && running:
			add(levelError, "server.stuck", "", "Minecraft startet nicht", reason)
		case reason != "":
			add(levelError, "server.down", "", "Minecraft ist offline", reason)
		case running:
			add(levelWarn, "server.starting", "", "Minecraft antwortet nicht", "Der Container läuft. Entweder startet der Server gerade, oder er hängt. Das Log unten zeigt mehr.")
		case onPurpose:
			add(levelInfo, "server.stopped", "", "Minecraft ist ausgeschaltet", "Von Hand gestoppt. Unten bei „Container“ kannst du es wieder starten.")
		default:
			add(levelError, "server.down", "", "Minecraft ist offline", "Der Container läuft nicht. Unten bei „Container“ kannst du ihn starten.")
		}
	}

	limits := watchers.DefaultLimits()
	if s.settings != nil {
		limits = s.settings.Limits()
	}
	if h := snap.Host; h.DiskTotal > 0 {
		if pct := float64(h.DiskUsed) / float64(h.DiskTotal) * 100; pct >= float64(limits.DiskPct) {
			add(levelError, "disk", "", fmt.Sprintf("Festplatte zu %.0f %% voll", pct), "Welt-Speicherung und Backups sind in Gefahr. Bitte Platz schaffen.")
		}
	}
	if h := snap.Host; h.MemTotal > 0 {
		if pct := float64(h.MemUsed) / float64(h.MemTotal) * 100; pct >= float64(limits.MemPct) {
			add(levelWarn, "memory", "perf", fmt.Sprintf("Arbeitsspeicher zu %.0f %% belegt", pct), "Bleibt das so, kann der Server abstürzen.")
		}
	}
	if s.netDegraded != nil && s.netDegraded() {
		add(levelWarn, "internet", "", "Internet ist instabil", "Spieler können Lags oder Verbindungsabbrüche haben.")
	}

	if s.mcDataDir != "" {
		if name, at := latestCrash(s.mcDataDir); now.Sub(at) < crashVisible {
			add(levelWarn, "crash", "", "Minecraft ist abgestürzt: "+when(at, now), "Bericht: crash-reports/"+name)
		}
	}

	if s.perf != nil {
		if open := s.perf.Current().OpenLag; open != nil && open.End.Sub(open.Start) >= 30*time.Second {
			add(levelWarn, "lag", "perf", "Der Server laggt gerade", open.Diagnosis)
		} else if lags, err := s.perf.Lags(ctx, now.Add(-lagWindow), 100); err != nil {
			fail("Lag-Protokoll", err)
		} else if len(lags) >= limits.Lags {
			add(levelWarn, "lag", "perf", fmt.Sprintf("%d Lags in der letzten Stunde", len(lags)), lags[0].Diagnosis)
		}
	}
}

// stoppedOnPurpose: jemand hat den Server über das Dashboard gestoppt.
func (s *Server) stoppedOnPurpose(ctx context.Context) bool {
	ds, ok := s.admin.(interface {
		ListDesiredStates(context.Context) ([]storage.DesiredState, error)
	})
	if !ok {
		return false
	}
	states, err := ds.ListDesiredStates(ctx)
	if err != nil {
		return false
	}
	for _, st := range states {
		if st.Container == s.mcContainer && st.State == "stopped" {
			return true
		}
	}
	return false
}

func latestCrash(dataDir string) (name string, at time.Time) {
	files, _ := filepath.Glob(filepath.Join(dataDir, "crash-reports", "*.txt"))
	for _, f := range files {
		if info, err := os.Stat(f); err == nil && info.ModTime().After(at) {
			name, at = filepath.Base(f), info.ModTime()
		}
	}
	return name, at
}

func (s *Server) attentionBackups(ctx context.Context, now time.Time, add addFunc, fail failFunc) {
	if s.restoreTest != nil {
		if last := s.restoreTest.Status().Last; last != nil {
			switch {
			case last.State == backup.StateFailed:
				add(levelError, "restoretest.failed", "backups", "Restore-Test fehlgeschlagen", last.Message)
			case last.State == backup.StateBlocked && s.settings != nil && s.settings.RestoreTest():
				add(levelWarn, "restoretest.blocked", "backups", "Restore-Test nicht möglich", last.Message)
			}
		}
	}
	if s.serverSettings != nil && !s.serverSettings.Active() {
		if last := s.serverSettings.Progress().Last; last != nil && !last.OK && now.Sub(last.Time) < 24*time.Hour {
			add(levelWarn, "server.settings.failed", "server", "Server-Einstellungen nicht übernommen", last.Message)
		}
	}
	if s.world != nil && !s.world.Active() {
		st := s.world.Status()
		if st.Last != nil && !st.Last.OK && now.Sub(st.Last.Time) < 24*time.Hour {
			add(levelWarn, "world.failed", "backups", "Welt zurücksetzen hat nicht geklappt", st.Last.Message)
		}
		if st.Rescue != nil && now.Sub(st.Rescue.Since) > 7*24*time.Hour {
			add(levelInfo, "world.rescue", "backups", "Eine alte Welt belegt noch Speicherplatz", "Sie stammt von vor dem Zurücksetzen. Brauchst du sie nicht mehr, lösche sie im Tab „Backups“.")
		}
	}
	if s.second != nil {
		if st := s.second.Status(); st.Configured {
			switch {
			case st.Running:
				add(levelBusy, "second", "backups", "Backup wird auf das zweite Ziel kopiert", "")
			case st.State == backup.SelfFailed:
				add(levelWarn, "second.failed", "backups", "Zweites Backup hat nicht geklappt", st.Message)
			}
		}
	}
	if s.selfBackup != nil {
		switch st := s.selfBackup.Status(); st.State {
		case backup.SelfFailed:
			add(levelWarn, "selfbackup.failed", "backups", "MSM-Daten wurden nicht mitgesichert", st.Message)
		case backup.SelfMissing:
			add(levelWarn, "selfbackup.missing", "backups", "MSM-Daten fehlen noch im Backup", "Dafür muss auf dem Server einmal ein Befehl laufen. Du findest ihn im Tab „Backups“.")
		}
	}
	if s.admin == nil {
		return
	}
	routines, err := s.admin.ListRoutines(ctx)
	if err != nil {
		fail("Routinen", err)
		return
	}
	runs, err := s.admin.RecentRuns(ctx, 500)
	if err != nil {
		fail("Routine-Verlauf", err)
		return
	}
	latest := map[int64]storage.RoutineRun{} // letzter echter Lauf je Routine
	var lastOK time.Time                     // letztes gelungenes Backup
	kinds := map[int64]string{}
	for _, r := range routines {
		kinds[r.ID] = r.Kind
	}
	for _, run := range runs { // neueste zuerst
		if run.OK && strings.HasPrefix(run.Message, "übersprungen") {
			continue
		}
		if _, seen := latest[run.RoutineID]; !seen {
			latest[run.RoutineID] = run
		}
		if run.OK && kinds[run.RoutineID] == "backup" && run.Time.After(lastOK) {
			lastOK = run.Time
		}
	}
	// der Verlauf oben ist begrenzt; ein seltenes Backup kann herausfallen
	if st, ok := s.admin.(backup.FreshnessStore); ok {
		if at, found, err := st.LastOKRunForKind(ctx, "backup"); err == nil && found && at.After(lastOK) {
			lastOK = at
		}
	}

	hasBackup, backupFailed := false, false
	waiting := false  // ein verpasstes Backup wird nachgeholt
	var due time.Time // frühester Termin nach dem letzten gelungenen Backup
	for _, r := range routines {
		if !r.Enabled {
			continue
		}
		run, ran := latest[r.ID]
		if r.Kind != "backup" {
			if ran && !run.OK {
				add(levelWarn, fmt.Sprintf("routine.failed.%d", r.ID), "routines", "„"+r.Name+"“ ist fehlgeschlagen", when(run.Time, now)+": "+run.Message)
			}
			continue
		}
		hasBackup = true
		if ran && !run.OK && run.Time.After(lastOK) {
			backupFailed = true
			add(levelError, "backup.failed", "backups", "Letztes Backup fehlgeschlagen", when(run.Time, now)+": "+run.Message)
		}
		if s.sched != nil {
			if slot := s.sched.Missed(r, now); !slot.IsZero() {
				waiting = true
				add(levelInfo, fmt.Sprintf("backup.waiting.%d", r.ID), "routines", "Verpasstes Backup wird nachgeholt", "Geplant war "+when(slot, now)+". MSM wartet, bis 10 Minuten niemand spielt.")
			}
		}
		if next, ok := scheduler.NextRun(r.Cron, lastOK); ok && (due.IsZero() || next.Before(due)) {
			due = next
		}
	}
	switch {
	case !hasBackup:
		add(levelWarn, "backup.none", "routines", "Keine automatische Sicherung eingerichtet", "Lege eine Routine vom Typ „Backup“ an, sonst ist die Welt bei einem Defekt weg.")
	case backupFailed:
	case lastOK.IsZero():
		add(levelWarn, "backup.first", "backups", "Noch kein Backup gelaufen", "Die Routine ist eingerichtet. Im Tab „Backups“ kannst du das erste sofort starten.")
	case !due.IsZero() && now.After(due.Add(backupGrace)) && !(waiting && now.Before(due.Add(24*time.Hour))):
		add(levelError, "backup.stale", "backups", "Backup überfällig", "Letztes erfolgreiches Backup: "+when(lastOK, now))
	}
	if h := s.collector.Snapshot().Host; hasBackup && s.nasConfigured && !h.Time.IsZero() && !h.NASOnline {
		add(levelError, "nas", "", "NAS ist nicht erreichbar", "Solange kann kein Backup laufen.")
	}
}

func (s *Server) attentionUpdates(ctx context.Context, now time.Time, add addFunc) {
	if s.settings != nil && !s.settings.AdminChannel() {
		for _, g := range s.settings.View().DiscordRoutes {
			if g.Route == notify.RouteAdmin {
				add(levelWarn, "discord.admin", "settings", "Discord-Meldungen gehen verloren", "„"+g.Label+"“ soll nur an den Admin gehen, aber es gibt keinen Admin-Webhook mehr.")
				break
			}
		}
	}
	if s.modmgr != nil {
		pending := map[string]int{}
		updates := 0
		for _, p := range s.modmgr.Profiles() {
			for _, e := range s.modmgr.Entries(p.Name) {
				switch {
				case e.Pending != "":
					pending[p.Name]++
				case e.UpdateVersion != "":
					updates++
				}
			}
		}
		if n := pending[mods.ProfileServer]; n > 0 {
			detail := "Es ist kein Neustart geplant, der sie einspielt. „Anwenden + Neustart“ findest du im Mods-Tab."
			if s.sched != nil {
				if name, at, ok, err := s.sched.NextApply(ctx, now); err == nil && ok {
					detail = "Werden mit „" + name + "“ eingespielt: " + when(at, now)
				}
			}
			add(levelInfo, "mods.pending", "mods", plural(n, "Änderung an den Server-Mods wartet", "Änderungen an den Server-Mods warten"), detail)
		}
		if updates > 0 {
			add(levelInfo, "mods.updates", "mods", plural(updates, "Mod-Update verfügbar", "Mod-Updates verfügbar"), "")
		}
		if s.packs != nil && !s.packs.Busy() && s.packs.Ready("") && pending[mods.ProfileClient] == 0 && !s.packs.Current() {
			detail := "Verschickst du im Mods-Tab mit „Veröffentlichen“."
			if s.settings != nil && s.settings.AutoPublish() {
				detail = "MSM verschickt es nach dem nächsten Neustart, oder du sofort im Mods-Tab."
			}
			add(levelInfo, "clientpack", "mods", "Client-Paket hat sich geändert und ist noch nicht verschickt", detail)
		}
	}
	if s.watcher != nil && (s.upgrader == nil || !s.upgrader.Active()) {
		if w := s.watcher.Last(); w != nil && w.NewerAvailable && w.LoaderReady {
			for _, p := range w.Profiles {
				if p.Profile == mods.ProfileServer && p.Total > 0 && p.Ready == p.Total {
					add(levelInfo, "mc.update", "", "Minecraft "+w.Target()+" ist bereit", "Alle Server-Mods sind freigegeben. Starten kannst du es in der Kachel „MC-Update“.")
				}
			}
		}
	}
	if s.selfupdate != nil {
		st := s.selfupdate.Status()
		switch r := st.Result; {
		case r.Running(now):
			add(levelBusy, "msm.updating", "settings", "MSM-Update auf "+r.To+" läuft", r.Message)
		case r.Bad() && st.Newer && r.To == st.Latest:
			add(levelWarn, "msm.update.failed", "settings", "MSM-Update auf "+r.To+" hat nicht geklappt", r.Message)
		case st.Newer:
			add(levelInfo, "msm.update", "settings", "MSM "+st.Latest+" ist verfügbar", "")
		}
		if !st.Rollback {
			add(levelInfo, "msm.helper", "settings", "MSM-Updates haben noch keinen Rückweg", "Dafür muss auf dem Server einmal ein Befehl laufen. Du findest ihn in den Einstellungen.")
		}
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// when formatiert einen Zeitpunkt so, wie man ihn sagen würde.
func when(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	day := func(x time.Time) time.Time { return time.Date(x.Year(), x.Month(), x.Day(), 12, 0, 0, 0, time.UTC) }
	switch int(day(t).Sub(day(now)).Hours() / 24) {
	case 0:
		return t.Format("heute, 15:04 Uhr")
	case 1:
		return t.Format("morgen, 15:04 Uhr")
	case -1:
		return t.Format("gestern, 15:04 Uhr")
	}
	return t.Format("02.01.2006, 15:04 Uhr")
}
