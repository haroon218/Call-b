#!/usr/bin/env python3
"""Pop-ups: rules, who gets which, entries through a form, counting, two versions, sales after it, limits between companies. How they look and when they show is tested in call-f/tests/popups.cjs.
Usage: python3 tests/popups.py [name ...]"""
import json, sys, time, traceback
from live import api, http_, sql, wait, PORT
from providers import refused
from outreach import person, group, num, U, T
import sites
from sites import site, V, item
def new(**k): return api("admin", "POST", "/r/site_boxes", {"name": f"{U} box", "site_id": int(sql(f"SELECT id FROM sites WHERE name='{U} shop'")), "kind": "middle", "enabled": True, "content": {"goal": "note", "title": "Hello"}, "rules": {}, **k})["id"]
def put(n, **k): return api("admin", "PATCH", f"/r/site_boxes/{n}", k)
def got(v, path="/", **k): return [b["id"] for b in v.page(path, **k).get("boxes", [])]
class P(V): # what the browser says about a box
    def act(me, box, a, **k):
        import http.client
        h = http.client.HTTPConnection("127.0.0.1", PORT, source_address=(me.ip, 0)); h.request("POST", f"/w/{me.pub}/b", json.dumps({"box": box, "a": a, "v": me.key, "p": "/x", **k}), {"Content-Type": "text/plain", "User-Agent": me.ua, "Origin": f"https://{me.host}"}); r = h.getresponse(); b = r.read(); return r.status, json.loads(b) if b else {}
def clear(): sql(f"DELETE FROM site_boxes WHERE name LIKE '{U}%'")
def day(n): return sql(f"SELECT version||':'||shown||' '||clicked||' '||done||' '||closed FROM site_box_days WHERE box_id={n} ORDER BY version")

def t_check():
    site(); clear(); ok = {"goal": "link", "title": "A", "button": "Go", "url": "/sale"}
    for f, c in [("content", {"goal": "x", "title": "A"}), ("content", {"goal": "note"}), ("content", {**ok, "url": "javascript:alert(1)"}), ("content", {**ok, "url": "//evil.test"}), ("content", {**ok, "url": ""}), ("content", {"goal": "code", "title": "A"}), ("content", {**ok, "image": "http://x.test/a.png"}), ("content", {**ok, "accent": "red"})]: refused(f, "admin", "POST", "/r/site_boxes", {"name": U + " bad", "site_id": int(sql(f"SELECT id FROM sites WHERE name='{U} shop'")), "content": c})
    n = new(content=ok)
    for r in [{"scroll": 200}, {"after": -1}, {"who": "all"}, {"ways": ["moon"]}, {"device": "tv"}, {"again": 9999}]: refused("rules", "admin", "PATCH", f"/r/site_boxes/{n}", {"rules": r})
    refused("form_id", "admin", "POST", "/r/site_boxes", {"name": U + " bad", "site_id": int(sql(f"SELECT id FROM sites WHERE name='{U} shop'")), "content": {"goal": "form", "title": "A", "button": "Go"}})
    put(n, content={**ok, "url": "https://wa.me/923001234567", "evil": "<script>"}, other={"goal": "note", "text": "B"}); assert "evil" not in sql(f"SELECT content FROM site_boxes WHERE id={n}"); put(n, other=None); assert sql(f"SELECT other IS NULL FROM site_boxes WHERE id={n}") == "t"
    x = api("admin", "POST", "/site-boxes/preview", {"kind": "top", "content": ok, "rules": {}}); assert x["accent"].startswith("#") and x["content"]["button"] == "Go"; c, b = http_("GET", "/w/box.js")[:2]; assert c == 200 and b"__sybox" in b; assert b"/w/box.js" in http_("GET", "/w/preview")[1]

def t_who():
    p = site(); clear(); a = {k: new(rules={"who": k} if k != "all" else {}) for k in ("all", "new", "back", "unknown", "known", "bought", "not_bought")}; name = {n: k for k, n in a.items()}; see = lambda v, **k: sorted(name[i] for i in got(v, **k) if i in name)
    v = P(p); assert see(v) == ["all", "new", "not_bought", "unknown"], see(v); assert "who" not in json.dumps(v.page("/")["boxes"][0]["rules"]); sql(f"UPDATE visits SET last_at=now()-interval '1 hour' WHERE visitor_id=(SELECT id FROM visitors WHERE key='{v.key}')"); assert see(v) == ["all", "back", "not_bought", "unknown"]
    t = T + "p"; k, _, e = person(t); v.say(who={"email": e}); assert see(v) == ["all", "back", "known", "not_bought"]; v.say({"k": "order", "id": U + "p1", "price": 50}); assert see(v) == ["all", "back", "bought", "known"]; x = P(p, key=""); assert see(x) == ["all", "new", "not_bought", "unknown"]
    clear(); g = group(t); n = new(segment_id=g); assert got(v) == [n] and got(P(p)) == []; put(n, segment_id=None, rules={"ways": ["social"]}); time.sleep(.1); assert got(v) == [] and got(P(p), r="https://www.instagram.com/") == [n]; w = P(p, key=""); assert got(w, r="https://www.instagram.com/") == [n] and got(P(p, key="")) == []
    put(n, rules={}, starts_at="2099-01-01T00:00:00Z"); assert got(P(p)) == []; put(n, starts_at=None, ends_at="2020-01-01T00:00:00Z"); assert got(P(p)) == []; put(n, ends_at=None, enabled=False); assert got(P(p)) == []; put(n, enabled=True); assert got(P(p)) == [n] and P(p).say({"k": "search", "n": "x"}) == {}

