#!/usr/bin/env python3
"""Surveys, reviews and mentions: the page, asking by itself, answers in emails and messages, who is told, product reviews on the website, mentions on Instagram and Facebook, results, groups, points, rights and single modules.
Needs mailmock :9600, metamock :9100 and smsmock :9700. Never beside outreach.py, growth.py, sites.py, coupons.py, sendsafe.py, points.py or social.py. Usage: python3 tests/surveys.py [name ...]"""
import json, re, sys, time, traceback, urllib.parse
from live import BASE, api, http_, sql, wait, PORT
import mail
from mail import got, SRV
from providers import refused
from outreach import person, group, camp, go, st, visit, local, U, T
from points import Own
from meta import hook, mock, acc
PNG = bytes.fromhex("89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c6360606060000000050001a5f645400000000049454e44ae426082")
ip = [20]
def box(e): return [m for m in mail.box() if e in str(m["to"])]
def survey(who="admin", ok=True, **k): r = api(who, "POST", "/r/surveys", {"name": f"{U} survey", "kind": "recommend", "from_hour": 0, "to_hour": 24, **k}, ok=ok); return r["id"] if ok else r
def link(n, who="admin"): return urllib.parse.urlsplit(api(who, "GET", f"/surveys/{n}/results")["link"]).path
def see(p): c, b, _ = visit(BASE + p); return c, b
def fill(p, files=(), **k):
    """Sends the form as a browser does. A list is several answers to one question."""
    b = b"".join(f'--xx\r\nContent-Disposition: form-data; name="{n}"\r\n\r\n{x}\r\n'.encode() for n, v in k.items() for x in (v if isinstance(v, list) else [v]))
    for n, name, data in files: b += f'--xx\r\nContent-Disposition: form-data; name="{n}"; filename="{name}"\r\nContent-Type: image/png\r\n\r\n'.encode() + data + b"\r\n"
    import http.client; ip[0] += 1; h = http.client.HTTPConnection("127.0.0.1", PORT, source_address=(f"127.0.3.{ip[0] % 250 + 1}", 0)); h.request("POST", p, b + b"--xx--\r\n", {"Content-Type": "multipart/form-data; boundary=xx"}); r = h.getresponse()
    return r.status, r.read().decode(), r.getheader("Location") or ""
def last(n, what="*"): return sql(f"SELECT {what} FROM survey_answers WHERE survey_id={n} AND done_at IS NOT NULL ORDER BY id DESC LIMIT 1")
def row(n, k, what): return sql(f"SELECT {what} FROM survey_answers WHERE survey_id={n} AND contact_id={k} ORDER BY id DESC LIMIT 1")
def order(k, items=None, status="done", co=1): return int(sql(f"INSERT INTO chat_orders(company_id,contact_id,name,phone,items,amount,currency,status) VALUES({co},{k},'x','1','{json.dumps(items or [])}',100,'PKR','{status}') RETURNING id").split()[0])
def events(kind, key, v): return [json.loads(x) for x in sql(f"SELECT payload::text FROM webhook_deliveries WHERE event='{kind}' AND webhook_id=(SELECT id FROM webhooks WHERE name='{U} feedback') AND payload->>'{key}'='{v}' ORDER BY id").split("\n") if x]
def listen():
    if not sql(f"SELECT 1 FROM webhooks WHERE name='{U} feedback'"): api("admin", "POST", "/r/webhooks", {"name": f"{U} feedback", "url": "http://127.0.0.1:9100/open.png", "events": ["survey.answered", "review.received", "mention.received"], "enabled": True})
QS = [{"id": "a", "type": "text", "label": "What do you like?", "for": "good"}, {"id": "b", "type": "text", "label": "What went wrong?", "for": "bad", "must": True}, {"id": "c", "type": "many", "label": "Which?", "options": ["Price", "Quality <b>"]}, {"id": "d", "type": "yes", "label": "Again?"}]

