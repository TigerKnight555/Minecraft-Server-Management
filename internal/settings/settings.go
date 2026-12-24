// Package settings makes the integration credentials (Discord-Webhook,
// Dropbox) über das Dashboard konfigurierbar. Werte liegen in SQLite
// (app_state) und gewinnen gegen die .env — die bleibt als Fallback für
// bestehende Setups. Änderungen wirken sofort: Notifier und Dropbox-Client
// lesen über Provider-Funktionen bei jeder Nutzung den aktuellen Stand.
package settings

import (
	"encoding/json"
	"os"
	"strings"
	"sync"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/dropbox"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/modpack"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/notify"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/watchers"
)

// Keys im app_state (Werte sind Geheimnisse — nie im Klartext ausliefern!)
const (
	KeyDiscordWebhook = "settings.discord.webhook"
	KeyDiscordAdmin   = "settings.discord.admin" // nur admin.*-Meldungen
	KeyDropboxKey     = "settings.dropbox.key"
	KeyDropboxSecret  = "settings.dropbox.secret"
	KeyDropboxToken   = "settings.dropbox.token"
	// "1" = Token aus dem Verbindungs-Dialog (PKCE), gilt ohne App-Secret
	KeyDropboxPKCE = "settings.dropbox.pkce"

	KeyModrinthProject = "settings.modrinth.project"
	KeyModrinthToken   = "settings.modrinth.token"
	KeyModrinthStart   = "settings.modrinth.startversion"

	// KeyAutoPublish: "off" = Client-Paket nicht automatisch verschicken
	// (nach Neustart / MC-Update); leer = an (Standard)
	KeyAutoPublish = "settings.clientpack.autopublish"

	// KeyRestoreTest: "off" = kein monatlicher Restore-Test; leer = an
	KeyRestoreTest = "settings.backup.restoretest"

	KeyLimits        = "settings.limits"         // watchers.Limits als JSON; leer = Standard
	KeyDiscordRoutes = "settings.discord.routes" // Gruppe → Zustellung als JSON, nur Abweichungen
)

// Store liest/schreibt Einstellungen. get/set kommen aus SQLite (app_state);
// ohne Persistenz (Tests/Mock) genügt eine Map über die Closures.
type Store struct {
	mu  sync.Mutex
	get func(key string) string
	set func(key, value string)
}

func New(get func(key string) string, set func(key, value string)) *Store {
	return &Store{get: get, set: set}
}

func (s *Store) value(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.TrimSpace(s.get(key))
}

// Set persists one setting ("" löscht den Wert → .env-Fallback greift wieder).
func (s *Store) Set(key, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.set(key, strings.TrimSpace(value))
}

// DiscordHooks returns the effective webhook list: DB-Wert (eine URL, alle
// Events) gewinnt; sonst .env (MSM_DISCORD_WEBHOOKS-JSON vor Einzel-URL).
// Der Admin-Webhook aus dem Dashboard kommt in jedem Fall dazu.
func (s *Store) DiscordHooks() []notify.Webhook {
	hooks := s.playerHooks()
	if url := s.value(KeyDiscordAdmin); url != "" {
		hooks = append(hooks, notify.Webhook{Name: "admin (dashboard)", URL: url, Admin: true})
	}
	return hooks
}

// AdminChannel reports whether admin-only messages have somewhere to go.
func (s *Store) AdminChannel() bool {
	return len(notify.Targets(s.DiscordHooks(), events.TypeAdminTest)) > 0
}

func (s *Store) playerHooks() []notify.Webhook {
	if url := s.value(KeyDiscordWebhook); url != "" {
		return []notify.Webhook{{Name: "dashboard", URL: url, Events: []string{"*"}}}
	}
	hooks, err := notify.ParseWebhooks(os.Getenv("MSM_DISCORD_WEBHOOKS"), os.Getenv("MSM_DISCORD_WEBHOOK_URL"))
	if err != nil {
		return nil // kaputte .env-Konfiguration wurde beim Start schon gemeldet
	}
	return hooks
}

// DropboxConfig returns the effective credentials (je Feld: DB vor .env).
func (s *Store) DropboxConfig() dropbox.Config {
	pick := func(key, env string) string {
		if v := s.value(key); v != "" {
			return v
		}
		return os.Getenv(env)
	}
	cfg := dropbox.Config{
		AppKey:       pick(KeyDropboxKey, "MSM_DROPBOX_APP_KEY"),
		AppSecret:    pick(KeyDropboxSecret, "MSM_DROPBOX_APP_SECRET"),
		RefreshToken: pick(KeyDropboxToken, "MSM_DROPBOX_REFRESH_TOKEN"),
	}
	if s.value(KeyDropboxPKCE) == "1" {
		// ein Secret aus der .env kann zu einer anderen App gehören
		cfg.AppSecret, cfg.PKCE = "", true
	}
	return cfg
}

