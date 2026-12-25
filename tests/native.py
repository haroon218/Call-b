#!/usr/bin/env python3
"""Asterisk's own queues: what app_queue does with the settings of the panel. Real calls, checked against `queue show` and queue_log.
Run all: tests/native.py    Run some: tests/native.py levels empty"""
import sys, os, json, re, time, subprocess
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import live
from live import *

ALWAYS = {}; me = {}; Q1 = {}; NUM = {}
FIELDS = "strategy next_level_seconds same_agent_seconds when_empty leave_empty pause_after_missed tell_agent wrapup_seconds max_wait_seconds hear announce_wait announce_position message_seconds ring_seconds else_ai_id callback_enabled required_skill".split()

def show(name=None): return re.sub(r"\x1b\[[0-9;]*m", "", pbx(f"queue show {name or 'q' + str(Q1['id'])}"))
def customer_hangs_up():
    for l in world("core show channels concise").splitlines():
        if l.split("!")[1:2] == ["caller"]: world("channel request hangup " + l.split("!")[0])
def conf(**k): api("admin", "PATCH", f"/r/queues/{Q1['id']}", k)
def base(): conf(**{**{f: Q1[f] for f in FIELDS}, "wrapup_seconds": 0, "tell_agent": "nothing", "when_empty": "let_in", "leave_empty": False, "next_level_seconds": 0, "same_agent_seconds": 0, "strategy": "longest_idle", "else_ai_id": None})
def cells(*c): api("admin", "PUT", "/queue-agents", {"set": [dict(zip(("queue_id", "user_id", "level", "signed_in"), (Q1["id"], me[u], lv, True))) for u, lv in c]})
def ring(caller="923005552000"): a = last_id(); call_in("922135550101", "stay", caller); return new_call(a)
def log(n): return json.loads(sql(f"SELECT coalesce(json_agg(json_build_array(event,data1,data2,data3,data4) ORDER BY id),'[]') FROM queue_log WHERE call_id={n}"))
def logged(n, event, secs=10): return wait(f"{event} in the queue log of call {n}, which has {log(n)}", lambda: next((x for x in log(n) if x[0] == event), None), secs)
def finish(n, who):
    act(who, n, "hangup"); ended(n); wait("the agent to be free", lambda: agent(who)["call_id"] == 0)
    if agent(who)["state"] == "wrapup": state(who, "available")
def who(uid): return next(k for k, v in me.items() if v == uid)

def t_settings():
    "The form of the panel is what Asterisk reads, without a reload by hand"
    conf(strategy="round_robin", max_wait_seconds=77); state("bilal", "available"); n = ring(); status(n, "talking")
    s = show(); assert "'rrmemory' strategy" in s, s
    assert len(re.findall(r"Local/a\d{8}@sy-agent/n.*realtime", s)) >= 3, s
    act("bilal", n, "hangup"); ended(n); assert logged(n, "ENTERQUEUE") and logged(n, "CONNECT") and logged(n, "COMPLETEAGENT"), log(n)

def t_customer_ends():
    "Asterisk knows who ended the conversation, and how long it was"
    state("bilal", "available"); n = ring(); status(n, "talking"); time.sleep(3); customer_hangs_up(); r = ended(n); assert r["hangup_by"] == "customer", r
    x = logged(n, "COMPLETECALLER"); assert 2 <= int(x[2]) <= 6, x

def t_pause():
    "A break in the panel pauses the agent in Asterisk with the reason, and the end of it is noted too"
    state("bilal", "available"); n = ring(); status(n, "talking"); finish(n, "bilal"); state("bilal", "break", "Lunch")
    wait("the break in Asterisk", lambda: "paused:Lunch" in show()); state("bilal", "available"); wait("the end of the break", lambda: "paused" not in show())
    e = wait("the break in the log", lambda: (x := sql(f"SELECT string_agg(event||' '||coalesce(data1,''),',' ORDER BY id) FROM (SELECT * FROM queue_log WHERE user_id={me['bilal']} AND event LIKE '%PAUSEALL' ORDER BY id DESC LIMIT 2) t")) and "PAUSEALL Lunch" in x and x)
    assert "UNPAUSEALL" in e, e

