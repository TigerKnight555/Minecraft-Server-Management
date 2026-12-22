# Backup-Browser — Design

Stand: 2026-12-22 · Branch `feature/backup-browser` · Vault: „MSM – Backup-Browser"

## Ziel

Spielerdaten aus einem wählbaren Zeitpunkt zurückholen (bisher nur aus dem letzten Backup) und sehen, welche Backups es gibt. Eigener Tab „Backups"; der Restore zieht aus dem Tab „Routinen" um.

## Oberfläche

1. **Sicherung:** letzter Lauf, Routine, nächster Lauf, „Jetzt sichern" (startet die Backup-Routine).
2. **Spieler zurücksetzen:** Spieler wählen → alle unterschiedlichen Stände über alle Backups („Stand vom … · in 3 Backups"), der jetzige ist markiert. Gleiche Dateizeit + Größe = derselbe Stand.
3. **Vorhandene Backups:** Zeitpunkt, Umfang, neu dazugekommen, Dauer.

## Technik

- `internal/backup/browse.go`. Jobs laufen im vorhandenen `mc-restore`-Container; am Server ist nichts neu einzurichten. Das Job-Verzeichnis ist dort read-only, die Antwort kommt über das Container-Log: ein JSON-Objekt je Zeile, mit Endmarke gegen abgeschnittene Ausgabe.
- `restic snapshots` / `restic find` mit `--no-lock` und `--path /data`; `find` bekommt beide Ablageorte (`players/data`, `playerdata`) als absolute Pfade und durchsucht so nicht die ganze Welt.
- Jobs laufen nacheinander (ein Container, ein Skript). Die Liste wird 5 Minuten gemerkt, „Neu laden" umgeht das.
- `TailLogs` behält jetzt das Ende des Logs (256 KB) statt des Anfangs.
- API: `GET /api/backup/snapshots[?refresh=1]`, `GET /api/backup/versions?uuid=`, `POST /api/backup/restore-player {uuid, snapshot}` (ohne `snapshot` = neuestes).
- Backup-IDs landen im Shell-Skript und werden deshalb streng geprüft (`^[0-9a-f]{8,64}$`).
- Ist der Spieler online, lehnt der Server ab (409): Minecraft würde die Datei beim nächsten Speichern überschreiben.
- Der jetzige Stand wird wie bisher als `.pre-restore-*` gesichert.

## Nicht enthalten

- Ganze Welt oder einzelne Welt-Dateien wiederherstellen
- `.pre-restore-*`-Dateien per Klick zurückholen
