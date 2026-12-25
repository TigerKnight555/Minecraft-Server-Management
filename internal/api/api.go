// Package api exposes the HTTP surface: REST snapshots, SSE live streams,
// the RCON console endpoint and the embedded frontend.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/auth"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/basepack"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/dropbox"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mcsettings"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/modpack"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mods"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/packpub"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/players"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/scheduler"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/selfupdate"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/settings"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/upgrade"
)

type Server struct {
	collector         *collector.Collector
	docker            collector.DockerClient
	controller        collector.ContainerController
	rcon              collector.RCONClient
	store             collector.Store
	admin             AdminStore
	sched             *scheduler.Scheduler
	authmgr           *auth.Manager
	modmgr            *mods.Manager
	basepack          *basepack.Service // nil = Basis-Modpack-Feature aus
	watcher           *mods.Watcher
	restore           *backup.Restore
	restoreTest       *backup.Tester
	selfBackup        *backup.Self
	world             *backup.World
	serverSettings    *mcsettings.Service
	players           *players.Service
	second            *backup.Second
	mcDataDir         string      // read-only mount of the MC data dir ("" = feature off)
	maintActive       func() bool // Wartungsfenster gerade aktiv?
	packs             *packpub.Publisher
	modpack           *modpack.Channel
	dropboxCheck      func(ctx context.Context) (string, error) // nil = kein Dropbox-Test
	dropboxExchange   func(ctx context.Context, key, verifier, code string) (dropbox.Linked, error)
	upgrader          *upgrade.Orchestrator
	upgradeActive     func() bool                                                    // Ein-Klick-MC-Update läuft? (nil = nie)
	publishPack       func(ctx context.Context, channels []string, force bool) error // Client-Paket-Versand inkl. Zustands-Pflege
	applyBusy         atomic.Bool                                                    // „Anwenden + Neustart" läuft
	settings          *settings.Store
	discordTest       func(ctx context.Context, ev events.Event) error
	selfupdate        *selfupdate.Checker
	mcContainer       string
	fallbackMCVersion string
	managed           map[string]bool // allowlist for container actions
	bus               *events.Bus     // optional; nil bus is a safe no-op
	log               *slog.Logger
	frontend          fs.FS       // embedded web/dist, may be nil in tests
	perf              PerfSource  // nil = Leistung-Tab aus
	perfHistory       PerfHistory // nil = keine Auswertung
	secrets           func() []string
	netDegraded       func() bool
	nasConfigured     bool
}

// Deps bundles the wiring — Phase 2 grew too many constructor params.
type Deps struct {
	Collector         *collector.Collector
	Docker            collector.DockerClient
	Controller        collector.ContainerController
	RCON              collector.RCONClient
	Store             collector.Store
	Admin             AdminStore
	Scheduler         *scheduler.Scheduler
	Auth              *auth.Manager
	ModManager        *mods.Manager
	Basepack          *basepack.Service
	Watcher           *mods.Watcher
	Restore           *backup.Restore
	RestoreTest       *backup.Tester      // monatlicher Restore-Test (nil = aus)
	Second            *backup.Second      // zweites Backup-Ziel (nil = aus)
	World             *backup.World       // ganze Welt zurücksetzen (nil = aus)
	ServerSettings    *mcsettings.Service // Schwierigkeit, Spielregeln, server.properties (nil = aus)
	Players           *players.Service    // Whitelist, Operatoren, Sperren (nil = aus)
	SelfBackup        *backup.Self        // Sicherung der MSM-Daten (nil = aus)
	MCDataDir         string              // read-only MC data dir for the player list
	MaintActive       func() bool         // maintenance.Manager.Active
	Packs             *packpub.Publisher
	Modpack           *modpack.Channel
	DropboxCheck      func(ctx context.Context) (string, error)                                     // dropbox.Client.Check
	DropboxExchange   func(ctx context.Context, key, verifier, code string) (dropbox.Linked, error) // dropbox.Client.Exchange
	Upgrader          *upgrade.Orchestrator
	PublishPack       func(ctx context.Context, channels []string, force bool) error // Paket-Versand inkl. Zustands-Pflege
	Settings          *settings.Store
	DiscordTest       func(ctx context.Context, ev events.Event) error // Testnachricht synchron zustellen
	SelfUpdate        *selfupdate.Checker
	MCContainer       string   // name of the minecraft container (mod apply restart)
	FallbackMCVersion string   // used when query has no version yet
	Managed           []string // container names allowed for start/stop/restart
	Bus               *events.Bus
	Frontend          fs.FS
	Perf              PerfSource      // jvmstats.Monitor; nil = Leistung-Routen aus
	PerfHistory       PerfHistory     // Minuten mit Spielern und Änderungen; nil = keine Auswertung
	Secrets           func() []string // Zugangsdaten, die im Diagnose-Bericht verdeckt werden
	NetDegraded       func() bool     // Internet gilt als instabil (watchers.Net)
	NASConfigured     bool            // MSM_NAS_PATH gesetzt, NASOnline also aussagekräftig
	Log               *slog.Logger
}