def t_entry():
    p = site(); clear(); f = api("admin", "POST", "/r/web_forms", {"name": f"{U} popform", "fields": ["name", "email"], "ask": "Yes, offers", "ask_ways": ["email"], "tag": U + "pop"})["id"]; n = new(form_id=f, content={"goal": "form", "title": "10% off", "button": "Get it", "code": "TEN"}, other={"goal": "form", "title": "5% off", "button": "Get it"}); wh = api("admin", "POST", "/r/webhooks", {"name": U + " pw", "url": "http://127.0.0.1:9602/x", "events": ["lead.received"]})
    v = P(p); b = v.page()["boxes"][0]; assert [x["name"] for x in b["fields"]] == ["name", "email"] and b["fields"][1]["type"] == "email" and b["fields"][1]["need"] and b["ask"] == "Yes, offers" and b["other"]["title"] == "5% off" and U not in json.dumps(b), b
    assert v.act(n, "shown")[0] == 204 and v.act(n, "closed")[0] == 204; e = f"pop{num()}@shop.test"; c, r = v.act(n, "done", f={"name": "Pop"}); assert c == 400 and r["error"]["field"] == "email", (c, r); c, r = v.act(n, "done", f={"name": "Pop", "email": "nonsense"}); assert c == 400, (c, r)
    c, r = v.act(n, "done", n=2, f={"name": "Pop Up", "email": e, "_offers": "1"}); assert c == 200, r; k = v.sql("contact_id"); assert sql(f"SELECT source||'|'||array_to_string(tags,',') FROM contacts WHERE id={k}") == f"website|{U}pop" and sql(f"SELECT words FROM consents WHERE contact_id={k} AND yes AND way='email'") == "Yes, offers" and day(n) == "1:1 0 0 1\n2:0 0 1 0", day(n)
    wait("the event says which pop-up", lambda: sql(f"SELECT payload->>'popup' FROM webhook_deliveries WHERE event='lead.received' AND payload->>'contact_id'='{k}'") == f"{U} box", 15)
    q = sql("SELECT count(*) FROM contacts WHERE company_id=1"); c, r = P(p).act(n, "done", f={"name": "Bot", "email": "bot" + e, "_website": "x"}); assert c == 200 and sql("SELECT count(*) FROM contacts WHERE company_id=1") == q and day(n).endswith("2:0 0 1 0")
    v.say({"k": "order", "id": U + "p2", "price": 700}); r = api("admin", "GET", f"/site-boxes/{n}/results"); assert r["versions"][1]["orders"] == 1 and r["versions"][1]["amount"] == 700 and r["versions"][0]["orders"] == 0 and r["series"][0]["shown"] == 1, r
    assert P(p, host="evil.test").act(n, "shown")[0] == 403 and P(p).act(99999999, "shown")[0] == 404 and P(p).act(n, "drop")[0] == 400; x = P(p); assert [x.act(n, "done", f={"name": "a", "email": f"m{i}{e}"})[0] for i in range(11)][-1] == 429
    m = new(content={"goal": "link", "title": "A", "button": "b", "url": "/"}); assert P(p).act(m, "done", f={})[0] == 400; w = P(p); w.page(); w.act(m, "clicked"); assert day(m) == "1:0 1 0 0" and sql(f"SELECT count(*) FROM site_box_people WHERE box_id={m}") == "1"

def t_rights():
    site(); n = new(); assert api("ayesha", "GET", "/r/site_boxes", ok=False)[0] == 403; b = lambda *x: api("admin@bluebird.test", *x, ok=False)[0]; assert b("GET", f"/r/site_boxes/{n}") in (403, 404) and b("PATCH", f"/r/site_boxes/{n}", {"name": "x"}) in (403, 404)
    r = api("admin@bluebird.test", "GET", f"/site-boxes/{n}/results", ok=False); assert r[0] in (403, 404) or not any(v["shown"] for v in (json.loads(r[1]) if isinstance(r[1], (bytes, str)) else r[1])["versions"])

TESTS = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0
    for k in sys.argv[1:] or TESTS:
        t0 = time.time()
        try: TESTS[k](); print(f"ok   {k} ({time.time() - t0:.0f}s)", flush=True)
        except BaseException: bad += 1; print(f"FAIL {k}"); traceback.print_exc()
    clear(); sql(f"DELETE FROM sites WHERE name='{U} shop'; DELETE FROM web_forms WHERE name LIKE '{U}%'; DELETE FROM webhooks WHERE name LIKE '{U}%'; DELETE FROM segments WHERE name LIKE '%{U}%'"); sys.exit(bad)
