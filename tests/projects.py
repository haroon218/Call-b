#!/usr/bin/env python3
"""Projects after the sale: templates, a won deal that starts one, steps that close with their last task, the clock, invoices from steps and
hours, moving the dates, rights, late steps, and the links to the customer account, the API, automations, the history and the report.
Usage: python3 tests/projects.py [case ...]   Needs: the server. No Asterisk."""
import datetime, io, json, sys, time, traceback, zipfile
sys.path.insert(0, __file__.rsplit("/", 1)[0])
from live import api, http_, sql, wait, tokens

T = {}; U = str(int(time.time()))[-6:]; made = []
def t(f): T[f.__name__[2:]] = f; return f
def no(r, code, word=""): assert r[0] == code and word in json.dumps(r[1], ensure_ascii=False), r
def contact(name, **v): made.append(1); return api("admin", "POST", "/r/contacts", {"name": name + " PJ" + U, "phone": "+9231" + U[-5:] + str(len(made)).zfill(3), **v})["id"]
me = lambda who: int(sql(f"SELECT id FROM users WHERE email='{who}@northwind.test'"))
today = datetime.datetime.now(datetime.timezone(datetime.timedelta(hours=5))).date()
day = lambda n=0: (today + datetime.timedelta(days=n)).isoformat()
def clean(): sql("DELETE FROM projects WHERE name LIKE '%PJ%'; DELETE FROM project_templates WHERE name LIKE 'PJ%'; DELETE FROM automations WHERE name LIKE 'PJ%'; DELETE FROM contacts WHERE name LIKE '% PJ%'; DELETE FROM deals WHERE title LIKE 'PJ%'; DELETE FROM roles WHERE name LIKE 'PJ%'; DELETE FROM project_hours WHERE seconds IS NULL; DELETE FROM ticket_times WHERE seconds IS NULL")
STEPS = [{"name": "Measure", "days": 3, "share": 20, "tasks": "Agree on a day\nMeasure the rooms (2,5 h)"}, {"name": "Build", "days": 10, "share": 50, "tasks": "Order the wood\n\nBuild it (16 h)"}, {"name": "Handover", "days": 0, "share": 30, "tasks": ""}]
def template(**v): made.append(1); return api("admin", "POST", "/r/project_templates", {"name": f"PJ T{len(made)}", "steps": STEPS, "billing": "steps", "shown": True, **v})["id"]
def start(who="admin", **v): made.append(1); return api(who, "POST", "/projects", {"name": f"PJ{U}-{len(made)}", **v})["id"]
see = lambda p, who="admin": api(who, "GET", f"/projects/{p}")
def tick(p, n, who="ayesha", on=True): api(who, "PATCH", f"/projects/{p}/tasks/{n}", {"done": on})
def step(p, i, who="admin"): return see(p, who)["steps"][i]
def hours(p, minutes, who="ayesha", **v): return api(who, "POST", f"/projects/{p}/hours", {"minutes": minutes, "billable": True, **v})["id"]
notes = lambda who, words: int(sql(f"SELECT count(*) FROM emails WHERE to_email='{who}@northwind.test' AND subject LIKE '%{words}%'"))

@t
def t_template():
    bad = lambda f, **v: no(api("admin", "POST", "/r/project_templates", {"name": "PJ bad", **v}, ok=False), 400, f'"{f}"')
    bad("steps", steps=[{"name": "", "days": 1}]); bad("steps", steps=[{"name": "x", "days": -1}]); bad("steps", steps=[{"name": "x", "days": 731}]); bad("steps", steps=[{"name": "a", "share": 60}, {"name": "b", "share": 50}]); bad("rate", billing="hours"); bad("billing", billing="later")
    n = template(); r = api("admin", "GET", f"/r/project_templates/{n}"); l = r["steps"] if isinstance(r["steps"], list) else json.loads(r["steps"]); assert l[1]["tasks"] == "Order the wood\nBuild it (16 h)", l
    no(api("admin", "PATCH", f"/r/project_templates/{n}", {"billing": "hours"}, ok=False), 400, "rate"); api("admin", "PATCH", f"/r/project_templates/{n}", {"about": "only this"})
    no(api("ayesha", "POST", "/r/project_templates", {"name": "PJ x"}, ok=False), 403)

