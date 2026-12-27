#!/usr/bin/env python3
"""Leads of other networks: the webhook of Google Ads, leads through tools with any names of fields, wrong keys, tests, the same lead twice, fields matched by hand, what happens with a lead, rights, companies without Meta.
Usage: python3 tests/networks.py [name ...]"""
import json, sys, time, traceback
from live import BASE, api, http_, sql, wait
from providers import refused
from points import Own
from outreach import U

class Net(Own):
    def net(s, kind="google", name="Ads", **k):
        n = s.do("POST", "/r/networks", {"kind": kind, "name": name, **k})["id"]; a = s.do("GET", f"/networks/{n}/address"); s.at = a["url"].split("/", 3)[3]; s.key = a["key"]; return n
    def send(s, d, key=None, **h): return post("/" + s.at, d, {**({"X-Key": key} if key else {}), **h})
    def leads(s, n): return json.loads(sql(f"SELECT coalesce(json_agg(l ORDER BY id),'[]') FROM ad_leads l WHERE network_id={n}"))
    def person(s, k): return json.loads(sql(f"SELECT row_to_json(k) FROM contacts k WHERE id={k}"))

def post(path, d, h={}, raw=None):
    import urllib.request, urllib.error
    r = urllib.request.Request(BASE + path, raw if raw is not None else json.dumps(d).encode(), {"Content-Type": "application/json", **h}, method="POST")
    try:
        with urllib.request.urlopen(r, timeout=15) as x: return x.status, json.loads(x.read() or b"{}")
    except urllib.error.HTTPError as e: return e.code, json.loads(e.read() or b"{}")

def google(key, lead="L1", **k):
    return {"lead_id": lead, "api_version": "1.0", "form_id": 40000001, "campaign_id": 123456, "gcl_id": "Cj0KTest" + lead, "google_key": key, "adgroup_id": 5, "creative_id": 77, "is_test": False,
            "user_column_data": [{"column_id": "FULL_NAME", "string_value": "Sara Malik", "column_name": "Full Name"}, {"column_id": "PHONE_NUMBER", "string_value": "+923004440001", "column_name": "User Phone"},
                                 {"column_id": "EMAIL", "string_value": f"sara{U}@example.com", "column_name": "User Email"}, {"column_id": "CITY", "string_value": "Lahore", "column_name": "City"}, {"column_id": "which_size", "string_value": "3 seats", "column_name": "Which size?"}], **k}

def t_google():
    with Net("outreach", "crm") as c:
        n = c.net(tags=["sofa"]); assert c.at.startswith("hooks/leads/") and len(c.key) >= 20, c.at
        assert len(c.key) <= 50, "Google takes 50 letters at most"
        assert c.send(google(c.key)) == (200, {"ok": True, "new": True})
        assert c.send(google(c.key)) == (200, {"ok": True, "new": False}), "the same lead twice"
        l = c.leads(n); assert len(l) == 1, l; l = l[0]
        assert (l["external_id"], l["form"], l["campaign"], l["ad"], l["click"], l["name"], l["problem"]) == ("L1", "40000001", "123456", "77", "Cj0KTestL1", "Sara Malik", ""), l
        assert l["answers"].get("Which size?") == "3 seats", l["answers"]; assert not any("key" in k or k in ("api_version", "is_test") for k in l["answers"]), l["answers"]
        assert c.key not in json.dumps(l), "the key is not kept with the lead"
        k = c.person(l["contact_id"]); assert (k["name"], k["city"], k["source"]) == ("Sara Malik", "Lahore", "leadads") and set(k["tags"]) == {"lead-ad", "google", "sofa"}, k
        r = c.do("GET", "/r/ad_leads")["rows"][0]; assert (r["origin"], r["network"]) == ("Ads", "google"), r
        r = c.do("GET", "/r/networks")["rows"][0]; assert r["leads"] == 1 and r["month"] == 1 and r["last_at"] and not r["problem"], r; assert "key_enc" not in r and c.key not in json.dumps(r)
        # the same person again is one contact with two leads
        assert c.send(google(c.key, "L2"))[1]["new"]; assert len({x["contact_id"] for x in c.leads(n)}) == 1

def t_test():
    with Net("outreach") as c:
        n = c.net(); s, b = c.send(google(c.key, is_test=True)); assert s == 200 and "No contact" in b["note"], b
        s, b = c.send({("Google_key" if k == "google_key" else k): v for k, v in google(c.key, is_test=True).items()}); assert s == 200 and "No contact" in b["note"], ("the samples of Google write it this way", b)
        assert c.leads(n) == [] and sql(f"SELECT count(*) FROM contacts WHERE company_id={c.id}") == "0"; assert c.do("GET", "/r/networks")["rows"][0]["tested_at"]

def t_keys():
    with Net("outreach") as c:
        n = c.net(); assert c.send(google("wrong"))[0] == 403; assert c.send({"name": "A", "phone": "03001234567"})[0] == 403; assert "wrong key" in c.do("GET", "/r/networks")["rows"][0]["problem"]
        old = c.key; c.do("POST", f"/networks/{n}/key", {}); c.key = c.do("GET", f"/networks/{n}/address")["key"]; assert c.key != old and c.send(google(old))[0] == 403 and c.send(google(c.key))[0] == 200
        assert c.do("GET", "/r/networks")["rows"][0]["problem"] == "", "a good lead clears it"
        assert post("/hooks/leads/none", {})[0] == 404; assert post("/" + c.at, None, raw=b"not json")[0] == 400; assert c.send([1], c.key)[0] == 400; assert post("/" + c.at, None, raw=b"x" * 300000)[0] == 413
        c.do("PATCH", f"/r/networks/{n}", {"enabled": False}); assert c.send(google(c.key, "L9"))[0] == 403
        c.do("PATCH", f"/r/networks/{n}", {"enabled": True}); api("super", "PATCH", f"/r/companies/{c.id}", {"status": "suspended"}); assert c.send(google(c.key, "L9"))[0] == 403; assert len(c.leads(n)) == 1

