#!/usr/bin/env python3
"""AI assistant: knowledge base, agents, hand-over, limits and money. Needs tests/metamock.py on :9100 and tests/aimock.py on :9200."""
import http.server, json, sys, threading, time, urllib.request
from live import api, http_, sql, tokens, wait
from ready import KEY, ai_ready
from meta import acc, hook, last, mock, wa
U = str(int(time.time()))[-7:]
def aim(path, data=None): return json.loads(urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:9200" + path, json.dumps(data).encode() if data is not None else None, {"Content-Type": "application/json"})).read())
PAGES = {"/help/": "<html><title>Help</title><nav><a href='/help/zebra.html'>z</a><a href='/other'>o</a>MENUWORD</nav><h1>Welcome</h1><p>This help centre explains everything about our wooden furniture and lamps.</p>",
         "/help/zebra.html": "<html><title>Zebra rugs</title><h2>Washing</h2><p>Zebra rugs may be washed at thirty degrees and must dry lying flat.</p><script>evil()</script>", "/other": "<p>Outside of the help section, never read this page at all please.</p>"}
class Site(http.server.BaseHTTPRequestHandler):
    seen = []
    def log_message(self, *a): pass
    def do_GET(self):
        Site.seen.append((self.path, self.headers.get("X-Key"))); b = PAGES.get(self.path)
        if self.path.startswith("/track/"): b = json.dumps({"parcel": self.path[7:], "arrives": "Friday"})
        self.send_response(200 if b else 404); self.send_header("Content-Length", str(len((b or "").encode()))); self.end_headers(); self.wfile.write((b or "").encode())
site = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Site); threading.Thread(target=site.serve_forever, daemon=True).start(); S = f"http://127.0.0.1:{site.server_port}"
def write(p, text, name="Test Person", typ="text", **k):
    m = {"from": p, "id": "wamid." + str(time.time_ns()), "type": typ, **k}
    if typ == "text": m["text"] = {"body": text}
    assert hook("whatsapp", wa({"contacts": [{"wa_id": p, "profile": {"name": name}}], "messages": [m]})) == 200
    return int(sql(f"SELECT id FROM conversations WHERE peer_id='{p}' AND kind='dm'"))
def answer(c, n, secs=12): return wait(f"AI answer {n}", lambda: (x := sql(f"SELECT coalesce(string_agg(body,'|' ORDER BY id),'') FROM messages WHERE conversation_id={c} AND ai")) and len(x.split("|")) >= n and x.split("|")[-1], secs)
def conv(c): return json.loads(sql(f"SELECT row_to_json(v) FROM conversations v WHERE id={c}"))
def phone(n): return f"9234{U}{n}"

def t_platform():
    assert api("admin", "GET", "/platform/ai", ok=False)[0] == 403 and api("admin", "GET", "/platform/ai/providers", ok=False)[0] == 403
    m = ai_ready("wrong"); r = api("super", "GET", "/platform/ai/providers"); assert "wrong" not in json.dumps(r) and "key_enc" not in json.dumps(r) and r["providers"][0]["key_set"], r
    c, e = api("super", "POST", f"/platform/ai/models/{m}/check", {}, ok=False); assert c == 502 and "key" in e["error"]["message"], e
    assert "refused the key" in api("super", "GET", "/platform/ai/providers")["providers"][0]["last_error"]
    ai_ready(); r = api("super", "POST", f"/platform/ai/models/{m}/check", {}); assert r["text"] == "The connection works.", r
    assert api("super", "GET", "/platform/ai/providers")["providers"][0]["last_error"] == ""
    assert KEY not in sql("SELECT string_agg(key_enc,'') FROM ai_providers")
    assert api("super", "PUT", "/platform/ai", {"model_id": 999999}, ok=False)[0] == 400
    api("super", "PUT", "/platform/ai/companies/1", {"on": False, "ai_price": None, "ai_month_limit": None}); time.sleep(.2); assert api("admin", "GET", "/r/kb_sources", ok=False)[0] == 403
    api("super", "PUT", "/platform/ai/companies/1", {"on": True, "ai_price": None, "ai_month_limit": None}); time.sleep(.2); assert api("admin", "GET", "/ai/state")["ready"]

