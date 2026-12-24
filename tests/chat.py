#!/usr/bin/env python3
"""Inbox tools and automatic answers against the stand-in Graph API. Demo rules and AI agents are switched off while this runs."""
import json, sys, time, uuid
from live import api, http_, sql, wait, tokens
from meta import acc, hook, mock, last, wa, conv
U = uuid.uuid4().hex[:8]; N = str(int(time.time() * 10))[-8:]; seq = [0]
A = {k: int(v[0]) for k, v in acc.items()}
def ext(): seq[0] += 1; return f"wamid.{U}{seq[0]}"
def write(p, text, name="Chat Test", **m):
    body = m or {"type": "text", "text": {"body": text}}
    assert hook("whatsapp", wa({"contacts": [{"wa_id": p, "profile": {"name": name}}], "messages": [{"from": p, "id": ext(), **body}]})) == 200; return conv(p)
def press(p, i, title): return write(p, "", type="interactive", interactive={"type": "button_reply", "button_reply": {"id": i, "title": title}})
def dm(ch, peer, **m): page = {"facebook": "3000001", "instagram": "4000001"}[ch]; assert hook(ch, {"object": {"facebook": "page"}.get(ch, ch), "entry": [{"id": page, "messaging": [{"sender": {"id": peer}, "recipient": {"id": page}, **m}]}]}) == 200; return conv(peer)
def msgs(c): return api("admin", "GET", f"/inbox/{c}")["messages"]
phones = [0]
def phone(): phones[0] += 1; return f"92{N}{phones[0]:02d}"
def rule(**r): return api("admin", "POST", "/r/chat_rules", {"name": f"{U} {uuid.uuid4().hex[:6]}", **r})["id"]
def upload(who, path, data, name, mime, cap=""):
    b = f'--xx\r\nContent-Disposition: form-data; name="caption"\r\n\r\n{cap}\r\n--xx\r\nContent-Disposition: form-data; name="file"; filename="{name}"\r\nContent-Type: {mime}\r\n\r\n'.encode() + data + b"\r\n--xx--\r\n"
    c, r = http_("POST", "/api" + path, b, {"Authorization": "Bearer " + tokens[who][0], "Content-Type": "multipart/form-data; boundary=xx"}); return c, json.loads(r or b"null")
PNG = bytes.fromhex("89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c6360606060000000050001a5f645400000000049454e44ae426082")

def t_tools():
    p = phone(); c = write(p, "Is the oak table in stock?")
    api("ayesha", "POST", f"/inbox/{c}/note", {"text": "Ask Bilal first"}); m = msgs(c); assert m[-1]["direction"] == "note" and len(m) == 2
    assert not any("Ask Bilal" in json.dumps(x) for x in mock("/_log")), "a note never leaves the house"
    assert api("ayesha", "GET", f"/inbox?q={p}")["rows"][0]["last_text"] == "Is the oak table in stock?"
    k = sql(f"SELECT contact_id FROM conversations WHERE id={c}"); assert "Ask Bilal" not in json.dumps(api("admin", "GET", f"/contacts/{k}/timeline"))
    l = api("admin", "POST", "/r/chat_labels", {"name": "Quote " + U, "color": "purple"})["id"]
    api("ayesha", "PATCH", f"/inbox/{c}", {"labels": [l, 999999]}); assert api("ayesha", "GET", f"/inbox/{c}")["conversation"]["labels"] == [l]
    assert [x["id"] for x in api("ayesha", "GET", f"/inbox?label={l}")["rows"]] == [c]
    api("ayesha", "PATCH", f"/inbox/{c}", {"snooze": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() + 3600))})
    assert not api("ayesha", "GET", f"/inbox?q={p}")["rows"] and api("ayesha", "GET", f"/inbox?q={p}&show=later")["rows"]
    write(p, "Hello?"); assert api("ayesha", "GET", f"/inbox?q={p}")["rows"], "a new message ends the pause"
    assert api("ayesha", "PATCH", f"/inbox/{c}", {"snooze": "2020-01-01T00:00:00Z"}, ok=False)[0] == 400
    s = api("ayesha", "POST", "/r/saved_replies", {"title": "Hours " + U, "shortcut": "/h" + U, "body": "We are open until 8."}); s = s["id"]
    assert sql(f"SELECT shortcut FROM saved_replies WHERE id={s}") == "h" + U
    api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "We are open until 8.", "saved_id": s}); assert sql(f"SELECT used FROM saved_replies WHERE id={s}") == "1"
    first = next(x for x in msgs(c) if x["direction"] == "in"); api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Yes, it is", "reply_to": first["id"]})
    assert last("1000001/messages")["body"]["context"]["message_id"].startswith("wamid.") and msgs(c)[-1]["quote"] == first["body"]
    api("ayesha", "POST", f"/inbox/{c}/react", {"message_id": first["id"], "emoji": "👍"}); assert last("1000001/messages")["body"]["reaction"]["emoji"] == "👍"
    api("ayesha", "POST", f"/inbox/{c}/typing", {}); assert last("1000001/messages")["body"]["typing_indicator"]
    api("admin", "DELETE", f"/r/chat_labels/{l}"); assert sql(f"SELECT labels FROM conversations WHERE id={c}") == "{}"
    assert api("ayesha", "GET", f"/inbox/{c}")["conversation"]["reply_until"]
    assert api("ayesha", "POST", "/r/chat_labels", {"name": "x", "color": "blue"}, ok=False)[0] == 403

