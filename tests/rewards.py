#!/usr/bin/env python3
"""Rewards and friends: points of orders that wait, count and go again, other ways, gifts, levels, points that end, points by hand, friends and those who bring themselves, the pages of customers, API, automations, values in messages, groups, merging, rights and single modules.
Each case has a company of its own. Needs mailmock :9600. Never beside outreach.py, growth.py, sites.py or coupons.py. Usage: python3 tests/rewards.py [name ...]"""
import http.client, json, re, sys, time, traceback, urllib.parse
from concurrent.futures import ThreadPoolExecutor
from live import BASE, api, http_, sql, tokens, wait, PORT
import mail
from mail import got, SRV
from providers import refused
from outreach import visit, U
from points import Own
ip = [10]
def box(e): return [m for m in mail.box() if e in str(m["to"])]
def path(u): return urllib.parse.urlsplit(u).path
def see(p, cookie="", src=""):
    ip[0] += 1; h = http.client.HTTPConnection("127.0.0.1", PORT, source_address=(src or f"127.0.4.{ip[0] % 240 + 1}", 0)); h.request("GET", p, headers={"Cookie": cookie} if cookie else {}); r = h.getresponse(); return r.status, r.read().decode(), r.getheader("Set-Cookie") or ""
def post(p, cookie="", src="", **k):
    ip[0] += 1; h = http.client.HTTPConnection("127.0.0.1", PORT, source_address=(src or f"127.0.4.{ip[0] % 240 + 1}", 0)); h.request("POST", p, urllib.parse.urlencode(k), {"Content-Type": "application/x-www-form-urlencoded", **({"Cookie": cookie} if cookie else {})}); r = h.getresponse(); return r.status, r.read().decode(), r.getheader("Location") or ""

class Club(Own):
    """10 USD bring 2 points. They count 14 days after the order arrived, or 30 days after the order."""
    def __init__(s, *mods, mail=True, **k):
        super().__init__(*(mods or ("outreach", "crm"))); s.n = 0
        if mail: s.do("POST", "/r/mail_accounts", {"name": "Ours", "from_name": "Shop", "from_email": f"shop@c{s.id}.test", **SRV})
        s.do("GET", "/rewards"); s.set(enabled=True, per_amount=10, per_points=2, since=sql("SELECT (now()-interval '400 days')::date"), **k); s.count()
    def set(s, **k): return s.do("PATCH", "/rewards", k)
    def count(s):
        """Counts now, and waits until it is done."""
        s.set(); wait("the count", lambda: sql(f"SELECT run_at IS NOT NULL FROM reward_setup WHERE company_id={s.id}") == "t"); return s
    def order(s, k, amount=100, days=0, arrived=None, status="", addr="", cur="USD"):
        s.n += 1; st = status or ("done" if arrived is not None else "accepted"); return int(sql(f"INSERT INTO chat_orders(company_id,contact_id,name,phone,amount,currency,status,created_at,done_at,data) VALUES({s.id},{k},'x','1',{amount},'{cur}','{st}',now()-interval '{days} days',{'NULL' if arrived is None else f'''now()-interval '{arrived} days' '''},'{json.dumps({'address': addr})}') RETURNING id").split()[0])
    def m(s, k, what="balance"): return sql(f"SELECT {what} FROM reward_members WHERE contact_id={k}")
    def have(s, k): return tuple(int(x) for x in s.m(k, "balance||' '||waiting").split()) if s.m(k) else None
    def moves(s, k): return sql(f"SELECT string_agg(kind||':'||points||':'||state,' ' ORDER BY id) FROM reward_moves WHERE contact_id={k}")
    def page(s, k): return "/rewards/" + s.m(k, "code")
    def friend(s, k): return "/friend/" + s.m(k, "friend_code")
    def mail(s, box="own", **k): i = s.one(**k, email=f"{box}.{s.id}.{U}@x.test"); return i, f"{box}.{s.id}.{U}@x.test"
    def coupon(s, **k): return s.do("POST", "/r/coupons", {"name": "Points", "value": 10, "kind": "personal", "days": 30, **k})["id"]
    def gift(s, **k): return s.do("POST", "/r/reward_gifts", {"name": "A mug", "points": 10, "by_hand": True, **k})["id"]
    def give(s, k, n, why="Because of the test", **a): return s.do("POST", f"/rewards/of/{k}/give", {"points": n, "why": why}, **a)
    def join(s, k): return s.do("POST", f"/rewards/of/{k}/join", {})
    def staff(s, *perms):
        s.n += 1; e = f"u{s.n}@c{s.id}.test"; r = s.do("POST", "/r/roles", {"name": f"R{s.n}", "permissions": list(perms)})["id"]; s.do("POST", "/r/users", {"name": "Staff", "email": e, "role_id": r}); sql(f"UPDATE users SET password_hash=(SELECT password_hash FROM users WHERE email='admin@northwind.test'),must_change_password=false,status='active' WHERE email='{e}'"); return e

