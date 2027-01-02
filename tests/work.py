#!/usr/bin/env python3
"""The daily work in the CRM: sharing out leads, many rows at once, emails that people write, meetings, booking pages and calendars from elsewhere.
Needs tests/mailmock.py. Run all, or name parts: tests/work.py leads booking"""
import datetime as dt, http.server, json, os, re, sys, threading, time, urllib.parse, urllib.request
from live import BASE, api, http_, sql, wait
from providers import refused
U = f"{int(time.time()) % 1000:03}{os.getpid() % 1000:03}"; ph = lambda n: "0303" + U + str(n)
uid = lambda n: int(sql(f"SELECT id FROM users WHERE email='{n}@northwind.test'")); A, H, Z = uid("ayesha"), uid("hamza"), uid("zara")
ME = "http://127.0.0.1:9601"; box = lambda: json.loads(urllib.request.urlopen(ME + "/_log").read())
def got(to, words="", secs=25): return wait(f"an email to {to} {words}", lambda: next((m for m in reversed(box()) if to in m["to"] and words in m["head"]["Subject"]), None), secs)
SRV = {"host": "127.0.0.1", "port": 9600, "security": "none", "username": "crm", "password": "mail-pass"}
now = lambda: dt.datetime.now(dt.timezone.utc); iso = lambda t: t.isoformat()
def contact(n, who="admin", **d): return api(who, "POST", "/r/contacts", {"name": f"Lead {n} {U}", "phone": ph(n), **d})
def owner(i): return int(sql(f"SELECT coalesce(owner_id,0) FROM contacts WHERE id={i}"))
def clean():
    for t, c in (("lead_rules", f"name LIKE '%{U}'"), ("meetings", f"title LIKE '%{U}%'"), ("booking_pages", f"name LIKE '%{U}'"), ("contacts", f"phone LIKE '%303{U}%'"), ("email_texts", f"name LIKE '%{U}'"), ("calendar_links", f"name LIKE '%{U}'"), ("schedules", f"name LIKE '%{U}'"), ("tasks", f"title LIKE '%{U}'")): sql(f"DELETE FROM {t} WHERE {c}")
    sql("UPDATE lead_rules SET enabled=true WHERE 'leadads'=ANY(sources)")
def mails(): sql("DELETE FROM mail_accounts WHERE company_id=1"); return api("admin", "POST", "/r/mail_accounts", {**SRV, "name": "Main " + U, "from_email": "crm@northwind.test", "from_name": "Northwind"})

