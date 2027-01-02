#!/usr/bin/env python3
"""Stand-ins for LINE, Viber and RCS of Google on :9860, for development and tests. They check requests the way the real ones do.
LINE: a token works when it begins with "line-ok". Viber: "viber-ok". RCS: the key file is checked with its own public key, phones that end in 0 to 4 show RCS.
What people do comes from the tests: POST /_line, /_viber, /_rcs, /_set; what was sent: GET /_sent?app=&to=."""
import base64, hashlib, hmac, http.server, json, re, threading, time, urllib.error, urllib.parse, urllib.request, uuid
lock = threading.RLock(); sent = []; files = {}; line = {}; viber = {}; state = {"rcs_hook": "", "rcs_token": "", "keys": {}, "passes": {}, "down": "", "silent": False, "rcs": {}, "quota": 500, "asked": 0}
class No(Exception):
    def __init__(me, code, body): me.code, me.body = code, body
def post(url, body, head):
    try:
        with urllib.request.urlopen(urllib.request.Request(url, body, {"Content-Type": "application/json", **head}), timeout=40) as r: return r.status, r.read().decode()
    except urllib.error.HTTPError as e: return e.code, e.read().decode()
    except OSError as e: return 0, str(e)
def keep(app, to, body, **k):
    with lock: sent.append({"app": app, "to": to, "body": body, "at": time.time(), **k}); return len(sent)
# ── LINE ──
def lbot(tok):
    if not tok.startswith("line-ok"): raise No(401, {"message": "Authentication failed. Confirm that the access token in the authorization header is valid."})
    return line.setdefault(tok, {"id": "U" + hashlib.md5(tok.encode()).hexdigest(), "hook": "", "secret": hashlib.md5(b"secret" + tok.encode()).hexdigest(), "active": True, "mode": "bot", "used": 0, "blocked": set(), "replies": {}, "loading": []})
def lbad(i, prop, say): raise No(400, {"message": f"The request body has {i} error(s)", "details": [{"message": say, "property": prop}]})
def laction(a, p):
    if a.get("type") == "uri":
        if not re.match(r"https?://|tel:", a.get("uri", "")): lbad(1, p + ".uri", "invalid uri")
    elif a.get("type") == "postback":
        if not 1 <= len(a.get("data", "")) <= 300: lbad(1, p + ".data", "May not be empty")
    else: lbad(1, p + ".type", "invalid type")
    if not a.get("label"): lbad(1, p + ".label", "May not be empty")
def lbox(b, p):
    if b["type"] == "carousel":
        if not 1 <= len(b["contents"]) <= 12: lbad(1, p, "must be between 1 and 12 items")
        return [lbox(x, p) for x in b["contents"]]
    if b["type"] != "bubble" or not b["body"]["contents"]: lbad(1, p, "invalid bubble")
    for x in b["body"]["contents"]:
        if x["type"] == "text" and not x["text"]: lbad(1, p + "/body/text", "must be non-empty text")
    if "hero" in b and not b["hero"]["url"].startswith("http"): lbad(1, p + "/hero/url", "invalid uri")
    for x in b.get("footer", {}).get("contents", []): laction(x["action"], p + "/footer/action")
def lcheck(l):
    if not 1 <= len(l) <= 5: lbad(1, "messages", "Size must be between 1 and 5")
    for i, m in enumerate(l):
        p = f"messages[{i}]"; t = m.get("type")
        if t == "text":
            if not 1 <= len(m.get("text", "")) <= 5000: lbad(1, p + ".text", "Length must be between 0 and 5000")
        elif t == "image":
            if "originalContentUrl" not in m or "previewImageUrl" not in m: lbad(1, p, "May not be empty")
        elif t == "audio":
            if not isinstance(m.get("duration"), int) or m["duration"] <= 0: lbad(1, p + ".duration", "must be greater than 0")
        elif t == "flex":
            if not 1 <= len(m.get("altText", "")) <= 400: lbad(1, p + ".altText", "Length must be between 1 and 400")
            lbox(m["contents"], p + ".contents")
        else: lbad(1, p + ".type", f"The value must be one of the following values: [text, image, video, audio, flex]")
        q = m.get("quickReply", {}).get("items", [])
        if len(q) > 13: lbad(1, p + ".quickReply.items", "Size must be between 0 and 13")
        for x in q:
            laction(x["action"], p + ".quickReply")
            if len(x["action"]["label"]) > 20: lbad(1, p + ".quickReply.items.action.label", "Length must be between 0 and 20")
