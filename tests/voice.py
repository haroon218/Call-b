#!/usr/bin/env python3
"""Voice messages: the AI listens, answers what was said, and answers by voice. Needs tests/aimock.py on :9200 and tests/metamock.py on :9100."""
import json, subprocess, sys, time, urllib.request
from live import api, http_, sql, wait
from meta import hook, mock
from ready import ai_ready
from ai import U, aim, answer, conv, write
from providers import OKEY, P, B, refused
F = f"92366{U}"; num = [int(U)]
def oai(): return json.loads(urllib.request.urlopen("http://127.0.0.1:9200/_oai").read())
def speech(p, m, job, **k): return api("super", "POST", P("models"), {"provider_id": p, "model": m, "name": m, "job": job, "enabled": True, **k})["id"]
def talk(n, *text, bad=False): num[0] += 1; aim("/_say", {"text": list(text)}); return write(F + str(n), "", typ="audio", audio={"id": f"7788{num[0]}{0 if bad else 1}", "mime_type": "audio/ogg; codecs=opus", "voice": True})
def heard(c): return json.loads(sql(f"SELECT json_build_object('heard',heard,'error',heard_error,'id',id) FROM messages WHERE conversation_id={c} AND direction='in' ORDER BY id DESC LIMIT 1"))
def runs(w, n=1): return json.loads(sql(f"SELECT coalesce(json_agg(x),'[]') FROM (SELECT * FROM ai_runs WHERE purpose='{w}' ORDER BY id DESC LIMIT {n}) x"))
def outs(p): return [x["body"] for x in mock("/_log") if x["path"] == "1000001/messages" and isinstance(x["body"], dict) and x["body"].get("to") == p and "type" in x["body"]]

def t_setup():
    sql("UPDATE companies SET balance=greatest(balance,500) WHERE id=1")
    global p, ear, old, chat, say, say2, g
    sql("DELETE FROM ai_providers WHERE kind='custom' AND base_url LIKE 'http://127.0.0.1%'; UPDATE ai_agents SET enabled=false WHERE company_id=1; DELETE FROM ai_agents WHERE company_id=1 AND name NOT IN ('Noor','Zoya'); DELETE FROM kb_sources WHERE company_id=1 AND title='Return time'; UPDATE meta_accounts SET hear_all=false; UPDATE companies SET ai_languages='{}',ai_words='{}' WHERE id=1"); opus = ai_ready(); api("super", "PUT", "/platform/ai", {"hear_id": 0, "speak_id": 0, "voice_price": 0.5})
    aim("/_tones", {}); aim("/_broken", {})  # what a test before this one may have left
    p = api("super", "POST", P("providers"), {"name": "Voices " + U, "kind": "custom", "base_url": B, "key": OKEY})["id"]
    ear, old, chat, say, say2 = speech(p, "ear-dev", "hear", input=2, output=4), speech(p, "ear-old", "hear", unit=0.006), speech(p, "ear-chat", "hear", input=1, output=1), speech(p, "say-dev", "speak", voice="coral", unit=15), speech(p, "say-old", "speak", voice="onyx", unit=15)
    refused("voice", "super", "POST", P("models"), {"provider_id": p, "model": "x", "job": "speak", "enabled": True}); refused("job", "super", "POST", P("models"), {"provider_id": p, "model": "x", "job": "sing", "enabled": True})
    refused("hear_id", "super", "PUT", "/platform/ai", {"hear_id": say}); refused("model_id", "super", "PUT", "/platform/ai", {"model_id": ear}); refused("speak_id", "super", "PUT", "/platform/ai", {"speak_id": opus})
    def hears(m): aim("/_say", {"text": ["this is a test"]}); return "this is a test" in api("super", "POST", P(f"models/{m}/check"), {})["text"]
    for m in (ear, old, chat): wait(f"model {m} to hear", lambda: hears(m), 15)  # a job of an earlier test may take the words of the first try
    for m in (say, say2): assert api("super", "POST", P(f"models/{m}/check"), {})["text"] == "The voice works."
    api("admin", "POST", "/r/kb_sources", {"kind": "qa", "title": "Return time", "content": "Furniture comes back for free within fourteen days.", "folder": "Shop"})
    g = api("admin", "POST", "/r/ai_agents", {"name": "Ears", "enabled": True, "account_ids": [], "wait_seconds": 0})["id"]
    s = api("admin", "GET", "/ai/voice"); assert not s["hear"] and "listening" in s["hear_why"], s

def t_deaf():
    c = talk(1, "Return time?"); a = answer(c, 1); h = heard(c); assert not h["heard"] and "No AI model for listening" in h["error"], h
    t = json.dumps([x for x in json.loads(urllib.request.urlopen("http://127.0.0.1:9200/_log").read())][-1]); assert "could not listen to" in t, t[-600:]

