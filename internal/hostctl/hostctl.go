// Package hostctl implements the host-reboot mechanism (Phase 4.5). MSM
// selbst hat KEINE Host-Rechte — es schreibt nur eine Signaldatei auf ein
// gemeinsames Verzeichnis. Ein winziger systemd-Watcher auf dem Host (siehe
// deploy/host-watcher/) reagiert darauf; seine einzige Fähigkeit ist der
// Reboot. Nach dem Boot stellt der Reconciler den persistierten Soll-Zustand
// der Container her und meldet „wieder online" — bleibt die Meldung aus, IST
// das der Alarm (Konzept: Routinen & Wartungsfenster).
package hostctl

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/storage"
)

// Signaler writes request files for the host watcher.
type Signaler struct {
	dir string
}

func NewSignaler(dir string) *Signaler { return &Signaler{dir: dir} }

// RequestReboot signals the host watcher. Der Dateiinhalt ist nur Doku —
// der Watcher reagiert auf die Existenz (und ignoriert veraltete Dateien).
func (s *Signaler) RequestReboot() error {
	if s.dir == "" {
		return fmt.Errorf("kein Signal-Verzeichnis konfiguriert (MSM_HOST_SIGNAL_DIR)")
	}
	path := filepath.Join(s.dir, "reboot.request")
	content := "MSM Reboot-Anforderung " + time.Now().Format(time.RFC3339) + "\n"
	if err := os.WriteFile(path, []byte(content), 0o664); err != nil {
		return fmt.Errorf("signaldatei schreiben (%s): %w — Host-Watcher installiert und Verzeichnis g+w?", path, err)
	}
	return nil
}

