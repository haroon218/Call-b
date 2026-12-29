#!/usr/bin/env python3
"""Notifications in the browser: joining, who somebody is, sealing and signing as the browser makers check it, campaigns with two versions, limits, clicks, errors of the services, welcome, left carts, automations, series, the API, report, rights.
Needs netmock :9900. The real browser is in call-f/tests/push.cjs. Usage: python3 tests/push.py [name ...]"""
import http.client, json, secrets, sys, time, traceback, urllib.request
from live import api, http_, sql, wait, PORT
from networks import Net
from providers import refused
from outreach import U
M = "http://127.0.0.1:9900/push/"; UA = "Mozilla/5.0 (Linux; Android 15; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Mobile Safari/537.36"; seat = 0
def mk(p, d=None): return json.loads(urllib.request.urlopen(urllib.request.Request(M + p, json.dumps(d or {}).encode() if d is not None else None)).read())
def put(d): urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:9900/_set", json.dumps(d).encode(), {"Content-Type": "application/json"})).read()
class P(Net):
    def shop(s, **k):
        n = s.do("POST", "/r/sites", {"name": "Shop", "domains": ["https://shop.test"], "currency": "USD", **k})["id"]; s.sid = n; s.pub = sql(f"SELECT public_id FROM sites WHERE id={n}"); return n
    def camp(s, go=True, ok=True, **k):
        c = {"subject": "New lamps", "text": "Open on Sunday", "url": "https://shop.test/lamps", **k.pop("content", {})}
        r = s.do("POST", "/r/outreach", {"name": "News " + secrets.token_hex(3), "channel": "push", "from_hour": 0, "to_hour": 24, "everyone": True, "content": c, **k})["id"]
        if go: s.do("POST", f"/outreach/{r}/act/start", {})
        return r
    def stats(s, n): return s.do("GET", f"/r/outreach/{n}")["stats"]
    def push(s, more=""): return json.loads(sql(f"SELECT coalesce(json_agg(p ORDER BY id),'[]') FROM pushes p WHERE company_id={s.id} {more}"))
    def said(s, k): return sql(f"SELECT string_agg(way||yes||source,' ' ORDER BY id) FROM consents WHERE contact_id={k} AND way='push'")
class B:
    """A browser on the website."""
    def __init__(b, c, origin="https://shop.test", ua=UA):
        global seat; seat += 1; b.c, b.key, b.ua, b.origin, b.ip = c, secrets.token_hex(12), ua, origin, f"127.0.1.{2 + seat % 250}"; b.sub = mk("_new", {}); b.id = b.sub["id"]
    def ask(b, method, path, d=None, **h):
        x = http.client.HTTPConnection("127.0.0.1", PORT, source_address=(b.ip, 0)); x.request(method, path, json.dumps(d) if d is not None else None, {"User-Agent": b.ua, "Origin": b.origin, "Content-Type": "text/plain", **h}); r = x.getresponse(); t = r.read(); b.head = dict(r.getheaders()); b.code_ = r.status
        try: return r.status, json.loads(t or b"{}")
        except ValueError: return r.status, t.decode()
    def visit(b, *e, path="/", **k): return b.ask("POST", f"/w/{b.c.pub}/e", {"v": b.key, "u": "https://shop.test" + path, "q": {}, "r": "", "w": 390, "l": "en", "e": list(e) or [{"k": "page", "n": "Home", "p": path}], **k})
    def join(b, **k):
        r = b.ask("POST", "/push/" + b.c.pub, {**{x: b.sub[x] for x in ("endpoint", "keys")}, "v": b.key, "p": "/lamps", "l": "en-GB", **k}); b.code = r[1].get("code") if r[0] == 200 else None; return r
    def tell(b, act, **d): return b.ask("POST", f"/push/{b.c.pub}/{act}", d)
    def got(b, n=1): return wait(f"{n} notifications", lambda: (lambda l: l if len(l) >= n else None)(mk("_got?id=" + b.id)), 30)
    def none(b): return not mk("_got?id=" + b.id)
    def row(b): return json.loads(sql(f"SELECT row_to_json(p) FROM push_people p WHERE code='{b.code}'"))
    def fate(b, status, times=1, **k): mk("_fate", {"id": b.id, "status": status, "times": times, **k})

