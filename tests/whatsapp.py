#!/usr/bin/env python3
"""WhatsApp numbers, opt-outs, usernames, links, rich templates, forms and the catalogue, against the stand-in Graph API."""
import json, re, sys, time, urllib.request
from live import api, http_, sql, wait
from meta import hook, mock, last, wa, conv
import chat
from chat import U, N, A, PNG, write, msgs, upload, ext
seq = [40]
def phone(): seq[0] += 1; return f"93{N}{seq[0]:02d}"
def event(field, value): assert hook("whatsapp", {"object": "whatsapp_business_account", "entry": [{"id": "2000001", "changes": [{"field": field, "value": value}]}]}) == 200
def con(c): return json.loads(sql(f"SELECT row_to_json(k) FROM contacts k JOIN conversations v ON v.contact_id=k.id WHERE v.id={c}"))
def picture(): return upload("admin", "/files", PNG, "shop.png", "image/png")[1]["id"]
def template(name, approve=True, **t):
    i = api("admin", "POST", "/r/wa_templates", {"account_id": A["whatsapp"], "name": f"{name}_{U}", "language": "en_US", "category": "MARKETING", "body": "Hello there", **t})["id"]
    if approve: api("admin", "POST", f"/meta/templates/{i}/submit"); sql(f"UPDATE wa_templates SET status='APPROVED' WHERE id={i}")
    return i
def send(to, t, **k): return api("admin", "POST", "/inbox/start", {"template_id": t, "phone": "+" + to, "vars": [], **k}, ok=False)

def t_opt_out():
    p = phone(); c = write(p, "Hello"); t = template("offer"); util = template("news", category="UTILITY")
    write(p, "STOP"); assert con(c)["marketing_off_by"] == "customer" and "START" in msgs(c)[-1]["body"]
    assert api("admin", "GET", f"/inbox/{c}")["conversation"]["no_offers"] is True
    code, r = send(p, t); assert code >= 400 and "offers" in json.dumps(r), r
    r = send(p, util); assert r[0] == 200, r
    b = api("admin", "POST", "/r/wa_broadcasts", {"name": U + " sale", "account_id": A["whatsapp"], "template_id": t, "vars": []})["id"]
    q = phone(); assert api("admin", "POST", f"/meta/broadcasts/{b}/recipients", {"phones": f"+{p}\n+{q}"})["added"] == 1, "left out of broadcasts"
    write(p, "start"); assert con(c)["marketing_off_at"] is None and con(c)["marketing_on_from"] == "customer" and send(p, t)[0] == 200
    write(p, "start"); assert not msgs(c)[-1]["direction"] == "out", "start without a stop is a normal word"
    event("user_preferences", {"metadata": {"phone_number_id": "1000001"}, "user_preferences": [{"wa_id": p, "category": "marketing_messages", "value": "stop"}]}); assert con(c)["marketing_off_by"] == "meta"
    k = con(c)["id"]; assert api("ayesha", "PUT", f"/contacts/{k}/marketing", {"on": True}, ok=False)[0] == 400, "needs a source"
    api("ayesha", "PUT", f"/contacts/{k}/marketing", {"on": True, "from": "Shop form"}); assert con(c)["marketing_on_from"] == "Shop form"
    mock("/_fail", {"code": 131050, "times": 1}); assert send(p, t)[0] >= 400 and con(c)["marketing_off_by"] == "meta"
    o = api("admin", "GET", "/meta/opt-outs?q=" + p); assert len(o["rows"]) == 1 and o["totals"]["off"] >= 1
    assert api("ayesha", "GET", "/meta/opt-outs", ok=False)[0] == 403

def t_username():
    user = "PK." + N + "9"
    def say(text, p=None):
        m = {"id": ext(), "from_user_id": user, "type": "text", "text": {"body": text}}; k = {"user_id": user, "profile": {"name": "Rida K", "username": "rida.k"}}
        if p: m["from"] = p; k["wa_id"] = p
        assert hook("whatsapp", wa({"contacts": [k], "messages": [m]})) == 200
    say("Hi, no number"); c = conv(user); assert con(c)["wa_user_id"] == user and con(c)["phone_norm"] == ""
    api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "Hello Rida"}); b = last("1000001/messages")["body"]; assert b["recipient"] == user and "to" not in b
    p = phone(); say("Now with number", p); assert conv(p) == c and len(msgs(c)) == 3 and con(c)["phone_norm"] == p, "one conversation"
    say("Hidden again"); assert len(msgs(c)) == 4
    q = phone(); assert hook("whatsapp", wa({"messages": [{"from": p, "id": ext(), "type": "system", "system": {"type": "user_changed_number", "wa_id": q, "body": "changed"}}]})) == 200; assert conv(q) == c

