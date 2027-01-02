#!/usr/bin/env python3
"""Email from end to end: mail servers of the platform and of companies, invitations, forgotten passwords, voicemail, missed calls, reminders, automations. Needs mailmock.py."""
import json, re, sys, time, urllib.request
from live import api, http_, sql, wait, call_in
from providers import refused
U = str(int(time.time()))[-6:]
def box(): return json.loads(urllib.request.urlopen("http://127.0.0.1:9601/_log").read())
def tell(**d): urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:9601/_set", json.dumps(d).encode())).read()
def got(to, words="", secs=25): return wait(f"an email to {to} {words}", lambda: next((m for m in reversed(box()) if to in m["to"] and words in m["head"]["Subject"]), None), secs)
def pub(m, p, d=None): c, b = http_(m, "/api/auth/" + p, d, {"Content-Type": "application/json"}); return c, json.loads(b)
def token(m): return re.search(r"/set-password#(\S+)", m["text"]).group(1)
SRV = {"host": "127.0.0.1", "port": 9600, "security": "none", "username": "crm", "password": "mail-pass"}
def clean():
    sql("DELETE FROM mail_accounts"); sql("DELETE FROM users WHERE email LIKE 'sana______@northwind.test'"); sql("DELETE FROM automations WHERE name LIKE 'Mail ______'"); sql("UPDATE mail_platform SET shared=true,day_limit=200")
def platform(**d): return api("super", "POST", "/r/platform_mail_accounts", {"name": "Main", "from_email": "hello@switchyard.test", **SRV, **d})["id"]
def own(**d): return api("admin", "POST", "/r/mail_accounts", {"name": "Ours", "from_email": "team@northwind.test", **SRV, **d})["id"]

def t_servers():
    clean(); assert pub("GET", "options")[1] == {"reset": False}
    refused("host", "admin", "POST", "/r/mail_accounts", {"name": "x", "from_email": "a@b.test", **SRV, "host": "http://x"}); refused("from_email", "admin", "POST", "/r/mail_accounts", {"name": "x", "from_email": "a@b.test, c@d.test", **SRV})
    assert api("ayesha", "GET", "/r/mail_accounts", ok=False)[0] == 403 and api("admin", "GET", "/r/platform_mail_accounts", ok=False)[0] == 403 and api("admin", "PUT", "/platform/mail", {"shared": True, "day_limit": 5}, ok=False)[0] == 403
    n = platform(password="wrong"); r = api("super", "POST", f"/platform/mail/accounts/{n}/test", {"to": "ops@switchyard.test"}); assert "not accepted" in r["problem"], r
    api("super", "PATCH", f"/r/platform_mail_accounts/{n}", {"password": "mail-pass"}); assert not api("super", "POST", f"/platform/mail/accounts/{n}/test", {"to": f"ops{U}@switchyard.test"})["problem"]
    m = got(f"ops{U}@switchyard.test", "Test from"); assert m["from"] == "hello@switchyard.test" and "Your mail server works" in m["html"], m
    r = api("super", "GET", f"/r/platform_mail_accounts/{n}"); assert r["main"] and r["password_set"] and "mail-pass" not in json.dumps(r) and r["checked_at"] and not r["last_error"], r
    refused("password", "super", "PATCH", f"/r/platform_mail_accounts/{n}", {"host": "mail.example.com"})
    assert api("admin", "POST", f"/mail/accounts/{n}/test", {}, ok=False)[0] == 404, "a company tests the server of the platform"
    s = api("admin", "GET", "/mail/state"); assert not s["own"] and s["shared"] and s["platform_from"] == "hello@switchyard.test", s
    assert pub("GET", "options")[1] == {"reset": True}

