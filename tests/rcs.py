#!/usr/bin/env python3
"""RCS: the sender and its key, a text as a card, phones without RCS, phones that are off, "read", buttons pressed, pictures, STOP, campaigns, the Inbox, another service, the API, reports, rights.
Needs tests/appmock.py :9860 and smsmock :9700. Not beside outreach.py or consent.py. Usage: python3 tests/rcs.py [name ...]"""
import base64, json, subprocess, sys, time, traceback, urllib.request, uuid
from live import BASE, api, http_, sql, wait, tokens
from outreach import group, go, num, person, rec, sms_ready, st, stats, texts
from providers import refused
from webchat import quiet
U = uuid.uuid4().hex[:6]; MOCK = "http://127.0.0.1:9860"; T = "r" + U
PNG = bytes.fromhex("89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c6360000002000001e221bc330000000049454e44ae426082")
def mock(path, **k): return json.loads(urllib.request.urlopen(urllib.request.Request(f"{MOCK}/_{path}", json.dumps(k).encode()), timeout=50).read())
def look(path): return json.loads(urllib.request.urlopen(f"{MOCK}/_{path}").read())
def key():
    k = subprocess.run(["openssl", "genpkey", "-algorithm", "RSA", "-pkeyopt", "rsa_keygen_bits:2048"], capture_output=True, check=True).stdout; pub = subprocess.run(["openssl", "pkey", "-pubout"], input=k, capture_output=True, check=True).stdout
    mail = f"rcs-{uuid.uuid4().hex[:8]}@northwind.iam.gserviceaccount.com"; mock("key", email=mail, pem=pub.decode()); return json.dumps({"type": "service_account", "project_id": "northwind", "private_key_id": "k1", "private_key": k.decode(), "client_email": mail})
def sender(**k):
    sql("UPDATE rcs_senders SET enabled=false WHERE company_id=1"); i = api("admin", "POST", "/r/rcs_senders", {"name": f"{U} RCS", "agent": f"northwind_{uuid.uuid4().hex[:6]}_agent", "credentials": key(), **k})["id"]; return i, api("admin", "GET", f"/rcs-senders/{i}/setup")
def came(phone, app="rcs"): return [x for x in look(f"sent?app={app}&to={phone}")]
def one(phone, secs=20): return wait("the RCS message", lambda: (came(phone) or [None])[-1], secs)
def row(n): return json.loads(sql(f"SELECT row_to_json(s) FROM sms s WHERE id={n}"))
def say(setup, phone, **k): r = mock("rcs", hook=setup["url"], token=setup["client_token"], **{"from": phone}, **k); assert r["code"] == 200, r; return r
def off(): sql("UPDATE rcs_senders SET enabled=false WHERE company_id=1")
KEY = {}
def send(phone, text, **k):
    if not KEY: KEY["Authorization"] = "Bearer " + api("admin", "POST", "/r/api_keys", {"name": "RCS " + U, "scopes": ["outreach"]})["key"]
    c, b = http_("POST", "/v1/sms", {"to": phone, "text": text, **k}, KEY); return c, json.loads(b)
def conv(phone): return int(wait("the chat", lambda: sql(f"SELECT id FROM conversations WHERE peer_id='{phone}' AND company_id=1 ORDER BY id DESC LIMIT 1")))

