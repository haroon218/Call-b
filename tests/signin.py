#!/usr/bin/env python3
"""How people sign in: the second step for everybody, codes for a lost phone, the network of the office, devices, Google, Microsoft and own services with every way to cheat them, domains, new people, the platform.
Needs tests/netmock.py, mailmock.py and dnsmock.py. Usage: python3 tests/signin.py [name ...]"""
import base64, hashlib, hmac, http.client, json, struct, sys, time, traceback, urllib.request
from urllib.parse import parse_qs, urlparse
from live import ENV, api, sql, wait, PORT
from outreach import SRV
U = str(int(time.time()))[-7:]; PW = "A long enough password 1"

def mock(port, path, d=None):
    with urllib.request.urlopen(urllib.request.Request(f"http://127.0.0.1:{port}{path}", None if d is None else json.dumps(d).encode(), {"Content-Type": "application/json"}), timeout=10) as r: return json.loads(r.read() or b"{}")
def oidc(**k): mock(9900, "/_put", {"in": "oidc", "vals": k})
def who(sub, email="", **k): oidc(who={"sub": sub, **({"email": email} if email else {}), "email_verified": True, "name": "Person " + sub, **k})
def totp(secret, step=0):
    n = int(time.time()) // 30 + step; h = hmac.new(base64.b32decode(secret + "=" * (-len(secret) % 8)), struct.pack(">Q", n), hashlib.sha1).digest(); o = h[-1] & 15
    return f"{(struct.unpack('>I', h[o:o + 4])[0] & 0x7fffffff) % 10**6:06d}"

class Browser:
    """One browser with its cookies, at one address of the network."""
    def __init__(s, ip="127.0.0.1", agent="Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0 Safari/537.36"): s.ip, s.agent, s.jar, s.t = ip, agent, {}, ""
    def raw(s, method, url, d=None, token=None, cookies=True):
        u = urlparse(url if "://" in url else "http://localhost:8080" + url); mine = u.port == 8080
        c = http.client.HTTPConnection("127.0.0.1", u.port, timeout=30, source_address=(s.ip, 0)); h = {"Host": u.netloc, "User-Agent": s.agent, "X-Requested-With": "x"}
        if mine and cookies and u.path.startswith("/api/auth") and s.jar: h["Cookie"] = "; ".join(f"{k}={v}" for k, v in s.jar.items())
        if token or token is None and s.t and mine: h["Authorization"] = "Bearer " + (token or s.t)
        c.request(method, u.path + ("?" + u.query if u.query else ""), None if d is None else json.dumps(d), h); r = c.getresponse(); b = r.read()
        if mine:
            for k, v in r.getheaders():
                if k.lower() == "set-cookie":
                    n, v2 = v.split(";")[0].split("=", 1)
                    if v2 and "Max-Age=0" not in v: s.jar[n] = v2
                    else: s.jar.pop(n, None)
        return r.status, b, r.getheader("Location")
    def do(s, method, path, d=None, want=200):
        c, b, _ = s.raw(method, "/api" + path, d); x = json.loads(b or b"{}"); assert want is None or c == want, (method, path, c, x)
        return x if want else (c, x)
    def login(s, email, pw=PW, code="", want=200):
        c, b, _ = s.raw("POST", "/api/auth/login", {"email": email, "password": pw, "code": code}, token=""); x = json.loads(b); assert want is None or c == want, (c, x)
        if c == 200: s.t = x["access"]
        return x if c == 200 else x["error"]
    def refresh(s):
        c, b, _ = s.raw("POST", "/api/auth/refresh", {}, token=""); s.t = json.loads(b).get("access", "") if c == 200 else ""; return c
    def walk(s, url, stop=None):
        """Follows the way over the service and back. Returns where it ends."""
        for _ in range(8):
            if stop and stop in url: return url
            c, b, to = s.raw("GET", url)
            if not to: return f"{c} {url}"
            url = to if "://" in to else "http://localhost:8080" + to
            if urlparse(url).path in ("/", "/login", "/account"): return url.replace("http://localhost:8080", "")
        raise AssertionError("round and round")
    def service(s, n): return s.walk(f"/api/auth/go/{n}")

