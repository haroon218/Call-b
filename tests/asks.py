#!/usr/bin/env python3
"""Ask your data: questions in plain words, reports that the AI makes, rights, words of the company, emails with words. Needs aimock. Usage: python3 tests/asks.py [name ...]"""
import json, os, sys, time, traceback, urllib.request
from live import api, http_, sql, wait
from mail import SRV
AIM = os.environ.get("AIM", "http://127.0.0.1:9210" if "two" in os.environ.get("SY_ENV", "") else "http://127.0.0.1:9200")
def log(): return json.loads(urllib.request.urlopen(AIM + "/_log").read())
def refused(who, m, p, b=None, code=(400, 403, 404, 409, 422)):
    c, r = api(who, m, p, b, ok=False); assert c in code, (c, r); return r["error"]
def ask(q, who="admin", to=None, state="done"):
    r = api(who, "POST", "/asks" + (f"/{to}" if to else ""), {"question": q}); g = lambda: [x for x in api(who, "GET", f"/asks/{r['id']}")["rows"] if x["id"] == r["answer"]][0]
    x = wait("an answer", lambda: (y := g())["state"] != "busy" and y, 30); assert x["state"] == state, x; x["ask"] = r["id"]; return x
def rep(**k): return "Count this " + json.dumps({"name": "Test", "list": "orders", "numbers": [{"what": "count", "field": "", "divide_by": "", "label": "Orders", "only": []}], **k})
def c(f, o, *v): return {"field": f, "is": o, "values": list(v)}

def t_answer():
    """A question becomes a report with the right numbers, and the answer uses them."""
    x = ask("Which city refused the most orders last month?"); r = x["reports"]; assert len(r) == 1 and "**" not in x["answer"], x; o = r[0]["out"]
    want = sql("SELECT city||':'||count(*) FROM orders WHERE company_id=1 AND status='cancelled' AND city<>'' AND date_trunc('month',created_at AT TIME ZONE 'Asia/Karachi')=date_trunc('month',now() AT TIME ZONE 'Asia/Karachi')-interval '1 month' GROUP BY city ORDER BY count(*) DESC,city LIMIT 1").split(":")
    assert max(x["s0"] for x in o["rows"] if x["k"] not in ("", None)) == int(want[1]) and want[1] in x["answer"] and o["show"] == "bars", (o["rows"][:3], want); assert r[0]["def"]["by"] == "city" and r[0]["def"]["conds"] == [{"f": "status", "o": "is", "v": "cancelled"}], r[0]["def"]
    assert r[0]["how"][0] == "Records: Orders to confirm" and "Only: Status is Cancelled" in r[0]["how"], r[0]["how"]; print("   ", x["answer"][:160])
    q = log()[-1]["body"]; s = q["system"][0]["text"]; assert "orders: " in s and "Today is " in s and q["system"][0].get("cache_control") and "Northwind" in s, s[:300]
    assert json.loads(sql("SELECT row_to_json(r) FROM ai_runs r WHERE purpose='ask' ORDER BY id DESC LIMIT 1"))["outcome"] == "answered"

def t_two():
    """One question, two reports, with the time before."""
    x = ask("How many calls did we miss this month?"); a, b = x["reports"]; assert a["out"]["before"] and b["out"]["step"] == "clock" and a["how"][-1].startswith("Missed calls: Result is"), a["how"]
    n = sql("SELECT count(*) FROM calls WHERE company_id=1 AND started_at>=((now() AT TIME ZONE 'Asia/Karachi')::date-29)::timestamp AT TIME ZONE 'Asia/Karachi'"); assert int(a["out"]["total"]["s1"]) == int(n), (a["out"]["total"], n)

def t_follow():
    """“And by …?” goes on from the report before, in the same conversation."""
    x = ask("Which city refused the most orders last month?"); y = ask("And by source?" if "source" in names("orders") else "And by status?", to=x["ask"]); assert y["reports"][0]["def"]["conds"][0]["v"] in ("cancelled", ["cancelled"]), y["reports"][0]["def"]; h = api("admin", "GET", f"/asks/{x['ask']}"); assert len(h["rows"]) == 2 and h["ask"]["title"].startswith("Which city")
    assert next(r for r in api("admin", "GET", "/asks")["rows"] if r["id"] == x["ask"])["n"] == 2
def names(l): return {f["name"] for f in api("admin", "GET", "/report-data/" + l)["fields"]}

def t_wrong():
    """A field that does not exist is refused, and nothing is made up; what is not recorded is said."""
    x = ask(rep(split_by="shoe_size", show="bars")); assert x["reports"] == [] and "no field" in x["answer"], x["answer"]
    x = ask(rep(list="users; DROP TABLE users")); assert x["reports"] == [] and "no such list" in x["answer"], x["answer"]
    x = ask(rep(only=[c("city", "is", "x' OR 1=1 --")])); assert x["reports"][0]["out"]["total"]["s0"] == 0
    x = ask("What will the weather be?"); assert x["reports"] == [] and "does not record" in x["answer"]
    for q in ("", "a", "x" * 1001): assert refused("admin", "POST", "/asks", {"question": q})["field"] == "question"