def lsend(b, to, l, how):
    lcheck(l)
    if how == "push":
        if b["used"] >= state["quota"]: raise No(429, {"message": "You have reached your monthly limit."})
        if to in b["blocked"]: raise No(400, {"message": "Failed to send messages"})
        b["used"] += 1
    n = keep("line", to, l, how=how); return {"sentMessages": [{"id": str(500000000000000000 + n * 10 + i), "quoteToken": "q"} for i in range(len(l))]}
def lineapi(h, method, path, q, body):
    b = lbot(h.headers.get("Authorization", "").removeprefix("Bearer "))
    if path == "/v2/bot/info": return {"userId": b["id"], "basicId": "@" + b["id"][1:9], "displayName": "Northwind Living", "chatMode": b["mode"], "markAsReadMode": "auto"}
    if path == "/v2/bot/channel/webhook/endpoint":
        if method == "PUT": b["hook"] = body["endpoint"]; return {}
        return {"endpoint": b["hook"], "active": b["active"]}
    if path == "/v2/bot/channel/webhook/test":
        code, _ = lpush(b, []); return {"success": code == 200, "timestamp": "2027-01-01T00:00:00Z", "statusCode": code, "reason": "OK" if code == 200 else "ERROR_STATUS_CODE", "detail": str(code)}
    if path == "/v2/bot/message/quota": return {"type": "limited", "value": state["quota"]}
    if path == "/v2/bot/message/quota/consumption": return {"totalUsage": b["used"]}
    if path == "/v2/bot/chat/loading/start": b["loading"].append(body); return {}
    if m := re.fullmatch(r"/v2/bot/profile/(U[0-9a-f]{32})", path): return {"displayName": state.get("names", {}).get(m[1], "Aiko Tanaka"), "userId": m[1], "language": "en"}
    if path == "/v2/bot/message/push":
        if not re.fullmatch(r"U[0-9a-f]{32}", body.get("to", "")): lbad(1, "to", "The property, 'to', in the request body is invalid")
        if not re.fullmatch(r"[0-9a-f]{8}-([0-9a-f]{4}-){3}[0-9a-f]{12}", h.headers.get("X-Line-Retry-Key", "")): raise No(400, {"message": "The retry key is not valid"})
        return lsend(b, body["to"], body["messages"], "push")
    if path == "/v2/bot/message/reply":
        to = b["replies"].pop(body["replyToken"], None)
        if not to: raise No(400, {"message": "Invalid reply token"})
        return lsend(b, to, body["messages"], "reply")
    raise No(404, {"message": "Not found"})
def lpush(b, events):
    raw = json.dumps({"destination": b["id"], "events": events}).encode()
    return post(b["hook"], raw, {"X-Line-Signature": base64.b64encode(hmac.new(b["secret"].encode(), raw, hashlib.sha256).digest()).decode()})
def lsay(x):
    "{token, user, type: message|follow|unfollow|postback|unsend, message, data, reply: true}"
    b = lbot(x["token"]); tok = uuid.uuid4().hex; e = {"type": x.get("type", "message"), "mode": "active", "timestamp": int(time.time() * 1000), "webhookEventId": uuid.uuid4().hex, "deliveryContext": {"isRedelivery": False}, "source": {"type": x.get("source", "user"), "userId": x["user"]}}
    if e["type"] in ("message", "follow", "postback") and x.get("reply", True): e["replyToken"] = tok; b["replies"][tok] = x["user"]
    if e["type"] == "message":
        e["message"] = {"id": x.get("id") or str(time.time_ns()), "quoteToken": "q", **x["message"]}
        if f := x.get("file"): files[e["message"]["id"]] = (base64.b64decode(f["data"]), f["mime"], x.get("wait", 0))
        if x["message"]["type"] in ("image", "video", "audio"): e["message"].setdefault("contentProvider", {"type": "line"})
    if e["type"] == "postback": e["postback"] = {"data": x["data"]}
    if e["type"] == "unsend": e["unsend"] = {"messageId": x["id"]}
    if e["type"] == "follow": b["blocked"].discard(x["user"])
    if e["type"] == "unfollow": b["blocked"].add(x["user"])
    code, said = lpush(b, [e]); return {"code": code, "said": said, "id": e.get("message", {}).get("id")}
# ── Viber ──
def vbot(tok):
    if not tok.startswith("viber-ok"): raise No(200, {"status": 2, "status_message": "invalidAuthToken"})
    return viber.setdefault(tok, {"id": "pa:" + str(int(hashlib.md5(tok.encode()).hexdigest()[:12], 16)), "hook": "", "gone": set(), "token": tok})
def vsign(b, e):
    raw = json.dumps(e).encode(); return post(b["hook"], raw, {"X-Viber-Content-Signature": hmac.new(b["token"].encode(), raw, hashlib.sha256).hexdigest()})
