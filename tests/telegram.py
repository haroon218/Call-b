#!/usr/bin/env python3
"""Telegram bots and own channels: connecting, both ways messages can come, files, buttons, the phone number, stopping, AI, campaigns, automations, the API for other apps, reports, rights.
Needs tests/tgmock.py :9850, metamock :9100 and aimock :9200. Usage: python3 tests/telegram.py [name ...]"""
import hashlib, hmac, http.server, json, random, sys, threading, time, traceback, urllib.request, uuid
from live import BASE, api, http_, sql, wait, tokens
from providers import refused
from chat import upload
from webchat import quiet
U = uuid.uuid4().hex[:6]; MOCK = "http://127.0.0.1:9850"; n = random.randrange(10**8, 10**9)
def mock(act, **k): return json.loads(urllib.request.urlopen(urllib.request.Request(f"{MOCK}/_{act}", json.dumps(k).encode()), timeout=50).read())
def token(): global n; n += 1; return f"{n}:AAE{uuid.uuid4().hex}"
def msgs(c, who="admin"): return api(who, "GET", f"/inbox/{c}")["messages"]
class Bot:
    def __init__(me, who="admin", co=0, hook=False, **k):
        me.token, me.who, me.co = token(), who, co
        if hook: mock("set", token=me.token, http=True)
        me.id = api(who, "POST", "/r/telegram_bots", {"name": f"{U} bot {n}", "token": me.token, **k}, company=co)["id"]; me.at = me.row()["account_id"]; me.seen = me.log()["n"]
    def row(me): return api(me.who, "GET", f"/r/telegram_bots/{me.id}", company=me.co)
    def log(me, after=0): return json.loads(urllib.request.urlopen(f"{MOCK}/_calls?token={me.token}&after={after}").read())
    def sent(me, what="send", after=0): return [c for c in me.log(after)["calls"] if c["method"].startswith(what) and c["ok"] and c["method"] != "sendChatAction"]
    def last(me, what="send"): return me.sent(what)[-1]
class P:
    """One person in Telegram."""
    def __init__(me, bot, name="Hina", **k): me.bot, me.u = bot, {"id": random.randrange(10**8, 9 * 10**8), "first_name": name, "username": f"p_{uuid.uuid4().hex[:8]}", "language_code": "en", **k}
    def say(me, text=None, **k): return mock("say", token=me.bot.token, user=me.u, message={**({"text": text} if text else {}), **k.pop("message", {})}, **k)
    def start(me, code=""): return me.say("/start" + (" " + code if code else ""))
    def press(me, data, **k): return mock("press", token=me.bot.token, user=me.u, data=data, **k)
    def conv(me, secs=20): return int(wait("the conversation", lambda: sql(f"SELECT id FROM conversations WHERE account_id={me.bot.at} AND peer_id='{me.u['id']}'"), secs))
    def got(me, text, secs=20): c = me.conv(); return wait(f"“{text}” in the Inbox", lambda: next((m for m in reversed(msgs(c)) if text in (m["body"] or "") and m["direction"] == "in"), None), secs)
    def heard(me, text, secs=20): return wait(f"“{text}” in Telegram", lambda: next((c for c in reversed(me.bot.sent()) if str(c["in"]["chat_id"]) == str(me.u["id"]) and text in c["in"].get("text", c["in"].get("caption", ""))), None), secs)

