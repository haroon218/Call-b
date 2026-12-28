#!/usr/bin/env python3
"""Real desk phones: setup files, lamps, transfers with keys and with the transfer button, shared desks, intercom, paging, opening hours, messages, how long recordings stay.
Run all: tests/phones.py    Run some: tests/phones.py files transfer"""
import json, os, sys, time, traceback, xml.dom.minidom
from deskphone import Phone
from live import api, http_, sql, wait, call_in, last_id, new_call, ended, status, events, view, state, pbx, world, ROOT, quiet

P, X, made = {}, {}, []
PEOPLE = {"A": ("101", "bilal"), "B": ("102", "ayesha"), "C": ("103", "hamza")}

def add(name, **kw):
    r = api("admin", "POST", "/r/desk_phones", {"name": "T " + name, **kw}); made.append(r["id"]); return r["id"]
def phone(name, pid, ip="127.0.0.5", **kw):
    s = api("admin", "GET", f"/desk-phones/{pid}/setup"); p = Phone(s["user"], s["password"], ip, **kw); p.id = pid; P[name] = p
    wait(name + " to register", lambda: p.registered, 5); return p
def rings(p, secs=8): return wait("a phone to ring", p.incoming, secs)
def up(c, secs=8): wait("a call to be connected", lambda: c.state == "up", secs); return c
def off(c, secs=8): wait("a call to end", lambda: c.state == "ended", secs)
def says(c, secs=9): n = c.loud; wait("speech on the phone", lambda: c.loud > n + 15, secs)
def hush():
    for p in P.values():
        for c in list(p.calls.values()):
            if c.state != "ended": c.bye()
        p.calls.clear()
    time.sleep(.4)

def setup():
    sql("DELETE FROM desk_phones WHERE name LIKE 'T %'"); sql("DELETE FROM page_groups WHERE name LIKE 'T %'")
    for e in api("admin", "GET", "/r/extensions")["rows"]:
        X[e["number"]] = e
        if e["number"] in ("101", "102", "103") and e["kind"] == "sip": api("admin", "PATCH", f"/r/extensions/{e['id']}", {"kind": "webrtc"})  # tests/live.py uses them for phones that answer by themselves
    sql("UPDATE extensions SET dnd=false,fwd_always='',fwd_busy='',fwd_no_answer='',fwd_offline='',also_ring='',intercom=true,pin_enc='',greeting_text='',greeting_audio_id=NULL,message_seconds=180 WHERE company_id=1")
    for n, _ in PEOPLE.values(): world("pjsip send unregister r" + n)  # the phones of tests/live.py sign in again by themselves, and would be rung instead of these
    wait("the other test phones to sign out", lambda: sql("SELECT count(*) FROM ps_contacts WHERE endpoint IN ('c1x101','c1x102','c1x103')") == "0", 15)
    for k, (n, _) in PEOPLE.items(): phone(k, add(k, extension_id=X[n]["id"]))
    phone("S", add("shared", shared=True)); phone("H", add("hall"))
    for _, u in PEOPLE.values(): state(u, "available")
    time.sleep(1)

