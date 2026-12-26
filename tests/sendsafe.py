#!/usr/bin/env python3
"""Safe sending: the check of the domain, our own signature, emails that come back (at once, as a report in a mailbox, from a mail service), spam reports, blocked addresses, the limit for each person over all ways, people who never open, slow start, and a campaign that stops itself.
Needs mailmock :9600 and dnsmock :9530. Uses the mail servers of the companies: never beside mail.py, outreach.py or tickets. Usage: python3 tests/sendsafe.py [name ...]"""
import base64, json, sys, time, traceback, urllib.request
import dkim
from live import api, http_, sql, wait, BASE
from mail import got, SRV, box
from providers import refused
from outreach import person, group, camp, go, st, stats, MAIL, U, T
D = f"shop{U}.test"
def dns(**k): urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:9531/_set", json.dumps(k).encode())).read()
def rec(name, *txt, mx=None): dns(**{name: {**({"TXT": list(txt)} if txt else {}), **({"MX": mx} if mx else {})}})
def server(**k): return api("admin", "POST", "/r/mail_accounts", {"name": "Safe " + U, "from_email": f"news@{D}", "main": True, **SRV, **k})["id"]
def rules(**k): api("admin", "PUT", "/sending-rules", {"cap_n": 0, "cap_days": 7, "sleep_after": 0, "stop_returned": 8, "stop_spam": 0.3, "soft_tries": 5, **k})
def dom(d=None): return next(x for x in api("admin", "GET", "/mail/domains")["domains"] if x["domain"] == (d or D))
def check(d=None): return api("admin", "POST", f"/mail/domains/{dom(d)['id']}/check", {})
def find(r, k): return next(f for f in r["findings"] if f["key"] == k)
def why(a): return sql(f"SELECT why FROM mail_blocked WHERE company_id=1 AND address='{a}'")
def mailid(a): return sql(f"SELECT message_id FROM emails WHERE to_email='{a}' ORDER BY id DESC LIMIT 1")
def sent_to(a): return wait("the email to leave", lambda: sql(f"SELECT 1 FROM emails WHERE to_email='{a}' AND status='sent'")) and mailid(a)
def clean():
    sql("DELETE FROM mail_accounts WHERE name LIKE 'Safe %'; DELETE FROM mail_domains; DELETE FROM sending_rules")

def t_domain():
    clean(); server(); r = dom(); assert r["state"] == "bad" and [f["state"] for f in r["findings"]] == ["bad", "bad", "bad", "warn"], r
    assert find(r, "spf")["value"] == "v=spf1 a:127.0.0.1 ~all" and find(r, "dmarc")["host"] == "_dmarc." + D and find(r, "dmarc")["value"].startswith("v=DMARC1; p=none")
    rec(D, "v=spf1 a:127.0.0.1 ~all", "google-site-verification=x", mx=["mx." + D]); rec("_dmarc." + D, "v=DMARC1; p=quarantine; rua=mailto:x@" + D); rec("k1._domainkey." + D, "v=DKIM1; k=rsa; p=MIIB")
    r = check(); assert [f["state"] for f in r["findings"]] == ["ok", "bad", "ok", "ok"], r
    r = api("admin", "PUT", f"/mail/domains/{r['id']}", {"service_selector": "k1._domainkey." + D}); assert r["state"] == "ok" and r["service_selector"] == "k1" and not r["signs"], r
    refused("service_selector", "admin", "PUT", f"/mail/domains/{r['id']}", {"service_selector": "a b"})
    for spf, state, word in [(["v=spf1 +all"], "bad", "every server"), (["v=spf1 a ~all", "v=spf1 mx ~all"], "bad", "several"), (["v=spf1 " + " ".join(f"include:i{n}.{D}" for n in range(11)) + " ~all"], "bad", "asks for 11")]:
        rec(D, *spf, mx=["mx." + D]); f = find(check(), "spf"); assert f["state"] == state and word in f["text"], f
    # a chain counts all its parts
    rec(f"a.{D}", "v=spf1 " + " ".join(["a", "mx"] * 5) + " ~all"); rec(D, f"v=spf1 include:a.{D} ~all"); assert find(check(), "spf")["text"].startswith("It asks for 11")
    # a well-known service, a domain below, a free mailbox
    n = api("admin", "POST", "/r/mail_accounts", {"name": "Safe g", "from_email": f"a@mail.{D}", "host": "smtp.gmail.com", "username": "x", "password": "y"})["id"]; rec("mail." + D, "v=spf1 a ~all"); r = check("mail." + D)
    f = find(r, "spf"); assert f["state"] == "warn" and f["value"] == "v=spf1 a include:_spf.google.com ~all", f; assert find(r, "dmarc")["state"] == "ok", "the record of the domain above counts"; assert "Google" in find(r, "dkim")["text"]
    api("admin", "PATCH", f"/r/mail_accounts/{n}", {"from_email": "me@gmail.com"}); r = check("gmail.com"); assert r["state"] == "bad" and "free mailbox" in r["findings"][0]["text"]; sql(f"DELETE FROM mail_accounts WHERE id={n}")
    dns(_down=True); r = check(); dns(_down=False); assert "did not answer" in r["problem"] and r["state"], "what was known stays"
    assert api("ayesha", "GET", "/mail/domains", ok=False)[0] == 403 and api("admin", "GET", "/platform/mail/domains", ok=False)[0] == 403 and isinstance(api("super", "GET", "/platform/mail/domains")["domains"], list)

