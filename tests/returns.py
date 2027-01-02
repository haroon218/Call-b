#!/usr/bin/env python3
"""Parcels that could not be handed over (cases) and goods that customers send back (returns).
Needs metamock :9100, aimock :9200, courmock :9500, smsmock :9700 and mailmock :9600."""
import concurrent.futures, io, json, re, sys, time, urllib.parse, urllib.request, uuid
import shops as S
from shops import U, agent, api, only, outs, person, said, sql, wait, write
from live import BASE, http_
from parcels import ASK, MEANS, R, cour, move, parcel, soon, state
from outreach import sms_ready, texts
from mail import clean, got, own
def one(table, where): return json.loads(sql(f"SELECT coalesce((SELECT row_to_json(x) FROM {table} x WHERE {where} ORDER BY id DESC LIMIT 1),'{{}}')") or "{}")
def case(n): return one("parcel_cases", f"company_id=1 AND number='{n}'")
def ret(i): return one("returns", f"id={i}")
def is_(t, n, s, secs=25): f = case if t == "case" else ret; return wait(f"{t} {n} is {s}: {f(n).get('state')}", lambda: (x := f(n)).get("state") == s and x, secs)
def page(path, form=None, files=(), cookie=""):
    h, b = {"Cookie": cookie}, None
    if form is not None and not files: b = urllib.parse.urlencode(form).encode(); h["Content-Type"] = "application/x-www-form-urlencoded"
    elif form is not None:
        e = uuid.uuid4().hex; b = b"".join(f'--{e}\r\nContent-Disposition: form-data; name="{k}"\r\n\r\n{v}\r\n'.encode() for k, v in form.items()) + b"".join(f'--{e}\r\nContent-Disposition: form-data; name="photo"; filename="{n}"\r\nContent-Type: image/png\r\n\r\n'.encode() + d + b"\r\n" for n, d in files) + f"--{e}--\r\n".encode(); h["Content-Type"] = "multipart/form-data; boundary=" + e
    class No(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, *a): return None
    try: r = urllib.request.build_opener(No).open(urllib.request.Request(BASE + path, b, h)); return r.status, r.read().decode(), ""
    except urllib.error.HTTPError as e: return e.code, e.read().decode(), e.headers.get("Location", "")
def refused(field, path, d, method="PUT", who="admin"):
    c, e = api(who, method, path, d, ok=False); assert c == 400 and e["error"].get("field") == field, (field, c, e)
PNG = bytes.fromhex("89504e470d0a1a0a0000000d4948445200000001000000010802000000907753de0000000c4944415408d763f8cfc0000003010100c9fe92ef0000000049454e44ae426082")
TELL = {"method": "POST", "url": "http://127.0.0.1:9500/v1/ndr", "body": '{"waybill":"{{number}}","action":"{{choice}}","date":"{{day}}","address":"{{address}}","city":"{{city}}","phone":"{{phone}}","remarks":"{{note}}"}', "ok_path": "ok", "again": "RE-ATTEMPT", "fetch": "PICKUP", "refuse": "RETURN"}
C, seq = {}, iter(range(1, 999)); OPEN = {"enabled": True, "days": 5, "off_days": [7], "can_move": True, "can_refuse": True, "can_fetch": True, "fetch_at": "Depot 4, Multan Road", "page_text": "", "say": "Hi {{name}}, {{courier}} could not bring {{number}}. {{link}}", "by_sms": True, "by_mail": True, "call_on": False, "call_minutes": 120, "task_hours": 24, "end_act": "", "end_hours": 48, "max_tries": 3}
def hook_key(): return api("admin", "POST", "/r/api_keys", {"name": "Returns " + uuid.uuid4().hex[:6], "scopes": ["parcels", "data", "orders"]})["key"]
def v1(key, m, path, d=None): c, b = http_(m, "/v1" + path, d, {"Authorization": "Bearer " + key}); return c, json.loads(b)

def prepare():
    S.prepare(); cour("/_reset", {}); clean(); own(); sms_ready()
    sql("DELETE FROM parcel_cases WHERE company_id=1; DELETE FROM returns WHERE company_id=1; DELETE FROM return_rules WHERE company_id=1; DELETE FROM parcels WHERE company_id=1; DELETE FROM couriers WHERE company_id=1; DELETE FROM parcel_texts WHERE company_id=1; DELETE FROM order_paths WHERE company_id=1 AND occasion='undelivered'")
    C["fast"] = api("admin", "POST", R, {"name": "Fast Courier", "patterns": ["FC-########"], "recipe": {**ASK, "tell": TELL}, "credentials": "X-Api-Key: courier-key", "every_minutes": 15})["id"]; C["slow"] = api("admin", "POST", R, {"name": "Slow Courier", "patterns": ["SL-########"], "recipe": ASK, "credentials": "X-Api-Key: courier-key"})["id"]
    put(**OPEN)
