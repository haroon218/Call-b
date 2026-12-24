#!/usr/bin/env python3
"""Every kind of company, made only with what the panel offers: the platform owner creates it, its administrator connects WhatsApp and picks a ready setup,
and a customer writes. No kind needs a line of code. Needs tests/metamock.py :9100, tests/aimock.py :9200 and tests/shopmock.py :9300.
Run all: tests/kinds.py    Run some: tests/kinds.py food leads    KEEP=1 leaves the companies."""
import datetime, hashlib, hmac, json, os, sys, time
from live import api, http_, sql, tokens, wait
from shops import shop, outs, said, draft, order
from ai import KEY
R = str(int(time.time()))[-6:]; PW = "My-Own-Pass-77"; NUM = "1000009"
class Co:
    """One company, with its administrator, one agent and one customer."""
    def __init__(self, kind, n):
        self.kind, self.phone, self.k = kind, f"9239{R}{n}", 0; s = f"k{R}{kind}"; self.admin = f"admin@{s}.test"; self.staff = f"agent@{s}.test"
        r = api("super", "POST", "/platform/companies", {"name": f"Kind {kind} {R}", "slug": s, "timezone": "Asia/Karachi", "country_code": "92", "max_users": 5, "max_channels": 2, "modules": ["crm", "meta", "ai"], "admin_name": "Owner", "admin_email": self.admin}); self.id = r["id"]
        self.first(self.admin, r["admin_password"]); role = sql(f"SELECT id FROM roles WHERE company_id={self.id} AND permissions @> '{{inbox.reply}}' AND NOT permissions @> '{{meta.edit}}' ORDER BY id LIMIT 1")
        p = api("super", "POST", f"/platform/companies/{self.id}/people", {"name": "Ali Agent", "email": self.staff, "role_id": int(role)}); self.first(self.staff, p["password"])
        self.acc = self.do("POST", "/r/meta_accounts", {"channel": "whatsapp", "name": "WhatsApp", "external_id": NUM, "waba_id": "2000009", "token": "dev-token", "app_secret": "dev-app-secret"})["id"]; self.pub = sql(f"SELECT public_id FROM meta_accounts WHERE id={self.acc}")
    def first(self, mail, pw):
        c, b = http_("POST", "/api/auth/login", {"email": mail, "password": pw}); assert c == 200, b; t = json.loads(b)["access"]; h = {"Authorization": "Bearer " + t}
        assert http_("GET", "/api/r/contacts", None, h)[0] == 403, "the first password must be changed"
        c, b = http_("POST", "/api/me/password", {"current": pw, "next": PW}, h); assert c == 200, b
        c, b = http_("POST", "/api/auth/login", {"email": mail, "password": PW}); tokens[mail] = (json.loads(b)["access"], time.time())
    def do(self, m, path, data=None, who=None, **k): return api(who or self.admin, m, path, data, **k)
    def setup(self, **k):
        r = self.do("POST", f"/ai/setups/{self.kind}", {"name": "Sara", "about": "We are a friendly company in Lahore.", "account_ids": [self.acc], **k}); self.agent, self.svc = r["agent"], r.get("service"); self.do("PATCH", f"/r/ai_agents/{self.agent}", {"wait_seconds": 1}); return r
    def on(self):
        self.do("PATCH", f"/r/ai_agents/{self.agent}", {"enabled": True}); l = self.do("GET", f"/ai/agents/{self.agent}/check"); assert not [x for x in l if not x["ok"] and x["path"] != "/ai/knowledge"], l
    def knows(self, title, text): self.do("POST", "/r/kb_sources", {"kind": "article", "title": title, "content": text, "folder": "Help"})
    def says(self, text, pay=None):
        self.k += 1; m = {"from": self.phone, "id": f"wamid.k{time.time_ns()}"}; m |= {"type": "interactive", "interactive": {"type": "button_reply", "button_reply": {"id": pay, "title": text}}} if pay else {"type": "text", "text": {"body": text}}
        b = json.dumps({"object": "whatsapp_business_account", "entry": [{"id": "2000009", "changes": [{"field": "messages", "value": {"metadata": {"phone_number_id": NUM}, "contacts": [{"wa_id": self.phone, "profile": {"name": "Customer"}}], "messages": [m]}}]}]}).encode()
        assert http_("POST", "/hooks/meta/" + self.pub, b, {"X-Hub-Signature-256": "sha256=" + hmac.new(b"dev-app-secret", b, hashlib.sha256).hexdigest()})[0] == 200; self.c = int(sql(f"SELECT id FROM conversations WHERE company_id={self.id} AND peer_id='{self.phone}'"))
    def confirm(self): d = draft(self.c); self.says("Confirm", f"svc:{d['id']}:{d['seal']}:0")
    def handed(self): wait("the hand-over", lambda: any("colleague" in x["body"] for x in outs(self.c)), 15)
    def seen(self, path): return self.do("GET", path, who=self.staff)["rows"]
    def shop_(self):
        i = self.do("POST", "/r/chat_shops", {"name": "Our site", "platform": "api", "base_url": "http://127.0.0.1:9300/plain", "credentials": "plain-key", "delivery": {"price": 200, "free_from": 0, "days": "3 days", "elsewhere": True, "areas": []}})["id"]
        self.do("POST", f"/chat-shops/{i}/sync", {}); wait("the products", lambda: sql(f"SELECT sync_state FROM chat_shops WHERE id={i}") == "ready" and sql(f"SELECT count(*) FROM shop_items WHERE shop_id={i}") != "0", 30); return i

