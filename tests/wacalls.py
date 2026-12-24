#!/usr/bin/env python3
"""WhatsApp calls with real SIP over TLS, SRTP and Opus. tests/world plays Meta. Needs tests/world/up.sh, metamock.py and the demo data."""
from live import *
import hashlib, hmac, traceback
PEER = "923331234567"
ACC = int(sql("SELECT id FROM meta_accounts WHERE company_id=1 AND channel='whatsapp' AND external_id='1000001'"))
Q = int(sql("SELECT id FROM queues WHERE company_id=1 ORDER BY id LIMIT 1"))
def mock(path, d=None): return json.loads(urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:9100" + path, json.dumps(d).encode() if d is not None else None, {"Content-Type": "application/json"})).read())
def line(**k): return api("admin", "PUT", f"/wa-calls/{ACC}", dict({"enabled": True, "dest_type": "queue", "dest_id": Q, "max_channels": 5, "show_button": True, "countries": [], "ask_back": True, "missed_text": "Sorry we missed your call."}, **k))
def row(): return next(r for r in api("admin", "GET", "/wa-calls")["rows"] if r["id"] == ACC)["line"]
seq = [int(time.time())]
def ring(does="stay", peer="+" + PEER, user="", name="", ref="", via=""):
    seq[0] += 1; w = f"wacid.T{seq[0]}"
    subprocess.run([ROOT + "/tests/world/wacall.sh", does, peer, w, user, name, ref] + ([via] if via else []), check=True); return w
def by(w, secs=20): return int(wait("the call " + w, lambda: sql(f"SELECT id FROM calls WHERE wacid='{w}'"), secs))
def event(field, value):
    pub, sec = sql(f"SELECT public_id FROM meta_accounts WHERE id={ACC}"), "dev-app-secret"
    v = {"messaging_product": "whatsapp", "metadata": {"phone_number_id": "1000001"}, **value}
    b = json.dumps({"object": "whatsapp_business_account", "entry": [{"id": "2000001", "changes": [{"field": field, "value": v}]}]}).encode()
    c, r = http_("POST", "/hooks/meta/" + pub, b, {"X-Hub-Signature-256": "sha256=" + hmac.new(sec.encode(), b, hashlib.sha256).hexdigest()}); assert c == 200, (c, r)
def chat(conv): return json.loads(sql(f"SELECT coalesce(json_agg(m ORDER BY id),'[]') FROM messages m WHERE conversation_id={conv}"))
def has(t, x): assert t, x

def t_answer():
    "A customer presses call in WhatsApp, waits in the queue, an agent answers, the call moves to a colleague, and the chat keeps it"
    line(); state("bilal", "available"); sql(f"UPDATE conversations SET peer_user='' WHERE account_id={ACC} AND peer_id='{PEER}'")
    w = ring("stay", user="PK.555000111", name="ali.k", ref="sofa-page"); n = by(w); v = status(n, "talking", 30)
    assert v["via"] == "whatsapp" and v["conversation_id"] and v["name"], v
    time.sleep(3); state("ayesha", "available"); act("bilal", n, "transfer", type="extension", id=int(sql("SELECT id FROM extensions WHERE company_id=1 AND number='102'")))
    wait("ayesha to have it", lambda: (x := view(n)) and x["status"] == "talking" and x["user_id"] == agent("ayesha")["user_id"], 20); time.sleep(3)
    act("ayesha", n, "hangup"); r = ended(n)
    assert r["result"] == "answered" and r["via"] == "whatsapp" and r["wa_ref"] == "sofa-page" and r["contact_id"] and r["trunk_id"], r
    m = wait("the call in the chat", lambda: [x for x in chat(r["conversation_id"]) if x["external_id"] == f"call:{n}"])[0]
    assert m["kind"] == "call" and m["direction"] == "in" and m["media"]["answered"] and m["media"]["seconds"] >= 5, m
    rec = wait("a recording", lambda: sql(f"SELECT id FROM recordings WHERE call_id={n} LIMIT 1")); a = api("admin", "GET", f"/recordings/{rec}/audio")
    b = [abs(int.from_bytes(a[i:i+2], "little", signed=True)) for i in range(44, len(a) - 1, 2)]; assert max(b) > 2000, "the recording is silent"
    codec = sql(f"SELECT 1 FROM cel WHERE linkedid='{r['linkedid']}' AND channame LIKE 'PJSIP/922135550100-%' LIMIT 1"); assert codec
    assert sql(f"SELECT peer_user FROM conversations WHERE id={r['conversation_id']}") == "PK.555000111"
    # Meta's own notice comes later and changes nothing
    c = sql("SELECT count(*) FROM calls"); event("calls", {"calls": [{"id": w, "from": PEER, "to": "922135550100", "event": "terminate", "direction": "USER_INITIATED", "status": "COMPLETED", "timestamp": str(int(time.time()))}]})
    time.sleep(1); assert sql("SELECT count(*) FROM calls") == c
    q = sql(f"SELECT count(*) FROM call_events WHERE call_id={n}"); print("   ", events(n))

def t_missed():
    "Nobody answers: the chat shows a missed call, becomes unread, and the customer gets one text"
    quiet(); line(); sql(f"DELETE FROM conversations WHERE account_id={ACC} AND peer_id='923339990001'")
    w = ring("short", "+923339990001", name="New Person"); n = by(w); r = ended(n, 30); assert r["result"] in ("abandoned", "missed", "no_answer"), r
    c = r["conversation_id"]; m = wait("the text", lambda: (x := chat(c)) and len(x) >= 2 and x)
    assert m[0]["kind"] == "call" and not m[0]["media"]["answered"] and m[1]["body"] == "Sorry we missed your call.", m
    s = json.loads(sql(f"SELECT row_to_json(v) FROM conversations v WHERE id={c}")); assert s["unread"] >= 1 and s["status"] == "open" and s["last_inbound_at"], s
    n = by(ring("short", "+923339990001")); ended(n, 30); time.sleep(1.5); x = chat(c); assert [k["kind"] for k in x] == ["call", "text", "call"], x

def t_hidden():
    "Someone who hides the number: the call shows the WhatsApp name and lands in the right chat"
    n = by(ring("short", "PK.98765432100", "PK.98765432100", "sana.reads")); r = ended(n, 30)
    assert r["from_number"] == "@sana.reads" and sql(f"SELECT peer_id FROM conversations WHERE id={r['conversation_id']}") == "PK.98765432100", r

def t_stranger():
    "Somebody else on the internet who pretends to be Meta gets no call through"
    a = last_id(); w = ring("stay", via="wa-stranger/sip:+922135550100@phone.switchyard.test:5061^3Btransport=tls".replace("^3B", ";")); time.sleep(5); assert last_id() == a

def t_full():
    "More calls than allowed hear busy. Meta tells us about them, and they show as missed"
    line(max_channels=1); w = ring("stay"); n = by(w); a = last_id(); w2 = ring("stay", "+923339990002"); time.sleep(4); assert last_id() == a
    event("calls", {"contacts": [{"wa_id": "923339990002", "profile": {"name": "Second Caller"}}], "calls": [{"id": w2, "from": "923339990002", "to": "922135550100", "event": "terminate", "direction": "USER_INITIATED", "status": "FAILED", "timestamp": str(int(time.time()))}]})
    m = by(w2); r = call_row(m); assert r["result"] == "not_reached" and r["conversation_id"], r
    api("admin", "POST", f"/calls/{n}/act", {"op": "hangup"}); ended(n); line()

def conv(peer=PEER): return int(sql(f"SELECT id FROM conversations WHERE account_id={ACC} AND kind='dm' AND peer_id='{peer}'"))
def reply(peer, response, **k): event("messages", {"contacts": [{"wa_id": peer, "profile": {"name": "Ali Khan"}}], "messages": [{"from": peer, "id": f"wamid.P{time.time_ns()}", "timestamp": str(int(time.time())), "type": "interactive", "interactive": {"type": "call_permission_reply", "call_permission_reply": {"response": response, "response_source": "user_action", **k}}}]})
def t_out():
    "We call back over WhatsApp: only after the customer allowed it"
    quiet(); line(); c = conv(); mock("/_permit", {PEER: "no_permission"}); s = api("bilal", "GET", f"/wa-chat/{c}/call"); assert s["on"] and not s["permission"]["can_call"] and s["permission"]["can_ask"] and s["open"], s
    code, r = api("bilal", "POST", "/desk/dial", {"conversation_id": c}, ok=False); assert code == 409 and "Ask for permission" in json.dumps(r), r
    api("bilal", "POST", f"/wa-chat/{c}/call/ask", {"text": "May we call you about your sofa?"})
    b = [x["body"] for x in mock("/_log") if x["path"] == "1000001/messages"][-1]; assert b["interactive"]["type"] == "call_permission_request" and b["to"] == PEER, b
    assert api("bilal", "GET", f"/wa-chat/{c}/call")["permission"]["status"] == "asked"
    reply(PEER, "accept", is_permanent=False, expiration_timestamp=int(time.time()) + 7 * 86400); mock("/_permit", {PEER: "temporary"})
    wait("the answer", lambda: sql(f"SELECT status FROM wa_permissions WHERE account_id={ACC} AND peer='{PEER}'") == "temporary"); assert chat(c)[-1]["kind"] == "call_answer", chat(c)[-1]
    a = last_id(); api("bilal", "POST", "/desk/dial", {"conversation_id": c}); n = new_call(a); v = status(n, "talking", 25); assert v["via"] == "whatsapp" and v["direction"] == "outbound", v
    time.sleep(3); act("bilal", n, "hangup"); r = ended(n); assert r["result"] == "answered" and r["to_number"] == PEER and r["via"] == "whatsapp", r
    m = wait("the call in the chat", lambda: [x for x in chat(c) if x["external_id"] == f"call:{n}"])[0]; assert m["direction"] == "out" and m["media"]["answered"], m
    assert finding_ok(r)

def finding_ok(r): return sql(f"SELECT name FROM trunks WHERE id={r['trunk_id']}") == "WhatsApp +922135550100"
def t_declined():
    "The customer declines or does not allow calls: the agent reads why"
    quiet(); line()
    for tail, want in (("41", "declined"), ("40", "not_allowed")):
        p = "9233355500" + tail; event("messages", {"contacts": [{"wa_id": p, "profile": {"name": "Person " + tail}}], "messages": [{"from": p, "id": f"wamid.D{time.time_ns()}", "timestamp": "1", "type": "text", "text": {"body": "hello"}}]})
        mock("/_permit", {p: "permanent"}); c = int(wait("the chat", lambda: sql(f"SELECT id FROM conversations WHERE account_id={ACC} AND peer_id='{p}'"))); a = last_id()
        api("bilal", "POST", "/desk/dial", {"conversation_id": c}); n = new_call(a); r = ended(n, 30); assert r["result"] == want, r
        m = wait("the entry", lambda: [x for x in chat(c) if x["external_id"] == f"call:{n}"])[0]; assert not m["media"]["answered"], m
        time.sleep(1)
    assert sql(f"SELECT unanswered FROM wa_permissions WHERE account_id={ACC} AND peer='923335550041'") == "1"

def t_settings():
    "Hours, countries, voicemail and switching off reach Meta and Asterisk"
    h = int(sql("SELECT id FROM schedules WHERE company_id=1 ORDER BY id LIMIT 1")); old = sql(f"SELECT weekly FROM schedules WHERE id={h}"), sql(f"SELECT holidays FROM schedules WHERE id={h}")
    sql(f"""UPDATE schedules SET weekly='{{"1":[["09:00","13:00"],["14:00","18:00"]],"5":[["22:00","06:00"]]}}',holidays='["12-25","2020-01-01"]' WHERE id={h}""")
    line(schedule_id=h, countries=["pk", "AE"], voicemail=True, voicemail_text="BUSY", voicemail_lang="en", voicemail_secs=20, show_button=False)
    c = [x["body"]["calling"] for x in mock("/_log") if x["path"] == "1000001/settings" and x["method"] == "POST"][-1]; w = c["call_hours"]["weekly_operating_hours"]
    assert {(x["day_of_week"], x["open_time"], x["close_time"]) for x in w} == {("MONDAY", "0900", "1300"), ("MONDAY", "1400", "1800"), ("FRIDAY", "2200", "2359"), ("SATURDAY", "0000", "0600")}, w
    assert len(c["call_hours"]["holiday_schedule"]) == 1 and c["call_icons"]["restrict_to_user_countries"] == ["PK", "AE"] and c["call_icon_visibility"] == "DISABLE_ALL" and c["voicemail"]["audio"]["default"]["announcement_preset"] == "BUSY", c
    sql(f"UPDATE schedules SET weekly='{old[0]}',holidays='{old[1]}' WHERE id={h}")
    for bad in ({"dest_type": "queue", "dest_id": 999999}, {"max_channels": 0}, {"countries": ["Pakistan"]}, {"dest_id": None}):
        try: line(**bad); raise SystemExit("accepted " + str(bad))
        except ApiError: pass
    line(enabled=False); assert row()["state"] == "off" and sql("SELECT count(*) FROM ps_endpoints WHERE id='922135550100'") == "0"
    a = last_id(); ring(); time.sleep(3); assert last_id() == a; line(); assert row()["state"] == "on"

def t_messages():
    "A button that calls us, a template that asks for permission, a link that starts a call"
    line(); c = conv(); api("bilal", "POST", f"/inbox/{c}/messages", {"text": "Talk to us about the oak table", "call_text": "Call us now", "call_ref": "oak"})
    b = [x["body"] for x in mock("/_log") if x["path"] == "1000001/messages"][-1]["interactive"]; assert b["type"] == "voice_call" and b["action"]["parameters"] == {"display_text": "Call us now", "ttl_minutes": 10080, "payload": "oak"}, b
    sql("DELETE FROM short_links WHERE name='Call test'"); l = api("admin", "POST", "/r/chat_links", {"name": "Call test", "account_id": ACC, "opens": "call"}); code = sql(f"SELECT code FROM short_links WHERE id={l['id']}")
    class No(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, *a): return None
    try: urllib.request.build_opener(No).open(BASE + "/l/" + code)
    except urllib.error.HTTPError as e: to = e.headers["Location"]
    assert to == f"https://wa.me/call/922135550100?biz_payload={code}", to
    n = by(ring("short", "+923339990003", name="From Link", ref=code)); r = ended(n, 30); assert sql(f"SELECT calls FROM short_links WHERE id={l['id']}") == "1" and sql(f"SELECT link_id FROM conversations WHERE id={r['conversation_id']}") == str(l["id"])
    t = api("admin", "POST", "/r/wa_templates", {"account_id": ACC, "name": f"may_we_call_{int(time.time())}", "language": "en_US", "category": "UTILITY", "body": "Hello {{1}}, may we call you about your order?", "examples": ["Ali"], "buttons": [{"type": "CALL_PERMISSION", "text": "Allow calls"}]}); api("admin", "POST", f'/meta/templates/{t["id"]}/submit')
    comps = [x["body"] for x in mock("/_log") if x["path"].endswith("message_templates") and x["method"] == "POST"][-1]["components"]; assert {"type": "call_permission_request"} in comps, comps
    sql(f"UPDATE wa_templates SET status='APPROVED' WHERE id={t['id']}"); line(permission_template_id=t["id"]); p = conv("923339990001"); sql(f"UPDATE conversations SET last_inbound_at=now()-interval '3 days' WHERE id={p}")
    api("bilal", "POST", f"/wa-chat/{p}/call/ask", {}); m = chat(p)[-1]; assert m["kind"] == "template" and "may we call" in m["body"], m

def t_report():
    "The report counts them, and nobody without the modules sees anything"
    r = api("admin", "GET", "/reports/whatsapp-calls?range=7d"); t = r["totals"]; assert t["inbound"] >= 5 and t["answered"] >= 1 and t["missed"] >= 3 and t["out_answered"] >= 1 and r["rows"][0]["name"].startswith("WhatsApp"), t
    assert api("admin", "GET", "/calls?via=whatsapp")["total"] >= 5
    menu = {m["key"] for m in api("admin", "GET", "/me")["menu"]}; assert {"wa-calls", "call-permissions", "r-wa-calls"} <= menu
    mods = api("super", "GET", "/r/companies/1")["modules"]; api("super", "PATCH", "/r/companies/1", {"modules": [m for m in mods if m != "calls"]}); tokens.clear()
    try:
        time.sleep(1.2); menu = {m["key"] for m in api("admin", "GET", "/me")["menu"]}; assert "wa-calls" not in menu; c, _ = api("admin", "GET", "/wa-calls", ok=False); assert c in (403, 409), c
        a = last_id(); ring(); time.sleep(3); assert last_id() == a
    finally: api("super", "PATCH", "/r/companies/1", {"modules": mods}); tokens.clear()
    assert finding(health(), "watls")["level"] == "ok"

if __name__ == "__main__":
    G = globals(); names = sys.argv[1:] or [k[2:] for k in ("t_answer", "t_missed", "t_hidden", "t_stranger", "t_full", "t_out", "t_declined", "t_settings", "t_messages", "t_report")]
    setup(); bad = 0
    for n in names:
        t = time.time()
        try: G["t_" + n](); print(f"PASS {n:10} {time.time()-t:5.1f}s  {G['t_' + n].__doc__}", flush=True)
        except Exception as e: bad += 1; print(f"FAIL {n:10} line {traceback.extract_tb(e.__traceback__)[1].lineno} {type(e).__name__}: {str(e)[:500]}", flush=True)
    quiet()
    if "keep" not in sys.argv:
        for e in api("admin", "GET", "/r/extensions")["rows"]:
            if e["number"] in AG.values(): api("admin", "PATCH", f"/r/extensions/{e['id']}", {"kind": "webrtc"})
    sys.exit(bad > 0)
