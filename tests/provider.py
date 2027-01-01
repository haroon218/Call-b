#!/usr/bin/env python3
"""Help from the provider, and its access to a company only with permission: conversations, files, notes, asking, allowing, refusing, looking only, ending at once, emergencies, visits and the report.
Needs mailmock :9600. Changes the rule of the platform for a moment, so never beside another suite. Usage: python3 tests/provider.py [name ...]"""
import json, os, sys, time, traceback, uuid
from live import api, http_, sql, wait, tokens, ENV, PORT
from mail import got, clean, platform
from points import Own, PW
U = uuid.uuid4().hex[:6]; S = "super"
def code(r, c, k=""): assert r[0] == c and (not k or r[1]["error"]["code"] == k), (r, c, k); return r[1]["error"]
def inside(c, method="GET", path="/r/contacts", data=None):
    "A request of the platform inside a company."
    api(S, "GET", "/me"); s, b = http_(method, "/api" + path, data, {"Authorization": "Bearer " + tokens[S][0], "X-Company": str(c.id)})
    try: return s, json.loads(b or b"null")
    except ValueError: return s, b
def setup(**k): d = {**api(S, "GET", "/platform/help-setup"), **k}; return api(S, "PUT", "/platform/help-setup", d)
def door(c, do, ok=True, **k): return api(S, "POST", f"/platform/companies/{c.id}/entry/{do}", {"level": "look", "hours": 2, "reason": "The queue is silent", **k}, ok=ok)
def state(c): return api(S, "GET", f"/platform/companies/{c.id}/entry")
def files(who, path, *l, ok=True):
    b = uuid.uuid4().hex; d = b"".join(f'--{b}\r\nContent-Disposition: form-data; name="file"; filename="{n}"\r\nContent-Type: {m}\r\n\r\n'.encode() + x + b"\r\n" for n, m, x in l) + f"--{b}--\r\n".encode()
    import http.client
    api(who, "GET", "/me"); h = http.client.HTTPConnection("127.0.0.1", PORT); h.request("POST", "/api" + path, d, {"Authorization": "Bearer " + tokens[who][0], "Content-Type": "multipart/form-data; boundary=" + b}); r = h.getresponse(); x = json.loads(r.read()); assert not ok or r.status == 200, (r.status, x); return x if ok else (r.status, x)
def second(c, role="Agent"):
    "Another person in the company, signed in with an own password."
    e = f"{role.lower()[:3]}{uuid.uuid4().hex[:5]}@{U}.test"; r = [x for x in c.do("GET", "/r/roles")["rows"] if x["name"] == role][0]["id"]; c.do("POST", "/r/users", {"name": role + " Two", "email": e, "password": "Own-Pass-2027", "role_id": r})
    s, b = http_("POST", "/api/auth/login", {"email": e, "password": "Own-Pass-2027"}); t = json.loads(b)["access"]
    if json.loads(http_("GET", "/api/me", None, {"Authorization": "Bearer " + t})[1])["must_change_password"]: http_("POST", "/api/me/password", {"current": "Own-Pass-2027", "next": "Own-Pass-2028"}, {"Authorization": "Bearer " + t}); t = json.loads(http_("POST", "/api/auth/login", {"email": e, "password": "Own-Pass-2028"})[1])["access"]
    tokens[e] = (t, time.time()); return e

def t_closed():
    """Once somebody of a company has signed in, the platform stays outside. Before, it can set the company up."""
    m = f"new{U}"; r = api(S, "POST", "/platform/companies", {"name": "Fresh " + U, "slug": m, "timezone": "Asia/Karachi", "country_code": "92", "max_users": 5, "modules": ["crm"], "admin_name": "Owner", "admin_email": f"o@{m}.test"})
    class C: id = r["id"]
    assert state(C)["why"] == "new" and inside(C)[0] == 200; api(S, "POST", f"/platform/companies/{C.id}/open"); http_("POST", "/api/auth/login", {"email": f"o@{m}.test", "password": r["admin_password"]}); assert state(C)["why"] == ""
    code(inside(C), 403, "need_access"); code(api(S, "POST", f"/platform/companies/{C.id}/open", {}, ok=False), 403, "need_access"); assert api(S, "GET", f"/platform/companies/{C.id}")["company"]["id"] == C.id, "its own page stays"
    for p in ("/me", "/r/deals", "/records/contacts/export", "/audit"): assert inside(C, path=p)[0] in (403, 404), p
    api(S, "DELETE", f"/r/companies/{C.id}", ok=False)

