package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	mapkit "maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// Daraz. The seller makes an app at open.daraz.com, enters its key and secret here, and signs in once. The way requests are signed
// and the names of the calls are those of the open platform that Daraz shares with Lazada.
// Daraz takes no orders from outside, and hides the phone number of some buyers.

var darazPlaces = []struct{ Name, URL, Cur, Site string }{
	{"Pakistan", "https://api.daraz.pk", "PKR", "https://www.daraz.pk"}, {"Bangladesh", "https://api.daraz.com.bd", "BDT", "https://www.daraz.com.bd"}, {"Sri Lanka", "https://api.daraz.lk", "LKR", "https://www.daraz.lk"},
	{"Nepal", "https://api.daraz.com.np", "NPR", "https://www.daraz.com.np"}, {"Myanmar", "https://api.shop.com.mm", "MMK", "https://www.shop.com.mm"},
}

type daraz struct{ shopCall }

type darazKeys struct {
	Token   string    `json:"token"`
	Refresh string    `json:"refresh"`
	Last    time.Time `json:"last"` // when signing in again is needed
}

func (c daraz) app() (key, secret string) {
	key, secret, _ = strings.Cut(strings.TrimSpace(c.x.Creds), ":")
	return strings.TrimSpace(key), strings.TrimSpace(secret)
}

func (c daraz) currency() string {
	for _, p := range darazPlaces {
		if strings.EqualFold(p.URL, c.x.Base) {
			return p.Cur
		}
	}
	return ""
}

// darazSign puts the name of the call and all values, sorted by name, into one text and signs it.
func darazSign(secret, path string, p map[string]string) string {
	b := strings.Builder{}
	b.WriteString(path)
	for _, k := range slices.Sorted(mapkit.Keys(p)) {
		b.WriteString(k + p[k])
	}
	return strings.ToUpper(secure.HMACHex(secret, []byte(b.String())))
}

func (c daraz) send(ctx context.Context, method, path, token string, p map[string]string, out any) error {
	key, secret := c.app()
	v := map[string]string{"app_key": key, "sign_method": "sha256", "timestamp": strconv.FormatInt(time.Now().UnixMilli(), 10)}
	mapkit.Copy(v, p)
	if token != "" {
		v["access_token"] = token
	}
	v["sign"] = darazSign(secret, path, v)
	q := url.Values{}
	for k, x := range v {
		q.Set(k, x)
	}
	t, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	u, form, heads := c.x.Base+"/rest"+path, "", []flow.Header(nil)
	if method == "GET" {
		u += "?" + q.Encode()
	} else {
		form, heads = q.Encode(), []flow.Header{{Name: "Content-Type", Value: "application/x-www-form-urlencoded"}}
	}
	code, reply, err := c.s.Out.Do(t, method, u, heads, form)
	if err != nil {
		return &shopErr{"Daraz could not be reached", false}
	}
	var r struct {
		Code    anyID
		Message string
		Data    json.RawMessage
	}
	if json.Unmarshal(reply, &r) != nil {
		return &shopErr{fmt.Sprintf("Daraz answered %d", code), false}
	}
	if r.Code != "0" && r.Code != "" || code/100 != 2 {
		switch r.Code {
		case "IllegalAccessToken", "MissingParameter_access_token":
			return keyErr{&shopErr{"the sign-in at Daraz has ended. Sign in again", false}}
		case "InvalidAppKey", "MissingAppKey", "InvalidParameter_app_key":
			return &shopErr{"Daraz does not know this app key", false}
		case "IncompleteSignature", "InvalidSignature":
			return &shopErr{"Daraz refused the app secret", false}
		case "ApiCallLimit", "SellerCallLimit":
			return &shopErr{"Daraz asks us to wait a moment", false}
		}
		return &shopErr{cutRunes("Daraz: "+first(r.Message, r.Code.String(), strconv.Itoa(code)), 300), code/100 == 4 || code/100 == 2}
	}
	if out == nil {
		return nil
	}
	if strings.HasPrefix(path, "/auth/") {
		return json.Unmarshal(reply, out)
	}
	if err = json.Unmarshal(r.Data, out); err != nil {
		return &shopErr{"Daraz sent an answer that is not valid", false}
	}
	return nil
}

