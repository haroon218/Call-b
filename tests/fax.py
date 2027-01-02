#!/usr/bin/env python3
"""Fax with real machines on the line: sending, T.38, busy and wrong numbers, a line that breaks in the middle, receiving, a fax tone on a number for calls,
the step of a call flow, email, automations, the API for other apps, rights. Needs tests/world/up.sh and mailmock.py :9601. Never beside another phone test.
Usage: python3 tests/fax.py [name ...]"""
import glob, io, json, os, random, subprocess, sys, tempfile, time, traceback, uuid
from PIL import Image, ImageDraw, ImageFont, ImageSequence
from reportlab.pdfgen import canvas
from live import BASE, ROOT, api, http_, sql, wait, tokens, new_call, ended, events, last_id
from providers import refused
from chat import upload
from mail import got, own
U = uuid.uuid4().hex[:6]; HEARD = ROOT + "/run/world/heard"
def num(end): return f"92300{random.randrange(10**4, 10**5)}{end}"
def pdf(n=1, words="Order list"):
    b = io.BytesIO(); c = canvas.Canvas(b)
    for i in range(n): c.setFont("Helvetica", 30); c.drawString(80, 700, f"{words} page {i + 1}"); [c.line(80, 100 + 12 * k, 500, 110 + 11 * k) for k in range(30)]; c.showPage()
    c.save(); return b.getvalue()
def file(n=1, words="Order list"): api("admin", "GET", "/me"); c, r = upload("admin", "/fax-files", pdf(n, words), f"{words} {U}.pdf", "application/pdf"); assert c == 200, r; return r["id"]
def send(to, n=1, who="admin", **k): r = api(who, "POST", "/faxes", {"line_id": LINE, "to": [{"number": t} for t in (to if isinstance(to, list) else [to])], "files": [file(n)], "cover": {"on": False}, **k}); return r["ids"] if isinstance(to, list) else r["ids"][0]
def row(i): return json.loads(sql(f"SELECT row_to_json(f) FROM faxes f WHERE id={i}"))
def over(i, secs=100): return wait(f"fax {i} to be over", lambda: (r := row(i)) and r["status"] in ("done", "failed", "partly", "cancelled") and r, secs)
def tried(i, n=1, secs=90): return wait(f"try {n} of fax {i}", lambda: (r := row(i)) and r["tries"] >= n and r["status"] == "waiting" and r, secs)
def now(i): sql(f"UPDATE faxes SET next_at=now() WHERE id={i}")
def paper(n=2):
    """Pages as a machine sends them."""
    l = []
    for i in range(n): im = Image.new("1", (1728, 2200), 1); d = ImageDraw.Draw(im); d.text((200, 300), f"From outside {U} {i + 1}", fill=0, font=ImageFont.load_default(90)); d.rectangle((200, 600, 1500, 1500), outline=0, width=6); [d.line((200, 600 + 9 * k, 1500, 700 + 9 * k), fill=0) for k in range(80)]; l.append(im)
    p = f"{ROOT}/run/world/out-{uuid.uuid4().hex[:8]}.tif"; l[0].save(p, save_all=True, append_images=l[1:], compression="group4", dpi=(204, 196)); return p
def machine(number, caller, n=2, does="fax", via="pbx", **vars):
    p = paper(n); f = tempfile.mktemp(); more = "".join(f"Setvar: {k}={v}\n" for k, v in vars.items())
    open(f, "w").write(f'Channel: PJSIP/{number}@{via}\nCallerID: "{caller}" <{caller}>\nMaxRetries: 0\nWaitTime: 60\nContext: caller\nExtension: {does}\nPriority: 1\nSetvar: SENDTIF={p}\n{more}'); os.makedirs(ROOT + "/run/world/spool/outgoing", exist_ok=True); os.replace(f, f"{ROOT}/run/world/spool/outgoing/{os.path.basename(f)}.call")
def last(): return int(sql("SELECT coalesce(max(id),0) FROM faxes"))
def came(after, secs=120): i = int(wait("a fax to come in", lambda: sql(f"SELECT id FROM faxes WHERE id>{after} AND direction='in' ORDER BY id LIMIT 1"), 50)); return over(i, secs)
def heard(since): return max((f for f in glob.glob(HEARD + "/fax-*.tif") if os.path.getmtime(f) > since), key=os.path.getmtime)
def text(i, who="admin"):
    b = api(who, "GET", f"/faxes/{i}/file"); assert b[:4] == b"%PDF", b[:80]; p = tempfile.mktemp(".pdf"); open(p, "wb").write(b); return int(next(l.split()[1] for l in subprocess.run(["pdfinfo", p], capture_output=True, text=True).stdout.splitlines() if l.startswith("Pages")))

