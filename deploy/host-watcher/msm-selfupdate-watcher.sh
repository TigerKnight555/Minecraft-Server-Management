#!/bin/sh
# MSM Host-Watcher: aktualisiert MSM selbst auf einen Release-Tag — mit
# Rückweg: Startet die neue Version nicht sauber, kommen altes Image, alter
# Repo-Stand und die Datenbank-Kopie von vor dem Update zurück.
# Fähigkeiten: git fetch/checkout im Repo, docker build/up nur für msm.
# Test: scripts/test-selfupdate.sh
SIGNAL_FILE="${MSM_SIGNAL_FILE:?nicht gesetzt — kommt aus dem systemd-Unit (deploy/host-watcher/install.sh)}"
REPO_DIR="${MSM_REPO_DIR:?nicht gesetzt — kommt aus dem systemd-Unit (deploy/host-watcher/install.sh)}"
SIGNAL_DIR=$(dirname "$SIGNAL_FILE")
STATE_DIR="${MSM_STATE_DIR:-/var/lib/msm-selfupdate}"
LOG="${MSM_UPDATE_LOG:-/var/log/msm-selfupdate.log}"
NAME="${MSM_CONTAINER:-msm}"                # Container- und Image-Name
HEALTH_TIMEOUT="${MSM_HEALTH_TIMEOUT:-180}" # so lange darf der Start dauern
STABLE_FOR="${MSM_STABLE_FOR:-20}"          # danach ohne Neustart durchhalten
JOURNAL="$STATE_DIR/journal"                # existiert nur während eines Updates
PATCH="$STATE_DIR/local.patch"
DB_COPY=update-backup.db                    # legt MSM vor der Anforderung an

[ -f "$SIGNAL_FILE" ] || exit 0

say() { logger -t msm-host-watcher "$1"; echo "$(date '+%F %T') $1" >>"$LOG"; }

# Rückmeldung an MSM. mktemp + mv: das Verzeichnis ist für MSM schreibbar,
# root darf dort keinem untergeschobenen Link folgen.
report() { # $1=state  $2=text
  tmp=$(mktemp "$SIGNAL_DIR/.result.XXXXXX") || return
  printf 'state=%s\nfrom=%s\nto=%s\ntime=%s\nmessage=%s\n' \
    "$1" "$OLD_NAME" "$TAG" "$(date +%s)" "$2" >"$tmp"
  chmod 644 "$tmp"
  mv -fT "$tmp" "$SIGNAL_DIR/selfupdate.result"
}

data_dir() { # Host-Pfad des /data-Volumes
  docker inspect -f '{{range .Mounts}}{{if eq .Destination "/data"}}{{.Source}}{{end}}{{end}}' "$NAME" 2>/dev/null
}

finish() { # $1=state  $2=text
  say "Selbst-Update auf $TAG: $1 — $2"
  report "$1" "$2"
  data=$(data_dir)
  [ -n "$data" ] && rm -f "${data:?}/${DB_COPY:?}"
  rm -f "${PATCH:?}" "${JOURNAL:?}"
  # zuletzt: solange die Anforderung da ist, startet systemd uns erneut
  rm -f "${SIGNAL_FILE:?}"
  [ "$1" = ok ]
  exit $?
}

as_owner() { runuser -u "$OWNER" -- "$@"; }

status() { # -> "<zustand> <neustarts> <health>"
  docker inspect -f '{{.State.Status}} {{.RestartCount}} {{if .State.Health}}{{.State.Health.Status}}{{end}}' "$NAME" 2>/dev/null
}

# wartet, bis der Healthcheck grün ist UND der Container danach stabil bleibt
healthy() {
  waited=0
  while [ "$waited" -lt "$HEALTH_TIMEOUT" ]; do
    set -- $(status)
    if [ "${2:-0}" -ge 3 ]; then
      WHY="MSM stürzt beim Start immer wieder ab"
      return 1
    fi
    if [ "${1:-}" = running ] && [ "${3:-}" = healthy ]; then
      count=$2
      sleep "$STABLE_FOR"
      set -- $(status)
      [ "${1:-}" = running ] && [ "${2:-}" = "$count" ] && [ "${3:-}" = healthy ] && return 0
    fi
    sleep 3
    waited=$((waited + 3))
  done
  WHY="MSM antwortet nach $HEALTH_TIMEOUT Sekunden nicht"
  return 1
}

restore_repo() {
  as_owner git checkout -f "$OLD_REF" >>"$LOG" 2>&1 || say "WARNUNG: Repo ließ sich nicht auf $OLD_REF zurückstellen"
  if [ -s "$PATCH" ]; then
    as_owner git apply - <"$PATCH" >>"$LOG" 2>&1 || say "WARNUNG: eigene Änderungen im Repo nicht wiederhergestellt (Kopie steht in $LOG)"
  fi
}

