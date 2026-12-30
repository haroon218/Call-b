#!/usr/bin/env python3
"""Currencies and price lists: rates by hand, from a source and of a company; lists, rules, quantities, customers, quotes, invoices, the customer's page, approval, API, files, report, rights.
Needs netmock :9900 and mailmock. Usage: python3 tests/prices.py [case ...]"""
import json, os, sys, time, traceback, urllib.parse, urllib.request
from live import BASE, api, http_, sql, tokens, wait
from points import Own
import csv, io
def refused(who, m, path, d=None):
    """The status and the words of a refusal."""
    c, b = api(who, m, path, d, ok=False); assert c in (400, 403, 404, 409), (path, c, b); return c, b["error"]["message"] if isinstance(b, dict) else str(b)
def form(path, **k): r = urllib.request.Request(BASE + path, urllib.parse.urlencode(k).encode(), {"Content-Type": "application/x-www-form-urlencoded"}, method="POST"); return urllib.request.urlopen(r, timeout=20).read().decode()
T = "http://127.0.0.1:9900"
def mock(**vals): urllib.request.urlopen(urllib.request.Request(T + "/_put", json.dumps({"in": "rates", "vals": vals}).encode(), {"Content-Type": "application/json"}, method="POST")).read()
def near(a, b, e=.011): assert a is not None and abs(a - b) <= e, (a, b)

class Co(Own):
    """A company with rupees, three products and helpers."""
    def __init__(s, *mods, cur="PKR"):
        super().__init__(*(mods or ("crm",)))
        co = s.do("GET", "/me")["company"]; s.do("PUT", "/company", {"name": co["name"], "timezone": co["timezone"], "country_code": co["country_code"], "settings": {**co.get("settings", {}), "currency": cur}})
        s.chair = s.product("Chair", 1000, cost=600, sku="CH-1"); s.desk = s.product("Desk", 5000, cost=4000, sku="DE-1"); s.lamp = s.product("Lamp", 50, cur="USD", sku="LA-1")
    def product(s, name, price, cost=None, cur="PKR", **k): return s.do("POST", "/r/products", {"name": name, "price": price, "currency": cur, "cost": cost, **k})["id"]
    def list(s, name, **k): return s.do("POST", "/r/price_lists", {"name": name, **k})["id"]
    def items(s, l, p, *i): return s.do("PUT", f"/price-lists/{l}/prices", {"product_id": p, "items": [dict(zip(("from", "way", "value"), x)) for x in i]})
    def ask(s, k, *lines, cur="", org=0, **m): return s.do("POST", "/prices", {"contact_id": k, "org_id": org, "currency": cur, "lines": [{"product_id": p, "qty": q} for p, q in lines], **m})
    def price(s, k, p, q=1, cur=""): x = s.ask(k, (p, q), cur=cur)["lines"][0]; return (x["price"], x["list"]) if x["known"] else (None, "")
    def quote(s, k, *i, **m): return s.do("POST", "/r/quotes", {"title": "Offer", "contact_id": k, "currency": "PKR", "tax": 0, "items": list(i), **m})["id"]
    def lines(s, q, res="quotes"): return json.loads(sql(f"SELECT items FROM {res} WHERE id={q}"))