def t_leads():
    sql("UPDATE lead_rules SET enabled=false WHERE 'leadads'=ANY(sources)")
    refused("people", "admin", "POST", "/r/lead_rules", {"name": "x", "people": []}); refused("sources", "admin", "POST", "/r/lead_rules", {"name": "x", "sources": ["moon"], "people": [{"user_id": A}]}); refused("nix", "admin", "POST", "/r/lead_rules", {"name": "x", "people": [{"user_id": A}], "conds": [{"f": "nix", "o": "is", "v": 1}]})
    assert api("ayesha", "GET", "/r/lead_rules", ok=False)[0] == 403
    r = api("admin", "POST", "/r/lead_rules", {"name": "Lahore " + U, "position": 0, "sources": ["manual"], "conds": [{"f": "city", "o": "is", "v": "Lahore"}], "people": [{"user_id": A, "weight": 2}, {"user_id": H}], "minutes": 60})["id"]
    ids = [contact(n, city="Lahore")["id"] for n in range(1, 7)]; out = contact(7, city="Multan")["id"]
    wait("six leads to be shared", lambda: all(owner(i) for i in ids)); who = [owner(i) for i in ids]; assert who.count(A) == 4 and who.count(H) == 2 and who[:3].count(H) == 1, ("two for Ayesha, one for Hamza", who)
    assert owner(out) == 0 and not sql(f"SELECT 1 FROM lead_waiting WHERE contact_id={out}"), "a contact without a rule does not wait"
    t = json.loads(sql(f"SELECT row_to_json(t) FROM tasks t WHERE contact_id={ids[0]}")); assert t["assignee_id"] == who[0] and t["kind"] == "call" and not t["done_at"], t
    due = sql(f"SELECT extract(epoch FROM due_at-at)::int FROM lead_log WHERE contact_id={ids[0]}"); assert abs(int(due) - 3600) < 5, due
    # getting in touch: a note counts, and closes the task
    mine = ids[who.index(A)]; api("ayesha", "POST", "/r/notes", {"contact_id": mine, "body": "Called from my mobile"}); wait("the first contact", lambda: sql(f"SELECT 1 FROM lead_log WHERE contact_id={mine} AND touched_at IS NOT NULL")); assert sql(f"SELECT done_at IS NOT NULL FROM tasks WHERE contact_id={mine}") == "t"
    his = ids[who.index(H)]; api("hamza", "PATCH", f"/r/contacts/{his}", {"status": "contacted"}); assert sql(f"SELECT touched_at IS NOT NULL FROM lead_log WHERE contact_id={his}") == "t"
    # nobody called in time: the next person gets it, with the same task
    late = next(i for i in ids if i not in (mine, his)); was = owner(late); sql(f"UPDATE lead_log SET due_at=now()-interval '1 minute' WHERE contact_id={late}"); wait("the lead to move on", lambda: owner(late) != was); assert owner(late) == (H if was == A else A)
    assert sql(f"SELECT string_agg(why,',' ORDER BY id) FROM lead_log WHERE contact_id={late}") == "rule,late" and sql(f"SELECT count(*)||'-'||min(assignee_id) FROM tasks WHERE contact_id={late}") == f"1-{owner(late)}"
    # after everybody had it, somebody is told and it stays
    last = owner(late); sql(f"UPDATE lead_log SET due_at=now()-interval '1 minute' WHERE contact_id={late} AND ended_at IS NULL"); wait("the end of the round", lambda: sql(f"SELECT 1 FROM lead_log WHERE contact_id={late} AND ended_at IS NULL AND late_at IS NOT NULL")); time.sleep(1); assert owner(late) == last
    # the fewest open leads, and a limit
    api("admin", "PATCH", f"/r/lead_rules/{r}", {"max_open": 1, "how": "free"}); held = contact(8, city="Lahore")["id"]; wait("a lead that waits", lambda: sql(f"SELECT 1 FROM lead_waiting WHERE contact_id={held} AND held")); s = api("admin", "GET", "/leads/state"); assert s["waiting"]["held"] >= 1 and {p["id"] for p in s["people"]} >= {A, H} and next(x for x in s["rules"] if x["id"] == r)["given"] >= 7, s
    api("admin", "PATCH", f"/r/lead_rules/{r}", {"max_open": 0}); sql("UPDATE lead_waiting SET next_at=now()"); wait("the lead that waited", lambda: owner(held))
    few = min((A, H), key=lambda u: int(sql(f"SELECT count(*) FROM contacts WHERE owner_id={u} AND id<>{held} AND status IN ('new','contacted')")) / (2 if u == A else 1)); assert owner(held) == few
    # only people with the panel open: nobody has it
    api("admin", "PATCH", f"/r/lead_rules/{r}", {"present": True}); away = contact(9, city="Lahore")["id"]; wait("nobody is there", lambda: sql(f"SELECT 1 FROM lead_waiting WHERE contact_id={away} AND held")); api("admin", "PATCH", f"/r/contacts/{away}", {"owner_id": Z}); assert not sql(f"SELECT 1 FROM lead_waiting WHERE contact_id={away}") and sql(f"SELECT why FROM lead_log WHERE contact_id={away}") == "hand"
    # shared out by hand, from the list
    api("admin", "PATCH", f"/r/lead_rules/{r}", {"present": False, "how": "turns"}); d = api("admin", "POST", f"/leads/share/{r}?" + urllib.parse.urlencode({"q": U, "f.city": "Multan"}), {"all": True}); assert d["done"] == 1, d; wait("the shared lead", lambda: owner(out))
    d = api("admin", "GET", "/reports/leads?range=today"); assert d["totals"]["given"] >= 9 and any(x["name"] == "Ayesha Khan" for x in d["rows"]) and len(d["speed"]) == 5, d["totals"]
    # hours: a lead at night is due in the morning
    day = {str(n): [["09:00", "17:00"]] for n in range(1, 8)}; k = api("admin", "POST", "/r/schedules", {"name": "Desk " + U, "timezone": "UTC", "weekly": {}})["id"]; h = now().hour
    api("admin", "PATCH", f"/r/schedules/{k}", {"weekly": {str(n): [[f"{(h + 2) % 24:02}:00", f"{(h + 3) % 24:02}:00"]] for n in range(1, 8)} if h < 20 else {str(n): [["02:00", "03:00"]] for n in range(1, 8)}}); api("admin", "PATCH", f"/r/lead_rules/{r}", {"schedule_id": k, "minutes": 10})
    api("admin", "DELETE", f"/r/contacts/{away}"); n = contact(9, city="Lahore")["id"]; wait("a lead outside of the hours", lambda: owner(n)); m = sql(f"SELECT extract(minute FROM due_at AT TIME ZONE 'UTC')||' '||(due_at>now()+interval '40 minutes') FROM lead_log WHERE contact_id={n}"); assert m == "10 true", m

