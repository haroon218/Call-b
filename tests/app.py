#!/usr/bin/env python3
"""The app: what people are told stays readable, reaches their devices while nobody looks, and a call rings although the app is closed.
Needs the world Asterisk, metamock and netmock :9900. The real browser is in call-f/tests/app.cjs. Usage: python3 tests/app.py [name ...]"""
import base64, hashlib, hmac, json, os, secrets, socket, sys, time, traceback
from live import AG, PORT, act, agent, api, call_in, ended, forwarding, http_, last_id, new_call, quiet, setup, sql, state, status, tokens, view, wait, world
from push import UA, mk
from teams import T
SEED = {"stay": False, "plain": False, "quiet": False, "tell": {}}
class Dev:
    """A phone where somebody turned the notices on."""
    def __init__(s, who, ua=UA, sign=True):
        s.who, s.sub = who, mk("_new", {}); s.id = s.sub["id"]
        api(who, "GET", "/me"); s.key = tokens[who][0]; s.n = s.add(ua)[1].get("id")
    def add(s, ua=UA, **k): c, b = http_("POST", "/api/app/devices", {"endpoint": s.sub["endpoint"], "keys": s.sub["keys"], **k}, {"Authorization": "Bearer " + s.key, "User-Agent": ua}); return c, json.loads(b)
    def got(s, n=1, secs=15): return wait(f"{n} on the device", lambda: (lambda l: l if len(l) >= n else None)(mk("_got?id=" + s.id)), secs)
    def count(s): return len(mk("_got?id=" + s.id))
    def last(s, ok, secs=15): return wait("the notice", lambda: next((x for x in reversed(mk("_got?id=" + s.id)) if ok(x)), None), secs)
    def fate(s, status, times=1): mk("_fate", {"id": s.id, "status": status, "times": times})
    def there(s): return sql(f"SELECT count(*) FROM app_devices WHERE endpoint='{s.sub['endpoint']}' AND NOT removed") == "1"
    def refuse(s, key): c, b = http_("POST", "/api/app/refuse", {"key": key}); return c, json.loads(b)
def notes(who, **q): return api(who, "GET", "/notices?" + "&".join(f"{k}={v}" for k, v in q.items()))
def clear(*who):
    for w in who: api(w, "POST", "/notices/seen", {"all": True}); sql(f"UPDATE users SET prefs=prefs-'app' WHERE id={agent(w)['user_id']}"); sql(f"DELETE FROM app_devices WHERE user_id={agent(w)['user_id']}")
def off(n): world(f"pjsip send unregister r{n}"); wait(f"{n} to be gone", lambda: not (ext_agent(n) or {}).get("registered"))
def on(n): world(f"pjsip send register r{n}")
def ext_agent(n): return agent({v: k for k, v in AG.items()}[n])

def t_keep():
    """Giving a ticket tells its new owner once; the line stays, leads there and is read when opened. Kinds, only unread, all, older ones. Nobody sees those of others."""
    with T() as c:
        k = c.one("Customer A"); t = c.do("POST", "/r/tickets", {"subject": "Broken", "contact_id": k, "assignee_id": c.id_("ann")})["id"]; ann = c.u["ann"][0]
        r = wait("the notice", lambda: (lambda r: r["rows"] and r)(notes(ann))); n = r["rows"][0]; assert n["kind"] == "tickets" and n["path"] == f"/tickets/{t}" and "Broken" in n["text"] and r["unread"] == len(r["rows"]), r
        assert not notes(c.u["cat"][0])["rows"] and api(c.u["cat"][0], "POST", "/notices/seen", {"id": n["id"]})["n"] == 0
        assert api(ann, "POST", "/notices/seen", {"path": f"/tickets/{t}"})["n"] >= 1 and api(ann, "GET", "/notices/count")["unread"] == 0 and not notes(ann, new=1)["rows"] and notes(ann, kind="tickets")["rows"] and not notes(ann, kind="talk")["rows"]
        assert api(ann, "POST", "/notices/seen", {}, ok=False)[0] == 400
        sql(f"INSERT INTO notices(company_id,user_id,kind,text,at) SELECT {c.id},{c.id_('ann')},'other','Old '||g,now()-g*interval '1 hour' FROM generate_series(1,120) g")
        a = notes(ann); b = notes(ann, before=a["rows"][-1]["id"]); assert len(a["rows"]) == 50 and a["more"] and len(b["rows"]) == 50 and not {x["id"] for x in a["rows"]} & {x["id"] for x in b["rows"]}
        assert api(ann, "POST", "/notices/seen", {"all": True})["n"] == 120
        # a task that is due, once
        sql("DELETE FROM notices WHERE user_id=" + str(c.id_("ann"))); x = c.do("POST", "/r/tasks", {"title": "Ring the bank", "contact_id": k, "assignee_id": c.id_("ann")})["id"]; sql(f"UPDATE tasks SET due_at=now() WHERE id={x}")
        n = wait("the due task", lambda: next((n for n in notes(ann)["rows"] if n["text"].startswith("Due now")), None), 40); assert n["text"].startswith("Due now: Ring the bank, Customer A") and n["path"] == f"/tasks?open={x}", n; api(ann, "POST", "/notices/seen", {"all": True}); time.sleep(22)
        assert len([n for n in notes(ann)["rows"] if n["text"].startswith("Due now")]) == 1, "told twice"
        ks = {k["key"] for k in notes(ann)["kinds"]}; assert {"tickets", "chats", "tasks", "customers"} <= ks and "orders" not in ks and "calls" not in ks, ks

