#!/usr/bin/env python3
"""Chat flows: when they begin, questions with lists, booking a time, choosing products and ordering, words that always work, a colleague takes over, SMS, trying it out, report, rights.
Needs the mocks. Usage: python3 tests/chatflows.py [name ...]"""
import json, sys, time, traceback
from live import api, sql, wait
from providers import refused
from webchat import V, new, msgs, quiet
from workflows import graph, line_, run, runs, rows, way, U, clean as clear
LATE = {"n": 2, "unit": "hours", "tries": 2}
def flow(name, nodes, lines, trigger=None, **k): return api("admin", "POST", "/r/automations", {"name": f"{name} {U}", "event": "chat", "entity": "", "trigger": trigger or {"when": "new"}, "graph": graph(nodes, lines), **k})["id"]
def off(): sql("UPDATE automations SET enabled=false WHERE company_id=1 AND event='chat'")
def told(v): return [m for m in v.ask("hi")["messages"] if not m["me"]]
def hears(v, text, secs=15): return wait(f"“{text}”", lambda: next((m for m in reversed(told(v)[-3:]) if text in m["text"]), None), secs)
def over(a, n=1, secs=15): wait(f"{n} runs of {a} to end", lambda: len([r for r in runs(a) if r["status"] in ("done", "failed")]) >= n, secs); return run(runs(a)[0]["id"])
def btn(m): return [b["t"] for b in m.get("buttons") or []]
def tap(v, m, t): b = next(b for b in m["buttons"] if b["t"] == t); v.say(t, p=b["p"])
def visitor(x, text, **k): v = V(x); v.say(text, name=k.get("name", "Nadia Flow"), email=k.get("email", f"n{U}{time.time_ns() % 10**7}@shop.test")); return v
def talk(a, *says, **k): b = api("admin", "GET", f"/r/automations/{a}") if isinstance(a, int) else a; return api("admin", "POST", "/automations/talk", {**{f: b[f] for f in ("name", "event", "trigger", "graph", "conditions", "match") if f in b}, "says": list(says), **k})
YN = line_(("y", "Yes", {"words": ["yes", "sure"]}), ("n", "No", {"words": ["no"]}))

def t_start():
    off(); quiet(); x = new(); hello = flow("Hello", {"q": ("ask_chat", {"text": "Hello {{first_name}}! What is it about?", "answer": "choice", "ways": line_(("a", "An order", None), ("b", "Opening hours", None)), "as": "topic", **LATE}), "a": ("ask_chat", {"text": "Which order number?", "answer": "number", "as": "no", **LATE}),
        "t": ("send_chat", {"text": "Order {{ask.no}}: we look at it.", "url": "https://shop.example.com/orders/{{ask.no}}", "link_text": "See it"}), "b": ("send_chat", {"text": "We are open from 10 to 19."})}, "start>q q.w:a>a a>t q.w:b>b")
    v = visitor(x, "Good morning"); m = hears(v, "What is it about?"); assert m["text"].startswith("Hello Nadia!") and btn(m) == ["An order", "Opening hours"], m
    tap(v, m, "An order"); hears(v, "Which order number?"); v.say("number 4711 please"); m = hears(v, "Order 4711: we look at it."); assert "https://shop.example.com/orders/4711" in json.dumps(m), m; r = over(hello); assert way(r) == [("q", "ok"), ("q", "w:a"), ("a", "ok"), ("a", "ok"), ("t", "ok")] or [p for p, _ in way(r)][-1] == "t", way(r)
    assert int(sql(f"SELECT conversation_id FROM automation_runs WHERE id={r['id']}")) == v.conv()
    v.say("Thanks"); time.sleep(1.5); assert len(runs(hello)) == 1, "a flow for new chats begins once"
    # words come before everything else, quiet means after a pause, and hours count
    hours = flow("Hours", {"b": ("send_chat", {"text": "From 10 to 19 o'clock " + U})}, "start>b", {"when": "words", "words": ["hours", "open"], "how": "contains"}); v.say("When are you open?"); hears(v, "From 10 to 19 o'clock " + U); assert len(runs(hours)) == 1
    back = flow("Back", {"b": ("send_chat", {"text": "Welcome back " + U})}, "start>b", {"when": "quiet", "quiet": 24}); v.say("Hi again"); time.sleep(1.2); assert not runs(back); sql(f"UPDATE messages SET created_at=created_at-interval '30 hours' WHERE conversation_id={v.conv()}"); v.say("Hi once more"); hears(v, "Welcome back " + U)
    o = int(sql(f"INSERT INTO schedules(company_id,name,timezone,weekly) VALUES(1,'Never {U}','Asia/Karachi','{{}}') RETURNING id").split()[0]); shut = flow("Closed", {"b": ("send_chat", {"text": "We are closed " + U})}, "start>b", {"when": "any", "hours": "closed", "schedule_id": o}); opened = flow("Open", {"b": ("send_chat", {"text": "We are open " + U})}, "start>b", {"when": "any", "hours": "open", "schedule_id": o})
    v.say("Anyone?"); hears(v, "We are closed " + U); assert not runs(opened); api("admin", "PATCH", f"/r/automations/{shut}", {"trigger": {"when": "any", "accounts": [1]}}); v.say("And now?"); time.sleep(1.2); assert len(runs(shut)) == 1, "only for the chosen account"
    sql(f"DELETE FROM automations WHERE id={shut}"); sql(f"DELETE FROM automations WHERE id={opened}; DELETE FROM schedules WHERE id={o}")
    # conditions: only for those who wrote from this page
    for t, f in (({}, "trigger"), ({"when": "words"}, "trigger"), ({"when": "any", "hours": "open"}, "trigger"), ({"when": "any", "accounts": [99999999]}, "trigger")): refused(f, "admin", "POST", "/r/automations", {"name": "x" + U, "event": "chat", "entity": "", "trigger": t, "graph": graph({"b": ("send_chat", {"text": "x"})}, "start>b")})

