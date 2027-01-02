#!/usr/bin/env python3
"""Customer journeys: every moment can be counted, the numbers against our own count, order, leaving out, splits, people, groups, automations, paths, rights. SY_ENV=run/two.env works."""
import json, sys, time, random
import live
from live import sql, wait
def api(who, method, path, data=None, ok=False):
    "(code, body); without ok a refusal is a mistake"
    c, b = live.api(who, method, path, data, False); assert ok or c < 400, (method, path, c, b); return c, b
U = str(int(time.time()))[-6:]
def tidy():
    sql("delete from automations where name like 'TJ %'; delete from segments where name like 'TJ %'; delete from journeys where name like 'TJ %'")
    sql("delete from deals where title='TJ'; delete from calls where notes='TJ'; delete from contacts where organization='TJ'")
def look(steps, rng="30d", who="admin", ok=False, **k): r = api(who, "POST", "/journeys/look?range=" + rng, {"steps": [s if isinstance(s, dict) else {"what": s} for s in steps], "days": 10, "in_order": True, **k}, ok); return r if ok else r[1]
def people(steps, step, kind="stopped", rng="30d", who="admin", **k): return api(who, "POST", "/journeys/people?range=" + rng, {"steps": [s if isinstance(s, dict) else {"what": s} for s in steps], "days": 10, "in_order": True, "step": step, "is": kind, **k})[1]
def person(n, hours, **k):
    "a contact created some hours ago"
    c = int(sql(f"insert into contacts(company_id,name,phone,phone_norm,organization,source,created_at) values(1,'TJ {n}','+9230{U}{n:02d}','9230{U}{n:02d}','TJ','tj-{k.get('source', 'a')}',now()-interval '{hours} hours') returning id").split("\n")[0]); return c
def call(c, hours, way="outbound", talked=True): sql(f"insert into calls(company_id,direction,source,from_number,to_number,status,result,contact_id,agent_id,started_at,connected_at,ended_at,talk_seconds,notes) values(1,'{way}','manual','1','2','ended','answered',{c},2,now()-interval '{hours} hours',{f'''now()-interval '{hours} hours'+interval '9 seconds' ''' if talked else 'null'},now()-interval '{hours} hours'+interval '60 seconds',50,'TJ')")
def deal(c, hours, won=None, amount=1000):
    st = sql(f"select id from stages where company_id=1 and kind='{'won' if won is not None else 'open'}' order by id limit 1")
    sql(f"insert into deals(company_id,title,contact_id,stage_id,amount,currency,created_at,closed_at) values(1,'TJ',{c},{st},{amount},'PKR',now()-interval '{hours} hours',{f'''now()-interval '{won} hours' ''' if won is not None else 'null'})")
def world():
    "0 only a contact; 1 called; 2 called and a deal; 3 all; 4 deal without a call; 5 deal before the call; 6 too late; 7 all, two deals"
    w = [person(i, 200, source="a" if i % 2 else "b") for i in range(8)]
    for i in (1, 2, 3, 5, 6, 7): call(w[i], 190)
    for i, h in ((2, 180), (3, 180), (4, 180), (5, 195), (7, 180)): deal(w[i], h, 150 if i in (3, 7) else None)
    sql(f"update contacts set created_at=now()-interval '600 hours' where id={w[6]}"); deal(w[6], 100, 90); deal(w[7], 170, 140, 500); return w
MINE = [{"what": "contact"}, {"what": "called"}, {"what": "deal"}, {"what": "won"}]
def mine(d): x = [s for s in d["split"] if s["name"].startswith("tj-")]; return [sum(s["n"][i] for s in x) for i in range(len(x[0]["n"]))], x

def t_moments():
    "Every moment works, alone and with its choice, and as the first and the last step"
    h = api("admin", "GET", "/journeys?only=what")[1]; assert len(h["what"]) > 45 and {x["key"] for x in h["what"]} >= {"visit", "adchat", "wrote", "called", "sale", "delivered", "again"}, len(h["what"]); none = []
    for x in h["what"]:
        of = {}
        if x["need"]: assert look([x["key"], "sale"], ok=True)[0] == 400
        if x["ref"] and (x["need"] or random.random() < .6):
            n = sql("select id from %s where company_id=1 limit 1" % {"users": "users", "mkt_events": "mkt_events"}.get(x["ref"], x["ref"])); of = {"of": n} if n else {}
        elif x["opts"]: of = {"of": x["opts"][0][0]}
        if x["need"] and not of: continue
        d = look([{"what": x["key"], **of}, "sale"], "90d"); look(["contact", {"what": x["key"], **of}], "90d")
        if not look([{"what": x["key"], **(of if x["need"] else {})}, "sale"], "90d")["steps"][0]["n"]: none.append(x["key"])
    print("   nothing in the demo data:", ", ".join(none))
