"""Order confirmation with real calls: risk, paths, address, offers, one-time codes, the page of the buyer, paying now, parcels that come back.
Needs tests/world/up.sh, metamock :9100, aimock :9200, shopmock :9300, paymock :9400. Usage: python3 tests/orders.py [name ...]"""
import base64, hashlib, hmac, http.server, json, sys, threading, time, urllib.parse
from live import api, http_, sql, wait, quiet, setup, last_id, new_call, ended, view, state, status, ApiError
from phoneai import Caller, aim, speech, ai_ready, P, B, OKEY
from pay import page, gate, money, soon, HOME, RECIPE
from shops import shop
X = str(int(time.time())); seq = [int(X) % 90000]; got = []; KEY = ""; made = {}
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self): b = json.loads(self.rfile.read(int(self.headers["Content-Length"]))); got.append((self.path, b["data"], b["event"])); self.send_response(200); self.end_headers()
    def log_message(self, *a): pass
HOUSE = "House 12, Street 4, Gulberg"
def num(end): seq[0] += 1; return f"92301{seq[0] % 100000:05d}{end}"
def v1(method, path, data=None, want=200, key=None):
    c, b = http_(method, "/v1" + path, data, {"Authorization": "Bearer " + (key or KEY)}); assert c == want, (c, b); return json.loads(b)
def order(phone, amount=4500, **k):
    seq[0] += 1; i = f"T{X}-{seq[0]}"
    return v1("POST", "/orders", {"id": i, "number": i, "customer_name": "Test Buyer", "phone": phone, "amount": amount, "currency": "PKR", "items": [{"name": "Lamp", "qty": 1, "price": amount}], "address": HOUSE, "city": "Lahore", **k})["order"]
def row(i): return json.loads(sql(f"SELECT row_to_json(o) FROM orders o WHERE id={i}"))
def why(i): return [w["name"] for w in row(i)["risk_why"]]
CASES = None
def setting(**k): return api("admin", "PUT", "/order-setup", k)
def make(res, **k): i = api("admin", "POST", "/r/" + res, k)["id"]; made.setdefault(res, []).append(i); return i
def path(name, conds=(), act="call", **k): return make("order_paths", name="T " + name, conds=list(conds), act=act, position=-10, **k)
def is_(f, v): return {"f": f, "o": "is", "v": v}
def refused(field, *a):
    c, b = api("admin", *a, ok=False); assert c in (400, 409) and b["error"].get("field", "") == field, (c, b)
def drop(res):
    for i in made.pop(res, []): api("admin", "DELETE", f"/r/{res}/{i}")
def web(link, **form): return page(f"{HOME}/o/{link}", form or None)
def press(n, k): Caller.keys(n, k)
def talk(after):
    """Our test buyer picks up and waits for what the test tells them."""
    old = Caller.__new__(Caller); from live import world
    old.old = made.pop("chan", set()); old.id = new_call(after, "direction='outbound'", 60); old.find(); return old
def fresh(): from live import world; made["chan"] = {l.split("!")[0] for l in world("core show channels concise").splitlines()}; return last_id()
def steps(n): return sql(f"SELECT coalesce(string_agg(detail->>'status',' ' ORDER BY id),'') FROM call_events WHERE call_id={n} AND type='order'")
def heard(n, node): wait(f"step {node} of call {n}", lambda: node in sql(f"SELECT coalesce(string_agg(detail::text,' '),'') FROM call_events WHERE call_id={n}"), 40)