def t_priority():
    "A caller with a higher priority is first in Asterisk's own list, and is answered first"
    x = ring("923005552001"); status(x, "queued"); y = ring("923005552002"); status(y, "queued")
    order = lambda: re.findall(r"^\s+\d+\. Local/q\d+l?@sy-queue-\w+;\d \(wait: \d+:\d+, prio: (-?\d+)\)", show(), re.M)
    wait("both in Asterisk", lambda: len(order()) == 2); api("bilal", "POST", f"/queue/calls/{y}", {"op": "priority", "priority": 40})
    wait("the new order", lambda: order() == ["40", "0"], 5); state("ayesha", "available"); assert status(y, "talking")["user_id"] == me["ayesha"]; finish(y, "ayesha"); status(x, "talking"); finish(x, "ayesha")

def t_levels():
    "The next level is asked only after its time"
    conf(next_level_seconds=6); cells(("bilal", 1), ("ayesha", 2), ("hamza", 3)); state("ayesha", "available"); t = time.time(); n = ring(); status(n, "queued"); v = status(n, "talking"); d = time.time() - t
    assert v["user_id"] == me["ayesha"] and 5.5 < d < 13, (v["user_id"], d); finish(n, "ayesha")
    state("bilal", "available"); t = time.time(); n = ring(); v = status(n, "talking"); assert v["user_id"] == me["bilal"] and time.time() - t < 5, v; finish(n, "bilal")

def t_empty():
    "Nobody signed in: the caller does not wait for nothing. When the last agent leaves, waiting callers go on too"
    conf(when_empty="nobody_here"); t = time.time(); n = ring(); r = ended(n, 25); assert not log(n) or log(n)[-1][0] != "ABANDON", log(n); assert time.time() - t < 24 and r["result"] != "answered", r
    conf(when_empty="nobody_here", leave_empty=True); state("bilal", "break", "Tea"); n = ring(); status(n, "queued"); time.sleep(2); assert view(n)["status"] == "queued", "a break is not an empty queue"
    state("bilal", "offline"); logged(n, "EXITEMPTY", 20); ended(n, 25)

def t_same_agent():
    "A returning customer gets the agent they know, even when a colleague has been free for longer"
    known, stranger = (f"92300{int(time.time()*10)%10**7:07d}", f"92301{int(time.time()*10)%10**7:07d}") # nobody has spoken to them yet
    conf(same_agent_seconds=15); state("hamza", "available"); n = ring(known); assert status(n, "talking")["user_id"] == me["hamza"]; finish(n, "hamza")
    state("ayesha", "available"); a = last_id(); api("hamza", "POST", "/desk/dial", {"number": "923001110050"}); o = new_call(a); status(o, "talking"); n = ring(known); time.sleep(3); assert view(n)["status"] == "queued", view(n)
    act("hamza", o, "hangup"); assert status(n, "talking")["user_id"] == me["hamza"]; finish(n, "hamza")
    n = ring(stranger); assert status(n, "talking")["user_id"] == me["ayesha"]; finish(n, "ayesha")

def t_tell_agent():
    "The agent hears the queue before the caller comes on"
    conf(tell_agent="queue_and_wait"); state("bilal", "available"); t = time.time(); n = ring(); status(n, "talking"); slow = time.time() - t; finish(n, "bilal")
    conf(tell_agent="nothing"); t = time.time(); n = ring(); status(n, "talking"); fast = time.time() - t; finish(n, "bilal"); assert slow > fast + .4, (slow, fast)

def t_strategies():
    "Every ring order brings a caller to a free agent. In turn and by fewest calls everybody gets one"
    for u in AG: state(u, "available")
    for s in ("longest_idle", "round_robin", "fewest_calls", "ring_all", "linear", "random", "weighted", "skills"):
        conf(strategy=s); got = []; api(SUPER, "POST", "/platform/live-queues", {"op": "reset", "queue": f"q{Q1['id']}"}) # everybody starts with no calls today
        for i in range(3 if s in ("longest_idle", "round_robin", "fewest_calls") else 1):
            n = ring(); u = who(status(n, "talking")["user_id"]); got.append(u); finish(n, u); time.sleep(1.1 if s == "longest_idle" else 0) # Asterisk counts idle time in whole seconds
        print(f"    {s}: {', '.join(got)}", flush=True); assert len(got) == 1 or len(set(got)) == 3, (s, got)

