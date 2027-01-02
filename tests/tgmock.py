#!/usr/bin/env python3
"""A stand-in for the Bot API of Telegram on :9850, for development and tests. It checks requests the way Telegram does.
A token works when its second part begins with AAE. People and what they do come from the tests: POST /_say, /_press, /_block, /_allow, /_send; GET /_calls?token=."""
import http.server, json, re, threading, time, urllib.parse, urllib.request
from email.parser import BytesParser
from email.policy import HTTP as POLICY
lock = threading.Condition(); bots = {}; files = {}; people = {}
METHODS = {"getMe", "setWebhook", "deleteWebhook", "getWebhookInfo", "getUpdates", "sendMessage", "sendPhoto", "sendVideo", "sendAudio", "sendVoice", "sendDocument", "sendChatAction", "getFile", "answerCallbackQuery", "setMessageReaction", "setMyCommands", "setMyDescription", "setMyShortDescription", "setChatMenuButton", "editMessageReplyMarkup"}
NEED = {"sendMessage": ["chat_id", "text"], "sendPhoto": ["chat_id", "photo"], "sendVideo": ["chat_id", "video"], "sendAudio": ["chat_id", "audio"], "sendVoice": ["chat_id", "voice"], "sendDocument": ["chat_id", "document"], "sendChatAction": ["chat_id", "action"], "getFile": ["file_id"], "answerCallbackQuery": ["callback_query_id"], "setMessageReaction": ["chat_id", "message_id", "reaction"], "setMyCommands": ["commands"]}
EMOJI = "👍 👎 ❤ 🔥 🥰 👏 😁 🤔 🎉 🙏 👌 😍 💯 🤣 😢".split()
class No(Exception):
    def __init__(me, code, text, after=0): me.code, me.text, me.after = code, text, after
def bot(token):
    n, _, key = token.partition(":")
    if not n.isdigit() or not re.fullmatch(r"AAE[A-Za-z0-9_-]{32}", key): raise No(401, "Unauthorized")
    return bots.setdefault(token, {"id": int(n), "username": f"switchyard{n}_bot", "first_name": "Northwind", "hook": "", "secret": "", "queue": [], "update": 1000, "message": 100, "calls": [], "blocked": set(), "started": {}, "http": False, "slow": 0, "fail": "", "hook_error": "", "commands": []})
def update(b, kind, body):
    with lock: b["update"] += 1; u = {"update_id": b["update"], kind: body}; b["queue"].append(u); lock.notify_all()
    return push(b) if b["hook"] else None
def push(b):
    code = None
    while b["queue"] and b["hook"]:
        u = b["queue"][0]
        try:
            with urllib.request.urlopen(urllib.request.Request(b["hook"], json.dumps(u).encode(), {"Content-Type": "application/json", "X-Telegram-Bot-Api-Secret-Token": b["secret"]}), timeout=40) as r: code = r.status
        except urllib.error.HTTPError as e: code = e.code; b["hook_error"] = f"Wrong response from the webhook: {e.code} {e.reason}"; e.read(); break
        except OSError: b["hook_error"] = "Connection refused"; break
        b["queue"].pop(0)
    return code
def keys(m):
    if "inline_keyboard" in m:
        for row in m["inline_keyboard"]:
            for k in row:
                if not k.get("text"): raise No(400, "Bad Request: inline keyboard button text is empty")
                if "url" in k and not re.match(r"https?://[^\s/]+\.[^\s/]+|http://(127|localhost)|tg://", k["url"]): raise No(400, f"Bad Request: inline keyboard button URL '{k['url']}' is invalid: Wrong HTTP URL")
                if "callback_data" in k and not 1 <= len(k["callback_data"].encode()) <= 64: raise No(400, "Bad Request: BUTTON_DATA_INVALID")
                if len({"url", "callback_data", "web_app"} & set(k)) != 1: raise No(400, "Bad Request: Text buttons are unallowed in the inline keyboard")
    elif "keyboard" in m:
        if not all(k.get("text") for row in m["keyboard"] for k in row): raise No(400, "Bad Request: text buttons are empty")
    elif "remove_keyboard" not in m: raise No(400, "Bad Request: object expected as reply markup")
