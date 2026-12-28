#!/usr/bin/env python3
"""Encrypted carrier lines and silent recordings: real calls over TLS and SRTP, certificates that are wrong, pauses for card details.
Needs tests/world/up.sh and tests/aimock.py. Run all, or name parts: tests/secure.py lines pause"""
import array, io, json, os, re, socket, subprocess, sys, threading, time, wave
from live import AG, ROOT, SUPER, act, agent, api, call_in, ended, events, http_, last_id, new_call, pbx, quiet, setup, sql, state, status, view, wait, world
import calltext
from calltext import Talk, channels, done, play, put, tone
TLS = ROOT + "/run/world/tls"; g = {}
def pem(n): return open(f"{TLS}/{n}.pem").read()
def cid(e): return sql(f"SELECT id FROM extensions WHERE company_id=1 AND number='{e}'")
def rules(**k): return api("admin", "PUT", "/recording-rules", {"pause": True, "stop": True, "max_seconds": 120, "quiet": True, "card_fields": True, "pages": [], **k})
def refused(field, *a):
    r = api(*a, ok=False); assert isinstance(r, tuple), ("accepted", r); c, e = r; assert c == 400 and field in json.dumps(e), (c, e)
class role:
    "Somebody has another role for a moment."
    def __init__(s, who, name): s.id, s.new = agent(who)["user_id"], sql(f"SELECT id FROM roles WHERE company_id=1 AND name='{name}'")
    def __enter__(s): s.old = sql(f"SELECT role_id FROM users WHERE id={s.id}"); api("admin", "PATCH", f"/r/users/{s.id}", {"role_id": int(s.new)})
    def __exit__(s, *a): api("admin", "PATCH", f"/r/users/{s.id}", {"role_id": int(s.old)})
def pauses(n): return json.loads(sql(f"SELECT coalesce(json_agg(p ORDER BY id),'[]') FROM recording_pauses p WHERE call_id={n}"))
def files(n, k=0):
    "The files of the k-th recording of a call. Older databases left files with the same call numbers, so the row says which."
    p = json.loads(sql(f"SELECT json_agg(path ORDER BY id) FROM recordings WHERE call_id={n} AND kind='call'"))[k]; p = os.path.join(ROOT, "run/spool/recording", p); stem = p.removesuffix(".wav")
    return {x: f for x, f in (("main", p), ("in", stem + "-in.wav"), ("out", stem + "-out.wav")) if os.path.exists(f)}
def loud(path, a, b):
    "The loudest sample between two seconds of a file."
    with wave.open(path) as w: r = w.getframerate(); w.setpos(min(w.getnframes(), int(a * r))); s = array.array("h", w.readframes(max(0, int((b - a) * r))))
    return max(map(abs, s), default=0)
def pitch(path, a, b):
    "The pitch of a tone, to know which sentence it is. 0 is silence."
    with wave.open(path) as w: r = w.getframerate(); w.setpos(min(w.getnframes(), int(a * r))); s = array.array("h", w.readframes(int((b - a) * r)))
    return 0 if max(map(abs, s), default=0) < 200 else round(sum((x < 0) != (y < 0) for x, y in zip(s, s[1:])) / 2 / (b - a))
def rec(n): return json.loads(wait("the recording", lambda: sql(f"SELECT row_to_json(r) FROM recordings r WHERE call_id={n} AND kind='call' ORDER BY id LIMIT 1")))
def silent(n, k=0, pad=.6):
    "The recording is silent in the gap and has sound around it."
    r = rec(n); a, b, why = r["gaps"][k]; f = files(n); p = f.get("main") or next(iter(f.values()))
    for name, x in f.items(): assert loud(x, a + pad, b - pad) < 200, (name, a, b, loud(x, a + pad, b - pad))
    assert loud(p, 0, a) > 1500, ("sound before", loud(p, 0, a)); return r, a, b, p

def t_setup():
    sql("DELETE FROM trunks WHERE name LIKE 'T %'"); setup(); rules()