def vkeys(k):
    if k.get("Type") != "keyboard" or not 1 <= len(k["Buttons"]) <= 24: raise No(200, {"status": 3, "status_message": "badData: keyboard is not valid"})
    for x in k["Buttons"]:
        if x["ActionType"] not in ("reply", "open-url", "share-phone", "location-picker", "none") or not x.get("ActionBody") or not 1 <= x.get("Columns", 6) <= 6: raise No(200, {"status": 3, "status_message": "badData: keyboard is not valid. [object has missing required properties ([\"ActionBody\"])]"})
def viberapi(h, path, p):
    b = vbot(h.headers.get("X-Viber-Auth-Token", "")); ok = {"status": 0, "status_message": "ok"}
    if path == "/pa/get_account_info": return {**ok, "id": b["id"], "name": "Northwind", "uri": "northwind" + b["id"][3:9], "subscribers_count": 12}
    if path == "/pa/set_webhook":
        b["hook"] = p["url"]
        if p["url"]:
            code, _ = vsign(b, {"event": "webhook", "timestamp": int(time.time() * 1000), "message_token": 5741311803571721087})
            if code != 200: b["hook"] = ""; raise No(200, {"status": 1, "status_message": f"invalidUrl: result code is {code}"})
        return {**ok, "event_types": p.get("event_types", [])}
    if path == "/pa/send_message":
        to, t = p.get("receiver"), p.get("type")
        if to in b["gone"] or not to: raise No(200, {"status": 6, "status_message": "notSubscribed"})
        if not 1 <= len(p.get("sender", {}).get("name", "")) <= 28: raise No(200, {"status": 3, "status_message": "badData: sender.name"})
        need = {"text": ["text"], "picture": ["media"], "video": ["media", "size"], "file": ["media", "size", "file_name"], "url": ["media"]}.get(t)
        if need is None or any(k not in p or p[k] in ("", None, 0) for k in need): raise No(200, {"status": 3, "status_message": f"badData: {t} needs {need}"})
        if t == "text" and len(p["text"]) > 7000 or t == "picture" and len(p.get("text", "")) > 768: raise No(200, {"status": 3, "status_message": "badData: too long"})
        if "keyboard" in p: vkeys(p["keyboard"])
        n = 5900000000000000000 + keep("viber", to, p); sent[-1]["token"] = n; return {**ok, "message_token": n, "chat_hostname": "SN-1"}
    raise No(200, {"status": 11, "status_message": "invalidMethod"})
def vsay(x):
    "{token, user, name, event: message|conversation_started|subscribed|unsubscribed|delivered|seen|failed, message, context, message_token}"
    b = vbot(x["token"]); ev = x.get("event", "message"); who = {"id": x["user"], "name": x.get("name", "Maria Santos"), "language": "en", "country": "PH", "api_version": 10}; e = {"event": ev, "timestamp": int(time.time() * 1000), "message_token": x.get("message_token") or 5800000000000000000 + time.time_ns() % 10**17}
    if ev == "message": e |= {"sender": who, "message": x["message"]}
    elif ev in ("conversation_started", "subscribed"): e |= {"user": who, "type": "open", "context": x.get("context", ""), "subscribed": False}; b["gone"].discard(x["user"])
    else: e |= {"user_id": x["user"], "desc": x.get("desc", "")}
    if ev == "unsubscribed": b["gone"].add(x["user"])
    code, said = vsign(b, e); return {"code": code, "said": said, "message_token": e["message_token"]}
# ── RCS ──
def gno(code, status, say): raise No(code, {"error": {"code": code, "message": say, "status": status}})
def gtoken(form):
    import subprocess, tempfile, os
    head, body, sig = form["assertion"].split("."); un = lambda s: base64.urlsafe_b64decode(s + "=" * (-len(s) % 4)); c = json.loads(un(body)); pem = state["keys"].get(c["iss"])
    if not pem: raise No(400, {"error": "invalid_grant", "error_description": "Invalid grant: account not found"})
    if c["scope"] != "https://www.googleapis.com/auth/rcsbusinessmessaging" or c["aud"] != "https://oauth2.googleapis.com/token" or c["exp"] - c["iat"] > 3600: raise No(400, {"error": "invalid_scope"})
    with tempfile.TemporaryDirectory() as d:
        for n, v in (("k", pem.encode()), ("s", un(sig)), ("m", (head + "." + body).encode())): open(os.path.join(d, n), "wb").write(v)
        if subprocess.run(["openssl", "dgst", "-sha256", "-verify", d + "/k", "-signature", d + "/s", d + "/m"], capture_output=True).returncode: raise No(400, {"error": "invalid_grant", "error_description": "Invalid JWT Signature."})
    t = "ya29." + uuid.uuid4().hex; state["passes"][t] = c["iss"]; state["asked"] += 1; return {"access_token": t, "expires_in": 3599, "token_type": "Bearer"}