def t_number():
    a = A["whatsapp"]; api("admin", "POST", f"/meta/accounts/{a}/check"); r = next(x for x in api("admin", "GET", "/meta/numbers")["rows"] if x["id"] == a); assert r["info"]["quality_rating"] == "GREEN" and r["info_at"]
    f = api("admin", "GET", f"/meta/accounts/{a}/profile"); assert f["vertical"] == "RETAIL"
    api("admin", "PUT", f"/meta/accounts/{a}/profile", {**f, "about": "Open daily", "file_id": picture()}); assert last("whatsapp_business_profile")["body"]["profile_picture_handle"].startswith("4::") and api("admin", "GET", f"/meta/accounts/{a}/profile")["about"] == "Open daily"
    api("admin", "PUT", f"/meta/accounts/{a}/profile", {**f, "about": "Furniture made to last"})
    assert api("admin", "PUT", f"/meta/accounts/{a}/profile", {**f, "about": "x" * 140}, ok=False)[0] == 400
    sql(f"UPDATE meta_accounts SET info='{{}}' WHERE id={a}"); event("phone_number_quality_update", {"display_phone_number": "922135550100", "event": "DOWNGRADE", "current_limit": "TIER_1K"}); assert "GREEN" in sql(f"SELECT info FROM meta_accounts WHERE id={a}")
    p = phone(); c = write(p, "Price?"); api("ayesha", "POST", f"/inbox/{c}/messages", {"text": "100"}); m = sql(f"SELECT external_id FROM messages WHERE conversation_id={c} AND direction='out'")
    st = lambda **k: hook("whatsapp", wa({"statuses": [{"id": m, "recipient_id": p, **k}]}))
    st(status="delivered", pricing={"billable": True, "category": "service", "type": "regular"}); assert sql(f"SELECT price_kind||billable FROM messages WHERE external_id='{m}'") == "servicetrue"
    api("admin", "PUT", f"/meta/accounts/{a}/rates", {"rates": {"service": 0.01, "marketing": 0.05}, "currency": "USD"}); mo = next(x for x in api("admin", "GET", "/meta/numbers")["rows"] if x["id"] == a)["month"]; s = next(x for x in mo if x["kind"] == "service"); assert s["paid"] >= 1 and s["cost"] >= .01, s
    api("ayesha", "PUT", f"/inbox/{c}/block", {"on": True}); n = len(msgs(c)); write(p, "Buy my spam"); assert len(msgs(c)) == n and last("block_users")["body"]["block_users"] == [{"user": p}]
    api("ayesha", "PUT", f"/inbox/{c}/block", {"on": False}); write(p, "Sorry"); assert len(msgs(c)) == n + 1

def t_links():
    l = api("admin", "POST", "/r/chat_links", {"name": U + " window", "account_id": A["whatsapp"], "text": "Hi, tell me about the window offer " + U})["id"]; r = api("admin", "GET", f"/r/chat_links/{l}")
    class No(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, *a): return None
    def go(code, ua="Mozilla/5.0"):
        try: urllib.request.build_opener(No, urllib.request.ProxyHandler({})).open(urllib.request.Request("http://localhost:8080/l/" + code, headers={"User-Agent": ua}))
        except urllib.error.HTTPError as e: return e.code, e.headers.get("Location")
    code, to = go(r["code"]); assert code == 302 and to.startswith("https://wa.me/922135550100?text=Hi%2C%20tell"), to
    go(r["code"], "facebookexternalhit/1.1"); c = write(phone(), "hi, tell me about the window offer " + U.upper())
    r = api("admin", "GET", f"/r/chat_links/{l}"); assert (r["clicks"], r["chats"]) == (1, 1), r
    assert api("admin", "GET", f"/inbox/{c}")["conversation"]["link"] == U + " window"
    f = api("admin", "POST", "/r/chat_links", {"name": U + " page", "account_id": A["facebook"]})["id"]; code_ = api("admin", "GET", f"/r/chat_links/{f}")["code"]; assert go(code_)[1] == f"https://m.me/3000001?ref={code_}"
    c = chat.dm("facebook", "87" + N, postback={"mid": "ref" + U, "title": "Start", "payload": "x", "referral": {"ref": code_, "source": "SHORTLINK"}}); assert api("admin", "GET", f"/inbox/{c}")["conversation"]["link"] == U + " page"
    assert go("nothing23")[0] == 404

