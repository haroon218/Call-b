#!/usr/bin/env python3
"""The time clock: coming and going, breaks, corrections, weeks, overtime, the phone, forgotten clocks, API and files.
Needs tests/world/up.sh and mailmock.py. Run all, or name parts: tests/clock.py press weeks"""
import csv, datetime as D, io, json, sys, time, traceback
from live import agent, api, http_, quiet, setup, sql, state, wait
from points import Own
import mail
from providers import refused
PK = D.timezone(D.timedelta(hours=5)); X = str(int(time.time()))[-6:]
ID = {l.split("|")[1].split("@")[0]: int(l.split("|")[0]) for l in sql("SELECT id,email FROM users WHERE company_id=1").splitlines()}
BR = {l.split("|")[1]: int(l.split("|")[0]) for l in sql("SELECT id,name FROM break_reasons WHERE company_id=1").splitlines()}
today = D.datetime.now(PK).date(); mon = today - D.timedelta(days=today.weekday())
BASE = dict(active=True, phone_on=False, phone_gap=15, link_phone=True, must=False, office_only=False, early_min=0, remind_min=0, max_hours=14, fix_days=14, first_day=1, round=0, round_how="near", rest_after=0, rest=0, day_min=480, double_min=0, week_min=2400, day_rate=150, double_rate=200, week_rate=150, night_from=1320, night_to=360, night_extra=0, free_extra=0, tell_over=True)
def at(day, h, m=0): return (D.datetime.combine(day, D.time(0), PK) + D.timedelta(hours=h, minutes=m)).isoformat()
def rules(who="admin", **k): return api(who, "PUT", "/clock/setup", {**BASE, **k})
def no(code, who, m, p, d=None):
    c, b = api(who, m, p, d, ok=False); assert c == code, (c, code, m, p, b); return b["error"]["message"]
def do(who, what, ok=True, **k): return api(who, "POST", "/clock", {"do": what, **k}, ok=ok)
def clean():
    sql("DELETE FROM clock_entries WHERE company_id=1; DELETE FROM clock_asks WHERE company_id=1; DELETE FROM clock_weeks WHERE company_id=1; DELETE FROM clock_people WHERE company_id=1; DELETE FROM shifts WHERE company_id=1; DELETE FROM plan_days WHERE company_id=1; DELETE FROM leaves WHERE company_id=1")
    rules()
def add(who, day, a, b, breaks=(), by="bilal", **k): return api(by, "POST", "/clock/entries", {"user_id": ID[who], "starts_at": at(day, a), "ends_at": at(day, b), "breaks": [{"starts_at": at(day, x), "ends_at": at(day, y), "name": n, "paid": p} for x, y, n, p in breaks], **k})["id"]
def sheet(who, day=mon, by="bilal"): return next(r for r in api(by, "GET", f"/clock/sheets?day={day}")["rows"] if r["user_id"] == ID[who])
def week(who, day=mon, by=None): return api(by or who, "GET", f"/clock/week?day={day}" + (f"&user={ID[who]}" if by else ""))
def got(to, words, secs=25): return wait(f"an email to {to}: {words}", lambda: next((m for m in reversed(mail.box()) if to in m["to"] and words in m["head"]["Subject"].replace("\n", "")), None), secs)
PAGES = {"my-hours", "who-is-here", "time-sheets", "time-fixes", "time-people", "time-setup", "r-hours"}
def pages(who): return {m["key"] for m in api(who, "GET", "/me")["menu"]} & PAGES
last = mon - D.timedelta(days=7); tue, wed = last + D.timedelta(days=1), last + D.timedelta(days=2)

