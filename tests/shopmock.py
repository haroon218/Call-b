#!/usr/bin/env python3
"""Stand-in shops on :9300 for development and tests: Shopify (/shopify), WooCommerce (/woo), the plain shop API (/plain, docs/SHOP_API.md), Magento (/mage) and Daraz (/daraz).
All sell the same goods. GET /_state shows orders and calls, POST /_set changes stock, prices and order states, POST /_next {"status":500,"after":true} breaks the next order call:
with "after" the order is made, and only the answer is lost."""
import base64, http.server, json, re, threading, time
from urllib.parse import parse_qs, urlparse
from shopmock2 import More
lock = threading.RLock()
IMG = "https://cdn.shop.test/%s.jpg"
def goods():
    return {"101": {"id": "101", "name": "Cotton Shirt", "description": "Soft summer shirt, 100% cotton.", "category": "Shirts", "sku": "SH", "variants": [
                {"id": "1011", "name": "M / Blue", "sku": "SH-M-B", "price": 2500, "stock": 4}, {"id": "1012", "name": "L / Blue", "sku": "SH-L-B", "price": 2700, "stock": 0}, {"id": "1013", "name": "L / White", "sku": "SH-L-W", "price": 2700, "stock": 9}]},
            "102": {"id": "102", "name": "Leather Belt", "description": "Brown belt.", "category": "Belts", "sku": "BE-1", "price": 1200, "stock": 10, "variants": []},
            "103": {"id": "103", "name": "Wool Scarf", "description": "Warm scarf.", "category": "Scarves", "sku": "SC-1", "price": 900, "stock": 0, "variants": []}}
S = {}
def reset(): S.update({k: {"goods": goods(), "orders": {}, "seq": 1000, "coupons": {}} for k in ("shopify", "woo", "plain", "mage", "daraz")}, calls=[], next=[])
reset()
class Stop(Exception): pass
def find(sh, pid, vid):
    g = S[sh]["goods"].get(str(pid)) if pid else next((g for g in S[sh]["goods"].values() for v in g["variants"] + [g] if str(v["id"]) == str(vid) or f"9{g['id']}" == str(vid)), None)
    return g, next((v for v in g["variants"] if str(v["id"]) == str(vid)), g) if g else None
def make(sh, ref, lines, info):
    """lines: (product, variant, quantity)"""
    for p, v, n in lines:
        g, x = find(sh, p, v)
        if not g: raise Stop("unknown product")
        if x["stock"] < n: raise Stop("not enough stock")
    for p, v, n in lines: find(sh, p, v)[1]["stock"] -= n
    S[sh]["seq"] += 1; i = str(S[sh]["seq"]); S[sh]["orders"][i] = o = {"id": i, "number": i, "ref": ref, "status": "new", "tracking": "", "lines": lines, "info": info}; return o
