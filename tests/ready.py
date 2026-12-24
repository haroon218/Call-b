"""Claude with the key of tests/aimock.py as the usual model."""
from live import api
KEY = "sk-ant-dev-key"

def ai_ready(key=KEY):
    r = api("super", "GET", "/platform/ai/providers"); p = next(x for x in r["providers"] if x["kind"] == "claude")
    api("super", "POST", "/platform/ai/providers", {"id": p["id"], "name": p["name"], "key": key, "enabled": True})
    m = next(x for x in r["models"] if x["model"] == "claude-opus-5-6")["id"]
    api("super", "PUT", "/platform/ai", {"enabled": True, "model_id": m, "backup_id": 0, "effort": "low", "price": 0.02, "month_limit": 0}); return m
