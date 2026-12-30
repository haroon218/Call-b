package api

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The page of one order. The link goes out by WhatsApp, by email or with your own messages. Who has the link may decide.

//go:embed order.html
var orderFiles embed.FS
var orderPage = template.Must(template.ParseFS(orderFiles, "order.html"))

func (s *Server) orderPageRoutes() {
	open := func(f func(w http.ResponseWriter, r *http.Request, o *orderShort, u *orderSetup) error) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			var id int64
			var o orderShort
			gone := func() error { http.Error(w, "This link does not exist.", 404); return nil }
			link := r.PathValue("link")
			if len(link) < 12 || s.DB.Sys.QueryRow(r.Context(), "SELECT o.id FROM orders o JOIN companies c ON c.id=o.company_id AND c.status<>'suspended' AND 'robocall'=ANY(c.modules) WHERE o.link=$1", link).Scan(&id) != nil || s.shortOrder(r.Context(), id, &o) != nil {
				return gone()
			}
			u, err := s.orderSetup(r.Context(), o.Company)
			if err != nil {
				return err
			}
			if !u.Page {
				return gone()
			}
			return f(w, r, &o, u)
		}
	}
	s.public("GET /o/{link}", open(func(w http.ResponseWriter, r *http.Request, o *orderShort, u *orderSetup) error {
		return s.orderShow(w, r, o, u, r.URL.Query().Get("ok"), "")
	}))
	s.public("POST /o/{link}", open(func(w http.ResponseWriter, r *http.Request, o *orderShort, u *orderSetup) error {
		if !s.limits.ok("order:"+o.Link, 30, 10*time.Minute) {
			return s.orderShow(w, r, o, u, "", "Too many tries. Wait a few minutes.")
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if r.ParseForm() != nil {
			return s.orderShow(w, r, o, u, "", "The form could not be read. Try again.")
		}
		ctx, done := r.Context(), ""
		opened := o.open()
		switch act := r.PostForm.Get("act"); {
		case act == "confirm" && opened:
			if s.decide(ctx, o.ID, "confirmed", "page") {
				done = "confirmed"
			}
		case act == "cancel" && opened && u.PageStop:
			if s.decide(ctx, o.ID, "cancelled", "page") {
				done = "cancelled"
			}
		case act == "address" && u.PageAddr && (opened || o.Status == "confirmed") && s.notSent(ctx, o):
			a, c := strings.Join(strings.Fields(r.PostForm.Get("address")), " "), strings.TrimSpace(r.PostForm.Get("city"))
			if len([]rune(a)) > 500 || len([]rune(c)) > 100 {
				return s.orderShow(w, r, o, u, "", "The address is too long.")
			}
			if l := u.lacks(a, c); len(l) > 0 {
				o.Address, o.City = a, c
				return s.orderShow(w, r, o, u, "", lackWords(l))
			}
			if err := s.newAddress(ctx, o.ID, a, c); err != nil {
				return err
			}
			done = "address"
		case act == "offer" && o.Kind == "order" && (opened || o.Status == "confirmed") && s.notSent(ctx, o):
			if err := s.takeOffer(ctx, o.ID); err != nil {
				return err
			}
			done = "offer"
		case act == "pay" && o.Status != "cancelled":
			p, err := s.orderPay(ctx, o)
			if err != nil {
				return s.orderShow(w, r, o, u, "", "Paying online does not work at the moment.")
			}
			http.Redirect(w, r, "/pay/"+p.Code, http.StatusSeeOther)
			return nil
		}
		if done == "" {
			return s.orderShow(w, r, o, u, "", "This is not possible any more. The shop is working on your order.")
		}
		http.Redirect(w, r, "/o/"+o.Link+"?ok="+done, http.StatusSeeOther)
		return nil
	}))
}

func (o *orderShort) open() bool {
	switch o.Status {
	case "pending", "no_answer", "failed", "change_requested", "agent", "review":
		return true
	}
	return false
}