def put(**k): return api("admin", "PUT", "/case-setup", {**api("admin", "GET", "/case-setup")["setup"], **k})
def failed(kind="FC", chat=True, words="Customer not at home", phone=None):
    """A parcel that a driver could not hand over."""
    n = f"{kind}-7{next(seq):07d}"; p = phone or person(); c = write(p, "hello", name="Rabia Khan") if chat else None; move(n, "In Transit")
    api("ayesha", "POST", "/parcels", {"rows": [{"number": n, "name": "Rabia Khan", "phone": "+" + p, "city": "Lahore", **({"conversation_id": c} if c else {})}]}); state(n, "on_way"); fail(n, words); return n, p, c
def fail(n, words="Customer not at home"): move(n, "Not delivered - " + words); soon(n); state(n, "failed"); is_("case", n, "ask")
def told(): return cour("/_told")

def t_setup():
    for f, v in (("days", 0), ("off_days", [1, 2, 3, 4, 5, 6, 7]), ("call_minutes", -1), ("say", ""), ("end_act", "burn"), ("max_tries", 0)): refused(f, "/case-setup", {**OPEN, f: v})
    refused("say", "/case-setup", {**OPEN, "say": "No link here"}); assert api("ayesha", "PUT", "/case-setup", OPEN, ok=False)[0] == 403
    for f, t in (("tell_url", {**TELL, "url": "http://{{number}}.x.test/"}), ("tell_url", {**TELL, "body": "{}"}), ("tell_body", {**TELL, "body": "{number: {{number}} {{choice}}"}), ("tell_mail", {"mail": "nobody"})): refused(f, f"{R}/{C['fast']}", {"recipe": {**ASK, "tell": t}}, "PATCH")

def t_page():
    """The whole way: nobody at home, the customer chooses on the page, the courier hears it, the parcel arrives."""
    k0 = len(told()); n, p, c = failed(); x = case(n); link = "/parcel/" + x["code"]; t = said(c, "could not bring"); assert link in t and "Hi Rabia, Fast Courier could not bring " + n in t and x["reason"] == "Nobody at home" and "chat" in x["ways"], (t, x)
    s, h, _ = page(link); assert s == 200 and "What should we do?" in h and "Bring it again" in h and "Depot 4" in h and "Nobody at home" in h and "<script" not in h, h[:900]
    s, h, _ = page(link, {"choice": ""}); assert s == 400 and 'role="alert"' in h; s, h, _ = page(link, {"choice": "again", "day": "2020-01-01"}); assert s == 400 and "day" in h, h
    day = re.findall(r'<option value="(\d{4}-\d\d-\d\d)"', h)[1]; s, h, _ = page(link, {"choice": "again", "address": "x", "day": day}); assert s == 400 and "ddress" in h
    s, h, to = page(link, {"choice": "again", "day": day, "address": "House 14, Street 7, Gulberg", "city": "Lahore", "phone": "0300 7654321", "note": "Blue gate", "missed": "1"}); assert s == 303, (s, h)
    is_("case", n, "sent"); assert told()[-1] == {"waybill": n, "action": "RE-ATTEMPT", "date": day, "address": "House 14, Street 7, Gulberg", "city": "Lahore", "phone": "923007654321", "remarks": "Blue gate"}, told()
    s, h, _ = page(link); assert "Thank you, we have your answer. The courier knows it too." in h and "House 14" in h; x = case(n); assert x["missed"] and x["by_way"] == "page" and x["told_at"], x
    assert page(link, {"choice": "refuse"})[0] == 409 and len(told()) == k0 + 1  # the courier acts on it already
    move(n, "Delivered"); soon(n); x = is_("case", n, "done"); assert x["outcome"] == "delivered" and x["closed_at"], x; s, h, _ = page(link); assert "was delivered" in h; s, _, _ = page(link, {"choice": "again"}); assert s == 409; assert page("/parcel/nothing")[0] == 404

def t_chat():
    """The customer answers in the chat, the AI writes it down."""
    only(agent("Helper")); n, p, c = failed(); write(p, "please bring it again, nobody came yesterday"); t = said(c, "Written down"); x = is_("case", n, "sent"); assert x["by_way"] == "chat" and x["missed"] and x["choice"] == "again" and "nobody came" in t, (t, x)
    q = person(); d = write(q, "bring it again please"); time.sleep(3); assert not any("Written down" in m["body"] for m in outs(d)), outs(d)  # without such a parcel the AI has no such tool
    only([0])

def t_sms_mail():
    """No chat: an SMS and an email."""
    p = person(); k = api("admin", "POST", "/r/contacts", {"name": "Omar Saeed", "phone": "+" + p, "email": f"o{p}@shop.test"})["id"]; n, _, _ = failed(chat=False, phone=p); x = case(n); wait("the SMS", lambda: texts(p)); assert "/parcel/" + x["code"] in texts(p)[-1]["text"], texts(p); m = got(f"o{p}@shop.test", n); assert "/parcel/" + x["code"] in m["text"] + m.get("html", ""), m
    assert sorted(case(n)["ways"]) == ["email", "sms"] and x["contact_id"] == k, x; h = api("admin", "GET", f"/contacts/{k}/timeline"); assert "could not be handed over" in json.dumps(h), h

