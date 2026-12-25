"""The auto dialer with real calls: lead lists, shares, conditions, other numbers, calling rules, limits, caller IDs. Usage: python3 tests/dialer.py [name ...]"""
import sys, time, json
from datetime import datetime, timedelta, timezone
from live import api, sql, wait, state, quiet, setup, last_id, new_call, status, act, ended, ApiError

Q = FL = 0
made = []
def camp(name, mode="broadcast", **kw):
    c = api("admin", "POST", "/r/campaigns", {"name": "T " + name, "mode": mode, **({"flow_id": FL} if mode == "broadcast" else {"queue_id": Q}), "window_start": "00:00", "window_end": "23:59", "days": [1, 2, 3, 4, 5, 6, 7], "timezone": "Asia/Karachi", "ring_seconds": 10, "retry_minutes": 1, "max_channels": 10, **kw})["id"]
    made.append(c); return c
def lst(c, name, **kw): return api("admin", "POST", "/r/dial_lists", {"name": "T " + name, "campaign_id": c, **kw})["id"]
def load(l, rows, head="Name,Mobile,Second,City,Amount", where="lead-lists", **kw):
    m = {"name": "Name", "phone": "Mobile", "phone_2": "Second"}
    return api("admin", "POST", f"/{where}/{l}/import", {"csv": head + "\n" + "\n".join(rows), "map": m, **kw})
def start(c): api("admin", "POST", f"/campaigns/{c}/act/start")
def stop(c): api("admin", "POST", f"/campaigns/{c}/act/pause")
def st(c): return api("admin", "GET", f"/campaigns/{c}/state")
def why(c): return " | ".join(w["text"] for w in st(c)["why"])
def one(c, cols, where="true"): return sql(f"SELECT {cols} FROM campaign_contacts WHERE campaign_id={c} AND {where} ORDER BY id")
def calls(c, cols="count(*)", where="true"): return sql(f"SELECT {cols} FROM calls WHERE campaign_id={c} AND {where}")
def refused(field, *a):
    code, b = api("admin", *a, ok=False); b = b["error"]; assert code in (400, 409) and b.get("field", "") == field, (code, b)
def rule(**kw): return api("admin", "POST", "/r/dial_rules", {"name": "T rule", "window_start": "00:00", "window_end": "23:59", "days": [1, 2, 3, 4, 5, 6, 7], **kw})["id"]
def drop(res, n): api("admin", "DELETE", f"/r/{res}/{n}")
seq = [int(time.time()) % 90000]
def num(end): seq[0] += 1; return f"0301{seq[0] % 100000:05d}{end}"
def intl(n): return "92" + n[1:]

def t_import():
    "A file goes into a list: other numbers, own columns, and a clear word about everybody who is left out"
    a, b, c, d = num("44"), num("44"), num("41"), num("41"); k = camp("import"); l = lst(k, "first")
    api("admin", "POST", "/r/dnc", {"phone": d, "reason": "test"})
    r = load(l, [f"Ali,{a},{b},Lahore,1500", f"Sara,{c},,Karachi,900", f"Ali again,{a},,Lahore,1", "Nobody,abc,,Lahore,2", f"No thanks,{d},,Lahore,3"])
    assert (r["added"], r["double"], r["wrong"], r["blocked"]) == (2, 1, 1, 1), r; print("   ", r["problems"])
    assert one(k, "alts", f"phone='{intl(a)}'") == "{" + intl(b) + "}"
    cols = {x["name"]: x["number"] for x in st(k)["columns"]}; assert cols == {"City": False, "Amount": True}, cols
    # the same person through another list
    l2 = lst(k, "second"); r = load(l2, [f"Ali,{a},,Lahore,5"]); assert r["double"] == 1 and r["added"] == 0, r
    k2 = camp("import two"); l3 = lst(k2, "third"); r = load(l3, [f"Ali,{a},,Lahore,5"], skip="any"); assert r["other"] == 1 and r["added"] == 0, r
    r = load(l3, [f"Ali,{a},,Lahore,5"]); assert r["added"] == 1, r
    refused("map", "POST", f"/lead-lists/{l}/import", {"csv": "a,b\n1,2", "map": {}})
    # lists of others stay closed
    code, _ = api("admin@bluebird.test", "GET", f"/lead-lists/{l}/stats", ok=False); assert code in (403, 404), code
    code, _ = api("admin@bluebird.test", "POST", f"/lead-lists/{l}/import", {"csv": "a\n03001234567", "map": {"phone": "a"}}, ok=False); assert code in (403, 404), code
    code, _ = api("ayesha", "POST", f"/lead-lists/{l}/again", {"who": "all"}, ok=False); assert code == 403, code
    # a list that moves takes its people along, and nobody twice
    api("admin", "PATCH", f"/r/dial_lists/{l3}", {"campaign_id": k}); assert st(k)["counts"]["double"] == 1 and "more than one list" in why(k), st(k)
    api("admin", "PATCH", f"/r/dial_lists/{l3}", {"campaign_id": k2}); assert st(k2)["counts"]["total"] == 1 and st(k)["counts"]["double"] == 0