def t_rich():
    p = phone(); c = write(p, "Colours?"); send = lambda **b: api("ayesha", "POST", f"/inbox/{c}/messages", b, ok=False)
    api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Which one?", "buttons": ["Oak", "Walnut"]}); assert len(last("1000001/messages")["body"]["interactive"]["action"]["buttons"]) == 2
    api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Which one?", "buttons": ["Oak", "Walnut", "Pine", "Ash"]}); assert last("1000001/messages")["body"]["interactive"]["type"] == "list"
    api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Look here", "link_text": "Open shop", "link_url": "https://shop.example"}); assert last("1000001/messages")["body"]["interactive"]["type"] == "cta_url"
    for b in ({"text": "x", "buttons": ["a" * 21]}, {"text": "x", "buttons": ["a", "A"]}, {"text": "", "buttons": ["a"]}, {"text": "x", "link_text": "y", "link_url": "javascript:alert(1)"}): assert send(**b)[0] == 400, b
    for ch, peer in (("facebook", "88" + N), ("instagram", "99" + N)):
        c = dm(ch, peer, message={"mid": ch + U, "text": "Hi there"}); api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Which one?", "buttons": ["Oak", "Walnut"]}); assert len(last("me/messages")["body"]["message"]["quick_replies"]) == 2
        code, r = upload("ayesha", f"/inbox/{c}/media", PNG, "oak.png", "image/png", "Oak"); assert code == 200, r
        l = [x["body"]["message"] for x in mock("/_log")[-2:]]; u = l[0]["attachment"]["payload"]["url"]; assert l[1]["text"] == "Oak"
        code, b = http_("GET", u[u.index("/m/"):]); assert (code, b) == (200, PNG), "Meta can fetch the file"
        assert msgs(c)[-1]["media"]["file"] in u
    assert upload("ayesha", f"/inbox/{c}/media", b"<html><script>1</script>", "x.png", "image/png")[0] == 400
    assert upload("ayesha", f"/inbox/{c}/media", b"MZ" + b"\0" * 50, "x.exe", "application/octet-stream")[0] == 400
    assert http_("GET", "/m/" + "0" * 64)[0] == 404

