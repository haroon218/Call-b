#!/usr/bin/env python3
"""The blog: what may be saved, cleaning of pasted pages, changes that wait, versions, planning, old addresses, the public pages with what search engines read, own address, forms and visits, emails about new articles, import, AI, approvals, the API, reports, rights and single modules.
Needs mailmock :9600, aimock and netmock :9900. Usage: python3 tests/blog.py [name ...]"""
import json, re, sys, time, traceback, xml.dom.minidom
from live import BASE, api, http_, sql, tokens, wait, PORT
from mail import SRV, box
from networks import Net
from outreach import U
from events import at, web
LONG = "<p>" + "A lamp over a table hangs so that nobody looks into the bulb. " * 4 + "</p>"
class B(Net):
    def mails(s): s.do("POST", "/r/mail_accounts", {"name": "Ours", "from_email": f"team@{s.me.split('@')[1]}", "from_name": "Northwind", **SRV}); return s
    def post(s, name="How high should a lamp hang?", go=False, **k):
        n = s.do("POST", "/blog/posts", {"name": name, "summary": "Between 60 and 75 cm.", "body": LONG, **k})["id"]
        if go: s.go(n)
        return n
    def go(s, n, a="publish", ok=True, **k): return s.do("POST", f"/blog/posts/{n}/act/{a}", k, ok=ok)
    def show(s, n): return s.do("GET", f"/blog/posts/{n}")
    def save(s, n, ok=True, **k): p = s.show(n)["post"]; return s.do("PUT", f"/blog/posts/{n}", {**{x: p[x] for x in ("name", "slug", "summary", "body", "picture", "picture_alt", "author_id", "topic_id", "tags", "lang", "twin_id", "word", "seo_title", "seo_about", "first_url", "hidden", "pinned", "form_id", "no_form", "note", "updated_at")}, **k}, ok=ok)
    def at(s, n): return s.show(n)["url"]
    def setup(s, **k): return s.do("PUT", "/blog", {**s.do("GET", "/blog")["setup"], **k})
    @property
    def url(s): return s.do("GET", "/blog")["url"]
def heads(h): return dict(re.findall(r'<meta (?:name|property)="([^"]+)" content="([^"]*)"', h))
def ld(h): return [json.loads(x) for x in re.findall(r'<script type="application/ld\+json">(.*?)</script>', h, re.S)]

def t_save():
    """What may not be saved, how a pasted page is cleaned, two people at the same time, addresses."""
    with B("outreach") as c:
        for want, k in (("name", {"name": ""}), ("picture", {"picture": "javascript:x"}), ("first_url", {"first_url": "ftp://x"}), ("lang", {"lang": "xx"}), ("topic_id", {"topic_id": 1}), ("form_id", {"form_id": 1}), ("twin_id", {"twin_id": 1}), ("slug", {"slug": "a b", "slug_chosen": True})):
            r, e = c.do("POST", "/blog/posts", {"name": "x", "body": LONG, **({"name": "", "body": ""} if want == "name" else {}), **k}, ok=False); assert r == 400 and e["error"].get("field") == want, (want, r, e)
        n = c.post(body='<h1 onclick="x()">Big</h1><p style="color:red">Good <b>word</b><script>alert(1)</script><iframe src="https://evil.test"></iframe></p><a href="javascript:alert(1)">x</a><img src="data:text/html,x" onerror="y()"><svg onload=alert(1)></svg><form action="https://evil.test"><input name="pw"></form><p>&lt;script&gt;stays text&lt;/script&gt;</p>')
        b = c.show(n)["post"]["body"]; assert not re.search(r"onclick|<script|iframe|javascript|onerror|<svg|<form|<input|style=|<h1", b) and "<h2>Big</h2>" in b and "<strong>word</strong>" in b and "&lt;script&gt;stays text" in b, b
        assert c.do("POST", "/blog/clean", {"html": b})["html"] == b, "cleaning twice changes nothing"
        p = c.show(n)["post"]; assert p["slug"] == "how-high-should-a-lamp-hang" and p["state"] == "draft"; m = c.post(); assert c.show(m)["post"]["slug"] == "how-high-should-a-lamp-hang-2", c.show(m)["post"]["slug"]
        r, e = c.save(m, ok=False, slug=p["slug"], slug_chosen=True); assert r in (400, 409) and e["error"]["field"] == "slug", (r, e)
        old = p["updated_at"]; c.save(n, summary="Mine"); r, e = c.save(n, ok=False, updated_at=old, summary="Late"); assert r == 409 and e["error"]["code"] == "changed" and c.show(n)["post"]["summary"] == "Mine", (r, e)
        r, e = c.go(c.post(body="<p>Two words</p>"), ok=False); assert r == 400 and e["error"]["field"] == "body", e; assert c.go(n, "nonsense", ok=False)[0] in (400, 404)