def t_list():
    off(); quiet(); x = new(); a = flow("List", {"c": ("calc", {"value": "1", "as": "one"}), "q": ("ask_chat", {"text": "Which branch?", "answer": "list", "list": "Lahore, Karachi, Islamabad, Quetta, Multan, Peshawar, Sialkot, Hyderabad, Gujranwala, Faisalabad, Rawalpindi, Bahawalpur", "as": "branch", **LATE}), "t": ("send_chat", {"text": "You chose {{ask.branch}}."}), "z": ("send_chat", {"text": "All right, later."})}, "start>c c>q q>t q.other>z")
    v = visitor(x, "Where are you?"); m = hears(v, "Which branch?"); assert btn(m) == ["Lahore", "Karachi", "Islamabad", "Quetta", "Multan", "Peshawar", "Sialkot", "Hyderabad", "Gujranwala", "More"], m; tap(v, m, "More"); m = wait("the second page", lambda: next((m for m in reversed(told(v)) if "Bahawalpur" in btn(m)), None)); assert btn(m) == ["Faisalabad", "Rawalpindi", "Bahawalpur", "More"]
    v.say("rawalpindi"); hears(v, "You chose Rawalpindi."); w = visitor(x, "Hello"); hears(w, "Which branch?"); w.say("the sea"); hears(w, "Please choose one of these."); w.say("the mountains"); hears(w, "All right, later.")
    e = flow("None", {"q": ("ask_chat", {"text": "Which?", "answer": "list", "list": "{{nothing.here}}", **LATE}), "n": ("send_chat", {"text": "Nothing to choose " + U})}, "start>q q.none>n", {"when": "words", "words": ["empty"]}); w.say("empty"); hears(w, "Nothing to choose " + U); assert over(e)["status"] == "done"

