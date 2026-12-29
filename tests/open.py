#!/usr/bin/env python3
"""The public API, events, live data addresses and the guide, as another company's software uses them. Needs metamock.py and aimock.py."""
import csv, hashlib, hmac, http.server, io, json, sys, threading, time, urllib.request, urllib.error
from live import api, http_, sql, wait
from meta import hook, mock, acc, wa
from chat import U, PNG
N = str(int(time.time()))[-7:]; api("admin", "GET", "/me"); got, answer = [], [200]
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self): got.append((self.path, dict(self.headers), self.rfile.read(int(self.headers["Content-Length"])))); self.send_response(answer[0]); self.end_headers()
    def log_message(self, *a): pass
threading.Thread(target=http.server.ThreadingHTTPServer(("127.0.0.1", 9111), H).serve_forever, daemon=True).start()
def key(*scopes, who="admin"): return api(who, "POST", "/r/api_keys", {"name": "Open " + U + "-".join(scopes), "scopes": list(scopes)})["key"]
def v1(k, m, p, d=None, **h):
    c, b = http_(m, "/v1" + p, d, {"Content-Type": "application/json", **({"Authorization": "Bearer " + k} if k else {}), **{x.replace("_", "-"): y for x, y in h.items()}})
    b = json.loads(b); return c, b["error"] if c != 200 and "error" in b else b
def ok(k, m, p, d=None, **h): c, b = v1(k, m, p, d, **h); assert c == 200, (m, p, c, b); return b
def writes(peer, text="Hello"): assert hook("whatsapp", wa({"contacts": [{"profile": {"name": "Open " + peer[-4:]}, "wa_id": peer}], "messages": [{"from": peer, "id": f"wamid.{U}{time.time()}", "type": "text", "text": {"body": text}}]})) == 200
def file(k, b, name="a.png", mime="image/png"):
    q = urllib.request.Request("http://127.0.0.1:8080/v1/files", b'--x\r\nContent-Disposition: form-data; name="file"; filename="%s"\r\nContent-Type: %s\r\n\r\n' % (name.encode(), mime.encode()) + b + b"\r\n--x--\r\n", {"Content-Type": "multipart/form-data; boundary=x", "Authorization": "Bearer " + k})
    return json.loads(urllib.request.urlopen(q).read())["file"]
WA = int(acc["whatsapp"][0])

