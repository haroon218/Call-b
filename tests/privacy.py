#!/usr/bin/env python3
"""Data of one person: the page where customers ask, the copy, the correction, the deletion with its proof, old lists, how long data stays, the API, who may do it.
Needs mailmock :9600. Usage: python3 tests/privacy.py [name ...]"""
import csv, io, json, os, re, sys, time, traceback, urllib.parse, zipfile
from live import api, http_, sql, wait, ENV, ROOT
from mail import got, SRV
U = str(int(time.time() * 1000))[-7:]
REC = os.path.join(ROOT, ENV["RECORDINGS_DIR"]) if not ENV["RECORDINGS_DIR"].startswith("/") else ENV["RECORDINGS_DIR"]
MEDIA = ENV.get("MEDIA_DIR") or os.path.join(os.path.dirname(ENV["SOUNDS_DIR"]), "media")
WAV = b"RIFF" + (3236).to_bytes(4, "little") + b"WAVEfmt " + bytes([16, 0, 0, 0, 1, 0, 1, 0, 0x40, 0x1f, 0, 0, 0x80, 0x3e, 0, 0, 2, 0, 16, 0]) + b"data" + (3200).to_bytes(4, "little") + b"\1\2" * 1600
BASE = {"page_on": True, "title": "", "words": "", "kinds": ["copy", "correct", "delete"], "policy": "https://example.com/privacy", "days": 30, "link_days": 14, "money_years": 0, "money_why": ""}
def q1(s): return int(sql(s + " RETURNING id").split("\n")[0])
def rules(**k): api("admin", "PUT", "/privacy-setup", {**BASE, **k}); return api("admin", "GET", "/privacy-setup")
def path(l): return l[l.index("/", 8):]
def web(l, **form):
    c, b = http_("POST" if form else "GET", path(l) if l.startswith("http") else l, urllib.parse.urlencode(form).encode() if form else None, {"Content-Type": "application/x-www-form-urlencoded"})
    return c, b
def link(m, word): return re.search(r'href="([^"]*/' + word + r'/[^"]+)"', m["html"]).group(1).replace("&amp;", "&")
def req(n): return api("admin", "GET", f"/data-requests/{n}")
def settle(n): return wait("the work", lambda: (r := req(n)) and not r["request"]["job"] and r, 40)
def refused(code, *a): c, b = api("admin", *a, ok=False); assert c == code, (c, b); return b["error"]["message"] if "error" in b else b
def mailserver(): sql("DELETE FROM mail_accounts WHERE company_id=1"); api("admin", "POST", "/r/mail_accounts", {"name": "Ours", "from_email": "team@northwind.test", "main": True, **SRV})