def t_sign():
    clean(); server(); d = dom(); r = api("admin", "PUT", f"/mail/domains/{d['id']}", {"sign": True}); f = find(r, "dkim"); assert f["state"] == "bad" and f["value"].startswith("v=DKIM1; k=rsa; p=") and not r["signs"] and "key" not in json.dumps(sorted(r)), r
    t = T + "s0"; _, _, e = person(t); n = camp("email", MAIL, segment_id=group(t)); go(n); m = got(e, "Hello"); assert not any(k.lower() == "dkim-signature" for k in m["head"]), "no signature before the record is there"
    rec(f["host"], f["value"]); r = check(); assert r["signs"] and find(r, "dkim")["state"] == "ok"
    t = T + "s1"; ps = [person(t) for _ in range(2)]; n = camp("email", {**MAIL, "subject": "Grüße  an {{first_name}} – " + "lange Zeile " * 8, "blocks": MAIL["blocks"] + [{"type": "text", "text": "Punkt am Anfang\n\n.zeile   mit   Lücken  \n\n\n" + "x" * 300}]}, segment_id=group(t)); go(n)
    for _, _, e in ps:
        m = got(e); raw = base64.b64decode(m["raw"]); assert dkim.verify(raw, dnsfunc=lambda name, timeout=5: f["value"].encode() if name.decode().rstrip(".") == f["host"] else None), "the signature is wrong"
        h = next(v for k, v in m["head"].items() if k.lower() == "dkim-signature"); assert "list-unsubscribe-post" in h and "from:to" in h, h
        assert not dkim.verify(raw.replace(b"Punkt", b"Punct"), dnsfunc=lambda name, timeout=5: f["value"].encode()), "a changed email passes"
    dns(**{f["host"]: None}); r = check(); assert not r["signs"] and r["state"] == "bad"

def report(to, orig, status="5.1.1", action="failed", why="smtp; 550 5.1.1 User unknown"):
    return f"""From: MAILER-DAEMON@mx.test\nTo: news@{D}\nSubject: Undelivered Mail\nMessage-ID: <r{time.time()}@mx.test>\nMIME-Version: 1.0\nContent-Type: multipart/report; report-type=delivery-status; boundary=B\n\n--B\nContent-Type: text/plain\n\nSorry.\n--B\nContent-Type: message/delivery-status\n\nReporting-MTA: dns; mx.test\nArrival-Date: Fri, 26 Dec 2026 10:00:00 +0000\n\nFinal-Recipient: rfc822; {to}\nAction: {action}\nStatus: {status}\nDiagnostic-Code: {why}\n\n--B\nContent-Type: message/rfc822\n\nMessage-ID: <{orig}>\nSubject: Hello\n\nHi\n--B--\n"""
