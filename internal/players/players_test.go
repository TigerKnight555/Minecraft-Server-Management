package players_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mock"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/players"
)

var ctx = context.Background()

func newService(t *testing.T) (*players.Service, *mock.RCON) {
	t.Helper()
	dir, err := mock.CreateFakeWorld(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rcon := mock.NewRCON()
	rcon.DataDir = dir
	return &players.Service{DataDir: dir, Exec: rcon.Exec, Wait: time.Millisecond}, rcon
}

func status(t *testing.T, s *players.Service) players.Status {
	t.Helper()
	st, err := s.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func player(t *testing.T, s *players.Service, name string) players.Player {
	t.Helper()
	for _, p := range status(t, s).Players {
		if p.Name == name {
			return p
		}
	}
	return players.Player{}
}

func TestChanges(t *testing.T) {
	s, rcon := newService(t)
	do := func(what, name, reason string) {
		t.Helper()
		if err := s.Change(ctx, what, name, reason); err != nil {
			t.Fatalf("%s %s: %v", what, name, err)
		}
	}
	do("whitelist-add", "Neuling", "") // war noch nie da
	do("op", "Steve", "")
	do("ban", "Alex", " Grüße, bis morgen ")
	if p := player(t, s, "Neuling"); !p.Whitelisted || !p.LastSeen.IsZero() {
		t.Errorf("%+v", p)
	}
	if p := player(t, s, "Steve"); !p.Op || !p.Online || p.LastSeen.IsZero() {
		t.Errorf("%+v", p)
	}
	if p := player(t, s, "Alex"); !p.Banned || p.BanReason != "Grüße, bis morgen" {
		t.Errorf("%+v", p)
	}
	do("whitelist-remove", "Neuling", "")
	do("deop", "Steve", "egal")
	do("pardon", "Alex", "")
	do("kick", "Steve", "Pause")
	st := status(t, s)
	if len(st.Players) != 2 || st.Unnamed != 1 || st.Players[0].Name != "Alex" || st.Players[1].Online {
		t.Errorf("%+v", st)
	}
	said := strings.Join(rcon.Commands(), "|")
	if !strings.Contains(said, "kick Steve Pause") || !strings.Contains(said, "deop Steve|") {
		t.Error(said)
	}
}

func TestChangeRejects(t *testing.T) {
	s, rcon := newService(t)
	for _, c := range [][3]string{
		{"stop", "Steve", ""}, {"op", "@a", ""}, {"op", "", ""}, {"kick", "Steve Alex", ""}, {"ban", "Steve\nstop", ""},
		{"ban", "Steve", "a\nstop"}, {"ban", "Steve", strings.Repeat("x", 101)},
	} {
		if err := s.Change(ctx, c[0], c[1], c[2]); err == nil {
			t.Errorf("%q angenommen", c)
		}
	}
	if len(rcon.Commands()) != 0 {
		t.Errorf("an den Server geschickt: %q", rcon.Commands())
	}
	if err := s.Change(ctx, "op", "Gibtsnicht", ""); err == nil || !strings.Contains(err.Error(), "kennt keinen Spieler") {
		t.Error(err)
	}
	if err := s.Change(ctx, "kick", "Niemand", ""); err == nil || !strings.Contains(err.Error(), "nicht mehr online") {
		t.Error(err)
	}
	// Server bestätigt, ändert aber nichts
	s.Exec = func(context.Context, string) (string, error) { return "Made Steve a server operator", nil }
	if err := s.Change(ctx, "op", "Steve", ""); err == nil {
		t.Error("nicht nachgeprüft")
	}
	s.Exec = func(context.Context, string) (string, error) { return "", errors.New("refused") }
	if err := s.Change(ctx, "op", "Steve", ""); !errors.Is(err, players.ErrOffline) {
		t.Error(err)
	}
	if st := status(t, s); st.Online || len(st.Players) != 2 {
		t.Errorf("offline: %+v", st)
	}
}

func TestWhitelistSwitch(t *testing.T) {
	s, _ := newService(t)
	st := status(t, s)
	if st.WhitelistOn || strings.Join(st.Missing, ",") != "Alex,Steve" {
		t.Fatalf("%+v", st)
	}
	// einer lässt sich nicht eintragen: lieber aus lassen als ihn aussperren
	if added, err := s.Whitelist(ctx, true, []string{"Steve", "Gibtsnicht"}); err == nil || !strings.Contains(err.Error(), "Gibtsnicht") || status(t, s).WhitelistOn || len(added) != 1 {
		t.Errorf("%v, err = %v", added, err)
	}
	if _, err := s.Whitelist(ctx, true, st.Missing); err != nil {
		t.Fatal(err)
	}
	if st := status(t, s); !st.WhitelistOn || len(st.Missing) != 0 {
		t.Errorf("%+v", st)
	}
	if _, err := s.Whitelist(ctx, false, nil); err != nil || status(t, s).WhitelistOn {
		t.Error("nicht aus", err)
	}
}

func TestBrokenListIsReported(t *testing.T) {
	s, _ := newService(t)
	os.WriteFile(filepath.Join(s.DataDir, "ops.json"), []byte(`[{"uu`), 0o644)
	if _, err := s.Status(ctx); err == nil || !strings.Contains(err.Error(), "ops.json") {
		t.Error(err)
	}
}
