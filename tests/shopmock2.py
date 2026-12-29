"""Magento (/mage) and Daraz (/daraz) for shopmock.py. Both check signatures with their own code, and refuse fields that the real ones do not know."""
import base64, hashlib, hmac, json, re, time
from urllib.parse import parse_qsl, quote, unquote, urlparse
KEYS = ["ckey", "csecret", "mtoken", "msecret"]  # the four values of a Magento integration
IMG = "/%s.jpg"
def now(t=None): return time.strftime("%Y-%m-%d %H:%M:%S", time.gmtime(t))
e = lambda v: quote(str(v), safe="-._~")
class More:
    # ── Magento
    def mage_auth(self):
        a = self.headers.get("Authorization") or ""
        if a == "Bearer mtoken": return True
        if not a.startswith("OAuth "): return False
        p = dict((k, unquote(v)) for k, v in re.findall(r'(\w+)="([^"]*)"', a)); u = urlparse(self.path); sig = p.pop("oauth_signature")
        if p["oauth_consumer_key"] != KEYS[0] or p["oauth_token"] != KEYS[2] or abs(int(p["oauth_timestamp"]) - time.time()) > 300 or p["oauth_signature_method"] != "HMAC-SHA256": return False
        base = "&".join([self.command, e("http://" + self.headers["Host"] + u.path), e("&".join(sorted(e(k) + "=" + e(v) for k, v in list(p.items()) + parse_qsl(u.query, keep_blank_values=True))))])
        return base64.b64encode(hmac.new(f"{e(KEYS[1])}&{e(KEYS[3])}".encode(), base.encode(), hashlib.sha256).digest()).decode() == sig
    def mage(self, path, q, b, S, make, Stop):
        if not self.mage_auth(): return 401, {"message": "The consumer isn't authorized to access %resources.", "parameters": {"resources": "Magento_Catalog::products"}}
        path = self.path.split("?")[0]; p = [unquote(x) for x in path.split("/rest/V1/")[1].split("/")]; M = S["mage"]; g = M["goods"]; get = self.command == "GET"
        f = {}
        for k, v in q.items():
            m = re.match(r"searchCriteria\[filter_groups\]\[(\d+)\]\[filters\]\[0\]\[(\w+)\]", k)
            if m: f.setdefault(m[1], {})[m[2]] = v
        f = {x["field"]: (x["condition_type"], x["value"]) for x in f.values()}
        size, page = int(q.get("searchCriteria[pageSize]", 1000)), int(q.get("searchCriteria[currentPage]", 1))
        def cut(l): last = max(1, -(-len(l) // size)); n = min(page, last); return {"items": l[(n - 1) * size:n * size], "total_count": len(l), "search_criteria": {}}  # a page after the last one is the last one
        every = {x["sku"]: x for g_ in g.values() for x in [g_] + g_["variants"]}
        if p == ["store", "storeConfigs"]: return 200, [{"id": 1, "code": "default", "website_id": 1, "locale": "en_US", "base_currency_code": "PKR", "default_display_currency_code": "PKR", "secure_base_url": "https://mage.shop.test/", "base_media_url": "http://mage.shop.test/media/", "secure_base_media_url": "https://mage.shop.test/media/"}]
        if p == ["store", "websites"]: return 200, [{"id": 0, "code": "admin"}, {"id": 1, "code": "base"}]
        if p == ["customerGroups", "search"]: return 200, cut([{"id": i, "code": str(i)} for i in range(3)])
        def prod(x, kid=False, parent=None):
            i = int(x["id"]); attr = [{"attribute_code": "description", "value": f"<p>{x.get('description', '')}</p>"}, {"attribute_code": "url_key", "value": x["sku"].lower()}, {"attribute_code": "image", "value": IMG % x["id"]}, {"attribute_code": "category_ids", "value": ["5"]}]
            if x.get("special"): attr += [{"attribute_code": "special_price", "value": f"{x['special']:.6f}"}, {"attribute_code": "special_from_date", "value": "2020-01-01 00:00:00"}]
            return {"id": i, "sku": x["sku"], "name": x["name"] if not kid else parent["name"] + "-" + x["name"], "price": 0 if x.get("variants") else x["price"], "status": x.get("on", 1), "visibility": 1 if kid else 4, "type_id": "configurable" if x.get("variants") else "simple", "custom_attributes": attr, "extension_attributes": {"category_links": [{"position": 0, "category_id": str(i // 100 * 100 + i % 100)}]}}
        if p == ["products"] and get: return 200, cut([prod(x) for x in sorted(g.values(), key=lambda x: int(x["id"]))])
        if p[0] == "products": x = next((x for x in g.values() if x["sku"] == p[1]), None); return (200, prod(x)) if x else (404, {"message": "The product that was requested doesn't exist. Verify the product and try again."})
        if p == ["categories", "list"]: ids = f["entity_id"][1].split(","); return 200, {"items": [{"id": int(x["id"]), "name": x["category"]} for x in g.values() if x["id"] in ids]}
        if p[0] == "configurable-products" and p[2] == "children": x = next(x for x in g.values() if x["sku"] == p[1]); return 200, [prod(v, True, x) for v in x["variants"]]
        if p[0] == "stockItems": x = every.get(p[1]); return (200, {"item_id": 1, "product_id": 1, "stock_id": 1, "qty": x["stock"] + 3, "is_in_stock": x["stock"] > 0, "manage_stock": True, "use_config_manage_stock": True, "backorders": 0}) if x else (404, {"message": "no"})
        if p[:2] == ["inventory", "get-product-salable-quantity"]: return 200, every[p[2]]["stock"]
        if p[0] == "guest-carts":
            C = M.setdefault("carts", {})
            if len(p) == 1: i = f"cart{len(C) + 1}xyz"; C[i] = {"lines": [], "addr": None}; return 200, i
            c = C[p[1]]
            if p[2:] == ["items"]:
                it = b["cartItem"]; assert set(it) == {"quote_id", "sku", "qty"} and it["quote_id"] == p[1], it; x = every.get(it["sku"])
                if not x: raise Stop("The product that was requested doesn't exist. Verify the product and try again.")
                if x["stock"] < it["qty"]: return 400, {"message": "The requested qty is not available"}
                c["lines"].append((next(k for k, v in g.items() if x is v or x in v["variants"]), x["id"], it["qty"])); return 200, {}
            if p[2:] == ["estimate-shipping-methods"]: assert b["address"]["country_id"] == "PK", b; return 200, [{"carrier_code": "tablerate", "method_code": "bestway", "amount": 400, "available": True}, {"carrier_code": "flatrate", "method_code": "flatrate", "amount": 90, "available": True}, {"carrier_code": "free", "method_code": "free", "amount": 0, "available": False}]
            if p[2:] == ["shipping-information"]:
                a = b["addressInformation"]; need = {"firstname", "lastname", "street", "city", "country_id", "postcode", "telephone"}
                if not need <= set(a["shipping_address"]) or not all(a["shipping_address"][k] for k in need): return 400, {"message": "\"%fieldName\" is required. Enter and try again.", "parameters": {"fieldName": "postcode"}}
                assert type(a["shipping_address"]["street"]) is list; c["addr"] = a; return 200, {"payment_methods": [], "totals": {}}
            if p[2:] == ["payment-methods"]: return 200, [{"code": "checkmo", "title": "Check / Money order"}, {"code": "cashondelivery", "title": "Cash On Delivery"}]
            if p[2:] == ["payment-information"]:
                assert c["addr"] and "@" in b["email"] and b["paymentMethod"]["method"] in ("checkmo", "cashondelivery"), b
                o = make("mage", b["billingAddress"]["company"].replace("Order ", ""), c["lines"], b); o.update(ship=c["addr"]["shipping_address"], bill=b["billingAddress"], email=b["email"], method=b["paymentMethod"]["method"], way=c["addr"]["shipping_method_code"], at=time.time(), comments=[]); return 200, int(o["id"])
        def order(o):
            state = {"new": "new", "accepted": "processing", "sent": "complete", "done": "complete", "cancelled": "canceled", "held": "holded"}[o["status"]]; a = dict(o.get("ship") or {}); a.pop("same_as_billing", None)
            return {"entity_id": int(o["id"]), "increment_id": o["number"].zfill(9), "state": state, "status": state, "grand_total": o.get("total", 0), "order_currency_code": "PKR", "customer_email": o.get("email", ""), "coupon_code": o.get("coupon"), "created_at": now(o.get("at")), "updated_at": now(o.get("up") or o.get("at")), "billing_address": {"entity_id": int(o["id"]) * 10, **(o.get("bill") or a)}, "payment": {"method": o.get("method", "cashondelivery")},
                    "items": [{"item_id": n * 2 + 1, "name": g[l[0]]["name"], "sku": g[l[0]]["sku"], "qty_ordered": l[2], "price": 100} for n, l in enumerate(o["lines"]) if l[0] in g] + [{"item_id": 99, "parent_item_id": 1, "name": "the same as an option", "sku": "x", "qty_ordered": 1, "price": 0}] * bool(o["lines"]), "extension_attributes": {"shipping_assignments": [{"shipping": {"address": {"entity_id": int(o["id"]) * 10 + 1, "parent_id": int(o["id"]), "address_type": "shipping", **a}, "method": "flatrate_flatrate"}, "items": []}]}}
        if p == ["orders"]:
            l = sorted(M["orders"].values(), key=lambda o: o.get("up") or o.get("at") or 0); (k, (how, since)), = f.items() if f else (("updated_at", ("gteq", "")),); assert how == "gteq"
            return 200, cut([x for x in (order(o) for o in l) if x[k] >= since])
        if p == ["shipments"]: o = M["orders"].get(f["order_id"][1]); return 200, cut([{"entity_id": 1, "order_id": int(o["id"]), "tracks": [{"track_number": o["tracking"], "carrier_code": "custom"}] if o["tracking"] else []}] if o["status"] in ("sent", "done") else [])
        if p[0] == "salesRules":
            R = M.setdefault("rules", {})
            if p[1:] == ["search"]: return 200, cut([r for r in R.values() if r["name"] == f["name"][1]])
            r = b["rule"]; assert r["coupon_type"] == "SPECIFIC_COUPON" and r["use_auto_generation"] is True and r["website_ids"] == [1] and r["customer_group_ids"] == [0, 1, 2], r; i = len(R) + 1; R[str(i)] = {**r, "rule_id": i}; return 200, R[str(i)]
        if p[0] == "coupons":
            c = M["coupons"]
            if p[1:] == ["search"]: ids = f["coupon_id"][1].split(","); return 200, cut([{"coupon_id": x["coupon_id"], "code": x["code"], "times_used": x["used"]} for x in c.values() if str(x["coupon_id"]) in ids])
            x = b["coupon"]; assert str(x["rule_id"]) in M["rules"] and set(x) == {"rule_id", "code", "type", "is_primary", "times_used", "usage_limit", "usage_per_customer"}, x
            if x["code"].lower() in c: return 400, {"message": "Coupon with the same code already exists."}
            i = len(c) + 7001; c[x["code"].lower()] = {**x, "coupon_id": i, "used": 0, "rule": M["rules"][str(x["rule_id"])]}; return 200, {**x, "coupon_id": i}
        o = M["orders"].get(p[1]) if p[0] in ("orders", "order") else None
        if not o: return 404, {"message": "The entity that was requested doesn't exist. Verify the entity and try again."}
        if p[0] == "order" and p[2] == "invoice": o["paid"] = True; o["status"] = "accepted"; return 200, 1
        if p[2:] == ["comments"]: h = b["statusHistory"]; assert set(h) == {"comment", "is_customer_notified", "is_visible_on_front", "parent_id"} and h["is_customer_notified"] == 0; o.setdefault("comments", []).append(h["comment"]); return 200, True
        if p[2:] == ["cancel"]:
            if o["status"] in ("sent", "done", "cancelled"): return 200, False
            o["status"] = "cancelled"; return 200, True
        if p[2:] == ["hold"]:
            if o["status"] == "held": return 400, {"message": "A hold action is not available."}
            o["status"] = "held"; return 200, True
        if p[2:] == ["unhold"]:
            if o["status"] != "held": return 400, {"message": "You cannot remove the hold."}
            o["status"] = "new"; return 200, True
        if self.command == "PUT": a = b["entity"]; assert a["entity_id"] == int(o["id"]) * 10 + 1 and a["parent_id"] == int(o["id"]); o["ship"] = {k: v for k, v in a.items() if k not in ("entity_id", "parent_id", "address_type")}; return 200, a
        return 200, order(o)
    # ── Daraz: app key "dapp", secret "dsecret"
    def daraz(self, path, q, b, S, make, Stop):
        D = S["daraz"]; g = D["goods"]; T = D.setdefault("tokens", {"access": "dat-0", "refresh": "drt-0", "n": 0, "left": 7 * 86400}); no = lambda code, msg: (200, {"code": code, "type": "ISV", "message": msg, "request_id": "r1"}); yes = lambda d: (200, {"code": "0", "data": d, "request_id": "r1"})
        if path == "/daraz/oauth/authorize": return 200, {"client_id": q["client_id"], "state": q["state"], "redirect_uri": q["redirect_uri"]}
        name = path.split("/daraz/rest")[1]; v = dict(q if self.command == "GET" else b); sig = v.pop("sign", "")
        if v.get("app_key") != "dapp": return no("InvalidAppKey", "The specified App Key is invalid")
        if hmac.new(b"dsecret", (name + "".join(k + v[k] for k in sorted(v))).encode(), hashlib.sha256).hexdigest().upper() != sig: return no("IncompleteSignature", "The request signature does not conform to platform standards")
        assert abs(int(v["timestamp"]) / 1000 - time.time()) < 300 and v["sign_method"] == "sha256"
        def tok(): T["n"] += 1; T["access"], T["refresh"] = f"dat-{T['n']}", f"drt-{T['n']}"; return 200, {"access_token": T["access"], "refresh_token": T["refresh"], "expires_in": T["left"], "refresh_expires_in": 30 * 86400, "account": "seller@shop.test", "country": "pk", "account_platform": "seller_center", "code": "0", "request_id": "r1"}
        if name == "/auth/token/create": return tok() if v["code"] == "good-code" else no("InvalidCode", "Invalid authorization code")
        if name == "/auth/token/refresh": return tok() if v["refresh_token"] == T["refresh"] else no("IllegalRefreshToken", "The specified refresh token is invalid or expired")
        if v.get("access_token") != T["access"]: return no("IllegalAccessToken", "The specified access token is invalid or expired")
        if name == "/seller/get": return yes({"name": "Daraz Dev Shop", "short_code": "PK1", "email": "seller@shop.test"})
        def sku(x, n): return {"SkuId": int(x["id"]) * 10, "SellerSku": x["sku"], "ShopSku": x["sku"] + "_PK", "price": x["price"], "special_price": x.get("special", 0), "special_from_date": "2020-01-01 00:00", "special_to_date": "2099-01-01 00:00", "quantity": x["stock"], "Available": x["stock"], "Status": "active", "Url": f"https://www.daraz.pk/products/i{x['id']}.html", "Images": [], **({"color_family": n.split(" / ")[1], "size": n.split(" / ")[0]} if " / " in n else {})}
        show = lambda x: {"item_id": int(x["id"]), "status": "Active", "primary_category": 1, "images": ["https://static.daraz.pk/%s.jpg" % x["id"]], "attributes": {"name": x["name"], "short_description": f"<ul><li>{x['description']}</li></ul>", "brand": "No Brand"}, "skus": [sku(y, y["name"]) for y in x["variants"]] or [sku(x, x["name"])]}
        if name == "/products/get": l = sorted(g.values(), key=lambda x: x["id"]); n = int(v["offset"]); assert v["filter"] == "live"; return yes({"total_products": len(l), "products": [show(x) for x in l[n:n + min(int(v["limit"]), 2)]]})
        if name == "/product/item/get": x = g.get(v["item_id"]); return yes(show(x)) if x else no("208", "Item not found")
        if name == "/orders/get":
            since = v["update_after"]; assert re.match(r"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d[+-]\d\d:\d\d$", since) and v["sort_by"] == "updated_at"; l = sorted((o for o in D["orders"].values() if now(o.get("up") or o["at"]).replace(" ", "T") >= since[:19]), key=lambda o: o.get("up") or o["at"]); n = int(v["offset"])
            a = lambda o: {"first_name": o["name"], "last_name": "", "phone": o["phone"], "phone2": "", "address1": "House 9, Street 2", "address2": "", "address3": "Punjab", "address4": "Lahore - Gulberg", "address5": "", "city": "Lahore", "country": "Pakistan", "post_code": ""}
            return yes({"count": len(l[n:]), "countTotal": len(l), "orders": [{"order_id": int(o["id"]), "order_number": int(o["id"]), "statuses": [o.get("st", "pending")], "price": "1,000.00", "shipping_fee": "120.00", "payment_method": o.get("method", "COD"), "created_at": now(o["at"]) + " +0000", "updated_at": now(o.get("up") or o["at"]) + " +0000", "customer_first_name": o["name"], "customer_last_name": "", "address_shipping": a(o), "address_billing": a(o)} for o in l[n:n + int(v["limit"])]]})
        o = D["orders"].get(v.get("order_id", "")); line = lambda o, n: {"order_item_id": int(o["id"]) * 10 + n, "order_id": int(o["id"]), "name": "Cotton Shirt", "variation": "Size:M", "item_price": 1000.0, "paid_price": 950.0, "shipping_amount": 60.0, "currency": "PKR", "status": o.get("st", "pending"), "tracking_code": o.get("tracking", ""), "sku": "SH-M-B"}
        if name == "/order/items/get": return yes([line(o, 1), line(o, 2)]) if o else no("16", "Order not found")
        if name == "/order/failure_reason/get": return yes([{"reason_id": 10, "name": "Out of stock", "type": "canceled"}, {"reason_id": 11, "name": "Customer request", "type": "canceled"}, {"reason_id": 12, "name": "Wrong address", "type": "failed"}])
        if name == "/order/cancel": o = D["orders"][v["order_item_id"][:-1]]; assert v["reason_id"] == "11" and self.command == "POST"; o.setdefault("cut", []).append(v["order_item_id"]); o["st"] = "canceled" if len(o["cut"]) == 2 else o.get("st", "pending"); return yes(True)
        return no("InvalidApiPath", "The specified API path is invalid")
