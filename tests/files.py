#!/usr/bin/env python3
"""Files on contacts, companies, deals and own records: what is taken, who may see it, the space, the last day with its notice, the API, joining and erasing contacts.
Usage: python3 tests/files.py [name ...]"""
import json, sys, time, traceback, uuid
from live import ENV, PORT, api, http_, sql, tokens, wait
from chat import PNG
from points import Own
PDF = b"%PDF-1.4\n1 0 obj<<>>endobj\ntrailer<<>>\n%%EOF"
def send(path, *files, auth=None, who=None, form="/api"):
    b = b"".join(f'--xx\r\nContent-Disposition: form-data; name="file"; filename="{n}"\r\nContent-Type: {m}\r\n\r\n'.encode() + d + b"\r\n" for n, m, d in files) + b"--xx--\r\n"
    if who: api(who, "GET", "/me"); auth = tokens[who][0]
    c, r = http_("POST", form + path, b, {"Authorization": "Bearer " + auth, "Content-Type": "multipart/form-data; boundary=xx"}); return c, json.loads(r or b"null")
def get(who, n): api(who, "GET", "/me"); return http_("GET", f"/api/files/{n}", headers={"Authorization": "Bearer " + tokens[who][0]})
class F(Own):
    def put(s, res, row, *f, ok=True): c, r = send(f"/files/of/{res}/{row}", *f, who=s.me); assert not ok or c == 200, (c, r); return r["ids"] if ok else (c, r)
    def of(s, res, row): return s.do("GET", f"/files/of/{res}/{row}")

def t_keep():
    """A file comes back as it was. It is what it is, not what it says. Programs, empty files and too many are refused."""
    with F("crm") as c:
        k = c.one(); a, b, x = c.put("contacts", k, ("Plan.pdf", "text/html", PDF), ("photo.jpg", "image/jpeg", PNG), ("page.html", "text/html", b"<script>alert(1)</script>"))
        l = {f["name"]: f for f in c.of("contacts", k)["files"]}; assert l["Plan.pdf"]["mime"] == "application/pdf" and l["photo.jpg"]["mime"] == "image/png" and l["page.html"]["mime"] == "application/octet-stream", l
        assert get(c.me, a) == (200, PDF) and get(c.me, b)[1] == PNG
        import urllib.request; r = urllib.request.urlopen(urllib.request.Request(f"http://127.0.0.1:{PORT}/api/files/{x}", headers={"Authorization": "Bearer " + tokens[c.me][0]})); h = r.headers; assert "attachment" in h["Content-Disposition"] and h["X-Content-Type-Options"] == "nosniff" and "no-store" in h["Cache-Control"], dict(h)
        for n in ("setup.exe", "run.scr", "x.BAT"): code, r = c.put("contacts", k, (n, "text/plain", b"x"), ok=False); assert code == 400 and "program" in r["error"]["message"], r
        assert c.put("contacts", k, ("empty.txt", "text/plain", b""), ok=False)[0] == 400; assert c.put("contacts", k, *[(f"{i}.txt", "text/plain", b"x") for i in range(21)], ok=False)[0] == 400; assert c.put("contacts", k, ok=False)[0] == 400
        n = c.put("contacts", k, ("../../etc/pass\\wd.txt", "text/plain", b"x"))[0]; assert "/" not in sql(f"SELECT name FROM record_files WHERE id={n}") and "\\" not in sql(f"SELECT name FROM record_files WHERE id={n}")
        c.do("PUT", f"/files/{a}", {"name": "Contract.pdf", "kind": "Contract", "note": "Signed", "ends_on": "2027-05-01"}); f = c.of("contacts", k)["files"]; f = next(x for x in f if x["id"] == a); assert (f["name"], f["kind"], f["note"], f["ends_on"][:10]) == ("Contract.pdf", "Contract", "Signed", "2027-05-01"), f
        assert c.do("PUT", f"/files/{a}", {"name": "", "ends_on": ""}, ok=False)[0] == 400 and c.do("PUT", f"/files/{a}", {"name": "x", "ends_on": "yesterday"}, ok=False)[0] == 400
        import glob; there = lambda t: glob.glob(ENV.get("MEDIA_DIR", "run/media").strip('"') + "/**/*" + t + "*", recursive=True); path = lambda n: sql(f"SELECT token FROM record_files WHERE id={n}")
        t = path(b); l = c.do("DELETE", f"/files/{b}")["bin"]; assert get(c.me, b)[0] == 404 and there(t), "it waits in the recycle bin"; c.do("POST", "/bin/restore", {"ids": l}); assert get(c.me, b)[1] == PNG
        c.do("PUT", "/bin/days", {"days": 0}); c.do("DELETE", f"/files/{b}"); assert get(c.me, b)[0] == 404 and not there(t), "without a bin the file itself is gone at once"; c.do("PUT", "/bin/days", {"days": 30})

