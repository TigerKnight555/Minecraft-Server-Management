package backup

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Was andere Pakete vom Restore-Container brauchen: Er ist der einzige Weg,
// in die Serverdaten zu schreiben.

// Available reports whether the restore container exists.
func (r *Restore) Available() bool {
	if r.containers == nil {
		return r.container != ""
	}
	for _, c := range r.containers.Containers() {
		if c.Name == r.container {
			return true
		}
	}
	return false
}

// JobFile puts a file next to the job script (im Container unter /job).
func (r *Restore) JobFile(name, content string) error {
	return os.WriteFile(filepath.Join(r.jobDir, name), []byte(content), 0o644)
}

// Script runs a short shell script in the restore container.
func (r *Restore) Script(ctx context.Context, body, what string) error {
	logs, _, err := r.fileJob(ctx, false, browseHead+body+"echo \""+endMarker+"\"\n", what, min(r.PollStep, time.Second), r.Timeout)
	if err == nil && !strings.Contains(logs, endMarker) {
		err = fmt.Errorf("%s: Ausgabe unvollständig", what)
	}
	return err
}

// Exclusive keeps restore tests, player restores and world resets away until
// the returned function is called.
func (r *Restore) Exclusive() (func(), error) {
	if r.testing.Load() {
		return nil, errTesting
	}
	if !r.restoring.CompareAndSwap(false, true) {
		return nil, errRestoring
	}
	return func() { r.restoring.Store(false) }, nil
}

// StartAndWait starts Minecraft and returns once it answers.
func (w *World) StartAndWait(ctx context.Context) error { return w.startAndWait(ctx) }

// Running reports whether the backup container is still busy, z. B. weil MSM
// während der Sicherung neu gestartet wurde.
func (r *Runner) Running(ctx context.Context) bool {
	id, err := r.resolve()
	if err != nil {
		return false
	}
	det, err := r.docker.InspectContainer(ctx, id)
	return err == nil && det.Running
}
