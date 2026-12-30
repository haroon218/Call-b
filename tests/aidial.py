#!/usr/bin/env python3
"""An AI agent calls the people of a dialer campaign, with real calls and real sound: what it says first, questions, outcomes, another call at the time they want, colleagues, do not call, recordings, limits.
Needs what tests/phoneai.py needs. Usage: python3 tests/aidial.py [name ...]   ("prepare" always runs first)"""
import json, sys, time, traceback
import dialer
from dialer import camp, lst, load, start, stop, why, one, num, intl, refused, made
from live import api, sql, wait, world, last_id, new_call, ended, state, status, quiet, events, http_, tokens
from phoneai import Caller, ai_call, hears, agent, said, U
from providers import P, B, OKEY
from voice import speech
from datetime import datetime, timedelta
from zoneinfo import ZoneInfo
g = {}
ASK = [{"name": "Budget", "kind": "number", "need": True, "into": ""}, {"name": "Room", "kind": "choice", "options": "Living room, Bedroom", "need": False, "into": ""}, {"name": "Owns a house", "kind": "yes_no", "need": False, "into": ""}, {"name": "City", "kind": "text", "need": False, "into": "city"}]
def ai(name, **k): return camp(name, "ai", **{"queue_id": None, "agent_id": g["a"], "goal": "Invite {{City}} people to the showroom.", "opening": "Hello {{name}}, this is Sara, the automated assistant of {{company}}. Is it a good moment?", "questions": ASK, **k})
def pick(after):
    """The person we call picks up and waits for what the test tells them."""
    c = Caller.__new__(Caller); c.old = g.pop("chan"); c.id = new_call(after, "direction='outbound'", 60); c.find(); return c
def fresh(): g["chan"] = {l.split("!")[0] for l in world("core show channels concise").splitlines()}; return last_id()
def call(name, rows, **k): """One campaign that calls one person."""; c = ai(name, **k); l = lst(c, name); load(l, rows); n = fresh(); start(c); return c, pick(n)
def res(n): return json.loads(sql(f"SELECT json_build_object('result',a.result,'replies',a.replies,'note',a.note,'outcome',a.outcome,'d',(SELECT name FROM dispositions d WHERE d.id=c.disposition_id),'call',c.result,'notes',c.notes) FROM calls c JOIN ai_calls a ON a.call_id=c.id WHERE c.id={n}"))
def lead(c, cols="status||' '||result"): return one(c, cols)

def prepare():
    from phoneai import t_setup, g as ph
    t_setup(); g["a"] = ph["a"]; g["ph"] = ph

def t_rules():
    "What can be saved, and what is refused with clear words"
    refused("agent_id", "POST", "/r/campaigns", {"name": "T bad", "mode": "ai"}); refused("agent_id", "POST", "/r/campaigns", {"name": "T bad", "mode": "ai", "agent_id": int(sql("SELECT id FROM ai_agents WHERE company_id=1 AND kind='chat' LIMIT 1"))})
    for q in ([{"name": "", "kind": "text"}], [{"name": "A", "kind": "song"}], [{"name": "A", "kind": "choice", "options": "one"}], [{"name": "A", "kind": "text"}, {"name": "a", "kind": "text"}], [{"name": "A", "kind": "text", "into": "phone"}], [{"name": "A", "kind": "text", "into": "custom.none"}], [{"name": str(i), "kind": "text"} for i in range(13)]): refused("questions", "POST", "/r/campaigns", {"name": "T bad", "mode": "ai", "agent_id": g["a"], "questions": q})
    c = ai("rules"); refused("agent_id", "PATCH", f"/r/campaigns/{c}", {"agent_id": None}); refused("queue_id", "PATCH", f"/r/campaigns/{c}", {"mode": "power"})
    assert "no people yet" in why(c); agent(id=g["a"], enabled=False); assert "The AI cannot call: this agent is switched off." in why(c), why(c)
    code, b = api("admin", "POST", f"/campaigns/{c}/test", {"phone": num("48")}, ok=False); assert code >= 400 and "cannot call now" in b["error"]["message"], b; agent(id=g["a"], enabled=True)
    assert api("ayesha", "GET", f"/campaigns/{c}/talks", ok=False)[0] == 403