def t_rights():
    """Only who may see the record gets its files, another company never, and who may only look cannot change."""
    with F("crm") as c, F("crm") as d:
        k = c.one(); n = c.put("contacts", k, ("a.txt", "text/plain", b"mine"))[0]
        assert get(d.me, n)[0] == 404 and d.do("GET", f"/files/of/contacts/{k}", ok=False)[0] == 404 and d.do("DELETE", f"/files/{n}", ok=False)[0] == 404 and send(f"/files/of/contacts/{k}", ("b.txt", "text/plain", b"x"), who=d.me)[0] == 404; assert not d.do("GET", "/files")["files"]
        assert http_("GET", f"/api/files/{n}")[0] == 401; assert c.do("GET", f"/files/of/users/1", ok=False)[0] in (400, 404)
        q = json.loads(sql("SELECT json_agg(x) FROM (SELECT f.id,k.owner_id FROM record_files f JOIN contacts k ON k.id=f.contact_id WHERE f.company_id=1 LIMIT 1) x"))[0]
        assert get("admin", q["id"])[0] == 200
        sql(f"UPDATE companies SET files_mb=0 WHERE id={c.id}"); assert c.put("contacts", k, ("b.txt", "text/plain", b"x"), ok=False)[1]["error"]["code"] == "full"
        sql(f"UPDATE companies SET files_mb=1 WHERE id={c.id}"); c.put("contacts", k, ("b.txt", "text/plain", b"x" * 600000)); assert c.put("contacts", k, ("c.txt", "text/plain", b"x" * 600000), ok=False)[0] == 409; s = c.do("GET", "/files"); assert s["used"] == 600004 and s["most"] == 1 << 20 and s["total"] == 2, s
        api("super", "PATCH", f"/r/companies/{c.id}", {"files_mb": 5}); c.put("contacts", k, ("c.txt", "text/plain", b"x" * 600000))
        sql(f"UPDATE companies SET modules='{{calls}}' WHERE id={c.id}"); wait("the module to go", lambda: c.do("GET", "/files", ok=False)[0] == 403, 10); assert get(c.me, n)[0] in (403, 404)

def t_everywhere():
    """Companies, deals and own records keep files too. The list finds them, and joining two contacts keeps both."""
    with F("crm") as c:
        k, m = c.one(), c.one(); o = c.do("POST", "/r/organizations", {"name": "Hotel Mira"})["id"]; st = c.do("GET", "/r/stages")["rows"][0]["id"]; d = c.do("POST", "/r/deals", {"title": "Forty beds", "contact_id": k, "stage_id": st})["id"]
        for res, row, name in (("contacts", k, "one.txt"), ("contacts", m, "two.txt"), ("organizations", o, "agreement.pdf"), ("deals", d, "plan.txt")): c.put(res, row, (name, "text/plain", PDF if "pdf" in name else name.encode()))
        l = {f["name"]: f for f in c.do("GET", "/files")["files"]}; assert l["agreement.pdf"]["on_name"] == "Hotel Mira" and l["agreement.pdf"]["on_res"] == "organizations" and l["plan.txt"]["on_res"] == "deals" and "Forty beds" in l["plan.txt"]["on_name"], l
        assert [f["name"] for f in c.do("GET", "/files?q=mira")["files"]] == ["agreement.pdf"] and [f["name"] for f in c.do("GET", "/files?q=plan")["files"]] == ["plan.txt"] and not c.do("GET", "/files?q=%25")["files"]
        c.do("POST", "/contacts/merge", {"keep": k, "drop": m}); assert {f["name"] for f in c.of("contacts", k)["files"]} == {"one.txt", "two.txt"}
        path = [sql(f"SELECT token FROM record_files WHERE deal_id={d}")]; c.do("DELETE", f"/r/deals/{d}"); assert not sql(f"SELECT id FROM record_files WHERE token='{path[0]}'")

