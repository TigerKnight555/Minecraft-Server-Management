package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/api"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/auth"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/players"
	"github.com/TigerKnight555/Minecraft-Server-Management/web"
)

// serve bedient das Dashboard, bis ctx endet.
func (a *app) serve() error {
	ctx := a.ctx
	passwordHash := os.Getenv("MSM_ADMIN_PASSWORD_HASH")
	if passwordHash == "" && !a.mock {
		a.log.Warn("MSM_ADMIN_PASSWORD_HASH not set — dashboard runs WITHOUT login (nur für Entwicklung akzeptabel)")
	}
	authmgr := auth.NewManager(passwordHash, a.log)
	if authmgr.Enabled() {
		authmgr.Persist(func() string { return a.kvGet("auth.sessions") }, func(v string) { a.kvSet("auth.sessions", v) })
	}

	frontend, err := web.Dist()
	if err != nil {
		return fmt.Errorf("embedded frontend unavailable: %w", err)
	}

	managed := strings.Split(envOr("MSM_MANAGED_CONTAINERS", "mc-fabric"), ",")
	srv := &http.Server{
		Addr: a.addr,
		Handler: api.New(api.Deps{
			Collector:         a.coll,
			Docker:            a.docker,
			Controller:        a.controller,
			RCON:              a.rcon,
			Store:             a.store,
			Admin:             a.admin,
			Scheduler:         a.sched,
			Auth:              authmgr,
			ModManager:        a.modmgr,
			Watcher:           a.watcher,
			Restore:           a.restore,
			RestoreTest:       a.restoreTest,
			World:             a.world,
			ServerSettings:    a.serverSettings,
			Players:           &players.Service{DataDir: a.mcDataDir, Exec: a.rconExec},
			Second:            a.second,
			SelfBackup:        a.selfBackup,
			MCDataDir:         a.mcDataDir,
			MaintActive:       a.maintActive,
			Packs:             a.packs,
			Modpack:           a.mpChannel,
			DropboxCheck:      a.dbx.Check,
			DropboxExchange:   a.dbx.Exchange,
			Basepack:          a.bp,
			PublishPack:       a.publishPack,
			Upgrader:          a.upgrader,
			Settings:          a.cfg,
			DiscordTest:       a.notifier.Test,
			SelfUpdate:        a.updater,
			MCContainer:       a.mcName,
			FallbackMCVersion: os.Getenv("MC_VERSION"),
			Managed:           managed,
			Bus:               a.bus,
			Frontend:          frontend,
			Perf:              a.perf,
			PerfHistory:       a.perfHistory,
			Secrets:           func() []string { return append(a.cfg.Secrets(), envSecrets(os.Environ())...) },
			NetDegraded:       a.netWatch.Degraded,
			NASConfigured:     a.mock || os.Getenv("MSM_NAS_PATH") != "",
			Log:               a.log,
		}).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()

	a.log.Info("msm listening", "addr", a.addr, "version", version, "mock", a.mock, "login", authmgr.Enabled())
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("http server failed: %w", err)
	}
	return nil
}

// runHealthcheck probes /healthz of the running instance; used as docker
// HEALTHCHECK since the distroless image has no shell or curl.
func runHealthcheck(addr string) int {
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + addr + "/healthz")
	if err != nil {
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

// envSecrets liefert die Werte aller Umgebungsvariablen, deren Name nach
// Zugangsdaten klingt.
func envSecrets(env []string) (out []string) {
	for _, e := range env {
		name, value, _ := strings.Cut(e, "=")
		for _, word := range []string{"PASSWORD", "TOKEN", "SECRET", "KEY", "WEBHOOK"} {
			if strings.Contains(name, word) {
				out = append(out, value)
				break
			}
		}
	}
	return out
}
