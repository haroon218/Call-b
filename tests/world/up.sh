#!/usr/bin/env bash
# A second Asterisk that plays the outside world: the carrier with its customers (127.0.0.2:5080) and three desk phones (127.0.0.3:5090).
# It also plays Meta (127.0.0.4:5061, TLS): WhatsApp calls to and from our number, with encrypted sound and our own test authority for certificates.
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
t="$root/tls"; mkdir -p "$t/caddy/certificates/test"
if [ ! -f "$t/ca.pem" ]; then
  openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj '/CN=Switchyard test authority' -keyout "$t/ca.key" -out "$t/ca.pem" 2>/dev/null
  for d in phone.switchyard.test wa.meta.test; do
    openssl req -newkey rsa:2048 -nodes -subj "/CN=$d" -keyout "$t/$d.key" -out "$t/$d.csr" 2>/dev/null
    openssl x509 -req -in "$t/$d.csr" -CA "$t/ca.pem" -CAkey "$t/ca.key" -CAcreateserial -days 90 -extfile <(echo "subjectAltName=DNS:$d$([ $d = wa.meta.test ] && echo ,IP:127.0.0.4)") -out "$t/$d.crt" 2>/dev/null
  done
  mkdir -p "$t/caddy/certificates/test/phone.switchyard.test"; cp "$t"/phone.switchyard.test.{crt,key} "$t/caddy/certificates/test/phone.switchyard.test/" # where Caddy keeps them
