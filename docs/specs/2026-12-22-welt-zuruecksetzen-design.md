# Ganze Welt zurücksetzen — Design

Stand: 2026-12-22 · Branch `feature/restore-world` · Vault: „MSM – Welt zurücksetzen"

## Ziel

Im Tab „Backups" ein Datum wählen und die komplette Welt samt Spielerständen auf diesen Stand bringen. Kurze Ausfallzeit, und nichts geht unwiderruflich verloren, bevor der Nutzer es selbst löscht.

## Umfang

Nur `/data/world`. Mods, Configs und Minecraft-Version bleiben, wie sie sind: Sie gehören zur laufenden Installation, nicht zum Spielstand. Ein Backup aus einer neueren Minecraft-Version (`DataVersion` in `level.dat`) wird abgelehnt. Ein älteres ist erlaubt, Minecraft hebt die Welt beim Start an; die Welt im Backup bleibt davon unberührt.

## Ablauf (`internal/backup/world.go`)

1. Sperre holen (`Scheduler.Reserve`): keine Routine, kein Minecraft-Update, kein „Anwenden + Neustart", kein Restore-Test.
2. Platz prüfen (Backup-Größe + 5 GB), Welt nach `.msm-restore/welt-neu` holen (`restic restore --include /data/world --verify`). Der Server läuft weiter.
3. Welt prüfen (`CheckWorld`). Schon im Backup beschädigte Weltdateien verhindern das Zurücksetzen nicht, stehen aber im Ergebnis.
4. Sind Spieler online: 5 Minuten Vorwarnung im Chat. `save-all`, Stopp, Kontrolle, dass der Container wirklich steht.
5. Tausch durch Umbenennen: `world` → `.msm-restore/welt-vorher`, `welt-neu` → `world`.
6. Start. Fertig erst, wenn Minecraft antwortet (20 Minuten, Abbruch bei Absturzschleife).

War der Server vorher aus, bleibt er aus.

## Wenn etwas schiefgeht

| Wann | Folge |
|---|---|
| Schritt 1–3 | Server lief weiter, nichts verändert |
| Stopp oder Tausch | alte Welt bleibt, Server startet wieder |
| Minecraft startet mit der Welt nicht | vorherige Welt kommt automatisch zurück |
| MSM fällt mittendrin aus | beim nächsten Start: halbe Welt weg, fehlt `world`, kommt `welt-vorher` zurück; hatte MSM den Server gestoppt, startet es ihn wieder |

## Rückweg

„Rückgängig machen" tauscht zurück (was seit dem Zurücksetzen gespielt wurde, ist dann weg), „Alte Welt löschen" gibt den Platz frei. Solange `welt-vorher` da ist, geht kein weiteres Zurücksetzen, sonst ginge die ursprüngliche Welt verloren. Nach 7 Tagen erinnert „Was ist los?" an den belegten Platz.

## Meldungen

- Erfolg: `backup.restore.ok`, auch an Spieler; ihr Fortschritt ist betroffen.
- Misserfolg: `admin.restore.world.failed`, nur Admin-Webhook.
- Tab „Backups" und „Was ist los?" zeigen Schritt und Ergebnis. Der Down-Wächter schweigt währenddessen. Start/Stopp des Containers und Selbst-Update sind gesperrt.

## API

`GET /api/backup/world` · `POST /api/backup/world {snapshot}` · `POST …/undo` · `POST …/discard`
