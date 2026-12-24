# Wartungspaket, Startfehler, Diagnose, „Was ist neu" — Design

Stand: 2026-12-24 · Branch `feature/maintenance` · Vault: „MSM – Wartung und Startfehler"

## Sicherheit und Anmeldung

- Go 1.26.12 in `go.mod` und fest im `Dockerfile`. Der bewegliche Tag `1.26-alpine` nimmt ein schon geladenes, älteres Image. Beide Stellen zusammen anheben.
- Prüfen: `go run golang.org/x/vuln/cmd/govulncheck@latest ./...` und `npm audit` in `web/`.
- Eine richtige Anmeldung setzt den Zähler der Fehlversuche zurück. Fünf falsche in 15 Minuten sperren weiterhin.
- Anmeldungen überstehen MSM-Neustarts (`auth.sessions` in `app_state`). Gespeichert sind nur Prüfsummen der Tokens. Sie gelten 12 Stunden und nur für das Passwort, mit dem sie entstanden sind.

## Startfehler („Was ist los?")

`internal/api/startproblem.go`, `internal/upgrade/diagnose.go`. Antwortet Minecraft nicht:

- Erster Start, jünger als 10 Minuten: wie bisher „antwortet nicht", ohne Suche.
- Danach, bei gestopptem Container oder nach automatischen Neustarts durch Docker: Log des letzten Laufs auswerten.
- Neu erkannt: fehlender Mod, falsche Version (mit Name des Mods), Absturz eines Mods beim Start. Muster aus echten Fehlstarts mit 26.2 und Loader 0.20.1.
- Dazu die Änderungen der letzten 24 Stunden: Server-Mods (Dateizeit), Fabric-Loader, Server-Einstellungen, MC-Update, Mod-Rollback.
- Ein einzelner Neustart ohne erkannte Ursache zählt nicht als Absturz, das kann `/stop` gewesen sein.

## Diagnose-Bericht

`GET /api/diagnostics`, Knopf unter „Einstellungen". Textdatei mit Versionen, Hinweisen, Einstellungen, Containern, Mods, Leistung, Routinen, Audit, Logs und letztem Absturzbericht.

- Verdeckt über den ganzen Text: alle eingerichteten Zugangsdaten, Webhooks, Zugangsdaten in URLs, IP-Adressen.
- Umgebungsvariablen von mc-fabric nur aus einer Positivliste, sonst nur der Name.
- `diagnose.sh` bleibt für den Fall, dass MSM selbst nicht läuft.

## „Was ist neu"

Release-Texte zwischen laufender und neuester Version von GitHub, vor dem Update aufklappbar. Angezeigt als Text, nie als HTML. Ohne sie geht das Update genauso.

## Nicht gebaut

Welt vorab erzeugen (Chunky): Entscheidung des Nutzers. Neue Biome kommen nur in noch nicht erzeugte Gebiete; je mehr vorab erzeugt ist, desto weiter müssten die Spieler nach einem MC-Update laufen.