def t_ask():
    """Ask, allow with fewer rights, look but not change, end at once; everything is written down for both."""
    with Own("crm") as c:
        k = c.one(); ag = second(c); platform(); code(door(c, "ask", ok=False, reason=" "), 400); code(door(c, "ask", ok=False, hours=0), 400); code(door(c, "ask", ok=False, level="all"), 400)
        door(c, "ask", level="change", hours=48); code(door(c, "ask", ok=False), 409); code(inside(c), 403, "need_access"); m = got(c.me, "asks to come into your account for 2 days"); assert "The queue is silent" in m["text"], m
        p = c.do("GET", "/provider-access"); a = p["rows"][0]; assert (a["state"], a["level"], a["hours"], p["entry"], p["rule"]) == ("asked", "change", 48, "ask", "ask") and c.do("GET", "/badges")["provider-access"] == 1
        for who in (ag, "admin", S): assert api(who, "POST", f"/provider-access/{a['id']}/allow", {"level": "look", "hours": 1}, ok=False)[0] in (403, 404, 409), who
        c.do("POST", f"/provider-access/{a['id']}/allow", {"level": "look", "hours": 3, "answer": "Only look, please"}); e = state(c); assert (e["why"], e["level"]) == ("allowed", "look") and e["rows"][0]["answer"] == "Only look, please" and e["rows"][0]["decided_name"] == "Owner"
        left = float(sql(f"SELECT extract(epoch FROM until-now())/3600 FROM prov_access WHERE id={a['id']}")); assert 2.9 < left <= 3, left
        g = inside(c, path="/me")[1]["guest"]; assert g["level"] == "look" and g["until"]; assert inside(c)[1]["total"] == 1
        for me, pa, d in (("POST", "/r/contacts", {"name": "X"}), ("PATCH", f"/r/contacts/{k}", {"name": "X"}), ("DELETE", f"/r/contacts/{k}", None), ("PUT", "/provider-access", {"entry": "always"}), ("POST", "/provider-access", {"level": "change", "hours": 9})): code(inside(c, me, pa, d), 403, "only_look")
        assert inside(c, "POST", "/segments/preview", {"rules": []})[0] != 403 or inside(c, "POST", "/segments/preview", {"rules": []})[1]["error"]["code"] != "only_look", "a preview changes nothing"
        v = c.do("GET", "/provider-access")["visits"][0]; assert v["here"] and v["changes"] == 0 and v["level"] == "look", v
        c.do("POST", f"/provider-access/{a['id']}/end"); code(inside(c), 403, "need_access"); code(c.do("POST", f"/provider-access/{a['id']}/end", ok=False), 409); assert not c.do("GET", "/provider-access")["visits"][0]["here"]; p = c.do("GET", "/provider-access")["rows"][0]; assert p["state"] == "over" and p["ended_name"] == "Owner"

def t_change():
    """With the right to change, changes are counted for the company, but a guest never decides about guests."""
    with Own("crm") as c:
        c.do("POST", "/provider-access", {"level": "change", "hours": 1, "reason": "Please set up our fields"}); e = state(c); assert e["why"] == "allowed" and e["level"] == "change"
        for i in range(3): assert inside(c, "POST", "/r/contacts", {"name": f"G{i}", "phone": f"+92300555{i}{c.id % 1000:03d}"})[0] == 200
        for me, pa, d in (("PUT", "/provider-access", {"entry": "always"}), ("POST", "/provider-access", {"level": "change", "hours": 700}), ("POST", "/provider-help", {"subject": "x", "text": "y"})): code(inside(c, me, pa, d), 403, "forbidden")
        v = wait("the changes", lambda: (x := c.do("GET", "/provider-access")["visits"][0]) and x["changes"] == 3 and x); assert v["name"] and v["why"] == "allowed"
        l = c.do("GET", "/provider-access")["visits"]; assert len(l) == 1, "one visit, not one for each request"
        door(c, "ask", level="change", hours=5); a = c.do("GET", "/provider-access")["rows"][0]; c.do("POST", f"/provider-access/{a['id']}/refuse", {"answer": "Not today"}); assert state(c)["why"] == "allowed", "what was allowed goes on"; r = state(c)["rows"]; assert r[0]["state"] == "refused" and r[0]["answer"] == "Not today"
        new = lambda: api(S, "POST", f"/platform/companies/{c.id}/people", {"name": "Back door", "email": f"b{U}@x.test", "role_id": int(sql(f"SELECT min(id) FROM roles WHERE company_id={c.id}"))}, ok=False); door(c, "end"); code(new(), 403, "need_access"); code(inside(c), 403, "need_access"); door(c, "ask"); door(c, "withdraw"); assert c.do("GET", "/badges")["provider-access"] == 0; code(door(c, "withdraw", ok=False), 409)

