#!/usr/bin/env python3
"""Stand-in for a mail server. SMTP on :9600 (sign-in crm / mail-pass, no encryption), what arrived on :9601/_log.
POST /_set {"after": "451 later"} changes the answer to the next emails; {"after": ""} is normal again.
IMAP on :9602 (support / mail-pass): POST /_in with a whole email puts it into the mailbox, /_imap shows what is there and what was read.
Any other name (x@y / mail-pass, or a token good-...) has a mailbox of its own: POST /_in?box=x@y, &folder=sent and &days=12 for an old one. /_imap?box=x@y says what was looked at and what was fetched."""
import base64, email, email.policy, http.server, json, re, socketserver, threading, urllib.parse
log, conf, box = [], {"after": ""}, [] # box: [uid, bytes, read]
own = {} # address: {"INBOX": [[uid, bytes, read, days, heads, fetched]], "Sent Items": []}
def mine(a): return own.setdefault(a, {"INBOX": [], "Sent Items": []})
def token(s): # XOAUTH2
    m = re.fullmatch(r"user=(.+?)\x01auth=Bearer (.+?)\x01\x01", base64.b64decode(s).decode()); return m[1] if m and m[2].startswith("good-") else None

class Mail(socketserver.StreamRequestHandler):
    def say(self, s): self.wfile.write((s + "\r\n").encode())
    def line(self): return self.rfile.readline().decode("utf-8", "replace").rstrip("\r\n")
    def handle(self):
        who, frm, to = "", "", []; self.say("220 mail.test")
        while True:
            raw = self.rfile.readline()
            if not raw: return
            l = raw.decode("utf-8", "replace").strip(); c = l.upper()
            if c.startswith("EHLO"): self.say("250-mail.test"); self.say("250 AUTH PLAIN LOGIN XOAUTH2")
            elif c.startswith("AUTH PLAIN"):
                p = base64.b64decode(l.split()[2]).decode().split("\0")
                if p[1:] == ["crm", "mail-pass"] or "@" in p[1] and p[2] == "mail-pass": who = p[1]; self.say("235 ok")
                else: self.say("535 5.7.8 Username and Password not accepted")
            elif c.startswith("AUTH XOAUTH2"):
                who = token(l.split()[2]) or ""
                if who: self.say("235 ok")
                else: self.say("334 " + base64.b64encode(b'{"status":"401"}').decode()); self.line(); self.say("535 5.7.8 Username and Password not accepted")
            elif c.startswith("MAIL"):
                if not who: self.say("530 5.7.0 Authentication required")
                else: frm, to = l.split("<")[1].split(">")[0], []; self.say("250 ok")
            elif c.startswith("RCPT"):
                a = l.split("<")[1].split(">")[0]
                if a.startswith("nobody"): self.say("550 5.1.1 No such user here")
                else: to.append(a); self.say("250 ok")
            elif c == "DATA":
                self.say("354 go"); b = b""
                while True:
                    x = self.rfile.readline()
                    if x in (b".\r\n", b""): break
                    b += x[1:] if x.startswith(b".") else x
                if conf["after"]: self.say(conf["after"]); continue
                m = email.message_from_bytes(b, policy=email.policy.default); text, html = m.get_body(("plain",)), m.get_body(("html",))
                log.append({"raw": base64.b64encode(b).decode(), "from": frm, "to": to, "head": {k: str(v) for k, v in m.items()}, "text": text.get_content() if text else "", "html": html.get_content() if html else "", "files": [{"name": f.get_filename(), "mime": f.get_content_type(), "size": len(f.get_content()), "text": f.get_content() if f.get_content_maintype() == "text" else ""} for f in m.iter_attachments()]})
                self.say("250 ok")
            elif c == "QUIT": self.say("221 bye"); return
            else: self.say("250 ok")