def t_files():
    "Every maker gets its own file, only a phone that is allowed gets it, and the phone book is there too"
    for b, mac, name in (("yealink", "805ec0aa0001", "{m}.cfg"), ("grandstream", "c074adaa0002", "cfg{m}.xml"), ("fanvil", "0c383eaa0003", "{m}.cfg"), ("snom", "000413aa0004", "snomD785-{m}.htm"), ("poly", "64167faa0005", "{m}-setup.cfg")):
        ks = [{"kind": "person", "value": "102"}, {"kind": "park", "value": "701"}, {"kind": "page", "value": "20", "label": "Say <all> & more"}, {"kind": "number", "value": "+922135550100"}]
        pid = add(b, mac=mac.upper(), extension_id=X["104"]["id"], keys=ks)
        s = api("admin", "GET", f"/desk-phones/{pid}/setup"); base = "/p/" + s["url"].split("/p/")[1].split("{")[0]
        assert s["brand"] == b, s["brand"]
        assert s["password"] not in s["text"], "the password is in the preview"
        c, f = http_("GET", base + name.format(m=mac)); t = f.decode(); assert c == 200, (b, c)
        assert s["password"] in t and s["user"] in t and "102" in t, t[:300]
        if b != "yealink": xml.dom.minidom.parseString(t)
        assert "<all>" not in t or b == "yealink"
        c, k = http_("GET", base + mac + ("/phonebook.xml" if b == "grandstream" else "-book.xml")); assert c == 200; xml.dom.minidom.parseString(k); assert b"102" in k, k[:200]
        row = api("admin", "GET", f"/r/desk_phones/{pid}"); assert row["fetched_at"] and row["fetched_ip"], row
        # another address, after the first day
        sql(f"UPDATE desk_phones SET open_until=now()-interval '1 minute',fetched_ip='10.9.9.9' WHERE id={pid}")
        assert http_("GET", base + name.format(m=mac))[0] == 403
        assert api("admin", "GET", f"/r/desk_phones/{pid}")["refused_at"]
        api("admin", "POST", f"/desk-phones/{pid}/allow"); assert http_("GET", base + name.format(m=mac))[0] == 200
    assert http_("GET", base + "y000000000096.cfg")[0] == 404 and http_("GET", base + "805ec0ffffff.cfg")[0] == 404 and http_("GET", "/p/nothing/" + mac + ".cfg")[0] == 404
    # a new address: a phone we know is moved by the old one, nobody else is
    old = base; d = api("admin", "GET", "/desk-setup"); api("admin", "PUT", "/desk-setup", {**{k: d[k] for k in ("server", "transport", "ntp", "nobody", "book")}, "sign_out_at": d["sign_out_at"] or "", "always_numbers": d["always_numbers"], "new_url": True})
    base = "/p/" + api("admin", "GET", f"/desk-phones/{pid}/setup")["url"].split("/p/")[1].split("{")[0]; assert base != old
    c, f = http_("GET", old + name.format(m=mac)); assert c == 200 and base.encode() in f, (c, b)
    sql(f"UPDATE desk_phones SET fetched_ip='10.9.9.9' WHERE id={pid}"); assert http_("GET", old + name.format(m=mac))[0] == 404 and http_("GET", base + name.format(m=mac))[0] == 200
    c, e = api("ayesha", "GET", f"/desk-phones/{pid}/setup", ok=False); assert c == 403, c
    c, e = api("admin", "POST", "/r/desk_phones", {"name": "T twice", "mac": mac}, ok=False); assert c == 400 and "already" in e["error"]["message"], e
    r = api("admin", "POST", "/desk-phones/bulk", {"text": "80:5e:c0:bb:00:01, T Table 1, 105\nC4-FC-22-BB-00-02;T Table 2\nnothing here\n805ec0bb0003,T x,999\n805ec0bb0001,again\nffffffbb0004,T y", "shared": False})
    assert r["added"] == 2 and [w["line"] for w in r["wrong"]] == [3, 4, 5, 6], r
    made.extend(int(x) for x in sql("SELECT id FROM desk_phones WHERE mac LIKE '805ec0bb%' OR mac LIKE 'c4fc22bb%'").split())

def t_lamps():
    "A lamp follows a colleague: free, ringing, talking"
    a, b, c = P["A"], P["B"], P["C"]
    c.watch("102"); wait("the first look", lambda: "102" in c.lamps); wait("a free lamp", lambda: c.lamps["102"] == "terminated")
    k = a.dial("102"); r = rings(b); wait("a ringing lamp", lambda: c.lamps["102"] == "early")
    r.answer(); up(k); wait("a busy lamp", lambda: c.lamps["102"] == "confirmed"); says(k); says(r)
    k.bye(); off(r); wait("a free lamp", lambda: c.lamps["102"] == "terminated")

def customer(p):
    a = last_id(); call_in("922135550102", "stay", "923005551003"); r = rings(p); r.answer(); up(r); return new_call(a), r

