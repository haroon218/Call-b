#!/usr/bin/env python3
"""Documents: the text and its blanks, own PDFs with places, sending by every way, signing one after the other, the signed file and its proof, codes, refusing, reading time, the link for everybody,
reminders, the end, templates, automations, the API, events, the report, privacy, who may do what. How the pages look and behave in a browser is tested in call-f/tests/papers.cjs. Usage: python3 tests/papers.py [name ...]"""
import base64, hashlib, html, http.client, http.server, io, json, re, sys, threading, traceback, urllib.parse, uuid
import pypdf
from reportlab.pdfgen import canvas
from live import api, http_, sql, wait, tokens, PORT
from mail import got, own
from outreach import sms_ready, texts
from quotes import SIGN, UA, mailed
U = uuid.uuid4().hex[:6]; G = {}
def person(n, **k): return api("admin", "POST", "/r/contacts", {"name": f"{n} {U}", "email": f"{n.lower()}-{U}@papers.test", "phone": "+92300" + str(uuid.uuid4().int)[:7], **k})["id"]
def P(part, **k): return {"part": part, "does": "sign", "way": "link", "name": f"{part} {U}", "email": "", "phone": "", **k}
BODY = "# Agreement\nBetween **{{company}}** and **{{name}}**, on {{today}}.\n\n| What | Price |\n| {{item}} | {{price | or 100}} |\n\n[[text: Customer | Address]]\n[[tick: Customer | I agree?]]\n[[choice: Customer | Day | Monday / Friday]]\n\n[[signature: Customer]] [[date: Customer]]\n\n[[signature: Company]] [[name: Company]]"
def draft(n): return {k: v for k, v in see(n).items() if k in ("title", "about", "does", "lang", "body", "fills", "marks", "contact_id", "deal_id", "owner_id", "in_order", "message", "valid_days", "remind", "proof", "take", "open_ask", "people")}
def put(n, who="admin", ok=True, **k): return api(who, "PUT", f"/papers/{n}", {**draft(n), **k}, ok=ok)
def see(n, who="admin"): return api(who, "GET", f"/papers/{n}")
def make(res="papers", **k):
    a = {"title": f"Agreement {U}", "body": BODY, "fills": {"item": "Oak table", "name": f"Omar {U}"}, "people": [P("Customer"), P("Company")], **k}; made = a.pop("made", "text")
    n = api("admin", "POST", f"/r/{res}", {"title": a["title"], "does": a.get("does", "sign"), "made": made})["id"]; put(n, **a); return n
def do(n, act, /, who="admin", ok=True, **k): return api(who, "POST", f"/papers/{n}/{act}", k, ok=ok)
def refused(field, words, r): c, b = r; e = b["error"]; assert c in (400, 409) and (e.get("field") or "") == field and words in e["message"], (c, b)
def pdf(b): assert b[:5] == b"%PDF-", b[:60]; return pypdf.PdfReader(io.BytesIO(b))
def words(b): return "\n".join(p.extract_text() for p in pdf(b).pages)
def mine(n, i=1): return page(f"/sign/" + sql(f"SELECT code FROM paper_people WHERE paper_id={n} AND n={i}"))
def state(n): return sql(f"SELECT status FROM papers WHERE id={n}")
class page:
    """The page of one person, as their browser asks for it."""
    def __init__(me, path): me.path, me.jar = path, ""
    def ask(me, m="GET", more="", form=None, js=None):
        h = http.client.HTTPConnection("127.0.0.1", PORT, timeout=25); b = json.dumps(js) if js is not None else urllib.parse.urlencode(form) if form is not None else None
        h.request(m, me.path + more, b, {"User-Agent": UA, "Content-Type": "application/json" if js is not None else "application/x-www-form-urlencoded", "Cookie": me.jar}); r = h.getresponse(); d = r.read(); me.head = r.headers
        if r.headers.get("Set-Cookie"): me.jar = r.headers["Set-Cookie"].split(";")[0]
        return r.status, d
    def text(me): c, b = me.ask(); assert c == 200, (c, b[:200]); return html.unescape(b.decode())
    def sign(me, n, i=1, agree=True, **over):
        p = see(n); v = {}
        for m in p["marks"]:
            if m["who"] == i: v[m["id"]] = {"text": "House 14, Gulberg", "check": "yes", "choice": (m.get("options") or [""])[-1]}.get(m["kind"], "")
        c, b = me.ask("POST", "/done", js={"values": {**v, **over.pop("values", {})}, "signature": SIGN, "initials": SIGN, "agree": agree, "hash": p["hash"], **over}); return c, json.loads(b)

