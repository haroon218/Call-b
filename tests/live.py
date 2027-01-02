#!/usr/bin/env python3
"""Live tests: real SIP calls through Asterisk, driven by the public API. Needs scripts/dev-up.sh --seed and scripts/serve.sh.
Run all: tests/live.py    Run some: tests/live.py queue transfer"""
import base64, hashlib, hmac, http.server, json, os, subprocess, sys, threading, time, urllib.request, urllib.error, urllib.parse
ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
ENV = dict(l.strip().split("=", 1) for l in open(os.environ.get("SY_ENV") or ROOT + "/run/dev.env") if "=" in l)
BASE = "http://127.0.0.1" + ENV.get("ADDR", ":8080").strip("\"")
PORT = int(BASE.rsplit(":", 1)[1])
_u = urllib.parse.urlsplit(ENV["DB_SYS_URL"])
PG = {"PGHOST": _u.hostname, "PGPORT": str(_u.port), "PGUSER": _u.username, "PGPASSWORD": _u.password, "PGDATABASE": _u.path[1:]}
PHONE_PW = "live-test-phone-password"
tokens = {}

class ApiError(Exception): pass

def http_(method, url, data=None, headers=None):
    b = data if isinstance(data, (bytes, type(None))) else json.dumps(data).encode()
    r = urllib.request.Request(BASE + url, b, headers or {}, method=method)
    try:
        with urllib.request.urlopen(r, timeout=30) as f: return f.status, f.read()
    except urllib.error.HTTPError as e: return e.code, e.read()

def api(user, method, path, data=None, ok=True, company=0):
    if path == "/platform/companies" and data and "admin_email" in data: data = {"admin_password": "Start-here-4821", **data}  # with a mail server on, the password would go out by email
    if user not in tokens or time.time() - tokens[user][1] > 400:
        c, b = http_("POST", "/api/auth/login", {"email": user if "@" in user else user + ("@switchyard.test" if user == "super" else "@northwind.test"), "password": ENV["SEED_PASSWORD"]})
        tokens[user] = (json.loads(b)["access"], time.time())
    c, b = http_(method, "/api" + path, data, {"Authorization": "Bearer " + tokens[user][0], **({"X-Company": str(company)} if company else {})})
    if ok and c != 200: raise ApiError(f"{method} {path}: {c} {b.decode()[:300]}")
    try: return json.loads(b) if ok else (c, json.loads(b))
    except ValueError: return b

def sql(q):
    long = len(q) > 100000 # too long for a command line
    r = subprocess.run(["psql", "-At", *(["-v", "ON_ERROR_STOP=1"] if long else ["-c", q])], input=q if long else None, capture_output=True, text=True, env={**os.environ, **PG})
    if r.returncode: raise RuntimeError("database: " + r.stderr.strip()[:900]) # never the address, it holds the password
    return r.stdout.strip()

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
    pbx("pjsip qualify t1"); wait("the trunk to be reachable", lambda: any("t1/" in l and "Avail" in l for l in pbx("pjsip show contacts").splitlines()), 30)
    sql("""UPDATE schedules SET weekly='{"1":[["00:00","24:00"]],"2":[["00:00","24:00"]],"3":[["00:00","24:00"]],"4":[["00:00","24:00"]],"5":[["00:00","24:00"]],"6":[["00:00","24:00"]],"7":[["00:00","24:00"]]}',holidays='[]' WHERE company_id=1""") # open on every date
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
    ears = lambda: pbx("core show channels concise").count("Snoop/"); own = ears() # the recording listens as well
    try:
        api("hamza", "POST", f"/calls/{n}/monitor", {"mode": "listen"}); wait("the snoop channel", lambda: ears() > own)
        for m in ("whisper", "barge"): api("hamza", "POST", f"/calls/{n}/monitor", {"mode": m}); time.sleep(1.5)
        assert biggest_bridge() == 4, pbx("bridge show all")
        api("hamza", "POST", f"/calls/{n}/monitor", {"mode": ""}); wait("monitoring to stop", lambda: ears() == own and agent("hamza")["state"] != "on_call")
        assert view(n)["status"] == "talking", "the customer's call must go on"
    finally: api("admin", "PATCH", f"/r/users/{hid}", {"role_id": int(agt)})
    act("bilal", n, "hangup"); ended(n)

