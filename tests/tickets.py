#!/usr/bin/env python3
"""Tickets: emails that become tickets, answers, sorting, teams, answer times, joining, the pages for customers and the API for other systems.
Needs tests/mailmock.py; the part ai needs tests/aimock.py. Run all, or name parts: tests/tickets.py mail times"""
import email.message, email.utils, json, re, sys, time, urllib.parse, urllib.request
from live import BASE, api, http_, sql, wait
from providers import refused
from work import A, H, Z, ME, SRV, U, box, contact, got, mails
WEB = BASE.replace("/api", ""); adm = lambda m, p, d=None: api("admin", m, p, d); row = lambda i: json.loads(sql(f"SELECT row_to_json(t) FROM tickets t WHERE id={i}"))
items = lambda i, k="": json.loads(sql(f"SELECT coalesce(json_agg(x ORDER BY id),'[]') FROM ticket_items x WHERE ticket_id={i} AND ('{k}'='' OR kind='{k}')"))
sent = lambda to: [{**m, "text": m["text"].replace("\r\n", "\n")} for m in box() if to in m["to"]]
find = lambda s: sql(f"SELECT id FROM tickets WHERE company_id=1 AND subject='{s}' ORDER BY id DESC LIMIT 1")
ready = lambda i: wait(f"ticket {i} to be sorted", lambda: sql(f"SELECT 1 FROM tickets WHERE id={i} AND ready AND NOT dirty"))
def put(frm, subject, text, head={}, files=(), ident=""):
    m = email.message.EmailMessage(); m["From"], m["To"], m["Subject"], m["Message-ID"] = frm, "Help <help@northwind.test>", subject, ident or email.utils.make_msgid(domain="shop.test")
    for k, v in head.items(): m[k] = v
    m.set_content(text)
    for n, t, b in files: m.add_attachment(b, maintype=t.split("/")[0], subtype=t.split("/")[1], filename=n)
    return m
def drop(m): urllib.request.urlopen(ME + "/_in", m.as_bytes() if not isinstance(m, bytes) else m); return m["Message-ID"].strip("<>") if not isinstance(m, bytes) else ""
def web(path, fields=None, files=()):
    class Stay(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, *a): return None
    d, h = None, {}
    if fields is not None:
        b = "xx" + U; d = b"".join(f'--{b}\r\nContent-Disposition: form-data; name="{k}"\r\n\r\n{v}\r\n'.encode() for k, v in fields.items()) + b"".join(f'--{b}\r\nContent-Disposition: form-data; name="files"; filename="{n}"\r\nContent-Type: {t}\r\n\r\n'.encode() + x + b"\r\n" for n, t, x in files) + f"--{b}--\r\n".encode(); h = {"Content-Type": "multipart/form-data; boundary=" + b}
    try: r = urllib.request.build_opener(Stay).open(urllib.request.Request(WEB + path, d, h))
    except urllib.error.HTTPError as e: r = e
    return r.status, r.read().decode(), r.headers
def clean():
    for t, c in (("tickets", f"subject LIKE '%{U}%' OR email LIKE '%{U}%'"), ("ticket_rules", f"name LIKE '%{U}'"), ("ticket_targets", f"name LIKE '%{U}'"), ("ticket_boxes", f"name LIKE '%{U}'"), ("ticket_kinds", f"name LIKE '%{U}'"), ("ticket_teams", f"name LIKE '%{U}'"), ("contacts", f"email LIKE '%{U}%' OR phone LIKE '%303{U}%'"), ("api_keys", f"name LIKE '%{U}'")): sql(f"DELETE FROM {t} WHERE {c}")
    sql("UPDATE ticket_targets SET enabled=false WHERE company_id=1; UPDATE ticket_rules SET enabled=false WHERE company_id=1; UPDATE ticket_boxes SET enabled=false,address='away-'||address WHERE company_id=1 AND address NOT LIKE 'away-%'; UPDATE ticket_setup SET prefix='#',sender='person',confirm=true,solved=true,rate=true,reopen_days=14,remind_days=0,close_days=0,after_answer='waiting',page=false,above=false,confirm_text='',box_id=NULL WHERE company_id=1")
def mailbox(**d): return adm("POST", "/r/ticket_boxes", {"name": "Help " + U, "address": "Help@Northwind.test", "host": "127.0.0.1", "port": 9602, "security": "none", "username": "support", "password": "mail-pass", **d})

