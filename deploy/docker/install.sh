#!/usr/bin/env bash
# Installs or updates Switchyard on this server.
#   ./install.sh calls.example.com            first time; asks for the administrator
#   ./install.sh                              after "git pull" in both repositories, or when an installation broke off
# Without questions: set ADMIN_NAME, ADMIN_EMAIL and ADMIN_PASSWORD.
set -euo pipefail
cd "$(dirname "$0")"
command -v docker >/dev/null || { echo "Install Docker first: https://docs.docker.com/engine/install/"; exit 1; }
if [ ! -f .env ]; then
  [ $# -ge 1 ] || { echo "Usage: $0 <domain>"; exit 1; }
  r() { openssl rand -hex 24; }
  umask 077
  cat > .env <<ENV
DOMAIN=$1
OWNER_PASSWORD=$(r)
APP_PASSWORD=$(r)
SYS_PASSWORD=$(r)
ASTERISK_DB_PASSWORD=$(r)
ARI_PASSWORD=$(r)
# Encrypts the secrets of your customers in the database. Without it they are lost: keep a copy.
SECRET_KEY=$(openssl rand -base64 32)
# Behind NAT (most cloud servers): the public address, and the private network, for example 10.0.0.0/8
EXTERNAL_IP=${EXTERNAL_IP:-}
LOCAL_NET=${LOCAL_NET:-}
# Agents behind strict firewalls need a TURN server.
STUN_SERVER=
TURN_SERVER=
TURN_USER=
TURN_PASSWORD=
TURN_SECRET=
ENV
fi
[ -d "${FRONTEND_DIR:-../../../Call-f}" ] || { [ -d ../../../call-f ] && export FRONTEND_DIR=../../../call-f; } || { echo "Clone the frontend next to this repository, or set FRONTEND_DIR."; exit 1; }
docker compose build
docker compose up -d --wait db server asterisk
docker compose up -d caddy certs
# Asked as long as there is no administrator, also when an earlier run broke off.
admins() { docker compose exec -T db psql -U sy_owner -d switchyard -Atc "SELECT count(*) FROM users WHERE is_super" < /dev/null; }
while [ "$(admins)" = 0 ]; do
  name="${ADMIN_NAME:-}"; mail="${ADMIN_EMAIL:-}"; pw="${ADMIN_PASSWORD:-}"
  echo "The first administrator of the platform:"
  [ -n "$name" ] || read -rp "Your name: " name; [ -n "$mail" ] || read -rp "Your email: " mail
  [ -n "$pw" ] || { read -rsp "Password (at least 10 characters): " pw; echo; }
  ADMIN_PASSWORD="$pw" docker compose run --rm -T -e ADMIN_PASSWORD server super "$name" "$mail" < /dev/null || {
    [ -z "${ADMIN_PASSWORD:-}" ] || exit 1
    echo "That did not work. Please try again, or stop with Ctrl+C and run this script once more."; }
done
echo "Ready: https://$(grep ^DOMAIN= .env | cut -d= -f2)"