func New(d Deps) *Server {
	managed := make(map[string]bool, len(d.Managed))
	for _, name := range d.Managed {
		if name = strings.TrimSpace(name); name != "" {
			managed[name] = true
		}
	}
	var upgradeActive func() bool
	if d.Upgrader != nil {
		upgradeActive = d.Upgrader.Active
	}
	return &Server{
		upgradeActive:     upgradeActive,
		collector:         d.Collector,
		docker:            d.Docker,
		controller:        d.Controller,
		rcon:              d.RCON,
		store:             d.Store,
		admin:             d.Admin,
		sched:             d.Scheduler,
		authmgr:           d.Auth,
		modmgr:            d.ModManager,
		basepack:          d.Basepack,
		watcher:           d.Watcher,
		restore:           d.Restore,
		restoreTest:       d.RestoreTest,
		selfBackup:        d.SelfBackup,
		world:             d.World,
		serverSettings:    d.ServerSettings,
		players:           d.Players,
		second:            d.Second,
		mcDataDir:         d.MCDataDir,
		maintActive:       d.MaintActive,
		packs:             d.Packs,
		modpack:           d.Modpack,
		dropboxCheck:      d.DropboxCheck,
		dropboxExchange:   d.DropboxExchange,
		upgrader:          d.Upgrader,
		publishPack:       d.PublishPack,
		settings:          d.Settings,
		discordTest:       d.DiscordTest,
		selfupdate:        d.SelfUpdate,
		mcContainer:       d.MCContainer,
		fallbackMCVersion: d.FallbackMCVersion,
		managed:           managed,
		bus:               d.Bus,
		log:               d.Log,
		frontend:          d.Frontend,
		perf:              d.Perf,
		secrets:           d.Secrets,
		perfHistory:       d.PerfHistory,
		netDegraded:       d.NetDegraded,
		nasConfigured:     d.NASConfigured,
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /api/snapshot", s.handleSnapshot)
	mux.HandleFunc("GET /api/containers", s.handleContainers)
	mux.HandleFunc("GET /api/attention", s.handleAttention)
	mux.HandleFunc("GET /api/diagnostics", s.handleDiagnostics)
	mux.HandleFunc("GET /api/history", s.handleHistory)
	mux.HandleFunc("GET /api/stream/stats", s.handleStatsStream)
	mux.HandleFunc("GET /api/stream/logs", s.handleLogsStream)
	mux.HandleFunc("POST /api/rcon", s.handleRCON)

	// Phase 2
	mux.HandleFunc("POST /api/containers/{name}/{action}", s.handleContainerAction)
	if s.admin != nil {
		mux.HandleFunc("GET /api/routines", s.handleListRoutines)
		mux.HandleFunc("POST /api/routines", s.handleCreateRoutine)
		mux.HandleFunc("PUT /api/routines/{id}", s.handleUpdateRoutine)
		mux.HandleFunc("DELETE /api/routines/{id}", s.handleDeleteRoutine)
		mux.HandleFunc("POST /api/routines/{id}/run", s.handleRunRoutine)
		mux.HandleFunc("GET /api/routine-runs", s.handleRecentRuns)
		mux.HandleFunc("GET /api/audit", s.handleAudit)
	}
	// Phase 3
	if s.modmgr != nil {
		mux.HandleFunc("GET /api/mods", s.handleModsList)
		mux.HandleFunc("POST /api/mods/check", s.handleModsCheck)
		mux.HandleFunc("POST /api/mods/stage", s.handleModsStage)
		mux.HandleFunc("POST /api/mods/apply", s.handleModsApply)
		mux.HandleFunc("POST /api/mods/rollback", s.handleModsRollback)
		mux.HandleFunc("GET /api/mods/search", s.handleModsSearch)
		mux.HandleFunc("GET /api/mods/plan", s.handleModsPlan)
		mux.HandleFunc("POST /api/mods/add", s.handleModsAdd)
		mux.HandleFunc("POST /api/mods/upload", s.handleModsUpload)
		mux.HandleFunc("GET /api/mods/remove-info", s.handleModsRemoveInfo)
		mux.HandleFunc("POST /api/mods/remove", s.handleModsRemove)
		mux.HandleFunc("POST /api/mods/discard", s.handleModsDiscard)
		mux.HandleFunc("GET /api/mods/apply-info", s.handleModsApplyInfo)
		if s.basepack != nil {
			mux.HandleFunc("GET /api/basepack", s.handleBasepackStatus)
			mux.HandleFunc("GET /api/basepack/search", s.handleBasepackSearch)
			mux.HandleFunc("GET /api/basepack/preview", s.handleBasepackPreview)
			mux.HandleFunc("POST /api/basepack/apply", s.handleBasepackApply)
			mux.HandleFunc("POST /api/basepack/toggle", s.handleBasepackToggle)
			mux.HandleFunc("POST /api/basepack/configs", s.handleBasepackConfigs)
			mux.HandleFunc("DELETE /api/basepack", s.handleBasepackRemove)
		}
		if s.packs != nil && s.publishPack != nil {
			mux.HandleFunc("POST /api/mods/publish", s.handlePublishClientPack)
		}
	}
	if s.watcher != nil {
		mux.HandleFunc("GET /api/version-watch", s.handleVersionWatch)
		mux.HandleFunc("POST /api/version-watch/check", s.handleVersionWatchCheck)
	}
	// MC-Versions-Upgrade per Klick
	if s.upgrader != nil {
		mux.HandleFunc("POST /api/version-upgrade", s.handleVersionUpgrade)
		mux.HandleFunc("GET /api/version-upgrade/status", s.handleVersionUpgradeStatus)
	}
	// Phase 4.4
	if s.restore != nil {
		mux.HandleFunc("GET /api/backup/snapshots", s.handleListSnapshots)
		mux.HandleFunc("GET /api/backup/versions", s.handlePlayerVersions)
		mux.HandleFunc("POST /api/backup/restore-player", s.handleRestorePlayer)
	}
	if s.second != nil {
		mux.HandleFunc("GET /api/backup/second", s.handleSecondStatus)
		mux.HandleFunc("POST /api/backup/second", s.handleSecondStart)
	}
	if s.players != nil {
		mux.HandleFunc("GET /api/players", s.handlePlayers)
		mux.HandleFunc("POST /api/players", s.handlePlayerChange)
	}
	if s.serverSettings != nil {
		mux.HandleFunc("GET /api/server-settings", s.handleServerSettings)
		mux.HandleFunc("PUT /api/server-settings/live", s.handleServerLive)
		mux.HandleFunc("POST /api/server-settings/props", s.handleServerProps)
		mux.HandleFunc("GET /api/server-settings/icon", s.handleServerIcon)
		mux.HandleFunc("PUT /api/server-settings/icon", s.handleServerIconSet)
		mux.HandleFunc("DELETE /api/server-settings/icon", s.handleServerIconSet)
	}
	if s.world != nil {
		mux.HandleFunc("GET /api/backup/world", s.handleWorldStatus)
		mux.HandleFunc("POST /api/backup/world", s.handleWorldReset)
		mux.HandleFunc("POST /api/backup/world/undo", s.handleWorldUndo)
		mux.HandleFunc("POST /api/backup/world/discard", s.handleWorldDiscard)
	}
	if s.selfBackup != nil {
		mux.HandleFunc("GET /api/backup/self", s.handleSelfBackupStatus)
	}
	if s.restoreTest != nil {
		mux.HandleFunc("GET /api/backup/test", s.handleRestoreTestStatus)
		mux.HandleFunc("POST /api/backup/test", s.handleRestoreTestStart)
	}
	if s.mcDataDir != "" {
		mux.HandleFunc("GET /api/backup/players", s.handleListPlayers)
	}
	// Einstellungen (Integrationen über das Dashboard konfigurieren)
	if s.settings != nil {
		mux.HandleFunc("GET /api/settings", s.handleGetSettings)
		mux.HandleFunc("PUT /api/settings", s.handleSaveSettings)
		mux.HandleFunc("POST /api/settings/discord/test", s.handleTestDiscord)
		if s.dropboxCheck != nil {
			mux.HandleFunc("POST /api/settings/dropbox/test", s.handleDropboxTest)
		}
		if s.dropboxExchange != nil {
			mux.HandleFunc("POST /api/settings/dropbox/start", s.handleDropboxStart)
			mux.HandleFunc("POST /api/settings/dropbox/connect", s.handleDropboxConnect)
		}
	}
	if s.modpack != nil {
		mux.HandleFunc("GET /api/modpack", s.handleModpackStatus)
		if s.settings != nil {
			mux.HandleFunc("POST /api/settings/modrinth/test", s.handleModrinthTest)
		}
	}
	// MSM-Selbst-Update
	if s.selfupdate != nil {
		mux.HandleFunc("GET /api/system/update", s.handleSelfUpdateStatus)
		mux.HandleFunc("POST /api/system/update", s.handleSelfUpdateApply)
	}
	// Phase 4.6
	if s.admin != nil {
		mux.HandleFunc("GET /api/maintenance", s.handleListWindows)
		mux.HandleFunc("POST /api/maintenance", s.handleCreateWindow)
		mux.HandleFunc("POST /api/maintenance/{id}/end", s.handleEndWindow)
		mux.HandleFunc("DELETE /api/maintenance/{id}", s.handleDeleteWindow)
	}
	// Leistung-Tab (Threads, Heap/GC, Lag-Protokoll)
	if s.perf != nil {
		mux.HandleFunc("GET /api/perf", s.handlePerf)
		mux.HandleFunc("GET /api/perf/lags", s.handlePerfLags)
		if s.perfHistory != nil {
			mux.HandleFunc("GET /api/perf/report", s.handlePerfReport)
		}
	}
	if s.authmgr != nil {
		mux.HandleFunc("POST /api/login", s.authmgr.HandleLogin)
		mux.HandleFunc("POST /api/logout", s.authmgr.HandleLogout)
		mux.HandleFunc("GET /api/auth", s.authmgr.HandleStatus)
	}
	if s.frontend != nil {
		mux.Handle("GET /", http.FileServerFS(s.frontend))
	}
	if s.authmgr != nil {
		return s.authmgr.Middleware(mux)
	}
	return mux
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.collector.Snapshot())
}

