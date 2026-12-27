#!/usr/bin/env python3
"""LinkedIn pages, TikTok, YouTube and Google Business: sign-in and what is found, what fits, posts with files and choices, waiting for the network, errors, sign-ins that end, reviews on Google with answers, rights
Needs netmock :9900. Usage: python3 tests/channels.py [name ...]"""
import datetime, io, json, struct, sys, time, traceback, urllib.parse, urllib.request, uuid, zlib
from live import BASE, api, http_, sql, tokens, wait
from providers import refused
from netsales import Co, back, mk
from outreach import U
APPS = {"google": ("g-client", "g-secret"), "linkedin_pages": ("li-pages", "li-pages-secret"), "tiktok": ("tt-client", "tt-secret")}
GOAL = {"linkedin": ("linkedin_pages", "pages"), "tiktok": ("tiktok", "posts"), "youtube": ("google", "youtube"), "business": ("google", "business")}
DAY = lambda n: (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(days=n)).strftime("%Y-%m-%dT10:00:00Z"); AT = DAY(60)
def apps():
    for p, (c, k) in APPS.items(): api("super", "PUT", f"/platform/net-apps/{p}", {"client_id": c, "secret": k})
def png(w=60, h=40): 
    c = lambda t, d: struct.pack(">I", len(d)) + t + d + struct.pack(">I", zlib.crc32(t + d)); return b"\x89PNG\r\n\x1a\n" + c(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0)) + c(b"IDAT", zlib.compress((b"\0" + bytes([40, 90, 200]) * w) * h)) + c(b"IEND", b"")
def mp4(size=30000): return b"\0\0\0\x18ftypmp42\0\0\0\0mp42isom" + bytes(size - 24)
def upload(who, name, mime, data):
    b = uuid.uuid4().hex; raw = (f'--{b}\r\nContent-Disposition: form-data; name="file"; filename="{name}"\r\nContent-Type: {mime}\r\n\r\n').encode() + data + f"\r\n--{b}--\r\n".encode()
    r = urllib.request.Request(BASE + "/api/files", raw, {"Content-Type": f"multipart/form-data; boundary={b}", "Authorization": "Bearer " + tokens[who][0]}); return json.loads(urllib.request.urlopen(r, timeout=60).read())["id"]

class Ch(Co):
    def join(s, kind):
        p, g = GOAL[kind]; u = s.do("POST", "/net/signin", {"provider": p, "goal": g})["url"]; return s.do("POST", "/net/signin/finish", back(mk("/" + u.split("/", 3)[3] + "&now=1")["back"])[1])
    def chans(s, kind=""): return [x for x in s.do("GET", "/r/net_channels?size=100")["rows"] if kind in ("", x["kind"])]
    def file(s, film=False, **k): return upload(s.me, "a.mp4" if film else "a.png", "video/mp4" if film else "image/png", mp4(**k) if film else png(**k))
    def post(s, *ch, ok=True, **k):
        d = {"kind": "post", "text": "New sofas in our shop", "channels": list(ch), **k}
        if not ok: return d
        return s.do("POST", "/social/posts", d)["id"]
    def no(s, field, *ch, **k): refused(field, s.me, "POST", "/social/posts", s.post(*ch, ok=False, **k))
    def look(s, n): return json.loads(sql(f"SELECT json_agg(t ORDER BY t.id) FROM post_targets t WHERE post_id={n}"))
    def out(s, n, state="done", secs=60):
        def f():
            l = s.look(n); assert state == "failed" or all(x["state"] != "failed" for x in l), l; return l if all(x["state"] == state for x in l) else None
        return wait(f"post {state}", f, secs)
def there(ext): return next(x for x in mk("/_state")["posts"] if x["id"] == ext)
def log(at): return [x for x in mk("/_state")["log"] if at in x["at"]]

