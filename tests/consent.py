#!/usr/bin/env python3
"""Consent: topics, the choice page, a break, confirming an address, boxes in forms, only people who said yes, the record of every yes and no, import, merge, API, series, broadcasts.
Needs mailmock :9600, smsmock :9700 and metamock :9100. Uses the mail servers of the company: never beside mail.py, outreach.py, sendsafe.py. Usage: python3 tests/consent.py [name ...]"""
import http.client, json, re, sys, time, traceback, urllib.parse
from live import api, http_, sql, wait, BASE, PORT
from mail import got, SRV, box
from providers import refused
from outreach import person, group, camp, go, st, stats, num, MAIL, U, T
P = "Ct" + U
def rules(**k): api("admin", "PUT", "/consent-rules", {"need_yes": [], "page_title": "", "page_text": "", "pause": True, "confirm_subject": "", "confirm_text": "", "confirm_button": "", "confirm_again": 24, "footer": "", **k})
def topic(n, **k): return api("admin", "POST", "/r/topics", {"name": f"{P} {n}", **k})["id"]
def reach(t, ch="email", **k): return api("admin", "POST", "/outreach-reach", {"channel": ch, "segment_id": group(t) if isinstance(t, str) else t, **k})
def visit(link, **form):
    path = link[link.index("/", 8):] if link.startswith("http") else link
    c, b = http_("POST" if form else "GET", path, urllib.parse.urlencode({k: v for k, v in form.items() if v != ""}).encode() if form else None, {"Content-Type": "application/x-www-form-urlencoded", "User-Agent": "TestBrowser/1"})[:2]
    return c, b.decode()
def con(k, who="admin"): return api(who, "GET", f"/contacts/{k}/consent")
def last(k): return con(k)["record"][0]
def way(k, w): return next(x for x in con(k)["ways"] if x["way"] == w)
def links(m, word): return re.search(r'href="([^"]*/' + word + r'/[^"]+)"', m["html"]).group(1).replace("&amp;", "&")
def clean(): sql(f"DELETE FROM topics WHERE name LIKE '{P}%'; DELETE FROM consent_rules WHERE company_id=1; DELETE FROM sending_rules WHERE company_id=1; DELETE FROM web_forms WHERE name LIKE '{P}%'; DELETE FROM sequences WHERE name LIKE '{P}%'")

def t_page():
    clean(); rules(footer="Northwind <Living>\n12 Main Street"); a, b = topic("offers", about="One email a month"), topic("news", chosen_only=True); t = T + "p"; k, _, e = person(t); k2, _, e2 = person(t); g = group(t)
    n = camp("email", MAIL, segment_id=g, topic_id=a); go(n); m = got(e); assert "Northwind &lt;Living&gt;<br>12 Main Street" in m["html"], "the address is missing"; l = links(m, "my-messages"); links(m, "stop-emails")
    c, h = visit(l); assert c == 200 and f"{P} offers" in h and "One email a month" in h and "Taking" not in h and h.count("checked") >= 2, h[-1500:]
    assert visit(l[:l.index("?") - 1] + "0")[0] == 404 and visit("/my-messages/1-x")[0] == 404
    # against one topic, for the other one
    r = visit(l, act="save", email=1, sms=1, whatsapp=1, **{f"t{b}": 1}); assert r[0] == 200 and "Saved" in r[1]
    assert reach(g, topic_id=a)["reach"] == 1 and reach(g, topic_id=a)["unwanted"] == 1 and reach(g, topic_id=b)["reach"] == 1 and reach(g)["reach"] == 2
    x = con(k); assert [(o["name"][-4:], o["on"], o["said"]) for o in x["topics"] if o["name"].startswith(P)] == [("fers", False, True), ("news", True, True)] and all(w["on"] for w in x["ways"]), x
    r = [o for o in x["record"] if o["way"] == "topic" and U in o["topic"]]; assert {(o["topic"][-4:], o["yes"], o["source"]) for o in r} == {("fers", False, "page"), ("news", True, "page")} and r[0]["ip"] and r[0]["words"] == "What may we send you?", r
    n = camp("email", {**MAIL, "subject": "About offers " + U}, segment_id=g, topic_id=a); go(n); got(e2, "About offers"); wait("the end", lambda: st(n) == "finished"); assert stats(n)["total"] == 1
    # a break, the end of it, and nothing at all
    visit(l, act="save", email=1, sms=1, whatsapp=1, pause=30, **{f"t{b}": 1}); assert reach(g)["reach"] == 1 and con(k)["paused_until"] and last(k)["way"] == "pause" and "End the break" in visit(l)[1]
    visit(l, act="save", email=1, sms=1, whatsapp=1, pause=0, **{f"t{b}": 1}); assert reach(g)["reach"] == 2 and not con(k)["paused_until"] and last(k)["yes"]
    api("admin", "POST", "/r/automations", {"name": f"Safe {U}", "event": "contact.opted_out", "conditions": [{"field": "channel", "op": "eq", "value": "email"}], "actions": [{"type": "add_tag", "text": "left" + U}]})
    r = visit(l, act="none"); assert "no more messages" in r[1] and not any(w["on"] for w in con(k)["ways"]) and reach(g)["reach"] == 1 and reach(g, "sms")["reach"] == 1; wait("the automation", lambda: ("left" + U) in sql(f"SELECT tags FROM contacts WHERE id={k}")); wait("the count", lambda: sql(f"SELECT count(*) FROM outreach_people WHERE contact_id={k} AND stopped_at IS NOT NULL") == "1")
    visit(l, act="save", email=1); assert way(k, "email")["on"] and way(k, "email")["said"] and not way(k, "sms")["on"]
    # the short way in the email still works at once and leads here too
    s = links(got(e2), "stop-emails"); c, h = visit(s); assert "/my-messages/" in h; visit(s, x=1); assert not way(k2, "email")["on"] and last(k2)["source"] == "link"
    o = sql(f"SELECT count(*) FROM consents WHERE contact_id={k2}"); visit(s, x=1); assert sql(f"SELECT count(*) FROM consents WHERE contact_id={k2}") == o, "the same no twice"

