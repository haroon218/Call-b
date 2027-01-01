#!/usr/bin/env python3
"""Chat between colleagues: who can read what, groups, open rooms, unread numbers, names with @, files, links to records, search, automations, the switch, how long it stays, erasing a customer.
Needs mailmock. How the page looks is tested in call-f/tests/talk.cjs. Usage: python3 tests/talk.py [name ...]"""
import json, sys, time, traceback, uuid
from live import api, http_, sql, wait, tokens
import mail
from mail import SRV, box
from points import Own
G = {}

def company():
    if "c" in G: return G["c"]
    mail.clean(); c = Own("crm"); G["c"] = c; c.uid = int(sql(f"SELECT id FROM users WHERE company_id={c.id} LIMIT 1")); c.do("POST", "/r/mail_accounts", {"name": "Ours", "from_email": f"team@{c.me.split('@')[1]}", **SRV})
    G["role"] = {n: int(i) for n, i in (x.split("|") for x in sql(f"SELECT name||'|'||id FROM roles WHERE company_id={c.id}").split("\n"))}
    for n, r in (("Bea", "Supervisor"), ("Cem", "Agent"), ("Dina", "Agent")): G[n] = join(c, n, r)
    return c
def join(c, n, role):
    m = f"{n.lower()}{uuid.uuid4().hex[:6]}@{c.me.split('@')[1]}"; u = c.do("POST", "/r/users", {"name": n, "email": m, "password": "First-Pass-11", "role_id": G["role"][role] if isinstance(role, str) else role})["id"]
    s, b = http_("POST", "/api/auth/login", {"email": m, "password": "First-Pass-11"}); t = json.loads(b)["access"]; http_("POST", "/api/me/password", {"current": "First-Pass-11", "next": "My-Own-Pass-77"}, {"Authorization": "Bearer " + t})
    s, b = http_("POST", "/api/auth/login", {"email": m, "password": "My-Own-Pass-77"}); tokens[m] = (json.loads(b)["access"], time.time() + 9e6); return P(m, u)
class P:
    def __init__(s, me, uid): s.me, s.uid = me, uid
    def do(s, m, p, d=None, **k): return api(s.me, m, p, d, **k)
def no(p, m, path, d=None, code=403, field=None): s, r = p.do(m, path, d, ok=False); assert s == code and (field is None or r["error"].get("field") == field), (s, r); return r["error"]["message"]
def direct(a, b): return a.do("POST", "/talk/rooms", {"user": b.uid})["id"]
def say(p, room, body, **k): return p.do("POST", f"/talk/rooms/{room}/messages", {"body": body, **k})["id"]
def read(p, room, more=""): return p.do("GET", f"/talk/rooms/{room}{more}")
def words(p, room): return [m["body"] for m in read(p, room)["messages"] if m["kind"] == "text"]
def new(p): return p.do("GET", "/badges").get("talk")
def rooms(p): return {r["id"]: r for r in p.do("GET", "/talk")["rooms"]}
def put(p, path, form, name, data, mime):
    b = b"".join(f'--xx\r\nContent-Disposition: form-data; name="{k}"\r\n\r\n{v}\r\n'.encode() for k, v in form.items()) + f'--xx\r\nContent-Disposition: form-data; name="file"; filename="{name}"\r\nContent-Type: {mime}\r\n\r\n'.encode() + data + b"\r\n--xx--\r\n"
    c, r = http_("POST", "/api" + path, b, {"Authorization": "Bearer " + tokens[p.me][0], "Content-Type": "multipart/form-data; boundary=xx"}); return c, json.loads(r or b"null")