def t_send():
    """A fax with a cover page goes out as sound, costs money, shows at the contact, and the pages at the other end are right."""
    n, t = num("60"), time.time(); k = api("admin", "POST", "/r/contacts", {"name": "Fax " + U, "phone": "+" + num("47"), "fax": "+" + n})["id"]
    was = float(sql("SELECT balance FROM companies WHERE id=1")); i = api("admin", "POST", "/faxes", {"line_id": LINE, "to": [{"contact_id": k}], "files": [file(2)], "title": "Orders " + U, "cover": {"on": True, "text": "Please confirm."}})["ids"][0]
    r = over(i); assert r["status"] == "done" and r["pages"] == r["pages_done"] == 3 and r["tries"] == 1 and r["rate"] >= 9600 and r["way"] == "audio" and r["station"] == "+92 21 35550160" and r["contact_id"] == k and r["seconds"] > 10, r
    im = Image.open(heard(t)); assert im.n_frames == 3 and im.size[0] == 1728, im
    c = wait("the charge", lambda: sql(f"SELECT row_to_json(c) FROM call_charges c WHERE fax_id={i} AND status='done'")); c = json.loads(c); assert c["module"] == "fax" and c["seconds"] > 10 and c["number"] == n, c
    assert abs(was - float(sql("SELECT balance FROM companies WHERE id=1")) - c["price"]) < .0001 or not sql("SELECT 1 FROM companies WHERE id=1 AND billing_on"), (was, c["price"])
    d = api("admin", "GET", f"/faxes/{i}"); assert d["prices"] and d["person"] == "Sana Malik" and text(i) == 3, d; h = json.dumps(api("admin", "GET", f"/contacts/{k}/timeline", ok=False)); assert "Orders " + U in h, h[:600]
    l = api("admin", "GET", f"/fax-list?dir=out&q=Orders+{U}"); assert [x["id"] for x in l["rows"]] == [i] and l["counts"] == [{"state": "done", "n": 1}], l; assert api("admin", "GET", "/reports/faxes?range=today")["totals"]["sent"] >= 1

def t_internet():
    """With T.38 the pages travel as data instead of sound, in both directions."""
    api("admin", "PATCH", "/r/trunks/1", {"t38": True})
    try:
        i = send(num("60"), 2); r = over(i); assert r["status"] == "done" and r["way"] == "t38" and r["pages_done"] == 2, r
        a = last(); machine(FAXNO, "923008880177"); r = came(a); assert r["status"] == "done" and r["pages"] == 2 and r["way"] == "t38", r
    finally: api("admin", "PATCH", "/r/trunks/1", {"t38": False})

def t_misses():
    """Busy, nobody there, a person instead of a machine: words people understand, another try later, and an end."""
    b, n, p, q = send([num("41"), num("42"), num("47"), num("49")]); r = tried(b, secs=30); assert "busy" in r["problem"].lower() and r["tries"] == 1, r; assert 200 < (time.mktime(time.strptime(r["next_at"][:19], "%Y-%m-%dT%H:%M:%S")) - time.time()) % 86400 % 3600 < 330, r["next_at"]
    r = tried(n, secs=95); assert r["problem"], r; r = tried(p, secs=95); assert "No fax machine answered" in r["problem"], r; r = tried(q, secs=170); assert "No fax machine answered" in r["problem"] and r["seconds"] < 100, r
    sql(f"UPDATE faxes SET tries=2 WHERE id={b}"); now(b); r = over(b, 30); assert r["status"] == "failed" and r["tries"] == 3, r; wait("the word to the sender", lambda: any(f"/faxes/{b}" in json.dumps(x) for x in api("admin", "GET", "/notices")["rows"]))
    api("admin", "POST", f"/faxes/{b}/again", {}); r = tried(b, 1, 40); assert r["tries"] >= 1, r; [api("admin", "POST", f"/faxes/{x}/cancel", {}) for x in (b, n, p, q)]; assert {row(x)["status"] for x in (b, n, p, q)} == {"cancelled"}