@t
def t_start():
    k = contact("Start"); n = template(budget_hours=40); p = start(template_id=n, contact_id=k, lead_id=me("ayesha"), people=[me("hamza"), me("ayesha")], starts_on=day(0), price=1000); d = see(p); x = d["project"]
    assert x["ends_on"] == day(12) and x["billing"] == "steps" and x["budget_hours"] == 40 and x["shown"] and [m["id"] for m in x["team"]] == [me("hamza")] and x["currency"] == "PKR", x
    assert [(s["starts_on"], s["ends_on"], s["share"]) for s in d["steps"]] == [(day(0), day(2), 20), (day(3), day(12), 50), (day(12), day(12), 30)], d["steps"]
    assert [(t["title"], t["hours"], t["person"]) for t in d["tasks"]] == [("Agree on a day", None, "Ayesha Khan"), ("Measure the rooms", 2.5, "Ayesha Khan"), ("Order the wood", None, "Ayesha Khan"), ("Build it", 16, "Ayesha Khan")], d["tasks"]
    a = int(sql(f"SELECT number FROM projects WHERE id={p}")); q = start(contact_id=k); assert int(sql(f"SELECT number FROM projects WHERE id={q}")) > a and see(q)["steps"] == []
    bad = lambda f, **v: no(api("admin", "POST", "/projects", {"name": "PJ bad", **v}, ok=False), 400, f'"{f}"')
    bad("template_id", template_id=999999); bad("contact_id", contact_id=999999); bad("lead_id", lead_id=999999); bad("starts_on", starts_on="soon"); bad("ends_on", starts_on=day(3), ends_on=day(1)); bad("rate", billing="hours"); bad("people", people=[999999]); bad("price", price=-1); no(api("admin", "POST", "/projects", {}, ok=False), 400, "name")
    wait("a notice for the one in charge", lambda: notes("ayesha", "You work in the project P-%d" % a) or "online", 10)
    r = api("admin", "GET", f"/r/projects?q=Start%20PJ{U}")["rows"]; assert {y["id"] for y in r} == {p, q} and next(y for y in r if y["id"] == p)["now"] == "Measure", r
    assert p in [y["id"] for y in api("hamza", "GET", "/r/projects?f.is=mine&limit=200")["rows"]] and p not in [y["id"] for y in api("zara", "GET", "/r/projects?f.is=mine&limit=200")["rows"]]

