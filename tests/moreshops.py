#!/usr/bin/env python3
"""Magento and Daraz: signing in, products, prices with a time, new orders that we fetch, results that go back, coupons of Magento, rights.
Needs tests/shopmock.py :9300. Orders that are called need tests/world/up.sh; here they are only taken in. Usage: python3 tests/moreshops.py [case...]"""
import json, sys, time, urllib.parse
from live import api, http_, sql, wait, tokens
from shops import shop
from points import Own
import mail
B = "http://127.0.0.1:9300/"; X = int(time.time()) % 1000000; n = [0]; MAGE = "ckey:csecret:mtoken:msecret"
def one(q): return json.loads(sql(q) or "null")
def oid(): n[0] += 1; return str(X * 100 + n[0])
def made(sh, i, **more): return shop("/_order", {"shop": sh, "id": i, "more": more})
def change(sh, i, **k): shop("/_set", {"shop": sh, "orders": {i: {"up": time.time(), **k}}})
def state(sh, i): return shop("/_state")[sh]["orders"][i]
def order(store, i): return one(f"SELECT row_to_json(o) FROM orders o WHERE store_id={store} AND external_id='{i}'")
A = {"firstname": "Rabia", "lastname": "Khan", "telephone": "0300 555 1234", "street": ["House 5", "Mall Road"], "city": "Lahore", "region": "Punjab", "country_id": "PK", "postcode": "54000"}
def sign(kind, i, code="good-code", who=None):
    do = who or (lambda *a, **k: api("admin", *a, **k)); u = do("POST", f"/shop-sign/{kind}/{i}/sign-in", {})["url"]; q = dict(urllib.parse.parse_qsl(urllib.parse.urlparse(u).query)); assert q["client_id"] == "dapp" and q["redirect_uri"].endswith("/hooks/daraz") and q["state"].startswith("shop-"), u
    c, b = http_("GET", f"/hooks/daraz?state={q['state']}&code={code}"); return do("POST", "/shop-sign/finish", {"state": q["state"], "code": code}, ok=False), q["state"]
def store(platform, base, creds, **k): return api("admin", "POST", "/r/stores", {"name": f"T {platform} {X}", "platform": platform, "base_url": B + base, "credentials": creds, **k})["id"]
def decide(i, st): return api("admin", "PATCH", f"/r/orders/{i}", {"status": {"confirm": "confirmed", "cancel": "cancelled"}[st]})

def t_magento_orders():
    old = oid(); made("mage", old, ship=A, total=900, at=time.time() - 7200)
    c, e = api("admin", "POST", "/r/stores", {"name": "x", "platform": "magento"}, ok=False); assert c == 400 and e["error"]["field"] == "base_url", e
    s = store("magento", "mage", MAGE + "no"); c, e = api("admin", "POST", f"/stores/{s}/read", {}, ok=False); assert c == 502 and "refused the key" in e["error"]["message"], e
    api("admin", "PATCH", f"/r/stores/{s}", {"credentials": MAGE}); r = api("admin", "POST", f"/stores/{s}/read", {}); assert "mage.shop.test" in r["text"] and r["orders"] == 0 and not order(s, old), r
    i, j, k = oid(), oid(), oid(); made("mage", i, ship=A, total=2590, lines=[["102", "102", 2]], email="r@buyer.test", coupon="WELCOME"); made("mage", j, ship=A, total=100, method="checkmo"); made("mage", k, ship={**A, "telephone": ""}, total=50)
    r = api("admin", "POST", f"/stores/{s}/read", {}); assert r["orders"] == 1, r
    o = order(s, i); assert (o["number"], o["customer_name"], o["phone"], o["amount"], o["currency"], o["city"], o["email"]) == (i.zfill(9), "Rabia Khan", "923005551234", 2590, "PKR", "Lahore", "r@buyer.test") and "House 5" in o["address"] and [(x["name"], x["qty"]) for x in o["items"]] == [("Leather Belt", 2)], o
    assert not order(s, j) and not order(s, k) and one(f"SELECT no_phone FROM stores WHERE id={s}") == 1
    assert api("admin", "POST", f"/stores/{s}/read", {})["orders"] == 0 and one(f"SELECT no_phone FROM stores WHERE id={s}") == 1, "nothing is taken or counted twice"
    # the shop is told what the customer said
    decide(o["id"], "confirm"); wait("note", lambda: any("confirmed" in x for x in state("mage", i).get("comments", [])), 20)
    m = oid(); made("mage", m, ship=A, total=10); api("admin", "POST", f"/stores/{s}/read", {}); o = order(s, m); decide(o["id"], "cancel"); wait("cancelled there", lambda: state("mage", m)["status"] == "cancelled" and state("mage", m).get("comments"), 20)
    m = oid(); made("mage", m, ship=A, total=10); api("admin", "POST", f"/stores/{s}/read", {}); o = order(s, m); change("mage", m, status="cancelled"); api("admin", "POST", f"/stores/{s}/read", {}); assert order(s, m)["status"] == "cancelled" and order(s, m)["decided_by"] == "shop"
    m = oid(); made("mage", m, ship=A, total=10); api("admin", "POST", f"/stores/{s}/read", {}); o = order(s, m); api("admin", "PATCH", f"/r/orders/{o['id']}", {"address": "House 77, Canal View", "city": "Multan"}); wait("new address", lambda: state("mage", m)["ship"]["city"] == "Multan" and state("mage", m)["ship"]["street"] == ["House 77, Canal View"], 20); assert state("mage", m)["ship"]["telephone"] == A["telephone"]
    # by itself, without anybody who presses
    m = oid(); made("mage", m, ship=A, total=10); sql(f"UPDATE stores SET read_due_at=now() WHERE id={s}"); wait("read by itself", lambda: order(s, m), 25)
    # more than one page
    l = [oid() for _ in range(60)]
    for m in l: made("mage", m, ship=A, total=10)
    assert api("admin", "POST", f"/stores/{s}/read", {})["orders"] == 60; api("admin", "DELETE", f"/r/stores/{s}")

