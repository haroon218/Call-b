#!/usr/bin/env python3
"""Customers who pass through the phones and the other modules, with real calls on both sides.
Needs the phones (tests/world/up.sh), aimock, smsmock. Nothing else may call at the same time. Usage: python3 tests/wholecalls.py [name ...]"""
import json, sys, time, traceback, uuid
from live import act, agent, api, call_in, call_row, ended, http_, last_id, new_call, quiet, setup, sql, state, status, wait
N = str(uuid.uuid4().int)[:4]; made = {}

def person(name, end):
    """A customer whose phone behaves as the last two digits say: 43 confirms, 48 waits for words, 47 says hello."""
    p = f"92303{N}7{end}"; assert len(p) == 12; return api("admin", "POST", "/r/contacts", {"name": name, "phone": "+" + p})["id"], p
def hist(k, kind=""): return api("admin", "GET", f"/contacts/{k}/timeline" + (f"?kind={kind}" if kind else ""))
def missed(p): d = api("admin", "GET", "/missed"); return [x for x in (d["rows"] if isinstance(d, dict) else d) if p in json.dumps(x) and not x.get("spoken_at")]

def t_missed():
    """Nobody picks up: the call is on the list of missed calls with its customer. A colleague calls back, the call is written down, a ticket keeps it, and the list is empty again."""
    import calltext as ct
    ct.t_setup(); quiet(); k, p = person(f"Huma Missed {N}", "48"); a = last_id(); call_in("922135550101", "short", p); n = new_call(a); r = ended(n, 30); assert r["result"] == "abandoned" and r["contact_id"] == k, r
    m = wait("the list of missed calls", lambda: missed(p)); assert f"Huma Missed {N}" in json.dumps(m[0]), m
    # the way back, from the contact
    a = last_id(); api("bilal", "POST", "/desk/dial", {"number": p, "contact_id": k}); c = new_call(a); status(c, "talking", 30); assert call_row(c)["contact_id"] == k
    time.sleep(.5); from calltext import channels, play
    l = channels(); cust = next(x[0] for x in l if x[1] == "caller" or x[2] == "48"); mine = next(x[0] for x in l if x[0] != cust and "PJSIP/" in x[0])
    from live import world
    world(f"channel redirect {cust} caller,guided,1"); world(f"channel redirect {mine} caller,guided,1"); time.sleep(.6); play(mine, "Northwind Living, how can I help you?"); play(cust, "Hello, my lamp is broken."); play(mine, "We send a new lamp tomorrow.")
    act("bilal", c, "hangup"); r = ended(c); assert r["result"] == "answered"; api("bilal", "POST", f"/calls/{c}/wrapup", {"notes": "Wants a new lamp", "done": True})
    d = ct.done(c); assert [x["who"] for x in d["lines"]] == ["agent", "customer", "agent"], d["lines"]; wait("the score", lambda: sql(f"SELECT count(*) FROM qa_reviews WHERE call_id={c}") != "0", 40)
    wait("nothing left to call back", lambda: not missed(p)); t = api("bilal", "POST", "/tickets/new", {"subject": f"Broken lamp {N}", "call_id": c})["id"]; g = api("admin", "GET", f"/tickets/{t}"); assert g["ticket"]["contact_id"] == k and g["call"]["id"] == c and g["call"]["may"], g["call"]
    h = {x["type"]: x["n"] for x in hist(k)["kinds"]}; assert h.get("call") == 2 and h.get("ticket") == 1, h; x = json.dumps(hist(k, "call")["items"]); assert "Wants a new lamp" in x, x

def t_order():
    """The shop's order is confirmed by a robo call, a parcel follows with nothing but the order number, and the next order of this customer knows it."""
    quiet(); k, p = person(f"Omar Parcel {N}", "43"); sql("UPDATE robocall_templates SET window_start='00:00',window_end='23:59' WHERE company_id=1; UPDATE companies SET balance=greatest(balance,500) WHERE id=1")
    key = api("admin", "POST", "/r/api_keys", {"name": f"T {N}", "scopes": ["orders"]}); made["key"] = key["id"]; key = key.get("key") or key["once"]["key"]
    def order(no): c, b = http_("POST", "/v1/orders", {"id": no, "number": no, "customer_name": "O. Parcel", "phone": "0" + p[2:], "amount": 4500, "currency": "PKR", "items": [{"name": "Lamp", "qty": 1}], "address": "House 1, Street 2", "city": "Lahore"}, {"Authorization": "Bearer " + key}); assert c == 200, b; return json.loads(b)["order"]["id"]
    o = order(f"P{N}1"); wait("the customer to confirm", lambda: sql(f"SELECT status FROM orders WHERE id={o}") == "confirmed", 70); c = int(sql(f"SELECT last_call_id FROM orders WHERE id={o}")); assert call_row(c)["contact_id"] == k and sql(f"SELECT contact_id FROM orders WHERE id={o}") == str(k)
    x = f"TW{N}{int(time.time()) % 100000}"; cour = api("admin", "GET", "/r/couriers")["rows"][0]["id"]; api("admin", "POST", "/parcels", {"rows": [{"number": x, "courier_id": cour, "order": f"P{N}1"}]}); q = json.loads(sql(f"SELECT row_to_json(p) FROM parcels p WHERE company_id=1 AND number='{x}'")); assert q["contact_id"] == k and q["phone"] == p, q
    api("admin", "POST", f"/parcels/{q['id']}/state", {"state": "delivered"}); h = {y["type"] for y in hist(k)["kinds"]}; assert {"call", "order", "parcel"} <= h, h; two = order(f"P{N}2"); r = json.loads(sql(f"SELECT row_to_json(o) FROM orders o WHERE id={two}")); assert r["past_orders"] >= 1, r; api("admin", "PATCH", f"/r/orders/{two}", {"status": "cancelled"}, ok=False)

