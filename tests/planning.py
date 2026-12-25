#!/usr/bin/env python3
"""Planning: shifts, forecast, leave, swaps, leaderboards, and alerts with real calls. Needs tests/world/up.sh and mailmock.py.
Run all, or name parts: tests/planning.py leave alerts"""
import datetime as D, json, sys, time
from live import act, agent, api, call_in, ended, http_, last_id, new_call, quiet, setup, sql, state, status, wait
from providers import refused
from mail import box, clean, platform
U = str(int(time.time()))[-6:]
PK = D.timezone(D.timedelta(hours=5)); today = D.datetime.now(PK).date(); mon = today - D.timedelta(days=today.weekday()) + D.timedelta(days=70)
ID = {l.split("|")[1].split("@")[0]: int(l.split("|")[0]) for l in sql("SELECT id,email FROM users WHERE company_id=1").splitlines()}
KIND = {l.split("|")[1]: int(l.split("|")[0]) for l in sql("SELECT id,name FROM leave_kinds WHERE company_id=1").splitlines()}
def day(n): return str(mon + D.timedelta(days=n))
def at(n, h, m=0): return (D.datetime.combine(mon, D.time(0), PK) + D.timedelta(days=n, hours=h, minutes=m)).isoformat()
def no(code, who, m, p, d=None):
    c, b = api(who, m, p, d, ok=False); assert c == code, (c, code, p, b); return b["error"]["message"]
seen = [0]
def got(to, words, secs=25):
    """An email that no earlier step has taken."""
    def look():
        for i, m in enumerate(box()):
            if i >= seen[0] and i not in taken and to in m["to"] and words in m["head"]["Subject"]: taken.add(i); return m
    return wait(f"an email to {to}: {words}", look, secs)
taken = set()
def shift(who, n, a, b, **k): return api("bilal", "POST", "/r/shifts", {"user_id": ID.get(who), "starts_at": at(n, a), "ends_at": at(n, b), **k})["id"]
def owner(n): return sql(f"SELECT coalesce(user_id,0) FROM shifts WHERE id={n}")
def plan(who="bilal", n=0, days=7): return api(who, "GET", f"/planning?from={day(n)}&days={days}")
def mine(who): return api(who, "GET", f"/my-plan?from={day(0)}")
def leave(who, kind, a, b=None, ok=True, **k): return api(who, "POST", "/leaves", {"kind_id": KIND[kind], "from": day(a), "to": day(b if b is not None else a), **k}, ok=ok)
def put(**k): return api("bilal", "PUT", "/planning/setup", k)
def wipe():
    sql(f"DELETE FROM shifts WHERE company_id=1 AND starts_at>'{day(-14)}'; DELETE FROM leaves WHERE company_id=1 AND starts_at>'{day(-14)}'; DELETE FROM leaves WHERE company_id=1 AND user_id={ID['zara']} AND starts_at>now()-interval '2 days' AND starts_at<now(); DELETE FROM plan_days WHERE company_id=1 AND day>'{day(-14)}'; DELETE FROM shift_kinds WHERE name LIKE 'T-%'; DELETE FROM boards WHERE name LIKE 'T-%'; DELETE FROM alert_rules WHERE name LIKE 'T-%'")