def t_signin():
    with Ch("outreach") as c, Ch("outreach") as d:
        r = c.do("GET", "/net/channels/ready"); assert all(r[k]["ready"] for k in GOAL) and r["linkedin"]["app"] == "linkedin_pages", r
        u = c.do("POST", "/net/signin", {"provider": "tiktok", "goal": "posts"})["url"]; q = dict(urllib.parse.parse_qsl(urllib.parse.urlparse(u).query)); assert q["client_key"] == "tt-client" and "client_id" not in q and q["scope"] == "user.info.basic,video.publish", q
        assert c.do("POST", "/net/signin", {"provider": "tiktok", "goal": "pages"}, ok=False)[0] == 400
        assert c.join("linkedin")["found"] == 2; assert c.join("business")["found"] == 2; assert c.join("youtube")["name"]; assert c.join("tiktok")["name"] == "Northwind Shop"
        l = c.chans(); assert sorted((x["kind"], x["name"]) for x in l) == [("business", "Northwind Karachi, Karachi"), ("business", "Northwind Lahore, Lahore"), ("linkedin", "Northwind Outlet"), ("linkedin", "Northwind Traders"), ("tiktok", "Northwind Shop"), ("youtube", "Northwind TV")], l
        assert all(x["enabled"] and x["login"] for x in l) and d.chans() == [] and "enc" not in json.dumps(l)
        c.join("linkedin"); assert len(c.chans("linkedin")) == 2 and sql(f"SELECT count(*) FROM net_logins WHERE company_id={c.id} AND goal='pages'") == "1", "signing in again changes nothing else"
        a = c.chans("linkedin")[0]["id"]; assert d.do("PATCH", f"/r/net_channels/{a}", {"enabled": False}, ok=False)[0] == 404; d.no("channels", a)
        c.do("PATCH", f"/r/net_channels/{a}", {"enabled": False}); c.no("channels", a); assert c.do("POST", "/r/net_channels", {"kind": "tiktok", "name": "x"}, ok=False)[0] in (403, 404, 405)
        c.do("DELETE", f"/r/net_channels/{a}"); assert len(c.chans("linkedin")) == 1

def t_many():  # more than five: a person chooses
    old = mk("/_state")["pages"]; mk("/_set", {"pages": {str(6000 + i): f"Page {i}" for i in range(7)}})
    try:
        with Ch("outreach") as c: assert c.join("linkedin")["found"] == 7 and not any(x["enabled"] for x in c.chans())
        mk("/_set", {"pages": {}})
        with Ch("outreach") as c:
            u = c.do("POST", "/net/signin", {"provider": "linkedin_pages", "goal": "pages"})["url"]; s, e = c.do("POST", "/net/signin/finish", back(mk("/" + u.split("/", 3)[3] + "&now=1")["back"])[1], ok=False); assert s == 400 and "Nothing was found" in e["error"]["message"], e
            assert sql(f"SELECT count(*) FROM net_logins WHERE company_id={c.id}") == "0"
    finally: mk("/_set", {"pages": old})

def t_fits():
    with Ch("outreach") as c:
        for k in GOAL: c.join(k)
        li, tt, yt, gb = (c.chans(k)[0]["id"] for k in GOAL); p, f = c.file(), c.file(True); at = AT; o = lambda n, **k: {"at": at, "options": {str(n): k}}
        c.no("accounts"); c.no("channels", li, kind="story", files=[p]); c.no("text", li, text="x" * 3001); c.no("files", li, files=[p, f]); c.no("text", li, text="")
        c.no("files", tt, **o(tt, who="SELF_ONLY")); c.no("who", tt, files=[f], at=at); c.no("who", tt, files=[f], **o(tt, who="EVERYONE")); c.no("who", tt, files=[f], **o(tt, who="SELF_ONLY", partner=True)); c.no("text", tt, files=[f], text="x" * 2201, **o(tt, who="SELF_ONLY"))
        c.no("files", yt, files=[p]); c.no("title", yt, files=[f], **o(yt, title="x" * 101)); c.no("title", yt, files=[f], text=""); c.no("text", yt, files=[f], text="a < b"); c.no("who", yt, files=[f], **o(yt, who="PUBLIC"))
        c.no("text", gb, text="x" * 1501); c.no("files", gb, files=[f]); c.no("button", gb, **o(gb, button="BUY")); c.no("link", gb, **o(gb, button="SHOP")); c.no("files", gb, kind="reel", files=[p])
        n = c.post(li, tt, yt, draft=True); assert len(c.look(n)) == 3, "a draft may still lack things"
        n = c.post(li, tt, yt, files=[f], channel_texts={str(yt): "For YouTube"}, at=at, options={str(tt): {"who": "SELF_ONLY", "comments": True}}); l = c.look(n); assert [x["body"] for x in l] == [None, None, "For YouTube"] or sorted(str(x["body"]) for x in l) == ["For YouTube", "None", "None"], l
        r = c.do("GET", f"/social/calendar?from={DAY(50)}&to={DAY(80)}")["planned"][0]; assert {x["channel"] for x in r["targets"]} == {"linkedin", "tiktok", "youtube"} and next(x for x in r["targets"] if x["channel"] == "tiktok")["options"] == {"who": "SELF_ONLY", "comments": True}, r
        c.do("PUT", f"/social/posts/{n}", {"kind": "post", "text": "Other", "channels": [li], "at": at}); assert len(c.look(n)) == 1; c.do("DELETE", f"/social/posts/{n}")

