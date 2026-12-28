"""Google Search Console for netmock, as its reference of December 2026 describes it, and a website with mistakes for the website check (/shopsite, /goodsite).
The numbers come from the date and the word, so that a test can calculate them. S["search"] holds the websites of the account, the site maps and what Google says about single pages."""
import datetime, hashlib, json, re, zoneinfo
from urllib.parse import unquote
WORDS = [("lamp over dining table", "/blog/lamp", 20, 3.2), ("lamp height", "/blog/lamp", 9, 6.1), ("lamp height", "/lamps", 4, 9.0), ("buy lamp lahore", "/lamps", 14, 1.8), ("clean brass", "/blog/brass", 2, 14.0), ("small living room", "/", 1, 12.5), ("cheap sofa", "/", 0, 44.0)]
SEEN = {"lamp over dining table": 300, "lamp height": 160, "buy lamp lahore": 60, "clean brass": 90, "small living room": 50, "cheap sofa": 30}
def fresh(): return {"sites": [{"siteUrl": "sc-domain:northwind.test", "permissionLevel": "siteOwner"}, {"siteUrl": "https://old.example.test/", "permissionLevel": "siteRestrictedUser"}, {"siteUrl": "https://nobody.example.test/", "permissionLevel": "siteUnverifiedUser"}, {"siteUrl": "sc-creator-profile:tiktok.com/user/northwind", "permissionLevel": "siteOwner", "platformProperty": {"platform": "tiktok"}}], "maps": {}, "index": {}, "told": [], "inspected": [], "factor": {}, "generative": True, "big": 0}
def today(): return datetime.datetime.now(zoneinfo.ZoneInfo("America/Los_Angeles")).date()
def home(site): return "https://" + site[10:] if site.startswith("sc-domain:") else site.rstrip("/")
def cells(site, day, st):
    """One day: word, page, country, device, clicks, shown, place."""
    f = st["factor"].get(day.isoformat(), 1); weekend = 0.5 if day.weekday() > 4 else 1
    for w, p, c, place in WORDS: yield w, home(site) + p, "pak" if c % 2 == 0 else "gbr", "MOBILE" if c > 3 else "DESKTOP", int(c * weekend * f), int(SEEN[w] * weekend * f), place
    for i in range(st["big"]): yield f"word {i}", f"{home(site)}/p{i}", "usa", "DESKTOP", 1, 5, 20.0
def query(site, d, st, no):
    known = {"startDate", "endDate", "dimensions", "type", "scope", "dimensionFilterGroups", "aggregationType", "rowLimit", "startRow", "dataState"}
    if set(d) - known: raise no(400, f"Invalid JSON payload received. Unknown name \"{(set(d) - known).pop()}\"")
    a, b = datetime.date.fromisoformat(d["startDate"]), datetime.date.fromisoformat(d["endDate"]); dims = d.get("dimensions", [])
    if a > b: raise no(400, "startDate must be before endDate")
    if set(dims) - {"date", "query", "page", "country", "device"} or not 1 <= d.get("rowLimit", 1000) <= 25000 or d.get("type", "web") not in ("web", "image", "video", "news", "discover") or d.get("dataState", "final") not in ("final", "all"): raise no(400, "Invalid value")
    ai = d.get("scope") == "generativeAi"
    if ai and not st["generative"]: raise no(400, "The scope is not supported for this property.")
    if ai and "query" in dims: raise no(400, "Dimension query is not supported for this scope.")
    out, last = {}, today(); day = max(a, last - datetime.timedelta(days=486))
    while day <= min(b, last - datetime.timedelta(days=1)):
        part = 0.4 if day == last - datetime.timedelta(days=1) else 1
        for w, p, co, dev, c, s, place in cells(site, day, st):
            if ai: c, s = c // 10, s // 4 if "/blog/" in p else 0
            c, s = int(c * part), int(s * part)
            if not s: continue
            k = tuple({"date": day.isoformat(), "query": w, "page": p, "country": co, "device": dev}[x] for x in dims); o = out.setdefault(k, [0, 0, 0]); o[0] += c; o[1] += s; o[2] += place * s
        day += datetime.timedelta(days=1)
    rows = [{"keys": list(k), "clicks": float(c), "impressions": float(s), "ctr": c / s, **({} if ai else {"position": p / s})} for k, (c, s, p) in out.items()]
    if not dims: [r.pop("keys") for r in rows]
    rows.sort(key=lambda r: (r["keys"][0] if dims[:1] == ["date"] else "", -r["clicks"])); at = d.get("startRow", 0); r = {"rows": rows[at:at + d.get("rowLimit", 1000)], "responseAggregationType": "byPage" if "page" in dims else "byProperty"}
    if not r["rows"]: r.pop("rows")
    if d.get("dataState") == "all" and "date" in dims and b >= last - datetime.timedelta(days=2): r["metadata"] = {"first_incomplete_date": (last - datetime.timedelta(days=2)).isoformat()}
    return 200, r
def serve(method, raw, d, st, no):
    if raw == "/webmasters/v3/sites" and method == "GET": return 200, {"siteEntry": st["sites"]}
    m = re.fullmatch(r"/webmasters/v3/sites/([^/]+)/(searchAnalytics/query|sitemaps)(?:/([^/]+))?", raw)
    if not m: raise no(404, "Not found")
    site = unquote(m[1]); x = next((x for x in st["sites"] if x["siteUrl"] == site), None)
    if not x or x["permissionLevel"] == "siteUnverifiedUser": raise no(403, f"User does not have sufficient permission for site '{site}'.")
    if m[2] != "sitemaps": return query(site, d, st, no)
    l = st["maps"].setdefault(site, {})
    if not m[3]: return 200, {"sitemap": list(l.values())} if l else {}
    if x["permissionLevel"] == "siteRestrictedUser": raise no(403, "User does not have sufficient permission for site.")
    at = unquote(m[3])
    if method == "DELETE": l.pop(at, None); return 204, None
    l[at] = {"path": at, "lastSubmitted": datetime.datetime.now(datetime.UTC).isoformat().replace("+00:00", "Z"), "isPending": True, "isSitemapsIndex": False, "type": "sitemap", "warnings": "0", "errors": "0", "contents": [{"type": "web", "submitted": "7", "indexed": "0"}]}; return 204, None
