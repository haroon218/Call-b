package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/haroon218/call-b/internal/flow"
	"github.com/jackc/pgx/v5"
)

// Shops whose products are sold in chats. Prices and stock are read again before they are promised.
// Shopify, WooCommerce, Magento, Daraz, any site that speaks our small shop API (docs/SHOP_API.md), or a list kept in the panel.

func shopResources() {
	define(&Resource{Name: "chat_shops", Module: shopMod, Label: "Shops", One: "shop", Table: "chat_shops", View: "inbox.view|outreach.view", Edit: "meta.edit|outreach.edit", Order: "t.name", Empty: "Connect your shop, and chats know every product with its price and stock.",
		Extra: "t.synced_at,t.account,t.tokens_until,t.sync_state,t.sync_error,(SELECT count(*) FROM shop_items i WHERE i.shop_id=t.id) AS items,(SELECT count(*) FROM shop_items i WHERE i.shop_id=t.id AND NOT i.available) AS out,(SELECT count(*) FROM chat_orders o WHERE o.shop_id=t.id AND o.status<>'cancelled' AND o.created_at>now()-interval '30 days') AS orders_30d",
		Fields: []Field{f("name", "Name", "text").R().L(), f("platform", "Kind of shop", "enum").E("shopify", "woocommerce", "magento", "daraz", "api", "list").R().O().L(), f("base_url", "Address", "text").L(), f("credentials", "Access", "secret"), f("currency", "Currency", "text"),
			f("delivery", "Delivery charges", "json").D(map[string]any{}), f("send_orders", "Create orders in the shop", "bool").D(true).L(), f("sync_minutes", "Read products again every (minutes)", "int").D(60).B(15, 1440), f("enabled", "On", "bool").D(true).L()},
		Before: func(h *hook) error {
			p := h.str("platform")
			if h.New && p != "list" && h.str("base_url") == "" {
				return badField("base_url", "Enter the address of the shop.")
			}
			if h.New && p != "list" && h.str("credentials") == "" {
				return badField("credentials", "The shop needs a key, so that nobody else can read or order.")
			}
			if u, ok := h.Vals["base_url"].(string); ok {
				u = strings.TrimRight(u, "/")
				if u != "" && !strings.Contains(u, "://") {
					u = "https://" + u
				}
				h.Vals["base_url"] = u
				if err := httpURL("base_url", u); err != nil {
					return err
				}
			}
			if c, ok := h.Vals["currency"].(string); ok {
				if h.Vals["currency"] = strings.ToUpper(c); c != "" && !regexp.MustCompile(`^[A-Za-z]{3}$`).MatchString(c) {
					return badField("currency", "Use the three letters, for example PKR.")
				}
			}
			if c, ok := h.Vals["credentials"].(string); ok && c != "" && !h.New {
				h.Tx.Exec(h.R.Context(), "UPDATE chat_shops SET tokens_enc='',tokens_until=NULL,account='',sync_error='' WHERE id=$1 AND platform='daraz'", h.Row)
			}
			if !h.New {
				h.Tx.QueryRow(h.R.Context(), "SELECT platform FROM chat_shops WHERE id=$1", h.Row).Scan(&p)
			}
			if p == "daraz" { // Daraz takes no orders from outside
				h.Vals["send_orders"] = "false"
			}
			if d, ok := h.Vals["delivery"].(string); ok {
				if _, err := readDelivery([]byte(d)); err != nil {
					return badField("delivery", "The delivery charges are not valid.")
				}
			}
			return nil
		},
		Done: func(h *hook) error {
			if h.Vals != nil {
				h.S.DB.Sys.Exec(h.R.Context(), "UPDATE chat_shops SET sync_due_at=now() WHERE id=$1", h.Row)
			}
			return nil
		}})
	define(&Resource{Name: "shop_items", Module: shopMod, Label: "Shop products", One: "product", Table: "shop_items", View: "inbox.view|outreach.view", Edit: "meta.edit|outreach.edit", Search: []string{"name", "sku", "category", "external_id"}, Order: "t.name", Empty: "Products of your shops appear here.",
		Extra: "t.checked_at,(SELECT s.platform FROM chat_shops s WHERE s.id=t.shop_id) AS platform",
		Fields: []Field{f("name", "Name", "text").R().L(), f("shop_id", "Shop", "ref").To("chat_shops").R().O().L(), f("external_id", "Product ID", "text"), f("sku", "SKU", "text"), f("description", "Description", "long"), f("category", "Category", "text").L(), f("url", "Address", "text"), f("image", "Picture address", "text"),
			f("price", "Price", "num").D(0).B(0, 1e11).L(), f("old_price", "Price before", "num").B(0, 1e11), f("currency", "Currency", "text"), f("available", "Can be ordered", "bool").D(true).L(), f("stock", "Stock", "int").L(), f("variants", "Options", "json").D([]any{}), f("hidden", "Never offer in chats", "bool")},
		Before: func(h *hook) error {
			var platform, cur string
			q := "SELECT s.platform,s.currency FROM chat_shops s WHERE s.id=$1::text::bigint"
			arg := h.str("shop_id")
			if !h.New {
				q, arg = "SELECT s.platform,s.currency FROM chat_shops s JOIN shop_items i ON i.shop_id=s.id WHERE i.id=$1::text::bigint", itoa(h.Row)
			}
			if h.Tx.QueryRow(h.R.Context(), q, arg).Scan(&platform, &cur) != nil {
				return badField("shop_id", "Choose a shop.")
			}
			if platform != "list" {
				for k := range h.Vals {
					if k != "hidden" {
						return bad("This product comes from the shop. Change it there.")
					}
				}
				if h.New {
					return badField("shop_id", "Products of this shop are read from the shop.")
				}
			}
			if h.New {
				if h.str("external_id") == "" {
					h.Vals["external_id"] = shortCode()
				}
				if h.str("currency") == "" {
					h.Vals["currency"] = cur
				}
			}
			if v, ok := h.Vals["variants"].(string); ok {
				var l []variant
				if json.Unmarshal([]byte(v), &l) != nil || len(l) > 100 || slices.ContainsFunc(l, func(x variant) bool { return strings.TrimSpace(x.Name) == "" }) {
					return badField("variants", "Give every option a name. At most 100.")
				}
				for i := range l {
					if l[i].ID == "" {
						l[i].ID = shortCode()
					}
				}
				b, _ := json.Marshal(l)
				h.Vals["variants"] = string(b)
			}
			return nil
		},
		Remove: func(h *hook) error {
			var p string
			if h.Tx.QueryRow(h.R.Context(), "SELECT s.platform FROM chat_shops s JOIN shop_items i ON i.shop_id=s.id WHERE i.id=$1", h.Row).Scan(&p); p != "list" {
				return bad("This product comes from the shop. Delete it there, or switch on “Never offer in chats”.")
			}
			return nil
		}})
}

type variant struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	SKU       string  `json:"sku,omitempty"`
	Price     float64 `json:"price"`
	Available bool    `json:"available"`
	Stock     *int    `json:"stock"`
}

type shopItem struct {
	ID, Shop                                                      int64
	External, Name, Description, Category, URL, Image, SKU, Money string
	Price                                                         float64
	Old                                                           *float64
	Available                                                     bool
	Stock                                                         *int
	Variants                                                      []variant
}

