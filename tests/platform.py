#!/usr/bin/env python3
"""The business of the platform from end to end: sign-up, trial, plans, invoices, payments, reminders, closing and opening, balance, brand, announcements.
Needs mailmock and paymock. Arguments: names of single tests (they build on each other: use them from the start)."""
import base64, datetime, json, os, re, signal, struct, sys, time, urllib.request, zlib
from live import api, http_, sql, wait, ENV, tokens, BASE
from providers import refused
from mail import box, got, platform as mailserver, clean as nomail
from pay import page, gate, RECIPE
U = str(int(time.time()))[-6:]; PW = ENV["SEED_PASSWORD"]; J = {"Content-Type": "application/json"}
A, B = f"lena{U}@brightco.test", f"omar{U}@slowco.test"; me = {}; plan = {}; HOME = BASE.replace("127.0.0.1", "localhost")
def pub(m, p, d=None, **h): c, b = http_(m, p, d, {**J, "X-Real-IP": f"203.0.113.{int(U) % 250 + 1}", **h}); return c, json.loads(b)
def day(n=0): return (datetime.date.fromisoformat(api("super", "GET", "/platform/setup")["today"]) + datetime.timedelta(days=n)).isoformat()
def setup(**d): api("super", "PUT", "/platform/setup", d)
def one(t, w): return json.loads(sql(f"SELECT coalesce((SELECT row_to_json(x) FROM (SELECT * FROM {t} WHERE {w} ORDER BY id DESC LIMIT 1) x),'{{}}')"))
def co(n): return one("companies", f"id={n}")
def last(n, more="true"): return one("invoices", f"company_id={n} AND {more}")
def tick(): api("super", "PUT", "/platform/setup", {}); time.sleep(.6)
def fresh(): time.sleep(5.2)
CLEAR = "DELETE FROM payments WHERE company_id IS NULL; DELETE FROM pay_methods WHERE company_id IS NULL; DELETE FROM invoices WHERE split_part(number,'-',3)~'^[0-9]+$' AND split_part(number,'-',3)::int>=1000 OR status='draft'; DELETE FROM signups WHERE email LIKE '%co.test'; DELETE FROM news WHERE title LIKE 'T63 %'"
keep = {}
KEEP = os.path.dirname(os.path.dirname(os.path.abspath(__file__))) + "/run/platform-keep.json" # a run that was cut off is put right by the next one
def prepare():
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(1))
    if os.path.exists(KEEP): keep.update(json.load(open(KEEP)))
    else:
        keep.update(next=sql("SELECT coalesce(next_invoice::text,'') FROM companies WHERE id=1"), setup=sql("SELECT row_to_json(s) FROM platform_setup s"), brand=sql("SELECT coalesce(json_agg(b),'[]') FROM (SELECT name,accent,title,words FROM brands WHERE company_id IS NULL) b")); json.dump(keep, open(KEEP, "w"))
    sql("UPDATE companies SET next_invoice=NULL WHERE id=1")
    nomail(); sql(CLEAR); sql("UPDATE platform_setup SET invoices_on=false,signup_on=false,next_number=1000,email='',signup_tell='',tax_rate=0,signup_block='{}',terms_url='',privacy_url='',signup_approve=false,due_days=7,ahead_days=7,lock_after=14,remind_days='{-3,1,7}'"); gate("/_reset", {})
def tidy():
    if keep["next"]: sql(f"UPDATE companies SET next_invoice='{keep['next']}' WHERE id=1")
    for n in sql("SELECT id FROM companies WHERE signed_up AND name~' [0-9]{6}$'").split(): api("super", "PATCH", f"/r/companies/{n}", {"status": "suspended"}, ok=False); api("super", "DELETE", f"/r/companies/{n}")
    sql(CLEAR); sql("DELETE FROM plans WHERE name~' [0-9]{6}$'"); s = json.loads(keep["setup"]); s = {k: v for k, v in s.items() if k not in ("id", "next_number")}
    sql("UPDATE platform_setup SET " + ",".join(f"{k}=(jsonb_populate_record(NULL::platform_setup,$j${json.dumps(s)}$j$)).{k}" for k in s)); sql("UPDATE brands SET logo=NULL,icon=NULL,logo_mime='',icon_mime='',version=version+1 WHERE company_id IS NULL")
    b = json.loads(keep["brand"])[0]; api("super", "PUT", "/platform/brand", b); sql("DELETE FROM brands WHERE company_id=1; UPDATE companies SET white_label=false WHERE id=1"); nomail(); os.remove(KEEP)
def png(w, h, c):
    raw = b"".join(b"\0" + bytes(c) * w for _ in range(h)); k = lambda t, d: struct.pack(">I", len(d)) + t + d + struct.pack(">I", zlib.crc32(t + d))
    return base64.b64encode(b"\x89PNG\r\n\x1a\n" + k(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0)) + k(b"IDAT", zlib.compress(raw)) + k(b"IEND", b"")).decode()

