#!/usr/bin/env python3
"""Teams and who sees which customers: own, team and everything, for every kind of record, by every way that leads to a record. Sharing, giving away, customers of colleagues, reports, live messages.
Usage: python3 tests/teams.py [name ...]"""
import json, sys, time, traceback
from live import ENV, api, http_, sql, tokens, wait
from points import Own
PW = "Team-Pass-4411"
CAN = ["contacts.view", "contacts.edit", "contacts.export", "deals.view", "deals.edit", "bills.view", "bills.edit", "tickets.view", "tickets.edit", "inbox.view", "inbox.reply", "calls.view", "recordings.listen", "agent.use", "reports.view", "reports.build", "users.view", "ai.use"]

class T(Own):
    """Lena leads North with Ann and Ben. Cat is alone in South, which is part of North when asked for."""
    def __init__(s, **sees):
        super().__init__("crm", "meta", "calls", "reports", "ai"); s.role = s.do("POST", "/r/roles", {"name": "Limited", "permissions": CAN, "sees": sees or {k: "own" for k in ("contacts", "deals", "tickets", "chats", "calls")}})["id"]
        s.u = {}
        for n in ("lena", "ann", "ben", "cat"): s.u[n] = s.person(n, s.role)
        s.north = s.do("POST", "/r/teams", {"name": "North", "lead_id": s.id_("lena"), "people": [s.id_("ann"), s.id_("ben")]})["id"]; s.st = s.do("GET", "/r/stages")["rows"][0]["id"]
        s.acc = sql(f"INSERT INTO meta_accounts(company_id,channel,name,external_id) VALUES({s.id},'whatsapp','Shop','x{s.id}') RETURNING id").split()[0]
    def person(s, n, role):
        m = f"{n}@t{s.id}.test"; i = s.do("POST", "/r/users", {"name": n.capitalize(), "email": m, "role_id": role, "password": "First-Pass-9911"})["id"]
        c, b = http_("POST", "/api/auth/login", {"email": m, "password": "First-Pass-9911"}); http_("POST", "/api/me/password", {"current": "First-Pass-9911", "next": PW}, {"Authorization": "Bearer " + json.loads(b)["access"]}); s.sign(m); return (m, i)
    def sign(s, m): tokens[m] = (json.loads(http_("POST", "/api/auth/login", {"email": m, "password": PW})[1])["access"], time.time())
    def id_(s, n): return s.u[n][1]
    def as_(s, n, m, p, d=None, **k): return api(s.u[n][0], m, p, d, **k)
    def sees(s, **k): s.do("PATCH", f"/r/roles/{s.role}", {"sees": k})
    def all_of(s, who, contact=None):
        """One of everything that belongs to a person, for a customer of theirs."""
        o = s.id_(who); k = contact or s.one(who.capitalize() + "s", owner_id=o, email=f"{who}{s.seat}@c{s.id}.test"); r = {"contacts": k}
        r["deals"] = s.do("POST", "/r/deals", {"title": f"Deal {who}", "contact_id": k, "stage_id": s.st, "owner_id": o, "amount": 100})["id"]; r["tickets"] = s.do("POST", "/r/tickets", {"subject": f"Ticket {who}", "contact_id": k, "assignee_id": o})["id"]
        r["tasks"] = s.do("POST", "/r/tasks", {"title": f"Task {who}", "contact_id": k, "assignee_id": o})["id"]; r["notes"] = s.do("POST", "/r/notes", {"contact_id": k, "body": f"Note {who}"})["id"]
        r["chats"] = int(sql(f"INSERT INTO conversations(company_id,account_id,contact_id,peer_id,peer_name,assignee_id,last_text) VALUES({s.id},{s.acc},{k},'92300{k}','{who}',{o},'secret {who}') RETURNING id").split()[0]); r["messages"] = int(sql(f"INSERT INTO messages(company_id,conversation_id,direction,kind,body) VALUES({s.id},{r['chats']},'in','text','secret {who}') RETURNING id").split()[0])
        r["calls"] = int(sql(f"INSERT INTO calls(company_id,linkedid,direction,from_number,to_number,contact_id,agent_id,status,result,started_at,ended_at,talk_seconds) VALUES({s.id},'t{s.id}.{k}','inbound','92300{k}','100',{k},{o},'ended','answered',now()-interval '1 hour',now(),60) RETURNING id").split()[0])
        r["quotes"] = s.do("POST", "/r/quotes", {"title": f"Quote {who}", "contact_id": k, "items": [{"name": "Bed", "qty": 1, "price": 10}]})["id"]; r["bills"] = s.do("POST", "/r/bills", {"title": f"Bill {who}", "contact_id": k, "items": [{"name": "Bed", "qty": 1, "price": 10}]})["id"]
        sql(f"UPDATE quotes SET owner_id={o} WHERE id={r['quotes']}; UPDATE bills SET owner_id={o} WHERE id={r['bills']}"); return r
    def names(s, who, res, key="id"): return {x[key] for x in s.as_(who, "GET", f"/r/{res}?size=200")["rows"]}