def trunk(name, **k):
    b = {"name": "T " + name, "host": "carrier.test", "port": 5061, "mode": "ip", "transport": "transport-tls", "media": "srtp_only", "enabled": True, **k}
    i = api("super", "POST", "/r/shared_trunks", b)["id"]; g[name] = i; return i
def check(i): return api("super", "POST", f"/platform/trunks/{i}/tls", {})
def out_via(i, number, who="bilal"):
    "Dials with only this carrier, and gives the call."
    sql(f"UPDATE outbound_routes SET enabled=false WHERE company_id=1; DELETE FROM outbound_routes WHERE name='T way'; INSERT INTO outbound_routes(company_id,name,prefix,trunk_id,priority) VALUES (1,'T way','',{i},1)")
    a = last_id(); state(who, "available"); api(who, "POST", "/desk/dial", {"number": number}); return new_call(a)

def t_certs():
    "A certificate is checked: known, unknown authority, own authority, wrong name, nobody there"
    refused("media", "super", "POST", "/r/shared_trunks", {"name": "T x", "host": "carrier.test", "mode": "ip", "transport": "transport-udp", "media": "srtp_only"})
    refused("ca", "super", "POST", "/r/shared_trunks", {"name": "T x", "host": "carrier.test", "mode": "ip", "transport": "transport-tls", "ca": "hello"})
    r = check(trunk("strict no ca", host="strict.test", port=5062)); assert not r["ok"] and r["why"], r; print("   ", r["why"])
    r = check(trunk("strict", host="strict.test", port=5062, ca=pem("ca2"))); assert r["ok"] and "Authority of a carrier" in r["issuer"] and r["until"], r
    r = check(trunk("wrong name", host="strict.test", port=5061, ca=pem("ca"))); assert not r["ok"] and "name" in r["why"].lower() or "strict.test" in r["why"], r; print("   ", r["why"])
    r = check(trunk("closed", port=5999)); assert not r["ok"], r; print("   ", r["why"])
    r = check(trunk("no tls", port=5080)); assert not r["ok"], r; print("   ", r["why"])
    r = check(trunk("good", ca=pem("ca"))); assert r["ok"] and r["version"], r
    row = next(x for x in api("super", "GET", "/r/shared_trunks?size=200")["rows"] if x["id"] == g["strict"]); assert row["encrypted"] and row["tls_ok"] and row["tls_issuer"], row
    assert api("bilal", "POST", f"/trunks/{g['good']}/tls", {}, ok=False)[0] in (403, 404)

def t_lines():
    "A call out and a call in over TLS with encrypted sound; a line that only takes encrypted sound refuses plain"
    i = g.get("good") or trunk("good", ca=pem("ca")); keep = sql("SELECT coalesce(string_agg(id::text,','),'0') FROM outbound_routes WHERE company_id=1 AND enabled")
    try:
        n = out_via(i, "03005551201"); status(n, "talking", 30); time.sleep(2)
        assert sql(f"SELECT secure FROM calls WHERE id={n}") == "both", (sql(f"SELECT secure FROM calls WHERE id={n}"), pbx("pjsip show channels"))
        act("bilal", n, "hangup"); ended(n); assert files(n) and loud(files(n)["main"], 0, 2) > 500, "sound came through"
        s = g.get("strict") or trunk("strict", host="strict.test", port=5062, ca=pem("ca2"))
        n = out_via(s, "03005551202"); status(n, "talking", 30); time.sleep(1); assert sql(f"SELECT secure FROM calls WHERE id={n}") == "both"; act("bilal", n, "hangup"); ended(n)
        t = trunk("tcp", port=5080, transport="transport-tcp", media="plain"); n = out_via(t, "03005551203"); status(n, "talking", 30); time.sleep(1); assert sql(f"SELECT secure FROM calls WHERE id={n}") == ""; act("bilal", n, "hangup"); ended(n)
        assert "transport=tcp" in pbx(f"pjsip show aor t{t}"), pbx(f"pjsip show aor t{t}")
        api("super", "PATCH", f"/r/shared_trunks/{t}", {"media": "srtp_maybe"}, ok=False)
    finally: sql(f"DELETE FROM outbound_routes WHERE name='T way'; UPDATE outbound_routes SET enabled=true WHERE id IN ({keep})")
    quiet()