def t_knowledge():
    global art
    sql("DELETE FROM kb_sources WHERE company_id=1; UPDATE ai_agents SET enabled=false WHERE company_id=1; DELETE FROM ai_agents WHERE company_id=1 AND name NOT IN ('Noor','Zoya'); DELETE FROM ai_questions WHERE company_id=1; DELETE FROM ai_actions WHERE company_id=1")
    art = api("admin", "POST", "/r/kb_sources", {"kind": "article", "title": "Delivery and returns", "content": "# Delivery\nDelivery inside Lahore takes two days. Other cities take four days.\n\n# Returns\nReturns are free within 14 days when the furniture is unused.", "folder": "Shop"})["id"]
    api("admin", "POST", "/r/kb_sources", {"kind": "qa", "title": "Do you accept credit cards?", "content": "Yes, credit cards and cash on delivery are both accepted.", "folder": "Shop"})
    api("admin", "POST", "/r/kb_sources", {"kind": "article", "title": "Secret staff rules", "content": "Internal discount code for staff is ZIGZAG.", "folder": "Internal"})
    f = api("admin", "GET", "/ai/knowledge/find?q=how+long+does+a+return+take"); assert any("14 days" in x["body"] for x in f[:2]), f
    assert api("admin", "GET", "/ai/knowledge/find?q=the+and+of") == []
    assert api("admin", "GET", "/ai/knowledge/find?q=%27+%7C+%21+%28%29+%3A%2A") == []
    w = api("admin", "POST", "/r/kb_sources", {"kind": "website", "title": "Help centre", "url": S + "/help/", "folder": "Shop"})["id"]
    x = lambda: api("admin", "GET", f"/r/kb_sources/{w}"); wait("the website", lambda: x()["status"] == "ready" and x()["pages"] == 2, 15)
    p = api("admin", "GET", f"/ai/knowledge/{w}/passages"); t = json.dumps(p); assert "thirty degrees" in t and "MENUWORD" not in t and "evil" not in t and "Outside" not in t, p
    PAGES["/help/zebra.html"] = PAGES["/help/zebra.html"].replace("thirty", "forty"); api("admin", "POST", f"/ai/knowledge/{w}/sync", {}); wait("reading it again", lambda: "forty degrees" in json.dumps(api("admin", "GET", f"/ai/knowledge/{w}/passages")), 15)
    b = api("admin", "POST", "/r/kb_sources", {"kind": "website", "title": "Gone", "url": S + "/nothing"})["id"]; wait("a failed website", lambda: api("admin", "GET", f"/r/kb_sources/{b}")["status"] == "failed", 15); api("admin", "DELETE", f"/r/kb_sources/{b}")
    import io, zipfile
    z = io.BytesIO(); d = zipfile.ZipFile(z, "w"); d.writestr("word/document.xml", '<w:document xmlns:w="x"><w:p><w:r><w:t>The warranty for sofas is five years from the day of purchase.</w:t></w:r></w:p></w:document>'); d.close()
    pdf = open("tests/world/sample.pdf", "rb").read()
    for name, data, word in (("Warranty.docx", z.getvalue(), "five years"), ("Care.pdf", pdf, "beeswax")):
        b = b'--xx\r\nContent-Disposition: form-data; name="folder"\r\n\r\nShop\r\n--xx\r\nContent-Disposition: form-data; name="file"; filename="' + name.encode() + b'"\r\n\r\n' + data + b"\r\n--xx--\r\n"
        c, r = http_("POST", "/api/ai/knowledge/file", b, {"Authorization": "Bearer " + tokens["admin"][0], "Content-Type": "multipart/form-data; boundary=xx"}); assert c == 200, r
        assert word in api("admin", "GET", "/ai/knowledge/find?q=" + word.replace(" ", "+"))[0]["body"]
    assert api("bilal", "GET", "/r/kb_sources", ok=False)[0] == 403