def t_talk():
    "The whole way: first words with the name, an answer that does not fit, the outcome, contact, numbers and file"
    n = num("48"); k = api("admin", "POST", "/r/contacts", {"name": f"Rabia {U}", "phone": n})["id"]
    c, p = call("talk", [f"Rabia {U},{n},,Lahore,5"]); assert f"Hello Rabia {U}, this is Sara, the automated assistant of Northwind Living" in hears(p.id, "good moment"), said(p.id)
    p.say("I am interested, budget: many, city: Lahore"); hears(p.id, "Budget must be a number"); assert res(p.id)["replies"] == {"City": "Lahore"}
    p.say("interested, budget: 90000, room: bedroom, owns a house: yes, city: Lahore"); hears(p.id, "Thank you. Goodbye"); ended(p.id); r = res(p.id)
    assert r["replies"] == {"Budget": 90000, "Room": "Bedroom", "Owns a house": True, "City": "Lahore"} and r["result"] == r["d"] == "Interested" and "They said" in r["notes"] and r["outcome"] == "done" and r["call"] == "ai", r
    wait("the list", lambda: lead(c) == "done answered", 15); assert sql(f"SELECT city FROM contacts WHERE id={k}") == "Lahore"
    x = ai_call(p.id); assert x["contact_id"] == k and x["campaign_id"] == c and x["direction"] == "outbound" and x["price"] > 0, x
    t = api("admin", "GET", f"/campaigns/{c}/talks"); q = {y["name"]: y for y in t["questions"]}; assert t["totals"]["spoke"] == 1 and q["Budget"]["sum"]["avg"] == 90000 and q["Room"]["rows"] == [{"name": "Bedroom", "n": 1}] and q["Owns a house"]["rows"][0]["name"] == "Yes" and q["City"]["n"] == 1 and t["rows"][0]["kind"] == "neutral", t
    b = http_("GET", f"/api/campaigns/{c}/talks.csv", None, {"Authorization": "Bearer " + tokens["admin"][0]})[1].decode(); assert "Budget,Room,Owns a house,City" in b and "Interested,Finished by the AI" in b and "90000,Bedroom,Yes,Lahore" in b, b
    s = api("admin", "GET", f"/campaigns/{c}/stats"); assert s["totals"]["people"] == 1 and s["dispositions"] == [{"name": "Interested", "kind": "neutral", "n": 1}], s
    d = api("admin", "GET", "/reports/dialer?range=today"); assert next(z for z in d["rows"] if z["id"] == c)["people"] == 1; d = api("admin", "GET", f"/ai-calls/{x['id']}")["call"]; assert d["decided"] == "Interested" and d["campaign"] == "T talk"
    wait("it is finished", lambda: api("admin", "GET", f"/r/campaigns/{c}")["status"] == "finished", 15); api("admin", "DELETE", f"/r/contacts/{k}")

def t_later():
    "Call me again: without a time it asks, with a time the campaign calls then, and remembers the talk"
    c, p = call("later", [f"Omar {U},{num('48')},,Lahore,5"]); hears(p.id, "good moment"); p.say("please call me some day"); hears(p.id, "Ask for the day and the time")
    at = (datetime.now(ZoneInfo("Asia/Karachi")) + timedelta(days=2)).replace(hour=11, minute=30, second=0, microsecond=0); p.say(f"call me at {at:%Y-%m-%dT%H:%M}"); hears(p.id, "Goodbye"); ended(p.id)
    time.sleep(1); assert lead(c, "status||' '||result||' '||extract(epoch FROM next_attempt_at)::bigint") == f"pending callback {int(at.timestamp())}", lead(c, "status||' '||result||' '||next_attempt_at"); assert sql(f"SELECT count(*) FROM callbacks WHERE call_id={p.id}") == "0", "the AI calls again, nobody else has to"
    sql(f"UPDATE campaign_contacts SET next_attempt_at=now() WHERE campaign_id={c}"); n = fresh(); start(c); p = pick(n); hears(p.id, "good moment"); from ai import aim; import phoneai
    p.say("not interested"); hears(p.id, "Goodbye"); ended(p.id); log = json.dumps(phoneai.raw()[-30:]); assert "You talked with them before" in log and "They said: call me at" in log, "it knows the last talk"; wait("done", lambda: lead(c) == "done answered"); stop(c)

def t_colleague():
    "Who wants a person: nobody is free, so a colleague calls back; somebody is free, so the call goes to the queue"
    state("bilal", "offline"); c, p = call("person", [f"Zain {U},{num('48')},,Lahore,5"], queue_id=dialer.Q); hears(p.id, "good moment"); p.say("I want to speak to a person"); hears(p.id, "No colleague is free")
    at = (datetime.now(ZoneInfo("Asia/Karachi")) + timedelta(days=1)).replace(hour=10, minute=0, second=0, microsecond=0); p.say(f"a colleague may call me at {at:%Y-%m-%dT%H:%M}"); hears(p.id, "Goodbye"); ended(p.id)
    assert sql(f"SELECT extract(epoch FROM due_at)::bigint||' '||(user_id IS NULL)||' '||status||' '||queue_id FROM callbacks WHERE call_id={p.id}") == f"{int(at.timestamp())} true pending {dialer.Q}", sql(f"SELECT row_to_json(x) FROM callbacks x WHERE call_id={p.id}"); wait("the campaign is done with them", lambda: lead(c) == "done answered"); stop(c)
    state("bilal", "available"); c, p = call("person2", [f"Zain {U},{num('48')},,Lahore,5"], queue_id=dialer.Q); hears(p.id, "good moment"); p.say("I want to speak to a person"); r = wait("an agent", lambda: (x := sql(f"SELECT agent_id FROM calls WHERE id={p.id} AND connected_at IS NOT NULL")) and x, 40)
    assert sql(f"SELECT queue_id FROM calls WHERE id={p.id}") == str(dialer.Q); p.hangup(); ended(p.id); state("bilal", "offline"); wait("the list", lambda: lead(c) == "done answered"); assert res(p.id)["outcome"] == "person"; stop(c)

