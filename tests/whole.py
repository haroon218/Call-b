#!/usr/bin/env python3
"""One company with every module on, and customers who pass through the modules. What one module learns, the others must know.
Needs mailmock, smsmock, metamock, shopmock, aimock, courmock. Phone calls are in wholecalls.py. Usage: python3 tests/whole.py [name ...]"""
import hashlib, hmac, http.client, json, re, sys, time, traceback, urllib.parse, uuid
from live import api, http_, sql, wait, tokens, PORT
import mail, sites
from mail import SRV, got, box
from points import Own
from outreach import RECIPE as SMS, texts
from outreach import sms as smsmock
NUM = "1000009"
U = uuid.uuid4().hex[:6]; D = str(uuid.uuid4().int)[:6]; seat = [0]
ALL = ["crm", "calls", "telephony", "flows", "dialer", "robocall", "outreach", "meta", "ai", "webchat"]
G = {}

def web(path, data, ip=None):
    seat[0] += 1; h = http.client.HTTPConnection("127.0.0.1", PORT, source_address=(ip or f"127.0.9.{seat[0] % 250 + 1}", 0), timeout=20)
    h.request("POST", path, json.dumps(data), {"Content-Type": "application/json", "User-Agent": "Mozilla/5.0"}); r = h.getresponse(); b = r.read(); return r.status, b
def one(q): return json.loads(sql(f"SELECT coalesce((SELECT row_to_json(x) FROM ({q}) x LIMIT 1),'{{}}')"))
def hist(c, k): return c.do("GET", f"/contacts/{k}/timeline")
def kinds(c, k): return {x["type"]: x["n"] for x in hist(c, k)["kinds"]}
def says(c, phone, text, name="Customer"):
    m = {"from": phone, "id": "wamid." + uuid.uuid4().hex, "type": "text", "text": {"body": text}}
    b = json.dumps({"object": "whatsapp_business_account", "entry": [{"id": "2000009", "changes": [{"field": "messages", "value": {"metadata": {"phone_number_id": NUM}, "contacts": [{"wa_id": phone, "profile": {"name": name}}], "messages": [m]}}]}]}).encode()
    assert http_("POST", "/hooks/meta/" + c.pub, b, {"X-Hub-Signature-256": "sha256=" + hmac.new(b"dev-app-secret", b, hashlib.sha256).hexdigest()})[0] == 200
    return int(wait("the conversation", lambda: sql(f"SELECT id FROM conversations WHERE company_id={c.id} AND account_id={c.acc} AND peer_id='{phone}'")))
def v1(c, m, p, d=None): s, b = http_(m, "/v1" + p, d, {"Authorization": "Bearer " + c.key}); assert s in (200, 201), (p, s, b); return json.loads(b)

def company():
    """Everything a new company sets up, by its own administrator."""
    if "c" in G: return G["c"]
    mail.clean(); c = Own(*ALL); G["c"] = c
    c.do("POST", "/r/mail_accounts", {"name": "Ours", "from_email": f"team@{c.me.split('@')[1]}", **SRV})
    c.do("POST", "/r/sms_services", {"name": "Texts", "main": True, "sender": "WHOLE", "credentials": "Authorization: Bearer sms-key", "recipe": SMS})
    c.acc = c.do("POST", "/r/meta_accounts", {"channel": "whatsapp", "name": "WhatsApp", "external_id": NUM, "waba_id": "2000009", "token": "dev-token", "app_secret": "dev-app-secret"})["id"]; c.pub = sql(f"SELECT public_id FROM meta_accounts WHERE id={c.acc}")
    k = c.do("POST", "/r/api_keys", {"name": "All", "scopes": ["orders", "contacts", "parcels", "tickets", "quotes", "payments"]}); c.key = k.get("key") or k["once"]["key"]
    c.do("POST", "/r/pay_methods", {"name": "Bank", "kind": "transfer", "details": "Meezan Bank PK00MEZN0001", "currencies": ["PKR"]})
    c.uid = int(sql(f"SELECT id FROM users WHERE company_id={c.id} ORDER BY id LIMIT 1"))
    return c

