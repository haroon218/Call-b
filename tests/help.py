#!/usr/bin/env python3
"""The help pages: writing, changes that wait, versions, addresses that move, search and what nobody found, opinions, languages, only for the team, AI, chat window, the form for tickets, the API, the report, rights, each module alone.
Needs aimock. Usage: python3 tests/help.py [name ...]"""
import json, re, sys, time, traceback
from live import api, http_, sql, wait, PORT
import events
from outreach import U
from points import Own
from webchat import HOST, UA, V
from ai import aim
LONG = "<p>" + "You get your money back within five days after the parcel is here. " * 6 + "</p><h2>How to send it</h2><p>Use the box it came in.</p><h2>What it costs</h2><p>Nothing.</p>"
def web(m, u, form=None, **h): return events.web(m, u, form, **{"User-Agent": UA, **h})
def text(h): return re.sub(r"\s+", " ", re.sub(r"<[^>]+>", " ", re.sub(r"<(script|style).*?</\1>", "", h, flags=re.S)))
class H(Own):
    def __init__(s, *mods, on=True): super().__init__(*mods); s.set(enabled=on, code=f"help-{U}-{s.id}")
    def set(s, ok=True, **k): return s.do("PUT", "/help", {**s.do("GET", "/help")["setup"], **k}, ok=ok)
    @property
    def url(s): return s.do("GET", "/help")["url"]
    def write(s, name="How do I send something back?", go=True, **k):
        n = s.do("POST", "/help/articles", {"name": name, "summary": "Within 30 days, for free.", "body": LONG, **k})["id"]
        if go: s.act(n)
        return n
    def act(s, n, a="publish", ok=True): return s.do("POST", f"/help/articles/{n}/act/{a}", {}, ok=ok)
    def show(s, n): return s.do("GET", f"/help/articles/{n}")
    def save(s, n, ok=True, **k): a = s.show(n)["article"]; return s.do("PUT", f"/help/articles/{n}", {**{x: a[x] for x in ("name", "slug", "summary", "body", "topic_id", "lang", "twin_id", "who", "alike", "note")}, **k}, ok=ok)
    def find(s, q, lang=""): c, b, *_ = web("GET", f"{s.url}/find?q={q}&lang={lang}"); assert c == 200, (c, b); return [x["name"] for x in json.loads(b)["articles"]]
    def topic(s, name, **k): return s.do("POST", "/r/help_topics", {"name": name, **k})["id"]