def t_outbound():
    "Click to call through the outbound route: answered and busy"
    quiet(); a = last_id(); api("bilal", "POST", "/desk/dial", {"number": "923005551047"}); n = new_call(a); status(n, "talking"); act("bilal", n, "hangup"); assert ended(n)["result"] == "answered"
    a = last_id(); api("bilal", "POST", "/desk/dial", {"number": "923005551041"}); assert ended(new_call(a))["result"] == "busy"

def t_noanswer():
    "Nobody picks up at the other end: the call ends by itself as no answer"
    quiet(); a = last_id(); api("bilal", "POST", "/desk/dial", {"number": "923005551042"}); r = ended(new_call(a), 70); assert r["result"] == "no_answer", r

def t_internal():
    "One extension calls another"
    quiet(); a = last_id(); world("channel originate PJSIP/102@e101 extension stay@phone"); n = new_call(a); v = status(n, "talking"); assert v["direction"] == "internal", v
    world("channel request hangup all"); ended(n)

def t_voicemail():
    "Outside opening hours or by choice: leave a message, the person sees it"
    quiet(); a = last_id(); call_in("922135550100", "vmail", "923005551007"); n = new_call(a); ended(n, 60)
    r = wait("the voicemail", lambda: sql(f"SELECT seconds FROM recordings WHERE call_id={n} AND kind='voicemail'")); assert int(r) >= 1, r
    assert any(v["call_id"] == n for v in api("bilal", "GET", "/desk/voicemails")["rows"]), "Bilal does not see it"

def t_callback():
    "A caller asks for a call back while waiting; the queue calls them when an agent is free"
    quiet(); q = int(sql("SELECT id FROM queues WHERE company_id=1 AND name='Sales'"))
    api("admin", "PATCH", f"/r/queues/{q}", {"announce_seconds": 15}); a = last_id()
    call_in("922135550101", "cbme", "923005551047"); n = new_call(a); r = ended(n, 60); assert r["result"] == "callback", r
    a = last_id(); state("ayesha", "offline"); state("bilal", "available"); m = new_call(a, "direction='outbound'", 40); status(m, "talking", 30); act("bilal", m, "hangup"); ended(m)
    wait("the callback to be done", lambda: sql("SELECT status FROM callbacks ORDER BY id DESC LIMIT 1") == "done")

def order(phone, k, i):
    sql("UPDATE robocall_templates SET window_start='00:00',window_end='23:59' WHERE company_id=1")  # the tests run at any time of the day
    sql(f"DELETE FROM orders WHERE company_id=1 AND customer_name IN ('Test Person','Shop Person') AND phone LIKE '%{phone.replace(' ', '')[-9:]}' AND external_id<>'{i}'")  # the orders of earlier runs would make the number a risk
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

def ext_of(u): return next(e for e in api("admin", "GET", "/r/extensions?size=200")["rows"] if e["number"] == AG[u])
PLAIN = {"dnd": False, "fwd_always": "", "fwd_busy": "", "fwd_no_answer": "", "fwd_offline": "", "also_ring": ""}
def forwarding(u, **kw): api("admin", "PATCH", f"/r/extensions/{ext_of(u)['id']}", {**PLAIN, **kw})
def inside_call(frm, to): a = last_id(); world(f"channel originate PJSIP/{to}@e{frm} extension stay@phone"); return new_call(a)

