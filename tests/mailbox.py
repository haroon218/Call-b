#!/usr/bin/env python3
"""The own mailbox in both directions: answers of customers come to the contact, private emails stay private, reminders, automations, Google and Microsoft. Needs mailmock.py and netmock.py."""
import json, sys, time, urllib.request
from live import api, http_, sql, wait, call_in, tokens, BASE
from mail import got, SRV
from providers import refused
U = str(int(time.time()))[-6:]; M = "http://127.0.0.1:9601"; N = "http://127.0.0.1:9900"; IN = {"in_on": True, "in_host": "127.0.0.1", "in_port": 9602, "in_security": "none", "in_sent": True, "in_back": 30, "in_share": True, "in_ignore": []}
def put(box, text, folder="", days=0): urllib.request.urlopen(urllib.request.Request(f"{M}/_in?box={box}&folder={folder}&days={days}", text.encode())).read()
def see(box): return json.loads(urllib.request.urlopen(f"{M}/_imap?box={box}").read())
def letter(frm, to, subject, body, mid, ref="", more="", at=""): return f"From: {frm}\nTo: {to}\nSubject: {subject}\nMessage-ID: <{mid}>\n" + (f"In-Reply-To: <{ref}>\nReferences: <{ref}>\n" if ref else "") + (f"Date: {at}\n" if at else "") + more + ("" if "Content-Type" in more else "Content-Type: text/plain; charset=utf-8\n\n") + body + "\n"
def person(n, who="admin"): return api(who, "POST", "/r/contacts", {"name": f"Mail {n} {U}", "phone": "0301" + U + str(n), "email": f"k{n}{U}@x.test"})["id"]
def box(who="bilal", addr=None, **d):
    a = addr or f"{who}{U}@ours.test"; api(who, "PUT", "/me/mailbox", {**SRV, "username": a, "from_email": a, "from_name": who}); r = api(who, "PUT", "/me/mailbox/reading", {**IN, **d}); r["problem"] or wait("the first look", lambda: api(who, "GET", "/me/mailbox")["box"]["in_at"]); return a, r
def rows(c, who="bilal"): return api(who, "GET", f"/mails/{c}")["rows"]
def came(c, words, who="bilal", secs=20): return wait(f"the email {words}", lambda: next((x for x in rows(c, who) if words in x["subject"] + x["body"]), None), secs)
def clean(): sql("DELETE FROM mail_accounts WHERE user_id IS NOT NULL; DELETE FROM mail_tokens; DELETE FROM signin_ways WHERE mailboxes")