def t_by_hand():
    """A courier that cannot be told by itself: a person does it, with a task."""
    u = int(sql("SELECT id FROM users WHERE email='bilal@northwind.test'")); put(task_user_id=u); n, p, c = failed("SL"); i = case(n)["id"]; api("ayesha", "POST", f"/parcel-cases/{i}/answer", {"choice": "fetch", "note": "On Friday"}); x = wait("a person is asked", lambda: (y := case(n))["person"] and y); assert x["state"] == "answered" and x["by_way"] == "person", x
    wait("the task", lambda: sql(f"SELECT count(*) FROM tasks WHERE company_id=1 AND assignee_id={u} AND title LIKE '%{n}%' AND created_at>now()-interval '1 minute'") == "1", 5); w = api("ayesha", "GET", "/r/parcel_cases?mark=person"); assert any(r["id"] == i for r in w["rows"]), w["total"]
    api("ayesha", "POST", "/parcel-cases/told", {"ids": [i]}); x = is_("case", n, "sent"); assert not x["person"]; c_, e = api("ayesha", "POST", f"/parcel-cases/{i}/ask", {}, ok=False); assert c_ == 409, e; put(task_user_id=None)
    n, p, c = failed("SL"); i = case(n)["id"]; api("ayesha", "POST", f"/parcel-cases/{i}/close", {"why": "Settled on the phone"}); assert is_("case", n, "done")["outcome"] == "closed"

def t_silence():
    """Nobody answers: first a person, then the rule of the company."""
    put(end_act="refuse", end_hours=48); n, p, c = failed(); i = case(n)["id"]; sql(f"UPDATE parcel_cases SET asked_at=now()-interval '25 hours',next_at=now() WHERE id={i}"); wait("a person", lambda: case(n)["person"], 30); assert case(n)["state"] == "ask"
    sql(f"UPDATE parcel_cases SET asked_at=now()-interval '49 hours',next_at=now() WHERE id={i}"); x = is_("case", n, "sent", 40); assert x["choice"] == "refuse" and x["by_way"] == "rule" and told()[-1]["action"] == "RETURN", x; move(n, "Returned to shipper"); soon(n); assert is_("case", n, "done")["outcome"] == "returned"; put(end_act="")

def t_again():
    """The driver fails again: the customer is asked again, and after some tries a person looks."""
    put(max_tries=2); n, p, c = failed(); l = "/parcel/" + case(n)["code"]; page(l, {"choice": "again"}); is_("case", n, "sent"); move(n, "Out for delivery"); soon(n); state(n, "out"); fail(n, "Phone not answering"); x = case(n); assert x["tries"] == 2 and x["person"] and x["choice"] == "" and x["reason"] == "Could not be reached" and sql(f"SELECT count(*) FROM parcel_cases WHERE number='{n}'") == "1", x; put(max_tries=3)

def t_courier_down():
    """The courier does not answer: it is tried again."""
    n, p, c = failed(); cour("/_next", {"status": 500}); page("/parcel/" + case(n)["code"], {"choice": "again"}); x = wait("the error", lambda: (y := case(n))["told_error"] and y, 25); assert "down" in x["told_error"] and x["state"] == "answered" and x["next_at"], x; sql(f"UPDATE parcel_cases SET next_at=now() WHERE id={x['id']}"); is_("case", n, "sent")
    n, p, c = failed(); l = "/parcel/" + case(n)["code"]; cour("/_next", {"status": 500}); page(l, {"choice": "again"}); wait("the error", lambda: case(n)["told_error"], 25); assert "Change my answer" in page(l)[1] and "What should we do?" in page(l + "?change=1")[1]; page(l, {"choice": "refuse"}); is_("case", n, "sent"); assert told()[-1]["action"] == "RETURN"  # until then it can be changed

def t_rights():
    n, p, c = failed(); i = case(n)["id"]; co = int(sql("SELECT id FROM companies WHERE name LIKE 'Bluebird%' LIMIT 1")); c_, e = api("admin@bluebird.test", "POST", f"/parcel-cases/{i}/answer", {"choice": "again"}, ok=False); assert c_ in (403, 404), (c_, e); assert api("zari", "POST", f"/parcel-cases/{i}/answer", {"choice": "again"}, ok=False)[0] in (200, 403)
    k = hook_key(); assert v1(k, "POST", f"/parcels/{n}/answer", {"choice": "nothing"})[0] == 400; s, x = v1(k, "POST", f"/parcels/{n}/answer", {"choice": "refuse", "note": "Too late"}); assert s == 200 and x["choice"] == "refuse" and x["by"] == "api" and x["state"] in ("answered", "sent"), x
    s, d = v1(k, "GET", f"/data/parcel_cases?limit=5&after={int(i) - 1}"); assert s == 200 and n in json.dumps(d), d
    r = api("admin", "GET", "/reports/delivery-problems?days=7"); assert r["totals"][0]["n"] > 0 if isinstance(r["totals"], list) else r["totals"]["n"] > 0, r["totals"]; assert any(x["name"] == "Fast Courier" for x in r["couriers"]) and r["ways"], r