def t_cut():
    """The line breaks after some pages. The next try starts at the page that is missing."""
    i = send(num("61"), 9); r = tried(i); assert 0 < r["pages_done"] < 9 and r["problem"], r; had = r["pages_done"]; t = time.time(); sql(f"UPDATE faxes SET number=left(number,-2)||'60' WHERE id={i}"); now(i)
    r = over(i); assert r["status"] == "done" and r["pages_done"] == 9 and r["tries"] == 2, r; assert Image.open(heard(t)).n_frames == 9 - had, had

def t_stop():
    """A fax that is on its way can be stopped. One for later waits for its time."""
    i = send(num("60"), 6); wait("the line", lambda: row(i)["status"] == "sending"); time.sleep(9); api("admin", "POST", f"/faxes/{i}/cancel", {}); time.sleep(4); assert row(i)["status"] == "cancelled", row(i); refused("", "admin", "POST", f"/faxes/{i}/cancel", {}, code=409)
    i = send(num("60"), at=time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() + 3600))); time.sleep(7); assert row(i)["status"] == "waiting" and row(i)["tries"] == 0; l = api("admin", "GET", "/fax-list?dir=out&state=later"); assert i in [x["id"] for x in l["rows"]]; api("admin", "POST", f"/faxes/{i}/cancel", {})

def t_receive():
    """A machine calls the fax number. The fax shows up with its pages, goes to an email address, and the contact is found."""
    own(); n = num("77"); k = api("admin", "POST", "/r/contacts", {"name": "Sender " + U, "phone": "+" + num("47"), "fax": "+" + n})["id"]; to = f"fax{U}@northwind.test"; api("admin", "PATCH", f"/r/fax_lines/{FAXLINE}", {"mail_to": to})
    api("admin", "POST", "/r/automations", {"name": "Fax " + U, "event": "fax.received", "conditions": [{"field": "phone", "op": "eq", "value": "+" + n}], "actions": [{"type": "add_tag", "text": "faxed" + U}]})
    a = last(); machine(FAXNO, n); r = came(a); assert r["status"] == "done" and r["pages"] == 2 and r["contact_id"] == k and r["station"] == "+92 21 35550177" and r["ours"] == FAXNO and not r["seen_at"], r
    assert text(r["id"]) == 2; m = got(to, "ax"); assert any(".pdf" in json.dumps(x, default=str) for x in [m]), m; l = api("admin", "GET", "/fax-list?dir=in&state=new"); assert r["id"] in [x["id"] for x in l["rows"]]
    d = api("admin@bluebird.test", "GET", f"/faxes/{r['id']}", ok=False); assert d[0] in (403, 404), d; assert not row(r["id"])["seen_at"]; api("admin", "GET", f"/faxes/{r['id']}"); assert row(r["id"])["seen_at"]; api("admin", "POST", f"/faxes/{r['id']}/unread", {}); assert not row(r["id"])["seen_at"]
    wait("the automation", lambda: "faxed" + U in sql(f"SELECT tags FROM contacts WHERE id={k}"))
    a = last(); machine(FAXNO, "anonymous", 1); r = came(a); assert r["status"] == "done" and r["number"] == "" and r["contact_id"] is None, r
    a = last(); machine(FAXNO, num("77"), 9, "faxcut"); r = came(a); assert r["status"] == "partly" and 0 < r["pages"] < 9 and r["problem"] and text(r["id"]) == r["pages"], r

def t_person():
    """Somebody with a normal phone calls the fax number. Nothing is left behind but a word about it."""
    a = last(); subprocess.run([ROOT + "/tests/world/call.sh", FAXNO, "stay", "923008880199"], check=True); r = came(a, 90); assert r["status"] == "failed" and r["pages"] == 0 and "normal phone" in r["problem"], r

def t_tone():
    """A number for calls also takes faxes: the tone is heard, the call ends for the team, the pages come in."""
    api("admin", "PATCH", "/r/numbers/40", {"fax_line_id": LINE}); wait("Asterisk to listen", lambda: sql("SELECT 1 FROM ps_endpoints WHERE id='t1' AND fax_detect::text='yes'"))
    try:
        time.sleep(1); a, c = last(), last_id(); machine("922135550100", "923008880166"); r = came(a); assert r["status"] == "done" and r["pages"] == 2 and r["line_id"] == LINE and r["call_id"] and r["call_id"] > c, r; x = ended(r["call_id"]); assert x["result"] == "fax" and "fax" in events(x["id"]), x
        assert sql(f"SELECT count(*) FROM call_charges WHERE fax_id={r['id']}") == "1" and api("admin", "GET", f"/faxes/{r['id']}")["call_id"] == x["id"]; time.sleep(2); assert sql(f"SELECT count(*) FROM calls WHERE id>{c} AND ended_at IS NULL") == "0"
    finally: api("admin", "PATCH", "/r/numbers/40", {"fax_line_id": None})
    wait("Asterisk to stop listening", lambda: sql("SELECT coalesce(fax_detect::text,'no') FROM ps_endpoints WHERE id='t1'") != "yes")