def t_filter():
    "Conditions on the file and on the contact choose who is called"
    k = camp("filter"); l = lst(k, "all"); a, b, c = num("44"), num("44"), num("44"); load(l, [f"A,{a},,Lahore,1500", f"B,{b},,Karachi,2500", f"C,{c},,Lahore,oops"])
    f = [{"f": "data.City", "o": "in", "v": ["lahore"]}, {"f": "number.Amount", "o": "gt", "v": 1000}]
    assert api("admin", "POST", f"/campaigns/{k}/people", {"filter": f}) == {"fit": 1, "all": 3}
    refused("filter", "PATCH", f"/r/campaigns/{k}", {"filter": [{"f": "nothing", "o": "is", "v": 1}]})
    evil = [{"f": "data.x') OR 1=1 --", "o": "is", "v": "a"}]; assert api("admin", "POST", f"/campaigns/{k}/people", {"filter": evil})["fit"] == 0
    api("admin", "PATCH", f"/r/campaigns/{k}", {"filter": f}); start(k)
    wait("the one who fits", lambda: one(k, "result", f"phone='{intl(a)}'") == "answered", 40); time.sleep(4)
    assert calls(k) == "1" and "2 people do not fit" in why(k), why(k); stop(k)

def t_numbers():
    "Other numbers of a person: right after the first, or when the tries of the first are used up"
    a, b, x, y = num("41"), num("44"), num("41"), num("44"); k = camp("next", alt_mode="next"); load(lst(k, "n"), [f"A,{a},{b},,"]); start(k)
    wait("the second number", lambda: one(k, "result||status||attempts||calls") == "answereddone12", 60)
    assert calls(k, "string_agg(to_number||result,',' ORDER BY id)") == f"{intl(a)}busy,{intl(b)}ivr"; stop(k)
    k = camp("after", alt_mode="after", max_attempts=1, recycle={"busy": 0}); load(lst(k, "a"), [f"A,{x},{y},,"]); start(k)
    wait("the number after", lambda: one(k, "result||status") == "answereddone", 60); assert calls(k, "string_agg(to_number,',' ORDER BY id)") == f"{intl(x)},{intl(y)}"; stop(k)
    k = camp("off", max_attempts=1); load(lst(k, "o"), [f"A,{num('41')},{num('44')},,"]); start(k); wait("the end", lambda: one(k, "status") == "failed", 40); assert calls(k) == "1"
    wait("the campaign to finish by itself", lambda: sql(f"SELECT status FROM campaigns WHERE id={k}") == "finished", 30)

def t_results():
    "Most calls by result: two busy lines are enough, although four tries are allowed"
    k = camp("tries", max_attempts=4, recycle={"busy": 0}, tries={"busy": 2}); load(lst(k, "t"), [f"A,{num('41')},,,"]); start(k)
    wait("the end", lambda: one(k, "status") == "failed", 60); assert calls(k) == "2" and one(k, "calls") == "2"
    l = int(one(k, "list_id")); assert api("admin", "POST", f"/lead-lists/{l}/again", {"who": "results", "results": ["no_answer"]})["people"] == 0
    assert api("admin", "POST", f"/lead-lists/{l}/again", {"who": "results", "results": ["busy"]})["people"] == 1 and one(k, "status||attempts||tally::text") == "pending0{}"
    s = api("admin", "GET", f"/lead-lists/{l}/stats"); assert s["totals"]["calls"] == 2 and s["list"]["stats"]["called"] == 1, s
    refused("tries", "PATCH", f"/r/campaigns/{k}", {"tries": {"busy": "x"}}); stop(k)