def t_linkedin():
    with Ch("outreach") as c:
        c.join("linkedin"); l = c.chans(); n = next(x["id"] for x in l if x["name"] == "Northwind Traders")
        a = c.post(n, text="Sale (only today) #sofa_week 50% off [now] #home", link="https://shop.test/sale", options={str(n): {"title": "Our sale"}}); x = there(c.out(a)[0]["external_id"])
        assert x["author"] == "urn:li:organization:5001" and x["commentary"] == r"Sale \(only today\) #sofa\_week 50% off \[now\] #home" and x["content"] == {"article": {"source": "https://shop.test/sale", "title": "Our sale"}}, x
        a = c.post(n, files=[c.file()], link="https://shop.test/a_b"); x = there(c.out(a)[0]["external_id"]); assert x["content"]["media"]["id"].startswith("urn:li:image:") and r"a\_b" in x["commentary"], x
        a = c.post(n, files=[c.file(), c.file()]); x = there(c.out(a)[0]["external_id"]); assert len(x["content"]["multiImage"]["images"]) == 2
        a = c.post(n, files=[c.file(True, size=10 << 20)], kind="reel"); x = there(c.out(a)[0]["external_id"]); v = mk("/_state")["files"][x["content"]["media"]["id"]]; assert v["parts"] == 3 and x["content"]["media"]["title"] == "New sofas in our shop", (x, v)
        mk("/_put", {"in": "fate", "vals": {"video": "BAD_CODEC"}}); a = c.post(n, files=[c.file(True)]); e = c.out(a, "failed")[0]; mk("/_put", {"in": "fate", "vals": {"video": ""}}); assert "BAD_CODEC" in e["problem"], e
        c.do("POST", f"/social/posts/{a}/again"); c.out(a)

def t_tiktok():
    with Ch("outreach") as c:
        c.join("tiktok"); n = c.chans()[0]["id"]; o = c.do("GET", f"/net/channels/{n}/options"); assert o["name"] == "Northwind Shop" and o["who"] == ["PUBLIC_TO_EVERYONE", "MUTUAL_FOLLOW_FRIENDS", "SELF_ONLY"] and o["comments"] and not o["stitch"] and o["seconds"] == 300, o
        a = c.post(n, files=[c.file(True)], options={str(n): {"who": "PUBLIC_TO_EVERYONE", "comments": True, "stitch": True, "own": True}}); t = c.out(a)[0]; x = there(t["container"]); i = x["post_info"]
        assert t["external_id"].startswith("73") and not i["disable_comment"] and i["disable_duet"] and i["disable_stitch"] and i["brand_organic_toggle"] and not i["brand_content_toggle"] and i["title"] == "New sofas in our shop", (t, i)
        a = c.post(n, files=[c.file(w=2000, h=1500), c.file()], options={str(n): {"who": "SELF_ONLY", "title": "Sofas"}}); t = c.out(a)[0]; x = there(t["container"]); u = x["source_info"]["photo_images"]; assert len(u) == 2 and x["post_info"]["title"] == "Sofas" and x["post_info"]["disable_comment"], x
        b = urllib.request.urlopen(BASE + urllib.parse.urlparse(u[0]).path, timeout=20).read(); assert b[:2] == b"\xff\xd8", "not a JPEG"
        i = 2
        while b[i + 1] not in (0xC0, 0xC2): i += 2 + int.from_bytes(b[i + 2:i + 4], "big")
        assert (int.from_bytes(b[i + 7:i + 9], "big"), int.from_bytes(b[i + 5:i + 7], "big")) == (1440, 1080)
        for key, part in (("audit", "has not approved the app"), ("tiktok", "too long or too short")):
            mk("/_put", {"in": "fate", "vals": {key: "duration_check_failed"}}); a = c.post(n, files=[c.file(True)], options={str(n): {"who": "PUBLIC_TO_EVERYONE"}}); e = c.out(a, "failed")[0]; mk("/_put", {"in": "fate", "vals": {key: ""}}); assert part in e["problem"], e
        mk("/_put", {"in": "fate", "vals": {"domain": "x"}}); a = c.post(n, files=[c.file()], options={str(n): {"who": "SELF_ONLY"}}); e = c.out(a, "failed")[0]; mk("/_put", {"in": "fate", "vals": {"domain": ""}}); assert "address of this server" in e["problem"], e
        a = c.post(n, files=[c.file(True, size=70 << 20)], options={str(n): {"who": "SELF_ONLY"}}); t = c.out(a, secs=90)[0]; l = [x for x in log("/tt-up/" + t["container"])]; assert [x["body"]["bytes"] >> 20 for x in l] == [32, 38], [x["body"] for x in l]