def t_setup():
    clean(); time.sleep(5.2); assert pages("admin") == PAGES and pages("ayesha") == {"my-hours"} and pages("bilal") == PAGES - {"time-people", "time-setup"}, (pages("admin"), pages("bilal"), pages("ayesha"))
    for m, p in (("GET", "/clock/setup"), ("PUT", "/clock/setup"), ("GET", "/clock/people"), ("PUT", f"/clock/people/{ID['hamza']}")): no(403, "bilal", m, p, {}); no(403, "ayesha", m, p, {})
    for m, p in (("GET", "/clock/now"), ("GET", "/clock/sheets"), ("GET", "/clock/asks"), ("POST", "/clock/asks/1/answer"), ("POST", f"/clock/people/{ID['hamza']}/press"), ("POST", f"/clock/weeks/{last}/approve"), ("POST", "/clock/entries"), ("PUT", "/clock/entries/1"), ("DELETE", "/clock/entries/1"), ("GET", f"/clock/file?from={last}&to={mon}"), ("GET", f"/clock/week?user={ID['hamza']}"), ("GET", "/reports/hours")): no(403, "ayesha", m, p, {} if m != "GET" else None)
    for f, v in (("phone_gap", 0), ("early_min", 999), ("max_hours", 2), ("round", 7), ("round_how", "x"), ("double_min", 400), ("rest", 30), ("day_rate", 50), ("night_from", 1440), ("first_day", 8), ("free_extra", 301)): refused(f, "admin", "PUT", "/clock/setup", {**BASE, f: v})
    refused("office_only", "admin", "PUT", "/clock/setup", {**BASE, "office_only": True})
    rules(active=False); assert api("ayesha", "GET", "/clock") == {"on": False} and "does not use" in no(409, "ayesha", "POST", "/clock", {"do": "in"}) and "does not use" in no(409, "bilal", "GET", "/clock/sheets")
    assert not api("ayesha", "GET", "/me")["clock"] and pages("ayesha") == set() and pages("admin") == {"time-setup"}, pages("admin")
    rules(); assert api("ayesha", "GET", "/me")["clock"]

def t_press():
    clean(); d = api("ayesha", "GET", "/clock"); assert d["on"] and d["clocks"] and not d["entry"] and {r["name"] for r in d["reasons"]} >= {"Lunch", "Short break"}
    for w in ("out", "break", "back"): assert "not clocked in" in no(409, "ayesha", "POST", "/clock", {"do": w})
    no(400, "ayesha", "POST", "/clock", {"do": "sleep"}); d = do("ayesha", "in"); assert d["entry"]["came"] == "button" and not d["entry"]["rest"]; assert "already" in no(409, "ayesha", "POST", "/clock", {"do": "in"})
    assert "not on a break" in no(409, "ayesha", "POST", "/clock", {"do": "back"}); refused("reason_id", "ayesha", "POST", "/clock", {"do": "break", "reason_id": 999999})
    d = do("ayesha", "break", reason_id=BR["Lunch"]); assert d["entry"]["rest"]["name"] == "Lunch" and not d["entry"]["rest"]["paid"]; assert "already" in no(409, "ayesha", "POST", "/clock", {"do": "break"})
    n = {r["id"]: r for r in api("bilal", "GET", "/clock/now")["rows"]}; assert n[ID["ayesha"]]["state"] == "break" and n[ID["ayesha"]]["rest"] == "Lunch" and n[ID["hamza"]]["state"] == "away"
    time.sleep(1.2); d = do("ayesha", "back"); assert not d["entry"]["rest"] and d["entry"]["rested"] >= 1; do("ayesha", "break", reason_id=BR["Short break"]); do("ayesha", "out", note="done"); assert sql(f"SELECT count(*) FROM clock_breaks WHERE user_id={ID['ayesha']} AND ends_at IS NOT NULL") == "2"
    assert sql(f"SELECT went||' '||note||' '||(ip<>'') FROM clock_entries WHERE user_id={ID['ayesha']}") == "button done true"
    # ten presses at once make one line
    from concurrent.futures import ThreadPoolExecutor
    with ThreadPoolExecutor(10) as x: r = [c for c, _ in x.map(lambda _: do("hamza", "in", ok=False), range(10))]; assert sorted(r) == [200] + [409] * 9, r
    assert sql(f"SELECT count(*) FROM clock_entries WHERE user_id={ID['hamza']}") == "1", r
    # a supervisor helps, but not with the own clock
    api("bilal", "POST", f"/clock/people/{ID['hamza']}/press", {"do": "out"}); assert "own clock" in no(409, "bilal", "POST", f"/clock/people/{ID['bilal']}/press", {"do": "in"}); no(404, "bilal", "POST", "/clock/people/999999/press", {"do": "in"})
    # not before the shift, and only for those whose hours count
    rules(early_min=10); now = D.datetime.now(PK); s = api("bilal", "POST", "/r/shifts", {"user_id": ID["zara"], "starts_at": (now + D.timedelta(hours=1)).isoformat(), "ends_at": (now + D.timedelta(hours=5)).isoformat()})["id"]
    assert "You can clock in from" in no(409, "zara", "POST", "/clock", {"do": "in"}); assert next(r for r in api("bilal", "GET", "/clock/now")["rows"] if r["id"] == ID["zara"])["state"] == "soon"
    sql(f"UPDATE shifts SET starts_at=now()+interval '5 minutes' WHERE id={s}"); do("zara", "in"); do("zara", "out")
    api("admin", "PUT", f"/clock/people/{ID['usman']}", {"clocks": False, "week_min": None, "hour_pay": 0, "number": ""}); assert "not counted" in no(409, "usman", "POST", "/clock", {"do": "in"}) and not api("usman", "GET", "/clock")["clocks"]
    time.sleep(5.2); assert "my-hours" not in pages("usman") and "do not have to clock in" in no(409, "usman", "GET", "/clock/week"), "nobody has a page about hours that they never have"
    assert ID["usman"] not in {r["id"] for r in api("bilal", "GET", "/clock/now")["rows"]}