def t_keys():
    "On a desk phone ## transfers, *2 asks first, *3 makes a conference, *7 parks and 701 takes the call back"
    b, a, c = P["A"], P["B"], P["C"]
    n, r = customer(b); time.sleep(1); r.press("##103#"); r2 = rings(c); off(r); r2.answer(); wait("the other agent", lambda: (v := view(n)) and v["user_id"] == 6); says(r2)
    r2.press("*2102#"); r3 = rings(a); r3.answer(); time.sleep(1.5); assert view(n)["consult"] == "talking", view(n)
    r2.press("*0"); off(r3); wait("the caller again", lambda: not view(n)["consult"]); says(r2)
    r2.press("*2102#"); r3 = rings(a); r3.answer(); time.sleep(1.5); r2.press("*3"); wait("a conference", lambda: view(n)["members"] == 1); says(r3)
    r2.bye(); wait("the colleague alone", lambda: view(n)["user_id"] == 5); says(r3)
    b.watch("701"); time.sleep(.5); r3.press("*7"); off(r3); wait("the parking lamp", lambda: b.lamps.get("701") == "confirmed", 5)
    k = b.dial("701"); up(k); says(k); assert view(n)["user_id"] == 4; wait("the lamp to go out", lambda: b.lamps["701"] == "terminated", 5)
    k.press("##999#"); says(k); assert view(n)["status"] == "talking", "a wrong number must not lose the caller"
    k.bye(); assert ended(n)["result"] == "answered"; assert events(n).count("transferred") == 1, events(n)

def t_button():
    "The transfer button of the phone works too: at once, and after asking"
    b, a, c = P["A"], P["B"], P["C"]
    n, r = customer(b); time.sleep(1); r.transfer("103"); r2 = rings(c); r2.answer(); wait("the other agent", lambda: (v := view(n)) and v["user_id"] == 6); says(r2); wait("the first phone to be free", lambda: r.state == "ended" or r.refer, 5); r.bye()
    time.sleep(1); r2.hold(); time.sleep(.6); k = c.dial("102"); r3 = rings(a); r3.answer(); up(k); time.sleep(1); r2.join(k)
    wait("the third person", lambda: (v := view(n)) and v["user_id"] == 5, 8); says(r3); time.sleep(1); assert r3.state == "up"
    r2.bye(); k.bye(); r3.bye(); r = ended(n); assert r["result"] == "answered" and r["agent_id"] == 5, r
    wait("everybody to be free", lambda: all(api(u, "GET", "/desk")["agent"]["state"] != "talking" for _, u in PEOPLE.values()), 8)

def t_twice():
    "A person with two phones: both ring, the first one takes the call"
    two = phone("B2", add("B2", extension_id=X["102"]["id"])); time.sleep(.5)
    k = P["A"].dial("102"); r, r2 = rings(P["B"]), rings(two); r2.answer(); up(k); off(r); says(k); k.bye(); off(r2)
    two.off(); del P["B2"]; api("admin", "DELETE", f"/r/desk_phones/{two.id}")

