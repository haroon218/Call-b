#!/usr/bin/env python3
"""Lists from a file and back, and a copy of everything that a company has. Needs mailmock :9600. Not side by side: a company takes in one file at a time. Usage: python3 tests/takeout.py [name ...]"""
import csv, http.server, io, json, os, re, sys, threading, time, traceback, uuid, zipfile
import openpyxl
from live import api, http_, sql, wait, tokens, ENV
from mail import SRV, got, clean
from points import Own
U = uuid.uuid4().hex[:6]
MEDIA = ENV.get("MEDIA_DIR") or os.path.join(os.path.dirname(ENV["SOUNDS_DIR"]), "media")
def refused(field, words, r): c, b = r; e = b["error"]; assert c in (400, 403, 404, 409) and (e.get("field") or "") == field and words in e["message"], (c, b)
def table(rows, sep=","): f = io.StringIO(); csv.writer(f, delimiter=sep).writerows(rows); return f.getvalue()
def done(who, x): return wait("the import", lambda: (r := api(who, "GET", f"/list-imports/{x['id']}")) and r["done_at"] and r, 90)
def bring(res, rows, map, who="admin", ok=True, **k):
    r = api(who, "POST", f"/lists/{res}/import", {"csv": rows if isinstance(rows, str) else table(rows), "file": f"{res}.csv", "map": map, **k}, ok=ok)
    return r if not ok or k.get("check") else done(who, r)
def out(res, q="", who="admin"): b = api(who, "GET", f"/lists/{res}/export{q}"); return list(csv.DictReader(io.StringIO(b.decode()))) if isinstance(b, bytes) else b
def counts(r): return r["added"], r["updated"], r["skipped"], r["also"]

