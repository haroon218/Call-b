#!/usr/bin/env python3
"""Areas, routes and visits: the area of an address, the best way, arriving, the list of things to do, photos, an order on the spot, visits that
repeat, telling customers, days that are over, rights, and the links to groups, automations, the history, the API and the report.
Usage: python3 tests/visits.py [case ...]   Needs: the server. No Asterisk."""
import datetime, io, json, sys, time, traceback, urllib.request, zipfile
sys.path.insert(0, __file__.rsplit("/", 1)[0])
from live import api, http_, sql, wait, BASE, tokens

import faulthandler; faulthandler.dump_traceback_later(100, exit=False)
T = {}; U = str(int(time.time()))[-6:]
def t(f): T[f.__name__[2:]] = f; return f
def no(c, b, code, word=""): assert c == code and word in json.dumps(b), (c, b)
def add(name, who="admin", **v): return api(who, "POST", "/r/contacts", {"name": name + " TV" + U, "phone": "+9230" + U[-5:] + str(len(made)).zfill(3), **v, **({} if made.append(1) else {})})["id"]
made = []
me = lambda who: int(sql(f"SELECT id FROM users WHERE email='{who}@northwind.test'"))
now = lambda: datetime.datetime.now(datetime.timezone.utc).astimezone(datetime.timezone(datetime.timedelta(hours=5)))
day = lambda n=0: (now() + datetime.timedelta(days=n)).strftime("%Y-%m-%d")
plan = lambda k, who="ayesha", d=0, **v: api(who, "POST", "/visits", {"contact_id": k, "day": day(d), **v})["ids"][0]
def clean():
    sql("DELETE FROM visit_rhythms WHERE name LIKE 'TV%'; DELETE FROM contacts WHERE name LIKE '% TV%'; DELETE FROM areas WHERE name LIKE 'TV%'; DELETE FROM visit_kinds WHERE name LIKE 'TV%'; DELETE FROM automations WHERE name LIKE 'TV%'; DELETE FROM segments WHERE name LIKE 'TV%'; DELETE FROM visit_setup WHERE company_id=1; INSERT INTO visit_setup(company_id,km_price) VALUES(1,35)")
    sql("UPDATE visit_rhythms SET ran_at=now()+interval '1 day'")
def setup(**v): return api("admin", "PUT", "/visit-setup", {"need_place": False, "block_far": False, "far_metres": 300, "tell": "", "again_days": 0, "order_as": "quote", **v})
def photo(who, n, step):
    b = "x" + U; png = bytes.fromhex("89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c6360000002000001e221bc330000000049454e44ae426082")
    data = f'--{b}\r\nContent-Disposition: form-data; name="file"; filename="shelf.png"\r\nContent-Type: image/png\r\n\r\n'.encode() + png + f"\r\n--{b}--\r\n".encode(); api(who, "GET", "/me")
    c, r = http_("POST", f"/api/visits/{n}/files?step={step}", data, {"Authorization": "Bearer " + tokens[who][0], "Content-Type": "multipart/form-data; boundary=" + b}); return c, json.loads(r)

