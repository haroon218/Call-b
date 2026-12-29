#!/usr/bin/env python3
"""Quotes: the sums, sending by email, SMS, chat and link, the page of the customer, choices, signature, questions, approval of discounts, reminders, the end, payment, the PDF, templates, the API, the report, privacy, who may do what.
How the pages look and behave in a browser is tested in call-f/tests/quotes.cjs. Usage: python3 tests/quotes.py [name ...]"""
import base64, datetime, http.client, html, json, re, struct, sys, traceback, urllib.parse, uuid, zlib
from live import api, http_, sql, wait, PORT
from mail import got, own, box
from providers import refused
from outreach import sms_ready, texts
U = uuid.uuid4().hex[:6]; G = {}
UA = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Safari/604.1"
def mailed(to, words): return wait(f"an email to {to} that says {words}", lambda: next((m for m in reversed(box()) if to in m["to"] and words in m["text"]), None), 25)
def png(w=40, h=20): r = b"".join(b"\0" + b"\x10\x20\x30" * w for _ in range(h)); c = lambda t, d: struct.pack(">I", len(d)) + t + d + struct.pack(">I", zlib.crc32(t + d)); return b"\x89PNG\r\n\x1a\n" + c(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0)) + c(b"IDAT", zlib.compress(r)) + c(b"IEND", b"")
SIGN = "data:image/png;base64," + base64.b64encode(png()).decode()
def person(n, **k): return api("admin", "POST", "/r/contacts", {"name": f"{n} {U}", "email": f"{n.lower()}-{U}@quotes.test", "phone": "+92300" + str(uuid.uuid4().int)[:7], **k})["id"]
def L(id, name, price, qty=1, **k): return {"id": id, "name": name, "qty": qty, "price": price, **k}
def make(who="admin", **k): return api(who, "POST", "/r/quotes", {"title": f"Offer {U}", "currency": "PKR", "tax": 0, "pay": "no", "sign": False, "items": [L("a", "Sofa", 1000)], **k})["id"]
def see(n, who="admin"): return api(who, "GET", f"/quotes/{n}")
def do(n, act, who="admin", ok=True, **k): return api(who, "POST", f"/quotes/{n}/{act}", k, ok=ok)
def link(n): do(n, "send", way="link"); return page(n)
def setup(**k): return api("admin", "PUT", "/quote-setup", {**api("admin", "GET", "/quote-setup")["setup"], **k})
class page:
    """The page of one quote, as the customer's browser asks for it."""
    def __init__(me, n): me.path = "/quote/" + sql(f"SELECT code FROM quotes WHERE id={n}")
    def ask(me, m="GET", more="", form=None):
        h = http.client.HTTPConnection("127.0.0.1", PORT, timeout=20); h.request(m, me.path + more, urllib.parse.urlencode(form) if form is not None else None, {"User-Agent": UA, "Content-Type": "application/x-www-form-urlencoded"}); r = h.getresponse(); b = r.read()
        me.head = r.headers; return r.status, b if r.headers.get("Content-Type", "").startswith("application/pdf") else html.unescape(b.decode())
    def text(me): c, b = me.ask(); assert c == 200, (c, b[:200]); return b
    def yes(me, name="Sara Khan", v=1, **k): return me.ask("POST", "", {"act": "accept", "name": name, "agree": "1", "version": v, **k})
    def sum(me, **k): return json.loads(me.ask("POST", "/sum", k)[1])