def t_rules():
    "Calling rules hold for all campaigns: hours where the person lives, days without calls, and calls a day"
    n = num("41"); k = camp("rules", recycle={"busy": 0}, max_attempts=9); load(lst(k, "r"), [f"A,{n},,,"])
    day = (datetime.now(timezone.utc) + timedelta(hours=5)).strftime("%m-%d")
    refused("prefixes", "POST", "/r/dial_rules", {"name": "x", "prefixes": ["+92"]}); refused("off_days", "POST", "/r/dial_rules", {"name": "x", "off_days": ["31-12"]}); refused("window_end", "POST", "/r/dial_rules", {"name": "x", "window_start": "10:00", "window_end": "09:00"})
    r = rule(prefixes=["92"], off_days=[day])
    try:
        start(k); time.sleep(6); assert calls(k) == "0" and st(k)["counts"]["shut"] == 1, st(k); print("   ", why(k))
    finally: drop("dial_rules", r)
    r = rule(prefixes=["92301"], max_per_day=2); other = rule(prefixes=["44"], max_per_day=1)
    try:
        wait("the limit of the day", lambda: one(k, "waits") == "day", 60); assert calls(k) == "2"; print("   ", why(k)); assert "as often as allowed" in why(k)
        k2 = camp("rules two", max_attempts=1); load(lst(k2, "r2"), [f"A,{n},,,"]); start(k2); wait("the limit counts all campaigns", lambda: one(k2, "waits") == "day", 30); assert calls(k2) == "0"; stop(k2)
    finally: drop("dial_rules", r); drop("dial_rules", other); stop(k)
    k = camp("limit", max_per_day=1, recycle={"busy": 0}, alt_mode="next"); load(lst(k, "d"), [f"A,{num('41')},{num('41')},,"]); start(k); wait("one call a day, all numbers together", lambda: one(k, "waits") == "day", 40); assert calls(k) == "1"; stop(k)

def t_zones():
    "The first digits tell where a person lives, and the campaign keeps to the time there"
    k = camp("zones"); l = lst(k, "z"); load(l, [f"New York,+1212555{seq[0] % 10000:04d},,,", f"Los Angeles,+1310555{seq[0] % 10000:04d},,,", f"London,+44207946{seq[0] % 10000:04d},,,", f"Karachi,{num('44')},,,"])
    z = {x["zone"]: x for x in st(k)["zones"]}; assert {"America/New_York", "America/Los_Angeles", "Europe/London", "Asia/Karachi"} <= set(z), z; print("   ", {a: b["time"] for a, b in z.items()})
    now = datetime.now(timezone.utc) + timedelta(hours=5); a, b = now - timedelta(minutes=30), now + timedelta(minutes=30)
    if a.day == b.day:
        api("admin", "PATCH", f"/r/campaigns/{k}", {"window_start": a.strftime("%H:%M"), "window_end": b.strftime("%H:%M")}); s = st(k); assert s["counts"]["ready"] == 1 and s["counts"]["shut"] == 3, s
        start(k); wait("only Karachi", lambda: one(k, "result", "name='Karachi'") == "answered", 40); assert calls(k) == "1"; stop(k)
        api("admin", "PATCH", f"/r/campaigns/{k}", {"by_zone": False}); assert st(k)["counts"]["ready"] == 3
    soon = (datetime.now(timezone.utc) + timedelta(days=1)).isoformat(); api("admin", "PATCH", f"/r/campaigns/{k}", {"start_at": soon}); assert "begins later" in why(k), why(k)
    refused("stop_at", "PATCH", f"/r/campaigns/{k}", {"stop_at": datetime.now(timezone.utc).isoformat()})

def t_shares():
    "Lists share the calls as you say, and a list that is off waits"
    k = camp("shares", mix="share", max_channels=5, max_attempts=1); a, b, z = lst(k, "seventy", share=70), lst(k, "thirty", share=30), lst(k, "last", share=0)
    for l in (a, b, z): r = load(l, [f"P,{num('41')},,," for _ in range(10)]); assert r["added"] == 10, r
    start(k); wait("ten calls", lambda: int(calls(k)) >= 10, 60); stop(k); time.sleep(3)
    got = sql(f"SELECT string_agg(list_id::text,',') FROM (SELECT list_id FROM calls WHERE campaign_id={k} ORDER BY id LIMIT 10) x").split(","); assert (got.count(str(a)), got.count(str(b))) == (7, 3), (a, b, z, got)
    api("admin", "PATCH", f"/r/dial_lists/{a}", {"active": False}); api("admin", "PATCH", f"/r/dial_lists/{b}", {"active": False}); assert "switched off" in why(k), why(k)
    n = last_id(); start(k); wait("the list without a share", lambda: int(calls(k, where=f"id>{n}")) >= 3, 40); assert calls(k, where=f"id>{n} AND list_id<>{z}") == "0"; stop(k)
    # one after the other
    k = camp("order", mix="order", max_channels=2, max_attempts=1); a, b = lst(k, "later", position=2), lst(k, "sooner", position=1)
    for l in (a, b): load(l, [f"P,{num('41')},,," for _ in range(3)])
    start(k); wait("six calls", lambda: int(calls(k)) == 6, 60); got = calls(k, "string_agg(list_id::text,',' ORDER BY id)").split(","); assert got[:2] == [str(b)] * 2 and got[-2:] == [str(a)] * 2, (a, b, got) # two calls leave together