def t_deals():
    """Old deals from another program: the contact and the company come along, the stage by name, the days stay."""
    rows = [["Deal", "Value", "Stage", "Client", "Mobile", "Firm", "Opened", "Closed", "Rep", "Size"],
        [f"Sofa {U}", "1,250.50", "proposal", f"Nida {U}", "0300 771 " + "2201", f"Oak & Co {U}", "2025-03-04 09:30", "", "ayesha@northwind.test", ""],
        [f"Desk {U}", "90", "Closed Won", f"Nida {U}", "+923007712201", f"oak & co {U}", "03.01.2025", "14.02.2025", "Ayesha Khan", ""],
        [f"Lamp {U}", "10", "lost", "", "", "", "1/2/2025", "2025-02-20", "", ""],
        [f"Chair {U}", "7", "Nowhere", "", "", "", "", "", "", ""], ["", "5", "New", "", "", "", "", "", "", ""], [f"Rug {U}", "x5", "New", "", "", "", "", "", "", ""], [f"Bed {U}", "5", "New", "", "", "", "soon", "", "", ""]]
    m = {"title": "Deal", "amount": "Value", "stage_id": "Stage", "contact.name": "Client", "contact.phone": "Mobile", "org_id": "Firm", "day.created_at": "Opened", "day.closed_at": "Closed", "owner_id": "Rep"}
    f = api("admin", "GET", "/lists/deals/import"); keys = [x["key"] for x in f["fields"]]; assert {"title", "stage_id", "pipeline_id", "contact.name", "contact.phone", "contact.email", "org_id", "day.created_at", "day.closed_at"} <= set(keys) and "contact_id" not in keys and "position" not in keys and f["match"][0] == "title", keys
    sql(f"INSERT INTO automations(company_id,name,event,entity,trigger,actions,enabled) VALUES(1,'quiet {U}','record.created','deals','{{}}','[]',true)")
    try:
        had = sql("SELECT count(*) FROM deals"), sql("SELECT count(*) FROM contacts"), sql("SELECT count(*) FROM organizations")
        c = bring("deals", rows, m, check=True); assert counts(c) == (3, 0, 4, 2) and c["seen"] == 7 and len(c["problems"]) == 4, c; assert had == (sql("SELECT count(*) FROM deals"), sql("SELECT count(*) FROM contacts"), sql("SELECT count(*) FROM organizations")), "a check changes nothing"
        t = {p["line"]: p["text"] for p in c["problems"]}; assert "“Nowhere”" in t[5] and "“Deal" not in t[6] and "Title" in t[6] and "number" in t[7] and "“soon”" in t[8], t
        mark = sql("SELECT coalesce(max(id),0) FROM record_feed"); r = bring("deals", rows, m); assert counts(r) == (3, 0, 4, 2) and r["rest"] and not r["error"] and r["person"] == "Sana Malik", r
        assert sql(f"SELECT count(*) FROM record_feed WHERE id>{mark} AND entity='deals' AND title LIKE '%{U}'") == "0", "a quiet import wakes nobody"
        q = lambda n: json.loads(sql(f"SELECT row_to_json(x) FROM (SELECT d.*,g.name AS stage,g.kind,k.name AS contact,k.phone_norm,o.name AS org,u.name AS owner,(d.created_at AT TIME ZONE 'Asia/Karachi')::text AS made,(d.closed_at AT TIME ZONE 'Asia/Karachi')::date::text AS shut,(SELECT count(*) FROM deal_moves m WHERE m.deal_id=d.id) AS moves,(SELECT max(at) FROM deal_moves m WHERE m.deal_id=d.id)=d.stage_since AS moved FROM deals d JOIN stages g ON g.id=d.stage_id LEFT JOIN contacts k ON k.id=d.contact_id LEFT JOIN organizations o ON o.id=d.org_id LEFT JOIN users u ON u.id=d.owner_id WHERE d.title='{n} {U}') x"))
        a, b, l = q("Sofa"), q("Desk"), q("Lamp"); assert (a["amount"], a["stage"], a["contact"], a["phone_norm"], a["org"], a["owner"], a["made"], a["closed_at"]) == (1250.5, "Proposal", f"Nida {U}", "923007712201", f"Oak & Co {U}", "Ayesha Khan", "2025-03-04 09:30:00", None), a
        assert (b["kind"], b["shut"], b["made"][:10], b["contact_id"], b["org_id"], b["moved"]) == ("won", "2025-02-14", "2025-01-03", a["contact_id"], a["org_id"], True) and l["kind"] == "lost" and l["made"][:10] == "2025-02-01", (b, l)
        rest = list(csv.reader(io.StringIO(api("admin", "GET", f"/list-imports/{r['id']}/rest").decode("utf-8-sig")))); assert rest[0] == rows[0] + ["Why it stayed out"] and len(rest) == 5 and rest[1][0] == f"Chair {U}" and "Nowhere" in rest[1][-1], rest
        # The same file again changes what is there, or leaves it.
        rows[1][1] = "2000"; c = bring("deals", rows[:4], m, match="title", check=True); assert counts(c) == (0, 3, 0, 0), c
        r2 = bring("deals", rows[:4], m, match="title", same="leave"); assert (r2["added"], r2["updated"], r2["skipped"]) == (0, 0, 3) and q("Sofa")["amount"] == 1250.5
        r2 = bring("deals", rows[:4], m, match="title"); assert counts(r2) == (0, 3, 0, 0) and q("Sofa")["amount"] == 2000 and q("Desk")["shut"] == "2025-02-14", r2
        r3 = bring("deals", [["Deal", "Stage", "Owner"], [f"Odd {U}", "Nowhere", "Nobody Here"]], {"title": "Deal", "stage_id": "Stage", "owner_id": "Owner"}, loose=True); assert counts(r3) == (1, 0, 0, 0) and q("Odd")["stage"] == "New", r3
        r4 = bring("deals", [["Deal", "Stage", "Pipe"], [f"Trade {U}", "Contract", "Trade customers"], [f"Trade2 {U}", "", "trade customers"]], {"title": "Deal", "stage_id": "Stage", "pipeline_id": "Pipe"}, fixed={"owner_id": "Ayesha Khan", "currency": "EUR"}); assert r4["added"] == 2 and (q("Trade")["stage"], q("Trade2")["stage"], q("Trade")["owner"], q("Trade2")["currency"]) == ("Contract", "First meeting", "Ayesha Khan", "EUR"), r4
        # And back: new rows and what came along go to the recycle bin.
        u = api("admin", "POST", f"/list-imports/{r['id']}/undo", {}); u = wait("undone", lambda: (x := api("admin", "GET", f"/list-imports/{r['id']}")) and x["undone"] and x); assert u["undone"] == 5 and u["undone_by"] == "Sana Malik", u
        assert sql(f"SELECT count(*) FROM deals WHERE title LIKE '% {U}'") == "3" and sql(f"SELECT count(*) FROM contacts WHERE name='Nida {U}'") == "0" and sql(f"SELECT count(*) FROM organizations WHERE name LIKE '%{U}'") == "0"; assert sql(f"SELECT count(*) FROM bin WHERE title LIKE '%{U}%'") == "5", sql(f"SELECT res,title FROM bin WHERE title LIKE '%{U}%'")
        refused("", "already", api("admin", "POST", f"/list-imports/{r['id']}/undo", {}, ok=False)); refused("", "no new rows", api("admin", "POST", f"/list-imports/{r2['id']}/undo", {}, ok=False))
        # Loud: as if somebody had typed it.
        mark = sql("SELECT coalesce(max(id),0) FROM record_feed"); bring("deals", [["Deal"], [f"Loud {U}"]], {"title": "Deal"}, loud=True); wait("the automation hears it", lambda: sql(f"SELECT count(*) FROM automation_runs r JOIN automations a ON a.id=r.automation_id WHERE a.name='quiet {U}'") == "1")
    finally: sql(f"DELETE FROM automations WHERE name='quiet {U}'; DELETE FROM deals WHERE title LIKE '%{U}'")