def t_magento_token():
    s = store("magento", "mage", "mtoken"); assert "Connected" in api("admin", "POST", f"/stores/{s}/read", {})["text"]; api("admin", "DELETE", f"/r/stores/{s}")

def t_magento_special():
    shop("/_set", {"goods": {"102": {"special": 950}}}); s = api("admin", "POST", "/r/chat_shops", {"name": f"Sale {X}", "platform": "magento", "base_url": B + "mage", "credentials": MAGE})["id"]; api("admin", "POST", f"/chat-shops/{s}/sync", {})
    wait("products", lambda: sql(f"SELECT sync_state FROM chat_shops WHERE id={s}") == "ready" and sql(f"SELECT count(*) FROM shop_items WHERE shop_id={s}") == "3", 30); r = {x["name"]: x for x in one(f"SELECT json_agg(i) FROM shop_items i WHERE shop_id={s}")}
    assert (r["Leather Belt"]["price"], r["Leather Belt"]["old_price"], r["Leather Belt"]["category"], r["Leather Belt"]["url"], r["Leather Belt"]["image"]) == (950, 1200, "Belts", B + "mage/be-1.html", "https://mage.shop.test/media/catalog/product/102.jpg"), r["Leather Belt"]
    assert [v["name"] for v in r["Cotton Shirt"]["variants"]] == ["M / Blue", "L / Blue", "L / White"] and not r["Wool Scarf"]["available"], r
    # coupons: one rule for all codes that end on the same day
    ks = [api("admin", "POST", "/r/contacts", {"name": f"Buyer {i}", "phone": f"92302{X:06d}{i}"})["id"] for i in range(2)]
    c = api("admin", "POST", "/r/coupons", {"name": f"Mage {X}", "value": 10, "shop_id": s, "worth": "percent", "days": 7, "min_amount": 1000})["id"]
    codes = [api("admin", "POST", f"/coupons/{c}/give", {"contact_id": k})["code"] for k in ks]; M = shop("/_state")["mage"]; mine = [M["coupons"][x.lower()] for x in codes]
    assert len({x["rule_id"] for x in mine}) == 1 and mine[0]["usage_limit"] == 1 and mine[0]["rule"]["simple_action"] == "by_percent" and mine[0]["rule"]["discount_amount"] == 10 and mine[0]["rule"]["condition"]["conditions"][0]["value"] == "1000" and mine[0]["rule"]["to_date"], mine
    shop("/_set", {"goods": {"102": {"special": None}}}); api("admin", "DELETE", f"/r/coupons/{c}"); api("admin", "DELETE", f"/r/chat_shops/{s}")

