#!/usr/bin/env python3
"""Commissions: what counts, steps, goals, limits, shared deals, team leads, approved months and corrections, questions, payroll file, API, rights.
Usage: python3 tests/commission.py [name ...]"""
import csv, datetime, io, json, sys, time, traceback
from live import api, http_, sql, tokens, wait
from points import Own
from providers import refused
from teams import T, PW
from zoneinfo import ZoneInfo

NOW = datetime.datetime.now(ZoneInfo("Asia/Karachi"))
def month(back=0):
    y, m = NOW.year, NOW.month - back
    while m < 1: y, m = y - 1, m + 12
    return f"{y}-{m:02d}"
THIS, LAST, OLD = month(), month(1), month(2)
near = lambda a, b: abs(a - b) < .006

class C(T):
    """A company with a lead and three sellers; Lena leads Ann and Ben. Money is PKR."""
    def __init__(s, *mods):
        Own.__init__(s, *(mods or ("crm",))); s.u = {}; s.role = s.do("POST", "/r/roles", {"name": "Seller", "permissions": ["contacts.view", "deals.view", "deals.edit", "bills.view", "bills.edit"]})["id"]
        for n in ("lena", "ann", "ben", "cat"): s.u[n] = s.person(n, s.role)
        s.north = s.do("POST", "/r/teams", {"name": "North", "lead_id": s.id_("lena"), "people": [s.id_("ann"), s.id_("ben")]})["id"]
        sql("UPDATE companies SET settings=jsonb_set(settings,'{currency}',to_jsonb('PKR'::text)) WHERE id=" + str(s.id))
        if "crm" in (mods or ("crm",)):
            l = s.do("GET", "/r/stages")["rows"]; s.won = next(x["id"] for x in l if x["kind"] == "won"); s.open = next(x["id"] for x in l if x["kind"] == "open")
    def plan(s, **k): return s.do("POST", "/r/comm_plans", {"name": "Plan", "what": "deal_won", "everybody": True, "pay": "percent", "rate": 5, "starts_on": OLD + "-01", **k})["id"]
    def sale(s, who, amount, day, cur="PKR", title="Sale"): return int(sql(f"INSERT INTO deals(company_id,stage_id,title,amount,currency,owner_id,closed_at) VALUES({s.id},{s.won},'{title}',{amount},'{cur}',{s.id_(who)},'{day} 12:00+05') RETURNING id").split()[0])
    def run(s): s.do("POST", "/commissions/months", {"month": OLD, "users": [s.id_("cat")], "to": "open"}) # works everything out first
    def sheet(s, who, m=THIS): return s.do("GET", f"/commissions/people/{s.id_(who)}?month={m}")
    def pay(s, who, m=THIS): s.run(); return s.sheet(who, m)["totals"]["amount"]
    def mark(s, to, m, *who, **k): return s.do("POST", "/commissions/months", {"month": m, "users": [s.id_(x) for x in who], "to": to, **k})

