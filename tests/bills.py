#!/usr/bin/env python3
"""Invoices to customers: numbers without holes, a paper that never changes, email, SMS, link, part payments online and by hand, credit notes, cancelling, more time, reminders around the day it is due, repeating invoices and month ends, what follows from an accepted quote, the API, the report, privacy, who may do what.
Needs mailmock, smsmock. How the pages look is tested in call-f/tests/bills.cjs. Usage: python3 tests/bills.py [name ...]"""
import datetime, html, http.client, json, sys, threading, time, traceback, urllib.parse, uuid
from live import api, http_, sql, wait, tokens, PORT
import mail
from mail import SRV, box
from points import Own
from outreach import RECIPE as SMS, sms as smsmock
U = uuid.uuid4().hex[:6]; G = {}; UA = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Safari/604.1"

def L(name, price, qty=1, **k): return {"id": uuid.uuid4().hex[:8], "name": name, "qty": qty, "price": price, **k}
def company():
    if "c" in G: return G["c"]
    mail.clean(); c = Own("crm"); G["c"] = c; c.uid = int(sql(f"SELECT id FROM users WHERE company_id={c.id} LIMIT 1"))
    c.do("POST", "/r/mail_accounts", {"name": "Ours", "from_email": f"team@{c.me.split('@')[1]}", **SRV}); c.do("POST", "/r/pay_methods", {"name": "Bank", "kind": "transfer", "details": "Meezan Bank PK00MEZN0001"})
    c.do("PUT", "/quote-setup", {**c.do("GET", "/quote-setup")["setup"], "currency": "PKR", "tax": 0, "tax_name": "GST", "seller_name": "Whole Ltd", "seller_address": "1 Main Road\nLahore", "seller_tax": "NTN 77"})
    G["k"] = who(c, "Sara"); return c
def who(c, n, **k): e = f"{n.lower()}-{uuid.uuid4().hex[:5]}@bills.test"; i = c.one(n, email=e, **k); G[i] = e; return i
def new(c, **k): return c.do("POST", "/r/bills", {"title": "Kitchen", "contact_id": G["k"], "items": [L("Kitchen", 1000)], **k})["id"]
def see(c, n): return c.do("GET", f"/bills/{n}")
def act(c, n, a, ok=True, **k): return c.do("POST", f"/bills/{n}/{a}", k, ok=ok)
def sent(c, **k): n = new(c, **k); act(c, n, "send", way="link"); return n
def no(c, field, m, p, d, code=400): s, r = c.do(m, p, d, ok=False); assert s == code and (field is None or r["error"].get("field") == field), (s, r); return r["error"]["message"]
def mails(to, words=""): return [m for m in box() if to in m["to"] and words in m["text"]]
def mailed(to, words): return wait(f"an email to {to} that says {words}", lambda: (mails(to, words) or [None])[-1], 25)
def day(n=0, c=None): return sql(f"SELECT ((now() AT TIME ZONE 'Asia/Karachi')::date+{n})::text")
def web(c, n, m="GET", more="", form=None):
    h = http.client.HTTPConnection("127.0.0.1", PORT, timeout=20); h.request(m, "/bill/" + sql(f"SELECT code FROM bills WHERE id={n}") + more, urllib.parse.urlencode(form or {}) if m == "POST" else None, {"User-Agent": UA, "Content-Type": "application/x-www-form-urlencoded"}); r = h.getresponse(); b = r.read()
    return r.status, b if "pdf" in r.headers.get("Content-Type", "") else html.unescape(b.decode()), r.headers
def noon(c): # reminders go out in the daytime of the company: put the company where it is noon
    h = int(sql("SELECT extract(hour FROM now() AT TIME ZONE 'UTC')")); z = 12 - h; sql(f"UPDATE companies SET timezone='Etc/GMT{'-' if z > 0 else '+'}{abs(z)}' WHERE id={c.id}" if z else f"UPDATE companies SET timezone='UTC' WHERE id={c.id}")
def today(c): return sql(f"SELECT (now() AT TIME ZONE timezone)::date::text FROM companies WHERE id={c.id}")