@t
def t_areas():
    a = api("admin", "POST", "/r/areas", {"name": "TV Town", "cities": ["Testabad" + U], "user_id": me("hamza"), "assign": True, "position": 900})["id"]; b = api("admin", "POST", "/r/areas", {"name": "TV Quarter", "words": ["Lotus Colony " + U], "user_id": me("zara"), "assign": True, "position": 901})["id"]; c = api("admin", "POST", "/r/areas", {"name": "TV Circle", "lat": 10.5, "lng": 20.5, "km": 5, "position": 902})["id"]
    k = add("Town", city="testabad" + U); row = lambda n: sql(f"SELECT coalesce(area_id,0),coalesce(owner_id,0) FROM contacts WHERE id={n}").split("|")
    assert row(k) == [str(a), str(me("hamza"))], row(k)
    k2 = add("Quarter", city="Testabad" + U, address="House 4, Lotus Colony " + U); assert row(k2) == [str(b), str(me("zara"))], "a part of the address says more than the town"
    k3 = add("Owned", city="Testabad" + U, owner_id=me("bilal")); assert row(k3) == [str(a), str(me("bilal"))], "the owner stays"
    p = api("admin", "PUT", f"/contacts/{k3}/place", {"text": "https://www.google.com/maps/place/X/@10.51,20.51,17z"}); assert p["place"]["area"] == "TV Circle" and p["place"]["place_from"] == "hand", p
    p = api("admin", "PUT", f"/contacts/{k3}/place", {"area_id": b}); assert p["place"]["area_by_hand"] and p["place"]["area"] == "TV Quarter"; api("admin", "PATCH", f"/r/contacts/{k3}", {"city": "Elsewhere"}); assert row(k3)[0] == str(b), "chosen by hand stays"
    p = api("admin", "PUT", f"/contacts/{k3}/place", {"auto": True, "text": ""}); assert p["place"]["area"] is None and p["place"]["lat"] is None, p
    no(*api("admin", "PUT", f"/contacts/{k3}/place", {"text": "near the big tree"}, ok=False), 400, "two numbers")
    api("admin", "PATCH", f"/r/areas/{a}", {"cities": ["Othertown" + U]}); wait("sorted again", lambda: row(k)[0] == "0")
    for bad, w in [({"name": "TV x"}, "nobody belongs"), ({"name": "TV x", "lat": 1, "cities": ["A"]}, "middle and the radius"), ({"name": "TV x", "cities": ["A"], "assign": True}, "who gets")]: no(*api("admin", "POST", "/r/areas", bad, ok=False), 400, w)
    api("admin", "DELETE", f"/r/areas/{b}"); assert row(k2)[0] == "0" or row(k2)[0] != str(b)

@t
def t_way():
    """The best way through a day, with an agreed time in the middle."""
    sql(f"DELETE FROM field_visits WHERE user_id={me('zara')} AND day>=current_date"); pts = [(31.50, 74.30), (31.50, 74.36), (31.50, 74.32), (31.50, 74.40), (31.50, 74.34), (31.50, 74.38)]; ks = []
    for i, (a, b) in enumerate(pts): k = add(f"W{i}"); ks.append(k); api("admin", "PUT", f"/contacts/{k}/place", {"text": f"{a}, {b:.4f}"})
    near = add("Near", owner_id=me("zara")); api("admin", "PUT", f"/contacts/{near}/place", {"text": "31.501, 74.345"}); lost = add("Lost"); v = api("zara", "POST", "/visits", {"contact_ids": ks + [lost], "day": day(1)})["ids"]; assert len(v) == 7
    d = api("zara", "GET", f"/visit-day?day={day(1)}"); assert [x["id"] for x in d["rows"]] == v and d["unknown"] == 1 and d["rows"][0]["km"] == 0, d; before = d["way"]; i = api("zara", "GET", f"/visit-ideas?day={day(1)}")["rows"]; assert i[0]["id"] == near and i[0]["near"].startswith("W4") and i[0]["km"] < 1, i[:2]; assert not {x["id"] for x in i} & set(ks)
    d = api("zara", "POST", "/visit-day/order", {"day": day(1), "best": True, "lat": 31.5, "lng": 74.29}); o = [x["contact_id"] for x in d["rows"]]; assert o == [ks[0], ks[2], ks[4], ks[1], ks[5], ks[3], lost], o; assert d["way"] < before / 2, (before, d["way"]); print("   ", before, "km before,", d["way"], "km after")
    last = next(x["id"] for x in d["rows"] if x["contact_id"] == ks[3]); api("zara", "PUT", f"/visits/{last}", {"at": "09:20"}); d = api("zara", "POST", "/visit-day/order", {"day": day(1), "best": True, "lat": 31.5, "lng": 74.29}); assert d["rows"][0]["contact_id"] == ks[3] and not d["rows"][0].get("late"), [(x["name"], x["eta"]) for x in d["rows"]]
    ids = [x["id"] for x in d["rows"]][::-1]; d = api("zara", "POST", "/visit-day/order", {"day": day(1), "ids": ids}); assert [x["id"] for x in d["rows"]] == ids; assert d["rows"][-1]["late"], "says that an agreed time does not work"
    no(*api("zara", "GET", f"/visit-day?user={me('hamza')}", ok=False), 403); assert api("bilal", "GET", f"/visit-day?user={me('zara')}&day={day(1)}")["rows"]
    no(*api("zara", "POST", "/visits", {"contact_id": ks[0], "day": day(1)}, ok=False), 400, "already"); no(*api("zara", "POST", "/visits", {"contact_id": ks[0], "day": day(-1)}, ok=False), 400, "later day"); no(*api("zara", "POST", "/visits", {"contact_id": ks[0], "day": day(2), "user_id": me("hamza")}, ok=False), 400, "only for yourself")
    n = len(api("bilal", "POST", "/visits", {"contact_ids": ks, "day": day(3), "user_id": me("zara")})["ids"]); assert n == 6
    big = 0
    for i in range(60 - 7): sql(f"INSERT INTO field_visits(company_id,contact_id,user_id,day,position) VALUES(1,{ks[i % 6]},{me('zara')},'{day(1)}',{i + 50})")
    s = time.time(); api("zara", "POST", "/visit-day/order", {"day": day(1), "best": True}); big = time.time() - s; print("    60 stops in", round(big, 2), "s"); assert big < 5
    no(*api("zara", "POST", "/visits", {"contact_id": add("One more"), "day": day(1)}, ok=False), 400, "more than 60")

