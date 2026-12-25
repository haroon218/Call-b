#!/usr/bin/env python3
"""The structure of the CRM: companies, pipelines, own fields, lost reasons, stuck deals, filters and saved views."""
import json, sys, time, urllib.parse
from live import api, sql, wait
from providers import refused
U = str(int(time.time()))[-6:]; ph = lambda n: "0302" + U + str(n)
def rows(res, w=None, who="admin", **q): return api(who, "GET", f"/r/{res}?" + urllib.parse.urlencode({"size": 200, **q, **({"w": json.dumps(w)} if w else {})}))["rows"]
def own(entity, name, kind="text", **d): return api("admin", "POST", "/r/custom_fields", {"entity": entity, "name": name, "kind": kind, **d})
def clean():
    for t, c in (("custom_fields", f"name LIKE '%{U}'"), ("deals", f"title LIKE '%{U}'"), ("contacts", f"phone LIKE '0302{U}%'"), ("organizations", f"name ILIKE '%{U}%'"), ("pipelines", f"name LIKE '%{U}'"), ("saved_views", f"name LIKE '%{U}%'"), ("automations", f"name LIKE '%{U}'"), ("tasks", f"title LIKE '%{U}%'")): sql(f"DELETE FROM {t} WHERE company_id=1 AND {c}")

def t_companies():
    a = api("admin", "POST", "/r/contacts", {"name": "Ali", "phone": ph(1), "organization": f"  Harbor   Foods {U} ", "city": "Lahore"}); b = api("ayesha", "POST", "/r/contacts", {"name": "Sara", "phone": ph(2), "organization": f"harbor foods {U}"})
    assert a["org_id"] and a["org_id"] == b["org_id"] and b["org_id_label"] == f"Harbor Foods {U}", (a, b)
    o = a["org_id"]; r = api("admin", "GET", f"/r/organizations/{o}"); assert r["people"] == 2 and r["city"] == "Lahore", r
    api("admin", "PATCH", f"/r/organizations/{o}", {"name": f"Harbor Group {U}", "website": "harbor.example"}); assert api("admin", "GET", f"/r/contacts/{b['id']}")["organization"] == f"Harbor Group {U}"
    refused("name", "admin", "POST", "/r/organizations", {"name": f"HARBOR group {U}"}); d = api("admin", "POST", "/r/deals", {"title": "Rice " + U, "contact_id": a["id"], "amount": 5000}); assert d["org_id"] == o, d
    api("admin", "POST", "/r/notes", {"contact_id": b["id"], "body": "Likes mornings"}); v = api("ayesha", "GET", f"/organizations/{o}/view"); assert len(v["people"]) == 2 and v["totals"]["open"] == 5000 and any(i["text"] == "Likes mornings" and i["contact"] == "Sara" for i in v["items"]), v
    r = api("admin", "POST", "/contacts/import", {"csv": f"n,p,firm\nZain,{ph(3)},HARBOR GROUP {U}\n", "map": {"name": "n", "phone": "p", "organization": "firm"}}); assert r["added"] == 1 and api("admin", "GET", f"/r/organizations/{o}")["people"] == 3
    api("admin", "DELETE", f"/r/organizations/{o}"); x = api("admin", "GET", f"/r/contacts/{a['id']}"); assert x["org_id"] is None and x["organization"] == "", x
    other = sql("SELECT id FROM users WHERE company_id<>1 AND company_id IS NOT NULL LIMIT 1")
    assert api("ayesha", "GET", "/organizations/999999999/view", ok=False)[0] == 404