def t_edit():
    """What may not be saved, and what the panel shows before anything is saved."""
    for want, k in (("questions", {"kind": "own"}), ("questions", {"questions": [{"type": "text", "label": ""}]}), ("questions", {"questions": [{"type": "magic", "label": "x"}]}), ("questions", {"questions": [{"type": "choice", "label": "x", "options": ["one"]}]}), ("questions", {"questions": [{"type": "text", "label": "x"}] * 21}),
                    ("link_url", {"link_url": "javascript:alert(1)"}), ("template_id", {"after": "ticket", "way": "whatsapp"}), ("kind", {"kind": "magic"}), ("name", {"name": ""}), ("coupon_id", {"coupon_id": 99999999})): refused(want, "admin", "POST", "/r/surveys", {"name": U, "kind": "recommend", **k})
    n = survey(questions=QS); r = api("admin", "GET", f"/r/surveys/{n}"); assert [q["id"] for q in r["questions"]] == ["a", "b", "c", "d"], r["questions"]
    own = survey(kind="own", questions=[{"id": "a", "type": "stars", "label": "How?", "for": "good"}, {"id": "a", "type": "yes", "label": "Really?"}]); q = api("admin", "GET", f"/r/surveys/{own}")["questions"]; assert q[0]["id"] == "a" != q[1]["id"] and not q[0].get("for"), q
    pv = lambda **k: api("admin", "POST", "/surveys/preview", {"kind": "recommend", "question": "", "intro": "", "thanks": "", "link_text": "", "link_url": "", "ask_who": False, "done": False, "mood": "good", "questions": QS, **k})["html"]
    h = pv(); assert "What do you like?" in h and "What went wrong?" not in h and "Quality &lt;b&gt;" in h and "recommend us" in h, h[:300]; h = pv(mood="bad", question="<i>Hey"); assert "What went wrong?" in h and "&lt;i&gt;Hey" in h
    assert "Thank you" in pv(done=True) and "Tell all" in pv(done=True, link_text="Tell all", link_url="https://x.test/") and "A product from the order" in pv(kind="review")
    assert api("admin", "GET", f"/r/surveys/{n}")["after"] == "" and sql(f"SELECT since IS NULL FROM surveys WHERE id={n}") == "t"; api("admin", "PATCH", f"/r/surveys/{n}", {"after": "ticket"}); assert sql(f"SELECT since>now()-interval '5 seconds' FROM surveys WHERE id={n}") == "t"

def t_page():
    """The open link: each kind of answer, only the questions that fit, robots, half answers and closed surveys."""
    n = survey(questions=QS, thanks="Good to hear", thanks_bad="We call you", link_url="https://reviews.test/", link_text="Tell others"); p = link(n); c, h = see(p); assert c == 200 and all(q["label"] in h for q in QS) and "script-src" not in h, c
    c, h, to = fill(p, main=10, q_a="All good\nreally", q_b="must not be kept", q_c=["Price", "Quality <b>"], q_d="yes"); assert c == 303 and to.endswith("thanks=good"), (c, h[-600:]); r = json.loads(last(n, "answers::text")); assert r == {"a": "All good\nreally", "c": ["Price", "Quality <b>"], "d": True}, r
    assert last(n, "score||mood||words||state||coalesce(contact_id::text,'-')||complete") == "10goodAll good\nreallysent-true"; c, h = see(to); assert "Good to hear" in h and "Tell others" in h
    c, h, to = fill(p, main=3); assert c == 400 and "Please answer: What went wrong?" in h, c; c, h, to = fill(p, main=3, q_b="Too late"); c, h = see(to); assert "We call you" in h and "Tell others" in h, "unhappy people get the same button"
    for bad in ({"main": 11}, {"main": ""}, {}, {"main": 9, "q_c": ["Nothing"]}, {"main": -1}): assert fill(p, **bad)[0] == 400, bad
    k = int(sql(f"SELECT count(*) FROM survey_answers WHERE survey_id={n}")); assert fill(p, main=9, _website="x")[0] == 303 and fill(p, main=9, _part=1)[0] == 204 and int(sql(f"SELECT count(*) FROM survey_answers WHERE survey_id={n}")) == k, "robots and half answers of strangers leave nothing"
    # who are you
    api("admin", "PATCH", f"/r/surveys/{n}", {"ask_who": True}); ph = "92305" + U; assert "Who are you?" in see(p)[1]; assert fill(p, main=9, name="Rana", phone="12")[0] == 400; assert fill(p, main=9, name="Rana " + U, phone="0305" + U, email=f"R{U}@x.test")[0] == 303
    who = last(n, "contact_id"); assert sql(f"SELECT name||phone_norm||email||source FROM contacts WHERE id={who}") == f"Rana {U}{ph}r{U}@x.test" + "survey", sql(f"SELECT name||phone_norm||email||source FROM contacts WHERE id={who}"); fill(p, main=8, email=f"r{U}@x.test"); assert last(n, "contact_id") == who
    fill(p, main=8); assert last(n, "contact_id") == "", "nobody has to say who they are"
    api("admin", "PATCH", f"/r/surveys/{n}", {"enabled": False}); assert see(p)[0] == 404 and fill(p, main=9)[0] == 404 and see("/survey/nothing")[0] == 404
    h = http_("GET", link(survey()))[1].decode(); assert 'nonce="' in h
    own = survey(kind="own", questions=[{"id": "a", "type": "text", "label": "Why?"}, {"id": "b", "type": "stars", "label": "How?"}, {"id": "c", "type": "choice", "label": "Which", "options": ["X", "Y"]}]); p = link(own); assert fill(p)[0] == 400; assert fill(p, q_b=1, q_c="Y")[0] == 303 and last(own, "score||mood||(answers->>'c')") == "1badY"
    assert fill(p, q_a="Only words")[0] == 303 and last(own, "coalesce(score::text,'-')||mood||words") == "-Only words"

