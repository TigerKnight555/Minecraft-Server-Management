# MC-Update: Zielversion wählen — Design

Stand: 2026-12-19 · Branch `feature/mc-target-version` · Vault: „MSM – MC-Zielversion"

## Ziel

Der Versions-Check (Mods-Tab „Jetzt prüfen", Kachel „MC-Update") prüfte bisher fest die neueste Minecraft-Release, und „Jetzt updaten" durfte nur genau dorthin springen. Der Admin soll die Zielversion wählen können — Standard bleibt die neueste.

## Backend

- `WatchStatus.Candidates []string`: alle Releases (`type == "release"`) aus dem Mojang-Manifest, die neuer sind als die laufende Version, neueste zuerst. Steht die laufende Version nicht im Manifest, enthält die Liste nur die neueste Release. Keine Snapshots, kein Downgrade.
- `WatchStatus.TargetVersion`: die geprüfte Version. Loader, Server-/Client-Mods, Nachzügler, Basis-Pack und Java-Anforderung beziehen sich auf sie. `LatestVersion` bleibt die neueste Release, `NewerAvailable` = neueste ≠ laufende.
- `Watcher.Check(ctx, current, target)`: `target == ""` → neueste. Ein `target`, das nicht in `Candidates` steht, ergibt `ErrUnknownTarget`.
- Der Watcher merkt sich die gewählte Zielversion im Speicher (`SetTarget`/`Target`). Der tägliche Lauf prüft sie, solange sie Kandidat ist; sonst (Update erledigt, Version veraltet) wird die Wahl verworfen und die neueste geprüft. MSM-Neustart → Wahl weg → neueste.
- `POST /api/version-watch/check` nimmt optional `{"version":"…"}`. Unbekannte Version → 400. Erfolgreich geprüft → Wahl merken (gleich der neuesten → Wahl löschen).
- Upgrade-Sperre (`upgrade.checkLocked`) und `clientStragglers` vergleichen mit `TargetVersion` statt `LatestVersion`. Alle übrigen Sperren bleiben.
- Nach einem erfolgreichen Update (`OnSuccess`) wird die Wahl gelöscht und die neueste geprüft.
- Discord „Version bereit" nur, wenn `TargetVersion == LatestVersion` — eine manuell gewählte ältere Version ist Admin-Sache.

## UI

- Mods-Tab: Auswahlliste mit `candidates` neben „Jetzt prüfen" (Vorauswahl: geprüfte Zielversion, sonst neueste; Eintrag der neuesten mit „(neueste)"). Ohne Kandidaten keine Liste.
- Bereitschaftszeile, Basis-Pack-Hinweis und Kachel zeigen die Zielversion; weicht sie von der neuesten ab, zusätzlich „neueste: …". „Jetzt updaten" nutzt `targetVersion`.

## Tests

- Kandidaten: nur Releases, nur neuer als laufend, Reihenfolge; laufende Version unbekannt → nur neueste.
- Check mit Ziel prüft Loader/Mods/Java/Basis-Pack für genau diese Version; unbekanntes Ziel → `ErrUnknownTarget`.
- Keine Discord-Meldung bei älterem Ziel.
- Upgrade-Sperre gegen `TargetVersion`.
- API: Ziel übernehmen, unbekannt → 400.
