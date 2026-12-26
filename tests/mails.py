#!/usr/bin/env python3
"""Better emails: products, columns, codes and parts for some people, pictures, the look, clicks for each place, the page in the browser, the best hour, once more, designs, the check and writing with the AI.
Needs mailmock :9600, aimock :9200. Never beside outreach.py, coupons.py, growth.py, sites.py or ai.py. Usage: python3 tests/mails.py [name ...]"""
import json, re, struct, sys, time, traceback, urllib.request, zlib
from live import api, http_, sql, wait, BASE
from mail import got, SRV
from providers import refused
from outreach import person, group, camp, go, st, rec, stats, visit, local, U, T
CO = 1
def B(t, **k): return {"type": t, **k}
def show(blocks, **k): c = k.pop("style", None); return api("admin", "POST", "/outreach-preview", {"channel": "email", "content": {"subject": "Hi", "blocks": blocks, **({"style": c} if c else {})}, **k})["html"]
def links(h): return [x.replace("&amp;", "&") for x in re.findall(r'href="([^"]+)"', h)]
ITEMS = {}
def new(q): return int(sql(q + " RETURNING id").split()[0])
def items():
    if not ITEMS:
        ITEMS["shop"] = s = api("admin", "POST", "/r/chat_shops", {"name": f"{U} mails", "platform": "list", "currency": "PKR"})["id"]
        for i, (n, cat, price, old, there) in enumerate([("Lamp", "Light", 1200, 2000, True), ("Bulb", "Light", 100, None, True), ("Torch", "Light", 700, 750, True), ("Gone lamp", "Light", 900, None, False), ("Chair", "Seats", 5000, None, True)]):
            ITEMS[n] = new(f"INSERT INTO shop_items(company_id,shop_id,external_id,name,category,price,old_price,currency,available,url) VALUES({CO},{s},'{U}-{i}','{U} {n}','{U}{cat}',{price},{old or 'NULL'},'PKR',{there},'https://shop.example.com/p/{n.split()[0].lower()}{U}')")
    return ITEMS
def looked(k, *names):
    s = sql(f"SELECT id FROM sites WHERE company_id={CO} LIMIT 1"); v = new(f"INSERT INTO visitors(company_id,site_id,key,contact_id) VALUES({CO},{s},md5(random()::text),{k})"); n = new(f"INSERT INTO visits(company_id,site_id,visitor_id,told_at) VALUES({CO},{s},{v},now())")
    for i, x in enumerate(names): sql(f"INSERT INTO site_events(company_id,site_id,visitor_id,visit_id,kind,name,item_id,at) VALUES({CO},{s},{v},{n},'product','x',{items()[x]},now()-interval '{i + 1} minutes')")
    return v