# ── returns ──
RULES = []
def rput(**k): return api("admin", "PUT", "/return-setup", {**api("admin", "GET", "/return-setup")["setup"], **k})
BASE_R = {"enabled": True, "days": 14, "wishes": ["refund", "exchange", "credit"], "credit_extra": 10, "credit_days": 90, "keep_off": 0, "excluded": ["gift card"], "address": "Returns, 22 Industrial Road, Lahore", "how": "Any courier is fine.", "fee": 0, "restock": True, "send_days": 14, "owner_id": None}
def reason(name): return int(sql(f"SELECT id FROM return_reasons WHERE company_id=1 AND name='{name}'"))
def rule(**k): r = api("admin", "POST", "/r/return_rules", {"name": "R " + uuid.uuid4().hex[:5], **k})["id"]; RULES.append(r); return r
def norules():
    for r in RULES: api("admin", "DELETE", f"/r/return_rules/{r}")
    RULES.clear()
def goods():
    if "shop" not in C:
        C["shop"] = api("admin", "POST", "/r/chat_shops", {"name": "Own " + U, "platform": "list", "currency": "PKR", "delivery": {"price": 0, "elsewhere": True, "areas": []}})["id"]
        for k, n, pr, st in (("lamp", "Arc lamp", 18500, 5), ("rug", "Wool rug", 9000, 5), ("card", "Gift card", 1000, 50)): C[k] = api("admin", "POST", "/r/shop_items", {"shop_id": C["shop"], "name": n, "price": pr, "stock": st, "available": True})["id"]
def stock(k): return int(sql(f"SELECT stock FROM shop_items WHERE id={C[k]}"))
def bought(items=(("lamp", 2), ("card", 1)), days=3, amount=None, status="done", chat=False, mail=True):
    """An order from the own list that arrived some days ago."""
    goods(); p = person(); c = write(p, "hello", name="Rabia Khan") if chat else None; k = int(sql(f"SELECT contact_id FROM conversations WHERE id={c}")) if c else api("admin", "POST", "/r/contacts", {"name": "Rabia Khan", "phone": "+" + p, "email": f"r{p}@shop.test" if mail else ""})["id"]
    l = [{"item_id": C[i], "name": {"lamp": "Arc lamp", "rug": "Wool rug", "card": "Gift card"}[i], "qty": q, "price": {"lamp": 18500, "rug": 9000, "card": 1000}[i]} for i, q in items]
    o = sql(f"INSERT INTO chat_orders(company_id,conversation_id,contact_id,name,phone,kind,shop_id,status,items,amount,currency,data,created_at,done_at) VALUES(1,{c or 'NULL'},{k},'Rabia Khan','{p}','order',{C['shop']},'{status}','{json.dumps(l)}',{amount or sum(x['qty'] * x['price'] for x in l)},'PKR','{{\"city\":\"Lahore\",\"address\":\"5 Mall Road\"}}',now()-interval '{days + 2} days',{f"now()-interval '{days} days'" if status == 'done' else 'NULL'}) RETURNING id").split()[0]
    return "C" + o, p, k, c
def ask(no, p, why="Does not fit", wish="refund", files=(), q0=1, **k):
    u = "/send-back/" + sql("SELECT code FROM return_setup WHERE company_id=1"); s, h, to = page(u, {"act": "send", "order": no, "proof": p, "q0": q0, "reason": reason(why), "wish": wish, "words": "Too small", **k}, files); return (ret(sql(f"SELECT id FROM returns WHERE code='{to.split('/')[-1]}'")) if s == 303 else None), s, h

def t_rsetup():
    refused("address", "/return-setup", {**BASE_R, "address": ""}); refused("wishes", "/return-setup", {**BASE_R, "wishes": ["money"]}); refused("days", "/return-setup", {**BASE_R, "days": 0}); refused("credit_extra", "/return-setup", {**BASE_R, "credit_extra": 500}); assert api("ayesha", "PUT", "/return-setup", BASE_R, ok=False)[0] == 403
    rput(enabled=False); u = "/send-back/" + sql("SELECT code FROM return_setup WHERE company_id=1"); assert page(u)[0] == 404; r = rput(**BASE_R); assert r["page"].endswith(u); s, h, _ = page(u); assert s == 200 and "within 14 days" in h and "<script" not in h, h[:500]
    refused("say", "/r/return_rules", {"name": "No", "act": "decline", "conds": []}, "POST"); c, e = api("admin", "POST", "/r/return_rules", {"name": "No", "act": "approve", "conds": [{"f": "nothing", "o": "is", "v": "1"}]}, ok=False); assert c == 400, e; assert api("ayesha", "POST", "/r/return_rules", {"name": "x", "act": "approve"}, ok=False)[0] == 403