def call(b, method, p, up):
    if method not in METHODS: raise No(404, "Not Found")
    for k in NEED.get(method, []):
        if k not in p and k not in up: raise No(400, {"text": "Bad Request: message text is empty"}.get(k, f"Bad Request: parameter {k} is required"))
    if method == "getMe": return {"id": b["id"], "is_bot": True, "first_name": b["first_name"], "username": b["username"], "can_join_groups": True, "can_connect_to_business": True, "has_main_web_app": False}
    if method == "setWebhook":
        u = p.get("url", "")
        if u and not u.startswith("https://") and not b["http"]: raise No(400, "Bad Request: bad webhook: An HTTPS URL must be provided for webhook")
        if p.get("secret_token") and not re.fullmatch(r"[A-Za-z0-9_-]{1,256}", p["secret_token"]): raise No(400, "Bad Request: secret token contains unallowed characters")
        b["hook"], b["secret"] = u, p.get("secret_token", ""); return True
    if method == "deleteWebhook": b["hook"] = ""; return True
    if method == "getWebhookInfo": return {"url": b["hook"], "pending_update_count": len(b["queue"]), **({"last_error_message": b["hook_error"]} if b["hook_error"] else {})}
    if method == "getUpdates":
        if b["hook"]: raise No(409, "Conflict: can't use getUpdates method while webhook is active; use deleteWebhook to delete the webhook first")
        with lock:
            b["queue"] = [u for u in b["queue"] if u["update_id"] >= p.get("offset", 0)]
            if not b["queue"]: lock.wait_for(lambda: b["queue"], min(p.get("timeout", 0), 3)) # shorter than the real one, so a test never waits for it
            return b["queue"][:100]
    if method == "getFile":
        f = files.get(p["file_id"])
        if not f: raise No(400, "Bad Request: wrong file_id or the file is temporarily unavailable")
        if f.get("big"): raise No(400, "Bad Request: file is too big")
        return {"file_id": p["file_id"], "file_size": len(f["data"]), "file_path": f["path"]}
    if method == "setMyCommands":
        for c in p["commands"]:
            if not re.fullmatch(r"[a-z0-9_]{1,32}", c["command"]): raise No(400, "Bad Request: BOT_COMMAND_INVALID")
        b["commands"] = p["commands"]; return True
    if method == "setMyDescription" and len(p.get("description", "")) > 512 or method == "setMyShortDescription" and len(p.get("short_description", "")) > 120: raise No(400, "Bad Request: description is too long")
    if method == "setChatMenuButton":
        m = p.get("menu_button", {})
        if m.get("type") == "web_app" and not m["web_app"]["url"].startswith("https://"): raise No(400, "Bad Request: menu button web app URL is invalid: Only HTTPS links are allowed")
        b["menu"] = m; return True
    if "chat_id" in p:
        who = str(p["chat_id"]); biz = p.get("business_connection_id")
        if who in b["blocked"]: raise No(403, "Forbidden: bot was blocked by the user")
        if who not in b["started"] and not biz and not who.startswith("880000"): # the people of the demo data
             raise No(400, "Bad Request: chat not found")
        if biz and biz != b.get("biz"): raise No(400, "Bad Request: BUSINESS_CONNECTION_INVALID")
        if b["slow"] > 0 and method.startswith("send") and method != "sendChatAction": b["slow"] -= 1; raise No(429, "Too Many Requests: retry after 30", 30)
    if method == "sendMessage" and not 1 <= len(p["text"]) <= 4096: raise No(400, "Bad Request: message is too long" if p["text"] else "Bad Request: message text is empty")
    if len(p.get("caption", "")) > 1024: raise No(400, "Bad Request: message caption is too long")
    if "reply_markup" in p: keys(p["reply_markup"])
    if method == "setMessageReaction":
        if any(r["emoji"] not in EMOJI for r in p["reaction"]): raise No(400, "Bad Request: REACTION_INVALID")
        return True
    for k in ("photo", "video", "audio", "voice", "document"):
        if method == "send" + k.capitalize():
            v = p.get(k, "")
            if v.startswith("attach://"):
                if v[9:] not in up: raise No(400, "Bad Request: there is no such part")
            elif not v.startswith("http"): raise No(400, "Bad Request: wrong remote file identifier specified")
    if method.startswith("send") and method != "sendChatAction":
        b["message"] += 1; return {"message_id": b["message"], "date": int(time.time()), "chat": {"id": int(p["chat_id"]), "type": "private"}, "text": p.get("text", "")}
    return True