class Imap(socketserver.StreamRequestHandler):
    def handle(self):
        say = lambda x: self.wfile.write(x if isinstance(x, bytes) else (x + "\r\n").encode()); say("* OK mail.test"); on = False; me = None; box = globals()["box"]
        for l in self.rfile:
            tag, _, c = l.decode().strip().partition(" "); u = c.upper(); end = "OK done"
            if u.startswith("LOGIN"):
                on = c[6:] == '"support" "mail-pass"'; m = re.fullmatch(r'"(\S+@\S+)" "mail-pass"', c[6:]); me = m and mine(m[1]); on = on or bool(m); end = "OK in" if on else "NO [AUTHENTICATIONFAILED] Invalid credentials"
            elif u.startswith("AUTHENTICATE XOAUTH2"):
                a = token(c.split()[2]); on = bool(a); me = mine(a) if a else None; end = "OK in"
                if not a: say("+ " + base64.b64encode(b'{"status":"400"}').decode()); self.rfile.readline(); end = "NO AUTHENTICATE failed."
            elif u == "LOGOUT": say("* BYE"); say(f"{tag} OK"); return
            elif not on: end = "BAD sign in first"
            elif u.startswith("LIST"): say('* LIST (\\HasNoChildren) "/" "INBOX"'); say('* LIST (\\HasNoChildren \\Sent) "/" "Sent Items"')
            elif me and u.startswith("SELECT"):
                box = me.get(c[8:-1])
                if box is None: box = []; end = "NO [NONEXISTENT] Unknown mailbox"
                else: say("* OK [UIDVALIDITY 9] ok"); say(f"* OK [UIDNEXT {len(box) + 101}] ok")
            elif me and u.startswith("UID SEARCH SINCE"):
                import datetime; d = (datetime.date.today() - datetime.datetime.strptime(c.split()[3], "%d-%b-%Y").date()).days; say("* SEARCH" + "".join(f" {x[0]}" for x in box if x[3] <= d))
            elif me and "HEADER.FIELDS" in u:
                x = next((x for x in box if x[0] == int(c.split()[2])), None)
                if x: x[4] += 1; h = b"\r\n".join(l for l in re.sub(rb"\r\n[ \t]+", b" ", x[1].split(b"\r\n\r\n")[0]).split(b"\r\n") if l.split(b":")[0].upper().decode() in u) + b"\r\n\r\n"; say(f"* 1 FETCH (UID {x[0]} BODY[HEADER.FIELDS (FROM)] {{{len(h)}}}\r\n".encode() + h + b")\r\n")
            elif u.startswith("SELECT"):
                if '"INBOX"' in u: say(f"* {len(box)} EXISTS"); say("* OK [UIDVALIDITY 7] ok"); say(f"* OK [UIDNEXT {len(box) + 101}] ok")
                else: end = "NO [NONEXISTENT] Unknown mailbox"
            elif u.startswith("UID SEARCH"):
                a = int(re.search(r"UID (\d+):", u[4:])[1]); say("* SEARCH" + "".join(f" {x[0]}" for x in box if x[0] >= a or x is box[-1]))
            elif u.startswith("UID"):
                x = next((x for x in box if x[0] == int(c.split()[2])), None)
                if x and "SIZE" in u: say(f"* 1 FETCH (UID {x[0]} RFC822.SIZE {len(x[1])})")
                elif x and "PEEK" in u: len(x) > 5 and x.__setitem__(5, True); say(f"* 1 FETCH (UID {x[0]} BODY[] {{{len(x[1])}}}\r\n".encode() + x[1] + b")\r\n")
                elif x and "STORE" in u: x[2] = True
            say(f"{tag} {end}")

class Web(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        q = {k: v[0] for k, v in urllib.parse.parse_qs(urllib.parse.urlparse(self.path).query).items()}
        if q.get("box"): b = json.dumps({f: [[x[0], x[4], x[5], x[2]] for x in l] for f, l in mine(q["box"]).items()}).encode(); self.send_response(200); self.end_headers(); self.wfile.write(b); return
        b = json.dumps([[x[0], x[2]] for x in box] if self.path == "/_imap" else log).encode(); self.send_response(200); self.end_headers(); self.wfile.write(b)
    def do_POST(self):
        b = self.rfile.read(int(self.headers["Content-Length"]))
        q = {k: v[0] for k, v in urllib.parse.parse_qs(urllib.parse.urlparse(self.path).query).items()}
        if q.get("box"): l = mine(q["box"])["Sent Items" if q.get("folder") == "sent" else "INBOX"]; l.append([len(l) + 101, b.replace(b"\r\n", b"\n").replace(b"\n", b"\r\n"), False, int(q.get("days", 0)), 0, False]); self.send_response(200); self.end_headers(); return
        if self.path == "/_in": box.append([len(box) + 101, b.replace(b"\r\n", b"\n").replace(b"\n", b"\r\n"), False]); self.send_response(200); self.end_headers(); return
        d = json.loads(b)
        if d.get("clear"): log.clear()
        conf.update({k: v for k, v in d.items() if k in conf}); self.send_response(200); self.end_headers()
    def log_message(self, *a): pass

socketserver.ThreadingTCPServer.allow_reuse_address = True
threading.Thread(target=socketserver.ThreadingTCPServer(("127.0.0.1", 9600), Mail).serve_forever, daemon=True).start()
threading.Thread(target=socketserver.ThreadingTCPServer(("127.0.0.1", 9602), Imap).serve_forever, daemon=True).start()
http.server.ThreadingHTTPServer(("127.0.0.1", 9601), Web).serve_forever()