def t_renew():  # TikTok takes a refresh token only once
    with Ch("outreach") as c:
        c.join("tiktok"); n = c.chans()[0]["id"]; L = f"FROM net_logins WHERE company_id={c.id}"; sql(f"UPDATE net_logins SET token_until=now() WHERE company_id={c.id}")
        import threading; r = []; l = [threading.Thread(target=lambda: r.append(c.do("GET", f"/net/channels/{n}/options")["name"])) for _ in range(6)]; [x.start() for x in l]; [x.join() for x in l]; assert len(r) == 6, r
        assert sql(f"SELECT problem {L}") == ""; sql(f"UPDATE net_logins SET token_until=now() WHERE company_id={c.id}"); assert c.do("GET", f"/net/channels/{n}/options")["name"], "the new one works too"
        mk("/_next", {"at": "/tttoken", "has": "refresh_token\"", "status": 200, "times": 1, "body": {"error": "invalid_grant", "error_description": "Refresh token is invalid or expired."}}); sql(f"UPDATE net_logins SET token_until=now() WHERE company_id={c.id}")
        a = c.post(n, files=[c.file(True)], options={str(n): {"who": "SELF_ONLY"}}); e = c.out(a, "failed")[0]; assert "Sign in again under Channels" in e["problem"], e; assert "has ended" in c.chans()[0]["login_problem"]
        c.join("tiktok"); assert c.chans()[0]["login_problem"] in ("", None) and c.chans()[0]["id"] == n; c.do("POST", f"/social/posts/{a}/again"); c.out(a)

def t_youtube():
    with Ch("outreach") as c:
        c.join("youtube"); n = c.chans()[0]["id"]; f = c.file(True)
        a = c.post(n, files=[f], text="Our new sofas\nSoft and strong. #sofa #home", link="https://shop.test/x", options={str(n): {"who": "unlisted", "kids": False}}); x = there(c.out(a)[0]["external_id"])
        assert x["snippet"]["title"] == "Our new sofas" and x["snippet"]["tags"] == ["sofa", "home"] and x["snippet"]["description"].endswith("https://shop.test/x") and x["status"] == {"privacyStatus": "unlisted", "selfDeclaredMadeForKids": False}, x
        mk("/_put", {"in": "fate", "vals": {"quota": "x"}}); a = c.post(n, files=[f]); e = c.out(a, "failed")[0]; mk("/_put", {"in": "fate", "vals": {"quota": ""}}); assert "no more videos through this app today" in e["problem"], e