def t_change():
    """Changes to an article that is online wait; old versions stay; the old address leads on; offline, copy, delete."""
    with B("outreach") as c:
        n = c.post(go=True); u = c.at(n); assert web("GET", u)[0] == 200; r = c.save(n, body=LONG + "<p>Second thoughts.</p>", name="New name", slug="new-name", slug_chosen=True); assert r["changed"] and r["state"] == "live"
        s, h, _, _ = web("GET", u); assert s == 200 and "Second thoughts" not in h and "New name" not in h, "nothing is online before I say so"; assert c.show(n)["post"]["name"] == "New name"
        c.go(n, "discard"); assert not c.show(n)["post"].get("changed") and c.show(n)["post"]["name"] != "New name"; c.save(n, body=LONG + "<p>Second thoughts.</p>", name="New name", slug="new-name", slug_chosen=True); sql(f"UPDATE blog_posts SET live_at=now()-interval '3 days' WHERE id={n}"); c.go(n, fresh=True); s, h, to, _ = web("GET", u); assert s == 301 and to.endswith("/new-name"), (s, to)
        s, h, _, _ = web("GET", to); assert s == 200 and "Second thoughts" in h and heads(h).get("article:modified_time"), h[:400]; m = c.do("GET", "/r/blog_moves")["rows"]; assert len(m) == 1 and m[0]["used"] == 1, m
        l = c.do("GET", f"/blog/posts/{n}/versions"); assert [x["online"] for x in l].count(True) >= 2, l; o = c.do("GET", f"/blog/versions/{l[-1]['id']}"); assert "Second" not in o["body"] and o["name"].startswith("How high"), o
        c.save(n, body="<p>Everything is new and short.</p>"); c.go(n, "discard"); k = c.go(n, "copy")["id"]; q = c.show(k)["post"]; assert q["state"] == "draft" and q["body"] == c.show(n)["post"]["body"] and q["slug"] != "new-name"
        c.go(n, "offline"); assert web("GET", to)[0] == 404 and c.show(n)["post"]["state"] == "off"; c.go(n); assert web("GET", to)[0] == 200; c.do("DELETE", f"/r/blog_posts/{n}"); assert web("GET", to)[0] == 404 and c.do("GET", "/r/blog_moves")["rows"] == []
        a, b = c.post("One"), c.post("Two", go=True); c.do("POST", "/r/blog_moves", {"slug": "2019/old-page.html", "post_id": b}); c.do("POST", "/r/blog_moves", {"slug": "shop", "url": "https://shop.test/x"}); assert web("GET", c.url + "/2019/old-page.html")[2] == c.at(b) and web("GET", c.url + "/shop")[2] == "https://shop.test/x"
        assert c.do("POST", "/r/blog_moves", {"slug": "two", "post_id": b}, ok=False)[0] in (400, 409), "an address in use"; assert c.do("POST", "/r/blog_moves", {"slug": "nowhere"}, ok=False)[0] == 400

