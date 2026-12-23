package watchers

import "fmt"

// Limits sind die Schwellen, ab denen MSM warnt: im Dashboard („Was ist
// los?") und in Discord. Einstellbar unter Einstellungen → Warnungen.
type Limits struct {
	DiskPct int `json:"disk"` // Festplatte belegt, Prozent
	MemPct  int `json:"mem"`  // Arbeitsspeicher belegt, Prozent
	RTTMs   int `json:"rtt"`  // Ping ins Internet, Millisekunden
	LossPct int `json:"loss"` // Paketverlust, Prozent
	Lags    int `json:"lags"` // Lags pro Stunde (nur Dashboard)
}

func DefaultLimits() Limits { return Limits{DiskPct: 90, MemPct: 95, RTTMs: 80, LossPct: 2, Lags: 3} }

// Check returns a user-facing error for values that make no sense.
func (l Limits) Check() error {
	for _, c := range []struct {
		name          string
		v, minV, maxV int
	}{
		{"Festplatte", l.DiskPct, 50, 99},
		{"Arbeitsspeicher", l.MemPct, 50, 99},
		{"Ping", l.RTTMs, 20, 2000},
		{"Paketverlust", l.LossPct, 1, 50},
		{"Lags pro Stunde", l.Lags, 1, 100},
	} {
		if c.v < c.minV || c.v > c.maxV {
			return fmt.Errorf("%s: erlaubt sind Werte von %d bis %d", c.name, c.minV, c.maxV)
		}
	}
	return nil
}