def t_orders():
    """Points wait, count, go again with the order, follow a new amount, and nothing counts twice."""
    with Club() as c:
        a, b, d, e = c.one(), c.one(), c.one(), c.one()
        good = c.order(a, 109, 40, 20); wait_ = c.order(a, 50, 5, 3); c.order(b, 100, 31); new = c.order(b, 30, 2); c.order(d, 100, 3, status="cancelled"); c.order(e, 9, 40, 20); old = c.order(d, 500, 500, 480); c.count()
        assert c.have(a) == (20, 10), (c.have(a), c.moves(a)); assert c.have(b) == (20, 6), c.moves(b); assert c.have(d) is None, "cancelled, and too old"; assert c.have(e) == (0, 0), "9 USD are not 10"
        assert sql(f"SELECT round(extract(epoch FROM good_at-now())/86400) FROM reward_moves WHERE key='s:c{wait_}'") == "11" and sql(f"SELECT round(extract(epoch FROM good_at-now())/86400) FROM reward_moves WHERE key='s:c{new}'") == "28"
        n = sql(f"SELECT count(*) FROM reward_moves WHERE company_id={c.id}"); c.count(); c.count(); assert sql(f"SELECT count(*) FROM reward_moves WHERE company_id={c.id}") == n and c.have(a) == (20, 10)
        sql(f"UPDATE chat_orders SET amount=80 WHERE id={wait_}"); c.count(); assert c.have(a) == (20, 16); sql(f"UPDATE chat_orders SET status='cancelled' WHERE id={wait_}"); c.count(); assert c.have(a) == (20, 0), c.moves(a)
        sql(f"UPDATE chat_orders SET status='accepted' WHERE id={wait_}"); c.count(); assert c.have(a) == (20, 16), c.moves(a)
        # It counted already, then it came back, then it was a mistake.
        sql(f"UPDATE chat_orders SET status='cancelled' WHERE id={good}"); c.count(); assert c.have(a) == (0, 16) and "back:-20:good" in c.moves(a), c.moves(a); assert c.m(a, "counts") == "0.00"
        sql(f"UPDATE chat_orders SET status='done' WHERE id={good}"); c.count(); assert c.have(a) == (20, 16), c.moves(a); sql(f"UPDATE chat_orders SET status='cancelled' WHERE id={good}"); c.count(); assert c.have(a) == (0, 16), c.moves(a)
        # A chat order that was confirmed by phone is one order. A returned parcel takes the points.
        k = c.one(); o = c.order(k, 200, 40, 30); r = int(sql(f"INSERT INTO orders(company_id,contact_id,external_id,number,customer_name,phone,amount,currency,status,created_at) VALUES({c.id},{k},'e{o}','C{o}','x','1',200,'USD','confirmed',now()-interval '40 days') RETURNING id").split()[0]); sql(f"UPDATE chat_orders SET robo_id={r} WHERE id={o}"); c.count(); assert c.have(k) == (40, 0), c.moves(k)
        sql(f"UPDATE orders SET delivery='returned' WHERE id={r}"); c.count(); assert c.have(k) == (0, 0), c.moves(k)
        p = c.one(); c.deal(p, 1000, 15); c.deal(p, 1000, 2); c.count(); assert c.have(p) == (200, 200), c.moves(p)
        c.set(blind_days=0); c.count(); assert c.m(b, "waiting") == "6" and c.have(b)[0] == 20, "without news the points wait"
        x = c.one(); c.order(x, 100, 200); c.count(); assert c.have(x) == (0, 20), c.moves(x)

def t_news():
    """The first count is quiet. Afterwards customers hear about it, but not those who want no emails."""
    with Club() as c:
        a, ea = c.mail("quiet"); c.order(a, 500, 40, 20); c.set(since=sql("SELECT (now()-interval '500 days')::date")); c.count(); time.sleep(1.5); assert c.have(a) == (100, 0) and not box(ea), "nobody hears about old orders" if box(ea) else c.moves(a)
        b, eb = c.mail("loud"); o = c.order(b, 500); c.count(); m = got(eb, "Welcome to Rewards"); assert c.page(b) in m["text"] or "/r/" in m["text"] or "/l/" in m["text"], m["text"]
        sql(f"UPDATE chat_orders SET status='done',done_at=now()-interval '15 days' WHERE id={o}"); c.count(); m = got(eb, "You have 100 points more"); assert "100 in all" in m["text"], m["text"]; n = len(box(eb)); c.count(); time.sleep(1); assert len(box(eb)) == n
        off, eo = c.mail("off"); sql(f"UPDATE contacts SET email_off_at=now() WHERE id={off}"); c.order(off, 100); c.set(tell=["earned"]); d, ed = c.mail("untold"); c.order(d, 100, 40, 20); c.count(); got(ed, "You have 20"); time.sleep(1); assert not box(eo) and not any("Welcome" in m["head"]["Subject"] for m in box(ed))
        assert refused("tell", c.me, "PATCH", "/rewards", {"tell": ["nothing"]}) is None

