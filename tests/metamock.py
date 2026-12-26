#!/usr/bin/env python3
"""A stand-in for Meta's Graph API on :9100, for development and tests. It checks requests the way Meta does.
Requests are kept at GET /_log, POST /_fail {"code":130429,"times":1} makes the next sends fail."""
import http.server, json, re, sys, threading, time, urllib.parse as U, urllib.request, datetime, subprocess
log, lock, seq = [], threading.Lock(), [1000]
templates, fail = {}, {"code": 0, "times": 0}
camps = {str(7000 + i): {"id": str(7000 + i), "name": n, "objective": o, "status": s, "effective_status": s, "daily_budget": b} for i, (n, o, s, b) in enumerate([
    ("Winter sofas: leads", "OUTCOME_LEADS", "ACTIVE", "350000"), ("Retarget cart visitors", "OUTCOME_SALES", "ACTIVE", "500000"), ("Click to WhatsApp: lamps", "OUTCOME_ENGAGEMENT", "ACTIVE", "200000"), ("Brand film", "OUTCOME_AWARENESS", "PAUSED", "150000")])}
posts, boxes, photos = {"3000001": [], "4000001": []}, {}, set()
def now(): return time.strftime("%Y-%m-%dT%H:%M:%S+0000", time.gmtime())
PNG = bytes.fromhex("89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c6360606060000000050001a5f645400000000049454e44ae426082")
def nid():
    with lock: seq[0] += 1; return str(seq[0]) + str(int(time.time()))
profile = {"about": "Furniture made to last", "address": "12 Canal Road, Lahore", "description": "Sofas, beds and lamps.", "email": "hello@northwind.example", "websites": ["https://northwind.example"], "vertical": "RETAIL", "messaging_product": "whatsapp"}
sessions, handles, flows, blocked = {}, set(), {}, set()
goods = [{"retailer_id": r, "name": n, "description": d, "price": p, "availability": a, "image_url": "", "url": "https://shop.example/" + r} for r, n, d, p, a in [
    ("SOFA-3", "Harbor sofa, 3 seats", "Linen sofa with oak feet", "PKR 145,000.00", "in stock"), ("LAMP-1", "Arc floor lamp", "Brass lamp, 1.9 m high", "PKR 18,500.00", "in stock"), ("TABLE-6", "Oak dining table", "Seats six people", "PKR 96,000.00", "in stock"), ("CUSH-2", "Cushion pair", "Two velvet cushions", "PKR 4,500.00", "in stock"), ("BED-K", "Haven king bed", "Bed with storage", "PKR 172,000.00", "out of stock")]]
sets, ads, arts, pics, films = {}, {}, {}, set(), set()
for i, c in enumerate(list(camps)):
    sets["8%d" % i] = {"id": "8%d" % i, "name": ["Lahore, 25 to 45", "Cart visitors", "Karachi, 22 to 50", "Everyone"][i], "campaign_id": c, "status": "ACTIVE", "effective_status": "ACTIVE", "optimization_goal": ["LEAD_GENERATION", "OFFSITE_CONVERSIONS", "CONVERSATIONS", "REACH"][i]}
    for j in (1, 2): ads["9%d%d" % (i, j)] = {"id": "9%d%d" % (i, j), "name": ["", "Oak table, bright room", "Sofa set, family"][j], "adset_id": "8%d" % i, "campaign_id": c, "status": "ACTIVE", "effective_status": "ACTIVE", "creative": {"title": "Sofas from 45,000", "body": "Free delivery this week"},
        "insights": {"data": [{"spend": str(9000 * j + 700 * i), "impressions": str(21000 * j), "clicks": str(400 + 90 * j), "actions": [{"action_type": "lead" if i == 0 else "onsite_conversion.messaging_conversation_started_7d", "value": str(18 - 7 * j + i)}]}]}}
