#!/bin/bash
# Startet ein gebautes MSM-Image im Demo-Modus und im echten Modus ohne
# RCON-Passwort und wartet, bis es antwortet. Eigene Container ohne
# veröffentlichte Ports. Aufruf: bash scripts/test-image.sh <image>
set -u
IMAGE="${1:?Aufruf: test-image.sh <image>}"
NAME="cc-msm-start-$$"
trap 'docker rm -f "$NAME" >/dev/null 2>&1' EXIT

start() { # $1=Beschreibung, Rest=Argumente für MSM
  local what="$1" i; shift
  docker rm -f "$NAME" >/dev/null 2>&1
  docker run -d --name "$NAME" "$IMAGE" "$@" >/dev/null || return 1
  for i in $(seq 30); do
    if docker exec "$NAME" /msm -healthcheck >/dev/null 2>&1; then
      sleep 3 # stürzt es kurz nach dem Start ab?
      if docker exec "$NAME" /msm -healthcheck >/dev/null 2>&1; then
        echo "ok: $what"; return 0
      fi
    fi
    sleep 1
  done
  echo "FEHLER: $what"; docker logs --tail 40 "$NAME"; return 1
}

fail=0
start "Demo-Modus" -mock || fail=1
start "ohne RCON-Passwort" || fail=1
exit $fail
