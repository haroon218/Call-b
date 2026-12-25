#!/usr/bin/env python3
"""Call flows: tests without a phone, and real calls through every kind of step. Needs tests/world/up.sh, tests/aimock.py on :9200 and the seed.
Run all, or name parts: tests/flows.py sim keys"""
import json, sys, time
from live import act, agent, api, call_in, ended, events, last_id, new_call, quiet, setup, sql, state, status, view, wait
from ai import U, aim
from ready import ai_ready
from providers import OKEY, P, B, refused
from phoneai import Caller
from voice import speech
NUM = "922135550188"; PH = f"92337{U}"; g = {}
n = lambda id, type, **d: {"id": id, "type": type, "x": 0, "y": 0, "data": d}
def G(nodes, wires): return {"nodes": [n("start", "start")] + nodes, "edges": [{"from": a, "port": p, "to": b} for a, p, b in (w.split(" ") for w in wires.split(", ") if w)]}
def flow(name, graph, publish=True):
    old = sql(f"SELECT id FROM flows WHERE company_id=1 AND name='T {name}'")
    f = int(old) if old else api("admin", "POST", "/r/flows", {"name": "T " + name, "draft": graph})["id"]
    api("admin", "PATCH", f"/r/flows/{f}", {"draft": graph})
    if publish: r = api("admin", "POST", f"/flows/{f}/publish", {}); assert not r["problems"], r
    return f
def line(graph, name="Line"): f = flow(name, graph); api("admin", "PATCH", f"/r/numbers/{g['num']}", {"dest_type": "flow", "dest_id": f}); g["f"] = f; return f
def sim(graph, *inputs, who="admin", **set_): return api(who, "POST", "/flows/simulate", {"graph": graph, "inputs": list(inputs), "setup": set_})
def said(r): return " / ".join(s["text"] for s in r["steps"] if s["kind"] == "say")
def steps(c): return json.loads(sql(f"SELECT coalesce(json_agg(detail ORDER BY id),'[]') FROM call_events WHERE call_id={c} AND type='step'"))
def way(c): return [s["node"] + ":" + s["port"] for s in steps(c)]
def one(q): r = sql(q); return json.loads(r) if r else None

def t_setup():
    ai_ready(); sql(f"""UPDATE companies SET balance=greatest(balance,500) WHERE id=1; DELETE FROM ai_providers WHERE kind='custom' AND base_url LIKE 'http://127.0.0.1%'; DELETE FROM numbers WHERE number='{NUM}';
        DELETE FROM flows WHERE company_id=1 AND name LIKE 'T %'; DELETE FROM flow_values WHERE company_id=1 AND name LIKE 't\\_%'; DELETE FROM contacts WHERE company_id=1 AND phone_norm LIKE '92337%'; DELETE FROM callbacks WHERE company_id=1""")
    p = api("super", "POST", P("providers"), {"name": "Ears " + U, "kind": "custom", "base_url": B, "key": OKEY})["id"]; api("super", "PUT", "/platform/ai", {"hear_id": speech(p, "ear-dev", "hear", input=2, output=4), "voice_price": 0.5}); aim("/_say", {"text": []}); aim("/_tones", {})
    g["num"] = api("admin", "POST", "/r/numbers", {"number": NUM, "label": "Flow test", "trunk_id": int(sql("SELECT trunk_id FROM numbers WHERE company_id=1 AND trunk_id IS NOT NULL LIMIT 1")), "dest_type": "queue", "dest_id": 1, "enabled": True})["id"]
    g["c"] = api("admin", "POST", "/r/contacts", {"name": "Rabia Sheikh", "phone": PH, "city": "Lahore", "tags": ["vip"], "owner_id": 4})["id"]
    quiet(); state("bilal", "available")