auds = {"6601": {"id": "6601", "name": "Website visitors, 30 days", "subtype": "WEBSITE", "approximate_count_lower_bound": 5200, "approximate_count_upper_bound": 6100, "delivery_status": {"code": 200, "description": "This audience is ready for use."}, "operation_status": {"code": 200, "description": "Normal"}}}
lforms = {"66": {"id": "66", "name": "Sofa offer", "status": "ACTIVE", "questions": [{"key": "full_name", "type": "FULL_NAME", "label": "Full name"}, {"key": "phone_number", "type": "PHONE", "label": "Phone"}, {"key": "sofa_size", "type": "CUSTOM", "label": "Sofa size?", "options": [{"key": "a", "value": "2 seats"}, {"key": "b", "value": "3 seats"}]}], "privacy_policy_url": "https://northwind.example/privacy"}}
tagged, rated = [], []
calling, permits = {}, {}  # settings of each number; who may be called: peer -> no_permission, temporary or permanent
class Bad(Exception): pass
def settings(b):
    """Refuses what Meta refuses in the settings for calls."""
    if b["status"] not in ("ENABLED", "DISABLED"): raise Bad("status")
    if b["status"] == "DISABLED": return
    h = b["call_hours"]; s = b["sip"]; v = b["voicemail"]
    if b["srtp_key_exchange_protocol"] != "SDES" or s["status"] != "ENABLED" or len(s["servers"]) != 1 or not re.match(r"^[a-z0-9.-]+$", s["servers"][0]["hostname"]) or not isinstance(s["servers"][0]["port"], int): raise Bad("Invalid SIP server")
    if any(not re.match(r"^[A-Z]{2}$", x) for x in b["call_icons"]["restrict_to_user_countries"]): raise Bad("Invalid country")
    if h["status"] == "ENABLED":
        days = {}
        for x in h["weekly_operating_hours"]:
            if not x["open_time"] < x["close_time"] <= "2359" or len(x["open_time"]) != 4: raise Bad("open_time must be before close_time")
            days.setdefault(x["day_of_week"], []).append((x["open_time"], x["close_time"]))
        if not days or any(len(l) > 2 or sorted(l)[0][1] >= sorted(l)[-1][0] and len(l) == 2 for l in days.values()): raise Bad("Weekly hours overlap or are more than two")
        if len(h["holiday_schedule"]) > 20: raise Bad("Too many holidays")
    if v["status"] == "ENABLED" and (v["audio"]["default"]["announcement_preset"] not in ("STANDARD", "REGRET", "BUSY") or not 0 <= v["audio"]["default"]["timeout_seconds"] <= 30): raise Bad("voicemail")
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
        if u.path == "/_tag": tagged.insert(0, js); return self.out(200, {})
        if u.path == "/_rate": rated.insert(0, js); return self.out(200, {})
        if u.path == "/open.png": return self.out(200, PNG, "image/png")
        if u.path == "/_permit": permits.update(js); return self.out(200, {})
        if u.path == "/_fail": fail.update(js); return self.out(200, {})
        m = re.match(r"^/v\d+\.\d+/(.*)$", u.path)
        if u.path.startswith("/voice/"):  # a customer says something; ids that end in 0 give a broken file
            if self.headers.get("Authorization") != "Bearer dev-token" and "open" not in u.path: return self.out(401, b"no", "text/plain")
            w = b"this is no sound" if u.path.endswith("0.ogg") else subprocess.run("espeak-ng -s 160 --stdout 'Hello, where is my order please' | ffmpeg -v error -i - -c:a libopus -ac 1 -f ogg -", shell=True, capture_output=True).stdout
            return self.out(200, w, "audio/ogg")
        if u.path == "/file.png": return self.out(200, PNG, "image/png") if self.headers.get("Authorization") == "Bearer dev-token" else self.out(401, b"no", "text/plain")
        if u.path.startswith("/upload/"):
            f = self.headers.get("file_url"); ok = self.headers.get("Authorization") == "OAuth dev-token" and f and urllib.request.urlopen(f, timeout=5).read(8)[4:] == b"ftyp"
            if ok: boxes[u.path[8:]]["file"] = f
            return self.out(200 if ok else 400, {"success": bool(ok)})
        if not m: return self.out(404, {"error": {"message": "Unknown path", "code": 2500}})
        log.append({"method": self.command, "path": m[1], "query": q, "body": js or len(raw)})
        if m[1] in sessions:
            if self.headers.get("Authorization") != "OAuth dev-token" or self.headers.get("file_offset") != "0" or len(raw) != sessions[m[1]]: return self.out(400, {"error": {"message": "Upload failed", "code": 100}})
            h = "4::" + nid(); handles.add(h); return self.out(200, {"h": h})
        if self.headers.get("Authorization") != "Bearer dev-token": return self.out(401, {"error": {"message": "Invalid OAuth access token.", "code": 190}})
        try: self.out(200, self.graph(self.command, m[1], q, js, raw))
        except Bad as e: self.out(400, {"error": {"message": e.args[0], "code": e.args[1] if len(e.args) > 1 else 100}})
    do_GET = do_POST = do_DELETE = go
    def message(self, m):
        t = m.get("attachment", {}); q = m.get("quick_replies", [])
        if not m.get("text") and not t: raise Bad("message is empty")
        if t and t["type"] in ("image", "video", "audio", "file") and not t["payload"].get("url"): raise Bad("attachment has no address")
        if t.get("type") == "template" and t["payload"]["template_type"] == "generic":
            if not 1 <= len(t["payload"]["elements"]) <= 10 or any(not x["title"] or len(x["title"]) > 80 for x in t["payload"]["elements"]): raise Bad("elements")
        elif t.get("type") == "template" and not 1 <= len(t["payload"]["buttons"]) <= 3: raise Bad("buttons")
        if len(q) > 13 or any(len(x["title"]) > 20 or not x["payload"] for x in q): raise Bad("quick replies")
    def interactive(self, i):
        k, a = i["type"], i["action"]
        if not i.get("body", {}).get("text"): raise Bad("body is missing")
        if k == "button" and (not 1 <= len(a["buttons"]) <= 3 or any(len(x["reply"]["title"]) > 20 or not x["reply"]["id"] for x in a["buttons"])): raise Bad("buttons")
        if k == "list" and (len(a["button"]) > 20 or not 1 <= sum(len(x["rows"]) for x in a["sections"]) <= 10 or any(len(r["title"]) > 24 for x in a["sections"] for r in x["rows"])): raise Bad("list")
        if k == "flow" and (a["name"] != "flow" or a["parameters"]["flow_id"] not in flows or a["parameters"]["flow_message_version"] != "3" or len(a["parameters"]["flow_cta"]) > 20): raise Bad("flow")
        have = {g["retailer_id"] for g in goods}
        if k == "product" and (a["catalog_id"] != "6000001" or a["product_retailer_id"] not in have): raise Bad("product")
        if k == "product_list" and (a["catalog_id"] != "6000001" or not i["header"]["text"] or any(x["product_retailer_id"] not in have for z in a["sections"] for x in z["product_items"])): raise Bad("products")
        if k == "voice_call" and (a["name"] != "voice_call" or not 1 <= len(a["parameters"]["display_text"]) <= 20 or not 1 <= a["parameters"]["ttl_minutes"] <= 43200): raise Bad("voice_call")
        if k == "call_permission_request" and a != {"name": "call_permission_request"}: raise Bad("call_permission_request")
        if k == "cta_url" and not a["parameters"]["url"].startswith("http"): raise Bad("url")
    def review(self, comps, card=False):
        for c in comps:
            t = c["type"]
            if t == "HEADER" and c["format"] != "TEXT" and not set(c["example"]["header_handle"]) <= handles: raise Bad("Unknown header handle")
            if t == "LIMITED_TIME_OFFER" and (len(c["limited_time_offer"]["text"]) > 16 or any(x["type"] == "FOOTER" for x in comps)): raise Bad("Limited time offer")
            if t == "CAROUSEL":
                if not 2 <= len(c["cards"]) <= 10: raise Bad("cards")
                for x in c["cards"]: self.review(x["components"], True)
            if t == "BUTTONS":
                for x in c["buttons"]:
                    if x["type"] not in ("QUICK_REPLY", "URL", "PHONE_NUMBER", "COPY_CODE", "FLOW", "CATALOG", "VOICE_CALL"): raise Bad("button type")
                    if x["type"] == "URL" and ("{{" in x["url"]) != ("example" in x): raise Bad("Button example")
                    if x["type"] == "FLOW" and x["flow_id"] not in flows: raise Bad("flow")
                    if set(x) & {"track", "form_id", "code"}: raise Bad("Unexpected key")
    def filled(self, tp):
        t = next((t for t in templates.values() if t["name"] == tp["name"] and t["language"] == tp["language"]["code"]), None); got = {(c["type"], c.get("index")): c for c in tp.get("components", [])}
        for c in t["components"] if t else []:
            if c["type"] == "HEADER" and c["format"] != "TEXT" and not got.get(("header", None), {}).get("parameters", [{}])[0].get(c["format"].lower(), {}).get("link"): raise Bad("Header parameter is missing", 132012)
            if c["type"] == "LIMITED_TIME_OFFER" and ("limited_time_offer", None) not in got: raise Bad("Offer expiry is missing", 132012)
            if c["type"] == "CAROUSEL" and len(got.get(("carousel", None), {}).get("cards", [])) != len(c["cards"]): raise Bad("Cards are missing", 132012)
            for i, x in enumerate(c.get("buttons", [])):
                if (x["type"] in ("COPY_CODE", "FLOW") or "{{" in x.get("url", "")) and ("button", str(i)) not in got: raise Bad("Button parameter is missing", 131008)
    def graph(self, me, p, q, b, raw):
        a = p.split("/")
        if p == "app": return {"id": "9000001"}
        if p == "9000001/uploads": i = "upload:" + nid(); sessions[i] = int(q["file_length"]); return {"id": i}
        if a[-1] == "whatsapp_business_profile":
            if me == "GET": return {"data": [profile]}
            if b.get("messaging_product") != "whatsapp" or b.get("profile_picture_handle", "") not in handles | {""}: raise Bad("Invalid parameter")
            profile.update({k: v for k, v in b.items() if k != "profile_picture_handle"}); return {"success": True}
        if a[-1] == "settings":
            if me == "POST": settings(b["calling"]); calling[a[0]] = b["calling"]; return {"success": True}
            c = json.loads(json.dumps(calling.get(a[0], {"status": "DISABLED"})))
            if q.get("include_sip_credentials") == "true":
                for x in c.get("sip", {}).get("servers", []): x["sip_user_password"] = "meta-made-this-" + a[0]
            return {"calling": c}
        if a[-1] == "call_permissions":
            st = permits.get(q.get("user_wa_id") or q["recipient"], "no_permission"); p = {"status": st}
            if st == "temporary": p["expiration_time"] = int(time.time()) + 6 * 86400
            return {"messaging_product": "whatsapp", "permission": p, "actions": [{"action_name": "send_call_permission_request", "can_perform_action": st == "no_permission", "limits": []}, {"action_name": "start_call", "can_perform_action": st != "no_permission", "limits": []}]}
        if a[-1] == "block_users":
            for x in b["block_users"]: (blocked.add if me == "POST" else blocked.discard)(x["user"])
            return {"messaging_product": "whatsapp"}
        if a[-1] == "flows":
            f = json.loads(b["flow_json"]); ids = [x["id"] for x in f["screens"]]; i = nid()
            if any(not re.match(r"^[A-Z_]+$", x) for x in ids) or not f["screens"][-1].get("terminal") or f["version"] != "7.3": raise Bad("Invalid flow")
            if "REFUSE" in b["flow_json"]: return {"id": i, "success": False, "validation_errors": [{"error": "INVALID_PROPERTY", "message": "This label is not allowed."}]}
            flows[i] = f; return {"id": i, "success": True, "validation_errors": []}
        if a[-1] == "products": return {"data": goods}
        if a[-1] == "subscribed_apps":
            if "mention" in q.get("subscribed_fields", "") and fail.get("narrow"): raise Bad("(#100) Param subscribed_fields[6] must be one of {messages, feed}")
            return {"success": True}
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
            self.review(b["components"])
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
            if b.get("messaging_product") != "whatsapp" or not (re.match(r"^\d{7,15}$", b.get("to", "")) or re.match(r"^[A-Z]{2}\.\w+$", b.get("recipient", ""))): raise Bad("Invalid parameter")
            if b["type"] == "interactive": self.interactive(b["interactive"])
            if b["type"] in ("image", "video", "audio", "document") and not (b[b["type"]].get("link") or b[b["type"]].get("id")): raise Bad("media is missing")
            if b["type"] == "template":
                self.filled(b["template"])
                for c in b["template"].get("components", []):
                    if any(x["type"] in ("text", "payload") and not x.get("text", x.get("payload")) for x in c.get("parameters", [])): raise Bad("Parameter value is empty")
            if b.get("to", "").endswith("0000"): raise Bad("Message undeliverable", 131026)
            return {"messages": [{"id": "wamid." + nid()}]}
        if a[-1] == "conversational_automation":
            if len(b.get("prompts", [])) > 4 or any(not re.match(r"^[a-z0-9_]{1,32}$", c["command_name"]) for c in b.get("commands", [])): raise Bad("Invalid parameter")
            return {"success": True}
        if a[-1] == "messenger_profile":
            if me == "DELETE" and not b.get("fields") or me == "POST" and "persistent_menu" in b and q.get("platform") == "messenger" and "get_started" not in b: raise Bad("Invalid profile")
            return {"result": "success"}
        if a[-1] == "media" and me == "POST":
            if a[0] == "4000001":
                t = b.get("media_type", "")
                if t == "CAROUSEL":
                    if not 2 <= len(b["children"]) <= 10 or any(boxes[k].get("used") or not boxes[k].get("is_carousel_item") for k in b["children"]): raise Bad("bad children")
                else:
                    u = b.get("video_url") if t in ("REELS", "VIDEO") else b.get("image_url") or (t == "STORIES" and b.get("video_url")); d = urllib.request.urlopen(u, timeout=5).read(12)
                    if "image_url" in b and d[:3] != b"\xff\xd8\xff": raise Bad("Only JPEG is supported")
                    if t == "STORIES" and b.get("caption"): raise Bad("no caption on stories")
                    if "video_url" in b and not t: raise Bad("media_type is missing")
                i = nid(); boxes[i] = dict(b, polls=0); return {"id": i}
            if b'name="messaging_product"' not in raw or b"filename=" not in raw: raise Bad("file is missing")
            return {"id": nid()}
        if a[-1] == "media_publish":
            x = boxes[b["creation_id"]]
            if x.get("used") or not x["polls"]: raise Bad("Media ID is not available")
            x["used"] = True; i = nid(); posts[a[0]].insert(0, {"id": i, "caption": x.get("caption", ""), "timestamp": now(), "permalink": "https://www.instagram.com/p/" + i, "media_type": "VIDEO" if "video_url" in x else "IMAGE", "media_product_type": {"REELS": "REELS", "STORIES": "STORY"}.get(x.get("media_type"), "FEED"), "like_count": 0, "comments_count": 0}); return {"id": i}
        if a[-1] in ("video_reels", "video_stories", "photo_stories", "videos", "feed", "photos") and me == "POST":
            if a[-1].startswith("video_") and b.get("upload_phase") == "start": i = nid(); boxes[i] = {}; return {"video_id": i, "upload_url": "http://127.0.0.1:9100/upload/" + i}
            if a[-1].startswith("video_") and (b.get("upload_phase") != "finish" or not boxes[b["video_id"]].get("file")): raise Bad("The video was not uploaded")
            if a[-1] == "photo_stories" and b["photo_id"] not in photos: raise Bad("photo_id")
            for k in b.get("attached_media", []):
                if k["media_fbid"] not in photos: raise Bad("media_fbid")
            for k in ("url", "file_url"):
                if k in b: urllib.request.urlopen(b[k], timeout=5).read(12)
            if a[-1] == "photos" and b.get("published") is False: i = nid(); photos.add(i); return {"id": i}
            if "FORBIDDEN" in json.dumps(b): raise Bad("This content is not allowed")
            i = a[0] + "_" + nid(); posts[a[0]].insert(0, {"id": i, "message": b.get("message", b.get("caption", b.get("description", ""))), "created_time": now(), "permalink_url": "https://www.facebook.com/" + ("reel/" if a[-1] == "video_reels" else "") + i, "shares": {"count": 2}, "likes": {"data": [], "summary": {"total_count": 3}}, "comments": {"data": [], "summary": {"total_count": 1}}, "insights": {"data": [{"name": "post_media_view", "values": [{"value": 140}]}, {"name": "post_total_media_view_unique", "values": [{"value": 90}]}]}}); return {"post_id": i} if "video" in a[-1] or "stories" in a[-1] else {"id": i}
        if a[-1] == "stories": return {"data": []}
        if "mentioned_" in q.get("fields", ""):
            k = re.match(r"^(mentioned_media\.media_id|mentioned_comment\.comment_id)\((\d+)\)\{(.+)\}$", q["fields"])
            if not k or a[0] != "4000001": raise Bad("Unsupported field")
            if k[2].endswith("000"): raise Bad("The media is of a private account", 10)
            if k[1].startswith("mentioned_media"): return {"mentioned_media": {"id": k[2], "username": "homeideas", "caption": "My new corner with @northwind.living " + k[2], "permalink": "https://www.instagram.com/p/" + k[2], "media_url": "http://127.0.0.1:9100/open.png", "media_type": "IMAGE", "timestamp": now(), "like_count": 34, "comments_count": 5}, "id": a[0]}
            return {"mentioned_comment": {"id": k[2], "text": "@northwind.living do you have it in oak? " + k[2], "timestamp": now(), "like_count": 2, "from": {"id": "77", "username": "sana.home"}, "media": {"id": "555", "permalink": "https://www.instagram.com/p/555", "media_type": "IMAGE"}}, "id": a[0]}
        if a[-1] == "mentions" and me == "POST":
            if a[0] != "4000001" or not b.get("media_id") or not b.get("message"): raise Bad("Invalid parameter")
            return {"id": nid()}
        if a[-1] == "tags": return {"data": tagged}
        if a[-1] == "ratings":
            if fail.get("ratings"): raise Bad("(#12) ratings is deprecated", 12)
            return {"data": rated}
        if a[-1] == "insights" and any(x["id"] == a[0] for x in posts["4000001"]): return {"data": [{"name": k, "values": [{"value": v}]} for k, v in {"views": 210, "reach": 160, "shares": 4, "saved": 5}.items() if k in q["metric"]]}
        if q.get("fields") == "followers_count": return {"followers_count": 8431 if a[0] == "3000001" else 12671, "id": a[0]}
        if a[-1] == "likes" and me == "POST": return {"success": True}
        if len(a) == 1 and me == "POST" and ("is_hidden" in b or "hide" in b): return {"success": True}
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
        if a[-1] == "adimages":
            h = __import__("hashlib").md5(__import__("base64").b64decode(b["bytes"])).hexdigest(); pics.add(h); return {"images": {"bytes": {"hash": h, "url": "https://scontent.example/x.png"}}}
        if a[-1] == "advideos":
            if not b["file_url"].startswith("http"): raise Bad("file_url")
            i = nid(); films.add(i); return {"id": i}
        if a[-1] == "adcreatives":
            st = b["object_story_spec"]; d = st.get("link_data") or st["video_data"]; v = d["call_to_action"]["value"]; t = d["call_to_action"]["type"]
            if st["page_id"] != "3000001" or not d["message"]: raise Bad("Invalid story")
            for x in [d] + d.get("child_attachments", []):
                if "image_hash" in x and x["image_hash"] not in pics: raise Bad("Unknown picture")
            if "child_attachments" in d and not 2 <= len(d["child_attachments"]) <= 10: raise Bad("cards")
            if "video_data" in st and d["video_id"] not in films: raise Bad("Unknown video")
            if "link_data" in st and not d["link"].startswith("https://"): raise Bad("link")
            if {"WHATSAPP_MESSAGE": "WHATSAPP", "MESSAGE_PAGE": "MESSENGER", "INSTAGRAM_MESSAGE": "INSTAGRAM_DIRECT"}.get(t, v.get("app_destination")) != v.get("app_destination"): raise Bad("app_destination")
            if "lead_gen_form_id" in v and lforms[v["lead_gen_form_id"]]["status"] != "ACTIVE": raise Bad("form")
            if "FORBIDDEN" in d["message"]: raise Bad("This text is not allowed in ads.")
            i = nid(); arts[i] = d; return {"id": i}
        if a[-1] == "adsets" and me == "POST":
            t = b["targeting"]; geo = t["geo_locations"]; po = b.get("promoted_object", {})
            if b["campaign_id"] not in camps or not (geo.get("countries") or geo.get("cities")) or "advantage_audience" not in t["targeting_automation"]: raise Bad("Invalid targeting")
            if t["targeting_automation"]["advantage_audience"] and (t["age_max"] != 65 or t["age_min"] > 25): raise Bad("Age limits do not work with Advantage+ audience")
            if "DE" in geo.get("countries", []) and not b.get("dsa_payor"): raise Bad("Beneficiary is required")
            if any(x["id"] not in auds for k in ("custom_audiences", "excluded_custom_audiences") for x in t.get(k, [])): raise Bad("audience")
            if b["destination_type"] == "WHATSAPP" and (b["optimization_goal"] != "CONVERSATIONS" or po.get("whatsapp_phone_number") != "922135550100"): raise Bad("WhatsApp number")
            if b["optimization_goal"] == "LEAD_GENERATION" and (b["destination_type"] != "ON_AD" or po.get("page_id") != "3000001"): raise Bad("page")
            i = nid(); sets[i] = {"id": i, **{k: b[k] for k in ("name", "campaign_id", "status", "optimization_goal", "destination_type")}, "effective_status": "CAMPAIGN_PAUSED"}; return {"id": i}
        if a[-1] == "ads" and me == "POST":
            if b["adset_id"] not in sets or b["creative"]["creative_id"] not in arts: raise Bad("Invalid parameter")
            i = nid(); d = arts[b["creative"]["creative_id"]]; ads[i] = {"id": i, "name": b["name"], "adset_id": b["adset_id"], "campaign_id": sets[b["adset_id"]]["campaign_id"], "status": "ACTIVE", "effective_status": "PENDING_REVIEW", "creative": {"title": d.get("name", d.get("title", "")), "body": d["message"]}}; return {"id": i}
        if a[-1] in ("adsets", "ads"): return {"data": [x for x in (sets if a[-1] == "adsets" else ads).values() if a[0].startswith("act_") or x["campaign_id"] == a[0]]}
        if p == "search":
            t = q["q"].lower()
            if q["type"] == "adinterest": return {"data": [{"id": i, "name": n, "audience_size_lower_bound": z, "audience_size_upper_bound": z * 1.2, "path": ["Interests", g, n]} for i, n, z, g in [("6003", "Furniture", 41e7, "Home and garden"), ("6004", "Interior design", 38e7, "Home and garden"), ("6005", "Home improvement", 52e7, "Home and garden")] if t in n.lower()]}
            if "country" in q["location_types"]: return {"data": [{"key": k, "name": n, "type": "country", "country_code": k} for k, n in [("PK", "Pakistan"), ("AE", "United Arab Emirates"), ("DE", "Germany"), ("GB", "United Kingdom")] if t in n.lower()]}
            return {"data": [{"key": k, "name": n, "type": "city", "region": r, "country_code": "PK", "country_name": "Pakistan", "supports_region": True} for k, n, r in [("1700", "Lahore", "Punjab"), ("1701", "Karachi", "Sindh"), ("1702", "Islamabad", "Islamabad Capital Territory")] if t in n.lower()]}
        if a[-1] == "delivery_estimate":
            t = json.loads(q["targeting_spec"]); n = (9e6 if t["geo_locations"].get("countries") else 21e5) // (3 if "flexible_spec" in t else 1) * (t["age_max"] - t["age_min"]) / 47; return {"data": [{"estimate_ready": True, "estimate_mau_lower_bound": int(n), "estimate_mau_upper_bound": int(n * 1.18)}]}
        if a[-1] == "customaudiences":
            if me == "GET": return {"data": list(auds.values())}
            if b["subtype"] == "LOOKALIKE":
                l = json.loads(b["lookalike_spec"])
                if b["origin_audience_id"] not in auds or not .01 <= l["ratio"] <= .2 or "country" in l or "location_spec" in l: raise Bad("lookalike")
            elif b.get("customer_file_source") != "USER_PROVIDED_ONLY": raise Bad("customer_file_source")
            i = nid(); auds[i] = {"id": i, "name": b["name"], "subtype": b["subtype"], "approximate_count_lower_bound": 90000 if b["subtype"] == "LOOKALIKE" else 1000, "approximate_count_upper_bound": 110000 if b["subtype"] == "LOOKALIKE" else 1100, "delivery_status": {"code": 200, "description": "Ready"}, "operation_status": {"code": 200}}; return {"id": i}
        if a[-1] in ("users", "usersreplace"):
            pl = b["payload"]
            if a[0] not in auds or any(len(r) != len(pl["schema"]) or any(x and not re.match(r"^[0-9a-f]{64}$", x) for x in r) for r in pl["data"]): raise Bad("Invalid payload")
            return {"audience_id": a[0], "num_received": len(pl["data"]), "num_invalid_entries": 0}
        if a[-1] == "leadgen_forms":
            if me == "GET": return {"data": list(lforms.values())}
            if not b["questions"] or not b["privacy_policy"]["url"] or any(x["type"] == "CUSTOM" and not x.get("label") for x in b["questions"]): raise Bad("Invalid form")
            if b.get("phone_otp_verification_type", "NOT_ENABLED") not in ("NOT_ENABLED", "OTP_REQUIRED"): raise Bad("phone_otp_verification_type")
            i = nid(); lforms[i] = {"id": i, "name": b["name"], "status": "ACTIVE", "questions": [{**x, "label": x.get("label", x["type"].title())} for x in b["questions"]]}; return {"id": i}
        if a[-1] == "leads": return {"data": [{"id": "555002", "created_time": "2026-12-20T09:15:00+0000", "campaign_name": "Winter sofas: leads", "form_id": "66", "ad_id": "901", "field_data": [{"name": "full_name", "values": ["Late Lead"]}, {"name": "phone_number", "values": ["+923007770002"]}, {"name": "sofa_size", "values": ["2 seats"]}]}] if a[0] == "66" else []}
        if a[-1] == "dataset" and me == "POST": return {"id": "77" + a[0]}
        if a[-1] == "events":
            for e in b["data"]:
                bm = e["action_source"] == "business_messaging"
                if bm and (e["event_name"] not in ("LeadSubmitted", "Purchase") or not (e["user_data"].get("ctwa_clid") if e["messaging_channel"] == "whatsapp" else e["user_data"].get("page_scoped_user_id"))): raise Bad("Invalid event")
                if not bm and not e["user_data"].get("lead_id"): raise Bad("lead_id")
                if e["event_name"] == "Purchase" and not (e["custom_data"]["value"] > 0 and e["custom_data"]["currency"]): raise Bad("value")
                if e["event_time"] > time.time() + 60 or e["event_time"] < time.time() - 7 * 86400: raise Bad("event_time")
            return {"events_received": len(b["data"])}
        for box in (sets, ads, lforms, auds):
            if p in box:
                if me == "DELETE": box.pop(p); return {"success": True}
                if me == "POST": box[p].update(b); box[p]["effective_status"] = b.get("status"); return {"success": True}
                return box[p]
        if p in camps and me == "DELETE": camps.pop(p); return {"success": True}
        if p in camps and me == "POST": camps[p].update({k: str(v) for k, v in b.items()}); camps[p]["effective_status"] = camps[p]["status"]; return {"success": True}
        if p in templates and me == "POST": templates[p].update(components=b["components"], status="PENDING"); return {"success": True}
        if p.startswith("act_"): return {"id": p, "name": "Northwind ads", "currency": "PKR", "account_status": 1, "amount_spent": "918200"}
        if p in ("1000001", "1000009"): return {"id": p, "display_phone_number": "+92 21 35550100", "verified_name": "Northwind Living", "quality_rating": "GREEN", "messaging_limit_tier": "TIER_10K", "name_status": "APPROVED", "code_verification_status": "VERIFIED", "status": "CONNECTED", "throughput": {"level": "STANDARD"}}
        if p == "3000001": return {"id": p, "name": "Northwind Living"}
        if p == "4000001": return {"id": p, "username": "northwind.living"}
        if p == "555001": return {"id": p, "created_time": "2026-12-24", "campaign_name": "Winter sofas: leads", "form_id": "66", "ad_id": "901", "field_data": [{"name": "full_name", "values": ["Lead Person"]}, {"name": "phone_number", "values": ["+923007770001"]}, {"name": "email", "values": ["lead@example.com"]}, {"name": "sofa_size", "values": ["3 seats"]}]}
        if me == "DELETE" or me == "POST" and ("is_hidden" in b or "hide" in b): return {"success": True}
        if re.match(r"^7788\d+$", p): return {"url": f"http://127.0.0.1:9100/voice/{p}.ogg", "mime_type": "audio/ogg; codecs=opus"}
        if p == "777001": return {"url": "http://127.0.0.1:9100/file.png", "mime_type": "image/png"}
        if re.match(r"^88\d+$", p): return {"first_name": "Nida", "last_name": "Faisal"}
        if re.match(r"^99\d+$", p): return {"name": "Saad R", "username": "saad.r"}
        if q.get("fields", "").startswith("status_code"):
            x = boxes.get(a[0], {}); x["polls"] = x.get("polls", 0) + 1
            if "BROKEN" in x.get("caption", ""): return {"status_code": "ERROR", "status": "Error: the file is broken"}
            return {"status_code": "IN_PROGRESS" if "video_url" in x and x["polls"] < 2 else "FINISHED"}
        raise Bad("Unsupported get request. Object with ID '" + p + "' does not exist")
if __name__ == "__main__": http.server.ThreadingHTTPServer(("127.0.0.1", 9100), H).serve_forever()
