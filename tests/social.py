#!/usr/bin/env python3
"""Planning and publishing posts, reels and stories, their numbers, and comments, against the stand-in Graph API."""
import json, sys, time, datetime
from live import api, sql, wait
from meta import hook, mock, acc
from chat import U, PNG, upload
PG, IG, WA = (int(acc[c][0]) for c in ("facebook", "instagram", "whatsapp")); api("admin", "GET", "/me")
import struct, zlib
def png(w, h):
    c = lambda t, d: struct.pack(">I", len(d)) + t + d + struct.pack(">I", zlib.crc32(t + d)); return b"\x89PNG\r\n\x1a\n" + c(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0)) + c(b"IDAT", zlib.compress((b"\0" + b"\x30\x60\xa0" * w) * h)) + c(b"IEND", b"")
def pic(w=40, h=40): return upload("admin", "/files", png(w, h), "p.png", "image/png")[1]["id"]
def film(): return upload("admin", "/files", b"\0\0\0\x18ftypmp42" + b"\0" * 400, "f.mp4", "video/mp4")[1]["id"]
def calls(path, n): return [x for x in mock("/_log")[n:] if x["path"].split("?")[0].endswith(path) and x["method"] == "POST"]
def post(ok=True, **k): return api("admin", "POST", "/social/posts", {"text": "Post " + U, "accounts": [PG], **k}, ok=ok)
def state(p): return dict(x.split("|") for x in sql(f"SELECT account_id||'|'||state FROM post_targets WHERE post_id={p}").split())
def done(p, want="done"): wait("the post", lambda: set(state(p).values()) == {want}, 40)
def iso(**d): return (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(**d)).strftime("%Y-%m-%dT%H:%M:%SZ")

def t_publish():
    n = len(mock("/_log")); a, b = pic(), pic()
    p = post(accounts=[PG, IG], files=[a], first_comment="Shop: https://shop.example", texts={str(IG): "For Instagram " + U + " #home"})["id"]; done(p)
    f = calls("3000001/photos", n)[0]["body"]; i = calls("4000001/media", n)[0]["body"]; assert f["caption"] == "Post " + U and i["caption"].startswith("For Instagram") and "/m/" in i["image_url"], (f, i)
    assert len(calls("/comments", n)) == 2 and len(calls("media_publish", n)) == 1, "a first comment on both"
    mine = lambda: [x for x in api("admin", "GET", "/social/feed")["rows"] if U in x["text"]]; wait("the list", lambda: len(mine()) == 2); r = mine(); assert {x["channel"] for x in r} == {"facebook", "instagram"} and all(x["reach"] > 0 for x in r), r
    n = len(mock("/_log")); q = post(accounts=[PG, IG], files=[a, b], text="Many " + U)["id"]; l = post(link="https://shop.example/x", text="Link " + U)["id"]; done(q); done(l)
    assert len(next(x["body"] for x in calls("3000001/feed", n) if "attached_media" in x["body"])["attached_media"]) == 2 and any(x["body"].get("media_type") == "CAROUSEL" for x in calls("4000001/media", n)) and any(x["body"].get("link") for x in calls("3000001/feed", n))

def t_films():
    n = len(mock("/_log")); v = film(); r = post(kind="reel", accounts=[PG, IG], files=[v], text="Reel " + U)["id"]; s = post(kind="story", accounts=[PG, IG], files=[v], text="ignored")["id"]; t = post(kind="story", accounts=[PG, IG], files=[pic()])["id"]; o = post(files=[v], text="Film " + U)["id"]
    for x in (r, s, t, o): done(x)
    assert [x["body"].get("video_state") for x in calls("video_reels", n)] == [None, "PUBLISHED"] and len(calls("video_stories", n)) == 2 and len(calls("photo_stories", n)) == 1 and len(calls("3000001/videos", n)) == 1
    k = sorted(x["body"].get("media_type", "") for x in calls("4000001/media", n)); assert k == ["REELS", "STORIES", "STORIES"], k

