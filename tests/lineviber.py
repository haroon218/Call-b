#!/usr/bin/env python3
"""LINE accounts and Viber bots: connecting, signatures, files, buttons, start, the phone number, links, campaigns, stopping, the AI, rights, erasing.
Needs tests/appmock.py :9860, metamock :9100 and aimock. Usage: python3 tests/lineviber.py [name ...]"""
import base64, json, random, sys, time, traceback, urllib.request, uuid
from live import BASE, api, http_, sql, wait, tokens, last_id
from providers import refused
from chat import upload
from webchat import quiet
U = uuid.uuid4().hex[:6]; MOCK = "http://127.0.0.1:9860"
PNG = bytes.fromhex("89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c6360000002000001e221bc330000000049454e44ae426082")
def mock(path, **k): return json.loads(urllib.request.urlopen(urllib.request.Request(f"{MOCK}/_{path}", json.dumps(k).encode()), timeout=50).read())
def look(path): return json.loads(urllib.request.urlopen(f"{MOCK}/_{path}").read())
def msgs(c, who="admin"): return api(who, "GET", f"/inbox/{c}")["messages"]
class Bot:
    def __init__(me, app="line", who="admin", **k):
        me.app, me.who, me.token = app, who, f"{app}-ok-{uuid.uuid4().hex}"; me.res = app + "_accounts"
        b = {"name": f"{U} {app}", "token": me.token, **k}
        if app == "line": b.setdefault("secret", look(f"bot?app=line&token={me.token}")["secret"])
        me.id = api(who, "POST", "/r/" + me.res, b)["id"]; me.at = me.row()["account_id"]
    def row(me): return api(me.who, "GET", f"/r/{me.res}/{me.id}")
    def real(me): return look(f"bot?app={me.app}&token={me.token}")
class P:
    """One person in LINE or Viber."""
    def __init__(me, bot, name="Aiko Tanaka"):
        me.bot, me.name = bot, name; me.u = "U" + uuid.uuid4().hex if bot.app == "line" else base64.b64encode(uuid.uuid4().bytes).decode()
        if bot.app == "line": mock("set", names={me.u: name})
    def do(me, **k): r = mock(me.bot.app, token=me.bot.token, user=me.u, **({} if me.bot.app == "line" else {"name": me.name}), **k); return r
    def say(me, text, **k): r = me.do(message={"type": "text", "text": text}, **k); assert r["code"] == 200, r; return r
    def start(me, **k): return me.do(type="follow") if me.bot.app == "line" else me.do(event="conversation_started", **k)
    def press(me, data): return me.do(type="postback", data=data) if me.bot.app == "line" else me.say("p:" + data)
    def conv(me, secs=20): return int(wait("the conversation", lambda: sql(f"SELECT id FROM conversations WHERE account_id={me.bot.at} AND peer_id='{me.u}'"), secs))
    def got(me, text, secs=20): c = me.conv(); return wait(f"“{text}” in the Inbox", lambda: next((m for m in reversed(msgs(c)) if text in (m["body"] or "") and m["direction"] == "in"), None), secs)
    def sent(me): return [x for x in look("sent?app=" + me.bot.app) if x["to"] == me.u]
    def heard(me, text, secs=20): return wait(f"“{text}” in {me.bot.app}", lambda: next((x for x in reversed(me.sent()) if text in json.dumps(x["body"], ensure_ascii=False)), None), secs)
both = ("line", "viber")

