# „Was ist los?" auf dem Dashboard — Design

Stand: 2026-12-22 · Branch `feature/attention` · Vault: „MSM – Was ist los"

## Ziel

Oben auf dem Dashboard steht, was gerade Aufmerksamkeit braucht, mit einem Knopf zum passenden Tab. Gibt es nichts, steht dort „Alles in Ordnung".

## Regeln (`internal/api/attention.go`, `GET /api/attention`)

| Stufe | Hinweise |
|---|---|
| Problem | Minecraft offline · Platte ab 90 % · Backup fehlgeschlagen oder überfällig · NAS weg · Restore-Test fehlgeschlagen |
| Warnung | Minecraft antwortet nicht (Container läuft) · RAM ab 95 % · Internet instabil · Absturz in den letzten 24 h · laufender Lag ab 30 s oder ab 3 Lags pro Stunde · andere Routine zuletzt fehlgeschlagen · keine Backup-Routine · noch kein Backup · Restore-Test nicht möglich |
| Läuft gerade | MC-Update, Routine, Wartung, Restore-Test, Versand des Client-Pakets |
| Hinweis | Server von Hand gestoppt · Wartung in 48 h · Mod-Änderungen warten · Mod-Updates · Client-Paket nicht verschickt · Minecraft-Version bereit · MSM-Update |

- „Offline" erscheint nicht bei Routine, MC-Update oder Wartung.
- Überfällig = 6 Stunden nach dem Termin, der laut Zeitplan auf das letzte gelungene Backup folgt. Passt so auch zu wöchentlichen Backups. (Die Discord-Warnung rechnet weiterhin mit festen 26 h.)
- Übersprungene Läufe zählen weder als Erfolg noch als Fehler.
- Disk/RAM/Internet nutzen dieselben Grenzwerte wie die Wächter.
- Lässt sich eine Quelle nicht lesen, steht das als Warnung da. Antwortet MSM nicht, zeigt der Bereich nie „Alles in Ordnung".

Reine Auswertung vorhandener Daten: verschickt nichts, startet nichts. Aktualisiert alle 30 s und sofort, wenn der Server an- oder ausgeht.

## Nicht enthalten

Hinweise wegklicken, einstellbare Schwellen, Verlauf früherer Hinweise.
