# Dropbox verbinden (geführter Dialog) — Design

Stand: 2026-12-19 · Branch `feature/dropbox-connect` · Vault: „MSM – Benachrichtigungen & Integrationen"

## Ziel

Statt curl-Befehle abzutippen, führt ein Dialog im Einstellungen-Tab durch die Verknüpfung: Link öffnen, bei Dropbox freigeben, Code einfügen — MSM tauscht den Code selbst gegen den Refresh-Token und speichert ihn.

## Ablauf (4 Schritte, Fortschrittsbalken)

1. **App:** Checkliste der Rechte (`files.content.write/read`, `sharing.write/read`), App-Key + App-Secret (vorausgefüllt, falls gespeichert).
2. **Freigeben:** Knopf öffnet `https://www.dropbox.com/oauth2/authorize?client_id=<key>&response_type=code&token_access_type=offline` in neuem Tab.
3. **Code:** einfügen → `POST /api/settings/dropbox/connect {appKey, appSecret, code}` → Server tauscht den Code (`grant_type=authorization_code`), prüft Rechte, fragt Konto ab und speichert **erst bei Erfolg** App-Key, Secret und Refresh-Token. Leere Key/Secret = gespeicherte Werte.
4. **Fertig:** „✔ Verbunden mit Dropbox-Konto …".

Fehler tragen den Schritt, zu dem der Dialog zurückspringt (`dropbox.LinkError.Step`): `app` (Key/Secret falsch, Rechte fehlen), `code` (abgelaufen/benutzt), `network`. Bei Fehlern bleiben die alten Zugangsdaten unverändert; Audit ohne Werte.

## Nicht gebaut

- **Laufzeit einstellbar:** Der Refresh-Token von Dropbox läuft nie ab (gilt bis zum Trennen der App); der Zugriffs-Token gilt fest 4 h und wird von MSM erneuert. Nichts einzustellen.
- **Automatischer Rücksprung von Dropbox:** Redirect-URIs nur für `https` oder `localhost`, das Dashboard läuft per `http://LAN-IP` — daher Code kopieren.

## Tests

`dropbox.Exchange` gegen Fake (ok, Code abgelaufen, falsche App, fehlende Rechte, fehlende Eingaben, nicht erreichbar); API-Route (Fehler speichert nichts und liefert `step`, Fallback auf gespeicherte Key/Secret, Erfolg speichert alle drei). Live im Mock gegen echtes Dropbox mit Dummy-App: Rücksprung auf Schritt 1 mit „App-Key oder App-Secret falsch".
