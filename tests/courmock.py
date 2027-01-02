#!/usr/bin/env python3
"""A courier for tests, port 9500. GET /v1/track/<number> (header X-Api-Key: courier-key) or POST /form/track (number=..) tell where a parcel is.
POST /_set {"number":..,"status":..,"text":..,"city":..,"at":..,"eta":..} moves a parcel, /_next {"status":500} breaks the next call, GET /_calls shows them."""
import http.server, json, threading, time
from urllib.parse import parse_qs, unquote, urlparse
S = {"parcels": {}, "next": [], "calls": [], "told": []}; L = threading.Lock()
class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *a): pass
    def out(self, o, code=200):
        b = json.dumps(o).encode(); self.send_response(code); self.send_header("Content-Type", "application/json"); self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
    def run(self):
        raw = self.rfile.read(int(self.headers.get("Content-Length") or 0)).decode(); p = urlparse(self.path).path
        with L:
            if p == "/_calls": return self.out(S["calls"])
            if p == "/_reset": S.update(parcels={}, next=[], calls=[], told=[]); return self.out({})
            if p == "/_told": return self.out(S["told"])
            if p == "/v1/ndr":  # what a customer wants with a parcel that could not be handed over
                if self.headers.get("X-Api-Key") != "courier-key": return self.out({"message": "Wrong key."}, 401)
                if S["next"]: return self.out({"message": "The service is down."}, S["next"].pop(0))
                b = json.loads(raw); S["told"].append(b); return self.out({"ok": b.get("action") in ("RE-ATTEMPT", "RETURN", "PICKUP"), "message": "Unknown action"})
            if p == "/_next": S["next"].append(json.loads(raw)["status"]); return self.out({})
            if p == "/_set":
                b = json.loads(raw); x = S["parcels"].setdefault(b["number"], {"events": []}); x["status"] = b["status"]; x["eta"] = b.get("eta", x.get("eta", "")); x["events"].append({"text": b.get("text", b["status"]), "city": b.get("city", ""), "at": b.get("at") or int(time.time())}); return self.out({})
            n = unquote(p.split("/")[-1]) if p.startswith("/v1/") else parse_qs(raw).get("number", [""])[0]; S["calls"].append(n)
            if S["next"]: return self.out({"message": "The tracking service is down."}, S["next"].pop(0))
            if p.startswith("/v1/") and self.headers.get("X-Api-Key") != "courier-key": return self.out({"message": "Wrong key."}, 401)
            x = S["parcels"].get(n)
            return self.out({"data": {"shipment": {"number": n, "status": x["status"], "eta": x["eta"], "events": x["events"]}}} if x else {"message": "No such parcel."}, 200 if x else 404)
    do_GET = do_POST = run
if __name__ == "__main__": http.server.ThreadingHTTPServer(("127.0.0.1", 9500), H).serve_forever()