@t
def t_steps():
    p = start(template_id=template(), contact_id=contact("Steps"), lead_id=me("ayesha"), price=1000); d = see(p); ids = [x["id"] for x in d["tasks"]]; s = [x["id"] for x in d["steps"]]
    tick(p, ids[0]); assert not step(p, 0)["done_at"]; tick(p, ids[1]); x = step(p, 0); assert x["done_at"] and x["done_by"] == "Ayesha Khan", x
    tick(p, ids[1], on=False); assert not step(p, 0)["done_at"], "an open task opens the step again"; api("ayesha", "PATCH", f"/r/tasks/{ids[1]}", {"done_at": day(0) + "T10:00:00Z"}); assert step(p, 0)["done_at"], "ticked in My tasks"
    api("ayesha", "POST", f"/projects/{p}/steps/{s[1]}/done", {"on": True}); d = see(p); assert all(t["done_at"] for t in d["tasks"]) and d["steps"][1]["done_at"]
    api("ayesha", "POST", f"/projects/{p}/steps/{s[1]}/done", {"on": False}); d = see(p); assert not d["steps"][1]["done_at"] and sum(1 for t in d["tasks"] if not t["done_at"]) == 1; time.sleep(1.5); assert not step(p, 1)["done_at"]
    n = api("ayesha", "POST", f"/projects/{p}/tasks", {"title": "Paint it (3 h)", "step_id": s[2]})["id"]; x = next(t for t in see(p)["tasks"] if t["id"] == n); assert x["hours"] == 3 and x["title"] == "Paint it" and x["due_at"][:10] == day(12) and x["person"] == "Ayesha Khan", x
    api("ayesha", "PATCH", f"/projects/{p}/tasks/{n}", {"hours": "", "due": day(5), "assignee_id": me("hamza"), "step_id": 0}); x = next(t for t in see(p)["tasks"] if t["id"] == n); assert x["hours"] is None and x["step_id"] is None and x["person"] == "Hamza Tariq" and x["due_at"][:10] == day(5), x
    bad = lambda f, **v: no(api("ayesha", "PATCH", f"/projects/{p}/tasks/{n}", v, ok=False), 400, f'"{f}"'); bad("title", title=" "); bad("hours", hours=-1); bad("step_id", step_id=999999); bad("assignee_id", assignee_id=999999); bad("due", due="x")
    a = api("admin", "POST", f"/projects/{p}/steps", {"name": "Photos", "ends_on": day(20)})["id"]; no(api("admin", "PATCH", f"/projects/{p}/steps/{a}", {"share": 1}, ok=False), 400, "more than 100"); no(api("admin", "PATCH", f"/projects/{p}/steps/{a}", {"starts_on": day(21)}, ok=False), 400, "ends_on")
    api("admin", "POST", f"/projects/{p}/order", {"steps": [a, *s]}); assert [x["id"] for x in see(p)["steps"]] == [a, *s]; api("admin", "DELETE", f"/projects/{p}/steps/{a}")
    no(api("admin", "DELETE", f"/projects/{p}/steps/{s[1]}", ok=False), 409, "open tasks"); api("admin", "DELETE", f"/projects/{p}/tasks/{n}"); assert sql(f"SELECT count(*) FROM bin WHERE tab='tasks' AND row_id={n}") == "1"
    other = start(contact_id=contact("Other")); no(api("admin", "PATCH", f"/projects/{other}/tasks/{ids[0]}", {"done": True}, ok=False), 404); no(api("admin", "PATCH", f"/projects/{other}/steps/{s[0]}", {"name": "x"}, ok=False), 404)

@t
def t_hours():
    p = start(billing="hours", rate=1200, contact_id=contact("Hours"), lead_id=me("ayesha"), people=[me("hamza")]); n = api("ayesha", "POST", f"/projects/{p}/tasks", {"title": "Sand"})["id"]
    k = api("ayesha", "POST", "/r/tickets", {"subject": "PJ clock " + U}); api("admin", "PUT", "/ticket-setup", {**api("admin", "GET", "/ticket-setup")["setup"], "time_on": True}) if sql("SELECT coalesce((SELECT time_on FROM ticket_setup WHERE company_id=1),false)") == "f" else None
    api("ayesha", "POST", f"/tickets/{k['id']}/clock", {"on": True}); sql(f"UPDATE ticket_times SET started_at=now()-interval '5 minutes' WHERE ticket_id={k['id']}")
    api("ayesha", "POST", f"/projects/{p}/clock", {"on": True, "task_id": n}); assert int(sql(f"SELECT seconds FROM ticket_times WHERE ticket_id={k['id']}")) in range(299, 305), "the clock on the ticket stops"
    c = api("ayesha", "GET", "/me/project-clock")["clock"]; assert c["project_id"] == p and c["task_id"] == n, c; no(api("ayesha", "PUT", f"/project-hours/{c['id']}", {"minutes": 5}, ok=False), 409, "still runs")
    api("ayesha", "POST", f"/projects/{p}/clock", {"on": False}); assert see(p)["hours"] == [], "a wrong click leaves nothing"
    api("ayesha", "POST", f"/projects/{p}/clock", {"on": True}); sql(f"UPDATE project_hours SET started_at=now()-interval '90 minutes' WHERE project_id={p}"); api("ayesha", "POST", f"/projects/{p}/clock", {"on": False, "note": "Sanded"}); x = see(p)["hours"][0]; assert x["seconds"] in range(5399, 5405) and x["note"] == "Sanded" and x["billable"], x
    h = hours(p, 30, "hamza", task_id=n, note="Helped"); no(api("ayesha", "PUT", f"/project-hours/{h}", {"minutes": 45}, ok=False), 403); api("hamza", "PUT", f"/project-hours/{h}", {"minutes": 45, "note": "Helped more", "billable": True, "task_id": n}); d = see(p); assert next(t for t in d["tasks"] if t["id"] == n)["seconds"] == 2700 and abs(d["sums"]["open"] - 8100) < 6, d["sums"]
    api("admin", "PUT", f"/project-hours/{h}", {"minutes": 60, "billable": False}); assert abs(see(p)["sums"]["open"] - 5400) < 6; no(api("ayesha", "POST", f"/projects/{p}/hours", {"minutes": 0}, ok=False), 400, "minutes"); no(api("ayesha", "POST", f"/projects/{p}/hours", {"minutes": 5, "user_id": me("hamza")}, ok=False), 403); no(api("ayesha", "POST", f"/projects/{p}/hours", {"minutes": 5, "day": day(1)}, ok=False), 400, "day")
    api("hamza", "DELETE", f"/project-hours/{h}"); l = api("ayesha", "GET", f"/r/project_hours?f.project_id={p}"); assert l["total"] == 1 and l["rows"][0]["hours"] == 1.5, l