def t_write():
    """A draft can change and has no number; sending gives the next number, and then nothing changes any more."""
    c = company(); n = new(c, items=[L("Kitchen", 1000, 2, off=10), L("Maybe", 500, option=True), L("Care", 100, every="month"), {"id": "h", "kind": "head", "name": "Work"}], discount=5, tax=16)
    s = see(c, n); assert s["bill"]["state"] == "draft" and s["bill"]["number"] == 0 and s["sums"]["total"] == round(1900 * .95 * 1.16, 2) and [i["name"] for i in s["bill"]["items"]] == ["Kitchen", "Care", "Work"] and not any(i.get("every") for i in s["bill"]["items"]), (s["sums"], s["bill"]["items"])
    assert s["bill"]["owner_id"] == c.uid and s["bill"]["currency"] == "PKR", s["bill"]; assert web(c, n)[0] == 404, "a draft is not shown"; look = s["look"].split("?")[1]; a, t, h = web(c, n, more="?" + look); assert a == 200 and "Kitchen" in t and "preview" in t and "noindex" in h["X-Robots-Tag"]
    web(c, n, "POST", "?" + look); assert sql(f"SELECT count(*) FROM payments WHERE bill_id={n}") == "0", "the preview does nothing"
    assert no(c, "items", "POST", "/r/bills", {"title": "x", "items": [L("A", 5, 0)]}); no(c, "currency", "POST", "/r/bills", {"title": "x", "currency": "XXXX", "items": []})
    e = new(c, items=[]); no(c, "items", "POST", f"/bills/{e}/send", {"way": "link"}); e = new(c, contact_id=None); no(c, "contact_id", "POST", f"/bills/{e}/send", {"way": "link"}); e = new(c, date=day(), due=day(-3)); no(c, "due", "POST", f"/bills/{e}/send", {"way": "link"}); e = new(c, items=[L("Free", 0)]); no(c, "items", "POST", f"/bills/{e}/send", {"way": "link"}); no(c, None, "POST", f"/bills/{e}/pay", {"amount": 5}, 409)
    assert sql(f"SELECT count(*) FROM bills WHERE company_id={c.id} AND number>0") == "0", "a failed sending takes no number"
    act(c, n, "send", way="link"); s = see(c, n); b = s["bill"]; assert s["number"] == "INV-1001" and b["state"] == "open" and b["date"][:10] == day() and b["due"][:10] == day(14) and s["left"] == b["total"], (s["number"], b["date"], b["due"])
    assert no(c, None, "PATCH", f"/r/bills/{n}", {"title": "Other"}, 409); c.do("PATCH", f"/r/bills/{n}", {"notes": "Only for us", "remind": False}); no(c, None, "DELETE", f"/r/bills/{n}", None, 409)
    c.do("PATCH", f"/r/contacts/{G['k']}", {"name": "Somebody Else"}); assert "Sara" in web(c, n)[1], "the paper stays as it was sent"; c.do("PATCH", f"/r/contacts/{G['k']}", {"name": "Sara"})
    a, t, h = web(c, n, more="/file.pdf"); assert a == 200 and t[:4] == b"%PDF" and "INV-1001" in h["Content-Disposition"], h; g = c.do("GET", f"/bills/{n}/page")["html"]; assert all(x in g for x in ("Whole Ltd", "NTN 77", "GST 16%", "INV-1001", "Still to pay")), g[-900:]
    m = new(c); c.do("DELETE", f"/r/bills/{m}"); assert sql(f"SELECT count(*) FROM bills WHERE id={m}") == "0"

def t_numbers():
    """Many at once get numbers without a hole and without a double; the first number and the letters are the company's."""
    c = company(); l = [new(c) for _ in range(12)]; was = int(sql(f"SELECT coalesce(max(number),1000) FROM bills WHERE company_id={c.id} AND kind='invoice'")); ts = [threading.Thread(target=act, args=(c, n, "send"), kwargs={"way": "link"}) for n in l + [l[0]]]
    ts[-1] = threading.Thread(target=lambda: c.do("POST", f"/bills/{l[0]}/send", {"way": "link"}, ok=False)); [t.start() for t in ts]; [t.join() for t in ts]
    got = sorted(int(sql(f"SELECT number FROM bills WHERE id={n}")) for n in l); assert got == list(range(was + 1, was + 13)), got
    u = c.do("GET", "/bill-setup")["setup"]; r = c.do("PUT", "/bill-setup", {**u, "prefix": "W/26-", "start_no": 5000}); assert r["next"] == 5000; n = sent(c); assert see(c, n)["number"] == "W/26-5000"; assert see(c, l[0])["number"].startswith("INV-"); c.do("PUT", "/bill-setup", u)
    for f, v in (("prefix", "x" * 13), ("credit_prefix", u["prefix"]), ("start_no", 0), ("due_days", 400), ("remind_days", [5, 1]), ("remind_days", [-100]), ("on_quote", "maybe"), ("repeat_quote", "x")): no(c, f, "PUT", "/bill-setup", {**u, f: v})