def t_lists():
    """The rule of a list, single prices, quantities, rounding, a list on a list, other currencies."""
    with Co() as c:
        k = c.one(); assert c.price(k, c.chair) == (1000, ""); near(c.price(k, c.lamp)[0], 50 * float(sql("SELECT per_base FROM currencies WHERE code='PKR'")))
        d = c.list("Dealers", currency="PKR", change=-12.5, round_to=100, round_less=1); c.do("PATCH", f"/r/contacts/{k}", {"price_list_id": d})
        assert c.price(k, c.chair) == (899, "Dealers") and c.price(k, c.desk) == (4399, "Dealers"), (c.price(k, c.chair), c.price(k, c.desk))
        c.items(d, c.chair, (0, "price", 850), (10, "off", 10), (50, "price", 700)); assert [c.price(k, c.chair, q)[0] for q in (1, 9.99, 10, 49, 50, 900)] == [850, 850, 809.1, 809.1, 700, 700]
        assert c.ask(k, (c.chair, 1))["lines"][0]["steps"] == [{"from": 0, "price": 850}, {"from": 10, "price": 809.1}, {"from": 50, "price": 700}]
        g = c.list("Gulf", currency="AED", base="list", base_id=d, change=20); r = float(sql("SELECT a.per_base/b.per_base FROM currencies a,currencies b WHERE a.code='AED' AND b.code='PKR'")); c.do("PATCH", f"/r/contacts/{k}", {"price_list_id": g})
        near(c.price(k, c.desk, 1, "AED")[0], round(4399 * r, 2) * 1.2); near(c.price(k, c.chair, 60, "AED")[0], round(700 * r, 2) * 1.2); near(c.price(k, c.desk)[0], round(round(4399 * r, 2) * 1.2, 2) / r, 1)
        m = c.list("Cost plus", currency="PKR", base="cost", change=50); c.do("PATCH", f"/r/contacts/{k}", {"price_list_id": m}); assert c.price(k, c.chair) == (900, "Cost plus") and c.price(k, c.lamp)[1] == "" # the lamp has no cost
        n = c.list("Only these", currency="PKR", base="none"); c.items(n, c.desk, (3, "price", 4500)); c.do("PATCH", f"/r/contacts/{k}", {"price_list_id": n}); assert c.price(k, c.desk) == (5000, "") and c.price(k, c.desk, 3) == (4500, "Only these") and c.price(k, c.chair) == (1000, "")
        assert c.ask(k, (c.desk, 1))["lines"][0]["steps"] == [{"from": 0, "price": 5000}, {"from": 3, "price": 4500}]
        # what cannot be
        assert "wait for each other" in refused(c.me, "PATCH", f"/r/price_lists/{d}", {"base": "list", "base_id": g})[1]; assert "other list" in refused(c.me, "POST", "/r/price_lists", {"name": "X", "base": "list"})[1]
        assert "begins with the prices" in refused(c.me, "DELETE", f"/r/price_lists/{d}")[1]; assert "already" in refused(c.me, "POST", "/r/price_lists", {"name": "dealers"})[1]
        assert "before the first" in refused(c.me, "POST", "/r/price_lists", {"name": "Y", "starts_on": "2026-05-02", "ends_on": "2026-05-01"})[1]; assert "Choose a group" in refused(c.me, "POST", "/r/price_lists", {"name": "Y", "who": "groups"})[1]; assert "less than" in refused(c.me, "POST", "/r/price_lists", {"name": "Y", "round_to": 10, "round_less": 10})[1]
        for bad in ([{"from": 1, "way": "off", "value": 120}], [{"from": 1, "way": "price", "value": -1}], [{"from": 1, "way": "price", "value": 1}, {"from": 1, "way": "off", "value": 1}], [{"from": 1, "way": "gift", "value": 1}]): refused(c.me, "PUT", f"/price-lists/{d}/prices", {"product_id": c.chair, "items": bad})