def t_sale():
    """Website form, deal by itself, quote, signature, payment, order, parcel, message, ticket: one person, one history."""
    c = company(); local, full, e = f"0301{D}7", f"92301{D}7", f"rabia-{U}@whole.test"
    f = c.do("POST", "/r/web_forms", {"name": "Contact us", "tag": "website", "owner_id": c.uid})["id"]; pub = sql(f"SELECT public_id FROM web_forms WHERE id={f}")
    c.do("POST", "/r/automations", {"name": "Lead to deal", "event": "contact.created", "actions": [{"type": "create_deal", "text": "New kitchen for {{name}}"}]})
    s, b = web(f"/v1/forms/{pub}", {"name": "Rabia Khan", "phone": local, "email": e}); assert s == 200, b
    k = int(wait("the contact", lambda: sql(f"SELECT id FROM contacts WHERE company_id={c.id} AND email='{e}'"))); G["k"] = k
    assert sql(f"SELECT phone_norm FROM contacts WHERE id={k}") == full, "a local number is kept with its country"
    d = int(wait("the deal", lambda: sql(f"SELECT id FROM deals WHERE contact_id={k}")))
    # a quote for that deal, by email; the customer signs, the deal is won
    q = c.do("POST", "/r/quotes", {"title": "Kitchen", "deal_id": d, "contact_id": k, "currency": "PKR", "tax": 0, "pay": "full", "sign": False, "items": [{"id": "a", "name": "Kitchen", "qty": 1, "price": 9000}, {"id": "b", "name": "Care", "qty": 1, "price": 500, "every": "month"}]})["id"]
    c.do("POST", f"/quotes/{q}/send", {"way": "email", "to": e, "subject": "Your kitchen", "text": "Here it is."}); m = wait("the email", lambda: next((x for x in reversed(box()) if e in x["to"] and "/quote/" in x["text"]), None), 25)
    page = "/quote/" + sql(f"SELECT code FROM quotes WHERE id={q}"); assert page in m["text"]
    x = http_("POST", page, "act=accept&name=Rabia+Khan&agree=1&version=1".encode(), {"Content-Type": "application/x-www-form-urlencoded", "User-Agent": "Mozilla/5.0"}); assert x[0] in (200, 303), x
    wait("the deal is won", lambda: sql(f"SELECT s.kind FROM deals d JOIN stages s ON s.id=d.stage_id WHERE d.id={d}") == "won"); assert float(sql(f"SELECT amount FROM deals WHERE id={d}")) >= 9000
    assert sql(f"SELECT status FROM contacts WHERE id={k}") == "customer", "who buys is a customer"
    c.do("POST", f"/quotes/{q}/pay-link", {}); p = int(sql(f"SELECT id FROM payments WHERE quote_id={q}")); assert sql(f"SELECT contact_id FROM payments WHERE id={p}") == str(k)
    c.do("POST", f"/payments/{p}/paid", {"reference": "TRX-9"}); wait("the quote knows", lambda: float(sql(f"SELECT paid FROM quotes WHERE id={q}")) == 9500)  # and the first month
    # the shop sends an order in another way of writing the number; then a parcel with only the order number
    o = v1(c, "POST", "/orders", {"id": f"W{U}", "number": f"W{U}", "customer_name": "R. Khan", "phone": f"+92 301 {D}7", "amount": 4500, "currency": "PKR", "items": [{"name": "Lamp", "qty": 1, "price": 4500}], "address": "House 12, Street 4", "city": "Lahore"})["order"]
    assert sql(f"SELECT contact_id FROM orders WHERE id={o['id']}") == str(k), "the order belongs to the same person"
    cour = c.do("POST", "/r/couriers", {"name": "Hand", "link": "https://courier.example.com/{{number}}", "patterns": ["HX-########"]})["id"]
    n = f"HX-{D}99"; c.do("POST", "/parcels", {"rows": [{"number": n, "courier_id": cour, "phone": local, "name": "Rabia"}]}); assert wait("the parcel's person", lambda: sql(f"SELECT coalesce(contact_id,0) FROM parcels WHERE company_id={c.id} AND number='{n}'")) == str(k)
    # the same person writes on WhatsApp, and by SMS
    v = says(c, full, "Where is my lamp?"); wait("the conversation's person", lambda: sql(f"SELECT coalesce(contact_id,0) FROM conversations WHERE id={v}") == str(k)); assert sql(f"SELECT count(*) FROM contacts WHERE company_id={c.id} AND phone_norm='{full}'") == "1", "nobody is there twice"
    c.do("POST", "/sms", {"contact_id": k, "text": "It leaves today."}); wait("the text", lambda: texts(full))
    t = c.do("POST", "/r/tickets", {"subject": "Lamp is broken", "contact_id": k})["id"]
    have = wait("the whole history", lambda: (h := kinds(c, k)) and {"form", "deal", "quote", "payment", "order", "parcel", "message", "sms", "ticket"} <= set(h) and h, 15)
    l = hist(c, k)["items"]; assert [x["at"] for x in l] == sorted((x["at"] for x in l), reverse=True) and len(l) == sum(have.values()), have
    assert [x["type"] for x in c.do("GET", f"/contacts/{k}/timeline?kind=payment")["items"]] == ["payment"] and c.do("GET", f"/contacts/{k}/timeline?kind=nothing", ok=False)[0] == 400
    for x in l:
        if x["path"]: assert x["path"].split("/")[1] in ("quotes", "payments", "parcels", "callbacks", "chat-orders", "reviews"), x
    # the money of the deal, its quote and its payment is one sale; the shop order is another
    c.do("PUT", "/points", {}); c.again(); money = one(f"SELECT * FROM contact_value WHERE contact_id={k}"); assert money["orders"] == 2, money