def t_keywords():
    code, f = upload("admin", "/files", PNG, "prices.png", "image/png"); assert code == 200
    lab = api("admin", "POST", "/r/chat_labels", {"name": "Price " + U, "color": "orange"})["id"]
    r = rule(kind="keyword", words=["price list", "قیمت"], answer="Hi {{name}}, here are our prices.", buttons=["Sofas", "Beds"], file_id=f["id"], tag="price" + U[:4], label_id=lab)
    p = phone(); c = write(p, "Send me the PRICE list, please", "Sana Malik"); m = msgs(c)
    assert m[-1]["body"] == "Hi Sana, here are our prices." and m[-1]["media"]["buttons"] == ["Sofas", "Beds"] and m[-1]["by"] is None, m
    a, b = [x["body"] for x in mock("/_log")[-2:]]; assert a["type"] == "image" and b["interactive"]["action"]["buttons"][0]["reply"]["id"] == f"rule:{r}:0"
    d = api("admin", "GET", f"/inbox/{c}")["conversation"]; assert d["labels"] == [lab] and "price" + U[:4] in sql(f"SELECT tags FROM contacts WHERE id={d['contact_id']}")
    n = len(msgs(write(phone(), "how much? unpriced"))); assert n == 1, "whole words only"
    assert len(msgs(write(phone(), "قیمت کیا ہے؟"))) == 2, "other scripts"
    press(p, f"rule:{r}:0", "Sofas"); assert len(msgs(c)) == 3, "a pressed button without its own words waits for the team"
    assert api("admin", "GET", f"/r/chat_rules/{r}")["runs_30d"] >= 2
    mock("/_fail", {"code": 131000, "times": 1}); q = write(phone(), "price list"); assert len(msgs(q)) == 1 and api("admin", "GET", f"/r/chat_rules/{r}")["last_error"]
    for bad in ({"kind": "keyword", "answer": "x"}, {"kind": "away", "answer": "x"}, {"kind": "welcome"}, {"kind": "welcome", "answer": "x", "link_url": "ftp://x", "link_text": "a"}): assert api("admin", "POST", "/r/chat_rules", {"name": U + "bad", **bad}, ok=False)[0] == 400, bad
    api("admin", "PATCH", f"/r/chat_rules/{r}", {"enabled": False}); assert len(msgs(write(phone(), "price list"))) == 1

def t_welcome_away():
    w = rule(kind="welcome", answer="Welcome, {{name}}!"); p = phone(); c = write(p, "Hello", "Omar F"); assert msgs(c)[-1]["body"] == "Welcome, Omar!"
    write(p, "And again"); assert len(msgs(c)) == 3, "only on the first message"
    closed = api("admin", "POST", "/r/schedules", {"name": "Never " + U, "timezone": "Asia/Karachi", "weekly": {}, "holidays": []})["id"]
    a = rule(kind="away", answer="We are closed.", schedule_id=closed); write(p, "Anyone?"); assert msgs(c)[-1]["body"] == "We are closed."
    write(p, "Still there?"); assert msgs(c)[-1]["body"] == "Still there?", "once in 12 hours"
    api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "I am here"}); sql(f"UPDATE conversations SET away_at=NULL WHERE id={c}"); api("admin", "PATCH", f"/inbox/{c}", {"assignee_id": int(sql("SELECT id FROM users WHERE email='ayesha@northwind.test'"))}); write(p, "Great"); assert msgs(c)[-1]["body"] == "Great", "not while a colleague writes"
    for x in (w, a): api("admin", "PATCH", f"/r/chat_rules/{x}", {"enabled": False})

def t_comments():
    r = rule(kind="comment", words=["price"], comment_answers=["Sent you a message, {{name}}."], answer="The lamp is 4500.", link_text="Order now", link_url="https://shop.example/lamp")
    def comment(who, i, text, post="3_1"): return hook("facebook", {"object": "page", "entry": [{"id": "3000001", "changes": [{"field": "feed", "value": {"item": "comment", "verb": "add", "comment_id": i, "post_id": post, "from": {"id": who, "name": "Hina Shah"}, "message": text}}]}]})
    w = "77" + N; comment(w, "3_" + U, "Price please"); c = conv(w); m = msgs(c)
    assert [x["kind"] for x in m] == ["comment", "comment", "private_reply"] and m[1]["body"] == "Sent you a message, Hina.", m
    b = last("me/messages")["body"]; assert b["recipient"]["comment_id"] == "3_" + U and b["message"]["attachment"]["payload"]["buttons"][0]["url"].endswith("/lamp")
    comment(w, "4_" + U, "price?"); assert len(msgs(c)) == 4, "once for each person and post"
    comment(w, "5_" + U, "price?", "3_2"); assert len(msgs(c)) == 7
    comment("78" + N, "6_" + U, "So nice"); assert len(msgs(conv("78" + N))) == 1
    api("admin", "PATCH", f"/r/chat_rules/{r}", {"enabled": False})

