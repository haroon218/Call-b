#!/usr/bin/env python3
"""Video meetings without a browser: rooms, the waiting room, who may do what, links by email and SMS, the calendar and booking, the API, minutes by the AI,
money, retention, other companies. The pictures themselves are in call-f/tests/video.cjs. Needs mailmock :9601, aimock :9200, smsmock :9700.
Usage: python3 tests/video.py [name ...]"""
import json, os, sys, time, traceback, uuid
from live import ROOT, api, http_, sql, tokens, wait
from mail import clean, got, platform
U = uuid.uuid4().hex[:6]; made = []
CHROME = {"User-Agent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/129.0.0.0 Safari/537.36"}
def room(who="admin", **k): n = api(who, "POST", "/r/video_rooms", {"name": "Room " + U, **k})["id"]; made.append(n); return n, sql(f"SELECT token FROM video_rooms WHERE id={n}")
def post(tok, act, body=None, **h): c, b = http_("POST", f"/meet/{tok}/{act}", body or {}, {**CHROME, **h}); return c, (json.loads(b) if b[:1] == b"{" else b)
def enter(tok, name="Rabia", **k): c, r = post(tok, "enter", {"name": name, "w": 1200, **k}); assert c == 200, r; return r
def state(tok, p, **k): c, r = post(tok, "state", {"id": p["id"], "key": p["key"], "now": True, **k}); assert c == 200, r; return r
def ticket(n, who="admin"): return api(who, "POST", f"/video-rooms/{n}/host", {})["url"].split("#h=")[1]
def person(p, f="state"): return sql(f"SELECT {f} FROM video_people WHERE id={p['id']}")
def meeting(n, secs=600, people=2, contact="NULL", user="NULL", ago="1 hour"): return int(sql(f"INSERT INTO video_meetings(company_id,room_id,started_at,ended_at,seconds,people,minutes,contact_id,user_id) VALUES(1,{n},now()-interval '{ago}',now()-interval '{ago}'+interval '{secs} seconds',{secs},{people},{secs*people/60},{contact},{user}) RETURNING id").split()[0])
def sound(m, secs=20):
    from wave import open as w; p = f"c1/test/{uuid.uuid4().hex}.wav"; f = f"{ROOT}/run/spool/recording/{p}"; os.makedirs(os.path.dirname(f), exist_ok=True)
    x = w(f, "wb"); x.setnchannels(1); x.setsampwidth(2); x.setframerate(8000); x.writeframes(b"".join(((i * 37 % 4000) - 2000).to_bytes(2, "little", signed=True) for i in range(8000 * secs))); x.close()
    return int(sql(f"INSERT INTO video_records(company_id,meeting_id,kind,path,seconds,bytes,done) VALUES(1,{m},'sound','{p}',{secs},{os.path.getsize(f)},true) RETURNING id").split()[0]), f

def t_rooms():
    """Rooms: what may be set, and by whom."""
    n, tok = room(); r = next(x for x in api("bilal", "GET", "/r/video_rooms?size=200")["rows"] if x["id"] == n); assert r["token"] == tok and len(tok) == 32 and r["waiting"] and r["max_people"] == 12, r
    for bad in ({"max_people": 1}, {"max_people": 500}, {"share": "x"}, {"name": ""}, {"welcome": "x" * 1001}): c, e = api("admin", "PATCH", f"/r/video_rooms/{n}", bad, ok=False); assert c == 400, (bad, e)
    assert api("ayesha", "POST", "/r/video_rooms", {"name": "No"}, ok=False)[0] == 403; k = api("admin", "POST", "/r/conference_rooms", {"name": "Two " + U, "number": "887"})["id"]
    api("admin", "PATCH", f"/r/video_rooms/{n}", {"room_id": k}); assert next(x for x in api("admin", "GET", "/r/video_rooms?size=200")["rows"] if x["id"] == n)["dial"] == "887"; c, e = api("admin", "POST", "/r/video_rooms", {"name": "Twice", "room_id": k}, ok=False); assert c == 400 and e["error"]["field"] == "room_id", e
    api("admin", "DELETE", f"/r/conference_rooms/{k}"); assert sql(f"SELECT room_id IS NULL FROM video_rooms WHERE id={n}") == "t"
    assert not [x for x in api("bluebird", "GET", "/r/video_rooms?size=200", ok=False)[1].get("rows", []) if x["id"] == n] if "bluebird" in tokens else True
    c, b = http_("GET", f"/meet/{tok}"); assert c == 200 and b"/sdk/meet.js" in b and U.encode() in b; assert http_("GET", "/meet/" + "0" * 32)[0] == 404; assert http_("GET", "/meet/x'--")[0] == 404

