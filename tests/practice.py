#!/usr/bin/env python3
"""Practice with an AI customer: cases, chats, points, tasks with reminders, results, rights, the report, and a real call.
   python3 tests/practice.py [case…]   (the case "call" needs Asterisk)"""
import os, json, sys, time
import live
from live import sql
from mail import SRV
MARK = [0]
def post(): MARK[0] = int(sql("select coalesce(max(id),0) from emails"))
def got(to, words): return wait(lambda: sql(f"select id from emails where to_email='{to}' and subject ilike '%{words}%' and id>{MARK[0]} limit 1"), 25, f"an email to {to} {words}")
def api(who, method, path, data=None, ok=False):
    "(code, body); without ok a refusal is a mistake"
    c, b = live.api(who, method, path, data, False); assert ok or c < 400, (method, path, c, b); return c, b
def wait(fn, secs=20, what="this"): return live.wait(what, fn, secs)
def me(w): return sql(f"select id from users where email='{w}@northwind.test'")
def talk(who, i): return api(who, "GET", f"/practice/{i}")[1]
def done(who, i, s=25): wait(lambda: talk(who, i)["state"] in ("done", "failed"), s, "points"); return talk(who, i)
def start(who, case, way="chat"): return api(who, "POST", "/practice", {"case_id": case, "way": way})[1]["id"]
def case(**k):
    b = {"name": "T lamp", "situation": "The lamp is broken. You want a new one.", "person": "Nadia", "mood": "angry", "turns": "You ask how long it takes.\nWho pays for it?", "opening": "My lamp is broken!", "goal": "A new lamp comes.", **k}
    return api("admin", "POST", "/r/practice_cases", b)[1]["id"]
def tidy():
    sql("delete from practice_plans where name like 'T %'"); sql("delete from practice_cases where name like 'T %'"); sql("delete from practice_talks where name like 'T %'")

def t_chat():
    "A chat from the first word to the points: doubts one by one, the customer leaves satisfied, and the points fit what was said"
    c = case(); i = start("ayesha", c); t = talk("ayesha", i)
    assert t["state"] == "talking" and [x["text"] for x in t["lines"]] == ["My lamp is broken!"] and t["goal"] is None and t["turns"] is None, t
    t = api("ayesha", "POST", f"/practice/{i}/say", {"text": "Hello, I am sorry. What is your order number?"})[1]; assert t["lines"][-1]["text"] == "My order number is 2208.", t["lines"]
    t = api("ayesha", "POST", f"/practice/{i}/say", {"text": "Thank you, I send a new one."})[1]; assert t["lines"][-1]["text"] == "You ask how long it takes."
    t = api("ayesha", "POST", f"/practice/{i}/say", {"text": "It comes tomorrow. Is there anything else?"})[1]; assert t["lines"][-1]["text"].startswith("No, thank you")
    t = done("ayesha", i); assert t["state"] == "done" and t["score"] == 100 and t["passed"] and t["happy"] and t["why"] == "My problem is solved." and t["ended"] == "customer", t
    assert len(t["criteria"]) == 5 and t["reasons"]["example"] == 5 and t["example"] and t["turns"] and t["lines"][t["reasons"]["0"]["line"]]["who"] == "agent", t["reasons"]
    code, e = api("ayesha", "POST", f"/practice/{i}/say", {"text": "More"}, ok=True); assert code == 409, e
    i2 = start("ayesha", c); t = api("ayesha", "POST", f"/practice/{i2}/say", {"text": "This is stupid."})[1]; t = done("ayesha", i2)
    assert t["happy"] is False and not t["passed"] and t["score"] < 50 and t["best_before"] == 100, t
    i3 = start("ayesha", c); api("ayesha", "POST", f"/practice/{i3}/end"); assert wait(lambda: talk("ayesha", i3)["state"] == "left", 8, "left")
    print("   100 and", t["score"], "points")
