#!/bin/bash
# Holt MSM selbst aus dem Backup zurück: Datenbank (Routinen, Einstellungen,
# Verlauf), .env und Client-Paket. Die Minecraft-Welt fasst es nicht an.
# Aufruf im MSM-Ordner: bash scripts/restore-msm.sh <NAS-Pfad> [Backup-ID]
set -euo pipefail
cd "$(dirname "$0")/.."
IMAGE=restic/restic:0.18.1
die() { echo "FEHLER: $*" >&2; exit 1; }

NAS="${1:-$(sed -n 's/^MSM_NAS_PATH=//p' .env 2>/dev/null | tail -n1)}"
SNAP="${2:-latest}"
[ -n "$NAS" ] || die "NAS-Pfad fehlt. Aufruf: bash scripts/restore-msm.sh /mnt/mc-backups"
[ -d "$NAS" ] || die "Ordner $NAS gibt es nicht (NAS eingehängt?)"
docker info >/dev/null 2>&1 || die "kein Zugriff auf Docker"
if [ -z "${RESTIC_PASSWORD:-}" ]; then
  read -r -s -p "Backup-Passwort (RESTIC_PASSWORD, aus dem Passwort-Manager): " RESTIC_PASSWORD; echo
fi
export RESTIC_PASSWORD

umask 077 # der Zwischenstand enthält Zugangsdaten
TMP="$(mktemp -d "$PWD/.msm-restore.XXXXXX")"
in_box() { docker run --rm -v "$TMP:/out" "$@"; } # restic-Image hat eine Shell
cleanup() {
  in_box --entrypoint rm "$IMAGE" -rf /out/msm >/dev/null 2>&1 || true
  rmdir "$TMP" 2>/dev/null || true
}
trap cleanup EXIT
restic() {
  in_box -e RESTIC_PASSWORD -e RESTIC_REPOSITORY=/nas/restic -v "$NAS:/nas:ro" "$IMAGE" --no-lock --no-cache "$@"
}

restic cat config >/dev/null || die "Archiv unter $NAS/restic nicht lesbar — Pfad oder Passwort falsch?"
echo "Vorhandene MSM-Sicherungen:"
restic snapshots --host msm --compact
echo "Hole Stand '$SNAP' …"
restic restore "$SNAP" --host msm --target /out
in_box --entrypoint sh "$IMAGE" -c 'test -s /out/msm/env && test -s /out/msm/data/backup/msm.db' \
  || die "Sicherung unvollständig (.env oder Datenbank fehlt) — älteren Stand aus der Liste als zweites Argument angeben"

echo
echo "Ersetzt werden jetzt .env und MSM-Datenbank. Der jetzige Stand bleibt als *.vor-restore liegen."
read -r -p "Fortfahren? [ja/nein] " OK
[ "$OK" = ja ] || die "abgebrochen, nichts verändert"

[ -f .env ] && cp -p .env .env.vor-restore
in_box --entrypoint cat "$IMAGE" /out/msm/env > .env
echo "OK: .env zurückgeholt"

docker compose stop msm 2>/dev/null || true
PROJECT="$(docker compose config --format json | sed -n 's/^  "name": "\(.*\)",*$/\1/p' | head -n1)"
[ -n "$PROJECT" ] || die "Compose-Projektname nicht ermittelbar"
VOLUME="${PROJECT}_msm-data"
docker volume inspect "$VOLUME" >/dev/null 2>&1 || docker volume create \
  --label com.docker.compose.project="$PROJECT" --label com.docker.compose.volume=msm-data "$VOLUME" >/dev/null
in_box -v "$VOLUME:/vol" --entrypoint sh "$IMAGE" -c '
  set -e
  for s in "" -wal -shm; do
    rm -f "/vol/msm.db.vor-restore$s"
    if [ -f "/vol/msm.db$s" ]; then mv "/vol/msm.db$s" "/vol/msm.db.vor-restore$s"; fi
  done
  cp /out/msm/data/backup/msm.db /vol/msm.db
  chown -R 65532:65532 /vol'
echo "OK: Datenbank zurückgeholt"

PACK="$(sed -n 's/^MC_CLIENT_PACK_PATH=//p' .env | tail -n1)"
if [ -n "$PACK" ] && [ -z "$(ls -A "$PACK" 2>/dev/null)" ]; then
  mkdir -p "$PACK"
  in_box -v "$PACK:/pack" --entrypoint sh "$IMAGE" -c 'cp -a /out/msm/client-pack/. /pack/'
  echo "OK: Client-Paket zurückgeholt nach $PACK"
else
  echo "Client-Paket: $PACK ist nicht leer und bleibt unverändert."
fi

echo
if docker compose ps -a --services 2>/dev/null | grep -qx msm; then
  echo "Fertig. Starten mit: docker compose up -d --no-deps msm"
else
  echo "Fertig. Neuer Server: jetzt 'bash install.sh' ausführen — die alten Werte sind vorausgefüllt."
fi