@t
def t_visit():
    """Arriving, the list, a photo, a signature, leaving, and the place learned from the first visit."""
    setup(); sql(f"UPDATE field_visits SET status='cancelled' WHERE user_id={me('ayesha')} AND status='there'")
    kind = api("admin", "POST", "/r/visit_kinds", {"name": "TV Check", "minutes": 20, "steps": [{"kind": "check", "label": "Shelf is tidy", "need": True}, {"kind": "number", "label": "Pieces"}, {"kind": "choice", "label": "State", "of": ["Good", "Bad"], "need": True}, {"kind": "photo", "label": "Photo of the shelf", "need": True}, {"kind": "signature", "label": "Signed"}]})
    st = {x["label"]: x["id"] for x in api("admin", "GET", f"/r/visit_kinds/{kind['id']}")["steps"]}; assert len(set(st.values())) == 5
    k = add("Shop"); n = plan(k, kind_id=kind["id"], aim="New colours"); m = plan(add("Next"), kind_id=kind["id"]); late = plan(add("Later"), d=2)
    no(*api("ayesha", "PATCH", f"/visits/{n}", {"notes": "x"}, ok=False), 409, "Arrive"); no(*api("hamza", "POST", f"/visits/{n}/in", {}, ok=False), 403)
    no(*api("ayesha", "POST", f"/visits/{late}/in", {}, ok=False), 409, "later day")
    d = api("ayesha", "POST", f"/visits/{n}/in", {"lat": 31.51, "lng": 74.34, "acc": 20}); assert d["visit"]["status"] == "there" and d["visit"]["away"] is None and len(d["steps"]) == 5
    assert sql(f"SELECT lat,lng,place_from FROM contacts WHERE id={k}") == "31.51|74.34|visit"
    no(*api("ayesha", "POST", f"/visits/{m}/in", {}, ok=False), 409, "Finish the visit")
    api("ayesha", "PATCH", f"/visits/{n}", {"answers": {st["Shelf is tidy"]: True, st["Pieces"]: 14}, "notes": "so far"}); no(*api("ayesha", "PATCH", f"/visits/{n}", {"answers": {st["State"]: "Ugly"}}, ok=False), 400, "not right")
    no(*api("ayesha", "POST", f"/visits/{n}/out", {"result": "good"}, ok=False), 422, "Still to do: State"); no(*api("ayesha", "POST", f"/visits/{n}/out", {"result": "good", "answers": {st["State"]: "Good"}}, ok=False), 422, "Photo of the shelf")
    c, r = photo("ayesha", n, st["Photo of the shelf"]); assert c == 200, r; f = api("ayesha", "GET", f"/files/of/contacts/{k}")["files"]; assert f[0]["note"] == "Photo of the shelf" and f[0]["source"] == "visit", f
    no(*api("ayesha", "POST", f"/visits/{n}/out", {"answers": {st["State"]: "Good"}}, ok=False), 400, "how it went")
    api("ayesha", "POST", f"/visits/{n}/out", {"result": "good", "notes": "Wants ten more", "answers": {st["State"]: "Good", st["Signed"]: "data:image/png;base64,iVBORw0KGgo="}, "next_day": day(7)})
    v = api("ayesha", "GET", f"/visits/{n}"); assert v["visit"]["status"] == "done" and v["visit"]["next_day"] == day(7) and v["visit"]["notes"] == "Wants ten more" and len(v["files"]) == 1, v
    no(*api("ayesha", "PUT", f"/visits/{n}", {"day": day(3)}, ok=False), 409, "still planned")
    sql(f"UPDATE contacts SET lat=31.6,lng=74.5 WHERE id=(SELECT contact_id FROM field_visits WHERE id={m})"); setup(block_far=True, need_place=True)
    no(*api("ayesha", "POST", f"/visits/{m}/in", {}, ok=False), 422, "no_place"); no(*api("ayesha", "POST", f"/visits/{m}/in", {"lat": 31.51, "lng": 74.34, "acc": 20}, ok=False), 422, "km away")
    setup(again_days=3); d = api("ayesha", "POST", f"/visits/{m}/in", {"lat": 31.51, "lng": 74.34, "acc": 20}); assert d["visit"]["away"] > 15000; r = api("ayesha", "POST", f"/visits/{m}/out", {"nobody": True}); assert sql(f"SELECT day,status,source FROM field_visits WHERE id={r['next_id']}") == day(3) + "|planned|again"
    h = api("admin", "GET", f"/history/{k}") if False else None
    api("ayesha", "PUT", f"/visits/{late}", {"cancel": True}); assert sql(f"SELECT status FROM field_visits WHERE id={late}") == "cancelled"