def t_us():
    "The company begins: the colleague writes first. An own scorecard, and the setup of a talk stays when the case changes"
    f = api("admin", "POST", "/r/qa_forms", {"name": "T card", "criteria": [{"label": "Discount was named", "max": 10, "help": ""}, {"label": "Promise", "max": 30, "help": "", "fatal": True}]})[1]["id"]
    c = case(starts="us", form_id=f, **{"pass": 20}); i = start("hamza", c); assert talk("hamza", i)["lines"] == []
    t = api("hamza", "POST", f"/practice/{i}/say", {"text": "Good morning, I promise a discount."})[1]; assert t["lines"][-1]["text"] == "My lamp is broken!", t["lines"]
    api("admin", "PATCH", f"/r/practice_cases/{c}", {"name": "T other name", "situation": "Something else."}); api("hamza", "POST", f"/practice/{i}/end"); t = done("hamza", i)
    assert t["name"] == "T lamp" and [x["label"] for x in t["criteria"]] == ["Discount was named", "Promise"] and t["score"] == 100 and t["ended"] == "agent" and t["happy"] is None, t
    i = start("hamza", c); api("hamza", "POST", f"/practice/{i}/say", {"text": "A discount for you."}); api("hamza", "POST", f"/practice/{i}/end"); t = done("hamza", i); print("   without the promise:", t["score"], "fatal", t["fatal"], "passed", t["passed"])
    api("admin", "DELETE", f"/r/qa_forms/{f}")
def t_tasks():
    "A task for a team: people hear about it once, also who joins later, the number in the menu, a reminder the day before, and the trainer hears when it is done"
    c = case(); h, a = int(me("hamza")), int(me("usman")); team = api("admin", "POST", "/r/teams", {"name": "T team", "people": [h]})[1]["id"]
    try:
        before = api("hamza", "GET", "/badges")[1].get("practice", 0)
        for bad, field in (({"case_ids": [], "people": [h]}, "case_ids"), ({"case_ids": [c]}, "people")):
            code, e = api("admin", "POST", "/r/practice_plans", {"name": "T plan", **bad}, ok=True); assert code == 400 and e["error"]["field"] == field, (code, e)
        post(); p = api("admin", "POST", "/r/practice_plans", {"name": "T plan", "note": "Before Friday.", "case_ids": [c], "teams": [team], "times": 2, "due_on": sql("select (now() at time zone timezone)::date+10 from companies where id=1")})[1]["id"]
        told = lambda: json.loads(sql(f"select to_json(told) from practice_plans where id={p}")); assert wait(lambda: told() == [h], 15, "told"); got("hamza@northwind.test", "T plan")
        assert api("hamza", "GET", "/badges")[1]["practice"] == before + 1; x = next(x for x in api("hamza", "GET", "/practice")[1]["tasks"] if x["plan_id"] == p); assert x["times"] == 2 and not x["late"], x
        api("admin", "PATCH", f"/r/teams/{team}", {"people": [h, a]}); assert wait(lambda: sorted(told()) == sorted([h, a]), 75, "later member")
        sql(f"update practice_plans set due_on=(select (now() at time zone timezone)::date+1 from companies where id=1) where id={p}")
        hour = int(sql("select extract(hour from now() at time zone timezone) from companies where id=1")); print("   hour there:", hour)
        if hour < 9: sql("update companies set timezone='Pacific/Kiritimati' where id=1"); sql(f"update practice_plans set due_on=(select (now() at time zone timezone)::date+1 from companies where id=1) where id={p}")
        if int(sql("select extract(hour from now() at time zone timezone) from companies where id=1")) >= 9: assert wait(lambda: len(json.loads(sql(f"select to_json(reminded) from practice_plans where id={p}"))) == 2, 75, "reminder")
        sql("update companies set timezone='Asia/Karachi' where id=1")
        post()
        for n in (1, 2):
            i = start("hamza", c); api("hamza", "POST", f"/practice/{i}/say", {"text": "Hello, sorry. What is your order number? I send a new one tomorrow. Anything else?"}); assert done("hamza", i)["passed"]
        assert api("hamza", "GET", "/badges")[1]["practice"] == before; assert got("admin@northwind.test", "finished the practice")
        d = api("admin", "GET", f"/practice-plans/{p}/people")[1]; r = {x["user_id"]: x for x in d["rows"]}; assert r[h]["passed"] == 2 and r[a]["passed"] == 0 and r[h]["cases"][str(c)]["best"] == 100, d
        row = api("admin", "GET", f"/r/practice_plans/{p}")[1]; row = row.get("row", row); assert row["asked"] == 2 and row["finished"] == 1, row
    finally: sql("update companies set timezone='Asia/Karachi' where id=1"); api("admin", "DELETE", f"/r/teams/{team}", ok=True)
