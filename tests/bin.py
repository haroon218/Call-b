"""The recycle bin: every kind of thing is deleted and brought back, and the whole database is compared; rights, undo, days, erasing a person, files, links, clashes.
Usage: python3 tests/bin.py [case ...]"""
import json, re, sys, time, traceback
sys.path.insert(0, __file__.rsplit("/", 1)[0])
from live import api, sql, wait, http_, tokens
import mail
from points import Own
import live
SRC = open(__file__.rsplit("/", 2)[0] + "/internal/api/bin.go").read()
KINDS = re.findall(r'"([a-z_]+)"', SRC.split("var binKinds = []string{")[1].split("}")[0])
SKIP = "('audit_logs','notices','bin','bin_rows','feed_changes','crm_notes','crm_log','schema_migrations','user_devices','automation_seen','webhook_deliveries','refresh_tokens','sessions','alerts','health_events','cdr','cel','queue_log')"
def cols():
    out = {}
    for l in sql(f"SELECT c.relname||'|'||string_agg(a.attname,',' ORDER BY a.attnum) FROM pg_class c JOIN pg_attribute a ON a.attrelid=c.oid WHERE c.relkind='r' AND c.relnamespace='public'::regnamespace AND a.attnum>0 AND NOT a.attisdropped AND c.relname NOT IN {SKIP} GROUP BY 1".replace("GROUP BY 1", "GROUP BY c.relname")).splitlines():
        t, c = l.split("|"); out[t] = [x for x in c.split(",") if x not in ("updated_at", "last_seen_at", "words", "last_run_at", "checked_at", "seen_at", "next_at", "tried_at", "last_seen", "last_login_at", "dirty", "run_at", "value_at", "level_at", "late", "told", "look_at", "worked", "clock_at")]
    return out
C = {}
def shot():
    if not C: C.update(cols())
    q = " UNION ALL ".join(f"SELECT '{t}|'||count(*)||'|'||coalesce(sum(('x'||substr(md5(row({','.join('x.'+chr(34)+c+chr(34) for c in k)})::text),1,15))::bit(60)::bigint::numeric),0) FROM {chr(34)}{t}{chr(34)} x" for t, k in C.items())
    return dict(l.split("|", 1) for l in sql(q).splitlines())
def diff(a, b): return {t: (a[t], b[t]) for t in a if a[t] != b[t]}
def res_table(): return dict(re.findall(r'Resource\{Name: "([a-z_]+)"[^\n]*?Table: "([a-z_]+)"', "".join(open(f).read() for f in __import__("glob").glob(__file__.rsplit("/", 2)[0] + "/internal/api/*.go"))))
def back(who, ids, ok=True): return api(who, "POST", "/bin/restore", {"ids": ids}, ok)

