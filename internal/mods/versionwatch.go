package mods

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
)

// BasepackReady meldet, ob das Basis-Modpack für die neueste MC-Version existiert.
// Error ist gesetzt, wenn Modrinth nicht geprüft werden konnte (dann Ready=false).
type BasepackReady struct {
	Name  string `json:"name"`
	Ready bool   `json:"ready"`
	Error string `json:"error,omitempty"`
}

// WatchStatus answers "lohnt sich der Umstieg schon?" (concept chapter on
// Versions-Watch): newest MC release, Fabric loader support and per-mod
// Modrinth readiness for both profiles.
type WatchStatus struct {
	Checked        time.Time `json:"checked"`
	CurrentVersion string    `json:"currentVersion"`
	LatestVersion  string    `json:"latestVersion"`
	NewerAvailable bool      `json:"newerAvailable"`
	// TargetVersion ist die geprüfte Zielversion (Standard: LatestVersion).
	// Loader, Mods, Nachzügler, Java und Basis-Pack beziehen sich auf sie.
	TargetVersion string `json:"targetVersion,omitempty"`
	// Candidates: Releases neuer als CurrentVersion, neueste zuerst — die
	// wählbaren Zielversionen (keine Snapshots, kein Downgrade).
	Candidates  []string       `json:"candidates,omitempty"`
	LoaderReady bool           `json:"loaderReady"`
	Profiles    []ProfileReady `json:"profiles"`
	// Stragglers: Mod ohne Version für das Ziel -> Profile, in denen er liegt.
	// Derselbe Mod kann auf dem Server und im Client-Paket fehlen.
	Stragglers map[string][]string `json:"stragglers"`
	// Unchecked: Abfrage bei Modrinth fehlgeschlagen, Bereitschaft unbekannt.
	Unchecked map[string][]string `json:"unchecked,omitempty"`
	// RequiredJava ist die Java-Hauptversion, die die Zielversion verlangt
	// (0 = unbekannt). MC 26.2 braucht Java 25 — mit einem Java-21-Image
	// startet der Server gar nicht erst (Learning 15).
	RequiredJava int `json:"requiredJava"`
	// Basepack ist nil, wenn kein Basis-Modpack eingerichtet ist.
	Basepack *BasepackReady `json:"basepack,omitempty"`
}

// Target liefert die geprüfte Zielversion; ältere Stände ohne TargetVersion
// galten immer der neuesten Release.
func (s *WatchStatus) Target() string {
	if s == nil {
		return ""
	}
	if s.TargetVersion != "" {
		return s.TargetVersion
	}
	return s.LatestVersion
}

// ErrUnknownTarget: die gewünschte Zielversion ist keine neuere Release.
var ErrUnknownTarget = errors.New("zielversion ist keine neuere Minecraft-Release")

type ProfileReady struct {
	Profile string `json:"profile"`
	Ready   int    `json:"ready"`
	Total   int    `json:"total"` // managed entries only
}

// Watcher performs the daily readiness check.
type Watcher struct {
	api      ModrinthAPI
	mgr      *Manager
	loader   string
	http     *http.Client
	manifest string // mojang piston-meta URL (overridable in tests)
	fabric   string // fabric meta URL

	mu     sync.Mutex
	last   *WatchStatus
	target string // vom Admin gewählte Zielversion ("" = neueste)
	// checkMu reiht Prüfen + Ziel merken + Speichern: Tageslauf, „Jetzt
	// prüfen" und der Lauf nach einem Update dürfen sich nicht überholen,
	// sonst landet ein Stand mit fremder Zielversion in Last()
	checkMu sync.Mutex
	bus     *events.Bus  // optional; nil bus is a safe no-op
	log     *slog.Logger // optional; nil = still

	// optionaler Ankündigungs-Speicher: ohne ihn vergisst der Watcher bei
	// jedem MSM-Neustart (= jedem Nacht-Reboot), was er schon gemeldet hat,
	// und wiederholt version.new/version.ready täglich (Learning 13)
	annGet func(key string) string
	annSet func(key, value string)

	basepack func(ctx context.Context, mc string) (string, bool, bool, error)
}

func NewWatcher(api ModrinthAPI, mgr *Manager, loader string) *Watcher {
	return &Watcher{
		api: api, mgr: mgr, loader: loader,
		http:     &http.Client{Timeout: 30 * time.Second},
		manifest: "https://piston-meta.mojang.com/mc/game/version_manifest_v2.json",
		fabric:   "https://meta.fabricmc.net/v2/versions/game",
	}
}

