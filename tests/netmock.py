#!/usr/bin/env python3
"""Stand-in for Google, LinkedIn and TikTok on :9900 for development and tests: sign-in pages, tokens, the Data Manager API, the Conversions API and the Events API.
It checks what it gets as their public documentation says: unknown fields, hashes, accounts, headers. No real account was used.
GET /_state, POST /_reset, POST /_set {key: value}, POST /_next {at, status, times, body} breaks the next requests to an address that contains at."""
import base64, datetime, http.server, json, re, threading, time, uuid
from urllib.parse import parse_qs, urlencode, urlparse
lock = threading.RLock(); S = {}
APPS = {"g": {"g-client": "g-secret", "g-own": "g-own-secret"}, "li": {"li-client": "li-secret"}}
def reset(): S.clear(); S.update({"log": [], "next": [], "codes": {}, "tokens": {}, "renew": {}, "fate": {}, "asked": {}, "rules": {"5123456": [{"id": 701, "name": "Old purchase", "type": "PURCHASE", "conversionMethod": "CONVERSIONS_API", "enabled": True}, {"id": 702, "name": "Pixel", "type": "LEAD", "conversionMethod": "INSIGHT_TAG", "enabled": True}, {"id": 703, "name": "Off", "type": "LEAD", "conversionMethod": "CONVERSIONS_API", "enabled": False}]}, "less": False, "norenew": False, "partner": False, "lives": 3600, "seq": 900})
reset()
class Stop(Exception):
    def __init__(s, code, body): s.code, s.body = code, body
