package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/hostctl"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/jvmstats"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mock"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/scheduler"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/selfupdate"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/storage"
)

type lagPerf struct {
	open *jvmstats.LagEvent
	lags []jvmstats.LagEvent
	err  error
}

func (f lagPerf) Current() jvmstats.Status { return jvmstats.Status{OpenLag: f.open} }
func (f lagPerf) Lags(context.Context, time.Time, int) ([]jvmstats.LagEvent, error) {
	return f.lags, f.err
}

func ids(items []attentionItem) string {
	var out []string
	for _, i := range items {
		out = append(out, i.Level+":"+i.ID)
	}
	return strings.Join(out, " ")
}

func TestAttentionBackups(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.Local)
	ago := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }
	nightly := storage.Routine{ID: 1, Name: "Nacht", Kind: "backup", Cron: "0 4 * * *", Enabled: true}
	weekly := nightly
	weekly.Cron = "0 4 * * 1"
	off := nightly
	off.Enabled = false
	restart := storage.Routine{ID: 2, Name: "Neustart", Kind: "announce-restart", Cron: "0 5 * * *", Enabled: true}
	ok := func(h int) storage.RoutineRun { return storage.RoutineRun{RoutineID: 1, Time: ago(h), OK: true} }
	bad := func(id int64, h int) storage.RoutineRun {
		return storage.RoutineRun{RoutineID: id, Time: ago(h), Message: "kaputt"}
	}
	catch := nightly
	catch.CatchUp, catch.Settled = true, ago(32)
	caught := catch
	caught.Settled = ago(7)
	skipped := storage.RoutineRun{RoutineID: 1, Time: ago(8), OK: true, Message: "übersprungen: Wartungsfenster aktiv"}

	for name, tc := range map[string]struct {
		routines []storage.Routine
		runs     []storage.RoutineRun // älteste zuerst
		want     string
	}{
		"keine Routine":              {nil, nil, "warn:backup.none"},
		"ausgeschaltet":              {[]storage.Routine{off}, []storage.RoutineRun{ok(8)}, "warn:backup.none"},
		"nie gelaufen":               {[]storage.Routine{nightly}, nil, "warn:backup.first"},
		"heute Nacht ok":             {[]storage.Routine{nightly}, []storage.RoutineRun{ok(8)}, ""},
		"letzte Nacht ausgefallen":   {[]storage.Routine{nightly}, []storage.RoutineRun{ok(32)}, "error:backup.stale"},
		"übersprungen zählt nicht":   {[]storage.Routine{nightly}, []storage.RoutineRun{ok(32), skipped}, "error:backup.stale"},
		"wird nachgeholt":            {[]storage.Routine{catch}, []storage.RoutineRun{ok(32)}, "info:backup.waiting.1"},
		"nachgeholt":                 {[]storage.Routine{caught}, []storage.RoutineRun{ok(7)}, ""},
		"wartet schon zu lange":      {[]storage.Routine{catch}, []storage.RoutineRun{ok(60)}, "error:backup.stale info:backup.waiting.1"},
		"wöchentlich, 32 h her":      {[]storage.Routine{weekly}, []storage.RoutineRun{ok(32)}, ""},
		"fehlgeschlagen":             {[]storage.Routine{nightly}, []storage.RoutineRun{ok(32), bad(1, 8)}, "error:backup.failed"},
		"danach wieder ok":           {[]storage.Routine{nightly}, []storage.RoutineRun{bad(1, 8), ok(2)}, ""},
		"andere Routine gescheitert": {[]storage.Routine{nightly, restart}, []storage.RoutineRun{ok(8), bad(2, 7)}, "warn:routine.failed.2"},
	} {
		srv, _, cancel := testServer(t)
		time.Sleep(60 * time.Millisecond)
		st := mock.NewStore()
		st.Routines, st.Runs = tc.routines, tc.runs
		srv.admin = st
		srv.sched = scheduler.New(st, nil, nil, nil, srv.log)
		if got := ids(srv.attention(context.Background(), now)); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
		cancel()
	}
}

type offlineMC struct{}

func (offlineMC) Status(context.Context) (collector.MCStatus, error) {
	return collector.MCStatus{Time: time.Now()}, nil
}