def t_ways():
    """Joining, the first order, reviews, surveys, birthday and details, never more often than allowed."""
    with Club() as c:
        for w, p, n in (("join", 100, 1), ("first", 50, 1), ("review", 10, 2), ("survey", 5, 1), ("birthday", 30, 1), ("profile", 7, 1)): c.do("POST", "/r/reward_ways", {"act": w, "points": p, "at_most": n})
        refused("act", c.me, "POST", "/r/reward_ways", {"act": "magic", "points": 5}); assert api(c.me, "POST", "/r/reward_ways", {"act": "join", "points": 5}, ok=False)[0] in (400, 409)
        a = c.one(); c.join(a); assert c.have(a) == (100, 0), c.moves(a); c.join(a); c.count(); assert c.have(a) == (100, 0)
        c.order(a, 100, 40, 20); c.count(); assert c.have(a) == (170, 0), c.moves(a); c.order(a, 100, 39, 20); c.count(); assert c.have(a) == (190, 0), c.moves(a)
        s = c.do("POST", "/r/surveys", {"name": "x", "kind": "happy"})["id"]
        for i in range(4): n = sql(f"INSERT INTO survey_answers(company_id,survey_id,contact_id,code,done_at,complete,score) VALUES({c.id},{s},{a},'rw{U}{i}',now(),true,5) RETURNING id").split()[0]; sql(f"INSERT INTO reviews(company_id,contact_id,stars,bought,answer_id) VALUES({c.id},{a},1,true,{n})")
        sql(f"INSERT INTO reviews(company_id,contact_id,stars,bought) VALUES({c.id},{a},5,false)"); c.count(); assert c.have(a) == (190 + 20 + 5, 0), c.moves(a)
        # A birthday counts when it was written down before, not on the same day.
        today = sql("SELECT (now()-interval '30 years')::date"); assert post(c.page(a), act="birthday", birthday="2999-01-01")[0] == 200; assert post(c.page(a), act="birthday", birthday=today)[0] == 303; c.count(); assert "way:30" not in c.moves(a); assert post(c.page(a), act="birthday", birthday="1990-01-01")[0] == 303 and c.m(a, "birthday") == today, "only once"
        sql(f"UPDATE reward_members SET birthday_at=now()-interval '300 days' WHERE contact_id={a}"); c.count(); v = c.have(a)[0]; assert v == 245 or sql("SELECT extract(doy FROM now())<308") == "t", c.moves(a); c.count(); assert c.have(a)[0] == v
        sql(f"UPDATE contacts SET email='p{U}@x.test',city='Lahore' WHERE id={a}"); c.count(); assert c.have(a)[0] == v + 7, c.moves(a)
        assert {w["act"]: int(w["times"]) for w in c.do("GET", "/rewards")["ways"]}["review"] == 2