def t_count():
    "Counts, money, times, the split and who stopped, against people whose way we know"
    w = world(); d = look(MINE, days=8); n, x = mine(d); assert n == [8, 5, 3, 2], (n, x); assert sum(s["money"] for s in x) == 2500, x
    assert {s["name"]: s["n"] for s in x} == {"tj-a": [4, 4, 2, 2], "tj-b": [4, 1, 1, 0]}, x
    p = people(MINE, 2, days=8); ids = {r["id"] for r in p["rows"]}; assert {w[1], w[5]} <= ids and w[2] not in ids and p["total"] == d["steps"][1]["stopped"], p["total"]
    assert {w[3], w[7]} <= {r["id"] for r in people(MINE, 4, "reached", days=8)["rows"]} and w[6] not in {r["id"] for r in people(MINE, 2, "reached", days=8)["rows"]}
    k = [dict(s) for s in MINE]; k[1]["skip"] = True; assert mine(look(k, days=8))[0] == [8, 4, 5, 2], mine(look(k, days=8)) # 4 and 5 go on without the call; the call of 5 came after the deal
    assert mine(look(MINE, days=8, in_order=False))[0] == [8, 5, 4, 2], "any order: the deal before the call counts"
    assert mine(look(MINE, days=1))[0] == [8, 5, 3, 0], mine(look(MINE, days=1))
    d = look(["contact", "called"], days=8); assert d["steps"][1]["seconds"] is not None and d["whole"] == d["steps"][1]["seconds"]; assert sum(s["begun"] for s in d["series"]) == d["steps"][0]["n"] and sum(s["done"] for s in d["series"]) == d["steps"][1]["n"], "days"
    d = look(["called", "called"], days=8); assert d["steps"][1]["n"] < d["steps"][0]["n"], "the same call is not two steps"
    for bad, word in (([MINE[0]], "between 2"), ([MINE[0], {"what": "x"}], "Step 2"), ([{"what": "contact", "skip": True}, MINE[1]], "left out"), ([MINE[0], {"what": "calledus", "of": "999999"}], "does not exist"), ([MINE[0], {"what": "wrote", "of": "fax"}], "from the list")):
        c, e = look(bad, ok=True); assert c == 400 and word in e["error"]["message"] and e["error"]["field"] == "steps", e
def t_list():
    "Saving, the list with its numbers, the report by email, and the names of the steps"
    w = world(); j = api("admin", "POST", "/r/journeys", {"name": "TJ way", "steps": MINE, "days": 8})[1]["id"]; assert api("admin", "POST", "/r/journeys", {"name": "TJ bad", "steps": [{"what": "called"}]}, ok=True)[0] == 400
    r = next(x for x in api("admin", "GET", "/journeys?range=30d")[1]["rows"] if x["id"] == j); d = look(MINE, days=8); assert r["n"] == d["steps"][0]["n"] and r["done"] == d["steps"][3]["n"] and r["worst"] and len(r["steps"]) == 4, r
    q = next(x for x in api("admin", "GET", "/reports/journeys?range=30d")[1]["rows"] if x["id"] == j); assert q["rate"] == r["rate"]
    c, f = live.http_("GET", "/api/reports/journeys?range=30d&as=csv", None, {"Authorization": "Bearer " + live.tokens["admin"][0]}); print("   file:", c, len(f))
    assert len(api("admin", "GET", "/journeys?range=30d")[1]["ready"]) >= 8
def t_group():
    "Who stopped becomes a customer group; the group keeps the journey from being deleted; automations hear about it once"
    w = world(); j = api("admin", "POST", "/r/journeys", {"name": "TJ live", "steps": MINE, "days": 8, "wait_hours": 24})[1]["id"]; ran = lambda: wait("the list of people", lambda: sql(f"select ran_at is not null and next_at>now() from journeys where id={j}") == "t", 75); ran()
    got = lambda op, k: {int(r["id"]) for r in api("admin", "POST", "/segments/preview", {"match": "all", "rules": [{"field": "journey", "op": op, "value": f"{j}:{k}"}, {"field": "organization", "op": "is", "value": "TJ"}]})[1]["rows"]}
    assert got("stopped", 2) == {w[1], w[5]} and got("stopped", 1) == {w[0], w[4], w[6]} and got("reached", 3) == {w[2], w[3], w[7]} | ({w[6]} if w[6] in got("reached", 3) else set()) and {w[3], w[7]} <= got("done", 0), (w, got("stopped", 1), got("stopped", 2), got("reached", 3), got("done", 0))
    g = api("admin", "POST", "/r/segments", {"name": "TJ group", "match": "all", "rules": [{"field": "journey", "op": "stopped", "value": f"{j}:2", "label": "TJ live"}]})[1]["id"]; c, e = api("admin", "DELETE", f"/r/journeys/{j}", ok=True); assert c == 409 and "TJ group" in e["error"]["message"], e
    assert sql(f"select count(*) from journey_people where journey_id={j} and told>0") == "0", "nothing old is told"
    a = api("admin", "POST", "/r/automations", {"name": "TJ stop", "event": "journey.stopped", "enabled": True, "conditions": [{"f": "var:journey_id", "o": "in", "v": [j]}], "actions": [{"type": "add_tag", "text": "asked" + U}]})
    sql(f"update journeys set live_since=now()-interval '20 days' where id={j}"); sql(f"insert into calls(company_id,direction,source,status,result,contact_id,started_at,ended_at,notes) values(1,'outbound','manual','ended','answered',{w[0]},now()-interval '30 hours',now(),'TJ')"); sql(f"update journeys set next_at=now() where id={j}")
    wait("told once", lambda: sql(f"select told from journey_people where journey_id={j} and contact_id={w[0]}") == "2", 75);  wait("the tag of the automation", lambda: sql(f"select tags::text like '%asked{U}%' from contacts where id={w[0]}") == "t", 40)
    api("admin", "DELETE", f"/r/segments/{g}"); api("admin", "DELETE", f"/r/journeys/{j}"); assert sql(f"select count(*) from journey_people where journey_id={j}") == "0"