type darazTokens struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	In      int64  `json:"expires_in"`
	RefIn   int64  `json:"refresh_expires_in"`
	Account string
}

func (c daraz) keep(ctx context.Context, q db.Querier, t *darazTokens) (string, error) {
	k := darazKeys{t.Access, t.Refresh, time.Now().Add(time.Duration(t.RefIn) * time.Second)}
	b, _ := json.Marshal(k)
	until := time.Now().Add(time.Duration(max(t.In, 3600)) * time.Second)
	var id int64
	err := q.QueryRow(ctx, "UPDATE "+c.x.Table+" SET tokens_enc=$2,tokens_until=$3,account=CASE WHEN $4<>'' THEN $4 ELSE account END WHERE id=$1 RETURNING id", c.x.ID, c.s.Box.Seal(string(b)), until, t.Account).Scan(&id)
	c.x.Tokens, c.x.Until = string(b), &until
	return t.Access, err
}

// token gives the access token. A day before it ends, it is changed for a new one, by one of us only.
func (c daraz) token(ctx context.Context) (string, error) {
	if c.x.Tokens == "" {
		return "", &shopErr{"nobody has signed in at Daraz yet", false}
	}
	read := func() (k darazKeys) { json.Unmarshal([]byte(c.x.Tokens), &k); return }
	if c.x.Until != nil && time.Until(*c.x.Until) > 24*time.Hour {
		return read().Token, nil
	}
	tx, err := c.s.DB.Sys.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	var enc string
	if err = tx.QueryRow(ctx, "SELECT tokens_enc,tokens_until FROM "+c.x.Table+" WHERE id=$1 FOR UPDATE", c.x.ID).Scan(&enc, &c.x.Until); err != nil {
		return "", err
	}
	if c.x.Tokens, err = c.s.Box.Open(enc); err != nil {
		return "", err
	}
	k := read()
	if c.x.Until != nil && time.Until(*c.x.Until) > 24*time.Hour { // somebody else was faster
		return k.Token, nil
	}
	var t darazTokens
	if err = c.send(ctx, "POST", "/auth/token/refresh", "", map[string]string{"refresh_token": k.Refresh}, &t); err != nil || t.Access == "" {
		if c.x.Until != nil && time.Now().Before(*c.x.Until) {
			return k.Token, nil // it still works for a while
		}
		return "", keyErr{&shopErr{"the sign-in at Daraz has ended. Sign in again", false}}
	}
	if t.Refresh == "" {
		t.Refresh, t.RefIn = k.Refresh, int64(time.Until(k.Last).Seconds())
	}
	v, err := c.keep(ctx, tx, &t)
	if err == nil {
		err = tx.Commit(ctx)
	}
	return v, err
}

func (c daraz) call(ctx context.Context, method, path string, p map[string]string, out any) error {
	t, err := c.token(ctx)
	if err != nil {
		return err
	}
	return c.send(ctx, method, path, t, p, out)
}

type darazProduct struct {
	ID         anyID `json:"item_id"`
	Status     string
	Images     any
	Attributes map[string]any
	Skus       []map[string]any
}

func darazText(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case json.Number:
		return v.String()
	}
	return ""
}

// darazPictures: a list, or a text that holds a list.
func darazPictures(v any) string {
	if t, ok := v.(string); ok {
		var l []string
		if json.Unmarshal([]byte(t), &l) == nil && len(l) > 0 {
			return l[0]
		}
		return ""
	}
	if l, ok := v.([]any); ok && len(l) > 0 {
		return darazText(l[0])
	}
	return ""
}