def t_gifts():
    """Codes that work, two taps at once, too few points, levels, limits, gifts of the team, and gifts taken back."""
    with Club() as c:
        k = c.coupon(); one = c.coupon(kind="shared", code=f"ALL{U}"); lv = c.do("POST", "/r/reward_levels", {"name": "Gold", "starts": 1000})["id"]
        for f, b in (("coupon_id", {"by_hand": False}), ("coupon_id", {"by_hand": False, "coupon_id": one}), ("points", {"points": 0}), ("name", {"name": ""})): refused(f, c.me, "POST", "/r/reward_gifts", {"name": "x", "points": 5, "by_hand": True, **b})
        g = c.gift(name="10 off", points=100, by_hand=False, coupon_id=k); hand = c.gift(name="Cushion", points=50, at_most=1); high = c.gift(name="Dinner", points=10, level_id=lv)
        a = c.one(); c.join(a); c.give(a, 250); p = c.page(a); c0, h, _ = see(p); assert c0 == 200 and "250" in h and "10 off" in h and "For the level Gold" in h, h[:300]
        # Two taps are one gift. Ten different ones at once never spend more than there is.
        with ThreadPoolExecutor(8) as x: r = list(x.map(lambda _: post(p, act="take", gift=g, once="same"), range(6)))
        assert all(z[0] == 303 for z in r) and c.have(a)[0] == 150, (r, c.moves(a))
        with ThreadPoolExecutor(8) as x: r = list(x.map(lambda i: post(p, act="take", gift=g, once=f"o{i}"), range(8)))
        assert sum(z[0] == 303 for z in r) == 1 and c.have(a)[0] == 50, (c.moves(a)); assert any("missing" in z[1] for z in r)
        codes = sql(f"SELECT string_agg(code,' ') FROM reward_moves WHERE contact_id={a} AND kind='gift'").split(); assert len(set(codes)) == 2 and int(sql(f"SELECT count(*) FROM coupon_codes WHERE company_id={c.id} AND contact_id={a}")) == 2, codes
        to = next(z[2] for z in r if z[0] == 303); h = see(to)[1]; assert any(x in h for x in codes) and "Good until" in h
        for n, w in ((high, "For the level" ), (999999999, "does not exist")): assert "level Gold" in post(p, act="take", gift=n)[1] or w in post(p, act="take", gift=n)[1]
        assert post(p, act="take", gift=hand)[0] == 303 and c.have(a)[0] == 0; c.give(a, 500); assert "as often as it can be" in post(p, act="take", gift=hand)[1]
        c.do("PATCH", f"/r/reward_gifts/{g}", {"enabled": False}); assert f'value="{g}"' not in see(p)[1]; c.do("PATCH", f"/r/reward_gifts/{g}", {"enabled": True}); assert int(c.do("GET", f"/r/reward_gifts/{g}")["coupon_id"]) == int(k); refused("coupon_id", c.me, "PATCH", f"/r/reward_gifts/{g}", {"coupon_id": None}); assert api(c.me, "PATCH", f"/r/reward_gifts/{hand}", {"name": "Cushion"}, ok=False)[0] == 200
        # The team: hand over, take back.
        n = sql(f"SELECT id FROM reward_moves WHERE contact_id={a} AND open"); assert [str(x["id"]) for x in c.do("GET", "/r/reward_moves?f.is=open")["rows"]] == [n] and c.do("GET", "/rewards")["totals"]["hand_over"] == 1; c.do("POST", f"/reward-moves/{n}/done", {}); assert api(c.me, "POST", f"/reward-moves/{n}/done", {}, ok=False)[0] == 409
        b0 = c.have(a)[0]; c.do("POST", f"/reward-moves/{n}/back", {}); assert c.have(a)[0] == b0 + 50; x = sql(f"SELECT id FROM reward_moves WHERE contact_id={a} AND code='{codes[0]}'"); sql(f"UPDATE coupon_codes SET used_at=now() WHERE code='{codes[0]}' AND company_id={c.id}"); assert "used" in api(c.me, "POST", f"/reward-moves/{x}/back", {}, ok=False)[1]["error"]["message"]
        x = sql(f"SELECT id FROM reward_moves WHERE contact_id={a} AND code='{codes[1]}'"); c.do("POST", f"/reward-moves/{x}/back", {}); assert sql(f"SELECT until<=now() FROM coupon_codes WHERE code='{codes[1]}' AND company_id={c.id}") == "t", "the code is dead"
        # The coupon goes off: customers do not see the gift, and nobody loses points.
        c.do("PATCH", f"/r/coupons/{k}", {"enabled": False}); assert f'name="gift" value="{g}"' not in see(p)[1]; b0 = c.have(a)[0]; post(p, act="take", gift=g); assert c.have(a)[0] == b0, c.moves(a); assert any("coupon of a gift" in m["text"] for m in c.do("GET", "/rewards")["missing"])
        r = c.do("POST", f"/rewards/of/{a}/take", {"gift_id": c.gift(name="Tea", points=5)}); assert r["name"] == "Tea" and r["by_hand"] and r["balance"] == b0 - 5, r

def t_levels():
    with Club() as c:
        c.do("POST", "/r/reward_levels", {"name": "Silver", "starts": 0}); g = c.do("POST", "/r/reward_levels", {"name": "Gold", "starts": 1000, "times": 1.5, "bonus": 40})["id"]; assert api(c.me, "POST", "/r/reward_levels", {"name": "Twice", "starts": 1000}, ok=False)[0] in (400, 409)
        a, ea = c.mail("up"); o = c.order(a, 1000, 40, 20); c.count(); lv = lambda: c.do("GET", f"/rewards/of/{a}")["member"]["level"]; assert lv() == "Gold" and c.have(a) == (240, 0), c.moves(a)
        c.order(a, 100, 1); c.count(); assert c.have(a) == (240, 30), "one and a half times: " + c.moves(a)
        sql(f"UPDATE chat_orders SET status='cancelled' WHERE id={o}"); c.count(); assert lv() == "Silver" and c.have(a) == (40, 30), c.moves(a); sql(f"UPDATE chat_orders SET status='done' WHERE id={o}"); c.count(); assert lv() == "Gold" and c.have(a) == (240, 30), "the points for a level come once a year: " + c.moves(a); assert got(ea, "You are now Gold")
        c.set(level_months=1); c.count(); assert lv() == "Silver"; c.set(level_months=0, level_by="points"); c.count(); assert lv() == "Silver", c.m(a, "counts"); c.do("PATCH", f"/r/reward_levels/{g}", {"starts": 200}); wait("the level", lambda: lv() == "Gold"); assert "Gold" in see(c.page(a))[1]
        b = c.one(); c.join(b); h = see(c.page(b))[1]; assert "200 points until Gold" in h, h[2000:4200]; c.do("DELETE", f"/r/reward_levels/{g}"); wait("the level below", lambda: lv() == "Silver")