def t_parts():
    it = items(); c = U + "Light"
    h = show([B("products", **{"from": "chosen"}, ids=[it["Chair"], it["Lamp"], it["Gone lamp"]])]); assert h.index(U + " Chair") < h.index(U + " Lamp") and "Gone" not in h and "<s " in h and "2,000" in h and "PKR 1,200" in h, h
    h = show([B("products", **{"from": "cheaper"}, category=c)]); assert h.index(U + " Lamp") < h.index(U + " Torch") and U + " Bulb" not in h; h = show([B("products", **{"from": "new"}, category=c, count=2)]); assert U + " Torch" in h and U + " Bulb" in h and U + " Lamp" not in h
    k, _, _ = person(T + "p"); looked(k, "Bulb", "Chair"); see = lambda f: show([B("products", **{"from": f}, text="Buy")], contact_id=k); h = see("looked"); assert h.index(U + " Bulb") < h.index(U + " Chair") and U + " Lamp" not in h and "Buy" in h
    h = see("like"); assert U + " Lamp" in h and U + " Torch" in h and U + " Bulb" not in h and "Gone" not in h, h
    s = sql(f"SELECT id FROM sites WHERE company_id={CO} LIMIT 1"); sql(f"INSERT INTO site_sales(company_id,site_id,contact_id,number,items) VALUES({CO},{s},{k},'m{U}','[{{\"id\":\"{U}-1\",\"qty\":1}}]')"); assert U + " Bulb" not in see("looked"), "bought already"
    sql(f"INSERT INTO carts(company_id,site_id,visitor_id,contact_id,status,items,pieces) SELECT {CO},{s},id,{k},'left','[{{\"id\":\"{U}-0\",\"qty\":2}}]',2 FROM visitors WHERE contact_id={k}"); h = see("cart"); assert U + " Lamp" in h and U + " Torch" not in h
    h = show([B("products", **{"from": "new"}, category=c, count=2), B("products", **{"from": "best"}, category=c, count=2)]); assert all(h.count(f">{U} {n}<") == 1 for n in ("Torch", "Bulb", "Lamp")), "no product twice"
    p, _, _ = person(T + "p"); assert U in show([B("products", **{"from": "looked"}, category=c)], contact_id=p); assert "Your product" in show([B("products", **{"from": "new"}, category="nothing " + U)]), "the preview shows where they come"
    h = show([B("columns", cols=[{"image": "https://x.test/a.jpg", "title": "One <b>", "text": "See **this**", "word": "Go", "url": "https://x.test/1"}, {"title": "Two"}]), B("coupon", text="For you"), B("links", cols=[{"title": "Instagram", "url": "https://instagram.com/x"}]), B("image", url="https://x.test/b.jpg", text="A lamp", link="https://x.test/2")])
    assert "One &lt;b&gt;" in h and "<b>this</b>" in h and "TEST-CODE" in h and "Instagram</a>" in h and 'href="https://x.test/2"' in h and 'alt="A lamp"' in h
    h = show([B("text", text="Hi {{city | or your town}}, {{zzz | or friend}}", align="center", tint=True)], style={"accent": "#7a1fa2", "back": "#101626", "logo": "none", "font": "serif"}); assert "Hi Lahore, friend" in h and "text-align:center" in h and "background:#101626" in h and "Georgia" in h and "#e6eaf4" in h
    for x in ([B("products")], [B("nope")], [B("columns", cols=[{}] * 4)]): refused("content", "admin", "POST", "/outreach-preview", {"channel": "email", "content": {"blocks": x}})
    refused("content", "admin", "POST", "/outreach-preview", {"channel": "email", "content": {"blocks": [], "style": {"back": "red;x:url(1)"}}}); other = new("INSERT INTO contacts(company_id,name) VALUES(2,'Elsewhere')"); assert api("admin", "POST", "/outreach-preview", {"channel": "email", "content": {"blocks": []}, "contact_id": other}, ok=False)[0] >= 400; sql(f"DELETE FROM contacts WHERE id={other}")
    n = camp("email", {"subject": "x", "blocks": [B("products", **{"from": "chosen"}, ids=[])]}, segment_id=group(T + "p")); refused("blocks", "admin", "POST", f"/outreach/{n}/act/start", {})
    api("admin", "PATCH", f"/r/outreach/{n}", {"content": {"subject": "x", "blocks": [B("columns", cols=[{"title": "a", "url": "nothing"}])]}}); refused("blocks", "admin", "POST", f"/outreach/{n}/act/start", {})

def t_some():
    t = T + "s"; a, _, ea = person(t, city="Quetta"); b, _, eb = person(t); z, _, ez = person(t, tags=[t, t + "z"]); vip = api("admin", "POST", "/r/segments", {"name": U + " quetta", "match": "all", "rules": [{"field": "city", "op": "is", "value": "Quetta"}]})["id"]
    u = "https://shop.example.com/same"; bl = [B("text", text="For all"), B("text", text="Only Quetta", group=vip), B("text", text="Not Quetta", group=vip, unless=True), B("button", text="Top", url=u), B("button", text="End", url=u)]
    n = camp("email", {"subject": "Some " + U, "blocks": bl}, segment_id=group(t)); go(n); ma, mb = got(ea, "Some"), got(eb, "Some"); got(ez, "Some")
    assert "Only Quetta" in ma["html"] and "Not Quetta" not in ma["html"] and "Not Quetta" in mb["html"] and "Only Quetta" not in mb["html"] and "Only Quetta" not in mb["text"]
    # the same address in two places: each counts for itself, and each person once
    la, lb = [[x for x in links(m["html"]) if re.search(r"/e/[^/]+/\d+$", x)] for m in (ma, mb)]; assert len(la) == 2 and la[0] != la[1]; visit(local(la[1])); visit(local(la[1])); visit(local(lb[1])); visit(local(lb[0]))
    r = {x["place"]: (x["people"], x["clicks"]) for x in api("admin", "GET", f"/r/outreach_links?f.outreach_id={n}")["rows"]}; assert r == {"3": (1, 1), "4": (2, 3)}, r
    m = api("admin", "GET", f"/outreach/{n}/clicks"); assert m["sent"] == 3 and "33.3%" in m["html"] and "66.7%" in m["html"] and m["html"].index("33.3%") < m["html"].index("66.7%"), m["html"]
    # the page in the browser shows what this person got
    w = next(x for x in links(ma["html"]) if x.endswith("/view")); c, page, _ = visit(local(w)); assert c == 200 and "Only Quetta" in page and "Not Quetta" not in page; assert visit(BASE + "/e/nothing/view")[0] == 404
    # nothing for this person
    n = camp("email", {"subject": "None " + U, "blocks": [B("text", text="Only Quetta", group=vip)]}, segment_id=group(t)); go(n); wait("all are done", lambda: st(n) == "finished"); assert (rec(n, a), rec(n, b)) == ("sent", "skipped"), (rec(n, a), rec(n, b))
    api("admin", "DELETE", f"/r/segments/{vip}"); n = camp("email", {"subject": "x", "blocks": bl}, segment_id=group(t)); refused("blocks", "admin", "POST", f"/outreach/{n}/act/start", {})