// SetEndpoints overrides the upstream URLs (tests).
func (w *Watcher) SetEndpoints(manifest, fabric string) {
	w.manifest, w.fabric = manifest, fabric
}

// WithLogger attaches a logger for best-effort diagnostics.
func (w *Watcher) WithLogger(l *slog.Logger) *Watcher {
	w.log = l
	return w
}

// SetBasepack lets the watch report whether the base modpack exists for the
// newest MC version (Kachel; Client-Paket ohne passendes Pack wäre kaputt).
func (w *Watcher) SetBasepack(f func(ctx context.Context, mc string) (string, bool, bool, error)) {
	w.basepack = f
}

// SetBus wires the event bus; version transitions are published there.
func (w *Watcher) SetBus(b *events.Bus) { w.bus = b }

// SetAnnounceStore wires persistence for "schon angekündigt"-marks.
func (w *Watcher) SetAnnounceStore(get func(key string) string, set func(key, value string)) {
	w.annGet, w.annSet = get, set
}

// SetTarget merkt die gewählte Zielversion für die täglichen Läufe
// ("" = neueste). Nur im Speicher: nach einem MSM-Neustart gilt die neueste.
func (w *Watcher) SetTarget(v string) {
	w.mu.Lock()
	w.target = v
	w.mu.Unlock()
}

// Target liefert die gemerkte Zielversion ("" = neueste).
func (w *Watcher) Target() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.target
}

// CheckTarget prüft die gemerkte Zielversion und speichert das Ergebnis;
// ist sie keine Kandidatin mehr (Update erledigt, Version veraltet), wird
// die Wahl verworfen und die neueste geprüft.
func (w *Watcher) CheckTarget(ctx context.Context, currentVersion string) (*WatchStatus, error) {
	w.checkMu.Lock()
	defer w.checkMu.Unlock()
	t := w.Target()
	status, err := w.Check(ctx, currentVersion, t)
	if t != "" && errors.Is(err, ErrUnknownTarget) {
		w.SetTarget("")
		status, err = w.Check(ctx, currentVersion, "")
	}
	if err != nil {
		return nil, err
	}
	w.SetLast(status)
	return status, nil
}

// Choose prüft die gewählte Zielversion ("" = neueste), merkt sie für die
// täglichen Läufe (die neueste braucht keine Marke) und speichert das
// Ergebnis. Bei einem Fehler bleiben Wahl und letzter Stand unverändert.
func (w *Watcher) Choose(ctx context.Context, currentVersion, target string) (*WatchStatus, error) {
	w.checkMu.Lock()
	defer w.checkMu.Unlock()
	status, err := w.Check(ctx, currentVersion, target)
	if err != nil {
		return nil, err
	}
	if status.Target() == status.LatestVersion || !status.NewerAvailable {
		w.SetTarget("")
	} else {
		w.SetTarget(status.Target())
	}
	w.SetLast(status)
	return status, nil
}

// Last returns the most recent check result (nil before the first run).
func (w *Watcher) Last() *WatchStatus {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.last
}

// logJavaLookupFailed hält den Fehlschlag fest, ohne den Check zu kippen.
func (w *Watcher) logJavaLookupFailed(version string, err error) {
	if w.log != nil {
		w.log.Warn("java-anforderung nicht ermittelbar", "version", version, "err", err)
	}
}

// SetLast stores a manually triggered check result.
func (w *Watcher) SetLast(s *WatchStatus) {
	w.mu.Lock()
	prev := w.last
	w.last = s
	w.mu.Unlock()
	w.notifyTransitions(prev, s)
}

// Run performs checks daily until ctx is done; one check runs at start.
// Vor jedem Check wird das Mod-Inventar beider Profile automatisch
// aktualisiert — sonst zeigt die Bereitschaft "0/0", bis jemand im Mods-Tab
// manuell prüft. Scheitert ein Lauf (z. B. MC-Version direkt nach dem Boot
// noch unbekannt), wird nach 10 Minuten erneut versucht statt erst morgen.
func (w *Watcher) Run(ctx context.Context, currentVersion func() string) {
	daily := time.NewTicker(24 * time.Hour)
	defer daily.Stop()
	for {
		ok := false
		if v := currentVersion(); v != "" {
			for _, p := range w.mgr.Profiles() {
				// Fehler einzelner Profile kippen den Lauf nicht — die
				// Bereitschaftsprüfung arbeitet dann mit dem alten Stand
				w.mgr.CheckUpdates(ctx, p.Name, v)
			}
			if _, err := w.CheckTarget(ctx, v); err == nil {
				ok = true
			}
		}
		retry := time.After(10 * time.Minute)
		if ok {
			retry = nil // nächster Lauf regulär in 24 h
		}
		select {
		case <-ctx.Done():
			return
		case <-daily.C:
		case <-retry:
		}
	}
}

