package storage

import (
	"context"
	"path/filepath"
	"testing"
)

func TestCopyToReplacesOldCopy(t *testing.T) {
	dir, ctx := t.TempDir(), context.Background()
	s, err := Open(filepath.Join(dir, "msm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dst := filepath.Join(dir, "update-backup.db")
	for _, want := range []string{"eins", "zwei"} {
		s.SetAppState(ctx, "k", want)
		if err := s.CopyTo(ctx, dst); err != nil {
			t.Fatal(err)
		}
		c, err := Open(dst)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := c.GetAppState(ctx, "k"); got != want {
			t.Errorf("Kopie = %q, want %q", got, want)
		}
		c.Close()
	}
}