def t_text():
    n = make(); d = draft(n); v = api("admin", "POST", f"/papers/{n}/preview", d); t = words(base64.b64decode(v["file"])); assert "Oak table" in t and "100" in t and "Northwind" in t and "{{" not in t.replace("{{name", ""), t
    assert v["open"] == [], v["open"]; kinds = sorted((m["kind"], m["who"]) for m in v["marks"]); assert kinds == [("check", 1), ("choice", 1), ("date", 1), ("name", 2), ("sign", 1), ("sign", 2), ("text", 1)], kinds
    assert all(0 <= m["x"] and m["x"] + m["w"] <= 1.001 and m["y"] + m["h"] <= 1.001 and 1 <= m["page"] <= v["pages"] for m in v["marks"]); assert not next(m for m in v["marks"] if m["kind"] == "check").get("need") and next(m for m in v["marks"] if m["kind"] == "text")["need"]
    v = api("admin", "POST", f"/papers/{n}/preview", {**d, "body": BODY + "\n[[signature: Witness]]", "fills": {}}); assert v["unknown"] == ["Witness"] and "item" in v["open"], (v["unknown"], v["open"])
    v = api("admin", "POST", f"/papers/{n}/preview", {**d, "body": "One\n====\nTwo\n\n" + "A long line of words. " * 900}); assert v["pages"] >= 4, v["pages"]
    c, r = api("admin", "POST", f"/papers/{n}/preview", {**d, "body": "یہ ایک معاہدہ ہے"}, ok=False); assert c == 409 and "word processor" in r["error"]["message"], r
    v = api("admin", "POST", f"/papers/{n}/preview", {**d, "lang": "fr", "body": "Prénom : Zoé, coût 1 200 €, {{today}}"}); assert "Zoé" in words(base64.b64decode(v["file"]))

def t_rules():
    n = make(); refused("title", "title", put(n, ok=False, title=" ")); refused("lang", "languages", put(n, ok=False, lang="ur")); refused("valid_days", "365", put(n, ok=False, valid_days=400)); refused("remind", "30", put(n, ok=False, remind=31)); refused("people", "different roles", put(n, ok=False, people=[P("A"), P("A")]))
    refused("people", "full email", put(n, ok=False, people=[P("A", email="x@")])); refused("people", "gets the document", put(n, ok=False, people=[P("A", way="pigeon")])); assert put(n, ok=False, people=[P("A", contact_id=99999999)])[0] == 400 and put(n, ok=False, contact_id=99999999)[0] == 400
    send = lambda **k: (put(n, **k), do(n, "send", ok=False))[1]; good = [P("Customer"), P("Company")]
    refused("fills", "item", send(fills={}, people=good)); refused("people", "Customer", send(fills={"item": "x", "name": "y"}, people=[P("Company")])); refused("people", "no name", send(people=[P("Customer", name=""), P("Company")])); refused("people", "email address", send(people=[P("Customer", way="email"), P("Company")])); refused("people", "phone number", send(people=[P("Customer", way="sms"), P("Company")])); refused("people", "signs or approves", send(body="Nothing", people=[P("Copy", does="copy", email="a@b.test", way="email")]))
    assert state(n) == "draft" and sql(f"SELECT count(*) FROM paper_log WHERE paper_id={n}") == "0"; assert do(n, "remind", ok=False, n=1)[0] == 409 and mine(n).ask()[0] == 404, "a draft is for nobody"
    u = sql("SELECT id FROM users WHERE email='ayesha@northwind.test'"); put(n, people=[P("Company", name="", user_id=int(u))]); x = see(n)["people"][0]; assert x["name"] == "Ayesha Khan" and x["email"] == "ayesha@northwind.test", x