def t_mail():
    mails(); s = f"sara{U}@shop.test"; drop(put(s, f"Before {U}", "too old"))
    refused("host", "admin", "POST", "/r/ticket_boxes", {"name": "x", "address": "a@b.test", "host": "http://x"}); refused("password", "admin", "POST", "/r/ticket_boxes", {"name": "x", "address": "a@b.test", "host": "imap.x.test", "username": "a"}); assert api("ayesha", "GET", "/r/ticket_boxes", ok=False)[0] == 403
    b = mailbox(password="wrong"); assert b["address"] == "help@northwind.test" and "password" not in b and b["password_set"], b; c, e = api("admin", "POST", f"/ticket-boxes/{b['id']}/test", ok=False); assert c == 400 and "refused" in e["error"]["message"], e
    wait("the error of the mailbox", lambda: "refused" in sql(f"SELECT last_error FROM ticket_boxes WHERE id={b['id']}")); adm("PATCH", f"/r/ticket_boxes/{b['id']}", {"password": "mail-pass"}); assert adm("POST", f"/ticket-boxes/{b['id']}/test")["ok"]
    wait("the first look", lambda: sql(f"SELECT 1 FROM ticket_boxes WHERE id={b['id']} AND next_uid>0 AND last_error=''"))
    png = b"\x89PNG\r\n\x1a\n" + b"0" * 30000; mid = drop(put(f"Sara Müller <{s}>", f"Drawer stuck {U}", "Hello,\nthe drawer – of the table – is stuck.\n\nSara", {"Cc": "boss@shop.test"}, [("photo.png", "image/png", png), ("run.exe", "application/octet-stream", b"MZ"), ("page.html", "text/html", b"<script>alert(1)</script>")]))
    t = int(wait("a ticket from the email", lambda: find(f"Drawer stuck {U}"))); ready(t); r = row(t); i = items(t, "in"); assert not find(f"Before {U}"), "old emails stay where they are"
    assert r["source"] == "email" and r["email"] == s and r["cc"] == ["boss@shop.test"] and r["status"] == "open" and r["unread"] and r["first_need"] and not r["first_at"], r
    assert len(i) == 1 and i[0]["who"] == "Sara Müller" and i[0]["body"].startswith("Hello,\nthe drawer – of") and [f["name"] for f in i[0]["files"]] == ["photo.png", "page.html"] and i[0]["files"][1]["mime"] == "application/octet-stream" and i[0]["data"]["left_out"] == ["run.exe"] and i[0]["message_id"] == mid, i
    f = urllib.request.urlopen(f"{WEB}/m/{i[0]['files'][0]['token']}"); assert f.read() == png and f.headers["Content-Type"] == "image/png"; f = urllib.request.urlopen(f"{WEB}/m/{i[0]['files'][1]['token']}"); assert f.headers["Content-Disposition"].startswith("attachment") and "html" not in f.headers["Content-Type"]
    k = json.loads(sql(f"SELECT row_to_json(k) FROM contacts k WHERE id={r['contact_id']}")); assert k["name"] == "Sara Müller" and k["source"] == "email" and k["owner_id"] is None, k; wait("no lead", lambda: not sql(f"SELECT 1 FROM lead_waiting WHERE contact_id={k['id']}"))
    m = got(s, "Drawer stuck"); num = f"#{r['number']}"; assert m["head"]["Subject"] == f"Re: Drawer stuck {U} [{num}]" and m["head"]["Auto-Submitted"] == "auto-generated" and m["head"]["In-Reply-To"] == f"<{mid}>" and m["head"]["Reply-To"] == "help@northwind.test" and "Hello Sara," in m["text"] and num in m["text"] and f"/ticket/{r['code']}" in m["text"], (m["head"], m["text"])
    assert [x for x in json.loads(urllib.request.urlopen(ME + "/_imap").read())][-1][1], "it is marked as read"
    # a person answers
    p = api("ayesha", "GET", f"/tickets/{t}"); assert p["ticket"]["ref"] == num and p["mail"] and len(p["items"]) == 2 and p["after"] == "waiting", p; assert api("zari", "GET", f"/tickets/{t}", ok=False)[0] in (403, 200)
    refused("text", "ayesha", "POST", f"/tickets/{t}/reply", {"text": " "}); refused("cc", "ayesha", "POST", f"/tickets/{t}/reply", {"text": "x", "cc": ["nope"]}); refused("status", "ayesha", "POST", f"/tickets/{t}/reply", {"text": "x", "status": "gone"}); refused("files", "ayesha", "POST", f"/tickets/{t}/reply", {"text": "x", "files": [99999999]})
    api("ayesha", "POST", f"/tickets/{t}/reply", {"text": "We send somebody tomorrow.", "cc": ["boss@shop.test"]}); m = wait("the answer", lambda: next((x for x in sent(s) if "somebody tomorrow" in x["text"]), None))
    assert "Ayesha Khan (Northwind Living)" in m["head"]["From"] and m["head"]["Reply-To"] == "help@northwind.test" and "boss@shop.test" in m["to"] and "Auto-Submitted" not in m["head"] and "Sara Müller wrote:\n> Hello," in m["text"], (m["head"], m["text"]); r = row(t); assert r["status"] == "waiting" and r["first_at"] and r["assignee_id"] == A and not r["unread"], r
    p = wait("the state of the email", lambda: (x := api("ayesha", "GET", f"/tickets/{t}")) and (o := next(y for y in x["items"] if y["kind"] == "out"))["mail"] == "sent" and x); o = next(y for y in p["items"] if y["kind"] == "out"); assert o["who"] == "Ayesha Khan" and o["mail_to"] == s and not o["mail_error"]
    # the customer answers, with the old email below
    out = m["head"]["Message-ID"]; again = put(s, "AW: something else", "Thank you, at ten?\n\nAm 24.12.2026 um 10:00 schrieb Northwind <help@northwind.test>:\n> We send somebody", {"In-Reply-To": out, "References": out}); drop(again); drop(again)
    wait("the next answer", lambda: len(items(t, "in")) == 2); i = items(t, "in")[1]; assert i["body"] == "Thank you, at ten?" and "schrieb Northwind" in i["quoted"], i; r = row(t); assert r["status"] == "open" and r["asked_at"] and r["unread"] and r["cc"] == ["boss@shop.test"], r
    # only the number in the subject: it counts for the customer, not for a stranger
    drop(put(s, f"Drawer stuck {U} [{num}]", "One more thing")); wait("the answer with a number", lambda: len(items(t, "in")) == 3); drop(put(f"thief{U}@evil.test", f"Hello {U} [{num}]", "let me in")); x = int(wait("a ticket of its own", lambda: find(f"Hello {U} [{num}]"))); assert x != t and len(items(t, "in")) == 3
    fake = re.sub(r"\.[0-9a-f]{20}@", "." + "0" * 20 + "@", out); drop(put(f"thief{U}@evil.test", f"Forged {U}", "x", {"In-Reply-To": fake})); wait("a forged number", lambda: find(f"Forged {U}")); assert len(items(t, "in")) == 3
    # absences and emails that did not arrive are notes, newsletters are nothing, a colleague writes a note
    n = len(sent(s)); drop(put(s, "Absent", "I am away", {"In-Reply-To": out, "Auto-Submitted": "auto-replied"})); wait("the absence", lambda: len(items(t, "note")) == 1); assert row(t)["status"] == "open"
    drop(put("MAILER-DAEMON@mx.test", "Undelivered", "No such user", {"References": out})); wait("the bounce", lambda: len(items(t, "note")) == 2); assert items(t, "note")[1]["data"]["auto"] == "bounce"
    drop(put("Hamza <hamza@northwind.test>", "Re: x", "I know this customer", {"In-Reply-To": out})); wait("the colleague", lambda: len(items(t, "note")) == 3)
    drop(put(f"news{U}@shop.test", f"Sale {U}", "buy", {"List-Unsubscribe": "<https://x>"})); drop(put(f"shop{U}@shop.test", f"Order export {U}", "done", {"Auto-Submitted": "auto-generated"})); x = int(wait("a ticket of a program", lambda: find(f"Order export {U}"))); ready(x); time.sleep(1); assert not find(f"Sale {U}") and not sent(f"shop{U}@shop.test") and len(sent(s)) == n, "machines get no answer"
    adm("PATCH", f"/r/ticket_boxes/{b['id']}", {"ignore": ["evil.test"]}); drop(put(f"thief{U}@mail.evil.test", f"Again {U}", "x")); drop(put(s, f"After {U}", "x")); wait("the email after", lambda: find(f"After {U}")); assert not find(f"Again {U}")
    # solved: one email that asks how it was; a late answer opens a new ticket
    api("ayesha", "PATCH", f"/r/tickets/{t}", {"status": "resolved"}); m = wait("the email at the end", lambda: next((x for x in sent(s) if "is solved" in x["text"] and num in x["text"]), None)); assert "How did we do?" in m["text"] and "Rate our help" in m["text"]
    drop(put(s, "Re: x", "Not yet", {"In-Reply-To": out})); wait("open again", lambda: row(t)["status"] == "open" and row(t)["reopened"] == 1); api("ayesha", "PATCH", f"/r/tickets/{t}", {"status": "resolved"}); sql(f"UPDATE tickets SET resolved_at=now()-interval '20 days' WHERE id={t}"); drop(put(s, f"Re: Late {U}", "And now?", {"In-Reply-To": out})); x = int(wait("a ticket that follows", lambda: find(f"Late {U}"))); assert row(x)["follows"] == t and api("ayesha", "GET", f"/tickets/{x}")["ticket"]["follows_ref"] == num