def t_page():
    """The pages: what search engines read, topics, authors, search, feed, map, languages, parts, texts that try to be code."""
    with B("outreach", "crm") as c:
        t = c.do("POST", "/r/blog_topics", {"name": "Light", "about": "All about <lamps>"})["id"]; a = c.do("POST", "/r/blog_authors", {"name": "Sana Iqbal", "role": "Designer", "url": "https://people.test/sana"})["id"]; c.setup(title="Good <to> know", home_url="https://shop.test")
        q = "<details><summary>Does it fit?</summary><p>Yes, it does.</p></details>"; x = '<div data-part="contents"></div><h2>First part</h2>' + LONG + '<h2>Second part</h2><div data-part="button" data-text="Go &lt;b&gt;" data-url="https://shop.test/a"></div><div data-part="video" data-url="https://youtu.be/dQw4w9WgXcQ"></div>' + q
        n = c.post("Lamps & <script>alert(1)</script>", body=x, topic_id=t, author_id=a, tags=["lamp"], word="lamp height", seo_title="Lamp height", seo_about="How high?", go=True); u = c.at(n); assert web("GET", u)[0] == 200
        import http.client; k = http.client.HTTPConnection("127.0.0.1", PORT); k.request("GET", "/" + u.split("/", 3)[3]); r = k.getresponse(); h = r.read().decode(); assert "<script>alert(1)" not in h and "Lamps &amp; &lt;script&gt;" in h, "the title is text"; assert "Content-Security-Policy" in r.headers and "unsafe-eval" not in r.headers["Content-Security-Policy"], r.headers
        m = heads(h); assert m["description"] == "How high?" and m["robots"].startswith("index,follow") and m["og:type"] == "article" and f'<link rel="canonical" href="{u}">' in h and "<title>Lamp height" in h, m
        l = ld(h); kinds = [y.get("@type") for d in l for y in d.get("@graph", [d])]; assert "BlogPosting" in kinds or "Article" in kinds, kinds; assert "BreadcrumbList" in kinds and "FAQPage" in json.dumps(l) and "Sana Iqbal" in json.dumps(l), kinds
        assert 'href="#' in h and "Second part" in h and "Go &lt;b&gt;" in h and "youtube-nocookie" in h and "<iframe" not in h, "a film only loads when somebody presses play"
        assert "Light" in web("GET", c.url)[1]; s, h, _, _ = web("GET", c.url + "/topic/light"); assert s == 200 and "All about <lamps>" in h and "Lamps &" in h; s, h, _, _ = web("GET", c.url + "/author/sana-iqbal"); assert s == 200 and "Designer" in h and "people.test/sana" in h
        s, h, _, _ = web("GET", c.url + "/search?q=nobody+looks"); assert s == 200 and "Lamps &" in h and heads(h)["robots"].startswith("noindex"), (s, h[:3000]); assert "Lamps &" not in web("GET", c.url + "/search?q=zebra%25_")[1]; assert web("GET", c.url + "/search?q=%27%3B--%3Cscript%3E")[0] == 200
        d = xml.dom.minidom.parseString(rawget(c.url + "/feed.xml")); assert len(d.getElementsByTagName("item")) == 1; d = xml.dom.minidom.parseString(rawget(c.url + "/sitemap.xml")); locs = [y.firstChild.data for y in d.getElementsByTagName("loc")]; assert u in locs and c.url + "/topic/light" in locs, locs
        assert web("GET", u + "/")[2] == u and web("GET", c.url + "/none")[0] == 404 and web("GET", BASE + "/blog/no-such-blog-here")[0] == 404 and web("GET", c.url + "/topic/none")[0] == 404 and web("GET", c.url + "?page=99")[0] == 404
        ur = c.post("Lamp ki oonchai", lang="ur", twin_id=n, slug="lamp-urdu", slug_chosen=True, go=True); h = web("GET", c.at(ur))[1]; assert '<html lang="ur" dir="rtl">' in h and f'hreflang="en" href="{u}"' in h; assert f'hreflang="ur" href="{c.at(ur)}"' in web("GET", u)[1], "both name each other"
        hid = c.post("Quiet", hidden=True, first_url="https://first.test/a", go=True); h = web("GET", c.at(hid))[1]; assert heads(h)["robots"].startswith("noindex") and 'rel="canonical" href="https://first.test/a"' in h; assert c.at(hid) not in rawget(c.url + "/sitemap.xml").decode()
        c.setup(found=False); assert heads(web("GET", u)[1])["robots"].startswith("noindex"); c.setup(found=True)
        with B("outreach") as o:
            assert o.do("GET", f"/blog/posts/{n}", ok=False)[0] == 404 and o.save_other(n) == 404 and o.go(n, "offline", ok=False)[0] == 404; r, e = o.do("PUT", "/blog", {**o.do("GET", "/blog")["setup"], "code": c.do("GET", "/blog")["setup"]["code"]}, ok=False); assert r == 400 and e["error"]["field"] == "code"
