#!/usr/bin/env python3
"""Live tests: real SIP calls through Asterisk, driven by the public API. Needs scripts/dev-up.sh --seed and scripts/serve.sh.
Run all: tests/live.py    Run some: tests/live.py queue transfer"""
import base64, hashlib, hmac, http.server, json, os, subprocess, sys, threading, time, urllib.request, urllib.error
ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
ENV = dict(l.strip().split("=", 1) for l in open(ROOT + "/run/dev.env") if "=" in l)
BASE = "http://127.0.0.1:8080"
PHONE_PW = "live-test-phone-password"
tokens = {}

class ApiError(Exception): pass

def http_(method, url, data=None, headers=None):
    b = data if isinstance(data, (bytes, type(None))) else json.dumps(data).encode()
    r = urllib.request.Request(BASE + url, b, headers or {}, method=method)
    try:
        with urllib.request.urlopen(r, timeout=30) as f: return f.status, f.read()
    except urllib.error.HTTPError as e: return e.code, e.read()

def api(user, method, path, data=None, ok=True):
    if user not in tokens or time.time() - tokens[user][1] > 400:
        c, b = http_("POST", "/api/auth/login", {"email": user + "@northwind.test", "password": ENV["SEED_PASSWORD"]})
        tokens[user] = (json.loads(b)["access"], time.time())
    c, b = http_(method, "/api" + path, data, {"Authorization": "Bearer " + tokens[user][0]})
    if ok and c != 200: raise ApiError(f"{method} {path}: {c} {b.decode()[:300]}")
    try: return json.loads(b) if ok else (c, json.loads(b))
    except ValueError: return b

def sql(q):
    return subprocess.run(["psql", ENV["DB_SYS_URL"].split("?")[0], "-Atc", q], capture_output=True, text=True, check=True).stdout.strip()

def world(cmd): return subprocess.run(["asterisk", "-C", ROOT + "/run/world/etc/asterisk.conf", "-rx", cmd], capture_output=True, text=True).stdout
def pbx(cmd): return subprocess.run(["asterisk", "-C", ROOT + "/run/etc/asterisk.conf", "-rx", cmd], capture_output=True, text=True).stdout
# Three people and the recorder make four channels.
def biggest_bridge(): return max([int(l.split()[1]) for l in pbx("bridge show all").splitlines() if len(l.split()) > 3 and l.split()[1].isdigit()] or [0])
def call_in(number, does, caller): subprocess.run([ROOT + "/tests/world/call.sh", number, does, caller], check=True)

def wait(what, fn, secs=20):
    end = time.time() + secs
    while True:
        v = fn()
        if v: return v
        if time.time() > end: raise AssertionError("waited too long for: " + what)
        time.sleep(.25)

def last_id(): return int(sql("SELECT coalesce(max(id),0) FROM calls"))
def call_row(n):
    s = sql(f"SELECT row_to_json(c) FROM calls c WHERE id={n}")
    return json.loads(s) if s else None
def new_call(after, extra="true", secs=20): return int(wait("a new call", lambda: sql(f"SELECT id FROM calls WHERE id>{after} AND {extra} ORDER BY id LIMIT 1"), secs))
def ended(n, secs=30): wait(f"call {n} to end", lambda: sql(f"SELECT 1 FROM calls WHERE id={n} AND ended_at IS NOT NULL"), secs); return call_row(n)
def view(n): return next((c for c in api("admin", "GET", "/floor")["calls"] if c["id"] == n), None)
def status(n, st, secs=20): return wait(f"call {n} to be {st}", lambda: (v := view(n)) and v["status"] == st and v, secs)
def events(n): return sql(f"SELECT string_agg(type,' ' ORDER BY id) FROM call_events WHERE call_id={n}")
def state(user, s, reason=""): api(user, "POST", "/desk/state", {"state": s, "reason": reason})
def agent(user): return api(user, "GET", "/desk")["agent"]
def act(user, n, op, **dest): return api(user, "POST", f"/calls/{n}/act", {"op": op, "dest": dest})
def quiet():
    for u in ("bilal", "ayesha", "hamza"):
        for c in api("admin", "GET", "/floor")["calls"]: api("admin", "POST", f"/calls/{c['id']}/act", {"op": "hangup"}, ok=False)
    wait("all calls to end", lambda: not api("admin", "GET", "/floor")["calls"], 20)
    for u in ("bilal", "ayesha", "hamza"): state(u, "offline")

AG = {"bilal": "101", "ayesha": "102", "hamza": "103"}

