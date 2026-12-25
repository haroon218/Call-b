#!/usr/bin/env python3
"""Reports that people build, dashboards, files and emails, against the running system. Arguments: names of single tests."""
import io, json, sys, time, traceback, urllib.error, urllib.request, zipfile, re
from live import api, sql, wait
MAIL = "http://127.0.0.1:9601"
P = "T62 "
last = []
def run(d, who="admin", **k): last[:] = [json.dumps(d)[:300]]; return api(who, "POST", "/report-run", {"def": d, **k})
def refused(who, m, p, b=None, code=(400, 403, 404, 409, 422)):
    c, r = api(who, m, p, b, ok=False); assert c in code, (c, r); return r["error"]["message"] if isinstance(r, dict) and "error" in r else r
def one(q): return sql(q)
def num(q): return float(sql(q) or 0)
def raw(who, p, b):
    from live import tokens, BASE
    api(who, "GET", "/me", ok=False); r = urllib.request.Request(BASE + "/api" + p, json.dumps(b).encode(), {"Authorization": "Bearer " + tokens[who][0], "Content-Type": "application/json"})
    with urllib.request.urlopen(r) as x: return x.read(), x.headers
def save(name, d, who="admin", **k): return api(who, "POST", "/own-reports", {"name": P + name, "def": d, **k})["id"]
IN = {"f": "direction", "o": "in", "v": ["inbound"]}

def t_sums():
    "Every way to count gives the same number as the database"
    w = "company_id=1 AND direction='inbound' AND started_at>=((now() AT TIME ZONE 'Asia/Karachi')::date-29) AT TIME ZONE 'Asia/Karachi'"
    r = run({"data": "calls", "show": "number", "period": "30d", "before": True, "conds": [IN], "sums": [{"op": "count"}, {"op": "unique", "f": "from"}, {"op": "sum", "f": "talk_seconds"}, {"op": "avg", "f": "wait_seconds"}, {"op": "median", "f": "talk_seconds"}, {"op": "max", "f": "talk_seconds"}, {"op": "share", "conds": [{"f": "answered", "o": "is", "v": True}]}, {"op": "per", "f": "talk_seconds"}]}); t = r["total"]
    a = json.loads(sql(f"SELECT json_build_array(count(*),count(DISTINCT from_number),sum(talk_seconds),avg(wait_seconds)::float8,percentile_cont(0.5) WITHIN GROUP (ORDER BY talk_seconds),max(talk_seconds),100.0*count(connected_at)/count(*),sum(talk_seconds)::float8/count(*)) FROM calls WHERE {w}"))
    for i, x in enumerate(a): assert abs(t[f"s{i}"] - x) < .01, (i, t, a)
    assert [s["kind"] for s in r["sums"]] == ["num", "num", "secs", "secs", "secs", "secs", "pct", "secs"] and r["before"]["s0"] >= 0
def t_split():
    "Split by a time, by a name, by both; every day is there; the sums of the parts are the whole"
    d = {"data": "calls", "show": "columns", "period": "30d", "sums": [{"op": "count"}], "by": "started_at", "step": "day", "then": "direction"}; r = run(d)
    assert len(r["rows"]) == 30 and sum(x["s0"] for x in r["rows"]) == r["total"]["s0"], len(r["rows"]); assert all(sum(x.get(f"v{i}") or 0 for i in range(len(r["then"]))) == x["s0"] for x in r["rows"])
    r = run({**d, "show": "table", "by": "queue", "then": "", "top": 1, "rest": True}); assert len(r["rows"]) == 2 and r["rows"][1]["k"] == "\x01rest" and sum(x["s0"] for x in r["rows"]) == r["total"]["s0"] and r["more"] >= 1, r["rows"]
    r = run({**d, "show": "grid", "step": "clock", "then": "started_at", "then_step": "weekday"}); assert [x["k"] for x in r["rows"]] == [str(i) for i in range(24)] and r["then"] == sorted(r["then"], key=int) and sum(x["s0"] for x in r["rows"]) == r["total"]["s0"]
    for step, n in (("week", (5, 6)), ("month", (2, 2)), ("weekday", (7, 7)), ("quarter", (1, 2)), ("year", (1, 2))): r = run({**d, "step": step, "then": ""}); assert n[0] <= len(r["rows"]) <= n[1] and sum(x["s0"] for x in r["rows"]) == r["total"]["s0"], (step, r["rows"])
    assert "too many points" in refused("admin", "POST", "/report-run", {"def": {**d, "step": "hour", "period": "90d"}}); r = run({**d, "step": "hour", "period": "yesterday", "then": ""}); assert len(r["rows"]) == 24
    r = run({**d, "then": "", "before": True, "period": "7d"}); assert len(r["rows"]) == 7 and all("b0" in x for x in r["rows"]) and sum(x["b0"] for x in r["rows"]) == r["before"]["s0"], r
    r = run({**d, "period": "custom", "from": "2020-01-01", "to": "2020-01-10", "then": ""}); assert len(r["rows"]) == 10 and r["total"]["s0"] == 0
    r = run({"data": "deals", "show": "columns", "period": "all", "sums": [{"op": "sum", "f": "amount"}], "by": "created_at", "step": "month"}); assert r["currency"] == "PKR" and abs(r["total"]["s0"] - num("SELECT sum(amount) FROM deals WHERE company_id=1")) < 1 and sum(x["s0"] for x in r["rows"]) == r["total"]["s0"]
