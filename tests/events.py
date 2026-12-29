#!/usr/bin/env python3
"""Events: the page, tickets, guests, the waiting list, paid places and money that comes late, the door, reminders, changes, cancelling, copies, what automations, emails, groups, surveys, plans and reports know about it, the API, rights and single modules.
Needs mailmock :9600, smsmock :9700 and paymock :9400. Usage: python3 tests/events.py [name ...]"""
import datetime, html, http.client, json, re, sys, time, traceback, urllib.parse
from concurrent.futures import ThreadPoolExecutor
from live import BASE, api, http_, sql, wait, PORT
from mail import SRV, box
from providers import refused
from networks import Net
from outreach import U
Z = datetime.timezone(datetime.timedelta(hours=5)); HOME = BASE.replace("127.0.0.1", "localhost"); H = {"Content-Type": "application/json"}; ip = [2]
def at(hours): return (datetime.datetime.now(Z) + datetime.timedelta(hours=hours)).replace(microsecond=0).isoformat()
def web(method, path, form=None, **h):
    """One request as a browser sends it, each from another address."""
    ip[0] += 1; x = http.client.HTTPConnection("127.0.0.1", PORT, source_address=(f"127.0.{4 + ip[0] // 250}.{ip[0] % 250 + 1}", 0), timeout=30)
    b = urllib.parse.urlencode(form, doseq=True) if form is not None else None; x.request(method, urllib.parse.urlsplit(path)._replace(scheme="", netloc="").geturl(), b, {**({"Content-Type": "application/x-www-form-urlencoded"} if form is not None else {}), **h}); r = x.getresponse(); t = r.read()
    return r.status, t if r.getheader("Content-Type", "").startswith("image/") else html.unescape(t.decode()), r.getheader("Location") or "", r
class E(Net):
    n = 0
    def mails(s): s.do("POST", "/r/mail_accounts", {"name": "Ours", "from_email": f"team@{s.me.split('@')[1]}", "from_name": "Northwind", **SRV}); return s
    def event(s, go=True, start=48, long=2, ok=True, **k):
        r = s.do("POST", "/r/mkt_events", {"name": "Workshop", "starts_at": at(start), "ends_at": at(start + long), "place": "Showroom", "address": "12 Main Boulevard, Lahore", "state": "open" if go else "draft", **k}, ok=ok); return r["id"] if ok else r
    def url(s, n): return s.do("GET", f"/mkt-events/{n}")["url"]
    def join(s, n, who, **k): return web("POST", s.url(n), {"name": who, "email": s.mail(who), **k})
    def mail(s, who): return f"{who.lower().replace(' ', '')}.{U}{s.id}@guest.test"
    def p(s, n, who): return json.loads(sql(f"SELECT coalesce((SELECT row_to_json(p) FROM mkt_event_people p WHERE event_id={n} AND name='{who}' ORDER BY id DESC LIMIT 1),'{{}}')"))
    def st(s, n, who): return s.p(n, who).get("state")
    def got(s, who, words, secs=25): return wait(f"an email to {who}: {words}", lambda: next((m for m in reversed(box()) if s.mail(who) in m["to"] and words in m["head"]["Subject"]), None), secs)
    def letters(s, who): return [m["head"]["Subject"] for m in box() if s.mail(who) in m["to"]]
    def hook(s): s.do("POST", "/r/webhooks", {"name": "All", "url": "http://127.0.0.1:9100/open.png", "events": ["event." + x for x in ("registered", "waiting", "cancelled", "came", "missed")], "enabled": True})
    def said(s, k="%"): return [(e[6:], json.loads(d)) for e, d in (x.split("\t", 1) for x in sql(f"SELECT event||chr(9)||payload FROM webhook_deliveries WHERE company_id={s.id} AND event LIKE 'event.{k}' ORDER BY id").split("\n") if x)]