def t_connect():
    """The key file is read, the agent is tried with one phone, and the address answers Google's question."""
    for bad, w in ((("credentials", "hello"), "credentials"), (("credentials", '{"type":"service_account","client_email":"a@b.c","private_key":"x"}'), "credentials"), (("agent", "a b"), "agent")): refused(w, "admin", "POST", "/r/rcs_senders", {"name": "x", "agent": "a_agent", "credentials": key(), bad[0]: bad[1]})
    refused("credentials", "admin", "POST", "/r/rcs_senders", {"name": "x", "agent": "a_agent"}); i, w = sender(agent="brands/x/agents/north_1_agent@rbm.goog"); r = api("admin", "GET", f"/r/rcs_senders/{i}"); assert r["agent"] == "north_1_agent" and r["ready"] and "PRIVATE" not in json.dumps(r) and w["client_token"] not in json.dumps(r), r
    p = num("12"); a = api("admin", "POST", f"/rcs-senders/{i}/test", {"phone": "+" + p}); assert a["can"] and one(p)["body"]["richCard"]["standaloneCard"]["cardContent"]["title"] == "It works", a; assert not api("admin", "POST", f"/rcs-senders/{i}/test", {"phone": "+" + num("17")})["can"]; refused("phone", "admin", "POST", f"/rcs-senders/{i}/test", {"phone": "12"})
    x = mock("rcs", hook=w["url"], token=w["client_token"], secret="s3cret"); assert x["code"] == 200 and json.loads(x["said"]) == {"secret": "s3cret"}, x; assert mock("rcs", hook=w["url"], token="wrong", secret="x")["code"] == 401 and mock("rcs", hook=w["url"], token="wrong", **{"from": p}, text="forged " + U)["code"] == 401; assert mock("rcs", hook=w["url"][:-3] + "abc", token=w["client_token"], secret="x")["code"] == 404; assert sql(f"SELECT count(*) FROM sms WHERE text='forged {U}'") == "0"
    api("admin", "PATCH", f"/r/rcs_senders/{i}", {"credentials": key().replace("rcs-", "gone-")}); c, e = api("admin", "POST", f"/rcs-senders/{i}/test", {"phone": "+" + p}, ok=False); assert c == 409 and "does not accept the key" in e["error"]["message"], e; assert "does not accept" in api("admin", "GET", f"/r/rcs_senders/{i}")["last_error"]
    refused("", "ayesha", "POST", "/r/rcs_senders", {"name": "x"}, code=403); refused("", "ayesha", "POST", f"/rcs-senders/{i}/test", {"phone": "+" + p}, code=403); assert api("admin@bluebird.test", "GET", f"/rcs-senders/{i}/setup", ok=False)[0] in (403, 404); assert "PRIVATE KEY" not in sql("SELECT coalesce(string_agg(detail::text,''),'') FROM audit_logs WHERE entity='rcs_senders'"); assert "/rcs-senders" in json.dumps(api("admin", "GET", "/me"))

def t_text():
    """Everywhere a text is sent: as RCS where the phone shows it, and as SMS where not, or when it is off."""
    sms_ready(); i, w = sender(); p, q = num("12"), num("17"); asked = look("state")["asked"]
    c, a = send(p, "Your table is ready."); assert c == 200, a; m = one(p); assert m["body"] == {"text": "Your table is ready."} and m["traffic"] == "TRANSACTION" and m["ttl"] == "600s" and m["agent"].endswith("_agent"), m; r = wait("sent", lambda: (lambda r: r if r["status"] == "sent" else None)(row(a["id"]))); assert r["way"] == "rcs" and not texts(p)
    say(w, p, eventType="DELIVERED", messageId=m["id"]); assert row(a["id"])["status"] == "delivered"; say(w, p, eventType="READ", messageId=m["id"]); assert row(a["id"])["read_at"]
    c, b = http_("GET", f"/v1/sms/{a['id']}", None, KEY); b = json.loads(b)["text"]; assert b["way"] == "rcs" and b["read_at"], b
    c, a = send(q, "Hello SMS"); wait("the SMS", lambda: texts(q)); r = row(a["id"]); assert r["way"] == "sms" and r["fell"] == "This phone shows no RCS.", r; n = look("state")["rcs"]["looked"].count(q); send(q, "Once more"); wait("the second", lambda: len(texts(q)) == 2); assert look("state")["rcs"]["looked"].count(q) == n, "a phone is asked about once in a week"
    c, a = send(p, "Order 1042 is on the way.", rich={"title": "Order 1042", "image": "https://shop.example.com/a.jpg", "buttons": [{"title": "Follow it", "url": "https://shop.example.com/1042"}, {"title": "Call us", "call": "+922135550100"}, {"title": "Thank you"}]}); m = wait("the card", lambda: next((x for x in came(p) if "richCard" in x["body"]), None)); k = m["body"]["richCard"]["standaloneCard"]["cardContent"]; assert k["title"] == "Order 1042" and k["description"] == "Order 1042 is on the way." and [list(x)[0] for x in k["suggestions"]] == ["action", "action", "reply"], k
    send(q, "Order 7", rich={"buttons": [{"title": "Follow it", "url": "https://shop.example.com/7"}]}); wait("the address in the SMS", lambda: any("Follow it: https://shop.example.com/7" in t["text"] for t in texts(q)))
    for bad in ({"title": "x" * 201}, {"buttons": [{"title": ""}]}, {"buttons": [{"title": "a", "url": "javascript:1"}]}, {"buttons": [{"title": "a"}] * 5}, {"image": "ftp://x"}): assert send(p, "x", rich=bad)[0] == 400, bad
    # the phone is off: Google takes it back and says so, or we do it
    c, a = send(p, "Are you there? " + U); m = wait("sent", lambda: next((x for x in came(p) if x["body"].get("text") == "Are you there? " + U), None)); wait("marked", lambda: row(a["id"])["status"] == "sent"); say(w, p, eventType="TTL_EXPIRATION_REVOKED", messageId=m["id"]); wait("the SMS", lambda: any(t["text"] == "Are you there? " + U for t in texts(p))); assert "within 10 minutes" in row(a["id"])["fell"], row(a["id"])
    c, a = send(p, "Silent " + U); wait("sent", lambda: row(a["id"])["status"] == "sent"); sql(f"UPDATE sms SET sent_at=now()-interval '13 minutes' WHERE id={a['id']}"); wait("the SMS after all", lambda: any(t["text"] == "Silent " + U for t in texts(p)), 30); assert came(p, "rcs-back"); say(w, p, eventType="DELIVERED", messageId=f"sy-{a['id']}")
    assert look("state")["asked"] - asked == 1, "one pass works for an hour"; mock("set", down="yes"); c, a = send(p, "Google is down " + U); wait("it waits", lambda: "Google said" in row(a["id"])["error"]); assert row(a["id"])["status"] == "pending"; mock("set", down=""); sql(f"UPDATE sms SET next_at=now() WHERE id={a['id']}"); wait("sent later", lambda: row(a["id"])["status"] == "sent")
    sql(f"UPDATE rcs_senders SET use='rich' WHERE id={i}"); n = len(came(p)); send(p, "plain"); wait("as SMS", lambda: any(t["text"] == "plain" for t in texts(p))); assert len(came(p)) == n; off()