def t_hook():
    b = adm("POST", "/r/ticket_boxes", {"name": "Fwd " + U, "address": f"fwd{U}@northwind.test", "how": "forward"}); u = "/hooks/mail/" + b["token"]; raw = put(f"om{U}@shop.test", f"Forwarded {U}", "By a service").as_bytes()
    def post(path, d, h): 
        try: return urllib.request.urlopen(urllib.request.Request(WEB + path, d, h)).status
        except urllib.error.HTTPError as e: return e.code
    assert post(u, raw, {"Content-Type": "message/rfc822"}) == 200 and post(u, raw, {"Content-Type": "message/rfc822"}) == 200; ready(int(find(f"Forwarded {U}"))); assert sql(f"SELECT count(*) FROM tickets WHERE subject='Forwarded {U}'") == "1", "the same email twice is one ticket"
    d = urllib.parse.urlencode({"body-mime": put(f"om{U}@shop.test", f"Mailgun {U}", "x").as_string()}).encode(); assert post(u, d, {"Content-Type": "application/x-www-form-urlencoded"}) == 200 and find(f"Mailgun {U}")
    assert post(u, b"nothing", {"Content-Type": "text/plain"}) == 400 and post("/hooks/mail/" + "0" * 64, raw, {}) == 404; adm("PATCH", f"/r/ticket_boxes/{b['id']}", {"enabled": False}); assert post(u, raw, {}) == 404