def t_inbound():
    "A call in over TLS with encrypted sound; the same line refuses a call without encryption"
    t1 = next(x for x in api("admin", "GET", "/r/trunks?size=200")["rows"] if x["id"] == 1); state("bilal", "available")
    try:
        api("admin", "PATCH", "/r/trunks/1", {"transport": "transport-tls", "media": "srtp_only", "ca": pem("ca")}); time.sleep(2)
        a = last_id(); os.environ["VIA"] = "secure"; call_in("922135550102", "stay", "923005551007"); n = new_call(a); status(n, "talking"); time.sleep(1.5); assert sql(f"SELECT secure FROM calls WHERE id={n}") == "both", sql(f"SELECT secure FROM calls WHERE id={n}"); act("bilal", n, "hangup"); ended(n); time.sleep(1); state("bilal", "available")
        a = last_id(); os.environ["VIA"] = "plain"; call_in("922135550102", "stay", "923005551008"); time.sleep(6); assert sql(f"SELECT count(*) FROM calls WHERE id>{a} AND answered_at IS NOT NULL") == "0", "a plain call must not get in"
        api("admin", "PATCH", "/r/trunks/1", {"media": "srtp_maybe"}); time.sleep(2); a = last_id(); call_in("922135550102", "stay", "923005551009"); n = new_call(a); status(n, "talking"); time.sleep(1); print("    encrypted when possible, over UDP:", repr(sql(f"SELECT secure FROM calls WHERE id={n}"))); act("bilal", n, "hangup"); ended(n)
    finally: os.environ.pop("VIA", 0); api("admin", "PATCH", "/r/trunks/1", {k: t1[k] for k in ("transport", "media", "ca")}); time.sleep(1)
    quiet()

def t_pause():
    "Pause and go on: silent for everybody, the length stays, the time limit ends it, more time makes it longer, and the end of the call too"
    rules(max_seconds=15); t = Talk(); t.c("One two three.", 2, .3); act("bilal", t.id, "rec_pause"); v = view(t.id); assert v["paused"] and v["pause_ends"], v
    t.c("Four one one one.", 3, .4); act("bilal", t.id, "rec_resume"); assert not view(t.id).get("paused"); t.c("Thank you a lot.", 2, .3)
    act("bilal", t.id, "rec_pause"); t.c("It goes on by itself.", 2, .2); wait("the limit", lambda: not (view(t.id) or {}).get("paused"), 20); t.c("After the limit.", 2, .3)
    act("bilal", t.id, "rec_pause"); time.sleep(9); act("bilal", t.id, "rec_pause"); time.sleep(9); assert view(t.id).get("paused"), "more time"
    r = t.end(); p = pauses(t.id); assert [x["ended_by"] for x in p] == ["person", "limit", "call"] and all(x["how"] == "button" for x in p), p
    x, a, b, main = silent(t.id); assert len(x["gaps"]) == 3 and abs(x["seconds"] - r["talk_seconds"]) <= 2, (x, r); assert loud(main, b + .3, b + 2.2) > 1500, "sound after"; silent(t.id, 1)
    d = api("admin", "GET", f"/calls/{t.id}"); assert d["recordings"][0]["gaps"], d["recordings"]; assert "recording_paused" in events(t.id) and "recording_resumed" in events(t.id), events(t.id)

