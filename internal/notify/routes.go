package notify

import "github.com/TigerKnight555/Minecraft-Server-Management/internal/events"

// Wohin eine Meldung geht. "" und RoutePlayers = wie bisher (Filter der
// Webhooks); admin.*-Ereignisse sind davon nie betroffen.
const (
	RoutePlayers = "players"
	RouteAdmin   = "admin"
	RouteBoth    = "both"
	RouteOff     = "off"
)

// ValidRoute reports whether r is a selectable route.
func ValidRoute(r string) bool {
	return r == RoutePlayers || r == RouteAdmin || r == RouteBoth || r == RouteOff
}

// Group is a set of messages the user routes together.
type Group struct {
	ID     string
	Label  string
	Events []string // Filter wie bei events.Matches
}

// Groups in der Reihenfolge der Einstellungen. Störung und Entwarnung
// gehören immer zusammen, sonst bliebe ein Channel auf der Störung sitzen.
var Groups = []Group{
	{"restarts", "Neustarts und Routinen", []string{events.TypeRoutineOK, events.TypeRoutineSkipped, events.TypeSystemReboot, events.TypeSystemOnline}},
	{"failures", "Routine oder Neustart fehlgeschlagen", []string{events.TypeRoutineFailed, events.TypeSystemDegraded}},
	{"outages", "Server abgestürzt oder offline", []string{events.TypeCrash, "watch.server."}},
	{"net", "Internet instabil", []string{"watch.net."}},
	{"resources", "Festplatte oder Arbeitsspeicher voll", []string{events.TypeResource}},
	{"backups", "Backup erledigt", []string{events.TypeBackupOK}},
	{"backupfail", "Backup-Probleme", []string{events.TypeBackupFailed, events.TypeBackupStale, events.TypeRestoreFailed}},
	{"restores", "Welt oder Spielerstand zurückgesetzt", []string{events.TypeRestoreOK}},
	{"mods", "Mods und Client-Paket", []string{"mods."}},
	{"minecraft", "Minecraft-Updates", []string{"version.", "system.upgrade."}},
	{"maintenance", "Wartungsfenster", []string{"maintenance."}},
}

// GroupOf returns the group id of an event type ("" = keine).
func GroupOf(eventType string) string {
	for _, g := range Groups {
		if events.Matches(g.Events, eventType) {
			return g.ID
		}
	}
	return ""
}

// Route wendet die gewählte Zustellung an. Fehlt für "admin" ein
// Admin-Webhook, geht nichts raus: lieber keine Meldung als eine, die
// ausdrücklich nicht zu den Spielern sollte.
func Route(hooks []Webhook, eventType, route string) []Webhook {
	if events.AdminOnly(eventType) {
		return Targets(hooks, eventType)
	}
	switch route {
	case RouteOff:
		return nil
	case RouteAdmin:
		return Targets(hooks, events.TypeAdminTest)
	case RouteBoth:
		out := Targets(hooks, eventType)
		for _, a := range Targets(hooks, events.TypeAdminTest) {
			known := false
			for _, h := range out {
				known = known || SameWebhook(h.URL, a.URL)
			}
			if !known {
				out = append(out, a)
			}
		}
		return out
	}
	return Targets(hooks, eventType)
}
