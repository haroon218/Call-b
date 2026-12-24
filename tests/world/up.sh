#!/usr/bin/env bash
# A second Asterisk that plays the outside world: the carrier with its customers (127.0.0.2:5080) and three desk phones (127.0.0.3:5090).
# Usage: up.sh <password of the desk phones>. Tests only; the product itself never uses config files like these.
set -euo pipefail
cd "$(dirname "$0")/../.."; root=$PWD/run/world; mkdir -p "$root"/{etc,run,spool,log,data}; pw=$1
c="$root/etc"
if [ -S "$root/run/asterisk.ctl" ]; then asterisk -C "$c/asterisk.conf" -rx 'core stop now' >/dev/null 2>&1 || true; sleep 1; fi
cat > $c/asterisk.conf <<X
[directories]
astetcdir=>$c
astmoddir=>/usr/lib/x86_64-linux-gnu/asterisk/modules
astvarlibdir=>/var/lib/asterisk
astdbdir=>$root/data
astkeydir=>/var/lib/asterisk
astdatadir=>/usr/share/asterisk
astspooldir=>$root/spool
astrundir=>$root/run
astlogdir=>$root/log
[options]
nofork=no
X
cat > $c/modules.conf <<X
[modules]
autoload=yes
noload=>chan_iax2.so
noload=>chan_unistim.so
noload=>chan_mgcp.so
noload=>chan_skinny.so
noload=>chan_dahdi.so
noload=>pbx_dundi.so
noload=>res_config_pgsql.so
noload=>res_config_odbc.so
noload=>res_odbc.so
noload=>pbx_ael.so
noload=>pbx_lua.so
noload=>res_phoneprov.so
noload=>cel_pgsql.so
noload=>cdr_pgsql.so
X
printf '[general]\n[logfiles]\nmessages=>notice,warning,error,verbose\n' > $c/logger.conf
printf '[general]\nrtpstart=30000\nrtpend=31000\n' > $c/rtp.conf
{ cat <<X
[carrier]
type=transport
protocol=udp
bind=127.0.0.2:5080
[phones]
type=transport
protocol=udp
bind=127.0.0.3:5090
[pbx]
type=endpoint
transport=carrier
context=customers
disallow=all
allow=ulaw
aors=pbx
direct_media=no
[pbx]
type=aor
contact=sip:127.0.0.1:5060
[pbx-id]
type=identify
endpoint=pbx
match=127.0.0.1
X
for n in 101 102 103; do cat <<X
[r$n]
type=registration
transport=phones
outbound_auth=a$n
server_uri=sip:127.0.0.1:5060
client_uri=sip:c1x$n@127.0.0.1:5060
contact_user=agent$n
retry_interval=2
expiration=3600
[a$n]
type=auth
username=c1x$n
password=$pw
realm=asterisk
[e$n]
type=endpoint
transport=phones
context=customers
disallow=all
allow=ulaw
outbound_auth=a$n
from_user=c1x$n
from_domain=127.0.0.1
aors=e$n
direct_media=no
[e$n]
type=aor
contact=sip:127.0.0.1:5060
X
done; } > $c/pjsip.conf
cat > $c/extensions.conf <<'X'
; Calls that reach a customer. The last digits say what that customer does.
[customers]
exten => _age[n]tXXX,1,Answer()
 same => n,Playback(tt-monkeys)
 same => n,Echo()
exten => _X.,1,NoOp(call for ${EXTEN})
 same => n,Goto(do,${EXTEN:-2},1)
[do]
exten => _X!,1,Goto(talk,1)            ; anyone else picks up and talks
exten => 41,1,Busy(5)                 ; busy
exten => 42,1,Ringing()               ; never answers
 same => n,Wait(100)
exten => 43,1,Answer()                ; confirms an order
 same => n,Wait(3)
 same => n,SendDTMF(1)
 same => n,Wait(20)
exten => 44,1,Answer()                ; cancels an order
 same => n,Wait(3)
 same => n,SendDTMF(2)
 same => n,Wait(20)
exten => 45,1,Answer()                ; wants to talk to someone
 same => n,Wait(3)
 same => n,SendDTMF(3)
 same => n,Playback(tt-monkeys)
 same => n,Wait(60)
exten => 46,1,Answer()                ; an answering machine with a long greeting
 same => n,Playback(vm-theperson&vm-isunavail&vm-intro&tt-weasels&vm-intro)
 same => n,Wait(30)
exten => 47,1,Answer()                ; says hello and waits
 same => n,Playback(hello)
 same => n,Wait(40)
exten => talk,1,Answer()
 same => n,Playback(hello)
 same => n,Playback(tt-monkeys)
 same => n,Wait(60)
; What a customer does after they called us.
[caller]
exten => _pressX,1,Wait(5)
 same => n,SendDTMF(${EXTEN:-1})
 same => n,Playback(tt-monkeys)
 same => n,Wait(90)
exten => stay,1,Playback(tt-monkeys)
 same => n,Wait(120)
exten => _pi[n]X.,1,Wait(4)               ; types the code of a conference room
 same => n,SendDTMF(${EXTEN:3},150)
 same => n,Wait(1)
 same => n,Playback(tt-monkeys)
 same => n,Wait(90)
exten => short,1,Wait(3)
exten => vmail,1,Wait(5)
 same => n,SendDTMF(3)
 same => n,Wait(6)
 same => n,Playback(tt-monkeys)
 same => n,Wait(1)
exten => cbme,1,Wait(26)
 same => n,SendDTMF(1)
 same => n,Wait(20)
; What an agent's desk phone does after it dialed.
[phone]
exten => stay,1,Wait(60)
X
asterisk -C $c/asterisk.conf
for i in $(seq 40); do asterisk -C $c/asterisk.conf -rx 'core waitfullybooted' >/dev/null 2>&1 && break; sleep .3; done
echo "world is up"