def t_shared():
    "At a shared phone people sign in with a code. Without one only colleagues can be called"
    s = P["S"]; e = X["105"]["id"]; api("admin", "PATCH", f"/r/extensions/{e}", {"pin": "4711"})
    k = s.dial("101"); r = rings(P["A"]); assert "T shared" in r.head["from"][0], r.head["from"]; r.answer(); up(k); k.bye(); off(r)
    k = s.dial("03001234567"); up(k); says(k); off(k, 12)                                              # nobody is signed in
    a = sql("SELECT count(*) FROM calls WHERE to_number='03001234567' AND started_at>now()-interval '30 seconds'"); assert a == "0", a
    k = s.dial("*77105"); up(k); says(k); k.press("9999#"); off(k, 15); assert sql(f"SELECT count(*) FROM desk_phones WHERE id={s.id} AND extension_id IS NOT NULL") == "0"
    k = s.dial("*77"); up(k); time.sleep(1); k.press("105#"); says(k); k.press("4711#"); wait("the sign-in", lambda: sql(f"SELECT 1 FROM desk_phones WHERE id={s.id} AND extension_id={e}"), 8); off(k, 15)
    state("usman", "available"); wait("the name on the desk", lambda: api("usman", "GET", "/desk")["agent"]["registered"]); assert any("check-sync" in x for x in s.notes), s.notes
    k = P["A"].dial("105"); r = rings(s); r.answer(); up(k); k.bye(); off(r)
    d = next(x for x in api("usman", "GET", "/shared-desks")["desks"] if x["id"] == s.id); assert d["person"] and d["online"], d
    c, _ = api("ayesha", "POST", f"/shared-desks/{s.id}/sit", {}, ok=False); assert c == 409, c
    k = s.dial("*76"); up(k); wait("the sign-out", lambda: sql(f"SELECT 1 FROM desk_phones WHERE id={s.id} AND extension_id IS NULL")); off(k, 12)
    api("usman", "POST", f"/shared-desks/{s.id}/sit", {}); assert sql(f"SELECT extension_id FROM desk_phones WHERE id={s.id}") == str(e); api("usman", "POST", f"/shared-desks/{s.id}/leave", {})
    state("usman", "offline")

def t_rules():
    "Five wrong codes lock the sign-in, the evening signs everybody out, a phone without a person dials only what is allowed"
    s = P["S"]; e = X["106"]["id"]; api("admin", "PATCH", f"/r/extensions/{e}", {"pin": "2580"}); sat = lambda: sql(f"SELECT coalesce(extension_id,0) FROM desk_phones WHERE id={s.id}")
    d = api("admin", "GET", "/desk-setup"); put = lambda **k: api("admin", "PUT", "/desk-setup", {**{x: d[x] for x in ("server", "transport", "ntp", "nobody", "book", "always_numbers")}, "sign_out_at": "", **k})
    try:
        for _ in range(5): k = s.dial("*77106"); up(k); time.sleep(.6); k.press("1111#"); off(k, 15)            # one try in each call
        k = s.dial("*77106"); up(k); time.sleep(1)
        if k.state == "up": k.press("2580#")
        off(k, 15); assert sat() == "0", "the right code opened a locked extension"
        api("admin", "POST", f"/desk-phones/{s.id}/sign-in", {"extension_id": e}); assert sat() == str(e)
        sql(f"UPDATE desk_phones SET signed_at=now()-interval '1 hour' WHERE id={s.id}"); t = sql("SELECT to_char(now() AT TIME ZONE timezone,'HH24:MI') FROM companies WHERE id=1"); put(sign_out_at=t)
        wait("the evening", lambda: sat() == "0" or put(sign_out_at=sql("SELECT to_char(now() AT TIME ZONE timezone,'HH24:MI') FROM companies WHERE id=1")) and False, 25)
        put(nobody="none", always_numbers=["1122"]); k = s.dial("101"); time.sleep(2); assert P["A"].incoming() is None, "a call without a person"; k.bye()
        a = last_id(); k = s.dial("1122"); wait("an emergency call", lambda: sql(f"SELECT 1 FROM calls WHERE id>{a} AND to_number LIKE '%1122'"), 6); k.bye()
        c, _ = api("super", "GET", f"/desk-phones/{s.id}/setup", ok=False); assert c in (400, 403, 404), c
    finally: put()