def t_callers():
    "Several caller IDs take turns, and none calls more often than allowed"
    ids = ["922139" + f"{seq[0] % 100000:05d}" + x for x in "12"]; k = camp("callers", callers=ids, caller_max=2, max_attempts=1); load(lst(k, "c"), [f"P,{num('41')},,," for _ in range(6)])
    start(k); wait("four calls", lambda: int(calls(k)) >= 4, 60); time.sleep(6); got = sorted(calls(k, "string_agg(from_number,',')").split(",")); assert got == sorted(ids * 2), got; assert "All caller IDs" in why(k), why(k); stop(k)
    own = "922139777" + f"{seq[0] % 1000:03d}"; l = int(sql(f"SELECT id FROM dial_lists WHERE campaign_id={k}")); api("admin", "PATCH", f"/r/dial_lists/{l}", {"caller_id": own}); api("admin", "PATCH", f"/r/campaigns/{k}", {"caller_max": 0})
    start(k); wait("the own caller ID of the list", lambda: calls(k, where=f"from_number='{own}'") == "2", 40); stop(k)
    refused("callers", "PATCH", f"/r/campaigns/{k}", {"callers": ["hello"]})

def t_open():
    "A campaign that stays on calls whoever comes in, and tests ring one phone only"
    k = camp("open", keep_open=True, max_attempts=1); start(k); time.sleep(5); assert sql(f"SELECT status FROM campaigns WHERE id={k}") == "running"
    n = num("44"); l = lst(k, "web"); load(l, [f"New,{n},,,"]); wait("the new person", lambda: one(k, "result") == "answered", 40); time.sleep(4); assert sql(f"SELECT status FROM campaigns WHERE id={k}") == "running"; stop(k)
    a = last_id(); t = num("44"); api("admin", "POST", f"/campaigns/{k}/test", {"phone": t, "name": "Me"}); c = ended(new_call(a, f"to_number='{intl(t)}'"), 60); assert c["result"] == "ivr", c; assert st(k)["counts"]["total"] == 1
    # contacts by conditions
    c = api("admin", "POST", "/r/contacts", {"name": "T dial contact", "phone": num("44"), "alt_phone": num("41"), "city": "Tdialcity"})["id"]
    f = [{"f": "city", "o": "in", "v": ["Tdialcity"]}]; seen = api("admin", "POST", f"/lead-lists/{l}/fill", {"conds": f, "count": True})["people"]; assert seen >= 1
    r = api("admin", "POST", f"/lead-lists/{l}/fill", {"conds": f}); assert r["added"] == seen, r; assert one(k, "cardinality(alts)", f"contact_id={c}") == "1"
    assert api("admin", "POST", "/contacts/to-list", {"ids": [c], "list_id": l})["double"] == 1
    assert api("admin", "POST", f"/campaigns/{k}/people", {"filter": f})["fit"] == seen; drop("contacts", c)
    e = api("admin", "POST", "/r/campaign_contacts", {"name": "By hand", "phone": num("44"), "list_id": l, "alts": [num("41")]})["id"]; assert sql(f"SELECT campaign_id FROM campaign_contacts WHERE id={e}") == str(k)

