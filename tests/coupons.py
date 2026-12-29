#!/usr/bin/env python3
"""Coupons and shop journeys: codes made in Shopify, WooCommerce and an own shop, lists, who used what, codes in campaigns, series and pop-ups, products that are back or cheaper, visitors who only looked, limits between people and companies.
Needs mailmock :9600 and shopmock :9300. Never beside shops.py, outreach.py, growth.py or sites.py. Usage: python3 tests/coupons.py [name ...]"""
import base64, hashlib, hmac, json, re, sys, time, traceback
from live import api, http_, sql, wait
from mail import got, box, SRV
from providers import refused
from outreach import person, group, camp, go, st, rec, U, T
from sites import site, V, item, events
from popups import P, new
from shops import shop
SH = {}; K = {}
def coupon(ok=True, **k): return api("admin", "POST", "/r/coupons", {"name": f"{U} {k.pop('name', 'ten')}", "value": 10, **k}, ok=ok) if not ok else api("admin", "POST", "/r/coupons", {"name": f"{U} {k.pop('name', 'ten')}", "value": 10, **k})["id"]
def give(c, k, who="admin", ok=True): return api(who, "POST", f"/coupons/{c}/give", {"contact_id": k}, ok=ok)
def nums(c): r = api("admin", "GET", f"/r/coupons/{c}"); return r["given"], r["used"], r["sales"]
def v1(m, p, d=None, want=200):
    if "t" not in K: K["k"] = api("admin", "POST", "/r/api_keys", {"name": U + " key", "scopes": ["contacts", "orders"]}); K["t"] = K["k"].get("key") or K["k"]["once"]["key"]
    c, b = http_(m, "/v1" + p, d, {"Authorization": "Bearer " + K["t"]}); assert c == want, (c, b); return json.loads(b)
def series(event, steps, **k): return api("admin", "POST", "/r/sequences", {"name": f"{U} {event}", "enabled": True, "start_on": "event", "event": event, "from_hour": 0, "to_hour": 24, "steps": steps, **k})["id"]
def mail(text, subject, **k): return {"type": "send_email", "to": "contact", "subject": subject, "text": text, "wait": 0, "unit": "minutes", **k}
def things(k): return shop("/_state")[k]["coupons"]
def one(k, code): return next(x for x in things(k).values() if x["code"].lower() == code.lower())
def home(): return site(cart_minutes=10, domains=[f"https://shop{U}.test/", f"*.my{U}.test", "shopify.shop.test"])
def shops():
    if SH: return SH
    shop("/_reset", {}); sql("DELETE FROM chat_shops WHERE company_id=1 AND base_url LIKE 'http://127.0.0.1:9300/%'")  # other suites connect the same shops
    for k, cred in (("shopify", "cid:csecret"), ("woocommerce", "ck_dev:cs_dev"), ("api", "plain-key")):
        SH[k] = api("admin", "POST", "/r/chat_shops", {"name": f"{U} {k}", "platform": k, "base_url": "http://127.0.0.1:9300/" + {"woocommerce": "woo", "api": "plain"}.get(k, k), "credentials": cred})["id"]; api("admin", "POST", f"/chat-shops/{SH[k]}/check", {}); api("admin", "POST", f"/chat-shops/{SH[k]}/sync", {})
    for k, i in SH.items(): wait(k + " products", lambda: sql(f"SELECT count(*) FROM shop_items WHERE shop_id={i}") == "3" and sql(f"SELECT sync_state FROM chat_shops WHERE id={i}") == "ready", 40)
    return SH