def png():
    raw = b"".join(b"\0" + b"\x22\x55\xcc" * 8 for _ in range(8)); part = lambda k, d: struct.pack(">I", len(d)) + k + d + struct.pack(">I", zlib.crc32(k + d)); return b"\x89PNG\r\n\x1a\n" + part(b"IHDR", struct.pack(">IIBBBBB", 8, 8, 8, 2, 0, 0, 0)) + part(b"IDAT", zlib.compress(raw)) + part(b"IEND", b"")
def upload(data, name, mime, who="admin"):
    from live import tokens
    api(who, "GET", "/me", ok=False)
    b = b"--xx\r\nContent-Disposition: form-data; name=\"file\"; filename=\"" + name.encode() + b"\"\r\nContent-Type: " + mime.encode() + b"\r\n\r\n" + data + b"\r\n--xx--\r\n"; c, r = http_("POST", "/api/outreach-picture", b, {"Content-Type": "multipart/form-data; boundary=xx", "Authorization": "Bearer " + tokens[who][0]}); return c, json.loads(r)
def t_look():
    c, r = upload(png(), "lamp.png", "image/png"); assert c == 200 and r["url"].startswith("/m/"), r; h = show([B("image", url=r["url"], text="Blue")]); src = re.search(r'src="(http[^"]+/m/[^"]+)"', h)[1]; assert visit(local(src))[0] == 200
    assert upload(b"%PDF-1.4 x", "a.pdf", "application/pdf")[0] == 400; assert upload(png(), "x.png", "image/png", "ayesha")[0] == 403
    d = api("admin", "POST", "/r/mail_designs", {"name": U + " news", "content": {"blocks": [B("heading", text="News")], "style": {"accent": "#123456"}}})["id"]; refused("content", "admin", "PATCH", f"/r/mail_designs/{d}", {"content": {"blocks": [B("zzz")]}}); assert api("admin", "GET", f"/r/mail_designs/{d}")["content"]["style"]["accent"] == "#123456"
    assert api("ayesha", "GET", "/r/mail_designs", ok=False)[0] >= 400; api("admin", "DELETE", f"/r/mail_designs/{d}")