def t_stop():
    """Someone who says no in one place hears nothing in any other place of that way."""
    c = company(); phone, e = f"92302{D}8", f"omar-{U}@whole.test"; k = c.do("POST", "/r/contacts", {"name": "Omar Stop", "phone": "+" + phone, "email": e})["id"]
    c.do("POST", "/sms", {"contact_id": k, "text": "Hello Omar"}); x = wait("the text", lambda: (texts(phone) or [None])[0]); smsmock("/_in", {"hook": x["hook"], "from": "+" + phone, "text": "STOP"}); wait("no more texts", lambda: sql(f"SELECT sms_off_at IS NOT NULL FROM contacts WHERE id={k}") == "t")
    assert c.do("POST", "/sms", {"contact_id": k, "text": "Again"}, ok=False)[0] in (400, 409), "a text after STOP"; assert any(x["type"] == "consent" and x["a"] == "no" for x in hist(c, k)["items"])
    v = says(c, phone, "stop"); wait("no more WhatsApp", lambda: sql(f"SELECT count(*)>0 FROM consents WHERE contact_id={k} AND way='whatsapp' AND NOT yes") == "t")

def t_money():
    """Sales in several currencies count everywhere in the money of the company, once, and never as if they were the same money."""
    c = company(); per = float(sql("SELECT per_base FROM currencies WHERE code='PKR'")); won = int(sql(f"SELECT id FROM stages WHERE company_id={c.id} AND kind='won' ORDER BY id LIMIT 1"))
    a = c.do("GET", "/reports/sales?range=30d")["totals"]["won"]; b = c.do("GET", "/reports/credit?range=30d")["totals"]["all_amount"]
    c.do("POST", "/r/targets", {"name": "Month", "metric": "won_amount", "period": "month", "goal": 1000}); t = c.do("GET", "/home")["targets"][0]["value"]
    for amount, cur in ((round(per, 2), "PKR"), (3, "USD")): c.do("POST", "/r/deals", {"title": "Sale in " + cur, "amount": amount, "currency": cur, "stage_id": won, "owner_id": c.uid})
    near = lambda x, y: abs(float(x) - float(y)) < .02
    assert near(c.do("GET", "/reports/sales?range=30d")["totals"]["won"], float(a) + 4) and near(c.do("GET", "/reports/credit?range=30d")["totals"]["all_amount"], b + 4), (a, b, c.do("GET", "/reports/sales?range=30d")["totals"], c.do("GET", "/reports/credit?range=30d")["totals"])
    assert near(c.do("GET", "/home")["targets"][0]["value"], t + 4); assert {d["home_currency"] for d in c.do("GET", "/r/deals")["rows"]} == {"USD"}

def t_switch():
    """A module that is off takes its pages, its API and its part of the history away. The data stays."""
    c = company(); 
    if "k" not in G: t_sale()
    k = G["k"]; before = kinds(c, k); mods = lambda l: api("super", "PATCH", f"/r/companies/{c.id}", {"modules": l})
    mods([m for m in ALL if m not in ("meta", "robocall")]); time.sleep(5.5)
    try:
        assert [c.do("GET", p, ok=False)[0] for p in ("/r/wa_broadcasts", "/r/orders", "/r/meta_accounts")] == [403] * 3, "closed"
        h = kinds(c, k); assert "order" not in h and "deal" in h and "quote" in h, h
        l = [i["path"] for g in c.do("GET", "/me")["menu"] for i in g.get("items", [g])]; assert "/orders" not in l and "/broadcasts" not in l and "/deals" in l, l
    finally: mods(ALL); time.sleep(5.5)
    assert kinds(c, k) == before