def t_setup():
    "Only the platform changes the setup, wrong values are refused, nothing can be offered without mail server, plan and prices"
    for who in ("admin", "ayesha"):
        for m, p in (("GET", "/platform/setup"), ("PUT", "/platform/setup"), ("GET", "/platform/revenue"), ("GET", "/platform/subscriptions"), ("GET", "/r/platform_invoices"), ("GET", "/r/signups"), ("GET", "/r/news"), ("GET", "/r/platform_payments"), ("GET", "/r/platform_pay_methods"), ("POST", "/platform/invoices"), ("POST", "/platform/companies/1/plan"), ("PUT", "/platform/brand")):
            c, r = api(who, m, p, {} if m != "GET" else None, ok=False); assert c == 403, (who, p, c, r)
    refused("legal_name", "super", "PUT", "/platform/setup", {"invoices_on": True, "legal_name": ""})
    for f, d in (("number_format", {"number_format": "INV"}), ("next_number", {"next_number": 5}), ("tax_rate", {"tax_rate": 120}), ("timezone", {"timezone": "Mars"}), ("due_days", {"due_days": 900}), ("remind_days", {"remind_days": [400]}), ("email", {"email": "a@b.test, c@d.test"}), ("terms_url", {"terms_url": "javascript:alert(1)"}), ("signup_on", {"signup_on": True})): refused(f, "super", "PUT", "/platform/setup", d)
    mailserver(); refused(None, "super", "PUT", "/platform/setup", {"signup_on": True})
    P = {"currency": "USD", "modules": ["crm", "calls", "telephony", "reports"], "public": True}
    plan["small"] = api("super", "POST", "/r/plans", {"name": "Small " + U, "price_month": 30, "price_year": 300, "max_users": 2, "max_channels": 2, "user_price": 10, "channel_price": 5, "setup_fee": 20, "trial_days": 14, "about": "To begin with", "points": ["2 people"], **P})["id"]
    plan["big"] = api("super", "POST", "/r/plans", {"name": "Big " + U, "price_month": 90, "max_users": 10, "max_channels": 10, "user_price": 8, "trial_days": 0, "best": True, "white_label": True, **{**P, "modules": P["modules"] + ["dialer", "flows"]}})["id"]
    plan["own"] = api("super", "POST", "/r/plans", {"name": "Hidden " + U, "price_month": 5, "max_users": 1, "max_channels": 1, **{**P, "public": False}})["id"]
    refused("modules", "super", "POST", "/r/plans", {"name": "x" + U, **P, "modules": ["gold"]}); refused("currency", "super", "POST", "/r/plans", {"name": "x" + U, **P, "currency": "XXX"})
    refused("signup_deck_id", "super", "PUT", "/platform/setup", {"signup_on": True, "signup_deck_id": None, "signup_pays_calls": True})
    deck = int(sql("SELECT id FROM rate_decks WHERE kind='price' ORDER BY id LIMIT 1")); assert pub("GET", "/api/signup")[1]["on"] is False and pub("POST", "/api/signup", {})[0] == 403
    setup(legal_name="Switchyard Cloud Ltd", address="12 Harbour Road\nKarachi", tax_id="PK-778", email=f"desk{U}@switchyard.test", tax_name="VAT", tax_rate=10, tax_included=False, signup_on=True, signup_deck_id=deck, signup_credit=3, signup_pays_calls=True, signup_block=["mailinator.com", "@Trash.test"], terms_url="https://switchyard.test/terms", timezone="Asia/Karachi", trial_remind=[7, 3, 1], topup_min=5, invoices_on=True, send_auto=True, signup_text="Start today.")
    s = pub("GET", "/api/signup")[1]; assert s["on"] and s["text"] == "Start today." and {plan["small"], plan["big"]} <= {p["id"] for p in s["plans"]} and plan["own"] not in {p["id"] for p in s["plans"]} and pub("GET", "/api/brand")[1]["signup"] is True, s

def t_brand():
    "Name, colour and logo of the platform are on the panel, in emails and on pages; files that are not pictures are refused"
    api("super", "PUT", "/platform/brand", {"name": "Harbour Voice", "accent": "#7a1fa2", "title": "Calls and customers", "words": "One place"}); b = pub("GET", "/api/brand")[1]; assert b["name"] == "Harbour Voice" and b["accent"]["light"].startswith("#"), b
    refused("accent", "super", "PUT", "/platform/brand", {"name": "X", "accent": "red;}"})
    refused(None, "super", "PUT", "/platform/brand/logo", {"data": base64.b64encode(b"<svg onload=alert(1)>").decode()}); refused(None, "super", "PUT", "/platform/brand/logo", {"data": "%%"})
    api("super", "PUT", "/platform/brand/logo", {"data": png(240, 60, (122, 31, 162))}); b = pub("GET", "/api/brand")[1]; c, d = http_("GET", b["logo"].replace(HOME, "")); assert c == 200 and d[:4] == b"\x89PNG"