def t_alone():
    """A company that only has RCS: it works without an SMS service, and says why a phone got nothing."""
    sql("UPDATE sms_services SET enabled=false WHERE company_id=1 OR company_id IS NULL"); i, w = sender()
    try:
        p, q = num("12"), num("17"); send(p, "Only RCS"); one(p); c, a = send(q, "Nobody"); r = wait("failed", lambda: (lambda r: r if r["status"] == "failed" else None)(row(a["id"]))); assert "no SMS service" in r["error"], r; off(); c, a = send(p, "Nothing"); assert c == 409, a
    finally: sql("UPDATE sms_services SET enabled=true WHERE company_id=1")

def t_talk():
    """What people answer: words, a button, a place, a picture, STOP, and cards out of the Inbox."""
    quiet(); sms_ready(); i, w = sender(); k, p, _ = person(T + "t", "12"); send(p, "May we help?"); one(p); r = say(w, p, text="Yes please"); c = conv(p); ms = lambda: api("ayesha", "GET", f"/inbox/{c}")["messages"]; wait("the answer", lambda: any(m["body"] == "Yes please" for m in ms())); assert api("ayesha", "GET", f"/inbox/{c}")["conversation"]["contact_id"] == k
    n = len(ms()); say(w, p, text="Yes please", messageId=r["id"]); assert len(ms()) == n, "a repeat counts once"; say(w, p, suggestionResponse={"postbackData": "Show me lamps", "text": "Lamps"}); wait("the button", lambda: any("Show me lamps" == m["body"] for m in ms())); say(w, p, suggestionResponse={"postbackData": "x-open"}); say(w, p, location={"latitude": 24.8, "longitude": 67.0}); wait("the place", lambda: ms()[-1]["kind"] == "location")
    u = mock("file", data=base64.b64encode(PNG).decode(), mime="image/png", name="a.png")["url"]; say(w, p, userFile={"payload": {"mimeType": "image/png", "fileSizeBytes": len(PNG), "fileName": "corner.png", "fileUri": u}}); m = wait("the picture", lambda: next((m for m in ms() if m["kind"] == "image"), None)); code, b = http_("GET", f"/api/inbox/media/{m['id']}", headers={"Authorization": "Bearer " + tokens["ayesha"][0]}); assert code == 200 and b == PNG, (code, b[:99]); assert not any("x-open" == m["body"] for m in ms())
    api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "We have two left."}); wait("the answer as RCS", lambda: came(p)[-1]["body"].get("text") == "We have two left."); m = came(p)[-1]; wait("marked", lambda: sql(f"SELECT status FROM sms WHERE external_id='{m['id']}'") == "sent"); say(w, p, eventType="READ", messageId=m["id"]); wait("read in the Inbox", lambda: [x for x in ms() if x["direction"] == "out"][-1]["status"] == "read")
    say(w, p, eventType="UNSUBSCRIBE"); wait("no advertising", lambda: sql(f"SELECT count(*) FROM sms WHERE phone='{p}' AND direction='in' AND text='STOP'") == "1"); assert sql(f"SELECT sms_off_at IS NOT NULL FROM contacts WHERE id={k}") == "t"; off()