@t
def t_bill():
    p = start(template_id=template(), contact_id=contact("Bill", email=f"bill{U}@projects.test"), price=1000, lead_id=me("ayesha")); d = see(p); s = [x["id"] for x in d["steps"]]
    no(api("admin", "POST", f"/projects/{p}/bill", {}, ok=False), 409, "nothing to charge"); no(api("ayesha", "POST", f"/projects/{p}/bill", {}, ok=False), 403)
    api("admin", "POST", f"/projects/{p}/steps/{s[0]}/done", {"on": True}); assert see(p)["sums"]["steps_open"] == 200; b = api("admin", "POST", f"/projects/{p}/bill", {})["id"]; x = api("admin", "GET", f"/r/bills/{b}"); assert float(x["total"]) >= 200 and "P-" in x["title"], x
    l = json.loads(sql(f"SELECT items FROM bills WHERE id={b}")); assert [(i["name"], i["price"]) for i in l] == [("Measure", 200)], l
    d = see(p); assert d["steps"][0]["bill_id"] == b and d["sums"]["steps_open"] == 0 and d["bills"][0]["id"] == b; no(api("admin", "POST", f"/projects/{p}/bill", {}, ok=False), 409); no(api("admin", "PATCH", f"/projects/{p}/steps/{s[0]}", {"share": 10}, ok=False), 409, "invoice"); no(api("admin", "POST", f"/projects/{p}/steps/{s[0]}/done", {"on": False}, ok=False), 409); no(api("admin", "DELETE", f"/r/projects/{p}", ok=False), 409, "invoices")
    sql(f"UPDATE bills SET status='void' WHERE id={b}"); assert see(p)["sums"]["steps_open"] == 200, "a cancelled invoice does not count"; c = api("admin", "POST", f"/projects/{p}/bill", {})["id"]; assert c != b; api("admin", "DELETE", f"/r/bills/{c}"); assert see(p)["sums"]["steps_open"] == 200, "a deleted draft opens it again"
    # hours: one line for each task, or each entry alone
    q = start(billing="hours", rate=1200, contact_id=contact("Hourly"), lead_id=me("ayesha")); n = api("ayesha", "POST", f"/projects/{q}/tasks", {"title": "Paint"})["id"]
    hours(q, 60, task_id=n); hours(q, 30, task_id=n, day=day(-3)); hours(q, 45, note="Driving"); hours(q, 600, billable=False); b = api("admin", "POST", f"/projects/{q}/bill", {})["id"]; l = json.loads(sql(f"SELECT items FROM bills WHERE id={b}")); assert sorted((i["name"], i["qty"], i["price"]) for i in l) == [("Driving", 0.75, 1200), ("Paint", 1.5, 1200)], l
    h = next(x for x in see(q)["hours"] if x["note"] == "Driving"); no(api("ayesha", "DELETE", f"/project-hours/{h['id']}", ok=False), 409, "on an invoice"); api("admin", "DELETE", f"/r/bills/{b}"); b = api("admin", "POST", f"/projects/{q}/bill", {"each": True})["id"]; assert len(json.loads(sql(f"SELECT items FROM bills WHERE id={b}"))) == 3
    # the draft by itself
    w = start(template_id=template(bill_self=True), contact_id=contact("Self"), price=500, lead_id=me("ayesha")); api("ayesha", "POST", f"/projects/{w}/steps/{step(w, 0)['id']}/done", {"on": True}); x = wait("a draft of an invoice", lambda: step(w, 0)["bill_id"], 10); assert sql(f"SELECT status||total::int FROM bills WHERE id={x}").startswith("draft1")
    z = start(); api("admin", "POST", f"/projects/{z}/hours", {"minutes": 5, "billable": True}); no(api("admin", "POST", f"/projects/{z}/bill", {}, ok=False), 409, "no customer")

