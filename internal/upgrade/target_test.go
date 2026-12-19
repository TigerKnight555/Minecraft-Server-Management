package upgrade

import (
	"strings"
	"testing"
)

// Gewählte ältere Zielversion: nur genau sie darf starten, nicht die neueste.
func TestGuardUsesTargetVersion(t *testing.T) {
	st := readyFor("1.22", 0)
	st.TargetVersion = "1.21.12"
	o, _ := orchWithJava(t, st, nil)
	if err := o.checkLocked("1.21.12"); err != nil {
		t.Fatalf("Zielversion abgelehnt: %v", err)
	}
	err := o.checkLocked("1.22")
	if err == nil || !strings.Contains(err.Error(), "1.21.12") {
		t.Fatalf("neueste trotz anderer Zielversion: err = %v", err)
	}
	// alter Stand ohne TargetVersion: Ziel = neueste
	o2, _ := orchWithJava(t, readyFor("1.22", 0), nil)
	if err := o2.checkLocked("1.22"); err != nil {
		t.Fatalf("ohne TargetVersion: %v", err)
	}
}
