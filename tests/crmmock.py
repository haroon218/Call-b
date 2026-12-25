#!/usr/bin/env python3
"""Stand-in for other CRMs on :9800 for development and tests: HubSpot (/hubspot), Salesforce (/sf), Zoho CRM (/zoho), Pipedrive (/pipe) and a small system of its own (/own).
They check what they get as the real ones do: unknown fields, wrong kinds, missing values, choices that do not exist. The shapes follow the public documentation; no real account was used.
GET /_state, POST /_reset, POST /_put {sys, object, id?, vals} makes or changes a record there, POST /_del {sys, object, id}, POST /_next {sys, status, times, match} breaks the next requests."""
import datetime, http.server, json, re, threading, time
from urllib.parse import parse_qs, urlparse
lock = threading.RLock(); S = {}; last = [0.0]
def T(k, label, opts=None, **d): return {"kind": k, "label": label, "opts": opts or [], **d}
OWNERS = [("71", "Sana Malik", "sana@other.test"), ("72", "Ayesha Khan", "ayesha@northwind.test"), ("73", "Bilal Ahmed", "bilal@northwind.test")]
SCHEMA = {
 "hubspot": {"contacts": {"firstname": T("text", "First Name"), "lastname": T("text", "Last Name"), "email": T("email", "Email"), "phone": T("phone", "Phone Number"), "mobilephone": T("phone", "Mobile Phone Number"), "jobtitle": T("text", "Job Title"), "company": T("text", "Company Name"), "city": T("text", "City"), "address": T("text", "Street Address"),
                "lifecyclestage": T("choice", "Lifecycle Stage", [("lead", "Lead"), ("customer", "Customer")]), "hubspot_owner_id": T("owner", "Contact owner"), "hs_searchable_calculated_phone_number": T("text", "Searchable", ro=1), "budget": T("number", "Budget"), "vip": T("bool", "VIP"), "birthday": T("date", "Birthday"), "interests": T("choices", "Interests", [("lamps", "Lamps"), ("rugs", "Rugs"), ("chairs", "Chairs")])},
             "companies": {"name": T("text", "Company name"), "domain": T("text", "Company Domain Name"), "phone": T("phone", "Phone Number"), "city": T("text", "City"), "description": T("long", "Description"), "hubspot_owner_id": T("owner", "Company owner")},
             "deals": {"dealname": T("text", "Deal Name", need=1), "amount": T("number", "Amount"), "dealstage": T("stage", "Deal Stage", [("appointmentscheduled", "Appointment Scheduled"), ("presentationscheduled", "Presentation Scheduled"), ("contractsent", "Contract Sent"), ("closedwon", "Closed Won"), ("closedlost", "Closed Lost")], need=1), "pipeline": T("text", "Pipeline"), "closedate": T("time", "Close Date"), "hubspot_owner_id": T("owner", "Deal owner"), "description": T("long", "Deal Description")},
             "tickets": {"subject": T("text", "Ticket name"), "content": T("long", "Ticket description"), "hs_pipeline_stage": T("stage", "Ticket status", [("1", "New"), ("2", "Waiting on contact"), ("4", "Closed")], need=1), "hs_pipeline": T("text", "Pipeline"), "hs_ticket_priority": T("choice", "Priority", [("LOW", "Low"), ("MEDIUM", "Medium"), ("HIGH", "High")]), "hubspot_owner_id": T("owner", "Ticket owner")}},
 "sf": {"Contact": {"FirstName": T("text", "First Name"), "LastName": T("text", "Last Name", need=1), "Name": T("text", "Full Name", ro=1), "Email": T("email", "Email"), "Phone": T("phone", "Business Phone"), "MobilePhone": T("phone", "Mobile Phone"), "Title": T("text", "Title"), "MailingCity": T("text", "Mailing City"), "MailingStreet": T("long", "Mailing Street"), "AccountId": T("ref", "Account ID", to="Account"), "OwnerId": T("ref", "Owner ID", to="User"), "Budget__c": T("number", "Budget")},
        "Lead": {"FirstName": T("text", "First Name"), "LastName": T("text", "Last Name", need=1), "Company": T("text", "Company", need=1), "Email": T("email", "Email"), "Phone": T("phone", "Phone"), "Status": T("choice", "Lead Status", [("Open", "Open"), ("Closed", "Closed")]), "OwnerId": T("ref", "Owner ID", to="User")},
        "Account": {"Name": T("text", "Account Name", need=1), "Phone": T("phone", "Account Phone"), "Website": T("url", "Website"), "BillingCity": T("text", "Billing City"), "Description": T("long", "Account Description"), "OwnerId": T("ref", "Owner ID", to="User")},
        "Opportunity": {"Name": T("text", "Name", need=1), "Amount": T("number", "Amount"), "StageName": T("choice", "Stage", [("Prospecting", "Prospecting"), ("Proposal", "Proposal"), ("Closed Won", "Closed Won"), ("Closed Lost", "Closed Lost")], need=1), "CloseDate": T("date", "Close Date", need=1), "AccountId": T("ref", "Account ID", to="Account"), "ContactId": T("ref", "Contact ID", to="Contact", once=1), "OwnerId": T("ref", "Owner ID", to="User"), "Description": T("long", "Description")},
        "Task": {k: T("text", k) for k in ("Subject", "Description", "Status", "CallType", "CallDisposition", "TaskSubtype", "WhoId", "WhatId", "OwnerId")} | {"ActivityDate": T("date", "Date"), "CallDurationInSeconds": T("number", "Seconds")}, "Event": {k: T("text", k) for k in ("Subject", "Description", "WhoId", "WhatId", "OwnerId", "StartDateTime", "EndDateTime")}},
 "zoho": {"Contacts": {"First_Name": T("text", "First Name"), "Last_Name": T("text", "Last Name", need=1), "Full_Name": T("text", "Full Name", ro=1), "Email": T("email", "Email"), "Phone": T("phone", "Phone"), "Mobile": T("phone", "Mobile"), "Title": T("text", "Title"), "Mailing_City": T("text", "Mailing City"), "Account_Name": T("lookup", "Account Name", to="Accounts"), "Owner": T("owner", "Contact Owner"), "Interests": T("choices", "Interests", [("Lamps", "Lamps"), ("Rugs", "Rugs")])},
          "Leads": {"First_Name": T("text", "First Name"), "Last_Name": T("text", "Last Name", need=1), "Company": T("text", "Company"), "Email": T("email", "Email"), "Phone": T("phone", "Phone"), "Owner": T("owner", "Lead Owner")},
          "Accounts": {"Account_Name": T("text", "Account Name", need=1), "Phone": T("phone", "Phone"), "Website": T("url", "Website"), "Billing_City": T("text", "Billing City"), "Description": T("long", "Description"), "Owner": T("owner", "Account Owner")},
          "Deals": {"Deal_Name": T("text", "Deal Name", need=1), "Amount": T("number", "Amount"), "Stage": T("choice", "Stage", [("Qualification", "Qualification"), ("Negotiation/Review", "Negotiation/Review"), ("Closed Won", "Closed Won"), ("Closed Lost", "Closed Lost")], need=1), "Closing_Date": T("date", "Closing Date"), "Account_Name": T("lookup", "Account Name", to="Accounts"), "Contact_Name": T("lookup", "Contact Name", to="Contacts"), "Owner": T("owner", "Deal Owner")},
          "Calls": {k: T("text", k) for k in ("Subject", "Call_Start_Time", "Description", "Call_Type", "Call_Duration", "$se_module")} | {"Owner": T("owner", "Owner"), "Who_Id": T("lookup", "Contact", to="Contacts"), "What_Id": T("lookup", "Related", to="*")}, "Notes": {"Note_Content": T("long", "Note"), "Owner": T("owner", "Owner"), "Parent_Id": T("lookup", "Parent", to="*")},
          "Tasks": {k: T("text", k) for k in ("Subject", "Description", "Status", "Due_Date", "$se_module")} | {"Owner": T("owner", "Owner"), "Who_Id": T("lookup", "Contact", to="Contacts"), "What_Id": T("lookup", "Related", to="*")}, "Events": {k: T("text", k) for k in ("Event_Title", "Description", "Start_DateTime", "End_DateTime", "$se_module")} | {"Owner": T("owner", "Owner"), "Who_Id": T("lookup", "Contact", to="Contacts"), "What_Id": T("lookup", "Related", to="*")}},
 "pipe": {"persons": {"name": T("text", "Name", need=1), "emails": T("list", "Email"), "phones": T("list", "Phone"), "org_id": T("ref", "Organization", to="organizations"), "owner_id": T("owner", "Owner")}, "organizations": {"name": T("text", "Name", need=1), "address": T("obj", "Address"), "owner_id": T("owner", "Owner")},
          "deals": {"title": T("text", "Title", need=1), "value": T("number", "Value"), "currency": T("text", "Currency"), "stage_id": T("stage", "Stage", [("1", "Qualified"), ("2", "Demo Scheduled"), ("3", "Negotiations")]), "status": T("choice", "Status", [("open", "open"), ("won", "won"), ("lost", "lost")]), "person_id": T("ref", "Person", to="persons"), "org_id": T("ref", "Organization", to="organizations"), "expected_close_date": T("date", "Expected close date"), "lost_reason": T("text", "Lost reason"), "owner_id": T("owner", "Owner")},
          "activities": {k: T("text", k) for k in ("subject", "type", "note", "due_time", "duration")} | {"due_date": T("date", "Due"), "done": T("bool", "Done"), "owner_id": T("owner", "Owner"), "participants": T("obj", "Participants"), "org_id": T("ref", "Org", to="organizations"), "deal_id": T("ref", "Deal", to="deals")}, "notes": {"content": T("long", "Content"), "person_id": T("ref", "Person", to="persons"), "org_id": T("ref", "Org", to="organizations"), "deal_id": T("ref", "Deal", to="deals")}},
 "own": {"people": {"full_name": T("text", "Name", need=1), "tel": T("phone", "Phone"), "mail": T("email", "Email"), "home.city": T("text", "City"), "level": T("choice", "Level", [("g", "Gold"), ("s", "Silver")])}, "history": {}}}