def t_email():
    """By email with the file; the words can be changed; sending again sends the same invoice; reading is seen once."""
    c = company(); k = who(c, "Omar"); n = new(c, contact_id=k, intro="As agreed."); w = see(c, n)["words"]; assert "1,000" in w["text"] and "Omar" in w["text"] and "{{" not in json.dumps(w), w
    no(c, "to", "POST", f"/bills/{n}/send", {"way": "email", "to": "nobody"}); no(c, "cc", "POST", f"/bills/{n}/send", {"way": "email", "cc": "x"}); assert see(c, n)["bill"]["state"] == "draft" and see(c, n)["bill"]["number"] == 0
    act(c, n, "send", way="email", cc=f"boss-{U}@bills.test"); num = see(c, n)["number"]; m = mailed(G[k], num); assert "/bill/" in m["text"] and "{{" not in m["text"] and "boss-" in str(m), m["text"]; assert num in m["head"]["Subject"], m["head"]; assert any(f["name"] == f"{num}.pdf" and f["mime"] == "application/pdf" for f in m["files"]), m["files"]
    assert not see(c, n)["bill"]["opens"]; web(c, n, "POST", "/seen"); web(c, n, "POST", "/seen"); s = see(c, n); assert s["bill"]["opens"] == 2 and [e["kind"] for e in s["events"]].count("opened") == 1 and s["bill"]["to_email"] == G[k]
    x = new(c, contact_id=k); y = see(c, x)["words"]; assert "…" in y["subject"]; act(c, x, "send", way="email", subject=y["subject"] + ", as agreed", text=y["text"] + "\nBest wishes"); m = mailed(G[k], "Best wishes"); assert see(c, x)["number"] in m["head"]["Subject"] and see(c, x)["number"] in m["text"] and "…" not in m["head"]["Subject"] + m["text"], "changed words get the number too"
    act(c, n, "send", way="email", text="Once more, {{name}}: {{left}} by {{due}}"); m = mailed(G[k], "Once more"); assert "Once more, Omar" in m["text"] and "1,000" in m["text"] and see(c, n)["number"] == num
    h = c.do("GET", f"/contacts/{k}/timeline"); assert {"invoice"} <= {x["type"] for x in h["kinds"]} and any(num in str(i["head"]) and i["path"] == f"/customer-invoices/{n}" for i in h["items"]), h["items"][:3]

def t_sms():
    c = company(); n = new(c); assert see(c, n)["sms"] is False; no(c, None, "POST", f"/bills/{n}/send", {"way": "sms"}, 409); assert see(c, n)["bill"]["state"] == "draft" and see(c, n)["bill"]["number"] == 0, "nothing went out, so it is still a draft"
    api("super", "PATCH", f"/r/companies/{c.id}", {"modules": ["crm", "outreach"]}); time.sleep(6); no(c, None, "POST", f"/bills/{n}/send", {"way": "sms"}, 409); c.do("POST", "/r/sms_services", {"name": "Texts", "main": True, "sender": "BILLS", "credentials": "Authorization: Bearer sms-key", "recipe": SMS})
    n = new(c, title="Text"); act(c, n, "send", way="sms"); code = sql(f"SELECT code FROM bills WHERE id={n}"); wait("the text", lambda: any(code in t["text"] for t in smsmock("/_state")["texts"])); no(c, None, "POST", f"/bills/{n}/send", {"way": "chat"}, 409); no(c, "way", "POST", f"/bills/{n}/send", {"way": "pigeon"})

