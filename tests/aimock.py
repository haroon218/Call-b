#!/usr/bin/env python3
"""A stand-in for the Claude API on :9200, and under /oai/v1 for services that speak the format of OpenAI, for development and tests. It checks requests like the real one and follows simple rules:
the passages it is given are its knowledge, and words of the customer make it use tools. Requests are kept at GET /_log.
POST /_next {"status":529} or {"stop":"refusal"} or {"wait":3} changes the next answer, {"times":2} the next two."""
import os
import base64, cmath, struct, http.server, json, re, subprocess, threading, time, urllib.parse
log, lock, nxt, seq = [], threading.Lock(), [], [0]
KEY = "sk-ant-dev-key"; OKEY = "sk-other-dev-key"; oai_log, oai_nxt, say, heard = [], [], [], []; tones, broken = {}, []
class Bad(Exception): pass
def words(t): return {w for w in re.findall(r"\w+", t.lower()) if len(w) > 3}
def tone(w):
    """The text that belongs to the pitch of a sound, set with POST /_tones {"400":"Hello"}. A pause between two tones splits them."""
    n = len(w) // 2; a = struct.unpack(f"<{n}h", w[:n * 2]); out = []
    for i in range(0, n - 1600, 1600):
        p = a[i:i + 1600]
        if max(p) < 700: continue
        best = max(tones, key=lambda f: abs(sum(x * cmath.exp(-2j * cmath.pi * float(f) * k / 8000) for k, x in enumerate(p[::2]))))
        out.append(best)
    keep = [f for f in dict.fromkeys(out) if out.count(f) >= 4]; return " ".join(tones[f] for f in keep)
def review(sysm, t):
    """Scores a call by simple rules: words in quotes of a question must be said by the agent; "When the customer says" makes it depend on the customer."""
    l = [re.match(r"\[(\d+)\] [\d:]+ (Customer|Agent|Somebody|AI)[^:]*: (.*)", x) for x in t.splitlines()]; l = [m.groups() for m in l if m]; out = []
    for m in re.finditer(r"\n(\d+)\. (.*) \(0 to ([\d.]+) points\)", sysm):
        n, q, most = int(m[1]), m[2], float(m[3]); quoted = re.findall("“([^”]+)”", q); cond = quoted.pop(0) if q.startswith("When") else None
        applies = not cond or any(w == "Customer" and cond.lower() in x.lower() for _, w, x in l)
        hit = next((int(i) for i, w, x in l if w == "Agent" and quoted and quoted[0].lower() in x.lower()), 0)
        out.append({"question": n, "why": "It was said." if hit else "It was not said.", "line": hit, "applies": applies, "points": most if hit else 0})
    return {"answers": out, "comment": "Good start." if any(o["points"] for o in out) else "Follow the steps."}
def note(s, t):
    l = [re.match(r"\[(\d+)\] [\d:]+ (Customer|Agent|Somebody|AI)[^:]*: (.*)", x) for x in t.splitlines()]; l = [m.groups() for m in l if m]; low = t.lower()
    first = next((x for _, w, x in l if w in ("Customer", "Somebody")), "")
    r = {"summary": "The customer said: " + first, "topic": "Broken lamp" if "broken" in low else "Opening hours", "reason": first, "result": "open" if "tomorrow" in low else "solved", "mood": "unhappy" if "broken" in low else "happy",
         "next_steps": [{"text": "Send a new lamp tomorrow", "who": "us"}] if "tomorrow" in low else [], "good": "You said hello.", "better": "Say your name."}
    if "agent_lines" in s["properties"]: r["agent_lines"] = [int(i) for i, w, x in l if "northwind" in x.lower() or "we " in x.lower()]
    return {k: r[k] for k in s["required"]}
def customer(sysm, ms, use, say, phone):
    """Plays the customer of a practice: brings up one doubt after the other, thanks for "anything else" and leaves after rude words."""
    part = lambda k: (re.search(f"<{k}>\n(.*?)\n</{k}>", sysm, re.S) or ["", ""])[1]
    word = lambda m: " ".join(x.get("text", "") for x in m["content"]) if not isinstance(m["content"], str) else m["content"]
    if phone and ms[-1]["content"][0]["type"] == "tool_result": return []
    mine = " ".join(word(m) for m in ms if m["role"] == "assistant"); low = word(ms[-1]).lower(); over, ok, why = False, False, ""
    todo = [x for x in part("doubts_and_surprises").split("\n") if x and x not in mine]; begin = part("your_first_words") or part("what_happened").split(".")[0] + "."
    if "nobody has said anything" in low: t = "Hello, are you still there?"
    elif "still nobody" in low: t, over, why = "Then I hang up. Goodbye.", True, "Nobody spoke to me."
    elif "stupid" in low: t, over, why = "I do not let you talk to me like that. Goodbye.", True, "They were rude."
    elif "anything else" in low: t, over, ok, why = "No, thank you. Goodbye!", True, True, "My problem is solved."
    elif "you pick it up" in low: t = "Hello?"
    elif "order number" in low: t = "My order number is 2208."
    elif not mine: t = begin
    elif todo: t = todo[0]
    else: t = "All right. And what happens next?"
    if phone: return say(t) + (use("end_call", satisfied=ok, why=why) if over else [])
    return say(json.dumps({"text": t, "over": over, "satisfied": ok, "why": why}))