def t_sign():
    own(); k = G["k"] = person("Sara"); n = G["n"] = make(contact_id=k, in_order=True, message="Read it in peace.", people=[P("Customer", auto="contact", way="email"), P("Company", name="Bilal", email=f"bilal-{U}@papers.test", way="email"), P("Copy", does="copy", email=f"file-{U}@papers.test", way="email")])
    r = do(n, "send"); assert r["status"] == "sent" and not r["problems"] and not r["editable"] and r["hash"] and r["ends_on"], r; m = mailed(f"sara-{U}@papers.test", "/sign/"); assert mine(n).path in m["text"] and "Hello Sara" in m["text"]
    assert [x["status"] for x in r["people"]] == ["sent", "wait", "wait"]; refused("", "out already", put(n, ok=False, title="Other")); refused("", "out already", do(n, "send", ok=False)); a, b = mine(n), mine(n, 2)
    t = a.text(); assert "Read it in peace." in t and f"Agreement {U}" in t; c, f = a.ask("GET", "/file"); assert c == 200 and hashlib.sha256(f).hexdigest() == r["hash"], "the page shows the file that the number belongs to"; assert b.ask("GET", "/file")[0] == 404 and b.sign(n, 2)[0] == 409, "the second person waits"
    a.ask("POST", "/seen", js={"key": "k" * 16, "s": 12, "pages": {"1": 12}, "got": False}); wait("opened", lambda: see(n)["people"][0]["status"] == "seen"); x = see(n); assert x["people"][0]["seconds"] == 12 and x["looks"][0]["pages"] == {"1": 12}, x["looks"]
    assert a.sign(n, agree=False)[0] == 400; c, e = a.sign(n, signature=""); assert c == 400 and e["error"]["field"] == "signature"; ad = next(m["id"] for m in x["marks"] if m["kind"] == "text"); ch = next(m["id"] for m in x["marks"] if m["kind"] == "choice"); c, e = a.sign(n, values={ad: ""}); assert c == 400 and e["error"]["field"] == ad; assert a.sign(n, values={ch: "Sunday"})[0] == 400 and a.sign(n, signature="data:image/png;base64,AAAA")[0] == 400
    c, e = a.sign(n); assert c == 200, e; assert a.sign(n)[0] == 409, "nobody signs twice"; m = mailed(f"bilal-{U}@papers.test", "/sign/"); x = see(n); assert [y["status"] for y in x["people"]] == ["done", "sent", "wait"] and x["people"][0]["drawn"] and {q["text"] for q in x["people"][0]["answers"]} >= {"House 14, Gulberg", "yes", "Friday"}, x["people"][0]
    c, e = b.sign(n, 2); assert c == 200, e; x = wait("the signed file", lambda: (y := see(n))["ready"] and y); assert x["status"] == "done" and x["final_hash"] and x["done_at"]
    f = api("admin", "GET", f"/papers/{n}/file.pdf"); assert hashlib.sha256(f).hexdigest() == x["final_hash"]; t = words(f); assert "House 14, Gulberg" in t and "Friday" in t and x["hash"][:20] in t.replace("\n", "") and f"sara-{U}@papers.test" in t and "127.0.0.1" in t and "Code entered" not in t, t[-900:]
    for w in ("sara", "bilal", "file"): m = got(f"{w}-{U}@papers.test", f"Signed: Agreement {U}"); assert m, w
    assert api("admin", "GET", f"/papers/{n}/people/1/signature")[:4] == b"\x89PNG"; assert a.ask("GET", "/file")[1] == f and mine(n, 3).ask("GET", "/file")[1] == f, "everybody can open the signed file later"
    c, r = api("admin", "DELETE", f"/r/papers/{n}", ok=False); assert c == 409 and "agreement" in r["error"]["message"]; refused("", "changed", do(n, "cancel", ok=False)); G["pdf"] = f

def t_check():
    if "pdf" not in G: t_sign()
    def ask(b): B = "x" + U; d = (f'--{B}\r\nContent-Disposition: form-data; name="file"; filename="a.pdf"\r\nContent-Type: application/pdf\r\n\r\n').encode() + b + f"\r\n--{B}--\r\n".encode(); return html.unescape(http_("POST", "/sign/check", d, {"Content-Type": "multipart/form-data; boundary=" + B})[1].decode())
    empty = html.unescape(http_("GET", "/sign/check")[1].decode()); yes, no = ask(G["pdf"]), ask(G["pdf"][:-3] + b"\n%x"); assert yes != no and f"Agreement {U}" in yes and f"Agreement {U}" not in no and f"sara-{U}" not in yes and empty, "the check tells the title, and no address"

def t_ways():
    sms_ready(); k = person("Zoya"); ph = sql(f"SELECT phone_norm FROM contacts WHERE id={k}"); n = make(contact_id=k, people=[P("Customer", auto="contact", way="sms"), P("Company")]); do(n, "send"); wait("the text", lambda: mine(n).path in json.dumps(texts(ph)))
    v, k2 = sql("SELECT id||'|'||contact_id FROM conversations v WHERE company_id=1 AND kind='dm' AND account_id IN (SELECT id FROM meta_accounts WHERE channel='whatsapp' AND enabled) AND last_at=(SELECT max(last_at) FROM conversations x WHERE x.company_id=1 AND x.contact_id=v.contact_id AND x.kind='dm') ORDER BY last_at DESC LIMIT 1").split("|"); sql(f"UPDATE conversations SET last_inbound_at=now() WHERE id={v}")
    n = make(contact_id=int(k2), people=[P("Customer", auto="contact", way="chat"), P("Company")]); r = do(n, "send"); assert not r["problems"], r["problems"]; assert mine(n).path in sql(f"SELECT body FROM messages WHERE conversation_id={v} AND direction='out' ORDER BY id DESC LIMIT 1")
    n = make(contact_id=person("Quiet"), people=[P("Customer", auto="contact", way="chat"), P("Company")]); r = do(n, "send"); assert r["problems"] and state(n) == "sent", "the document is out, and we say who got nothing"

