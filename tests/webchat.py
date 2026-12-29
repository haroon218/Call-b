#!/usr/bin/env python3
"""The chat window of a website, and SMS in the Inbox: who may write, what is kept, live answers, rules, AI, files, email of missed answers, signed-in customers, texts with numbered answers.
How the window looks and behaves in a browser is tested in call-f/tests/webchat.cjs. Usage: python3 tests/webchat.py [name ...]"""
import hashlib, hmac, http.client, json, random, sys, threading, time, traceback, uuid
from live import api, http_, sql, wait, PORT
from providers import refused
from chat import upload
import mail
from outreach import sms, sms_ready, texts, T, U as OU
U = uuid.uuid4().hex[:6]; HOST = "shop.example.com"; SITE = "https://" + HOST
UA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0 Safari/537.36"
def quiet(): sql("UPDATE chat_rules SET enabled=false WHERE company_id=1; UPDATE ai_agents SET enabled=false WHERE company_id=1")
def new(**k): r = api("admin", "POST", "/r/web_chats", {"name": f"{U} chat", "domains": [HOST], **k}); x = api("admin", "GET", f"/r/web_chats/{r['id']}"); return x
def put(x, **k): api("admin", "PATCH", f"/r/web_chats/{x['id']}", k)
def msgs(c, who="admin"): return api(who, "GET", f"/inbox/{c}")["messages"]
class V:
    """One browser."""
    def __init__(me, x, origin=SITE, ip=None, ua=UA): me.pub, me.origin, me.ua, me.t, me.ip, me.after, me.who = x["public_id"], origin, ua, "", ip or f"127.{random.randrange(1, 250)}.{random.randrange(250)}.{random.randrange(1, 250)}", 0, None
    def raw(me, act, body, kind="text/plain;charset=UTF-8", stream=False):
        h = http.client.HTTPConnection("127.0.0.1", PORT, source_address=(me.ip, 0), timeout=15); h.request("POST", f"/c/{me.pub}/{act}", body, {"Content-Type": kind, "User-Agent": me.ua, **({"Origin": me.origin} if me.origin else {})}); r = h.getresponse()
        if stream: return r
        b = r.read(); return r.status, json.loads(b) if b else {}
    def pack(me, k): return json.dumps({"t": me.t, "after": me.after, "u": SITE + k.pop("page", "/sofas?x=secret"), "ti": "Sofas", "l": "en-GB", "z": "Asia/Karachi", "w": 1200, "who": me.who, **k})
    def ask(me, act, ok=True, **k):
        c, b = me.raw(act, me.pack(k))
        if ok: assert c in (200, 204), (act, c, b)
        if isinstance(b, dict) and "t" in b: me.t = b["t"]
        if isinstance(b, dict) and b.get("messages"): me.after = max(me.after, b["messages"][-1]["id"])
        return b if ok else (c, b)
    def say(me, text, ok=True, id=None, **k): return me.ask("say", ok, text=text, id=id or uuid.uuid4().hex, **k)
    def conv(me): return int(sql(f"SELECT conversation_id FROM web_people WHERE id={me.t.split('-')[0]}"))
    def new(me): return me.ask("new")["messages"]
    def live(me, out):
        r = me.raw("live", me.pack({}), stream=True); assert r.status == 200 and r.getheader("Content-Type") == "text/event-stream", r.status
        def run():
            try:
                for l in r:
                    if l.startswith(b"data: "): out.append(json.loads(l[6:]))
            except Exception: pass
        threading.Thread(target=run, daemon=True).start(); return r

