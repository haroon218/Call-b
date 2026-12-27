#!/usr/bin/env python3
"""Marketing plans: who gets the credit for a sale, costs and profit, the budget that stops messages and ads, approvals, people left out to compare, the calendar, rights and single modules.
Needs mailmock :9600 and metamock. Never beside outreach.py, growth.py, sites.py, coupons.py, sendsafe.py or consent.py. Usage: python3 tests/plans.py [name ...]"""
import datetime, sys, time, traceback
from live import api, sql, wait
from mail import got, SRV
import mail
from providers import refused
from outreach import person, group, camp, go, st, rec, U, T, MAIL
from points import Own
import points
A = "Mkt" + U
def box(e): return [m for m in mail.box() if e in str(m["to"])]
SETUP = {"credit": "last", "days": 7, "margin": 100, "mail_price": 0, "sms_price": 0, "call_price": 0, "approve": [], "approve_from": 0, "two_people": False, "hold_pct": 0}
day = lambda n=0: (datetime.datetime.now(datetime.timezone(datetime.timedelta(hours=5))) + datetime.timedelta(days=n)).strftime("%Y-%m-%d")
near = lambda a, b, d=.01: abs(float(a) - b) <= d
class Co(Own):
    """A company of its own with campaigns that somebody got."""
    def __init__(s, *m): super().__init__(*(m or ("crm", "outreach", "meta"))); s.do("PUT", "/marketing-setup", SETUP)
    def camp(s, name): return s.do("POST", "/r/outreach", {"name": name, "channel": "email", "content": MAIL, "everyone": True})["id"]
    def touch(s, k, c, days): sql(f"INSERT INTO touches(company_id,contact_id,at,way,source,source_id,person) VALUES({s.id},{k},now()-interval '{days} days','email','campaign',{c},{time.time_ns() % 10**9})")
    def plan(s, **k): return s.do("POST", "/r/mkt_plans", {"name": "Plan", "starts": day(-10), "ends": day(10), **k})["id"]
    def add(s, p, *parts, **k): return s.do("POST", f"/marketing-plans/{p}/parts", {"parts": [{"kind": a, "ref": str(b)} for a, b in parts]}, **k)
    def see(s, p): return s.do("GET", f"/marketing-plans/{p}")
    def old(s, k): sql(f"UPDATE contacts SET created_at=now()-interval '90 days' WHERE id={k}")

def t_credit():
    """The four ways to share the credit, the days, and that no sale counts twice."""
    with Co() as c:
        a, b, z, v = (c.camp(x) for x in ("First", "Second", "Third", "Fourth")); k, n, o = c.one(), c.one(), c.one(); [c.old(x) for x in (k, n, o)]
        for x, d in ((a, 6), (b, 5), (z, 4), (v, 3), (b, 2)): c.touch(k, x, d)   # the second came again as the last one
        c.touch(n, a, 9); c.deal(k, 1000, 1); c.deal(n, 500, 1); c.deal(o, 70, 1); c.touch(k, z, 0)   # too long ago, nothing before it, and one after the sale
        rows = lambda: {r["name"]: r for r in c.do("GET", "/reports/credit?range=30d")["rows"] if r["last"] or r["first"] or r["equal"]}; r = rows()
        assert {x: r[x]["first"] for x in r} == {"First": 1000, "Second": 0, "Third": 0, "Fourth": 0}, r; assert r["Second"]["last"] == 1000 and r["Third"]["last"] == 0, r; assert all(near(r[x]["equal"], 250) for x in r), r
        assert near(r["First"]["ends"], 400) and near(r["Second"]["ends"], 400) and near(r["Third"]["ends"], 100) and near(r["Fourth"]["ends"], 100), r
        t = c.do("GET", "/reports/credit?range=30d")["totals"]; assert (t["all_orders"], t["all_amount"], t["orders"], t["amount"]) == (3, 1570, 1, 1000), t
        c.do("PUT", "/marketing-setup", {"days": 10}); t = c.do("GET", "/reports/credit?range=30d")["totals"]; assert (t["orders"], t["amount"]) == (2, 1500), t; c.do("PUT", "/marketing-setup", {"days": 1}); assert c.do("GET", "/reports/credit?range=30d")["totals"]["orders"] == 0
        # the plan uses the same rule
        p = c.plan(); c.add(p, ("campaign", a), ("campaign", b)); got_ = {}
        for how in ("first", "last", "equal", "ends"): c.do("PUT", "/marketing-setup", {"days": 7, "credit": how, "margin": 40}); got_[how] = c.see(p)["plan"]["amount"]
        assert {x: round(y) for x, y in got_.items()} == {"first": 1000, "last": 1000, "equal": 500, "ends": 800}, got_; d = c.see(p); assert near(d["days"][-1]["amount"], 800) and d["setup"]["margin"] == 40, d["days"][-1]
        m = c.do("GET", "/reports/marketing?range=30d", ok=False); assert m[0] == 200, m

