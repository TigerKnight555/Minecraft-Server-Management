# Zweites Backup-Ziel, Warnschwellen, Meldungsauswahl, Audit — Design

Stand: 2026-12-23 · Branch `feature/more-control` · Vault: „MSM – Mehr Kontrolle"

## Zweites Backup-Ziel (`internal/backup/second.go`)

Ein eigener, optionaler Container `mc-backup2` (Profil `backup2`) kopiert das restic-Archiv mit `restic copy` vom NAS nach `MSM_BACKUP2_PATH/restic`. Eingerichtet heißt: der Container ist angelegt.

- MSM startet ihn nach jedem gelungenen Backup. Minecraft läuft dann schon wieder, die Ausfallzeit wächst nicht.
- Ein Fehler berührt das eigentliche Backup nicht. Er steht im Tab „Backups" und unter „Was ist los?" und geht einmal an den Admin (`admin.backup.second.failed`).
- Das Ziel muss ein anderes Gerät sein als Serverdaten und NAS (Vergleich der Gerätenummern). So füllt ein nicht eingehängtes Laufwerk nicht die Systemplatte, und eine Kopie auf dasselbe NAS fällt auf.
- Gleiche Aufbewahrung wie beim NAS, gleiches Passwort, danach `check --read-data-subset=5%`.
- Startet MSM während der Kopie neu, beobachtet es den laufenden Container weiter.

## Warnschwellen (`internal/watchers/limits.go`)

Festplatte, Arbeitsspeicher, Ping, Paketverlust und Lags pro Stunde. Gespeichert als JSON unter `settings.limits`, nur bei Abweichung vom Standard (90 %, 95 %, 80 ms, 2 %, 3). Wächter und „Was ist los?" lesen die Werte bei jedem Takt, Änderungen wirken sofort.

## Meldungsauswahl (`internal/notify/routes.go`)

Elf Gruppen, je eine Zustellung: Spieler (Standard, wie bisher), nur Admin, beide, aus. Störung und Entwarnung liegen in derselben Gruppe. Gespeichert unter `settings.discord.routes`, nur Abweichungen.

- `admin.*`-Ereignisse sind nicht wählbar und gehen immer nur an den Admin.
- „Nur Admin" ohne Admin-Webhook verschickt nichts, statt auf den Spieler-Channel auszuweichen. „Was ist los?" weist darauf hin.
- Bei einer Liste in `MSM_DISCORD_WEBHOOKS` bedeutet „Spieler": die Filter der Liste gelten.

## Audit (`web/src/lib/audit.js`)

Der Server speichert weiter Aktion und technische Details, das Dashboard übersetzt sie. Der Originaleintrag steht im Tooltip, unbekannte Aktionen erscheinen unverändert. Filter nach Bereich, „Nur Fehler" und Suche; ältere Einträge kommen über `GET /api/audit?before=<id>`. Ein Test liest die Aktionen aus dem Go-Code und schlägt fehl, wenn eine keinen Text hat.
