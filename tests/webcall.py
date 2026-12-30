#!/usr/bin/env python3
"""Calls from the website: settings, who may start a call, limits, what is proved and what is only typed, callbacks, sign-ins that end, contact, privacy, merge, report.
The calls themselves, with sound, are tested in call-f/tests/webcall.cjs. Usage: python3 tests/webcall.py [name ...]"""
import hashlib, hmac, http.client, json, random, sys, time, traceback, uuid
from live import BASE, api, http_, sql, wait, PORT
from providers import refused
from points import Own
U = uuid.uuid4().hex[:6]; HOST = "shop.example.com"
UA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0 Safari/537.36"
Q = lambda c=1: int(sql(f"SELECT min(id) FROM queues WHERE company_id={c}"))
def new(who="admin", co=1, **k):
    r = api(who, "POST", "/r/web_lines", {"name": f"{U} line", "domains": [HOST], "dest_type": "queue", "dest_id": Q(co), "ask": ["name", "phone", "email"], "must": [], **k}); return api(who, "GET", f"/r/web_lines/{r['id']}")
def put(x, **k): api("admin", "PATCH", f"/r/web_lines/{x['id']}", k)
class V:
    """One browser with our page open."""
    def __init__(me, x, origin=None, ua=UA): me.pub, me.origin, me.ua, me.ip = x["public_id"], origin or BASE, ua, f"127.{random.randrange(1, 250)}.{random.randrange(250)}.{random.randrange(2, 250)}"
    def ask(me, act, ok=True, **k):
        h = http.client.HTTPConnection("127.0.0.1", PORT, source_address=(me.ip, 0), timeout=15); h.request("POST", f"/webcall/{me.pub}/{act}", json.dumps({"page": f"https://{HOST}/sofas?card=secret", "title": "Sofas", "w": 1200, **k}), {"User-Agent": me.ua, "Origin": me.origin}); r = h.getresponse(); b = r.read(); b = json.loads(b) if b else {}
        if ok: assert r.status in (200, 204), (act, r.status, b)
        return b if ok else (r.status, b)
def row(n): return json.loads(sql(f"SELECT row_to_json(w) FROM web_calls w WHERE id={n}"))
def sign(key, user="", email="", phone="", name="Mona"): return {"user": user, "email": email, "phone": phone, "name": name, "signature": hmac.new(key.encode(), f"{user}\n{email}\n{phone}".encode(), hashlib.sha256).hexdigest()}

def t_settings():
    for f, v in [("domains", ["not a site"]), ("accent", "red"), ("only_on", ["prices"]), ("ask", ["age"]), ("must", ["name", "city"]), ("title", "x" * 61), ("topics", [{"name": ""}]), ("topics", [{"name": "A"}, {"name": "a"}]), ("topics", [{"name": "A", "queue_id": 99999999}]), ("dest_id", 99999999), ("max_calls", 0), ("closed", "sleep")]:
        refused(f, "admin", "POST", "/r/web_lines", {"name": "x", "domains": [HOST], "dest_type": "queue", "dest_id": Q(), "ask": ["name"], "must": [], f: v})
    refused("must", "admin", "POST", "/r/web_lines", {"name": "x", "dest_type": "queue", "dest_id": Q(), "ask": ["name"], "must": ["phone"]}); refused("dest_type", "admin", "POST", "/r/web_lines", {"name": "x"})
    foreign = sql("SELECT min(id) FROM queues WHERE company_id<>1"); foreign and refused("dest_id", "admin", "POST", "/r/web_lines", {"name": "x", "dest_type": "queue", "dest_id": int(foreign)})
    x = new(title="Ask <us>", accent="#123456"); assert len(x["public_id"]) == 20 and not x["secret_set"] and "secret_enc" not in x
    c, b = http_("GET", f"/webcall/{x['public_id']}.js"); b = b.decode(); assert c == 200 and "#123456" in b and "__CONFIG__" not in b and "Ask <us>" not in b.split("\n")[3], b[:900]
    c, b = http_("GET", f"/call/{x['public_id']}"); assert c == 200 and b"Ask <us>" not in b and b"/sdk/call.js" in b; assert http_("GET", "/call/0000000000000000000a")[0] == 404 and http_("GET", "/webcall/0000000000000000000a.js")[1].startswith(b"/*")
    p = api("admin", "POST", "/web-lines/preview", {"title": "T", "topics": [{"name": "One"}], "ask": ["name"], "must": []}); assert p["topics"] == ["One"] and p["open"]; assert api("ayesha", "POST", "/web-lines/preview", {}, ok=False)[0] == 403 and api("ayesha", "GET", "/r/web_lines", ok=False)[0] == 403
    y = api("admin", "POST", "/r/web_chats", {"name": f"{U} chat", "domains": [HOST]})["id"]; put(x, chat_id=y); refused("chat_id", "admin", "POST", "/r/web_lines", {"name": "z", "dest_type": "queue", "dest_id": Q(), "chat_id": y})
    b = http_("GET", "/c/" + sql(f"SELECT public_id FROM web_chats WHERE id={y}") + ".js")[1].decode(); assert f"/call/{x['public_id']}?in=1" in b, "the chat has the call button"; api("admin", "DELETE", f"/r/web_chats/{y}")
    put(x, enabled=False); wait("it is off", lambda: V(x).ask("start", False)[0] == 410); assert http_("GET", f"/webcall/{x['public_id']}.js")[1].startswith(b"/*"); api("admin", "DELETE", f"/r/web_lines/{x['id']}")