def t_risk():
    "The history of the phone number, the address and double orders give the risk, and a person can see why"
    path("wait", [], "review"); night = sql("SELECT id FROM risk_signs WHERE company_id=1 AND name='Ordered at night'"); sql(f"UPDATE risk_signs SET active=true WHERE id={night}")
    late = sql("SELECT extract(hour FROM now() AT TIME ZONE timezone)::int FROM companies WHERE id=1"); assert ("Ordered at night" in why(order(num("44"))["id"])) == (int(late) < 4), late
    api("admin", "PATCH", f"/r/risk_signs/{night}", {"active": False}); made["night"] = night  # the points below are the same at any time of the day
    p = num("44"); a = order(p)
    assert a["risk"] == 10 and why(a["id"]) == ["First order"] and row(a["id"])["status"] == "review", (a, why(a["id"]))
    b = order(p); assert "The same order twice" in why(b["id"]) and row(b["id"])["twin_id"] == a["id"], why(b["id"])
    # what became of the parcels
    for o, s in ((a, "returned"), (b, "refused")): assert v1("POST", f"/orders/{o['external_id']}/delivery", {"state": s})["changed"], s
    assert v1("POST", f"/orders/{a['external_id']}/delivery", {"state": "rto"})["changed"] is False, "twice the same"
    c = order(p, 900, address="near the school"); w = why(c["id"]); assert c["risk"] == 100 and {"Refused a parcel before", "Refused two parcels or more", "Address is not complete"} <= set(w), (c["risk"], w)
    assert sorted(c["address_lacks"]) == ["number", "words"] and not c["address_ok"], c
    h = v1("GET", "/buyers/" + p)["buyer"]; assert h["returned"] == 2 and h["orders"] == 3 and not h["blocked"], h
    # good buyers get points off
    q = num("44")
    for i in range(3): o = order(q, 100 + i); v1("POST", f"/orders/{o['external_id']}/delivery", {"state": "delivered"})
    o = order(q, 999); assert o["risk"] == 0 and "Two parcels or more delivered" in why(o["id"]), why(o["id"])
    v1("POST", f"/orders/{o['external_id']}/delivery", {"state": "lost"}, 400); v1("POST", "/orders/nothing/delivery", {"state": "sent"}, 404)
    # an own sign, with every kind of condition
    s = make("risk_signs", name="T dear lamp", conds=[{"f": "products", "o": "has", "v": "lamp"}, {"f": "amount", "o": "gt", "v": 50000}, {"f": "city", "o": "in", "v": ["lahore"]}], points=44)
    assert order(num("44"), 60000)["risk"] == 54 and order(num("44"), 60000, city="Karachi")["risk"] == 10; api("admin", "PATCH", f"/r/risk_signs/{s}", {"active": False}); assert order(num("44"), 60000)["risk"] == 10
    refused("points", "POST", "/r/risk_signs", {"name": "x", "points": 400}); c, _ = api("admin", "POST", "/r/risk_signs", {"name": "x", "conds": [{"f": "nothing", "o": "is", "v": 1}]}, ok=False); assert c == 400
    evil = [{"f": "city", "o": "is", "v": "x' OR 1=1 --"}]; api("admin", "PATCH", f"/r/risk_signs/{s}", {"active": True, "conds": evil}); assert order(num("44"))["risk"] == 10
    r = sql("SELECT external_id FROM orders WHERE id=%d" % a["id"]); assert api("admin", "GET", f"/r/orders?w={urllib.parse.quote(json.dumps([{'f': 'past_returned', 'o': 'gt', 'v': 2}, {'f': 'phone', 'o': 'is', 'v': p}]))}")["total"] == 1, r

def t_paths():
    "Paths decide: confirm without a call, cancel, or let a person look; blocked buyers wait; the try-out changes nothing"
    yes = path("small", [{"f": "amount", "o": "lt", "v": 500}], "confirm"); no = path("night", [is_("city", "Nowhere")], "cancel"); got.clear()
    a = order(num("44"), 400, callback_url="http://127.0.0.1:9111/cb"); assert (a["status"], a["attempts"]) == ("confirmed", 0); wait("the callback", lambda: any(b["status"] == "confirmed" and b["by"] == "rule" for p, b, e in got), 10)
    assert order(num("44"), 9000, city="Nowhere")["status"] == "cancelled"
    p = num("44"); b = make("blocked_buyers", phone="+" + p, reason="test"); o = order(p, 9000); assert o["status"] == "review" and row(o["id"])["blocked"], o
    refused("phone", "POST", "/r/blocked_buyers", {"phone": "12"}); c, _ = api("admin", "POST", "/r/blocked_buyers", {"phone": p}, ok=False); assert c == 409
    # the person decides, or lets the system call
    n = fresh(); api("admin", "POST", f"/orders/{o['id']}/call"); wait("the call", lambda: row(o["id"])["status"] == "cancelled", 60); assert row(o["id"])["decided_by"] == "call"
    c, _ = api("admin", "POST", f"/orders/{o['id']}/call", ok=False); assert c == 409
    api("admin", "PATCH", f"/r/blocked_buyers/{b}", {"until": "2020-01-01"}); t = api("admin", "POST", "/order-paths/try", {"phone": p, "amount": 9000, "currency": "PKR", "address": "x", "city": "Lahore"}); assert not t["order"]["blocked"] and t["verdict"]["act"] == "call" and t["level"] in ("low", "medium"), t
    k = sql("SELECT count(*) FROM orders"); t = api("admin", "POST", "/order-paths/try", {"phone": p, "amount": 400, "currency": "PKR", "address": HOUSE, "city": "Lahore"}); assert t["verdict"]["act"] == "confirm" and t["verdict"]["path"] == "T small" and sql("SELECT count(*) FROM orders") == k, t
    s = {x["id"]: x for x in api("admin", "GET", "/order-paths/state")["paths"]}; assert s[yes]["n"] == 1 and s[no]["cancelled"] == 1, s
    code, _ = api("ayesha", "POST", "/r/order_paths", {"name": "x"}, ok=False); assert code == 403, code
    code, _ = api("admin@bluebird.test", "GET", f"/r/order_paths/{yes}", ok=False); assert code in (403, 404), code