def t_rules():
    "The rules: who may pause, who may stop, and what is refused"
    refused("max_seconds", "admin", "PUT", "/recording-rules", {"pause": True, "max_seconds": 5}); assert api("bilal", "PUT", "/recording-rules", {"pause": False}, ok=False)[0] == 403
    rules(stop=False, pages=["/pay*", " ", "/pay*"]); assert api("admin", "GET", "/recording-rules")["pages"] == ["/pay*"]; assert api("bilal", "GET", "/desk")["recording"]["stop"] is False
    t = Talk()
    with role("bilal", "Agent"): assert api("bilal", "POST", f"/calls/{t.id}/act", {"op": "record"}, ok=False)[0] in (403, 409), "an agent must not stop it"
    with role("ayesha", "Agent"): r = api("ayesha", "POST", f"/calls/{t.id}/act", {"op": "rec_pause"}, ok=False); assert r[0] == 409, r
    rules(pause=False)
    with role("bilal", "Agent"): assert api("bilal", "POST", f"/calls/{t.id}/act", {"op": "rec_pause"}, ok=False)[0] in (403, 409); assert not pauses(t.id)
    rules(); act("bilal", t.id, "rec_pause", how="page"); act("bilal", t.id, "record"); t.end(); p = pauses(t.id); assert p[0]["how"] == "page" and p[0]["ended_at"], p