def t_tools():
    """What Make, Zapier and others send: any shape."""
    with Net("outreach") as c:
        n = c.net("tiktok", "TikTok"); X = lambda d, **h: c.send(d, c.key, **h)
        assert X({"lead": {"Full Name": "Omar Sheikh", "Phone": "0300 555 0101", "ttclid": "E.C.P.1"}, "campaign_name": "Beds", "create_time": 1766000000, "lead_id": 991})[0] == 200
        l = c.leads(n)[-1]; assert (l["external_id"], l["name"], l["campaign"], l["click"]) == ("991", "Omar Sheikh", "Beds", "E.C.P.1") and l["filled_at"].startswith("2025-12-17"), l
        assert X({"id": "li-1", "answers": [{"question": "First name", "answer": "Hina"}, {"question": "Last name", "answer": "Baig"}, {"question": "Work email", "answer": f"hina{U}@example.com"}, {"question": "Budget", "answer": ["10k", "20k"]}]})[0] == 200
        l = c.leads(n)[-1]; assert (l["name"], l["email"]) == ("Hina Baig", f"hina{U}@example.com") and l["answers"] == {"Budget": "10k, 20k"}, l
        # both emails: the private one counts, and the form of a website
        assert X({"id": "x3", "work_email": f"w{U}@example.com", "email": f"p{U}@example.com"})[0] == 200; assert c.leads(n)[-1]["email"] == f"p{U}@example.com"
        s, b = post("/" + c.at, None, {"Authorization": "Bearer " + c.key, "Content-Type": "application/x-www-form-urlencoded"}, raw=f"name=Ali+Raza&phone=03005550102".encode()); assert s == 200, b
        a = c.leads(n)[-1]; assert a["name"] == "Ali Raza" and a["external_id"].startswith("h")
        assert X({"name": "Nobody"})[0] == 200, "it is kept, so that nobody loses it"; l = c.leads(n)[-1]; assert "phone number or an email" in l["problem"] and not l["contact_id"], l
        assert "phone number" in c.do("GET", "/r/networks")["rows"][0]["problem"]

def t_names():
    with Net("outreach", "crm") as c:
        n = c.net("other", "Fair"); assert c.send({"id": "1", "Ihr Name": "Uwe", "Handy": "+4915112345678", "Notiz": "x"}, c.key)[0] == 200; assert c.leads(n)[0]["problem"], "nobody knows Handy yet"
        r = c.do("GET", f"/networks/{n}/names"); assert {x["name"] for x in r["rows"]} == {"Ihr Name", "Handy", "Notiz"} and r["names"] == {}, r
        refused("names", c.me, "PUT", f"/networks/{n}/names", {"names": {"Handy": "salary"}}); c.do("PUT", f"/networks/{n}/names", {"names": {"Ihr Name": "full_name", "Handy": "phone_number", "Notiz": "skip"}})
        assert c.send({"id": "2", "Ihr Name": "Uwe Klein", "Handy": "+4915112345678", "Notiz": "x"}, c.key)[0] == 200; l = c.leads(n)[1]; assert (l["name"], l["problem"], l["answers"]) == ("Uwe Klein", "", {}), l
        assert c.person(l["contact_id"])["tags"] == ["lead-ad"], "no tag for something else"

def t_then():
    """The owner, an automation, the list of a customer who is joined."""
    with Net("outreach", "crm") as c:
        me = int(sql(f"SELECT id FROM users WHERE company_id={c.id} ORDER BY id LIMIT 1")); n = c.net("linkedin", "LinkedIn", owner_id=me); assert c.send({"id": "a", "name": "Ayaz", "phone": "03007770001"}, c.key)[0] == 200
        l = c.leads(n)[0]; assert c.person(l["contact_id"])["owner_id"] == me; assert sql(f"SELECT count(*) FROM ad_results WHERE company_id={c.id}") == "0"
        k = c.one("Keeper"); c.do("POST", "/contacts/merge", {"keep": k, "drop": l["contact_id"]}); assert c.leads(n)[0]["contact_id"] == k
        c.do("DELETE", f"/r/networks/{n}"); assert c.leads(n) == [] and c.person(k)

def t_rights():
    with Net("outreach") as c, Net("robocall") as d:
        n = c.net(); assert api("zara", "GET", f"/networks/{n}/address", ok=False)[0] in (403, 404); assert api("admin", "GET", f"/networks/{n}/address", ok=False)[0] == 404, "another company"
        assert api("admin", "PUT", f"/networks/{n}/names", {"names": {}}, ok=False)[0] == 404; assert d.do("GET", "/r/networks", ok=False)[0] in (403, 404)
        keys = lambda x: {m["key"] for m in x.do("GET", "/me")["menu"]}; assert {"networks", "ad-leads"} <= keys(c) and "ads" not in keys(c), "marketing without Meta has it"; assert "networks" not in keys(d)
        refused("name", c.me, "POST", "/r/networks", {"kind": "google", "name": ""}); refused("kind", c.me, "POST", "/r/networks", {"kind": "myspace", "name": "x"})

if __name__ == "__main__":
    T = {k[2:]: v for k, v in list(globals().items()) if k.startswith("t_")}; bad = 0
    for k in sys.argv[1:] or T:
        a = time.time()
        try: T[k](); print("PASS", k, f"{time.time()-a:.0f}s", flush=True)
        except Exception: bad = 1; print("FAIL", k); traceback.print_exc()
    sys.exit(bad)