def t_refund():
    """Page, photo, a rule says yes, tracking number, arrival, stock, money with a credit note, messages."""
    rput(**BASE_R); no, p, k, _ = bought(); m = f"r{p}@shop.test"; u = "/send-back/" + sql("SELECT code FROM return_setup WHERE company_id=1"); rule(conds=[{"f": "photo", "o": "is", "v": "true"}], act="approve", say="We are sorry.")
    s, h, _ = page(u, {"order": no, "proof": "+923331112223"}); assert s == 404 and "no order" in h; s, h, _ = page(u, {"order": no, "proof": m.upper()}); assert s == 200 and "Arc lamp" in h and "This product cannot be sent back" in h, h[-3000:]
    r, s, h = ask(no, p, "Arrived damaged"); assert s == 400 and "photo" in h and "Too small" in h; _, s, h = ask(no, p, "Arrived damaged", files=[("a.png", b"<html>no")]); assert s == 400 and "JPG" in h, h[:300]; _, s, h = ask(no, p, q0=3); assert s == 400 and "at most 2" in h; _, s, h = ask(no, p, q0=0, q1=1); assert s == 400 and "cannot be sent back" in h
    r, s, h = ask(no, p, "Arrived damaged", files=[("a.png", PNG), ("b.png", PNG)]); assert s == 303, h[-800:]; assert r["state"] == "approved" and len(r["photos"]) == 2 and r["amount"] == 18500 and r["fee"] == 0 and r["shop_pays"] and r["why"] == "We are sorry." and r["contact_id"] == k, r; got(m, f"R{r['id']}")
    w = api("ayesha", "GET", f"/r/returns/{r['id']}"); assert len(w["pictures"]) == 2 and http_("GET", "/m/" + w["pictures"][0]["token"])[1] == PNG, w
    l = "/send-back/r/" + r["code"]; s, h, _ = page(l); assert "22 Industrial Road" in h and f"R{r['id']}" in h and "I have sent it" in h; n = stock("lamp")
    assert page(l, {"act": "sent", "tracking": "TRK-1", "carrier": "Any Post"})[0] == 303 and ret(r["id"])["tracking"] == "TRK-1"; assert "on the way to us" in page(l)[1]
    c, e = api("ayesha", "POST", f"/returns/{r['id']}/arrived", {"restock": True}, ok=False); assert c == 403; api("bilal", "POST", f"/returns/{r['id']}/arrived", {"restock": True, "note": "Box is fine"}); x = ret(r["id"]); assert x["state"] == "arrived" and x["restocked"] and stock("lamp") == n + 1, x
    F = f"/returns/{r['id']}/finish"; refused("amount", F, {"wish": "refund", "way": "Cash"}, "POST"); refused("way", F, {"wish": "refund", "amount": 18500}, "POST")
    with concurrent.futures.ThreadPoolExecutor(4) as t: l4 = list(t.map(lambda _: api("bilal", "POST", F, {"wish": "refund", "amount": 18500, "way": "Bank transfer", "reference": "FT-9"}, ok=False)[0], range(4)))
    assert sorted(l4) == [200, 409, 409, 409], l4; x = ret(r["id"]); assert x["state"] == "done" and x["paid_back"] == 18500, x; assert "18,500 comes back to you (Bank transfer)" in page(l)[1]; norules()
    r, s, h = ask(no, p, q0=2); assert s == 400 and "at most 1" in h; r, s, h = ask(no, p); assert r["state"] == "asked" and r["fee"] == 0, r; api("bilal", "POST", f"/returns/{r['id']}/decide", {"act": "decline"}, ok=False); refused("why", f"/returns/{r['id']}/decide", {"act": "decline"}, "POST", "bilal"); api("bilal", "POST", f"/returns/{r['id']}/decide", {"act": "decline", "why": "The lamp was used."}); got(m, f"R{r['id']}"); assert "The lamp was used." in page("/send-back/r/" + r["code"])[1]

def t_bill():
    """The money of an invoice goes back with a credit note."""
    no, p, k, _ = bought(mail=True); b = api("admin", "POST", "/r/bills", {"title": "Lamp", "contact_id": k, "currency": "PKR", "items": [{"id": "l1", "name": "Arc lamp", "qty": 2, "price": 18500}]})["id"]; api("admin", "POST", f"/bills/{b}/send", {"way": "link"})
    r, _, _ = ask(no, p); api("bilal", "POST", f"/returns/{r['id']}/decide", {"act": "approve"}); api("bilal", "POST", f"/returns/{r['id']}/arrived", {}); l = api("admin", "GET", f"/returns/{r['id']}/bills"); assert [x["id"] for x in l] == [b], l
    api("admin", "POST", f"/returns/{r['id']}/finish", {"wish": "refund", "amount": 18500, "way": "Cash", "bill_id": b}); x = ret(r["id"]); q = one("bills", f"id={x['bill_id']}"); assert q["kind"] == "credit" and float(q["total"]) == 18500 and sql(f"SELECT credited::int FROM bills WHERE id={b}") == "18500", q