def t_itself():
    """After an order arrived it asks by email. A look at the link saves nothing, a tap does, and unhappy customers are told about."""
    listen(); uid = sql("SELECT id FROM users WHERE email='admin@northwind.test'"); before, _, _ = person(mail=True); old = order(before); n = survey(after="delivered", wait_hours=0, questions=QS, rest_days=30, tell_id=int(uid), make_task=True, name=U + " arrived", subject="Well, {{first_name}}?")
    (a, _, ea), (b, _, eb), (d, _, ed) = person(), person(), person(); (z, _, _) = person(mail=False); sql(f"UPDATE contacts SET email_off_at=now() WHERE id={b}"); [order(x) for x in (a, b, z)]; new = order(d, status="new")
    m = got(ea, "Well, Omar?", 60); wait("the others", lambda: row(n, z, "state") == "skipped" and row(n, b, "state") == "skipped", 45); assert row(n, b, "why") == "Wants no messages this way" and row(n, z, "why") == "Has no email address" and not row(n, before, "1") and not row(n, d, "1")
    l = [x.replace("&amp;", "&") for x in re.findall(r'href="([^"]+/survey/[^"]+)"', m["html"])]; assert len(l) == 11 and l[3].endswith("?a=3") and "recommend us" in m["html"], l; assert any(x.lower() == "list-unsubscribe" for x in m["head"])
    p = urllib.parse.urlsplit(local(l[3])).path; assert visit(local(l[3]))[0] == 200 and row(n, a, "coalesce(score::text,'-')||(opened_at IS NOT NULL)||(done_at IS NULL)") == "-truetrue", "mail programs open links too"
    assert 'value="3" required checked' in visit(local(l[3]))[1]; assert fill(p, main=3, _part=1)[0] == 204 and row(n, a, "score||mood||complete||told") == "3badfalsefalse"
    assert fill(p, main=2, q_b="Two days late")[0] == 303 and row(n, a, "score||''||complete||told") == "2truetrue"; c, h = see(p); assert "Thank you" in h and fill(p, main=10)[0] == 200 and row(n, a, "score") == "2", "once is once"
    e = events("survey.answered", "contact_id", a); assert len(e) == 1 and (e[0]["score"], e[0]["mood"], e[0]["text"], e[0]["kind"]) == (2, "bad", "Two days late", "recommend"), e
    wait("the task", lambda: sql(f"SELECT title||'|'||notes||'|'||assignee_id FROM tasks WHERE contact_id={a}") == f"{sql(f'SELECT name FROM contacts WHERE id={a}')} is not happy: call back|Two days late|{uid}"); assert "Two days late" in str(got("admin@northwind.test", "is not happy"))
    order(a); sql(f"UPDATE chat_orders SET status='done' WHERE id={new}"); got(ed, "Well", 45); time.sleep(3); assert sql(f"SELECT count(*) FROM survey_answers WHERE survey_id={n} AND contact_id={a}") == "1", "nobody is asked twice in a month"
    # half an answer counts after a while, and a reminder goes to those who said nothing
    dp = "/survey/" + row(n, d, "code"); fill(dp, main=9, _part=1); sql(f"UPDATE survey_answers SET done_at=now()-interval '11 minutes' WHERE survey_id={n} AND contact_id={d}"); wait("the half answer", lambda: len(events("survey.answered", "contact_id", d)) == 1, 45); assert fill(dp, main=9, q_a="And more")[0] == 303 and len(events("survey.answered", "contact_id", d)) == 1
    api("admin", "PATCH", f"/r/surveys/{n}", {"remind_days": 2}); (r, _, er) = person(); order(r); got(er, "Well", 45); sql(f"UPDATE survey_answers SET sent_at=now()-interval '50 hours' WHERE survey_id={n} AND contact_id={r}"); got(er, "Reminder: Well", 45); time.sleep(22); assert len([m for m in box(er) if "Reminder" in m["head"]["Subject"]]) == 1 and len([m for m in box(ea) if "Well" in m["head"]["Subject"]]) == 1, [(m["head"]["Subject"], m["at"] if "at" in m else "") for m in box(er) + box(ea)]
    t = person(); x = survey(after="ticket", wait_hours=5, share=100, name=U + " ticket"); k = api("admin", "POST", "/r/tickets", {"contact_id": t[0], "subject": "Lamp"})["id"]; api("admin", "PATCH", f"/r/tickets/{k}", {"status": "resolved", "assignee_id": int(uid)}); wait("the plan", lambda: row(x, t[0], "state") == "waiting", 45)
    assert row(x, t[0], f"user_id={uid} AND send_at>now()+interval '4 hours'") == "t"; api("admin", "PATCH", f"/r/surveys/{x}", {"enabled": False}); api("admin", "PATCH", f"/r/surveys/{n}", {"enabled": False})