def t_daraz_orders():
    mail.clean(); mail.platform()
    d = api("admin", "GET", "/daraz"); assert {"Pakistan", "Bangladesh"} <= {p["name"] for p in d["places"]} and d["back"].endswith("/hooks/daraz"), d
    s = store("daraz", "daraz", "dapp:wrong"); i = oid(); made("daraz", i, phone="03005557777", name="Sana Mir")
    c, e = api("admin", "POST", f"/stores/{s}/read", {}, ok=False); assert c == 502 and "signed in" in e["error"]["message"], e
    (c, e), _ = sign("stores", s); assert c == 502 and "app secret" in e["error"]["message"], e
    api("admin", "PATCH", f"/r/stores/{s}", {"credentials": "dapp:dsecret"}); (c, e), _ = sign("stores", s, "bad"); assert c == 502, e
    (c, r), st = sign("stores", s); assert c == 200 and r["to"] == "/shops" and r["account"] == "seller@shop.test", r
    c, e = api("admin", "POST", "/shop-sign/finish", {"state": st, "code": "good-code"}, ok=False); assert c == 400 and "too old" in e["error"]["message"], "a sign-in works once"
    row = api("admin", "GET", f"/r/stores/{s}"); assert row["account"] == "seller@shop.test" and "dat-" not in json.dumps(row) and "dat-" not in sql(f"SELECT tokens_enc FROM stores WHERE id={s}"), row
    r = api("admin", "POST", f"/stores/{s}/read", {}); assert "Daraz Dev Shop" in r["text"], r; wait("order", lambda: order(s, i), 20)
    o = order(s, i); assert (o["phone"], o["amount"], o["currency"], o["city"]) == ("923005557777", 2020, "PKR", "Lahore") and o["items"] == [{"name": "Cotton Shirt (Size:M)", "qty": 2, "price": 1000}], o
    h = oid(); made("daraz", h, phone="0300****777", name="S***"); p = oid(); made("daraz", p, phone="03005557778", name="Paid", method="MIXEDCARD"); api("admin", "POST", f"/stores/{s}/read", {}); assert not order(s, h) and not order(s, p) and one(f"SELECT no_phone FROM stores WHERE id={s}") == 1
    decide(o["id"], "cancel"); wait("cancelled at Daraz", lambda: state("daraz", i).get("st") == "canceled" and len(state("daraz", i)["cut"]) == 2, 20)
    m = oid(); made("daraz", m, phone="03005557779", name="Changed Mind"); api("admin", "POST", f"/stores/{s}/read", {}); assert order(s, m)["status"] in ("pending", "calling"); change("daraz", m, st="canceled"); api("admin", "POST", f"/stores/{s}/read", {}); assert order(s, m)["status"] == "cancelled"
    # the sign-in is renewed a day before it ends, and is asked for again when that fails
    was = sql(f"SELECT tokens_enc FROM stores WHERE id={s}"); sql(f"UPDATE stores SET tokens_until=now()+interval '3 hours' WHERE id={s}"); assert "Connected" in api("admin", "POST", f"/stores/{s}/read", {})["text"]; assert sql(f"SELECT tokens_enc FROM stores WHERE id={s}") != was and sql(f"SELECT tokens_until>now()+interval '6 days' FROM stores WHERE id={s}") == "t"
    shop("/_state"); sign("stores", s); sql(f"UPDATE stores SET tokens_until=now()-interval '1 hour' WHERE id={s}")
    s2 = store("daraz", "daraz", "dapp:dsecret"); sign("stores", s2)  # the shop knows only the newest sign-in
    c, e = api("admin", "POST", f"/stores/{s}/read", {}, ok=False); assert c == 502 and "Sign in again" in e["error"]["message"], e; assert "Sign in again" in sql(f"SELECT read_error FROM stores WHERE id={s}")
    told = lambda: sum("No new orders come from T daraz" in m["head"]["Subject"] and str(X) in m["head"]["Subject"] for m in mail.box())
    wait("somebody hears about it", lambda: told() > 0, 15); n1 = told(); api("admin", "POST", f"/stores/{s}/read", {}, ok=False); time.sleep(1.5); assert told() == n1, "only once"
    for x in (s, s2): api("admin", "DELETE", f"/r/stores/{x}"); mail.clean()

