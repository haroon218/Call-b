#!/usr/bin/env python3
"""Calls in writing: real calls with real sound, written down by speaker, summed up, searched and scored.
Needs tests/world/up.sh and tests/aimock.py on :9200. Every sentence is a tone of its own pitch, and the mock knows which text belongs to which pitch.
Run all, or name parts: tests/calltext.py talk scores"""
import json, math, os, struct, subprocess, sys, time, urllib.request, wave
from urllib.parse import urlencode
from live import AG, BASE, ROOT, act, agent, api, call_in, call_row, ended, events, http_, last_id, new_call, quiet, setup, sql, state, status, tokens, wait, world
from ai import U, aim
from ready import ai_ready
from providers import OKEY, P, B, refused
from voice import speech
HEARD = ROOT + "/run/world/heard"; REC = ROOT + "/run/spool/recording"; g = {}
TEXT = {}
def tone(text, secs=2.0):
    """A sound that stands for a sentence."""
    if text not in TEXT:
        f = 300 + 110 * len(TEXT); assert f < 3000, "too many sentences"
        TEXT[text] = f; aim("/_tones", {str(v): k for k, v in TEXT.items()})
    f = TEXT[text]; name = f"9{f}{int(secs * 10)}"
    with wave.open(f"{HEARD}/{name}.wav", "wb") as w:
        w.setparams((1, 2, 8000, 0, "NONE", "")); n = int(secs * 8000)
        w.writeframes(b"".join(struct.pack("<h", int(9000 * (0.75 + 0.25 * math.sin(k / 8000 * 2 * math.pi * 4)) * math.sin(2 * math.pi * f * k / 8000))) for k in range(n)))
    return name
def channels(): return [l.split("!") for l in world("core show channels concise").splitlines() if l.startswith("PJSIP/")]
def play(chan, text, secs=2.0, gap=.9): n = tone(text, secs); assert "redirected" in world(f"channel redirect {chan} caller,say{n},1"); time.sleep(secs + gap)
class Talk:
    """A call from outside to the direct number of an agent, with both ends in our hands."""
    def __init__(self, phone=None, user="bilal"):
        old = {c[0] for c in channels()}; a = last_id(); self.user = user
        call_in("922135550102", "guided", phone or f"92333{U}"); self.id = new_call(a); status(self.id, "talking"); time.sleep(.6)
        mine = [c for c in channels() if c[0] not in old]
        self.cust = next(c[0] for c in mine if c[1] == "caller"); self.agent = next(c[0] for c in mine if c[0] != self.cust)
        world(f"channel redirect {self.agent} caller,guided,1"); time.sleep(.5)
    def c(self, t, s=2.0, gap=.9): play(self.cust, t, s, gap)
    def a(self, t, s=2.0, gap=.9): play(self.agent, t, s, gap)
    def end(self): act(self.user, self.id, "hangup") if self.user else None; return ended(self.id)
def text(n, who="admin"): return api(who, "GET", f"/calls/{n}/text")
def row(n): r = sql(f"SELECT row_to_json(t) FROM call_texts t WHERE call_id={n}"); return json.loads(r) if r else None
def done(n, secs=60): wait(f"call {n} to be written down ({(row(n) or {}).get('error')})", lambda: (row(n) or {}).get("state") == "done", secs); return text(n)
def runs(n, what): return json.loads(sql(f"SELECT coalesce(json_agg(r ORDER BY id),'[]') FROM ai_runs r WHERE call_id={n} AND purpose='{what}'"))
def said(t): return [(l["who"], l["body"]) for l in t["lines"]]
def sides(n): return [f for d, _, l in os.walk(g["rec"]) for f in l if f.startswith(f"{n}-") and ("-in." in f or "-out." in f)]
def put(**k): return api("admin", "PUT", "/call-text-setup", k)
def bal(): return float(sql("SELECT balance FROM companies WHERE id=1"))

