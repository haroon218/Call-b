#!/usr/bin/env bash
# Runs the development server in the foreground. Start scripts/dev-up.sh first.
cd "$(dirname "$0")/.."; set -a; . run/dev.env; set +a
go build -o bin/switchyard ./cmd/switchyard && exec ./bin/switchyard serve