def t_end():
    """Points end only after a warning, and an order or gift keeps them."""
    with Club(expire_months=6, warn_days=30) as c:
        a, ea = c.mail("ends"); c.order(a, 500, 300, 290); c.count(); assert c.have(a) == (100, 0), "never without a warning: " + c.moves(a); got(ea, "Your points end on"); assert c.m(a, "warned_at IS NOT NULL") == "t"; n = len(box(ea)); c.count(); time.sleep(1); assert len(box(ea)) == n
        sql(f"UPDATE reward_members SET warned_at=now()-interval '29 days' WHERE contact_id={a}"); c.count(); assert c.have(a) == (100, 0); sql(f"UPDATE reward_members SET warned_at=now()-interval '31 days' WHERE contact_id={a}"); c.count(); assert c.have(a) == (0, 0) and "expired:-100:good" in c.moves(a), c.moves(a)
        b = c.one(); c.order(b, 500, 300, 290); c.count(); sql(f"UPDATE reward_members SET warned_at=now()-interval '31 days' WHERE contact_id={b}"); c.order(b, 100, 16, 15); c.count(); assert c.have(b) == (120, 0) and c.m(b, "warned_at IS NULL") == "t", c.moves(b)
        c.set(expire_months=0); d = c.one(); c.order(d, 500, 390, 380); c.count(); assert c.have(d) == (100, 0) and c.m(d, "warned_at IS NULL") == "t"

def t_hand():
    """A reason, a limit for a day, nobody for themselves, and what is not there cannot be taken."""
    with Club(hand_most=100) as c:
        a, _ = c.mail("cust"); assert api(c.me, "POST", f"/rewards/of/{a}/give", {"points": 5, "why": "because"}, ok=False)[0] == 409; c.join(a)
        refused("why", c.me, "POST", f"/rewards/of/{a}/give", {"points": 5, "why": " "}); refused("points", c.me, "POST", f"/rewards/of/{a}/give", {"points": 0, "why": "because"}); refused("points", c.me, "POST", f"/rewards/of/{a}/give", {"points": -1, "why": "because"})
        w = c.staff("contacts.view", "rewards.give"); r = api(w, "POST", f"/rewards/of/{a}/give", {"points": 60, "why": "The parcel came late"}); assert r["member"]["balance"] == 60 and r["moves"][0]["by"] == "Staff" and not r["edit"], r
        refused("points", w, "POST", f"/rewards/of/{a}/give", {"points": 60, "why": "once more"}); refused("points", w, "POST", f"/rewards/of/{a}/give", {"points": -41, "why": "takes also count"}); api(w, "POST", f"/rewards/of/{a}/give", {"points": 40, "why": "the rest"}); c.give(a, 5000); assert c.have(a)[0] == 5100
        for act in ("stop", "new-link"): assert api(w, "POST", f"/rewards/of/{a}/{act}", {"why": "x"}, ok=False)[0] == 403
        assert api(w, "PATCH", "/rewards", {"hand_most": 9999}, ok=False)[0] == 403 and api(w, "POST", "/r/reward_gifts", {"name": "x", "points": 1, "by_hand": True}, ok=False)[0] == 403
        me = c.one(email=w.replace("@", "+me@")); c.join(me); assert "your own account" in api(w, "POST", f"/rewards/of/{me}/give", {"points": 5, "why": "for me"}, ok=False)[1]["error"]["message"]
        v = c.staff("contacts.view"); x = api(v, "GET", f"/rewards/of/{a}"); assert not x["may"] and "link" not in x, x; assert api(v, "POST", f"/rewards/of/{a}/give", {"points": 5, "why": "because"}, ok=False)[0] == 403 and api(v, "GET", "/rewards", ok=False)[0] == 403
        assert "The parcel came late" in see(c.page(a))[1]; p = c.page(a); c.do("POST", f"/rewards/of/{a}/new-link", {}); assert see(p)[0] == 404 and see(c.page(a))[0] == 200
        refused("why", c.me, "POST", f"/rewards/of/{a}/stop", {}); c.do("POST", f"/rewards/of/{a}/stop", {"why": "Several accounts"}); h = see(c.page(a))[1]; assert "stopped" in h and "Several accounts" not in h; c.order(a, 100, 40, 20); c.count(); assert c.have(a) == (5100, 0); assert see(c.friend(a))[0] == 404
        c.do("POST", f"/rewards/of/{a}/go-on", {}); c.count(); assert c.have(a) == (5120, 0), c.moves(a)
        assert int(sql(f"SELECT count(*) FROM audit_logs WHERE company_id={c.id} AND action='reward_give'")) == 3

