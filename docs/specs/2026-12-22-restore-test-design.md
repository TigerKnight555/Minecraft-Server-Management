# Restore-Test und Admin-Meldungen — Design

Stand: 2026-12-22 · Branch `feature/restore-test` · Vault: „MSM – Restore-Test"

## Ziel

Einmal im Monat beweisen, dass sich aus dem neuesten Backup eine brauchbare Welt herstellen lässt. Meldungen dazu bekommt nur der Admin, niemals der Spieler-Channel.

## Ablauf

1. Neuestes Backup bestimmen, Platz prüfen (Backup-Größe + Reserve: mind. 5 GB und 1/8 der Platte).
2. `mc-restore` holt das ganze Backup nach `.msm-restore/test` (`restic restore --verify`). Das Backup schließt diesen Ordner aus.
3. MSM prüft die Welt: `level.dat` lesbar, Aufbau aller Region-Dateien, ein Chunk je Datei entpackt.
4. Testordner löschen. Reste nach einem Neustart räumt der nächste Takt weg.

Ergebnis: `ok`, `failed` oder `blocked` (kein Platz / Größe unbekannt). Kein Urteil bei belegtem Container oder wenn währenddessen ein Backup lief.

## Wann

Alle 10 Minuten geprüft. Start, wenn der letzte Erfolg 30 Tage (nach Problem: letzter Versuch 7 Tage) her ist, es seitdem ein neues Backup gibt, keine Routine/Update/Wartung läuft und niemand online ist oder das Backup höchstens eine Stunde her ist. Abschaltbar; „Jetzt testen" geht immer.

## Nur für den Admin

- Ereignisse mit Präfix `admin.` gehen ausschließlich an Admin-Webhooks (`notify.Targets`), auch nicht an `"*"`-Filter. Ohne Admin-Webhook wird nichts verschickt, das Ergebnis steht im Tab „Backups".
- Admin-Webhook: Feld in den Einstellungen, oder in `MSM_DISCORD_WEBHOOKS` der Eintrag mit `"name":"admin"` bzw. `"admin":true`.
- Derselbe Webhook für Spieler und Admin wird beim Speichern abgelehnt und beim Zustellen ignoriert.
- Die Zusammenfassung „aufgestaute Meldungen nachgeliefert" zählt Admin-Meldungen nicht mit.
- Bewusst keine Routine: Routine-Fehler gehen als `routine.failed` an alle Webhooks.
- Die Platz-Reserve verhindert auch, dass der Ressourcen-Wächter (90 %) wegen des Tests im Spieler-Channel warnt.
- Gemeldet werden nur Probleme und die Entwarnung danach.

## Technik

`--no-lock`, damit das nächste Backup nicht am Lock des Tests scheitert. `nice` und `GOMAXPROCS=2` schonen den laufenden Server. Während des Tests lehnt der Backup-Browser neue Abfragen mit Hinweis ab.

API: `GET/POST /api/backup/test`, `POST /api/settings/discord/test?target=admin`.

## Nicht enthalten

Start eines echten Minecraft-Servers mit der Testwelt; bestehende Meldungen (z. B. Backup fehlgeschlagen) auf den Admin-Channel umziehen.