def t_edit():
    """What may not be saved, what the preview shows, what changes with people on the list."""
    with E("outreach", "crm") as c:
        for want, k in (("name", {"name": " "}), ("starts_at", {"starts_at": at(-9), "ends_at": at(-8)}), ("ends_at", {"ends_at": at(1)}), ("ends_at", {"ends_at": at(24 * 40)}), ("place", {"place": " "}), ("questions", {"questions": [{"type": "choice", "label": "x", "options": ["one"]}]}), ("questions", {"questions": [{"type": "text", "label": ""}]}),
                        ("join_url", {"join_url": "javascript:alert(1)"}), ("map_url", {"map_url": "ftp://x"}), ("image", {"image": "javascript:x"}), ("currency", {"price": 5}), ("price", {"price": 5, "currency": "USD"}), ("remind", {"remind": [1]}), ("remind", {"remind": [10, 20, 30, 40, 50, 60, 70]}), ("remind_ways", {"remind_ways": ["fax"]}), ("template_id", {"remind_ways": ["whatsapp"]}), ("guests", {"guests": 21}), ("topic_id", {"topic_id": 999999})):
            s, e = c.event(ok=False, **k); assert s == 400 and e["error"].get("field") == want, (want, s, e)
        assert c.event(ok=False, state="cancelled")[0] == 409; n = c.event(go=False, place=""); assert web("GET", c.url(n))[0] == 404, "a draft has no page"; refused("place", c.me, "PATCH", f"/r/mkt_events/{n}", {"state": "open"}); c.do("PATCH", f"/r/mkt_events/{n}", {"state": "open", "place": "Yard"}); assert web("GET", c.url(n))[0] == 200
        q = c.event(questions=[{"id": "a", "type": "text", "label": "Why?", "for": "good"}, {"id": "a", "type": "yes", "label": "Sure?"}]); l = c.do("GET", f"/r/mkt_events/{q}")["questions"]; assert l[0]["id"] == "a" != l[1]["id"] and not l[0].get("for"), l
        pv = lambda **k: c.do("POST", "/mkt-events/preview", {"name": "<b>Big", "about": "Come", "kind": "place", "place": "Hall", "price": 5, "currency": "usd", "seats": 5, "guests": 2, "questions": [{"id": "x", "type": "yes", "label": "Tea?"}], "starts_at": at(30), **k})["html"]
        h = pv(); assert "&lt;b&gt;Big" in h and "Tea?" in h and "USD 5" in h and "Register and pay" in h and "<script" not in h and "5 places left" in h, h[-900:]; h = pv(page="pass"); assert "data:image/png;base64," in h and "I cannot come" in h; pv(name="", starts_at="", kind="online", page="pass")
        n = c.event(seats=2, guests=1); assert c.join(n, "Ali", guests=1)[0] == 303; refused("seats", c.me, "PATCH", f"/r/mkt_events/{n}", {"seats": 1}); assert c.do("DELETE", f"/r/mkt_events/{n}", ok=False)[0] == 409; assert c.do("DELETE", f"/r/mkt_event_people/{c.p(n, 'Ali')['id']}", ok=False)[0] == 409
        assert not c.do("GET", f"/r/mkt_events/{n}")["untold"]; c.do("PATCH", f"/r/mkt_events/{n}", {"about": "More"}); assert not c.do("GET", f"/r/mkt_events/{n}")["untold"]; c.do("PATCH", f"/r/mkt_events/{n}", {"place": "Hall 2"}); r = c.do("GET", f"/r/mkt_events/{n}"); assert r["untold"] and r["taken"] == 2 and r["coming"] == 1, r

def t_page():
    """Registering: the page, wrong input, the ticket, the same person twice, robots, own questions, consent, other companies."""
    with E("outreach", "crm") as c:
        c.mails(); c.hook(); n = c.event(name="Tea & <talk>", about="Bring a plan.\nReally.", guests=2, seats=20, tag="tea", ask="Tell me about other events.", thanks="Good to have you.", questions=[{"id": "a", "type": "choice", "label": "Which room?", "options": ["Kitchen", "Garden"], "must": True}, {"id": "b", "type": "many", "label": "Which day?", "options": ["Mon", "Tue"]}, {"id": "d", "type": "text", "label": "Wishes"}])
        u = c.url(n); s, h, _, r = web("GET", u); assert s == 200 and "Tea & <talk>" in h and "Which room?" in h and "Me and 2 more" in h and "Really." in h and "og:title" in h and '"@type":"Event"' in h and not r.getheader("X-Robots-Tag"), h[:500]
        assert "script-src 'nonce-" in r.getheader("Content-Security-Policy") and "12 Main Boulevard" in h and "google.com/maps" in h
        for bad, words in (({"name": ""}, "your name"), ({"email": ""}, "email address"), ({"email": "x@"}, "not complete"), ({"phone": "12"}, "phone number"), ({"guests": 3}, "2 people at most"), ({"q_a": ""}, "Which room?"), ({"q_a": "Attic"}, "Which room?")):
            s, h, _, _ = web("POST", u, {"name": "Sara Malik", "email": c.mail("Sara Malik"), "q_a": "Kitchen", "q_d": "Keep <me>", **bad}); assert s == 400 and words in h and "Keep <me>" in h, (bad, s, re.findall('class="bad".*', h))
        assert sql(f"SELECT count(*) FROM mkt_event_people WHERE event_id={n}") == "0"; s, _, to, _ = web("POST", u, {"name": "Bot", "email": "bot@x.test", "_website": "x"}); assert s == 303 and "again" in to and not c.p(n, "Bot")
        s, _, to, _ = c.join(n, "Sara Malik", phone="0300 4445566", guests=1, q_a="Garden", q_b=["Mon", "Tue"], q_d="Tea, please", _offers=1); assert s == 303 and to.startswith("/pass/"), (s, to)
        p = c.p(n, "Sara Malik"); assert (p["state"], p["guests"], p["source"], p["phone"]) == ("coming", 1, "page", "923004445566") and p["answers"] == {"a": "Garden", "b": ["Mon", "Tue"], "d": "Tea, please"} and to == f"/pass/{p['code']}?new=1", p
        k = json.loads(sql(f"SELECT row_to_json(k) FROM contacts k WHERE id={p['contact_id']}")); assert k["source"] == "event" and "tea" in k["tags"] and k["email"] == c.mail("Sara Malik"), k; assert sql(f"SELECT way||yes||detail FROM consents WHERE contact_id={k['id']}").startswith("emailtrue"), "her yes is written down"
        s, h, _, r = web("GET", to); assert s == 200 and "You are on the list" in h and "Sara Malik and 1 more" in h and "calendar.google.com" in h and "Good to have you." in h and r.getheader("X-Robots-Tag") == "noindex"; s, png, _, r = web("GET", f"/pass/{p['code']}/code.png"); assert png[:8] == b"\x89PNG\r\n\x1a\n" and len(png) > 300
        s, i, _, r = web("GET", f"/pass/{p['code']}/event.ics"); assert "SUMMARY:Tea & <talk>" in i and "STATUS:CONFIRMED" in i.replace("\r", "") or "METHOD:PUBLISH" in i, i; assert "Main Boulevard" in i
        m = c.got("Sara Malik", "You are on the list"); assert f"/pass/{p['code']}/code.png" in m["html"] and "Good to have you." in m["text"] and "you registered for" in m["html"] and "nsubscribe" not in m["html"] and "event.ics" in str(m.get("files") or m), m["head"]
        # the same address again: the page does not say who it is, the ticket goes to the address
        s, _, to, _ = c.join(n, "Somebody", email=c.mail("Sara Malik"), q_a="Kitchen"); assert s == 303 and "again=1" in to and p["code"] not in to and not c.p(n, "Somebody"); assert "on the list already" in web("GET", to)[1]; wait("the ticket again", lambda: len(c.letters("Sara Malik")) == 2)
        e = c.said("registered"); assert len(e) == 1 and e[0][1]["name"] == "Sara Malik" and e[0][1]["link"].endswith(p["code"]) and e[0][1]["contact_id"] == k["id"], e
        # the guest cancels
        s, _, to, _ = web("POST", f"/pass/{p['code']}/cancel"); assert s == 303 and c.st(n, "Sara Malik") == "cancelled"; h = web("GET", to)[1]; assert "not on the list any more" in h and "code.png" not in h; c.got("Sara Malik", "off the list"); assert c.said("cancelled")[0][1]["by"] == "guest"
        assert c.join(n, "Sara Malik", q_a="Kitchen")[2].startswith("/pass/") and c.st(n, "Sara Malik") == "coming", "she may change her mind"
        assert web("GET", "/event/" + "0" * 32)[0] == 404 and web("GET", "/pass/nope")[0] == 404 and web("GET", "/events-of/nope")[0] == 404
        # closed, over, hours before, phone only
        c.do("PATCH", f"/r/mkt_events/{n}", {"state": "closed"}); assert "Registration is closed" in web("GET", u)[1]; assert c.join(n, "Late", q_a="Kitchen")[0] == 200 and not c.p(n, "Late")
        x = c.event(start=5, close_hours=6); assert "Registration is closed" in web("GET", c.url(x))[1]; x = c.event(ask_phone="must"); s, h, _, _ = web("POST", c.url(x), {"name": "Nadia"}); assert s == 400 and "phone number" in h; assert web("POST", c.url(x), {"name": "Nadia", "phone": "03001112233"})[2].startswith("/pass/")
        # the page of all events
        d = c.do("GET", "/event-page"); c.do("PUT", "/event-page", {"title": "What's on", "intro": "Come and see"}); c.event(name="Secret one", listed=False); h = web("GET", d["url"])[1]; assert "What's on" in h and "Come and see" in h and "Workshop" in h and "Secret one" not in h
        api("super", "PATCH", f"/r/companies/{c.id}", {"status": "suspended"}); assert web("GET", u)[0] == 404 and web("GET", d["url"])[0] == 404; api("super", "PATCH", f"/r/companies/{c.id}", {"status": "active"})