def t_sort():
    refused("people", "admin", "POST", "/r/ticket_teams", {"name": "x" + U, "people": []}); tm = adm("POST", "/r/ticket_teams", {"name": "Repairs " + U, "people": [A, H], "lead_id": Z, "how": "turns"})["id"]; bill = adm("POST", "/r/ticket_teams", {"name": "Bills " + U, "people": [Z]})["id"]
    kd = adm("POST", "/r/ticket_kinds", {"name": "Repair " + U, "team_id": tm, "priority": "high"})["id"]; kb = adm("POST", "/r/ticket_kinds", {"name": "Bill " + U, "team_id": bill})["id"]
    refused("sources", "admin", "POST", "/r/ticket_rules", {"name": "x", "sources": ["moon"]}); refused("nix", "admin", "POST", "/r/ticket_rules", {"name": "x", "conds": [{"f": "nix", "o": "is", "v": 1}]})
    adm("POST", "/r/ticket_rules", {"name": "Broken " + U, "position": 1, "words": ["broken", "does not work"], "kind_id": kd, "tags": ["repair"]}); adm("POST", "/r/ticket_rules", {"name": "VIP " + U, "position": 2, "conds": [{"f": "contact_tags", "o": "in", "v": ["vip"]}], "priority": "urgent", "last": True}); adm("POST", "/r/ticket_rules", {"name": "Never " + U, "position": 3, "tags": ["never"], "conds": [{"f": "contact_tags", "o": "in", "v": ["vip"]}]})
    v = contact(1, tags=["vip"])["id"]; new = lambda n, **d: adm("POST", "/r/tickets", {"subject": f"{n} {U}", **d})["id"]
    a, b, c, d = new("The chair is broken", contact_id=v), new("It does not work"), new("Unbroken"), new("Chosen broken", kind_id=kb, priority="low"); [ready(x) for x in (a, b, c, d)]; a, b, c, d = map(row, (a, b, c, d))
    assert a["kind_id"] == kd and a["team_id"] == tm and a["priority"] == "urgent" and set(a["tags"]) == {"repair"} and b["priority"] == "high" and {a["assignee_id"], b["assignee_id"]} == {A, H}, (a, b); assert c["kind_id"] is None and c["assignee_id"] is None and c["tags"] == [], c; assert d["kind_id"] == kb and d["priority"] == "low" and d["team_id"] == bill and d["assignee_id"] is None, d
    e = items(a["id"], "event"); assert e[0]["data"]["rules"] == ["Broken " + U, "VIP " + U] and "person" in e[1]["data"] and e[1]["body"] == "turn", e
    # a move to another team takes it from the person, and the history says who did it
    api("ayesha", "PATCH", f"/r/tickets/{a['id']}", {"team_id": bill}); x = row(a["id"]); assert x["assignee_id"] is None and x["team_id"] == bill; e = items(a["id"], "event")[-1]; assert e["user_id"] == A and e["data"]["team"] == ["Repairs " + U, "Bills " + U], e
    # the one with the fewest, and only up to the limit
    adm("PATCH", f"/r/ticket_teams/{tm}", {"how": "free", "max_open": 1000}); n = new("Also broken", contact_id=v); ready(n); cnt = lambda u: int(sql(f"SELECT count(*) FROM tickets WHERE assignee_id={u} AND status IN ('open','hold') AND merged_into IS NULL AND id<>{n}")); assert cnt(row(n)["assignee_id"]) == min(cnt(A), cnt(H))
    adm("PATCH", f"/r/ticket_teams/{tm}", {"max_open": 1}); sql(f"INSERT INTO tickets(company_id,subject,assignee_id) SELECT 1,'Fill {U}',u FROM unnest(ARRAY[{A},{H}]) u"); n = new("Too much broken"); ready(n); assert row(n)["assignee_id"] is None and row(n)["look_at"], "nobody is free, but it is tried again"
    adm("PATCH", f"/r/ticket_teams/{tm}", {"max_open": 0}); sql(f"UPDATE tickets SET look_at=now() WHERE id={n}"); wait("somebody to take it", lambda: row(n)["assignee_id"])
    # numbers never repeat, whoever writes the line
    q = [int(x) for x in sql(f"SELECT number FROM tickets WHERE company_id=1 ORDER BY id").split()]; assert len(set(q)) == len(q); l = adm("GET", "/r/tickets?" + urllib.parse.urlencode({"q": f"#{row(n)['number']}"}))["rows"]; assert any(x["id"] == n for x in l), l
    assert api("ayesha", "PATCH", f"/r/ticket_teams/{tm}", {"name": "x"}, ok=False)[0] == 403