def t_hour():
    t = T + "h"; z = sql(f"SELECT timezone FROM companies WHERE id={CO}"); now = int(sql(f"SELECT extract(hour FROM now() AT TIME ZONE '{z}')::int")); far, here = (now + 5) % 24, now
    a, _, ea = person(t); b, _, eb = person(t); c, _, ec = person(t); old = camp("email", {"subject": "Old", "blocks": [B("text", text="x")]}, name="old", segment_id=group(t + "none"))
    for k, h in ((a, far), (b, here)):
        for d in (2, 5, 9): sql(f"INSERT INTO outreach_people(company_id,outreach_id,contact_id,turn,address,status,sent_at,opened_at) VALUES({CO},{old},{k},'{d}','x{k}','sent',now()-interval '{d} days',(date_trunc('day',now() AT TIME ZONE '{z}')-interval '{d} days'+interval '{h} hours 10 minutes') AT TIME ZONE '{z}')")
    assert sql(f"SELECT best_hour({CO},{a},'{z}'),best_hour({CO},{c},'{z}') IS NULL") == f"{far}|t"
    n = camp("email", {"subject": "Hour " + U, "blocks": [B("text", text="x")]}, segment_id=group(t), best_hour=True); go(n); got(eb, "Hour"); assert rec(n, a) == "pending" and st(n) == "running"
    assert int(sql(f"SELECT extract(hour FROM next_at AT TIME ZONE '{z}')::int FROM outreach_people WHERE outreach_id={n} AND contact_id={a}")) == far and sql(f"SELECT next_at-now() BETWEEN interval '3 hours' AND interval '6 hours' FROM outreach_people WHERE outreach_id={n} AND contact_id={a}") == "t"
    sql(f"UPDATE outreach_people SET next_at=now() WHERE outreach_id={n}"); wait("the rest", lambda: st(n) == "finished"); got(ea, "Hour")
    # never outside the hours of the campaign
    n = camp("email", {"subject": "Later " + U, "blocks": [B("text", text="x")]}, segment_id=group(t), best_hour=True, from_hour=(now + 2) % 23, to_hour=(now + 2) % 23 + 1); go(n); assert int(sql(f"SELECT extract(hour FROM next_at AT TIME ZONE '{z}')::int FROM outreach_people WHERE outreach_id={n} AND contact_id={a}")) == (now + 2) % 23; go(n, "stop")

def t_again():
    t = T + "g"; a, _, ea = person(t); b, _, eb = person(t); n = camp("email", {"subject": "First " + U, "subject_again": "Did you see it " + U, "blocks": [B("text", text="Hello")]}, segment_id=group(t), again_days=2); go(n); got(ea, "First"); got(eb, "First"); wait("the end", lambda: st(n) == "finished"); time.sleep(3)
    assert not sql(f"SELECT 1 FROM outreach WHERE again_of={n}"), "too early"; sql(f"UPDATE outreach_people SET opened_at=now() WHERE outreach_id={n} AND contact_id={a}; UPDATE outreach SET finished_at=now()-interval '3 days' WHERE id={n}")
    got(eb, "Did you see it"); m = int(sql(f"SELECT id FROM outreach WHERE again_of={n}")); wait("the end", lambda: st(m) == "finished"); assert stats(m)["total"] == 1 and not rec(m, a) and rec(m, b) == "sent"; time.sleep(3); assert sql(f"SELECT count(*) FROM outreach WHERE again_of={n}") == "1"
    r = api("admin", "GET", f"/r/outreach/{n}"); assert r["again"]["id"] == m and api("admin", "GET", f"/r/outreach/{m}")["again_of"] == n
    # by hand it is a draft first, and a campaign that was stopped is not sent once more
    n = camp("email", {"subject": "Hand " + U, "blocks": [B("text", text="Hello")]}, segment_id=group(t)); assert api("admin", "POST", f"/outreach/{n}/again", {}, ok=False)[0] >= 400; go(n); got(ea, "Hand"); got(eb, "Hand"); wait("the end", lambda: st(n) == "finished"); d = api("admin", "POST", f"/outreach/{n}/again", {})["id"]
    assert api("admin", "POST", f"/outreach/{n}/again", {})["id"] == d and st(d) == "draft" and api("admin", "GET", f"/outreach/{d}/reach")["reach"] == 2; api("admin", "PATCH", f"/r/outreach/{d}", {"content": {"subject": "Second " + U, "blocks": [B("text", text="Again")]}}); go(d); got(ea, "Second")
    n = camp("email", {"subject": "Stopped", "blocks": [B("text", text="x")]}, segment_id=group(t), again_days=1, send_at="2099-01-01T00:00:00Z"); go(n); go(n, "stop"); assert sql(f"SELECT again_days FROM outreach WHERE id={n}") == "0"
    c = api("admin", "POST", f"/outreach/{n}/copy", {})["id"]; assert sql(f"SELECT segment_id IS NOT NULL FROM outreach WHERE id={c}") == "t"