func (s *Server) handleContainers(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.collector.Containers())
}

// maxHistoryPoints begrenzt eine Verlaufs-Antwort (24 h im 5-s-Takt wären
// 17 280 Punkte je Serie). Die Dashboard-Stunde (≤ 720) bleibt unverändert.
const maxHistoryPoints = 1500

// handleHistory serves chart data: /api/history?series=host.cpu&hours=24
// oder mit festem Zeitraum &from=<unix>&to=<unix> (Lag-Ansicht im
// Leistung-Tab, höchstens 30 Tage).
func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	series := q.Get("series")
	if series == "" {
		httpError(w, http.StatusBadRequest, "missing series parameter")
		return
	}
	hours := 24
	if h := q.Get("hours"); h != "" {
		if _, err := fmt.Sscanf(h, "%d", &hours); err != nil || hours < 1 || hours > 24*30 {
			httpError(w, http.StatusBadRequest, "invalid hours parameter")
			return
		}
	}
	to := time.Now()
	from := to.Add(-time.Duration(hours) * time.Hour)
	if q.Has("from") || q.Has("to") {
		fv, err1 := strconv.ParseInt(q.Get("from"), 10, 64)
		tv, err2 := strconv.ParseInt(q.Get("to"), 10, 64)
		if err1 != nil || err2 != nil || fv < 0 || tv <= fv || tv > time.Now().Unix()+24*3600 || tv > fv+30*24*3600 {
			httpError(w, http.StatusBadRequest, "invalid from/to parameter")
			return
		}
		from, to = time.Unix(fv, 0), time.Unix(tv, 0)
	}
	samples, err := s.store.QuerySeries(r.Context(), series, from, to)
	if err != nil {
		s.log.Error("history query failed", "series", series, "err", err)
		httpError(w, http.StatusInternalServerError, "query failed")
		return
	}
	if samples == nil {
		samples = []collector.Sample{}
	}
	writeJSON(w, http.StatusOK, downsample(samples, maxHistoryPoints, strings.HasSuffix(series, ".pause_max")))
}