def t_daraz_shop():
    s = api("admin", "POST", "/r/chat_shops", {"name": f"Daraz {X}", "platform": "daraz", "base_url": B + "daraz", "credentials": "dapp:dsecret", "send_orders": True})["id"]; assert one(f"SELECT to_json(send_orders) FROM chat_shops WHERE id={s}") is False
    (c, r), _ = sign("chat-shops", s); assert c == 200 and r["to"] == "/chat-shops", r; wait("products", lambda: sql(f"SELECT count(*) FROM shop_items WHERE shop_id={s}") == "3" and sql(f"SELECT sync_state FROM chat_shops WHERE id={s}") == "ready", 30)
    r = {x["name"]: x for x in one(f"SELECT json_agg(i) FROM shop_items i WHERE shop_id={s}")}; assert r["Leather Belt"]["price"] == 1200 and r["Leather Belt"]["stock"] == 10 and r["Leather Belt"]["variants"] == [] and r["Leather Belt"]["url"].startswith("https://www.daraz.pk/"), r["Leather Belt"]
    assert [(v["name"], v["stock"]) for v in r["Cotton Shirt"]["variants"]] == [("Blue / M", 4), ("Blue / L", 0), ("White / L", 9)] and r["Cotton Shirt"]["description"] == "Soft summer shirt, 100% cotton.", r["Cotton Shirt"]
    assert "Connected to Daraz Dev Shop" in api("admin", "POST", f"/chat-shops/{s}/check", {})["text"]
    api("admin", "PATCH", f"/r/chat_shops/{s}", {"credentials": "dapp:dsecret"}); assert sql(f"SELECT tokens_enc='' FROM chat_shops WHERE id={s}") == "t", "another key needs its own sign-in"; api("admin", "DELETE", f"/r/chat_shops/{s}")

def t_rights():
    s = store("daraz", "daraz", "dapp:dsecret"); assert api("ayesha", "POST", f"/shop-sign/stores/{s}/sign-in", {}, ok=False)[0] == 403 and api("ayesha", "POST", f"/stores/{s}/read", {}, ok=False)[0] == 403
    o = Own("robocall"); assert o.do("POST", f"/shop-sign/stores/{s}/sign-in", {}, ok=False)[0] in (403, 404) and o.do("POST", f"/stores/{s}/read", {}, ok=False)[0] == 404 and o.do("POST", "/shop-sign/chat-shops/1/sign-in", {}, ok=False)[0] in (403, 404)
    u = api("admin", "POST", f"/shop-sign/stores/{s}/sign-in", {})["url"]; st = dict(urllib.parse.parse_qsl(urllib.parse.urlparse(u).query))["state"]; c, e = o.do("POST", "/shop-sign/finish", {"state": st, "code": "good-code"}, ok=False); assert c == 400, "somebody else cannot finish it"
    # a company that only has order confirmation
    m = o.do("POST", "/r/stores", {"name": "Only robo", "platform": "magento", "base_url": B + "mage", "credentials": MAGE})["id"]; i = oid(); made("mage", i, ship=A, total=10); assert o.do("POST", f"/stores/{m}/read", {})["orders"] == 1 and order(m, i)["company_id"] == o.id
    w = store("woocommerce", "woo", "ck_dev:cs_dev"); assert api("admin", "POST", f"/stores/{w}/read", {}, ok=False)[0] == 400
    for x in (s, w): api("admin", "DELETE", f"/r/stores/{x}")

T = [t_magento_orders, t_magento_token, t_magento_special, t_daraz_orders, t_daraz_shop, t_rights]
if __name__ == "__main__":
    bad, want = 0, sys.argv[1:]
    for t in T:
        if want and t.__name__[2:] not in want: continue
        at = time.time()
        try: t(); print(f"ok   {t.__name__[2:]} ({time.time() - at:.0f}s)", flush=True)
        except Exception as e:
            bad += 1; tb = e.__traceback__
            while tb.tb_next and "moreshops" in tb.tb_next.tb_frame.f_code.co_filename: tb = tb.tb_next
            print(f"FAIL {t.__name__[2:]}: line {tb.tb_lineno} {type(e).__name__} {str(e)[:900]}", flush=True)
    sys.exit(bad > 0)