def t_direct():
    """Two people have one chat, whoever begins it. Nobody else can read it: not the administrator, not another company, not the platform."""
    c = company(); b, m, d = G["Bea"], G["Cem"], G["Dina"]; r = direct(b, m); assert direct(m, b) == r; n = say(b, r, "  Hello Cem  "); assert words(m, r) == ["Hello Cem"]
    assert new(m) == 1 and new(b) == 0 and new(d) == 0; h = rooms(m)[r]; assert h["name"] == "Bea" and h["unread"] == 1 and h["last"]["who"] == "Bea" and h["last"]["body"] == "Hello Cem", h; assert rooms(b)[r]["last"]["who"] == "You"
    for p in (c, d): no(p, "GET", f"/talk/rooms/{r}", code=404); no(p, "POST", f"/talk/rooms/{r}/messages", {"body": "x"}, 404); no(p, "POST", f"/talk/rooms/{r}/join", {}, 404); assert p.do("GET", "/talk/search?q=Hello")["rows"] == [] and r not in rooms(p)
    s, x = api("admin", "GET", f"/talk/rooms/{r}", ok=False); assert s == 404, (s, x)
    c.do("POST", "/provider-access", {"level": "change", "hours": 1, "reason": "To set the chat up"})  # even with permission the chats stay closed
    t = api("super", "GET", "/me") and tokens["super"][0]; s, x = http_("GET", f"/api/talk/rooms/{r}", None, {"Authorization": "Bearer " + t, "X-Company": str(c.id)}); assert s == 403 and b"alone" in x, (s, x)
    m.do("POST", f"/talk/rooms/{r}/read", {"to": n}); assert new(m) == 0 and read(b, r)["room"]["seen_to"] >= n; a = say(m, r, "Hi", reply=n); q = read(b, r)["messages"][-1]; assert q["reply"]["body"] == "Hello Cem" and q["reply"]["who"] == "Bea"
    m.do("POST", f"/talk/rooms/{r}/read", {"from": n}); assert new(m) == 1
    no(b, "PATCH", f"/talk/messages/{a}", {"body": "x"}, 404); no(b, "DELETE", f"/talk/messages/{a}", None, 404); m.do("PATCH", f"/talk/messages/{a}", {"body": "Hi Bea"}); x = read(b, r)["messages"][-1]; assert x["body"] == "Hi Bea" and x["edited_at"]
    m.do("DELETE", f"/talk/messages/{a}"); x = read(b, r)["messages"][-1]; assert x["gone"] and x["body"] == "" and sql(f"SELECT body FROM talk_messages WHERE id={a}") == "", x
    no(b, "POST", f"/talk/rooms/{r}/messages", {"body": "  "}, 400, "body"); no(b, "POST", "/talk/rooms", {"user": b.uid}, 400, "user"); no(b, "POST", "/talk/rooms", {"user": int(sql("SELECT id FROM users WHERE email='bilal@northwind.test'"))}, 400, "user")
    no(b, "POST", f"/talk/rooms/{r}/people", {"users": [d.uid]}, 409); no(b, "DELETE", f"/talk/rooms/{r}/people/{b.uid}", None, 409); no(b, "PATCH", f"/talk/rooms/{r}", {"name": "Us"})

def t_group():
    """A group: added people read from then on, or everything if wanted; who made it can change it and take people out; who leaves reads nothing more."""
    company(); b, m, d = G["Bea"], G["Cem"], G["Dina"]; no(b, "POST", "/talk/rooms", {"name": " ", "users": [m.uid]}, 400, "name"); no(b, "POST", "/talk/rooms", {"name": "Alone"}, 400, "users"); r = m.do("POST", "/talk/rooms", {"name": "Deliveries", "about": "Vans", "users": [b.uid]})["id"]
    i = read(b, r); assert i["room"]["name"] == "Deliveries" and [p["name"] for p in i["people"]] == ["Bea", "Cem"] and i["messages"][0]["body"] == "Cem made this group with Bea." and not i["edit"] and read(m, r)["edit"], i; assert new(b) == 0 or not rooms(b)[r]["unread"], "a line about the group is not news"
    say(m, r, "Old secret"); no(d, "GET", f"/talk/rooms/{r}", code=404); no(b, "PATCH", f"/talk/rooms/{r}", {"name": "Mine"}); b.do("POST", f"/talk/rooms/{r}/people", {"users": [d.uid]}); assert words(d, r) == [] and d.do("GET", "/talk/search?q=secret")["rows"] == [] and rooms(d)[r]["unread"] == 0
    s = say(m, r, "Van 3 is late"); assert words(d, r) == ["Van 3 is late"] and d.do("GET", "/talk/search?q=van%203")["rows"][0]["room"] == "Deliveries"; no(b, "POST", f"/talk/rooms/{r}/people", {"users": [d.uid]}, 400, "users")
    no(b, "DELETE", f"/talk/rooms/{r}/people/{d.uid}"); m.do("DELETE", f"/talk/rooms/{r}/people/{d.uid}"); no(d, "GET", f"/talk/rooms/{r}", code=404); m.do("POST", f"/talk/rooms/{r}/people", {"users": [d.uid], "old": True}); assert words(d, r) == ["Old secret", "Van 3 is late"]
    m.do("PATCH", f"/talk/rooms/{r}", {"name": "Vans", "about": "All vans"}); assert "changed the name to “Vans”" in read(d, r)["messages"][-1]["body"]; m.do("PATCH", f"/talk/rooms/{r}", {"closed": True}); no(d, "POST", f"/talk/rooms/{r}/messages", {"body": "x"}, 409); assert r not in rooms(d) and new(d) == 0; m.do("PATCH", f"/talk/rooms/{r}", {"closed": False}); assert r in rooms(d)
    for p in (d, b): p.do("DELETE", f"/talk/rooms/{r}/people/{p.uid}")
    m.do("DELETE", f"/talk/rooms/{r}/people/{m.uid}"); assert sql(f"SELECT closed_at IS NOT NULL FROM talk_rooms WHERE id={r}") == "t", "the last one closes it"