def join(name, mail, p, zone="Asia/Karachi", **more): return pub("POST", "/api/signup", {"company": name + " " + U, "name": "Lena Fox", "email": mail, "phone": "+923001112223", "plan_id": plan[p], "cycle": "month", "timezone": zone, "country_code": "+92", "terms": True, "from": "ad", **more})
def t_signup():
    "A stranger signs up: checks, the link by email, the password, the first sign-in; a known address is not given away"
    for f, d in (("company", {"company": "<b>x"}), ("email", {"email": "nobody"}), ("email", {"email": f"a@mailinator.com"}), ("email", {"email": "a@x.trash.test"}), ("plan_id", {"plan_id": plan["own"]}), ("terms", {"terms": False})): c, r = pub("POST", "/api/signup", {"company": "Bright", "name": "L", "email": A, "plan_id": plan["small"], "terms": True, **d}); assert c == 400 and r["error"]["field"] == f, (d, r)
    c, r = join("Bright", "admin@northwind.test", "small"); assert c == 200 and r == {"sent": "admin@northwind.test"}; m = got("admin@northwind.test", "already have"); assert "Harbour Voice" in m["head"]["Subject"] and "/welcome" not in m["text"]
    assert sql("SELECT count(*) FROM signups WHERE email='admin@northwind.test'") == "0"
    c, r = join("Bright", "bot@brightco.test", "small", homepage="http://spam"); assert c == 200 and sql("SELECT count(*) FROM signups WHERE email='bot@brightco.test'") == "0"
    c, r = join("Bright", A.upper(), "small"); assert c == 200 and r["sent"] == A, r; m = got(A, "Confirm your address"); tok = re.search(r"/welcome#(\S+)", m["text"]).group(1); assert tok not in sql(f"SELECT row_to_json(e) FROM emails e WHERE to_email='{A}'") and tok not in sql(f"SELECT row_to_json(s) FROM signups s WHERE email='{A}'")
    assert pub("POST", "/api/signup/look", {"token": tok})[1]["company"] == "Bright " + U and pub("POST", "/api/signup/look", {"token": tok[:-2] + "zz"})[0] == 404
    c, r = pub("POST", "/api/signup/confirm", {"token": tok, "password": "short"}); assert c == 400 and r["error"]["field"] == "password"
    c, r = pub("POST", "/api/signup/confirm", {"token": tok, "password": PW}); assert c == 200 and r == {"email": A}, r; assert pub("POST", "/api/signup/confirm", {"token": tok, "password": PW})[0] == 404
    me["a"] = int(sql(f"SELECT company_id FROM users WHERE email='{A}'")); x = co(me["a"]); assert x["status"] == "trial" and x["signed_up"] and x["billing_on"] and x["price_deck_id"] and x["balance"] == 3 and x["max_users"] == 2 and x["slug"].startswith("bright") and x["country_code"] == "92" and x["modules"] == ["crm", "calls", "telephony", "reports", "flows"], x
    m = api(A, "GET", "/me"); assert not m["must_change_password"] and not m["closed"] and {"your-plan", "invoices"} <= {i["key"] for i in m["menu"]}, m; got(f"desk{U}@switchyard.test", "signed up")
    s = api("super", "GET", "/r/signups?q=" + A)["rows"][0]; assert s["status"] == "open" and s["made_id"] == me["a"] and "password" not in json.dumps(s), s

def t_trial():
    "Reminders before the end, then only the plan and the invoices are open, and nobody else gets in"
    n = me["a"]; sql(f"UPDATE companies SET trial_ends_at=now()+interval '2 days 5 hours' WHERE id={n}"); tick(); got(A, "Your trial ends in 3 days"); assert api(A, "GET", "/badges")["account"]["kind"] == "trial" and api("admin", "GET", "/badges")["account"] is None and "account" not in api("ayesha", "GET", "/badges"); k = len([m for m in box() if A in m["to"]]); tick(); assert len([m for m in box() if A in m["to"]]) == k
    api("super", "PATCH", f"/r/companies/{n}", {"trial_ends_at": (datetime.datetime.now(datetime.UTC) + datetime.timedelta(days=10)).strftime("%Y-%m-%dT%H:%M:%SZ")}); assert co(n)["trial_told"] == 1000
    role = int(sql(f"SELECT id FROM roles WHERE company_id={n} AND name='Agent'")); me["staff"] = f"staff{U}@brightco.test"; api(A, "POST", "/r/users", {"name": "Staff", "email": me["staff"], "role_id": role}); sql(f"UPDATE users SET password_hash=(SELECT password_hash FROM users WHERE email='{A}'),must_change_password=false WHERE email='{me['staff']}'"); assert api(me["staff"], "GET", "/me")["email"] == me["staff"]
    sql(f"UPDATE companies SET trial_ends_at=now()-interval '1 minute' WHERE id={n}"); tick(); got(A, "Your trial has ended"); assert co(n)["lock_why"] == "trial"; fresh()
    m = api(A, "GET", "/me"); assert m["closed"] == "trial" and {i["key"] for i in m["menu"]} == {"your-plan", "invoices", "provider-help"}, m["menu"]
    for g in ("/r/contacts", "/desk", "/r/deals", "/r/users", "/floor"): c, r = api(A, "GET", g, ok=False); assert c in (403, 404), (g, c, r)
    c, r = api(me["staff"], "GET", "/me", ok=False); assert c == 401 and r["error"]["code"] == "closed", (c, r); c, r = pub("POST", "/api/auth/login", {"email": me["staff"], "password": PW}); assert c == 401 and "administrator" in r["error"]["message"], r