def t_door():
    quiet(); x = new(title="Ask us", accent="#123456"); assert len(x["public_id"]) == 20 and not x["secret_set"] and x["account_id"]
    for f, v in [("domains", ["not a site"]), ("accent", "red"), ("only_on", ["prices"]), ("ask_fields", ["age"]), ("ask_fields", []), ("link_url", "javascript:alert(1)"), ("title", "x" * 61), ("gap_side", 999), ("mail_minutes", 0)]: refused(f, "admin", "POST", "/r/web_chats", {"name": "bad", f: v})
    put(x, domains=["https://Shop.Example.com/path", "*.example.org"], not_on=["https://shop.example.com/admin?x=1"]); x = api("admin", "GET", f"/r/web_chats/{x['id']}"); assert x["domains"] == [HOST, "*.example.org"] and x["not_on"] == ["/admin"], x
    c, b = http_("GET", f"/c/{x['public_id']}.js"); b = b.decode(); assert c == 200 and "Ask us" in b and "#123456" in b and "__CONFIG__" not in b and "secret" not in b.split("var WORDS")[0]
    c, b = http_("GET", "/c/0000000000000000000a.js"); assert c == 200 and b.startswith(b"/*") and http_("GET", "/chat/0000000000000000000a")[0] == 404
    c, b = http_("GET", "/chat/" + x["public_id"]); assert c == 200 and b"page=1" in b and b"<title>Ask us" in b; assert b"preview.js" in http_("GET", "/c/preview")[1] and b"var C = null" in http_("GET", "/c/preview.js")[1]
    assert V(x).ask("hi") == {"open": True} and V(x, "https://a.example.org").ask("hi") == {"open": True} and V(x, "http://127.0.0.1:8080").ask("hi")["open"]
    for o in ("https://evil.test", "https://shop.example.com.evil.test", "", "null"): assert V(x, o).ask("hi", False)[0] == 403, o
    assert V(x, ua="Googlebot/2.1").ask("hi", False)[0] == 429 and V(x).raw("hi", "nonsense")[0] == 400 and V(x).ask("nothing", False)[0] == 404
    assert sql(f"SELECT count(*) FROM web_people WHERE chat_id={x['id']}") == "0", "who only looks is not kept"; assert api("admin", "GET", f"/r/web_chats/{x['id']}")["seen_at"]
    put(x, enabled=False); wait("the chat is off", lambda: V(x).ask("hi", False)[0] == 410); assert http_("GET", f"/c/{x['public_id']}.js")[1].startswith(b"/*"); api("admin", "DELETE", f"/r/web_chats/{x['id']}"); assert sql(f"SELECT count(*) FROM meta_accounts WHERE id={x['account_id']}") == "0"