def form(**k):
    n = api("admin", "POST", "/r/web_forms", {"name": f"{P} form {time.time()}", "fields": ["name", "phone", "email"], **k})["id"]; return sql(f"SELECT public_id FROM web_forms WHERE id={n}")
seat = 0
def fill(f, **v):
    global seat; seat += 1; h = http.client.HTTPConnection("127.0.0.1", PORT, source_address=(f"127.0.0.{2 + seat % 90}", 0)) # ten entries a minute from one address
    h.request("POST", "/v1/forms/" + f, json.dumps(v), {"Content-Type": "application/json", "User-Agent": "TestBrowser/1"}); q = h.getresponse(); b = q.read(); assert q.status == 200, b; return sql(f"SELECT id FROM contacts WHERE company_id=1 AND lower(email)=lower('{v['email']}') ORDER BY id DESC LIMIT 1")

def t_form():
    clean(); rules(confirm_subject="Is it you? " + U, confirm_button="Yes, me"); a = topic("offers", chosen_only=True); f = form(ask="Yes, send me offers.", ask_ways=["email", "sms"], topic_id=a, confirm=True, tag=T + "f"); g = group(T + "f")
    p = num(); e = f"form{p}@shop.test"; k = fill(f, name="Form One", phone="+" + p, email=e, _offers="1"); m = got(e, "Is it you?"); assert way(k, "email")["waiting"] and not way(k, "email")["on"] and way(k, "sms")["on"] and way(k, "sms")["said"], con(k); assert reach(g)["reach"] == 0 and reach(g)["unwanted"] == 1 and reach(g, "sms")["reach"] == 1
    assert "?" not in links(m, "confirm-email"); l = links(m, "confirm-email"); c, h = visit(l); assert c == 200 and "Yes, me" in h and way(k, "email")["waiting"], "opening the link is no yes: programs do it too"
    q = api("admin", "POST", "/r/sequences", {"name": f"{P} welcome", "enabled": True, "start_on": "event", "event": "contact.confirmed", "from_hour": 0, "to_hour": 24, "topic_id": a, "steps": [{"type": "send_email", "to": "contact", "subject": "Welcome " + U, "text": "Hi", "wait": 0, "unit": "minutes"}]})["id"]
    c, h = visit(l, yes=1); assert "is confirmed" in h and way(k, "email")["on"]; x = last(k); r = con(k)["record"]; assert any(o["way"] == "email" and o["yes"] and o["source"] == "confirm" and o["words"] == "Yes, send me offers." and P in o["detail"] for o in r) and any(o["way"] == "topic" and o["yes"] for o in r), r
    got(e, "Welcome"); assert reach(g, topic_id=a)["reach"] == 1; o = len(r); visit(l, yes=1); assert len(con(k)["record"]) == o
    fill(f, name="Form One", phone="+" + p, email=e, _offers="1"); time.sleep(1); assert sql(f"SELECT count(*) FROM emails WHERE to_email='{e}' AND kind='confirm'") == "1", "who confirmed is not asked again"
    # the box was left empty
    p = num(); e = f"form{p}@shop.test"; k = fill(f, name="No Box", phone="+" + p, email=e); assert not way(k, "email")["on"] and not way(k, "sms")["on"] and sql(f"SELECT count(*) FROM emails WHERE to_email='{e}'") == "0"
    # a customer from before stays what they were, and may confirm
    _, p, e = person(T + "f"); k = fill(f, name="Known", phone="+" + p, email=e); assert way(k, "email")["on"]; fill(f, name="Known", phone="+" + p, email=e, _offers="1"); got(e, "Is it you?"); assert way(k, "email")["on"]
    # who left comes back only after a confirmation, also when the form does not ask for it
    f2 = form(ask="Offers please", ask_ways=["email"]); _, p, e = person(T + "f"); k = sql(f"SELECT id FROM contacts WHERE email='{e}'"); api("admin", "PUT", f"/contacts/{k}/emails", {"on": False}); fill(f2, name="Back", phone="+" + p, email=e, _offers="1"); assert not way(k, "email")["on"], "a stranger could switch it on"; visit(links(got(e, "Is it you?"), "confirm-email"), yes=1); assert way(k, "email")["on"]
    # not more than three emails, whoever types the address
    p = num(); e = f"form{p}@shop.test"
    for i in range(6): k = fill(f, name="Bomb", phone="+" + p, email=e, _offers="1"); sql(f"UPDATE contacts SET email_asked_at=email_asked_at-interval '2 minutes' WHERE id={k}")
    assert sql(f"SELECT count(*) FROM emails WHERE to_email='{e}' AND kind='confirm'") == "3"
    # one more after a day, and a new address needs a new confirmation
    p = num(); e = f"form{p}@shop.test"; k = fill(f, name="Slow", phone="+" + p, email=e, _offers="1"); l = links(got(e, "Is it you?"), "confirm-email"); api("admin", "PATCH", f"/r/contacts/{k}", {"email": "x" + e}); assert visit(l)[0] == 404
    n = form(ask=""); http_("POST", "/v1/forms/" + n, json.dumps({"name": "Robot", "email": f"robot{U}@shop.test", "website": "x"}).encode(), {"Content-Type": "application/json"}); assert sql(f"SELECT count(*) FROM contacts WHERE email='robot{U}@shop.test'") == "0", "the trap for robots"
    refused("ask_ways", "admin", "POST", "/r/web_forms", {"name": P, "ask_ways": ["pigeon"]})

