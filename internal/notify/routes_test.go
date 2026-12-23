package notify

import (
	"os"
	"regexp"
	"testing"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
)

// Jede Meldung an Spieler muss sich einstellen lassen, und zwar genau einmal.
func TestEveryEventHasOneGroup(t *testing.T) {
	src, err := os.ReadFile("../events/events.go")
	if err != nil {
		t.Fatal(err)
	}
	all := regexp.MustCompile(`(?m)^\tType\w+\s*= "([^"]+)"`).FindAllSubmatch(src, -1)
	if len(all) < 30 {
		t.Fatalf("nur %d Ereignisse gefunden", len(all))
	}
	for _, m := range all {
		typ, n := string(m[1]), 0
		for _, g := range Groups {
			if events.Matches(g.Events, typ) {
				n++
			}
		}
		want := 1
		if events.AdminOnly(typ) || typ == events.TypeContainerAction { // wird nirgends verschickt
			want = 0
		}
		if n != want {
			t.Errorf("%s in %d Gruppen, want %d", typ, n, want)
		}
	}
}

func TestRoute(t *testing.T) {
	player := Webhook{Name: "p", URL: "https://discord.com/api/webhooks/1/x", Events: []string{"*"}}
	admin := Webhook{Name: "a", URL: "https://discord.com/api/webhooks/2/y", Admin: true}
	envAdmin := Webhook{Name: "admin", URL: "https://discord.com/api/webhooks/3/z", Events: []string{"*"}}
	for _, tc := range []struct {
		hooks      []Webhook
		typ, route string
		want       string
	}{
		{[]Webhook{player, admin}, events.TypeResource, "", "p;"},
		{[]Webhook{player, admin}, events.TypeResource, RoutePlayers, "p;"},
		{[]Webhook{player, admin}, events.TypeResource, RouteAdmin, "a;"},
		{[]Webhook{player, admin}, events.TypeResource, RouteBoth, "p;a;"},
		{[]Webhook{player, admin}, events.TypeResource, RouteOff, ""},
		{[]Webhook{player, envAdmin}, events.TypeResource, RouteBoth, "p;admin;"}, // nicht doppelt
		{[]Webhook{player}, events.TypeResource, RouteAdmin, ""},                  // nie ersatzweise an Spieler
		{[]Webhook{player, admin}, events.TypeRestoreTestFailed, RoutePlayers, "a;"},
		{[]Webhook{player, admin}, events.TypeRestoreTestFailed, RouteOff, "a;"},
	} {
		if got := names(Route(tc.hooks, tc.typ, tc.route)); got != tc.want {
			t.Errorf("%s %q = %q, want %q", tc.typ, tc.route, got, tc.want)
		}
	}
}
