"""A small SIP phone for tests: it registers, calls, answers, presses keys, transfers with REFER, watches lamps and lights, and hears sound."""
import hashlib, random, re, socket, struct, threading, time

def rnd(n=8): return "".join(random.choice("0123456789abcdef") for _ in range(n))
ULAW_QUIET = b"\xff" * 160

class Call:
    def __init__(s, phone, cid, out):
        s.p, s.id, s.out, s.state, s.code, s.reason = phone, cid, out, "new", 0, ""
        s.tag, s.rtag, s.cseq, s.remote, s.route = rnd(), "", 1, "", ""
        s.rtp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.rtp.bind((phone.ip, 0)); s.rtp.settimeout(.5)
        s.peer, s.heard, s.loud, s.keys, s.head, s.refer = None, 0, 0, [], {}, []
        s.seq, s.ts, s.ssrc, s.on, s.held = random.randrange(9999), 0, random.randrange(1 << 31), True, False
        threading.Thread(target=s.listen, daemon=True).start()
        threading.Thread(target=s.speak, daemon=True).start()
    def sdp(s, way="sendrecv"):
        port = s.rtp.getsockname()[1]
        return f"v=0\r\no=- {int(time.time())} {random.randrange(9999)} IN IP4 {s.p.ip}\r\ns=-\r\nc=IN IP4 {s.p.ip}\r\nt=0 0\r\nm=audio {port} RTP/AVP 0 101\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:101 telephone-event/8000\r\na=fmtp:101 0-15\r\na={way}\r\n"
    def media(s, body):
        c, m = re.search(r"c=IN IP4 (\S+)", body), re.search(r"m=audio (\d+)", body)
        if c and m: s.peer = (c[1], int(m[1]))
    def listen(s):
        while s.on:
            try: d, _ = s.rtp.recvfrom(2000)
            except socket.timeout: continue
            except OSError: return
            if len(d) > 12 and d[1] & 127 == 0:
                s.heard += 1
                if sum(1 for b in d[12:] if (~b & 0x70) > 0x20) > 40: s.loud += 1
    def rtp_send(s, pt, body, mark=0, ts=None):
        if s.peer:
            try: s.rtp.sendto(struct.pack("!BBHII", 128, pt | mark << 7, s.seq & 65535, (s.ts if ts is None else ts) & 0xffffffff, s.ssrc) + body, s.peer)
            except OSError: pass
        s.seq += 1
    def speak(s):
        loud, n = False, 0
        import math
        tone = bytes(ulaw(int(9000 * math.sin(2 * math.pi * 500 * i / 8000))) for i in range(160))
        while s.on:
            time.sleep(.02)
            if s.state != "up": continue
            if s.keys:
                k = s.keys.pop(0); ev = "0123456789*#".index(k); t0 = s.ts
                for i in range(1, 6): s.rtp_send(101, struct.pack("!BBH", ev, 10, 160 * i), i == 1, t0); time.sleep(.02)
                for _ in range(3): s.rtp_send(101, struct.pack("!BBH", ev, 138, 960), 0, t0)
                s.ts = t0 + 960; time.sleep(.06); continue
            s.rtp_send(0, tone if s.p.talk else ULAW_QUIET); s.ts += 160
    def press(s, ks): s.keys += list(ks)
    def me(s): return f"<sip:{s.p.user}@{s.p.server}>;tag={s.tag}"
    def them(s): return s.route + (f";tag={s.rtag}" if s.rtag else "")
    def send(s, method, extra="", body="", ctype="application/sdp", auth=""):
        s.cseq += 1
        s.p.request(method, s.remote, s.me(), s.them(), s.id, s.cseq, extra, body, ctype, auth)
    def bye(s):
        if s.state == "up": s.send("BYE")
        elif s.state in ("calling", "ringing") and s.out: s.p.request("CANCEL", s.uri, s.me(), s.route, s.id, s.inv, "", "", branch=s.branch)
        elif s.state == "ringing": s.p.reply(s.invite, 486, "Busy Here", s.tag)
        s.end("local")
    def end(s, why):
        if s.state != "ended": s.state, s.reason, s.on = "ended", why, False; s.rtp.close()
    def answer(s):
        s.media(s.invite[2]); s.state = "up"
        s.p.reply(s.invite, 200, "OK", s.tag, s.sdp())
    def hold(s, on=True): s.held = on; s.send("INVITE", "", s.sdp("sendonly" if on else "sendrecv"))
    def transfer(s, number): s.send("REFER", f"Refer-To: <sip:{number}@{s.p.server}>\r\nReferred-By: <sip:{s.p.user}@{s.p.server}>\r\n")
    def join(s, other):
        rep = f"{other.id}%3Bto-tag%3D{other.rtag}%3Bfrom-tag%3D{other.tag}"
        s.send("REFER", f"Refer-To: <{other.remote.split('>')[0].strip('<')}?Replaces={rep}>\r\nReferred-By: <sip:{s.p.user}@{s.p.server}>\r\n")

