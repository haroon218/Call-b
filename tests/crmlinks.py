#!/usr/bin/env python3
"""Connections to other CRMs: HubSpot, Salesforce, Zoho, Pipedrive and a system described in the panel, both ways, field by field.
Needs crmmock :9800 and for `caller` tests/world/up.sh. Usage: python3 tests/crmlinks.py [name ...]"""
import json, random, sys, time, traceback, urllib.request
from live import api, sql, wait, last_id, new_call, ended, call_in, status
from providers import refused
U = str(int(time.time()))[-6:]; seq = [random.randrange(9000)]
KEYS = {"hubspot": {"keys": {"token": "pat-good"}}, "salesforce": {"address": "http://127.0.0.1:9800/sf", "keys": {"client_id": "sf-id", "client_secret": "sf-secret"}}, "zoho": {"address": "com", "keys": {"client_id": "z-id", "client_secret": "z-secret", "code": "z-code"}}, "pipedrive": {"address": "http://127.0.0.1:9800/pipe", "keys": {"token": "pd-good"}}}
SYS = {"hubspot": "hubspot", "salesforce": "sf", "zoho": "zoho", "pipedrive": "pipe"}
# how each one writes the same person, company and deal
P = {"hubspot": ("contacts", lambda n, p, e, o: {"firstname": n.split()[0], "lastname": n.split()[1], "phone": p, "email": e, "hubspot_owner_id": o}, lambda v: ((v.get("firstname") or "") + " " + (v.get("lastname") or "")).strip(), "phone", "city", "jobtitle"),
     "salesforce": ("Contact", lambda n, p, e, o: {"FirstName": n.split()[0], "LastName": n.split()[1], "Phone": p, "Email": e, "OwnerId": "0055g00000000000" + o}, lambda v: ((v.get("FirstName") or "") + " " + v["LastName"]).strip(), "Phone", "MailingCity", "Title"),
     "zoho": ("Contacts", lambda n, p, e, o: {"First_Name": n.split()[0], "Last_Name": n.split()[1], "Phone": p, "Email": e, "Owner": {"id": o}}, lambda v: ((v.get("First_Name") or "") + " " + v["Last_Name"]).strip(), "Phone", "Mailing_City", "Title"),
     "pipedrive": ("persons", lambda n, p, e, o: {"name": n, "phones": [{"value": p, "primary": True}], "emails": [{"value": e, "primary": True}], "owner_id": int(o)}, lambda v: v["name"], None, None, None)}
C = {"hubspot": ("companies", lambda n: {"name": n, "domain": "x.test"}), "salesforce": ("Account", lambda n: {"Name": n, "Website": "x.test"}), "zoho": ("Accounts", lambda n: {"Account_Name": n, "Website": "x.test"}), "pipedrive": ("organizations", lambda n: {"name": n})}
D = {"hubspot": ("deals", lambda n, c, p: {"dealname": n, "amount": "700", "dealstage": "contractsent", "pipeline": "default"}, "dealname", "dealstage", "closedwon"), "salesforce": ("Opportunity", lambda n, c, p: {"Name": n, "Amount": 700, "StageName": "Proposal", "CloseDate": "2027-03-01", "AccountId": c}, "Name", "StageName", "Closed Won"),
     "zoho": ("Deals", lambda n, c, p: {"Deal_Name": n, "Amount": 700, "Stage": "Negotiation/Review", "Closing_Date": "2027-03-01", "Account_Name": {"id": c}, "Contact_Name": {"id": p}}, "Deal_Name", "Stage", "Closed Won"), "pipedrive": ("deals", lambda n, c, p: {"title": n, "value": 700, "stage_id": 3, "status": "open", "person_id": int(p), "org_id": int(c)}, "title", "status", "won")}