def t_connect():
    """The token is checked at once. Without HTTPS we ask for messages, with an address Telegram calls us."""
    refused("token", "admin", "POST", "/r/telegram_bots", {"name": "x", "token": "hello"}); refused("token", "admin", "POST", "/r/telegram_bots", {"name": "x"})
    b = Bot(about="Furniture", greeting="Ask us anything", app_label="Shop", app_url="https://shop.example.com/"); r = b.row(); assert r["state"] == "on" and r["pull"] and r["username"].startswith("switchyard") and not r.get("token_enc") and b.token not in json.dumps(r), r
    l = b.log(); assert l["hook"] == "" and l["commands"][0]["command"] == "start" and l["menu"] == {"type": "web_app", "text": "Shop", "web_app": {"url": "https://shop.example.com/"}}; assert b.last("setMyDescription")["in"]["description"] == "Ask us anything" and b.last("setMyShortDescription")["in"]["short_description"] == "Furniture"
    refused("app_url", "admin", "PATCH", f"/r/telegram_bots/{b.id}", {"app_url": "http://shop.example.com"}); refused("app_url", "admin", "PATCH", f"/r/telegram_bots/{b.id}", {"app_url": ""}); refused("about", "admin", "PATCH", f"/r/telegram_bots/{b.id}", {"about": "x" * 121})
    w = api("admin", "POST", "/r/telegram_bots", {"name": U + " wrong", "token": "123456:BBB" + "x" * 32})["id"]; r = api("admin", "GET", f"/r/telegram_bots/{w}"); assert r["state"] == "error" and "does not know this token" in r["problem"], r; refused("token", "admin", "POST", f"/telegram-bots/{w}/check"); api("admin", "DELETE", f"/r/telegram_bots/{w}"); assert sql(f"SELECT count(*) FROM meta_accounts WHERE id={r['account_id']}") == "0"
    d = api("admin", "POST", "/r/telegram_bots", {"name": U + " twice", "token": b.token})["id"]; r = api("admin", "GET", f"/r/telegram_bots/{d}"); assert r["state"] == "error" and "connected already" in r["problem"], r; assert b.row()["state"] == "on"; api("admin", "DELETE", f"/r/telegram_bots/{d}")
    h = Bot(hook=True); r = h.row(); l = h.log(); assert not r["pull"] and "/hooks/telegram/" in l["hook"] and len(l["secret"]) == 64, l; assert h.token not in l["hook"]
    path = l["hook"][l["hook"].index("/hooks"):]; u = {"update_id": 1, "message": {"message_id": 1, "from": {"id": 5, "first_name": "Eve"}, "chat": {"id": 5, "type": "private"}, "date": 1, "text": "forged"}}
    assert http_("POST", path, u)[0] == 401 and http_("POST", path, u, {"X-Telegram-Bot-Api-Secret-Token": "x" * 64})[0] == 401 and http_("POST", path[:-3] + "abc", u)[0] == 404 and http_("POST", path, b"no json", {"X-Telegram-Bot-Api-Secret-Token": l["secret"]})[0] == 400; assert sql(f"SELECT count(*) FROM conversations WHERE account_id={h.at}") == "0"
    api("admin", "PATCH", f"/r/telegram_bots/{h.id}", {"enabled": False}); assert h.log()["hook"] == ""; refused("", "admin", "POST", f"/telegram-bots/{h.id}/check", code=409); api("admin", "PATCH", f"/r/telegram_bots/{h.id}", {"enabled": True}); assert h.log()["hook"]; assert api("admin", "POST", f"/telegram-bots/{h.id}/check") == {"waiting": 0, "problem": ""}
    p = P(h); p.start(); p.conv(); refused("", "admin", "DELETE", f"/r/telegram_bots/{h.id}", code=409); assert h.log()["hook"], "a refused deletion leaves the bot connected"
    assert b.token not in sql(f"SELECT coalesce(string_agg(detail::text,''),'') FROM audit_logs WHERE company_id=1 AND entity='telegram_bots'") and not any(r["channel"] == "telegram" for r in api("admin", "GET", "/r/meta_accounts?limit=100")["rows"])