def t_first():
    "A plan is chosen: preview, invoice with setup fee and tax, PDF, the public page, payment online, open again"
    n = me["a"]; s = api(A, "GET", "/subscription"); assert s["closed"] == "trial" and plan["own"] not in {p["id"] for p in s["plans"]} and s["may"]["plan"]
    ask = {"plan_id": plan["small"], "cycle": "month", "users": 3, "channels": 2}
    refused("plan_id", A, "POST", "/subscription", {**ask, "plan_id": plan["own"]}); q = api(A, "POST", "/subscription", {**ask, "preview": True})["quote"]
    assert q["now"] and q["open"] and q["subtotal"] == 60 and q["tax"] == 6 and q["total"] == 66 and q["each"] == 40 and not q["invoice"], q; assert last(n) == {} and co(n)["lock_why"] == "trial"
    r = api(A, "POST", "/subscription", ask); assert r["no_way"] and r["url"] == "" and r["quote"]["total"] == 66, r; v = last(n); assert v["number"] == f"INV-{day()[:4]}-01000" and v["status"] == "open" and v["due_on"] == day() and v["seller"]["name"] == "Switchyard Cloud Ltd" and v["total"] == 66 and co(n)["status"] == "suspended", v
    m = got(A, "Invoice " + v["number"]); assert m["files"][0]["name"] == v["number"] + ".pdf" and m["files"][0]["size"] > 5000 and "Harbour Voice" in m["head"]["From"], m["files"]
    c, t, _ = page(f"{HOME}/invoice/{v['code']}"); assert c == 200 and "66" in t and "VAT 10%" in t and "Bright " + U in t and "Setup, once" in t and "/brand/" in t; c, t, to = page(f"{HOME}/invoice/{v['code']}/pay", {}); assert c == 200 and not to and 'role="alert"' in t, t[:300]
    assert page(f"{HOME}/invoice/nonsense")[0] == 404; c, b = http_("GET", f"/invoice/{v['code']}/pdf"); assert c == 200 and b[:5] == b"%PDF-"
    P = "/r/platform_pay_methods"; me["card"] = api("super", "POST", P, {"name": "Card " + U, "kind": "service", "credentials": "Authorization: Bearer pay-key", "recipe": RECIPE, "enabled": True})["id"]; me["bank"] = api("super", "POST", P, {"name": "Bank " + U, "kind": "transfer", "details": "IBAN PK00 1234", "enabled": True})["id"]
    assert api("super", "POST", f"/platform/pay-methods/{me['card']}/check", {"amount": 5, "currency": "USD"})["link"]; assert all(U not in x["name"] for x in api("admin", "GET", "/r/pay_methods?size=100")["rows"]) and api("admin", "GET", f"/r/pay_methods/{me['card']}", ok=False)[0] == 404
    u = api(A, "POST", f"/invoices/{v['id']}/pay")["url"]; assert u.startswith(HOME + "/pay/") and api(A, "POST", f"/invoices/{v['id']}/pay")["url"] == u; p = one("payments", f"invoice_id={v['id']}"); assert p["company_id"] is None and p["amount"] == 66
    c, t, _ = page(u); assert c == 200 and v["number"] in t and "Harbour Voice" in t and "Bank " + U in t, t[:900]
    c, t, to = page(u + "/go", {"way": me["card"]}); assert to.startswith("http://127.0.0.1:9400"), (c, t[:400], to); gate("/_pay", {"code": p["code"]}); sql(f"UPDATE payment_tries SET look_at=now() WHERE payment_id={p['id']}")
    wait("the invoice to be paid", lambda: last(n)["status"] == "paid", 30); x = co(n); assert x["status"] == "active" and x["lock_why"] == "" and x["trial_ends_at"] is None and x["max_users"] == 3 and x["setup_paid"], x
    m = got(A, "is paid"); assert m["files"]; fresh(); m = api(A, "GET", "/me"); assert not m["closed"] and len(m["menu"]) > 5; assert api(me["staff"], "GET", "/me")["email"]; assert "Paid" in page(f"{HOME}/invoice/{v['code']}")[1]
    assert api("admin", "GET", f"/invoices/{v['id']}/pdf", ok=False)[0] == 404 and api("admin", "POST", f"/invoices/{v['id']}/pay", {}, ok=False)[0] == 404 and api("admin", "GET", f"/r/invoices/{v['id']}", ok=False)[0] == 404 and api(me["staff"], "GET", "/r/invoices", ok=False)[0] == 403 and api(me["staff"], "GET", "/subscription", ok=False)[0] == 403