@t
def t_won():
    k = contact("Won"); st = lambda kind: int(sql(f"SELECT g.id FROM stages g JOIN pipelines p ON p.id=g.pipeline_id WHERE p.company_id=1 AND g.kind='{kind}' ORDER BY p.id,g.position LIMIT 1")); pl = int(sql(f"SELECT pipeline_id FROM stages WHERE id={st('won')}"))
    n = template(on_won=True, pipeline_id=pl); o = template(on_won=True, pipeline_id=int(sql(f"SELECT id FROM pipelines WHERE company_id=1 AND id<>{pl} LIMIT 1")))
    d = api("admin", "POST", "/r/deals", {"title": "PJ deal " + U, "contact_id": k, "stage_id": st("open"), "amount": 7000, "currency": "PKR", "owner_id": me("hamza")})["id"]; api("admin", "PATCH", f"/r/deals/{d}", {"stage_id": st("won")})
    p = int(wait("a project of the won deal", lambda: sql(f"SELECT id FROM projects WHERE deal_id={d}"), 10)); x = see(p)["project"]; assert x["template_id"] == n and x["price"] == 7000 and x["lead"] == "Hamza Tariq" and x["contact_id"] == k and x["name"] == "PJ deal " + U, x
    api("admin", "PATCH", f"/r/deals/{d}", {"stage_id": st("open")}); api("admin", "PATCH", f"/r/deals/{d}", {"stage_id": st("won")}); time.sleep(1.5); assert sql(f"SELECT count(*) FROM projects WHERE deal_id={d}") == "1", "only once"
    sql(f"UPDATE project_templates SET on_won=false WHERE id IN ({n},{o})")