def t_steps():
    """Percent, steps for each part, one rate for everything, limits, other currencies, other pipelines, small deals."""
    with C() as c:
        p = c.plan(steps=[{"from": 100000, "rate": 10}, {"from": 50000, "rate": 7}], user_ids=[], everybody=False, team_ids=[c.north]); d1 = c.sale("ann", 40000, LAST + "-03"); c.sale("ann", 80000, LAST + "-05"); c.sale("cat", 90000, LAST + "-05"); c.sale("ann", 30000, OLD + "-28")
        assert near(c.pay("ann", LAST), 2000 + 500 + 3500 + 2000), c.sheet("ann", LAST); assert c.pay("cat", LAST) == 0 and near(c.pay("ann", OLD), 1500)
        l = c.sheet("ann", LAST); assert [near(x["rate"], y) for x, y in zip(l["lines"], (7.5, 5))] == [True, True] and l["over"] and l["totals"]["items"] == 2 and near(l["totals"]["base"], 120000), l["lines"]
        w = l["plans"][0]; assert near(w["sum"], 120000) and w["rate"] == 10 and "next" not in w, w
        c.do("PATCH", f"/r/comm_plans/{p}", {"step_whole": True}); assert near(c.pay("ann", LAST), 12000); c.do("PATCH", f"/r/comm_plans/{p}", {"most": 9000}); l = c.pay("ann", LAST); x = c.sheet("ann", LAST)["lines"]; assert near(l, 9000) and x[0]["cut"] and not x[1]["cut"], x
        c.do("PATCH", f"/r/comm_plans/{p}", {"most": 0, "step_whole": False, "steps": [], "min_amount": 50000}); assert near(c.pay("ann", LAST), 4000)
        c.do("PATCH", f"/r/comm_plans/{p}", {"min_amount": 0, "wait_days": 60}); assert c.pay("ann", LAST) == 0, "not yet"; c.do("PATCH", f"/r/comm_plans/{p}", {"wait_days": 0})
        sql(f"UPDATE deals SET currency='USD',amount=100 WHERE id={d1}"); r = float(sql("SELECT money_rate('USD','PKR')") or 0)
        if r: assert near(c.pay("ann", LAST), round(round(100 * r, 2) * .05 + 1e-9, 2) + 4000), (c.pay("ann", LAST), r)
        s2 = c.do("POST", "/r/pipelines", {"name": "Partners"})["id"]; c.do("PATCH", f"/r/comm_plans/{p}", {"pipeline_id": s2}); assert c.pay("ann", LAST) == 0
        c.do("PATCH", f"/r/comm_plans/{p}", {"active": False}); assert c.pay("ann", LAST) == 0 and c.sheet("ann", LAST)["plans"] == []

def t_goal():
    """Steps by percentage of the goal, own goals, quarters, numbers of deals, the next step and the open deals."""
    with C() as c:
        p = c.plan(name="Goal", rate=2, step_by="goal", goal=100000, goals=[{"user_id": c.id_("ben"), "goal": 50000}], steps=[{"from": 80, "rate": 4}], step_whole=True); c.sale("ann", 60000, THIS + "-01"); c.sale("ben", 60000, THIS + "-01")
        assert near(c.pay("ann"), 1200) and near(c.pay("ben"), 2400); w = c.sheet("ann")["plans"][0]; assert near(w["next"]["left"], 20000) and w["next"]["rate"] == 4 and w["goal"] == 100000, w
        sql(f"INSERT INTO deals(company_id,stage_id,title,amount,currency,owner_id) VALUES({c.id},{c.open},'Open',10000,'PKR',{c.id_('ann')}),({c.id},{c.open},'Open',5000,'PKR',{c.id_('ann')})"); o = c.sheet("ann")["plans"][0]["open"]; assert (o["deals"], o["amount"], o["brings"]) == (2, 15000, 300), o
        c.do("DELETE", f"/r/comm_plans/{p}"); assert c.pay("ann") == 0
        c.plan(name="Each", pay="fixed", rate=100, step_by="count", steps=[{"from": 3, "rate": 250}]); [c.sale("ann", 1, THIS + "-01") for _ in range(3)]; assert near(c.pay("ann"), 100 + 100 + 250 + 250), c.sheet("ann")["lines"]

