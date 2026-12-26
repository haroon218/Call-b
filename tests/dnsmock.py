#!/usr/bin/env python3
"""Stand-in for the DNS. UDP on :9530. POST :9531/_set {"name": {"TXT": ["..."], "MX": ["mx.x."]}} sets the records of names (null deletes), {"_down": true} stops answering."""
import http.server, json, socketserver, struct, threading
zone, conf = {}, {"down": False}
def pack(name): return b"".join(bytes([len(p)]) + p.encode() for p in name.strip(".").split(".")) + b"\0"
class Dns(socketserver.BaseRequestHandler):
    def handle(self):
        b, sock = self.request
        if conf["down"]: return
        i, parts = 12, []
        while b[i]: parts.append(b[i + 1:i + 1 + b[i]].decode()); i += 1 + b[i]
        q = b[12:i + 5]; kind = struct.unpack(">H", b[i + 1:i + 3])[0]; name = ".".join(parts).lower(); rec = zone.get(name); out = []
        for t in (rec or {}).get({16: "TXT", 15: "MX"}.get(kind, ""), []):
            t = t.encode(); d = b"".join(bytes([len(t[k:k + 255])]) + t[k:k + 255] for k in range(0, len(t), 255)) if kind == 16 else struct.pack(">H", 10) + pack(t.decode())
            out.append(b"\xc0\x0c" + struct.pack(">HHIH", kind, 1, 1, len(d)) + d)
        known = rec is not None or any(k.endswith("." + name) for k in zone)
        ans = b[:2] + struct.pack(">HHHHH", 0x8180 | (0 if known else 3), 1, len(out), 0, 0) + q + b"".join(out)
        if len(ans) > 1200: ans = b[:2] + struct.pack(">HHHHH", 0x8380, 1, 0, 0, 0) + q
        sock.sendto(ans, self.client_address)
class Web(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        for k, v in json.loads(self.rfile.read(int(self.headers["Content-Length"]))).items():
            if k == "_down": conf["down"] = v
            elif v is None: zone.pop(k.lower(), None)
            else: zone[k.lower()] = v
        self.send_response(200); self.end_headers()
    def do_GET(self): self.send_response(200); self.end_headers(); self.wfile.write(json.dumps(zone).encode())
    def log_message(self, *a): pass
socketserver.ThreadingUDPServer.allow_reuse_address = True; http.server.ThreadingHTTPServer.allow_reuse_address = True
threading.Thread(target=socketserver.ThreadingUDPServer(("127.0.0.1", 9530), Dns).serve_forever, daemon=True).start()
http.server.ThreadingHTTPServer(("127.0.0.1", 9531), Web).serve_forever()