class H(More, http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *a): pass
    def out(self, o, code=200):
        b = json.dumps(o).encode(); self.send_response(code); self.send_header("Content-Type", "application/json"); self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
    def run(self):
        raw = self.rfile.read(int(self.headers.get("Content-Length") or 0)); u = urlparse(self.path); q = {k: v[0] for k, v in parse_qs(u.query, keep_blank_values=True).items()}
        try: b = json.loads(raw or b"{}")
        except ValueError: b = {k: v[0] for k, v in parse_qs(raw.decode()).items()}
        if u.path == "/_state": return self.out(S)
        if u.path == "/_reset": reset(); return self.out({})
        if u.path == "/_next": S["next"].append(b); return self.out({})
        if u.path == "/_order":  # an order that a buyer made in the shop
            o = {"id": b["id"], "number": b["id"], "ref": "", "status": "new", "tracking": "", "lines": [], "info": {}, "added": [], "tags": [], "notes": [], "address": b.get("address", {}), "at": time.time(), **b.get("more", {})}; S[b["shop"]]["orders"][b["id"]] = o; return self.out(o)
        if u.path == "/_set":
            for k in ("shopify", "woo", "plain", "mage", "daraz"):
                if b.get("shop") not in (None, k): continue
                for pid, ch in b.get("goods", {}).items():
                    if ch is None: S[k]["goods"].pop(pid, None); continue
                    for x in S[k]["goods"].values():
                        for y in [x] + x["variants"]:
                            if y["id"] == pid: y.update(ch)
                for x in S[k]["coupons"].values():
                    if x["code"].lower() == str(b.get("coupon")).lower(): x["used"] += 1
                for oid, ch in b.get("orders", {}).items():
                    if oid in S[k]["orders"]: S[k]["orders"][oid].update(ch)
            return self.out({})
        with lock:
            S["calls"].append({"method": self.command, "path": self.path, "body": b, "headers": dict(self.headers)}); del S["calls"][:-300]
            is_order = self.command == "POST" and u.path.endswith(("/orders", "/payment-information")) or "orderCreate(" in str(b)
            n = S["next"].pop(0) if S["next"] and (is_order or S["next"][0].get("any")) else {}
        time.sleep(n.get("wait", 0))
        if n.get("status") and not n.get("after"): return self.out({"message": "Broken"}, n["status"])
        with lock:
            try: code, r = {"shopify": self.shopify, "woo": self.woo, "plain": self.plain, "mage": lambda *a: self.mage(*a, S, make, Stop), "daraz": lambda *a: self.daraz(*a, S, make, Stop)}[u.path.split("/")[1]](u.path, q, b)
            except Stop as e: code, r = 400, {"message": str(e), "code": "stop"}
        if n.get("status"): return self.out({"message": "Broken"}, n["status"])
        self.out(r, code)
    do_GET = do_POST = do_PUT = do_DELETE = run
    # ── the plain shop API
    def plain(self, path, q, b):
        if self.headers.get("Authorization") != "Bearer plain-key": return 401, {"message": "wrong key"}
        p = path.split("/")[2:]; g = S["plain"]["goods"]
        show = lambda x: {"id": x["id"], "name": x["name"], "description": x["description"], "category": x["category"], "sku": x["sku"], "price": x.get("price") or x["variants"][0]["price"], "currency": "PKR", "stock": x.get("stock"), "url": "https://plain.shop.test/p/" + x["id"], "image": IMG % x["id"], "variants": x["variants"]}
        order = lambda o: {"id": o["id"], "number": o["number"], "status": o["status"], "tracking": o["tracking"], "tracking_url": "", "url": "https://plain.shop.test/o/" + o["id"]}
        if p == ["products"]:  # two pages, to see that all are read
            l = sorted(g.values(), key=lambda x: x["id"]); i = int(q.get("cursor") or 0); return 200, {"products": [show(x) for x in l[i:i + 2]], "next": i + 2 if i + 2 < len(l) else None}
        if p[0] == "products": return (200, show(g[p[1]])) if p[1] in g else (404, {"message": "no product"})
        if p == ["orders"]:
            if not b.get("reference") or self.headers.get("Idempotency-Key") != b["reference"]: raise Stop("reference")
            old = next((o for o in S["plain"]["orders"].values() if o["ref"] == b["reference"]), None)
            return 200, order(old or make("plain", b["reference"], [(i["product_id"], i["variant_id"], i["quantity"]) for i in b["items"]], b))
        if p == ["coupons"]:
            c = S["plain"]["coupons"]
            if b["code"] in c: return 409, {"message": "taken"}
            c[b["code"]] = {**b, "used": 0}; return 201, {"id": "p-" + b["code"]}
        o = S["plain"]["orders"].get(p[1])
        if not o: return 404, {"message": "no order"}
        if p[2:] == ["paid"]: o["paid"] = b["paid"]; return 200, {}
        if p[2:] == ["cancel"]:
            if o["status"] in ("sent", "done"): return 409, {"message": "it is on the way"}
            o["status"] = "cancelled"
        return 200, order(o)
    # ── WooCommerce
    def woo(self, path, q, b):
        if self.headers.get("Authorization") != "Basic " + base64.b64encode(b"ck_dev:cs_dev").decode(): return 401, {"code": "woocommerce_rest_cannot_view", "message": "Sorry, you cannot list resources."}
        p = path.split("/wp-json/wc/v3/")[1].split("/"); g = S["woo"]["goods"]
        def st(x): return {"price": str(x["price"]), "regular_price": str(x["price"]), "stock_status": "instock" if x["stock"] > 0 else "outofstock", "stock_quantity": x["stock"], "manage_stock": True, "backorders_allowed": False, "purchasable": True, "sku": x["sku"]}
        def show(x):
            v = x["variants"]; r = {"id": int(x["id"]), "name": x["name"], "type": "variable" if v else "simple", "status": "publish", "permalink": "https://woo.shop.test/product/" + x["id"], "description": "<p>" + x["description"] + "</p>", "short_description": "", "categories": [{"name": x["category"]}], "images": [{"src": IMG % x["id"]}]}
            r.update(st(x) if not v else {"price": str(min(y["price"] for y in v)), "regular_price": "", "stock_status": "instock", "stock_quantity": None, "manage_stock": False, "backorders_allowed": False, "purchasable": True, "sku": x["sku"]}); return r
        order = lambda o: {"id": int(o["id"]), "number": o["number"], "status": {"new": "processing", "accepted": "processing", "sent": "completed", "done": "delivered", "cancelled": "cancelled"}[o["status"]], "meta_data": [{"id": 1, "key": "chat_reference", "value": o["ref"]}] + ([{"key": "_wc_shipment_tracking_items", "value": [{"tracking_number": o["tracking"], "custom_tracking_link": ""}]}] if o["tracking"] else [])}
        if p == ["data", "currencies", "current"]: return 200, {"code": "PKR"}
        if p == ["products"]: return 200, [show(x) for x in g.values()][: int(q["per_page"])] if q.get("page", "1") == "1" else []
        if p[0] == "products" and p[2:] == ["variations"]: return 200, [{"id": int(v["id"]), "attributes": [{"name": "o", "option": t} for t in v["name"].split(" / ")], "status": "publish", **st(v)} for v in g[p[1]]["variants"]]
        if p[0] == "products": return (200, show(g[p[1]])) if p[1] in g else (404, {"code": "woocommerce_rest_product_invalid_id", "message": "Invalid ID."})
        if p == ["orders"]:
            if self.command == "GET": return 200, [order(o) for o in S["woo"]["orders"].values()]
            for l in b["line_items"]:
                if type(l["product_id"]) is not int: raise Stop("line_items[0][product_id] is not of type integer.")
            return 201, order(make("woo", b["meta_data"][0]["value"], [(str(l["product_id"]), str(l.get("variation_id", "")), l["quantity"]) for l in b["line_items"]], b))
        if p[0] == "coupons":
            c = S["woo"]["coupons"]
            if self.command == "GET": return 200, [{"id": x["id"], "code": k, "usage_count": x["used"]} for k, x in c.items() if str(x["id"]) in q["include"].split(",")]
            bad = set(b) - {"code", "description", "discount_type", "amount", "free_shipping", "minimum_amount", "date_expires_gmt", "usage_limit", "usage_limit_per_user", "individual_use"}
            if bad or type(b["amount"]) is not str: raise Stop(f"fields {bad}")
            if b["code"].lower() in c: return 400, {"code": "woocommerce_rest_coupon_code_already_exists", "message": "The coupon code already exists"}
            S["woo"]["seq"] += 1; c[b["code"].lower()] = {**b, "id": S["woo"]["seq"], "used": 0}; return 201, {"id": S["woo"]["seq"], "code": b["code"].lower()}
        o = S["woo"]["orders"].get(p[1])
        if not o: return 404, {"message": "Invalid ID."}
        if self.command == "PUT" and "set_paid" in b: o["paid"] = b["set_paid"]
        elif self.command == "PUT" and "fee_lines" in b: o.setdefault("added", []).extend(b["fee_lines"])
        elif self.command == "PUT" and "shipping" in b: o.setdefault("address", {}).update(b["shipping"])
        elif self.command == "PUT": o["status"] = {"cancelled": "cancelled"}[b["status"]]
        return 200, order(o)
    # ── Shopify
    def shopify(self, path, q, b):
        if path.endswith("/admin/oauth/access_token"):
            ok = b.get("client_id") == "cid" and b.get("client_secret") == "csecret" and b.get("grant_type") == "client_credentials"
            return (200, {"access_token": "shpat_day", "scope": "read_products,write_orders", "expires_in": 86399}) if ok else (400, {"error": "invalid_client"})
        if self.headers.get("X-Shopify-Access-Token") not in ("shpat_day", "shpat_dev"): return 401, {"errors": "[API] Invalid API key or access token"}
        t, v, g = b["query"], b.get("variables") or {}, S["shopify"]["goods"]; gid = lambda k, i: f"gid://shopify/{k}/{i}"
        def var(x, name): return {"id": gid("ProductVariant", x["id"] if name != "Default Title" else "9" + x["id"]), "title": name, "sku": x["sku"], "price": f"{x['price']:.2f}", "compareAtPrice": None, "availableForSale": x["stock"] > 0, "inventoryQuantity": x["stock"], "inventoryPolicy": "DENY", "inventoryItem": {"tracked": True}}
        def show(x): return {"id": gid("Product", x["id"]), "title": x["name"], "description": x["description"], "productType": x["category"], "onlineStoreUrl": "https://shopify.shop.test/products/" + x["id"], "status": "ACTIVE", "featuredMedia": {"preview": {"image": {"url": IMG % x["id"]}}},
                             "variants": {"nodes": [var(y, y["name"]) for y in x["variants"]] or [var(x, "Default Title")], "pageInfo": {"hasNextPage": False}}}
        def order(o): return {"id": gid("Order", o["id"]), "name": "#" + o["number"], "statusPageUrl": "https://shopify.shop.test/o/" + o["id"], "cancelledAt": "2026-01-01T00:00:00Z" if o["status"] == "cancelled" else None, "displayFulfillmentStatus": "FULFILLED" if o["status"] in ("sent", "done") else "UNFULFILLED",
                              "fulfillments": [{"displayStatus": "DELIVERED" if o["status"] == "done" else "IN_TRANSIT", "trackingInfo": [{"number": o["tracking"], "url": "https://track.test/" + o["tracking"]}]}] if o["status"] in ("sent", "done") else []}
        d = lambda **k: (200, {"data": k})
        if "statusPageUrl" in t and t != "query($id:ID!){order(id:$id){statusPageUrl}}": return 200, {"errors": [{"message": "This app is not approved to access the statusPageUrl field.", "extensions": {"code": "ACCESS_DENIED"}}]}  # after the order was made
        assert "/2026-10/" in path, path
        if "currentAppInstallation" in t: return d(currentAppInstallation={"accessScopes": [{"handle": "read_products"}, {"handle": "write_orders"}, {"handle": "read_orders"}]})
        if "{shop{" in t: return d(shop={"name": "Dev Shop", "currencyCode": "PKR"})
        if "orderCreate(" in t:
            o = v["order"]; ref = o["sourceIdentifier"]
            if not all(re.match(r"gid://shopify/ProductVariant/\d+$", l.get("variantId", "")) for l in o["lineItems"]): return 200, {"errors": [{"message": "Variable $order was provided invalid value"}]}
            try: return d(orderCreate={"order": order(make("shopify", ref, [(None, l["variantId"].split("/")[-1], l["quantity"]) for l in o["lineItems"]], o)), "userErrors": []})
            except Stop as e: return d(orderCreate={"order": None, "userErrors": [{"field": ["order", "lineItems"], "message": str(e)}]})
        if "orderMarkAsPaid(" in t: S["shopify"]["orders"][v["input"]["id"].split("/")[-1]]["paid"] = True; return d(orderMarkAsPaid={"userErrors": []})
        if "orderEditBegin(" in t:
            o = S["shopify"]["orders"].get(v["id"].split("/")[-1])
            if not o or o["status"] == "cancelled": return d(orderEditBegin={"calculatedOrder": None, "userErrors": [{"message": "The order cannot be edited."}]})
            o["edit"] = []; return d(orderEditBegin={"calculatedOrder": {"id": gid("CalculatedOrder", o["id"])}, "userErrors": []})
        if "orderEditAddCustomItem(" in t:
            if v["price"]["currencyCode"] != "PKR": return d(orderEditAddCustomItem={"userErrors": [{"message": "The currency is wrong."}]})
            S["shopify"]["orders"][v["id"].split("/")[-1]]["edit"].append({"name": v["title"], "total": v["price"]["amount"]}); return d(orderEditAddCustomItem={"userErrors": []})
        if "orderEditCommit(" in t: o = S["shopify"]["orders"][v["id"].split("/")[-1]]; o.setdefault("added", []).extend(o.pop("edit")); return d(orderEditCommit={"userErrors": []})
        if "orderUpdate(" in t:
            a = v["input"]["shippingAddress"]; bad = set(a) - {"firstName", "lastName", "company", "phone", "address1", "address2", "city", "provinceCode", "zip", "countryCode"}
            if bad: return 200, {"errors": [{"message": f"Field is not defined on MailingAddressInput: {bad}"}]}
            S["shopify"]["orders"][v["input"]["id"].split("/")[-1]]["address"] = a; return d(orderUpdate={"userErrors": []})  # all of it is replaced
        if "shippingAddress{" in t:
            a = S["shopify"]["orders"][v["id"].split("/")[-1]].get("address") or {}; return d(order={"shippingAddress": {"firstName": a.get("firstName"), "lastName": a.get("lastName"), "company": None, "phone": a.get("phone"), "city": a.get("city"), "provinceCode": None, "zip": a.get("zip"), "countryCodeV2": a.get("countryCode")}})
        if "tagsAdd(" in t: S["shopify"]["orders"].get(v["id"].split("/")[-1], {}).setdefault("tags", []).extend(v["tags"]); return d(tagsAdd={"userErrors": []})
        if "orderCancel(" in t: S["shopify"]["orders"][v["id"].split("/")[-1]]["status"] = "cancelled"; return d(orderCancel={"orderCancelUserErrors": []})
        for m, arg in (("discountCodeBasicCreate", "basicCodeDiscount"), ("discountCodeFreeShippingCreate", "freeShippingCodeDiscount")):
            if m + "(" not in t: continue
            c, w = S["shopify"]["coupons"], v["d"]; ok = {"title", "code", "startsAt", "endsAt", "context", "appliesOncePerCustomer", "combinesWith", "usageLimit", "minimumRequirement"} | ({"customerGets"} if "Basic" in m else {"destination"})
            if set(w) - ok or not {"title", "code", "startsAt", "context"} <= set(w): return 200, {"errors": [{"message": f"Field is not defined: {set(w) - ok}"}]}
            if any(x["code"].lower() == w["code"].lower() for x in c.values()): return d(**{m: {"codeDiscountNode": None, "userErrors": [{"code": "TAKEN", "message": "Code must be unique."}]}})
            S["shopify"]["seq"] += 1; i = gid("DiscountCodeNode", S["shopify"]["seq"]); c[i] = {**w, "used": 0}; return d(**{m: {"codeDiscountNode": {"id": i}, "userErrors": []}})
        if "nodes(ids" in t: return d(nodes=[{"id": i, "codeDiscount": {"asyncUsageCount": S["shopify"]["coupons"][i]["used"]}} if i in S["shopify"]["coupons"] else None for i in v["i"]])
        if "orders(" in t: r = v["q"].split("'")[1]; return d(orders={"nodes": [order(o) for o in S["shopify"]["orders"].values() if o["ref"] == r]})
        if "order(id" in t: o = S["shopify"]["orders"].get(v["id"].split("/")[-1]); return d(order=order(o) if o else None)
        if "products(" in t: return d(products={"nodes": [show(x) for x in g.values()], "pageInfo": {"hasNextPage": False, "endCursor": None}})
        if "product(id" in t: x = g.get(v["id"].split("/")[-1]); return d(product=show(x) if x else None)
        return 200, {"errors": [{"message": "Unknown query"}]}
if __name__ == "__main__": http.server.ThreadingHTTPServer(("127.0.0.1", 9300), H).serve_forever()