def t_money():
    """A part online, a part in cash, the rest; too much is refused; money that goes back opens it again."""
    c = company(); k = who(c, "Pia"); n = sent(c, contact_id=k); a, t, _ = web(c, n); assert "Pay PKR 1,000" in t or "Pay Rs" in t or "1,000" in t; s, _, h = web(c, n, "POST"); assert s == 303 and h["Location"].startswith("/pay/"), h; assert act(c, n, "pay-link")["url"].endswith(h["Location"]) and sql(f"SELECT count(*) FROM payments WHERE bill_id={n}") == "1", "one payment, not one for each press"
    no(c, "amount", "POST", f"/bills/{n}/pay", {"amount": 1001}); no(c, "amount", "POST", f"/bills/{n}/pay", {"amount": -5}); no(c, "day", "POST", f"/bills/{n}/pay", {"amount": 5, "day": day(3)})
    act(c, n, "pay", amount=400, by="Cash", reference="R-1", day=day(-2)); s = see(c, n); assert s["events"][0]["who"] == "Owner" and s["left"] == 600 and s["bill"]["state"] == "part" and s["payments"][0]["way"] == "Cash" and s["payments"][0]["paid_at"][:10] == day(-2), s["payments"]
    assert http_("GET", h["Location"])[0] == 200 and "cancelled" in sql(f"SELECT string_agg(status,',') FROM payments WHERE bill_id={n}"), "the old link over the whole sum is closed"
    url = act(c, n, "pay-link")["url"]; p = int(sql(f"SELECT id FROM payments WHERE bill_id={n} AND status='open'")); assert sql(f"SELECT amount FROM payments WHERE id={p}") == "600.00"; c.do("POST", f"/payments/{p}/paid", {"reference": "TT9"}); s = wait("it is paid", lambda: (lambda x: x if x["bill"]["state"] == "paid" else None)(see(c, n)))
    assert s["left"] == 0 and s["bill"]["paid_at"] and "paid. Thank you" in web(c, n)[1]; mailed(G[k], "is paid"); assert len([e for e in s["events"] if e["kind"] == "paid"]) == 2; no(c, None, "POST", f"/bills/{n}/pay", {"amount": 1}, 409); no(c, None, "POST", f"/bills/{n}/void", {}, 409); assert "Back to your invoice" in http_("GET", "/pay/" + url.split("/pay/")[1])[1].decode()
    c.do("POST", f"/payments/{p}/returned", {"reference": "back"}); s = see(c, n); assert s["bill"]["state"] in ("part", "late") and s["left"] == 600 and s["events"][0]["kind"] == "returned", s["events"][0]
    assert sql(f"SELECT status FROM contacts WHERE id={k}") == "customer"

def t_credit():
    """Credit notes have their own numbers; a part, then the rest; cancelling keeps the number."""
    c = company(); n = sent(c, items=[L("Kitchen", 1000)], tax=16); no(c, "amount", "POST", f"/bills/{n}/credit", {"amount": 2000}); r = act(c, n, "credit", amount=116, note="A scratch"); x = see(c, r["id"]); assert x["number"] == "CN-1" and x["bill"]["state"] == "credit" and x["bill"]["total"] == 116 and x["sums"]["groups"][0]["taxes"][0]["sum"] == 16 and x["bill"]["of_label"] == see(c, n)["number"], x["sums"]
    s = see(c, n); assert s["left"] == 1044 and s["credits"][0]["label"] == "CN-1" and s["bill"]["state"] == "part"; t = web(c, r["id"])[1]; assert "Credit note" in t and "A scratch" in t and "for you" in t
    act(c, n, "credit"); s = see(c, n); assert s["bill"]["state"] == "paid" and s["left"] == 0 and s["bill"]["credited"] == 1160 and s["credits"][1]["total"] == 1044; no(c, "amount", "POST", f"/bills/{n}/credit", {"amount": 1})
    whole = sent(c, tax=16); r = act(c, whole, "credit"); assert see(c, r["id"])["bill"]["items"][0]["name"] == "Kitchen", "the whole invoice comes back with its lines"
    paid = sent(c); act(c, paid, "pay", amount=1000); act(c, paid, "credit", amount=300); assert see(c, paid)["back"] == 300, "money to give back"
    v = sent(c); act(c, v, "void", note="Twice"); s = see(c, v); assert s["bill"]["state"] == "void" and s["bill"]["number"] and s["left"] == 0 and "cancelled" in web(c, v)[1]; no(c, None, "POST", f"/bills/{v}/send", {"way": "link"}, 409); no(c, None, "POST", f"/bills/{r['id']}/credit", {}, 409)
    y = act(c, v, "copy")["id"]; assert see(c, y)["bill"]["state"] == "draft" and see(c, y)["bill"]["total"] == 1000; no(c, None, "POST", f"/bills/{r['id']}/copy", {}, 409)