def t_shifts():
    wipe(); clean(); platform()
    assert no(403, "ayesha", "POST", "/r/shifts", {"user_id": ID["ayesha"], "starts_at": at(0, 9), "ends_at": at(0, 17)}) and no(403, "ayesha", "POST", "/planning/suggest", {"from": day(0)}) and no(403, "ayesha", "PUT", "/planning/setup", {}) and no(403, "ayesha", "GET", "/leaves")
    s = shift("ayesha", 0, 9, 17, parts=[{"name": "Lunch", "after": 240, "minutes": 30}, {"name": "", "after": 120, "minutes": 15}])
    assert [p["name"] for p in plan()["shifts"][0]["parts"]] == ["Break", "Lunch"]
    assert "another shift" in no(409, "bilal", "POST", "/r/shifts", {"user_id": ID["ayesha"], "starts_at": at(0, 16), "ends_at": at(0, 20)}); shift("ayesha", 0, 17, 19)
    refused("ends_at", "bilal", "POST", "/r/shifts", {"user_id": ID["hamza"], "starts_at": at(0, 16), "ends_at": at(0, 15)}); refused("ends_at", "bilal", "POST", "/r/shifts", {"user_id": ID["hamza"], "starts_at": at(0, 0), "ends_at": at(1, 1)})
    refused("parts", "bilal", "PATCH", f"/r/shifts/{s}", {"parts": [{"name": "Lunch", "after": 470, "minutes": 30}]}); refused("parts", "bilal", "PATCH", f"/r/shifts/{s}", {"parts": [{"name": "A", "after": 60, "minutes": 30}, {"name": "B", "after": 80, "minutes": 5}]})
    h = shift("hamza", 1, 22, 30); assert plan(n=2, days=1)["shifts"][0]["id"] == h, "the night belongs to the next day too"
    got("ayesha@northwind.test", "New shift")
    d = shift("zara", 1, 9, 17, draft=True); o = shift(None, 2, 9, 17)
    assert {x["id"] for x in plan("ayesha")["shifts"]} >= {s, h, o} and d not in {x["id"] for x in plan("ayesha")["shifts"]} and not mine("zara")["shifts"] and o in {x["id"] for x in mine("zara")["open"]}
    api("bilal", "PATCH", f"/r/shifts/{d}", {"draft": False}); assert [x["id"] for x in mine("zara")["shifts"]] == [d]; got("zara@northwind.test", "shift")
    k = api("bilal", "POST", "/r/shift_kinds", {"name": "T-Night", "starts": "22:00", "ends": "06:00", "parts": [{"name": "Break", "after": 400, "minutes": 30}], "auto": False})["id"]
    refused("parts", "bilal", "PATCH", f"/r/shift_kinds/{k}", {"ends": "04:00", "parts": [{"name": "Break", "after": 400, "minutes": 30}]}); refused("days", "bilal", "PATCH", f"/r/shift_kinds/{k}", {"days": [8]})
    refused("goal", "bilal", "PUT", "/planning/setup", {"goal": 100}); refused("work_days", "bilal", "PUT", "/planning/setup", {"work_days": []})

def t_forecast():
    wipe(); p = plan(); n = p["need"]; assert len(n["calls"]) == 336 == len(p["have"]) and sum(n["calls"]) > 50 and n["weeks"] >= 3, n["weeks"]
    assert n["off"] is not None and 0 <= n["off"] < 100 and {q["name"] for q in n["queues"]} >= {"Sales", "Support"}
    api("bilal", "POST", "/r/plan_days", {"day": day(1), "name": "Sale", "factor": 300}); api("bilal", "POST", "/r/plan_days", {"day": day(2), "name": "Closed", "factor": 0}); m = plan()["need"]
    of = lambda x, d: sum(x["calls"][d * 48:d * 48 + 48]); assert abs(of(m, 1) / of(n, 1) - 3) < .1 and of(m, 2) == 0 and abs(of(m, 3) - of(n, 3)) < .01 and max(m["need"][48:96]) > max(n["need"][48:96])
    put(shrink=0); a = plan()["need"]; assert a["plan"] == a["need"]; put(shrink=15, grow=100); b = plan()["need"]; assert abs(of(b, 3) / of(n, 3) - 2) < .05; put(grow=0)
    q = int(sql("SELECT id FROM queues WHERE company_id=1 AND name='Sales'")); one = api("bilal", "GET", f"/planning?from={day(0)}&queue={q}"); assert [x["name"] for x in one["need"]["queues"]] == ["Sales"] and of(one["need"], 3) < of(n, 3)
    # suggested shifts are drafts, nobody works twice, nobody works while away, the most hours are kept
    leave("bilal", "Holiday", 0, 6, user_id=ID["usman"]); r = api("bilal", "POST", "/planning/suggest", {"from": day(0)}); assert r["made"] >= 8, r
    l = plan()["shifts"]; assert len(l) == r["made"] and all(x["draft"] for x in l) and not any(x["user_id"] == ID["usman"] for x in l) and not plan("ayesha")["shifts"] and not any(x["starts_at"][:10] == day(2) for x in l)
    for u in {x["user_id"] for x in l}:
        t = sorted((D.datetime.fromisoformat(x["starts_at"]), D.datetime.fromisoformat(x["ends_at"])) for x in l if x["user_id"] == u)
        assert sum((b - a).total_seconds() for a, b in t) <= 45 * 3600 and len(t) <= 5 and all(t[i + 1][0] - t[i][1] >= D.timedelta(hours=10) for i in range(len(t) - 1)), t
    full = plan(); gaps = [i for i, v in enumerate(full["need"]["plan"]) if v > full["have"][i] + .5]; print("  half hours that still miss people:", len(gaps), "of", sum(v > 0 for v in full["need"]["plan"]), r)
    again = api("bilal", "POST", "/planning/suggest", {"from": day(0)}); assert again["made"] <= 2, again
    assert api("bilal", "POST", f"/planning/publish?from={day(0)}")["n"] == len(l) + again["made"]; x = mine("ayesha")["shifts"]; assert x; got("ayesha@northwind.test", "Your plan is ready")
    c = api("bilal", "POST", "/planning/copy", {"from": day(0), "to": day(7)}); assert c["made"] == len(l) + again["made"] and c["left"] == 0; w = plan(n=7)["shifts"]; assert all(s["draft"] for s in w) and {s["starts_at"][11:] for s in w} == {s["starts_at"][11:] for s in plan()["shifts"]}
    assert api("bilal", "POST", "/planning/copy", {"from": day(0), "to": day(7)}) == {"made": 0, "left": c["made"]}, "copied twice"
    assert api("bilal", "POST", f"/planning/clear?from={day(0)}&days=14")["n"] == c["made"] and len(plan()["shifts"]) == c["made"]; no(409, "bilal", "POST", "/planning/copy", {"from": day(21), "to": day(28)})