def t_share():
    """Several people share a deal; the lead of the team gets a part on top."""
    with C() as c:
        c.plan(lead_share=10); d = c.sale("ann", 100000, THIS + "-01"); u = f"/commission-shares/deals/{d}"; assert near(c.pay("ann"), 5000) and near(c.pay("lena"), 500); l = c.sheet("lena"); assert l["lines"][0]["role"] == "lead" and l["lines"][0]["from_name"] == "Ann" and near(l["totals"]["lead"], 500), l["lines"]
        v = c.do("GET", u); assert v["on"]["yes"] and v["owner"]["name"] == "Ann" and v["rows"] == []; rows = lambda *l: {"rows": [{"user_id": c.id_(a), "percent": b} for a, b in l]}
        for b in (rows(("ann", 50)), rows(("ann", 50), ("ann", 50)), rows(("ann", 120), ("ben", -20)), {"rows": [{"user_id": 1, "percent": 100}]}): refused("rows", c.me, "PUT", u, b)
        assert c.as_("ben", "PUT", u, rows(("ben", 100)), ok=False)[0] == 403, "taken from a colleague"; c.as_("ann", "PUT", u, rows(("ann", 60), ("cat", 40)))
        assert near(c.pay("ann"), 3000) and near(c.pay("cat"), 2000) and near(c.pay("lena"), 300); x = c.sheet("cat")["lines"][0]; assert (x["share"], x["base"]) == (40, 40000), x
        c.do("PUT", u, rows()); assert near(c.pay("ann"), 5000) and c.pay("cat") == 0; assert api("admin", "GET", u, ok=False)[0] == 404 and c.do("GET", f"/commission-shares/contacts/{d}", ok=False)[0] == 404
        c.do("PATCH", f"/r/deals/{d}", {"stage_id": c.open}); assert c.pay("ann") == 0 and c.pay("lena") == 0, "opened again"

def t_closed():
    """An approved month never changes. What changes later is a correction in the month that is open."""
    with C() as c:
        p = c.plan(steps=[{"from": 150000, "rate": 8}], step_whole=True, lead_share=10); a, b = c.sale("ann", 100000, LAST + "-05"), c.sale("ann", 40000, LAST + "-20"); assert near(c.pay("ann", LAST), 7000)
        assert c.do("POST", "/commissions/months", {"month": THIS, "users": [c.id_("ann")], "to": "approved"}, ok=False)[0] == 409, "the month is not over"
        r = c.mark("approved", LAST, "ann", "lena", "ben"); assert r["done"] == 2 and [x["why"] for x in r["left"]] == ["has no commission in this month"], r
        x = c.sheet("ann", LAST)["closed"]; assert (x["state"], x["total"], x["currency"], x["approved_by"]) == ("approved", 7000, "PKR", "Owner"), x; assert c.mark("approved", LAST, "ann")["done"] == 0
        c.do("PATCH", f"/r/deals/{b}", {"amount": 20000}); assert near(c.pay("ann", LAST), 7000) and near(c.pay("ann"), -1000), c.sheet("ann"); l = c.sheet("ann"); assert l["lines"][0]["fix"] and near(l["totals"]["fixed"], -1000) and near(c.pay("lena"), -100), l["lines"]
        n = sql(f"SELECT string_agg(id::text,',' ORDER BY id) FROM comm_lines WHERE company_id={c.id}"); c.run(); c.run(); assert n == sql(f"SELECT string_agg(id::text,',' ORDER BY id) FROM comm_lines WHERE company_id={c.id}"), "the same lines"
        c.do("DELETE", f"/r/deals/{b}"); assert near(c.pay("ann"), -2000) and near(c.pay("ann", LAST), 7000)
        c.do("PATCH", f"/r/deals/{a}", {"amount": 200000}); assert near(c.pay("ann"), 16000 - 7000), c.sheet("ann")["lines"] # the step is reached now
        # another plan from today on does not change what was approved, only the amounts of the deals do
        c.do("PATCH", f"/r/deals/{a}", {"amount": 100000}); assert near(c.pay("ann"), -2000); c.do("PATCH", f"/r/comm_plans/{p}", {"rate": 50}); assert near(c.pay("ann"), -2000) and near(c.pay("ann", LAST), 7000), c.sheet("ann")["lines"]
        c.do("PATCH", f"/r/deals/{a}", {"amount": 60000}); assert near(c.pay("ann"), -4000), c.sheet("ann")["lines"]; c.sale("ann", 1000, LAST + "-10"); assert near(c.pay("ann"), -4000), "a new sale in a closed month with a plan that changed"
        # opened again, everything is worked out with the plan of today
        assert c.mark("open", LAST, "ann")["done"] == 1; assert near(c.pay("ann", LAST), 30500) and c.pay("ann") == 0, c.sheet("ann", LAST)["lines"]
        c.mark("approved", LAST, "ann"); r = c.mark("paid", LAST, "ann", on=THIS + "-01", ref="Salary 12"); x = c.sheet("ann", LAST)["closed"]; assert r["done"] == 1 and (x["state"], x["paid_on"], x["paid_ref"]) == ("paid", THIS + "-01", "Salary 12"), x
        assert c.mark("open", LAST, "ann")["left"][0]["why"] == "is paid already" and c.mark("paid", OLD, "cat")["left"][0]["why"] == "is not approved yet"
        c.do("DELETE", f"/r/comm_plans/{p}"); assert near(c.pay("ann", LAST), 30500) and c.sheet("ann", LAST)["lines"][0]["plan"] == "Plan", "a deleted plan"

