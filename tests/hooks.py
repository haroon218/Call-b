#!/usr/bin/env python3
"""Webhooks with retries, automations, web forms, WooCommerce, public API, flow check/simulate/publish."""
import base64, hashlib, hmac, http.server, json, sys, threading, time, uuid
from live import api, http_ as raw_, sql, wait
def http_(m, u, d=None, h=None): return raw_(m, u, d, {"Content-Type": "application/json", **(h or {})})
U = uuid.uuid4().hex[:8]; N = str(int(time.time()))[-7:]; got, answer = [], [500]
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self): got.append((self.headers["X-Switchyard-Signature"], self.rfile.read(int(self.headers["Content-Length"])))); self.send_response(answer[0]); self.end_headers()
    def log_message(self, *a): pass
threading.Thread(target=http.server.ThreadingHTTPServer(("127.0.0.1", 9110), H).serve_forever, daemon=True).start()

def t_webhook_and_automation():
    for k in ("automations", "webhooks", "web_forms"): # of a run that failed
        for i in sql(f"SELECT id FROM {k} WHERE company_id=1 AND name ~ '^[0-9a-f]{{8}}$'").split(): api("admin", "DELETE", f"/r/{k}/{i}")
    w = api("admin", "POST", "/r/webhooks", {"name": U, "url": "http://127.0.0.1:9110/x", "events": ["lead.received"]}); sec = w["secret"]
    stage = int(sql("SELECT id FROM stages WHERE company_id=1 ORDER BY id LIMIT 1")); bil = int(sql("SELECT id FROM users WHERE email='bilal@northwind.test'"))
    au = api("admin", "POST", "/r/automations", {"name": U, "event": "lead.received", "conditions": [{"field": "name", "op": "contains", "value": "form p"}], "actions": [{"type": "add_tag", "text": "hot-" + U}, {"type": "create_deal", "text": "Deal for {{name}}", "stage_id": stage, "amount": 500}, {"type": "create_task", "text": "Call {{name}}", "user_id": bil, "minutes": 30}]})["id"]
    f = api("admin", "POST", "/r/web_forms", {"name": U, "tag": "site"})["id"]; pub = sql(f"SELECT public_id FROM web_forms WHERE id={f}")
    c, b = http_("POST", "/v1/forms/" + pub, {"name": "Form Person", "phone": "0301" + N, "email": f"f{U}@example.com"}); assert c == 200, b
    cid = wait("the contact", lambda: sql(f"SELECT id FROM contacts WHERE phone_norm='92301{N}'"), 5)
    wait("the automation", lambda: sql(f"SELECT runs FROM automations WHERE id={au}") == "1", 5)
    wait("its last step", lambda: sql(f"SELECT 1 FROM tasks WHERE contact_id={cid}"), 8); assert f"hot-{U}" in sql(f"SELECT tags::text FROM contacts WHERE id={cid}") and sql(f"SELECT title FROM deals WHERE contact_id={cid}") == "Deal for Form Person" and sql(f"SELECT title FROM tasks WHERE contact_id={cid}") == "Call Form Person", sql(f"SELECT last_error FROM automations WHERE id={au}")
    http_("POST", "/v1/forms/" + pub, {"name": "Other", "phone": "0302" + N}); time.sleep(1); assert sql(f"SELECT runs FROM automations WHERE id={au}") == "1", "the condition"
    wait("a delivery", lambda: got, 8); sig, b = got[0]; t = sig.split(",")[0][2:]; assert sig.endswith(hmac.new(sec.encode(), t.encode() + b"." + b, hashlib.sha256).hexdigest())
    q = f"SELECT status FROM webhook_deliveries WHERE webhook_id={w['id']} ORDER BY id LIMIT 1"; first = sql(f"SELECT id FROM webhook_deliveries WHERE webhook_id={w['id']} ORDER BY id LIMIT 1")
    assert sql(q) != "delivered", "a 500 answer must be tried again"; answer[0] = 200; api("admin", "POST", f"/deliveries/{first}/retry"); wait("the retry", lambda: sql(q) == "delivered", 8)
    for k, i in (("automations", au), ("webhooks", w["id"]), ("web_forms", f)): api("admin", "DELETE", f"/r/{k}/{i}")

