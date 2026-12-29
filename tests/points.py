#!/usr/bin/env python3
"""Points and value of customers: exact points that fade, reasons, levels, events and automations, points by hand and when contacts are joined, customer groups by recency, frequency and money, limits between people and companies, companies with one module
Needs mailmock :9600. Never beside sites.py, outreach.py, growth.py or coupons.py. Usage: python3 tests/points.py [name ...]"""
import json, sys, time, traceback
from live import BASE, api, http_, sql, tokens, wait
from mail import got, SRV
from providers import refused
from outreach import visit, person, group, camp, go, st, U, T, MAIL
from sites import site, V, item
from kinds import gone
import os; U = f"{U}{os.getpid() % 10000}"
PW = "My-Own-Pass-77"
class Own:
    """A company of its own, so that nothing else changes the numbers."""
    n = 0
    def __init__(s, *mods):
        Own.n += 1; m = f"pts{U}{Own.n}"; s.me = f"o@{m}.test"; r = api("super", "POST", "/platform/companies", {"name": f"Points {U} {Own.n}", "slug": m, "timezone": "Asia/Karachi", "country_code": "92", "max_users": 5, "modules": list(mods), "admin_name": "Owner", "admin_email": s.me}); s.id = r["id"]
        c, b = http_("POST", "/api/auth/login", {"email": s.me, "password": r["admin_password"]}); http_("POST", "/api/me/password", {"current": r["admin_password"], "next": PW}, {"Authorization": "Bearer " + json.loads(b)["access"]}); c, b = http_("POST", "/api/auth/login", {"email": s.me, "password": PW}); tokens[s.me] = (json.loads(b)["access"], time.time()); s.seat = 0
        wait("the first run", lambda: sql(f"SELECT run_at IS NOT NULL AND value_at IS NOT NULL FROM point_setup WHERE company_id={s.id}") == "t")
    def __enter__(s): return s
    def __exit__(s, *a): gone(s.id)
    def do(s, m, p, d=None, **k): return api(s.me, m, p, d, **k)
    def one(s, name="Omar", **k): s.seat += 1; return s.do("POST", "/r/contacts", {"name": f"{name} {s.seat}", "phone": f"+92301{s.id % 1000:03d}{s.seat:04d}", **k})["id"]
    def rule(s, **k): return s.do("POST", "/r/point_rules", k)["id"]
    def fresh(s): t = sql("SELECT clock_timestamp()"); return wait("the points", lambda: sql(f"SELECT run_at>'{t}' FROM point_setup WHERE company_id={s.id}") == "t")
    def again(s): s.do("PUT", "/points", {}); wait("the points", lambda: sql(f"SELECT run_at IS NOT NULL AND value_at IS NOT NULL FROM point_setup WHERE company_id={s.id}") == "t")
    def p(s, k): return int(sql(f"SELECT score FROM contacts WHERE id={k}"))
    def why(s, k): d = s.do("GET", f"/contacts/{k}/points"); return d["points"], {w["act"] or "who": (w["points"], w["times"]) for w in d["why"]}
    def ticket(s, k, days): sql(f"INSERT INTO tickets(company_id,contact_id,ready,subject,created_at) VALUES({s.id},{k},true,'x',now()-interval '{days} days')")
    def deal(s, k, amount, days, cur="USD"): sql(f"INSERT INTO deals(company_id,contact_id,stage_id,title,amount,currency,closed_at) SELECT {s.id},{k},g.id,'Sale',{amount},'{cur}',now()-interval '{days} days' FROM stages g WHERE g.company_id={s.id} AND g.kind='won' LIMIT 1")
    def stage(s, k): return sql(f"SELECT stage FROM contact_value WHERE contact_id={k}")

