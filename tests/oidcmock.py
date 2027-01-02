"""Stand-in for sign-in services by OpenID Connect, part of netmock.py: /oidc/google, /oidc/ms/{directory}/v2.0 and /oidc/own.
S["oidc"]["who"] is the person who signs in next. It checks the client, the address to come back to and PKCE as RFC 7636 says, and signs with RS256."""
import base64, hashlib, json, re, time, uuid
from urllib.parse import unquote_plus, urlencode
from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.asymmetric import padding, rsa
H = "http://127.0.0.1:9900"; KEYS = {k: rsa.generate_private_key(65537, 2048) for k in ("k1", "k2", "thief")}
CLIENTS = {"oidc-client": "oidc secret/+", "second-client": "second-secret"}
b64 = lambda b: base64.urlsafe_b64encode(b).decode().rstrip("=")
def fresh(): return {"who": {"sub": "u1", "email": "bilal@northwind.test", "email_verified": True, "name": "Bilal"}, "key": "k1", "names": ["k1"], "claims": {}, "codes": {}, "tenant": "11111111-2222-3333-4444-555555555555", "asked": [], "basic": False}
def sign(claims, key, alg="RS256"):
    head = {"alg": alg, "kid": key if key != "thief" else "k1", "typ": "JWT"}; t = b64(json.dumps(head).encode()) + "." + b64(json.dumps(claims).encode())
    return t + "." + ("" if alg == "none" else b64(KEYS[key].sign(t.encode(), padding.PKCS1v15(), hashes.SHA256())))
def serve(method, p, q, d, h, S):
    """Returns status, body, headers."""
    O = S["oidc"]; m = re.match(r"/oidc/(google|own|ms/([^/]+)/v2\.0)(/.*)", p)
    if not m: return 404, {}, None
    at, tenant, rest = H + "/oidc/" + m[1], m[2], m[3]
    iss = "https://accounts.google.com" if m[1] == "google" else at if not tenant else H + "/oidc/ms/" + ("{tenantid}" if tenant in ("common", "organizations") else O["tenant"]) + "/v2.0"
    if m[1] == "google": iss = at
    if rest == "/.well-known/openid-configuration":
        return 200, {"issuer": iss, "authorization_endpoint": at + "/auth", "token_endpoint": at + "/token", "jwks_uri": at + "/keys", "token_endpoint_auth_methods_supported": ["client_secret_basic"] if O["basic"] else ["client_secret_post", "client_secret_basic"]}, None
    if rest == "/keys":
        return 200, {"keys": [{"kty": "RSA", "use": "sig", "alg": "RS256", "kid": k, "n": b64(n.n.to_bytes(256, "big")), "e": "AQAB"} for k in O["names"] for n in [KEYS[k].public_key().public_numbers()]]}, None
    if rest == "/auth":
        O["asked"].append(q)
        if q.get("client_id") not in CLIENTS or q.get("response_type") != "code" or q.get("code_challenge_method") != "S256" or not q.get("nonce") or "openid" not in q.get("scope", ""): return 400, {"error": "invalid_request"}, None
        code = uuid.uuid4().hex; O["codes"][code] = {"q": q, "who": O["who"], "iss": iss}
        back = {"error": "access_denied"} if O["who"].get("cancel") else {"code": code}
        return 302, None, {"Location": q["redirect_uri"] + "?" + urlencode({**back, "state": q["state"]})}
    if rest == "/token":
        if d.get("grant_type") == "refresh_token":
            r = O.setdefault("refresh", {}).pop(d.get("refresh_token"), None); O["refreshed"] = O.get("refreshed", 0) + 1
            if r is None or O.get("revoked"): return 400, {"error": "invalid_grant", "error_description": "Token has been revoked."}, None
            n = "r-" + uuid.uuid4().hex if tenant else d["refresh_token"]; O["refresh"][n] = r
            return 200, {"access_token": "good-" + uuid.uuid4().hex, "expires_in": O.get("lives", 3600), "scope": r, **({"refresh_token": n} if tenant else {})}, None
        c = O["codes"].pop(d.get("code"), None); no = lambda w: (400, {"error": "invalid_grant", "error_description": w}, None)
        if O["basic"]:
            i, s = base64.b64decode((h.get("Authorization") or "Basic Og==")[6:]).decode().split(":"); i, s = unquote_plus(i), unquote_plus(s)
        else: i, s = d.get("client_id"), d.get("client_secret")
        if CLIENTS.get(i) != s: return 401, {"error": "invalid_client", "error_description": "The client secret is wrong."}, None
        if not c: return no("The code was used already.")
        if c["q"]["redirect_uri"] != d.get("redirect_uri") or c["q"]["client_id"] != i: return no("Wrong address.")
        if b64(hashlib.sha256(d.get("code_verifier", "").encode()).digest()) != c["q"]["code_challenge"]: return no("PKCE failed.")
        now = int(time.time()); who = {k: v for k, v in c["who"].items()}; tid = who.pop("tid", O["tenant"])
        t = {"iss": c["iss"].replace("{tenantid}", tid), "aud": i, "iat": now, "exp": now + 3600, "nonce": c["q"]["nonce"], **({"tid": tid} if tenant else {}), **who, **O["claims"]}
        more = {}
        if c["q"].get("access_type") == "offline" or "offline_access" in c["q"].get("scope", ""):
            n = "r-" + uuid.uuid4().hex; sc = c["q"]["scope"] if not O.get("unticked") else "openid email"; O.setdefault("refresh", {})[n] = sc; more = {"refresh_token": n, "scope": sc}
        return 200, {**more, "access_token": "x", "token_type": "Bearer", "expires_in": 3600, "id_token": sign(t, O["key"], O.get("alg", "RS256"))}, None
    return 404, {}, None