LISTS = ("contacts", "deals", "tickets", "tasks", "notes", "quotes", "bills")
def ways(r):
    k, d, t, v, c = (r[x] for x in ("contacts", "deals", "tickets", "chats", "calls"))
    return [("GET", f"/r/{x}/{r[x]}") for x in LISTS] + [("PATCH", f"/r/contacts/{k}", {"city": "X"}), ("PATCH", f"/r/deals/{d}", {"title": "X"}), ("DELETE", f"/r/contacts/{k}"), ("DELETE", f"/r/deals/{d}"), ("DELETE", f"/r/tickets/{t}"), ("GET", f"/contacts/{k}/timeline"), ("GET", f"/contacts/{k}/consent"),
        ("GET", f"/tickets/{t}"), ("POST", f"/tickets/{t}/reply", {"text": "x"}), ("GET", f"/inbox/{v}"), ("PATCH", f"/inbox/{v}", {"status": "closed"}), ("POST", f"/inbox/{v}/messages", {"text": "x"}), ("POST", f"/inbox/{v}/note", {"text": "x"}), ("GET", f"/chat-draft/{v}"), ("PUT", f"/inbox/{v}/block", {"on": True}), ("GET", f"/calls/{c}"), ("GET", f"/calls/{c}/links"), ("GET", f"/calls/{c}/text"),
        ("GET", f"/quotes/{r['quotes']}"), ("POST", f"/quotes/{r['quotes']}/copy", {}), ("GET", f"/bills/{r['bills']}"), ("GET", f"/bills/{r['bills']}/file.pdf"), ("POST", f"/bills/{r['bills']}/copy", {}), ("GET", f"/deals/{d}/moves"), ("GET", f"/files/of/contacts/{k}"), ("GET", f"/shares/contacts/{k}"), ("POST", f"/shares/contacts/{k}", {"user_id": 1}), ("POST", "/r/notes", {"contact_id": k, "body": "x"}), ("POST", "/r/deals", {"title": "x", "contact_id": k})]

def t_own():
    """Who sees only their own finds nothing of a colleague, in no list, by no address, in no search and in no file."""
    with T() as c:
        a, b = c.all_of("ann"), c.all_of("ben")
        for x in LISTS: assert c.names("ann", x) == {a[x]}, (x, c.names("ann", x), a[x]); assert {a[x], b[x]} <= {r["id"] for r in c.do("GET", f"/r/{x}?size=200")["rows"]}, x
        for w in ways(b):
            code, r = c.as_("ann", *w, ok=False); assert code in (400, 404), (w, code, r); assert "ben" not in json.dumps(r).lower(), (w, r)
        for w in ways(a)[:7]: assert c.as_("ann", *w)
        assert c.as_("ann", "GET", f"/inbox/{a['chats']}") and c.as_("ann", "GET", f"/calls/{a['calls']}") and c.as_("ann", "GET", f"/tickets/{a['tickets']}")
        assert {x["id"] for x in c.as_("ann", "GET", "/inbox")["rows" if "rows" in c.as_("ann", "GET", "/inbox") else "conversations"]} == {a["chats"]}; assert {x["id"] for x in c.as_("ann", "GET", "/calls")["rows"]} == {a["calls"]}
        assert not [x for x in c.as_("ann", "GET", "/search?q=ben") if x["type"] in ("contact", "deal", "ticket")] and [x for x in c.as_("ann", "GET", "/search?q=anns")]; f = c.as_("ann", "GET", "/contacts/export"); f = f.decode() if isinstance(f, bytes) else json.dumps(f); assert "Anns" in f and "Bens" not in f, f[:300]
        for x in LISTS[:4]: assert json.loads(sql(f"SELECT to_json(count(*)) FROM {x} WHERE company_id={c.id}")) == 2, "nothing was deleted"
        assert sql(f"SELECT city FROM contacts WHERE id={b['contacts']}") == ""; me = c.as_("ann", "GET", "/me")["sees"]; assert me["contacts"] == "own" and me["free"] and me["help"], me; assert c.do("GET", "/me")["sees"] is None