def t_leave():
    wipe(); s = shift("ayesha", 1, 9, 17); t = shift("ayesha", 3, 9, 17); sql("UPDATE leave_kinds SET days_year=20,notice_days=7 WHERE company_id=1 AND name='Holiday'")
    r = leave("ayesha", "Holiday", 1, 2, note="Wedding"); assert r["state"] == "asked" and owner(s) == str(ID["ayesha"]); got("bilal@northwind.test", "asks for leave"); assert leave("ayesha", "Holiday", 2, 3, ok=False)[0] == 409
    a = next(x for x in api("bilal", "GET", "/leaves")["asked"] if x["id"] == r["id"]); assert a["shifts"] == 1 and a["days"] == 2 and a["note"] == "Wedding"
    assert not plan("hamza")["leaves"] and plan("bilal")["leaves"], "colleagues see a question that nobody answered"
    no(403, "ayesha", "POST", f"/leaves/{r['id']}/answer", {"ok": True}); no(404, "hamza", "POST", f"/leaves/{r['id']}/cancel")
    b = api("bilal", "POST", f"/leaves/{r['id']}/answer", {"ok": True}); assert b == {"state": "approved", "open": 1} and owner(s) == "0" and owner(t) == str(ID["ayesha"]); got("ayesha@northwind.test", "is approved"); no(409, "bilal", "POST", f"/leaves/{r['id']}/answer", {"ok": False})
    assert "on leave" in no(409, "bilal", "POST", "/r/shifts", {"user_id": ID["ayesha"], "starts_at": at(2, 9), "ends_at": at(2, 17)})
    # the days of the year, the notice, and weekends that do not count
    c, e = leave("ayesha", "Holiday", 7, 34, ok=False); assert c == 400 and "left" in e["error"]["message"], e; x = leave("ayesha", "Holiday", 7, 13); assert next(q for q in mine("ayesha")["leaves"] if q["id"] == x["id"])["days"] == 5
    soon = (today + D.timedelta(days=2)).isoformat(); c, e = api("ayesha", "POST", "/leaves", {"kind_id": KIND["Holiday"], "from": soon, "to": soon}, ok=False); assert c == 400 and "7 days" in e["error"]["message"], e
    api("bilal", "POST", f"/leaves/{x['id']}/answer", {"ok": False, "text": "The sale is that week"}); m = got("ayesha@northwind.test", "is denied"); assert "The sale is that week" in m["text"]
    # sick: no question, the shift is free, colleagues only read "away"
    k = leave("ayesha", "Sick", 3); assert k == {"id": k["id"], "state": "approved", "open": 1}; assert {l["name"] for l in plan("hamza")["leaves"]} == {"Holiday", "Away"} and "Sick" in {l["name"] for l in plan("bilal")["leaves"]}; got("bilal@northwind.test", "is away")
    h = api("ayesha", "POST", "/leaves", {"kind_id": KIND["Unpaid leave"], "whole": False, "from": at(8, 9), "to": at(8, 13)}); assert next(q for q in mine("ayesha")["leaves"] if q["id"] == h["id"])["days"] == .5
    api("ayesha", "POST", f"/leaves/{h['id']}/cancel"); no(409, "bilal", "POST", f"/leaves/{h['id']}/answer", {"ok": True}); no(403, "ayesha", "POST", "/leaves", {"user_id": ID["hamza"], "kind_id": KIND["Sick"], "from": day(3)})
    # who decides about the planner: somebody else
    o = leave("bilal", "Holiday", 9); assert o["state"] == "approved"; sql(f"UPDATE leaves SET state='asked' WHERE id={o['id']}"); assert "Somebody else" in no(403, "bilal", "POST", f"/leaves/{o['id']}/answer", {"ok": True}); api("admin", "POST", f"/leaves/{o['id']}/answer", {"ok": True})
    # away people get no leads and no tickets, cannot be booked, and it is in their calendar
    v = D.datetime.now(PK); n = api("bilal", "POST", "/leaves", {"user_id": ID["zara"], "kind_id": KIND["Sick"], "from": str(today)})["id"]
    tm = api("admin", "POST", "/r/ticket_teams", {"name": "T-" + U, "people": [ID["zara"], ID["hamza"]], "how": "turns"})["id"]
    ids = [api("admin", "POST", "/r/tickets", {"subject": f"T-{U} {i}", "team_id": tm})["id"] for i in range(3)]; time.sleep(1)
    got_ = sql(f"SELECT string_agg(DISTINCT coalesce(assignee_id,0)::text,',') FROM tickets WHERE id IN ({','.join(map(str, ids))})"); assert got_ == str(ID["hamza"]), got_; sql(f"DELETE FROM tickets WHERE subject LIKE 'T-{U}%'; DELETE FROM ticket_teams WHERE id={tm}")
    f = api("zara", "GET", f"/calendar?from={today}T00:00:00Z&to={today + D.timedelta(days=1)}T00:00:00Z"); assert any(l["id"] == n and l["title"] == "Sick" for l in f["leaves"]), f.keys(); api("bilal", "POST", f"/leaves/{n}/cancel")

