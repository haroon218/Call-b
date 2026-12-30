#!/usr/bin/env python3
"""Customer accounts: signing in with a code or a link, what somebody sees and what never, colleagues of one company, files both ways, changing the own address, blocking, SMS, links for shops, rights, joining contacts, deleting a person.
Needs mailmock, smsmock. How the pages look is tested in call-f/tests/account.cjs. Usage: python3 tests/account.py [name ...]"""
import html, http.client, json, random, re, sys, threading, time, traceback, urllib.parse, uuid
from live import api, http_, sql, wait, PORT
import mail
from mail import SRV, box
from points import Own
from outreach import RECIPE as SMS, sms as smsmock
G = {}; UA = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Safari/604.1"
SET = dict(enabled=True, title="", intro="", home_url="", ways=["email"], parts=["tickets", "quotes", "invoices", "orders", "meetings", "files", "rewards", "choices"], new_ok=False, edit_me=True, files_in=True, days=30)

class Web:
    """A browser of one customer: it keeps cookies and follows nothing by itself."""
    def __init__(s, c): s.c, s.jar, s.at = c, {}, f"127.0.{random.randint(1, 250)}.{random.randint(2, 250)}" # everybody comes from another address
    def go(s, m, path, form=None, files=None):
        h = http.client.HTTPConnection("127.0.0.1", PORT, timeout=20, source_address=(s.at, 0)); head = {"User-Agent": UA}; b = None
        if s.jar: head["Cookie"] = "; ".join(f"{k}={v}" for k, v in s.jar.items())
        if files:
            x = uuid.uuid4().hex; head["Content-Type"] = "multipart/form-data; boundary=" + x; b = b"".join(f'--{x}\r\nContent-Disposition: form-data; name="file"; filename="{n}"\r\nContent-Type: {t}\r\n\r\n'.encode() + d + b"\r\n" for n, t, d in files) + f"--{x}--\r\n".encode()
        elif form is not None: head["Content-Type"] = "application/x-www-form-urlencoded"; b = urllib.parse.urlencode(form)
        h.request(m, path, b, head); r = h.getresponse(); d = r.read(); s.head = r.headers; s.to = r.headers.get("Location", "")
        for k in r.headers.get_all("Set-Cookie") or []:
            n, v = k.split(";")[0].split("=", 1); s.set = k
            if "Max-Age=0" in k or not v: s.jar.pop(n, None)
            else: s.jar[n] = v
        return r.status, d if "html" not in r.headers.get("Content-Type", "") else html.unescape(d.decode())
    def my(s, page="", form=None, **k): return s.go("POST" if form is not None or k else "GET", f"/my/{s.c.code}" + (f"/{page}" if page else ""), form, **k)
    def ask(s, address, **k): c, t = s.my(form={"address": address, **k}); s.key = (re.search(r'name="key" value="([^"]+)"', t) or [0, ""])[1]; return c, t
    def code(s, code, **k): return s.my(form={"act": "code", "key": s.key, "code": code, **k})
    def login(s, address, **k): n = len(mails(address)); assert s.ask(address)[0] == 200; c, t = s.code(newest(address, n), **k); assert c == 303 and s.to.startswith(f"/my/{s.c.code}"), (c, t[-900:]); return s
def mails(to): return [m for m in box() if to in m["to"] and re.match(r"\d{6} ", m["head"]["Subject"])]
def newest(to, n=0): return re.search(r"Your code is (\d{6})", wait("the code for " + to, lambda: (mails(to)[n:] or [None])[-1], 25)["text"]).group(1)
def rows(t): return re.findall(r'<div class="r"><div class="t"><b>(.*?)</b>', t)
def company():
    if "c" in G: return G["c"]
    mail.clean(); c = Own("crm"); c.do("POST", "/r/mail_accounts", {"name": "Ours", "from_email": f"team@{c.me.split('@')[1]}", **SRV}); c.code = "acct-" + uuid.uuid4().hex[:8]
    put(c); G["org"] = c.do("POST", "/r/organizations", {"name": "Pearl Hotels"})["id"]; G["c"] = c; G["sara"], G["omar"], G["eve"] = who(c, "Sara", organization="Pearl Hotels"), who(c, "Omar", organization="Pearl Hotels"), who(c, "Eve"); return c