def t_business():
    with Ch("outreach") as c:
        c.join("business"); n = next(x["id"] for x in c.chans() if "Lahore" in x["name"])
        a = c.post(n, files=[c.file()], link="https://shop.test/x", options={str(n): {"button": "SHOP"}}); x = there(c.out(a)[0]["external_id"]); assert x["id"].startswith("accounts/42/locations/701/localPosts/") and x["callToAction"] == {"actionType": "SHOP", "url": "https://shop.test/x"} and x["media"][0]["sourceUrl"].startswith("http"), x
        a = c.post(n, options={str(n): {"button": "CALL"}}); assert there(c.out(a)[0]["external_id"])["callToAction"] == {"actionType": "CALL"}
        a = c.post(n); assert "callToAction" not in there(c.out(a)[0]["external_id"])
        mk("/_next", {"at": f"/locations/701/localPosts", "status": 429, "times": 1, "body": {"error": {"message": "slow down"}}}); a = c.post(n); wait("asked to wait", lambda: "asked us to wait" in c.look(a)[0]["problem"]); sql(f"UPDATE post_targets SET next_at=now() WHERE post_id={a}"); c.out(a)

def rev(i, stars, text, days=0, **k): 
    t = (datetime.datetime.now(datetime.timezone.utc) - datetime.timedelta(days=days)).isoformat().replace("+00:00", "Z"); return {"reviewId": f"{U}-{i}", "reviewer": {"displayName": f"Person {i}"}, "starRating": stars, "comment": text, "createTime": t, "updateTime": t, **k}
def t_reviews():
    old = mk("/_state")["places"]; loc = "locations/" + str(int(time.time())); mk("/_set", {"places": {**old, loc: ["Northwind Murree", "Murree"]}})
    mk("/_put", {"in": "reviews", "vals": {loc: [rev(i, "FIVE", "Good", 10 + i) for i in range(60)] + [rev(90, "ONE", "The sofa broke"), rev(91, "FOUR", "", 5, reviewReply={"comment": "Thank you!", "updateTime": "2026-01-05T10:00:00Z"})]}})
    try:
        with Ch("outreach") as c:
            c.join("business"); n = next(x["id"] for x in c.chans() if "Murree" in x["name"]); R = lambda more="": json.loads(sql(f"SELECT coalesce(json_agg(r ORDER BY r.at DESC),'[]') FROM reviews r WHERE channel_id={n} {more}"))
            l = wait("reviews", lambda: (lambda l: l if len(l) == 62 else None)(R()), 60); a, b = l[0], l[1]; assert (a["stars"], a["text"], a["source"], a["status"], a["name"]) == (1, "The sofa broke", "google", "shown", "Person 90") and b["reply"] == "Thank you!" and b["replied_at"], (a, b)
            r = c.do("GET", "/r/reviews?f.source=google&size=3"); assert r["total"] == 62 and r["rows"][0]["place"] == "Northwind Murree, Murree", r["rows"][0]; assert next(x for x in c.chans() if x["id"] == n)["reviews"] == 62
            c.do("POST", f"/reviews/{a['id']}/reply", {"text": "We are sorry. Please call us."}); g = lambda: next(x for x in mk("/_state")["reviews"][loc] if x["reviewId"] == U + "-90"); assert g()["reviewReply"]["comment"] == "We are sorry. Please call us." and R()[0]["reply"] == "We are sorry. Please call us." and R()[0]["replied_by"]
            c.do("POST", f"/reviews/{a['id']}/reply", {"text": ""}); assert "reviewReply" not in g() and R()[0]["reply"] == ""; c.do("POST", f"/reviews/{a['id']}/reply", {"text": ""})
            mk("/_next", {"at": f"/{U}-90/reply", "status": 403, "times": 1, "body": {"error": {"message": "The location is not verified"}}}); s, e = c.do("POST", f"/reviews/{a['id']}/reply", {"text": "Hello"}, ok=False); assert s == 400 and "not verified" in e["error"]["message"] and R()[0]["reply"] == "", (s, e)
            x = mk("/_state")["reviews"]; y = next(i for i in x[loc] if i["reviewId"] == U + "-90"); y.update({"starRating": "FIVE", "comment": "They repaired it. Great!", "updateTime": rev(0, "", "")["updateTime"]}); x[loc].append(rev(92, "TWO", "Slow")); mk("/_set", {"reviews": x}); before = len(log(loc + "/reviews")); sql(f"UPDATE net_channels SET looked_at=now()-interval '1 hour' WHERE id={n}")
            l = wait("changes", lambda: (lambda l: l if len(l) == 63 else None)(R()), 60); assert next(i for i in l if i["id"] == a["id"])["stars"] == 5; time.sleep(1); assert len([i for i in log(loc + "/reviews")[before:] if i["method"] == "GET"]) == 2, "the first page has news, the second none: stop there"
            assert c.do("GET", "/reviews/summary")["totals"]["n"] == 63
            w = c.do("POST", "/r/sites", {"name": "Shop", "domains": ["https://shop.test"]}); p = sql(f"SELECT public_id FROM sites WHERE id={w['id']}"); j = json.loads(urllib.request.urlopen(BASE + f"/w/{p}/reviews?p=all", timeout=10).read()); assert j["totals"]["n"] == 0, "Google does not allow its reviews in our widget"
            mk("/_next", {"at": loc + "/reviews", "status": 403, "times": 1, "body": {"error": {"message": "API is not enabled"}}}); sql(f"UPDATE net_channels SET looked_at=NULL WHERE id={n}"); wait("problem shown", lambda: "not enabled" in next(x for x in c.chans() if x["id"] == n)["problem"], 60)
            c.do("DELETE", f"/r/net_channels/{n}"); assert sql(f"SELECT count(*) FROM reviews WHERE company_id={c.id}") == "0"
    finally: mk("/_set", {"places": old})