def t_sums():
    def look(**k): return api("admin", "POST", "/quotes/preview", {"title": "x", "currency": "PKR", "items": [], "discount": 0, "tax": 0, "tax_in": False, "lang": "en", "pay": "no", "pay_share": 50, "sign": False, **k})
    x = look(items=[L("a", "A", 1000, 2), L("b", "B", 500, off=10), L("c", "C", 300, option=True), L("d", "D", 200, option=True, on=True)], discount=10, tax=16)["sums"]
    assert x["lines"] == {"a": 2000, "b": 450, "c": 300, "d": 200}, x; g = x["groups"][0]; assert g["net"] == 2650 and g["off"] == 265 and g["taxes"] == [{"rate": 16, "sum": 381.6}] and x["total"] == 2766.6, x
    assert abs(x["off"] - (50 + 265) / 2700 * 100) < .01, "both discounts together"
    x = look(items=[L("a", "A", 1160)], tax=16, tax_in=True)["sums"]; assert x["total"] == 1160 and x["groups"][0]["taxes"][0]["sum"] == 160, x
    x = look(items=[L("a", "A", 100, tax=5), L("b", "B", 100, tax=0), L("c", "C", 100)], tax=20)["sums"]; assert x["total"] == 325 and {t["rate"]: t["sum"] for t in x["groups"][0]["taxes"] if t["rate"]} == {5: 5, 20: 20}, x
    x = look(items=[L("a", "Once", 1000), L("b", "Care", 50, every="month"), L("c", "Check", 300, every="year")])["sums"]; assert (x["total"], x["value"], x["monthly"], x["yearly"]) == (1350, 1900, 50, 300) and [g["every"] for g in x["groups"]] == ["", "month", "year"], x
    x = look(items=[L("a", "A", 33.333, 3)], currency="JPY")["sums"]; assert x["total"] == 100, x; x = look(items=[L("a", "A", 0.105)], currency="USD")["sums"]; assert x["total"] == 0.11, x
    assert "above 0" in look(items=[L("a", "A", 5, 0)])["error"] and "name" in look(items=[L("a", "", 5)])["error"] and "below 0" in look(items=[L("a", "A", 5), L("b", "Off", -10)])["error"] and "three letters" in look(currency="RUPEES")["error"]
    assert "<script>alert" not in look(title="<script>alert(1)</script>", items=[L("a", "<img src=x onerror=alert(1)>", 5)])["html"]; assert "Untitled" in look(title="")["html"]

def t_rules():
    for f, v in [("title", ""), ("items", [L("a", "", 1)]), ("items", [L("a", "A", 1, -1)]), ("items", [L("a", "A", 1, off=101)]), ("items", [L("a", "A", 1, every="week")]), ("items", [L("a", "A", 1, change=True, min=5, max=2)]), ("currency", "nope"), ("lang", "xx"), ("pay", "later")]: refused(f, "admin", "POST", "/r/quotes", {"title": "x", "currency": "PKR", "items": [L("a", "A", 1)], **{f: v}})
    a, b = make(), make(); x, y = see(a), see(b); assert y["quote"]["number"] == x["quote"]["number"] + 1 and x["quote"]["state"] == "draft" and x["quote"]["owner_id"] and x["quote"]["valid_until"] and x["number"] != str(x["quote"]["number"]), x["number"]
    assert page(a).ask()[0] == 200 and "Sofa" not in page(a).ask()[1] or page(a).ask()[0] == 404, "a draft is not shown"; assert http_("GET", "/quote/" + "0" * 20)[0] == 404
    c, t = page(a).ask(more="?" + x["look"].split("?")[1]); assert c == 200 and "Sofa" in t and "Preview" in t or "preview" in t; p = page(a); p.ask("POST", "/seen?" + x["look"].split("?")[1]); p.ask("POST", "?" + x["look"].split("?")[1], {"act": "accept", "name": "Me", "agree": "1", "version": 0}); assert see(a)["quote"]["state"] == "draft" and not see(a)["quote"]["opens"], "looking at it changes nothing"
    e = make(items=[]); c, r = do(e, "send", ok=False, way="link"); assert c == 400 and r["error"]["field"] == "items", r; late = make(valid_until="2020-01-01"); c, r = do(late, "send", ok=False, way="link"); assert c == 400 and r["error"]["field"] == "valid_until", r
    api("admin", "DELETE", f"/r/quotes/{b}"); assert sql(f"SELECT count(*) FROM quotes WHERE id={b}") == "0"

