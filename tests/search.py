#!/usr/bin/env python3
"""Being found: signing in at Google Search Console, the numbers, words and pages with what is worth a look, what Google says about single pages, site maps, telling Bing and others, the check of the website, answers of AI, warnings, report, API, rights.
Needs netmock :9900 (with searchmock) and aimock. Usage: python3 tests/search.py [name ...]"""
import datetime, json, re, sys, time, traceback, urllib.parse, urllib.request
from live import BASE, api, http_, sql, tokens, wait
import searchmock
from blog import B, LONG, heads
from events import web
def mk(p, d=None): return json.loads(urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:9900" + p, None if d is None else json.dumps(d).encode(), {"Content-Type": "application/json"}), timeout=20).read() or b"{}")
def google(): return mk("/_state")["search"]
def put(**v): mk("/_put", {"in": "search", "vals": v})
def back(u): return dict(urllib.parse.parse_qsl(urllib.parse.urlparse(u).query))
D = lambda n: (searchmock.today() - datetime.timedelta(days=n)).isoformat()
class C(B):
    def sign(s, scope=True):
        api("super", "PUT", "/platform/net-apps/google", {"client_id": "g-client", "secret": "g-secret"}); u = s.do("POST", "/net/signin", {"provider": "google", "goal": "search"})["url"]; assert "auth%2Fwebmasters" in u, u
        return s.do("POST", "/net/signin/finish", back(mk("/" + u.split("/", 3)[3] + "&now=1")["back"]))
    def mine(s, url):
        """Each test company has its own website at Google."""
        l = google()["sites"]; put(sites=l + [{"siteUrl": url, "permissionLevel": "siteOwner"}]); return url
    def conf(s): return s.do("GET", "/seo")
    def site(s, url): return next(x for x in s.conf()["sites"] if x["url"] == url)
    def on(s, url):
        i = s.site(url)["id"]; s.do("PUT", f"/seo/sites/{i}", {"enabled": True}); wait("the numbers", lambda: s.site(url)["back_to"] and s.site(url)["back_to"] <= D(59) and sql(f"SELECT pairs_at IS NOT NULL FROM seo_sites WHERE id={i}") == "t", 60); return i
    def g(s, p, **q): return s.do("GET", "/seo/" + p + "?" + urllib.parse.urlencode(q))
def clicks(a, b): return sum(c * 0 + int(c * (0.5 if (searchmock.today() - datetime.timedelta(days=d)).weekday() > 4 else 1)) for d in range(a, b) for _, _, c, _ in searchmock.WORDS)

def t_google():
    """Sign in, choose the website, the numbers come; words and pages; what is worth a look; watching words."""
    with C("outreach") as c:
        assert c.conf()["sites"] == [] and c.g("numbers") == {"site": None}; url = c.mine(f"sc-domain:s{c.id}.test"); r = c.sign(); assert r["goal"] == "search" and r["found"] >= 3, r
        l = {x["url"]: x for x in c.conf()["sites"]}; assert "https://nobody.example.test/" not in l and not any("tiktok" in x for x in l) and l["https://old.example.test/"]["level"] == "siteRestrictedUser" and not any(x["enabled"] for x in l.values()), l
        i = c.on(url); n = c.g("numbers", days=28); assert (n["site"], n["name"], n["to"], n["from"], n["before"]) == (i, f"s{c.id}.test", D(3), D(30), True), n; assert n["totals"]["clicks"] == clicks(3, 31) and n["totals"]["clicks_was"] == clicks(31, 59), (n["totals"], clicks(3, 31)); assert n["unsure_from"] == D(2) and len(n["series"]) == 31, len(n["series"])
        t = n["totals"]; assert abs(t["place"] - sum(searchmock.SEEN[w] * p for w, _, _, p in searchmock.WORDS) / sum(searchmock.SEEN[w] for w, *_ in searchmock.WORDS)) < 0.3, t; assert {x["name"] for x in n["device"]} == {"MOBILE", "DESKTOP"} and n["ai"]["shown"] > 0, n["device"]
        w = c.g("words", days=28); assert w["total"] == 6 and w["rows"][0]["name"] == "lamp over dining table" and w["rows"][0]["place"] == 3.2 and w["rows"][0]["page"].endswith("/blog/lamp"), w["rows"][0]
        near = c.g("words", only="near")["rows"]; assert {x["name"] for x in near} == {"clean brass", "small living room"}, near; two = c.g("words", only="two")["rows"]; assert [x["name"] for x in two] == ["lamp height"], two; assert c.g("words", q="BRASS")["total"] == 1 and c.g("words", q="%")["total"] == 0
        assert [x["name"] for x in c.g("words", sort="place")["rows"]][0] == "buy lamp lahore"; assert c.do("GET", "/seo/words?only=nonsense", ok=False)[0] == 400
        o = c.g("word", word="lamp height"); assert [p["url"].split("test")[1] for p in o["pages"]] == ["/blog/lamp", "/lamps"] and len(o["series"]) == 28 and not o["totals"]["watched"], o["pages"]
        c.do("PUT", "/seo/watch", {"site": i, "word": "Lamp  Height", "on": True}); c.do("PUT", "/seo/watch", {"site": i, "word": "nobody asks this", "on": True}); r = c.g("words", only="watch")["rows"]; assert {(x["name"], x["shown"] > 0) for x in r} == {("lamp height", True), ("nobody asks this", False)}, r
        c.do("PUT", "/seo/watch", {"site": i, "word": "lamp height", "on": False}); assert c.g("words", only="watch")["total"] == 1
        p = c.g("pages"); assert p["total"] == 4 and p["rows"][0]["url"].endswith("/blog/lamp") and p["rows"][0]["words"] == 2, p; u = p["rows"][0]["url"]; o = c.g("page", url=u); assert {x["word"] for x in o["words"]} == {"lamp over dining table", "lamp height"} and o["totals"]["clicks"] > 0, o
        a = c.g("answers", days=28); assert a["google"]["shown"] > 0 and [x["url"] for x in a["pages"]][0].endswith("/blog/lamp") and a["may"], a["google"]
        r = c.do("GET", "/reports/search?range=30d"); assert r["totals"]["clicks"] > 0 and r["words"][0]["name"] == "lamp over dining table" and r["rows"] and len(r["series"]) >= 30, r["totals"]
        wait("the whole time", lambda: c.site(url)["back_to"] == D(480), 100); assert c.g("numbers", days=365)["totals"]["clicks"] == clicks(3, 368); q = [x["body"] for x in mk("/_state")["log"] if urllib.parse.quote(url, safe="") in x["at"] or url in x["at"]]; assert all(x.get("rowLimit") == 25000 for x in q if x and "startDate" in x)
        assert c.do("POST", f"/seo/sites/{i}/now")["ok"] and c.do("POST", f"/seo/sites/{i}/now", ok=False)[0] == 409; c.do("PUT", f"/seo/sites/{i}", {"enabled": False}); assert c.g("numbers") == {"site": None}
        with C("outreach") as o:
            assert o.do("PUT", f"/seo/sites/{i}", {"enabled": True}, ok=False)[0] == 404 and o.g("numbers", site=i) == {"site": None} and o.do("DELETE", f"/seo/sites/{i}", ok=False)[0] == 404 and o.do("PUT", "/seo/watch", {"site": i, "word": "x", "on": True}, ok=False)[0] == 404
        k = c.do("POST", "/r/api_keys", {"name": "k", "scopes": ["search"]}); c.do("PUT", f"/seo/sites/{i}", {"enabled": True}); H = {"Authorization": "Bearer " + (k.get("key") or k["once"]["key"])}; s, r = http_("GET", "/v1/search?by=word&days=28", None, H); r = json.loads(r); assert s == 200 and r["rows"][0]["name"] == "lamp over dining table" and r["site"] == f"s{c.id}.test", r; assert http_("GET", "/v1/search?by=x", None, H)[0] == 400
        c.do("DELETE", f"/seo/sites/{i}"); assert sql(f"SELECT count(*) FROM seo_facts WHERE site_id={i}") == "0"

def t_pages():
    """The blog itself: its site map is handed in, Google is asked about each article, and the editor says how an article does."""
    with C("outreach") as c:
        n = c.post(go=True); m = c.post("Second one", go=True); c.post("Hidden one", hidden=True, go=True); at = c.at(n); base = c.url; c.mine(base + "/"); put(index={**google()["index"], c.at(m): {"verdict": "NEUTRAL", "coverageState": "Crawled - currently not indexed"}}); c.sign(); s = c.site(base + "/"); assert s["enabled"], "the website of the blog is switched on by itself"
        wait("the articles", lambda: c.g("pages", only="articles").get("total") == 2, 60); p = {x["article"]: x for x in c.g("pages", only="articles")["rows"]}; assert p[n]["state"] == "in" and p[m]["state"] == "out" and "not indexed" in p[m]["reason"], p; x = c.site(base + "/")["maps"]; assert [y["url"] for y in x] == [base + "/sitemap.xml"] and x[0]["pages"] == 7, x
        assert c.g("pages", only="out")["counts"] == {"known": 1, "missing": 1, "unknown": 0, "other": 0}; a = c.do("GET", f"/seo/article/{n}"); assert a["index"]["state"] == "in" and a["page"] == at and a["words"] == [], a
        sql(f"INSERT INTO seo_pairs(company_id,site_id,word,page,clicks,shown,place) VALUES({c.id},{s['id']},'lamp height table','{at}',5,90,6.2),({c.id},{s['id']},'lamp bulb looks','{at}',1,30,9)"); a = c.do("GET", f"/seo/article/{n}"); assert [(w["word"], w["said"]) for w in a["words"]] == [("lamp height table", False), ("lamp bulb looks", True)], a["words"]
        r = c.do("POST", "/seo/look", {"url": at}); assert r["page"]["state"] == "in" and r["page"]["rich"] == ["Breadcrumbs"], r; assert c.do("POST", "/seo/look", {"url": "https://else.test/x"}, ok=False)[0] == 400
        i = s["id"]; assert c.do("POST", f"/seo/sites/{i}/map", {"url": "https://else.test/sitemap.xml"}, ok=False)[0] == 400; c.do("POST", f"/seo/sites/{i}/map", {"url": base + "/sitemap.xml", "away": True}); assert c.site(base + "/")["maps"] == []
        o = next(x for x in c.conf()["sites"] if x["url"].startswith("https://old")); r, e = c.do("POST", f"/seo/sites/{o['id']}/map", {"url": "https://old.example.test/sitemap.xml"}, ok=False); assert r == 409 and "only read" in e["error"]["message"], e
        # Google takes an article out: the person hears of it.
        put(index={**google()["index"], at: {"verdict": "NEUTRAL", "coverageState": "Duplicate, Google chose different canonical than user"}}); sql(f"UPDATE seo_index SET checked_at=now()-interval '20 days' WHERE company_id={c.id}; UPDATE seo_sites SET next_at=now() WHERE id={i}"); wait("it is out", lambda: c.do("GET", f"/seo/article/{n}")["index"]["state"] == "out", 40)

def t_wrong():
    """Google slows us down, a right is gone, the sign-in ends, not all boxes ticked, numbers of AI answers that do not exist, far fewer clicks."""
    with C("outreach") as c:
        url = c.mine(f"sc-domain:w{c.id}.test"); c.sign(); i = c.on(url); wait("the whole time", lambda: c.site(url)["back_to"] == D(480) and float(sql(f"SELECT extract(epoch FROM next_at-now()) FROM seo_sites WHERE id={i}")) > 3600, 60); mk("/_next", {"at": f"w{c.id}.test", "status": 403, "times": 1, "has": "startDate", "body": {"error": {"code": 403, "message": "Search Analytics load quota exceeded. Learn about usage limits"}}}); sql(f"UPDATE seo_sites SET synced_at=NULL,next_at=now() WHERE id={i}")
        wait("it waits", lambda: "slow down" in c.site(url)["problem"], 40); m = float(sql(f"SELECT extract(epoch FROM next_at-now())/60 FROM seo_sites WHERE id={i}")); assert 13 < m <= 15, m; sql(f"UPDATE seo_sites SET next_at=now() WHERE id={i}"); wait("it goes on", lambda: c.site(url)["problem"] == "", 40)
        l = google()["sites"]; put(sites=[x for x in l if x["siteUrl"] != url]); sql(f"UPDATE seo_sites SET synced_at=NULL,next_at=now() WHERE id={i}"); wait("the right is gone", lambda: "Check your rights" in c.site(url)["problem"], 40); put(sites=l)
        # Far fewer clicks this week.
        put(factor={**google()["factor"], **{D(k): 0.3 for k in range(3, 10)}}); 
        try: sql(f"UPDATE seo_sites SET synced_at=NULL,synced_to='{D(10)}',next_at=now(),tries=0,problem='' WHERE id={i}"); wait("a warning", lambda: sql(f"SELECT warned_at IS NOT NULL FROM seo_sites WHERE id={i}") == "t", 40); assert [x["name"] for x in c.g("numbers", days=7)["word_down"]][0] == "lamp over dining table"
        finally: put(factor={})
        sql(f"UPDATE net_logins SET token_until=now(),refresh_enc='' WHERE company_id={c.id}"); sql(f"UPDATE seo_sites SET next_at=now(),synced_at=NULL WHERE id={i}"); wait("the sign-in ended", lambda: "Sign in again" in c.site(url)["problem"] and c.site(url)["login_problem"], 40); c.sign(); wait("it works again", lambda: c.site(url)["problem"] == "" and c.site(url)["enabled"], 40); assert sql(f"SELECT count(*) FROM net_logins WHERE company_id={c.id}") == "1"
        mk("/_set", {"less": True})
        try: u = c.do("POST", "/net/signin", {"provider": "google", "goal": "search"})["url"]; s, e = c.do("POST", "/net/signin/finish", back(mk("/" + u.split("/", 3)[3] + "&now=1")["back"]), ok=False); assert s == 400 and "boxes" in e["error"]["message"], e
        finally: mk("/_set", {"less": False})

def t_tell():
    """New and changed articles are told to Bing and others, with a key that stands on the blog; codes for Google and Bing; off means off."""
    with C("outreach") as c:
        n = c.post("Told at once", go=True); u = c.at(n); mine = lambda: [x for x in google()["told"] if u in x["urlList"] or any(c.url in y for y in x["urlList"])]; x = wait("they hear of it", mine, 60)[0]; s, t, _, _ = web("GET", x["keyLocation"]); assert s == 200 and t == x["key"] and len(t) == 32 and x["host"] == urllib.parse.urlparse(u).netloc and x["urlList"] == [u] and x["keyLocation"].startswith(c.url + "/"), x
        wait("done", lambda: c.conf()["tells"][0]["state"] == "done", 20); c.save(n, body=LONG + "<p>More.</p>"); time.sleep(1); assert len(c.conf()["tells"]) == 1, "not before it is online"; c.go(n); assert len(c.conf()["tells"]) == 2
        put(tellcode=422)
        try: wait("a problem", lambda: c.conf()["tells"][0]["state"] == "failed" and "belong" in c.conf()["tells"][0]["problem"], 60)
        finally: put(tellcode=202)
        S = c.conf()["setup"]; c.do("PUT", "/seo", {**S, "tell": False, "google_code": '<meta name="google-site-verification" content="abc_DEF-123456789" />', "bing_code": "0123456789ABCDEF"}); m = heads(web("GET", c.url)[1]); assert m["google-site-verification"] == "abc_DEF-123456789" and m["msvalidate.01"] == "0123456789ABCDEF"
        c.go(n, "offline"); assert len(c.conf()["tells"]) == 2; assert c.do("PUT", "/seo", {**S, "google_code": '"><script>'}, ok=False)[0] == 400 and c.do("PUT", "/seo", {**S, "warn_ids": [1]}, ok=False)[0] == 400 and c.do("PUT", "/seo", {**S, "most": 5}, ok=False)[0] == 400 and c.do("PUT", "/seo", {**S, "skip": ["cart"]}, ok=False)[0] == 400
        for a, k in (("Mozilla/5.0 (compatible; Googlebot/2.1)", "Googlebot"), ("Mozilla/5.0; compatible; GPTBot/1.2", "GPTBot"), ("Mozilla/5.0 ChatGPT-User/1.0", "ChatGPT-User")): web("GET", c.url, **{"User-Agent": a}); assert sql(f"SELECT visits FROM seo_bots WHERE company_id={c.id} AND bot='{k}'") == "1", k
        b = c.g("answers"); assert {(x["name"], x["what"]) for x in b["bots"]} == {("Google", "search"), ("OpenAI, to learn", "learn"), ("ChatGPT, for a person", "ai")} and b["site"] is None, b

def t_check():
    """The check walks through a website with mistakes and finds each of them; the second one says what is new and what is solved."""
    with C("outreach") as c:
        def run(url="http://127.0.0.1:9900/shopsite/"): i = c.do("POST", "/site-check", {"url": url})["id"]; return wait("the check", lambda: next((x for x in c.do("GET", "/site-check")["checks"] if x["id"] == i and x["state"] in ("done", "failed")), None), 60)
        put(fixed=False, read=[], robots=searchmock.web("/robots.txt", {}, "")[1]); S = c.conf()["setup"]; r = run(); assert r["state"] == "done", r; x = c.do("GET", "/site-check"); f = {y["kind"]: y for y in x["finds"]}; g = lambda k, **q: c.do("GET", f"/site-check/{r['id']}/finds?" + urllib.parse.urlencode({"kind": k, **q}))["rows"]; end = lambda u: u.split("9900")[1]
        assert [(end(y["url"]), y["note"]) for y in g("broken")] == [("/shopsite/nothing", "Link to nothing")], g("broken"); assert [end(y["page"]) for y in g("server")] == ["/shopsite/broken-server"]; assert [end(y["page"]) for y in g("map_bad")] == ["/shopsite/hidden"] and g("map_bad")[0]["note"] == "hidden", g("map_bad")
        assert [end(y["page"]) for y in g("no_about")] == ["/shopsite/lamps"] and [end(y["page"]) for y in g("no_h1")] == ["/shopsite/lamps"] and [end(y["page"]) for y in g("no_phone")] == ["/shopsite/lamps"] and g("no_alt")[0]["note"] == "1", g("no_h1"); assert [end(y["page"]) for y in g("long_title")] == ["/shopsite/sofas"] and g("many_h1")[0]["note"] == "2" and [end(y["page"]) for y in g("bad_data")] == ["/shopsite/sofas"]
        assert {end(y["page"]) for y in g("same_text")} == {"/shopsite/twice-a", "/shopsite/twice-b"} == {end(y["page"]) for y in g("same_title")}; assert [end(y["page"]) for y in g("empty")] == ["/shopsite/shell"] and [end(y["page"]) for y in g("alone")] == ["/shopsite/lonely"] and [end(y["page"]) for y in g("chain")] == ["/shopsite/one"], g("chain"); assert [end(y["url"]) for y in g("moved_link")] == ["/shopsite/old"] and [end(y["url"]) for y in g("blocked")] == ["/shopsite/secret/x"], g("moved_link")
        assert {end(y["page"]) for y in g("deep")} == {"/shopsite/deep4", "/shopsite/deep5"}, g("deep"); assert [y["url"] for y in g("broken_out")] == ["http://localhost:9900/out-gone"], g("broken_out"); assert [end(y["page"]) for y in g("other_page")] == ["/shopsite/deep2"]; assert "http" in f and "no_map" not in f and "no_robots" not in f and "down" not in f, list(f); assert x["finds"][0]["level"] == "bad" and all(y["fresh"] == 0 for y in x["finds"]) and 0 <= x["check"]["score"] < 60, x["check"]
        read = google()["read"]; assert not any("secret" in p or p.endswith((".pdf", ".png", ".js")) for p, _ in read) and all("SwitchyardCheck" in a for _, a in read if a and "python" not in a.lower()), [p for p, _ in read]; assert len({p for p, _ in read if p == "/shopsite/lamps"}) == 1 and [p for p, _ in read].count("/shopsite/lamps") == 1, "each page once"
        p = c.do("GET", f"/site-check/{r['id']}/pages?q=twice")["rows"]; assert len(p) == 2 and p[0]["links_in"] == 1 and "same_text" in p[0]["kinds"], p
        put(fixed=True); q = run(); assert q["state"] == "done"; x = c.do("GET", "/site-check"); assert "broken" not in {y["kind"] for y in x["finds"]} and x["solved"]["n"] == 1 and x["solved"]["score"] == r["score"] < x["check"]["score"] and all(y["fresh"] == 0 for y in x["finds"]), (x["solved"], x["check"]); r = q
        put(fixed=False); q = run(); r = q; assert len(g("broken", only="fresh")) == 1 and g("server", only="fresh") == []
        put(robots="User-agent: *\nDisallow: /\n"); q = run(); assert q["state"] == "failed" and "robots.txt" in q["problem"], q; put(robots="User-agent: *\nDisallow:\n"); q = run("http://127.0.0.1:9900/goodsite/"); assert q["state"] == "done" and q["pages"] == 1 and q["score"] > 80, q; assert run("http://127.0.0.1:1/")["state"] == "failed"
        assert c.do("POST", "/site-check", {"url": "nonsense"}, ok=False)[0] == 400 and c.do("POST", "/site-check", {"url": "ftp://x.test"}, ok=False)[0] == 400; c.do("PUT", "/seo", {**S, "site_url": "http://127.0.0.1:9900/shopsite/", "most": 10, "every": "week", "skip": ["/shopsite/deep"]}); q = run(); assert q["pages"] == 10 and q["more"], q
        i = sql(f"INSERT INTO seo_checks(company_id,url,most,state,beat_at) VALUES({c.id},'http://127.0.0.1:9900/shopsite/',10,'working',now()) RETURNING id").split()[0]; assert c.do("POST", "/site-check", {"url": "http://127.0.0.1:9900/goodsite/"}, ok=False)[0] == 409; c.do("POST", f"/site-check/{i}/stop"); assert c.do("POST", f"/site-check/{i}/stop", ok=False)[0] == 409

def t_rights():
    """Marketing alone and Meta alone have it, others do not; who may only look cannot change anything."""
    keys = {"search", "search-words", "search-pages", "ai-answers", "site-check", "search-setup", "r-search"}
    for m in ("outreach", "meta"):
        with C(m) as c: assert keys <= {x["key"] for x in c.do("GET", "/me")["menu"]}, m; c.conf(); c.do("GET", "/site-check"); c.do("GET", "/reports/search?range=30d"); c.sign()
    with C("crm", "calls") as c:
        assert not keys & {x["key"] for x in c.do("GET", "/me")["menu"]}
        for p in ("/seo", "/seo/numbers", "/seo/words", "/seo/pages", "/seo/answers", "/site-check", "/reports/search?range=30d"): assert c.do("GET", p, ok=False)[0] == 403, p
        assert c.do("POST", "/net/signin", {"provider": "google", "goal": "search"}, ok=False)[0] == 403
    for who in ("ayesha", "zara"): assert api(who, "GET", "/seo", ok=False)[0] == 403 and api(who, "POST", "/site-check", {"url": "https://x.test"}, ok=False)[0] == 403

if __name__ == "__main__":
    bad = 0
    for n in sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_")]:
        try: globals()["t_" + n](); print("PASS", n, flush=True)
        except Exception: bad += 1; print("FAIL", n, flush=True); traceback.print_exc()
    sys.exit(bad)