def t_plan():
    p = post(at=iso(days=2), text="Later " + U)["id"]; time.sleep(6); assert set(state(p).values()) == {"waiting"}
    c = api("admin", "GET", f"/social/calendar?from={iso(days=1)}&to={iso(days=3)}"); assert any(x["id"] == p and x["targets"][0]["name"] for x in c["planned"])
    api("admin", "PUT", f"/social/posts/{p}", {"text": "Now " + U, "accounts": [PG]}); done(p); assert api("admin", "PUT", f"/social/posts/{p}", {"text": "x", "accounts": [PG]}, ok=False)[0] == 409 and api("admin", "DELETE", f"/social/posts/{p}", ok=False)[0] == 409
    d = post(draft=True, text="", accounts=[IG], at=None)["id"]; time.sleep(6); assert set(state(d).values()) == {"waiting"}, "a draft never goes out"; api("admin", "DELETE", f"/social/posts/{d}"); assert api("admin", "DELETE", f"/social/posts/{d}", ok=False)[0] == 404
    p = post(text="FORBIDDEN " + U)["id"]; done(p, "failed"); assert "not allowed" in sql(f"SELECT problem FROM post_targets WHERE post_id={p}"); api("admin", "POST", f"/social/posts/{p}/again"); wait("the second try", lambda: sql(f"SELECT state||tries FROM post_targets WHERE post_id={p}") == "failed1", 20)
    b = post(text="BROKEN " + U, accounts=[IG], files=[pic()])["id"]; done(b, "failed"); assert "broken" in sql(f"SELECT problem FROM post_targets WHERE post_id={b}")
    # the server stopped in the middle: never post twice
    c = post(at=iso(days=2), text="Crash " + U)["id"]; n = len(mock("/_log")); sql(f"UPDATE post_targets SET state='working',next_at=now() WHERE post_id={c}"); done(c, "failed"); assert not calls("3000001/feed", n)

def t_rules():
    tall, web = pic(20, 60), film()
    for k in ({"accounts": []}, {"accounts": [WA]}, {"accounts": [999999]}, {"text": ""}, {"accounts": [IG]}, {"accounts": [IG], "files": [tall]}, {"kind": "reel", "files": [tall]}, {"kind": "story"}, {"files": [web, tall]}, {"files": [999999]}, {"link": "javascript:1"}, {"at": iso(days=-1)}, {"at": iso(days=400)}, {"kind": "x"}, {"accounts": [IG], "files": [pic()], "text": "a" * 2201}, {"accounts": [IG], "files": [pic()], "text": "#a " * 31}, {"files": [tall] * 11}):
        assert post(ok=False, **k)[0] == 400, k
    assert api("ayesha", "POST", "/social/posts", {}, ok=False)[0] == 403
    assert api("admin", "GET", "/social/times")["rows"][0]["score"] > 1