def everything(i):
    """A person who left something in every corner."""
    p = {"name": f"Zzq{U}{i} Person", "phone": f"92300{U[1:]}{i}", "email": f"zzq{U}{i}@example.org", "word": f"secretword{U}{i}"}
    n, ph, e, w = p["name"], p["phone"], p["email"], p["word"]
    k = p["id"] = q1(f"INSERT INTO contacts(company_id,name,phone,phone_norm,email,address,city) VALUES(1,'{n}','+{ph}','{ph}','{e}','12 {w} Street','Lahore')")
    a = sql("SELECT id FROM meta_accounts WHERE company_id=1 AND channel='whatsapp' LIMIT 1"); c = q1(f"INSERT INTO conversations(company_id,account_id,contact_id,peer_id,peer_name,last_text,last_at,ai_summary) VALUES(1,{a},{k},'{ph}','{n}','{w}',now(),'{w}')")
    tok = os.urandom(32).hex(); lib = os.urandom(32).hex(); p["files"] = [f"{MEDIA}/{tok}"]; p["library"] = f"{MEDIA}/{lib}"
    for t, s in ((tok, "false"), (lib, "true")): open(f"{MEDIA}/{t}", "wb").write(b"picture " + t[:8].encode()); sql(f"INSERT INTO media_files(company_id,token,name,mime,size,library) VALUES(1,'{t}','photo.png','image/png',20,{s})")
    sql(f"INSERT INTO messages(company_id,conversation_id,direction,kind,body,media) VALUES(1,{c},'in','image','my {w}','{{\"file\":\"{tok}\",\"name\":\"photo.png\"}}'),(1,{c},'out','image','answer','{{\"file\":\"{lib}\",\"name\":\"photo.png\"}}')")
    ld = f"zz-{U}{i}"; p["call"] = call = q1(f"INSERT INTO calls(company_id,direction,from_number,to_number,contact_id,status,result,started_at,answered_at,ended_at,talk_seconds,notes,linkedid,variables) VALUES(1,'inbound','{ph}','922135550101',{k},'ended','answered',now()-interval '2 days',now()-interval '2 days',now()-interval '2 days',61,'{w}','{ld}','{{\"who\":\"{n}\"}}')")
    p["stranger"] = q1(f"INSERT INTO calls(company_id,direction,from_number,to_number,status,result,started_at,ended_at) VALUES(1,'outbound','922135550101','{ph}','ended','no_answer',now()-interval '3 days',now()-interval '3 days')")
    f = f"privacy-{U}{i}.wav"; p["files"] += [f"{REC}/{f}", f"{REC}/{f[:-4]}-in.wav", f"{REC}/{f[:-4]}-out.wav"]
    for x in p["files"][1:]: open(x, "wb").write(WAV)
    r = q1(f"INSERT INTO recordings(company_id,call_id,path,seconds) VALUES(1,{call},'{f}',1)")
    sql(f"INSERT INTO call_texts(company_id,call_id,state,summary,body) VALUES(1,{call},'done','{w}','{w}'); INSERT INTO call_lines(company_id,call_id,recording_id,who,at,body) VALUES(1,{call},{r},'customer',now(),'{w} please'); INSERT INTO call_events(company_id,call_id,type,detail) VALUES(1,{call},'arrived','{{\"from\":\"{ph}\"}}')")
    sql(f"INSERT INTO cdr(clid,src,dst,channel,linkedid,uniqueid) VALUES('\"{ph}\" <{ph}>','{ph}','922135550101','x','{ld}','{ld}'); INSERT INTO cel(eventtype,eventtime,cid_num,linkedid,uniqueid) VALUES('CHAN_START',now(),'{ph}','{ld}','{ld}'); INSERT INTO queue_log(time,callid,queuename,agent,event,data2,company_id,call_id) VALUES('x','{ld}','q','NONE','ENTERQUEUE','{ph}',1,{call})")
    sql(f"INSERT INTO sms(company_id,direction,phone,text,contact_id,status) VALUES(1,'in','{ph}','{w}',{k},'received'); INSERT INTO emails(company_id,kind,to_email,subject,body,contact_id,status) VALUES(1,'direct','{e}','Hello {n}','{w}',{k},'sent'); INSERT INTO notes(company_id,contact_id,body) VALUES(1,{k},'{w}'); INSERT INTO tasks(company_id,title,contact_id,done_at) VALUES(1,'Call {n}',{k},now()); INSERT INTO callbacks(company_id,phone,contact_id,status) VALUES(1,'{ph}',{k},'done'); INSERT INTO phonebook(company_id,name,phone) VALUES(1,'{n}','{ph}')")
    t = q1(f"INSERT INTO tickets(company_id,subject,body,contact_id,email,number,status) VALUES(1,'{n}','{w}',{k},'{e}',9{U}{i},'resolved')"); sql(f"INSERT INTO ticket_items(company_id,ticket_id,kind,body,address) VALUES(1,{t},'in','{w}','{e}')")
    p["deal"] = q1(f"INSERT INTO deals(company_id,title,amount,currency,contact_id,stage_id,notes) VALUES(1,'Sofa for {n}',900,'PKR',{k},(SELECT id FROM stages WHERE company_id=1 LIMIT 1),'{w}')")
    p["order"] = q1(f"INSERT INTO orders(company_id,external_id,number,customer_name,phone,email,address,amount,currency,status,contact_id,created_at) VALUES(1,'zz{U}{i}','Z{U}{i}','{n}','{ph}','{e}','{w}',1200,'PKR','confirmed',{k},now()-interval '40 days')")
    p["old"] = q1(f"INSERT INTO orders(company_id,external_id,number,customer_name,phone,amount,currency,status,created_at) VALUES(1,'zo{U}{i}','O{U}{i}','{n}','{ph}',700,'PKR','confirmed',now()-interval '9 years')")
    sql(f"INSERT INTO payments(company_id,code,name,phone,email,amount,currency,status,contact_id) VALUES(1,'zz{U}{i}','{n}','{ph}','{e}',1200,'PKR','paid',{k}); INSERT INTO chat_orders(company_id,name,phone,contact_id,status,data,note) VALUES(1,'{n}','{ph}',{k},'done','{{\"address\":\"{w}\"}}','{w}'); INSERT INTO parcels(company_id,number,name,phone,contact_id,state) VALUES(1,'ZP{U}{i}','{n}','{ph}',{k},'delivered')")
    sql(f"INSERT INTO ad_leads(company_id,account_id,external_id,name,phone,email,answers,contact_id) VALUES(1,{a},'zl{U}{i}','{n}','{ph}','{e}','{{\"q\":\"{w}\"}}',{k}); INSERT INTO dnc(company_id,phone,reason) VALUES(1,'{ph}','asked')")
    s = sql("SELECT id FROM sites WHERE company_id=1 LIMIT 1")
    if s: v = q1(f"INSERT INTO visitors(company_id,site_id,key,contact_id) VALUES(1,{s},'zz{U}{i}',{k})"); sql(f"INSERT INTO visits(company_id,site_id,visitor_id,landing) VALUES(1,{s},{v},'/{w}')")
    sql(f"INSERT INTO outreach_people(company_id,outreach_id,contact_id,address,name,status) SELECT 1,id,{k},'{ph}','{n}','pending' FROM outreach WHERE company_id=1 LIMIT 1; INSERT INTO wa_recipients(company_id,broadcast_id,phone,name,contact_id,status) SELECT 1,id,'{ph}','{n}',{k},'read' FROM wa_broadcasts WHERE company_id=1 LIMIT 1; INSERT INTO campaign_contacts(company_id,list_id,phone,name,data,contact_id) SELECT 1,id,'{ph}','{n}','{{\"x\":\"{w}\"}}',{k} FROM dial_lists WHERE company_id=1 LIMIT 1")
    sql(f"INSERT INTO meetings(company_id,title,starts_at,ends_at,user_id,contact_id,guest) SELECT 1,'With {n}',now()-interval '3 days',now()-interval '71 hours',id,{k},'{{\"email\":\"{e}\"}}' FROM users WHERE company_id=1 LIMIT 1; INSERT INTO reviews(company_id,product,contact_id,name,stars,text) VALUES(1,'Sofa',{k},'{n}',5,'{w}'); INSERT INTO webhook_deliveries(company_id,url,event,payload,status) VALUES(1,'https://example.com','x','{{\"phone\":\"{ph}\"}}','delivered'); INSERT INTO audit_logs(company_id,action,entity,entity_id,detail) VALUES(1,'changed','contacts','{k}','{{\"name\":\"{n}\"}}')")
    return p

