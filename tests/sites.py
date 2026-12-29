#!/usr/bin/env python3
"""Websites: what the browser script reports. Pages, sources, products, carts, orders, who somebody is, links of campaigns, left carts, groups, report, limits between companies.
Needs mailmock :9600. The script itself runs in a real browser in call-f/tests/sites.cjs. Usage: python3 tests/sites.py [name ...]"""
import hashlib, hmac, http.client, json, re, secrets, sys, time, traceback, urllib.parse
from live import api, http_, sql, wait, PORT
from mail import got, SRV
from providers import refused
from outreach import person, group, camp, go, st, num, MAIL, U, T
UA = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Version/18.0 Mobile/15E148 Safari/604.1"; HOST = f"shop{U}.test"; seat = 0
def site(**k): api("admin", "POST", "/r/sites", {"name": f"{U} shop", "domains": [f"https://{HOST}/", f"*.my{U}.test"], "currency": "pkr", **k}) if not sql(f"SELECT id FROM sites WHERE name='{U} shop'") else api("admin", "PATCH", "/r/sites/" + sql(f"SELECT id FROM sites WHERE name='{U} shop'"), k); return sql(f"SELECT public_id FROM sites WHERE name='{U} shop'")
class V:
    def __init__(s, pub, key=None, ua=UA, host=HOST): global seat; seat += 1; s.pub, s.key, s.ua, s.host, s.ip = pub, key if key is not None else secrets.token_hex(12), ua, host, f"127.0.0.{2 + seat % 200}"
    def say(me, *e, path="/", **k):
        h = http.client.HTTPConnection("127.0.0.1", PORT, source_address=(me.ip, 0)); h.request("POST", f"/w/{me.pub}/e", json.dumps({"v": me.key, "u": f"https://{me.host}{path}", "q": {}, "r": "", "w": 390, "l": "en", "e": list(e), **k}), {"Content-Type": "text/plain", "User-Agent": me.ua, "Origin": f"https://{me.host}"}); r = h.getresponse(); b = r.read(); me.code = r.status; return json.loads(b) if b else {}
    def page(s, path="/", **k): return s.say({"k": "page", "n": "Page " + path, "p": path}, path=path, **k)
    def sql(s, what): return sql(f"SELECT {what} FROM visitors v WHERE key='{s.key}'")
    def visit(s): return sql(f"SELECT t.way||'|'||t.source||'|'||t.campaign FROM visits t JOIN visitors v ON v.id=t.visitor_id WHERE v.key='{s.key}' ORDER BY t.id DESC LIMIT 1")
def item(n, q=1, p=100, **k): return {"id": n, "name": n, "qty": q, "price": p, **k}
def events(c): return [x.split("|", 1) for x in sql(f"SELECT event||'|'||payload::text FROM webhook_deliveries WHERE payload->>'contact_id'='{c}' ORDER BY id").split("\n") if x]

