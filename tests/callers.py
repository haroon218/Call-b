#!/usr/bin/env python3
"""Numbers that call: rules, tired numbers, rests by hand, limits, slow start, replacing, alerts, rights, other modules, and real calls.
Usage: python3 tests/callers.py [case ...]   SY_ENV=run/two.env works for all but phones, wait and orders."""
import json, sys, time
from live import api, sql, wait, http_, tokens, BASE
U = f"{int(time.time()) % 100000:05d}"; A, B, C = "92213" + U + "1", "92213" + U + "2", "92213" + U + "3"
OLD, TRUNK = {}, 0
RULES = {"enabled": True, "days": 7, "min_calls": 20, "low": 10, "fall": 40, "short": 50, "rest_days": 7, "longer": True, "day_calls": 0, "warm": False, "warm_calls": 30, "none": "go"}
def rules(**k): return api("admin", "PUT", "/caller-rules", {**RULES, **k})
def one(n, who="admin"): return next(x for x in api(who, "GET", "/caller-numbers")["rows"] if x["number"] == n)
def act(n, do, **k): return api("admin", "POST", f"/caller-numbers/{n}/act", {"do": do, **k})
def calls(n, good, bad, days=1, short=0, source="campaign"):
    "automatic calls of the past"
    for k, res, secs in ((good - short, "answered", 60), (short, "answered", 3), (bad, "no_answer", 0)):
        if k: sql(f"INSERT INTO calls(company_id,direction,source,from_number,to_number,status,result,started_at,answered_at,ended_at,notes) SELECT 1,'outbound','{source}','{n}','92300'||lpad(g::text,7,'0'),'ended','{res}',at,{'at' if secs else 'NULL::timestamptz'},at+interval '{secs or 20} seconds','TC' FROM (SELECT g,now()-interval '{days} days'-g*interval '1 second' AS at FROM generate_series(1,{k}) g) x")
def clear(): sql(f"DELETE FROM calls WHERE notes='TC'; DELETE FROM caller_rests WHERE number LIKE '92213{U}%'; DELETE FROM caller_states WHERE number LIKE '92213{U}%'")
def begin():
    global OLD, TRUNK
    OLD = api("admin", "GET", "/caller-rules"); clear(); TRUNK = int(sql("SELECT id FROM trunks WHERE company_id=1 AND name='Test carrier'"))
    sql(f"DELETE FROM numbers WHERE number LIKE '92213%' AND label='TC'; INSERT INTO numbers(company_id,trunk_id,number,label,dest_type,created_at) SELECT 1,{TRUNK},x,'TC','queue',now()-interval '40 days' FROM unnest(ARRAY['{A}','{B}','{C}']) x")
def end(): clear(); sql("DELETE FROM numbers WHERE label='TC'; DELETE FROM campaigns WHERE name LIKE 'TC %'; DELETE FROM alert_rules WHERE name LIKE 'TC %'; DELETE FROM automations WHERE name LIKE 'TC %'"); api("admin", "PUT", "/caller-rules", OLD)
def looked(n, state="rest"): return wait(f"{n} to be {state}", lambda: (x := one(n))["state"] == state and x, 15)

def t_rules():
    "Limits of every rule, who may change them, and a company without these modules"
    for k, v in (("days", 0), ("min_calls", 5), ("low", 95), ("fall", 96), ("short", 101), ("rest_days", 0), ("day_calls", -1), ("warm_calls", 0), ("none", "x")):
        c, e = api("admin", "PUT", "/caller-rules", {**RULES, k: v}, ok=False); assert c == 400 and e["error"]["field"] == k, (k, e)
    r = rules(low=12); assert r["low"] == 12 and api("admin", "GET", "/caller-rules")["low"] == 12
    assert api("ayesha", "PUT", "/caller-rules", RULES, ok=False)[0] == 403 and api("ayesha", "POST", f"/caller-numbers/{A}/act", {"do": "off"}, ok=False)[0] == 403
    assert api("admin", "GET", "/caller-numbers/12", ok=False)[0] == 404 and api("admin@bluebird.test", "GET", f"/caller-numbers/{A}", ok=False)[0] in (403, 404)
    keys = [m["key"] for m in api("admin@bluebird.test", "GET", "/me")["menu"]]; assert "caller-numbers" not in keys and "caller-numbers" in [m["key"] for m in api("admin", "GET", "/me")["menu"]]