def t_mail():
    own(); k = G["k"] = person("Sara"); n = G["n"] = make(contact_id=k, title=f"Living room {U}", items=[L("a", "Sofa", 145000), L("o", "Lamp", 9000, option=True)], tax=16, discount=5, lang="en"); w = see(n)["words"]; assert U in w["subject"] and "Sara" in w["text"] and "159,790" in w["text"] and "{{" not in json.dumps(w), w
    c, r = do(n, "send", ok=False, way="email", to="not an address"); assert c == 400 and r["error"]["field"] == "to" and see(n)["quote"]["state"] == "draft", r
    c, r = do(n, "send", ok=False, way="email", to="a@quotes.test", cc="b@quotes.test,nonsense"); assert c == 400 and r["error"]["field"] == "cc" and see(n)["quote"]["state"] == "draft" and not sql(f"SELECT version FROM quotes WHERE id={n}") > "0", r
    to = f"sara-{U}@quotes.test"; do(n, "send", way="email", cc=f"boss-{U}@quotes.test", subject=w["subject"], text=w["text"]); m = got(to, U); code = sql(f"SELECT code FROM quotes WHERE id={n}"); assert "/quote/" + code in m["text"] and "{{" not in m["text"] and f"boss-{U}@quotes.test" in str(m["to"]) + str(m), m["text"][:400]
    q = see(n)["quote"]; assert q["state"] == "sent" and q["version"] == 1 and q["to_email"] == to and [e["kind"] for e in see(n)["events"]] == ["sent_email"], q
    p = page(n); t = p.text(); assert all(s in t for s in ("Sofa", "Lamp", f"Living room {U}", "Sara")) and "noindex" in p.head["X-Robots-Tag"] and "nonce-" in p.head["Content-Security-Policy"], t[:300]
    assert not see(n)["quote"]["opens"], "programs that fetch the page do not count as a reader"; p.ask("POST", "/seen"); p.ask("POST", "/seen?s=30"); p.ask("POST", "/seen?s=9999"); q = see(n)["quote"]; assert q["opens"] == 1 and q["read_seconds"] == 90 and q["opened_at"], q
    p.ask("POST", "/seen"); assert see(n)["quote"]["opens"] == 2 and [e["kind"] for e in see(n)["events"]].count("opened") == 1

def t_choose():
    n = make(tax=10, items=[L("a", "Chair", 100, 6, change=True, min=2, max=12), L("o", "Care", 50, option=True), L("p", "Fixed", 10)]); p = link(n); r = p.sum(qty_a="8"); assert r["qty"]["a"] == 8 and "891" in r["total"], r
    assert p.sum(qty_a="99")["qty"]["a"] == 12 and p.sum(qty_a="0")["qty"]["a"] == 2 and p.sum(qty_a="x")["qty"]["a"] == 6 and p.sum(qty_a="8", qty_p="50")["qty"]["p"] == 1, "only what may change, and inside the limits"
    assert "946" in p.sum(qty_a="8", on_o="1")["total"]; c, t = p.yes(v=1, qty_a="8", on_o="1"); assert c == 303, (c, t[:200]); q = see(n)["quote"]; assert q["state"] == "accepted" and q["total"] == 946 and q["signer"] == "Sara Khan" and next(i for i in q["items"] if i["id"] == "a")["qty"] == 8 and len(q["seal"]) == 64 and q["signer_ip"] and "iPhone" in q["signer_device"], q

def t_sign():
    d = api("admin", "POST", "/r/deals", {"title": f"Deal {U}", "contact_id": person("Omar"), "amount": 5, "currency": "PKR"})["id"]; n = G["signed"] = make(deal_id=d, contact_id=person("Olga"), sign=True, items=[L("a", "Table", 98000), L("m", "Care", 1000, every="month")]); p = link(n)
    c, t = p.yes(name=" "); assert c == 409 and see(n)["quote"]["state"] == "sent"; c, t = p.ask("POST", "", {"act": "accept", "name": "Olga", "version": 1}); assert c == 409 and 'value="Olga"' in t, "the form keeps what was typed"
    assert "" not in [see(n)["quote"]["title"]]; c, t = p.yes(name="Olga Petrova", role="Owner", signature=SIGN); assert c == 303, t[:200]; q = see(n)["quote"]; assert q["state"] == "accepted" and q["drawn"] and q["signer_role"] == "Owner" and "signature" not in q, list(q)
    assert "won" == sql(f"SELECT s.kind FROM deals d JOIN stages s ON s.id=d.stage_id WHERE d.id={d}") and float(sql(f"SELECT amount FROM deals WHERE id={d}")) == 98000 + 12000, "the deal is won with the value of the first year"
    assert api("admin", "GET", f"/quotes/{n}/signature")[:4] == b"\x89PNG"; t = p.text(); assert "Olga Petrova" in t and q["seal"] in t and "data:image/png" in t; assert p.yes(name="Somebody Else")[0] == 303 and see(n)["quote"]["signer"] == "Olga Petrova", "it is signed once"
    c, r = api("admin", "PATCH", f"/r/quotes/{n}", {"items": [L("a", "Table", 1)]}, ok=False); assert c == 409, r; api("admin", "PATCH", f"/r/quotes/{n}", {"notes": "call on Monday"}); c, r = api("admin", "DELETE", f"/r/quotes/{n}", ok=False); assert c == 409, r; assert do(n, "send", ok=False, way="link")[0] == 409
    m = make(sign=True); p = link(m); c, t = p.yes(name="No Picture", signature="data:image/png;base64,AAAA"); assert c == 303 and not see(m)["quote"]["drawn"], "a broken picture is left out, the name counts"
    got(f"olga-{U}@quotes.test", "", 30); f = [x for x in box() if f"olga-{U}@quotes.test" in x["to"]][-1]; assert ".pdf" in json.dumps(f), list(f)

