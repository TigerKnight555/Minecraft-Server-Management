# MSM selbst mitsichern — Design

Stand: 2026-12-22 · Branch `feature/backup-msm` · Vault: „MSM – Selbstsicherung"

## Ziel

Nach einem Plattendefekt sollen nicht nur die Welt, sondern auch Routinen, Einstellungen, Zugänge und das Client-Paket wieder da sein.

## Sicherung

- Bei jedem Backup legt `mc-backup` zuerst einen eigenen Snapshot mit Host `msm` an: Kopie der Datenbank, `.env`, Client-Paket. Danach folgt die Welt wie bisher. Beide sind getrennt: Ein Fehler bei MSM berührt das Welt-Backup nicht, und Backup-Browser wie Restore-Test sehen weiterhin nur die Welt (`--path /data`).
- Die Datenbank-Kopie (`VACUUM INTO /data/backup/msm.db`) entsteht direkt vor dem Lauf und wird danach gelöscht.
- Der Container schreibt als letzte Zeile `msm-sicherung: <code>`. 0 = gut, 90 = Datenbank-Kopie oder `.env` fehlte (restic meldet das nicht als Fehler). Fehlt die Zeile, stammt der Container von vor dieser Funktion.
- Ergebnis: Tab „Backups", „Was ist los?" und bei Fehlern `admin.backup.self.failed` (nur Admin-Channel, einmal bis zum nächsten Erfolg).
- Aufbewahrung wie die Welt: 7 täglich, 4 wöchentlich, 6 monatlich.

## Einmalig nötig

`docker compose --profile backup up -d --no-start mc-backup` legt den Container mit den neuen Pfaden an. MSM darf das selbst nicht (Socket-Proxy) und zeigt den Befehl nach dem ersten Backup an.

## Rückholung

`bash scripts/restore-msm.sh <NAS-Pfad> [Backup-ID]` im MSM-Ordner, von Hand auf dem Server. Fragt das Backup-Passwort ab, ersetzt `.env` und Datenbank (alter Stand als `*.vor-restore`), füllt das Client-Paket nur in einen leeren Ordner. Die Welt bleibt unangetastet.

Zugangsdaten liegen damit im Archiv, verschlüsselt mit `RESTIC_PASSWORD`. Das Passwort selbst muss außerhalb liegen (Passwort-Manager).

## Nicht enthalten

Die ganze Welt zurückholen; Rückholung von MSM per Knopf.