def t_check():
    chk = lambda c, **k: api("admin", "POST", "/outreach-check", {"channel": "email", "content": c, **k}); L = lambda r, v: " | ".join(x["text"] for x in r["lines"] if x["level"] == v)
    r = chk({"subject": "BUY NOW EVERYTHING MUST GO TODAY!!! Only this week in all of our many stores", "blocks": [B("image", url="https://127.0.0.1:1/x.jpg"), B("text", text="Hi {{frist_name}}"), B("button", text="Go", url=BASE + "/api/nothing-here"), B("button", text="In", url=BASE + "/sign-in")]})
    bad, warn = L(r, "bad"), L(r, "warn"); assert "{{frist_name}}" in bad and "is not there" in bad and "does not answer" in bad, r; assert "capital" in warn and "exclamation" in warn and "Phones show" in warn and "without a description" in warn and "little text" in warn and "next to the subject" in warn, r
    r = chk({"subject": "Hello {{first_name | or friend}}", "preview": "Three new lamps", "blocks": [B("text", text="We have three new lamps for you."), B("button", text="See them", url=BASE + "/sign-in")]}); assert not L(r, "bad") and not L(r, "warn") and "works" in L(r, "ok") and r["kb"] >= 1, r
    assert "Choose the coupon" in L(chk({"subject": "x", "blocks": [B("coupon")]}), "bad")

def t_write():
    w = lambda ok=True, **k: api("admin", "POST", "/outreach-write", {"do": "email", "about": "Three new brass lamps", **k}, ok=ok)
    api("super", "PUT", "/platform/ai", {"enabled": True}); items(); c = api("admin", "POST", "/r/coupons", {"name": U + " ai", "value": 12})["id"]; r = w(tone="elegant", language="Urdu", coupon_id=c, products=True); kinds = [b["type"] for b in r["blocks"]]; assert kinds == ["heading", "text", "coupon", "products", "button"] and r["subject"] and r["subject_b"] and r["blocks"][3]["from"] == "best" and r["blocks"][4]["url"].startswith("https://"), r
    show(r["blocks"]); q = json.loads(urllib.request.urlopen("http://127.0.0.1:9200/_log").read())[-1]; y = json.dumps(q); assert "12% off" in y and "calm and elegant" in y and "Language: Urdu" in y and "Never make up prices" in y, y[:900]
    assert [b["type"] for b in w()["blocks"]] == ["heading", "text", "button"]; assert w(do="sms")["text"] and w(do="text", style="shorter", about="A long text")["text"] and len(w(do="subjects")["subjects"]) >= 3
    refused("about", "admin", "POST", "/outreach-write", {"do": "email", "about": " "}); refused("do", "admin", "POST", "/outreach-write", {"do": "x", "about": "y"}); assert api("ayesha", "POST", "/outreach-write", {"do": "email", "about": "x"}, ok=False)[0] >= 400; assert sql(f"SELECT count(*)>3 FROM ai_runs WHERE purpose='marketing' AND at>now()-interval '1 minute'") == "t"

def clean():
    sql(f"DELETE FROM outreach WHERE name LIKE '{U} %'; DELETE FROM coupons WHERE name LIKE '{U} %'; DELETE FROM chat_shops WHERE name LIKE '{U} %'; DELETE FROM visitors WHERE contact_id IN (SELECT id FROM contacts WHERE tags && ARRAY(SELECT DISTINCT x FROM contacts,unnest(tags) x WHERE x LIKE '{T}%')); DELETE FROM site_sales WHERE number='m{U}'; DELETE FROM segments WHERE name LIKE '{U} %'; DELETE FROM contacts WHERE EXISTS (SELECT 1 FROM unnest(tags) x WHERE x LIKE '{T}%')")
if __name__ == "__main__":
    fails = 0; names = sys.argv[1:] or [n[2:] for n in list(globals()) if n.startswith("t_")]
    sql("DELETE FROM mail_accounts WHERE company_id=1"); api("admin", "POST", "/r/mail_accounts", {"name": "Ours", "from_email": "team@northwind.test", "main": True, **SRV})
    try:
        for n in names:
            t0 = time.time()
            try: globals()["t_" + n](); print(f"ok   {n} ({time.time() - t0:.0f}s)", flush=True)
            except Exception: fails += 1; print("FAIL " + n, flush=True); traceback.print_exc()
    finally: clean()
    sys.exit(1 if fails else 0)