def t_forward():
    "Forwarding: always to a colleague, on do not disturb to a mobile, a circle of two people ends, and phone codes"
    quiet(); state("bilal", "available"); state("ayesha", "available")
    try:
        forwarding("bilal", fwd_always="102"); n = inside_call("103", "101"); status(n, "talking"); assert "forwarded" in events(n), events(n); assert agent("ayesha")["state"] == "on_call" and agent("bilal")["state"] == "available"
        world("channel request hangup all"); ended(n)
        forwarding("bilal", dnd=True, fwd_busy="923005551047"); n = inside_call("103", "101"); status(n, "talking"); assert "forwarded" in events(n); world("channel request hangup all"); ended(n)
        forwarding("bilal", fwd_always="102"); forwarding("ayesha", fwd_always="101"); n = inside_call("103", "101"); wait("the circle to end", lambda: "forward_loop" in (events(n) or ""), 15); world("channel request hangup all"); ended(n)
        forwarding("bilal"); forwarding("ayesha")
        x = lambda: ext_of("bilal"); world("channel originate PJSIP/*78@e101 extension stay@phone"); wait("*78", lambda: x()["dnd"]); time.sleep(3); world("channel originate PJSIP/*79@e101 extension stay@phone"); wait("*79", lambda: not x()["dnd"])
        time.sleep(3); world("channel originate PJSIP/*72102@e101 extension stay@phone"); wait("*72", lambda: x()["fwd_always"] == "102"); time.sleep(3); world("channel originate PJSIP/*73@e101 extension stay@phone"); wait("*73", lambda: x()["fwd_always"] == "")
        c, _ = api("bilal", "PUT", "/desk/forwarding", {"fwd_always": "101"}, ok=False); assert c == 400, "forwarding to itself"
    finally: world("channel request hangup all"); forwarding("bilal"); forwarding("ayesha")

def t_group():
    "Ring groups: all together, one after the other, nobody there goes on to a queue; and the mobile that rings along"
    quiet(); state("bilal", "available"); state("ayesha", "available"); num = next(n for n in api("admin", "GET", "/r/numbers")["rows"] if n["number"] == "922135550101")
    sql("DELETE FROM ring_groups WHERE name='live group'"); g = api("admin", "POST", "/r/ring_groups", {"name": "live group", "number": "690", "strategy": "all", "ring_seconds": 8})["id"]
    for i, u in enumerate(("bilal", "ayesha")): api("admin", "POST", "/r/ring_group_members", {"group_id": g, "extension_id": ext_of(u)["id"], "position": i + 1})
    try:
        api("admin", "PATCH", f"/r/numbers/{num['id']}", {"dest_type": "group", "dest_id": g})
        a = last_id(); call_in("922135550101", "stay", "923005551061"); n = new_call(a); status(n, "talking"); assert sorted([agent("bilal")["state"], agent("ayesha")["state"]]) == ["available", "on_call"]; api("admin", "POST", f"/calls/{n}/act", {"op": "hangup"}); ended(n)
        for u in ("bilal", "ayesha"): state(u, "available")
        api("admin", "PATCH", f"/r/ring_groups/{g}", {"strategy": "order"}); a = last_id(); call_in("922135550101", "stay", "923005551062"); n = new_call(a); status(n, "talking"); assert agent("bilal")["state"] == "on_call", "the first in the list rings first"; api("admin", "POST", f"/calls/{n}/act", {"op": "hangup"}); ended(n)
        q = int(sql("SELECT id FROM queues WHERE company_id=1 AND name='Sales'")); api("admin", "PATCH", f"/r/ring_groups/{g}", {"else_type": "queue", "else_id": q})
        for u in ("bilal", "ayesha"): forwarding(u, dnd=True); state(u, "offline")
        a = last_id(); call_in("922135550101", "stay", "923005551063"); n = new_call(a); status(n, "queued"); api("admin", "POST", f"/calls/{n}/act", {"op": "hangup"}); ended(n)
        assert any(m["phone"] == "923005551063" for m in api("admin", "GET", "/missed?range=today")["rows"]), "the missed call is not listed"
        api("admin", "PATCH", f"/r/ring_groups/{g}", {"else_type": "", "else_id": None}); forwarding("ayesha", dnd=True); forwarding("bilal", also_ring="923005551043") # this mobile presses 1
        world("pjsip send unregister r101"); wait("the phone to sign out", lambda: not agent("bilal")["registered"]); a = last_id(); call_in("922135550101", "stay", "923005551064"); n = new_call(a); status(n, "talking"); api("admin", "POST", f"/calls/{n}/act", {"op": "hangup"}); ended(n)
    finally:
        world("pjsip send register r101"); wait("the phone to be back", lambda: agent("bilal")["registered"], 15); api("admin", "PATCH", f"/r/numbers/{num['id']}", {"dest_type": num["dest_type"], "dest_id": num["dest_id"]}); api("admin", "DELETE", f"/r/ring_groups/{g}")
        for u in ("bilal", "ayesha"): forwarding(u)