def t_swaps():
    wipe(); put(swap_check=True); a = shift("ayesha", 0, 9, 17); h = shift("hamza", 0, 16, 20); z = shift("zara", 1, 9, 17)
    no(404, "hamza", "POST", f"/shifts/{a}/offer", {}); api("ayesha", "POST", f"/shifts/{a}/offer", {"note": "Dentist"}); no(409, "ayesha", "POST", f"/shifts/{a}/offer", {})
    assert not any(o["shift_id"] == a for o in mine("hamza")["offers"]), "hamza works at that time"; w = next(o for o in mine("zara")["offers"] if o["shift_id"] == a); no(409, "hamza", "POST", f"/swaps/{w['id']}/accept"); no(403, "ayesha", "POST", f"/swaps/{w['id']}/accept")
    assert api("zara", "POST", f"/swaps/{w['id']}/accept") == {"state": "taken"} and owner(a) == str(ID["ayesha"]); got("bilal@northwind.test", "wants to take a shift"); no(403, "zara", "POST", f"/swaps/{w['id']}/answer", {"ok": True})
    assert any(x["id"] == w["id"] and x["taker_name"] == "Zara Hussain" for x in api("bilal", "GET", "/swaps")["rows"]); api("bilal", "POST", f"/swaps/{w['id']}/answer", {"ok": True}); assert owner(a) == str(ID["zara"]); got("ayesha@northwind.test", "goes to a colleague"); no(409, "bilal", "POST", f"/swaps/{w['id']}/answer", {"ok": True})
    # one shift for another, with a person: zara gives a (Monday) for the one of hamza
    refused("back_id", "zara", "POST", f"/shifts/{a}/offer", {"back_id": z}); h2 = shift("hamza", 2, 9, 17); api("zara", "POST", f"/shifts/{z}/offer", {"back_id": h2}); assert not any(o["shift_id"] == z for o in mine("ayesha")["offers"]); w = next(o for o in mine("hamza")["offers"] if o["shift_id"] == z); assert w["back_starts"]
    put(swap_check=False); assert api("hamza", "POST", f"/swaps/{w['id']}/accept") == {"state": "done"} and (owner(z), owner(h2)) == (str(ID["hamza"]), str(ID["zara"]))
    # a free shift: two want it, one gets it. Saying no leaves it to others.
    o = shift(None, 4, 9, 17); put(swap_check=True); assert api("ayesha", "POST", f"/shifts/{o}/take") == {"state": "taken"}; no(409, "zara", "POST", f"/shifts/{o}/take"); w = next(x for x in mine("ayesha")["mine"] if x["shift_id"] == o)
    api("bilal", "POST", f"/swaps/{w['id']}/answer", {"ok": False, "text": "Too many hours"}); assert owner(o) == "0"; got("ayesha@northwind.test", "stays as it was"); put(swap_check=False); assert api("zara", "POST", f"/shifts/{o}/take") == {"state": "done"} and owner(o) == str(ID["zara"])
    api("zara", "POST", f"/shifts/{o}/offer", {"to_user": ID["ayesha"]}); w = next(x for x in mine("ayesha")["offers"] if x["shift_id"] == o); no(403, "hamza", "POST", f"/swaps/{w['id']}/accept"); api("ayesha", "POST", f"/swaps/{w['id']}/cancel"); assert owner(o) == str(ID["zara"]) and not any(x["shift_id"] == o for x in mine("ayesha")["offers"]); put(swap_check=True)
    # leave closes an offer
    api("zara", "POST", f"/shifts/{o}/offer", {}); leave("zara", "Sick", 4); assert sql(f"SELECT count(*) FROM shift_swaps WHERE shift_id={o} AND state IN ('open','taken')") == "0" and owner(o) == "0"