def shift(n, d):
    "as if the period had begun d days earlier"
    sql(f"UPDATE companies SET next_invoice=next_invoice-{d},bill_day=extract(day FROM next_invoice-{d}) WHERE id={n}; UPDATE invoices SET from_on=from_on-{d},to_on=to_on-{d} WHERE company_id={n} AND from_on IS NOT NULL")
def t_change():
    "More starts at once and costs the days that are left; less waits for the next period; the year gives the rest of the month back"
    n = me["a"]; sql(f"UPDATE companies SET next_invoice=date '{day()}'+20,bill_day=extract(day FROM date '{day()}'+20) WHERE id={n}"); s = api(A, "GET", "/subscription"); total = (datetime.date.fromisoformat(co(n)["next_invoice"]) - datetime.date.fromisoformat(sql(f"SELECT (next_invoice-interval '1 month')::date FROM companies WHERE id={n}"))).days
    q = api(A, "POST", "/subscription", {"plan_id": plan["small"], "cycle": "month", "users": 5, "channels": 2, "preview": True})["quote"]; assert q["now"] and abs(q["subtotal"] - round(20 * 20 / total, 2)) < .02 and q["each"] == 60, (q, total)
    q = api(A, "POST", "/subscription", {"plan_id": plan["big"], "cycle": "month", "users": 10, "channels": 10})["quote"]; assert abs(q["subtotal"] - round(50 * 20 / total, 2)) < .02, q; x = co(n); assert x["plan_id"] == plan["big"] and x["max_users"] == 10 and "dialer" in x["modules"] and last(n)["kind"] == "change" and last(n)["status"] == "open" and x["status"] == "active"
    nx = x["next_invoice"]; q = api(A, "POST", "/subscription", {"plan_id": plan["small"], "cycle": "month", "users": 2, "channels": 2})["quote"]; assert not q["now"] and q["total"] == 0 and q["from"][:10] == nx and q["each"] == 30 and co(n)["change_next"]["users"] == 2 and co(n)["plan_id"] == plan["big"], q
    assert api(A, "GET", "/subscription")["next_sum"] == 30; api(A, "DELETE", "/subscription/change"); assert co(n)["change_next"] is None
    c, r = api(A, "POST", "/subscription", {"plan_id": plan["own"], "cycle": "month"}, ok=False); assert c == 400; refused("users", "super", "POST", f"/platform/companies/{n}/plan", {"plan_id": plan["own"], "cycle": "month"})
    q = api(A, "POST", "/subscription", {"plan_id": plan["big"], "cycle": "year", "users": 10, "channels": 10, "preview": True})["quote"]; assert q["now"] and abs(q["subtotal"] - (1080 - round(90 * 20 / total, 2))) < .02 and any(l["amount"] < 0 for l in q["lines"]), q
    api(A, "POST", "/subscription", {"plan_id": plan["small"], "cycle": "month", "users": 2, "channels": 2})

def t_period():
    "The next period is written before it starts, with the change that was chosen; numbers have no gaps; discount, own price and own tax count"
    n = me["a"]; sql(f"UPDATE companies SET next_invoice=date '{day()}'+5 WHERE id={n}"); api("super", "PATCH", f"/r/companies/{n}", {"discount": 50, "own_tax_rate": 0}); tick(); wait("the invoice", lambda: last(n)["kind"] == "plan" and last(n)["from_on"] == day(5)); v = last(n); assert v["subtotal"] == 15 and v["tax"] == 0 and v["due_on"] == day(12) and co(n)["plan_id"] == plan["small"] and co(n)["max_users"] == 2 and co(n)["change_next"] is None and co(n)["modules"] == ["crm", "calls", "telephony", "reports", "flows"], (v, co(n))
    tick(); tick(); assert sql(f"SELECT count(*) FROM invoices WHERE company_id={n} AND kind='plan' AND from_on='{day(5)}'") == "1"; l = sql("SELECT string_agg(split_part(number,'-',3)::int::text,' ' ORDER BY id) FROM invoices WHERE number LIKE 'INV-%' AND split_part(number,'-',3)::int>=1000").split(); assert [int(x) for x in l] == list(range(1000, 1000 + len(l))), l
    api("super", "PATCH", f"/r/companies/{n}", {"discount_until": day(-1), "own_price": 25, "own_tax_rate": None}); s = api(A, "GET", "/subscription"); assert s["next_sum"] == 25 and s["tax_rate"] == 10, s

