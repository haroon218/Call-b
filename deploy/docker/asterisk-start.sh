#!/usr/bin/env bash
# Asterisk needs only the address of the database. Everything else is read from there.
set -euo pipefail
/opt/switchyard/scripts/render-asterisk.sh /etc/switchyard /run/switchyard /data /tmp/asterisk-log 127.0.0.1 "${DB_PORT:-5432}" switchyard "$ASTERISK_DB_PASSWORD"
unset ASTERISK_DB_PASSWORD
export ODBCINI=/etc/switchyard/odbc.ini
exec asterisk -f -C /etc/switchyard/asterisk.conf