def t_remind():
    """Reminders before and after the day it is due, one for the days that passed, never for a paid one or one without them; more time starts them again."""
    c = company(); noon(c); d0 = today(c); D = lambda n: str(datetime.date.fromisoformat(d0) + datetime.timedelta(n)); k = {}
    def go(name, due, **x): p = who(c, name); n = new(c, contact_id=p, date=D(-40), due=due, **x); act(c, n, "send", way="email"); k[name] = p; return n
    soon, late, off, paid = go("Soon", D(10)), go("Late", D(10)), go("Off", D(10), remind=False), go("Paid", D(10)); assert sql(f"SELECT reminded FROM bills WHERE id={soon}") == "0"; act(c, paid, "pay", amount=1000)
    old = go("Old", D(-5)); assert sql(f"SELECT reminded FROM bills WHERE id={old}") == "2", "days that are over before sending send nothing"
    def due(n, x): sql(f"UPDATE bills SET due='{x}'::date,doc=jsonb_set(doc,'{{due}}','\"{x}\"') WHERE id={n}")
    due(soon, D(2)); due(late, D(-8)); due(off, D(-8)); due(paid, D(-8)); mailed(G[k["Soon"]], "is due on"); m = mailed(G[k["Late"]], "was due on"); assert "1,000" in m["text"] and "is late" in m["head"]["Subject"], m
    wait("it is written down", lambda: "reminded" in [e["kind"] for e in see(c, late)["events"]] and "late" in [e["kind"] for e in see(c, off)["events"]]); assert sql(f"SELECT reminded FROM bills WHERE id={late}") == "3" and sql(f"SELECT reminded FROM bills WHERE id={soon}") == "1"; assert see(c, late)["bill"]["state"] == "late" and c.do("GET", "/badges")["bills"] >= 2
    time.sleep(22); assert len(mails(G[k["Late"]], "was due on")) == 1 and not mails(G[k["Off"]], "due on") and not mails(G[k["Old"]], "was due on") and not mails(G[k["Paid"]], "was due"), "once, and only who should get one"
    act(c, late, "due", day=D(20)); s = see(c, late); assert s["bill"]["state"] == "open" and s["bill"]["due"][:10] == D(20) and sql(f"SELECT reminded||' '||late_told FROM bills WHERE id={late}") == "0 false", s["bill"]["due"]; no(c, "day", "POST", f"/bills/{late}/due", {"day": D(-60)})
    l = c.do("GET", "/bill-list?state=late")["rows"]; assert {off, old} <= {x["id"] for x in l} and late not in {x["id"] for x in l}

def t_repeat():
    """Repeating invoices: the right day also at the end of a month, by itself or to look at first, an end by day or by number, a pause that is not caught up."""
    c = company(); noon(c); d0 = today(c); D = lambda n: str(datetime.date.fromisoformat(d0) + datetime.timedelta(n)); k = who(c, "Rent"); P = lambda **x: c.do("POST", "/r/bill_plans", {"title": "Care", "contact_id": k, "items": [L("Care", 250)], "every": "month", "first_on": D(30), **x})["id"]; one = lambda p: json.loads(sql(f"SELECT row_to_json(x) FROM bill_plans x WHERE id={p}"))
    no(c, "title", "POST", "/r/bill_plans", {"contact_id": k, "first_on": D(1)}); no(c, "contact_id", "POST", "/r/bill_plans", {"title": "x", "first_on": D(1)}); no(c, "ends_on", "POST", "/r/bill_plans", {"title": "x", "contact_id": k, "first_on": D(10), "ends_on": D(2)}); no(c, "first_on", "POST", "/r/bill_plans", {"title": "x", "contact_id": k, "first_on": D(-500)})
    # the last day of a month: January 31, February 28, March 31
    p = P(first_on=D(1)); sql(f"UPDATE bill_plans SET first_on='2027-01-31',next_on='2027-01-31' WHERE id={p}"); days = []
    for _ in range(4): r = c.do("POST", f"/bill-plans/{p}/now", {}); days.append(sql(f"SELECT date FROM bills WHERE id={r['id']}"))
    assert days == ["2027-01-31", "2027-02-28", "2027-03-31", "2027-04-30"] and one(p)["next_on"] == "2027-05-31" and one(p)["made"] == 4, (days, one(p)["next_on"]); assert "28 February 2027" in see(c, r["id"])["bill"]["period"] or "30 April 2027" in see(c, r["id"])["bill"]["period"], see(c, r["id"])["bill"]["period"]
    a = P(first_on=d0, send=True, most=2, due_days=7); b = P(first_on=d0, every="week"); n = int(wait("the invoice of today", lambda: sql(f"SELECT id FROM bills WHERE plan_id={a} AND status='open'"), 30)); s = see(c, n); assert s["bill"]["due"][:10] == D(7) and s["bill"]["state"] == "open"; mailed(G[k], s["number"])
    n2 = int(wait("the draft of today", lambda: sql(f"SELECT id FROM bills WHERE plan_id={b}"))); assert see(c, n2)["bill"]["state"] == "draft" and one(b)["next_on"] == D(7), "this one waits for a person"
    sql(f"UPDATE bill_plans SET next_on='{d0}',first_on='{d0}' WHERE id={b}"); time.sleep(22); assert sql(f"SELECT count(*) FROM bills WHERE plan_id={b}") == "1", "never two for one day"
    r = c.do("POST", f"/bill-plans/{a}/now", {}); assert one(a)["status"] == "ended" and one(a)["next_on"] is None and see(c, r["id"])["bill"]["state"] == "draft", one(a); no(c, None, "POST", f"/bill-plans/{a}/now", {}, 409)
    # a pause: what fell into it is not written afterwards
    q = P(first_on=D(-20), every="week"); c.do("POST", f"/bill-plans/{q}/pause", {}); had = int(sql(f"SELECT count(*) FROM bills WHERE plan_id={q}")); sql(f"UPDATE bill_plans SET first_on='{D(-70)}',next_on='{D(-35)}' WHERE id={q}"); c.do("POST", f"/bill-plans/{q}/resume", {}); assert one(q)["next_on"] >= d0 and one(q)["status"] == "on" and int(sql(f"SELECT count(*) FROM bills WHERE plan_id={q} AND date<'{d0}'")) <= had, one(q)["next_on"]
    c.do("POST", f"/bill-plans/{q}/end", {}); assert one(q)["status"] == "ended"
    # without an address it cannot go out: the person hears it, and the invoice waits
    x = c.one("Nomail"); y = P(contact_id=x, first_on=d0, send=True); wait("the problem", lambda: one(y)["problem"]); assert "email" in one(y)["problem"] and sql(f"SELECT status FROM bills WHERE plan_id={y}") == "draft", one(y)["problem"]
    t = c.do("GET", "/bill-plan-list"); assert t["totals"]["active"] >= 3 and t["totals"]["problems"] >= 1 and t["totals"]["monthly"] > 0, t["totals"]