def t_code():
    own(); k = person("Tara", phone=""); n = make(contact_id=k, proof=True, people=[P("Customer", auto="contact", way="email"), P("Company")]); do(n, "send"); a = mine(n); t = a.text(); assert "/code" in t and "@papers.test" in t and f"tara-{U}@" not in t; assert a.ask("GET", "/file")[0] == 404 and a.sign(n)[0] == 403 and a.ask("POST", "/decline", js={"reason": "x"})[0] == 403
    a.ask("POST", "/seen", js={"key": "z" * 16, "s": 5, "pages": {}}); assert sql(f"SELECT count(*) FROM paper_looks WHERE paper_id={n}") == "0"; assert a.ask("POST", "/code", form={})[0] == 303; m = wait("the code", lambda: next((x for x in [mailed(f"tara-{U}@papers.test", "code")] if re.search(r"\b\d{6}\b", x["text"])), None)); pin = re.search(r"\b(\d{6})\b", m["text"]).group(1)
    assert a.ask("POST", "/open", form={"code": "000000" if pin != "000000" else "111111"})[0] == 409 and not a.jar; c, _ = a.ask("POST", "/open", form={"code": pin}); assert c == 303 and a.jar.startswith("sy_doc_"); assert a.ask("GET", "/file")[0] == 200; assert mine(n).ask("GET", "/file")[0] == 404, "another browser needs its own code"
    b = mine(n); assert b.ask("POST", "/open", form={"code": pin})[0] == 409 and not b.jar, "a code works once"; c, e = a.sign(n); assert c == 200, e; assert "proved" in [l["kind"] for l in see(n)["log"]]
    n = make(contact_id=k, proof=True, people=[P("Customer", auto="contact", way="email"), P("Company")]); do(n, "send"); a = mine(n); c, b = a.ask("POST", "/code", form={}); assert c == 303, (c, b[:300]); [a.ask("POST", "/open", form={"code": f"{i:06d}"}) for i in range(8)]; assert int(sql(f"SELECT pin_tries FROM paper_people WHERE paper_id={n} AND n=1")) == 6, "after six wrong codes nobody can guess on"

def t_decline():
    n = make(); do(n, "send"); a, b = mine(n), mine(n, 2); c, _ = a.ask("POST", "/decline", js={"reason": "Too expensive for us"}); assert c in (200, 204), c; x = see(n); assert x["status"] == "declined" and x["people"][0]["reason"] == "Too expensive for us" and any(l["note"] == "Too expensive for us" for l in x["log"]); assert b.sign(n, 2)[0] == 409, "nobody signs a refused document"
    m = do(n, "cancel", ok=False); assert m[0] == 409; n2 = api("admin", "POST", "/paper-new", {"from": n, "title": f"Second try {U}"})["id"]; y = see(n2); assert y["status"] == "draft" and y["body"] == BODY and y["fills"]["item"] == "Oak table" and [p["part"] for p in y["people"]] == ["Customer", "Company"], y

def t_upload():
    def pages(k=2, size=(595, 842), **kw):
        f = io.BytesIO(); c = canvas.Canvas(f, pagesize=size, **kw)
        for i in range(k): c.drawString(72, 700, f"Contract page {i + 1}"); c.showPage()
        c.save(); return f.getvalue()
    def up(n, b, ok=True):
        api("admin", "GET", "/me"); B = "b" + U; d = (f'--{B}\r\nContent-Disposition: form-data; name="file"; filename="deal.pdf"\r\nContent-Type: application/pdf\r\n\r\n').encode() + b + f"\r\n--{B}--\r\n".encode(); c, r = http_("POST", f"/api/papers/{n}/upload", d, {"Authorization": "Bearer " + tokens["admin"][0], "Content-Type": "multipart/form-data; boundary=" + B}); r = json.loads(r); assert not ok or c == 200, r; return c, r
    n = api("admin", "POST", "/r/papers", {"title": f"Upload {U}", "does": "sign", "made": "file"})["id"]
    c, r = up(n, b"hello", ok=False); assert c == 400 and "PDF" in r["error"]["message"]; from reportlab.lib import pdfencrypt; c, r = up(n, pages(encrypt=pdfencrypt.StandardEncryption("secret", canPrint=0)), ok=False); assert c == 400 and "password" in r["error"]["message"], r
    _, r = up(n, pages()); assert r["pages"] == 2 and r["file_name"] == "deal.pdf"; M = lambda i, p, kind, who, **k: {"id": i, "page": p, "kind": kind, "who": who, "x": .1, "y": .5, "w": .3, "h": .05, "label": "", "need": True, "options": [], **k}
    refused("marks", "not on the page", put(n, ok=False, people=[P("Customer")], marks=[M("a", 9, "sign", 1)])); refused("marks", "two answers", put(n, ok=False, people=[P("Customer")], marks=[M("a", 1, "choice", 1, options=["x"])])); refused("marks", "nobody", put(n, ok=False, people=[P("Customer")], marks=[M("a", 1, "sign", 4)]))
    put(n, people=[P("Customer")], marks=[M("a", 2, "sign", 0)]); refused("marks", "nobody yet", do(n, "send", ok=False)); put(n, people=[P("Customer")], marks=[M("a", 2, "sign", 1), M("b", 1, "text", 1, y=.2, h=.03, label="City"), M("c", 1, "initials", 1, y=.8, w=.1)]); do(n, "send"); a = mine(n); c, e = a.sign(n); assert c == 200, e
    x = wait("the signed file", lambda: (y := see(n))["ready"] and y); f = api("admin", "GET", f"/papers/{n}/file.pdf"); t = words(f); assert "Contract page 2" in t and "House 14, Gulberg" in t and len(pdf(f).pages) == 3, t; assert any(im for p in pdf(f).pages[:2] for im in p.images), "the drawn signature is on the page"
    n = api("admin", "POST", "/r/papers", {"title": f"Slides {U}", "does": "read", "made": "file"})["id"]; up(n, pages(3, (960, 540))); put(n, people=[P("Reader", does="read")]); do(n, "send"); assert mine(n).ask("GET", "/file")[0] == 200

