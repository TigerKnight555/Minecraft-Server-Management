package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/events"
)

func TestRunBacksUpSelf(t *testing.T) {
	bus := events.New()
	ch, stop := bus.Subscribe(8)
	defer stop()
	kv := map[string]string{}
	var copyErr error
	self := &Self{
		Dir: filepath.Join(t.TempDir(), "backup"), Bus: bus, Log: testLogger(),
		Get: func(k string) string { return kv[k] }, Set: func(k, v string) { kv[k] = v },
		Copy: func(_ context.Context, p string) error {
			if copyErr != nil {
				return copyErr
			}
			return os.WriteFile(p, []byte("db"), 0o600)
		},
	}
	if st := self.Status(); st.State != "" {
		t.Fatalf("Anfangszustand = %+v", st)
	}
	const world = "processed 12 files, 3.0 GiB in 0:09\nsnapshot ab12cd34 saved\n"
	for _, tc := range []struct {
		name    string
		logs    string
		exit    int
		copyErr error
		want    string
		events  int
	}{
		{"alter Container", world, 0, nil, SelfMissing, 0},
		{"ok", world + "msm-sicherung: 0\n", 0, nil, SelfOK, 0},
		{"alles kaputt: Zustand bleibt", "Fatal\nmsm-sicherung: 1\n", 1, nil, SelfOK, 0},
		{"restic-Fehler", world + "msm-sicherung: 3\n", 0, nil, SelfFailed, 1},
		{"Kopie scheitert, keine zweite Meldung", world + "msm-sicherung: 0\n", 0, errors.New("voll"), SelfFailed, 0},
		{"früherer Lauf im Log zählt nicht", "msm-sicherung: 3\n" + world + "msm-sicherung: 0\n", 0, nil, SelfOK, 0},
	} {
		copyErr = tc.copyErr
		r := newRunner(&fakeDocker{logs: tc.logs, exitCode: tc.exit})
		r.Self = self
		if _, err := r.Run(context.Background()); (err != nil) != (tc.exit != 0) {
			t.Errorf("%s: err = %v", tc.name, err)
		}
		st := self.Status()
		if st.State != tc.want || (st.Command != "") != (tc.want == SelfMissing) {
			t.Errorf("%s: %+v, want %s", tc.name, st, tc.want)
		}
		if st.State == SelfFailed && st.LastOK == nil {
			t.Errorf("%s: letzter guter Stand vergessen", tc.name)
		}
		if len(ch) != tc.events {
			t.Errorf("%s: %d Meldungen, want %d", tc.name, len(ch), tc.events)
		}
		for len(ch) > 0 {
			if ev := <-ch; !events.AdminOnly(ev.Type) {
				t.Errorf("%s: %s geht an Spieler", tc.name, ev.Type)
			}
		}
		if _, err := os.Stat(self.copyPath()); !os.IsNotExist(err) {
			t.Errorf("%s: Datenbank-Kopie liegt noch da", tc.name)
		}
	}
}