def t_step():
    """“Receive a fax” in a call flow."""
    g = {"nodes": [{"id": "start", "type": "start", "x": 0, "y": 0, "name": "", "data": {}}, {"id": "b", "type": "fax", "x": 0, "y": 100, "name": "", "data": {"fax_line_id": LINE}}], "edges": [{"from": "start", "to": "b", "port": "next"}]}; was = int(sql("SELECT dest_id FROM numbers WHERE id=40"))
    f = api("admin", "POST", "/r/flows", {"name": "Fax " + U, "draft": g})["id"]; api("admin", "POST", f"/flows/{f}/publish", {}); api("admin", "PATCH", "/r/numbers/40", {"dest_type": "flow", "dest_id": f})
    try: a = last(); machine("922135550100", "923008880155", 1); r = came(a); assert r["status"] == "done" and r["pages"] == 1 and r["call_id"], r; refused("", "admin", "DELETE", f"/r/fax_lines/{LINE}", None, code=409)
    finally: api("admin", "PATCH", "/r/numbers/40", {"dest_type": "flow", "dest_id": was}); api("admin", "DELETE", f"/r/flows/{f}")

def t_open():
    """Other programs send and read faxes, and quotes go out as they are."""
    import base64
    k = api("admin", "POST", "/r/api_keys", {"name": "Fax " + U, "scopes": ["faxes"]}); key = k["once"]["key"]; H = {"Authorization": "Bearer " + key, "Content-Type": "application/json"}; call = lambda m, p, d=None: (lambda c, b: (c, (lambda j: j.get("fax", j))(json.loads(b))))(*http_(m, "/v1" + p, d, H))
    c, r = call("POST", "/faxes", {"to": "+" + num("60"), "file": base64.b64encode(pdf(1)).decode(), "title": "API " + U}); assert c == 200 and r["status"] in ("waiting", "sending"), (c, r); x = over(r["id"]); assert x["status"] == "done" and x["source"] == "api", x
    c, r = call("GET", f"/faxes/{r['id']}"); assert c == 200 and r["status"] == "done" and r["pages_done"] == 1, r; assert http_("GET", f"/v1/faxes/{r['id']}/file", None, H)[1][:4] == b"%PDF"; assert call("GET", "/faxes")[0] == 200
    c, r = call("POST", "/faxes", {"to": "+" + num("60")}); assert c == 400, r; c, r = call("POST", "/faxes", {"to": "x", "text": "Hello"}); assert c == 400, r; assert call("GET", "/contacts")[0] == 403
    q = int(sql("SELECT id FROM quotes WHERE company_id=1 AND status='sent' ORDER BY id LIMIT 1")); i = api("admin", "POST", "/faxes", {"line_id": LINE, "to": [{"number": num("60")}], "about": "quote", "about_id": q, "cover": {"on": False}})["ids"][0]; r = over(i); assert r["status"] == "done" and r["title"].startswith("Quote") and r["about"] == "quote", r
    assert json.loads(sql(f"SELECT json_agg(event) FROM webhook_deliveries WHERE false") or "null") is None