def t_all():
    """Each kind, three rows: gone, and back, the database as it was."""
    tab = res_table(); own = sql("SELECT key FROM record_types WHERE company_id=1 LIMIT 1") if sql("SELECT to_regclass('record_types') IS NOT NULL") == "t" else ""
    n = lambda res, **d: api("admin", "POST", "/r/" + res, d)["id"]
    if not sql("SELECT id FROM flow_values WHERE company_id=1 LIMIT 1"):
        g = {"nodes": [{"id": "s", "type": "start", "x": 0, "y": 0, "data": {}}, {"id": "h", "type": "hangup", "x": 0, "y": 90, "data": {}}], "edges": [{"from": "s", "port": "next", "to": "h"}]}
        for i in range(2):
            n("flow_values", name=f"bin_{i}", value="x"); n("flows", name=f"Bin {i}", draft=g); n("dial_rules", name=f"Bin {i}", window_start="09:00", window_end="18:00", days=[1, 2]); n("automations", name=f"Bin {i}", event="contact.created", actions=[{"type": "add_tag", "text": "x"}]); n("ai_actions", name=f"bin_{i}", description="Says when.", url="https://shop.example/x", inputs=[])
    api("admin", "GET", "/commissions"); a = shot() # numbers that are worked out in the background must be ready first
    for _ in range(20):
        time.sleep(3); b = shot()
        if b == a: break
        a = b
    none, stays, bad, good = [], {}, {}, {}
    for k in KINDS + ([own] if own else []):
        t = tab.get(k, "records"); ids = sql(f"SELECT id FROM {t} WHERE company_id=1 " + ("" if t != "records" else "") + " ORDER BY id LIMIT 40").split()
        if k == "records": continue
        if not ids: none.append(k); continue
        n = 0; pick = ids[-1:] + ids[:1] + ids[len(ids)//2:][:3]
        for i in dict.fromkeys(pick):
            if n == 2: break
            if k == "point_rules": # the kinds before have woken the points up
                for _ in range(30):
                    time.sleep(1.5); z = shot()
                    if z == a: break
                    a = z
            c, r = api("admin", "DELETE", f"/r/{k}/{i}", None, False)
            if c != 200: stays[k] = str(r)[:120]; continue
            assert r and r["bin"], (k, i, r); mid = diff(a, shot()); assert mid, k
            c, x = back("admin", r["bin"], False)
            if c != 200: bad[k] = (i, x); break
            if k == "comm_plans": api("admin", "GET", "/commissions") # the page works the lines out
            z = shot(); d = diff(a, z); a = z
            if d: # something else may have moved by itself: look once more at the rows that this kind touches
                d = {q: v for q, v in d.items() if q in mid and not (q == "ticket_items" and k.startswith("ticket_")) and q not in ("tickets", "push_people") or q == tab.get(k)} # the history of a ticket says that its team was gone
            if d: # points are worked out again in the background
                for _ in range(50):
                    time.sleep(.5); a = shot(); d = {q: (v[0], a[q]) for q, v in d.items() if v[0] != a[q]}
                    if not d: break
            if d or x["lost"]: bad[k] = (i, x["lost"], d)
            n += 1; good[k] = max(good.get(k, 0), len(mid))
        if not n and k not in bad: none.append(k)
    sql("DELETE FROM automations WHERE company_id=1 AND name LIKE 'Bin %'; DELETE FROM flows WHERE company_id=1 AND name LIKE 'Bin %'; DELETE FROM flow_values WHERE company_id=1 AND name LIKE 'bin\\_%'; DELETE FROM dial_rules WHERE company_id=1 AND name LIKE 'Bin %'; DELETE FROM ai_actions WHERE company_id=1 AND name LIKE 'bin\\_%'") # or later tests meet them
    print("  brought back as before:", ", ".join(f"{k} ({v})" for k, v in good.items())); print("  not tested, no row that may go:", none); print("  refused:", stays)
    assert not bad, json.dumps(bad, indent=1, default=str)[:3000]

G = {}
def co():
    if "c" in G: return G["c"]
    mail.clean(); c = G["c"] = Own("crm"); sql(f"UPDATE companies SET max_users=20 WHERE id={c.id}")
    for name, perms in (("Agent", ["contacts.view", "contacts.edit"]), ("Chief", ["contacts.view", "contacts.edit", "bin.use"]), ("Reader", ["contacts.view", "bin.use"])):
        r = c.do("POST", "/r/roles", {"name": name + " x", "permissions": perms})["id"]; e = f"{name.lower()}@{c.me.split('@')[1]}"; c.do("POST", "/r/users", {"name": name, "email": e, "password": "Some-Long-Pass-91", "role_id": r}); G[name] = e
        b = http_("POST", "/api/auth/login", {"email": e, "password": "Some-Long-Pass-91"})[1]; a = json.loads(b)["access"]; http_("POST", "/api/me/password", {"current": "Some-Long-Pass-91", "next": live.ENV["SEED_PASSWORD"]}, {"Authorization": "Bearer " + a})
    return c
def gone(who, res, i): r = api(who, "DELETE", f"/r/{res}/{i}"); return (r or {}).get("bin", [])

def t_rights():
    """Who deleted it may take it back; only some see the bin; only a person who may edit gets things back; no other company sees it."""
    c = co(); A, B, R = G["Agent"], G["Chief"], G["Reader"]; k, j = c.one("Bin"), c.one("Bin")
    b = gone(A, "contacts", k); assert api(A, "GET", "/bin", None, False)[0] == 403; r = back(A, b); assert r["done"] == 1 and api(A, "GET", f"/r/contacts/{k}")["id"] == k
    b = gone(c.me, "contacts", j); assert back(A, b, False)[0] == 403; assert back(R, b, False)[0] == 403 and api(R, "GET", "/bin")["rows"] == []; assert back("admin", b, False)[0] in (403, 409); assert not any(x["id"] == b[0] for x in api("admin", "GET", "/bin")["rows"])
    x = api(B, "GET", "/bin")["rows"][0]; assert x["res"] == "contacts" and x["who"] and x["title"].startswith("Bin"), x; assert api(B, "POST", "/bin/empty", {"ids": b}, False)[0] == 403 and api(B, "PUT", "/bin/days", {"days": 0}, False)[0] == 403
    assert back(B, b)["last"] == {"res": "contacts", "id": j}; assert back(B, b, False)[0] in (403, 409)
    l = sql(f"SELECT string_agg(action,',' ORDER BY id) FROM audit_logs WHERE company_id={c.id} AND entity='contacts' AND entity_id='{j}'"); assert l.endswith("deleted,restored"), l

def t_family():
    """A contact with notes, tasks, a deal and a file; deleted in the wrong order; the same number made again."""
    c = co(); k = c.one("Fam", organization="Fam Ltd " + str(time.time())); st = sql(f"SELECT id FROM stages WHERE company_id={c.id} ORDER BY id LIMIT 1"); d = c.do("POST", "/r/deals", {"title": "Sofa", "stage_id": int(st), "contact_id": k})["id"]
    c.do("POST", "/r/notes", {"contact_id": k, "body": "Likes blue"}); c.do("POST", "/r/tasks", {"contact_id": k, "title": "Call"}); moves = sql(f"SELECT count(*) FROM deal_moves WHERE deal_id={d}")
    from files import send; c2, f = send(f"/files/of/contacts/{k}", ("Plan.pdf", "application/pdf", b"%PDF-1.4 plan"), who=c.me); assert c2 == 200, f; fid = f["ids"][0]; tok = sql(f"SELECT token FROM record_files WHERE id={fid}")
    b = gone(c.me, "contacts", k); assert sql(f"SELECT contact_id IS NULL FROM deals WHERE id={d}") == "t" and sql(f"SELECT count(*) FROM record_files WHERE id={fid}") == "0"
    p = {(x["tab"], x["kind"]): x["n"] for x in c.do("GET", f"/bin/{b[0]}")}; assert p[("notes", "row")] == 1 and p[("tasks", "row")] == 1 and p[("record_files", "row")] == 1 and p[("deals", "link")] == 1, p
    b2 = gone(c.me, "deals", d); assert back(c.me, b2)["done"] == 1 and sql(f"SELECT contact_id IS NULL FROM deals WHERE id={d}") == "t"
    o = c.do("POST", "/r/organizations", {"name": "Twin Ltd"})["id"]; ob = gone(c.me, "organizations", o); n = c.do("POST", "/r/organizations", {"name": "Twin Ltd"})["id"]; s, r = back(c.me, ob, False); assert s == 409 and "made since" in r["error"]["message"], r; gone(c.me, "organizations", n); assert back(c.me, ob)["done"] == 1
    assert back(c.me, b)["lost"] == 0; assert sql(f"SELECT contact_id FROM deals WHERE id={d}") == str(k) and sql(f"SELECT count(*) FROM deal_moves WHERE deal_id={d}") == moves
    t = c.do("GET", f"/r/contacts/{k}"); assert t["organization"].startswith("Fam Ltd"); assert c.do("GET", f"/files/{fid}", ok=False) and http_("GET", f"/api/files/{fid}", headers={"Authorization": "Bearer " + tokens[c.me][0]})[1] == b"%PDF-1.4 plan"
    x = c.do("DELETE", f"/files/{fid}")["bin"]; assert http_("GET", f"/api/files/{fid}", headers={"Authorization": "Bearer " + tokens[c.me][0]})[0] == 404; assert back(c.me, x)["done"] == 1 and http_("GET", f"/api/files/{fid}", headers={"Authorization": "Bearer " + tokens[c.me][0]})[0] == 200
    # the deal goes, then its stage: it comes back into the first stage
    z = c.do("POST", "/r/stages", {"name": "Odd", "kind": "open"})["id"]; e = c.do("POST", "/r/deals", {"title": "Odd one", "stage_id": z})["id"]; b = gone(c.me, "deals", e); c.do("DELETE", f"/r/stages/{z}"); assert back(c.me, b)["done"] == 1 and sql(f"SELECT stage_id<>{z} FROM deals WHERE id={e}") == "t"

def t_many():
    """Many at once, undo of all; a new contact is not counted as a new lead when it comes back."""
    c = co(); l = [c.one("Bulk") for _ in range(30)]; r = c.do("POST", "/r/contacts/bulk", {"ids": l, "delete": True}); assert r["done"] == 30 and len(r["bin"]) == 30
    au = c.do("POST", "/r/automations", {"name": "New", "event": "contact.created", "actions": [{"type": "add_tag", "text": "fresh"}]}); x = back(c.me, r["bin"]); assert x["done"] == 30 and x["failed"] == 0, x; time.sleep(3)
    assert sql(f"SELECT count(*) FROM contacts WHERE id=ANY('{{{','.join(map(str,l))}}}') AND NOT 'fresh'=ANY(tags)") == "30"
    assert c.do("GET", "/bin?q=bulk")["rows"] == []

def t_race():
    """Rows that something else changes at the same moment are not missed."""
    import threading; c = co(); l = [c.one("Race") for _ in range(25)]; stop = []
    def busy():
        while not stop: sql(f"UPDATE contacts SET score=score+1 WHERE company_id={c.id} AND name LIKE 'Race%'")
    t = threading.Thread(target=busy); t.start()
    try:
        for k in l: b = gone(c.me, "contacts", k); assert b and sql(f"SELECT count(*) FROM bin_rows WHERE bin_id={b[0]} AND main") == "1"; assert back(c.me, b)["done"] == 1
    finally: stop.append(1); t.join()

def t_days():
    """How long it stays; off means that nothing is kept; empty."""
    c = co(); k, j = c.one("Old"), c.one("Old"); a, b = gone(c.me, "contacts", k), gone(c.me, "contacts", j); sql(f"UPDATE bin SET at=now()-interval '8 days' WHERE id={a[0]}")
    c.do("PUT", "/bin/days", {"days": 7}); ids = [x["id"] for x in c.do("GET", "/bin")["rows"]]; assert a[0] not in ids and b[0] in ids; assert sql(f"SELECT count(*) FROM bin_rows WHERE bin_id={a[0]}") == "0"
    assert c.do("PUT", "/bin/days", {"days": 400}, ok=False)[0] == 400; assert c.do("GET", "/me")["bin"] == 7
    c.do("PUT", "/bin/days", {"days": 0}); m = c.one("Off"); assert gone(c.me, "contacts", m) == [] and c.do("GET", "/bin")["rows"] == []; c.do("PUT", "/bin/days", {"days": 30})
    m = c.one("Last"); gone(c.me, "contacts", m); assert c.do("POST", "/bin/empty", {"all": True})["gone"] == 1 and c.do("GET", "/bin")["rows"] == []

def t_erase():
    """Who is deleted after a data request is not in the bin either, also when only the bin knew the person."""
    c = co(); k = c.one("Wish", email="wish@example.org"); d = c.one("Wish", email="wish2@example.org"); ph = sql(f"SELECT phone FROM contacts WHERE id={k}"); t = c.do("POST", "/r/tasks", {"title": "Call Wish", "contact_id": k})["id"]
    gone(c.me, "tasks", t); a = c.do("POST", "/r/contacts", {"name": "Wish twin", "phone": "+923009998877", "email": "wish@example.org"})["id"]; b = gone(c.me, "contacts", a); other = gone(c.me, "contacts", d)
    n = c.do("POST", "/data-requests", {"kind": "delete", "contacts": [k], "words": "x"}); n = n.get("id") or n["request"]["id"]; parts = c.do("GET", f"/data-requests/{n}"); assert "recycle bin" in json.dumps(parts), str(parts)[:900]
    c.do("POST", f"/data-requests/{n}/erase", {"word": "DELETE", "anyway": True}); wait("the deletion", lambda: not c.do("GET", f"/data-requests/{n}")["request"]["job"], 40)
    l = [x["id"] for x in c.do("GET", "/bin")["rows"]]; assert b[0] not in l and other[0] in l, l; assert sql("SELECT count(*) FROM bin_rows WHERE was::text ILIKE '%wish@example.org%'") == "0"

if __name__ == "__main__":
    bad = 0; L = [k[2:] for k in list(globals()) if k.startswith("t_")]
    for n in sys.argv[1:] or L:
        t = time.time()
        try: globals()["t_" + n](); print("PASS", n, f"{time.time()-t:.0f}s", flush=True)
        except Exception: bad = 1; print("FAIL", n); traceback.print_exc()
    sys.exit(bad)