def t_tickets():
    """Tickets of years ago stay quiet: nobody is told, nothing is late, open ones start to count today."""
    kind = "Delivery"; rows = [["Subject", "State", "From", "Opened", "Solved", "Kind", "Agent", "Text", "Labels"], [f"Old {U}", "resolved", f"tk-{U}@mail.test", "2024-05-01 10:00", "2024-05-02 11:00", kind, "bilal@northwind.test", "It broke", "sofa|leg"], [f"Open {U}", "open", f"tk-{U}@mail.test", "2024-06-01", "", "", "bilal@northwind.test", "", ""]]
    m = {"subject": "Subject", "status": "State", "contact.email": "From", "day.created_at": "Opened", "day.resolved_at": "Solved", "kind_id": "Kind", "assignee_id": "Agent", "body": "Text", "tags": "Labels"}
    sql("DELETE FROM emails WHERE to_email='bilal@northwind.test'"); t = sql("SELECT now()"); r = bring("tickets", rows, m); assert counts(r) == (2, 0, 0, 1), r
    time.sleep(3); q = lambda n: json.loads(sql(f"SELECT row_to_json(x) FROM (SELECT t.*,(t.created_at AT TIME ZONE 'Asia/Karachi')::text AS made,(t.resolved_at AT TIME ZONE 'Asia/Karachi')::text AS solved FROM tickets t WHERE subject='{n} {U}') x"))
    a, b = q("Old"), q("Open"); assert (a["status"], a["made"], a["solved"], a["tags"], a["body"]) == ("resolved", "2024-05-01 10:00:00", "2024-05-02 11:00:00", ["sofa", "leg"], "It broke") and a["contact_id"] == b["contact_id"] and a["ready"], a
    assert b["status"] == "open" and b["made"] == "2024-06-01 00:00:00" and b["late"] == [] and not b["first_need"] and (b["solve_due"] is None or b["solve_due"] > t[:10]), b
    assert sql(f"SELECT count(*) FROM emails WHERE created_at>'{t}' AND subject LIKE '%{U}%'") == "0", "nobody is told"; assert sql(f"SELECT count(*) FROM notes WHERE body LIKE '%{U}%'") == "0"
    api("admin", "PATCH", f"/r/tickets/{b['id']}", {"priority": "high"}); time.sleep(1.5); assert q("Open")["late"] == [], q("Open")
    sql(f"DELETE FROM tickets WHERE subject LIKE '%{U}'")