func (s *Server) notSent(ctx context.Context, o *orderShort) bool {
	var d string
	s.DB.Sys.QueryRow(ctx, "SELECT delivery FROM orders WHERE id=$1", o.ID).Scan(&d)
	return d == "" || o.Kind == "undelivered"
}

func lackWords(l []string) string {
	say := map[string]string{"address": "Write your address.", "words": "This address is very short. Write the house, the street and the area.", "number": "Write the number of the house or flat.", "sense": "This is not an address.", "city": "We do not know this city. Write its full name."}
	out := []string{}
	for _, x := range l {
		out = append(out, say[x])
	}
	return strings.Join(out, " ")
}

// decide stores the choice of a buyer who is not on the phone.
func (s *Server) decide(ctx context.Context, order int64, status, by string) bool {
	t, err := s.DB.Sys.Exec(ctx, "UPDATE orders SET status=$2,decided_at=now(),decided_by=$3,hold='' WHERE id=$1 AND status IN ('pending','no_answer','failed','change_requested','agent','review')", order, status, by)
	if err != nil || t.RowsAffected() == 0 {
		return false
	}
	if s.OrderDecided != nil {
		s.OrderDecided(order, by)
	}
	return true
}

// payOffer is what a buyer pays now, when the path of the order allows it.
func (s *Server) payOffer(ctx context.Context, o *orderShort) (sum, off float64, ok bool) {
	if o.Path == nil || o.Kind != "order" || o.Paid > 0 || !(o.Amount > 0) || s.DB.Sys.QueryRow(ctx, "SELECT pay_off::float8 FROM order_paths WHERE id=$1 AND pay_now", *o.Path).Scan(&off) != nil {
		return
	}
	round := math.Pow10(2)
	if units(strings.ToUpper(o.Currency)) == 1 {
		round = 1
	}
	sum = math.Round(o.Amount*(100-off)/100*round) / round
	l, err := s.ways(ctx, o.Company, []int64{}, strings.ToUpper(o.Currency))
	return sum, off, err == nil && len(l) > 0 && sum > 0
}

// orderPay makes the payment of an order, or gives the open one again.
func (s *Server) orderPay(ctx context.Context, o *orderShort) (*payment, error) {
	sum, _, ok := s.payOffer(ctx, o)
	if !ok {
		return nil, conflict("This order cannot be paid online.")
	}
	if p, err := s.paymentBy(ctx, "p.robo_id=$1 AND p.status IN ('open','check') ORDER BY p.id DESC LIMIT 1", o.ID); err == nil && sameSum(p.Amount, sum) {
		return p, nil
	}
	return s.newPayment(ctx, o.Company, 0, payAsk{Robo: o.ID, Contact: deref(o.Contact), Amount: sum, Currency: o.Currency, About: "Order " + o.Number, Name: o.Name, Phone: o.Phone, Email: o.Email})
}