def t_pages():
    p = site(); v = V(p); v.page("/sofas?x=1".split("?")[0], q={"utm_source": "newsletter", "utm_medium": "email", "utm_campaign": "Eid", "secret": "no"}); assert v.code == 204 and v.visit() == "email|newsletter|Eid", (v.code, v.visit()); v.page("/oslo"); v.say(s=42, path="/oslo")
    assert v.sql("visits||' '||pages||' '||device||' '||browser||' '||landing") == "1 2 phone Safari /sofas" and sql(f"SELECT seconds||leaving FROM visits t JOIN visitors v ON v.id=t.visitor_id WHERE v.key='{v.key}'") == "42/oslo"
    v.page("/", q={"gclid": "abc"}); assert v.visit() == "ads|Google|" and v.sql("visits||way") == "2email" and '"gclid": "abc"' in sql(f"SELECT click FROM visits ORDER BY id DESC LIMIT 1"), v.visit()
    sql(f"UPDATE visits SET last_at=now()-interval '40 minutes' WHERE visitor_id=(SELECT id FROM visitors WHERE key='{v.key}')"); v.page("/x"); assert v.visit() == "direct||" and v.sql("visits") == "3"
    for r, q, want in [("https://www.google.com.pk/", {}, "search|Google|"), ("https://l.instagram.com/", {}, "social|Instagram|"), ("https://chatgpt.com/", {}, "ai|ChatGPT|"), ("https://blog.example.org/a", {}, "link|blog.example.org|"), ("", {"fbclid": "x"}, "social|Facebook|"), ("", {"fbclid": "x", "utm_source": "ig", "utm_medium": "paid", "utm_campaign": "c1"}, "ads|ig|c1"), ("https://t.co/x", {}, "social|X|"), (f"https://{HOST}/old", {}, "direct||"), ("https://notgoogle.example/", {}, "link|notgoogle.example|"), ("", {"utm_source": "flyer"}, "campaign|flyer|")]:
        w = V(p); w.page("/", r=r, q=q); assert w.visit() == want, (r, q, w.visit())
    # who does not want to be remembered is only a number
    n = V(p, key=""); n.page("/only" + U); n.page("/only" + U); assert sql(f"SELECT views||' '||unknown FROM site_days WHERE path='/only{U}'") == "2 2" and sql(f"SELECT count(*) FROM site_events WHERE path='/only{U}'") == "0"
    # other addresses, robots, own office, sizes
    x = V(p, host="evil.test"); x.page(); assert x.code == 403; x = V(p, host=f"www.{HOST}"); x.page(); assert x.code == 204 and x.sql("pages") == "1"; x = V(p, host=f"a.b.my{U}.test"); x.page(); assert x.sql("pages") == "1"; x = V(p, host=f"evilmy{U}.test"); x.page(); assert x.code == 403
    x = V(p, ua="Googlebot/2.1"); x.page(); assert x.sql("count(*)") == "0"; site(skip_ips=[x.ip]); x.ua = UA; x.page(); assert x.sql("count(*)") == "0"; site(skip_ips=[]); x = V(p, key="<script>"); x.page(); assert sql("SELECT count(*) FROM visitors WHERE key LIKE '<%'") == "0"
    x = V(p); x.say(*[{"k": "page", "p": "/"}] * 41); assert x.code == 400; x.say({"k": "own", "n": "x" * 70000}); assert x.code == 400; y = V("nothere"); y.page(); assert y.code == 204
    site(enabled=False); x.page(); assert x.sql("count(*)") == "0" and b"switched off" in http_("GET", f"/w/{p}.js")[1]; site(enabled=True); c, js = http_("GET", f"/w/{p}.js")[:2]; assert c == 200 and p.encode() in js and b"__CONFIG__" not in js and b"__MORE__" not in js
    refused("domains", "admin", "POST", "/r/sites", {"name": U, "domains": []}); refused("domains", "admin", "POST", "/r/sites", {"name": U, "domains": ["no way"]}); refused("skip_ips", "admin", "PATCH", "/r/sites/" + sql(f"SELECT id FROM sites WHERE public_id='{p}'"), {"skip_ips": ["home"]})