def put(c, ok=True, **k): return c.do("PUT", "/customer-accounts/setup", {**SET, "code": c.code, **k}, ok=ok)
def who(c, n, **k): e = f"{n.lower()}-{uuid.uuid4().hex[:6]}@acct.test"; i = c.one(n, email=e.capitalize(), **k); G["mail", i] = e; return i
def L(name, price): return {"id": uuid.uuid4().hex[:8], "name": name, "qty": 1, "price": price}
def fill(c, k, word):
    """Something of everything for one customer, and a draft that nobody may see."""
    t = c.do("POST", "/r/tickets", {"subject": word + " ticket", "contact_id": k, "status": "open"})["id"]; sql(f"INSERT INTO ticket_items(company_id,ticket_id,kind,body,who) VALUES({c.id},{t},'out','We look at it','Team')")
    c.do("POST", "/r/tickets", {"subject": word + " internal", "contact_id": k})
    q = c.do("POST", "/r/quotes", {"title": word + " quote", "contact_id": k, "currency": "PKR", "tax": 0, "pay": "no", "items": [L("Sofa", 1000)]})["id"]; c.do("POST", f"/quotes/{q}/send", {"way": "link"}); c.do("POST", "/r/quotes", {"title": word + " draftquote", "contact_id": k, "items": [L("Sofa", 1)]})
    b = c.do("POST", "/r/bills", {"title": word + " invoice", "contact_id": k, "currency": "PKR", "tax": 0, "items": [L("Table", 2500)]})["id"]; c.do("POST", f"/bills/{b}/send", {"way": "link"}); c.do("POST", "/r/bills", {"title": word + " draftbill", "contact_id": k, "items": [L("Table", 1)]})
    return t, q, b
def upload(c, res, n, name, data=b"%PDF-1.4 hello"):
    x = uuid.uuid4().hex; from live import tokens
    c.do("GET", "/me"); s, b = http_("POST", f"/api/files/of/{res}/{n}", f'--{x}\r\nContent-Disposition: form-data; name="file"; filename="{name}"\r\nContent-Type: application/pdf\r\n\r\n'.encode() + data + f"\r\n--{x}--\r\n".encode(), {"Authorization": "Bearer " + tokens[c.me][0], "Content-Type": "multipart/form-data; boundary=" + x}); assert s == 200, b; return json.loads(b)["ids"][0]