def t_write():
    """What may not be saved, scripts are taken out, changes wait, two people at once, versions, an old address leads on."""
    with H("crm") as c, H("crm") as d:
        other = d.topic("Theirs"); n = c.write(go=False)
        for key, k in (("name", {"name": "", "body": ""}), ("slug", {"name": "x", "slug": "Bad slug!"}), ("slug", {"name": "x", "slug": "search"}), ("lang", {"name": "x", "lang": "xx"}), ("who", {"name": "x", "who": "nobody"}), ("topic_id", {"name": "x", "topic_id": other}), ("alike", {"name": "x", "alike": [f"w{i}" for i in range(41)]}), ("summary", {"name": "x", "summary": "x" * 401})):
            code, r = c.do("POST", "/help/articles", k, ok=False); assert code == 400 and r["error"]["field"] == key, (k, r)
        assert web("GET", f"{c.url}/how-do-i-send-something-back")[0] == 404, "a draft is not public"
        c.act(n); u = c.show(n)["url"]; code, h, _, r = web("GET", u); assert code == 200 and "How do I send something back?" in h and "within five days" in h, text(h)[:300]
        assert "script-src" in r.getheader("Content-Security-Policy", "") and "unsafe-inline" not in re.search(r"script-src[^;]*", r.getheader("Content-Security-Policy"))[0], r.getheader("Content-Security-Policy")
        c.save(n, body=LONG + '<p onclick="x()">New part</p><script>alert(1)</script><img src=x onerror=alert(1)>'); a = c.show(n)["article"]; assert a["changed"] and "script" not in a["body"] and "onclick" not in a["body"] and "onerror" not in a["body"], a["body"][-200:]
        assert "New part" not in web("GET", u)[1], "changes wait"; c.act(n); assert "New part" in web("GET", u)[1]
        e = c.do("POST", "/help/articles", {"name": "Empty"})["id"]; assert c.act(e, ok=False)[0] == 400; c.save(n, name="Oops"); c.act(n, "discard"); a = c.show(n)["article"]; assert a["name"].startswith("How do I") and not a.get("changed")
        code, r = c.save(n, ok=False, updated_at="2020-01-01T00:00:00Z"); assert code == 409 and r["error"]["code"] == "changed", r
        c.save(n, slug="returns", slug_chosen=True); c.act(n); code, _, to, _ = web("GET", u); assert code in (301, 302, 308) and to.endswith("/returns"), (code, to)
        v = c.do("GET", f"/help/articles/{n}/versions"); v = v if isinstance(v, list) else v["rows"]; assert len(v) >= 2 and "within five days" in json.dumps(c.do("GET", f"/help/versions/{v[-1]['id']}")); assert d.do("GET", f"/help/versions/{v[-1]['id']}", ok=False)[0] == 404 and d.do("GET", f"/help/articles/{n}", ok=False)[0] == 404 and d.act(n, ok=False)[0] == 404
        k = c.act(n, "copy")["id"]; assert c.show(k)["article"]["state"] == "draft" and c.show(k)["article"]["name"].endswith("(copy)"); c.act(n, "offline"); assert web("GET", f"{c.url}/returns")[0] == 404 and c.act(n, "offline", ok=False)[0] == 409; assert c.act(n, "dance", ok=False)[0] == 404
        c.do("DELETE", f"/r/help_articles/{k}"); assert c.do("GET", f"/help/articles/{k}", ok=False)[0] == 404

def t_pages():
    """The start, topics with topics in them, a language of its own, only for the team, the map for search engines, switched off."""
    with H("crm") as c:
        t = c.topic("Delivery"); u2 = c.topic("Abroad", parent_id=t); assert c.do("POST", "/r/help_topics", {"name": "Too deep", "parent_id": u2}, ok=False)[0] == 400
        a = c.write("Where is my parcel?", topic_id=t); b = c.write("Do you send to Dubai?", topic_id=u2); s = c.write("What we do with an angry caller", who="team")
        code, h, *_ = web("GET", c.url); assert code == 200 and "Delivery" in h and "Where is my parcel?" in h and "angry" not in h, text(h)[:400]
        slug = sql(f"SELECT slug FROM help_topics WHERE id={t}"); h = web("GET", f"{c.url}/topic/{slug}")[1]; assert "Where is my parcel?" in h and "Do you send to Dubai?" in h or "Abroad" in h, text(h)[:300]
        assert web("GET", c.show(s)["url"])[0] == 404 and "angry" not in json.dumps(c.find("angry")) and any(x["name"].startswith("What we do") for x in json.loads(json.dumps(c.do("GET", "/help/find?q=angry"))).get("articles", c.do("GET", "/help/find?q=angry") if isinstance(c.do("GET", "/help/find?q=angry"), list) else []))
        w = c.write("میرا پارسل کہاں ہے؟", lang="ur", twin_id=a, slug="parcel-ur", slug_chosen=True, summary="ٹریکنگ نمبر سے دیکھیں۔"); h = web("GET", c.show(w)["url"])[1]; assert 'dir="rtl"' in h and 'lang="ur"' in h, h[:200]; h = web("GET", c.show(a)["url"])[1]; assert "hreflang" in h and "parcel-ur" in h
        h = web("GET", c.url + "?lang=ur")[1]; assert "میرا پارسل" in h and "Where is my parcel?" not in text(h); assert c.find("parcel")[0] == "Where is my parcel?" and c.find("parcel", "ur")[0].startswith("میرا"), c.find("parcel", "ur")
        code, x, *_ = web("GET", c.url + "/sitemap.xml"); assert code == 200 and c.show(a)["url"] in x and c.show(s)["url"] not in x and f"/topic/{slug}" in x
        assert web("GET", c.url + "/nothing-here")[0] == 404 and "does not exist" in web("GET", c.url + "/nothing-here")[1]; code, _, to, _ = web("GET", c.url + "/"); assert code == 301 and to == c.url
        for key, k in (("code", {"code": "A b"}), ("code", {"code": "northwind-living"}), ("lang", {"lang": "xx"}), ("contact_url", {"contact_url": "javascript:x"}), ("old_days", {"old_days": -1})): code, r = c.set(ok=False, **k); assert code == 400 and r["error"]["field"] == key, (k, r)
        at = c.url; c.set(enabled=False); assert web("GET", at)[0] == 404 and web("GET", at + "/where-is-my-parcel")[0] == 404; c.set(enabled=True); sql(f"UPDATE companies SET status='suspended' WHERE id={c.id}"); assert web("GET", at)[0] == 404; sql(f"UPDATE companies SET status='active' WHERE id={c.id}")