def t_count():
    """Points are exact: they fade, count at most so often, only in the time, and by who people are."""
    with Own("crm") as c:
        a, b, d = c.one(city="Lahore"), c.one(city="Karachi", tags=["vip"]), c.one()
        for x in (0, 30, 60, 200): c.ticket(a, x)
        for x in (1, 2, 3, 4, 5): c.ticket(b, x)
        r1 = c.rule(kind="does", act="ticket", points=16, at_most=3, days=90); r2 = c.rule(kind="who", rules=[{"field": "city", "op": "is", "value": "Lahore"}], points=7); c.rule(kind="who", match="any", rules=[{"field": "tag", "op": "is", "value": "vip"}, {"field": "city", "op": "is", "value": "Multan"}], points=-4); c.again()
        assert (c.p(a), c.p(d)) == (16 + 8 + 4 + 7, 0), (c.p(a), c.p(d)); want = round(sum(16 * .5 ** (x / 30) for x in (1, 2, 3))); assert abs(c.p(b) - (want - 4)) <= 1, (c.p(b), want)
        top, why = c.why(a); assert (top["level"], top["who"], top["does"], top["hand"]) == ("warm", 7, 28, 0) and why == {"ticket": (28, 3), "who": (7, 1)}, (top, why); assert c.why(d)[0]["level"] == "cold"
        c.do("PUT", "/points", {"half_days": 0, "hot": 50}); c.again(); assert c.p(a) == 55 and c.why(a)[0]["level"] == "hot", c.p(a)
        c.do("PATCH", f"/r/point_rules/{r1}", {"at_most": 1}); c.again(); assert c.p(a) == 23; c.do("PATCH", f"/r/point_rules/{r1}", {"enabled": False}); c.again(); assert c.p(a) == 7 and "ticket" not in c.why(a)[1]; c.do("DELETE", f"/r/point_rules/{r2}"); c.again(); assert c.p(a) == 0 and not c.why(a)[1]
        s = c.do("GET", "/points"); assert s["levels"]["people"] == 3 and s["levels"]["hot"] == 0 and len(s["rules"]) == 2, s["levels"]
        assert sql(f"SELECT string_agg(name||n,' ' ORDER BY name) FROM customer_days WHERE company_id={c.id} AND kind='level'") == "cold3 hot0 warm0"

def t_wrong():
    with Own("crm") as c:
        for want, b in [("points", {"kind": "does", "act": "meeting", "points": 0}), ("act", {"kind": "does", "act": "nothing", "points": 1}), ("act", {"kind": "does", "act": "wa_read", "points": 1}), ("act", {"kind": "does", "act": "mail_click", "points": 1}), ("rules", {"kind": "who", "points": 1}), ("rules", {"kind": "who", "points": 1, "rules": [{"field": "score", "op": "more", "value": "3"}]}), ("rules", {"kind": "who", "points": 1, "rules": [{"field": "level", "op": "is", "value": "hot"}]}), ("rules", {"kind": "who", "points": 1, "rules": [{"field": "city", "op": "is", "value": ""}]}), ("at_most", {"kind": "does", "act": "meeting", "points": 1, "at_most": 0}), ("days", {"kind": "does", "act": "meeting", "points": 1, "days": 5000}), ("points", {"kind": "does", "act": "meeting", "points": 900})]:
            refused(want, c.me, "POST", "/r/point_rules", b)
        for want, b in [("hot", {"warm": 60, "hot": 50}), ("hot", {"warm": 0}), ("half_days", {"half_days": -1}), ("lost_days", {"late_days": 50, "lost_days": 40})]: refused(want, c.me, "PUT", "/points", b)
        acts = {a["key"] for a in c.do("GET", "/points")["acts"]}; assert "meeting" in acts and "order" in acts and not acts & {"wa_read", "mail_click", "visit", "call"}, acts
        n = c.do("POST", "/points/examples", {})["added"]; l = c.do("GET", "/points")["rules"]; assert n == len(l) >= 5 and {r["act"] for r in l} <= acts | {""}, l; assert c.do("POST", "/points/examples", {}, ok=False)[0] == 409; c.again()
        r = c.rule(kind="does", act="meeting", detail="x", points=3); assert sql(f"SELECT detail FROM point_rules WHERE id={r}") == ""; k = c.one()
        assert api("admin", "GET", f"/contacts/{k}/points", ok=False)[0] == 404 and api("admin", "PATCH", f"/r/point_rules/{r}", {"points": 9}, ok=False)[0] == 404, "another company"
    for who in ("ayesha", "zari"):
        for m, p, b in (("PUT", "/points", {"warm": 1}), ("POST", "/r/point_rules", {"kind": "does", "act": "order", "points": 1}), ("POST", "/customer-value/best/group", {})): assert api(who, m, p, b, ok=False)[0] == 403, (who, p)