class Co:
    n = 0
    def __init__(s, people=("ann", "bob"), **k):
        Co.n += 1; s.m = m = f"sign{U}{Co.n}"; s.owner = f"o@{m}.test"
        s.id = api("super", "POST", "/platform/companies", {"name": f"Sign {U} {Co.n}", "slug": m, "timezone": "Asia/Karachi", "country_code": "92", "max_users": 6, "modules": ["crm"], "admin_name": "Owner", "admin_email": s.owner, "admin_password": PW, **k})["id"]
        sql(f"UPDATE users SET must_change_password=false WHERE company_id={s.id}"); s.b = Browser(); s.b.login(s.owner)
        s.roles = {r["name"]: r["id"] for r in s.b.do("GET", "/r/roles")["rows"]}; s.role = s.b.do("POST", "/r/roles", {"name": "Worker", "permissions": ["contacts.view"]})["id"]
        for p in people: s.person(p)
    def person(s, name, role=None, **k):
        e = f"{name}@{s.m}.test"; n = s.b.do("POST", "/r/users", {"name": name.title(), "email": e, "role_id": role or s.role, "password": PW, **k})["id"]; sql(f"UPDATE users SET must_change_password=false WHERE id={n}"); return n
    def mail(s, name): return f"{name}@{s.m}.test"
    def rules(s, want=200, **k): return s.b.do("PUT", "/signin/rules", k, want)
    def way(s, kind="oidc", want=200, **k):
        d = {"kind": kind, "name": "Own service" if kind == "oidc" else "", "issuer": {"oidc": "http://127.0.0.1:9900/oidc/own", "microsoft": "11111111-2222-3333-4444-555555555555"}.get(kind, ""), "client_id": "oidc-client", "secret": "oidc secret/+", **k}
        r = s.b.do("POST", "/signin/ways", d, want); return r["rows"][-1]["id"] if want == 200 else r
    def __enter__(s): return s
    def __exit__(s, *a): sql(f"UPDATE companies SET status='suspended' WHERE id={s.id}")
def err(x): return x["error"]["code"], x["error"].get("field", ""), x["error"]["message"]
def setup_two(b):
    sec = b.do("POST", "/me/totp")["secret"]; c = b.do("PUT", "/me/totp", {"code": totp(sec), "on": True})["codes"]; assert len(set(c)) == 10, c; return sec, c

def t_two_step():
    with Co() as c:
        setup_two(c.b); ann = Browser(); ann.login(c.mail("ann")); r = c.rules(two_step=True, two_step_days=5)
        assert r["rule"]["two_step"] and [p["two_step"] for p in r["people"]] == [False, False, True]
        me = ann.do("GET", "/me"); assert me["two_step_by"] and not me["must_two_step"] and me["perms"], me                    # time to do it
        ann.do("GET", "/r/contacts"); c.rules(two_step_days=0)
        me = ann.do("GET", "/me"); assert me["must_two_step"] and not me["perms"] and not me["menu"], me                       # now nothing else is open
        assert err(ann.do("GET", "/r/contacts", want=403))[0] in ("two_step_needed", "forbidden"); assert err(ann.do("GET", "/home", want=403))[0] == "two_step_needed"
        sec, codes = setup_two(ann); assert ann.do("GET", "/me")["perms"] == ["contacts.view"]; ann.do("GET", "/r/contacts")
        err(ann.do("PUT", "/me/totp", {"code": "zzzzz-zzzzz", "on": False}, 400)); ann.do("PUT", "/me/totp", {"code": codes[9], "on": False}); assert ann.do("GET", "/me")["must_two_step"]; sql(f"UPDATE users SET totp_last_step=0 WHERE email='{c.mail('ann')}'"); sec, codes = setup_two(ann)   # another phone: at once from the beginning
        b = Browser(); assert b.login(c.mail("ann"), want=401)["code"] == "code_needed"
        assert b.login(c.mail("ann"), code="000000", want=401)["code"] == "wrong_code"; assert b.login(c.mail("ann"), code="aaaaa-aaaaa", want=401)["code"] == "wrong_code"
        b.login(c.mail("ann"), code=codes[0].upper().replace("-", " ")); assert b.login(c.mail("ann"), code=codes[0], want=401)["code"] == "wrong_code"  # each code works once
        d = b.do("GET", "/me/devices"); assert (d["codes_left"], d["codes"]) == (9, 10)
        b.do("POST", "/me/codes", {"password": "wrong"}, 400); new = b.do("POST", "/me/codes", {"password": PW})["codes"]; assert not set(new) & set(codes)
        assert Browser().login(c.mail("ann"), code=codes[1], want=401)["code"] == "wrong_code"
        sql(f"UPDATE users SET totp_last_step=0 WHERE email='{c.mail('ann')}'"); k = totp(sec); Browser().login(c.mail("ann"), code=k); assert Browser().login(c.mail("ann"), code=k, want=401)["code"] == "wrong_code"
        # the phone and the codes are gone: an administrator takes it away, somebody with fewer rights cannot
        n = int(sql(f"SELECT id FROM users WHERE email='{c.mail('ann')}'")); boss = int(sql(f"SELECT id FROM users WHERE email='{c.owner}'"))
        c.rules(two_step=False); helper = c.b.do("POST", "/r/roles", {"name": "Helper", "permissions": ["security.edit"]})["id"]; c.person("hal", helper); hal = Browser(); hal.login(c.mail("hal"))
        assert "more access" in err(hal.do("DELETE", f"/signin/people/{boss}/two-step", want=403))[2]; ann.do("DELETE", f"/signin/people/{boss}/two-step", want=403)
        c.b.do("DELETE", f"/signin/people/{n}/two-step"); assert b.do("GET", "/me", want=401); Browser().login(c.mail("ann")); assert sql(f"SELECT count(*) FROM user_codes WHERE user_id={n}") == "0"
        c.b.do("DELETE", f"/signin/people/{boss}/two-step", want=400)
        out = Browser(); assert out.login("admin@bluebird.test", ENV["SEED_PASSWORD"]); assert out.do("DELETE", f"/signin/people/{n}/two-step", want=404)