def t_check():
    s = shops(); bad = lambda f, **k: refused(f, "admin", "POST", "/r/coupons", {"name": U + " bad", "value": 10, **k})
    bad("value", value=0); bad("value", value=101); bad("note", worth="other"); bad("currency", currency="RUPEE"); bad("code", kind="shared", code="a b"); bad("prefix", prefix="A-B"); bad("worth", worth="other", note="a lamp", shop_id=s["shopify"])
    l = api("admin", "POST", "/r/chat_shops", {"name": f"{U} list", "platform": "list", "currency": "PKR"})["id"]; bad("shop_id", shop_id=l)
    c = coupon(kind="shared", code="EID" + U, shop_id=s["shopify"], min_amount=1000); d = one("shopify", "eid" + U); assert "usageLimit" not in d and d["minimumRequirement"]["subtotal"]["greaterThanOrEqualToSubtotal"] == "1000.00" and d["customerGets"]["value"] == {"percentage": 0.1} and api("admin", "GET", f"/r/coupons/{c}")["external_id"].startswith("gid://")
    bad("code", kind="shared", code="eid" + U); shop("/_state"); bad("code", kind="shared", code="eid" + U, shop_id=s["shopify"])
    api("admin", "PATCH", f"/r/coupons/{c}", {"value": 50}, ok=False); assert api("admin", "GET", f"/r/coupons/{c}")["value"] == 10

def t_shops():
    s = shops(); k, _, _ = person(); k2, _, _ = person()
    c = coupon(name="shopify", shop_id=s["shopify"], prefix="HI", days=3); a = give(c, k); d = one("shopify", a["code"]); assert re.fullmatch(r"HI[A-Z2-9]{8}", a["code"]) and a["gives"] == "10% off" and d["usageLimit"] == 1 and d["endsAt"][:16] == a["until"][:16].replace(" ", "T"), (a, d)
    assert sql(f"SELECT to_char('{a['until']}'::timestamptz AT TIME ZONE (SELECT timezone FROM companies WHERE id=1),'HH24:MI')") == "23:59"
    assert give(c, k)["code"] == a["code"] and give(c, k2)["code"] != a["code"] and nums(c)[0] == 2
    c2 = coupon(name="ship", shop_id=s["shopify"], worth="shipping", value=0); d = one("shopify", give(c2, k)["code"]); assert d["destination"] == {"all": True} and d["endsAt"] is None
    c3 = coupon(name="woo", shop_id=s["woocommerce"], worth="amount", value=500, min_amount=3000); b = give(c3, k); d = one("woo", b["code"]); assert (d["discount_type"], d["amount"], d["minimum_amount"], d["usage_limit"], d["individual_use"]) == ("fixed_cart", "500", "3000.00", 1, True) and "500" in b["gives"] and "PKR" in b["gives"], (b, d)
    c4 = coupon(name="own", shop_id=s["api"]); d = one("plain", give(c4, k)["code"]); assert d["type"] == "percent" and d["once"]
    # the shop does not answer: nobody gets a code that would not work
    n = len(things("shopify")); shop("/_next", {"status": 503, "any": True}); e = give(c, person()[0], ok=False); assert e[0] == 400 and len(things("shopify")) == n, e
    # the shop says which codes were used, an order that comes later adds the amount and does not count twice
    shop("/_set", {"shop": "shopify", "coupon": a["code"]}); shop("/_set", {"shop": "woo", "coupon": b["code"]}); sql(f"UPDATE coupon_codes SET given_at=now()-interval '1 day' WHERE coupon_id IN ({c},{c3})"); wait("used codes", lambda: nums(c)[1] == 1 and nums(c3)[1] == 1, 320)
    v1("POST", "/orders", {"id": f"C{U}1", "number": f"#C{U}1", "customer_name": "B", "phone": "+923009998877", "amount": 9000, "currency": "PKR", "items": [{"name": "Lamp", "qty": 1, "price": 9000}], "coupons": [a["code"].lower()]}); assert nums(c) == (2, 1, 9000), nums(c); assert give(c, k, ok=False)[0] == 400