def shopify(ext, amount="9900.00", phone=None, address1="near the mosque"):
    shop("/_order", {"shop": "shopify", "id": ext, "address": {"firstName": "Shop", "lastName": "Person", "phone": "1", "zip": "54000", "city": "Lahore", "countryCode": "PK"}})
    pub = sql(f"SELECT public_id FROM stores WHERE id={made['store']}"); body = json.dumps({"id": int(ext), "name": "#" + ext, "email": "shop@buyer.test", "total_price": amount, "currency": "PKR", "payment_gateway_names": ["Cash on Delivery (COD)"], "shipping_address": {"name": "Shop Person", "phone": "+" + phone, "address1": address1, "city": "Lahore"}, "line_items": [{"title": "Sofa", "quantity": 1, "price": amount}]}).encode()
    sig = base64.b64encode(hmac.new(b"order-secret", body, hashlib.sha256).digest()).decode(); assert http_("POST", "/hooks/store/" + pub, body, {"X-Shopify-Hmac-Sha256": sig, "X-Shopify-Topic": "orders/create"})[0] == 200
    return int(wait("the order", lambda: sql(f"SELECT id FROM orders WHERE external_id='{ext}' AND store_id={made['store']}"), 5))
def there(ext): return shop("/_state")["shopify"]["orders"][ext]
def store():
    if "store" not in made: made["store"] = api("admin", "POST", "/r/stores", {"name": "T shop", "platform": "shopify", "base_url": "http://127.0.0.1:9300/shopify", "webhook_secret": "order-secret", "credentials": "shpat_dev", "write_back": True})["id"]

def t_call():
    "In one call: the customer confirms, says a new address, takes the offer; the shop hears of all of it"
    store(); path("ask", [], "call", ask_address="bad", offers=True); of = make("order_offers", name="T belt", item="Leather belt", sku="B1", price=450, text="Add a belt for {{offer_price}} {{currency}}. Press 1 for yes, 2 for no.", position=-10)
    ext = X[-7:] + "1"; p = num("48"); n = fresh(); i = shopify(ext, phone=p); o = row(i); assert o["offer_id"] == of and not o["address_ok"] and o["city"] == "Lahore" and o["email"] == "shop@buyer.test", o
    c = talk(n); heard(c.id, "start"); time.sleep(2); c.keys("1"); wait("the address question", lambda: "key:1" in sql(f"SELECT coalesce(string_agg(detail::text,' '),'') FROM call_events WHERE call_id={c.id}"), 40)
    time.sleep(2); c.keys("2"); time.sleep(7); c.say("House twenty two, Street nine, Model Town, Lahore"); time.sleep(3); c.keys("#")
    wait("the recording", lambda: sql(f"SELECT 1 FROM recordings WHERE call_id={c.id} AND kind='address'"), 30)
    wait("the offer", lambda: "offer_said" in steps(c.id), 30); time.sleep(2); c.keys("1"); wait("the end", lambda: row(i)["status"] in ("change_requested", "confirmed"), 40); r = ended(c.id, 40); o = row(i); print("   ", steps(c.id))
    # nothing here can hear, so a person listens to the address
    assert o["status"] == "change_requested" and "Listen to the recording" in o["note"], (o["status"], o["note"]); assert o["offer_state"] == "taken" and o["amount"] == 10350 and o["offer_amount"] == 450 and o["items"][-1]["name"] == "Leather belt", o
    wait("the offer in the shop", lambda: there(ext)["added"] == [{"name": "Leather belt", "total": "450.00"}], 10)
    api("admin", "PATCH", f"/r/orders/{i}", {"address": "House 22, Street 9, Model Town"}); assert row(i)["address_ok"]; a = wait("the address in the shop", lambda: there(ext)["address"].get("address1") and there(ext)["address"], 10); assert a["zip"] == "54000" and a["countryCode"] == "PK" and a["address1"] == "House 22, Street 9, Model Town" and a["firstName"] == "Shop", a
    # hangs up during the questions: yes stays yes
    p = num("48"); n = fresh(); o = order(p, address="near the school"); c = talk(n); heard(c.id, "start"); time.sleep(2); c.keys("1"); wait("key 1", lambda: "key:1" in sql(f"SELECT coalesce(string_agg(detail::text,' '),'') FROM call_events WHERE call_id={c.id}"), 40); time.sleep(1.5); c.hangup(); wait("confirmed", lambda: row(o["id"])["status"] == "confirmed", 20)
    # says no to the offer
    n = fresh(); o = order(num("43")); wait("confirmed", lambda: row(o["id"])["status"] == "confirmed", 70); assert row(o["id"])["offer_state"] == "declined" and row(o["id"])["amount"] == 4500, row(o["id"])["offer_state"]
    drop("order_offers")