def t_unpaid():
    "Reminders go out once each, then the panel closes, except for a company that is never closed; paying opens it at once"
    n = me["a"]; v = last(n); old = last(n, "kind='change'"); api("super", "POST", f"/platform/invoices/{old['id']}/paid", {"by": "cash", "reference": "K-1", "on": day(-1)}); assert last(n, "kind='change'")["paid_at"][:10] in (day(-1), day(-2))
    def late(d): sql(f"UPDATE invoices SET due_on=date '{day()}'-({d}),issued_on=date '{day()}'-({d})-7 WHERE id={v['id']}"); tick()
    late(-3); got(A, "is due on"); late(1); m = got(A, "is still open"); assert "the panel closes on" in m["text"], m["text"]; k = len([m for m in box() if A in m["to"]]); tick(); assert len([m for m in box() if A in m["to"]]) == k
    s = api(A, "GET", "/subscription"); assert s["open"][0]["late"] and s["open"][0]["closes_on"][:10] == day(14), s["open"]; api("super", "PATCH", f"/r/companies/{n}", {"never_lock": True}); late(15); assert co(n)["status"] == "active"; api("super", "PATCH", f"/r/companies/{n}", {"never_lock": False}); tick()
    wait("closed", lambda: co(n)["lock_why"] == "unpaid"); got(A, "The panel is closed until"); got(f"desk{U}@switchyard.test", "is closed"); fresh(); assert api(A, "GET", "/me")["closed"] == "unpaid" and api(me["staff"], "GET", "/me", ok=False)[0] == 401
    c, r = api(A, "POST", "/subscription", {"plan_id": plan["big"], "cycle": "month"}, ok=False); assert c == 409, r
    u = api(A, "POST", f"/invoices/{v['id']}/pay")["url"]; p = one("payments", f"invoice_id={v['id']}"); c, t, to = page(u + "/go", {"way": me["bank"]}); c, t, _ = page(u + "/sent", {"reference": "TR 99", "way": me["bank"]}); wait("the transfer to wait", lambda: one("payments", f"id={p['id']}")["status"] == "check", 5); assert api(A, "GET", "/subscription")["open"][0]["checking"]
    got(f"desk{U}@switchyard.test", "Invoice " + v["number"]); api("super", "POST", f"/platform/payments/{p['id']}/not-paid", {}); got(A, "could not find your transfer"); page(u + "/sent", {"reference": "TR 100", "way": me["bank"]}); api("super", "POST", f"/platform/payments/{p['id']}/paid", {})
    v = last(n); assert v["status"] == "paid" and v["reference"] == "TR 100" and co(n)["status"] == "active", v; assert api(A, "GET", "/me")["closed"] == "" and api("super", "POST", f"/platform/payments/{p['id']}/paid", {}, ok=False)[0] == 409 and api("super", "POST", f"/platform/invoices/{v['id']}/paid", {}, ok=False)[0] == 409

def t_topup():
    "Balance is bought with an invoice, booked once and without the tax; orders that waited go on"
    n = me["a"]; b0 = co(n)["balance"]; refused("amount", A, "POST", "/subscription/topup", {"amount": 1}); r = api(A, "POST", "/subscription/topup", {"amount": 25}); r = api(A, "POST", "/subscription/topup", {"amount": 40}); v = last(n); assert v["kind"] == "topup" and v["total"] == 44 and r["url"] and sql(f"SELECT count(*) FROM invoices WHERE company_id={n} AND kind='topup' AND status='open'") == "1", v
    p = one("payments", f"invoice_id={v['id']}"); page(r["url"] + "/go", {"way": me["card"]}); gate("/_pay", {"code": p["code"]}); sql(f"UPDATE payment_tries SET look_at=now() WHERE payment_id={p['id']}"); wait("the balance", lambda: co(n)["balance"] == b0 + 40, 30); time.sleep(1); assert sql(f"SELECT count(*) FROM ledger WHERE company_id={n} AND reference='{v['number']}'") == "1"
    assert api("super", "POST", f"/platform/invoices/{v['id']}/returned", {"why": "x"}, ok=False)[0] == 409; sql("UPDATE platform_setup SET topups=false"); assert api(A, "POST", "/subscription/topup", {"amount": 40}, ok=False)[0] == 409; sql("UPDATE platform_setup SET topups=true")

def t_byhand():
    "Invoices written by hand: a draft that only the platform sees, changed, issued, sent, cancelled; paid and given back"
    n = me["a"]; L = [{"text": "Training", "qty": 2, "price": 75}, {"text": "Friend price", "qty": 1, "price": -10}, {"text": "", "qty": 1, "price": 0}]
    for f, d in (("lines", {"lines": []}), ("lines", {"lines": [{"text": "x", "qty": 1, "price": -5}]}), ("company_id", {"company_id": 0, "lines": L}), ("currency", {"lines": L, "currency": "XXX"})): refused(f, "super", "POST", "/platform/invoices", {"company_id": n, **d})
    i = api("super", "POST", "/platform/invoices", {"company_id": n, "lines": L, "note": "Thank you"})["id"]; assert last(n)["status"] == "draft" and last(n)["total"] == 154 and api(A, "GET", f"/r/invoices/{i}", ok=False)[0] == 404 and all(x["status"] != "draft" for x in api(A, "GET", "/r/invoices?size=100")["rows"]) and page(f"{HOME}/invoice/{last(n)['code']}")[0] == 404
    i = api("super", "PUT", f"/platform/invoices/{i}", {"lines": L[:1]})["id"]; assert last(n)["total"] == 165; api("super", "POST", f"/platform/invoices/{i}/issue", {}); v = last(n); assert v["status"] == "open" and v["number"]; got(A, "Invoice " + v["number"]); assert api("super", "PUT", f"/platform/invoices/{i}", {"lines": L}, ok=False)[0] == 409 and api("super", "POST", f"/platform/invoices/{i}/delete", {}, ok=False)[0] == 409
    refused("why", "super", "POST", f"/platform/invoices/{i}/void", {}); api("super", "POST", f"/platform/invoices/{i}/void", {"why": "Wrong price"}); assert last(n)["status"] == "void" and "Wrong price" in last(n)["note"]; assert "cancelled" in page(f"{HOME}/invoice/{v['code']}")[1] and api(A, "POST", f"/invoices/{i}/pay", {}, ok=False)[0] == 409
    i = api("super", "POST", "/platform/invoices", {"company_id": n, "lines": L[:1], "issue": True})["id"]; api("super", "POST", f"/platform/invoices/{i}/paid", {"by": "cheque"}); api("super", "POST", f"/platform/invoices/{i}/returned", {"why": "Cancelled course"}); assert last(n)["status"] == "returned"
    x = api("super", "GET", f"/r/platform_invoices/{i}"); assert x["company_id_label"].startswith("Bright") if "company_id_label" in x else x["bill_name"].startswith("Bright"), x