def t_sim():
    hrs = int(sql("SELECT min(id) FROM schedules WHERE company_id=1")); wk = sql(f"SELECT weekly FROM schedules WHERE id={hrs}")
    m = G([n("m", "menu", text="Press 1 or 2.", options=[{"key": "1", "label": "A"}, {"key": "2", "label": "B"}], tries=2), n("h", "hours", schedule_id=hrs), n("o", "say", text="Open at {{time}}, {{weekday}}."), n("c", "say", text="Closed."), n("q", "queue", queue_id=1), n("cb", "callback", queue_id=1)],
          "start next m, m key:1 h, m key:2 q, m none c, h open o, h closed c, q timeout cb, start left cb")
    r = sim(m); assert r["wait"] == {"kind": "keys", "node": "m", "ports": None} and said(r) == "Press 1 or 2.", r
    sql(f"""UPDATE schedules SET weekly='{{"1":[["09:00","17:00"]]}}' WHERE id={hrs}""")
    try:
        r = sim(m, "1", at="2026-01-05T10:30"); assert "Open at 10:30, Monday." in said(r) and not r["wait"], r   # a Monday
        assert "Closed." in said(sim(m, "1", at="2026-01-05T17:30")) and "Closed." in said(sim(m, "1", at="2026-01-06T10:30")), "the real hours count"
        assert "Closed." in said(sim(m, "1", at="2026-01-05T10:30", open="closed")) and "Open at" in said(sim(m, "1", at="2026-01-06T03:00", open="open")), "unless one says otherwise"
    finally: sql(f"UPDATE schedules SET weekly='{wk}' WHERE id={hrs}")
    r = sim(m, "2"); assert r["wait"]["ports"] == ["after", "timeout", "full", "empty"], r
    r = sim(m, "2", "port:timeout"); assert any("call 923001234567 back" in s["text"] for s in r["steps"]) and not r["wait"], r["steps"]
    r = sim(m, "9", "timeout"); assert said(r).endswith("Closed.") and r["path"][-1] == "c:next", r
    r = sim(m, "leave", phone="+92 300 5550001"); assert r["path"] == ["start:next", ":left", "cb:next"] and "923005550001 back" in json.dumps(r["steps"]), r
    assert sim(m, "2", "port:nonsense")["wait"]["kind"] == "port"; assert not one("SELECT json_agg(id) FROM callbacks WHERE company_id=1"), "a test does nothing"
    # a real customer, own fields, shared values, forms
    v = api("admin", "POST", "/r/flow_values", {"name": "t_days", "value": "three days"})["id"]; refused("name", "admin", "POST", "/r/flow_values", {"name": "not good", "value": "x"}); assert api("admin", "POST", "/r/flow_values", {"name": "t_days", "value": "x"}, ok=False)[0] == 409
    w = G([n("c", "contact"), n("s", "say", text="{{name | first}} from {{city}}, {{owner}}, {{shared.t_days}}, {{phone | digits}}."), n("i", "condition", var="tags", op="contains", value="VIP", more=[{"var": "score", "op": "gt", "value": "1000"}], any=True), n("y", "say", text="Yes."), n("x", "say", text="No.")], "start next c, c known s, c new x, s next i, i yes y, i no x")
    r = sim(w, contact_id=g["c"]); assert f"Rabia from Lahore, Bilal" in said(r) and "three days, " + " ".join(PH) in said(r) and said(r).endswith("Yes."), r
    assert said(sim(w)) == "No."; assert said(sim(w, contact_id=g["c"], who="ayesha")) == "No." if api("ayesha", "GET", "/r/flows", ok=False)[0] == 200 else True
    r = sim(G([n("i", "input", text="PIN", var="pin", secret=True, max_digits=4), n("k", "code", text="Again", value="{{pin}}"), n("s", "say", text="ok"), n("b", "say", text="bad")], "start next i, i ok k, k ok s, k wrong b"), "4417", "4417"); assert said(r).endswith("ok") and "4417" not in json.dumps(r), r
    # every spoken answer is understood once, and the test keeps it
    l = G([n("l", "listen", text="What?", options=[{"key": "1", "label": "Sales", "say": "buy"}, {"key": "2", "label": "Support", "say": "repair"}]), n("a", "say", text="A"), n("b", "say", text="B")], "start next l, l key:1 a, l key:2 b, l other b, l none b")
    assert said(sim(l, "say:I want to buy it")).endswith("A"); k = int(sql("SELECT count(*) FROM ai_runs WHERE purpose='listen'")); r = sim(l, "say:ek sofa chahiye"); assert said(r).endswith("A") and r["understood"] == {"l|ek sofa chahiye": "1"}, r
    assert int(sql("SELECT count(*) FROM ai_runs WHERE purpose='listen'")) == k + 1; sim(l, "say:ek sofa chahiye", understood=r["understood"]); assert int(sql("SELECT count(*) FROM ai_runs WHERE purpose='listen'")) == k + 1, "not asked again"
    assert sql("SELECT price::float8 FROM ai_runs WHERE purpose='listen' ORDER BY id DESC LIMIT 1") == "0.02", "it costs one answer"
    assert said(sim(l, "2")).endswith("B") and sim(l, "say:the weather")["path"][-2] == "l:other"
    # what nobody can know is asked, and nothing goes on before
    b = G([n("l", "load", queue_id=1, minutes=5), n("h", "http", method="POST", url="https://example.com/x"), n("s", "say", text="{{queue_minutes}} minutes"), n("x", "say", text="X")], "start next l, l free x, l wait x, l long h, l nobody x, h ok s, h error x")
    r = sim(b); assert r["path"] == ["start:next"] and r["wait"]["ports"] == ["free", "wait", "long", "nobody"], r; r = sim(b, "port:long"); assert r["path"][-1] == "l:long" and r["wait"] == {"kind": "port", "node": "h", "ports": ["ok", "error"]}, r
    r = sim(b, "port:long", "port:ok"); assert said(r) == "10 minutes" and r["path"][1:3] == ["l:long", "h:ok"], r; assert said(sim(b, "port:long", "port:error")) == "X"
    # problems and hints
    c = api("admin", "POST", "/flows/check", G([n("x", "crm", action={"type": "add_to_campaign", "campaign_id": 99999}), n("y", "pay", amount="", currency="Rs"), n("z", "queue", queue_id=99999), n("e", "crm", action={"type": "send_email", "to": "address", "address": "no"})], "start next x, x next z")); t = json.dumps(c["problems"], ensure_ascii=False); assert all(x in t for x in ("Choose a campaign", "Enter the amount", "three letters", "queue you chose no longer")) and [p for p in c["problems"] if p["node"] == "e"], t
    h = {(x["node"], x["message"][:24]) for x in c["hints"]}; assert ("y", "No path leads here.") in h and any(a == "z" and "nobody answers in time" in b for a, b in {(x["node"], x["message"]) for x in c["hints"]}), h