def t_pickup():
    "A colleague takes a ringing call with *8, and a blocked caller never rings"
    quiet(); num = next(n for n in api("admin", "GET", "/r/numbers")["rows"] if n["number"] == "922135550101"); me = ext_of("bilal"); b = None
    try:
        # The test desk phones answer at once, so Bilal's calls ring on a mobile that never answers.
        forwarding("bilal", also_ring="923005551042"); api("admin", "PATCH", f"/r/extensions/{me['id']}", {"kind": "webrtc"})
        state("bilal", "available"); wait("Bilal's phone to be gone", lambda: not agent("bilal")["registered"], 30)
        api("admin", "PATCH", f"/r/numbers/{num['id']}", {"dest_type": "extension", "dest_id": me["id"]}); a = last_id(); call_in("922135550101", "stay", "923005551065"); n = new_call(a); wait("it to ring", lambda: agent("bilal")["state"] == "ringing"); time.sleep(1)
        world("channel originate PJSIP/*8101@e102 extension stay@phone"); v = status(n, "talking"); assert agent("ayesha")["state"] == "on_call", v; api("admin", "POST", f"/calls/{n}/act", {"op": "hangup"}); ended(n)
        b = api("admin", "POST", "/r/blocked_numbers", {"phone": "92300555106*", "action": "message"})["id"]; a = last_id(); call_in("922135550101", "stay", "923005551066"); r = ended(new_call(a)); assert r["result"] == "blocked", r; assert api("admin", "GET", f"/r/blocked_numbers/{b}")["hits"] == 1
    finally:
        api("admin", "PATCH", f"/r/numbers/{num['id']}", {"dest_type": num["dest_type"], "dest_id": num["dest_id"]}); forwarding("bilal"); b and api("admin", "DELETE", f"/r/blocked_numbers/{b}")
        api("admin", "PATCH", f"/r/extensions/{me['id']}", {"kind": "sip", "secret": PHONE_PW}); time.sleep(.5); world("pjsip send register r101"); wait("Bilal's phone to be back", lambda: agent("bilal")["registered"], 15)

def t_rooms():
    "A conference room: desk phones, an invited mobile, an invited colleague, mute, kick, lock, the code from outside, recording, end"
    quiet(); num = next(n for n in api("admin", "GET", "/r/numbers")["rows"] if n["number"] == "922135550101"); sql("DELETE FROM conference_rooms WHERE name='live room'")
    k = api("admin", "POST", "/r/conference_rooms", {"name": "live room", "number": "880", "pin": "4321", "record_calls": True})["id"]
    c, b = api("admin", "POST", "/r/extensions", {"name": "Twice", "number": "880"}, ok=False); assert c == 400 and "conference room" in json.dumps(b), b
    room = lambda: next(r for r in api("admin", "GET", "/floor")["rooms"] if r["id"] == k); do = lambda op, **kw: api("admin", "POST", f"/rooms/{k}/act", {"op": op, **kw}); names = lambda: sorted(p["name"] for p in room()["people"])
    try:
        api("admin", "PATCH", f"/r/numbers/{num['id']}", {"dest_type": "room", "dest_id": k}); first = last_id()
        inside_call("101", "880"); wait("Bilal alone", lambda: len(room()["people"]) == 1); assert agent("bilal")["state"] == "on_call"; inside_call("102", "880"); wait("two people in one bridge", lambda: len(room()["people"]) == 2 and biggest_bridge() >= 2)
        do("invite", dest={"type": "number", "number": "03005551247"}); do("invite", dest={"type": "extension", "number": "103"}); wait("the mobile and Hamza", lambda: len(room()["people"]) == 4, 25); assert biggest_bridge() >= 4, biggest_bridge()
        h = next(p for p in room()["people"] if p["name"].startswith("Hamza")); do("mute", call_id=h["call_id"]); assert next(p for p in room()["people"] if p["call_id"] == h["call_id"])["muted"]; do("unmute", call_id=h["call_id"])
        do("kick", call_id=h["call_id"]); assert ended(h["call_id"])["hangup_by"] == "supervisor"; wait("Hamza free again", lambda: agent("hamza")["state"] != "on_call"); assert len(room()["people"]) == 3
        a = last_id(); call_in("922135550101", "pin4321", "923005551081"); n = new_call(a); wait("the caller with the code", lambda: any(p["call_id"] == n for p in room()["people"]), 25)
        a = last_id(); call_in("922135550101", "pin9999", "923005551082"); m = new_call(a); do("lock"); time.sleep(8); assert all(p["call_id"] != m for p in room()["people"]), "a wrong code must not open the door"; api("admin", "POST", f"/calls/{m}/act", {"op": "hangup"}); ended(m)
        x = inside_call("103", "880"); ended(x, 20); assert "room_refused" in events(x), events(x); assert room()["recording"]
        api("admin", "POST", f"/calls/{n}/act", {"op": "transfer", "dest": {"type": "queue", "id": int(sql("SELECT id FROM queues WHERE company_id=1 AND name='Sales'"))}}); status(n, "queued"); api("admin", "POST", f"/calls/{n}/act", {"op": "hangup"})
        do("end"); wait("the room to be empty", lambda: not room()["people"]); wait("the recording", lambda: sql(f"SELECT count(*) FROM recordings r JOIN calls c ON c.id=r.call_id WHERE c.id>{first} AND r.seconds>3") == "1")
        assert "sy-room" not in pbx("bridge show all")
    finally:
        api("admin", "PATCH", f"/r/numbers/{num['id']}", {"dest_type": num["dest_type"], "dest_id": num["dest_id"]}); quiet(); api("admin", "DELETE", f"/r/conference_rooms/{k}")