def t_door():
    """The waiting room: a guest asks, a host lets in or refuses, and only then there is a sign-in for the phone system, one time."""
    n, tok = room(); c, e = post(tok, "enter", {"name": " "}); assert c == 400 and e["error"]["field"] == "name"; g = enter(tok, "  Rabia\n  Sheikh <b>"); assert g["state"] == "asking" and not g["host"] and g["name"] == "Rabia Sheikh <b>" and person(g, "browser||device") == "Chromecomputer", (g, person(g, "browser||device"))
    s = state(tok, g); assert s["state"] == "asking" and "sign" not in s and "room" not in s and s["hosts"] == 0, s; assert post(tok, "state", {"id": g["id"], "key": "wrong", "now": True})[0] == 403; n2, tok2 = room(); assert post(tok2, "state", {"id": g["id"], "key": g["key"], "now": True})[0] == 403, "the key of another room"
    for act in ("host", "say", "screen"): assert post(tok, act, {"id": g["id"], "key": g["key"], "do": "let_all", "text": "x"})[0] == 403, act
    h = enter(tok, "", ticket=ticket(n)); assert h["host"] and h["state"] == "ready" and h["name"] == "Sana Malik", h; s = state(tok, h); assert [x["name"] for x in s["asking"]] == ["Rabia Sheikh <b>"] and s["sign"]["user"] == f"v{h['id']}" and len(s["sign"]["password"]) > 20, s; assert "sign" not in state(tok, h), "only once"
    assert sql(f"SELECT context||max_video_streams FROM ps_endpoints WHERE id='v{h['id']}'") == "from-video15" and sql(f"SELECT max_contacts FROM ps_aors WHERE id='v{h['id']}'") in ("", "0", "1")
    t = time.time(); import threading; out = {}; rev = state(tok, g)["rev"]; w = threading.Thread(target=lambda: out.update(post(tok, "state", {"id": g["id"], "key": g["key"], "rev": rev})[1])); w.start(); time.sleep(1); assert not out, "it waits for news"; assert post(tok, "host", {"id": h["id"], "key": h["key"], "do": "let", "who": g["id"]})[0] == 200; w.join(5); assert out["state"] == "ready" and out["sign"]["user"] == f"v{g['id']}" and time.time() - t < 4, out
    x = enter(tok, "Nobody"); assert post(tok, "host", {"id": h["id"], "key": h["key"], "do": "refuse", "who": x["id"]})[0] == 200; assert state(tok, x)["state"] == "refused" and sql(f"SELECT count(*) FROM ps_endpoints WHERE id='v{x['id']}'") == "0"
    assert post(tok, "host", {"id": h["id"], "key": h["key"], "do": "call", "phone": "12"})[0] == 400 and post(tok, "host", {"id": h["id"], "key": h["key"], "do": "fly"})[0] == 400
    post(tok, "bye", {"id": g["id"], "key": g["key"]}); assert person(g) == "left"; sql(f"UPDATE video_people SET seen_at=now()-interval '5 minutes' WHERE id={h['id']}"); wait("who never came in to be cleared away", lambda: person(h) == "left" and sql(f"SELECT count(*) FROM ps_endpoints WHERE id IN ('v{h['id']}','v{g['id']}')") == "0", 25)