def t_times():
    refused("times", "admin", "POST", "/r/ticket_targets", {"name": "x", "times": []}); refused("times", "admin", "POST", "/r/ticket_targets", {"name": "x", "times": [{"priority": "high", "first": 0}]}); refused("steps", "admin", "POST", "/r/ticket_targets", {"name": "x", "times": [{"priority": "", "first": 1}], "steps": [{"do": "give_user"}]})
    tm = adm("POST", "/r/ticket_teams", {"name": "Fast " + U, "people": [A, H, Z], "lead_id": Z})["id"]; mails(); lead = "zara@northwind.test"
    adm("POST", "/r/ticket_targets", {"name": "All " + U, "times": [{"priority": "urgent", "first": 0.5, "next": 1, "solve": 4}, {"priority": "", "first": 4, "next": 8, "solve": 48}], "steps": [{"at": "before", "minutes": 10, "do": "tell_person"}, {"at": "late", "minutes": 0, "do": "tell_lead"}, {"at": "late", "minutes": 0, "do": "raise"}, {"at": "late", "minutes": 30, "do": "give_lead"}]})
    key = adm("POST", "/r/api_keys", {"name": "T " + U, "scopes": ["tickets"]}); s = f"kim{U}@shop.test"; hd = {"Authorization": "Bearer " + (key.get("key") or key["once"]["key"])}; WA = WEB + "/v1/tickets"
    def v1(m, p="", d=None):
        c, r = http_(m, "/v1/tickets" + p, d, hd); return c, json.loads(r)
    c, r = v1("POST", "", {"subject": f"Slow {U}", "text": "Where is it?", "name": "Kim Lee", "email": s}); assert c == 200, r; t = r["ticket"]["id"]; ready(t); adm("PATCH", f"/r/tickets/{t}", {"team_id": tm, "assignee_id": A}); ready(t); r = row(t); gap = lambda a, b: round(float(sql(f"SELECT extract(epoch FROM {a}-{b})/60 FROM tickets WHERE id={t}")))
    assert gap("first_due", "created_at") == 240 and gap("solve_due", "created_at") == 2880 and not r["next_due"], r; adm("PATCH", f"/r/tickets/{t}", {"priority": "high"}); adm("PATCH", f"/r/tickets/{t}", {"priority": "urgent"}); ready(t); assert gap("first_due", "created_at") == 30 and gap("solve_due", "created_at") == 240
    due = next(x for x in adm("GET", "/r/tickets?w=" + urllib.parse.quote(json.dumps([{"f": "soon", "o": "is"}])) + "&size=200")["rows"] if x["id"] == t); assert due["due_at"] and due["due_at"][:16] == r["created_at"][:0] + due["due_at"][:16]
    back = lambda m: sql(f"UPDATE tickets SET created_at=created_at-interval '{m} minutes',clock_at=clock_at-interval '{m} minutes',asked_at=asked_at-interval '{m} minutes',dirty=true WHERE id={t}")
    # ten minutes before the end the person hears of it, then it is late: the lead hears of it
    adm("PATCH", f"/r/tickets/{t}", {"priority": "urgent"}); back(22); wait("the reminder", lambda: any(f"Slow {U}" in m["head"]["Subject"] and "is due at" in m["head"]["Subject"] for m in sent("ayesha@northwind.test"))); assert not row(t)["late"] and not any("Late:" in m["head"]["Subject"] and U in m["head"]["Subject"] for m in sent(lead))
    back(10); wait("the lead", lambda: any(m["head"]["Subject"].startswith("Late: the first answer") and U in m["head"]["Subject"] for m in sent(lead))); assert row(t)["late"] == ["first"] and [e["data"]["late"] for e in items(t, "event") if "late" in e["data"]] == ["first"]
    back(30); wait("the lead to get it", lambda: row(t)["assignee_id"] == Z); assert any(e["body"] == "late" and "person" in e["data"] for e in items(t, "event")); time.sleep(1); n = len([m for m in sent(lead) if "Late:" in m["head"]["Subject"] and U in m["head"]["Subject"]]); assert n == 1, "told once"
    # answered: the first target is over, the clock of the solution stands still while the customer must answer
    api("zara", "POST", f"/tickets/{t}/reply", {"text": "It comes tomorrow."}); ready(t); r = row(t); assert r["first_at"] and r["status"] == "waiting" and not r["solve_due"] and not r["next_due"] and 3600 < r["worked"] < 3900, r; l = adm("GET", f"/r/tickets/{t}"); assert l["due_at"] is None and l["late"] == ["first"]
    c, r = v1("POST", f"/{t}/messages", {"text": "It did not come", "written_by": "customer"}); assert c == 200 and len(r["messages"]) == 3 and r["ticket"]["status"] == "open", r; ready(t); assert round(float(sql(f"SELECT extract(epoch FROM next_due-asked_at)/60 FROM tickets WHERE id={t}"))) == 60 and row(t)["solve_due"]
    api("zara", "PATCH", f"/r/tickets/{t}", {"status": "hold"}); ready(t); r = row(t); assert r["next_due"] and not r["solve_due"], r
    # by the clock of a company that is closed now: it is due after the doors open
    g = time.gmtime(); k = adm("POST", "/r/schedules", {"name": "Desk " + U, "timezone": "UTC", "weekly": {str(n): [[f"{(g.tm_hour + 2) % 24:02}:00", f"{(g.tm_hour + 2) % 24:02}:59"]] for n in range(1, 8)}})["id"]; x = adm("GET", "/r/ticket_targets?size=50")["rows"]; x = next(y for y in x if y["name"] == "All " + U); adm("PATCH", f"/r/ticket_targets/{x['id']}", {"schedule_id": k}); wait("the new hours", lambda: int(sql(f"SELECT extract(epoch FROM next_due-now())/60 FROM tickets WHERE id={t}").split(".")[0]) >= 60)
    adm("PATCH", f"/r/ticket_targets/{x['id']}", {"schedule_id": None}); sql(f"DELETE FROM schedules WHERE id={k}")
    # a customer who does not answer: a reminder, then the end
    st = adm("GET", "/ticket-setup")["setup"]; refused("close_days", "admin", "PUT", "/ticket-setup", {**st, "remind_days": 5, "close_days": 5}); refused("prefix", "admin", "PUT", "/ticket-setup", {**st, "prefix": "a b"}); assert api("ayesha", "GET", "/ticket-setup", ok=False)[0] == 403
    adm("PUT", "/ticket-setup", {**st, "remind_days": 2, "close_days": 4}); api("zara", "PATCH", f"/r/tickets/{t}", {"status": "waiting"}); ready(t); sql(f"UPDATE tickets SET status_at=now()-interval '49 hours',dirty=true WHERE id={t}"); m = wait("the reminder for the customer", lambda: next((m for m in sent(s) if "still wait for your answer" in m["text"]), None)); assert "Hello Kim," in m["text"] and row(t)["status"] == "waiting"
    sql(f"UPDATE tickets SET status_at=now()-interval '97 hours',dirty=true WHERE id={t}"); wait("the end", lambda: row(t)["status"] == "resolved"); assert items(t, "event")[-1]["body"] == "silence" or any(e["body"] == "silence" for e in items(t, "event")); wait("the last email", lambda: any("is solved" in m["text"] for m in sent(s)))
    # the API, and what it refuses
    c, r = v1("GET", f"?email={s}"); assert c == 200 and [x["id"] for x in r["tickets"]] == [t] and r["tickets"][0]["late"] and r["next"] is None, r; assert v1("PATCH", f"/{t}", {"category": "nope"})[0] == 400 and v1("PATCH", f"/{t}", {})[0] == 400 and v1("GET", "/999999999")[0] == 404 and v1("POST", "", {"text": "x", "email": "no"})[0] == 400
    c, r = v1("PATCH", f"/{t}", {"status": "open", "assignee_email": "hamza@northwind.test"}); assert c == 200 and r["ticket"]["assignee_email"] == "hamza@northwind.test" and r["ticket"]["status"] == "open", r; c, r = v1("POST", f"/{t}/messages", {"text": "Only for us", "written_by": "note"}); assert r["messages"][-1]["written_by"] == "note" and not any("Only for us" in m["text"] for m in sent(s))