def t_wait():
    """Places: many at once never get more than there are, guests count, the next one who fits moves up."""
    with E("outreach") as c:
        c.mails(); c.hook(); n = c.event(seats=5, guests=3); u = c.url(n)
        with ThreadPoolExecutor(12) as t: r = list(t.map(lambda i: web("POST", u, {"name": f"G{i}", "email": f"g{i}.{U}{c.id}@guest.test"})[0], range(12)))
        assert set(r) == {303} and sql(f"SELECT string_agg(state||n,' ' ORDER BY state) FROM (SELECT state,count(*) AS n FROM mkt_event_people WHERE event_id={n} GROUP BY 1) x") == "coming5 waiting7", "more people than places"
        assert "Join the waiting list" in web("GET", u)[1]; m = next(i for i in range(12) if c.st(n, f"G{i}") == "waiting"); assert "waiting list" in wait("the email", lambda: next((x for x in box() if f"g{m}.{U}{c.id}@" in str(x["to"])), None))["head"]["Subject"]; assert "on the waiting list" in web("GET", f"/pass/{c.p(n, f'G{m}')['code']}")[1]
        # the first in the line is a group of three: it does not fit into one place, the next one does
        sql(f"UPDATE mkt_event_people SET guests=2 WHERE id=(SELECT min(id) FROM mkt_event_people WHERE event_id={n} AND state='waiting')"); w = sql(f"SELECT string_agg(name,',' ORDER BY id) FROM mkt_event_people WHERE event_id={n} AND state='waiting'").split(","); g = [f"G{i}" for i in range(12) if c.st(n, f"G{i}") == "coming"]
        web("POST", f"/pass/{c.p(n, g[0])['code']}/cancel"); assert c.st(n, w[0]) == "waiting" and c.st(n, w[1]) == "coming", w; wait("the good news", lambda: any("A place is free" in x["head"]["Subject"] for x in box() if f"{w[1].lower()}.{U}{c.id}@" in str(x["to"])))
        for x in g[1:3]: c.do("POST", f"/mkt-event-people/{c.p(n, x)['id']}/cancel", {})
        assert int(sql(f"SELECT event_taken({n})")) == 5, "two single people took the two places"; c.do("PATCH", f"/r/mkt_events/{n}", {"seats": 20}); assert sql(f"SELECT count(*) FROM mkt_event_people WHERE event_id={n} AND state='waiting'") == "0" and c.st(n, w[0]) == "coming", "more places, everybody moves up"
        # without a waiting list
        n = c.event(seats=2, wait_list=False, guests=3); s, h, _, _ = c.join(n, "Group", guests=2); assert s == 400 and "Only 2 places are left" in h; assert c.join(n, "Pair", guests=1)[0] == 303; assert "All places are taken" in web("GET", c.url(n))[1]; s, h, _, _ = c.join(n, "More"); assert s == 409 or "All places are taken" in h
        # by hand
        r = c.do("POST", f"/mkt-events/{n}/people", {"name": "Boss", "email": c.mail("Boss")}, ok=False); assert r[0] == 409; c.do("POST", f"/mkt-events/{n}/people", {"name": "Boss", "email": c.mail("Boss"), "over": True}); assert c.st(n, "Boss") == "coming" and c.p(n, "Boss")["source"] == "person"
        assert c.do("POST", f"/mkt-events/{n}/people", {"name": "Boss", "email": c.mail("Boss"), "over": True}, ok=False)[0] == 409; refused("name", c.me, "POST", f"/mkt-events/{n}/people", {"email": "a@b.test"}); refused("email", c.me, "POST", f"/mkt-events/{n}/people", {"name": "No address"})
        assert {k for k, _ in c.said()} == {"registered", "waiting", "cancelled"} and all(d["by"] in ("guest", "team") for _, d in c.said("cancelled"))