PIPE_OWN = {"persons": [("a1b2", "Budget", "double", []), ("c3d4", "Interests", "set", [(11, "Lamps"), (12, "Rugs")]), ("e5f6", "Level", "enum", [(21, "Gold"), (22, "Silver")])]}
for k in ("calls", "notes", "tasks", "meetings"): SCHEMA["hubspot"][k] = {}
def reset(): S.clear(); S.update({"rec": {s: {o: {} for o in SCHEMA[s]} for s in SCHEMA}, "ties": [], "calls": [], "next": [], "seq": 1000, "tokens": {"sf": 0, "zoho": 0}, "code": True})
reset()
def now():
    last[0] = max(time.time(), last[0] + 0.001); return round(last[0], 3)
def iso(t, z="Z"): return datetime.datetime.fromtimestamp(t, datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%f")[:-3] + z
def when(t): return datetime.datetime.fromisoformat(t.replace("Z", "+00:00")).timestamp()
class Stop(Exception):
    def __init__(self, code, text, kind="INVALID"): self.code, self.text, self.kind = code, text, kind
def newid(s, o):
    S["seq"] += 1; return {"sf": f"{ {'Contact': '003', 'Lead': '00Q', 'Account': '001', 'Opportunity': '006', 'Task': '00T', 'Event': '00U'}.get(o, 'a00')}5g00000{S['seq']:08d}"[:18]}.get(s, str(S["seq"]))
def check(s, o, v, new, who="api"):
    f = SCHEMA[s][o]
    for k, x in v.items():
        if s == "hubspot" and not f: continue
        if s == "pipe" and k == "custom_fields": 
            for c, y in x.items():
                d = next((d for d in PIPE_OWN.get(o, []) if d[0] == c), None)
                if not d: raise Stop(400, f"unknown field {c}")
                if y is not None and (d[2] == "enum" and y not in [q[0] for q in d[3]] or d[2] == "set" and (type(y) is not list or any(z not in [q[0] for q in d[3]] for z in y))): raise Stop(400, f"wrong option for {d[1]}")
            continue
        if k not in f: raise Stop(400, f'Property "{k}" does not exist')
        d = f[k]
        if d.get("ro") and who == "api": raise Stop(400, f'"{k}" is read only')
        if d.get("once") and not new: raise Stop(400, f'"{k}" cannot be changed')
        if x is None or x == "": continue
        if d["kind"] == "number" and (type(x) not in (int, float) and s != "hubspot" or not re.fullmatch(r"-?\d+(\.\d+)?", str(x))): raise Stop(400, f"{k} is not a number")
        if d["kind"] in ("choice", "stage") and str(x) not in [q[0] for q in d["opts"]]: raise Stop(400, f"{x} was not one of the allowed options of {d['label']}")
        if d["kind"] == "stage" and s == "pipe" and type(x) is not int: raise Stop(400, f"{k} must be a number")
        if d["kind"] == "choices":
            if s == "zoho" and type(x) is not list: raise Stop(400, k + " must be a list")
            if any(y not in [q[0] for q in d["opts"]] for y in (x if type(x) is list else x.split(";"))): raise Stop(400, f"{x} was not one of the allowed options of {d['label']}")
        if d["kind"] == "bool" and s != "hubspot" and type(x) is not bool or d["kind"] == "bool" and s == "hubspot" and x not in ("true", "false"): raise Stop(400, k + " is not true or false")
        if d["kind"] == "date" and not re.fullmatch(r"\d{4}-\d\d-\d\d", str(x)): raise Stop(400, k + " is not a date")
        if d["kind"] == "time" and not (re.fullmatch(r"\d{13}", str(x)) or re.match(r"\d{4}-\d\d-\d\d", str(x))): raise Stop(400, k + " is not a time")
        if d["kind"] == "email" and "@" not in str(x): raise Stop(400, f"Email address {x} is invalid", "INVALID_EMAIL")
        if d["kind"] == "owner":
            i = x.get("id") if s == "zoho" else x
            if s == "pipe" and type(i) is not int or str(i) not in [q[0] for q in OWNERS]: raise Stop(400, f"owner {x} does not exist")
        if d["kind"] in ("ref", "lookup"):
            i = x.get("id") if d["kind"] == "lookup" else x
            if s == "pipe" and type(i) is not int: raise Stop(400, k + " must be a number")
            if d["to"] == "User": ok = str(i)[-2:] in [q[0] for q in OWNERS]
            else: ok = any(str(i) in t for n, t in S["rec"][s].items() if d["to"] in ("*", n))
            if not ok: raise Stop(400, f"{k}: the record {i} does not exist")
        if d["kind"] == "list" and (type(x) is not list or any(type(y) is not dict or "value" not in y for y in x)): raise Stop(400, k + " must be a list of values")
        if d["kind"] == "obj" and type(x) not in (dict, list): raise Stop(400, k + " must be an object")
    if new:
        for k, d in f.items():
            if d.get("need") and not v.get(k): raise Stop(400, f"Required fields are missing: [{k}]", "REQUIRED_FIELD_MISSING")
def put(s, o, i, v, who="api"):
    r = S["rec"][s][o].get(i) if i else None
    if i and not r: raise Stop(404, "not found")
    check(s, o, v, not i, who)
    if s == "hubspot" and o == "contacts" and v.get("email") and any(x["vals"].get("email", "").lower() == v["email"].lower() and j != i for j, x in S["rec"][s][o].items()): raise Stop(409, "Contact already exists.", "CONFLICT")
    if not i: i = newid(s, o); r = S["rec"][s][o][i] = {"id": i, "vals": {}, "made": now()}
    if "custom_fields" in v: v = {**v, "custom_fields": {**r["vals"].get("custom_fields", {}), **v["custom_fields"]}}
    r["vals"].update(v); r["at"] = now(); r["by"] = who; return r
def digits(t): return re.sub(r"\D", "", str(t or ""))
class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *a): pass
    def out(self, o, code=200):
        b = b"" if code in (204, 304) else json.dumps(o).encode(); self.send_response(code); self.send_header("Content-Type", "application/json"); self.send_header("Content-Length", str(len(b)))
        if code == 429: self.send_header("Retry-After", "11")
        self.end_headers(); self.wfile.write(b)
    def run(self):
        raw = self.rfile.read(int(self.headers.get("Content-Length") or 0)); u = urlparse(self.path); q = {k: v[0] for k, v in parse_qs(u.query, keep_blank_values=True).items()}
        try: b = json.loads(raw or b"{}")
        except ValueError: b = {k: v[0] for k, v in parse_qs(raw.decode()).items()}
        with lock:
            try:
                if u.path == "/_state": return self.out(S)
                if u.path == "/_reset": reset(); return self.out({})
                if u.path == "/_next": S["next"].append(b); return self.out({})
                if u.path == "/_put": return self.out(put(b["sys"], b["object"], b.get("id"), b["vals"], "person"))
                if u.path == "/_del": del S["rec"][b["sys"]][b["object"]][b["id"]]; return self.out({})
                if u.path == "/_tie": S["ties"].append(b["tie"]); return self.out({})
                s = u.path.split("/")[1]; S["calls"].append({"method": self.command, "path": self.path, "body": b}); del S["calls"][:-3000]
                for n in S["next"]:
                    if n["sys"] == s and n["times"] > 0 and n.get("match", "") in self.path and n.get("method", self.command) == self.command: n["times"] -= 1; return self.out({"message": "Try later", "errorCode": "X"}, n["status"])
                code, r = {"hubspot": self.hub, "sf": self.sf, "zoho": self.zoho, "pipe": self.pipe, "own": self.own}[s](u.path[len(s) + 1:], q, b)
            except Stop as e: code, r = e.code, {"status": "error", "message": e.text, "category": e.kind}; r = [{"message": e.text, "errorCode": e.kind}] if u.path.startswith("/sf") else {"success": False, "error": e.text} if u.path.startswith("/pipe") else r
        self.out(r, code)
    do_GET = do_POST = do_PUT = do_PATCH = do_DELETE = run
    # ── HubSpot
    def hub(self, path, q, b):
        if self.headers.get("Authorization") != "Bearer pat-good": raise Stop(401, "Authentication credentials not found. This API supports OAuth 2.0 authentication")
        R = S["rec"]["hubspot"]; at = lambda o: "lastmodifieddate" if o == "contacts" else "hs_lastmodifieddate"
        def show(o, r, props):
            v = {k: (None if r["vals"].get(k) in (None, "") else str(r["vals"][k])) for k in props if k in SCHEMA["hubspot"][o]}; v[at(o)] = iso(r["at"])
            return {"id": r["id"], "properties": v, "createdAt": iso(r["made"]), "updatedAt": iso(r["at"]), "archived": False}
        if path == "/account-info/v3/details": return 200, {"portalId": 4455, "accountType": "STANDARD"}
        if path == "/crm/v3/schemas": raise Stop(403, "This app hasn't been granted all required scopes")
        if path == "/crm/v3/owners": return 200, {"results": [{"id": i, "email": e, "firstName": n.split()[0], "lastName": n.split()[1]} for i, n, e in OWNERS]}
        m = re.fullmatch(r"/crm/v3/pipelines/(\w+)", path)
        if m: o = m[1]; f = next(d for d in SCHEMA["hubspot"][o].values() if d["kind"] == "stage"); return 200, {"results": [{"id": "default" if o == "deals" else "0", "label": "Pipeline", "stages": [{"id": a, "label": l} for a, l in f["opts"]]}]}
        m = re.fullmatch(r"/crm/v3/properties/(\w+)", path)
        if m:
            t = {"text": ("string", "text"), "long": ("string", "textarea"), "email": ("string", "text"), "phone": ("string", "phonenumber"), "number": ("number", "number"), "date": ("date", "date"), "time": ("datetime", "date"), "bool": ("bool", "booleancheckbox"), "choice": ("enumeration", "select"), "choices": ("enumeration", "checkbox"), "owner": ("enumeration", "select"), "stage": ("enumeration", "radio")}
            return 200, {"results": [{"name": k, "label": d["label"], "type": t[d["kind"]][0], "fieldType": t[d["kind"]][1], "hidden": bool(d.get("ro")), "calculated": False, "modificationMetadata": {"readOnlyValue": bool(d.get("ro"))}, "options": [{"value": a, "label": l, "hidden": False} for a, l in d["opts"]] if d["kind"] != "stage" else []} for k, d in SCHEMA["hubspot"][m[1]].items()]}
        m = re.fullmatch(r"/crm/v4/associations/(\w+)/(\w+)/batch/read", path)
        if m: res = [{"from": {"id": i["id"]}, "to": [{"toObjectId": int(t[3])} for t in S["ties"] if t[:3] == [m[1], i["id"], m[2]]]} for i in b["inputs"]]; return 207, {"results": [r for r in res if r["to"]]}
        m = re.fullmatch(r"/crm/v4/objects/(\w+)/(\w+)/associations/default/(\w+)/(\w+)", path)
        if m and self.command == "PUT":
            a, x, c, y = m.groups()
            if x not in R[a] or y not in R[c]: raise Stop(404, "One or more objects do not exist")
            for t in ([a, x, c, y], [c, y, a, x]):
                if t not in S["ties"]: S["ties"].insert(0, t)
            return 200, {}
        m = re.fullmatch(r"/crm/v3/objects/(\w+)/search", path)
        if m:
            o = m[1]
            if b.get("limit", 10) > 200 or len(b["filterGroups"]) > 5: raise Stop(400, "limit")
            def fits(r, f):
                k, v = f["propertyName"], f["value"]; x = r["vals"].get(k) or ""
                if k == at(o): return r["at"] * 1000 >= int(v) - 0.5 and f["operator"] == "GTE"
                if k == "hs_searchable_calculated_phone_number": x = digits(r["vals"].get("phone"))[-10:]
                elif k not in SCHEMA["hubspot"][o]: raise Stop(400, "unknown property " + k)
                return str(x).lower() == v.lower() if f["operator"] == "EQ" else bool(v.strip("*")) and any(w.endswith(v.strip("*")) for w in re.split(r"[\s\-()]+", str(x)))
            l = sorted((r for r in R[o].values() if any(all(fits(r, f) for f in g["filters"]) for g in b["filterGroups"])), key=lambda r: r["at"]); a = int(b.get("after") or 0); n = b.get("limit", 10); r = {"total": len(l), "results": [show(o, x, b["properties"]) for x in l[a:a + n]]}
            if a + n < len(l): r["paging"] = {"next": {"after": str(a + n)}}
            return 200, r
        m = re.fullmatch(r"/crm/v3/objects/(\w+)(?:/(\w+))?", path)
        if m:
            o, i = m.groups()
            if self.command == "GET":
                if i not in R[o]: raise Stop(404, "resource not found")
                return 200, show(o, R[o][i], q.get("properties", "").split(","))
            if any(type(v) not in (str, int, float, type(None)) for v in b["properties"].values()): raise Stop(400, "values are text")
            r = put("hubspot", o, i, b["properties"]); return 201 if not i else 200, show(o, r, list(b["properties"]))
        raise Stop(404, "no such path " + path)
    # ── Salesforce
    def sf(self, path, q, b):
        if path == "/services/oauth2/token":
            if b != {"grant_type": "client_credentials", "client_id": "sf-id", "client_secret": "sf-secret"}: return 400, {"error": "invalid_client", "error_description": "invalid client credentials"}
            S["tokens"]["sf"] += 1; return 200, {"access_token": f"sf-{S['tokens']['sf']}", "instance_url": "http://127.0.0.1:9800/sf", "token_type": "Bearer"}
        if self.headers.get("Authorization") != f"Bearer sf-{S['tokens']['sf']}": raise Stop(401, "Session expired or invalid", "INVALID_SESSION_ID")
        R = S["rec"]["sf"]; p = path.replace("/services/data/v62.0", "")
        def col(o, r, c):
            if c == "Id": return r["id"]
            if c == "SystemModstamp": return iso(r["at"], "+0000")
            if c == "Name" and "LastName" in SCHEMA["sf"][o]: return ((r["vals"].get("FirstName") or "") + " " + r["vals"]["LastName"]).strip()
            if c not in SCHEMA["sf"][o]: raise Stop(400, f"No such column '{c}' on entity '{o}'", "INVALID_FIELD")
            return r["vals"].get(c)
        if p == "/query":
            m = re.fullmatch(r"SELECT ([\w,]+) FROM (\w+)(?: WHERE (.+?))?(?: ORDER BY ([\w, ]+?))?(?: LIMIT (\d+))?", q["q"])
            if not m: raise Stop(400, "unexpected token", "MALFORMED_QUERY")
            cols, o, w, _, n = m.groups(); cols = cols.split(",")
            if len(cols) != len(set(cols)): raise Stop(400, "duplicate field selected", "INVALID_FIELD")
            if o == "Organization": return 200, {"records": [{"Name": "Northwind on Salesforce"}]}
            if o == "User": return 200, {"records": [{"Id": "0055g000000000" + "00" + i, "Name": x, "Email": e} for i, x, e in OWNERS]}
            def ok(r):
                if not w: return True
                x = re.fullmatch(r"SystemModstamp>=(\S+)", w)
                if x: return r["at"] >= when(x[1]) - 0.0005
                x = re.fullmatch(r"SystemModstamp>(\S+) OR \(SystemModstamp=(\S+) AND Id>'(\w+)'\)", w)
                if x: d = round(r["at"] - when(x[1]), 3); return d > 0 or d == 0 and r["id"] > x[3]
                x = re.fullmatch(r"Id IN \((.+)\)", w)
                if x: return r["id"] in re.findall(r"\w+", x[1])
                x = re.fullmatch(r"(\w+)='(.*)'", w)
                if not x: raise Stop(400, "unexpected token " + w, "MALFORMED_QUERY")
                return str(col(o, r, x[1]) or "").lower() == re.sub(r"\\(.)", r"\1", x[2]).lower()
            l = sorted((r for r in R[o].values() if ok(r)), key=lambda r: (r["at"], r["id"])); return 200, {"totalSize": len(l), "done": True, "records": [{c: col(o, r, c) for c in cols} for r in l[:int(n or 2000)]]}
        if p == "/parameterizedSearch": return 200, {"searchRecords": [{"Id": r["id"]} for r in R[q["sobject"]].values() if len(q["q"]) > 1 and any(digits(r["vals"].get(k)).endswith(q["q"]) for k in ("Phone", "MobilePhone"))]}
        if p == "/sobjects": return 200, {"sobjects": [{"name": k, "label": k, "labelPlural": k + "s", "custom": False, "createable": True, "queryable": True} for k in R]}
        m = re.fullmatch(r"/sobjects/(\w+)/describe", p)
        if m:
            t = {"text": "string", "long": "textarea", "number": "double", "choice": "picklist", "ref": "reference"}
            return 200, {"fields": [{"name": "Id", "label": "Record ID", "type": "id", "updateable": False, "createable": False, "nillable": False}] + [{"name": k, "label": d["label"], "type": t.get(d["kind"], d["kind"]), "updateable": not d.get("ro") and not d.get("once"), "createable": not d.get("ro"), "nillable": not d.get("need"), "defaultedOnCreate": False, "picklistValues": [{"value": a, "label": x, "active": True} for a, x in d["opts"]], "referenceTo": [d["to"]] if d.get("to") else []} for k, d in SCHEMA["sf"][m[1]].items()]}
        m = re.fullmatch(r"/sobjects/(\w+)(?:/(\w+))?", p)
        if m and self.command == "POST" and not m[2]: return 201, {"id": put("sf", m[1], None, b)["id"], "success": True, "errors": []}
        if m and self.command == "PATCH" and m[2]: put("sf", m[1], m[2], b); return 204, None
        raise Stop(404, "The requested resource does not exist", "NOT_FOUND")
    # ── Zoho CRM
    def zoho(self, path, q, b):
        if path == "/oauth/v2/token":
            if b.get("client_id") != "z-id" or b.get("client_secret") != "z-secret": return 200, {"error": "invalid_client"}
            if b["grant_type"] == "authorization_code":
                if b.get("code") != "z-code" or not S["code"]: return 200, {"error": "invalid_code"}
                S["code"] = False
            elif b.get("refresh_token") != "z-refresh": return 200, {"error": "invalid_code"}
            S["tokens"]["zoho"] += 1; return 200, {"access_token": f"z-{S['tokens']['zoho']}", "api_domain": "http://127.0.0.1:9800/zoho", "expires_in": 3600, **({"refresh_token": "z-refresh"} if b["grant_type"] == "authorization_code" else {})}
        if self.headers.get("Authorization") != f"Zoho-oauthtoken z-{S['tokens']['zoho']}": raise Stop(401, "invalid oauth token", "INVALID_TOKEN")
        R = S["rec"]["zoho"]; p = path.replace("/crm/v8", ""); name = lambda o, r: r["vals"].get("Account_Name") or r["vals"].get("Deal_Name") or f"{r['vals'].get('First_Name') or ''} {r['vals'].get('Last_Name') or ''}".strip()
        def show(o, r):
            v = {"id": r["id"], "Modified_Time": iso(r["at"], "+00:00")[:19] + "+00:00"}
            for k in q.get("fields", "").split(","):
                if k == "Modified_Time" or not k: continue
                if k not in SCHEMA["zoho"][o]: raise Stop(400, "invalid field " + k, "INVALID_DATA")
                x = r["vals"].get(k); d = SCHEMA["zoho"][o][k]; v[k] = {"id": x["id"], "name": name(d["to"], R[d["to"]].get(x["id"], {"vals": {}}))} if x and d["kind"] == "lookup" and d["to"] != "*" else x
            return v
        if p == "/org": return 200, {"org": [{"company_name": "Northwind on Zoho"}]}
        if p == "/users": return 200, {"users": [{"id": i, "full_name": n, "email": e, "status": "active"} for i, n, e in OWNERS]}
        if p == "/settings/modules": return 200, {"modules": [{"api_name": k, "plural_label": k, "api_supported": True, "creatable": True, "generated_type": "default"} for k in R]}
        if p == "/settings/fields":
            t = {"long": "textarea", "url": "website", "number": "currency", "choice": "picklist", "choices": "multiselectpicklist", "owner": "ownerlookup", "bool": "boolean"}
            return 200, {"fields": [{"api_name": k, "field_label": d["label"], "data_type": t.get(d["kind"], d["kind"]), "read_only": bool(d.get("ro")), "system_mandatory": bool(d.get("need")), "pick_list_values": [{"actual_value": "-None-", "display_value": "-None-"}] * bool(d["opts"]) + [{"actual_value": a, "display_value": x} for a, x in d["opts"]], **({"lookup": {"module": {"api_name": d["to"], "id": "1"}}} if d["kind"] == "lookup" else {})} for k, d in SCHEMA["zoho"][q["module"]].items()]}
        m = re.fullmatch(r"/(\w+)/search", p)
        if m:
            c = re.fullmatch(r"\((\w+):equals:(.*)\)", q.get("criteria", "")); o = m[1]; full = lambda r, k: name(o, r) if k == "Full_Name" else str(r["vals"].get(k) or "")
            l = [r for r in R[o].values() if (full(r, c[1]).lower() == re.sub(r"\\(.)", r"\1", c[2]).lower() if c else len(q["phone"]) > 3 and any(q["phone"] in digits(r["vals"].get(k)) for k in ("Phone", "Mobile")))]; return (200, {"data": [show(o, r) for r in l]}) if l else (204, None)
        m = re.fullmatch(r"/(\w+)(?:/(\w+))?", p)
        if m:
            o, i = m.groups()
            if self.command == "GET" and i: return (200, {"data": [show(o, R[o][i])]}) if i in R[o] else (204, None)
            if self.command == "GET":
                if "fields" not in q: raise Stop(400, "One of the expected parameter is missing", "REQUIRED_PARAM_MISSING")
                h = self.headers.get("If-Modified-Since"); l = sorted((r for r in R[o].values() if not h or int(r["at"]) >= int(when(h))), key=lambda r: r["at"]); n = 3 if S.get("small") else int(q["per_page"]); a = int(q.get("page_token") or 0)
                if not l: return (304, None) if h else (204, None)
                return 200, {"data": [show(o, r) for r in l[a:a + n]], "info": {"more_records": a + n < len(l), "next_page_token": str(a + n) if a + n < len(l) else None}}
            try: r = put("zoho", o, i, b["data"][0])
            except Stop as e: return 202 if e.code == 400 else e.code, {"data": [{"code": "INVALID_DATA", "message": e.text, "status": "error", "details": {}}]}
            return 200 if i else 201, {"data": [{"code": "SUCCESS", "message": "record added", "status": "success", "details": {"id": r["id"]}}]}
        raise Stop(404, "INVALID_URL_PATTERN")
    # ── Pipedrive
    def pipe(self, path, q, b):
        if self.headers.get("x-api-token") != "pd-good": raise Stop(401, "unauthorized access")
        R = S["rec"]["pipe"]; ok = lambda d, **k: (200, {"success": True, "data": d, **k})
        def show(o, r): v = {"id": int(r["id"]), "update_time": iso(r["at"])[:19] + "Z", "is_deleted": False, "custom_fields": {}, **r["vals"]}; return v if o != "deals" else {"status": "open", "stage_id": 1, **v}
        if path == "/v1/users/me": return ok({"id": 71, "company_name": "Northwind on Pipedrive"})
        if path == "/v1/users": return ok([{"id": int(i), "name": n, "email": e, "active_flag": True} for i, n, e in OWNERS])
        if path == "/v1/notes" and self.command == "POST":
            if not (b.get("person_id") or b.get("org_id") or b.get("deal_id")): raise Stop(400, "Note must be connected to something")
            return ok(show("notes", put("pipe", "notes", None, b)))
        if not path.startswith("/api/v2/"): raise Stop(404, "Unknown method")
        p = path[8:]
        if p == "pipelines": return ok([{"id": 1, "name": "Pipeline"}])
        if p == "stages": return ok([{"id": int(a), "name": n, "pipeline_id": 1} for a, n in SCHEMA["pipe"]["deals"]["stage_id"]["opts"]])
        if p.endswith("Fields"): o = {"person": "persons", "organization": "organizations", "deal": "deals"}[p[:-6]]; return ok([{"field_code": "name", "field_name": "Name", "field_type": "varchar", "is_custom_field": False}] + [{"field_code": a, "field_name": n, "field_type": t, "is_custom_field": True, "options": [{"id": i, "label": l} for i, l in op]} for a, n, t, op in PIPE_OWN.get(o, [])])
        m = re.fullmatch(r"(\w+)/search", p)
        if m:
            t = q["term"].lower(); f = {"email": lambda v: [x["value"].lower() for x in v.get("emails") or []], "phone": lambda v: [digits(x["value"]) for x in v.get("phones") or []], "name": lambda v: [v["name"].lower()], "title": lambda v: [v["title"].lower()]}[q["fields"]]
            return ok({"items": [{"item": {"id": int(r["id"])}} for r in R[m[1]].values() if any(t == x if q.get("exact_match") else t in x for x in f(r["vals"]))][:int(q["limit"])]})
        m = re.fullmatch(r"(\w+)(?:/(\d+))?", p)
        if m and m[1] in R:
            o, i = m.groups()
            if self.command == "GET" and i:
                if i not in R[o]: raise Stop(404, "not found")
                return ok(show(o, R[o][i]))
            if self.command == "GET": l = sorted((r for r in R[o].values() if "updated_since" not in q or r["at"] >= when(q["updated_since"])), key=lambda r: r["at"]); a = int(q.get("cursor") or 0); n = int(q["limit"]); return ok([show(o, r) for r in l[a:a + n]], additional_data={"next_cursor": str(a + n) if a + n < len(l) else None})
            return ok(show(o, put("pipe", o, i, b)))
        raise Stop(404, "Unknown method")
    # ── a system that is described in the panel
    def own(self, path, q, b):
        if self.headers.get("X-Key") != "own-good": raise Stop(401, "wrong key")
        R = S["rec"]["own"]
        def show(r):
            v = {"uid": r["id"], "changed": iso(r["at"])}
            for k, x in r["vals"].items():
                if "." in k: a, c = k.split("."); v.setdefault(a, {})[c] = x
                else: v[k] = x
            return v
        flat = lambda v: {k2: x2 for k, x in v.items() for k2, x2 in ({f"{k}.{c}": y for c, y in x.items()} if type(x) is dict else {k: x}).items()}
        if path == "/people" and self.command == "GET":
            if "tel" in q: return 200, {"result": {"list": [show(r) for r in R["people"].values() if digits(r["vals"].get("tel"))[-9:] == digits(q["tel"])[-9:]]}}
            l = sorted((r for r in R["people"].values() if r["at"] >= when(q["since"])), key=lambda r: r["at"]); a = (int(q["page"]) - 1) * 2; return 200, {"result": {"list": [show(r) for r in l[a:a + 2]]}}
        if path == "/people": return 201, {"person": {"uid": put("own", "people", None, flat(b["person"]))["id"]}}
        if path == "/history": S["seq"] += 1; R["history"][str(S["seq"])] = {"id": str(S["seq"]), "vals": b}; return 200, {}
        i = path.split("/")[2]
        if i not in R["people"]: raise Stop(404, "gone")
        if self.command == "GET": return 200, {"person": show(R["people"][i])}
        put("own", "people", i, flat(b["person"])); return 200, {}
if __name__ == "__main__": http.server.ThreadingHTTPServer(("127.0.0.1", 9800), H).serve_forever()