def t_again():
    clean(); rules(confirm_again=6, confirm_subject="Again " + U); f = form(ask="Yes", confirm=True); p = num(); e = f"form{p}@shop.test"; k = fill(f, name="Late", phone="+" + p, email=e, _offers="1"); wait("the first", lambda: sql(f"SELECT count(*) FROM emails WHERE to_email='{e}' AND status='sent'") == "1")
    sql(f"UPDATE contacts SET email_asked_at=now()-interval '7 hours' WHERE id={k}"); wait("the second", lambda: sql(f"SELECT count(*) FROM emails WHERE to_email='{e}' AND status='sent'") == "2", 75)

def t_strict():
    clean(); t = T + "s"; ps = [person(t) for _ in range(3)]; g = group(t); a = ps[0][0]
    api("admin", "PUT", f"/contacts/{a}/consent", {"way": "email", "on": True, "from": "On the phone"}); refused("from", "admin", "PUT", f"/contacts/{a}/consent", {"way": "email", "on": True}); refused("way", "admin", "PUT", f"/contacts/{a}/consent", {"way": "fax", "on": False})
    x = last(a); assert x["source"] == "team" and x["by"] and x["detail"] == "On the phone"
    assert reach(g)["reach"] == 3; rules(need_yes=["email"]); r = reach(g); assert r["reach"] == 1 and r["unwanted"] == 2 and reach(g, "sms")["reach"] == 3, r; refused("need_yes", "admin", "PUT", "/consent-rules", {"need_yes": ["fax"]})
    n = camp("email", MAIL, segment_id=g); go(n); got(ps[0][2]); wait("the end", lambda: st(n) == "finished"); assert stats(n)["total"] == 1
    # reminders and single messages on demand need no yes
    d = camp("email", {**MAIL, "subject": "On demand " + U}, kind="demand"); go(d); api("admin", "POST", f"/outreach/{d}/people", {"contact_id": ps[1][0]}); got(ps[1][2], "On demand")
    seg = lambda f, v, op="is": api("admin", "POST", "/segments/preview", {"match": "all", "rules": [{"field": "tag", "op": "is", "value": t}, {"field": f, "op": op, "value": v}]})["people"]
    q = topic("x", chosen_only=True); api("admin", "PUT", f"/contacts/{a}/consent", {"topic_id": q, "on": True, "from": "x"}); assert seg("said_yes", "email") == 1 and seg("said_yes", "email", "not") == 2 and seg("topic", q) == 1 and seg("topic", q, "not") == 2
    rules()