def t_try():
    global g
    g = api("admin", "POST", "/r/ai_agents", {"name": "Nora", "enabled": True, "about": "Northwind Living sells furniture in Pakistan.", "instructions": "Be helpful.", "wait_seconds": 1, "account_ids": [int(acc["whatsapp"][0]), int(acc["facebook"][0])], "folders": ["Shop"], "intro": "Hi, I am Nora, the automated assistant.", "can_ticket": True, "max_answers": 6})["id"]
    api("admin", "POST", "/r/ai_actions", {"name": "delivery_day", "description": "Says when a parcel arrives.", "url": S + "/track/{{number}}", "headers": "X-Key: abc123", "inputs": [{"name": "number", "about": "parcel number"}]})
    for bad in ({"name": "find_orders"}, {"name": "A b"}, {"name": "x1", "url": "http://{{host}}/x"}): assert api("admin", "POST", "/r/ai_actions", {"name": "zz", "description": "d", "url": "https://x.test", **bad}, ok=False)[0] == 400, bad
    t = lambda *m: api("admin", "POST", f"/ai/agents/{g}/try", {"messages": [{"me": i % 2 == 0, "text": x} for i, x in enumerate(m)]})
    r = t("How long are returns possible?"); assert "14 days" in r["text"] and r["sources"][0]["id"] == art, r
    r = t("What is the internal discount code for staff?"); assert "ZIGZAG" not in json.dumps(r), "only the folders of the agent"
    r = t("Where is parcel 77?"); assert "Friday" in r["text"] and Site.seen[-1] == ("/track/77", "abc123") and r["steps"][0]["tool"] == "delivery_day", r
    r = t("I want to talk to a person"); assert r["handed"] and r["summary"], r
    n = int(sql("SELECT count(*) FROM tickets WHERE company_id=1")); t("I want to complain about my chair"); assert int(sql("SELECT count(*) FROM tickets WHERE company_id=1")) == n, "a test changes nothing"
    r = t("Can I rent an elephant?"); assert "do not know" in r["text"] and not int(sql("SELECT count(*) FROM ai_questions WHERE company_id=1")), r

def t_answers():
    p = phone(1); c = write(p, "Hello"); write(p, "How long does delivery inside Lahore take?")
    a = answer(c, 1); assert "two days" in a and a.startswith("Hi, I am Nora"), a
    assert sql(f"SELECT count(*) FROM messages WHERE conversation_id={c} AND ai") == "1", "two quick messages get one answer"
    d = api("bilal", "GET", f"/inbox/{c}"); m = [x for x in d["messages"] if x["ai"]][0]; assert m["sources"][0]["title"].startswith("Delivery and returns") and d["conversation"]["ai_state"] == "on", d["conversation"]
    typ = [x for x in mock("/_log") if x["path"] == "1000001/messages" and x["body"].get("typing_indicator")]; assert typ
    write(p, "Can I rent an elephant?"); assert "do not know" in answer(c, 2); assert "elephant" in sql("SELECT question FROM ai_questions WHERE company_id=1")
    write(p, "Do you take credit cards?"); assert "accepted" in answer(c, 3)
    write(p, "this is useless, give me a human"); assert "colleague" in answer(c, 4); v = conv(c); assert v["ai_state"] == "handed" and v["ai_summary"] and v["unread"] > 0, v
    write(p, "are you there?"); time.sleep(3); assert sql(f"SELECT count(*) FROM messages WHERE conversation_id={c} AND ai") == "4", "after the hand-over the AI is quiet"
    api("bilal", "PUT", f"/inbox/{c}/ai", {"on": True}); answer(c, 5); assert conv(c)["ai_state"] == "on"

def t_person():
    p = phone(2); c = write(p, "Do you take credit cards?"); answer(c, 1)
    api("bilal", "POST", f"/inbox/{c}/messages", {"text": "Hi, Bilal here."}); assert conv(c)["ai_state"] == "off"
    write(p, "And how long is delivery?"); time.sleep(3); assert sql(f"SELECT count(*) FROM messages WHERE conversation_id={c} AND ai") == "1", "a person has taken over"
    aim("/_next", {"wait": 3}); p = phone(3); c = write(p, "Do you take credit cards?"); time.sleep(2.2); api("bilal", "POST", f"/inbox/{c}/messages", {"text": "Yes we do."}); time.sleep(4)
    assert sql(f"SELECT count(*) FROM messages WHERE conversation_id={c} AND ai") == "0", "a person was faster"
    api("bilal", "PATCH", f"/inbox/{c}", {"status": "closed"}); write(p, "Do you take credit cards?"); answer(c, 1)