def t_costs():
    """Costs that are written down fall into the right days, and sending costs what the company says."""
    with Co() as c:
        p = c.plan(budget=1000); cost = lambda **k: c.do("POST", "/r/mkt_costs", {"name": "x", "kind": "agency", "amount": 100, "plan_id": p, "day": day(), **k})["id"]; spent = lambda: (lambda q: (round(q["spent"]), round(q["later"])))(c.see(p)["plan"])
        cost(); cost(amount=100, day=day(-4), until=day(5)); assert spent() == (150, 50), spent(); cost(day=day(3)); assert spent() == (150, 150), spent(); other = cost(plan_id=None, amount=77); assert spent() == (150, 150)
        a = c.camp("Paid"); k = c.one(email="k@x.test"); sql(f"INSERT INTO outreach_people(company_id,outreach_id,contact_id,address,status,sent_at) SELECT {c.id},{a},{k},'k'||g||'@x.test','sent',now() FROM generate_series(1,200) g"); c.add(p, ("campaign", a))
        assert spent()[0] == 150; c.do("PUT", "/marketing-setup", {"mail_price": 250}); assert spent()[0] == 200, spent(); x = c.see(p)["parts"][0]; assert near(x["cost"], 50) and x["people"] == 200, x
        r = c.do("GET", "/reports/credit?range=30d")["totals"]; assert near(r["counted"], 50) and near(r["own"], 100 + 50 + 77), r; c.do("DELETE", f"/r/mkt_costs/{other}")
        l = next(q for q in c.do("GET", "/marketing-plans")["plans"] if q["id"] == p); assert round(l["spent"]) == 200 and l["state"] == "running", l
        for want, b in (("until", {"day": day(), "until": day(-1)}), ("amount", {"day": day(), "amount": -5}), ("name", {"name": "", "day": day()})): refused(want, c.me, "POST", "/r/mkt_costs", {"name": "x", "amount": 1, **b})

def t_plan():
    """What is in a plan: one plan for each thing, names that come later, a copy with new drafts, and deleting."""
    with Co() as c:
        a, b = c.camp("Mail one"), c.camp("Mail two"); p, q = c.plan(name="One", goal="orders", target=5), c.plan(name="Two", starts=day(20), ends=day(30)); c.add(p, ("campaign", a), ("campaign", b), ("utm", " Spring-Sale "))
        assert sorted((x["kind"], x["ref"]) for x in c.see(p)["parts"]) == sorted([("campaign", str(a)), ("campaign", str(b)), ("utm", "spring-sale")]); c.add(q, ("campaign", a)); assert len(c.see(p)["parts"]) == 2 and c.see(q)["parts"][0]["name"] == "Mail one"
        l = c.do("GET", f"/marketing-plans/{p}/choices"); assert next(x for x in l if x["kind"] == "campaign" and x["ref"] == str(a))["plan"] == "Two", l; assert c.do("GET", f"/r/outreach/{a}")["plan_name"] == "Two"
        assert c.add(p, ("campaign", 999999), ok=False)[0] == 409 and c.add(p, ("thing", 1), ok=False)[0] == 400 and c.add(p, ok=False)[0] == 400 and c.add(999999, ("campaign", a), ok=False)[0] == 404
        n = c.do("POST", f"/marketing-plans/{p}/copy", {})["id"]; d = c.see(n); assert d["plan"]["name"] != "One" and d["plan"]["target"] == 5 and d["plan"]["starts"] >= day(), d["plan"]; new = [x for x in d["parts"] if x["kind"] == "campaign"]
        assert len(new) == 1 and new[0]["ref"] != str(b) and sql(f"SELECT status FROM outreach WHERE id={new[0]['ref']}") == "draft", d["parts"]; assert len(c.see(p)["parts"]) == 2, "the first plan keeps its things"
        x = c.see(p)["parts"][0]; c.do("DELETE", f"/marketing-plans/{p}/parts/{x['id']}"); assert len(c.see(p)["parts"]) == 1; c.add(0, ("campaign", a)); assert c.see(q)["parts"] == []
        c.do("DELETE", f"/r/mkt_plans/{p}"); assert c.do("GET", f"/marketing-plans/{p}", ok=False)[0] == 404 and sql(f"SELECT count(*) FROM outreach WHERE id IN ({a},{b})") == "2"
        for want, k in (("ends", {"starts": day(5), "ends": day(1)}), ("ends", {"starts": day(), "ends": day(900)}), ("name", {"name": ""}), ("goal", {"goal": "fun"})): refused(want, c.me, "POST", "/r/mkt_plans", {"name": "x", "starts": day(), "ends": day(3), **k})
        for m, path, k in (("GET", f"/marketing-plans/{q}", None), ("POST", f"/marketing-plans/{q}/parts", {"parts": [{"kind": "utm", "ref": "x"}]}), ("PATCH", f"/r/mkt_plans/{q}", {"name": "x"})): assert api("admin", m, path, k, ok=False)[0] == 404, "another company"