def gone(i): api("super", "PATCH", f"/r/companies/{i}", {"status": "suspended"}); api("super", "DELETE", f"/r/companies/{i}")

def info(c):
    c.setup(); c.knows("How long does delivery take?", "Delivery takes four working days in every city."); c.on()
    c.says("How long does delivery take?"); said(c.c, "four working days"); c.says("I want 1 x leather belt"); time.sleep(3); assert order(c.c) == {} and draft(c.c) == {}, "it may only answer"
    c.says("I want to talk to a person"); c.handed(); assert any(x["id"] == c.c for x in c.do("GET", "/inbox", who=c.staff)["rows"])
def online_shop(c):
    c.setup(shop_id=c.shop_()); c.on(); n = len(shop("/_state")["plain"]["orders"])
    c.says("I want 1 x leather belt"); said(c.c, "Please tell me"); c.says("Name: Rabia Khan, Address: 5 Mall Road, City: Multan"); said(c.c, "Total: PKR 1,400"); c.confirm(); said(c.c, "Thank you!")
    o = wait("the order in the shop", lambda: (x := order(c.c)) and x.get("push") == "done" and x); assert len(shop("/_state")["plain"]["orders"]) == n + 1; assert [x["id"] for x in c.seen("/r/chat_orders?f.kind=order")] == [o["id"]] and c.seen("/r/chat_orders?f.kind=!order") == []
def advice(c):
    c.setup(shop_id=c.shop_()); c.on(); c.says("do you have a leather belt"); said(c.c, "1,200"); c.says("I want 1 x leather belt"); time.sleep(3); assert order(c.c) == {}, "it must not take orders"
def food(c):
    r = c.setup(); assert r["new_shop"]; k = c.do("POST", "/r/shop_items", {"shop_id": r["new_shop"], "name": "Chicken Karahi", "price": 1500, "currency": "PKR", "available": True})["id"]; assert k
    c.do("PATCH", f"/r/chat_shops/{r['new_shop']}", {"delivery": {"price": 150, "free_from": 0, "days": "45 minutes", "elsewhere": True, "areas": []}}); c.on()
    c.says("I want 2 x chicken karahi, Name: Omar, Delivery or pick-up: Pick-up"); t = said(c.c, "Total: PKR 3,000"); assert "Delivery: " not in t.replace("Delivery or pick-up", "") and "Address" not in t, t
    c.says("Delivery or pick-up: Delivery"); said(c.c, "Address"); c.says("Address: 5 Mall Road, Area: Gulberg"); t = said(c.c, "Total: PKR 3,150"); assert "Address: 5 Mall Road" in t, t; c.confirm(); said(c.c, "Thank you!"); o = order(c.c); assert o["push"] == "" and o["status"] == "new", o
    c.do("POST", f"/chat-orders/{o['id']}/state", {"status": "accepted"}, who=c.staff); said(c.c, "The kitchen has your order")