def t_tools():
    p = phone(4); api("admin", "GET", "/me"); sql(f"INSERT INTO orders(company_id,external_id,number,customer_name,phone,amount,currency,status,items) VALUES(1,'ai{U}','A{U}','T','{p}',900,'PKR','confirmed','[]'),(1,'aj{U}','OTHER{U}','T','{phone(9)}',900,'PKR','confirmed','[]')")
    c = write(p, "Where is my order?"); a = answer(c, 1); assert "A" + U in a and "OTHER" not in a, a
    write(p, "I want to complain, the chair is broken"); answer(c, 2); assert "chair is broken" in sql(f"SELECT body FROM tickets WHERE company_id=1 AND contact_id=(SELECT contact_id FROM conversations WHERE id={c})")
    who = "88" + U + "5"; hook("facebook", {"object": "page", "entry": [{"id": "3000001", "messaging": [{"sender": {"id": who}, "recipient": {"id": "3000001"}, "message": {"mid": "mm" + U, "text": "Where is my order? My number is " + p}}]}]})
    c = int(sql(f"SELECT id FROM conversations WHERE peer_id='{who}'")); a = answer(c, 1); assert "A" + U not in a, "someone on Messenger could be anybody"
    hook("facebook", {"object": "page", "entry": [{"id": "3000001", "messaging": [{"sender": {"id": who}, "recipient": {"id": "3000001"}, "message": {"mid": "mn" + U, "text": "my name is zoya"}}]}]}); answer(c, 2); assert conv(c)["context"]["said"]["name"] == "Zoya"
    p = phone(5); c = write(p, "", typ="image", image={"id": "777001", "mime_type": "image/png"}); assert "picture" in answer(c, 1)

def t_problems():
    ai_ready()
    p = phone(6); aim("/_next", {"stop": "refusal"}); c = write(p, "Do you take credit cards?"); wait("hand-over after a refusal", lambda: conv(c)["ai_state"] == "handed", 10)
    p = phone(7); c = write(p, "Do you take credit cards?"); sql(f"UPDATE conversations SET last_inbound_at=now()-interval '25 hours' WHERE id={c}"); time.sleep(3); assert sql(f"SELECT count(*) FROM messages WHERE conversation_id={c} AND ai") == "0", "never after 24 hours"
    g = sql("SELECT id FROM ai_agents WHERE company_id=1 AND enabled ORDER BY id LIMIT 1"); api("admin", "POST", f"/ai/agents/{g}/try", {"messages": [{"me": True, "text": "Do you take credit cards?"}]})  # on the first days of a month nothing may be used yet, and a limit of 0 is none
    used = int(sql("SELECT count(*) FROM ai_runs WHERE company_id=1 AND error='' AND NOT own AND purpose NOT IN ('hear','speak','call') AND at>=date_trunc('month',now())"))
    api("super", "PUT", "/platform/ai/companies/1", {"on": True, "ai_price": None, "ai_month_limit": used})
    try:
        assert api("admin", "GET", "/ai/state")["code"] == "ai_limit"
        p = phone(8); c = write(p, "Do you take credit cards?"); wait("hand-over at the limit", lambda: conv(c)["ai_state"] == "handed", 10); assert "used up" in conv(c)["ai_reason"]
    finally: api("super", "PUT", "/platform/ai/companies/1", {"on": True, "ai_price": 2.5, "ai_month_limit": None})

def t_money():
    was = sql("SELECT billing_on||'|'||balance||'|'||credit_limit FROM companies WHERE id=1").split("|")
    sql("UPDATE companies SET billing_on=true,balance=4,credit_limit=0 WHERE id=1")
    try:
        t = lambda: api("admin", "POST", f"/ai/agents/{g}/try", {"messages": [{"me": True, "text": "Do you take credit cards?"}]}, ok=False)
        assert t()[0] == 200 and sql("SELECT balance::numeric(10,2) FROM companies WHERE id=1") == "1.50" and sql("SELECT kind||amount::numeric(10,2) FROM ledger ORDER BY id DESC LIMIT 1") == "ai-2.50"
        c, e = t(); assert c == 409 and e["error"]["code"] == "ai_balance", e
    finally: sql(f"UPDATE companies SET billing_on={was[0]},balance={was[1]},credit_limit={was[2]} WHERE id=1")
    api("super", "PUT", "/platform/ai/companies/1", {"on": True, "ai_price": None, "ai_month_limit": None})
    r = next(x for x in api("super", "GET", "/platform/ai/companies") if x["id"] == 1); assert r["cost"] > 0 and r["income"] >= 2.5, r