def t_hand():
    """Points from automations and from the team stay, also when two contacts become one."""
    with Own("crm") as c:
        a, b = c.one(email="a@x.test"), c.one(email="b@x.test"); c.rule(kind="does", act="ticket", points=10, at_most=5); c.do("PUT", "/points", {"half_days": 0}); c.ticket(a, 1); c.ticket(b, 1); c.ticket(b, 2); c.again(); assert (c.p(a), c.p(b)) == (10, 20)
        c.do("PATCH", f"/r/contacts/{a}", {"score": 15}); c.again(); t, _ = c.why(a); assert (t["total"], t["hand"], t["does"]) == (15, 5, 10), t
        c.do("POST", "/r/automations", {"name": "Plus", "event": "ticket.created", "actions": [{"type": "add_score", "points": 7}]}); c.do("POST", "/r/tickets", {"contact_id": b, "subject": "Help"}); wait("the automation", lambda: c.p(b) == 37); assert c.why(b)[0]["hand"] == 7
        c.do("POST", "/contacts/merge", {"keep": a, "drop": b}); c.again(); t, w = c.why(a); assert t["hand"] == 12 and w == {"ticket": (40, 4)} and c.p(a) == 52, (t, w)

def t_moves():
    """A new level is an event: it starts automations and series, in seconds, and only once."""
    with Own("crm") as c:
        c.do("PUT", "/points", {"half_days": 0, "warm": 10, "hot": 20}); k = c.one(); c.rule(kind="does", act="ticket", points=10, at_most=5); c.again()
        c.do("POST", "/r/automations", {"name": "Hot", "event": "contact.level", "conditions": [{"field": "level", "op": "eq", "value": "hot"}], "actions": [{"type": "add_tag", "text": "hot-lead"}]}); tags = lambda: sql(f"SELECT tags FROM contacts WHERE id={k}")
        c.do("POST", "/r/tickets", {"contact_id": k, "subject": "One"}); t0 = time.time(); wait("warm", lambda: c.p(k) == 10, 12); time.sleep(1.5); assert tags() == "{}"
        c.do("POST", "/r/tickets", {"contact_id": k, "subject": "Two"}); wait("hot", lambda: tags() == "{hot-lead}", 12); print(f"  two levels in {time.time() - t0:.0f}s")
        runs = lambda: sql(f"SELECT count(*) FROM automation_runs r JOIN automations a ON a.id=r.automation_id WHERE a.company_id={c.id} AND r.status='done'"); n = runs(); c.do("POST", "/r/tickets", {"contact_id": k, "subject": "Three"}); wait("more points", lambda: c.p(k) == 30, 12); time.sleep(2); assert runs() == n, "told twice"
        q = [{"field": "level", "op": "is", "value": "hot"}]; other = c.one(); assert c.do("POST", "/segments/preview", {"match": "all", "rules": q})["people"] == 1 and c.do("POST", "/segments/preview", {"match": "all", "rules": [{"field": "level", "op": "not", "value": "hot"}]})["people"] == 1