def traces(p, words=None):
    """Every table of the database, searched for the person."""
    words = words or [f"zzq{U}", p["phone"], f"secretword{U}"]; out = {}
    tables = sql("SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relkind='r'").split("\n")
    q = " UNION ALL ".join(f"SELECT '{t}',count(*) FROM {t} x WHERE lower(x::text) ~ '{'|'.join(words)}'" for t in tables)
    for l in sql(f"SELECT * FROM ({q}) y(t,n) WHERE n>0").split("\n"):
        if l: a, b = l.split("|"); out[a] = int(b)
    return out

def t_rules():
    for bad, field in (({"days": 0}, "1 and 90"), ({"link_days": 99}, "1 and 60"), ({"money_years": 31}, "0 and 30"), ({"policy": "javascript:alert(1)"}, "https"), ({"kinds": []}, "at least one")): assert field in refused(422 if False else 400, "PUT", "/privacy-setup", {**BASE, **bad})
    r = rules(title="Data at Northwind"); assert r["setup"]["title"] == "Data at Northwind" and "/your-data/" in r["url"] and r["setup"]["days"] == 30
    c, b = web(r["url"]); assert c == 200 and b"Data at Northwind" in b and b.count(b'name="kind"') == 3 and b"example.com/privacy" in b
    assert web(rules(kinds=["delete"])["url"])[1].count(b'name="kind"') == 1; rules(page_on=False); assert web(r["url"])[0] == 404 and web("/your-data/nothing")[0] == 404; rules()