def t_answer():
    """An answer in the own mailbox stands with the contact, finishes the reminder, and starts an automation."""
    clean(); k = person(1); me, r = box(); assert r["problem"] == "", r; b = api("bilal", "GET", "/me/mailbox")["box"]; assert b["in_on"] and b["has_password"] and "password_enc" not in b, b
    api("admin", "POST", "/r/automations", {"name": "Mail " + U, "event": "email.received", "conditions": [{"field": "subject", "op": "contains", "value": U}], "actions": [{"type": "add_tag", "text": "wrote" + U}]})
    api("bilal", "POST", "/email/send", {"ids": [k], "from": "own", "subject": "Offer " + U, "text": "Hello {{first_name}}", "remind": 3}); m = got(f"k1{U}@x.test", "Offer " + U); mid = m["head"]["Message-ID"].strip("<>"); assert m["from"] == me, m["from"]
    t = json.loads(sql(f"SELECT row_to_json(t) FROM tasks t WHERE contact_id={k}")); assert "No answer" in t["title"] and not t["done_at"] and sql(f"SELECT due_at::date=(now()+interval '3 days')::date FROM tasks WHERE id={t['id']}") == "t", t
    l = api("bilal", "GET", "/mails?state=wait"); assert k in [x["id"] for x in l["rows"]] and l["counts"]["wait"] >= 1, l["counts"]
    put(me, letter(f"Mail One <k1{U}@x.test>", me, "Re: Offer " + U, "Yes please, we take it.\n\nOn Monday, Bilal wrote:\n> Hello Mail", f"a{U}@x.test", mid))
    a = came(k, "we take it"); assert a["dir"] == "in" and a["fresh"] and a["mine"] and "Hello Mail" not in a["body"] and "Hello Mail" in a["quoted"], a
    o = next(x for x in rows(k) if x["dir"] == "out"); assert o["answered_at"], o; wait("the task to be done", lambda: sql(f"SELECT done_at IS NOT NULL FROM tasks WHERE id={t['id']}") == "t"); wait("the tag", lambda: f"wrote{U}" in sql(f"SELECT tags FROM contacts WHERE id={k}"))
    l = api("bilal", "GET", "/mails?state=new"); assert k in [x["id"] for x in l["rows"]], l; n = api("bilal", "GET", "/notices")["rows"][0]; assert "Email from Mail 1" in n["text"] and n["path"] == f"/emails?contact={k}", n
    api("bilal", "POST", f"/mails/{k}/seen", {}); assert not [x for x in rows(k) if x["fresh"]]; api("bilal", "POST", f"/mails/{k}/seen", {"seen": False}); assert [x for x in rows(k) if x["fresh"]]; api("bilal", "POST", f"/mails/{k}/seen", {})
    h = [x for x in api("admin", "GET", f"/contacts/{k}/timeline")["items"] if x["type"] == "email"]; assert {x["a"] for x in h} == {"in", "sent"}, h
    # our answer carries the numbers, so that the other side shows one conversation
    api("bilal", "POST", "/email/send", {"ids": [k], "from": "own", "subject": "Re: Offer " + U, "text": "Great, second", "answer": a["id"]}); m = got(f"k1{U}@x.test", "Re: Offer"); assert m["head"]["In-Reply-To"] == f"<a{U}@x.test>" and mid in m["head"]["References"], m["head"]
    refused("answer", "bilal", "POST", "/email/send", {"ids": [k], "from": "own", "subject": "x", "text": "y", "answer": 999999}); refused("remind", "bilal", "POST", "/email/send", {"ids": [k], "from": "own", "subject": "x", "text": "y", "remind": 200})

def t_private():
    """Emails of strangers are never fetched. Old emails with contacts come along, without noise."""
    clean(); k, z = person(2), person(3); me = f"bilal{U}p@ours.test"
    put(me, letter("Mum <mum@home.test>", me, "Dinner", "At seven?", f"m1{U}@h.test")); put(me, letter(f"k2{U}@x.test", me, "Old one", "From last week", f"m2{U}@x.test"), days=7); put(me, letter(f"k2{U}@x.test", me, "Very old", "Half a year", f"m3{U}@x.test"), days=180)
    put(me, letter(me, f"K2{U}@x.test", "From my phone", "Written elsewhere", f"m4{U}@ours.test"), "sent", 3); before = api("bilal", "GET", "/notices")["rows"][:1]
    _, r = box(addr=me, in_ignore=[f"k3{U}@x.test"]); came(k, "Old one"); x = came(k, "From my phone"); assert x["dir"] == "out" and x["mine"], x; time.sleep(3)
    l = rows(k); assert len(l) == 2 and not any(x["fresh"] for x in l), l; assert api("bilal", "GET", "/notices")["rows"][:1] == before, "old emails made a noise"
    s = see(me); assert s["INBOX"][0][2] is False and s["INBOX"][0][1] == 1, ("the private email was fetched", s); assert s["INBOX"][1][2] and not s["INBOX"][1][3], "an email is marked as read"; assert s["INBOX"][2][1] == 0, "older than wanted"
    put(me, letter(f"k3{U}@x.test", me, "Ignored", "x", f"m5{U}@x.test")); put(me, letter("bounce@x.test", me, "Away", "I am on leave", f"m6{U}@x.test", more="Auto-Submitted: auto-replied\n")); put(me, letter(f"k2{U}@x.test", me, "Away", "I am on leave", f"m7{U}@x.test", more="Auto-Submitted: auto-replied\n"))
    a = came(k, "on leave"); assert a["auto"] == "reply" and not rows(z), a; assert api("bilal", "GET", "/notices")["rows"][:1] == before, "an absence made a noise"
    assert sql(f"SELECT count(*) FROM mail_in WHERE address LIKE '%home.test'") == "0"