def t_remind():
    wipe(); put(remind_min=30); n = D.datetime.now(PK) + D.timedelta(minutes=20); s = api("bilal", "POST", "/r/shifts", {"user_id": ID["mariam"], "starts_at": n.isoformat(), "ends_at": (n + D.timedelta(hours=1)).isoformat()}, ok=False)
    if s[0] == 409: print("  mariam works now, moved the test to a free time"); sql(f"DELETE FROM shifts WHERE user_id={ID['mariam']} AND starts_at>now()-interval '12 hours' AND starts_at<now()+interval '3 hours'"); s = api("bilal", "POST", "/r/shifts", {"user_id": ID["mariam"], "starts_at": n.isoformat(), "ends_at": (n + D.timedelta(hours=1)).isoformat()}, ok=False)
    assert s[0] == 200, s; got("mariam@northwind.test", "Your shift: ", 30); sql(f"DELETE FROM shifts WHERE id={s[1]['id']}")
    u = api("ayesha", "GET", "/calendar/feed", ok=False)
    r = api("bilal", "GET", f"/reports/attendance?from={today - D.timedelta(days=14)}&to={today}"); x = next(q for q in r["rows"] if q["name"] == "Ayesha Khan"); assert x["shifts"] >= 1 and x["missed"] + x["late"] <= x["shifts"], x; print("  ", {k: x[k] for k in ("planned", "shifts", "late", "missed", "leave_days")})