// orderPaid is called once when the money of an order came. A paid order needs no call.
func (s *Server) orderPaid(ctx context.Context, order int64, p *payment) {
	if _, err := s.DB.Sys.Exec(ctx, "UPDATE orders SET paid=paid+$2 WHERE id=$1", order, p.Amount); err != nil {
		slog.Error("paid order", "order", order, "err", err)
		return
	}
	var o orderShort
	if s.shortOrder(ctx, order, &o) != nil {
		return
	}
	if o.Status == "cancelled" {
		s.DB.Sys.Exec(ctx, "UPDATE payments SET problem='The order was cancelled before the money came. Give it back, or make a new order.' WHERE id=$1", p.ID)
		s.payNotice(ctx, p, "paid for order "+o.Number+", which was cancelled before.")
		return
	}
	s.Emit(o.Company, "order.paid", M{"id": o.Ext, "order_id": o.ID, "number": o.Number, "paid": o.Paid, "amount": o.Amount, "currency": o.Currency, "client_id": o.Client, "contact_id": deref(o.Contact)})
	s.decide(ctx, order, "confirmed", "payment")
	s.Hub.ToPerm(o.Company, "orders.view", "order", M{"id": order})
	var platform, base, creds string
	if s.DB.Sys.QueryRow(ctx, "SELECT s.platform,s.base_url,s.credentials_enc FROM orders o JOIN stores s ON s.id=o.store_id WHERE o.id=$1 AND s.write_back AND s.base_url<>'' AND s.credentials_enc<>''", order).Scan(&platform, &base, &creds) != nil {
		return
	}
	cred, err := s.Box.Open(creds)
	if err == nil {
		switch platform {
		case "shopify":
			err = s.shopifyDo(ctx, base, cred, o.Ext, func(call shopAsk, gid string) error {
				_, err := call("mutation($input:OrderMarkAsPaidInput!){orderMarkAsPaid(input:$input){userErrors{message}}}", M{"input": M{"id": gid}})
				return err
			})
		case "woocommerce":
			err = s.wooPut(ctx, base, cred, o.Ext, M{"set_paid": true, "transaction_id": p.no()})
		}
	}
	if err != nil {
		s.Hub.ToPerm(o.Company, "orders.edit", "notice", M{"text": "Order " + o.Number + " is paid, but the shop could not be told: " + err.Error(), "kind": "error"})
	}
}

func (s *Server) orderShow(w http.ResponseWriter, r *http.Request, o *orderShort, u *orderSetup, done, problem string) error {
	ctx := r.Context()
	var shop string
	var offer struct {
		item  string
		price float64
	}
	if err := s.DB.Sys.QueryRow(ctx, "SELECT coalesce(k.name,s.name,c.name) FROM orders o JOIN companies c ON c.id=o.company_id LEFT JOIN stores s ON s.id=o.store_id LEFT JOIN clients k ON k.id=o.client_id WHERE o.id=$1", o.ID).Scan(&shop); err != nil {
		return err
	}
	may := s.notSent(ctx, o)
	open := o.open()
	d := M{"O": o, "Shop": shop, "Text": u.PageText, "Open": open, "Bad": problem, "Calling": o.Status == "calling", "Again": o.Kind == "undelivered", "CanStop": open && u.PageStop, "CanMove": u.PageAddr && may && (open || o.Status == "confirmed"),
		"Total": cash(o.Amount, o.Currency), "Lacks": "", "Done": map[string]string{"confirmed": "Thank you. Your order is confirmed.", "cancelled": "Your order is cancelled.", "address": "We have your new address.", "offer": "It is added to your order."}[done]}
	if o.Kind == "undelivered" {
		switch done {
		case "confirmed":
			d["Done"] = "Thank you. We bring the parcel once more."
		case "cancelled":
			d["Done"] = "Thank you for telling us. The parcel goes back to the shop."
		}
	}
	if l := u.lacks(o.Address, o.City); len(l) > 0 && u.PageAddr {
		d["Lacks"] = lackWords(l)
	}
	items := []M{}
	for _, i := range o.Items {
		m := M{"Name": i.Name, "Qty": i.Qty}
		if i.Price > 0 {
			m["Sum"] = cash(i.Price*float64(max(1, i.Qty)), o.Currency)
		}
		items = append(items, m)
	}
	d["Items"] = items
	if o.Offer != "taken" && o.Kind == "order" && may && o.Status == "confirmed" && s.DB.Sys.QueryRow(ctx, "SELECT f.item,f.price::float8 FROM orders o JOIN order_offers f ON f.id=o.offer_id AND f.active WHERE o.id=$1", o.ID).Scan(&offer.item, &offer.price) == nil {
		d["Offer"], d["OfferPrice"] = offer.item, cash(offer.price, o.Currency)
	}
	if sum, off, ok := s.payOffer(ctx, o); ok && o.Status != "cancelled" {
		d["Pay"] = cash(sum, o.Currency)
		if off > 0 {
			d["Off"] = strconv.FormatFloat(off, 'f', -1, 64)
			d["Save"] = cash(o.Amount-sum, o.Currency)
		}
	}
	if o.Paid > 0 {
		d["Paid"] = cash(o.Paid, o.Currency)
	}
	d["Look"] = s.brand(ctx, o.Company).page()
	d["My"], _ = s.acctOf(r, o.Company)
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; frame-ancestors 'none'; base-uri 'none'")
	if problem != "" {
		w.WriteHeader(409)
	}
	return orderPage.Execute(w, d)
}

