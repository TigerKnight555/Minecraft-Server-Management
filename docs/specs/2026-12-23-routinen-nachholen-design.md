# Routinen nachholen — Design

Stand: 2026-12-23 · Branch `feature/catch-up` · Vault: „MSM – Routinen nachholen"

Fällt ein Lauf aus, holt MSM ihn nach, sobald niemand spielt. Code: `internal/scheduler/catchup.go`.

## Was als verpasst gilt

- MSM war zur geplanten Zeit aus.
- Der Lauf wurde übersprungen (Spieler online, Wartungsfenster, Minecraft-Update, andere Aufgabe).
- MSM wurde mitten im Lauf beendet.

Ein fehlgeschlagener Lauf zählt nicht, er ist gemeldet. Ein erfolgreicher oder fehlgeschlagener Lauf von Hand erledigt den verpassten Termin.

## Welche Routinen

| Typ | Nachholen |
|---|---|
| Backup | wählbar, Standard an, auch für vorhandene Routinen |
| Angekündigter Neustart | wählbar, Standard aus |
| Host-Reboot | nie, könnte sich endlos wiederholen |
| RCON-Befehl, Container-Neustart | nie |

## Wann

- 10 Minuten am Stück niemand online. Gezählt wird frühestens ab dem Start von MSM und ab dem Moment, in dem Minecraft antwortet.
- Kein Wartungsfenster, kein Minecraft-Update, keine andere Aufgabe, kein noch laufender Backup-Container.
- Der nächste eigene Termin ist mindestens 2 Stunden weg, der nächste einer anderen Routine am Server mindestens 30 Minuten.
- Mehrere verpasste Termine ergeben einen Lauf.
- Ist der Server gestoppt, läuft nur das Backup und er bleibt aus.

Kommt kurz vor dem Stopp jemand auf den Server, wird übersprungen und später erneut versucht. Sonst hat jeder Termin genau einen Versuch: Er wird vor dem Lauf abgehakt, damit ein Lauf, der MSM mitreißt, keine Schleife auslöst. Wird MSM während eines nachgeholten Laufs beendet, bleibt es deshalb beim nächsten regulären Termin; „Was ist los?" meldet das überfällige Backup.

## Abgebrochener Lauf

Bisher blieb Minecraft aus, wenn MSM während eines Backups neu startete. Jetzt merkt sich MSM in `app_state` (`routine.down`), dass es den Server gestoppt hat, und startet ihn nach dem Neustart wieder, sobald der Backup-Container fertig ist.

## Speicherung

`routines.catch_up` und `routines.settled` (Termine bis dahin sind erledigt). Beim Update steht `settled` auf jetzt, damit kein alter Termin nachgeholt wird. Neuer Zeitplan, Ein-/Ausschalten oder Umstellen des Nachholens setzt es ebenfalls auf jetzt.

## Anzeige

- Routinen: „verpasst: … Wird nachgeholt, sobald 10 Minuten niemand spielt."
- Letzte Ausführungen: „nachgeholt (geplant TT.MM. HH:MM): …"
- „Was ist los?": Hinweis auf ein wartendes Backup. Die Warnung „überfällig" kommt dann erst nach 24 statt 6 Stunden.
- Discord: bei Erfolg still, Fehler wie bisher.