def t_woo_and_custom():
    for kind in ("woocommerce", "custom"):
        s = api("admin", "POST", "/r/stores", {"name": kind + U, "platform": kind, "webhook_secret": "woo-secret-" + U, "template_id": int(sql("SELECT id FROM robocall_templates WHERE company_id=1 LIMIT 1"))}); i = s["id"]; pub = sql(f"SELECT public_id FROM stores WHERE id={i}")
        b = json.dumps({"id": 91, "number": "91", "status": "processing", "payment_method": "cod", "currency": "PKR", "total": "700.00", "billing": {"first_name": "Woo", "last_name": "Person", "phone": "0300 5551041"}, "line_items": [{"name": "Mug", "quantity": 2, "total": "700"}]} if kind == "woocommerce" else {"id": "c91", "customer_name": "Custom", "phone": "0300 5551041", "amount": 5}).encode()
        d = hmac.new(("woo-secret-" + U).encode(), b, hashlib.sha256); h = {"X-WC-Webhook-Signature": base64.b64encode(d.digest()).decode(), "X-WC-Webhook-Topic": "order.created"} if kind == "woocommerce" else {"X-Signature": d.hexdigest()}
        assert http_("POST", "/hooks/store/" + pub, b, {k: "AAAA" for k in h})[0] == 401; c, r = http_("POST", "/hooks/store/" + pub, b, h); assert c == 200, r
        wait("the order", lambda: sql(f"SELECT 1 FROM orders WHERE store_id={i}"), 5); sql(f"UPDATE orders SET status='failed' WHERE store_id={i}"); api("admin", "DELETE", f"/r/stores/{i}")

def t_flow_builder():
    f = api("admin", "GET", "/r/flows"); fid = next(x["id"] for x in f["rows"] if x["name"] == "Main line"); g = api("admin", "GET", f"/r/flows/{fid}")["draft"]
    for x in [x for x in f["rows"] if x["name"] in ("Main line", "Sale announcement")]: assert not api("admin", "POST", "/flows/check", api("admin", "GET", f"/r/flows/{x['id']}")["draft"])["problems"], x["name"]
    r = api("admin", "POST", "/flows/simulate", {"graph": g, "inputs": ["1"], "setup": {"open": "open"}}); assert r["wait"]["ports"] == ["after", "timeout", "full", "empty"], r
    r2 = api("admin", "POST", "/flows/simulate", {"graph": g, "inputs": [], "setup": {"open": "closed"}}); assert json.dumps(r) != json.dumps(r2)
    bad = json.loads(json.dumps(g)); bad["edges"] = bad["edges"][1:]; api("admin", "PATCH", f"/r/flows/{fid}", {"draft": bad}); assert api("admin", "POST", f"/flows/{fid}/publish")["problems"], "a broken flow must not go live"
    api("admin", "PATCH", f"/r/flows/{fid}", {"draft": g}); api("admin", "POST", f"/flows/{fid}/publish"); assert api("admin", "GET", f"/flows/{fid}/versions")

def t_public_api():
    k = api("admin", "POST", "/r/api_keys", {"name": U, "scopes": ["contacts", "calls"]})["key"]; h = {"Authorization": "Bearer " + k}
    c, b = http_("POST", "/v1/contacts", {"name": "Api Person", "phone": "0303" + N}, h); assert c == 200, b
    c, b = http_("GET", "/v1/contacts?phone=0303" + N, None, h); assert c == 200 and b"Api Person" in b, b
    assert http_("GET", "/v1/calls", None, h)[0] in (200, 405)

if __name__ == "__main__":
    bad = 0
    for k, f in [(k, f) for k, f in list(globals().items()) if k.startswith("t_")]:
        try: f(); print("PASS", k[2:], flush=True)
        except Exception as e: bad += 1; print("FAIL", k[2:], type(e).__name__, str(e)[:600], flush=True)
    sys.exit(bad > 0)