func (c daraz) make(p *darazProduct) *shopItem {
	i := &shopItem{External: p.ID.String(), Name: noHTML(darazText(p.Attributes["name"])), Description: noHTML(first(darazText(p.Attributes["short_description"]), darazText(p.Attributes["description"]))), Image: darazPictures(p.Images)}
	now := time.Now()
	for _, s := range p.Skus {
		if st := strings.ToLower(darazText(s["Status"])); st != "" && st != "active" {
			continue
		}
		w := variant{ID: first(darazText(s["SkuId"]), darazText(s["SellerSku"])), SKU: darazText(s["SellerSku"]), Price: num(darazText(s["price"]))}
		if v := num(darazText(s["special_price"])); v > 0 && v < w.Price && darazDay(s["special_from_date"], now, true) && darazDay(s["special_to_date"], now, false) {
			if i.Old == nil {
				old := w.Price
				i.Old = &old
			}
			w.Price = v
		}
		n := int(num(first(darazText(s["Available"]), darazText(s["quantity"]))))
		w.Stock, w.Available = &n, n > 0
		names := []string{}
		if sale, ok := s["saleProp"].(map[string]any); ok {
			for _, k := range slices.Sorted(mapkit.Keys(sale)) {
				names = append(names, darazText(sale[k]))
			}
		}
		if len(names) == 0 {
			names = []string{darazText(s["color_family"]), darazText(s["size"])}
		}
		w.Name = first(strings.Join(slices.DeleteFunc(names, func(v string) bool { return v == "" }), " / "), w.SKU)
		if i.URL == "" {
			i.URL = darazText(s["Url"])
		}
		if i.Image == "" {
			i.Image = darazPictures(s["Images"])
		}
		if i.Available = i.Available || w.Available; i.Price == 0 || w.Price < i.Price {
			i.Price = w.Price
		}
		i.Variants = append(i.Variants, w)
	}
	if len(i.Variants) == 1 { // one kind only: nothing to choose
		i.SKU, i.Stock, i.Variants = i.Variants[0].SKU, i.Variants[0].Stock, nil
	} else {
		i.Old = nil
	}
	return i
}

func darazDay(v any, now time.Time, from bool) bool {
	t := darazText(v)
	for _, f := range []string{"2006-01-02 15:04", "2006-01-02 15:04:05", "2006-01-02"} {
		if d, err := time.ParseInLocation(f, t, now.Location()); err == nil {
			if from {
				return !now.Before(d)
			}
			return now.Before(d)
		}
	}
	return true
}

func (c daraz) page(ctx context.Context, cursor string) ([]shopItem, string, error) {
	n := int(atoi(cursor))
	var l struct {
		Total    int `json:"total_products"`
		Products []darazProduct
	}
	if err := c.call(ctx, "GET", "/products/get", map[string]string{"filter": "live", "offset": strconv.Itoa(n), "limit": "50"}, &l); err != nil {
		return nil, "", err
	}
	out := []shopItem{}
	for k := range l.Products {
		out = append(out, *c.make(&l.Products[k]))
	}
	if n += len(l.Products); len(l.Products) == 0 || n >= l.Total {
		return out, "", nil
	}
	return out, strconv.Itoa(n), nil
}

func (c daraz) item(ctx context.Context, ext string) (*shopItem, error) {
	var p darazProduct
	if err := c.call(ctx, "GET", "/product/item/get", map[string]string{"item_id": ext}, &p); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "not found") || strings.Contains(strings.ToLower(err.Error()), "not exist") {
			return nil, nil
		}
		return nil, err
	}
	if st := strings.ToLower(p.Status); st != "" && st != "active" && st != "live" {
		return nil, nil
	}
	return c.make(&p), nil
}

func (c daraz) order(context.Context, *chatOrder) (*placed, error) {
	return nil, &shopErr{"Daraz takes orders only from its own buyers. Send the customer the link of the product", true}
}

func (c daraz) find(context.Context, string, time.Time) (*placed, error) { return nil, nil }

type darazAddress struct {
	First, Last, Phone, Phone2, City, Country string
	L1, L2, L3, L4, L5                        string
}

func (a *darazAddress) UnmarshalJSON(b []byte) error {
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	g := func(k string) string { return strings.TrimSpace(darazText(m[k])) }
	*a = darazAddress{g("first_name"), g("last_name"), g("phone"), g("phone2"), g("city"), g("country"), g("address1"), g("address2"), g("address3"), g("address4"), g("address5")}
	return nil
}