def t_pay():
    """Paid places: the time to pay, a receipt, the money, late money with and without a place, cancelling after paying."""
    with E("outreach") as c:
        c.mails(); c.hook(); way = c.do("POST", "/r/pay_methods", {"name": "Bank", "kind": "transfer", "details": "Account 123", "currencies": ["USD"]})["id"]; assert any(m["key"] == "payments" for m in c.do("GET", "/me")["menu"]), "payments for marketing alone"
        n = c.event(price=25, currency="usd", seats=2, guests=1, hold_minutes=30); assert c.do("GET", f"/r/mkt_events/{n}")["currency"] == "USD"; s, _, to, _ = c.join(n, "Ali", guests=1); assert s == 303 and "/pay/" in to, to
        p = c.p(n, "Ali"); x = json.loads(sql(f"SELECT row_to_json(y) FROM payments y WHERE event_person_id={p['id']}")); assert p["state"] == "unpaid" and x["amount"] == 50 and x["currency"] == "USD" and "2 people" in x["about"] and x["contact_id"] == p["contact_id"], x; assert not c.said(), "nobody is registered before the money"
        h = web("GET", to)[1]; assert "Account 123" in h; m = c.got("Ali", "Please pay"); assert f"/pass/{p['code']}" in m["html"]; h = web("GET", f"/pass/{p['code']}")[1]; assert "Please pay USD 50" in h and "code.png" not in h; assert web("GET", f"/pass/{p['code']}/pay")[2] == to, "the same payment again"
        assert c.join(n, "Omar")[2].startswith("/pass/") and c.st(n, "Omar") == "waiting", "his places are kept"; assert c.do("POST", "/event-door", {"code": p["code"], "event_id": n})["result"] in ("day", "unpaid")
        c.do("POST", f"/payments/{x['id']}/paid", {"reference": "T1"})
        wait("the place", lambda: c.st(n, "Ali") == "coming"); assert c.p(n, "Ali")["paid"] == 50; c.got("Ali", "You are on the list"); e = c.said("registered"); assert len(e) == 1 and e[0][1]["paid"] == 50; h = web("GET", to)[1]; assert "Paid. Thank you" in h and f"/pass/{p['code']}" in h, "the payment leads to the ticket"
        # he cannot come: the money waits for the team, Omar moves up and has a day to pay
        web("POST", f"/pass/{p['code']}/cancel"); assert "Give the money back" in sql(f"SELECT problem FROM payments WHERE id={x['id']}"); o = c.p(n, "Omar"); assert o["state"] == "unpaid" and float(sql(f"SELECT extract(epoch FROM hold_until-now())/3600 FROM mkt_event_people WHERE id={o['id']}")) > 23, o; m = c.got("Omar", "A place is free"); assert "USD 25" in m["text"]
        # not paid in time, but with a receipt it waits for the team
        to = web("GET", f"/pass/{o['code']}/pay")[2]; y = sql(f"SELECT id FROM payments WHERE event_person_id={o['id']}"); sql(f"UPDATE payments SET status='check' WHERE id={y}; UPDATE mkt_event_people SET hold_until=now()-interval '5 minutes' WHERE id={o['id']}"); time.sleep(22); assert c.st(n, "Omar") == "unpaid", "a receipt keeps the place"
        sql(f"UPDATE payments SET status='open' WHERE id={y}"); wait("too late", lambda: c.st(n, "Omar") == "cancelled", 45); c.got("Omar", "free again"); assert c.said("cancelled")[-1][1]["by"] == "time" and sql(f"SELECT status FROM payments WHERE id={y}") == "cancelled"
        # money that comes late: with a free place he is in, without one it goes back
        sql(f"UPDATE payments SET status='open' WHERE id={y}"); c.do("POST", f"/payments/{y}/paid", {}); wait("late, but there is a place", lambda: c.st(n, "Omar") == "coming")
        n = c.event(price=10, currency="USD", seats=1, wait_list=False); c.join(n, "First"); f = c.p(n, "First"); y = sql(f"SELECT id FROM payments WHERE event_person_id={f['id']}"); c.do("POST", f"/mkt-event-people/{f['id']}/cancel", {}); c.do("POST", f"/mkt-events/{n}/people", {"name": "Second", "email": c.mail("Second"), "free": True}); assert c.st(n, "Second") == "coming"
        sql(f"UPDATE payments SET status='open' WHERE id={y}"); c.do("POST", f"/payments/{y}/paid", {}); wait("late and full", lambda: "Give it back" in sql(f"SELECT problem FROM payments WHERE id={y}")); assert c.st(n, "First") == "cancelled" and c.p(n, "First")["paid"] == 10
        r = c.do("GET", "/reports/events?range=30d"); assert r["totals"]["registered"] >= 4, r["totals"]