def t_who():
    """Whose list counts: contact, company, group, everybody; dates, off, order, other currency."""
    with Co("crm", "outreach") as c:
        o = c.do("POST", "/r/organizations", {"name": "Karim Stores"})["id"]; k = c.one(organization="Karim Stores", city="Lahore"); far = c.one(city="Quetta")
        g = c.do("POST", "/r/segments", {"name": "Lahore", "rules": [{"field": "city", "op": "is", "value": "Lahore"}]})["id"]
        every = c.list("All", who="everybody", change=-1, rank=5); assert c.price(k, c.chair) == (990, "All") == c.price(far, c.chair) == c.price(0, c.chair)
        c.list("All later", who="everybody", change=-2, rank=9); assert c.price(k, c.chair)[1] == "All"; c.do("PATCH", f"/r/price_lists/{every}", {"rank": 20}); assert c.price(k, c.chair)[1] == "All later"
        grp = c.list("Group", who="groups", segment_ids=[g], change=-10); assert c.price(k, c.chair) == (900, "Group") and c.price(far, c.chair)[1] == "All later"
        co = c.list("Company", change=-20); c.do("PUT", f"/price-lists/{co}/customers", {"kind": "organizations", "id": o, "on": True}); assert c.price(k, c.chair) == (800, "Company"); assert c.ask(0, (c.chair, 1), org=o)["lines"][0]["price"] == 800
        me = c.list("Mine", change=-30); c.do("PUT", f"/price-lists/{me}/customers", {"kind": "contacts", "id": k, "on": True}); assert c.price(k, c.chair) == (700, "Mine")
        assert [(x["kind"], x["id"]) for x in c.do("GET", f"/price-lists/{me}/customers")] == [("contacts", k)]; assert [x["why"] for x in c.ask(k, (c.chair, 1))["lists"]] == ["contact", "org", "groups", "everybody", "everybody"]
        c.do("PATCH", f"/r/price_lists/{me}", {"active": False}); assert c.price(k, c.chair)[1] == "Company"; c.do("PATCH", f"/r/price_lists/{me}", {"active": True, "ends_on": "2020-01-01"}); assert c.price(k, c.chair)[1] == "Company"
        assert c.do("GET", f"/r/price_lists/{me}")["state"] == "over"; c.do("PATCH", f"/r/price_lists/{me}", {"ends_on": None, "starts_on": "2099-01-01"}); assert c.price(k, c.chair)[1] == "Company"; c.do("PATCH", f"/r/price_lists/{me}", {"starts_on": sql("SELECT (now() AT TIME ZONE 'Asia/Karachi')::date")}); assert c.price(k, c.chair)[1] == "Mine"
        # A general list in rupees does not speak for dollars, the own one does.
        assert c.price(k, c.chair, 1, "USD")[1] == "Mine" and c.price(far, c.chair, 1, "USD")[1] == ""
        # When the list goes, everybody keeps working, and it comes back with its customers.
        b = c.do("DELETE", f"/r/price_lists/{me}")["bin"]; assert c.price(k, c.chair)[1] == "Company"; c.do("POST", "/bin/restore", {"ids": b}); assert c.price(k, c.chair) == (700, "Mine")

def t_quotes():
    """Quotes: the list price is written down, a lower price is a discount that needs approval, the customer sees quantities and gets their price."""
    with Co() as c:
        k = c.one(email="buyer@example.test"); l = c.list("Dealers", change=-10); c.items(l, c.chair, (10, "price", 800), (20, "price", 750)); c.do("PUT", f"/price-lists/{l}/customers", {"kind": "contacts", "id": k, "on": True})
        c.do("PUT", "/quote-setup", {**c.do("GET", "/quote-setup")["setup"], "max_discount": 10, "tax": 0, "currency": "PKR", "pay": "no"})
        q = c.quote(k, {"id": "a", "product_id": c.chair, "name": "Chair", "qty": 2, "price": 900, "change": True, "max": 30}, {"id": "b", "name": "Own work", "qty": 1, "price": 100}); i = c.lines(q)
        assert (i[0]["list"], i[0]["list_id"]) == (900, l) and [s["price"] for s in i[0]["steps"]] == [900, 800, 750] and "list" not in i[1], i
        # 700 for a chair that costs 900 in the list is more than ten percent off, without any discount in the quote.
        c.do("PATCH", f"/r/quotes/{q}", {"items": [{**i[0], "price": 700}, i[1]]}); s = c.do("GET", f"/quotes/{q}"); assert s["sums"]["off"] == round(400 / 1900 * 100, 2), s["sums"]["off"]; assert "steps" not in c.lines(q)[0]
        c.do("PATCH", f"/r/quotes/{q}", {"items": [{**i[0], "price": 900}, i[1]]}); assert c.do("GET", f"/quotes/{q}")["sums"]["off"] == 0
        c.do("POST", f"/quotes/{q}/send", {"way": "link"}); code = sql(f"SELECT code FROM quotes WHERE id={q}")
        h = __import__("html").unescape(http_("GET", f"/quote/{code}")[1].decode()).replace(",", "").replace("\u00a0", " "); assert "10+ : PKR 800" in h and "20+ : PKR 750" in h, h[-900:]
        f = lambda n: json.loads(form(f"/quote/{code}/sum", qty_a=n))
        for n, p in ((2, 900), (10, 800), (19, 800), (25, 750), (99, 750)): x = f(n); m = min(n, 30); assert str(p) in x["prices"]["a"] and f"{p * m + 100:,}".replace(",", "") in x["total"].replace(",", ""), (n, x)
        form(f"/quote/{code}", act="accept", name="Buyer", agree=1, qty_a=12, version=sql(f"SELECT version FROM quotes WHERE id={q}"))
        assert sql(f"SELECT status||total::float8 FROM quotes WHERE id={q}") == f"accepted{12 * 800 + 100}", sql(f"SELECT status,total FROM quotes WHERE id={q}"); assert (c.lines(q)[0]["price"], c.lines(q)[0]["list"]) == (800, 800)
        # Later changes of the list leave it alone, also when somebody writes a note.
        c.items(l, c.chair, (0, "price", 1)); c.do("PATCH", f"/r/quotes/{q}", {"notes": "x"}); assert c.lines(q)[0]["list"] == 800

