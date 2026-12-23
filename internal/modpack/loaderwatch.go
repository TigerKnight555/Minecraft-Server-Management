package modpack

import "log/slog"

const keyLoader = "mc.loader"

// LoaderWatch meldet den installierten Fabric-Loader und hält Wechsel im
// Audit fest. Das Server-Image holt bei jedem Start von selbst den neuesten
// Loader — startet der Server danach nicht mehr, ist der Wechsel die Spur.
// Gelesen wird die Datei, nicht der laufende Server: genau dann ist er weg.
type LoaderWatch struct {
	DataDir string
	Get     func(key string) string
	Set     func(key, value string)
	Audit   func(action, detail string) error
	Log     *slog.Logger
}

// Current returns the installed loader ("" = nicht gefunden).
func (w *LoaderWatch) Current() string {
	cur := newestLoader(w.DataDir, "")
	prev := w.Get(keyLoader)
	if cur == "" || cur == prev {
		return cur
	}
	if prev != "" {
		if err := w.Audit("loader.changed", "von="+prev+" auf="+cur); err != nil {
			w.Log.Warn("loader-wechsel nicht im audit", "err", err)
			return cur // nicht merken: der nächste Durchlauf versucht es erneut
		}
		w.Log.Info("fabric-loader gewechselt", "von", prev, "auf", cur)
	}
	w.Set(keyLoader, cur)
	return cur
}
