# Selbst-Update mit Rückweg — Design

Stand: 2026-12-22 · Branch `feature/update-rollback` · Vault: „MSM – Selbst-Update mit Rückweg"

## Ziel

Startet eine neue MSM-Version nicht sauber, läuft ohne Zutun wieder die alte. Bisher war das Dashboard dann weg und musste per SSH gerettet werden.

## Ablauf (`deploy/host-watcher/msm-selfupdate-watcher.sh`)

1. MSM kopiert seine Datenbank (`VACUUM INTO /data/update-backup.db`) und schreibt die Anforderung. Klappt die Kopie nicht, startet das Update nicht.
2. Host-Helfer merkt sich Repo-Stand, eigene Änderungen und Image (`msm:previous`), holt den Tag und baut. Die alte Version läuft dabei weiter.
3. Container tauschen. Gesund heißt: Healthcheck grün binnen 180 s und danach 20 s ohne Neustart.
4. Sonst zurück: Repo, eigene Änderungen, Image und Datenbank-Kopie.

| Ergebnis (`selfupdate.result`) | Bedeutung |
|---|---|
| `ok` | neue Version läuft |
| `failed` | gar nicht erst getauscht (Laden/Bauen gescheitert) |
| `rolledback` | getauscht, wieder zurück |
| `broken` | auch die alte Version startet nicht: Handarbeit nötig |

- **Abbruch mittendrin** (Stromausfall, Reboot): Ein Journal in `/var/lib/msm-selfupdate` bleibt liegen, die Anforderung auch. Nach dem Booten startet systemd den Helfer erneut, er nimmt den ungeprüften Stand zurück.
- Einstellungen und Audit-Einträge aus den Minuten zwischen Kopie und Rückweg gehen verloren.
- Fehler gehen als `admin.selfupdate.failed` nur an den Admin-Channel, dazu Hinweis in „Was ist los?" und im Einstellungen-Tab.

## Einmalig nötig

Der Helfer liegt unter `/usr/local/bin` und aktualisiert sich nicht mit. `sudo bash deploy/host-watcher/install.sh` richtet ihn ein und hinterlegt `watcher.version`; fehlt sie, zeigt MSM den Befehl an. Der Rückweg wirkt erst bei Updates danach. `install.sh` liest den Signal-Pfad jetzt auch aus der `.env` (sudo reichte ihn nicht durch).

## Tests

`scripts/test-selfupdate.sh` (als root, echtes Docker und git, eigener Containername): Erfolg, Build-Fehler, Absturz, keine Antwort, unbekannter Tag, Abbruch mittendrin.

## Nicht enthalten

Rückkehr zur vorherigen Version per Knopf, nachdem ein Update schon als gesund galt.
