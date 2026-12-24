#!/usr/bin/env python3
"""A stand-in for Meta's Graph API on :9100, for development and tests. It checks requests the way Meta does.
Requests are kept at GET /_log, POST /_fail {"code":130429,"times":1} makes the next sends fail."""
import http.server, json, re, sys, threading, time, urllib.parse as U, datetime
log, lock, seq = [], threading.Lock(), [1000]
templates, fail = {}, {"code": 0, "times": 0}
camps = {str(7000 + i): {"id": str(7000 + i), "name": n, "objective": o, "status": s, "effective_status": s, "daily_budget": b} for i, (n, o, s, b) in enumerate([
    ("Winter sofas: leads", "OUTCOME_LEADS", "ACTIVE", "350000"), ("Retarget cart visitors", "OUTCOME_SALES", "ACTIVE", "500000"), ("Click to WhatsApp: lamps", "OUTCOME_ENGAGEMENT", "ACTIVE", "200000"), ("Brand film", "OUTCOME_AWARENESS", "PAUSED", "150000")])}
posts = {"3000001": [], "4000001": []}
PNG = bytes.fromhex("89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c6360606060000000050001a5f645400000000049454e44ae426082")
def nid():
    with lock: seq[0] += 1; return str(seq[0]) + str(int(time.time()))