def t_mycallback():
    "A person plans a callback for themselves, is reminded, and the call marks it done"
    quiet(); uid = int(sql("SELECT id FROM users WHERE email='bilal@northwind.test'")); c = api("bilal", "POST", "/r/callbacks", {"phone": "923005551047", "user_id": uid, "due_at": "2020-01-01T00:00:00Z", "note": "live"})["id"]
    wait("the reminder", lambda: sql(f"SELECT told_at IS NOT NULL FROM callbacks WHERE id={c}") == "t", 40); assert any(x["id"] == c for x in api("bilal", "GET", "/desk")["callbacks"])
    a = last_id(); api("bilal", "POST", "/desk/dial", {"number": "923005551047"}); n = new_call(a); status(n, "talking"); act("bilal", n, "hangup"); ended(n); wait("done", lambda: sql(f"SELECT status FROM callbacks WHERE id={c}") == "done", 5)

def t_billing():
    "Calls are charged in blocks, a call ends when the balance runs out, orders wait for a top-up and are called after it"
    quiet(); sup = "root"; cid = 1; uid = sql("SELECT id FROM users WHERE email='admin@northwind.test'"); keep = json.loads(sql("SELECT json_build_object('billing_on',billing_on,'billing_currency',billing_currency,'balance',balance,'credit_limit',credit_limit,'price_deck_id',price_deck_id,'order_deck_id',order_deck_id,'dialer_deck_id',dialer_deck_id,'own_trunk_deck_id',own_trunk_deck_id,'low_balance',low_balance) FROM companies WHERE id=1")); tr = sql("SELECT id||':'||coalesce(cost_deck_id::text,'') FROM trunks WHERE company_id=1 ORDER BY id LIMIT 1").split(":")
    price = int(sql("INSERT INTO rate_decks(name,kind,currency) VALUES('live price','price','PKR') RETURNING id").split()[0]); cost = int(sql("INSERT INTO rate_decks(name,kind,currency) VALUES('live cost','cost','USD') RETURNING id").split()[0])
    sql(f"INSERT INTO rates(deck_id,direction,prefix,destination,per_minute,connect_fee,first_block,next_block) VALUES({price},'out','92300','Mobile',6,1,30,30),({cost},'out','92','Pakistan',0.012,0,60,60)")
    setb = lambda x: sql(f"UPDATE companies SET billing_on=true,billing_currency='PKR',balance={x},credit_limit=0,low_balance=0,price_deck_id={price},order_deck_id=null,dialer_deck_id=null,own_trunk_deck_id={price} WHERE id=1")
    try:
        sql(f"UPDATE trunks SET cost_deck_id={cost} WHERE company_id=1"); setb(100); time.sleep(1)
        a = last_id(); api("bilal", "POST", "/desk/dial", {"number": "923005551047"}); n = new_call(a); status(n, "talking"); time.sleep(3); act("bilal", n, "hangup"); ended(n)
        ch = lambda: sql(f"SELECT status||' '||price::float8||' '||billed_seconds||' '||module FROM call_charges WHERE call_id={n}"); wait("the charge", lambda: ch().startswith("done"), 10); assert ch() == "done 4 30 calls", ch()
        assert float(sql("SELECT balance FROM companies WHERE id=1")) == 96; assert float(sql(f"SELECT cost::float8 FROM call_charges WHERE call_id={n}")) == 0.012, "one minute of the provider"
        setb(4.5); a = last_id(); api("bilal", "POST", "/desk/dial", {"number": "923005551199"}); n = new_call(a); status(n, "talking"); r = ended(n, 45); assert 25 <= r["talk_seconds"] <= 36, r; assert float(sql("SELECT balance FROM companies WHERE id=1")) >= -4, sql("SELECT balance FROM companies WHERE id=1")
        setb(0); a = last_id(); api("bilal", "POST", "/desk/dial", {"number": "923005551047"}, ok=False); time.sleep(2); m = sql(f"SELECT string_agg(coalesce(result,''),',') FROM calls WHERE id>{a}"); assert m in ("", "no_balance"), m
        k = api("admin", "POST", "/r/api_keys", {"name": "live billing", "scopes": ["orders"]})["key"]; x = "bill" + str(int(time.time())); order("03005551043", k, x)
        wait("the order to wait for money", lambda: sql(f"SELECT status||hold FROM orders WHERE external_id='{x}'") == "pendingbalance", 25)
        sql("UPDATE companies SET balance=50 WHERE id=1"); sql(f"UPDATE orders SET next_attempt_at=now() WHERE external_id='{x}'"); wait("the order to be called after the top-up", lambda: sql(f"SELECT status||hold FROM orders WHERE external_id='{x}'") == "confirmed", 60)
        assert sql("SELECT module FROM call_charges ORDER BY id DESC LIMIT 1") == "orders"
    finally:
        q = lambda v: "null" if v is None else f"'{v}'"; sql("UPDATE companies SET " + ",".join(f"{a}={q(b)}" for a, b in keep.items()) + " WHERE id=1"); sql(f"UPDATE trunks SET cost_deck_id={tr[1] or 'null'} WHERE company_id=1"); sql(f"DELETE FROM rate_decks WHERE id IN ({price},{cost})")