def say(text, ext, who="9" + U[:6], post="3000001_9000"): assert hook("facebook", {"object": "page", "entry": [{"id": "3000001", "changes": [{"field": "feed", "value": {"item": "comment", "verb": "add", "comment_id": ext, "post_id": post, "message": text, "from": {"id": who, "name": "Comment " + U}}}]}]}) == 200
def rows(state=""): return [x for x in api("ayesha", "GET", f"/social/comments?state={state}&q=")["rows"] if x["name"] == "Comment " + U]
def t_comments():
    old = sql(f"SELECT hide_words FROM meta_accounts WHERE id={PG}"); api("admin", "PUT", f"/social/hiding/{PG}", {"hide_words": ["scam", " Fake "], "hide_links": True, "hide_numbers": True}); n = len(mock("/_log"))
    say("Is it in stock in white?", "c1" + U); say("This is a SCAM!", "c2" + U); say("Buy at cheap-sofas.shop now", "c3" + U); say("Call me 0300 1234567 890", "c4" + U); say("scampi and 120 cm wide, 45.000 PKR", "c5" + U); wait("the comments", lambda: len(rows()) == 5)
    wait("hiding", lambda: len(rows("hidden")) == 3); assert {x["text"][:5] for x in rows("open")} == {"Is it", "scamp"} and all(x["body"] == {"is_hidden": True} for m in ("c2", "c3", "c4") for x in calls(m + U, n))
    c = next(x for x in rows("open") if x["text"].startswith("Is")); assert c["post_text"] and c["can_write"]
    api("ayesha", "POST", f"/social/comments/{c['id']}/reply", {"text": "Yes, in white too."}); api("ayesha", "POST", f"/social/comments/{c['id']}/reply", {"text": "Shall we keep one?", "private": True}); assert api("ayesha", "POST", f"/social/comments/{c['id']}/reply", {"text": "again", "private": True}, ok=False)[0] == 409
    x = next(x for x in rows("answered") if x["id"] == c["id"]); assert [a["private"] for a in x["answers"]] == [False, True] and not x["can_write"] and calls("me/messages", n)[-1]["body"]["recipient"] == {"comment_id": "c1" + U}
    h = rows("hidden")[0]; api("ayesha", "POST", f"/social/comments/{h['id']}/show"); assert len(rows("hidden")) == 2; api("ayesha", "POST", f"/social/comments/{c['id']}/like"); api("ayesha", "POST", f"/social/comments/{h['id']}/delete"); assert api("ayesha", "POST", f"/social/comments/{h['id']}/hide", ok=False)[0] == 404
    assert hook("facebook", {"object": "page", "entry": [{"id": "3000001", "changes": [{"field": "feed", "value": {"item": "comment", "verb": "remove", "comment_id": "c5" + U, "post_id": "3000001_9000", "from": {"id": "1"}}}]}]}) == 200; wait("the deleted comment", lambda: next(x for x in rows() if x["text"].startswith("scamp"))["gone"])
    say("Do you deliver to Karachi?", "c6" + U); wait("one more", lambda: any("Karachi" in x["text"] for x in rows("open"))); k = next(x for x in rows("open") if "Karachi" in x["text"]); assert api("admin", "POST", f"/social/comments/{k['id']}/suggest")["text"]
    assert api("zari", "GET", "/social/comments", ok=False)[0] == 403 and api("ayesha", "PUT", f"/social/hiding/{PG}", {}, ok=False)[0] == 403
    api("admin", "PUT", f"/social/hiding/{PG}", {"hide_words": ["scam", "fake"], "hide_links": True, "hide_numbers": False})

def t_report():
    d = api("admin", "GET", "/reports/posts?range=30d"); t = d["totals"]; assert t["reach"] > 5000 and t["followers"] > 20000 and len(d["best"]) == 6 and d["talk"]["received"] >= 7 and d["talk"]["answered"] >= 3, d["talk"]; assert all(x["gained"] > 0 for x in d["rows"]), d["rows"]
    api("admin", "POST", f"/social/accounts/{IG}/sync"); r = next(x for x in api("admin", "GET", "/social/feed")["rows"] if x["channel"] == "facebook" and U in x["text"]); api("admin", "DELETE", f"/social/feed/{r['id']}"); assert all(x["id"] != r["id"] for x in api("admin", "GET", "/social/feed")["rows"])
    i = next(x for x in api("admin", "GET", "/social/feed")["rows"] if x["channel"] == "instagram"); assert api("admin", "DELETE", f"/social/feed/{i['id']}", ok=False)[0] == 400

if __name__ == "__main__":
    bad = 0
    for n in sys.argv[1:] or ["publish", "films", "plan", "rules", "comments", "report"]:
        try: globals()["t_" + n](); print("PASS", n, flush=True)
        except Exception as e: bad += 1; print("FAIL", n, type(e).__name__, str(e)[:600], flush=True)
    sql(f"DELETE FROM posts p WHERE created_at>now()-interval '10 minutes' AND (body LIKE '%{U}%' OR body='' AND kind='story'); DELETE FROM social_posts WHERE external_id LIKE '%' AND posted_at>now()-interval '10 minutes'; DELETE FROM conversations WHERE peer_name='Comment {U}'")
    sys.exit(bad > 0)