def t_page():
    "The super admin sees Asterisk's queues, resets counters, and a company reads its own log"
    state("bilal", "available"); n = ring(); status(n, "talking"); d = api(SUPER, "GET", "/platform/live-queues"); q = next(q for q in d["queues"] if q["id"] == Q1["id"]); m = next(m for m in q["members"] if m["user_id"] == me["bilal"])
    assert q["loaded"] and m["state"] == "INUSE" and m["in_call"] and not m["different"], q
    finish(n, "bilal"); assert next(q for q in api(SUPER, "GET", "/platform/live-queues")["queues"] if q["id"] == Q1["id"])["completed"] >= 1
    api(SUPER, "POST", "/platform/live-queues", {"op": "reset", "queue": q["name"]}); assert next(q for q in api(SUPER, "GET", "/platform/live-queues")["queues"] if q["id"] == Q1["id"])["completed"] == 0
    assert api("admin", "GET", "/platform/live-queues", ok=False)[0] == 403 and api(SUPER, "POST", "/platform/live-queues", {"op": "reset", "queue": "x; y"}, ok=False)[0] == 400
    state("bilal", "break", "Tea"); x = ring(); status(x, "queued"); wait("the caller in Asterisk", lambda: any(e["call_id"] == x for q in api(SUPER, "GET", "/platform/live-queues")["queues"] for e in q["entries"])); w = next(q for q in api(SUPER, "GET", "/platform/live-queues")["queues"] if q["id"] == Q1["id"])
    for e in w["entries"]: assert api(SUPER, "POST", "/platform/live-queues", {"op": "remove", "queue": w["name"], "channel": e["channel"]}, ok=False)[0] == 400, "a real caller must not be removed here"
    state("bilal", "available"); status(x, "talking"); finish(x, "bilal"); rows = api("admin", "GET", "/r/queue_log?size=20")["rows"]; assert any(r["event"] == "CONNECT" and str(n) == str(r["call_id"]) and r["what"].startswith("Answered after") for r in rows), rows[:4]
    other = api("admin@bluebird.test", "GET", "/r/queue_log", ok=False); assert other[0] != 200 or not other[1]["rows"], other
    for t in ("ast_queues", "ast_queue_members", "ast_queue_rules", "queue_log"): assert "rows" in api(SUPER, "GET", f"/platform/asterisk/{t}"), t

def t_music():
    "Hold music of the company: its own files, one list for a queue, one for everybody, and none after the files are gone"
    for m in api("admin", "GET", "/r/hold_music")["rows"]: api("admin", "DELETE", f"/r/hold_music/{m['id']}")
    a, b = (api("admin", "POST", "/audio/tts", {"name": n, "text": n + " music for people who wait. " * 6, "lang": "en"})["id"] for n in ("Piano", "Guitar"))
    kept = Q1.get("music_id"); own = api("admin", "POST", "/r/hold_music", {"name": "Sales music", "files": [a, b]})["id"]; main = api("admin", "POST", "/r/hold_music", {"name": "House music", "files": [b], "main": True})["id"]
    try:
        assert api("admin@bluebird.test", "GET", "/r/hold_music")["rows"] == [] and api("admin@bluebird.test", "POST", "/r/hold_music", {"name": "Theirs", "files": [a]}, ok=False)[0] == 400, "files of another company"
        def heard(what, cls, times=1): return wait(f"{what} to be list {cls}", lambda: open(ROOT + "/run/log/moh.test").read().count(f"class 'm{cls}'") >= times, 10)
        pbx("core set verbose 3"); pbx("logger add channel moh.test verbose(3)"); conf(music_id=own); wait("the list of the queue", lambda: sql(f"SELECT musiconhold FROM ast_queues WHERE name='q{Q1['id']}'") == f"m{own}")
        assert sql(f"SELECT count(*) FROM musiconhold_entry WHERE name='m{own}'") == "2"; state("bilal", "break", "Tea"); n = ring(); status(n, "queued"); heard("the music of the queue", own)
        state("bilal", "available"); status(n, "talking"); act("bilal", n, "hold"); heard("the music on hold", own, 2); act("bilal", n, "resume"); finish(n, "bilal")
        conf(music_id=None); state("bilal", "break", "Tea"); n = ring(); status(n, "queued"); heard("the music of the house", main); customer_hangs_up(); ended(n); assert sql(f"SELECT musiconhold FROM ast_queues WHERE name='q{Q1['id']}'") == f"m{main}"
        api("admin", "DELETE", f"/r/audio_files/{b}"); assert api("admin", "GET", f"/r/hold_music/{own}")["files"] == [a]; assert sql(f"SELECT musiconhold FROM ast_queues WHERE name='q{Q1['id']}'") == "default", "an empty list is silence"
    finally:
        pbx("logger remove channel moh.test"); pbx("core set verbose 0"); os.path.exists(ROOT + "/run/log/moh.test") and os.remove(ROOT + "/run/log/moh.test"); conf(music_id=kept)
        for m in (own, main): api("admin", "DELETE", f"/r/hold_music/{m}", ok=False)
        api("admin", "DELETE", f"/r/audio_files/{a}", ok=False)
    assert sql(f"SELECT count(*) FROM musiconhold WHERE name IN ('m{own}','m{main}')") == "0"

