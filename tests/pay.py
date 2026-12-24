#!/usr/bin/env python3
"""Payment links: every way to pay, orders that wait for the money, receipts, late and double payments, shops that hear of it, the API.
Needs metamock :9100, aimock :9200, shopmock :9300 and paymock :9400."""
import html, json, re, sys, time, urllib.error, urllib.parse, urllib.request
from concurrent.futures import ThreadPoolExecutor
import shops as S
from shops import DETAILS, FIELDS, U, agent, api, http_, only, order, outs, person, press, said, seal, shop, shops, sql, svc, wait, write, last
from live import BASE
def gate(path, data=None): return json.loads(urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:9400" + path, json.dumps(data).encode() if data is not None else None)).read())
class Stay(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a): return None
web = urllib.request.build_opener(Stay)
def page(url, form=None):
    """status, text, where it leads"""
    try: r = web.open(urllib.request.Request(url, urllib.parse.urlencode(form).encode() if form is not None else None), timeout=30)
    except urllib.error.HTTPError as e: r = e
    return r.status if hasattr(r, "status") else r.code, html.unescape(r.read().decode()), r.headers.get("Location") or ""
def pay(where): return json.loads(sql(f"SELECT coalesce((SELECT row_to_json(p) FROM payments p WHERE company_id=1 AND {where} ORDER BY id DESC LIMIT 1),'{{}}')"))
HOME = BASE.replace("127.0.0.1", "localhost")  # PUBLIC_URL
def link(p): return f"{HOME}/pay/{p['code']}"
def money(p, **k): gate("/_pay", {"code": p["code"], **k})
def soon(p): sql(f"UPDATE payment_tries SET look_at=now() WHERE payment_id={p['id']}")
RECIPE = {"method": "POST", "url": "http://127.0.0.1:9400/v1/links", "body": '{"amount":{{amount}},"currency":"{{currency}}","reference":"{{code}}","description":"{{about}}","customer":{"name":"{{name}}","email":"{{email}}"},"back":"{{return_url}}","hook":"{{hook_url}}"}', "id_path": "data.id", "link_path": "data.links.1.href",
          "check_url": "http://127.0.0.1:9400/v1/links/{{id}}", "state_path": "data.state", "paid": ["paid"], "closed": ["EXPIRED"], "amount_path": "data.received", "small_units": True, "hours": 24}
FORM = {**RECIPE, "url": "http://127.0.0.1:9400/form/links", "body": "amount={{amount}}&currency={{currency}}&reference={{code}}&email={{email}}&note={{about}}", "check_url": "http://127.0.0.1:9400/form/links/{{id}}", "small_units": False, "needs_email": True}
way = {}

def prepare():
    S.prepare(); gate("/_reset", {}); sql("DELETE FROM payments WHERE company_id=1; DELETE FROM pay_methods WHERE company_id=1"); S.TESTS[0]()

def t_ways():
    R = "/r/pay_methods"
    c, e = api("admin", "POST", "/r/chat_services", {"name": "Early", "kind": "order", "fields": FIELDS, "shop_ids": [shops["api"]], "pay": "always"}, ok=False); assert c == 400 and e["error"]["field"] == "pay", e
    for d, field in (({"kind": "stripe"}, "credentials"), ({"kind": "gold"}, "kind"), ({"kind": "transfer"}, "details"), ({"kind": "service", "recipe": {**RECIPE, "url": "pay.test/x"}}, "url"), ({"kind": "service", "recipe": {**RECIPE, "url": "https://{{name}}.test/x"}}, "url"),
                     ({"kind": "service", "recipe": {**RECIPE, "body": '{"a":{{currency}}}'}}, None), ({"kind": "service", "recipe": {**RECIPE, "body": '{"a":'}}, "body"), ({"kind": "service", "recipe": {**RECIPE, "paid": []}}, "paid"), ({"kind": "transfer", "details": "x", "currencies": ["rupees"]}, "currencies")):
        c, e = api("admin", "POST", R, {"name": "Wrong " + U, **d}, ok=False); assert c == 400 and (field is None or e["error"].get("field") == field), (d, e)
    way["card"] = api("admin", "POST", R, {"name": "Dev Pay", "kind": "service", "credentials": "Authorization: Bearer nope", "recipe": RECIPE, "hint": "Cards"})["id"]
    c, e = api("admin", "POST", f"/pay/methods/{way['card']}/check", {"amount": 10, "currency": "PKR"}, ok=False); assert c == 502 and "Invalid API key" in e["error"]["message"], e
    assert "Invalid API key" in api("admin", "GET", f"{R}/{way['card']}")["last_error"]
    api("admin", "PATCH", f"{R}/{way['card']}", {"credentials": "Authorization: Bearer pay-key"}); r = api("admin", "POST", f"/pay/methods/{way['card']}/check", {"amount": 10, "currency": "pkr"}); assert r["link"].startswith("http://127.0.0.1:9400/open/"), r
    way["form"] = api("admin", "POST", R, {"name": "Dollar cards", "kind": "service", "credentials": "Authorization: Basic user:pass", "recipe": FORM, "currencies": ["usd"], "position": 1})["id"]
    assert api("admin", "POST", f"/pay/methods/{way['form']}/check", {"amount": 10, "currency": "USD", "email": "a@b.test"})["id"]
    way["bank"] = api("admin", "POST", R, {"name": "Bank transfer", "kind": "transfer", "details": "Meezan Bank\nPK00MEZN0001", "currencies": ["PKR"], "position": 2})["id"]
    x = api("admin", "GET", f"{R}/{way['form']}"); assert x["currencies"] == ["USD"] and x["ready"] and "user:pass" not in json.dumps(x) and x["last_error"] == "", x
    assert api("ayesha", "GET", R, ok=False)[0] == 200 and api("ayesha", "POST", R, {"name": "x", "kind": "transfer", "details": "x"}, ok=False)[0] == 403
    assert not next((k for k in api("admin", "GET", "/pay/kinds") if "recipe" in k), None)

def service(name, **k):
    i = api("admin", "POST", "/r/chat_services", {"name": f"{name} {U} {next(S.PEOPLE)}", "kind": "order", "about": "Sell.", "fields": FIELDS, "shop_ids": [shops["api"]], "max_qty": 5, "cancel_minutes": 60, **k})["id"]; only(agent(name, service_ids=[i])); return i
def buy(extra=""):
    p = person(); c = write(p, "I want 1 x leather belt", name="Rabia"); said(c, "Please tell me"); write(p, DETAILS + extra); said(c, "Total:"); press(p, c); return p, c

def t_pay_first():
    service("Prepaid", pay="always", pay_method_ids=[way["card"]], pay_text="Pay {{pay_amount}} for {{number}}, {{name}}.", paid_text="Got {{paid}}.")
    p, c = buy(); t = said(c, "Pay PKR 1,300"); o = order(c); x = pay(f"order_id={o['id']}"); n = len(shop("/_state")["plain"]["orders"])
    assert o["push"] == "held" and x["status"] == "open" and x["amount"] == 1300 and not any("placed" in m["body"] for m in outs(c)), (o, x)
    b = last("1000001/messages")["body"]["interactive"]; assert b["type"] == "cta_url" and b["action"]["parameters"]["url"] == link(x), b
    code, body, _ = page(link(x)); assert code == 200 and "Leather Belt" in body and "PKR 1,300" in body and "Bank transfer" not in body, body
    assert not [l for l in gate("/_state")["links"].values() if l["code"] == x["code"]], "a preview makes no link"
    code, _, to = page(link(x) + "/go", {"way": way["card"]}); assert code == 303 and to.startswith("http://127.0.0.1:9400/open/"), (code, to)
    assert page(link(x) + "/go", {"way": way["card"]})[2] == to, "the same link again"
    l = [l for l in gate("/_state")["links"].values() if l["code"] == x["code"]]; assert len(l) == 1 and l[0]["amount"] == 130000 and "email" not in l[0]["in"]["customer"] and l[0]["in"]["back"] == link(x) + "/back", l
    assert "Waiting for your payment" in page(link(x) + "/back")[1]; assert order(c)["push"] == "held"
    write(p, "where is my order"); said(c, "not paid yet")
    money(x); 
    with ThreadPoolExecutor(8) as ex: assert any("Paid. Thank you" in r[1] for r in ex.map(lambda _: page(link(x) + "/back"), range(8)))
    said(c, "Got PKR 1,300"); o = wait("in the shop", lambda: (y := order(c))["push"] == "done" and y); assert o["paid"] == 1300 and o["paid_told"] == 1300, o
    so = shop("/_state")["plain"]["orders"]; assert len(so) == n + 1 and so[o["external_id"]]["info"]["paid"] == 1300, so
    assert sum("Got PKR" in m["body"] for m in outs(c)) == 1; write(p, "where is my order"); said(c, ", paid")
    assert "Paid. Thank you" in page(link(x))[1] and page(link(x) + "/go", {"way": way["card"]})[2] == "/pay/" + x["code"]
    # the hook of the service is a hint only: it cannot say that something is paid
    p, c = buy(); said(c, "Pay PKR"); x = pay(f"conversation_id={c}"); page(link(x) + "/go", {"way": way["card"]}); h = sql(f"SELECT hook FROM pay_methods WHERE id={way['card']}"); e = sql(f"SELECT external_id FROM payment_tries WHERE payment_id={x['id']}")
    lie = lambda: http_("POST", f"/pay-hook/{h}", {"id": e, "state": "paid"}, {"Content-Type": "application/json"}); assert http_("POST", "/pay-hook/abc", {"id": e}, {"Content-Type": "application/json"})[0] == 404
    lie(); time.sleep(1); assert pay(f"id={x['id']}")["status"] == "open"; money(x); lie(); wait("paid through the hook", lambda: pay(f"id={x['id']}")["status"] == "paid", 8)
    # less than asked is not paid
    p, c = buy(); said(c, "Pay PKR"); x = pay(f"conversation_id={c}"); page(link(x) + "/go", {"way": way["card"]}); money(x, amount=5000); page(link(x) + "/back"); y = pay(f"id={x['id']}"); assert y["status"] == "check" and "Only PKR 50" in y["problem"] and order(c)["push"] == "held", y
    # nobody comes back from the page: the money is found anyway
    p, c = buy(); said(c, "Pay PKR"); x = pay(f"conversation_id={c}"); page(link(x) + "/go", {"way": way["card"]}); money(x); soon(x); wait("found by itself", lambda: pay(f"id={x['id']}")["status"] == "paid", 15)

def t_not_paid():
    service("Prepaid", pay="always", pay_method_ids=[way["card"]], pay_minutes=60, pay_remind=20)
    p, c = buy(); said(c, "We start as soon as"); o = order(c); x = pay(f"conversation_id={c}"); sql(f"UPDATE payments SET remind_at=now() WHERE id={x['id']}"); said(c, "is still open", 15)
    gate("/_next", {"status": 503}); r = page(link(x) + "/go", {"way": way["card"]}); assert r[0] == 409 and "does not work at the moment" in r[1], r
    page(link(x) + "/go", {"way": way["card"]}); sql(f"UPDATE payments SET expires_at=now() WHERE id={x['id']}"); said(c, "was not paid in time", 15); o = order(c); assert o["status"] == "cancelled" and pay(f"id={x['id']}")["status"] == "expired" and "time to pay is over" in page(link(x))[1], o
    # the money comes after that: nothing is ordered, a person hears of it
    money(x); soon(x); y = wait("late money", lambda: (z := pay(f"id={x['id']}"))["status"] == "paid" and z, 15); y = wait("a problem", lambda: (z := pay(f"id={x['id']}"))["problem"] and z); assert "cancelled before" in y["problem"] and order(c)["push"] != "done", y
    # the customer cancels: the link is over
    p, c = buy(); said(c, "We start"); x = pay(f"conversation_id={c}"); write(p, f"cancel C{order(c)['id']}"); said(c, "ancelled"); assert pay(f"id={x['id']}")["status"] == "cancelled"
    # two ways are paid: one counts, the other is told to people
    p, c = buy(); said(c, "We start"); x = pay(f"conversation_id={c}"); page(link(x) + "/go", {"way": way["card"]}); sql(f"UPDATE payment_tries SET created_at=now()-interval '1 hour' WHERE payment_id={x['id']}"); page(link(x) + "/go", {"way": way["card"]})
    money(x, n=0); money(x, n=1); page(link(x) + "/back"); y = wait("twice", lambda: (z := pay(f"id={x['id']}"))["problem"] and z); assert "Paid twice" in y["problem"] and order(c)["paid"] == 1300, y
    # paid, then cancelled by the team
    api("admin", "POST", f"/chat-orders/{order(c)['id']}/state", {"status": "cancelled"}); assert "Give the money back" in pay(f"id={x['id']}")["problem"]
    r = api("bilal", "POST", f"/payments/{x['id']}/returned", {"reference": "R-1"}); assert pay(f"id={x['id']}")["status"] == "returned" and order(c)["paid"] == 0

def t_transfer():
    service("Choice", pay="choice", pay_answers=["Bank transfer"], pay_method_ids=[way["bank"]], pay_first=False, pay_part=50, fields=FIELDS + [{"key": "payment", "label": "Payment", "kind": "choice", "required": True, "options": ["Cash on delivery", "Bank transfer"]}])
    p, c = buy(", Payment: Cash on delivery"); said(c, "is placed"); assert not pay(f"conversation_id={c}")
    p, c = buy(", Payment: Bank transfer"); said(c, "is placed"); t = said(c, "PK00MEZN0001"); assert "PKR 650" in t, t
    x = pay(f"conversation_id={c}"); o = order(c); assert x["amount"] == 650 and o["push"] == "done"
    write(p, "", typ="image", image={"id": "777001", "mime_type": "image/png"}); y = wait("receipt", lambda: (z := pay(f"id={x['id']}"))["status"] == "check" and z); assert y["proof_id"], y; said(c, "I see your picture")
    write(p, "I paid, where is my order"); said(c, "the team checks")
    assert api("ayesha", "POST", f"/payments/{x['id']}/paid", {}, ok=False)[0] == 403
    api("bilal", "POST", f"/payments/{x['id']}/not-paid", {}); said(c, "could not find your payment"); assert pay(f"id={x['id']}")["status"] == "open"
    r = page(link(x) + "/sent", {"way": way["bank"], "reference": "TRX <b>9</b>"}); assert r[0] == 303 and pay(f"id={x['id']}")["reference"] == "TRX <b>9</b>" and "We are checking" in page(link(x))[1]
    api("bilal", "POST", f"/payments/{x['id']}/paid", {"reference": "TRX-9"}); said(c, "we have your payment of PKR 650"); y = pay(f"id={x['id']}"); assert y["status"] == "paid" and y["paid_by"] and order(c)["paid"] == 650, y
    assert api("bilal", "POST", f"/payments/{x['id']}/paid", {}, ok=False)[0] == 409 and order(c)["paid"] == 650
    write(p, "where is my order"); said(c, "PKR 650 paid, the rest is open")
    # the customer asks for the rest: only the part the company asks for counts
    write(p, "how can i pay"); time.sleep(3); assert sql(f"SELECT count(*) FROM payments WHERE conversation_id={c}") == "1"

def t_shops_hear():
    for k, sh in (("shopify", "shopify"), ("woocommerce", "woo"), ("api", "plain")):
        service("Later " + k, pay="always", pay_first=False, pay_method_ids=[way["card"]], shop_ids=[shops[k]]); p, c = buy(); said(c, "You can pay"); said(c, "is placed"); o = order(c); x = pay(f"conversation_id={c}"); assert o["push"] == "done" and not shop("/_state")[sh]["orders"][o["external_id"]].get("paid")
        page(link(x) + "/go", {"way": way["card"]}); money(x); page(link(x) + "/back"); wait(k + " knows", lambda: shop("/_state")[sh]["orders"][o["external_id"]].get("paid"), 15); wait("told", lambda: order(c)["paid_told"] == order(c)["paid"] > 0)
        service("First " + k, pay="always", pay_method_ids=[way["card"]], shop_ids=[shops[k]]); p, c = buy(); said(c, "We start"); x = pay(f"conversation_id={c}"); page(link(x) + "/go", {"way": way["card"]}); money(x); page(link(x) + "/back"); o = wait("done", lambda: (y := order(c))["push"] == "done" and y)
        i = shop("/_state")[sh]["orders"][o["external_id"]]["info"]; assert {"shopify": i.get("financialStatus") == "PAID", "woo": i.get("set_paid") is True, "plain": i.get("paid") == x["amount"]}[sh], i

def t_agent():
    service("Asks", pay="always", pay_first=False, pay_method_ids=[way["card"]], pay_minutes=30); p, c = buy(); said(c, "You can pay"); x = pay(f"conversation_id={c}")
    write(p, "how can i pay"); said(c, "Please pay PKR 1,300"); assert pay(f"conversation_id={c}")["id"] == x["id"], "the same payment"
    api("ayesha", "POST", f"/payments/{x['id']}/cancel", {}); write(p, "how can i pay again"); y = wait("a new one", lambda: (z := pay(f"conversation_id={c}"))["id"] != x["id"] and z); assert y["amount"] == 1300 and y["status"] == "open", y

def t_people():
    p = person(); c = write(p, "hello"); n = len(outs(c))
    for d, f in (({"amount": 0, "currency": "PKR"}, "amount"), ({"amount": 5, "currency": "rupees"}, "currency"), ({"amount": 5.5, "currency": "JPY"}, "amount")):
        r, e = api("ayesha", "POST", "/payments", d, ok=False); assert r == 400 and e["error"]["field"] == f, e
    r = api("ayesha", "POST", "/payments", {"conversation_id": c, "amount": 2500, "currency": "PKR", "about": "Repair", "send": True, "minutes": 60}); said(c, "PKR 2,500 for Repair"); x = pay(f"id={r['id']}"); b = page(r["url"])[1]; assert "Dev Pay" in b and "Bank transfer" in b and "Dollar cards" not in b and x["user_id"] and x["name"], (b, x)
    api("ayesha", "POST", f"/payments/{x['id']}/send", {}); d = api("ayesha", "GET", f"/payments/{x['id']}"); assert d["url"] == r["url"]
    r = api("ayesha", "POST", "/payments", {"amount": 12.5, "currency": "USD", "about": "Fee", "name": "Ann"}); b = page(r["url"])[1]; assert "Your email address" in b and "PKR" not in b
    assert page(r["url"] + "/go", {"way": way["form"], "email": "nope"})[0] == 409; assert page(r["url"] + "/go", {"way": way["bank"]})[0] == 409; z = page(r["url"] + "/go", {"way": way["form"], "email": "ann@b.test"}); assert z[0] == 303, z
    x = pay(f"id={r['id']}"); l = [l for l in gate("/_state")["links"].values() if l["code"] == x["code"]][0]; assert l["amount"] == "12.5" and l["in"]["email"] == "ann@b.test" and l["in"]["note"] == "Fee", l
    gate("/_pay", {"code": x["code"], "amount": 12.5}); api("ayesha", "POST", f"/payments/{x['id']}/look", {}); assert pay(f"id={x['id']}")["status"] == "paid"
    assert api("ayesha", "POST", f"/payments/{x['id']}/send", {}, ok=False)[0] == 409 and page(f"{BASE}/pay/none")[0] == 404
    for who in ("zari",): assert api(who, "POST", f"/payments/{x['id']}/look", {}, ok=False)[0] in (403, 404), who
    t = api("bilal", "GET", "/reports/payments?range=today"); assert t["totals"]["paid"] >= 5 and t["totals"]["amount"] > 0 and t["methods"] and t["people"] and t["series"], t
    o = api("ayesha", "GET", "/r/payments?limit=5"); assert o["rows"][0]["code"] and "credentials" not in json.dumps(o), o

def t_api():
    k = api("admin", "POST", "/r/api_keys", {"name": "Pay " + U, "scopes": ["payments", "data"]}); H = {"Authorization": "Bearer " + (k.get("key") or k.get("secret")), "Content-Type": "application/json"}
    c, b = http_("POST", "/v1/payments", {"amount": 900, "currency": "PKR", "about": "Order 77", "name": "Omar"}, H); b = json.loads(b) if isinstance(b, (str, bytes)) else b; assert c == 200 and b["status"] == "open" and b["url"].startswith(HOME + "/pay/"), b
    c, g = http_("GET", f"/v1/payments/{b['id']}", None, H); assert c == 200; c, g = http_("GET", "/v1/data/payments", None, H); assert c == 200 and b"Order 77" in g, g
    c, g = http_("POST", "/v1/payments", {"amount": 900, "currency": "EUR"}, {**H, "Authorization": "Bearer sk_no"}); assert c == 401
    other = sql("SELECT coalesce(max(id),0) FROM chat_orders WHERE company_id<>1"); c, g = http_("POST", "/v1/payments", {"order_id": int(other) or 999999, "amount": 5, "currency": "PKR"}, H); assert c == 404, g

TESTS = [t_ways, t_pay_first, t_not_paid, t_transfer, t_shops_hear, t_agent, t_people, t_api]
if __name__ == "__main__":
    bad = 0; prepare(); want = sys.argv[1:]
    for t in TESTS:
        if want and t.__name__[2:] not in want and t is not t_ways: continue
        at = time.time()
        try: t(); print(f"ok   {t.__name__[2:]} ({time.time() - at:.0f}s)", flush=True)
        except Exception as e: bad += 1; print(f"FAIL {t.__name__[2:]}: line {e.__traceback__.tb_next.tb_lineno} {type(e).__name__} {str(e)[:900]}", flush=True)
    sys.exit(bad > 0)