def t_ready():
    "Every ready report and every dashboard works; all lists can be opened with all their columns, split and filtered by everything"
    l = api("admin", "GET", "/report-ready"); assert len(l["reports"]) >= 30 and len(l["boards"]) == 7
    for x in l["reports"]:
        n = api("admin", "POST", "/report-ready/" + x["key"])["id"]; r = api("admin", "GET", f"/own-reports/{n}/data"); assert r["show"] == x["show"], x
        if not r.get("total", {}).get("s0") and not r["rows"]: print("   nothing in", x["key"])
    for x in l["boards"]: n = api("admin", "POST", f"/report-ready/{x['key']}?as=board")["id"]; b = api("admin", "GET", f"/report-boards/{n}"); assert len(b["items"]) == len(b["reports"]) == len(x["reports"]); api("admin", "DELETE", f"/report-boards/{n}")
    for s in api("admin", "GET", "/report-data")["sets"]:
        f = api("admin", "GET", "/report-data/" + s["key"])["fields"]
        for i in range(0, len(f), 20): r = run({"data": s["key"], "show": "rows", "period": "all", "cols": [x["name"] for x in f[i:i + 20]]}); assert len(r["cols"]) == len(f[i:i + 20])
        for x in f:
            t = x["kind"] in ("ts", "date"); d = {"data": s["key"], "show": "table", "period": "all", "sums": [{"op": "count"}, {"op": "unique", "f": x["name"]}], "by": x["name"], "step": "year" if t else ""}
            r = run(d); assert r["total"]["s0"] == r["count"] if "count" in r else True; k = {"text": ("has", "a"), "enum": ("in", (x.get("enum") or ["a"])[:1]), "num": ("gt", 1), "money": ("gt", 1), "secs": ("lt", 5), "bool": ("is", True), "ts": ("last", 30), "date": ("last", 30), "id": ("set", None), "tags": ("in", ["a"])}[x["kind"]]
            run({**d, "conds": [{"f": x["name"], "o": k[0], "v": k[1]}]}); run({**d, "conds": [{"f": x["name"], "o": "empty"}]})
            if r["rows"]: y = run(d, look={"by": r["rows"][0]["k"]}); assert y["count"] == r["rows"][0]["s0"], (s["key"], x["name"], y["count"], r["rows"][0])
def t_refused():
    "Wrong names, wrong sums and injections are refused with words, never with an error of the server"
    d = {"data": "calls", "show": "table", "period": "7d", "sums": [{"op": "count"}], "by": "queue"}
    for x in ({"data": "users"}, {"data": ""}, {"show": "x"}, {"sums": []}, {"sums": [{"op": "sum", "f": "queue"}]}, {"sums": [{"op": "sum", "f": "password_hash"}]}, {"sums": [{"op": "drop"}]}, {"sums": [{"op": "share"}]}, {"by": "id); DROP TABLE calls;--"}, {"by": "started_at", "step": "x"}, {"period": "x"}, {"period": "custom", "from": "2026-02-02", "to": "2026-01-01"}, {"at": "queue"}, {"conds": [{"f": "nope", "o": "is", "v": 1}]}, {"conds": [{"f": "talk_seconds", "o": "gt", "v": "1 OR 1=1"}]}, {"show": "grid", "then": ""}, {"by": ""}, {"sums": [{"op": "count"}] * 9}):
        m = refused("admin", "POST", "/report-run", {"def": {**d, **x}}); assert m and "internal" not in m.lower(), (x, m)
    r = run({**d, "conds": [{"f": "queue", "o": "in", "v": ["x' OR '1'='1"]}]}); assert r["total"]["s0"] == 0
    refused("admin", "POST", "/own-reports", {"name": "", "def": d}); refused("admin", "POST", "/own-reports", {"name": "a"}); refused("admin", "GET", "/own-reports/999999"); refused("admin", "GET", "/own-reports/999999/data")