def inspect(d, st, no):
    if set(d) - {"inspectionUrl", "siteUrl", "languageCode"}: raise no(400, "Unknown name")
    if not any(x["siteUrl"] == d["siteUrl"] and x["permissionLevel"] != "siteUnverifiedUser" for x in st["sites"]): raise no(403, "You do not own this site, or the inspected URL is not part of this property.")
    u = d["inspectionUrl"]; st["inspected"].append(u); x = st["index"].get(u) or next((v for k, v in st["index"].items() if k and u.endswith(k)), None) or {"verdict": "PASS", "coverageState": "Submitted and indexed"}
    r = {"verdict": x["verdict"], "coverageState": x["coverageState"], "robotsTxtState": "ALLOWED", "indexingState": "INDEXING_ALLOWED", "pageFetchState": "SUCCESSFUL"}
    if x["verdict"] == "PASS": r |= {"lastCrawlTime": "2026-12-20T06:12:11Z", "googleCanonical": x.get("google", u), "userCanonical": u}
    out = {"inspectionResultLink": "https://search.google.com/search-console/inspect?resource_id=x", "indexStatusResult": r}
    if x["verdict"] == "PASS": out["richResultsResult"] = {"verdict": "PASS", "detectedItems": [{"richResultType": "Breadcrumbs", "items": [{"name": "x", "issues": x.get("issues", [])}]}]}
    return 200, {"inspectionResult": out}

AT = "http://127.0.0.1:9900"
def page(title, body, about="What this page is about, in one sentence for people who search.", head="", lang=' lang="en"', phone=True, h1="Heading", share=True): return f"<!doctype html><html{lang}><head><title>{title}</title>{f'<meta name=description content=\"{about}\">' if about else ''}{'<meta name=viewport content=\"width=device-width\">' if phone else ''}{'<meta property=\"og:title\" content=x>' if share else ''}{head}</head><body>{f'<h1>{h1}</h1>' if h1 else ''}{body}</body></html>"
def long(k): return f"<p>{' '.join(f'{k}{i} word' for i in range(70))}</p>"
hits = {}
def web(p, st, agent):
    """Answers with code, body, kind, headers."""
    a = AT + "/shopsite"; n = st.setdefault("read", []); n.append([p, agent]); H = "text/html; charset=utf-8"; fixed = st.get("fixed"); L = lambda *l: "".join(f'<a href="{x}">Link to {x}</a> ' for x in l)
    if p == "/robots.txt": return 200, st.get("robots", f"User-agent: *\nDisallow: /shopsite/secret\nDisallow: /*.pdf$\nSitemap: {a}/map.xml\n"), "text/plain", {}
    if p == "/goodsite/": return 200, page("A good page about lamps", long("good")), H, {}
    if not p.startswith("/shopsite"): return 404, "<h1>Gone</h1>", H, {}
    q = p[9:]
    if q == "/map.xml": return 200, f'<?xml version="1.0"?><sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><sitemap><loc>{a}/map-1.xml</loc></sitemap></sitemapindex>', "application/xml", {}
    if q == "/map-1.xml": return 200, f'<?xml version="1.0"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">' + "".join(f"<url><loc>{a}{x}</loc></url>" for x in ("/", "/lamps", "/hidden", "/lonely")) + "</urlset>", "application/xml", {}
    R = {"/": page("Lamps and sofas from Lahore", long("home") + L("lamps", "sofas", "old", "nothing" if not fixed else "lamps", "hidden", "secret/x", "file.pdf", "mailto:x@y.test", "#top", "lamps?utm_source=x", "/shopsite/one", "shell", "twice-a", "twice-b", "broken-server", "http://localhost:9900/out-gone", "http://localhost:9900/oldrss/") + '<a href="https://other.example.test/none">Other</a>'),
        "/lamps": page("Lamps", long("lamps") + '<img src="a.png"><img src="b.png" alt="">' + L("/shopsite/"), about="", h1="", lang="", phone=False, share=False), "/sofas": page("S" * 90, long("sofas") + "<h1>Second</h1>", about="x" * 260, head='<script type="application/ld+json">{"a":</script>'),
        "/hidden": page("Hidden", long("h"), head='<meta name="robots" content="noindex, follow">'), "/lonely": page("Lonely", "<p>Only a few words.</p>"), "/shell": page("App", '<div id="app"></div><script src="app.js"></script>', h1=""), "/twice-a": page("Twice", long("t"), about="Same"), "/twice-b": page("Twice", long("t"), about="Same"),
        "/new": page("New place", long("new") + L("deep1"), head=f'<link rel="canonical" href="{a}/new">')}
    for i in range(1, 6): R[f"/deep{i}"] = page(f"Deep {i}", long(f"d{i}") + L(f"deep{i + 1}" if i < 5 else ""), head=f'<link rel="canonical" href="{a}/lamps">' if i == 2 else "")
    if q in ("/old", "/one", "/two"): return 301, "", H, {"Location": {"/old": a + "/new", "/one": "/shopsite/two", "/two": "/shopsite/new"}[q]}
    if q == "/broken-server": return 503, "Sorry", H, {}
    return (200, R[q], H, {}) if q in R else (404, "<h1>Gone</h1>", H, {})