def t_never():
    """“Never call me again” to an agent: the dialer, the robo calls and the click on the number all know it. An order is still confirmed, because the customer asked for it."""
    quiet(); k, p = person(f"Nadia Never {N}", "47"); api("admin", "PATCH", f"/r/contacts/{k}", {"tags": [f"never{N}"]}); never = api("admin", "POST", "/r/dispositions", {"name": f"T Never {N}", "kind": "dnc"})["id"]; made["disp"] = never; a = last_id(); api("bilal", "POST", "/desk/dial", {"number": p, "contact_id": k}); c = new_call(a); status(c, "talking", 30); act("bilal", c, "hangup"); ended(c)
    api("bilal", "POST", f"/calls/{c}/wrapup", {"disposition_id": never, "notes": "", "done": True}); wait("the list of numbers nobody calls", lambda: sql(f"SELECT 1 FROM dnc WHERE company_id=1 AND phone='{p}'") == "1")
    s = api("admin", "POST", "/r/segments", {"name": f"T Never {N}", "match": "all", "rules": [{"field": "tag", "op": "is", "value": f"never{N}"}]})["id"]; made["seg"] = s
    n = api("admin", "POST", "/r/outreach", {"name": f"T Never {N}", "channel": "call", "segment_id": s, "from_hour": 0, "to_hour": 24, "content": {"text": "Hello", "lang": "en", "keys": [], "attempts": 1, "times": 1}})["id"]; made["out"] = n; assert api("admin", "GET", f"/outreach/{n}/reach")["reach"] == 0, "robo calls leave them out"
    m = api("admin", "POST", "/r/campaigns", {"name": f"T Never {N}", "mode": "preview", "queue_id": int(sql("SELECT id FROM queues WHERE company_id=1 AND name='Sales'"))})["id"]; made["camp"] = m; r = api("admin", "POST", f"/campaigns/{m}/import", {"csv": f"name,phone\nNadia,{p}\n", "map": {"name": "name", "phone": "phone"}}); assert r["blocked"] == 1 and r["added"] == 0, r; assert sql(f"SELECT count(*) FROM campaign_contacts WHERE campaign_id={m} AND status NOT IN ('dnc','skipped')") == "0"
    calls = lambda: sql(f"SELECT count(*) FROM calls WHERE company_id=1 AND to_number='{p}'"); a = calls(); r = api("bilal", "POST", "/desk/dial", {"number": "0" + p[2:]}, ok=False); assert r[0] == 409 and r[1]["error"]["code"] == "do_not_call" and "do not call" in r[1]["error"]["message"], r
    time.sleep(2); assert calls() == a, "nobody was called"; a = last_id(); api("bilal", "POST", "/desk/dial", {"number": p, "sure": True}); c = new_call(a); status(c, "talking", 30); act("bilal", c, "hangup"); ended(c)

def clean():
    from ai import aim
    aim("/_tones", {})
    for res, x in (("api_keys", "key"), ("dispositions", "disp"), ("segments", "seg"), ("outreach", "out"), ("campaigns", "camp")):
        if x in made: api("admin", "DELETE", f"/r/{res}/{made[x]}", ok=False)
    sql(f"DELETE FROM dnc WHERE company_id=1 AND phone LIKE '92303{N}%'")

TESTS = [t_missed, t_order, t_never]
if __name__ == "__main__":
    names, bad = sys.argv[1:], 0; setup()
    try:
        for t in TESTS:
            if names and t.__name__[2:] not in names: continue
            try: a = time.time(); t(); print(f"PASS {t.__name__[2:]} {time.time() - a:.0f}s", flush=True)
            except Exception: bad += 1; print(f"FAIL {t.__name__[2:]}", flush=True); traceback.print_exc()
    finally: clean()
    sys.exit(bad)
