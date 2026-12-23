package backup

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

// Wiederherstellen aus dem zweiten Ziel. Eigener Container (mc-restore2), der
// das NAS nicht einbindet: Ist es weg, startet mc-restore nicht mehr. Beide
// teilen sich Job-Verzeichnis und Sperren, es läuft immer nur ein Job.

const (
	// SecondRestoreContainer liest das zweite Ziel.
	SecondRestoreContainer = "mc-restore2"

	noTarget = "msm-ziel: fehlt"
	// Ohne eingehängtes Laufwerk ist /ziel ein leerer Ordner
	checkSecond = `[ -f /ziel/restic/config ] || { echo "` + noTarget + `"; exit 94; }
`
)

var (
	errStart    = errors.New("restore-container starten")
	errNoTarget = errors.New("Auf dem zweiten Ziel liegt kein Backup-Archiv. Wahrscheinlich ist das Laufwerk nicht eingehängt, oder es gab noch keine Kopie")
	errCopying  = errors.New("die Kopie auf das zweite Ziel läuft gerade — bitte danach erneut versuchen")
)

// AddSecond makes the archive on the second target restorable.
func (r *Restore) AddSecond(container string, copies *Second) {
	r.Second = &Restore{
		docker: r.docker, containers: r.containers, container: container,
		jobDir: r.jobDir, log: r.log, Timeout: r.Timeout, PollStep: r.PollStep,
		testing: r.testing, restoring: r.restoring, job: r.job,
		// eigenes Skript: Hängt ein Start von mc-restore am toten NAS und
		// kommt verspätet durch, führt er sonst den Job des anderen aus
		script: "run2.sh", check: checkSecond, copying: copies.copying,
	}
	copies.restoreContainer = container
	copies.reading = func() bool { return r.Second.reading.Load() > 0 }
}

// SecondAvailable reports whether the second target can be restored from.
func (r *Restore) SecondAvailable() bool { return r.Second != nil && r.Second.Available() }

// Blocked reports why this archive can't be read right now (nil = frei).
func (r *Restore) Blocked() error {
	if r.copying != nil && r.copying() {
		return errCopying
	}
	return nil
}

// repoJob runs a script that reads the archive.
func (r *Restore) repoJob(ctx context.Context, script, what string, poll, timeout time.Duration) (string, time.Duration, error) {
	// erst anmelden, dann prüfen: Second wartet umgekehrt
	r.reading.Add(1)
	defer r.reading.Add(-1)
	if err := r.Blocked(); err != nil {
		return "", 0, err
	}
	logs, dur, err := r.runJob(ctx, strings.Replace(script, browseHead, browseHead+r.check, 1), what, poll, timeout)
	if err != nil && strings.Contains(err.Error(), noTarget) {
		err = errNoTarget
	}
	if errors.Is(err, errStart) {
		err = fmt.Errorf("Das Backup-Archiv ist nicht erreichbar, der Container %s startet nicht. Ist das Laufwerk da? (%w)", r.container, err)
	}
	return logs, dur, err
}

// fileJob runs a script that only touches server files. Startet der Container
// nicht, weil sein Backup-Laufwerk fehlt, übernimmt der andere.
func (r *Restore) fileJob(ctx context.Context, second bool, script, what string, poll, timeout time.Duration) (string, time.Duration, error) {
	first, other := r, r.Second
	if second && r.SecondAvailable() {
		first, other = r.Second, r
	}
	logs, dur, err := first.runJob(ctx, script, what, poll, timeout)
	var ne net.Error
	if !errors.Is(err, errStart) || errors.As(err, &ne) && ne.Timeout() || other == nil || !other.Available() {
		return logs, dur, err
	}
	r.log.Warn("restore container does not start, using the other one", "container", first.container, "err", err)
	return other.runJob(ctx, script, what, poll, timeout)
}