def t_talk():
    """Both ways a message comes in, and everything that can be in it."""
    quiet(); f = api("admin", "GET", "/inbox")["rows"]
    for hook in (False, True):
        b = Bot(hook=hook); p = P(b, "Sadia", last_name="Noor"); r = p.say("Is the lamp in stock?"); assert not hook or r["code"] == 200; m = p.got("lamp in stock"); c = p.conv(); v = api("ayesha", "GET", f"/inbox/{c}"); assert v["conversation"]["channel"] == "telegram" and v["conversation"]["peer_name"] == "Sadia Noor" and v["conversation"]["can_reply"] and not v["conversation"]["reply_until"] and v["app"]["username"] == p.u["username"] and v["app"]["may_ask"], v["conversation"]
        api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Yes, two are left."}); s = p.heard("two are left"); assert s["method"] == "sendMessage"
    sql(f"UPDATE conversations SET last_inbound_at=now()-interval '40 days' WHERE id={c}"); api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Still here?"}); p.heard("Still here")
    first = msgs(c)[0]; api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "About the lamp", "reply_to": first["id"]}); s = p.heard("About the lamp"); assert s["in"]["reply_parameters"]["message_id"] == r["message_id"], s; assert msgs(c)[-1]["quote"] == "Is the lamp in stock?"
    api("ayesha", "POST", f"/inbox/{c}/react", {"message_id": first["id"], "emoji": "❤️"}); assert b.last("setMessageReaction")["in"] == {"chat_id": str(p.u["id"]), "message_id": r["message_id"], "reaction": [{"type": "emoji", "emoji": "❤"}]}; refused("emoji", "ayesha", "POST", f"/inbox/{c}/react", {"message_id": first["id"], "emoji": "🧀"})
    p.say("Thanks", message={"reply_to_message": {"message_id": s["message_id"], "from": {"id": 1}, "chat": {"id": p.u["id"], "type": "private"}, "date": 1}}); assert p.got("Thanks")["quote"] == "About the lamp"
    PNG = bytes.fromhex("89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c6360000002000001e221bc330000000049454e44ae426082"); mock("file", token=b.token, id="pic-1", hex=PNG.hex(), path="photos/file_1.png"); mock("file", token=b.token, id="big-1", hex="00", path="x.mp4", big=True)
    p.say(message={"photo": [{"file_id": "small", "file_unique_id": "a", "width": 90, "height": 90, "file_size": 10}, {"file_id": "pic-1", "file_unique_id": "b", "width": 900, "height": 900, "file_size": 99}], "caption": "My corner " + U}); m = p.got("My corner"); assert m["kind"] == "image", m; assert api("ayesha", "GET", f"/inbox/media/{m['id']}") == PNG
    p.say(message={"video": {"file_id": "big-1", "file_unique_id": "c", "width": 1, "height": 1, "duration": 9, "file_size": 30 << 20}, "caption": "Film " + U}); m = p.got("Film"); c_, e = api("ayesha", "GET", f"/inbox/media/{m['id']}", ok=False); assert c_ == 502 and "20 MB" in e["error"]["message"], e
    p.say(message={"location": {"latitude": 31.52, "longitude": 74.35}}); wait("the place", lambda: msgs(c)[-1]["kind"] == "location"); p.say(message={"sticker": {"file_id": "s", "file_unique_id": "s", "emoji": "👍", "width": 1, "height": 1, "type": "regular", "is_animated": False, "is_video": False}}); wait("the sticker", lambda: msgs(c)[-1]["kind"] == "image" and msgs(c)[-1]["media"]["name"] == "Sticker")
    cu, u = upload("ayesha", f"/inbox/{c}/media", PNG, f"{U}.png", "image/png", "Like this?"); assert cu == 200, u; s = [q for q in b.sent("sendPhoto")][-1]; assert s["files"]["photo"]["size"] == len(PNG) and s["files"]["photo"]["head"].startswith("89504e47"), s; p.heard("Like this?")
    n0 = len(msgs(c)); u = {"update_id": 999999, "message": {"message_id": 7777, "from": p.u, "chat": {"id": p.u["id"], "type": "private"}, "date": 1, "text": "Once " + U}}; l = b.log(); path = l["hook"][l["hook"].index("/hooks"):]
    for _ in range(3): assert http_("POST", path, u, {"X-Telegram-Bot-Api-Secret-Token": l["secret"]})[0] == 200
    assert len(msgs(c)) == n0 + 1, "Telegram sends a message again when it is unsure"
    mock("say", token=b.token, user={"id": -100123, "first_name": "Group"}, chat="group", message={"text": "group talk " + U}); time.sleep(1); assert sql(f"SELECT count(*) FROM messages WHERE body='group talk {U}'") == "0", "groups are not for the Inbox"
    long = "word " * 900; api("ayesha", "POST", f"/inbox/{c}/messages", {"text": long[:4000].strip()}); time.sleep(.3); assert all(len(q["in"].get("text", "")) <= 4096 for q in b.sent())