def t_campaign():
    """A campaign with a picture and buttons: cards for some, SMS with the short address for the others, and the report knows both."""
    sms_ready(); i, w = sender(); t = T + "c"; a, pa, _ = person(t, "12"); b, pb, _ = person(t, "17"); rich = {"title": "For {{first_name}}", "image": "https://shop.example.com/l.jpg", "buttons": [{"title": "See them", "url": "https://shop.example.com/lamps?x=1"}, {"title": "Not now"}]}
    for bad in ({"buttons": [{"title": "x" * 26, "url": "https://a.b"}]}, {"image": "nope"}): refused("content", "admin", "POST", "/r/outreach", {"name": "x", "channel": "sms", "content": {"text": "x", "rich": bad}})
    n = api("admin", "POST", "/r/outreach", {"name": f"{U} cards", "channel": "sms", "segment_id": group(t), "from_hour": 0, "to_hour": 24, "past_limit": True, "content": {"text": "Lamps from 20 until Sunday", "rich": rich}})["id"]; go(n); m = one(pa, 40); k = m["body"]["richCard"]["standaloneCard"]["cardContent"]; assert k["title"].startswith("For ") and "{{" not in k["title"] and k["suggestions"][0]["action"]["openUrlAction"]["url"].startswith("http") and "shop.example.com/lamps" not in json.dumps(k["suggestions"]) and m["traffic"] == "PROMOTION", m
    s = wait("the SMS", lambda: texts(pb), 40)[-1]["text"]; assert "Lamps from 20" in s and "See them: http" in s and "shop.example.com/lamps" not in s, s
    wait("over", lambda: st(n) == "finished"); say(w, pa, eventType="DELIVERED", messageId=m["id"]); say(w, pa, eventType="READ", messageId=m["id"]); wait("opened", lambda: stats(n)["opened"] == 1); say(w, pa, suggestionResponse={"postbackData": "Not now", "text": "Not now"}); wait("answered", lambda: stats(n)["replied"] == 1)
    d = api("admin", "GET", "/reports/sms?days=7"); x = d["texts"]; assert x["rcs"] >= 1 and x["seen"] >= 1 and x["fell"] >= 1 and any("no RCS" in f["name"] for f in d["fell"]), x; off()

def t_other():
    """Any other RCS service, described in the panel."""
    sms_ready(); rec_ = {"method": "POST", "url": f"{MOCK}/other/send", "body": '{"to":"{{to}}","agent":"{{from}}","message":"{{message}}","hook":"{{hook_url}}"}', "id_path": "data.id", "hook_id_path": "id", "hook_state_path": "state", "delivered": ["DELIVRD"], "read": ["SEEN"], "failed": ["FAILED"], "from_path": "msisdn", "text_path": "body"}
    refused("recipe", "admin", "POST", "/r/rcs_senders", {"name": "x", "kind": "other", "agent": "N", "credentials": "X-Key: rcs-other", "recipe": {**rec_, "body": "{}"}}); i, w = sender(kind="other", agent="Northwind", credentials="X-Key: rcs-other", recipe=rec_); p, q = num("12"), num("17")
    c, a = send(p, "Hi", rich={"title": "A card"}); m = wait("there", lambda: (came(p, "other") or [None])[-1]); assert m["body"]["message"]["richCard"]["standaloneCard"]["cardContent"]["title"] == "A card" and m["body"]["agent"] == "Northwind", m; r = wait("sent", lambda: (lambda r: r if r["status"] == "sent" else None)(row(a["id"]))); path = w["url"][w["url"].index("/rcs-hook"):]
    assert http_("POST", path, {"id": r["external_id"], "state": "SEEN"})[0] == 200; assert row(a["id"])["read_at"]; http_("POST", path, {"id": "in1" + U, "msisdn": p, "body": "From outside " + U}); wait("the answer", lambda: sql(f"SELECT way FROM sms WHERE text='From outside {U}'") == "rcs"); send(q, "No card"); wait("SMS", lambda: texts(q)); off()

def t_erase():
    """Erasing a person takes what we know about the phone."""
    sms_ready(); sender(); k, p, _ = person(T + "e", "12"); send(p, "x"); one(p); assert sql(f"SELECT count(*) FROM rcs_phones WHERE phone='{p}'") == "1"; n = api("admin", "POST", "/data-requests", {"kind": "delete", "contacts": [k], "words": "Forget me"})["id"]
    api("admin", "POST", f"/data-requests/{n}/erase", {"word": "DELETE"}); wait("erased", lambda: sql(f"SELECT count(*) FROM rcs_phones WHERE phone='{p}'") == "0" and sql(f"SELECT count(*) FROM sms WHERE phone='{p}'") == "0", 60); off()

if __name__ == "__main__":
    fine = True
    for n in sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_")]:
        t = time.time(); f = globals()["t_" + n]
        try: f(); print(f"PASS {n:9} {time.time()-t:4.0f}s  {f.__doc__}", flush=True)
        except Exception as e: fine = False; traceback.print_exc(); print("FAIL", n, type(e).__name__, str(e)[:700], flush=True)
    off(); sys.exit(not fine)