def t_talk():
    quiet(); x = new(); v = V(x); i = uuid.uuid4().hex; r = v.say("  Is the oak table in stock?  ", id=i); assert r["messages"][0]["text"] == "Is the oak table in stock?" and r["messages"][0]["me"] and r["messages"][0]["cid"] == i, r
    v.say("again", id=i); c = v.conv(); assert len(msgs(c)) == 1, "the same message counts once"
    o = api("admin", "GET", f"/inbox/{c}"); k = o["conversation"]; z = o["visitor"]; assert k["channel"] == "web" and k["can_reply"] and not k["reply_until"] and z["page"] == HOST + "/sofas" and z["device"] == "computer" and z["browser"] == "Chrome" and not z["online"] and "secret" not in json.dumps(z), (k, z)
    assert [q["id"] for q in api("ayesha", "GET", "/inbox?channel=web&q=Visitor")["rows"]][0] == c
    out = []; s = v.live(out); wait("the line", lambda: out and out[0] == {"open": True}); wait("online", lambda: api("admin", "GET", f"/inbox/{c}")["visitor"]["online"])
    api("ayesha", "POST", f"/inbox/{c}/typing", {}); wait("typing", lambda: {"typing": True} in out, 3); t0 = time.time(); api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Yes, three pieces <b>left</b>."}); m = wait("the answer", lambda: next((q["messages"][0] for q in out if q.get("messages")), None), 3); assert m["text"].endswith("<b>left</b>.") and m["by"] == "Ayesha" and not m["me"] and time.time() - t0 < 2, m
    api("ayesha", "POST", f"/inbox/{c}/note", {"text": "He seems nice"}); time.sleep(.5); assert "nice" not in json.dumps(out) and "nice" not in json.dumps(v.ask("hi")); assert msgs(c)[1]["status"] == "sent"; v.ask("read", m=m["id"]); assert msgs(c)[1]["status"] == "read"
    v.ask("page", page="/tables/oak"); z = api("admin", "GET", f"/inbox/{c}")["visitor"]; assert z["page"].endswith("/tables/oak") and [p["page"] for p in z["pages"]] == [HOST + "/tables/oak", HOST + "/sofas"]
    s.close(); w = V(x); bad = v.t[:-2] + ("00" if v.t[-2:] != "00" else "11"); w.t = bad; assert "messages" not in w.ask("hi") and w.t == ""; w.t = v.t.replace(v.t.split("-")[0], str(int(v.t.split("-")[0]) - 1), 1); assert w.ask("new", False)[0] == 404
    y = new(name=U + " other"); w = V(y); w.t = v.t; assert "messages" not in w.ask("hi"), "a token of another chat"
    put(x, names="team"); wait("no names", lambda: "by" not in v.ask("hi")["messages"][1]); put(x, names="full"); wait("full names", lambda: " " in v.ask("hi")["messages"][1].get("by", ""))
    assert refused.__name__ and api("admin", "DELETE", f"/r/web_chats/{x['id']}", ok=False)[0] == 409
    assert v.say("x" * 4001, False)[0] == 400 and v.say("a", False, id="!!")[0] == 400 and V(x).say("buy now", False, company="Spam Ltd")[0] == 400
    assert [v.say("fast", False)[0] for _ in range(22)][-1] == 429; api("admin", "PUT", f"/inbox/{c}/block", {"on": True}); n = len(msgs(c)); time.sleep(.2); sql("SELECT 1"); assert len(msgs(c)) == n
    f = V(x, ip="127.9.9.9"); assert [V(x, ip="127.9.9.9").say("hello", False)[0] for _ in range(22)][-1] == 429

def t_known():
    quiet(); x = new(ask="must", ask_fields=["name", "email"]); v = V(x); c, r = v.say("Hi", False); assert c == 400 and r["error"]["field"] == "name"; c, r = v.say("Hi", False, name="Ali", email="nonsense"); assert c == 400 and r["error"]["field"] == "email"
    assert sql(f"SELECT count(*) FROM conversations WHERE account_id={x['account_id']}") == "0"
    e = f"ali{U}@shop.test"; v.say("Hi", name="Ali <b>", email=e.upper()); k = json.loads(sql(f"SELECT row_to_json(c) FROM conversations v JOIN contacts c ON c.id=v.contact_id WHERE v.id={v.conv()}")); assert k["email"] == e and k["source"] == "webchat", k
    # somebody types the address of a customer we have: the team gets a hint, the window gets nothing
    w = V(x); w.say("Hi", name="Somebody", email=e); o = api("admin", "GET", f"/inbox/{w.conv()}"); assert o["conversation"]["contact_id"] is None and o["conversation"]["context"]["maybe"] == k["id"] and o["visitor"]["email"] == e and not o["visitor"]["signed"], o["conversation"]
    a = V(x); put(x, ask="away"); wait("no questions", lambda: a.say("Later", False)[0] == 200); assert a.ask("me", phone="0300 55512" + str(random.randrange(10, 99)))["me"]["phone"].startswith("92300"); assert sql(f"SELECT contact_id IS NOT NULL FROM conversations WHERE id={a.conv()}") == "t"; assert a.ask("me", False, email="x")[0] == 400

