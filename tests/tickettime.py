#!/usr/bin/env python3
"""Time spent on tickets: the clock, minutes by hand, who may change them, time before solving, an invoice from the time, joined tickets, the report, a person's data, the recycle bin.
Usage: python3 tests/tickettime.py [name ...]"""
import sys, time, traceback, uuid
from live import api, sql, wait, tokens
from points import Own
U = uuid.uuid4().hex[:6]; G = {}
A, B, S, ADMIN = "ayesha", "hamza", "bilal", "admin"

def ticket(who=A, **k):
    if "k" not in G: G["k"] = api(ADMIN, "POST", "/r/contacts", {"name": "Time " + U, "phone": "+92300" + str(int(U, 16))[-7:].zfill(7), "email": f"t{U}@time.test"})["id"]
    return api(who, "POST", "/r/tickets", {"subject": "Slow " + U, "contact_id": G["k"], **k})["id"]
def see(t, who=A): return api(who, "GET", f"/tickets/{t}")["time"]
def clock(t, on, who=A, ok=True, **k): return api(who, "POST", f"/tickets/{t}/clock", {"on": on, **k}, ok=ok)
def add(t, m, who=A, ok=True, **k): return api(who, "POST", f"/tickets/{t}/time", {"minutes": m, "note": "", "billable": False, **k}, ok=ok)
def setup(**k): return api(ADMIN, "PUT", "/ticket-setup", {**api(ADMIN, "GET", "/ticket-setup")["setup"], **k})
def back(t, secs): sql(f"UPDATE ticket_times SET started_at=now()-interval '{secs} seconds' WHERE ticket_id={t} AND seconds IS NULL")
def no(r, code, word): assert r[0] == code and word in r[1]["error"]["message"], r

def t_clock():
    a, b = ticket(), ticket(); clock(a, True); r = see(a)["rows"]; assert len(r) == 1 and r[0]["seconds"] is None and r[0]["who"], r
    assert api(A, "GET", "/me/ticket-clock")["clock"]["ticket_id"] == a; clock(a, True); assert len(see(a)["rows"]) == 1  # twice changes nothing
    back(a, 600); assert clock(b, True)["stopped"] == a  # one ticket at a time
    assert 598 <= see(a)["rows"][0]["seconds"] <= 610; back(b, 90); clock(b, False, note="Looked into it"); x = see(b)["rows"][0]; assert 88 <= x["seconds"] <= 95 and x["note"] == "Looked into it", x
    assert api(A, "GET", "/me/ticket-clock")["clock"] is None; clock(b, True); clock(b, False); assert len(see(b)["rows"]) == 1  # a wrong click leaves nothing
    clock(a, True); clock(a, True, who=B); assert len([x for x in see(a)["rows"] if x["seconds"] is None]) == 2; clock(a, False); clock(a, False, who=B)
    assert api(ADMIN, "GET", f"/r/tickets/{a}")["spent"] == 10

def t_hand():
    a = ticket(); n = add(a, 45, note="On the phone", billable=True)["id"]; x = see(a)["rows"][0]; assert (x["seconds"], x["note"], x["billable"]) == (2700, "On the phone", True), x
    for m in (0, -5, 1441): no(add(a, m, ok=False), 400, "1 minute")
    no(add(a, 5, day="2099-01-01", ok=False), 400, "last year"); no(add(a, 5, note="x" * 1001, ok=False), 400, "1,000")
    api(A, "PUT", f"/ticket-times/{n}", {"minutes": 30, "note": "Shorter", "billable": False}); assert see(a)["rows"][0]["seconds"] == 1800
    assert api(B, "PUT", f"/ticket-times/{n}", {"minutes": 1}, ok=False)[0] == 403 and api(B, "DELETE", f"/ticket-times/{n}", ok=False)[0] == 403  # of a colleague
    api(ADMIN, "PUT", f"/ticket-times/{n}", {"minutes": 20, "note": "By the admin"}); assert see(a)["rows"][0]["seconds"] == 1200
    api(A, "DELETE", f"/ticket-times/{n}"); assert see(a)["rows"] == []
    o = Own("crm"); assert o.do("GET", f"/tickets/{a}", ok=False)[0] == 404 and o.do("POST", f"/tickets/{a}/time", {"minutes": 5}, ok=False)[0] == 404 and o.do("DELETE", f"/ticket-times/{add(a, 5)['id']}", ok=False)[0] == 404

