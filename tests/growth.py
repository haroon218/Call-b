#!/usr/bin/env python3
"""Customer groups, broadcasts with a test, message series and what brought sales, against the stand-in Graph API."""
import json, re, sys, time
from live import api, http_, sql, wait
from meta import hook, mock, last, wa
from chat import U, N, A, write, msgs, ext
from whatsapp import phone, con, template
W = int(A["whatsapp"]); TAG = "g" + U
def person(tag=TAG, **k):
    p = phone(); return api("admin", "POST", "/r/contacts", {"name": "Growth " + p[-3:], "phone": "+" + p, "tags": [tag], **k})["id"], p
def look(rules, match="all"): return api("admin", "POST", "/meta/segments/preview", {"match": match, "rules": rules})
def rule(f, o, v): return {"field": f, "op": o, "value": v}
def cast(**k): return api("admin", "POST", "/r/wa_broadcasts", {"name": U + " cast", "account_id": W, **k})["id"]
def go(b, act="send", ok=True): return api("admin", "POST", f"/meta/broadcasts/{b}/act/{act}", ok=ok)
def bst(b): return sql(f"SELECT status FROM wa_broadcasts WHERE id={b}")
def rec(b, p, c="status"): return sql(f"SELECT {c} FROM wa_recipients WHERE broadcast_id={b} AND phone='{p}'")
def status(e, st, **k): assert hook("whatsapp", wa({"statuses": [{"id": e, "status": st, **k}]})) == 200
def click(p):
    code = sql(f"SELECT code FROM short_links WHERE phone='{p}' AND kind='message' ORDER BY id DESC LIMIT 1")
    import urllib.request, urllib.error
    class No(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, *a): return None
    try: urllib.request.build_opener(No).open(urllib.request.Request("http://127.0.0.1:8080/l/" + code, headers={"User-Agent": "Mozilla/5.0"}))
    except urllib.error.HTTPError as e: assert e.code == 302, e.code
LINK = [{"type": "URL", "text": "Shop", "url": "https://northwind.example.com/x", "track": True}]

def t_groups():
    t = TAG + "s"; a, pa = person(t, city="Quetta", status="customer"); b, pb = person(t, city="Karachi"); mine = rule("tag", "is", t)
    names = lambda *r, m="all": sorted(x["id"] for x in look([mine, *r] if m == "all" else r, m)["rows"])
    assert names() == sorted([a, b]) and names(rule("city", "is", "quetta")) == [a] and names(rule("city", "has", "ara")) == [b] and names(rule("stage", "not", "customer")) == [b]
    assert names(rule("created", "within", "1")) == sorted([a, b]) and names(rule("created", "before", "1")) == [] and names(rule("ordered", "before", "30")) == sorted([a, b])
    sql(f"INSERT INTO chat_orders(company_id,contact_id,amount,currency) VALUES(1,{a},9000,'PKR')")
    assert names(rule("spent", "more", 9000)) == [a] and names(rule("orders", "less", 1)) == [b] and names(rule("ordered", "within", "2")) == [a]
    write(pa, "Hello"); assert names(rule("wrote", "within", "1")) == [a] and names(rule("channel", "not", "whatsapp")) == [b]
    write(pb, "STOP"); r = look([mine]); assert r["people"] == 2 and r["reach"] == 1, "who wants no offers is counted but not reachable"
    assert names(rule("offers", "is", "off")) == [b]
    # every field works, and what a person types never becomes a command
    for f, o, v in [("organization", "has", "x'); DROP TABLE contacts;--"), ("source", "is", "import"), ("owner", "is", 1), ("score", "less", 5), ("called", "within", 9), ("ad", "is", "yes"), ("ad", "is", "no"), ("form", "is", 1), ("link", "not", 1), ("label", "is", 1), ("sequence", "is", 1)] + [("broadcast", o, 1) for o in "got not read unread clicked unclicked replied quiet".split()]: look([rule(f, o, v)])
    for f, o, v in [("password", "is", 1), ("score", "more", "abc"), ("tag", "is", ""), ("broadcast", "drop", 1), ("form", "is", "1 OR 1=1")]:
        assert api("admin", "POST", "/meta/segments/preview", {"match": "all", "rules": [rule(f, o, v)]}, ok=False)[0] == 400, f
    g = api("admin", "POST", "/r/segments", {"name": U + " group", "match": "all", "rules": [mine, rule("city", "is", "Quetta")]})["id"]
    l = next(x for x in api("admin", "GET", "/meta/segments")["rows"] if x["id"] == g); assert l["people"] == 1 and l["reach"] == 1
    assert api("admin", "POST", f"/meta/segments/{g}/tag", {"tag": "vip" + U})["changed"] == 1 and f"vip{U}" in sql(f"SELECT tags FROM contacts WHERE id={a}")
    assert api("ayesha", "POST", "/meta/segments/preview", {"rules": []}, ok=False)[0] == 403
    assert api("admin", "POST", "/r/segments", {"name": U + " bad", "rules": []}, ok=False)[0] == 400