type shop struct {
	ID, Company                           int64
	Name, Platform, Base, Creds, Currency string
	Delivery                              shipping
	Send, On                              bool
	Table, Tokens                         string // where a sign-in is kept, and the sign-in
	Until                                 *time.Time
}

// placed is what a shop says about an order.
type placed struct{ ID, Number, URL, Status, Tracking, TrackingURL string }

type chatOrder struct {
	Ref, Name, Phone, Email, Address, City, Note, Payment, Currency string
	Items                                                           []orderLine
	Delivery, Total                                                 float64
	Paid                                                            float64 // before the order reached the shop
}

func (o *chatOrder) allPaid() bool { return o.Paid > 0 && o.Paid >= o.Total-0.005 }

// link is one way to talk to a shop.
type shopLink interface {
	page(ctx context.Context, cursor string) (l []shopItem, next string, err error)
	item(ctx context.Context, ext string) (*shopItem, error) // nil when it is gone
	order(ctx context.Context, o *chatOrder) (*placed, error)
	find(ctx context.Context, ref string, since time.Time) (*placed, error) // nil when the shop does not have it
	status(ctx context.Context, ext string) (*placed, error)
	cancel(ctx context.Context, ext string) error
	paid(ctx context.Context, ext string, amount float64, cur string) error // everything is paid
	hello(ctx context.Context) (name, currency string, err error)
}

// shopErr is an answer of the shop. When it is final, asking again changes nothing.
type shopErr struct {
	msg   string
	final bool
}

func (e *shopErr) Error() string { return e.msg }

// keyErr is a shop that lets nobody in until a person gives a new key or signs in again.
type keyErr struct{ *shopErr }

func (e keyErr) Unwrap() error { return e.shopErr }

func (s *Server) shops(ctx context.Context, where string, args ...any) ([]shop, error) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT s.id,s.company_id,s.name,s.platform,s.base_url,s.credentials_enc,s.currency,s.delivery,s.send_orders,s.enabled,s.tokens_enc,s.tokens_until FROM chat_shops s JOIN companies c ON c.id=s.company_id AND c.status<>'suspended' WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (x shop, err error) {
		var d []byte
		if err = r.Scan(&x.ID, &x.Company, &x.Name, &x.Platform, &x.Base, &x.Creds, &x.Currency, &d, &x.Send, &x.On, &x.Tokens, &x.Until); err == nil {
			x.Table = "chat_shops"
			x.Delivery, _ = readDelivery(d)
			if x.Creds, err = s.Box.Open(x.Creds); err == nil {
				x.Tokens, err = s.Box.Open(x.Tokens)
			}
		}
		return
	})
}

func (s *Server) shop(ctx context.Context, id int64) (*shop, error) {
	l, err := s.shops(ctx, "s.id=$1", id)
	if err == nil && len(l) == 0 {
		err = pgx.ErrNoRows
	}
	if err != nil {
		return nil, err
	}
	return &l[0], nil
}

func (s *Server) link(x *shop) shopLink {
	c := shopCall{s, x}
	switch x.Platform {
	case "shopify":
		return shopify{c}
	case "woocommerce":
		return woo{c}
	case "magento":
		return magento{c}
	case "daraz":
		return daraz{c}
	case "api":
		return shopAPI{c}
	}
	return nil
}

// ── delivery ──

type shipping struct {
	Price     float64 `json:"price"`
	Free      float64 `json:"free_from"` // 0: never free
	Days      string  `json:"days"`
	Elsewhere bool    `json:"elsewhere"` // deliver to places that are not in the list
	Areas     []struct {
		Names []string `json:"names"`
		Price float64  `json:"price"`
		Days  string   `json:"days"`
	} `json:"areas"`
}

func readDelivery(b []byte) (d shipping, err error) {
	d.Elsewhere = true
	if err = json.Unmarshal(b, &d); err == nil && (d.Price < 0 || d.Free < 0 || len(d.Areas) > 300) {
		err = errors.New("not valid")
	}
	return
}

// cost says what delivery to a city costs. ok is false when the shop does not deliver there.
func (d shipping) cost(city string, amount float64) (price float64, days string, ok bool) {
	price, days, ok = d.Price, d.Days, d.Elsewhere || len(d.Areas) == 0
	c := plainText(city)
	for _, a := range d.Areas {
		if c != "" && slices.ContainsFunc(a.Names, func(n string) bool { return plainText(n) == c }) {
			price, days, ok = a.Price, cmp.Or(a.Days, d.Days), true
		}
	}
	if d.Free > 0 && amount >= d.Free {
		price = 0
	}
	return
}

func (d shipping) words(cur string) string {
	m := func(p float64) string {
		if p == 0 {
			return "free"
		}
		return cash(p, cur)
	}
	l := []string{}
	for _, a := range d.Areas {
		t := strings.Join(a.Names, ", ") + ": " + m(a.Price)
		if a.Days != "" {
			t += ", " + a.Days
		}
		l = append(l, t)
	}
	if d.Elsewhere || len(d.Areas) == 0 {
		t := map[bool]string{true: "everywhere else: ", false: ""}[len(d.Areas) > 0] + m(d.Price)
		if d.Days != "" {
			t += ", " + d.Days
		}
		l = append(l, t)
	} else {
		l = append(l, "no delivery to other places")
	}
	if d.Free > 0 {
		l = append(l, "free from "+cash(d.Free, cur))
	}
	return strings.Join(l, "; ")
}

// cash writes 12500 as "PKR 12,500".
func cash(v float64, cur string) string {
	t := strconv.FormatFloat(v, 'f', 2, 64)
	whole, part, _ := strings.Cut(t, ".")
	neg := strings.HasPrefix(whole, "-")
	whole = strings.TrimPrefix(whole, "-")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	if part != "00" {
		whole += "." + part
	}
	if neg {
		whole = "-" + whole
	}
	return strings.TrimSpace(cur + " " + whole)
}

// ── reading products ──

func (s *Server) shopTick(ctx context.Context) {
	for range 3 {
		var id int64
		if s.DB.Sys.QueryRow(ctx, "UPDATE chat_shops SET sync_state='reading',sync_due_at=now()+interval '30 minutes' WHERE id=(SELECT s.id FROM chat_shops s JOIN companies c ON c.id=s.company_id AND c.status<>'suspended' AND c.modules && '{meta,outreach,calls}' WHERE s.enabled AND s.platform<>'list' AND (s.platform<>'daraz' OR s.tokens_enc<>'') AND s.sync_due_at<=now() ORDER BY s.sync_due_at LIMIT 1 FOR UPDATE OF s SKIP LOCKED) RETURNING id").Scan(&id) != nil {
			return
		}
		c, stop := context.WithTimeout(ctx, 20*time.Minute)
		if err := s.shopSync(c, id); err != nil {
			slog.Warn("shop products", "shop", id, "err", err)
		}
		stop()
	}
}

