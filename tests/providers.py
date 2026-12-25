#!/usr/bin/env python3
"""AI services besides Claude: accounts, models, adapting to older services, backup, own accounts of companies. Needs tests/aimock.py on :9200."""
import json, sys, time
from live import api, sql, tokens
from ready import ai_ready
from ai import aim, U
OKEY = "sk-other-dev-key"; B = "http://127.0.0.1:9200/oai/v1"
P = lambda p, own=False: ("/ai/own/" if own else "/platform/ai/") + p
def service(who="super", own=False, name="Other " + U, **k): return api(who, "POST", P("providers", own), {"name": name, "kind": "custom", "base_url": B, "key": OKEY, **k})["id"]
def model(p, m, who="super", own=False, **k): return api(who, "POST", P("models", own), {"provider_id": p, "model": m, "name": m, "input": 1, "output": 2, "cache_read": .5, "enabled": True, "thinks": True, **k})["id"]
def usual(m, b=0, **k): api("super", "PUT", "/platform/ai", {"enabled": True, "model_id": m, "backup_id": b, **k})
def ask(g, *text): return api("admin", "POST", f"/ai/agents/{g}/try", {"messages": [{"me": i % 2 == 0, "text": t} for i, t in enumerate(text)]})
def last(n=1): return json.loads(sql(f"SELECT json_agg(x) FROM (SELECT * FROM ai_runs ORDER BY id DESC LIMIT {n}) x"))
def refused(field, *a, code=400):
    c, e = api(*a, ok=False); assert c == code and (not field or e["error"].get("field") == field), (c, e)

def t_accounts():
    global p, gpt, old, gem, opus, g
    sql(f"DELETE FROM ai_providers WHERE kind='custom' AND base_url LIKE 'http://127.0.0.1%'"); opus = ai_ready(); aim("/_oai", {"times": 0})
    d = {"name": "X" + U, "kind": "custom", "base_url": B, "key": OKEY}
    refused("base_url", "super", "POST", P("providers"), d | {"base_url": "ftp://a.example/v1"}); refused("base_url", "super", "POST", P("providers"), d | {"base_url": "https://u:p@a.example/v1"})
    refused("kind", "super", "POST", P("providers"), d | {"kind": "nothing"}); refused("key", "super", "POST", P("providers"), d | {"kind": "openai", "key": ""}); refused("key_header", "super", "POST", P("providers"), d | {"key_header": "a b"})
    p = service(); refused("name", "super", "POST", P("providers"), d | {"name": "Other " + U}); assert OKEY not in sql("SELECT string_agg(key_enc,'') FROM ai_providers") and OKEY not in json.dumps(api("super", "GET", P("providers")))
    refused("key", "super", "POST", P("providers"), {"id": p, "name": "Other " + U, "base_url": "https://evil.example/v1"})  # the key never moves to another address by itself
    assert api("super", "GET", P(f"providers/{p}/models")) == ["gem-dev", "gpt-dev", "old-model"]
    gpt, old, gem = model(p, "gpt-dev"), model(p, "old-model"), model(p, "gem-dev"); refused("model", "super", "POST", P("models"), {"provider_id": p, "model": "gpt-dev", "enabled": True}); refused("model", "super", "POST", P("models"), {"provider_id": p, "model": "a b", "enabled": True})
    for m in (gpt, old, gem): assert api("super", "POST", P(f"models/{m}/check"), {})["text"] == "The connection works.", m
    bad = model(p, "not-there"); c, e = api("super", "POST", P(f"models/{bad}/check"), {}, ok=False); assert c == 502 and "does not know this model" in e["error"]["message"], e; api("super", "DELETE", P(f"models/{bad}"))
    z = service(name="Azure " + U, kind="azure", key_header="api-key"); assert api("super", "POST", P(f"models/{model(z, 'gpt-dev')}/check"), {})["ms"] >= 0; api("super", "DELETE", P(f"providers/{z}"))
    sql("DELETE FROM kb_sources WHERE company_id=1 AND title='Lamp care'"); api("admin", "POST", "/r/kb_sources", {"kind": "article", "title": "Lamp care", "content": "Lamps are cleaned with a dry cloth every zweiundvierzig days.", "folder": "Shop"}); time.sleep(1)
    g = api("admin", "POST", "/r/ai_agents", {"name": "Many " + U, "enabled": True, "about": "Northwind sells furniture.", "account_ids": [], "can_details": True})["id"]