def t_message():
    """The question inside a campaign, and links in texts, automations and series: everybody has an own page."""
    from outreach import sms_ready, texts
    n = survey(questions=QS, name=U + " mail"); t = T + "sv"; (a, pa, ea), (b, pb, eb) = person(t), person(t); body = {"subject": "Ask " + U, "blocks": [{"type": "text", "text": "Hello {{first_name}}"}, {"type": "survey", "survey": n}, {"type": "button", "text": "Say it", "url": "{{survey_%d}}" % n}]}
    v = api("admin", "POST", "/outreach-preview", {"channel": "email", "content": body}); assert "recommend us" in v["html"] and "/survey/" not in v["html"].replace(link(n), ""), "a preview makes no page for anybody"; assert sql(f"SELECT count(*) FROM survey_answers WHERE survey_id={n}") == "0"
    c = camp("email", body, segment_id=group(t)); go(c); ma, mb = got(ea, "Ask"), got(eb, "Ask"); f = lambda m: {urllib.parse.urlsplit(x.replace("&amp;", "&")).path for x in re.findall(r'href="([^"]+/survey/[^"]+)"', m["html"])}; la, lb = f(ma), f(mb); assert len(la) == len(lb) == 1 and la != lb, (la, lb)
    p = la.pop(); assert fill(p, main=9)[0] == 303 and row(n, a, "score||source") == "9campaign"; btn = next(x.replace("&amp;", "&") for x in re.findall(r'href="([^"]+)"', ma["html"]) if re.search(r"/e/[^/]+/\d+$", x)); code, _, to = visit(local(btn)); assert code == 302 and to.endswith(p), (code, to)
    for bad in ({"type": "survey"}, {"type": "survey", "survey": 99999999}): x = camp("email", {"subject": "x", "blocks": [{"type": "text", "text": "x"}, bad]}, segment_id=group(t)); refused("blocks", "admin", "POST", f"/outreach/{x}/act/start", {})
    off = survey(enabled=False); x = camp("email", {"subject": "x", "blocks": [{"type": "text", "text": "x"}, {"type": "survey", "survey": off}]}, segment_id=group(t)); refused("blocks", "admin", "POST", f"/outreach/{x}/act/start", {})
    sms_ready(); s = camp("sms", {"text": "Tell us: {{survey_%d}}" % n}, segment_id=group(t)); go(s); w = wait("the text", lambda: next((x["text"] for x in texts(pb) if "/survey/" in x["text"] or "Tell us" in x["text"]), None)); assert "/survey/" in w and "{{" not in w, w
    z = api("admin", "POST", "/r/automations", {"name": U + " ask", "event": "ticket.created", "conditions": [], "actions": [{"type": "send_email", "to": "contact", "subject": "How was it " + U, "text": "Say it here: {{survey_%d}}" % n}]})["id"]; d, _, ed = person(); api("admin", "POST", "/r/tickets", {"contact_id": d, "subject": "x"})
    m = got(ed, "How was it"); l = re.search(r"/survey/\S+?(?=[\s\"<])", m["html"]).group(0); assert fill(l, main=2, q_b="Bad")[0] == 303 and row(n, d, "score||source") == "2automation"; api("admin", "DELETE", f"/r/automations/{z}")
    q = api("admin", "POST", "/r/sequences", {"name": U + " asks", "enabled": True, "start_on": "event", "event": "ticket.created", "from_hour": 0, "to_hour": 24, "steps": [{"type": "send_email", "to": "contact", "subject": "Series " + U, "text": "Here: {{survey_%d}}" % n, "wait": 0, "unit": "minutes"}]})["id"]; g, _, eg = person(); api("admin", "POST", "/r/tickets", {"contact_id": g, "subject": "x"}); assert "/survey/" in got(eg, "Series", 60)["html"] and sql(f"SELECT string_agg(source,',') FROM survey_answers WHERE survey_id={n} AND contact_id={g}") == "series"; api("admin", "PATCH", f"/r/sequences/{q}", {"enabled": False})
    # by hand
    h, _, eh = person(); assert api("admin", "POST", f"/surveys/{n}/ask", {"contact_id": h})["state"] == "sent"; got(eh, "What do you think?"); i, _, _ = person(mail=False); c, e = api("admin", "POST", f"/surveys/{n}/ask", {"contact_id": i}, ok=False); assert c == 409 and "email address" in str(e) and not row(n, i, "1"); assert api("admin", "POST", f"/surveys/{n}/ask", {"contact_id": 99999999}, ok=False)[0] == 400