def t_team():
    """The lead sees the team, a member too when the role says team, and nobody sees the other team. A team below counts for its lead."""
    with T(contacts="team", deals="team", tickets="team", chats="team", calls="team") as c:
        a, b, k = c.all_of("ann"), c.all_of("ben"), c.all_of("cat")
        for x in LISTS: assert c.names("lena", x) == {a[x], b[x]} and c.names("ann", x) == {a[x], b[x]} and c.names("cat", x) == {k[x]}, x
        assert {x["id"] for x in c.as_("lena", "GET", "/calls")["rows"]} == {a["calls"], b["calls"]}
        s = c.do("POST", "/r/teams", {"name": "South", "people": [c.id_("cat")], "parent_id": c.north})["id"]; wait("the team", lambda: c.names("lena", "deals") == {a["deals"], b["deals"], k["deals"]}, 8); assert c.names("ann", "deals") == {a["deals"], b["deals"]}, "a member does not see the teams below"
        for body, field in (({"name": "north", "people": [c.id_("cat")]}, "name"), ({"name": "Empty"}, "people")): code, r = c.do("POST", "/r/teams", body, ok=False); assert code == 400 and r["error"]["field"] == field, r
        code, r = c.do("PATCH", f"/r/teams/{c.north}", {"parent_id": s}, ok=False); assert code == 400 and r["error"]["field"] == "parent_id", r; assert c.as_("lena", "PATCH", f"/r/teams/{s}", {"name": "X"}, ok=False)[0] == 403
        w = c.do("POST", "/r/ticket_teams", {"name": "Repairs", "people": [c.id_("cat")]})["id"]; sql(f"UPDATE tickets SET team_id={w},assignee_id={c.id_('ben')},contact_id=NULL WHERE id={b['tickets']}"); wait("the support team", lambda: c.names("cat", "tickets") == {k["tickets"], b["tickets"]}, 8)

def t_free():
    """What nobody has yet is there for everybody, unless the role says no. Taking it makes it one's own."""
    with T() as c:
        k = c.one("Nobody"); d = c.do("POST", "/r/deals", {"title": "Open", "contact_id": k, "stage_id": c.st, "owner_id": None})["id"]; assert c.names("ann", "contacts") == {k} and c.names("ann", "deals") == {d}
        c.as_("ann", "PATCH", f"/r/contacts/{k}", {"owner_id": c.id_("ann")}); assert c.names("ben", "contacts") == set() and c.names("ann", "contacts") == {k}
        c.sees(contacts="own", deals="own", free=False); m = c.one("Nobody"); wait("the role", lambda: c.names("ann", "deals") == {d} and not c.names("ben", "deals"), 8); assert m not in c.names("ann", "contacts"); code, r = c.as_("ann", "GET", f"/r/contacts/{m}", ok=False); assert code == 404