def t_names():
    """@Name reaches a person even when they muted the room; without a name a muted room stays quiet; a stranger's name does nothing."""
    company(); b, m, d = G["Bea"], G["Cem"], G["Dina"]; r = b.do("POST", "/talk/rooms", {"name": "Names", "users": [m.uid, d.uid]})["id"]; was = new(m); m.do("POST", f"/talk/rooms/{r}/mute", {"on": True}); say(b, r, "All quiet"); assert new(m) == was and rooms(m)[r]["unread"] == 1 and rooms(m)[r]["muted"]
    say(b, r, "@Cem please look", tells=[m.uid, 999999]); x = rooms(m)[r]; assert new(m) == was + 1 and x["named"] == 1 and x["unread"] == 2; assert read(m, r)["messages"][-1]["tells"] == [m.uid]; say(b, r, "@everyone lunch", tells=[0]); assert rooms(m)[r]["named"] == 2 and rooms(d)[r]["named"] == 1 and rooms(b)[r]["unread"] == 0

def t_open():
    """An open room: everybody finds and reads it, but writes only after joining. Only who looks after the rooms makes one."""
    c = company(); b, m, d = G["Bea"], G["Cem"], G["Dina"]; no(m, "POST", "/talk/rooms", {"name": "News", "open": True}, field="open"); r = b.do("POST", "/talk/rooms", {"name": "News", "about": "For all", "open": True})["id"]; say(b, r, "Welcome"); h = d.do("GET", "/talk"); assert [o["name"] for o in h["open"]] == ["News"] and r not in rooms(d) and not h["manage"]
    assert words(d, r) == ["Welcome"] and not read(d, r)["member"]; assert no(d, "POST", f"/talk/rooms/{r}/messages", {"body": "x"}).startswith("Join"); d.do("POST", f"/talk/rooms/{r}/join", {}); assert new(d) is not None and rooms(d)[r]["unread"] == 0; say(d, r, "Thanks"); assert d.do("GET", "/talk")["open"] == []
    no(d, "PATCH", f"/talk/rooms/{r}", {"closed": True}); c.do("PATCH", f"/talk/rooms/{r}", {"closed": True}); assert d.do("GET", "/talk")["open"] == [] and c.do("GET", "/talk")["open"][0]["closed"]; no(m, "POST", f"/talk/rooms/{r}/join", {}, 409); c.do("PATCH", f"/talk/rooms/{r}", {"closed": False}); G["news"] = r

def t_file():
    """A file reaches the people of the chat alone and comes back unchanged; programs are refused; a page that says it is a picture is not one."""
    c = company(); b, m, d = G["Bea"], G["Cem"], G["Dina"]; r = direct(b, m); png = b"\x89PNG\r\n\x1a\n" + b"0" * 500; s, x = put(b, f"/talk/rooms/{r}/messages", {"message": json.dumps({"body": "Look"})}, "plan.png", png, "image/png"); assert s == 200, x; n = x["id"]
    f = read(m, r)["messages"][-1]; assert f["file"] == {"name": "plan.png", "mime": "image/png", "size": 508} and f["body"] == "Look", f; assert m.do("GET", f"/talk/messages/{n}/file") == png; no(d, "GET", f"/talk/messages/{n}/file", code=404); s, x = api("admin", "GET", f"/talk/messages/{n}/file", ok=False); assert s == 404
    s, x = put(b, f"/talk/rooms/{r}/messages", {}, "run.exe", b"MZ1", "application/x-msdownload"); assert s == 400 and x["error"]["field"] == "file"; s, x = put(b, f"/talk/rooms/{r}/messages", {}, "a.html", b"<html><script>1</script>", "image/png"); assert s == 200 and sql(f"SELECT file_mime FROM talk_messages WHERE id={x['id']}") == "application/octet-stream"
    b.do("DELETE", f"/talk/messages/{n}"); no(m, "GET", f"/talk/messages/{n}/file", code=404); u = c.do("GET", "/talk-setup"); assert u["on"] and u["files"] and u["month"] > 0 and u["used"] > 0; c.do("PUT", "/talk-setup", {**u, "files": False}); s, x = put(b, f"/talk/rooms/{r}/messages", {}, "b.txt", b"hi", "text/plain"); assert s == 400, x; assert not b.do("GET", "/talk")["files"]; c.do("PUT", "/talk-setup", {**u, "files": True})