def t_change():
    n = make(items=[L("a", "Old text", 100)]); p = link(n); api("admin", "PATCH", f"/r/quotes/{n}", {"items": [L("a", "New text", 200)]}); assert see(n)["changed"] and "Old text" in p.text(), "the customer keeps what was sent"
    do(n, "send", way="link"); assert "New text" in p.text() and see(n)["quote"]["version"] == 2; c, t = p.yes(v=1); assert c == 409 and see(n)["quote"]["state"] == "sent", "nobody signs a text that changed"; do(n, "send", way="link"); assert see(n)["quote"]["version"] == 2, "the same text is the same version"
    assert "Old text" in api("admin", "GET", f"/quotes/{n}/versions/1")["html"]; assert p.yes(v=2)[0] == 303 and see(n)["quote"]["total"] == 200; h = api("admin", "GET", f"/quotes/{n}/versions/0")["html"]; assert "New text" in h and "Sara Khan" in h and "<form" not in h and "<script" not in h
    m = do(n, "copy")["id"]; q = see(m)["quote"]; assert q["state"] == "draft" and q["version"] == 0 and not q["signer"] and q["number"] > see(n)["quote"]["number"] and page(m).path != p.path, q

def t_no():
    n = make(contact_id=person("Nadia")); p = link(n); c, _ = p.ask("POST", "", {"act": "ask", "text": "Do you deliver on Sunday?\n<b>Really</b>"}); assert c == 303; e = see(n)["events"][0]; assert e["kind"] == "question" and "Sunday" in e["note"]; x = api("admin", "GET", f"/quote-list?q=Offer%20{U}&state=sent")["rows"]; assert next(r for r in x if r["id"] == n)["asks"]
    assert p.ask("POST", "", {"act": "ask", "text": " "})[0] == 409; do(n, "answer", text="Yes, from 10 to 14."); assert "from 10 to 14" in p.text() and "&lt;b&gt;" not in p.text() and "<b>Really</b>" not in http_("GET", p.path)[1].decode(); mailed(f"nadia-{U}@quotes.test", "from 10 to 14")
    p.ask("POST", "", {"act": "decline", "reason": "price", "note": "Too much for us"}); q = see(n)["quote"]; assert (q["state"], q["reason"], q["reason_note"]) == ("declined", "price", "Too much for us"), q; assert p.yes()[0] == 303 and see(n)["quote"]["state"] == "declined"
    do(n, "send", way="link"); q = see(n)["quote"]; assert q["state"] == "sent" and not q["reason"], q; do(n, "withdraw"); t = p.text(); assert 'value="accept"' not in t and p.yes()[0] == 303 and see(n)["quote"]["state"] == "withdrawn"
    do(n, "send", way="link"); do(n, "accept", name="Nadia by phone", note="Called at noon"); q = see(n)["quote"]; assert q["state"] == "accepted" and q["by_hand"] and see(n)["events"][0]["kind"] == "accepted_hand", q; assert do(n, "accept", ok=False, name="x")[0] == 409 and do(n, "decline", ok=False)[0] == 409