def t_network():
    with Co() as c:
        far = Browser("127.0.0.9"); far.login(c.mail("ann")); far.do("GET", "/r/contacts")
        f = lambda **k: err(c.rules(400, **k))
        assert f(nets_on=True)[1] == "nets"; assert "lock yourself out" in f(nets_on=True, nets=[{"name": "Office", "net": "10.1.0.0/16"}])[2]
        assert "almost the whole" in f(nets=[{"name": "x", "net": "0.0.0.0/0"}])[2]; assert "is no address" in f(nets=[{"name": "x", "net": "office"}])[2]
        r = c.rules(nets_on=True, nets=[{"name": "Office", "net": "127.0.0.1"}, {"name": "Second", "net": "10.4.5.6/16"}]); assert [n["net"] for n in r["rule"]["nets"]] == ["127.0.0.1/32", "10.4.0.0/16"], r["rule"]
        x = err(far.do("GET", "/r/contacts", want=403)); assert x[0] == "network" and "127.0.0.9" in x[2], x                     # at once, also for somebody who is in
        assert far.refresh() == 403; assert Browser("127.0.0.9").login(c.mail("ann"), want=403)["code"] == "network"
        assert Browser("127.0.0.9").login(c.mail("ann"), "wrong password", want=401)["code"] == "wrong_login"                      # says nothing to a stranger
        Browser().login(c.mail("ann")); p = c.b.do("GET", "/signin/people")["people"]; a = [x for x in p if x["name"] == "Ann"][0]; assert [d["outside"] for d in a["devices"]] == [False, True], a
        c.rules(nets_free=[c.role]); far.refresh(); far.do("GET", "/r/contacts"); c.rules(nets_free=[]); far.do("GET", "/r/contacts", want=403)
        # the platform helps from outside: the rules of a company are not about it
        api("super", "POST", f"/platform/companies/{c.id}/entry/emergency", {"reason": "They locked themselves out", "password": ENV["SEED_PASSWORD"]})  # nobody of the company can let us in
        s = Browser("127.0.0.8"); s.login("super@switchyard.test", ENV["SEED_PASSWORD"]); con = http.client.HTTPConnection("127.0.0.1", PORT, source_address=("127.0.0.8", 0)); con.request("GET", "/api/signin/rules", None, {"Authorization": "Bearer " + s.t, "X-Company": str(c.id)}); assert con.getresponse().status == 200
        assert err(c.rules(400, nets=[]))[1] == "nets"