def t_exchange():
    no, p, k, _ = bought((("lamp", 1),)); rule(conds=[{"f": "wish", "o": "is", "v": ["exchange"]}], act="approve"); _, s, h = ask(no, p, wish="exchange"); assert s == 400 and "instead" in h; r, s, _ = ask(no, p, wish="exchange", instead="The wool rug"); assert r["state"] == "approved" and r["fee"] == 0, r; norules()
    api("bilal", "POST", f"/returns/{r['id']}/arrived", {}); n = stock("rug"); F = f"/returns/{r['id']}/finish"; refused("new_items", F, {"wish": "exchange"}, "POST"); refused("new_items", F, {"wish": "exchange", "new_items": [{"item_id": C["rug"], "qty": 500}]}, "POST"); assert ret(r["id"])["state"] == "arrived"
    x = api("bilal", "POST", F, {"wish": "exchange", "new_items": [{"item_id": C["rug"], "qty": 1, "price": 0}]}); o = one("chat_orders", f"id={x['new_order_id']}"); assert o["items"][0]["name"] == "Wool rug" and o["status"] == "accepted" and o["contact_id"] == k and o["data"]["address"] == "5 Mall Road" and stock("rug") == n - 1, o; assert f"Your new order is C{o['id']}." in page("/send-back/r/" + r["code"])[1]

def t_credit():
    no, p, k, _ = bought((("lamp", 1),), amount=17000); r, _, _ = ask(no, p, wish="credit"); assert r["amount"] == 17000, r  # a discount on the order counts
    api("bilal", "POST", f"/returns/{r['id']}/decide", {"act": "approve"}); api("bilal", "POST", f"/returns/{r['id']}/arrived", {}); x = api("bilal", "POST", f"/returns/{r['id']}/finish", {"wish": "credit", "amount": 18700}); c = one("coupon_codes", f"code='{x['credit']}'"); assert c and c["contact_id"] == k, (x, c)
    q = one("coupons", f"id={ret(r['id'])['coupon_id']}"); assert q["for_return"] and q["value"] == 18700 and q["worth"] == "amount" and q["days"] == 90, q; assert not any(y["id"] == q["id"] for y in api("admin", "GET", "/r/coupons?size=200")["rows"]); assert x["credit"] in page("/send-back/r/" + r["code"])[1]

def t_keep():
    rput(keep_off=20); rule(conds=[{"f": "wish", "o": "is", "v": ["keep"]}, {"f": "amount", "o": "lt", "v": "5000"}], act="approve"); no, p, k, _ = bought((("lamp", 1),)); r, s, h = ask(no, p, wish="keep"); assert r["state"] == "arrived" and not r["send_back"] and r["amount"] == 3700, r; assert "You can keep the goods" in page("/send-back/r/" + r["code"])[1]
    api("bilal", "POST", f"/returns/{r['id']}/finish", {"amount": 3700, "way": "Cash"}); x = ret(r["id"]); assert x["state"] == "done" and x["wish"] == "keep" and x["paid_back"] == 3700; norules(); rput(keep_off=0); no, p, _, _ = bought((("lamp", 1),)); _, s, _ = ask(no, p, wish="keep"); assert s == 400

def t_limits():
    """Too late, not there yet, too many at once, rules in their order, what a person may."""
    no, p, _, _ = bought(days=20); _, s, h = ask(no, p); assert "This time is over" in h and s == 409, (s, h[-600:]); sql("UPDATE return_reasons SET days=30 WHERE company_id=1 AND name='Arrived damaged'"); r, s, h = ask(no, p, "Arrived damaged", files=[("a.png", PNG)]); assert r, h[-500:]
    no, p, _, _ = bought(days=1, status="sent"); _, s, h = ask(no, p); assert "not arrived yet" in h; api("ayesha", "POST", "/returns", {"order": no, "reason_id": reason("Wrong product"), "wish": "refund", "items": [{"line": 0, "quantity": 1}]}); no, p, _, _ = bought(status="cancelled"); _, s, h = ask(no, p); assert "was cancelled" in h
    no, p, _, _ = bought((("lamp", 1),))
    with concurrent.futures.ThreadPoolExecutor(5) as t: l = [x[1] for x in t.map(lambda _: ask(no, p), range(5))]
    assert sorted(l) == [303, 409, 409, 409, 409] or l.count(303) == 1, l
    rput(fee=350); no, p, _, _ = bought((("lamp", 1),)); rule(conds=[{"f": "before", "o": "gt", "v": "1"}], act="decline", say="Too many returns.", position=0); rule(conds=[], act="approve", position=1); r, _, _ = ask(no, p); assert r["state"] == "approved" and r["fee"] == 350, r; r2 = api("ayesha", "GET", "/returns/order?number=" + no); assert r2["items"][0]["left"] == 0 and r2["late"], r2
    o2 = sql(f"INSERT INTO chat_orders(company_id,contact_id,name,phone,kind,shop_id,status,items,amount,currency,done_at) SELECT company_id,contact_id,name,phone,kind,shop_id,status,items,amount,currency,done_at FROM chat_orders WHERE id={no[1:]} RETURNING id").split()[0]; r, _, _ = ask("C" + o2, p); assert r["state"] == "declined" and r["why"] == "Too many returns.", r; norules(); rput(fee=0)
    assert api("admin@bluebird.test", "POST", f"/returns/{r['id']}/decide", {"act": "approve"}, ok=False)[0] in (403, 404); assert page("/send-back/r/x")[0] == 404