func (s *Server) shopSync(ctx context.Context, id int64) error {
	x, err := s.shop(ctx, id)
	if err != nil {
		return err
	}
	l := s.link(x)
	if l == nil {
		return nil
	}
	var start time.Time
	n := 0
	if err = s.DB.Sys.QueryRow(ctx, "SELECT now()").Scan(&start); err == nil {
		if x.Currency == "" {
			if _, cur, e := l.hello(ctx); e == nil && cur != "" {
				x.Currency = cur
				s.DB.Sys.Exec(ctx, "UPDATE chat_shops SET currency=$2 WHERE id=$1", id, cur)
			}
		}
		for cursor, page := "", 0; page < 2000; page++ {
			var items []shopItem
			var next string
			if items, next, err = l.page(ctx, cursor); err != nil {
				break
			}
			for i := range items {
				if err = s.keepItem(ctx, x, &items[i]); err != nil {
					break
				}
				n++
			}
			if err != nil || next == "" || next == cursor {
				break
			}
			cursor = next
		}
	}
	if err != nil {
		s.DB.Sys.Exec(ctx, "UPDATE chat_shops SET sync_state='failed',sync_error=$2,sync_due_at=CASE WHEN sync_due_at<=now() THEN sync_due_at ELSE now()+interval '15 minutes' END WHERE id=$1", id, cutRunes(upper(err.Error())+".", 400))
		s.changed("chat_shops", x.Company)
		return err
	}
	s.DB.Sys.Exec(ctx, "DELETE FROM shop_items WHERE shop_id=$1 AND synced_at<$2", id, start) // no longer in the shop
	s.DB.Sys.Exec(ctx, "UPDATE chat_shops SET sync_state='ready',sync_error='',synced_at=now(),sync_due_at=CASE WHEN sync_due_at<=now() THEN sync_due_at ELSE now()+make_interval(mins=>sync_minutes) END WHERE id=$1", id)
	s.changed("chat_shops", x.Company)
	s.changed("shop_items", x.Company)
	return nil
}

func (s *Server) keepItem(ctx context.Context, x *shop, i *shopItem) error {
	if i.External == "" || i.Name == "" {
		return nil
	}
	if i.Variants == nil {
		i.Variants = []variant{}
	}
	v, _ := json.Marshal(i.Variants)
	i.Shop, i.Money = x.ID, cmp.Or(i.Money, x.Currency)
	return s.DB.Sys.QueryRow(ctx, `INSERT INTO shop_items(company_id,shop_id,external_id,name,description,category,url,image,sku,price,old_price,currency,available,stock,variants) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		ON CONFLICT (shop_id,external_id) DO UPDATE SET name=excluded.name,description=excluded.description,category=excluded.category,url=excluded.url,image=excluded.image,sku=excluded.sku,price=excluded.price,old_price=excluded.old_price,currency=excluded.currency,available=excluded.available,stock=excluded.stock,variants=excluded.variants,synced_at=clock_timestamp(),checked_at=clock_timestamp() RETURNING id`,
		x.Company, x.ID, cutRunes(i.External, 200), cutRunes(i.Name, 400), cutRunes(i.Description, 3000), cutRunes(i.Category, 200), i.URL, i.Image, cutRunes(i.SKU, 200), i.Price, i.Old, i.Money, i.Available, i.Stock, v).Scan(&i.ID)
}

const itemCols = "SELECT i.id,i.shop_id,i.external_id,i.name,i.description,i.category,i.url,i.image,i.sku,i.currency,i.price::float8,i.old_price::float8,i.available,i.stock,i.variants FROM shop_items i "

func (s *Server) items(ctx context.Context, sql string, args ...any) ([]shopItem, error) {
	rows, err := s.DB.Sys.Query(ctx, itemCols+sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (i shopItem, err error) {
		var v []byte
		if err = r.Scan(&i.ID, &i.Shop, &i.External, &i.Name, &i.Description, &i.Category, &i.URL, &i.Image, &i.SKU, &i.Money, &i.Price, &i.Old, &i.Available, &i.Stock, &v); err == nil {
			err = json.Unmarshal(v, &i.Variants)
		}
		return
	})
}

// fresh reads a product again from its shop when what we know is older than a minute.
// If the shop does not answer, live is false and nothing may be promised.
func (s *Server) fresh(ctx context.Context, i *shopItem) (live bool) {
	var old bool
	if s.DB.Sys.QueryRow(ctx, "SELECT checked_at<now()-interval '1 minute' FROM shop_items WHERE id=$1", i.ID).Scan(&old) != nil {
		i.Available = false
		return true
	}
	if !old {
		return true
	}
	x, err := s.shop(ctx, i.Shop)
	if err != nil {
		return false
	}
	l := s.link(x)
	if l == nil {
		return true
	}
	c, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	n, err := l.item(c, i.External)
	if err != nil {
		slog.Warn("live product", "shop", x.ID, "err", err)
		return false
	}
	if n == nil { // gone from the shop
		s.DB.Sys.Exec(ctx, "UPDATE shop_items SET available=false,checked_at=now() WHERE id=$1", i.ID)
		i.Available = false
		return true
	}
	if n.External = i.External; s.keepItem(ctx, x, n) == nil {
		*i = *n
	}
	return true
}

// freshen looks at several products at the same time.
func (s *Server) freshen(ctx context.Context, l []shopItem) (live bool) {
	var wg sync.WaitGroup
	ok := make([]bool, len(l))
	for k := range l {
		wg.Go(func() { defer safe.Catch(); ok[k] = s.fresh(ctx, &l[k]) })
	}
	wg.Wait()
	return !slices.Contains(ok, false)
}

var wordOnly = regexp.MustCompile(`[\p{L}\p{N}]+`)

// searchItems finds products by words. More words that fit come first.
func (s *Server) searchItems(ctx context.Context, company int64, shops []int64, q string, n int) ([]shopItem, error) {
	w := []string{}
	for _, x := range wordOnly.FindAllString(strings.ToLower(q), 20) {
		if r := []rune(x); len(r) > 3 && r[len(r)-1] == 's' {
			x = string(r[:len(r)-1]) // sofas finds sofa
		}
		if len([]rune(x)) > 1 {
			w = append(w, x+":*")
		}
	}
	const from = "JOIN chat_shops s ON s.id=i.shop_id AND s.enabled WHERE i.company_id=$1 AND NOT i.hidden AND ($2::bigint[]='{}' OR i.shop_id=ANY($2))"
	if len(w) == 0 {
		return s.items(ctx, from+" ORDER BY i.available DESC,i.name LIMIT $3", company, shops, n)
	}
	return s.items(ctx, from+" AND i.words @@ to_tsquery('simple',$3) ORDER BY (SELECT count(*) FROM unnest($4::text[]) t WHERE i.words @@ to_tsquery('simple',t)) DESC,i.available DESC,ts_rank(i.words,to_tsquery('simple',$3)) DESC,i.name LIMIT $5", company, shops, strings.Join(w, "|"), w, n)
}

// tell describes a product for the AI.
func (i *shopItem) tell(long bool) string {
	b := &strings.Builder{}
	fmt.Fprintf(b, "%s [id %d]", i.Name, i.ID)
	if i.Category != "" {
		fmt.Fprintf(b, " (%s)", i.Category)
	}
	state := func(ok bool, n *int) string {
		switch {
		case !ok || n != nil && *n <= 0:
			return "not in stock"
		case n != nil && *n <= 5:
			return fmt.Sprintf("only %d left", *n)
		}
		return "in stock"
	}
	if len(i.Variants) == 0 {
		fmt.Fprintf(b, ": %s", cash(i.Price, i.Money))
		if i.Old != nil && *i.Old > i.Price {
			fmt.Fprintf(b, " (before %s)", cash(*i.Old, i.Money))
		}
		b.WriteString(", " + state(i.Available, i.Stock))
	} else {
		b.WriteString(". Options:")
		for k, v := range i.Variants {
			if k == 40 {
				fmt.Fprintf(b, " and %d more", len(i.Variants)-k)
				break
			}
			fmt.Fprintf(b, " %s [option %s] %s, %s;", v.Name, v.ID, cash(v.Price, i.Money), state(i.Available && v.Available, v.Stock))
		}
	}
	if long && i.Description != "" {
		b.WriteString("\n" + cutRunes(i.Description, 700))
	}
	if i.URL != "" {
		b.WriteString("\n" + i.URL)
	}
	return b.String()
}