def t_door():
    x = new(must=["name"], topics=[{"name": "Prices", "queue_id": Q()}, {"name": "Other"}]); v = V(x)
    for o in ("https://evil.test", "https://" + HOST, "null"): assert V(x, o).ask("start", False)[0] == 403, o
    assert V(x, ua="Googlebot/2.1").ask("start", False)[0] == 429 and v.ask("nothing", False)[0] == 404
    for want, k in [("name", {}), ("topic", {"name": "A"}), ("topic", {"name": "A", "topic": "Made up"}), ("phone", {"name": "A", "topic": "Other", "phone": "12"}), ("email", {"name": "A", "topic": "Other", "email": "nobody"})]:
        c, b = v.ask("start", False, **k); assert c in (400, 422) and b["error"]["field"] == want, (want, c, b)
    assert v.ask("start", False, name="A", topic="Other", company="robot")[0] == 429, "a field that only robots see"
    r = v.ask("start", name="  Hina <b>  ", phone="0300 1234567", email="Hina@Shop.TEST", topic="Prices"); w = row(r["id"]); assert w["phone"] == "923001234567" and w["email"] == "hina@shop.test" and w["queue_id"] == Q() and w["page"] == HOST + "/sofas" and not w["phone_ok"] and w["proved"] == "" and w["device"] == "computer", w
    assert "<b>" not in sql(f"SELECT callerid FROM ps_endpoints WHERE id='{r['user']}'") and r["user"] == f"w{r['id']}" and r["key"] not in json.dumps(w); assert sql(f"SELECT context||' '||allow_transfer FROM ps_endpoints WHERE id='{r['user']}'") == "from-web no" and r["password"] not in sql(f"SELECT row_to_json(a) FROM ps_auths a WHERE id='{r['user']}'")
    assert v.ask("state", id=r["id"], key=r["key"])["status"] == "calling"
    for k in ({"id": r["id"], "key": "wrong"}, {"id": r["id"]}, {"id": r["id"] + 999, "key": r["key"]}): assert v.ask("state", False, **k)[0] == 404
    assert v.ask("rate", False, id=r["id"], key=r["key"], stars=5)[0] == 404 and v.ask("rate", False, id=r["id"], key=r["key"], stars=9)[0] in (400, 422)
    v.ask("bye", id=r["id"], key=r["key"]); assert sql(f"SELECT count(*) FROM ps_endpoints WHERE id='{r['user']}'") == "0" and v.ask("state", id=r["id"], key=r["key"])["status"] == "ended", "who changes their mind leaves no sign-in"
    r = V(x).ask("start", name="B", topic="Other"); sql(f"UPDATE web_calls SET created_at=now()-interval '5 minutes' WHERE id={r['id']}"); wait("an unused sign-in ends", lambda: sql(f"SELECT count(*) FROM ps_auths WHERE id='w{r['id']}'") == "0", 45); api("admin", "DELETE", f"/r/web_lines/{x['id']}")

