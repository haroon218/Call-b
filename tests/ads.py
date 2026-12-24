#!/usr/bin/env python3
"""Ads from our screen, audiences, lead forms, rules and results for Meta, against the stand-in Graph API."""
import datetime, hashlib, json, sys, time, uuid
from live import api, http_, sql, wait
from meta import hook, mock, last, wa, acc
from chat import U, ext, PNG, upload
from whatsapp import phone
AD, PG, WA, IG = (int(acc[c][0]) for c in ("ads", "facebook", "whatsapp", "instagram"))
def calls(path, n=0): return [x for x in mock("/_log")[n:] if x["path"].endswith(path) and x["method"] == "POST"]
def pic(): return upload("admin", "/files", PNG, "ad.png", "image/png")[1]["id"]
def ad(ok=True, **k):
    return api("admin", "POST", f"/ads/accounts/{AD}/ads", {"name": "Ad " + U, "goal": "whatsapp", "page_id": PG, "whatsapp_id": WA, "daily_budget": 1200, "audience": {"countries": ["PK"], "age_from": 25, "age_to": 50}, "text": "New sofas in the showroom", "title": "See them", "files": [F], **k}, ok=ok)
api("admin", "GET", "/me"); F = pic()

def t_build():
    n = len(mock("/_log")); r = ad(instagram_id=IG, hello="Hi! Which sofa do you like?", first_word="Hello, I saw the sofas", audience={"cities": [{"key": "1700", "name": "Lahore", "radius": 5}], "interests": [{"key": "6003", "name": "Furniture"}], "gender": "women", "age_from": 25, "age_to": 50, "wider": True})
    assert r["id"] and not r["warning"]; c = calls("campaigns", n)[0]["body"]; s = calls("adsets", n)[0]["body"]; a = calls("adcreatives", n)[0]["body"]["object_story_spec"]
    assert c["status"] == "PAUSED" and c["daily_budget"] == 120000 and c["objective"] == "OUTCOME_ENGAGEMENT", c
    assert s["promoted_object"]["whatsapp_phone_number"] == "922135550100" and s["targeting"]["age_max"] == 65 and s["targeting"]["age_range"] == [25, 50] and s["targeting"]["genders"] == [2] and s["targeting"]["geo_locations"]["cities"][0]["radius"] == 17, s
    assert a["instagram_user_id"] == "4000001" and a["link_data"]["call_to_action"]["type"] == "WHATSAPP_MESSAGE" and "I saw the sofas" in a["link_data"]["page_welcome_message"], a
    d = api("admin", "GET", f"/ads/campaigns/{r['id']}"); assert len(d["ads"]) == 1 and len(d["adsets"]) == 1; item = d["ads"][0]["id"]
    api("admin", "POST", f"/ads/campaigns/{r['id']}/items/{item}", {"status": "PAUSED"}); assert api("admin", "GET", f"/ads/campaigns/{r['id']}")["ads"][0]["status"] == "PAUSED"
    assert api("admin", "POST", f"/ads/campaigns/{r['id']}/items/901", {"status": "PAUSED"}, ok=False)[0] == 404, "an ad of another campaign"
    n = len(mock("/_log")); r = ad(goal="traffic", link="https://northwind.example.com/x", button="SHOP_NOW", files=[F, pic()], start=True, audience={"countries": ["DE"]}, payer="Northwind GmbH"); assert len(calls("adcreatives", n)[0]["body"]["object_story_spec"]["link_data"]["child_attachments"]) == 2 and calls("adsets", n)[0]["body"]["dsa_payor"] == "Northwind GmbH"
    assert sql(f"SELECT status FROM ad_campaigns WHERE id={r['id']}") == "ACTIVE"
    before = sql("SELECT count(*) FROM ad_campaigns WHERE company_id=1"); st, e = ad(ok=False, text="FORBIDDEN words"); assert st == 502 and "not allowed" in str(e); x = mock("/_log")[-1]; assert x["method"] == "DELETE", "nothing half-finished stays at Meta"
    for k in ({"goal": "x"}, {"text": ""}, {"files": []}, {"daily_budget": 0}, {"audience": {}}, {"audience": {"countries": ["pk"]}}, {"goal": "leads", "form_id": 999999}, {"goal": "traffic", "link": "javascript:1"}, {"whatsapp_id": 999999}, {"page_id": WA}, {"files": [999999]}, {"audience": {"countries": ["PK"], "age_from": 13}}, {"audience": {"countries": ["PK"], "include": [999999]}}):
        c, e = ad(ok=False, **k); assert c == 400, (k, c, e)
    assert api("bilal", "POST", f"/ads/accounts/{AD}/ads", {}, ok=False)[0] == 403
    assert api("admin", "GET", f"/ads/accounts/{AD}/search?kind=city&q=laho")["rows"][0]["about"] == "Punjab, Pakistan" and api("admin", "GET", f"/ads/accounts/{AD}/search?kind=interest&q=furn")["rows"][0]["key"] == "6003"
    e = api("admin", "POST", f"/ads/accounts/{AD}/estimate", {"goal": "whatsapp", "audience": {"countries": ["PK"]}}); assert e["ready"] and e["to"] > e["from"] > 1000