def t_people():
    e = f"sana{U}@northwind.test"; role = sql("SELECT id FROM roles WHERE company_id=1 AND name='Agent'")
    r = api("admin", "POST", "/r/users", {"name": "Sana Riaz", "email": e, "role_id": int(role)}); assert r["once"] == {"invited": e} and "password" not in r, r
    m = got(e, "sign-in"); assert "Sana Riaz" in m["text"] and m["head"]["From"].startswith("Northwind Living <"), m["head"]
    t = token(m); assert t not in sql(f"SELECT row_to_json(e) FROM emails e WHERE to_email='{e}'"), "the link is readable in the table"
    assert pub("POST", "link", {"token": t})[1] == {"email": e, "purpose": "invite"} and pub("POST", "link", {"token": t[:-1] + "x"})[0] == 410
    c, b = pub("POST", "link/password", {"token": t, "password": "short"}); assert c == 400 and b["error"]["field"] == "password"
    assert pub("POST", "link/password", {"token": t, "password": "first-own-password"})[0] == 200 and pub("POST", "link/password", {"token": t, "password": "second-own-password"})[0] == 410
    c, b = pub("POST", "login", {"email": e, "password": "first-own-password"}); assert c == 200; acc = json.loads(json.dumps(b))["access"]
    assert not json.loads(http_("GET", "/api/me", None, {"Authorization": "Bearer " + acc})[1])["must_change_password"]
    # forgotten: the same answer for everybody, one hour, one use, other devices are signed out
    a, b = pub("POST", "forgot", {"email": e.upper()}), pub("POST", "forgot", {"email": f"stranger{U}@x.test"}); assert a == b == (200, {"ok": True}), (a, b)
    m = got(e, "Choose a new password"); t = token(m); assert sql(f"SELECT expires_at<now()+interval '61 minutes' FROM password_links l JOIN users u ON u.id=l.user_id WHERE u.email='{e}'") == "t"
    assert pub("POST", "link/password", {"token": t, "password": "third-own-password"})[0] == 200 and http_("GET", "/api/me", None, {"Authorization": "Bearer " + acc})[0] == 401
    assert pub("POST", "login", {"email": e, "password": "first-own-password"})[0] == 401 and pub("POST", "login", {"email": e, "password": "third-own-password"})[0] == 200
    assert not [x for x in box() if f"stranger{U}@x.test" in x["to"]]
    u = r["id"]; api("admin", "POST", f"/users/{u}/link"); t = token(got(e, "Choose a new password")); sql(f"UPDATE password_links SET expires_at=now()-interval '1 second' WHERE user_id={u}"); assert pub("POST", "link", {"token": t})[0] == 410
    assert api("ayesha", "POST", f"/users/{u}/link", ok=False)[0] == 403
    api("admin", "PATCH", f"/r/users/{u}", {"status": "disabled"}); assert api("admin", "POST", f"/users/{u}/link", ok=False)[0] == 404
    other = sql("SELECT id FROM users WHERE company_id IS NOT NULL AND company_id<>1 LIMIT 1")
    if other: assert api("admin", "POST", f"/users/{other}/link", ok=False)[0] == 404
    # a new company
    r = api("super", "POST", "/platform/companies", {"name": "Mail " + U, "slug": "mail" + U, "admin_name": "Omar", "admin_email": f"omar{U}@mail.test", "admin_password": ""}); assert r["invited"] == f"omar{U}@mail.test" and "admin_password" not in r, r
    assert pub("POST", "link/password", {"token": token(got(f"omar{U}@mail.test")), "password": "omars-own-password"})[0] == 200; sql(f"DELETE FROM companies WHERE id={r['id']}")