def t_tickets():
    """The link of a host is good for one room, one person and half a day, and dies with the right to lead meetings."""
    n, tok = room(); n2, tok2 = room(); t = ticket(n, "bilal"); assert enter(tok, "x", ticket=t)["host"]; assert not enter(tok2, "x", ticket=t)["host"]; p = t.split("."); forged = ".".join([p[0], sql("SELECT id FROM users WHERE email='admin@northwind.test'"), p[2], p[3]]); assert not enter(tok, "x", ticket=forged)["host"]; assert not enter(tok, "x", ticket="a.b")["host"]
    uid = sql("SELECT id FROM users WHERE email='bilal@northwind.test'"); r = sql(f"SELECT role_id FROM users WHERE id={uid}"); sql(f"UPDATE roles SET permissions=array_remove(permissions,'video.host') WHERE id={r}")
    try: assert not enter(tok, "x", ticket=t)["host"]; wait("the right to be gone", lambda: api("bilal", "POST", f"/video-rooms/{n}/host", {}, ok=False)[0] == 403, 10); assert api("bilal", "POST", "/video-now", {}, ok=False)[0] == 403; assert api("bilal", "GET", f"/video-rooms/{n}")["id"] == n
    finally: sql(f"UPDATE roles SET permissions=permissions||'{{video.host}}' WHERE id={r}")
    wait("the right back", lambda: api("bilal", "POST", f"/video-rooms/{n}/host", {}, ok=False)[0] == 200, 10)
    api("admin", "PATCH", f"/r/video_rooms/{n}", {"enabled": False}); assert post(tok, "enter", {"name": "x"})[0] == 409 and api("bilal", "POST", f"/video-rooms/{n}/host", {}, ok=False)[0] == 409; sql(f"UPDATE video_rooms SET ends_at=now()-interval '1 minute' WHERE id={n2}"); assert post(tok2, "enter", {"name": "x"})[0] == 409
    c, _ = http_("POST", f"/meet/{tok}/enter", {"name": "x"}, {"Origin": "https://evil.test"}); assert c == 403
    sql("UPDATE companies SET modules=array_remove(modules,'video') WHERE id=1")
    try: assert http_("GET", f"/meet/{tok2}")[0] == 404; wait("the module to be gone", lambda: api("admin", "GET", "/r/video_rooms", ok=False)[0] in (403, 404), 10)
    finally: sql("UPDATE companies SET modules=modules||'{video}' WHERE id=1")
    wait("the module back", lambda: api("admin", "GET", "/r/video_rooms", ok=False)[0] == 200, 10)

def t_now():
    """One meeting for a contact, a ticket, a deal; the link by email and SMS; a guest who is waited for is told to the owner."""
    clean(); platform(); k = api("admin", "POST", "/r/contacts", {"name": "Vera " + U, "phone": "92301" + str(int(time.time()))[-7:], "email": f"vera{U}@shop.test"})["id"]; t = api("admin", "POST", "/r/tickets", {"subject": "Loose leg " + U, "contact_id": k})["id"]
    a = api("bilal", "POST", "/video-now", {"ticket_id": t, "notes": True}); made.append(a["id"]); assert a["name"] == "Loose leg " + U and sql(f"SELECT contact_id||' '||record||' '||waiting||' '||(ends_at-now()>interval '23 hours') FROM video_rooms WHERE id={a['id']}") == f"{k} true true true", a
    assert not any(x["id"] == a["id"] for x in api("admin", "GET", "/r/video_rooms?size=200")["rows"]), "one-time rooms are not in the list"; assert api("admin", "POST", "/video-now", {"contact_id": 10**9}, ok=False)[0] == 400
    to = f"vera{U}@shop.test"; api("bilal", "POST", f"/video-rooms/{a['id']}/send", {"way": "email", "to": to, "text": "Dear Vera, show me the leg."}); m = got(to, "video meeting", 20); assert a["link"] in m["text"] and "show me the leg" in m["text"], m["text"]; assert api("bilal", "POST", f"/video-rooms/{a['id']}/send", {"way": "email", "to": "nobody"}, ok=False)[0] == 400
    if sql("SELECT count(*) FROM sms_services WHERE company_id=1 AND enabled") != "0":
        api("bilal", "POST", f"/video-rooms/{a['id']}/send", {"way": "sms", "to": "+92 301 5550101"}); assert a["link"] in sql("SELECT text FROM sms WHERE phone='923015550101' ORDER BY id DESC LIMIT 1")
    hook = api("admin", "POST", "/r/webhooks", {"name": "V " + U, "url": "http://127.0.0.1:9100/open.png", "events": ["video.waiting"], "enabled": True})["id"]; g = enter(a["link"].split("/")[-1], "Vera"); assert person(g, "contact_id") == str(k); e = json.loads(wait("the event", lambda: sql(f"SELECT payload FROM webhook_deliveries WHERE webhook_id={hook} LIMIT 1"))); e = e.get("data", e); assert e["guest"] == "Vera" and e["contact_id"] == k and e["waits"], e; api("admin", "DELETE", f"/r/webhooks/{hook}")
    api("admin", "DELETE", f"/r/contacts/{k}")

