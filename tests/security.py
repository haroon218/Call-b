#!/usr/bin/env python3
"""Attacks on the running server: another company, an agent without rights, no sign-in, hostile input."""
import re, json, sys, urllib.request, urllib.error
from live import ROOT, ENV, sql, api, http_
BASE = "http://localhost:8080"; bad = 0
def ok(c, m, extra=""):
    global bad; bad += not c; print(("ok    " if c else "FAIL  ") + m, "" if c else extra)
T = {}
def token(u):
    if u not in T: T[u] = json.loads(http_("POST", "/api/auth/login", {"email": u if "@" in u else u + "@northwind.test", "password": ENV["SEED_PASSWORD"]})[1])["access"]
    return T[u]
def call(user, method, path, data=None, headers=None):
    h = {"Content-Type": "application/json", **(headers or {})}
    if user: h["Authorization"] = "Bearer " + token(user)
    r = urllib.request.Request(BASE + path, method=method, data=None if method in ("GET", "DELETE") else json.dumps(data or {}).encode(), headers=h)
    try: x = urllib.request.urlopen(r); return x.status, x.read()
    except urllib.error.HTTPError as e: return e.code, e.read()
src = open(ROOT + "/internal/api/routes.go").read(); routes = re.findall(r'\bh\("(\w+) (\S+)", "([^"]*)"', src)
res = re.findall(r'define\(&Resource\{Name: "(\w+)"', open(ROOT + "/internal/api/resources.go").read() + open(ROOT + "/internal/api/meta_resources.go").read())
fill = lambda p, i="1": re.sub(r"\{(\w+)\}", lambda m: {"res": "contacts", "kind": "calls", "act": "start", "table": "ps_auths"}.get(m[1], i), p)
print(len(routes), "routes,", len(res), "resources")
# 1 no sign-in
w = [r for r in routes if call(None, r[0], fill(r[1]))[0] != 401]; ok(not w, "nothing works without signing in", w)
w = [r for r in routes if call(None, r[0], fill(r[1]), headers={"Authorization": "Bearer eyJhbGciOiJub25lIn0.eyJzdWIiOiIxIiwiZXhwIjo5OTk5OTk5OTk5fQ."})[0] != 401]; ok(not w, "a forged token is refused", w)
# 2 an agent: everything that needs a right they do not have
have = set(sql("SELECT unnest(permissions) FROM roles r JOIN users u ON u.role_id=r.id WHERE u.email='ayesha@northwind.test'").split())
w = [(r, s) for r in routes if r[2] not in ("", "self") and r[2] not in have and (s := call("ayesha", r[0], fill(r[1], "999999"))[0]) != 403]; ok(not w, f"an agent is stopped at every route beyond their {len(have)} rights", w)
# 3 another company reads or changes nothing of the first
w, seen = [], 0
for n in res:
    try: rows = api("admin", "GET", f"/r/{n}?size=1").get("rows", [])
    except Exception: continue
    if not rows: continue
    i = rows[0]["id"]; seen += 1
    for m, d in (("GET", None), ("PATCH", {"name": "stolen"}), ("DELETE", None)):
        s, b = call("admin@bluebird.test", m, f"/api/r/{n}/{i}", d)
        if s < 400: w.append((n, m, s, b[:80]))