def t_budget():
    """At 80% somebody is told, at 100% messages and ads stop, also at Meta."""
    import ads
    from meta import mock
    t = T + "bud"; person(t); n = camp("email", MAIL, segment_id=group(t), send_at=(datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(days=2)).isoformat()); go(n); assert st(n) == "scheduled"
    ad = ads.ad(start=True)["id"]; assert sql(f"SELECT status FROM ad_campaigns WHERE id={ad}") == "ACTIVE"; keep = camp("email", MAIL, segment_id=group(t), name="outside", send_at=(datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(days=2)).isoformat()); go(keep)
    p = api("admin", "POST", "/r/mkt_plans", {"name": A + " budget", "starts": day(-1), "ends": day(5), "budget": 1000, "stop_at_budget": True})["id"]; api("admin", "POST", f"/marketing-plans/{p}/parts", {"parts": [{"kind": "campaign", "ref": str(n)}, {"kind": "ad", "ref": str(ad)}]})
    base = api("admin", "GET", f"/marketing-plans/{p}")["plan"]["spent"]; k = api("admin", "POST", "/r/mkt_costs", {"name": "x", "amount": 850 - base, "plan_id": p, "day": day()})["id"]; told = lambda: sql(f"SELECT told FROM mkt_plans WHERE id={p}")
    note = lambda w: str(len([m for m in box('admin@northwind.test') if A + ' budget' in str(m) and w in str(m)]))
    wait("the notice at 80%", lambda: told() == "80", 75); assert st(n) == "scheduled" and note("85%") == "1", note("85%"); at = len(mock("/_log")); api("admin", "PATCH", f"/r/mkt_costs/{k}", {"amount": 1100 - base})
    wait("the stop", lambda: told() == "100", 75); wait("the pause", lambda: st(n) == "paused" and sql(f"SELECT status FROM ad_campaigns WHERE id={ad}") == "PAUSED"); assert st(keep) == "scheduled", "nothing outside the plan stops"
    assert any(x["method"] == "POST" and "PAUSED" in str(x) for x in mock("/_log")[at:]), "Meta was told"; assert note("used up") == "1"
    api("admin", "PATCH", f"/r/mkt_plans/{p}", {"budget": 5000}); assert told() == "0", "a new budget counts again"; go(keep, "pause"); api("admin", "DELETE", f"/r/mkt_plans/{p}")

class Writer:
    """Somebody who writes campaigns but may not approve them."""
    n = 0
    def __enter__(s):
        Writer.n += 1; s.role = api("admin", "POST", "/r/roles", {"name": A + str(Writer.n), "permissions": ["outreach.view", "outreach.edit", "meta.edit", "contacts.view", "reports.view"]})["id"]; s.me = f"w{U}{Writer.n}@northwind.test"
        s.id = api("admin", "POST", "/r/users", {"name": "Writer " + U, "email": s.me, "role_id": s.role})["id"]; sql(f"UPDATE users SET password_hash=(SELECT password_hash FROM users WHERE email='admin@northwind.test'),must_change_password=false,status='active' WHERE id={s.id}"); s.was = api("admin", "GET", "/marketing-setup"); return s
    def __exit__(s, *a):
        api("admin", "PUT", "/marketing-setup", {x: s.was[x] for x in ("approve", "approve_from", "two_people")}); sql(f"UPDATE mkt_checks SET state='withdrawn' WHERE asked_by={s.id} AND state='waiting'"); sql(f"UPDATE users SET status='disabled' WHERE id={s.id}")
    def do(s, m, p, d=None, **k): return api(s.me, m, p, d, **k)