@t
def t_order():
    setup(); sql(f"UPDATE field_visits SET status='cancelled' WHERE user_id={me('ayesha')} AND status='there'"); p = json.loads(sql("SELECT json_agg(x) FROM (SELECT id,name,price::float8 AS price,currency FROM products WHERE company_id=1 AND active AND every='' ORDER BY id LIMIT 2) x"))
    k = add("Buyer"); n = plan(k); no(*api("ayesha", "POST", f"/visits/{n}/order", {"lines": [{"product_id": p[0]["id"], "qty": 2}]}, ok=False), 409); api("ayesha", "POST", f"/visits/{n}/in", {})
    no(*api("ayesha", "POST", f"/visits/{n}/order", {"lines": []}, ok=False), 400); no(*api("ayesha", "POST", f"/visits/{n}/order", {"lines": [{"product_id": 99999999, "qty": 1}]}, ok=False), 400, "does not exist")
    r = api("ayesha", "POST", f"/visits/{n}/order", {"lines": [{"product_id": p[0]["id"], "qty": 3}, {"product_id": p[1]["id"], "qty": 1}]}); q = api("ayesha", "GET", f"/r/quotes/{r['id']}"); assert r["as"] == "quote" and q["contact_id"] == k and q["items"][0]["qty"] == 3 and abs(q["total"] - (q["items"][0]["price"] * 3 + q["items"][1]["price"]) * (1 if q.get("tax_in") else 1 + q["tax"] / 100)) < 2, q
    no(*api("ayesha", "POST", f"/visits/{n}/order", {"lines": [{"product_id": p[0]["id"], "qty": 1}], "as": "invoice"}, ok=False), 403); api("ayesha", "POST", f"/visits/{n}/out", {"result": "good"})
    b = api("admin", "POST", f"/visits/{n}/order", {"lines": [{"product_id": p[0]["id"], "qty": 1}], "as": "invoice"}); assert sql(f"SELECT status,contact_id FROM bills WHERE id={b['id']}") == f"draft|{k}"
    rep = api("admin", "GET", "/reports/visits?range=today"); a = next(x for x in rep["people"] if x["id"] == me("ayesha")); assert a["done"] >= 1 and a["sales"] >= q["value"], a; assert rep["totals"]["sales"] >= q["value"]