def t_page():
    mailserver(); url = rules()["url"]; e = f"zzpage{U}@example.org"; k = q1(f"INSERT INTO contacts(company_id,name,email,phone,phone_norm) VALUES(1,'Page {U}','{e}','','')"); before = len(api("admin", "GET", "/data-requests?show=open")["rows"])
    assert b"not an email" in web(url, kind="copy", email="nobody")[1] and b"Choose what" in web(url, kind="x", email=e)[1]
    c, b = web(url, kind="copy", email=e.upper(), name="Pia", phone="0300 1112233", words="All of it"); assert c == 200 and b"mailbox" in b
    c, b2 = web(url, kind="copy", email=f"unknown{U}@example.org"); assert b"mailbox" in b2, "the page tells who is a customer"
    assert len(api("admin", "GET", "/data-requests?show=open")["rows"]) == before, "a request counts only when it is confirmed"
    l = link(got(e, "Confirm"), "your-data/confirm"); c, b = web(l); assert c == 200 and b"Yes, start it" in b and len(api("admin", "GET", "/data-requests?show=open")["rows"]) == before, "opening the link is not a yes"
    c, b = web(l, x=1); assert b"We have your request" in b; assert b"We have your request" in web(l, x=1)[1]
    rows = api("admin", "GET", "/data-requests?show=open")["rows"]; r = next(x for x in rows if x["email"] == e); assert len(rows) == before + 1 and r["contacts"] == [k] and r["email_ok"] and not r["phone_ok"] and r["days_left"] == 30 and r["words"] == "All of it"
    assert web(l[:-3] + "abc")[0] == 404
    # the number that a stranger typed counts only when somebody checked it
    other = q1(f"INSERT INTO contacts(company_id,name,phone,phone_norm) VALUES(1,'Victim {U}','923001112233','923001112233')"); sql(f"INSERT INTO sms(company_id,direction,phone,text,contact_id) VALUES(1,'in','923001112233','private',{other})")
    d = req(r["id"]); assert [x["id"] for x in d["people"]] == [k] and other in [x["id"] for x in d["maybe"]] and not any(h["key"] == "sms" for h in d["holds"]), d
    for _ in range(4): web(url, kind="delete", email=f"many{U}@example.org")
    assert int(sql(f"SELECT count(*) FROM data_requests WHERE email='many{U}@example.org'")) == 3, "one address gets at most three a day"
    c, b = web(url, kind="copy", email=f"robot{U}@example.org", website="x"); assert b"mailbox" in b and sql(f"SELECT count(*) FROM data_requests WHERE email='robot{U}@example.org'") == "0"
    # the choice page leads here
    sql("DELETE FROM contacts WHERE phone_norm='923001112233'")

def t_copy():
    mailserver(); rules(); p = everything(1); f = api("admin", "GET", "/data-requests/find?q=0300" + p["phone"][5:]); assert f["rows"][0]["id"] == p["id"], f
    n = api("admin", "POST", "/data-requests", {"kind": "copy", "contacts": [p["id"]], "words": "please"})["id"]; d = req(n); h = {x["key"]: x["n"] for x in d["holds"]}
    assert h["calls"] == 2 and h["recordings"] == 1 and h["chats"] == 2 and h["orders"] == 2 and h["profile"] == 1 and h["stops"] == 1 and h["tickets"] == 1, h
    assert "Make the copy first" in refused(400, "POST", f"/data-requests/{n}/link", {}) and "Make the copy first" in refused(400, "POST", f"/data-requests/{n}/finish", {})
    api("admin", "POST", f"/data-requests/{n}/copy"); d = settle(n)["request"]; assert d["file"] and not d["job_error"] and d["file_bytes"] > 5000, d
    c, b = http_("GET", f"/api/data-requests/{n}/file"); assert c == 401
    raw = api("admin", "GET", f"/data-requests/{n}/file"); z = zipfile.ZipFile(io.BytesIO(raw)); names = z.namelist()
    assert {"Read me first.html", "data.json", "tables/Calls.csv", "tables/Chat messages and comments.csv"} <= set(names) and sum(x.startswith("files/recording") for x in names) == 1 and sum(x.startswith("files/chat") for x in names) == 1, names
    j = json.loads(z.read("data.json")); assert j["profile"][0]["email"] == p["email"] and p["word"] in json.dumps(j["calls"]) and p["word"] in json.dumps(j["tickets"]) and j["orders"][0]["number"].endswith(U + "1")
    text = z.read("Read me first.html").decode(); assert p["name"] in text and "Northwind" in text and "<script" not in text; assert z.read([x for x in names if x.startswith("files/rec")][0]) == WAV
    rows = list(csv.reader(io.StringIO(z.read("tables/Calls.csv").decode("utf-8-sig")))); assert rows[0][0] == "Started at" and len(rows) == 3
    # by email, and as a link for another way
    api("admin", "POST", f"/data-requests/{n}/link", {"email": True}); l = link(got(p["email"], "copy of your data"), "my-data"); c, b = web(l); assert c == 200 and b"Download" in b and not req(n)["request"]["file_got_at"]
    c, b = web(l, x=1); assert c == 200 and b == raw and req(n)["request"]["file_got_at"]
    l2 = api("admin", "POST", f"/data-requests/{n}/link", {})["link"]; assert web(l)[0] == 404 and web(l2)[0] == 200, "a new link ends the old one"
    path_ = MEDIA + "/" + sql(f"SELECT file FROM data_requests WHERE id={n}"); assert os.path.exists(path_) and http_("GET", "/m/" + os.path.basename(path_))[0] == 404
    api("admin", "POST", f"/data-requests/{n}/finish", {"tell": False}); d = req(n); assert d["request"]["status"] == "done" and d["request"]["done_by"]
    sql(f"UPDATE data_requests SET file_until=now()-interval '1 minute' WHERE id={n}"); assert web(l2)[0] == 404; wait("the file to go", lambda: not os.path.exists(path_), 75); assert not req(n)["request"]["file"]