def t_import():
    clean(); t = T + "i"; k, p, e = person(t); api("admin", "PUT", f"/contacts/{k}/emails", {"on": False}); p2 = num(); csv = f"Name,Phone,Email\nOld,+{p},{e}\nNew,+{p2},imp{p2}@shop.test\n"; m = {"name": "Name", "phone": "Phone", "email": "Email"}
    refused("agreed_from", "admin", "POST", "/contacts/import", {"csv": csv, "map": m, "agreed": ["email"]}); r = api("admin", "POST", "/contacts/import", {"csv": csv, "map": m, "tag": t, "agreed": ["email", "sms"], "agreed_from": "Old shop 2024"}); assert r["added"] == 1 and r["updated"] == 1
    n = sql(f"SELECT id FROM contacts WHERE email='imp{p2}@shop.test'"); assert way(n, "email")["said"] and way(n, "sms")["on"] and last(n)["source"] == "import" and last(n)["detail"] == "Old shop 2024"; assert not way(k, "email")["on"] and way(k, "sms")["said"], "who left stays away"
    # joining two contacts keeps the no and the record
    a, b = topic("a"), topic("b"); api("admin", "PUT", f"/contacts/{n}/consent", {"topic_id": a, "on": False}); api("admin", "PUT", f"/contacts/{k}/consent", {"topic_id": a, "on": True, "from": "x"}); api("admin", "PUT", f"/contacts/{n}/consent", {"topic_id": b, "on": False})
    api("admin", "POST", "/contacts/merge", {"keep": int(n), "drop": k}); x = con(n); assert not way(n, "email")["on"] and not any(o["on"] for o in x["topics"] if o["name"].startswith(P)) and len(x["record"]) >= 7, x

def t_open():
    clean(); a = topic("api"); k, _, _ = person(T + "o"); key = api("admin", "POST", "/r/api_keys", {"name": f"{U} consent", "scopes": ["contacts"]}); H = {"Authorization": "Bearer " + (key.get("key") or key["once"]["key"]), "Content-Type": "application/json"}
    v = lambda m, p, d=None: json.loads(http_(m, "/v1" + p, json.dumps(d).encode() if d else None, H)[1]); assert any(o["id"] == a for o in v("GET", "/topics")["topics"]); v("PUT", f"/contacts/{k}/consent", {"way": "sms", "on": True, "from": "Checkout"}); r = v("GET", f"/contacts/{k}/consent"); assert r["record"][0]["source"] == "api" and "/my-messages/" in r["link"], r
    assert v("PUT", f"/contacts/{k}/consent", {"way": "sms", "on": True})["error"]["field"] == "from"
    assert api("admin", "GET", f"/r/consents?f.contact_id={k}")["rows"][0]["source"] == "api" and api("admin", "DELETE", "/r/consents/1", ok=False)[0] in (400, 403, 404, 405) and api("ayesha", "GET", "/r/consents", ok=False)[0] == 403
    assert api("hamza", "GET", "/consent-rules", ok=False)[0] == 403; sql(f"INSERT INTO contacts(company_id,name,phone,phone_norm) VALUES(2,'{P}','+923009990001','923009990001')"); o = sql(f"SELECT id FROM contacts WHERE company_id=2 AND name='{P}'"); assert api("admin", "GET", f"/contacts/{o}/consent", ok=False)[0] == 404 and api("admin", "PUT", f"/contacts/{o}/consent", {"way": "email", "on": False}, ok=False)[0] == 404; sql(f"DELETE FROM contacts WHERE id={o}")
    x = api("admin", "POST", "/consent-rules/preview", {"page_title": "<b>Hi", "pause": False, "need_yes": []}); assert "&lt;b&gt;Hi" in x["choice"] and "break" not in x["choice"] and "Please confirm" in x["confirm"]