def t_need():
    a = ticket(); setup(time_need=True)
    try:
        for w, f in (("edit", lambda: api(A, "PATCH", f"/r/tickets/{a}", {"status": "resolved"}, ok=False)), ("reply", lambda: api(A, "POST", f"/tickets/{a}/reply", {"text": "Done", "note": True, "status": "resolved"}, ok=False))): no(f(), 400, "time first")
        assert not [i for i in api(A, "GET", f"/tickets/{a}")["items"] if i["kind"] == "note"]  # nothing half done
        add(a, 5); api(A, "PATCH", f"/r/tickets/{a}", {"status": "resolved"}); api(A, "PATCH", f"/r/tickets/{a}", {"status": "resolved"})
    finally: setup(time_need=False)
    setup(time_on=False)
    try: assert see(a) == {"on": False}; no(clock(a, True, ok=False), 409, "switched off"); no(add(a, 5, ok=False), 409, "switched off")
    finally: setup(time_on=True)
    no(api(ADMIN, "PUT", "/ticket-setup", {**api(ADMIN, "GET", "/ticket-setup")["setup"], "hour_price": -1}, ok=False), 400, "from 0")

def t_bill():
    a = ticket(); add(a, 90, note="Repair", billable=True); add(a, 20, note="Free of charge"); add(a, 15, billable=True); setup(hour_price=0)
    bill = lambda t=a, who=ADMIN: api(who, "POST", f"/tickets/{t}/bill", {}, ok=False)
    no(bill(), 409, "price of one hour"); setup(hour_price=2000)
    assert bill(who=A)[0] == 403 or api(A, "GET", "/me").get("x") is None
    n = api(ADMIN, "POST", f"/tickets/{a}/bill", {})["id"]; b = api(ADMIN, "GET", f"/bills/{n}"); b = b.get("bill", b); i = b["items"]
    assert [(x["name"], x["qty"], x["price"]) for x in i] == [("Repair", 1.5, 2000), (i[1]["name"], 0.25, 2000)] and i[1]["name"].startswith("Work on"), i
    assert float(sql(f"SELECT total FROM bills WHERE id={n}")) >= 3500 and b["contact_id"] == G["k"], b
    no(bill(), 409, "no billable time"); x = [r for r in see(a)["rows"] if r["note"] == "Repair"][0]; assert x["bill_id"] == n; no(api(A, "PUT", f"/ticket-times/{x['id']}", {"minutes": 1}, ok=False), 409, "on an invoice")
    api(ADMIN, "DELETE", f"/r/bills/{n}"); assert [r for r in see(a)["rows"] if r["note"] == "Repair"][0]["bill_id"] is None  # may be charged again
    c = api(A, "POST", "/r/tickets", {"subject": "Nobody"})["id"]; add(c, 5, billable=True); no(bill(c), 409, "no contact")

def t_join():
    a, b = ticket(), ticket(); add(a, 10); add(b, 20); clock(a, True); back(a, 60); api(A, "POST", f"/tickets/{a}/merge", {"into": b})
    assert sorted(x["seconds"] or 0 for x in see(b)["rows"]) == [0, 600, 1200]; clock(b, False); no(clock(a, True, ok=False), 409, "joined")

def t_forgot():
    a = ticket(); clock(a, True, who="usman"); back(a, 13 * 3600)
    wait("the clock to be stopped", lambda: see(a)["rows"][0]["seconds"] == 60 and "forgotten" in see(a)["rows"][0]["note"], 80)