def t_rights():
    """What one keeps for oneself nobody else reads; others read what is shared, but cannot delete it."""
    clean(); k = person(4); me, _ = box(addr=f"bilal{U}r@ours.test", in_share=False); put(me, letter(f"k4{U}@x.test", me, "Secret " + U, "Only for Bilal", f"s1{U}@x.test", more="MIME-Version: 1.0\nContent-Type: multipart/mixed; boundary=zz\n\n", ).replace("Only for Bilal\n", "--zz\nContent-Type: text/plain\n\nOnly for Bilal\n--zz\nContent-Type: application/pdf; name=plan.pdf\nContent-Disposition: attachment; filename=plan.pdf\nContent-Transfer-Encoding: base64\n\nJVBERi0xLjQK\n--zz--\n"))
    a = came(k, "Only for Bilal"); assert [f["name"] for f in a["files"]] == ["plan.pdf"], a; assert not rows(k, "admin") and not [x for x in api("admin", "GET", f"/contacts/{k}/timeline")["items"] if x["type"] == "email"]; assert k not in [x["id"] for x in api("admin", "GET", "/mails?who=team")["rows"]]
    api("bilal", "PUT", "/me/mailbox/reading", IN); assert rows(k, "admin")[0]["user"] and k in [x["id"] for x in api("admin", "GET", "/mails?who=team&q=Secret")["rows"]]; assert k not in [x["id"] for x in api("admin", "GET", "/mails")["rows"]], "mine holds emails of others"
    assert api("admin", "DELETE", f"/mail-in/{a['id']}", ok=False)[0] == 404; f = a["files"][0]["url"]; assert http_("GET", f if f.startswith("/") else "/" + f.split("/", 3)[3])[0] == 200
    r = api("admin", "POST", "/r/api_keys", {"name": "Mail " + U, "scopes": ["emails"]}); key = r.get("key") or r["once"]["key"]; H = {"Authorization": "Bearer " + key}; c, b = http_("GET", f"/v1/emails?contact_id={k}", None, H); j = json.loads(b); assert c == 200 and [x["subject"] for x in j["emails"]] == ["Secret " + U] and j["emails"][0]["files"] == 1, (c, j)
    api("bilal", "DELETE", f"/mail-in/{a['id']}"); time.sleep(5); assert not rows(k), "it came back"; assert http_("GET", "/" + f.split("/", 3)[3] if not f.startswith("/") else f)[0] == 404
    assert api("super", "GET", "/mails", ok=False)[0] in (403, 404); refused("in_host", "bilal", "PUT", "/me/mailbox/reading", {**IN, "in_host": "http://x"}); refused("in_back", "bilal", "PUT", "/me/mailbox/reading", {**IN, "in_back": 900}); assert api("zara", "GET", "/mails", ok=False)[0] in (200, 403)
    r = api("bilal", "PUT", "/me/mailbox/reading", {**IN, "in_port": 9}); assert r["problem"], r; assert api("bilal", "GET", "/me/mailbox")["box"]["in_error"]; api("bilal", "PUT", "/me/mailbox/reading", {**IN, "in_on": False}); assert not api("bilal", "GET", "/me/mailbox")["box"]["in_on"]
    # joined contacts keep their emails, and a deleted person takes them along
    q = person(5); sql(f"INSERT INTO mail_in(company_id,user_id,contact_id,message_id,address,subject) SELECT 1,id,{q},'x{U}','k5{U}@x.test','Kept' FROM users WHERE email='bilal@northwind.test'"); api("admin", "POST", "/contacts/merge", {"keep": k, "drop": q}); assert [x["subject"] for x in rows(k)] == ["Kept"]

