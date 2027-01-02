#!/usr/bin/env python3
"""Workflows on a canvas: ways, questions in chats, by SMS and by phone, loops, ways side by side, other workflows, answers to other systems, versions, runs again. Needs the mocks. Usage: python3 tests/workflows.py [name ...]"""
import json, os, sys, time, traceback
from live import api, sql, wait, http_
from providers import refused
U = f"{(int(time.time()) * 7 + os.getpid()) % 1000000:06d}"; H = {"Content-Type": "application/json"}
uid = lambda n: int(sql(f"SELECT id FROM users WHERE email='{n}@northwind.test'"))
def clean(): sql(f"DELETE FROM automations WHERE name LIKE '%{U}%'; DELETE FROM outreach WHERE name LIKE '%{U}%'; DELETE FROM tasks WHERE title LIKE '%{U}%'; DELETE FROM callbacks WHERE note LIKE '%{U}%'; DELETE FROM tickets WHERE subject LIKE '%{U}%'; DELETE FROM flows WHERE name LIKE '%{U}%'; DELETE FROM schedules WHERE name LIKE '%{U}%'; DELETE FROM contacts WHERE name LIKE '%{U}%'")
def graph(nodes, lines):
    return {"nodes": [{"id": "start", "type": "start", "x": 0, "y": 0, "data": {}}] + [{"id": k, "type": v[0], "name": v[2] if len(v) > 2 else "", "x": 300, "y": 0, "data": v[1] if len(v) > 1 else {}} for k, v in nodes.items()],
            "edges": [{"from": a.split(".")[0], "port": (a.split(".") + ["ok"])[1], "to": b} for a, b in (l.split(">") for l in lines.split())]}
def flow(name, nodes, lines, event="button", entity="contacts", code=201, **k):
    b = {"name": f"{name} {U}", "event": event, "entity": entity, "trigger": {"label": "Go"} if event == "button" else {}, "graph": graph(nodes, lines), **k}; return api("admin", "POST", "/r/automations", b)["id"]
def runs(a): return api("admin", "GET", f"/automation-runs?automation={a}")["rows"]
def run(i): return api("admin", "GET", f"/automation-runs/{i}")
def press(a, who, **k): return api("admin", "POST", f"/automations/{a}/press", {"ids": [who], **k})
def over(a, n=1, secs=15):
    wait(f"{n} runs of {a} to end", lambda: len([r for r in runs(a) if r["status"] in ("done", "failed")]) >= n, secs); return run(runs(a)[0]["id"])
def way(r): return [(x["p"], x.get("o") or "ok") for x in r["log"]]
def person(name, **k): return api("admin", "POST", "/r/contacts", {"name": f"{name} {U}", "phone": f"0305{U}{len(name) % 10}", **k})["id"]
def tags(c): return api("admin", "GET", f"/r/contacts/{c}")["tags"]
def line_(*w): return [{"id": a, "label": b, **(c if c else {})} for a, b, c in w]
CHOICE = line_(("a", "Yes please", {"words": ["yes", "sure"]}), ("b", "No thanks", {"words": ["no"]}))
def rows(q): return json.loads(sql(f"SELECT coalesce(json_agg(x),'[]') FROM ({q}) x"))

def t_check():
    bad = lambda g, entity="contacts": api("admin", "POST", "/automations/check", {"name": "x", "event": "button", "entity": entity, "trigger": {"label": "Go"}, "graph": g})["problems"]
    assert bad(graph({"a": ("add_tag", {"text": "x"})}, "start>a")) == []
    p = bad(graph({"a": ("add_tag", {"text": ""}), "b": ("ask_chat", {"text": "", "ways": CHOICE}), "c": ("nonsense", {}), "d": ("note", {"text": "x"})}, "start>a a>b b.w:a>c")); assert {x["node"] for x in p} == {"a", "b", "c"}, p  # a box that nothing leads to is a draft
    assert bad(graph({"a": ("note", {"text": "x"}), "b": ("note", {"text": "y"})}, "start>a a>b b>a")), "a circle without an end is a mistake"
    assert bad(graph({"a": ("split", {"ways": [{"id": "a", "label": "A", "share": 50}, {"id": "b", "label": "B", "share": 20}]}), "b": ("note", {"text": "x"})}, "start>a a.w:a>b")), "the parts make a hundred"
    c, r = api("admin", "POST", "/r/automations", {"name": "Bad " + U, "event": "button", "entity": "contacts", "trigger": {"label": "Go"}, "graph": graph({"a": ("add_tag", {"text": ""})}, "start>a")}, ok=False); assert c == 400 and r["error"]["field"] == "graph", r
    a = flow("Unfinished", {"a": ("add_tag", {"text": ""})}, "start>a", enabled=False); c, r = api("admin", "PATCH", f"/r/automations/{a}", {"enabled": True}, ok=False); assert c == 400, r
    for who in ("bilal", "ayesha"): assert api(who, "POST", "/automations/check", {"graph": graph({}, "")}, ok=False)[0] == 403
    assert api("admin@bluebird.test", "GET", f"/automations/{a}/traffic", ok=False)[0] in (403, 404)