// serverReady means: loader supports the release and every managed SERVER
// mod has a matching Modrinth version — das Update-Kriterium des Nutzers
// (Client-Nachzügler blockieren die Meldung nicht, werden aber erwähnt).
// Zero known mods means the inventory was never scanned (empty cache) —
// that is "unknown", not "ready", so no premature all-clear after startup.
func serverReady(s *WatchStatus) bool {
	if s == nil || !s.NewerAvailable || !s.LoaderReady {
		return false
	}
	for _, p := range s.Profiles {
		if p.Profile == "server" {
			return p.Total > 0 && p.Ready == p.Total
		}
	}
	return false
}

// notifyTransitions publishes at most ONE message per release — und zwar
// erst, wenn alle Server-Mods + der Loader bereit sind (Nutzerwunsch: der
// Discord-Channel ist für die Spieler; „Version existiert, aber noch nicht
// nutzbar" sieht der Admin auf der Dashboard-Kachel). Mit Announce-Store
// überlebt die Marke den MSM-Neustart; ohne (Tests) gilt der
// In-Memory-Vergleich.
func (w *Watcher) notifyTransitions(prev, cur *WatchStatus) {
	if cur == nil || !serverReady(cur) {
		return
	}
	// manuell gewählte ältere Zielversion ist Admin-Sache — die Spieler
	// erfahren nur von der neuesten Release
	if cur.Target() != cur.LatestVersion {
		return
	}
	// ein vorheriger Lauf für eine ältere Zielversion hat nichts angekündigt
	prevAnnounced := serverReady(prev) && prev.Target() == prev.LatestVersion
	announce := !prevAnnounced || prev.LatestVersion != cur.LatestVersion
	if w.annGet != nil {
		announce = w.annGet("version.ready.announced") != cur.LatestVersion
	}
	if !announce {
		return
	}
	if w.annSet != nil {
		w.annSet("version.ready.announced", cur.LatestVersion)
	}
	msg := "Alle Server-Mods unterstützen die neue Version — das Update kann kommen. Genauer Termin wird angekündigt."
	if n := len(cur.Stragglers); n > 0 {
		msg += fmt.Sprintf(" (Hinweis: %d Client-Mod(s) hinken noch hinterher, siehe Mods-Tab.)", n)
	}
	w.bus.Publish(events.Event{
		Type: events.TypeVersionReady, Severity: events.SevSuccess,
		Title:   "🎉 Minecraft " + cur.LatestVersion + " ist bereit!",
		Message: msg,
	})
}

