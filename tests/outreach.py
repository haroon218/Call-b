#!/usr/bin/env python3
"""Email, SMS and robo call campaigns, reminders, campaigns on demand, landing pages: from the group of people to the report.
Needs mailmock :9600, smsmock :9700 and for the calls tests/world/up.sh. sms, demand, reminder, price and robo share the SMS service of the company: never run them side by side. Usage: python3 tests/outreach.py [name ...]"""
import json, random, re, sys, time, traceback, urllib.error, urllib.parse, urllib.request
from live import api, http_, sql, wait, quiet, setup, last_id, new_call, ended, state, status, BASE
from mail import got, SRV
from providers import refused
U = str(int(time.time()))[-7:]; seq = [random.randrange(90000)]; T = "o" + U
RECIPE = {"method": "POST", "url": "http://127.0.0.1:9700/v1/messages", "body": '{"to":"{{to}}","from":"{{from}}","text":"{{text}}","hook":"{{hook_url}}"}', "id_path": "data.id", "hook_id_path": "MessageSid", "hook_state_path": "MessageStatus", "delivered": ["delivered"], "failed": ["failed", "undelivered"], "from_path": "From", "text_path": "Body"}
def sms(path, d=None): return json.loads(urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:9700" + path, json.dumps(d or {}).encode(), {"Content-Type": "application/json"})).read())
def texts(to): return [t for t in sms("/_state")["texts"] if t["to"].lstrip("+") == to]
def num(end="11"): seq[0] += 1; return f"92302{seq[0] % 100000:05d}{end}"
def person(tag=T, end="11", mail=True, **k):
    p = num(end); e = f"p{p}@shop.test" if mail else ""; return api("admin", "POST", "/r/contacts", {"name": "Omar Test" + p[-5:], "phone": "+" + p, "email": e, "tags": [tag], **k})["id"], p, e
GROUPS = {}
def group(tag):
    if tag not in GROUPS: GROUPS[tag] = api("admin", "POST", "/r/segments", {"name": f"{U} {tag}", "match": "all", "rules": [{"field": "tag", "op": "is", "value": tag}]})["id"]
    return GROUPS[tag]
def camp(channel, content, **k): return api("admin", "POST", "/r/outreach", {"name": f"{U} {k.pop('name', channel)}", "channel": channel, "from_hour": 0, "to_hour": 24, "content": content, **k})["id"]
def go(n, act="start", ok=True): return api("admin", "POST", f"/outreach/{n}/act/{act}", {}, ok=ok)
def rec(n, c, col="status"): return sql(f"SELECT {col} FROM outreach_people WHERE outreach_id={n} AND contact_id={c} AND turn NOT LIKE 'test%' ORDER BY id DESC LIMIT 1")
def st(n): return sql(f"SELECT status FROM outreach WHERE id={n}")
def stats(n): return api("admin", "GET", f"/r/outreach/{n}")["stats"]
class Stay(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a): return None
def visit(url, agent="Mozilla/5.0"):
    try: r = urllib.request.build_opener(Stay).open(urllib.request.Request(url, headers={"User-Agent": agent})); return r.status, r.read().decode("utf-8", "replace"), ""
    except urllib.error.HTTPError as e: return e.code, "", e.headers.get("Location", "")
def local(u): return re.sub(r"^https?://[^/]+", BASE, u)
MAIL = {"subject": "Hello {{first_name}}", "preview": "Look", "blocks": [{"type": "heading", "text": "New lamps"}, {"type": "text", "text": "Dear {{name}},\n\n**All** lamps <script>x</script>"}, {"type": "button", "text": "See them", "url": "https://northwind.example.com/lamps?a=1&b=2"}, {"type": "line"}]}

def t_email():
    t = T + "e"; a, pa, ea = person(t); b, pb, eb = person(t); c, pc, ec = person(t, mail=False); sql(f"UPDATE contacts SET email_off_at=now() WHERE id={b}")
    n = camp("email", MAIL, segment_id=group(t)); r = api("admin", "GET", f"/outreach/{n}/reach"); assert r["people"] == 3 and r["reach"] == 1, r
    v = api("admin", "POST", "/outreach-preview", {"channel": "email", "content": MAIL}); assert v["subject"] == "Hello Ayesha" and "<script>x" not in v["html"] and "New lamps" in v["html"], v
    # a test first: it goes to one address and counts for nothing
    k = api("admin", "POST", f"/outreach/{n}/test", {"to": f"try{U}@northwind.test"})["id"]; got(f"try{U}@northwind.test", "Hello"); assert api("admin", "GET", f"/outreach-people/{k}")["status"] == "sent" and stats(n)["total"] == 0
    go(n); m = got(ea, "Hello Omar"); wait("the campaign", lambda: st(n) == "finished"); s = stats(n); assert s["sent"] == 1 and s["total"] == 1, s
    h = m["html"]; assert "<script>" not in h and "<strong>All</strong>" in h.replace("<b>", "<strong>").replace("</b>", "</strong>"), h; assert any(x.lower() == "list-unsubscribe" for x in m["head"]), m["head"]
    dot = re.search(r'src="([^"]+/dot\.gif)"', h).group(1); assert visit(local(dot))[0] == 200 and stats(n)["opened"] == 1
    link = next(x.replace("&amp;", "&") for x in re.findall(r'href="([^"]+)"', h) if re.search(r"/e/[^/]+/\d+$", x)); code, _, to = visit(local(link)); assert code == 302 and to.startswith("https://northwind.example.com/lamps?a=1&b=2"), (code, to)
    assert stats(n)["clicked"] == 1 and api("admin", "GET", f"/r/outreach_links?f.outreach_id={n}")["rows"][0]["people"] == 1
    assert visit(BASE + "/e/nothing/1")[0] in (302, 404) and visit(local(link)[:-1] + "99")[0] in (302, 404)
    # the link at the end
    stop = next(x.replace("&amp;", "&") for x in re.findall(r'href="([^"]+)"', h) if "/stop-emails/" in x); assert visit(local(stop))[0] == 200 and not sql(f"SELECT email_off_at FROM contacts WHERE id={a}"), "looking is not leaving"
    u = urllib.parse.urlsplit(stop); assert http_("POST", u.path + ("?" + u.query if u.query else ""), b"", {"Content-Type": "application/x-www-form-urlencoded"})[0] == 200 and sql(f"SELECT email_off_at IS NOT NULL FROM contacts WHERE id={a}") == "t" and stats(n)["stopped"] == 1
    assert any(x["id"] == a for x in api("admin", "GET", f"/unsubscribed?q=p{pa}")["rows"]); r = api("admin", "GET", "/reports/email?range=7d"); x = next(x for x in r["rows"] if x["id"] == n); assert x["sent"] == 1 and x["clicked"] == 1 and x["stopped"] == 1 and r["totals"]["sent"] >= 1 and r["links"], x
    bad = camp("email", {"subject": "", "blocks": []}, segment_id=group(t + "x")); refused("subject", "admin", "POST", f"/outreach/{bad}/act/start", {}); api("admin", "PATCH", f"/r/outreach/{bad}", {"content": {**MAIL, "blocks": [{"type": "button", "text": "x", "url": "javascript:alert(1)"}]}}); refused("blocks", "admin", "POST", f"/outreach/{bad}/act/start", {})

def t_test():
    t = T + "ab"; ps = [person(t) for _ in range(6)]; n = camp("email", {**MAIL, "subject": "First " + U, "subject_b": "Second " + U}, segment_id=group(t), test_share=70, test_hours=1); go(n)
    sent = lambda: int(sql(f"SELECT count(*) FROM outreach_people WHERE outreach_id={n} AND status='sent'")); wait("the test", lambda: sent() == 4); assert sql(f"SELECT string_agg(variant,'' ORDER BY variant) FROM outreach_people WHERE outreach_id={n}") == "aabb" and st(n) == "running"
    wait("the time of the decision", lambda: sql(f"SELECT 1 FROM outreach WHERE id={n} AND test_until>now()")); time.sleep(3); assert sent() == 4, "the rest waits"
    sql(f"UPDATE outreach_people SET opened_at=now() WHERE outreach_id={n} AND variant='b'; UPDATE outreach SET test_until=now() WHERE id={n}"); wait("the rest", lambda: st(n) == "finished"); assert sql(f"SELECT winner FROM outreach WHERE id={n}") == "b" and sent() == 6
    last = sql(f"SELECT address FROM outreach_people WHERE outreach_id={n} ORDER BY sent_at DESC LIMIT 1"); got(last, "Second")

def service(**k): return api("admin", "POST", "/r/sms_services", {"name": U + " texts", "main": True, "sender": "NORTHWIND", "credentials": "Authorization: Bearer sms-key", "recipe": RECIPE, **k})["id"]
def sms_ready():
    global SVC
    if "SVC" not in globals(): SVC = service()
    return SVC

def t_sms():
    v = sms_ready(); refused("url", "admin", "POST", "/r/sms_services", {"name": "x", "recipe": {**RECIPE, "url": "http://{{to}}/x"}}); refused("body", "admin", "POST", "/r/sms_services", {"name": "x", "recipe": {**RECIPE, "body": "{}"}}); r = api("admin", "GET", f"/r/sms_services/{v}"); assert r["ready"] and "sms-key" not in json.dumps(r)
    t = T + "s"; a, pa, _ = person(t); b, pb, _ = person(t); z, pz, _ = person(t, end="0000"[:4]); d, pd, _ = person(t); sql(f"UPDATE contacts SET sms_off_at=now() WHERE id={d}")
    n = camp("sms", {"text": "Hi {{first_name}}, look: https://northwind.example.com/sale Reply STOP to stop"}, segment_id=group(t)); assert api("admin", "GET", f"/outreach/{n}/reach")["reach"] == 3
    p = api("admin", "POST", "/outreach-preview", {"channel": "sms", "content": {"text": "x" * 161}}); assert p["parts"] == 2; assert api("admin", "POST", "/outreach-preview", {"channel": "sms", "content": {"text": "اردو" * 18}})["parts"] == 2
    go(n); wait("the texts", lambda: texts(pa) and texts(pb)); x = texts(pa)[0]; assert x["text"].startswith("Hi Omar") and x["from"] == "NORTHWIND" and "/sms-hook/" in x["hook"], x
    wait("the wrong number", lambda: rec(n, z) == "failed"); assert "does not exist" in rec(n, z, "error"), rec(n, z, "error"); assert not texts(pd)
    link = re.search(r"https?://\S+/e/\S+", x["text"]).group(0); assert visit(local(link))[2].startswith("https://northwind.example.com/sale") and stats(n)["clicked"] == 1
    assert sms("/_report", {"id": x["id"], "state": "delivered"})["code"] == 200; wait("the report", lambda: rec(n, a) == "delivered"); y = texts(pb)[0]; sms("/_report", {"id": y["id"], "state": "undelivered"}); wait("the bad report", lambda: rec(n, b) == "failed")
    # what customers write back
    sms("/_in", {"hook": x["hook"], "from": "+" + pa, "text": "How much is it?"}); wait("the answer", lambda: rec(n, a, "replied_at IS NOT NULL") == "t"); assert sql(f"SELECT text FROM sms WHERE contact_id={a} AND direction='in'") == "How much is it?" and "sms" in {i["type"] for i in api("admin", "GET", f"/contacts/{a}/timeline")["items"]}
    sms("/_in", {"hook": x["hook"], "from": "+" + pa, "text": " Stop. "}); wait("the stop", lambda: sql(f"SELECT sms_off_at IS NOT NULL FROM contacts WHERE id={a}") == "t"); assert stats(n)["stopped"] == 1
    again = camp("sms", {"text": "More"}, segment_id=group(t), name="again"); assert api("admin", "GET", f"/outreach/{again}/reach")["reach"] == 2
    sms("/_in", {"hook": x["hook"], "from": "+" + pa, "text": "START"}); wait("the start", lambda: sql(f"SELECT sms_off_at IS NULL FROM contacts WHERE id={a}") == "t")
    # one text by hand, a service that is down for a moment, and what the agent may do
    sms("/_next", {"status": 500}); one = api("admin", "POST", "/sms", {"contact_id": b, "text": "By hand"})["id"]; wait("the first try", lambda: sql(f"SELECT status||tries FROM sms WHERE id={one}") == "pending1" and sql(f"SELECT error<>'' FROM sms WHERE id={one}") == "t"); sql(f"UPDATE sms SET next_at=now() WHERE id={one}"); wait("the second try", lambda: sql(f"SELECT status FROM sms WHERE id={one}") == "sent")
    r = api("admin", "GET", "/reports/sms?range=7d"); assert r["texts"]["sent"] >= 4 and r["texts"]["received"] >= 3 and any(i["id"] == n for i in r["rows"]), r["texts"]
    # other rounds: at most 1 in an hour, and never two in 3 days
    lim = camp("sms", {"text": "Slow"}, segment_id=group(t), per_hour=1, name="slow"); go(lim); wait("one text", lambda: stats(lim)["sent"] + stats(lim)["failed"] >= 1); time.sleep(5); assert stats(lim)["pending"] == 2, stats(lim)
    go(lim, "pause"); assert st(lim) == "paused"; go(lim, "stop"); assert st(lim) == "finished"
    q = camp("sms", {"text": "Quiet"}, segment_id=group(t), quiet_days=3, name="quiet"); assert api("admin", "GET", f"/outreach/{q}/reach")["reach"] < 3

def t_price():
    v = api("super", "POST", "/r/platform_sms_services", {"name": U + " platform", "sender": "SWITCH", "credentials": "Authorization: Bearer sms-key", "recipe": RECIPE, "cost": 1, "price": 3})["id"]; keep = sql("SELECT balance||' '||billing_on FROM companies WHERE id=1").split()
    try:
        assert api("admin", "GET", f"/r/platform_sms_services/{v}", ok=False)[0] in (403, 404) and api("admin", "GET", f"/r/sms_services/{v}", ok=False)[0] == 404; sql(f"UPDATE sms_services SET enabled=false WHERE company_id=1"); sql("UPDATE companies SET billing_on=true,balance=100000 WHERE id=1"); p = num()
        n = api("admin", "POST", "/sms", {"phone": "+" + p, "text": "y" * 200})["id"]; wait("the text", lambda: texts(p)); wait("the charge", lambda: sql(f"SELECT count(*) FROM ledger WHERE reference='sms:{n}'") == "1"); a, price, cost = map(float, sql(f"SELECT l.amount||' '||m.price_base||' '||m.cost_base FROM ledger l,sms m WHERE reference='sms:{n}' AND m.id={n}").split()); assert price == 6 and cost == 2 and a < 0, (a, price, cost)
        sms("/_in", {"hook": texts(p)[0]["hook"], "from": "+" + p, "text": "Who is this?"}); wait("the way back to the company", lambda: sql(f"SELECT company_id FROM sms WHERE phone='{p}' AND direction='in'") == "1")
        sql("UPDATE companies SET balance=0,credit_limit=0 WHERE id=1"); p2 = num(); n = api("admin", "POST", "/sms", {"phone": "+" + p2, "text": "Hello"})["id"]; wait("the refusal", lambda: sql(f"SELECT status FROM sms WHERE id={n}") == "failed"); assert "balance" in sql(f"SELECT error FROM sms WHERE id={n}") and not texts(p2)
    finally: sql(f"UPDATE companies SET balance={keep[0]},billing_on={keep[1]} WHERE id=1"); api("super", "DELETE", f"/r/platform_sms_services/{v}"); sql("UPDATE sms_services SET enabled=true WHERE company_id=1")

KEYS = [{"key": "1", "action": "yes", "label": "Comes", "tag": "comes" + U}, {"key": "2", "action": "sms", "label": "Wants the address", "text": "Main Boulevard, {{first_name}}"}, {"key": "3", "action": "agent", "label": "Talks"}, {"key": "9", "action": "stop", "label": "No more"}]
def calls(content=None, **k): return camp("call", {"text": "Hello {{first_name}}. We open on Sunday. Press 1 if you come, 2 for the address, 3 to talk to us.", "lang": "en", "keys": KEYS, "attempts": 1, "times": 1, **(content or {})}, **k)
def t_robo():
    sms_ready(); setup(); q = int(sql("SELECT id FROM queues WHERE company_id=1 AND name='Sales'")); state("bilal", "available"); t = T + "r"; yes, py, _ = person(t, end="43"); adr, pa, _ = person(t, end="44"); talk, pt, _ = person(t, end="45"); no, pn, _ = person(t, end="41"); dnc, pd, _ = person(t, end="43"); api("admin", "POST", "/r/dnc", {"phone": "+" + pd})
    refused("queue_id", "admin", "POST", f"/outreach/{calls(segment_id=group(t), name='no queue')}/act/start", {}); refused("content", "admin", "POST", "/r/outreach", {"name": "x", "channel": "call", "content": {"keys": [{"key": "1", "action": "yes"}, {"key": "1", "action": "no"}]}})
    n = calls({"queue_id": q}, segment_id=group(t)); assert api("admin", "GET", f"/outreach/{n}/reach")["reach"] == 4; api("admin", "PATCH", f"/r/outreach/{n}", {"from_hour": 9, "to_hour": 9}); refused("from_hour", "admin", "POST", f"/outreach/{n}/act/start", {}); api("admin", "PATCH", f"/r/outreach/{n}", {"from_hour": 0, "to_hour": 24}); go(n)
    wait("the yes", lambda: rec(n, yes, "status||choice||pressed") == "answeredyes1", 60); assert f"comes{U}" in sql(f"SELECT tags FROM contacts WHERE id={yes}")
    wait("the address", lambda: texts(pa), 60); assert texts(pa)[0]["text"] == "Main Boulevard, Omar" and rec(n, adr, "choice") == "sms"
    c = int(wait("the call that wants an agent", lambda: rec(n, talk, "call_id") if rec(n, talk, "choice") == "agent" else "", 60)); status(c, "talking", 30); assert sql(f"SELECT u.email LIKE 'bilal@%' FROM calls k JOIN users u ON u.id=k.agent_id WHERE k.id={c}") == "t"; api("bilal", "POST", f"/calls/{c}/act", {"op": "hangup", "dest": {}}); ended(c)
    wait("the busy number", lambda: rec(n, no) == "no_answer", 60); wait("the end", lambda: st(n) == "finished", 40); assert rec(n, dnc) == "" and sql(f"SELECT count(*) FROM calls WHERE to_number LIKE '%{pd}' AND started_at>now()-interval '10 minutes'") == "0"
    r = api("admin", "GET", "/reports/robo?range=7d"); assert {"Comes", "Wants the address", "Talks"} <= {x["name"] for x in r["keys"]} and r["calls"]["calls"] >= 4, r["keys"]; assert sql(f"SELECT source FROM calls WHERE id={c}") == "robo"

def t_machine():
    setup(); sms_ready(); t = T + "m"; a, pa, _ = person(t, end="46"); b, pb, _ = person(t, end="41")
    n = calls({"keys": [], "machine": "message", "machine_text": "Please call us back."}, segment_id=group(t), name="machine"); go(n); wait("the message on the machine", lambda: rec(n, a, "status||choice") == "answeredmachine", 80)
    m = calls({"keys": [], "attempts": 2, "retry_minutes": 30, "machine": "hang"}, name="again", kind="demand"); go(m); api("admin", "POST", f"/outreach/{m}/people", {"contact_id": b}); wait("the second try later", lambda: rec(m, b, "status||tries||(next_at>now()+interval '25 minutes')") == "pending1true", 60)
    sql(f"UPDATE outreach_people SET next_at=now() WHERE outreach_id={m}"); wait("the last try", lambda: rec(m, b, "status||tries") == "no_answer2", 60)
    k = calls({"keys": KEYS[3:], "text": "Press 9 to stop."}, name="stop", kind="demand"); go(k); c, pc, _ = person(end="48"); api("admin", "POST", f"/outreach/{k}/people", {"contact_id": c})
    from phoneai import Caller
    w = Caller(None); time.sleep(3); w.keys("9"); wait("no more calls", lambda: sql(f"SELECT 1 FROM dnc WHERE company_id=1 AND phone='{pc}'"), 30); wait("the end", lambda: rec(k, c, "status||choice") == "answeredstop", 30)
    assert api("admin", "POST", f"/outreach/{k}/people", {"contact_id": c}, ok=False)[0] == 409, "nobody calls them again"

def t_reminder():
    sms_ready(); a, pa, _ = person(); b, pb, _ = person(); me = int(sql("SELECT id FROM users WHERE email='admin@northwind.test'"))
    sql(f"INSERT INTO meetings(company_id,contact_id,user_id,title,starts_at,ends_at) VALUES(1,{a},{me},'Showroom {U}',now()+interval '100 minutes',now()+interval '130 minutes'),(1,{b},{me},'Later {U}',now()+interval '9 hours',now()+interval '10 hours')")
    n = camp("sms", {"text": "{{first_name}}, {{title}} is at {{time}}"}, kind="reminder", about="meeting", offset_n=2, offset_unit="hours", offset_side="before", everyone=True); go(n); past, pq, _ = person(); sql(f"INSERT INTO meetings(company_id,contact_id,user_id,title,starts_at,ends_at) VALUES(1,{past},{me},'Over {U}',now()-interval '5 minutes',now()+interval '10 minutes'); UPDATE outreach SET started_at=now()-interval '1 day' WHERE id={n}"); wait("the reminder", lambda: texts(pa), 60); assert not texts(pq), "it has begun already"; assert f"Showroom {U} is at" in texts(pa)[0]["text"] and not texts(pb), texts(pa)
    time.sleep(1); assert len(texts(pa)) == 1; refused("about", "admin", "PATCH", f"/r/outreach/{n}", {"about": "x'; DROP TABLE contacts"})
    # each year, by an own date
    if not sql("SELECT 1 FROM custom_fields WHERE company_id=1 AND entity='contacts' AND key='birthday_t'"): api("admin", "POST", "/r/custom_fields", {"entity": "contacts", "name": "Birthday t", "key": "birthday_t", "kind": "date"})
    key = sql("SELECT key FROM custom_fields WHERE company_id=1 AND entity='contacts' AND name='Birthday t'"); assert any(x["key"] == "field:" + key for x in api("admin", "GET", "/outreach-dates")["fields"]); day = sql("SELECT to_char((now() AT TIME ZONE timezone),'MM-DD') FROM companies WHERE id=1"); hour = int(sql("SELECT extract(hour FROM now() AT TIME ZONE timezone)::int FROM companies WHERE id=1")); c, pc, _ = person(); sql(f"UPDATE contacts SET custom=custom||jsonb_build_object('{key}','1988-{day}') WHERE id={c}")
    y = camp("sms", {"text": "Happy birthday {{first_name}}"}, kind="reminder", about="field:" + key, offset_n=0, offset_unit="days", at_hour=hour, yearly=True, everyone=True, name="birthday"); go(y); sql(f"UPDATE outreach SET started_at=now()-interval '1 day' WHERE id={y}"); wait("the birthday", lambda: texts(pc), 60); assert "Happy birthday" in texts(pc)[0]["text"]; go(n, "stop"); go(y, "stop")

def t_demand():
    sms_ready(); n = camp("sms", {"text": "Your code is {{code}}"}, kind="demand"); a, pa, _ = person(); assert api("admin", "POST", f"/outreach/{n}/people", {"contact_id": a}, ok=False)[0] == 409, "it is not on yet"
    go(n); k = api("admin", "POST", "/r/api_keys", {"name": U, "scopes": ["outreach"]}); key = k.get("key") or k.get("secret") or k.get("token"); H = {"Authorization": "Bearer " + key, "Content-Type": "application/json"}
    c, b = http_("POST", f"/v1/campaigns/{n}/people", {"to": "+" + pa, "values": {"code": "4711"}}, H); assert c == 200, b; i = json.loads(b)["id"]; wait("the text by the API", lambda: texts(pa)); assert texts(pa)[0]["text"] == "Your code is 4711" and wait("its state", lambda: json.loads(http_("GET", f"/v1/campaign-people/{i}", None, H)[1])["person"]["status"] == "sent")
    x, px, _ = person(); sql(f"UPDATE contacts SET sms_off_at=now() WHERE id={x}"); c, b = http_("POST", f"/v1/campaigns/{n}/people", {"to": "+" + px}, H); assert c == 409 and b"no more texts" in b, b
    p = num(); c, b = http_("POST", "/v1/sms", {"to": "+" + p, "text": "From another system"}, H); assert c == 200, b; wait("one text by the API", lambda: texts(p)); assert http_("GET", f"/v1/sms/{json.loads(b)['id']}", None, H)[0] == 200 and http_("GET", "/v1/campaigns", None, H)[0] == 200
    w = api("admin", "POST", "/r/api_keys", {"name": U + "b", "scopes": ["contacts"]}); assert http_("POST", "/v1/sms", {"to": "+" + p, "text": "x"}, {**H, "Authorization": "Bearer " + (w.get("key") or w.get("secret") or w.get("token"))})[0] == 403
    # automations and message series, without a WhatsApp number
    api("admin", "POST", "/r/automations", {"name": U, "event": "contact.created", "conditions": [{"field": "city", "op": "eq", "value": "Qq" + U}], "actions": [{"type": "send_sms", "to": "contact", "text": "Welcome {{name}}"}]}); d, pd, _ = person(city="Qq" + U); wait("the text by the automation", lambda: texts(pd)); assert "Welcome Omar" in texts(pd)[0]["text"]
    q = api("admin", "POST", "/r/sequences", {"name": U + " series", "enabled": True, "from_hour": 0, "to_hour": 24, "stop_on_reply": True, "steps": [{"type": "send_sms", "text": "Step one", "wait": 0, "unit": "minutes", "only": ""}, {"type": "send_sms", "text": "Step two", "wait": 1, "unit": "days", "only": ""}]}, ok=False); assert q[0] == 200, q; q = q[1]["id"]; e, pe, _ = person(); api("admin", "POST", f"/meta/sequences/{q}/people", {"contact_ids": [e]}); wait("the first step", lambda: texts(pe))
    sms("/_in", {"hook": texts(pe)[0]["hook"], "from": "+" + pe, "text": "Yes please"}); wait("the end of the series", lambda: sql(f"SELECT status FROM sequence_people WHERE sequence_id={q} AND contact_id={e}") == "stopped")

def t_repeat():
    sms_ready(); t = T + "w"; a, pa, _ = person(t); n = camp("sms", {"text": "Every week"}, segment_id=group(t), repeat="week", send_at=time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() - 60))); go(n); wait("the first round", lambda: len(texts(pa)) == 1); wait("the plan for the next", lambda: st(n) == "scheduled"); assert sql(f"SELECT send_at-now() BETWEEN interval '6 days' AND interval '7 days' FROM outreach WHERE id={n}") == "t"
    b, pb, _ = person(t); sql(f"UPDATE outreach SET send_at=now() WHERE id={n}; UPDATE outreach_people SET turn='2020' WHERE outreach_id={n}"); wait("the second round", lambda: len(texts(pa)) == 2 and texts(pb)); c = api("admin", "POST", f"/outreach/{n}/copy", {})["id"]; assert st(c) == "draft"; go(n, "stop")