def t_bills():
    """Invoices, repeating invoices, the preview with what is left, templates without prices of a customer."""
    with Co() as c:
        k = c.one(); l = c.list("Dealers", change=-10); c.do("PATCH", f"/r/contacts/{k}", {"price_list_id": l}); line = {"id": "a", "product_id": c.chair, "name": "Chair", "qty": 3, "price": 850}
        b = c.do("POST", "/r/bills", {"title": "B", "contact_id": k, "currency": "PKR", "tax": 0, "items": [line]})["id"]; assert c.lines(b, "bills")[0]["list"] == 900 and c.lines(b, "bills")[0]["list_id"] == l
        p = c.do("POST", "/r/bill_plans", {"title": "P", "contact_id": k, "currency": "PKR", "tax": 0, "every": "month", "first_on": "2099-01-01", "items": [line]})["id"]; assert c.lines(p, "bill_plans")[0]["list"] == 900
        for path in ("/bills/preview", "/quotes/preview"):
            v = c.do("POST", path, {"title": "x", "contact_id": k, "currency": "PKR", "tax": 20, "discount": 10, "items": [line, {"id": "b", "name": "Work", "qty": 1, "price": 1000}]}); assert v["prices"][0]["list"] == 900 and v["margin"] == {"cost": 1800, "net": 3195, "whole": False}, v["margin"]
            v = c.do("POST", path, {"title": "x", "contact_id": k, "currency": "PKR", "tax": 20, "tax_in": True, "items": [line]}); assert v["margin"] == {"cost": 1800, "net": 2125, "whole": True}, v["margin"]
        t = c.do("POST", "/r/quote_templates", {"name": "T", "doc": {"items": [{**line, "list": 5, "list_id": l, "steps": [{"from": 0, "price": 1}]}]}})["id"]; i = c.do("GET", f"/r/quote_templates/{t}")["doc"]["items"][0]; assert not {"list", "list_id", "steps"} & set(i) and i["product_id"] == c.chair
        r = c.ask(k, (c.chair, 1), cur="USD", **{"from": "PKR"}); assert abs(r["rate"] - 1 / float(sql("SELECT per_base FROM currencies WHERE code='PKR'"))) < 1e-9
        # a deleted product leaves the line alone
        c.do("DELETE", f"/r/products/{c.chair}"); c.do("PATCH", f"/r/bills/{b}", {"items": c.lines(b, "bills")}); x = c.lines(b, "bills")[0]; assert x["price"] == 850 and "product_id" not in x and "list" not in x

def t_api():
    """The API: products, prices of a customer, and quotes and invoices that take them."""
    with Co() as c:
        key = c.do("POST", "/r/api_keys", {"name": "shop", "scopes": ["products", "quotes", "invoices"]}); H = {"Authorization": "Bearer " + (key.get("key") or key.get("token") or key.get("secret"))}
        def v(m, p, d=None, code=200): s, b = http_(m, p, d, H)[:2]; assert s in (code, 201 if code == 200 else code), (s, b); return json.loads(b)
        k = c.one(email="api@example.test"); l = c.list("Dealers", change=-10); c.items(l, c.chair, (10, "price", 800)); c.do("PATCH", f"/r/contacts/{k}", {"price_list_id": l})
        a = v("GET", "/v1/products?limit=2"); assert len(a["products"]) == 2 and a["next"]; assert "cost" not in a["products"][0]; assert [x["name"] for x in v("GET", f"/v1/products?after={a['next']}")["products"]] == ["Lamp"]
        r = v("GET", f"/v1/prices?products={c.chair},{c.desk},999999&contact=api@example.test&qty=12"); assert [(x["price"], x["list"]) for x in r["prices"]] == [(800, "Dealers"), (4500, "Dealers")] and r["currency"] == "PKR" and r["prices"][0]["from"][1] == {"from": 10, "price": 800}, r
        assert v("GET", f"/v1/prices?products={c.chair}")["prices"][0]["price"] == 1000; assert v("GET", f"/v1/prices?products={c.chair}&currency=XXX")["prices"][0]["price"] is None
        for bad in ("", f"products={c.chair}&qty=0", f"products={c.chair}&currency=rupee", f"products={c.chair}&contact=no@no.test"): v("GET", "/v1/prices?" + bad, code=400)
        q = v("POST", "/v1/quotes", {"title": "From the shop", "contact": "api@example.test", "currency": "PKR", "items": [{"product_id": c.chair, "qty": 10}, {"product_id": c.desk, "price": 4000}]})["quote"]; assert [x["price"] for x in q["items"]] == [800, 4000], q["items"]
        b = v("POST", "/v1/invoices", {"title": "From the shop", "contact": str(k), "currency": "PKR", "items": [{"product_id": c.chair, "qty": 1}]})["invoice"]; assert b["items"][0]["price"] == 900, b
        assert "exchange rate" in v("POST", "/v1/quotes", {"title": "x", "contact": str(k), "currency": "XTS", "items": [{"product_id": c.chair}]}, 400)["error"]["message"]