def t_market():
    """An email campaign brings somebody to the website, the form puts them on the dialer's list, the deal is won: the campaign gets the credit."""
    c = company(); host = f"lamps{U}.test"; e, phone = f"zain-{U}@whole.test", f"92303{D}9"
    k = c.do("POST", "/r/contacts", {"name": "Zain Lamp", "phone": "+" + phone, "email": e, "tags": ["lamps"]})["id"]
    st = c.do("POST", "/r/sites", {"name": "Lamps", "domains": [host], "currency": "PKR"})["id"]; pub = sql(f"SELECT public_id FROM sites WHERE id={st}")
    g = c.do("POST", "/r/segments", {"name": "Lamp people", "match": "all", "rules": [{"field": "tag", "op": "is", "value": "lamps"}]})["id"]
    n = c.do("POST", "/r/outreach", {"name": "Lamp week", "channel": "email", "from_hour": 0, "to_hour": 24, "segment_id": g, "content": {"subject": "Lamps", "blocks": [{"type": "button", "text": "Look", "url": f"https://{host}/sale"}]}})["id"]; c.do("POST", f"/outreach/{n}/act/start", {})
    m = got(e, "Lamps", 40); l = next(x.replace("&amp;", "&") for x in re.findall(r'href="([^"]*/e/[^"]+)"', m["html"])); h = http.client.HTTPConnection("127.0.0.1", PORT); h.request("GET", urllib.parse.urlsplit(l).path, headers={"User-Agent": sites.UA}); q = dict(urllib.parse.parse_qsl(urllib.parse.urlsplit(h.getresponse().headers["Location"]).query))
    v = sites.V(pub, host=host); v.page("/sale", q={x: y for x, y in q.items() if x.startswith("utm")}); v.say(c=q["sy"], path="/sale"); assert v.sql("contact_id") == str(k), "the click says who it is"
    d = c.do("POST", "/r/campaigns", {"name": "Call them", "mode": "preview", "queue_id": c.do("POST", "/r/queues", {"name": "Sales", "number": "600"})["id"]})["id"]
    f = c.do("POST", "/r/web_forms", {"name": "Lamp form", "fields": ["name", "email"], "campaign_id": d})["id"]; fp = sql(f"SELECT public_id FROM web_forms WHERE id={f}")
    s, b = web(f"/v1/forms/{fp}", {"name": "Zain Lamp", "email": e, "phone": "+" + phone, "_visitor": f"{pub}.{v.key}"}); assert s == 200, b
    wait("the dialer's list", lambda: sql(f"SELECT count(*) FROM campaign_contacts WHERE campaign_id={d} AND contact_id={k}") == "1"); assert sql(f"SELECT count(*) FROM contacts WHERE company_id={c.id} AND email='{e}'") == "1", "the form knows the person"
    won = c.do("POST", "/r/deals", {"title": "Ten lamps", "contact_id": k, "amount": 7000, "currency": "PKR"})["id"]; c.do("PATCH", f"/r/deals/{won}", {"stage_id": int(sql(f"SELECT id FROM stages WHERE company_id={c.id} AND kind='won' ORDER BY id LIMIT 1"))})
    wait("a customer", lambda: sql(f"SELECT status FROM contacts WHERE id={k}") == "customer"); r = {x["name"]: x for x in c.do("GET", "/reports/credit?range=30d")["rows"]}; assert r["Lamp week"]["first"] > 0 and r["Lamp form"]["last"] == r["Lamp week"]["first"] and r["Lamp week"]["equal"] == r["Lamp form"]["equal"], r
    h = kinds(c, k); assert {"campaign", "form", "deal"} <= set(h), h

def t_erase():
    """Erasing a person reaches every module."""
    c = company()
    if "k" not in G: t_sale()
    k = G["k"]; e, digits = f"rabia-{U}@whole.test", f"301{D}7"
    n = c.do("POST", "/data-requests", {"kind": "delete", "contacts": [k], "words": "please"})["id"]; c.do("POST", f"/data-requests/{n}/erase", {"word": "DELETE", "anyway": True}); r = wait("the end", lambda: (x := c.do("GET", f"/data-requests/{n}")["request"]) and not x["job"] and x, 30); assert r["status"] == "done" and not r["job_error"], r
    left = [(t, x) for t, x in ((t, sql(f"SELECT count(*) FROM {t} x WHERE company_id={c.id} AND (x::text ILIKE '%{e}%' OR x::text LIKE '%{digits}%' OR x::text ILIKE '%Rabia%')")) for t in sql("SELECT table_name FROM information_schema.columns JOIN information_schema.tables USING(table_schema,table_name) WHERE table_schema='public' AND column_name='company_id' AND table_type='BASE TABLE' ORDER BY 1").split()) if x != "0"]
    assert not [x for x in left if x[0] not in ("data_requests",)], left

TESTS = [t_sale, t_stop, t_market, t_money, t_switch, t_erase]
if __name__ == "__main__":
    names, bad = sys.argv[1:], 0
    try:
        for t in TESTS:
            if names and t.__name__[2:] not in names: continue
            try: a = time.time(); t(); print(f"PASS {t.__name__[2:]} {time.time() - a:.0f}s", flush=True)
            except Exception: bad += 1; print(f"FAIL {t.__name__[2:]}", flush=True); traceback.print_exc()
    finally:
        if "c" in G: G["c"].__exit__()
    sys.exit(bad)