def t_draft():
    api("admin", "PATCH", f"/r/ai_agents/{g}", {"mode": "draft"}); p = "92355" + U; c = write(p, "Do you take credit cards?"); wait("a draft", lambda: "accepted" in conv(c)["ai_draft"], 10); assert sql(f"SELECT count(*) FROM messages WHERE conversation_id={c} AND direction='out'") == "0"
    api("bilal", "POST", f"/inbox/{c}/messages", {"text": "Yes, both."}); assert conv(c)["ai_draft"] == ""; api("admin", "PATCH", f"/r/ai_agents/{g}", {"mode": "answer"})

def t_rule_first():
    r = api("admin", "POST", "/r/chat_rules", {"name": "Hello " + U, "kind": "keyword", "words": ["credit cards"], "answer": "Welcome to our shop.", "after": "ai"})["id"]
    try: c = write(phone(11), "Do you take credit cards?"); assert "accepted" in answer(c, 1); assert "Welcome to our shop" in sql(f"SELECT string_agg(body,'|') FROM messages WHERE conversation_id={c}")
    finally: api("admin", "DELETE", f"/r/chat_rules/{r}")

def t_help():
    c = int(sql("SELECT max(id) FROM conversations WHERE company_id=1 AND kind='dm' AND ai_state<>'' "))
    do = lambda **k: api("bilal", "POST", f"/inbox/{c}/ai", k)
    assert do(do="draft")["text"] and do(do="summary")["text"].startswith("•"); assert do(do="translate", text="Salam", language="Urdu")["text"] == "[Urdu] Salam"; assert do(do="improve", text="yes we has it", style="formal")["text"] == "Yes we has it."
    assert api("bilal", "POST", f"/inbox/{c}/ai", {"do": "hack"}, ok=False)[0] == 400

def t_questions():
    q = next(x for x in api("admin", "GET", "/r/ai_questions")["rows"] if "elephant" in x["question"]); assert q["times"] >= 1
    r = api("admin", "POST", f"/ai/questions/{q['id']}/suggest", {}, ok=False); assert r[0] == 409, r
    api("admin", "POST", f"/ai/questions/{q['id']}/answer", {"question": "Can I rent an elephant?", "answer": "No, we only sell furniture, no elephants.", "folder": "Shop"})
    assert api("admin", "GET", f"/r/ai_questions/{q['id']}")["status"] == "answered"
    assert "only sell furniture" in api("admin", "POST", f"/ai/agents/{g}/try", {"messages": [{"me": True, "text": "Can I rent an elephant?"}]})["text"]

def t_apart():
    s = "SELECT set_config('app.company_id','2',false); SELECT count(*) FROM kb_chunks"
    for t in ("kb_sources", "kb_chunks", "ai_agents", "ai_questions", "ai_actions", "ai_runs"): assert sql(f"SELECT relrowsecurity FROM pg_class WHERE relname='{t}'") == "t", t
    assert api("other", "GET", f"/r/ai_agents/{g}", ok=False)[0] in (403, 404) if "other" in tokens else True

if __name__ == "__main__":
    bad = 0; only = sys.argv[1:]; ru = sql("SELECT coalesce(string_agg(id::text,','),'0') FROM chat_rules WHERE company_id=1 AND enabled"); sql("UPDATE chat_rules SET enabled=false WHERE company_id=1")
    for k, f in [(k, f) for k, f in list(globals().items()) if k.startswith("t_") and (not only or k[2:] in only)]:
        try: f(); print("PASS", k[2:], flush=True)
        except Exception as e:
            import traceback; bad += 1; print("FAIL", k[2:], type(e).__name__, str(e)[:500], traceback.extract_tb(e.__traceback__)[1].line[:150], flush=True)
    sql(f"UPDATE chat_rules SET enabled=true WHERE id IN ({ru})"); sys.exit(bad > 0)