def t_value():
    """Groups by the usual time between orders, or by own days, with amounts in the currency of the company."""
    with Own("crm") as c:
        ks = {}
        def buyer(n, amount, *days, cur="USD"):
            ks[n] = c.one(n)
            for d in days: c.deal(ks[n], amount, d, cur)
        buyer("best", 900, 5, 25, 45, 65, 85); buyer("best2", 800, 2, 22, 42, 62); buyer("loyal", 10, 10, 50); buyer("new", 50, 3); buyer("once", 50, 34); buyer("risk", 700, 60, 80, 100, 120); buyer("sleep", 5, 60); buyer("lost", 20, 500); buyer("nobody", 1)
        c.again(); got_ = {n: c.stage(k) for n, k in ks.items()}; assert got_ == {"best": "best", "best2": "best", "loyal": "loyal", "new": "new", "once": "one_time", "risk": "at_risk", "sleep": "sleeping", "lost": "lost", "nobody": ""}, got_
        v = c.do("GET", f"/contacts/{ks['best']}/points")["value"]; assert v["orders"] == 5 and v["spent"] == 4500 and v["pace"] == 20 and (v["f"], v["m"]) == (5, 5) and abs(v["year"] - 900 * 365 / 20) < 2, v; assert c.do("GET", f"/contacts/{ks['new']}/points")["value"]["year"] is None
        d = c.do("GET", "/customer-value"); g = {x["name"]: x["people"] for x in d["groups"]}; assert g == {"best": 2, "loyal": 1, "new": 1, "one_time": 1, "at_risk": 1, "sleeping": 1, "lost": 1} and d["totals"]["people"] == 8 and d["totals"]["again"] == 4, d
        rate = float(sql("SELECT (SELECT per_base FROM currencies WHERE code='USD')/(SELECT per_base FROM currencies WHERE code='PKR')")); k = c.one("pkr"); c.deal(k, 28000, 1, "PKR"); c.again(); x = float(sql(f"SELECT spent FROM contact_value WHERE contact_id={k}")); assert abs(x - 28000 * rate) < .02, (x, rate)
        c.do("PUT", "/points", {"late_days": 20, "lost_days": 50, "new_days": 2}); c.again(); assert (c.stage(ks["once"]), c.stage(ks["new"]), c.stage(ks["risk"]), c.stage(ks["best"])) == ("sleeping", "one_time", "lost", "best"); c.do("PUT", "/points", {"late_days": 0, "lost_days": 0, "new_days": 30}); c.again()
        # a new sale moves the person at once, and tells others
        c.do("POST", "/r/automations", {"name": "Back", "event": "customer.group", "conditions": [{"field": "before", "op": "eq", "value": "lost"}], "actions": [{"type": "add_tag", "text": "back"}]}); won = sql(f"SELECT id FROM stages WHERE company_id={c.id} AND kind='won' LIMIT 1"); i = c.do("POST", "/r/deals", {"title": "Again", "contact_id": ks["lost"], "amount": 70})["id"]; c.do("PATCH", f"/r/deals/{i}", {"stage_id": int(won)})
        wait("back again", lambda: c.stage(ks["lost"]) == "loyal" and sql(f"SELECT tags FROM contacts WHERE id={ks['lost']}") == "{back}", 15)
        c.do("DELETE", f"/r/contacts/{ks['sleep']}"); c.again(); assert c.do("GET", "/customer-value")["totals"]["people"] == 8
        r = c.do("GET", "/reports/customer-value?range=30d"); assert r["totals"]["people"] == 8 and sum(x["n"] for x in r["grid"]) == 8 and len(r["groups"]) == 7 and len(r["days"]) == 1 and any(m["m1"] is not None for m in r["again"]), r
        l = c.do("GET", "/r/contact_value?f.stage=best"); assert l["total"] == 2 and l["rows"][0]["contact_id_label"].startswith("best"), l; assert c.do("POST", "/r/contact_value", {"stage": "best"}, ok=False)[0] >= 400 and c.do("POST", "/customer-value/best/group", {}, ok=False)[0] in (403, 404), "groups need marketing"

