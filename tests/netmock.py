#!/usr/bin/env python3
"""Stand-in for Google, LinkedIn and TikTok on :9900 for development and tests: sign-in pages, tokens, the Data Manager API, the Conversions API, the Events API,
and for posts: LinkedIn pages, TikTok, YouTube, Google Business with its reviews.
It checks what it gets as their public documentation says: unknown fields, hashes, accounts, headers. No real account was used.
GET /_state, POST /_reset, POST /_set {key: value}, POST /_next {at, status, times, body} breaks the next requests to an address that contains at."""
import base64, datetime, http.server, json, re, threading, time, uuid
import oldblog, oidcmock, pushbox, searchmock
from urllib.parse import parse_qs, urlencode, urlparse
lock = threading.RLock(); S = {}
APPS = {"g": {"g-client": "g-secret", "g-own": "g-own-secret"}, "li": {"li-client": "li-secret", "li-pages": "li-pages-secret"}, "tt": {"tt-client": "tt-secret"}}
def reset(): S.clear(); S.update({"oidc": oidcmock.fresh(), "search": searchmock.fresh(), "rates": {"USD": 1, "PKR": 281.4, "EUR": .915, "GBP": .785, "AED": 3.6725, "SAR": 3.75, "INR": 85.6, "JPY": 151.2, "TRY": 38.4, "CNY": 7.2, "KWD": .3075}, "log": [], "next": [], "codes": {}, "tokens": {}, "renew": {}, "fate": {}, "asked": {}, "rules": {"5123456": [{"id": 701, "name": "Old purchase", "type": "PURCHASE", "conversionMethod": "CONVERSIONS_API", "enabled": True}, {"id": 702, "name": "Pixel", "type": "LEAD", "conversionMethod": "INSIGHT_TAG", "enabled": True}, {"id": 703, "name": "Off", "type": "LEAD", "conversionMethod": "CONVERSIONS_API", "enabled": False}]}, "up": {}, "posts": [], "files": {}, "pages": {"5001": "Northwind Traders", "5002": "Northwind Outlet"}, "slow": 1,
    "creator": {"creator_username": "northwind", "creator_nickname": "Northwind Shop", "privacy_level_options": ["PUBLIC_TO_EVERYONE", "MUTUAL_FOLLOW_FRIENDS", "SELF_ONLY"], "comment_disabled": False, "duet_disabled": False, "stitch_disabled": True, "max_video_post_duration_sec": 300},
    "places": {"locations/701": ["Northwind Lahore", "Lahore"], "locations/702": ["Northwind Karachi", "Karachi"]}, "reviews": {}, "less": False, "norenew": False, "partner": False, "lives": 3600, "seq": 900})
reset()
class Stop(Exception):
    def __init__(s, code, body): s.code, s.body = code, body