def t_report():
    "The queue report counts waiting, leaving and each agent, for all queues or one"
    was = api("admin", "GET", f"/reports/queues?range=today&queue={Q1['id']}"); state("bilal", "available"); n = ring(); status(n, "talking"); time.sleep(2); finish(n, "bilal"); state("bilal", "break", "Tea"); x = ring(); status(x, "queued"); time.sleep(1); customer_hangs_up(); ended(x); logged(x, "ABANDON")
    now = api("admin", "GET", f"/reports/queues?range=today&queue={Q1['id']}"); get = lambda r, l, k, f, d=0: next((y[f] for y in r[l] if y["name"] == k), d)
    assert get(now, "left", "CONNECT", "n") == get(was, "left", "CONNECT", "n") + 1 and get(now, "left", "ABANDON", "n") == get(was, "left", "ABANDON", "n") + 1, now["left"]
    assert get(now, "agents", "Bilal Ahmed", "answered") == get(was, "agents", "Bilal Ahmed", "answered") + 1, now["agents"]; assert sum(w["answered"] + w["lost"] for w in now["waits"]) == sum(w["answered"] + w["lost"] for w in was["waits"]) + 2, now["waits"]
    other = next(q for q in api("admin", "GET", "/r/queues?size=50")["rows"] if q["id"] != Q1["id"]); r = api("admin", "GET", f"/reports/queues?range=today&queue={other['id']}"); assert get(r, "left", "CONNECT", "n") < get(now, "left", "CONNECT", "n") or not r["left"], r["left"]

def t_restart():
    "Asterisk restarts: agents, their states and the queue are back by themselves"
    pbx("core stop now"); time.sleep(1); subprocess.run(["asterisk", "-C", ROOT + "/run/etc/asterisk.conf"], env={**os.environ, "ODBCINI": ROOT + "/run/etc/odbc.ini"}, check=True)
    time.sleep(3); subprocess.run([ROOT + "/tests/world/up.sh", PHONE_PW], check=True, stdout=subprocess.DEVNULL); wait("the desk phones", lambda: all(agent(u)["registered"] for u in AG), 90)
    state("bilal", "available"); state("ayesha", "break", "Tea"); n = ring(); assert status(n, "talking", 40)["user_id"] == me["bilal"]; assert "paused:Tea" in show(), show(); finish(n, "bilal")

if __name__ == "__main__":
    names = sys.argv[1:] or [k[2:] for k, v in list(globals().items()) if k.startswith("t_") and v.__module__ == "__main__"]
    setup(); bad = 0; me.update({u: agent(u)["user_id"] for u in AG}); NUM.update(next(n for n in api("admin", "GET", "/r/numbers")["rows"] if n["number"] == "922135550101"))
    Q1.update(next(q for q in api("admin", "GET", "/r/queues?size=50")["rows"] if q["name"] == "Sales")); was = json.loads(sql(f"SELECT coalesce(json_agg(m),'[]') FROM queue_members m WHERE queue_id={Q1['id']}"))
    api("admin", "PATCH", f"/r/numbers/{NUM['id']}", {"dest_type": "queue", "dest_id": Q1["id"]})
    try:
        for n in names:
            t = time.time(); f = globals()["t_" + n]
            try: quiet(); base(); cells(*[(u, 1) for u in AG]); f(); print(f"PASS {n:14} {time.time()-t:5.1f}s  {f.__doc__}", flush=True)
            except Exception as e: bad += 1; print(f"FAIL {n:14} {type(e).__name__}: {str(e)[:900]}", flush=True)
    finally:
        quiet(); conf(**{f: Q1[f] for f in FIELDS}); api("admin", "PATCH", f"/r/numbers/{NUM['id']}", {"dest_type": NUM["dest_type"], "dest_id": NUM["dest_id"]})
        ids = ",".join(str(m["id"]) for m in was) or "0"; sql(f"DELETE FROM queue_members WHERE queue_id={Q1['id']} AND id NOT IN ({ids})")
        for m in was: sql(f"UPDATE queue_members SET level={m['level']},signed_in=true WHERE id={m['id']}")
        for e in api("admin", "GET", "/r/extensions")["rows"]: # the browser softphone gets its extensions back
            if e["number"] in AG.values(): api("admin", "PATCH", f"/r/extensions/{e['id']}", {"kind": "webrtc"})
    sys.exit(bad > 0)