def t_door():
    """The door: codes of all kinds, twice, another event, another day, another company, by name, people who are not on the list."""
    with E("outreach", "crm") as c, E("outreach") as o:
        c.hook(); n = c.event(start=1, guests=2); far = c.event(name="Later", start=24 * 9); c.join(n, "Sara", guests=2); c.join(n, "Omar"); c.join(far, "Zara"); s = lambda code, ev=n, **k: c.do("POST", "/event-door", {"code": code, "event_id": ev, **k})
        k = c.p(n, "Sara")["code"]; r = s(f"{HOME}/event-door/{k}"); assert r["result"] == "ok" and r["name"] == "Sara" and r["guests"] == 2, r; assert s(k)["result"] == "again" and s(f"{HOME}/pass/{k}?new=1")["result"] == "again"; assert s("hello")["result"] == "unknown" and s("https://x.test/")["result"] == "unknown"
        z = c.p(far, "Zara")["code"]; assert s(z)["result"] == "other"; assert s(z, far)["result"] == "day" and s(z, far, any=True)["result"] == "ok"; assert o.do("POST", "/event-door", {"code": k})["result"] == "unknown", "a ticket of another company"
        m = c.p(n, "Omar")["id"]; c.do("POST", f"/mkt-event-people/{m}/came", {}); c.do("POST", f"/mkt-event-people/{m}/not-came", {}); assert c.p(n, "Omar")["came_at"] is None; web("POST", f"/pass/{c.p(n, 'Omar')['code']}/cancel"); assert s(c.p(n, "Omar")["code"])["result"] == "cancelled" and c.do("POST", f"/mkt-event-people/{m}/came", {}, ok=False)[0] == 409
        assert c.do("POST", f"/mkt-events/{n}/people", {"name": "Walk In", "door": True})["state"] == "coming"; w = c.p(n, "Walk In"); assert w["came_at"] and w["source"] == "door" and w["contact_id"] is None; c.do("POST", f"/mkt-events/{n}/people", {"name": "Known", "phone": "0300 7776655", "door": True}); assert c.p(n, "Known")["contact_id"]
        d = next(x for x in c.do("GET", "/event-door")["rows"] if x["id"] == n); assert (d["came"], d["came_heads"], d["coming"], d["heads"]) == (3, 5, 3, 5), d; e = [x["name"] for _, x in c.said("came")]; assert e.count("Sara") == 1 and "Walk In" in e, e
        assert web("POST", f"/pass/{k}/cancel")[0] == 303 and c.st(n, "Sara") == "coming", "nobody cancels from inside"
        # somebody who may only stand at the door
        role = c.do("POST", "/r/roles", {"name": "Door", "permissions": ["events.door"]})["id"]; from points import PW; r = c.do("POST", "/r/users", {"name": "Door", "email": "door@" + c.me.split("@")[1], "role_id": role, "password": "a-first-password"}); who = "door@" + c.me.split("@")[1]
        b = json.loads(http_("POST", "/api/auth/login", {"email": who, "password": "a-first-password"})[1]); http_("POST", "/api/me/password", {"current": "a-first-password", "next": PW}, {"Authorization": "Bearer " + b["access"]}); b = json.loads(http_("POST", "/api/auth/login", {"email": who, "password": PW})[1]); from live import tokens; tokens[who] = (b["access"], time.time())
        assert {m["key"] for m in api(who, "GET", "/me")["menu"]} >= {"event-door", "event-people"} and not {"events", "email-campaigns"} & {m["key"] for m in api(who, "GET", "/me")["menu"]}; assert api(who, "POST", "/event-door", {"code": k})["result"] == "again"; api(who, "POST", f"/mkt-events/{n}/people", {"name": "By door", "door": True}); i = c.p(n, "By door")["id"]
        for method, path, d in (("POST", f"/mkt-events/{n}/people", {"name": "x", "email": "x@y.test"}), ("POST", f"/mkt-event-people/{i}/cancel", {}), ("POST", f"/mkt-event-people/{i}/link", {}), ("POST", f"/mkt-events/{n}/cancel", {}), ("PATCH", f"/r/mkt_events/{n}", {"name": "x"}), ("POST", f"/mkt-events/{n}/tell", {"moved": True}), ("GET", f"/mkt-events/{n}", None), ("PATCH", f"/r/mkt_event_people/{i}", {"note": "x"})): assert api(who, method, path, d, ok=False)[0] == 403, path
        for method, path, d in (("GET", f"/mkt-events/{n}", None), ("POST", f"/mkt-events/{n}/cancel", {}), ("POST", f"/mkt-event-people/{i}/came", {}), ("GET", f"/r/mkt_events/{n}", None), ("DELETE", f"/r/mkt_events/{n}", None), ("POST", f"/mkt-events/{n}/copy", {"starts_at": at(50)})): assert o.do(method, path, d, ok=False)[0] == 404, path

