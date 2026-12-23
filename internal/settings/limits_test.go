package settings

import (
	"testing"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/watchers"
)

func TestLimitsStoreAndFallBack(t *testing.T) {
	s, kv := newMem()
	def := watchers.DefaultLimits()
	l := def
	l.DiskPct = 80
	s.SetLimits(l)
	if s.Limits() != l {
		t.Errorf("limits = %+v", s.Limits())
	}
	s.SetLimits(def)
	if kv[KeyLimits] != "" {
		t.Error("Standard muss leer gespeichert sein, sonst wirkt ein neuer Standard nie")
	}
	for _, bad := range []string{"kaputt", `{"disk":0}`} {
		kv[KeyLimits] = bad
		if s.Limits() != def {
			t.Errorf("%s: %+v", bad, s.Limits())
		}
	}
	kv[KeyLimits] = `{"disk":70}` // ältere Einträge ohne neue Felder
	if got := s.Limits(); got.DiskPct != 70 || got.Lags != def.Lags {
		t.Errorf("ergänzt = %+v", got)
	}
}

func TestDiscordRoutes(t *testing.T) {
	s, kv := newMem()
	r := s.DiscordRoutes()
	r["resources"] = "admin"
	s.SetDiscordRoutes(r)
	if s.RouteFor(events.TypeResource) != "admin" || s.RouteFor(events.TypeCrash) != "players" || kv[KeyDiscordRoutes] != `{"resources":"admin"}` {
		t.Errorf("routes = %s", kv[KeyDiscordRoutes])
	}
	r["resources"] = "players"
	s.SetDiscordRoutes(r)
	if kv[KeyDiscordRoutes] != "" {
		t.Error("Standard nicht gelöscht")
	}
}