def t_give():
    """Somebody can give a customer away. The answer still comes, and then the customer is gone from their list. What they add is theirs."""
    with T() as c:
        a = c.all_of("ann"); r = c.as_("ann", "PATCH", f"/r/contacts/{a['contacts']}", {"owner_id": c.id_("cat")}); assert r["owner_id"] == c.id_("cat"), r
        assert a["contacts"] in c.names("cat", "contacts") and a["deals"] in c.names("cat", "deals"), "who has the customer sees the deals of the customer"; assert a["contacts"] in c.names("ann", "contacts"), "still helping: an open deal"
        n = c.as_("ann", "POST", "/r/contacts", {"name": "Mine", "phone": f"+92322{c.id % 1000:03d}7001"}); assert n["owner_id"] == c.id_("ann"); n = c.as_("ann", "POST", "/r/contacts", {"name": "For Cat", "phone": f"+92322{c.id % 1000:03d}7002", "owner_id": c.id_("cat")}); assert n["id"] in c.names("cat", "contacts") and n["id"] not in c.names("ann", "contacts")
        d = c.as_("ann", "POST", "/r/deals", {"title": "New", "stage_id": c.st}); assert d["owner_id"] == c.id_("ann"); t = c.as_("ann", "POST", "/r/tasks", {"title": "Do it"}); assert t["assignee_id"] == c.id_("ann")
        b = c.all_of("ann"); r = c.as_("ann", "PATCH", f"/inbox/{b['chats']}", {"assignee_id": c.id_("cat")}); assert sql(f"SELECT assignee_id FROM conversations WHERE id={b['chats']}") == str(c.id_("cat"))
        x = c.do("POST", "/r/contacts", {"name": "Solo", "phone": f"+92322{c.id % 1000:03d}7003", "owner_id": c.id_("ann")})["id"]; r = c.as_("ann", "POST", "/r/contacts/bulk", {"ids": [x], "set": {"owner_id": c.id_("ben")}}); assert r["done"] == 1 and x in c.names("ben", "contacts") and x not in c.names("ann", "contacts"), r

def t_taken():
    """A customer of a colleague cannot be added a second time. The message says who has them. An import leaves such lines out."""
    with T() as c:
        p = f"+92333{c.id % 1000:03d}1234"; c.do("POST", "/r/contacts", {"name": "Big Client", "phone": p, "email": f"big@c{c.id}.test", "owner_id": c.id_("ben")})
        for f, v in (("phone", {"phone": p}), ("email", {"email": f"BIG@c{c.id}.test"})): code, r = c.as_("ann", "POST", "/r/contacts", {"name": "Again", **v}, ok=False); assert code == 400 and r["error"]["field"] == f and "Ben" in r["error"]["message"], r
        r = c.as_("ann", "POST", "/contacts/import", {"csv": f"Name,Phone\nBig,{p}\nSmall,+92333{c.id % 1000:03d}9999\n", "map": {"name": "Name", "phone": "Phone"}}); assert (r["added"], r["taken"]) == (1, 1), r; assert sql(f"SELECT count(*) FROM contacts WHERE company_id={c.id} AND phone='{p}'") == "1"
        c.do("POST", "/r/contacts", {"name": "Boss may", "phone": p}); c.do("POST", "/r/organizations", {"name": "Hotel Mira", "owner_id": c.id_("ben")}); k = c.as_("ann", "POST", "/r/contacts", {"name": "Guest", "organization": "Hotel Mira"}); assert sql(f"SELECT count(*) FROM organizations WHERE company_id={c.id} AND name='Hotel Mira'") == "1", "a hidden company is not made twice"