def t_signed():
    quiet(); x = new(); key = api("admin", "POST", f"/web-chats/{x['id']}/secret", {})["secret"]; assert key not in sql(f"SELECT row_to_json(w) FROM web_chats w WHERE id={x['id']}") and api("admin", "GET", f"/r/web_chats/{x['id']}")["secret_set"]
    e = f"mona{U}@shop.test"; ph = "+9230177" + str(random.randrange(10000, 99999)); k = api("admin", "POST", "/r/contacts", {"name": "Mona Real", "email": e, "phone": ph})["id"]
    def who(user, mail="", phone="", key=key, **k): return {"user": user, "email": mail, "phone": phone, "signature": hmac.new(key.encode(), f"{user}\n{mail}\n{phone}".encode(), hashlib.sha256).hexdigest(), **k}
    v = V(x); v.who = who("c1" + U, e, ph, key="wrong"); assert v.say("Hi", False)[0] == 403; v.who = who("c1" + U, e, ph, name="Mona"); v.say("Hi from my laptop"); c = v.conv(); o = api("admin", "GET", f"/inbox/{c}"); assert o["conversation"]["contact_id"] == k and o["visitor"]["signed"], o["conversation"]
    w = V(x); w.who = v.who; r = w.ask("hi"); assert r["messages"][0]["text"] == "Hi from my laptop" and w.conv() == c, "the same customer on the phone"; w.say("And from my phone"); assert len(msgs(c)) == 2
    w.who = who("c2" + U, f"other{U}@shop.test"); assert "messages" not in w.ask("hi") and w.t == "", "somebody else signed in on this phone"; w.say("I am new"); assert w.conv() != c
    a = V(x); a.say("Before I sign in"); a.who = who("c3" + U, f"third{U}@shop.test", name="Third"); a.ask("hi"); assert api("admin", "GET", f"/inbox/{a.conv()}")["visitor"]["signed"] and sql(f"SELECT peer_name FROM conversations WHERE id={a.conv()}") == "Third"
    assert api("ayesha", "POST", f"/web-chats/{x['id']}/secret", {}, ok=False)[0] == 403 and api("admin@bluebird.test", "POST", f"/web-chats/{x['id']}/secret", {}, ok=False)[0] in (403, 404)

def t_rules():
    quiet(); x = new(); a = x["account_id"]; api("admin", "PUT", f"/meta/accounts/{a}/chat", {**api("admin", "GET", f"/meta/accounts/{a}/chat"), "menu": {"starters": [{"q": "Opening hours?", "a": "Every day from 12 to 9."}], "items": [{"title": "Our shop", "url": "https://shop.example.com/"}]}, "rating_on": True, "rating_text": "How did we do?", "rating_thanks": "Thanks!"})
    wait("the questions to start with", lambda: b"Opening hours?" in http_("GET", f"/c/{x['public_id']}.js")[1]); v = V(x); v.say("Opening hours?", p="start:0"); assert wait("the answer", lambda: [m for m in v.ask("hi")["messages"] if not m["me"]])[0]["text"] == "Every day from 12 to 9."
    n = api("admin", "POST", "/r/chat_rules", {"name": f"{U} size", "kind": "keyword", "words": ["size" + U], "answer": "Small or large?", "buttons": ["Small", "Large"], "account_ids": [a]})["id"]; v.say("Which size" + U); m = wait("the buttons", lambda: next((m for m in v.ask("hi")["messages"] if m.get("buttons")), None)); assert [b["t"] for b in m["buttons"]] == ["Small", "Large"], m
    v.say("Small", p=m["buttons"][0]["p"]); v.say("Hack", p="rate:5"); k = sql(f"SELECT string_agg(kind||':'||coalesce(media->>'payload',''),' ' ORDER BY id) FROM messages WHERE conversation_id={v.conv()} AND direction='in'"); assert k.endswith(f"button:{m['buttons'][0]['p']} text:"), k
    api("admin", "DELETE", f"/r/chat_rules/{n}"); c = v.conv(); api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Small it is"}); api("admin", "PATCH", f"/inbox/{c}", {"status": "closed"}); m = wait("the question about our help", lambda: next((m for m in v.ask("hi")["messages"] if m["text"] == "How did we do?"), None)); v.say(m["buttons"][-1]["t"], p=m["buttons"][-1]["p"]); wait("the rating", lambda: sql(f"SELECT rating IS NOT NULL FROM conversations WHERE id={c}") == "t")
    v.ask("rate", rating=2, text="Slow"); assert sql(f"SELECT rating||(context->>'rated') FROM conversations WHERE id={c}") == "2Slow" and v.ask("rate", False, rating=9)[0] == 400; v.say("One more"); assert sql(f"SELECT status FROM conversations WHERE id={c}") == "open"; v.ask("end"); assert sql(f"SELECT status FROM conversations WHERE id={c}") == "closed"
    api("admin", "PUT", f"/inbox/{c}/block", {"on": True}); v.say("Blocked words"); assert "Blocked words" not in json.dumps(msgs(c))