def t_limits():
    x = new(max_calls=1); v = V(x); n = [v.ask("start", False, name="A")[0] for _ in range(22)]; assert n[:20].count(200) == 20 and n[20:] == [429, 429], n
    assert V(x).ask("start")["id"]; assert V(x).ask("start", False)[0] == 409, "sign-ins that nobody uses are limited for each button"; api("admin", "DELETE", f"/r/web_lines/{x['id']}")
    s = api("admin", "POST", "/r/schedules", {"name": f"{U} never", "timezone": "Asia/Karachi", "weekly": {}})["id"]; x = new(schedule_id=s, away="Back on Monday"); c, b = V(x).ask("start", False); assert c == 409 and b["error"]["code"] == "closed" and "Monday" in b["error"]["message"], b; api("admin", "DELETE", f"/r/web_lines/{x['id']}"); api("admin", "DELETE", f"/r/schedules/{s}")

def t_who():
    x = new(); key = api("admin", "POST", f"/web-lines/{x['id']}/secret", {})["secret"]; assert api("admin", "GET", f"/r/web_lines/{x['id']}")["secret_set"] and key not in sql(f"SELECT row_to_json(w) FROM web_lines w WHERE id={x['id']}")
    m = f"{U}@known.test"; k = api("admin", "POST", "/r/contacts", {"name": f"Known {U}", "email": m, "phone": f"+92345{int(U, 16) % 10**7:07d}"})["id"]; ph = sql(f"SELECT phone_norm FROM contacts WHERE id={k}")
    w = row(V(x).ask("start", name="Me", who=sign(key, "7", m, "+" + ph))["id"]); assert w["proved"] == "signature" and w["contact_id"] == k and w["phone_ok"] and w["phone"] == ph, w
    w = row(V(x).ask("start", name="Me", phone="+" + ph, who=sign(key, "7", m))["id"]); assert w["proved"] == "signature" and not w["phone_ok"], "a number that the website did not sign stays typed"
    for bad in ({**sign(key, "7", m), "email": "other@known.test"}, sign("wrong", "7", m), {**sign(key), "signature": sign(key)["signature"]}): assert V(x).ask("start", False, who=bad)[0] == 403
    w = row(V(x).ask("start", name="Thief", phone="+" + ph, email=m)["id"]); assert w["proved"] == "" and not w["phone_ok"] and w["contact_id"] is None, "typed words open nothing"
    api("admin", "DELETE", f"/r/web_lines/{x['id']}"); api("admin", "DELETE", f"/r/contacts/{k}")

def t_callback():
    x = new(topics=[{"name": "Prices"}]); n = f"92346{int(U, 16) % 10**7:07d}"; v = V(x); get = lambda p=n: json.loads(sql(f"SELECT coalesce(json_agg(c ORDER BY id),'[]') FROM callbacks c WHERE phone='{p}'"))
    c, b = v.ask("callback", False, topic="Prices", name="A"); assert b["error"]["field"] == "phone", b
    v.ask("callback", topic="Prices", name=f"Omar {U}", phone="0" + n[2:], note="After six, please"); l = get(); assert len(l) == 1 and l[0]["queue_id"] is None and "Prices. After six, please" in l[0]["note"] and l[0]["contact_id"], l
    v.ask("callback", topic="Prices", phone=n, note="Again"); assert len(get()) == 1, "one line for one number"; v.ask("callback", topic="Prices", phone=n); r = v.ask("callback", topic="Prices", phone=n, note="Fourth"); assert r["ok"] and "Fourth" not in get()[0]["note"], "a stranger cannot be bothered again and again"
    put(x, call_back="queue"); sql(f"DELETE FROM callbacks WHERE phone='{n}'"); n2 = n[:-1] + str((int(n[-1]) + 1) % 10); time.sleep(.3); V(x).ask("callback", topic="Prices", phone=n2); assert get(n2)[0]["queue_id"] == Q(); f = "4420" + n[-8:]; V(x).ask("callback", topic="Prices", phone="+" + f); assert get(f)[0]["queue_id"] is None, "numbers of other countries wait for a person"
    v = V(x); a = [v.ask("callback", False, topic="Prices", phone="+92347000%04d" % i)[0] for i in range(6)]; assert a == [200] * 5 + [429], a
    put(x, closed="message"); time.sleep(.3); assert V(x).ask("callback", False, topic="Prices", phone=n)[0] == 404; sql(f"DELETE FROM callbacks WHERE company_id=1 AND (phone IN ('{n}','{n2}','{f}') OR phone LIKE '92347000000%')"); sql(f"DELETE FROM contacts WHERE company_id=1 AND (phone_norm IN ('{n}','{n2}','{f}') OR phone_norm LIKE '92347000000%')"); api("admin", "DELETE", f"/r/web_lines/{x['id']}")

