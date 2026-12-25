# MSM — Minecraft Server Management

Web-Dashboard zur Verwaltung eines selbst gehosteten Minecraft-Servers auf
Docker-Basis ([itzg/minecraft-server](https://github.com/itzg/docker-minecraft-server)).
Monitoring, Backups, Mod-Updates, Minecraft-Versionswechsel und
Discord-Benachrichtigungen laufen über eine Weboberfläche statt über SSH
und Einzelskripte.

## Hintergrund

Ich betreibe einen Minecraft-Server für Freunde auf einem Homeserver. Die
Verwaltung bestand ursprünglich aus mehreren Bash-Skripten und Cron-Jobs:
ein nächtlicher Host-Reboot, rsync-Backups aufs NAS, Mod-Updates von Hand
über die Modrinth-Webseite. Das hatte drei Probleme:

1. **Keine Sichtbarkeit.** Ob der Server läuft, wie viel RAM er braucht oder
   warum er nachts weg war, ließ sich nur per SSH herausfinden.
2. **Riskante Backups.** Das Skript löschte das alte Vollbackup, bevor das
   neue geschrieben war. Ein Ausfall zum falschen Zeitpunkt hätte die
   Sicherung gekostet.
3. **Handarbeit.** Mod-Updates bedeuteten: jede Mod einzeln prüfen,
   herunterladen, per scp auf den Server kopieren, neu starten, testen.

Vorhandene Panels wie Pterodactyl oder Crafty waren für den Zweck zu
schwergewichtig, passten nicht zum bestehenden Docker-Setup und decken die
Minecraft-spezifischen Abläufe (Modrinth-Abgleich, konsistente Backups der
Welt, Verteilung der Client-Mods an die Spieler) nicht ab. MSM ersetzt die
Skripte durch ein einzelnes Go-Binary mit eingebauter Weboberfläche; der
gesamte Stack benötigt unter 150 MB RAM.

## Entwicklung mit Claude

Dieses Projekt wurde zusammen mit **Claude** (Anthropic) entwickelt.
Konzept, Anforderungen und Entscheidungen stammen von mir; der Großteil des
Codes wurde von Claude geschrieben und von mir im laufenden Betrieb auf dem
Homeserver getestet.

## Funktionen

- **Dashboard:** Live-Status von Server, Spielern, TPS, RAM/CPU,
  Internetqualität, NAS und Containern; Verlaufs-Charts, Live-Logs,
  RCON-Konsole, Audit-Log; die Version des Fabric-Loaders samt Eintrag im
  Audit-Log, wenn der Server beim Start einen neuen geholt hat
- **Leistung:** zeigt, warum der Server laggt — Auslastung der Java-Threads
  (vor allem des Server-Threads, der die Spielwelt auf einem Kern rechnet),
  echter Heap und GC-Pausen aus dem GC-Log der JVM, MSPT; Graphen über
  1 h / 6 h / 24 h. Jeder Lag landet mit Auslöser, Spielerzahl, Top-Threads
  und wahrscheinlicher Ursache im Lag-Protokoll (30 Tage) — auch wenn
  niemand zuschaut. Dafür fragt MSM den MC-Status (spark-TPS/Tick per RCON)
  dauerhaft alle 10 s ab, auch ohne offenes Dashboard. Das GC-Log braucht
  ein vorhandenes `<MC_DATA_PATH>/logs` (siehe INSTALL.md)
- **Leistungs-Auswertung:** sagt im Tab „Leistung", ab wie vielen Spielern der
  Server überlastet ist, und schlägt passende Werte für Sichtweite und
  Simulationsweite vor. Nach einer Änderung zeigt sie im Vergleich bei gleicher
  Spielerzahl, ob es geholfen hat; Minuten mit Spielern bleiben dafür ein Jahr
- **Startfehler im Klartext:** startet Minecraft nicht, nennt „Was ist los?" die
  Ursache aus dem Log (z. B. welcher Mod fehlt oder nicht passt) und was sich in
  den letzten 24 Stunden geändert hat
- **Diagnose-Bericht:** Textdatei für die Fehlersuche per Knopf in den
  Einstellungen; Zugangsdaten und IP-Adressen sind verdeckt
- **„Was ist los?":** ganz oben im Dashboard steht, was gerade Aufmerksamkeit
  braucht (Ausfall, überfälliges Backup, Lags, volle Platte, Updates), mit
  Sprung zum passenden Tab
- **Meldungen nach Wunsch:** Warnschwellen sind einstellbar, und je Art der
  Discord-Meldung lässt sich wählen, ob Spieler, nur der Admin, beide oder
  niemand sie bekommt
- **Routinen:** zeitgesteuerte Abläufe (Cron) für Backups, Host-Reboots,
  angekündigte Neustarts mit Spieler-Countdown und RCON-Befehle; mit
  Bedingungen wie „überspringen, wenn Spieler online" oder „auf leeren
  Server warten". Verpasste Backups holt MSM nach, sobald 10 Minuten
  niemand spielt.
- **Spieler:** Whitelist, Operatoren, Kicken und Sperren im Dashboard. Vor dem
  Einschalten der Whitelist zeigt MSM, wen sie aussperren würde.
- **Server-Bild:** Bild für die Serverliste auswählen; MSM schneidet es auf
  64 × 64 Pixel zu, es gilt ab dem nächsten Neustart
- **Server-Einstellungen:** Schwierigkeit und Spielregeln sofort ändern;
  Spielerzahl, Servertext, Sichtweite und weitere Werte mit angekündigtem
  Neustart. Startet Minecraft damit nicht, gelten wieder die alten Werte.
- **Backups:** restic aufs NAS, ausgeführt bei gestopptem Server (dadurch
  garantiert konsistent), dedupliziert und verschlüsselt; Aufräumen nur
  nach bestandenem Integritäts-Check; Wiederherstellung einzelner
  Spielerstände oder der ganzen Welt aus einem wählbaren Zeitpunkt, mit
  Rückweg zur vorherigen Welt; monatlicher Restore-Test,
  dessen Meldungen nur der Admin bekommt; auf Wunsch eine zweite Kopie auf
  einem weiteren Laufwerk, aus der MSM auch bei ausgefallenem NAS
  wiederherstellt
- **Mod-Verwaltung:** Update-Prüfung gegen Modrinth per Datei-Hash, Staging
  mit Verifikation, Rollback; getrennte Profile für Server-Mods und das
  Client-Paket
- **Minecraft-Versionswechsel:** das Dashboard zeigt an, sobald der
  Fabric-Loader und alle Server-Mods eine neue Version unterstützen; der
  Wechsel selbst ist ein Klick und läuft automatisch ab, inklusive
  vorherigem Backup als Rollback-Punkt; die Zielversion ist wählbar
  (Standard: die neueste Release)
- **Client-Paket:** die Mods für die Spieler werden als ZIP zu Dropbox
  hochgeladen, der Download-Link wird in den Discord-Channel gepostet.
  Zusätzlich kann das Client-Paket als Version eines eigenen
  Modrinth-Modpacks veröffentlicht werden (Upload nach Neustarts und
  Minecraft-Updates automatisch, sonst per Knopf im Mods-Tab); die Spieler
  klicken dann in der Modrinth App nur noch auf „Update". Einrichtung
  (Projekt anlegen, Token eintragen) laut Anleitung im Einstellungen-Tab;
  die Versionsnummer folgt MAJOR = Minecraft-Version, MINOR = Loader oder
  Inhalt, PATCH = Mod-Updates. Das Client-Paket kann außerdem auf einem
  Basis-Modpack von Modrinth (z. B. Fabulously Optimized) aufbauen: der
  Admin ergänzt eigene Mods, schaltet Pack-Mods ab und wählt, welche
  Pack-Configs mitgeliefert werden; das Pack wird per Klick als Ganzes
  aktualisiert und beim Minecraft-Update automatisch auf die passende
  Version umgestellt (ohne passende Version wird das Update verweigert).
  Pack-Configs werden ohne Sicherung geschrieben; Quelle ist immer das
  Pack (Neu laden/Übernehmen stellt sie wieder her). Rollback setzt
  Configs nicht zurück
- **Autoversand abschaltbar:** im Einstellungen-Tab „Client-Paket
  automatisch verschicken" (Standard an). Aus: MSM verschickt ein
  geändertes Client-Paket weder nach Neustarts noch nach Minecraft-Updates;
  die Mod-Neuigkeiten sagen „Das neue Mod-Paket verteilt der Admin", der
  Versand läuft dann nur über „Veröffentlichen" im Mods-Tab
- **Discord-Benachrichtigungen:** verständlich formuliert; Erfolgsmeldungen
  nur, wenn Spieler betroffen waren, Fehler und Ausfälle immer
- **Wartungsfenster:** geplante Auszeiten mit Ankündigung (1 h und 5 min
  vorher), automatischem Stopp/Start und stummgeschalteten Alarmen
- **Wächter:** Crash-Erkennung mit Report-Ausschnitt, Alarm bei
  unerwartetem Ausfall, Internet-Überwachung mit Entprellung,
  Schwellwerte für Festplatte und RAM
- **Selbst-Update:** MSM prüft auf neue Release-Tags und aktualisiert sich
  auf Klick aus dem Dashboard; startet die neue Version nicht sauber, kommt
  die vorherige von selbst zurück

Sicherheitsmodell: MSM selbst hat keine Rechte auf dem Host. Der
Docker-Zugriff läuft über einen Socket-Proxy, der nur Lesen sowie
Start/Stopp/Neustart erlaubt. Die drei privilegierten Aktionen
(Host-Reboot, Versionswechsel, Selbst-Update) übernehmen kleine
systemd-Watcher mit jeweils genau einer Fähigkeit. Das Dashboard ist nur im
LAN erreichbar und durch einen Login geschützt.

## Architektur

```
Browser ──REST/SSE──▶ msm (Go + Svelte, ein Binary, :8080 LAN-only)
                       ├──▶ socket-proxy ──▶ docker.sock (lesen + start/stop/restart)
                       ├──▶ Minecraft (Query/RCON)     ├──▶ /proc (Host-Metriken)
                       ├──▶ Modrinth / Mojang / Discord / Dropbox / GitHub
                       └──▶ Signaldateien ──▶ systemd-Watcher (Reboot/Upgrade/Selbst-Update)
                       + vordefinierte restic-Container für Backup und Restore
```

Go-Backend mit eingebettetem Svelte-Frontend und SQLite, Deployment per
Docker Compose. Integrationen werden im Dashboard konfiguriert
(Tab „Einstellungen"), die Grundeinrichtung übernimmt ein interaktives
Installationsskript.

## Installation

```sh
git clone https://github.com/TigerKnight555/Minecraft-Server-Management.git ~/Minecraft-Server-Management
cd ~/Minecraft-Server-Management
bash install.sh
```

Das Skript fragt alle nötigen Werte ab und erklärt jeweils, woher sie
kommen. Die vollständige Anleitung — inklusive Backup-Einrichtung,
Sicherheitshinweisen und Fehlersuche — steht in **[INSTALL.md](INSTALL.md)**.

## Entwicklung

Branching nach Gitflow: `feature/*`-Branches gehen von `develop` ab,
Releases laufen über `release/*` nach `main` und werden dort mit
Semver-Tags (`vX.Y.Z`) versehen, dringende Korrekturen über `hotfix/*`.
Details zum Entwicklungs-Setup (inklusive Mock-Modus ohne Docker und
Minecraft) in [INSTALL.md](INSTALL.md#entwicklung).

Bei jedem Push laufen auf GitHub alle Tests samt Race-Detektor, eine Suche
nach bekannten Sicherheitslücken und ein Start des fertigen Images
([tests.yml](.github/workflows/tests.yml)). Veröffentlicht wird dabei nichts.

## Unterstützung

Wer das Projekt unterstützen möchte:
[buymeacoffee.com/knvt](https://buymeacoffee.com/knvt)

## Lizenz

MIT mit Commons Clause — siehe [LICENSE](LICENSE). Kurz zusammengefasst:

- Erlaubt: nutzen, verändern, weitergeben — privat und kommerziell (etwa
  für den Server eines Vereins oder Unternehmens)
- Nicht erlaubt: MSM selbst zu verkaufen, also die Software oder einen
  Dienst, dessen Wert im Wesentlichen aus MSM besteht, gegen Entgelt
  anzubieten

Keine Gewährleistung; Betrieb auf eigene Verantwortung.