def t_edit():
    clean(); e = add("ayesha", tue, 9, 17, [(12, 13, "Lunch", False)]); s = sheet("ayesha", last); assert s["sum"]["paid"] == 420 and s["sum"]["rest"] == 60 and s["days"][0]["day"] == str(tue), s
    new = lambda **k: {"user_id": ID["ayesha"], "starts_at": at(tue, 18), "ends_at": at(tue, 19), "breaks": [], **k}
    refused("starts_at", "bilal", "POST", "/clock/entries", new(starts_at=at(tue, 16))); refused("ends_at", "bilal", "POST", "/clock/entries", new(ends_at=at(tue, 17))); refused("ends_at", "bilal", "POST", "/clock/entries", new(starts_at=at(tue, -30)))
    refused("ends_at", "bilal", "POST", "/clock/entries", new(starts_at=at(today + D.timedelta(days=1), 9), ends_at=at(today + D.timedelta(days=1), 10))); refused("user_id", "bilal", "POST", "/clock/entries", new(user_id=999999))
    b = lambda x, y: {"starts_at": at(tue, x), "ends_at": at(tue, y), "name": "Lunch"}
    for l in ([b(17, 18.5)], [b(18, 18)], [{**b(18, 19), "ends_at": at(tue, 19, 30)}], [{**b(18, 19), "ends_at": at(tue, 18, 40)}, {**b(18, 19), "starts_at": at(tue, 18, 20)}]): refused("breaks", "bilal", "POST", "/clock/entries", new(breaks=l))
    api("bilal", "PUT", f"/clock/entries/{e}", {"starts_at": at(tue, 8), "ends_at": at(tue, 17), "breaks": [], "note": "door was locked"}); l = week("ayesha", last)["entries"][0]; assert l["changed_by"] == "Bilal Ahmed" or l["changed_by"], l; assert l["note"] == "door was locked" and not l["breaks"] and sheet("ayesha", last)["sum"]["paid"] == 540
    # nobody changes the own hours while somebody else can do it
    assert "Somebody else" in no(409, "bilal", "POST", "/clock/entries", {"user_id": ID["bilal"], "starts_at": at(tue, 9), "ends_at": at(tue, 17)}); api("admin", "POST", "/clock/entries", {"user_id": ID["bilal"], "starts_at": at(tue, 9), "ends_at": at(tue, 17)})
    assert int(sql(f"SELECT count(*) FROM audit_logs WHERE entity='clock_entries' AND entity_id='{e}'")) == 2; api("bilal", "DELETE", f"/clock/entries/{e}"); no(404, "bilal", "DELETE", f"/clock/entries/{e}"); assert not week("ayesha", last)["entries"]
    # another company sees nothing of it
    with Own("crm") as c: n = add("ayesha", tue, 9, 10); assert c.do("DELETE", f"/clock/entries/{n}", ok=False)[0] == 409; c.do("PUT", "/clock/setup", BASE); assert c.do("DELETE", f"/clock/entries/{n}", ok=False)[0] == 404 and c.do("GET", f"/clock/week?user={ID['ayesha']}", ok=False)[0] == 404 and ID["ayesha"] not in {r["user_id"] for r in c.do("GET", f"/clock/sheets?day={last}")["rows"]}