def t_control():
    "Queue control: serving order, priority of a waiting caller, one agent only, move with the time kept, sign-in per queue"
    quiet(); me = {u: agent(u)["user_id"] for u in AG}; num = next(n for n in api("admin", "GET", "/r/numbers")["rows"] if n["number"] == "922135550101")
    rows = api("admin", "GET", "/r/queues?size=50")["rows"]; q1 = next(q for q in rows if q["name"] == "Sales"); q2 = next(q for q in rows if q["id"] != q1["id"] and q["enabled"])
    was = sql(f"SELECT coalesce(json_agg(m),'[]') FROM queue_members m WHERE company_id=1")
    line = lambda q: [w["call_id"] for w in next(x for x in api("bilal", "GET", "/floor")["queues"] if x["id"] == q["id"])["waiting"]]
    do = lambda n, op, **k: api("bilal", "POST", f"/queue/calls/{n}", {"op": op, **k})
    cells = lambda *c: api("admin", "PUT", "/queue-agents", {"set": [dict(zip(("queue_id", "user_id", "level", "signed_in"), x)) for x in c]})
    try:
        cells(*[(q["id"], me[u], 1, True) for q in (q1, q2) for u in AG]); api("admin", "PATCH", f"/r/numbers/{num['id']}", {"dest_type": "queue", "dest_id": q1["id"]})
        ns = []
        for i in range(3): a = last_id(); call_in("922135550101", "stay", f"92300555107{i}"); ns.append(new_call(a)); status(ns[-1], "queued"); time.sleep(.3)
        x, y, z = ns; assert line(q1) == [x, y, z], line(q1)
        do(z, "first"); assert line(q1) == [z, x, y]; do(z, "down"); assert line(q1) == [x, z, y]; do(y, "priority", priority=50); assert line(q1) == [y, x, z], line(q1); do(y, "last"); assert line(q1) == [x, z, y]; do(y, "up"); assert line(q1) == [x, y, z]
        code, _ = api("ayesha", "POST", f"/queue/calls/{x}", {"op": "first"}, ok=False); assert code == 403, "an agent may not change the order"
        since = next(w for w in next(k for k in api("bilal", "GET", "/floor")["queues"] if k["id"] == q1["id"])["waiting"] if w["call_id"] == x)["since"]
        time.sleep(4.5) # moving also works while the caller hears their position
        act("bilal", x, "transfer", type="queue", id=q2["id"]); wait("the caller to be in the other queue", lambda: line(q2) == [x]); assert line(q1) == [y, z]
        assert next(w for w in next(k for k in api("bilal", "GET", "/floor")["queues"] if k["id"] == q2["id"])["waiting"])["since"] == since, "the waiting time started again"
        # Hamza is on a break, and still gets the caller meant for him. Everyone else is passed over.
        state("hamza", "break", "Tea"); do(z, "give", user_id=me["hamza"]); v = status(z, "talking"); assert v["user_id"] == me["hamza"], v; act("hamza", z, "hangup"); ended(z)
        # Ayesha signs out of the first queue: she is free, but only the second queue reaches her.
        api("ayesha", "PUT", "/desk/queues", {"queue_id": q1["id"], "signed_in": False}); assert q1["id"] not in agent("ayesha")["signed_in"] and q1["id"] in agent("ayesha")["queues"]
        state("ayesha", "available"); v = status(x, "talking"); assert v["user_id"] == me["ayesha"]; act("ayesha", x, "hangup"); ended(x); state("ayesha", "available"); time.sleep(3); assert line(q1) == [y], "a signed out agent was rung"
        if q1["number"]:
            world(f"channel originate PJSIP/*45{q1['number']}@e102 extension stay@phone"); v = status(y, "talking", 25); assert v["user_id"] == me["ayesha"]; act("ayesha", y, "hangup"); ended(y)
            state("ayesha", "available"); world(f"channel originate PJSIP/*46@e102 extension stay@phone"); wait("*46 to sign out everywhere", lambda: not agent("ayesha")["signed_in"] and agent("ayesha")["state"] == "offline")
        assert "queue_first" in events(z) and "queue_give" in events(z), events(z)
    finally:
        api("admin", "PATCH", f"/r/numbers/{num['id']}", {"dest_type": num["dest_type"], "dest_id": num["dest_id"]})
        ids = ",".join(str(m["id"]) for m in json.loads(was)) or "0"; sql(f"DELETE FROM queue_members WHERE company_id=1 AND id NOT IN ({ids}); UPDATE queue_members SET signed_in=true WHERE company_id=1"); api("admin", "PUT", "/queue-agents", {"set": [{"queue_id": m["queue_id"], "user_id": m["user_id"], "level": m["level"], "signed_in": m["signed_in"]} for m in json.loads(was)]})