def t_hears():
    "With an AI that hears, the address is read back, and only what the customer agrees to is kept"
    ai_ready(); aim("/_tones", {}); p = api("super", "POST", P("providers"), {"name": "Order ears " + X, "kind": "custom", "base_url": B, "key": OKEY})["id"]; ear = speech(p, "ear-dev", "hear", input=2, output=4); api("super", "PUT", "/platform/ai", {"hear_id": ear})
    path("always", [], "call", ask_address="always", offers=False); n = fresh(); o = order(num("48")); c = talk(n); heard(c.id, "start"); time.sleep(2); c.keys("1")
    wait("key 1", lambda: "key:1" in sql(f"SELECT coalesce(string_agg(detail::text,' '),'') FROM call_events WHERE call_id={c.id}"), 40); time.sleep(2); c.keys("2"); time.sleep(7); c.say("House five, Street six, Defence, Lahore", "House 5, Street 6, Defence, Lahore"); time.sleep(3); c.keys("#")
    wait("the recording", lambda: sql(f"SELECT 1 FROM recordings WHERE call_id={c.id} AND kind='address'"), 30); time.sleep(4); c.keys("1"); wait("confirmed", lambda: row(o["id"])["status"] == "confirmed", 40)
    r = row(o["id"]); assert r["address"] == "House 5, Street 6, Defence, Lahore" and r["old_address"] == HOUSE and r["address_ok"], r; ended(c.id)
    api("super", "PUT", "/platform/ai", {"hear_id": 0})

def t_codes():
    "A one-time code by phone: it is read out, checked, counted, limited, and proves the number for the order"
    setting(code_text="Your code is {{code}}. Again: {{code}}.", code_digits=5, code_tries=2, code_day_max=3, code_minutes=5); p = num("47"); a = last_id(); r = v1("POST", "/codes", {"phone": "+" + p, "order_id": "A1"}); assert r["way"] == "call" and r["digits"] == 5, r
    n = new_call(a, "source='code'", 30); x = ended(n, 60); assert sql(f"SELECT module FROM call_charges WHERE call_id={n}") in ("orders", ""), x
    assert v1("POST", "/codes", {"phone": p}, 429)["error"]["code"] == "slow_down"
    w = v1("POST", f"/codes/{r['id']}/check", {"code": "00"}); assert w == {"ok": False, "why": "wrong_code", "tries_left": 1}, w
    v1("POST", f"/codes/{r['id']}/check", {"code": "11"}); w = v1("POST", f"/codes/{r['id']}/check", {"code": "22"}); assert w["why"] == "too_many_tries", w; v1("POST", "/codes/none/check", {"code": "1"}, 404)
    assert sql(f"SELECT status FROM order_codes WHERE public_id='{r['id']}'") == "wrong"
    # the right one, read from what the machine was told to say
    path("proof", [is_("code_ok", "false")], "review"); made_ = p = num("47"); o = order(p); assert o["status"] == "review"; a = last_id(); r = v1("POST", "/codes", {"phone": p}); n = new_call(a, "source='code'", 30); ended(n, 60)
    code = spoken(); w = v1("POST", f"/codes/{r['id']}/check", {"code": code[:2] + " " + code[2:]}); assert w == {"ok": True}, (code, w); assert v1("POST", f"/codes/{r['id']}/check", {"code": code})["ok"], "asking again is fine"
    q = row(o["id"]); assert q["code_ok"] and q["status"] in ("pending", "calling") and "The phone number is proven by a code" in why(o["id"]), q
    api("admin", "PATCH", f"/r/orders/{o['id']}", {"status": "cancelled"}); l = api("admin", "GET", "/r/order_codes")["rows"][0]; assert l["status"] == "right" and "code_enc" not in l and code not in json.dumps(l), l
    p = num("41"); r = v1("POST", "/codes", {"phone": p}); wait("busy", lambda: sql(f"SELECT status||problem FROM order_codes WHERE phone='{p}'") == "failedThe number was busy.", 40)
    sql(f"UPDATE order_codes SET created_at=created_at-interval '1 minute' WHERE phone='{p}'"); sql(f"INSERT INTO order_codes(company_id,public_id,phone,code_enc,expires_at,created_at) SELECT 1,'{X}'||g,'{p}','',now(),now()-interval '1 hour' FROM generate_series(1,2) g"); assert v1("POST", "/codes", {"phone": p}, 429)["error"]["code"] == "too_many"
    refused("code_text", "PUT", "/order-setup", {"code_text": "no place"}); refused("risk_high", "PUT", "/order-setup", {"risk_mid": 50, "risk_high": 40}); refused("code_digits", "PUT", "/order-setup", {"code_digits": 3})
