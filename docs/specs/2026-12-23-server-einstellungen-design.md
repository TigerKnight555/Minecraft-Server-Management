# Server-Einstellungen — Design

Stand: 2026-12-23 · Branch `feature/server-settings` · Vault: „MSM – Server-Einstellungen"

Tab „Server" mit zwei Bereichen. Code: `internal/mcsettings`, `web/src/lib/ServerSettings.svelte`.

## Spiel (sofort, über RCON)

Schwierigkeit und neun Spielregeln. Angezeigt wird, was der Server beim Öffnen des Tabs meldet, nach jeder Änderung neu gelesen. Regelnamen gelten ab 1.21.11 (`keep_inventory`); kennt der Server einen nicht, versucht MSM den alten (`keepInventory`). Unbekannte Regeln fehlen in der Liste.

### Schwierigkeit über Neustarts

Test mit Minecraft 26.3: `/difficulty` gilt nur bis zum Neustart, danach zählt `server.properties`. Ein Eintrag dort hält auch nicht, weil Minecraft die Datei zum Beispiel bei `/whitelist on` aus dem Speicher neu schreibt. Deshalb:

- MSM merkt sich die Wahl zusammen mit der Startzeit des Containers (`server.settings`).
- Alle 15 s: anderer Wert nach einem Neustart → MSM setzt seine Wahl wieder. Anderer Wert ohne Neustart → jemand hat sie im Spiel geändert, das ist die neue Wahl.
- Zusätzlich schreibt MSM sie in die Datei, damit sie meist schon beim Hochfahren stimmt.
- Ohne Wahl in MSM fasst MSM die Schwierigkeit nicht an. Eine Wahl in MSM gewinnt auch gegen `DIFFICULTY` in der Docker-Konfiguration.

## Server (`server.properties`, mit Neustart)

Spielerzahl, Servertext, Sicht- und Simulationsweite, Spawn-Schutz, Fliegen, Untätigkeit. Nicht dabei: Ports, RCON, Weltname, Seed, Online-Modus.

Ablauf: 5 min Warnung (nur wenn jemand online ist) → `save-all` → Stopp → schreiben → Start. Antwortet der Server danach nicht, kommt die alte Datei zurück und er startet noch einmal. Ist der Server aus, wird nur geschrieben.

- MSM darf weiterhin nicht in die Serverdaten schreiben. Das macht `mc-restore`; ohne ihn ist der Bereich gesperrt.
- Die alte Datei liegt danach unter `.msm-restore/server.properties.vorher`.
- Werte, die das itzg-Image aus Umgebungsvariablen setzt, sind gesperrt. MSM wertet nur die Namen dieser Variablen aus und gibt keine Inhalte weiter.
- Gegenseitige Sperre mit Routinen, Restore, Restore-Test, Welt zurücksetzen und Wartungsfenstern.
- Startet MSM mittendrin neu, startet es den gestoppten Server wieder.

Meldungen: Fehler `admin.server.settings.failed` (nur Admin), Erfolg als normale Neustart-Meldung und nur, wenn vorher Spieler online waren.

## API

- `GET /api/server-settings` (`?progress=1`: nur Ablauf, ohne RCON)
- `PUT /api/server-settings/live` `{id, value}`
- `POST /api/server-settings/props` `{values}`