def t_devices():
    with Co() as c:
        a = Browser(); a.login(c.mail("ann")); b = Browser("127.0.0.3", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1 Version/18.0 Mobile Safari/604.1"); b.login(c.mail("ann"))
        d = a.do("GET", "/me/devices")["rows"]; assert [(x["device"], x["ip"], x["now"]) for x in d] == [("Safari on iPhone", "127.0.0.3", False), ("Chrome on Windows", "127.0.0.1", True)], d
        a.refresh(); a.refresh(); assert len(a.do("GET", "/me/devices")["rows"]) == 2                                              # a new token is no new device
        a.do("DELETE", "/me/devices/" + d[0]["family"]); b.do("GET", "/me", want=401); assert b.refresh() == 401                    # the token it holds ends too
        a.do("DELETE", "/me/devices/" + d[0]["family"], want=404); a.do("DELETE", "/me/devices/x", want=404)
        bob = Browser(); bob.login(c.mail("bob")); f = bob.do("GET", "/me/devices")["rows"][0]["family"]; a.do("DELETE", "/me/devices/" + f, want=404); bob.do("GET", "/me")
        b.login(c.mail("ann")); a.do("DELETE", "/me/devices"); b.do("GET", "/me", want=401); a.do("GET", "/me")
        n = int(sql(f"SELECT id FROM users WHERE email='{c.mail('ann')}'")); c.b.do("DELETE", f"/signin/people/{n}/devices"); a.do("GET", "/me", want=401); assert a.refresh() == 401
        a.login(c.mail("ann")); a.do("POST", "/auth/logout"); a.do("GET", "/me", want=401)                                         # signing out ends the token as well
        # how long a sign-in lasts
        a.login(c.mail("ann")); c.rules(max_days=3); assert a.refresh() == 200; sql(f"UPDATE sessions SET started_at=now()-interval '4 days' WHERE user_id={n}"); assert a.refresh() == 401
        a.login(c.mail("ann")); c.rules(max_days=0, idle_minutes=15); assert a.do("GET", "/me")["idle_minutes"] == 15; sql(f"UPDATE sessions SET created_at=now()-interval '20 minutes' WHERE user_id={n}"); assert a.refresh() == 200
        sql(f"UPDATE sessions SET created_at=now()-interval '27 minutes' WHERE user_id={n}"); assert a.refresh() == 401; assert err(c.rules(400, idle_minutes=2))[1] == "idle_minutes"
        # a letter about a device nobody saw before
        if sql("SELECT count(*) FROM mail_accounts WHERE company_id IS NULL AND enabled") == "0": assert err(c.rules(400, tell_new_device=True, idle_minutes=0))[1] == "tell_new_device"
        c.b.do("POST", "/r/mail_accounts", {"name": "Ours", "from_email": f"team@{c.m}.test", "main": True, **SRV}); c.rules(tell_new_device=True, idle_minutes=0); q = lambda: int(sql(f"SELECT count(*) FROM emails WHERE company_id={c.id} AND kind='security'")); a.login(c.mail("ann")); time.sleep(.4); assert q() == 0  # a known one
        Browser("127.0.0.4", "Mozilla/5.0 (X11; Linux x86_64; rv:130.0) Gecko/20100101 Firefox/130.0").login(c.mail("ann")); wait("the letter", lambda: q() == 1, 5); assert "Firefox on Linux, address 127.0.0.4" in sql(f"SELECT body FROM emails WHERE company_id={c.id} AND kind='security'")

def t_service():
    mock(9900, "/_reset", {})
    with Co() as c:
        w = c.way(); who("s-ann", c.mail("ann")); b = Browser(); end = b.service(w); assert end == "/", end; assert b.refresh() == 200; me = b.do("GET", "/me"); assert me["email"] == c.mail("ann")
        q = mock(9900, "/_state")["oidc"]["asked"][-1]; assert q["redirect_uri"] == "http://localhost:8080/hooks/sign-in" and q["scope"] == "openid email profile", q
        assert b.do("GET", "/me/devices")["rows"][0]["way"] == "Own service"; assert sql(f"SELECT detail->>'by' FROM audit_logs WHERE company_id={c.id} AND action='login' ORDER BY id DESC LIMIT 1") == "Own service"
        # the subject counts from now on, not the address
        who("s-ann", "new-address@elsewhere.test"); b = Browser(); assert b.service(w) == "/"; b.refresh(); assert b.do("GET", "/me")["email"] == c.mail("ann")
        who("s-thief", c.mail("ann")); assert Browser().service(w) == "/login?sign=other"                                           # somebody else got her address there
        who("s-x", "nobody@example.com"); assert Browser().service(w) == "/login?sign=unknown"; who("s-x", "admin@northwind.test"); assert Browser().service(w) == "/login?sign=unknown"
        who("s-x", "super@switchyard.test"); assert Browser().service(w) == "/login?sign=unknown"                                   # a company never opens the platform
        who("s-bob", c.mail("bob"), email_verified=False); assert Browser().service(w) == "/login?sign=unknown"; who("s-bob", c.mail("bob"), email_verified=None); assert Browser().service(w) == "/login?sign=unknown"
        c.b.do("PUT", f"/signin/ways/{w}", {"trust_email": True}); assert Browser().service(w) == "/"
        who("s-ann", cancel=True); assert Browser().service(w) == "/login?sign=stopped"
        n = int(sql(f"SELECT id FROM users WHERE email='{c.mail('bob')}'")); c.b.do("PATCH", f"/r/users/{n}", {"status": "disabled"}); who("s-bob"); assert Browser().service(w) == "/login?sign=unknown"
        r = c.b.do("GET", "/signin/ways"); assert r["rows"][0]["people"] == 2 and "secret" not in json.dumps(r["rows"]) and r["address"].endswith("/login?c=" + c.m), r
        pub = lambda q="": json.loads(Browser().raw("GET", "/api/auth/ways" + q)[1]); assert pub("?c=" + c.m)["ways"] == [{"id": w, "kind": "oidc", "name": "Own service"}]; assert pub("?c=northwind")["company"] == "" and w not in [x["id"] for x in pub()["ways"]]
        # turned off, and a company that is suspended
        who("s-ann"); b = Browser(); assert b.service(w) == "/" and b.refresh() == 200; c.b.do("PUT", f"/signin/ways/{w}", {"enabled": False}); assert Browser().service(w) == "/login?sign=service"
        c.b.do("PUT", f"/signin/ways/{w}", {"enabled": True}); c.b.do("PUT", f"/signin/ways/{w}", {"client_id": "second-client"}, 400); c.b.do("PUT", f"/signin/ways/{w}", {"client_id": "second-client", "secret": "second-secret"})
        assert sql(f"SELECT count(*) FROM signin_links WHERE way_id={w}") == "0"; b.do("GET", "/me", want=401)                       # another client: nobody is known, nobody stays in
        oidc(basic=True); c.b.do("PUT", f"/signin/ways/{w}", {"client_id": "oidc-client", "secret": "oidc secret/+"}); time.sleep(.1); who("s-ann", c.mail("ann"))
        x = Browser().service(w); assert x == "/", (x, sql(f"SELECT last_error FROM signin_ways WHERE id={w}")); c.b.do("DELETE", f"/signin/ways/{w}"); assert Browser().service(w) == "/login?sign=service"

def t_cheats():
    """Everything that a wrong answer of the service, a thief or another website could try."""
    mock(9900, "/_reset", {}); now = int(time.time())
    with Co() as c:
        w = c.way(); why = lambda: sql(f"SELECT last_error FROM signin_ways WHERE id={w}"); who("s-ann", c.mail("ann"))
        for name, claims, word in [("another program", {"aud": "someone-else"}, "audience"), ("another service", {"iss": "https://accounts.google.com"}, "another service"), ("too old", {"exp": now - 600}, "expired"), ("no end", {"exp": None}, "exp"),
                                   ("another sign-in", {"nonce": "x"}, "does not belong"), ("nobody", {"sub": ""}, "does not belong"), ("several programs", {"aud": ["oidc-client", "other"], "azp": "other"}, "another program"), ("from tomorrow", {"iat": now + 90000}, "issued")]:
            oidc(claims=claims); assert Browser().service(w) == "/login?sign=service", name; assert word in why(), (name, why())
        oidc(claims={}, key="thief"); assert Browser().service(w) == "/login?sign=service" and "signature" in why(), why()
        oidc(key="k1", alg="none"); assert Browser().service(w) == "/login?sign=service", why(); oidc(alg="HS256"); assert Browser().service(w) == "/login?sign=service"; oidc(alg="RS256"); assert Browser().service(w) == "/" and why() == ""
        # the link of a finished sign-in in the browser of somebody else, twice, too old, made up
        b = Browser(); at = b.walk(f"/api/auth/go/{w}", stop="/hooks/sign-in"); other = Browser(); assert other.walk(at) == "/login?sign=old" and other.refresh() == 401
        back = b.walk(at, stop="/api/auth/back"); assert b.walk(back) == "/"; assert b.walk(back) == "/login?sign=old"
        b = Browser(); at = b.walk(f"/api/auth/go/{w}", stop="/api/auth/back"); sql("UPDATE signin_states SET at=now()-interval '16 minutes' WHERE verifier<>''"); assert b.walk(at) == "/login?sign=old"
        assert b.walk("/api/auth/back?state=made-up&code=x") == "/login?sign=old"; assert b.walk("/api/auth/back?state=&code=") == "/login?sign=old"
        # a new key of the service works at once, a key that it took back does not
        time.sleep(0); oidc(names=["k1", "k2"], key="k2"); r = Browser().service(w); assert r in ("/", "/login?sign=service"); wait("the new key", lambda: Browser().service(w) == "/", 40)
        # the second step stays unless the service is trusted with it
        a = Browser(); a.login(c.mail("ann")); sec, codes = setup_two(a); b = Browser(); assert b.service(w) == "/login?sign=code"; assert b.refresh() == 401
        t = Browser(); assert json.loads(t.raw("POST", "/api/auth/code", {"code": codes[0]})[1])["error"]["code"] == "old"                    # the code in another browser is worth nothing
        assert json.loads(b.raw("POST", "/api/auth/code", {"code": "111111"})[1])["error"]["code"] == "wrong_code"; s, x, _ = b.raw("POST", "/api/auth/code", {"code": codes[0]}); assert s == 200, x; assert b.refresh() == 200
        b = Browser(); b.service(w); [b.raw("POST", "/api/auth/code", {"code": "111111"}) for _ in range(6)]; assert b.raw("POST", "/api/auth/code", {"code": codes[1]})[0] == 410   # six tries
        setup_two(c.b); c.b.do("PUT", f"/signin/ways/{w}", {"trust_second": True}); assert Browser().service(w) == "/"; c.rules(two_step=True, two_step_days=0); who("s-bob", c.mail("bob")); b = Browser(); assert b.service(w) == "/"; b.refresh(); assert not b.do("GET", "/me")["must_two_step"]
        p = Browser(); p.login(c.mail("bob")); assert p.do("GET", "/me")["must_two_step"]                                               # with the password he needs it
        c.b.do("PUT", f"/signin/ways/{w}", {"trust_second": False}); wait("he needs it now", lambda: b.do("GET", "/me")["must_two_step"], 12)

def t_kinds():
    mock(9900, "/_reset", {})
    with Co(("ann", "bob", "cat")) as c:
        f = lambda kind="oidc", **k: err(c.way(kind, 400, **k))[1:]
        assert f("microsoft", issuer="common")[0] == "issuer"; assert f("microsoft", issuer="")[0] == "issuer"; assert f(issuer="ftp://x.test")[0] == "issuer"; assert f(name="")[0] == "name"; assert f(secret="")[0] == "secret"; assert f(client_id="")[0] == "client_id"
        assert f(issuer="http://127.0.0.1:9900/oidc/nothing")[0] == "issuer"; assert "everybody with a Google account" in f("google", make_people=True, role_id=c.role)[1]; assert f(make_people=True)[0] == "role_id"; assert f(domains=["no domain"])[0] == "domains"
        ms = c.way("microsoft"); who("m-ann", preferred_username=c.mail("ann").upper()); oidc(who={"sub": "m-ann", "preferred_username": c.mail("ann").upper(), "name": "Ann"}); assert Browser().service(ms) == "/"
        g = c.way("google"); who("g-ann", c.mail("ann")); assert Browser().service(g) == "/login?sign=unknown"                             # Google does not answer for this address
        who("g-ann", c.mail("ann"), hd=f"{c.m}.test"); assert Browser().service(g) == "/"; who("g-bob", c.mail("bob"), hd="x.test", email_verified=False); assert Browser().service(g) == "/login?sign=unknown"
        c.b.do("PUT", f"/signin/ways/{g}", {"domains": ["other.test"]}); who("g-bob", c.mail("bob"), hd="x.test"); assert Browser().service(g) == "/login?sign=unknown"; assert mock(9900, "/_state")["oidc"]["asked"][-1]["hd"] == "other.test"
        c.b.do("PUT", f"/signin/ways/{g}", {"domains": [" @" + c.m + ".test ", ""]}); assert Browser().service(g) == "/"
        # new people by themselves, as many as the plan has
        w = c.way(make_people=True, role_id=c.role, domains=[c.m + ".test"]); who("n1", f"new1@{c.m}.test"); b = Browser(); assert b.service(w) == "/"; b.refresh(); me = b.do("GET", "/me"); assert me["name"] == "Person n1" and me["perms"] == ["contacts.view"] and not me["must_change_password"], me
        who("n2", "new@stranger.test"); assert Browser().service(w) == "/login?sign=unknown"; who("n3", f"new3@{c.m}.test"); assert Browser().service(w) == "/"; who("n4", f"new4@{c.m}.test"); assert Browser().service(w) == "/login?sign=full"
        # who can set this up: only somebody who may do everything
        r = c.b.do("POST", "/r/roles", {"name": "Security", "permissions": ["security.edit"]})["id"]; sql(f"UPDATE users SET role_id={r} WHERE email='{c.mail('cat')}'"); cat = Browser(); cat.login(c.mail("cat")); cat.do("GET", "/signin/ways")
        assert "open every account" in err(cat.do("POST", "/signin/ways", {"kind": "oidc", "name": "Mine", "issuer": "http://127.0.0.1:9900/oidc/own", "client_id": "oidc-client", "secret": "oidc secret/+"}, 403))[2]; cat.do("PUT", f"/signin/ways/{w}", {"trust_email": True}, 403)
        a = Browser(); a.login(c.mail("bob")); [a.do(m, p, {}, 403) for m, p in (("GET", "/signin/rules"), ("PUT", "/signin/rules"), ("GET", "/signin/ways"), ("GET", "/signin/people"), ("GET", "/platform/signin/rules"), ("POST", "/platform/signin/ways"))]
        o = Browser(); o.login("admin@bluebird.test", ENV["SEED_PASSWORD"]); o.do("PUT", f"/signin/ways/{w}", {"name": "x"}, 404); o.do("DELETE", f"/signin/ways/{w}", want=404)

def t_only_service():
    mock(9900, "/_reset", {})
    with Co() as c:
        assert err(c.rules(400, password_for="roles"))[1:] == ("password_for", "Connect Google, Microsoft or your own service first. Without it nobody could sign in.") or sql("SELECT count(*) FROM signin_ways WHERE company_id IS NULL") != "0"
        w = c.way(); assert "lock yourself out" in err(c.rules(400, password_for="roles"))[2]; own = int(sql(f"SELECT role_id FROM users WHERE email='{c.owner}'")); c.rules(password_for="roles", password_roles=[own])
        assert Browser().login(c.mail("ann"), want=403)["code"] == "use_service"; assert Browser().login(c.mail("ann"), "wrong", want=401)["code"] == "wrong_login"; Browser().login(c.owner)
        assert "with this service only" in err(c.b.do("DELETE", f"/signin/ways/{w}", want=409))[2]; assert "with this service only" in err(c.b.do("PUT", f"/signin/ways/{w}", {"enabled": False}, 409))[2]
        # the owner connects the service, then the password can go for everybody
        b = Browser(); b.login(c.owner); assert b.do("POST", f"/me/ways/{w}", {"password": "wrong"}, 400); u = b.do("POST", f"/me/ways/{w}", {"password": PW})["url"]; who("own-1", "private@elsewhere.test"); assert b.walk(u) == "/account?sign=linked"
        l = b.do("GET", "/me/ways")["rows"]; assert l[0]["linked"] and l[0]["email"] == "private@elsewhere.test"; x = Browser(); assert x.service(w) == "/" and x.refresh() == 200 and x.do("GET", "/me")["email"] == c.owner
        c.rules(password_for="roles", password_roles=[]); assert Browser().login(c.owner, want=403)["code"] == "use_service"; x.do("DELETE", f"/me/ways/{w}", want=409)
        # one account of the service opens one person
        c.rules(password_for="all"); a = Browser(); a.login(c.mail("ann")); u = a.do("POST", f"/me/ways/{w}", {"password": PW})["url"]; assert a.walk(u) == "/account?sign=taken"
        b.do("DELETE", f"/me/ways/{w}"); x.do("GET", "/me", want=401)
        # an invited person never needs the password that others know
        n = c.person("dan"); sql(f"UPDATE users SET must_change_password=true WHERE id={n}"); who("s-dan", c.mail("dan")); d = Browser(); assert d.service(w) == "/"; d.refresh(); assert not d.do("GET", "/me")["must_change_password"]; d.do("GET", "/r/contacts")

def t_domains():
    mock(9900, "/_reset", {})
    with Co() as c, Co(()) as c2:
        w = c.way(); dom = c.m + ".test"; add = lambda x, d, want=200: x.b.do("POST", "/signin/domains", {"domain": d}, want); r = add(c, "@" + dom.upper())["domains"][0]; add(c, dom, 409); add(c, "not a domain", 400)
        find = lambda: json.loads(Browser().raw("POST", "/api/auth/ways", {"email": "somebody@" + dom})[1])["ways"]; assert find() == []
        chk = lambda x, i: x.b.do("POST", f"/signin/domains/{i}/check")["domains"][0]["ok_at"]; assert not chk(c, r["id"]); mock9531 = lambda v: urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:9531/_set", json.dumps({"_signin." + dom: v}).encode())).read()
        mock9531({"TXT": ["something else", r["code"]]}); assert chk(c, r["id"]); assert [x["id"] for x in find()] == [w]; assert json.loads(Browser().raw("GET", "/api/auth/ways")[1])["find"]
        # another company that says the same gets nothing until it can write the record
        r2 = add(c2, dom)["domains"][0]; assert not chk(c2, r2["id"]); assert [x["id"] for x in find()] == [w]; mock9531({"TXT": [r2["code"]]}); assert chk(c2, r2["id"]); assert find() == []
        c.b.do("DELETE", f"/signin/domains/{r2['id']}", want=404); assert not chk(c, r["id"]); mock9531(None)

def t_platform():
    """The services of the platform, and the rules for the people who run it."""
    mock(9900, "/_reset", {}); sql("DELETE FROM signin_rules WHERE company_id IS NULL"); P = "/platform/signin"; s = Browser(); s.login("super@switchyard.test", ENV["SEED_PASSWORD"]); ids = []
    def way(kind): r = s.do("POST", P + "/ways", {"kind": kind, "client_id": "oidc-client", "secret": "oidc secret/+", "make_people": True, "role_id": 1}); ids.append(r["rows"][-1]["id"]); assert not r["rows"][-1]["make_people"]; return ids[-1]
    try:
        with Co() as c:
            g, m = way("google"), way("microsoft"); assert {g, m} <= {x["id"] for x in json.loads(Browser().raw("GET", "/api/auth/ways")[1])["ways"]}
            who("g1", c.mail("ann"), hd="x"); b = Browser(); assert b.service(g) == "/"; b.refresh(); assert b.do("GET", "/me")["email"] == c.mail("ann")
            who("m1", c.mail("ann")); assert Browser().service(m) == "/login?sign=unknown"                                       # anyone can write any address into a directory of their own
            who("g2", "super@switchyard.test", hd="switchyard.test"); assert Browser().service(g) == "/login?sign=unknown"           # the platform is never found by an address
            u = b.do("POST", f"/me/ways/{m}")["url"]; who("m1", c.mail("ann"), tid="99999999-0000-0000-0000-000000000000"); assert b.walk(u) == "/account?sign=linked"; assert Browser().service(m) == "/"
            b.do("GET", "/me"); c.b.do("POST", f"/me/ways/{g}", {"password": PW}); u = c.b.do("POST", f"/me/ways/{g}", {"password": PW})["url"]; who("g-own", "own@private.test"); assert c.b.walk(u) == "/account?sign=linked"; assert Browser().service(g) == "/"; c.rules(password_for="roles")
            s.do("DELETE", f"{P}/ways/{m}"); ids.remove(m); assert c.m[4:11] in err(s.do("DELETE", f"{P}/ways/{g}", want=409))[2]; assert "with this service only" in err(s.do("PUT", f"{P}/ways/{g}", {"enabled": False}, 409))[2]; c.rules(password_for="all")
            c.rules(shared_ways=False); assert Browser().service(g) == "/login?sign=unknown"; b.do("POST", f"/me/ways/{g}", want=404); assert json.loads(Browser().raw("GET", "/api/auth/ways?c=" + c.m)[1])["company"] == ""
            u = s.do("POST", f"/me/ways/{g}", {"password": ENV["SEED_PASSWORD"]})["url"]; who("g2", "me@private.test"); assert s.walk(u) == "/account?sign=linked"; x = Browser(); assert x.service(g) == "/"; x.refresh(); assert x.do("GET", "/me")["super"]
            s.do("PUT", P + "/rules", {"nets_on": True, "nets": [{"name": "Me", "net": "127.0.0.1"}]}); assert Browser("127.0.0.5").login("super@switchyard.test", ENV["SEED_PASSWORD"], want=403)["code"] == "network"; Browser("127.0.0.5").login(c.mail("bob"))
            r = s.do("GET", P + "/people")["people"]; assert all(p["email"].endswith("@switchyard.test") for p in r) and r[0]["devices"]; n = int(sql(f"SELECT id FROM users WHERE email='{c.mail('bob')}'")); s.do("DELETE", f"{P}/people/{n}/devices", want=404)
    finally:
        sql("DELETE FROM signin_rules WHERE company_id IS NULL"); [sql(f"DELETE FROM signin_ways WHERE id={i}") for i in ids]; time.sleep(5.2)

if __name__ == "__main__":
    bad = 0
    for k, f in [(k[2:], f) for k, f in list(globals().items()) if k.startswith("t_") and (len(sys.argv) < 2 or k[2:] in sys.argv[1:])]:
        t = time.time()
        try: f(); print(f"PASS  {k} ({time.time() - t:.1f} s)", flush=True)
        except Exception: bad += 1; print("FAIL  " + k); traceback.print_exc()
    sys.exit(bad)