HOST = "http://127.0.0.1:9900"
def google(field, text, reason): return Stop(400, {"error": {"code": 400, "message": "There was a problem with the request.", "status": "INVALID_ARGUMENT", "details": [{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": "INVALID_ARGUMENT", "domain": "datamanager.googleapis.com"}, {"@type": "type.googleapis.com/google.rpc.BadRequest", "fieldViolations": [{"field": field, "description": text, "reason": reason}]}]}})
def only(d, keys, where):
    for k in d:
        if k not in keys: raise google(where + "." + k, f"Invalid JSON payload received. Unknown name \"{k}\" at '{where}'", "INVALID_ARGUMENT")
HEX = re.compile(r"[0-9a-fA-F]{64}$")
def jwt(email): return ".".join(base64.urlsafe_b64encode(json.dumps(x).encode()).decode().rstrip("=") for x in ({"alg": "RS256"}, {"email": email, "sub": "1"})) + ".sig"

def token(kind, q):
    """Changes a code or a refresh token into a token, as RFC 6749 says."""
    if kind == "tt": q = {**q, "client_id": q.get("client_key")}
    if APPS[kind].get(q.get("client_id")) != q.get("client_secret") or not q.get("client_id"): raise Stop(401, {"error": "invalid_client", "error_description": "Unauthorized"})
    if q.get("grant_type") == "authorization_code":
        c = S["codes"].pop(q.get("code"), None)
        if not c or c["kind"] != kind or c["client"] != q["client_id"] or c["back"] != q.get("redirect_uri"): raise Stop(400, {"error": "invalid_grant", "error_description": "Bad Request"})
        t = {"kind": kind, "scope": c["scope"], "client": c["client"]}
    elif q.get("grant_type") == "refresh_token":
        t = S["renew"].get(q.get("refresh_token"))
        if not t or t["client"] != q["client_id"]: raise Stop(400, {"error": "invalid_grant", "error_description": "Token has been expired or revoked."})
    else: raise Stop(400, {"error": "unsupported_grant_type"})
    if kind == "tt": S["renew"].pop(q.get("refresh_token"), None)  # each one works a single time
    S["seq"] += 1; a = f"{kind}-token-{S['seq']}"; S["tokens"][a] = {**t, "until": time.time() + S["lives"]}; out = {"access_token": a, "expires_in": S["lives"] if kind == "g" else 5184000, "scope": t["scope"], "token_type": "Bearer"}
    if kind == "li": S["tokens"][a]["until"] = time.time() + 5184000
    if q["grant_type"] == "authorization_code":
        if kind == "g": out["id_token"] = jwt("ads@shop.test")
        if not S["norenew"] and (kind == "g" or S["partner"]): S["renew"]["r-" + a] = t; out["refresh_token"] = "r-" + a; out.update({"refresh_token_expires_in": 31536000} if kind == "li" else {})
    if kind == "tt": S["renew"]["r-" + a] = t; out.update({"refresh_token": "r-" + a, "refresh_expires_in": 15552000, "open_id": "tt-open-1", "expires_in": S["lives"]})
    return 200, out

def bearer(h, kind, scope):
    t = S["tokens"].get((h.get("Authorization") or "").removeprefix("Bearer "))
    if not t or t["kind"] != kind or t["until"] < time.time():
        raise Stop(401, {"error": {"code": 401, "message": "Request had invalid authentication credentials.", "status": "UNAUTHENTICATED"}} if kind == "g" else {"status": 401, "serviceErrorCode": 65600, "code": "INVALID_ACCESS_TOKEN", "message": "Invalid access token"})
    if scope not in t["scope"].replace(",", " ").split(): raise Stop(403, {"message": "Not enough permissions to access", "status": 403})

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
    if not path.startswith("/rest/conversion"): return pages(h, method, path, q, d)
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

def pages(h, method, path, q, d):
    """Pages on LinkedIn: who manages them, pictures, videos, posts."""
    bad = lambda t: Stop(400, {"status": 400, "code": "INVALID_ARGUMENT", "message": t}); ours = lambda o: o.removeprefix("urn:li:organization:") in S["pages"]
    if path == "/rest/organizationAcls":
        bearer(h, "li", "rw_organization_admin")
        if (q.get("q"), q.get("role"), q.get("state")) != ("roleAssignee", "ADMINISTRATOR", "APPROVED"): raise bad("Unknown finder")
        return 200, {"elements": [{"organization": "urn:li:organization:" + n, "role": "ADMINISTRATOR", "state": "APPROVED"} for n in S["pages"]]}
    if path == "/rest/organizations":
        bearer(h, "li", "rw_organization_admin"); m = re.fullmatch(r"List\(([\d,]+)\)", q.get("ids", ""))
        if not m: raise bad("Invalid ids")
        return 200, {"results": {n: {"id": int(n), "localizedName": S["pages"][n]} for n in m[1].split(",")}, "statuses": {}, "errors": {}}
    bearer(h, "li", "w_organization_social"); a = q.get("action")
    if path in ("/rest/images", "/rest/videos") and a == "initializeUpload":
        i = d["initializeUploadRequest"]; S["seq"] += 1; n = S["seq"]
        if not ours(i["owner"]): raise Stop(403, {"status": 403, "message": "Organization permissions must be used when using organization as owner"})
        if path.endswith("images"): u = f"urn:li:image:{n}"; S["up"][f"li-{n}-0"] = {"urn": u, "size": None}; return 200, {"value": {"uploadUrl": f"{HOST}/li-up/li-{n}-0", "image": u, "uploadUrlExpiresAt": 1}}
        u, size, step, l = f"urn:li:video:{n}", i["fileSizeBytes"], 4194304 if i["fileSizeBytes"] > 9e6 else max(1, i["fileSizeBytes"] // 2 + 1), []
        for k, a in enumerate(range(0, size, step)): S["up"][f"li-{n}-{k}"] = {"urn": u, "size": min(size, a + step) - a}; l.append({"uploadUrl": f"{HOST}/li-up/li-{n}-{k}", "firstByte": a, "lastByte": min(size, a + step) - 1})
        return 200, {"value": {"video": u, "uploadInstructions": l, "uploadToken": "", "uploadUrlsExpireAt": 1}}
    if path == "/rest/videos" and a == "finalizeUpload":
        f = d["finalizeUploadRequest"]; want = [k for k, x in S["up"].items() if x.get("urn") == f["video"]]
        if f["uploadedPartIds"] != ["etag-" + k for k in want]: raise bad("The uploaded parts do not match")
        S["files"][f["video"]] = {"parts": len(want), "asked": 0}; return 200, None
    if path.startswith("/rest/videos/"):
        x = S["files"][path.rsplit("/", 1)[1].replace("%3A", ":")]; x["asked"] += 1
        if S["fate"].get("video"): return 200, {"status": "PROCESSING_FAILED", "processingFailureReason": S["fate"]["video"]}
        return 200, {"status": "AVAILABLE" if x["asked"] > S["slow"] else "PROCESSING"}
    if path == "/rest/posts" and method == "POST":
        for k in ("author", "commentary", "visibility", "distribution", "lifecycleState"):
            if k not in d: raise bad(f"/{k} :: field is required but not found")
        if not ours(d["author"]): raise Stop(403, {"status": 403, "message": "The page is not yours"})
        if re.search(r"[|{}@\[\]()<>*_~]", re.sub(r"\\.", "", d["commentary"])): raise bad("commentary has a sign that is not masked")
        c = d.get("content", {}); ids = [c["media"]["id"]] if "media" in c else [i["id"] for i in c.get("multiImage", {}).get("images", [])]
        if any(i not in S["files"] for i in ids) or "multiImage" in c and len(ids) < 2: raise bad("/content :: the file is not there")
        if "article" in c and not c["article"].get("title"): raise bad("/content/article/title :: field is required")
        S["seq"] += 1; u = f"urn:li:share:{S['seq']}"; S["posts"].append({"on": "linkedin", "id": u, **d}); return 201, None, {"x-restli-id": u}
    raise Stop(404, {"status": 404, "message": "Not found"})

def content(h, method, path, q, d):
    """The Content Posting API of TikTok."""
    ok = lambda x: (200, {"data": x, "error": {"code": "ok", "message": "", "log_id": "1"}}); no = lambda c, t="", code=400: Stop(code, {"error": {"code": c, "message": t or c, "log_id": "1"}})
    try: bearer(h, "tt", "user.info.basic" if "user" in path else "video.publish")
    except Stop: raise no("access_token_invalid", "The access token is invalid or not found in the request.", 401)
    if path == "/v2/user/info/": return ok({"user": {"open_id": "tt-open-1", "display_name": "Northwind Shop", "avatar_url": ""}})
    if path == "/v2/post/publish/creator_info/query/": return ok(S["creator"])
    if path == "/v2/post/publish/status/fetch/":
        x = S["files"].get(d.get("publish_id"))
        if not x: raise no("invalid_publish_id")
        x["asked"] += 1
        if S["fate"].get("tiktok"): return ok({"status": "FAILED", "fail_reason": S["fate"]["tiktok"]})
        if x["asked"] <= S["slow"]: return ok({"status": "PROCESSING_UPLOAD", "uploaded_bytes": 1})
        if not x.get("done"): x["done"] = True; S["posts"].append({"on": "tiktok", "id": d["publish_id"], **x["post"]})
        return ok({"status": "PUBLISH_COMPLETE", **({"publicaly_available_post_id": [7300000000000 + S["seq"]]} if x["post"]["post_info"]["privacy_level"] == "PUBLIC_TO_EVERYONE" else {})})
    i, src = d.get("post_info", {}), d.get("source_info", {})
    if i.get("privacy_level") not in S["creator"]["privacy_level_options"]: raise no("privacy_level_option_mismatch")
    if S["fate"].get("audit") and i["privacy_level"] != "SELF_ONLY": raise no("unaudited_client_can_only_post_to_private_accounts", code=403)
    if i.get("brand_content_toggle") and i["privacy_level"] == "SELF_ONLY": raise no("invalid_param")
    S["seq"] += 1; n = f"v_pub~{S['seq']}"
    if path == "/v2/post/publish/video/init/":
        size, step, k = src["video_size"], src["chunk_size"], src["total_chunk_count"]
        if src["source"] != "FILE_UPLOAD" or k != max(1, size // step) or k > 1 and not 5 << 20 <= step <= 64 << 20 or k == 1 and step != size: raise no("invalid_param", "The total chunk count is invalid")
        S["files"][n] = {"asked": 0, "post": d}; S["up"][n] = {"size": size, "at": 0, "tt": True}; return ok({"publish_id": n, "upload_url": f"{HOST}/tt-up/{n}"})
    if path == "/v2/post/publish/content/init/":
        if d.get("media_type") != "PHOTO" or d.get("post_mode") != "DIRECT_POST" or src.get("source") != "PULL_FROM_URL" or not 1 <= len(src["photo_images"]) <= 35 or len(i.get("title", "")) > 90: raise no("invalid_param")
        if S["fate"].get("domain"): raise no("url_ownership_unverified", code=403)
        S["files"][n] = {"asked": 0, "post": d}; return ok({"publish_id": n})
    raise no("not_found", code=404)

STAR = ["ONE", "TWO", "THREE", "FOUR", "FIVE"]
def youtube(h, method, path, q, d):
    if path == "/youtube/v3/channels": bearer(h, "g", "https://www.googleapis.com/auth/youtube.readonly"); return 200, {"items": [{"id": "UCnorth", "snippet": {"title": "Northwind TV", "thumbnails": {"default": {"url": ""}}}}]}
    bearer(h, "g", "https://www.googleapis.com/auth/youtube.upload"); n, t = d["snippet"], d["snippet"]["title"]
    if path != "/upload/youtube/v3/videos" or q.get("uploadType") != "resumable" or q.get("part") != "snippet,status" or not h.get("X-Upload-Content-Length"): raise Stop(400, {"error": {"code": 400, "message": "Bad request"}})
    if S["fate"].get("quota"): raise Stop(403, {"error": {"code": 403, "message": "The request cannot be completed because you have exceeded your quota.", "errors": [{"message": "You have exceeded your quota.", "reason": "quotaExceeded"}]}})
    if not 1 <= len(t) <= 100 or "<" in t + n["description"] or d["status"]["privacyStatus"] not in ("public", "unlisted", "private") or "selfDeclaredMadeForKids" not in d["status"]: raise Stop(400, {"error": {"code": 400, "errors": [{"message": "The request metadata specifies an invalid video title.", "reason": "invalidTitle"}]}})
    S["seq"] += 1; n = f"yt-{S['seq']}"; S["up"][n] = {"size": int(h["X-Upload-Content-Length"]), "video": d}; return 200, None, {"Location": f"{HOST}/yt-up/{n}?upload_id=1"}

def business(h, method, host, path, q, d):
    """Google Business Profile: accounts, places, posts and reviews."""
    bearer(h, "g", "https://www.googleapis.com/auth/business.manage"); path = path.replace("/v1/", "/").replace("/v4/", "/"); acc = "accounts/42"
    if S["fate"].get("access"): raise Stop(429, {"error": {"code": 429, "message": "Quota exceeded for quota metric 'Requests' and limit 'Requests per minute' of service", "status": "RESOURCE_EXHAUSTED"}})
    if host == "gbacc" and path == "/accounts": return 200, {"accounts": [{"name": acc, "accountName": "Northwind", "type": "PERSONAL"}]}
    if host == "gbinfo" and path == f"/{acc}/locations":
        if "readMask" not in q: raise Stop(400, {"error": {"code": 400, "message": "read_mask is required"}})
        return 200, {"locations": [{"name": n, "title": x[0], "storefrontAddress": {"locality": x[1]}} for n, x in S["places"].items()]}
    m = re.fullmatch(rf"/{acc}/(locations/\d+)/(localPosts|reviews)(?:/([^/]+)/reply)?", path)
    if host != "gbiz" or not m or m[1] not in S["places"]: raise Stop(404, {"error": {"code": 404, "message": "Requested entity was not found.", "status": "NOT_FOUND"}})
    if m[2] == "localPosts":
        a = d.get("callToAction", {})
        if d.get("topicType") != "STANDARD" or not d.get("summary") or len(d["summary"]) > 1500 or a and a["actionType"] != "CALL" and not a.get("url") or a.get("actionType") == "CALL" and "url" in a: raise Stop(400, {"error": {"code": 400, "message": "Request contains an invalid argument.", "status": "INVALID_ARGUMENT", "details": [{"errorDetails": [{"code": 1, "field": "summary", "message": "The post is not valid"}]}]}})
        S["seq"] += 1; n = f"{acc}/{m[1]}/localPosts/{S['seq']}"; S["posts"].append({"on": "business", "id": n, **d}); return 200, {"name": n, "state": "REJECTED" if S["fate"].get("business") else "LIVE", **d}
    l = S["reviews"].setdefault(m[1], [])
    if m[3]:
        x = next((x for x in l if x["reviewId"] == m[3]), None)
        if not x or method == "DELETE" and "reviewReply" not in x: raise Stop(404, {"error": {"code": 404, "message": "Requested entity was not found."}})
        if method == "DELETE": del x["reviewReply"]; return 200, {}
        x["reviewReply"] = {"comment": d["comment"], "updateTime": now()}; x["updateTime"] = now(); return 200, x["reviewReply"]
    l = sorted(l, key=lambda x: x["updateTime"], reverse=True); a = int(q.get("pageToken") or 0); n = int(q["pageSize"])
    if q.get("orderBy") != "updateTime desc" or n > 50: raise Stop(400, {"error": {"code": 400, "message": "bad order"}})
    return 200, {"reviews": l[a:a + n], "totalReviewCount": len(l), "averageRating": 4.2, **({"nextPageToken": str(a + n)} if len(l) > a + n else {})}
def now(): return datetime.datetime.now(datetime.timezone.utc).isoformat().replace("+00:00", "Z")

def upload(h, p, raw):
    """Takes a file, or a part of it, at the address that was given out."""
    x = S["up"].get(p.split("/", 2)[2])
    if not x: raise Stop(404, {"message": "unknown upload"})
    if p.startswith("/li-up"):
        if "Bearer li-" not in (h.get("Authorization") or "") or x["size"] not in (None, len(raw)): raise Stop(400, {"message": "wrong part"})
        S["files"].setdefault(x["urn"], {"asked": 0})["size"] = len(raw); return 201, None, {"ETag": '"etag-' + p.split("/", 2)[2] + '"'}
    if p.startswith("/yt-up"):
        if len(raw) != x["size"]: raise Stop(400, {"error": {"message": "wrong size"}})
        n = p.split("/", 2)[2]; S["posts"].append({"on": "youtube", "id": n, **x["video"]}); return 200, {"id": n, "status": {"uploadStatus": "uploaded"}}
    if h.get("Content-Range") != f"bytes {x['at']}-{x['at'] + len(raw) - 1}/{x['size']}" or h.get("Authorization"): raise Stop(416, {"message": "wrong range"})
    x["at"] += len(raw); return 201 if x["at"] == x["size"] else 206, None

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
    def out(s, code, body, more=None, kind="application/json"):
        b = b"" if body is None else body if isinstance(body, bytes) else body.encode() if isinstance(body, str) else json.dumps(body).encode(); s.send_response(code); s.send_header("Content-Type", kind); s.send_header("Content-Length", str(len(b))); [s.send_header(k, v) for k, v in (more or {}).items()]; s.end_headers(); s.wfile.write(b)
    def go(s, method):
        u = urlparse(s.path); q = {k: v[0] for k, v in parse_qs(u.query).items()}; raw = s.rfile.read(int(s.headers.get("Content-Length") or 0)); p = u.path
        if p.startswith("/push/"):
            with lock: c, b, more = pushbox.serve(method, p[6:], q, s.headers, raw)
            return s.out(c, b, more)
        if p.startswith("/old"): c, b, kind = oldblog.serve(p, q); return s.out(c, b, None, kind)
        if p == "/robots.txt" or p.startswith(("/shopsite", "/goodsite", "/out-gone")): c, b, kind, more = searchmock.web(p, S["search"], s.headers.get("User-Agent")); return s.out(c, b, more, kind)
        if p == "/sy-push.js": return s.out(200, S["file"], None, "text/javascript") if S.get("file") else s.out(404, {})  # the website of a customer
        up = p.startswith(("/li-up/", "/yt-up/", "/tt-up/")); d = {"bytes": len(raw)} if up else {k: v[0] for k, v in parse_qs(raw.decode()).items()} if "form" in (s.headers.get("Content-Type") or "") else json.loads(raw or b"{}")
        with lock:
            if p == "/_state": return s.out(200, S)
            if p == "/_reset": reset(); return s.out(200, {})
            if p == "/_set": S.update(d); return s.out(200, {})
            if p == "/_put": S[d["in"]].update(d["vals"]); return s.out(200, {})
            if p == "/_next": S["next"].append(d); return s.out(200, {})
            if p.startswith("/oidc/"): c, b, more = oidcmock.serve(method, p, q, d, s.headers, S); return s.out(c, b, more)
            if p in ("/gauth", "/liauth", "/ttauth"):  # the page where a person allows it
                kind = {"/gauth": "g", "/liauth": "li", "/ttauth": "tt"}[p]
                if kind == "tt": q["client_id"] = q.get("client_key")
                if q.get("client_id") not in APPS[kind] or q.get("response_type") != "code": return s.out(400, "<h1>Error 401: invalid_client</h1>", None, "text/html")
                if kind == "g" and (q.get("access_type"), q.get("prompt")) != ("offline", "consent"): return s.out(400, "<h1>no refresh token</h1>", None, "text/html")
                S["seq"] += 1; code = f"code-{S['seq']}"; S["codes"][code] = {"kind": kind, "client": q["client_id"], "back": q["redirect_uri"], "scope": "openid email" if S["less"] else q["scope"]}
                a = q["redirect_uri"] + "?" + urlencode({"code": code, "state": q["state"]}); n = q["redirect_uri"] + "?" + urlencode({"error": "access_denied", "state": q["state"]})
                if q.get("now"): return s.out(200, {"code": code, "back": a, "stop": n})
                return s.out(200, f"<body style='font:16px sans-serif;padding:60px'><h1>{dict(g='Google', li='LinkedIn', tt='TikTok')[kind]} (stand-in)</h1><p>Switchyard wants to use your account.</p><a href='{a}'>Allow</a> <a href='{n}'>Cancel</a></body>", None, "text/html")
            S["log"].append({"at": p, "method": method, "q": q, "body": d if "token" not in p else {**d, "client_secret": "-"}, "head": {k: s.headers[k] for k in ("Content-Range",) if s.headers.get(k)}, "t": time.time()})
            for n in S["next"]:
                if n["at"] in p and (not n.get("has") or n["has"] in json.dumps(d)):
                    n["times"] = n.get("times", 1) - 1
                    if n["times"] <= 0: S["next"].remove(n)
                    return s.out(n["status"], n.get("body", {"message": "Please try again later"}))
            try:
                if p.startswith("/rates/"):
                    x = S["rates"]
                    if p == "/rates/open": r = 200, {"result": "success", "base_code": "USD", "rates": x}
                    elif p == "/rates/ecb":
                        e = x["EUR"]; return s.out(200, '<?xml version="1.0" encoding="UTF-8"?><gesmes:Envelope xmlns:gesmes="http://www.gesmes.org/xml/2002-08-01" xmlns="http://www.ecb.int/vocabulary/2002-08-01/eurofxref"><gesmes:subject>Reference rates</gesmes:subject><Cube><Cube time="2026-12-30">' + "".join(f'<Cube currency="{k}" rate="{v / e:.6f}"/>' for k, v in x.items() if k in ("USD", "GBP", "INR", "JPY")) + "</Cube></Cube></gesmes:Envelope>", None, "text/xml")
                    elif p == "/rates/own": r = 200, {"base": "EUR", "data": {k: {"code": k, "value": round(v / x["EUR"], 8)} for k, v in x.items()}}
                    else: r = 200, {"hello": "world"}
                elif p in ("/gtoken", "/litoken", "/tttoken"): r = token({"/gtoken": "g", "/litoken": "li", "/tttoken": "tt"}[p], d)
                elif up: r = upload(s.headers, p, raw)
                elif p.startswith("/ttopen/"): r = content(s.headers, method, p[7:], q, d)
                elif p.startswith("/gapi/webmasters/"): bearer(s.headers, "g", "https://www.googleapis.com/auth/webmasters"); r = searchmock.serve(method, p[5:], d, S["search"], lambda c, t: Stop(c, {"error": {"code": c, "message": t}}))
                elif p.startswith("/gsc/v1/urlInspection/index:inspect"): bearer(s.headers, "g", "https://www.googleapis.com/auth/webmasters"); r = searchmock.inspect(d, S["search"], lambda c, t: Stop(c, {"error": {"code": c, "message": t}}))
                elif p == "/indexnow/indexnow": S["search"]["told"].append(d); r = S["search"].get("tellcode", 202), None
                elif p.startswith("/gapi/"): r = youtube(s.headers, method, p[5:], q, d)
                elif p.startswith(("/gbacc/", "/gbinfo/", "/gbiz/")): r = business(s.headers, method, p.split("/")[1], "/" + p.split("/", 2)[2], q, d)
                elif p == "/gdm/v1/events:ingest": r = ingest(s.headers, d)
                elif p == "/gdm/v1/requestStatus:retrieve": r = status(s.headers, q)
                elif p.startswith("/li/"): r = linkedin(s.headers, method, p[3:], q, d)
                elif p == "/ttbiz/open_api/v1.3/event/track/": r = tiktok(s.headers, d)
                else: r = 404, {"message": "Not found"}
            except Stop as e: r = e.code, e.body
            s.out(*r)
    def do_GET(s): s.go("GET")
    def do_POST(s): s.go("POST")
    def do_PUT(s): s.go("PUT")
    def do_DELETE(s): s.go("DELETE")

if __name__ == "__main__": http.server.ThreadingHTTPServer(("127.0.0.1", 9900), H).serve_forever()