def t_shop():
    p = site(); sql(f"INSERT INTO chat_shops(company_id,name,platform) VALUES(1,'{U} s','list')"); s = sql(f"SELECT id FROM chat_shops WHERE name='{U} s'"); sql(f"INSERT INTO shop_items(company_id,shop_id,external_id,name,sku,price,currency,url,image) VALUES(1,{s},'900{U}','Oslo sofa','SKU{U}',89000,'PKR','https://{HOST}/p/oslo/','https://cdn.example/o.jpg')"); it = sql(f"SELECT id FROM shop_items WHERE shop_id={s}")
    v = V(p); ev = lambda k: sql(f"SELECT name||'|'||coalesce(item_id::text,'')||'|'||coalesce(amount::text,'')||'|'||currency||'|'||(data->>'img') FROM site_events e JOIN visitors v ON v.id=e.visitor_id WHERE v.key='{v.key}' AND kind='{k}'")
    v.page("/p/oslo"); v.say({"k": "product", "n": "Oslo sofa http://evil.test/x", "id": "zz", "price": 89000, "img": "https://evil.test/a.png"}, path="/p/oslo"); assert ev("product") == f"Oslo sofa|{it}|89000.00|PKR|https://cdn.example/o.jpg", ev("product"); v.say({"k": "product", "n": "Oslo sofa", "id": "zz"}, path="/p/oslo"); assert ev("product").count("Oslo") == 1
    v.say({"k": "product", "n": "Lamp", "id": "L1", "img": "https://evil.test/a.png"}, path="/p/lamp"); assert "Lamp||||" in ev("product")
    cart = lambda k="status": sql(f"SELECT {k} FROM carts c JOIN visitors v ON v.id=c.visitor_id WHERE v.key='{v.key}' ORDER BY c.id DESC LIMIT 1")
    v.say({"k": "cart", "items": [item("SKU" + U, 2, 89000, url=f"https://{HOST}/p/oslo", img="https://evil.test/x.png"), item("Lamp www.evil.test", 1, 2500, url="https://evil.test/pay")], "url": "https://evil.test/cart"}); a = json.loads(cart("items")); assert cart("status||' '||pieces||' '||total||' '||currency||'['||url||']'") == "open 3 180500.00 PKR[]" and a[0]["item_id"] == int(it) and a[0]["img"] == "https://cdn.example/o.jpg" and "url" not in a[1] and a[1]["name"] == "Lamp", (cart("total"), a)
    v.say({"k": "checkout"}); assert cart("checkout") == "t"; v.say({"k": "cart", "items": []}); assert cart() == "empty"; v.say({"k": "cart", "items": [item("Rug", 1, 5000)], "cur": "usd", "total": 5000}); assert cart("status||currency") == "openUSD"
    r = v.say({"k": "order", "id": "#77" + U, "price": 5200, "cur": "usd"}); v.say({"k": "order", "id": "77" + U, "price": 9999}); assert sql(f"SELECT number||' '||amount||' '||currency FROM site_sales WHERE number='77{U}'") == f"77{U} 5200.00 USD" and cart() == "ordered"
    # no amount: the cart says it
    v.say({"k": "cart", "items": [item("Rug", 2, 5000)]}); v.say({"k": "order", "id": "78" + U}); assert sql(f"SELECT amount FROM site_sales WHERE number='78{U}'") == "10000.00"
    # nonsense
    v.say({"k": "cart", "items": [{"id": "x", "name": "Gift", "qty": -5, "price": -3}]}); assert cart("pieces||' '||total") == "1 0.00"; v.say({"k": "order", "id": "79" + U, "price": -100}, {"k": "search", "n": "oslo"}, {"k": "own", "n": "Planner", "d": {"room": "kitchen"}}, {"k": "junk"}); assert v.code == 204 and float(sql(f"SELECT amount FROM site_sales WHERE number='79{U}'")) >= 0

def t_who():
    p = site(); k, ph, e = person(T + "w"); v = V(p); v.page(); v.say({"k": "cart", "items": [item("Rug")]}); v.say(who={"email": e.upper(), "name": "Hacked", "phone": "+923009998877"}); assert v.sql("contact_id||known_by") == f"{k}page" and sql(f"SELECT name FROM contacts WHERE id={k}") != "Hacked" and sql(f"SELECT contact_id FROM carts ORDER BY id DESC LIMIT 1") == str(k)
    new = f"new{num()}@shop.test"; w = V(p); w.page(); w.say(who={"email": new, "name": "New One", "offers": "Yes, offers"}); c = w.sql("contact_id"); assert sql(f"SELECT source||name FROM contacts WHERE id={c}") == "websiteNew One" and sql(f"SELECT words||source FROM consents WHERE contact_id={c} AND yes AND way='email'") == "Yes, offersform"
    r = w.say(who={"email": e}); assert r.get("other") and w.sql("contact_id") == c, "a second person at the same browser"; assert "error" in w.say(who={"name": "x"})
    site(make_contacts=False); w = V(p); w.page(); w.say(who={"email": "nobody" + new}); assert w.sql("contact_id") == "" and sql(f"SELECT count(*) FROM contacts WHERE email='nobody{new}'") == "0"
    n = sql(f"SELECT id FROM sites WHERE public_id='{p}'"); key = api("admin", "POST", f"/sites/{n}/secret")["secret"]; site(make_contacts=True, only_signed=True); w = V(p); w.page(); assert "error" in w.say(who={"email": e}) and w.sql("contact_id") == ""; w.say(who={"email": e, "city": "Quetta", "signature": hmac.new(key.encode(), e.encode(), hashlib.sha256).hexdigest()}); assert w.sql("contact_id") == str(k); site(only_signed=False)
    # a form of ours
    f = api("admin", "POST", "/r/web_forms", {"name": f"{U} form", "fields": ["name", "email"]})["id"]; pub = sql(f"SELECT public_id FROM web_forms WHERE id={f}"); w = V(p); w.page(); http_("POST", "/v1/forms/" + pub, json.dumps({"name": "Form", "email": "f" + new, "_visitor": f"{p}.{w.key}"}).encode(), {"Content-Type": "application/json"}); assert sql(f"SELECT email FROM contacts WHERE id={w.sql('contact_id')}") == "f" + new and sql(f"SELECT count(*) FROM site_events e JOIN visitors v ON v.id=e.visitor_id WHERE v.key='{w.key}' AND kind='form'") == "1"
    # joining contacts, deleting one
    api("admin", "POST", "/contacts/merge", {"keep": int(c), "drop": int(k)}); assert v.sql("contact_id") == c; x = api("admin", "GET", f"/contacts/{c}/website"); assert len(x["visitors"]) >= 2 and x["visits"][0]["events"] and x["carts"]; api("admin", "DELETE", f"/r/contacts/{c}"); assert v.sql("count(*)") == "0"