def person(u): return {"id": u["id"], "is_bot": False, "first_name": u.get("first_name", "Ali"), **{k: u[k] for k in ("last_name", "username", "language_code") if k in u}}
class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(me, *a): pass
    def out(me, code, x, kind="application/json"):
        b = x if isinstance(x, bytes) else json.dumps(x).encode(); me.send_response(code); me.send_header("Content-Type", kind); me.send_header("Content-Length", str(len(b))); me.end_headers(); me.wfile.write(b)
    def raw(me):
        if me.headers.get("Transfer-Encoding") == "chunked":
            b = b""
            while True:
                n = int(me.rfile.readline().strip() or b"0", 16); b += me.rfile.read(n); me.rfile.readline()
                if n == 0: return b
        return me.rfile.read(int(me.headers.get("Content-Length") or 0))
    def do_GET(me):
        u = urllib.parse.urlsplit(me.path); q = dict(urllib.parse.parse_qsl(u.query))
        if u.path == "/_calls": b = bot(q["token"]); l = b["calls"][int(q.get("after", 0)):]; return me.out(200, {"n": len(b["calls"]), "calls": l, "hook": b["hook"], "secret": b["secret"], "commands": b["commands"], "menu": b.get("menu"), "waiting": len(b["queue"])})
        m = re.fullmatch(r"/file/bot([^/]+)/(.+)", u.path)
        if m:
            bot(m[1]); f = next((f for f in files.values() if f["path"] == urllib.parse.unquote(m[2])), None)
            return me.out(200, f["data"], "application/octet-stream") if f else me.out(404, {"ok": False})
        me.out(404, {"ok": False, "error_code": 404, "description": "Not Found"})
    def do_POST(me):
        raw = me.raw(); path = urllib.parse.urlsplit(me.path).path
        if path.startswith("/_"): return me.control(path[2:], raw)
        m = re.fullmatch(r"/bot([^/]+)/(\w+)", path); up = {}
        try:
            if not m: raise No(404, "Not Found")
            b = bot(m[1]); kind = me.headers.get("Content-Type", "")
            if kind.startswith("multipart/"):
                p = {}
                for x in BytesParser(policy=POLICY).parsebytes(b"Content-Type: " + kind.encode() + b"\r\n\r\n" + raw).iter_parts():
                    d = x.get_payload(decode=True); name = x.get_param("name", header="content-disposition")
                    if x.get_filename(): up[name] = {"name": x.get_filename(), "size": len(d), "head": d[:16].hex()}
                    else:
                        t = d.decode(); p[name] = json.loads(t) if t[:1] in "{[" else t
            else: p = json.loads(raw or b"{}")
            note = {"method": m[2], "in": p, "files": up, "ok": False}
            if m[2] != "getUpdates": b["calls"].append(note)
            r = call(b, m[2], p, up); note["ok"] = True
            if isinstance(r, dict) and "message_id" in r: note["message_id"] = r["message_id"]
            me.out(200, {"ok": True, "result": r})
        except No as e: me.out(e.code, {"ok": False, "error_code": e.code, "description": e.text, **({"parameters": {"retry_after": e.after}} if e.after else {})})
    def control(me, act, raw):
        x = json.loads(raw); b = bot(x["token"]); u = x.get("user") or {}; who = str(u.get("id", ""))
        if act == "set":
            for k in ("http", "slow", "username", "biz"):
                if k in x: b[k] = x[k]
            if "http" in x and not x["http"]: b["hook"] = ""
            return me.out(200, {"ok": True})
        if act == "file": files[x["id"]] = {"data": bytes.fromhex(x["hex"]), "path": x["path"], "big": x.get("big")}; return me.out(200, {"ok": True})
        if act == "say":
            b["started"][who] = True; b["message"] += 1; biz = x.get("business"); mid = x.get("message_id") or b["message"]
            m = {"message_id": mid, "from": person(x.get("from") or u), "chat": {"id": u["id"], "type": x.get("chat", "private"), "first_name": u.get("first_name", "Ali")}, "date": int(time.time()), **x.get("message", {})}
            if biz: m["business_connection_id"] = biz; b["biz"] = biz
            code = update(b, ("business_message" if biz else "message") if not x.get("edit") else "edited_message", m); return me.out(200, {"message_id": mid, "code": code})
        if act == "press": code = update(b, "callback_query", {"id": str(time.time_ns()), "from": person(u), "chat_instance": "1", "data": x["data"], "message": {"message_id": x.get("message_id", 1), "chat": {"id": u["id"], "type": "private"}, "date": int(time.time()), "text": "x"}}); return me.out(200, {"code": code})
        if act == "block":
            on = x.get("on", True); (b["blocked"].add if on else b["blocked"].discard)(who)
            code = None if x.get("quiet") else update(b, "my_chat_member", {"chat": {"id": u["id"], "type": "private"}, "from": person(u), "date": int(time.time()), "old_chat_member": {"status": "member" if on else "kicked", "user": {"id": b["id"]}}, "new_chat_member": {"status": "kicked" if on else "member", "user": {"id": b["id"]}}}); return me.out(200, {"code": code})
        if act == "raw": return me.out(200, {"code": update(b, x["kind"], x["body"])})
        me.out(404, {})
class S(http.server.ThreadingHTTPServer): daemon_threads = True; request_queue_size = 64
if __name__ == "__main__": S(("127.0.0.1", 9850), H).serve_forever()
