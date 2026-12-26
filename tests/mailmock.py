#!/usr/bin/env python3
"""Stand-in for a mail server. SMTP on :9600 (sign-in crm / mail-pass, no encryption), what arrived on :9601/_log.
POST /_set {"after": "451 later"} changes the answer to the next emails; {"after": ""} is normal again.
IMAP on :9602 (support / mail-pass): POST /_in with a whole email puts it into the mailbox, /_imap shows what is there and what was read."""
import base64, email, email.policy, http.server, json, re, socketserver, threading
log, conf, box = [], {"after": ""}, [] # box: [uid, bytes, read]

class Mail(socketserver.StreamRequestHandler):
    def say(self, s): self.wfile.write((s + "\r\n").encode())
    def line(self): return self.rfile.readline().decode("utf-8", "replace").rstrip("\r\n")
    def handle(self):
        who, frm, to = "", "", []; self.say("220 mail.test")
        while True:
            raw = self.rfile.readline()
            if not raw: return
            l = raw.decode("utf-8", "replace").strip(); c = l.upper()
            if c.startswith("EHLO"): self.say("250-mail.test"); self.say("250 AUTH PLAIN LOGIN")
            elif c.startswith("AUTH PLAIN"):
                p = base64.b64decode(l.split()[2]).decode().split("\0")
                if p[1:] == ["crm", "mail-pass"]: who = p[1]; self.say("235 ok")
                else: self.say("535 5.7.8 Username and Password not accepted")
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
        say = lambda x: self.wfile.write(x if isinstance(x, bytes) else (x + "\r\n").encode()); say("* OK mail.test"); on = False
        for l in self.rfile:
            tag, _, c = l.decode().strip().partition(" "); u = c.upper(); end = "OK done"
            if u.startswith("LOGIN"):
                on = c[6:] == '"support" "mail-pass"'; end = "OK in" if on else "NO [AUTHENTICATIONFAILED] Invalid credentials"
            elif u == "LOGOUT": say("* BYE"); say(f"{tag} OK"); return
            elif not on: end = "BAD sign in first"
            elif u.startswith("SELECT"):
                if '"INBOX"' in u: say(f"* {len(box)} EXISTS"); say("* OK [UIDVALIDITY 7] ok"); say(f"* OK [UIDNEXT {len(box) + 101}] ok")
                else: end = "NO [NONEXISTENT] Unknown mailbox"
            elif u.startswith("UID SEARCH"):
                a = int(re.search(r"UID (\d+):", u[4:])[1]); say("* SEARCH" + "".join(f" {x[0]}" for x in box if x[0] >= a or x is box[-1]))
            elif u.startswith("UID"):
                x = next((x for x in box if x[0] == int(c.split()[2])), None)
                if x and "SIZE" in u: say(f"* 1 FETCH (UID {x[0]} RFC822.SIZE {len(x[1])})")
                elif x and "PEEK" in u: say(f"* 1 FETCH (UID {x[0]} BODY[] {{{len(x[1])}}}\r\n".encode() + x[1] + b")\r\n")
                elif x and "STORE" in u: x[2] = True
            say(f"{tag} {end}")

class Web(http.server.BaseHTTPRequestHandler):
    def do_GET(self): b = json.dumps([[x[0], x[2]] for x in box] if self.path == "/_imap" else log).encode(); self.send_response(200); self.end_headers(); self.wfile.write(b)
    def do_POST(self):
        b = self.rfile.read(int(self.headers["Content-Length"]))
        if self.path == "/_in": box.append([len(box) + 101, b.replace(b"\r\n", b"\n").replace(b"\n", b"\r\n"), False]); self.send_response(200); self.end_headers(); return
        d = json.loads(b)
        if d.get("clear"): log.clear()
        conf.update({k: v for k, v in d.items() if k in conf}); self.send_response(200); self.end_headers()
    def log_message(self, *a): pass

socketserver.ThreadingTCPServer.allow_reuse_address = True
threading.Thread(target=socketserver.ThreadingTCPServer(("127.0.0.1", 9600), Mail).serve_forever, daemon=True).start()
threading.Thread(target=socketserver.ThreadingTCPServer(("127.0.0.1", 9602), Imap).serve_forever, daemon=True).start()
http.server.ThreadingHTTPServer(("127.0.0.1", 9601), Web).serve_forever()