type darazOrder struct {
	ID       anyID `json:"order_id"`
	Number   anyID `json:"order_number"`
	Statuses []string
	Price    any
	Fee      any          `json:"shipping_fee"`
	Method   string       `json:"payment_method"`
	Created  string       `json:"created_at"`
	Updated  string       `json:"updated_at"`
	First    string       `json:"customer_first_name"`
	Last     string       `json:"customer_last_name"`
	Ship     darazAddress `json:"address_shipping"`
	Bill     darazAddress `json:"address_billing"`
}

type darazLine struct {
	ID       anyID `json:"order_item_id"`
	Name     string
	Variant  string `json:"variation"`
	Price    any    `json:"item_price"`
	Currency string
	Status   string
	Tracking string `json:"tracking_code"`
	Paid     any    `json:"paid_price"`
	Fee      any    `json:"shipping_amount"`
}

func darazTime(t string) (time.Time, error) {
	for _, f := range []string{"2006-01-02 15:04:05 -0700", time.RFC3339, "2006-01-02T15:04:05-0700"} {
		if d, err := time.Parse(f, t); err == nil {
			return d, nil
		}
	}
	return time.Time{}, errors.New("not a time")
}

func (c daraz) lines(ctx context.Context, ext string) (l []darazLine, err error) {
	err = c.call(ctx, "GET", "/order/items/get", map[string]string{"order_id": ext}, &l)
	return
}

func (c daraz) status(ctx context.Context, ext string) (*placed, error) {
	l, err := c.lines(ctx, ext)
	if err != nil {
		return nil, err
	}
	p := &placed{ID: ext, Number: ext}
	n := map[string]int{}
	for _, x := range l {
		n[strings.ToLower(x.Status)]++
		p.Tracking = first(p.Tracking, x.Tracking)
	}
	switch {
	case len(l) == 0:
	case n["canceled"]+n["cancelled"]+n["returned"] == len(l):
		p.Status = "cancelled"
	case n["delivered"] > 0:
		p.Status = "done"
	case n["shipped"] > 0:
		p.Status = "sent"
	default:
		p.Status = "accepted"
	}
	return p, nil
}

func (c daraz) cancel(ctx context.Context, ext string) error {
	l, err := c.lines(ctx, ext)
	if err != nil {
		return err
	}
	var why []struct {
		ID   anyID `json:"reason_id"`
		Name string
		Type string
	}
	if err = c.call(ctx, "GET", "/order/failure_reason/get", nil, &why); err != nil {
		return err
	}
	pick := ""
	for _, w := range why {
		if t := strings.ToLower(w.Name); strings.HasPrefix(strings.ToLower(w.Type), "cancel") && (pick == "" || strings.Contains(t, "customer") || strings.Contains(t, "buyer")) {
			pick = w.ID.String()
		}
	}
	if pick == "" {
		return &shopErr{"Daraz gives no reason for which this order may be cancelled", true}
	}
	n := 0
	for _, x := range l {
		if st := strings.ToLower(x.Status); st == "canceled" || st == "cancelled" {
			continue
		}
		if err = c.call(ctx, "POST", "/order/cancel", map[string]string{"order_item_id": x.ID.String(), "reason_id": pick, "reason_detail": "The buyer cancelled by phone"}, nil); err != nil {
			return err
		}
		n++
	}
	return nil
}

func (c daraz) paid(context.Context, string, float64, string) error { return nil }

func (c daraz) hello(ctx context.Context) (string, string, error) {
	var out struct{ Name, Short_code, Email string }
	if err := c.call(ctx, "GET", "/seller/get", nil, &out); err != nil {
		return "", "", err
	}
	return first(out.Name, out.Short_code, c.x.Name), c.currency(), nil
}

