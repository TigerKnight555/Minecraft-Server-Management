package storage

import (
	"context"
	"os"
)

// CopyTo writes a consistent copy of the running database to path and
// replaces an older copy (VACUUM INTO: ein in sich stimmiger Stand, ohne
// den Betrieb anzuhalten).
func (s *SQLite) CopyTo(ctx context.Context, path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		os.Remove(path) // nie eine halbe Kopie liegen lassen
		return err
	}
	return nil
}