def rawget(u):
    import urllib.request; return urllib.request.urlopen(u.replace("localhost", "127.0.0.1"), timeout=10).read()
B.save_other = lambda s, n: s.do("PUT", f"/blog/posts/{n}", {"name": "x", "body": LONG}, ok=False)[0]

def t_host():
    """The blog on the own address of the company: robots, the map, the old address on the platform, other hosts."""
    with B("outreach") as c:
        n = c.post(go=True); old = c.at(n); host = f"blog{c.id}.example.test"; sql(f"INSERT INTO brands(company_id,host,name,host_ok_at) VALUES({c.id},'{host}','Lampen & Co',now())"); sql(f"UPDATE companies SET white_label=true WHERE id={c.id}")
        wait("the own address", lambda: host in c.do("GET", "/blog")["url"], 40); H = {"Host": host}; assert c.do("GET", "/blog")["own_host"]; slug = old.split("/")[-1]; s, h, _, _ = web("GET", f"/blog/{slug}", **H); assert s == 200 and f"{host}/blog/{slug}" in h, (s, h[:300])
        s, _, to, _ = web("GET", old); assert s == 301 and to.endswith(f"{host}/blog/{slug}"), (s, to); code = c.do("GET", "/blog")["setup"]["code"]; s, _, to, _ = web("GET", f"/blog/{code}/{slug}", **H); assert s == 301 and to.endswith(f"/blog/{slug}") and code not in to
        t = web("GET", "/robots.txt", **H)[1]; assert "Sitemap: " in t and f"{host}/sitemap.xml" in t and "Disallow: /api" in t, t; assert f"{host}/blog/{slug}" in web("GET", "/sitemap.xml", **H)[1]; assert "GPTBot" not in t; c.setup(ai_read=False); t = web("GET", "/robots.txt", **H)[1]; assert "GPTBot" in t, t; c.setup(found=False)
        assert web("GET", "/sitemap.xml")[0] == 404 and web("GET", "/blog/northwind", **H)[0] == 404, "no other blog on this address"

def t_forms():
    """Someone fills in the form below an article: a contact, the article as the source, robots, wrong input. Visits and readers are counted once."""
    with B("outreach", "crm") as c:
        f = c.do("POST", "/r/web_forms", {"name": "News", "ask_ways": []}); c.setup(form_id=f["id"], form_title="Stay in touch"); n = c.post(go=True); u = c.at(n); s, h, _, _ = web("GET", u, **{"User-Agent": "Mozilla/5.0", "Referer": "https://www.google.com/"}); assert s == 200 and "Stay in touch" in h
        form = dict(re.findall(r'<input type="hidden" name="([^"]+)" value="([^"]*)"', h)); assert form["_way"] == "search" and form["_source"].lower().startswith("google"), form; keys = re.findall(r'<input id="f[^"]*" name="([^"]+)" type="(\w+)"', h); assert keys, h[-3000:]
        who = f"nida.{U}{c.id}@guest.test"; good = {k: who if t == "email" else "Nida Khan" for k, t in keys if t != "tel"}; s, h, _, _ = web("POST", u, {**form, **good, **{k: "broken@" for k, t in keys if t == "email"}}); assert s == 422 and sql(f"SELECT count(*) FROM contacts WHERE company_id={c.id}") == "0", s
        s, h, to, _ = web("POST", u, {**form, **good}); assert s in (200, 303), (s, h[:300]); k = json.loads(sql(f"SELECT row_to_json(k) FROM contacts k WHERE company_id={c.id}")); assert k["email"] == who and k["source"] == "blog", k; p = c.show(n)["post"]; assert p["leads"] == 1, p["leads"]
        assert sql(f"SELECT way||'/'||leads FROM blog_days WHERE post_id={n} AND leads>0").startswith("search/1"); web("POST", u, {**form, **good, "_website": "spam"}); assert c.show(n)["post"]["leads"] == 1, "a robot"; assert web("POST", u, {**form, "_form": "nothing", **good})[0] in (400, 404)
        v = c.show(n)["post"]["visits"]; ua = {"User-Agent": "Mozilla/5.0"}; import http.client
        for _ in range(3): k = http.client.HTTPConnection("127.0.0.1", PORT, source_address=("127.0.9.9", 0)); k.request("GET", "/" + u.split("/", 3)[3], headers={**ua, "Referer": "https://www.instagram.com/"}); k.getresponse().read()
        assert c.show(n)["post"]["visits"] == v + 1, "one person counts once"; web("GET", u, **{"User-Agent": "Googlebot/2.1"}); web("GET", u, **{"User-Agent": "Mozilla/5.0 (compatible; GPTBot/1.0)"}); assert c.show(n)["post"]["visits"] == v + 1, "robots do not count"
        web("POST", f"/blog-read/{n}?way=social&source=Instagram", {}, **ua); assert c.show(n)["post"]["reads"] <= 1; assert web("POST", "/blog-read/999999999", {}, **ua)[0] == 204
        for x, way in (("https://chatgpt.com/", "ai"), ("https://duckduckgo.com/", "search"), ("https://news.example.org/a", "link"), (u.rsplit("/", 1)[0], "inside")): web("GET", u, **ua, Referer=x); assert sql(f"SELECT count(*) FROM blog_days WHERE post_id={n} AND way='{way}'") != "0", (x, sql(f"SELECT string_agg(way||source,',') FROM blog_days WHERE post_id={n}"))
        d = c.do("GET", "/reports/blog?range=30d"); assert d["totals"]["leads"] == 1 and d["totals"]["people"] == 1 and d["rows"][0]["id"] == n and d["totals"]["visits"] == c.show(n)["post"]["visits"], d["totals"]