def t_time():
    """When the time is over, the door closes by itself, also on open panels."""
    with Own("crm") as c:
        c.do("POST", "/provider-access", {"level": "look", "hours": 1}); assert inside(c)[0] == 200
        sql(f"UPDATE prov_access SET until=now()+interval '2 seconds' WHERE company_id={c.id}"); time.sleep(2.3); code(inside(c), 403, "need_access"); wait("the end", lambda: sql(f"SELECT state FROM prov_access WHERE company_id={c.id}") == "over", 25)
        c.do("PUT", "/provider-access", {"entry": "always"}); assert state(c)["why"] == "always" and inside(c, "POST", "/r/contacts", {"name": "A"})[0] == 200; c.do("PUT", "/provider-access", {"entry": "ask"}); code(inside(c), 403, "need_access"); code(c.do("PUT", "/provider-access", {"entry": "free"}, ok=False), 400)

def t_emergency():
    """In an emergency with the own password, for one hour, and the company hears about it at once. The platform can switch that off."""
    with Own("crm") as c:
        pw = ENV["SEED_PASSWORD"]; platform(); code(door(c, "emergency", ok=False, password="wrong"), 400); code(door(c, "emergency", ok=False, password=pw, reason=""), 400); door(c, "emergency", password=pw, reason="Calls run in a loop"); e = state(c); assert (e["why"], e["level"]) == ("emergency", "change") and inside(c)[0] == 200
        m = got(c.me, "without asking"); assert "Calls run in a loop" in m["text"]; a = c.do("GET", "/provider-access")["rows"][0]; assert a["emergency"]; c.do("POST", f"/provider-access/{a['id']}/end"); code(inside(c), 403, "need_access")
        try: setup(emergency=False); assert not state(c)["emergency"]; code(door(c, "emergency", ok=False, password=pw), 403); setup(entry="free"); assert state(c)["why"] == "free" and inside(c)[0] == 200 and c.do("GET", "/provider-access")["rule"] == "free" and c.do("GET", "/provider-access")["visits"][0]["why"] == "free"
        finally: setup(emergency=True, entry="ask")
        code(inside(c), 403, "need_access")

