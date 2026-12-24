#!/usr/bin/env bash
# Builds, updates the database and restarts the development server in the background. Log: run/server.log
cd "$(dirname "$0")/.."; go build -o bin/new ./cmd/switchyard || exit 1; set -a; . run/dev.env; set +a; ./bin/new migrate || exit 1; pkill -x switchyard; sleep 1; mv bin/new bin/switchyard
setsid nohup ./bin/switchyard serve > run/server.log 2>&1 < /dev/null &
for i in $(seq 40); do curl -s localhost:8080/healthz | grep -q '"asterisk":true' && exit 0; sleep .25; done; tail -5 run/server.log; exit 1