def t_link():
    """A message can carry a record. Who may not see such records cannot point to them, and the record shows what was written about it to those who can read it."""
    c = company(); b, m, d = G["Bea"], G["Cem"], G["Dina"]; k = c.one("Sara"); t = c.do("POST", "/r/tickets", {"subject": "Broken lamp", "contact_id": k})["id"]; e = c.do("POST", "/r/deals", {"title": "Kitchen", "contact_id": k})["id"]; r = direct(m, b)
    for res, i, title in (("contacts", k, "Sara"), ("tickets", t, "Broken lamp"), ("deals", e, "Kitchen")): n = say(m, r, "", link={"res": res, "id": i}); l = read(b, r)["messages"][-1]["link"]; assert l["res"] == res and l["id"] == i and title in l["title"], l
    say(b, r, "It is on its way", reply=n); a = b.do("GET", f"/talk/about/deals/{e}")["rows"]; assert len(a) == 1 and a[0]["answers"] == 1 and a[0]["who"] == "Cem"; assert d.do("GET", f"/talk/about/deals/{e}")["rows"] == [] and c.do("GET", f"/talk/about/deals/{e}")["rows"] == []
    no(m, "POST", f"/talk/rooms/{r}/messages", {"link": {"res": "deals", "id": 999999}}, 404); no(m, "POST", f"/talk/rooms/{r}/messages", {"link": {"res": "users", "id": 1}}, 400); no(m, "POST", f"/talk/rooms/{r}/messages", {"link": {"res": "contacts", "id": int(sql("SELECT min(id) FROM contacts WHERE company_id=1"))}}, 404)
    sql(f"UPDATE companies SET max_users=20 WHERE id={c.id}"); role = c.do("POST", "/r/roles", {"name": "Only chat", "permissions": ["talk.use"]})["id"]; z = join(c, "Zoe", role); q = direct(z, m); no(z, "POST", f"/talk/rooms/{q}/messages", {"link": {"res": "contacts", "id": k}}); say(z, q, "Hello")
    role = c.do("POST", "/r/roles", {"name": "No chat", "permissions": ["contacts.view"]})["id"]; y = join(c, "Yan", role); no(y, "GET", "/talk"); assert not y.do("GET", "/me").get("talk") and "Yan" not in [p["name"] for p in m.do("GET", "/talk")["people"]]; no(m, "POST", "/talk/rooms", {"user": y.uid}, 400)

def t_auto():
    """An automation writes into an open room, with a link to the contact. Not into a group, and not into a room that is gone."""
    c = company(); r = G.get("news") or G["Bea"].do("POST", "/talk/rooms", {"name": "News", "open": True})["id"]; assert r in [x["id"] for x in c.do("GET", "/talk-rooms")["rows"]]; A = lambda room, text: {"name": "Tell", "event": "record.created", "entity": "contacts", "actions": [{"type": "team_chat", "room_id": room, "text": text}], "enabled": True}
    s, x = c.do("POST", "/r/automations", A(0, "x"), ok=False); assert s == 400, x; a = c.do("POST", "/r/automations", A(r, "New: {{name}}"))["id"]; k = c.one("Tariq"); m = wait("the message", lambda: next((m for m in read(G["Bea"], r)["messages"] if m["body"].startswith("New: Tariq")), None)); assert m["who"] == "Automation" and m["user_id"] is None and m["link"]["id"] == k and m["link"]["res"] == "contacts", m
    g = G["Bea"].do("POST", "/talk/rooms", {"name": "Closed circle", "users": [G["Cem"].uid]})["id"]; c.do("PATCH", f"/r/automations/{a}", {"actions": [{"type": "team_chat", "room_id": g, "text": "x"}]}); c.one("Ute"); wait("the problem", lambda: sql(f"SELECT count(*) FROM automation_runs WHERE automation_id={a} AND error LIKE '%no longer exists%'") != "0"); assert words(G["Cem"], g) == []; c.do("DELETE", f"/r/automations/{a}")