def t_listens():
    api("super", "PUT", "/platform/ai", {"hear_id": ear}); assert api("admin", "GET", "/ai/voice")["hear"]
    c = talk(2, "What is the return time of furniture?"); a = answer(c, 1); assert "fourteen days" in a, a; assert heard(c)["heard"] == "What is the return time of furniture?" and "return time" in sql(f"SELECT string_agg(heard,'') FROM messages WHERE conversation_id={c}")
    r = runs("hear")[0]; assert 1 < r["seconds"] < 6 and abs(r["cost"] - 0.00014) < 1e-9 and r["price"] == 0.5, r
    d = api("bilal", "GET", f"/inbox/{c}"); assert d["messages"][0]["heard"].startswith("What is"), d["messages"][0]
    write(F + "2", "And how long exactly is the return time?"); answer(c, 2); assert len(runs("hear", 5)) and len([x for x in runs("hear", 20) if x["conversation_id"] == c]) == 1, "one message is listened to once"
    assert outs(F + "2")[-1]["type"] == "text", "no voice unless it is wanted"

def t_hints():
    refused("languages", "admin", "PUT", "/ai/voice", {"languages": ["urdu"], "words": []}); assert api("ayesha", "GET", "/ai/voice", ok=False)[0] == 403
    api("admin", "PUT", "/ai/voice", {"languages": ["ur", "en"], "words": ["Gulberg", "Northwind", "Gulberg"]}); c = talk(3, "return time?"); answer(c, 1); q = [x for x in oai() if x.get("model") == "ear-dev"][-1]; assert q.get("languages[]") == ["ur", "en"] and q["keywords[]"] == ["Gulberg", "Northwind"], q
    api("admin", "PUT", "/ai/voice", {"languages": ["ur"], "words": ["Gulberg"]}); talk(3, "return time?"); answer(c, 2); q = [x for x in oai() if x.get("model") == "ear-dev"][-1]; assert q["languages[]"] == ["ur"], q
    api("super", "PUT", "/platform/ai", {"hear_id": old}); talk(3, "return time?"); answer(c, 3); q = [x for x in oai() if x.get("model") == "ear-old"][-1]; assert q.get("language") == "ur" and q["prompt"] == "Gulberg", q; r = runs("hear")[0]; assert abs(r["cost"] - r["seconds"] / 60 * 0.006) < 1e-4, r
    api("super", "PUT", "/platform/ai", {"hear_id": chat}); talk(3, "return time please?"); answer(c, 4); assert heard(c)["heard"] == "return time please?" and runs("hear")[0]["model"] == "ear-chat"
    api("super", "PUT", "/platform/ai", {"hear_id": ear}); api("admin", "PUT", "/ai/voice", {"languages": [], "words": []})

def t_speaks():
    api("admin", "PATCH", f"/r/ai_agents/{g}", {"speak": "voice"}); c = talk(4, "return time?"); answer(c, 1); m = outs(F + "4")[-1]; assert m["type"] == "text", "no voice is chosen yet, so in writing"
    api("super", "PUT", "/platform/ai", {"speak_id": say}); talk(4, "return time?"); answer(c, 2); m = outs(F + "4")[-1]; assert m["type"] == "audio" and m["audio"]["voice"] is True, m
    f = "/tmp/voice.ogg"; code = subprocess.run(["curl", "-s", "-o", f, "-w", "%{http_code} %{content_type}", m["audio"]["link"].replace(m["audio"]["link"].split("/m/")[0], "http://127.0.0.1:8080")], capture_output=True, text=True).stdout; assert code == "200 audio/ogg", code
    i = json.loads(subprocess.run(["ffprobe", "-v", "error", "-show_streams", "-show_format", "-of", "json", f], capture_output=True).stdout); assert i["streams"][0]["codec_name"] == "opus" and i["streams"][0]["channels"] == 1 and float(i["format"]["duration"]) > 1, i
    q = [x for x in oai() if x.get("model") == "say-dev"][-1]; assert q["voice"] == "coral" and "fourteen days" in q["input"] and "friendly" in q["instructions"], q; r = runs("speak")[0]; assert r["seconds"] > 1 and r["cost"] > 0, r
    b = [x for x in api("bilal", "GET", f"/inbox/{c}")["messages"] if x["direction"] == "out"][-1]; assert b["kind"] == "audio" and "fourteen days" in b["body"] and b["ai"] and b["sources"], b
    log = json.loads(urllib.request.urlopen("http://127.0.0.1:9200/_log").read()); assert "Your answer is spoken" in json.dumps(log[-1]["body"]["system"])
    write(F + "4", "return time?"); answer(c, 3); assert outs(F + "4")[-1]["type"] == "text", "in writing to those who write"
    api("admin", "PATCH", f"/r/ai_agents/{g}", {"speak": "always", "voice": "onyx"}); api("super", "PUT", "/platform/ai", {"speak_id": say2}); write(F + "4", "return time?"); answer(c, 4); assert outs(F + "4")[-1]["type"] == "audio" and [x for x in oai() if x.get("model") == "say-old"][-1]["response_format"] == "mp3"
    api("admin", "PATCH", f"/r/ai_agents/{g}", {"voice": "nobody"}); write(F + "4", "return time?"); answer(c, 5); assert outs(F + "4")[-1]["type"] == "text" and "Voice nobody not found" in runs("speak")[0]["error"], "a voice that fails: in writing"
    api("admin", "PATCH", f"/r/ai_agents/{g}", {"speak": "never", "voice": ""})