def t_erase():
    # other software hears everything: what was sent to it keeps no name either
    sql("DELETE FROM webhooks WHERE name='Privacy test'"); api("admin", "POST", "/r/webhooks", {"name": "Privacy test", "url": "https://example.invalid/x", "events": api("admin", "GET", "/schema")["events"]})
    try: erase()
    finally: sql("DELETE FROM webhook_deliveries WHERE url='https://example.invalid/x'; DELETE FROM webhooks WHERE name='Privacy test'")

def erase():
    mailserver(); rules(money_years=7, money_why="Tax law, 7 years."); p = everything(2); keep = everything(3); assert len(traces(p)) > 30, traces(p)
    first = api("admin", "POST", "/data-requests", {"kind": "copy", "contacts": [p["id"]]})["id"]; api("admin", "POST", f"/data-requests/{first}/copy"); settle(first); copy = MEDIA + "/" + sql(f"SELECT file FROM data_requests WHERE id={first}")
    n = api("admin", "POST", "/data-requests", {"kind": "delete", "contacts": [p["id"]], "words": "I am " + p["name"]})["id"]
    assert "Type DELETE" in refused(400, "POST", f"/data-requests/{n}/erase", {"word": "yes"}) and "finished by the deletion" in refused(400, "POST", f"/data-requests/{n}/finish", {})
    # on hold, in a call, and with something open
    api("admin", "PUT", f"/data-requests/{n}", {"hold": "Claim in court"}); api("admin", "POST", f"/data-requests/{n}/erase", {"word": "delete"}); assert "Claim in court" in settle(n)["request"]["job_error"] and sql(f"SELECT 1 FROM contacts WHERE id={p['id']}") == "1"; api("admin", "PUT", f"/data-requests/{n}", {"hold": ""})
    live = q1(f"INSERT INTO calls(company_id,direction,from_number,to_number,status,started_at) VALUES(1,'inbound','{p['phone']}','922135550101','talking',now())"); assert req(n)["waits"][0]["must"]
    api("admin", "POST", f"/data-requests/{n}/erase", {"word": "DELETE", "anyway": True}); assert "call with this person" in settle(n)["request"]["job_error"]; sql(f"UPDATE calls SET ended_at=now(),status='ended' WHERE id={live}")
    sql(f"UPDATE orders SET status='pending',next_attempt_at=now()+interval '5 days' WHERE id={p['order']}"); assert "order waits" in req(n)["waits"][0]["text"]; api("admin", "POST", f"/data-requests/{n}/erase", {"word": "DELETE"}); assert "not finished" in settle(n)["request"]["job_error"]; sql(f"UPDATE orders SET status='confirmed' WHERE id={p['order']}")
    api("admin", "POST", f"/data-requests/{n}/erase", {"word": "DELETE", "keep_stops": True, "tell": True}); d = settle(n)["request"]; assert d["status"] == "done" and not d["job_error"] and d["proof"] and not d["name"] and not d["email"] and not d["words"], d
    left = traces(p, [f"zzq{U}2", p["phone"], p["word"]]); ok = {"orders": 1, "payments": 1, "chat_orders": 1, "dnc": 1, "emails": 1}; assert left == ok, f"left behind: {left}"
    assert not any(os.path.exists(f) for f in p["files"] + [copy]) and os.path.exists(p["library"]), [f for f in p["files"] + [copy] if os.path.exists(f)]
    # figures stay, names go; the old order is past its years
    assert sql(f"SELECT direction||from_number||'|'||talk_seconds||result FROM calls WHERE id={p['call']}") == "inbound|61answered" and sql(f"SELECT title||amount FROM deals WHERE id={p['deal']}") == "Deleted person900.00" and sql(f"SELECT customer_name||phone||amount FROM orders WHERE id={p['old']}") == "Deleted person700.00" and sql(f"SELECT phone FROM orders WHERE id={p['order']}") == p["phone"]
    assert sql(f"SELECT status FROM outreach_people WHERE address LIKE 'erased-%' ORDER BY id DESC LIMIT 1") == "skipped"
    # somebody else lost nothing
    assert len(traces(keep, [f"zzq{U}3", keep["phone"]])) > 25 and all(os.path.exists(f) for f in keep["files"])
    r = api("admin", "GET", "/erasures")["rows"][0]; assert r["id"] == d["proof"] and r["gone"]["chats"] == 2 and r["gone"]["files"] == 2 and r["blanked"]["calls"] == 3 and r["kept"] == {"orders": 1, "payments": 1, "chat_orders": 1, "stops": 1} and r["kept_why"] == "Tax law, 7 years." and r["later"] == 3 and r["user_name"] and r["marks"] == 2 and not r["files_left"], r
    m = got(p["email"], "deleted"); assert "Tax law" in m["text"]
    for q, yes in ((p["email"].upper(), 1), ("+" + p["phone"], 1), ("0" + p["phone"][2:], 1), (keep["email"], 0)): assert len(api("admin", "POST", "/erasures/check", {"q": q})["rows"]) == yes, q
    assert "erased a person" in sql("SELECT string_agg(action,',') FROM audit_logs WHERE company_id=1 AND created_at>now()-interval '1 minute'")
    # old lists do not bring them back
    r = api("admin", "POST", "/contacts/import", {"csv": f"name,phone,email\nBack,{p['phone']},\nMail,,{p['email']}\nNew {U},92301{U},\n", "map": {"name": "name", "phone": "phone", "email": "email"}}); assert r["added"] == 1 and r["erased"] == 2, r
    lst = api("admin", "POST", "/r/dial_lists", {"name": "Priv " + U})["id"]; r = api("admin", "POST", f"/lead-lists/{lst}/import", {"csv": f"phone\n{p['phone']}\n92302{U}\n", "map": {"phone": "phone"}}); assert r["added"] == 1 and any("asked to be deleted" in x for x in r["problems"]), r
    assert api("admin", "GET", "/erasures")["rows"][0]["back"] == 2
    # after the years the name goes too
    sql(f"UPDATE erased_later SET due_on=current_date WHERE erasure_id={d['proof']}"); sweep(); assert set(traces(p, [f"zzq{U}2", p["word"]])) <= {"emails"} and not api("admin", "GET", "/erasures")["rows"][0]["later"]