def t_ways():
    a = flow("Ways", {"c": ("choose", {"ways": [{"id": "a", "label": "Lahore", "conds": [{"f": "record:city", "o": "is", "v": "Lahore"}]}, {"id": "b", "label": "Karachi", "conds": [{"f": "record:city", "o": "is", "v": "Karachi"}]}]}), "l": ("add_tag", {"text": "north"}), "k": ("add_tag", {"text": "south"}), "o": ("add_tag", {"text": "elsewhere"}), "m": ("calc", {"how": "number", "value": "(3 + 4) * 2.5", "as": "price"}), "n": ("note", {"text": "Price {{calc.price}}"})}, "start>c c.w:a>l c.w:b>k c.other>o l>m k>m o>m m>n")
    for city, tag in (("Lahore", "north"), ("Karachi", "south"), ("Quetta", "elsewhere")):
        p = person(city, city=city); assert press(a, p)["started"] == 1; wait("the tag " + tag, lambda: tag in tags(p))
    wait("all runs", lambda: all(r["status"] == "done" for r in runs(a)) and len(runs(a)) == 3); r = run(runs(a)[0]["id"]); assert way(r)[0] == ("c", "other") and r["vars"]["calc.price"] == "17.5", r["log"]
    t = api("admin", "GET", f"/automations/{a}/traffic?days=7"); w = {(x["node"], x["port"]): x["n"] for x in t["ways"]}; assert w[("c", "w:a")] == w[("c", "w:b")] == w[("c", "other")] == 1 and w[("m", "ok")] == 3 and t["runs"]["done"] == 3, t
    # the same customer always goes the same way of a split
    s = flow("Split", {"s": ("split", {"ways": [{"id": "a", "label": "A", "share": 50}, {"id": "b", "label": "B", "share": 50}]}), "a": ("add_tag", {"text": "A"}), "b": ("add_tag", {"text": "B"})}, "start>s s.w:a>a s.w:b>b"); p = person("Same way"); [press(s, p) for _ in range(5)]; wait("five runs", lambda: len([r for r in runs(s) if r["status"] == "done"]) == 5); assert len(set(tags(p))) == 1
    ps = [person(f"Part {i}") for i in range(24)]; api("admin", "POST", f"/automations/{s}/press", {"ids": ps}); wait("24 more", lambda: len([r for r in runs(s) if r["status"] == "done"]) == 29, 30); n = sum(tags(p) == ["A"] for p in ps); assert 4 <= n <= 20, n

def t_loop():
    p = person("Loop"); 
    for i in range(3): api("admin", "POST", "/r/tasks", {"title": f"Task {i} {U}", "contact_id": p})
    a = flow("Loop", {"f": ("find", {"entity": "tasks", "mine": True, "conds": [], "limit": 10, "oldest": True}), "e": ("each", {"list": "found.list"}), "n": ("note", {"text": "{{item.number}}/{{item.of}} {{item.title}}"}), "z": ("add_tag", {"text": "looked at"}), "x": ("add_tag", {"text": "nothing"})}, "start>f f>e f.none>x e.item>n e>z")
    press(a, p); r = over(a); assert r["status"] == "done" and [x["p"] for x in r["log"]] == ["f", "e", "n", "e", "n", "e", "n", "e", "z"] and tags(p) == ["looked at"], r["log"]; said = [x["text"] for x in r["log"] if x["p"] == "n"]; assert said[0].startswith("1/3") and said[2].startswith("3/3") and U in said[1], said
    q = person("Empty"); press(a, q); over(a, 2); assert tags(q) == ["nothing"]
    t = api("admin", "POST", "/automations/try", {"name": "x", "event": "button", "entity": "contacts", "trigger": {"label": "Go"}, "row_id": p, "graph": graph({"e": ("each", {"list": "red, green, blue, white"}), "n": ("note", {"text": "{{item.value}}"})}, "start>e e.item>n")}); assert [x["text"] for x in t["log"] if x["p"] == "n"] == ["red", "green", "blue"], t