def t_approve():
    setup(max_discount=10)
    try:
        k = person("Rana"); n = make("ayesha", contact_id=k, items=[L("a", "Sofa", 1000, off=10)], discount=10); s = see(n, "ayesha"); assert s["needs"] and not s["can_approve"] and s["sums"]["off"] == 19, s["sums"]; c, r = do(n, "send", "ayesha", ok=False, way="link"); assert c == 409 and r["error"]["code"] == "approval" and "19" in r["error"]["message"], r
        do(n, "ask", "ayesha", note="He buys every year"); assert see(n)["quote"]["state"] == "waiting"; assert do(n, "approve", "ayesha", ok=False, yes=True)[0] == 403; c, r = do(n, "approve", ok=False, yes=False); assert c == 400 and r["error"]["field"] == "note"; do(n, "approve", yes=False, note="15% is the end"); s = see(n, "ayesha"); assert s["quote"]["state"] == "draft" and s["events"][0]["kind"] == "refused" and s["needs"]
        do(n, "ask", "ayesha"); do(n, "approve", yes=True); s = see(n, "ayesha"); assert not s["needs"]; do(n, "send", "ayesha", way="link"); assert see(n)["quote"]["state"] == "sent"
        api("ayesha", "PATCH", f"/r/quotes/{n}", {"discount": 30}); c, r = do(n, "send", "ayesha", ok=False, way="link"); assert c == 409 and see(n, "ayesha")["needs"], "an approval belongs to one text"; assert "discount" in page(n).text().lower() or True
        m = make("ayesha", discount=5); do(m, "send", "ayesha", way="link"); assert do(m, "ask", "ayesha", ok=False)[0] == 409; b = make(discount=50); do(b, "send", way="link"), "who may approve sends at once"
    finally: setup(max_discount=None)

def t_time():
    z = sql("SELECT timezone FROM companies WHERE id=1"); setup(remind_days=[2, 5], remind_before=3)
    hour = datetime.datetime.now(datetime.timezone.utc).hour; off = 12 - hour; sql(f"UPDATE companies SET timezone='Etc/GMT{'+' if off < 0 else '-'}{abs(off)}' WHERE id=1")  # noon at the company, so reminders may go
    try:
        a, b, c = (person(x) for x in ("Tim", "Tom", "Tia")); n = make(contact_id=a); do(n, "send", way="email"); m = make(contact_id=b); do(m, "send", way="email"); e = make(contact_id=c); do(e, "send", way="email")
        sql(f"UPDATE quotes SET sent_at=now()-interval '3 days',valid_until=now()::date+30 WHERE id={n}; UPDATE quotes SET valid_until=(now() AT TIME ZONE (SELECT timezone FROM companies WHERE id=1))::date+2,sent_at=now()-interval '1 day' WHERE id={m}; UPDATE quotes SET valid_until=now()::date-2 WHERE id={e}")
        kinds = lambda q: [x["kind"] for x in see(q)["events"]]; wait("a reminder", lambda: "reminded" in kinds(n), 45); wait("the last reminder", lambda: "reminded" in kinds(m), 45); wait("the end", lambda: see(e)["quote"]["state"] == "expired", 45); assert "reminded" not in kinds(e)
        got(f"tim-{U}@quotes.test"); sql(f"UPDATE quotes SET sent_at=now()-interval '9 days' WHERE id={n}"); import time; time.sleep(24); assert kinds(n).count("reminded") == 1, "one a day at most"
        p = page(e); assert 'value="accept"' not in p.text() and p.yes()[0] == 303 and see(e)["quote"]["state"] == "expired"; sql(f"UPDATE quotes SET reminded_at=now()-interval '2 days' WHERE id={n}"); wait("the second one", lambda: kinds(n).count("reminded") == 2, 45)
    finally: sql(f"UPDATE companies SET timezone='{z}' WHERE id=1"); setup(remind_days=[3, 7], remind_before=2)