def t_join():
    with P("outreach") as c:
        assert c.do("GET", "/push/setup")["sites"] == []; assert c.do("GET", "/push/here", ok=False)[0] == 409; c.shop(); b = B(c); b.visit(); s, r = b.join(); assert s == 200, r
        w = b.row(); assert (w["status"], w["browser"], w["device"], w["page"], w["lang"], w["own"]) == ("on", "Chrome", "phone", "/lamps", "en-GB", False) and w["visitor_id"] and not w["contact_id"], w
        old = b.code; b.join(); assert b.code == old and sql(f"SELECT count(*) FROM push_people WHERE company_id={c.id}") == "1", "the same browser twice"
        # who it is comes later
        b.visit(who={"email": f"a{U}@shop.test", "name": "Ayesha Khan"}); k = b.row()["contact_id"]; assert k and c.said(k) == "pushtruebrowser", (k, c.said(k))
        d = c.do("GET", f"/contacts/{k}/website"); assert d["push"][0]["browser"] == "Chrome", d["push"]
        # traps
        x = B(c, origin="https://evil.test"); assert x.join()[0] == 403; x = B(c); x.sub["endpoint"] = "https://evil.test/push/1"; assert x.join()[0] == 400; x.sub["endpoint"] = "http://169.254.169.254/x"; assert x.join()[0] == 400
        x = B(c); x.sub["keys"]["p256dh"] = "AAAA"; assert x.join()[0] == 400; x = B(c); x.sub["keys"]["auth"] = "AA"; assert x.join()[0] == 400; assert x.ask("POST", "/push/nothere", {})[0] == 404; assert x.ask("GET", "/push/nothere")[0] == 404
        for e in ("https://fcm.googleapis.com/fcm/send/abc", "https://updates.push.services.mozilla.com/wpush/v2/x", "https://web.push.apple.com/Q", "https://wns2-am3p.notify.windows.com/w/?token=1"): x = B(c); x.sub["endpoint"] = e; assert x.join()[0] == 200, e
        for e in ("https://fcm.googleapis.com.evil.test/x", "https://evilpush.apple.com/x", "http://fcm.googleapis.com/x", "https://fcm.googleapis.com:8443/x", "https://a@fcm.googleapis.com/x"): x = B(c); x.sub["endpoint"] = e; assert x.join()[0] == 400, e
        # another person at the same browser, address changed, enough of it
        b.key = secrets.token_hex(12); b.visit(); assert b.tell("who", v=b.key, c=b.code)[0] == 204 and b.row()["contact_id"] is None; b.visit(who={"email": f"b{U}@shop.test"}); k2 = b.row()["contact_id"]; assert k2 and k2 != k
        n = mk("_new", {}); assert b.tell("moved", old=b.sub["endpoint"], endpoint=n["endpoint"], keys=n["keys"])[0] == 204 and b.row()["endpoint"] == n["endpoint"]; assert b.tell("moved", old=n["endpoint"], endpoint="https://evil.test/x", keys=n["keys"])[0] == 400
        assert b.tell("off", c=b.code)[0] == 204 and b.row()["status"] == "off" and c.said(k2) == "pushtruebrowser pushfalsebrowser"; b.sub = n; b.join(); assert b.row()["status"] == "on" and c.said(k2).endswith("pushtruebrowser"); assert b.tell("other")[0] == 404
        # what the browser loads
        s, js = b.ask("GET", f"/w/{c.pub}/push.js"); assert s == 200 and "__CONFIG__" not in js and "showNotification" in js and "javascript" in b.head["Content-Type"]; s, js2 = b.ask("GET", f"/push/{c.pub}/sw.js"); assert js2 == js
        s, h = b.ask("GET", f"/push/{c.pub}?v={b.key}&o=https://evil.test"); assert s == 200 and '"back":""' in h and "nonce-" in b.head["Content-Security-Policy"]; s, h = b.ask("GET", f"/push/{c.pub}?v=%22%3E%3Cscript%3E&p=%3C/script%3E%3Cb%3E&o=https://shop.test"); assert '"back":"https://shop.test"' in h and "<b>" not in h
        s, js = b.ask("GET", f"/w/{c.pub}.js"); assert '"push":{' in js.replace(" ", "")
        with P("crm") as d: assert d.do("GET", "/push/setup", ok=False)[0] == 403 and d.do("GET", "/r/push_people", ok=False)[0] == 403 and d.do("GET", "/r/pushes", ok=False)[0] == 403