def t_share():
    "Who sees what: only me, some roles, everyone, through a dashboard; companies never meet; names need the right of their page"
    d = {"data": "calls", "show": "bars", "period": "30d", "sums": [{"op": "count"}], "by": "queue"}; n = save("private", d); l = lambda who: [x["id"] for x in api(who, "GET", "/own-reports")["rows"]]
    assert n in l("admin") and n not in l("bilal"); refused("bilal", "GET", f"/own-reports/{n}/data"); role = int(sql("SELECT role_id FROM users WHERE id=4")); api("admin", "PATCH", f"/own-reports/{n}", {"shared": "roles", "roles": [role]}); assert n in l("bilal")
    assert "Only the person" in refused("bilal", "PATCH", f"/own-reports/{n}", {"name": "x"}); assert "Only the person" in refused("bilal", "DELETE", f"/own-reports/{n}"); refused("ayesha", "GET", "/own-reports"); refused("ayesha", "POST", "/report-run", {"def": d})
    refused("admin@bluebird.test", "GET", f"/own-reports/{n}/data"); refused("admin", "PATCH", f"/own-reports/{n}", {"roles": [999999], "shared": "roles"}); api("admin", "PATCH", f"/own-reports/{n}", {"shared": "me"}); assert n not in l("bilal")
    b = api("admin", "POST", "/report-boards", {"name": P + "board", "items": [{"id": n, "w": 2}], "shared": "everyone"})["id"]; assert api("bilal", "GET", f"/own-reports/{n}/data")["rows"] and len(api("bilal", "GET", f"/report-boards/{b}")["reports"]) == 1
    refused("admin@bluebird.test", "GET", f"/report-boards/{b}"); refused("admin@bluebird.test", "POST", "/report-boards", {"name": "x", "items": [{"id": n, "w": 1}]}); refused("bilal", "PATCH", f"/report-boards/{b}", {"name": "x"}); m = save("mine", d, "bilal"); refused("admin", "POST", "/report-boards", {"name": "x", "items": [{"id": m, "w": 1}]})
    api("admin", "DELETE", f"/own-reports/{n}"); assert api("admin", "GET", f"/report-boards/{b}")["items"] == []; api("admin", "DELETE", f"/report-boards/{b}")
    # A role with reports but without the page of the calls sees sums, no records and no numbers of customers.
    r = api("admin", "POST", "/r/roles", {"name": P + "sums", "permissions": ["reports.view", "reports.build"]}); uid = 9; old = sql(f"SELECT role_id FROM users WHERE id={uid}"); sql(f"UPDATE users SET role_id={r['id']} WHERE id={uid}"); time.sleep(6)
    try:
        x = run(d, "mariam"); assert x["rows"] and x["look"] is False; assert "may not see" in refused("mariam", "POST", "/report-run", {"def": {**d, "show": "rows"}}); assert "may not see" in refused("mariam", "POST", "/report-run", {"def": {**d, "by": "from"}}); refused("mariam", "POST", "/report-run", {"def": d, "look": {"by": "Sales"}}); refused("mariam", "GET", "/r/report_mails")
    finally: sql(f"UPDATE users SET role_id={old} WHERE id={uid}"); api("admin", "DELETE", f"/r/roles/{r['id']}"); api("bilal", "DELETE", f"/own-reports/{m}")