def spoken():
    """What the newest code is. The database keeps it encrypted."""
    from cryptography.hazmat.primitives.ciphers.aead import AESGCM; from cryptography.hazmat.primitives.kdf.hkdf import HKDF; from cryptography.hazmat.primitives.hashes import SHA256; from live import ENV
    m = ENV["SECRET_KEY"]; m = base64.b64decode(m)
    b = base64.b64decode(sql("SELECT code_enc FROM order_codes ORDER BY id DESC LIMIT 1")); return AESGCM(HKDF(SHA256(), 32, None, b"switchyard/secrets-at-rest").derive(m)).decrypt(b[:12], b[12:], None).decode()

def t_page():
    "The page of the buyer: confirm, correct the address, take the offer, pay now with a discount, cancel"
    store(); sql("DELETE FROM pay_methods WHERE company_id=1 AND name='T pay'"); m = make("pay_methods", name="T pay", kind="service", credentials="Authorization: Bearer pay-key", recipe=RECIPE)
    pa = path("page", [], "review", pay_now=True, pay_off=10); of = make("order_offers", name="T belt", item="Leather belt", price=450, text="Add a belt?", position=-10)
    ext = X[-7:] + "5"; i = shopify(ext, "2000.00", num("44")); o = row(i); l = o["link"]; s, t, _ = web(l); assert s == 200 and "Confirm my order" in t and "Pay PKR 1,800 now and save PKR 200" in t and "This address is very short" in t and "Sofa" in t, t
    assert web("x" * 18)[0] == 404 and web(l[:10])[0] == 404
    s, t, _ = web(l, act="address", address="my house", city="Lahore"); assert s == 409 and "number of the house" in t, t
    s, _, to = web(l, act="address", address="House 1, Street 2, Johar Town", city="Lahore"); assert s == 303 and "ok=address" in to, (s, to); wait("the shop", lambda: there(ext)["address"].get("address1") == "House 1, Street 2, Johar Town", 8)
    s, _, to = web(l, act="confirm"); assert s == 303 and row(i)["status"] == "confirmed" and row(i)["decided_by"] == "page"; assert web(l, act="cancel")[0] == 409, "too late"
    sql(f"UPDATE orders SET offer_id={of} WHERE id={i}"); s, t, _ = web(l); assert "Add Leather belt for PKR 450?" in t, t; web(l, act="offer"); web(l, act="offer"); assert row(i)["amount"] == 2450, "only once"
    # paying: the discount counts, the money confirms, and the shop hears it
    s, _, to = web(l, act="pay"); assert s == 303 and "/pay/" in to, (s, to); assert web(l, act="pay")[2] == to, "the open payment is used again"; y = json.loads(sql(f"SELECT row_to_json(p) FROM payments p WHERE robo_id={i}")); assert y["amount"] == 2205, y
    page(f"{HOME}/pay/{y['code']}/go", {"way": m}); money(y); soon(y); wait("the money", lambda: row(i)["paid"] == 2205, 20); assert "Paid" in web(l)[1] and "Pay PKR" not in web(l)[1]; wait("paid in the shop", lambda: there(ext).get("paid"), 10)
    # not decided and paid: that is a yes
    o = order(num("44"), 1000); l = row(o["id"])["link"]; web(l, act="pay"); y = json.loads(sql(f"SELECT row_to_json(p) FROM payments p WHERE robo_id={o['id']}")); page(f"{HOME}/pay/{y['code']}/go", {"way": m}); money(y); soon(y); wait("confirmed by the money", lambda: row(o["id"])["status"] == "confirmed" and row(o["id"])["decided_by"] == "payment", 20)
    o = order(num("44"), 1000); l = row(o["id"])["link"]; assert web(l, act="cancel")[0] == 303 and row(o["id"])["status"] == "cancelled" and web(l, act="confirm")[0] == 409
    setting(page_cancel=False, page_address=False, page_text="We call from 021 111 222"); o = order(num("44"), 1000); t = web(row(o["id"])["link"])[1]; assert "Cancel the order" not in t and "Change the address" not in t and "021 111 222" in t; assert web(row(o["id"])["link"], act="cancel")[0] == 409
    setting(page_on=False); assert web(row(o["id"])["link"])[0] == 404; setting(page_on=True, page_cancel=True, page_address=True, page_text=""); drop("order_offers")