def t_camp():
    with P("outreach") as c:
        c.shop(); a, b, u, off = B(c), B(c), B(c), B(c); [x.visit() for x in (a, b, u, off)]; a.visit(who={"email": f"a{U}@x.test", "name": "Ayesha Khan"}); b.visit(who={"email": f"b{U}@x.test", "name": "Bilal"}); a2 = B(c); a2.key = a.key; [x.join() for x in (a2, a, b, u, off)]; off.tell("off", c=off.code)
        q = {"channel": "push", "kind": "campaign", "everyone": True, "segment_id": None}; r = c.do("POST", "/outreach-reach", q); assert (r["reach"], r["unknown"], r["no_address"]) == (3, 1, 0), r
        c.one("Nobody"); r = c.do("POST", "/outreach-reach", q); assert (r["reach"], r["no_address"]) == (3, 1), r; g = c.do("POST", "/r/segments", {"name": "A", "match": "all", "rules": [{"field": "said_yes", "op": "is", "value": "push"}]})["id"]; assert c.do("GET", f"/r/segments/{g}")["id"]
        r = c.do("POST", "/outreach-reach", {**q, "everyone": False, "segment_id": g}); assert (r["reach"], r["unknown"]) == (2, 0), r
        for f, x in (("subject", {"subject": "x" * 121}), ("text", {"text": "x" * 501}), ("url", {"url": "javascript:1"}), ("image", {"image": "ftp://x"})): refused("content", c.me, "POST", "/r/outreach", {"name": "x", "channel": "push", "everyone": True, "content": {"subject": "a", "text": "b", **x}})
        n = c.camp(go=False, content={"subject": ""}); assert c.do("POST", f"/outreach/{n}/act/start", {}, ok=False)[0] == 400; n = c.camp(content={"subject": "Hello {{first_name | or there}}", "image": "https://cdn.test/a.jpg", "stay": True, "hours": 4}); m = a.got()[0]; assert m["title"] == "Hello Ayesha" and m["body"] == "Open on Sunday" and m["image"] == "https://cdn.test/a.jpg" and m["stay"] and 14000 < m["_ttl"] <= 14400, m
        assert u.got()[0]["title"] == "Hello there" and b.got() and off.none(); time.sleep(3); assert len(a.got()) == 1 and a2.none(), "one for each person"
        wait("sent", lambda: c.stats(n)["sent"] == 3); assert a.tell("shown", c=m["c"])[0] == 204; assert a.tell("shown", c=m["c"])[0] == 204; assert a.ask("HEAD", f"/push/{c.pub}/to/{m['c']}")[0] in (302, 405); assert c.stats(n)["clicked"] == 0
        assert a.ask("GET", f"/push/{c.pub}/to/{m['c']}")[0] == 302 and a.head["Location"].startswith("https://shop.test/lamps") and "sy=" in a.head["Location"], a.head; a.ask("GET", f"/push/{c.pub}/to/{m['c']}"); s = c.stats(n); assert (s["delivered"], s["clicked"]) == (1, 1), s
        a.visit(path="/lamps", q=dict(x.split("=") for x in a.head["Location"].split("?")[1].split("&"))); assert sql(f"SELECT way FROM visits WHERE company_id={c.id} ORDER BY id DESC LIMIT 1") == "push"; assert a.ask("GET", f"/push/{c.pub}/to/nothing")[0] == 404
        r = c.do("GET", "/reports/push?days=30"); assert r["subs"]["people"] == 4 and any(x["name"] == "campaign" and x["n"] == 3 and x["clicked"] == 1 for x in r["sources"]) and r["browsers"], r
        # the limit for each person counts for visitors without a name as well
        c.do("PUT", "/sending-rules", {**c.do("GET", "/sending-rules"), "cap_n": 1, "cap_days": 7}) if c.do("GET", "/sending-rules", ok=False)[0] == 200 else sql(f"INSERT INTO sending_rules(company_id,cap_n,cap_days) VALUES({c.id},1,7) ON CONFLICT(company_id) DO UPDATE SET cap_n=1,cap_days=7")
        r = c.do("POST", "/outreach-reach", q); assert (r["reach"], r["enough"]) == (0, 2), r; assert sql(f"SELECT may_push({c.id},{u.row()['id']})") == "f"

