#!/usr/bin/env python3
"""Meta module against the stand-in Graph API (tests/metamock.py must run on :9100)."""
import hashlib, hmac, json, sys, time, urllib.request, uuid
from live import api, http_, sql, wait
def mock(path, data=None): return json.loads(urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:9100" + path, json.dumps(data).encode() if data else None, {"Content-Type": "application/json"})).read())
def last(path): return next(x for x in reversed(mock("/_log")) if x["path"].endswith(path) and x["method"] != "GET")
acc = {r.split("|")[1]: r.split("|") for r in sql("SELECT id,channel,public_id FROM meta_accounts WHERE company_id=1 AND external_id IN ('1000001','3000001','4000001','5000001')").splitlines()}
def hook(ch, obj, sig=None):
    b = json.dumps(obj).encode()
    return http_("POST", "/hooks/meta/" + acc[ch][2], b, {"X-Hub-Signature-256": sig or "sha256=" + hmac.new(b"dev-app-secret", b, hashlib.sha256).hexdigest()})[0]
U = uuid.uuid4().hex[:8]; N = str(int(time.time()))[-7:]
def wa(value): return {"object": "whatsapp_business_account", "entry": [{"id": "2000001", "changes": [{"field": "messages", "value": {"messaging_product": "whatsapp", "metadata": {"phone_number_id": "1000001"}, **value}}]}]}
def conv(peer): return int(sql(f"SELECT id FROM conversations WHERE peer_id='{peer}' ORDER BY id DESC LIMIT 1") or 0)

def t_accounts():
    for c in acc: r = api("admin", "POST", f"/meta/accounts/{acc[c][0]}/check"); assert r["info"] and (c in ("ads", "instagram") or r["subscribed"]), r
    s = api("admin", "GET", f"/meta/accounts/{acc['whatsapp'][0]}/setup"); p = "/hooks/meta/" + acc["whatsapp"][2]
    assert s["callback_url"].endswith(p)
    assert http_("GET", f"{p}?hub.mode=subscribe&hub.challenge=12345&hub.verify_token={s['verify_token']}") == (200, b"12345")
    assert http_("GET", f"{p}?hub.mode=subscribe&hub.challenge=12345&hub.verify_token=wrong")[0] == 403
    assert hook("whatsapp", wa({}), "sha256=" + "0" * 64) == 401

def t_templates():
    global tid
    a = int(acc["whatsapp"][0])
    tid = api("admin", "POST", "/r/wa_templates", {"account_id": a, "name": "sale_" + U, "language": "en", "category": "MARKETING", "body": "Hi {{1}}, our sale in {{2}} starts today.", "footer": "Reply STOP to opt out", "buttons": [{"type": "QUICK_REPLY", "text": "Tell me more"}], "examples": ["Ali", "Lahore"]})["id"]
    assert api("admin", "POST", f"/meta/templates/{tid}/submit")["status"] == "PENDING"
    ext = sql(f"SELECT external_id FROM wa_templates WHERE id={tid}")
    c, e = api("admin", "POST", "/inbox/start", {"phone": "03001112233", "template_id": tid, "vars": ["A", "B"]}, ok=False); assert c == 400, e
    assert hook("whatsapp", {"object": "whatsapp_business_account", "entry": [{"id": "2000001", "changes": [{"field": "message_template_status_update", "value": {"event": "APPROVED", "message_template_id": int(ext), "reason": "NONE"}}]}]}) == 200
    assert sql(f"SELECT status FROM wa_templates WHERE id={tid}") == "APPROVED"
    api("admin", "POST", f"/meta/accounts/{a}/sync-templates")
    sql(f"UPDATE wa_templates SET status='APPROVED' WHERE id={tid}")
    x = api("admin", "POST", "/r/wa_templates", {"account_id": a, "name": "gone_" + U, "language": "en", "category": "UTILITY", "body": "Bye"})["id"]; api("admin", "POST", f"/meta/templates/{x}/submit"); api("admin", "DELETE", f"/meta/templates/{x}")
    assert last("message_templates")["method"] == "DELETE" and not sql(f"SELECT 1 FROM wa_templates WHERE id={x}")

def t_whatsapp():
    p = "92311" + N; m = {"contacts": [{"wa_id": p, "profile": {"name": "Wali Test"}}], "messages": [{"from": p, "id": "wamid.A" + U, "type": "text", "text": {"body": "Is the lamp in stock?"}, "referral": {"headline": "Lamps", "source_id": "7002"}}]}
    assert hook("whatsapp", wa(m)) == 200 and hook("whatsapp", wa(m)) == 200, "Meta repeats events"
    c = conv(p); d = api("bilal", "GET", f"/inbox/{c}"); assert len(d["messages"]) == 1 and d["conversation"]["contact_id"] and d["conversation"]["context"]["ad"]["headline"] == "Lamps", d
    api("bilal", "POST", f"/inbox/{c}/messages", {"text": "Yes, 12 pieces."}); assert last("1000001/messages")["body"]["text"]["body"] == "Yes, 12 pieces."
    ext = sql(f"SELECT external_id FROM messages WHERE conversation_id={c} AND direction='out'")
    for st in ("delivered", "read", "delivered"): hook("whatsapp", wa({"statuses": [{"id": ext, "status": st}]}))
    assert sql(f"SELECT status FROM messages WHERE external_id='{ext}'") == "read", "an old status must not go backwards"
    hook("whatsapp", wa({"messages": [{"from": p, "id": "wamid.B" + U, "type": "image", "image": {"id": "777001", "mime_type": "image/png", "caption": "this one"}}]}))
    mid = sql(f"SELECT id FROM messages WHERE external_id='wamid.B{U}'"); assert api("bilal", "GET", f"/inbox/media/{mid}")[:4] == b"\x89PNG"
    from live import tokens
    b = b'--xx\r\nContent-Disposition: form-data; name="caption"\r\n\r\nPrice list\r\n--xx\r\nContent-Disposition: form-data; name="file"; filename="p.pdf"\r\nContent-Type: application/pdf\r\n\r\n%PDF-1.4 x\r\n--xx--\r\n'
    code, r = http_("POST", f"/api/inbox/{c}/media", b, {"Authorization": "Bearer " + tokens["bilal"][0], "Content-Type": "multipart/form-data; boundary=xx"}); assert code == 200, r
    x = last("1000001/messages")["body"]; assert x["type"] == "document" and x["document"]["filename"] == "p.pdf", x
    sql(f"UPDATE conversations SET last_inbound_at=now()-interval '25 hours' WHERE id={c}")
    assert api("bilal", "POST", f"/inbox/{c}/messages", {"text": "late"}, ok=False)[0] == 409, "the 24 hour window"
    api("bilal", "POST", f"/inbox/{c}/messages", {"template_id": tid, "vars": ["Wali", "  Lahore\n city"]}); x = last("1000001/messages")["body"]["template"]["components"][0]["parameters"]; assert x[1]["text"] == "Lahore city", x

def t_facebook_instagram():
    for ch, obj, page, peer, name in (("facebook", "page", "3000001", "88" + N, "Nida Faisal"), ("instagram", "instagram", "4000001", "99" + N, "Saad R")):
        assert hook(ch, {"object": obj, "entry": [{"id": page, "messaging": [{"sender": {"id": peer}, "recipient": {"id": page}, "message": {"mid": ch + U, "text": "Hello"}}]}]}) == 200
        c = conv(peer); assert api("bilal", "GET", f"/inbox/{c}")["conversation"]["peer_name"] == name
        api("bilal", "POST", f"/inbox/{c}/messages", {"text": "Hi!"}); assert last("me/messages")["body"]["recipient"]["id"] == peer
        sql(f"UPDATE conversations SET last_inbound_at=now()-interval '2 days' WHERE id={c}"); api("bilal", "POST", f"/inbox/{c}/messages", {"text": "Later"}); assert last("me/messages")["body"]["tag"] == "HUMAN_AGENT"
    w = "97" + N; at = [{"type": "image", "payload": {"url": "https://x.example.com/1.jpg"}}, {"type": "image", "payload": {"url": "https://x.example.com/2.jpg"}}, {"type": "sticker", "payload": {"url": "https://x.example.com/s.png", "sticker_id": 1}}, {"type": "ig_post", "payload": {"url": "https://x.example.com/p", "title": "Oak table"}}]
    for _ in range(2): hook("instagram", {"object": "instagram", "entry": [{"id": "4000001", "messaging": [{"sender": {"id": w}, "recipient": {"id": "4000001"}, "message": {"mid": "many" + U, "attachments": at}}]}]})
    m = [(x["kind"], x["body"], x["media"].get("url")) for x in api("bilal", "GET", f"/inbox/{conv(w)}")["messages"] if x["direction"] == "in"]
    assert m == [("image", "", at[0]["payload"]["url"]), ("image", "", at[1]["payload"]["url"]), ("image", "", at[2]["payload"]["url"]), ("link", "Shared a post: Oak table", at[3]["payload"]["url"])], m
    hook("facebook", {"object": "page", "entry": [{"id": "3000001", "changes": [{"field": "feed", "value": {"item": "comment", "verb": "add", "comment_id": "3_" + U, "post_id": "3_1", "from": {"id": "77" + N, "name": "Comment Person"}, "message": "Price?"}}]}]})
    c = int(sql(f"SELECT id FROM conversations WHERE peer_id='77{N}' AND kind='comment'")); api("bilal", "POST", f"/inbox/{c}/messages", {"text": "4500"}); assert last("/comments")["path"] == f"3_{U}/comments"
    api("bilal", "POST", f"/inbox/{c}/messages", {"text": "Details here", "private": True}); assert last("me/messages")["body"]["recipient"]["comment_id"] == "3_" + U
    hook("instagram", {"object": "instagram", "entry": [{"id": "4000001", "changes": [{"field": "comments", "value": {"id": "5" + N, "text": "Nice", "from": {"id": "66" + N, "username": "ig.person"}, "media": {"id": "1"}}}]}]})
    c = int(sql(f"SELECT id FROM conversations WHERE peer_id='66{N}'")); api("bilal", "POST", f"/inbox/{c}/messages", {"text": "Thanks"}); assert last("/replies")["path"] == f"5{N}/replies"

def t_leads():
    sql("DELETE FROM ad_leads WHERE external_id='555001'; DELETE FROM contacts WHERE phone_norm='923007770001'")
    assert hook("facebook", {"object": "page", "entry": [{"id": "3000001", "changes": [{"field": "leadgen", "value": {"leadgen_id": 555001, "form_id": 66, "page_id": 3000001}}]}]}) == 200
    r = json.loads(sql("SELECT row_to_json(c) FROM contacts c WHERE phone_norm='923007770001'")); assert r["source"] == "leadads" and r["name"] == "Lead Person" and r["custom"]["sofa_size"] == "3 seats", r

def t_broadcast():
    a = int(acc["whatsapp"][0]); b = api("admin", "POST", "/r/wa_broadcasts", {"name": "Test " + U, "account_id": a, "template_id": tid, "variables": ["{{name}}", "{{city}}"]})["id"]
    assert api("admin", "POST", f"/meta/broadcasts/{b}/act/send", ok=False)[0] == 409, "no recipients yet"
    sql("DELETE FROM dnc WHERE phone='923008880003'"); api("admin", "POST", "/r/dnc", {"phone": "0300 8880003", "reason": "asked"})
    r = api("admin", "POST", f"/meta/broadcasts/{b}/recipients", {"phones": "0300 8880001\n+92 300 8880002, 03008880003;0300 888 0000"}); assert r["added"] == 3, "do-not-call numbers are left out"
    mock("/_fail", {"code": 130429, "times": 1}); api("admin", "POST", f"/meta/broadcasts/{b}/act/send")
    st = lambda: sql(f"SELECT status FROM wa_broadcasts WHERE id={b}")
    wait("the rate limit pause", lambda: st() == "scheduled", 10); sql(f"UPDATE wa_broadcasts SET send_at=now() WHERE id={b}"); wait("the broadcast to finish", lambda: st() == "finished", 15)
    assert sql(f"SELECT string_agg(status,',' ORDER BY phone) FROM wa_recipients WHERE broadcast_id={b}") == "failed,sent,sent"
    ext = sql(f"SELECT external_id FROM wa_recipients WHERE broadcast_id={b} AND phone='923008880001'"); hook("whatsapp", wa({"statuses": [{"id": ext, "status": "read"}]}))
    hook("whatsapp", wa({"messages": [{"from": "923008880002", "id": "wamid.C" + U, "type": "text", "text": {"body": "yes"}}]}))
    assert sql(f"SELECT string_agg(status,',' ORDER BY phone) FROM wa_recipients WHERE broadcast_id={b}") == "failed,read,replied"

def t_order_button():
    o = sql(f"INSERT INTO orders(company_id,store_id,external_id,number,customer_name,phone,amount,currency,status) VALUES(1,1,'wa{U}','W1','P','923008880002',10,'PKR','no_answer') RETURNING id").splitlines()[0]
    press = lambda who: hook("whatsapp", wa({"messages": [{"from": who, "id": "wamid." + uuid.uuid4().hex, "type": "button", "button": {"text": "Confirm", "payload": f"order:{o}:confirmed"}}]}))
    press("923008880001"); assert sql(f"SELECT status FROM orders WHERE id={o}") == "no_answer", "only the customer may decide"
    press("923008880002"); wait("the order", lambda: sql(f"SELECT status FROM orders WHERE id={o}") == "confirmed", 5)

def t_ads():
    a = acc["ads"][0]; assert api("admin", "POST", f"/ads/accounts/{a}/sync")["campaigns"] >= 4
    api("admin", "POST", f"/ads/accounts/{a}/campaigns", {"name": "New " + U, "objective": "OUTCOME_LEADS", "daily_budget": 1500}); x = last("campaigns")["body"]; assert x["daily_budget"] == 150000 and x["status"] == "PAUSED", x
    c = sql(f"SELECT id FROM ad_campaigns WHERE name='New {U}'"); api("admin", "PATCH", f"/ads/campaigns/{c}", {"status": "ACTIVE", "daily_budget": 2000}); assert sql(f"SELECT status||daily_budget::int FROM ad_campaigns WHERE id={c}") == "ACTIVE2000"
    assert api("bilal", "PATCH", f"/ads/campaigns/{c}", {"status": "PAUSED"}, ok=False)[0] == 403
    d = api("admin", "GET", f"/ads/campaigns/{sql('SELECT min(id) FROM ad_campaigns WHERE company_id=1')}"); assert len(d["days"]) >= 10 and d["adsets"] and d["ads"]
    assert len(api("admin", "GET", "/ads/summary")["days"]) == 30

if __name__ == "__main__":
    bad = 0; sql("UPDATE ai_agents SET enabled=false WHERE company_id=1; UPDATE chat_rules SET enabled=false WHERE company_id=1 AND kind='away'")
    for k, f in [(k, f) for k, f in list(globals().items()) if k.startswith("t_")]:
        try: f(); print("PASS", k[2:], flush=True)
        except Exception as e: bad += 1; print("FAIL", k[2:], type(e).__name__, str(e)[:500], flush=True)
    sql("UPDATE ai_agents SET enabled=true WHERE company_id=1; UPDATE chat_rules SET enabled=true WHERE company_id=1 AND kind='away'"); sys.exit(bad > 0)