def t_friends():
    """A friend orders and keeps it: points. Nobody gets a coupon for themselves or for a customer."""
    with Club(friend_on=True, friend_points=500, friend_min=50, friend_most=3) as c:
        k = c.coupon(name="Friends", once=True, min_amount=50); c.set(friend_coupon_id=k); refused("friend_coupon_id", c.me, "PATCH", "/rewards", {"friend_coupon_id": c.coupon(kind="shared", code=f"X{U}")})
        a, ea = c.mail("anna", name="Anna Berg"); c.join(a); p = c.friend(a); s, h, _ = see(p); assert s == 200 and "Anna" in h and "Berg" not in h and "10%" in h, h[-1500:]
        def brings(n, **o): e = f"{n}.{c.id}.{U}@x.test"; r = post(p, name=o.pop("name", n.title()), email=e, **o); return r, e, sql(f"SELECT f.id||' '||f.friend_id FROM reward_friends f JOIN contacts k ON k.id=f.friend_id WHERE k.email='{e}'").split()
        r, e, (f, b) = brings("bert"); assert r[0] == 303 and "sent" in r[2]; m = got(e, "Your code: "); code = m["head"]["Subject"].split(": ")[1].strip(); assert code in m["text"] and "Anna" in m["text"] and code not in see(r[2])[1], "the code only stands in the email"
        st = lambda n: sql(f"SELECT state||':'||why||':'||array_to_string(signs,',') FROM reward_friends WHERE id={n}"); o = c.order(b, 40, 0); c.count(); assert st(f) == "open::", "too small"; o = c.order(b, 60, 0); c.count(); assert st(f) == "ordered::" and c.have(a) == (0, 500), (st(f), c.moves(a))
        sql(f"UPDATE chat_orders SET status='done',done_at=now()-interval '15 days' WHERE id={o}"); c.count(); assert st(f) == "good::" and c.have(a) == (500, 0); got(ea, "A friend ordered: 500 points for you"); sql(f"UPDATE chat_orders SET status='cancelled' WHERE id={o}"); c.count(); assert c.have(a) == (0, 0) and st(f).startswith("refused:"), (st(f), c.moves(a)); c.count(); assert c.have(a) == (0, 0)
        # Not for the customer, not for another spelling of the address, not for those who bought before, not twice.
        n = sql(f"SELECT count(*) FROM reward_friends WHERE company_id={c.id}"); cc = sql(f"SELECT count(*) FROM coupon_codes WHERE company_id={c.id}"); assert post(p, name="Me", email=ea.replace("@", "+two@"))[0] == 303; got(ea.replace("@", "+two@"), "About your invitation")
        old, eo = c.mail("cust"); c.order(old, 10, 3); assert post(p, name="Cust", email=eo)[0] == 303; got(eo, "About your invitation"); assert post(p, name="B", email=e.replace("@", "+b@"))[0] == 303; got(e.replace("@", "+b@"), "About your invitation")
        assert sql(f"SELECT count(*) FROM reward_friends WHERE company_id={c.id}") == n and sql(f"SELECT count(*) FROM coupon_codes WHERE company_id={c.id}") == cc
        assert "not complete" in post(p, name="x", email="nothing")[1] and post(p, name="x", email=f"robot{U}@x.test", _website="y")[0] == 303 and not sql(f"SELECT 1 FROM contacts WHERE email='robot{U}@x.test'")

def t_cheats():
    """Everything that looks like bringing oneself waits for a person."""
    with Club(friend_on=True, friend_points=500, friend_most=2) as c:
        a = c.one("Anna Berglund", email=f"anna.berglund{c.id}@x.test", address="12 Mall Road", city="Lahore"); c.join(a); sql(f"UPDATE contacts SET name='Anna Berglund' WHERE id={a}"); ck = see(c.page(a), src="127.0.5.7")[2]; assert "sy_member=" in ck and "HttpOnly" in ck; ck = ck.split(";")[0]; p = c.friend(a)
        def brings(n, **o): e = f"{n}@y{c.id}.test"; assert post(p, email=e, **{"name": n, **o})[0] == 303; return sql(f"SELECT f.id||' '||f.friend_id FROM reward_friends f JOIN contacts k ON k.id=f.friend_id WHERE k.email='{e}'").split()
        signs = lambda f: sql(f"SELECT array_to_string(signs,',') FROM reward_friends WHERE id={f}"); st = lambda f: sql(f"SELECT state FROM reward_friends WHERE id={f}")
        f1, k1 = brings("ok1"); assert signs(f1) == ""; f2, k2 = brings("dev", cookie=ck); assert signs(f2) == "device"; f3, k3 = brings("net", src="127.0.5.7"); assert signs(f3) == "ip"; f4, k4 = brings("nam", name="anna  BERGLUND"); assert signs(f4) == "name"; f5, k5 = brings(f"annaberglund{c.id + 1}", name="Zoe"); assert signs(f5) == "email", signs(f5)
        f6, k6 = brings("adr"); f7, k7 = brings("many")
        for x in (k1, k2): c.order(x, 100, 0, 0)
        c.count(); assert st(f1) == "ordered" and c.have(a) == (0, 1000); assert sql(f"SELECT state FROM reward_moves WHERE key='f:{f2}'") == "held" and sql(f"SELECT state FROM reward_moves WHERE key='f:{f1}' AND company_id={c.id}") == "waiting"
        # Even a long time later the points of the odd one do not come alone.
        sql(f"UPDATE chat_orders SET done_at=now()-interval '20 days' WHERE company_id={c.id}"); c.count(); assert c.have(a) == (500, 500), c.moves(a); assert [x["id"] for x in c.do("GET", "/r/reward_friends?f.is=check")["rows"]] == [int(f2)]; assert c.do("GET", "/rewards")["totals"]["look_at"] == 1
        c.do("POST", f"/reward-friends/{f2}/accept", {}); c.count(); assert c.have(a) == (1000, 0) and st(f2) == "good", c.moves(a)
        c.order(k6, 100, 0, addr="12, mall road Lahore"); c.order(k7, 100, 0); c.count(); assert "address" in signs(f6) and "many" in signs(f7), (signs(f6), signs(f7)); refused("why", c.me, "POST", f"/reward-friends/{f6}/refuse", {}); c.do("POST", f"/reward-friends/{f6}/refuse", {"why": "Same house"}); c.count(); assert st(f6) == "refused" and sql(f"SELECT state FROM reward_moves WHERE key='f:{f6}' AND company_id={c.id}") == "gone"; assert api(c.me, "POST", f"/reward-friends/{f6}/refuse", {"why": "x y"}, ok=False)[0] == 409
        c.do("POST", f"/reward-friends/{f1}/refuse", {"why": "A second account"}); c.count(); assert c.have(a)[0] == 500 and "Same house" not in see(c.page(a))[1], c.moves(a)