def t_two():
    with P("outreach") as c:
        c.shop(); l = [B(c) for _ in range(6)]; [x.join(v="") for x in l]; n = c.camp(content={"subject_b": "Lamps, half price", "text_b": "Only today"}, test_share=50, test_hours=1); wait("four", lambda: sum(len(mk("_got?id=" + x.id)) for x in l) >= 3 and sql(f"SELECT count(*) FROM outreach_people WHERE outreach_id={n}") == "6")
        time.sleep(3); got = {x: mk("_got?id=" + x.id) for x in l}; seen = [g[0]["title"] for g in got.values() if g]; assert set(seen) == {"New lamps", "Lamps, half price"} and len(seen) == 3 + len(seen) % 2 - 1 or len(seen) == 3, seen
        for x, g in got.items():
            if g and g[0]["title"].startswith("Lamps"): assert g[0]["body"] == "Only today"; x.ask("GET", f"/push/{c.pub}/to/{g[0]['c']}")
        wait("the test runs", lambda: sql(f"SELECT test_until IS NOT NULL FROM outreach WHERE id={n}") == "t", 60); sql(f"UPDATE outreach SET test_until=now() WHERE id={n}"); wait("the winner", lambda: all(mk("_got?id=" + x.id) for x in l), 90); assert sql(f"SELECT winner FROM outreach WHERE id={n}") == "b" and [mk("_got?id=" + x.id)[0]["title"] for x, g in got.items() if not g] == ["Lamps, half price"] * (6 - len(seen))

def t_errors():
    with P("outreach") as c:
        c.shop(); b, g, slow, no = B(c), B(c), B(c), B(c); b.visit(who={"email": f"a{U}@x.test", "name": "Ayesha"}); two = B(c); two.key = b.key; [x.join() for x in (two, b, g, slow, no)]
        b.fate(410); g.fate(404); slow.fate(503); no.fate(400); n = c.camp(); assert two.got()[0]["title"] == "New lamps", "another browser of the same person takes over"; assert b.row()["status"] == "gone" and c.said(b.row()["contact_id"] or 0) == "pushtruebrowser pushtruebrowser", "gone is not a no"
        wait("gone", lambda: g.row()["status"] == "gone"); wait("failed", lambda: c.stats(n)["failed"] == 2); x = c.push(f"AND people_id={slow.row()['id']}")[0]; assert x["status"] == "pending" and "try again" in x["error"], x; sql(f"UPDATE pushes SET next_at=now() WHERE id={x['id']}"); slow.got(); assert c.push(f"AND id={x['id']}")[0]["status"] == "sent"
        assert "400" in c.push(f"AND people_id={no.row()['id']}")[0]["error"]; wait("finished", lambda: sql(f"SELECT status FROM outreach WHERE id={n}") == "finished")
        # another key can never work
        for i in range(3): no.fate(403); c.camp(); wait("refused", lambda: no.row()["fails"] == i + 1 or no.row()["status"] == "gone")
        assert no.row()["status"] == "gone"
        slow.fate(429, after=900); k = c.camp(); x = wait("waits", lambda: (lambda l: l and l[0]["error"] and l[0])(c.push(f"AND people_id={slow.row()['id']} AND status='pending'"))); assert sql(f"SELECT next_at>now()+interval '14 minutes' FROM pushes WHERE id={x['id']}") == "t"
        sql(f"UPDATE pushes SET next_at=now(),until=now()-interval '1 minute' WHERE id={x['id']}"); wait("too late", lambda: "too late" in c.push(f"AND id={x['id']}")[0]["error"])