def gsug(l, most):
    if len(l) > most: gno(400, "INVALID_ARGUMENT", "Too many suggestions")
    for x in l:
        a = x.get("reply") or x.get("action")
        if not a or not 1 <= len(a["text"]) <= 25 or not a["postbackData"]: gno(400, "INVALID_ARGUMENT", "Suggestion text is not valid")
        if "openUrlAction" in a and not re.match(r"https?://", a["openUrlAction"]["url"]): gno(400, "INVALID_ARGUMENT", "Url is not valid")
        if "dialAction" in a and not re.fullmatch(r"\+\d{7,15}", a["dialAction"]["phoneNumber"]): gno(400, "INVALID_ARGUMENT", "Phone number is not valid")
def gcard(c):
    if not any(k in c for k in ("title", "description", "media")) or len(c.get("title", "")) > 200 or len(c.get("description", "")) > 2000: gno(400, "INVALID_ARGUMENT", "Card content is not valid")
    if "media" in c and (c["media"].get("height") not in ("SHORT", "MEDIUM", "TALL") or not c["media"]["contentInfo"]["fileUrl"].startswith("http")): gno(400, "INVALID_ARGUMENT", "Media is not valid")
    gsug(c.get("suggestions", []), 4)
def rcsapi(h, method, path, q, body):
    if h.headers.get("Authorization", "").removeprefix("Bearer ") not in state["passes"]: gno(401, "UNAUTHENTICATED", "Request had invalid authentication credentials.")
    if state["down"]: gno(503, "UNAVAILABLE", "The service is currently unavailable.")
    if not q.get("agentId", "").endswith("_agent"): gno(403, "PERMISSION_DENIED", "The caller does not have permission")
    m = re.fullmatch(r"/v1/phones/\+(\d{7,15})/(capabilities|agentMessages)(?:/([\w-]+))?", path)
    if not m: gno(404, "NOT_FOUND", "Not found")
    phone, what, one = m.groups(); can = phone[-1] in "01234"
    if what == "capabilities":
        if not q.get("requestId"): gno(400, "INVALID_ARGUMENT", "requestId")
        state["rcs"].setdefault("looked", []).append(phone)
        if not can: gno(404, "NOT_FOUND", "The phone number is not reachable by RCS.")
        return {"features": ["RICHCARD_STANDALONE", "ACTION_OPEN_URL"]}
    if method == "DELETE": keep("rcs-back", phone, one); return {}
    if not can: gno(404, "NOT_FOUND", "The phone number is not reachable by RCS.")
    if not re.fullmatch(r"[\w-]{5,64}", q.get("messageId", "")): gno(400, "INVALID_ARGUMENT", "messageId")
    if any(x["app"] == "rcs" and x["id"] == q["messageId"] and time.time() - x["at"] < 600 and x["agent"] == q["agentId"] for x in sent): gno(409, "ALREADY_EXISTS", "messageId")
    c = body["contentMessage"]; kinds = [k for k in ("text", "richCard", "contentInfo") if k in c]
    if len(kinds) != 1: gno(400, "INVALID_ARGUMENT", "Exactly one content")
    if "text" in c and not 1 <= len(c["text"]) <= 3072: gno(400, "INVALID_ARGUMENT", "Text is not valid")
    if body.get("messageTrafficType") not in ("AUTHENTICATION", "TRANSACTION", "PROMOTION", "SERVICEREQUEST", "ACKNOWLEDGEMENT"): gno(400, "INVALID_ARGUMENT", "messageTrafficType")
    if "ttl" in body and not re.fullmatch(r"\d+(\.\d+)?s", body["ttl"]): gno(400, "INVALID_ARGUMENT", "ttl")
    if r := c.get("richCard"):
        if "standaloneCard" in r: gcard(r["standaloneCard"]["cardContent"])
        else:
            l = r["carouselCard"]["cardContents"]
            if not 2 <= len(l) <= 10: gno(400, "INVALID_ARGUMENT", "2 to 10 cards")
            for x in l: gcard(x)
    gsug(c.get("suggestions", []), 11); keep("rcs", phone, c, id=q["messageId"], agent=q["agentId"], traffic=body["messageTrafficType"], ttl=body.get("ttl"))
    return {"name": f"phones/+{phone}/agentMessages/{q['messageId']}", "contentMessage": c}
