#!/usr/bin/env python3
"""The number shop: groups and prices, a number from the balance and on an invoice, the first month by the day, the rent every month, giving back and keeping, papers first, limits, a second buyer, rights, numbers that change hands, the report.
Usage: python3 tests/numshop.py [name ...]"""
import datetime, sys, time, traceback
from live import api, sql, wait
from points import Own
from providers import refused
U = str(time.time_ns())[-7:]; sup = lambda m, p, d=None, **k: api("super", m, p, d, **k)
today = lambda: datetime.date.fromisoformat(sql("SELECT platform_day()"))
near = lambda a, b: abs(float(a) - float(b)) < .011
class Shop:
    """A group of its own with numbers that nobody else gets."""
    n = 0
    def __init__(s, count=3, **k):
        Shop.n += 1; s.city = f"Town {U} {Shop.n}"; s.g = {"name": s.city, "country": "Testland", "city": s.city, "kind": "local", "currency": "PKR", "setup": 500, "rent": 310, "cost": 100, "for_sale": True, **k}; s.g["id"] = s.id = sup("POST", "/platform/number-groups", s.g)["id"]
        s.nos = [f"990{U}{Shop.n}{i}" for i in range(count)]; [sql(f"INSERT INTO numbers(number,group_id) VALUES('{x}',{s.id})") for x in s.nos]; s.ids = [int(sql(f"SELECT id FROM numbers WHERE number='{x}'")) for x in s.nos]
    def __enter__(s): return s
    def __exit__(s, *a): sql(f"DELETE FROM numbers WHERE group_id={s.id}"); sql(f"DELETE FROM num_groups WHERE id={s.id}")
    def rows(s, c): return [r["number"] for r in c.do("GET", "/number-shop?city=" + s.city.replace(" ", "%20"))["rows"]]
def see(c, n): return next((r for r in c.do("GET", "/number-shop")["mine"] if r["id"] == n), None)
def money(c, v=10000): sup("PATCH", f"/r/companies/{c.id}", {"billing_on": True, "billing_currency": "PKR", "status": "active"}); v and sup("POST", f"/platform/companies/{c.id}/money", {"kind": "topup", "amount": v})
def bal(c): return float(sql(f"SELECT balance FROM companies WHERE id={c.id}"))
def tick(c): sup("PATCH", f"/r/companies/{c.id}", {"low_balance": 0})
def inv(c): return [r.split("|") for r in sql(f"SELECT kind,status,currency,subtotal,lines::text FROM invoices WHERE company_id={c.id} ORDER BY id").split("\n") if r]

def t_balance():
    """From the balance: setup and a month, then each month, by the day when it ends, and never below what is there when it is taken."""
    with Own("telephony") as c, Shop() as s:
        a, b, _ = s.ids; money(c, 800); assert s.rows(c) == s.nos; e = c.do("POST", f"/number-shop/{a}/take", {}, ok=False); assert e[0] == 409 and "810" in str(e[1]) and "800" in str(e[1]), e
        sup("POST", f"/platform/companies/{c.id}/money", {"kind": "topup", "amount": 9200}); c.do("POST", f"/number-shop/{a}/take", {"label": "Front desk"}); assert near(bal(c), 9190) and s.rows(c) == s.nos[1:]
        m = see(c, a); assert m["label"] == "Front desk" and m["rent"] == 310 and m["taken_on"] == str(today()) and m["paid_to"] > str(today() + datetime.timedelta(27)), m
        assert next(r for r in c.do("GET", "/r/numbers?size=50")["rows"] if r["id"] == a)["number"] == s.nos[0]; tick(c); time.sleep(2); assert near(bal(c), 9190), "nothing is charged twice"
        sql(f"UPDATE numbers SET paid_to=paid_to-62,taken_on=taken_on-62 WHERE id={a}"); tick(c); wait("the rent", lambda: bal(c) < 9000); got = bal(c); assert near(got, 9190 - 310 * 2) or near(got, 9190 - 310), got; assert see(c, a)["paid_to"] > str(today())
        sql(f"UPDATE numbers SET paid_to=platform_day()+10 WHERE id={a}"); r = c.do("POST", f"/number-shop/{a}/back", {}); m = see(c, a); assert m["ends_on"] == str(today() + datetime.timedelta(10)), m; c.do("POST", f"/number-shop/{a}/keep"); assert see(c, a)["ends_on"] is None; c.do("POST", f"/number-shop/{a}/back", {})
        sql(f"UPDATE numbers SET paid_to=platform_day(),ends_on=platform_day() WHERE id={a}"); left = bal(c); tick(c); wait("the end", lambda: see(c, a) is None); assert near(bal(c), left) and s.nos[0] not in s.rows(c), "it rests first"
        assert sql(f"SELECT rest_until-platform_day(),label,dest_type FROM numbers WHERE id={a}") == "30||"; sup("POST", "/platform/numbers/group", {"ids": [a], "group_id": s.id, "ready": True}); assert s.nos[0] in s.rows(c)
        sup("POST", "/platform/numbers/group", {"ids": [b], "group_id": s.id, "own_rent": 100}); before = bal(c); c.do("POST", f"/number-shop/{b}/take", {}); assert near(before - bal(c), 600); c.do("POST", f"/number-shop/{b}/back", {"now": True}); assert see(c, b) is None
        what = [x["what"] for x in c.do("GET", "/number-shop")["log"]]; assert what[:3] == ["back", "paid", "taken"] and "stays" in what and "ends" in what, what
        kinds = {r["kind"] for r in sup("GET", f"/platform/companies/{c.id}/ledger")["rows"]}; assert kinds == {"topup", "number"}, kinds