def t_merge():
    mails(); a = adm("POST", "/r/tickets", {"subject": "One " + U, "email": f"a{U}@shop.test", "body": "Written down"})["id"]; b = adm("POST", "/r/tickets", {"subject": "Two " + U, "email": f"b{U}@shop.test", "tags": ["x"]})["id"]; [ready(x) for x in (a, b)]
    f = json.loads(up("photo.png", "image/png", b"\x89PNG\r\n\x1a\n000")); api("ayesha", "POST", f"/tickets/{a}/reply", {"note": True, "text": "Look", "files": [f["id"]]}); refused("into", "ayesha", "POST", f"/tickets/{a}/merge", {"into": a}); refused("into", "ayesha", "POST", f"/tickets/{a}/merge", {"into": 99999999})
    api("ayesha", "POST", f"/tickets/{a}/merge", {"into": b}); r = row(b); assert r["cc"] == [f"a{U}@shop.test"] and [i["body"] for i in items(b, "note")] == ["Look", "Written down"] and items(b, "event")[-1]["data"]["merged"].endswith("One " + U), (r, items(b)); assert sql(f"SELECT ticket_id FROM media_files WHERE id={f['id']}") == str(b)
    r = row(a); assert r["merged_into"] == b and r["status"] == "resolved"; assert not any(x["id"] == a for x in adm("GET", f"/r/tickets?q={U}")["rows"]); ready(a); time.sleep(1); assert not sent(f"a{U}@shop.test"), "a joined ticket is not a solved one"
    p = api("ayesha", "GET", f"/tickets/{a}"); assert p["ticket"]["merged_ref"] == "#" + str(row(b)["number"]); assert api("ayesha", "POST", f"/tickets/{a}/reply", {"text": "x"}, ok=False)[0] == 409 and api("ayesha", "POST", f"/tickets/{a}/merge", {"into": b}, ok=False)[0] == 409
    # deleting a ticket takes its files with it
    adm("DELETE", f"/r/tickets/{b}"); assert not sql(f"SELECT 1 FROM media_files WHERE id={f['id']}") and not sql(f"SELECT 1 FROM tickets WHERE id={a}")
    # a new ticket that writes to the customer first
    refused("to", "ayesha", "POST", "/tickets/new", {"subject": "Hi " + U, "text": "x", "send": True}); n = api("ayesha", "POST", "/tickets/new", {"subject": "Hi " + U, "text": "We looked at your sofa.", "send": True, "to": f"c{U}@shop.test", "status": "open"})["id"]; m = got(f"c{U}@shop.test", "Hi " + U); assert m["head"]["Subject"].startswith("Hi ") and "sofa" in m["text"]; r = row(n); assert r["made_by"] == A and r["assignee_id"] == A and r["status"] == "open" and not r["first_need"], r
    m = json.loads(sql("SELECT coalesce(json_agg(kind),'[]') FROM emails WHERE to_email='c%s@shop.test'" % U)); assert m == ["ticket"], ("no confirmation for what we began", m)

