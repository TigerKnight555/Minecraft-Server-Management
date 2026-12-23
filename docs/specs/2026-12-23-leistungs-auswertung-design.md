# Leistungs-Auswertung — Design

Stand: 2026-12-23 · Branch `feature/perf-report` · Vault: „MSM – Leistung"

Oben im Tab „Leistung": Ergebnis mit Rat, Werte nach Spielerzahl, Vergleich vor und nach einer Änderung. Code: `internal/perfreport` (reine Auswertung), `internal/storage/perf.go`, `web/src/lib/PerfReport.svelte`.

## Daten

`perf_minutes`: jede Minute mit Spielern (Spielerzahl, Server-Thread, MSPT), ein Jahr lang. Gefüllt aus `samples_minute` beim Öffnen der Auswertung und vor jedem stündlichen Löschen, beim ersten Mal mit allen vorhandenen Minuten. Einzelne Minuten statt Stundenwerten: nur so ist der Median genau, und Minuten mit Spielern sind wenige.

## Auswertung

- Werte sind Mediane je Spielerzahl. Unter 30 Minuten: „wenig Daten", zählt nicht fürs Ergebnis.
- Überlastet: Server-Thread ab 95 % oder MSPT ab 50 ms. Knapp: ab 80 % oder 40 ms.
- Zeitraum: 30 Tage, höchstens aber bis zur letzten Änderung zurück. Ältere Werte beschreiben den jetzigen Stand nicht.
- Rat: Sichtweite über 10 oder Simulationsweite über 8 → senken, mit Knopf zum Tab „Server". Schon niedrig → spark. In Docker festgelegt → Hinweis statt Knopf. Tick lang bei freiem Server-Thread → Verweis aufs Lag-Protokoll.
- MSM stellt nichts von selbst um und schickt keine Meldung.

## Vergleich

- Änderungen kommen aus dem Audit (`server.props`), nur Sicht- und Simulationsweite. Nicht übernommene (`server.props.failed`) fehlen.
- Vorher reicht bis zur vorigen Änderung zurück, nachher bis zur nächsten. Die ersten 10 Minuten danach zählen nicht (Vorwarnung, Neustart).
- Änderungen mit weniger als 30 gespielten Minuten dazwischen gelten als eine.
- Besser/schlechter ab 10 % Unterschied.

## API

`GET /api/perf/report?change=ID` (ohne ID: neueste Änderung)