PNG = bytes.fromhex("89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c6360f8cfc0f01f0005000201e2219d5b0000000049454e44ae426082")
def t_files():
    quiet(); x = new(); v = V(x)
    def send(data, name, mime, ok=True):
        b = b'--xx\r\nContent-Disposition: form-data; name="in"\r\n\r\n' + v.pack({"id": uuid.uuid4().hex}).encode() + f'\r\n--xx\r\nContent-Disposition: form-data; name="file"; filename="{name}"\r\nContent-Type: {mime}\r\n\r\n'.encode() + data + b"\r\n--xx--\r\n"; c, r = v.raw("file", b, "multipart/form-data; boundary=xx")
        if c == 200: v.t = r["t"]
        return c, r
    c, r = send(PNG, "door.png", "image/png"); assert c == 200 and r["messages"][-1]["file"]["mime"] == "image/png", r; m = msgs(v.conv())[-1]; assert m["kind"] == "image"; from live import tokens
    c, b = http_("GET", f"/api/inbox/media/{m['id']}", None, {"Authorization": "Bearer " + tokens["admin"][0]}); assert c == 200 and b == PNG; assert api("admin@bluebird.test", "GET", f"/inbox/media/{m['id']}", ok=False)[0] in (403, 404)
    assert send(b"<script>alert(1)</script>", "x.html", "text/html")[0] == 400 and send(b"MZ" + b"0" * 90, "x.png", "image/png")[0] == 400
    api("ayesha", "GET", "/me"); c, r = upload("ayesha", f"/inbox/{v.conv()}/media", PNG, "table.png", "image/png", "Our table"); assert c == 200, r; m = v.ask("hi")["messages"][-1]; assert m["file"]["name"] == "table.png" and m["text"] == "Our table" and http_("GET", m["file"]["url"].replace("http://127.0.0.1:8080", "").replace("http://localhost:8080", ""))[1] == PNG, m
    put(x, files=False); wait("no files", lambda: send(PNG, "a.png", "image/png")[0] == 400)

def t_ai():
    from ai import ai_ready
    quiet(); ai_ready(); x = new(); a = api("admin", "POST", "/r/kb_sources", {"kind": "article", "title": U + " wax", "content": "# Care\nUse beeswax for oak tables twice in a year.", "folder": U}); g = api("admin", "POST", "/r/ai_agents", {"name": "Nora " + U, "enabled": True, "about": "Northwind sells furniture.", "wait_seconds": 1, "account_ids": [x["account_id"]], "folders": [U]})["id"]
    try:
        v = V(x); out = []; v.say("How do I care for oak tables, with beeswax?", page="/tables/oak"); s = v.live(out); m = wait("the answer of the AI", lambda: next((m for q in out for m in q.get("messages", []) if m.get("ai")), None), 15); assert "beeswax" in m["text"] and m["by"] == "Nora " + U, m; assert {"typing": True} in out; assert msgs(v.conv())[-1]["ai"]
        from ai import aim
        log = json.dumps(aim("/_log")[-1]); assert "/tables/oak" in log and "chat window on the company" in log, log[-3000:]
        k = api("admin", "POST", "/r/contacts", {"name": "Order Person", "phone": "+9230188" + str(random.randrange(10000, 99999))}); v.say("I want to talk to a person"); wait("the hand-over", lambda: sql(f"SELECT ai_state FROM conversations WHERE id={v.conv()}") == "handed", 15); s.close()
        assert api("admin", "GET", "/r/chat_accounts?limit=100") and any(r["id"] == x["account_id"] and r["channel"] == "web" for r in api("admin", "GET", "/r/chat_accounts?limit=100")["rows"]) and not any(r["channel"] in ("web", "sms") for r in api("admin", "GET", "/r/meta_accounts?limit=100")["rows"])
    finally: api("admin", "DELETE", f"/r/ai_agents/{g}")