def t_bulk():
    ids = [contact(n, tags=["old", "keep"], city="Sukkur" + U)["id"] for n in range(1, 5)]
    d = api("ayesha", "POST", "/r/contacts/bulk", {"ids": ids[:2], "set": {"status": "qualified", "owner_id": H}, "add": {"tags": ["fair"]}, "cut": {"tags": ["old"]}}); assert d == {"bin": [], "done": 2, "failed": 0, "why": ""}, d
    c = api("admin", "GET", f"/r/contacts/{ids[0]}"); assert c["status"] == "qualified" and c["owner_id"] == H and c["tags"] == ["keep", "fair"], c
    d = api("admin", "POST", "/r/contacts/bulk?" + urllib.parse.urlencode({"w": json.dumps([{"f": "city", "o": "is", "v": "Sukkur" + U}])}), {"all": True, "set": {"job_title": "Buyer"}}); assert d["done"] == 4, d
    refused("", "admin", "POST", "/r/contacts/bulk", {"ids": []}); refused("", "admin", "POST", "/r/contacts/bulk", {"ids": ids}); refused("name", "admin", "POST", "/r/contacts/bulk", {"ids": ids, "add": {"name": ["x"]}})
    d = api("admin", "POST", "/r/contacts/bulk", {"ids": ids, "set": {"status": "nope"}}); assert d["done"] == 0 and d["failed"] == 4 and d["why"], d
    assert api("ayesha", "POST", "/r/users/bulk", {"ids": [H], "set": {"name": "x"}}, ok=False)[0] == 403
    other = sql("SELECT id FROM contacts WHERE company_id<>1 LIMIT 1") or "999999999"; d = api("admin", "POST", "/r/contacts/bulk", {"ids": [int(other)], "delete": True}); assert d["done"] == 0
    st = api("admin", "GET", "/r/stages?size=50")["rows"]; lost = next(s for s in st if s["kind"] == "lost"); dl = api("admin", "POST", "/r/deals", {"title": "Bulk " + U})["id"]; d = api("admin", "POST", "/r/deals/bulk", {"ids": [dl], "set": {"stage_id": lost["id"]}}); assert d["failed"] == 1 and "lost" in d["why"], d
    d = api("admin", "POST", "/r/contacts/bulk", {"ids": ids, "delete": True}); assert d["done"] == 4 and not sql(f"SELECT 1 FROM contacts WHERE id={ids[0]}"); api("admin", "DELETE", f"/r/deals/{dl}")