def setup():
    exts = {e["number"]: e for e in api("admin", "GET", "/r/extensions")["rows"]}
    for u, n in AG.items():
      if exts[n]["kind"] != "sip": api("admin", "PATCH", f"/r/extensions/{exts[n]['id']}", {"kind": "sip", "secret": PHONE_PW})
    if not all(agent(u)["registered"] for u in AG): subprocess.run([ROOT + "/tests/world/up.sh", PHONE_PW], check=True, stdout=subprocess.DEVNULL)
    wait("the desk phones to register", lambda: all(agent(u)["registered"] for u in AG), 30)
    sql("""UPDATE schedules SET weekly='{"1":[["00:00","24:00"]],"2":[["00:00","24:00"]],"3":[["00:00","24:00"]],"4":[["00:00","24:00"]],"5":[["00:00","24:00"]],"6":[["00:00","24:00"]],"7":[["00:00","24:00"]]}' WHERE company_id=1""")
    quiet()

def t_direct():
    "A call to a direct number rings that person, is recorded, and ends with CEL and CDR rows in the database"
    a = last_id(); call_in("922135550102", "stay", "923005551003")
    n = new_call(a); v = status(n, "talking")
    assert v["name"], "the caller was not matched with the CRM"
    time.sleep(3); act("bilal", n, "hangup"); r = ended(n)
    assert r["result"] == "answered" and r["talk_seconds"] >= 2 and r["hangup_by"] == "agent", r
    assert r["contact_id"], r
    rec = wait("a recording", lambda: sql(f"SELECT id||'|'||seconds FROM recordings WHERE call_id={n}"))
    rid, secs = rec.split("|"); assert int(secs) >= 2, rec
    audio = api("admin", "GET", f"/recordings/{rid}/audio"); assert audio[:4] == b"RIFF" and len(audio) > 20000, len(audio)
    d = api("admin", "GET", f"/calls/{n}"); kinds = {c["eventtype"] for c in d["cel"]}
    assert {"CHAN_START", "ANSWER", "BRIDGE_ENTER", "HANGUP"} <= kinds, kinds
    wait("a CDR row", lambda: sql(f"SELECT 1 FROM cdr WHERE linkedid='{r['linkedid']}' LIMIT 1"))

def t_queue():
    "IVR menu, press 1, wait in the queue, longest idle agent answers, wrap-up, outcome"
    state("ayesha", "offline"); state("bilal", "offline"); a = last_id()
    call_in("922135550100", "press1", "923005559901"); n = new_call(a)
    status(n, "queued", 40)
    f = api("admin", "GET", "/floor"); q = next(q for q in f["queues"] if q["name"] == "Sales"); assert len(q["waiting"]) == 1, q
    state("bilal", "available"); v = status(n, "talking"); assert v["user_id"] == agent("bilal")["user_id"], v
    assert agent("bilal")["state"] == "on_call"
    act("bilal", n, "hangup"); r = ended(n); assert r["result"] == "answered" and r["queue_id"], r
    assert agent("bilal")["state"] == "wrapup", agent("bilal")
    disp = {d["name"]: d["id"] for d in api("bilal", "GET", "/desk")["dispositions"]}
    api("bilal", "POST", f"/calls/{n}/wrapup", {"disposition_id": disp["Sale made"], "notes": "Bought a sofa", "done": True})
    assert agent("bilal")["state"] == "available"
    assert call_row(n)["disposition_id"] == disp["Sale made"]
    assert "step" in events(n), events(n)
    assert sql("SELECT count(*) FROM contacts WHERE phone_norm='923005559901'") == "1", "the flow should have made a contact"

def t_abandon():
    "A caller who hangs up while waiting counts as abandoned"
    quiet(); a = last_id(); call_in("922135550101", "short", "923005551004"); n = new_call(a); r = ended(n, 30); assert r["result"] == "abandoned", r