def trainer(sysm, t):
    """Points: full for a question when the employee used a word of its first three words or says sorry, hello, next or a number, otherwise a third."""
    l = [re.match(r"\[(\d+)\] [\d:]+ (Customer|Employee): (.*)", x) for x in t.splitlines()]; l = [m.groups() for m in l if m]; mine = [(int(i), x.lower()) for i, w, x in l if w == "Employee"]; out = []
    keys = {"Greeting": "hello|welcome|northwind", "Finds": "\\?|number", "Helps": "send|look|offer|new", "Handles": "sorry|understand", "Ends": "tomorrow|today|anything else"}
    for m in re.finditer(r"\n(\d+)\. (.*) \(0 to ([\d.]+) points\)", sysm):
        k = next((v for a, v in keys.items() if m[2].startswith(a)), m[2].split()[0].lower()); hit = next((i for i, x in mine if re.search(k, x)), 0)
        out.append({"question": int(m[1]), "why": "You did this." if hit else "This was missing.", "line": hit, "applies": True, "points": float(m[3]) if hit else float(m[3]) / 3})
    return {"answers": out, "good": "You were quick.", "better": "Say what happens next.", "line": mine[-1][0] if mine else 0, "example": "I send it today. Is there anything else I can do for you?"}
def adviser(t):
    """Advice for a customer journey, from the numbers in the report."""
    r = json.loads(re.search(r"<report>\n(.*)\n</report>", t, re.S)[1]); s = [x for x in r["steps"] if not x["skip"]]; i = max(range(1, len(s)), key=lambda k: s[k - 1]["n"] - s[k]["n"]); a, b = s[i - 1], s[i]
    return {"summary": f"{a['n']:.0f} people came to “{a['name']}”, and {b['n']:.0f} of them went on to “{b['name']}”. Most people are lost there. {r['may_still_go_on']:.0f} people still have time to go on.",
        "ideas": [{"title": "Contact those who stopped", "text": f"Call the people who stopped after “{a['name']}”, the newest first. They showed interest a short time ago.", "use": "group"}, {"title": "Remind them by itself", "text": f"Send a message when somebody has not come to “{b['name']}” after two days.", "use": "automation"}, {"title": "Look at the first answer", "text": "Compare how fast your team answers on the days when many people stop.", "use": "chat"}]}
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
REPORT = {"name": "", "list": "", "show": "number", "numbers": [], "split_by": "", "step": "", "across": "", "across_step": "", "only": [], "time": "", "period": "30d", "from": "", "to": "", "order": "high", "top": 0, "compare": False, "columns": []}
def num(what="count", field="", label="", only=(), by=""): return {"what": what, "field": field, "divide_by": by, "label": label, "only": list(only)}
def data(ms, sysm, use, say):
    """Questions about the numbers of a company. A question may also carry the report itself as JSON."""
    q = [m for m in ms if m["role"] == "user" and any(x["type"] == "text" for x in m["content"])][-1]; i = ms.index(q); txt = " ".join(x["text"] for x in q["content"] if x["type"] == "text"); ask = txt.lower()
    word = lambda x: x if isinstance(x, str) else " ".join(y.get("text", "") for y in x)
    got = [(u, r) for m, n in zip(ms[i + 1:], ms[i + 2:]) if m["role"] == "assistant" for u in m["content"] if u["type"] == "tool_use" for r in n["content"] if r["type"] == "tool_result" and r["tool_use_id"] == u["id"]]
    made = [(u, r) for u, r in got if u["name"] == "report"]
    if "weather" in ask: return say("Your company does not record the weather, so I cannot count that.")
    m = re.search(r"\{.*\}", txt, re.S); seen = [word(r["content"]) for u, r in got if u["name"] == "fields"]
    if m: want = [json.loads(m[0])]
    elif "city refused" in ask: want = [{"name": "Cancelled orders by city", "list": "orders", "show": "bars", "numbers": [num(label="Refused orders")], "split_by": "city", "only": [{"field": "status", "is": "is", "values": ["cancelled"]}], "period": "last_month"}]
    elif "vip" in ask:
        v = re.search(r"(?m)^VIP: .*?(\d+)", sysm); want = [{"name": "Orders of VIP", "list": "orders", "numbers": [num(label="Orders")], "only": [{"field": "amount", "is": "gt", "values": [v[1] if v else "1"]}], "period": "365d"}]
    elif "how many calls did we miss" in ask: want = [{"name": "Missed calls", "list": "calls", "numbers": [num(label="Missed calls", only=[{"field": "result", "is": "is", "values": ["missed"]}]), num(label="All calls")], "period": "30d", "compare": True}, {"name": "Calls by hour", "list": "calls", "show": "columns", "numbers": [num(label="Calls")], "split_by": "started_at", "step": "clock", "period": "30d", "order": "name"}]
    elif ask.startswith("and by "):
        d = json.JSONDecoder().raw_decode(word(ms[i - 1]["content"]).split("made with ")[-1])[0]; f = ask.split("and by ")[1].strip("? ")
        want = [{"name": "By " + f, "list": d["data"], "show": "bars", "numbers": [num(label="Refused orders")], "split_by": f, "only": [{"field": c["f"], "is": c["o"], "values": c["v"] if isinstance(c["v"], list) else [c["v"]]} for c in d["conds"]], "period": d["period"]}]
    else: want = [{"name": "Orders", "list": "orders", "numbers": [num(label="Orders")]}]
    if not seen: return use("fields", list=want[0]["list"])
    if len(made) < len(want) and not (made and made[-1][1].get("is_error")): return use("report", **{**REPORT, **want[len(made)]})
    if made[-1][1].get("is_error"): return say("This cannot be counted: " + word(made[-1][1]["content"]))
    l = word(made[0][1]["content"]).splitlines()
    if "city refused" in ask and len(l) > 2:
        r = [x.split(" | ") for x in l[2:] if " | " in x and not x.startswith("Total")]; r = [x for x in r if len(x) == 2]; named = [x for x in r if x[0] != "None"]
        if named: return say(f"{named[0][0]} refused the most orders last month: **{named[0][1]}**." + (f" {named[1][0]} follows with {named[1][1]}." if len(named) > 1 else "") + (f" {r[0][1]} orders have no city, so the real order may differ." if r[0][0] == "None" else ""))
    return say("**" + l[0] + "**. " + " / ".join(l[1:4]))