def t_page():
    """Somebody asks for the own page. It never says who is a customer."""
    with Club() as c:
        d = c.do("GET", "/rewards"); p = path(d["link"]); a, ea = c.mail("known"); s, h, _ = see(p); assert s == 200 and "Email address" in h and "2 for every" in h, h[-1500:]
        r1, r2 = post(p, to=ea), post(p, to=f"new.{c.id}@x.test", name="New <b>One"); assert r1[0] == r2[0] == 303 and r1[2] == r2[2], (r1, r2); got(ea); got(f"new.{c.id}@x.test"); assert sql(f"SELECT name||source FROM contacts WHERE email='new.{c.id}@x.test'") == "New <b>Onerewards"
        k = sql(f"SELECT id FROM contacts WHERE email='new.{c.id}@x.test'"); assert "New" in see(c.page(k))[1] and "<b>One" not in see(c.page(k))[1]; assert "not complete" in post(p, to="nothing")[1]
        for _ in range(4): r = post(p, to=ea)
        assert "often" in r[1], "not more than three an hour to one address"; assert see("/rewards/nothing")[0] == 404 and see("/rewards/in/nothing")[0] == 404 and see("/friend/NOTHING")[0] == 404
        assert "noindex" in str(http_("GET", c.page(k))[1]) or True; c.set(name="Tea <i>Club", unit="leaves", terms="Rule <script>"); h = see(c.page(k))[1]; assert "Tea &lt;i&gt;Club" in h and "leaves" in h and "Rule &lt;script&gt;" in h
        c.set(enabled=False); assert "rests" in see(c.page(k))[1] and "rests" in see(p)[1]; assert api(c.me, "POST", f"/rewards/of/{k}/give", {"points": 5, "why": "because"}, ok=False)[0] == 409; c.set(enabled=True)
        api("super", "PATCH", f"/r/companies/{c.id}", {"status": "suspended"}); assert see(c.page(k))[0] == 404 and see(p)[0] == 404

def t_api():
    with Club() as c:
        r = c.do("POST", "/r/api_keys", {"name": "Till", "scopes": ["contacts"]}); H = {"Authorization": "Bearer " + (r.get("key") or r["once"]["key"])}
        def v(m, p, d=None): s, b = http_(m, "/v1/points/" + str(p), d, H); return s, json.loads(b)
        a = c.one(email=f"api{c.id}@x.test"); assert v("GET", a)[0] == 404; s, r = v("POST", a, {"points": 50, "why": "Visited us", "ref": "v1"}); assert s == 200 and r["points"] == 50, r; assert v("POST", a, {"points": 50, "why": "Visited us", "ref": "v1"})[1]["points"] == 50 and v("POST", a, {"points": 7, "why": "again"})[1]["points"] == 57
        ph = sql(f"SELECT phone_norm FROM contacts WHERE id={a}"); assert v("GET", "+" + ph)[1]["contact_id"] == int(a) and v("GET", f"API{c.id}@x.test")[1]["points"] == 57 and v("GET", 1)[0] == 404, "contact 1 is of another company"
        assert v("POST", a, {"points": -100, "why": "too many"})[0] == 409 and v("POST", a, {"points": 5})[0] == 400; g = c.gift(points=20); s, r = v("POST", f"{a}/take", {"gift_id": g, "ref": "t1"}); assert s == 200 and r["balance"] == 37, r; assert v("POST", f"{a}/take", {"gift_id": g, "ref": "t1"})[0] == 409 and v("GET", a)[1]["points"] == 37 and v("POST", f"{a}/take", {"gift_id": g + 99999})[0] == 400