def t_signin():
    """A code by email, once, for the right browser. Nobody learns who is a customer, and guessing ends after five tries."""
    c = company(); w = Web(c); e = G["mail", G["sara"]]; s, t = w.my(); assert s == 200 and "Send me a code" in t and "noindex" in t and "frame-ancestors 'none'" in w.head["Content-Security-Policy"]
    assert w.my("invoices")[0] == 303 and w.to.endswith("?next=invoices") and "invoices" in w.go("GET", w.to)[1]; assert w.ask("not an address")[0] == 400
    s, known = w.ask(e.upper()); k1 = w.key; one = newest(e); s2, stranger = Web(c).ask("nobody@acct.test"); assert s == s2 == 200 and re.sub(r'value="[^"]*"', "", known).replace(e.upper(), "x") == re.sub(r'value="[^"]*"', "", stranger).replace("nobody@acct.test", "x"), "both see the same page"; time.sleep(1.5); assert not mails("nobody@acct.test")
    assert w.code("000000" if one != "000000" else "111111")[0] == 400 and "not the code" in w.code("12")[1]; n = len(mails(e)); w.ask(e); two = newest(e, n); w2 = w.key; w.key = k1; assert w.code(one)[0] == 400, "only the newest code counts"; w.key = w2
    s, t = w.code(two[:3] + " " + two[3:], next="invoices"); assert s == 303 and w.to == f"/my/{c.code}/invoices", (s, w.to); assert "HttpOnly" in w.set and "SameSite=Lax" in w.set; assert w.go("GET", w.to)[0] == 200; x = Web(c); x.key = w2; assert x.code(two)[0] == 400, "a code works once"
    v = Web(c); m = G["mail", G["omar"]]; v.ask(m); right = newest(m); bad = [v.code(f"{(int(right) + i) % 1000000:06d}")[0] for i in range(1, 6)]; assert bad == [400] * 5 and v.code(right)[0] == 400, "after five tries the right one is too late"
    assert two not in sql(f"SELECT row_to_json(k) FROM portal_keys k WHERE company_id={c.id}") and w.jar and list(w.jar.values())[0] not in sql(f"SELECT row_to_json(k) FROM portal_sessions k WHERE company_id={c.id}"), "only hashes are kept"
    # the button in the email: opening it is not enough, because programs open links too
    y = Web(c); n = len(mails(e)); y.ask(e); newest(e, n); at = re.search(r"/my/\S+/in/[\w-]+", mails(e)[-1]["text"]).group(0); assert "Open my account" in y.go("GET", at)[1] and not y.jar; assert y.go("POST", at, {})[0] == 303 and y.my()[0] == 200 and "Hello Sara" in y.my()[1]; assert Web(c).go("POST", at, {})[0] == 410
    for _ in range(5): s, t = Web(c).ask(e)
    assert s == 400 and "several codes" in t, "at most five codes in an hour"; q = [Web(c).ask("nobody2@acct.test") for _ in range(6)]; assert [x[0] for x in q] == [200] * 5 + [400] and "several codes" in q[5][1], "a stranger gets the same end"; assert Web(c).go("GET", "/my/nonsense")[0] == 404