def google(field, text, reason): return Stop(400, {"error": {"code": 400, "message": "There was a problem with the request.", "status": "INVALID_ARGUMENT", "details": [{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": "INVALID_ARGUMENT", "domain": "datamanager.googleapis.com"}, {"@type": "type.googleapis.com/google.rpc.BadRequest", "fieldViolations": [{"field": field, "description": text, "reason": reason}]}]}})
def only(d, keys, where):
    for k in d:
        if k not in keys: raise google(where + "." + k, f"Invalid JSON payload received. Unknown name \"{k}\" at '{where}'", "INVALID_ARGUMENT")
HEX = re.compile(r"[0-9a-fA-F]{64}$")
def jwt(email): return ".".join(base64.urlsafe_b64encode(json.dumps(x).encode()).decode().rstrip("=") for x in ({"alg": "RS256"}, {"email": email, "sub": "1"})) + ".sig"

def token(kind, q):
    """Changes a code or a refresh token into a token, as RFC 6749 says."""
    if APPS[kind].get(q.get("client_id")) != q.get("client_secret") or not q.get("client_id"): raise Stop(401, {"error": "invalid_client", "error_description": "Unauthorized"})
    if q.get("grant_type") == "authorization_code":
        c = S["codes"].pop(q.get("code"), None)
        if not c or c["kind"] != kind or c["client"] != q["client_id"] or c["back"] != q.get("redirect_uri"): raise Stop(400, {"error": "invalid_grant", "error_description": "Bad Request"})
        t = {"kind": kind, "scope": c["scope"], "client": c["client"]}
    elif q.get("grant_type") == "refresh_token":
        t = S["renew"].get(q.get("refresh_token"))
        if not t or t["client"] != q["client_id"]: raise Stop(400, {"error": "invalid_grant", "error_description": "Token has been expired or revoked."})
    else: raise Stop(400, {"error": "unsupported_grant_type"})
    S["seq"] += 1; a = f"{kind}-token-{S['seq']}"; S["tokens"][a] = {**t, "until": time.time() + S["lives"]}; out = {"access_token": a, "expires_in": S["lives"] if kind == "g" else 5184000, "scope": t["scope"], "token_type": "Bearer"}
    if kind == "li": S["tokens"][a]["until"] = time.time() + 5184000
    if q["grant_type"] == "authorization_code":
        if kind == "g": out["id_token"] = jwt("ads@shop.test")
        if not S["norenew"] and (kind == "g" or S["partner"]): S["renew"]["r-" + a] = t; out["refresh_token"] = "r-" + a; out.update({"refresh_token_expires_in": 31536000} if kind == "li" else {})
    return 200, out

def bearer(h, kind, scope):
    t = S["tokens"].get((h.get("Authorization") or "").removeprefix("Bearer "))
    if not t or t["kind"] != kind or t["until"] < time.time():
        raise Stop(401, {"error": {"code": 401, "message": "Request had invalid authentication credentials.", "status": "UNAUTHENTICATED"}} if kind == "g" else {"status": 401, "serviceErrorCode": 65600, "code": "INVALID_ACCESS_TOKEN", "message": "Invalid access token"})
    if scope not in t["scope"].split(): raise Stop(403, {"message": "Not enough permissions to access", "status": 403})

def ingest(h, d):
    bearer(h, "g", "https://www.googleapis.com/auth/datamanager"); only(d, ("destinations", "events", "consent", "validateOnly", "encoding", "encryptionInfo"), "request")
    for t in d["destinations"]:
        only(t, ("reference", "loginAccount", "linkedAccount", "operatingAccount", "productDestinationId"), "destinations")
        for k in ("operatingAccount", "loginAccount"):
            if t[k]["accountType"] != "GOOGLE_ADS" or not re.fullmatch(r"\d{10}", t[k]["accountId"]): raise google("destinations.account_id", "The account ID is not valid.", "INVALID_ACCOUNT")
        if t["operatingAccount"]["accountId"] != "1234567890": raise Stop(403, {"error": {"code": 403, "message": "The caller does not have permission", "status": "PERMISSION_DENIED"}})
        if t["productDestinationId"] not in ("111", "1111", "2222"): raise google("destinations.product_destination_id", "The conversion action was not found.", "DESTINATION_NOT_FOUND")
    for k, v in d.get("consent", {}).items():
        if k not in ("adUserData", "adPersonalization") or v not in ("CONSENT_GRANTED", "CONSENT_DENIED"): raise google("consent", "Invalid value", "INVALID_ARGUMENT")
    for e in d["events"]:
        only(e, ("transactionId", "eventTimestamp", "eventSource", "conversionValue", "currency", "adIdentifiers", "userData", "consent"), "events.events[0]")
        try: datetime.datetime.fromisoformat(e["eventTimestamp"].replace("Z", "+00:00"))
        except Exception: raise google("events.events[0].event_timestamp", "Invalid timestamp", "INVALID_FORMAT")
        if e["eventSource"] not in ("WEB", "APP", "IN_STORE", "PHONE", "MESSAGE", "OTHER"): raise google("events.events[0].event_source", "Invalid value", "INVALID_ARGUMENT")
        ids = e.get("adIdentifiers", {}); only(ids, ("gclid", "gbraid", "wbraid", "leadId", "matchId", "sessionAttributes", "landingPageDeviceInfo"), "ad_identifiers"); people = e.get("userData", {}).get("userIdentifiers", [])
        if not ids and not people: raise google("events.events[0]", "At least one identifier is required.", "MISSING_IDENTIFIER")
        for p in people:
            for k, v in p.items():
                if k not in ("emailAddress", "phoneNumber", "address"): raise google("user_identifiers", "Unknown name", "INVALID_ARGUMENT")
                if d.get("encoding") != "HEX" or not HEX.match(v): raise google("events.events[0].user_data.user_identifiers", "Email is not hex encoded.", "INVALID_HEX_ENCODING")
        if ("conversionValue" in e) != ("currency" in e) or not isinstance(e.get("conversionValue", 1.0), (int, float)): raise google("events.events[0].conversion_value", "Invalid value", "INVALID_ARGUMENT")
    if d.get("validateOnly"): return 200, {}
    r = str(uuid.uuid4()); S["asked"][r] = d["events"][0].get("adIdentifiers", {}).get("gclid", ""); return 200, {"requestId": r}

def status(h, q):
    bearer(h, "g", "https://www.googleapis.com/auth/datamanager"); r = q.get("requestId")
    if r not in S["asked"]: raise Stop(404, {"error": {"code": 404, "message": "Requested entity was not found.", "status": "NOT_FOUND"}})
    why = S["fate"].get(S["asked"][r], ""); x = {"requestStatus": "SUCCESS", "eventsIngestionStatus": {"recordCount": "1"}}
    if why == "PROCESSING": x = {"requestStatus": "PROCESSING"}
    elif why: x = {"requestStatus": "FAILED", "errorInfo": {"errorCounts": [{"recordCount": "1", "reason": "PROCESSING_ERROR_REASON_" + why}]}}
    return 200, {"requestStatusPerDestination": [x]}

def linkedin(h, method, path, q, d):
    if h.get("Linkedin-Version") != "202611" or h.get("X-Restli-Protocol-Version") != "2.0.0": raise Stop(400, {"status": 400, "code": "VERSION_MISSING", "message": "A version must be present. Please specify a version by adding the Linkedin-Version header."})
    bearer(h, "li", "rw_conversions"); bad = lambda t: Stop(400, {"status": 400, "code": "ILLEGAL_ARGUMENT", "message": t})
    if path == "/rest/conversions" and method == "GET":
        if q.get("q") != "account": raise bad("Unknown finder")
        l = S["rules"].get(q.get("account", "").removeprefix("urn:li:sponsoredAccount:"))
        if l is None: raise Stop(403, {"status": 403, "code": "ACCESS_DENIED", "message": "The member has no access to this ad account"})
        return 200, {"elements": l, "paging": {"start": 0, "count": 10, "links": []}}
    if path == "/rest/conversions" and method == "POST":
        if d.get("type") not in ("PURCHASE", "QUALIFIED_LEAD", "LEAD") or d.get("conversionMethod") != "CONVERSIONS_API" or d.get("attributionType") != "LAST_TOUCH_BY_CAMPAIGN" or d.get("postClickAttributionWindowSize") not in (1, 7, 30, 90): raise bad("ERROR :: /type")
        S["seq"] += 1; S["rules"][d["account"].removeprefix("urn:li:sponsoredAccount:")].append({"id": S["seq"], "enabled": True, **d}); return 201, {"id": S["seq"], **d}
    if path == "/rest/conversionEvents" and method == "POST":
        if not re.fullmatch(r"urn:lla:llaPartnerConversion:\d+", d.get("conversion", "")): raise bad("ERROR :: /conversion :: Invalid Urn format")
        t = d.get("conversionHappenedAt")
        if not isinstance(t, int) or not time.time() * 1000 - 90 * 864e5 < t < time.time() * 1000 + 6e4: raise bad("ERROR :: /conversionHappenedAt")
        for i in d["user"]["userIds"]:
            if i["idType"] not in ("SHA256_EMAIL", "SHA256_PHONE", "LINKEDIN_FIRST_PARTY_ADS_TRACKING_UUID") or i["idType"].startswith("SHA") and not HEX.match(i["idValue"]): raise bad("ERROR :: /user/userIds")
        if not d["user"]["userIds"] and "lead" not in d["user"]: raise bad("ERROR :: /user/userIds :: field is required")
        v = d.get("conversionValue")
        if v and (not isinstance(v["amount"], str) or len(v["currencyCode"]) != 3): raise bad("ERROR :: /conversionValue/amount :: is not a string")
        return 201, None
    raise Stop(404, {"status": 404, "message": "Not found"})

def tiktok(h, d):
    no = lambda code, t: (200, {"code": code, "message": t, "request_id": "2026", "data": {}})
    if h.get("Access-Token") != "tt-key": return no(40105, "Access token is incorrect or has been revoked.")
    if d.get("event_source") not in ("web", "crm") or not d.get("event_source_id") or not d.get("data"): return no(40002, "event_source: Missing data for required field.")
    if d["event_source"] == "web" and d["event_source_id"] != "CPIXEL123456": return no(40001, "The pixel does not belong to this advertiser.")
    for e in d["data"]:
        if not isinstance(e.get("event_time"), int) or e["event_time"] > time.time() + 60: return no(40002, "event_time: Not a valid integer.")
        if d["event_source"] == "web" and not e.get("page", {}).get("url", "").startswith("http"): return no(40002, "page.url: Missing data for required field.")
        if d["event_source"] == "crm" and not e.get("lead", {}).get("lead_id"): return no(40002, "lead.lead_id: Missing data for required field.")
        for k in ("email", "phone"):
            if any(not HEX.match(x) for x in e.get("user", {}).get(k, [])): return no(40002, f"{k}: must be hashed")
    return no(0, "OK")

class H(http.server.BaseHTTPRequestHandler):
    def log_message(s, *a): pass
    def out(s, code, body, kind="application/json"):
        b = b"" if body is None else body.encode() if isinstance(body, str) else json.dumps(body).encode(); s.send_response(code); s.send_header("Content-Type", kind); s.send_header("Content-Length", str(len(b))); s.end_headers(); s.wfile.write(b)
    def go(s, method):
        u = urlparse(s.path); q = {k: v[0] for k, v in parse_qs(u.query).items()}; raw = s.rfile.read(int(s.headers.get("Content-Length") or 0)); p = u.path
        d = {k: v[0] for k, v in parse_qs(raw.decode()).items()} if "form" in (s.headers.get("Content-Type") or "") else json.loads(raw or b"{}")
        with lock:
            if p == "/_state": return s.out(200, S)
            if p == "/_reset": reset(); return s.out(200, {})
            if p == "/_set": S.update(d); return s.out(200, {})
            if p == "/_put": S[d["in"]].update(d["vals"]); return s.out(200, {})
            if p == "/_next": S["next"].append(d); return s.out(200, {})
            if p in ("/gauth", "/liauth"):  # the page where a person allows it
                kind = {"/gauth": "g", "/liauth": "li"}[p]
                if q.get("client_id") not in APPS[kind] or q.get("response_type") != "code": return s.out(400, "<h1>Error 401: invalid_client</h1>", "text/html")
                if kind == "g" and (q.get("access_type"), q.get("prompt")) != ("offline", "consent"): return s.out(400, "<h1>no refresh token</h1>", "text/html")
                S["seq"] += 1; code = f"code-{S['seq']}"; S["codes"][code] = {"kind": kind, "client": q["client_id"], "back": q["redirect_uri"], "scope": "openid email" if S["less"] else q["scope"]}
                a = q["redirect_uri"] + "?" + urlencode({"code": code, "state": q["state"]}); n = q["redirect_uri"] + "?" + urlencode({"error": "access_denied", "state": q["state"]})
                if q.get("now"): return s.out(200, {"code": code, "back": a, "stop": n})
                return s.out(200, f"<body style='font:16px sans-serif;padding:60px'><h1>{'Google' if kind == 'g' else 'LinkedIn'} (stand-in)</h1><p>Switchyard wants to send conversions.</p><a href='{a}'>Allow</a> <a href='{n}'>Cancel</a></body>", "text/html")
            S["log"].append({"at": p, "method": method, "q": q, "body": d if "token" not in p else {**d, "client_secret": "-"}, "t": time.time()})
            for n in S["next"]:
                if n["at"] in p and (not n.get("has") or n["has"] in json.dumps(d)):
                    n["times"] = n.get("times", 1) - 1
                    if n["times"] <= 0: S["next"].remove(n)
                    return s.out(n["status"], n.get("body", {"message": "Please try again later"}))
            try:
                if p in ("/gtoken", "/litoken"): r = token({"/gtoken": "g", "/litoken": "li"}[p], d)
                elif p == "/gdm/v1/events:ingest": r = ingest(s.headers, d)
                elif p == "/gdm/v1/requestStatus:retrieve": r = status(s.headers, q)
                elif p.startswith("/li/"): r = linkedin(s.headers, method, p[3:], q, d)
                elif p == "/ttbiz/open_api/v1.3/event/track/": r = tiktok(s.headers, d)
                else: r = 404, {"message": "Not found"}
            except Stop as e: r = e.code, e.body
            s.out(*r)
    def do_GET(s): s.go("GET")
    def do_POST(s): s.go("POST")

if __name__ == "__main__": http.server.ThreadingHTTPServer(("127.0.0.1", 9900), H).serve_forever()
