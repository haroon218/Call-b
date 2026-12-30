#!/usr/bin/env bash
# Installs or updates Switchyard on this server.
#   ./install.sh calls.example.com            first time; asks for the administrator
#   ./install.sh                              after "git pull" in both repositories
set -euo pipefail
cd "$(dirname "$0")"
command -v docker >/dev/null || { echo "Install Docker first: https://docs.docker.com/engine/install/"; exit 1; }
first=
if [ ! -f .env ]; then
  [ $# -ge 1 ] || { echo "Usage: $0 <domain>"; exit 1; }
  first=1; r() { openssl rand -hex 24; }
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
if [ -n "$first" ]; then
  read -rp "Your name: " name; read -rp "Your email: " mail; read -rsp "Password (at least 10 characters): " pw; echo
  ADMIN_PASSWORD="$pw" docker compose run --rm -e ADMIN_PASSWORD server super "$name" "$mail"
fi
echo "Ready: https://$(grep ^DOMAIN= .env | cut -d= -f2)"