def rsay(x):
    "{hook, token, from, text | suggestionResponse | location | userFile | eventType, messageId} or {hook, token, secret} to check the address"
    hook, tok = x.pop("hook"), x.pop("token")
    if "secret" in x: code, said = post(hook, json.dumps({"clientToken": tok, "secret": x["secret"]}).encode(), {"X-Goog-Webhook-Type": "verification"}); return {"code": code, "said": said}
    who = x.pop("from"); x[("phoneNumber" if str(x.get("eventType", "")).startswith("TTL") else "senderPhoneNumber")] = "+" + who; x.setdefault("messageId", "in-" + uuid.uuid4().hex); d = json.dumps(x).encode()
    code, said = post(hook, json.dumps({"message": {"data": base64.b64encode(d).decode(), "messageId": "1"}, "subscription": "s"}).encode(), {"X-Goog-Signature": base64.b64encode(hmac.new(tok.encode(), d, hashlib.sha512).digest()).decode()}); return {"code": code, "said": said, "id": x["messageId"]}
class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(me, *a): pass
    def go(me, method):
        u = urllib.parse.urlsplit(me.path); q = dict(urllib.parse.parse_qsl(u.query)); raw = me.rfile.read(int(me.headers.get("Content-Length") or 0)); p = u.path
        try:
            if p == "/google/token": return me.say(200, gtoken(dict(urllib.parse.parse_qsl(raw.decode()))))
            body = json.loads(raw) if raw else {}
            if p.startswith("/line-data/"):
                lbot(me.headers.get("Authorization", "").removeprefix("Bearer ")); n = p.split("/")[-2]
                if n not in files: raise No(404, {"message": "Not found"})
                d, mime, wait = files[n]
                if wait: files[n] = (d, mime, wait - 1); return me.say(202, {})
                return me.say(200, d, mime)
            if p.startswith("/file/"): d, mime, _ = files[p.split("/")[2]]; return me.say(200, d, mime)
            if p.startswith("/line/"): return me.say(200, lineapi(me, method, p[5:], q, body))
            if p.startswith("/viber/"): return me.say(200, viberapi(me, p[6:], body))
            if p.startswith("/rcs/"): return me.say(200, rcsapi(me, method, p[4:], q, body))
            if p == "/other/send": # another RCS service with an own format
                if me.headers.get("X-Key") != "rcs-other": raise No(401, {"error": "key"})
                if body["to"][-1] not in "01234": raise No(404, {"error": "no RCS"})
                n = keep("other", body["to"].lstrip("+"), body); return me.say(200, {"data": {"id": f"o{n}"}})
            if p == "/_line": return me.say(200, lsay(body))
            if p == "/_viber": return me.say(200, vsay(body))
            if p == "/_rcs": return me.say(200, rsay(body))
            if p == "/_file": n = uuid.uuid4().hex; files[n] = (base64.b64decode(body["data"]), body["mime"], 0); return me.say(200, {"url": f"http://127.0.0.1:9860/file/{n}/{body.get('name', 'f')}"})
            if p == "/_key": state["keys"][body["email"]] = body["pem"]; return me.say(200, {})
            if p == "/_set":
                if "line" in body: lbot(body["line"]).update({k: v for k, v in body.items() if k in ("active", "mode", "used")})
                state.update({k: v for k, v in body.items() if k in ("down", "quota", "names")}); return me.say(200, {})
            if p == "/_bot": return me.say(200, {k: (sorted(v) if isinstance(v, set) else v) for k, v in (lbot if q["app"] == "line" else vbot)(q["token"]).items()})
            if p == "/_sent": return me.say(200, [x for x in sent if x["app"] == q.get("app", x["app"]) and x["to"] == q.get("to", x["to"])])
            if p == "/_state": return me.say(200, {k: v for k, v in state.items() if k in ("asked", "rcs")})
            raise No(404, {"message": "Not found"})
        except No as e: me.say(e.code, e.body)
        except Exception as e: import traceback; traceback.print_exc(); me.say(500, {"message": repr(e)})
    def say(me, code, x, mime="application/json"):
        b = x if isinstance(x, bytes) else json.dumps(x).encode(); me.send_response(code); me.send_header("Content-Type", mime); me.send_header("Content-Length", str(len(b))); me.end_headers(); me.wfile.write(b)
    def do_GET(me): me.go("GET")
    def do_POST(me): me.go("POST")
    def do_PUT(me): me.go("PUT")
    def do_DELETE(me): me.go("DELETE")
if __name__ == "__main__": http.server.ThreadingHTTPServer(("127.0.0.1", 9860), H).serve_forever()