def t_share():
    """A share opens one customer with everything of theirs, for a person or a team, until a day, and can be taken back."""
    with T() as c:
        b = c.all_of("ben"); assert not c.names("ann", "contacts"); k = b["contacts"]; s = c.as_("ben", "GET", f"/shares/contacts/{k}"); assert s == {"rows": [], "on": True}, s
        c.as_("ben", "POST", f"/shares/contacts/{k}", {"user_id": c.id_("ann"), "note": "While I am away"}); assert c.names("ann", "contacts") == {k} and c.names("ann", "deals") == {b["deals"]} and c.names("ann", "tickets") == {b["tickets"]} and c.names("ann", "notes") == {b["notes"]} and c.as_("ann", "GET", f"/inbox/{b['chats']}") and not c.names("cat", "contacts")
        s = c.as_("ann", "GET", f"/shares/contacts/{k}")["rows"]; assert len(s) == 1 and s[0]["name"] == "Ann" and s[0]["by"] == "Ben" and s[0]["note"] == "While I am away", s
        c.as_("ben", "DELETE", f"/shares/contacts/{k}/{s[0]['id']}"); assert not c.names("ann", "contacts")
        c.as_("ben", "POST", f"/shares/deals/{b['deals']}", {"team_id": c.north}); wait("the team", lambda: c.names("lena", "deals") == {b["deals"]}, 8); assert c.names("ann", "deals") == {b["deals"]} and not c.names("cat", "deals")
        c.as_("ben", "POST", f"/shares/tickets/{b['tickets']}", {"user_id": c.id_("cat"), "until": sql("SELECT current_date")}); assert c.names("cat", "tickets") == {b["tickets"]}; sql(f"UPDATE record_shares SET until=current_date-1 WHERE company_id={c.id}"); assert not c.names("cat", "tickets") and not c.names("ann", "deals")
        for d, f in (({}, "who"), ({"user_id": 1, "team_id": 1}, "who"), ({"user_id": 999999999}, "who"), ({"user_id": c.id_("ann"), "until": "2020-01-01"}, "until")): code, r = c.as_("ben", "POST", f"/shares/contacts/{k}", d, ok=False); assert code == 400 and r["error"]["field"] == f, (d, r)
        assert c.as_("ben", "GET", "/shares/users/1", ok=False)[0] == 404
        m = c.one("Twin", owner_id=c.id_("ben")); c.as_("ben", "POST", f"/shares/contacts/{m}", {"user_id": c.id_("cat")}); c.do("POST", "/contacts/merge", {"keep": k, "drop": m}); assert c.names("cat", "contacts") == {k}, "a share moves along"

def t_help():
    """Who answers a call or a chat sees that customer, for 30 days, and not the deals. Without that choice they do not."""
    with T() as c:
        b = c.all_of("ben"); k = b["contacts"]; sql(f"INSERT INTO calls(company_id,linkedid,direction,from_number,to_number,contact_id,agent_id,status,result,started_at,ended_at) VALUES({c.id},'h{c.id}','inbound','1','2',{k},{c.id_('ann')},'ended','answered',now(),now())")
        assert c.names("ann", "contacts") == {k} and not c.names("ann", "deals") and not c.names("ann", "tickets"); assert c.as_("ann", "GET", f"/contacts/{k}/timeline")
        t = json.dumps(c.as_("ann", "GET", f"/contacts/{k}/timeline")); assert "Deal ben" not in t and "Ticket ben" not in t and "secret ben" not in t, t[:600]
        sql(f"UPDATE calls SET started_at=now()-interval '31 days' WHERE linkedid='h{c.id}'"); assert not c.names("ann", "contacts")
        sql(f"UPDATE calls SET started_at=now() WHERE linkedid='h{c.id}'"); assert c.names("ann", "contacts") == {k}; c.sees(contacts="own", help=False); wait("the role", lambda: not c.names("ann", "contacts"), 8)
        live = sql(f"INSERT INTO calls(company_id,linkedid,direction,from_number,to_number,status,started_at) VALUES({c.id},'r{c.id}','inbound','1','2','ringing',now()) RETURNING id").split()[0]; c.sees(contacts="own", calls="own", free=False); wait("the role", lambda: c.as_("ann", "GET", "/me")["sees"].get("calls") == "own", 8); assert c.as_("ann", "GET", f"/calls/{live}"), "a running call is there for who can take it"

def t_report():
    """Reports and own reports count only what the person sees."""
    with T(contacts="team", deals="team", tickets="team", chats="team", calls="team") as c:
        for w in ("ann", "ben", "cat", "cat"): c.all_of(w)
        sql(f"UPDATE deals SET stage_id=(SELECT id FROM stages g WHERE g.company_id={c.id} AND kind='won' LIMIT 1),closed_at=now() WHERE company_id={c.id}")
        total = lambda who: json.dumps(c.as_(who, "GET", "/reports/sales?range=month")); boss = json.dumps(c.do("GET", "/reports/sales?range=month")); assert "Cat" in boss and "Cat" not in total("lena") and "Ann" in total("lena") and "Ann" not in total("cat"), total("lena")[:800]
        count = {"data": "deals", "period": "30d", "at": "created_at", "show": "number", "sums": [{"op": "count"}]}; n = lambda run: json.loads(json.dumps(run("POST", "/report-run", {"def": count})))["total"]
        assert "4" in json.dumps(n(c.do)) and "2" in json.dumps(n(lambda *a: c.as_("lena", *a))) and "4" not in json.dumps(n(lambda *a: c.as_("lena", *a))), (n(c.do), n(lambda *a: c.as_("lena", *a)))
        r = json.dumps(c.as_("lena", "GET", "/reports/tickets?range=month")); assert "Cat" not in r and "Ann" in r, r[:600]