def t_audiences():
    p = phone(); t = "aud" + U; c = api("admin", "POST", "/r/contacts", {"name": "Audience " + U, "phone": "+" + p, "email": "Mixed." + U + "@Example.com ", "tags": [t]})["id"]; q = phone(); off = api("admin", "POST", "/r/contacts", {"name": "Off " + U, "phone": "+" + q, "tags": [t]})["id"]; sql(f"UPDATE contacts SET marketing_off_at=now() WHERE id={off}")
    g = api("admin", "POST", "/r/segments", {"name": t, "match": "all", "rules": [{"field": "tag", "op": "is", "value": t}]})["id"]; n = len(mock("/_log"))
    a = api("admin", "POST", "/r/ad_audiences", {"account_id": AD, "name": t, "kind": "group", "segment_id": g})["id"]; st = lambda i=a: sql(f"SELECT state FROM ad_audiences WHERE id={i}"); wait("the audience", lambda: st() == "filling", 15)
    d = calls("/users", n)[0]["body"]; h = lambda x: hashlib.sha256(x.encode()).hexdigest(); assert d["payload"]["data"] == [[h(p), h(f"mixed.{U}@example.com")]] and d["session"]["last_batch_flag"] is True, d
    api("admin", "POST", f"/ads/accounts/{AD}/audiences"); assert st() == "ready" and int(sql(f"SELECT size_from FROM ad_audiences WHERE id={a}")) == 1000
    api("admin", "POST", "/r/contacts", {"name": "Second " + U, "phone": "+" + phone(), "tags": [t]}); sql(f"UPDATE ad_audiences SET sent_at=now()-interval '2 days' WHERE id={a}"); wait("the daily change", lambda: sql(f"SELECT people FROM ad_audiences WHERE id={a}") == "2", 15); assert calls("/usersreplace", n)
    l = api("admin", "POST", "/r/ad_audiences", {"account_id": AD, "name": t + " like", "kind": "similar", "origin_id": a, "country": "PK", "share": 2})["id"]; wait("the similar audience", lambda: st(l) == "filling", 15); assert json.loads(last("customaudiences")["body"]["lookalike_spec"])["ratio"] == .02
    n = len(mock("/_log")); ad(audience={"countries": ["PK"], "include": [l], "exclude": [a]}); x = calls("adsets", n)[0]["body"]["targeting"]; assert len(x["custom_audiences"]) == len(x["excluded_custom_audiences"]) == 1
    for b in ({"kind": "group"}, {"kind": "similar", "origin_id": l, "country": "PK"}, {"kind": "similar", "origin_id": a, "country": "pakistan"}, {"kind": "other"}, {"kind": "group", "segment_id": g, "account_id": WA}): assert api("admin", "POST", "/r/ad_audiences", {"account_id": AD, "name": "x", **b}, ok=False)[0] == 400, b
    sql(f"UPDATE segments SET rules='[{{\"field\":\"tag\",\"op\":\"is\",\"value\":\"nobody-{U}\"}}]' WHERE id={g}"); api("admin", "POST", f"/ads/audiences/{a}/send"); wait("the problem", lambda: st() == "failed", 15); assert "Nobody" in sql(f"SELECT problem FROM ad_audiences WHERE id={a}")
    api("admin", "DELETE", f"/r/ad_audiences/{l}"); assert mock("/_log")[-1]["method"] == "DELETE"; api("admin", "DELETE", f"/r/ad_audiences/{a}")