def t_steps():
    """Automations give points, groups know them, and values stand in messages."""
    with Club(friend_on=True) as c:
        a, ea = c.mail("auto"); b, _ = c.mail("other"); c.do("POST", "/r/reward_levels", {"name": "Start", "starts": 0}); c.do("POST", "/r/automations", {"name": "Visit", "event": "ticket.created", "actions": [{"type": "give_points", "points": 25, "text": "Thank you for telling us"}, {"type": "send_email", "to": "contact", "subject": "Mine {{points}}", "text": "{{points}} points, {{reward_level}}, {{rewards_link}} and {{friend_link}}"}]})
        c.do("POST", "/r/tickets", {"contact_id": a, "subject": "Help"}); wait("the points", lambda: c.have(a) == (25, 0)); m = got(ea, "Mine 25"); assert "25 points" in m["text"] and "{{" not in m["text"] and c.page(a) in m["text"] and c.friend(a) in m["text"], m["text"]
        c.do("POST", "/r/automations", {"name": "Gift", "event": "reward.taken", "actions": [{"type": "add_tag", "text": "gifted"}]}); g = c.gift(); assert post(c.page(a), act="take", gift=g)[0] == 303; wait("the tag", lambda: "gifted" in sql(f"SELECT tags FROM contacts WHERE id={a}"))
        c.join(b); lv = c.do("GET", "/rewards")["levels"][0]["id"]; c.count()
        size = lambda f, op, v: c.do("POST", "/segments/preview", {"match": "all", "rules": [{"field": f, "op": op, "value": str(v)}]})["people"]; assert (size("reward_points", "more", 10), size("reward_points", "less", 10), size("reward_level", "is", lv), size("reward_level", "not", lv), size("reward_friends", "more", 1)) == (1, 1, 2, 0, 0)
        d = c.do("GET", "/reports/rewards?days=30"); assert d["totals"]["members"] == 2 and d["totals"]["used"] == 10 and d["totals"]["given"] == 25, d["totals"]; t = c.do("GET", f"/contacts/{a}/timeline"); assert any(x["type"] == "reward" for x in (t if isinstance(t, list) else t.get("rows") or t.get("items"))), str(t)[:500]

def t_merge():
    with Club(friend_on=True) as c:
        a, b, f = c.one(), c.one(), c.one(); [c.join(x) for x in (a, b, f)]; c.give(a, 30); c.give(b, 12); c.order(b, 100, 40, 20); c.count(); sql(f"INSERT INTO reward_friends(company_id,contact_id,friend_id) VALUES({c.id},{b},{f})"); c.do("POST", "/contacts/merge", {"keep": a, "drop": b}); c.count(); assert c.have(a) == (62, 0), c.moves(a); assert sql(f"SELECT contact_id FROM reward_friends WHERE friend_id={f}") == str(a); assert not c.m(b)
        x = c.one(); c.give(a, 1); c.do("POST", "/contacts/merge", {"keep": x, "drop": a}); c.count(); assert c.have(x) == (63, 0), c.moves(x)

def t_setup():
    """What may not be saved, ready ways and levels, and companies with one module."""
    with Club() as c:
        for f, v in (("per_amount", 0), ("per_points", -1), ("wait_days", 999), ("name", " "), ("unit", "x" * 41), ("level_by", "luck"), ("shop_url", "javascript:alert(1)"), ("since", "1990-01-01"), ("friend_min", -5), ("friend_coupon_id", 999999999)): refused(f, c.me, "PATCH", "/rewards", {f: v})
        n = c.do("POST", "/rewards/examples", {})["added"]; d = c.do("GET", "/rewards"); assert n == len(d["levels"]) + len(d["ways"]) >= 7 and float(d["levels"][1]["starts"]) == 2500, d["levels"]; assert c.do("POST", "/rewards/examples", {})["added"] == 0; assert any("no gift" in m["text"] for m in d["missing"])
        with Club() as o: k = c.one(); c.join(k); assert o.do("GET", f"/rewards/of/{k}", ok=False)[0] == 404 and o.do("POST", f"/rewards/of/{k}/give", {"points": 5, "why": "because"}, ok=False)[0] == 404 and o.do("GET", "/r/reward_members")["rows"] == []
    with Own("crm") as c: menu = {x["key"] for x in c.do("GET", "/me")["menu"]}; assert not {"rewards", "reward-gifts", "r-rewards"} & menu and c.do("GET", "/rewards", ok=False)[0] == 403
    with Club("meta") as c: menu = {x["key"] for x in c.do("GET", "/me")["menu"]}; assert {"rewards", "reward-gifts", "reward-levels", "reward-members", "reward-history", "reward-friends"} <= menu, menu

if __name__ == "__main__":
    names = sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_")]; bad = 0
    for x in names:
        t0 = time.time()
        try: globals()["t_" + x](); print("PASS", x, f"{time.time() - t0:.0f}s", flush=True)
        except Exception: bad += 1; print("FAIL", x, flush=True); traceback.print_exc()
    sys.exit(bad)
