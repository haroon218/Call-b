#!/usr/bin/env python3
"""The AI on the phone, with real calls and real sound. Needs tests/world/up.sh, tests/aimock.py on :9200 and tests/metamock.py on :9100."""
import json, os, re, subprocess, sys, time, urllib.request, wave, array
from live import ROOT, api, act, setup, call_in, call_row, ended, last_id, new_call, quiet, sql, state, status, view, wait, world
from ai import U, aim
from ready import ai_ready
from providers import OKEY, P, B, refused
from voice import oai, speech
HEARD = ROOT + "/run/world/heard"; NUM = "922135550199"; g = {}
def raw(): return json.loads(urllib.request.urlopen("http://127.0.0.1:9200/_log").read())
def q(s): r = sql(s); return json.loads(r) if r else None
def ai_call(n): return q(f"SELECT row_to_json(x) FROM ai_calls x WHERE call_id={n} ORDER BY id DESC LIMIT 1")
def lines(n): return q(f"SELECT coalesce(json_agg(l ORDER BY l.id),'[]') FROM ai_call_lines l JOIN ai_calls c ON c.id=l.ai_call_id WHERE c.call_id={n}") or []
def said(n, who="ai"): return [l["text"] for l in lines(n) if l["who"] == who]
def hears(n, text, k=1, secs=25):
    try: return wait(text, lambda: len(l := [x for x in said(n) if text.lower() in x.lower()]) >= k and l[-1], secs)
    except AssertionError: raise AssertionError(f"the AI did not say '{text}': {[(l['who'], l['text']) for l in lines(n)]}") from None