// ── routes ──

func (s *Server) ownShop(r *http.Request, id *Ident) (*shop, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	if !id.moduleOn(shopMod) {
		return nil, forbidden()
	}
	x, err := s.shop(r.Context(), n)
	if err == nil && x.Company != id.Company {
		err = notFound()
	}
	return x, err
}

func (s *Server) shopRoutes() {
	s.handle("POST /api/chat-shops/{id}/check", "meta.edit|outreach.edit", func(r *http.Request, id *Ident) (any, error) {
		x, err := s.ownShop(r, id)
		if err != nil {
			return nil, err
		}
		l := s.link(x)
		if l == nil {
			return M{"text": "This list needs no connection."}, nil
		}
		name, cur, err := l.hello(r.Context())
		if err != nil {
			return nil, &Err{502, "shop", upper(err.Error()) + ".", ""}
		}
		if cur != "" && x.Currency == "" {
			s.DB.Sys.Exec(r.Context(), "UPDATE chat_shops SET currency=$2 WHERE id=$1", x.ID, cur)
		}
		return M{"text": "Connected to " + first(name, x.Name) + "."}, nil
	})
	s.handle("POST /api/chat-shops/{id}/sync", "meta.edit|outreach.edit", func(r *http.Request, id *Ident) (any, error) {
		x, err := s.ownShop(r, id)
		if err != nil {
			return nil, err
		}
		if x.Platform == "list" || !x.On {
			return nil, bad("There is nothing to read.")
		}
		_, err = s.DB.Sys.Exec(r.Context(), "UPDATE chat_shops SET sync_due_at=now(),sync_state='reading' WHERE id=$1", x.ID)
		select {
		case s.shopWake <- struct{}{}:
		default:
		}
		return nil, err
	})
	s.handle("GET /api/shop-items/find", "inbox.view", func(r *http.Request, id *Ident) (any, error) {
		if !id.moduleOn(sellMod) {
			return nil, forbidden()
		}
		shops := []int64{} // all
		if n, _ := strconv.ParseInt(r.URL.Query().Get("service"), 10, 64); n > 0 {
			svc, err := s.service(r.Context(), id.Company, n)
			if err != nil {
				return nil, err
			}
			if shops = svc.Shops; len(shops) == 0 {
				return []M{}, nil // it sells from no shop
			}
		}
		l, err := s.searchItems(r.Context(), id.Company, shops, r.URL.Query().Get("q"), 12)
		if err != nil {
			return nil, err
		}
		out := []M{}
		for _, i := range l {
			out = append(out, M{"id": i.ID, "name": i.Name, "price": i.Price, "currency": i.Money, "image": i.Image, "available": i.Available, "stock": i.Stock, "variants": i.Variants, "shop_id": i.Shop})
		}
		return out, nil
	})
	// Products of a list, sent by another system.
	s.v1("PUT /v1/shops/{id}/products/{ref}", "messages", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		x, err := s.shop(r.Context(), n)
		if err != nil || x.Company != k.Company || !slices.Contains(k.modules, "meta") {
			return nil, notFound()
		}
		if x.Platform != "list" {
			return nil, bad("Products of this shop are read from the shop.")
		}
		var in apiProduct
		if err = body(r, &in); err != nil {
			return nil, err
		}
		in.ID = anyID(r.PathValue("ref"))
		i := in.item(x)
		if i.Name == "" {
			return nil, badField("name", "Name is required.")
		}
		err = s.keepItem(r.Context(), x, &i)
		s.changed("shop_items", x.Company)
		return M{"id": i.ID}, err
	})
}

// ── talking to shops ──

type shopCall struct {
	s *Server
	x *shop
}

func (c shopCall) do(ctx context.Context, method, u string, heads []flow.Header, in, out any) (int, error) {
	b := ""
	if in != nil {
		j, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		b = string(j)
	}
	t, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	code, reply, err := c.s.Out.Do(t, method, u, heads, b)
	if err != nil {
		return 0, &shopErr{"the shop could not be reached", false}
	}
	if code/100 != 2 {
		var e struct {
			Message string `json:"message"`
			Error   any    `json:"error"`
			Values  any    `json:"parameters"` // Magento sends the text and what belongs into it apart
		}
		json.Unmarshal(reply, &e)
		msg := e.Message
		switch v := e.Values.(type) {
		case []any:
			for i, x := range v {
				msg = strings.ReplaceAll(msg, "%"+strconv.Itoa(i+1), fmt.Sprint(x))
			}
		case map[string]any:
			for k, x := range v {
				msg = strings.ReplaceAll(msg, "%"+k, fmt.Sprint(x))
			}
		}
		if t, ok := e.Error.(string); ok && msg == "" {
			msg = t
		}
		switch code {
		case 401, 403:
			msg = "the shop refused the key" + map[bool]string{true: ": " + msg}[msg != ""]
		case 404:
			msg = first(msg, "the shop has nothing at this address")
		default:
			msg = fmt.Sprintf("the shop answered %d%s", code, map[bool]string{true: ": " + msg}[msg != ""])
		}
		if code == 401 || code == 403 {
			return code, keyErr{&shopErr{cutRunes(msg, 300), false}}
		}
		return code, &shopErr{cutRunes(msg, 300), code/100 == 4 && code != 408 && code != 429}
	}
	if out != nil {
		d := json.NewDecoder(bytes.NewReader(reply))
		if err = d.Decode(out); err != nil {
			return code, &shopErr{"the shop sent an answer that is not valid", false}
		}
	}
	return code, nil
}

var tags = regexp.MustCompile(`(?s)<(script|style).*?</(script|style)>|<[^>]+>`)

func noHTML(t string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tags.ReplaceAllString(t, " "))), " ")
}

// ── Shopify ──

type shopify struct{ shopCall }

type shopToken struct {
	token string
	until time.Time
}

// shopifyToken takes a token as it is. "client ID:client secret" of an app from the Dev Dashboard is changed for a token that lives a day.
func (s *Server) shopifyToken(ctx context.Context, base, cred string) (string, error) {
	id, secret, two := strings.Cut(strings.TrimSpace(cred), ":")
	if !two {
		return id, nil
	}
	key := base + "|" + cred
	if v, ok := s.tokens.Load(key); ok && time.Now().Before(v.(shopToken).until) {
		return v.(shopToken).token, nil
	}
	f := url.Values{"grant_type": {"client_credentials"}, "client_id": {strings.TrimSpace(id)}, "client_secret": {strings.TrimSpace(secret)}}
	code, reply, err := s.Out.Do(ctx, "POST", strings.TrimRight(base, "/")+"/admin/oauth/access_token", []flow.Header{{Name: "Content-Type", Value: "application/x-www-form-urlencoded"}, {Name: "Accept", Value: "application/json"}}, f.Encode())
	if err != nil {
		return "", &shopErr{"the shop could not be reached", false}
	}
	var out struct {
		Token   string `json:"access_token"`
		Expires int    `json:"expires_in"`
	}
	json.Unmarshal(reply, &out)
	if code != 200 || out.Token == "" {
		return "", &shopErr{"Shopify refused the client ID and secret. The app must be installed in this shop and belong to the same organisation", false}
	}
	s.tokens.Store(key, shopToken{out.Token, time.Now().Add(time.Duration(max(out.Expires-600, 60)) * time.Second)})
	return out.Token, nil
}