def t_read():
    k = person("Reader"); n = make(does="read", body="# Care guide\nWipe it dry.", fills={}, contact_id=k, take=False, people=[P("", auto="contact", does="read")]); do(n, "send"); a = mine(n); a.text(); K = uuid.uuid4().hex[:16]
    for s, pg in ((10, {"1": 10}), (15, {"1": 15})): a.ask("POST", "/seen", js={"key": K, "s": s, "pages": pg, "got": False})
    x = wait("the time", lambda: (y := see(n))["people"][0]["seconds"] == 25 and y); assert len(x["looks"]) == 1 and x["people"][0]["opens"] == 1; a.ask("POST", "/seen", js={"key": uuid.uuid4().hex[:16], "s": 99999999, "pages": {"1": 99999999, "77": 5}}); x = see(n); assert x["people"][0]["opens"] == 2 and x["people"][0]["seconds"] < 90000, "nobody reads for a year"
    a.ask("GET", "/file?save=1"); assert "attachment" not in a.head["Content-Disposition"], "readers may not take it"; assert a.ask("POST", "/done", js={"agree": True, "signature": SIGN})[0] in (400, 409)
    r = do(n, "add", name=f"Late {U}", email=f"late-{U}@papers.test", way="link"); assert len(r["people"]) == 2; r = do(n, "open", on=True); url = r["open_url"]; o = page(urllib.parse.urlparse(url).path); t = o.text(); assert "/who" in t and o.ask("GET", "/file")[0] == 404
    assert o.ask("POST", "/who", form={"name": "X", "email": "no"})[0] == 409; c, _ = o.ask("POST", "/who", form={"name": f"New Reader {U}", "email": f"new-{U}@papers.test"}); assert c == 303 and o.head["Location"].startswith("/sign/"); assert sql(f"SELECT source FROM contacts WHERE email='new-{U}@papers.test'") == "document"; assert page(o.head["Location"]).ask("GET", "/file")[0] == 200
    sql(f"UPDATE papers SET open_ask=false WHERE id={n}"); assert o.ask("GET", "/file")[0] == 200; o.ask("POST", "/seen", js={"key": uuid.uuid4().hex[:16], "s": 7, "pages": {"1": 7}}); assert any(not l["who"] for l in see(n)["looks"]); do(n, "open", on=False); assert o.ask()[0] == 404; do(n, "cancel"); assert a.ask("GET", "/file")[0] == 404 and "/file" not in a.text()

def t_change():
    n = make(); do(n, "send"); old = mine(n); r = do(n, "person", n=1, name=f"Somebody Else {U}", email="", phone="", way="link"); assert old.ask()[0] == 404 and mine(n).ask()[0] == 200 and r["people"][0]["name"] == f"Somebody Else {U}"; assert do(n, "link", n=1)["url"].endswith(mine(n).path)
    assert mine(n).sign(n)[0] == 200; assert do(n, "person", ok=False, n=1, name="Again", way="link")[0] == 409; sql(f"UPDATE papers SET ends_on=current_date-2 WHERE id={n}"); wait("it runs out", lambda: state(n) == "expired", 45); assert mine(n, 2).sign(n, 2)[0] == 409; refused("days", "365", do(n, "extend", ok=False, days=900)); r = do(n, "extend", days=5); assert r["status"] == "sent" and r["people"][0]["status"] == "done"; assert mine(n, 2).sign(n, 2)[0] == 200; wait("done", lambda: see(n)["ready"])
    own(); k = person("Gone"); n = make(contact_id=k, people=[P("Customer", auto="contact", way="email"), P("Company")]); do(n, "send"); r = do(n, "cancel", note="A mistake", tell=True); assert r["status"] == "cancelled"; got(f"gone-{U}@papers.test", "Withdrawn"); assert mine(n).sign(n)[0] == 409