def t_invoice():
    """Without a balance: an invoice until the next one of the plan, and then a line on that one."""
    with Own("telephony") as c, Shop(rent=300, currency="PKR") as s:
        a, b, z = s.ids; sql(f"UPDATE companies SET status='trial' WHERE id={c.id}"); time.sleep(5); e = c.do("POST", f"/number-shop/{a}/take", {}, ok=False); assert e[0] == 409 and "plan first" in str(e[1]), e
        plan = sup("POST", "/r/plans", {"name": "Num " + U, "price_month": 5000, "currency": "PKR", "max_users": 5, "max_channels": 5, "modules": ["telephony"]})["id"]
        try:
            sql(f"UPDATE companies SET status='active',trial_ends_at=NULL,plan_id={plan},cycle='month',setup_paid=true,bill_day=extract(day FROM platform_day()+20)::int,next_invoice=platform_day()+20 WHERE id={c.id}"); had = len(inv(c))
            r = c.do("POST", f"/number-shop/{b}/take", {}); l = inv(c)[had:]; assert r["invoice"] and len(l) == 1 and l[0][:3] == ["numbers", "open", "PKR"], l; t = today(); last = (t.replace(day=1) + datetime.timedelta(32)).replace(day=1); assert 500 + 300 * 20 / 31 - .02 <= float(l[0][3]) <= 500 + 300 * 20 / 28 + .02, l
            assert see(c, b)["paid_to"] == str(t + datetime.timedelta(20)); ahead = int(sql("SELECT ahead_days FROM platform_setup"))
            sql(f"UPDATE companies SET next_invoice=platform_day() WHERE id={c.id}"); sql(f"UPDATE numbers SET paid_to=platform_day() WHERE id={b}"); tick(c); wait("the invoice", lambda: len(inv(c)) > had + 1); p = inv(c)[-1]; assert p[0] == "plan" and "Phone number " + s.nos[1] in p[4], p
            assert 5300 <= float(p[3]) < 5600, p  # the day of payment moved, so it can be more than a month; assert see(c, b)["paid_to"] == sql(f"SELECT next_invoice FROM companies WHERE id={c.id}")
            # no plan: an invoice of its own every month
            sql(f"UPDATE companies SET plan_id=NULL,next_invoice=NULL WHERE id={c.id}"); sql(f"UPDATE numbers SET paid_to=platform_day() WHERE id={b}"); n = len(inv(c)); tick(c); wait("an invoice of its own", lambda: len(inv(c)) > n); q = inv(c)[-1]; assert q[0] == "numbers" and q[1] == "open", q
            time.sleep(1.5); tick(c); time.sleep(1.5); assert len(inv(c)) == n + 1, "only once"
        finally: sql(f"UPDATE companies SET plan_id=NULL WHERE plan_id={plan}"); sql(f"DELETE FROM plans WHERE id={plan}")

