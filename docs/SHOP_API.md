# Connect your own shop

For a site that is neither Shopify nor WooCommerce. Your site answers a few addresses, we ask them. In the panel: Chat sales, Shops, Add shop, Your own site. Enter the address below which they live (`https://shop.example.com/api/chat`) and a key that you choose.

Every request has `Authorization: Bearer <key>`. Everything is JSON in UTF-8. Prices are plain numbers in the currency of the product.

| Request | What it does |
|---|---|
| `GET /products?limit=100&cursor=…` | All products, page by page. We read them once an hour, or as often as you set. |
| `GET /products/{id}` | One product, now. We ask before the AI names a price and before an order. 404 when it is gone. |
| `POST /orders` | Makes an order. |
| `GET /orders/{id}` | How the order is getting on. |
| `POST /orders/{id}/cancel` | Cancels it. Answer 409 when it is too late. |
| `POST /orders/{id}/paid` | Optional. The customer paid everything after the order was made: `{"paid": 1300, "currency": "PKR"}`. Answer 404 when you do not need it. |
| `POST /coupons` | Optional. Makes a code for a coupon. Answer 409 when the code exists, and 404 when you do not need it. |

## Products

```json
{"products": [{
  "id": "101", "name": "Cotton shirt", "description": "Soft summer shirt", "category": "Shirts",
  "price": 2500, "old_price": 3000, "currency": "PKR", "stock": 12, "available": true,
  "url": "https://shop.example.com/p/101", "image": "https://shop.example.com/i/101.jpg", "sku": "SH",
  "variants": [{"id": "1011", "name": "M / Blue", "sku": "SH-M-B", "price": 2500, "stock": 4}]
}], "next": "page2"}
```

Needed are `id`, `name` and `price`. Leave `stock` out when you do not count it. `next` is any text; we send it back as `cursor`. Leave it out, or send null, on the last page. `GET /products/{id}` answers with one such product, without the list around it.

## Coupons

```json
{"code": "HI7KQ2MXPA", "type": "percent", "value": 10, "currency": "PKR", "min_amount": 5000,
 "ends_at": "2026-01-31T18:59:00Z", "once": true, "combine": false}
```

`type` is `percent`, `amount` or `shipping` (free delivery). `ends_at` is null when the code never ends. `once` means that one order may use it. Answer with `{"id": "77"}`. Tell us which order used a code in one of two ways: `coupon` in `switchyard('order', …)` on your website, or `POST /v1/coupons/{code}/use` of our API.

## Orders

```json
{"reference": "C1042", "customer": {"name": "Rabia Khan", "phone": "+923005551000", "email": ""},
 "address": {"street": "5 Mall Road", "city": "Lahore"},
 "items": [{"product_id": "101", "variant_id": "1011", "sku": "SH-M-B", "name": "Cotton shirt (M / Blue)", "quantity": 2, "price": 2500}],
 "delivery": 100, "total": 5100, "paid": 0, "currency": "PKR", "payment": "Cash on delivery", "note": ""}
```

Answer:

```json
{"id": "88", "number": "1088", "status": "new", "url": "https://shop.example.com/admin/orders/88", "tracking": "", "tracking_url": ""}
```

- **Never make the same `reference` twice.** When a line breaks we ask again with the same `reference` (also sent as `Idempotency-Key`). Answer with the order that you already made.
- `status` is `new`, `accepted`, `sent`, `done` or `cancelled`. The customer gets the message that is written for the state, with `tracking` when there is one.
- An order that you cannot take: answer 400 with `{"message": "This size is sold out."}`. We do not try again, and the team sees your sentence.
- An error of your server (500 and up), 429, or no answer: we try again for several hours.

## Tell us sooner

We look at open orders from time to time. To tell us at once, call `POST /v1/chat-orders/{id}/state` with the ID of your order and `{"status": "sent", "tracking": "TCS778"}`. The key is made under Integrations, API keys.
