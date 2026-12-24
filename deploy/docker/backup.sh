#!/usr/bin/env bash
# Saves the database, the recordings and the settings. Usage: backup.sh <folder>. Restore: see docs/DEPLOY.md
set -euo pipefail
to="$(realpath "${1:?folder}")"; cd "$(dirname "$0")"; umask 077; d="$to/switchyard-$(date +%Y%m%d-%H%M%S)"; mkdir -p "$d"
docker compose exec -T db pg_dump -U sy_owner -Fc switchyard > "$d/database.dump"
docker compose exec -T server tar -C /data -cf - . > "$d/media.tar"
cp .env "$d/env"
echo "$d"