def t_device():
    """A device joins, gets a test, shows errors of the service, is removed and does not come back by itself; it moves; signing out ends it; only devices of the person."""
    with T() as c:
        ann, ben = c.u["ann"][0], c.u["ben"][0]; d = Dev(ann); a = api(ann, "GET", "/app"); assert len(a["key"]) > 80 and [(x["device"], x["browser"], x["here"]) for x in a["devices"]] == [("Android phone", "Chrome 140", True)] or a["devices"][0]["here"], a
        assert api(ann, "POST", f"/app/devices/{d.n}/test")["ok"]; m = d.got()[0]; assert m["title"] == "It works" and m["_topic"], m
        assert api(ben, "POST", f"/app/devices/{d.n}/test", ok=False)[0] == 404 and api(ben, "DELETE", f"/app/devices/{d.n}", ok=False)[0] == 404 and d.there()
        assert c.do("GET", "/app")["devices"] == [] and "endpoint" not in json.dumps(a)
        for bad in ({"endpoint": "http://127.0.0.1:5432/x"}, {"endpoint": "https://evil.test/x"}, {"keys": {"p256dh": "x", "auth": "y"}}): assert http_("POST", "/api/app/devices", {"endpoint": d.sub["endpoint"], "keys": d.sub["keys"], **bad}, {"Authorization": "Bearer " + d.key})[0] == 400, bad
        d.fate(403); assert api(ann, "POST", f"/app/devices/{d.n}/test", ok=False)[0] == 502 and "403" in api(ann, "GET", "/app")["devices"][0]["error"]; assert api(ann, "POST", f"/app/devices/{d.n}/test")["ok"] and not api(ann, "GET", "/app")["devices"][0]["error"]
        n = mk("_new", {}); assert json.loads(http_("POST", "/api/app/moved", {"old": d.sub["endpoint"], "endpoint": n["endpoint"], "keys": n["keys"]})[1])["ok"]; assert not d.there(); d.sub, d.id = n, n["id"]; assert d.there()
        api(ann, "DELETE", f"/app/devices/{d.n}"); assert not api(ann, "GET", "/app")["devices"]; assert d.add(again=True)[1]["id"] == 0 and not d.there(), "came back by itself"; assert d.add()[1]["id"] == d.n and d.there()
        d.fate(410); assert api(ann, "POST", f"/app/devices/{d.n}/test", ok=False)[0] == 502 and not d.there(), "the browser took it back"
        # the same browser, another person; then the sign-in ends
        e = Dev(ann); f = Dev.__new__(Dev); api(ben, "GET", "/me"); f.who, f.sub, f.id, f.key = ben, e.sub, e.id, tokens[ben][0]; f.n = f.add()[1]["id"]; assert not api(ann, "GET", "/app")["devices"] and len(api(ben, "GET", "/app")["devices"]) == 1
        sql(f"UPDATE sessions SET revoked_at=now() WHERE user_id={c.id_('ben')}"); c.do("POST", "/r/tickets", {"subject": "Secret", "assignee_id": c.id_("ben")}); time.sleep(2.5); assert e.count() == 0, "a notice after the sign-in ended"