def t_leave():
    "The company ends its account, takes it back, ends it again; it stays open until the paid days are over and can come back"
    n = me["a"]; nx = co(n)["next_invoice"]; r = api(A, "POST", "/subscription/leave", {"why": "Too expensive"}); assert r["on"][:10] == nx; got(f"desk{U}@switchyard.test", "wants to leave"); got(A, "Your account ends on"); api(A, "DELETE", "/subscription/leave"); assert co(n)["ends_on"] is None
    api(A, "POST", "/subscription/leave", {"why": "Too expensive"}); k = sql(f"SELECT count(*) FROM invoices WHERE company_id={n}"); sql(f"UPDATE companies SET ends_on='{day()}',next_invoice='{day()}' WHERE id={n}"); tick(); wait("the end", lambda: co(n)["lock_why"] == "left"); assert sql(f"SELECT count(*) FROM invoices WHERE company_id={n}") == k; got(A, "Your account has ended"); fresh(); assert api(A, "GET", "/me")["closed"] == "left"
    r = api(A, "POST", "/subscription", {"plan_id": plan["small"], "cycle": "year", "users": 2, "channels": 2}); assert r["quote"]["subtotal"] == 300 and r["quote"]["open"], r; api("super", "POST", f"/platform/invoices/{last(n)['id']}/paid", {"by": "cash"}); x = co(n); assert x["status"] == "active" and x["cycle"] == "year" and x["next_invoice"][:4] == str(int(day()[:4]) + 1), x

def t_approve():
    "With approval a person decides; a plan without free days asks for the first payment at once; refused people are told why"
    setup(signup_approve=True); c, r = join("Slow", B, "big"); assert c == 200; tok = re.search(r"/welcome#(\S+)", got(B, "Confirm your address")["text"]).group(1); assert pub("POST", "/api/signup/confirm", {"token": tok, "password": PW})[1] == {"waiting": True, "email": B}; got(f"desk{U}@switchyard.test", "wants to sign up")
    s = one("signups", f"email='{B}'"); assert s["status"] == "waiting" and pub("POST", "/api/auth/login", {"email": B, "password": PW})[0] == 401; me["b"] = api("super", "POST", f"/platform/signups/{s['id']}/open", {})["id"]; got(B, "is open"); m = api(B, "GET", "/me"); assert m["closed"] == "trial" and api("super", "POST", f"/platform/signups/{s['id']}/open", {}, ok=False)[0] == 409
    c, r = join("Refused", f"no{U}@badco.test", "small"); tok = re.search(r"/welcome#(\S+)", got(f"no{U}@badco.test", "Confirm")["text"]).group(1); pub("POST", "/api/signup/confirm", {"token": tok, "password": PW}); s = one("signups", f"email='no{U}@badco.test'"); api("super", "POST", f"/platform/signups/{s['id']}/refuse", {"why": "We only work with shops."}); assert "only work with shops" in got(f"no{U}@badco.test", "Your account for")["text"]; setup(signup_approve=False)

def t_white():
    "With a white label the company has its own name, colour and logo for the panel, its pages and its emails"
    c, r = api("admin", "PUT", "/own-brand", {"name": "Northwind Desk", "accent": "#b3261e"}, ok=False); b = api("admin", "GET", "/own-brand"); assert not b.get("white_label"), b
    api("super", "PATCH", "/r/companies/1", {"white_label": True}); api("admin", "PUT", "/own-brand", {"name": "Northwind Desk", "accent": "#b3261e", "title": "Desk", "words": ""}); fresh(); m = api("admin", "GET", "/me")["brand"]; assert m["name"] == "Northwind Desk", m
    assert api("ayesha", "PUT", "/own-brand", {"name": "x"}, ok=False)[0] == 403 and api(A, "GET", "/me")["brand"]["name"] == "Harbour Voice" and pub("GET", "/api/brand")[1]["name"] == "Harbour Voice"
    c, _ = http_("GET", "/brand-host?domain=evil.example"); assert c in (403, 404)