def t_transfer():
    "Hold and resume, blind transfer to a colleague, warm transfer, conference, park and pick up"
    quiet(); a = last_id(); call_in("922135550102", "stay", "923005551005"); n = new_call(a); status(n, "talking")
    act("bilal", n, "hold"); status(n, "held"); time.sleep(1.2); act("bilal", n, "resume"); status(n, "talking")
    act("bilal", n, "transfer", type="extension", id=int(sql("SELECT id FROM extensions WHERE number='102' AND company_id=1")))
    u2 = agent("ayesha")["user_id"]; wait("ayesha to have the call", lambda: (v := view(n)) and v["user_id"] == u2 and v["status"] == "talking")
    wait("bilal to be free", lambda: agent("bilal")["call_id"] == 0)
    act("ayesha", n, "consult", type="extension", id=int(sql("SELECT id FROM extensions WHERE number='103' AND company_id=1")))
    wait("the consultation", lambda: "consult" in json.dumps(view(n)) and agent("hamza")["state"] == "on_call")
    wait("hamza to answer", lambda: api("ayesha", "POST", f"/calls/{n}/act", {"op": "conference", "dest": {}}, ok=False)[0] == 200, 10); time.sleep(1.5)
    assert biggest_bridge() == 4, pbx("bridge show all")
    act("ayesha", n, "consult_done"); u3 = agent("hamza")["user_id"]
    wait("hamza to have the call", lambda: (v := view(n)) and v["user_id"] == u3 and v["status"] == "talking")
    act("hamza", n, "park"); v = status(n, "parked"); assert 700 <= int(v["slot"]) <= 799, v
    act("bilal", n, "pickup"); u1 = agent("bilal")["user_id"]; wait("bilal to have the call", lambda: (v := view(n)) and v["user_id"] == u1 and v["status"] == "talking")
    act("bilal", n, "hangup"); r = ended(n); assert r["hold_seconds"] >= 1, r

def t_monitor():
    "A supervisor listens, whispers and barges in"
    quiet(); a = last_id(); call_in("922135550102", "stay", "923005551006"); n = new_call(a); status(n, "talking")
    api("bilal", "POST", f"/calls/{n}/monitor", {"mode": "listen"}, ok=False)
    # Hamza gets supervisor rights for this test
    sup, agt = sql("SELECT id FROM roles WHERE company_id=1 AND name='Supervisor'"), sql("SELECT id FROM roles WHERE company_id=1 AND name='Agent'")
    hid = agent("hamza")["user_id"]
    assert api("hamza", "POST", f"/calls/{n}/monitor", {"mode": "listen"}, ok=False)[0] == 403, "an agent must not listen to others"
    api("admin", "PATCH", f"/r/users/{hid}", {"role_id": int(sup)})
    try:
        api("hamza", "POST", f"/calls/{n}/monitor", {"mode": "listen"}); wait("the snoop channel", lambda: "Snoop/" in pbx("core show channels"))
        for m in ("whisper", "barge"): api("hamza", "POST", f"/calls/{n}/monitor", {"mode": m}); time.sleep(1.5)
        assert biggest_bridge() == 4, pbx("bridge show all")
        api("hamza", "POST", f"/calls/{n}/monitor", {"mode": ""}); wait("monitoring to stop", lambda: "Snoop/" not in pbx("core show channels") and agent("hamza")["state"] != "on_call")
        assert view(n)["status"] == "talking", "the customer's call must go on"
    finally: api("admin", "PATCH", f"/r/users/{hid}", {"role_id": int(agt)})
    act("bilal", n, "hangup"); ended(n)

def t_outbound():
    "Click to call through the outbound route, busy and no-answer results"
    quiet(); a = last_id(); api("bilal", "POST", "/desk/dial", {"number": "923005551047"}); n = new_call(a); status(n, "talking"); act("bilal", n, "hangup"); assert ended(n)["result"] == "answered"
    a = last_id(); api("bilal", "POST", "/desk/dial", {"number": "923005551041"}); assert ended(new_call(a))["result"] == "busy"

def t_internal():
    "One extension calls another"
    quiet(); a = last_id(); world("channel originate PJSIP/102@e101 extension stay@phone"); n = new_call(a); v = status(n, "talking"); assert v["direction"] == "internal", v
    world("channel request hangup all"); ended(n)

def t_voicemail():
    "Outside opening hours or by choice: leave a message, the person sees it"
    quiet(); a = last_id(); call_in("922135550100", "vmail", "923005551007"); n = new_call(a); ended(n, 60)
    r = wait("the voicemail", lambda: sql(f"SELECT seconds FROM recordings WHERE call_id={n} AND kind='voicemail'")); assert int(r) >= 1, r
    assert any(v["call_id"] == n for v in api("bilal", "GET", "/desk/voicemails")), "Bilal does not see it"