def t_tired():
    "Three ways to get tired, what the team and automations hear, a rest that gets longer, and the way back"
    clear(); calls(A, 15, 15, 20); calls(A, 6, 30); calls(B, 2, 30); calls(C, 30, 2, short=20)
    at = sql("SELECT now()"); rules()
    a, b, c = looked(A), looked(B), looked(C); assert (a["why"], b["why"], c["why"]) == ("fall", "low", "short"), (a["why"], b["why"], c["why"])
    assert a["rate"] == 16.7 and a["rate_before"] == 50 and b["rate"] == 6.3 or b["rate"] == 6.2, (a, b)
    d = api("admin", "GET", f"/caller-numbers/{A}"); assert d["history"][0]["why"] == "fall" and d["instead"] not in ("", A, B, C) and sum(x["people"] for x in d["series"]) == 21 and len(d["series"]) == 42, d
    assert int(sql(f"SELECT round(extract(epoch FROM until-now())/86400) FROM caller_states WHERE number='{A}'")) == 7
    # back after its time; what was before does not count again
    sql(f"UPDATE caller_states SET until=now() WHERE number='{A}'"); rules(); a = looked(A, "ok"); assert a["calls"] == 0 and a["rate"] is None; time.sleep(1.5); assert one(A)["state"] == "ok"
    sql(f"UPDATE caller_states SET fresh_at=now()-interval '1 minute' WHERE number='{A}'"); calls(A, 0, 25, 0); rules(); looked(A); assert int(sql(f"SELECT round(extract(epoch FROM until-now())/86400) FROM caller_states WHERE number='{A}'")) == 14, "the second rest is twice as long"
    rep = api("admin", "GET", "/reports/callers?range=30d"); assert {A, B, C} <= {x["number"] for x in rep["rests"]}, rep["rests"]
def t_keep():
    "Never rest, no automatic calls, by hand, and rules that do not count"
    clear(); calls(A, 0, 40); calls(B, 0, 40); act(A, "keep"); rules(); looked(B); assert one(A)["state"] == "keep" and one(A)["tired"] == "low"
    act(B, "ok"); rules(low=0); time.sleep(1); assert one(B)["state"] == "ok"
    act(C, "rest", days=3); c = one(C); assert c["state"] == "rest" and c["why"] == "hand" and c["by_name"] == "Sana Malik" and c["rests"] == 0
    assert api("admin", "POST", f"/caller-numbers/{C}/act", {"do": "rest", "days": 0}, ok=False)[1]["error"]["field"] == "days"
    act(C, "off"); assert one(C)["state"] == "off" and sql(f"SELECT count(*) FROM caller_rests WHERE number='{C}' AND ended_at IS NULL") == "0"
    act(C, "most", most=5); assert one(C)["most"] == 5; act(C, "most", most=None); assert one(C)["most"] == 0
def t_warm():
    "A number that has rested starts slowly, and a new number too; old numbers do not"
    clear(); sql(f"UPDATE numbers SET created_at=now() WHERE number='{B}'"); act(A, "rest", days=2); rules(warm=True, warm_calls=25, day_calls=60); act(A, "ok")
    a = one(A); assert a["most"] == 25 and a["warming"], a; b = wait("the new number", lambda: (x := one(B))["warm_from"] and x, 10); assert b["most"] == 25; assert one(C)["most"] == 60 and not one(C).get("warming")
    sql(f"UPDATE caller_states SET warm_from=warm_from-1 WHERE number='{A}'"); assert one(A)["most"] == 50; sql(f"UPDATE caller_states SET warm_from=warm_from-5 WHERE number='{A}'"); assert one(A)["most"] == 60 and not one(A).get("warming")
def t_replace():
    "Another number in every campaign, list, script and shop at once"
    clear(); q = int(sql("SELECT id FROM queues WHERE company_id=1 ORDER BY id LIMIT 1")); k = api("admin", "POST", "/r/campaigns", {"name": "TC one", "mode": "power", "queue_id": q, "caller_id": A})["id"]; m = api("admin", "POST", "/r/campaigns", {"name": "TC many", "mode": "power", "queue_id": q, "callers": [A, C]})["id"]
    u = one(A)["uses"]; assert {x["name"] for x in u} == {"TC one", "TC many"}, u
    assert api("admin", "POST", f"/caller-numbers/{A}/act", {"do": "replace", "with": "123456"}, ok=False)[1]["error"]["field"] == "with"
    assert act(A, "replace", **{"with": B})["places"] == 2 and not one(A)["uses"] and sql(f"SELECT caller_id FROM campaigns WHERE id={k}") == B and sql(f"SELECT callers::text FROM campaigns WHERE id={m}") in (f"{{{B},{C}}}", f"{{{C},{B}}}")