def t_bills():
    """Invoices: sent, or paid in parts, with and without tax, credit notes, void ones."""
    with C() as c:
        def bill(who, status="open", total=1160, tax=16, day=THIS + "-01"): return int(sql(f"INSERT INTO bills(company_id,owner_id,kind,status,title,total,tax,currency,date,sent_at,label) VALUES({c.id},{c.id_(who)},'invoice','{status}','Beds',{total},{tax},'PKR','{day}','{day} 10:00+05','INV-1') RETURNING id").split()[0])
        def paid(b, amount, status="paid"): sql(f"INSERT INTO payments(company_id,bill_id,amount,currency,status,paid_at,code,about) VALUES({c.id},{b},{amount},'PKR','{status}','{THIS}-01 11:00+05',md5(random()::text),'x')")
        p = c.plan(what="bill_sent", rate=10); b = bill("ann"); bill("ben", "draft"); v = bill("ben", "void"); assert near(c.pay("ann"), 100) and c.pay("ben") == 0; x = c.sheet("ann")["lines"][0]; assert x["about"] == "INV-1, Beds" and x["path"] == f"/customer-invoices/{b}" and near(x["base"], 1000), x
        sql(f"UPDATE bills SET credited=580 WHERE id={b}"); assert near(c.pay("ann"), 50); c.do("PATCH", f"/r/comm_plans/{p}", {"without_tax": False}); assert near(c.pay("ann"), 58)
        c.do("PATCH", f"/r/comm_plans/{p}", {"what": "bill_paid", "without_tax": True}); paid(b, 580); paid(b, 116, "open"); paid(v, 100); assert near(c.pay("ann"), 50) and c.pay("ben") == 0, c.sheet("ann")["lines"]