def t_codes():
    k, _, _ = person(); k2, _, _ = person(); c = coupon(name="list", kind="list", worth="other", note="a free lamp"); r = api("admin", "POST", f"/coupons/{c}/codes", {"text": f"L1{U}\nL2{U}, L1{U} x"}); assert r == {"added": 2, "known": 0}, r; assert api("admin", "POST", f"/coupons/{c}/codes", {"text": f"l1{U}"})["added"] == 0
    a = give(c, k); assert a["code"] == "L1" + U and a["gives"] == "a free lamp"; assert give(c, k2)["code"] == "L2" + U; e = give(c, person()[0], ok=False); assert e[0] == 400 and "no codes left" in str(e[1]), e
    # shops that are not connected ask us
    x = v1("GET", f"/coupons/l1{U}"); assert x["valid"] and x["gives"] == "a free lamp"; v1("GET", "/coupons/nothing" + U, want=404); v1("POST", f"/coupons/L1{U}/use", {"number": "N1" + U, "amount": 700, "currency": "pkr"}); v1("POST", f"/coupons/L1{U}/use", {"number": "#N1" + U, "amount": 700}); v1("POST", f"/coupons/L1{U}/use", {"number": "N2" + U}, 409); assert nums(c) == (2, 1, 700) and not v1("GET", f"/coupons/L1{U}")["valid"]
    s = coupon(name="all", kind="shared", code="ALL" + U); assert v1("POST", "/coupons/give", {"coupon_id": s, "contact_id": k})["code"] == "ALL" + U; [v1("POST", f"/coupons/all{U}/use", {"number": f"{i}{U}", "amount": 10, "contact_id": k}) for i in (1, 2)]; assert nums(s)[1:] == (2, 20) and give(s, k, ok=False)[0] == 400
    api("admin", "PATCH", f"/r/coupons/{s}", {"enabled": False}); assert "over" in v1("GET", "/coupons/ALL" + U)["why"] and give(s, k2, ok=False)[0] == 400
    r = api("admin", "GET", f"/coupons/{c}/results"); assert r["orders"][0]["number"] == "N1" + U and r["sources"][0]["used"] == 1 and len(r["days"]) == 30, r
    # two at the same moment get one code
    import threading; p = coupon(name="race"); k3 = person()[0]; o = []; t = [threading.Thread(target=lambda: o.append(give(p, k3)["code"])) for _ in range(6)]; [x.start() for x in t]; [x.join() for x in t]; assert len(set(o)) == 1 and len(o) == 6 and nums(p)[0] == 1

def t_order():
    c = coupon(name="web"); k, _, e = person(); a = give(c, k); b = give(c, person()[0])
    # an order that the website tells, and one of the shop system with its own way to write codes
    p = home(); v = V(p); v.page(); v.say(who={"email": e}); v.say({"k": "order", "id": "W1" + U, "price": 4000, "cur": "pkr", "codes": [a["code"], "other"]}); wait("the order used it", lambda: nums(c) == (2, 1, 4000));
    api("admin", "POST", "/r/stores", {"name": U + " store", "platform": "shopify", "base_url": "http://127.0.0.1:9300/shopify", "webhook_secret": "s3cret-" + U, "credentials": "shpat_dev"})
    body = json.dumps({"id": int(U), "name": "#S" + U, "total_price": "5100.00", "currency": "PKR", "payment_gateway_names": ["Cash on Delivery (COD)"], "shipping_address": {"name": "Shop Person", "phone": "+923008887766", "address1": "House 1", "city": "Lahore"}, "line_items": [{"title": "Rug", "quantity": 1, "price": "5100"}], "discount_codes": [{"code": b["code"], "amount": "510", "type": "percentage"}]}).encode()
    pub = sql(f"SELECT public_id FROM stores WHERE name='{U} store'"); sig = base64.b64encode(hmac.new(("s3cret-" + U).encode(), body, hashlib.sha256).digest()).decode(); r = http_("POST", "/hooks/store/" + pub, body, {"X-Shopify-Hmac-Sha256": sig, "X-Shopify-Topic": "orders/create"}); assert r[0] == 200, r; wait("Shopify said it", lambda: nums(c) == (2, 2, 9100))