func (o *darazOrder) in(l []darazLine, cur string) (x OrderIn, cod bool, hidden bool) {
	a := o.Ship
	phone := ""
	for _, p := range []string{a.Phone, o.Bill.Phone, a.Phone2} {
		if p != "" && !strings.Contains(p, "*") && phone == "" {
			phone = p
		}
	}
	x = OrderIn{ID: o.ID.String(), Number: first(o.Number.String(), o.ID.String()), Amount: num(strings.ReplaceAll(darazText(o.Price), ",", "")) + num(darazText(o.Fee)), Currency: cur, City: first(a.City, a.L4, a.L3), Phone: phone,
		Customer: first(a.First+" "+a.Last, o.First+" "+o.Last), Address: strings.Join(slices.Compact(slices.DeleteFunc([]string{a.L1, a.L2, a.L5, a.L4, a.L3, a.City}, func(v string) bool { return v == "" })), ", ")}
	sum := 0.0 // what the buyer pays after vouchers is told for each piece
	for _, k := range l {
		if t := strings.ToLower(k.Status); t == "canceled" || t == "cancelled" {
			continue
		}
		x.Currency = first(k.Currency, x.Currency)
		if k.Paid != nil {
			sum += num(darazText(k.Paid)) + num(darazText(k.Fee))
		}
		name, price := k.Name, num(darazText(k.Price))
		if k.Variant != "" {
			name += " (" + k.Variant + ")"
		}
		if i := slices.IndexFunc(x.Items, func(y OrderItem) bool { return y.Name == name && y.Price == price }); i >= 0 {
			x.Items[i].Qty++ // Daraz has one line for each piece
		} else {
			x.Items = append(x.Items, OrderItem{name, 1, price})
		}
	}
	if sum > 0 {
		x.Amount = sum
	}
	return x, strings.EqualFold(o.Method, "COD") || strings.Contains(strings.ToLower(o.Method), "cash"), phone == ""
}

// back: Daraz has no place for notes on an order, so only a refused order is told.
func (c daraz) back(ctx context.Context, ext, status string) error {
	if status == "cancelled" {
		return c.cancel(ctx, ext)
	}
	return nil
}

// ── new orders of shops that do not send them ──

func (s *Server) storeOf(ctx context.Context, id int64) (*shop, error) {
	x := &shop{Table: "stores", On: true}
	err := s.DB.Sys.QueryRow(ctx, "SELECT id,company_id,name,platform,rtrim(base_url,'/'),credentials_enc,enabled,tokens_enc,tokens_until FROM stores WHERE id=$1", id).Scan(&x.ID, &x.Company, &x.Name, &x.Platform, &x.Base, &x.Creds, &x.On, &x.Tokens, &x.Until)
	if err == nil {
		x.Creds, err = s.Box.Open(x.Creds)
	}
	if err == nil {
		x.Tokens, err = s.Box.Open(x.Tokens)
	}
	return x, err
}

// storeWhy keeps why no orders come, and tells the people who look after orders once, when it does not pass by itself.
func (s *Server) storeWhy(ctx context.Context, x *shop, err error) {
	why := cutRunes(upper(err.Error())+".", 400)
	t, e := s.DB.Sys.Exec(ctx, "UPDATE stores SET read_error=$2 WHERE id=$1 AND read_error<>$2", x.ID, why)
	if e != nil || t.RowsAffected() == 0 {
		return
	}
	s.changed("stores", x.Company)
	var ke keyErr
	if errors.As(err, &ke) {
		s.later(func(ctx context.Context) {
			s.tellPeople(ctx, x.Company, s.whoCan(ctx, x.Company, "orders.edit", 0), "orders", "No new orders come from "+x.Name+". "+strings.TrimSuffix(why, "."), "Open the shops", "/shops")
		})
	}
}

// storeTick reads new orders of Magento and Daraz.
func (s *Server) storeTick(ctx context.Context) {
	for range 20 {
		var id int64
		if s.DB.Sys.QueryRow(ctx, `UPDATE stores SET read_due_at=now()+make_interval(mins=>read_minutes) WHERE id=(SELECT s.id FROM stores s JOIN companies c ON c.id=s.company_id AND c.status<>'suspended' AND 'robocall'=ANY(c.modules)
			WHERE s.enabled AND s.platform IN ('magento','daraz') AND s.credentials_enc<>'' AND (s.platform<>'daraz' OR s.tokens_enc<>'') AND s.read_due_at<=now() ORDER BY s.read_due_at LIMIT 1 FOR UPDATE OF s SKIP LOCKED) RETURNING id`).Scan(&id) != nil {
			return
		}
		c, stop := context.WithTimeout(ctx, 4*time.Minute)
		if _, err := s.storeRead(c, id); err != nil {
			slog.Warn("shop orders", "store", id, "err", err)
		}
		stop()
	}
}