def t_rchat():
    """The AI takes a return in the chat."""
    only(agent("Helper")); no, p, k, c = bought((("lamp", 1),), chat=True); write(p, f"I want to send back {no}, it came too late, a credit is fine"); t = said(c, "The return has the number", 25); r = one("returns", f"order_no='{no}'"); assert r["source"] == "chat" and r["wish"] == "credit" and r["reason"] == "Came too late" and r["conversation_id"] == c and f"R{r['id']}" in t, (t, r)
    write(p, f"send back {no}"); said(c, "There is a return for it"); no, p, k, c = bought((("lamp", 1),), chat=True); write(p, f"I want to send back {no}, it arrived damaged"); t = said(c, "needs a photo", 25); assert "/send-back/" in t and "order=" + no in t, t; q = person(); d = write(q, f"send back {no}"); said(d, "has no order with this number"); only([0])
    api("bilal", "POST", f"/returns/{r['id']}/decide", {"act": "approve"}); wait("the message in the chat", lambda: any("22 Industrial" in m["body"] or "/send-back/r/" + r["code"] in json.dumps(m) for m in outs(r["conversation_id"])[-2:]))

def t_time():
    """A reminder in the middle of the time, and the end when nothing came."""
    no, p, _, _ = bought((("lamp", 1),)); r, _, _ = ask(no, p); i = r["id"]; api("bilal", "POST", f"/returns/{i}/decide", {"act": "approve"}); return_tick(i, 8); wait("reminded", lambda: ret(i)["reminded_at"], 45); got(f"r{p}@shop.test", f"R{i}"); assert ret(i)["state"] == "approved"; return_tick(i, 15); assert is_("return", i, "cancelled", 45)["history"][-1]["text"] == "The goods were never sent."
def return_tick(i, days): sql(f"UPDATE returns SET decided_at=now()-interval '{days} days' WHERE id={i}")

def t_api():
    k = hook_key(); no, p, c, _ = bought((("lamp", 2),)); s, e = v1(k, "POST", "/returns", {"order": no, "reason": "Nope", "wish": "refund"}); assert s == 400 and e["error"]["field"] == "reason", e; s, x = v1(k, "POST", "/returns", {"order": no, "reason": "does not fit", "wish": "refund"}); assert s == 200 and x["items"][0]["quantity"] == 2 and x["amount"] == 37000 and x["link"], x
    i = x["return_id"]; api("bilal", "POST", f"/returns/{i}/decide", {"act": "approve"}); s, x = v1(k, "POST", f"/returns/R{i}/arrived", {"restock": True}); assert s == 200 and x["state"] == "arrived", x; assert v1(k, "GET", f"/returns/r{i}")[1]["state"] == "arrived" and v1(k, "GET", "/returns/R999999")[0] == 404; s, d = v1(k, "GET", f"/data/returns?limit=3&after={i-1}"); assert s == 200 and no in json.dumps(d), d
    r = api("admin", "GET", "/reports/customer-returns?days=30"); assert any(x["name"] == "Arc lamp" for x in r["products"]) and any(x["name"] == "Does not fit" for x in r["reasons"]) and r["series"], r

def t_call():
    """Nobody answers the message, so the customer is called with a real call; the answer reaches the courier. Needs Asterisk and tests/world/up.sh."""
    if "asterisk" in BASE or sql("SELECT count(*) FROM extensions") == "0" or not any(l for l in http_("GET", "/healthz")[1].decode().split(",") if '"asterisk":true' in l): print("   no Asterisk here, left out"); return
    path = api("admin", "POST", "/r/order_paths", {"name": "Bring it again?", "occasion": "undelivered", "act": "call", "position": -10})["id"]; put(call_on=True, call_minutes=0)
    try:
        for end, choice, said_ in (("43", "again", "RE-ATTEMPT"), ("44", "refuse", "RETURN")):
            n, p, c = failed(chat=False, phone=f"92301{next(seq) + int(time.time()) % 90000:05d}{end}"); x = wait("the call", lambda: (y := case(n)).get("call_id") and y, 30); assert "call" in x["ways"] and one("orders", f"id={x['call_id']}")["kind"] == "undelivered", x
            x = is_("case", n, "sent", 90); assert x["choice"] == choice and x["by_way"] == "call" and told()[-1]["action"] == said_, x; print("   ", end, choice, sql(f"SELECT status FROM orders WHERE id={x['call_id']}"))
    finally: put(call_on=False, call_minutes=120); api("admin", "DELETE", f"/r/order_paths/{path}")