def t_callback():
    "A caller asks for a call back while waiting; the queue calls them when an agent is free"
    quiet(); q = int(sql("SELECT id FROM queues WHERE company_id=1 AND name='Sales'"))
    api("admin", "PATCH", f"/r/queues/{q}", {"announce_seconds": 15}); a = last_id()
    call_in("922135550101", "cbme", "923005551047"); n = new_call(a); r = ended(n, 60); assert r["result"] == "callback", r
    a = last_id(); state("ayesha", "offline"); state("bilal", "available"); m = new_call(a, "direction='outbound'", 40); status(m, "talking", 30); act("bilal", m, "hangup"); ended(m)
    wait("the callback to be done", lambda: sql("SELECT status FROM callbacks ORDER BY id DESC LIMIT 1") == "done")

def order(phone, k, i):
    c, b = http_("POST", "/v1/orders", {"id": i, "number": i, "customer_name": "Test Person", "phone": phone, "amount": 4500, "currency": "PKR", "items": [{"name": "Lamp", "qty": 2}], "callback_url": "http://127.0.0.1:9109/cb"}, {"Authorization": "Bearer " + k}); assert c == 200, b
    return json.loads(b)

def t_orders():
    "Orders from the API and a signed Shopify webhook: confirm, cancel, talk to the queue, busy; signed callbacks"
    quiet(); got = []
    class H(http.server.BaseHTTPRequestHandler):
        def do_POST(self): got.append((self.headers["X-Switchyard-Signature"], self.rfile.read(int(self.headers["Content-Length"])))); self.send_response(200); self.end_headers()
        def log_message(self, *a): pass
    srv = http.server.ThreadingHTTPServer(("127.0.0.1", 9109), H); threading.Thread(target=srv.serve_forever, daemon=True).start()
    try:
        k = api("admin", "POST", "/r/api_keys", {"name": "live test", "scopes": ["orders"]})["key"]; x = str(int(time.time()))
        assert http_("POST", "/v1/orders", {}, {"Authorization": "Bearer sy_wrong"})[0] == 401
        assert http_("GET", "/v1/contacts", None, {"Authorization": "Bearer " + k})[0] == 403, "the scope must be checked"
        ids = {"43": "confirmed", "44": "cancelled"}
        for d in ids: order("0300 55510" + d, k, x + d)
        assert order("0300 5551043", k, x + "43")["created"] is False, "the same order twice"
        for d, want in ids.items(): wait(f"order {d} {want}", lambda: sql(f"SELECT status FROM orders WHERE external_id='{x+d}'") == want, 60)
        wait("two signed callbacks", lambda: len(got) >= 2)
        sec = api("admin", "GET", "/integrations/callback-secret")["secret"]
        for sig, b in got: t = sig.split(",")[0][2:]; assert sig.endswith(hmac.new(sec.encode(), t.encode() + b"." + b, hashlib.sha256).hexdigest()), "signature"
        state("bilal", "available"); a = last_id(); o = order("03005551045", k, x + "45"); n = new_call(a, "source='order'"); status(n, "talking", 60)
        assert sql(f"SELECT status FROM orders WHERE external_id='{x}45'") == "agent"; act("bilal", n, "hangup"); ended(n); state("bilal", "offline")
        pub = sql("SELECT public_id FROM stores WHERE id=1"); body = json.dumps({"id": int(x), "name": "#2001", "total_price": "9900.00", "currency": "PKR", "payment_gateway_names": ["Cash on Delivery (COD)"], "shipping_address": {"name": "Shop Person", "phone": "+92 300 5551044", "address1": "1 Road", "city": "Lahore"}, "line_items": [{"title": "Chair", "quantity": 1, "price": "9900.00"}]}).encode()
        sig = base64.b64encode(hmac.new(b"demo-shop-secret-for-development", body, hashlib.sha256).digest()).decode()
        assert http_("POST", "/hooks/store/" + pub, body, {"X-Shopify-Hmac-Sha256": "bad", "X-Shopify-Topic": "orders/create"})[0] == 401
        assert http_("POST", "/hooks/store/" + pub, body, {"X-Shopify-Hmac-Sha256": sig, "X-Shopify-Topic": "orders/create"})[0] == 200
        wait("the Shopify order to be cancelled by the customer", lambda: sql(f"SELECT status FROM orders WHERE external_id='{x}' AND store_id=1") == "cancelled", 60)
    finally: srv.shutdown(); srv.server_close()

