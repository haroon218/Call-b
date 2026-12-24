#!/usr/bin/env bash
# Writes the bootstrap files for Asterisk. Usage: render-asterisk.sh <etc-dir> <run-dir> <spool-dir> <log-dir> <db-host> <db-port> <db-name> <db-password>
set -euo pipefail
here="$(cd "$(dirname "$0")/.." && pwd)"
mkdir -p "$1" "$2" "$3/recording" "$4"
for f in "$here"/deploy/asterisk/*.conf; do
  sed -e "s#@ETC@#$1#;s#@RUN@#$2#;s#@SPOOL@#$3#;s#@LOG@#$4#;s#@DBPASS@#$8#" "$f" > "$1/$(basename "$f")"
done
cat > "$1/odbc.ini" <<INI
[switchyard]
Driver=PostgreSQL Unicode
Servername=$5
Port=$6
Database=$7
ReadOnly=No
BoolsAsChar=No
INI
chmod 600 "$1/res_odbc.conf"