def t_link():
    p = site(); t = T + "l"; k, _, e = person(t); n = camp("email", {**MAIL, "blocks": [{"type": "button", "text": "Look", "url": f"https://{HOST}/sale?a=1"}, {"type": "button", "text": "Other", "url": "https://other.example/x"}]}, segment_id=group(t)); go(n); m = got(e); ls = [x.replace("&amp;", "&") for x in re.findall(r'href="([^"]*/e/[^"]+)"', m["html"])]
    to = lambda l: http.client.HTTPConnection("127.0.0.1", PORT); locs = []
    for l in ls: h = to(l); h.request("GET", urllib.parse.urlsplit(l).path, headers={"User-Agent": UA}); locs.append(h.getresponse().headers["Location"])
    a = next(x for x in locs if HOST in x); q = dict(urllib.parse.parse_qsl(urllib.parse.urlsplit(a).query)); assert q["a"] == "1" and q["utm_medium"] == "email" and q["utm_source"] == "newsletter" and q["sy"] and "https://other.example/x" in locs, locs
    v = V(p); v.page("/sale", q={x: y for x, y in q.items() if x.startswith("utm")}); v.say(c=q["sy"], path="/sale"); assert v.sql("contact_id||known_by") == f"{k}link" and v.visit().startswith("email|newsletter|") and sql(f"SELECT outreach_id FROM visits ORDER BY id DESC LIMIT 1") == str(n)
    o = V(p); k2, _, e2 = person(t); o.page(); o.say(who={"email": e2}); r = o.say(c=q["sy"]); assert r.get("other") and o.sql("contact_id") == str(k2); x = V(p); x.page(); x.say(c="wrong"); assert x.sql("contact_id") == ""

