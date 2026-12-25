package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/dockerclient"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/hostmetrics"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mcquery"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mcrcon"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mcstatus"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mock"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/modrinth"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mods"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/netcheck"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/storage"
)

// mockSources: erfundene Daten, weder Docker noch Minecraft nötig.
func (a *app) mockSources() error {
	a.log.Info("running in MOCK mode — all data is fake")
	md := mock.NewDocker()
	ms := mock.NewStore()
	a.docker, a.controller = md, md
	a.mc, a.rcon, a.host, a.wan = mock.NewMC(), mock.NewRCON(), mock.NewHost(), mock.NewWAN()
	a.store, a.admin, a.perfHistory = ms, ms, ms
	a.modAPI = mock.NewModrinth()
	profiles, err := mock.CreateFakeProfiles(filepath.Join(os.TempDir(), "msm-mock"))
	if err != nil {
		return fmt.Errorf("mock profiles failed: %w", err)
	}
	a.modProfiles = profiles
	return nil
}

// realSources: Docker, Host, Minecraft, Datenbank und Modrinth.
func (a *app) realSources() error {
	ctx := a.ctx
	dc := dockerclient.New(envOr("MSM_DOCKER_HOST", "http://socket-proxy:2375"))
	a.docker, a.controller = dc, dc
	a.host = hostmetrics.New(envOr("MSM_HOST_PROC", "/host/proc"), "/", os.Getenv("MSM_NAS_PATH"))
	a.wan = netcheck.New(strings.Split(envOr("MSM_PING_TARGETS", "1.1.1.1,9.9.9.9"), ","), envOr("MSM_HOST_PROC", "/host/proc"))

	query := mcquery.New(envOr("MSM_QUERY_ADDR", "mc-fabric:25565"))
	if pw := os.Getenv("MSM_RCON_PASSWORD"); pw != "" {
		a.rcon = mcrcon.New(envOr("MSM_RCON_ADDR", "mc-fabric:25575"), pw)
	} else {
		a.log.Warn("MSM_RCON_PASSWORD not set — rcon console and TPS disabled")
	}
	a.mc = mcstatus.New(query, a.rcon)

	dbPath := envOr("MSM_DB_PATH", "/data/msm.db")
	sq, err := storage.Open(dbPath)
	if err != nil {
		return fmt.Errorf("open sqlite failed (%s): %w", dbPath, err)
	}
	a.db = sq
	a.store, a.admin, a.perfHistory = sq, sq, sq
	go pruneLoop(ctx, sq, a.log)

	a.modAPI = modrinth.New()
	serverMods := envOr("MSM_SERVER_MODS_DIR", "/mc/mods")
	a.clientPackRoot = envOr("MSM_CLIENT_PACK_DIR", "/mc/client-pack")
	a.modProfiles = []mods.Profile{
		{Name: "server", Dirs: map[string]string{"mods": serverMods}},
		{Name: "client", Dirs: map[string]string{
			"mods":          filepath.Join(a.clientPackRoot, "mods"),
			"shaderpacks":   filepath.Join(a.clientPackRoot, "shaderpacks"),
			"resourcepacks": filepath.Join(a.clientPackRoot, "resourcepacks"),
		}},
	}
	return nil
}

func pruneLoop(ctx context.Context, s *storage.SQLite, log *slog.Logger) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.Prune(ctx); err != nil {
				log.Error("prune failed", "err", err)
			}
		}
	}
}