// mcVersionRe: exakt das, was der Host-Helfer akzeptiert — der Wert landet
// via sed in der .env, deshalb streng (keine Shell-/sed-Metazeichen).
var mcVersionRe = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]{0,31}$`)

// RequestUpgrade signals the host helper to set MC_VERSION and recreate the
// Minecraft container (docker compose up -d mc-fabric). MSM selbst darf
// keine Container erstellen — gleicher Vertrauensschnitt wie beim Reboot.
func (s *Signaler) RequestUpgrade(version string) error {
	if s.dir == "" {
		return fmt.Errorf("kein Signal-Verzeichnis konfiguriert (MSM_HOST_SIGNAL_DIR)")
	}
	if !mcVersionRe.MatchString(version) {
		return fmt.Errorf("ungültige Versionsangabe %q", version)
	}
	// alte Fehler-Rückmeldung verwerfen — sie gehört zu einem früheren Versuch
	if err := os.Remove(filepath.Join(s.dir, "upgrade.failed")); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("alte Upgrade-Rückmeldung löschen: %w", err)
	}
	path := filepath.Join(s.dir, "upgrade.request")
	if err := os.WriteFile(path, []byte(version+"\n"), 0o664); err != nil {
		return fmt.Errorf("signaldatei schreiben (%s): %w — Host-Watcher installiert?", path, err)
	}
	return nil
}

// UpgradeFailure meldet, ob der Host-Helfer den Container-Neubau als
// gescheitert zurückgemeldet hat (upgrade.failed, geschrieben vom Watcher;
// die .env steht dann schon wieder auf der alten Version).
func (s *Signaler) UpgradeFailure() (string, bool) {
	if s.dir == "" {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(s.dir, "upgrade.failed"))
	if err != nil {
		return "", false
	}
	msg := strings.TrimSpace(string(data))
	if msg == "" {
		msg = "Host-Helfer meldet einen Fehler ohne Details"
	}
	return msg, true
}

// selfUpdateTagRe: derselbe strenge Schnitt wie beim Host-Helfer — der Wert
// landet via Signaldatei in git-Kommandos.
var selfUpdateTagRe = regexp.MustCompile(`^v?[0-9A-Za-z][0-9A-Za-z._-]{0,63}$`)

// RequestSelfUpdate signals the host helper to check out the given release
// tag and rebuild the msm container (git checkout + compose up --build msm).
func (s *Signaler) RequestSelfUpdate(tag string) error {
	if s.dir == "" {
		return fmt.Errorf("kein Signal-Verzeichnis konfiguriert (MSM_HOST_SIGNAL_DIR)")
	}
	if !selfUpdateTagRe.MatchString(tag) {
		return fmt.Errorf("ungültiger Tag %q", tag)
	}
	path := filepath.Join(s.dir, "selfupdate.request")
	if err := os.WriteFile(path, []byte(tag+"\n"), 0o664); err != nil {
		return fmt.Errorf("signaldatei schreiben (%s): %w — Host-Watcher installiert?", path, err)
	}
	return nil
}

// SelfUpdateResult is what the host helper reports about the last update.
type SelfUpdateResult struct {
	State   string    `json:"state"` // running | ok | failed | rolledback | broken
	From    string    `json:"from"`
	To      string    `json:"to"`
	Time    time.Time `json:"time"`
	Message string    `json:"message"`
}

// Bad: das Update hat nicht geklappt.
func (r *SelfUpdateResult) Bad() bool {
	return r != nil && (r.State == "failed" || r.State == "rolledback" || r.State == "broken")
}

// Running: das Update läuft gerade. Nach einer Stunde ohne Rückmeldung gilt
// es als hängengeblieben und sperrt nichts mehr.
func (r *SelfUpdateResult) Running(now time.Time) bool {
	return r != nil && r.State == "running" && now.Sub(r.Time) < time.Hour
}

// SelfUpdateResult reads selfupdate.result (nil = noch kein Update mit
// Rückweg gelaufen).
func (s *Signaler) SelfUpdateResult() *SelfUpdateResult {
	if s.dir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(s.dir, "selfupdate.result"))
	if err != nil {
		return nil
	}
	var r SelfUpdateResult
	for _, line := range strings.Split(string(data), "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch k {
		case "state":
			r.State = v
		case "from":
			r.From = v
		case "to":
			r.To = v
		case "message":
			r.Message = v
		case "time":
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				r.Time = time.Unix(n, 0)
			}
		}
	}
	if r.State == "" {
		return nil
	}
	return &r
}

// CanRollBack reports whether the installed host helper takes back a broken
// update (install.sh hinterlegt seine Version; ältere kennen das nicht).
func (s *Signaler) CanRollBack() bool {
	if s.dir == "" {
		return false
	}
	data, err := os.ReadFile(filepath.Join(s.dir, "watcher.version"))
	if err != nil {
		return false
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	return err == nil && n >= 2
}

// DesiredStore is the persistence subset the reconciler needs
// (storage.SQLite and mock.Store satisfy it).
type DesiredStore interface {
	ListDesiredStates(ctx context.Context) ([]storage.DesiredState, error)
}

type resolver interface {
	Containers() []collector.Container
}

// Reconciler enforces the desired state after MSM starts and, following a
// fresh host boot, reports "wieder online" once the Minecraft server
// answers — oder schlägt hörbar Alarm, wenn nicht.
type Reconciler struct {
	store      DesiredStore
	controller collector.ContainerController
	containers resolver
	mcStatus   func() collector.MCStatus
	host       func() collector.HostSample
	bus        *events.Bus
	mcName     string
	log        *slog.Logger

	// tunables (tests shrink them)
	Warmup         time.Duration // wait for collector/docker after start
	FreshBootMax   time.Duration // uptime below this = "gerade gebootet"
	OnlineTimeout  time.Duration // watchdog for the online message
	OnlinePollStep time.Duration

	// optionaler State-Store: die Reboot-Routine hinterlegt dort, ob beim
	// Stopp Spieler online waren — nur dann gibt es die Erfolgs-Meldung
	// nach dem Boot (leere Nächte bleiben still; Alarme kommen immer)
	kvGet func(key string) string
	kvSet func(key, value string)
}

// SetStateStore wires the persisted reboot.notify flag.
func (r *Reconciler) SetStateStore(get func(key string) string, set func(key, value string)) {
	r.kvGet, r.kvSet = get, set
}

func NewReconciler(store DesiredStore, controller collector.ContainerController, containers resolver,
	mcStatus func() collector.MCStatus, host func() collector.HostSample,
	bus *events.Bus, mcName string, log *slog.Logger) *Reconciler {
	return &Reconciler{
		store: store, controller: controller, containers: containers,
		mcStatus: mcStatus, host: host, bus: bus, mcName: mcName, log: log,
		Warmup:         45 * time.Second,
		FreshBootMax:   15 * time.Minute,
		OnlineTimeout:  10 * time.Minute,
		OnlinePollStep: 10 * time.Second,
	}
}

// Run executes one reconciliation pass (call as goroutine at MSM start).
func (r *Reconciler) Run(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(r.Warmup):
	}
	freshBoot := r.host != nil && r.host().UptimeSec > 0 &&
		time.Duration(r.host().UptimeSec)*time.Second < r.FreshBootMax

	states, err := r.store.ListDesiredStates(ctx)
	if err != nil {
		r.log.Error("soll-zustand laden fehlgeschlagen", "err", err)
		return
	}
	byName := map[string]collector.Container{}
	for _, c := range r.containers.Containers() {
		byName[c.Name] = c
	}

	mcDesiredRunning := true // ohne expliziten Eintrag gilt: soll laufen
	for _, want := range states {
		if want.Container == r.mcName && want.State == "stopped" {
			mcDesiredRunning = false
		}
		actual, known := byName[want.Container]
		if !known {
			continue
		}
		switch {
		case want.State == "running" && actual.State != "running":
			r.log.Info("soll-zustand: starte container", "container", want.Container)
			if err := r.controller.StartContainer(ctx, actual.ID); err != nil {
				r.log.Error("soll-zustand start fehlgeschlagen", "container", want.Container, "err", err)
			}
		case want.State == "stopped" && actual.State == "running":
			// bewusst gestoppt bleibt gestoppt — auch wenn Dockers
			// restart-Policy ihn nach dem Boot hochgezogen hat
			r.log.Info("soll-zustand: stoppe container", "container", want.Container)
			if err := r.controller.StopContainer(ctx, actual.ID); err != nil {
				r.log.Error("soll-zustand stopp fehlgeschlagen", "container", want.Container, "err", err)
			}
		}
	}

	if !freshBoot {
		return // MSM-Redeploy o. Ä. — Abgleich ja, Boot-Meldung nein
	}
	// Erfolgs-Meldung nur, wenn der Reboot Spieler betroffen hat (Flag von
	// der Reboot-Routine). Ohne Store: melden (besser einmal zu viel).
	notify := true
	if r.kvGet != nil {
		notify = r.kvGet("reboot.notify") == "1"
		if r.kvSet != nil {
			r.kvSet("reboot.notify", "") // Flag verbrauchen
		}
	}
	if !mcDesiredRunning {
		if notify {
			r.bus.Publish(events.Event{
				Type: events.TypeSystemOnline, Severity: events.SevInfo,
				Title:   "🔄 System neu gestartet",
				Message: "Der Minecraft-Server bleibt gestoppt (war vorher bewusst ausgeschaltet).",
			})
		}
		return
	}
	// Watchdog: die Online-Meldung kommt erst, wenn Minecraft antwortet
	deadline := time.Now().Add(r.OnlineTimeout)
	for time.Now().Before(deadline) {
		if st := r.mcStatus(); st.Online {
			if notify {
				r.bus.Publish(events.Event{
					Type: events.TypeSystemOnline, Severity: events.SevSuccess,
					Title:   "✅ Server ist wieder online!",
					Message: "Neustart abgeschlossen — es kann weitergehen.",
				})
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(r.OnlinePollStep):
		}
	}
	r.bus.Publish(events.Event{
		Type: events.TypeSystemDegraded, Severity: events.SevError,
		Title:   "❌ Server nach Neustart nicht erreichbar",
		Message: fmt.Sprintf("Der Rechner läuft wieder, aber Minecraft antwortet seit %s nicht. Der Admin kümmert sich — bitte etwas Geduld.", r.OnlineTimeout),
	})
}
