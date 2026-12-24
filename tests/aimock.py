#!/usr/bin/env python3
"""A stand-in for the Claude API on :9200, for development and tests. It checks requests like the real one and follows simple rules:
the passages it is given are its knowledge, and words of the customer make it use tools. Requests are kept at GET /_log.
POST /_next {"status":529} or {"stop":"refusal"} or {"wait":3} changes the next answer, {"times":2} the next two."""
import http.server, json, re, threading, time
log, lock, nxt, seq = [], threading.Lock(), [], [0]
KEY = "sk-ant-dev-key"
class Bad(Exception): pass
def words(t): return {w for w in re.findall(r"\w+", t.lower()) if len(w) > 3}
def check(b):
    if b.get("model") not in ("claude-opus-5-6", "claude-sonnet-5-6", "claude-haiku-5-5"): raise Bad("model: not found")
    for k in ("temperature", "top_p", "top_k"):
        if k in b: raise Bad(k + ": not supported")
    if b.get("tool_choice", {}).get("type") in ("any", "tool"): raise Bad("tool_choice: not supported")
    if not isinstance(b.get("max_tokens"), int): raise Bad("max_tokens: required")
    ms = b.get("messages") or []
    if not ms or ms[0]["role"] != "user": raise Bad("messages: first message must use the user role")
    if ms[-1]["role"] == "assistant": raise Bad("messages: prefill is not supported")
    for a, c in zip(ms, ms[1:]):
        want = {x["id"] for x in a["content"] if x["type"] == "tool_use"} if a["role"] == "assistant" else set()
        got = {x["tool_use_id"] for x in c["content"] if x["type"] == "tool_result"}
        if want != got: raise Bad("messages: tool_use ids were found without tool_result blocks")
    for m in ms:
        if not m["content"]: raise Bad("messages: content must be non-empty")
        for x in m["content"]:
            if x["type"] == "text" and not x["text"].strip(): raise Bad("messages: text content blocks must be non-empty")
    names = [t["name"] for t in b.get("tools", [])]
    if len(set(names)) != len(names): raise Bad("tools: Tool names must be unique.")
    for t in b.get("tools", []):
        s = t["input_schema"]
        if not re.match(r"^[a-zA-Z0-9_-]{1,64}$", t["name"]) or s.get("type") != "object": raise Bad("tools: invalid")
        if t.get("strict") and (s.get("additionalProperties") is not False or set(s.get("required", [])) != set(s.get("properties", {}))): raise Bad("tools: strict schema")
