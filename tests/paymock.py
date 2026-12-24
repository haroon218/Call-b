#!/usr/bin/env python3
"""A payment service for tests, port 9400. Links are made at POST /v1/links (JSON, cents) or POST /form/links (a form, whole amounts). GET /_state shows them,
POST /_pay {"code":..,"amount":..} pays the newest link of a payment, /_set {"id":..,"state":..} changes one, /_next {"status":500} breaks the next call."""
import http.server, json, threading
from urllib.parse import parse_qs, urlparse
S = {"links": {}, "seq": 0, "next": [], "calls": []}; L = threading.Lock()
class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *a): pass
    def out(self, o, code=200, mime="application/json"):
        b = json.dumps(o).encode() if mime == "application/json" else o.encode(); self.send_response(code); self.send_header("Content-Type", mime); self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
    def run(self):
        raw = self.rfile.read(int(self.headers.get("Content-Length") or 0)); u = urlparse(self.path); kind = self.headers.get("Content-Type", "")
        b = {k: v[0] for k, v in parse_qs(raw.decode()).items()} if "form" in kind and raw[:1] != b"{" else json.loads(raw or b"{}")
        with L:
            if u.path == "/_state": return self.out(S)
            if u.path == "/_reset": S.update(links={}, next=[], calls=[]); return self.out({})
            if u.path == "/_next": S["next"].append(b["status"]); return self.out({})
            if u.path == "/_set": S["links"][b["id"]]["state"] = b["state"]; return self.out({})
            if u.path == "/_pay":
                l = [x for x in S["links"].values() if x["code"] == b["code"]][b.get("n", -1)]; l["state"] = "PAID"; l["got"] = b.get("amount", l["amount"]); return self.out(l)
            if u.path.startswith("/open/"): return self.out(f"<title>Pay</title><h1>Dev Pay</h1><p>{u.path[6:]}</p>", 200, "text/html")
            S["calls"].append([self.command, u.path, self.headers.get("Authorization"), b])
            if S["next"]: return self.out({"error": {"message": "The service is down."}}, S["next"].pop(0))
            p = u.path.strip("/").split("/"); want = {"v1": "Bearer pay-key", "form": "Basic dXNlcjpwYXNz"}.get(p[0])
            if self.headers.get("Authorization") != want: return self.out({"error": {"message": "Invalid API key."}}, 401)
            if self.command == "POST" and len(p) == 2:
                if p[0] == "v1" and (type(b.get("amount")) is not int or "" in b.values() or "" in b.get("customer", {}).values()): return self.out({"error": {"message": "amount must be a whole number, and empty fields are not allowed"}}, 400)
                S["seq"] += 1; i = f"lnk_{S['seq']}"; S["links"][i] = l = {"id": i, "code": b["reference"], "amount": b["amount"], "currency": b["currency"], "state": "CREATED", "got": 0, "in": b}
                return self.out({"data": {"id": i, "links": [{"rel": "self", "href": "x"}, {"rel": "pay", "href": f"http://127.0.0.1:9400/open/{i}"}]}}, 201)
            l = S["links"].get(p[-1])
            return self.out({"data": {"state": l["state"], "received": l["got"]}} if l else {"error": {"message": "No such link."}}, 200 if l else 404)
    do_GET = do_POST = run
if __name__ == "__main__": http.server.ThreadingHTTPServer(("127.0.0.1", 9400), H).serve_forever()