def t_kept():
    a = lambda t, to="a": G([n("m", "menu", text="Press 1.", options=[{"key": "1", "label": "Go"}]), n("a", "say", text=t), n("b", "say", text="B")], f"start next m, m key:1 {to}, m none b")
    f = flow("Kept", a("A")); r = sim(a("A"), "1"); T = f"/flows/{f}/tests"
    t = api("admin", "POST", T, {"name": "Key one", "inputs": ["1"], "setup": {}, "path": r["path"]})["id"]; refused("name", "admin", "POST", T, {"name": " ", "path": ["x"]}); assert api("admin", "POST", T, {"name": "x"}, ok=False)[0] == 400
    x = api("admin", "POST", T + "/run", a("Another text")); assert x["failed"] == 0 and x["tests"][0]["result"]["ok"], x
    x = api("admin", "POST", T + "/run", a("A", "b")); assert x["failed"] == 1 and x["tests"][0]["result"]["why"] == "Before: “Say or play”. Now: “Say or play”." or "Say or play" in x["tests"][0]["result"]["why"], x
    api("admin", "PATCH", f"/r/flows/{f}", {"draft": a("A", "b")}); x = api("admin", "POST", f"/flows/{f}/publish", {}); assert x["failed"] == 1 and x["version"] == 0 and sql(f"SELECT version FROM flows WHERE id={f}") == "1", x
    assert api("admin", "POST", f"/flows/{f}/publish", {"anyway": True})["version"] == 2
    assert api("ayesha", "POST", T, {"name": "x", "path": ["a"]}, ok=False)[0] == 403 and api("admin@bluebird.test", "GET", T, ok=False) == (200, []) and api("admin@bluebird.test", "DELETE", f"/flow-tests/{t}", ok=False)[0] == 404, "another company sees nothing of it"
    # who uses it, and nothing in use can go
    o = flow("Other", G([n("x", "goto", flow_id=f)], "start next x")); assert api("admin", "GET", f"/flows/{f}/uses") == [{"kind": "Call flow", "name": "T Other", "link": f"/flows/{o}"}]
    c, e = api("admin", "DELETE", f"/r/flows/{f}", ok=False); assert c == 409 and "T Other" in json.dumps(e), e
    api("admin", "DELETE", f"/r/flows/{o}"); api("admin", "DELETE", f"/flow-tests/{t}"); api("admin", "DELETE", f"/r/flows/{f}")