def t_connect():
    """The token is tried at once, the address is told to the app, and only signed messages count."""
    refused("token", "admin", "POST", "/r/line_accounts", {"name": "x"}); refused("secret", "admin", "POST", "/r/line_accounts", {"name": "x", "token": "line-ok-1", "secret": "short"}); refused("token", "admin", "POST", "/r/viber_accounts", {"name": "x"}); refused("sender", "admin", "POST", "/r/viber_accounts", {"name": "x", "token": "viber-ok-1", "sender": "x" * 29})
    for app in both:
        b = Bot(app); r = b.row(); assert r["state"] == "on" and not r["problem"] and r["username"] and b.token not in json.dumps(r), r; hook = b.real()["hook"]; assert f"/hooks/{app}/" in hook, hook
        path = hook[hook.index("/hooks"):]; assert http_("POST", path, b"{}")[0] == 401 and http_("POST", path, b"{}", {"X-Line-Signature": "x", "X-Viber-Content-Signature": "00"})[0] == 401 and http_("POST", path[:-3] + "abc", b"{}")[0] == 404
        d = api("admin", "POST", f"/r/{b.res}", {"name": U + " twice", "token": b.token, **({"secret": b.real()["secret"]} if app == "line" else {})})["id"]; r = api("admin", "GET", f"/r/{b.res}/{d}"); assert r["state"] == "error" and "connected already" in r["problem"], r; api("admin", "DELETE", f"/r/{b.res}/{d}"); assert b.row()["state"] == "on"
        w = api("admin", "POST", f"/r/{b.res}", {"name": U + " wrong", "token": "nope", **({"secret": "0" * 32} if app == "line" else {})})["id"]; r = api("admin", "GET", f"/r/{b.res}/{w}"); assert r["state"] == "error" and "does not know this token" in r["problem"], r; refused("token", "admin", "POST", f"/chat-bots/{w}/check"); api("admin", "DELETE", f"/r/{b.res}/{w}")
        api("admin", "PATCH", f"/r/{b.res}/{b.id}", {"enabled": False}); refused("", "admin", "POST", f"/chat-bots/{b.id}/check", code=409)
        if app == "viber": assert b.real()["hook"] == ""
        api("admin", "PATCH", f"/r/{b.res}/{b.id}", {"enabled": True}); assert b.real()["hook"] and b.row()["state"] == "on"; api("admin", "POST", f"/chat-bots/{b.id}/check"); p = P(b); p.say("Hi"); p.conv(); refused("", "admin", "DELETE", f"/r/{b.res}/{b.id}", code=409)
    b = Bot("line", secret="0" * 32); r = b.row(); assert r["state"] == "error" and "secret is wrong" in r["problem"], r
    tok = f"line-ok-{uuid.uuid4().hex}"; mock("set", line=tok, active=False); l = api("admin", "POST", "/r/line_accounts", {"name": U + " off", "token": tok, "secret": look(f"bot?app=line&token={tok}")["secret"]})["id"]; r = api("admin", "GET", f"/r/line_accounts/{l}"); assert "Use webhook" in r["problem"] and r["most"] == 500, r
    mock("set", line=tok, active=True, mode="chat"); api("admin", "POST", f"/chat-bots/{l}/check"); assert "response mode" in api("admin", "GET", f"/r/line_accounts/{l}")["problem"]; mock("set", line=tok, mode="bot"); api("admin", "POST", f"/chat-bots/{l}/check"); assert api("admin", "GET", f"/r/line_accounts/{l}")["state"] == "on"