def booking(c):
    r = c.setup(); assert r["new_schedule"]; c.on(); d = datetime.date.today() + datetime.timedelta(days=2)
    if d.weekday() == 6: d += datetime.timedelta(days=1)
    c.says(f"free on {d}"); t = said(c.c, "Free on"); at = "11:00"; assert at in t, t; c.says(f"Name: Sana, Day: {d}, Time: {at}, What for: Haircut"); said(c.c, "Is this booking correct?"); c.confirm(); said(c.c, "You are booked for"); o = order(c.c); assert o["kind"] == "booking" and o["starts_at"], o
    assert at not in [x["time"] for x in c.do("GET", f"/chat-services/{c.svc}/times?day={d}", who=c.staff)["times"]]; c.says(f"cancel C{o['id']}"); wait("cancelled", lambda: order(c.c)["status"] == "cancelled")
def leads(c):
    c.setup(); c.on(); c.says("Name: Zain Ali, Interested in: 5 marla house, Budget: 25 million"); said(c.c, "A colleague will call you"); o = order(c.c); assert o["kind"] == "lead" and sql(f"SELECT count(*) FROM deals WHERE company_id={c.id}") == "1", o; assert len(c.seen("/r/chat_orders?f.kind=!order")) == 1
def support(c):
    c.setup(); c.knows("Router does not start", "Hold the button of the router for ten seconds to start it again."); c.on(); c.says("My router does not start"); said(c.c, "ten seconds")
    c.says("Name: Hina, What happened: the router is broken"); said(c.c, "We are looking into it"); assert sql(f"SELECT count(*) FROM tickets WHERE company_id={c.id}") == "1"
def own(c):
    c.setup(); f = [{"key": "name", "label": "Name", "kind": "text", "required": True, "options": []}, {"key": "", "label": "Course", "kind": "choice", "required": True, "options": ["Pilates", "Yoga"]}, {"key": "", "label": "First time", "kind": "yesno", "required": True, "options": []},
        {"key": "", "label": "Injuries", "kind": "text", "required": True, "options": [], "if_key": "First time", "if_is": "yes"}]
    c.do("PATCH", f"/r/chat_services/{c.svc}", {"name": "Trial lesson", "about": "When someone wants to try a course.", "fields": f, "confirm": True, "done_text": "See you soon, {{name}}, for {{course}}."})
    bad = c.do("PATCH", f"/r/chat_services/{c.svc}", {"fields": [f[3], *f[:3]]}, ok=False); assert bad[0] == 400 and "above" in bad[1]["error"]["message"], bad
    c.on(); c.says("Name: Maha, Course: Boxing, First time: yes"); said(c.c, "Course must be"); c.says("Course: Yoga"); said(c.c, "Injuries"); c.says("Injuries: none"); said(c.c, "Course: Yoga"); c.confirm(); said(c.c, "See you soon, Maha, for Yoga.")

KINDS = {"info": info, "shop": online_shop, "advice": advice, "food": food, "booking": booking, "leads": leads, "support": support, "own": own}
if __name__ == "__main__":
    bad = 0; api("super", "PUT", "/platform/ai", {"enabled": True, "key": KEY, "model": "claude-opus-5-6", "effort": "low", "price": 0.02, "month_limit": None}); shop("/_reset", {})
    assert set(KINDS) == {x["key"] for x in api("admin", "GET", "/ai/setups")}, "a ready setup without a test"
    for n, (k, f) in enumerate(KINDS.items()):
        if sys.argv[1:] and k not in sys.argv[1:]: continue
        c, at = None, time.time()
        try: c = Co(k, n); f(c); print(f"ok   {k} ({time.time() - at:.0f}s)", flush=True)
        except Exception as e:
            t = e.__traceback__; at = []
            while t: at.append(t.tb_lineno); t = t.tb_next
            bad += 1; print(f"FAIL {k}: lines {at[1:3]} {type(e).__name__} {str(e)[:600]}", flush=True)
        if not os.environ.get("KEEP"): [gone(i) for i in sql("SELECT id FROM companies WHERE slug ~ '^k[0-9]{6}[a-z]+$'").split()]  # all have the same WhatsApp number
    sys.exit(bad > 0)