def sweep():
    import subprocess; r = subprocess.run(["go", "test", "./internal/api", "-run", "TestKeepLive", "-count=1"], cwd=ROOT, capture_output=True, text=True, env={**os.environ, "KEEP_LIVE": "1"}); assert r.returncode == 0, r.stdout[-900:]

def t_keep():
    rules(); d = api("admin", "GET", "/data-keep")["rules"]; assert [k["key"] for k in d] == ["chats", "sms", "mail_in", "faxes", "video", "emails", "tickets", "texts", "calls", "orders", "leads", "people", "talk", "audit"] and all(not k["days"] for k in d), [k["key"] for k in d]
    assert "Between" in refused(400, "PUT", "/data-keep/chats", {"days": 3}) and api("admin", "PUT", "/data-keep/x", {"days": 90}, ok=False)[0] == 404
    count = lambda: {x: api("admin", "GET", f"/data-keep/{x}/count?days={y}")["n"] for x, y in days.items()}; days = {"chats": 3650, "sms": 3650, "tickets": 3650, "texts": 3650, "calls": 3650, "orders": 3650, "leads": 3650, "people": 3650, "emails": 90, "audit": 3650}; was = count()
    p = everything(4); h = everything(5); k = p["id"]; old = "now()-interval '4000 days'"
    for x in (p, h):
        i = x["id"]; sql(f"UPDATE conversations SET last_at={old} WHERE contact_id={i}; UPDATE sms SET created_at={old} WHERE contact_id={i}; UPDATE tickets SET resolved_at={old} WHERE contact_id={i}; UPDATE calls SET started_at={old} WHERE id IN ({x['call']},{x['stranger']}); UPDATE orders SET created_at={old} WHERE id={x['order']}; UPDATE ad_leads SET filled_at={old} WHERE contact_id={i}; UPDATE emails SET created_at=now()-interval '100 days' WHERE contact_id={i}")
    sql(f"UPDATE contacts SET hold='Court' WHERE id={h['id']}"); lonely = q1(f"INSERT INTO contacts(company_id,name,phone,phone_norm,updated_at) VALUES(1,'Lonely {U}','','',{old})"); before = len(traces(h, [f"zzq{U}5", h["phone"]]))
    n = {x: y - was[x] for x, y in count().items()}; assert n["chats"] == 1 and n["tickets"] == 1 and n["texts"] == 1 and n["people"] == 1 and n["emails"] >= 1 and n["calls"] == 1, n
    for x, y in days.items(): api("admin", "PUT", f"/data-keep/{x}", {"days": y})
    sweep(); assert sql(f"SELECT (SELECT count(*) FROM conversations WHERE contact_id={k})+(SELECT count(*) FROM sms WHERE contact_id={k})+(SELECT count(*) FROM tickets WHERE contact_id={k})+(SELECT count(*) FROM call_lines WHERE call_id={p['call']})+(SELECT count(*) FROM emails WHERE contact_id={k})+(SELECT count(*) FROM contacts WHERE id={lonely})") == "0"
    assert sql(f"SELECT customer_name||phone||amount FROM orders WHERE id={p['order']}") == "Deleted person1200.00" and sql(f"SELECT from_number FROM calls WHERE id={p['call']}") == p["phone"], "a call with a recording waits"
    assert sql(f"SELECT to_number FROM calls WHERE id={p['stranger']}") == "" and not os.path.exists(p["files"][0]) and os.path.exists(p["files"][1]) and len(traces(h, [f"zzq{U}5", h["phone"]])) == before, "a person on hold lost something"
    sql(f"DELETE FROM recordings WHERE call_id={p['call']}"); sweep(); assert sql(f"SELECT from_number||notes FROM calls WHERE id={p['call']}") == ""
    g = {x["key"]: x["gone"] for x in api("admin", "GET", "/data-keep")["rules"]}; assert g["chats"] >= 1 and g["tickets"] >= 1 and "deleted by rule" in sql("SELECT string_agg(action,',') FROM audit_logs WHERE company_id=1 AND created_at>now()-interval '1 minute'")
    sql("DELETE FROM data_keep WHERE company_id=1")