def t_book():
    off(); quiet(); x = new(); k = api("admin", "POST", "/r/schedules", {"name": "Book " + U, "timezone": "Asia/Karachi", "weekly": {str(d): [["10:00", "12:00"]] for d in range(1, 8)}})["id"]; A = int(sql("SELECT id FROM users WHERE email='ayesha@northwind.test'")); H = int(sql("SELECT id FROM users WHERE email='hamza@northwind.test'"))
    p = api("admin", "POST", "/r/booking_pages", {"name": "Clinic " + U, "people": [A, H], "schedule_id": k, "notice_min": 0, "days": 5, "length_min": 30}); a = flow("Book", {"b": ("book", {"page_id": p["id"], "text": "Which day for your visit?", "who": "ask", **LATE}), "t": ("add_tag", {"text": "booked"}), "n": ("send_chat", {"text": "Nothing free " + U}), "o": ("send_chat", {"text": "We call you " + U})}, "start>b b>t b.none>n b.other>o")
    v = visitor(x, "I need an appointment", name="Nadia Flow"); m = hears(v, "Who would you like to see?"); assert btn(m)[0] == "Anyone" and len(btn(m)) == 3, m; who = btn(m)[1]; tap(v, m, who); m = hears(v, "Which day for your visit?"); assert 4 <= len(btn(m)) <= 6, m
    v.say("tomorrow"); m = hears(v, "Which time on"); assert btn(m) == ["10:00", "10:30", "11:00", "11:30"], m; v.say("10.30 am"); m = hears(v, "phone number?"); v.say("blue"); hears(v, "Please send a phone"); v.say("0301 " + U[:3] + " 7" + U[3:]); m = hears(v, "You are booked"); assert who in m["text"] and "/booked/" in m["text"], m
    r = over(a); b = rows(f"SELECT m.id,m.starts_at AT TIME ZONE 'Asia/Karachi' AS at,u.name AS host,m.contact_id FROM meetings m JOIN users u ON u.id=m.user_id WHERE m.id={r['vars']['meeting.id']}")[0]; assert b["host"] == who and b["at"].endswith("T10:30:00") and r["vars"]["meeting.with"] == who, b
    assert sql(f"SELECT contact_id FROM conversations WHERE id={v.conv()}") == str(b["contact_id"]) and wait("the tag", lambda: "booked" in api("admin", "GET", f"/r/contacts/{b['contact_id']}")["tags"]); assert sql(f"SELECT phone<>'' FROM contacts WHERE id={b['contact_id']}") == "t"
    # the time is gone for the next one, and somebody who is faster
    w = visitor(x, "Hello", name="Omar Flow"); m = hears(w, "Who would you"); tap(w, m, who); hears(w, "Which day for"); w.say("tomorrow"); m = hears(w, "Which time on"); assert btn(m) == ["10:00", "11:00", "11:30"], m; w.say("11:00"); hears(w, "phone number?")
    sql(f"INSERT INTO meetings(company_id,user_id,title,starts_at,ends_at,created_by) SELECT 1,user_id,'Faster {U}',starts_at+interval '30 minutes',ends_at+interval '30 minutes',user_id FROM meetings WHERE id={b['id']}"); w.say("0302 1234567"); m = hears(w, "a moment ago"); assert btn(m) == ["10:00", "11:30"], m; w.say("11:30"); hears(w, "You are booked")
    assert sql(f"SELECT count(*) FROM meetings WHERE title='Faster {U}'") == "1"; z = visitor(x, "Hi", name="Zoya Flow"); m = hears(z, "Who would you"); z.say("anyone"); hears(z, "Which day for"); [z.say(t) or hears(z, h) for t, h in (("purple", "Please choose one"), ("yellow", "Please choose one"))] if False else z.say("purple"); hears(z, "Please choose one"); z.say("yellow"); hears(z, "We call you " + U)
    # without a free time
    sql(f"UPDATE schedules SET weekly='{{}}' WHERE id={k}"); q = visitor(x, "Hello", name="Late Flow"); hears(q, "Nothing free " + U); api("admin", "PATCH", f"/r/booking_pages/{p['id']}", {"enabled": False}); f = flow("Off", {"b": ("book", {"page_id": p["id"], **LATE}), "f": ("send_chat", {"text": "Broken " + U})}, "start>b b.failed>f", {"when": "words", "words": ["broken"]}); q.say("broken"); hears(q, "Broken " + U)
    refused("graph", "admin", "POST", "/r/automations", {"name": "x" + U, "event": "chat", "entity": "", "trigger": {"when": "new"}, "graph": graph({"b": ("book", {"page_id": 99999999, **LATE})}, "start>b")})
    sql(f"DELETE FROM meetings WHERE title='Faster {U}'"); sql(f"DELETE FROM meetings WHERE page_id={p['id']}; DELETE FROM booking_pages WHERE id={p['id']}"); sql(f"DELETE FROM schedules WHERE id={k}")