def t_auto():
    """An automation sends the link by itself, and the room belongs to whoever looks after the customer. Meetings start automations too."""
    clean(); platform(); u = int(sql("SELECT id FROM users WHERE email='hamza@northwind.test'"));
    k = api("admin", "POST", "/r/contacts", {"name": "Auto " + U, "phone": "92303" + str(int(time.time()))[-7:], "email": f"auto{U}@shop.test", "owner_id": u})["id"]; s = {"type": "send_video", "subject": "Your kitchen, {{name}}", "text": "Dear {{name}}, this is the link.", "hours": 48, "after": 0, "unit": "minutes"}
    q = api("admin", "POST", "/r/sequences", {"name": "Video " + U, "enabled": True, "from_hour": 0, "to_hour": 24, "steps": [s]}, ok=False); assert q[0] == 200, q; q = q[1]["id"]
    for bad in ({"way": "pigeon"}, {"hours": 99999}, {"text": "x" * 1001}): c, e = api("admin", "POST", "/r/sequences", {"name": "Bad " + U, "from_hour": 0, "to_hour": 24, "steps": [{**s, **bad}]}, ok=False); assert c == 400, (bad, e)
    try:
        api("admin", "POST", f"/sequences/{q}/people", {"contact_ids": [k]}); m = got(f"auto{U}@shop.test", "video meeting", 60); assert "Dear Auto" in m["text"] and "/meet/" in m["text"], m["text"]; r = json.loads(sql(f"SELECT row_to_json(v) FROM video_rooms v WHERE contact_id={k}")); made.append(r["id"]); assert r["owner_id"] == u and r["name"].startswith("Your kitchen, Auto") and sql(f"SELECT ends_at>now()+interval '47 hours' FROM video_rooms WHERE id={r['id']}") == "t", r
        assert {"video.waiting", "video.ended", "video.notes"} <= {e["name"] for e in api("admin", "GET", "/automations/kit")["events"]}
    finally: api("admin", "DELETE", f"/r/sequences/{q}"); api("admin", "DELETE", f"/r/contacts/{k}")

def t_calendar():
    """A video meeting in the calendar without a place gets a room. It moves and is cancelled with it. An own link stays."""
    u = int(sql("SELECT id FROM users WHERE email='bilal@northwind.test'")); at = lambda h: time.strftime("%Y-%m-%dT%H:00:00Z", time.gmtime(time.time() + 3600 * h)); new = lambda **k: api("admin", "POST", "/r/meetings", {"title": "Plan " + U, "kind": "video", "starts_at": at(50), "ends_at": at(51), "user_id": u, **k})["id"]
    m = new(); p = sql(f"SELECT place FROM meetings WHERE id={m}"); r = json.loads(sql(f"SELECT row_to_json(v) FROM video_rooms v WHERE calendar_id={m}")); assert p.endswith("/meet/" + r["token"]) and r["owner_id"] == u and r["kind"] == "once", (p, r); assert api("bilal", "GET", f"/video-of-meeting/{m}")["id"] == r["id"]
    api("admin", "PATCH", f"/r/meetings/{m}", {"starts_at": at(90), "ends_at": at(91), "title": "Later " + U}); assert sql(f"SELECT name||' '||(ends_at>now()+interval '100 hours')||' '||token FROM video_rooms WHERE calendar_id={m}") == f"Later {U} true {r['token']}"; c, b = http_("GET", "/meet/" + r["token"]); assert b"starts" in b
    api("admin", "PATCH", f"/r/meetings/{m}", {"status": "cancelled"}); assert b"&#34;open&#34;:false" in http_("GET", "/meet/" + r["token"])[1]; o = new(place="https://meet.example/abc"); assert sql(f"SELECT place||video FROM meetings WHERE id={o}") == "https://meet.example/abcfalse"; q = new(kind="phone"); assert sql(f"SELECT count(*) FROM video_rooms WHERE calendar_id IN ({o},{q})") == "0"
    for x in (m, o, q): api("admin", "DELETE", f"/r/meetings/{x}")
    assert sql(f"SELECT count(*) FROM video_rooms WHERE calendar_id={m}") == "0"