def campaign(name, mode, phones, **kw):
    q = int(sql("SELECT id FROM queues WHERE company_id=1 AND name='Sales'"))
    c = api("admin", "POST", "/r/campaigns", {"name": name, "mode": mode, "queue_id": q, "window_start": "00:00", "window_end": "23:59", "days": [1, 2, 3, 4, 5, 6, 7], "timezone": "Asia/Karachi", "ring_seconds": 10, "retry_minutes": 1, **kw})["id"]
    r = api("admin", "POST", f"/campaigns/{c}/import", {"csv": "Name,Mobile\n" + "\n".join(f"P{i},{p}" for i, p in enumerate(phones)), "map": {"name": "Name", "phone": "Mobile"}}); assert r["added"] == len(phones), r
    return c

def t_dialer():
    "Progressive campaign: one call at a time for one agent, busy is retried, results are stored; then preview and broadcast"
    quiet(); c = campaign("live progressive", "progressive", ["03005552047", "03005552041", "03005553047"]); state("bilal", "available"); api("admin", "POST", f"/campaigns/{c}/act/start"); done = 0
    q = int(sql("SELECT id FROM queues WHERE company_id=1 AND name='Sales'")); api("admin", "PATCH", f"/r/queues/{q}", {"wrapup_seconds": 2})
    try:
        for _ in range(2):
            n = int(wait("a campaign call with the agent", lambda: next((str(v["id"]) for v in api("admin", "GET", "/floor")["calls"] if v["status"] == "talking" and sql(f"SELECT campaign_id FROM calls WHERE id={v['id']}") == str(c)), None), 50))
            assert len([1 for v in api("admin", "GET", "/floor")["calls"]]) == 1, "progressive must not dial more calls than free agents"
            time.sleep(1); act("bilal", n, "hangup"); ended(n)
        s = lambda: sql(f"SELECT string_agg(phone||'='||result,',' ORDER BY phone) FROM campaign_contacts WHERE campaign_id={c}")
        wait("the results", lambda: s() == "923005552041=busy,923005552047=answered,923005553047=answered", 30)
    finally: api("admin", "POST", f"/campaigns/{c}/act/pause"); api("admin", "PATCH", f"/r/queues/{q}", {"wrapup_seconds": 15})
    p = campaign("live preview", "preview", ["03005554047"]); api("admin", "POST", f"/campaigns/{p}/act/start"); e = api("bilal", "POST", f"/desk/preview/{p}"); assert e["phone"] == "923005554047", e
    api("bilal", "DELETE", f"/desk/preview/{e['id']}"); api("admin", "POST", f"/campaigns/{p}/act/pause")
    state("bilal", "offline"); fl = int(sql("SELECT id FROM flows WHERE company_id=1 AND name='Sale announcement'"))
    b = campaign("live broadcast", "broadcast", ["03005555044"], flow_id=fl); api("admin", "POST", f"/campaigns/{b}/act/start")
    wait("the broadcast", lambda: sql(f"SELECT result FROM campaign_contacts WHERE campaign_id={b}") == "answered", 60); api("admin", "POST", f"/campaigns/{b}/act/pause")
    assert "no-promo" in sql("SELECT string_agg(array_to_string(tags,','),',') FROM contacts WHERE phone_norm='923005555044'") or sql("SELECT count(*) FROM contacts WHERE phone_norm='923005555044'") == "0"

def t_machine():
    "Answering machine detection ends the call"
    quiet(); state("bilal", "available"); c = campaign("live amd", "progressive", ["03005556046"], amd=True); api("admin", "POST", f"/campaigns/{c}/act/start")
    try: wait("machine", lambda: sql(f"SELECT result FROM campaign_contacts WHERE campaign_id={c}") == "machine", 50)
    finally: api("admin", "POST", f"/campaigns/{c}/act/pause"); state("bilal", "offline")