def t_remind():
    own(); k = person("Slow"); n = make(contact_id=k, remind=2, people=[P("Customer", auto="contact", way="email"), P("Company", way="email", email=f"boss-{U}@papers.test")]); do(n, "send"); z = sql("SELECT timezone FROM companies WHERE id=1"); hour = int(sql("SELECT extract(hour FROM now() AT TIME ZONE 'UTC')")); day = lambda h: f"Etc/GMT{'-' if h >= 0 else '+'}{abs(h)}"
    try:
        sql(f"UPDATE companies SET timezone='{day(3 - hour if 3 - hour > -12 else 27 - hour)}' WHERE id=1"); sql(f"UPDATE paper_people SET sent_at=now()-interval '3 days' WHERE paper_id={n} AND n=1"); import time; time.sleep(22); assert sql(f"SELECT reminded FROM paper_people WHERE paper_id={n} AND n=1") == "0", "nobody gets a reminder at night"
        sql(f"UPDATE companies SET timezone='{day(12 - hour)}' WHERE id=1"); m = got(f"slow-{U}@papers.test", "Reminder", 45); assert mine(n).path in m["text"]; assert sql(f"SELECT string_agg(reminded::text,',' ORDER BY n) FROM paper_people WHERE paper_id={n}") == "1,0"
    finally: sql(f"UPDATE companies SET timezone='{z}' WHERE id=1")
    do(n, "remind", n=2); got(f"boss-{U}@papers.test", "Reminder")

def t_templates():
    own(); t = G["t"] = make("paper_templates", title=f"Order {U}", people=[P("Customer", name="", auto="contact", way="email"), P("Company", name="", auto="owner")], fills={}); c, r = do(t, "send", ok=False); assert c == 409 and "template" in r["error"]["message"]
    k = person("Uma"); n = api("admin", "POST", "/paper-new", {"from": t, "contact_id": k})["id"]; x = see(n); assert x["title"] == f"Order {U}" and x["contact_id"] == k and x["from_id"] == t and "item" not in x["fills"]; put(n, fills={"item": "Lamp"}); r = do(n, "send"); assert r["people"][0]["name"] == f"Uma {U}" and r["people"][1]["name"] == "Sana Malik" or r["people"][1]["name"], r["people"]; mailed(f"uma-{U}@papers.test", "/sign/")
    back = api("admin", "POST", "/paper-new", {"from": n, "template": True, "title": f"From a document {U}"})["id"]; b = see(back); assert b["template"] and b["contact_id"] is None and b["people"][0]["name"] == "", b["people"]; api("admin", "DELETE", f"/r/paper_templates/{back}"); assert see(n)["status"] == "sent"

def t_auto():
    if "t" not in G: t_templates()
    t2 = make("paper_templates", title=f"Welcome {U}", does="read", body="# Welcome\nHello {{first_name}}.", fills={}, people=[P("", name="", auto="contact", does="read", way="email")]); tag = f"doc{U}"; A = lambda **k: api("admin", "POST", "/r/automations", {"name": f"Doc {U}", "event": "contact.created", "conditions": [{"field": "name", "op": "contains", "value": tag}], "actions": [{"type": "send_document", **k}]}, ok=False)
    c, r = A(paper_id=0); assert c == 400, r; c, r = A(paper_id=t2, way="email", text=f"For {{{{name}}}} {U}"); assert c == 200, r; a = r["id"]
    try:
        k = person("Vera", name=f"Vera {tag}", email=f"vera-{tag}@papers.test".lower()); n = wait("the document", lambda: sql(f"SELECT id FROM papers WHERE contact_id={k} AND status='sent'"), 30); assert see(n)["title"] == f"For Vera {tag} {U}", see(n)["title"]; m = mailed(f"vera-{tag}@papers.test".lower(), "/sign/"); assert mine(n).path in m["text"]
    finally: api("admin", "DELETE", f"/r/automations/{a}")
    k = person("Wera"); s = {"name": f"Series {U}", "start_on": "hand", "enabled": True, "from_hour": 0, "to_hour": 24, "steps": [{"wait": 0, "unit": "minutes", "only": "", "type": "send_document", "paper_id": 0, "way": "email"}]}; c, r = api("admin", "POST", "/r/sequences", s, ok=False); assert c == 400 and "document template" in r["error"]["message"], r
    s["steps"][0]["paper_id"] = t2; q = api("admin", "POST", "/r/sequences", s)["id"]; api("admin", "POST", f"/sequences/{q}/people", {"contact_ids": [k]}); wait("the series sends it", lambda: sql(f"SELECT id FROM papers WHERE contact_id={k} AND status='sent'"), 60); api("admin", "DELETE", f"/r/sequences/{q}")