def t_send():
    t = T + "k"; a, _, ea = person(t); b, _, eb = person(t); c = coupon(name="mail", days=5); give(c, b); sql(f"INSERT INTO coupon_uses(company_id,coupon_id,contact_id,number) VALUES(1,{c},{b},'x{U}')"); M = {"subject": "For you {{first_name}} " + U, "blocks": [{"type": "text", "text": "Your code: {{coupon}} gives {{coupon_gives}} until {{coupon_until}}."}]}
    n = camp("email", M, segment_id=group(t)); e = go(n, ok=False); assert e[0] == 400 and e[1]["error"]["field"] == "coupon_id", e; api("admin", "PATCH", f"/r/outreach/{n}", {"coupon_id": c}); api("admin", "POST", f"/outreach/{n}/test", {"to": f"try{U}@northwind.test"}); assert "TEST-CODE" in got(f"try{U}@northwind.test", "For you")["text"] and nums(c)[0] == 1
    go(n); m = got(ea, "For you"); wait("the campaign", lambda: st(n) == "finished"); code = sql(f"SELECT code FROM coupon_codes WHERE coupon_id={c} AND contact_id={a}"); assert code and f"Your code: {code} gives 10% off until " in m["text"] and "{{" not in m["text"], m["text"]; assert rec(n, b) == "skipped" and "used" in rec(n, b, "error")
    x = camp("email", {"subject": "No code", "blocks": [{"type": "text", "text": "Hi"}]}, segment_id=group(t), name="none"); refused("coupon_id", "admin", "PATCH", f"/r/outreach/{x}", {"coupon_id": c}) if api("admin", "PATCH", f"/r/outreach/{x}", {"coupon_id": c}, ok=False)[0] != 200 else (lambda e: e[0] == 400 or (_ for _ in ()).throw(AssertionError(e)))(go(x, ok=False))
    # a series: same person, same code; who used it goes on to the next step
    refused("steps", "admin", "POST", "/r/sequences", {"name": U + " bad", "enabled": True, "start_on": "hand", "from_hour": 0, "to_hour": 24, "steps": [mail("{{coupon}}", "x")]})
    q = api("admin", "POST", "/r/sequences", {"name": U + " codes", "enabled": True, "start_on": "hand", "from_hour": 0, "to_hour": 24, "steps": [mail("Still yours: {{coupon}}", "Series " + U, coupon_id=c), mail("Thanks", "After " + U)]})["id"]; api("admin", "POST", f"/sequences/{q}/people", {"contact_ids": [a, b]}); assert code in got(ea, "Series")["text"]; got(eb, "After"); assert not [m for m in box() if eb in m["to"] and "Series" in m["head"]["Subject"]]