def t_start():
    """Start, starters, commands, deep links that say where somebody comes from, and the button that shares the number."""
    quiet(); b = Bot(hook=True, start_text="Hello {{name}}, welcome!", ask_phone="first", ask_text="Your number, please"); api("admin", "PUT", f"/meta/accounts/{b.at}/chat", {**api("admin", "GET", f"/meta/accounts/{b.at}/chat"), "menu": {"greeting": "", "starters": [{"q": "Where is my order?", "a": "Send us your number " + U}], "items": [{"title": "Showrooms", "url": "https://shop.example.com/showrooms", "a": "Clifton and Gulberg " + U}]}}); assert [x["command"] for x in b.log()["commands"]][:2] == ["start", "showrooms"], b.log()["commands"]
    p = P(b, "Omar"); p.start(); s = p.heard("Hello Omar, welcome!"); k = s["in"]["reply_markup"]["inline_keyboard"]; assert k[0][0]["text"] == "Where is my order?" and len(k[0][0]["callback_data"].encode()) <= 64, k; a = p.heard("Your number, please"); assert a["in"]["reply_markup"]["keyboard"][0][0]["request_contact"] is True
    p.press(k[0][0]["callback_data"], message_id=s["message_id"]); p.heard("Send us your number"); assert b.sent("answerCallbackQuery"); p.say("/showrooms"); p.heard("Clifton and Gulberg"); c = p.conv()
    ph = "92301" + str(random.randrange(10**6, 10**7)); k = api("admin", "POST", "/r/contacts", {"name": "Omar Sheikh " + U, "phone": "+" + ph})["id"]
    p.say(message={"contact": {"phone_number": "+923009998877", "first_name": "Somebody Else", "user_id": 5}}); time.sleep(.5); assert sql(f"SELECT proved FROM chat_app_people WHERE conversation_id={c}") == "f", "a card of another person proves nothing"
    p.say(message={"contact": {"phone_number": ph, "first_name": "Omar", "user_id": p.u["id"]}}); wait("the proof", lambda: sql(f"SELECT proved FROM chat_app_people WHERE conversation_id={c}") == "t"); assert sql(f"SELECT contact_id FROM conversations WHERE id={c}") == str(k); s = p.heard("Thank you"); assert s["in"]["reply_markup"] == {"remove_keyboard": True}; v = api("admin", "GET", f"/inbox/{c}")["app"]; assert v["proved"] and not v["may_ask"] and v["phone"] == ph, v
    q = P(b, "Nida"); q.start(); q.heard("Your number"); ph2 = "92302" + str(random.randrange(10**6, 10**7)); q.say(message={"contact": {"phone_number": ph2, "first_name": "Nida", "user_id": q.u["id"]}}); wait("a new contact", lambda: sql(f"SELECT phone_norm||source FROM contacts WHERE id=(SELECT contact_id FROM conversations WHERE id={q.conv()})") == ph2 + "telegram")
    l = api("admin", "POST", "/r/chat_links", {"name": U + " poster", "account_id": b.at, "text": ""}); r = api("admin", "GET", f"/r/chat_links/{l['id']}"); w = P(b, "Link"); code = sql(f"SELECT code FROM short_links WHERE id={l['id']}"); w.start(code); cw = w.conv(); wait("where they came from", lambda: sql(f"SELECT link_id FROM conversations WHERE id={cw}") == str(l["id"]))
    u = api("ayesha", "GET", f"/contacts/{k}/telegram")["url"]; assert u.startswith("https://t.me/") and "?start=k" in u, u; z = P(b, "Known"); z.start(u.split("start=")[1]); wait("the contact of the link", lambda: sql(f"SELECT contact_id FROM conversations WHERE id={z.conv()}") == str(k)); y = P(b, "Liar"); y.start(f"k{k}-" + "0" * 20); time.sleep(.5); assert sql(f"SELECT coalesce(contact_id,0) FROM conversations WHERE id={y.conv()}") != str(k)
    x = P(Bot(hook=True), "Ask"); x.say("Hello " + U); x.got("Hello"); api("ayesha", "POST", f"/inbox/{x.conv()}/ask-phone"); s = x.bot.last(); assert s["in"]["reply_markup"]["keyboard"][0][0]["request_contact"]; api("ayesha", "POST", f"/inbox/{x.conv()}/ask-phone"); refused("", "ayesha", "POST", f"/inbox/{x.conv()}/ask-phone", code=429)

def t_stop():
    """Words and the button of Telegram that stop us."""
    quiet(); b = Bot(hook=True); p = P(b, "Stop"); p.say("Hi"); c = p.conv(); off = lambda: sql(f"SELECT offers||' '||(gone_at IS NOT NULL) FROM chat_app_people WHERE conversation_id={c}"); k = api("admin", "POST", "/r/contacts", {"name": "Stop " + U, "phone": "+92304" + str(random.randrange(10**6, 10**7))})["id"]; sql(f"UPDATE conversations SET contact_id={k} WHERE id={c}")
    p.say("/stop"); wait("no offers", lambda: off() == "false false"); assert sql(f"SELECT way||yes FROM consents WHERE contact_id={k} ORDER BY id DESC LIMIT 1") == "telegramfalse"; api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Your parcel is here"}); p.heard("parcel is here"); p.say("/start"); wait("offers again", lambda: off() == "true false")
    w = api("admin", "GET", f"/contacts/{k}/choices")["ways"] if api("admin", "GET", f"/contacts/{k}/choices", ok=False)[0] == 200 else None; assert w is None or any(x["key"] == "telegram" and x["on"] for x in w), w
    mock("block", token=b.token, user=p.u); wait("gone", lambda: off() == "true true"); c_, e = api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Hello?"}, ok=False); assert c_ == 409 and "stopped your bot" in e["error"]["message"], e; mock("block", token=b.token, user=p.u, on=False); wait("back", lambda: off() == "true false")
    mock("block", token=b.token, user=p.u, quiet=True); api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Hello?"}, ok=False); assert off() == "true true", "a refused message tells it too"

def t_ai():
    """The AI answers in Telegram, sees pictures of the channel, and hands over."""
    from ai import ai_ready, aim
    quiet(); ai_ready(); b = Bot(hook=True); api("admin", "POST", "/r/kb_sources", {"kind": "article", "title": U + " wax", "content": "# Care\nUse beeswax for oak tables twice in a year.", "folder": U}); g = api("admin", "POST", "/r/ai_agents", {"name": "Tara " + U, "enabled": True, "about": "Northwind sells furniture.", "wait_seconds": 1, "account_ids": [b.at], "folders": [U]})["id"]
    try:
        p = P(b, "Rabia"); p.say("How do I care for oak tables, with beeswax?"); p.heard("beeswax"); assert any(c["method"] == "sendChatAction" and c["in"]["action"] == "typing" for c in b.log()["calls"]); assert "Telegram" in json.dumps(aim("/_log")[-1]); c = p.conv(); assert msgs(c)[-1]["ai"]
        p.say("I want to talk to a person"); wait("the hand-over", lambda: sql(f"SELECT ai_state FROM conversations WHERE id={c}") == "handed", 15)
    finally: api("admin", "DELETE", f"/r/ai_agents/{g}")