def t_back():
    "Parcels: a failed delivery is asked about, the answer reaches the shop, returns block a buyer, a file of the courier is read"
    global CASES  # delivery problems with messages first are in tests/returns.py
    CASES = api("admin", "GET", "/case-setup")["setup"]; api("admin", "PUT", "/case-setup", {**CASES, "enabled": False})
    path("first", [], "confirm"); make("order_paths", name="T again", occasion="undelivered", act="call", position=-10); setting(block_returns=2); got.clear()
    o = order(num("43"), callback_url="http://127.0.0.1:9111/cb"); v1("POST", f"/orders/{o['external_id']}/delivery", {"state": "failed", "note": "Nobody at home"}); k = int(wait("the question", lambda: sql(f"SELECT id FROM orders WHERE parent_id={o['id']}"), 5))
    wait("yes, again", lambda: row(k)["status"] == "confirmed", 70); wait("the callback", lambda: any(b.get("status") == "confirmed" and b["id"] == o["external_id"] and b["by"] == "call" for _, b, _ in got), 10); assert "wants the parcel again" in row(o["id"])["note"], row(o["id"])["note"]
    assert row(k)["kind"] == "undelivered" and api("admin", "GET", f"/r/orders/{k}")["delivery_note"] == "Nobody at home"
    v1("POST", f"/orders/{o['external_id']}/delivery", {"state": "failed", "note": "Second time"}); assert sql(f"SELECT count(*) FROM orders WHERE parent_id={o['id']}") == "2"; v1("POST", f"/orders/{o['external_id']}/delivery", {"state": "delivered"}); wait("no call any more", lambda: sql(f"SELECT count(*) FROM orders WHERE parent_id={o['id']} AND status IN ('pending')") == "0", 5)
    p = num("44"); a, b = order(p, 100), order(p, 200); f = f"Order;Status;Remark\n{a['external_id']};Return to shipper;no money\n{b['external_id']};RTO;\nnothing;Delivered;\n{o['external_id']};who knows;"
    r = api("admin", "POST", "/buyers/import", {"csv": f, "map": {"number": "Order", "state": "Status", "note": "Remark"}}); assert {k: r[k] for k in ("added", "missing", "unclear")} == {"added": 2, "missing": 1, "unclear": 1} and len(r["problems"]) == 2, r
    x = sql(f"SELECT reason||by_rule FROM blocked_buyers WHERE phone='{p}'"); assert x == "2 parcels came backtrue", x; b = api("admin", "GET", "/buyers/" + p); assert b["buyer"]["returned"] == 2 and b["buyer"]["blocked_id"] and len(b["orders"]) == 2, b
    assert api("admin", "GET", f"/buyers?q={p[-7:]}&show=blocked")["total"] == 1 and api("admin", "GET", "/buyers?sort=returned")["rows"][0]["returned"] >= 2; code, _ = api("admin@bluebird.test", "GET", "/buyers/" + p, ok=False); assert code in (403, 404)
    refused("map", "POST", "/buyers/import", {"csv": "a\n1", "map": {}}); refused("state", "POST", "/buyers/import", {"csv": "a\n1", "map": {"number": "a"}}); sql(f"DELETE FROM blocked_buyers WHERE phone='{p}'"); setting(block_returns=0)