def t_listen():
    "A supervisor hears nothing during a pause and hears again after it"
    rules(); t = Talk(); sup, agt = (sql(f"SELECT id FROM roles WHERE company_id=1 AND name='{x}'") for x in ("Supervisor", "Agent")); hid = agent("hamza")["user_id"]; api("admin", "PATCH", f"/r/users/{hid}", {"role_id": int(sup)})
    try:
        old = {c[0] for c in channels()}; api("hamza", "POST", f"/calls/{t.id}/monitor", {"mode": "listen"}); ch = wait("their phone", lambda: next((c[0] for c in channels() if c[0] not in old), None)); time.sleep(1)
        world(f"channel redirect {ch} caller,guided,1"); time.sleep(.5); uid = world(f"core show channel {ch}"); uid = re.search(r"UniqueID: (\S+)", uid)[1]
        t.c("They can hear me now.", 2, .3); act("bilal", t.id, "rec_pause"); t.c("They can not hear me.", 3, .3); act("bilal", t.id, "rec_resume"); time.sleep(.5); t.c("Hello again my friend.", 2, .5)
        api("hamza", "POST", f"/calls/{t.id}/monitor", {"mode": ""}); time.sleep(1); f = f"{ROOT}/run/world/heard/{uid}.wav"
        # the file has no time in which their phone got nothing, so the pitch says which sentences came through
        got = {pitch(f, i / 4, i / 4 + .25) // 20 for i in range(int(wave.open(f).getnframes() / 2000))}; near = lambda x: bool(got & {calltext.TEXT[x] // 20 + k for k in (-1, 0, 1)})
        assert near("They can hear me now.") and near("Hello again my friend.") and not near("They can not hear me."), (got, calltext.TEXT)
    finally: api("admin", "PATCH", f"/r/users/{hid}", {"role_id": int(agt)})
    t.end()

def t_keys():
    "*9 on a desk phone pauses, and *9 again lets it go on"
    rules(); t = Talk(); t.c("One two three.", 2, .3); world(f"channel redirect {t.agent} caller,key*9,1"); wait("the pause", lambda: view(t.id).get("paused"), 6); time.sleep(2.5); world(f"channel redirect {t.agent} caller,key*9,1"); wait("the end of it", lambda: not view(t.id).get("paused"), 6); t.end(); p = pauses(t.id); assert len(p) == 1 and p[0]["how"] == "keys" and p[0]["ended_by"] == "person", p; silent(t.id, 0, .8)

def t_transfer():
    "A pause ends well when the call moves to somebody else"
    rules(); t = Talk(); t.c("One two three.", 2, .3); state("ayesha", "available"); act("bilal", t.id, "rec_pause"); time.sleep(2); act("bilal", t.id, "transfer", type="extension", id=int(cid(102))); wait("ayesha to talk", lambda: agent("ayesha")["state"] == "on_call"); time.sleep(2)
    v = view(t.id); act("ayesha", t.id, "rec_resume", ok=False) if v.get("paused") else None; time.sleep(2); act("ayesha", t.id, "hangup"); ended(t.id); p = pauses(t.id); assert p and all(x["ended_at"] for x in p), p; silent(t.id); state("ayesha", "offline")

def t_api():
    "Another program pauses over the API, with its right only"
    rules(); t = Talk(); k = api("admin", "POST", "/r/api_keys", {"name": "T pause", "scopes": ["calls"]})["key"]; h = {"Authorization": "Bearer " + k}
    c, b = http_("POST", f"/v1/calls/{t.id}/recording", {"action": "pause"}, h); assert c == 200, (c, b); time.sleep(2); assert view(t.id)["paused"]
    assert http_("POST", f"/v1/calls/{t.id}/recording", {"action": "fly"}, h)[0] == 400; assert http_("POST", "/v1/calls/99999999/recording", {"action": "pause"}, h)[0] in (404, 409)
    c, b = http_("POST", f"/v1/calls/{t.id}/recording", {"action": "resume"}, h); assert c == 200, (c, b); t.end(); assert pauses(t.id)[0]["how"] == "api" and pauses(t.id)[0]["ended_by"] == "api", pauses(t.id)
    no = api("admin", "POST", "/r/api_keys", {"name": "T no", "scopes": ["orders"]})["key"]; assert http_("POST", f"/v1/calls/{t.id}/recording", {"action": "pause"}, {"Authorization": "Bearer " + no})[0] == 403

def t_report():
    "The list of pauses adds up, and another company sees none of it"
    d = api("admin", "GET", "/recording-pauses?period=7d"); n = int(sql("SELECT count(*) FROM recording_pauses WHERE company_id=1")); assert d["totals"]["pauses"] == n == len(d["rows"]) and d["totals"]["limits"] >= 1, (d["totals"], n)
    x = api("admin", "GET", "/recording-pauses?period=7d&limit=1"); assert x["rows"] and all(r["ended_by"] == "limit" for r in x["rows"]); x = api("admin", "GET", "/recording-pauses?period=7d&how=api"); assert x["rows"] and all(r["how"] == "api" for r in x["rows"])
    assert api("ayesha", "GET", "/recording-pauses?period=7d", ok=False)[0] == 403; x = api("admin@bluebird.test", "GET", "/recording-pauses?period=7d", ok=False); assert isinstance(x, tuple) or not x["rows"], x

def t_numbers():
    "A card number that was recorded is cut out of the sound as well"
    if "ear" not in calltext.g: calltext.t_setup()
    rules(); put(enabled=True, min_seconds=5, hide_numbers=True, silence_numbers=True); t = Talk(); t.a("Your card please.", 2); t.c("My card is 4111 1111 1111 1111.", 3, 1.8); t.a("Thank you very much.", 2); t.end(); done(t.id)
    x = wait("the silence", lambda: (r := rec(t.id))["gaps"] and r); assert x["gaps"][0][2] == "number", x; silent(t.id, 0, .3); f = files(t.id); tones = [pitch(f["main"], i / 2, i / 2 + .5) for i in range(int(x["seconds"] * 2))]; assert loud(f["main"], x["gaps"][0][1], x["seconds"]) > 1500, ("the rest stays", x, tones, calltext.TEXT); put(silence_numbers=False)

if __name__ == "__main__":
    names = sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_") and k != "t_setup"]; bad = 0; t_setup()
    for n in names:
        f = globals()["t_" + n]
        try: f(); print("ok   ", f.__doc__, flush=True)
        except Exception as e: import traceback; bad += 1; print("FAIL ", f.__doc__, "\n     ", repr(e)[:900]); traceback.print_exc(limit=-3); quiet()
    sql("DELETE FROM outbound_routes WHERE name='T way'; DELETE FROM trunks WHERE name LIKE 'T %'"); rules(); sys.exit(bad > 0)
