package upgrade

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Beim gescheiterten 26.2-Update stand die Ursache die ganze Zeit im
// Container-Log, MSM meldete aber nur „bitte Logs prüfen" (Learning 17).
// Diagnose() übersetzt die bekannten Startfehler in Klartext.

var (
	// java.lang.UnsupportedClassVersionError: … class file version 69.0 …
	// only recognizes class file versions up to 65.0
	reClassVersion = regexp.MustCompile(`class file version (\d+)\.\d+.*?up to (\d+)\.\d+`)
	// Zeile unter „More details:" aus Fabrics Fehlermeldung, z. B.
	// - Mod 'X' (x) 1.0.0 requires any version of midnightlib, which is missing!
	// - Mod 'X' (x) 1.0.0 requires version 1.20.1 of 'Minecraft' (minecraft), but only the wrong version is present: 26.2!
	reModNeeds = regexp.MustCompile(`- Mod '([^'\n]+)' \([^)\n]*\) \S+ requires (.+?) of (?:mod )?(?:'([^'\n]+)' \([^)\n]*\)|([\w.-]+)), (?:which is missing|but only the wrong versions? (?:is|are) present: ([^!\n]+))!`)
	reEntry    = regexp.MustCompile(`Could not execute entrypoint stage '[^']*' due to errors, provided by '([^']+)'`)
	// nur Fehler: als Warnung steht dieselbe Zeile auch in Logs gesunder Server
	reMixin        = regexp.MustCompile(`/(?:ERROR|FATAL)\].*Mixin apply for mod ([\w.-]+) failed`)
	reIncompatible = regexp.MustCompile(`(?i)incompatible mod set|Incompatible mods found|mods are incompatible with the game`)
	reMissingDep   = regexp.MustCompile(`(?i)requires (?:any version of )?([\w.-]+), which is missing`)
	reOOM          = regexp.MustCompile(`OutOfMemoryError`)
	reEULA         = regexp.MustCompile(`(?i)You need to agree to the EULA`)
	rePortBusy     = regexp.MustCompile(`(?i)Address already in use|FAILED TO BIND TO PORT`)
	reDownload     = regexp.MustCompile(`(?i)(failed to download|could not resolve|connection refused).*(server|jar|manifest)`)
)

// javaFromClassFile: Class-File 65 = Java 21, 69 = Java 25 (Offset 44).
func javaFromClassFile(cf int) int {
	if cf < 45 {
		return 0
	}
	return cf - 44
}

// Diagnose liefert eine Klartext-Ursache aus dem Container-Log,
// oder "" wenn nichts Bekanntes gefunden wurde.
func Diagnose(logText string) string {
	if m := reClassVersion.FindStringSubmatch(logText); m != nil {
		need, _ := strconv.Atoi(m[1])
		have, _ := strconv.Atoi(m[2])
		return fmt.Sprintf(
			"Das Container-Image bringt zu altes Java mit: die Zielversion braucht Java %d, das Image liefert Java %d. Der automatische Pull beim Update hat kein neueres Image geliefert — Image-Tag von mc-fabric in docker-compose.yml (ohne Tag = latest) und /var/log/msm-upgrade.log prüfen, dann Update erneut starten.",
			javaFromClassFile(need), javaFromClassFile(have))
	}
	if reIncompatible.MatchString(logText) {
		if needs := modNeeds(logText); needs != "" {
			return "Fabric hat den Start abgelehnt. " + needs + " Lösung: Mods im Mods-Tab prüfen oder per Rollback zurück."
		}
		msg := "Fabric hat den Start abgelehnt: mindestens ein Mod passt nicht zur Minecraft-Version."
		if m := reMissingDep.FindStringSubmatch(logText); m != nil {
			msg += fmt.Sprintf(" Fehlende Abhängigkeit: %s.", m[1])
		}
		return msg + " Lösung: Mods im Mods-Tab prüfen oder per Rollback zurück."
	}
	if reOOM.MatchString(logText) {
		return "Der Server ist an zu wenig Arbeitsspeicher gescheitert (OutOfMemoryError) — MEMORY bzw. mem_limit prüfen."
	}
	if m := reEntry.FindStringSubmatch(logText); m != nil {
		return modCrash(m[1])
	}
	if m := reMixin.FindStringSubmatch(logText); m != nil {
		return modCrash(m[1])
	}
	if reEULA.MatchString(logText) {
		return "Die EULA wurde nicht akzeptiert (EULA=TRUE fehlt in der Container-Umgebung)."
	}
	if rePortBusy.MatchString(logText) {
		return "Der Minecraft-Port ist belegt — läuft noch ein alter Container?"
	}
	if reDownload.MatchString(logText) {
		return "Der Server-Download ist fehlgeschlagen (Netz oder Mojang nicht erreichbar)."
	}
	return ""
}

// modNeeds nennt höchstens drei Mods, denen etwas fehlt.
func modNeeds(logText string) string {
	var out []string
	seen := map[string]bool{}
	for _, m := range reModNeeds.FindAllStringSubmatch(logText, -1) {
		dep := m[3] + m[4]
		s := fmt.Sprintf("„%s“ braucht %s, das fehlt.", m[1], dep)
		if m[5] != "" {
			s = fmt.Sprintf("„%s“ passt nicht zu %s %s.", m[1], dep, m[5])
		}
		if seen[s] {
			continue // dieselbe Meldung aus einem früheren Startversuch
		}
		seen[s] = true
		out = append(out, s)
	}
	if n := len(out); n > 3 {
		out = append(out[:3], fmt.Sprintf("Dazu %d weitere.", n-3))
	}
	return strings.Join(out, " ")
}

func modCrash(id string) string {
	return "Der Mod „" + id + "“ ist beim Start abgestürzt. Oft passt er nicht zur Minecraft- oder Fabric-Loader-Version. Lösung: im Mods-Tab aktualisieren, entfernen oder per Rollback zurück."
}

// LastLines liefert die letzten n nicht-leeren Zeilen — als Anhang für die
// Fehlermeldung, wenn Diagnose() nichts Bekanntes erkennt.
func LastLines(logText string, n int) string {
	var kept []string
	for _, l := range strings.Split(logText, "\n") {
		if s := strings.TrimSpace(l); s != "" {
			kept = append(kept, s)
		}
	}
	if len(kept) > n {
		kept = kept[len(kept)-n:]
	}
	return strings.Join(kept, "\n")
}