def think(b):
    tools = {t["name"] for t in b.get("tools", [])}; sysm = "".join(x["text"] for x in b.get("system", [])); ms = b["messages"]; last = ms[-1]["content"]
    use = lambda n, **k: [{"type": "tool_use", "id": f"toolu_{seq[0]}", "name": n, "input": k}]
    say = lambda t, c=None: [{"type": "text", "text": t, "citations": c or None}]
    if "tools" not in b:
        t = "\n".join(x.get("text", "") for x in last)
        if "Translate the text" in sysm: return say("[" + re.search(r"into ([^.]+)\.", sysm)[1] + "] " + t)
        if sysm.startswith("You play a customer"): return customer(sysm, ms, use, say, False)
        if "encouraging trainer" in sysm: return say(json.dumps(trainer(sysm, t)))
        if "way of customers through the steps" in sysm: return say(json.dumps(adviser(t)))
        if sysm.startswith("You write cases"):
            l = [x.split(": ", 1)[1] for x in t.splitlines() if re.match(r"\[\d+\].*Customer", x)]; w = l[0] if l else t.strip().split("\n")[0]
            return say(json.dumps({"name": ("From a call: " if l else "") + w[:60], "about": "A customer contacts you.", "starts": "customer", "person": "Hina Shah, a customer", "mood": "angry" if "angry" in t.lower() else "calm", "level": "normal", "opening": w[:200], "situation": "The customer says: " + w[:300], "facts": "Order number 7001.", "turns": "You ask how long it takes.", "goal": "You know what happens next.", "answers": "", "language": "English"}))
        if "first words of a report" in sysm: return say("In short: " + " ".join(t.split("\n\n", 1)[1].split())[:200])
        if "improve messages" in sysm: return say(t.strip().capitalize().rstrip(".") + ".")
        if "summarise" in sysm: return say("• " + " / ".join(l.split(": ", 1)[1] for l in t.splitlines() if " Customer: " in l)[:200])
        if "knowledge base of a company" in sysm:
            l = [l.split(": ", 1)[1] for l in t.splitlines() if " Colleague: " in l]; return say(l[-1] if l else "NONE")
        if "A caller answered a question" in sysm: # an option fits when one word of the caller is in it, with a few words that mean the same
            said = t.split("The caller said: ")[1].lower().replace("sofa", "sales").replace("kharab", "support"); o = re.findall(r"(?m)^(\S+): (.*)$", t.split("Options:")[1].split("The caller said")[0])
            return say(json.dumps({"option": next((k for k, x in o if words(said) & words(x)), "none")}))
        if "You check the quality of a phone call" in sysm: return say(json.dumps(review(sysm, t)))
        if "You read what was said in a phone call" in sysm: return say(json.dumps(note(b["output_config"]["format"]["schema"], t)))
        if (b.get("output_config") or {}).get("format"): return say(json.dumps(shape(b["output_config"]["format"]["schema"], t)))
        return say("The connection works.")
    if sysm.startswith("You play a customer"): return customer(sysm, ms, use, say, True)
    if {"fields", "report"} <= tools: return data(ms, sysm, use, say)
    done = [x for m in ms for x in m["content"] if x["type"] == "tool_use"]
    res = [x for x in last if x["type"] == "tool_result"]
    q = [m for m in ms if m["role"] == "user" and any(x["type"] == "text" for x in m["content"])][-1]
    txt = [x["text"] for x in q["content"] if x["type"] == "text" and not x["text"].startswith("[Now:")]; ask = " ".join(txt).lower()
    found = [x for x in q["content"] if x["type"] == "search_result"] + [y for r in res for y in (r["content"] if isinstance(r.get("content"), list) else []) if y["type"] == "search_result"]
    called = [d["name"] for d in done]; turn = called if res else []
    if any(x["type"] == "image" for x in q["content"]) and not turn: return say("I see your picture.")
    if re.search(r"\b(person|human|agent|angry|insan)\b", ask) and "hand_over" not in turn: return use("hand_over", reason="The customer asks for a person", summary="Asked: " + txt[-1][:150])
    out = lambda: (lambda t: t if isinstance(t, str) else " ".join(x.get("text", "") for x in t))(res[-1]["content"])
    if "end_call" in tools:  # on the phone
        if "hand_over" in turn and "Not possible" in out(): return say(out().split(": ", 1)[1].split(". Say")[0].capitalize() + ". When may a colleague call you?")
        if "hand_over" in turn: return say("I connect you with a colleague now.") if ms[-2]["content"][0]["type"] == "tool_use" else []
        if "end_call" in turn: return []
        if turn and turn[-1] in ("confirm_request", "verify_caller"): return say(re.sub(r"^Done\. Say this to the caller in your own words: ", "", out()))
        if turn and turn[-1] == "order_decision": return say("Thank you, that is noted. Goodbye!") + use("end_call")
        if "save_result" in tools:  # a call for a campaign: the words of the person decide
            if turn and turn[-1] == "voicemail_reached": return say(out().split("nothing else: ")[1]) if "nothing else: " in out() else []
            if turn and turn[-1] == "save_result": return say(out().split(". Now")[0]) if re.search("Not saved|did not fit|Not known yet", out()) else say("Thank you. Goodbye!") + use("end_call")
            if turn and turn[-1] == "hand_over": return say(out())
            sp = next(t for t in b["tools"] if t["name"] == "save_result")["input_schema"]["properties"]; low = txt[-1].lower()
            if "leave a message" in low: return use("voicemail_reached")
            k = "Do not call again" if "never call" in low else "Call back later" if "call me" in low else "Not interested" if "not interested" in low else "Interested" if "interested" in low else ""
            if k:
                at = re.search(r"call me at (\S+)", low); f = {n: next((v.strip() for g, v in re.findall(r"([\w ]+?): ([^,]+)", txt[-1]) if d.get("description", "").lower().startswith(g.strip().lower() + ".")), "") for n, d in sp.items() if n.startswith("answer_")}
                return use("save_result", outcome=k, call_again=at[1].upper() if at else "", who="colleague" if "colleague" in low else "me", note="They said: " + txt[-1][:100], **f)
        if re.search(r"\b(bye|goodbye)\b", ask) and not turn: return say("Thank you for calling. Goodbye!") + use("end_call")
        m = re.search(r"\b(confirm|cancel|change) (it|the)\b", ask)
        if m and "order_decision" in tools and not turn: return use("order_decision", decision={"confirm": "confirmed", "cancel": "cancelled", "change": "change_requested"}[m[1]], note="another colour" if m[1] == "change" else "")
        if re.match(r"\W*yes\b", ask) and "confirm_request" in tools and not turn: return use("confirm_request")
        m = re.search(r"my order number is (\w+)", ask)
        if m and "verify_caller" in tools and not turn: return use("verify_caller", number=m[1].upper())
        if "tell me a story" in ask: return say("Once upon a time there was a small wooden table. It stood in a quiet workshop near the river. Every evening the carpenter came and spoke to it. One day a family took it to their home. There it lived happily for many years.")
    if "hand_over" in turn: return say("A colleague will answer you here.")
    svc = {t["name"]: t for t in b.get("tools", []) if re.match(r"^(order|booking|lead|request)_\d+$", t["name"])}
    if turn and turn[-1] == "pass_to": return [{"type": "text", "text": " "}] if False else []
    for t in b.get("tools", []):  # another assistant is responsible: words of its topic
        if t["name"] == "pass_to" and not turn:
            for part in t["description"].split("The others: ")[1].split(" | "):
                n, topic = part.split(": ", 1)
                if words(topic) & words(ask): return use("pass_to", assistant=n)
    if turn and turn[-1] in svc:
        t = out()
        if "Say this in short words" in t: return say("I have this: " + " ".join(t.split("use this tool again.")[1].split()) + ". Is that right?")
        if "Everything is there" in t: return say("Please check this.")
        pr = re.search(r"Problems: (.*)", t); mi = re.search(r"Still missing: (.*)\. Ask", t)
        return say(((pr[1] + " ") if pr else "") + ("Please tell me: " + mi[1] + "?" if mi else ""))
    if turn and turn[-1] in ("my_requests", "cancel_request", "payment_link", "track_parcel", "show_pictures") or turn and turn[-1].startswith("free_times"): return say(out())
    m = re.search(r"cancel (\w+)", ask)
    if m and "cancel_request" in tools: return use("cancel_request", number=m[1].upper(), reason="")
    if "how can i pay" in ask and "payment_link" in tools: return use("payment_link", number="")
    if turn and turn[-1] in ("parcel_choice", "return_ask"): return say(out())
    if "bring it again" in ask and "parcel_choice" in tools: return use("parcel_choice", choice="again", day="", address="", city="", phone="", nobody_came="nobody came" in ask, note="")
    if "send back" in ask and "return_look" in tools:
        n = (re.search(r"\bc?\d+\b", ask) or [""])[0].upper()
        if not turn: return use("return_look", order=n)
        if "line 0" not in out(): return say(out())
        why = next((x for x in re.search(r"why \((.*?)\)", out())[1].split(" | ") if x.lower() in ask), "I changed my mind")
        return use("return_ask", order=n, items=[{"line": 0, "quantity": 1}], reason=why, wish=next((w for w in ("credit", "exchange", "keep") if w in ask), "refund"), instead="the same in blue" if "exchange" in ask else "", words=ask[:200])
    if "where is my parcel" in ask and "track_parcel" in tools: m = re.search(r"[a-z]{0,3}-?\d{6,}\w*", ask); return use("track_parcel", number=m[0].upper() if m else "")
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
    if "parcel" in ask and "delivery_day" in tools and "delivery_day" not in turn: return use("delivery_day", number=(re.findall(r"\d+", ask) or ["1"])[0])
    if "parcel" in ask and "track_parcel" in tools and not {"track_parcel", "delivery_day"} & set(turn): return use("track_parcel", number=(re.findall(r"\d+", ask) or ["1"])[0])
    m = re.search(r"my name is (\w+)", ask)
    if m and "save_details" in tools and "save_details" not in turn: return use("save_details", name=m[1].title(), phone="", email="", city="", note="")
    if "complain" in ask and "open_ticket" in tools and "open_ticket" not in turn: return use("open_ticket", subject="Complaint", details=txt[-1], **({"category": "Damaged or broken" if "broken" in ask else "Something else"} if any(t["name"] == "open_ticket" and "category" in t["input_schema"]["properties"] for t in b["tools"]) else {}))
    if "how much" in ask and "show_products" in tools and "show_products" not in turn: return use("show_products", search=ask, text="Have a look:")
    if turn and turn[-1] in ("find_orders", "track_parcel", "delivery_day", "show_products"):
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
def letter(s, t):
    """An email of a campaign: one part of each kind that is allowed."""
    say = {"heading": "Warm light for long evenings", "text": "Hello {{first_name}},\n\nwe have something new: " + t.strip()[:160] + "\n\nCome and see it, or order it today.", "button": "See the new lamps", "coupon": "Your code for this week", "products": "See it"}
    return {"subject": "New light for your home", "second_subject": "{{first_name}}, these lamps are new", "preview": "Three lamps that make evenings longer", "parts": [{"type": k, "text": say[k]} for k in ("heading", "text", "coupon", "products", "button") if k in s["properties"]["parts"]["items"]["properties"]["type"]["enum"]]}