def t_outcome():
    "The outcome of an agent: call again in a week, or never again on any number"
    quiet(); again = api("admin", "POST", "/r/dispositions", {"name": "T not now", "kind": "neutral", "again_minutes": 10080})["id"]; never = sql("SELECT id FROM dispositions WHERE company_id=1 AND kind='dnc' LIMIT 1")
    k = camp("outcome", "progressive", max_attempts=3); a, b = num("47"), num("47"); l = lst(k, "o", script="Hello from the list"); load(l, [f"A,{a},,,"]); state("bilal", "available"); start(k)
    try:
        c = int(wait("the agent talks", lambda: calls(k, "max(id)", "connected_at IS NOT NULL AND ended_at IS NULL"), 50)); v = next(x for x in api("admin", "GET", "/floor")["calls"] if x["id"] == c); assert v["list_id"] == l, v
        assert next(x for x in api("bilal", "GET", "/desk")["campaigns"] if x["id"] == k)["scripts"][str(l)] == "Hello from the list"
        act("bilal", c, "hangup"); ended(c); api("bilal", "POST", f"/calls/{c}/wrapup", {"disposition_id": again, "notes": "", "done": True}); assert one(k, "status||(next_attempt_at>now()+interval '6 days')") == "pendingtrue", one(k, "status,next_attempt_at")
        if never:
            load(l, [f"B,{b},{num('41')},,"]); state("bilal", "available"); start(k); c = int(wait("the agent talks again", lambda: calls(k, "max(id)", f"id>{c} AND connected_at IS NOT NULL AND ended_at IS NULL"), 50))
            act("bilal", c, "hangup"); ended(c); api("bilal", "POST", f"/calls/{c}/wrapup", {"disposition_id": int(never), "notes": "", "done": True}); assert one(k, "status", f"phone='{intl(b)}'") == "dnc"; sql(f"DELETE FROM dnc WHERE phone='{intl(b)}'")
    finally: stop(k); state("bilal", "offline"); drop("dispositions", again)

def t_preview():
    "Preview: the agent sees the person and all numbers, and the call counts for the number they chose"
    quiet(); k = camp("preview", "preview", alt_mode="next"); a, b = num("41"), num("47"); l = lst(k, "p"); load(l, [f"A,{a},{b},Lahore,7"]); start(k); state("bilal", "available"); n = last_id()
    e = api("bilal", "POST", f"/desk/preview/{k}"); assert e["phone"] == intl(a) and e["others"] == [intl(b)] and e["vars"]["City"] == "Lahore" and e["list_id"] == l, e
    api("bilal", "POST", "/desk/dial", {"number": e["others"][0]}); c = new_call(n); status(c, "talking"); assert sql(f"SELECT campaign_id||','||list_id||','||lead_id FROM calls WHERE id={c}") == f"{k},{l},{e['id']}"
    act("bilal", c, "hangup"); ended(c); wait("the result", lambda: one(k, "status||result||calls") == "doneanswered1", 15); stop(k); state("bilal", "offline")

def t_reports():
    "List report, caller ID report, and a do-not-call list from a file"
    r = api("admin", "GET", "/reports/lists?range=today"); assert r["totals"]["calls"] > 0 and r["rows"] and r["tries"] and r["series"], r
    r = api("admin", "GET", "/reports/callers?range=7d"); assert r["totals"]["numbers"] > 0 and r["rows"], r
    n = num("99"); r = api("admin", "POST", "/dnc/import", {"csv": f"phone,why\n{n},asked us\n{n},twice\nzz,", "map": {"phone": "phone", "reason": "why"}}); assert r["added"] == 1 and len(r["problems"]) == 2, r
    sql(f"DELETE FROM dnc WHERE phone='{intl(n)}'")
    for who in ("ayesha",): code, _ = api(who, "GET", "/reports/lists", ok=False); assert code == 403, code

def clean():
    for c in made: api("admin", "POST", f"/campaigns/{c}/act/pause", ok=False)
    time.sleep(1); sql("DELETE FROM campaigns WHERE company_id=1 AND name LIKE 'T %'"); sql("DELETE FROM dial_lists WHERE company_id=1 AND name LIKE 'T %'"); sql("DELETE FROM dial_rules WHERE company_id=1 AND name='T rule'"); sql("DELETE FROM dnc WHERE company_id=1 AND reason='test'")

if __name__ == "__main__":
    names = sys.argv[1:] or [k[2:] for k in globals() if k.startswith("t_")]
    setup(); Q = int(sql("SELECT id FROM queues WHERE company_id=1 AND name='Sales'")); FL = int(sql("SELECT id FROM flows WHERE company_id=1 AND name='Sale announcement'")); bad = 0
    for n in names:
        f = globals()["t_" + n]; t = time.time()
        try: f(); print(f"PASS {n:10} {time.time()-t:5.1f}s  {f.__doc__}", flush=True)
        except Exception as e: bad += 1; print(f"FAIL {n:10} line {e.__traceback__.tb_next.tb_lineno if e.__traceback__.tb_next else e.__traceback__.tb_lineno} {type(e).__name__}: {str(e)[:900]}", flush=True)
    clean(); quiet(); api("admin", "GET", "/home")
    for e in api("admin", "GET", "/r/extensions")["rows"]:
        if e["number"] in ("101", "102", "103"): api("admin", "PATCH", f"/r/extensions/{e['id']}", {"kind": "webrtc"})
    sys.exit(bad > 0)