def t_search():
    """Half a word, other words for the same thing, a word with a mistake, Urdu, and what nobody found."""
    with H("crm") as c:
        a = c.write("How do I send something back?", alike=["refund", "return a parcel"]); b = c.write("How can I pay?", summary="By card or when it arrives.", body="<p>Card, bank or cash.</p>" + LONG)
        for q, want in (("refu", a), ("send+back", a), ("return", a), ("pay", b), ("cash", b)): l = c.find(q); assert l and l[0] == c.show(want)["article"]["name"], (q, l)
        assert c.find("zebra") == [] and c.find("") == [] and c.find("%25") == [] and c.find("%27%22%3Cb%3E") == []
        code, h, *_ = web("GET", c.url + "/search?q=%3Cscript%3Ealert(1)%3C/script%3E"); assert code == 200; import http.client, urllib.parse
        x = http.client.HTTPConnection("127.0.0.1", PORT); x.request("GET", urllib.parse.urlsplit(c.url).path + "/search?q=%3Cscript%3Ealert(1)%3C/script%3E"); assert "<script>alert(1)" not in x.getresponse().read().decode()
        for _ in range(2): web("POST", c.url + "/find?q=Guarantee%20claim"); web("POST", c.url + "/find?q=refund")
        l = c.do("GET", "/help/asked"); assert [(x["q"].lower(), x["n"]) for x in l["none"] if x["n"] > 1] == [("guarantee claim", 2)] and [(x["q"], x["n"]) for x in l["most"]] == [("refund", 2)], l
        for q in ("my number is 03001234567", "omar@example.com"): web("POST", c.url + "/find?q=" + urllib.parse.quote(q))
        l = json.dumps(c.do("GET", "/help/asked")); assert "03001234567" not in l and "omar@example.com" not in l, l

def t_opinions():
    """Yes, no and what was missing: counted once per reader, told to the team and to other systems. Robots do not count."""
    with H("crm") as c:
        n = c.write(); u = c.show(n)["url"]; c.do("POST", "/r/webhooks", {"name": "All", "url": "http://127.0.0.1:9100/open.png", "events": ["help.feedback", "help.published"], "enabled": True})
        for _ in range(3): web("GET", u)
        web("GET", u, **{"User-Agent": "Googlebot/2.1"}); a = c.show(n)["article"]; assert a["visits"] == 3, a["visits"]
        web("POST", u, {"good": "1"}); h = web("POST", u, {"good": "0"})[1]; key = re.search(r'name="note"[^>]*value="([0-9a-f]+)"', h) or re.search(r'value="([0-9a-f]{40,})"[^>]*name="note"', h); assert key, text(h)[-300:]
        web("POST", u, {"note": "0" * 64, "text": "wrong key"}); web("POST", u, {"note": key[1], "text": "How long is <b>the way</b> to Quetta?"}); a = c.show(n); assert (a["article"]["yes"], a["article"]["no"]) == (1, 1) and len(a["notes"]) == 1 and "Quetta" in a["notes"][0]["text"], a["notes"]
        r = c.do("GET", "/r/help_notes")["rows"]; assert len(r) == 1; c.do("PATCH", f"/r/help_notes/{r[0]['id']}", {"done": True}); assert c.do("GET", "/help")["count"]["notes"] == 0
        wait("the event", lambda: sql(f"SELECT payload FROM webhook_deliveries WHERE company_id={c.id} AND event='help.feedback'")); c.set(votes=False); assert "Did this help" not in web("GET", u)[1]; web("POST", u, {"good": "1"}); assert c.show(n)["article"]["yes"] == 1
        r = c.do("GET", "/reports/help?range=30d"); assert r["totals"]["yes"] == 1 and r["totals"]["no"] == 1 and r["totals"]["visits"] >= 3 and r["rows"][0]["name"].startswith("How do I"), r["totals"]