class Bad(Exception): pass
class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *a): pass
    def out(self, code, o, typ="application/json"):
        b = o if isinstance(o, bytes) else json.dumps(o).encode()
        self.send_response(code); self.send_header("Content-Type", typ); self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
    def go(self):
        u = U.urlparse(self.path); q = {k: v[0] for k, v in U.parse_qs(u.query).items()}
        raw = self.rfile.read(int(self.headers.get("Content-Length") or 0)); js = {}
        if "json" in (self.headers.get("Content-Type") or ""): js = json.loads(raw or b"{}")
        if u.path == "/_log": return self.out(200, log)
        if u.path == "/_fail": fail.update(js); return self.out(200, {})
        m = re.match(r"^/v\d+\.\d+/(.*)$", u.path)
        if u.path == "/file.png": return self.out(200, PNG, "image/png") if self.headers.get("Authorization") == "Bearer dev-token" else self.out(401, b"no", "text/plain")
        if not m: return self.out(404, {"error": {"message": "Unknown path", "code": 2500}})
        log.append({"method": self.command, "path": m[1], "query": q, "body": js or len(raw)})
        if self.headers.get("Authorization") != "Bearer dev-token": return self.out(401, {"error": {"message": "Invalid OAuth access token.", "code": 190}})
        try: self.out(200, self.graph(self.command, m[1], q, js, raw))
        except Bad as e: self.out(400, {"error": {"message": e.args[0], "code": e.args[1] if len(e.args) > 1 else 100}})
    do_GET = do_POST = do_DELETE = go
    def message(self, m):
        t = m.get("attachment", {}); q = m.get("quick_replies", [])
        if not m.get("text") and not t: raise Bad("message is empty")
        if t and t["type"] in ("image", "video", "audio", "file") and not t["payload"].get("url"): raise Bad("attachment has no address")
        if t.get("type") == "template" and not 1 <= len(t["payload"]["buttons"]) <= 3: raise Bad("buttons")
        if len(q) > 13 or any(len(x["title"]) > 20 or not x["payload"] for x in q): raise Bad("quick replies")
    def interactive(self, i):
        k, a = i["type"], i["action"]
        if not i.get("body", {}).get("text"): raise Bad("body is missing")
        if k == "button" and (not 1 <= len(a["buttons"]) <= 3 or any(len(x["reply"]["title"]) > 20 or not x["reply"]["id"] for x in a["buttons"])): raise Bad("buttons")
        if k == "list" and (len(a["button"]) > 20 or not 1 <= sum(len(x["rows"]) for x in a["sections"]) <= 10 or any(len(r["title"]) > 24 for x in a["sections"] for r in x["rows"])): raise Bad("list")
        if k == "cta_url" and not a["parameters"]["url"].startswith("http"): raise Bad("url")
    def graph(self, me, p, q, b, raw):
        a = p.split("/")
        if a[-1] == "subscribed_apps": return {"success": True}
        if a[-1] == "message_templates":
            if me == "GET":
                l = list(templates.values()); after = int(q.get("after", 0)); size = 2
                pg = {"cursors": {"after": str(after + size)}}
                if after + size < len(l): pg["next"] = "http://127.0.0.1:9100/next"
                return {"data": l[after:after + size], "paging": pg}
            if me == "DELETE": k = q.get("hsm_id"); templates.pop(k, None); return {"success": True}
            if not re.match(r"^[a-z0-9_]{1,512}$", b["name"]): raise Bad("Invalid template name")
            if any(t["name"] == b["name"] and t["language"] == b["language"] for t in templates.values()): raise Bad("Content in this language already exists")
            bod = next(c for c in b["components"] if c["type"] == "BODY"); n = len(set(re.findall(r"{{(\d+)}}", bod["text"])))
            if n and len(bod.get("example", {}).get("body_text", [[]])[0]) != n: raise Bad("Example values are missing")
            i = nid(); templates[i] = {"id": i, **{k: b[k] for k in ("name", "language", "category", "components")}, "status": "PENDING", "rejected_reason": "NONE"}
            return {"id": i, "status": "PENDING", "category": b["category"]}
        if a[-1] == "messages" and me == "POST":
            if b.get("status") == "read" and str(b.get("message_id", "")).startswith("wamid."): return {"success": True}
            if b.get("sender_action") in ("typing_on", "mark_seen", "typing_off"): return {"recipient_id": b["recipient"]["id"]}
            if fail["times"] > 0: fail["times"] -= 1; raise Bad("Rate limit hit", fail["code"])
            if a[0] == "me":
                self.message(b.get("message", {}))
                if "messaging_type" not in b and "comment_id" not in b["recipient"]: raise Bad("messaging_type is missing")
                return {"recipient_id": b["recipient"].get("id", "0"), "message_id": "m_" + nid()}
            if b.get("messaging_product") != "whatsapp" or not re.match(r"^\d{7,15}$", b["to"]): raise Bad("Invalid parameter")
            if b["type"] == "interactive": self.interactive(b["interactive"])
            if b["type"] in ("image", "video", "audio", "document") and not (b[b["type"]].get("link") or b[b["type"]].get("id")): raise Bad("media is missing")
            if b["type"] == "template":
                for c in b["template"].get("components", []):
                    if any(not x.get("text", x.get("payload")) for x in c["parameters"]): raise Bad("Parameter value is empty")
            if b["to"].endswith("0000"): raise Bad("Message undeliverable", 131026)
            return {"messages": [{"id": "wamid." + nid()}]}
        if a[-1] == "conversational_automation":
            if len(b.get("prompts", [])) > 4 or any(not re.match(r"^[a-z0-9_]{1,32}$", c["command_name"]) for c in b.get("commands", [])): raise Bad("Invalid parameter")
            return {"success": True}
        if a[-1] == "messenger_profile":
            if me == "DELETE" and not b.get("fields") or me == "POST" and "persistent_menu" in b and q.get("platform") == "messenger" and "get_started" not in b: raise Bad("Invalid profile")
            return {"result": "success"}
        if a[-1] == "media" and me == "POST":
            if a[0] == "4000001":
                if not b["image_url"].startswith("https://"): raise Bad("bad image")
                return {"id": nid()}
            if b'name="messaging_product"' not in raw or b"filename=" not in raw: raise Bad("file is missing")
            return {"id": nid()}
        if a[-1] == "media_publish": i = nid(); posts[a[0]].insert(0, {"id": i, "caption": "Posted from Switchyard", "timestamp": "2026-12-24T08:00:00+0000", "permalink": "https://www.instagram.com/p/" + i, "like_count": 0, "comments_count": 0}); return {"id": i}
        if a[-1] in ("feed", "photos") and me == "POST":
            if b.get("published") is False and not isinstance(b.get("scheduled_publish_time"), int): raise Bad("scheduled_publish_time")
            i = a[0] + "_" + nid(); posts[a[0]].insert(0, {"id": i, "message": b.get("message", b.get("caption", "")), "created_time": "2026-12-24T08:00:00+0000", "permalink_url": "https://www.facebook.com/" + i, "likes": {"data": [], "summary": {"total_count": 3}}, "comments": {"data": [], "summary": {"total_count": 1}}}); return {"id": i}
        if a[-1] in ("posts", "media"): return {"data": posts[a[0]]}
        if a[-1] in ("comments", "replies"): return {"id": nid()}
        if a[-1] == "campaigns":
            if me == "GET": return {"data": list(camps.values()), "paging": {"cursors": {"after": "x"}}}
            if b.get("status") != "PAUSED" or not isinstance(b.get("special_ad_categories"), list): raise Bad("Invalid parameter")
            i = nid(); camps[i] = {"id": i, "name": b["name"], "objective": b["objective"], "status": "PAUSED", "effective_status": "PAUSED", "daily_budget": str(b.get("daily_budget", 0))}; return {"id": i}
        if a[-1] == "insights":
            d, today = [], datetime.date.today()
            for n, c in enumerate(list(camps.values())[:4]):
                for x in range(30):
                    day = today - datetime.timedelta(days=x); v = 1 + ((x * 7 + n * 5) % 11) / 10
                    if c["status"] == "PAUSED" and x < 12: continue
                    d.append({"campaign_id": c["id"], "date_start": str(day), "impressions": str(int(4200 * v)), "reach": str(int(3100 * v)), "clicks": str(int(96 * v)), "spend": f"{int(c['daily_budget']) / 100 * .8 * v / 1.5:.2f}",
                              "actions": [{"action_type": ["lead", "purchase", "onsite_conversion.messaging_conversation_started_7d", "link_click"][n], "value": str(int(5 * v))}]})
            return {"data": d}
        if a[-1] == "adsets": return {"data": [{"id": "81", "name": "Lahore, 25 to 45", "effective_status": "ACTIVE", "daily_budget": "150000", "optimization_goal": "LEAD_GENERATION"}, {"id": "82", "name": "Karachi, lookalike", "effective_status": "ACTIVE", "daily_budget": "200000", "optimization_goal": "LEAD_GENERATION"}]}
        if a[-1] == "ads": return {"data": [{"id": "91", "name": "Carousel A", "effective_status": "ACTIVE", "creative": {"title": "Sofas from 45,000", "body": "Free delivery this week"}}]}
        if p in camps and me == "POST": camps[p].update({k: str(v) for k, v in b.items()}); camps[p]["effective_status"] = camps[p]["status"]; return {"success": True}
        if p in templates and me == "POST": templates[p].update(components=b["components"], status="PENDING"); return {"success": True}
        if p.startswith("act_"): return {"id": p, "name": "Northwind ads", "currency": "PKR", "account_status": 1, "amount_spent": "918200"}
        if p == "1000001": return {"id": p, "display_phone_number": "+92 21 35550100", "verified_name": "Northwind Living", "quality_rating": "GREEN", "messaging_limit_tier": "TIER_10K"}
        if p == "3000001": return {"id": p, "name": "Northwind Living"}
        if p == "4000001": return {"id": p, "username": "northwind.living"}
        if p == "555001": return {"id": p, "created_time": "2026-12-24", "campaign_name": "Winter sofas: leads", "form_id": "66", "field_data": [{"name": "full_name", "values": ["Lead Person"]}, {"name": "phone_number", "values": ["+923007770001"]}, {"name": "email", "values": ["lead@example.com"]}, {"name": "sofa_size", "values": ["3 seats"]}]}
        if p == "777001": return {"url": "http://127.0.0.1:9100/file.png", "mime_type": "image/png"}
        if re.match(r"^88\d+$", p): return {"first_name": "Nida", "last_name": "Faisal"}
        if re.match(r"^99\d+$", p): return {"name": "Saad R", "username": "saad.r"}
        if q.get("fields") == "status_code": return {"status_code": "FINISHED"}
        raise Bad("Unsupported get request. Object with ID '" + p + "' does not exist")
if __name__ == "__main__": http.server.ThreadingHTTPServer(("127.0.0.1", 9100), H).serve_forever()