def spam(orig, to=""):
    return f"""From: feedback@mx.test\nTo: news@{D}\nSubject: complaint\nMessage-ID: <s{time.time()}@mx.test>\nMIME-Version: 1.0\nContent-Type: multipart/report; report-type=feedback-report; boundary=B\n\n--B\nContent-Type: text/plain\n\nComplaint.\n--B\nContent-Type: message/feedback-report\n\nFeedback-Type: abuse\nUser-Agent: x/1\nVersion: 1\n{'Original-Rcpt-To: ' + to + chr(10) if to else ''}\n--B\nContent-Type: message/rfc822\n\nMessage-ID: <{orig}>\nSubject: Hello\n\nHi\n--B--\n"""
def post(m): urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:9601/_in", m.encode())).read()

def t_returned():
    clean(); a = server(back_host="127.0.0.1", back_port=9602, back_security="none", back_username="support", back_password="mail-pass"); assert "mail-pass" not in json.dumps(api("admin", "GET", f"/r/mail_accounts/{a}"))
    wait("the mailbox", lambda: sql(f"SELECT 1 FROM mail_accounts WHERE id={a} AND back_uid>0 AND back_error=''"))
    api("admin", "POST", "/r/automations", {"name": f"Safe {U}", "event": "email.returned", "actions": [{"type": "add_tag", "text": "badmail" + U}]})
    # refused at once
    t = T + "r0"; p = num_(); k = api("admin", "POST", "/r/contacts", {"name": "No Body", "phone": "+" + p, "email": f"nobody{p}@shop.test", "tags": [t]})["id"]; ok, _, eok = person(t)
    n = camp("email", MAIL, segment_id=group(t)); go(n); wait("the block", lambda: why(f"nobody{p}@shop.test") == "returned"); got(eok); s = wait("the numbers", lambda: (lambda s: s if s["returned"] == 1 and s["sent"] == 1 else None)(stats(n))); assert s["failed"] == 1, s
    wait("the automation", lambda: ("badmail" + U) in sql(f"SELECT tags FROM contacts WHERE id={k}"))
    r = api("admin", "GET", f"/outreach/{n}/reach"); assert r["people"] == 2 and r["blocked"] == 1 and r["reach"] == 1, r
    # a report in the mailbox, later
    t = T + "r1"; c, _, e = person(t); c2, _, e2 = person(t); c3, _, e3 = person(t); n = camp("email", MAIL, segment_id=group(t)); go(n); i, i2, i3 = sent_to(e), sent_to(e2), sent_to(e3)
    seen = len(json.loads(urllib.request.urlopen("http://127.0.0.1:9601/_imap").read()))
    post(report(e, i)); post(report(e2, i2, "4.2.2", why="smtp; 452 4.2.2 Mailbox full")); post(spam(i3)); post(report("victim@else.test", "forged@x")); wait("the reports", lambda: why(e) == "returned" and why(e3) == "spam")
    assert why(e2) == "" and sql(f"SELECT soft FROM mail_blocked WHERE address='{e2}'") == "1" and not why("victim@else.test"), "a forged report"
    s = stats(n); assert s["returned"] == 2 and s["spam"] == 1 and s["stopped"] == 1 and sql(f"SELECT email_off_at IS NOT NULL FROM contacts WHERE id={c3}") == "t", s
    assert not any(x[1] for x in json.loads(urllib.request.urlopen("http://127.0.0.1:9601/_imap").read())[seen:]), "the mailbox was changed"
    # often full counts as gone
    for x in range(4): post(report(e2, i2, "4.2.2", why="smtp; 452 4.2.2 Mailbox full"))
    wait("five times", lambda: why(e2) == "returned")
    r = api("admin", "GET", "/reports/email?range=7d"); assert r["totals"]["returned"] >= 3 and r["totals"]["spam"] >= 1, r["totals"]
    # blocked people get no personal email either when the address is gone; the list shows and frees them
    l = api("admin", "GET", f"/r/mail_blocked?q={e}")["rows"]; assert l[0]["why"] == "returned" and "User unknown" in l[0]["detail"]; api("admin", "DELETE", f"/r/mail_blocked/{l[0]['id']}"); assert api("admin", "GET", f"/outreach/{n}/reach")["reach"] == 1
    x = api("admin", "POST", "/r/mail_blocked", {"address": f"Hand{U}@Shop.test", "detail": "asked by phone"})["id"]; assert why(f"hand{U}@shop.test") == "hand"; refused("address", "admin", "POST", "/r/mail_blocked", {"address": "x"}); assert api("ayesha", "GET", "/r/mail_blocked", ok=False)[0] == 403