def t_left():
    p = site(cart_minutes=10); wh = api("admin", "POST", "/r/webhooks", {"name": U + " w", "url": "http://127.0.0.1:9602/x", "events": ["site.visit", "site.page", "site.product", "site.cart_left", "site.order", "site.event"]}); k, _, e = person(T + "c"); v = V(p); v.page("/a"); v.say(who={"email": e}); v.page("/prices"); v.say({"k": "product", "n": "Oslo", "id": "1", "price": 5}, {"k": "own", "n": "Planner", "d": {"room": "x"}}); v.say({"k": "cart", "items": [item("Rug", 1, 10), item("Oslo", 1, 90, url=f"https://{HOST}/p/oslo")]})
    api("admin", "POST", "/r/automations", {"name": f"{U} left", "event": "site.cart_left", "conditions": [{"field": "total", "op": "gt", "value": "50"}], "actions": [{"type": "add_tag", "text": "left-{{product}}"}]}); old = lambda: sql(f"UPDATE carts SET updated_at=now()-interval '11 minutes' WHERE contact_id={k}"); time.sleep(1); assert sql(f"SELECT status FROM carts WHERE contact_id={k}") == "open"; old()
    wait("the left cart", lambda: "left-" in sql(f"SELECT tags FROM contacts WHERE id={k}").lower(), 40); ev = dict(events(k)) if events(k) else {}; assert {"site.page", "site.product", "site.event", "site.cart_left"} <= set(ev), ev; c = json.loads(ev["site.cart_left"]); assert c["products"] == "Rug, Oslo" and c["product"] == "Oslo" and c["total"] == 100 and c["url"].startswith(f"https://{HOST}"), c
    # an order from the shop system closes the cart and counts once
    ph = sql(f"SELECT phone FROM contacts WHERE id={k}"); o = sql(f"WITH o AS (INSERT INTO orders(company_id,external_id,number,phone,amount,currency,contact_id,status) VALUES(1,'S{U}','{U}1','{ph}',100,'PKR',{k},'confirmed') RETURNING id) SELECT id FROM o"); assert sql(f"SELECT status||back FROM carts WHERE contact_id={k}") == "orderedtrue"; v.say({"k": "order", "id": U + "1", "price": 100}); assert sql(f"SELECT order_id IS NOT NULL FROM site_sales WHERE number='{U}1'") == "t"
    seg = lambda f, x, op="within": api("admin", "POST", "/segments/preview", {"match": "all", "rules": [{"field": "tag", "op": "is", "value": T + "c"}, {"field": f, "op": op, "value": x}]})["people"]; person(T + "c")
    assert seg("orders", 1, "more") == 1 and seg("spent", 150, "more") == 0 and seg("visited", 3) == 1 and seg("visited", 3, "before") == 1 and seg("looked", 3) == 1 and seg("saw_page", "price", "has") == 1 and seg("saw_product", "oslo", "has") == 1 and seg("saw_product", "oslo", "not") == 1 and seg("cart_left", 3) == 0
    w = V(p); w.page(); w.say({"k": "cart", "items": [item("Rug")]}); w.say({"k": "order", "id": U + "2"}); r = api("admin", "GET", "/reports/website"); f = {x["name"]: x["n"] for x in r["funnel"]}; assert r["totals"]["visits"] >= 2 and f["Visited"] >= f["Put something in the cart"] >= f["Ordered"] >= 2 and r["rows"] and r["carts"]["back"] >= 1 and r["products"] and r["pages"], r

def t_rights():
    p = site(); v = V(p); v.page(); n = v.sql("id"); assert api("admin", "GET", f"/visitors/{n}")["visits"][0]["pages"] == 1 and api("admin", "GET", "/site-live")["now"] >= 1 and api("admin", "GET", "/r/visitors?size=5")["rows"] and api("admin", "GET", "/r/carts?size=5")["total"] >= 0
    assert api("ayesha", "GET", "/r/visitors", ok=False)[0] == 403 and api("ayesha", "GET", "/r/sites", ok=False)[0] == 403; b = lambda *x: api("admin@bluebird.test", *x, ok=False); q = b("GET", f"/visitors/{n}"); assert q[0] in (403, 404) or not json.loads(q[1]).get("visitors") if isinstance(q[1], (bytes, str)) else not q[1].get("visitors"), q
    sql(f"UPDATE visitors SET last_at=now()-interval '500 days' WHERE key='{v.key}'"); sql(f"UPDATE visits SET last_at=now()-interval '500 days' WHERE visitor_id={n}"); assert "keep_days" in api("admin", "GET", "/r/sites?size=5")["rows"][0]

TESTS = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0; sql("DELETE FROM mail_accounts WHERE company_id=1"); api("admin", "POST", "/r/mail_accounts", {"name": "Ours", "from_email": "team@northwind.test", "main": True, **SRV})
    for k in sys.argv[1:] or TESTS:
        t0 = time.time()
        try: TESTS[k](); print(f"ok   {k} ({time.time() - t0:.0f}s)", flush=True)
        except BaseException: bad += 1; print(f"FAIL {k}"); traceback.print_exc()
    sql(f"DELETE FROM sites WHERE name='{U} shop'; DELETE FROM chat_shops WHERE name='{U} s'; DELETE FROM orders WHERE external_id='S{U}'; DELETE FROM web_forms WHERE name LIKE '{U}%'; DELETE FROM automations WHERE name LIKE '{U}%'; DELETE FROM webhooks WHERE name LIKE '{U}%'; DELETE FROM outreach WHERE name LIKE '%{U}%'; DELETE FROM segments WHERE name LIKE '%{U}%'"); sys.exit(bad)