def think(b):
    tools = {t["name"] for t in b.get("tools", [])}; sysm = "".join(x["text"] for x in b.get("system", [])); ms = b["messages"]; last = ms[-1]["content"]
    use = lambda n, **k: [{"type": "tool_use", "id": f"toolu_{seq[0]}", "name": n, "input": k}]
    say = lambda t, c=None: [{"type": "text", "text": t, "citations": c or None}]
    if "tools" not in b:
        t = "\n".join(x.get("text", "") for x in last)
        if "Translate the text" in sysm: return say("[" + re.search(r"into ([^.]+)\.", sysm)[1] + "] " + t)
        if "improve messages" in sysm: return say(t.strip().capitalize().rstrip(".") + ".")
        if "summarise" in sysm: return say("• " + " / ".join(l.split(": ", 1)[1] for l in t.splitlines() if " Customer: " in l)[:200])
        if "knowledge base of a company" in sysm:
            l = [l.split(": ", 1)[1] for l in t.splitlines() if " Colleague: " in l]; return say(l[-1] if l else "NONE")
        if (b.get("output_config") or {}).get("format"): return say(json.dumps(shape(b["output_config"]["format"]["schema"], t)))
        return say("The connection works.")
    done = [x for m in ms for x in m["content"] if x["type"] == "tool_use"]
    res = [x for x in last if x["type"] == "tool_result"]
    q = [m for m in ms if m["role"] == "user" and any(x["type"] == "text" for x in m["content"])][-1]
    txt = [x["text"] for x in q["content"] if x["type"] == "text" and not x["text"].startswith("[Now:")]; ask = " ".join(txt).lower()
    found = [x for x in q["content"] if x["type"] == "search_result"] + [y for r in res for y in (r["content"] if isinstance(r.get("content"), list) else []) if y["type"] == "search_result"]
    called = [d["name"] for d in done]; turn = called if res else []
    if any(x["type"] == "image" for x in q["content"]) and not turn: return say("I see your picture.")
    if re.search(r"\b(person|human|agent|angry|insan)\b", ask) and "hand_over" not in turn: return use("hand_over", reason="The customer asks for a person", summary="Asked: " + txt[-1][:150])
    if "hand_over" in turn: return say("A colleague will answer you here.")
    out = lambda: (lambda t: t if isinstance(t, str) else " ".join(x.get("text", "") for x in t))(res[-1]["content"])
    svc = {t["name"]: t for t in b.get("tools", []) if re.match(r"^(order|booking|lead|request)_\d+$", t["name"])}
    if turn and turn[-1] == "pass_to": return [{"type": "text", "text": " "}] if False else []
    for t in b.get("tools", []):  # another assistant is responsible: words of its topic
        if t["name"] == "pass_to" and not turn:
            for part in t["description"].split("The others: ")[1].split(" | "):
                n, topic = part.split(": ", 1)
                if words(topic) & words(ask): return use("pass_to", assistant=n)
    if turn and turn[-1] in svc:
        t = out()
        if "Everything is there" in t: return say("Please check this.")
        pr = re.search(r"Problems: (.*)", t); mi = re.search(r"Still missing: (.*)\. Ask", t)
        return say(((pr[1] + " ") if pr else "") + ("Please tell me: " + mi[1] + "?" if mi else ""))
    if turn and turn[-1] in ("my_requests", "cancel_request", "show_pictures") or turn and turn[-1].startswith("free_times"): return say(out())
    m = re.search(r"cancel (\w+)", ask)
    if m and "cancel_request" in tools: return use("cancel_request", number=m[1].upper(), reason="")
    if "where is my" in ask and "my_requests" in tools: return use("my_requests")
    m = re.search(r"free on ([\d-]+)", ask); ft = [t for t in tools if t.startswith("free_times")]
    if m and ft: return use(ft[0], day=m[1])
    given = {k.strip(): v.strip() for k, v in re.findall(r"([\w -]+?)\s*[=:]\s*([^,\n]+)", "\n".join(txt))}  # "city: Lahore, size: M"
    buy = re.findall(r"(\d+) x ([^,\n]+?)(?: in ([^,\n]+))?(?=,|\n|$)", "\n".join(txt))
    if buy and any(k.startswith("order") for k in svc):
        if len([1 for c in turn if c == "find_products"]) < len(buy): return use("find_products", query=buy[len([1 for c in turn if c == "find_products"])][1])
    if svc and (given or buy):
        for n, t in svc.items():
            p = t["input_schema"]["properties"]; f = {k: next((v for g, v in given.items() if "f_" + g.lower().replace(" ", "_") == k or d["description"].lower().startswith(g.lower() + ":")), "") for k, d in p.items() if k != "items"}
            if not any(f.values()) and not (buy and "items" in p): continue
            if "items" in p:
                f["items"] = []; got = [r for m2 in ms for r in m2["content"] if r["type"] == "tool_result"][-len(buy):] if buy else []
                for (qty, name, opt), r in zip(buy, got):
                    t2 = r["content"] if isinstance(r["content"], str) else " ".join(x.get("text", "") for x in r["content"])
                    i = re.search(r"\[id (\d+)\]", t2); o = re.search(re.escape(opt) + r" \[option (\S+?)\]", t2, re.I) if opt else None
                    if not i: return say("We do not have " + name + ".")
                    f["items"].append({"item_id": int(i[1]), "option": o[1] if o else opt, "quantity": int(qty)})
            return use(n, **f)
    if re.search(r"\b(price|picture|stock|do you have)\b", ask) and "find_products" in tools and "find_products" not in turn: return use("find_products", query=re.sub(r"\b(price|picture|stock|do|you|have|of|the|is|in|a|send|what)\b", " ", ask))
    if turn and turn[-1] == "find_products":
        i = re.search(r"\[id (\d+)\]", out())
        if "picture" in ask and i: return use("show_pictures", ids=[int(i[1])])
        if i: return say("Here is what I found: " + out()[:600])
    m = re.search(r"Still open: (.*?)\. (?:Latest|$)|Still open: (.*)", "".join(x["text"] for x in q["content"] if x["type"] == "text" and x["text"].startswith("[Now:")))
    if m and ask.strip() == "confirm": return say(m[1] or m[2])
    if "this one" in ask: return say("About: " + " ".join(x["text"] for x in q["content"] if x["type"] == "text" and x["text"].startswith("[Now:"))[:1500])
    if "my order" in ask and "find_orders" in tools and "find_orders" not in turn: return use("find_orders")
    if "parcel" in ask and "track_parcel" in tools and "track_parcel" not in turn: return use("track_parcel", number=(re.findall(r"\d+", ask) or ["1"])[0])
    m = re.search(r"my name is (\w+)", ask)
    if m and "save_details" in tools and "save_details" not in turn: return use("save_details", name=m[1].title(), phone="", email="", city="", note="")
    if "complain" in ask and "open_ticket" in tools and "open_ticket" not in turn: return use("open_ticket", subject="Complaint", details=txt[-1])
    if "how much" in ask and "show_products" in tools and "show_products" not in turn: return use("show_products", query=ask)
    if turn and turn[-1] in ("find_orders", "track_parcel", "show_products"):
        t = res[-1]["content"]; t = t if isinstance(t, str) else " ".join(x.get("text", "") for x in t)
        if "has nothing like that" not in t: return say("Here is what I found: " + t[:600])
    if turn and turn[-1] in ("save_details", "open_ticket"): return say("Thank you, I have saved that.")
    if re.fullmatch(r"\W*(hi|hello|salam|thanks|thank you)\W*", ask): return say("Hello! How can I help you?")
    w = words(ask); best = max(found, key=lambda s: len(w & words(s["title"] + " " + s["content"][0]["text"])), default=None)
    if best and w & words(best["title"] + " " + best["content"][0]["text"]):
        t = best["content"][0]["text"]
        s = max(re.split(r"(?<=[.!?])\s+", t), key=lambda x: len(w & words(x)))
        return say(s.strip(), [{"type": "search_result_location", "cited_text": s, "source": best["source"], "title": best["title"], "search_result_index": 0, "start_block_index": 0, "end_block_index": 1}])
    if "search_knowledge" not in turn: return use("search_knowledge", query=ask[:200])
    if "note_open_question" not in turn: return use("note_open_question", question=txt[-1][:200].rstrip("?") + "?")
    return say("I am sorry, I do not know that. Shall I ask a colleague?")