def t_fork():
    a = flow("Fork", {"f": ("fork", {"ways": [{"id": "a", "label": "One"}, {"id": "b", "label": "Two"}, {"id": "c", "label": "Three"}]}), "a": ("calc", {"value": "1", "as": "one"}), "b": ("calc", {"value": "2", "as": "two"}), "c": ("calc", {"value": "3", "as": "three"}), "j": ("join", {}), "s": ("calc", {"value": "{{calc.one}}+{{calc.two}}+{{calc.three}}", "as": "sum"}), "t": ("add_tag", {"text": "sum {{calc.sum}}"})}, "start>f f.w:a>a f.w:b>b f.w:c>c a>j b>j c>j j>s s>t")
    p = person("Fork"); press(a, p); wait("the sum", lambda: "sum 6" in tags(p)); assert tags(p) == ["sum 6"], "the ways go on together once"
    wait("no run is left", lambda: all(r["status"] == "done" for r in runs(a)))
    b = flow("Apart", {"f": ("fork", {"ways": [{"id": "a", "label": "One"}, {"id": "b", "label": "Two"}]}), "a": ("add_tag", {"text": "left"}), "w": ("wait", {"n": 1, "unit": "hours"}), "b": ("add_tag", {"text": "right"})}, "start>f f.w:a>a f.w:b>w w>b"); press(b, p); wait("the quick way", lambda: "left" in tags(p)); wait("the slow one waits", lambda: [r["status"] for r in runs(b)].count("waiting") == 1)
    w = api("admin", "GET", f"/automations/{b}/traffic?days=1")["waiting"]; assert w == [{"node": "w", "n": 1}], w; sql(f"UPDATE automation_runs SET wake_at=now() WHERE automation_id={b} AND status='waiting'"); wait("the slow way", lambda: "right" in tags(p), 40)

def t_chat():
    from webchat import V, new, msgs, quiet
    quiet(); x = new(); p = person("Chat", email=f"chat{U}@shop.test"); v = V(x); v.say("Hello", name="Chat", email=f"c{U}@shop.test"); c = v.conv(); sql(f"UPDATE conversations SET contact_id={p} WHERE id={c}")
    a = flow("Chat", {"q": ("ask_chat", {"text": "Shall we send it, {{first_name}}?", "answer": "choice", "ways": CHOICE, "as": "send", "n": 2, "unit": "hours", "tries": 2}), "d": ("ask_chat", {"text": "On which day?", "answer": "date", "as": "day", "n": 2, "unit": "hours", "tries": 2}), "t": ("create_task", {"text": "Send on {{ask.day}} " + U}), "no": ("add_tag", {"text": "said no"}), "o": ("add_tag", {"text": "other"}), "l": ("add_tag", {"text": "late"}), "h": ("hand_chat", {"who": "team", "text": "Answers something else"})}, "start>q q.w:a>d q.w:b>no q.other>o o>h q.late>l q.failed>l d>t d.other>o d.late>l")
    def ask(n): press(a, p); wait("the run waits", lambda: runs(a)[0]["status"] == "waiting" and len(runs(a)) == n); return wait("the question", lambda: next((m for m in reversed(v.ask("hi")["messages"]) if not m["me"] and m.get("buttons")), None))
    m = ask(1); assert m["text"].startswith("Shall we send it, Chat") and [b["t"] for b in m["buttons"]] == ["Yes please", "No thanks"], m
    v.say(m["buttons"][0]["t"], p=m["buttons"][0]["p"]); wait("the day", lambda: "On which day?" in json.dumps(v.ask("hi")["messages"])); v.say("blue"); wait("asked again", lambda: "Please send a day" in json.dumps(v.ask("hi")["messages"])); v.say("tomorrow"); r = over(a)
    day = sql("SELECT to_char((now() AT TIME ZONE 'Asia/Karachi')::date+1,'YYYY-MM-DD')"); assert r["vars"]["ask.send"] == "Yes please" and r["vars"]["ask.day"] == day and sql(f"SELECT count(*) FROM tasks WHERE title='Send on {day} {U}'") == "1" and way(r)[:2] == [("q", "ok"), ("q", "w:a")] or way(r), r["log"]
    ask(2); v.say("No, not now"); over(a, 2); assert "said no" in tags(p)
    ask(3); v.say("What about the colour?"); wait("once more", lambda: "Please choose one of these" in json.dumps(msgs(c)[-2:])); v.say("And the size?"); r = over(a, 3); assert "other" in tags(p) and r["vars"]["ask.text"] == "And the size?"; assert json.loads(sql(f"SELECT json_build_object('s',ai_state,'r',ai_reason) FROM conversations WHERE id={c}"))["s"] in ("handed", "off"), sql(f"SELECT ai_state||ai_reason FROM conversations WHERE id={c}")
    ask(4); sql(f"UPDATE automation_runs SET wake_at=now() WHERE automation_id={a} AND status='waiting'"); over(a, 4, 40); assert "late" in tags(p)
    q = person("No chat"); press(a, q); over(a, 5); assert tags(q) == ["late"], "there is no chat: the way that failed"
    # a run that is stopped does not take answers any more
    ask(6); i = runs(a)[0]["id"]; api("admin", "POST", f"/automation-runs/{i}/stop", {}); v.say("yes"); time.sleep(1); assert run(i)["status"] == "stopped"