def t_setup():
    sql("UPDATE companies SET balance=500 WHERE id=1; DELETE FROM ai_providers WHERE kind='custom' AND base_url LIKE 'http://127.0.0.1%'; UPDATE call_text_setup SET enabled=false,directions='{inbound,outbound}',queues='{}',share=100,min_seconds=20,agents_see=true,hide_numbers=true WHERE company_id=1; DELETE FROM call_words WHERE name LIKE 'T %'; DELETE FROM qa_forms WHERE name LIKE 'T %'; UPDATE qa_forms SET auto=false WHERE company_id=1; UPDATE call_words SET active=false WHERE company_id=1"); ai_ready()
    api("super", "PUT", "/platform/ai", {"hear_id": 0, "speak_id": 0, "voice_price": 0.5})
    assert api("admin", "GET", "/call-text-setup")["problem"]; c, e = api("admin", "PUT", "/call-text-setup", {"enabled": True}, ok=False); assert c == 409, (c, e)
    p = api("super", "POST", P("providers"), {"name": "Ears " + U, "kind": "custom", "base_url": B, "key": OKEY})["id"]; g["ear"] = speech(p, "ear-dev", "hear", input=2, output=4)
    api("super", "PUT", "/platform/ai", {"hear_id": g["ear"]}); r = api("admin", "GET", "/call-text-setup"); assert not r["problem"] and r["price"] == 0.5, r
    refused("directions", "admin", "PUT", "/call-text-setup", {"directions": ["sideways"]}); refused("queues", "admin", "PUT", "/call-text-setup", {"queues": [99999]}); refused("share", "admin", "PUT", "/call-text-setup", {"share": 0})
    assert api("ayesha", "PUT", "/call-text-setup", {"enabled": True}, ok=False)[0] == 403
    assert put(enabled=True, min_seconds=5)["enabled"]; aim("/_say", {"text": []}); aim("/_broken", {})
    for w in ({"name": "T Broken", "words": ["broken", "damaged"], "side": "customer", "tag": "t-broken", "people": [agent("ayesha")["user_id"]]}, {"name": "T Our name", "words": ["northwind"], "side": "agent", "mode": "missing"}, {"name": "T By agent", "words": ["lamp"], "side": "agent"}):
        g[w["name"]] = api("admin", "POST", "/r/call_words", w)["id"]
    refused("words", "admin", "POST", "/r/call_words", {"name": "T x", "words": []}); refused("words", "admin", "POST", "/r/call_words", {"name": "T x", "words": ["!!"]}); refused("directions", "admin", "POST", "/r/call_words", {"name": "T x", "words": ["a"], "directions": ["up"]})
    refused("criteria", "admin", "POST", "/r/qa_forms", {"name": "T x", "criteria": []}); refused("criteria", "admin", "POST", "/r/qa_forms", {"name": "T x", "criteria": [{"label": "", "max": 5}]}); refused("criteria", "admin", "POST", "/r/qa_forms", {"name": "T x", "criteria": [{"label": "a", "max": 0}]})
    g["form"] = api("admin", "POST", "/r/qa_forms", {"name": "T Service", "auto": True, "min_seconds": 5, "target": 90, "people": [int(sql("SELECT id FROM users WHERE email='admin@northwind.test'"))], "criteria": [
        {"label": "Says “Northwind”", "max": 20}, {"label": "Says “tomorrow”", "max": 30, "help": "A day is enough."}, {"label": "When the customer says “refund”, says “money”", "max": 50}, {"label": "Says “thank you”", "max": 50}]})["id"]
    g["rec"] = REC; setup()