func (c shopify) gql(ctx context.Context, q string, vars M, out any) error {
	tok, err := c.s.shopifyToken(ctx, c.x.Base, c.x.Creds)
	if err != nil {
		return err
	}
	var r struct {
		Errors json.RawMessage `json:"errors"`
		Data   json.RawMessage `json:"data"`
	}
	for try := 0; ; try++ {
		if _, err = c.do(ctx, "POST", c.x.Base+"/admin/api/"+shopifyVersion+"/graphql.json", []flow.Header{{Name: "X-Shopify-Access-Token", Value: tok}}, M{"query": q, "variables": vars}, &r); err != nil {
			return err
		}
		if len(r.Errors) == 0 || string(r.Errors) == "null" {
			break
		}
		if strings.Contains(string(r.Errors), "THROTTLED") && try < 4 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(try+1) * 2 * time.Second):
			}
			r.Errors = nil
			continue
		}
		var l []struct{ Message string }
		json.Unmarshal(r.Errors, &l)
		msg := "Shopify refused this"
		if len(l) > 0 {
			msg = "Shopify: " + l[0].Message
		}
		unsure := regexp.MustCompile("THROTTLED|INTERNAL_SERVER_ERROR|TIMEOUT").Match(r.Errors) // the order may be there
		return &shopErr{cutRunes(msg, 300), !unsure}
	}
	if err = json.Unmarshal(r.Data, out); err != nil {
		return &shopErr{"Shopify sent an answer that is not valid", false}
	}
	return nil
}

func gid(kind, id string) string { return "gid://shopify/" + kind + "/" + id }
func bare(gid string) string     { return gid[strings.LastIndex(gid, "/")+1:] }

type shopifyVariant struct {
	ID, Title, SKU, Price, CompareAtPrice string
	AvailableForSale                      bool
	InventoryQuantity                     *int
	InventoryPolicy                       string
	InventoryItem                         struct{ Tracked bool }
	Product                               shopifyProduct
}
type shopifyProduct struct {
	ID, Title, Description, ProductType, OnlineStoreURL, Status string
	FeaturedMedia                                               *struct {
		Preview struct{ Image *struct{ URL string } }
	}
}

const shopifyVariantCols = "id title sku price compareAtPrice availableForSale inventoryQuantity inventoryPolicy inventoryItem{tracked}"
const shopifyProductCols = "id title description(truncateAt:1500) productType onlineStoreUrl status featuredMedia{preview{image{url}}}"

func (p shopifyProduct) item(l []shopifyVariant) shopItem {
	i := shopItem{External: bare(p.ID), Name: p.Title, Description: p.Description, Category: p.ProductType, URL: p.OnlineStoreURL}
	if p.FeaturedMedia != nil && p.FeaturedMedia.Preview.Image != nil {
		i.Image = p.FeaturedMedia.Preview.Image.URL
	}
	for n, v := range l {
		w := variant{ID: bare(v.ID), Name: v.Title, SKU: v.SKU, Price: num(v.Price), Available: v.AvailableForSale && p.Status == "ACTIVE"}
		if v.InventoryItem.Tracked && v.InventoryPolicy != "CONTINUE" { // otherwise it can be sold without stock
			w.Stock = v.InventoryQuantity
		}
		if n == 0 || w.Price < i.Price {
			i.Price, i.Old = w.Price, nil
			if o := num(v.CompareAtPrice); o > w.Price {
				i.Old = &o
			}
		}
		i.Available = i.Available || w.Available
		i.Variants = append(i.Variants, w)
	}
	if len(i.Variants) == 1 && i.Variants[0].Name == "Default Title" {
		i.SKU, i.Stock = i.Variants[0].SKU, i.Variants[0].Stock
		i.Variants[0].Name = p.Title
	}
	return i
}

func (c shopify) page(ctx context.Context, cursor string) ([]shopItem, string, error) {
	var out struct {
		Products struct {
			Nodes []struct {
				shopifyProduct
				Variants struct {
					Nodes    []shopifyVariant
					PageInfo struct{ HasNextPage bool }
				}
			}
			PageInfo struct {
				HasNextPage bool
				EndCursor   string
			}
		}
	}
	v := M{"after": nil}
	if cursor != "" {
		v["after"] = cursor
	}
	if err := c.gql(ctx, "query($after:String){products(first:15,after:$after,query:\"status:active\"){nodes{"+shopifyProductCols+" variants(first:50){nodes{"+shopifyVariantCols+"} pageInfo{hasNextPage}}} pageInfo{hasNextPage endCursor}}}", v, &out); err != nil {
		return nil, "", err
	}
	l := []shopItem{}
	for _, p := range out.Products.Nodes {
		if p.Variants.PageInfo.HasNextPage { // more options than fit
			i, err := c.item(ctx, bare(p.ID))
			if err != nil {
				return nil, "", err
			}
			if i != nil {
				l = append(l, *i)
			}
			continue
		}
		l = append(l, p.item(p.Variants.Nodes))
	}
	next := ""
	if out.Products.PageInfo.HasNextPage {
		next = out.Products.PageInfo.EndCursor
	}
	return l, next, nil
}

func (c shopify) item(ctx context.Context, ext string) (*shopItem, error) {
	var out struct {
		Product *struct {
			shopifyProduct
			Variants struct{ Nodes []shopifyVariant }
		}
	}
	if err := c.gql(ctx, "query($id:ID!){product(id:$id){"+shopifyProductCols+" variants(first:250){nodes{"+shopifyVariantCols+"}}}}", M{"id": gid("Product", ext)}, &out); err != nil || out.Product == nil {
		return nil, err
	}
	i := out.Product.item(out.Product.Variants.Nodes)
	return &i, nil
}

type shopifyOrderNode struct {
	ID, Name, StatusPageURL  string
	CancelledAt              *string
	DisplayFulfillmentStatus string
	Fulfillments             []struct {
		DisplayStatus string
		TrackingInfo  []struct{ Number, URL string }
	}
}

const shopifyOrderCols = "id name cancelledAt displayFulfillmentStatus fulfillments(first:5){displayStatus trackingInfo(first:1){number url}}"

func (o *shopifyOrderNode) placed() *placed {
	p := &placed{ID: bare(o.ID), Number: strings.TrimPrefix(o.Name, "#"), URL: o.StatusPageURL}
	done := len(o.Fulfillments) > 0
	for _, f := range o.Fulfillments {
		done = done && f.DisplayStatus == "DELIVERED"
		if len(f.TrackingInfo) > 0 {
			p.Tracking, p.TrackingURL = f.TrackingInfo[0].Number, f.TrackingInfo[0].URL
		}
	}
	switch {
	case o.CancelledAt != nil:
		p.Status = "cancelled"
	case o.DisplayFulfillmentStatus == "FULFILLED" && done:
		p.Status = "done"
	case o.DisplayFulfillmentStatus == "FULFILLED":
		p.Status = "sent"
	}
	return p
}