def t_papers():
    """Some numbers need papers: the company sends them, the platform reads and gives or refuses."""
    with Own("telephony") as c, Own("telephony") as o, Shop(check_first=True, papers="A copy of the registration.") as s:
        a, b, _ = s.ids; money(c); money(o); refused("text", c.me, "POST", f"/number-shop/{a}/take", {}); r = c.do("POST", f"/number-shop/{a}/take", {"text": "Registration 4711", "label": "Hotline"}); q = r["request"]; assert q and bal(c) == 10000 and s.nos[0] not in s.rows(o)
        assert o.do("POST", f"/number-shop/{a}/take", {"text": "me too"}, ok=False)[0] == 409; w = sup("GET", f"/platform/help/{q}/number")["rows"][0]; assert w["number"] == s.nos[0] and w["state"] == "asked" and w["papers"], w
        assert o.do("POST", f"/number-shop/{w['id']}/withdraw", ok=False)[0] == 409, "another company"; refused("answer", "super", "POST", f"/platform/number-orders/{w['id']}/refuse", {})
        sup("POST", f"/platform/number-orders/{w['id']}/give", {}); m = see(c, a); assert m["label"] == "Hotline" and near(bal(c), 10000 - 810), m; h = c.do("GET", f"/provider-help/{q}"); assert h["status"] == "solved" and "is yours now" in h["messages"][-1]["text"], h
        assert sup("POST", f"/platform/number-orders/{w['id']}/give", {}, ok=False)[0] == 409
        q = c.do("POST", f"/number-shop/{b}/take", {"text": "And this"})["request"]; w = sup("GET", f"/platform/help/{q}/number")["rows"][0]["id"]; sup("POST", f"/platform/number-orders/{w}/refuse", {"answer": "The name is another one."}); x = c.do("GET", "/number-shop")["orders"][0]; assert x["state"] == "refused" and "another one" in x["answer"] and s.nos[1] in s.rows(o), x
        q = o.do("POST", f"/number-shop/{b}/take", {"text": "Papers"})["request"]; w = o.do("GET", "/number-shop")["orders"][0]["id"]; o.do("POST", f"/number-shop/{w}/withdraw"); assert s.nos[1] in s.rows(c) and sup("POST", f"/platform/number-orders/{w}/give", {}, ok=False)[0] == 409

def t_rights():
    """Who may, limits, wrong values, and numbers that an administrator moves."""
    old = sup("GET", "/platform/number-shop")
    with Own("telephony") as c, Own("crm") as x, Shop(4) as s:
        money(c); a, b, d, _ = s.ids
        try:
            sup("PUT", "/platform/number-shop", {**old, "max_numbers": 1}); c.do("POST", f"/number-shop/{a}/take", {}); e = c.do("POST", f"/number-shop/{b}/take", {}, ok=False); assert e[0] == 409 and "1 of the 1" in str(e[1]), e
            sup("PUT", "/platform/number-shop", {**old, "shop_on": False}); assert c.do("GET", "/number-shop")["rows"] == [] and see(c, a); assert c.do("POST", f"/number-shop/{b}/take", {}, ok=False)[0] == 409
        finally: sup("PUT", "/platform/number-shop", old)
        for who in ("ayesha", "zari"): assert api(who, "POST", f"/number-shop/{b}/take", {}, ok=False)[0] == 403, who
        assert x.do("GET", "/number-shop", ok=False)[0] == 403; e = c.do("DELETE", f"/r/numbers/{a}", ok=False); assert e[0] == 409 and "Give it back" in str(e[1]), e; assert api("admin", "POST", f"/number-shop/{a}/back", {}, ok=False)[0] == 404
        for f, v in (("name", ""), ("country", ""), ("kind", "x"), ("rent", -1), ("currency", "XXZ"), ("papers", "")): refused(f, "super", "POST", "/platform/number-groups", {**s.g, "check_first": f == "papers", f: v})
        assert sup("DELETE", f"/platform/number-groups/{s.id}", ok=False)[0] == 409; assert api("admin", "GET", "/platform/number-shop", ok=False)[0] == 403
        sup("POST", "/platform/numbers/assign", {"ids": [d], "company_id": c.id}); t = bal(c); tick(c); wait("the rent of a given number", lambda: bal(c) < t); assert near(t - bal(c), 310); sup("POST", "/platform/numbers/assign", {"ids": [d], "company_id": None}); assert sql(f"SELECT rest_until IS NOT NULL AND paid_to IS NULL FROM numbers WHERE id={d}") == "t"
        r = sup("GET", "/platform/number-report"); g = next(g for g in r["groups"] if g["name"] == s.city); assert (g["n"], g["used"]) == (4, 1) and r["now"]["used"] >= 1 and len(r["months"]) == 12 and next(y for y in r["companies"] if y["id"] == c.id)["n"] == 1, g
    assert sql(f"SELECT count(*) FROM numbers WHERE id={a}") == "0"

def t_gone():
    """A company that is deleted leaves its numbers to the platform, and they rest."""
    with Shop() as s:
        with Own("telephony") as c: money(c); c.do("POST", f"/number-shop/{s.ids[0]}/take", {})
        assert sql(f"SELECT company_id IS NULL AND rest_until>platform_day() FROM numbers WHERE id={s.ids[0]}") == "t"

ALL = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0
    for k in sys.argv[1:] or ALL:
        t = time.time()
        try: ALL[k](); print(f"ok    {k} ({time.time() - t:.0f} s)", flush=True)
        except Exception: bad = 1; print("FAIL ", k, flush=True); traceback.print_exc()
    sys.exit(bad)