func TestAttentionServerAndOrder(t *testing.T) {
	srv, _, cancel := testServer(t)
	defer cancel()
	now := time.Now()
	st := mock.NewStore()
	st.Routines = []storage.Routine{{ID: 1, Kind: "backup", Cron: "0 4 * * *", Enabled: true}}
	st.Runs = []storage.RoutineRun{{RoutineID: 1, Time: now, OK: true}}
	st.Windows = []storage.MaintenanceWindow{
		{ID: 7, Name: "Strom", Start: now.Add(3 * time.Hour), End: now.Add(4 * time.Hour)},
		{ID: 8, Name: "Umbau", Start: now.Add(5 * time.Hour), End: now.Add(6 * time.Hour)},
		{ID: 9, Name: "Nächste Woche", Start: now.Add(150 * time.Hour), End: now.Add(151 * time.Hour)},
	}
	srv.admin = st

	// Server aus (eigener Collector ohne laufenden MC-Container)
	coll := collector.New(collector.Config{
		ContainerInterval: 10 * time.Millisecond, HostInterval: time.Hour, MCInterval: 10 * time.Millisecond, WANInterval: time.Hour,
	}, mock.NewDocker(), offlineMC{}, mock.NewHost(), mock.NewWAN(), mock.NewStore(), srv.log)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go coll.Run(ctx)
	for i := 0; i < 200 && (coll.Snapshot().MC.Time.IsZero() || len(coll.Containers()) == 0); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	srv.collector = coll
	srv.mcContainer = "gibt-es-nicht"
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "crash-reports"), 0o755)
	os.WriteFile(filepath.Join(dir, "crash-reports", "crash-1.txt"), []byte("x"), 0o644)
	srv.mcDataDir = dir
	srv.netDegraded = func() bool { return true }
	srv.perf = lagPerf{lags: make([]jvmstats.LagEvent, 3)}

	want := "error:server.down warn:internet warn:crash warn:lag info:maintenance.7 info:maintenance.8"
	if got := ids(srv.attention(ctx, now)); got != want {
		t.Errorf("%q, want %q", got, want)
	}

	// geplant aus: kein Alarm; unlesbare Quelle: sichtbar statt „alles gut"
	srv.maintActive = func() bool { return true }
	srv.netDegraded, srv.mcDataDir = nil, ""
	srv.perf = lagPerf{err: errors.New("db zu")}
	if got := ids(srv.attention(ctx, now)); got != "warn:unreadable.Lag-Protokoll info:maintenance.7 info:maintenance.8" {
		t.Errorf("Wartung: %q", got)
	}
	srv.maintActive, srv.perf, st.Windows = nil, nil, nil
	srv.mcContainer = "mc-fabric" // läuft laut Docker, antwortet aber nicht
	if got := ids(srv.attention(ctx, now)); got != "warn:server.starting" {
		t.Errorf("startet: %q", got)
	}
	srv.mcContainer = "aus"
	st.SetDesiredState(ctx, "aus", "stopped")
	if got := ids(srv.attention(ctx, now)); got != "info:server.stopped" {
		t.Errorf("von Hand gestoppt: %q", got)
	}
}

func TestAttentionRestoreTest(t *testing.T) {
	srv, _, cancel := testServer(t)
	defer cancel()
	srv.admin = nil
	time.Sleep(60 * time.Millisecond)
	srv.restoreTest = &backup.Tester{Get: func(string) string { return `{"last":{"state":"failed","message":"defekt"}}` }}
	if got := srv.attention(context.Background(), time.Now()); ids(got) != "error:restoretest.failed" || got[0].Tab != "backups" || got[0].Detail != "defekt" {
		t.Errorf("%+v", got)
	}
}

func TestWhen(t *testing.T) {
	now := time.Date(2026, 12, 22, 0, 30, 0, 0, time.Local)
	for in, want := range map[time.Time]string{
		now.Add(-time.Hour):      "gestern, 23:30 Uhr",
		now.Add(time.Hour):       "heute, 01:30 Uhr",
		now.Add(24 * time.Hour):  "morgen, 00:30 Uhr",
		now.Add(-72 * time.Hour): "19.12.2026, 00:30 Uhr",
	} {
		if got := when(in, now); got != want {
			t.Errorf("when = %q, want %q", got, want)
		}
	}
}

func TestAttentionSelfUpdate(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`[{"name":"v2.0.0"}]`))
	}))
	defer gh.Close()
	srv, _, cancel := testServer(t)
	defer cancel()
	srv.admin = nil
	dir := t.TempDir()
	srv.selfupdate = selfupdate.New("o/r", "", "v1.0.0", hostctl.NewSignaler(dir))
	srv.selfupdate.SetAPIBase(gh.URL)
	srv.selfupdate.Check(context.Background())
	time.Sleep(60 * time.Millisecond)
	now := time.Now()
	check := func(want string) {
		t.Helper()
		if got := ids(srv.attention(context.Background(), now)); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	check("info:msm.update info:msm.helper")
	os.WriteFile(filepath.Join(dir, "watcher.version"), []byte("2"), 0o644)
	result := func(state, to string) {
		os.WriteFile(filepath.Join(dir, "selfupdate.result"), []byte(fmt.Sprintf("state=%s\nto=%s\ntime=%d\n", state, to, now.Unix())), 0o644)
	}
	result("running", "v2.0.0")
	check("busy:msm.updating")
	result("rolledback", "v2.0.0")
	check("warn:msm.update.failed")
	result("rolledback", "v1.9.0") // inzwischen gibt es etwas Neueres
	check("info:msm.update")
}