def t_others():
    "Another company sees and touches none of it"
    o = "admin@bluebird.test"; s = P["S"].id; ks = sql("SELECT min(id) FROM phone_keysets WHERE company_id=1"); g = sql("SELECT min(id) FROM page_groups WHERE company_id=1"); h = sql("SELECT min(id) FROM schedules WHERE company_id=1"); e = X["105"]["id"]
    r = sql("SELECT min(id) FROM recordings WHERE company_id=1")
    for m, u, b in (("GET", f"/r/desk_phones/{s}", None), ("PATCH", f"/r/desk_phones/{s}", {"name": "x"}), ("DELETE", f"/r/desk_phones/{s}", None), ("GET", f"/desk-phones/{s}/setup", None), ("POST", f"/desk-phones/{s}/sign-in", {"extension_id": e}), ("POST", f"/desk-phones/{s}/restart", {}), ("GET", f"/r/phone_keysets/{ks}", None), ("POST", f"/schedules/{h}/now", {"state": "closed"}), ("POST", f"/recordings/{r}/keep", {"keep": True}), ("POST", f"/shared-desks/{s}/sit", {"extension_id": e})):
        c, x = api(o, m, u, b, ok=False); assert c in (400, 403, 404, 409), (m, u, c, x)
    c, x = api(o, "POST", "/r/desk_phones", {"name": "T x", "extension_id": e}, ok=False); assert c >= 400, x
    assert not api(o, "GET", "/r/desk_phones")["rows"] and "*7520" not in [x["code"] for x in api(o, "GET", "/dial-codes")]
    n = last_id(); api(o, "POST", f"/page-groups/{g}/say", {"text": "Hello"}, ok=False); time.sleep(3); assert sql(f"SELECT count(*) FROM calls WHERE id>{n}") == "0", "another company spoke through our phones"
    assert sql(f"SELECT name||coalesce(extension_id,0) FROM desk_phones WHERE id={s}") == "T shared0" and sql(f"SELECT forced FROM schedules WHERE id={h}") == ""

def t_intercom():
    "Speaking without ringing, and only where it is allowed"
    a, b = P["A"], P["B"]
    k = a.dial("*74102"); up(k, 5); r = b.incoming(); assert r.state == "up", "it rang"; says(r); k.bye(); off(r)
    api("ayesha", "PUT", "/my-greeting", {"intercom": False}); k = a.dial("*74102"); r = rings(b); time.sleep(1.5); assert r.state == "ringing", "it answered by itself"; k.bye(); off(r); api("ayesha", "PUT", "/my-greeting", {"intercom": True})

def t_paging():
    "One person speaks to many phones, from the phone, from the panel and at a set time"
    a, b, c, h = P["A"], P["B"], P["C"], P["H"]
    g = api("admin", "POST", "/r/page_groups", {"name": "T Hall", "number": "2077", "extensions": [X["102"]["id"], X["103"]["id"]], "phones": [h.id], "tone": False})["id"]
    k = c.dial("101"); r = rings(a); r.answer(); up(k)                                                   # C talks and is left in peace
    q = b.dial("*752077"); up(q); x = wait("the hall", h.incoming); up(x); says(x); assert c.incoming() is None and b.incoming() is None; q.bye(); off(x); k.bye()
    time.sleep(1); hush(); n = last_id(); api("admin", "POST", f"/page-groups/{g}/say", {"text": "The shop closes in ten minutes. Please finish your work.", "lang": "en"})
    for p in (b, c, h): says(up(wait("a phone to speak", p.incoming, 10)))
    row = ended(new_call(n)); assert row["source"] == "page", row["source"]; time.sleep(.5); hush()
    api("admin", "PATCH", f"/r/page_groups/{g}", {"who": [4]}); q = b.dial("*752077"); up(q); says(q); off(q, 12); assert h.incoming() is None
    t = sql("SELECT to_char(now() AT TIME ZONE timezone,'HH24:MI') FROM companies WHERE id=1")
    api("admin", "POST", "/r/page_times", {"name": "T bell", "group_id": g, "at": t, "days": [1, 2, 3, 4, 5, 6, 7], "say": "Time for a break."}); says(up(wait("the bell", h.incoming, 18)))
    api("admin", "DELETE", f"/r/page_groups/{g}")