def t_lists():
    """Companies, products, tasks, the phone book, extensions and saved replies."""
    r = bring("organizations", [["Name", "Site", "Size", "Tags"], [f"Alpha {U}", "alpha.test", "11-50", "a, b"], [f"Beta {U}", "", "many", ""]], {"name": "Name", "website": "Site", "size": "Size", "tags": "Tags"}); assert counts(r) == (1, 0, 1, 0) and "listed options" in r["problems"][0]["text"], r
    r = bring("organizations", [["Name", "Site"], [f"alpha {U}", "new.test"]], {"name": "Name", "website": "Site"}, match="name"); assert counts(r) == (0, 1, 0, 0) and sql(f"SELECT website FROM organizations WHERE lower(name)='alpha {U}'") == "new.test"
    r = bring("products", table([["Name", "Code", "Price"], [f"Oak {U}", f"SKU-{U}", "12,000.5"], [f"Oak two {U}", f"SKU-{U}", "5"]], ";"), {"name": "Name", "sku": "Code", "price": "Price"}, match="sku"); assert counts(r) == (1, 1, 0, 0) and sql(f"SELECT name||price::float8 FROM products WHERE sku='SKU-{U}'") == f"Oak two {U}5", r
    r = bring("tasks", [["What", "When", "Who", "For"], [f"Call {U}", "2027-02-03 14:30", "hamza@northwind.test", ""], [f"Mail {U}", "2027-02-04", "", ""]], {"title": "What", "due_at": "When", "assignee_id": "Who", "contact.name": "For"}); assert r["added"] == 2 and sql(f"SELECT string_agg((due_at AT TIME ZONE 'Asia/Karachi')::text,',' ORDER BY id) FROM tasks WHERE title LIKE '%{U}'") == "2027-02-03 14:30:00,2027-02-04 00:00:00", r
    n = str(uuid.uuid4().int)[:7]; r = bring("phonebook", [["Name", "Number"], [f"Taxi {U}", f"+92 300 {n}"]], {"name": "Name", "phone": "Number"}); r = bring("phonebook", [["Name", "Number"], [f"Cab {U}", f"0300{n}"]], {"name": "Name", "phone": "Number"}, match="phone"); assert counts(r) == (0, 1, 0, 0), r
    r = bring("extensions", [["No", "Name", "Kind"], ["7741", f"Door {U}", "sip"], ["7742", f"Gate {U}", "SIP"], ["12345678", "x", "sip"]], {"number": "No", "name": "Name", "kind": "Kind"}); assert counts(r) == (2, 0, 1, 0), r; assert sql("SELECT count(*) FROM ps_endpoints e JOIN extensions x ON x.endpoint_id=e.id WHERE x.company_id=1 AND x.number IN ('7741','7742')") == "2", "the phones work"
    r2 = bring("extensions", [["No", "Name"], ["7741", f"Door B {U}"]], {"number": "No", "name": "Name"}, check=True, match="number"); assert r2["updated"] == 1; api("admin", "POST", f"/list-imports/{r['id']}/undo", {}); wait("gone", lambda: sql("SELECT count(*) FROM extensions WHERE company_id=1 AND number IN ('7741','7742')") == "0")
    r = bring("saved_replies", [["T", "S", "B"], [f"Hi {U}", f"hi{U}", "Hello,\nhow are you?"]], {"title": "T", "shortcut": "S", "body": "B"}); assert r["added"] == 1 and "\n" in sql(f"SELECT body FROM saved_replies WHERE shortcut='hi{U}'"), r
    sql(f"DELETE FROM tasks WHERE title LIKE '%{U}'; DELETE FROM products WHERE sku='SKU-{U}'; DELETE FROM phonebook WHERE name LIKE '%{U}'; DELETE FROM saved_replies WHERE shortcut='hi{U}'; DELETE FROM organizations WHERE name LIKE '%{U}'")

def t_people():
    """Colleagues come from a file only when they can get their link, and never more than the plan allows."""
    with Own("crm") as c:
        assert "mail server" in c.do("GET", "/lists/users/import")["stop"]; refused("", "mail server", bring("users", [["N"], ["x"]], {"name": "N"}, who=c.me, ok=False))
        c.do("POST", "/r/mail_accounts", {"name": "Ours", "from_email": f"team@{c.me.split('@')[1]}", "main": True, **SRV}); role = sql(f"SELECT name FROM roles WHERE company_id={c.id} AND name='Agent'"); assert role
        rows = [["Name", "Mail"]] + [[f"P{i} {U}", f"p{i}-{U}@people.test"] for i in range(6)]
        refused("map", "Role", bring("users", rows, {"name": "Name", "email": "Mail"}, who=c.me, ok=False)); r = bring("users", rows, {"name": "Name", "email": "Mail"}, who=c.me, fixed={"role_id": "Agent"}); assert (r["added"], r["skipped"]) == (4, 2) and "allows 5" in r["problems"][0]["text"] and r["problems"][0]["count"] == 2, r
        m = got(f"p0-{U}@people.test"); assert "password" in m["html"].lower(), m; refused("", "People stay", api(c.me, "POST", f"/list-imports/{r['id']}/undo", {}, ok=False))
        assert "password" not in json.dumps(r).lower().replace("choose their password", "")

def t_own():
    """An own kind of record, with own fields and a link."""
    with Own("crm") as c:
        t = c.do("POST", "/record-types", {"name": f"Cars {U}", "one": "car", "title_label": "Plate", "steps": [{"key": "new", "name": "New"}, {"key": "ok", "name": "Ready"}], "use_contact": True}); k = t["key"]
        c.do("POST", "/r/custom_fields", {"entity": k, "name": "Brand", "kind": "text"}); r = bring(k, [["Plate", "Owner", "Brand", "Step"], ["AA-1", "Rabia", "Honda", "ready"], ["AA-2", "Rabia", "Kia", ""]], {"title": "Plate", "contact.name": "Owner", "custom.brand": "Brand", "step": "Step"}, who=c.me)
        assert counts(r) == (2, 0, 0, 1), r; v = out(k, "?q=AA-1", c.me); assert len(v) == 1 and v[0]["Plate"] == "AA-1" and v[0]["Brand"] == "Honda" and v[0]["Step"] == "Ready" and v[0]["Contact"] == "Rabia", v
        r = bring(k, [["Plate", "Brand"], ["zz", "honda"]], {"title": "Plate", "custom.brand": "Brand"}, who=c.me, match="custom.brand"); assert r["updated"] == 1 and out(k, "?q=zz", c.me)[0]["Brand"] == "honda", r

