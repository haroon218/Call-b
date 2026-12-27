"""Stand-in for the services of the browser makers: gives subscriptions, checks who sends (RFC 8292) and opens what was sealed (RFC 8291). Part of netmock.
POST /push/_new, GET /push/_got?id=, POST /push/_fate {id, status, times, after}; messages go to POST /push/<id>."""
import base64, json, os, time
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec, utils
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from cryptography.hazmat.primitives.kdf.hkdf import HKDF
P = {}
b64 = lambda b: base64.urlsafe_b64encode(b).decode().rstrip("=")
un = lambda s: base64.urlsafe_b64decode(s + "=" * (-len(s) % 4))
raw = lambda k: k.public_bytes(serialization.Encoding.X962, serialization.PublicFormat.UncompressedPoint)
def new():
    i = b64(os.urandom(12)); k = ec.generate_private_key(ec.SECP256R1()); a = os.urandom(16); P[i] = {"key": k, "auth": a, "got": [], "fate": [], "by": None}
    return {"endpoint": "http://127.0.0.1:9900/push/" + i, "keys": {"p256dh": b64(raw(k.public_key())), "auth": b64(a)}, "id": i}
def kdf(salt, ikm, info, n): return HKDF(hashes.SHA256(), n, salt, info).derive(ikm)
def take(i, h, body):
    if i.startswith("demo-"): return 201, None, {}  # the browsers of the demo company
    p = P.get(i)
    if not p: return 404, {"reason": "unknown"}, {}
    if p["fate"]:
        f = p["fate"][0]; f["times"] -= 1
        if f["times"] <= 0: p["fate"].pop(0)
        return f["status"], {}, {"Retry-After": str(f["after"])} if f.get("after") else {}
    try: # who sends
        kind, rest = h["Authorization"].split(" ", 1); v = dict(x.strip().split("=", 1) for x in rest.split(",")); a, b, c = v["t"].split("."); head, claims, sig = json.loads(un(a)), json.loads(un(b)), un(c)
        assert kind == "vapid" and head["alg"] == "ES256" and claims["aud"] == "http://127.0.0.1:9900" and time.time() < claims["exp"] <= time.time() + 86400 and claims["sub"].startswith(("mailto:", "https:", "http:")), (head, claims)
        ec.EllipticCurvePublicKey.from_encoded_point(ec.SECP256R1(), un(v["k"])).verify(utils.encode_dss_signature(int.from_bytes(sig[:32]), int.from_bytes(sig[32:])), f"{a}.{b}".encode(), ec.ECDSA(hashes.SHA256()))
        if p["by"] and p["by"] != v["k"]: return 403, {"reason": "another key"}, {}
        p["by"] = v["k"]
    except Exception as e: return 401, {"reason": repr(e)}, {}
    if h.get("Content-Encoding") != "aes128gcm" or not (h.get("TTL") or "").isdigit() or len(body) > 4096 or len(h.get("Topic") or "") > 32: return 400, {"reason": "headers"}, {}
    try: # what is inside
        salt, rs, n = body[:16], int.from_bytes(body[16:20]), body[20]; theirs, text = body[21:21 + n], body[21 + n:]; assert len(text) <= rs
        s = p["key"].exchange(ec.ECDH(), ec.EllipticCurvePublicKey.from_encoded_point(ec.SECP256R1(), theirs)); ikm = kdf(p["auth"], s, b"WebPush: info\0" + raw(p["key"].public_key()) + theirs, 32)
        t = AESGCM(kdf(salt, ikm, b"Content-Encoding: aes128gcm\0", 16)).decrypt(kdf(salt, ikm, b"Content-Encoding: nonce\0", 12), text, None).rstrip(b"\0"); assert t[-1] == 2, "end"
    except Exception as e: return 400, {"reason": repr(e)}, {}
    p["got"].append({**json.loads(t[:-1]), "_ttl": int(h["TTL"]), "_topic": h.get("Topic"), "_at": time.time()}); return 201, None, {}
def serve(method, path, q, h, body):
    if path == "_new": return 200, new(), {}
    if path == "_got": return 200, P[q["id"]]["got"], {}
    if path == "_fate": d = json.loads(body); P[d.pop("id")]["fate"].append({"times": 1, **d}); return 200, {}, {}
    return take(path, h, body)