def t_quote():
    """An accepted quote: the invoice for the beginning, the one that repeats, one sum, and money from either page counts for both."""
    c = company(); no_ = sql(f"SELECT count(*) FROM bills WHERE company_id={c.id}"); k = who(c, "Quinn")
    def offer(**x):
        q = c.do("POST", "/r/quotes", {"title": "House", "contact_id": k, "currency": "PKR", "tax": 16, "pay": "part", "pay_share": 50, "sign": False, "items": [L("Kitchen", 9000), L("Lamp", 400, option=True), L("Care", 500, every="month"), L("Check", 700, every="year")], **x})["id"]; c.do("POST", f"/quotes/{q}/send", {"way": "link"}); no(c, None, "POST", f"/quotes/{q}/invoice", {}, 409); c.do("POST", f"/quotes/{q}/accept", {"name": "Quinn"}); return q
    q = offer(); n = int(wait("the draft", lambda: sql(f"SELECT id FROM bills WHERE quote_id={q} AND plan_id IS NULL"))); s = see(c, n); assert s["bill"]["state"] == "draft" and s["sums"]["total"] == 10200 * 1.16 and [i["name"] for i in s["bill"]["items"]] == ["Kitchen", "Care", "Check"] and "–" in s["bill"]["items"][1]["text"] and s["bill"]["quote"], s["bill"]["items"]
    pl = json.loads(sql(f"SELECT json_agg(p ORDER BY p.every) FROM bill_plans p WHERE quote_id={q}")); assert [(p["every"], float(p["total"]), p["send"]) for p in pl] == [("month", 580, False), ("year", 812, False)] and pl[0]["next_on"] > today(c), pl; assert c.do("POST", f"/quotes/{q}/invoice", {})["id"] == n and sql(f"SELECT count(*) FROM bill_plans WHERE quote_id={q}") == "2", "asked again, it is the same one"
    c.do("POST", f"/quotes/{q}/pay-link", {}); p = int(sql(f"SELECT id FROM payments WHERE quote_id={q}")); c.do("POST", f"/payments/{p}/paid", {}); half = 5100 * 1.16; wait("the invoice knows", lambda: abs(float(sql(f"SELECT paid FROM bills WHERE id={n}")) - half) < .01); act(c, n, "send", way="link"); assert abs(see(c, n)["left"] - half) < .02 and see(c, n)["bill"]["state"] == "part"
    act(c, n, "pay", amount=see(c, n)["left"], by="Cheque"); assert see(c, n)["bill"]["state"] == "paid" and abs(float(sql(f"SELECT paid FROM quotes WHERE id={q}")) - 2 * half) < .02, "and the quote knows"
    u = c.do("GET", "/bill-setup")["setup"]; c.do("PUT", "/bill-setup", {**u, "on_quote": "send", "repeat_quote": "send"}); q = offer(title="By itself"); wait("it went out", lambda: sql(f"SELECT status FROM bills WHERE quote_id={q}") == "open"); mailed(G[k], "invoice"); assert sql(f"SELECT bool_and(send) FROM bill_plans WHERE quote_id={q}") == "t"
    c.do("PUT", "/bill-setup", {**u, "on_quote": "no", "repeat_quote": "no"}); q = offer(title="Nothing"); time.sleep(1); assert sql(f"SELECT (SELECT count(*) FROM bills WHERE quote_id={q})+(SELECT count(*) FROM bill_plans WHERE quote_id={q})") == "0"; c.do("PUT", "/bill-setup", u)