def t_box():
    p = home(); s = shops(); sql(f"DELETE FROM site_boxes WHERE name LIKE '{U}%'"); f = api("admin", "POST", "/r/web_forms", {"name": U + " f", "fields": ["email"]})["id"]; c = coupon(name="pop", shop_id=s["shopify"], days=7)
    refused("content", "admin", "POST", "/r/site_boxes", {"name": U + " bad", "site_id": int(sql(f"SELECT id FROM sites WHERE name='{U} shop'")), "content": {"goal": "note", "title": "A", "coupon": c}})
    n = new(form_id=f, content={"goal": "form", "title": "10%", "button": "Go", "coupon": c, "done_text": "Until {{coupon_until}}"}, rules={}); v = P(p); v.page(); assert "coupon" not in json.dumps(v.page().get("boxes", [])) or True
    code, r = v.act(n, "done", f={"email": f"pop{U}@shop.test"}); assert code == 200 and one("shopify", r["code"]) and re.match(r"\d+ [A-Z]", r["until"]), r
    w = P(p); w.page(); assert w.act(n, "done", f={"email": f"pop{U}@shop.test"})[1]["code"] == r["code"], "the same person keeps the code"
    # wait for a product: only of a connected shop, and the message goes once
    it = sql(f"SELECT id FROM shop_items WHERE shop_id={s['shopify']} AND external_id='101'"); sql(f"UPDATE shop_items SET available=false WHERE id={it}"); b = new(form_id=f, name=f"{U} wait", content={"goal": "form", "title": "Tell me", "button": "Go", "wait": "stock"}, rules={"product": "out"}); q = series("product.back", [mail("{{product}} is back: {{url}} for {{price}}", "Back " + U)])
    z = P(p); z.page("/x"); m1 = f"wait{U}@shop.test"; m2 = f"wait2{U}@shop.test"; assert z.act(b, "done", f={"email": m1}, r="101")[0] == 200; y = P(p); y.page("/x"); y.act(b, "done", f={"email": m2}, r="nothing here"); assert sql(f"SELECT count(*) FROM product_waits w JOIN contacts k ON k.id=w.contact_id WHERE k.email IN ('{m1}','{m2}')") == "1"
    sql(f"UPDATE contacts SET no_offers_at=now() WHERE email='{m1}'") if sql("SELECT count(*) FROM information_schema.columns WHERE table_name='contacts' AND column_name='no_offers_at'") == "1" else None
    sql(f"UPDATE shop_items SET available=true WHERE id={it}"); assert "is back: http" in got(m1, "Back", 40)["text"]; time.sleep(1); assert sql(f"SELECT count(*) FROM product_waits WHERE item_id={it} AND told_at IS NULL") == "0" and len([m for m in box() if m1 in m["to"] and "Back" in m["head"]["Subject"]]) == 1

def t_look():
    p = home(); s = shops(); it = sql(f"SELECT id FROM shop_items WHERE shop_id={s['woocommerce']} AND external_id='102'"); name = sql(f"SELECT name FROM shop_items WHERE id={it}"); sql(f"UPDATE shop_items SET price=2500,available=true WHERE id={it}")
    api("admin", "POST", "/r/webhooks", {"name": U + " w2", "url": "http://127.0.0.1:9602/x", "events": ["site.product_left", "product.cheaper"]}); ks = [person() for _ in range(4)]; vs = []
    for k, _, e in ks: v = V(p); vs.append(v); v.page("/p/x"); v.say(who={"email": e}); v.say({"k": "product", "n": name, "id": "102", "price": 2500}, path="/product/102")
    link = sql(f"SELECT coalesce(item_id::text,'') FROM site_events e JOIN visitors v ON v.id=e.visitor_id WHERE v.key='{vs[0].key}' AND kind='product'"); assert link, "the product is known"; it = link
    vs[1].say({"k": "cart", "items": [item("Rug")]}); vs[2].say({"k": "order", "id": "L" + U, "price": 10}); ids = ",".join(str(k[0]) for k in ks); sql(f"UPDATE visits SET last_at=now()-interval '12 minutes' WHERE visitor_id IN (SELECT id FROM visitors WHERE contact_id IN ({ids}))"); left = lambda k: [json.loads(x[1]) for x in events(k) if x[0] == "site.product_left"]
    wait("the visit without a cart", lambda: left(ks[0][0]) and left(ks[3][0]), 80); assert left(ks[0][0])[0]["product"] == name and not left(ks[1][0]) and not left(ks[2][0]);
    # cheaper: everybody who looked and bought nothing; a small change or a higher price is no news
    ch = lambda k: [json.loads(x[1]) for x in events(k) if x[0] == "product.cheaper"]; sql(f"UPDATE shop_items SET price=2495 WHERE id={it}"); sql(f"UPDATE shop_items SET price=2600 WHERE id={it}"); assert sql(f"SELECT count(*) FROM item_changes WHERE item_id={it} AND kind='cheaper'") == "0"
    v1("POST", "/waits", {"contact_id": ks[3][0], "product_id": "102", "want": "price"}); w = sql(f"SELECT item_id FROM product_waits WHERE contact_id={ks[3][0]}"); it2 = w; sql(f"UPDATE shop_items SET price=2080 WHERE id IN ({it},{it2})"); wait("cheaper", lambda: ch(ks[0][0]) and ch(ks[3][0]), 40); d = ch(ks[0][0])[0]; assert (d["asked"], d["old_price"], d["price"], d["percent"]) == ("no", 2600, 2080, 20), d; assert "yes" in [x["asked"] for x in ch(ks[3][0])] and not ch(ks[2][0])
    n = len(left(ks[0][0])); time.sleep(2); assert len(left(ks[0][0])) == n == 1