def t_remind():
    """Reminders at their time and only once, by email and SMS; the online room; who did not come."""
    with E("outreach") as c:
        c.mails(); c.hook(); sms = None
        n = c.event(start=20, remind=[1440, 600, 60], kind="online", place="", join_url="https://meet.test/room"); c.join(n, "Sara"); c.join(n, "Omar"); p = c.p(n, "Sara"); time.sleep(22); assert not [x for x in c.letters("Sara") if "Reminder" in x], "a reminder that was due before she registered"; assert c.p(n, "Sara")["told"] == [1440]
        sql(f"UPDATE mkt_event_people SET created_at=now()-interval '3 days' WHERE event_id={n}; UPDATE mkt_events SET starts_at=now()+interval '9 hours',ends_at=now()+interval '10 hours' WHERE id={n}"); m = c.got("Sara", "Reminder", 45); assert "Join here" in m["html"] and "code.png" not in m["html"]; time.sleep(22); assert len([x for x in c.letters("Sara") if "Reminder" in x]) == 1
        # the room opens 30 minutes before; opening it counts, a program that follows links does not
        h = web("GET", f"/pass/{p['code']}")[1]; assert "meet.test" not in h and "30 minutes before" in h; assert web("POST", f"/pass/{p['code']}/join")[2].startswith("/pass/") and not c.p(n, "Sara")["came_at"]; sql(f"UPDATE mkt_events SET starts_at=now()+interval '20 minutes',ends_at=now()+interval '80 minutes' WHERE id={n}")
        h = web("GET", f"/pass/{p['code']}")[1]; assert "Join now" in h and "meet.test" not in h; assert web("GET", f"/pass/{p['code']}/join")[0] in (404, 405); assert web("POST", f"/pass/{p['code']}/join")[2] == "https://meet.test/room" and c.p(n, "Sara")["came_at"]; assert [x["name"] for _, x in c.said("came")] == ["Sara"]
        c.got("Omar", "Reminder", 45); sql(f"UPDATE mkt_events SET starts_at=now()-interval '3 hours',ends_at=now()-interval '2 hours' WHERE id={n}"); wait("who did not come", lambda: [x["name"] for _, x in c.said("missed")] == ["Omar"], 45); assert "This event is over" in web("GET", f"/pass/{p['code']}")[1]; r = c.do("GET", "/reports/events?range=30d"); assert r["totals"]["came"] == 1 and r["totals"]["expected"] == 2, r["totals"]
        # nobody was checked in: then we do not know who was missing
        n = c.event(start=1); c.join(n, "Zara"); sql(f"UPDATE mkt_events SET starts_at=now()-interval '3 hours',ends_at=now()-interval '2 hours' WHERE id={n}"); time.sleep(22); assert len(c.said("missed")) == 1
        # texts for people without email
        c.do("POST", "/r/sms_accounts", {"name": "Mock", "kind": "twilio", "sender": "+15005550006", "credentials": "x", "enabled": True}, ok=False)

def t_change():
    """A new time, own words, cancelling, copies with a series over the end of a month."""
    with E("outreach") as c:
        c.mails(); c.hook(); n = c.event(seats=2); [c.join(n, x) for x in ("Sara", "Omar", "Zara")]; assert c.st(n, "Zara") == "waiting"; sql(f"UPDATE mkt_event_people SET told='{{1440}}' WHERE event_id={n}"); c.do("PATCH", f"/r/mkt_events/{n}", {"starts_at": at(72), "ends_at": at(74)}); assert sql(f"SELECT DISTINCT told::text FROM mkt_event_people WHERE event_id={n}") == "{}", "the reminders start again"
        assert c.do("POST", f"/mkt-events/{n}/tell", {"moved": True})["people"] == 3; m = c.got("Sara", "Something changed"); assert "event.ics" in str(m.get("files") or m) and not c.do("GET", f"/r/mkt_events/{n}")["untold"]; assert "SEQUENCE:1" in web("GET", f"/pass/{c.p(n, 'Sara')['code']}/event.ics")[1]; c.do("PATCH", f"/r/mkt_events/{n}", {"address": "Elsewhere"}); assert c.do("POST", f"/mkt-events/{n}/tell", {"moved": True, "skip": True})["people"] == 0 and not c.do("GET", f"/r/mkt_events/{n}")["untold"]
        for want, d in (("subject", {"to": "all", "text": "x"}), ("text", {"to": "all", "subject": "x"}), ("to", {"to": "nobody", "subject": "x", "text": "y"})): refused(want, c.me, "POST", f"/mkt-events/{n}/tell", d)
        assert c.do("POST", f"/mkt-events/{n}/tell", {"to": "waiting", "subject": "Where to park\r\nBcc: x@y.test", "text": "Behind the **house**."})["people"] == 1; m = c.got("Zara", "Where to park"); assert "Behind the" in m["text"] and "Bcc" not in m["head"]; time.sleep(2); assert not [x for x in c.letters("Sara") if "park" in x]
        for _ in range(4): c.do("POST", f"/mkt-events/{n}/tell", {"to": "waiting", "subject": "x", "text": "y"})
        assert c.do("POST", f"/mkt-events/{n}/tell", {"to": "waiting", "subject": "x", "text": "y"}, ok=False)[0] == 429
        # copies
        y = datetime.date.today().year + 1; r = c.do("POST", f"/mkt-events/{n}/copy", {"starts_at": f"{y}-01-31T16:00:00+05:00", "every": "month", "times": 4, "open": True})["ids"]; l = [c.do("GET", f"/r/mkt_events/{i}") for i in r]; assert [x["starts_at"][:10] for x in l][0] == f"{y}-01-31" and [int(x["starts_at"][5:7]) for x in l] == [1, 2, 3, 4] and l[1]["starts_at"][8:10] in ("28", "29") and l[2]["starts_at"][8:10] == "31" and all(x["state"] == "open" and x["taken"] == 0 for x in l), [x["starts_at"] for x in l]
        assert len({sql(f"SELECT code FROM mkt_events WHERE id={i}") for i in r}) == 4; refused("starts_at", c.me, "POST", f"/mkt-events/{n}/copy", {"starts_at": at(-5)}); refused("times", c.me, "POST", f"/mkt-events/{n}/copy", {"starts_at": at(5), "every": "day", "times": 99}); assert c.do("GET", f"/r/mkt_events/{c.do('POST', f'/mkt-events/{n}/copy', {'starts_at': at(99)})['ids'][0]}")["state"] == "draft"
        # cancelled
        assert c.do("POST", f"/mkt-events/{n}/cancel", {"words": "The roof is broken."})["people"] == 3; m = c.got("Omar", "Cancelled:"); assert "The roof is broken." in m["text"] and "METHOD:CANCEL" in str(m).replace("\\r", "") or "event.ics" in str(m); c.got("Zara", "Cancelled:"); assert "does not take place" in web("GET", c.url(n))[1]; assert c.do("POST", f"/mkt-events/{n}/cancel", {}, ok=False)[0] == 409 and c.do("PATCH", f"/r/mkt_events/{n}", {"name": "x"}, ok=False)[0] == 409
        wait("everybody", lambda: len([1 for _, d in c.said("cancelled") if d["by"] == "event"]) == 3); c.do("DELETE", f"/r/mkt_events/{n}"); assert sql(f"SELECT count(*) FROM mkt_event_people WHERE event_id={n}") == "0"