def t_ai():
    """The AI writes an article from a question, from a ticket, translates and shortens. Its own answers know the public articles, never the inside ones."""
    from ready import ai_ready
    ai_ready()
    with H("crm", "ai") as c:
        sql(f"UPDATE companies SET balance=500 WHERE id={c.id}"); r = c.do("POST", "/help/write", {"do": "article", "about": "How high should a lamp hang?"}); assert r["title"] and "<h2" in r["body"] and "script" not in r["body"] and r["alike"], r
        k = c.one(); t = c.do("POST", "/r/tickets", {"subject": "Where is my refund?", "body": "I sent it back a week ago.", "contact_id": k})["id"]; r = c.do("POST", "/help/write", {"do": "ticket", "ticket_id": t}); assert r["body"]
        sent = json.dumps(aim("/_log")[-1]); assert "Where is my refund?" in sent and "every customer with the same question" in sent
        assert c.do("POST", "/help/write", {"do": "ticket", "ticket_id": 1}, ok=False)[0] in (404, 400) and c.do("POST", "/help/write", {"do": "sing"}, ok=False)[0] == 400 and c.do("POST", "/help/write", {"do": "article"}, ok=False)[0] == 400
        assert c.do("POST", "/help/write", {"do": "translate", "lang": "ur", "name": "x", "body": LONG})["body"] and c.do("POST", "/help/write", {"do": "better", "style": "shorter", "body": LONG})["body"]
        n = c.write(); s = c.write("Secret rule for the team", who="team"); k = lambda: sql(f"SELECT string_agg(title,'|' ORDER BY id) FROM kb_sources WHERE company_id={c.id} AND kind='help'"); assert k() == "How do I send something back?", k()
        c.save(n, name="How to return a chair"); assert k().startswith("How do I"), "until it is online"; c.act(n); assert k() == "How to return a chair"; c.act(n, "offline"); assert not k(); c.act(n); c.set(feed_ai=False); assert not k(); c.set(feed_ai=True); assert k()

def t_chat():
    """Answers in the chat window of a website, before anybody writes."""
    with H("crm", "webchat") as c:
        r = c.do("POST", "/r/web_chats", {"name": "Shop", "domains": [HOST], "help": True}); x = c.do("GET", f"/r/web_chats/{r['id']}"); v = V(x); assert v.ask("hi", ok=False)[0] == 200; n = c.write(); s = c.write("Secret", who="team")
        assert [a["name"] for a in v.ask("help")["articles"]] == ["How do I send something back?"]; assert v.ask("help", text="back")["articles"][0]["id"] == n; assert v.ask("help", text="Zebra crossing", k="asked")["articles"] == []; assert c.do("GET", "/help/asked")["none"][0]["n"] == 1
        a = v.ask("help", m=n); assert "within five days" in a["html"] and a["url"].startswith("http"); assert v.ask("help", ok=False, m=s)[0] == 404; v.ask("help", m=n, rating=1); assert c.show(n)["article"]["yes"] == 1 and c.show(n)["article"]["visits"] == 1
        c.do("PATCH", f"/r/web_chats/{r['id']}", {"help": False}); assert V(x).ask("help", ok=False)[0] == 404