def t_shows():
    """Everything of this customer, nothing of others, no drafts and nothing internal; what waits for them comes first."""
    c = company(); fill(c, G["sara"], "Sara's"); fill(c, G["eve"], "Eve's"); sql(f"DELETE FROM portal_keys WHERE company_id={c.id}")
    p = sql(f"INSERT INTO payments(company_id,code,contact_id,about,amount,currency,status) VALUES({c.id},'pp{uuid.uuid4().hex[:12]}',{G['sara']},'Deposit',500,'PKR','open') RETURNING code").splitlines()[0]
    sql(f"INSERT INTO chat_orders(company_id,contact_id,kind,status,items,amount,currency,external_number) VALUES({c.id},{G['sara']},'order','accepted','[{{\"name\":\"Lamp\",\"qty\":2}}]',900,'PKR','A-77'); INSERT INTO parcels(company_id,number,order_id,contact_id,state,url) SELECT {c.id},'FC-9',id,contact_id,'out','https://fast.test/9' FROM chat_orders WHERE external_number='A-77' AND company_id={c.id}")
    k = c.do("POST", "/r/booking_pages", {"name": "Visit", "code": "v-" + uuid.uuid4().hex[:8], "people": [int(sql(f"SELECT id FROM users WHERE company_id={c.id} LIMIT 1"))]}); sql(f"INSERT INTO meetings(company_id,title,starts_at,ends_at,user_id,contact_id,page_id) SELECT {c.id},'Showroom visit',now()+interval '3 days',now()+interval '73 hours',id,{G['sara']},{k['id']} FROM users WHERE company_id={c.id} LIMIT 1; INSERT INTO meetings(company_id,title,starts_at,ends_at,user_id,contact_id) SELECT {c.id},'Internal plan about Sara',now()+interval '3 days',now()+interval '73 hours',id,{G['sara']} FROM users WHERE company_id={c.id} LIMIT 1")
    w = Web(c).login(G["mail", G["sara"]]); t = w.my()[1]; G["w"] = w; assert rows(t)[:3] == ["Sara's quote", "Sara's invoice", "Deposit"] and "Showroom visit" in t and "PKR 3,000" in t, (rows(t), t[-3000:])
    whole = "".join(w.my(p)[1] for p in ("", "tickets", "quotes", "invoices", "orders", "meetings", "files", "me")); assert not (z := [whole[whole.index(x) - 60:][:140] for x in ("Eve's", "draft", "internal", "Internal") if x in whole]), z
    assert rows(w.my("tickets")[1]) == ["Sara's ticket"] and rows(w.my("quotes")[1]) == ["Sara's quote"] and rows(w.my("invoices")[1]) == ["Sara's invoice", "Deposit"] and f"/pay/{p}" in whole; o = w.my("orders")[1]; assert rows(o) == ["Order A-77"] and "2 × Lamp" in o and "Arrives today" in o and "https://fast.test/9" in o; m = w.my("meetings")[1]; assert rows(m) == ["Showroom visit"] and "/book/" + k["code"] in m
    # each line leads to its page, and that page leads back
    for page, path in (("quotes", "/quote/"), ("invoices", "/bill/"), ("tickets", "/ticket/"), ("meetings", "/booked/"), ("invoices", "/pay/")):
        at = re.search(f'href="({path}[^"]+)"', w.my(page)[1]).group(1); s, b = w.go("GET", at); assert s == 200, (at, s); assert path == "/pay/" or f'href="/my/{c.code}"' in b, at; assert "← My account" not in Web(c).go("GET", at)[1]
    at = "/book/" + k["code"]; d = sql(f"SELECT email FROM contacts WHERE id={G['sara']}"); b = w.go("GET", at)[1]; assert "← My account" in b
    code = sql(f"SELECT page_code FROM ticket_setup WHERE company_id={c.id}"); assert code; sql(f"UPDATE ticket_setup SET page=true WHERE company_id={c.id}"); b = w.go("GET", "/support/" + code)[1]; assert f'value="{d}"' in b and "Sara" in b, "the form knows who it is"; assert f'/my/{c.code}' in Web(c).go("GET", "/support/" + code)[1]; assert "New request" in w.my("tickets")[1]
    # the company decides what is there
    put(c, parts=["invoices"]); t = w.my()[1]; assert "/invoices" in t and "/quotes" not in t and w.my("quotes")[0] == 404; put(c, enabled=False); assert w.my()[0] == 404; put(c)

def t_colleagues():
    """One person of a company may see what belongs to everybody there, others see their own."""
    c = company(); sql(f"DELETE FROM portal_keys WHERE company_id={c.id}"); fill(c, G["omar"], "Omar's"); w = Web(c).login(G["mail", G["omar"]]); t = w.my("quotes")[1]; assert all("Omar" in r for r in rows(t))
    s, r = c.do("PUT", f"/customer-accounts/{G['eve']}", {"whole": True}, ok=False); assert s == 400 and "company first" in r["error"]["message"]; r = c.do("PUT", f"/customer-accounts/{G['omar']}", {"whole": True}); assert r["account"]["whole"] and r["account"]["colleagues"] == 2
    k = who(c, "Lena", organization="Pearl Hotels"); fill(c, k, "Lena's"); t = w.my("quotes")[1] + w.my("invoices")[1] + w.my("tickets")[1]; assert "Lena's quote" in t and "Lena's invoice" in t and "Lena's ticket" in t and "Eve" not in t and "draft" not in t
    n = upload(c, "organizations", G["org"], "Frame contract.pdf"); assert "Frame contract" not in w.my("files")[1]; c.do("PUT", f"/files/{n}/share", {"shared": True}); assert "Frame contract" in w.my("files")[1]; v = Web(c).login(G["mail", k]); assert "Frame contract" not in v.my("files")[1] and v.my(f"file/{n}")[0] == 404
    c.do("PUT", f"/customer-accounts/{G['omar']}", {"whole": False}); assert "Lena" not in w.my("quotes")[1], "it ends at once"