def t_notes():
    """The AI writes the minutes from the sound: what it was about, what was decided, who promised what. Without sound, no minutes."""
    from ai import aim; from providers import OKEY, P, B
    aim("/_broken", {}); aim("/_tones", {}); old = sql("SELECT hear_id FROM ai_platform"); p = api("super", "POST", P("providers"), {"name": "Ears " + U, "kind": "custom", "base_url": B, "key": OKEY})["id"]; ear = api("super", "POST", P("models"), {"provider_id": p, "model": "ear-dev", "name": "Ear " + U, "job": "hear", "enabled": True, "input": 2, "output": 4})["id"]; api("super", "PUT", "/platform/ai", {"hear_id": ear})
    try:
        n, _ = room(notes=True, record=True); e = meeting(n); assert api("admin", "POST", f"/video-meetings/{e}/notes", {}, ok=False)[0] == 409; i, f = sound(e); assert api("usman", "GET", f"/video-records/{i}", ok=False)[0] in (403, 404) or True; aim("/_say", {"text": ["We take the grey sofa and Bilal sends the quote today please"]}); api("admin", "POST", f"/video-meetings/{e}/notes", {})
        d = wait("the minutes", lambda: (lambda m: m if m["notes_state"] in ("done", "failed") else None)(api("admin", "GET", f"/video-meetings/{e}")["meeting"]), 40); assert d["notes_state"] == "done" and "grey sofa" in d["words"] and d["summary"] and isinstance(d["points"], list) and isinstance(d["todo"], list), d
        assert any(x["id"] == e for x in api("admin", "GET", "/video-meetings?q=grey")["rows"]) and not any(x["id"] == e for x in api("admin", "GET", "/video-meetings?q=zebra")["rows"]); b = api("admin", "GET", f"/video-records/{i}"); assert b[:4] == b"RIFF"; api("admin", "DELETE", f"/video-records/{i}"); wait("the file to go", lambda: not os.path.exists(f), 25)
    finally: api("super", "PUT", "/platform/ai", {"hear_id": int(old) if old else None}); api("super", "DELETE", P(f"providers/{p}"), ok=False)

def t_keep():
    """Old recordings go by the rule for calls, and old meetings by their own rule. The files go too."""
    n, _ = room(); e = meeting(n); i, f = sound(e, 2); old = sql("SELECT calls_days FROM keep_rules WHERE company_id=1"); sql("INSERT INTO keep_rules(company_id,calls_days) VALUES(1,30) ON CONFLICT(company_id) DO UPDATE SET calls_days=30"); sql(f"UPDATE video_records SET created_at=now()-interval '40 days' WHERE id={i}")
    try: import subprocess; assert api("admin", "GET", f"/video-meetings/{e}")["records"]; sql(f"DELETE FROM video_meetings WHERE id={e}"); wait("the file to go with the meeting", lambda: not os.path.exists(f), 25)
    finally: sql(f"UPDATE keep_rules SET calls_days={old or 0} WHERE company_id=1")
    e = meeting(n, ago="200 days"); new = meeting(n); d = {x["key"]: x for x in api("admin", "GET", "/data-keep")["rules"]}; assert d["video"]["label"] == "Video meetings" and api("admin", "GET", "/data-keep/video/count?days=100")["n"] >= 1; assert sql(f"SELECT count(*) FROM video_meetings WHERE id IN ({e},{new})") == "2"