def t_review():
    """Each product of the order gets its own stars and pictures. The website shows what the team lets through, and bad ones cannot be hidden for being bad."""
    from sites import site
    pub = site(); listen(); shop_ = sql(f"INSERT INTO chat_shops(company_id,name,platform) VALUES(1,'{U} rv','list') RETURNING id").split()[0]; it = {k: int(sql(f"INSERT INTO shop_items(company_id,shop_id,external_id,name,sku,price,currency,url) VALUES(1,{shop_},'{k}{U}','{k} {U}','S{k}{U}',100,'PKR','https://shop{U}.test/p/{k}') RETURNING id").split()[0]) for k in ("Oslo", "Bergen")}
    n = survey(kind="review", after="delivered", wait_hours=0, name=U + " reviews"); k, _, e = person(); order(k, [{"id": "Oslo" + U, "name": "Oslo " + U, "qty": 1}, {"id": "SBergen" + U, "name": "Other words", "qty": 2}, {"id": "gone", "name": "Old thing " + U, "qty": 1}])
    m = got(e, "What do you think?", 60); p = urllib.parse.urlsplit(re.search(r'href="([^"]+/survey/[^"]+)"', m["html"]).group(1)).path; h = see(p)[1]; assert all(x in h for x in ("Oslo " + U, "Bergen " + U, "Old thing " + U, "And our shop?")) and h.index("Oslo") < h.index("Bergen"), h[:400]
    assert fill(p, stars_p0="", stars_shop="")[0] == 400 and fill(p, text_p0="No stars")[0] == 400 and fill(p, stars_p0=6)[0] == 400 and fill(p, [("files_p0", "x.png", b"<svg onload=1>")], stars_p0=5)[0] == 400 and fill(p, [("files_p0", "x.png", PNG)] * 5, stars_p0=5)[0] == 400
    assert not sql(f"SELECT 1 FROM reviews WHERE contact_id={k}"); assert fill(p, [("files_p0", "x.png", PNG)], stars_p0=5, text_p0="Great <b>sofa", stars_p1=1, text_p1="Broke", name="Rana Test")[0] == 303 and row(n, k, "score||mood||complete") == "1badtrue"
    r = {x["product"]: x for x in api("admin", "GET", f"/r/reviews?f.contact_id={k}")["rows"]}; o, b = r["Oslo " + U], r["Bergen " + U]; assert (o["item_id"], o["stars"], o["name"], o["status"], o["bought"], len(o["files"])) == (it["Oslo"], 5, "Rana T.", "waiting", True, 1) and b["item_id"] == it["Bergen"], o
    assert len(events("review.received", "contact_id", k)) == 2 and events("review.received", "contact_id", k)[0]["product"] == "Oslo " + U; w = lambda q: json.loads(http_("GET", f"/w/{pub}/reviews?" + q)[1]); u = lambda x: "p=&u=" + urllib.parse.quote(f"https://shop{U}.test/p/{x}?a=1"); assert w(u("Oslo"))["totals"]["n"] == 0
    a = lambda x, act, ok=True, **d: api("admin", "POST", f"/reviews/{x['id']}/{act}", d, ok=ok); a(o, "show"); a(b, "show"); d = w(u("Oslo")); assert d["totals"]["n"] == 1 and d["totals"]["stars"] == 5 and d["rows"][0]["text"] == "Great <b>sofa" and d["rows"][0]["bought"] and "contact" not in str(d), d
    c, raw, _ = visit(local(d["rows"][0]["pictures"][0])); assert c == 200 and raw[1:4] == "PNG"; assert w("p=Bergen" + U)["rows"][0]["stars"] == 1 and w("n=" + urllib.parse.quote("bergen " + U))["totals"]["n"] == 1 and w("p=nothing" + U)["totals"]["n"] == 0 and w("")["totals"]["n"] == 0
    a(b, "reply", text=" Sorry, a new one is on its way. "); assert w("p=Bergen" + U)["rows"][0]["reply"] == "Sorry, a new one is on its way."; assert a(b, "hide", ok=False)[0] == 400 and a(b, "hide", ok=False, why="It is bad")[0] == 400; a(b, "hide", why="insult"); assert w("p=Bergen" + U)["totals"]["n"] == 0 and api("admin", "GET", f"/r/reviews/{b['id']}")["why"] == "Insults or hate"
    s = api("admin", "GET", "/reviews/summary"); assert s["totals"]["hidden"] >= 1 and [x["name"] for x in s["stars"]] == [5, 4, 3, 2, 1] and any(x["id"] == n for x in s["asking"]), s; assert api("admin", "DELETE", f"/r/reviews/{b['id']}", ok=False)[0] >= 400 and api("admin", "PATCH", f"/r/reviews/{b['id']}", {"stars": 5}, ok=False)[0] != 200 or api("admin", "GET", f"/r/reviews/{b['id']}")["stars"] == 1
    api("admin", "PATCH", f"/r/surveys/{n}", {"auto_show": True, "after": ""}); q = link(n); assert fill(q, stars_shop=4, text_shop="Nice " + U, name="Sara")[0] == 303; assert any(x["text"] == "Nice " + U and not x["bought"] and x["name"] == "Sara" for x in w("p=shop")["rows"]) and w("p=all")["totals"]["n"] >= 2
    assert w("p=" + urllib.parse.quote("x' OR '1'='1"))["totals"]["n"] == 0 and http_("GET", "/w/nothing/reviews")[0] == 404 and b"data-sy-reviews" in http_("GET", "/w/reviews.js")[1] and http_("GET", f"/w/{pub}.js")[0] == 200
    sql(f"DELETE FROM shop_items WHERE shop_id={shop_}"); assert api("admin", "GET", f"/r/reviews/{o['id']}")["product"] == "Oslo " + U