def t_talk():
    "Both sides are heard apart, in the right order; music on hold is nobody's words; words, note, score, price and events are right"
    before = bal(); t = Talk(phone="923005551003"); start = time.time()
    t.a("Northwind Living, how can I help you?"); t.c("Hello, my lamp is broken."); t.a("I am sorry, I look it up.")
    act("bilal", t.id, "hold"); time.sleep(4); act("bilal", t.id, "resume"); time.sleep(.6)
    t.a("We send a new lamp tomorrow."); time.sleep(1.5); t.c("Great, see you.")
    g["call"] = t.id; assert len(sides(t.id)) == 2, sides(t.id)
    world(f"channel request hangup {t.cust}"); r = ended(t.id); assert r["hangup_by"] == "customer"; d = done(t.id); x = d["text"]
    assert said(d) == [("agent", "Northwind Living, how can I help you?"), ("customer", "Hello, my lamp is broken."), ("agent", "I am sorry, I look it up."), ("agent", "We send a new lamp tomorrow."), ("customer", "Great, see you.")], said(d)
    assert all(l["user_id"] == agent("bilal")["user_id"] for l in d["lines"] if l["who"] == "agent"); ms = [l["at_ms"] for l in d["lines"]]
    gaps = [b - a for a, b in zip(ms, ms[1:])]; assert ms == sorted(ms) and 2500 < gaps[0] < 4200 and gaps[2] > 6000, (ms, gaps)
    assert 5000 < x["agent_ms"] < 7500 and 3200 < x["customer_ms"] < 5000 and x["sided"] and not x["cuts"], x
    assert x["longest_ms"] < 4000, ("the hold is not a silence", x)
    assert x["summary"] == "The customer said: Hello, my lamp is broken." and x["topic"] == "broken lamp" and x["mood"] == "unhappy" and x["result"] == "open" and x["next_steps"][0]["text"] == "Send a new lamp tomorrow" and x["good"], x
    assert {h["name"] for h in d["hits"]} == {"T Broken", "T By agent"} and next(h for h in d["hits"] if h["name"] == "T Broken")["line_id"] == d["lines"][1]["id"], d["hits"]
    assert "t-broken" in sql(f"SELECT tags FROM calls WHERE id={t.id}"); assert not sides(t.id), "the copies are deleted"
    h, n, s = runs(t.id, "hear"), runs(t.id, "call_note"), runs(t.id, "call_score"); assert len(h) == len(n) == len(s) == 1, (h, n, s)
    mins = math.ceil(h[0]["seconds"] / 60); assert abs(h[0]["price"] - .5 * mins) < 1e-6 and h[0]["seconds"] >= r["talk_seconds"] - 3 and h[0]["input"] >= 250, h
    assert abs((before - bal()) - (.5 * mins + .04)) < .5, (before, bal())
    v = api("admin", "GET", f"/calls/{t.id}")["reviews"][0]; assert v["by_ai"] and v["state"] == "open" and v["scores"] == {"0": 20, "1": 30, "2": None, "3": 0} and v["score"] == 50 and v["evidence"]["1"]["line"] == d["lines"][3]["id"] and v["agent_id"] == agent("bilal")["user_id"], v
    g["review"] = v["id"]; one = next(i for i in api("admin", "GET", f"/contacts/{r['contact_id']}/timeline")["items"] if i["type"] == "call" and i["id"] == t.id); assert "broken" in one["text"], one
    assert next(c for c in api("admin", "GET", "/calls")["rows"] if c["id"] == t.id)["mood"] == "unhappy"

def t_search():
    n = g["call"]; ids = lambda **k: [r["id"] for r in api("admin", "GET", "/call-texts?" + urlencode(k))["rows"]]
    assert ids(q="lamp broken")[0] == n and ids(q="broken", side="customer")[0] == n and n not in ids(q="broken", side="agent") and ids(q="lamp tomorrow", side="agent")[0] == n
    assert ids(q='"new lamp"')[0] == n and n not in ids(q='"lamp new"') and n not in ids(q="lamp -broken") and n not in ids(q="zebra")
    assert ids(word=g["T Broken"]) == [n] and ids(mood="unhappy")[0] == n and n not in ids(mood="happy") and ids(topic="broken lamp")[0] == n and ids(agent=agent("bilal")["user_id"])[0] == n and n not in ids(agent=agent("ayesha")["user_id"])
    r = api("admin", "GET", "/call-texts?q=broken")["rows"][0]; assert r["lines"][0]["body"] == "Hello, my lamp is broken." and r["words"] and r["score"] == 50, r
    api("admin", "GET", "/call-texts?q=%27%3B%20%26%7C%21%28%29"); api("admin", "GET", "/call-texts?q=%22&page=99999999")
    assert api("ayesha", "GET", "/call-texts", ok=False)[0] == 403