def t_sheet():
    """Excel files: words, numbers, days, phone numbers, several pages, and files that are none."""
    import datetime
    w = openpyxl.Workbook(); s = w.active; s.title = "Deals"; s.append(["Deal", "Value", "Opened", "Phone", "Yes"]); s.append([f"Käse, “x” {U}", 1200.5, datetime.date(2025, 3, 4), 923001234567, True]); s.append([None] * 5); s.append(["b", .1 + .2, datetime.datetime(2025, 3, 4, 9, 30), "0300 1", False]); s.append(["=1+1", 5, None, None, None])
    w.create_sheet("Second").append(["A"]); f = io.BytesIO(); w.save(f); sheet = lambda b, q="", ok=True: api("admin", "POST", "/sheet" + q, b, ok=ok)
    r = sheet(f.getvalue()); l = list(csv.reader(io.StringIO(r["csv"]))); assert r["sheets"] == ["Deals", "Second"] and l[:3] == [["Deal", "Value", "Opened", "Phone", "Yes"], [f"Käse, “x” {U}", "1200.5", "2025-03-04", "923001234567", "yes"], ["b", "0.3", "2025-03-04 09:30", "0300 1", "no"]], l
    assert sheet(f.getvalue(), "?sheet=1")["csv"].strip() == "A"; refused("file", "Excel file", sheet(b"hello", ok=False)); z = io.BytesIO(); zipfile.ZipFile(z, "w").close(); refused("file", "Excel file", sheet(z.getvalue(), ok=False))
    z = io.BytesIO(); q = zipfile.ZipFile(z, "w", zipfile.ZIP_DEFLATED)
    for n in zipfile.ZipFile(f).namelist(): q.writestr(n, zipfile.ZipFile(f).read(n) if n != "xl/worksheets/sheet1.xml" else b'<worksheet><sheetData><row><c t="inlineStr"><is><t>' + b"A" * (210 << 20) + b"</t></is></c></row></sheetData></worksheet>")
    q.close(); assert len(z.getvalue()) < 1 << 20; refused("file", "too large", sheet(z.getvalue(), ok=False))
    b = api("admin", "GET", "/lists/deals/export?as=xlsx"); s = openpyxl.load_workbook(io.BytesIO(b)).active; rows = [list(x) for x in s.iter_rows(values_only=True)]; h = next(i for i, x in enumerate(rows) if x and "Title" in x); assert len(rows) - h - 1 == int(sql("SELECT count(*) FROM deals WHERE company_id=1")) and isinstance(rows[h + 1][rows[h].index("Amount")], (int, float)), rows[h:h + 2]
    back = sheet(b); assert "Title" in back["csv"], "our own file can come back"

def t_out():
    """Out: with the filters of the page, only what somebody may see, and no formulas that run in Excel."""
    n = api("admin", "POST", "/r/organizations", {"name": f"=HYPERLINK({U})", "city": f"Town{U}"})["id"]; api("admin", "POST", "/r/organizations", {"name": f"Other {U}"})
    l = out("organizations", f"?q=Town{U}"); assert len(l) == 1 and l[0]["Name"].startswith("'="), l; assert len(out("organizations")) == int(sql("SELECT count(*) FROM organizations WHERE company_id=1"))
    real = {v for c, v in secrets_() if c != "media_files.token"}; assert len(real) > 50, len(real)
    for k in ("deals", "tickets", "tasks", "products", "extensions", "phonebook", "users", "quotes", "orders", "campaigns", "callbacks", "dnc", "queues", "numbers"):
        x = out(k); assert not [h for h in (x[0] if x else {}) if re.search("password|secret|token|hash", h, re.I) and h != "Must change password"], (k, x[0].keys())
        cells = {v for r in x for v in r.values() if v}; assert not [v for v in real if any(v in c for c in cells)], k + " holds a real secret"
    c, _ = api("ayesha", "GET", "/lists/deals/export", ok=False); assert c == 403; c, _ = api("ayesha", "GET", "/lists/users/export", ok=False); assert c == 403; c, _ = api("admin", "GET", "/lists/companies/export", ok=False); assert c in (403, 404); c, _ = api("admin", "GET", "/lists/nothing/export", ok=False); assert c == 404
    sql(f"DELETE FROM organizations WHERE id={n} OR name='Other {U}'"); assert sql("SELECT count(*) FROM audit_logs WHERE action='exported' AND entity='organizations' AND created_at>now()-interval '1 minute'") != "0"