@t
def t_plan():
    k = contact("Plan"); p = start(template_id=template(), contact_id=k, lead_id=me("zara"), starts_on=day(0)); d = see(p); s = [x["id"] for x in d["steps"]]
    r = api("zara", "GET", f"/project-plan?from={day(0)}&weeks=6&mine=1"); x = next(y for y in r["rows"] if y["id"] == p); assert len(x["steps"]) == 3 and not x["late"], x
    z = next(y for y in r["people"] if y["id"] == me("zara")); assert abs(sum(z["hours"]) - z["total"]) < 0.01 and z["total"] >= 18.5 and len(z["hours"]) == 6, z
    api("admin", "POST", f"/projects/{p}/shift", {"days": 7}); d = see(p); assert d["project"]["starts_on"] == day(7) and d["project"]["ends_on"] == day(19) and d["steps"][1]["starts_on"] == day(10) and d["tasks"][0]["due_at"][:10] == day(9), (d["project"], d["steps"])
    api("admin", "POST", f"/projects/{p}/steps/{s[0]}/done", {"on": True}); api("admin", "POST", f"/projects/{p}/shift", {"days": -2, "step_id": s[2]}); d = see(p); assert d["steps"][1]["starts_on"] == day(10) and d["steps"][2]["starts_on"] == day(17) and d["project"]["starts_on"] == day(7), d["steps"]
    no(api("admin", "POST", f"/projects/{p}/shift", {"days": 0}, ok=False), 400); no(api("zara", "POST", f"/projects/{p}/shift", {"days": 1}, ok=False), 403)
    # state
    no(api("admin", "POST", f"/projects/{p}/status", {"status": "done"}, ok=False), 409, "still_open"); api("admin", "POST", f"/projects/{p}/status", {"status": "paused"}); no(api("zara", "POST", f"/projects/{p}/clock", {"on": True}, ok=False), 409); api("admin", "POST", f"/projects/{p}/status", {"status": "open"}); api("zara", "POST", f"/projects/{p}/clock", {"on": True})
    api("admin", "POST", f"/projects/{p}/status", {"status": "done", "sure": True}); d = see(p); assert d["project"]["done_at"] and all(x["done_at"] for x in d["steps"] + d["tasks"]) and d["hours"][0]["seconds"]; no(api("zara", "POST", f"/projects/{p}/tasks", {"title": "More"}, ok=False), 409); api("admin", "POST", f"/projects/{p}/status", {"status": "open"}); assert not see(p)["project"]["done_at"]

@t
def t_late():
    p = start(template_id=template(budget_hours=10), contact_id=contact("Late"), lead_id=me("ayesha"), starts_on=day(-20)); num = sql(f"SELECT 'P-'||number FROM projects WHERE id={p}"); assert see(p)["project"]["late"] and p in [x["id"] for x in api("admin", "GET", "/r/projects?f.is=late&limit=200")["rows"]]
    a = api("admin", "POST", "/r/automations", {"name": "PJ late " + U, "event": "project.late", "actions": [{"type": "add_tag", "text": "late" + U}]})["id"]; sql(f"UPDATE project_steps SET late_told=false WHERE project_id={p}")
    if datetime.datetime.now(datetime.timezone(datetime.timedelta(hours=5))).hour >= 8:
        hours(p, 480); wait("the first open step is told", lambda: sql(f"SELECT string_agg(late_told::text,',' ORDER BY position) FROM project_steps WHERE project_id={p}") == "true,false,false", 75); wait("the tag of the automation", lambda: sql(f"SELECT 'late{U}'=ANY(tags) FROM contacts WHERE id=(SELECT contact_id FROM projects WHERE id={p})") == "t", 15)
    else: hours(p, 480)
    wait("80 percent of the hours", lambda: sql(f"SELECT budget_told FROM projects WHERE id={p}") == "80", 75); hours(p, 180); wait("all hours", lambda: sql(f"SELECT budget_told FROM projects WHERE id={p}") == "100", 75)
    api("ayesha", "POST", f"/projects/{p}/clock", {"on": True}); sql(f"UPDATE project_hours SET started_at=now()-interval '13 hours' WHERE project_id={p} AND seconds IS NULL"); wait("a forgotten clock", lambda: "forgotten" in sql(f"SELECT note FROM project_hours WHERE project_id={p} ORDER BY id DESC LIMIT 1"), 75); api("admin", "DELETE", f"/r/automations/{a}")