SUPER = "super@switchyard.test"
def health(user=SUPER, fresh=True):
    if fresh: time.sleep(2.1)
    return api(user, "GET", ("/platform/health" if user == SUPER else "/telephony/health") + ("?fresh=1" if fresh else ""))
def finding(d, key): return next((c for c in d["health"]["checks"] if c["key"] == key), None)

def t_health():
    """Breaks things on purpose and looks whether the health page says so, and says when they work again."""
    call = lambda number, trunk=1, user=SUPER, path="/platform/health/call": api(user, "POST", path, {"trunk_id": trunk, "number": number})
    d = health(); assert finding(d, "ari")["level"] == "ok" and finding(d, "trunk:1")["level"] == "ok", d["health"]["checks"]
    t = d["health"]["trunks"][0]; assert t["state"] == "online" and t["rtt_ms"] > 0, t
    # test calls: answered, busy, nobody there
    ok = call("923001110047"); assert ok["ok"] and not ok["silent"] and ok["mos"] > 4 and ok["answer_ms"] > 0, ok
    busy = call("923001110041"); assert not busy["ok"] and busy["cause"] == 17 and "busy" in busy["text"], busy
    # the way a call takes
    way = api(SUPER, "POST", "/platform/health/route", {"company_id": 1, "number": "+92 300-1110047"})
    assert way["steps"] and way["steps"][0]["trunk"] == "Test carrier" and way["steps"][0]["send"], way
    # a call is measured on both sides
    n = last_id(); state("ayesha", "available"); api("ayesha", "POST", "/desk/dial", {"number": "923001110050"}); c = new_call(n); status(c, "talking"); time.sleep(8); act("ayesha", c, "hangup"); ended(c)
    q = json.loads(wait("the sound to be measured", lambda: sql(f"SELECT json_agg(q) FROM call_quality q WHERE call_id={c} HAVING count(*)=2")))
    assert {x["side"] for x in q} == {"agent", "outside"} and all(float(x["mos"]) > 3.6 and not x["silent"] for x in q), q
    # a carrier that refuses the password
    tid = api("admin", "POST", "/r/trunks", {"name": "Wrong password", "host": "127.0.0.2", "port": 5080, "mode": "register", "username": "nobody", "secret": "not-the-password-1", "max_channels": 5})["id"]
    try:
        f = wait("the refused sign-in to be found", lambda: (f := finding(health(), f"trunk:{tid}")) and f["level"] == "bad" and f, 30); assert "refuses" in f["title"] or "not signed in" in f["title"], f
        print("   ", f["title"], "|", f["text"])
        mine = health("admin"); assert finding(mine, f"trunk:{tid}")["admin"] == "" and not finding(mine, "db") and all(c["company_id"] in (0, 1) for c in mine["health"]["checks"]), mine["health"]
    finally: api("admin", "DELETE", f"/r/trunks/{tid}")
    assert not finding(health(), f"trunk:{tid}")
    # a line that no call knows about
    subprocess.run(["asterisk", "-C", ROOT + "/run/etc/asterisk.conf", "-rx", "channel originate PJSIP/923001110050@t1 application Wait 60"], capture_output=True)
    time.sleep(2); health(); f = finding(health(), "stray"); assert f["level"] == "warn", f
    assert api(SUPER, "POST", "/platform/health/end-lines", {})["ended"] == 1; assert finding(health(), "stray")["level"] == "ok"
    # a number that leads nowhere
    num = api("admin", "GET", "/r/numbers")["rows"][0]; sql(f"UPDATE numbers SET dest_type='' WHERE id={num['id']}")
    try: f = finding(health(), "nodest:1"); assert f["level"] == "bad" and num["number"] in f["text"], f
    finally: sql(f"UPDATE numbers SET dest_type='{num['dest_type']}' WHERE id={num['id']}")
    # the carrier goes away, and comes back
    world("core stop now"); time.sleep(1)
    f = wait("the dead carrier to be found", lambda: (f := finding(health(), "trunk:1")) and f["level"] == "bad" and f, 30); assert "cannot be reached" in f["title"], f
    dead = call("923001110047"); assert not dead["ok"], dead; print("   ", dead["text"])
    subprocess.run([ROOT + "/tests/world/up.sh", PHONE_PW], check=True, stdout=subprocess.DEVNULL)
    wait("the carrier to be fine again", lambda: finding(health(), "trunk:1")["level"] == "ok", 40)
    assert any(e["key"] == "trunk:1" and e["ended_at"] for e in health()["history"])
    # Asterisk itself stops
    pbx("core stop now"); time.sleep(1); f = finding(health(), "ari"); assert f["level"] == "bad", f; print("   ", f["title"], "|", f["text"][:120])
    assert finding(health("admin"), "ari")["level"] == "bad"
    subprocess.run(["asterisk", "-C", ROOT + "/run/etc/asterisk.conf"], env={**os.environ, "ODBCINI": ROOT + "/run/etc/odbc.ini"}, check=True)
    d = wait("Asterisk to be back", lambda: (x := health()) and finding(x, "ari")["level"] == "ok" and x, 40); assert finding(d, "restart")["level"] == "warn"
    subprocess.run([ROOT + "/tests/world/up.sh", PHONE_PW], check=True, stdout=subprocess.DEVNULL); wait("the desk phones to come back", lambda: all(agent(u)["registered"] for u in AG), 90)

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
    sql("DELETE FROM campaigns WHERE company_id=1 AND name LIKE 'live %'"); sql("DELETE FROM dial_lists WHERE company_id=1 AND name LIKE 'live % list'")
    sys.exit(bad > 0)