def t_plan():
    """Planned articles go online by themselves, tell other systems, and readers get an email: ready to send, or sent."""
    with B("outreach", "crm") as c:
        c.mails(); c.do("POST", "/r/webhooks", {"name": "All", "url": "http://127.0.0.1:9100/open.png", "events": ["article.published"], "enabled": True}); who = f"reader.{U}{c.id}@guest.test"; c.do("POST", "/r/contacts", {"name": "Reader", "email": who})
        n = c.post("Tomorrow"); assert c.go(n, at="2020-01-01T00:00:00Z", ok=False)[0] == 400; assert c.go(n, at=at(48))["planned"]; assert c.show(n)["post"]["state"] == "planned" and web("GET", c.at(n))[0] == 404; assert any(x["name"] == "Tomorrow" for x in json.loads(sql(f"SELECT json_agg(p) FROM blog_posts p WHERE id={n}")))
        c.setup(mail_new="draft", mail_when="each", mail_hour=0); sql(f"UPDATE blog_posts SET publish_at=now()-interval '1 second' WHERE id={n}"); wait("it is online", lambda: c.show(n)["post"]["state"] == "live", 90); assert web("GET", c.at(n))[0] == 200
        wait("other systems hear of it", lambda: sql(f"SELECT count(*) FROM webhook_deliveries WHERE company_id={c.id} AND event='article.published'") == "1", 20); w = wait("the email is ready", lambda: sql(f"SELECT status||' '||content::text FROM outreach WHERE company_id={c.id}"), 90); assert w.startswith("draft") and "Tomorrow" in w, w[:300]
        c.setup(mail_new="send"); m = c.post("Sent by itself", go=True); w = wait("the email is under way", lambda: sql(f"SELECT id||' '||from_hour||' '||to_hour FROM outreach WHERE company_id={c.id} AND content::text LIKE '%Sent by itself%' AND status<>'draft'"), 90).split(); assert 6 <= int(w[1]) < int(w[2]) <= 22, ("only in the day", w)
        sql(f"UPDATE outreach SET from_hour=0,to_hour=24 WHERE id={w[0]}"); wait("the email arrives", lambda: next((x for x in box() if who in x["to"] and "Sent by itself" in x["html"]), None), 100); c.go(m, "offline"); c.go(m); time.sleep(2); assert sql(f"SELECT count(*) FROM outreach WHERE company_id={c.id}") == "2", "nobody gets it twice"
        i = c.do("POST", f"/blog/posts/{m}/mail")["id"]; assert "Sent by itself" in json.dumps(c.do("GET", f"/r/outreach/{i}"))