def t_help():
    """A request with a file, the answer with a file, a private note, solved, asked again, and whether they were happy."""
    with Own("crm") as c:
        box = f"desk@{U}.test"; setup(email=box); ag = second(c); platform()
        f = files(c.me, "/provider-help/files", ("error.png", "image/png", b"\x89PNG\r\n\x1a\n" + b"1" * 50), ("list.csv", "text/csv", b"a,b\n1,2"))["files"]; code(files(c.me, "/provider-help/files", ("a.exe", "application/octet-stream", b"MZ1"), ok=False), 400)
        for fld, d in (("subject", {"text": "x"}), ("text", {"subject": "x"}), ("topic", {"subject": "x", "text": "y", "topic": "Nothing"}), ("files", {"subject": "x", "text": "y", "files": [999999999]})): assert code(c.do("POST", "/provider-help", d, ok=False), 400)["field"] == fld, d
        n = c.do("POST", "/provider-help", {"topic": "Problem", "subject": "No sound " + U, "text": "Callers hear nothing.", "urgent": True, "page": "/queues", "files": [x["id"] for x in f]})["id"]; m = got(box, "needs help urgently: No sound"); assert "Callers hear nothing" in m["text"]
        assert api(S, "GET", "/platform/todo")["p-help"] >= 1; l = api(S, "GET", f"/platform/help?q=No sound {U}".replace(" ", "%20"))["rows"]; assert [x["id"] for x in l] == [n] and l[0]["urgent"] and l[0]["page"] == "/queues"; assert not api(S, "GET", "/platform/help?q=100%25_")["rows"]
        o = api(S, "GET", f"/platform/help/{n}"); assert len(o["messages"]) == 1 and [x["name"] for x in o["messages"][0]["files"]] == ["error.png", "list.csv"] and o["email"] == c.me; assert http_("GET", f"/api/platform/help-files/{f[1]['id']}", None, {"Authorization": "Bearer " + tokens[S][0]}) == (200, b"a,b\n1,2") and http_("GET", f"/api/provider-help/files/{f[1]['id']}", None, {"Authorization": "Bearer " + tokens[c.me][0]})[0] == 200
        for who, want in ((ag, 403), ("admin", 404)): assert api(who, "GET", f"/provider-help/{n}", ok=False)[0] == want and api(who, "GET", f"/provider-help/files/{f[0]['id']}", ok=False)[0] == want, who
        api(S, "POST", f"/platform/help/{n}/notes", {"text": "Secret thought " + U}); g = files(S, f"/platform/companies/{c.id}/help-files", ("how.pdf", "application/pdf", b"%PDF-1.4 x"))["files"][0]; api(S, "POST", f"/platform/help/{n}/messages", {"text": "Please restart the phone.", "files": [g["id"]]})
        assert "restart the phone" in got(c.me, "Your provider answered: No sound")["text"]; assert c.do("GET", "/badges")["provider-help"] == 1; x = c.do("GET", f"/provider-help/{n}"); assert "Secret" not in json.dumps(x) and "notes" not in x and [y["provider"] for y in x["messages"]] == [False, True] and x["messages"][1]["files"][0]["name"] == "how.pdf"; assert c.do("GET", "/badges")["provider-help"] == 0
        assert "Secret" not in json.dumps(c.do("GET", "/provider-help")); o = api(S, "GET", f"/platform/help/{n}"); assert o["status"] == "answered" and o["notes"][0]["text"].startswith("Secret") and o["person"], o
        code(c.do("POST", f"/provider-help/{n}/happy", {"happy": True}, ok=False), 409); c.do("POST", f"/provider-help/{n}/solved"); c.do("POST", f"/provider-help/{n}/happy", {"happy": True}); assert api(S, "GET", f"/platform/help/{n}")["happy"] is True
        c.do("POST", f"/provider-help/{n}/messages", {"text": "It is back"}); assert api(S, "GET", f"/platform/help/{n}")["status"] == "open"; api(S, "POST", f"/platform/help/{n}/messages", {"text": "Done now", "solved": True}); assert c.do("GET", f"/provider-help/{n}")["status"] == "solved"
        r = api(S, "GET", "/platform/help-report?days=7"); row = [x for x in r["companies"] if x["name"].startswith("Points " + str(c.me).split("@")[1][3:5])] or r["companies"]; assert r["n"] >= 1 and r["solved"] >= 1 and r["happy"] >= 1 and r["answer"] is not None and len(r["days"]) == 7 and row
        w = api(S, "POST", "/platform/help", {"company_id": c.id, "subject": "Your line changes", "text": "On Sunday at 3."})["id"]; assert c.do("GET", "/provider-help")["rows"][0]["id"] == w and c.do("GET", "/badges")["provider-help"] == 1

def t_own():
    """A supervisor sees only the own requests. A company that has not paid can still ask. Switched off means off."""
    with Own("crm") as c:
        sv = second(c, "Supervisor"); a = c.do("POST", "/provider-help", {"subject": "Mine", "text": "x"})["id"]; b = api(sv, "POST", "/provider-help", {"subject": "Theirs", "text": "x"})["id"]
        assert [x["id"] for x in api(sv, "GET", "/provider-help")["rows"]] == [b] and {x["id"] for x in c.do("GET", "/provider-help")["rows"]} == {a, b}; assert api(sv, "GET", f"/provider-help/{a}", ok=False)[0] == 404 and api(sv, "GET", "/provider-access", ok=False)[0] == 403
        sql(f"UPDATE companies SET status='trial',trial_ends_at=now()-interval '1 day' WHERE id={c.id}"); time.sleep(5.5); assert c.do("GET", "/r/contacts", ok=False)[0] == 403; c.do("POST", "/provider-help", {"subject": "Money", "text": "We paid"}); assert "provider-help" in [x["key"] for x in c.do("GET", "/me")["menu"]]; sql(f"UPDATE companies SET status='active' WHERE id={c.id}"); time.sleep(5.5)
        try: setup(help_on=False); code(c.do("POST", "/provider-help", {"subject": "a", "text": "b"}, ok=False), 409)
        finally: setup(help_on=True, email="")

if __name__ == "__main__":
    bad = 0; was = api(S, "GET", "/platform/help-setup"); clean()
    try:
        for n, f in list(globals().items()):
            if n.startswith("t_") and (len(sys.argv) < 2 or n[2:] in sys.argv[1:]):
                t = time.time(); clean()
                try: f(); print(f"ok    {n[2:]} ({time.time() - t:.0f} s)")
                except Exception: bad = 1; print("FAIL  " + n[2:]); traceback.print_exc()
    finally: api(S, "PUT", "/platform/help-setup", was); clean()
    sys.exit(bad)