def t_mention():
    """Instagram sends only numbers, the words are fetched. Tagged pictures and ratings are looked for."""
    listen(); fb, ig = int(acc["facebook"][0]), int(acc["instagram"][0]); x = str(time.time_ns())[-12:-1] + "7"; at = lambda f, v, ch="instagram", i="4000001": hook(ch, {"object": "instagram" if ch == "instagram" else "page", "entry": [{"id": i, "changes": [{"field": f, "value": v}]}]})
    one = lambda **w: (api("ayesha", "GET", "/r/mentions?size=100&" + "&".join(f"f.{a}={b}" for a, b in w.items()))["rows"] or [None])
    assert at("mentions", {"media_id": x}) == 200 and at("mentions", {"media_id": x, "comment_id": x[1:]}) == 200 and at("mentions", {"media_id": x}) == 200 and at("mentions", {"media_id": "1),x{y}"}) == 200
    r = [m for m in one() if x in m["text"]]; assert sorted(m["kind"] for m in [m for m in one() if x[1:] in m["text"]]) == ["comment", "post"], r; post = r[0]; com = next(m for m in one(kind="comment") if x[1:] in m["text"]); assert (post["name"], post["likes"], post["channel"], post["state"]) == ("homeideas", 34, "instagram", "open") and com["name"] == "sana.home" and post["image"], (post, com)
    assert len(events("mention.received", "mention_id", post["id"])) == 1; at("mentions", {"media_id": x[:-3] + "000"}); assert sql(f"SELECT text='' FROM mentions WHERE media_id='{x[:-3]}000'") == "t", "of a private account we only know that it is there"
    n = len(mock("/_log")); api("ayesha", "POST", f"/mentions/{com['id']}/reply", {"text": " Yes, in oak too. "}); c = [q for q in mock("/_log")[n:] if q["path"] == "4000001/mentions"]; assert c[0]["body"] == {"media_id": x, "comment_id": x[1:], "message": "Yes, in oak too."}, c
    assert sql(f"SELECT state||reply FROM mentions WHERE id={com['id']}") == "doneYes, in oak too." and api("ayesha", "POST", f"/mentions/{com['id']}/reply", {"text": "Again"}, ok=False)[0] == 409 and api("ayesha", "POST", f"/mentions/{post['id']}/reply", {"text": " "}, ok=False)[0] == 400
    assert at("mention", {"item": "post", "post_id": "88_" + x, "message": "Who knows Northwind? " + x, "sender_name": "Lahore Homes", "verb": "add"}, "facebook", "3000001") == 200; f = next(m for m in one(channel="facebook") + one() if m and m["text"].endswith(x) and m["channel"] == "facebook"); n = len(mock("/_log")); api("ayesha", "POST", f"/mentions/{f['id']}/reply", {"text": "We do"}); assert mock("/_log")[n:][-1]["path"] == f"88_{x}/comments"
    # what nobody tells us: pictures with a tag, and recommendations of the page
    now = time.strftime("%Y-%m-%dT%H:%M:%S+0000", time.gmtime()); mock("/_tag", {"id": "9" + x, "username": "miral", "caption": "Room " + x, "permalink": "https://www.instagram.com/p/z", "media_url": "https://cdn.test/v.mp4", "thumbnail_url": "https://cdn.test/t.jpg", "media_type": "VIDEO", "timestamp": now, "like_count": 1, "comments_count": 0})
    for t, k in (("positive", "Love it "), ("negative", "Never again ")): mock("/_rate", {"created_time": now, "recommendation_type": t, "review_text": k + x, "reviewer": {"id": "5", "name": "Kashif Mehmood"}, "open_graph_story": {"id": t + x}})
    assert api("ayesha", "POST", "/mentions/look", {})["problems"] == []; api("ayesha", "POST", "/mentions/look", {}); t = one(kind="tag")[0]; assert t["text"] == "Room " + x and t["image"].endswith("t.jpg") and sql(f"SELECT count(*) FROM mentions WHERE media_id='9{x}'") == "1"; assert api("ayesha", "POST", f"/mentions/{t['id']}/reply", {"text": "x"}, ok=False)[0] == 409
    assert sql(f"SELECT string_agg(stars||source||status,' ' ORDER BY stars) FROM reviews WHERE text LIKE '%{x}'") == "1facebookshown 5facebookshown"; api("ayesha", "PATCH", f"/r/mentions/{t['id']}", {"state": "done"}); assert api("ayesha", "PATCH", f"/r/mentions/{t['id']}", {"text": "x"}, ok=False) and sql(f"SELECT state||text FROM mentions WHERE id={t['id']}") == "doneRoom " + x
    mock("/_fail", {"ratings": 1, "narrow": 1})
    try: p = api("ayesha", "POST", "/mentions/look", {})["problems"]; assert len(p) == 1 and "Facebook" in p[0], p; assert api("admin", "POST", f"/meta/accounts/{fb}/check")["subscribed"], "an app without these rights keeps the rest"
    finally: mock("/_fail", {"ratings": 0, "narrow": 0})
    assert api("admin", "POST", f"/meta/accounts/{fb}/check")["subscribed"] and "mention,ratings" in mock("/_log")[-1]["query"]["subscribed_fields"]