// downsample fasst lange Reihen auf höchstens limit Punkte zusammen: pro
// Eimer der Mittelwert, bei Spitzen-Serien (GC-Pausen) das Maximum — sonst
// verschwänden genau die Ausreißer. Zeitpunkt = letzter Punkt im Eimer.
func downsample(in []collector.Sample, limit int, peak bool) []collector.Sample {
	if limit <= 0 || len(in) <= limit {
		return in
	}
	size := (len(in) + limit - 1) / limit
	out := make([]collector.Sample, 0, limit)
	for i := 0; i < len(in); i += size {
		b := in[i:min(i+size, len(in))]
		sum, hi := 0.0, b[0].Value
		for _, s := range b {
			sum += s.Value
			hi = max(hi, s.Value)
		}
		v := sum / float64(len(b))
		if peak {
			v = hi
		}
		out = append(out, collector.Sample{Series: b[0].Series, Time: b[len(b)-1].Time, Value: v})
	}
	return out
}

// handleStatsStream is the main SSE endpoint. Event types: container, host,
// mc, wan — plus an initial "snapshot" event so the page paints immediately.
func (s *Server) handleStatsStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		httpError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	events, cancel := s.collector.Subscribe()
	defer cancel()

	writeSSE(w, "snapshot", s.collector.Snapshot())
	flusher.Flush()

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case ev := <-events:
			writeSSE(w, ev.Type, ev.Data)
			flusher.Flush()
		}
	}
}