def t_boards():
    wipe(); P = [{"what": "tickets_solved", "points": 3}, {"what": "tasks_done", "points": -1}]
    refused("points", "admin", "POST", "/r/boards", {"name": "T-x", "points": []}); refused("points", "admin", "POST", "/r/boards", {"name": "T-x", "points": [{"what": "secrets", "points": 1}]}); refused("points", "admin", "POST", "/r/boards", {"name": "T-x", "points": [P[0], P[0]]}); refused("starts_on", "admin", "POST", "/r/boards", {"name": "T-x", "period": "dates", "points": P})
    no(403, "ayesha", "POST", "/r/boards", {"name": "T-x", "points": P}); b = api("admin", "POST", "/r/boards", {"name": "T-" + U, "period": "day", "points": P, "people": [ID["ayesha"], ID["hamza"], ID["zara"], ID["usman"]], "goal": 10})["id"]
    look = lambda who="admin": next((x for x in api(who, "GET", "/boards")["rows"] if x["id"] == b), None); before = {r["name"]: r["points"] for r in look()["rows"]}
    t = [api("admin", "POST", "/r/tickets", {"subject": f"T-{U}", "assignee_id": ID[u]})["id"] for u in ("hamza", "hamza", "zara")]
    for x in t: api("admin", "PATCH", f"/r/tickets/{x}", {"status": "resolved"})
    after = {r["name"]: r["points"] for r in look()["rows"]}; assert after["Hamza Tariq"] - before["Hamza Tariq"] == 6 and after["Zara Hussain"] - before["Zara Hussain"] == 3, (before, after)
    rows = look()["rows"]; assert [r["rank"] for r in rows] == [1 + sum(q["points"] > r["points"] for q in rows) for r in rows] and look()["total"] == round(sum(r["points"] for r in rows), 1)
    api("admin", "PATCH", f"/r/boards/{b}", {"show": "own"}); assert [r["name"] for r in look("ayesha")["rows"]] == ["Ayesha Khan"] and len(look()["rows"]) == 4 and look("mariam") is None
    api("admin", "PATCH", f"/r/boards/{b}", {"show": "top"}); l = look("ayesha")["rows"]; assert all(r["rank"] <= 3 or r["name"] == "Ayesha Khan" for r in l) and l; sql(f"DELETE FROM tickets WHERE subject='T-{U}'")