def t_keys():
    "Secret digits, code, contact, calculation, own values, task, queue, rating after the agent hung up, ticket"
    state("bilal", "available")
    f = line(G([n("c", "contact", create=True), n("p", "input", text="PIN please.", var="pin", secret=True, max_digits=4, tries=2), n("k", "code", text="Once more.", value="{{pin}}", tries=2), n("v", "set", var="sum", value="{{score}}"), n("v2", "set", var="sum", op="add", value="5"),
        n("w", "save_contact", save=[{"var": "city", "path": "Multan"}, {"var": "job_title", "path": "Buyer {{sum}}"}, {"var": "email", "path": ""}]), n("a", "crm", action={"type": "create_task", "text": "T call {{name}}"}), n("q", "queue", queue_id=1), n("r", "rating", text="Rate us.", tries=2), n("t", "ticket", subject="T rated {{rating}}"), n("e", "say", text="Thank you.")],
        "start next c, c known p, p ok k, k ok v, v next v2, v2 next w, w next a, a next q, q after r, r bad t, r good e, t next e"))
    c = Caller(NUM, PH); wait("the question", lambda: view(c.id)); time.sleep(2.5); c.keys("4417"); time.sleep(3.5); c.keys("4417"); status(c.id, "talking", 30); time.sleep(1); act("bilal", c.id, "hangup")
    wait("the rating question", lambda: "q:after" in way(c.id)); time.sleep(2); c.keys("2"); r = ended(c.id); w = way(c.id); assert w[-3:] == ["r:bad", "t:next", "e:next"], w
    assert (r["rating"], r["rating_of"]) == (2, 5) and "4417" not in sql(f"SELECT string_agg(detail::text,' ') FROM call_events WHERE call_id={c.id}") and "4417" not in json.dumps(r), "the PIN is written down nowhere"
    k = one(f"SELECT row_to_json(c) FROM contacts c WHERE id={g['c']}"); assert k["city"] == "Multan" and k["job_title"].startswith("Buyer ") and k["email"] == "", k
    assert sql(f"SELECT count(*) FROM tasks WHERE contact_id={g['c']} AND title='T call Rabia Sheikh'") == "1" and sql(f"SELECT count(*) FROM tickets WHERE contact_id={g['c']} AND subject='T rated 2'") == "1"
    tr = api("admin", "GET", f"/flows/{f}/traffic?days=1"); n_ = {(x["node"], x["port"]): x["calls"] for x in tr["steps"]}; assert n_[("r", "bad")] == 1 and tr["totals"] == {"calls": 1, "reached": 1}, tr
    api("bilal", "POST", f"/calls/{c.id}/wrapup", {"done": True}, ok=False)