def t_files():
    """The file of a list, and bringing prices in: names, numbers, mistakes, semicolons."""
    with Co() as c:
        l = c.list("Dealers", change=-10); c.items(l, c.chair, (10, "off", 5)); raw = http_("GET", f"/api/price-lists/{l}/file", None, {"Authorization": "Bearer " + tokens[c.me][0]})[1].decode()
        rows = list(csv.reader(io.StringIO(raw))); assert rows[0] == ["SKU", "Product", "From quantity", "Price", "Percent off", "Currency"] and ["CH-1", "Chair", "0", "900", "", "PKR"] in rows and ["CH-1", "Chair", "10", "855", "5", "PKR"] in rows, rows
        put = lambda text, **k: c.do("POST", f"/price-lists/{l}/import", {"csv": text, **k})
        r = put(raw, **{"try": True}); assert r["bad"] == 0 and r["products"] == 3; assert len(c.do("GET", f"/price-lists/{l}/prices?only=1")["rows"]) == 1
        r = put("\ufeffcode;qty;unit price;discount\nCH-1;1;1 850;\nch-1;25;;7,5\nNOPE;1;5;\nDE-1;1;;\nDE-1;x;5;\nDE-1;1;4,100;\nDE-1;1;4000;\n".replace("1 850", "850").replace("7,5", "7.5"))
        assert (r["prices"], r["products"], r["bad"]) == (3, 2, 4) and [w["row"] for w in r["wrong"]] == [4, 5, 6, 8], r; i = {x["name"]: x for x in c.do("GET", f"/price-lists/{l}/prices")["rows"]}
        assert i["Chair"]["price"] == 850 and i["Chair"]["steps"][1] == {"from": 25, "price": 832.5} and i["Desk"]["price"] == 4100, i
        c.product("Chair", 1); assert "Several" in put("Product,Price\nChair,3\n")["wrong"][0]["why"]; refused(c.me, "POST", f"/price-lists/{l}/import", {"csv": "a,b\n1,2"}); refused(c.me, "POST", f"/price-lists/{l}/import", {"csv": ""})
        n = c.do("POST", f"/price-lists/{l}/copy")["id"]; m = c.do("POST", f"/price-lists/{l}/copy")["id"]; assert [c.do("GET", f"/r/price_lists/{x}")["name"] for x in (n, m)] == ["Dealers (copy)", "Dealers (copy 2)"]; assert not c.do("GET", f"/r/price_lists/{n}")["active"] and sql(f"SELECT count(*) FROM price_items WHERE list_id={n}") == "3"