def t_whatsapp():
    "WhatsApp first: the message asks, a press on Confirm decides without a call, and silence leads to the call"
    from meta import hook, mock, wa
    t = int(sql("SELECT id FROM wa_templates WHERE company_id=1 AND name='order_confirm'")); s = make("robocall_templates", name="T wa first", greeting="Hello. Press 1.", wa_template_id=t, wa_first_minutes=30, window_start="00:00", window_end="23:59"); path("wa", [], "call", script_id=s, offers=False)
    p = num("44"); o = order(p); m = wait("the message", lambda: next((x for x in reversed(mock("/_log")) if x["path"].endswith("/messages") and p in json.dumps(x["body"])), None), 10)
    assert row(o["id"])["asked_at"] and row(o["id"])["attempts"] == 0; pay = [c["parameters"][0]["payload"] for c in m["body"]["template"]["components"] if c["type"] == "button"]; assert len(pay) == 2, m
    hook("whatsapp", wa({"contacts": [{"wa_id": p, "profile": {"name": "B"}}], "messages": [{"from": p, "id": "wamid.b" + p, "timestamp": str(int(time.time())), "type": "button", "button": {"text": "Confirm", "payload": pay[0]}}]})); wait("confirmed", lambda: row(o["id"])["status"] == "confirmed", 10); assert row(o["id"])["decided_by"] == "whatsapp" and row(o["id"])["attempts"] == 0
    p = num("43"); o = order(p); wait("asked", lambda: row(o["id"])["asked_at"], 10); sql(f"UPDATE orders SET next_attempt_at=now() WHERE id={o['id']}"); wait("the call", lambda: row(o["id"])["status"] == "confirmed" and row(o["id"])["decided_by"] == "call", 60)
    # a code on WhatsApp, and by phone when that does not work
    c = make("wa_templates", account_id=int(sql(f"SELECT account_id FROM wa_templates WHERE id={t}")), name=f"code_{X}", language="en_US", category="UTILITY", body="Your code is {{1}}.", examples=["1234"]); sql(f"UPDATE wa_templates SET status='APPROVED' WHERE id={c}"); setting(code_template_id=c, code_first="whatsapp", code_digits=4); p = num("44")
    r = v1("POST", "/codes", {"phone": p}); assert r["way"] == "whatsapp"; m = next(x for x in reversed(mock("/_log")) if x["path"].endswith("/messages") and p in json.dumps(x["body"])); code = m["body"]["template"]["components"][0]["parameters"][0]["text"]; assert len(code) == 4 and v1("POST", f"/codes/{r['id']}/check", {"code": code})["ok"]
    assert sql(f"SELECT count(*) FROM messages WHERE body LIKE '%{code}%' AND created_at>now()-interval '20 seconds'") == "0", "nobody reads the code"; setting(code_template_id=None, code_first="call")

def t_hours():
    "Outside the hours of the script an order waits and says why, and many that wait do not keep others from their call"
    import datetime; now = datetime.datetime.now(datetime.UTC) + datetime.timedelta(hours=5); at = lambda h: (now + datetime.timedelta(hours=h)).strftime("%H:00")
    shut = make("robocall_templates", name="T shut", greeting="Hello. Press 1.", window_start=at(3), window_end=at(5) if at(5) > at(3) else "23:59"); p = path("shut", [is_("amount", 7171)], "call", script_id=shut, offers=False); o = order(num("43"), 7171)
    wait("the reason", lambda: row(o["id"])["hold"] == "quiet", 10); assert row(o["id"])["attempts"] == 0 and sql(f"SELECT next_attempt_at>now()+interval '30 seconds' FROM orders WHERE id={o['id']}") == "t"
    sql(f"INSERT INTO orders(company_id,external_id,number,customer_name,phone,amount,currency,template_id,next_attempt_at) SELECT 1,'W{X}-'||n,'W'||n,'Waiting','923015550141',1,'PKR',{shut},now()-interval '1 hour' FROM generate_series(1,130) n")
    try:
        api("admin", "DELETE", f"/r/order_paths/{p}"); made["order_paths"].remove(p); path("open", [], "call", offers=False, script_id=make("robocall_templates", name="T open", greeting="Hello. Press 1.", window_start="00:00", window_end="23:59")); t = time.time(); n = order(num("43")); wait("the call of another order", lambda: row(n["id"])["status"] == "confirmed", 60); print("  the other order was confirmed after", round(time.time() - t), "s")
        assert sql(f"SELECT count(*) FROM orders WHERE external_id LIKE 'W{X}-%' AND (hold<>'quiet' OR attempts>0)") == "0"; api("admin", "PATCH", f"/r/robocall_templates/{shut}", {"window_start": "00:00", "window_end": "23:59"}); sql(f"UPDATE orders SET next_attempt_at=now() WHERE id={o['id']}; DELETE FROM orders WHERE external_id LIKE 'W{X}-%'")
        wait("its call when the hours open", lambda: row(o["id"])["status"] == "confirmed" and row(o["id"])["hold"] == "", 60)
    finally: sql(f"DELETE FROM orders WHERE external_id LIKE 'W{X}-%'")