def ask(**k): api("admin", "PUT", "/marketing-setup", {"approve": ["campaign", "broadcast", "post"], "approve_from": 0, "two_people": False, **k})
def check(ref, kind="campaign"): return next((x for x in api("admin", "GET", "/marketing-checks")["waiting"] if x["ref"] == ref and x["kind"] == kind), None)
def say(c, act, ok=True, who="admin", **k): d = api("admin", "GET", f"/marketing-checks/{c['id']}"); return api(who, "POST", f"/marketing-checks/{c['id']}/{act}", {"print": d["print"], **k}, ok=ok)

def t_approve():
    """Nothing goes out before somebody said yes, and not after it was changed."""
    with Writer() as w:
        ask(approve_from=2); t = T + "ok"; (a, pa, ea), (b, pb, eb) = person(t), person(t); one = T + "ok1"; person(one)
        small = camp("email", MAIL, segment_id=group(one)); r = w.do("POST", f"/outreach/{small}/act/start", {}); assert not (r or {}).get("waiting"); wait("the small one", lambda: st(small) == "finished")
        n = camp("email", {**MAIL, "subject": "Ask " + U}, segment_id=group(t)); assert w.do("POST", f"/outreach/{n}/act/start", {})["waiting"]; c = check(n); assert c and c["people"] == 2 and c["asked_by"] == "Writer " + U, c; time.sleep(5); assert st(n) == "draft" and not [m for m in box(ea) if "Ask " in m["subject"]]
        assert w.do("POST", f"/outreach/{n}/act/start", {})["waiting"] and len([x for x in api("admin", "GET", "/marketing-checks")["waiting"] if x["ref"] == n]) == 1, "asked once"
        assert say(c, "approve", ok=False, who=w.me)[0] == 403; assert say(c, "return", ok=False)[0] == 400, "it needs a reason"
        old = api("admin", "GET", f"/marketing-checks/{c['id']}")["print"]; w.do("PATCH", f"/r/outreach/{n}", {"content": {**MAIL, "subject": "Ask more " + U}}); assert api("admin", "POST", f"/marketing-checks/{c['id']}/approve", {"print": old}, ok=False)[0] == 409, "what was read is not what would go out"; assert st(n) == "draft"
        say(c, "return", answer="Shorter please"); x = w.do("GET", f"/r/outreach/{n}")["approval"]; assert (x["state"], x["answer"]) == ("returned", "Shorter please"), x; assert say(c, "approve", ok=False)[0] == 409
        assert w.do("POST", f"/outreach/{n}/act/start", {})["waiting"]; say(check(n), "approve"); got(ea, "Ask more " + U); got(eb, "Ask more " + U); wait("the end", lambda: st(n) == "finished")
        # planned, approved, and then changed by somebody who may not approve
        later = (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(days=1)).isoformat(); m = camp("email", MAIL, segment_id=group(t), name="later", send_at=later); assert w.do("POST", f"/outreach/{m}/act/start", {})["waiting"]; say(check(m), "approve"); assert st(m) == "scheduled"
        w.do("PATCH", f"/r/outreach/{m}", {"name": U + " new name"}); assert st(m) == "scheduled", "a name is no change"; w.do("PATCH", f"/r/outreach/{m}", {"content": {**MAIL, "subject": "Other"}}); assert st(m) == "paused", st(m); assert w.do("POST", f"/outreach/{m}/act/start", {})["waiting"]; c = check(m); w.do("POST", f"/marketing-checks/{c['id']}/withdraw", {}); assert not check(m)

def t_two():
    """Always two people: also an administrator needs a second one."""
    with Writer() as w:
        ask(two_people=True); t = T + "two"; person(t); n = camp("email", MAIL, segment_id=group(t)); r = go(n, ok=False); assert r[0] == 409 and "nobody else" in str(r[1]), r
        api("admin", "PATCH", f"/r/roles/{w.role}", {"permissions": ["outreach.view", "outreach.edit", "meta.edit", "marketing.approve"]}); time.sleep(6); assert go(n)["waiting"]; c = check(n); r = say(c, "approve", ok=False); assert r[0] == 409 and "yourself" in str(r[1]), r; say(c, "approve", who=w.me); wait("the campaign", lambda: st(n) == "finished")
        assert api("admin", "PUT", "/marketing-setup", {"approve": ["nothing"]}, ok=False)[0] == 400