def t_talk():
    """Text, answers, pictures, files, voice, places, stickers, repeats, and who blocked us."""
    quiet()
    for app in both:
        b = Bot(app); p = P(b, "Maria Santos"); p.say("Is the lamp in stock?"); c = p.conv(); v = api("ayesha", "GET", f"/inbox/{c}")["conversation"]; assert v["channel"] == app and v["peer_name"] == "Maria Santos" and v["can_reply"], v
        api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Yes, two are left."}); s = p.heard("two are left")
        if app == "line": assert s["how"] == "reply"; api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Anything else?"}); assert p.heard("Anything else")["how"] == "push"; assert b.row()["used"] == 1
        sql(f"UPDATE conversations SET last_inbound_at=now()-interval '40 days' WHERE id={c}"); sql(f"UPDATE chat_app_people SET reply_until=now()-interval '1 minute' WHERE conversation_id={c}"); api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Still here?"}); p.heard("Still here")
        if app == "line":
            i = str(time.time_ns()); r = p.do(message={"type": "image"}, id=i, file={"data": base64.b64encode(PNG).decode(), "mime": "image/png"}); assert r["code"] == 200, r; p.do(message={"type": "video"}, file={"data": base64.b64encode(b"\0\0\0\x18ftypmp42\0\0\0\0mp42isom" + b"\0" * 99).decode(), "mime": "video/mp4"}, wait=1); p.do(message={"type": "file", "fileName": "order.pdf"}, file={"data": base64.b64encode(b"%PDF-1.4 test").decode(), "mime": "application/pdf"}); p.do(message={"type": "location", "title": "Home", "address": "Shibuya", "latitude": 35.66, "longitude": 139.7}); p.do(message={"type": "sticker", "packageId": "1", "stickerId": "1", "keywords": ["Happy", "Yes"]}); p.do(message={"type": "imagemap"})
        else:
            f = lambda d, m, n: mock("file", data=base64.b64encode(d).decode(), mime=m, name=n)["url"]
            p.do(message={"type": "picture", "media": f(PNG, "image/png", "a.png"), "text": ""}); p.do(message={"type": "video", "media": f(b"\0\0\0\x18ftypmp42\0\0\0\0mp42isom" + b"\0" * 99, "video/mp4", "a.mp4")}); p.do(message={"type": "file", "media": f(b"%PDF-1.4 test", "application/pdf", "b"), "file_name": "order.pdf"}); p.do(message={"type": "location", "location": {"lat": 14.55, "lon": 121.02}}); p.do(message={"type": "sticker", "sticker_id": 1}); p.do(message={"type": "rich_media"})
        k = [(m["kind"], m["body"]) for m in msgs(c) if m["direction"] == "in"][1:]; assert [x[0] for x in k] == ["image", "video", "document", "location", "text", "unsupported"] and "Sticker" in k[4][1], k
        pic = next(m for m in msgs(c) if m["kind"] == "image"); code, body = http_("GET", f"/api/inbox/media/{pic['id']}", headers={"Authorization": "Bearer " + tokens["ayesha"][0]}); assert code == 200 and body == PNG, (code, body[:80]); doc = next(m for m in msgs(c) if m["kind"] == "document"); assert doc["media"]["name"] == "order.pdf", doc
        n0 = len(msgs(c))
        for _ in range(2):
            if app == "line": p.do(message={"type": "text", "text": "Once"}, id="777" + U)
            else: p.do(message={"type": "text", "text": "Once"}, message_token=123456789012345 + int(U, 16))
        assert len(msgs(c)) == n0 + 1, "a repeated event counts once"
        cu, u = upload("ayesha", f"/inbox/{c}/media", PNG, f"{U}.png", "image/png", "Like this?"); assert cu == 200, u; x = p.heard("/m/"); p.heard("Like this?"); assert (x["body"][0]["type"] == "image") if app == "line" else x["body"]["type"] in ("picture", "file"), x
        long = ("word " * 800).strip(); api("ayesha", "POST", f"/inbox/{c}/messages", {"text": long}); p.heard("word word")
        if app == "line":
            p.do(message={"type": "text", "text": "a slip"}, id="888" + U); p.do(type="unsend", id="888" + U); assert "taken back" in p.got("taken back")["body"]; p.do(source="group", message={"type": "text", "text": "group " + U}); time.sleep(.5); assert sql(f"SELECT count(*) FROM messages WHERE body='group {U}'") == "0"; p.do(type="unfollow")
        else:
            m = p.sent()[-1]; p.do(event="delivered", message_token=m["token"]); p.do(event="seen", message_token=m["token"]); wait("read", lambda: [x for x in msgs(c) if x["direction"] == "out"][-1]["status"] == "read"); p.do(event="unsubscribed")
        wait("gone", lambda: sql(f"SELECT gone_at IS NOT NULL FROM chat_app_people WHERE conversation_id={c}") == "t")
        if app == "line": mock("line", token=b.token, user=p.u, type="unfollow")
        code, e = api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Hello?"}, ok=False); assert code == 409 and "blocked you" in e["error"]["message"], e; p.say("I am back"); wait("back", lambda: sql(f"SELECT gone_at IS NULL FROM chat_app_people WHERE conversation_id={c}") == "t")