def t_every_model():
    for m, name in ((gpt, "gpt-dev"), (old, "old-model"), (gem, "gem-dev"), (opus, "claude")):
        usual(m); a = ask(g, "How are lamps cleaned, zweiundvierzig?"); assert "dry cloth" in a["text"] and "[[" not in a["text"] and "kb:" not in a["text"], (name, a)
        assert any(s["title"].startswith("Lamp care") for s in a["sources"]), (name, a["sources"])
        r = last()[0]; assert name in r["model"] and r["input"] > 0 and r["output"] > 0 and r["cost"] > 0 and r["model_id"] == m, r
        a = ask(g, "I am angry, give me a human"); assert a["handed"], (name, a); assert last()[0]["tools"] == ["hand_over"], last()
        a = ask(g, "Can I borrow a giraffe?"); assert "do not know" in a["text"] and "note_open_question" in last()[0]["tools"], (name, a)
        c = int(sql("SELECT id FROM conversations WHERE company_id=1 AND kind='dm' AND EXISTS (SELECT 1 FROM messages m WHERE m.conversation_id=conversations.id AND body<>'') ORDER BY id DESC LIMIT 1"))
        s = api("bilal", "POST", f"/inbox/{c}/ai", {"do": "summary"}); assert s["text"].startswith("•"), (name, s)
    q = json.loads(__import__("urllib.request").request.urlopen("http://127.0.0.1:9200/_oai").read()); n = [x for x in q if x.get("model") == "gpt-dev"][-1]; assert n["store"] is False and n["reasoning_effort"] == "low", {k: v for k, v in n.items() if k != "messages"}

def t_odd_answers():
    usual(gpt); say = lambda m, f="stop": {"raw": {"model": "gpt-dev", "choices": [{"index": 0, "finish_reason": f, "message": {"role": "assistant"} | m}], "usage": {"prompt_tokens": 5, "completion_tokens": 5}}}
    call = lambda a, name="search_knowledge": say({"content": None, "tool_calls": [{"id": "c1", "type": "function", "function": {"name": name, "arguments": a}}]}, "tool_calls")
    for x in (call('{"query": "cut'), call("[]"), call("{}"), call("{}", "no_such_tool")): aim("/_oai", x); a = ask(g, "How are lamps cleaned, zweiundvierzig?"); assert "dry cloth" in a["text"] and not a["handed"], a
    aim("/_oai", say({"content": "<think>secret plan</think>\nHello there [kb:1]【kb:2, kb:3】."})); a = ask(g, "Hello"); assert a["text"] == "Hello there.", a
    for x, w in ((say({"content": None, "refusal": "No."}), "declined"), (say({"content": "half"}, "length"), "too long"), (say({"content": ""}, "content_filter"), "declined"), ({"raw": {"choices": []}}, "no answer"), ({"raw": "<html>"}, "not valid")):
        aim("/_oai", x); c, e = api("admin", "POST", f"/ai/agents/{g}/try", {"messages": [{"me": True, "text": "Hello"}]}, ok=False); assert c == 502, (w, c, e); assert w in e["error"]["message"], (w, e)
    api("super", "POST", P(f"models/{gpt}/check"), {})

def t_backup():
    usual(gpt, opus); down = lambda t: aim("/_oai", {"status": 503, "times": t})
    down(3); t = time.time(); a = ask(g, "What is done every zweiundvierzig days?"); assert "dry cloth" in a["text"]; b, f = last(2); assert b["backup"] and "claude" in b["model"] and f["error"] and not f["price"], (b, f)
    assert "problem" in next(x for x in api("super", "GET", P("providers"))["providers"] if x["id"] == p)["last_error"]
    n = int(sql("SELECT count(*) FROM ai_runs")); ask(g, "Hello"); b = last()[0]; assert b["backup"] and int(sql("SELECT count(*) FROM ai_runs")) == n + 1, "a service with a problem rests for a minute"
    api("super", "POST", P(f"models/{gpt}/check"), {}); ask(g, "Hello"); assert not last()[0]["backup"]
    usual(gpt); down(3); assert api("admin", "POST", f"/ai/agents/{g}/try", {"messages": [{"me": True, "text": "Hello"}]}, ok=False)[0] == 502; api("super", "POST", P(f"models/{gpt}/check"), {})
    refused("", "super", "DELETE", P(f"providers/{p}"), code=409); refused("", "super", "DELETE", P(f"models/{gpt}"), code=409)