def t_write():
    "The AI writes a case from a sentence, and from a real call without the data of the customer. Ready cases are there"
    d = api("admin", "POST", "/practice-cases/write", {"text": "An angry customer got the wrong colour"})[1]; assert d["mood"] == "angry" and d["situation"] and d["turns"], d
    code, e = api("admin", "POST", "/practice-cases/write", {"text": "Hi"}, ok=True); assert code == 400
    call = sql("select call_id from call_lines where company_id=1 and who='customer' group by call_id having count(*)>1 order by call_id limit 1"); d = api("admin", "POST", "/practice-cases/write", {"call_id": int(call)})[1]; assert d["from_call"] == int(call) and d["name"].startswith("From a call"), d
    n = api("admin", "POST", "/r/practice_cases", {**d, "name": "T from call"})[1]["id"]; assert sql(f"select from_call from practice_cases where id={n}") == call
    code, e = api("admin", "POST", "/practice-cases/write", {"call_id": 99999999}, ok=True); assert code == 409, e
    l = api("admin", "GET", "/practice-cases/ready")[1]; assert len(l["rows"]) == 8 and len(l["criteria"]) == 5
def t_team():
    "Results of the team, a remark that the person hears about, search by person, case and result, deleting one"
    c = case(); i = start("ayesha", c); api("ayesha", "POST", f"/practice/{i}/say", {"text": "Hello. Anything else?"}); done("ayesha", i); post()
    api("admin", "POST", f"/practice/{i}/remark", {"text": "Ask for the order number first."}); assert talk("ayesha", i)["remark"].startswith("Ask for"); assert got("ayesha@northwind.test", "remark about your practice")
    r = api("admin", "GET", f"/practice-results?user={me('ayesha')}&case={c}")[1]; assert r["total"] == 1 and r["rows"][0]["remark"] and any(x["id"] == int(me("ayesha")) and x["n"] > 0 for x in r["people"]), r
    assert not any(x["id"] == i for x in api("admin", "GET", "/practice-results?is=remark")[1]["rows"]); api("admin", "DELETE", f"/practice/{i}"); assert api("admin", "GET", f"/practice/{i}", ok=True)[0] == 404
def t_rights():
    "Agents only see their own practice, cannot open the cases, and other companies and companies without the AI see nothing"
    c = case(); i = start("ayesha", c)
    for w in ("hamza",): assert api(w, "GET", f"/practice/{i}", ok=True)[0] == 404 and api(w, "POST", f"/practice/{i}/say", {"text": "x"}, ok=True)[0] == 404
    for m, p in (("GET", "/r/practice_cases"), ("GET", "/practice-results"), ("POST", "/practice-cases/write"), ("POST", f"/practice/{i}/remark"), ("DELETE", f"/practice/{i}")): assert api("ayesha", m, p, {"text": "x"} if m == "POST" else None, ok=True)[0] == 403, p
    assert talk("bilal", i)["person"].startswith("Ayesha")
    api("ayesha", "POST", f"/practice/{i}/end")
    sql("update practice_cases set active=false where id=%d" % c); assert api("ayesha", "POST", "/practice", {"case_id": c, "way": "chat"}, ok=True)[0] == 404
def t_report():
    "The report, the data list, the leaderboard, the event and the copy of a case in the recycle bin"
    c = case(); n = int(sql("select count(*) from practice_talks where company_id=1 and state='done' and created_at>now()-interval '30 days'")); i = start("ayesha", c); api("ayesha", "POST", f"/practice/{i}/say", {"text": "Hello. Anything else?"}); done("ayesha", i)
    d = api("admin", "GET", "/reports/practice?range=30d")[1]; assert d["totals"]["n"] >= n and d["people"] and d["cases"] and len(d["questions"]) >= 5 and d["questions"][0]["average"] <= d["questions"][-1]["average"], d["totals"]
    o = api("admin", "POST", "/report-run", {"def": {"data": "practice", "show": "bars", "sums": [{"op": "count"}], "by": "person", "period": "30d"}})[1]; assert any("Ayesha" in str(x) for x in o["rows"]), o
    b = api("admin", "POST", "/r/boards", {"name": "T practice", "period": "month", "points": [{"what": "practice_passed", "points": 2}], "people": [int(me("ayesha")), int(me("hamza"))]})[1]["id"]; rows = [x for x in api("admin", "GET", "/boards")[1]["rows"] if x["id"] == b][0]["rows"]; assert next(x for x in rows if x["name"].startswith("Ayesha"))["points"] >= 2, rows; api("admin", "DELETE", f"/r/boards/{b}")
    assert sql(f"select count(*) from events where event='practice.scored' and (data->>'practice_id')::bigint={i}") == "1" if sql("select to_regclass('events')") else True
    api("admin", "DELETE", f"/r/practice_cases/{c}"); assert talk("ayesha", i)["name"] == "T lamp" and not talk("ayesha", i)["again"]
