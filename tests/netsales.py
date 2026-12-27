#!/usr/bin/env python3
"""Sales and good leads told back to Google, LinkedIn and TikTok: apps, sign-in, what is sent and what is not, waiting for cancelled orders, hashed people, errors, sign-ins that end, what became of a sale at Google, rights
Needs netmock :9900. Usage: python3 tests/netsales.py [name ...]"""
import datetime, hashlib, json, sys, time, traceback, urllib.parse, urllib.request, urllib.error
from live import BASE, api, http_, sql, tokens, wait
from providers import refused
from networks import Net, google
from outreach import U
G = {"customer": "123-456-7890", "lead": "1111", "sale": "2222"}
def mk(path, d=None): return json.loads(urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:9900" + path, json.dumps(d).encode() if d is not None else None, {"Content-Type": "application/json"}), timeout=15).read())
def apps():
    for p in ("google", "linkedin"): api("super", "PUT", f"/platform/net-apps/{p}", {"client_id": {"google": "g-client", "linkedin": "li-client"}[p], "secret": {"google": "g-secret", "linkedin": "li-secret"}[p]})
class NoFollow(urllib.request.HTTPRedirectHandler):
    def redirect_request(s, *a): return None
def back(url):
    """Follows the way back from the network to the panel."""
    try: urllib.request.build_opener(NoFollow).open(url, timeout=15); raise AssertionError("no redirect")
    except urllib.error.HTTPError as e: assert e.code == 302, e.code; to = e.headers["Location"]
    return to, {k: v[0] for k, v in urllib.parse.parse_qs(urllib.parse.urlparse(to).query).items()}
sha = lambda t: hashlib.sha256(t.encode()).hexdigest()

class Co(Net):
    def start(s, provider, n): return s.do("POST", "/net/signin", {"provider": provider, "goal": "sales", "ref": n})["url"]
    def sign(s, provider, n):
        r = mk("/" + s.start(provider, n).split("/", 3)[3] + "&now=1"); return s.do("POST", "/net/signin/finish", back(r["back"])[1])
    def on(s, kind="google", **k):
        n = s.net(kind, kind.title())
        if kind != "tiktok": s.sign(kind, n)
        d = {"google": G, "linkedin": {"account": "5123456", "sale": "701"}, "tiktok": {"pixel": "CPIXEL123456", "sale": "Purchase", "lead": "Lead"}}[kind]
        s.do("PUT", f"/networks/{n}/sales", {"on": True, "sales": {**d, **k}, **({"key": "tt-key"} if kind == "tiktok" else {})}); sql(f"UPDATE networks SET sales_since=now()-interval '40 days' WHERE id={n}"); return n
    def click(s, k, days=1, **c):
        w = sql(f"SELECT id FROM sites WHERE company_id={s.id}") or str(s.do("POST", "/r/sites", {"name": "Shop", "domains": ["https://shop.test"]})["id"])
        v = sql(f"SELECT id FROM visitors WHERE company_id={s.id} AND contact_id={k}") or sql(f"INSERT INTO visitors(company_id,site_id,key,contact_id) VALUES({s.id},{w},md5(random()::text),{k}) RETURNING id").split()[0]
        sql(f"INSERT INTO visits(company_id,site_id,visitor_id,way,source,click,landing,started_at) VALUES({s.id},{w},{v},'ads','x','{json.dumps(c)}','/sofas',now()-interval '{days} days')")
    def rows(s, more=""): return json.loads(sql(f"SELECT coalesce(json_agg(r ORDER BY r.id),'[]') FROM ad_results r WHERE company_id={s.id} {more}"))
    def sent(s, n=1): return wait(f"{n} sent", lambda: (lambda l: l if len(l) >= n else None)(s.rows("AND status='sent'")), 50)
def calls(at, has): return [x for x in mk("/_state")["log"] if at in x["at"] and has in json.dumps(x["body"])]
def two(): time.sleep(33)  # two rounds, so that nothing more comes

def t_apps():
    apps(); r = api("super", "GET", "/platform/net-apps"); assert {x["provider"] for x in r["rows"]} >= {"google", "linkedin"} and all(x["set"] for x in r["rows"] if x["provider"] in ("google", "linkedin")) and r["back"] == BASE.replace("127.0.0.1", urllib.parse.urlparse(r["back"]).hostname) + "/hooks/signin", r
    assert "secret" not in json.dumps(r)
    for who in ("admin", "bilal"): assert api(who, "GET", "/platform/net-apps", ok=False)[0] == 403
    with Co("outreach") as c:
        r = {x["provider"]: x for x in c.do("GET", "/net/apps")["rows"]}; assert r["google"]["shared"] and not r["google"]["set"] and not r["google"]["client_id"], "the company does not see the app of the platform"
        refused("client_id", c.me, "PUT", "/net/apps/google", {"client_id": " "}); refused("secret", c.me, "PUT", "/net/apps/google", {"client_id": "g-own"}); assert c.do("PUT", "/net/apps/other", {"client_id": "x", "secret": "y"}, ok=False)[0] == 404
        c.do("PUT", "/net/apps/google", {"client_id": "g-own", "secret": "g-own-secret"}); n = c.net(); assert "client_id=g-own" in c.start("google", n); c.sign("google", n)
        c.do("PUT", "/net/apps/google", {"client_id": "g-own"}); assert c.do("GET", "/net/apps")["rows"][0]["logins"] == 1, "nothing changed, so the sign-in stays"
        assert c.do("GET", f"/networks/{n}/sales")["own"]
        c.do("PUT", "/net/apps/google", {"client_id": "g-client", "secret": "g-secret"}); v = c.do("GET", f"/networks/{n}/sales"); assert v["login"] is None, "a sign-in of another app is worth nothing"
        c.do("DELETE", "/net/apps/google"); assert c.do("DELETE", "/net/apps/google", ok=False)[0] == 404; assert "client_id=g-client" in c.start("google", n)
        assert sql(f"SELECT count(*) FROM audit_logs WHERE company_id={c.id} AND entity='net_apps'") == "4" and "own-secret" not in sql(f"SELECT string_agg(detail::text,'') FROM audit_logs WHERE company_id={c.id}")
        assert sql(f"SELECT count(*) FROM net_apps WHERE secret_enc LIKE '%secret%'") == "0"

def t_signin():
    apps()
    with Co("outreach") as c, Co("outreach") as d:
        n = c.net(); u = c.start("google", n); q = {k: v[0] for k, v in urllib.parse.parse_qs(urllib.parse.urlparse(u).query).items()}
        assert "datamanager" in q["scope"] and q["access_type"] == "offline" and q["prompt"] == "consent" and q["redirect_uri"].endswith("/hooks/signin") and len(q["state"]) >= 24, q
        r = mk("/" + u.split("/", 3)[3] + "&now=1"); to, x = back(r["back"]); assert urllib.parse.urlparse(to).path == "/signed-in", to
        assert d.do("POST", "/net/signin/finish", x, ok=False)[0] == 400, "another company"
        f = c.do("POST", "/net/signin/finish", x); assert (f["name"], f["ref"], f["network"]) == ("ads@shop.test", n, "Google"), f; assert c.do("POST", "/net/signin/finish", x, ok=False)[0] == 400, "twice"
        t = json.loads(sql(f"SELECT row_to_json(l) FROM net_logins l WHERE company_id={c.id}")); assert "g-token" not in json.dumps(t), "tokens are sealed"
        v = c.do("GET", f"/networks/{n}/sales"); assert v["login"]["name"] == "ads@shop.test" and "token" not in json.dumps(v), v
        # another person of the same company cannot finish what somebody else started
        role = sql(f"SELECT role_id FROM users WHERE company_id={c.id}"); mail = f"two{U}@{c.me.split('@')[1]}"; c.do("POST", "/r/users", {"name": "Second", "email": mail, "password": "My-Own-Pass-78", "role_id": int(role)})
        k, b = http_("POST", "/api/auth/login", {"email": mail, "password": "My-Own-Pass-78"}); tok = json.loads(b)["access"]
        x = back(mk("/" + c.start("google", n).split("/", 3)[3] + "&now=1")["back"])[1]; k, b = http_("POST", "/api/net/signin/finish", x, {"Authorization": "Bearer " + tok}); assert k in (400, 403), (k, b); c.do("POST", "/net/signin/finish", x)
        # stopped, too old, unknown, a strange address
        x = back(mk("/" + c.start("google", n).split("/", 3)[3] + "&now=1")["stop"])[1]; k, e = c.do("POST", "/net/signin/finish", x, ok=False); assert k == 400 and "stopped" in e["error"]["message"], e
        x = back(mk("/" + c.start("google", n).split("/", 3)[3] + "&now=1")["back"])[1]; sql(f"UPDATE net_states SET at=now()-interval '2 hours' WHERE state='{x['state']}'"); assert c.do("POST", "/net/signin/finish", x, ok=False)[0] == 400
        to, x = back(BASE + "/hooks/signin?state=zzz&code=1&next=https://evil.test"); assert "evil" not in to and to.startswith(r["back"].split("/hooks")[0]), to; assert c.do("POST", "/net/signin/finish", x, ok=False)[0] == 400
        # not everything was allowed, no token for later, the network is down
        for body, word in (({"access_token": "a", "refresh_token": "b", "scope": "openid email", "expires_in": 9}, "allow"), ({"access_token": "a", "scope": q["scope"], "expires_in": 9}, "one hour"), ({}, "without a token")):
            x = back(mk("/" + c.start("google", n).split("/", 3)[3] + "&now=1")["back"])[1]; mk("/_next", {"at": "gtoken", "has": x["code"], "status": 200, "body": body}); k, e = c.do("POST", "/net/signin/finish", x, ok=False); assert k == 400 and word in e["error"]["message"], e
        assert c.do("GET", f"/networks/{n}/sales")["login"], "the old sign-in still works"
        for b in ({"provider": "tiktok", "goal": "sales", "ref": n}, {"provider": "google", "goal": "all", "ref": n}): refused("provider", c.me, "POST", "/net/signin", b)
        refused("ref", c.me, "POST", "/net/signin", {"provider": "linkedin", "goal": "sales", "ref": n}); refused("ref", c.me, "POST", "/net/signin", {"provider": "google", "goal": "sales", "ref": d.net()})
        i = c.do("GET", f"/networks/{n}/sales")["login"]["id"]; assert d.do("DELETE", f"/net/logins/{i}", ok=False)[0] == 404; c.do("DELETE", f"/net/logins/{i}"); assert c.do("GET", f"/networks/{n}/sales")["login"] is None

def t_settings():
    apps()
    with Co("outreach") as c, Co("outreach") as d:
        n = c.net(); p = f"/networks/{n}/sales"; refused("login", c.me, "PUT", p, {"on": True, "sales": G}); c.sign("google", n)
        for f, k in (("customer", {"customer": "12345"}), ("customer", {"customer": ""}), ("manager", {"manager": "abc"}), ("sale", {"sale": "", "lead": ""}), ("sale", {"sale": "Purchase"}), ("wait", {"wait": 9}), ("wait", {"wait": -1})): refused(f, c.me, "PUT", p, {"on": True, "sales": {**G, **k}})
        v = c.do("PUT", p, {"on": True, "sales": G}); assert v["on"] and v["sales"]["customer"] == "1234567890" and not v["sales"]["people"], v; since = sql(f"SELECT sales_since FROM networks WHERE id={n}")
        v = c.do("PUT", p, {"sales": {"wait": 3}}); assert v["on"] and v["sales"]["sale"] == "2222" and v["sales"]["wait"] == 3, v; assert sql(f"SELECT sales_since FROM networks WHERE id={n}") == since
        assert c.do("POST", p + "/test", {})["text"].startswith("Google accepts"); x = calls("events:ingest", "validateOnly")[-1]["body"]; assert x["validateOnly"] is True
        c.do("PUT", p, {"sales": {"sale": "9999"}}); k, e = c.do("POST", p + "/test", {}, ok=False); assert k == 400 and "conversion action" in e["error"]["message"], e
        c.do("PUT", p, {"sales": {"customer": "9999999999"}}); k, e = c.do("POST", p + "/test", {}, ok=False); assert k == 400 and "permission" in e["error"]["message"], e
        assert not c.do("PUT", p, {"on": False})["on"] and sql(f"SELECT sales_since IS NULL FROM networks WHERE id={n}") == "t"
        r = c.do("GET", "/net/sales")["rows"]; assert [x["id"] for x in r] == [n] and r[0]["sale"], r
        for m, a, b in (("GET", p, None), ("PUT", p, {"on": False}), ("POST", p + "/test", {})): assert d.do(m, a, b, ok=False)[0] == 404, (m, a)
        o = c.net("other", "Own system"); assert c.do("GET", f"/networks/{o}/sales", ok=False)[0] == 404
        t = c.net("tiktok", "Tok"); p = f"/networks/{t}/sales"; refused("pixel", c.me, "PUT", p, {"on": True, "sales": {"sale": "Purchase"}}); refused("key", c.me, "PUT", p, {"on": True, "sales": {"pixel": "CPIXEL123456", "sale": "Purchase"}}); refused("sale", c.me, "PUT", p, {"sales": {"sale": "Anything"}})
        v = c.do("PUT", p, {"on": True, "key": "tt-key", "sales": {"pixel": "CPIXEL123456", "sale": "Purchase"}}); assert v["key"] is True and "tt-key" not in json.dumps(v)
        refused("code", c.me, "POST", p + "/test", {}); c.do("POST", p + "/test", {"code": "TEST" + U}); x = calls("event/track", "TEST" + U)[-1]["body"]; assert x["test_event_code"] == "TEST" + U and x["event_source"] == "web", x
        c.do("PUT", p, {"key": "wrong"}); k, e = c.do("POST", p + "/test", {"code": "T"}, ok=False); assert k == 400 and "token" in e["error"]["message"], e
    for who in ("ayesha", "zari"): assert api(who, "PUT", "/net/apps/google", {"client_id": "x", "secret": "y"}, ok=False)[0] == 403 and api(who, "POST", "/net/signin", {}, ok=False)[0] == 403

def t_google():
    """One sale after one click, once, with nothing about the person in it."""
    apps()
    with Co("outreach", "crm") as c:
        c.on(); a, b, e, f, g = (c.one(email=f"p{i}{c.id}@shop.test") for i in range(5)); X = f"X{c.id}"
        c.click(a, 5, gclid=X + "old"); c.click(a, 2, gclid=X + "new", gbraid="GB"); c.deal(a, 250.5, 1)
        c.deal(b, 99, 1)                                        # no click
        c.click(e, 1, gclid=X + "late"); c.deal(e, 77, 3)       # bought before the click
        c.click(f, 95, gclid=X + "far"); c.deal(f, 66, 1)       # too long ago
        c.click(g, 1, ttclid=X + "tik"); c.deal(g, 55, 0)       # of another network
        r = [x for x in c.sent() if x["event"] == "sale"]; z = c.one(); c.do("POST", "/contacts/merge", {"keep": z, "drop": a}); two()  # two contacts become one: still one sale
        l = calls("events:ingest", X); sales = [x for x in l if x["body"]["destinations"][0]["productDestinationId"] == "2222"]; assert len(sales) == 1 and len(c.rows("AND event='sale'")) == 1, (len(l), c.rows())
        q = sales[0]["body"]; ev = q["events"][0]; assert ev["adIdentifiers"] == {"gclid": X + "new"} and ev["conversionValue"] == 250.5 and ev["currency"] == "USD" and "userData" not in ev and "consent" not in q, q
        assert abs(datetime.datetime.fromisoformat(ev["eventTimestamp"].replace("Z", "+00:00")).timestamp() - time.time() + 86400) < 120 and ev["transactionId"] == f"sy-{r[0]['id']}", ev
        t = c.do("GET", "/r/ad_results")["rows"][0]; assert t["origin"] == "Google" and t["status"] == "sent", t; x = c.do("GET", "/net/sales")["rows"][0]; assert x["sent"] >= 1 and x["amount"] == 250.5 and not x["failed"], x

def t_leads():
    """Good leads are told once, and only of people that the ad brought."""
    apps()
    with Co("outreach", "crm") as c:
        n = c.on(sale=""); X = f"L{c.id}"; assert c.send(google(c.key, X, email=1) | {"gcl_id": X + "form"})[1]["new"]; k = int(c.leads(n)[0]["contact_id"]); old = c.one(); c.click(old, 1, gclid=X + "old"); sql(f"UPDATE contacts SET created_at=now()-interval '30 days',status='customer' WHERE id={old}")
        new = c.one(); c.click(new, 0.01, gclid=X + "web"); two(); assert not c.rows(), "not good yet"
        for i in (k, new): c.do("PATCH", f"/r/contacts/{i}", {"status": "qualified"})
        sql(f"UPDATE ad_leads SET filled_at=now()-interval '5 minutes' WHERE network_id={n}"); c.sent(2); c.do("PATCH", f"/r/contacts/{k}", {"status": "customer"}); two(); r = c.rows(); assert len(r) == 2 and {x["contact_id"] for x in r} == {k, new}, r
        l = [x["body"] for x in calls("events:ingest", X)]; assert {x["destinations"][0]["productDestinationId"] for x in l} == {"1111"} and all("conversionValue" not in x["events"][0] for x in l), l
        assert {json.dumps(x["events"][0]["adIdentifiers"], sort_keys=True) for x in l} == {json.dumps({"gclid": X + "form", "leadId": X}), json.dumps({"gclid": X + "web"})}, l

def t_people():
    """Hashed email address and phone number only if the company wants it, the way each network asks for it."""
    apps()
    with Co("outreach", "crm") as c:
        n = c.on(people=True, agreed=True, manager="555-555-5555"); X = f"P{c.id}"; mail = f"Sara.Malik{c.id}+shop@Gmail.com"; k = c.one(email=mail); c.click(k, 2, wbraid=X + "w"); c.deal(k, 40, 1); c.sent(); q = calls("events:ingest", X)[-1]["body"]; ph = "+" + sql(f"SELECT phone_norm FROM contacts WHERE id={k}")
        assert q["consent"] == {"adUserData": "CONSENT_GRANTED", "adPersonalization": "CONSENT_GRANTED"} and q["destinations"][0]["loginAccount"]["accountId"] == "5555555555" and q["destinations"][0]["operatingAccount"]["accountId"] == "1234567890", q
        assert q["events"][0]["userData"]["userIdentifiers"] == [{"emailAddress": sha(f"saramalik{c.id}@gmail.com")}, {"phoneNumber": sha(ph)}], q; assert "malik" not in json.dumps(q).lower()
        t = c.on("tiktok", people=True); l = c.on("linkedin", people=True); k = c.one(email=mail.replace("Sara", "Hira")); c.click(k, 2, ttclid=X + "t"); c.click(k, 2, li_fat_id=X + "l"); c.deal(k, 41, 1); c.sent(3); low = mail.replace("Sara", "Hira").lower(); ph = "+" + sql(f"SELECT phone_norm FROM contacts WHERE id={k}")
        u = calls("event/track", X)[-1]["body"]["data"][0]["user"]; assert u["email"] == [sha(low)] and u["phone"] == [sha(ph)], u
        u = {x["idType"]: x["idValue"] for x in calls("conversionEvents", X)[-1]["body"]["user"]["userIds"]}; assert u == {"LINKEDIN_FIRST_PARTY_ADS_TRACKING_UUID": X + "l", "SHA256_EMAIL": sha(low), "SHA256_PHONE": sha(ph[1:])}, u

def t_wait():
    """Sales wait until they are sure: a cancelled one is never told."""
    apps()
    with Co("outreach", "crm") as c:
        n = c.on(wait=3); X = f"W{c.id}"; a, b = c.one(), c.one(); c.click(a, 5, gclid=X + "a"); c.click(b, 5, gclid=X + "b"); c.deal(a, 10, 1); c.deal(b, 20, 1); two(); assert not c.rows("AND event='sale'"), "too early"
        sql(f"UPDATE deals SET stage_id=(SELECT id FROM stages WHERE company_id={c.id} AND kind='lost' LIMIT 1) WHERE contact_id={b}"); sql(f"UPDATE deals SET closed_at=closed_at-interval '2 days 1 hour' WHERE company_id={c.id}"); wait("the sale", lambda: c.rows("AND event='sale' AND status='sent'"), 50); two(); r = c.rows("AND event='sale'"); assert [x["contact_id"] for x in r] == [a], r
        # only sales since it was switched on, and none from a company that is closed or a network that is off
        sql(f"UPDATE networks SET sales_since=now() WHERE id={n}"); c.do("PUT", f"/networks/{n}/sales", {"sales": {"wait": 0}}); d = c.one(); c.click(d, 5, gclid=X + "d"); c.deal(d, 30, 1); e = c.one(); c.click(e, 1, gclid=X + "e"); c.do("PATCH", f"/r/networks/{n}", {"enabled": False}); c.deal(e, 31, 0); two(); assert len(c.rows("AND event='sale'")) == 1
        api("super", "PATCH", f"/r/companies/{c.id}", {"status": "suspended"}); sql(f"UPDATE networks SET enabled=true WHERE id={n}"); two(); assert len(c.rows("AND event='sale'")) == 1; api("super", "PATCH", f"/r/companies/{c.id}", {"status": "active"}); wait("the last one", lambda: [x["contact_id"] for x in c.rows("AND event='sale'")] == [a, e], 50)

def t_errors():
    """Trouble at the network is tried again, a refusal is not, and a sign-in that ended waits for a person."""
    apps()
    with Co("outreach", "crm") as c:
        n = c.on(); X = f"E{c.id}"; hurry = lambda: sql(f"UPDATE ad_results SET next_at=now() WHERE company_id={c.id} AND status='waiting'")
        def sale(name, amount): k = c.one(); sql(f"UPDATE contacts SET created_at=now()-interval '30 days' WHERE id={k}"); c.click(k, 2, gclid=X + name); return k, c.deal(k, amount, 1)
        for s in (503, 429): mk("/_next", {"at": "ingest", "has": X + "busy", "status": s})
        a = sale("busy", 1)[0]; r = wait("a try", lambda: c.rows(f"AND contact_id={a} AND tries=1"), 50)[0]; assert r["status"] == "waiting" and r["problem"], r; hurry(); wait("a second try", lambda: c.rows(f"AND contact_id={a} AND tries=2"), 50); hurry(); r = wait("sent", lambda: c.rows(f"AND contact_id={a} AND status='sent'"), 50)[0]; assert not r["problem"]
        mk("/_next", {"at": "ingest", "has": X + "no", "status": 400, "body": {"error": {"code": 400, "message": "Something is wrong with it."}}}); b = sale("no", 2)[0]; r = wait("refused", lambda: c.rows(f"AND contact_id={b} AND status='failed'"), 50)[0]; assert "wrong with it" in r["problem"] and r["tries"] == 1, r
        # an old token is renewed without anybody noticing
        old = sql(f"SELECT token_enc FROM net_logins WHERE company_id={c.id}"); sql(f"UPDATE net_logins SET token_until=now() WHERE company_id={c.id}"); d = sale("old", 3)[0]; wait("sent", lambda: c.rows(f"AND contact_id={d} AND status='sent'"), 50); assert sql(f"SELECT token_enc FROM net_logins WHERE company_id={c.id}") != old
        # taken back at Google: the token is refused, and so is the renewal
        mk("/_next", {"at": "ingest", "has": X + "gone", "status": 401}); login = sql(f"SELECT id FROM net_logins WHERE company_id={c.id}"); app = sql("SELECT secret_enc FROM net_apps WHERE provider='google' AND company_id IS NULL")
        c.do("PUT", "/net/apps/google", {"client_id": "g-client", "secret": "not-the-secret"}); sql(f"UPDATE net_logins SET app_id=(SELECT id FROM net_apps WHERE company_id={c.id}) WHERE id={login}")
        e = sale("gone", 4)[0]; r = wait("waits for a person", lambda: c.rows(f"AND contact_id={e} AND problem LIKE 'Waits%'"), 50)[0]; assert r["status"] == "waiting"; v = c.do("GET", f"/networks/{n}/sales"); assert "Sign in again" in v["login"]["problem"], v; assert c.do("GET", "/net/sales")["rows"][0]["problem"]
        k, m = c.do("POST", f"/networks/{n}/sales/test", {}, ok=False); assert k == 400 and "Sign in again" in m["error"]["message"], m
        c.do("DELETE", "/net/apps/google"); assert c.do("GET", f"/networks/{n}/sales")["login"] is None; c.sign("google", n); wait("sent after all", lambda: c.rows(f"AND contact_id={e} AND status='sent'"), 50)

def t_fate():
    """Google checks a sale later. What it says then is shown in plain words."""
    apps()
    with Co("outreach", "crm") as c:
        c.on(lead=""); X = f"F{c.id}"; who = {}
        mk("/_put", {"in": "fate", "vals": {X + "bad": "CLICK_NOT_FOUND", X + "new": "TOO_RECENT_CLICK", X + "odd": "SOMETHING_ELSE", X + "slow": "PROCESSING"}})
        for i, x in enumerate(("good", "bad", "new", "odd", "slow")): who[x] = c.one(); c.click(who[x], 2, gclid=X + x); c.deal(who[x], 10 + i, 1)
        r = c.sent(5); assert all(x["request"] and x["look_at"] for x in r), r; sql(f"UPDATE ad_results SET look_at=now() WHERE company_id={c.id}")
        def done(): l = {x["contact_id"]: x for x in c.rows()}; return l if l[who["good"]]["look_at"] is None and l[who["bad"]]["status"] == "failed" and l[who["odd"]]["status"] == "failed" and l[who["new"]]["status"] == "waiting" else None
        l = wait("what became of them", done, 50); assert "does not know this click" in l[who["bad"]]["problem"] and "something else" in l[who["odd"]]["problem"], l; x = l[who["slow"]]; assert x["status"] == "sent" and x["look_at"], x; assert l[who["good"]]["status"] == "sent" and not l[who["good"]]["problem"]

def t_linkedin():
    apps()
    with Co("outreach", "crm") as c:
        n = c.net("linkedin", "LinkedIn"); p = f"/networks/{n}/sales"; c.sign("linkedin", n); v = c.do("GET", p); assert v["login"]["name"] and v["login"]["ends"], v
        l = c.do("GET", p + "/goals?account=5123456")["rows"]; assert {"id": "701", "name": "Old purchase", "type": "PURCHASE"} in l and not {"702", "703"} & {x["id"] for x in l}, l; k, e = c.do("GET", p + "/goals?account=1111111", ok=False); assert k == 400 and "no access" in e["error"]["message"], e
        g = c.do("POST", p + "/goals", {"account": "5123456", "what": "lead"}); assert g["type"] == "QUALIFIED_LEAD" and g["id"] in [x["id"] for x in c.do("GET", p + "/goals?account=5123456")["rows"]], g; refused("account", c.me, "POST", p + "/goals", {"account": "5123456", "what": "x"})
        c.do("PUT", p, {"on": True, "sales": {"account": "5123456", "sale": "701", "lead": g["id"]}}); assert "knows the goals" in c.do("POST", p + "/test", {})["text"]; sql(f"UPDATE networks SET sales_since=now()-interval '40 days' WHERE id={n}")
        X = f"I{c.id}"; k = c.one(); c.click(k, 2, li_fat_id=X); sql(f"UPDATE contacts SET created_at=now()-interval '30 days' WHERE id={k}"); c.deal(k, 1200, 1); c.sent(); q = calls("conversionEvents", X)[-1]["body"]
        assert q["conversion"] == "urn:lla:llaPartnerConversion:701" and q["conversionValue"] == {"currencyCode": "USD", "amount": "1200.00"} and q["user"] == {"userIds": [{"idType": "LINKEDIN_FIRST_PARTY_ADS_TRACKING_UUID", "idValue": X}]} and q["eventId"].startswith("sy-"), q
        urn = "urn:li:leadGenFormResponse:" + X; k = c.one(); sql(f"INSERT INTO ad_leads(company_id,network_id,external_id,contact_id,filled_at) VALUES({c.id},{n},'{urn}',{k},now()-interval '5 minutes')"); c.do("PATCH", f"/r/contacts/{k}", {"status": "qualified"}); c.sent(2); q = calls("conversionEvents", urn)[-1]["body"]; assert q["user"] == {"userIds": [], "lead": urn} and q["conversion"].endswith(":" + g["id"]) and "conversionValue" not in q, q
        # a warning a week before the sign-in ends, once
        assert sql(f"SELECT warned_at IS NULL FROM net_logins WHERE company_id={c.id}") == "t"; sql(f"UPDATE net_logins SET token_until=now()+interval '5 days',created_at=now()-interval '55 days' WHERE company_id={c.id}"); wait("the warning", lambda: sql(f"SELECT warned_at IS NOT NULL FROM net_logins WHERE company_id={c.id}") == "t", 70); c.sign("linkedin", n); assert sql(f"SELECT count(*)||' '||count(warned_at) FROM net_logins WHERE company_id={c.id}") == "1 0", "the new sign-in took the place of the old one"
        c.do("PUT", p, {"sales": {"sale": "12345"}}); k, e = c.do("POST", p + "/test", {}, ok=False); assert k == 400 and "12345" in e["error"]["message"], e

def t_tiktok():
    with Co("outreach", "crm") as c:
        n = c.on("tiktok"); X = f"T{c.id}"; k = c.one(); sql(f"UPDATE contacts SET created_at=now()-interval '30 days' WHERE id={k}"); c.click(k, 2, ttclid=X + "a"); c.deal(k, 75, 1); f = c.one(); sql(f"UPDATE contacts SET created_at=now()-interval '60 days' WHERE id={f}"); c.click(f, 35, ttclid=X + "far"); c.deal(f, 76, 1); c.sent(); two(); l = calls("event/track", X); assert len(l) == 1 and len(c.rows()) == 1, "28 days, not more"
        q = l[0]["body"]; e = q["data"][0]; assert (q["event_source"], q["event_source_id"], e["event"], e["properties"], e["user"], e["page"]) == ("web", "CPIXEL123456", "Purchase", {"currency": "USD", "value": 75}, {"ttclid": X + "a"}, {"url": "https://shop.test/sofas"}) and "test_event_code" not in q, q
        # a lead of a TikTok form cannot be found without the CRM set
        k = c.one(); sql(f"INSERT INTO ad_leads(company_id,network_id,external_id,contact_id,filled_at) VALUES({c.id},{n},'{X}lead',{k},now()-interval '5 minutes')"); c.do("PATCH", f"/r/contacts/{k}", {"status": "qualified"}); r = wait("not found", lambda: c.rows("AND status='failed'"), 50)[0]; assert "email address" in r["problem"], r
        c.do("PUT", f"/networks/{n}/sales", {"sales": {"set": "7300000000"}}); assert c.do("POST", f"/networks/{n}/sales/again", {})["count"] == 1; c.sent(2); q = calls("event/track", X + "lead")[-1]["body"]; e = q["data"][0]; assert (q["event_source"], q["event_source_id"], e["event"], e["lead"]) == ("crm", "7300000000", "Good lead", {"lead_id": X + "lead", "lead_event_source": "CRM"}) and "page" not in e, q
        # TikTok says no with 200
        c.do("PUT", f"/networks/{n}/sales", {"key": "old-key"}); k = c.one(); sql(f"UPDATE contacts SET created_at=now()-interval '30 days' WHERE id={k}"); c.click(k, 2, ttclid=X + "b"); c.deal(k, 5, 1); r = wait("refused", lambda: c.rows(f"AND contact_id={k} AND status='failed'"), 50)[0]; assert "Access token" in r["problem"], r

if __name__ == "__main__":
    names = sys.argv[1:] or [k[2:] for k in globals() if k.startswith("t_")]; bad = 0
    for n in names:
        try: globals()["t_" + n](); print("ok  ", n, flush=True)
        except Exception: bad += 1; print("FAIL", n, flush=True); traceback.print_exc()
    sys.exit(bad > 0)