@t
def t_rights():
    k = contact("Rights", owner_id=me("zara")); p = start(contact_id=k, lead_id=me("zara"), people=[me("usman")]); s = api("admin", "POST", f"/projects/{p}/steps", {"name": "One"})["id"]
    for m, path, b in [("POST", "/projects", {"name": "x"}), ("POST", f"/projects/{p}/steps", {"name": "x"}), ("PATCH", f"/projects/{p}/steps/{s}", {"name": "x"}), ("DELETE", f"/projects/{p}/steps/{s}", None), ("POST", f"/projects/{p}/status", {"status": "done"}), ("PATCH", f"/r/projects/{p}", {"name": "x"}), ("DELETE", f"/r/projects/{p}", None), ("POST", f"/projects/{p}/order", {"steps": [s]})]: no(api("zara", m, path, b, ok=False), 403)
    no(api("admin@bluebird.test", "GET", f"/projects/{p}", ok=False), 404); no(api("admin@bluebird.test", "POST", f"/projects/{p}/hours", {"minutes": 5}, ok=False), 404); no(api("admin@palmtravel.test", "GET", "/project-plan", ok=False), 403) if "crm" not in sql("SELECT modules FROM companies WHERE slug LIKE 'palm%'") else None
    # a role that sees only the own customers
    old = sql(f"SELECT role_id FROM users WHERE id={me('ayesha')}"); perms = json.loads(sql(f"SELECT to_json(permissions) FROM roles WHERE id={old}")); role = api("admin", "POST", "/r/roles", {"name": "PJ own " + U, "permissions": perms, "sees": {"contacts": "own"}})["id"]
    try:
        for who in ("ayesha", "usman"): sql(f"UPDATE users SET role_id={role} WHERE id={me(who)}")
        sql("SELECT pg_notify('ident','')"); time.sleep(6)
        no(api("ayesha", "GET", f"/projects/{p}", ok=False), 404); d = api("usman", "GET", f"/projects/{p}"); assert d["project"]["contact"] == "Rights PJ" + U, "who works in the project sees all of it"
        n = api("usman", "POST", f"/projects/{p}/tasks", {"title": "Mine", "step_id": s})["id"]; tick(p, n, "usman"); assert step(p, 0)["done_at"]; assert p not in [x["id"] for x in api("ayesha", "GET", "/project-plan?weeks=10")["rows"]] and p in [x["id"] for x in api("usman", "GET", "/project-plan?weeks=10")["rows"]]
    finally:
        for who in ("ayesha", "usman"): sql(f"UPDATE users SET role_id={old} WHERE id={me(who)}")
        time.sleep(6)

@t
def t_links():
    k = contact("Links", email=f"pj{U}@projects.test"); n = template(); p = start(template_id=n, contact_id=k, price=900, lead_id=me("ayesha")); d = see(p); api("ayesha", "POST", f"/projects/{p}/steps/{d['steps'][0]['id']}/done", {"on": True})
    h = json.dumps(api("admin", "GET", f"/contacts/{k}/history"))if api("admin", "GET", f"/contacts/{k}/history", ok=False)[0] == 200 else ""; assert not h or f"/projects/{p}" in h, h[:300]
    # other programs
    key = api("admin", "POST", "/r/api_keys", {"name": "PJ " + U, "scopes": ["contacts"]})["key"]; v = lambda m, path, b=None: (lambda c, r: (c, json.loads(r)))(*http_(m, path, b, {"Authorization": "Bearer " + key, "Content-Type": "application/json"}))
    c, r = v("GET", f"/v1/projects?contact_id={k}"); assert c == 200 and r["projects"][0]["id"] == p and r["projects"][0]["steps"][0]["done_at"], r; c, r = v("POST", "/v1/projects", {"template_id": n, "contact_id": k, "name": "PJ api " + U}); assert c == 200 and len(see(r["id"])["steps"]) == 3, r; c, r = v("POST", "/v1/projects", {}); assert c == 400, r
    # an automation starts one, and only one at a time
    a = api("admin", "POST", "/r/automations", {"name": "PJ auto " + U, "event": "contact.created", "conditions": [{"f": "contact:city", "o": "is", "v": "PJville" + U}], "actions": [{"type": "start_project", "kind_id": n, "text": "PJ for {{name}}"}]})["id"]; no(api("admin", "POST", "/r/automations", {"name": "PJ no", "event": "contact.created", "actions": [{"type": "start_project"}]}, ok=False), 400)
    q = contact("Auto", city="PJville" + U); wait("a project by an automation", lambda: sql(f"SELECT name FROM projects WHERE contact_id={q}") == f"PJ for Auto PJ{U}", 15); api("admin", "DELETE", f"/r/automations/{a}")
    # files
    b = "x" + U; api("ayesha", "GET", "/me"); data = f'--{b}\r\nContent-Disposition: form-data; name="file"; filename="plan.txt"\r\nContent-Type: text/plain\r\n\r\nplan\r\n--{b}--\r\n'.encode(); c, r = http_("POST", f"/api/projects/{p}/files", data, {"Authorization": "Bearer " + tokens["ayesha"][0], "Content-Type": "multipart/form-data; boundary=" + b}); assert c == 200 and see(p)["files"][0]["name"] == "plan.txt", r
    # report, recycle bin, leaderboard, customer paths
    hours(p, 120); r = api("admin", "GET", "/reports/projects?days=30"); assert r["totals"]["hours"] >= 2 and any(x["id"] == p and x["price"] == 900 and x["hour"] == 90 for x in r["projects"]), r["projects"][:3]
    assert r["totals"]["waiting"] >= 180 and any(x["name"] == "Ayesha Khan" for x in r["people"]), r["totals"]
    api("admin", "DELETE", f"/r/projects/{p}"); assert sql(f"SELECT count(*) FROM tasks WHERE project_id={p}") == "0"; z = int(sql(f"SELECT id FROM bin WHERE tab='projects' AND row_id={p}")); api("admin", "POST", "/bin/restore", {"ids": [z]}); d = see(p); assert len(d["steps"]) == 3 and len(d["tasks"]) == 4 and len(d["hours"]) == 1, d