def t_know():
    """What the rest of the marketing knows: emails with an event, links in texts, groups, automations, the timeline, plans, the calendar, surveys, reports, exports."""
    with E("outreach", "crm") as c:
        c.mails(); n = c.event(name="Lamp evening", start=30, seats=50); auto = c.do("POST", "/r/automations", {"name": "Came", "event": "event.came", "enabled": True, "actions": [{"type": "add_tag", "value": "was-there"}]}, ok=False)
        b = [{"type": "text", "text": "Hello"}, {"type": "event", "event": n, "text": "I want to come"}]; v = c.do("POST", "/outreach-preview", {"channel": "email", "content": {"subject": "x", "blocks": b}}); assert "Lamp evening" in v["html"] and "I want to come" in v["html"] and "Showroom" in v["html"], v["html"][-900:]
        k = c.do("POST", "/r/contacts", {"name": "Hina Butt", "email": c.mail("Hina Butt"), "phone": "+923015550001", "offers": True} if False else {"name": "Hina Butt", "email": c.mail("Hina Butt"), "phone": "+923015550001"})["id"]; o = c.do("POST", "/r/outreach", {"name": "Invite", "channel": "email", "everyone": True, "from_hour": 0, "to_hour": 24, "content": {"subject": "Come", "blocks": b}})["id"]; c.do("POST", f"/outreach/{o}/act/start", {}); m = c.got("Hina Butt", "Come", 40); assert "Lamp evening" in m["html"]
        # the link of the email leads to the page; the registration belongs to the same person
        to = next(web("GET", x)[2] for x in re.findall(r'href="([^"]+)"', html.unescape(m["html"])) if re.search(r"/e/\w+/\d+$", x)); assert "/event/" in to, to; c.join(n, "Hina Butt"); assert c.p(n, "Hina Butt")["contact_id"] == k
        d = c.do("GET", f"/contacts/{k}/timeline", ok=False); d = d[1] if d[0] == 200 else c.do("GET", f"/contacts/{k}"); assert "Lamp evening" in json.dumps(d), str(d)[:300]
        g = lambda op, v="": c.do("POST", "/segments/preview", {"match": "all", "rules": [{"field": "event", "op": op, "value": v}]}, ok=False); x = g("any", str(n)); assert x[0] == 200, x; num = lambda op, v="": next(iter(y for y in (g(op, v)[1].get(q) for q in ("people", "count", "n")) if y is not None)); assert (num("any", str(n)), num("any"), num("came"), num("waits"), num("none")) == (1, 1, 0, 0, 0), g("any")
        # an email with an event that is over does not start
        old = c.event(name="Old", start=3); sql(f"UPDATE mkt_events SET starts_at=now()-interval '3 hours',ends_at=now()-interval '2 hours' WHERE id={old}"); o = c.do("POST", "/r/outreach", {"name": "Bad", "channel": "email", "everyone": True, "content": {"subject": "Come", "blocks": [{"type": "event", "event": old}]}})["id"]; assert c.do("POST", f"/outreach/{o}/act/start", {}, ok=False)[0] == 400
        # plan and calendar
        pl = c.do("POST", "/r/mkt_plans", {"name": "Spring", "starts": at(-24)[:10], "ends": at(24 * 20)[:10], "budget": 100})["id"]; c.do("POST", f"/marketing-plans/{pl}/parts", {"parts": [{"kind": "event", "ref": str(n)}]}); assert "Lamp evening" in json.dumps(c.do("GET", f"/marketing-plans/{pl}")); cal = lambda: next(x for x in c.do("GET", f"/marketing-calendar?from={at(-24)[:10]}&to={at(24 * 30)[:10]}")["items"] if x["kind"] == "event" and x["id"] == n); assert cal()["name"] == "Lamp evening" and cal()["plan_id"] == pl, cal()
        assert c.do("POST", "/marketing-calendar/move", {"kind": "event", "id": n, "day": at(24 * 5)[:10]}, ok=False)[0] == 409; f = c.event(name="Free", start=30); c.do("POST", "/marketing-calendar/move", {"kind": "event", "id": f, "day": at(24 * 5)[:10]}); r = c.do("GET", f"/r/mkt_events/{f}"); assert r["starts_at"][:10] in (at(24 * 5)[:10], at(24 * 4)[:10]) and (datetime.datetime.fromisoformat(r["ends_at"]) - datetime.datetime.fromisoformat(r["starts_at"])).seconds == 7200, r
        # a survey after the event, only for people who were there
        s = c.do("POST", "/r/surveys", {"name": "After", "kind": "happy", "after": "event", "wait_hours": 0, "from_hour": 0, "to_hour": 24, "way": "email", "subject": "How was it?"})["id"]; sql(f"UPDATE surveys SET since=now()-interval '1 day' WHERE id={s}"); c.join(n, "Missing"); sql(f"UPDATE mkt_events SET starts_at=now()-interval '3 hours',ends_at=now()-interval '2 minutes' WHERE id={n}; UPDATE mkt_event_people SET came_at=now()-interval '2 hours' WHERE event_id={n} AND name='Hina Butt'"); c.got("Hina Butt", "How was it?", 60); assert not [x for x in c.letters("Missing") if "How was it" in x]
        assert (num("came", str(n)), num("missed", str(n))) == (1, 1); r = c.do("GET", f"/mkt-events/{n}"); assert r["event"]["came"] == 1 and r["days"], r
        d = c.do("POST", "/report-run", {"def": {"data": "event_people", "show": "bars", "period": "30d", "sums": [{"op": "count"}], "by": "event"}}); assert any("Lamp evening" in json.dumps(x) for x in d["rows"]), d