def t_landing():
    f = sql("SELECT id FROM web_forms WHERE company_id=1 ORDER BY id LIMIT 1"); slug = "offer-" + U
    blocks = [{"type": "hero", "title": "Lamps <b>now</b>", "text": "Only this week", "button": "Ask", "url": "#form"}, {"type": "points", "items": [{"title": "Fast", "text": "Two days"}]}, {"type": "form", "title": "Ask us", "button": "Send", "thanks": "We call you."}]
    refused("slug", "admin", "POST", "/r/landing_pages", {"name": "x", "slug": "A b"}); refused("blocks", "admin", "POST", "/r/landing_pages", {"name": "x", "slug": slug, "blocks": [{"type": "button", "url": "javascript:alert(1)"}]})
    n = api("admin", "POST", "/r/landing_pages", {"name": U, "slug": slug, "title": "Lamps", "form_id": int(f), "blocks": blocks})["id"]; assert visit(BASE + "/lp/" + slug)[0] == 404, "a page that is off is not there"; api("admin", "PATCH", f"/r/landing_pages/{n}", {"enabled": True})
    c, h, _ = visit(BASE + "/lp/" + slug); assert c == 200 and "&lt;b&gt;now" in h and "Two days" in h, h[:300]; assert api("admin", "GET", f"/r/landing_pages/{n}")["visits"] == 1; assert "Two days" in api("admin", "POST", "/landing-pages/preview", {"title": "x", "form_id": int(f), "blocks": blocks})["html"]
    names = re.findall(r'<(?:input|textarea)[^>]*name="([^"]+)"', h); p = num(); v = {k: {"phone": "+" + p, "email": f"l{p}@shop.test"}.get(k, "") for k in names}; v.update({k: "Lina" for k in names if k == "name"}); c, b = http_("POST", "/lp/" + slug, urllib.parse.urlencode(v).encode(), {"Content-Type": "application/x-www-form-urlencoded"}); assert c == 200 and b"We call you." in b, (c, names, b[:400])
    assert sql(f"SELECT count(*) FROM contacts WHERE phone_norm='{p}'") == "1" and api("admin", "GET", f"/r/landing_pages/{n}")["leads"] == 1