def t_others():
    """Orders, chats, calls and meetings count too, for the person who did the work."""
    with C("crm", "robocall", "calls", "webchat") as c:
        a, b = c.id_("ann"), c.id_("ben"); at = THIS + "-01 09:00+05"
        o = int(sql(f"INSERT INTO orders(company_id,external_id,number,customer_name,phone,amount,currency,status,kind,by_user_id,decided_at,items) VALUES({c.id},'e1','#1','Rabia','92300',5000,'PKR','confirmed','order',{a},'{at}','[]') RETURNING id").split()[0])
        k = int(sql(f"INSERT INTO calls(company_id,linkedid,direction,from_number,to_number,agent_id,status,result,started_at,ended_at,talk_seconds,disposition_id) SELECT {c.id},'c{c.id}','inbound','923001','100',{b},'ended','answered','{at}','{at}',60,id FROM dispositions WHERE company_id={c.id} AND kind='success' LIMIT 1 RETURNING id").split()[0])
        sql(f"INSERT INTO orders(company_id,external_id,number,customer_name,phone,amount,currency,status,kind,last_call_id,decided_at,items) VALUES({c.id},'e2','#2','Omar','92301',3000,'PKR','confirmed','order',{k},'{at}','[]'),({c.id},'e3','#3','By robo','92302',3000,'PKR','confirmed','order',NULL,'{at}','[]')")
        p = c.plan(name="Orders", what="order_confirmed", rate=2); assert near(c.pay("ann"), 100) and near(c.pay("ben"), 60)
        c.do("PATCH", f"/r/comm_plans/{p}", {"what": "order_delivered", "wait_days": 0}); assert c.pay("ann") == 0; sql(f"UPDATE orders SET delivery='delivered',delivery_at='{at}' WHERE id={o}"); assert near(c.pay("ann"), 100); sql(f"UPDATE orders SET delivery='returned' WHERE id={o}"); assert c.pay("ann") == 0; c.do("DELETE", f"/r/comm_plans/{p}")
        p = c.plan(name="Calls", what="call_success", pay="fixed", rate=40); assert near(c.pay("ben"), 40) and c.sheet("ben")["lines"][0]["path"] == f"/calls/{k}"; c.do("DELETE", f"/r/comm_plans/{p}")
        sql(f"INSERT INTO meetings(company_id,user_id,title,kind,status,starts_at,ends_at) VALUES({c.id},{a},'Visit','visit','held','{at}','{at}'::timestamptz+interval '1 hour'),({c.id},{a},'Missed','visit','missed','{at}','{at}'::timestamptz+interval '1 hour')") if "held" in sql("SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conrelid='meetings'::regclass AND contype='c'") else None
        p = c.plan(name="Meetings", what="meeting_held", pay="fixed", rate=30); assert near(c.pay("ann"), 30), c.sheet("ann"); c.do("DELETE", f"/r/comm_plans/{p}")
        sql(f"INSERT INTO chat_orders(company_id,kind,status,name,phone,amount,currency,user_id,created_at) VALUES({c.id},'order','done','Hira','92303',700,'PKR',{a},'{at}'),({c.id},'order','cancelled','Hira','92303',700,'PKR',{a},'{at}')"); c.plan(name="Chats", what="chat_sale", rate=10); assert near(c.pay("ann"), 70), c.sheet("ann")
        # an order that a person confirms on the screen
        n = int(sql(f"INSERT INTO orders(company_id,external_id,number,customer_name,phone,amount,currency,status,kind,items) VALUES({c.id},'e4','#4','Sadia','92304',1000,'PKR','review','order','[]') RETURNING id").split()[0]); c.do("PATCH", f"/r/orders/{n}", {"status": "confirmed"}); assert sql(f"SELECT by_user_id IS NOT NULL FROM orders WHERE id={n}") == "t"