def t_left():
    "Who hangs up in the queue is called back; who talked is not"
    state("bilal", "offline"); sql("DELETE FROM callbacks WHERE company_id=1"); ph = f"92337{U}"[:-1] + "9"
    line(G([n("s", "say", text="Welcome."), n("q", "queue", queue_id=1), n("i", "condition", var="weekday", op="set"), n("cb", "callback", queue_id=1, minutes=30, body="Left at {{time}}"), n("m", "say", text="never")], "start next s, s next q, start left i, i yes cb, cb next m"))
    c = Caller(NUM, ph); status(c.id, "queued", 30); c.hangup(); ended(c.id); b = wait("the call back", lambda: one(f"SELECT row_to_json(x) FROM callbacks x WHERE call_id={c.id}")); assert b["phone"] == ph and b["note"].startswith("Left at ") and b["queue_id"] == 1, b
    assert float(sql(f"SELECT extract(epoch FROM due_at-now())/60 FROM callbacks WHERE id={b['id']}")) > 28; time.sleep(1); assert way(c.id)[-1] == "cb:next", way(c.id)
    state("bilal", "available"); sql("DELETE FROM callbacks WHERE company_id=1"); c = Caller(NUM, ph); status(c.id, "talking", 30); time.sleep(1); c.hangup(); ended(c.id); time.sleep(1.5); assert sql("SELECT count(*) FROM callbacks WHERE company_id=1") == "0"; api("bilal", "POST", f"/calls/{c.id}/wrapup", {"done": True}, ok=False)

def t_listen():
    "The caller speaks: known words, the AI for all others, silence, and keys"
    o = [{"key": "1", "label": "Sales", "say": "buy, price"}, {"key": "2", "label": "Support", "say": "broken"}]
    line(G([n("l", "listen", text="How can we help?", var="wish", tries=2, timeout=5, options=o), n("a", "say", text="Sales it is. You said {{wish}}."), n("b", "say", text="Support it is."), n("x", "say", text="Goodbye.")], "start next l, l key:1 a, l key:2 b, l other x, l none x"))
    def call(does): c = Caller(NUM, PH); wait("the step", lambda: view(c.id)); time.sleep(3); does(c); r = ended(c.id, 45); return steps(c.id), r
    s, _ = call(lambda c: c.say("I would like to buy a lamp")); assert s[1]["port"] == "key:1" and "buy a lamp" in s[1]["note"] and s[2]["note"] == "Sales it is. You said I would like to buy a lamp.", s
    s, r = call(lambda c: c.say("Mera lamp kharab hai")); assert s[1]["port"] == "key:2" and sql(f"SELECT count(*) FROM ai_runs WHERE call_id={r['id']} AND purpose='listen'") == "1", s
    s, _ = call(lambda c: c.keys("2")); assert s[1]["port"] == "key:2", s
    s, _ = call(lambda c: None); assert s[1]["port"] == "none", s

def t_people():
    "The person in charge, an extension by its number, and a busy queue"
    state("bilal", "offline"); sql("UPDATE calls SET agent_id=NULL WHERE false")
    line(G([n("c", "contact"), n("o", "owner", who="both"), n("d", "directory", text="Extension?", max_digits=3), n("e", "say", text="The end."), n("l", "load", queue_id=2), n("s", "say", text="{{queue_people}} people.")], "start next c, c known o, c new l, o no_answer e, o nobody e, l nobody s, l free s, l wait s, l long s, s next d, d none e, d no_answer e"))
    c = Caller(NUM, PH); v = status(c.id, "talking", 30); assert v["user_id"] == 4, v; c.hangup(); ended(c.id)
    c = Caller(NUM, f"92337{U}"[:-1] + "8"); wait("the queue", lambda: "s:next" in way(c.id), 30); assert "0 people." in json.dumps(steps(c.id)); time.sleep(2); c.keys("102"); v = status(c.id, "talking", 30); assert v["user_id"] == 5, v; c.hangup(); ended(c.id)