def net(**d): urllib.request.urlopen(urllib.request.Request(N + "/_set", json.dumps(d).encode(), {"Content-Type": "application/json"})).read()
def oidc(**d): s = json.loads(urllib.request.urlopen(N + "/_state").read())["oidc"]; s.update(d); net(oidc=s); return s
class Stay(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a): return None
def walk(who, way, what):
    """Goes through the sign-in of the service like a browser, and says where it ends."""
    op = urllib.request.build_opener(Stay); api(who, "GET", "/me"); q = urllib.request.Request(BASE + f"/api/mail-ways/{way}", json.dumps({"for": what}).encode(), {"Content-Type": "application/json", "Authorization": "Bearer " + tokens[who][0]}); r = op.open(q); ck = r.headers["Set-Cookie"].split(";")[0]; u = json.loads(r.read())["url"]; asked = u
    for _ in range(4):
        try: op.open(urllib.request.Request(u, headers={"Cookie": ck})); raise AssertionError("no way on from " + u)
        except urllib.error.HTTPError as e:
            assert e.code in (302, 303), (e.code, u, e.read()[:300]); u = e.headers["Location"]
            if "/api/" not in u and "/hooks/" not in u and "/oidc/" not in u: return u, asked
            if u.startswith("/"): u = BASE + u
    raise AssertionError(u)

def t_google():
    """Google and Microsoft give a right that is renewed by itself, for the own mailbox, the company and support."""
    clean(); k = person(6); g = api("admin", "POST", "/signin/ways", {"kind": "google", "name": "Google", "client_id": "oidc-client", "secret": "oidc secret/+", "mailboxes": True, "enabled": True}); w = next(x for x in g["rows"] if x["kind"] == "google" and x["mailboxes"])["id"]
    me = f"bilal{U}g@ours.test"; oidc(who={"sub": "g" + U, "email": me, "email_verified": True, "name": "Bilal"}, unticked=True, revoked=False); assert [x["id"] for x in api("bilal", "GET", "/me/mailbox")["ways"]] == [w]
    u, asked = walk("bilal", w, "me"); assert u.endswith("/account?sign=mailrights") and "mail.google.com" in asked and "access_type=offline" in asked, (u, asked); assert not api("bilal", "GET", "/me/mailbox")["box"].get("has_password")
    oidc(unticked=False); u, _ = walk("bilal", w, "me"); assert u.endswith("/account?sign=mailme"), u; b = api("bilal", "GET", "/me/mailbox")["box"]; assert b["from_email"] == me and b["in_on"] and b["way"] == "Google", b
    put(me, letter(f"k6{U}@x.test", me, "To Google", "Over a token", f"g1{U}@x.test")); came(k, "Over a token"); api("bilal", "POST", "/email/send", {"ids": [k], "from": "own", "subject": "Token " + U, "text": "Sent with a token"}); assert got(f"k6{U}@x.test", "Token " + U)["from"] == me
    assert "r-" not in sql("SELECT token_enc FROM mail_tokens LIMIT 1")[:3] and api("ayesha", "POST", f"/mail-ways/{w}", {"for": "server"}, ok=False)[0] == 403
    u, _ = walk("admin", w, "server"); assert "/mail-server" in u, u; u, _ = walk("admin", w, "box"); assert "/support-mailboxes" in u, u; n = sql(f"SELECT id FROM ticket_boxes WHERE address='{me}'"); wait("the first look of support", lambda: sql(f"SELECT validity<>0 FROM ticket_boxes WHERE id={n}") == "t"); put(me, letter(f"k6{U}@x.test", me, "Help " + U, "Support over a token", f"g2{U}@x.test"))
    wait("a ticket", lambda: sql(f"SELECT count(*) FROM tickets WHERE subject='Help {U}'") == "1"); sql(f"DELETE FROM ticket_boxes WHERE id={n}; DELETE FROM mail_accounts WHERE from_email='{me}' AND user_id IS NULL")
    api("admin", "PUT", f"/signin/ways/{w}", {"kind": "google", "name": "Google", "client_id": "oidc-client", "mailboxes": False, "enabled": True}); assert api("bilal", "GET", "/me/mailbox")["ways"] == [] and api("bilal", "POST", f"/mail-ways/{w}", {"for": "me"}, ok=False)[0] == 404
    wait("the words about the administrator", lambda: "administrator" in api("bilal", "GET", "/me/mailbox")["box"]["in_error"]); api("bilal", "DELETE", "/me/mailbox"); assert sql("SELECT count(*) FROM mail_tokens WHERE id NOT IN (SELECT token_id FROM mail_accounts WHERE token_id IS NOT NULL)") == "0"