def t_live():
    """A message that says who wrote reaches only those who see that customer."""
    import subprocess
    with T() as c:
        a = c.all_of("ann"); js = """const {chromium}=require('playwright');(async()=>{const b=await chromium.launch(),p=await b.newPage();await p.goto(process.argv[1]+'/login');const l=JSON.parse(process.argv[2]);await p.evaluate(l=>{window.got=l.map(()=>[]);l.forEach((t,i)=>{const w=new WebSocket(location.origin.replace('http','ws')+'/api/ws');w.onopen=()=>w.send(JSON.stringify({token:t}));w.onmessage=e=>window.got[i].push(e.data)})},l);await p.waitForTimeout(1200);console.log('ready');await p.waitForTimeout(5000);console.log(JSON.stringify(await p.evaluate(()=>window.got)));await b.close()})()"""
        from live import BASE
        who = ["ann", "ben"]; x = subprocess.Popen(["node", "-e", js, BASE, json.dumps([tokens[c.u[w][0]][0] for w in who] + [tokens[c.me][0]])], stdout=subprocess.PIPE, text=True); assert x.stdout.readline().strip() == "ready"
        c.do("POST", f"/inbox/{a['chats']}/note", {"text": "for the team"}); c.do("PATCH", f"/r/tickets/{a['tickets']}", {"priority": "high"}); ann, ben, boss = json.loads(x.stdout.read().strip().splitlines()[-1])
        about = lambda l: [json.loads(m)["type"] for m in l if json.loads(m)["type"] in ("inbox", "ticket")]; assert "hello" in str(ben) and not about(ben), ben; assert set(about(ann)) == set(about(boss)) == {"inbox", "ticket"}, (ann, boss)

def t_guard():
    """A role cannot be opened wider than the person who changes it sees. Nonsense is refused. The API and automations see everything."""
    with T() as c:
        for v in ({"contacts": "some"}, {"money": "own"}, {"contacts": 5}): assert c.do("PATCH", f"/r/roles/{c.role}", {"sees": v}, ok=False)[0] == 400, v
        r = c.do("POST", "/r/roles", {"name": "Half boss", "permissions": CAN + ["roles.edit"], "sees": {"contacts": "team"}})["id"]; sql(f"UPDATE users SET role_id={r} WHERE id={c.id_('cat')}"); wait("the role", lambda: "roles.edit" in c.as_("cat", "GET", "/me")["perms"], 8)
        for v, code in (({}, 400), ({"contacts": "all"}, 400), ({"contacts": "team"}, 200), ({"contacts": "own"}, 200)): assert c.as_("cat", "PATCH", f"/r/roles/{c.role}", {"sees": v}, ok=False)[0] == code, v
        assert c.as_("cat", "POST", "/r/roles", {"name": "Sly", "permissions": ["contacts.view"]}, ok=False)[0] == 400, "a new role would see everything"
        b = c.all_of("ben"); k = c.do("POST", "/r/api_keys", {"name": "K", "scopes": ["contacts"]}); k = k.get("key") or k["once"]["key"]; code, r = http_("GET", "/v1/contacts", headers={"Authorization": "Bearer " + k}); assert code == 200 and "Bens" in r.decode()

def t_triggers():
    """What the database does by itself must not depend on what the person at work may see: a new trigger function needs SET app.see TO ''."""
    l = sql("SELECT DISTINCT p.proname FROM pg_trigger t JOIN pg_proc p ON p.oid=t.tgfoid JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname='public' AND NOT t.tgisinternal AND NOT p.prosecdef AND p.proname<>'see_pass' AND NOT coalesce(array_to_string(p.proconfig,','),'') LIKE '%app.see%'"); assert not l, l

if __name__ == "__main__":
    bad = 0
    for n in sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_")]:
        try: globals()["t_" + n](); print("PASS", n, flush=True)
        except Exception: bad += 1; print("FAIL", n, flush=True); traceback.print_exc()
    sys.exit(bad)