// SetDropboxLink speichert das Ergebnis des Verbindungs-Dialogs.
func (s *Store) SetDropboxLink(appKey, refreshToken string) {
	s.Set(KeyDropboxKey, appKey)
	s.Set(KeyDropboxSecret, "")
	s.Set(KeyDropboxToken, refreshToken)
	s.Set(KeyDropboxPKCE, "1")
}

// ModrinthConfig returns the effective Modrinth-Modpack settings (DB vor
// .env; der Startwert existiert nur im Dashboard).
func (s *Store) ModrinthConfig() modpack.Config {
	pick := func(key, env string) string {
		if v := s.value(key); v != "" {
			return v
		}
		return strings.TrimSpace(os.Getenv(env))
	}
	return modpack.Config{
		Project:      pick(KeyModrinthProject, "MSM_MODRINTH_PROJECT"),
		Token:        pick(KeyModrinthToken, "MSM_MODRINTH_TOKEN"),
		StartVersion: s.value(KeyModrinthStart),
	}
}

// Secrets liefert alle eingerichteten Zugangsdaten, um sie in Texten zu verdecken.
func (s *Store) Secrets() []string {
	d, m := s.DropboxConfig(), s.ModrinthConfig()
	out := []string{d.AppKey, d.AppSecret, d.RefreshToken, m.Token,
		s.value(KeyDropboxSecret), os.Getenv("MSM_DROPBOX_APP_SECRET")}
	for _, h := range s.DiscordHooks() {
		out = append(out, h.URL)
	}
	return out
}

// AutoPublish reports whether the client pack is sent automatically after a
// restart or MC update. Standard an; der Knopf „Veröffentlichen" wirkt immer.
func (s *Store) AutoPublish() bool { return s.value(KeyAutoPublish) != "off" }

// SetAutoPublish stores the switch (an = Eintrag löschen → Standard).
func (s *Store) SetAutoPublish(on bool) { s.setSwitch(KeyAutoPublish, on) }

// RestoreTest reports whether the monthly restore test is on (Standard an).
func (s *Store) RestoreTest() bool { return s.value(KeyRestoreTest) != "off" }

func (s *Store) SetRestoreTest(on bool) { s.setSwitch(KeyRestoreTest, on) }

// Limits returns the warning thresholds (Standard, wo nichts gesetzt ist).
func (s *Store) Limits() watchers.Limits {
	l := watchers.DefaultLimits()
	if json.Unmarshal([]byte(s.value(KeyLimits)), &l) != nil || l.Check() != nil {
		return watchers.DefaultLimits()
	}
	return l
}

func (s *Store) SetLimits(l watchers.Limits) {
	if l == watchers.DefaultLimits() {
		s.Set(KeyLimits, "")
		return
	}
	b, _ := json.Marshal(l)
	s.Set(KeyLimits, string(b))
}

// DiscordRoutes returns the chosen route for every message group.
func (s *Store) DiscordRoutes() map[string]string {
	saved := map[string]string{}
	json.Unmarshal([]byte(s.value(KeyDiscordRoutes)), &saved)
	out := map[string]string{}
	for _, g := range notify.Groups {
		out[g.ID] = notify.RoutePlayers
		if notify.ValidRoute(saved[g.ID]) {
			out[g.ID] = saved[g.ID]
		}
	}
	return out
}

func (s *Store) SetDiscordRoutes(routes map[string]string) {
	keep := map[string]string{}
	for id, r := range routes {
		if r != notify.RoutePlayers {
			keep[id] = r
		}
	}
	if len(keep) == 0 {
		s.Set(KeyDiscordRoutes, "")
		return
	}
	b, _ := json.Marshal(keep)
	s.Set(KeyDiscordRoutes, string(b))
}

// RouteFor returns the route of one event type.
func (s *Store) RouteFor(eventType string) string {
	return s.DiscordRoutes()[notify.GroupOf(eventType)]
}

// RouteGroup is one row of the routing table in the dashboard.
type RouteGroup struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Route string `json:"route"`
}