def t_files():
    "CSV and Excel of own reports and of every report of the modules"
    n = save("file", {"data": "calls", "show": "table", "period": "30d", "sums": [{"op": "count", "label": "Calls"}, {"op": "sum", "f": "talk_seconds", "label": "Talk"}, {"op": "share", "label": "Ok", "conds": [{"f": "answered", "o": "is", "v": True}]}], "by": "queue"})
    b, h = raw("admin", "/report-files", {"id": n, "as": "csv"}); t = b.decode("utf-8-sig").splitlines(); assert t[0] == "Queue,Calls,Talk (seconds),Ok (%)" and len(t) > 3 and "T62%20file.csv" in h["Content-Disposition"], (t[:2], h["Content-Disposition"])
    b, _ = raw("admin", "/report-files", {"id": n, "as": "xlsx"}); z = zipfile.ZipFile(io.BytesIO(b)); x = z.read("xl/worksheets/sheet1.xml").decode(); assert z.testzip() is None and "[Content_Types].xml" in z.namelist() and 's="3"' in x and "Sales" in x
    from xml.dom import minidom
    for f in z.namelist(): minidom.parseString(z.read(f))
    try:
        import openpyxl; ws = openpyxl.load_workbook(io.BytesIO(b)).active; assert ws["A4"].value == "Queue" and isinstance(ws["B5"].value, (int, float)), ws["B5"].value
    except ImportError: print("   openpyxl is not here")
    kinds = [x["key"] for x in api("admin", "GET", "/report-kinds")["rows"]]; assert len(kinds) == 29, len(kinds)
    for k in kinds:
        for a in ("csv", "xlsx"): b, _ = raw("admin", "/report-files", {"kind": k, "as": a, "period": "30d"}); assert len(b) > 60, (k, a, b)
    for q in ("yesterday", "last_month", "month", "365d", "custom&from=2026-11-01&to=2026-11-30"): r = api("admin", "GET", "/reports/calls?range=" + q); assert r["series"], q
    r = api("admin", "GET", "/reports/calls?range=365d"); assert r["step"] == "week" and sum(x["inbound"] + x["outbound"] for x in r["series"]) == r["totals"]["inbound"] + r["totals"]["outbound"], (r["totals"], len(r["series"]))
    refused("ayesha", "POST", "/report-files", {"kind": "calls"}); c, _ = api("admin@bluebird.test", "POST", "/report-files", {"kind": "orders"}, ok=False); assert c == 403
def log(): return json.load(urllib.request.urlopen(MAIL + "/_log"))
def t_mail():
    "By email: at its time, with tables and a file, once, to people and other addresses; preview, test, nothing to say, a person who left"
    ids = [int(x) for x in sql("SELECT id FROM mail_accounts WHERE company_id=1").split()]; acc = None
    if not ids: acc = api("admin", "POST", "/r/mail_accounts", {"name": P + "mail", "host": "127.0.0.1", "port": 9600, "security": "none", "username": "crm", "password": "mail-pass", "from_email": "reports@northwind.test", "from_name": "Northwind", "main": True, "enabled": True})["id"]
    before = len(log()); n = save("late calls", {"data": "calls", "show": "table", "period": "7d", "sums": [{"op": "count", "label": "Calls"}], "by": "queue"}); ms = []
    def make(**k): i = api("admin", "POST", "/r/report_mails", {"name": P + "morning", "what": "module", "kind": "calls", "every": "day", "at": "08:00", "people": [2], "emails": ["boss@partner.test"], "file": "xlsx", "note": "Good morning <b>all</b>", **k})["id"]; ms.append(i); return i
    def due(i): sql(f"UPDATE report_mails SET next_at=now()-interval '1 second' WHERE id={i}")
    try:
        i = make(); row = api("admin", "GET", f"/r/report_mails/{i}"); assert row["next_at"] and row["owner"] and row["people_names"], row; p = api("admin", "GET", f"/report-mails/{i}/look"); assert "Hung up waiting" in p["html"] and "&lt;b&gt;all" in p["html"] and "Yesterday" not in p["subject"], p["subject"]
        due(i); wait("two emails", lambda: len([m for m in log()[before:] if m["head"]["Subject"].startswith(P + "morning")]) >= 2, 60); m = [m for m in log()[before:] if m["head"]["Subject"].startswith(P + "morning")]
        assert {x["to"][0] for x in m} == {"admin@northwind.test", "boss@partner.test"} and m[0]["files"][0]["name"] == "T62 morning.xlsx" and m[0]["files"][0]["size"] > 1000 and "Answered" in m[0]["html"] and "Incoming" in m[0]["text"] and "/reports/calls" in m[0]["html"], m[0]
        row = api("admin", "GET", f"/r/report_mails/{i}"); assert row["state"] == "sent" and row["sent"] == 2 and row["next_at"] > time.strftime("%Y-%m-%dT%H:%M"), row; time.sleep(3); assert len([m for m in log()[before:] if m["head"]["Subject"].startswith(P + "morning")]) == 2
        assert sql(f"SELECT count(*) FROM emails WHERE subject LIKE '{P}morning%' AND attached<>'[]' AND status='sent'") == "0"
        r = api("admin", "POST", f"/report-mails/{i}/send", {}); assert r["sent"] == 1 and r["to"] == "admin@northwind.test"; j = make(what="own", report_id=n, period="last_week", every="week", days=[1], file="csv"); assert api("admin", "POST", f"/report-mails/{j}/send", {"all": True})["sent"] == 2
        b = api("admin", "POST", "/report-ready/calls?as=board")["id"]; k = make(what="board", board_id=b, every="month", month_day=31, file="csv"); h = api("admin", "GET", f"/report-mails/{k}/look")["html"]; assert h.count("<h2") >= 7 and "Calls of each person" in h
        e = make(what="own", report_id=save("nothing", {"data": "calls", "show": "table", "period": "custom", "from": "2020-01-01", "to": "2020-01-02", "sums": [{"op": "count"}], "by": "queue"}), skip_empty=True, period=None); due(e); wait("nothing to say", lambda: api("admin", "GET", f"/r/report_mails/{e}")["state"] == "empty", 60)
        # The person who set it up may not see reports any more.
        api("bilal", "PATCH", f"/r/report_mails/{i}", {"note": ""}); assert api("admin", "GET", f"/r/report_mails/{i}")["owner"].startswith("Bilal"); role = sql("SELECT role_id FROM users WHERE id=4"); sql("UPDATE users SET role_id=(SELECT role_id FROM users WHERE id=5) WHERE id=4"); time.sleep(6)
        try: due(i); wait("the problem", lambda: "may not send" in (api("admin", "GET", f"/r/report_mails/{i}")["error"] or ""), 60)
        finally: sql(f"UPDATE users SET role_id={role} WHERE id=4"); time.sleep(6)
        for x in ({"people": [], "emails": []}, {"emails": ["nope"]}, {"what": "own", "report_id": 999999}, {"kind": "nope"}, {"what": "board"}, {"at": "99:00"}, {"people": [1]}): refused("admin", "POST", "/r/report_mails", {"name": "x", "what": "module", "kind": "calls", "every": "day", "at": "08:00", "people": [2], **x})
        q = save("of bilal", {"data": "calls", "show": "number", "period": "7d", "sums": [{"op": "count"}]}, "bilal"); refused("admin", "POST", "/r/report_mails", {"name": "x", "what": "own", "report_id": q, "every": "day", "at": "08:00", "people": [2]}); refused("admin@bluebird.test", "GET", f"/report-mails/{i}/look"); api("bilal", "DELETE", f"/own-reports/{q}")
    finally:
        for i in ms: api("admin", "DELETE", f"/r/report_mails/{i}", ok=False)
        if acc: api("admin", "DELETE", f"/r/mail_accounts/{acc}", ok=False)
