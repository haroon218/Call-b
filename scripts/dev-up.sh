#!/usr/bin/env bash
# Local stack: Postgres, migrations, demo data, Asterisk and the API. Safe to run again.
set -euo pipefail
cd "$(dirname "$0")/.."; root="$PWD"; mkdir -p run bin
if ! command -v asterisk >/dev/null; then
  export DEBIAN_FRONTEND=noninteractive; apt-get update -qq
  apt-get install -y -qq asterisk asterisk-modules odbc-postgresql unixodbc sox espeak-ng ffmpeg asterisk-core-sounds-en-gsm sip-tester >/dev/null
fi
service postgresql status >/dev/null 2>&1 || service postgresql start >/dev/null
if [ ! -f run/dev.env ]; then
  r() { openssl rand -hex 16; }
  own=$(r) app=$(r) sys=$(r) ast=$(r)
  cat > run/dev.env <<ENV
DB_OWNER_URL=postgres://sy_owner:$own@127.0.0.1:5432/switchyard
DB_APP_URL=postgres://sy_app:$app@127.0.0.1:5432/switchyard?pool_max_conns=20
DB_SYS_URL=postgres://sy_sys:$sys@127.0.0.1:5432/switchyard?pool_max_conns=20
DB_ASTERISK_URL=postgres://sy_asterisk:$ast@127.0.0.1:5432/switchyard
SECRET_KEY=$(openssl rand -base64 32)
ARI_PASSWORD=$(r)
ADDR=:8080
COOKIE_INSECURE=1
ALLOW_PRIVATE_HTTP=1
SOUNDS_DIR=$root/run/sounds
RECORDINGS_DIR=$root/run/spool/recording
SEED_PASSWORD=$(r)Aa1
META_GRAPH_URL=http://127.0.0.1:9100
TELEGRAM_API_URL=http://127.0.0.1:9850
CHAT_TEST_HOST=http://127.0.0.1:9860
AI_BASE_URL=http://127.0.0.1:9200
CRM_TEST_HOST=http://127.0.0.1:9800
NET_TEST_HOST=http://127.0.0.1:9900
STATIC_DIR=$root/../call-f/dist/call-f/browser
# The stand-in for Meta that calls over an encrypted line (tests/world/up.sh)
SIP_DOMAIN=phone.switchyard.test
SIP_TLS_BIND=127.0.0.1:5061
SIP_CERT_FROM=$root/run/world/tls/caddy
SIP_CA_FILE=$root/run/world/tls/ca.crt
SIP_CERT_DIR=$root/run/tls
WHATSAPP_SIP_HOST=wa.meta.test
WHATSAPP_SIP_VIA=127.0.0.4
# The stand-in for the DNS (tests/dnsmock.py), for the check of sending domains
DNS_SERVER=127.0.0.1:9530
ENV
fi
set -a; . run/dev.env; set +a
pw() { sed -E 's#.*://[^:]+:([^@]+)@.*#\1#' <<<"$1"; }
cd /tmp
su postgres -c "psql -q" >/dev/null <<SQL
DO \$\$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='sy_owner') THEN CREATE ROLE sy_owner LOGIN SUPERUSER; END IF; END \$\$;
ALTER ROLE sy_owner PASSWORD '$(pw "$DB_OWNER_URL")';
SELECT 'CREATE DATABASE switchyard OWNER sy_owner' WHERE NOT EXISTS (SELECT 1 FROM pg_database WHERE datname='switchyard') \gexec
SQL
cd "$root"; go build -o bin/switchyard ./cmd/switchyard && ./bin/switchyard migrate
[ "${1:-}" = "--seed" ] && ./bin/switchyard seed
mkdir -p run/sounds
scripts/render-asterisk.sh "$root/run/etc" "$root/run/ast" "$root/run/spool" "$root/run/log" 127.0.0.1 5432 switchyard "$(pw "$DB_ASTERISK_URL")"
if ! asterisk -C "$root"/run/etc/asterisk.conf -rx 'core show version' >/dev/null 2>&1; then
  ODBCINI="$root/run/etc/odbc.ini" asterisk -C "$root/run/etc/asterisk.conf"
fi
for i in $(seq 30); do asterisk -C "$root"/run/etc/asterisk.conf -rx 'core waitfullybooted' >/dev/null 2>&1 && break; sleep 0.5; done
echo "ready"