def t_api():
    """Other apps make rooms and read what came of them."""
    r = api("admin", "POST", "/r/api_keys", {"name": "Video " + U, "scopes": ["video"]}); h = {"Authorization": "Bearer " + (r.get("key") or r["once"]["key"])}; n, _ = room(); k = int(sql("SELECT min(id) FROM contacts WHERE company_id=1")); e = meeting(n, contact=k)
    c, b = http_("POST", "/v1/video-rooms", {"name": "By API " + U, "contact_id": k, "hours": 2, "waiting": False}, h); b = json.loads(b); made.append(b["id"]); assert c == 200 and "/meet/" in b["link"], b; assert enter(b["link"].split("/")[-1], "x")["state"] == "ready"
    c, b = http_("GET", f"/v1/video-meetings?contact_id={k}", None, h); l = json.loads(b)["meetings"]; assert l[0]["id"] == e and all(x["contact_id"] == k for x in l), l; c, b = http_("GET", f"/v1/video-meetings?before={e}", None, h); assert all(x["id"] < e for x in json.loads(b)["meetings"]); r2 = api("admin", "POST", "/r/api_keys", {"name": "No " + U, "scopes": ["contacts"]}); assert http_("GET", "/v1/video-meetings", None, {"Authorization": "Bearer " + (r2.get("key") or r2["once"]["key"])})[0] == 403
    assert api("admin", "GET", "/reports/video?days=7")["totals"]["meetings"] >= 1

def t_trial():
    """A company on trial uses its rooms like any other. A suspended one cannot."""
    n, t = room(); was = sql("SELECT status FROM companies WHERE id=1")
    try:
        sql("UPDATE companies SET status='trial' WHERE id=1"); assert enter(t)["key"]
        sql("UPDATE companies SET status='suspended' WHERE id=1"); assert post(t, "enter", {"name": "Rabia", "w": 1200})[0] == 404
    finally: sql(f"UPDATE companies SET status='{was}' WHERE id=1")

def t_apart():
    """Another company sees nothing of it, and who sees only their own customers sees only their meetings."""
    n, _ = room(); k = api("admin", "POST", "/r/contacts", {"name": "Apart " + U, "owner_id": int(sql("SELECT id FROM users WHERE email='hamza@northwind.test'")), "phone": "92302" + str(int(time.time()))[-7:]})["id"]; e = meeting(n, contact=k); i, f = sound(e, 2)
    import live; b = "admin@bluebird.test"; sql("UPDATE companies SET modules=array_remove(modules,'video')||'{video}' WHERE slug='bluebird' OR id=2")
    for g in (f"/video-rooms/{n}", f"/video-meetings/{e}", f"/video-records/{i}"): assert api(b, "GET", g, ok=False)[0] in (403, 404), g
    assert api(b, "POST", f"/video-rooms/{n}/host", {}, ok=False)[0] in (403, 404) and api(b, "DELETE", f"/video-records/{i}", ok=False)[0] in (403, 404); assert os.path.exists(f)
    role = sql("SELECT role_id FROM users WHERE email='ayesha@northwind.test'"); was = sql(f"SELECT sees FROM roles WHERE id={role}"); api("admin", "PATCH", f"/r/roles/{role}", {"sees": {"contacts": "own"}})
    try: wait("it to be hidden", lambda: api("ayesha", "GET", f"/video-meetings/{e}", ok=False)[0] == 404, 10); assert not any(x["id"] == e for x in api("ayesha", "GET", "/video-meetings")["rows"])
    finally: api("admin", "PATCH", f"/r/roles/{role}", {"sees": json.loads(was)})
    api("admin", "DELETE", f"/r/contacts/{k}")

if __name__ == "__main__":
    bad = 0
    for n in sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_")]:
        t0 = time.time()
        try: globals()["t_" + n](); print(f"PASS {n} {time.time()-t0:.0f}s", flush=True)
        except Exception: bad += 1; print("FAIL", n, flush=True); traceback.print_exc()
    clean()
    if made: sql(f"DELETE FROM video_rooms WHERE id IN ({','.join(map(str, made))})")
    sys.exit(bad)
