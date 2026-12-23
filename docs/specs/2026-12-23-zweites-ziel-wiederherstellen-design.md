# Aus dem zweiten Backup-Ziel wiederherstellen — Design

Stand: 2026-12-23 · Branch `feature/restore-second` · Vault: „MSM – Zweites Backup-Ziel"

Bisher las MSM nur das Archiv auf dem NAS. Ist das NAS weg, startet `mc-restore` nicht mehr, weil Docker den NAS-Ordner nicht einbinden kann, und die Kopie auf dem zweiten Ziel war im Dashboard nicht erreichbar.

## Container

`mc-restore2` (Profil `backup2`) bindet nur das zweite Ziel (nur lesend) und die Serverdaten ein, nicht das NAS. Einmalig anlegen:

    docker compose --profile backup2 up -d --no-start mc-backup2 mc-restore2

Er führt `run2.sh` aus, `mc-restore` weiterhin `run.sh`. Hängt ein Start am toten NAS und kommt verspätet durch, führt er so nicht den Job des anderen Containers aus.

## Code (`internal/backup/target.go`)

- `Restore.Second` ist ein zweites `Restore` mit gemeinsamem Job-Verzeichnis und gemeinsamen Sperren. Es läuft immer nur ein Job.
- `repoJob`: Skripte, die das Archiv lesen. Am zweiten Ziel prüfen sie zuerst, ob dort ein Archiv liegt (Laufwerk eingehängt).
- `fileJob`: Skripte, die nur Serverdateien anfassen (Welt tauschen, aufräumen, `server.properties`). Startet der eine Container nicht, übernimmt der andere. Nach einem Zeitlimit nicht, dann könnte der Start noch durchkommen.
- Kam die Welt vom zweiten Ziel, laufen auch Tausch, Rückgängig und Aufräumen über `mc-restore2`.

## Kopie und Wiederherstellung

Die Kopie räumt am Ende alte Backups weg. Deshalb ist Lesen vom zweiten Ziel während der Kopie gesperrt, und eine neue Kopie wartet, bis laufende Zugriffe fertig sind.

## API

`target=second` bei `GET /api/backup/snapshots` und `/versions`, `"target": "second"` bei `POST /api/backup/restore-player` und `/world`. Ohne Angabe gilt das NAS. `GET /api/backup/second` meldet mit `restore`, ob `mc-restore2` da ist. Audit: `ziel=second`.

## Oberfläche

Tab „Backups": Umschalter „NAS | Zweites Ziel" für „Spieler zurücksetzen" und „Vorhandene Backups". Ist das NAS nicht lesbar, steht „Zweites Ziel verwenden" direkt an der Meldung. Fehlt `mc-restore2`, zeigt „Zweites Backup-Ziel" den Befehl.

## Nicht dabei

Der monatliche Restore-Test prüft weiter nur das NAS. Ein neuer Server wird weiter von Hand aufgesetzt (INSTALL.md).
