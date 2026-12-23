// Package notify contains the notifiers that subscribe to the event bus.
// First (and per concept decision the primary) notifier: Discord webhooks —
// no bot, just HTTP POSTs with embeds. Webhook URLs are secrets and only
// ever enter the process via environment, never the repo or the database.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
)

// Webhook is one Discord target with an event-type filter (see events.Matches).
type Webhook struct {
	Name   string   `json:"name"`
	URL    string   `json:"url"`
	Events []string `json:"events"`
	// Admin: bekommt die admin.*-Ereignisse. Ohne Events-Filter bekommt
	// der Webhook NUR diese.
	Admin bool `json:"admin,omitempty"`
}

func (h Webhook) isAdmin() bool { return h.Admin || strings.EqualFold(h.Name, "admin") }

// SameWebhook reports whether two URLs post into the same channel hook
// (discord.com, discordapp.com, ptb… führen zum selben Ziel).
func SameWebhook(a, b string) bool {
	id := func(u string) string {
		if i := strings.Index(u, "/api/"); i >= 0 {
			u = u[i:]
		}
		u, _, _ = strings.Cut(u, "?")
		return strings.TrimRight(u, "/")
	}
	return id(a) == id(b)
}

// Targets returns the webhooks an event goes to. admin.*-Ereignisse gehen
// ausschließlich an Admin-Webhooks; gibt es keinen, geht nichts raus. Ein
// Admin-Webhook, der zugleich als Spieler-Webhook eingetragen ist, zählt nicht.
func Targets(hooks []Webhook, eventType string) []Webhook {
	var out []Webhook
	for _, h := range hooks {
		if !events.AdminOnly(eventType) {
			if events.Matches(h.Events, eventType) {
				out = append(out, h)
			}
			continue
		}
		shared := slices.ContainsFunc(hooks, func(o Webhook) bool { return !o.isAdmin() && SameWebhook(o.URL, h.URL) })
		if h.isAdmin() && !shared {
			out = append(out, h)
		}
	}
	return out
}

// ParseWebhooks builds the webhook list from the two supported env formats:
// jsonList  — MSM_DISCORD_WEBHOOKS: `[{"name":"admin","url":"...","events":["*"]}]`
// singleURL — MSM_DISCORD_WEBHOOK_URL: one URL that receives every event.
// jsonList wins when both are set.
func ParseWebhooks(jsonList, singleURL string) ([]Webhook, error) {
	if strings.TrimSpace(jsonList) != "" {
		var hooks []Webhook
		if err := json.Unmarshal([]byte(jsonList), &hooks); err != nil {
			return nil, fmt.Errorf("MSM_DISCORD_WEBHOOKS: %w", err)
		}
		for i, h := range hooks {
			if h.URL == "" {
				return nil, fmt.Errorf("MSM_DISCORD_WEBHOOKS[%d]: url fehlt", i)
			}
			if len(h.Events) == 0 {
				hooks[i].Events = []string{"*"}
			}
			if h.Name == "" {
				hooks[i].Name = fmt.Sprintf("webhook-%d", i+1)
			}
		}
		return hooks, nil
	}
	if strings.TrimSpace(singleURL) != "" {
		return []Webhook{{Name: "default", URL: strings.TrimSpace(singleURL), Events: []string{"*"}}}, nil
	}
	return nil, nil
}

// queued is one undeliverable notification waiting for the net to return.
type queued struct {
	hook Webhook
	ev   events.Event
}

// Discord posts events as webhook embeds. Ist das Internet weg, landen
// Meldungen in einer begrenzten Offline-Warteschlange und werden nach der
// Rückkehr nachgeliefert (Konzept: Benachrichtigungen & Integrationen).
type Discord struct {
	hooks func() []Webhook // Provider: Einstellungen können sich zur Laufzeit ändern
	http  *http.Client
	log   *slog.Logger

	// Mute unterdrückt Meldungen während Wartungsfenstern; Fenster- und
	// System-Meldungen kommen immer durch. Nil = nie stumm.
	Mute func() bool

	// RouteFor liefert die gewählte Zustellung je Ereignis (nil = Standard).
	RouteFor func(eventType string) string

	queue      []queued
	dropped    int
	RetryEvery time.Duration
	QueueMax   int
}