def t_mail():
    quiet(); mail.clean(); mail.own(); x = new(title="Northwind", mail_minutes=1); v = V(x); e = f"late{U}@shop.test"; v.say("Do you ship to Quetta?", name="Late Person", email=e); c = v.conv(); api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Yes, in four days."})
    n = lambda: len([m for m in mail.box() if e in m["to"]]); back = lambda: sql(f"UPDATE web_people SET last_at=now()-interval '10 minutes' WHERE conversation_id={c}; UPDATE messages SET created_at=created_at-interval '10 minutes' WHERE conversation_id={c}")
    out = []; s = v.live(out); wait("the line", lambda: out); back(); time.sleep(17); assert n() == 0, "who is on the page gets no email"; s.close(); time.sleep(1); back(); m = mail.got(e, "answer", 40); assert "four days" in m["text"] and "/chat/" in m["text"], m["text"]
    link = m["text"].split("#c=")[1].split()[0]; w = V(x, "http://127.0.0.1:8080"); r = w.ask("hi", c=link); assert r["messages"][-1]["text"] == "Yes, in four days." and w.conv() == c; p, t, h = link.split("-"); assert "messages" not in V(x, "http://127.0.0.1:8080").ask("hi", c=f"{p}-{int(t) + 9}-{h}")
    time.sleep(16); assert n() == 1, "one email for one answer"; w.ask("read", m=r["messages"][-1]["id"]); w.say("Great"); api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Shall I order it?"}); sql(f"UPDATE web_people SET mails=5,mailed_on=current_date WHERE conversation_id={c}"); back(); time.sleep(16); assert n() == 1, "five in a day are enough"; mail.clean()

def t_invites():
    quiet(); x = new(); y = new(name=U + " second"); refused("pages", "admin", "POST", "/r/web_invites", {"name": "x", "text": "y", "pages": ["prices"]}); i = api("admin", "POST", "/r/web_invites", {"name": U + " offer", "text": "Need help " + U + "?", "buttons": ["Yes please"], "pages": ["https://shop.example.com/sofas?a=1", "/shop/*"], "chat_ids": [x["id"]], "seconds": 0})["id"]
    wait("the invitation", lambda: ("Need help " + U).encode() in http_("GET", f"/c/{x['public_id']}.js")[1]); assert ("Need help " + U).encode() not in http_("GET", f"/c/{y['public_id']}.js")[1]; assert api("admin", "GET", f"/r/web_invites/{i}")["pages"] == ["/sofas", "/shop/*"]
    v = V(x); v.ask("invite", inv=i, k="shown"); v.ask("invite", inv=i, k="opened"); v.ask("invite", inv=99999999, k="shown"); v.say("Yes please", inv=i); r = api("admin", "GET", f"/r/web_invites/{i}"); assert (r["shown"], r["opened"], r["answered"]) == (1, 1, 1), r; assert api("admin", "GET", f"/inbox/{v.conv()}")["visitor"]["invite"] == U + " offer"
    api("ayesha", "POST", f"/inbox/{v.conv()}/messages", {"text": "Of course"}); r = api("admin", "GET", "/reports/website-chat?range=today"); assert r["totals"]["chats"] >= 1 and r["totals"]["by_people"] >= 1 and any(q["name"] == U + " offer" and q["answered"] == 1 for q in r["invites"]) and any(q["name"] == HOST + "/sofas" for q in r["pages"]) and len(r["hours"]) == 24, r["totals"]
    api("admin", "DELETE", f"/r/web_invites/{i}"); assert api("ayesha", "GET", "/reports/website-chat", ok=False)[0] == 403