def blog(p, t):
    """What the AI writes for the blog: a real text, so that a page can show it. A script comes along to see that it is taken out."""
    text = "<p>A lamp over a table hangs 60 to 75 cm above it. Then nobody looks into the bulb, and the light still reaches every plate.</p><h2>How high should it hang?</h2><p>Measure from the top of the table to the lower edge of the shade. Hold the lamp there first and sit down before you drill.</p><h2>Which light is right?</h2><ul><li>2700 K for the evening</li><li>4000 K for work</li></ul><p>[Say here which lamp you like best]</p>"
    said = {"title": "How high should a lamp hang over the table?", "summary": "Between 60 and 75 cm above the table: then the light reaches every plate, and nobody looks into the bulb.", "body": ("<p>Short: 60 to 75 cm.</p>" if len(p) == 1 else text) + "<script>alert(1)</script>"}
    return {n: said[n] if n in said else [{"title": f"Idea {i}: light for small rooms", "word": "light small room", "why": "People who just moved."} for i in range(1, 9)] if n == "ideas" else [{"q": f"Question {i}?", "a": "Yes, that works."} for i in range(1, 4)] if n == "questions" else shape(x, t) for n, x in p.items()}
def shape(s, t):
    if "outcome" in s.get("properties", {}) and "mood" in s["properties"]: # they hung up before the result was saved
        return {**{k: "" for k in s["properties"]}, "summary": "They hung up early.", "topic": "Offer", "mood": "neutral", "outcome": "Not interested" if "no time" in t.lower() else ""}
    if set(s.get("properties", {})) == {"gist", "wants", "call_back", "urgent"}: # a message on the voicemail
        m = re.search(r"\+?\d[\d ]{6,}", t); return {"gist": t.strip().split(". ")[0].rstrip(".")[:90] + ".", "wants": "late delivery" if "delivery" in t.lower() else "question", "call_back": m[0].strip() if m else "", "urgent": "today" in t.lower()}
    if set(s.get("properties", {})) == {"title", "summary", "body", "alike"}: # a help article
        return {**blog({k: 1 for k in ("title", "summary", "body")}, t), "alike": ["gift card", "voucher"]}
    if s.get("type") == "object" and set(s["properties"]) in ({"body"}, {"title", "body"}, {"title", "summary", "body"}, {"ideas"}, {"questions"}): return blog(s["properties"], t)
    if "second_subject" in s.get("properties", {}): return letter(s, t)
    if s.get("enum"): return s["enum"][0]
    k = s.get("type")
    if k == "object": return {n: shape(x, t) if n not in ("text",) else "Fresh news: " + t.strip()[:120] for n, x in s["properties"].items()}
    if k == "array": return [shape(s["items"], t) for _ in range(3)]
    return {"string": "Sample", "number": 1, "integer": 1, "boolean": True}[k]