def t_choice():
    refused("model_id", "admin", "PATCH", f"/r/ai_agents/{g}", {"model_id": gem})
    api("super", "POST", P("models"), {"id": gem, "provider_id": p, "model": "gem-dev", "name": "Fast one", "input": 1, "output": 2, "extra": 1.5, "offered": True, "enabled": True, "thinks": False})
    s = api("admin", "GET", "/ai/state"); assert [x["name"] for x in s["models"] if x["id"] == gem] == ["Fast one"] and not any(x["id"] == old for x in s["models"]), s["models"]
    api("admin", "PATCH", f"/r/ai_agents/{g}", {"model_id": gem}); was = sql("SELECT billing_on||'|'||balance FROM companies WHERE id=1").split("|"); sql("UPDATE companies SET billing_on=true,balance=100 WHERE id=1")
    try: ask(g, "Hello"); r = last()[0]; assert "gem-dev" in r["model"] and abs(r["price"] - 1.52) < 1e-6, r
    finally: sql(f"UPDATE companies SET billing_on={was[0]},balance={was[1]} WHERE id=1")
    q = json.loads(__import__("urllib.request").request.urlopen("http://127.0.0.1:9200/_oai").read())[-1]; assert "reasoning_effort" not in q
    api("super", "POST", P("models"), {"id": gem, "provider_id": p, "model": "gem-dev", "name": "Fast one", "offered": False, "enabled": False}); ask(g, "Hello"); assert "gpt-dev" in last()[0]["model"], "a model that was taken away: the usual one answers"
    api("admin", "PATCH", f"/r/ai_agents/{g}", {"model_id": None})

def t_own():
    co = lambda own: api("super", "PUT", "/platform/ai/companies/1", {"on": True, "ai_own": own, "ai_price": None, "ai_month_limit": None}); menu = lambda: [m["key"] for m in api("admin", "GET", "/me")["menu"]]
    co(False); refused("", "admin", "GET", P("providers", True), code=403); assert "ai-own" not in menu()
    co(True); assert "ai-own" in menu() and api("ayesha", "GET", P("providers", True), ok=False)[0] == 403
    o = service("admin", True, name="Ours"); m = model(o, "gpt-dev", "admin", True, offered=True, extra=5); v = api("admin", "GET", P("providers", True)); assert [x["name"] for x in v["providers"]] == ["Ours"] and not v["models"][0]["offered"] and v["models"][0]["extra"] == 0, v
    assert not any(x["name"] == "Ours" for x in api("super", "GET", P("providers"))["providers"]) and sql("SELECT bool_and(relrowsecurity) FROM pg_class WHERE relname IN ('ai_providers','ai_models')") == "t"
    refused("", "admin", "DELETE", P(f"providers/{p}", True), code=404); refused("", "admin", "POST", P(f"models/{opus}/check", True), {}, code=404); refused("provider_id", "admin", "POST", P("models", True), {"provider_id": p, "model": "x", "enabled": True}); refused("model_id", "super", "PUT", "/platform/ai", {"model_id": m})
    refused("model_id", "admin", "PUT", P("usual", True), {"model_id": opus}); api("admin", "PUT", P("usual", True), {"model_id": m, "backup_id": None}); usual(opus, gpt, own_price=0.01)
    was = sql("SELECT billing_on||'|'||balance FROM companies WHERE id=1").split("|"); sql("UPDATE companies SET billing_on=true,balance=100 WHERE id=1")
    try:
        ask(g, "Hello"); r = last()[0]; assert r["own"] and abs(r["price"] - 0.01) < 1e-9 and r["provider"] == "Ours", r
        aim("/_oai", {"status": 500, "times": 3}); assert api("admin", "POST", f"/ai/agents/{g}/try", {"messages": [{"me": True, "text": "Hello"}]}, ok=False)[0] == 502, "never the account of the platform behind the back of the company"
    finally: sql(f"UPDATE companies SET billing_on={was[0]},balance={was[1]} WHERE id=1")
    co(False); ask(g, "Hello"); assert not last()[0]["own"]; co(True); api("admin", "DELETE", P(f"providers/{o}", True)); ask(g, "Hello"); assert not last()[0]["own"]; co(False)

def t_end(): 
    api("admin", "DELETE", f"/r/ai_agents/{g}"); ai_ready(); api("super", "PUT", "/platform/ai", {"own_price": 0}); api("super", "DELETE", P(f"providers/{p}")); d = api("super", "GET", "/platform/ai"); assert len(d["days"]) == 30 and any(x["backup"] for x in d["by"]), d["by"]

if __name__ == "__main__":
    bad = 0
    for k, f in [(k, f) for k, f in list(globals().items()) if k.startswith("t_")]:
        try: f(); print("PASS", k[2:], flush=True)
        except Exception as e:
            import traceback; bad += 1; print("FAIL", k[2:], type(e).__name__, str(e)[:700], [x.lineno for x in traceback.extract_tb(e.__traceback__)][:3], flush=True)
    sys.exit(bad > 0)