def t_shapes():
    """Each way to show numbers works, with conditions on single numbers."""
    for show, k in {"line": {"split_by": "created_at", "step": "week", "compare": True}, "columns": {"split_by": "created_at", "step": "weekday"}, "ring": {"split_by": "status"}, "table": {"split_by": "city", "numbers": [{"what": "count", "field": "", "divide_by": "", "label": "All", "only": []}, {"what": "share", "field": "", "divide_by": "", "label": "Confirmed", "only": [c("status", "in", "confirmed", "delivered")]}, {"what": "avg", "field": "amount", "divide_by": "", "label": "Basket", "only": []}]}, "grid": {"split_by": "city", "across": "status"}, "rows": {"columns": ["city", "amount"], "numbers": []}}.items():
        x = ask(rep(show=show, period="365d", **k)); assert x["reports"] and x["reports"][0]["out"]["show"] == show and x["reports"][0]["out"]["rows"], (show, x["answer"])
    x = ask(rep(period="custom", **{"from": "2026-01-01", "to": "2026-01-31"})); assert "Jan" in x["reports"][0]["how"][1], x["reports"][0]["how"]

def t_rights():
    """Nobody gets more than in the panel: not the names, not other lists, not the questions of others, not without the right."""
    sql("DELETE FROM sessions WHERE false"); assert refused("ayesha", "POST", "/asks", {"question": "How many orders?"}, (403,)); x = ask("How many orders?"); assert refused("bilal", "GET", f"/asks/{x['ask']}", code=(404,)) and refused("bilal", "DELETE", f"/asks/{x['ask']}", code=(404,)) and refused("bilal", "POST", f"/asks/{x['ask']}", {"question": "And by city?"}, (404,)) and refused("bilal", "POST", f"/ask-answers/{x['id']}", {"good": True}, (404,))
    role = api("admin", "POST", "/r/roles", {"name": "T asks only", "permissions": ["reports.view", "reports.ask"]})["id"]; old = sql("SELECT role_id FROM users WHERE email='zara@northwind.test'"); sql(f"UPDATE users SET role_id={role} WHERE email='zara@northwind.test'")
    try:
        y = ask(rep(show="rows", numbers=[], columns=["city"]), "zara"); assert y["reports"] == [] and "may not see" in y["answer"], y["answer"]
        y = ask(rep(show="bars", split_by="customer_name"), "zara"); assert y["reports"] == [], y; y = ask(rep(show="bars", split_by="city"), "zara"); assert y["reports"][0]["out"]["rows"] and not y["reports"][0]["out"]["look"]
        assert refused("zara", "POST", "/own-reports", {"name": "x", "def": y["reports"][0]["def"]}, (403,)) and refused("zara", "POST", "/r/data_words", {"word": "a", "means": "b"}, (403,)); api("zara", "POST", "/report-run", {"def": y["reports"][0]["def"]})
    finally: sql(f"UPDATE users SET role_id={old} WHERE email='zara@northwind.test'"); api("admin", "DELETE", f"/r/roles/{role}")
    z = api("admin@bluebird.test", "GET", "/me"); print("    bluebird has", z.get("company", {}).get("modules"))

def t_words():
    """Words of the company reach the AI, once each."""
    sql("DELETE FROM data_words WHERE company_id=1 AND word IN ('VIP','vip')"); i = api("admin", "POST", "/r/data_words", {"word": "VIP", "means": "orders of at least 50000"})["id"]
    try:
        x = ask("How many orders of VIP do we have?"); assert x["reports"][0]["def"]["conds"][0]["v"] == "50000", x["reports"][0]["def"]; assert x["reports"][0]["out"]["total"]["s0"] == int(sql("SELECT count(*) FROM orders WHERE company_id=1 AND amount>=50000 AND created_at>now()-interval '364 days'"))
        assert refused("admin", "POST", "/r/data_words", {"word": "vip", "means": "x"})["field"] == "word" and refused("admin", "POST", "/r/data_words", {"word": "x y", "means": " "})["field"] == "means"
        api("admin", "PATCH", f"/r/data_words/{i}", {"active": False}); assert ask("How many orders of VIP do we have?")["reports"][0]["def"]["conds"][0]["v"] == "1"
    finally: api("admin", "DELETE", f"/r/data_words/{i}")

def t_mark():
    """What did not help is shown to those who explain the words."""
    x = ask("How many orders?"); api("admin", "POST", f"/ask-answers/{x['id']}", {"good": False, "remark": "I meant only Karachi"}); w = api("bilal", "GET", "/ask-wishes")["rows"]; assert w[0]["remark"] == "I meant only Karachi" and w[0]["name"] == "Sana Malik", w[0]
    api("admin", "POST", f"/ask-answers/{x['id']}", {"good": True}); assert all(r["id"] != x["id"] for r in api("admin", "GET", "/ask-wishes")["rows"])