def t_email():
    mails(); to = f"rabia{U}@shop.test"; c = contact(1, email=to, organization="Lamp " + U)["id"]; no = contact(2)["id"]
    t = api("ayesha", "POST", "/r/email_texts", {"name": "Hello " + U, "subject": "For {{first_name}}", "body": "Hi {{name}} of {{organization}}, {{me}} here."}); o = api("ayesha", "GET", "/email/options"); assert o["company"] and not o["own"] and any(x["id"] == t["id"] for x in o["texts"]), o
    d = api("ayesha", "POST", "/email/send", {"ids": [c], "subject": "For {{first_name}}", "text": "Hi {{name}} of {{organization}}, {{me}} here.\n\nSee https://northwind.example/a?b=1&c=2.\n<b>x</b>", "cc": ["boss@shop.test"], "from": "company"}); assert d["done"] == 1
    m = got(to); assert m["head"]["Subject"] == "For Lead" and "Ayesha Khan (Northwind Living)" in m["head"]["From"] and "crm@northwind.test" in m["head"]["From"] and m["head"]["Reply-To"] == "ayesha@northwind.test" and "boss@shop.test" in m["to"] and "Auto-Submitted" not in m["head"], m["head"]
    assert f"of Lamp {U}, Ayesha Khan here" in m["text"] and '<a href="https://northwind.example/a?b=1&amp;c=2">' in m["html"] and "<b>" not in m["html"], m["html"]
    line = next(i for i in api("ayesha", "GET", f"/contacts/{c}/timeline")["items"] if i["type"] == "email"); assert line["b"] == "For Lead" and line["by"] == "Ayesha Khan" and line["a"] in ("sent", "pending"), line
    x = api("ayesha", "GET", f"/email/{line['id']}"); assert x["mine"] and x["cc"] == ["boss@shop.test"], x
    refused("", "ayesha", "POST", "/email/send", {"ids": [no], "subject": "x", "text": "y"}); refused("cc", "ayesha", "POST", "/email/send", {"ids": [c], "subject": "x", "text": "y", "cc": ["a@b.test, c@d.test"]}); refused("from", "ayesha", "POST", "/email/send", {"ids": [c], "subject": "x", "text": "y", "from": "own"})
    # later, and taken back
    api("ayesha", "POST", "/email/send", {"ids": [c], "subject": "Later " + U, "text": "y", "at": iso(now() + dt.timedelta(hours=2))}); i = next(i for i in api("ayesha", "GET", f"/contacts/{c}/timeline")["items"] if i["b"] == "Later " + U); assert i["a"] == "waiting", i
    assert api("hamza", "DELETE", f"/email/{i['id']}", ok=False)[0] == 409; api("ayesha", "DELETE", f"/email/{i['id']}"); assert api("ayesha", "DELETE", f"/email/{i['id']}", ok=False)[0] == 409
    # the own mailbox
    refused("host", "ayesha", "PUT", "/me/mailbox", {**SRV, "host": "http://x/", "from_email": "a@b.test"}); b = api("ayesha", "PUT", "/me/mailbox", {**SRV, "from_email": "ayesha.khan@northwind.test", "from_name": "Ayesha"})["box"]; assert b["has_password"] and "password" not in b, b
    assert api("ayesha", "POST", "/me/mailbox")["problem"] == ""; got("ayesha.khan@northwind.test", "Test of your"); refused("password", "ayesha", "PUT", "/me/mailbox", {**SRV, "host": "localhost", "password": "", "from_email": "a@b.test"})
    api("ayesha", "POST", "/email/send", {"ids": [c], "subject": "Own " + U, "text": "From me", "from": "own"}); m = got(to, "Own " + U); assert m["head"]["From"] == 'Ayesha <ayesha.khan@northwind.test>', m["head"]
    assert not any(a["from_email"] == "ayesha.khan@northwind.test" for a in api("admin", "GET", "/r/mail_accounts")["rows"]), "nobody else sees it"; assert not api("hamza", "GET", "/me/mailbox").get("box")
    # to many at once, with a way to stop it
    c2 = contact(3, email=f"omar{U}@shop.test")["id"]; d = api("ayesha", "POST", "/email/send?" + urllib.parse.urlencode({"q": U}), {"all": True, "subject": "News " + U, "text": "Dear {{first_name}}"}); assert d == {"done": 2, "skipped": 1}, d
    m = got(f"omar{U}@shop.test", "News"); stop = re.search(r"https?://\S+/stop-emails/\S+", m["text"]).group(0); assert m["head"]["List-Unsubscribe"] == f"<{stop}>"; path = urllib.parse.urlparse(stop).path
    assert http_("GET", path)[0] == 200 and api("admin", "GET", f"/r/contacts/{c2}")["email_off_at"] is None, "opening the page alone stops nothing"; assert http_("POST", path)[0] == 200 and api("admin", "GET", f"/r/contacts/{c2}")["email_off_at"]; assert http_("POST", path[:-1] + ("0" if path[-1] != "0" else "1"))[0] == 404
    d = api("ayesha", "POST", "/email/send", {"ids": [c, c2], "subject": "Again " + U, "text": "x"}); assert d == {"done": 1, "skipped": 1}, d; api("ayesha", "PUT", f"/contacts/{c2}/emails", {"on": True}); assert not api("admin", "GET", f"/r/contacts/{c2}")["email_off_at"]
    api("ayesha", "DELETE", "/me/mailbox"); assert not api("ayesha", "GET", "/me/mailbox").get("box")

