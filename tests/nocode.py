#!/usr/bin/env python3
"""Own kinds of records and automations with branches, waiting, dates, buttons and web addresses. Needs aimock :9200. Usage: python3 tests/nocode.py [name ...]"""
import http.server, json, os, sys, threading, time, traceback, urllib.parse
from live import api, sql, wait, http_
from providers import refused
U = f"{(int(time.time()) * 7 + os.getpid()) % 1000000:06d}"; PORT = 9120 + os.getpid() % 60; WEB = f"http://127.0.0.1:{PORT}"; H = {"Content-Type": "application/json"}; got, answers = [], []
class W(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        b = self.rfile.read(int(self.headers["Content-Length"] or 0)); got.append((self.path, dict(self.headers), json.loads(b or b"{}"))); code, out = answers.pop(0) if answers else (200, {"ok": True})
        self.send_response(code); self.end_headers(); self.wfile.write(json.dumps(out).encode())
    do_PUT = do_POST
    def log_message(self, *a): pass
threading.Thread(target=http.server.ThreadingHTTPServer(("127.0.0.1", PORT), W).serve_forever, daemon=True).start()
uid = lambda n: int(sql(f"SELECT id FROM users WHERE email='{n}@northwind.test'"))
def clean(): sql(f"DELETE FROM automations WHERE name LIKE '%{U}%'; DELETE FROM record_types WHERE name LIKE '%{U}%'; DELETE FROM custom_fields WHERE entity LIKE 'x\\_%{U}%' OR name LIKE '%{U}%'; DELETE FROM contacts WHERE name LIKE '%{U}%'; DELETE FROM webhooks WHERE name LIKE '%{U}%'; DELETE FROM api_keys WHERE name LIKE '%{U}%'; DELETE FROM tasks WHERE title LIKE '%{U}%'")
def kind(name="Vehicles", **k):
    return api("admin", "POST", "/record-types", {"name": f"{name} {U}", "one": "vehicle", "prefix": "VH-", "steps": [{"name": "Waiting"}, {"name": "In work"}, {"name": "Ready", "done": True}], "with_org": True, "fields": [
        {"name": "Brand", "kind": "choice", "options": ["Toyota", "Honda"], "in_list": True}, {"name": "Price", "kind": "number"}, {"name": "Months", "kind": "number"}, {"name": "Insured until", "kind": "date"}, {"name": "Mechanic", "kind": "person"}, {"name": "Papers", "kind": "yes_no"}, {"name": "Extras", "kind": "choices", "options": ["Radio", "Hook"]}], **k})
def field(t, name, kind, **k): return api("admin", "POST", "/r/custom_fields", {"entity": t, "name": name, "kind": kind, **k})
def rec(t, title, who="admin", **k): return api(who, "POST", f"/r/{t}", {"title": title, **k})
def one(t, i): return api("admin", "GET", f"/r/{t}/{i}")
def auto(name, event, actions, **k): return api("admin", "POST", "/r/automations", {"name": f"{name} {U}", "event": event, "actions": actions, **k})["id"]
def runs(a, st=None): return api("admin", "GET", f"/automation-runs?automation={a}" + (f"&status={st}" if st else ""))["rows"]
def done(a, n=1, secs=12):
    wait(f"{n} runs of {a} to end, {sql(f'SELECT last_error FROM automations WHERE id={a}')}", lambda: len([r for r in runs(a) if r["status"] in ("done", "failed")]) >= n, secs); return api("admin", "GET", f"/automation-runs/{runs(a)[0]['id']}")
def person(name, **k): return api("admin", "POST", "/r/contacts", {"name": f"{name} {U}", "phone": f"0304{U}{len(name)}", **k})["id"]
def cond(f, o, v=None): return {"f": f, "o": o, "v": v}

def t_types():
    refused("name", "admin", "POST", "/record-types", {"name": "", "one": "x"}); refused(None, "bilal", "POST", "/record-types", {"name": "x", "one": "x"}, code=403)
    t = kind(); k = t["key"]; assert k == f"x_vehicles_{U}" and [s["key"] for s in t["steps"]] == ["waiting", "in_work", "ready"], t
    s = api("admin", "GET", "/schema")["resources"][k]["def"]; assert s["label"] == f"Vehicles {U}" and [f["name"] for f in s["fields"]][:6] == ["title", "ref", "step", "contact_id", "org_id", "owner_id"], s
    assert any(m["key"] == k and m["path"] == "/records/" + k for m in api("bilal", "GET", "/me")["menu"]), "in the sidebar"
    field(k, "Total", "sum", formula="{price} * (1 + {months} / 100)"); field(k, "Days left", "sum", formula="{insured_until} - today"); field(k, "Part of", "record", target=k)
    refused("formula", "admin", "POST", "/r/custom_fields", {"entity": k, "name": "x", "kind": "sum", "formula": "{price} * ;DROP"}); refused("formula", "admin", "POST", "/r/custom_fields", {"entity": k, "name": "x", "kind": "sum", "formula": "{brand} + 1"}); refused("formula", "admin", "POST", "/r/custom_fields", {"entity": k, "name": "x", "kind": "sum", "formula": "{total} + 1"}); refused("target", "admin", "POST", "/r/custom_fields", {"entity": k, "name": "x", "kind": "record"})
    c = person("Rabia"); day = sql("SELECT to_char((now() AT TIME ZONE 'Asia/Karachi')::date+10,'YYYY-MM-DD')")
    a = rec(k, "LEB-1", "bilal", contact_id=c, custom={"brand": "toyota", "price": 200, "months": 50, "insured_until": day, "mechanic": uid("ayesha"), "extras": ["Hook"], "total": 5}); assert a["ref"] == "VH-1" and a["step"] == "waiting" and a["owner_id"] == uid("bilal") and a["custom"]["total"] == 300 and a["custom"]["days_left"] in (9, 10, 11) and a["custom"]["brand"] == "Toyota" and a["custom_labels"]["mechanic"].startswith("Ayesha"), a
    b = rec(k, "LEB-2", custom={"part_of": a["id"], "price": 10, "months": 0}); assert b["ref"] == "VH-2" and b["custom_labels"]["part_of"] == "LEB-1"
    refused("custom.mechanic", "admin", "POST", f"/r/{k}", {"title": "x", "custom": {"mechanic": int(sql("SELECT id FROM users WHERE company_id<>1 LIMIT 1"))}}); refused("custom.part_of", "admin", "POST", f"/r/{k}", {"title": "x", "custom": {"part_of": 99999999}}); refused("step", "admin", "POST", f"/r/{k}", {"title": "x", "step": "gone"}); refused("title", "admin", "POST", f"/r/{k}", {"title": ""})
    l = lambda *w, q="", s="": [r["title"] for r in api("admin", "GET", f"/r/{k}?w={urllib.parse.quote(json.dumps(w))}&q={q}&sort={s}")["rows"]]
    assert l({"f": "custom.total", "o": "gt", "v": 100}) == ["LEB-1"] and l({"f": "custom.mechanic", "o": "in", "v": [str(uid("ayesha"))]}) == ["LEB-1"] and l({"f": "custom.part_of", "o": "set"}) == ["LEB-2"] and l({"f": "custom.insured_until", "o": "next", "v": 15}) == ["LEB-1"] and l({"f": "step", "o": "in", "v": ["waiting"]}, s="custom.total") == ["LEB-2", "LEB-1"] and l(q="VH-2") == ["LEB-2"] and l(q="Rabia") == ["LEB-1"]
    api("admin", "PATCH", f"/r/{k}/{a['id']}", {"step": "ready"}); v = api("admin", "GET", f"/records/{k}/{a['id']}/view"); assert [(x["kind"], x["now"]) for x in v["log"]] == [("changed", {"step": "ready"}), ("made", {})] and v["log"][0]["user"] and v["record"]["step"] == "ready", v["log"]
    api("bilal", "POST", f"/records/{k}/{a['id']}/notes", {"text": "Papers are here"}); n = api("admin", "GET", f"/records/{k}/{a['id']}/view")["log"][0]; assert n["body"] == "Papers are here"; c2, _ = api("ayesha", "DELETE", f"/records/{k}/{a['id']}/notes/{n['id']}", ok=False); assert c2 == 404; api("bilal", "DELETE", f"/records/{k}/{a['id']}/notes/{n['id']}")
    r = api("admin", "GET", f"/related/contacts/{c}"); assert [(x["res"], x["total"], x["rows"][0]["title"]) for x in r if x["res"] == k] == [(k, 1, "LEB-1")], r
    r = api("admin", "GET", f"/related/{k}/{a['id']}"); assert [(x["by"], x["total"]) for x in r] == [("Part of", 1)], r
    assert [x["label"] for x in api("bilal", "GET", f"/lookup/{k}?q=VH-1")] == ["LEB-1"] and any(x["type"] == k for x in api("bilal", "GET", "/search?q=LEB-1"))
    w = api("admin", "POST", f"/views/{k}", {"name": "Dear", "filters": [{"f": "custom.total", "o": "gt", "v": 100}], "columns": ["title"]}); assert api("admin", "GET", f"/views/{k}")[0]["name"] == "Dear"
    x = api("admin", "POST", f"/r/{k}/bulk", {"all": True, "set": {"step": "in_work"}}); assert x["done"] == 2, x
    csv = api("admin", "GET", f"/records/{k}/export").decode(); assert csv.splitlines()[0].startswith("Name,Number,Step,Contact,Phone of the contact,Company,Owner,Created,Last change,Brand,Price") and f"LEB-1,VH-1,In work,Rabia {U}" in csv and "Ayesha" in csv, csv
    i = api("admin", "POST", f"/records/{k}/import", {"csv": f"plate,who,brand,price,day,mech,step\nLEB-1,,Honda,\"1,500\",01/02/2027,,Ready\nLEB-9,rabia {U},honda,7,2027-01-05,hamza@northwind.test,\nLEB-8,,Honda,1,,nobody,\n,,,,,,\n", "map": {"title": "plate", "contact.name": "who", "custom.brand": "brand", "custom.price": "price", "custom.insured_until": "day", "custom.mechanic": "mech", "step": "step"}, "match": "title"}); assert (i["added"], i["updated"], i["skipped"]) == (1, 1, 1) and "nobody" in i["problems"][0]["text"], i
    z = one(k, a["id"]); assert z["custom"]["price"] == 1500 and z["step"] == "ready" and z["custom"]["months"] == 50 and z["custom"]["insured_until"] == "2027-02-01", z
    # a step that is gone sends its records back to the first one
    st = api("admin", "GET", f"/record-types/{t['id']}")["steps"]; api("admin", "PATCH", f"/record-types/{t['id']}", {"steps": [st[0], {**st[2], "name": "Handed over"}]}); assert one(k, a["id"])["step"] == "ready" and one(k, b["id"])["step"] == "waiting"
    other = person("Second"); api("admin", "POST", "/contacts/merge", {"keep": other, "drop": c}); assert one(k, a["id"])["contact_id"] == other
    c2, e = api("admin", "DELETE", f"/record-types/{t['id']}", {}, ok=False); assert c2 == 409 and "3 records" in e["error"]["message"], e
    api("admin", "DELETE", f"/record-types/{t['id']}", {"records": 3}); assert sql(f"SELECT (SELECT count(*) FROM records WHERE type_id={t['id']})+(SELECT count(*) FROM custom_fields WHERE entity='{k}')+(SELECT count(*) FROM saved_views WHERE resource='{k}')") == "0"

def t_rights():
    agent = int(sql("SELECT role_id FROM users WHERE email='bilal@northwind.test'")); boss = int(sql("SELECT role_id FROM users WHERE email='hamza@northwind.test'")); boss = boss if boss != agent else int(sql(f"SELECT id FROM roles WHERE company_id=1 AND id<>{agent} AND name='Supervisor'"))
    t = kind("Secret", see_roles=[boss]); k = t["key"]; r = rec(k, "Hidden")
    for m, p, d in (("GET", f"/r/{k}", None), ("GET", f"/r/{k}/{r['id']}", None), ("PATCH", f"/r/{k}/{r['id']}", {"title": "x"}), ("GET", f"/records/{k}/{r['id']}/view", None), ("GET", f"/records/{k}/export", None), ("GET", f"/lookup/{k}?q=", None), ("GET", f"/views/{k}", None), ("GET", f"/related/{k}/{r['id']}", None), ("POST", f"/r/{k}/bulk", {"all": True, "del": True})):
        c, _ = api("bilal", m, p, d, ok=False); assert c == 403, (p, c)
    assert k not in api("bilal", "GET", "/schema")["resources"] and not any(m["key"] == k for m in api("bilal", "GET", "/me")["menu"]) and not any(x["type"] == k for x in api("bilal", "GET", "/search?q=Hidden"))
    api("admin", "PATCH", f"/record-types/{t['id']}", {"see_roles": [], "edit_roles": [boss]}); assert len(api("bilal", "GET", f"/r/{k}")["rows"]) == 1; c, _ = api("bilal", "PATCH", f"/r/{k}/{r['id']}", {"title": "x"}, ok=False); assert c == 403
    api("admin", "PATCH", f"/record-types/{t['id']}", {"edit_roles": [], "only_own": True}); assert api("bilal", "GET", f"/r/{k}")["total"] == 0; mine = rec(k, "Mine", "bilal"); assert [x["title"] for x in api("bilal", "GET", f"/r/{k}")["rows"]] == ["Mine"]
    c, _ = api("ayesha", "PATCH", f"/r/{k}/{mine['id']}", {"title": "x"}, ok=False); assert c == 404; c, _ = api("ayesha", "GET", f"/records/{k}/{mine['id']}/view", ok=False); assert c == 404
    for m, p in (("GET", f"/r/{k}"), ("GET", f"/r/{k}/{r['id']}"), ("GET", f"/lookup/{k}")): c, _ = api("admin@bluebird.test", m, p, ok=False); assert c == 404, "another company"

def t_api():
    t = kind("Cars"); k = t["key"]; n = k[2:]; c = person("Omar"); key = api("admin", "POST", "/r/api_keys", {"name": "k" + U, "scopes": ["records"]})["key"]; A = {**H, "Authorization": "Bearer " + key}
    def v1(m, p, d=None, code=200): c, b = http_(m, "/v1" + p, d, A); assert c == code, (p, c, b); return json.loads(b)
    assert any(x["type"] == n and len(x["fields"]) == 7 for x in v1("GET", "/record-types")["record_types"])
    a = v1("POST", f"/records/{n}", {"title": "A-1", "contact": f"Omar {U}", "owner": "ayesha@northwind.test", "fields": {"brand": "honda", "price": 12.5, "extras": ["Radio", "Hook"], "papers": True, "mechanic": "hamza@northwind.test"}, "match": "title"}); assert a["created"] and a["contact"]["id"] == c and a["number"] == "VH-1" and a["fields"]["extras"] == ["Radio", "Hook"] and a["fields"]["papers"] is True and a["fields"]["mechanic"]["name"].startswith("Hamza"), a
    b = v1("POST", f"/records/{n}", {"title": "a-1", "step": "In work", "fields": {"price": 20}, "match": "title"}); assert not b["created"] and b["id"] == a["id"] and b["step"] == "in_work" and b["fields"]["brand"] == "Honda" and b["fields"]["price"] == 20, b
    v1("PATCH", f"/records/{n}/{a['id']}", {"fields": {"price": ""}}); assert v1("GET", f"/records/{n}/{a['id']}")["fields"]["price"] is None; v1("POST", f"/records/{n}/{a['id']}/notes", {"text": "From outside"})
    assert len(v1("GET", f"/records/{n}?brand=Honda&step=in_work")["records"]) == 1 and not v1("GET", f"/records/{n}?brand=Toyota")["records"]; v1("GET", f"/records/{n}?nothing=1", code=400); v1("POST", f"/records/{n}", {"title": "x", "fields": {"nope": 1}}, 400); v1("GET", "/records/unknown", code=404)
    v1("DELETE", f"/records/{n}/{a['id']}"); v1("GET", f"/records/{n}/{a['id']}", code=404)
    o = api("admin", "POST", "/r/api_keys", {"name": "o" + U, "scopes": ["contacts"]})["key"]; c, _ = http_("GET", f"/v1/records/{n}", None, {"Authorization": "Bearer " + o}); assert c == 403

def t_change():
    """a record changes: branch, field, other record, owner, note, webhook"""
    t = kind("Jobs"); k = t["key"]; parts = api("admin", "POST", "/record-types", {"name": f"Parts {U}", "one": "part"})["key"]; field(parts, "Job", "record", target=k); field(k, "Rounds", "number"); c = person("Sana", tags=["vip"]); two = [uid("ayesha"), uid("hamza")]
    api("admin", "POST", "/r/webhooks", {"name": U, "url": WEB + "/hook", "events": ["record.changed"]}); got.clear()
    a = auto("Ready", "record.changed", [{"type": "if", "match": "all", "conds": [cond("contact:tags", "in", ["vip"]), cond("record:custom.price", "gt", 100)], "then": [{"type": "add_tag", "text": "served"}, {"type": "set_field", "target": "record", "field": "custom.rounds", "how": "add", "value": "2"}], "else": [{"type": "note", "text": "Cheap one"}]},
        {"type": "create_record", "entity": parts, "values": {"title": "Part for {{record.title}}"}}, {"type": "assign", "target": "made", "how": "turns", "users": two}, {"type": "set_field", "target": "made", "field": "contact_id", "value": "{{contact.id}}"},
        {"type": "note", "text": "{{record.brand}} of {{contact.name}} is {{record.step}}, was {{was.step}}, {{made.title}}"}], entity=k, trigger={"field": "step", "to": "ready"}, conditions=[cond("record:title", "has", "LEB")])
    r = rec(k, "LEB-7", contact_id=c, custom={"brand": "Honda", "price": 500, "rounds": 1}); api("bilal", "PATCH", f"/r/{k}/{r['id']}", {"step": "in_work"}); time.sleep(1.5); assert not runs(a), "only when it is ready"
    api("bilal", "PATCH", f"/r/{k}/{r['id']}", {"step": "ready"}); x = done(a); assert x["status"] == "done" and x["user"].startswith("Bilal"), x
    assert one(k, r["id"])["custom"]["rounds"] == 3 and "served" in api("admin", "GET", f"/r/contacts/{c}")["tags"]; p = api("admin", "GET", f"/r/{parts}")["rows"][0]; assert p["title"] == "Part for LEB-7" and p["custom"]["job"] == r["id"] and p["contact_id"] == c and p["owner_id"] in two, p
    log = api("admin", "GET", f"/records/{k}/{r['id']}/view")["log"]; assert log[0]["body"] == f"Honda of Sana {U} is Ready, was in_work, Part for LEB-7" and log[1]["auto"] and log[1]["now"] == {"custom.rounds": 3}, log[:3]
    assert [s["p"] for s in x["log"]] == ["1", "1.a1", "1.a2", "2", "3", "4", "5"] and x["log"][0]["text"] == "Yes", x["log"]
    wait("the webhook", lambda: [g for g in got if g[2]["data"].get("changes", {}).get("step", {}).get("to") == "ready"], 8)
    q = rec(k, "LEB-8", custom={"price": 5}); api("admin", "PATCH", f"/r/{k}/{q['id']}", {"step": "ready"}); done(a, 2); l = api("admin", "GET", f"/records/{k}/{q['id']}/view")["log"]; assert any(e["body"] == "Cheap one" for e in l); x = done(a, 2); assert x["status"] == "failed" and "Step 4" in x["error"] and "empty" not in x["error"] or x["status"] == "done", x
    n = [api("admin", "GET", f"/r/{parts}")["rows"][i]["owner_id"] for i in (0, 1)]; assert sorted(n) == sorted(two), ("in turns", n)
    # the same for contacts, with once for each record
    b = auto("Stage", "record.changed", [{"type": "create_task", "text": f"Call {{{{contact.name}}}}", "minutes": 5}], entity="contacts", trigger={"field": "status"}, once=True); api("admin", "PATCH", f"/r/contacts/{c}", {"status": "qualified"}); done(b); api("admin", "PATCH", f"/r/contacts/{c}", {"status": "customer"}); time.sleep(2); assert len(runs(b)) == 1, "once"
    d = auto("New", "record.created", [{"type": "set_field", "target": "record", "field": "city", "value": "Multan"}], entity="contacts", conditions=[cond("var:title", "has", "Fresh")]); f = person("Fresh"); done(d); assert api("admin", "GET", f"/r/contacts/{f}")["city"] == "Multan"
    g = auto("Gone", "record.deleted", [{"type": "create_task", "text": f"Gone {{{{record.title}}}} {{{{record.city}}}} {U}"}], entity="contacts"); api("admin", "DELETE", f"/r/contacts/{f}"); done(g); assert sql(f"SELECT 1 FROM tasks WHERE title='Gone Fresh {U} Multan {U}'")

def t_wait():
    t = kind("Repairs"); k = t["key"]; c = person("Wasim")
    a = auto("Wait", "record.created", [{"type": "wait_for", "event": "record.changed", "conds": [cond("record:step", "is", "ready")], "n": 1, "unit": "days", "then": [{"type": "note", "text": "In time"}], "else": [{"type": "note", "text": "Too late"}]}, {"type": "wait", "n": 2, "unit": "days", "at": "10:30"}, {"type": "note", "text": "After"}], entity=k)
    x, y = rec(k, "W-1", contact_id=c), rec(k, "W-2"); wait("both wait", lambda: len([r for r in runs(a, "waiting")]) == 2, 8); notes = lambda i: [e["body"] for e in api("admin", "GET", f"/records/{k}/{i}/view")["log"] if e["kind"] == "note"]
    api("admin", "PATCH", f"/r/{k}/{x['id']}", {"step": "in_work"}); time.sleep(1.5); assert not notes(x["id"]); api("admin", "PATCH", f"/r/{k}/{x['id']}", {"step": "ready"}); wait("in time", lambda: notes(x["id"]) == ["In time"], 8)
    ry = next(r for r in runs(a) if r["row_id"] == y["id"]); api("admin", "POST", f"/automation-runs/{ry['id']}/now"); wait("too late", lambda: notes(y["id"]) == ["Too late"], 8)
    rx = next(r for r in runs(a) if r["row_id"] == x["id"]); assert rx["status"] == "waiting" and rx["wait_event"] == "" and sql(f"SELECT to_char(wake_at AT TIME ZONE 'Asia/Karachi','HH24:MI') FROM automation_runs WHERE id={rx['id']}") == "10:30", rx
    api("admin", "PATCH", f"/r/automations/{a}", {"enabled": False}); sql(f"UPDATE automation_runs SET wake_at=now() WHERE id={rx['id']}"); time.sleep(3); assert notes(x["id"]) == ["In time"], "it is off"; api("admin", "PATCH", f"/r/automations/{a}", {"enabled": True}); wait("after", lambda: notes(x["id"]) == ["After", "In time"], 8)
    assert api("admin", "POST", f"/automations/{a}/stop-all")["stopped"] == 1; c2, e = api("admin", "POST", f"/automation-runs/{ry['id']}/now", ok=False); assert c2 == 409, e
    # an event of the platform with the same person: a new deal is won
    b = auto("Won?", "record.created", [{"type": "wait_for", "event": "deal.won", "conds": [cond("var:amount", "gt", 100)], "n": 3, "unit": "hours", "then": [{"type": "add_tag", "text": "buyer"}]}], entity="contacts"); p = person("Buyer"); wait("it waits", lambda: runs(b, "waiting"), 8)
    won, op = int(sql("SELECT id FROM stages WHERE company_id=1 AND kind='won' LIMIT 1")), int(sql("SELECT id FROM stages WHERE company_id=1 AND kind='open' LIMIT 1")); d = [api("admin", "POST", "/r/deals", {"title": U, "contact_id": p, "stage_id": op, "amount": m})["id"] for m in (50, 900)]
    api("admin", "PATCH", f"/r/deals/{d[0]}", {"stage_id": won}); time.sleep(1.5); assert runs(b, "waiting"), "too small"; api("admin", "PATCH", f"/r/deals/{d[1]}", {"stage_id": won}); done(b); assert "buyer" in api("admin", "GET", f"/r/contacts/{p}")["tags"]; [api("admin", "DELETE", f"/r/deals/{i}") for i in d]
    # until a date of the record
    e = auto("Until", "record.created", [{"type": "wait", "until": "{{record.insured_until}}", "how": "before", "n": 3, "unit": "days", "at": "08:15"}, {"type": "stop"}], entity=k); z = rec(k, "W-3", custom={"insured_until": "2027-03-10"}); wait("it waits", lambda: runs(e, "waiting"), 8); assert sql(f"SELECT to_char(wake_at AT TIME ZONE 'Asia/Karachi','YYYY-MM-DD HH24:MI') FROM automation_runs WHERE automation_id={e}") == "2027-03-07 08:15"

def t_web():
    """a web address starts it, it asks another system and the AI"""
    a = auto("Web", "web", [{"type": "web_request", "method": "POST", "url": WEB + "/price?for={{customer.city}}", "headers": [{"name": "X-Key", "value": "k-{{id}}"}], "send": [{"name": "who", "value": "{{customer.name}}"}], "save": [{"name": "price", "value": "result.0.price"}]},
        {"type": "ask_ai", "text": "Say in one word how {{customer.name}} feels", "as": "mood", "choices": ["good", "bad"]}, {"type": "create_record", "entity": "contacts", "values": {"name": "{{customer.name}}", "phone": "{{phone}}", "city": "{{customer.city}}"}}, {"type": "set_field", "target": "made", "field": "tags", "how": "add", "value": "price-{{web.price}},{{ai.mood}}"}, {"type": "web_request", "url": WEB + "/raw", "body": '{"n": "{{customer.name}}", "p": {{web.price}}}'}])
    u = api("admin", "GET", f"/automations/{a}/web")["url"].split("/hooks/")[1]; got.clear(); answers[:] = [(503, {}), (200, {"result": [{"price": 77}]})]; sent = {"id": 5, "phone": f"0305{U}1", "customer": {"name": f'Zoya "Z" {U}', "city": "Rahim Yar"}}
    c, b = http_("POST", "/hooks/" + u, sent, H); assert c == 202 and json.loads(b)["started"], b; x = done(a, 1, 25); assert x["status"] == "done", x
    assert len(got) == 3 and got[0][0] == "/price?for=Rahim%20Yar" and got[1][1]["X-Key"] == "k-5" and got[1][2] == {"who": sent["customer"]["name"]} and got[2][2] == {"n": sent["customer"]["name"], "p": 77}, got
    p = json.loads(sql(f"SELECT row_to_json(k) FROM contacts k WHERE phone_norm='92305{U}1'")); assert p["name"] == sent["customer"]["name"] and "price-77" in p["tags"] and p["tags"][-1] in ("good", "bad") and p["city"] == "Rahim Yar", p
    assert api("admin", "GET", f"/automations/{a}/web")["last"]["customer"]["city"] == "Rahim Yar"; c, _ = http_("POST", "/hooks/auto/unknown", {}, H); assert c == 404; c, _ = http_("POST", "/hooks/" + u, b"{no", H); assert c == 400
    answers[:] = [(400, {"error": "no"})]; http_("POST", "/hooks/" + u + "?id=6", {"customer": {"name": "x"}}, H); done(a, 2); x = api("admin", "GET", f"/automation-runs/{runs(a)[0]['id']}"); assert x["status"] == "failed" and "Step 1" in x["error"] and "400" in x["error"], x; assert "400" in sql(f"SELECT last_error FROM automations WHERE id={a}")
    answers[:] = [(200, {"result": [{"price": 1}]})]; api("admin", "POST", f"/automation-runs/{x['id']}/again"); wait("again", lambda: api("admin", "GET", f"/automation-runs/{x['id']}")["status"] == "done", 10); api("admin", "PATCH", f"/r/automations/{a}", {"enabled": False}); c, b = http_("POST", "/hooks/" + u, {}, H); assert c == 202 and not json.loads(b)["started"]
    sql(f"DELETE FROM contacts WHERE phone_norm='92305{U}1' OR name='x'")

def t_clock():
    t = kind("Policies"); k = t["key"]; day = lambda n: sql(f"SELECT to_char((now() AT TIME ZONE 'Asia/Karachi')::date+{n},'YYYY-MM-DD')"); r = [rec(k, f"P{i}", custom={"insured_until": day(n)}) for i, n in enumerate((7, 7, 8, -300))]; api("admin", "PATCH", f"/r/{k}/{r[1]['id']}", {"step": "ready"})
    a = auto("Ends", "date", [{"type": "note", "text": "Ends on {{record.insured_until}}"}], entity=k, trigger={"field": "custom.insured_until", "days": 7, "side": "before", "at": "09:00"}, conditions=[cond("record:step", "not", ["ready"])]); assert sql(f"SELECT to_char(next_at AT TIME ZONE 'Asia/Karachi','HH24:MI')||(next_at>now()) FROM automations WHERE id={a}") == "09:00true"
    x = api("admin", "POST", "/automations/count", {"event": "date", "entity": k, "trigger": {"field": "custom.insured_until", "days": 7, "side": "before", "at": "00:00"}}); assert x["records"] in (1, 2), x
    sql(f"UPDATE automations SET next_at=((now() AT TIME ZONE 'Asia/Karachi')::date::timestamp AT TIME ZONE 'Asia/Karachi') WHERE id={a}"); wait("the date", lambda: len(runs(a)) == 1, 25); assert done(a)["title"] == "P0"; wait("the next day", lambda: sql(f"SELECT next_at>now() FROM automations WHERE id={a}") == "t", 40); assert len(runs(a)) == 1
    b = auto("Each", "schedule", [{"type": "set_field", "target": "record", "field": "step", "value": "In work"}], entity=k, once=True, trigger={"every": "week", "weekdays": [1, 3], "at": "07:30", "each": True}, conditions=[cond("record:step", "is", "waiting")]); assert sql(f"SELECT extract(isodow FROM next_at AT TIME ZONE 'Asia/Karachi')::int IN (1,3) FROM automations WHERE id={b}") == "t"
    c = auto("Hour", "schedule", [{"type": "create_task", "text": f"Look {U}"}], trigger={"every": "hour", "at": "00:20"}); m = auto("Month", "schedule", [{"type": "stop"}], trigger={"every": "month", "day": 31, "at": "06:00"}); assert sql(f"SELECT (next_at AT TIME ZONE 'Asia/Karachi')::date=(date_trunc('month',next_at AT TIME ZONE 'Asia/Karachi')+interval '1 month -1 day')::date FROM automations WHERE id={m}") == "t"
    sql(f"UPDATE automations SET next_at=now() WHERE id IN ({b},{c})"); wait("three records", lambda: len(runs(b)) == 3 and len(runs(c)) == 1, 25); done(b, 3); assert one(k, r[2]["id"])["step"] == "in_work" and one(k, r[1]["id"])["step"] == "ready"; done(c); assert sql(f"SELECT 1 FROM tasks WHERE title='Look {U}'")

def t_button():
    t = kind("Orders"); k = t["key"]; r, q = rec(k, "B-1"), rec(k, "B-2"); a = auto("Press", "button", [{"type": "note", "text": "{{answer}} by {{pressed_by}}"}], entity=k, trigger={"label": "Say it", "ask": "What?"})
    assert [b["label"] for b in api("bilal", "GET", f"/automation-buttons/{k}")] == ["Say it"]; x = api("bilal", "POST", f"/automations/{a}/press", {"ids": [r["id"], q["id"], 1], "answer": "Hello"}); assert x["started"] == 2, x; done(a, 2)
    assert api("admin", "GET", f"/records/{k}/{r['id']}/view")["log"][0]["body"].startswith("Hello by Bilal"); boss = int(sql("SELECT id FROM roles WHERE company_id=1 AND name='Supervisor'")); api("admin", "PATCH", f"/r/automations/{a}", {"trigger": {"label": "Say it", "roles": [boss]}}); assert not api("ayesha", "GET", f"/automation-buttons/{k}"); c, _ = api("ayesha", "POST", f"/automations/{a}/press", {"ids": [r["id"]]}, ok=False); assert c == 403
    # a test changes nothing
    d = {"event": "button", "entity": k, "row_id": r["id"], "trigger": {"label": "x"}, "conditions": [cond("record:step", "is", "ready")], "actions": [{"type": "if", "conds": [cond("record:title", "is", "B-1")], "then": [{"type": "set_field", "target": "record", "field": "title", "value": "{{record.title}}!"}]}, {"type": "wait_for", "event": "call.ended", "n": 1, "unit": "days", "else": [{"type": "note", "text": "late"}]}, {"type": "create_record", "entity": "deals", "values": {"title": "D {{record.title}}"}}, {"type": "web_request", "url": WEB + "/no"}]}
    n = len(got); x = api("admin", "POST", "/automations/try", d); assert not x["starts"] and [l["p"] for l in x["log"]] == ["1", "1.a1", "2", "3", "4"] and x["log"][1]["text"] == "Name: B-1!" and all(l["ok"] for l in x["log"]), x; x = api("admin", "POST", "/automations/try", {**d, "late": True}); assert [l["p"] for l in x["log"]] == ["1", "1.a1", "2", "2.b1", "3", "4"]
    assert one(k, r["id"])["title"] == "B-1" and not [g for g in got[n:] if g[0] != '/hook'] and not sql("SELECT 1 FROM deals WHERE title='D B-1'")

def t_report():
    k = kind("Rents", only_own=True); t = k["key"]; run = lambda d, who="admin", **x: api(who, "POST", "/report-run", {"def": {"data": t, "period": "7d", "at": "created_at", **d}, **x})
    assert t in [x["key"] for x in api("admin", "GET", "/report-data")["sets"]]; names = {f["label"]: f["name"] for f in api("admin", "GET", "/report-data/" + t)["fields"]}; assert {"Step", "Finished", "Owner", "Brand", "Price"} <= set(names), names
    step = [s["key"] for s in k["steps"]] if "steps" in k else [s["key"] for s in api("admin", "GET", f"/record-types/{k['id']}")["steps"]]
    for i, (st, price, who) in enumerate([(0, 100, "admin"), (0, 300, "ayesha"), (2, 500, "ayesha")]): rec(t, f"R{i} {U}", step=step[st], owner_id=uid(who), custom={"price": price, "months": 2, "brand": "Honda"})
    r = run({"show": "table", "by": names["Step"], "sums": [{"op": "count"}, {"op": "sum", "f": names["Price"]}]}); got_ = {x["k"]: (x["s0"], x["s1"]) for x in r["rows"]}; assert got_ == {"Waiting": (2, 400), "Ready": (1, 500)}, r["rows"]
    r = run({"show": "number", "sums": [{"op": "count"}], "conds": [{"f": names["Owner"], "o": "is", "v": sql(f"SELECT name FROM users WHERE id={uid('ayesha')}")}]}); assert r["total"]["s0"] == 2, r
    r = run({"show": "rows", "cols": ["title", names["Step"]]}); assert r["count"] == 3 and all(x["id"] for x in r["rows"]), r
    r = run({"show": "number", "sums": [{"op": "count"}]}, "bilal"); assert r["total"]["s0"] == 0, "a supervisor sees only their own ones here"
    o = kind("Hidden", see_roles=[1]); assert o["key"] not in [x["key"] for x in api("bilal", "GET", "/report-data")["sets"]]; refused("data", "bilal", "POST", "/report-run", {"def": {"data": o["key"], "period": "7d", "at": "created_at", "show": "number", "sums": [{"op": "count"}]}})

def t_alone():
    """A company with one module, or with none for calls: its own records and automations work without the others."""
    from kinds import gone; from live import tokens; pw = "My-Own-Pass-77"
    def one_(mod):
        m = f"solo{mod}{U}"; r = api("super", "POST", "/platform/companies", {"name": f"Solo {mod} {U}", "slug": m, "timezone": "Asia/Karachi", "country_code": "92", "max_users": 5, "modules": [mod], "admin_name": "Owner", "admin_email": f"o@{m}.test"}); me = f"o@{m}.test"
        try:
            c, b = http_("POST", "/api/auth/login", {"email": me, "password": r["admin_password"]}); http_("POST", "/api/me/password", {"current": r["admin_password"], "next": pw}, {"Authorization": "Bearer " + json.loads(b)["access"]}); c, b = http_("POST", "/api/auth/login", {"email": me, "password": pw}); tokens[me] = (json.loads(b)["access"], time.time())
            t = api(me, "POST", "/record-types", {"name": "Cars", "one": "car", "with_contact": True, "with_org": True, "with_owner": True, "steps": [{"name": "New"}, {"name": "Done", "done": True}], "fields": [{"name": "Price", "kind": "number"}]}); k = t["key"]
            menu = [x["key"] for x in api(me, "GET", "/me")["menu"]]; assert k in menu and "automations" in menu and "record-types" in menu, menu
            kit = api(me, "GET", "/automations/kit"); kinds = {x["key"] for x in kit["kinds"]}; assert k in kinds and ("deals" in kinds) == (mod == "crm") and ("orders" in kinds) == (mod == "robocall"), (mod, kinds); assert any(e["name"].startswith("deal.") for e in kit["events"]) == (mod == "crm"), mod
            fields = [f["name"] for f in next(x for x in kit["kinds"] if x["key"] == k)["def"]["fields"]]; assert ("contact_id" in fields) == (mod in ("crm", "outreach")), (mod, fields)
            a = api(me, "POST", "/r/automations", {"name": "Done", "event": "record.changed", "entity": k, "trigger": {"field": "step", "to": "done"}, "actions": [{"type": "set_field", "target": "record", "field": "custom.price", "how": "add", "value": "5"}, {"type": "notify", "text": "{{record.title}} is ready"}]})["id"]
            i = api(me, "POST", f"/r/{k}", {"title": "One", "custom": {"price": 10}})["id"]; api(me, "PATCH", f"/r/{k}/{i}", {"step": "done"}); wait(mod + ": the automation changes the price", lambda: api(me, "GET", f"/r/{k}/{i}")["custom"]["price"] == 15, 12)
            wait(mod + ": it is done", lambda: [x["status"] for x in api(me, "GET", f"/automation-runs?automation={a}")["rows"]] == ["done"], 12); assert api(me, "GET", f"/records/{k}/{i}/view")["log"]; return mod, len(kit["events"]), len(kit["steps"])
        finally: gone(r["id"])
    from concurrent.futures import ThreadPoolExecutor
    with ThreadPoolExecutor(3) as x: print("  modules, events, steps:", list(x.map(one_, ["crm", "calls", "dialer", "robocall", "meta", "outreach"])))

def t_safe():
    t = kind("Loops"); k = t["key"]; field(k, "Count", "number"); a = auto("Loop", "record.changed", [{"type": "set_field", "target": "record", "field": "custom.count", "how": "add", "value": "1"}], entity=k); r = rec(k, "L"); api("admin", "PATCH", f"/r/{k}/{r['id']}", {"custom": {"count": 1}})
    wait("the end of the loop", lambda: "again and again" in sql(f"SELECT last_error FROM automations WHERE id={a}"), 40); n = one(k, r["id"])["custom"]["count"]; assert n < 12, n; time.sleep(2); assert one(k, r["id"])["custom"]["count"] == n
    b = auto("Breed", "contact.created", [{"type": "create_record", "entity": "contacts", "values": {"name": f"Child {U}"}}], conditions=[cond("var:name", "has", U)]); person("Mother"); wait("the end", lambda: "again and again" in sql(f"SELECT last_error FROM automations WHERE id={b}"), 40); assert int(sql(f"SELECT count(*) FROM contacts WHERE name='Child {U}'")) < 10
    bad = lambda f, **d: refused(f, "admin", "POST", "/r/automations", {"name": "x " + U, "event": "record.changed", "entity": k, "actions": [{"type": "stop"}], **d})
    bad("entity", entity="users"); bad("entity", entity="x_none"); bad("trigger", trigger={"field": "nope"}); bad("trigger", event="date", trigger={"field": "title"}); bad("trigger", event="button"); bad("trigger", event="schedule", trigger={"every": "minute"}); bad("conditions", conditions=[cond("record:nope", "is", 1)]); bad("conditions", conditions=[cond("sql:x", "is", 1)])
    for s in ({"type": "nope"}, {"type": "if"}, {"type": "wait"}, {"type": "wait", "n": 900, "unit": "days"}, {"type": "wait_for", "event": "nope", "n": 1, "unit": "days"}, {"type": "set_field", "field": "created_at", "value": "x"}, {"type": "set_field", "field": "custom.nope", "value": "x"}, {"type": "create_record", "entity": "users"}, {"type": "create_record", "entity": "contacts", "values": {"nope": "1"}}, {"type": "assign", "users": []}, {"type": "web_request", "url": "file:///etc/passwd"}, {"type": "start_automation", "automation_id": 99999999}, {"type": "note", "text": ""}, {"type": "if", "conds": [cond("record:title", "is", "x")], "then": [{"type": "nope"}]}): bad("actions", actions=[s])
    c, _ = api("bilal", "GET", "/automation-runs", ok=False); assert c == 403; assert api("admin@bluebird.test", "GET", "/automation-runs")["total"] == 0 or not any(U in x["name"] for x in api("admin@bluebird.test", "GET", "/automation-runs")["rows"]); c, _ = api("admin@bluebird.test", "POST", f"/automations/{a}/stop-all"  , ok=False); assert sql(f"SELECT count(*) FROM automations WHERE id={a}") == "1"
    kit = api("admin", "GET", "/automations/kit"); assert {"contacts", "deals", k} <= {x["key"] for x in kit["kinds"]} and any(e["name"] == "deal.won" and e["entity"] == "deals" and "amount" in e["values"] for e in kit["events"])

if __name__ == "__main__":
    todo = sys.argv[1:] or [n[2:] for n in globals() if n.startswith("t_")]; bad = 0
    try:
        for n in todo:
            try: globals()["t_" + n](); print("PASS", n, flush=True)
            except Exception: bad += 1; print("FAIL", n, flush=True); traceback.print_exc()
    finally: clean()
    sys.exit(bad > 0)