def t_asks():
    clean(); mail.clean(); mail.platform(); y = today - D.timedelta(days=1); e = add("ayesha", y, 9, 17); a = {"entry_id": e, "starts_at": at(y, 9), "ends_at": at(y, 18), "breaks": [{"starts_at": at(y, 13), "ends_at": at(y, 13, 30), "name": "Lunch"}]}
    refused("note", "ayesha", "POST", "/clock/asks", a); one = api("ayesha", "POST", "/clock/asks", {**a, "note": "stayed longer"})["id"]; got("bilal@northwind.test", "asks for a correction"); two = api("ayesha", "POST", "/clock/asks", {**a, "note": "stayed until six"})["id"]
    l = api("bilal", "GET", "/clock/asks")["asked"]; assert [x["id"] for x in l] == [two] and l[0]["was"]["ends_at"] and l[0]["person"] and sheet("ayesha", y)["asks"] == 1, "the newer one takes the place"
    no(404, "hamza", "POST", "/clock/asks", {**a, "note": "not mine"}); assert "already" in no(409, "bilal", "POST", f"/clock/asks/{one}/answer", {"ok": True}); no(409, "hamza", "POST", f"/clock/asks/{two}/cancel")
    api("bilal", "POST", f"/clock/asks/{two}/answer", {"ok": True, "text": "Thank you"}); s = week("ayesha", y); assert s["entries"][0]["breaks"][0]["name"] == "Lunch" and s["sheet"]["sum"]["paid"] == 510, s["sheet"]; got("ayesha@northwind.test", "accepted"); assert "already" in no(409, "bilal", "POST", f"/clock/asks/{two}/answer", {"ok": False})
    n = api("ayesha", "POST", "/clock/asks", {"starts_at": at(y, 19), "ends_at": at(y, 20), "note": "second part"})["id"]; api("bilal", "POST", f"/clock/asks/{n}/answer", {"ok": False, "text": "Not agreed"}); got("ayesha@northwind.test", "refused"); assert week("ayesha", y)["asks"][0]["answer"] == "Not agreed" and len(week("ayesha", y)["entries"]) == 1
    n = api("ayesha", "POST", "/clock/asks", {"starts_at": at(y, 19), "ends_at": at(y, 20), "note": "again"})["id"]; api("ayesha", "POST", f"/clock/asks/{n}/cancel"); assert not api("bilal", "GET", "/clock/asks")["asked"]
    n = api("ayesha", "POST", "/clock/asks", {"entry_id": e, "remove": True, "note": "was not here"})["id"]; api("bilal", "POST", f"/clock/asks/{n}/answer", {"ok": True}); assert not week("ayesha", y)["entries"]
    refused("starts_at", "ayesha", "POST", "/clock/asks", {"starts_at": at(today - D.timedelta(days=20), 9), "ends_at": at(today - D.timedelta(days=20), 10), "note": "long ago"}); rules(fix_days=0); assert "planner" in no(409, "ayesha", "POST", "/clock/asks", {**a, "entry_id": 0, "note": "x"}); mail.clean()