def t_business():
    """Somebody connects the bot to their own Telegram account: customers write to the person, the team answers in the Inbox."""
    quiet(); b = Bot(hook=True); me = {"id": 4242, "first_name": "Owner"}; mock("raw", token=b.token, kind="business_connection", body={"id": "bc" + U, "user": me, "user_chat_id": 4242, "date": 1, "is_enabled": True}); wait("the link", lambda: b.row()["business"]); p = P(b, "Client"); p.say("To you, personally " + U, business="bc" + U); c = int(wait("the chat", lambda: sql(f"SELECT id FROM conversations WHERE account_id={b.at} AND peer_id='biz-{p.u['id']}'")))
    api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Good day"}); s = b.last(); assert s["in"]["business_connection_id"] == "bc" + U and s["in"]["chat_id"] == str(p.u["id"]), s; mock("say", token=b.token, user=p.u, business="bc" + U, **{"from": me}, message={"text": "Typed on my phone " + U}); wait("the own answer", lambda: sql(f"SELECT direction FROM messages WHERE conversation_id={c} AND body='Typed on my phone {U}'") == "out")
    sql(f"UPDATE conversations SET last_inbound_at=now()-interval '30 hours' WHERE id={c}"); assert api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Late"}, ok=False)[0] == 409; refused("", "ayesha", "POST", f"/inbox/{c}/ask-phone", code=409)
    sql(f"UPDATE conversations SET last_inbound_at=now() WHERE id={c}"); mock("raw", token=b.token, kind="business_connection", body={"id": "bc" + U, "user": me, "user_chat_id": 4242, "date": 1, "is_enabled": False}); time.sleep(.5); assert api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "x"}, ok=False)[0] == 409

