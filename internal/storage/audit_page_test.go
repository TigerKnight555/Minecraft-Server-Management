package storage

import (
	"context"
	"path/filepath"
	"testing"
)

func TestRecentAuditPages(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	for range 5 {
		db.Audit(ctx, "rcon", "x")
	}
	first, _ := db.RecentAudit(ctx, 0, 2)
	next, err := db.RecentAudit(ctx, first[1].ID, 10)
	if err != nil || len(first) != 2 || first[0].ID != 5 || len(next) != 3 || next[0].ID != 3 {
		t.Errorf("%v / %v / %v", first, next, err)
	}
}