def t_alert():
    "An alert when too few numbers may call, an automation, and the API"
    clear(); rules(); n = len([x for x in api("admin", "GET", "/caller-numbers")["rows"] if x.get("id") and x["dest_type"] != "fax" and x["state"] != "off"])
    me = int(sql("SELECT id FROM users WHERE email='admin@northwind.test'")); r = api("admin", "POST", "/r/alert_rules", {"name": "TC numbers", "what": "numbers", "most": n, "hold_seconds": 0, "tell": [me], "active": True})["id"]
    au = api("admin", "POST", "/r/automations", {"name": "TC rests", "event": "number.resting", "enabled": True, "actions": [{"type": "create_task", "text": "Look at {{number}}: {{text}}"}]}, ok=False)
    calls(A, 0, 40); rules(); looked(A); w = wait("the alert", lambda: sql(f"SELECT text FROM alerts WHERE rule_id={r} AND ended_at IS NULL"), 40); assert "may call now" in w, w
    if au[0] < 400: wait("the task", lambda: sql(f"SELECT 1 FROM tasks WHERE title LIKE 'Look at {A}%'"), 15); sql(f"DELETE FROM tasks WHERE title LIKE 'Look at {A}%'")
    else: raise AssertionError(au)
    act(A, "ok"); wait("the end of the alert", lambda: sql(f"SELECT 1 FROM alerts WHERE rule_id={r} AND ended_at IS NOT NULL"), 40)
    key = api("admin", "POST", "/r/api_keys", {"name": "TC", "scopes": ["calls"]}); c, d = http_("GET", "/v1/caller-numbers", None, {"Authorization": "Bearer " + key["key"]}); d = json.loads(d) if isinstance(d, (str, bytes)) else d; assert c == 200 and any(x["number"] == A and x["state"] == "ok" for x in d["numbers"]); api("admin", "DELETE", f"/r/api_keys/{key['id']}")
def t_speed():
    "A company with 300,000 calls in five weeks"
    clear(); sql(f"INSERT INTO calls(company_id,direction,source,from_number,to_number,status,result,started_at,ended_at,notes) SELECT 1,'outbound','campaign','{A}','923000000000','ended','no_answer',now()-g*interval '10 seconds',now(),'TC' FROM generate_series(1,300000) g; ANALYZE calls"); rules(enabled=False); t = time.time(); one(A); s = time.time() - t; print(f"   the list in {s:.1f}s"); assert s < 2.5

def camp(name, **k):
    from live import campaign
    return campaign("TC " + name, **k)
def t_phones():
    "Real calls: a resting number does not call, another one does, and the call says so"
    from live import last_id, new_call, ended, events; q = int(sql("SELECT id FROM queues WHERE company_id=1 ORDER BY id LIMIT 1"))
    clear(); rules(); sql(f"UPDATE caller_states SET state='off' WHERE company_id=1 AND number NOT IN ('{A}','{B}')"); free = [x["number"] for x in api("admin", "GET", "/caller-numbers")["rows"] if x["number"] not in (A, B) and x["state"] != "off"]
    for n in free: act(n, "off")
    try:
        act(A, "rest", days=1); k = api("admin", "POST", "/r/campaigns", {"name": "TC rest", "mode": "broadcast", "flow_id": int(sql("SELECT id FROM flows WHERE company_id=1 AND published IS NOT NULL ORDER BY id LIMIT 1")), "caller_id": A})["id"]
        a = last_id(); api("admin", "POST", f"/campaigns/{k}/test", {"phone": "923005551009", "name": "T"}); n = new_call(a, "direction='outbound'"); assert sql(f"SELECT from_number FROM calls WHERE id={n}") == B and "other_caller" in events(n), (sql(f"SELECT from_number FROM calls WHERE id={n}"), events(n)); ended(n, 90)
        st = api("admin", "GET", f"/campaigns/{k}/state"); assert any("rests" in w["text"] and B in w["text"] for w in st["why"]), st
        # all rest, and the company wants to wait
        act(B, "rest", days=1); rules(none="wait"); st = api("admin", "GET", f"/campaigns/{k}/state"); assert any(w["level"] == "bad" and "Every caller number" in w["text"] for w in st["why"]), st["why"]
        sql(f"INSERT INTO orders(company_id,external_id,number,customer_name,phone,amount,currency,template_id,next_attempt_at) SELECT 1,'TC-{U}','TC-{U}','T','923005551009',100,'PKR',(SELECT id FROM robocall_templates WHERE company_id=1 ORDER BY id LIMIT 1),now()-interval '1 minute'")
        wait("the order waits for a number", lambda: sql(f"SELECT hold FROM orders WHERE external_id='TC-{U}'") == "callers", 40); sql(f"DELETE FROM orders WHERE external_id='TC-{U}'")
        rules(none="go")
    finally:
        for n in free: act(n, "ok")
        sql("UPDATE caller_states SET state='keep' WHERE company_id=1 AND number='922135550100'; UPDATE caller_states SET state='off' WHERE company_id=1 AND number='922135550102'"); rules()

TESTS = {k[2:]: v for k, v in globals().items() if k.startswith("t_")}
begin(); bad = 0
for n in sys.argv[1:] or TESTS:
    t = time.time()
    try: print(f"{n} – {TESTS[n].__doc__}", flush=True); TESTS[n](); print(f"   ok {time.time() - t:.1f}s", flush=True)
    except Exception as e:
        import traceback; bad += 1; traceback.print_exc(limit=3); print("   FAIL", str(e)[:600], flush=True)
end(); sys.exit(bool(bad))