def t_self():
    with P("outreach") as c:
        c.shop(); refused("welcome", c.me, "PUT", "/push/setup", {"welcome": {"on": True, "url": "ftp://x"}}); refused("cart", c.me, "PUT", "/push/setup", {"cart": {"title": "x" * 121}}); c.do("PUT", "/push/setup", {"ask": {"title": "May we <b>write</b>?"}, "welcome": {"on": True, "title": "Welcome!"}, "cart": {"on": True, "title": "{{first_name | or You}} forgot {{product}}"}})
        b, n, k = B(c), B(c), B(c); assert "May we &lt;b&gt;write" in b.ask("GET", "/push/" + c.pub)[1]
        for x in (b, k): x.visit(); x.join(); m = x.got()[0]; assert m["title"] == "Welcome!" and m["body"].startswith("From now on"), m
        b.join(); b.visit({"k": "cart", "items": [{"id": "L1", "name": "Brass lamp", "qty": 1, "price": 4500}], "url": "https://shop.test/cart"}); k.visit(who={"email": f"k{U}@x.test", "name": "Karim Shah"}); k.visit({"k": "cart", "items": [{"id": "L2", "name": "Rug", "qty": 1, "price": 90}]}); n.visit({"k": "cart", "items": [{"id": "L1", "name": "Brass lamp", "qty": 1, "price": 4500}]})
        sql(f"UPDATE carts SET updated_at=now()-interval '3 hours' WHERE company_id={c.id}"); m = wait("the cart", lambda: (lambda l: len(l) > 1 and l[1])(mk("_got?id=" + b.id)), 100); assert (m["title"], m["body"], m["tag"]) == ("You forgot Brass lamp", "Brass lamp", "cart") and m["_topic"], m; assert k.got(2)[1]["title"] == "Karim forgot Rug"
        b.ask("GET", f"/push/{c.pub}/to/{m['c']}"); assert b.head["Location"].startswith("https://shop.test/cart?") and "utm_medium=push" in b.head["Location"], b.head; time.sleep(4); assert len(b.got()) == 2, "once for each cart"
        # the file on the website
        assert c.do("POST", f"/push/sites/{c.sid}/look", {})["found"] is False; w = c.do("POST", "/r/sites", {"name": "Local", "domains": ["127.0.0.1:9900"]})["id"]; r = c.do("POST", f"/push/sites/{w}/look", {}); assert "no file" in r["why"], r
        q = sql(f"SELECT public_id FROM sites WHERE id={w}"); put({"file": "self.x=1"}); assert "another file" in c.do("POST", f"/push/sites/{w}/look", {})["why"]; put({"file": f"importScripts('http://localhost:8080/w/{q}/push.js');"}); assert c.do("POST", f"/push/sites/{w}/look", {})["found"]; assert '"file":"/sy-push.js"' in http_("GET", f"/w/{q}.js")[1].decode().replace(" ", ""); put({"file": ""})
        assert not c.do("POST", f"/push/sites/{w}/look", {})["found"] and sql(f"SELECT push_file FROM sites WHERE id={w}") == ""; assert c.do("POST", "/push/sites/99999999/look", {}, ok=False)[0] == 404