@t
def t_rhythm():
    """Every shop once in ten days: the owner or the person of the area goes, with room and without leave."""
    area = api("admin", "POST", "/r/areas", {"name": "TV Round", "cities": ["Round" + U], "user_id": me("zara"), "position": 905})["id"]; ks = [add(f"R{i}", city="Round" + U, **({"owner_id": me("hamza")} if i == 0 else {})) for i in range(5)]
    sql(f"DELETE FROM field_visits WHERE user_id IN ({me('zara')},{me('hamza')}) AND day>=current_date; INSERT INTO field_visits(company_id,contact_id,user_id,day,status) VALUES(1,{ks[4]},{me('zara')},current_date-4,'done')")
    sql(f"INSERT INTO leaves(company_id,user_id,starts_at,ends_at,state) VALUES(1,{me('zara')},'{day(1)}T00:00+05','{day(2)}T00:00+05','approved')")
    r = api("admin", "POST", "/r/visit_rhythms", {"name": "TV rhythm", "area_ids": [area], "every_days": 10, "weekdays": [1, 2, 3, 4, 5, 6, 7], "who": "owner", "per_day": 2, "ahead": 14, "aim": "Refill"})["id"]
    got = lambda: [x.split("|") for x in sql(f"SELECT contact_id,user_id,day FROM field_visits WHERE rhythm_id={r} ORDER BY day,contact_id").split()]
    wait("planned", lambda: len(got()) == 5, 75); g = {int(a): (int(b), c) for a, b, c in got()}; assert g[ks[0]] == (me("hamza"), day(0)), g; assert sorted(v[1] for k, v in g.items() if v[0] == me("zara")) == sorted([day(0), day(0), day(2), day(6)]), (g, "two a day, not on the day of leave, the last visit counts")
    x = api("admin", "GET", f"/r/visit_rhythms/{r}"); assert x["planned"] == 5 and x["areas"] == ["TV Round"], x
    sql(f"UPDATE visit_rhythms SET ran_at=NULL WHERE id={r}"); time.sleep(1); api("admin", "PATCH", f"/r/visit_rhythms/{r}", {"aim": "Refill it"}); wait("looked again", lambda: sql(f"SELECT ran_at IS NOT NULL FROM visit_rhythms WHERE id={r}") == "t", 75); assert len(got()) == 5, "nobody gets two"
    for bad, w in [({"name": "TV a"}, "customer group or an area"), ({"name": "TV a", "area_ids": [area], "who": "user"}, "Choose a person"), ({"name": "TV a", "area_ids": [area], "weekdays": []}, "one day")]: no(*api("admin", "POST", "/r/visit_rhythms", bad, ok=False), 400, w)
    sql(f"DELETE FROM leaves WHERE user_id={me('zara')} AND starts_at='{day(1)}T00:00+05'")

@t
def t_alone():
    """A day that is over, telling customers, events and automations."""
    from mail import got, clean as boxes, platform
    setup(again_days=2); k = add("Over", email=f"over{U}@visits.test"); n = plan(k); a = api("admin", "POST", "/r/automations", {"name": "TV missed", "event": "visit.missed", "actions": [{"type": "add_tag", "text": "tv-missed"}]})["id"]; b = api("admin", "POST", "/r/automations", {"name": "TV plan", "event": "contact.created", "conditions": [{"f": "contact:city", "o": "is", "v": "Tv" + U}], "actions": [{"type": "plan_visit", "text": "First talk", "days": 1, "user_id": me("zara")}]})["id"]
    sql(f"UPDATE automations SET enabled=true WHERE id IN ({a},{b})"); sql(f"UPDATE field_visits SET day=current_date-2 WHERE id={n}")
    wait("missed", lambda: sql(f"SELECT status FROM field_visits WHERE id={n}") == "missed", 75); wait("again", lambda: sql(f"SELECT day FROM field_visits WHERE id=(SELECT next_id FROM field_visits WHERE id={n})") == day(2)); wait("the tag", lambda: "tv-missed" in sql(f"SELECT tags FROM contacts WHERE id={k}"))
    c = add("Auto", city="Tv" + U); wait("planned by the automation", lambda: sql(f"SELECT user_id,source,aim FROM field_visits WHERE contact_id={c}") == f"{me('zara')}|automation|First talk")
    platform(); e = f"tell{U}@visits.test"; w = plan(add("Tell", email=e), d=1, at="11:30"); setup(tell="email", tell_at="00:00"); m = got(e, "Our visit", 80); assert "11:30" in str(m) and "Ayesha Khan" in str(m), m; time.sleep(1); assert sql(f"SELECT told_at IS NOT NULL FROM field_visits WHERE id={w}") == "t"
    setup()