func (s *Store) routeGroups() []RouteGroup {
	routes := s.DiscordRoutes()
	var out []RouteGroup
	for _, g := range notify.Groups {
		out = append(out, RouteGroup{g.ID, g.Label, routes[g.ID]})
	}
	return out
}

func (s *Store) setSwitch(key string, on bool) {
	v := "off"
	if on {
		v = ""
	}
	s.Set(key, v)
}

// Masked liefert die UI-Ansicht: nie den Wert, nur gesetzt/Quelle/Endung.
type Masked struct {
	Set    bool   `json:"set"`
	Source string `json:"source,omitempty"` // "dashboard" | "env"
	Hint   string `json:"hint,omitempty"`   // letzte 4 Zeichen
}

func (s *Store) masked(key, env string) Masked {
	if v := s.value(key); v != "" {
		return Masked{Set: true, Source: "dashboard", Hint: tail(v)}
	}
	if v := strings.TrimSpace(os.Getenv(env)); v != "" {
		return Masked{Set: true, Source: "env", Hint: tail(v)}
	}
	return Masked{}
}

// View is the redacted settings overview for the dashboard.
type View struct {
	DiscordWebhook Masked `json:"discordWebhook"`
	DropboxKey     Masked `json:"dropboxKey"`
	DropboxSecret  Masked `json:"dropboxSecret"`
	DropboxToken   Masked `json:"dropboxToken"`
	DropboxReady   bool   `json:"dropboxReady"`

	ModrinthProject Masked `json:"modrinthProject"`
	ModrinthToken   Masked `json:"modrinthToken"`
	ModrinthReady   bool   `json:"modrinthReady"`

	AutoPublish bool `json:"autoPublish"`
	RestoreTest bool `json:"restoreTest"`

	DiscordAdminWebhook Masked `json:"discordAdminWebhook"`
	AdminChannel        bool   `json:"adminChannel"` // auch über die .env-Liste

	DiscordRoutes []RouteGroup    `json:"discordRoutes"`
	Limits        watchers.Limits `json:"limits"`
	LimitDefaults watchers.Limits `json:"limitDefaults"`
}

func (s *Store) View() View {
	return View{
		DiscordWebhook: s.masked(KeyDiscordWebhook, "MSM_DISCORD_WEBHOOK_URL"),
		DropboxKey:     s.masked(KeyDropboxKey, "MSM_DROPBOX_APP_KEY"),
		DropboxSecret:  s.masked(KeyDropboxSecret, "MSM_DROPBOX_APP_SECRET"),
		DropboxToken:   s.masked(KeyDropboxToken, "MSM_DROPBOX_REFRESH_TOKEN"),
		DropboxReady:   s.DropboxConfig().Complete(),

		ModrinthProject: s.masked(KeyModrinthProject, "MSM_MODRINTH_PROJECT"),
		ModrinthToken:   s.masked(KeyModrinthToken, "MSM_MODRINTH_TOKEN"),
		ModrinthReady:   s.ModrinthConfig().Complete(),

		AutoPublish: s.AutoPublish(),
		RestoreTest: s.RestoreTest(),

		DiscordAdminWebhook: s.masked(KeyDiscordAdmin, ""),
		AdminChannel:        s.AdminChannel(),

		DiscordRoutes: s.routeGroups(),
		Limits:        s.Limits(),
		LimitDefaults: watchers.DefaultLimits(),
	}
}

// Values returns the effective plaintext values (DB vor .env) für die
// Anzeige im Einstellungen-Tab. Bewusste Nutzer-Entscheidung: konfigurierte
// Werte sind im Dashboard immer sichtbar (LAN-only + Login).
func (s *Store) Values() map[string]string {
	webhook := s.value(KeyDiscordWebhook)
	if webhook == "" {
		webhook = strings.TrimSpace(os.Getenv("MSM_DISCORD_WEBHOOK_URL"))
	}
	dbx := s.DropboxConfig()
	mr := s.ModrinthConfig()
	return map[string]string{
		"discordWebhook":      webhook,
		"discordAdminWebhook": s.value(KeyDiscordAdmin),
		"dropboxKey":          dbx.AppKey,
		"dropboxSecret":       dbx.AppSecret,
		"dropboxToken":        dbx.RefreshToken,

		"modrinthProject":      mr.Project,
		"modrinthToken":        mr.Token,
		"modrinthStartVersion": mr.StartVersion,
	}
}

func tail(v string) string {
	if len(v) <= 4 {
		return "····"
	}
	return "…" + v[len(v)-4:]
}
