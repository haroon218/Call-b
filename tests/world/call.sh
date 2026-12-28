#!/usr/bin/env bash
# Someone calls the company (VIA=secure: over the encrypted line): call.sh <dialed number> <what they do: press1|stay|short|vmail|cbme> <their number>
s="$(cd "$(dirname "$0")/../.." && pwd)/run/world/spool"; mkdir -p "$s/outgoing"; f=$(mktemp)
printf 'Channel: PJSIP/%s@%s\nCallerID: "%s" <%s>\nMaxRetries: 0\nWaitTime: 60\nContext: caller\nExtension: %s\nPriority: 1\n' "$1" "${VIA:-pbx}" "$3" "$3" "$2" > "$f"; mv "$f" "$s/outgoing/$(basename "$f").call"