def t_messages():
    k = key("messages"); me = ok(k, "GET", "/me"); assert me["company"]["name"] == "Northwind Living" and me["scopes"] == ["messages"]
    assert any(a["channel"] == "whatsapp" for a in ok(k, "GET", "/accounts")["accounts"])
    p = "92300" + N; c, b = v1(k, "POST", "/messages", {"to": "0300" + N, "account_id": WA, "text": "hi"}); assert (c, b["code"]) == (409, "window"), b
    t = next(x for x in ok(k, "GET", "/templates?status=approved")["templates"] if x["account_id"] == WA and "{{2}}" not in x["body"] and "{{1}}" in x["body"] and x["category"] == "UTILITY")
    c, b = v1(k, "POST", "/messages", {"to": p, "account_id": WA, "template": {"name": t["name"], "values": []}}); assert c == 400 and b["field"] == "values", b
    n = len(mock("/_log")); r = {"to": p, "account_id": WA, "template": {"name": t["name"], "language": t["language"], "values": ["Rabia"]}}
    a = ok(k, "POST", "/messages", r, Idempotency_Key=U)["message"]; b = ok(k, "POST", "/messages", r, Idempotency_Key=U)["message"]; assert a == b and "Rabia" in a["text"]
    assert len([x for x in mock("/_log")[n:] if x["path"].endswith("/messages") and x["method"] == "POST" and x["body"].get("to") == p]) == 1, "a retry must not send twice"
    assert v1(k, "POST", "/messages", {**r, "to": "923"}, Idempotency_Key=U)[0] == 422
    writes(p, "Where is it? " + U); conv = a["conversation_id"]; wait("the message", lambda: len(ok(k, "GET", f"/conversations/{conv}/messages")["messages"]) == 2, 8)
    m = ok(k, "POST", "/messages", {"conversation_id": conv, "text": "Pick one", "buttons": ["Today", "Tomorrow"]})["message"]; assert m["conversation_id"] == conv
    ok(k, "POST", "/messages", {"to": p, "account_id": WA, "text": "A link", "link_text": "Open", "link_url": "https://shop.example"}); f = file(k, PNG); ok(k, "POST", "/messages", {"conversation_id": conv, "file_id": f["id"]})
    l = ok(k, "GET", f"/conversations?phone={p}")["conversations"]; assert len(l) == 1 and l[0]["free_text_until"] and l[0]["name"], l
    c = ok(k, "PATCH", f"/conversations/{conv}", {"status": "closed", "assignee_email": "ayesha@northwind.test", "note": "From the shop"})["conversation"]; assert c["status"] == "closed" and c["assignee_email"] == "ayesha@northwind.test"
    assert v1(k, "PATCH", f"/conversations/{conv}", {"assignee_email": "x@y.z"})[0] == 400 and v1(k, "PATCH", f"/conversations/{conv}", {"labels": ["none " + U]})[0] == 400
    x = ok(k, "GET", f"/conversations/{conv}/messages?limit=2"); assert x["next"] == x["messages"][1]["id"] and ok(k, "GET", f"/conversations/{conv}/messages?after={x['next']}")["messages"][0]["id"] > x["next"]
    assert all(q["text"] != "From the shop" for q in ok(k, "GET", f"/conversations/{conv}/messages")["messages"]), "team notes stay inside"
    sql(f"UPDATE conversations SET last_inbound_at=now()-interval '2 days' WHERE id={conv}"); assert v1(k, "POST", "/messages", {"conversation_id": conv, "text": "late"})[1]["code"] == "window"
    for d in ({}, {"to": "12"}, {"to": p, "account_id": 999999, "text": "x"}, {"conversation_id": 99999999, "text": "x"}, {"to": p, "account_id": WA, "template": {"name": "nope"}}): assert v1(k, "POST", "/messages", d)[0] == 400, d
    w = key("contacts"); cid = l[0]["contact_id"]; ok(w, "POST", f"/contacts/{cid}/offers", {"on": False}); mk = next((x for x in ok(k, "GET", "/templates?status=approved")["templates"] if x["category"] == "MARKETING" and x["account_id"] == WA), None)
    if mk: assert v1(k, "POST", "/messages", {"to": p, "account_id": WA, "template": {"id": mk["id"], "values": ["a"] * len({z for z in "123456789" if "{{%s}}" % z in mk["body"]})}})[0] == 409, "no offers after STOP"
    s = next((x for x in ok(k, "GET", "/series")["series"] if x["enabled"]), None)
    if s:
        r = ok(k, "POST", f"/series/{s['id']}/people", {"phone": "0311" + N, "name": "Series", "values": {"product": "Lamp"}}); assert r["started"] and not ok(k, "POST", f"/series/{s['id']}/people", {"contact_id": r["contact_id"]})["started"]
        assert ok(k, "DELETE", f"/series/{s['id']}/people/{r['contact_id']}")["stopped"]

def t_contacts():
    k = key("contacts"); r = ok(k, "POST", "/contacts", {"name": "Api " + U, "phone": "0312" + N, "tags": ["new"]}); i = r["id"]; assert r["created"]
    assert ok(k, "POST", f"/contacts/{i}/tags", {"add": ["vip", "vip"], "remove": ["new"]})["contact"]["tags"] == ["vip"]; assert ok(k, "GET", f"/contacts/{i}")["contact"]["offers_allowed"]
    assert v1(k, "POST", f"/contacts/{i}/offers", {"on": True})[0] == 400; ok(k, "POST", f"/contacts/{i}/offers", {"on": True, "from": "Checkout"}); assert ok(k, "GET", f"/contacts/{i}")["contact"]["offers_from"] == "Checkout"
    g = api("admin", "POST", "/r/segments", {"name": "Api " + U, "match": "all", "rules": [{"field": "tag", "op": "is", "value": "vip"}]})["id"]; assert any(x["id"] == g and x["people"] > 0 for x in ok(k, "GET", "/groups")["rows"]); assert any(x["id"] == i for x in ok(k, "GET", f"/groups/{g}/contacts?limit=1000")["contacts"]); api("admin", "DELETE", f"/r/segments/{g}")