def t_templates():
    f = picture(); p = phone(); c = write(p, "Hi")
    t = template("rich", header_kind="image", header_file=f, body="Hello {{1}}", examples=["Ali"], buttons=[{"type": "URL", "text": "Shop", "url": "https://shop.example/sale", "track": True}, {"type": "COPY_CODE", "code": "WINTER20"}, {"type": "PHONE_NUMBER", "text": "Call", "phone_number": "+922135550100"}, {"type": "QUICK_REPLY", "text": "Stop"}], offer={"text": "Ends soon", "hours": 24})
    assert send(p, t, vars=["Omar"])[0] == 200; b = {(x["type"], x.get("sub_type")): x for x in last("1000001/messages")["body"]["template"]["components"]}
    assert "/m/" in b[("header", None)]["parameters"][0]["image"]["link"] and b[("limited_time_offer", None)] and b[("button", "copy_code")]["parameters"][0]["coupon_code"] == "WINTER20"
    code = b[("button", "url")]["parameters"][0]["text"]; assert sql(f"SELECT url||(external_id<>'')||phone FROM short_links WHERE code='{code}'") == "https://shop.example/saletrue" + p
    assert msgs(c)[-1]["media"]["file"] and "Shop" in msgs(c)[-1]["media"]["buttons"]
    t = template("cards", cards=[{"file_id": f, "text": "Sofa", "button": "See", "url": "https://shop.example/1"}, {"file_id": f, "text": "Lamp", "button": "See", "url": "https://shop.example/2"}]); assert send(p, t)[0] == 200 and len(last("1000001/messages")["body"]["template"]["components"][-1]["cards"]) == 2
    api("admin", "POST", f"/meta/accounts/{A['whatsapp']}/sync-templates"); assert api("admin", "GET", f"/r/wa_templates/{t}")["cards"], "our data stays after a sync"
    base = {"account_id": A["whatsapp"], "name": "bad_" + U, "category": "MARKETING", "body": "x"}
    for k in ({"header_kind": "image"}, {"buttons": [{"type": "URL", "text": "a", "url": "ftp://x"}]}, {"buttons": [{"type": "COPY_CODE", "code": "x" * 16}]}, {"offer": {"text": "x" * 17, "hours": 5}}, {"offer": {"text": "x", "hours": 5}, "footer": "f"}, {"cards": [{"file_id": f, "text": "", "button": "a", "url": "https://a"}]}, {"buttons": [{"type": "FLOW", "text": "a"}]}): assert api("admin", "POST", "/r/wa_templates", {**base, **k}, ok=False)[0] == 400, k
    event("template_category_update", {"message_template_id": int(sql(f"SELECT external_id FROM wa_templates WHERE id={t}")), "new_category": "UTILITY"}); assert sql(f"SELECT category FROM wa_templates WHERE id={t}") == "UTILITY"

def t_forms():
    pages = [{"title": "Your visit", "text": "Tell us when.", "fields": [{"label": "Full name", "kind": "text", "required": True, "save": "name"}, {"label": "Day", "kind": "date"}]}, {"title": "Details", "fields": [{"label": "City", "kind": "choice", "options": ["Lahore", "Karachi"], "save": "city"}, {"label": "Interests", "kind": "many", "options": ["Sofas", "Lamps"]}, {"label": "I agree", "kind": "agree"}]}]
    f = api("admin", "POST", "/r/chat_forms", {"name": "Visit " + U, "account_id": A["whatsapp"], "category": "APPOINTMENT_BOOKING", "pages": pages, "invite": "Book a visit", "button": "Book", "thanks": "See you soon, {{name}}!"})["id"]
    p = phone(); c = write(p, "I want to visit"); assert api("ayesha", "POST", f"/inbox/{c}/messages", {"form_id": f}, ok=False)[0] == 400, "not published"
    api("admin", "POST", f"/meta/forms/{f}/publish"); assert api("admin", "PATCH", f"/r/chat_forms/{f}", {"pages": pages}, ok=False)[0] == 409; api("admin", "PATCH", f"/r/chat_forms/{f}", {"thanks": "See you soon, {{name}}!"})
    api("ayesha", "POST", f"/inbox/{c}/messages", {"form_id": f}); a = last("1000001/messages")["body"]["interactive"]["action"]["parameters"]; assert a["flow_token"] == f"form:{f}" and a["flow_cta"] == "Book"
    m = {"from": p, "id": ext(), "type": "interactive", "interactive": {"type": "nfm_reply", "nfm_reply": {"name": "flow", "body": "Sent", "response_json": json.dumps({"flow_token": f"form:{f}", "q0": "Huma Tariq", "q1": "2027-01-05", "q2": "1_Karachi", "q3": ["0_Sofas", "1_Lamps"], "q4": True})}}}
    for _ in range(2): assert hook("whatsapp", wa({"messages": [m]})) == 200
    r = api("admin", "GET", f"/r/chat_form_answers?f.form_id={f}")["rows"]; assert len(r) == 1 and r[0]["answers"] == {"Full name": "Huma Tariq", "Day": "2027-01-05", "City": "Karachi", "Interests": "Sofas, Lamps", "I agree": "Yes"}, r
    k = con(c); assert (k["name"], k["city"], k["custom"]["Interests"]) == ("Huma Tariq", "Karachi", "Sofas, Lamps") and msgs(c)[-1]["body"].startswith("See you soon") and "City: Karachi" in msgs(c)[-2]["body"]
    ru = chat.rule(kind="keyword", words=["book"], answer="Pick a day", form_id=f); c = write(phone(), "book"); assert last("1000001/messages")["body"]["interactive"]["type"] == "flow"; api("admin", "DELETE", f"/r/chat_rules/{ru}")
    t = template("form", category="UTILITY", buttons=[{"type": "FLOW", "text": "Book", "form_id": f}]); assert send(p, t)[0] == 200
    n = api("admin", "POST", f"/meta/forms/{f}/copy")["id"]; bad = json.loads(json.dumps(pages)); bad[0]["title"] = "REFUSE"; api("admin", "PATCH", f"/r/chat_forms/{n}", {"pages": bad}); code, r = api("admin", "POST", f"/meta/forms/{n}/publish", ok=False); assert code == 400 and "not allowed" in json.dumps(r) and api("admin", "GET", f"/r/chat_forms/{n}")["problems"]
    bad[0]["fields"][0]["label"] = "x" * 21; assert api("admin", "PATCH", f"/r/chat_forms/{n}", {"pages": bad}, ok=False)[0] == 400