def t_import():
    """WordPress and a feed come over with topics, authors, dates and pictures; links lead to the new places; a second time brings nothing twice."""
    with B("outreach") as c:
        def run(u, **k):
            i = c.do("POST", "/blog/import", {"url": u, **k})["id"]; return wait("the import", lambda: next((x for x in c.do("GET", "/blog")["import"] if x["id"] == i and x["state"] in ("done", "failed")), None), 90)
        r = run("http://127.0.0.1:9900/oldwp"); assert (r["state"], r["kind"], r["made"]) == ("done", "WordPress", 23), r; l = json.loads(sql(f"SELECT json_agg(p ORDER BY id) FROM blog_posts p WHERE company_id={c.id}")); p = next(x for x in l if x["name"] == "Oil & wax 3")
        assert p["state"] == "draft" and p["slug"] == "old-3" and p["summary"] == "All about wood" and p["tags"] == ["oil"] and p["picture"].startswith("/m/") and "/m/" in p["body"], p; assert not re.search("script|style=|wp:|onload|class=", p["body"]) and "/blog/" in p["body"] and p["body"].count("/old-4") == 1 and "9900" not in p["body"], p["body"]
        assert [x["name"] for x in c.do("GET", "/r/blog_topics")["rows"]] == ["Wood & care"] and [x["name"] for x in c.do("GET", "/r/blog_authors")["rows"]] == ["Omar Old"]; r = run("http://127.0.0.1:9900/oldwp"); assert (r["made"], r["known"]) == (0, 23), r
        r = run("http://127.0.0.1:9900/oldrss/", live=True); assert (r["state"], r["kind"], r["made"]) == ("done", "Feed", 2), r; q = json.loads(sql(f"SELECT row_to_json(p) FROM blog_posts p WHERE company_id={c.id} AND name='Feed 1'")); assert q["state"] == "live" and q["live_at"].startswith("2024-03-05") and q["mailed_at"] and q["summary"] == "Short 1", q
        r = run("http://127.0.0.1:9900/oldnothing"); assert r["state"] == "failed" and "no articles" in r["problem"], r; assert c.do("POST", "/blog/import", {"url": "nonsense"}, ok=False)[0] == 400

def t_ai():
    """What the AI writes is cleaned like everything else; without the module there is none."""
    w = lambda **k: api("admin", "POST", "/blog/write", {"lang": "en", **k}); assert len(w(do="ideas")["ideas"]) == 8; r = w(do="article", about="Lamps"); assert "<h2>" in r["body"] and "script" not in r["body"] and r["title"], r; assert "script" not in w(do="better", style="shorter", body=LONG)["body"]
    assert len(w(do="questions", body=LONG)["questions"]) == 3 and w(do="found", body=LONG)["titles"]; assert api("admin", "POST", "/blog/write", {"do": "nonsense"}, ok=False)[0] == 400 and api("admin", "POST", "/blog/write", {"do": "article"}, ok=False)[0] == 400
    with B("outreach") as c: assert c.do("POST", "/blog/write", {"do": "ideas"}, ok=False)[0] in (403, 409)

def t_approve():
    """With approvals nothing goes online before somebody agreed, and a change after that asks again."""
    with B("outreach") as c:
        c.do("PUT", "/marketing-setup", {"approve": ["article"], "approve_from": 0, "two_people": False}); r = c.do("POST", "/r/roles", {"name": "Writer", "permissions": ["outreach.view", "outreach.edit"]})["id"]; w = f"writer@{c.me.split('@')[1]}"; from points import PW; c.do("POST", "/r/users", {"name": "Writer", "email": w, "role_id": r, "password": "a-first-password"}); t = json.loads(http_("POST", "/api/auth/login", {"email": w, "password": "a-first-password"})[1])["access"]; http_("POST", "/api/me/password", {"current": "a-first-password", "next": PW}, {"Authorization": "Bearer " + t}); tokens[w] = (json.loads(http_("POST", "/api/auth/login", {"email": w, "password": PW})[1])["access"], time.time())
        me = c.me; n = c.post(); c.me = w; sql(f"UPDATE users SET must_change_password=false WHERE email='{w}'"); assert c.do("GET", "/blog")["asks"]; assert c.go(n)["waiting"]; assert c.show(n)["post"]["state"] == "draft"; k = c.do("POST", "/blog/import", {"url": "http://127.0.0.1:9900/oldrss/", "live": True}, ok=False); assert k[0] == 400
        c.me = me; x = c.do("GET", "/marketing-checks")["waiting"][0]; assert x["kind"] == "article"; c.do("POST", f"/marketing-checks/{x['id']}/approve", {"print": c.do("GET", f"/marketing-checks/{x['id']}")["print"]}); assert c.show(n)["post"]["state"] == "live"; c.me = w; c.save(n, summary="Changed"); assert c.go(n)["waiting"] and "Changed" not in web("GET", c.at(n))[1]; c.me = me; assert not c.do("GET", "/blog")["asks"]