def t_rights():
    n = int(sql("SELECT id FROM outreach WHERE company_id=1 LIMIT 1")); o = "admin@bluebird.test"; assert api(o, "GET", f"/r/outreach/{n}", ok=False)[0] in (403, 404) and api(o, "POST", f"/outreach/{n}/act/stop", {}, ok=False)[0] in (403, 404) and api(o, "POST", "/r/outreach", {"name": "x", "channel": "sms", "segment_id": 1}, ok=False)[0] in (400, 403, 404)
    assert api("ayesha", "GET", "/r/outreach", ok=False)[0] == 403 and api("ayesha", "POST", f"/outreach/{n}/act/start", {}, ok=False)[0] == 403; mods = sql("SELECT modules FROM companies WHERE id=1"); assert "outreach" in mods
    sql("UPDATE companies SET modules=array_remove(modules,'outreach') WHERE id=1")
    try: wait("the plan without it", lambda: api("admin", "GET", "/r/outreach", ok=False)[0] == 403)
    finally: sql(f"UPDATE companies SET modules='{mods}' WHERE id=1"); wait("the plan with it", lambda: api("admin", "GET", "/r/outreach", ok=False)[0] == 200) # the next tests need it

if __name__ == "__main__":
    want = sys.argv[1:]; bad = 0; sql("DELETE FROM mail_accounts WHERE company_id=1"); api("admin", "POST", "/r/mail_accounts", {"name": "Ours", "from_email": "team@northwind.test", "main": True, **SRV})
    try:
        for n, f in list(globals().items()):
            if n.startswith("t_") and (not want or n[2:] in want):
                try: s = time.time(); f(); print("PASS", n[2:], f"{time.time() - s:.0f}s", flush=True)
                except Exception as e: tb = traceback.extract_tb(e.__traceback__); bad += 1; print("FAIL", n[2:], repr(e)[:700], next((x.line for x in reversed(tb) if x.name == n), "")[:300], flush=True)
    finally: sql(f"DELETE FROM automations WHERE name='{U}'; DELETE FROM sequences WHERE name LIKE '{U}%'; DELETE FROM outreach WHERE name LIKE '%{U}%'; DELETE FROM segments WHERE name LIKE '{U}%'; DELETE FROM sms_services WHERE name LIKE '{U}%' AND NOT EXISTS (SELECT 1 FROM sms WHERE service_id=sms_services.id); DELETE FROM landing_pages WHERE name='{U}'; DELETE FROM api_keys WHERE name LIKE '{U}%'; UPDATE sms_services SET enabled=false,main=false WHERE name LIKE '{U}%'")
    sys.exit(bad > 0)