def t_form():
    """The form for a ticket shows answers while somebody writes, and says when that was enough."""
    with H("crm") as c:
        c.write(); s = c.do("GET", "/ticket-setup"); s = s.get("setup", s); c.do("PUT", "/ticket-setup", {**s, "page": True}); code = sql(f"SELECT page_code FROM ticket_setup WHERE company_id={c.id}"); st, h, *_ = web("GET", f"/support/{code}?help=1"); assert st == 200 and 'id="maybe"' in h and "/find" in h, text(h)[:200]
        assert "Write to us" in web("GET", c.url)[1]; web("POST", c.url + "/find?solved=1"); assert sql(f"SELECT asked||' '||solved FROM help_ways WHERE company_id={c.id}") == "1 1"; assert c.do("GET", "/reports/help?range=30d")["totals"]["solved"] == 1

def t_api():
    """Programs read, search, write and put online with their own right."""
    with H("crm") as c:
        def key(*x): r = c.do("POST", "/r/api_keys", {"name": "K", "scopes": list(x)}); return {"Authorization": "Bearer " + (r.get("key") or r["once"]["key"]), "Content-Type": "application/json"}
        A, B = key("help"), key("tickets"); call = lambda m, p, d=None, h=A: (lambda x: (x[0], json.loads(x[1] or b"{}")))(http_(m, "/v1/help" + p, d, h))
        st, r = call("POST", "/articles", {"title": "Opening hours", "html": "<p>From nine to six.</p><script>x</script>", "topic": "Shop", "other_words": ["when open"], "status": "live"}); assert st == 200 and r["article"]["status"] == "live" and r["article"]["topic"] == "Shop" and "script" not in r["article"]["html"], r
        n, u = r["article"]["id"], r["article"]["url"]; assert "From nine to six" in web("GET", u)[1]; st, r = call("PUT", f"/articles/{n}", {"html": "<p>From ten to six.</p>"}); assert st == 200 and "From ten" in web("GET", u)[1]
        assert [a["id"] for a in call("GET", "/search?q=open")[1]["articles"]] == [n] and call("GET", "/search")[0] == 400 and call("GET", "/articles?status=live")[1]["articles"][0]["title"] == "Opening hours"; assert call("GET", "/articles", h=B)[0] == 403 and call("GET", "/articles/1")[0] == 404 and call("POST", "/articles", {"title": "x", "status": "now"})[0] == 400
        assert call("PUT", f"/articles/{n}", {"status": "off"})[0] == 200 and web("GET", u)[0] == 404

def t_alone():
    """With customers or the website chat the help pages are there; with another module alone they are not. An agent only reads."""
    for m in ("crm", "webchat"):
        with H(m) as c: assert any(x["key"].startswith("help") for x in c.do("GET", "/me")["menu"]), m; n = c.write(); u = c.show(n)["url"]; assert web("GET", u)[0] == 200; sql(f"UPDATE companies SET modules='{{outreach}}' WHERE id={c.id}"); assert web("GET", u)[0] == 404
    with Own("calls") as c: assert c.do("GET", "/help", ok=False)[0] == 403 and c.do("POST", "/help/articles", {"name": "x"}, ok=False)[0] == 403 and not any(x["key"].startswith("help") for x in c.do("GET", "/me")["menu"])
    assert api("ayesha", "POST", "/help/articles", {"name": "x"}, ok=False)[0] == 403 and api("ayesha", "PUT", "/help", {"enabled": False}, ok=False)[0] == 403

if __name__ == "__main__":
    bad = 0
    for n in sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_")]:
        try: globals()["t_" + n](); print("PASS", n, flush=True)
        except Exception: bad += 1; print("FAIL", n, flush=True); traceback.print_exc()
    sys.exit(bad)