def t_api():
    if "t" not in G: t_templates()
    k = person("Xena"); r = api("admin", "POST", "/r/api_keys", {"name": f"Docs {U}", "scopes": ["documents"]}); key = r.get("key") or r["once"]["key"]
    def raw(m, p, d=None): return http_(m, "/v1" + p, d, {"Authorization": "Bearer " + key, "Content-Type": "application/json"})
    def v1(m, p, d=None): c, b = raw(m, p, d); return c, json.loads(b)
    c, r = v1("GET", "/document-templates"); t = next(x for x in r["templates"] if x["id"] == G["t"]); assert "item" in t["blanks"] and "name" not in t["blanks"], t; before = sql(f"SELECT count(*) FROM papers WHERE contact_id={k}")
    c, r = v1("POST", "/documents", {"template": f"order {U}", "contact": f"xena-{U}@papers.test", "way": "link"}); assert c == 400 and "item" in r["error"]["message"] and sql(f"SELECT count(*) FROM papers WHERE contact_id={k}") == before, r
    c, r = v1("POST", "/documents", {"template": G["t"], "contact": f"xena-{U}@papers.test", "values": {"item": "Desk"}, "way": "link"}); assert c == 200, r; d = r["document"]; assert d["status"] == "sent" and d["contact_id"] == k and r["links"][0]["url"].endswith(mine(d["id"]).path), r
    assert mine(d["id"]).sign(d["id"])[0] == 200; c, r = v1("GET", f"/documents/{d['id']}"); assert r["document"]["people"][0]["values"].get("Address") == "House 14, Gulberg" and "ip" not in r["document"]["people"][0] and "code" not in r["document"]["people"][0], r; assert raw("GET", f"/documents/{d['id']}/file")[1][:5] == b"%PDF-"
    c, r = v1("GET", f"/documents?contact_id={k}"); assert [x["id"] for x in r["documents"]] == [d["id"]]; assert v1("POST", f"/documents/{d['id']}/cancel")[1]["document"]["status"] == "cancelled" and v1("POST", f"/documents/{d['id']}/cancel")[0] == 409 and v1("GET", "/documents/99999999")[0] == 404 and v1("GET", "/contacts")[0] == 403
    o = json.loads(http_("GET", "/v1/openapi.json")[1]); assert {"/documents", "/documents/{id}", "/document-templates", "/documents/{id}/file", "/documents/{id}/cancel"} <= {p.removeprefix("/v1") for p in o["paths"]}, "the guide knows every address"

def t_events():
    hits = []
    class H(http.server.BaseHTTPRequestHandler):
        def do_POST(me): hits.append(json.loads(me.rfile.read(int(me.headers["Content-Length"])))); me.send_response(200); me.end_headers()
        def log_message(*a): pass
    E = ["document.sent", "document.opened", "document.signed", "document.done", "document.declined"]; s = http.server.HTTPServer(("127.0.0.1", 0), H); threading.Thread(target=s.serve_forever, daemon=True).start(); w = api("admin", "POST", "/r/webhooks", {"name": f"D {U}", "url": f"http://127.0.0.1:{s.server_port}/x", "events": E})["id"]
    try:
        n = make(people=[P("Customer"), P("Company")], contact_id=person("Yara")); do(n, "send"); a = mine(n); a.ask("POST", "/seen", js={"key": "e" * 16, "s": 1, "pages": {}}); a.sign(n); mine(n, 2).sign(n, 2); ev = lambda: [h.get("event") or h.get("type") for h in hits if (h.get("data") or h).get("document_id") == n]; wait("five events", lambda: sorted(ev()) == sorted(["document.sent", "document.opened", "document.signed", "document.signed", "document.done"]), 40)
    finally: api("admin", "DELETE", f"/r/webhooks/{w}"); s.shutdown()