def t_mail():
    """Who is not here gets one email after ten minutes about what speaks to them, and the next only after they have read."""
    c = company(); b, d = G["Bea"], G["Dina"]; r = direct(b, d); say(b, r, "Are you there?"); say(b, r, "Hello?"); old = lambda: sql(f"UPDATE talk_messages SET at=now()-interval '11 minutes' WHERE room_id={r}"); got = lambda: [m for m in box() if d.me in m["to"] and "wrote to you" in m["head"]["Subject"]]; assert not got(); old(); m = wait("the email", got, 75); assert m[0]["head"]["Subject"].startswith("Bea wrote to you, 2 messages") and f"/team-chat/{r}" in m[0]["text"] and "Are you there" not in m[0]["text"], m[0]
    say(b, r, "Third"); old(); time.sleep(62); assert len(got()) == 1, "one email until they have read"

def t_switch():
    """The company turns it off: nobody reads or writes, the page goes, nothing is deleted. Only some may make groups if the company wants that."""
    c = company(); m, b = G["Cem"], G["Bea"]; u = c.do("GET", "/talk-setup"); r = direct(b, m); say(b, r, "Before"); c.do("PUT", "/talk-setup", {**u, "groups": "managers"}); no(m, "POST", "/talk/rooms", {"name": "X", "users": [b.uid]}); assert not m.do("GET", "/talk")["groups"]; b.do("POST", "/talk/rooms", {"name": "X", "users": [m.uid]}); no(c, "PUT", "/talk-setup", {**u, "groups": "x"}, 400, "groups"); no(m, "GET", "/talk-setup")
    c.do("PUT", "/talk-setup", {**u, "on": False}); no(m, "GET", "/talk"); no(m, "POST", f"/talk/rooms/{r}/messages", {"body": "x"}); assert not m.do("GET", "/me")["talk"] and "/team-chat" not in json.dumps(m.do("GET", "/me")["menu"]); assert m.do("GET", "/talk/about/contacts/1")["rows"] == []; c.do("PUT", "/talk-setup", {**u, "on": True, "groups": "all"}); assert "Before" in words(m, r) and "/team-chat" in json.dumps(m.do("GET", "/me")["menu"])

def t_data():
    """Two contacts become one: the message leads to the one that stays. A person is erased: what the team wrote about them goes. Old messages go when the company wants it."""
    c = company(); b, m = G["Bea"], G["Cem"]; r = direct(b, m); k, x = c.one("Nadia"), c.one("Nadia"); n = say(b, r, "She called twice", link={"res": "contacts", "id": x}); c.do("POST", "/contacts/merge", {"keep": k, "drop": x}); assert read(m, r)["messages"][-1]["link"]["id"] == k
    q = c.do("POST", "/data-requests", {"kind": "delete", "contacts": [k], "words": "Forget me"})["id"]; c.do("POST", f"/data-requests/{q}/erase", {"word": "DELETE", "anyway": True}); wait("the deletion", lambda: sql(f"SELECT count(*) FROM contacts WHERE id={k}") == "0"); y = next(z for z in read(m, r)["messages"] if z["id"] == n); assert y["gone"] and not y["body"] and not y["link"] and sql(f"SELECT count(*) FROM talk_messages WHERE id={n} AND (body<>'' OR link_title LIKE '%Nadia%')") == "0", y
    sql(f"UPDATE talk_messages SET at=now()-interval '40 days' WHERE room_id={r} AND id<{n}"); assert c.do("GET", "/data-keep/talk/count?days=30")["n"] >= 1; c.do("PUT", "/data-keep/talk", {"days": 30}); assert c.do("GET", "/talk-setup")["days"] == 30; sql(f"DELETE FROM users WHERE id={G['Cem'].uid}"); h = rooms(b)[r]; assert h["name"] == "Former colleague", h

if __name__ == "__main__":
    bad = 0; every = [k[2:] for k in list(globals()) if k.startswith("t_")]
    for n in sys.argv[1:] or every:
        t = time.time()
        try: globals()["t_" + n](); print("PASS", n, f"{time.time()-t:.0f}s", flush=True)
        except Exception: bad += 1; print("FAIL", n, flush=True); traceback.print_exc()
    if "c" in G: mail.clean(); G["c"].__exit__()
    sys.exit(bad > 0)