def t_weeks():
    clean(); api("admin", "PUT", f"/clock/people/{ID['ayesha']}", {"clocks": True, "week_min": None, "hour_pay": 100, "number": "E-7"}); rules(night_extra=25, free_extra=100)
    for i in range(5): add("ayesha", last + D.timedelta(days=i), 9, 19 if i == 0 else 17)
    add("ayesha", last + D.timedelta(days=5), 20, 24)  # over the week, two hours of it at night
    s = sheet("ayesha", last, "admin"); m = s["sum"]; assert (m["paid"], m["normal"], m["over"], m["week"], m["night"]) == (2760, 2400, 120, 240, 120), m; assert s["pay"] == 40 * 100 + 2 * 150 + 4 * 150 + 2 * 25, s["pay"]; assert sheet("ayesha", last)["pay"] == 0, "supervisors do not see what people earn"
    api("admin", "POST", "/r/plan_days", {"day": str(tue), "name": "Eid", "holiday": True, "factor": 100}); m = sheet("ayesha", last, "admin"); assert m["sum"]["free"] == 480 and m["pay"] == 4950 + 800, m
    api("admin", "PUT", f"/clock/people/{ID['ayesha']}", {"clocks": True, "week_min": 1800, "hour_pay": 100, "number": "E-7"}); m = sheet("ayesha", last)["sum"]; assert m["normal"] == 1800 and m["week"] == 840, m
    rules(day_min=480, double_min=540, rest_after=360, rest=30, week_min=0); m = sheet("ayesha", last)["sum"]; assert m["taken"] == 150 and m["over"] == 60 and m["double"] == 30 and m["week"] == 0, m
    rules(round=15, round_how="company"); e = add("hamza", tue, 9, 17); api("bilal", "PUT", f"/clock/entries/{e}", {"starts_at": at(tue, 9, 4), "ends_at": at(tue, 17, 11)}); assert sheet("hamza", last)["sum"]["paid"] == 465; rules(round=15, round_how="person"); assert sheet("hamza", last)["sum"]["paid"] == 495; rules()
    # the person agrees, the supervisor approves, and then nothing moves anymore
    assert "not over" in no(409, "ayesha", "POST", f"/clock/weeks/{mon}/send") and "not over" in no(409, "bilal", "POST", f"/clock/weeks/{mon}/approve", {"users": [ID["ayesha"]]}); api("ayesha", "POST", f"/clock/weeks/{last}/send"); assert sheet("ayesha", last)["state"] == "sent"
    add("bilal", tue, 9, 10, by="admin"); sql(f"INSERT INTO clock_entries(company_id,user_id,starts_at,ends_at,forgotten) VALUES(1,{ID['zara']},'{at(tue, 9)}','{at(tue, 17)}',true)"); r = api("bilal", "POST", f"/clock/weeks/{last}/approve", {"users": [ID["ayesha"], ID["hamza"], ID["zara"], ID["bilal"]]}); assert r["done"] == 2 and {x["user_id"] for x in r["left"]} == {ID["zara"], ID["bilal"]}, r
    w = week("ayesha", last); assert w["sheet"]["state"] == "approved" and w["sheet"]["by"]; e = w["entries"][0]["id"]; assert all("approved" in no(409, *x) for x in (("bilal", "DELETE", f"/clock/entries/{e}"), ("bilal", "POST", "/clock/entries", {"user_id": ID["ayesha"], "starts_at": at(wed, 18), "ends_at": at(wed, 19)}), ("ayesha", "POST", "/clock/asks", {"starts_at": at(last + D.timedelta(days=6), 9), "ends_at": at(last + D.timedelta(days=6), 10), "note": "x"}))); no(409, "ayesha", "POST", f"/clock/weeks/{last}/send")
    # report and files
    r = api("bilal", "GET", f"/reports/hours?range=custom&from={last}&to={mon - D.timedelta(days=1)}"); x = next(x for x in r["rows"] if x["id"] == ID["ayesha"]); assert x["paid"] == 2760 and x["weeks_open"] == 0 and not r["money"] and x["pay"] == 0 and sum(p["normal"] + p["over"] for p in r["series"]) == r["totals"]["paid"], (x, r["totals"], r["series"]); assert api("admin", "GET", f"/reports/hours?range=custom&from={last}&to={mon - D.timedelta(days=1)}")["totals"]["pay"] > 0
    f = lambda who, more="": list(csv.DictReader(io.StringIO(file(who, f"/clock/file?from={last}&to={mon - D.timedelta(days=1)}{more}")))); a = next(l for l in f("admin") if l["number"] == "E-7"); assert (a["hours"], a["days"], a["approved"], a["night"], a["overtime_week"]) == ("46.00", "6", "yes", "2.00", "14.00") and float(a["pay"]) > 4000, a; assert "pay" not in f("bilal")[0] and len([l for l in f("admin", "&by=day") if l["number"] == "E-7"]) == 6; no(400, "bilal", "GET", f"/clock/file?from={mon}&to={last}")
    api("bilal", "POST", f"/clock/weeks/{last}/approve", {"users": [ID["ayesha"]], "open": True}); assert sheet("ayesha", last)["state"] == ""; api("bilal", "DELETE", f"/clock/entries/{e}")
def file(who, path):
    from live import tokens
    api(who, "GET", "/me"); c, b = http_("GET", "/api" + path, None, {"Authorization": "Bearer " + tokens[who][0]}); assert c == 200, b; return b if isinstance(b, str) else b.decode()