def t_result():
    """The numbers, the report, customer groups, points, the history of a contact and joining two contacts."""
    with Own("crm", "outreach") as c:
        n = survey(c.me, questions=QS); p = link(n, c.me); ks = [c.one() for _ in range(6)]; us = sql(f"SELECT id FROM users WHERE company_id={c.id} LIMIT 1")
        for k, s, m in zip(ks, (10, 9, 9, 8, 3, 0), ("good",) * 3 + ("mid", "bad", "bad")): sql(f"INSERT INTO survey_answers(company_id,survey_id,contact_id,code,source,user_id,state,sent_at,done_at,complete,told,score,mood,answers,words) VALUES({c.id},{n},{k},'{c.id}x{k}','itself',{us},'sent',now(),now()-interval '1 minute',true,true,{s},'{m}','{{\"c\":[\"Price\"],\"d\":true,\"a\":\"w{s}\"}}','w{s}')")
        for i in range(4): sql(f"INSERT INTO survey_answers(company_id,survey_id,contact_id,code,source,state,sent_at) VALUES({c.id},{n},{ks[0]},'{c.id}y{i}','itself','sent',now())")
        d = c.do("GET", f"/surveys/{n}/results"); t = d["totals"]; assert (t["answers"], t["asked"], t["asked_done"], t["good"], t["mid"], t["bad"], t["open"], t["score"]) == (6, 10, 6, 3, 1, 2, 2, 17) and abs(t["average"] - 6.5) < .01, t; assert [x["name"] for x in d["scale"]] == [0, 3, 8, 9, 10] and d["people"][0]["score"] == 17
        q = {x["id"]: x["rows"] for x in d["questions"]}; assert q["c"] == [{"name": "Price", "n": 6}] and q["d"] == [{"name": "Yes", "n": 6}] and len(q["a"]) == 6 and q["b"] == [], q; l = c.do("GET", "/r/surveys")["rows"][0]["results"]; assert (l["answers"], l["good"], l["asked"]) == (6, 3, 10), l
        r = c.do("GET", "/reports/feedback?range=7d"); assert (r["totals"]["answers"], r["totals"]["nps"], r["totals"]["asked"], r["totals"]["bad"]) == (6, 17, 10, 2) and r["rows"][0]["score"] == 17 and sum(x["good"] for x in r["series"]) == 3 and r["people"][0]["n"] == 6, r["totals"]
        g = lambda op, v="0", f="feedback": c.do("POST", "/segments/preview", {"match": "all", "rules": [{"field": f, "op": op, "value": v}]})["people"]; assert (g("good"), g("mid"), g("bad"), g("any"), g("none"), g("bad", str(n)), g("bad", "99999999")) == (3, 1, 2, 6, 0, 2, 0); more = c.one(); assert g("none") == 1 and g("any", f="review") == 0 and g("none", f="review") == 7
        a = sql(f"SELECT id FROM survey_answers WHERE contact_id={ks[5]} AND done_at IS NOT NULL"); c.do("POST", f"/survey-answers/{a}/done", {"done": True, "note": "Called"}); assert c.do("GET", f"/r/survey_answers/{a}")["handled_name"] and c.do("GET", f"/surveys/{n}/results")["totals"]["open"] == 1; c.do("POST", f"/survey-answers/{a}/done", {"done": False}); assert c.do("GET", f"/r/survey_answers/{a}")["note"] == "Called"
        x = [i for i in c.do("GET", f"/contacts/{ks[0]}/timeline")["items"] if i["type"] == "survey"]; assert len(x) == 1 and x[0]["a"] == "good" and "w10" in x[0]["text"], x
        c.rule(kind="does", act="survey", points=5); c.rule(kind="does", act="unhappy", points=-3); c.rule(kind="does", act="happy", points=10); c.again(); assert (c.p(ks[0]), c.p(ks[5]), c.p(ks[3])) == (15, 2, 5) or c.p(ks[0]) == 15 and c.p(ks[3]) == 5, [c.p(k) for k in ks]
        sql(f"INSERT INTO reviews(company_id,contact_id,stars) VALUES({c.id},{ks[1]},4)"); assert g("good", f="review") == 1; c.do("POST", "/contacts/merge", {"keep": ks[0], "drop": ks[1]}); assert sql(f"SELECT count(*) FROM survey_answers WHERE contact_id={ks[0]} AND done_at IS NOT NULL") == "2" and sql(f"SELECT contact_id FROM reviews WHERE company_id={c.id}") == str(ks[0])
        assert c.do("POST", f"/surveys/{n}/sum-up", {}, ok=False)[0] == 409; c.do("DELETE", f"/r/surveys/{n}"); assert sql(f"SELECT count(*) FROM survey_answers WHERE company_id={c.id}") == "0"