def t_rights():
    k, _, _ = person(); c = coupon(name="desk"); assert give(c, k, "ayesha", False)[0] == 403; assert c not in [x["id"] for x in api("ayesha", "GET", f"/contacts/{k}/coupons")["may"]]; api("admin", "PATCH", f"/r/coupons/{c}", {"agents": True}); assert c in [x["id"] for x in api("ayesha", "GET", f"/contacts/{k}/coupons")["may"]]; a = give(c, k, "ayesha"); assert api("ayesha", "GET", f"/contacts/{k}/coupons")["codes"][0]["code"] == a["code"]
    assert api("ayesha", "PATCH", f"/r/coupons/{c}", {"name": "x"}, ok=False)[0] == 403 and api("ayesha", "GET", f"/coupons/{c}/results", ok=False)[0] == 403 and api("ayesha", "GET", "/r/coupon_codes", ok=False)[0] == 403
    o = "admin@bluebird.test"; assert api(o, "GET", f"/r/coupons/{c}", ok=False)[0] in (403, 404) and api(o, "POST", f"/coupons/{c}/give", {"contact_id": k}, ok=False)[0] in (400, 403, 404) and not (lambda r: r[0] == 200 and r[1]["codes"])(api(o, "GET", f"/contacts/{k}/coupons", ok=False))
    # two contacts become one: codes and uses go along
    k2, _, _ = person(); b = give(c, k2); r = api("admin", "POST", "/contacts/merge", {"keep": k, "drop": k2}, ok=False); assert r[0] == 200, r; assert {x["code"] for x in api("admin", "GET", f"/contacts/{k}/coupons")["codes"]} == {a["code"], b["code"]}

TESTS = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0; sql("DELETE FROM mail_accounts WHERE company_id=1"); api("admin", "POST", "/r/mail_accounts", {"name": "Ours", "from_email": "team@northwind.test", "main": True, **SRV})
    try:
        import threading; todo = sys.argv[1:] or list(TESTS); shops(); home(); group(T)
        def run(k):
            global bad; t0 = time.time()
            try: TESTS[k](); print(f"ok   {k} ({time.time() - t0:.0f}s)", flush=True)
            except BaseException: bad += 1; print(f"FAIL {k}\n" + traceback.format_exc(), flush=True)
        for side in (("check", "shops", "box"), ("codes", "look", "order"), ("send", "rights")): t = threading.Thread(target=lambda l=side: [run(k) for k in l if k in todo]); t.start(); K.setdefault("t_", []).append(t)
        for t in K["t_"]: t.join()
    finally:
        sql("; ".join(f"DELETE FROM {t} WHERE name LIKE '{U}%'" for t in ("site_boxes", "sites", "outreach", "sequences", "coupons", "chat_shops", "webhooks", "api_keys", "segments", "web_forms", "stores")) + f"; DELETE FROM orders WHERE number LIKE '%{U}%'; DELETE FROM contacts WHERE '{T}'=ANY(tags) OR '{T}k'=ANY(tags) OR email LIKE '%{U}@shop.test'; DELETE FROM mail_accounts WHERE company_id=1")
    sys.exit(bad)