type pulled struct {
	id, state string
	at        time.Time
	made      time.Time
	in        func() (OrderIn, bool, bool, error)
}

// storeRead takes over what is new since the last time, and stops calls for orders that were cancelled.
func (s *Server) storeRead(ctx context.Context, id int64) (fresh int, err error) {
	x, err := s.storeOf(ctx, id)
	if err != nil {
		return 0, err
	}
	var from, begin time.Time
	var cod bool
	var client int64
	if err = s.DB.Sys.QueryRow(ctx, "SELECT read_from,created_at,only_cod,coalesce(client_id,0) FROM stores WHERE id=$1", id).Scan(&from, &begin, &cod, &client); err != nil {
		return 0, err
	}
	last, hidden, why := from, 0, ""
	// Ten minutes twice: an order may appear a little later than its time says. An order that is known is not taken again.
	err = s.storeOrders(ctx, x, from.Add(-10*time.Minute), func(o pulled) error {
		if o.at.After(last) {
			last = o.at
		}
		if o.state == "cancelled" {
			_, err := s.stopOrder(ctx, x.Company, x.ID, 0, o.id)
			return err
		}
		if o.state != "new" || o.made.Before(begin.Truncate(time.Second)) { // made before the shop was connected; shops say whole seconds
			return nil
		}
		var known bool
		if s.DB.Sys.QueryRow(ctx, "SELECT true FROM orders WHERE company_id=$1 AND store_id=$2 AND external_id=$3", x.Company, x.ID, o.id).Scan(&known); known {
			return nil
		}
		var skip bool
		if s.DB.Sys.QueryRow(ctx, "SELECT true FROM store_skips WHERE store_id=$1 AND external_id=$2", x.ID, o.id).Scan(&skip); skip {
			return nil
		}
		in, isCOD, secret, err := o.in()
		if err != nil {
			return err
		}
		if cod && !isCOD {
			return nil
		}
		var asked bool // an order from a chat that is confirmed by its own call
		if s.DB.Sys.QueryRow(ctx, "SELECT true FROM chat_orders o WHERE o.company_id=$1 AND o.created_at>now()-interval '2 days' AND o.external_id=$2 AND EXISTS (SELECT 1 FROM chat_services v WHERE v.id=o.service_id AND v.call_confirm) LIMIT 1", x.Company, o.id).Scan(&asked); asked {
			return nil
		}
		if !secret {
			var n bool
			if _, n, err = s.intake(ctx, x.Company, x.ID, client, in); n {
				fresh++
			}
		}
		var e *Err
		if secret || errors.As(err, &e) && e.Field == "phone" {
			hidden++
			_, err = s.DB.Sys.Exec(ctx, "INSERT INTO store_skips(company_id,store_id,external_id,number) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING", x.Company, x.ID, o.id, cutRunes(in.Number, 100))
		} else if e != nil {
			slog.Warn("shop order skipped", "store", id, "why", e.Message)
			err = nil
		}
		return err
	})
	if err != nil {
		why = cutRunes(upper(err.Error())+".", 400)
	}
	if err != nil {
		s.storeWhy(ctx, x, err)
	}
	s.DB.Sys.Exec(ctx, "UPDATE stores SET read_from=greatest(read_from,$2),read_at=now(),read_error=$3,no_phone=no_phone+$4,last_event_at=CASE WHEN $5>0 THEN now() ELSE last_event_at END WHERE id=$1", id, last, why, hidden, fresh)
	if fresh > 0 || why != "" || hidden > 0 {
		s.changed("stores", x.Company)
	}
	return
}