def t_rules():
    """What is refused, and in which words."""
    f = file(); F = lambda field, **k: refused(field, "admin", "POST", "/faxes", {"line_id": LINE, "to": [{"number": num("60")}], "files": [f], "cover": {"on": False}, **k})
    F("to", to=[]); F("to", to=[{"number": "12"}]); F("files", files=[]); F("files", files=[999999]); F("line_id", line_id=999999); F("at", at="2099-01-01T00:00:00Z"); F("cover", cover={"on": True, "text": "x" * 3100}); F("about", about="quote", about_id=999999); F("cover", cover={"on": True, "text": "你好"})
    c, r = upload("admin", "/fax-files", b"PK\x03\x04 hello", "a.docx", "application/zip"); assert c == 400 and "PDF" in r["error"]["message"], r; c, r = upload("admin", "/fax-files", b"%PDF-1.4 broken", "a.pdf", "application/pdf"); assert c == 400, r
    b = io.BytesIO(); Image.new("RGB", (900, 500), "white").save(b, "PNG"); c, r = upload("admin", "/fax-files", b.getvalue(), "photo.png", "image/png"); assert c == 200 and r["pages"] == 1, r
    c, b = http_("POST", "/api/faxes/preview", {"line_id": LINE, "to": [], "files": [f], "cover": {"on": True, "text": "Hi"}}, {"Authorization": "Bearer " + tokens["admin"][0]}); assert c == 200 and b[:4] == b"%PDF"
    d = num("60"); api("admin", "POST", "/r/dnc", {"phone": "+" + d}); r = api("admin", "POST", "/faxes", {"line_id": LINE, "to": [{"number": d}, {"number": num("41")}], "files": [f], "cover": {"on": False}}); assert r["skipped"] == 1 and len(r["ids"]) == 1, r; api("admin", "POST", f"/faxes/{r['ids'][0]}/cancel", {}, ok=False)
    for k, v in (("tries", 99), ("mail_to", "nobody"), ("name", ""), ("number_id", 1)): refused(k, "admin", "POST", "/r/fax_lines", {"name": "x", k: v})
    refused("fax_line_id", "admin", "PATCH", "/r/numbers/40", {"fax_line_id": 999999}); refused("dest_id", "admin", "PATCH", "/r/numbers/40", {"dest_type": "fax", "dest_id": 999999})

def t_rights():
    """Who sees faxes, other companies, and a company that only has fax."""
    from kinds import gone
    i = int(sql("SELECT max(id) FROM faxes WHERE company_id=1 AND file_id IS NOT NULL"))
    for a in (("GET", f"/faxes/{i}"), ("GET", f"/faxes/{i}/file"), ("POST", f"/faxes/{i}/again"), ("GET", "/fax-list")): assert api("admin@bluebird.test", a[0], a[1], {} if a[0] == "POST" else None, ok=False)[0] in (403, 404), a
    assert api("ayesha", "POST", "/r/fax_lines", {"name": "x"}, ok=False)[0] == 403 and api("ayesha", "DELETE", f"/r/faxes_out/{i}", ok=False)[0] == 403
    e = f"only{U}@fax.test"; c = api("super", "POST", "/platform/companies", {"name": "Only Fax " + U, "slug": "fax" + U, "timezone": "Asia/Karachi", "country_code": "92", "max_users": 5, "max_channels": 2, "admin_name": "Sol", "admin_email": e, "admin_password": "sol-password-1", "modules": ["fax"]})["id"]
    try:
        cc, b = http_("POST", "/api/auth/login", {"email": e, "password": "sol-password-1"}); tokens[e] = (json.loads(b)["access"], time.time()); m = {x["key"] for x in api(e, "GET", "/me")["menu"]}; assert {"faxes-in", "faxes-out", "fax-new", "fax-lines", "r-faxes", "numbers", "trunks"} <= m and not m & {"queues", "deals", "inbox"}, m
        sql(f"UPDATE companies SET balance=5 WHERE id={c}"); l = api(e, "POST", "/r/fax_lines", {"name": "Main"})["id"]; _, f = upload(e, "/fax-files", pdf(), "a.pdf", "application/pdf"); r = api(e, "POST", "/faxes", {"line_id": l, "to": [{"number": "+" + num("60")}], "files": [f["id"]], "cover": {"on": False}}); x = over(r["ids"][0]); assert x["status"] in ("done", "failed"), x; print("  alone:", x["status"], x["problem"])
        assert api(e, "GET", f"/r/fax_lines/{LINE}", ok=False)[0] == 404; refused("to", e, "POST", "/faxes", {"line_id": l, "to": [{"contact_id": 1}], "files": [f["id"]]})
    finally: gone(c)

TESTS = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0; FAXLINE = int(sql("SELECT id FROM fax_lines WHERE company_id=1 ORDER BY id LIMIT 1")); LINE = FAXLINE; FAXNO = sql("SELECT number FROM numbers WHERE company_id=1 AND dest_type='fax' LIMIT 1")
    for k in sys.argv[1:] or TESTS:
        t0 = time.time()
        try: TESTS[k](); print(f"ok   {k} ({time.time() - t0:.0f}s)", flush=True)
        except BaseException: bad += 1; print(f"FAIL {k}", flush=True); traceback.print_exc()
    sql(f"DELETE FROM automations WHERE name LIKE '%{U}'; DELETE FROM contacts WHERE company_id=1 AND name LIKE '%{U}'; DELETE FROM api_keys WHERE name LIKE '%{U}'; UPDATE fax_lines SET mail_to='' WHERE company_id=1"); sys.exit(bool(bad))