def t_acts():
    """Real people: the website, a form, an email and a coupon free offer give points within seconds."""
    api("admin", "POST", "/r/mail_accounts", {"name": f"{U} points", "from_email": f"points{U}@shop.test", "from_name": "Shop", **SRV}); L = []
    def rule(act, p, **k): L.append(api("admin", "POST", "/r/point_rules", {"kind": "does", "act": act, "points": p, "at_most": 1, **k})["id"]); return L[-1]
    try:
        r = {a: rule(a, p, **k) for a, p, k in [("page", 101, {"detail": "/prices" + U}), ("product", 102, {"detail": "sofa" + U}), ("search", 103, {"detail": U}), ("form", 104, {"detail": U}), ("mail_click", 105, {}), ("mail_open", 106, {}), ("off", -107, {})]}
        t0 = sql("SELECT clock_timestamp()"); wait("all points", lambda: sql("SELECT run_at IS NOT NULL FROM point_setup WHERE company_id=1") == "t", 30)
        t = T + "pt"; k, _, e = person(t); v = V(site()); v.page(); v.say(who={"email": e}); v.page("/prices" + U); v.say({"k": "product", "n": "Sofa" + U.lower()}); v.say({"k": "search", "n": "cheap " + U})
        have = lambda *a: wait(" ".join(a), lambda: set(a) <= {x for x, i in r.items() if sql(f"SELECT 1 FROM contact_points WHERE contact_id={k} AND rule_id={i}")}, 15); t1 = time.time(); have("page", "product", "search"); print(f"  points of the website after {time.time() - t1:.0f}s")
        f = api("admin", "POST", "/r/web_forms", {"name": f"{U} points", "fields": ["name", "email"]})["id"]; pub = sql(f"SELECT public_id FROM web_forms WHERE id={f}"); http_("POST", "/v1/forms/" + pub, json.dumps({"name": "Omar", "email": e}).encode(), {"Content-Type": "application/json"}); have("form")
        n = camp("email", {**MAIL, "blocks": MAIL["blocks"] + [{"type": "button", "text": "See it", "url": "https://shop.test/x"}]}, segment_id=group(t)); go(n); got(e); code = sql(f"SELECT code FROM outreach_people WHERE outreach_id={n} AND contact_id={k}"); http_("GET", f"/e/{code}/dot.gif"); have("mail_open"); assert not sql(f"SELECT 1 FROM contact_points WHERE contact_id={k} AND rule_id={r['mail_click']}")
        visit(f"{BASE}/e/{code}/" + sql(f"SELECT n FROM outreach_links WHERE outreach_id={n} ORDER BY id LIMIT 1")); have("mail_click")
        api("admin", "PUT", f"/contacts/{k}/consent", {"way": "email", "on": False}); have("off"); d = api("admin", "GET", f"/contacts/{k}/points"); assert d["points"]["level"] == "hot" and len(d["why"]) >= 7, d["points"]
    finally:
        for i in L: api("admin", "DELETE", f"/r/point_rules/{i}")

def t_groups():
    """A ready customer group from the value page, used twice and never made twice."""
    a = api("admin", "POST", "/customer-value/at_risk/group", {}); b = api("admin", "POST", "/customer-value/at_risk/group", {}); assert a == b, (a, b); assert api("admin", "POST", "/customer-value/bogus/group", {}, ok=False)[0] == 404
    n = int(sql("SELECT count(*) FROM contact_value WHERE company_id=1 AND stage='best'")); g = api("admin", "POST", "/segments/preview", {"match": "all", "rules": [{"field": "value", "op": "is", "value": "best"}]}); assert g["people"] == n > 0, (g, n); assert api("admin", "POST", "/segments/preview", {"match": "all", "rules": [{"field": "value", "op": "is", "value": "bogus"}]}, ok=False)[0] == 400

def t_alone():
    """Companies with one module: marketing alone, messages alone, orders alone, and one that has none of them."""
    for mod, points, value in (("outreach", True, True), ("meta", True, True), ("robocall", False, True), ("calls", False, False)):
        with Own(mod) as c:
            menu = {x["key"]: x for x in c.do("GET", "/me")["menu"]}; assert ("points" in menu, "customer-value" in menu, "r-customer-value" in menu) == (points, value, value), (mod, sorted(menu))
            if points: assert c.do("POST", "/points/examples", {})["added"] >= 4; c.again()
            assert c.do("GET", "/reports/customer-value?range=30d", ok=False)[0] == (200 if value else 403), mod

TESTS = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0
    for k in sys.argv[1:] or TESTS:
        t0 = time.time()
        try: TESTS[k](); print(f"ok   {k} ({time.time() - t0:.0f}s)", flush=True)
        except Exception: bad += 1; print("FAIL", k); traceback.print_exc(); sys.stderr.flush()
    sys.exit(bad)
