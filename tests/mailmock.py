#!/usr/bin/env python3
"""Stand-in for a mail server. SMTP on :9600 (sign-in crm / mail-pass, no encryption), what arrived on :9601/_log.
POST /_set {"after": "451 later"} changes the answer to the next emails; {"after": ""} is normal again."""
import base64, email, email.policy, http.server, json, socketserver, threading
log, conf = [], {"after": ""}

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
                log.append({"from": frm, "to": to, "head": {k: str(v) for k, v in m.items()}, "text": text.get_content() if text else "", "html": html.get_content() if html else "", "files": [{"name": f.get_filename(), "mime": f.get_content_type(), "size": len(f.get_content()), "text": f.get_content() if f.get_content_maintype() == "text" else ""} for f in m.iter_attachments()]})
                self.say("250 ok")
            elif c == "QUIT": self.say("221 bye"); return
            else: self.say("250 ok")

class Web(http.server.BaseHTTPRequestHandler):
    def do_GET(self): b = json.dumps(log).encode(); self.send_response(200); self.end_headers(); self.wfile.write(b)
    def do_POST(self):
        d = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if d.get("clear"): log.clear()
        conf.update({k: v for k, v in d.items() if k in conf}); self.send_response(200); self.end_headers()
    def log_message(self, *a): pass

socketserver.ThreadingTCPServer.allow_reuse_address = True
threading.Thread(target=socketserver.ThreadingTCPServer(("127.0.0.1", 9600), Mail).serve_forever, daemon=True).start()
http.server.ThreadingHTTPServer(("127.0.0.1", 9601), Web).serve_forever()