class Caller:
    """Somebody on the outside phone network. They say what the test tells them."""
    def __init__(self, number=NUM, phone=None, does="guided"):
        self.old = {l.split("!")[0] for l in world("core show channels concise").splitlines()}; n = last_id()
        if number: call_in(number, does, phone or f"92333{U}"); self.id = new_call(n)
        self.find()
    def find(self):
        def chan(): return next((l.split("!") for l in world("core show channels concise").splitlines() if l.startswith("PJSIP/") and l.split("!")[0] not in self.old and l.split("!")[4] == "Up"), None)
        c = wait("the caller's channel", chan, 40); self.chan, self.uid = c[0], c[13]
    def go(self, ext): assert "redirected" in world(f"channel redirect {self.chan} caller,{ext},1"), ext
    def say(self, text, heard=None, hum=False):
        aim("/_say", {"text": [text if heard is None else heard]}); f = f"{HEARD}/{abs(hash(text)) % 10**9}"
        w = subprocess.run(["espeak-ng", "-s", "160", "-a", "150", "--stdout", text], capture_output=True).stdout
        subprocess.run(["ffmpeg", "-y", "-v", "error", "-i", "-", "-ar", "8000", "-ac", "1", f + ".wav"], input=w, check=True)
        self.go("say" + os.path.basename(f))
    def keys(self, k): self.go("key" + k)
    def hangup(self): world(f"channel request hangup {self.chan}")
    def loud(self):
        """Loudness of what this person heard, one number for each 100 ms."""
        with open(f"{HEARD}/{self.uid}.wav", "rb") as f: b = f.read()[44:]
        a = array.array("h", b[:len(b) // 2 * 2]); return [int((sum(x * x for x in a[i:i + 800]) / 800) ** .5) for i in range(0, len(a) - 800, 800)]
def agent(**k): return api("admin", "POST" if "id" not in k else "PATCH", "/r/phone_agents" + (f"/{k.pop('id')}" if "id" in k else ""), k)

def t_setup():
    sql("DELETE FROM kb_sources WHERE company_id=1 AND title='Delivery and returns'") # of tests/ai.py, the stand-in would answer from it
    sql("UPDATE chat_services SET enabled=true WHERE company_id=1 AND name IN ('Order','Showroom visit'); UPDATE companies SET balance=5000,ai_phone_price=NULL WHERE id=1; DELETE FROM ai_providers WHERE kind='custom' AND base_url LIKE 'http://127.0.0.1%'; DELETE FROM numbers WHERE number='" + NUM + "'; DELETE FROM ai_agents WHERE company_id=1 AND name NOT IN ('Noor','Zoya'); DELETE FROM kb_sources WHERE company_id=1 AND title='Return time'"); ai_ready()
    p = api("super", "POST", P("providers"), {"name": "Phone voices " + U, "kind": "custom", "base_url": B, "key": OKEY})["id"]; g["p"] = p
    ear, say = speech(p, "ear-dev", "hear", input=2, output=4), speech(p, "say-dev", "speak", voice="coral", unit=15)
    api("super", "PUT", "/platform/ai", {"hear_id": ear, "speak_id": say, "voice_price": 0.5, "phone_price": 3})
    api("admin", "POST", "/r/kb_sources", {"kind": "qa", "title": "Return time", "content": "Furniture comes back for free within fourteen days.", "folder": "Shop"})
    refused("person_id", "admin", "POST", "/r/phone_agents", {"name": "Bad", "person_type": "queue", "person_id": 99999})
    refused("number", "admin", "POST", "/r/phone_agents", {"name": "Bad", "number": "101", "person_type": "queue", "person_id": 1})
    g["a"] = agent(name="Sara", enabled=True, intro="Welcome to {{company}}. How can I help you?", person_type="queue", person_id=1, number="700", language="English")["id"]
    assert all(x["name"] == "Noor" for x in api("admin", "GET", "/r/ai_agents")["rows"]), "phone agents are not chat agents"
    api("admin", "POST", "/r/numbers", {"number": NUM, "label": "AI line", "trunk_id": int(sql("SELECT trunk_id FROM numbers WHERE company_id=1 AND trunk_id IS NOT NULL LIMIT 1")), "dest_type": "ai", "dest_id": g["a"], "enabled": True})
    n = sql(f"SELECT id FROM numbers WHERE number='{NUM}'"); other = agent(name="Other", person_type="queue", person_id=1)["id"]
    api("admin", "PATCH", f"/r/numbers/{n}", {"dest_id": other}); assert sql(f"SELECT dest_type||dest_id FROM numbers WHERE id={n}") == f"ai{other}", "only the target changes"
    refused("dest_id", "admin", "PATCH", f"/r/numbers/{n}", {"dest_id": 99999}); refused("dest_id", "admin", "PATCH", f"/r/numbers/{n}", {"dest_type": "queue", "dest_id": None})
    assert api("admin", "DELETE", f"/r/phone_agents/{other}", ok=False)[0] == 409; refused("person_id", "admin", "PATCH", f"/r/phone_agents/{other}", {"person_id": 99999})
    api("admin", "PATCH", f"/r/numbers/{n}", {"dest_id": g["a"]}); api("admin", "DELETE", f"/r/phone_agents/{other}")
    assert all(c["ok"] for c in api("admin", "GET", "/phone-agents/state")["checks"]); quiet()

def t_talks():
    c = Caller(); v = status(c.id, "ai"); assert "Sara" in json.dumps(v), v
    hears(c.id, "Welcome to"); assert "How can I help you" in said(c.id)[0]
    c.say("What is the return time of furniture?"); a = hears(c.id, "fourteen days"); l = lines(c.id); assert l[1]["who"] == "caller" and 0 < [x for x in l if x["who"] == "ai"][-1]["ms"] < 5000, l
    live = api("bilal", "GET", "/ai-calls/live"); assert live[0]["call_id"] == c.id and "fourteen" in json.dumps(live[0]["lines"]), live
    c.say("Thank you, goodbye."); r = ended(c.id); assert hears(c.id, "Goodbye")
    x = wait("the note", lambda: (x := ai_call(c.id)) and x["topic"] and x); assert x["outcome"] == "done" and x["mood"] == "happy" and x["questions"] == 2 and x["summary"], x
    assert x["price"] == 3 * -(-x["seconds"] // 60) and x["cost"] > 0, x
    assert sql(f"SELECT amount::float8 FROM ledger WHERE reference='AI call {x['id']}'") == str(-int(x["price"])) and sql(f"SELECT count(*) FROM ai_runs WHERE call_id={c.id} AND price>0") == "0", "one price for all"
    s = [r for r in api("admin", "GET", "/call-texts?q=furniture")["rows"] if r["id"] == c.id]; assert s and s[0]["lines"], "the call search finds what was said with the AI"
    t = api("admin", "GET", f"/calls/{c.id}/text")["lines"]; assert [x["who"] for x in t[:2]] == ["ai", "customer"], t
    assert max(c.loud()) > 500, "the caller hears the voice"; print("  answer after", x["wait_ms"], "ms;", r["result"], r["status"])

def t_pause():
    "The recording of a call with the AI can be paused as well"
    c = Caller(); status(c.id, "ai"); hears(c.id, "Welcome to"); api("bilal", "POST", f"/calls/{c.id}/act", {"op": "rec_pause"}); time.sleep(2.5); api("bilal", "POST", f"/calls/{c.id}/act", {"op": "rec_resume"}); time.sleep(1); c.hangup(); ended(c.id)
    r = wait("the recording", lambda: q(f"SELECT row_to_json(r) FROM recordings r WHERE call_id={c.id}")); assert len(r["gaps"]) == 1 and 2 <= r["gaps"][0][1] - r["gaps"][0][0] <= 4, r

def t_interrupt():
    c = Caller(); hears(c.id, "Welcome to"); c.say("Please tell me a story."); wait("the story", lambda: said(c.id, "caller"))
    time.sleep(4.5); c.say("Stop. What is the return time of furniture?"); hears(c.id, "fourteen days"); s = next(l for l in lines(c.id) if "Once upon" in l["text"]); assert s["cut"] and "many years" not in s["text"], s
    m = json.dumps(raw()[-1]["body"]["messages"]); assert "interrupted you here" in m, m[-900:]
    c.say("Please tell me a story."); wait("the story", lambda: len(said(c.id, "caller")) == 3); time.sleep(3.5); c.say("Uhm", heard="Hmm."); hears(c.id, "many years"); assert len(said(c.id, "caller")) == 3, "a hum does not stop the AI"
    c.hangup(); ended(c.id); x = wait("the end", lambda: (x := ai_call(c.id)) and x["topic"] and x); assert x["outcome"] == "left" and x["cuts"] == 1, x

def t_person():
    state("ayesha", "available"); c = Caller(); hears(c.id, "Welcome to"); c.say("I want to talk to a person."); hears(c.id, "connect you")
    v = wait("ringing", lambda: (v := view(c.id)) and v["status"] in ("queued", "ringing", "talking", "connected") and v); assert "person" in (v.get("note") or ""), v
    assert ai_call(c.id)["outcome"] == "person"; c.hangup(); ended(c.id)
    c = Caller(); hears(c.id, "Welcome to"); c.keys("0"); wait("the queue", lambda: (x := ai_call(c.id)) and x["outcome"] == "person"); assert "pressed 0" in ai_call(c.id)["reason"]; c.hangup(); ended(c.id)

def t_quiet():
    c = Caller(); hears(c.id, "Welcome to"); hears(c.id, "still there", secs=20); hears(c.id, "hang up", secs=20); ended(c.id); assert wait("end", lambda: (x := ai_call(c.id)) and x["outcome"]) == "done"
    assert "nothing" in ai_call(c.id)["reason"]

def go(**k): agent(id=g["a"], **k)
def tool(n, name): return [l["text"] for l in lines(n) if l["who"] == "tool" and l["text"].startswith(name + ":")]
def t_order():
    ph = f"92335{U}"; sql("DELETE FROM chat_orders WHERE call_id IS NOT NULL AND company_id=1"); go(service_ids=[int(x) for x in sql("SELECT id FROM chat_services WHERE company_id=1 AND name IN ('Order','Showroom visit')").split()], shop_ids=[])
    c = Caller(phone=ph); hears(c.id, "Welcome to"); c.say("I would like to buy a lamp for my home please.", heard=f"1 x Arc floor lamp\nName: Rabia Sheikh, Phone: +{ph}, Address: 12 Canal Road, City: Lahore, Payment: Cash on delivery")
    a = hears(c.id, "Is that right", secs=50); assert "18,500" in a or "18500" in a, a; assert not sql(f"SELECT id FROM chat_orders WHERE call_id={c.id}"), "nothing before the yes"
    m = json.dumps(raw()[-1]["body"]); assert "confirm_request" in m and "Say this in short words" in m
    b = len(said(c.id)); c.say("Yes, please."); wait("the order", lambda: sql(f"SELECT id FROM chat_orders WHERE call_id={c.id}")); o = q(f"SELECT row_to_json(o) FROM chat_orders o WHERE call_id={c.id}"); assert o["phone"] == ph and o["amount"] >= 18500, o
    wait("the AI to tell it", lambda: len(said(c.id)) > b, 25); print("  told:", said(c.id)[-1][:160])
    c.say("Thank you, goodbye."); ended(c.id); r = call_row(c.id); assert r["contact_id"] and sql(f"SELECT name FROM contacts WHERE id={r['contact_id']}") == "Rabia Sheikh", r
    d = api("admin", "GET", f"/ai-calls/{ai_call(c.id)['id']}"); assert d["orders"][0]["id"] == o["id"] and d["recordings"], d
    # calls again: who is it?
    go(check_caller="ask"); c = Caller(phone=ph); hears(c.id, "Welcome to"); c.say("Where is my order?"); wait("a refusal", lambda: "not proven" in " ".join(tool(c.id, "my_requests"))); time.sleep(4)
    assert "Rabia" not in json.dumps(raw()[-1]["body"]["messages"]), "nothing about the caller before the proof"
    c.say("My order number is C999999"); wait("no", lambda: "does not belong" in " ".join(tool(c.id, "verify_caller"))); time.sleep(4)
    c.say(f"My order number is C{o['id']}"); wait("yes", lambda: "It is right" in " ".join(tool(c.id, "verify_caller"))); time.sleep(3); c.say("Where is my order?"); wait("the order", lambda: "lamp" in tool(c.id, "my_requests")[-1].lower()); c.hangup(); ended(c.id); go(check_caller="number")

def t_booking():
    go(service_ids=[2]); c = Caller(phone=f"92336{U}"); hears(c.id, "Welcome to"); day = sql("SELECT (now()+interval '1 day')::date"); c.say("What is free tomorrow?", heard=f"what is free on {day}"); a = tool_wait(c, "free_times")
    t = re.search(r"\d\d:\d\d", a); 
    if not t: print("  no times on", day, a[:120]); c.hangup(); ended(c.id); return
    time.sleep(3); c.say("I take the first one.", heard=f"Name: Ali Raza, Phone: +92336{U}, Day: {day}, Time: {t[0]}"); hears(c.id, "Is that right", secs=50); c.say("Yes."); wait("the booking", lambda: sql(f"SELECT id FROM chat_orders WHERE call_id={c.id} AND kind='booking'")); c.hangup(); ended(c.id)
def tool_wait(c, name): return wait(name, lambda: next((l["text"] for l in lines(c.id) if l["who"] == "tool" and l["text"].startswith(name)), None))

def t_confirm():
    "The AI makes the call that confirms an order of a shop"
    from live import order
    tpl = sql("SELECT id FROM robocall_templates WHERE company_id=1 AND is_default"); api("admin", "PATCH", f"/r/robocall_templates/{tpl}", {"ai_agent_id": g["a"]}); k = api("admin", "POST", "/r/api_keys", {"name": "phone ai", "scopes": ["orders"]})["key"]; risky = "UPDATE order_paths SET active=%s WHERE company_id=1 AND name='High risk'"; sql(risky % "false")  # many orders of one number would use another script
    try:
        for word, want in (("confirm", "confirmed"), ("change", "change_requested")):
            x = f"AI{int(time.time())}"; old = {l.split("!")[0] for l in world("core show channels concise").splitlines()}; n = last_id()
            go(intro="Hello {{name}}, this is {{company}}. It is about your order."); order("0300 5551048", k, x); i = new_call(n, "direction='outbound'", 60)
            c = Caller.__new__(Caller); c.old = old; c.id = i; c.find(); a = hears(i, "about your order"); assert "Hello Test Person" in a, a; assert ai_call(i)["task"].startswith("Order")
            c.say(f"Yes, {word} it please."); wait(want, lambda: sql(f"SELECT status FROM orders WHERE external_id='{x}'") == want); hears(i, "that is noted"); r = ended(i); y = wait("the end", lambda: (y := ai_call(i)) and y["outcome"] and y); assert y["outcome"] == "done" and "Order" in y["reason"], y
        # the AI cannot, so the usual keys do it
        go(enabled=False); x = f"AI{int(time.time())}"; order("0300 5551043", k, x); wait("confirmed by key", lambda: sql(f"SELECT status FROM orders WHERE external_id='{x}'") == "confirmed", 60)
    finally: sql(risky % "true"); api("admin", "PATCH", f"/r/robocall_templates/{tpl}", {"ai_agent_id": None}); go(enabled=True, intro="Welcome to {{company}}. How can I help you?")

def t_flow():
    d0 = api("admin", "GET", f"/r/flows/{api('admin', 'GET', '/r/flows')['rows'][0]['id']}")["draft"]; e0 = d0["edges"][0]
    mk = lambda a, p, b: {k: {"source": a, "from": a, "sourceHandle": p, "port": p, "out": p, "target": b, "to": b}.get(k, a + p) for k in e0}
    n0 = d0["nodes"][0]; nd = lambda i, t, **d: {k: {"id": i, "type": t, "x": 0, "y": 0, "data": d}.get(k) for k in n0} | {"data": d}
    j = {"nodes": [nd("s", "start"), nd("a", "ai", agent_id=g["a"]), nd("w", "say", text="The end of the menu."), nd("h", "hangup")], "edges": [mk("s", "next", "a"), mk("a", "done", "h"), mk("a", "fail", "w"), mk("w", "next", "h")]}
    r = api("admin", "POST", "/flows/check", j); assert not r["problems"], r
    fl = api("admin", "POST", "/r/flows", {"name": "ai flow " + U, "draft": j})["id"]; api("admin", "POST", f"/flows/{fl}/publish"); num = int(sql(f"SELECT id FROM numbers WHERE number='{NUM}'")); api("admin", "PATCH", f"/r/numbers/{num}", {"dest_type": "flow", "dest_id": fl})
    try:
        c = Caller(); hears(c.id, "Welcome to"); c.say("I want a person"); wait("the queue", lambda: "queued" in (sql(f"SELECT string_agg(type,' ') FROM call_events WHERE call_id={c.id}"))); c.hangup(); ended(c.id)
        c = Caller(); hears(c.id, "Welcome to"); c.say("goodbye"); r = ended(c.id); assert r["result"] in ("ai", "answered", "ivr"), r
    finally: api("admin", "PATCH", f"/r/numbers/{num}", {"dest_type": "ai", "dest_id": g["a"]}); api("admin", "DELETE", f"/r/flows/{fl}")

def t_nobody():
    "Nobody in the queue answers, so the AI does. When it hands over again, the queue does not send the caller back"
    num = int(sql(f"SELECT id FROM numbers WHERE number='{NUM}'")); qid = api("admin", "POST", "/r/queues", {"name": "Late " + U, "max_wait_seconds": 10, "enabled": True, "else_ai_id": g["a"]})["id"]; api("admin", "PATCH", f"/r/numbers/{num}", {"dest_type": "queue", "dest_id": qid})
    try: c = Caller(); hears(c.id, "Welcome to", secs=60); c.hangup(); ended(c.id)
    finally: api("admin", "PATCH", f"/r/numbers/{num}", {"dest_type": "ai", "dest_id": g["a"]}); api("admin", "DELETE", f"/r/queues/{qid}")

def t_broken():
    go(enabled=False); c = Caller(); wait("the queue", lambda: "queued" in (sql(f"SELECT string_agg(type,' ') FROM call_events WHERE call_id={c.id}") or "")); assert not ai_call(c.id); c.hangup(); ended(c.id); go(enabled=True)
    # the model fails in the middle of the talk: the caller is not left alone
    c = Caller(); hears(c.id, "Welcome to"); aim("/_next", {"status": 529, "times": 8}); c.say("What is the return time?"); wait("the queue", lambda: "queued" in (sql(f"SELECT string_agg(type,' ') FROM call_events WHERE call_id={c.id}")), 45); assert ai_call(c.id)["outcome"] == "fail", ai_call(c.id); c.hangup(); ended(c.id); aim("/_next", {"times": 0})
    # no money, no AI
    sql("UPDATE companies SET balance=1,credit_limit=0 WHERE id=1"); time.sleep(.5); c = Caller(); wait("the queue", lambda: "queued" in (sql(f"SELECT string_agg(type,' ') FROM call_events WHERE call_id={c.id}") or "")); c.hangup(); ended(c.id); s = api("admin", "GET", "/phone-agents/state"); assert not next(x for x in s["checks"] if x["key"] == "balance")["ok"], s
    sql("UPDATE companies SET balance=5000 WHERE id=1")
    # two calls at once, one place
    go(max_calls=1); a = Caller(phone="923331110001"); hears(a.id, "Welcome to"); b = Caller(phone="923331110002"); wait("the queue", lambda: "queued" in (sql(f"SELECT string_agg(type,' ') FROM call_events WHERE call_id={b.id}") or "")); b.hangup(); a.hangup(); ended(a.id); ended(b.id); go(max_calls=5)

def t_colleague():
    setup(); quiet()
    a = last_id(); r = api("bilal", "POST", "/desk/dial", {"number": "700"}, ok=False)
    if r[0] != 200: print("  dial:", r)
    n = new_call(a); hears(n, "Welcome to", secs=40); assert view(n)["status"] == "ai"; api("admin", "POST", f"/calls/{n}/act", {"op": "hangup"}); ended(n); assert ai_call(n)["direction"] == "internal"

def t_whatsapp():
    from wacalls import ACC, PEER, line, ring, by, api as _
    line(dest_type="ai", dest_id=g["a"])
    try: w = ring("stay", name="Zahid"); n = by(w); hears(n, "Welcome to", secs=40); x = ai_call(n); assert x["conversation_id"] == call_row(n)["conversation_id"] and sql(f"SELECT kind FROM conversations WHERE id={x['conversation_id']}") == "dm", x; api("admin", "POST", f"/calls/{n}/act", {"op": "hangup"}); ended(n)
    finally: line()

def t_voices():
    "Deepgram listens and ElevenLabs speaks, each in its own format, in a real call"
    root = B.removesuffix("/oai/v1"); was = json.loads(sql("SELECT json_build_object('hear_id',hear_id,'speak_id',speak_id) FROM ai_platform")); new = lambda k, path: api("super", "POST", P("providers"), {"name": f"{k} {U}", "kind": k, "base_url": root + path, "key": OKEY})["id"]
    d, e = new("deepgram", "/dg/v1"), new("elevenlabs", "/el/v1")
    try:
        assert api("super", "GET", P(f"providers/{d}/models")) == ["nova-dev", "aura-dev-orion-en", "aura-dev-thalia-en"] and api("super", "GET", P(f"providers/{e}/models")) == ["eleven_dev"]
        assert {"id": "v0iceSarah", "name": "Sarah, female, british"} in api("super", "GET", P(f"providers/{e}/voices"))
        refused("job", "super", "POST", P("models"), {"provider_id": d, "model": "nova-dev", "job": "chat", "enabled": True}); refused("voice", "super", "POST", P("models"), {"provider_id": e, "model": "eleven_dev", "job": "speak", "enabled": True})
        ears = [speech(d, "nova-dev", "hear", unit=.0043), speech(e, "scribe_dev", "hear", unit=.004)]; mouths = [speech(d, "aura-dev-thalia-en", "speak", unit=30), speech(e, "eleven_dev", "speak", voice="v0iceSarah", unit=50)]
        for m in ears: aim("/_say", {"text": ["this is a test"]}); assert "this is a test" in api("super", "POST", P(f"models/{m}/check"), {})["text"]
        for m in mouths: assert api("super", "POST", P(f"models/{m}/check"), {})["text"] == "The voice works."
        for ear, mouth, a, b in ((ears[0], mouths[1], "/v1/listen", "/v1/text-to-speech/v0iceSarah"), (ears[1], mouths[0], "/v1/speech-to-text", "/v1/speak")):
            api("super", "PUT", "/platform/ai", {"hear_id": ear, "speak_id": mouth}); api("admin", "PATCH", f"/r/phone_agents/{g['a']}", {"voice": "a wrong name"})
            c = Caller(); hears(c.id, "Welcome to"); c.say("What is the return time of furniture?"); hears(c.id, "fourteen days"); assert max(c.loud()) > 500, "the caller hears the voice"; c.hangup(); ended(c.id)
            used = [x.get("at") for x in oai()]; assert a in used and b in used, used[-8:]
            assert float(sql(f"SELECT sum(cost) FROM ai_runs WHERE call_id={c.id} AND purpose='speak'")) > 0
        assert "v0iceSarah" not in json.dumps(api("admin", "GET", "/ai/voice/names")) and "aura-dev-thalia-en" in json.dumps(api("admin", "GET", "/ai/voice/names"))
    finally:
        api("super", "PUT", "/platform/ai", was); api("admin", "PATCH", f"/r/phone_agents/{g['a']}", {"voice": ""})
        for x in (d, e): api("super", "DELETE", P(f"providers/{x}"))

def t_hidden():
    "The pseudo account of the phone is never seen"
    assert sql("SELECT count(*) FROM meta_accounts WHERE channel='phone'") != "0"; j = json.dumps([api("admin", "GET", "/r/meta_accounts"), api("admin", "GET", "/inbox")]); assert '"phone-1"' not in j and '"channel": "phone"' not in j
    b = api("admin", "GET", "/reports/ai-calls?range=today"); assert b["totals"]["calls"] > 5 and b["totals"]["person"] and b["totals"]["orders"] and b["series"] and b["rows"][0]["name"] == "Sara", b
    assert api("ayesha", "GET", "/r/ai_calls", ok=False)[0] == 403 and api("super", "GET", "/platform/ai/companies")

if __name__ == "__main__":
    only = sys.argv[1:]; os.makedirs(HEARD, exist_ok=True)
    try:
        for n, f in [(n, f) for n, f in list(globals().items()) if n.startswith("t_")]:
            if only and n[2:] not in only: continue
            t = time.time(); f(); print("ok", n[2:], round(time.time() - t, 1), "s", flush=True)
    finally:
        for r in api("admin", "GET", "/floor")["calls"]: api("admin", "POST", f"/calls/{r['id']}/act", {"op": "hangup"}, ok=False)