func (w *Watcher) getJSON(ctx context.Context, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := w.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Check runs one readiness evaluation against the given current version.
// target "" prüft die neueste Release; ein target, das keine neuere Release
// ist, ergibt ErrUnknownTarget.
func (w *Watcher) Check(ctx context.Context, currentVersion, target string) (*WatchStatus, error) {
	if currentVersion == "" {
		// ohne bekannte Version wäre jedes Ergebnis irreführend
		return nil, fmt.Errorf("aktuelle Minecraft-Version unbekannt — Check übersprungen")
	}
	status := &WatchStatus{
		Checked:        time.Now(),
		CurrentVersion: currentVersion,
		Stragglers:     map[string][]string{},
		Unchecked:      map[string][]string{},
	}

	// 1. newest Mojang release
	var manifest struct {
		Latest struct {
			Release string `json:"release"`
		} `json:"latest"`
		Versions []struct {
			ID   string `json:"id"`
			Type string `json:"type"`
			URL  string `json:"url"`
		} `json:"versions"`
	}
	if err := w.getJSON(ctx, w.manifest, &manifest); err != nil {
		return nil, fmt.Errorf("mojang manifest: %w", err)
	}
	if manifest.Latest.Release == "" {
		// Upstream-Fehler, nicht die Wahl des Admins
		return nil, fmt.Errorf("mojang manifest ohne neueste Release")
	}
	status.LatestVersion = manifest.Latest.Release
	status.NewerAvailable = manifest.Latest.Release != "" && manifest.Latest.Release != currentVersion
	if !status.NewerAvailable {
		if target != "" {
			return nil, ErrUnknownTarget
		}
		return status, nil
	}

	// 1a. wählbare Zielversionen: Releases vor der laufenden im Manifest
	// (Mojang listet neueste zuerst). Fehlt die laufende Version im
	// Manifest, ist nur die neueste sicher „neuer".
	found := false
	var newer []string
	for _, v := range manifest.Versions {
		if v.ID == currentVersion {
			found = true
			break
		}
		if v.Type == "release" {
			newer = append(newer, v.ID)
		}
	}
	switch {
	case found && len(newer) == 0:
		// laufende Version ist neuer als die neueste Release (z. B. eine
		// Vorabversion) — kein Update, schon gar kein Downgrade
		status.NewerAvailable = false
		if target != "" {
			return nil, ErrUnknownTarget
		}
		return status, nil
	case found:
		status.Candidates = newer
	default:
		status.Candidates = []string{status.LatestVersion}
	}
	status.TargetVersion = status.LatestVersion
	if target != "" {
		ok := false
		for _, c := range status.Candidates {
			if c == target {
				ok = true
				break
			}
		}
		if !ok {
			return nil, ErrUnknownTarget
		}
		status.TargetVersion = target
	}

	// 1b. Java-Anforderung der Zielversion (best effort — ein Fehler hier
	// darf den Check nicht kippen, RequiredJava bleibt dann 0 = unbekannt)
	for _, v := range manifest.Versions {
		if v.ID != status.TargetVersion || v.URL == "" {
			continue
		}
		var meta struct {
			JavaVersion struct {
				MajorVersion int `json:"majorVersion"`
			} `json:"javaVersion"`
		}
		if err := w.getJSON(ctx, v.URL, &meta); err != nil {
			w.logJavaLookupFailed(status.TargetVersion, err)
		} else {
			status.RequiredJava = meta.JavaVersion.MajorVersion
		}
		break
	}

	// 2. fabric loader support
	var games []struct {
		Version string `json:"version"`
		Stable  bool   `json:"stable"`
	}
	if err := w.getJSON(ctx, w.fabric, &games); err != nil {
		return nil, fmt.Errorf("fabric meta: %w", err)
	}
	for _, g := range games {
		if g.Version == status.TargetVersion {
			status.LoaderReady = true
			break
		}
	}

	// 3. per-mod readiness for both profiles (throttled by the API client)
	for _, p := range w.mgr.Profiles() {
		entries := w.mgr.Entries(p.Name)
		pr := ProfileReady{Profile: p.Name}
		for _, e := range entries {
			// nur Mods: Shader und Resourcepacks führt Modrinth unter
			// anderen Loadern (iris/optifine bzw. minecraft) — mit dem
			// Mod-Loader abgefragt wären sie ewige Nachzügler, und die
			// Update-Meldung riete den Spielern, sie zu entfernen
			if !e.Managed || e.Category != "mods" {
				continue
			}
			// Basis-Pack-Dateien wechseln nur mit dem Pack (Bereitschaft in
			// status.Basepack) — kein Zählen, kein Nachzügler-Hinweis
			if w.mgr.pinned(p.Name, e.Filename) {
				continue
			}
			pr.Total++
			ok, err := w.api.ProjectSupports(ctx, e.ProjectID, w.loader, status.TargetVersion)
			if err != nil {
				// einzelner Fehler darf den Check nicht kippen
				if w.log != nil {
					w.log.Warn("mod readiness check failed", "mod", e.Filename, "err", err)
				}
				addMod(status.Unchecked, e, p.Name)
			} else if ok {
				pr.Ready++
			} else {
				addMod(status.Stragglers, e, p.Name)
			}
		}
		status.Profiles = append(status.Profiles, pr)
	}
	if w.basepack != nil && status.TargetVersion != "" {
		if name, ready, set, err := w.basepack(ctx, status.TargetVersion); err != nil {
			status.Basepack = &BasepackReady{Name: name, Error: err.Error()}
		} else if set {
			status.Basepack = &BasepackReady{Name: name, Ready: ready}
		}
	}
	return status, nil
}

// addMod trägt den Mod so ein, dass jede gezählte Datei auch genannt wird.
func addMod(list map[string][]string, e Entry, profile string) {
	name := e.Name
	if name == "" || slices.Contains(list[name], profile) {
		name = e.Filename // zwei Dateien mit gleichem Mod-Namen im selben Profil
	}
	list[name] = append(list[name], profile)
}
