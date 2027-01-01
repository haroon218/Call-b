#!/usr/bin/env python3
"""Resellers: who becomes one, own prices for plans, calls and numbers, customers with invoices from the reseller, what the reseller owes the platform (balance and invoice), help and access, rights between two resellers, moving companies, the report.
Needs mailmock :9600. Not beside billing.cjs or platform.cjs. Usage: python3 tests/resellers.py [name ...]"""
import datetime, json, sys, time, traceback
from live import api, http_, sql, tokens, wait
from points import Own, PW
from providers import refused
from kinds import gone
U = str(time.time_ns())[-7:]; sup = lambda m, p, d=None, **k: api("super", m, p, d, **k)
today = lambda: datetime.date.fromisoformat(sql("SELECT platform_day()")); near = lambda a, b, e=.011: abs(float(a) - float(b)) < e
TERMS = {"active": True, "plan_off": 0, "usage_off": 0, "number_off": 0, "deck_id": None, "plan_ids": [], "max_companies": 0, "may_enter": True}
class Seller(Own):
    """A reseller of its own with a plan that only it may sell: 3100 a month from the platform."""
    def __init__(s, **terms):
        super().__init__("crm", "telephony", "calls"); s.kids = []; s.decks = []
        s.plan = sup("POST", "/r/plans", {"name": f"Whole {U} {Own.n}", "price_month": 3100, "price_year": 31000, "setup_fee": 200, "user_price": 100, "currency": "PKR", "max_users": 5, "max_channels": 5, "modules": ["crm", "telephony", "calls"], "public": False})["id"]
        sup("PATCH", f"/r/companies/{s.id}", {"billing_on": True, "billing_currency": "PKR", "status": "active"}); sup("POST", "/platform/resellers", {"company_id": s.id}); s.terms(**terms); time.sleep(5.2)
    def terms(s, **k): sup("PUT", f"/platform/resellers/{s.id}", {**TERMS, "plan_ids": [s.plan], **k})
    def price(s, month=5000, **k): s.do("PUT", "/partner/prices", {"call_up": 0, "number_up": 0, **{x: k.pop(x) for x in ("call_up", "number_up") if x in k}, "rows": [{"id": s.plan, "name": "Team", "about": "All a team needs", "price_month": month, "price_year": month * 10, "setup_fee": 500, "user_price": 300, "channel_price": 0, "on_sale": True, "priced": True, **k}]})
    def setup(s, **k): s.do("PUT", "/partner/settings", {**s.do("GET", "/partner/settings"), "legal_name": "Seller Ltd", "email": "billing@seller.test", "number_format": "SEL-{{year}}-{{number}}", **k})
    def sell(s, days=0, **k):
        s.seat += 1; me = f"k{s.seat}@{U}{s.id}.test"; r = s.do("POST", "/partner/companies", {"name": f"Kid {U} {s.id} {s.seat}", "timezone": "Asia/Karachi", "country_code": "92", "plan_id": s.plan, "cycle": "month", "trial_days": days, "admin_name": "Kid Owner", "admin_email": me, **k}); s.kids.append(r["id"])
        c, b = http_("POST", "/api/auth/login", {"email": me, "password": r["admin_password"]}); http_("POST", "/api/me/password", {"current": r["admin_password"], "next": PW}, {"Authorization": "Bearer " + json.loads(b)["access"]}); c, b = http_("POST", "/api/auth/login", {"email": me, "password": PW}); tokens[me] = (json.loads(b)["access"], time.time())
        k = Own.__new__(Own); k.me, k.id, k.seat = me, r["id"], 0; return k, r
    def inside(s, kid, m, p, d=None, **k): return api(s.me, m, p, d, company=kid.id, **k)
    def __exit__(s, *a): [gone(k) for k in s.kids if sql(f"SELECT 1 FROM companies WHERE id={k}")]; gone(s.id); sql(f"UPDATE companies SET plan_id=NULL WHERE plan_id={s.plan}"); sql(f"DELETE FROM plans WHERE id={s.plan}"); [sql(f"DELETE FROM rate_decks WHERE id={d}") for d in s.decks]