rollback() { # $1=Grund
  say "Selbst-Update auf $TAG gescheitert ($1) — zurück auf $OLD_NAME"
  docker logs --tail 40 "$NAME" >>"$LOG" 2>&1
  restore_repo
  docker tag "$OLD_IMAGE" "$NAME:latest" >>"$LOG" 2>&1
  if [ "$SWAPPED" = 1 ]; then
    docker compose stop -t 20 msm >>"$LOG" 2>&1
    data=$(data_dir)
    if [ -n "$data" ] && [ -f "$data/$DB_COPY" ]; then
      # -wal/-shm gehören zur Datenbank der neuen Version
      rm -f "${data:?}/msm.db-wal" "${data:?}/msm.db-shm"
      mv -fT "$data/$DB_COPY" "$data/msm.db"
    fi
  fi
  docker compose up -d --no-deps --no-build msm >>"$LOG" 2>&1
  if healthy; then
    finish rolledback "$1. Es läuft wieder $OLD_NAME."
  fi
  finish broken "$1. Auch $OLD_NAME startet nicht sauber: $WHY. Bitte auf dem Server nachsehen ($LOG)."
}

TAG=$(head -n1 "$SIGNAL_FILE" | tr -d '[:space:]')
OLD_NAME=""
SWAPPED=0
mkdir -p "$STATE_DIR"
chmod 700 "$STATE_DIR"

cd "$REPO_DIR" || { say "Repo-Verzeichnis fehlt: $REPO_DIR"; rm -f "${SIGNAL_FILE:?}"; exit 1; }
OWNER=$(stat -c '%U' .git)

# Stromausfall oder Reboot mitten im Update: ungeprüften Stand zurücknehmen
if [ -f "$JOURNAL" ]; then
  { read -r TAG; read -r OLD_REF; read -r OLD_NAME; read -r OLD_IMAGE; read -r SWAPPED; } <"$JOURNAL"
  tries=0 # direkt nach dem Booten ist Docker evtl. noch nicht da
  while ! docker info >/dev/null 2>&1 && [ "$tries" -lt 60 ]; do sleep 2; tries=$((tries + 1)); done
  rollback "Das Update wurde unterbrochen"
fi

if [ -z "$(find "$SIGNAL_FILE" -mmin -10 2>/dev/null)" ]; then
  rm -f "${SIGNAL_FILE:?}"
  say "Veraltete selfupdate.request ignoriert und entfernt"
  exit 0
fi

case "$TAG" in
  ''|-*|*[!0-9A-Za-z._-]*)
    rm -f "${SIGNAL_FILE:?}"
    say "Selbst-Update abgelehnt: ungültiger Tag"
    exit 1
    ;;
esac

# als Repo-Besitzer fetchen/checkouten, damit Ownership + Credentials stimmen
OLD_REF=$(as_owner git symbolic-ref -q --short HEAD || as_owner git rev-parse HEAD)
OLD_NAME=$(as_owner git describe --tags --always 2>/dev/null)
OLD_IMAGE=$(docker inspect -f '{{.Image}}' "$NAME" 2>/dev/null)
[ -n "$OLD_IMAGE" ] || finish failed "Der laufende MSM-Container wurde nicht gefunden. Es wurde nichts verändert."

report running "Neue Version wird geladen"
timeout 300 runuser -u "$OWNER" -- git fetch --tags origin >>"$LOG" 2>&1
as_owner git rev-parse -q --verify "refs/tags/$TAG" >/dev/null 2>&1 ||
  finish failed "Die Version $TAG ließ sich nicht laden (Internet?). Es läuft weiter $OLD_NAME."

# eigene Änderungen an versionierten Dateien verwirft checkout -f
as_owner git diff HEAD >"$PATCH" 2>/dev/null
[ -s "$PATCH" ] && { say "Eigene Änderungen im Repo, die das Update verwirft:"; cat "$PATCH" >>"$LOG"; }

docker tag "$OLD_IMAGE" "$NAME:previous" >>"$LOG" 2>&1 # vor docker prune schützen
journal() { printf '%s\n%s\n%s\n%s\n%s\n' "$TAG" "$OLD_REF" "$OLD_NAME" "$OLD_IMAGE" "$1" >"$JOURNAL"; sync "$JOURNAL"; }
journal 0

as_owner git checkout -f "$TAG" >>"$LOG" 2>&1 || rollback "Die Dateien der Version $TAG ließen sich nicht bereitstellen"
say "MSM-Selbst-Update: Stand $TAG ausgecheckt, baue neu"
report running "Neue Version wird gebaut"
# die alte Version läuft währenddessen weiter
if ! timeout 1800 docker compose build msm >>"$LOG" 2>&1; then
  restore_repo
  docker tag "$OLD_IMAGE" "$NAME:latest" >>"$LOG" 2>&1
  finish failed "Die neue Version ließ sich nicht bauen. Es läuft weiter $OLD_NAME."
fi

report running "Neue Version startet und wird geprüft"
journal 1
SWAPPED=1
# --no-deps: msm hängt von mc-fabric ab — ohne den Schalter darf Compose
# mc-fabric mit neu erstellen (Server-Neustart ohne Vorwarnung, ggf. mit
# einer abweichenden MC_VERSION aus der .env = ungewolltes Welt-Upgrade)
docker compose up -d --no-deps --no-build msm >>"$LOG" 2>&1 || rollback "Der neue Container ließ sich nicht starten"
healthy || rollback "$WHY"
finish ok "Die neue Version läuft."