def t_social():
    """Posts and broadcasts wait too."""
    import growth, social
    from whatsapp import template
    with Writer() as w:
        ask(); at = len(social.mock("/_log")); r = w.do("POST", "/social/posts", {"text": "Wait " + U, "accounts": [social.PG]}); assert r["waiting"], r; time.sleep(4); assert not [x for x in social.calls("/feed", at) if "Wait " + U in str(x)]; say(check(r["id"], "post"), "approve"); social.done(r["id"])
        g = growth.TAG + "ap"; k, ph = growth.person(g); tp = template("ap"); b = growth.cast(template_id=tp, segment_id=group(g)); assert w.do("POST", f"/meta/broadcasts/{b}/act/send")["waiting"]; time.sleep(3); assert growth.bst(b) == "draft"; assert api("admin", "GET", f"/marketing-checks/{check(b, 'broadcast')['id']}")["thing"]["body"]; say(check(b, "broadcast"), "approve"); wait("the broadcast", lambda: growth.bst(b) == "finished", 25); assert growth.rec(b, ph) == "sent"

def t_compare():
    """Who is left out gets nothing, counts for the comparison, and the sums are right."""
    t = T + "cmp"; ps = [person(t) for _ in range(24)]; n = camp("email", {**MAIL, "subject": "Cmp " + U}, segment_id=group(t), hold_share=50); go(n); wait("the campaign", lambda: st(n) == "finished", 60)
    held = set(map(int, sql(f"SELECT contact_id FROM mkt_held WHERE kind='campaign' AND ref={n}").split())); sent = set(map(int, sql(f"SELECT contact_id FROM outreach_people WHERE outreach_id={n} AND status='sent'").split())); assert held and sent and not held & sent and len(held | sent) == 24, (len(held), len(sent))
    assert not [e for k, _, e in ps if k in held and [m for m in box(e) if "Cmp " in m["subject"]]]; assert 4 <= len(held) <= 20 and api("admin", "GET", f"/r/outreach/{n}")["held"] == len(held)
    buy = lambda k, v: sql(f"INSERT INTO chat_orders(company_id,contact_id,amount,currency) VALUES(1,{k},{v},'PKR')"); s, h = sorted(sent), sorted(held); [buy(k, 100) for k in s[:4]]; buy(h[0], 100)
    r = next(x for x in api("admin", "GET", "/comparisons")["rows"] if x["kind"] == "campaign" and x["ref"] == n); assert (r["n1"], r["b1"], r["n0"], r["b0"], r["a1"], r["a0"]) == (len(s), 4, len(h), 1, 400, 100), r
    assert near(r["extra_buyers"], 4 - len(s) / len(h)) and near(r["extra"], 400 - 100 * len(s) / len(h)) and 0 <= r["sure"] <= 1, r  # how sure depends on who was drawn: 4 of 8 against 1 of 16 is a lot
    # the group for all marketing, in a company of its own
    with Co() as c:
        l = [c.one(email=f"h{i}@x.test") for i in range(40)]; assert c.do("GET", "/comparisons").get("all") is None; c.do("PUT", "/marketing-setup", {"hold_pct": 25}); out = lambda: set(map(int, sql(f"SELECT id FROM contacts WHERE company_id={c.id} AND held_back(company_id,id)").split())); one = out(); assert 2 <= len(one) <= 20 and out() == one, one
        a = c.camp("All"); r = c.do("GET", f"/outreach/{a}/reach"); assert r["reach"] == 40 - len(one), r; x = c.do("GET", "/comparisons")["all"]; assert (x["n1"], x["n0"]) == (40 - len(one), len(one)), x
        assert sql(f"SELECT count(*) FROM contacts k WHERE company_id={c.id} AND NOT wants(k,'',NULL)") == "0", "what is no marketing still arrives"
        c.do("PUT", "/marketing-setup", {"new_group": True}); assert out() != one, "other people"; c.do("PUT", "/marketing-setup", {"hold_pct": 0}); assert not out()