def t_survey():
    "The agent hangs up, is free again at once, and the caller answers a survey"
    quiet(); q = int(sql("SELECT id FROM queues WHERE company_id=1 AND name='Sales'")); state("bilal", "available")
    node = lambda i, t, **d: {"id": i, "type": t, "x": 0, "y": 0, "data": d}; edge = lambda a, p, b: {"from": a, "port": p, "to": b}
    fl = api("admin", "POST", "/r/flows", {"name": "live survey", "draft": {"nodes": [node("s", "start"), node("q", "queue", queue_id=q), node("i", "input", text="How was the call? Press one to five.", var="rating", max_digits=1, seconds=15), node("t", "tag", tag="surveyed"), node("h", "hangup")], "edges": [edge("s", "next", "q"), edge("q", "after", "i"), edge("i", "ok", "t"), edge("t", "next", "h")]}})["id"]
    r = api("admin", "POST", f"/flows/{fl}/publish"); assert not r.get("problems"), r
    num = next(n for n in api("admin", "GET", "/r/numbers")["rows"] if n["number"] == "922135550101")
    try:
        api("admin", "PATCH", f"/r/numbers/{num['id']}", {"dest_type": "flow", "dest_id": fl}); before = last_id(); call_in("922135550101", "press4", "923005551006"); n = new_call(before)
        status(n, "talking"); time.sleep(.7); act("bilal", n, "hangup")
        wait("the agent to be done while the caller stays", lambda: (d := api("bilal", "GET", "/desk"))["call"] is None and d["agent"]["state"] == "wrapup" and view(n), 5)
        r = ended(n); v = json.loads(sql(f"SELECT variables FROM calls WHERE id={n}")); assert v.get("rating") == "4", v
        assert sql(f"SELECT result||hangup_by FROM calls WHERE id={n}") == "answeredagent"
    finally: api("admin", "PATCH", f"/r/numbers/{num['id']}", {"dest_type": num["dest_type"], "dest_id": num["dest_id"]}); state("bilal", "offline"); api("admin", "DELETE", f"/r/flows/{fl}")

def t_drop():
    "A machine gets a recorded message; the caller ID is the company number closest to the customer; busy waits as long as its own rule says"
    quiet(); state("bilal", "available"); a = int(sql("SELECT id FROM audio_files WHERE company_id=1 ORDER BY id LIMIT 1") or 0) or api("admin", "POST", "/audio/tts", {"name": "live drop", "text": "Please call us back."})["id"]
    c = campaign("live drop", "progressive", ["03005556146", "03005556141"], amd=True, machine_audio_id=a, local_presence=True, recycle={"busy": 45}); api("admin", "POST", f"/campaigns/{c}/act/start")
    get = lambda f, p: sql(f"SELECT {f} FROM campaign_contacts WHERE campaign_id={c} AND phone='{p}'")
    try:
        wait("both results", lambda: get("result", "923005556146") == "machine" and get("result", "923005556141") == "busy", 55)
        assert "voicemail_drop" in events(get("last_call_id", "923005556146")), events(get("last_call_id", "923005556146"))
        m = float(get("extract(epoch FROM next_attempt_at-now())/60", "923005556141")); assert 43 < m <= 45, m
        num = sql("SELECT number FROM numbers WHERE company_id=1 ORDER BY id LIMIT 1"); f = sql(f"SELECT from_number FROM calls WHERE id={get('last_call_id', '923005556146')}"); assert f == num, (f, num)
    finally: api("admin", "POST", f"/campaigns/{c}/act/pause"); state("bilal", "offline")

def t_power():
    "Power campaign: dials ahead of the agents, connects those who answer, and tells the rest that nobody is free"
    quiet(); state("bilal", "available"); state("ayesha", "offline"); q = int(sql("SELECT id FROM queues WHERE company_id=1 AND name='Sales'"))
    c = campaign("live power", "power", ["03005557047", "03005557147", "03005557247"], dial_ratio=3, agent_wait_seconds=3); api("admin", "POST", f"/campaigns/{c}/act/start")
    try:
        got = wait("three calls for one agent", lambda: int(sql(f"SELECT count(*) FROM calls WHERE campaign_id={c}")) == 3, 15)
        n = int(wait("one with the agent", lambda: next((str(v["id"]) for v in api("admin", "GET", "/floor")["calls"] if v["status"] == "talking"), None), 20))
        wait("the others to be told", lambda: int(sql(f"SELECT count(*) FROM calls WHERE campaign_id={c} AND result='abandoned'")) == 2, 40); assert view(n), "the first conversation goes on"; act("bilal", n, "hangup"); ended(n)
    finally: api("admin", "POST", f"/campaigns/{c}/act/pause"); state("bilal", "offline")

if __name__ == "__main__":
    names = sys.argv[1:] or [k[2:] for k in globals() if k.startswith("t_")]
    setup(); bad = 0
    for n in names:
        f = globals()["t_" + n]; t = time.time()
        try: f(); print(f"PASS {n:10} {time.time()-t:5.1f}s  {f.__doc__}", flush=True)
        except Exception as e: bad += 1; print(f"FAIL {n:10} {type(e).__name__}: {str(e)[:900]}", flush=True)
    quiet()
    for e in api("admin", "GET", "/r/extensions")["rows"]: # the browser softphone gets its extensions back
        if e["number"] in AG.values(): api("admin", "PATCH", f"/r/extensions/{e['id']}", {"kind": "webrtc"})
    sys.exit(bad > 0)