def t_choice():
    """What reaches a device: by kind, not in quiet hours, without names when asked for, not while somebody looks at the panel. Ten messages are one line."""
    with T() as c:
        ann = c.u["ann"][0]; d = Dev(ann); give = lambda s: c.do("POST", "/r/tickets", {"subject": s, "assignee_id": c.id_("ann")})["id"]
        t = give("Lamp is dark"); m = d.last(lambda x: "Lamp" in x["body"]); assert m["title"] == "Tickets" and m["path"] == f"/tickets/{t}" and m["badge"] == 1, m
        for bad, f in (({"tell": {"nothing": True}}, "tell"), ({"quiet": True, "from": "25:00", "to": "08:00"}, "from"), ({"quiet": True, "from": "08:00", "to": "08:00"}, "to")): s, e = api(ann, "PUT", "/app", bad, ok=False); assert s == 400 and f in json.dumps(e), e
        put = lambda **k: api(ann, "PUT", "/app", {**SEED, "from": "20:00", "to": "08:00", **k}); n = d.count()
        put(tell={"tickets": False}); give("Not this one"); time.sleep(2); assert d.count() == n and api(ann, "GET", "/notices/count")["unread"] == 2, "still on the page"
        put(tell={"tickets": True}, quiet=True, **{"from": "00:00", "to": "23:59"}); give("At night"); time.sleep(2); assert d.count() == n
        put(tell={"tickets": True}, plain=True); give("Private thing"); m = d.last(lambda x: x["title"] == "Tickets" and "Open the app" in x["body"]); assert "Private" not in json.dumps(m)
        # a customer who writes
        acc = c.do("POST", "/r/meta_accounts", {"channel": "whatsapp", "name": "WhatsApp", "external_id": "55" + str(c.id) + str(int(time.time()))[-5:], "waba_id": "2000009", "token": "dev-token", "app_secret": "dev-app-secret"})["id"]; k = c.one("Chat Person"); v = int(sql(f"INSERT INTO conversations(company_id,account_id,contact_id,peer_id,peer_name,assignee_id) VALUES({c.id},{acc},{k},'923001','Chat Person',{c.id_('ann')}) RETURNING id").split()[0]); put()
        for i in range(3): talk(c, v, f"Hello {i}")
        m = d.last(lambda x: x["title"].startswith("Chat Person") and x["body"] == "Hello 2"); assert m["title"] == "Chat Person (3)" and m["path"] == f"/inbox?open={v}", m
        l = [x for x in notes(ann)["rows"] if x["kind"] == "chats"]; assert len(l) == 1 and l[0]["times"] == 3, l
        # nobody has it: only who wants to know
        sql(f"UPDATE conversations SET assignee_id=NULL WHERE id={v}"); n = d.count(); talk(c, v, "Anyone?"); time.sleep(1.5); assert d.count() == n; put(tell={"open_chats": True}); talk(c, v, "Anybody?"); d.last(lambda x: x["body"] == "Anybody?")
        sql(f"UPDATE conversations SET ai_state='on' WHERE id={v}"); n = d.count(); talk(c, v, "The AI answers this"); time.sleep(1.5); assert d.count() == n
        # somebody looks at the panel
        w = Eyes(ann); w.look(True); time.sleep(.4); n = d.count(); give("On the screen"); time.sleep(2); assert d.count() == n, "disturbed although the panel is open"; w.look(False); time.sleep(.3); give("Tab is hidden"); d.last(lambda x: "hidden" in x["body"]); w.end()