def t_never():
    "Never call again counts everywhere"
    n = num("48"); c, p = call("never", [f"Ali {U},{n},,Lahore,5"]); hears(p.id, "good moment"); p.say("never call this number"); hears(p.id, "Goodbye"); ended(p.id)
    assert lead(c) == "dnc do not call" and sql(f"SELECT count(*) FROM dnc WHERE company_id=1 AND phone='{intl(n)}'") == "1"; sql(f"DELETE FROM dnc WHERE phone='{intl(n)}'"); stop(c)

def t_machine():
    "A recording: the AI notices it, says its words, and tries again another time"
    c, p = call("machine", [f"Mia {U},{num('48')},,Lahore,5"], machine_text="Hello {{name}}, we will call again tomorrow.", retry_minutes=50); hears(p.id, "good moment"); p.say("Hello, I am not at home, please leave a message after the tone"); hears(p.id, f"Hello Mia {U}, we will call again tomorrow"); ended(p.id)
    assert sql(f"SELECT result FROM calls WHERE id={p.id}") == "machine"; wait("the list", lambda: lead(c) == "pending machine"); assert res(p.id)["result"] == ""; stop(c)

def t_silent():
    "Hung up without a word: tried again. Hung up after a few words: the outcome is read from what was said"
    c, p = call("silent", [f"Eva {U},{num('48')},,Lahore,5"], retry_minutes=50, recycle={"hung_up": 7}); hears(p.id, "Hello"); p.hangup(); ended(p.id); wait("the list", lambda: lead(c) == "pending hung_up"); assert float(one(c, "extract(epoch FROM next_attempt_at-now())/60")) < 7.1; stop(c)
    c, p = call("early", [f"Eva {U},{num('48')},,Lahore,5"]); hears(p.id, "good moment"); p.say("I have no time"); time.sleep(2.5); p.hangup(); ended(p.id); wait("the outcome", lambda: res(p.id)["d"] == "Not interested", 15); assert res(p.id)["note"] == "They hung up early." and lead(c) == "done answered"; stop(c)

def t_limits():
    "One agent of the AI has two lines: never more than two calls at once. A test call changes nothing."
    agent(id=g["a"], max_calls=2); c = ai("limits", max_channels=10); l = lst(c, "limits"); load(l, [f"P{i},{num('48')},,Lahore,5" for i in range(5)]); start(c); most = 0; end = time.time() + 14
    while time.time() < end: most = max(most, int(sql(f"SELECT count(*) FROM calls WHERE campaign_id={c} AND ended_at IS NULL"))); time.sleep(.2)
    assert most == 2, most; assert int(sql(f"SELECT count(*) FROM ai_calls WHERE campaign_id={c}")) == 2 and "All lines of the AI agent are busy" in why(c); stop(c); quiet(); agent(id=g["a"], max_calls=5)
    n, f = num("48"), fresh(); api("admin", "POST", f"/campaigns/{c}/test", {"phone": n, "name": "Boss"}); p = pick(f); hears(p.id, "Hello Boss"); p.say("never call this number"); hears(p.id, "Goodbye"); ended(p.id); x = ai_call(p.id)
    assert x["campaign_id"] is None and x["result"] == "Do not call again" and sql(f"SELECT count(*) FROM dnc WHERE phone='{intl(n)}'") == "0" and sql(f"SELECT disposition_id IS NULL FROM calls WHERE id={p.id}") == "t", x

def t_modules():
    "The dialer without the AI: no such campaign"
    from points import Own
    with Own("dialer", "telephony") as c: code, b = c.do("POST", "/r/campaigns", {"name": "x", "mode": "ai"}, ok=False); assert code == 400 and b["error"]["field"] == "mode", b

if __name__ == "__main__":
    names = sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_") and k != "t_setup"]; bad = 0
    from live import setup
    setup(); dialer.Q = int(sql("SELECT id FROM queues WHERE company_id=1 AND name='Sales'")); prepare()
    for k in names:
        t = time.time()
        try: globals()["t_" + k](); print(f"PASS {k:10} {time.time() - t:4.0f}s  {globals()['t_' + k].__doc__}", flush=True)
        except Exception: bad += 1; print("FAIL", k, traceback.format_exc()[-1600:], flush=True); quiet()
    dialer.clean(); quiet()
    for e in api("admin", "GET", "/r/extensions")["rows"]:
        if e["number"] in ("101", "102", "103"): api("admin", "PATCH", f"/r/extensions/{e['id']}", {"kind": "webrtc"})
    sys.exit(bad > 0)