def t_broadcast():
    t = TAG + "b"; x, px = person(t); y, py = person(t); tp = template("grow", buttons=LINK)
    g = api("admin", "POST", "/r/segments", {"name": U + " cast group", "rules": [rule("tag", "is", t)]})["id"]
    b = cast(template_id=tp, segment_id=g, quiet_days=3); e = api("admin", "GET", f"/meta/broadcasts/{b}/estimate"); assert e["people"] == 2 and e["left_out"] == 0 and e["rate"] > 0 and abs(e["cost"] - 2 * e["rate"]) < 1e-9, e
    z, pz = person(t)  # joins the group before it is sent
    go(b); wait("the broadcast", lambda: bst(b) == "finished", 15); assert rec(b, pz) == "sent", "new members of the group get it"
    assert go(b, ok=False)[0] == 409 and api("admin", "PATCH", f"/r/wa_broadcasts/{b}", {"template_id": tp}, ok=False)[0] == 409
    status(rec(b, px, "external_id"), "read"); click(py); assert rec(b, px, "read_at IS NOT NULL") == "t" and rec(b, py, "clicked_at IS NOT NULL") == "t"
    ids = lambda o: sorted(q["id"] for q in look([rule("tag", "is", t), rule("broadcast", o, b)])["rows"])
    assert ids("read") == sorted([x, y]) and ids("clicked") == [y] and ids("unread") == [z] and ids("got") == sorted([x, y, z])
    # WhatsApp holds the message back for this person: a day later, not lost
    status(rec(b, pz, "external_id"), "failed", errors=[{"code": 131049, "title": "limit"}]); assert rec(b, pz, "status||tries||(retry_at>now()+interval '24 hours')") == "pending1true" and bst(b) == "sending"
    s = api("admin", "GET", f"/r/wa_broadcasts/{b}")["stats"]; assert s["later"] == 1 and s["clicked"] == 1, s
    sql(f"UPDATE wa_recipients SET retry_at=now() WHERE broadcast_id={b} AND status='pending'"); wait("the second try", lambda: bst(b) == "finished" and rec(b, pz) == "sent", 10)
    # follow-up for the ones who did not open the link; the limit per person leaves them out
    f = api("admin", "POST", f"/meta/broadcasts/{b}/again", {"who": "unclicked"}); assert f["people"] == 1; api("admin", "PATCH", f"/r/wa_broadcasts/{f['id']}", {"quiet_days": 2}); assert api("admin", "GET", f"/meta/broadcasts/{f['id']}/estimate")["left_out"] == 1
    go(f["id"]); wait("the follow-up", lambda: bst(f["id"]) == "finished", 10); assert rec(f["id"], px) == "skipped"
    assert api("admin", "POST", f"/meta/broadcasts/{b}/again", {"who": "replied"}, ok=False)[0] == 409, "nobody answered"
    # outside the hours it waits
    h = int(sql("SELECT extract(hour FROM now() AT TIME ZONE timezone)::int FROM companies WHERE id=1")); c = cast(template_id=tp, from_hour=(h + 2) % 24, to_hour=(h + 3) % 24); api("admin", "POST", f"/meta/broadcasts/{c}/recipients", {"phones": "+" + px}); go(c); time.sleep(3); assert rec(c, px) == "pending" and bst(c) == "sending"
    api("admin", "PATCH", f"/r/wa_broadcasts/{c}", {"from_hour": 0}, ok=False); go(c, "pause"); api("admin", "PATCH", f"/r/wa_broadcasts/{c}", {"from_hour": 0, "to_hour": 24}); go(c); wait("it to go out", lambda: rec(c, px) == "sent", 10)

def t_test():
    t = TAG + "t"; ps = [person(t)[1] for _ in range(10)]; ta, tb = template("one", category="UTILITY"), template("two", category="UTILITY")
    assert api("admin", "POST", "/r/wa_broadcasts", {"name": U, "account_id": W, "template_id": ta, "template_b_id": ta}, ok=False)[0] == 400
    b = cast(template_id=ta, template_b_id=tb, test_share=40, test_hours=2, test_by="read"); api("admin", "POST", f"/meta/broadcasts/{b}/recipients", {"tag": t}); go(b)
    wait("the test", lambda: sql(f"SELECT test_until IS NOT NULL FROM wa_broadcasts WHERE id={b}") == "t", 15); cnt = lambda: sql(f"SELECT string_agg(v||n,',' ORDER BY v) FROM (SELECT variant||status AS v,count(*) AS n FROM wa_recipients WHERE broadcast_id={b} GROUP BY 1) y")
    assert cnt() == "asent2,bsent2,pending6", cnt()
    status(sql(f"SELECT external_id FROM wa_recipients WHERE broadcast_id={b} AND variant='b' LIMIT 1"), "read"); time.sleep(3); assert "pending6" in cnt(), "the rest waits"
    sql(f"UPDATE wa_broadcasts SET test_until=now() WHERE id={b}"); wait("the rest", lambda: bst(b) == "finished", 15); assert sql(f"SELECT winner FROM wa_broadcasts WHERE id={b}") == "b" and sql(f"SELECT count(*) FROM wa_recipients WHERE broadcast_id={b} AND variant='b'") == "8"
    v = api("admin", "GET", f"/r/wa_broadcasts/{b}")["variants"]; assert v["a"]["sent"] == 2 and v["b"]["sent"] == 8 and v["b"]["read"] == 1, v