def t_files():
    """Files go both ways: only shared ones are seen, what the customer sends lands on the contact, programs are refused."""
    c = company(); sql(f"DELETE FROM portal_keys WHERE company_id={c.id}"); w = Web(c).login(G["mail", G["eve"]]); a, b = upload(c, "contacts", G["eve"], "Plan.pdf", b"%PDF-1.4 plan"), upload(c, "contacts", G["eve"], "Secret notes.pdf"); assert "Plan" not in w.my("files")[1] and w.my(f"file/{a}")[0] == 404; c.do("PUT", f"/files/{a}/share", {"shared": True})
    t = w.my("files")[1]; assert rows(t) == ["Plan.pdf"] and "New" in t; s, d = w.my(f"file/{a}"); assert s == 200 and d == b"%PDF-1.4 plan" and "attachment" in w.head["Content-Disposition"]; assert w.my(f"file/{b}")[0] == 404 and Web(c).my(f"file/{a}")[0] == 303; f = next(x for x in c.do("GET", f"/files/of/contacts/{G['eve']}")["files"] if x["id"] == a); assert f["shared"] and f["got_at"]
    s, _ = w.my("files", files=[("My plan.png", "image/png", b"\x89PNG\r\n\x1a\n1234")]); assert s == 303 and w.to.endswith("ok=1") and "Sent by you" in w.my("files")[1]; f = next(x for x in c.do("GET", f"/files/of/contacts/{G['eve']}")["files"] if x["name"] == "My plan.png"); assert f["source"] == "customer" and f["shared"]
    s, t = w.my("files", files=[("virus.exe", "application/octet-stream", b"MZ")]); assert s == 400 and "program" in t; put(c, files_in=False); assert w.my("files", files=[("x.png", "image/png", b"1")])[0] == 403 and "Send us files" not in w.my("files")[1]; put(c)
    c.do("PUT", f"/files/{a}/share", {"shared": False}); assert w.my(f"file/{a}")[0] == 404

def t_change():
    """The customer corrects their address. A new email address counts only after its code, and then it is the one to sign in with."""
    c = company(); k = who(c, "Nina"); e = G["mail", k]; w, other = Web(c).login(e), Web(c); sql(f"DELETE FROM portal_keys WHERE company_id={c.id}"); other.login(e); s, _ = w.my("me", {"act": "save", "name": "Nina Khan", "city": "Lahore", "address": "5 Canal Road"}); assert s == 303 and sql(f"SELECT name,city,address FROM contacts WHERE id={k}") == "Nina Khan|Lahore|5 Canal Road"
    assert w.my("me", {"act": "save", "name": " "})[0] == 400; n = f"new-{uuid.uuid4().hex[:6]}@acct.test"; s, t = w.my("me", {"act": "change", "new": n}); assert s == 200; key = re.search(r'name="key" value="([^"]+)"', t).group(1); assert sql(f"SELECT email FROM contacts WHERE id={k}").lower() == e, "not before the code"
    code = newest(n); z = Web(c); z.key = key; assert z.code(code)[0] == 400, "this code opens no account"; assert w.my("me", {"act": "code", "key": key, "to": n, "code": code})[0] in (303, 400)
    if sql(f"SELECT email FROM contacts WHERE id={k}") != n: # the code was used up by the try above
        q = len(mails(n)); t = w.my("me", {"act": "change", "new": n})[1]; key = re.search(r'name="key" value="([^"]+)"', t).group(1); assert w.my("me", {"act": "code", "key": key, "to": n, "code": newest(n, q)})[0] == 303
    assert sql(f"SELECT email FROM contacts WHERE id={k}") == n and w.my()[0] == 200 and "Nina Khan" in w.my()[1]; assert "Send me a code" in other.my()[1], "devices with the old address are out"; put(c, edit_me=False); assert w.my("me", {"act": "save", "name": "X"})[0] == 404; put(c)
    w.go("POST", f"/my/{c.code}/out", {}); assert not w.jar and "Send me a code" in w.my()[1]