def t_sms():
    from outreach import sms, sms_ready, texts
    sms_ready(); sms("/_reset"); p = person("Text"); ph = "923" + api("admin", "GET", f"/r/contacts/{p}")["phone"][2:]; a = flow("Sms", {"q": ("ask_chat", {"way": "sms", "text": "Is it about an order?", "answer": "choice", "ways": CHOICE, "as": "about", "n": 1, "unit": "hours", "tries": 1}), "y": ("add_tag", {"text": "order"}), "n": ("add_tag", {"text": "no order"})}, "start>q q.w:a>y q.w:b>n")
    press(a, p); t = wait("the text", lambda: (texts(ph) or [None])[0]); assert t["text"] == "Is it about an order?\n1 = Yes please\n2 = No thanks", t; sms("/_in", {"hook": t["hook"], "from": "+" + ph, "text": "1"}); over(a); assert tags(p) == ["order"]

def t_sub():
    b = flow("Part", {"c": ("calc", {"value": "6*7", "as": "answer"}), "n": ("note", {"text": "x"})}, "start>c c>n", event="started", entity=""); a = flow("Whole", {"s": ("start_automation", {"automation_id": b, "result": True}), "t": ("add_tag", {"text": "got {{sub.calc.answer}}"})}, "start>s s>t")
    p = person("Sub"); press(a, p); over(a); assert tags(p) == ["got 42"], run(runs(a)[0]["id"])["log"]
    api("admin", "PATCH", f"/r/automations/{a}", {"graph": graph({"s": ("start_automation", {"automation_id": b, "result": True, "on_error": "way"}), "t": ("add_tag", {"text": "fine"}), "f": ("add_tag", {"text": "broken"})}, "start>s s>t s.failed>f")}); api("admin", "PATCH", f"/r/automations/{b}", {"enabled": False}); press(a, p); over(a, 2); assert "broken" in tags(p)
    # changes are kept as versions, and a run shows the one that it went through
    v = api("admin", "GET", f"/automations/{a}/versions"); assert [x["version"] for x in v] == [2, 1], v; g = api("admin", "GET", f"/automations/{a}/versions/1"); assert [n["id"] for n in g["graph"]["nodes"]] == ["start", "s", "t"]; l = runs(a); assert [run(r["id"])["version"] for r in l] == [2, 1]

def t_web():
    a = flow("Web", {"c": ("calc", {"value": "{{a}}+{{b}}", "as": "sum"}), "w": ("answer_web", {"body": "{\"sum\": {{calc.sum}}, \"name\": \"{{name}}\"}", "code": 201})}, "start>c c>w", event="web", entity=""); u = api("admin", "GET", f"/r/automations/{a}"); hook = u["hook"] if "hook" in u else sql(f"SELECT hook FROM automations WHERE id={a}")
    c, b = http_("POST", f"/hooks/auto/{hook}", json.dumps({"a": 5, "b": 6, "name": 'Ali "the" one'}).encode(), H); assert c == 201 and json.loads(b) == {"sum": 11, "name": 'Ali "the" one'}, (c, b)

def t_again():
    a = flow("Again", {"c": ("calc", {"value": "{{contact.city}}*2", "as": "x"}), "t": ("add_tag", {"text": "x{{calc.x}}"})}, "start>c c>t"); p = person("Again", city="many"); press(a, p); r = over(a); assert r["status"] == "failed" and r["error"], r
    f = api("admin", "GET", f"/automations/{a}/traffic?days=1")["failed"]; assert f and f[0]["node"] == "c", f
    api("admin", "PATCH", f"/r/contacts/{p}", {"city": "21"}); n = api("admin", "POST", f"/automation-runs/{r['id']}/from", {"node": ""})["id"]; wait("the second try", lambda: run(n)["status"] == "done"); assert "x42" in tags(p); m = api("admin", "POST", f"/automation-runs/{n}/from", {"node": "t"})["id"]; wait("only the last box", lambda: run(m)["status"] == "done"); assert [x["p"] for x in run(m)["log"] if x.get("type") != "start"][-1:] == ["t"], run(m)["log"]
    assert api("bilal", "POST", f"/automation-runs/{n}/from", {"node": ""}, ok=False)[0] == 403

