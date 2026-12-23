package modpack

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

func TestLoaderWatch(t *testing.T) {
	dir := t.TempDir()
	kv := map[string]string{}
	var audit []string
	var auditErr error
	w := &LoaderWatch{DataDir: dir, Log: slog.New(slog.DiscardHandler),
		Get: func(k string) string { return kv[k] }, Set: func(k, v string) { kv[k] = v },
		Audit: func(action, detail string) error {
			if auditErr != nil {
				return auditErr
			}
			audit = append(audit, action+" "+detail)
			return nil
		}}
	jar := func(mc, loader string) string {
		return filepath.Join(dir, "fabric-server-mc."+mc+"-loader."+loader+"-launcher.2.0.1.jar")
	}
	put := func(p string) {
		t.Helper()
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	check := func(step, want string, entries int) {
		t.Helper()
		if got := w.Current(); got != want || len(audit) != entries {
			t.Errorf("%s: loader = %q (want %q), audit = %v (want %d)", step, got, want, audit, entries)
		}
	}

	check("kein Loader", "", 0)
	put(jar("26.3", "0.19.4"))
	check("erster Fund ist kein Wechsel", "0.19.4", 0)
	check("unverändert", "0.19.4", 0)

	os.Remove(jar("26.3", "0.19.4"))
	check("mitten im Austausch", "", 0)
	put(jar("26.3", "0.20.1"))
	auditErr = errors.New("db gesperrt")
	check("Audit scheitert", "0.20.1", 0)
	auditErr = nil
	check("Audit wird nachgeholt", "0.20.1", 1)
	check("nur ein Eintrag", "0.20.1", 1)
	if len(audit) == 1 && audit[0] != "loader.changed von=0.19.4 auf=0.20.1" {
		t.Errorf("audit = %q", audit[0])
	}

	// neue Minecraft-Version, gleicher Loader
	os.Remove(jar("26.3", "0.20.1"))
	put(jar("26.4", "0.20.1"))
	check("MC-Update", "0.20.1", 1)
}