def t_hand():
    """Bonus, deduction, questions and answers, notices, the file for the payroll and the API."""
    with C() as c:
        c.plan(); c.sale("ann", 10000, LAST + "-05", title="=HYPERLINK(1)"); u = c.id_("ann"); c.run()
        for f, b in (("amount", {"amount": 0, "about": "x"}), ("about", {"amount": 5, "about": " "}), ("user_id", {"amount": 5, "about": "x", "user_id": 1})): refused(f, c.me, "POST", "/commissions/lines", {"user_id": u, "month": LAST, **b})
        n = c.do("POST", "/commissions/lines", {"user_id": u, "month": LAST, "amount": 250.5, "about": "Best score"})["id"]; m = c.do("POST", "/commissions/lines", {"user_id": u, "month": LAST, "amount": -100, "about": "Advance"})["id"]; assert near(c.pay("ann", LAST), 650.5)
        l = c.as_("ann", "GET", f"/commissions/mine?month={LAST}"); assert near(l["totals"]["amount"], 650.5) and {x["by_name"] for x in l["lines"]} == {None, "Owner"}; wait("the notice", lambda: "Best score" in sql(f"SELECT string_agg(text,' ') FROM notices WHERE user_id={u}"))
        k = next(x["id"] for x in l["lines"] if x["role"] == "own"); c.as_("ann", "POST", f"/commissions/lines/{k}/ask", {"text": "Why so little?"}); assert c.as_("ben", "POST", f"/commissions/lines/{k}/ask", {"text": "x"}, ok=False)[0] == 409; refused("text", c.u["ann"][0], "POST", f"/commissions/lines/{k}/ask", {"text": ""})
        assert c.do("GET", f"/commissions?month={LAST}")["rows"][0]["asks"] == 1 and c.mark("approved", LAST, "ann")["left"][0]["why"] == "a question waits for an answer"
        c.do("POST", f"/commissions/lines/{k}/answer", {"text": "5 percent"}); x = next(x for x in c.as_("ann", "GET", f"/commissions/mine?month={LAST}")["lines"] if x["id"] == k); assert (x["answer"], x["answered_by"]) == ("5 percent", "Owner"); c.run(); assert c.mark("approved", LAST, "ann")["done"] == 1
        assert c.do("DELETE", f"/commissions/lines/{m}", ok=False)[0] == 409 and c.do("POST", "/commissions/lines", {"user_id": u, "month": LAST, "amount": 1, "about": "x"}, ok=False)[0] == 409, "the month is closed"
        def file(who, path): b = http_("GET", "/api" + path, None, {"Authorization": "Bearer " + tokens[who][0]}); assert b[0] == 200, b; return list(csv.reader(io.StringIO(b[1].decode("utf-8-sig"))))
        f = file(c.me, f"/commissions/file?month={LAST}"); assert f[1][0] == "Ann" and f[1][8:11] == ["650.50", "PKR", "approved"], f; f = file(c.me, f"/commissions/file?month={LAST}&all=1"); assert len(f) == 4 and any(x[3] == "'=HYPERLINK(1)" for x in f), f
        c.sale("ben", 10000, LAST + "-05"); c.run(); f = file(c.u["ben"][0], f"/commissions/mine/file?month={LAST}&person={u}"); assert {x[0] for x in f[1:]} == {"Ben"}, ("only the own lines", f)
        key = c.do("POST", "/r/api_keys", {"name": "Payroll", "scopes": ["commissions"]}); key = key.get("key") or key.get("secret") or key.get("token"); s, b = http_("GET", f"/v1/commissions?month={LAST}", None, {"Authorization": f"Bearer {key}"}); b = json.loads(b); assert s == 200 and b["commissions"][0]["amount"] == 650.5 and b["commissions"][0]["state"] == "approved", b
        r = c.do("GET", "/reports/commissions?range=90d"); assert near(r["totals"]["amount"], 650.5 + 500) and near(r["totals"]["approved"], 650.5) and near(r["totals"]["open"], 500) and len(r["rows"]) == 2 and r["series"], r["totals"]

def t_rules():
    """Wrong plans say what is wrong, a plan can be tried, and it comes back from the recycle bin."""
    with C() as c:
        ok = {"name": "X", "what": "deal_won", "everybody": True, "rate": 5}
        for f, b in (("rate", {"rate": 101}), ("rate", {"rate": -1}), ("user_ids", {"everybody": False}), ("what", {"what": "order_confirmed"}), ("what", {"what": "nothing"}), ("pay", {"what": "meeting_held"}), ("steps", {"steps": [{"from": 0, "rate": 5}]}), ("steps", {"steps": [{"from": 5, "rate": 5}, {"from": 5, "rate": 6}]}), ("steps", {"steps": [{"from": 5, "rate": 500}]}), ("steps", {"steps": "x"}), ("goal", {"steps": [{"from": 80, "rate": 5}], "step_by": "goal"}), ("goals", {"goals": [{"user_id": 1, "goal": 5}]}), ("step_by", {"what": "meeting_held", "pay": "fixed", "steps": [{"from": 5, "rate": 6}]}), ("ends_on", {"starts_on": THIS + "-02", "ends_on": THIS + "-01"})): refused(f, c.me, "POST", "/r/comm_plans", ok | b)
        n = c.do("POST", "/r/comm_plans", ok)["id"]; assert c.do("GET", f"/r/comm_plans/{n}")["starts_on"][:10] == THIS + "-01" if not isinstance(c.do("GET", f"/r/comm_plans/{n}").get("row"), dict) else True
        c.sale("ann", 10000, LAST + "-05"); c.sale("ben", 20000, OLD + "-05"); assert c.pay("ann", LAST) == 0, "before the first day"; t = c.do("GET", f"/commission-plans/{n}/try"); assert near(t["total"], 1500) and [x["name"] for x in t["people"]] == ["Ben", "Ann"] and t["people"][0]["months"][OLD] == 1000 and LAST in t["months"] and THIS not in t["months"], t
        was = sql(f"SELECT rules_at FROM comm_plans WHERE id={n}"); c.do("PATCH", f"/r/comm_plans/{n}", {"name": "New name", "rate": 5, "steps": []}); assert was == sql(f"SELECT rules_at FROM comm_plans WHERE id={n}"), "only the name"; c.do("PATCH", f"/r/comm_plans/{n}", {"rate": 6}); assert was != sql(f"SELECT rules_at FROM comm_plans WHERE id={n}")
        c.do("DELETE", f"/r/comm_plans/{n}"); b = next(x for x in c.do("GET", "/bin")["rows"] if x["title"] == "New name"); c.do("POST", "/bin/restore", {"ids": [b['id']]}); assert sql(f"SELECT count(*) FROM comm_plans WHERE company_id={c.id}") == "1"