def talk(c, conv, text):
    """A message of a customer, the way the service brings it."""
    peer, ph, pub = sql(f"SELECT v.peer_id,a.external_id,a.public_id FROM conversations v JOIN meta_accounts a ON a.id=v.account_id WHERE v.id={conv}").split("|"); i = "wamid." + secrets.token_hex(8)
    b = json.dumps({"object": "whatsapp_business_account", "entry": [{"id": "1", "changes": [{"field": "messages", "value": {"metadata": {"phone_number_id": ph}, "contacts": [{"wa_id": peer, "profile": {"name": "Chat Person"}}], "messages": [{"from": peer, "id": i, "type": "text", "text": {"body": text}}]}}]}]}).encode()
    r = http_("POST", "/hooks/meta/" + pub, b, {"X-Hub-Signature-256": "sha256=" + hmac.new(b"dev-app-secret", b, hashlib.sha256).hexdigest()}); assert r[0] == 200, r; wait("the message", lambda: sql(f"SELECT 1 FROM messages WHERE external_id='{i}'"))

class Eyes:
    """The panel in a browser: only its live connection."""
    def __init__(s, who):
        api(who, "GET", "/me"); s.s = socket.create_connection(("127.0.0.1", PORT)); s.s.sendall(f"GET /api/ws HTTP/1.1\r\nHost: localhost:{PORT}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: {base64.b64encode(os.urandom(16)).decode()}\r\n\r\n".encode())
        assert b"101" in s.s.recv(4096); s.say({"token": tokens[who][0], "company": ""}); time.sleep(.5)
    def say(s, d):
        b = json.dumps(d).encode(); m = os.urandom(4); n = len(b); h = bytes([0x81, 0x80 | n]) if n < 126 else bytes([0x81, 0x80 | 126]) + n.to_bytes(2, "big"); s.s.sendall(h + m + bytes(x ^ m[i % 4] for i, x in enumerate(b)))
    def look(s, on): s.say({"seen": on})
    def end(s): s.s.close()

def t_ring():
    """The phone is not connected. The device rings with who calls; the phone comes back and the call arrives there. Not taken: a missed call stays. Declined on the lock screen: the caller goes on at once."""
    setup(); quiet(); clear("bilal"); d = Dev("bilal"); off("101")
    try:
        a = last_id(); call_in("922135550102", "stay", "923005551003"); n = new_call(a); m = d.last(lambda x: x.get("ring") == n); who = sql("SELECT name FROM contacts WHERE company_id=1 AND phone_norm='923005551003' ORDER BY id LIMIT 1")
        assert m["title"] == who and m["_ttl"] <= 60 and m["tag"] == f"call:{n}" and m["no"].count("-") == 3, m
        time.sleep(2); assert view(n)["status"] != "talking"; on("101"); v = status(n, "talking", 20); assert v["user_id"] == agent("bilal")["user_id"]; assert not [x for x in mk("_got?id=" + d.id) if x["title"] == "Missed call"]; act("bilal", n, "hangup"); ended(n)
        assert not [x for x in notes("bilal", kind="calls", new=1)["rows"] if str(n) in x["path"]], "a missed call that was taken"
        # nobody comes
        off("101")
        a = last_id(); call_in("922135550102", "stay", "923005551004"); n = new_call(a); d.last(lambda x: x.get("ring") == n); m = d.last(lambda x: x["title"] == "Missed call" and x["tag"] == f"call:{n}", 60); l = wait("the line", lambda: [x for x in notes("bilal", kind="calls")["rows"] if x["path"] == f"/calls/{n}"]); assert len(l) == 1 and l[0]["text"].startswith("You missed a call from "), l; world("channel request hangup all"); ended(n)
        # declined
        a = last_id(); call_in("922135550102", "stay", "923005551005"); n = new_call(a); m = d.last(lambda x: x.get("ring") == n); t = time.time()
        assert d.refuse(m["no"][:-1] + ("0" if m["no"][-1] != "0" else "1"))[0] == 403 and d.refuse(m["no"].replace(f"-{n}-", f"-{n+1}-"))[0] == 403 and d.refuse("x")[0] == 403; assert d.refuse(m["no"]) == (200, {"ok": True})
        d.last(lambda x: x["tag"] == f"call:{n}" and not x.get("ring"), 6); assert time.time() - t < 6; assert d.refuse(m["no"])[1]["ok"] is False; world("channel request hangup all"); ended(n)
        # he does not want calls there: his phone counts as not connected, as before
        api("bilal", "PUT", "/app", {**SEED, "tell": {"calls": False}}); forwarding("bilal", fwd_offline="102"); state("ayesha", "available"); k = d.count(); a = last_id(); call_in("922135550102", "stay", "923005551003"); n = new_call(a); wait("ayesha to have it", lambda: (v := view(n)) and v["user_id"] == agent("ayesha")["user_id"] and v["status"] == "talking"); assert not [x for x in mk("_got?id=" + d.id)[k:] if x.get("ring")]; act("ayesha", n, "hangup"); ended(n)
        # he wants them, and does not come: the same rule applies after the ringing
        api("bilal", "PUT", "/app", {"tell": {"calls": True}}); state("ayesha", "available"); a = last_id(); call_in("922135550102", "stay", "923005551003"); n = new_call(a); d.last(lambda x: x.get("ring") == n); wait("ayesha to have it after the ringing", lambda: (v := view(n)) and v["user_id"] == agent("ayesha")["user_id"] and v["status"] == "talking", 60); act("ayesha", n, "hangup"); ended(n)
    finally: world("channel request hangup all"); forwarding("bilal"); on("101"); clear("bilal"); quiet()