func (c shopify) order(ctx context.Context, o *chatOrder) (*placed, error) {
	money := func(v float64) M {
		return M{"shopMoney": M{"amount": strconv.FormatFloat(v, 'f', 2, 64), "currencyCode": o.Currency}}
	}
	lines := []M{}
	for _, l := range o.Items {
		m := M{"quantity": l.Qty, "priceSet": money(l.Price)}
		if l.Variant != "" {
			m["variantId"] = gid("ProductVariant", l.Variant)
		} else {
			m["title"] = l.Name
		}
		lines = append(lines, m)
	}
	first_, last, _ := strings.Cut(o.Name, " ")
	addr := M{"firstName": first_, "lastName": first(last, "-"), "address1": first(o.Address, "-"), "city": o.City, "phone": plus(o.Phone)}
	in := M{"lineItems": lines, "currency": o.Currency, "financialStatus": "PENDING", "note": strings.TrimSpace(o.Note + "\nOrdered in chat, " + o.Ref), "tags": []string{"chat", o.Ref}, "sourceIdentifier": o.Ref, "shippingAddress": addr, "billingAddress": addr,
		"customAttributes": []M{{"key": "chat_reference", "value": o.Ref}, {"key": "payment", "value": first(o.Payment, "Cash on delivery")}},
		"shippingLines":    []M{{"title": "Delivery", "priceSet": money(o.Delivery)}}}
	if o.Paid > 0 {
		in["financialStatus"] = map[bool]string{true: "PAID", false: "PARTIALLY_PAID"}[o.allPaid()]
		in["transactions"] = []M{{"kind": "SALE", "status": "SUCCESS", "gateway": "Payment link", "amountSet": money(o.Paid)}}
	}
	if o.Email != "" {
		in["email"] = o.Email
	}
	if o.Phone != "" {
		in["phone"] = plus(o.Phone)
	}
	var out struct {
		OrderCreate struct {
			Order      *shopifyOrderNode
			UserErrors []struct {
				Field   []string
				Message string
			}
		}
	}
	err := c.gql(ctx, "mutation($order:OrderCreateOrderInput!,$options:OrderCreateOptionsInput){orderCreate(order:$order,options:$options){order{id name} userErrors{field message}}}", M{"order": in, "options": M{"inventoryBehaviour": "DECREMENT_OBEYING_POLICY", "sendReceipt": false}}, &out)
	if err != nil {
		return nil, err
	}
	if e := out.OrderCreate.UserErrors; len(e) > 0 {
		return nil, &shopErr{"Shopify: " + e[0].Message, true}
	}
	if out.OrderCreate.Order == nil {
		return nil, &shopErr{"Shopify did not say if the order was made", false}
	}
	p := out.OrderCreate.Order.placed()
	// Customer data of Shopify: an app without the approval gets an error for this field, so it is asked for on its own.
	var page struct{ Order *shopifyOrderNode }
	if c.gql(ctx, "query($id:ID!){order(id:$id){statusPageUrl}}", M{"id": out.OrderCreate.Order.ID}, &page) == nil && page.Order != nil {
		p.URL = page.Order.StatusPageURL
	}
	return p, nil
}

func (c shopify) find(ctx context.Context, ref string, _ time.Time) (*placed, error) {
	var out struct {
		Orders struct{ Nodes []shopifyOrderNode }
	}
	if err := c.gql(ctx, "query($q:String){orders(first:1,query:$q){nodes{"+shopifyOrderCols+"}}}", M{"q": "tag:'" + ref + "'"}, &out); err != nil || len(out.Orders.Nodes) == 0 {
		return nil, err
	}
	return out.Orders.Nodes[0].placed(), nil
}

func (c shopify) status(ctx context.Context, ext string) (*placed, error) {
	var out struct{ Order *shopifyOrderNode }
	if err := c.gql(ctx, "query($id:ID!){order(id:$id){"+shopifyOrderCols+"}}", M{"id": gid("Order", ext)}, &out); err != nil {
		return nil, err
	}
	if out.Order == nil {
		return &placed{ID: ext, Status: "cancelled"}, nil // deleted in the shop
	}
	return out.Order.placed(), nil
}

func (c shopify) cancel(ctx context.Context, ext string) error {
	var out struct {
		OrderCancel struct {
			Errors []struct{ Message string } `json:"orderCancelUserErrors"`
		}
	}
	err := c.gql(ctx, `mutation($id:ID!){orderCancel(orderId:$id,reason:CUSTOMER,restock:true,notifyCustomer:false,staffNote:"Cancelled in chat"){orderCancelUserErrors{message}}}`, M{"id": gid("Order", ext)}, &out)
	if err == nil && len(out.OrderCancel.Errors) > 0 {
		err = &shopErr{"Shopify: " + out.OrderCancel.Errors[0].Message, true}
	}
	return err
}

func (c shopify) paid(ctx context.Context, ext string, _ float64, _ string) error {
	var out struct {
		OrderMarkAsPaid struct{ UserErrors []struct{ Message string } }
	}
	if err := c.gql(ctx, "mutation($input:OrderMarkAsPaidInput!){orderMarkAsPaid(input:$input){userErrors{message}}}", M{"input": M{"id": gid("Order", ext)}}, &out); err != nil {
		return err
	}
	if e := out.OrderMarkAsPaid.UserErrors; len(e) > 0 {
		return &shopErr{"Shopify: " + e[0].Message, true}
	}
	return nil
}

func (c shopify) hello(ctx context.Context) (string, string, error) {
	var out struct {
		Shop struct{ Name, CurrencyCode string }
	}
	if err := c.gql(ctx, "{shop{name currencyCode}}", M{}, &out); err != nil {
		return "", "", err
	}
	// The key must be allowed to read products and to make orders.
	var may struct {
		App struct{ AccessScopes []struct{ Handle string } } `json:"currentAppInstallation"`
	}
	if err := c.gql(ctx, "{currentAppInstallation{accessScopes{handle}}}", M{}, &may); err != nil {
		return "", "", err
	}
	for _, need := range []string{"products", "orders"} {
		if !slices.ContainsFunc(may.App.AccessScopes, func(x struct{ Handle string }) bool {
			return x.Handle == "write_"+need || need == "products" && x.Handle == "read_products"
		}) {
			return "", "", &shopErr{"the Shopify app may not " + map[string]string{"products": "read products. Allow read_products", "orders": "make orders. Allow write_orders and read_orders"}[need], true}
		}
	}
	return out.Shop.Name, out.Shop.CurrencyCode, nil
}

func plus(phone string) string {
	if phone == "" {
		return ""
	}
	return "+" + strings.TrimPrefix(phone, "+")
}

// ── WooCommerce ──

type woo struct{ shopCall }

func (c woo) call(ctx context.Context, method, path string, in, out any) (int, error) {
	return c.do(ctx, method, c.x.Base+"/wp-json/wc/v3/"+path, []flow.Header{{Name: "Authorization", Value: "Basic " + base64.StdEncoding.EncodeToString([]byte(c.x.Creds))}}, in, out)
}