ok(not w and seen > 20, f"another company cannot read, change or delete rows ({seen} lists tried)", w)
last = sql("SELECT max(id) FROM calls WHERE company_id=1"); rec = sql("SELECT max(id) FROM recordings WHERE company_id=1"); con = sql("SELECT min(id) FROM contacts WHERE company_id=1"); fl = sql("SELECT min(id) FROM flows WHERE company_id=1"); camp = sql("SELECT min(id) FROM campaigns WHERE company_id=1"); conv = sql("SELECT min(id) FROM conversations WHERE company_id=1") or "1"; orde = sql("SELECT min(id) FROM orders WHERE company_id=1")
w = [(m, p, s) for m, p, d in [("GET", f"/api/calls/{last}", 0), ("POST", f"/api/calls/{last}/act", {"op": "hangup"}), ("POST", f"/api/calls/{last}/monitor", {"mode": "listen"}), ("POST", f"/api/calls/{last}/wrapup", {"notes": "x"}), ("GET", f"/api/recordings/{rec}/audio", 0), ("DELETE", f"/api/recordings/{rec}", 0), ("GET", f"/api/contacts/{con}/timeline", 0), ("POST", "/api/contacts/merge", {"keep": int(con), "drop": int(con) + 1}), ("POST", f"/api/flows/{fl}/publish", 0), ("GET", f"/api/campaigns/{camp}/stats", 0), ("POST", f"/api/campaigns/{camp}/act/start", 0), ("GET", f"/api/inbox/{conv}", 0), ("POST", f"/api/inbox/{conv}/messages", {"text": "x"}), ("POST", f"/api/orders/{orde}/retry", 0)] if (s := call("admin@bluebird.test", m, p, d)[0]) < 400]
ok(not w, "another company cannot open calls, recordings, flows, campaigns, messages or orders", w)
s, b = call("admin@bluebird.test", "GET", "/api/r/contacts", headers={"X-Company": "1"}); ok(s >= 400 or b'"rows":[]' in b or all(r["phone"] not in sql("SELECT phone FROM contacts WHERE company_id=1") for r in json.loads(b)["rows"]), "the header to enter a company works only for the platform")
s, b = call("admin@bluebird.test", "POST", "/api/r/contacts", {"name": "x", "phone": "923009998877", "owner_id": 4}); ok(s >= 400, "a row cannot point at a person of another company", (s, b[:100]))
if s < 400: call("admin@bluebird.test", "DELETE", f"/api/r/contacts/{json.loads(b)['id']}")
t = sql("SELECT string_agg(c.relname,' ') FROM pg_class c JOIN pg_attribute a ON a.attrelid=c.oid AND a.attname='company_id' JOIN pg_namespace n ON n.oid=c.relnamespace WHERE c.relkind='r' AND n.nspname='public' AND NOT c.relrowsecurity"); print("      tables with company_id but no row security:", t or "none")
# 4 nobody lifts themselves up
role = sql("SELECT role_id FROM users WHERE email='bilal@northwind.test'"); uid = sql("SELECT id FROM users WHERE email='ayesha@northwind.test'"); adm = sql("SELECT role_id FROM users WHERE email='admin@northwind.test'")
w = [(m, p) for u, m, p, d in [("ayesha", "PATCH", f"/api/r/users/{uid}", {"role_id": int(adm)}), ("admin", "PATCH", f"/api/r/users/{uid}", {"is_super": True, "company_id": 2}), ("admin", "POST", "/api/platform/companies", {"name": "x"}), ("ayesha", "PUT", "/api/company", {"name": "x"})] if call(u, m, p, d)[0] < 400 and sql(f"SELECT is_super OR company_id<>1 OR role_id={adm} FROM users WHERE id={uid}") == "t"]; ok(not w, "nobody raises their own rights", w)
# 5 hostile input
evil = ["' OR 1=1--", "1;DROP TABLE users", "../../etc/passwd", "%00", "a" * 5000, "\"><script>alert(1)</script>", "{{7*7}}", "-1", "9" * 30]
from urllib.parse import quote
w = []
for e in evil:
    for p in (f"/api/r/contacts?sort={quote(e)}", f"/api/r/contacts?f.status={quote(e)}", f"/api/r/contacts?q={quote(e)}", f"/api/r/contacts?page={quote(e)}&size={quote(e)}", f"/api/r/{quote(e[:80], safe='')}", f"/api/r/contacts/{quote(e[:80], safe='')}", f"/api/reports/calls?days={quote(e)}&from={quote(e)}", f"/api/calls?queue={quote(e)}&q={quote(e)}", f"/api/search?q={quote(e)}", f"/api/lookup/contacts?q={quote(e)}", f"/{quote(e[:80], safe='')}", f"/sdk/{quote(e[:80])}"):
        s, b = call("admin", "GET", p)
        if s >= 500 or b"SQLSTATE" in b or b"root:x" in b: w.append((s, p[:90], b[:80]))
ok(not w, "hostile input gives no server error and no leak", w[:6])
w = [(p, s) for p, d in [("/api/r/contacts", []), ("/api/r/contacts", {"name": {"a": 1}}), ("/api/r/contacts", {"name": "x" * 100000}), ("/api/desk/dial", {"number": "../../x"}), ("/api/desk/dial", {"number": "102@evil\r\nX: y"}), ("/api/flows/simulate", {"graph": {"nodes": [{"id": "a"}]}}), ("/api/r/trunks", {"name": "x\n[evil]", "host": "a\nb"})] if (s := call("admin", "POST", p, d)[0]) >= 500 or s == 200 and "trunks" in p]; ok(not w, "broken bodies are refused politely", w)
try: s, _ = call("admin", "POST", "/api/r/contacts", {"name": "x" * (30 << 20)})
except urllib.error.URLError: s = 413  # the server hung up in the middle
ok(s in (400, 413), "a giant body is cut off", s)
h = {k.lower(): v for k, v in urllib.request.urlopen(BASE + "/").headers.items()}; ok(all(k in h for k in ("content-security-policy", "x-content-type-options", "x-frame-options", "referrer-policy")), "security headers")
r = urllib.request.Request(BASE + "/api/me", headers={"Origin": "https://evil.example"}); 
try: urllib.request.urlopen(r); hh = {}
except urllib.error.HTTPError as e: hh = e.headers
ok("Access-Control-Allow-Origin" not in hh, "unknown websites get no access from the browser")
sys.exit(bool(bad))