def t_keep():
    """A report of an answer is kept as an own report and shows the same."""
    r = ask("Which city refused the most orders last month?")["reports"][0]; i = api("admin", "POST", "/own-reports", {"name": "T asked", "def": r["def"]})["id"]; d = api("admin", "GET", f"/own-reports/{i}/data"); assert d["rows"] == r["out"]["rows"], (d["rows"][:2], r["out"]["rows"][:2]); api("admin", "DELETE", f"/own-reports/{i}")

def t_off():
    """Without the AI it says why; a broken service fails in words; an interrupted answer ends."""
    sql("UPDATE ai_platform SET enabled=false")
    try: h = api("admin", "GET", "/asks"); assert not h["ready"] and "switched off" in h["why"]; assert refused("admin", "POST", "/asks", {"question": "How many orders?"})["code"] == "ai_off"
    finally: sql("UPDATE ai_platform SET enabled=true")
    i = api("admin", "POST", "/asks", {"question": "How many orders?"}); wait("done", lambda: sql(f"SELECT state FROM data_answers WHERE id={i['answer']}") == "done", 20); sql(f"UPDATE data_answers SET state='busy',created_at=now()-interval '6 minutes' WHERE id={i['answer']}"); assert refused("admin", "POST", f"/asks/{i['id']}", {"question": "And now?"})["code"] == "conflict"
    wait("ended", lambda: sql(f"SELECT state FROM data_answers WHERE id={i['answer']}") == "failed", 75); api("admin", "DELETE", f"/asks/{i['id']}"); assert sql(f"SELECT count(*) FROM data_answers WHERE ask_id={i['id']}") == "0"

def t_api():
    """The same over the API, with the rights of the key."""
    k = api("admin", "POST", "/r/api_keys", {"name": "T ask", "scopes": ["data"]})["key"]; n = api("admin", "POST", "/r/api_keys", {"name": "T ask no", "scopes": ["messages"]})["key"]
    s, b = http_("POST", "/v1/ask", {"question": "Which city refused the most orders last month?"}, {"Authorization": "Bearer " + k}); r = json.loads(b); assert s == 200 and r["answer"] and r["reports"][0]["out"]["rows"], (s, b[:300])
    assert http_("POST", "/v1/ask", {"question": "How many orders?"}, {"Authorization": "Bearer " + n})[0] == 403 and http_("POST", "/v1/ask", {"question": ""}, {"Authorization": "Bearer " + k})[0] == 400; sql("DELETE FROM api_keys WHERE name LIKE 'T ask%'")

def t_mail():
    """A report by email begins with words by the AI, and goes out alone when the AI cannot."""
    own = None if sql("SELECT id FROM mail_accounts WHERE company_id=1") else api("admin", "POST", "/r/mail_accounts", {"name": "Ours", "from_email": "team@northwind.test", "main": True, **SRV})["id"]
    i = api("admin", "POST", "/r/report_mails", {"name": "T words", "what": "module", "kind": "calls", "period": "7d", "every": "day", "at": "08:00", "emails": ["boss@words.test"], "ai_words": True, "note": "Good morning"})["id"]; last = lambda: json.loads(sql("SELECT row_to_json(e) FROM emails e WHERE kind='report' ORDER BY id DESC LIMIT 1"))
    try:
        h = api("admin", "GET", f"/report-mails/{i}/look")["html"]; assert "Here the AI says" in h and "Good morning" in h; before = sql("SELECT count(*) FROM ai_runs WHERE purpose='report_words'"); api("admin", "POST", f"/report-mails/{i}/send"); e = last(); assert "In short:" in e["html"] and "Good morning" in e["html"], e["html"][:900]; assert int(sql("SELECT count(*) FROM ai_runs WHERE purpose='report_words'")) == int(before) + 1
        sql("UPDATE ai_platform SET enabled=false"); api("admin", "POST", f"/report-mails/{i}/send"); e = last(); assert "In short:" not in e["html"] and "Good morning" in e["html"]
    finally: sql("UPDATE ai_platform SET enabled=true"); api("admin", "DELETE", f"/r/report_mails/{i}"); own and sql(f"DELETE FROM mail_accounts WHERE id={own}")

def t_erase():
    """Answers with the name of a person go when the person is erased."""
    x = ask("How many orders?"); sql(f"UPDATE data_answers SET answer='Zulaikha Testperson refused 3 orders' WHERE id={x['id']}"); p = api("admin", "POST", "/r/contacts", {"name": "Zulaikha Testperson", "phone": "+923009911223"})["id"]
    r = api("admin", "POST", "/data-requests", {"kind": "delete", "contacts": [p]})["id"]; api("admin", "POST", f"/data-requests/{r}/erase", {"word": "DELETE", "anyway": True}); wait("the answer to go", lambda: sql(f"SELECT count(*) FROM data_answers WHERE id={x['id']}") == "0", 40)

if __name__ == "__main__":
    bad = 0
    for n in sys.argv[1:] or [k[2:] for k in globals() if k.startswith("t_")]:
        t = time.time()
        try: globals()["t_" + n](); print(f"PASS {n:<10} {time.time() - t:4.0f}s  {(globals()['t_' + n].__doc__ or '').splitlines()[0]}", flush=True)
        except Exception: bad += 1; traceback.print_exc(); print("FAIL", n, flush=True)
    sys.exit(bad > 0)