func TestAttentionSelfBackup(t *testing.T) {
	srv, _, cancel := testServer(t)
	defer cancel()
	srv.admin = nil
	time.Sleep(60 * time.Millisecond)
	for state, want := range map[string]string{
		"": "", `{"state":"ok"}`: "",
		`{"state":"failed"}`:  "warn:selfbackup.failed",
		`{"state":"missing"}`: "warn:selfbackup.missing",
	} {
		srv.selfBackup = &backup.Self{Get: func(string) string { return state }}
		if got := ids(srv.attention(context.Background(), time.Now())); got != want {
			t.Errorf("%s: %q, want %q", state, got, want)
		}
	}
}

const runLog = "[init] Running as uid=1000 gid=1000 with /data as 'drwx'\n"

const missingModLog = runLog + `[21:44:12] [main/ERROR]: Incompatible mods found!
net.fabricmc.loader.impl.FormattedException: Some of your mods are incompatible with the game or each other!
More details:
	 - Mod 'Test missingdep' (missingdep) 1.0.0 requires any version of midnightlib, which is missing!
`

func TestAttentionStartProblem(t *testing.T) {
	srv, _, cancel := testServer(t)
	defer cancel()
	d := mock.NewDocker()
	d.Waiting = true
	coll := collector.New(collector.Config{
		ContainerInterval: 10 * time.Millisecond, HostInterval: time.Hour, MCInterval: 10 * time.Millisecond, WANInterval: time.Hour,
	}, d, offlineMC{}, mock.NewHost(), mock.NewWAN(), mock.NewStore(), srv.log)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go coll.Run(ctx)
	for i := 0; i < 200 && (coll.Snapshot().MC.Time.IsZero() || len(coll.Containers()) == 0); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	st := mock.NewStore()
	st.Routines = []storage.Routine{{ID: 1, Kind: "backup", Cron: "0 4 * * *", Enabled: true}}
	st.Runs = []storage.RoutineRun{{RoutineID: 1, Time: time.Now(), OK: true}}
	srv.collector, srv.docker, srv.admin, srv.mcContainer, srv.perf = coll, d, st, "mc-fabric", nil
	first := func(at time.Time) attentionItem {
		t.Helper()
		items := srv.attention(ctx, at)
		if len(items) == 0 {
			t.Fatal("kein Hinweis")
		}
		return items[0]
	}

	const (
		ready = "[21:45:01] [Server thread/INFO]: Done (1.233s)! For help, type \"help\"\n"
		halt  = "[21:57:57] [Server thread/INFO]: System chat: [Rcon: Stopping the server]\n"
	)
	late := 11 * time.Minute
	for _, c := range []struct {
		name    string
		log     string
		crashes int
		after   time.Duration
		id      string
		detail  string
	}{
		{"Start läuft noch", missingModLog, 0, 0, "server.starting", "Der Container läuft."},
		{"hängt beim Start", missingModLog, 0, late, "server.stuck", "„Test missingdep“ braucht midnightlib"},
		{"war schon online", runLog + ready + "java.lang.OutOfMemoryError\n", 0, late, "server.starting", ""},
		{"Startzeile nicht mehr im Log", "java.lang.OutOfMemoryError\n", 0, late, "server.starting", ""},
		{"Absturzschleife", missingModLog + runLog, 3, 0, "server.crashing", "midnightlib"},
		{"Schleife, Grund unbekannt", runLog + "???\n" + runLog, 2, 0, "server.crashing", "Die Ursache steht im Log unten."},
		{"nach vielen /stop", runLog + ready + halt + runLog, 30, 0, "server.starting", ""},
		{"alter Fehler vor dem /stop", missingModLog + runLog + ready + halt + runLog, 5, 0, "server.starting", ""},
	} {
		d.MCLog, d.Crashes = c.log, c.crashes
		if got := first(time.Now().Add(c.after)); got.ID != c.id || !strings.Contains(got.Detail, c.detail) {
			t.Errorf("%s: %+v", c.name, got)
		}
	}

	st.Audit(ctx, "loader.changed", "von=0.19.4 auf=0.20.1")
	st.Audit(ctx, "server.props", "Sichtweite: 32 → 10")
	st.Audit(ctx, "server.props", "Schwierigkeit: Normal → Schwer")
	d.MCLog, d.Crashes = missingModLog+runLog, 3
	got := first(time.Now()).Detail
	for _, want := range []string{"Zuletzt geändert: ", "Fabric-Loader 0.19.4 → 0.20.1 (heute", "Sichtweite: 32 → 10 (", "Schwierigkeit: Normal → Schwer ("} {
		if !strings.Contains(got, want) {
			t.Errorf("%q fehlt in %q", want, got)
		}
	}
}