def t_start():
    """The first answer with its buttons, links that say where somebody comes from, and the phone number."""
    quiet(); ph = "9230" + str(random.randrange(10**7, 10**8)); k = api("admin", "POST", "/r/contacts", {"name": "Omar Sheikh " + U, "phone": "+" + ph})["id"]
    for app in both:
        b = Bot(app, start_text="Hello {{name}}, welcome!", **({"ask_phone": "first", "ask_text": "Your number, please"} if app == "viber" else {})); api("admin", "PUT", f"/meta/accounts/{b.at}/chat", {**api("admin", "GET", f"/meta/accounts/{b.at}/chat"), "menu": {"greeting": "", "starters": [{"q": "Where is my order?", "a": "Send us your number " + U}], "items": []}})
        p = P(b, "Omar"); p.start(); s = p.heard("Hello Omar, welcome!")["body"]
        if app == "line": q = s[-1]["quickReply"]["items"][0]["action"]; assert q["label"] == "Where is my order?", q; p.press(q["data"])
        else: q = s["keyboard"]["Buttons"][0]; assert q["Text"] == "Where is my order?", q; p.say(q["ActionBody"])
        p.heard("Send us your number"); assert p.got("Where is my order?")["kind"] == "button"; c = p.conv()
        if app == "viber":
            p.heard("Your number, please"); assert p.heard("share-phone"); p.do(message={"type": "contact", "contact": {"name": "", "phone_number": ph}}); wait("the number", lambda: sql(f"SELECT phone FROM chat_app_people WHERE conversation_id={c}") == ph); assert sql(f"SELECT proved FROM chat_app_people WHERE conversation_id={c}") == "f", "Viber does not vouch for it"
        else: code, e = api("ayesha", "POST", f"/inbox/{c}/ask-phone", ok=False); assert code == 409, e
        l = api("admin", "POST", "/r/chat_links", {"name": U + " flyer " + app, "account_id": b.at, "text": "Hi, I saw the flyer"}); code, h = jump(l["code"]); assert code == 302 and (h.startswith("https://line.me/R/oaMessage/%40") and "%23" + l["code"] in h if app == "line" else h == f"viber://pa?chatURI={b.row()['username']}&context={l['code']}"), h
        q = P(b, "Zara")
        if app == "line": q.say(f"Hi, I saw the flyer (#{l['code']})"); assert q.got("the flyer")["body"] == "Hi, I saw the flyer"
        else: q.start(context=l["code"])
        cq = q.conv(); wait("the link", lambda: sql(f"SELECT link_id FROM conversations WHERE id={cq}") == str(l["id"]))
        x = next(x for x in api("admin", "GET", f"/contacts/{k}/telegram")["links"] if x["app"] == app and x["name"] == b.row()["name"]); q = P(b, "Omar S"); u = urllib.request.unquote(x["url"])
        if app == "line": q.say(u.split("/?")[1])
        else: q.start(context=u.split("context=")[1])
        cq = q.conv(); wait("the contact", lambda: sql(f"SELECT contact_id FROM conversations WHERE id={cq}") == str(k))
def jump(code):
    class N(urllib.request.HTTPRedirectHandler):
        def redirect_request(*a): return None
    try: r = urllib.request.build_opener(N).open(urllib.request.Request(f"{BASE}/l/{code}", headers={"User-Agent": "Mozilla/5.0"})); return r.status, ""
    except urllib.error.HTTPError as e: return e.code, e.headers.get("Location", "")