// handleLogsStream streams docker logs of one container as SSE:
// /api/stream/logs?container=<name-or-id>&tail=200
func (s *Server) handleLogsStream(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("container")
	if name == "" {
		httpError(w, http.StatusBadRequest, "missing container parameter")
		return
	}
	id := ""
	for _, ct := range s.collector.Containers() {
		if ct.Name == name || ct.ID == name || strings.HasPrefix(ct.ID, name) {
			id = ct.ID
			break
		}
	}
	if id == "" {
		httpError(w, http.StatusNotFound, "unknown container")
		return
	}
	tail := 200
	if t := r.URL.Query().Get("tail"); t != "" {
		fmt.Sscanf(t, "%d", &tail)
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		httpError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	logs, err := s.docker.StreamLogs(r.Context(), id, tail)
	if err != nil {
		s.log.Error("log stream failed", "container", name, "err", err)
		httpError(w, http.StatusBadGateway, "log stream failed")
		return
	}
	defer logs.Close()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")

	buf := make([]byte, 4096)
	var partial string
	for {
		n, err := logs.Read(buf)
		if n > 0 {
			partial += string(buf[:n])
			for {
				line, rest, found := strings.Cut(partial, "\n")
				if !found {
					break
				}
				partial = rest
				writeSSE(w, "log", strings.TrimRight(line, "\r"))
			}
			flusher.Flush()
		}
		if err != nil {
			return
		}
	}
}

type rconRequest struct {
	Command string `json:"command"`
}

func (s *Server) handleRCON(w http.ResponseWriter, r *http.Request) {
	if s.rcon == nil {
		httpError(w, http.StatusServiceUnavailable, "rcon not configured")
		return
	}
	var req rconRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	req.Command = strings.TrimSpace(req.Command)
	if req.Command == "" {
		httpError(w, http.StatusBadRequest, "empty command")
		return
	}
	out, err := s.rcon.Exec(r.Context(), req.Command)
	if err != nil {
		s.audit(r.Context(), "rcon.failed", req.Command)
		s.log.Error("rcon exec failed", "err", err)
		httpError(w, http.StatusBadGateway, "rcon failed: "+err.Error())
		return
	}
	s.audit(r.Context(), "rcon", req.Command)
	writeJSON(w, http.StatusOK, map[string]string{"response": out})
}

func writeSSE(w http.ResponseWriter, event string, data any) {
	payload, err := json.Marshal(data)
	if err != nil {
		return
	}
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, payload)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func httpError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