def t_calendar():
    """What waits can move, what went out cannot; special days come back every year."""
    with Co() as c:
        a, b = c.camp("Moves"), c.camp("Gone"); at = datetime.datetime.now(datetime.timezone.utc).replace(microsecond=0) + datetime.timedelta(days=3); c.do("PATCH", f"/r/outreach/{a}", {"send_at": at.isoformat()}); sql(f"UPDATE outreach SET status='finished',started_at=now()-interval '1 day' WHERE id={b}"); d = c.camp("No day")
        p = c.plan(name="Bar"); c.add(p, ("campaign", a)); c.do("POST", "/r/mkt_days", {"name": "Eid", "day": "2020-" + day(1)[5:], "yearly": True}); cal = lambda: c.do("GET", f"/marketing-calendar?from={day(-20)}&to={day(40)}"); x = cal(); by = {i["name"]: i for i in x["items"]}
        assert by["Moves"]["plan_id"] == p and by["Gone"]["state"] == "sent" and [i["name"] for i in x["open"]] == ["No day"] and x["plans"][0]["name"] == "Bar" and [s["day"] for s in x["special"]] == [day(1)], x
        mv = lambda i, to, **k: c.do("POST", "/marketing-calendar/move", {"kind": "campaign", "id": i, "day": to}, **k); hour = by["Moves"]["time"]; mv(a, day(9)); by = {i["name"]: i for i in cal()["items"]}; assert (by["Moves"]["day"], by["Moves"]["time"]) == (day(9), hour), by["Moves"]
        mv(d, day(5)); by = {i["name"]: i for i in cal()["items"]}; assert (by["No day"]["day"], by["No day"]["time"], by["No day"]["state"]) == (day(5), "10:00", "draft"), by["No day"]
        assert mv(b, day(5), ok=False)[0] == 409 and mv(a, day(-2), ok=False)[0] == 400 and mv(999999, day(5), ok=False)[0] == 404; assert api("admin", "POST", "/marketing-calendar/move", {"kind": "campaign", "id": a, "day": day(4)}, ok=False)[0] == 404
        assert c.do("GET", f"/marketing-calendar?from={day()}&to={day(400)}", ok=False)[0] == 400

def t_rights():
    for path in ("/marketing-plans", "/marketing-setup", "/marketing-checks", "/comparisons", f"/marketing-calendar?from={day()}&to={day(30)}"): assert api("ayesha", "GET", path, ok=False)[0] == 403, path
    with Writer() as w:
        assert w.do("PUT", "/marketing-setup", {"approve": []}, ok=False)[0] == 403 and w.do("PUT", "/marketing-setup", {"approve_from": 9}, ok=False)[0] == 403; w.do("PUT", "/marketing-setup", {"margin": 42}); menu = {x["key"] for x in w.do("GET", "/me")["menu"]}; assert {"marketing-plans", "marketing-calendar", "approvals", "r-credit"} <= menu, menu
    for want, b in (("credit", {"credit": "x"}), ("days", {"days": 0}), ("days", {"days": 999}), ("margin", {"margin": 0}), ("hold_pct", {"hold_pct": 80}), ("approve_from", {"approve_from": -1})): refused(want, "admin", "PUT", "/marketing-setup", b)

def t_alone():
    """Marketing alone and messages alone have it, the others do not."""
    for mod, has in (("outreach", True), ("meta", True), ("robocall", False), ("calls", False), ("crm", False)):
        with Own(mod) as c:
            menu = {x["key"] for x in c.do("GET", "/me")["menu"]}; assert ({"marketing-plans", "marketing-calendar", "marketing-costs", "comparisons", "r-credit"} <= menu) == has, (mod, menu)
            for p in ("/marketing-plans", "/comparisons", f"/marketing-calendar?from={day()}&to={day(30)}", "/reports/credit?range=30d", "/marketing-checks"): r = c.do("GET", p, ok=False); assert (r[0] == 200) == has, (mod, p, r)

TESTS = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0
    if sql("SELECT count(*) FROM mail_accounts WHERE company_id=1") == "0": api("admin", "POST", "/r/mail_accounts", {"name": "Ours", "from_email": "team@northwind.test", "main": True, **SRV})
    for k in sys.argv[1:] or TESTS:
        t0 = time.time()
        try: TESTS[k](); print(f"ok   {k} ({time.time() - t0:.0f}s)", flush=True)
        except Exception: bad += 1; print("FAIL", k); traceback.print_exc(); sys.stderr.flush()
    sys.exit(bad)