def t_queue():
    q = int(sql("SELECT id FROM queues WHERE company_id=1 AND name='Sales'")); p = person("Queue"); a = flow("Queue", {"q": ("to_queue", {"queue_id": q, "text": "Lead " + U, "minutes": 600}), "t": ("add_tag", {"text": "queued"})}, "start>q q>t"); press(a, p); over(a); r = rows(f"SELECT queue_id,contact_id,note FROM callbacks WHERE note='Lead {U}'"); assert r == [{"queue_id": q, "contact_id": p, "note": "Lead " + U}] and tags(p) == ["queued"], r
    o = int(sql(f"INSERT INTO schedules(company_id,name,timezone,weekly) VALUES(1,'Later {U}','Asia/Karachi',jsonb_build_object(to_char(now()+interval '2 days','ID'),'[[\"10:00\",\"11:00\"]]'::jsonb)) RETURNING id").split()[0]); b = flow("Open", {"w": ("wait_open", {"schedule_id": o}), "t": ("add_tag", {"text": "open now"})}, "start>w w>t"); press(b, p); wait("it waits for the hours", lambda: runs(b)[0]["status"] == "waiting"); assert sql(f"SELECT to_char(wake_at AT TIME ZONE 'Asia/Karachi','HH24:MI') FROM automation_runs WHERE automation_id={b}") == "10:00"

def t_list():
    a = flow("Listed", {"a": ("add_tag", {"text": "x"})}, "start>a"); l = api("admin", "GET", "/workflows")["rows"]; x = next(r for r in l if r["kind"] == "automation" and r["id"] == a); assert x["canvas"] and x["on"] and x["start"] == "button", x; assert {"automation", "flow"} <= {r["kind"] for r in l}
    assert any(m["key"] == "workflows" for m in api("admin", "GET", "/me")["menu"]); kinds = {r["kind"] for r in api("bilal", "GET", "/workflows")["rows"]}; assert "automation" not in kinds, kinds; c = api("ayesha", "GET", "/workflows", ok=False); assert c[0] == 403 or not c[1].get("rows"), c

def t_call():
    from outreach import num
    from live import setup
    setup(); mk = lambda end: (lambda ph: (api("admin", "POST", "/r/contacts", {"name": f"Call {end} {U}", "phone": "+" + ph})["id"], ph))(num(end)); ways = [{"id": "a", "key": "1", "label": "Order it", "say": "Thank you."}, {"id": "b", "key": "2", "label": "No", "say": "All right."}]
    a = flow("Call", {"c": ("ask_call", {"text": "Press 1 to order, 2 if not.", "lang": "en", "ways": ways, "tries": 1, "from_hour": 0, "to_hour": 24}), "y": ("add_tag", {"text": "ordered by phone"}), "n": ("add_tag", {"text": "said no"}), "z": ("add_tag", {"text": "not reached"}), "k": ("add_tag", {"text": "no key"}), "f": ("add_tag", {"text": "failed"})}, "start>c c.w:a>y c.w:b>n c.no_answer>z c.none>k c.failed>f")
    yes, _ = mk("43"); no, _ = mk("44"); away, _ = mk("41"); api("admin", "POST", f"/automations/{a}/press", {"ids": [yes, no, away]}); over(a, 3, 90); assert (tags(yes), tags(no), tags(away)) == (["ordered by phone"], ["said no"], ["not reached"]), [(r["title"], run(r["id"])["log"]) for r in runs(a)]
    r = next(r for r in (run(x["id"]) for x in runs(a)) if r["vars"].get("call.key") == "1"); assert r["vars"]["call.answer"] == "Order it" and int(r["vars"]["call.id"]) and sql(f"SELECT count(*) FROM outreach WHERE automation_id={a}") == "1"
    assert all(x["id"] != int(sql(f"SELECT id FROM outreach WHERE automation_id={a}")) for x in api("admin", "GET", "/r/outreach?size=200")["rows"]), "the calls of a box are no campaign in the list"

if __name__ == "__main__":
    todo = sys.argv[1:] or [n[2:] for n in globals() if n.startswith("t_")]; bad = 0
    try:
        for n in todo:
            try: globals()["t_" + n](); print("PASS", n, flush=True)
            except Exception: bad += 1; print("FAIL", n, flush=True); traceback.print_exc()
    finally: clean()
    sys.exit(bad > 0)