func (s *Server) storeOrders(ctx context.Context, x *shop, since time.Time, f func(pulled) error) error {
	c := shopCall{s, x}
	switch x.Platform {
	case "magento":
		m := magento{c}
		for page, more := 1, true; more && page <= 100; page++ {
			l, next, err := m.orders(ctx, "updated_at", since, page)
			if err != nil {
				return err
			}
			more = next
			for i := range l {
				o := &l[i]
				at, _ := time.Parse(time.DateTime, o.Updated)
				made, _ := time.Parse(time.DateTime, o.Created)
				state := "other"
				switch o.State {
				case "new", "processing", "pending_payment", "payment_review":
					state = "new"
				case "canceled", "closed":
					state = "cancelled"
				}
				if err = f(pulled{itoa(o.ID), state, at, made, func() (OrderIn, bool, bool, error) { in, cod := o.in(); return in, cod, in.Phone == "", nil }}); err != nil {
					return err
				}
			}
		}
	case "daraz":
		d := daraz{c}
		for n := 0; n < 5000; {
			var l struct {
				Total  int `json:"countTotal"`
				Orders []darazOrder
			}
			if err := d.call(ctx, "GET", "/orders/get", map[string]string{"update_after": since.UTC().Format("2006-01-02T15:04:05-07:00"), "sort_by": "updated_at", "sort_direction": "ASC", "offset": strconv.Itoa(n), "limit": "100"}, &l); err != nil {
				return err
			}
			for i := range l.Orders {
				o := &l.Orders[i]
				at, _ := darazTime(o.Updated)
				made, _ := darazTime(o.Created)
				state := "other"
				if slices.Contains(o.Statuses, "pending") || slices.Contains(o.Statuses, "topack") {
					state = "new"
				} else if len(o.Statuses) > 0 && !slices.ContainsFunc(o.Statuses, func(v string) bool { return v != "canceled" && v != "cancelled" }) {
					state = "cancelled"
				}
				if err := f(pulled{o.ID.String(), state, at, made, func() (OrderIn, bool, bool, error) {
					lines, err := d.lines(ctx, o.ID.String())
					in, cod, hidden := o.in(lines, d.currency())
					return in, cod, hidden, err
				}}); err != nil {
					return err
				}
			}
			if n += len(l.Orders); len(l.Orders) < 100 {
				return nil
			}
		}
	}
	return nil
}

// ── routes ──

func (s *Server) darazBack() string { return s.Cfg.PublicURL + "/hooks/daraz" }