def t_rights():
    with Ch("outreach", "meta") as c:  # a person with marketing rights only does not touch what goes to Facebook
        c.join("linkedin"); n = c.chans()[0]["id"]; page = sql(f"INSERT INTO meta_accounts(company_id,channel,name,external_id) VALUES({c.id},'facebook','Page','{int(time.time() * 1000)}') RETURNING id").split()[0]
        role = c.do("POST", "/r/roles", {"name": "Marketing", "permissions": ["outreach.view", "outreach.edit"]})["id"]; m = f"m{U}{int(time.time())}@x.test"; c.do("POST", "/r/users", {"name": "Mark", "email": m, "password": "Long-pass-93x!", "role_id": role}); who = m
        import live; b = http_("POST", "/api/auth/login", {"email": m, "password": "Long-pass-93x!"}); assert b[0] == 200, b; assert http_("POST", "/api/me/password", {"current": "Long-pass-93x!", "next": "Long-pass-94x!"}, {"Authorization": "Bearer " + json.loads(b[1])["access"]})[0] == 200; b = http_("POST", "/api/auth/login", {"email": m, "password": "Long-pass-94x!"}); live.tokens[m] = (json.loads(b[1])["access"], time.time())
        d = {"kind": "post", "text": "x", "at": AT}; a = c.do("POST", "/social/posts", {**d, "channels": [n], "accounts": [int(page)]})["id"]
        for x in (("POST", "/social/posts", {**d, "accounts": [int(page)]}), ("PUT", f"/social/posts/{a}", {**d, "channels": [n]}), ("DELETE", f"/social/posts/{a}", None), ("POST", f"/social/posts/{a}/again", {})): assert api(who, *x, ok=False)[0] == 403, x
        a = api(who, "POST", "/social/posts", {**d, "channels": [n]})["id"]; api(who, "DELETE", f"/social/posts/{a}")
    with Ch("outreach") as c, Ch("calls") as d:
        c.join("linkedin"); assert d.do("GET", "/net/channels/ready", ok=False)[0] == 403 and d.do("GET", "/r/net_channels", ok=False)[0] in (403, 404) and d.do("GET", "/social/calendar", ok=False)[0] == 403
        assert "channels" in json.dumps(c.do("GET", "/me")) and "/posts" in json.dumps(c.do("GET", "/me")); assert api("bilal", "GET", "/net/channels/ready", ok=False)[0] == 403

if __name__ == "__main__":
    names = sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_")]; bad = 0; apps()
    for n in names:
        try: globals()["t_" + n](); print("ok  ", n, flush=True)
        except Exception: bad += 1; print("FAIL", n, flush=True); traceback.print_exc()
    sys.exit(bad > 0)