def t_api():
    "Other software reads the shared reports with a key"
    n = save("for all", {"data": "deals", "show": "table", "period": "all", "sums": [{"op": "sum", "f": "amount"}], "by": "stage"}, shared="everyone"); m = save("mine", {"data": "deals", "show": "number", "period": "all", "sums": [{"op": "count"}]})
    k = api("admin", "POST", "/r/api_keys", {"name": P + "key", "scopes": ["data"]}); key = k.get("key") or k.get("token") or k.get("secret")
    def v1(p):
        try:
            with urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:8080/v1" + p, headers={"Authorization": "Bearer " + key})) as r: return r.status, json.load(r)
        except urllib.error.HTTPError as e: return e.code, json.load(e)
    l = v1("/reports")[1]["reports"]; assert n in [x["id"] for x in l] and m not in [x["id"] for x in l]; c, r = v1(f"/reports/{n}?period=90d"); assert c == 200 and r["report"]["sums"][0]["kind"] == "money"; assert v1(f"/reports/{m}")[0] == 404 and v1(f"/reports/{n}?period=x")[0] == 400; api("admin", "DELETE", f"/r/api_keys/{k['id']}")

if __name__ == "__main__":
    bad = 0; names = sys.argv[1:]
    sql("DELETE FROM report_mails WHERE name LIKE 'T62%'; DELETE FROM report_boards WHERE name LIKE 'T62%'; DELETE FROM own_reports WHERE name LIKE 'T62%'")
    keep = sql("SELECT coalesce(string_agg(id::text,','),'0') FROM own_reports"); boards = sql("SELECT coalesce(string_agg(id::text,','),'0') FROM report_boards")
    for k, fn in list(globals().items()):
        if not k.startswith("t_") or names and k[2:] not in names: continue
        t = time.time()
        try: fn(); print(f"PASS {k[2:]:<10} {time.time() - t:5.1f}s  {fn.__doc__}", flush=True)
        except Exception as e: bad += 1; last and print("   at", last); f = [x for x in traceback.extract_tb(e.__traceback__) if x.filename.endswith("reports.py")]; print(f"FAIL {k[2:]:<10} line {f[-1].lineno} {type(e).__name__}: {str(getattr(e, 'stderr', '') or e)[:900]}", flush=True)
    sql(f"DELETE FROM report_mails WHERE name LIKE 'T62%'; DELETE FROM report_boards WHERE id NOT IN ({boards}); DELETE FROM own_reports WHERE id NOT IN ({keep})")
    sys.exit(bad > 0)