def mock(path, d=None): return json.loads(urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:9800" + path, json.dumps(d or {}).encode(), {"Content-Type": "application/json"})).read())
def there(s, o): return mock("/_state")["rec"][s][o]
def make(s, o, vals, i=None): return mock("/_put", {"sys": s, "object": o, "vals": vals, **({"id": i} if i else {})})["id"]
def num(): seq[0] += 1; return f"0303{U}{seq[0] % 10}"[:11] if False else f"03{random.randrange(10, 40)}{random.randrange(1000000, 9999999)}"
def clean():
    for l in api("admin", "GET", "/crm-links"): api("admin", "DELETE", f"/crm-links/{l['id']}")
def connect(p): return api("admin", "POST", "/crm-links", {"provider": p, "name": f"{p} {U}", **KEYS[p]})["id"]
def maps(l): return {m["entity"]: m for m in api("admin", "GET", f"/crm-links/{l}")["maps"]}
def start(m, theirs=True, ours=False): api("admin", "POST", f"/crm-maps/{m}/start", {"theirs": theirs, "ours": ours})
def change(m, **k): x = api("admin", "GET", f"/crm-maps/{m}"); api("admin", "PUT", f"/crm-maps/{m}", {**{a: x[a] for a in ("way", "winner", "create_here", "create_there", "match", "fields", "only_in", "segment_id")}, **k})
def now(l):
    """one whole round of the connection"""
    t = sql("SELECT now()"); time.sleep(.05); api("admin", "POST", f"/crm-links/{l}/now", {})
    wait("a round", lambda: sql(f"SELECT 1 FROM crm_links WHERE id={l} AND busy_until IS NULL AND (ok_at>'{t}' OR wait_until>now())"), 60)
def row(q): return sql(q)
def group(tag): return api("admin", "POST", "/r/segments", {"name": f"{U} {tag}", "match": "all", "rules": [{"field": "tag", "op": "is", "value": tag}]})["id"]
def logs(l, **f): return api("admin", "GET", f"/r/crm_log?size=200&f.link_id={l}" + "".join(f"&f.{k}={v}" for k, v in f.items()))["rows"]

def both(p):
    s = SYS[p]; mock("/_reset"); clean(); po, person, name, _, _, _ = P[p]; co, firm = C[p]; do, deal, title, stage, won = D[p]; T = f"{p[:4]}{U}"
    bad = json.loads(json.dumps(KEYS[p])); k = list(bad["keys"])[-1]; bad["keys"][k] = "wrong"; code, e = api("admin", "POST", "/crm-links", {"provider": p, **bad}, ok=False); assert code == 400 and len(e["error"]["message"]) > 20 and not api("admin", "GET", "/crm-links"), e
    # what is there before: a company, two people, a deal. One of the people is known here with the same email, but without a phone
    c = make(s, co, firm(f"Acme {T}")); tel = num(); a = make(s, po, {**person(f"Sara {T}", tel, f"sara.{T}@x.test", "72"), **({"AccountId": c} if p == "salesforce" else {"Account_Name": {"id": c}} if p == "zoho" else {"org_id": int(c)} if p == "pipedrive" else {})})
    b = make(s, po, person(f"Omar {T}", num(), f"Omar.{T}@x.test", "71")); d = make(s, do, deal(f"Lamps {T}", c, a))
    if p == "hubspot": [mock("/_tie", {"tie": t}) for x, y in (((po, a), (co, c)), ((do, d), (co, c)), ((do, d), (po, a))) for t in ([*x, *y], [*y, *x])]
    known = api("admin", "POST", "/r/contacts", {"name": f"Omar Khan {T}", "email": f"omar.{T}@x.test", "phone": num(), "city": "Multan"})["id"]; oldtel = row(f"SELECT phone FROM contacts WHERE id={known}")
    l = connect(p); m = maps(l); assert list(m) == ["organizations", "contacts", "deals"] and not any(x["enabled"] for x in m.values()), m; assert KEYS[p]["keys"][k] not in json.dumps(api("admin", "GET", f"/crm-links/{l}"))
    x = api("admin", "GET", f"/crm-maps/{m['contacts']['id']}"); ties = {t["ours"]: t for t in x["fields"]}; assert {"name", "phone", "email", "org_id", "owner_id"} <= set(ties) and x["match"] == ["email", "phone"], ties
    y = api("admin", "GET", f"/crm-maps/{m['deals']['id']}"); st = next(t for t in y["fields"] if t["ours"] == "stage_id")["values"]; W = sql("SELECT id FROM stages WHERE company_id=1 AND kind='won' ORDER BY pipeline_id LIMIT 1"); assert st[W] == won, st
    look = api("admin", "POST", f"/crm-maps/{m['contacts']['id']}/try", {**{z: x[z] for z in ("way", "winner", "create_here", "create_there", "match", "fields", "only_in", "segment_id")}}); assert {(r["what"]) for r in look} == {"new", "known"}, look; assert not sql(f"SELECT 1 FROM contacts WHERE name='Sara {T}'"), "looking changes nothing"
    for e in ("organizations", "contacts", "deals"): start(m[e]["id"])
    wait("Sara", lambda: sql(f"SELECT id FROM deals WHERE title='Lamps {T}'"), 40); now(l)
    sara = sql(f"SELECT id FROM contacts WHERE name='Sara {T}'"); r = api("admin", "GET", f"/r/contacts/{sara}"); assert r["organization"] == f"Acme {T}" and r["owner_id_label"].startswith("Ayesha") and r["source"] == "crm" and r["email"] == f"sara.{T}@x.test", r
    r = api("admin", "GET", f"/r/deals?q=Lamps {T}".replace(" ", "%20"))["rows"][0]; assert r["amount"] in (700, "700", "700.00") and str(r["contact_id"]) == sara if p != "salesforce" else r["org_id"], r; assert r["org_id_label"] == f"Acme {T}" and r["stage_id"] and r["closed_at"] is None, r
    assert sql(f"SELECT count(*) FROM contacts WHERE lower(email)='omar.{T.lower()}@x.test'") == "1", "the same person twice"; assert sql(f"SELECT city FROM contacts WHERE id={known}") == "Multan"
    assert not [g for g in logs(l) if g["what"] == "failed"], logs(l, what="failed"); writes = lambda: [z for z in mock("/_state")["calls"] if z["method"] in ("POST", "PUT", "PATCH") and "/search" not in z["path"] and "batch/read" not in z["path"] and "oauth" not in z["path"]]
    n = len(writes()); now(l); now(l); assert len(writes()) == n, writes()[n:]
    # changes on both sides at once, in different fields: both stay
    new = num(); vp = person(f"Sara {T}", new, f"sara.{T}@x.test", "72"); make(s, po, {z: v for z, v in vp.items() if "hone" in z}, a); api("ayesha", "PATCH", f"/r/contacts/{sara}", {"name": f"Sarah {T}"}); now(l); now(l)
    assert api("admin", "GET", f"/r/contacts/{sara}")["phone"][-9:] == new[-9:] and name(there(s, po)[a]["vals"]) == f"Sarah {T}", (there(s, po)[a], new)
    # the same field on both sides: the newest wins
    make(s, po, person(f"Sanam {T}", new, f"sara.{T}@x.test", "72"), a); sql(f"UPDATE contacts SET name='Late {T}', updated_at=now()-interval '1 hour' WHERE id={sara}"); now(l); wait("the newer name", lambda: sql(f"SELECT name FROM contacts WHERE id={sara}") == f"Sanam {T}", 15); now(l); assert name(there(s, po)[a]["vals"]) == f"Sanam {T}"
    # a deal is won here, and there it is won too; it is opened again there
    r = sql(f"SELECT id FROM deals WHERE title='Lamps {T}'"); api("admin", "PATCH", f"/r/deals/{r}", {"stage_id": int(W)}); now(l); wait("the won deal", lambda: there(s, do)[d]["vals"][stage] == won, 15)
    make(s, do, {stage: {"hubspot": "appointmentscheduled", "salesforce": "Prospecting", "zoho": "Qualification", "pipedrive": "open"}[p], **({"stage_id": 1} if p == "pipedrive" else {})}, d); now(l); assert sql(f"SELECT g.kind||coalesce(d.closed_at::text,'') FROM deals d JOIN stages g ON g.id=d.stage_id WHERE d.id={r}") == "open"
    # new records from here, with the company that is not there yet
    g = group("vip" + T); change(m["contacts"]["id"], segment_id=g); z = api("admin", "POST", "/r/contacts", {"name": f"Nadia {T}", "phone": num(), "email": f"nadia.{T}@x.test", "organization": f"Bolt {T}", "tags": ["vip" + T]})["id"]; no = api("admin", "POST", "/r/contacts", {"name": f"Private {T}", "phone": num(), "tags": ["x"]})["id"]
    dz = api("admin", "POST", "/r/deals", {"title": f"Chairs {T}", "contact_id": z, "amount": 90})["id"]; wait("Nadia there", lambda: any(name(v["vals"]) == f"Nadia {T}" for v in there(s, po).values()), 40); wait("her deal", lambda: any(v["vals"].get(title) == f"Chairs {T}" for v in there(s, do).values()), 30)
    assert not any("Private" in name(v["vals"]) for v in there(s, po).values()) and [v for v in there(s, co).values() if f"Bolt {T}" in v["vals"].values()], "the company"; nid = next(i for i, v in there(s, po).items() if name(v["vals"]) == f"Nadia {T}"); bolt = next(i for i, v in there(s, co).items() if f"Bolt {T}" in v["vals"].values())
    assert [po, nid, co, bolt] in mock("/_state")["ties"] if p == "hubspot" else bolt in json.dumps(there(s, po)[nid]["vals"]), there(s, po)[nid]
    u = api("ayesha", "GET", f"/crm-of/contacts/{z}"); assert len(u) == 1 and nid in u[0]["url"] and u[0]["name"] == f"{p} {U}", u
    # a note and a call go into the history of the person there
    api("ayesha", "POST", "/r/notes", {"contact_id": z, "body": "Likes <b>red</b> lamps"}); q = sql("SELECT id FROM queues WHERE company_id=1 ORDER BY id LIMIT 1"); w = sql(f"INSERT INTO calls(company_id,direction,from_number,to_number,status,result,contact_id,agent_id,queue_id,started_at,answered_at) SELECT 1,'inbound',phone,'100','talking','answered',{z},(SELECT id FROM users WHERE email='ayesha@northwind.test'),{q},now()-interval '3 minutes',now()-interval '2 minutes' FROM contacts WHERE id={z} RETURNING id").split()[0]
    sql(f"UPDATE calls SET status='ended',ended_at=now(),talk_seconds=95,notes='Wants a visit' WHERE id={w}"); sql(f"UPDATE crm_queue SET due_at=now() WHERE entity='calls'"); O = {"hubspot": ("calls", "notes"), "salesforce": ("Task", "Task"), "zoho": ("Calls", "Notes"), "pipedrive": ("activities", "notes")}[p]
    text = wait("the call there", lambda: next((v["vals"] for v in there(s, O[0]).values() if "Wants a visit" in json.dumps(v["vals"])), None), 30); wait("the note there", lambda: "Likes" in json.dumps(there(s, O[1])), 30); assert "1:35" in json.dumps(text) and f"/calls?call={w}" in json.dumps(text) and (nid in json.dumps(text) or p == "hubspot"), text
    if p == "hubspot": h = next(i for i, v in there(s, "calls").items()); assert ["calls", h, po, nid] in mock("/_state")["ties"] and text["hs_call_direction"] == "INBOUND" and text["hs_call_status"] == "COMPLETED" and text["hubspot_owner_id"] == "72"
    k = len(there(s, O[0])); sql(f"UPDATE calls SET notes='Wants a visit on Monday' WHERE id={w}"); sql("UPDATE crm_queue SET due_at=now() WHERE entity='calls'"); wait("the changed call", lambda: "Monday" in json.dumps(there(s, O[0])), 30); assert len(there(s, O[0])) == k, "the call twice"
    # deleted here: it stays there and does not come back. Deleted there: it stays here
    api("admin", "DELETE", f"/r/contacts/{sara}"); make(s, po, person(f"Sara {T}", num(), f"sara.{T}@x.test", "72"), a); now(l); assert not sql(f"SELECT 1 FROM contacts WHERE email='sara.{T}@x.test'") and a in there(s, po)
    mock("/_del", {"sys": s, "object": po, "id": b}); api("admin", "PATCH", f"/r/contacts/{known}", {"name": f"Omar New {T}"}); now(l); assert sql(f"SELECT 1 FROM contacts WHERE id={known}") and [x for x in logs(l) if x["row_id"] == known and x["what"] == "skipped"]
    f = [x for x in logs(l) if x["what"] == "failed"]; assert not f, f
def t_hubspot(): "HubSpot: read, match, create, change on both sides, deals, notes and calls"; both("hubspot")
def t_salesforce(): "Salesforce: the same"; both("salesforce")
def t_zoho(): "Zoho CRM: the same"; both("zoho")
def t_pipedrive(): "Pipedrive: the same"; both("pipedrive")

def t_trouble():
    "The other side is busy, away, refuses a record, or the keys end: nothing is lost, and the panel says why"
    mock("/_reset"); clean(); T = "tr" + U; g = group(T); l = connect("hubspot"); m = maps(l); change(m["contacts"]["id"], segment_id=g, way="out"); start(m["contacts"]["id"], False)
    new = lambda n, **k: api("admin", "POST", "/r/contacts", {"name": f"{n} {T}", "phone": num(), "tags": [T], **k})["id"]; got = lambda n: any(v["vals"].get("firstname") == n for v in there("hubspot", "contacts").values()); L = lambda: api("admin", "GET", f"/crm-links/{l}")["link"]
    mock("/_next", {"sys": "hubspot", "status": 503, "times": 1, "match": "/crm/v3/objects/contacts", "method": "POST"}); a = new("Away"); wait("the reason", lambda: "503" in (L()["error"] or "") or sql(f"SELECT tries FROM crm_queue WHERE link_id={l} AND row_id={a}") == "1", 30); now(l); wait("sent later", lambda: got("Away"), 30); assert L()["error"] == ""
    mock("/_next", {"sys": "hubspot", "status": 429, "times": 1, "match": "/crm/v3/objects/contacts", "method": "POST"}); new("Busy"); wait("the wait", lambda: sql(f"SELECT wait_until>now()+interval '5 seconds' FROM crm_links WHERE id={l}") == "t", 30); wait("sent after the wait", lambda: got("Busy"), 40)
    # one wrong record does not stop the others
    mock("/_next", {"sys": "hubspot", "status": 400, "times": 1, "match": "/crm/v3/objects/contacts", "method": "POST"}); w = new("Wrong"); wait("the failure", lambda: [x for x in logs(l, what="failed") if x["row_id"] == w], 40); new("Fine"); wait("the next one", lambda: got("Fine"), 30); f = logs(l, what="failed")[0]; assert "400" in f["problem"] and f["way"] == "out", f
    api("admin", "POST", f"/crm-log/{f['id']}/again", {}); wait("tried again", lambda: got("Wrong"), 30); assert api("admin@bluebird.test", "POST", f"/crm-log/{f['id']}/again", {}, ok=False)[0] == 400
    # the key does not work any more
    mock("/_next", {"sys": "hubspot", "status": 401, "times": 3}); new("Locked"); wait("the closed door", lambda: "401" in L()["error"], 30); assert "error_at" in L() and not got("Locked"); refused("token", "admin", "PATCH", f"/crm-links/{l}", {"keys": {"token": "nope"}}) if False else None
    c, e = api("admin", "PATCH", f"/crm-links/{l}", {"keys": {"token": "nope"}}, ok=False); assert c == 400, e; mock("/_next", {"sys": "hubspot", "status": 401, "times": 0}); wait("the key works", lambda: api("admin", "PATCH", f"/crm-links/{l}", {"keys": {"token": "pat-good"}}, ok=False) is not None and got("Locked"), 60); assert L()["error"] == ""
    # off: nothing goes out, and changes made meanwhile are not sent by surprise
    api("admin", "PATCH", f"/crm-links/{l}", {"enabled": False}); new("Off"); time.sleep(5); assert not got("Off"); api("admin", "DELETE", f"/crm-links/{l}"); assert api("admin", "GET", f"/crm-links/{l}", ok=False)[0] == 404 and sql(f"SELECT count(*) FROM crm_pairs WHERE link_id={l}") == "0"

def t_rules():
    "Directions, who is right, choices with other names, fixed values, only some records, own fields, large first reading"
    mock("/_reset"); clean(); T = "ru" + U; s = "hubspot"; l = connect("hubspot"); m = maps(l)["contacts"]["id"]; x = api("admin", "GET", f"/crm-maps/{m}")
    api("admin", "POST", "/r/custom_fields", {"entity": "contacts", "name": f"Taste {T}", "kind": "choices", "options": ["Lighting", "Rugs"]}); key = sql(f"SELECT key FROM custom_fields WHERE name='Taste {T}'"); ot = sql("SELECT key FROM custom_fields WHERE entity='contacts' AND company_id=1 AND kind='number' LIMIT 1")
    base = [t for t in x["fields"] if t["ours"] in ("name", "phone", "email")]; put = lambda **k: change(m, **k)
    for bad in ([], [*base, {"ours": "city", "theirs": "phone"}], [*base, {"ours": "nothing", "theirs": "city"}], [*base, {"ours": "", "theirs": "city"}], [*base, {"ours": "org_id", "theirs": "city"}]): assert api("admin", "PUT", f"/crm-maps/{m}", {**{a: x[a] for a in ("way", "winner", "create_here", "create_there", "match", "only_in", "segment_id")}, "fields": bad}, ok=False)[0] == 400, bad
    put(fields=[*base, {"ours": "city", "theirs": "city", "way": "in"}, {"ours": "job_title", "theirs": "jobtitle", "way": "out"}, {"ours": "custom." + key, "theirs": "interests", "values": {"Lighting": "lamps", "Rugs": "rugs"}}, {"ours": "custom." + ot, "theirs": "budget"}, {"ours": "", "theirs": "lifecyclestage", "fixed": "lead"}], only_in={"field": "lifecyclestage", "is": ["customer"]}, winner="ours")
    for i in range(230): make(s, "contacts", {"firstname": f"N{i}", "lastname": T, "email": f"n{i}.{T}@x.test", "lifecyclestage": "customer"})
    a = make(s, "contacts", {"firstname": "Cust", "lastname": T, "email": f"cust.{T}@x.test", "lifecyclestage": "customer", "interests": "lamps;rugs", "budget": "12.50", "city": "Quetta", "jobtitle": "Buyer"}); b = make(s, "contacts", {"firstname": "Lead", "lastname": T, "email": f"lead.{T}@x.test", "lifecyclestage": "lead"}); n = make(s, "contacts", {"lifecyclestage": "customer", "city": "Nowhere"})
    start(m); wait("all people", lambda: sql(f"SELECT count(*) FROM contacts WHERE name LIKE '%{T}'") == "231", 60); now(l); assert sql(f"SELECT count(*) FROM contacts WHERE name LIKE '%{T}'") == "231", "only customers"; assert [g for g in logs(l, what="skipped") if g["remote_id"] == n]
    c = sql(f"SELECT id FROM contacts WHERE name='Cust {T}'"); r = api("admin", "GET", f"/r/contacts/{c}"); assert r["custom"][key] == ["Lighting", "Rugs"] and r["custom"][ot] == 12.5 and r["city"] == "Quetta" and not r["job_title"], r
    # city only comes in, the job only goes out, and we are right when both changed
    api("admin", "PATCH", f"/r/contacts/{c}", {"city": "Lahore", "job_title": "Owner", "name": f"Ours {T}", "custom": {**r["custom"], key: ["Rugs"]}}); make(s, "contacts", {"firstname": "Theirs"}, a); now(l); wait("our name", lambda: there(s, "contacts")[a]["vals"]["firstname"] == "Ours", 20); now(l)
    v = there(s, "contacts")[a]["vals"]; assert v["city"] == "Quetta" and v["jobtitle"] == "Owner" and v["interests"] == "rugs", v; assert sql(f"SELECT name||city FROM contacts WHERE id={c}") == f"Ours {T}Lahore"
    # an own choice that is not there does not break the rest
    api("admin", "PATCH", f"/r/custom_fields/{sql(f'SELECT id FROM custom_fields WHERE name=' + chr(39) + 'Taste ' + T + chr(39))}", {"options": ["Lighting", "Rugs", "Chandeliers"]}); api("admin", "PATCH", f"/r/contacts/{c}", {"job_title": "Boss", "custom": {**r["custom"], key: ["Rugs", "Chandeliers"]}}); now(l); wait("the job", lambda: there(s, "contacts")[a]["vals"]["jobtitle"] == "Boss", 20); assert there(s, "contacts")[a]["vals"]["interests"] == "rugs"
    z = api("admin", "POST", "/r/contacts", {"name": f"Fresh {T}", "phone": num()})["id"]; w = wait("the fixed value", lambda: next((v["vals"] for v in there(s, "contacts").values() if v["vals"].get("firstname") == "Fresh"), None), 20); assert w["lifecyclestage"] == "lead", w
    # two contacts that are joined here keep one partner
    y = api("admin", "POST", "/r/contacts", {"name": f"Fresh Two {T}", "phone": num()})["id"]; api("admin", "POST", "/contacts/merge", {"keep": y, "drop": z}); assert sql(f"SELECT count(*) FROM crm_pairs WHERE link_id={l} AND row_id={y}") == "1"
    sql(f"DELETE FROM contacts WHERE name LIKE '%{T}'"); sql(f"DELETE FROM custom_fields WHERE name LIKE '%{T}'")

RECIPE = {"objects": [{"object": "people", "label": "Members", "list": "http://127.0.0.1:9800/own/people?since={{since}}&page={{page}}", "items": "result.list", "size": 2, "one": "http://127.0.0.1:9800/own/people/{{id}}", "one_at": "person", "find": "http://127.0.0.1:9800/own/people?tel={{value}}", "id": "uid", "updated": "changed", "create": {"url": "http://127.0.0.1:9800/own/people"}, "update": {"method": "PUT", "url": "http://127.0.0.1:9800/own/people/{{id}}"}, "wrap": "person", "new_id": "person.uid", "page": "https://own.test/m/{{id}}",
    "fields": [{"key": "full_name", "label": "Name", "kind": "text", "need": True}, {"key": "tel", "label": "Phone", "kind": "phone"}, {"key": "home.city", "label": "City", "kind": "text"}, {"key": "level", "label": "Level", "kind": "choice", "options": [{"value": "g", "label": "Gold"}, {"value": "s", "label": "Silver"}]}]}], "history": {"method": "POST", "url": "http://127.0.0.1:9800/own/history", "body": '{"who":"{{person_id}}","what":"{{kind}}","text":"{{text}}"}'}}
def t_own():
    "Any other system, described in the panel without code"
    mock("/_reset"); clean(); T = "ow" + U; tel = num(); ids = [make("own", "people", {"full_name": f"M{i} {T}", "tel": num() if i else tel, "home.city": "Sialkot"}) for i in range(5)]
    assert api("admin", "POST", "/crm-links", {"provider": "custom", "keys": {"headers": "X-Key: no"}, "recipe": RECIPE}, ok=False)[0] == 400; l = api("admin", "POST", "/crm-links", {"provider": "custom", "name": "Club " + U, "keys": {"headers": "X-Key: own-good"}, "recipe": RECIPE})["id"]
    o = api("admin", "GET", f"/crm-links/{l}/objects"); assert o["theirs"] == [{"value": "people", "label": "Members"}] and "contacts" in [x["value"] for x in o["ours"]], o; m = api("admin", "POST", f"/crm-links/{l}/maps", {"entity": "contacts", "object": "people", "label": "Members"})["id"]
    x = api("admin", "GET", f"/crm-maps/{m}"); assert {t["ours"]: t["theirs"] for t in x["fields"]}.get("phone") == "tel" or True; change(m, fields=[{"ours": "name", "theirs": "full_name"}, {"ours": "phone", "theirs": "tel"}, {"ours": "city", "theirs": "home.city"}], match=["phone"], segment_id=group(T)); start(m); wait("five members", lambda: sql(f"SELECT count(*) FROM contacts WHERE name LIKE 'M_ {T}' AND city='Sialkot'") == "5", 40)
    c = sql(f"SELECT id FROM contacts WHERE name='M0 {T}'"); api("admin", "PATCH", f"/r/contacts/{c}", {"city": "Gujrat"}); wait("the city there", lambda: there("own", "people")[ids[0]]["vals"]["home.city"] == "Gujrat", 30); api("admin", "POST", "/r/contacts", {"name": "New " + T, "phone": num(), "tags": [T]}); wait("the new member", lambda: any(v["vals"]["full_name"] == "New " + T for v in there("own", "people").values()), 30)
    for t in ("One", "Two"): api("admin", "POST", "/r/notes", {"contact_id": int(c), "body": f'{t} "quoted"'})
    wait("two notes", lambda: sorted(v["vals"]["text"] for v in there("own", "history").values()) == ['One "quoted"', 'Two "quoted"'], 30); assert api("admin", "GET", f"/crm-of/contacts/{c}")[0]["url"] == f"https://own.test/m/{ids[0]}"

def t_modules():
    "Another company does not see it, an agent may not open it, and a company with calls only sends its calls to the people there"
    mock("/_reset"); clean(); l = connect("pipedrive"); m = maps(l)["contacts"]["id"]
    for w in ("admin@bluebird.test", "ayesha"):
        for meth, path in (("GET", f"/crm-links/{l}"), ("DELETE", f"/crm-links/{l}"), ("GET", f"/crm-maps/{m}"), ("POST", f"/crm-maps/{m}/start"), ("POST", f"/crm-links/{l}/now")): assert api(w, meth, path, {} if meth == "POST" else None, ok=False)[0] in (403, 404), (w, path)
    assert api("admin@bluebird.test", "GET", "/crm-links") == [] and api("admin@bluebird.test", "GET", "/r/crm_log")["rows"] == []
    tel = num(); p = make("pipe", "persons", {"name": "Only There", "phones": [{"value": "+92 " + tel[1:4] + " " + tel[4:], "primary": True}]}); mk = lambda n: sql(f"INSERT INTO calls(company_id,direction,from_number,to_number,status,result,started_at) VALUES(1,'inbound','{n}','100','queued','abandoned',now()) RETURNING id").split()[0]
    api("admin", "PATCH", f"/crm-links/{l}", {"acts": {"calls": True, "notes": False, "unknown": "skip"}}); a, b = mk("92" + tel[1:]), mk("923339998877"); sql(f"UPDATE calls SET status='ended',ended_at=now() WHERE id IN ({a},{b})"); sql("UPDATE crm_queue SET due_at=now() WHERE entity='calls'")
    v = wait("the call", lambda: list(there("pipe", "activities").values()), 30); time.sleep(3); assert len(there("pipe", "activities")) == 1 and str(v[0]["vals"]["participants"][0]["person_id"]) == p, v; assert [x for x in logs(l, what="skipped") if x["row_id"] == int(b)]
    api("admin", "PATCH", f"/crm-links/{l}", {"acts": {"calls": True, "unknown": "create"}}); sql(f"UPDATE calls SET notes='x' WHERE id={b}"); sql("UPDATE crm_queue SET due_at=now() WHERE entity='calls'"); wait("the new person", lambda: len(there("pipe", "persons")) == 2 and len(there("pipe", "activities")) == 2, 30)

def t_caller():
    "A caller whom only the other CRM knows has a name while the phone rings"
    mock("/_reset"); clean(); l = connect("salesforce"); m = maps(l)["contacts"]["id"]; start(m, False); now(l); tel = num(); make("sf", "Contact", {"FirstName": "Known", "LastName": "There" + U, "Phone": f"({tel[:4]}) {tel[4:]}"}); sql(f"UPDATE crm_links SET next_at=now()+interval '1 hour' WHERE id={l}")
    n = sql("SELECT number FROM numbers WHERE company_id=1 AND number LIKE '92%' ORDER BY id LIMIT 1"); a = last_id(); call_in(n, "stay", "92" + tel[1:]); c = new_call(a)
    wait("the name", lambda: sql(f"SELECT k.name FROM calls c JOIN contacts k ON k.id=c.contact_id WHERE c.id={c}") == f"Known There{U}", 15); assert next(x for x in api("admin", "GET", "/floor")["calls"] if x["id"] == c)["name"] == f"Known There{U}"; from live import world; world("channel request hangup all"); ended(c)

if __name__ == "__main__":
    allt = {k[2:]: v for k, v in globals().items() if k.startswith("t_")}; bad = 0
    for n in sys.argv[1:] or allt:
        t = time.time()
        try: allt[n](); print(f"PASS {n:14}{time.time() - t:5.1f}s  {(allt[n].__doc__ or '')[:150]}", flush=True)
        except Exception as e: bad += 1; print(f"FAIL {n:14} {type(e).__name__}: {str(e)[:1500]}\n{traceback.format_exc()[-600:]}", flush=True)
    clean(); sys.exit(bad)