def t_phone():
    """With real phones: ready for calls is the start of work, breaks are the same, and the phone off is the end."""
    setup(); quiet(); clean(); rules(must=True); assert "Clock in first" in no(409, "ayesha", "POST", "/desk/state", {"state": "available"}); assert "clock in first" in no(409, "bilal", "POST", f"/floor/agents/{ID['ayesha']}/state", {"state": "available"})
    do("ayesha", "in"); state("ayesha", "available"); do("ayesha", "break", reason_id=BR["Lunch"]); wait("the phone has a break", lambda: agent("ayesha")["state"] == "break" and agent("ayesha")["reason"] == "Lunch", 5)
    do("ayesha", "back"); wait("ready again", lambda: agent("ayesha")["state"] == "available", 5); time.sleep(1); state("ayesha", "break", "Short break"); wait("the clock has a break", lambda: (r := api("ayesha", "GET", "/clock")["entry"]["rest"]) and r["name"] == "Short break" and r["paid"], 25)
    state("ayesha", "available"); wait("the break is over", lambda: not api("ayesha", "GET", "/clock")["entry"]["rest"], 25); assert sql(f"SELECT count(*) FROM clock_breaks WHERE user_id={ID['ayesha']}") == "2", "no break counts twice"
    do("ayesha", "out"); wait("the phone is off", lambda: agent("ayesha")["state"] == "offline", 5)
    # by the phone alone
    rules(phone_on=True, phone_gap=5, must=True); state("hamza", "available"); wait("clocked in", lambda: (e := api("hamza", "GET", "/clock")["entry"]) and e["came"] == "phone", 25); state("hamza", "offline"); time.sleep(12); assert api("hamza", "GET", "/clock")["entry"], "a short pause is no end"
    sql(f"UPDATE clock_entries SET starts_at=now()-interval '3 hours' WHERE user_id={ID['hamza']}; UPDATE agent_state_log SET started_at=now()-interval '20 minutes' WHERE id=(SELECT max(id) FROM agent_state_log WHERE user_id={ID['hamza']})"); wait("clocked out", lambda: sql(f"SELECT went FROM clock_entries WHERE user_id={ID['hamza']}") == "phone", 25)
    assert 9300 < float(sql(f"SELECT extract(epoch FROM ends_at-starts_at) FROM clock_entries WHERE user_id={ID['hamza']}")) < 9700, "the work ended when the phone went off"; quiet(); rules()

def t_forgot():
    clean(); mail.clean(); mail.platform(); do("ayesha", "in"); do("ayesha", "break"); sql(f"UPDATE clock_entries SET starts_at=now()-interval '15 hours' WHERE user_id={ID['ayesha']}; UPDATE clock_breaks SET starts_at=now()-interval '12 hours' WHERE user_id={ID['ayesha']}")
    wait("ended by itself", lambda: sql(f"SELECT went||forgotten FROM clock_entries WHERE user_id={ID['ayesha']}") == "forgottentrue", 25); assert float(sql(f"SELECT extract(epoch FROM ends_at-starts_at)/3600 FROM clock_entries WHERE user_id={ID['ayesha']}")) == 8 and sql(f"SELECT extract(epoch FROM ends_at-starts_at) FROM clock_breaks WHERE user_id={ID['ayesha']}")[:4] == "3600"
    got("ayesha@northwind.test", "You did not clock out"); got("bilal@northwind.test", "did not clock out")
    # the end of the shift is a better guess
    do("hamza", "in"); sql(f"UPDATE clock_entries SET starts_at=now()-interval '15 hours' WHERE user_id={ID['hamza']}; INSERT INTO shifts(company_id,user_id,starts_at,ends_at,draft) VALUES(1,{ID['hamza']},now()-interval '15 hours',now()-interval '10 hours',false)"); wait("the end of the shift", lambda: (h := sql(f"SELECT round(extract(epoch FROM ends_at-starts_at)/3600) FROM clock_entries WHERE user_id={ID['hamza']}")) and h == "5", 25)
    # who does not come is reminded once
    told = lambda: sum("not clocked in yet" in m["head"]["Subject"].replace("\n", "") and "zara@northwind.test" in m["to"] for m in mail.box()); was = told(); rules(remind_min=5); sql(f"INSERT INTO shifts(company_id,user_id,starts_at,ends_at,draft) VALUES(1,{ID['zara']},now()-interval '20 minutes',now()+interval '3 hours',false)"); wait("the reminder", lambda: told() == was + 1, 25); time.sleep(11); assert told() == was + 1; assert next(r for r in api("bilal", "GET", "/clock/now")["rows"] if r["id"] == ID["zara"])["state"] in ("late", "away", "soon"); mail.clean(); rules()

