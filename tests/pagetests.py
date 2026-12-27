#!/usr/bin/env python3
"""Two versions of a landing page: the same person sees the same one, visits and entries count for the version somebody saw, no change while it runs, the end by hand and by itself, rights.
Usage: python3 tests/pagetests.py [name ...]"""
import http.client, json, re, sys, time, traceback, urllib.parse
from live import BASE, api, sql, wait
from providers import refused
from points import Own
from outreach import U
host = urllib.parse.urlparse(BASE)
A = [{"type": "hero", "title": "Old title", "button": "Ask"}, {"type": "form", "title": "Write to us"}]; B = [{"type": "hero", "title": "Better title", "button": "Ask"}, {"type": "form", "title": "Write to us"}]
AGENT = "Mozilla/5.0 (iPhone) Safari"

class Page(Own):
    def __init__(s, *m):
        super().__init__(*(m or ("outreach",))); s.slug = f"pt-{U.lower()}-{s.id}"; s.form = s.do("POST", "/r/web_forms", {"name": "Ask", "fields": ["name", "email"]})["id"]
        s.n = s.do("POST", "/r/landing_pages", {"name": "Lamps", "slug": s.slug, "form_id": s.form, "blocks": A, "enabled": True})["id"]
    def web(s, ip, data=None, q="", agent=AGENT):
        c = http.client.HTTPConnection(host.hostname, host.port, timeout=10, source_address=(ip, 0)); c.request("POST" if data else "GET", f"/lp/{s.slug}{q}", urllib.parse.urlencode(data) if data else None, {"User-Agent": agent, **({"Content-Type": "application/x-www-form-urlencoded"} if data else {})})
        r = c.getresponse(); t = r.read().decode(); return r.status, t, "b" if "Better title" in t else "a"
    def start(s, **k): return s.do("POST", f"/landing-pages/{s.n}/test", {"blocks": B, **k})
    def t(s): return json.loads(sql(f"SELECT row_to_json(t) FROM landing_tests t WHERE page_id={s.n} ORDER BY id DESC LIMIT 1"))
    def blocks(s): return s.do("GET", f"/r/landing_pages/{s.n}")["blocks"][0]["title"]
    def set(s, days, **k): sql(f"UPDATE landing_tests SET started_at=now()-interval '{days} days'" + "".join(f",{a}={v}" for a, v in k.items()) + f" WHERE page_id={s.n} AND ended_at IS NULL")

def t_visitors():
    with Page() as p:
        assert "v=" not in re.search(r'action="([^"]*)"', p.web("127.0.1.1")[1])[1]; p.start(note="Title"); seen = {}
        for i in range(2, 42): ip = f"127.0.1.{i}"; seen[ip] = p.web(ip)[2]; assert p.web(ip)[2] == seen[ip], "the same person, the same version"
        a, b = [i for i in seen if seen[i] == "a"], [i for i in seen if seen[i] == "b"]; assert len(a) > 6 and len(b) > 6, (len(a), len(b))
        x = p.t(); assert (x["visits_a"], x["visits_b"]) == (len(a), len(b)), x
        p.web("127.0.1.99", agent="facebookexternalhit/1.1"); assert p.t()["visits_a"] + p.t()["visits_b"] == 40, "robots are nobody"
        for n, ip in enumerate((a[0], b[0], b[1])): s, h, v = p.web(ip, {"name": "Omar", "email": f"o{n}{U}@example.com"}, "?v=" + seen[ip]); assert s == 200 and "Thank you" in h and v == seen[ip], (s, h[-400:])
        p.web(b[0], {"name": "Omar", "email": f"again{U}@example.com"}, "?v=b"); assert p.web(b[2], {"name": "", "email": ""}, "?v=b")[0] == 422
        x = p.t(); assert (x["leads_a"], x["leads_b"]) == (1, 2), x; r = p.do("GET", f"/r/landing_pages/{p.n}"); assert r["testing"] and r["visits"] >= 41 and r["leads"] == 4, r
        d = p.do("GET", f"/landing-pages/{p.n}/test"); assert d["won"] == "" and "100 visits" in d["say"] and d["rows"][0]["by"], d