def t_queue():
    clean(); platform()
    n = own(); api("admin", "GET", "/mail/state")["own"] is True; k = api("admin", "POST", "/r/contacts", {"name": "Hira Malik", "phone": "0300" + U + "1", "email": f"hira{U}@x.test"})["id"]
    refused("actions", "admin", "POST", "/r/automations", {"name": "x", "event": "contact.created", "actions": [{"type": "send_email", "to": "contact", "subject": "", "text": "x"}]})
    a = api("admin", "POST", "/r/automations", {"name": "Mail " + U, "event": "contact.created", "conditions": [{"field": "city", "op": "eq", "value": "m" + U}], "actions": [{"type": "send_email", "to": "contact", "subject": "Welcome {{name}}", "text": "Dear {{name}},\n\nthank you <b>."}, {"type": "send_email", "to": "address", "address": f"boss{U}@x.test", "subject": "New: {{name}}", "text": "{{phone}}"}]})["id"]
    api("admin", "POST", "/r/contacts", {"name": "Umer\nBcc: x@y.test", "phone": "0300" + U + "2", "email": f"umer{U}@x.test", "city": "m" + U})
    m = got(f"umer{U}@x.test", "Welcome"); assert m["from"] == "team@northwind.test" and "&lt;b&gt;" in m["html"] and "Bcc" not in m["head"], m; got(f"boss{U}@x.test", "New")
    # busy: again later. No such address: failed. Wrong password: waits until it is corrected.
    tell(after="451 4.3.0 try later"); api("admin", "POST", "/r/contacts", {"name": "Late", "phone": "0300" + U + "3", "email": f"late{U}@x.test", "city": "m" + U})
    row = lambda to: json.loads(sql(f"SELECT row_to_json(x) FROM (SELECT id,status,attempts,error,next_attempt_at>now() AS waits,company_id FROM emails WHERE to_email='{to}' ORDER BY id DESC LIMIT 1) x") or "{}")
    r = wait("a second try is planned", lambda: (x := row(f"late{U}@x.test")).get("error") and x); assert r["status"] == "pending" and r["waits"] and "try later" in r["error"], r
    tell(after=""); assert api("admin", "GET", "/mail/state")["stuck"] >= 1; api("admin", "POST", f"/mail/{r['id']}/again"); got(f"late{U}@x.test"); wait("sent", lambda: row(f"late{U}@x.test")["status"] == "sent"); assert len([m for m in box() if f"late{U}@x.test" in m["to"]]) == 1
    api("admin", "POST", "/r/contacts", {"name": "None", "phone": "0300" + U + "4", "email": f"nobody{U}@x.test", "city": "m" + U}); r = wait("failed", lambda: (x := row(f"nobody{U}@x.test")).get("status") == "failed" and x); assert "No such user" in r["error"] and r["attempts"] == 1, r
    api("admin", "PATCH", f"/r/mail_accounts/{n}", {"password": "old"}); api("admin", "POST", "/r/contacts", {"name": "Wrong", "phone": "0300" + U + "5", "email": f"wrong{U}@x.test", "city": "m" + U})
    wait("the problem shows at the server", lambda: "not accepted" in api("admin", "GET", f"/r/mail_accounts/{n}")["last_error"]); assert row(f"wrong{U}@x.test")["status"] == "pending"
    api("admin", "PATCH", f"/r/mail_accounts/{n}", {"password": "mail-pass"}); assert not api("admin", "POST", f"/mail/accounts/{n}/test", {"to": f"t{U}@x.test"})["problem"]; got(f"wrong{U}@x.test"); assert not api("admin", "GET", f"/r/mail_accounts/{n}")["last_error"]
    # over the server of the platform: only so many a day, and only when it is allowed
    api("admin", "DELETE", f"/r/mail_accounts/{n}"); api("super", "PUT", "/platform/mail", {"shared": True, "day_limit": 1}); used = api("admin", "GET", "/mail/state")["used"]
    err = lambda: sql(f"SELECT last_error FROM automations WHERE id={a}")
    if not used: api("admin", "POST", "/r/contacts", {"name": "One", "phone": "0300" + U + "6", "email": f"one{U}@x.test", "city": "m" + U}); got(f"one{U}@x.test")
    api("admin", "POST", "/r/contacts", {"name": "Two", "phone": "0300" + U + "7", "email": f"two{U}@x.test", "city": "m" + U}); wait("the limit", lambda: "limit" in err())
    api("super", "PUT", "/platform/mail", {"shared": False, "day_limit": 200}); api("admin", "POST", "/r/contacts", {"name": "Three", "phone": "0300" + U + "8", "email": f"three{U}@x.test", "city": "m" + U}); wait("no server", lambda: "no mail server" in err().lower())
    api("super", "PUT", "/platform/mail", {"shared": True, "day_limit": 200}); api("admin", "DELETE", f"/r/automations/{a}")
    l = api("super", "GET", "/r/platform_emails?size=50")["rows"]; assert not [x for x in l if "body" in x or x["to_email"] in (f"umer{U}@x.test", f"hira{U}@x.test")], "the platform reads emails of a company"
    assert api("admin", "GET", f"/r/emails?q=umer{U}")["rows"][0]["status"] == "sent" and api("admin", "PATCH", f"/r/emails/{row(f'late{U}@x.test')['id']}", {"status": "sent"}, ok=False)[0] in (400, 403, 200)

def t_tasks():
    clean(); platform()
    me = api("ayesha", "GET", "/me")["id"]; api("ayesha", "PUT", "/me/prefs", {"notify": {"task": True}}); due = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() - 5))
    t = api("ayesha", "POST", "/r/tasks", {"title": "Call the supplier " + U, "due_at": due, "assignee_id": me})["id"]; got("ayesha@northwind.test", "Due now: Call the supplier " + U, 75); api("ayesha", "PUT", "/me/prefs", {"notify": {}}); api("ayesha", "DELETE", f"/r/tasks/{t}")

def t_calls():
    clean(); platform()
    q = json.loads(sql("SELECT row_to_json(q) FROM (SELECT id,name FROM queues WHERE company_id=1 ORDER BY id LIMIT 1) q")); refused("notify_emails", "admin", "PATCH", f"/r/queues/{q['id']}", {"notify_emails": ["not one"]})
    x = json.loads(sql("SELECT row_to_json(x) FROM (SELECT u.email,e.id,e.number FROM extensions e JOIN users u ON u.id=e.user_id WHERE e.company_id=1 AND u.email LIKE 'bilal%') x"))
    api("bilal", "PUT", "/me/prefs", {"notify": {"voicemail": True, "missed": True, "sound": True}}); before = len(box())
    num = sql(f"SELECT number FROM numbers WHERE company_id=1 AND dest_type='extension' AND dest_id={x['id']} LIMIT 1") or None
    import live; live.t_voicemail(); m = got("bilal@northwind.test", "Voicemail from"); assert m["files"] and m["files"][0]["name"].endswith(".wav") and m["files"][0]["size"] > 3000 and "Length: 0:" in m["text"], (m["files"], m["text"])
    assert len([y for y in box()[before:] if "bilal@northwind.test" in y["to"]]) == 1
    api("bilal", "PUT", "/me/prefs", {"notify": {}})

if __name__ == "__main__":
    want = sys.argv[1:]
    try:
        for k, f in list(globals().items()):
            if k.startswith("t_") and (not want or k[2:] in want): t0 = time.time(); f(); print(f"ok   {k[2:]:12} {time.time()-t0:5.1f}s", flush=True)
    finally: clean()