def t_account():
    """In the customer account: what waits for an answer, and sending something back without proving who one is."""
    import account as A
    class Us: code, me = "ret-" + uuid.uuid4().hex[:8], "admin"; do = staticmethod(lambda m, p, d=None, ok=True: api("admin", m, p, d, ok))
    A.put(Us, parts=["orders"]); no, p, k, _ = bought((("lamp", 1),)); w = A.Web(Us).login(f"r{p}@shop.test"); s, h = w.my("orders"); u = "/send-back/" + sql("SELECT code FROM return_setup WHERE company_id=1") + "?order=" + no; assert s == 200 and "Send something back" in h and u in h, h[-1500:]
    s, h = w.go("GET", u); assert s == 200 and "Arc lamp" in h and "← My account" in h, h[-800:]; s, h = w.go("POST", u, {"act": "send", "order": no, "proof": "", "q0": 1, "reason": reason("Does not fit"), "wish": "refund"}); assert s == 303, h[-500:]; h = w.my("orders")[1]; assert "we look at the request" in h and "See the return" in h
    s, h = w.go("GET", u.split("=")[0] + "=" + bought()[0]); assert "Find my order" in h and "Arc lamp" not in h  # not the order of somebody else
    n = f"FC-8{next(seq):07d}"; move(n, "In Transit"); o = bought((("rug", 1),), status="sent")[0]; sql(f"UPDATE chat_orders SET contact_id={k},tracking='{n}' WHERE id={o[1:]}"); api("ayesha", "POST", "/parcels", {"rows": [{"number": n, "order": o, "phone": "+" + p}]}); sql(f"UPDATE parcels SET order_id={o[1:]} WHERE number='{n}'"); state(n, "on_way"); fail(n); h = w.my("orders")[1]; assert "When should it come again?" in h and "/parcel/" + case(n)["code"] in h, h[-2500:]

def t_erase():
    """What belongs to a person goes with the person."""
    no, p, k, _ = bought((("lamp", 1),)); r, _, _ = ask(no, p, "Arrived damaged", files=[("a.png", PNG)]); i = r["photos"][0]; keep, drop = api("admin", "POST", "/r/contacts", {"name": "Twin", "phone": "+" + person()})["id"], k; api("admin", "POST", "/contacts/merge", {"keep": keep, "drop": drop}); assert ret(r["id"])["contact_id"] == keep
    h = json.dumps(api("admin", "GET", f"/contacts/{keep}/timeline")); assert f"Return R{r['id']}" in h, h[:400]
    import privacy as P; n = api("admin", "POST", "/data-requests", {"kind": "delete", "contacts": [keep]})["id"]; d = P.req(n); assert any("return is not finished" in w["text"] for w in d["waits"]) and {x["key"]: x["n"] for x in d["holds"]}.get("returns") == 1, d
    tok = sql(f"SELECT token FROM media_files WHERE id={i}"); assert http_("GET", "/m/" + tok)[0] == 200; api("admin", "POST", f"/returns/{r['id']}/cancel", {"why": "Changed"}); api("admin", "POST", f"/data-requests/{n}/erase", {"word": "DELETE", "anyway": True}); d = P.settle(n)["request"]; assert d["status"] == "done" and not d["job_error"], d
    x = ret(r["id"]); assert x["name"] == x["phone"] == x["email"] == x["words"] == "" and x["photos"] == [] and not x["contact_id"] and http_("GET", "/m/" + tok)[0] == 404, x

if __name__ == "__main__":
    t0 = time.time(); prepare(); print("prepared", round(time.time() - t0)); bad = 0
    for n in [a for a in sys.argv[1:]] or [k[2:] for k in list(globals()) if k.startswith("t_")]:
        t0 = time.time()
        try: globals()["t_" + n](); print(f"PASS {n:12} {time.time() - t0:4.0f}s  {(globals()['t_' + n].__doc__ or '').strip().splitlines()[0] if globals()['t_' + n].__doc__ else ''}", flush=True)
        except Exception as e: bad += 1; import traceback; l = [f for f in traceback.extract_tb(e.__traceback__) if "returns.py" in f.filename][-1]; print(f"FAIL {n}: {type(e).__name__}: {str(e)[:900]}\n     line {l.lineno}, column {l.colno}: {(l.line or '')[max(0, (l.colno or 0) - 60):(l.colno or 0) + 160]}", flush=True)
    sys.exit(bad > 0)