def t_report():
    a = ticket(); r0 = api(ADMIN, "GET", "/reports/tickets?range=today")["time"]; add(a, 60, billable=True); add(a, 30, who=B); r = api(ADMIN, "GET", "/reports/tickets?range=today")
    assert r["time"]["seconds"] - r0["seconds"] == 5400 and r["time"]["billable"] - r0["billable"] == 3600, (r0, r["time"])
    assert [x for x in r["time_customers"] if U in x["name"]] and len(r["time_people"]) >= 2 and r["time_kinds"], r["time_customers"]

def t_bin():
    a = ticket(); add(a, 33, note="Stays"); api(ADMIN, "DELETE", f"/r/tickets/{a}"); assert sql(f"SELECT count(*) FROM ticket_times WHERE ticket_id={a}") == "0"
    b = [x for x in api(ADMIN, "GET", "/bin?kind=tickets")["rows"] if "Slow " + U in x["title"]][0]; api(ADMIN, "POST", "/bin/restore", {"ids": [b["id"]]}); assert see(a)["rows"][0]["note"] == "Stays"

def t_links():
    L = lambda **k: api(ADMIN, "POST", "/r/call_links", {"name": "ERP", "url": "https://erp.example/find?tel={{phone}}", **k}, ok=False)
    for u in ("erp.example", "javascript:alert(1)", "https://{{name}}.example/", "https://a.b/{{x y}}", "ftp://a.b/", "https://me:pw@a.b/", "https://a.b/c d"): no(L(url=u), 400, "" if " " not in u or "{{" in u else "address"); 
    s, r = L(url="https://erp.example/{{first_name}}/x?tel={{phone}}&d={{digits}}&o={{organization}}&v={{own.size}}&q={{queue}}"); assert s in (200, 201), r; n = r["id"]
    t = api(ADMIN, "POST", "/call-links/try", {"url": "https://a.b/?p={{phone}}&o={{organization}}&z={{odd}}"}); assert t == {"url": "https://a.b/?p=%2B15550100&o=Example%20Ltd&z=", "empty": ["odd"]}, t
    call = lambda d, q: sql(f"SELECT c.id FROM calls c JOIN contacts k ON k.id=c.contact_id WHERE c.company_id=(SELECT company_id FROM users WHERE email='admin@northwind.test') AND c.direction='{d}' AND c.agent_id IS NOT NULL ORDER BY c.id DESC LIMIT 1")
    c = call("inbound", 0); v = sql(f"SELECT c.from_number||'|'||split_part(k.name,' ',1)||'|'||c.agent_id FROM calls c JOIN contacts k ON k.id=c.contact_id WHERE c.id={c}").split("|")
    u = [x for x in api(ADMIN, "GET", f"/calls/{c}/links")["rows"] if x["id"] == n][0]["url"]; assert f"/{v[1]}/x?tel=%2B{v[0].strip('+')}&d={v[0].strip('+')}&" in u and "{{" not in u, (u, v)
    who = {sql(f"SELECT id FROM users WHERE email='{w}@northwind.test'"): w for w in (A, B, "zara", "usman", "mariam")}; other = next(w for i, w in who.items() if i != v[2]); assert api(other, "GET", f"/calls/{c}/links", ok=False)[0] == 403
    api(ADMIN, "PATCH", f"/r/call_links/{n}", {"direction": "outbound"}); assert not [x for x in api(ADMIN, "GET", f"/calls/{c}/links")["rows"] if x["id"] == n]
    assert api(A, "GET", "/r/call_links", ok=False)[0] == 403; api(ADMIN, "DELETE", f"/r/call_links/{n}")

if __name__ == "__main__":
    bad = 0
    for n in sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_")]:
        t0 = time.time()
        try: globals()["t_" + n](); print(f"PASS {n} ({time.time() - t0:.0f}s)", flush=True)
        except Exception: bad += 1; print(f"FAIL {n}"); traceback.print_exc()
    sys.exit(bad > 0)