def t_hours():
    "Opening hours close from a phone and from the panel, a lamp shows it, and special days have their own times"
    a = P["A"]; s = api("admin", "POST", "/r/schedules", {"name": "T hours", "timezone": "Asia/Karachi", "code": "88", "weekly": {str(d): [["00:00", "24:00"]] for d in range(1, 8)}, "holidays": [time.strftime("%m-%d", time.gmtime(time.time() + 9 * 86400)) + " # Holiday", "2027-01-01..2027-01-02 10:00-12:00 # Short day"]})["id"]
    try:
        a.watch("*7188"); wait("the lamp", lambda: a.lamps.get("*7188") == "terminated", 12)
        k = a.dial("*7188"); up(k); says(k); off(k, 12); wait("a lit lamp", lambda: a.lamps["*7188"] == "confirmed", 12); assert api("admin", "GET", f"/r/schedules/{s}")["forced"] == "closed"
        api("admin", "POST", f"/schedules/{s}/now", {"state": ""}); wait("a dark lamp", lambda: a.lamps["*7188"] == "terminated", 12)
        api("admin", "POST", f"/schedules/{s}/now", {"state": "closed", "minutes": 60}); assert sql(f"SELECT forced_until>now()+interval '59 minutes' FROM schedules WHERE id={s}") == "t"
        c, e = api("admin", "PATCH", f"/r/schedules/{s}", {"holidays": ["Christmas"]}, ok=False); assert c == 400, e
        c, _ = api("ayesha", "POST", f"/schedules/{s}/now", {"state": "open"}, ok=False); assert c == 403, c
    finally: api("admin", "DELETE", f"/r/schedules/{s}")

def t_messages():
    "An own greeting, the light for messages, listening and deleting on the phone, and recording a greeting"
    a, b = P["A"], P["B"]; e = X["102"]["id"]; sql(f"DELETE FROM recordings WHERE extension_id={e}")
    api("ayesha", "PUT", "/my-greeting", {"greeting_text": "This is Ayesha. I am away today, please leave your name and your number and I will call you back tomorrow morning.", "greeting_lang": "en", "message_seconds": 10, "pin": "2468"})
    state("ayesha", "offline"); sql(f"UPDATE extensions SET dnd=true WHERE id={e}"); wait("a dark light", lambda: "yes" not in b.mail)
    k = a.dial("102"); up(k); says(k); time.sleep(12); wait("a message", lambda: sql(f"SELECT 1 FROM recordings WHERE extension_id={e} AND seconds BETWEEN 5 AND 11"), 15); k.bye()
    sql(f"UPDATE extensions SET dnd=false WHERE id={e}"); wait("the light", lambda: "Messages-Waiting: yes" in b.mail, 12); assert "1/0" in b.mail, b.mail
    k = b.dial("*97"); up(k); says(k); k.press("#"); time.sleep(1); k.press("#"); wait("nothing left", lambda: k.state == "ended", 15)
    k = b.dial("*97"); up(k); says(k); time.sleep(.3); k.press("#"); time.sleep(1.2); k.press("2"); wait("the message to go", lambda: sql(f"SELECT count(*) FROM recordings WHERE extension_id={e}") == "0", 8); off(k, 15)
    wait("a dark light", lambda: "Messages-Waiting: no" in b.mail, 12)
    k = b.dial("*98"); up(k); says(k); time.sleep(6); k.press("#"); time.sleep(1); k.press("#"); time.sleep(1); k.press("1"); wait("the greeting", lambda: sql(f"SELECT greeting_audio_id FROM extensions WHERE id={e}"), 15); off(k, 12)
    g = api("ayesha", "GET", "/my-greeting"); assert g["audio_seconds"] > 1 and g["pin"], g; state("ayesha", "available")

def t_pickup():
    "*8 alone takes a call that rings nearby"
    a, b, c = P["A"], P["B"], P["C"]
    for u in ("bilal", "hamza"): state(u, "offline")
    n = last_id(); q = sql("SELECT q.number FROM queues q JOIN queue_members m ON m.queue_id=q.id AND m.user_id=5 JOIN queue_members o ON o.queue_id=q.id AND o.user_id=6 WHERE q.company_id=1 AND q.number<>'' LIMIT 1"); assert q, "no queue with both"
    k = a.dial(q); r = rings(b, 15); g = c.dial("*8"); up(g); off(r); says(g); k.bye(); off(g)