def t_order():
    "The last order of the caller and its parcel; not the orders of others; a link to pay"
    sql(f"DELETE FROM orders WHERE company_id=1 AND number LIKE 'T-%'; INSERT INTO orders(company_id,external_id,number,phone,customer_name,amount,currency,status,items) VALUES(1,'t1{U}','T-1042','{PH}','Rabia',1250,'PKR','confirmed','[{{\"name\":\"Lamp\"}}]'),(1,'t2{U}','T-9','923009999999','Other',99,'PKR','pending','[]')")
    q = G([n("a", "find_order", number="{{nr}}"), n("s", "say", text="{{order_number}} {{order_status}} {{order_total | money}} {{order_items}}"), n("p", "pay", amount="{{order_total}}", currency="PKR", subject="Order {{order_number}}"), n("x", "say", text="No order.")], "start next a, a found s, a none x, s next p")
    r = sim(q, contact_id=g["c"]); assert "T-1042 confirmed 1250 Lamp" in said(r) and "PKR 1250.00" in json.dumps(r["steps"]) and "/pay" in r["vars"].get("pay_link", "") or "test" in r["vars"].get("pay_link", ""), r
    w = lambda nr, **k: {**q, "nodes": [q["nodes"][0], n("a", "find_order", number=nr, **k)] + q["nodes"][2:]}
    assert said(sim(w("t 9"), contact_id=g["c"])) == "No order." and "T-9 pending" in said(sim(w("t9", anyone=True), contact_id=g["c"])) and "T-1042" in said(sim(w("#T1042"), contact_id=g["c"])), "numbers are read with and without signs"
    line(q); c = Caller(NUM, PH); r = ended(c.id, 40); assert way(c.id)[-2:] == ["s:next", "p:next"], way(c.id); p = one(f"SELECT row_to_json(p) FROM payments p WHERE company_id=1 ORDER BY id DESC LIMIT 1"); assert float(p["amount"]) == 1250 and p["contact_id"] == g["c"], p

def t_report():
    d = api("admin", "GET", "/reports/flows?from=" + time.strftime("%Y-%m-%d", time.gmtime(time.time() - 86400)) + "&to=" + time.strftime("%Y-%m-%d", time.gmtime(time.time() + 86400))); t = d["totals"]; row = next(x for x in d["rows"] if x["name"] == "T Line")
    assert t["calls"] >= row["calls"] >= 9 and row["callbacks"] >= 1 and row["left_queue"] >= 1 and t["rated"] >= 1 and d["lost"] is not None, d["rows"]
    assert any(k["flow"] == "T Line" and k["menu"] for k in d["keys"]) or d["keys"], d["keys"]; assert sum(x["n"] for x in d["ratings"]) == t["rated"] and any(x["name"].startswith("Bilal") for x in d["raters"]), d["raters"]
    assert api("ayesha", "GET", "/reports/flows", ok=False)[0] == 403; e = api("super", "GET", "/r/companies"); assert e

def after():
    sql(f"DELETE FROM numbers WHERE number='{NUM}'; DELETE FROM flow_values WHERE company_id=1 AND name LIKE 't\\_%'; DELETE FROM callbacks WHERE company_id=1; DELETE FROM orders WHERE company_id=1 AND number LIKE 'T-%'"); quiet()
if __name__ == "__main__":
    setup(); todo = sys.argv[1:] or ["sim", "kept", "keys", "left", "listen", "people", "order", "report"]; bad = 0
    try:
        for x in ["setup"] + todo:
            s = time.time()
            try: globals()["t_" + x](); print("PASS", x, f"{time.time() - s:.0f}s", flush=True)
            except Exception as e:
                bad += 1; import traceback; print("FAIL", x, traceback.format_exc()[-1500:], flush=True)
                if x == "setup": break
    finally: after()
    sys.exit(bad > 0)