def t_after():
    """What a call leaves behind: missed calls, the right contact, merging, privacy, report, deleting the button."""
    with Own("crm", "calls", "telephony", "reports") as c:
        q = c.do("POST", "/r/queues", {"name": "Help"})["id"]; x = c.do("POST", "/r/web_lines", {"name": "Shop", "dest_type": "queue", "dest_id": q, "ask": ["name"], "must": []})["id"]; a, b = c.one("Asma", email=f"a{U}@x.test"), c.one("Bano", email=f"b{U}@x.test")
        def call(name, email, contact="NULL", talk=0, stars="NULL"):
            n = sql(f"INSERT INTO calls(company_id,direction,source,from_number,to_number,status,result,via,contact_id,started_at,connected_at,ended_at,talk_seconds,wait_seconds,rating,rating_of) VALUES({c.id},'inbound','trunk','anonymous','web','ended','{'answered' if talk else 'abandoned'}','web',{contact},now()-interval '1 minute',{'now()' if talk else 'NULL'},now(),{talk},8,{stars},5) RETURNING id").split("\n")[0]
            sql(f"INSERT INTO web_calls(company_id,line_id,call_id,key_hash,name,email,topic,page,contact_id,device,ip,open) VALUES({c.id},{x},{n},'x','{name}','{email}','Prices','{HOST}/sofas',{contact},'phone','1.2.3.4',false)"); return int(n)
        n1, n2, n3 = call("Asma T", f"a{U}@x.test", a), call("Bee", f"b{U}@x.test"), call("Bee", f"b{U}@x.test", talk=65, stars=4)
        m = c.do("GET", "/missed")["rows"]; assert [(r["phone"], r["contact_id"], r["via"]) for r in m] == [("", a, "web")], m
        d = c.do("GET", f"/calls/{n2}"); assert d["web"]["maybe"] == b and d["web"]["topic"] == "Prices" and not d["web"]["sure"] and d["web"]["line"] == "Shop", d["web"]; assert [r["contact"] for r in c.do("GET", "/calls?via=web&q=Bee")["rows"]] == ["Bee", "Bee"]
        refused("contact_id", c.me, "POST", f"/calls/{n2}/contact", {"contact_id": 99999999}); assert c.do("POST", f"/calls/{n2}/contact", {"contact_id": b})["name"].startswith("Bano"); assert c.do("GET", f"/calls/{n2}")["web"]["contact_id"] == b
        r = c.do("GET", "/reports/web-calls?range=7d"); t = r["totals"]; assert (t["calls"], t["talked"], t["missed"], t["stars"], t["talk"]) == (3, 1, 2, 4.0, 65) and r["pages"][0]["name"] == HOST + "/sofas" and r["topics"][0]["calls"] == 3 and sum(h["n"] for h in r["hours"]) == 3 and sum(s["talked"] + s["missed"] for s in r["series"]) == 3, r
        c.do("DELETE", f"/r/web_lines/{x}"); r = c.do("GET", "/reports/web-calls?range=7d"); assert r["totals"]["calls"] == 3 and r["rows"][0]["name"] == "Deleted", "the numbers stay when the button goes"
        c.do("POST", "/contacts/merge", {"keep": a, "drop": b}); assert sql(f"SELECT count(*) FROM web_calls WHERE contact_id={a}") == "2"
        assert sql(f"SELECT count(*) FROM web_calls WHERE company_id={c.id} AND ip<>''") == "3"; sql(f"UPDATE web_calls SET created_at=now()-interval '40 days' WHERE company_id={c.id}"); wait("addresses are forgotten after a month", lambda: sql(f"SELECT count(*) FROM web_calls WHERE company_id={c.id} AND ip<>''") == "0", 45)
    with Own("crm") as c: assert c.do("GET", "/r/web_lines", ok=False)[0] == 403, "without the call centre there are no website calls"

if __name__ == "__main__":
    names = sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_")]; bad = 0
    for k in names:
        t = time.time()
        try: globals()["t_" + k](); print(f"PASS {k} {time.time() - t:.0f}s", flush=True)
        except Exception: bad += 1; print("FAIL", k, traceback.format_exc()[-1500:], flush=True)
    sys.exit(bad > 0)