def t_paths():
    "Ways to a sale and after it"
    w = world(); d = api("admin", "GET", "/customer-paths?what=won&range=30d&days=30")[1]; rows = {r["path"]: r["n"] for r in d["rows"]}; assert rows.get("called>deal", 0) >= 2 or any(k.endswith("called>deal") for k in rows), rows
    h = {x["k"]: x for x in d["help"]}; assert h["called"]["got"] >= 2 and h["called"]["n"] >= h["called"]["got"] and sum(t["n"] for t in d["touches"]) == d["n"] and sum(rows.values()) <= d["n"] <= d["people"], d
    for x in api("admin", "GET", "/journeys?only=what")[1]["what"]:
        for way in ("before", "after"):
            if not x["need"] and random.random() < .5: api("admin", "GET", f"/customer-paths?what={x['key']}&way={way}&range=30d&days=14")
    assert api("admin", "GET", "/customer-paths?what=nothing", ok=True)[0] == 400
def t_advice():
    "The AI reads the numbers"
    c, e = api("admin", "POST", "/journeys/advice?range=90d", {"steps": [{"what": "order"}, {"what": "confirmed"}], "days": 10, "in_order": True}, ok=True); assert c == 200 and e["summary"] and e["ideas"][0]["use"], (c, e)
def t_rights():
    "Who may see and change; only what the modules of a company know"
    assert look(MINE, who="ayesha", ok=True)[0] == 403 and api("ayesha", "GET", "/journeys", ok=True)[0] == 403; h = api("admin@bluebird.test", "GET", "/journeys?only=what")[1]; k = {x["key"] for x in h["what"]}; assert "called" in k and "wrote" not in k and "visit" not in k and "order" not in k, k
    assert look(["wrote", "sale"], who="admin@bluebird.test", ok=True)[0] == 400; assert all(x["id"] > 0 for x in people(MINE, 1, "reached", "90d", "admin@bluebird.test")["rows"]); c = {int(x) for x in sql("select id from contacts where company_id=1").split()}; assert not c & {x["id"] for x in people(MINE, 1, "reached", "90d", "admin@bluebird.test")["rows"]}
    j = api("admin", "POST", "/r/journeys", {"name": "TJ x", "steps": MINE})[1]["id"]; assert api("admin@bluebird.test", "GET", f"/r/journeys/{j}", ok=True)[0] == 404 and api("ayesha", "DELETE", f"/r/journeys/{j}", ok=True)[0] == 403
def t_speed():
    "200,000 calls and 60,000 deals of 50,000 people stay fast"
    sql("insert into contacts(company_id,name,phone,phone_norm,organization,source,created_at) select 1,'TJ m'||i,'+92777'||i,'92777'||(1000000+i),'TJ','tj-m',now()-random()*interval '80 days' from generate_series(1,50000) i")
    sql("insert into calls(company_id,direction,source,status,result,contact_id,started_at,connected_at,ended_at,notes) select 1,'outbound','manual','ended','answered',k.id,x,x,x,'TJ' from contacts k,generate_series(1,4) g,lateral (select k.created_at+random()*interval '20 days'*g/g as x) y where k.organization='TJ'")
    st = sql("select id from stages where company_id=1 and kind='won' limit 1"); sql(f"insert into deals(company_id,title,contact_id,stage_id,amount,currency,created_at,closed_at) select 1,'TJ',k.id,{st},100,'PKR',k.created_at+random()*interval '25 days',k.created_at+random()*interval '40 days' from contacts k where k.organization='TJ' and random()<.9"); sql("analyze calls; analyze deals; analyze contacts")
    t = time.time(); d = look(MINE, "90d", days=60); a = time.time() - t; assert d["steps"][0]["n"] > 49000, d["steps"]; t = time.time(); p = api("admin", "GET", "/customer-paths?what=sale&range=90d")[1]; b = time.time() - t; print(f"   journey {a:.1f} s, paths {b:.1f} s, {p['n']} buyers"); assert a < 12 and b < 15
CASES = {k[2:]: v for k, v in globals().items() if k.startswith("t_")}
if __name__ == "__main__":
    bad = 0
    for k in sys.argv[1:] or CASES:
        try: tidy(); print(k, "–", CASES[k].__doc__.split("\n")[0]); CASES[k](); print("   ok")
        except Exception as e: bad += 1; import traceback; traceback.print_exc(); print("   FAIL", k, e)
    tidy(); sys.exit(bad)