def t_rates():
    """Own rates of a company: they win, other companies do not see them, reports follow, a new home currency drops them."""
    with Co() as c, Co() as o:
        k = c.one(); st = sql(f"SELECT id FROM stages WHERE company_id={c.id} AND kind='won' LIMIT 1"); sql(f"INSERT INTO deals(company_id,contact_id,stage_id,title,amount,currency,closed_at) VALUES({c.id},{k},{st},'A',100,'USD',now()),({c.id},{k},{st},'B',7,'XTS',now())")
        won = lambda: c.do("GET", "/reports/sales?range=7d")["totals"]["won_amount"] if "won_amount" in c.do("GET", "/reports/sales?range=7d")["totals"] else sum(x["amount"] for x in c.do("GET", "/reports/sales?range=7d")["owners"]); p = float(sql("SELECT per_base FROM currencies WHERE code='PKR'")); near(won(), 100 * p)
        r = c.do("GET", "/company-rates"); x = {y["code"]: y for y in r["rows"]}; assert r["home"] == "PKR" and x["USD"]["used"][0] in ({"n": 1, "what": "deals"}, {"n": 1, "what": "products"}) and not x["XTS"]["rate"], x["USD"]
        c.do("PUT", "/company-rates", {"code": "usd", "rate": 300}); c.do("PUT", "/company-rates", {"code": "XTS", "rate": 10}); near(won(), 30070); assert c.price(k, c.lamp) == (15000, "") and o.price(0, o.lamp)[0] == round(50 * p, 2)
        aed = float(sql("SELECT per_base FROM currencies WHERE code='AED'")); near(c.price(k, c.lamp, 1, "AED")[0], 50 * 300 / (p / aed), .02) # over rupees, the other rate is the one of the platform
        assert c.do("GET", "/company-rates")["rows"][0]["own"]; assert o.do("GET", "/currencies")[0] == {"code": "PKR", "home": True, "rate": 1}
        for bad in ({"code": "PKR", "rate": 2}, {"code": "USD", "rate": 0}, {"code": "US", "rate": 2}, {"code": "USD", "rate": -4}): refused(c.me, "PUT", "/company-rates", bad)
        c.do("PUT", "/company-rates", {"code": "USD", "rate": None}); near(won(), 100 * p + 70); assert len(c.do("GET", "/company-rates/USD/days")) >= 1
        co = c.do("GET", "/me")["company"]; c.do("PUT", "/company-rates", {"code": "USD", "rate": 300}); c.do("PUT", "/company", {"name": co["name"], "timezone": co["timezone"], "country_code": co["country_code"], "settings": {**co["settings"], "currency": "AED"}}); near(won(), 100 * aed) # rates in rupees say nothing about dirhams

def t_source():
    """The platform: rates by hand, from three sources, a big change waits, what is fixed stays, trouble is told and tried again."""
    was = json.loads(sql("SELECT jsonb_agg(c) FROM currencies c")); s = lambda **k: api("super", "PUT", "/platform/rate-source", {"kind": "open", "url": "", "hour": 0, "most": 20, "every_code": False, **k}); get = lambda ok=True: api("super", "POST", "/platform/rate-source/get", {}, ok); at = lambda d, c: next((x for x in d["rows"] if x["code"] == c), None)
    sql("DELETE FROM currencies WHERE code IN ('JPY','TRY','CNY','KWD')")
    try:
        mock(PKR=281.4, INR=85.6, EUR=.915); s(); d = get(); assert at(d, "PKR")["per_base"] == 281.4 and at(d, "PKR")["source"] == "open" and not at(d, "TRY") and d["from"]["done_at"] and not d["from"]["held"], d["from"]
        mock(PKR=400); api("super", "PUT", "/platform/currencies", {"code": "INR", "fixed": True}); mock(INR=86.9); d = get(); assert at(d, "PKR")["per_base"] == 281.4 and d["from"]["held"] == [{"code": "PKR", "was": 281.4, "now": 400}] and at(d, "INR")["per_base"] == 85.6
        api("super", "PUT", "/platform/currencies", {"code": "PKR", "per_base": 400}); d = api("super", "GET", "/platform/currencies"); assert at(d, "PKR")["per_base"] == 400 and not d["from"]["held"]
        mock(PKR=402, EUR=.92, JPY=151.2); s(kind="ecb", every_code=True, most=50); d = get(); assert abs(at(d, "JPY")["per_base"] - 151.2) < .001 and at(d, "JPY")["source"] == "ecb" and at(d, "PKR")["per_base"] == 400 and abs(at(d, "EUR")["per_base"] - .92) < 1e-5, at(d, "JPY")
        s(kind="own", url=T + "/rates/own"); d = get(); assert abs(at(d, "PKR")["per_base"] - 402) < .001
        s(kind="own", url=T + "/rates/none"); c, b = get(False); assert c == 400 and "no rate" in str(b); d = api("super", "GET", "/platform/currencies"); assert d["from"]["problem"] and abs(at(d, "PKR")["per_base"] - 402) < .001
        for bad in ({"kind": "own", "url": "nowhere"}, {"kind": "x"}, {"hour": 24}, {"most": 0}): refused("super", "PUT", "/platform/rate-source", {"kind": "open", "url": "", "hour": 0, "most": 20, "every_code": False, **bad})
        refused("super", "PUT", "/platform/currencies", {"code": "USD", "per_base": 2}); refused("admin", "GET", "/platform/currencies"); refused("admin", "PUT", "/platform/rate-source", {})
        # by itself, once a day
        mock(PKR=403); s(); wait("rates that come by themselves", lambda: sql("SELECT per_base::float8 FROM currencies WHERE code='PKR'") == "403", 90); assert sql("SELECT per_base::float8 FROM currency_days WHERE code='PKR' AND day=(now() AT TIME ZONE 'UTC')::date") == "403"
        t = sql("SELECT tried_at FROM rate_source"); time.sleep(1); assert t == sql("SELECT tried_at FROM rate_source")
    finally:
        sql("UPDATE rate_source SET kind='hand',held='[]',problem='',tried_at=NULL,done_at=NULL,hour=5,most=20,every_code=true"); codes = ",".join(f"'{x['code']}'" for x in was); sql(f"DELETE FROM currencies WHERE code NOT IN ({codes})")
        for x in was: sql(f"INSERT INTO currencies(code,per_base,fixed,source) VALUES('{x['code']}',{x['per_base']},{str(x['fixed']).lower()},'{x['source']}') ON CONFLICT (code) DO UPDATE SET per_base=excluded.per_base,fixed=excluded.fixed,source=excluded.source")