// NewDiscord takes a webhook provider so runtime changes (Einstellungen-Tab)
// take effect immediately; für statische Listen: NewDiscordStatic.
func NewDiscord(hooks func() []Webhook, log *slog.Logger) *Discord {
	return &Discord{
		hooks:      hooks,
		http:       &http.Client{Timeout: 15 * time.Second},
		log:        log,
		RetryEvery: time.Minute,
		QueueMax:   100,
	}
}

// NewDiscordStatic wraps a fixed webhook list (Tests).
func NewDiscordStatic(hooks []Webhook, log *slog.Logger) *Discord {
	return NewDiscord(func() []Webhook { return hooks }, log)
}

// muted reports whether this event should be swallowed right now.
func (d *Discord) muted(ev events.Event) bool {
	if d.Mute == nil || !d.Mute() || events.AdminOnly(ev.Type) {
		return false
	}
	// Fenster-/System-Meldungen (Ankündigung, Ende, wieder online) immer
	return !strings.HasPrefix(ev.Type, "maintenance.") && !strings.HasPrefix(ev.Type, "system.")
}

// Run consumes the event channel until it closes or ctx is done. Meant to be
// started as a goroutine; delivery failures are queued, never fatal.
func (d *Discord) Run(ctx context.Context, ch <-chan events.Event) {
	retry := time.NewTicker(d.RetryEvery)
	defer retry.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-retry.C:
			d.flushQueue(ctx)
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if d.muted(ev) {
				continue
			}
			route := ""
			if d.RouteFor != nil {
				route = d.RouteFor(ev.Type)
			}
			targets := Route(d.hooks(), ev.Type, route)
			if len(targets) == 0 && (events.AdminOnly(ev.Type) || route == RouteAdmin) {
				d.log.Warn("admin-meldung nicht verschickt: kein Admin-Webhook", "event", ev.Type, "title", ev.Title)
			}
			for _, h := range targets {
				if err := d.send(ctx, h.URL, ev); err != nil {
					d.log.Error("discord delivery failed, queued", "webhook", h.Name, "event", ev.Type, "err", err)
					d.enqueue(queued{hook: h, ev: ev})
				}
			}
		}
	}
}

func (d *Discord) enqueue(q queued) {
	if len(d.queue) >= d.QueueMax {
		if !events.AdminOnly(d.queue[0].ev.Type) && !d.queue[0].hook.isAdmin() {
			d.dropped++
		}
		d.queue = d.queue[1:] // älteste opfern, Zusammenfassung zählt mit
	}
	d.queue = append(d.queue, q)
}

// flushQueue re-delivers queued notifications once the net is back. Bricht
// beim ersten weiterhin scheiternden Versuch ab (Internet wohl noch weg).
func (d *Discord) flushQueue(ctx context.Context) {
	if len(d.queue) == 0 {
		return
	}
	delivered := 0
	for len(d.queue) > 0 {
		q := d.queue[0]
		if err := d.send(ctx, q.hook.URL, q.ev); err != nil {
			break
		}
		d.queue = d.queue[1:]
		if !events.AdminOnly(q.ev.Type) && !q.hook.isAdmin() { // die Zusammenfassung lesen auch Spieler
			delivered++
		}
	}
	if delivered > 0 && len(d.queue) == 0 {
		summary := fmt.Sprintf("%d aufgestaute Meldung(en) nachgeliefert.", delivered)
		if d.dropped > 0 {
			summary += fmt.Sprintf(" %d weitere gingen wegen voller Warteschlange verloren.", d.dropped)
			d.dropped = 0
		}
		for _, h := range d.hooks() {
			d.send(ctx, h.URL, events.Event{
				Type: events.TypeNetOK, Severity: events.SevInfo,
				Title: "Zustellung nachgeholt", Message: summary, Time: time.Now(),
			})
			break // Zusammenfassung nur an den ersten Webhook
		}
	}
}