def num_(): from outreach import num; return num()

def t_services():
    clean(); a = server(); r = api("admin", "GET", f"/mail/accounts/{a}/returns"); path = "/hooks/returned/" + r["url"].split("/")[-1]; assert not r["hook_at"] and api("bilal", "GET", f"/mail/accounts/{a}/returns", ok=False)[0] == 403
    t = T + "w"; es = [person(t)[2] for _ in range(12)]; n = camp("email", MAIL, segment_id=group(t)); go(n); wait("the campaign", lambda: st(n) == "finished"); [sent_to(e) for e in es]
    tell = lambda d: json.loads(http_("POST", path, json.dumps(d).encode(), {"Content-Type": "application/json"})[1])["taken"]
    ses = lambda m: {"Type": "Notification", "Message": json.dumps(m)}
    want = {}
    for i, (d, w) in enumerate([
        (lambda e: ses({"notificationType": "Bounce", "bounce": {"bounceType": "Permanent", "bouncedRecipients": [{"emailAddress": e, "diagnosticCode": "550 unknown"}]}}), "returned"), (lambda e: ses({"eventType": "Complaint", "complaint": {"complainedRecipients": [{"emailAddress": e}]}}), "spam"),
        (lambda e: [{"event": "bounce", "type": "bounce", "email": e, "reason": "550"}, {"event": "open", "email": e}], "returned"), (lambda e: [{"event": "bounce", "type": "blocked", "email": e}], ""), (lambda e: {"RecordType": "Bounce", "Type": "HardBounce", "Email": e}, "returned"), (lambda e: {"RecordType": "SpamComplaint", "Email": e}, "spam"),
        (lambda e: {"event-data": {"event": "failed", "severity": "permanent", "recipient": e}}, "returned"), (lambda e: {"event-data": {"event": "failed", "severity": "temporary", "recipient": e}}, ""), (lambda e: {"event": "hard_bounce", "email": e}, "returned"), (lambda e: [{"msys": {"message_event": {"type": "bounce", "bounce_class": "10", "rcpt_to": e}}}], "returned"),
        (lambda e: {"type": "email.bounced", "data": {"to": [e], "bounce": {"type": "Permanent", "message": "gone"}}}, "returned"), (lambda e: {"email": e, "kind": "spam"}, "spam")]):
        assert tell(d(es[i])) == 1, i; want[es[i]] = w
    for e, w in want.items(): assert why(e) == w, (e, w, why(e))
    assert tell({"email": "stranger@x.test", "kind": "hard"}) == 0 and not why("stranger@x.test") and tell({"Type": "SubscriptionConfirmation", "SubscribeURL": "https://evil.test/x"}) == 0 and tell("nonsense") == 0
    assert http_("POST", "/hooks/returned/" + "0" * 64, b"{}", {})[0] == 404 and api("admin", "GET", f"/mail/accounts/{a}/returns")["hook_at"]