def t_campaign():
    """Offers go to people who started the bot, known or not, and to nobody who stopped."""
    quiet(); b = Bot(hook=True); l = [P(b, x) for x in ("Ann", "Ben", "Cem", "Dan", "Eli")]
    for p in l: p.say("Hi"); p.conv()
    ks = [api("admin", "POST", "/r/contacts", {"name": f"{p.u['first_name']} Known {U}", "phone": "+92305" + str(random.randrange(10**6, 10**7)), "tags": ["tg" + U]})["id"] for p in l[:2]]; [sql(f"UPDATE conversations SET contact_id={k} WHERE id={p.conv()}") for p, k in zip(l, ks)]
    l[2].say("/stop"); wait("stopped", lambda: sql(f"SELECT offers FROM chat_app_people WHERE conversation_id={l[2].conv()}") == "f"); mock("block", token=b.token, user=l[3].u, quiet=True)
    d = {"channel": "telegram", "everyone": True, "content": {"bot_id": b.id}, "kind": "campaign", "past_limit": True}; r = api("admin", "POST", "/outreach-reach", {**d, "bot_id": b.id}); assert (r["reach"], r["unknown"]) == (4, 2), r
    c = {"name": U + " offer", "channel": "telegram", "everyone": True, "past_limit": True, "from_hour": 0, "to_hour": 24, "content": {"bot_id": b.id, "text": "Hello {{first_name | or there}}, look: https://shop.example.com/lamps", "button": "See all", "url": "https://shop.example.com/all?x=1"}}
    refused("content", "admin", "POST", "/r/outreach", c | {"content": {"text": "x" * 4001}}); refused("content", "admin", "POST", "/r/outreach", c | {"content": {"text": "x", "url": "javascript:alert(1)", "button": "x"}}); e = api("admin", "POST", "/r/outreach", c | {"content": {"text": "x", "button": "only"}})["id"]; refused("url", "admin", "POST", f"/outreach/{e}/act/start"); api("admin", "DELETE", f"/r/outreach/{e}")
    o = api("admin", "POST", "/r/outreach", c)["id"]; refused("to", "admin", "POST", f"/outreach/{o}/test", {"to": "@nobody_" + U}); t = api("admin", "POST", f"/outreach/{o}/test", {"to": "@" + l[0].u["username"]})["id"]; wait("the test", lambda: api("admin", "GET", f"/outreach-people/{t}")["status"] == "delivered", 30)
    mock("set", token=b.token, slow=1); api("admin", "POST", f"/outreach/{o}/act/start"); wait("a pause", lambda: sql(f"SELECT count(*) FROM outreach_people WHERE outreach_id={o} AND status='pending' AND error LIKE 'Telegram wants%'") != "0", 40); sql(f"UPDATE outreach_people SET next_at=now() WHERE outreach_id={o} AND status='pending'")
    wait("the end", lambda: api("admin", "GET", f"/r/outreach/{o}")["status"] == "finished", 60); s = api("admin", "GET", f"/r/outreach/{o}")["stats"]; assert (s["total"], s["delivered"], s["failed"]) == (4, 3, 1), s; a, e = l[0].heard("Hello Ann"), l[4].heard("Hello Eli"); assert not any("look:" in c["in"].get("text", "") and str(c["in"]["chat_id"]) == str(l[2].u["id"]) for c in b.sent())
    u = a["in"]["reply_markup"]["inline_keyboard"][0][0]["url"]; assert "/e/" in u and "/e/" in a["in"]["text"]
    import http.client; h = http.client.HTTPConnection("127.0.0.1", int(BASE.rsplit(":", 1)[1])); h.request("GET", u[u.index("/e/"):], headers={"User-Agent": "Mozilla/5.0 (iPhone)"}); r = h.getresponse(); assert r.status in (302, 303, 307) and r.getheader("Location").startswith("https://shop.example.com/all?x=1"), (r.status, r.getheader("Location"))
    l[4].say("How much is it?"); wait("the answer counts", lambda: api("admin", "GET", f"/r/outreach/{o}")["stats"]["replied"] == 1); l[0].say("/stop"); wait("the goodbye counts", lambda: api("admin", "GET", f"/r/outreach/{o}")["stats"]["stopped"] == 1); s = api("admin", "GET", f"/r/outreach/{o}")["stats"]; assert s["clicked"] == 1, s
    assert any("look:" in m["body"] for m in msgs(l[4].conv())), "the team sees what the answer is about"; r = api("admin", "GET", "/reports/telegram?range=today"); assert any(q["name"] == U + " offer" and q["sent"] == 3 and q["replied"] == 1 for q in r["rows"]) and r["subs"]["people"] >= 3, r["rows"]
    g = api("admin", "POST", "/r/segments", {"name": U + " tg", "match": "all", "rules": [{"field": "tag", "op": "has", "value": "tg" + U}]})["id"]; r = api("admin", "POST", "/outreach-reach", {"channel": "telegram", "segment_id": g, "past_limit": True, "bot_id": b.id}); assert r["reach"] == 1 and r["people"] == 2, r
    h = api("admin", "POST", "/r/outreach", c | {"name": U + " quiet", "quiet_days": 3, "content": {"text": "Second", "bot_id": b.id, "image": "https://shop.example.com/a.png", "button": "Go", "url": "https://shop.example.com/"}})["id"]; r = api("admin", "POST", "/outreach-reach", {**d, "bot_id": b.id, "quiet_days": 3}); assert r["reach"] == 0, r
    api("admin", "PATCH", f"/r/outreach/{h}", {"quiet_days": 0}); api("admin", "POST", f"/outreach/{h}/act/start"); s = l[4].heard("Second", 40); assert s["method"] == "sendPhoto" and s["in"]["photo"] == "https://shop.example.com/a.png" and "/e/" in s["in"]["reply_markup"]["inline_keyboard"][0][0]["url"], s

def t_auto():
    """An automation and a message series write in Telegram."""
    quiet(); b = Bot(hook=True); p = P(b, "Auto"); p.say("Hi"); c = p.conv(); k = api("admin", "POST", "/r/contacts", {"name": "Auto Person " + U, "phone": "+92306" + str(random.randrange(10**6, 10**7))})["id"]; sql(f"UPDATE conversations SET contact_id={k} WHERE id={c}"); q = api("admin", "POST", "/r/contacts", {"name": "No Chat " + U, "phone": "+92307" + str(random.randrange(10**6, 10**7))})["id"]
    a = api("admin", "POST", "/r/automations", {"name": U + " tg", "event": "deal.won", "enabled": True, "conditions": [{"field": "title", "op": "contains", "value": "vip" + U}], "actions": [{"type": "send_telegram", "text": "Welcome to the club, {{name}}", "subject": "My club", "url": "https://shop.example.com/club"}]})["id"]
    try:
        for x in (k, q): api("admin", "POST", "/r/deals", {"title": "vip" + U, "contact_id": x, "stage_id": int(sql("SELECT id FROM stages WHERE company_id=1 AND kind='won' ORDER BY id LIMIT 1"))})
        s = p.heard("Welcome to the club, Auto Person", 40); assert "reply_markup" in s["in"], s; assert s["in"]["reply_markup"]["inline_keyboard"][0][0]["url"] == "https://shop.example.com/club"; wait("the reason for the other", lambda: "no Telegram chat" in sql(f"SELECT coalesce(string_agg(r::text,''),'') FROM automation_runs r WHERE automation_id={a}"), 40)
    finally: api("admin", "DELETE", f"/r/automations/{a}")