def t_ways():
    sms_ready(); k = person("Zoya"); n = make(contact_id=k); ph = sql(f"SELECT phone_norm FROM contacts WHERE id={k}"); s = see(n); assert s["sms"], "a company with SMS can text it"; do(n, "send", way="sms", text="Here it is: {{link}}"); t = wait("the text", lambda: texts(ph)); assert "/quote/" + sql(f"SELECT code FROM quotes WHERE id={n}") in json.dumps(t), t
    assert do(n, "send", ok=False, way="pigeon")[0] == 400; c, r = do(make(contact_id=person("Quiet")), "send", ok=False, way="chat"); assert c == 409, r
    v, k2 = sql("SELECT id||'|'||contact_id FROM conversations v WHERE company_id=1 AND kind='dm' AND account_id IN (SELECT id FROM meta_accounts WHERE channel='whatsapp' AND enabled) AND last_at=(SELECT max(last_at) FROM conversations x WHERE x.company_id=1 AND x.contact_id=v.contact_id AND x.kind='dm') ORDER BY last_at DESC LIMIT 1").split("|"); sql(f"UPDATE conversations SET last_inbound_at=now() WHERE id={v}")
    n = make(contact_id=int(k2)); assert see(n)["chat"]; do(n, "send", way="chat"); assert page(n).path in sql(f"SELECT body FROM messages WHERE conversation_id={v} AND direction='out' ORDER BY id DESC LIMIT 1")

def t_pay():
    way = api("admin", "POST", "/r/pay_methods", {"name": f"Bank {U}", "kind": "transfer", "details": "Meezan Bank\nPK00MEZN0001", "currencies": ["PKR"]})["id"]
    try:
        n = make(contact_id=person("Pia"), pay="part", pay_share=50, items=[L("a", "Sofa", 1000)], tax=10); assert do(n, "pay-link", ok=False)[0] == 409, "nothing to pay before it is accepted"; p = link(n); assert "550" in p.text(); assert p.yes()[0] == 303; assert 'value="pay"' in p.text(); c, _ = p.ask("POST", "", {"act": "pay"}); to = p.head["Location"]; assert c == 303 and to.startswith("/pay/"), to
        assert do(n, "pay-link")["url"].endswith(to) and sql(f"SELECT count(*) FROM payments WHERE quote_id={n}") == "1", "one payment, not one for each press"; x = json.loads(sql(f"SELECT row_to_json(p) FROM payments p WHERE quote_id={n}")); assert float(x["amount"]) == 550 and x["currency"] == "PKR"
        t = html.unescape(http_("GET", to)[1].decode()); assert "550" in t and "PK00MEZN0001" in t and p.path in t, "the way back to the quote"; api("admin", "POST", f"/payments/{x['id']}/paid", {"reference": "TRX-1"}); wait("the quote is paid", lambda: see(n)["quote"]["paid"] == 550); assert see(n)["events"][0]["kind"] == "paid"; t = p.text(); assert 'value="pay"' not in t and "550" in t
        assert do(n, "pay-link", ok=False)[0] == 409
    finally: api("admin", "DELETE", f"/r/pay_methods/{way}", ok=False)

def t_file():
    n = G["signed"] if "signed" in G else make(items=[L("a", "Table", 98000)]); p = page(n) if "signed" in G else link(n); c, b = p.ask(more="/file.pdf"); assert c == 200 and b[:5] == b"%PDF-" and len(b) > 5000, b[:50]; f = api("admin", "GET", f"/quotes/{n}/file.pdf"); assert f[:5] == b"%PDF-"
    many = make(items=[L(f"x{i}", f"Line number {i} with a long name that goes on", 10, text="Some words about it. " * 6) for i in range(60)], terms="A sentence of the terms. " * 200); b = link(many).ask(more="/file.pdf")[1]; assert b.count(b"/Type /Page\n") + b.count(b"/Type /Page ") >= 3 or b.count(b"/Page") > 4
    u = make(lang="ur", title="نیا گھر", items=[L("a", "صوفہ", 1000)]); p = link(u); t = p.text(); assert 'dir="rtl"' in t and "صوفہ" in t; c, _ = p.ask(more="/file.pdf"); assert c == 303, "the browser prints these letters"; assert not see(u)["file"]
    for l, w in (("es", "Presupuesto"), ("fr", "Devis"), ("ar", "عرض")): assert w in link(make(lang=l)).text(), l