def t_pipelines():
    p = api("admin", "POST", "/r/pipelines", {"name": "Renewals " + U})["id"]; st = {s["name"]: s for s in rows("stages", **{"f.pipeline_id": p})}; assert list(st) == ["New", "In talks", "Offer sent", "Won", "Lost"] and st["Won"]["chance"] == 100, st
    assert api("ayesha", "POST", "/r/pipelines", {"name": "x"}, ok=False)[0] == 403
    d = api("ayesha", "POST", "/r/deals", {"title": "Yearly " + U, "stage_id": st["New"]["id"], "amount": 900}); i = d["id"]; assert d["pipeline_id"] == p and not d["stuck"], d
    first = api("admin", "POST", "/r/deals", {"title": "Default " + U}); assert first["pipeline_id"] != p, "a deal without a stage goes into the first pipeline"
    refused("lost_reason_id", "ayesha", "PATCH", f"/r/deals/{i}", {"stage_id": st["Lost"]["id"]}); why = rows("lost_reasons")[0]
    x = api("ayesha", "PATCH", f"/r/deals/{i}", {"stage_id": st["Lost"]["id"], "lost_reason_id": why["id"], "lost_note": "Found it cheaper"}); assert x["lost_reason_id_label"] == why["name"] and x["closed_at"], x
    x = api("ayesha", "PATCH", f"/r/deals/{i}", {"stage_id": st["In talks"]["id"]}); assert x["lost_reason_id"] is None and not x["closed_at"] and not x["lost_note"], x
    api("admin", "PATCH", f"/r/pipelines/{p}", {"ask_reason": False}); api("ayesha", "PATCH", f"/r/deals/{i}", {"stage_id": st["Lost"]["id"]}); api("ayesha", "PATCH", f"/r/deals/{i}", {"stage_id": st["In talks"]["id"]})
    m = sql(f"SELECT count(*),count(user_id),count(from_stage) FROM deal_moves WHERE deal_id={i}"); assert m == "5|5|4", m
    # too long in a stage: a mark, a filter, and one event
    api("admin", "PATCH", f"/r/stages/{st['In talks']['id']}", {"stuck_days": 7}); api("admin", "POST", "/r/automations", {"name": "Stuck " + U, "event": "deal.stuck", "actions": [{"type": "create_task", "text": "Look after {{title}}, {{days}} days in {{stage}}", "minutes": 5}]})
    sql(f"UPDATE deals SET stage_since=now()-interval '9 days' WHERE id={i}"); assert [r["id"] for r in rows("deals", [{"f": "stuck"}, {"f": "title", "o": "has", "v": U}])] == [i] and i not in [r["id"] for r in rows("deals", [{"f": "stuck", "o": "not"}])]
    c, e = api("admin", "DELETE", f"/r/pipelines/{p}", ok=False); assert c == 409 and "1 deals" in e["error"]["message"], e
    c, e = api("admin", "DELETE", f"/r/stages/{st['In talks']['id']}", ok=False); assert c == 409, e
    r = api("admin", "GET", "/reports/sales?range=30d"); s = next(x for x in r["steps"] if x["pipeline"] == "Renewals " + U and x["name"] == "New"); assert s["came"] == 1 and any(x["pipeline"] == "Renewals " + U for x in r["stages"]) and "likely" in r["totals"], r

def t_fields():
    size = own("contacts", "Flat size " + U, "number", in_list=True); key = size["key"]; assert key == "flat_size_" + U, size
    how = own("contacts", "Heard from " + U, "choice", options=["Friend", "Google"], required=True)["key"]; many = own("contacts", "Interests " + U, "choices", options=["Rice", "Tea", "Oil"])["key"]; day = own("contacts", "Moves in " + U, "date")["key"]; yes = own("contacts", "Owns it " + U, "yes_no")["key"]; web = own("contacts", "Page " + U, "link")["key"]
    refused("options", "admin", "POST", "/r/custom_fields", {"entity": "deals", "name": "x" + U, "kind": "choice"}); assert api("ayesha", "POST", "/r/custom_fields", {"entity": "deals", "name": "x", "kind": "text"}, ok=False)[0] == 403
    c = {"name": "Nida", "phone": ph(4)}; refused("custom." + how, "admin", "POST", "/r/contacts", {**c, "custom": {key: 5}}); refused("custom." + key, "admin", "POST", "/r/contacts", {**c, "custom": {how: "Friend", key: "big"}}); refused("custom." + how, "admin", "POST", "/r/contacts", {**c, "custom": {how: "Radio"}}); refused("custom." + web, "admin", "POST", "/r/contacts", {**c, "custom": {how: "Friend", web: "javascript:alert(1)"}})
    a = api("admin", "POST", "/r/contacts", {**c, "custom": {how: "google", key: "1,250.5", many: ["tea", "Rice"], day: "2027-03-01", yes: "yes", web: "nida.example", "free": "stays"}}); assert a["custom"] == {how: "Google", key: 1250.5, many: ["Tea", "Rice"], day: "2027-03-01", yes: True, web: "https://nida.example", "free": "stays"}, a["custom"]
    b = api("admin", "POST", "/r/contacts", {"name": "Omar", "phone": ph(5), "custom": {how: "Friend", key: 90}}); ids = lambda *w: [r["id"] for r in rows("contacts", [{"f": f, "o": o, "v": v} for f, o, v in w] + [{"f": "phone", "o": "has", "v": U}])]; C = "custom."
    for w, want in (((key, "gt", 100), a), ((key, "lt", 100), b), ((key, "not", 90), a), ((many, "in", ["Tea"]), a), ((how, "not", ["Google"]), b), ((how, "in", ["google"]), a), ((day, "after", "2027-01-01"), a), ((yes, "is", True), a), ((day, "empty", None), b)):
        got = [i for i in ids((C + w[0], *w[1:])) if i in (a["id"], b["id"])]; assert got == [want["id"]], (w, got, a["id"], b["id"])
    assert [r["id"] for r in rows("contacts", [{"f": "phone", "o": "has", "v": U}], sort="-" + C + key)][:2] == [a["id"], b["id"]]
    api("admin", "POST", "/contacts/import", {"csv": f"n,p,Flat size {U},Color\nHina,{ph(6)},75,blue\n", "map": {"name": "n", "phone": "p"}}); x = rows("contacts", [{"f": "phone", "o": "is", "v": ph(6)}])[0]; assert x["custom"] == {key: 75, "Color": "blue"}, x
    s = api("ayesha", "GET", "/schema"); assert any(f["key"] == key and f["in_list"] for f in s["own"]); own("contacts", "Flat size " + U + " ", "text"); assert len({(f["entity"], f["key"]) for f in api("admin", "GET", "/schema")["own"]}) == len(api("admin", "GET", "/schema")["own"])