def t_clients():
    "Customers of the company: their key sees only their orders, history can stay apart, new companies start with settings and signs"
    path("wait", [], "review"); c = make("clients", name="T client"); k = api("admin", "POST", "/r/api_keys", {"name": "T client key", "scopes": ["orders"], "client_id": c})["key"]; p = num("44"); o = order(p); v1("POST", f"/orders/{o['external_id']}/delivery", {"state": "returned"})
    def his(): seq[0] += 1; return v1("POST", "/orders", {"id": f"C{seq[0]}", "phone": p, "amount": 5, "address": HOUSE}, key=k)["order"]
    assert "Refused a parcel before" in why(his()["id"]); setting(across_clients=False); assert "Refused a parcel before" not in why(his()["id"]) and v1("GET", "/buyers/" + p, key=k)["buyer"]["returned"] == 0; setting(across_clients=True)
    v1("POST", f"/orders/{o['external_id']}/delivery", {"state": "sent"}, 404, key=k); sql("DELETE FROM api_keys WHERE name='T client key'")

def t_reports():
    "Returns report, offer report, and the reports that existed count only real orders"
    r = api("admin", "GET", "/reports/risk?range=90d"); assert r["totals"]["returned"] > 20 and {x["name"] for x in r["levels"]} == {"low", "medium", "high"} and r["cities"] and r["products"] and r["signs"], r["totals"]
    rate = {x["name"]: x["returned"] / max(1, x["returned"] + x["delivered"]) for x in r["levels"]}; assert rate["high"] > rate["low"], rate
    f = api("admin", "GET", "/reports/offers?range=90d"); assert f["totals"]["taken"] > 5 and f["rows"], f["totals"]; o = api("admin", "GET", "/reports/orders?range=90d"); assert o["ways"] and o["totals"]["orders"] == int(sql("SELECT count(*) FROM orders WHERE company_id=1 AND kind='order' AND created_at>=now()-interval '90 days'")), o["totals"]
    for who in ("ayesha",): code, _ = api(who, "GET", "/reports/risk", ok=False); assert code == 403, code

def clean():
    if n := made.pop("night", None): sql(f"UPDATE risk_signs SET active=true WHERE id={n}")
    for r in ("order_paths", "risk_signs", "order_offers", "blocked_buyers", "robocall_templates", "pay_methods", "clients", "wa_templates"): 
        for i in made.pop(r, []): api("admin", "DELETE", f"/r/{r}/{i}", ok=False)
def finish():
    clean(); quiet()
    for w in ("orders WHERE company_id=1 AND (external_id LIKE 'T%-%' OR customer_name IN ('Test Buyer','Shop Person') OR external_id LIKE 'C%')", "stores WHERE company_id=1 AND name='T shop'", "api_keys WHERE name='T orders'", "order_codes WHERE company_id=1 AND public_id NOT LIKE 'demo%'"): sql("DELETE FROM " + w)
    sql(f"DELETE FROM contacts WHERE company_id=1 AND name IN ('Test Buyer','Shop Person')")

if __name__ == "__main__":
    names = sys.argv[1:] or [k[2:] for k in globals() if k.startswith("t_") and globals()[k].__module__ == "__main__"]
    setup(); srv = http.server.ThreadingHTTPServer(("127.0.0.1", 9111), H); threading.Thread(target=srv.serve_forever, daemon=True).start(); bad = 0
    KEY = api("admin", "POST", "/r/api_keys", {"name": "T orders", "scopes": ["orders"]})["key"]; before = {k: v for k, v in api("admin", "GET", "/order-setup").items()}
    for n in names:
        f = globals()["t_" + n]; t = time.time()
        try: f(); print(f"PASS {n:10} {time.time()-t:5.1f}s  {f.__doc__}", flush=True)
        except Exception as e:
            tb = e.__traceback__; 
            while tb.tb_next and tb.tb_next.tb_frame.f_code.co_filename.endswith("orders.py"): tb = tb.tb_next
            bad += 1; print(f"FAIL {n:10} line {tb.tb_lineno} {type(e).__name__}: {str(e)[-900:] if not isinstance(e, __import__("subprocess").CalledProcessError) else e.stderr}", flush=True)
        clean()
    if CASES: api("admin", "PUT", "/case-setup", CASES)
    api("admin", "PUT", "/order-setup", before); finish(); sys.exit(bad > 0)