def t_events():
    quiet(); x = new(); wh = api("admin", "POST", "/r/webhooks", {"name": U + " wh", "url": "http://127.0.0.1:9602/x", "events": ["message.received", "message.sent", "conversation.closed", "conversation.rated"]})["id"]; v = V(x); v.say("Event " + U, name="Ev", email=f"ev{U}@shop.test"); c = v.conv(); api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "ok"}); v.ask("rate", rating=5); v.ask("end")
    wait("the events", lambda: sql(f"SELECT string_agg(event,' ' ORDER BY event) FROM webhook_deliveries WHERE webhook_id={wh} AND payload->>'conversation_id'='{c}'") == "conversation.closed conversation.rated message.received message.sent", 15); assert sql(f"SELECT payload->>'channel' FROM webhook_deliveries WHERE webhook_id={wh} AND event='message.received'") == "web"; api("admin", "DELETE", f"/r/webhooks/{wh}")

def t_sms():
    quiet(); sms_ready(); sms("/_reset"); p = "92303" + str(random.randrange(1000000, 9999999)); k = api("admin", "POST", "/r/contacts", {"name": "Text Person", "phone": "+" + p})["id"]; api("admin", "POST", "/sms", {"contact_id": k, "text": "Your table arrives tomorrow."}); x = wait("the text", lambda: (texts(p) or [None])[0]); hook = x["hook"]
    say = lambda t: sms("/_in", {"hook": hook, "from": "+" + p, "text": t}); say("Can you come at 5?"); c = int(wait("the conversation", lambda: sql(f"SELECT v.id FROM conversations v JOIN meta_accounts a ON a.id=v.account_id AND a.channel='sms' WHERE v.peer_id='{p}'"))); m = wait("both texts", lambda: (q := msgs(c)) and len(q) == 2 and q); assert [q["body"] for q in m] == ["Your table arrives tomorrow.", "Can you come at 5?"], m
    o = api("ayesha", "GET", f"/inbox/{c}")["conversation"]; assert o["channel"] == "sms" and o["contact_id"] == k and o["can_reply"] and not o["reply_until"], o; r = api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Yes, 5 is fine."}); y = wait("our answer", lambda: next((t for t in texts(p) if "5 is fine" in t["text"]), None)); assert y["from"] == x["from"]; sms("/_report", {"id": y["id"], "state": "delivered"}); wait("it arrived", lambda: msgs(c)[-1]["status"] == "delivered")
    a = int(sql(f"SELECT account_id FROM conversations WHERE id={c}")); n = api("admin", "POST", "/r/chat_rules", {"name": f"{U} sms", "kind": "keyword", "words": ["colour" + U], "answer": "Which one?", "buttons": ["Red", "Blue"], "account_ids": [a]})["id"]; say("colour" + U); z = wait("numbers instead of buttons", lambda: next((t for t in texts(p) if "Which one?" in t["text"]), None)); assert z["text"] == "Which one?\n1 Red\n2 Blue", z
    say("2"); wait("the answer is Blue", lambda: msgs(c)[-1]["body"] == "Blue" and msgs(c)[-1]["kind"] == "button"); api("admin", "DELETE", f"/r/chat_rules/{n}")
    say("STOP"); wait("stopped", lambda: sql(f"SELECT sms_off_at IS NOT NULL FROM contacts WHERE id={k}") == "t"); assert "STOP" in json.dumps(msgs(c)[-3:]); assert api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "x"}, ok=False)[0] == 409; say("START"); wait("back", lambda: sql(f"SELECT sms_off_at IS NULL FROM contacts WHERE id={k}") == "t")
    assert api("admin", "GET", "/inbox-sms")["on"]; api("admin", "PUT", "/inbox-sms", {"on": False}); n = len(msgs(c)); say("Not in the Inbox"); time.sleep(1.5); assert len(msgs(c)) == n and sql(f"SELECT count(*) FROM sms WHERE contact_id={k} AND text='Not in the Inbox'") == "1"; api("admin", "PUT", "/inbox-sms", {"on": True})

