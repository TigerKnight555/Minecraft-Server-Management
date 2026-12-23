package notify

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
)

func names(hooks []Webhook) (out string) {
	for _, h := range hooks {
		out += h.Name + ";"
	}
	return out
}

func TestAdminEventsNeverReachPlayers(t *testing.T) {
	all := []string{"*"}
	player := Webhook{Name: "dashboard", URL: "https://discord.com/api/webhooks/1/x", Events: all}
	admin := Webhook{Name: "a", URL: "https://discord.com/api/webhooks/2/y", Admin: true}
	for name, tc := range map[string]struct {
		hooks       []Webhook
		admin, norm string
	}{
		"nur Spieler":      {[]Webhook{player}, "", "dashboard;"},
		"Filter admin.":    {[]Webhook{{Name: "p", URL: "u", Events: []string{"admin."}}}, "", ""},
		"beide":            {[]Webhook{player, admin}, "a;", "dashboard;"},
		".env-Liste":       {[]Webhook{player, {Name: "Admin", URL: "z", Events: all}}, "Admin;", "dashboard;Admin;"},
		"derselbe Webhook": {[]Webhook{player, {Name: "a", URL: "https://discordapp.com/api/webhooks/1/x/", Admin: true}}, "", "dashboard;"},
	} {
		if got := names(Targets(tc.hooks, events.TypeRestoreTestFailed)); got != tc.admin {
			t.Errorf("%s: admin-Ereignis an %q, want %q", name, got, tc.admin)
		}
		if got := names(Targets(tc.hooks, events.TypeBackupFailed)); got != tc.norm {
			t.Errorf("%s: normales Ereignis an %q, want %q", name, got, tc.norm)
		}
	}
}

// Auch der Umweg über Warteschlange und Testknopf darf nichts verraten;
// in der Wartung kommen Admin-Meldungen trotzdem an.
func TestAdminDeliveryEndToEnd(t *testing.T) {
	pc, ac := &capture{}, &capture{}
	ps, as := httptest.NewServer(pc.handler()), httptest.NewServer(ac.handler())
	defer ps.Close()
	defer as.Close()
	d := NewDiscordStatic([]Webhook{
		{Name: "dashboard", URL: ps.URL + "/api/webhooks/1/x", Events: []string{"*"}},
		{Name: "a", URL: as.URL + "/api/webhooks/2/y", Admin: true},
	}, testLogger())
	d.Mute = func() bool { return true }
	bus := events.New()
	ch, cancel := bus.Subscribe(4)
	defer cancel()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.Run(ctx, ch); close(done) }()
	bus.Publish(events.Event{Type: events.TypeRestoreTestFailed, Title: "geheim"})
	waitFor(t, func() bool { return ac.count() == 1 })
	stop()
	<-done
	d.queue = nil // stop() kann die erste Zustellung vor ihrer Antwort abbrechen
	// nachgeliefert: keine Zusammenfassung an den ersten (Spieler-)Webhook
	d.enqueue(queued{hook: d.hooks()[1], ev: events.Event{Type: events.TypeRestoreTestFailed, Title: "geheim"}})
	d.flushQueue(context.Background())
	if ac.count() != 2 || pc.count() != 0 {
		t.Fatalf("admin %d, spieler %d — want 2, 0", ac.count(), pc.count())
	}
	if err := d.Test(context.Background(), events.Event{Type: events.TypeAdminTest}); err != nil || pc.count() != 0 {
		t.Errorf("Admin-Test: %v, spieler %d", err, pc.count())
	}
	if err := d.Test(context.Background(), events.Event{Type: events.TypeRoutineFailed}); err != nil || pc.count() != 1 || ac.count() != 3 {
		t.Errorf("Spieler-Test: %v, spieler %d, admin %d", err, pc.count(), ac.count())
	}
}