def t_posts():
    k = key("posts"); PG = int(acc["facebook"][0]); f = file(k, PNG); p = ok(k, "POST", "/posts", {"accounts": [PG], "text": "Api " + U, "files": [f["id"]]})["id"]
    wait("the post", lambda: ok(k, "GET", f"/posts/{p}")["post"]["targets"][0]["state"] == "done", 30); assert v1(k, "DELETE", f"/posts/{p}")[0] == 409 and v1(k, "POST", "/posts", {"text": "x"})[0] == 400
    q = ok(k, "POST", "/posts", {"accounts": [PG], "text": "Later", "at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() + 86400))})["id"]; ok(k, "DELETE", f"/posts/{q}")
    m = key("messages"); c = sql("SELECT m.id FROM messages m JOIN conversations v ON v.id=m.conversation_id WHERE v.company_id=1 AND v.kind='comment' AND m.direction='in' AND NOT m.gone AND v.last_at>now()-interval '6 days' ORDER BY m.id DESC LIMIT 1")
    ok(m, "POST", f"/comments/{c}/reply", {"text": "Thanks " + U}); assert sql(f"SELECT reply_to||coalesce(user_id::text,'none') FROM messages WHERE body='Thanks {U}'") == c + "none"; ok(m, "POST", f"/comments/{c}/hide"); ok(m, "POST", f"/comments/{c}/show"); assert v1(m, "POST", f"/comments/{c}/like")[0] == 404

def t_knowledge():
    k = key("knowledge"); r = "doc-" + U; a = ok(k, "PUT", f"/knowledge/{r}", {"title": "Zebra lamps " + U, "text": f"The zebralamp{U} costs 7431 rupees.", "folder": "Api"}); assert a["created"]
    b = ok(k, "PUT", f"/knowledge/{r}", {"title": "Zebra lamps " + U, "text": f"The zebralamp{U} costs 8100 rupees.", "folder": "Api"}); assert b["id"] == a["id"] and not b["created"]
    h = ok(k, "POST", "/knowledge/search", {"q": "zebralamp" + U})["results"]; assert h and "8100" in h[0]["text"] and "7431" not in h[0]["text"], h; assert any(x["ref"] == r for x in ok(k, "GET", "/knowledge?folder=Api")["articles"])
    if sql("SELECT count(*) FROM ai_agents WHERE company_id=1 AND enabled AND kind='chat'") == "0": api("admin", "POST", "/r/ai_agents", {"name": f"Desk {time.time()}", "enabled": True})
    x = ok(k, "POST", "/ai/answer", {"messages": [{"me": True, "text": "How long does delivery take?"}]}); assert x["text"] and "sources" in x; assert v1(k, "POST", "/ai/answer", {"messages": []})[0] == 400 and v1(k, "POST", "/ai/answer", {"agent_id": 999999, "messages": [{"me": True, "text": "x"}]})[0] == 404
    ok(k, "DELETE", f"/knowledge/{r}"); assert v1(k, "DELETE", f"/knowledge/{r}")[0] == 404 and not ok(k, "POST", "/knowledge/search", {"q": "zebralamp" + U})["results"]; assert v1(k, "PUT", "/knowledge/x", {"title": "", "text": "x"})[0] == 400

def t_data():
    k = key("data"); sets = ok(k, "GET", "/data")["data"]; assert len(sets) >= 23 and not {x["key"] for x in sets} & {"invoices", "signups", "platform_invoices", "news", "companies"}, [x["key"] for x in sets]
    for s in sets:
        r = ok(k, "GET", f"/data/{s['key']}?limit=2"); assert not r["rows"] or set(r["rows"][0]) == {c["name"] for c in s["columns"]}, s["key"]
        if r["next"]: assert all(x["id"] > r["next"] for x in ok(k, "GET", f"/data/{s['key']}?limit=2&after={r['next']}")["rows"]), s["key"]
    assert ok(k, "GET", "/data/messages?from=2001-01-01&to=2001-02-01")["rows"] == [] and v1(k, "GET", "/data/messages?from=yesterday")[0] == 400 and v1(k, "GET", "/data/users")[0] == 404
    for s in sets:
        f = api("admin", "POST", "/r/data_feeds", {"name": s["key"] + U, "data": s["key"], "days": 365, "personal": s["key"] == "leads"})["id"]; u = api("admin", "GET", f"/feeds/{f}/address"); path = "/v1/" + u["csv"].split("/v1/")[1]
        c, b = http_("GET", path); assert c == 200, (s["key"], b); rows = list(csv.DictReader(io.StringIO(b.decode()))); want = [x["name"] for x in s["columns"] if s["key"] == "leads" or not x["personal"]]; assert b.decode().splitlines()[0].split(",") == want, s["key"]
        c, j = http_("GET", path[:-3] + "json"); assert c == 200 and len(json.loads(j)) == len(rows), s["key"]; pv = api("admin", "GET", f"/feeds/{f}/preview"); assert pv["columns"] == want and len(pv["rows"]) == min(20, len(rows))
        if s["key"] == "ads": n = api("admin", "POST", f"/feeds/{f}/renew")["csv"]; assert http_("GET", path)[0] == 404 and http_("GET", "/v1/" + n.split("/v1/")[1])[0] == 200; assert sum(float(x["spend"]) for x in rows) > 0
        if s["key"] == "posts": api("admin", "PATCH", f"/r/data_feeds/{f}", {"enabled": False}); assert http_("GET", path)[0] == 404
        api("admin", "DELETE", f"/r/data_feeds/{f}"); assert http_("GET", path)[0] == 404
    assert api("ayesha", "GET", "/r/data_feeds", ok=False)[0] == 403 and api("admin", "POST", "/r/data_feeds", {"name": "x", "data": "users"}, ok=False)[0] == 400
    i = sql(f"INSERT INTO contacts(company_id,name,phone,phone_norm) VALUES(1,'=cmd()','1','1') RETURNING id").split()[0]; f = api("admin", "POST", "/r/data_feeds", {"name": U, "data": "contacts", "personal": True})["id"]; assert ",'=cmd()," in http_("GET", "/v1/" + api("admin", "GET", f"/feeds/{f}/address")["csv"].split("/v1/")[1])[1].decode(); sql(f"DELETE FROM contacts WHERE id={i}"); api("admin", "DELETE", f"/r/data_feeds/{f}")
    tried[0] = time.time()

def t_events():
    k, m = key("events"), key("messages"); ev = ok(k, "GET", "/events")["events"]; assert all(x["sample"] for x in ev) and len(ev) > 25
    h = ok(k, "POST", "/hooks", {"hookUrl": "http://127.0.0.1:9111/z", "events": ["message.received", "message.sent", "message.status"]}); assert v1(k, "POST", "/hooks", {"url": "http://127.0.0.1:9111/z", "event": "nope"})[0] == 400 and v1(k, "POST", "/hooks", {"url": "file:///x", "event": "deal.won"})[0] == 400
    p = "92313" + N; writes(p, "Event " + U); mine = lambda e: [json.loads(b) for q, _, b in got if q == "/z" and json.loads(b)["event"] == e and U in json.dumps(json.loads(b)["data"])]
    e = wait("the event", lambda: mine("message.received"), 10)[0]["data"]; assert e["message_id"] and e["phone"] == p; hd, b = next((x, y) for q, x, y in got if q == "/z"); t = hd["X-Switchyard-Signature"].split(",")[0][2:]; assert hd["X-Switchyard-Signature"].endswith(hmac.new(h["secret"].encode(), t.encode() + b"." + b, hashlib.sha256).hexdigest())
    x = ok(m, "POST", "/messages", {"conversation_id": e["conversation_id"], "text": "Answer " + U})["message"]; s = wait("message.sent", lambda: mine("message.sent"), 10); s = next(y for y in s if y["data"]["message_id"] == x["id"]); assert s["data"]["to"] == p and not s["data"]["by_person"]
    ext = sql(f"SELECT external_id FROM messages WHERE id={x['id']}"); hook("whatsapp", wa({"statuses": [{"id": ext, "status": "read", "recipient_id": p}]})); wait("message.status", lambda: any(json.loads(b)["event"] == "message.status" and json.loads(b)["data"]["message_id"] == x["id"] for _, _, b in got), 10)
    assert v1(key("events"), "DELETE", f"/hooks/{h['id']}")[0] == 404, "another key"; answer[0] = 410; writes(p, "Gone " + U); wait("the end after 410", lambda: ok(k, "GET", "/hooks")["hooks"][0]["enabled"] is False, 10); answer[0] = 200; ok(k, "DELETE", f"/hooks/{h['id']}")
    for fm, word in (("slack", "text"), ("discord", "content"), ("teams", "attachments")):
        w = api("admin", "POST", "/r/webhooks", {"name": fm + U, "url": "http://127.0.0.1:9111/" + fm, "events": ["lead.received"], "format": fm})["id"]; api("admin", "POST", f"/webhooks/{w}/test", {"event": "lead.received"}); b = wait(fm, lambda: [b for q, _, b in got if q == "/" + fm], 10)[0]; assert word in json.loads(b) and b"Rabia Sheikh" in b, b; api("admin", "DELETE", f"/r/webhooks/{w}")
    assert "message.sent" not in json.dumps([f for f in api("admin", "GET", "/schema")["resources"]["automations"]["def"]["fields"] if f["name"] == "event"]), "no endless loops"

tried = [0]
def t_rights():
    k = key("messages")
    for m, p in (("GET", "/contacts"), ("POST", "/posts"), ("GET", "/knowledge"), ("GET", "/data/messages"), ("GET", "/hooks"), ("POST", "/ai/answer")): c, b = v1(k, m, p); assert (c, b["code"]) == (403, "scope"), (p, c, b)
    time.sleep(max(0, tried[0] + 61 - time.time()))  # one address may try 30 wrong keys in a minute, and t_data did
    for m, p in (("GET", "/me"), ("GET", "/conversations"), ("POST", "/messages")):
        for wrong in ("", "sk_wrong"): c, b = v1(wrong, m, p); assert c == 401, (wrong, m, p, c, b)
    # another company sees nothing of this one
    if not sql("SELECT 1 FROM api_keys WHERE name='Open other'"): sql("INSERT INTO api_keys(company_id,name,prefix,key_hash,scopes) VALUES(2,'Open other','sk_other_',sha256('sk_other_open_test'),ARRAY['messages','contacts','posts','knowledge','data','events'])")
    o, had = "sk_other_open_test", sql("SELECT array_to_json(modules) FROM companies WHERE id=2"); sql("UPDATE companies SET modules=ARRAY['meta'] WHERE id=2")
    try:
        cv, ms, ct, gp, po = (sql(f"SELECT max(id) FROM {t} WHERE company_id=1") for t in ("conversations", "messages", "contacts", "segments", "posts"))
        for m, p in (("GET", f"/conversations/{cv}"), ("PATCH", f"/conversations/{cv}"), ("GET", f"/conversations/{cv}/messages"), ("GET", f"/messages/{ms}"), ("GET", f"/contacts/{ct}"), ("POST", f"/contacts/{ct}/offers"), ("GET", f"/groups/{gp}/contacts"), ("GET", f"/posts/{po}"), ("DELETE", f"/posts/{po}"), ("POST", f"/comments/{ms}/reply")): c, b = v1(o, m, p, {"on": False, "text": "x"} if m != "GET" else None); assert c == 404, (m, p, c, b)
        assert v1(o, "POST", f"/contacts/{ct}/tags", {"add": ["x"]})[0] == 404 and v1(o, "POST", "/messages", {"conversation_id": int(cv), "text": "x"})[0] == 400 and v1(o, "POST", "/messages", {"to": "923001234567", "account_id": WA, "text": "x"})[0] == 400
        assert v1(o, "GET", "/knowledge")[1]["code"] == "module" and {x["key"] for x in ok(o, "GET", "/data")["data"]} == {"contacts", "conversations", "messages", "comments", "leads", "ads", "posts", "broadcasts", "chat_orders", "payments", "parcels", "form_answers", "event_people", "working_hours"} and v1(o, "GET", "/data/calls")[0] == 404
        assert {e["name"].split(".")[0] for e in ok(o, "GET", "/events")["events"]}.isdisjoint({"call", "order", "deal"})
    finally: sql(f"UPDATE companies SET modules=ARRAY(SELECT json_array_elements_text('{had}')) WHERE id=2; DELETE FROM api_keys WHERE name='Open other'")
    d = json.loads(http_("GET", "/v1/openapi.json")[1]); assert d["openapi"] == "3.0.3" and len(d["paths"]) > 30; g = api("admin", "GET", "/open/guide"); assert len(g["calls"]) == sum(len(x) for x in d["paths"].values()); assert api("ayesha", "GET", "/open/guide", ok=False)[0] == 403

if __name__ == "__main__":
    names = sys.argv[1:] or [n[2:] for n in list(globals()) if n.startswith("t_")]; bad = 0
    for n in names:
        try: globals()["t_" + n](); print("PASS", n)
        except Exception as e: bad += 1; print("FAIL", n, type(e).__name__, str(e)[:500]); __import__("traceback").print_exc(limit=-2)
    sql(f"DELETE FROM api_keys WHERE name LIKE 'Open {U}%'"); sys.exit(bad > 0)