@t
def t_links():
    setup(); sql(f"UPDATE field_visits SET status='cancelled' WHERE user_id={me('ayesha')} AND status='there'"); k = add("Link", city="Karachi"); n = plan(k, aim="Look"); api("ayesha", "POST", f"/visits/{n}/in", {}); api("ayesha", "POST", f"/visits/{n}/out", {"result": "later", "notes": "Comes back in May"})
    f = lambda rules: api("admin", "POST", "/segments/preview", {"match": "all", "rules": rules + [{"field": "created", "op": "within", "value": 1}]}); ar = int(sql(f"SELECT area_id FROM contacts WHERE id={k}")); assert f([{"field": "area", "op": "is", "value": ar}])["people"] >= 1; x, y = f([{"field": "was_visited", "op": "within", "value": 7}])["people"], f([{"field": "was_visited", "op": "before", "value": 7}])["people"]; assert x >= 1 and y >= 1, (x, y)
    d = json.dumps(api("admin", "GET", f"/contacts/{k}/timeline", ok=False)); d = d if "Comes back" in d else json.dumps(api("admin", "GET", f"/contacts/{k}/history", ok=False)); assert "Comes back in May" in d, d[:400]
    key = api("admin", "POST", "/r/api_keys", {"name": "TV" + U, "scopes": ["contacts"]})["key"]; H = {"Authorization": "Bearer " + key, "Content-Type": "application/json"}; c, b = http_("GET", f"/v1/visits?contact_id={k}", None, H); assert c == 200 and json.loads(b)["visits"][0]["result"] == "later", b
    c, b = http_("POST", "/v1/visits", {"contact_id": k, "day": day(5), "user_id": me("hamza"), "aim": "From outside"}, H); assert c == 200, b; assert sql(f"SELECT source,user_id FROM field_visits WHERE id={json.loads(b)['id']}") == f"api|{me('hamza')}"; c, b = http_("GET", "/v1/visits?from=soon", None, H); assert c == 400, b
    l = api("admin", "GET", f"/r/field_visits?q=Link+TV{U}"); assert l["total"] == 2, l; p = api("admin", "GET", f"/contacts/{k}/place"); assert p["last"][0]["result"] == "later" and p["next"][0]["day"] == day(5); r = api("admin", "GET", "/road"); assert any(z["id"] == me("ayesha") and z["done"] >= 1 for z in r["rows"]); no(*api("ayesha", "GET", "/road", ok=False), 403)
    api("ayesha", "PUT", "/visit-day", {"km": 42.5, "note": "Detour"}); assert api("ayesha", "GET", "/visit-day")["km"] == 42.5; a = next(z for z in api("admin", "GET", "/reports/visits?range=today")["people"] if z["id"] == me("ayesha")); assert a["km"] == 42.5 and a["pay"] == 42.5 * 35, a; sql("DELETE FROM visit_days")
    c, b = api("admin@bluebird.test", "GET", "/visit-day", ok=False); assert c in (200, 403); c, b = api("admin@lotus.test", "GET", "/visit-day", ok=False); print("    company without CRM:", c)

if __name__ == "__main__":
    want = sys.argv[1:] or list(T); bad = 0; clean()
    for n in want:
        s = time.time(); print(n, "–", (T[n].__doc__ or "").strip().split("\n")[0], flush=True)
        try: T[n](); print("   ok", round(time.time() - s, 1), "s", flush=True)
        except Exception as e: bad += 1; print("   FAIL", type(e).__name__, str(e)[:900]); print("    ", [(f.lineno) for f in traceback.extract_tb(e.__traceback__)][:4], flush=True)
    clean(); sys.exit(bad > 0)