def t_api():
    c = company(); r = c.do("POST", "/r/api_keys", {"name": "Books", "scopes": ["invoices"]}); key = r.get("key") or r["once"]["key"]
    def v(m, p, d=None): s, b = http_(m, "/v1" + p, d, {"Authorization": "Bearer " + key}); return s, json.loads(b)
    prod = c.do("POST", "/r/products", {"name": "Desk lamp", "price": 120, "currency": "PKR", "tax": 5})["id"]
    s, b = v("POST", "/invoices", {"title": "Lamps", "contact": G[G["k"]], "items": [{"product_id": prod, "qty": 10}, {"name": "Work", "price": 40}], "reference": "PO 7", "send": "link"}); i = b["invoice"]; assert s in (200, 201) and i["total"] == 1300 and i["number"] and i["reference"] == "PO 7" and i["left"] == 1300 and "/bill/" in i["url"], b
    s, b = v("POST", f"/invoices/{i['id']}/payments", {"amount": 300, "way": "Card at the desk"}); assert b["invoice"]["left"] == 1000, b; assert v("POST", f"/invoices/{i['id']}/payments", {"amount": 5000})[0] == 400; assert v("GET", f"/invoices/{i['id']}")[1]["invoice"]["paid"] == 300
    s, b = v("GET", "/invoices?status=open&limit=2"); assert len(b["invoices"]) == 2 and b["next"], b; assert v("GET", f"/invoices?after={b['next']}")[1]["invoices"][0]["id"] > b["next"]; assert v("POST", "/invoices", {"contact": "nobody@x.test", "items": []})[1]["error"]["field"] == "contact"; assert v("GET", "/quotes")[0] == 403; assert v("GET", "/invoices/999999999")[0] == 404
    assert v("POST", f"/invoices/{i['id']}/send", {"way": "email"})[0] == 200

def t_report():
    c = company(); d = c.do("GET", "/reports/invoices?range=30d"); t = d["totals"]; o = lambda q: float(sql(q)); assert t["currency"] == "USD", "in the money of the company"; rate = o("SELECT money_rate('PKR','USD')")
    assert t["n"] == o(f"SELECT count(*) FROM bills WHERE company_id={c.id} AND kind='invoice' AND status IN ('open','paid')") and abs(t["total"] - rate * o(f"SELECT coalesce(sum(total),0) FROM bills WHERE company_id={c.id} AND kind='invoice' AND status IN ('open','paid')")) < .05, t
    assert abs(sum(a["amount"] for a in d["ages"]) - t["open"]) < .05 and len(d["ages"]) == 5 and abs(sum(x["amount"] for x in d["owing"]) - t["open"]) < .05, d["ages"]; assert abs(sum(x["paid"] for x in d["series"]) - t["paid"]) < .05 and d["items"] and d["ways"], d["ways"]
    l = c.do("GET", "/bill-list"); assert sum(x["n"] for x in l["counts"]) >= len(l["rows"]) and l["currency"] == "USD"; assert G["k"] and all(x["contact"] == "Sara 1" or "Sara" in x["contact"] for x in c.do("GET", "/bill-list?q=Sara")["rows"]) and c.do("GET", "/bill-list?q=Sara")["rows"]; assert all(x["state"] in ("open", "part") for x in c.do("GET", "/bill-list?state=open")["rows"])