def oai(b):
    """Checks a request in the format of OpenAI and answers it with the same rules. "old-model" refuses every newer part of the format, one after the other."""
    if b.get("model") == "ear-chat":
        a = b["messages"][0]["content"][1]; assert a["type"] == "input_audio" and a["input_audio"]["format"] == "wav" and base64.b64decode(a["input_audio"]["data"])[:4] == b"RIFF"
        return 200, {"model": "ear-chat", "choices": [{"finish_reason": "stop", "message": {"role": "assistant", "content": say.pop(0) if say else "-"}}], "usage": {"prompt_tokens": 90, "completion_tokens": 9}}
    mo = b.get("model"); known = {"model", "messages", "max_tokens", "max_completion_tokens", "store", "reasoning_effort", "tools", "response_format", "stream", "stream_options"}
    if mo not in ("gpt-dev", "old-model", "gem-dev"): return 404, {"error": {"message": f"The model `{mo}` does not exist", "code": "model_not_found"}}
    if set(b) - known: return 400, {"error": {"message": f"Unknown parameter: {set(b) - known}"}}
    if mo == "old-model":
        for k in ("max_completion_tokens", "store", "reasoning_effort", "response_format", "stream_options"):
            if k in b: return 400, [{"error": {"message": "Invalid JSON payload received. Unknown name", "param": k}}]
        if any("strict" in t["function"] for t in b.get("tools", [])): return 422, {"detail": "tools.0.function.strict: Extra inputs are not permitted"}
        if any(isinstance(m["content"], list) for m in b["messages"]): return 400, {"message": "messages.1.content must be a string"}
    elif "max_tokens" in b: return 400, {"error": {"message": "Unsupported parameter: 'max_tokens'. Use 'max_completion_tokens' instead.", "param": "max_tokens"}}
    def blocks(t):
        out = []
        for part in re.split(r"\n\n(?=\[\[kb:\d+\]\] )|\n\n(?=\[Now:)|(?<=from the customer\.\])\n\n", t):
            k = re.match(r"\[\[(kb:\d+)\]\] (.*?)\n(.*)", part, re.S)
            if k and "\n\n" in k[3] and len(k[3].split("\n\n")) > 40: k = None
            out.append({"type": "search_result", "source": k[1], "title": k[2], "content": [{"type": "text", "text": k[3]}]} if k else {"type": "text", "text": part})
        return out
    ms, sysm = [], ""
    for m in b["messages"]:
        c = m["content"]
        if m["role"] == "system": sysm += c; continue
        if m["role"] == "tool":
            x = {"type": "tool_result", "tool_use_id": m["tool_call_id"], "content": blocks(c)}
            if ms[-1]["role"] == "user" and ms[-1]["content"][0]["type"] == "tool_result": ms[-1]["content"].append(x)
            else: ms.append({"role": "user", "content": [x]})
        elif m["role"] == "assistant":
            l = [{"type": "text", "text": c}] if c else []
            for t in m.get("tool_calls") or []:
                if mo == "gem-dev" and t.get("extra_content") != {"google": {"thought_signature": "sig" + t["id"]}}: return 400, {"error": {"message": "Function call is missing a thought_signature"}}
                l.append({"type": "tool_use", "id": t["id"], "name": t["function"]["name"], "input": json.loads(t["function"]["arguments"])})
            ms.append({"role": "assistant", "content": l})
        elif isinstance(c, list): ms.append({"role": "user", "content": [y for x in c for y in (blocks(x["text"]) if x["type"] == "text" else [{"type": "image"}])]})
        else: ms.append({"role": "user", "content": blocks(c)})
    q = {"model": "claude-opus-5-6", "max_tokens": 100, "system": [{"text": sysm}], "messages": ms}
    if b.get("tools"): q["tools"] = [{"name": t["function"]["name"], "description": t["function"]["description"], "input_schema": t["function"]["parameters"], "strict": True} for t in b["tools"]]
    f = b.get("response_format"); j = re.search(r"JSON of this schema, without any other text: (.*)$", sysm, re.S)
    if f or j: q["output_config"] = {"format": {"schema": f["json_schema"]["schema"] if f else json.loads(j[1])}}
    try: check(q)
    except Bad as e: return 400, {"error": {"message": str(e)}}
    a = think(q); text = "".join(x["text"] + "".join(f" [[{y['source']}]]" for y in x.get("citations") or []) for x in a if x["type"] == "text")
    if j and not f: text = "```json\n" + text + "\n```"
    calls = [{"id": x["id"], "type": "function", "function": {"name": x["name"], "arguments": json.dumps(x["input"])}} | ({"extra_content": {"google": {"thought_signature": "sig" + x["id"]}}} if mo == "gem-dev" else {}) for x in a if x["type"] == "tool_use"]
    size = len(json.dumps(b)) // 4
    return 200, {"id": f"chatcmpl-{seq[0]}", "object": "chat.completion", "model": mo + "-2026-11-01", "choices": [{"index": 0, "finish_reason": "tool_calls" if calls else "stop", "message": {"role": "assistant", "content": text or None, "refusal": None, "annotations": []} | ({"tool_calls": calls} if calls else {})}],
                 "usage": {"prompt_tokens": size, "completion_tokens": len(json.dumps(a)) // 4, "total_tokens": 0, "prompt_tokens_details": {"cached_tokens": size // 2}}}
class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *a): pass
    def out(self, code, o):
        b = json.dumps(o).encode(); self.send_response(code); self.send_header("Content-Type", "application/json"); self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
    def do_GET(self):
        if self.path.startswith("/dg/v1/"): return self.deepgram()
        if self.path.startswith("/el/v1/"): return self.eleven()
        if self.path == "/oai/v1/models": return self.out(200, {"object": "list", "data": [{"id": "models/gem-dev"}, {"id": "gpt-dev"}, {"id": "old-model"}]}) if self.key() == OKEY else self.out(401, {"error": {"message": "Incorrect API key provided"}})
        if self.path.startswith("/v1/models"): return self.out(200, {"data": [{"type": "model", "id": x, "display_name": x, "created_at": "2026-01-01T00:00:00Z"} for x in ("claude-opus-5-6", "claude-sonnet-5-6", "claude-haiku-5-5")], "has_more": False, "first_id": None, "last_id": None}) if self.headers.get("x-api-key") == KEY else self.out(401, {"type": "error", "error": {"type": "authentication_error", "message": "invalid x-api-key"}})
        self.out(200, oai_log[-200:] if self.path == "/_oai" else log[-200:])
    def audio(self):
        """Listening gives the words set with POST /_say; it refuses what is not a WAV of 16 kHz. Speaking gives real sound from espeak-ng."""
        raw = self.rfile.read(int(self.headers["Content-Length"])); err = lambda c, t: self.out(c, {"error": {"message": t}})
        if self.key() != OKEY: return err(401, "Incorrect API key provided")
        if self.path.endswith("/speech"):
            b = json.loads(raw); oai_log.append(b)
            if b.get("model") not in ("say-dev", "say-old"): return err(404, f"The model `{b.get('model')}` does not exist")
            if set(b) - {"model", "input", "voice", "response_format", "instructions"} or not b["input"] or len(b["input"]) > 4096: return err(400, "invalid body")
            if b["voice"] not in ("coral", "onyx"): return err(400, f"Voice {b['voice']} not found")
            if b["model"] == "say-old" and "instructions" in b: return err(400, "Unknown parameter: instructions")
            if b["model"] == "say-old" and b.get("response_format") == "wav": return err(422, "response_format must be mp3")
            w = subprocess.run(["espeak-ng", "-s", "170", "--stdout", b["input"]], capture_output=True).stdout
            if b["model"] == "say-old": w = subprocess.run(["ffmpeg", "-v", "error", "-i", "-", "-f", "mp3", "-"], input=w, capture_output=True).stdout
            self.send_response(200); self.send_header("Content-Type", "audio/wav"); self.send_header("Content-Length", str(len(w))); self.end_headers(); self.wfile.write(w); return
        bound = re.search("boundary=(.*)", self.headers["Content-Type"])[1].strip('"').encode(); f = {}
        for p in raw.split(b"--" + bound)[1:-1]:
            h, v = p.strip(b"\r\n").split(b"\r\n\r\n", 1); f.setdefault(re.search(rb'name="([^"]+)"', h)[1].decode(), []).append(v if b"filename=" in h else v.decode())
        q = {k: v if k.endswith("[]") else v[0] for k, v in f.items() if k != "file"}; w = f["file"][0]; oai_log.append(q)
        if q["model"] == "ear-chat": return self.out(404, {"detail": "Not Found"})
        if q["model"] not in ("ear-dev", "ear-old"): return err(404, f"The model `{q['model']}` does not exist")
        if set(q) - {"model", "response_format", "language", "prompt", "languages[]", "keywords[]"}: return err(400, "Unknown parameter")
        if q["model"] == "ear-old" and "languages[]" in q: return err(400, "Unknown parameter: languages")
        if q["model"] == "ear-dev" and "language" in q: return err(400, "Use languages instead of language")
        if w[:4] != b"RIFF" or w[8:12] != b"WAVE" or int.from_bytes(w[22:24], "little") != 1 or int.from_bytes(w[24:28], "little") != 16000: return err(400, "Invalid file format")
        if broken:
            if broken[0].get("times", 1) <= 1: b = broken.pop(0)
            else: b = broken[0]; b["times"] -= 1
            return err(b["status"], "Overloaded")
        heard.append(len(w)); self.out(200, {"text": tone(w[44:]) if tones else say.pop(0) if say else "Hello"} | ({"usage": {"type": "tokens", "input_tokens": 50, "output_tokens": 10}} if q["model"] == "ear-dev" else {"usage": {"type": "duration", "seconds": len(w) // 32000}}))
    def wave(self, text): w = subprocess.run(["espeak-ng", "-s", "170", "--stdout", text], capture_output=True).stdout; self.send_response(200); self.send_header("Content-Type", "audio/wav"); self.send_header("Content-Length", str(len(w))); self.end_headers(); self.wfile.write(w)
    def deepgram(self):
        """Listening and speaking in the format of Deepgram, under /dg/v1."""
        u = urllib.parse.urlsplit(self.path); q = urllib.parse.parse_qs(u.query); raw = self.rfile.read(int(self.headers.get("Content-Length") or 0)); err = lambda c, t: self.out(c, {"err_code": "ERROR", "err_msg": t, "request_id": "1"})
        if self.headers.get("Authorization") != "Token " + OKEY: return err(401, "Invalid credentials.")
        if u.path.endswith("/models"): return self.out(200, {"stt": [{"name": "general", "canonical_name": "nova-dev", "languages": ["en", "ur"]}], "tts": [{"name": "thalia", "canonical_name": "aura-dev-thalia-en", "languages": ["en"]}, {"name": "orion", "canonical_name": "aura-dev-orion-en", "languages": ["en"]}]})
        oai_log.append({"at": u.path[3:]} | q)
        if u.path.endswith("/listen"):
            if q["model"] != ["nova-dev"] or q.get("language", ["en"])[0] != "en": return err(400, "No such model/language/tier combination found.")
            return self.out(200, {"metadata": {}, "results": {"channels": [{"alternatives": [{"transcript": say.pop(0) if say else "Hello", "confidence": .99}]}]}}) if raw[:4] == b"RIFF" else err(400, "corrupt or unsupported data")
        return self.wave(json.loads(raw)["text"]) if q["model"][0].startswith("aura-dev-") else err(400, "No such model")
    def eleven(self):
        """The same in the format of ElevenLabs, under /el/v1."""
        u = urllib.parse.urlsplit(self.path); raw = self.rfile.read(int(self.headers.get("Content-Length") or 0)); err = lambda c, t: self.out(c, {"detail": {"status": "error", "message": t}})
        if self.headers.get("xi-api-key") != OKEY: return err(401, "Invalid API key")
        if u.path.endswith("/models"): return self.out(200, [{"model_id": "eleven_dev", "can_do_text_to_speech": True}])
        if u.path.endswith("/voices"): return self.out(200, {"voices": [{"voice_id": "v0iceSarah", "name": "Sarah", "labels": {"gender": "female", "accent": "british"}}, {"voice_id": "v0iceAdam", "name": "Adam", "labels": {}}]})
        oai_log.append({"at": u.path[3:]})
        if u.path.endswith("/speech-to-text"): return self.out(200, {"language_code": "eng", "language_probability": 1, "text": say.pop(0) if say else "Hello", "words": []}) if b"scribe_dev" in raw and b"RIFF" in raw else err(400, "invalid model_id")
        if not re.search("/text-to-speech/v0ice(Sarah|Adam)$", u.path): return err(404, "A voice with this ID was not found.")
        return self.wave(json.loads(raw)["text"]) if u.query == "output_format=wav_16000" and json.loads(raw)["model_id"] == "eleven_dev" else err(400, "invalid")
    def key(self): return self.headers.get("api-key") or (self.headers.get("Authorization") or "").removeprefix("Bearer ")
    def do_POST(self):
        if self.path.startswith("/dg/v1/"): return self.deepgram()
        if self.path.startswith("/el/v1/"): return self.eleven()
        if self.path.startswith("/oai/v1/audio/"): return self.audio()
        b = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)) or b"{}")
        if self.path == "/_next": nxt.clear() if b.get("times") == 0 else nxt.extend([b] * b.get("times", 1)); return self.out(200, {})
        if self.path == "/_say": say[:] = b["text"]; return self.out(200, {})
        if self.path == "/_tones": tones.clear(); tones.update(b); return self.out(200, {})
        if self.path == "/_broken": broken[:] = [b] if b.get("status") else []; return self.out(200, {})
        if self.path == "/_oai": oai_nxt.clear() if b.get("times") == 0 else oai_nxt.extend([b] * b.get("times", 1)); return self.out(200, {})
        if self.path == "/oai/v1/chat/completions":
            if self.key() != OKEY: return self.out(401, {"error": {"message": "Incorrect API key provided"}})
            with lock: seq[0] += 1; n = oai_nxt.pop(0) if oai_nxt else {}
            oai_log.append(b)
            if n.get("status"): return self.out(n["status"], {"error": {"message": "Overloaded"}})
            if n.get("raw"): return self.out(200, n["raw"])
            code, r = oai(b)
            return self.pour(chunks(r, b)) if b.get("stream") and code == 200 else self.out(code, r)
        err = lambda c, t, m: self.out(c, {"type": "error", "error": {"type": t, "message": m}})
        if KEY not in (self.headers.get("x-api-key"), (self.headers.get("Authorization") or "").removeprefix("Bearer ")): return err(401, "authentication_error", "invalid x-api-key")
        if not self.path.startswith("/v1/messages"): return err(404, "not_found_error", "Not found")
        with lock: seq[0] += 1; n = nxt.pop(0) if nxt else {}
        log.append({"body": b, "beta": self.headers.get("anthropic-beta")})
        if n.get("status"): return err(n["status"], "overloaded_error", "Overloaded")
        time.sleep(n.get("wait", 0))
        try: check(b)
        except Bad as e: return err(400, "invalid_request_error", str(e))
        c = think(b); stop = n.get("stop") or ("tool_use" if any(x["type"] == "tool_use" for x in c) else "end_turn"); size = len(json.dumps(b)) // 4
        r = ({"id": f"msg_{seq[0]}", "type": "message", "role": "assistant", "model": b["model"], "content": [] if stop == "refusal" else c, "stop_reason": stop, "stop_sequence": None,
                       "usage": {"input_tokens": size // 3, "output_tokens": len(json.dumps(c)) // 4, "cache_read_input_tokens": size - size // 3, "cache_creation_input_tokens": 0}})
        self.pour(events(r, n.get("cut"))) if b.get("stream") else self.out(200, r)
    def pour(self, parts):
        self.send_response(200); self.send_header("Content-Type", "text/event-stream"); self.send_header("Connection", "close"); self.end_headers(); self.close_connection = True
        for p in parts: self.wfile.write(p.encode()); self.wfile.flush(); time.sleep(.01)
def pieces(t): return re.findall(r"\s*\S{1,12}|\s+", t)
def events(r, cut=False):
    """An answer of Claude in the events of a stream."""
    ev = lambda t, **k: f"event: {t}\ndata: {json.dumps({'type': t} | k)}\n\n"
    yield ev("message_start", message=r | {"content": [], "stop_reason": None, "usage": r["usage"] | {"output_tokens": 1}}); yield ev("ping")
    for i, x in enumerate(r["content"]):
        if x["type"] == "text":
            yield ev("content_block_start", index=i, content_block={"type": "text", "text": ""})
            for j, p in enumerate(pieces(x["text"])):
                if cut and j > 3: return
                yield ev("content_block_delta", index=i, delta={"type": "text_delta", "text": p})
            for c in x.get("citations") or []: yield ev("content_block_delta", index=i, delta={"type": "citations_delta", "citation": c})
        else:
            yield ev("content_block_start", index=i, content_block=x | {"input": {}})
            j = json.dumps(x["input"])
            for k in range(0, len(j), 20): yield ev("content_block_delta", index=i, delta={"type": "input_json_delta", "partial_json": j[k:k + 20]})
        yield ev("content_block_stop", index=i)
    yield ev("message_delta", delta={"stop_reason": r["stop_reason"], "stop_sequence": None}, usage={"output_tokens": r["usage"]["output_tokens"]}); yield ev("message_stop")
def chunks(r, b):
    """The same in the format of OpenAI."""
    c = r["choices"][0]; m = c["message"]; out = lambda ch, **k: "data: " + json.dumps({"id": r["id"], "object": "chat.completion.chunk", "model": r["model"], "choices": ch} | k) + "\n\n"
    d = lambda delta, fin=None: out([{"index": 0, "delta": delta, "finish_reason": fin}])
    yield ": keep-alive\n\n"; yield d({"role": "assistant", "content": ""})
    for p in pieces(m["content"] or ""): yield d({"content": p})
    for i, t in enumerate(m.get("tool_calls") or []):
        a = t["function"]["arguments"]; yield d({"tool_calls": [{"index": i} | t | {"function": {"name": t["function"]["name"], "arguments": ""}}]})
        for k in range(0, len(a), 15): yield d({"tool_calls": [{"index": i, "function": {"arguments": a[k:k + 15]}}]})
    yield d({}, c["finish_reason"])
    if b.get("stream_options"): yield out([], usage=r["usage"])
    yield "data: [DONE]\n\n"
if __name__ == "__main__": http.server.ThreadingHTTPServer(("127.0.0.1", int(os.environ.get("PORT", "9200"))), H).serve_forever()