// Discord embed limits (documented API constraints).
const (
	maxTitle  = 256
	maxDesc   = 4096
	maxField  = 1024
	maxFields = 25
)

var colors = map[events.Severity]int{
	events.SevSuccess: 0x2ECC71, // green
	events.SevInfo:    0x3498DB, // blue
	events.SevWarn:    0xE67E22, // orange
	events.SevError:   0xE74C3C, // red
}

type embedField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline"`
}

type embed struct {
	Title       string       `json:"title"`
	Description string       `json:"description,omitempty"`
	Color       int          `json:"color"`
	Timestamp   string       `json:"timestamp"`
	Fields      []embedField `json:"fields,omitempty"`
}

type webhookPayload struct {
	Username string  `json:"username"`
	Embeds   []embed `json:"embeds"`
}

func buildPayload(ev events.Event) webhookPayload {
	e := embed{
		Title:       clip(ev.Title, maxTitle),
		Description: clip(ev.Message, maxDesc),
		Color:       colors[ev.Severity],
		Timestamp:   ev.Time.UTC().Format(time.RFC3339),
	}
	if e.Color == 0 {
		e.Color = colors[events.SevInfo]
	}
	for i, f := range ev.Fields {
		if i == maxFields {
			break
		}
		v := f.Value
		if v == "" {
			v = "—" // Discord rejects empty field values
		}
		e.Fields = append(e.Fields, embedField{
			Name: clip(f.Name, maxTitle), Value: clip(v, maxField), Inline: true,
		})
	}
	return webhookPayload{Username: "MSM", Embeds: []embed{e}}
}

// send delivers one event with up to 3 attempts; 429 waits for Retry-After.
func (d *Discord) send(ctx context.Context, url string, ev events.Event) error {
	body, err := json.Marshal(buildPayload(ev))
	if err != nil {
		return err
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * 2 * time.Second):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := d.http.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		func() {
			defer resp.Body.Close()
			switch {
			case resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK:
				lastErr = nil
			case resp.StatusCode == http.StatusTooManyRequests:
				if s, err := strconv.ParseFloat(resp.Header.Get("Retry-After"), 64); err == nil && s > 0 && s <= 60 {
					select {
					case <-ctx.Done():
					case <-time.After(time.Duration(s * float64(time.Second))):
					}
				}
				lastErr = fmt.Errorf("rate limited (429)")
			default:
				snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
				lastErr = fmt.Errorf("discord antwortete %s: %s", resp.Status, snippet)
			}
		}()
		if lastErr == nil {
			return nil
		}
	}
	return lastErr
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	// clip on a rune boundary so we never produce invalid UTF-8; the
	// ellipsis itself is 3 bytes and must fit within n
	cut := n - len("…")
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut] + "…"
}

// Test delivers ev synchronously to every configured webhook (ohne Filter
// und ohne Warteschlange) und meldet Fehler je Webhook. Der Test-Knopf
// meldete vorher immer „verschickt" — auch bei falscher URL oder nicht
// erreichbarem Ziel (WSL-Test 2026-11-10).
func (d *Discord) Test(ctx context.Context, ev events.Event) error {
	hooks := d.hooks()
	if events.AdminOnly(ev.Type) {
		hooks = Targets(hooks, ev.Type)
	} else {
		// reine Admin-Webhooks haben ihren eigenen Test
		hooks = slices.DeleteFunc(slices.Clone(hooks), func(h Webhook) bool { return h.Admin && len(h.Events) == 0 })
	}
	if len(hooks) == 0 {
		return fmt.Errorf("kein Webhook konfiguriert")
	}
	var errs []string
	for _, h := range hooks {
		if err := d.send(ctx, h.URL, ev); err != nil {
			name := h.Name
			if name == "" {
				name = "Webhook"
			}
			errs = append(errs, name+": "+err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}