def t_gift():
    """Everybody who answers gets the coupon, happy or not, and the same one when the page is opened again."""
    k = api("admin", "POST", "/r/coupons", {"name": U + " thanks", "kind": "personal", "worth": "percent", "value": 10, "days": 7})["id"]; n = survey(coupon_id=k); a, _, _ = person(); b, _, _ = person(); codes = []
    for x, s in ((a, 0), (b, 10)):
        api("admin", "POST", f"/surveys/{n}/ask", {"contact_id": x}); p = "/survey/" + row(n, x, "code"); assert fill(p, main=s)[0] == 303; code = sql(f"SELECT code FROM coupon_codes WHERE coupon_id={k} AND contact_id={x}") or (see(p), sql(f"SELECT code FROM coupon_codes WHERE coupon_id={k} AND contact_id={x}"))[1]; h = see(p)[1]; assert code and code in h and "10% off" in h, h[-900:]; codes.append(code)
        sql(f"UPDATE coupon_codes SET used_at=now() WHERE coupon_id={k} AND contact_id={x}"); assert code in see(p)[1]
    assert codes[0] != codes[1] and sql(f"SELECT count(*) FROM coupon_codes WHERE coupon_id={k}") == "2"
    assert "% off" not in see(fill(link(n), main=9)[2])[1], "a stranger gets none"

def t_rights():
    """Agents look and do not change, other companies see nothing, and the pages work with one module alone."""
    n = survey(); assert api("hamza", "POST", "/r/surveys", {"name": "x", "kind": "recommend"}, ok=False)[0] == 403 and api("hamza", "DELETE", f"/r/surveys/{n}", ok=False)[0] == 403 and api("hamza", "POST", f"/surveys/{n}/ask", {"contact_id": 1}, ok=False)[0] == 403
    a, _, _ = person(); api("admin", "POST", f"/surveys/{n}/ask", {"contact_id": a}); q = row(n, a, "id"); fill("/survey/" + row(n, a, "code"), main=1)
    rv = sql("INSERT INTO reviews(company_id,stars) VALUES(1,3) RETURNING id").split()[0]
    with Own("outreach") as c:
        for m, p, b in (("GET", f"/surveys/{n}/results", None), ("GET", f"/r/surveys/{n}", None), ("GET", f"/r/survey_answers/{q}", None), ("POST", f"/survey-answers/{q}/done", {"done": True}), ("POST", f"/surveys/{n}/ask", {"contact_id": a}), ("POST", f"/reviews/{rv}/show", {}), ("POST", f"/reviews/{rv}/reply", {"text": "x"}), ("GET", f"/r/reviews/{rv}", None)): assert c.do(m, p, b, ok=False)[0] == 404, (m, p)
        menu = {x["key"] for x in c.do("GET", "/me")["menu"]}; assert {"surveys", "survey-answers", "shop-reviews", "r-feedback"} <= menu and "mentions" not in menu, menu; s = survey(c.me); assert fill(link(s, c.me), main=9)[0] == 303 and c.do("GET", f"/surveys/{s}/results")["totals"]["answers"] == 1; refused("coupon_id", c.me, "POST", "/r/surveys", {"name": "x", "kind": "recommend", "coupon_id": int(sql("SELECT min(id) FROM coupons WHERE company_id=1"))})
        code = link(s, c.me); api("super", "PATCH", f"/r/companies/{c.id}", {"status": "suspended"}); assert see(code)[0] == 404
    with Own("meta") as c: menu = {x["key"] for x in c.do("GET", "/me")["menu"]}; assert {"surveys", "shop-reviews", "mentions"} <= menu; s = survey(c.me); assert fill(link(s, c.me), main=9)[0] == 303 and c.do("GET", "/r/mentions")["rows"] == [] and c.do("POST", "/mentions/look", {})["problems"] == []
    with Own("crm") as c: menu = {x["key"] for x in c.do("GET", "/me")["menu"]}; assert not {"surveys", "shop-reviews", "mentions", "r-feedback"} & menu and c.do("GET", "/reviews/summary", ok=False)[0] == 403 and c.do("GET", "/r/surveys", ok=False)[0] in (403, 404)

if __name__ == "__main__":
    api("admin", "GET", "/me"); own = None if sql("SELECT 1 FROM mail_accounts WHERE company_id=1 AND enabled") else api("admin", "POST", "/r/mail_accounts", {"name": "Northwind", "from_name": "Northwind Home", "from_email": "hello@northwind.test", **SRV})["id"]
    names = sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_")]; bad = 0
    for x in names:
        t0 = time.time()
        try: globals()["t_" + x](); print("PASS", x, f"{time.time() - t0:.0f}s", flush=True)
        except Exception: bad += 1; print("FAIL", x, flush=True); traceback.print_exc()
    sql(f"UPDATE surveys SET enabled=false WHERE company_id=1 AND name LIKE '{U}%'")
    if own: sql(f"DELETE FROM mail_accounts WHERE id={own}")
    sys.exit(bad)