def t_api():
    clean(); api("admin", "PUT", f"/clock/people/{ID['zara']}", {"clocks": True, "week_min": None, "hour_pay": 0, "number": "T-" + X}); key = lambda *s: (r := api("admin", "POST", "/r/api_keys", {"name": "Clock " + X, "scopes": list(s)})).get("key") or r["once"]["key"]; k, other = key("hours"), key("tickets")
    def v(m, p, d=None, key=k): c, b = http_(m, "/v1" + p, d, {"Authorization": "Bearer " + key, "Content-Type": "application/json"}); return c, json.loads(b)
    assert v("POST", "/clock", {"person": "T-" + X, "do": "in"}, other)[0] == 403 and v("POST", "/clock", {"person": "nobody", "do": "in"})[0] == 400; t = (D.datetime.now(PK) - D.timedelta(hours=2)).isoformat(); c, b = v("POST", "/clock", {"person": "T-" + X, "do": "in", "at": t}); assert c == 200, b
    assert v("POST", "/clock", {"person": "zara@northwind.test", "do": "break", "reason": "lunch"})[0] == 200 and v("POST", "/clock", {"person": ID["zara"], "do": "back"})[0] == 200 and v("POST", "/clock", {"person": "T-" + X, "do": "break", "reason": "Siesta"})[0] == 400 and v("POST", "/clock", {"person": "T-" + X, "do": "out", "at": "2020-01-01T00:00:00Z"})[0] == 400
    c, b = v("POST", "/clock", {"person": "T-" + X, "do": "out"}); assert c == 200 and 7100 < b["seconds"] < 7300, b; d = D.datetime.now(PK).date(); c, b = v("GET", f"/hours?from={d - D.timedelta(days=1)}&to={d}&person=T-{X}"); assert c == 200 and sum(h["minutes"]["paid"] for h in b["hours"]) in (119, 120, 121) and v("GET", "/hours")[0] == 400, b
    # other systems hear of it
    w = api("admin", "POST", "/r/webhooks", {"name": "Clock " + X, "url": "http://127.0.0.1:9/x", "events": ["clock.in", "clock.out", "hours.approved", "hours.overtime"]})["id"]; do("hamza", "in"); do("hamza", "out"); add("hamza", tue, 9, 17); api("bilal", "POST", f"/clock/weeks/{last}/approve", {"users": [ID["hamza"]]})
    wait("the events", lambda: sql(f"SELECT string_agg(event,' ' ORDER BY event) FROM webhook_deliveries WHERE webhook_id={w}") == "clock.in clock.out hours.approved", 10); api("admin", "DELETE", f"/r/webhooks/{w}")

def t_alone():
    """A company with only one module, without any phones, uses the clock too, and one person alone decides alone."""
    with Own("crm") as c:
        assert not c.do("GET", "/clock/setup")["phones"]; c.do("PUT", "/clock/setup", BASE); time.sleep(5.2); assert {m["key"] for m in c.do("GET", "/me")["menu"]} & PAGES == PAGES
        me = c.do("GET", "/clock/people")[0]["id"]; c.do("POST", "/clock", {"do": "in"}); c.do("POST", "/clock", {"do": "out"}); n = c.do("POST", "/clock/entries", {"user_id": me, "starts_at": at(tue, 9), "ends_at": at(tue, 17)})["id"]; r = c.do("POST", f"/clock/weeks/{last}/approve", {"users": [me]}); assert r["done"] == 1, r
        assert c.do("GET", f"/reports/hours?range=custom&from={last}&to={mon}")["totals"]["paid"] == 480

def t_privacy():
    """Hours belong to the company, and they go with the person's account."""
    n = int(sql("SELECT count(*) FROM information_schema.tables WHERE table_name LIKE 'clock_%' AND table_schema='public'")); assert int(sql("SELECT count(DISTINCT tablename) FROM pg_policies WHERE tablename LIKE 'clock_%'")) == n == 6, n

if __name__ == "__main__":
    bad = 0; names = sys.argv[1:] or [k[2:] for k in globals() if k.startswith("t_")]
    for k in names:
        t = time.time()
        try: globals()["t_" + k](); print(f"ok   {k} ({time.time() - t:.0f}s)", flush=True)
        except Exception as e: bad = 1; l = [f for f in traceback.extract_tb(e.__traceback__) if f.filename.endswith("clock.py")][-1].lineno; print(f"FAIL {k}: line {l} {type(e).__name__} {str(e)[:900]}", flush=True)
    sys.exit(bad)