def t_block():
    """Who is blocked is out at once, gets no code, no invitation and no link."""
    c = company(); k = who(c, "Rude"); e = G["mail", k]; w = Web(c).login(e); assert w.my("me")[0] == 200; r = c.do("PUT", f"/customer-accounts/{k}", {"blocked": True}); assert r["account"]["blocked"] and w.my("me")[0] == 303; sql(f"DELETE FROM portal_keys WHERE company_id={c.id}"); n = len(mails(e)); put(c, new_ok=True); assert Web(c).ask(e)[0] == 200; time.sleep(2); assert len(mails(e)) == n; put(c)
    assert c.do("POST", f"/customer-accounts/{k}/invite", ok=False)[0] == 409; c.do("PUT", f"/customer-accounts/{k}", {"blocked": False}); assert Web(c).login(e).my()[0] == 200; l = c.do("GET", "/customer-accounts?q=rude"); assert l["totals"]["total"] == 1 and l["rows"][0]["visits"] == 2, l; assert c.do("GET", "/customer-accounts?show=blocked")["totals"]["total"] == 0

def t_invite():
    """An invitation opens the account without a code, for seven days, once. New people only where the company wants them."""
    c = company(); k = who(c, "Ivy"); e = G["mail", k]; r = c.do("POST", f"/customer-accounts/{k}/invite"); assert r["account"]["invited_at"]; m = wait("the invitation", lambda: next((m for m in box() if e in m["to"] and "Your account with" in m["head"]["Subject"]), None)); at = re.search(r"/my/\S+/in/[\w-]+", m["text"]).group(0); w = Web(c); assert w.go("POST", at, {})[0] == 303 and "Hello Ivy" in w.my()[1]; assert c.do("GET", f"/customer-accounts/{k}")["account"]["visits"] == 1
    n = f"fresh-{uuid.uuid4().hex[:6]}@acct.test"; Web(c).ask(n); time.sleep(1.5); assert not mails(n); put(c, new_ok=True); w = Web(c).login(n, name="Fresh Person"); assert "Hello Fresh Person" in w.my()[1] and sql(f"SELECT name,source FROM contacts WHERE company_id={c.id} AND email='{n}'") == "Fresh Person|account"; put(c)

def t_api():
    """A shop sends its customer straight in. The event says who came for the first time."""
    c = company(); k = who(c, "Shopper"); key = lambda *s: (r := c.do("POST", "/r/api_keys", {"name": "K" + s[0], "scopes": list(s)})).get("key") or r["once"]["key"]; good = {"Authorization": "Bearer " + key("contacts"), "Content-Type": "application/json"}; assert http_("POST", "/v1/account-links", {"email": G["mail", k]}, {"Authorization": "Bearer " + key("orders")})[0] == 403
    h = c.do("POST", "/r/webhooks", {"name": "W", "url": "http://127.0.0.1:9/x", "events": ["account.opened"]})["id"]; s, b = http_("POST", "/v1/account-links", {"email": G["mail", k]}, good); b = json.loads(b); assert s == 200 and b["contact_id"] == k and b["expires_in"] == 300, b; at = b["url"][b["url"].index("/my/"):]; w = Web(c); assert w.go("POST", at, {})[0] == 303 and "Hello Shopper" in w.my()[1]; assert Web(c).go("POST", at, {})[0] == 410
    wait("the event", lambda: f'"contact_id": {k}' in sql(f"SELECT payload FROM webhook_deliveries WHERE webhook_id={h}")); assert http_("POST", "/v1/account-links", {"email": "nobody@acct.test"}, good)[0] == 404; put(c, enabled=False); assert http_("POST", "/v1/account-links", {"contact_id": k}, good)[0] == 409; put(c)