def bal(c): return float(sql(f"SELECT balance FROM companies WHERE id={c.id}"))
def costs(s, kid, kind): return [float(x or 0) for x in sql(f"SELECT coalesce(sum(amount),0),coalesce(sum(sold),0) FROM reseller_costs WHERE company_id={s.id} AND customer_id={kid.id} AND kind='{kind}'").split("|")]
def bill(): sup("PUT", "/platform/setup", {})
MONTH = lambda: (lambda t: ((t.replace(day=28) if t.day > 28 else t).replace(month=t.month % 12 + 1, year=t.year + t.month // 12) - t).days)(today())

def t_start():
    """A company becomes a reseller, sees its pages, and nobody without it does."""
    with Own("crm") as x, Seller() as s:
        for p in ("/partner/overview", "/partner/companies", "/partner/prices", "/partner/settings", "/partner/invoices", "/partner/help", "/partner/report"): s.do("GET", p); assert x.do("GET", p, ok=False)[0] in (402, 403), p; assert api("ayesha", "GET", p, ok=False)[0] in (402, 403), p
        m = s.do("GET", "/me"); keys = {i["key"] for i in m["menu"]}; assert {"partner", "partner-companies", "partner-prices", "partner-help", "pay-ways"} <= keys or {"partner", "partner-companies"} <= keys, keys; assert not any(i["key"].startswith("partner") for i in x.do("GET", "/me")["menu"])
        assert sup("PATCH", f"/r/companies/{x.id}", {"modules": ["crm", "reseller"]}) is not None and "reseller" not in sql(f"SELECT modules FROM companies WHERE id={x.id}"), "the module comes only with the terms"
        refused("modules", "super", "POST", "/r/plans", {"name": "No", "modules": ["crm", "reseller"]}); e = s.do("POST", "/partner/companies", {"name": "A", "plan_id": s.plan, "admin_name": "B", "admin_email": "b@b.test"}, ok=False); assert e[0] == 400 and "prices" in str(e[1]), e
        s.price(); assert s.do("POST", "/partner/companies", {"name": "A", "plan_id": int(sql("SELECT id FROM plans WHERE public ORDER BY id LIMIT 1")), "admin_name": "B", "admin_email": f"b{U}@b.test"}, ok=False)[0] == 400, "a plan that is not agreed"
        for want, d in (("call_up", {"call_up": -1, "rows": []}), ("number_up", {"number_up": 2000, "rows": []}), ("rows", {"rows": [{"id": s.plan, "price_month": -5, "priced": True}]})): refused(want, s.me, "PUT", "/partner/prices", d)
        g = {**s.do("GET", "/partner/settings"), "legal_name": "Seller"}
        for want, d in (("number_format", {"number_format": "X"}), ("help_email", {"help_email": "no"}), ("tax_rate", {"tax_rate": 200})): refused(want, s.me, "PUT", "/partner/settings", {**g, **d})
        for want, d in (("plan_off", {"plan_off": 120}), ("plan_ids", {"plan_ids": [999999]}), ("deck_id", {"deck_id": 999999})): refused(want, "super", "PUT", f"/platform/resellers/{s.id}", {**TERMS, **d})
        k, r = s.sell(10); s.terms(max_companies=1); e = s.do("POST", "/partner/companies", {"name": "More", "plan_id": s.plan, "admin_name": "B", "admin_email": f"c{U}@b.test"}, ok=False); assert e[0] == 409 and "1 of the 1" in str(e[1]), e
        assert sup("PUT", f"/platform/resellers/{s.id}", {**TERMS, "active": False}, ok=False)[0] == 409; refused("company_id", "super", "POST", "/platform/resellers", {"company_id": k.id}); gone_ = sup("DELETE", f"/r/companies/{s.id}", ok=False); assert gone_[0] == 409, gone_

def t_plan():
    """The customer pays the reseller its price, the reseller pays the platform its own for each day."""
    with Seller(plan_off=20) as s:
        s.setup(tax_name="GST", tax_rate=10, next_number=40); s.price(); sup("POST", f"/platform/companies/{s.id}/money", {"kind": "topup", "amount": 10000}); k, r = s.sell()
        assert r.get("invoice"), r; i = s.do("GET", "/partner/invoices")["rows"]; assert len(i) == 1 and i[0]["id"] == r["invoice"] and i[0]["number"].startswith("SEL") and near(i[0]["total"], 6050) and i[0]["currency"] == "PKR", i
        assert not any(x["id"] == r["invoice"] for x in sup("GET", "/r/platform_invoices?size=100")["rows"]), "the platform does not count them as its own"; v = k.do("GET", "/subscription"); assert v["plan"]["name"] == "Team" and v["plan"]["price_month"] == 5000, v["plan"]; assert str(v["plans"]).find("3100") < 0 and len(v["plans"]) == 1, v["plans"]
        s.do("POST", f"/partner/invoices/{r['invoice']}/paid", {"reference": "Cash"}); wait("active", lambda: sql(f"SELECT status FROM companies WHERE id={k.id}") == "active"); bill(); wait("the first day", lambda: costs(s, k, "plan")[0] > 0)
        d = MONTH(); c, sold = costs(s, k, "plan"); assert near(c, 3100 * .8 / d, .02) and near(sold, 5000 / d, .02), (c, sold, d); assert costs(s, k, "setup") == [160, 500], costs(s, k, "setup"); bill(); time.sleep(1.5); assert near(costs(s, k, "plan")[0], c), "a day counts once"
        taken = 10000 - bal(s); open_ = float(sql(f"SELECT coalesce(sum(amount),0) FROM reseller_items WHERE company_id={s.id} AND billed_id IS NULL")); assert near(taken + open_, c + 160, .02), (taken, open_)
        sql(f"UPDATE companies SET resold_to=platform_day()-3 WHERE id={k.id}"); bill(); wait("the days that were missed", lambda: costs(s, k, "plan")[0] > c * 4.5); assert near(costs(s, k, "plan")[0], c * 5, c * .5)
        o = s.do("GET", "/partner/overview"); assert o["companies"] == 1 and o["active"] == 1 and o["month"]["sold"] > o["month"]["cost"] > 0, o; rep = s.do("GET", "/partner/report"); assert rep["customers"][0]["id"] == k.id and {x["kind"] for x in rep["kinds"]} == {"plan", "setup"}, rep
        p = sup("GET", f"/platform/resellers/{s.id}"); assert near(p["sum"]["cost"], rep["sum"]["cost"]) and next(x for x in sup("GET", "/platform/resellers")["rows"] if x["id"] == s.id)["usd"] > 0
        s.do("PATCH", f"/partner/companies/{k.id}", {"own_price": 4000}); v = s.do("GET", f"/partner/companies/{k.id}/subscription"); assert v["plan"]["price_month"] == 5000 and "4000" in json.dumps(v), v

def t_invoice():
    """Without a balance the platform writes one invoice a month for all customers."""
    with Seller() as s:
        sup("PATCH", f"/r/companies/{s.id}", {"billing_on": False}); s.setup(); s.price(); a, ra = s.sell(); b, rb = s.sell()
        for r in (ra, rb): s.do("POST", f"/partner/invoices/{r['invoice']}/paid", {})
        wait("both active", lambda: sql(f"SELECT count(*) FROM companies WHERE reseller_id={s.id} AND status='active'") == "2"); bill(); wait("open items", lambda: int(sql(f"SELECT count(*) FROM reseller_items WHERE company_id={s.id}")) == 4); owed = float(sql(f"SELECT round(sum(round(amount,2)),2) FROM reseller_items WHERE company_id={s.id}"))
        was = sql("SELECT invoices_on FROM platform_setup"); before = sup("GET", "/platform/setup")
        try:
            sup("PUT", "/platform/setup", {"invoices_on": True, "legal_name": before["legal_name"] or "Switchyard"}); sql(f"UPDATE reseller_items SET month=(month-interval '1 month')::date WHERE company_id={s.id}"); bill(); wait("the invoice", lambda: sql(f"SELECT count(*) FROM invoices WHERE company_id={s.id} AND kind='reseller'") == "1")
            i = json.loads(sql(f"SELECT row_to_json(i) FROM invoices i WHERE company_id={s.id} AND kind='reseller'")); assert near(i["subtotal"], owed, .03) and len(i["lines"]) == 4 and i["reseller_id"] is None, i; bill(); time.sleep(1.5); assert sql(f"SELECT count(*) FROM invoices WHERE company_id={s.id} AND kind='reseller'") == "1"
            assert str(i["id"]) in json.dumps(s.do("GET", "/subscription")) or any(x["id"] == i["id"] for x in s.do("GET", "/r/my_invoices")["rows"])
        finally: sup("PUT", "/platform/setup", {"invoices_on": was == "t"})

def t_usage():
    """Calls, messages and numbers: one price for the customer, another for the reseller."""
    with Seller(number_off=50) as s:
        s.setup(); s.price(number_up=20, call_up=25); sup("POST", f"/platform/companies/{s.id}/money", {"kind": "topup", "amount": 5000}); k, r = s.sell(); s.do("POST", f"/partner/invoices/{r['invoice']}/paid", {}); wait("active", lambda: sql(f"SELECT status FROM companies WHERE id={k.id}") == "active"); assert bal(k) == 0
        s.do("POST", f"/partner/companies/{k.id}/money", {"kind": "topup", "amount": 3000}); assert bal(k) == 3000; l = s.do("GET", f"/partner/companies/{k.id}/ledger")["rows"]; assert len(l) == 1 and l[0]["amount"] == 3000, l
        g = sup("POST", "/platform/number-groups", {"name": "R " + U, "country": "Testland", "city": "R" + U, "kind": "local", "currency": "PKR", "setup": 500, "rent": 300, "cost": 100, "for_sale": True})["id"]; no = f"991{U}1"; sql(f"INSERT INTO numbers(number,group_id) VALUES('{no}',{g})"); n = int(sql(f"SELECT id FROM numbers WHERE number='{no}'"))
        try:
            x = next(y for y in k.do("GET", f"/number-shop?city=R{U}")["rows"] if y["id"] == n); assert near(x["rent"], 360) and near(x["setup"], 600), x; mine = bal(s); wait("the days", lambda: costs(s, k, "plan")[0] > 0); time.sleep(1); mine = bal(s); k.do("POST", f"/number-shop/{n}/take", {})
            assert near(bal(k), 3000 - 960), bal(k); assert near(mine - bal(s), 400), (mine, bal(s)); assert costs(s, k, "number") == [400, 960], costs(s, k, "number"); d = s.do("GET", f"/partner/companies/{k.id}"); assert d["numbers"][0]["number"] == no and near(d["numbers"][0]["rent"], 360), d["numbers"]
        finally: sql(f"DELETE FROM numbers WHERE group_id={g}"); sql(f"DELETE FROM num_groups WHERE id={g}")

def t_help():
    """Questions go to the reseller when it helps itself, and it enters only with permission."""
    with Seller() as s, Seller() as o:
        s.setup(own_help=True, help_intro="Ask us.", help_topics=["Phones", "Bills"]); o.setup(own_help=False); s.price(); o.price(); k, _ = s.sell(10); z, _ = o.sell(10); h = k.do("GET", "/provider-help"); assert h["intro"] == "Ask us." and h["topics"] == ["Phones", "Bills"], h
        q = k.do("POST", "/provider-help", {"subject": "No sound", "text": "On every call", "topic": "Phones"})["id"]; q2 = z.do("POST", "/provider-help", {"subject": "For the platform", "text": "Hello"})["id"]
        mine = lambda who, p: [x["id"] for x in who("GET", p)["rows"]]; assert (mine(s.do, "/partner/help"), mine(o.do, "/partner/help")) == ([q], []), (q, q2, mine(s.do, "/partner/help"), mine(o.do, "/partner/help")); ids = mine(sup, "/platform/help"); assert q2 in ids and q not in ids
        for m, p, d in (("GET", f"/partner/help/{q}", None), ("PATCH", f"/partner/help/{q}", {"status": "solved"}), ("POST", f"/partner/help/{q}/messages", {"text": "x"}), ("GET", f"/partner/companies/{k.id}", None), ("POST", f"/partner/companies/{k.id}/money", {"kind": "topup", "amount": 5}), ("GET", f"/partner/companies/{k.id}/ledger", None), ("POST", f"/partner/companies/{k.id}/open", {}), ("PATCH", f"/partner/companies/{k.id}", {"name": "Stolen"})): r = o.do(m, p, d, ok=False); assert r[0] == 404, (m, p, r)
        assert s.do("GET", f"/partner/help/{q}")["subject"] == "No sound"; s.do("POST", f"/partner/help/{q}/messages", {"text": "We look."}); v = k.do("GET", f"/provider-help/{q}"); assert v["messages"][-1]["text"] == "We look." and v["status"] == "answered", v
        e = s.do("POST", f"/partner/companies/{k.id}/open", {}, ok=False); rule = sql("SELECT entry FROM prov_platform")
        if e[0] == 403: a = s.do("POST", f"/partner/companies/{k.id}/entry/ask", {"level": "change", "hours": 2, "reason": "To look at the phones"}); w = k.do("GET", "/provider-access"); a = next(x for x in w["rows"] if x["state"] == "asked"); k.do("POST", f"/provider-access/{a['id']}/allow", {"level": "change", "hours": 2}); s.do("POST", f"/partner/companies/{k.id}/open", {})
        me = s.inside(k, "GET", "/me"); assert me["company"]["id"] == k.id and me.get("partner"), me.get("company"); assert s.inside(z, "GET", "/me", ok=False)[0] in (403, 404), "the customer of another"; c = s.inside(k, "POST", "/r/contacts", {"name": "By the seller", "phone": "+923009998877"})["id"]; assert sql(f"SELECT company_id FROM contacts WHERE id={c}") == str(k.id)
        assert s.inside(k, "GET", "/platform/companies/1", ok=False)[0] == 403 and s.do("GET", "/platform/resellers", ok=False)[0] == 403; s.terms(may_enter=False); time.sleep(5.2); assert s.inside(k, "GET", "/me", ok=False)[0] == 403
        assert sql(f"SELECT count(*) FROM audit_logs WHERE company_id={k.id} AND entity='contacts'") != "0"

def t_move():
    """A company moves to a reseller and back; currency, access and open questions follow."""
    with Seller() as s, Own("crm") as x:
        s.setup(own_help=True); q = x.do("POST", "/provider-help", {"subject": "Before", "text": "the move"})["id"]; refused("reseller_id", "super", "POST", f"/platform/companies/{s.id}/reseller", {"reseller_id": s.id}); refused("reseller_id", "super", "POST", f"/platform/companies/{x.id}/reseller", {"reseller_id": 1})
        sql(f"UPDATE companies SET billing_currency='USD' WHERE id={x.id}"); sup("POST", f"/platform/companies/{x.id}/money", {"kind": "topup", "amount": 5}); e = sup("POST", f"/platform/companies/{x.id}/reseller", {"reseller_id": s.id}, ok=False); assert e[0] == 409 and "PKR" in str(e[1]), e; sup("POST", f"/platform/companies/{x.id}/money", {"kind": "correction", "amount": -5, "note": "Back"})
        sup("POST", f"/platform/companies/{x.id}/reseller", {"reseller_id": s.id}); assert sql(f"SELECT billing_currency||billing_on FROM companies WHERE id={x.id}") == "PKRtrue"; assert [c["id"] for c in s.do("GET", "/partner/companies")["rows"]] == [x.id]; assert s.do("GET", "/partner/help")["rows"][0]["id"] == q
        e = sup("PATCH", f"/r/companies/{s.id}", {"billing_currency": "USD"}, ok=False); assert e[0] == 400 and "customers" in str(e[1]), e; s.do("PATCH", f"/partner/companies/{x.id}", {"status": "suspended"}); time.sleep(.5); assert x.do("GET", "/r/contacts", ok=False)[0] in (401, 402, 403); s.do("PATCH", f"/partner/companies/{x.id}", {"status": "active", "name": "Renamed " + U}); time.sleep(5.2); x.do("GET", "/r/contacts"); assert x.do("GET", "/me")["company"]["name"] == "Renamed " + U
        sup("POST", f"/platform/companies/{x.id}/reseller", {"reseller_id": 0}); assert s.do("GET", "/partner/companies")["rows"] == [] and s.do("GET", f"/partner/companies/{x.id}", ok=False)[0] == 404

def t_call():
    """A real call: the customer pays the price of the reseller, the reseller the price of the platform. Needs the phones of the world."""
    from live import act, ended, last_id, new_call, quiet, setup, status; setup()
    with Seller(usage_off=10) as s:
        sup("PATCH", f"/r/companies/{s.id}", {"low_balance": 0}); deck = int(sql(f"INSERT INTO rate_decks(name,kind,currency) VALUES('whole {U}','price','PKR') RETURNING id").split()[0]); s.decks.append(deck); sql(f"INSERT INTO rates(deck_id,direction,prefix,destination,per_minute,connect_fee,first_block,next_block) VALUES({deck},'out','92300','Mobile',6,1,30,30)")
        keep = json.loads(sql("SELECT json_build_object('billing_on',billing_on,'billing_currency',billing_currency,'balance',balance,'credit_limit',credit_limit,'price_deck_id',price_deck_id,'own_trunk_deck_id',own_trunk_deck_id,'low_balance',low_balance,'next_invoice',next_invoice,'plan_id',plan_id,'dialer_deck_id',dialer_deck_id,'order_deck_id',order_deck_id) FROM companies WHERE id=1"))
        tr = sql("SELECT string_agg(id::text,',') FROM trunks WHERE company_id=1")
        try:
            sql(f"UPDATE resellers SET deck_id={deck},call_up=50 WHERE company_id={s.id}"); sup("POST", f"/platform/companies/{s.id}/money", {"kind": "topup", "amount": 100}); sql(f"UPDATE companies SET plan_id=NULL,billing_currency='PKR',balance=100,low_balance=0,credit_limit=0,order_deck_id=NULL,dialer_deck_id=NULL,own_trunk_deck_id=NULL WHERE id=1"); sql(f"UPDATE companies SET reseller_id={s.id} WHERE id=1"); time.sleep(1.2)
            sql(f"UPDATE trunks SET company_id=NULL WHERE id IN ({tr})"); a = last_id(); api("bilal", "POST", "/desk/dial", {"number": "923005551047"}); n = new_call(a); status(n, "talking"); time.sleep(3); act("bilal", n, "hangup"); ended(n); wait("the charge", lambda: sql(f"SELECT status FROM call_charges WHERE call_id={n}") == "done", 10)
            got = sql(f"SELECT price::float8||' '||whole::float8||' '||reseller_id FROM call_charges WHERE call_id={n}"); assert got in (f"6 4 {s.id}", f"6 3.6 {s.id}"), got; whole = float(got.split()[1]); assert near(float(sql("SELECT balance FROM companies WHERE id=1")), 94); assert near(bal(s), 100 - whole), bal(s); assert sql(f"SELECT round(sum(amount),2)::float8||' '||round(sum(sold),2)::float8 FROM reseller_costs WHERE company_id={s.id} AND kind='call'") == f"{whole:g} 6"
            # no money of the reseller: no calls of its customers
            sql(f"UPDATE companies SET balance=0 WHERE id={s.id}"); a = last_id(); api("bilal", "POST", "/desk/dial", {"number": "923005551047"}, ok=False); time.sleep(2); m = sql(f"SELECT string_agg(coalesce(result,''),',') FROM calls WHERE id>{a}"); assert m in ("", "no_balance"), m
        finally:
            sql(f"UPDATE trunks SET company_id=1 WHERE id IN ({tr})"); sql("UPDATE companies SET reseller_id=NULL,resold_to=NULL WHERE id=1"); q = lambda v: "null" if v is None else f"'{v}'"; sql("UPDATE companies SET " + ",".join(f"{a}={q(b)}" for a, b in keep.items()) + " WHERE id=1")

if __name__ == "__main__":
    bad = 0; want = sys.argv[1:]
    for k, f in list(globals().items()):
        if k.startswith("t_") and (not want or k[2:] in want):
            t = time.time()
            try: f(); print(f"ok    {k[2:]:9s} {(f.__doc__ or '').strip()} ({time.time() - t:.0f}s)", flush=True)
            except Exception as e: bad += 1; print(f"FAIL  {k[2:]}", "".join(traceback.format_exc().splitlines(True)[-5:])[:1500], flush=True)
    sys.exit(bad > 0)