type wooProduct struct {
	ID                            int64
	Name, Type, Status, Permalink string
	SKU                           string
	Description                   string
	Short                         string `json:"short_description"`
	Price                         string
	Regular                       string `json:"regular_price"`
	StockStatus                   string `json:"stock_status"`
	Quantity                      *int   `json:"stock_quantity"`
	Manage                        any    `json:"manage_stock"` // true, false or "parent"
	Backorders                    bool   `json:"backorders_allowed"`
	Purchasable                   bool
	Categories                    []struct{ Name string }
	Images                        []struct{ Src string }
	Attributes                    []struct{ Name, Option string }
}

func (p *wooProduct) stock() (bool, *int) {
	ok := p.Purchasable && p.StockStatus != "outofstock"
	if p.Manage == false || p.Backorders {
		return ok, nil
	}
	return ok, p.Quantity
}

func (c woo) make(ctx context.Context, p *wooProduct) (*shopItem, error) {
	i := &shopItem{External: itoa(p.ID), Name: noHTML(p.Name), Description: noHTML(first(p.Short, p.Description)), URL: p.Permalink, SKU: p.SKU, Price: num(p.Price)}
	i.Available, i.Stock = p.stock()
	if o := num(p.Regular); o > i.Price && i.Price > 0 {
		i.Old = &o
	}
	if len(p.Images) > 0 {
		i.Image = p.Images[0].Src
	}
	names := []string{}
	for _, k := range p.Categories {
		names = append(names, noHTML(k.Name))
	}
	i.Category = strings.Join(names, ", ")
	if p.Type != "variable" {
		return i, nil
	}
	i.Stock = nil
	for page := 1; page <= 5; page++ {
		var l []wooProduct
		if _, err := c.call(ctx, "GET", fmt.Sprintf("products/%d/variations?per_page=100&page=%d&_fields=id,sku,price,stock_status,stock_quantity,manage_stock,backorders_allowed,purchasable,attributes,status", p.ID, page), nil, &l); err != nil {
			return nil, err
		}
		for _, v := range l {
			n := []string{}
			for _, a := range v.Attributes {
				n = append(n, noHTML(a.Option))
			}
			w := variant{ID: itoa(v.ID), Name: first(strings.Join(n, " / "), "Option "+itoa(v.ID)), SKU: v.SKU, Price: num(v.Price)}
			w.Available, w.Stock = v.stock()
			i.Variants = append(i.Variants, w)
		}
		if len(l) < 100 {
			break
		}
	}
	return i, nil
}

const wooFields = "&_fields=id,name,type,status,permalink,sku,description,short_description,price,regular_price,stock_status,stock_quantity,manage_stock,backorders_allowed,purchasable,categories,images"

func (c woo) page(ctx context.Context, cursor string) ([]shopItem, string, error) {
	n := max(int(atoi(cursor)), 1)
	var l []wooProduct
	if _, err := c.call(ctx, "GET", fmt.Sprintf("products?status=publish&per_page=50&orderby=id&order=asc&page=%d%s", n, wooFields), nil, &l); err != nil {
		return nil, "", err
	}
	out := []shopItem{}
	for k := range l {
		if l[k].Type == "grouped" || l[k].Type == "external" {
			continue // these cannot be ordered by themselves
		}
		i, err := c.make(ctx, &l[k])
		if err != nil {
			return nil, "", err
		}
		out = append(out, *i)
	}
	if len(l) < 50 {
		return out, "", nil
	}
	return out, strconv.Itoa(n + 1), nil
}

func (c woo) item(ctx context.Context, ext string) (*shopItem, error) {
	var p wooProduct
	code, err := c.call(ctx, "GET", "products/"+url.PathEscape(ext)+"?"+wooFields[1:], nil, &p)
	if code == 404 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if p.Status != "" && p.Status != "publish" {
		return nil, nil
	}
	return c.make(ctx, &p)
}

type wooPlaced struct {
	ID     int64
	Number string
	Status string
	Meta   []struct {
		Key   string
		Value any
	} `json:"meta_data"`
}

func (o *wooPlaced) placed() *placed {
	p := &placed{ID: itoa(o.ID), Number: first(o.Number, itoa(o.ID)), Status: map[string]string{"completed": "sent", "delivered": "done", "cancelled": "cancelled", "refunded": "cancelled", "failed": "cancelled", "trash": "cancelled", "processing": "accepted", "shipped": "sent"}[o.Status]}
	for _, m := range o.Meta { // common tracking add-ons
		if m.Key == "_wc_shipment_tracking_items" {
			if l, ok := m.Value.([]any); ok && len(l) > 0 {
				if t, ok := l[0].(map[string]any); ok {
					p.Tracking = fmt.Sprint(t["tracking_number"])
					p.TrackingURL, _ = t["custom_tracking_link"].(string)
				}
			}
		}
	}
	return p
}

func (c woo) order(ctx context.Context, o *chatOrder) (*placed, error) {
	lines := []M{}
	for _, l := range o.Items {
		m := M{"product_id": atoi(l.Product), "quantity": l.Qty, "subtotal": strconv.FormatFloat(l.Price*float64(l.Qty), 'f', 2, 64), "total": strconv.FormatFloat(l.Price*float64(l.Qty), 'f', 2, 64)}
		if l.Variant != "" {
			m["variation_id"] = atoi(l.Variant)
		}
		lines = append(lines, m)
	}
	first_, last, _ := strings.Cut(o.Name, " ")
	addr := func(bill bool) M {
		m := M{"first_name": first_, "last_name": last, "address_1": o.Address, "city": o.City}
		if m["phone"] = plus(o.Phone); bill && o.Email != "" {
			m["email"] = o.Email
		}
		return m
	}
	var out wooPlaced
	// "processing" takes the stock at once. Payment is on delivery unless the company chose something else.
	_, err := c.call(ctx, "POST", "orders", M{"status": "processing", "set_paid": o.allPaid(), "currency": o.Currency, "payment_method": map[bool]string{true: "cod", false: "other"}[o.Payment == "" || strings.Contains(strings.ToLower(o.Payment), "cash")], "payment_method_title": first(o.Payment, "Cash on delivery"),
		"billing": addr(true), "shipping": addr(false), "line_items": lines, "customer_note": strings.TrimSpace(o.Note + map[bool]string{true: "\nPaid in advance: " + cash(o.Paid, o.Currency)}[o.Paid > 0]), "shipping_lines": []M{{"method_id": "flat_rate", "method_title": "Delivery", "total": strconv.FormatFloat(o.Delivery, 'f', 2, 64)}}, "meta_data": []M{{"key": "chat_reference", "value": o.Ref}}}, &out)
	if err != nil {
		return nil, err
	}
	if out.ID == 0 {
		return nil, &shopErr{"the shop did not say if the order was made", false}
	}
	return out.placed(), nil
}

func (c woo) find(ctx context.Context, ref string, since time.Time) (*placed, error) {
	for page := 1; page <= 10; page++ {
		var l []wooPlaced
		if _, err := c.call(ctx, "GET", fmt.Sprintf("orders?per_page=100&page=%d&dates_are_gmt=true&after=%s&_fields=id,number,status,meta_data", page, url.QueryEscape(since.Add(-time.Hour).UTC().Format("2006-01-02T15:04:05"))), nil, &l); err != nil {
			return nil, err
		}
		for _, o := range l {
			for _, m := range o.Meta {
				if m.Key == "chat_reference" && m.Value == any(ref) {
					return o.placed(), nil
				}
			}
		}
		if len(l) < 100 {
			break
		}
	}
	return nil, nil
}

