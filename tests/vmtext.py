#!/usr/bin/env python3
"""Messages on the voicemail as text, with real calls: text, note, urgent, what is hidden, the email, the event, who gets it, when it goes wrong.
Needs aimock, mailmock and the test phones. Usage: python3 tests/vmtext.py [name ...] (needs setup first)"""
import json, sys, time, traceback
from live import api, call_in, ended, last_id, new_call, quiet, sql, wait
from ai import aim
from mail import box, clean, got, platform
from providers import OKEY, P, B
from outreach import U
def rec(n): return json.loads(sql(f"SELECT coalesce((SELECT row_to_json(r) FROM recordings r WHERE call_id={n} AND kind='voicemail'),'{{}}')"))
def leave(*say, num="923005551007"): aim("/_say", {"text": list(say)}); quiet(); a = last_id(); call_in("922135550100", "vmail", num); n = new_call(a); ended(n, 60); wait("the voicemail", lambda: rec(n)); return n
def text(n, st="done"): return wait(f"the text of call {n} to be {st}", lambda: (lambda r: r if r["text_state"] == st else None)(rec(n)), 45)
def setup(**k): return api("admin", "PUT", "/voicemail-setup", {**api("admin", "GET", "/voicemail-setup")["setup"], **k})
def row(n, who="bilal", q=""): return next((v for v in api(who, "GET", "/desk/voicemails?show=all" + q)["rows"] if v["call_id"] == n), None)

def t_setup():
    sql("UPDATE voicemail_setup SET enabled=false"); clean(); platform(); sql("UPDATE companies SET balance=greatest(balance,500) WHERE id=1"); aim("/_tones", {}); aim("/_broken", {}); api("super", "PUT", "/platform/ai", {"hear_id": None}); sql("DELETE FROM ai_providers WHERE kind='custom' AND base_url LIKE 'http://127.0.0.1%'")
    code, r = api("admin", "PUT", "/voicemail-setup", {"enabled": True}, ok=False); assert code == 400 and r["error"]["field"] == "enabled", r
    n = leave("nobody listens"); time.sleep(3); assert rec(n)["text_state"] == "", "switched off: nothing is written"
    p = api("super", "POST", P("providers"), {"name": "Ears " + U, "kind": "custom", "base_url": B, "key": OKEY})["id"]; ear = api("super", "POST", P("models"), {"provider_id": p, "model": "ear-dev", "name": "Ear", "job": "hear", "enabled": True, "input": 2, "output": 4})["id"]; api("super", "PUT", "/platform/ai", {"hear_id": ear})
    setup(enabled=True, sum_up=True, hide_numbers=False, urgent="A parcel that must come today", queue_people=True); assert api("admin", "GET", "/voicemail-setup")["problem"] == ""; assert api("ayesha", "GET", "/voicemail-setup", ok=False)[0] == 403

def t_text():
    """A caller speaks, and the person reads what it is about, in the panel and in one email."""
    api("bilal", "PUT", "/me/prefs", {"notify": {"voicemail": True, "missed": True}}); hook = api("admin", "POST", "/r/webhooks", {"name": "Vm " + U, "url": "http://127.0.0.1:9100/open.png", "events": ["voicemail.received"], "enabled": True})["id"]; before = len(box())
    n = leave("My delivery did not come and I need it today. Please call me on 0300 555 1007."); r = text(n); assert "did not come" in r["words"] and r["gist"].startswith("My delivery") and r["wants"] == "late delivery" and r["urgent"] and "0300 555 1007" in r["call_back"], r
    v = row(n); assert v["words"] == r["words"] and v["urgent"] and row(n, q="&q=delivery") and not row(n, q="&q=zebra"), v
    m = got("bilal@northwind.test", "oicemail", 30); assert "did not come" in m["text"], m["text"]; time.sleep(3); assert len([x for x in box()[before:] if "bilal@northwind.test" in x["to"]]) == 1, "one email for one message"
    e = wait("the event", lambda: sql(f"SELECT payload FROM webhook_deliveries WHERE webhook_id={hook} ORDER BY id DESC LIMIT 1")); e = json.loads(e); e = e.get("data", e); assert e["call_id"] == n and e["urgent"] and "did not come" in e["text"], e; assert sql(f"SELECT count(*) FROM webhook_deliveries WHERE webhook_id={hook}") == "1"
    api("admin", "DELETE", f"/r/webhooks/{hook}"); api("bilal", "PUT", "/me/prefs", {"notify": {}})

def t_done():
    """Somebody took care of it. It leaves the list for everybody."""
    n = leave("Can I come on Sunday? Are you open?"); r = text(n); assert not r["urgent"]; api("bilal", "POST", f"/desk/voicemails/{r['id']}", {"done": True}); o = api("bilal", "GET", "/desk/voicemails?show=open")["rows"]; assert not any(v["call_id"] == n for v in o); assert row(n)["done_at"]; api("bilal", "POST", f"/desk/voicemails/{r['id']}", {"done": False}); assert any(v["call_id"] == n for v in api("bilal", "GET", "/desk/voicemails?show=open")["rows"])
    assert api("usman", "POST", f"/desk/voicemails/{r['id']}", {"done": True}, ok=False)[0] in (403, 404), "a message for somebody else"

def t_hidden():
    """Long numbers such as those of a card are never kept when the company wants it so. Without the note nothing is asked of the AI."""
    setup(hide_numbers=True, sum_up=False); n = leave("My card is 4111 1111 1111 1111 please check it"); r = text(n); assert "4111" not in r["words"] and "please check" in r["words"] and r["gist"] == "" , r; setup(hide_numbers=False, sum_up=True)

def t_again():
    """The AI service is down: the message is still there and told about, and the text comes later. One can also ask for the text of an old message."""
    api("bilal", "PUT", "/me/prefs", {"notify": {"voicemail": True}}); aim("/_broken", {"status": 503, "times": 50}); n = leave("Service is back"); w = wait("the first try to fail", lambda: (lambda r: r if r["text_error"] else None)(rec(n)), 60); assert w["text_state"] == "waiting" and row(n), w
    got("bilal@northwind.test", "oicemail", 30); aim("/_broken", {}); aim("/_say", {"text": ["Service is back"]}); sql(f"UPDATE recordings SET text_next=now() WHERE id={w['id']}"); assert text(n)["words"] == "Service is back"; api("bilal", "PUT", "/me/prefs", {"notify": {}})
    sql(f"UPDATE recordings SET text_state='',words='' WHERE id={w['id']}"); aim("/_say", {"text": ["Written once more"]}); api("bilal", "POST", f"/desk/voicemails/{w['id']}", {"write": True}); assert api("bilal", "POST", f"/desk/voicemails/{w['id']}", {"write": True}, ok=False)[0] == 409; assert text(n)["words"] == "Written once more"

def t_end(): setup(enabled=False); quiet(); clean()

if __name__ == "__main__":
    bad = 0
    for n in sys.argv[1:] or [k[2:] for k in list(globals()) if k.startswith("t_")]:
        try: globals()["t_" + n](); print("PASS", n, flush=True)
        except Exception: bad += 1; print("FAIL", n, flush=True); traceback.print_exc()
    sys.exit(bad)