def t_dates():
    """The list knows what runs out soon. The notice itself is tested in Go (TestFileEnds)."""
    with F("crm") as c:
        k = c.one(); n, old, far = c.put("contacts", k, ("Lease.pdf", "x/y", PDF), ("Old.pdf", "x/y", PDF), ("Far.pdf", "x/y", PDF)); day = lambda x: sql(f"SELECT (current_date+({x}))::text")
        for f, x in ((n, 9), (old, -400), (far, 300)): c.do("PUT", f"/files/{f}", {"name": f"f{f}.pdf", "ends_on": day(x)})
        soon = {f["id"] for f in c.do("GET", "/files?show=ending")["files"]}; assert n in soon and far not in soon, soon; assert len(c.do("GET", "/files?show=dated")["files"]) == 3
        assert c.do("PUT", "/files-setup", {"file_days": 400}, ok=False)[0] == 400; c.do("PUT", "/files-setup", {"file_days": 5}); assert c.do("GET", "/files")["file_days"] == 5

def t_api():
    """Other systems add, list, load and delete files with a key that may do it."""
    with F("crm") as c:
        k = c.one(); r = c.do("POST", "/r/api_keys", {"name": "Files", "scopes": ["files"]}); key = r.get("key") or r["once"]["key"]; bad = c.do("POST", "/r/api_keys", {"name": "No", "scopes": ["tickets"]}); bad = bad.get("key") or bad["once"]["key"]
        H = {"Authorization": "Bearer " + key}; code, r = send(f"/record-files?contact_id={k}", ("scan.pdf", "application/pdf", PDF), auth=key, form="/v1"); assert code == 200, (code, r)
        code, l = http_("GET", f"/v1/record-files?contact_id={k}", headers=H); l = json.loads(l); assert code == 200 and l["data" if "data" in l else "files"][0]["name"] == "scan.pdf", l; n = l["data" if "data" in l else "files"][0]["id"]
        assert http_("GET", f"/v1/record-files/{n}/content", headers=H) == (200, PDF); assert http_("GET", f"/v1/record-files/{n}/content", headers={"Authorization": "Bearer " + bad})[0] == 403; assert http_("GET", "/v1/record-files", headers=H)[0] == 400
        assert c.of("contacts", k)["files"][0]["source"] == "api"; assert http_("DELETE", f"/v1/record-files/{n}", headers=H)[0] == 200 and http_("GET", f"/v1/record-files/{n}/content", headers=H)[0] == 404

def t_person():
    """The copy of a person holds their files, and erasing the person deletes them for good."""
    with F("crm") as c:
        k = c.one(email=f"f{uuid.uuid4().hex[:6]}@guest.test"); n = c.put("contacts", k, ("Passport.png", "image/png", PNG))[0]
        r = c.do("POST", "/data-requests", {"kind": "delete", "contacts": [k]}); c.do("POST", f"/data-requests/{r['id']}/erase", {"word": "DELETE", "anyway": True}); wait("the file to go", lambda: not sql(f"SELECT 1 FROM record_files WHERE id={n}"), 25); assert get(c.me, n)[0] == 404

if __name__ == "__main__":
    bad = 0
    for n in sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_")]:
        try: globals()["t_" + n](); print("PASS", n, flush=True)
        except Exception: bad += 1; print("FAIL", n, flush=True); traceback.print_exc()
    sys.exit(bad)
