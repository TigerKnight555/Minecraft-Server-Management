#!/bin/bash
# Prüft, dass diagnose.sh keine Zugangsdaten ausgibt. Braucht weder Docker
# noch root. Aufruf: bash scripts/test-diagnose.sh
set -u
REPO="$(cd "$(dirname "$0")/.." && pwd)"
DIR=$(mktemp -d)
trap 'rm -rf "${DIR:?}"' EXIT
cd "$DIR" || exit 1

# jede Variable aus der Vorlage bekommt einen erkennbaren Wert
sed -nE 's/^([A-Z][A-Z0-9_]*)=.*/\1=wert-von-\1/p' "$REPO/.env.example" >.env
cat >>.env <<'EOF'
MSM_GITHUB_TOKEN=geheim-1
  export NEUER_DIENST_TOKEN = geheim-2
MSM_DISCORD_WEBHOOKS='[
  {"url":"https://discord.com/api/webhooks/1/geheim-3"}
]'
kleingeschrieben=geheim-4
EOF

# nachgebautes docker: Container-Umgebung und Logs mit Zugangsdaten
mkdir bin
cat >bin/docker <<'EOF'
#!/bin/sh
case "$*" in
  *Config.Env*) printf 'RCON_PASSWORD=geheim-5\nRCON_PORT=25575\nRESTIC_PASSWORD=geheim-6\nRESTIC_FROM_PASSWORD=geheim-7\nRESTIC_REPOSITORY=rest:https://nutzer:geheim-8@nas/restic\n' ;;
  *logs*) echo 'Post "https://discord.com/api/webhooks/1/geheim-9": timeout' ;;
esac
EOF
chmod +x bin/docker
OUT=$(PATH="$DIR/bin:$PATH" bash "$REPO/diagnose.sh" 2>&1)

rc=0
no() { if grep -qF -- "$1" <<<"$OUT"; then echo "FEHLER: ausgegeben: $1"; rc=1; fi; }
yes() { if ! grep -qF -- "$1" <<<"$OUT"; then echo "FEHLER: fehlt: $1"; rc=1; fi; }

no geheim-
for n in MSM_RCON_PASSWORD MSM_ADMIN_PASSWORD_HASH RESTIC_PASSWORD MSM_DROPBOX_APP_KEY \
  MSM_DROPBOX_APP_SECRET MSM_DROPBOX_REFRESH_TOKEN MSM_MODRINTH_TOKEN \
  MSM_DISCORD_WEBHOOK_URL MSM_DISCORD_WEBHOOKS; do
  no "wert-von-$n"
  yes "$n=(GESETZT, "
done
# was für die Fehlersuche gebraucht wird, bleibt lesbar
for n in MC_VERSION MC_DATA_PATH MSM_BIND_ADDR MSM_HOST_SIGNAL_PATH MSM_BACKUP2_PATH; do
  yes "$n=wert-von-$n"
done
yes 'RCON_PORT=25575'
yes 'api/webhooks/(verdeckt)'
yes 'Ende Diagnose'
[ "$rc" = 0 ] && echo "OK: keine Zugangsdaten in der Ausgabe"
exit "$rc"