def t_report():
    """The report: amounts without tax, against the list, what is left, a quote with an invoice once, other currencies; without costs for people who may not see them."""
    with Co() as c:
        k = c.one(); l = c.list("Dealers", change=-10); c.do("PATCH", f"/r/contacts/{k}", {"price_list_id": l})
        b = c.do("POST", "/r/bills", {"title": "B", "contact_id": k, "currency": "PKR", "tax": 18, "discount": 10, "items": [{"product_id": c.chair, "name": "Chair", "qty": 10, "price": 800}, {"name": "Work", "qty": 1, "price": 1000}]})["id"]; sql(f"UPDATE bills SET status='open',sent_at=now() WHERE id={b}")
        q = c.quote(k, {"product_id": c.desk, "name": "Desk", "qty": 1, "price": 4500}); sql(f"UPDATE quotes SET status='accepted',answered_at=now() WHERE id={q}"); d = c.quote(k, {"name": "Draft", "qty": 1, "price": 9})
        r = c.do("GET", "/reports/products?range=7d"); t = r["totals"]; assert (t["amount"], t["full_price"], t["cost"], t["cost_of"], t["n"], t["customers"], t["by_list"]) == (7200 + 900 + 4500, 9000 + 1000 + 4500, 6000 + 4000, 7200 + 4500, 2, 1, 11700), t
        assert [(x["name"], x["qty"], x["amount"]) for x in r["rows"]] == [("Chair", 10, 7200), ("Desk", 1, 4500), ("Work", 1, 900)] and [(x["name"], x["amount"]) for x in r["lists"]] == [("Dealers", 11700), ("Own lines", 900)] and sum(x["amount"] for x in r["series"]) == 12600, r
        b2 = c.do("POST", "/r/bills", {"title": "of the quote", "contact_id": k, "currency": "PKR", "tax": 0, "items": [{"product_id": c.desk, "name": "Desk", "qty": 1, "price": 4500}]})["id"]; sql(f"UPDATE bills SET status='open',sent_at=now(),quote_id={q} WHERE id={b2}"); assert c.do("GET", "/reports/products?range=7d")["totals"]["amount"] == 12600
        role = c.do("POST", "/r/roles", {"name": "Seller", "permissions": ["deals.view", "deals.edit", "bills.view", "contacts.view", "contacts.edit", "reports.view"]})["id"]; m = f"s@{c.me.split('@')[1]}"; c.do("POST", "/r/users", {"name": "Seller", "email": m, "password": "Some-Long-Pass-91", "role_id": role})
        import live; a = json.loads(http_("POST", "/api/auth/login", {"email": m, "password": "Some-Long-Pass-91"})[1])["access"]; http_("POST", "/api/me/password", {"current": "Some-Long-Pass-91", "next": live.ENV["SEED_PASSWORD"]}, {"Authorization": "Bearer " + a})
        x = api(m, "GET", "/reports/products?range=7d"); assert x["totals"]["cost"] is None and "cost_of" not in x["totals"] and x["totals"]["amount"] == 12600
        # A seller uses the prices, and sees neither cost nor margin, wherever they look.
        assert api(m, "POST", "/prices", {"contact_id": k, "lines": [{"product_id": c.chair, "qty": 1}]})["lines"][0]["price"] == 900; assert "cost" not in json.dumps([api(m, "POST", "/prices", {"contact_id": k, "lines": [{"product_id": c.chair, "qty": 1}]})["lines"], api(m, "GET", f"/price-lists/{l}/prices"), api(m, "GET", f"/r/products/{c.chair}"), api(m, "GET", "/r/products")])
        assert "margin" not in api(m, "POST", "/quotes/preview", {"title": "x", "contact_id": k, "currency": "PKR", "items": [{"product_id": c.chair, "name": "Chair", "qty": 1, "price": 900}]}); assert "cost" not in [f["name"] for f in api(m, "GET", "/schema")["resources"]["products"]["def"]["fields"]]
        api(m, "PATCH", f"/r/products/{c.chair}", {"cost": 1, "price": 1100}); assert sql(f"SELECT cost::float8||'|'||price::float8 FROM products WHERE id={c.chair}") == "600|1100"
        for x in (("PUT", f"/price-lists/{l}/prices", {"product_id": c.chair, "items": []}), ("POST", "/r/price_lists", {"name": "Z"}), ("DELETE", f"/r/price_lists/{l}", None), ("POST", f"/price-lists/{l}/copy", {}), ("PUT", f"/products/{c.chair}/cost", {"cost": 1}), ("PUT", f"/price-lists/{l}/customers", {"kind": "contacts", "id": k, "on": False}), ("POST", f"/price-lists/{l}/import", {"csv": "a"}), ("GET", "/company-rates", None), ("PUT", "/company-rates", {"code": "USD", "rate": 1})): assert refused(m, *x)[0] == 403, x
        api(m, "PATCH", f"/r/contacts/{k}", {"city": "x"}) # still works with the list on the contact

