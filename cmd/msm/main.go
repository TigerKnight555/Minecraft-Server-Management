// MSM — Minecraft Server Management dashboard.
//
// Phase 1 (Sichtbarkeit) + Phase 2 (Kontrolle): Dashboard, Log-Streaming,
// RCON-Konsole, Container-Aktionen, Routinen-Scheduler, Login.
// Konfiguration via Flags und Environment:
//
//	MSM_ADDR                listen address              (default :8080)
//	MSM_DOCKER_HOST         socket proxy base URL       (default http://socket-proxy:2375)
//	MSM_DB_PATH             sqlite file                 (default /data/msm.db)
//	MSM_QUERY_ADDR          minecraft query host:port   (default mc-fabric:25565)
//	MSM_RCON_ADDR           minecraft rcon host:port    (default mc-fabric:25575)
//	MSM_RCON_PASSWORD       rcon password               (no default; rcon disabled without it)
//	MSM_HOST_PROC           mounted host /proc          (default /host/proc)
//	MSM_NAS_PATH            NAS mountpoint to check     (empty disables the check)
//	MSM_PING_TARGETS        comma separated             (default 1.1.1.1,9.9.9.9)
//	MSM_ADMIN_PASSWORD_HASH argon2id hash for login     (empty = kein Login! nur dev)
//	MSM_MANAGED_CONTAINERS  comma separated allowlist for start/stop/restart
//	MSM_BACKUP_CONTAINER    pre-created restic compose service  (default mc-backup)
//	MSM_RESTORE_CONTAINER   pre-created restore compose service (default mc-restore)
//	MSM_RESTORE_JOB_DIR     shared job dir for restore scripts  (default /job)
//	MSM_MC_DATA_DIR         read-only MC data mount: player list, GC log logs/gc.log (default /mc/data)
//	MSM_HOST_SIGNAL_DIR     shared dir for host watcher signal files (default /host-signal)
//	MSM_DISCORD_WEBHOOK_URL one Discord webhook, receives every event
//	MSM_DISCORD_WEBHOOKS    JSON list with per-webhook event filters, wins over
//	                        the single URL: [{"name":"admin","url":"https://...",
//	                        "events":["routine.","mods.","version."]}]
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/auth"

	// Zeitzonendaten einbetten: TZ=Europe/Berlin funktioniert damit auch im
	// distroless-Image ohne /usr/share/zoneinfo — Cron-Zeiten, Warte-Fristen
	// und Wartungsfenster rechnen sonst in UTC (Learning 12)
	_ "time/tzdata"
)

// version wird beim Docker-Build via ldflags gesetzt (git describe --tags).
var version = "dev"

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	var (
		addr        = flag.String("addr", envOr("MSM_ADDR", ":8080"), "listen address")
		mockMode    = flag.Bool("mock", false, "run with fake data sources (no docker/minecraft needed)")
		healthcheck = flag.Bool("healthcheck", false, "probe the running instance and exit (for docker HEALTHCHECK)")
		hashPass    = flag.String("hash-password", "", "print the argon2id hash for the given password and exit")
	)
	flag.Parse()

	if *hashPass != "" {
		hash, err := auth.HashPassword(*hashPass)
		if err != nil {
			fmt.Fprintln(os.Stderr, "hash failed:", err)
			os.Exit(1)
		}
		fmt.Println(hash)
		return
	}
	if *healthcheck {
		os.Exit(runHealthcheck(*addr))
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *addr, *mockMode, log); err != nil {
		log.Error("msm beendet", "err", err)
		os.Exit(1)
	}
}