def shape(s, t):
    if s.get("enum"): return s["enum"][0]
    k = s.get("type")
    if k == "object": return {n: shape(x, t) if n not in ("text",) else "Fresh news: " + t.strip()[:120] for n, x in s["properties"].items()}
    if k == "array": return [shape(s["items"], t) for _ in range(3)]
    return {"string": "Sample", "number": 1, "integer": 1, "boolean": True}[k]
class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *a): pass
    def out(self, code, o):
        b = json.dumps(o).encode(); self.send_response(code); self.send_header("Content-Type", "application/json"); self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
    def do_GET(self): self.out(200, log[-200:])
    def do_POST(self):
        b = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)) or b"{}")
        if self.path == "/_next": nxt.extend([b] * b.get("times", 1)); return self.out(200, {})
        err = lambda c, t, m: self.out(c, {"type": "error", "error": {"type": t, "message": m}})
        if KEY not in (self.headers.get("x-api-key"), (self.headers.get("Authorization") or "").removeprefix("Bearer ")): return err(401, "authentication_error", "invalid x-api-key")
        if not self.path.startswith("/v1/messages"): return err(404, "not_found_error", "Not found")
        with lock: seq[0] += 1; n = nxt.pop(0) if nxt else {}
        log.append({"body": b, "beta": self.headers.get("anthropic-beta")})
        if n.get("status"): return err(n["status"], "overloaded_error", "Overloaded")
        time.sleep(n.get("wait", 0))
        try: check(b)
        except Bad as e: return err(400, "invalid_request_error", str(e))
        c = think(b); stop = n.get("stop") or ("tool_use" if c and c[0]["type"] == "tool_use" else "end_turn"); size = len(json.dumps(b)) // 4
        self.out(200, {"id": f"msg_{seq[0]}", "type": "message", "role": "assistant", "model": b["model"], "content": [] if stop == "refusal" else c, "stop_reason": stop, "stop_sequence": None,
                       "usage": {"input_tokens": size // 3, "output_tokens": len(json.dumps(c)) // 4, "cache_read_input_tokens": size - size // 3, "cache_creation_input_tokens": 0}})
if __name__ == "__main__": http.server.ThreadingHTTPServer(("127.0.0.1", 9200), H).serve_forever()