def t_buy():
    off(); quiet(); x = new(); a = flow("Buy", {"c": ("choose_products", {"service_id": 1, "text": "What are you looking for?", **LATE, "tries": 3}), "n": ("ask_chat", {"text": "Which address?", "answer": "text", "as": "address", **LATE}), "p": ("ask_chat", {"text": "Your phone number?", "answer": "phone", "as": "phone", **LATE}), "s": ("ask_chat", {"text": "{{cart.text}} to {{ask.address}}. Right?", "answer": "choice", "ways": YN, **LATE}),
        "o": ("make_order", {"service_id": 1, "list": "cart.list", "on_error": "way", "values": {"name": "{{name}}", "phone": "{{ask.phone}}", "address": "{{ask.address}}", "city": "Lahore", "payment": "Cash on delivery"}}), "d": ("send_chat", {"text": "Thank you, order {{order.number}}."}), "f": ("send_chat", {"text": "That did not work: {{error.text}}"}), "e": ("send_chat", {"text": "We do not have that " + U})}, "start>c c>n n>p p>s s.w:y>o o>d o.failed>f c.none>e")
    v = visitor(x, "I want to buy something"); m = hears(v, "What are you looking for?"); assert set(btn(m)) >= {"Dining", "Lamps", "Sofas", "Textiles"}, m; v.say("lamp"); m = hears(v, "Which one do you like?"); assert "Arc floor lamp" in json.dumps(m) and "18,500" in m["text"], m; v.say("1"); m = hears(v, "How many"); v.say("400"); hears(v, "There are only"); v.say("2")
    m = hears(v, "2 × Arc floor lamp"); assert "37,000" in m["text"] and btn(m) == ["That is all", "Add something"], m; tap(v, m, "Add something"); m = hears(v, "What are you looking for?"); tap(v, m, "Textiles"); m = hears(v, "Which one"); v.say("cushion pair"); m = hears(v, "Cushion pair"); wait("the colours", lambda: any("Navy" in btn(m) for m in told(v)[-2:])); v.say("navy"); hears(v, "How many"); v.say("one"); m = hears(v, "1 × Cushion pair (Navy)")
    assert "41,500" in m["text"], m; v.say("that is all"); hears(v, "Which address?"); v.say("12 Canal Road, Block B"); hears(v, "Your phone number?"); v.say("0303" + U + "1"); m = hears(v, "Right?"); assert "2 × Arc floor lamp, 1 × Cushion pair (Navy)" in m["text"]; v.say("yes"); hears(v, "Thank you, order", 25); r = over(a)
    o = rows(f"SELECT amount AS total,items,conversation_id FROM chat_orders WHERE id={r['vars']['order.id']}")[0] if rows(f"SELECT 1 AS x FROM chat_orders WHERE id={r['vars'].get('order.id') or 0}") else None; assert o and float(o["total"]) >= 41500 and o["conversation_id"] == v.conv(), (o, r["vars"])
    # the first words already say what, one product is enough, and nothing found
    b = flow("Fast", {"c": ("choose_products", {"service_id": 1, "value": "{{text}}", "one": True, **LATE}), "d": ("send_chat", {"text": "Chosen: {{cart.text}} / {{cart.count}}"}), "e": ("send_chat", {"text": "We do not have that " + U})}, "start>c c>d c.none>e", {"when": "words", "words": ["lamp", "rocket"], "how": "contains"}); v.say("floor lamp"); m = hears(v, "Which one"); v.say("arc floor lamp"); hears(v, "How many"); v.say("3"); hears(v, "Chosen: 3 × Arc floor lamp")
    v.say("rocket"); hears(v, "What are you looking for?"); v.say("a spaceship"); hears(v, "I found nothing"); v.say("unobtainium"); hears(v, "We do not have that " + U) if LATE["tries"] == 2 else None
    refused("graph", "admin", "POST", "/r/automations", {"name": "x" + U, "event": "chat", "entity": "", "trigger": {"when": "new"}, "graph": graph({"c": ("choose_products", {"service_id": 2, **LATE})}, "start>c")})