def t_scores():
    "Agents see their own scores and may object; people correct the AI; an answered objection is told"
    n, v = g["call"], g["review"]; m = api("bilal", "GET", "/my-scores"); r = next(x for x in m["rows"] if x["id"] == v); assert r["score"] == 50 and r["state"] == "open" and m["tips"][0]["better"], r
    assert not any(x["id"] == v for x in api("ayesha", "GET", "/my-scores")["rows"]); assert api("ayesha", "POST", f"/qa-reviews/{v}/dispute", {"text": "no"}, ok=False)[0] == 404; assert api("bilal", "POST", f"/qa-reviews/{v}/dispute", {"text": " "}, ok=False)[0] == 400
    api("bilal", "POST", f"/qa-reviews/{v}/dispute", {"text": "I said thank you."}); assert api("bilal", "POST", f"/qa-reviews/{v}/dispute", {"text": "again"}, ok=False)[0] == 404
    assert [x["id"] for x in api("admin", "GET", "/r/qa_reviews?f.is=disputed&sort=-created_at")["rows"]][0:1] == [v] or v in [x["id"] for x in api("admin", "GET", "/r/qa_reviews?f.is=disputed&size=200")["rows"]]
    new = {"0": 20, "1": 30, "2": None, "3": 25}; refused("answer", "admin", "PATCH", f"/r/qa_reviews/{v}", {"scores": new})
    api("admin", "PATCH", f"/r/qa_reviews/{v}", {"scores": new, "answer": "You are right in part."}); r = json.loads(sql(f"SELECT row_to_json(r) FROM qa_reviews r WHERE id={v}"))
    assert r["score"] == 75 and r["ai_score"] == 50 and r["state"] == "done" and r["reviewer_id"] and r["ai_scores"]["3"] == 0, r
    api("admin", "POST", f"/calls/{n}/text"); wait("the second reading", lambda: len(runs(n, "call_note")) == 2 and row(n)["state"] == "done", 30)
    assert len(runs(n, "hear")) == 1, "the sound is heard once"; assert float(sql(f"SELECT score FROM qa_reviews WHERE id={v}")) == 75, "what a person checked stays"
    api("admin", "PATCH", f"/r/qa_forms/{g['form']}", {"criteria": [{"label": "Other", "max": 5}]}); assert api("admin", "GET", f"/calls/{n}")["reviews"][0]["criteria"][0]["label"] == "Says “Northwind”", "old scores keep their questions"
    api("admin", "PATCH", f"/r/qa_forms/{g['form']}", {"criteria": [{"label": "Says “Northwind”", "max": 20}, {"label": "Says “thank you”", "max": 80, "fatal": True}]})

def t_cards():
    "Card numbers are hidden, an interruption is counted, a question that must not fail makes the score zero, the agent who took over gets their own lines"
    t = Talk(); t.a("Northwind Living, how can I help you?"); t.c("My card is 4111 1111 1111 1111.", gap=1.8); state("ayesha", "available")
    n = tone("I want to know how long you are open today and also on the weekend.", 5); m = tone("We are open until nine.", 2.5); world(f"channel redirect {t.cust} caller,say{n},1"); time.sleep(2.5); world(f"channel redirect {t.agent} caller,say{m},1"); time.sleep(4)
    old = {c[0] for c in channels()}; act("bilal", t.id, "transfer", type="extension", id=int(sql("SELECT id FROM extensions WHERE number='102' AND company_id=1"))); wait("ayesha to talk", lambda: agent("ayesha")["state"] == "on_call"); time.sleep(1); a2 = next(c[0] for c in channels() if c[0] not in old)
    world(f"channel redirect {a2} caller,guided,1"); time.sleep(.3); play(a2, "Ayesha speaking, good evening."); t.c("Hello, my lamp is broken."); act("ayesha", t.id, "hangup"); ended(t.id); d = done(t.id); l = said(d)
    assert ("customer", "My card is [number hidden].") in l and "4111" not in json.dumps(d) and "4111" not in json.dumps(row(t.id)), l
    assert "4111" not in json.dumps([x["body"] for x in json.loads(urllib.request.urlopen("http://127.0.0.1:9200/_log").read())][-2:]), "the AI never gets it"
    assert d["text"]["cuts"] == 1, (d["text"], l); names = {x["body"]: x["name"] for x in d["lines"]}; assert next(v for k, v in names.items() if "Ayesha speaking" in k).startswith("Ayesha") and names["We are open until nine."].startswith("Bilal"), names
    v = api("admin", "GET", f"/calls/{t.id}")["reviews"][0]; assert v["fatal"] and v["score"] == 0 and v["ai_scores"]["0"] == 20, v; state("ayesha", "offline")