def t_limit():
    clean(); server(); rules(cap_n=2, cap_days=7); t = T + "l"; a, _, ea = person(t); b, _, eb = person(t)
    sql(f"INSERT INTO touches(company_id,contact_id,way,source,source_id) VALUES(1,{b},'sms','campaign',1),(1,{b},'whatsapp','broadcast',1)")
    n = camp("email", MAIL, segment_id=group(t)); r = api("admin", "GET", f"/outreach/{n}/reach"); assert r["reach"] == 1 and r["enough"] == 1, r; r = api("admin", "POST", "/outreach-reach", {"channel": "email", "segment_id": group(t), "past_limit": True}); assert r["reach"] == 2 and "enough" not in r, r
    go(n); got(ea); wait("the end", lambda: st(n) == "finished"); assert stats(n)["total"] == 1 and sql(f"SELECT count(*) FROM touches WHERE contact_id={a} AND way='email' AND source='campaign' AND source_id={n}") == "1"
    n2 = camp("email", MAIL, segment_id=group(t)); go(n2); wait("the end", lambda: st(n2) == "finished"); assert sql(f"SELECT count(*) FROM touches WHERE contact_id={a}") == "2"; assert api("admin", "GET", f"/outreach/{n2}/reach")["reach"] == 0
    c, x = api("admin", "POST", f"/outreach/{camp('email', MAIL, segment_id=group(t))}/act/start", {}, ok=False); assert c == 409, "nobody is left"
    # important news goes out all the same, and so does a single message on demand
    n3 = camp("email", {**MAIL, "subject": "Important " + U}, segment_id=group(t), past_limit=True); go(n3); got(ea, "Important"); got(eb, "Important")
    # a series waits instead of leaving something out
    q = api("admin", "POST", "/r/sequences", {"name": f"Safe {U}", "enabled": True, "start_on": "hand", "from_hour": 0, "to_hour": 24, "steps": [{"type": "send_email", "to": "contact", "subject": "Series " + U, "text": "Hi", "wait": 0, "unit": "minutes"}]})["id"]
    sql(f"INSERT INTO sequence_people(company_id,sequence_id,contact_id,next_at) VALUES(1,{q},{a},now())"); wait("the series to wait", lambda: sql(f"SELECT 1 FROM sequence_people WHERE sequence_id={q} AND status='active' AND step=0 AND next_at>now()+interval '5 hours'"))
    sql(f"DELETE FROM touches WHERE contact_id={a}; UPDATE sequence_people SET next_at=now() WHERE sequence_id={q}"); got(ea, "Series"); wait("the note", lambda: sql(f"SELECT source_id FROM touches WHERE contact_id={a} AND source='series' AND way='email'") == str(q))
    r = api("admin", "GET", "/sending-rules"); assert r["cap_n"] == 2 and r["full_now"] >= 1 and r["most"] >= 2, r; refused("cap_days", "admin", "PUT", "/sending-rules", {"cap_n": 1, "cap_days": 0, "soft_tries": 5}); assert api("bilal", "PUT", "/sending-rules", {"cap_n": 1, "cap_days": 1, "soft_tries": 5}, ok=False)[0] in (200, 403)
    rules()

def t_asleep():
    clean(); server(); rules(sleep_after=3); t = T + "z"; a, _, ea = person(t); b, _, eb = person(t); old = camp("email", MAIL, segment_id=group(t))
    for i in range(3): sql(f"INSERT INTO outreach_people(company_id,outreach_id,contact_id,turn,address,status,sent_at,opened_at) VALUES(1,{old},{a},'x{i}','{ea}','sent',now()-interval '{i + 1} days',NULL),(1,{old},{b},'x{i}','{eb}','sent',now()-interval '{i + 1} days',{'now()' if i == 2 else 'NULL'})")
    n = camp("email", MAIL, segment_id=group(t)); r = api("admin", "GET", f"/outreach/{n}/reach"); assert r["asleep"] == 1 and r["reach"] == 1, r; go(n); got(eb); wait("the end", lambda: st(n) == "finished"); assert stats(n)["total"] == 1
    g = lambda *l: api("admin", "POST", "/segments/preview", {"match": "all", "rules": [{"field": "tag", "op": "is", "value": t}] + [{"field": f, "op": o, "value": v} for f, o, v in l]})["people"]
    assert g(("opened_mail", "within", 30)) == 1 and g(("opened_mail", "before", 30)) == 1 and g(("got_mail", "within", 30)) == 2 and g(("clicked_mail", "within", 30)) == 0
    # they are asked once more on purpose
    n = camp("email", {**MAIL, "subject": "Still interested " + U}, segment_id=group(t), past_limit=True); go(n); got(ea, "Still interested"); assert api("admin", "GET", "/sending-rules")["asleep"] >= 1; rules()