def t_details():
    """The questions of a chat service, asked without an AI: an order that goes the whole way, a booking of the service, a request."""
    off(); quiet(); x = new(); a = flow("Whole order", {"c": ("choose_products", {"service_id": 1, "value": "lamp", "one": True, **LATE}), "d": ("ask_details", {"service_id": 1, "phrases": {"q.city": "Which city is it?"}, **LATE}), "s": ("ask_chat", {"text": "{{cart.text}}\n{{form.text}}\nRight?", "answer": "choice", "ways": YN, **LATE}), "o": ("make_order", {"service_id": 1, "list": "cart.list", "full": True, "on_error": "way"}), "f": ("send_chat", {"text": "That did not work: {{error.text}}"})}, "start>c c>d d>s s.w:y>o o.failed>f")
    v = visitor(x, "I want a lamp"); hears(v, "Which one"); v.say("1"); hears(v, "How many"); v.say("2"); hears(v, "phone number?"); v.say("0304" + U + "1"); hears(v, "Address?"); v.say("5 Mall Road"); hears(v, "Which city is it?"); v.say("Lahore"); m = hears(v, "Payment?"); assert btn(m) == ["Cash on delivery", "Bank transfer"], m; v.say("gold"); hears(v, "Please choose one"); v.say("cash on delivery")
    m = hears(v, "Right?"); assert "Name: Nadia Flow" in m["text"] and "City: Lahore" in m["text"] and "Payment: Cash on delivery" in m["text"], m; v.say("yes"); r = over(a, secs=25); o = rows(f"SELECT status,data,service_id,conversation_id,contact_id FROM chat_orders WHERE id={r['vars']['order.id']}")[0]; assert o["data"]["city"] == "Lahore" and o["conversation_id"] == v.conv() and o["contact_id"], o
    assert r["vars"]["order.number"] in json.dumps(told(v)[-1:]) or "placed" in json.dumps(told(v)[-2:]).lower() or "thank" in json.dumps(told(v)[-2:]).lower(), told(v)[-2:]; assert sql(f"SELECT count(*) FROM chat_drafts WHERE conversation_id={v.conv()}") == "0"
    b = flow("Visit", {"d": ("ask_details", {"service_id": 2, **LATE}), "o": ("make_order", {"service_id": 2, "on_error": "way"}), "t": ("send_chat", {"text": "See you, {{form.day}} at {{form.time}}."}), "f": ("send_chat", {"text": "That did not work: {{error.text}}"})}, "start>d d>o o>t o.failed>f", {"when": "words", "words": ["visit"]})
    v.say("visit"); m = hears(v, "day"); day = btn(m)[0]; tap(v, m, day); m = hears(v, "time"); at = btn(m)[0]; v.say("3 o'clock in the night"); hears(v, "Please send a time"); tap(v, m, at); n = 0
    while n < 8 and not any("See you" in m["text"] or "did not work" in m["text"] for m in told(v)[-2:]): # whatever else this service asks for
        n += 1; m = told(v)[-1]; v.say(btn(m)[0] if btn(m) else "2"); time.sleep(.5)
    m = hears(v, "See you"); r = over(b); o = rows(f"SELECT kind,starts_at AT TIME ZONE 'Asia/Karachi' AS at,data FROM chat_orders WHERE id={r['vars']['order.id']}")[0]; assert o["kind"] == "booking" and o["at"][11:16] == at == o["data"]["time"], o
    w = visitor(x, "visit", name="Omar Flow"); sql(f"UPDATE chat_services SET places=1 WHERE id=2") if False else None

def t_people():
    off(); quiet(); x = new(); a = flow("Words", {"q": ("ask_chat", {"text": "First question?", "answer": "text", "as": "one", **LATE}), "w": ("ask_chat", {"text": "Second question after {{ask.one}}?", "answer": "text", "as": "two", **LATE}), "t": ("send_chat", {"text": "Done."})}, "start>q q>w w>t", {"when": "new", "restart": ["menu", "start again"], "human": ["agent", "person"], "human_text": "A colleague will answer you soon."})
    v = visitor(x, "Hello"); hears(v, "First question?"); v.say("red"); hears(v, "Second question after red?"); v.say("Menu"); wait("the new start", lambda: [r["status"] for r in runs(a)] == ["waiting", "stopped"]); v.say("green"); hears(v, "Second question after green?"); v.say("AGENT"); hears(v, "A colleague will answer you soon.")
    time.sleep(.5); assert runs(a)[0]["status"] == "stopped"; c = api("admin", "GET", f"/inbox/{v.conv()}"); assert json.dumps(c).count("wants to talk to a person") >= 1, "the team sees why"; v.say("menu"); time.sleep(1); assert len(runs(a)) == 2, "the words work only while it talks"
    # a colleague writes: the flow is silent
    w = visitor(x, "Hi"); hears(w, "First question?"); api("ayesha", "POST", f"/inbox/{w.conv()}/messages", {"text": "I can help you myself."}); wait("the end of the flow", lambda: runs(a)[0]["status"] == "stopped"); w.say("blue"); time.sleep(1.5); assert not any("Second" in m["text"] for m in told(w)); r = run(runs(a)[0]["id"]); assert "colleague" in r["log"][-1]["text"], r["log"]
    # switched off in the middle: nobody waits for ever
    z = visitor(x, "Hi"); hears(z, "First question?"); api("admin", "PATCH", f"/r/automations/{a}", {"enabled": False}); z.say("pink"); time.sleep(1.2); assert not any("Second" in m["text"] for m in told(z))