def t_requests():
    mailserver(); rules(); e = f"zzreq{U}@example.org"; assert "contact" in refused(400, "POST", "/data-requests", {"kind": "copy"}) and "not a phone" in refused(400, "POST", "/data-requests", {"kind": "copy", "phone": "12"}) and "Choose copy" in refused(400, "POST", "/data-requests", {"kind": "steal", "email": e})
    n = api("admin", "POST", "/data-requests", {"kind": "correct", "email": e, "name": "Rita"})["id"]
    assert "why" in refused(400, "PUT", f"/data-requests/{n}", {"due_on": time.strftime("%Y-%m-%d", time.localtime(time.time() + 50 * 86400))}).lower() and "three months" in refused(400, "PUT", f"/data-requests/{n}", {"due_on": "2099-01-01", "why": "x"})
    api("admin", "PUT", f"/data-requests/{n}", {"due_on": time.strftime("%Y-%m-%d", time.gmtime(time.time() + 50 * 86400)), "why": "Our old shop has to look too.", "note": "ask Bilal"}); assert "old shop" in got(e, "takes a little longer")["text"]; d = req(n)["request"]; assert d["days_left"] in (49, 50) and d["note"] == "ask Bilal"
    api("admin", "POST", f"/data-requests/{n}/finish", {"answer": "Your street is right now.", "tell": True}); assert "street is right" in got(e, "corrected")["text"] and "finished" in refused(409, "POST", f"/data-requests/{n}/finish", {})
    n = api("admin", "POST", "/data-requests", {"kind": "delete", "email": e})["id"]; assert "why" in refused(400, "POST", f"/data-requests/{n}/finish", {"refuse": True}); api("admin", "POST", f"/data-requests/{n}/finish", {"refuse": True, "answer": "We could not check that it is you.", "tell": True}); assert "could not check" in got(e, "About your request")["text"]
    # a reminder a week before, and when it is late
    n = api("admin", "POST", "/data-requests", {"kind": "copy", "email": e})["id"]; sql(f"UPDATE data_requests SET due_on=current_date-1,created_at=now()-interval '31 days' WHERE id={n}"); wait("the reminder", lambda: sql(f"SELECT told FROM data_requests WHERE id={n}") == "2", 75); got("admin@northwind.test", "is late")
    t = api("admin", "GET", "/data-requests?show=late"); assert t["totals"]["late"] >= 1 and n in [x["id"] for x in t["rows"]]; sql(f"DELETE FROM data_requests WHERE id={n}")