def t_forms():
    qs = [{"type": "FULL_NAME"}, {"type": "PHONE"}, {"type": "CUSTOM", "label": "Which room?", "options": ["Living room", "Bedroom"]}]; b = {"account_id": PG, "name": "Form " + U, "questions": qs, "privacy_url": "https://northwind.example.com/p", "website": "https://northwind.example.com", "tags": ["form" + U]}
    for k in ({"questions": []}, {"questions": [{"type": "CITY"}]}, {"questions": [{"type": "PHONE"}, {"type": "PHONE"}]}, {"questions": [{"type": "PHONE"}, {"type": "CUSTOM", "label": ""}]}, {"privacy_url": "http://x"}, {"account_id": WA}): assert api("admin", "POST", "/r/lead_forms", {**b, **k}, ok=False)[0] == 400, k
    f = api("admin", "POST", "/r/lead_forms", b)["id"]; assert ad(ok=False, goal="leads", form_id=f)[0] == 400, "not published yet"
    api("admin", "POST", f"/ads/forms/{f}/publish"); x = last("leadgen_forms")["body"]; assert x["questions"][2] == {"type": "CUSTOM", "key": "q3", "label": "Which room?", "options": [{"key": "a1", "value": "Living room"}, {"key": "a2", "value": "Bedroom"}]}, x
    assert api("admin", "POST", f"/ads/forms/{f}/publish", ok=False)[0] == 409; n = len(mock("/_log")); ad(goal="leads", form_id=f, button="GET_QUOTE"); assert calls("adcreatives", n)[0]["body"]["object_story_spec"]["link_data"]["call_to_action"]["value"]["lead_gen_form_id"] == sql(f"SELECT external_id FROM lead_forms WHERE id={f}")
    sql("DELETE FROM ad_leads WHERE external_id IN ('555001','555002'); DELETE FROM contacts WHERE phone_norm IN ('923007770001','923007770002')"); lead = lambda: hook("facebook", {"object": "page", "entry": [{"id": "3000001", "changes": [{"field": "leadgen", "value": {"leadgen_id": 555001, "form_id": 66, "page_id": 3000001}}]}]}); assert lead() == 200 and lead() == 200
    assert sql("SELECT count(*) FROM ad_leads WHERE external_id='555001'") == "1" and sql("SELECT tags FROM contacts WHERE phone_norm='923007770001'").count("sofa") == 1, "the tag of the form"
    r = api("admin", "POST", f"/ads/pages/{PG}/forms"); assert r["leads"] == 1 and r["forms"] >= 2, r; assert api("admin", "POST", f"/ads/pages/{PG}/forms")["leads"] == 0
    x = api("admin", "GET", "/r/ad_leads?q=Late")["rows"][0]; assert x["form_name"] == "Sofa offer" and x["answers"]["sofa_size"] == "2 seats" and x["stage"] == "new" and not x["answered_at"], x
    assert api("admin", "DELETE", f"/r/lead_forms/{f}", ok=False)[0] == 409; api("admin", "POST", f"/ads/forms/{f}/close"); api("admin", "DELETE", f"/r/lead_forms/{f}")

def t_rules():
    r = ad(start=True)["id"]; sql(f"INSERT INTO ad_insights(company_id,ad_campaign_id,day,impressions,clicks,spend,leads) VALUES(1,{r},current_date,9000,40,3000,1)")
    rule = lambda **k: api("admin", "POST", "/r/ad_rules", {"name": "R" + U, "ad_campaign_id": r, "metric": "cost", "op": "more", "value": 1000, "days": 3, "min_spend": 500, "action": "pause", **k})["id"]
    assert api("admin", "POST", "/r/ad_rules", {"name": "x", "metric": "cost", "op": "less", "value": 1, "action": "raise"}, ok=False)[0] == 400, "a limit is needed"
    hi = rule(metric="ctr", op="less", value=1, action="raise", percent=50, budget_limit=1500); quiet = rule(value=99999); run = lambda: api("admin", "POST", f"/ads/accounts/{AD}/sync")
    # rules run after the hourly sync; tests ask for them through the same path
    run(); wait("the budget", lambda: sql(f"SELECT daily_budget::int FROM ad_campaigns WHERE id={r}") == "1500", 10); x = api("admin", "GET", f"/r/ad_rules/{hi}")["runs"]; assert "from 1200 to 1500 PKR" in x[0]["text"], x
    p = rule(); run(); wait("the pause", lambda: sql(f"SELECT status FROM ad_campaigns WHERE id={r}") == "PAUSED", 10); assert "One result costs 3000 PKR" in api("admin", "GET", f"/r/ad_rules/{p}")["runs"][0]["text"]
    run(); assert sql(f"SELECT count(*) FROM ad_rule_runs WHERE rule_id IN ({hi},{p},{quiet})") == "2", "once a day, and only when it is true"; sql(f"DELETE FROM ad_rules WHERE name='R{U}'")