class App(http.server.BaseHTTPRequestHandler):
    got, code = [], 200
    def log_message(me, *a): pass
    def do_POST(me): b = me.rfile.read(int(me.headers["Content-Length"])); App.got.append((me.headers["X-Switchyard-Signature"], b)); o = b'{"error":"this person left our app"}' if App.code != 200 else b"{}"; me.send_response(App.code); me.send_header("Content-Length", str(len(o))); me.end_headers(); me.wfile.write(o)
def t_own():
    """Any app connects over the API: messages in, signed answers out, files, buttons, status, and a clear word when the other side fails."""
    quiet(); sv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), App); threading.Thread(target=sv.serve_forever, daemon=True).start(); App.got, App.code = [], 200; url = f"http://127.0.0.1:{sv.server_port}/in"
    refused("send_url", "admin", "POST", "/r/own_channels", {"name": "x", "send_url": "ftp://a"}); i = api("admin", "POST", "/r/own_channels", {"name": U + " LINE", "send_url": url})["id"]; s = api("admin", "GET", f"/own-channels/{i}/setup"); assert s["secret"].startswith("whsec_") and s["url"].endswith(f"/v1/channels/{i}/messages")
    t = api("admin", "POST", f"/own-channels/{i}/test"); assert t["ok"] and json.loads(App.got[-1][1])["event"] == "test", t
    key = api("admin", "POST", "/api-keys", {"name": U, "scopes": ["messages"]}) if api("admin", "GET", "/r/api_keys?limit=1", ok=False)[0] != 200 else api("admin", "POST", "/r/api_keys", {"name": U, "scopes": ["messages"]}); key = key.get("key") or key.get("secret"); H = {"Authorization": "Bearer " + key}
    def put(ok=200, at=f"/v1/channels/{i}/messages", h=H, **k): c, b = http_("POST", at, k, h); assert c == ok, (c, b); return json.loads(b)
    ph = "+92308" + str(random.randrange(10**6, 10**7)); r = put(**{"from": "user-" + U}, name="Line Person", phone=ph, phone_checked=True, id="m1", text="Is it in stock?", language="en"); c = r["conversation_id"]; assert r["message_id"] and not r["again"]; assert put(**{"from": "user-" + U}, id="m1", text="Is it in stock?")["again"]; v = api("ayesha", "GET", f"/inbox/{c}"); assert len(v["messages"]) == 1 and v["conversation"]["channel"] == "own" and v["app"]["proved"] and v["app"]["app"] == U + " LINE", v["app"]; assert sql(f"SELECT phone_norm||source FROM contacts WHERE id=(SELECT contact_id FROM conversations WHERE id={c})") == ph[1:] + "own"
    api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Yes, it is"}); sig, b = App.got[-1]; d = json.loads(b); assert d["to"] == "user-" + U and d["text"] == "Yes, it is" and d["conversation_id"] == c and d["event"] == "message", d
    ts, v1 = (x.split("=")[1] for x in sig.split(",")); assert hmac.new(s["secret"].encode(), f"{ts}.".encode() + b, hashlib.sha256).hexdigest() == v1, sig
    assert put(at=f"/v1/channels/{i}/status", id=d["id"], status="read") == {"ok": True}; assert msgs(c)[-1]["status"] == "read"; put(404, at=f"/v1/channels/{i}/status", id="own-nothing", status="read"); put(400, at=f"/v1/channels/{i}/status", id=d["id"], status="eaten")
    put(400, **{"from": "a b"}, text="x"); put(400, **{"from": "x"}); put(400, **{"from": "x"}, text="x" * 4001); put(400, **{"from": "x"}, text="x", phone="12"); put(404, at="/v1/channels/999999/messages", **{"from": "x"}, text="x"); put(401, h={"Authorization": "Bearer nope"}, **{"from": "x"}, text="x"); put(400, **{"from": "x"}, file_url="http://127.0.0.1:9100/does-not-exist-" + U)
    r = put(**{"from": "user-" + U}, file_url="http://127.0.0.1:9100/open.png", text="Photo"); m = msgs(c)[-1]; assert m["kind"] == "image" and api("ayesha", "GET", f"/inbox/media/{m['id']}"), m; put(**{"from": "user-" + U}, text="From my colleague", from_team=True); assert msgs(c)[-1]["direction"] == "out"
    App.code = 500; c_, e = api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Lost"}, ok=False); assert c_ == 502 and "this person left our app" in e["error"]["message"], e; [api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Lost"}, ok=False) for _ in range(4)]; r = api("admin", "GET", f"/r/own_channels/{i}"); assert r["state"] == "error" and r["problem"], r; assert not api("admin", "POST", f"/own-channels/{i}/test")["ok"]; App.code = 200; assert api("admin", "POST", f"/own-channels/{i}/test")["ok"] and api("admin", "GET", f"/r/own_channels/{i}")["state"] == "on"
    api("admin", "PATCH", f"/r/own_channels/{i}", {"enabled": False}); put(409, **{"from": "x"}, text="x"); api("admin", "PATCH", f"/r/own_channels/{i}", {"enabled": True}); refused("", "admin", "DELETE", f"/r/own_channels/{i}", code=409); l = json.loads(http_("GET", "/v1/channels", None, H)[1])["channels"]; assert any(x["id"] == i and x["kind"] == "own" for x in l); sv.shutdown()