def t_trouble():
    "A service that does not answer, no money, and nothing said"
    api("admin", "PATCH", f"/r/qa_forms/{g['form']}", {"auto": False}); aim("/_broken", {"status": 503, "times": 2}); t = Talk(); t.c("Hello, my lamp is broken."); t.a("We are open until nine.", 3); t.end(); done(t.id); assert len(runs(t.id, "hear")) == 1, "short trouble is not seen"
    aim("/_broken", {"status": 503, "times": 50}); t = Talk(); t.c("Hello, my lamp is broken."); t.a("We are open until nine.", 3); t.end(); b = bal(); wait("the failure", lambda: row(t.id)["state"] == "waiting" and row(t.id)["error"], 60); r = row(t.id); assert r["tries"] == 1 and len(sides(t.id)) == 2 and bal() == b, r
    aim("/_broken", {}); sql(f"UPDATE companies SET balance=-1,credit_limit=0 WHERE id=1; UPDATE call_texts SET next_at=now() WHERE id={r['id']}"); wait("the balance to be missing", lambda: row(t.id)["tries"] == 2 and row(t.id)["state"] == "waiting", 20); assert row(t.id)["code"] != "error" and "balance" in row(t.id)["error"].lower(), row(t.id)
    sql("UPDATE companies SET balance=500 WHERE id=1"); api("admin", "POST", f"/calls/{t.id}/text"); done(t.id); assert not sides(t.id)
    t = Talk(); time.sleep(7); t.end(); wait("silence", lambda: row(t.id)["state"] == "failed", 30); assert row(t.id)["code"] == "none" and not runs(t.id, "hear") and not sides(t.id), row(t.id)

def t_rules():
    "Only the calls that the company wants; an old call is written down by hand, and the AI finds who speaks"
    put(directions=["outbound"]); t = Talk(); t.c("Hello, my lamp is broken."); t.a("Northwind Living, how can I help you?"); assert not sides(t.id); t.end(); time.sleep(2); assert row(t.id) is None
    api("admin", "POST", f"/calls/{t.id}/text"); d = done(t.id); assert said(d) == [("customer", "Hello, my lamp is broken."), ("agent", "Northwind Living, how can I help you?")] and not d["text"]["sided"] and d["text"]["agent_ms"] > 1500, said(d)
    api("admin", "DELETE", f"/calls/{t.id}/text"); assert text(t.id)["text"] is None and not text(t.id)["lines"]
    put(directions=["inbound"], min_seconds=60); t = Talk(); t.c("Hello, my lamp is broken."); t.end(); wait("a call that is too short to be left alone", lambda: row(t.id) is None and not sides(t.id), 15)
    put(directions=["inbound"], min_seconds=0, queues=[1]); t = Talk(); assert not sides(t.id); t.end(); put(queues=[]); no = sql("SELECT max(id) FROM calls WHERE company_id=1 AND id NOT IN (SELECT call_id FROM recordings UNION SELECT call_id FROM call_lines)"); assert api("admin", "POST", f"/calls/{no}/text", ok=False)[0] == 409

def t_rights():
    n = g["call"]; assert api("bilal", "GET", f"/calls/{n}/text")["lines"]; assert api("hamza", "GET", f"/calls/{n}/text", ok=False)[0] == 403
    u = agent("hamza")["user_id"]; sql(f"UPDATE calls SET agent_id={u} WHERE id={n}"); assert api("hamza", "GET", f"/calls/{n}/text")["lines"]; rid = sql(f"SELECT min(id) FROM recordings WHERE call_id={n}"); assert api("hamza", "GET", f"/recordings/{rid}/audio")[:4] == b"RIFF"
    put(agents_see=False); assert api("hamza", "GET", f"/calls/{n}/text", ok=False)[0] == 403 and api("hamza", "GET", f"/recordings/{rid}/audio", ok=False)[0] == 403; put(agents_see=True); assert api("hamza", "POST", f"/calls/{n}/text", ok=False)[0] == 403
    r = api("admin", "GET", "/reports/speech?range=today"); assert r["totals"]["calls"] >= 4 and any(w["name"] == "T Broken" for w in r["words"]) and r["rows"] and r["questions"] and r["series"], r["totals"]