def t_rules():
    """Beside the other ways to answer: fixed answers and the AI stay silent while a flow talks."""
    off(); quiet(); x = new(); k = api("admin", "POST", "/r/chat_rules", {"name": "Fixed " + U, "kind": "keyword", "words": ["price"], "answer": "Our price list " + U}); a = flow("Talks", {"q": ("ask_chat", {"text": "Your name?", "answer": "text", "as": "one", **LATE}), "t": ("send_chat", {"text": "Hello {{ask.one}}!"})}, "start>q q>t", {"when": "new"})
    v = visitor(x, "Hello"); hears(v, "Your name?"); v.say("price"); hears(v, "Hello price!"); assert not any("price list" in m["text"] for m in told(v)); v.say("price"); hears(v, "Our price list " + U); w = visitor(x, "price"); hears(w, "Our price list " + U) if not runs(a)[1:] else hears(w, "Your name?"); sql(f"DELETE FROM chat_rules WHERE name='Fixed {U}'")

def t_sms():
    from outreach import sms, sms_ready, texts, num
    off(); quiet(); sms_ready(); sms("/_reset"); ph = num("45"); hook = api("admin", "GET", "/r/sms_services?size=5")["rows"][0]; cid = api("admin", "POST", "/r/contacts", {"name": "Sms Flow " + U, "phone": "+" + ph})["id"]
    first_ = flow("Ping", {"s": ("send_sms", {"text": "Write JOIN to take part"})}, "start>s", {"when": "any"}) if False else None
    a = flow("Sms", {"q": ("ask_chat", {"text": "Which size?", "answer": "choice", "ways": line_(("s", "Small", None), ("l", "Large", None)), "as": "size", **LATE}), "t": ("send_chat", {"text": "Noted: {{ask.size}}"})}, "start>q q>t q.w:s>t q.w:l>t", {"when": "words", "words": ["join"], "how": "exact"})
    c = api("admin", "POST", "/r/automations", {"name": "Say " + U, "event": "button", "entity": "contacts", "trigger": {"label": "Go"}, "graph": graph({"s": ("send_sms", {"text": "Write JOIN to take part"})}, "start>s")})["id"]; api("admin", "POST", f"/automations/{c}/press", {"ids": [cid]}); t = wait("the text", lambda: (texts(ph) or [None])[-1])
    sms("/_in", {"hook": t["hook"], "from": "+" + ph, "text": "Join"}); wait("the question", lambda: any("Which size?\n1 Small\n2 Large" in t["text"] for t in texts(ph))); sms("/_in", {"hook": t["hook"], "from": "+" + ph, "text": "2"}); wait("the end", lambda: any(t["text"] == "Noted: Large" for t in texts(ph)))

