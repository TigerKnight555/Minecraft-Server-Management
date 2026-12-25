package backup

import "sync"

// MemKV ersetzt den Einstellungs-Speicher; wie das Original nebenläufig nutzbar.
func MemKV() (get func(string) string, set func(k, v string)) {
	var m sync.Map
	return func(k string) string { v, _ := m.Load(k); s, _ := v.(string); return s },
		func(k, v string) { m.Store(k, v) }
}