def t_catalog():
    a = A["whatsapp"]; assert api("admin", "PUT", f"/meta/accounts/{a}/catalog", {"catalog_id": "6000001"})["products"] == 5
    l = {x["retailer_id"]: x for x in api("ayesha", "GET", "/r/chat_products?size=50")["rows"]}; assert l["BED-K"]["available"] is False
    p = phone(); c = write(p, "Show me lamps"); api("ayesha", "POST", f"/inbox/{c}/messages", {"product_ids": [l["LAMP-1"]["id"]], "text": "This one"}); assert last("1000001/messages")["body"]["interactive"]["type"] == "product"
    api("ayesha", "POST", f"/inbox/{c}/messages", {"product_ids": [l["LAMP-1"]["id"], l["SOFA-3"]["id"]]}); assert last("1000001/messages")["body"]["interactive"]["type"] == "product_list" and len(msgs(c)[-1]["media"]["products"]) == 2
    write(p, "", type="order", order={"catalog_id": "6000001", "text": "Please deliver Friday", "product_items": [{"product_retailer_id": "LAMP-1", "quantity": 2, "item_price": 18500, "currency": "PKR"}, {"product_retailer_id": "CUSH-2", "quantity": "1", "item_price": "4500", "currency": "PKR"}]})
    o = api("ayesha", "GET", f"/r/chat_orders?q={p}")["rows"]; assert len(o) == 1 and float(o[0]["amount"]) == 41500 and o[0]["items"][0]["name"] == "Arc floor lamp" and o[0]["note"], o
    api("ayesha", "PATCH", f"/r/chat_orders/{o[0]['id']}", {"status": "accepted"}); assert api("ayesha", "PATCH", f"/r/chat_orders/{o[0]['id']}", {"status": "x"}, ok=False)[0] == 400
    f = chat.dm("facebook", "86" + N, message={"mid": "cat" + U, "text": "lamp?"}); api("ayesha", "POST", f"/inbox/{f}/messages", {"product_ids": [l["LAMP-1"]["id"]]}); assert last("me/messages")["body"]["message"]["attachment"]["payload"]["elements"][0]["title"] == "Arc floor lamp"
    assert api("ayesha", "PUT", f"/meta/accounts/{a}/catalog", {"catalog_id": ""}, ok=False)[0] == 403

if __name__ == "__main__":
    want = sys.argv[1:]; bad = 0
    on = sql("SELECT coalesce(string_agg(id::text,','),'0') FROM ai_agents WHERE company_id=1 AND enabled"); ru = sql("SELECT coalesce(string_agg(id::text,','),'0') FROM chat_rules WHERE company_id=1 AND enabled")
    try:
        sql("UPDATE ai_agents SET enabled=false WHERE company_id=1; UPDATE chat_rules SET enabled=false WHERE company_id=1")
        for k, f in list(globals().items()):
            if not k.startswith("t_") or want and k[2:] not in want: continue
            try: f(); print("PASS", k[2:])
            except Exception as e: bad += 1; import traceback; print("FAIL", k[2:], "".join(traceback.format_exc().splitlines(True)[-6:]))
    finally: sql(f"DELETE FROM chat_forms WHERE name LIKE '%{U}%'; DELETE FROM short_links WHERE name LIKE '{U}%'; DELETE FROM wa_broadcasts WHERE name LIKE '{U}%'; DELETE FROM wa_templates WHERE name LIKE '%\\_{U}'; UPDATE ai_agents SET enabled=true WHERE id IN ({on}); UPDATE chat_rules SET enabled=true WHERE id IN ({ru})")
    sys.exit(bad > 0)