def t_rights():
    """Sellers see only their own, nobody approves the own money when somebody else can, and the page is only there for who has a plan."""
    with C() as c:
        menu = lambda who: {m["key"] for m in (c.as_(who, "GET", "/me") if who != "me" else c.do("GET", "/me"))["menu"]}
        assert "my-commission" not in menu("ann"); p = c.plan(everybody=False, user_ids=[c.id_("ann")], lead_share=5); assert "my-commission" in menu("ann") and "my-commission" in menu("lena") and "my-commission" not in menu("cat") and "commissions" not in menu("ann") and {"commissions", "comm-plans", "r-commissions"} <= menu("me")
        for m, x, b in (("GET", "/commissions", None), ("GET", f"/commissions/people/{c.id_('ben')}", None), ("GET", "/commissions/file", None), ("POST", "/commissions/months", {"month": LAST, "users": [c.id_("ann")], "to": "approved"}), ("POST", "/commissions/lines", {"user_id": c.id_("ann"), "amount": 5, "about": "x"}), ("GET", "/r/comm_plans", None), ("GET", f"/commission-plans/{p}/try", None), ("GET", "/reports/commissions", None)): assert c.as_("ann", m, x, b, ok=False)[0] == 403, x
        assert api("admin", "GET", f"/commission-plans/{p}/try", ok=False)[0] == 404 and api("admin", "GET", f"/commissions/people/{c.id_('ann')}", ok=False)[0] == 404
        me = int(sql(f"SELECT id FROM users WHERE email='{c.me}'")); c.do("POST", "/commissions/lines", {"user_id": me, "month": LAST, "amount": 5, "about": "Alone"}); boss = c.do("POST", "/r/roles", {"name": "Boss", "permissions": ["commissions.view", "commissions.edit"]})["id"]; c.do("PATCH", f"/r/users/{c.id_('cat')}", {"role_id": boss}); time.sleep(5.2)
        refused("user_id", c.me, "POST", "/commissions/lines", {"user_id": me, "month": LAST, "amount": 5, "about": "Mine"}); assert c.do("POST", "/commissions/months", {"month": LAST, "users": [me], "to": "approved"})["left"][0]["why"].startswith("somebody else"); assert c.as_("cat", "POST", "/commissions/months", {"month": LAST, "users": [me], "to": "approved"})["done"] == 1

def t_modules():
    """Companies with one module have commissions for what they do; others have none."""
    with C("calls") as c:
        assert {"commissions", "comm-plans"} <= {m["key"] for m in c.do("GET", "/me")["menu"]}; refused("what", c.me, "POST", "/r/comm_plans", {"name": "X", "what": "deal_won", "everybody": True, "rate": 5}); c.plan(what="call_success", pay="fixed", rate=10)
    with Own("telephony") as c: assert not {"commissions", "comm-plans", "my-commission"} & {m["key"] for m in c.do("GET", "/me")["menu"]} and c.do("GET", "/commissions", ok=False)[0] == 403

TESTS = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0
    for k in sys.argv[1:] or TESTS:
        t0 = time.time()
        try: TESTS[k](); print(f"ok   {k} ({time.time() - t0:.0f}s)", flush=True)
        except Exception: bad += 1; print("FAIL", k); traceback.print_exc(limit=-2); sys.stderr.flush()
    sys.exit(bad)