def t_meetings():
    mails(); c = contact(1, email=f"nida{U}@shop.test")["id"]; a = now().replace(microsecond=0) + dt.timedelta(days=2)
    refused("ends_at", "ayesha", "POST", "/r/meetings", {"title": "x", "starts_at": iso(a), "ends_at": iso(a)}); other = int(sql("SELECT min(id) FROM users WHERE company_id=2")); x = api("ayesha", "POST", "/r/meetings", {"title": "x", "starts_at": iso(a), "ends_at": iso(a + dt.timedelta(hours=1)), "others": [999999, other]}); assert x["others"] == [], x; api("ayesha", "DELETE", f"/r/meetings/{x['id']}")  # people who are gone, or of another company, drop out
    m = api("ayesha", "POST", "/r/meetings", {"title": "Visit " + U, "kind": "visit", "place": "Showroom", "starts_at": iso(a), "ends_at": iso(a + dt.timedelta(hours=1)), "contact_id": c, "others": [H], "invite": True}); i = m["id"]; assert m["user_id"] == A and m["status"] == "planned" and "once" not in m, m
    x = got(f"nida{U}@shop.test", "Your meeting"); f = x["files"][0]; assert "Showroom" in x["text"] and "BEGIN:VEVENT" in json.dumps(f), x["files"]; got("hamza@northwind.test", "New meeting")
    api("ayesha", "PATCH", f"/r/meetings/{i}", {"starts_at": iso(a + dt.timedelta(hours=3)), "ends_at": iso(a + dt.timedelta(hours=4))}); got(f"nida{U}@shop.test", "New time"); n = len(box()); api("ayesha", "PATCH", f"/r/meetings/{i}", {"notes": "Bring samples"}); time.sleep(1); assert len(box()) == n, "a note tells nobody"
    q = lambda who, u: api(who, "GET", "/calendar?" + urllib.parse.urlencode({"from": iso(now()), "to": iso(now() + dt.timedelta(days=7)), "user": u})); assert any(x["id"] == i for x in q("hamza", "me")["meetings"]) and not any(x["id"] == i for x in q("zara", "me")["meetings"]) and any(x["id"] == i for x in q("zara", "all")["meetings"])
    # reminders go out once
    sql(f"UPDATE meetings SET starts_at=now()+interval '50 minutes',ends_at=now()+interval '110 minutes',created_at=now()-interval '3 days',updated_at=now()-interval '3 days' WHERE id={i}"); got(f"nida{U}@shop.test", "Reminder", 40); assert sorted(json.loads(sql(f"SELECT to_json(told) FROM meetings WHERE id={i}"))) == [60, 1440]
    # the calendar for the phone
    u = api("ayesha", "POST", "/me/calendars/address")["address"]; p = urllib.parse.urlparse(u).path; k, b = http_("GET", p); assert k == 200 and f"SUMMARY:Visit {U}" in b.decode() and "Lead 1" in b.decode(); api("ayesha", "POST", "/me/calendars/address"); assert http_("GET", p)[0] == 404, "the old address ends"; api("ayesha", "DELETE", "/me/calendars/address")
    api("ayesha", "PATCH", f"/r/meetings/{i}", {"status": "cancelled"}); x = got(f"nida{U}@shop.test", "Cancelled"); assert "METHOD:CANCEL" in json.dumps(x["files"]); d = api("admin", "GET", "/reports/meetings?range=30d"); assert d["totals"]["n"] >= 1 and d["rows"], d
    assert any(x["type"] == "meeting" for x in api("ayesha", "GET", f"/contacts/{c}/timeline")["items"])