def t_series():
    clean(); a = topic("s"); t = T + "q"; mk = lambda n, **k: api("admin", "POST", "/r/sequences", {"name": f"{P} {n}", "enabled": True, "start_on": "hand", "from_hour": 0, "to_hour": 24, "steps": [{"type": "send_email", "to": "contact", "subject": f"Ser {n} " + U, "text": "Hi", "wait": 0, "unit": "minutes"}, {"type": "add_tag", "text": "end" + n, "wait": 0, "unit": "minutes"}], **k})["id"]
    q = mk("one", topic_id=a); ks = [person(t) for _ in range(4)]; put = lambda k, **d: api("admin", "PUT", f"/contacts/{k}/consent", d)
    put(ks[0][0], topic_id=a, on=False); put(ks[1][0], pause_days=30); put(ks[2][0], way="email", on=False)
    for k, _, _ in ks: sql(f"INSERT INTO sequence_people(company_id,sequence_id,contact_id,next_at) VALUES(1,{q},{k},now())")
    s = lambda k: sql(f"SELECT status||' '||step||' '||why||' '||(next_at>now()+interval '1 hour') FROM sequence_people WHERE sequence_id={q} AND contact_id={k}"); got(ks[3][2], "Ser one")
    wait("all of them", lambda: s(ks[0][0]).startswith("stopped 0 They do not want this topic") and s(ks[1][0]) == "active 0  true" and s(ks[2][0]).startswith("done") and s(ks[3][0]).startswith("done")); assert "endone" in sql(f"SELECT tags FROM contacts WHERE id={ks[2][0]}"), "only the email is left out"

def t_whatsapp():
    clean(); a = topic("w"); t = T + "w"; ks = [person(t) for _ in range(3)]; g = group(t); api("admin", "PUT", f"/contacts/{ks[0][0]}/consent", {"topic_id": a, "on": False}); tp = sql("SELECT t.id||' '||t.account_id FROM wa_templates t JOIN meta_accounts m ON m.id=t.account_id AND m.company_id=1 WHERE t.status='APPROVED' AND t.category='MARKETING' ORDER BY t.id LIMIT 1").split() or [0, 0]
    b = api("admin", "POST", "/r/wa_broadcasts", {"name": f"{P} cast", "account_id": int(tp[1]), "template_id": int(tp[0]), "segment_id": g, "topic_id": a, "variables": ["x"] * 5})["id"]; e = api("admin", "GET", f"/meta/broadcasts/{b}/estimate"); assert 2 in e.values(), e
    assert api("admin", "POST", f"/meta/broadcasts/{b}/recipients", {"segment_id": g})["added"] == 2; api("admin", "PUT", f"/contacts/{ks[1][0]}/consent", {"pause_days": 10}); assert api("admin", "POST", f"/meta/broadcasts/{b}/recipients", {"phones": "+" + ks[0][1]})["added"] == 0
    api("admin", "POST", f"/meta/broadcasts/{b}/act/send", {}); wait("the break", lambda: sql(f"SELECT status||error FROM wa_recipients WHERE broadcast_id={b} AND contact_id={ks[1][0]}") == "skippedDoes not want this now.")
    api("admin", "PUT", f"/contacts/{ks[2][0]}/marketing", {"on": True, "from": "Shop"}); assert last(ks[2][0])["way"] == "whatsapp" and last(ks[2][0])["detail"] == "Shop"; sql(f"DELETE FROM wa_broadcasts WHERE id={b}")

TESTS = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0; sql("DELETE FROM mail_accounts WHERE company_id=1"); api("admin", "POST", "/r/mail_accounts", {"name": "Ours", "from_email": "team@northwind.test", "main": True, **SRV})
    for k in sys.argv[1:] or TESTS:
        t0 = time.time()
        try: TESTS[k](); print(f"ok   {k} ({time.time() - t0:.0f}s)", flush=True)
        except BaseException: bad += 1; print(f"FAIL {k}"); traceback.print_exc()
    clean(); sql(f"DELETE FROM automations WHERE name='Safe {U}'; DELETE FROM outreach WHERE name LIKE '%{U}%'; DELETE FROM segments WHERE name LIKE '%{U}%'; DELETE FROM api_keys WHERE name LIKE '{U}%'"); sys.exit(bad)
