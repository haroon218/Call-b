#!/usr/bin/env python3
"""Parcels: couriers that are set up in the panel, numbers from orders, the AI that knows where a parcel is, messages to customers, news from the courier, the API.
Needs metamock :9100, aimock :9200, shopmock :9300 and courmock :9500."""
import json, time, urllib.error, urllib.request
import shops as S
from shops import FIELDS, U, agent, api, only, order, outs, person, said, sql, wait, write
from live import BASE, http_ as raw_
def http_(*a): c, b = raw_(*a); return c, json.loads(b)
def cour(path, data=None): return json.loads(urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:9500" + path, json.dumps(data).encode() if data is not None else None)).read())
def move(n, status, **k): cour("/_set", {"number": n, "status": status, **k})
def parcel(where): return json.loads(sql(f"SELECT coalesce((SELECT row_to_json(p) FROM parcels p WHERE company_id=1 AND {where} ORDER BY id DESC LIMIT 1),'{{}}')"))
def soon(n): api("admin", "POST", f"/parcels/{parcel(f'number=$${n}$$')['id']}/look", {})  # as the loop does every few minutes
def state(n, s, secs=20): return wait(f"{n} is {s}: {parcel(f'number=$${n}$$').get('state')}", lambda: (x := parcel(f"number='{n}'")).get("state") == s and x, secs)
MEANS = [{"state": "booked", "words": ["booked"]}, {"state": "on_way", "words": ["in transit", "arrived at"]}, {"state": "out", "words": ["out for delivery"]}, {"state": "failed", "words": ["not delivered"]}, {"state": "delivered", "words": ["delivered"]}, {"state": "returned", "words": ["returned to shipper"]}]
ASK = {"method": "GET", "url": "http://127.0.0.1:9500/v1/track/{{number}}", "body": "", "state_path": "data.shipment.status", "words_path": "data.shipment.events.-1.text", "place_path": "data.shipment.events.-1.city", "time_path": "data.shipment.events.-1.at", "expected_path": "data.shipment.eta", "means": MEANS}
R = "/r/couriers"; cid = {}

def prepare():
    global CASES
    CASES = api("admin", "GET", "/case-setup")["setup"]; api("admin", "PUT", "/case-setup", {**CASES, "enabled": False})  # with it, tests/returns.py
    S.prepare(); cour("/_reset", {}); sql("DELETE FROM parcels WHERE company_id=1; DELETE FROM couriers WHERE company_id=1; DELETE FROM parcel_texts WHERE company_id=1")
    for st, t in (("on_way", "Hi {{name}}, {{number}} is on the way with {{courier}}."), ("out", "It comes today, {{name}}."), ("failed", "Nobody was there. When are you at home?"), ("delivered", "Your parcel arrived.")): api("admin", "POST", "/r/parcel_texts", {"state": st, "enabled": True, "text": t})

def t_couriers():
    bad = lambda f, **k: (lambda r: (r[0] == 400 and r[1]["error"]["field"] == f) or (_ for _ in ()).throw(AssertionError((f, r))))(api("admin", "POST", R, {"name": "X", **k}, ok=False))
    bad("link", link="https://x.example.com/track"); bad("patterns", patterns=["*"]); bad("url", recipe={**ASK, "url": "https://x.example.com/track"}); bad("url", recipe={**ASK, "url": "https://{{number}}.example.com/"}); bad("state_path", recipe={**ASK, "state_path": ""}); bad("means", recipe={**ASK, "means": [{"state": "lost", "words": ["x"]}]})
    cid["fast"] = api("admin", "POST", R, {"name": "Fast Courier", "patterns": ["FC-########"], "link": "https://fast.example.com/t?n={{number}}", "recipe": ASK, "credentials": "X-Api-Key: wrong", "every_minutes": 15})["id"]
    cid["form"] = api("admin", "POST", R, {"name": "Form Express", "patterns": ["@@########@@"], "recipe": {**ASK, "method": "POST", "url": "http://127.0.0.1:9500/form/track", "body": "number={{number}}"}})["id"]
    cid["page"] = api("admin", "POST", R, {"name": "Page Post", "patterns": ["9##########"], "link": "https://post.example.com/{{number}}"})["id"]
    cid["push"] = api("admin", "POST", R, {"name": "Push Post", "patterns": ["PP*"], "recipe": {"number_path": "parcel.no", "state_path": "parcel.state", "place_path": "parcel.city", "means": MEANS}})["id"]
    move("FC-10000001", "In Transit", text="Arrived at hub", city="Lahore", eta="Friday"); K = f"/couriers/{cid['fast']}/check"
    c, e = api("admin", "POST", K, {"number": "FC-10000001"}, ok=False); assert c == 502 and "Wrong key" in e["error"]["message"], e
    api("admin", "PATCH", f"{R}/{cid['fast']}", {"credentials": "X-Api-Key: courier-key"}); r = api("admin", "POST", K, {"number": "FC-10000001"}); assert r["state"] == "on_way" and r["place"] == "Lahore" and r["expected"] == "Friday" and r["fits"] and r["page"].endswith("n=FC-10000001"), r
    c, e = api("admin", "POST", K, {"number": "FC-99999999"}, ok=False); assert c == 502 and "No such parcel" in e["error"]["message"], e
    x = api("admin", "GET", f"{R}/{cid['fast']}"); assert "credentials" not in x and "courier-key" not in json.dumps(x), x
    assert api("ayesha", "GET", R)["total"] == 4 and api("ayesha", "POST", R, {"name": "No"}, ok=False)[0] == 403 and api("ayesha", "POST", K, {"number": "1234"}, ok=False)[0] == 403

def t_from_orders():
    """A shop gives an order a number: the parcel is there, the customer hears each step once, the order goes along."""
    s = api("admin", "POST", "/r/chat_services", {"name": "Order " + U, "kind": "order", "fields": FIELDS, "shop_ids": [api("admin", "POST", "/r/chat_shops", {"name": "Own " + U, "platform": "list", "currency": "PKR", "delivery": {"price": 0, "elsewhere": True, "areas": []}})["id"]]})["id"]
    p = person(); c = write(p, "hello", name="Rabia Khan"); n = "FC-20000001"; move(n, "Booked", text="Shipment booked")
    o = int(sql(f"INSERT INTO chat_orders(company_id,conversation_id,contact_id,name,phone,kind,service_id,status,tracking,data) SELECT 1,id,contact_id,'Rabia Khan','{p}','order',{s},'accepted','{n}','{{\"city\":\"Lahore\"}}' FROM conversations WHERE id={c} RETURNING id").split()[0])
    x = state(n, "booked", 25); assert x["order_id"] == o and x["conversation_id"] == c and x["courier_id"] == cid["fast"] and x["city"] == "Lahore" and x["phone"] == p, x
    move(n, "In Transit", text="Arrived at Multan", city="Multan"); soon(n); state(n, "on_way"); assert said(c, "is on the way") == f"Hi Rabia, {n} is on the way with Fast Courier."; assert order(c)["status"] == "sent", order(c)
    move(n, "In Transit", text="Arrived at Lahore", city="Lahore"); soon(n); wait("the new place", lambda: parcel(f"number='{n}'")["place"] == "Lahore"); assert len(parcel(f"number='{n}'")["history"]) == 3
    move(n, "Out for delivery"); soon(n); state(n, "out"); said(c, "It comes today, Rabia.")
    move(n, "Not Delivered - customer not at home"); soon(n); state(n, "failed"); said(c, "Nobody was there")
    move(n, "Out for delivery"); soon(n); state(n, "out"); move(n, "Delivered"); soon(n); x = state(n, "delivered"); said(c, "Your parcel arrived"); assert order(c)["status"] == "done" and x["look_at"] is None and x["delivered_at"], x
    b = [m["body"] for m in outs(c)]; assert sum("on the way with" in m for m in b) == 1 and sum("comes today" in m for m in b) == 1, b
    # a chat service with its own words for a sent order: only those are sent
    api("admin", "PATCH", f"/r/chat_services/{s}", {"updates": [{"status": "sent", "text": "Sent! {{tracking}}", "template_id": 0}]}); p = person(); c = write(p, "hello"); n = "FC-20000002"; move(n, "In Transit")
    sql(f"INSERT INTO chat_orders(company_id,conversation_id,contact_id,name,phone,kind,service_id,status,tracking) SELECT 1,id,contact_id,'Ali','{p}','order',{s},'accepted','{n}' FROM conversations WHERE id={c}"); state(n, "on_way", 25); said(c, "Sent!"); time.sleep(1); assert not any("on the way" in m["body"] for m in outs(c)), outs(c)

def t_ai():
    only(agent("Helper")); p = person(); n = "FC-30000001"; move(n, "In Transit", text="Arrived at Karachi", city="Karachi", eta="Monday")
    c = write(p, "where is my parcel?", name="Omar"); said(c, "No parcel is known")
    write(p, f"where is my parcel {n}"); t = said(c, "Arrived at Karachi"); assert "Fast Courier" in t and "Expected: Monday" in t and "n=" + n in t, t
    x = parcel(f"number='{n}'"); assert x["conversation_id"] == c and x["state"] == "on_way" and not any("is on the way with" in m["body"] and m["body"].startswith("Hi") for m in outs(c)), x  # it was said, no second message
    move(n, "Out for delivery", city="Karachi"); sql(f"UPDATE parcels SET looked_at=now()-interval '1 hour' WHERE number='{n}'"); write(p, "where is my parcel now"); said(c, "out for delivery today")
    write(p, "where is my parcel FC-31000009"); said(c, "Nobody knows the number"); assert not parcel("number='FC-31000009'")
    write(p, "where is my parcel 91234567890"); t = said(c, "https://post.example.com/91234567890"); assert "Page Post" in t
    q = person(); d = write(q, f"where is my parcel {n}"); t = said(d, "Fast Courier"); assert parcel(f"number='{n}'")["conversation_id"] == c and "Omar" not in t, t  # who has the number may ask, but learns no name
    a = agent("Silent", can_parcels=False); only(a); r = person(); e = write(r, "where is my parcel?"); time.sleep(3); assert not any("parcel is known" in m["body"] for m in outs(e)), outs(e)

def t_words():
    """Words that nobody explained do not change anything, and wait for a person. Breaks of the courier do not lose a parcel."""
    n = "FC-40000001"; move(n, "In Transit"); r = api("ayesha", "POST", "/parcels", {"rows": [{"number": n, "phone": "03001234567", "name": "Zoya"}]}); assert r == {"added": 1, "known": 0}, r; x = state(n, "on_way"); assert x["phone"] == "923001234567"
    move(n, "Held at customs"); soon(n); wait("the new word", lambda: api("admin", "GET", f"{R}/{cid['fast']}")["unknown"] == ["Held at customs"]); assert parcel(f"number='{n}'")["state"] == "on_way" and parcel(f"number='{n}'")["words"] == "Held at customs"
    m = [{**w, "words": w["words"] + ["held at customs"]} if w["state"] == "failed" else w for w in MEANS]; api("admin", "PATCH", f"{R}/{cid['fast']}", {"recipe": {**ASK, "means": m}}); assert api("admin", "GET", f"{R}/{cid['fast']}")["unknown"] == []; state(n, "failed")
    cour("/_next", {"status": 500}); c, e = api("ayesha", "POST", f"/parcels/{parcel(f'number=$${n}$$')['id']}/look", {}, ok=False); assert c == 502 and "tracking service is down" in e["error"]["message"], e; assert "down" in api("admin", "GET", f"{R}/{cid['fast']}")["last_error"]
    move(n, "Delivered"); api("ayesha", "POST", f"/parcels/{parcel(f'number=$${n}$$')['id']}/look", {}); state(n, "delivered"); assert api("admin", "GET", f"{R}/{cid['fast']}")["last_error"] == ""
    move("AB12345678CD", "Delivered"); api("ayesha", "POST", "/parcels", {"rows": [{"number": "ab 1234 5678 cd"}, {"number": "91111111111", "phone": "+923001234567"}]}); wait("a form courier", lambda: parcel("number_key='AB12345678CD'")["looks"] > 0 and True)
    assert api("ayesha", "POST", "/parcels", {"rows": [{"number": "AB12345678CD"}]})["known"] == 1

def t_news():
    h = sql(f"SELECT hook FROM couriers WHERE id={cid['push']}").strip(); post = lambda b, k=h: http_("POST", "/parcel-hook/" + k, b, {"Content-Type": "application/json"})
    p = person(); c = write(p, "hello", name="Hina"); n = "PP77"; api("ayesha", "POST", "/parcels", {"rows": [{"number": n + "001", "conversation_id": c}]})
    assert post({"parcel": {"no": n + "001", "state": "out for delivery", "city": "Quetta"}})[0] == 200; x = state(n + "001", "out"); assert x["place"] == "Quetta"; said(c, "It comes today, Hina.")
    s, b = post({"parcel": {"no": "PP-other", "state": "delivered"}}); assert s == 200 and b["known"] is False, b; assert post({"x": 1}, "0" * 32)[0] == 404
    # a hint for a courier that can be asked is never believed by itself
    h2 = sql(f"SELECT hook FROM couriers WHERE id={cid['fast']}").strip(); api("admin", "PATCH", f"{R}/{cid['fast']}", {"recipe": {**ASK, "number_path": "no"}}); n = "FC-50000001"; move(n, "In Transit"); api("ayesha", "POST", "/parcels", {"rows": [{"number": n}]}); state(n, "on_way"); post({"no": n, "data": {"shipment": {"status": "Delivered"}}}, h2); time.sleep(1.5); assert parcel(f"number='{n}'")["state"] == "on_way"

def t_people():
    i = parcel("number='PP77001'")["id"]; r = api("ayesha", "POST", f"/parcels/{i}/state", {"state": "delivered", "words": "Taken by the neighbour"}); assert r["state"] == "delivered"; assert parcel(f"id={i}")["history"][-1]["words"] == "Taken by the neighbour"
    assert api("ayesha", "POST", f"/parcels/{i}/state", {"state": "lost"}, ok=False)[0] == 400
    for m, u in (("POST", f"/parcels/{i}/look"), ("GET", f"/r/parcels/{i}"), ("POST", f"/couriers/{cid['fast']}/check")): assert api("zari", m, u, {} if m == "POST" else None, ok=False)[0] in (403, 404), u
    r = api("admin", "GET", "/reports/parcels?days=7"); assert r["totals"]["n"] >= 6 and r["totals"]["delivered"] >= 3 and any(x["name"] == "Fast Courier" for x in r["couriers"]) and r["cities"], r

def t_api():
    k = api("admin", "POST", "/r/api_keys", {"name": "Parcels " + U, "scopes": ["parcels", "data"]}); H = {"Authorization": "Bearer " + (k.get("key") or k.get("secret")), "Content-Type": "application/json"}
    c, b = http_("POST", "/v1/parcels", {"number": "FC-60000001", "phone": "+923007654321", "name": "Sara", "order": "1042", "city": "Lahore"}, H); assert c == 200 and b["courier"] == "Fast Courier" and b["order"] == "1042" and b["url"].endswith("FC-60000001"), b
    c, b = http_("POST", "/v1/parcels", {"number": "OWN-1", "courier": "Page Post", "state": "out", "words": "With our own driver"}, H); assert c == 200 and b["state"] == "out", b
    c, b = http_("GET", "/v1/parcels/own-1", None, H); assert c == 200 and b["words"] == "With our own driver", b
    assert http_("POST", "/v1/parcels", {"number": "OWN-2", "courier": "Nobody"}, H)[0] == 400 and http_("GET", "/v1/parcels/none", None, H)[0] == 404
    c, b = http_("GET", "/v1/data/parcels", None, H); assert c == 200 and any(x["number"] == "OWN-1" for x in b.get("rows", b.get("data", []))), list(b)

TESTS = [t_couriers, t_from_orders, t_ai, t_words, t_news, t_people, t_api]
if __name__ == "__main__":
    import sys
    prepare(); bad = 0; want = sys.argv[1:]
    for t in TESTS:
        if want and t.__name__[2:] not in want and t is not t_couriers: continue
        a = time.time()
        try: t(); print(f"ok   {t.__name__[2:]} ({time.time() - a:.0f}s)", flush=True)
        except Exception as e: bad += 1; print(f"FAIL {t.__name__[2:]}: line {e.__traceback__.tb_next.tb_lineno} {type(e).__name__} {str(e)[:900]}", flush=True)
    api("admin", "PUT", "/case-setup", CASES); sys.exit(bad > 0)