def t_v1():
    """Other systems read and write articles with a key; without the right they do not."""
    with B("outreach") as c:
        k = c.do("POST", "/r/api_keys", {"name": "k", "scopes": ["articles"]}); H = {"Authorization": "Bearer " + (k.get("key") or k["once"]["key"]), "Content-Type": "application/json"}; q = lambda m, p, b=None: http_(m, "/v1" + p, None if b is None else json.dumps(b).encode(), H)
        s, r = q("POST", "/blog/articles", {"title": "From outside", "html": LONG + "<script>x</script>", "topic": "Light", "author": "Sana", "tags": ["a"], "publish": True}); r = json.loads(r) if isinstance(r, (bytes, str)) else r; assert s in (200, 201) and r["article"]["state"] == "live", (s, r); a = r["article"]; assert "From outside" in web("GET", a["url"])[1]
        s, r = q("GET", "/blog/articles"); r = json.loads(r) if isinstance(r, (bytes, str)) else r; assert len(r.get("articles") or r.get("rows")) == 1, r; s, r = q("GET", "/blog/articles/from-outside"); r = json.loads(r) if isinstance(r, (bytes, str)) else r; assert "script" not in r["article"]["html"] and r["article"]["topic"] == "Light" or r["article"]["topic"], r
        s, r = q("PUT", f"/blog/articles/{a['id']}", {"summary": "Changed", "publish": True}); assert s == 200 and "Changed" in web("GET", a["url"])[1]; assert q("GET", "/blog/articles/none")[0] == 404 and q("POST", "/blog/articles", {"title": ""})[0] == 400
        k = c.do("POST", "/r/api_keys", {"name": "no", "scopes": ["contacts"]}); H["Authorization"] = "Bearer " + (k.get("key") or k["once"]["key"]); assert q("GET", "/blog/articles")[0] == 403

def t_alone():
    """Email marketing alone and Meta alone have a blog; the others do not, and agents do not see it."""
    keys = {"articles", "blog-topics", "blog-authors", "blog-moves", "blog-import", "blog-setup", "r-blog"}
    for m in ("outreach", "meta"):
        with B(m) as c: assert keys <= {x["key"] for x in c.do("GET", "/me")["menu"]}, m; n = c.post(go=True); assert web("GET", c.at(n))[0] == 200; c.do("GET", "/reports/blog?range=30d"); u = c.at(n); sql(f"UPDATE companies SET modules='{{crm}}' WHERE id={c.id}"); assert web("GET", u)[0] == 404, "without the module the blog is closed"
    with B("crm", "calls") as c:
        assert not keys & {x["key"] for x in c.do("GET", "/me")["menu"]}; assert c.do("GET", "/blog", ok=False)[0] == 403 and c.do("GET", "/r/blog_posts", ok=False)[0] == 403 and c.do("POST", "/blog/posts", {"name": "x"}, ok=False)[0] == 403 and c.do("GET", "/reports/blog?range=30d", ok=False)[0] == 403
    for who in ("ayesha", "zara"): assert api(who, "GET", "/blog", ok=False)[0] == 403 and api(who, "POST", "/blog/posts", {"name": "x"}, ok=False)[0] == 403

if __name__ == "__main__":
    bad = 0
    for n in sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_")]:
        try: globals()["t_" + n](); print("PASS", n, flush=True)
        except Exception: bad += 1; print("FAIL", n, flush=True); traceback.print_exc()
    sys.exit(bad)