def t_setup():
    ay, ha = (int(sql(f"SELECT id FROM users WHERE email='{x}@northwind.test'")) for x in ("ayesha", "hamza"))
    base = {"assign_mode": "least", "assign_users": [ay, ha], "rating_on": True, "rating_text": "How did we do?", "rating_thanks": "Thanks!", "menu": {"starters": [{"q": "Where is my order?", "a": "Send us your order number."}], "items": [{"title": "Opening hours", "a": "10 to 8"}, {"title": "Our shop", "url": "https://shop.example"}]}}
    for ch in ("whatsapp", "facebook", "instagram"):
        api("admin", "PUT", f"/meta/accounts/{A[ch]}/chat", base)
    x = last("messenger_profile"); assert x["query"]["platform"] == "instagram" and x["body"]["ice_breakers"][0]["call_to_actions"][0]["payload"] == "start:0", x
    assert last("conversational_automation")["body"]["commands"][0]["command_name"] == "opening_hours" and "enable_welcome_message" not in last("conversational_automation")["body"]
    p = phone(); c = write(p, "I need help"); d = api("admin", "GET", f"/inbox/{c}")["conversation"]; assert d["assignee_id"] in (ay, ha), d
    c2 = write(phone(), "Me too"); d2 = api("admin", "GET", f"/inbox/{c2}")["conversation"]; assert d2["assignee_id"] in (ay, ha)
    write(p, "Where is my order?"); assert msgs(c)[-1]["body"] == "Send us your order number."
    write(p, "/opening_hours"); assert msgs(c)[-1]["body"] == "10 to 8"
    f = dm("facebook", "89" + N, postback={"mid": "pb" + U, "title": "Opening hours", "payload": "menu:0"}); assert msgs(f)[-1]["body"] == "10 to 8"
    api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Done"}); api("ayesha", "PATCH", f"/inbox/{c}", {"status": "closed"}); assert msgs(c)[-1]["body"] == "How did we do?"
    b = last("1000001/messages")["body"]["interactive"]["action"]["buttons"]; assert [x["reply"]["id"] for x in b] == ["rate:5", "rate:3", "rate:1"]
    press(p, "rate:5", "Very good"); assert sql(f"SELECT rating||status FROM conversations WHERE id={c}") == "5closed" and msgs(c)[-1]["body"] == "Thanks!"
    assert api("admin", "PUT", f"/meta/accounts/{A['whatsapp']}/chat", {**base, "assign_users": []}, ok=False)[0] == 400
    assert api("ayesha", "GET", f"/meta/accounts/{A['whatsapp']}/chat", ok=False)[0] == 403

if __name__ == "__main__":
    want = sys.argv[1:]; bad = 0
    on = sql("SELECT coalesce(string_agg(id::text,','),'0') FROM ai_agents WHERE company_id=1 AND enabled"); ru = sql("SELECT coalesce(string_agg(id::text,','),'0') FROM chat_rules WHERE company_id=1 AND enabled")
    keep = sql("SELECT json_agg(x) FROM (SELECT id,assign_mode,assign_users,rating_on,rating_text,rating_thanks,menu FROM meta_accounts WHERE company_id=1) x")
    try:
        for k, f in list(globals().items()):
            if not k.startswith("t_") or want and k[2:] not in want: continue
            sql("UPDATE ai_agents SET enabled=false WHERE company_id=1; UPDATE chat_rules SET enabled=false WHERE company_id=1; UPDATE meta_accounts SET assign_mode='none',rating_on=false,menu='{}' WHERE company_id=1")
            try: f(); print("PASS", k[2:])
            except Exception as e: bad += 1; import traceback; print("FAIL", k[2:], "".join(traceback.format_exc().splitlines(True)[-6:]))
    finally:
        sql(f"DELETE FROM chat_rules WHERE company_id=1 AND name LIKE '{U}%'")
        sql(f"UPDATE ai_agents SET enabled=true WHERE id IN ({on}); UPDATE chat_rules SET enabled=true WHERE id IN ({ru})")
        sql("UPDATE meta_accounts a SET assign_mode=x.assign_mode,assign_users=x.assign_users,rating_on=x.rating_on,rating_text=x.rating_text,rating_thanks=x.rating_thanks,menu=x.menu FROM json_to_recordset('" + keep.replace("'", "''") + "') x(id bigint,assign_mode text,assign_users int[],rating_on boolean,rating_text text,rating_thanks text,menu jsonb) WHERE x.id=a.id")
    sys.exit(bad > 0)