def t_filters():
    me = api("ayesha", "GET", "/me")["id"]; a = api("ayesha", "POST", "/r/contacts", {"name": "50% _off_ " + U, "phone": ph(7), "tags": ["vip"], "status": "qualified", "owner_id": me}); f = lambda *w, who="ayesha": [r["id"] for r in rows("contacts", [{"f": x, "o": o, "v": v} for x, o, v in w] + [{"f": "phone", "o": "has", "v": U}], who)]
    assert a["id"] in f(("name", "has", "50% _")) and not f(("name", "has", "50%__x")) and a["id"] in f(("owner_id", "in", ["me"])) and a["id"] not in f(("owner_id", "in", ["me"]), who="hamza") and a["id"] in f(("tags", "in", ["vip", "x"])) and a["id"] not in f(("tags", "not", ["vip"]))
    assert a["id"] in f(("created_at", "last", 0)) and a["id"] not in f(("created_at", "older", 1)) and a["id"] in f(("status", "in", ["new", "qualified"])) and a["id"] in f(("email", "empty", None)) and a["id"] not in f(("email", "set", None)) and a["id"] in f(("score", "lt", 100000))
    for w in ([{"f": "company_id", "o": "is", "v": 1}], [{"f": "name;drop", "o": "is", "v": 1}], [{"f": "custom.x' OR 1=1", "o": "is", "v": 1}], [{"f": "score", "o": "gt", "v": "1 OR 1=1"}], [{"f": "created_at", "o": "last", "v": "x"}], [{"f": "name", "o": "gt", "v": 1}], "x"):
        c, e = api("ayesha", "GET", "/r/contacts?" + urllib.parse.urlencode({"w": json.dumps(w)}), ok=False); assert c == 400 and e["error"]["code"] == "filter", (w, c, e)
    v = {"name": "My VIPs " + U, "filters": [{"f": "tags", "o": "in", "v": ["vip"]}], "columns": ["name", "phone"], "sort": "-score"}; i = api("ayesha", "POST", "/views/contacts", v)["id"]; see = lambda who: [x["name"] for x in api(who, "GET", "/views/contacts")]
    assert v["name"] in see("ayesha") and v["name"] not in see("hamza"); api("ayesha", "POST", "/views/contacts", {**v, "ID": i, "shared": True}); assert v["name"] in see("hamza"); assert api("hamza", "POST", "/views/contacts", {**v, "ID": i, "name": "Mine"}, ok=False)[0] == 403 and api("hamza", "DELETE", f"/views/contacts/{i}", ok=False)[0] == 404
    assert api("ayesha", "GET", "/views/audit_logs", ok=False)[0] == 403 and api("ayesha", "POST", "/views/contacts", {**v, "filters": [{"f": "nope", "o": "is", "v": 1}]}, ok=False)[0] == 400; api("admin", "DELETE", f"/views/contacts/{i}"); assert v["name"] not in see("ayesha")

if __name__ == "__main__":
    want = sys.argv[1:]; clean()
    try:
        for k, f in list(globals().items()):
            if k.startswith("t_") and (not want or k[2:] in want): t0 = time.time(); f(); print(f"ok   {k[2:]:12} {time.time()-t0:5.1f}s", flush=True)
    finally: clean()