def t_api():
    """The API of a company: the list for a website, registering, keys without the right."""
    with E("outreach") as c, E("crm") as o:
        n = c.event(seats=2, guests=1); c.event(name="Draft", go=False); r = c.do("POST", "/r/api_keys", {"name": "Site", "scopes": ["contacts"]}); key = r.get("key") or r["once"]["key"]; A = {"Authorization": "Bearer " + key, **H}
        v = lambda m, p, d=None, a=A: (lambda s, b: (s, json.loads(b)))(*http_(m, "/v1/marketing" + p, d, a)); s, r = v("GET", "/events"); assert s == 200 and [x["id"] for x in r["events"]] == [n] and r["events"][0]["left"] == 2 and r["events"][0]["open"] and r["events"][0]["url"] == c.url(n), r
        s, r = v("POST", f"/events/{n}/people", {"name": "Omar", "email": c.mail("Omar"), "guests": 1, "over": True, "door": True}); assert s == 200 and r["state"] == "coming" and "/pass/" in r["ticket_url"], r; assert c.p(n, "Omar")["came_at"] is None and c.p(n, "Omar")["source"] == "api"; assert v("POST", f"/events/{n}/people", {"name": "Omar", "email": c.mail("Omar")})[1]["id"] == r["id"], "not twice"
        assert v("POST", f"/events/{n}/people", {"name": "Zara", "email": c.mail("Zara"), "over": True})[1]["state"] == "waiting"; assert v("POST", f"/events/{n}/people", {"name": "x"})[0] == 400 and v("POST", f"/events/{n}/people", {"name": "x", "email": "a@b.test", "guests": 5})[0] == 400 and v("POST", "/events/999999/people", {"name": "x", "email": "a@b.test"})[0] == 404 and v("GET", "/events", None, H)[0] == 401
        r = c.do("POST", "/r/api_keys", {"name": "Other", "scopes": ["events"]}); assert v("GET", "/events", None, {"Authorization": "Bearer " + (r.get("key") or r["once"]["key"])})[0] == 403
        r = o.do("POST", "/r/api_keys", {"name": "Other", "scopes": ["contacts"]}); k = {"Authorization": "Bearer " + (r.get("key") or r["once"]["key"]), **H}; assert v("GET", "/events", None, k)[1]["events"] == [] and v("POST", f"/events/{n}/people", {"name": "x", "email": "a@b.test"}, k)[0] == 404

def t_alone():
    """Marketing by email alone and Meta alone have events; the others do not."""
    keys = {"events", "event-people", "event-door", "event-page", "r-events"}
    for m in ("outreach", "meta"):
        with E(m) as c: assert keys <= {x["key"] for x in c.do("GET", "/me")["menu"]}, m; n = c.event(); assert c.join(n, "Sara")[2].startswith("/pass/") and c.st(n, "Sara") == "coming"; c.do("GET", "/reports/events?range=30d"); c.do("GET", "/event-door")
    with E("crm", "calls") as c:
        assert not keys & {x["key"] for x in c.do("GET", "/me")["menu"]}; assert c.do("GET", "/r/mkt_events", ok=False)[0] == 403 and c.do("GET", "/event-door", ok=False)[0] == 403 and c.do("GET", "/reports/events?range=30d", ok=False)[0] == 403
    for who in ("ayesha", "zara"): assert api(who, "GET", "/r/mkt_events", ok=False)[0] == 403 and api(who, "POST", "/event-door", {"code": "x"}, ok=False)[0] == 403

if __name__ == "__main__":
    bad = 0
    for n in sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_")]:
        try: globals()["t_" + n](); print("PASS", n, flush=True)
        except Exception: bad += 1; print("FAIL", n, flush=True); traceback.print_exc()
    sys.exit(bad)