def up(name, mime, b, who="ayesha"):
    from live import tokens; api(who, "GET", "/me"); bd = "zz" + U; d = f'--{bd}\r\nContent-Disposition: form-data; name="file"; filename="{name}"\r\nContent-Type: {mime}\r\n\r\n'.encode() + b + f"\r\n--{bd}--\r\n".encode()
    return urllib.request.urlopen(urllib.request.Request(BASE + "/api/tickets/files", d, {"Content-Type": "multipart/form-data; boundary=" + bd, "Authorization": "Bearer " + tokens[who][0]})).read()

def t_pages():
    mails(); k = adm("POST", "/r/ticket_kinds", {"name": "Parcel " + U})["id"]; adm("POST", "/r/ticket_kinds", {"name": "Secret " + U, "public": False}); st = adm("GET", "/ticket-setup")["setup"]; u = "/support/" + st["page_code"]; assert web(u)[0] == 404, "it is off"
    adm("PUT", "/ticket-setup", {**st, "page": True, "page_title": "Help <b>desk</b>", "page_intro": "Write to us", "page_phone": True, "page_code": "stolen"}); c, h, hd = web(u); assert c == 200 and "Help &lt;b&gt;desk" in h and "Parcel " + U in h and "Secret " + U not in h and "script" not in hd["Content-Security-Policy"].replace("script-src", ""), h
    s = f"lena{U}@shop.test"; f = {"name": "Lena <i>K", "email": s, "phone": "", "kind": k, "subject": f"My parcel {U}", "text": "It is lost.\n<script>x</script>"}
    for bad, w in (({"email": "lena"}, "full email"), ({"kind": 0}, "Choose what"), ({"text": ""}, "what happened"), ({"phone": "12"}, "phone number"), ({"name": ""}, "your name")): c, h, _ = web(u, {**f, **bad}); assert c == 400 and w in h and f"My parcel {U}" in h, (bad, c)
    assert web(u, f, [("x.exe", "application/octet-stream", b"MZ")])[0] == 400; c, h, _ = web(u, {**f, "_website": "http://spam"}); assert c == 200 and "Thank you" in h and not find(f"My parcel {U}")
    c, h, hd = web(u, f, [("bill.pdf", "application/pdf", b"%PDF-1.4 x")]); assert c == 303 and "/ticket/" in hd["Location"], (c, h); at = hd["Location"].split("?")[0]; t = int(find(f"My parcel {U}")); ready(t); r = row(t); assert r["source"] == "page" and r["kind_id"] == k and r["email"] == s; got(s, "My parcel")
    c, h, hd = web(at + "?new=1"); assert "We have your message" in h and "&lt;script&gt;" in h and "bill.pdf" in h and "noindex" in hd["X-Robots-Tag"] and "Lena &lt;i&gt;K" in h, h
    api("ayesha", "POST", f"/tickets/{t}/reply", {"note": True, "text": "Internal word"}); api("ayesha", "POST", f"/tickets/{t}/reply", {"text": "We look for it."}); c, h, _ = web(at); assert "We look for it." in h and "Ayesha Khan" in h and "Internal word" not in h and "We wait for your answer" in h, h
    assert web(at, {"text": " "})[0] == 400; assert web(at, {"text": "Any news?"})[0] == 303 and row(t)["status"] == "open" and items(t, "in")[1]["body"] == "Any news?"; assert web(at, {"text": "x", "rating": "5"})[0] == 303 and row(t)["rating"] is None, "no rating before the end"
    # solved with the answer: one email, with the way to the rating
    n = len(sent(s)); api("ayesha", "POST", f"/tickets/{t}/reply", {"text": "Found it.", "status": "resolved"}); m = wait("the last answer", lambda: next((m for m in sent(s) if "Found it." in m["text"]), None)); assert "How did we do?" in m["text"] and at in m["text"]; ready(t); time.sleep(1.5); assert len(sent(s)) == n + 1, "one email, not two"
    c, h, _ = web(at); assert 'name="rating"' in h and "Solved" in h; assert web(at, {"rating": "9"})[0] == 400; assert web(at, {"rating": "2", "text": "Too slow"})[0] == 303; r = row(t); assert r["rating"] == 2 and r["rating_text"] == "Too slow" and r["status"] == "resolved"; assert 'name="rating"' not in web(at)[1]
    wait("the person to hear of it", lambda: any("Bad rating (2 of 5)" in m["head"]["Subject"] and U in m["head"]["Subject"] for m in sent("ayesha@northwind.test")))
    d = adm("GET", "/reports/tickets?range=today"); assert d["totals"]["opened"] >= 1 and d["totals"]["rating"] and any(x["name"] == "Parcel " + U and x["solved"] == 1 for x in d["kinds"]) and any(x["text"] == "Too slow" for x in d["said"]) and len(d["ratings"]) == 5, d["totals"]
    sql(f"UPDATE tickets SET resolved_at=now()-interval '20 days' WHERE id={t}"); c, h, _ = web(at); assert "This request is closed" in h and web(at, {"text": "hello"})[0] == 400; assert web("/ticket/" + "a" * 64)[0] == 404
    adm("PUT", "/ticket-setup", {**st, "page": True, "sender": "company"}); assert ">Northwind Living</b>" in web(at)[1] and "Ayesha" not in web(at)[1]; adm("PUT", "/ticket-setup", {**st, "page": False}); assert web(u)[0] == 404