def t_results():
    for a in (WA, PG): api("admin", "POST", f"/ads/results/{a}", {"on": True})
    assert sql(f"SELECT dataset_id FROM meta_accounts WHERE id={WA}") == "772000001"
    p = phone(); hook("whatsapp", wa({"messages": [{"from": p, "id": ext(), "type": "text", "text": {"body": "From ad"}, "referral": {"source_type": "ad", "source_id": "921", "headline": "Lamps", "ctwa_clid": "clid" + U}}]})); k = sql(f"SELECT contact_id FROM conversations WHERE peer_id='{p}'"); other = phone(); hook("whatsapp", wa({"messages": [{"from": other, "id": ext(), "type": "text", "text": {"body": "No ad"}}]})); o = sql(f"SELECT contact_id FROM conversations WHERE peer_id='{other}'")
    n = len(mock("/_log"))
    for c in (k, o): api("admin", "PATCH", f"/r/contacts/{c}", {"status": "customer"}); sql(f"INSERT INTO chat_orders(company_id,contact_id,amount,currency) VALUES(1,{c},18500,'PKR')")
    lead = sql("SELECT contact_id FROM ad_leads WHERE external_id='555001'"); wait("the results", lambda: sql(f"SELECT count(*) FROM ad_results WHERE contact_id={k} AND status='sent'") == "2", 45)
    e = [x for c in calls("events", n) for x in c["body"]["data"]]; mine = [x for x in e if x["user_data"].get("ctwa_clid") == "clid" + U]; assert {x["event_name"] for x in mine} == {"LeadSubmitted", "Purchase"} and next(x for x in mine if x["event_name"] == "Purchase")["custom_data"] == {"currency": "PKR", "value": 18500}, mine
    assert sql(f"SELECT count(*) FROM ad_results WHERE contact_id={o}") == "0", "people who did not come from an ad are never reported"
    assert any(x["user_data"].get("lead_id") == "555001" and x["event_name"] == "new" for c in calls("events") for x in c["body"]["data"]), "each step of a lead"
    d = api("admin", "GET", "/reports/ads?range=30d"); row = next(x for x in d["rows"] if x["name"].startswith("Retarget") or x["name"].startswith("Click to")); assert d["totals"]["spend"] > 0 and any(x["amount"] >= 18500 for x in d["rows"]) and len(d["series"]) == 30, d["rows"]
    for a in (WA, PG): api("admin", "POST", f"/ads/results/{a}", {"on": False})

def t_write():
    r = api("admin", "POST", "/ads/write", {"about": "Sofas with free delivery in Lahore", "tone": "friendly"}); assert len(r["versions"]) == 3 and "Sofas" in r["versions"][0]["text"], r
    assert api("admin", "POST", "/ads/write", {"about": ""}, ok=False)[0] == 400 and api("ayesha", "POST", "/ads/write", {"about": "x"}, ok=False)[0] == 403

if __name__ == "__main__":
    bad = 0; sql("UPDATE ai_agents SET enabled=false WHERE company_id=1")
    try:
        for k, f in [(k, f) for k, f in list(globals().items()) if k.startswith("t_") and (len(sys.argv) < 2 or k[2:] in sys.argv[1:])]:
            try: f(); print("PASS", k[2:], flush=True)
            except Exception as e: bad += 1; print("FAIL", k[2:], type(e).__name__, str(e)[:700], flush=True)
    finally: sql("UPDATE ai_agents SET enabled=true WHERE company_id=1")
    sys.exit(bad > 0)