def t_apart():
    """Companies are apart; without the CRM there are no lists; the demo has them."""
    with Co() as a, Co() as b:
        l = a.list("Dealers", change=-10); k = b.one()
        for x in (("GET", f"/price-lists/{l}/prices"), ("GET", f"/price-lists/{l}/file"), ("GET", f"/price-lists/{l}/customers"), ("POST", f"/price-lists/{l}/copy", {}), ("PUT", f"/price-lists/{l}/prices", {"product_id": b.chair, "items": []})): assert refused(b.me, *x)[0] == 404, x
        refused(b.me, "PATCH", f"/r/contacts/{k}", {"price_list_id": l}); refused(b.me, "POST", "/r/price_lists", {"name": "x", "base": "list", "base_id": l}); m = b.list("Mine"); assert refused(b.me, "PUT", f"/price-lists/{m}/prices", {"product_id": a.chair, "items": []})[0] == 404; assert refused(b.me, "PUT", f"/price-lists/{m}/customers", {"kind": "contacts", "id": a.one(), "on": True})[0] == 404
        assert b.ask(k, (a.chair, 1))["lines"][0]["product_id"] == 0
    with Own("dialer") as c:
        menu = json.dumps(c.do("GET", "/me")); assert "/price-lists" not in menu and "/reports/products" not in menu and "/currencies" in menu; assert refused(c.me, "GET", "/r/price_lists")[0] == 403; c.do("PUT", "/company-rates", {"code": "EUR", "rate": 2})
    d = {x["name"]: x for x in api("admin", "GET", "/r/price_lists")["rows"]}; assert d["Dealers"]["orgs"] == 2 and d["Winter sale"]["state"] == "over" and d["Large orders"]["products"] == 2, d; assert api("admin", "GET", "/reports/products?range=90d")["totals"]["amount"] > 0

ALL = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0
    for n in sys.argv[1:] or ALL:
        t = time.time()
        try: ALL[n](); print("PASS", n, f"{time.time() - t:.0f}s", flush=True)
        except Exception: bad += 1; print("FAIL", n); traceback.print_exc()
    sys.exit(bad > 0)