def form(path, d): 
    r = urllib.request.Request(BASE + path, urllib.parse.urlencode(d).encode(), method="POST"); op = urllib.request.build_opener(type("N", (urllib.request.HTTPRedirectHandler,), {"redirect_request": lambda *a: None}))
    try: x = op.open(r); return x.status, x.read().decode(), ""
    except urllib.error.HTTPError as e: return e.code, e.read().decode(), e.headers.get("Location", "")
def times(path): return [urllib.parse.parse_qs(urllib.parse.urlparse(x.replace("&amp;", "&")).query)["at"][0] for x in re.findall(r'href="(\?at=[^"]+)"', http_("GET", path)[1].decode())]

def t_booking():
    mails(); sql("UPDATE lead_rules SET enabled=false WHERE 'leadads'=ANY(sources)"); k = api("admin", "POST", "/r/schedules", {"name": "Book " + U, "timezone": "Asia/Karachi", "weekly": {str(n): [["10:00", "12:00"]] for n in range(1, 8)}})["id"]
    refused("people", "admin", "POST", "/r/booking_pages", {"name": "x"}); refused("code", "admin", "POST", "/r/booking_pages", {"name": "x", "code": "a b", "people": [A]}); assert api("ayesha", "POST", "/r/booking_pages", {"name": "x", "people": [A]}, ok=False)[0] == 403
    refused("need_phone", "admin", "POST", "/r/booking_pages", {"name": "x", "people": [A], "need_phone": False})
    p = api("admin", "POST", "/r/booking_pages", {"name": "Advice " + U, "code": "advice-" + U, "people": [A, H], "schedule_id": k, "minutes": 30, "step": 30, "notice_min": 0, "days": 12, "questions": [{"name": "What do you need?", "need": True}], "tag": "booked", "change_min": 60}); path = "/book/" + p["code"]
    c, b = http_("GET", path + "?tz=Asia/Karachi"); h = b.decode(); assert c == 200 and "Advice " + U in h and "10:00" in h or "11:" in h, h[-1500:]; day = (now() + dt.timedelta(days=9, hours=5)).strftime("%Y-%m-%d"); l = times(f"{path}?tz=Asia/Karachi&day={day}"); assert len(l) == 4 and l[0] == day + "T05:00:00Z", l
    assert "<b>" in h and ">05:00<" in http_("GET", f"{path}?tz=UTC&day={day}")[1].decode(), "the times are in the zone of the guest"
    g = {"at": l[0], "tz": "Europe/London", "name": f"Guest <i> {U}", "phone": ph(5), "email": f"guest{U}@shop.test", "q0": "A lamp"}
    for bad_, words in (({"q0": ""}, "Answer this question"), ({"email": "x"}, "full email"), ({"phone": "12"}, "phone number"), ({"name": ""}, "your name"), ({"at": day + "T20:00:00Z"}, "taken")): c, b, _ = form(path, {**g, **bad_}); assert c == 409 and words in b, (bad_, c, re.findall("class=.bad.*?</|<h2.*?</", b))
    assert not sql(f"SELECT 1 FROM contacts WHERE phone LIKE '%{ph(5)[1:]}'"); assert form(path, {**g, "_website": "x"})[0] == 200 and not sql(f"SELECT 1 FROM meetings WHERE page_id={p['id']}")
    # two guests take the two people at the same time; a third finds it gone
    out = []; th = [threading.Thread(target=lambda n: out.append(form(path, {**g, "phone": ph(5 + n), "email": f"guest{n}{U}@shop.test"})), args=(n,)) for n in range(4)]; [t.start() for t in th]; [t.join() for t in th]; assert sorted(x[0] for x in out) == [303, 303, 409, 409], [x[0] for x in out]
    assert sql(f"SELECT count(DISTINCT user_id)||'-'||count(*) FROM meetings WHERE page_id={p['id']}") == "2-2"; assert l[0] not in times(f"{path}?tz=Asia/Karachi&day={day}")
    code = next(x[2] for x in out if x[0] == 303).split("/booked/")[1].split("?")[0]; m = json.loads(sql(f"SELECT row_to_json(m) FROM meetings m WHERE code='{code}'")); mail = m["guest"]["email"]
    x = got(mail, "Your meeting"); assert "05:00 (GMT)" in x["text"] and f"/booked/{code}" in x["text"], x["text"]; got("ayesha@northwind.test", "New meeting"); k_ = api("admin", "GET", f"/r/contacts/{m['contact_id']}"); assert k_["tags"] == ["booked"] and k_["owner_id"] == m["user_id"], k_
    h = http_("GET", f"/booked/{code}")[1].decode(); assert "Guest &lt;i&gt;" in h and "Choose another time" in h; assert http_("GET", "/booked/" + "0" * 64)[0] == 404 and b"BEGIN:VCALENDAR" in http_("GET", f"/booked/{code}/meeting.ics")[1]
    # the guest moves it, and keeps the person when that is possible
    c, _, to = form(f"/booked/{code}/move", {"at": l[2]}); assert c == 303 and sql(f"SELECT to_char(starts_at AT TIME ZONE 'UTC','HH24:MI')||user_id FROM meetings WHERE id={m['id']}") == "06:00" + str(m["user_id"]); got(mail, "New time")
    # the known customer comes to the person who knows them
    api("admin", "PATCH", f"/r/contacts/{m['contact_id']}", {"owner_id": H}); form(path, {**g, "at": l[3], "phone": m["guest"]["phone"], "email": mail}); assert sql(f"SELECT user_id FROM meetings WHERE page_id={p['id']} AND starts_at='{l[3]}'") == str(H)
    # free time around a meeting, and the most in a day
    api("admin", "PATCH", f"/r/booking_pages/{p['id']}", {"people": [m["user_id"]], "after_min": 30}); left = times(f"{path}?tz=UTC&day={day}"); assert l[2] not in left and l[1] not in left, left; api("admin", "PATCH", f"/r/booking_pages/{p['id']}", {"after_min": 0, "day_max": 1}); assert not any(t.startswith(day) for t in times(f"{path}?tz=UTC&day={day}"))
    api("admin", "PATCH", f"/r/booking_pages/{p['id']}", {"day_max": 0, "people": [A, H], "how": "guest"}); h = http_("GET", path + "?tz=UTC")[1].decode(); assert "With whom?" in h and "Ayesha Khan" in h
    # the team books on the phone
    t = api("ayesha", "GET", f"/booking-pages/{p['id']}/times"); assert t["times"] and t["url"].endswith(p["code"]); d = api("ayesha", "POST", f"/booking-pages/{p['id']}/book", {"at": t["times"][-1]["at"], "contact_id": m["contact_id"]}); assert d["id"]
    # cancelled by the guest, too late to change, switched off
    form(f"/booked/{code}/cancel", {}); assert sql(f"SELECT status FROM meetings WHERE id={m['id']}") == "cancelled"; got(mail, "Cancelled"); h = http_("GET", f"/booked/{code}")[1].decode(); assert "is cancelled" in h and "Choose another time" not in h
    sql(f"UPDATE meetings SET status='planned',starts_at=now()+interval '30 minutes',ends_at=now()+interval '60 minutes' WHERE id={m['id']}"); form(f"/booked/{code}/cancel", {}); assert sql(f"SELECT status FROM meetings WHERE id={m['id']}") == "planned" and "too late" in http_("GET", f"/booked/{code}")[1].decode()
    api("admin", "PATCH", f"/r/booking_pages/{p['id']}", {"enabled": False}); assert http_("GET", path)[0] == 404