// ── what changes in the shop ──

type shopAsk func(q string, vars M) (map[string]any, error)

// shopifyDo talks to the API of Shopify about one order.
func (s *Server) shopifyDo(ctx context.Context, base, token, ext string, f func(call shopAsk, gid string) error) error {
	if strings.Trim(ext, "0123456789") != "" || ext == "" {
		return fmt.Errorf("the order ID is not from Shopify")
	}
	token, err := s.shopifyToken(ctx, base, token)
	if err != nil {
		return err
	}
	return f(func(q string, vars M) (map[string]any, error) { return s.shopifyAsk(ctx, base, token, q, vars) }, "gid://shopify/Order/"+ext)
}

// shopifyAdd adds the product of an offer to an order that exists. The app of the shop needs the right write_order_edits.
func (s *Server) shopifyAdd(ctx context.Context, base, token, ext, item string, price float64, cur string) error {
	return s.shopifyDo(ctx, base, token, ext, func(call shopAsk, gid string) error {
		out, err := call("mutation($id:ID!){orderEditBegin(id:$id){calculatedOrder{id} userErrors{message}}}", M{"id": gid})
		if err != nil {
			return err
		}
		edit, _ := dig(out, "orderEditBegin", "calculatedOrder", "id").(string)
		if edit == "" {
			return fmt.Errorf("Shopify does not let us change this order")
		}
		if _, err = call("mutation($id:ID!,$title:String!,$price:MoneyInput!){orderEditAddCustomItem(id:$id,title:$title,price:$price,quantity:1,requiresShipping:true){userErrors{message}}}", M{"id": edit, "title": item, "price": M{"amount": strconv.FormatFloat(price, 'f', 2, 64), "currencyCode": strings.ToUpper(cur)}}); err != nil {
			return err
		}
		_, err = call(`mutation($id:ID!){orderEditCommit(id:$id,notifyCustomer:false,staffNote:"Added by the customer after the confirmation"){userErrors{message}}}`, M{"id": edit})
		return err
	})
}

// shopifyAddress writes a new address. Shopify replaces the whole address, so the rest of the old one is read first.
func (s *Server) shopifyAddress(ctx context.Context, base, token, ext, address, city string) error {
	return s.shopifyDo(ctx, base, token, ext, func(call shopAsk, gid string) error {
		out, err := call("query($id:ID!){order(id:$id){shippingAddress{firstName lastName company phone city provinceCode zip countryCodeV2}}}", M{"id": gid})
		if err != nil {
			return err
		}
		a := M{"address1": address, "address2": ""}
		if was, ok := dig(out, "order", "shippingAddress").(map[string]any); ok {
			for k, v := range was {
				if t, ok := v.(string); ok && t != "" {
					a[strings.TrimSuffix(k, "V2")] = t // countryCodeV2 is written as countryCode
				}
			}
		}
		if city != "" {
			a["city"] = city
		}
		_, err = call("mutation($input:OrderInput!){orderUpdate(input:$input){userErrors{message}}}", M{"input": M{"id": gid, "shippingAddress": a}})
		return err
	})
}

func dig(v any, path ...string) any {
	for _, p := range path {
		m, _ := v.(map[string]any)
		v = m[p]
	}
	return v
}