def t_rights():
    """Reports, who may set up, other companies, and a company that only has this module."""
    from kinds import gone, Co
    quiet(); b = Bot(hook=True); p = P(b, "Rep"); p.say("Hello"); c = p.conv(); api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Hello!"}); r = api("admin", "GET", "/reports/chat-apps?range=today"); assert r["totals"]["chats"] >= 1 and any(a["name"] == b.row()["name"] and a["chats"] == 1 and a["messages"] == 2 and a["missed"] == 0 for a in r["apps"]) and any(x["chats"] for x in r["people"]), r["apps"]
    for a in (("POST", "/r/telegram_bots", {"name": "x", "token": token()}), ("PATCH", f"/r/telegram_bots/{b.id}", {"name": "x"}), ("POST", f"/telegram-bots/{b.id}/check", None), ("GET", "/own-channels/1/setup", None)): assert api("ayesha", *a, ok=False)[0] == 403, a
    for a in (("GET", f"/r/telegram_bots/{b.id}", None), ("POST", f"/telegram-bots/{b.id}/check", None), ("GET", f"/inbox/{c}", None)): assert api("admin@bluebird.test", *a, ok=False)[0] in (403, 404), a
    e = f"only{U}@apps.test"; i = api("super", "POST", "/platform/companies", {"name": "Only Apps " + U, "slug": "apps" + U, "timezone": "Asia/Karachi", "country_code": "92", "max_users": 5, "max_channels": 2, "admin_name": "Only", "admin_email": e, "modules": ["chatapps"]}); Co.first(None, e, i["admin_password"]); i = i["id"]
    try:
        m = {x["key"] for x in api(e, "GET", "/me")["menu"]}; assert {"inbox", "telegram-bots", "own-channels", "rules", "saved", "r-chat-apps", "chat-links"} <= m and not m & {"wa-numbers", "queues", "deals", "web-chats", "outreach", "comments"}, m
        o = Bot(e, hook=True); q = P(o, "Solo"); q.say("Salam"); c = q.conv(); assert [x["id"] for x in api(e, "GET", "/inbox")["rows"]] == [c]; api(e, "POST", f"/inbox/{c}/messages", {"text": "Hello Solo"}); q.heard("Hello Solo"); assert api(e, "GET", "/reports/chat-apps?range=today")["totals"]["chats"] == 1
        k = sql(f"SELECT contact_id FROM conversations WHERE id={c}"); sql(f"UPDATE companies SET modules='{{crm}}' WHERE id={i}"); time.sleep(6); q.say("Nobody listens " + U); time.sleep(1); assert sql(f"SELECT count(*) FROM messages WHERE body='Nobody listens {U}'") == "0"
    finally: gone(i)

TESTS = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0; was = sql("SELECT coalesce(string_agg(id::text,','),'0') FROM chat_rules WHERE company_id=1 AND enabled"), sql("SELECT coalesce(string_agg(id::text,','),'0') FROM ai_agents WHERE company_id=1 AND enabled")
    for k in sys.argv[1:] or TESTS:
        t0 = time.time()
        try: TESTS[k](); print(f"ok   {k} ({time.time() - t0:.0f}s)", flush=True)
        except BaseException: bad += 1; print(f"FAIL {k}"); traceback.print_exc()
    ids = f"SELECT account_id FROM chat_apps WHERE company_id=1 AND name LIKE '{U}%' AND account_id IS NOT NULL"
    sql(f"DELETE FROM outreach WHERE company_id=1 AND name LIKE '{U}%'; DELETE FROM segments WHERE name LIKE '{U}%'; DELETE FROM contacts WHERE company_id=1 AND (name LIKE '%{U}' OR id IN (SELECT contact_id FROM conversations WHERE account_id IN ({ids}))); DELETE FROM meta_accounts WHERE id IN ({ids}); DELETE FROM kb_sources WHERE folder='{U}'; DELETE FROM api_keys WHERE name='{U}'; UPDATE chat_rules SET enabled=true WHERE id IN ({was[0]}); UPDATE ai_agents SET enabled=true WHERE id IN ({was[1]})"); sys.exit(bad)