class Cal(http.server.BaseHTTPRequestHandler):
    body = b""
    def log_message(self, *a): pass
    def do_GET(self): self.send_response(200 if self.path == "/me.ics" else 404); self.end_headers(); self.wfile.write(Cal.body)

def t_calendars():
    srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Cal); threading.Thread(target=srv.serve_forever, daemon=True).start(); u = f"http://127.0.0.1:{srv.server_port}/me.ics"; d = (now() + dt.timedelta(days=1)).strftime("%Y%m%d")
    Cal.body = f"BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:q\r\nSUMMARY:Dentist\r\nDTSTART;TZID=Asia/Karachi:{d}T100000\r\nDTEND;TZID=Asia/Karachi:{d}T113000\r\nRRULE:FREQ=DAILY;COUNT=3\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n".encode()
    refused("url", "ayesha", "POST", "/me/calendars", {"name": "x", "url": "ftp://x"}); refused("url", "ayesha", "POST", "/me/calendars", {"name": "x " + U, "url": u.replace("me", "no")}); assert not api("ayesha", "GET", "/me/calendars")["links"]
    n = api("ayesha", "POST", "/me/calendars", {"name": "Private " + U, "url": u})["id"]; l = api("ayesha", "GET", "/me/calendars")["links"]; assert l[0]["times"] == 3 and u not in json.dumps(l), l
    q = lambda who: api(who, "GET", "/calendar?" + urllib.parse.urlencode({"from": iso(now()), "to": iso(now() + dt.timedelta(days=7)), "user": A}))["busy"]; assert [b["title"] for b in q("ayesha")] == ["Dentist"] * 3 and [b["title"] for b in q("admin")] == [""] * 3, "colleagues only see that the time is taken"
    k = api("admin", "POST", "/r/schedules", {"name": "Cal " + U, "timezone": "Asia/Karachi", "weekly": {str(x): [["10:00", "12:00"]] for x in range(1, 8)}})["id"]; p = api("admin", "POST", "/r/booking_pages", {"name": "Cal " + U, "people": [A], "schedule_id": k, "notice_min": 0, "days": 5})
    day = f"{d[:4]}-{d[4:6]}-{d[6:]}"; assert times(f"/book/{p['code']}?tz=Asia/Karachi&day={day}") == [day + "T06:30:00Z"]; assert api("hamza", "DELETE", f"/me/calendars/{n}", ok=False)[0] == 404
    Cal.body = b"BEGIN:VCALENDAR\r\nEND:VCALENDAR"; sql(f"UPDATE calendar_links SET next_at=now() WHERE id={n}"); wait("the calendar to be read again", lambda: not sql(f"SELECT 1 FROM busy_times WHERE link_id={n} LIMIT 1"), 70); srv.shutdown(); api("ayesha", "DELETE", f"/me/calendars/{n}")

if __name__ == "__main__":
    import traceback; bad = 0; clean()
    for n in sys.argv[1:] or ["leads", "bulk", "email", "meetings", "booking", "calendars"]:
        clean()
        try: globals()["t_" + n](); print("PASS", n)
        except Exception as e: bad += 1; print("FAIL", n, type(e).__name__, str(e)[:900]); traceback.print_exc(limit=3)
    clean(); sys.exit(bad)  # the mail server of the tests stays, other parts may still use it