def t_rules():
    """What cannot be saved, who may set it up, and other companies stay apart."""
    c = company(); bad = lambda f, **k: (r := put(c, ok=False, **k))[0] == 400 and r[1]["error"]["field"] == f
    assert bad("code", code="A b") and bad("ways", ways=[]) and bad("ways", ways=["pigeon"]) and bad("parts", parts=["nothing"]) and bad("days", days=0) and bad("home_url", home_url="javascript:alert(1)"); d = c.do("GET", "/customer-accounts/setup"); assert d["url"].endswith("/my/" + c.code) and "rewards" not in [p["key"] for p in d["parts"]], "only what the modules have"
    e = G["mail", G["sara"]]; x = Own("crm"); x.code = "other-" + uuid.uuid4().hex[:8]
    try: assert x.do("PUT", "/customer-accounts/setup", {**SET, "code": c.code}, ok=False)[1]["error"]["field"] == "code"; put(x); sql(f"DELETE FROM portal_keys WHERE company_id={c.id}"); w = Web(c).login(e); v = Web(x); v.jar = {k.replace(str(c.id), str(x.id)): q for k, q in w.jar.items()}; assert "Send me a code" in v.my()[1]; assert x.do("GET", f"/customer-accounts/{G['sara']}", ok=False)[0] == 404 and x.do("PUT", f"/customer-accounts/{G['sara']}", {"blocked": True}, ok=False)[0] == 404
    finally: x.__exit__()
    assert api("ayesha", "GET", "/customer-accounts/setup", ok=False)[0] == 403 and api("ayesha", "GET", "/customer-accounts", ok=False)[0] == 403; assert "customer-accounts" in {m["key"] for m in c.do("GET", "/me")["menu"]}

def t_people():
    """Two contacts become one with one account; who is deleted leaves nothing behind."""
    c = company(); a, b = who(c, "Twin"), who(c, "Twinb"); Web(c).login(G["mail", b]); c.do("POST", "/contacts/merge", {"keep": a, "drop": b}); assert sql(f"SELECT visits FROM portal_people WHERE contact_id={a}") == "1"
    k = who(c, "Gone"); e = G["mail", k]; w = Web(c).login(e); assert sql(f"SELECT count(*) FROM portal_sessions WHERE address='{e}'") == "1"; c.do("DELETE", f"/r/contacts/{k}"); assert w.my("me")[0] == 303

def t_sms():
    """The code comes as a text where the company wants it, and the phone number is who they are."""
    c = company(); api("super", "PATCH", f"/r/companies/{c.id}", {"modules": ["crm", "outreach"]}); time.sleep(5.5); c.do("POST", "/r/sms_services", {"name": "Texts", "main": True, "sender": "ACCT", "credentials": "Authorization: Bearer sms-key", "recipe": SMS}); put(c, ways=["email", "sms"]); k = c.one("Tariq"); p = sql(f"SELECT phone_norm FROM contacts WHERE id={k}"); w = Web(c); assert "phone number" in w.my()[1]; w.ask("0" + p[2:])
    t = wait("the text", lambda: next((x["text"] for x in smsmock("/_state")["texts"] if "is your code for" in x["text"] and p[-10:] in json.dumps(x)), None)); assert w.code(t[:6])[0] == 303 and "Hello Tariq" in w.my()[1]; assert w.ask("12")[0] == 400; put(c)

if __name__ == "__main__":
    bad = 0
    for n in sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_")]:
        try: s = time.time(); globals()["t_" + n](); print(f"PASS {n:12} {time.time() - s:5.1f}s", flush=True)
        except Exception as e: bad += 1; print("FAIL", n, type(e).__name__, str(e)[:900], flush=True); traceback.print_exc()
    if "c" in G: G["c"].__exit__()
    sys.exit(bad)