def t_stuck():
    "What stays open is closed: a chat without an end gets its points, points that failed can be asked for again"
    c = case(); i = start("ayesha", c); api("ayesha", "POST", f"/practice/{i}/say", {"text": "Hello, sorry."}); sql(f"update practice_talks set started_at=now()-interval '4 hours' where id={i}")
    t = done("ayesha", i, 80); assert t["ended"] == "broken" and t["state"] == "done", t
    sql(f"update practice_talks set state='failed',error='x',score=null where id={i}"); api("ayesha", "POST", f"/practice/{i}/points"); assert done("ayesha", i)["score"] > 0
    assert api("ayesha", "POST", f"/practice/{i}/points", ok=True)[0] == 409
def t_call():
    "On the phone: the own phone rings, the customer speaks first or is called, points and recording afterwards; nothing counts as a call of a customer"
    import phoneai as A; os.makedirs(A.HEARD, exist_ok=True); A.t_setup() if not sql("select hear_id from ai_platform") else None
    def spoke(i, w, s=40):
        try: wait(lambda: any(w.lower() in x["text"].lower() and x["who"] == "customer" for x in talk("bilal", i)["lines"]), s)
        except AssertionError: raise AssertionError(f"the customer did not say {w}: {talk('bilal', i)['lines']}") from None
    def ring(c):
        k = A.Caller.__new__(A.Caller); k.old = {l.split("!")[0] for l in A.world("core show channels concise").splitlines()}; i = start("bilal", c, "call"); assert talk("bilal", i)["state"] == "ready"
        api("bilal", "POST", f"/practice/{i}/call"); k.find(); k.go("guided"); wait(lambda: talk("bilal", i)["state"] == "talking", 30, "talking"); return k, i
    live.setup(); was = sql("select count(*) from call_texts"); h = api("bilal", "GET", "/practice")[1]; assert h["phone"] and not h.get("no_phone"), h.get("no_phone")
    c = case(starts="us", opening=""); k, i = ring(c); spoke(i, "Hello?"); k.say("Good morning. What is your order number?"); spoke(i, "2208"); k.say("I am sorry. I send a new one tomorrow. Anything else?"); spoke(i, "No, thank you")
    t = done("bilal", i, 60); assert t["state"] == "done" and t["ended"] == "customer" and t["happy"] and t["sound"] and t["seconds"] > 5 and [x["who"] for x in t["lines"]].count("agent") == 2, t
    f, b = live.http_("GET", f"/api/practice/{i}/sound", None, {"Authorization": "Bearer " + live.tokens["bilal"][0]}); assert f == 200 and len(b) > 50000, (f, len(b)); assert live.http_("GET", f"/api/practice/{i}/sound", None, {"Authorization": "Bearer " + (api("hamza", "GET", "/practice") and live.tokens["hamza"][0])})[0] == 404
    n = int(sql(f"select call_id from practice_talks where id={i}")); assert sql("select count(*) from call_texts") == was; assert not any(x["id"] == n for x in api("admin", "GET", "/calls")[1]["rows"]) and any(x["id"] == n for x in api("admin", "GET", "/calls?source=practice")[1]["rows"])
    r = api("admin", "GET", "/reports/calls?range=today")[1]; assert sum(x["n"] for x in r["results"]) == int(sql("select count(*) from calls where company_id=1 and ended_at is not null and source<>'practice' and started_at>=(date_trunc('day',now() at time zone 'Asia/Karachi') at time zone 'Asia/Karachi')")), r["results"]
    c = case(); k, i = ring(c); k.say("Northwind, good morning."); spoke(i, "My lamp is broken"); k.hangup(); t = done("bilal", i, 60); assert t["ended"] == "agent" and t["happy"] is None, t
    c = case(); k, i = ring(c); live.wait("the customer leaves when nobody speaks", lambda: talk("bilal", i)["state"] in ("left", "done"), 90); print("   silence:", talk("bilal", i)["state"], talk("bilal", i)["ended"])
CASES = {k[2:]: v for k, v in globals().items() if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0; live.api("super", "POST", "/r/platform_mail_accounts", {"name": "T practice", "from_email": "hello@switchyard.test", **SRV})
    for k in sys.argv[1:] or [k for k in CASES if k != "call"]:
        try: tidy(); print(k, "–", CASES[k].__doc__.split("\n")[0]); CASES[k](); print("   ok")
        except Exception as e: bad += 1; import traceback; traceback.print_exc(); print("   FAIL", k, e)
    tidy(); sql("delete from mail_accounts where name='T practice'"); sys.exit(bad)