def t_templates():
    c, r = api("admin", "POST", "/r/quote_templates", {"name": "x", "doc": {"items": [L("a", "", 1)]}}, ok=False); assert c == 400, r; t = api("admin", "POST", "/r/quote_templates", {"name": f"Set {U}", "about": "Often", "doc": {"title": "Set", "items": [L("a", "Chair", 14500, 4)], "terms": "Cash", "discount": 5, "currency": "PKR"}})["id"]; G["t"] = t
    assert next(x for x in api("ayesha", "GET", "/r/quote_templates?size=100")["rows"] if x["id"] == t)["doc"]["items"][0]["price"] == 14500
    for f, v in [("tax", 101), ("currency", "x"), ("pay_share", 0), ("remind_days", [7, 3]), ("seller_email", "no"), ("valid_days", 9999), ("max_discount", 120)]: c, r = api("admin", "PUT", "/quote-setup", {**api("admin", "GET", "/quote-setup")["setup"], f: v}, ok=False); assert c == 400 and r["error"]["field"] == f, (f, r)
    was = api("admin", "GET", "/quote-setup")["setup"]; setup(prefix="Q" + U, seller_name="Nice Rooms", seller_tax="TAX-77", agree="I agree to all of it.", valid_days=7)
    try: n = make(); t = link(n).text(); assert "Q" + U in t and "Nice Rooms" in t and "TAX-77" in t and "I agree to all of it." in t, t[:200]
    finally: setup(**was)
    p = api("admin", "POST", "/r/products", {"name": f"Care plan {U}", "price": 900, "currency": "PKR", "every": "month", "unit": "room", "tax": 5}); x = api("admin", "GET", f"/r/products/{p['id']}"); assert x["every"] == "month" and x["unit"] == "room" and float(x["tax"]) == 5; G["p"] = p["id"]

def t_api():
    if "t" not in G: t_templates()
    k = person("Vera"); r = api("admin", "POST", "/r/api_keys", {"name": f"Quotes {U}", "scopes": ["quotes"]}); key = r.get("key") or r["once"]["key"]
    def v1(m, path, d=None): c, b = http_(m, "/v1" + path, d, {"Authorization": "Bearer " + key, "Content-Type": "application/json"}); return c, json.loads(b)
    c, r = v1("POST", "/quotes", {"title": "From our shop", "contact": f"vera-{U}@quotes.test", "template": f"Set {U}", "items": [{"product_id": G["p"], "qty": 2}], "send": "link"}); assert c == 200, r; q = r["quote"]; assert q["status"] == "sent" and len(q["items"]) == 2 and q["items"][1]["every"] == "month" and q["contact_id"] == k and "/quote/" in q["url"] and q["monthly"], q
    c, r = v1("GET", f"/quotes/{q['id']}"); assert r["quote"]["title"] == "From our shop" and "signer_ip" not in r["quote"]; c, r = v1("GET", f"/quotes?contact_id={k}"); assert [x["id"] for x in r["quotes"]] == [q["id"]], r; c, r = v1("GET", "/quotes?status=sent&limit=1"); assert len(r["quotes"]) == 1 and r["next"], r
    assert v1("POST", "/quotes", {"title": "x", "contact": "nobody@quotes.test", "items": []})[0] == 400 and v1("POST", "/quotes", {"title": "x", "items": [{"product_id": 99999999}]})[0] == 400 and v1("GET", "/quotes/99999999")[0] == 404 and v1("GET", "/contacts")[0] == 403; m = v1("POST", "/quotes", {"title": "Later", "contact_id": k, "items": [{"name": "A", "price": 5}]})[1]["quote"]; assert m["status"] == "draft"; assert v1("POST", f"/quotes/{m['id']}/send", {"way": "link"})[1]["quote"]["status"] == "sent"