def series(steps, **k): return api("admin", "POST", "/r/sequences", {"name": f"{U} {k.pop('name', 'series')}", "account_id": W, "enabled": True, "from_hour": 0, "to_hour": 24, "steps": steps, **k})["id"]
def step(type, wait=0, unit="minutes", only="", **k): return {"type": type, "wait": wait, "unit": unit, "only": only, **k}
def at(q, c, col="status"): return sql(f"SELECT {col} FROM sequence_people WHERE sequence_id={q} AND contact_id={c} ORDER BY id DESC LIMIT 1")
def due(q): sql(f"UPDATE sequence_people SET next_at=now() WHERE sequence_id={q} AND status='active'")

def t_series():
    tp = template("s1", body="Hi {{1}}", examples=["Sana"], buttons=LINK); c, p = person(); d, pd = person()
    q = series([step("send_template", template_id=tp, vars=["{{name}}"]), step("add_tag", 2, "days", "clicked", text="hot" + U), step("text", 1, "hours", text="Still there, {{name}}?"), step("create_task", 1, "days", text="Call {{name}}")], stop_on_reply=False)
    assert api("admin", "POST", f"/meta/sequences/{q}/people", {"contact_ids": [c, d]})["added"] == 2 and api("admin", "POST", f"/meta/sequences/{q}/people", {"contact_ids": [c]})["added"] == 0, "never twice"
    wait("the first message", lambda: at(q, c, "step") == "1" and at(q, d, "step") == "1", 10); assert json.loads(sql(f"SELECT round(extract(epoch FROM next_at-now())/3600) FROM sequence_people WHERE sequence_id={q} AND contact_id={c}")) == 48
    click(p); due(q); wait("the second step", lambda: at(q, c, "step") == "2" and at(q, d, "step") == "2", 10); assert "hot" + U in sql(f"SELECT tags FROM contacts WHERE id={c}") and "hot" + U not in sql(f"SELECT tags FROM contacts WHERE id={d}"), "only who opened the link"
    cv = write(p, "Hello"); due(q); wait("the third step", lambda: at(q, c, "step") == "3" and at(q, d, "step") == "3", 10); assert any("Still there" in m["body"] for m in msgs(cv)), "a free text inside 24 hours"
    assert sql(f"SELECT count(*) FROM messages m JOIN conversations v ON v.id=m.conversation_id WHERE v.contact_id={d} AND m.body LIKE 'Still%'") == "0", "no free text without a window"
    due(q); wait("the end", lambda: at(q, c) == "done", 10); assert sql(f"SELECT count(*) FROM tasks WHERE contact_id={c} AND title LIKE 'Call Growth%'") == "1"
    r = api("admin", "GET", f"/r/sequences/{q}"); assert r["people"] == {"active": 0, "done": 2, "stopped": 0} and r["stats"]["sent"] == 2 and r["stats"]["clicked"] == 1, r
    assert api("admin", "POST", f"/meta/sequences/{q}/people", {"contact_ids": [c]})["added"] == 0, "once per person"
    for bad in ([], [step("fly")], [step("send_template")], [step("text", text="")], [step("stop", 9999, "days")]): assert api("admin", "POST", "/r/sequences", {"name": U + "x", "account_id": W, "steps": bad}, ok=False)[0] == 400