def t_keep():
    "Old recordings go by the rule of the queue or the company, marked ones stay"
    d = ROOT + "/run/spool/recording/c1/t-keep"; os.makedirs(d, exist_ok=True); call = sql("SELECT max(id) FROM calls WHERE company_id=1"); ids = []
    for i, (days, kind, q, keep) in enumerate([(40, "call", "NULL", "f"), (40, "call", "1", "f"), (40, "call", "NULL", "t"), (5, "call", "NULL", "f"), (400, "voicemail", "NULL", "f")]):
        open(f"{d}/{i}.wav", "wb").write(b"RIFF" + b"0" * 5000); open(f"{d}/{i}-in.wav", "wb").write(b"0" * 100)
        ids.append(sql(f"INSERT INTO recordings(company_id,call_id,kind,path,seconds,queue_id,keep,created_at) VALUES(1,{call},'{kind}','c1/t-keep/{i}.wav',3,{q},'{keep}',now()-interval '{days} days') RETURNING id").split()[0])
    old = api("admin", "GET", "/storage"); r = api("admin", "PUT", "/storage", {"calls_days": 30, "voicemail_days": 0, "queues": {"1": 90}}); assert r["now"]["bytes"] >= 25000 and r["now"]["going"] >= 1, r["now"]
    import subprocess; subprocess.run(["go", "test", "./internal/api", "-run", "TestSweepRecordings", "-count=1"], cwd=ROOT, check=True, capture_output=True, env={**os.environ, "SWEEP_LIVE": "1"})
    left = sql(f"SELECT string_agg(id::text,',' ORDER BY id) FROM recordings WHERE id IN ({','.join(ids)})").split(","); assert left == ids[1:], (left, ids)
    assert api("admin", "GET", "/storage")["plan_days"] == 0; plan = sql("SELECT plan_id FROM companies WHERE id=1"); api("admin", "PUT", "/storage", {"calls_days": 0, "voicemail_days": 0, "queues": {"1": 0}})
    sql(f"UPDATE plans SET keep_days=30 WHERE id={plan}")                                               # the plan wins over "for ever"
    try: subprocess.run(["go", "test", "./internal/api", "-run", "TestSweepRecordings", "-count=1"], cwd=ROOT, check=True, capture_output=True, env={**os.environ, "SWEEP_LIVE": "1"})
    finally: sql(f"UPDATE plans SET keep_days=0 WHERE id={plan}")
    left = sql(f"SELECT string_agg(id::text,',' ORDER BY id) FROM recordings WHERE id IN ({','.join(ids)})").split(","); assert left == ids[2:4], (left, ids)
    assert not os.path.exists(f"{d}/0.wav") and not os.path.exists(f"{d}/0-in.wav") and os.path.exists(f"{d}/2.wav")
    c, _ = api("ayesha", "PUT", "/storage", {"calls_days": 1}, ok=False); assert c == 403
    sql(f"DELETE FROM recordings WHERE id IN ({','.join(ids)})"); api("admin", "PUT", "/storage", {"calls_days": 0, "voicemail_days": 0, "queues": {"1": None}})
    import shutil; shutil.rmtree(d)

if __name__ == "__main__":
    want = sys.argv[1:]; tests = [(n[2:], f) for n, f in globals().items() if n.startswith("t_") and (not want or n[2:] in want)]; bad = 0
    setup()
    try:
        for n, f in tests:
            t = time.time()
            try: f(); print(f"ok    {n:10} {time.time()-t:5.1f} s  {f.__doc__}", flush=True)
            except Exception: bad += 1; print(f"FAIL  {n}  {f.__doc__}"); traceback.print_exc(limit=-3); sys.stdout.flush()
            hush()
        time.sleep(2); left = pbx("core show channels concise").strip()
        if left: bad += 1; print("FAIL  lines that nobody closed:\n" + left)
    finally:
        for p in P.values(): p.off()
        for i in made: api("admin", "DELETE", f"/r/desk_phones/{i}", ok=False)
        sql("UPDATE extensions SET pin_enc='',greeting_text='',greeting_audio_id=NULL,message_seconds=180 WHERE company_id=1")
        for _, u in PEOPLE.values(): state(u, "offline")
    sys.exit(bad > 0)