def ulaw(x):
    sign = 0x80 if x < 0 else 0; x = min(abs(x), 32635) + 132; e = 7
    while e and not x & (1 << (e + 7)): e -= 1
    return ~(sign | e << 4 | (x >> (e + 3)) & 15) & 255

class Phone:
    def __init__(s, user, password, ip="127.0.0.5", server="127.0.0.1", port=5060, auto=True, talk=True):
        s.user, s.pw, s.ip, s.server, s.sport, s.auto, s.talk = user, password, ip, server, port, auto, talk
        s.s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.s.bind((ip, 0)); s.port = s.s.getsockname()[1]
        s.calls, s.lamps, s.mail, s.notes, s.registered, s.on, s.wait, s.subs = {}, {}, "", [], False, True, {}, {}
        threading.Thread(target=s.loop, daemon=True).start()
        s.register()
    def tx(s, m): s.s.sendto(m.encode(), (s.server, s.sport))
    def request(s, method, uri, frm, to, cid, seq, extra="", body="", ctype="application/sdp", auth="", branch=""):
        s.last = getattr(s, "last", {}); branch = branch or "z9hG4bK" + rnd(12)
        s.last[(cid, seq, method)] = (uri, frm, to, extra, body, ctype)
        uri = uri.strip("<>").split(">")[0]
        s.tx(f"{method} {uri} SIP/2.0\r\nVia: SIP/2.0/UDP {s.ip}:{s.port};rport;branch={branch}\r\nMax-Forwards: 70\r\nFrom: {frm}\r\nTo: {to}\r\nCall-ID: {cid}\r\nCSeq: {seq} {method}\r\nContact: <sip:{s.user}@{s.ip}:{s.port}>\r\nUser-Agent: test phone\r\nAllow: INVITE,ACK,BYE,CANCEL,NOTIFY,REFER\r\n{auth}{extra}" + (f"Content-Type: {ctype}\r\n" if body else "") + f"Content-Length: {len(body)}\r\n\r\n{body}")
        return branch
    def sign(s, method, uri, ch):
        g = lambda k: (re.search(k + r'="?([^",]+)', ch) or [0, ""])[1]
        md = lambda x: hashlib.md5(x.encode()).hexdigest()
        a, b, uri = md(f"{s.user}:{g('realm')}:{s.pw}"), md(f"{method}:{uri}"), uri
        cn = rnd(); r = md(f"{a}:{g('nonce')}:00000001:{cn}:auth:{b}")
        return f'Authorization: Digest username="{s.user}",realm="{g("realm")}",nonce="{g("nonce")}",uri="{uri}",response="{r}",algorithm=MD5,qop=auth,nc=00000001,cnonce="{cn}"' + (f',opaque="{g("opaque")}"' if g("opaque") else "") + "\r\n"
    def reply(s, m, code, text, tag="", body="", extra=""):
        h = m[1]; to = h["to"][0] + ("" if ";tag=" in h["to"][0] or not tag else f";tag={tag}")
        s.tx(f"SIP/2.0 {code} {text}\r\n" + "".join(f"Via: {v}\r\n" for v in h["via"]) + f"From: {h['from'][0]}\r\nTo: {to}\r\nCall-ID: {h['call-id'][0]}\r\nCSeq: {h['cseq'][0]}\r\nContact: <sip:{s.user}@{s.ip}:{s.port}>\r\n{extra}" + ("Content-Type: application/sdp\r\n" if body else "") + f"Content-Length: {len(body)}\r\n\r\n{body}")
    def register(s, secs=300):
        s.rid = getattr(s, "rid", rnd(16)); s.rseq = getattr(s, "rseq", 0) + 1
        s.request("REGISTER", f"sip:{s.server}", f"<sip:{s.user}@{s.server}>;tag={rnd()}", f"<sip:{s.user}@{s.server}>", s.rid, s.rseq, f"Expires: {secs}\r\n")
    def watch(s, number):
        cid = rnd(16); s.subs[cid] = number
        s.request("SUBSCRIBE", f"sip:{number}@{s.server}", f"<sip:{s.user}@{s.server}>;tag={rnd()}", f"<sip:{number}@{s.server}>", cid, 1, "Event: dialog\r\nAccept: application/dialog-info+xml\r\nExpires: 600\r\n")
    def dial(s, number):
        c = Call(s, rnd(16), True); s.calls[c.id] = c; c.state = "calling"
        c.uri = c.remote = f"sip:{number.replace('#', '%23')}@{s.server}"; c.route = f"<{c.uri}>"; c.inv = 1
        c.branch = s.request("INVITE", c.uri, c.me(), c.route, c.id, 1, "", c.sdp())
        return c
    def off(s): s.register(0); time.sleep(.3); s.on = False; s.s.close()
    def incoming(s): return next((c for c in s.calls.values() if not c.out and c.state in ("ringing", "up")), None)
    def loop(s):
        while s.on:
            try: d, _ = s.s.recvfrom(65535)
            except OSError: return
            t = d.decode(errors="replace")
            if "\r\n\r\n" not in t: continue
            top, body = t.split("\r\n\r\n", 1); ls = top.split("\r\n"); h = {}
            for l in ls[1:]:
                k, _, v = l.partition(":"); h.setdefault(k.strip().lower(), []).append(v.strip())
            try: s.got(ls[0], h, body)
            except Exception as e: print("test phone:", type(e).__name__, e, ls[0])
    def got(s, first, h, body):
        cid = h["call-id"][0]; seq, method = h["cseq"][0].split(); seq = int(seq); c = s.calls.get(cid)
        if first.startswith("SIP/2.0"):
            code = int(first.split()[1])
            if method == "INVITE" and code >= 200: # every answer to an INVITE wants an ACK
                u = s.last.get((cid, seq, method))
                if u:
                    remote = h["contact"][0].split(";")[0] if code < 300 and "contact" in h else u[0]
                    via = re.search(r"branch=([^;]+)", h["via"][0])[1]
                    s.tx(f"ACK {remote.strip('<>')} SIP/2.0\r\nVia: SIP/2.0/UDP {s.ip}:{s.port};rport;branch={via if code >= 300 else 'z9hG4bK' + rnd(12)}\r\nMax-Forwards: 70\r\nFrom: {u[1]}\r\nTo: {h['to'][0]}\r\nCall-ID: {cid}\r\nCSeq: {seq} ACK\r\nContent-Length: 0\r\n\r\n")
            if code in (401, 407):
                u = s.last.pop((cid, seq, method), None)
                if not u or method == "ACK": return
                uri, frm, to, extra, b, ct = u; clean = uri.strip("<>").split(">")[0]
                if method == "REGISTER": s.rseq = seq + 1
                if c: c.cseq = max(c.cseq, seq + 1); c.inv = seq + 1 if method == "INVITE" and c.state == "calling" else getattr(c, "inv", 0)
                br = s.request(method, uri, frm, to, cid, seq + 1, extra, b, ct, s.sign(method, clean, h["www-authenticate"][0]))
                if c and method == "INVITE": c.branch = br
                return
            if method == "REGISTER": s.registered = code == 200; return
            if method == "SUBSCRIBE" and code >= 300: s.lamps[s.subs[cid]] = f"refused {code}"; return
            if method == "REFER" and c: c.refer.append(code); return
            if method != "INVITE" or not c: return
            if code < 200:
                if code >= 180: c.state = "ringing" if c.state == "calling" else c.state
                if body: c.media(body)
            elif code < 300:
                c.rtag = re.search(r"tag=([^;>]+)", h["to"][0])[1]; c.remote = h["contact"][0].split(";")[0]; c.media(body)
                if c.state != "ended": c.state = "up"
            elif c.state != "up": c.code = code; c.end(f"{code}")
            return
        m = (first, h, body)
        if method == "INVITE":
            if c: s.reply(m, 200, "OK", c.tag, c.sdp()); return
            c = Call(s, cid, False); s.calls[cid] = c; c.invite, c.head, c.state = m, h, "ringing"
            c.rtag = re.search(r"tag=([^;>]+)", h["from"][0])[1]; c.route = re.sub(r";tag=[^;>]+", "", h["from"][0]); c.remote = h["contact"][0].split(";")[0]
            s.reply(m, 180, "Ringing", c.tag)
            if s.auto and any("answer-after=0" in x for x in h.get("call-info", [])): c.answer()
        elif method == "ACK": pass
        elif method == "BYE": s.reply(m, 200, "OK"); c and c.end("bye")
        elif method == "CANCEL":
            s.reply(m, 200, "OK")
            if c: s.reply(c.invite, 487, "Request Terminated", c.tag); c.end("cancel")
        elif method == "NOTIFY":
            s.reply(m, 200, "OK", rnd()); ev = h.get("event", h.get("o", [""]))[0].split(";")[0]
            if ev == "dialog" and cid in s.subs:
                st = re.search(r"<state>(\w+)</state>|<state [^>]*>(\w+)<", body); s.lamps[s.subs[cid]] = (st[1] or st[2]) if st else "terminated"
            elif ev == "message-summary": s.mail = body
            elif ev == "refer" and c: c.refer.append(body.strip())
            else: s.notes.append(h.get("event", [""])[0])
        else: s.reply(m, 200, "OK")