func (c woo) status(ctx context.Context, ext string) (*placed, error) {
	var o wooPlaced
	code, err := c.call(ctx, "GET", "orders/"+url.PathEscape(ext)+"?_fields=id,number,status,meta_data", nil, &o)
	if code == 404 {
		return &placed{ID: ext, Status: "cancelled"}, nil
	}
	if err != nil {
		return nil, err
	}
	return o.placed(), nil
}

func (c woo) cancel(ctx context.Context, ext string) error {
	_, err := c.call(ctx, "PUT", "orders/"+url.PathEscape(ext), M{"status": "cancelled"}, nil)
	return err
}

func (c woo) paid(ctx context.Context, ext string, _ float64, _ string) error {
	_, err := c.call(ctx, "PUT", "orders/"+url.PathEscape(ext), M{"set_paid": true}, nil)
	return err
}

func (c woo) hello(ctx context.Context) (string, string, error) {
	var l []wooProduct
	if _, err := c.call(ctx, "GET", "products?per_page=1&_fields=id", nil, &l); err != nil {
		return "", "", err
	}
	var o []wooPlaced
	if _, err := c.call(ctx, "GET", "orders?per_page=1&_fields=id", nil, &o); err != nil {
		return "", "", err
	}
	var cur struct{ Code string }
	c.call(ctx, "GET", "data/currencies/current", nil, &cur) // only a help, some keys may not read it
	return "", cur.Code, nil
}

// ── any other site, docs/SHOP_API.md ──

type shopAPI struct{ shopCall }

// anyID is an ID that comes as a text or as a number.
type anyID string

func (x *anyID) UnmarshalJSON(b []byte) error {
	var v any
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return err
	}
	switch v := v.(type) {
	case string:
		*x = anyID(v)
	case json.Number:
		*x = anyID(v.String())
	}
	return nil
}
func (x anyID) String() string { return string(x) }

type apiProduct struct {
	ID                                           anyID
	Name, Description, Category, URL, Image, SKU string
	Price                                        float64
	Old                                          *float64 `json:"old_price"`
	Currency                                     string
	Available                                    *bool
	Stock                                        *int
	Variants                                     []struct {
		ID        anyID
		Name, SKU string
		Price     *float64
		Available *bool
		Stock     *int
	}
}

func (p *apiProduct) item(x *shop) shopItem {
	yes := func(b *bool, n *int) bool { return (b == nil || *b) && (n == nil || *n > 0) }
	i := shopItem{External: p.ID.String(), Name: strings.TrimSpace(p.Name), Description: noHTML(p.Description), Category: p.Category, URL: p.URL, Image: p.Image, SKU: p.SKU, Price: p.Price, Old: p.Old, Money: cmp.Or(strings.ToUpper(p.Currency), x.Currency), Available: yes(p.Available, p.Stock), Stock: p.Stock}
	for _, v := range p.Variants {
		w := variant{ID: v.ID.String(), Name: v.Name, SKU: v.SKU, Price: p.Price, Available: yes(v.Available, v.Stock), Stock: v.Stock}
		if v.Price != nil {
			w.Price = *v.Price
		}
		i.Variants = append(i.Variants, w)
	}
	return i
}

func (c shopAPI) call(ctx context.Context, method, path string, in, out any, ref string) (int, error) {
	h := []flow.Header{{Name: "Authorization", Value: "Bearer " + c.x.Creds}}
	if ref != "" {
		h = append(h, flow.Header{Name: "Idempotency-Key", Value: ref})
	}
	return c.do(ctx, method, c.x.Base+path, h, in, out)
}

func (c shopAPI) page(ctx context.Context, cursor string) ([]shopItem, string, error) {
	var out struct {
		Products []apiProduct
		Next     any
	}
	if _, err := c.call(ctx, "GET", "/products?limit=100"+map[bool]string{true: "&cursor=" + url.QueryEscape(cursor)}[cursor != ""], nil, &out, ""); err != nil {
		return nil, "", err
	}
	l := []shopItem{}
	for _, p := range out.Products {
		l = append(l, p.item(c.x))
	}
	next := ""
	if out.Next != nil {
		next = fmt.Sprint(out.Next)
	}
	return l, next, nil
}

func (c shopAPI) item(ctx context.Context, ext string) (*shopItem, error) {
	var p apiProduct
	code, err := c.call(ctx, "GET", "/products/"+url.PathEscape(ext), nil, &p, "")
	if code == 404 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	i := p.item(c.x)
	return &i, nil
}

type apiPlaced struct {
	ID       anyID
	Number   anyID
	URL      string
	Status   string
	Tracking string
	Track    string `json:"tracking_url"`
}

func (o *apiPlaced) placed() *placed {
	p := &placed{ID: o.ID.String(), Number: first(o.Number.String(), o.ID.String()), URL: o.URL, Tracking: o.Tracking, TrackingURL: o.Track}
	if slices.Contains(orderStates, o.Status) {
		p.Status = o.Status
	}
	return p
}

func (c shopAPI) order(ctx context.Context, o *chatOrder) (*placed, error) {
	lines := []M{}
	for _, l := range o.Items {
		lines = append(lines, M{"product_id": l.Product, "variant_id": l.Variant, "sku": l.SKU, "name": l.Name, "quantity": l.Qty, "price": l.Price})
	}
	var out apiPlaced
	if _, err := c.call(ctx, "POST", "/orders", M{"reference": o.Ref, "customer": M{"name": o.Name, "phone": plus(o.Phone), "email": o.Email}, "address": M{"street": o.Address, "city": o.City}, "items": lines, "delivery": o.Delivery, "total": o.Total, "paid": o.Paid, "currency": o.Currency, "payment": o.Payment, "note": o.Note}, &out, o.Ref); err != nil {
		return nil, err
	}
	if out.ID == "" {
		return nil, &shopErr{"the shop did not answer with the ID of the order", false}
	}
	return out.placed(), nil
}

// find asks nothing: the shop answers a repeated reference with the same order.
func (c shopAPI) find(context.Context, string, time.Time) (*placed, error) { return nil, nil }

func (c shopAPI) status(ctx context.Context, ext string) (*placed, error) {
	var o apiPlaced
	if _, err := c.call(ctx, "GET", "/orders/"+url.PathEscape(ext), nil, &o, ""); err != nil {
		return nil, err
	}
	return o.placed(), nil
}

func (c shopAPI) cancel(ctx context.Context, ext string) error {
	_, err := c.call(ctx, "POST", "/orders/"+url.PathEscape(ext)+"/cancel", M{}, nil, "")
	return err
}

func (c shopAPI) paid(ctx context.Context, ext string, amount float64, cur string) error {
	code, err := c.call(ctx, "POST", "/orders/"+url.PathEscape(ext)+"/paid", M{"paid": amount, "currency": cur}, nil, "")
	if code == 404 || code == 405 { // a shop that does not want to know
		return nil
	}
	return err
}

func (c shopAPI) hello(ctx context.Context) (string, string, error) {
	l, _, err := c.page(ctx, "")
	if err != nil || len(l) == 0 {
		return "", "", err
	}
	return "", l[0].Money, nil
}
