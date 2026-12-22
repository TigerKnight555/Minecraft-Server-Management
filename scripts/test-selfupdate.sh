#!/bin/bash
# Spielt das Selbst-Update samt Rückweg mit echtem Docker und git durch —
# mit einem Mini-Container statt MSM, eigenem Namen und eigenem Verzeichnis.
# Ein laufendes MSM bleibt unberührt. Aufruf (als root): scripts/test-selfupdate.sh
set -u
WATCHER="$(cd "$(dirname "$0")/.." && pwd)/deploy/host-watcher/msm-selfupdate-watcher.sh"
ROOT=$(mktemp -d /var/tmp/msm-updtest.XXXXXX)
chmod 755 "$ROOT"

app() { # $1=Verhalten der Version  $2=Name  $3=Inhalt für die Datenbank
  cat > Dockerfile <<D
FROM python:3.13-alpine
RUN $([ "$1" = nobuild ] && echo false || echo true)
RUN echo '$3' > /version
CMD ["sh", "-c", "$(case $1 in
    crash) echo "echo '$3' > /data/msm.db; exit 1" ;;
    mute) echo "echo '$3' > /data/msm.db; sleep 9999" ;;
    *) echo "[ -f /data/msm.db ] || echo '$3' > /data/msm.db; touch /tmp/ok; sleep 9999" ;;
  esac)"]
D
  cat > docker-compose.yml <<C
services:
  msm:
    build: .
    image: $2:latest
    container_name: $2
    restart: unless-stopped
    init: true
    volumes: ["data:/data"]
    healthcheck: {test: ["CMD", "test", "-f", "/tmp/ok"], interval: 1s, retries: 2}
volumes:
  data:
C
}

scenario() { # $1=Name  $2=Verhalten v2  $3=erwarteter Zustand  $4=erwartete Version  $5=erwartete DB
  local n="msmupd-$1" d="$ROOT/$1" err=""
  export COMPOSE_PROJECT_NAME="$n" # sonst teilen sich alle das Projekt „repo"
  mkdir -p "$d/signal" "$d/origin" && cd "$d/origin" || return
  git init -q -b main . && git config user.email t@example.com && git config user.name t
  app ok "$n" v1; echo eins > notiz; git add -A; git commit -qm v1; git tag v1.0.0
  git clone -q "$d/origin" "$d/repo"
  app "$2" "$n" v2; git add -A; git commit -qm v2; git tag v2.0.0
  cd "$d/repo" && echo eigene >> notiz
  docker compose up -d --build >"$d/setup.log" 2>&1
  local data; data=$(docker inspect -f '{{range .Mounts}}{{.Source}}{{end}}' "$n")
  for _ in $(seq 20); do [ -f "$data/msm.db" ] && break; sleep 0.5; done
  cp "$data/msm.db" "$data/update-backup.db"
  export MSM_SIGNAL_FILE="$d/signal/selfupdate.request" MSM_REPO_DIR="$d/repo" MSM_STATE_DIR="$d/state" \
    MSM_UPDATE_LOG="$d/log" MSM_CONTAINER="$n" MSM_HEALTH_TIMEOUT=15 MSM_STABLE_FOR=2
  local tag=v2.0.0; [ "$1" = notag ] && tag=v9.9.9
  echo "$tag" > "$MSM_SIGNAL_FILE"
  if [ "$1" = interrupted ]; then # Abbruch, während die neue Version geprüft wird
    setsid sh "$WATCHER" & local pid=$!
    for _ in $(seq 120); do grep -q "wird geprüft" "$d/signal/selfupdate.result" 2>/dev/null && break; sleep 0.25; done
    sleep 2; kill -9 -- "-$pid"; wait "$pid" 2>/dev/null
    [ -f "$d/state/journal" ] || err="$err kein-journal"
  fi
  sh "$WATCHER"
  local state version db
  state=$(sed -n 's/^state=//p' "$d/signal/selfupdate.result")
  version=$(docker exec "$n" cat /version)
  db=$(cat "$data/msm.db")
  [ "$state" = "$3" ] || err="$err zustand=$state"
  [ "$version" = "$4" ] || err="$err version=$version"
  [ "$db" = "$5" ] || err="$err db=$db"
  [ -e "$MSM_SIGNAL_FILE" ] && err="$err anforderung-liegt-noch"
  [ -e "$d/state/journal" ] && err="$err journal-liegt-noch"
  [ -e "$data/update-backup.db" ] && err="$err db-kopie-liegt-noch"
  if [ "$4" = v1 ]; then
    grep -q eigene notiz || err="$err eigene-änderung-weg"
    [ "$(git describe --tags)" = v1.0.0 ] || err="$err repo=$(git describe --tags)"
  fi
  [ -z "$err" ] && echo "ok    $1: $(sed -n 's/^message=//p' "$d/signal/selfupdate.result")" || { echo "FEHLER $1:$err"; tail -25 "$d/log"; touch "$ROOT/failed"; }
  docker compose down -v >/dev/null 2>&1
  docker image rm -f "$n:latest" "$n:previous" >/dev/null 2>&1
}

scenario good        ok      ok         v2 v1 &
scenario nobuild     nobuild failed     v1 v1 &
scenario crash       crash   rolledback v1 v1 &
scenario mute        mute    rolledback v1 v1 &
scenario notag       ok      failed     v1 v1 &
scenario interrupted mute    rolledback v1 v1 &
wait
[ -e "$ROOT/failed" ] && { echo "Protokolle: $ROOT"; exit 1; }
rm -rf "${ROOT:?}"