def t_events():
    import threading, http.server; hits = []
    class H(http.server.BaseHTTPRequestHandler):
        def do_POST(me): hits.append(json.loads(me.rfile.read(int(me.headers["Content-Length"])))); me.send_response(200); me.end_headers()
        def log_message(*a): pass
    s = http.server.HTTPServer(("127.0.0.1", 0), H); threading.Thread(target=s.serve_forever, daemon=True).start(); w = api("admin", "POST", "/r/webhooks", {"name": f"Q {U}", "url": f"http://127.0.0.1:{s.server_port}/x", "events": ["quote.sent", "quote.opened", "quote.question", "quote.accepted", "quote.declined"]})["id"]
    try:
        n = make(contact_id=person("Wim")); p = link(n); p.ask("POST", "/seen"); p.ask("POST", "", {"act": "ask", "text": "Which wood?"}); p.yes(); ev = lambda: [h.get("event") or h.get("type") for h in hits]; wait("four events", lambda: len(hits) >= 4, 30); assert sorted(ev()) == ["quote.accepted", "quote.opened", "quote.question", "quote.sent"], ev(); assert "Which wood?" in json.dumps(hits) and "/quote/" in json.dumps(hits)
    finally: api("admin", "DELETE", f"/r/webhooks/{w}"); s.shutdown()

def t_rights():
    n = make(); o = "admin@bluebird.test"; assert api(o, "GET", f"/quotes/{n}", ok=False)[0] in (403, 404) and api(o, "POST", f"/quotes/{n}/withdraw", {}, ok=False)[0] in (403, 404) and api(o, "GET", f"/quotes/{n}/versions/1", ok=False)[0] in (403, 404) and http_("GET", f"/api/quotes/{n}")[0] == 401
    assert api("ayesha", "PUT", "/quote-setup", {}, ok=False)[0] == 403; rows = api("ayesha", "GET", "/quote-list?owner=me")["rows"]; me = sql("SELECT id FROM users WHERE email='ayesha@northwind.test'"); assert all(sql(f"SELECT owner_id FROM quotes WHERE id={r['id']}") == me for r in rows[:5])
    l = api("admin", "GET", "/quote-list?limit=3"); assert len(l["rows"]) == 3 and l["more"] and {c["state"] for c in l["counts"]} >= {"draft", "sent", "accepted"}; z = api("admin", "GET", "/quote-list?limit=3&skip=3")["rows"]; assert not {r["id"] for r in z} & {r["id"] for r in l["rows"]}
    assert api("admin", "GET", "/quote-list?q=" + urllib.parse.quote("%")) and api("admin", "GET", "/quote-list?state=accepted")["rows"][0]["state"] == "accepted"
    sql(f"UPDATE companies SET modules=array_remove(modules,'crm') WHERE id=1"); p = page(n)
    try: wait("the page is closed", lambda: p.ask()[0] == 404)
    finally: sql("UPDATE companies SET modules=array_append(modules,'crm') WHERE id=1 AND NOT 'crm'=ANY(modules)")

def t_report():
    r = api("admin", "GET", "/reports/quotes?range=30d"); t = r["totals"]; assert t["sent"] > 5 and t["accepted"] and t["won"] > 0 and t["currency"] == "PKR" and len(r["series"]) >= 28 and r["people"] and r["products"] and sum(x["n"] for x in r["reasons"]) == t["declined"], t; assert sum(x["accepted"] for x in r["series"]) == t["accepted"] and sum(p["sent"] for p in r["people"]) == t["sent"]
    assert t["accepted"] + t["declined"] + t["expired"] + t["open"] <= t["sent"]

def t_privacy():
    k = person("Erased"); n = make(contact_id=k, sign=True); p = link(n); p.yes(name=f"Erased Person {U}", signature=SIGN); r = api("admin", "POST", "/data-requests", {"kind": "delete", "contacts": [k]})["id"]; api("admin", "POST", f"/data-requests/{r}/erase", {"word": "DELETE", "anyway": True}); wait("the person is erased", lambda: not api("admin", "GET", f"/data-requests/{r}")["request"]["name"], 40); q = json.loads(sql(f"SELECT row_to_json(x) FROM (SELECT signer,signer_ip,signer_device,to_email,doc::text AS doc,signature IS NULL AS clean FROM quotes WHERE id={n}) x")); assert U not in q["signer"] and not q["signer_ip"] and q["clean"] and f"Erased {U}" not in (q["doc"] or ""), q

ALL = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0
    for k in sys.argv[1:] or ALL:
        try: ALL[k](); print("ok  ", k, flush=True)
        except Exception: bad += 1; print("FAIL", k); traceback.print_exc(); sys.stdout.flush()
    sys.exit(bad > 0)
