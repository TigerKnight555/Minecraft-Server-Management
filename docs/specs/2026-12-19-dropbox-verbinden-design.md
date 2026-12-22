# Dropbox verbinden (geführter Dialog) — Design

Stand: 2026-12-22 (überarbeitet) · Branch `feature/dropbox-connect` · Vault: „MSM – Benachrichtigungen & Integrationen"

## Ziel

MSM nimmt dem Nutzer beim Verbinden alles ab, was Dropbox zulässt: kein curl, kein App-Secret, kein Refresh-Token, kein „Speichern".

## Ablauf

1. **App** (nur beim ersten Mal): Dropbox-App anlegen, vier Rechte anhaken, App-Key einfügen. Ist ein App-Key gespeichert, startet der Dialog direkt bei Schritt 2.
2. **Freigeben:** „Dropbox öffnen" → erlauben → Code kopieren → einfügen. Das Einfügen verbindet automatisch.
3. **Fertig:** Kontoname.

## Technik

- **PKCE statt App-Secret:** `POST /api/settings/dropbox/start {appKey}` liefert Freigabe-Link + Verifier (serverseitig erzeugt, weil `crypto.subtle` im Browser nur über https verfügbar ist). `POST …/connect {appKey, verifier, code}` tauscht den Code, prüft die Rechte, löst den Refresh-Token einmal probeweise ein und speichert erst dann.
- `settings.dropbox.pkce = "1"` kennzeichnet einen Dialog-Zugang: gilt ohne Secret, ein Secret aus der `.env` wird ignoriert (kann zu einer anderen App gehören). Änderungen von Hand löschen die Marke. Alte Zugänge mit Secret laufen unverändert weiter.
- Fehler tragen den Schritt: `app` (App-Key, Rechte, „Allow public clients" aus), `code` (Feld wird geleert), `network` (Code bleibt stehen, erneut versuchen). Bei Fehlern bleibt der alte Zugang.
- Nach Erfolg übernimmt der Einstellungen-Tab nur die Dropbox-Felder; ungespeicherte Eingaben in anderen Feldern bleiben.

## Grenzen

- **Kein automatischer Rücksprung:** Redirect-URIs nur `https` oder `localhost`; das Dashboard läuft über `http://LAN-IP`.
- **Laufzeit:** Ohne Angabe gilt der Refresh-Token unbegrenzt. Dropbox kennt optional `refresh_token_expiration_seconds` zum Verkürzen; nicht eingebaut, weil „so lang wie möglich" gewünscht ist.
- **App anlegen** bleibt Handarbeit. Eine mitgelieferte MSM-App würde auch das ersparen (Entwicklungsstatus: bis 500 Nutzer, ab 50 Freigabe durch Dropbox nötig) — nicht gebaut.