def t_starts():
    tp = template("s2", category="UTILITY"); say = step("send_template", 1, "days", template_id=tp, vars=[])
    a = series([say], name="tagged", start_on="event", event="contact.created", conditions=[{"field": "city", "op": "eq", "value": "Zz" + U}]); b, _ = person(city="Zz" + U); c, _ = person(city="Other")
    wait("the start by event", lambda: at(a, b) == "active", 8); assert at(a, c) == ""
    g = api("admin", "POST", "/r/segments", {"name": U + " start", "rules": [rule("tag", "is", "join" + U)]})["id"]; q = series([say], name="group", start_on="group", segment_id=g); d, pd = person("join" + U); e, pe = person("join" + U); f, pf = person("join" + U)
    wait("the start by group", lambda: all(at(q, x) == "active" for x in (d, e, f)), 70)
    write(pd, "Hi there"); wait("the stop by an answer", lambda: at(q, d, "status||why") == "stoppedThey answered", 8)
    ce = write(pe, "x"); sql(f"UPDATE sequence_people SET status='active',why='' WHERE sequence_id={q} AND contact_id={e}"); hook("whatsapp", wa({"messages": [{"from": pf, "id": ext(), "type": "text", "text": {"body": "STOP"}}]})); wait("the stop word", lambda: at(q, f) == "stopped", 8)
    i = sql(f"SELECT id FROM sequence_people WHERE sequence_id={q} AND contact_id={e}"); api("admin", "POST", f"/meta/sequences/{q}/people/{i}/stop"); assert at(q, e, "why") == "Stopped by your team"
    assert api("admin", "DELETE", f"/r/segments/{g}", ok=False)[0] in (400, 409), "a group in use cannot be deleted"
    h = series([say], name="by rule"); api("admin", "POST", "/r/automations", {"name": U, "event": "contact.created", "conditions": [{"field": "city", "op": "eq", "value": "Aa" + U}], "actions": [{"type": "start_sequence", "sequence_id": h}]}); k, _ = person(city="Aa" + U); wait("the start by an automation", lambda: at(h, k) == "active", 8)

def t_sales():
    tp = template("sale", category="UTILITY"); c, p = person(); o, po = person(); b = cast(name=U + " sold", template_id=tp); api("admin", "POST", f"/meta/broadcasts/{b}/recipients", {"phones": "+" + p}); go(b); wait("the broadcast", lambda: bst(b) == "finished", 10)
    m = api("admin", "GET", "/reports/marketing?range=7d"); before = m["money"]
    hook("whatsapp", wa({"messages": [{"from": p, "id": ext(), "type": "order", "order": {"catalog_id": "6000001", "text": "", "product_items": [{"product_retailer_id": "LAMP-1", "quantity": 2, "item_price": 100, "currency": "PKR"}]}}]}))
    write(po, "Hi"); sql(f"INSERT INTO chat_orders(company_id,contact_id,amount,currency) VALUES(1,{o},55,'PKR')")
    m = api("admin", "GET", "/reports/marketing?range=7d"); r = next(x for x in m["rows"] if x["kind"] == "broadcast" and x["ref"] == str(b)); assert r["orders"] == 1 and r["amount"] == 200 and r["replied"] == 1 and r["name"] == U + " sold", r
    assert m["money"]["all_amount"] - before["all_amount"] == 255 and m["money"]["amount"] - before["amount"] == 200, "an order without a message before it is not claimed"
    ad = phone(); hook("whatsapp", wa({"messages": [{"from": ad, "id": ext(), "type": "text", "text": {"body": "From ad"}, "referral": {"source_type": "ad", "source_id": "77" + U, "headline": "Sofa sale " + U, "ctwa_clid": "c1"}}]})); k = sql(f"SELECT id FROM contacts WHERE phone_norm='{ad}'"); sql(f"INSERT INTO chat_orders(company_id,contact_id,amount,currency) VALUES(1,{k},70,'PKR')")
    r = next(x for x in api("admin", "GET", "/reports/marketing?range=7d")["rows"] if x["ref"] == "77" + U); assert r["name"] == "Sofa sale " + U and r["amount"] == 70 and r["people"] == 1, r

if __name__ == "__main__":
    want = sys.argv[1:]; bad = 0; sql("UPDATE ai_agents SET enabled=false WHERE company_id=1; UPDATE chat_rules SET enabled=false WHERE company_id=1")
    try:
        for n, f in list(globals().items()):
            if n.startswith("t_") and (not want or n[2:] in want):
                try: f(); print("PASS", n[2:], flush=True)
                except Exception as e:
                    import traceback; bad += 1; print("FAIL", n[2:], repr(e)[:600], traceback.extract_tb(e.__traceback__)[1 if len(traceback.extract_tb(e.__traceback__)) > 1 else 0].line[:200], flush=True)
    finally: sql(f"UPDATE ai_agents SET enabled=true WHERE company_id=1; UPDATE chat_rules SET enabled=true WHERE company_id=1; DELETE FROM automations WHERE name='{U}'; DELETE FROM sequences WHERE name LIKE '{U}%'; DELETE FROM wa_broadcasts WHERE name LIKE '{U}%'; DELETE FROM segments WHERE name LIKE '{U}%'; DELETE FROM wa_templates WHERE name LIKE '%\\_{U}'; DELETE FROM contacts WHERE name LIKE 'Growth %'")
    sys.exit(bad > 0)