def rule(what, most, **k): return api("admin", "POST", "/r/alert_rules", {"name": f"T-{what}-{U}", "what": what, "most": most, **k})["id"]
def alerts(n, open=True): return [x for x in json.loads(sql(f"SELECT coalesce(json_agg(a ORDER BY id),'[]') FROM alerts a WHERE rule_id={n}")) if (x["ended_at"] is None) == open]
def t_alerts():
    wipe(); setup(); sql("UPDATE alert_rules SET active=false WHERE company_id=1"); clean(); platform()
    busy = sql(f"UPDATE shifts SET user_id=NULL WHERE company_id=1 AND user_id={ID['ayesha']} AND starts_at<now()+interval '2 hours' AND ends_at>now()-interval '1 hour' RETURNING id").split("\n"); busy = [x for x in busy if x.isdigit()]
    try:
        refused("what", "admin", "POST", "/r/alert_rules", {"name": "T-x", "what": "moon"}); refused("most", "admin", "POST", "/r/alert_rules", {"name": "T-x", "what": "in_time", "most": 120}); no(403, "ayesha", "GET", "/alerts")
        for u in ("bilal", "ayesha", "hamza"): state(u, "offline")
        w = rule("waiting", 0, tell=[ID["bilal"]], email=True); lw = rule("wait", 8); hold = rule("waiting", 0, hold_seconds=600); br = rule("break", 1); rd = rule("ready", 1, queues=[int(sql("SELECT id FROM queues WHERE company_id=1 AND name='Sales'"))]); cl = rule("call", 1)
        off = api("admin", "POST", "/r/schedules", {"name": "T-" + U, "weekly": {}})["id"]; sh = rule("waiting", 0, schedule_id=off)
        a = last_id(); call_in("922135550100", "press1", "923005559902"); n = new_call(a); status(n, "queued", 40)
        x = wait("the alert", lambda: alerts(w), 15)[0]; assert x["text"] == "Sales: 1 caller waits" and x["value"] == 1, x; m = got("bilal@northwind.test", f"T-waiting-{U}"); assert "1 caller waits" in m["text"]
        assert wait("nobody is ready", lambda: alerts(rd), 10)[0]["text"] == "Sales: nobody takes calls"; y = wait("the long wait", lambda: alerts(lw), 20)[0]; assert "more than 8 seconds" in y["text"]
        l = api("bilal", "GET", "/alerts")["open"]; assert {x["id"], y["id"]} <= {q["id"] for q in l}; api("bilal", "POST", f"/alerts/{x['id']}/seen"); no(409, "admin", "POST", f"/alerts/{x['id']}/seen"); assert next(q for q in api("admin", "GET", "/alerts")["open"] if q["id"] == x["id"])["seen"] == "Bilal Ahmed"
        assert not alerts(hold) and not alerts(sh), "not long enough, and closed"
        state("bilal", "available"); status(n, "talking"); wait("the alerts to end", lambda: not alerts(w) and not alerts(lw) and not alerts(rd), 15); assert len(alerts(w, False)) == 1
        sql(f"UPDATE calls SET connected_at=now()-interval '3 minutes' WHERE id={n}"); assert "Bilal Ahmed is in the same call" in wait("the long call", lambda: alerts(cl), 12)[0]["text"]; act("bilal", n, "hangup"); ended(n); wait("it to end", lambda: not alerts(cl), 12); api("bilal", "POST", f"/calls/{n}/wrapup", {"done": True}, ok=False)
        # a break: the limit is one minute. A rule that changes starts anew.
        state("hamza", "break", "Lunch"); z = wait("the break", lambda: alerts(br), 75)[0]; assert z["text"].startswith("Hamza Tariq is away (Lunch) since"), z; api("admin", "PATCH", f"/r/alert_rules/{br}", {"most": 50}); assert not alerts(br); time.sleep(6); assert not alerts(br)
        # late for the shift
        sql(f"DELETE FROM agent_state_log WHERE user_id={ID['ayesha']} AND state<>'offline' AND ended_at>now()-interval '15 minutes'")  # another suite may have signed her in just before
        aw = rule("away", 0); s = api("bilal", "POST", "/r/shifts", {"user_id": ID["ayesha"], "starts_at": (D.datetime.now(PK) - D.timedelta(minutes=10)).isoformat(), "ends_at": (D.datetime.now(PK) + D.timedelta(hours=1)).isoformat()}, ok=False)
        assert "Ayesha Khan" in wait("late", lambda: alerts(aw), 12)[0]["text"]; assert any(r["user_id"] == ID["ayesha"] and r["state"] == "offline" and not r["came"] for r in api("bilal", "GET", "/planning/now")["rows"]), s; state("ayesha", "available"); wait("she came", lambda: not any("Ayesha" in q["text"] for q in alerts(aw)), 12)
        # chats and the phone system
        ch = rule("chats", 1); ph = rule("phone", 0); sql("INSERT INTO health_events(company_id,key,area,level,title,detail) VALUES(1,'test-line','lines','bad','The line Karachi is down','')"); wait("chats", lambda: alerts(ch), 12); assert any(q["text"] == "The line Karachi is down" for q in wait("phone", lambda: alerts(ph), 12))
        r = api("admin", "GET", f"/r/alert_rules/{w}"); assert r["month"] == 1
    finally:
        sql(f"DELETE FROM health_events WHERE key='test-line'; UPDATE alert_rules SET active=name NOT LIKE 'T-%' WHERE company_id=1; DELETE FROM alert_rules WHERE name LIKE 'T-%'; DELETE FROM schedules WHERE name='T-{U}'; DELETE FROM shifts WHERE company_id=1 AND user_id={ID['ayesha']} AND kind_id IS NULL"); [sql(f"UPDATE shifts SET user_id={ID['ayesha']} WHERE id={x}") for x in busy]; quiet(); clean()

if __name__ == "__main__":
    if sql("SELECT count(*) FROM mail_accounts") == "0": platform()  # another suite may have removed the mail server
    seen[0] = len(box()); sql("UPDATE roles SET permissions=array_append(permissions,'users.view') WHERE company_id=1 AND name='Agent' AND NOT 'users.view'=ANY(permissions)"); time.sleep(6)  # the server keeps what a person may do for a short time
    parts = sys.argv[1:] or [k[2:] for k in globals() if k.startswith("t_") and k != "t_alerts"] + ["alerts"]; bad = 0
    for p in parts:
        t = time.time()
        try: globals()["t_" + p](); print("PASS", p, f"{time.time() - t:.0f}s", flush=True)
        except Exception as e: bad += 1; import traceback; tb = traceback.extract_tb(e.__traceback__); print("FAIL", p, type(e).__name__, str(e)[:500], "|", next((f"line {q.lineno}: {q.line[:1000]}" for q in reversed(tb) if q.filename.endswith("planning.py")), ""), flush=True)
    clean(); wipe(); sql("UPDATE roles SET permissions=array_remove(permissions,'users.view') WHERE company_id=1 AND name='Agent'")
    sys.exit(bool(bad))