def t_api():
    rules(); k = api("admin", "POST", "/r/api_keys", {"name": "Priv " + U, "scopes": ["privacy"]}); key = k.get("key") or k["secret"]; H = {"Authorization": "Bearer " + key}; o = api("admin", "POST", "/r/api_keys", {"name": "Other " + U, "scopes": ["contacts"]}); H2 = {"Authorization": "Bearer " + (o.get("key") or o["secret"])}
    c, b = http_("POST", "/v1/data-requests", {"kind": "delete", "email": f"zzapi{U}@example.org"}, H); r = json.loads(b)["request"]; assert c == 200 and r["status"] == "open" and r["source"] == "api" and not r["copy_ready"], b
    assert json.loads(http_("GET", f"/v1/data-requests/{r['id']}", None, H)[1])["request"]["id"] == r["id"] and http_("GET", f"/v1/data-requests/{r['id']}", None, H2)[0] == 403 and http_("POST", "/v1/data-requests", {"kind": "delete"}, H)[0] == 400
    assert api("admin@bluebird.test", "GET", f"/data-requests/{r['id']}", ok=False)[0] == 404 and http_("GET", "/v1/data-requests/999999999", None, H)[0] == 404

def t_rights():
    for u in ("ayesha", "bilal"):
        for m, x in (("GET", "/data-requests"), ("GET", "/erasures"), ("GET", "/data-keep"), ("GET", "/privacy-setup"), ("POST", "/data-requests"), ("GET", "/data-requests/find?q=ali")): assert api(u, m, x, {} if m == "POST" else None, ok=False)[0] == 403, (u, x)
    p = everything(6); assert not api("admin@bluebird.test", "GET", "/data-requests/find?q=" + p["phone"])["rows"]
    n = api("admin@bluebird.test", "POST", "/data-requests", {"kind": "delete", "phone": p["phone"], "contacts": [p["id"]]})["id"]; d = api("admin@bluebird.test", "GET", f"/data-requests/{n}"); assert not d["holds"] and not d["people"], "another company sees this person"; was = traces(p, [f"zzq{U}6", p["phone"], p["word"]])
    api("admin@bluebird.test", "POST", f"/data-requests/{n}/erase", {"word": "DELETE"}); wait("the end", lambda: api("admin@bluebird.test", "GET", f"/data-requests/{n}")["request"]["status"] == "done"); now = traces(p, [f"zzq{U}6", p["phone"], p["word"]]); assert {k: v for k, v in was.items() if k != "data_requests"} == {k: v for k, v in now.items() if k != "data_requests"} and all(os.path.exists(f) for f in p["files"]), f"a company deleted data of another one: {was} {now}"

if __name__ == "__main__":
    names = sys.argv[1:] or ["rules", "page", "copy", "erase", "keep", "requests", "api", "rights"]; bad = 0
    for n in names:
        s = time.time()
        try: globals()["t_" + n](); print(f"PASS {n:9} {time.time() - s:5.1f}s", flush=True)
        except Exception: bad += 1; print("FAIL", n); traceback.print_exc()
    try: sql("DELETE FROM data_keep WHERE company_id=1; UPDATE privacy_setup SET page_on=false,money_years=0 WHERE company_id=1; DELETE FROM mail_accounts WHERE company_id=1")
    except Exception as e: print(e)
    sys.exit(bad > 0)