def t_rights():
    n = make(); do(n, "send"); o = "admin@bluebird.test"
    for m, p in (("GET", f"/papers/{n}"), ("POST", f"/papers/{n}/cancel"), ("GET", f"/papers/{n}/file.pdf"), ("GET", f"/papers/{n}/people/1/signature"), ("POST", f"/papers/{n}/link")): c, _ = api(o, m, p, {} if m == "POST" else None, ok=False); assert c in (403, 404), (p, c)
    l = api("admin", "GET", "/paper-list?limit=3"); assert len(l["rows"]) == 3 and l["more"]; z = api("admin", "GET", "/paper-list?limit=3&skip=3")["rows"]; assert not {r["id"] for r in z} & {r["id"] for r in l["rows"]}; assert all(r["owner"] for r in api("ayesha", "GET", "/paper-list?owner=me")["rows"]); assert [r["id"] for r in api("admin", "GET", f"/paper-list?q={U}&state=sent")["rows"]].count(n) == 1; api("admin", "GET", "/paper-list?q=" + urllib.parse.quote("%'"))
    u = int(sql("SELECT id FROM users WHERE email='ayesha@northwind.test'")); n = make(people=[P("Customer"), P("Company", name="", user_id=u, way="email")]); do(n, "send"); assert do(n, "link", ok=False, n=2)[0] in (403, 409), "nobody gets the link of a colleague"; mine2 = next(x for x in see(n, "ayesha")["people"] if x["n"] == 2); assert mine2["mine"] and mine2["turn"], mine2; assert do(n, "link", who="ayesha", n=2)["url"].endswith(mine(n, 2).path)
    sql("UPDATE companies SET modules=array_remove(modules,'crm') WHERE id=1"); p = mine(n)
    try: wait("the page is closed", lambda: p.ask()[0] == 404)
    finally: sql("UPDATE companies SET modules=array_append(modules,'crm') WHERE id=1 AND NOT 'crm'=ANY(modules)")

def t_bin():
    n = make(title=f"Thrown away {U}"); do(n, "send"); api("admin", "DELETE", f"/r/papers/{n}"); assert mine is not None and sql(f"SELECT count(*) FROM papers WHERE id={n}") == "0"; b = next(x for x in api("admin", "GET", "/bin?q=" + urllib.parse.quote(f"Thrown away {U}"))["rows"]); api("admin", "POST", "/bin/restore", {"ids": [b["id"]]}); assert state(n) == "sent" and mine(n).ask("GET", "/file")[0] == 200 and sql(f"SELECT count(*) FROM paper_people WHERE paper_id={n}") == "2"

def t_report():
    r = api("admin", "GET", "/reports/documents?range=30d"); t = r["totals"]; assert t["sent"] > 5 and t["done"] and t["declined"] and len(r["series"]) >= 28 and r["people"] and r["templates"] and r["reasons"] and r["reading"], r; assert t["done"] + t["declined"] + t["expired"] + t["waiting"] <= t["sent"]

def t_portal():
    n = make(contact_id=(k := person("Portal")), people=[P("Customer", auto="contact"), P("Company")]); do(n, "send"); assert "papers" in sql("SELECT array_to_string(parts,',') FROM portal_setup WHERE company_id=1"); G["portal"] = (k, n)

def t_privacy():
    k, o = person("Erased"), person("Other"); a = make(contact_id=k, people=[P("Customer", auto="contact")], body="Hello {{name}}\n[[signature: Customer]]", fills={}); do(a, "send"); b = make(contact_id=o, people=[P("Customer", auto="contact"), P("Company", contact_id=k, name=f"Erased {U}", email=f"erased-{U}@papers.test")]); do(b, "send"); mine(b, 2).sign(b, 2); mine(a).sign(a); wait("signed", lambda: see(a)["ready"]); d = make(contact_id=k, people=[P("Customer", auto="contact"), P("Company")]); do(d, "send")
    r = api("admin", "POST", "/data-requests", {"kind": "copy", "contacts": [k]})["id"]; x = api("admin", "GET", f"/data-requests/{r}"); t = json.dumps(x); assert '"papers"' in t and '"papers_open"' in t and '"paper_people"' in t, t[:1500]
    v = api("admin", "GET", "/privacy-setup"); v = v.get("setup", v); was = v["money_years"]; api("admin", "PUT", "/privacy-setup", {**v, "money_years": 7}); r = api("admin", "POST", "/data-requests", {"kind": "delete", "contacts": [k]})["id"]; api("admin", "POST", f"/data-requests/{r}/erase", {"word": "DELETE", "anyway": True}); wait("the person is erased", lambda: not api("admin", "GET", f"/data-requests/{r}")["request"]["name"], 40); api("admin", "PUT", "/privacy-setup", {**v, "money_years": was})
    assert state(a) == "done" and sql(f"SELECT count(*) FROM erased_later WHERE part='papers' AND row_id={a}") == "1", "a signed agreement stays for some years"; assert not state(d), "what nobody signed is gone"; q = json.loads(sql(f"SELECT row_to_json(x) FROM (SELECT name,email,ip,device,answers,signature IS NULL AS clean FROM paper_people WHERE paper_id={b} AND n=2) x")); assert U not in q["name"] and not q["email"] and not q["ip"] and q["clean"] and q["answers"] == {}, q; assert see(b)["people"][0]["name"] == f"Other {U}"

ALL = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0
    for k in sys.argv[1:] or ALL:
        try: ALL[k](); print("ok  ", k, flush=True)
        except Exception: bad += 1; print("FAIL", k); traceback.print_exc(); sys.stdout.flush()
    sys.exit(bad > 0)