def t_rights():
    """Who may change a list may fill it. Everybody sees only the runs of lists that are theirs."""
    assert api("ayesha", "GET", "/lists/deals/import")["res"] == "deals"; c, _ = api("ayesha", "GET", "/lists/users/import", ok=False); assert c == 403; c, _ = api("ayesha", "POST", "/lists/products/import", {"csv": "a\nb\n", "map": {}}, ok=False); assert c in (400, 403)
    r = bring("extensions", [["No", "Name"], ["7750", f"Hall {U}"]], {"number": "No", "name": "Name"}); assert not any(x["id"] == r["id"] for x in api("ayesha", "GET", "/list-imports")["rows"]); c, _ = api("ayesha", "GET", f"/list-imports/{r['id']}", ok=False); assert c == 404; c, _ = api("ayesha", "POST", f"/list-imports/{r['id']}/undo", {}, ok=False); assert c == 404
    x = json.loads(http_("POST", "/api/auth/login", {"email": "admin@bluebird.test", "password": ENV["SEED_PASSWORD"]})[1])["access"]; c, _ = http_("GET", f"/api/list-imports/{r['id']}", headers={"Authorization": "Bearer " + x}); assert c == 404
    api("admin", "POST", f"/list-imports/{r['id']}/undo", {}); refused("map", "no field", bring("deals", [["a"], ["b"]], {"title": "a", "company_id": "a"}, ok=False)); refused("csv", "no lines", bring("deals", [["a"], [""]], {"title": "a"}, ok=False)); refused("match", "in the file", bring("deals", [["a"], ["b"]], {"title": "a"}, match="custom.x", ok=False)); refused("map", "Title", bring("deals", [["a"], ["b"]], {}, ok=False))
    # An agent who sees only their own customers does not take over the one of a colleague.
    role = int(sql("SELECT role_id FROM users WHERE email='ayesha@northwind.test'")); was = sql(f"SELECT sees FROM roles WHERE id={role}"); k = api("admin", "POST", "/r/contacts", {"name": f"Bilals {U}", "phone": "+9230099" + str(uuid.uuid4().int)[:5], "owner_id": int(sql("SELECT id FROM users WHERE email='bilal@northwind.test'"))})
    try:
        api("admin", "PATCH", f"/r/roles/{role}", {"sees": {"contacts": "own", "deals": "own"}}); time.sleep(5.5); r = bring("deals", [["T", "P"], [f"Mine {U}", k["phone"]]], {"title": "T", "contact.phone": "P"}, who="ayesha"); assert r["skipped"] == 1 and "Bilal" in r["problems"][0]["text"], r
    finally: sql(f"UPDATE roles SET sees='{was}' WHERE id={role}; DELETE FROM contacts WHERE id={k['id']}")

def t_large():
    """Five thousand lines: it goes on in the background, one file at a time, and comes back whole."""
    rows = [["N", "C"]] + [[f"Big {U} {i}", "Lahore"] for i in range(5000)]; t = time.time(); r = api("admin", "POST", "/lists/organizations/import", {"csv": table(rows), "map": {"name": "N", "city": "C"}})
    if not r["done_at"]: refused("", "right now", bring("organizations", [["N"], ["x"]], {"name": "N"}, ok=False)); assert r["lines"] == 5000
    r = done("admin", r); assert r["added"] == 5000, r; print("      5,000 lines in %.0f s" % (time.time() - t)); u = api("admin", "POST", f"/list-imports/{r['id']}/undo", {}); wait("back", lambda: sql(f"SELECT undone FROM list_imports WHERE id={r['id']}") == "5000", 90); assert sql(f"SELECT count(*) FROM organizations WHERE name LIKE 'Big {U}%'") == "0"; sql(f"DELETE FROM bin WHERE title LIKE 'Big {U}%'")
    n = sql("INSERT INTO list_imports(company_id,res,beat) VALUES(1,'deals',now()-interval '1 hour') RETURNING id").split("\n")[0]; wait("a cut run ends", lambda: "restarted" in api("admin", "GET", f"/list-imports/{n}")["error"], 70); sql(f"DELETE FROM list_imports WHERE id={n}")

# ── the copy of everything ──
PW = ENV["SEED_PASSWORD"]
def copies(who="admin"): return api(who, "GET", "/company-copies")
def ready(n, who="admin", secs=120): return wait("the copy", lambda: (r := next(x for x in copies(who)["rows"] if x["id"] == n)) and r["status"] not in ("wait", "work") and r, secs)
def take(n, who="admin", pw=PW): p = api(who, "POST", f"/company-copies/{n}/open", {"password": pw})["path"]; c, b = http_("GET", p); assert c == 200 and b[:2] == b"PK", (c, b[:80]); return p, zipfile.ZipFile(io.BytesIO(b))
def secrets_():
    """Every value in the database that opens something."""
    out = set(); cols = sql(r"SELECT string_agg(c.table_name||'.'||c.column_name,' ') FROM information_schema.columns c JOIN information_schema.tables t USING(table_schema,table_name) WHERE table_schema='public' AND table_type='BASE TABLE' AND data_type IN ('text','bytea','character varying') AND column_name ~ '(_enc|_hash|_token|token|secret|password|totp_secret|calendar_key|hook|nonce|private)$'").split()
    for c in cols:
        t, k = c.split("."); l = sql(f"SELECT DISTINCT {k}::text FROM {t} WHERE length({k}::text)>=16 LIMIT 3000"); out |= {(c, v) for v in l.split("\n") if len(v) >= 16}
    return out