func (s *Server) moreShopRoutes() {
	table := func(r *http.Request, id *Ident) (string, int64, error) {
		n, err := pathID(r, "id")
		kind := map[string]string{"stores": "stores", "chat-shops": "chat_shops"}[r.PathValue("kind")]
		switch {
		case err != nil || kind == "":
			return "", 0, notFound()
		case kind == "stores" && !id.Can("orders.edit") || kind == "chat_shops" && !(id.Can("meta.edit") || id.Can("outreach.edit")) || kind == "chat_shops" && !id.moduleOn(shopMod):
			return "", 0, forbidden()
		}
		var platform string
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), "SELECT platform FROM "+kind+" WHERE id=$1", n).Scan(&platform)
		})
		if err == nil && platform != "daraz" && r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/sign-in") {
			err = bad("Only Daraz needs a sign-in.")
		}
		return kind, n, err
	}
	load := func(ctx context.Context, kind string, n int64) (*shop, error) {
		if kind == "stores" {
			return s.storeOf(ctx, n)
		}
		return s.shop(ctx, n)
	}
	s.handle("GET /api/daraz", "", func(r *http.Request, id *Ident) (any, error) {
		l := []M{}
		for _, p := range darazPlaces {
			l = append(l, M{"name": p.Name, "url": p.URL, "currency": p.Cur})
		}
		return M{"places": l, "back": s.darazBack()}, nil
	})
	s.handle("POST /api/shop-sign/{kind}/{id}/sign-in", "", func(r *http.Request, id *Ident) (any, error) {
		kind, n, err := table(r, id)
		if err != nil {
			return nil, err
		}
		x, err := load(r.Context(), kind, n)
		if err != nil {
			return nil, err
		}
		key, secret := (daraz{shopCall{s, x}}).app()
		if key == "" || secret == "" {
			return nil, badField("credentials", "Enter the app key and the app secret, with a colon between them.")
		}
		state := "shop-" + secure.Token(24)
		if _, err = s.DB.Sys.Exec(r.Context(), "WITH old AS (DELETE FROM shop_states WHERE at<now()-interval '1 hour') INSERT INTO shop_states(state,company_id,user_id,kind,ref,site) VALUES($1,$2,$3,$4,$5,$6)", state, id.Company, id.User, kind, n, s.siteFor(r, id.Company)); err != nil {
			return nil, err
		}
		return M{"url": x.Base + "/oauth/authorize?" + url.Values{"response_type": {"code"}, "force_auth": {"true"}, "redirect_uri": {s.darazBack()}, "client_id": {key}, "state": {state}}.Encode()}, nil
	})
	s.public("GET /hooks/daraz", func(w http.ResponseWriter, r *http.Request) error {
		q := r.URL.Query()
		site := s.Cfg.PublicURL
		s.DB.Sys.QueryRow(r.Context(), "SELECT site FROM shop_states WHERE state=$1", q.Get("state")).Scan(&site)
		on := url.Values{"state": {q.Get("state")}}
		for _, k := range []string{"code", "error"} {
			if v := q.Get(k); v != "" {
				on.Set(k, v)
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, site+"/signed-in?"+on.Encode(), http.StatusFound)
		return nil
	})
	s.handle("POST /api/shop-sign/finish", "", func(r *http.Request, id *Ident) (any, error) {
		var in struct{ State, Code, Error string }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		var kind string
		var ref int64
		err := s.DB.Sys.QueryRow(r.Context(), "WITH x AS (DELETE FROM shop_states WHERE state=$1 AND company_id=$2 AND user_id=$3 RETURNING *) SELECT kind,ref FROM x WHERE at>now()-interval '1 hour'", in.State, id.Company, id.User).Scan(&kind, &ref)
		if db.NotFound(err) {
			return nil, bad("This sign-in is too old, or somebody else started it. Start again.")
		} else if err != nil {
			return nil, err
		}
		if in.Error != "" || in.Code == "" {
			return nil, bad("Daraz was not connected, because the sign-in was stopped.")
		}
		x, err := load(r.Context(), kind, ref)
		if err != nil {
			return nil, err
		}
		c := daraz{shopCall{s, x}}
		var t darazTokens
		if err = c.send(r.Context(), "POST", "/auth/token/create", "", map[string]string{"code": in.Code}, &t); err == nil && t.Access == "" {
			err = &shopErr{"Daraz answered without a sign-in. Try again", false}
		}
		if err == nil {
			_, err = c.keep(r.Context(), s.DB.Sys, &t)
		}
		if err != nil {
			return nil, &Err{502, "shop", upper(err.Error()) + ".", ""}
		}
		if kind == "stores" {
			s.DB.Sys.Exec(r.Context(), "UPDATE stores SET read_due_at=now(),read_error='' WHERE id=$1", ref)
		} else {
			s.DB.Sys.Exec(r.Context(), "UPDATE chat_shops SET sync_due_at=now(),currency=CASE WHEN currency='' THEN $2 ELSE currency END WHERE id=$1", ref, c.currency())
			select {
			case s.shopWake <- struct{}{}:
			default:
			}
		}
		s.audit(r, id, "signed in", kind, ref, M{"at": "Daraz", "account": t.Account})
		s.changed(kind, id.Company)
		return M{"to": map[string]string{"stores": "/shops", "chat_shops": "/chat-shops"}[kind], "account": t.Account}, nil
	})
	// Asks the shop now, and says in words what came.
	s.handle("POST /api/stores/{id}/read", "orders.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var platform string
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), "SELECT platform FROM stores WHERE id=$1", n).Scan(&platform)
		}); err != nil {
			return nil, err
		}
		if platform != "magento" && platform != "daraz" {
			return nil, bad("This shop sends its orders by itself.")
		}
		x, err := s.storeOf(r.Context(), n)
		if err != nil {
			return nil, err
		}
		name, _, err := s.link(x).hello(r.Context())
		fresh := 0
		if err == nil {
			fresh, err = s.storeRead(r.Context(), n)
		} else {
			s.storeWhy(r.Context(), x, err)
		}
		if err != nil {
			return nil, &Err{502, "shop", upper(err.Error()) + ".", ""}
		}
		t := "Connected to " + first(name, x.Name) + ". "
		if fresh == 0 {
			t += "There is no new order now."
		} else {
			t += count(fresh, "new order") + "."
		}
		return M{"text": t, "orders": fresh}, nil
	})
}