def t_try():
    a = flow("Try", {"q": ("ask_chat", {"text": "Shall we?", "answer": "choice", "ways": YN, "as": "go", **LATE}), "c": ("choose_products", {"service_id": 1, **LATE}), "b": ("book", {"page_id": 1, **LATE}), "t": ("send_chat", {"text": "You take {{cart.text}}"}), "n": ("add_tag", {"text": "no"})}, "start>q q.w:y>c c>t t>b q.w:n>n", enabled=False)
    r = talk(a, "Hello"); assert r["starts"] and r["waits"] and [m["who"] for m in r["talk"]] == ["me", "flow"] and r["talk"][-1]["buttons"] == ["Yes", "No"], r
    r = talk(a, "Hello", "yes", "lamp", "1", "2", "That is all", contact_id=int(sql("SELECT min(id) FROM contacts WHERE company_id=1 AND phone<>''"))); assert any(m["text"].startswith("You take 2 × Arc floor lamp") for m in r["talk"]) and r["talk"][-1].get("buttons") and r["waits"], r["talk"]
    day, n = r["talk"][-1]["buttons"][0], sql("SELECT count(*) FROM meetings"); r = talk(a, "Hello", "yes", "lamp", "1", "2", "That is all", day, "1", "Zara", "03001234567"); assert sql("SELECT count(*) FROM meetings") == n and "You are booked" in json.dumps(r["talk"]), r["talk"][-3:]
    r = talk(a, "Hello", "no"); assert not r["waits"] and r["log"][-1]["type"] == "add_tag", r["log"]; r = talk(a, "Hello", "maybe"); assert "Please choose" in r["talk"][-1]["text"]; assert not runs(a)
    for who in ("bilal", "ayesha"): assert api(who, "POST", "/automations/talk", {"says": ["x"], "graph": graph({}, "")}, ok=False)[0] == 403

def t_report():
    r = api("admin", "GET", "/reports/chat-flows?range=today"); t = r["totals"]; assert {"done", "handed", "taken", "silent", "booked", "orders", "going"} <= set(t) and r["series"], t
    off(); quiet(); x = new(); a = flow("Counted", {"q": ("ask_chat", {"text": "Your name?", "answer": "text", **LATE}), "t": ("send_chat", {"text": "Bye."})}, "start>q q>t"); v, w = visitor(x, "a"), visitor(x, "b"); hears(v, "Your name?"); hears(w, "Your name?"); v.say("Ali"); over(a); sql(f"UPDATE automation_runs SET wake_at=now() WHERE automation_id={a} AND status='waiting'"); wait("the late one", lambda: len([r for r in runs(a) if r["status"] == "done"]) == 2, 40)
    r = api("admin", "GET", "/reports/chat-flows?range=today"); f = next(f for f in r["flows"] if f["id"] == a); assert (f["runs"], f["done"], f["silent"]) == (2, 1, 1), f; l = next(s for s in r["leave"] if s["id"] == a); assert l["late"] == 1 and l["step"] == "Your name?", l
    for who in ("ayesha",): assert api(who, "GET", "/reports/chat-flows", ok=False)[0] == 403
    assert {"chat-flows", "r-chat-flows"} <= {m["key"] for m in api("admin", "GET", "/me")["menu"]} and "chat-flows" not in {m["key"] for m in api("bilal", "GET", "/me")["menu"]}

def clean():
    sql(f"DELETE FROM meetings WHERE title LIKE 'Faster {U}' OR contact_id IN (SELECT id FROM contacts WHERE email LIKE 'n{U}%')"); sql(f"DELETE FROM web_chats WHERE false") if False else None; clear(); sql(f"DELETE FROM chat_orders WHERE conversation_id IN (SELECT id FROM conversations WHERE name LIKE '% Flow' AND company_id=1)"); sql("DELETE FROM contacts WHERE company_id=1 AND (name LIKE 'Sms Flow %' OR name IN ('Nadia Flow','Omar Flow','Zoya Flow','Late Flow'))")

if __name__ == "__main__":
    todo = sys.argv[1:] or [n[2:] for n in globals() if n.startswith("t_")]; bad = 0
    was = sql("SELECT string_agg(id::text,',') FROM automations WHERE company_id=1 AND event='chat' AND enabled"); rules = sql("SELECT string_agg(id::text,',') FROM chat_rules WHERE company_id=1 AND enabled"); ais = sql("SELECT string_agg(id::text,',') FROM ai_agents WHERE company_id=1 AND enabled")
    try:
        for n in todo:
            try: globals()["t_" + n](); print("PASS", n, flush=True)
            except Exception: bad += 1; print("FAIL", n, flush=True); traceback.print_exc(limit=4)
    finally:
        clean()
        for t, l in (("automations", was), ("chat_rules", rules), ("ai_agents", ais)):
            if l: sql(f"UPDATE {t} SET enabled=true WHERE id IN ({l})")
    sys.exit(bad > 0)