def t_copy():
    """Everything is in it, with names, files and recordings. No secret, and nobody else's row."""
    clean(); api("admin", "POST", "/r/mail_accounts", {"name": "Ours", "from_email": "team@northwind.test", "main": True, **SRV}); refused("password", "not right", api("admin", "POST", "/company-copies", {"files": True, "password": "wrong"}, ok=False))
    mails = int(sql("SELECT count(*) FROM emails WHERE company_id=1")); n = api("admin", "POST", "/company-copies", {"files": True, "recordings": True, "password": PW})["id"]; r = ready(n); assert r["status"] == "ready" and r["bytes"] > 10000 and r["until"], r
    refused("password", "not right", api("admin", "POST", f"/company-copies/{n}/open", {"password": "wrong"}, ok=False)); p, z = take(n); names = z.namelist(); assert z.testzip() is None; page = z.read("Read me first.html").decode(); assert "Northwind" in page and "lists/Contacts.csv" in page
    l = lambda k: list(csv.DictReader(io.StringIO(z.read(f"lists/{k}.csv").decode("utf-8-sig")))); assert len(l("Contacts")) == int(sql("SELECT count(*) FROM contacts WHERE company_id=1")) and len(l("Deals")) == int(sql("SELECT count(*) FROM deals WHERE company_id=1")) and "Ayesha Khan" in {x["Owner"] for x in l("Deals")}; assert len(l("Calls")) == int(sql("SELECT count(*) FROM calls WHERE company_id=1")) and len(l("Messages")) == int(sql("SELECT count(*) FROM messages WHERE company_id=1"))
    have = sql("SELECT string_agg(DISTINCT table_name,' ') FROM information_schema.columns JOIN information_schema.tables USING(table_schema,table_name) WHERE table_schema='public' AND column_name='company_id' AND table_type='BASE TABLE'").split(); missing = []
    for t in have:
        n_ = int(sql(f"SELECT count(*) FROM {t} WHERE company_id=1")); f = f"data/{t}.jsonl"; got_ = z.read(f).count(b"\n") if f in names else 0
        if n_ and not got_ and (t != "emails" or mails): missing.append(t)  # the note that the copy is ready is an email, too
    print("      not in the copy:", " ".join(sorted(missing))); assert set(missing) <= set("api_keys api_replies app_devices automation_seen bin blog_imports busy_times chat_drafts company_copies copy_setup crm_queue data_swept erased_later erasures flow_tests kb_chunks landing_days lead_waiting list_imports net_logins net_states order_codes portal_keys portal_sessions prov_notes push_people record_feed seo_bots seo_facts site_box_people talk_members talk_messages talk_rooms web_invites web_people webhook_deliveries".split()), missing
    text = b"".join(z.read(x) for x in names if x.startswith(("data/", "lists/"))).decode(); files = {json.loads(x)["file_in_copy"] for x in text.split("\n") if '"file_in_copy"' in x}; assert files <= set(names), (files - set(names)); assert [x for x in names if x.startswith("files/")] and '"company_id"' not in text
    leak = [c for c, v in secrets_() if v in text]; ok = {"media_files.token"}; assert not set(leak) - ok, sorted(set(leak) - ok)
    assert '"cost_base"' not in text and '"has_cost"' not in text and '"cost_deck_id"' not in text
    for t, k in (("contacts", "name"), ("deals", "title"), ("tickets", "subject"), ("users", "email")):
        theirs = set(sql(f"SELECT {k} FROM {t} WHERE company_id<>1 AND length({k})>9 AND {k} NOT IN (SELECT {k} FROM {t} WHERE company_id=1)").split("\n")); rows = {json.loads(x).get(k) for x in z.read(f"data/{t}.jsonl").decode().split("\n") if x} if f"data/{t}.jsonl" in names else set(); assert not (theirs - {""}) & rows, t
    assert sql(f"SELECT count(*) FROM audit_logs WHERE action LIKE '%copy of all data%' AND entity_id='{n}'") == "2"; x = next(x for x in copies()["rows"] if x["id"] == n); assert x["got_by"] == "Sana Malik" and x["counts"]["recordings"] == len([y for y in names if y.startswith("recordings/")]), x
    f = sql(f"SELECT file FROM company_copies WHERE id={n}"); assert os.path.exists(f"{MEDIA}/{f}"); api("admin", "DELETE", f"/company-copies/{n}"); c, _ = http_("GET", p); assert c == 404; assert not os.path.exists(f"{MEDIA}/{f}"), "nothing stays on the disk"