def t_bad_sound():
    c = talk(5, "x", bad=True); answer(c, 1); assert "could not be read" in heard(c)["error"], heard(c)
    talk(5, ""); answer(c, 2); assert heard(c)["error"] == "nothing was said", heard(c)

def t_team():
    sql(f"UPDATE ai_agents SET enabled=false WHERE id={g}"); c = talk(6, "Please call me back"); time.sleep(1.2); assert heard(c) | {"id": 0} == {"heard": "", "error": "", "id": 0}
    m = heard(c)["id"]; assert api("bilal", "POST", f"/messages/hear/{m}", {})["text"] == "Please call me back" and "Please call" in conv(c)["last_text"]; n = len(runs("hear", 100)); api("bilal", "POST", f"/messages/hear/{m}", {}); assert len(runs("hear", 100)) == n
    a = sql("SELECT id FROM meta_accounts WHERE external_id='1000001'"); s = api("admin", "GET", f"/meta/accounts/{a}/chat"); api("admin", "PUT", f"/meta/accounts/{a}/chat", {k: v for k, v in s.items() if k not in ("id", "name", "channel")} | {"hear_all": True})
    talk(6, "I am waiting"); wait("written out by itself", lambda: heard(c)["heard"] == "I am waiting", 8); sql("UPDATE meta_accounts SET hear_all=false")
    assert api("other", "POST", f"/messages/hear/{m}", {}, ok=False)[0] in (403, 404) if "other" in __import__("live").tokens else True

def t_money():
    was = sql("SELECT billing_on||'|'||balance||'|'||credit_limit FROM companies WHERE id=1").split("|"); sql(f"UPDATE ai_agents SET enabled=false WHERE id={g}")
    try:
        sql("UPDATE companies SET billing_on=true,balance=0.7,credit_limit=0 WHERE id=1")
        c = talk(7, "one"); m = heard(c)["id"]; api("bilal", "POST", f"/messages/hear/{m}", {}); assert sql("SELECT balance::numeric(10,2) FROM companies WHERE id=1") == "0.20" and sql("SELECT note FROM ledger ORDER BY id DESC LIMIT 1") == "AI listened"
        talk(7, "two"); m = heard(c)["id"]; code, e = api("bilal", "POST", f"/messages/hear/{m}", {}, ok=False); assert code == 409 and e["error"]["code"] == "ai_balance", e
    finally: sql(f"UPDATE companies SET billing_on={was[0]},balance={was[1]},credit_limit={was[2]} WHERE id=1")
    api("super", "PUT", "/platform/ai", {"voice_price": 0}); assert api("admin", "GET", "/reports/ai")["totals"]["minutes"] > 0 if True else 0

def t_end(): sql(f"DELETE FROM ai_agents WHERE id={g}; DELETE FROM kb_sources WHERE title='Return time' AND company_id=1"); api("super", "DELETE", P(f"providers/{p}")); assert sql("SELECT coalesce(hear_id,0)||'/'||coalesce(speak_id,0) FROM ai_platform") == "0/0"

if __name__ == "__main__":
    bad = 0; only = sys.argv[1:]; ru = sql("SELECT coalesce(string_agg(id::text,','),'0') FROM chat_rules WHERE company_id=1 AND enabled"); sql("UPDATE chat_rules SET enabled=false WHERE company_id=1")
    for k, f in [(k, f) for k, f in list(globals().items()) if k.startswith("t_")]:
        try: f(); print("PASS", k[2:], flush=True)
        except Exception as e:
            import traceback; bad += 1; print("FAIL", k[2:], type(e).__name__, str(e)[:700], [x.lineno for x in traceback.extract_tb(e.__traceback__)][:3], flush=True)
    sql(f"UPDATE chat_rules SET enabled=true WHERE id IN ({ru})"); sys.exit(bad > 0)
