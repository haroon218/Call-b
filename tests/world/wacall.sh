#!/usr/bin/env bash
# A customer presses the call button in WhatsApp: wacall.sh <what they do> <their number or ID> <ID of the call> [user ID] [name] [what the button carried] [endpoint, wa-stranger has a wrong password]
s="$(cd "$(dirname "$0")/../.." && pwd)/run/world/spool"; mkdir -p "$s/outgoing"; f=$(mktemp)
printf 'Channel: Local/x@wa-call\nSetvar: __WAFROM=%s\nSetvar: __WACID=%s\nSetvar: __WAUSER=%s\nSetvar: __WANAME=%s\nSetvar: __WAREF=%s\nSetvar: __WAVIA=%s\nMaxRetries: 0\nWaitTime: 60\nContext: caller\nExtension: %s\nPriority: 1\n' "$2" "$3" "$4" "$5" "$6" "${7:-+922135550100}" "$1" > "$f"; mv "$f" "$s/outgoing/$(basename "$f").call"
