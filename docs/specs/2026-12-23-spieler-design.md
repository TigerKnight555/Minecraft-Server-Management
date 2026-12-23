# Spieler — Design

Stand: 2026-12-23 · Branch `feature/players` · Vault: „MSM – Spieler"

Tab „Spieler": Whitelist, Operatoren, Kicken und Sperren. Code: `internal/players`, `web/src/lib/Players.svelte`.

## Lesen

MSM liest `whitelist.json`, `ops.json`, `banned-players.json`, die Spielstände, `usercache.json` und `white-list` aus `server.properties`. Wer online ist, sagt der Befehl `list`; antwortet er nicht, zeigt der Tab die Listen gesperrt an.

Spielstände ohne bekannten Namen werden nur gezählt: Minecraft nimmt in seinen Befehlen keine UUID an (Test mit 26.3).

## Ändern

Über die Befehle des Servers (RCON). Er speichert die Listen selbst und sofort, MSM braucht keine neuen Rechte. Nach jeder Änderung liest MSM die Datei nach und meldet einen Fehler, wenn sie nicht stimmt. Kicken steht in keiner Datei, dort zählt die Antwort.

- Namen: Buchstaben, Ziffern, `_`, höchstens 16 Zeichen, vorn ein Punkt erlaubt (Bedrock über Floodgate). Selektoren wie `@a` kommen nicht durch.
- Gründe: eine Zeile, höchstens 100 Zeichen.

## Whitelist einschalten

Der Tab nennt vorher alle bekannten Spieler, die nicht darauf stehen, und bietet an, sie einzutragen. Klappt das bei einem nicht, bleibt die Whitelist aus, damit niemand versehentlich ausgesperrt ist.

## Nicht dabei

IP-Sperren, Sperren auf Zeit, abgestufte Operator-Rechte.

## API

- `GET /api/players`
- `POST /api/players` `{action, name, reason, add}`; Aktionen: `whitelist-add`, `whitelist-remove`, `op`, `deop`, `kick`, `ban`, `pardon`, `whitelist-on` (mit `add`), `whitelist-off`

Jede Änderung steht im Audit, Discord bleibt still.