def t_queue():
    """Staying in the queues while the app is closed: callers ring the device, the phone comes back and has the call. Another agent takes it: the device says who. Without the choice the agent gets nothing."""
    setup(); quiet(); clear("bilal"); d = Dev("bilal"); api("bilal", "PUT", "/app", {**SEED, "stay": True}); wait("bilal is reached", lambda: agent("bilal").get("stays"))
    try:
        off("101"); state("bilal", "available"); time.sleep(1); a = last_id(); call_in("922135550101", "stay", "923005551003"); n = new_call(a); m = d.last(lambda x: x.get("ring") == n, 40); assert m["body"].startswith("Calls ") and len(m["body"]) > 8, m
        on("101"); v = status(n, "talking", 25); assert v["user_id"] == agent("bilal")["user_id"]; act("bilal", n, "hangup"); ended(n); assert not [x for x in notes("bilal", kind="calls", new=1)["rows"] if str(n) in x["path"]]
        # the dialer needs a phone that is there now
        api("bilal", "POST", f"/calls/{n}/wrapup", {"done": True}, ok=False); off("101"); state("bilal", "available"); assert agent("bilal")["state"] == "available" and agent("bilal")["registered"] is False
        api("bilal", "PUT", "/app", SEED); wait("not reached any more", lambda: not agent("bilal").get("stays"), 10); k = d.count(); a = last_id(); call_in("922135550101", "stay", "923005551004"); n = new_call(a); status(n, "queued", 40); time.sleep(4); assert not [x for x in mk("_got?id=" + d.id)[k:] if x.get("ring")]; world("channel request hangup all"); ended(n)
    finally: world("channel request hangup all"); on("101"); clear("bilal"); quiet()

def t_manifest():
    """The app has the name of the platform, and at the address of a company its own; the pictures and the worker are there."""
    c, b = http_("GET", "/app.webmanifest"); m = json.loads(b); assert c == 200 and m["name"] and m["display"] == "standalone" and {i["sizes"] for i in m["icons"]} == {"192x192", "512x512"} and m["protocol_handlers"][0]["protocol"] == "tel", m
    for i in m["icons"]: c, p = http_("GET", i["src"]); assert c == 200 and p[:4] == b"\x89PNG", i
    c, p = http_("GET", "/sw.js"); assert c == 200 and b"notificationclick" in p; assert b"No connection" in http_("GET", "/offline.html")[1]
    with T() as c:
        sql(f"INSERT INTO brands(company_id,name,host) VALUES({c.id},'Bright Homes','desk{c.id}.bright.test') ON CONFLICT DO NOTHING"); sql(f"UPDATE companies SET settings=settings||'{{}}' WHERE id={c.id}"); assert json.loads(http_("GET", "/app.webmanifest", headers={"Host": f"desk{c.id}.bright.test"})[1])["name"]

if __name__ == "__main__":
    bad = 0
    for n in sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_")]:
        try: globals()["t_" + n](); print("PASS", n, flush=True)
        except Exception: bad += 1; print("FAIL", n, flush=True); traceback.print_exc()
    sys.exit(bad)