def t_slow():
    clean(); m = server(); c = server(name="Safe news", main=False, from_email=f"offers@{D}", for_campaigns=True, day_limit=3); t = T + "d"; ps = [person(t) for _ in range(5)]; n = camp("email", MAIL, segment_id=group(t)); assert api("admin", "GET", f"/outreach/{n}/reach")["room"]["limit"] == 3; go(n)
    cnt = lambda: int(sql(f"SELECT count(*) FROM outreach_people WHERE outreach_id={n} AND status='sent'")); wait("three", lambda: cnt() == 3); time.sleep(5); assert cnt() == 3 and st(n) == "running", cnt()
    assert sum(any(e in x["to"] for _, _, e in ps) and x["from"] == f"offers@{D}" for x in box()) == 3, "campaigns have their own address"
    api("admin", "PATCH", f"/r/mail_accounts/{c}", {"day_limit": 0, "warm": True}); r = api("admin", "GET", "/sending-rules")["room"]; assert r["limit"] == 50 and r["next"] == 75 and r["warm"], r; wait("the rest", lambda: st(n) == "finished")
    sql(f"UPDATE mail_accounts SET warm_from=now()-interval '3 days 1 minute' WHERE id={c}"); assert api("admin", "GET", "/sending-rules")["room"]["limit"] == 168; sql(f"UPDATE mail_accounts SET warm_from=now()-interval '60 days' WHERE id={c}"); assert api("admin", "GET", "/sending-rules")["room"]["limit"] == 0
    api("admin", "PATCH", f"/r/mail_accounts/{m}", {"for_campaigns": True}); assert sql(f"SELECT for_campaigns FROM mail_accounts WHERE id={c}") == "f"

def t_brake():
    clean(); server(); t = T + "b"; ps = [person(t) for _ in range(2)]; n = camp("email", MAIL, segment_id=group(t), from_hour=0); sql(f"UPDATE outreach SET status='running',started_at=now(),per_hour=1 WHERE id={n}")
    sql(f"INSERT INTO outreach_people(company_id,outreach_id,address,status,sent_at,returned_at) SELECT 1,{n},'x'||g||'@y.test',CASE WHEN g<=4 THEN 'failed' ELSE 'sent' END,now(),CASE WHEN g<=4 THEN now() END FROM generate_series(1,36) g; INSERT INTO outreach_people(company_id,outreach_id,address,next_at) VALUES(1,{n},'later@y.test',now()+interval '1 day')")
    wait("the brake", lambda: st(n) == "paused", 30); r = api("admin", "GET", f"/r/outreach/{n}"); assert "came back" in r["why"] and "11.1%" in r["why"], r["why"]
    go(n); time.sleep(12); r = api("admin", "GET", f"/r/outreach/{n}"); assert r["status"] == "running" and not r["why"], "a person decided to go on"; go(n, "stop")

TESTS = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0
    for k in sys.argv[1:] or TESTS:
        t0 = time.time()
        try: TESTS[k](); print(f"ok   {k} ({time.time() - t0:.0f}s)", flush=True)
        except BaseException: bad += 1; print(f"FAIL {k}"); traceback.print_exc()
    clean(); sql(f"DELETE FROM automations WHERE name='Safe {U}'; DELETE FROM sequences WHERE name='Safe {U}'")
    sys.exit(bad)