def t_api():
    from open import key, ok, v1
    n = g["call"]; k = key("calls"); r = ok(k, "GET", f"/calls/{n}/text"); assert r["text"]["topic"] == "broken lamp" and r["lines"][0]["who"] == "agent" and r["lines"][0]["agent_email"] == "bilal@northwind.test", r
    assert v1(k, "GET", "/calls/999999999/text")[0] == 404 and v1(key("contacts"), "GET", f"/calls/{n}/text")[0] == 403
    e = sql("SELECT payload FROM webhook_deliveries WHERE event='call.written' ORDER BY id LIMIT 1") if sql("SELECT 1 FROM webhooks WHERE 'call.written'=ANY(events)") else "{}"; json.loads(e or "{}")

def t_old():
    "Texts go when the company says so, the call itself and newer texts stay"
    mk = lambda days: sql(f"WITH c AS (INSERT INTO calls(company_id,direction,from_number,to_number,status,started_at,ended_at) VALUES(1,'inbound','923005550999','600','completed',now(),now()) RETURNING id), t AS (INSERT INTO call_texts(company_id,call_id,state,heard,body,at) SELECT 1,id,'done',true,'t old words',now()-interval '{days} days' FROM c), l AS (INSERT INTO call_lines(company_id,call_id,who,at,ms,body) SELECT 1,id,'customer',now(),500,'t old words' FROM c) SELECT id FROM c")
    a, b = mk(40), mk(10); left = lambda t: sql(f"SELECT coalesce(string_agg(call_id::text,',' ORDER BY call_id),'') FROM {t} WHERE call_id IN ({a},{b})"); k = sql("SELECT keep_days FROM call_text_setup WHERE company_id=1")
    run = lambda: subprocess.run(["go", "test", "./internal/api", "-run", "TestSweepRecordings", "-count=1"], cwd=ROOT, check=True, capture_output=True, env={**os.environ, "SWEEP_LIVE": "1"})
    try:
        sql("UPDATE call_text_setup SET keep_days=0 WHERE company_id=1"); run(); assert left("call_texts") == left("call_lines") == f"{a},{b}", "0 days means for ever"
        sql("UPDATE call_text_setup SET keep_days=30 WHERE company_id=1"); run(); assert left("call_texts") == left("call_lines") == b, (left("call_texts"), left("call_lines"))
        assert sql(f"SELECT count(*) FROM calls WHERE id IN ({a},{b})") == "2"
    finally: sql(f"UPDATE call_text_setup SET keep_days={k} WHERE company_id=1; DELETE FROM calls WHERE id IN ({a},{b})")

def after():
    aim("/_tones", {}); aim("/_broken", {}); sql("UPDATE call_text_setup SET enabled=false,directions='{inbound,outbound}',queues='{}',min_seconds=20 WHERE company_id=1; DELETE FROM qa_forms WHERE name LIKE 'T %'; DELETE FROM call_words WHERE name LIKE 'T %'; UPDATE qa_forms SET auto=true WHERE company_id=1; UPDATE call_words SET active=true WHERE company_id=1"); quiet()
    for e in api("admin", "GET", "/r/extensions")["rows"]:
        if e["number"] in AG.values(): api("admin", "PATCH", f"/r/extensions/{e['id']}", {"kind": "webrtc"})

if __name__ == "__main__":
    os.makedirs(HEARD, exist_ok=True); todo = sys.argv[1:] or ["talk", "search", "scores", "cards", "trouble", "rules", "rights", "api", "old"]
    try:
        for n in ["setup"] + [x for x in todo if x != "setup"]:
            s = time.time(); globals()["t_" + n](); print("PASS", n, f"{time.time() - s:.0f}s", flush=True)
    finally: after()