def t_guard():
    """Only people with the right, never the platform, one at a time, the others hear of it, and the link ends."""
    for w in ("ayesha", "bilal"): c, _ = api(w, "GET", "/company-copies", ok=False); assert c == 403
    with Own("crm") as c:
        s = json.loads(http_("POST", "/api/auth/login", {"email": "super@switchyard.test", "password": PW})[1])["access"]; h = {"Authorization": "Bearer " + s, "X-Company": str(c.id)}
        for m, p in (("GET", "/api/company-copies"), ("POST", "/api/company-copies")): k, b = http_(m, p, {} if m == "POST" else None, h); assert k == 403, (k, b)
        import points
        two = c.do("POST", "/r/users", {"name": "Second Chief", "email": f"two-{U}@copy.test", "password": points.PW, "role_id": int(sql(f"SELECT id FROM roles WHERE company_id={c.id} AND 'company.copy'=ANY(permissions) LIMIT 1"))}); c.do("POST", "/r/mail_accounts", {"name": "Ours", "from_email": f"team@{c.me.split('@')[1]}", "main": True, **SRV})
        n = c.do("POST", "/company-copies", {"files": False, "password": points.PW})["id"]; k, b = c.do("POST", "/company-copies", {"files": False, "password": points.PW}, ok=False); assert k in (200, 409); r = ready(n, c.me); assert r["status"] == "ready", r; m = got(f"two-{U}@copy.test", "taking a copy"); assert m
        p, z = take(n, c.me, points.PW); assert not [x for x in z.namelist() if x.startswith(("files/", "recordings/"))]; sql(f"UPDATE company_copies SET open_until=now() WHERE id={n}"); k, _ = http_("GET", p); assert k == 404; k, _ = http_("GET", "/api/company-copy/" + "x" * 40); assert k == 404
        sql(f"UPDATE company_copies SET until=now()-interval '1 second' WHERE company_id={c.id}"); wait("it ends", lambda: ready(n, c.me)["status"] == "over", 30)
        # Every week or month, and only the newest stay.
        k, b = c.do("PUT", "/company-copies/setup", {"every": "week", "keep": 9, "password": points.PW}, ok=False); assert b["error"]["field"] == "keep"; c.do("PUT", "/company-copies/setup", {"every": "week", "keep": 1, "files": True, "recordings": True, "password": points.PW}); assert sql(f"SELECT extract(dow FROM next_at AT TIME ZONE 'Asia/Karachi')||' '||extract(hour FROM next_at AT TIME ZONE 'Asia/Karachi') FROM copy_setup WHERE company_id={c.id}") == "0 3" and sql(f"SELECT next_at>now() AND next_at<now()+interval '8 days' FROM copy_setup WHERE company_id={c.id}") == "t"
        ids = []
        for i in range(2): sql(f"UPDATE copy_setup SET next_at=now() WHERE company_id={c.id}"); x = wait("a regular copy", lambda: [y for y in copies(c.me)["rows"] if y["planned"] and y["id"] not in ids and y["status"] == "ready"], 60)[0]; ids.append(x["id"]); assert not x["until"]
        wait("the old one goes", lambda: next(y for y in copies(c.me)["rows"] if y["id"] == ids[0])["status"] == "over", 45); assert next(y for y in copies(c.me)["rows"] if y["id"] == ids[1])["status"] == "ready"
        c.do("PUT", "/company-copies/setup", {"every": "month", "keep": 1, "files": False, "password": points.PW}); assert sql(f"SELECT extract(day FROM next_at AT TIME ZONE 'Asia/Karachi') FROM copy_setup WHERE company_id={c.id}") == "1"
        # What a stopped server left behind is done again.
        n = sql(f"INSERT INTO company_copies(company_id,files,status,beat,tries) VALUES({c.id},false,'work',now()-interval '1 hour',1) RETURNING id").split("\n")[0]; assert ready(int(n), c.me)["status"] == "ready"

ALL = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0
    for k in sys.argv[1:] or ALL:
        try: ALL[k](); print("ok  ", k, flush=True)
        except Exception: bad += 1; print("FAIL", k); traceback.print_exc(); sys.stdout.flush()
    sys.exit(bad > 0)
