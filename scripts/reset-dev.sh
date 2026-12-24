#!/usr/bin/env bash
# Deletes the development database and starts again with demo data.
cd "$(dirname "$0")/.."; scripts/ast 'core stop now' >/dev/null 2>&1; pkill -f "^$PWD/bin/switchyard serve|^./bin/switchyard serve"; rm -f run/token-*
su postgres -c "psql -q -c 'DROP DATABASE IF EXISTS switchyard WITH (FORCE)'"; sleep 1; exec scripts/dev-up.sh --seed