def t_money():
    "Subscriptions and revenue show the same as the invoices"
    r = api("super", "GET", "/platform/revenue"); s = api("super", "GET", "/platform/subscriptions")["rows"]; a = next(x for x in s if x["id"] == me["a"]); assert abs(a["month_usd"] - 25) < .01, a; assert abs(r["now"]["mrr"] - sum(x["month_usd"] for x in s)) < .05, (r["now"], s)
    assert len(r["months"]) == 12 and r["signups"]["paid"] >= 1 and abs(r["now"]["open"] - float(sql("SELECT coalesce(sum(total/per_base),0) FROM invoices WHERE reseller_id IS NULL AND status='open'"))) < .01 and sum(x["invoices"] for x in r["ages"]) == int(sql("SELECT count(*) FROM invoices WHERE reseller_id IS NULL AND status='open'")), r
    q = api("super", "POST", "/platform/companies/2/plan", {"plan_id": plan["small"], "cycle": "month", "users": 12, "channels": 10, "start": day(30), "preview": True})["quote"]; assert q["subtotal"] == 30 + 10 * 10 + 8 * 5, q

def t_news():
    "Announcements reach only those they are meant for, at their time, once by email; a closed banner stays closed"
    def mine(u): return [x for x in api(u, "GET", "/news")["rows"] if x["title"].startswith("T63 ")]
    def put(t, **d): return api("super", "POST", "/r/news", {"title": "T63 " + t, "body": "Text", "live": True, **d})["id"]
    a = put("all", banner=True); assert mine("ayesha")[0]["banner"] and mine(A) and not mine("ayesha")[0]["seen"]; api("ayesha", "POST", "/news/seen", {"ids": [a]}); x = mine("ayesha")[0]; assert x["seen"] and not x["closed"]; api("ayesha", "POST", "/news/seen", {"ids": [a], "close": True}); assert mine("ayesha")[0]["closed"] and not mine("bilal")[0]["closed"]
    put("admins", who="admins"); put("one", companies=[me["a"]]); put("plan", plans=[plan["small"]]); put("module", modules=["robocall"]); put("later", starts_at="2099-01-01T00:00:00Z"); put("draft", live=False); T = lambda u: {x["title"][4:] for x in mine(u)}
    assert T("ayesha") == {"all", "module"} and T("admin") == {"all", "admins", "module"} and T(A) == {"all", "admins", "one", "plan"} and T(me["staff"]) == {"all", "one", "plan"}, (T("ayesha"), T("admin"), T(A), T(me["staff"]))
    i = put("work", kind="maintenance", work_from="2099-01-01T20:00:00Z", work_to="2099-01-01T21:30:00Z", by_email=True, companies=[me["a"]]); m = got(A, "T63 work"); assert "2 January 2099, 01:00 to 02:30 (Asia/Karachi)" in m["text"], m["text"]; time.sleep(1); api("super", "PATCH", f"/r/news/{i}", {"body": "New"}); time.sleep(1); assert len([m for m in box() if "T63 work" in m["head"]["Subject"] and A in m["to"]]) == 1 and not [m for m in box() if "T63 work" in m["head"]["Subject"] and "admin@northwind.test" in m["to"]]
    refused("link", "super", "POST", "/r/news", {"title": "T63 x", "link": "javascript:1"}); refused(None, "super", "POST", "/r/news", {"title": "T63 x", "starts_at": "2030-01-02T00:00:00Z", "ends_at": "2030-01-01T00:00:00Z"}); r = api("super", "GET", f"/r/news/{a}"); assert r["reach"] > 5 and r["seen"] == 1 and r["state"] == "live", r

if __name__ == "__main__":
    want = sys.argv[1:]; bad = 0
    if want and want[0].startswith("--"): # small helpers for the browser test of call-f (tests/billing.cjs)
        do = want.pop(0)
        if do == "--prepare": prepare(); mailserver()
        elif do == "--tidy": keep.update(json.load(open(KEEP))); tidy()
        elif do == "--mail": print(got(*want)["text"])
        elif do == "--pay": gate("/_pay", {"code": want[0]}); sql(f"UPDATE payment_tries SET look_at=now() WHERE payment_id=(SELECT id FROM payments WHERE code='{want[0]}')")
        elif do == "--way": print(api("super", "POST", "/r/platform_pay_methods", {"name": "Card", "kind": "service", "credentials": "Authorization: Bearer pay-key", "recipe": RECIPE, "enabled": True})["id"])
        sys.exit()
    prepare()
    try:
        for k, f in list(globals().items()):
            if k.startswith("t_") and f.__module__ == "__main__" and (not want or k[2:] in want):
                t0 = time.time()
                try: f(); print(f"ok   {k[2:]:10} {time.time()-t0:5.1f}s", flush=True)
                except Exception:
                    import traceback; traceback.print_exc(); print("FAIL", k[2:], flush=True); bad = 1; break
    finally: tidy()
    sys.exit(bad)