def t_offers():
    """One campaign over all three apps, a button that is counted, STOP, and the limit of LINE."""
    quiet(); bots = [Bot(a) for a in both]; people = [P(b, f"T{i} {U}") for i, b in enumerate(bots)]
    for p in people: p.say("Hello"); c = p.conv(); k = api("admin", "POST", "/r/contacts", {"name": f"{p.name} {p.bot.app}", "phone": "+9231" + str(random.randrange(10**7, 10**8))})["id"]; sql(f"UPDATE conversations SET contact_id={k} WHERE id={c}"); api("admin", "POST", f"/contacts/{k}/tags", {"tag": "off" + U}, ok=False); sql(f"UPDATE contacts SET tags=array_append(tags,'off{U}') WHERE id={k}"); p.k = k
    g = api("admin", "POST", "/r/segments", {"name": U, "rules": [{"field": "tag", "op": "is", "value": "off" + U}]})["id"]; o = api("admin", "POST", "/r/outreach", {"name": U, "channel": "telegram", "segment_id": g, "from_hour": 0, "to_hour": 24, "past_limit": True, "content": {"text": "Lamps from 20, " + U, "url": "https://shop.example.com/lamps", "button": "See them", "image": "https://shop.example.com/l.jpg"}})["id"]
    r = api("admin", "GET", f"/outreach/{o}/reach"); assert r["reach"] == 2, r; api("admin", "POST", f"/outreach/{o}/act/start")
    for p in people: p.heard("Lamps from 20"); m = json.dumps(p.sent()[-1]["body"]); assert "/e/" in m, m
    people[0].say("Nice"); wait("answered", lambda: sql(f"SELECT count(*) FROM outreach_people WHERE outreach_id={o} AND replied_at IS NOT NULL") == "1"); people[1].say("STOP"); c = people[1].conv(); wait("no offers", lambda: sql(f"SELECT offers FROM chat_app_people WHERE conversation_id={c}") == "f"); assert api("admin", "GET", f"/outreach/{o}/reach")["reach"] == 1
    d = api("admin", "GET", "/reports/telegram?days=7"); assert d["totals"]["sent"] >= 2 and d["subs"]["people"] >= 1; d = api("admin", "GET", "/reports/chat-apps?days=7"); assert {"line", "viber"} <= {x["channel"] for x in d["apps"]}, d["apps"]
    p = people[0]; mock("set", quota=0); api("ayesha", "POST", f"/inbox/{p.conv()}/messages", {"text": "free"}); code, e = api("ayesha", "POST", f"/inbox/{p.conv()}/messages", {"text": "not free"}, ok=False); mock("set", quota=500); assert code == 409 and "this month" in e["error"]["message"], e

def t_ai():
    """The AI answers in both apps, and shows that it writes in LINE."""
    from ready import ai_ready; ai_ready()
    for app in both:
        b = Bot(app, start_text=""); g = api("admin", "POST", "/r/ai_agents", {"name": f"{U} {app} AI", "enabled": True, "about": "Northwind sells furniture.", "wait_seconds": 1, "account_ids": [b.at]})["id"]
        try: p = P(b, "Yuki"); p.say("Do you take credit cards?"); c = p.conv(); m = wait("the AI", lambda: next((m for m in msgs(c) if m["direction"] == "out" and m["ai"]), None), 30); p.heard(m["body"][:30].split('"')[0].split("\n")[0]); assert app != "line" or b.real()["loading"]
        finally: api("admin", "DELETE", f"/r/ai_agents/{g}")

def t_rights():
    """Only who may set up apps sees the setup, other companies see nothing, and a company without the module has no page."""
    b = Bot("line"); refused("", "ayesha", "POST", "/r/line_accounts", {"name": "x", "token": "line-ok-2", "secret": "0" * 32}, code=403); refused("", "ayesha", "POST", f"/chat-bots/{b.id}/check", code=403); assert api("admin@bluebird.test", "GET", f"/r/line_accounts/{b.id}", ok=False)[0] in (403, 404)
    menu = json.dumps(api("admin", "GET", "/me")); assert "/line-accounts" in menu and "/viber-bots" in menu; assert "/line-accounts" not in json.dumps(api("admin@bluebird.test", "GET", "/me")); assert b.token not in sql("SELECT coalesce(string_agg(detail::text,''),'') FROM audit_logs WHERE entity IN ('line_accounts','viber_accounts')")
    l = api("admin", "GET", "/chat-bots")["rows"]; assert {"line"} <= {x["kind"] for x in l} and all(x["kind"] != "own" for x in l)

if __name__ == "__main__":
    fine = True
    for n in sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_")]:
        t = time.time(); f = globals()["t_" + n]
        try: f(); print(f"PASS {n:9} {time.time()-t:4.0f}s  {f.__doc__}", flush=True)
        except Exception as e: fine = False; traceback.print_exc(); print("FAIL", n, type(e).__name__, str(e)[:700], flush=True)
    sys.exit(not fine)