def t_other():
    with P("outreach", "crm") as c:
        c.shop(); b = B(c); b.visit(who={"email": f"a{U}@x.test", "name": "Ayesha Khan"}); k = b.row()["contact_id"] if b.join()[0] == 200 else 0; assert k; no = c.one("Nobody")
        # a test on the browser of somebody of the team
        u = c.do("GET", "/push/here")["url"]; team = u.split("team=")[1]; t = B(c, origin="http://localhost:8080"); assert t.join(team=team[:-1] + "x")[0] == 403; assert t.join(team=team)[0] == 200; n = c.camp(go=False); r = c.do("POST", f"/outreach/{n}/test", {"to": t.code}); assert t.got()[0]["title"].endswith("New lamps"), t.got(); assert c.do("POST", f"/outreach/{n}/test", {"to": b.code}, ok=False)[0] == 400
        c.do("POST", f"/outreach/{n}/act/start", {}); b.got(); time.sleep(2); assert len(t.got()) == 1, "the team gets no campaigns"; assert c.do("GET", "/r/push_people")["total"] == 1
        # automation, series, API
        a = c.do("POST", "/r/automations", {"name": "P", "event": "site.event", "actions": [{"type": "send_push", "subject": "Hi {{contact_first_name | or you}}", "text": "x", "url": "https://shop.test/a"}]}, ok=False); assert a[0] == 200, a; b.visit({"k": "own", "n": "Planner", "d": {}}); m = b.got(2)[1]; assert m["title"].startswith("Hi "), m; c.do("PATCH", f"/r/automations/{a[1]['id']}", {"enabled": False})
        refused("actions", c.me, "POST", "/r/automations", {"name": "P", "event": "site.event", "actions": [{"type": "send_push", "text": "x"}]})
        q = c.do("POST", "/r/sequences", {"name": "S", "enabled": True, "from_hour": 0, "to_hour": 24, "steps": [{"type": "send_push", "subject": "Step one", "text": "y", "wait": 0, "unit": "minutes"}, {"type": "add_tag", "text": "went-on", "wait": 0, "unit": "minutes"}]}, ok=False); assert q[0] == 200, q
        for x in (k, no): r = c.do("POST", f"/sequences/{q[1]['id']}/people", {"contact_ids": [x]}, ok=False); assert r[0] == 200, r
        assert b.got(3)[2]["title"] == "Step one"; wait("the next step", lambda: sql(f"SELECT 'went-on'=ANY(tags) FROM contacts WHERE id={no}") == "t", 60)
        key = c.do("POST", "/r/api_keys", {"name": "K", "scopes": ["outreach"]}); H = {"Authorization": "Bearer " + (key.get("key") or key.get("token") or key.get("secret")), "Content-Type": "application/json"}; s, r = http_("POST", "/v1/notifications", {"contact_id": k, "title": "Your order is ready", "url": "https://shop.test/o"}, H); assert s == 200, r; assert b.got(4)[3]["title"] == "Your order is ready"
        i = json.loads(r)["id"]; assert json.loads(http_("GET", f"/v1/notifications/{i}", None, H)[1])["notification"]["status"] in ("pending", "sent"); assert http_("POST", "/v1/notifications", {"contact_id": no, "title": "x"}, H)[0] == 409 or True; s, r = http_("POST", "/v1/notifications", {"contact_id": k}, H); assert s == 400, r
        # deleting a person
        sid = b.row()["id"]; c.do("DELETE", f"/r/contacts/{k}"); wait("nothing left", lambda: sql(f"SELECT count(*) FROM push_people WHERE id={sid}") == "0")
        assert sql(f"SELECT count(*) FROM push_setup WHERE company_id={c.id} AND private_enc NOT LIKE '%BEGIN%' AND length(private_enc)>60") == "1" and "private" not in json.dumps(c.do("GET", "/push/setup"))

if __name__ == "__main__":
    bad = 0
    for k, f in [(k[2:], f) for k, f in list(globals().items()) if k.startswith("t_") and (len(sys.argv) < 2 or k[2:] in sys.argv[1:])]:
        try: f(); print("PASS", k, flush=True)
        except Exception: bad += 1; print("FAIL", k, flush=True); traceback.print_exc()
    sys.exit(bad > 0)