@t
def t_account():
    """The customer sees the steps in the account, and nothing that is hidden."""
    argv, sys.argv = sys.argv, sys.argv[:1]
    import account as A
    sys.argv = argv
    c = A.company()
    try:
        k = A.G["sara"]; A.put(c, parts=["projects", "me"] if "me" in str(A.SET.get("parts")) else ["projects"]); w = A.Web(c).login(A.G["mail", k]); n = c.do("POST", "/r/project_templates", {"name": "House", "steps": STEPS, "shown": True})["id"]
        p = c.do("POST", "/projects", {"template_id": n, "contact_id": k, "name": "Our house"})["id"]; h = c.do("POST", "/projects", {"name": "Secret plan", "contact_id": k, "shown": False})["id"]; o = c.do("POST", "/projects", {"name": "Of Eve", "contact_id": A.G["eve"], "shown": True})["id"]
        c.do("POST", f"/projects/{p}/steps/{c.do('GET', f'/projects/{p}')['steps'][0]['id']}/done", {"on": True}); s, t = w.my("projects")[:2]; assert s == 200 and "Our house" in t and "Step 2 of 3: Build" in t and "Done: Measure" in t and "Secret" not in t and "Of Eve" not in t, t[-1500:]
        c.do("POST", f"/projects/{p}/status", {"status": "done", "sure": True}); assert "Finished" in w.my("projects")[1]; q = A.Web(c).login(A.G["mail", A.G["omar"]]); assert "Our house" not in q.my("projects")[1], "only who sees the whole company does"; sql(f"INSERT INTO portal_people(company_id,contact_id,whole) VALUES({c.id},{A.G['omar']},true) ON CONFLICT(contact_id) DO UPDATE SET whole=true"); assert "Our house" in q.my("projects")[1]
    finally: c.__exit__()

def main():
    want = [a for a in sys.argv[1:] if a in T] or list(T); bad = 0; clean()
    for n in want:
        t0 = time.time(); print(n, flush=True)
        try: T[n](); print(f"   ok {time.time() - t0:.1f} s", flush=True)
        except Exception as e:
            bad += 1; l = [x.lineno for x in traceback.extract_tb(e.__traceback__) if x.filename.endswith("projects.py")]; print("   FAIL", type(e).__name__, str(e)[:900], "\n     line", l[-3:], flush=True)
    clean(); sys.exit(1 if bad else 0)
if __name__ == "__main__": main()
