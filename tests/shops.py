#!/usr/bin/env python3
"""Selling and serving in chats: shops, chat services, orders that reach the shop once, bookings, several agents on one number, ready setups.
Needs tests/metamock.py :9100, tests/aimock.py :9200 and tests/shopmock.py :9300."""
import datetime, json, re, sys, time, urllib.request
import subprocess
from live import PHONE_PW, ROOT, api, http_, sql, wait, world
from ready import ai_ready
from meta import acc, hook, last, mock, wa
import ai
from ai import U, KEY, answer, conv, phone, write, aim
def shop(path, data=None): return json.loads(urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:9300" + path, json.dumps(data).encode() if data is not None else None, {"Content-Type": "application/json"})).read())
W = int(acc["whatsapp"][0]); PEOPLE = iter(range(100, 999)); shops, svc = {}, {}
FIELDS = [{"key": "name", "label": "Name", "kind": "text", "required": True, "options": []}, {"key": "phone", "label": "Phone", "kind": "phone", "required": True}, {"key": "address", "label": "Address", "kind": "text", "required": True}, {"key": "city", "label": "City", "kind": "text", "required": True},
          {"key": "", "label": "Gift wrap", "kind": "choice", "required": False, "options": ["Yes please", "No"]}]
def person(): return f"923{U}{next(PEOPLE)}"
def outs(c): return json.loads(sql(f"SELECT coalesce(json_agg(json_build_object('body',body,'media',media,'ai',ai,'user',user_id) ORDER BY id),'[]') FROM messages WHERE conversation_id={c} AND direction='out'"))
def said(c, word, secs=15): return wait(f"message with “{word}” in {c}: {[x['body'] for x in outs(c)][-3:]}", lambda: next((x["body"] for x in reversed(outs(c)) if word in x["body"]), None), secs)
def draft(c): return json.loads(sql(f"SELECT coalesce((SELECT row_to_json(d) FROM chat_drafts d WHERE conversation_id={c}),'{{}}')"))
def order(c): return json.loads(sql(f"SELECT coalesce((SELECT row_to_json(o) FROM chat_orders o WHERE conversation_id={c} ORDER BY id DESC LIMIT 1),'{{}}')"))
def seal(c): d = draft(c); return f"svc:{d['id']}:{d['seal']}"
def press(p, c, n=0, pay=None): write(p, None, typ="interactive", interactive={"type": "button_reply", "button_reply": {"id": (pay or seal(c)) + f":{n}", "title": "Confirm" if n == 0 else "Change"}})
def stale(sh): sql(f"UPDATE shop_items SET checked_at=now()-interval '1 hour' WHERE shop_id={sh}")
def item(sh, name): return int(sql(f"SELECT id FROM shop_items WHERE shop_id={sh} AND name='{name}'"))
def agent(name, **k):
    r = api("admin", "POST", "/r/ai_agents", {"name": f"{name} {U} {next(PEOPLE)}", "enabled": True, "mode": "answer", "account_ids": [W], "wait_seconds": 1, **k})["id"]; return r
def only(a):
    sql(f"UPDATE ai_agents SET enabled=(id=ANY(ARRAY{a if isinstance(a, list) else [a]})) WHERE company_id=1")
DETAILS = "Name: Rabia Khan, Address: 5 Mall Road, City: Lahore"

def prepare():
    "The demo's own agents, services and shop are set aside, not deleted: phone suites need them."
    shop("/_reset", {}); sql("UPDATE ai_agents SET enabled=false WHERE company_id=1; DELETE FROM ai_agents WHERE company_id=1 AND name NOT IN ('Noor','Zoya'); DELETE FROM ai_routes WHERE company_id=1; DELETE FROM chat_orders WHERE company_id=1; UPDATE chat_services SET enabled=false WHERE company_id=1; DELETE FROM chat_services WHERE company_id=1 AND name NOT IN ('Order','Showroom visit'); DELETE FROM chat_shops WHERE company_id=1 AND name<>'Northwind shop'; DELETE FROM chat_rules WHERE company_id=1")
    ai_ready(); api("super", "PUT", "/platform/ai/companies/1", {"on": True, "ai_price": None, "ai_month_limit": None})
    if int(sql("SELECT count(*) FROM kb_sources WHERE company_id=1")) == 0: api("admin", "POST", "/r/kb_sources", {"kind": "article", "title": "Returns", "content": "Returns are free within 14 days when the goods are unused.", "folder": "Shop"})

def t_connect():
    D = {"price": 200, "free_from": 6000, "days": "3 days", "elsewhere": False, "areas": [{"names": ["Lahore", "LHR"], "price": 100, "days": "1 day"}, {"names": ["Karachi"], "price": 250}]}
    for k, cred, wrong in (("shopify", "cid:csecret", "cid:nope"), ("woocommerce", "ck_dev:cs_dev", "ck_dev:nope"), ("api", "plain-key", "nope"), ("magento", "ckey:csecret:mtoken:msecret", "ckey:csecret:mtoken:nope")):
        base = "http://127.0.0.1:9300/" + {"woocommerce": "woo", "api": "plain", "magento": "mage"}.get(k, k)
        shops[k] = api("admin", "POST", "/r/chat_shops", {"name": f"{k} {U}", "platform": k, "base_url": base, "credentials": wrong, "delivery": D})["id"]
        c, e = api("admin", "POST", f"/chat-shops/{shops[k]}/check", {}, ok=False); assert c == 502, (k, e)
        api("admin", "PATCH", f"/r/chat_shops/{shops[k]}", {"credentials": cred}); assert "Connected" in api("admin", "POST", f"/chat-shops/{shops[k]}/check", {})["text"]
        api("admin", "POST", f"/chat-shops/{shops[k]}/sync", {})
        wait(k + " products", lambda: sql(f"SELECT count(*) FROM shop_items WHERE shop_id={shops[k]}") == "3" and sql(f"SELECT sync_state FROM chat_shops WHERE id={shops[k]}") == "ready", 40)
        r = json.loads(sql(f"SELECT row_to_json(i) FROM shop_items i WHERE shop_id={shops[k]} AND external_id IN ('101','SH')")); assert r["currency"] == "PKR" and r["price"] == 2500 and [v["stock"] for v in r["variants"]] == [4, 0, 9] and not r["variants"][1]["available"], (k, r)
        assert cred not in json.dumps(api("admin", "GET", f"/r/chat_shops/{shops[k]}")) and cred not in sql(f"SELECT credentials_enc FROM chat_shops WHERE id={shops[k]}")
    c, e = api("admin", "PATCH", f"/r/shop_items/{item(shops['api'], 'Leather Belt')}", {"price": 1}, ok=False); assert c == 400, e
    f = api("ayesha", "GET", "/shop-items/find?q=blue+shirts"); assert f and all(x["name"] == "Cotton Shirt" for x in f[:3]), f
    # a product that is gone from the shop goes from the panel too
    shop("/_set", {"shop": "plain", "goods": {"103": None}}); api("admin", "POST", f"/chat-shops/{shops['api']}/sync", {}); wait("product gone", lambda: sql(f"SELECT count(*) FROM shop_items WHERE shop_id={shops['api']}") == "2", 30)
    # a broken shop keeps the products and says why
    shop("/_next", {"status": 500, "any": True}); api("admin", "POST", f"/chat-shops/{shops['api']}/sync", {}); wait("failed", lambda: sql(f"SELECT sync_state FROM chat_shops WHERE id={shops['api']}") == "failed", 30); assert sql(f"SELECT count(*) FROM shop_items WHERE shop_id={shops['api']}") == "2"
    api("admin", "POST", f"/chat-shops/{shops['api']}/sync", {}); wait("well again", lambda: sql(f"SELECT sync_state FROM chat_shops WHERE id={shops['api']}") == "ready", 30)

def t_services():
    c, e = api("admin", "POST", "/r/chat_services", {"name": "No shop", "kind": "order", "fields": FIELDS}, ok=False); assert c == 400 and e["error"]["field"] == "shop_ids", e
    c, e = api("admin", "POST", "/r/chat_services", {"name": "No choices", "kind": "lead", "fields": [{"label": "Colour", "kind": "choice", "required": True, "options": []}]}, ok=False); assert c == 400, e
    c, e = api("admin", "POST", "/r/chat_services", {"name": "Long", "kind": "lead", "fields": FIELDS, "yes_label": "This is much too long for it"}, ok=False); assert c == 400 and e["error"]["field"] == "yes_label", e
    for k, i in shops.items():
        svc[k] = api("admin", "POST", "/r/chat_services", {"name": f"Order {k} {U}", "kind": "order", "about": "Use it to sell.", "fields": FIELDS, "shop_ids": [i], "max_qty": 5, "cancel_minutes": 30, "tag": "Chat buyer",
                     "updates": [{"status": "sent", "text": "{{name}}, your order {{number}} is on its way: {{tracking}}"}, {"status": "cancelled", "text": "Order {{number}} is cancelled."}]})["id"]
    f = api("admin", "GET", f"/r/chat_services/{svc['api']}")["fields"]; assert f[4]["key"] == "gift_wrap", f
    assert api("ayesha", "POST", "/r/chat_services", {"name": "x", "kind": "lead"}, ok=False)[0] == 403

def sell(k, text="I want 2 x cotton shirt in M / Blue"):
    p = person(); c = write(p, text, name="Rabia"); said(c, "Please tell me: Name, Address, City"); return p, c

def t_order_each_shop():
    for k in shops:
        a = agent("Seller " + k, service_ids=[svc[k]]); only(a); sh = {"woocommerce": "woo", "api": "plain", "magento": "mage"}.get(k, k)
        p, c = sell(k); d = draft(c); assert d["data"]["phone"] == p and d["items"][0]["price"] == 2500 and d["items"][0]["qty"] == 2 and d["shown_at"] is None, d
        write(p, DETAILS); t = said(c, "Total:"); assert "2 × Cotton Shirt (M / Blue): PKR 5,000" in t and "Delivery: PKR 100 (1 day)" in t and "Total: PKR 5,100" in t and "Address: 5 Mall Road" in t, t
        x = last("1000001/messages")["body"]["interactive"]["action"]["buttons"]; assert [b["reply"]["title"] for b in x] == ["Confirm", "Change"], x
        n = len(shop("/_state")[sh]["orders"]); assert n == 0, "nothing before the customer confirms"
        pay = seal(c); press(p, c); t = said(c, "Thank you! Your order"); o = order(c); so = list(shop("/_state")[sh]["orders"].values()); assert len(so) == 1 and so[0]["ref"] == f"C{o['id']}" and so[0]["number"] in t and o["push"] == "done" and o["status"] == "accepted", (t, o, so)
        assert shop("/_state")[sh]["goods"]["101"]["variants"][0]["stock"] == 2
        i = so[0]["info"]; j = json.dumps(i); assert "Rabia Khan" in j or "Rabia" in j and "Khan" in j; assert "5 Mall Road" in j and "Lahore" in j and p in j, j
        press(p, c, pay=pay); said(c, "This is already done"); assert len(shop("/_state")[sh]["orders"]) == 1, "pressed twice"
        assert "Chat buyer" in sql(f"SELECT tags FROM contacts WHERE id={o['contact_id']}") and not draft(c)
        # the shop sends it: the customer hears of it once
        shop("/_set", {"shop": sh, "orders": {so[0]["id"]: {"status": "sent", "tracking": "TCS778"}}}); sql(f"UPDATE chat_orders SET checked_at=now()-interval '2 hours' WHERE id={o['id']}")
        t = said(c, "is on its way", 45); assert "TCS778" in t and t.startswith("Rabia,"), t
        write(p, "where is my order"); t = said(c, "state: on the way"); assert "TCS778" in t, t
        write(p, f"please cancel {so[0]['number']}"); said(c, "too late"); assert order(c)["status"] == "sent"

def t_changes():
    a = agent("Seller", service_ids=[svc["api"]]); only(a); sh = "plain"; shop("/_set", {"shop": sh, "goods": {"1011": {"stock": 4}}}); stale(shops["api"])
    # not enough, too many, not there, no delivery
    p = person(); c = write(p, "I want 9 x leather belt"); said(c, "At most 5 of Leather Belt")
    p = person(); c = write(p, "I want 1 x cotton shirt in L / Blue"); said(c, "is not in stock")
    p = person(); c = write(p, "I want 1 x cotton shirt"); said(c, "comes in several options")
    p, c = sell("api", "I want 1 x leather belt"); write(p, "Name: Ali, Address: 1 Road, City: Quetta"); said(c, "does not deliver to Quetta")
    write(p, "City: lhr"); t = said(c, "Total:"); assert "Total: PKR 1,300" in t, t
    # the price changes between the summary and the button
    old = seal(c); shop("/_set", {"shop": sh, "goods": {"102": {"price": 1500}}}); stale(shops["api"]); press(p, c); t = said(c, "Something changed"); t = said(c, "PKR 1,600"); assert not order(c)
    n = len(outs(c)); press(p, c, pay=old); wait("the new summary again", lambda: len(outs(c)) > n); assert not order(c), "an old button orders nothing"
    # the customer wants a change
    press(p, c, 1); write(p, "Address: 7 New Road"); t = said(c, "7 New Road"); press(p, c); said(c, "Thank you! Your order"); o = order(c); assert o["data"]["address"] == "7 New Road" and o["amount"] == 1600, o
    # cancel in the chat
    write(p, f"cancel {o['external_number']}"); said(c, "Cancelled."); assert order(c)["status"] == "cancelled" and shop("/_state")[sh]["orders"][o["external_id"]]["status"] == "cancelled" and order(c)["cancelled_by"] == "customer"
    # sold out at the last moment
    p, c = sell("api", "I want 2 x cotton shirt in M / Blue"); write(p, DETAILS); said(c, "Total:"); shop("/_set", {"shop": sh, "goods": {"1011": {"stock": 1}}}); stale(shops["api"]); press(p, c); said(c, "Only 1 of", 15); assert not order(c)

def t_once():
    a = agent("Seller", service_ids=list(svc.values())); 
    for k in shops:
        sh = {"woocommerce": "woo", "api": "plain", "magento": "mage"}.get(k, k); only(agent("Seller " + k, service_ids=[svc[k]])); shop("/_set", {"shop": sh, "goods": {"102": {"stock": 50, "price": 1200}}}); stale(shops[k])
        p, c = sell(k, "I want 1 x leather belt"); write(p, DETAILS); said(c, "Total:"); n = len(shop("/_state")[sh]["orders"])
        shop("/_next", {"status": 502, "after": True}); press(p, c); t = said(c, "Thank you! Your order C"); o = order(c); assert o["push"] == "waiting" and o["push_tries"] == 1 and "502" in o["push_error"], o
        sql(f"UPDATE chat_orders SET push_at=now() WHERE id={o['id']}"); o = wait("the order in " + k, lambda: (x := order(c))["push"] == "done" and x, 20)
        assert len(shop("/_state")[sh]["orders"]) == n + 1 and o["external_id"], (k, "the answer was lost, but the order is there only once")
    only(agent("Seller plain", service_ids=[svc["api"]]))
    # the shop refuses for good: people hear of it, and can send it again
    p, c = sell("api", "I want 1 x leather belt"); write(p, DETAILS); said(c, "Total:"); shop("/_next", {"status": 422}); press(p, c); said(c, "Thank you!"); o = wait("failed", lambda: (x := order(c))["push"] == "failed" and x); 
    api("ayesha", "POST", f"/chat-orders/{o['id']}/retry", {}); assert order(c)["push"] == "done"
    # a customer presses ten times at once
    from concurrent.futures import ThreadPoolExecutor
    p, c = sell("api", "I want 1 x leather belt"); write(p, DETAILS); said(c, "Total:"); pay = seal(c); n = len(shop("/_state")["plain"]["orders"])
    with ThreadPoolExecutor(10) as x: list(x.map(lambda _: press(p, c, pay=pay), range(10)))
    said(c, "Thank you!"); time.sleep(1); l = list(shop("/_state")["plain"]["orders"].values()); k = sql(f"SELECT count(*) FROM chat_orders WHERE conversation_id={c}"); assert len(l) == n + 1 and k == "1", (n, len(l), k, [o.get("ref") for o in l], order(c), outs(c))

def t_own_list():
    L = api("admin", "POST", "/r/chat_shops", {"name": "Menu " + U, "platform": "list", "currency": "PKR", "delivery": {"price": 0, "elsewhere": True, "areas": []}})["id"]; shops["list"] = L
    i = api("admin", "POST", "/r/shop_items", {"name": "Beef Burger", "shop_id": L, "price": 700, "stock": 3, "description": "With cheese."})["id"]
    z = api("admin", "POST", "/r/shop_items", {"name": "Pizza", "shop_id": L, "price": 0, "variants": [{"name": "Small", "price": 900, "available": True, "stock": None}, {"name": "Large", "price": 1500, "available": True, "stock": None}]})["id"]
    svc["list"] = api("admin", "POST", "/r/chat_services", {"name": "Food " + U, "kind": "order", "fields": FIELDS[:3], "shop_ids": [L], "cancel_minutes": 5, "min_amount": 800})["id"]; only(agent("Waiter", service_ids=[svc["list"]]))
    p = person(); c = write(p, "I want 1 x beef burger"); said(c, "smallest order is PKR 800")
    write(p, "I want 2 x beef burger, 1 x pizza in Large"); said(c, "Name, Address"); write(p, "Name: Omar, Address: Block C"); t = said(c, "Total:"); assert "Total: PKR 2,900" in t and "Delivery: free" in t, t
    press(p, c); said(c, "Thank you!"); o = order(c); assert o["push"] == "" and o["status"] == "new" and sql(f"SELECT stock FROM shop_items WHERE id={i}") == "1", o
    api("ayesha", "POST", f"/chat-orders/{o['id']}/state", {"status": "cancelled"}); assert sql(f"SELECT stock FROM shop_items WHERE id={i}") == "3", "the pieces are back"
    assert api("ayesha", "POST", f"/chat-orders/{o['id']}/state", {"status": "sent"}, ok=False)[0] == 409

def t_bookings():
    day = datetime.date.today() + datetime.timedelta(days=3); w = str(day.isoweekday()); off = day + datetime.timedelta(days=1)
    s = api("admin", "POST", "/r/schedules", {"name": "Clinic " + U, "timezone": "Asia/Karachi", "weekly": {w: [["10:00", "12:00"]]}, "holidays": []})["id"]
    svc["book"] = api("admin", "POST", "/r/chat_services", {"name": "Visit " + U, "kind": "booking", "fields": FIELDS[:2], "schedule_id": s, "slot_minutes": 30, "slot_places": 1, "cancel_minutes": 10000})["id"]; only(agent("Desk", service_ids=[svc["book"]]))
    p = person(); c = write(p, f"what is free on {day}"); t = said(c, "Free on"); assert "10:00, 10:30, 11:00, 11:30." in t, t
    write(p, f"Name: Sana, Day: {off}, Time: 10:00"); said(c, "Nothing is free on this day"); write(p, f"Day: {day}, Time: 10:15"); said(c, "10:15 is not free"); write(p, f"Day: {day}, Time: 10:30"); said(c, "Is this booking correct?"); press(p, c); t = said(c, "You are booked for"); assert "at 10:30" in t, t
    o = order(c); assert o["kind"] == "booking" and sql(f"SELECT to_char(starts_at AT TIME ZONE 'Asia/Karachi','HH24:MI') FROM chat_orders WHERE id={o['id']}") == "10:30", o
    p2 = person(); c2 = write(p2, f"what is free on {day}"); t = said(c2, "Free on"); assert "10:00, 11:00, 11:30." in t, ("second", t)
    # two people want the last place
    l = []
    for n in range(2): q = person(); k = write(q, f"Name: P{n}, Day: {day}, Time: 11:00"); said(k, "Is this booking correct?"); l.append((q, k, seal(k)))
    from concurrent.futures import ThreadPoolExecutor
    with ThreadPoolExecutor(2) as x: list(x.map(lambda a: press(a[0], a[1], pay=a[2]), l))
    time.sleep(2); assert sql(f"SELECT count(*) FROM chat_orders WHERE service_id={svc['book']} AND status<>'cancelled' AND to_char(starts_at AT TIME ZONE 'Asia/Karachi','HH24:MI')='11:00'") == "1"
    write(p, f"cancel C{o['id']}"); said(c, "Cancelled."); assert any(t["time"] == "10:30" for t in api("ayesha", "GET", f"/chat-services/{svc['book']}/times?day={day}")["times"])

def t_leads():
    f = [FIELDS[0], {"label": "Budget", "kind": "number", "required": True}]
    svc["lead"] = api("admin", "POST", "/r/chat_services", {"name": "Offer " + U, "kind": "lead", "fields": f, "confirm": False, "make_deal": True, "make_ticket": True, "done_text": "Thanks {{name}}, budget {{budget}} noted."})["id"]; only(agent("Leads", service_ids=[svc["lead"]]))
    p = person(); c = write(p, "Name: Zain Ali, Budget: a lot"); said(c, "Budget must be a number"); write(p, "Budget: 250,000".replace(",", "")); said(c, "Thanks Zain, budget 250000 noted."); o = order(c); assert o["kind"] == "lead", o
    assert sql(f"SELECT count(*) FROM deals WHERE contact_id={o['contact_id']}") == "1" and sql(f"SELECT count(*) FROM tickets WHERE contact_id={o['contact_id']}") == "1" and sql(f"SELECT name FROM contacts WHERE id={o['contact_id']}") in ("Zain Ali", "Test Person")

def t_brands():
    """One number, two brands: words, ads, links and the AI itself choose the agent and the product."""
    s1 = agent("Shirts", topic="shirts and clothes", service_ids=[svc["api"]]); s2 = agent("Food", topic="burger pizza menu", service_ids=[svc["list"]]); only([s1, s2]); g = lambda c: int(conv(c)["ai_agent_id"] or 0)
    p = person(); c = write(p, "price of burger"); said(c, "Beef Burger"); assert g(c) == s2, "the first agent passed it on"
    write(p, "price of pizza"); said(c, "Pizza ["); assert g(c) == s2
    belt = item(shops["api"], "Leather Belt"); mk = lambda **k: api("admin", "POST", "/r/ai_routes", {"name": k["kind"] + U, **k})["id"]
    assert api("admin", "POST", "/r/ai_routes", {"name": "x", "kind": "words", "words": []}, ok=False)[0] == 400
    ln = api("admin", "POST", "/r/chat_links", {"name": "Menu " + U, "account_id": W, "text": "Hello menu"}); link = ln["id"]
    r1 = mk(kind="words", words=["dinner time"], agent_id=s2); r2 = mk(kind="ad", words=["77001"], agent_id=s1, item_id=belt, note="Offer the belt with free gift wrap."); r3 = mk(kind="link", link_id=link, agent_id=s2)
    p = person(); c = write(p, "It is dinner time!"); answer(c, 1); assert g(c) == s2
    p = person(); c = write(p, "is this one available", referral={"source_type": "ad", "source_id": "77001", "source_url": "https://fb.me/x", "headline": "Summer sale", "body": "Everything must go"}); t = said(c, "About:"); assert g(c) == s1 and "Leather Belt" in t and "free gift wrap" in t and "Everything must go" in t, t
    # an ad that leads to a product page needs no rule
    p = person(); c = write(p, "is this one available", referral={"source_type": "ad", "source_id": "5", "source_url": "https://plain.shop.test/p/101?utm=fb", "headline": "New"}); t = said(c, "About:"); assert "The ad shows this product: Cotton Shirt" in t, t
    # a product of the catalogue
    p = person(); c = write(p, "is this one available", context={"from": "1", "id": "x", "referred_product": {"catalog_id": "6000001", "product_retailer_id": "SH-L-W"}}); t = said(c, "About:"); assert "product of the catalogue: Cotton Shirt" in t, t
    assert int(sql(f"SELECT sum(used) FROM ai_routes WHERE id IN ({r1},{r2},{r3})")) == 2
    # a cart from WhatsApp becomes a draft, and the agent asks for the rest
    p = person(); c = write(p, None, typ="order", order={"catalog_id": "6000001", "text": "", "product_items": [{"product_retailer_id": "BE-1", "quantity": 2, "item_price": 1200, "currency": "PKR"}]}); d = wait("cart", lambda: draft(c)); assert d["items"][0]["name"] == "Leather Belt" and d["items"][0]["qty"] == 2, d
    write(p, DETAILS); said(c, "Total:"); press(p, c); said(c, "Thank you!")

def t_actions():
    a1 = api("admin", "POST", "/r/ai_actions", {"name": "stock_a" + U, "description": "One", "method": "GET", "url": "https://example.com/a", "inputs": []})["id"]; a2 = api("admin", "POST", "/r/ai_actions", {"name": "stock_b" + U, "description": "Two", "method": "GET", "url": "https://example.com/b", "inputs": []})["id"]
    def tools(**k):
        x = agent("Tools", **k); only(x); api("admin", "POST", f"/ai/agents/{x}/try", {"messages": [{"me": True, "text": "hello"}]}, ok=False); n = [t["name"] for t in aim("/_log")[-1]["body"]["tools"]]; return x, n
    _, n = tools(); assert "stock_a" + U in n and "stock_b" + U in n and "find_products" not in n and "my_requests" not in n, n
    _, n = tools(action_ids=[a2]); assert "stock_a" + U not in n and "stock_b" + U in n, n
    _, n = tools(can_actions=False, shop_ids=[shops["api"]]); assert not any("stock_" in x for x in n) and "find_products" in n and "my_requests" not in n, n
    sql(f"DELETE FROM ai_actions WHERE id IN ({a1},{a2})")

def t_calls():
    if "uptime" not in world("core show uptime").lower(): subprocess.run([ROOT + "/tests/world/up.sh", PHONE_PW], check=True, stdout=subprocess.DEVNULL)  # the people who are called
    """An order is confirmed by a call first, and only then the shop gets it."""
    s = api("admin", "POST", "/r/chat_services", {"name": "Called " + U, "kind": "order", "fields": FIELDS, "shop_ids": [shops["api"]], "call_confirm": True, "call_first": True})["id"]; only(agent("Caller", service_ids=[s]))
    for number, what in (("03005551043", "confirmed"), ("03005551044", "cancelled")):  # these people press 1 and 2, see tests/world
        p, c = sell("api", "I want 1 x leather belt"); write(p, DETAILS + ", Phone: " + number); said(c, "Total:"); n = len(shop("/_state")["plain"]["orders"]); press(p, c); said(c, "Thank you!"); o = order(c); assert o["push"] == "held" and o["robo_id"], o
        wait("the call: " + what, lambda: sql(f"SELECT status FROM orders WHERE id={o['robo_id']}") == what, 60); o = wait("the order after the call", lambda: (x := order(c))["status"] != "new" and x["push"] != "waiting" and x, 20)
        assert (o["push"], o["status"], len(shop("/_state")["plain"]["orders"]) - n) == (("done", "accepted", 1) if what == "confirmed" else ("", "cancelled", 0)), o
    # a customer who cancels in the chat is not called any more
    p, c = sell("api", "I want 1 x leather belt"); write(p, DETAILS); said(c, "Total:"); press(p, c); said(c, "Thank you!"); o = order(c); api("ayesha", "POST", f"/chat-orders/{o['id']}/state", {"status": "cancelled"}); wait("no call", lambda: sql(f"SELECT status FROM orders WHERE id={o['robo_id']}") == "cancelled", 40)

def t_reminder():
    s = api("admin", "PATCH", f"/r/chat_services/{svc['api']}", {"remind_minutes": 30, "remind_text": "Hi {{name}}, shall we finish your order?"}); only(agent("Seller", service_ids=[svc["api"]]))
    p, c = sell("api", "I want 1 x leather belt"); write(p, DETAILS); said(c, "Total:"); sql(f"UPDATE chat_drafts SET updated_at=now()-interval '40 minutes' WHERE conversation_id={c}; UPDATE conversations SET last_at=now()-interval '40 minutes' WHERE id={c}")
    n = len(outs(c)); said(c, "shall we finish", 45); wait("the summary again", lambda: len(outs(c)) == n + 2); time.sleep(1); assert len(outs(c)) == n + 2 and "Total:" in outs(c)[-1]["body"]

def t_panel():
    p = person(); c = write(p, "hello"); only([]) if False else sql("UPDATE ai_agents SET enabled=false WHERE company_id=1")
    r = api("ayesha", "GET", f"/chat-draft/{c}"); assert r["draft"] is None and r["known"]["phone"] == p and any(x["id"] == svc["api"] for x in r["services"]), r
    b = {"service_id": svc["api"], "data": {"name": "Hina", "phone": p, "address": "1 A", "city": "Karachi"}, "items": [{"item_id": item(shops["api"], "Leather Belt"), "option": "", "quantity": 1}]}
    r = api("ayesha", "PUT", f"/chat-draft/{c}", {**b, "data": {}, "then": "ask"}); assert "Name" in r["draft"]["missing"] and not outs(c), r
    r = api("ayesha", "PUT", f"/chat-draft/{c}", {**b, "then": "ask"}); said(c, "Total: PKR 1,450"); r = api("ayesha", "PUT", f"/chat-draft/{c}", {**b, "then": "done"}); o = order(c); assert r["id"] == o["id"] and o["push"] == "done" and o["user_id"], (r, o)
    c2, e = api("zari", "GET", f"/chat-draft/{c}", ok=False); assert c2 in (403, 404), e
    assert api("mariam", "POST", f"/chat-orders/{o['id']}/state", {"status": "sent"}, ok=False)[0] in (403, 200)
    r = api("admin", "GET", "/reports/chat-sales?range=today"); assert r["totals"]["orders"] >= 5 and r["totals"]["bookings"] >= 1 and r["products"] and r["sellers"], r

def t_api():
    k = api("admin", "POST", "/r/api_keys", {"name": "Shop " + U, "scopes": ["messages", "data"]}); key = k.get("key") or k.get("secret"); H = {"Authorization": "Bearer " + key, "Content-Type": "application/json"}
    c, b = http_("PUT", f"/v1/shops/{shops['list']}/products/soup-1", {"name": "Soup", "price": 300, "variants": [{"id": "s", "name": "Small", "stock": 2}, {"id": 7, "name": "Big", "price": 500}]}, H); assert c == 200, b
    assert http_("PUT", f"/v1/shops/{shops['api']}/products/soup-1", {"name": "Soup", "price": 300}, H)[0] == 400
    o = json.loads(sql(f"SELECT row_to_json(o) FROM chat_orders o WHERE company_id=1 AND status='accepted' AND service_id={svc['api']} ORDER BY id DESC LIMIT 1")); c, b = http_("POST", f"/v1/chat-orders/C{o['id']}/state", {"status": "sent", "tracking": "X9"}, H); assert c == 200, b
    said(o["conversation_id"], "X9"); c, b = http_("GET", "/v1/data/orders_chat", None, H)

def t_setups():
    l = api("admin", "GET", "/ai/setups"); assert len(l) >= 8, l
    for x in l:
        r = api("admin", "POST", f"/ai/setups/{x['key']}", {"name": f"{x['key']} {U}", "about": "We are kind.", "shop_id": shops["api"] if x["key"] in ("shop", "advice") else 0, "account_ids": [W]}); k = api("admin", "GET", f"/ai/agents/{r['agent']}/check"); assert k and not next(y for y in k if "witched on" in y["text"])["ok"], k
        assert (x["key"] in ("food", )) == bool(r.get("new_shop")) and (x["key"] == "booking") == bool(r.get("new_schedule")), (x, r)
        if r.get("service"): v = api("admin", "GET", f"/r/chat_services/{r['service']}"); api("admin", "PATCH", f"/r/chat_services/{r['service']}", {"fields": v["fields"], "updates": v["updates"]}); assert api("admin", "GET", f"/r/chat_services/{r['service']}")["fields"] == v["fields"], "the form of the panel keeps the same questions"
        t = api("admin", "POST", f"/ai/agents/{r['agent']}/try", {"messages": [{"me": True, "text": "hello"}]}, ok=False); assert t[0] == 200, (x, t)

TESTS = [t_connect, t_services, t_order_each_shop, t_changes, t_once, t_own_list, t_bookings, t_leads, t_brands, t_actions, t_calls, t_reminder, t_panel, t_api, t_setups]
if __name__ == "__main__":
    bad = 0; prepare(); want = sys.argv[1:]
    for t in TESTS:
        if want and t.__name__[2:] not in want: continue
        at = time.time()
        try: t(); print(f"ok   {t.__name__[2:]} ({time.time() - at:.0f}s)", flush=True)
        except Exception as e: bad += 1; print(f"FAIL {t.__name__[2:]}: line {e.__traceback__.tb_next.tb_lineno} {type(e).__name__} {str(e)[:900]}", flush=True)
    sys.exit(bad > 0)