def t_microsoft():
    """Microsoft gives a new right with every renewal. When it is taken back, the person hears of it in words."""
    clean(); k = person(8); g = api("admin", "POST", "/signin/ways", {"kind": "microsoft", "name": "", "client_id": "oidc-client", "secret": "oidc secret/+", "issuer": "11111111-2222-3333-4444-555555555555", "mailboxes": True, "enabled": True}); w = next(x for x in g["rows"] if x["mailboxes"])["id"]
    me = f"bilal{U}m@ours.test"; oidc(who={"sub": "m" + U, "email": me, "preferred_username": me, "name": "Bilal"}, unticked=False, revoked=False, lives=1); u, asked = walk("bilal", w, "me"); assert u.endswith("sign=mailme") and "offline_access" in asked and "IMAP.AccessAsUser.All" in asked, (u, asked)
    was = sql("SELECT token_enc FROM mail_tokens"); wait("the first look", lambda: api("bilal", "GET", "/me/mailbox")["box"]["in_at"]); put(me, letter(f"k8{U}@x.test", me, "To Microsoft", "With a new right each time", f"ms{U}@x.test")); came(k, "new right each time")
    for i in range(3): api("bilal", "POST", "/email/send", {"ids": [k], "from": "own", "subject": f"Side {i} {U}", "text": "While the mailbox is read"})
    for i in range(3): got(f"k8{U}@x.test", f"Side {i} {U}")
    assert sql("SELECT token_enc FROM mail_tokens") != was and not api("bilal", "GET", "/me/mailbox")["box"]["in_error"]
    oidc(revoked=True); wait("the words about the end", lambda: "Connect it again" in api("bilal", "GET", "/me/mailbox")["box"]["in_error"]); wait("a notice", lambda: "mailbox cannot be read" in api("bilal", "GET", "/notices")["rows"][0]["text"], 40); oidc(revoked=False, lives=3600)

def t_ai():
    k = person(7); sql(f"INSERT INTO mail_in(company_id,user_id,contact_id,message_id,address,subject,body) SELECT 1,id,{k},'ai{U}','k7{U}@x.test','Delivery','Can you deliver on Friday?' FROM users WHERE email='bilal@northwind.test'")
    r = api("bilal", "POST", f"/mails/{k}/ai", {"do": "draft", "text": "Yes, Friday works"}); assert r["text"], r; assert api("bilal", "POST", f"/mails/{k}/ai", {"do": "summary"})["text"]; refused("do", "bilal", "POST", f"/mails/{k}/ai", {"do": "x"})

TESTS = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}
if __name__ == "__main__":
    import traceback
    bad = 0
    for k in sys.argv[1:] or TESTS:
        t0 = time.time()
        try: TESTS[k](); print(f"ok   {k} ({time.time() - t0:.0f}s)", flush=True)
        except Exception: bad = 1; print("FAIL", k, flush=True); traceback.print_exc()
    clean(); sql(f"DELETE FROM contacts WHERE name LIKE 'Mail _ {U}'; DELETE FROM automations WHERE name='Mail {U}'; DELETE FROM api_keys WHERE name='Mail {U}'")
    sys.exit(bad)