def t_rights():
    x = new(); b = lambda *q: api("admin@bluebird.test", *q, ok=False)[0]; assert b("GET", f"/r/web_chats/{x['id']}") in (403, 404) and b("PATCH", f"/r/web_chats/{x['id']}", {"name": "x"}) in (403, 404) and b("POST", "/r/web_chats", {"name": "x"}) == 403
    assert api("ayesha", "PATCH", f"/r/web_chats/{x['id']}", {"name": "x"}, ok=False)[0] == 403 and api("ayesha", "GET", f"/r/web_chats/{x['id']}")["name"]; assert api("ayesha", "PUT", "/inbox-sms", {"on": False}, ok=False)[0] == 403

def t_alone():
    """A company that has only this module."""
    from kinds import gone, Co
    s = f"chat{U}"; who = f"admin@{s}.test"; r = api("super", "POST", "/platform/companies", {"name": f"Chat only {U}", "slug": s, "timezone": "Asia/Karachi", "country_code": "92", "max_users": 5, "max_channels": 2, "modules": ["webchat"], "admin_name": "Owner", "admin_email": who}); i = r["id"]; Co.first(None, who, r["admin_password"])
    try:
        x = api(who, "POST", "/r/web_chats", {"name": "Site", "domains": [HOST]}); x = api(who, "GET", f"/r/web_chats/{x['id']}"); v = V(x); v.say("Hello there"); r = api(who, "GET", "/inbox")["rows"]; assert len(r) == 1 and r[0]["channel"] == "web"; api(who, "POST", f"/inbox/{r[0]['id']}/messages", {"text": "Hello!"}); assert v.ask("hi")["messages"][-1]["text"] == "Hello!"
        m = {q["key"] for q in api(who, "GET", "/me")["menu"]}; assert {"inbox", "rules", "saved", "web-chats", "web-invites"} <= m and not m & {"wa-numbers", "queues", "deals", "comments"}, m; assert api(who, "GET", "/r/meta_accounts", ok=False)[0] == 403 and api(who, "GET", "/meta/accounts/1/setup", ok=False)[0] == 403
    finally: gone(i)

TESTS = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0; was = sql("SELECT coalesce(string_agg(id::text,','),'0') FROM chat_rules WHERE company_id=1 AND enabled"), sql("SELECT coalesce(string_agg(id::text,','),'0') FROM ai_agents WHERE company_id=1 AND enabled")
    for k in sys.argv[1:] or TESTS:
        t0 = time.time()
        try: TESTS[k](); print(f"ok   {k} ({time.time() - t0:.0f}s)", flush=True)
        except BaseException: bad += 1; print(f"FAIL {k}"); traceback.print_exc()
    ids = f"SELECT account_id FROM web_chats WHERE name LIKE '{U}%'"
    sql(f"DELETE FROM contacts WHERE id IN (SELECT contact_id FROM conversations WHERE account_id IN ({ids})); DELETE FROM meta_accounts WHERE id IN ({ids}); DELETE FROM kb_sources WHERE folder='{U}'; DELETE FROM sms_services WHERE name LIKE '{OU}%'; UPDATE chat_rules SET enabled=true WHERE id IN ({was[0]}); UPDATE ai_agents SET enabled=true WHERE id IN ({was[1]})"); sys.exit(bad)