def t_ai():
    from ready import ai_ready
    ai_ready(); t = adm("POST", "/r/tickets", {"subject": "AI " + U, "body": "The customer asks for the delivery time to Lahore."})["id"]
    d = api("ayesha", "POST", f"/tickets/{t}/ai", {"do": "summary"}); assert d["text"], d; d = api("ayesha", "POST", f"/tickets/{t}/ai", {"do": "draft", "text": "one day"}); assert d["text"], d; assert api("ayesha", "POST", f"/tickets/{t}/ai", {"do": "dance"}, ok=False)[0] == 400

KEEP = ("ticket_targets", "ticket_rules", "ticket_boxes")
def after(on, st):
    sql("UPDATE ticket_boxes SET address=substr(address,6) WHERE company_id=1 AND address LIKE 'away-%'")
    for t in KEEP: sql(f"UPDATE {t} SET enabled=true WHERE id=ANY('{{{on[t]}}}')")
    c = [k for k in st if k not in ("company_id", "last_number")]; sql(f"UPDATE ticket_setup s SET ({','.join(c)})=(SELECT {','.join('x.' + k for k in c)} FROM json_populate_record(NULL::ticket_setup,'{json.dumps(st)}'::json) x) WHERE company_id=1")

if __name__ == "__main__":
    import traceback; bad = 0; on = {t: sql(f"SELECT coalesce(string_agg(id::text,','),'') FROM {t} WHERE company_id=1 AND enabled") for t in KEEP}; st = json.loads(sql("SELECT row_to_json(s) FROM ticket_setup s WHERE company_id=1")); clean()
    for n in sys.argv[1:] or ["mail", "hook", "sort", "times", "merge", "pages", "ai"]:
        clean()
        try: globals()["t_" + n](); print("PASS", n, flush=True)
        except Exception as e: bad += 1; print("FAIL", n, type(e).__name__, str(e)[:1200]); traceback.print_exc(limit=3)
    clean(); after(on, st); sys.exit(bad)