def t_rules():
    with Page() as p:
        T = f"/landing-pages/{p.n}/test"; refused("blocks", p.me, "POST", T, {"blocks": A}); refused("blocks", p.me, "POST", T, {"blocks": B[:1]}); refused("blocks", p.me, "POST", T, {"blocks": [{"type": "x"}]}); refused("share", p.me, "POST", T, {"blocks": B, "share": 99}); refused("blocks", p.me, "POST", T, {"blocks": []})
        p.do("PATCH", f"/r/landing_pages/{p.n}", {"enabled": False}); refused(None, p.me, "POST", T, {"blocks": B}); p.do("PATCH", f"/r/landing_pages/{p.n}", {"enabled": True}); assert p.do("POST", T + "/end", {"keep": "a"}, ok=False)[0] == 409
        p.start(); assert p.do("POST", T, {"blocks": B}, ok=False)[0] == 409; assert p.do("PATCH", f"/r/landing_pages/{p.n}", {"blocks": B}, ok=False)[0] == 409, "no other content while it runs"
        p.do("PATCH", f"/r/landing_pages/{p.n}", {"name": "Lamps 2", "blocks": A}); refused("keep", p.me, "POST", T + "/end", {"keep": "c"}); p.do("POST", T + "/end", {"keep": "b"}); assert p.blocks() == "Better title" and p.web("127.0.1.50")[2] == "b"
        x = p.t(); assert x["kept"] == "b" and x["ended_by"] and x["blocks_a"][0]["title"] == "Old title", x; p.do("PATCH", f"/r/landing_pages/{p.n}", {"blocks": A}); assert p.blocks() == "Old title"
        assert api("admin", "GET", T, ok=False)[1].get("rows") == [] or api("admin", "GET", T, ok=False)[0] == 404, "another company"; assert api("admin", "POST", T, {"blocks": B}, ok=False)[0] == 404; assert api("hamza", "POST", T, {"blocks": B}, ok=False)[0] in (403, 404)

def t_ends():
    with Page() as p, Page() as q, Page() as r:
        for x, k in ((p, {}), (q, {"auto": False}), (r, {})): x.start(**k)
        p.set(8, visits_a=500, visits_b=500, leads_a=20, leads_b=60); q.set(8, visits_a=500, visits_b=500, leads_a=60, leads_b=20); r.set(3, visits_a=500, visits_b=500, leads_a=20, leads_b=60)
        wait("the end", lambda: p.t()["ended_at"], 60); x = p.t(); assert x["kept"] == "b" and "second version is better" in x["why"] and not x["ended_by"] and p.blocks() == "Better title", x
        wait("a word", lambda: q.t()["told_at"], 60); assert not q.t()["ended_at"] and q.blocks() == "Old title"; d = q.do("GET", f"/landing-pages/{q.n}/test"); assert d["won"] == "a" and d["chance"] < 5, d
        assert not r.t()["ended_at"], "a clear difference after three days is not enough"; assert "4 days left" in r.do("GET", f"/landing-pages/{r.n}/test")["say"] or "5 days left" in r.do("GET", f"/landing-pages/{r.n}/test")["say"]
        r.set(61, leads_b=22); wait("nothing clear", lambda: r.t()["ended_at"], 60); assert r.t()["kept"] == "a" and "no clear difference" in r.t()["why"]

if __name__ == "__main__":
    T = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}; bad = 0
    for k in sys.argv[1:] or T:
        a = time.time()
        try: T[k](); print("PASS", k, f"{time.time()-a:.0f}s", flush=True)
        except Exception: bad = 1; print("FAIL", k); traceback.print_exc()
    sys.exit(bad)
