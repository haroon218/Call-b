#!/usr/bin/env python3
"""An SMS service for tests, port 9700. POST /v1/messages (JSON, Bearer sms-key) or /form/send (a form, Basic auth, answers with plain text). GET /_state shows the texts,
/_next {"status":500} breaks the next call, /_report {"id":..,"state":..} tells the panel what became of a text, /_in {"hook":..,"from":..,"text":..} is a text of a customer."""
import http.server, json, threading, time, urllib.request
from urllib.parse import parse_qs, urlencode, urlparse
S = {"texts": [], "seq": 0, "next": []}; L = threading.Lock()
def tell(url, m, form=False):
    b = urlencode(m).encode() if form else json.dumps(m).encode()
    with urllib.request.urlopen(urllib.request.Request(url, b, {"Content-Type": "application/x-www-form-urlencoded" if form else "application/json"})) as f: return f.status
class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *a): pass
    def out(self, o, code=200, mime="application/json"):
        b = json.dumps(o).encode() if mime == "application/json" else o.encode(); self.send_response(code); self.send_header("Content-Type", mime); self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
    def run(self):
        raw = self.rfile.read(int(self.headers.get("Content-Length") or 0)); p = urlparse(self.path).path; form = "form" in self.headers.get("Content-Type", "")
        b = {k: v[0] for k, v in parse_qs(raw.decode()).items()} if form else json.loads(raw or b"{}")
        if p == "/_state": return self.out(S)
        if p == "/_reset": S.update(texts=[], next=[]); return self.out({})
        if p == "/_next": S["next"].append(b["status"]); return self.out({})
        if p == "/_report":
            t = next(x for x in S["texts"] if x["id"] == b["id"]); return self.out({"code": tell(t["hook"], {"MessageSid": t["id"], "MessageStatus": b["state"]}, True)})
        if p == "/_in": return self.out({"code": tell(b["hook"], {"MessageSid": f"in-{time.time()}", "From": b["from"], "Body": b["text"]}, True)})
        with L:
            if S["next"]: return self.out({"message": "The service is down."}, S["next"].pop(0))
            if self.headers.get("Authorization") not in ("Bearer sms-key", "Basic dXNlcjpwYXNz"): return self.out({"message": "Invalid key"}, 401)
            if b.get("to", "").endswith("0000"): return self.out({"message": "This number does not exist"}, 400)
            S["seq"] += 1; t = {"id": f"SM{S['seq']}", "to": b["to"], "from": b.get("from"), "text": b["text"], "hook": b.get("hook", "")}; S["texts"].append(t)
        return self.out("OK", 200, "text/plain") if p == "/form/send" else self.out({"data": {"id": t["id"], "status": "queued"}}, 201)
    do_GET = do_POST = run
if __name__ == "__main__": http.server.ThreadingHTTPServer(("127.0.0.1", 9700), H).serve_forever()