fi
# A carrier with encrypted lines: one certificate from the authority that Asterisk knows, one from an authority of its own.
if [ ! -f "$t/carrier.test.crt" ]; then
  openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj '/CN=Authority of a carrier' -keyout "$t/ca2.key" -out "$t/ca2.pem" 2>/dev/null
  for d in carrier.test:ca strict.test:ca2; do n=${d%%:*}; a=${d##*:}
    openssl req -newkey rsa:2048 -nodes -subj "/CN=$n" -keyout "$t/$n.key" -out "$t/$n.csr" 2>/dev/null
    openssl x509 -req -in "$t/$n.csr" -CA "$t/$a.pem" -CAkey "$t/$a.key" -CAcreateserial -days 90 -extfile <(echo "subjectAltName=DNS:$n") -out "$t/$n.crt" 2>/dev/null
  done
fi
grep -q carrier.test /etc/hosts || printf '127.0.0.2 carrier.test strict.test\n' >> /etc/hosts
grep -q wa.meta.test /etc/hosts || printf '127.0.0.4 wa.meta.test\n127.0.0.1 phone.switchyard.test\n' >> /etc/hosts
wn=922135550100; wpw=meta-made-this-1000001
printf '[general]\n[logfiles]\nmessages=>notice,warning,error,verbose\n' > $c/logger.conf
printf '[general]\nrtpstart=30000\nrtpend=31000\n' > $c/rtp.conf
printf '[general]\nudptlstart=31100\nudptlend=31500\nuse_even_ports=yes\n' > $c/udptl.conf
{ cat <<X
[global]
type=global
endpoint_identifier_order=username,ip,anonymous
[carrier]
type=transport
protocol=udp
bind=127.0.0.2:5080
[phones]
type=transport
protocol=udp
bind=127.0.0.3:5090
[plain]
type=endpoint
transport=carrier
context=customers
disallow=all
allow=ulaw
aors=plain
direct_media=no
t38_udptl=yes
t38_udptl_ec=redundancy
[plain]
type=aor
contact=sip:127.0.0.1:5060
[carrier-tcp]
type=transport
protocol=tcp
bind=127.0.0.2:5080
[pbx]
type=endpoint
transport=carrier
context=customers
disallow=all
allow=ulaw
aors=pbx
direct_media=no
t38_udptl=yes
t38_udptl_ec=redundancy
media_encryption=sdes
media_encryption_optimistic=yes
[pbx]
type=aor
contact=sip:127.0.0.1:5060
[pbx-id]
type=identify
endpoint=pbx
match=127.0.0.1
X
for x in "carrier 5061 ca" "strict 5062 ca2"; do set -- $x; cat <<X
[$1-tls]
type=transport
protocol=tls
bind=127.0.0.2:$2
cert_file=$t/$1.test.crt
priv_key_file=$t/$1.test.key
ca_list_file=$t/ca.pem
method=tlsv1_2
verify_server=yes
X
done; cat <<X
[secure]
type=endpoint
transport=carrier-tls
context=customers
disallow=all
allow=ulaw
aors=secure
direct_media=no
media_encryption=sdes
[secure]
type=aor
contact=sip:phone.switchyard.test:5061\;transport=tls
X
cat <<X
[meta]
type=transport
protocol=tls
bind=127.0.0.4:5061
cert_file=$t/wa.meta.test.crt
priv_key_file=$t/wa.meta.test.key
ca_list_file=$t/ca.pem
method=tlsv1_2
verify_server=yes
[+$wn]
type=endpoint
transport=meta
context=wa-customers
disallow=all
allow=opus
media_encryption=sdes
rtcp_mux=yes
direct_media=no
auth=wa-in
outbound_auth=wa-out
aors=+$wn
from_domain=wa.meta.test
[wa-in]
type=auth
username=$wn
password=$wpw
realm=wa.meta.test
[wa-out]
type=auth
username=$wn
password=$wpw
realm=asterisk
[wa-bad]
type=auth
username=$wn
password=not-the-password
realm=asterisk
[wa-stranger]
type=endpoint
transport=meta
context=wa-customers
disallow=all
allow=opus
media_encryption=sdes
outbound_auth=wa-bad
aors=+$wn
from_domain=wa.meta.test
[+$wn]
type=aor
contact=sip:+$wn@phone.switchyard.test:5061\;transport=tls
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
[globals]
FAXSTOP=40
; Customers whom we call over WhatsApp. The last digits say what they do: 41 declines, 42 does not answer, 40 did not allow calls.
[wa-customers]
exten => _+X.,1,NoOp(WhatsApp call for ${EXTEN})
 same => n,Goto(${EXTEN:-2},1)
exten => 40,1,Hangup(21)
exten => 41,1,Hangup(17)
exten => 42,1,Ringing()
 same => n,Wait(100)
exten => _XX,1,Ringing()
 same => n,Wait(1)
 same => n,Answer()
 same => n,Playback(hello)
 same => n,Playback(tt-monkeys)
 same => n,Wait(60)
; What Meta adds to a call from a customer.
[wa-headers]
exten => add,1,Set(PJSIP_HEADER(add,x-wa-meta-wacid)=${WACID})
 same => n,Set(PJSIP_HEADER(add,x-wa-meta-phone-number-id)=1000001)
 same => n,ExecIf($["${WAUSER}"!=""]?Set(PJSIP_HEADER(add,x-wa-meta-user-id)=${WAUSER}))
 same => n,ExecIf($["${WANAME}"!=""]?Set(PJSIP_HEADER(add,x-wa-meta-username)=${WANAME}))
 same => n,ExecIf($["${WAREF}"!=""]?Set(PJSIP_HEADER(add,x-wa-meta-cta-payload)=${WAREF}))
 same => n,Return()
[wa-call]
exten => _.,1,Set(CALLERID(num)=${WAFROM})
 same => n,Dial(PJSIP/${WAVIA},60,b(wa-headers^add^1))
 same => n,Hangup()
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
exten => 48,1,Answer()                ; a test tells them what to say
 same => n,MixMonitor(${UNIQUEID}.wav,r(HEARD/${UNIQUEID}.wav))
 same => n,Wait(300)
exten => 60,1,Answer()                ; a fax machine
 same => n,Set(FAXOPT(localstationid)=+92 21 35550160)
 same => n,ReceiveFAX(HEARD/fax-${UNIQUEID}.tif,f)
 same => n,Hangup()
exten => 61,1,Answer()                ; a fax machine whose line breaks in the middle
 same => n,Set(TIMEOUT(absolute)=${FAXSTOP})
 same => n,ReceiveFAX(HEARD/fax-${UNIQUEID}.tif,f)
 same => n,Hangup()
exten => 49,1,Answer()                ; talks for a long time
 same => n,Playback(hello&tt-monkeys&tt-weasels&tt-monkeys&tt-weasels)
 same => n,Wait(200)
exten => 47,1,Answer()                ; says hello and waits
 same => n,Playback(hello)
 same => n,Wait(40)
exten => talk,1,Answer()
 same => n,Playback(hello)
 same => n,Playback(tt-monkeys)
 same => n,Wait(60)
; What a customer does after they called us.
[caller]
exten => guided,1,MixMonitor(${UNIQUEID}.wav,r(HEARD/${UNIQUEID}.wav)) ; a test tells them what to say
 same => n,Wait(300)
exten => _sayX.,1,Playback(HEARD/${EXTEN:3})
 same => n,Wait(300)
exten => _key[0-9*#]!,1,SendDTMF(${EXTEN:3},200)
 same => n,Wait(300)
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
; A fax machine that calls us. SENDTIF is the file with its pages.
exten => fax,1,Set(FAXOPT(localstationid)=+92 21 35550177)
 same => n,SendFAX(${SENDTIF},f)
 same => n,Hangup()
exten => faxcut,1,Set(TIMEOUT(absolute)=${FAXSTOP})
 same => n,SendFAX(${SENDTIF},f)
; What an agent's desk phone does after it dialed.
[phone]
exten => stay,1,Wait(60)
X
mkdir -p "$root/heard"; chmod 777 "$root/heard"; sed -i "s|HEARD/|$root/heard/|g" "$c/extensions.conf"
asterisk -C $c/asterisk.conf
for i in $(seq 40); do asterisk -C $c/asterisk.conf -rx 'core waitfullybooted' >/dev/null 2>&1 && break; sleep .3; done
echo "world is up"