def t_value():
    """What a customer bought counts once: the invoice, or the deal it belongs to, or the quote."""
    c = company(); k = who(c, "Vera"); sent(c, contact_id=k, items=[L("Table", 5000)]); won = int(sql(f"SELECT id FROM stages WHERE company_id={c.id} AND kind='won' LIMIT 1")); d = c.do("POST", "/r/deals", {"title": "Chairs", "contact_id": k, "amount": 3000, "currency": "PKR", "stage_id": won})["id"]; sent(c, contact_id=k, deal_id=d, items=[L("Chairs", 3000)]); c.again()
    rate = float(sql("SELECT money_rate('PKR','USD')")); got = json.loads(sql(f"SELECT row_to_json(x) FROM contact_value x WHERE contact_id={k}")); assert got["orders"] == 2 and abs(got["spent"] - 8000 * rate) < .02, (got, rate)

def t_rights():
    """Who only sees cannot write; another company sees nothing; without the module there is nothing; erasing a person keeps the number and the sum."""
    c = company(); n = sent(c); r = c.do("POST", "/r/roles", {"name": "Reader", "permissions": ["bills.view", "contacts.view"]})["id"]; r2 = c.do("POST", "/r/roles", {"name": "Nothing", "permissions": ["contacts.view"]})["id"]
    def join(role): m = f"x{uuid.uuid4().hex[:6]}@b.test"; c.do("POST", "/r/users", {"name": "X", "email": m, "password": "First-Pass-11", "role_id": role}); s, b = http_("POST", "/api/auth/login", {"email": m, "password": "First-Pass-11"}); t = json.loads(b)["access"]; http_("POST", "/api/me/password", {"current": "First-Pass-11", "next": "My-Own-Pass-77"}, {"Authorization": "Bearer " + t}); tokens[m] = (json.loads(http_("POST", "/api/auth/login", {"email": m, "password": "My-Own-Pass-77"})[1])["access"], time.time()); return m
    a, b = join(r), join(r2); assert api(a, "GET", f"/bills/{n}")["number"]; assert api(a, "POST", f"/bills/{n}/pay", {"amount": 1}, ok=False)[0] == 403 and api(a, "POST", "/r/bills", {"title": "x"}, ok=False)[0] == 403 and api(a, "PUT", "/bill-setup", {}, ok=False)[0] == 403; assert api(b, "GET", "/bill-list", ok=False)[0] == 403 and api(b, "GET", f"/bills/{n}/file.pdf", ok=False)[0] == 403; assert "invoice" not in str(api(b, "GET", f"/contacts/{G['k']}/timeline")["kinds"])
    assert api("admin@bluebird.test", "GET", f"/bills/{n}", ok=False)[0] == 404
    k = who(c, "Erna"); m = new(c, contact_id=k, title="Erna's house", ref="Erna 7"); act(c, m, "send", way="email"); act(c, m, "pay", amount=1000); draft = new(c, contact_id=k); p = c.do("POST", "/r/bill_plans", {"title": "Erna", "contact_id": k, "items": [L("Care", 5)], "first_on": day(40)})["id"]
    x = c.do("POST", "/data-requests", {"kind": "delete", "contacts": [k], "words": "Please"}); c.do("POST", f"/data-requests/{x['id']}/erase", {"word": "DELETE", "anyway": True, "keep_stops": False, "tell": False}); wait("it is erased", lambda: sql(f"SELECT count(*) FROM contacts WHERE id={k}") == "0", 40); y = json.loads(sql(f"SELECT row_to_json(b) FROM bills b WHERE id={m}")); assert "Erna" not in json.dumps(y) and G[k] not in json.dumps(y) and y["label"] and float(y["total"]) == 1000, y; assert sql(f"SELECT (SELECT count(*) FROM bills WHERE id={draft})+(SELECT count(*) FROM bill_plans WHERE id={p})") == "0"
    api("super", "PATCH", f"/r/companies/{c.id}", {"modules": ["calls"]}); wait("the page is gone", lambda: web(c, n)[0] == 404 and c.do("GET", "/bill-list", ok=False)[0] == 403, 15); api("super", "PATCH", f"/r/companies/{c.id}", {"modules": ["crm"]}); wait("and back", lambda: web(c, n)[0] == 200, 15)

ALL_ = [t_write, t_numbers, t_email, t_sms, t_money, t_credit, t_remind, t_repeat, t_quote, t_api, t_value, t_report, t_rights]
if __name__ == "__main__":
    bad = 0; want = sys.argv[1:]
    try:
        for t in ALL_:
            if want and t.__name__[2:] not in want: continue
            a = time.time()
            try: t(); print(f"PASS {t.__name__[2:]} {time.time() - a:.0f}s", flush=True)
            except Exception: bad = 1; print("FAIL", t.__name__[2:], flush=True); traceback.print_exc()
    finally:
        if "c" in G: G["c"].__exit__()
    sys.exit(bad)
