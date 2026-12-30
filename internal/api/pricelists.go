package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/pricing"
	"github.com/jackc/pgx/v5"
)

// Price lists: who pays what for a product. A list is a rule (10 percent below the normal price), single prices, or both, with prices from a quantity on.

func priceResources() {
	define(&Resource{Name: "price_lists", Module: "crm", Label: "Price lists", One: "price list", Table: "price_lists", View: "deals.view", Edit: "prices.edit", Search: []string{"name", "about"}, Order: "t.active DESC,t.rank,t.name", Empty: "Dealers, large orders, another country: write what they pay once, and quotes and invoices know it.",
		Extra: "(SELECT count(DISTINCT i.product_id) FROM price_items i WHERE i.list_id=t.id) AS products,(SELECT count(*) FROM contacts k WHERE k.price_list_id=t.id) AS contacts,(SELECT count(*) FROM organizations o WHERE o.price_list_id=t.id) AS orgs,(SELECT name FROM price_lists b WHERE b.id=t.base_id) AS base_name," +
			"(SELECT array_agg(g.name ORDER BY g.name) FROM segments g WHERE g.id=ANY(t.segment_ids)) AS groups,CASE WHEN NOT t.active THEN 'off' WHEN t.starts_on>(now() AT TIME ZONE company_zone(t.company_id))::date THEN 'later' WHEN t.ends_on<(now() AT TIME ZONE company_zone(t.company_id))::date THEN 'over' ELSE 'on' END AS state",
		Fields: []Field{f("name", "Name", "text").R().L().H("For example: Dealers, Large orders, Gulf countries."), f("about", "About", "text"), f("currency", "Currency", "text").L(),
			f("who", "Who gets it", "enum").E("chosen", "groups", "everybody").D("chosen").L(), f("segment_ids", "Groups", "ints").To("segments").D([]any{}).When("who=groups"), f("rank", "Order", "int").D(0).B(0, 1000).H("If several lists fit, the one with the smallest number counts. A list that a customer or its company has of its own always comes first."),
			f("base", "The prices begin with", "enum").E("price", "cost", "list", "none").D("price"), f("base_id", "Which list", "ref").To("price_lists").When("base=list"), f("change", "Change in percent", "num").D(0).B(-100, 10000).When("base=price|cost|list").H("-10: ten percent less. 25: a quarter more."),
			f("round_to", "Round to", "num").D(0).B(0, 1e9).When("base=price|cost|list").H("100: full hundreds. 0: not rounded."), f("round_less", "And then take off", "num").D(0).B(0, 1e9).When("base=price|cost|list").H("1 makes 2,000 into 1,999."),
			f("starts_on", "First day", "date"), f("ends_on", "Last day", "date"), f("active", "In use", "bool").D(true).L()},
		Before: priceListRules,
		Remove: func(h *hook) error {
			var name string
			if h.Tx.QueryRow(h.R.Context(), "SELECT name FROM price_lists WHERE base_id=$1 LIMIT 1", h.Row).Scan(&name) == nil {
				return conflict("The list “" + name + "” begins with the prices of this one. Change that first.")
			}
			return nil
		}})
}

func priceListRules(h *hook) error {
	ctx := h.R.Context()
	now := M{}
	if !h.New {
		var raw []byte
		if err := h.Tx.QueryRow(ctx, "SELECT to_jsonb(l) FROM price_lists l WHERE id=$1 FOR UPDATE", h.Row).Scan(&raw); err != nil {
			return notFound()
		}
		json.Unmarshal(raw, &now)
	}
	at := func(k string) string {
		if v, ok := h.Vals[k]; ok {
			return plain(v)
		}
		return plain(now[k])
	}
	if v, ok := h.Vals["currency"].(string); ok || h.New {
		if v = strings.ToUpper(strings.TrimSpace(v)); v == "" {
			h.Tx.QueryRow(ctx, "SELECT home_currency($1)", h.ID.Company).Scan(&v)
		}
		if !curCode.MatchString(v) {
			return badField("currency", "Use the three letters, for example PKR.")
		}
		h.Vals["currency"] = v
	}
	var taken bool
	h.Tx.QueryRow(ctx, "SELECT exists(SELECT 1 FROM price_lists WHERE lower(name)=lower($1) AND id<>$2)", at("name"), h.Row).Scan(&taken)
	if taken {
		return badField("name", "There is a price list with this name already.")
	}
	switch at("who") {
	case "groups":
		if v := at("segment_ids"); v == "" || v == "[]" || v == "{}" {
			return badField("segment_ids", "Choose a group.")
		}
	}
	if at("base") == "list" {
		of := atoi(at("base_id"))
		if of == 0 {
			return badField("base_id", "Choose the other list.")
		}
		for n, id := 0, of; id != 0; n++ {
			if id == h.Row || n > 4 {
				return badField("base_id", "These lists would wait for each other. Choose another one.")
			}
			var next *int64
			h.Tx.QueryRow(ctx, "SELECT base_id FROM price_lists WHERE id=$1 AND base='list'", id).Scan(&next)
			id = deref(next)
		}
	} else if _, ok := h.Vals["base"]; ok {
		h.Vals["base_id"] = nil
	}
	a, _ := strconv.ParseFloat(at("round_to"), 64)
	b, _ := strconv.ParseFloat(at("round_less"), 64)
	if b > 0 && b >= a {
		return badField("round_less", "This must be less than what is rounded to.")
	}
	if x, y := at("starts_on"), at("ends_on"); x != "" && y != "" && y < x {
		return badField("ends_on", "The last day is before the first one.")
	}
	return nil
}

// priceBook reads the lists of a company and the prices of some products.
func priceBook(ctx context.Context, tx pgx.Tx, company int64, products []int64) (*pricing.Book, error) {
	b := &pricing.Book{Lists: map[int64]*pricing.List{}, Products: map[int64]pricing.Product{}, Cents: units}
	rates := map[[2]string]float64{}
	b.Rate = func(x, y string) float64 {
		k := [2]string{x, y}
		v, ok := rates[k]
		if !ok {
			tx.QueryRow(ctx, "SELECT money_rate($1,$2)", x, y).Scan(&v)
			rates[k] = v
		}
		return v
	}
	rows, err := tx.Query(ctx, "SELECT id,name,currency,base,coalesce(base_id,0),change::float8,round_to::float8,round_less::float8 FROM price_lists WHERE company_id=$1", company)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		l := &pricing.List{Items: map[int64][]pricing.Item{}}
		if err = rows.Scan(&l.ID, &l.Name, &l.Currency, &l.Base, &l.Of, &l.Change, &l.Round, &l.Less); err != nil {
			return nil, err
		}
		b.Lists[l.ID] = l
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if rows, err = tx.Query(ctx, "SELECT id,price::float8,cost::float8,currency FROM products WHERE company_id=$1 AND id=ANY($2)", company, products); err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var p pricing.Product
		if err = rows.Scan(&id, &p.Price, &p.Cost, &p.Currency); err != nil {
			return nil, err
		}
		b.Products[id] = p
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(b.Lists) == 0 {
		return b, nil
	}
	if rows, err = tx.Query(ctx, "SELECT list_id,product_id,from_qty::float8,way,value::float8 FROM price_items WHERE company_id=$1 AND product_id=ANY($2) ORDER BY from_qty", company, products); err != nil {
		return nil, err
	}
	for rows.Next() {
		var list, p int64
		var i pricing.Item
		if err = rows.Scan(&list, &p, &i.From, &i.Way, &i.Value); err != nil {
			return nil, err
		}
		if l := b.Lists[list]; l != nil {
			l.Items[p] = append(l.Items[p], i)
		}
	}
	return b, rows.Err()
}

type listFor struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Why  string `json:"why"` // contact, org, groups, everybody
	Cur  string `json:"currency"`
}

// listsFor gives the lists that count today for a customer, the most important one first.
func listsFor(ctx context.Context, tx pgx.Tx, company, contact, org int64) ([]listFor, error) {
	rows, err := tx.Query(ctx, `WITH k AS (SELECT price_list_id AS own,coalesce(org_id,$3) AS org FROM (SELECT 1) one LEFT JOIN contacts c ON c.id=$2 AND c.company_id=$1)
		SELECT l.id,l.name,l.currency,l.who,coalesce(l.id=k.own,false),coalesce(l.id=(SELECT o.price_list_id FROM organizations o WHERE o.id=k.org AND o.company_id=$1),false),
			coalesce((SELECT jsonb_agg(jsonb_build_object('match',g.match,'rules',g.rules)) FROM segments g WHERE g.id=ANY(l.segment_ids) AND g.company_id=$1),'[]')
		FROM price_lists l,k WHERE l.company_id=$1 AND l.active AND coalesce(l.starts_on<=(now() AT TIME ZONE company_zone($1))::date,true) AND coalesce(l.ends_on>=(now() AT TIME ZONE company_zone($1))::date,true) ORDER BY l.rank,l.id`, company, contact, org)
	if err != nil {
		return nil, err
	}
	type row struct {
		listFor
		who      string
		own, org bool
		groups   []byte
	}
	l, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x row, err error) {
		return x, r.Scan(&x.ID, &x.Name, &x.Cur, &x.who, &x.own, &x.org, &x.groups)
	})
	if err != nil {
		return nil, err
	}
	out := []listFor{}
	add := func(why string, yes func(*row) (bool, error)) error {
		for k := range l {
			x := &l[k]
			if x.Why != "" {
				continue
			}
			ok, err := yes(x)
			if err != nil {
				return err
			}
			if ok {
				x.Why = why
				out = append(out, x.listFor)
			}
		}
		return nil
	}
	add("contact", func(x *row) (bool, error) { return x.own, nil })
	add("org", func(x *row) (bool, error) { return x.org, nil })
	if contact != 0 {
		if err = add("groups", func(x *row) (bool, error) {
			if x.who != "groups" {
				return false, nil
			}
			var gs []struct {
				Match string    `json:"match"`
				Rules []segRule `json:"rules"`
			}
			json.Unmarshal(x.groups, &gs)
			for _, g := range gs {
				where, args, err := segmentWhere(g.Match, g.Rules, 2)
				if err != nil {
					continue // a group that is not complete holds nobody
				}
				var in bool
				if err = tx.QueryRow(ctx, "SELECT exists(SELECT 1 FROM contacts k WHERE k.id=$1 AND "+where+")", append([]any{contact}, args...)...).Scan(&in); err != nil || in {
					return in, err
				}
			}
			return false, nil
		}); err != nil {
			return nil, err
		}
	}
	add("everybody", func(x *row) (bool, error) { return x.who == "everybody", nil })
	return out, nil
}

type priced struct {
	Product int64          `json:"product_id"`
	Qty     float64        `json:"qty"`
	Price   float64        `json:"price"`
	List    int64          `json:"list_id"`
	Name    string         `json:"list"`
	Steps   []pricing.Step `json:"steps"`
	Known   bool           `json:"known"`
	Cost    *float64       `json:"cost,omitempty"`
}

// pricesFor answers for several products at once.
func pricesFor(ctx context.Context, tx pgx.Tx, company, contact, org int64, cur string, lines []priced) ([]listFor, error) {
	ids := []int64{}
	for _, l := range lines {
		ids = append(ids, l.Product)
	}
	b, err := priceBook(ctx, tx, company, ids)
	if err != nil {
		return nil, err
	}
	lists := []listFor{}
	if len(b.Lists) > 0 {
		if lists, err = listsFor(ctx, tx, company, contact, org); err != nil {
			return nil, err
		}
	}
	order, far := []int64{}, map[int64]bool{}
	for _, l := range lists {
		order = append(order, l.ID)
		far[l.ID] = l.Why == "contact" || l.Why == "org"
	}
	for k := range lines {
		l := &lines[k]
		if _, ok := b.Products[l.Product]; !ok {
			l.Product = 0
			continue
		}
		a := b.Best(order, func(id int64) bool { return far[id] }, l.Product, math.Max(l.Qty, 0), cur)
		l.Price, l.List, l.Steps, l.Known = a.Price, a.List, a.Steps, a.Known
		if x := b.Lists[a.List]; x != nil {
			l.Name = x.Name
		}
		if c, ok := b.Cost(l.Product, cur); ok {
			l.Cost = &c
		}
	}
	return lists, nil
}

// listPrices writes into the lines of a quote or invoice what the list says, so that a lower price is seen as a discount, and a customer who
// takes more gets the price for more.
func listPrices(ctx context.Context, tx pgx.Tx, company int64, contact *int64, d *quoteDoc, all bool) (cost float64, whole bool, err error) {
	ask, at := []priced{}, []int{}
	for k := range d.Items {
		i := &d.Items[k]
		i.List, i.ListID, i.Steps = nil, 0, nil
		if i.Kind == "" && i.Product != 0 {
			ask, at = append(ask, priced{Product: i.Product, Qty: i.Qty}), append(at, k)
		}
	}
	whole = true
	if len(ask) > 0 {
		if _, err = pricesFor(ctx, tx, company, deref(contact), 0, d.Currency, ask); err != nil {
			return
		}
	}
	got := map[int]bool{}
	for n, p := range ask {
		i := &d.Items[at[n]]
		if p.Product == 0 {
			i.Product = 0 // the product is gone, the line stays
			continue
		}
		if p.Known {
			v := p.Price
			i.List, i.ListID = &v, p.List
			if all || i.Change && math.Abs(i.Price-v) < 0.006 { // the editor wants to know them for every line
				i.Steps = p.Steps
			}
		}
		if p.Cost != nil && i.counts() {
			cost += *p.Cost * i.Qty
			got[at[n]] = true
		}
	}
	for k := range d.Items {
		if i := &d.Items[k]; i.counts() && !got[k] {
			whole = false
		}
	}
	return
}

// pricesAgain: only a change of the lines, the customer or the currency looks into the lists again.
func pricesAgain(h *hook) bool {
	for _, k := range []string{"items", "contact_id", "currency"} {
		if _, ok := h.Vals[k]; ok {
			return true
		}
	}
	return h.New
}

// previewPrices is for the editor: it needs to know what is below the list, and what is left after the costs.
func (s *Server) previewPrices(r *http.Request, id *Ident, contact *int64, d *quoteDoc, out M) error {
	if !curCode.MatchString(d.Currency) {
		return nil
	}
	return s.tenant(r, id, func(tx pgx.Tx) error {
		cost, whole, err := listPrices(r.Context(), tx, id.Company, contact, d, true)
		if err != nil {
			return err
		}
		l := []M{}
		for k := range d.Items {
			i := &d.Items[k]
			if i.List != nil {
				l = append(l, M{"id": i.ID, "list": *i.List, "list_id": i.ListID, "steps": i.Steps})
				if !i.Change || math.Abs(i.Price-*i.List) >= 0.006 {
					i.Steps = nil // the customer sees only what they can choose
				}
			}
		}
		out["prices"] = l
		if id.Can("prices.edit") && cost > 0 {
			net := 0.0
			for _, g := range d.sums().Groups {
				net += g.Total
				for _, t := range g.Taxes {
					net -= t.Sum
				}
			}
			out["margin"] = M{"cost": roundIn(cost, d.Currency), "net": roundIn(net, d.Currency), "whole": whole}
		}
		return nil
	})
}

func (s *Server) priceRoutes() {
	h := s.handle
	list := func(f func(r *http.Request, id *Ident, tx pgx.Tx, list int64) (any, error)) handler {
		return func(r *http.Request, id *Ident) (out any, err error) {
			n, err := pathID(r, "id")
			if err != nil {
				return nil, err
			}
			err = s.tenant(r, id, func(tx pgx.Tx) error {
				var ok bool
				if tx.QueryRow(r.Context(), "SELECT true FROM price_lists WHERE id=$1", n).Scan(&ok); !ok {
					return notFound()
				}
				out, err = f(r, id, tx, n)
				return err
			})
			return
		}
	}
	h("POST /api/prices", "deals.view|bills.view", s.askPrices)
	h("GET /api/price-lists/{id}/prices", "deals.view", list(s.priceTable))
	h("PUT /api/price-lists/{id}/prices", "prices.edit", list(s.priceSave))
	h("PUT /api/products/{id}/cost", "prices.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct{ Cost *float64 }
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if in.Cost != nil && !(*in.Cost >= 0 && *in.Cost <= 1e11) {
			return nil, badField("cost", "Enter what it costs you, 0 or more.")
		}
		return nil, s.tenant(r, id, func(tx pgx.Tx) error {
			c, err := tx.Exec(r.Context(), "UPDATE products SET cost=$2 WHERE id=$1", n, in.Cost)
			if err == nil && c.RowsAffected() == 0 {
				return notFound()
			}
			return err
		})
	})
	h("GET /api/price-lists/{id}/customers", "deals.view", list(func(r *http.Request, id *Ident, tx pgx.Tx, n int64) (any, error) {
		return db.List(r.Context(), tx, "SELECT 'contacts' AS kind,id,name,phone AS more FROM contacts WHERE price_list_id=$1 UNION ALL SELECT 'organizations',id,name,city FROM organizations WHERE price_list_id=$1 ORDER BY name LIMIT 1000", n)
	}))
	h("PUT /api/price-lists/{id}/customers", "prices.edit", list(func(r *http.Request, id *Ident, tx pgx.Tx, n int64) (any, error) {
		var in struct {
			Kind string `json:"kind"`
			ID   int64  `json:"id"`
			On   bool   `json:"on"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Kind != "contacts" && in.Kind != "organizations" {
			return nil, badField("kind", "Choose a contact or a company.")
		}
		q := "UPDATE " + in.Kind + " SET price_list_id=$2 WHERE id=$1"
		if !in.On {
			q = "UPDATE " + in.Kind + " SET price_list_id=NULL WHERE id=$1 AND price_list_id=$2"
		}
		c, err := tx.Exec(r.Context(), q, in.ID, n)
		if err == nil && c.RowsAffected() == 0 {
			return nil, notFound()
		}
		return nil, err
	}))
	h("POST /api/price-lists/{id}/copy", "prices.edit", list(func(r *http.Request, id *Ident, tx pgx.Tx, n int64) (any, error) {
		var to int64
		err := tx.QueryRow(r.Context(), `INSERT INTO price_lists(company_id,name,about,currency,active,base,base_id,change,round_to,round_less,who,segment_ids,rank,starts_on,ends_on)
			SELECT company_id,left(name,150)||' (copy'||CASE WHEN n=0 THEN '' ELSE ' '||n+1 END||')',about,currency,false,base,base_id,change,round_to,round_less,who,segment_ids,rank,starts_on,ends_on FROM price_lists l,generate_series(0,200) n
			WHERE l.id=$1 AND NOT EXISTS (SELECT 1 FROM price_lists o WHERE o.name=left(l.name,150)||' (copy'||CASE WHEN n=0 THEN '' ELSE ' '||n+1 END||')') ORDER BY n LIMIT 1 RETURNING id`, n).Scan(&to)
		if err != nil {
			return nil, err
		}
		_, err = tx.Exec(r.Context(), "INSERT INTO price_items(company_id,list_id,product_id,from_qty,way,value) SELECT company_id,$2,product_id,from_qty,way,value FROM price_items WHERE list_id=$1", n, to)
		return M{"id": to}, err
	}))
	h("GET /api/price-lists/{id}/file", "deals.view", list(s.priceFile))
	h("POST /api/price-lists/{id}/import", "prices.edit", list(s.priceImport))
	s.v1("GET /v1/prices", "products", s.v1Prices)
	s.v1("GET /v1/products", "products", func(r *http.Request, k *apiKey) (any, error) {
		n := max(1, qInt(r, "limit", 50, 200))
		out, err := s.v1List(r, k, "products", "SELECT id,name,sku,price::float8 AS price,currency,every,unit,tax::float8 AS tax,description,active FROM products WHERE id>$1 ORDER BY id LIMIT "+itoa(n), qInt(r, "after", 0, 1<<62))
		if err != nil {
			return nil, err
		}
		return M{"products": out["products"], "next": nextOf(out["products"].(json.RawMessage), n, "id")}, nil
	})
}

// askPrices is what the editor of a quote or an invoice asks.
func (s *Server) askPrices(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Contact  int64    `json:"contact_id"`
		Org      int64    `json:"org_id"`
		Currency string   `json:"currency"`
		From     string   `json:"from"` // the currency before a change
		Lines    []priced `json:"lines"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if len(in.Lines) > 300 {
		return nil, bad("At most 300 lines.")
	}
	out := M{}
	return out, s.tenant(r, id, func(tx pgx.Tx) error {
		if in.Currency = strings.ToUpper(strings.TrimSpace(in.Currency)); in.Currency == "" {
			tx.QueryRow(r.Context(), "SELECT home_currency($1)", id.Company).Scan(&in.Currency)
		}
		if !curCode.MatchString(in.Currency) {
			return badField("currency", "Use the three letters, for example PKR.")
		}
		lists, err := pricesFor(r.Context(), tx, id.Company, in.Contact, in.Org, in.Currency, in.Lines)
		if err != nil {
			return err
		}
		if !id.Can("prices.edit") {
			for k := range in.Lines {
				in.Lines[k].Cost = nil
			}
		}
		out["lines"], out["lists"], out["currency"] = in.Lines, lists, in.Currency
		if curCode.MatchString(in.From) {
			var v float64
			tx.QueryRow(r.Context(), "SELECT money_rate($1,$2)", in.From, in.Currency).Scan(&v)
			out["rate"] = v
		}
		return nil
	})
}

// priceTable shows the products with their price in this list.
func (s *Server) priceTable(r *http.Request, id *Ident, tx pgx.Tx, list int64) (any, error) {
	ctx, q := r.Context(), r.URL.Query()
	page := max(0, int(atoi(q.Get("page"))))
	where := "p.active AND ($2='' OR p.name ILIKE '%'||$2||'%' OR p.sku ILIKE '%'||$2||'%')"
	if q.Get("only") != "" {
		where += " AND EXISTS (SELECT 1 FROM price_items i WHERE i.list_id=$1 AND i.product_id=p.id)"
	} else {
		where += " AND $1::bigint>0"
	}
	search := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.TrimSpace(q.Get("q")))
	rows, err := tx.Query(ctx, "SELECT p.id,p.name,p.sku,p.unit,p.price::float8,p.currency,p.every,count(*) OVER () FROM products p WHERE "+where+" ORDER BY p.name,p.id LIMIT 50 OFFSET $3", list, search, page*50)
	if err != nil {
		return nil, err
	}
	total, out, ids := int64(0), []M{}, []int64{}
	for rows.Next() {
		var pid int64
		var name, sku, unit, cur, every string
		var price float64
		if err = rows.Scan(&pid, &name, &sku, &unit, &price, &cur, &every, &total); err != nil {
			return nil, err
		}
		ids = append(ids, pid)
		out = append(out, M{"id": pid, "name": name, "sku": sku, "unit": unit, "own": price, "currency": cur, "every": every})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	b, err := priceBook(ctx, tx, id.Company, ids)
	if err != nil {
		return nil, err
	}
	l := b.Lists[list]
	for k, pid := range ids {
		m := out[k]
		if v, ok := b.Price(list, pid, 1); ok {
			m["price"] = v
		}
		if v, ok := b.Own(pid, l.Currency); ok {
			m["normal"] = v
		}
		m["steps"], m["items"] = b.Steps(list, pid), l.Items[pid]
		if l.Items[pid] == nil {
			m["items"] = []any{}
		}
		if id.Can("prices.edit") {
			m["cost"] = b.Products[pid].Cost
			if v, ok := b.Cost(pid, l.Currency); ok {
				m["cost_here"] = v
			}
		}
	}
	return M{"rows": out, "total": total, "page": page, "currency": l.Currency}, nil
}

func checkItems(l []pricing.Item) error {
	seen := map[float64]bool{}
	for k := range l {
		i := &l[k]
		i.From = math.Round(i.From*1000) / 1000
		switch {
		case i.Way != "price" && i.Way != "off":
			return badField("items", "Choose a price or a percentage.")
		case !(i.From >= 0 && i.From <= 1e9):
			return badField("items", "Enter a quantity, 0 or more.")
		case !(i.Value >= 0 && i.Value <= 1e11):
			return badField("items", "Enter a price, 0 or more.")
		case i.Way == "off" && i.Value > 100:
			return badField("items", "A percentage is at most 100.")
		case seen[i.From]:
			return badField("items", "There are two prices from "+num2(i.From)+" on.")
		}
		seen[i.From] = true
	}
	if len(l) > 20 {
		return badField("items", "At most 20 prices for one product.")
	}
	return nil
}

func putPrices(ctx context.Context, tx pgx.Tx, company, list, product int64, l []pricing.Item) error {
	if _, err := tx.Exec(ctx, "DELETE FROM price_items WHERE list_id=$1 AND product_id=$2", list, product); err != nil {
		return err
	}
	for _, i := range l {
		if _, err := tx.Exec(ctx, "INSERT INTO price_items(company_id,list_id,product_id,from_qty,way,value) VALUES($1,$2,$3,$4,$5,$6)", company, list, product, i.From, i.Way, i.Value); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) priceSave(r *http.Request, id *Ident, tx pgx.Tx, list int64) (any, error) {
	var in struct {
		Product int64          `json:"product_id"`
		Items   []pricing.Item `json:"items"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if err := checkItems(in.Items); err != nil {
		return nil, err
	}
	var ok bool
	if tx.QueryRow(r.Context(), "SELECT true FROM products WHERE id=$1", in.Product).Scan(&ok); !ok {
		return nil, notFound()
	}
	if err := putPrices(r.Context(), tx, id.Company, list, in.Product, in.Items); err != nil {
		return nil, err
	}
	b, err := priceBook(r.Context(), tx, id.Company, []int64{in.Product})
	if err != nil {
		return nil, err
	}
	out := M{"steps": b.Steps(list, in.Product), "items": in.Items}
	if v, ok := b.Price(list, in.Product, 1); ok {
		out["price"] = v
	}
	if _, err = tx.Exec(r.Context(), "UPDATE price_lists SET updated_at=now() WHERE id=$1", list); err != nil {
		return nil, err
	}
	s.changed("price_lists", id.Company)
	return out, nil
}

var priceHead = []string{"SKU", "Product", "From quantity", "Price", "Percent off"}

// priceFile has a row for every price: what is written into the list, or what the rule makes.
func (s *Server) priceFile(r *http.Request, id *Ident, tx pgx.Tx, list int64) (any, error) {
	ctx := r.Context()
	rows, err := tx.Query(ctx, "SELECT id,name,sku FROM products WHERE active ORDER BY name,id")
	if err != nil {
		return nil, err
	}
	type p struct {
		ID        int64
		Name, SKU string
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[p])
	if err != nil {
		return nil, err
	}
	ids := []int64{}
	for _, x := range l {
		ids = append(ids, x.ID)
	}
	b, err := priceBook(ctx, tx, id.Company, ids)
	if err != nil {
		return nil, err
	}
	me := b.Lists[list]
	n := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	var out [][]string // now, because the exchange rates come from this transaction
	for _, x := range l {
		steps := b.Steps(list, x.ID)
		if v, ok := b.Price(list, x.ID, 1); ok && steps == nil {
			steps = []pricing.Step{{From: 0, Price: v}}
		}
		for _, t := range steps {
			off := ""
			if i := me.Items[x.ID]; slices.ContainsFunc(i, func(i pricing.Item) bool { return i.From == t.From && i.Way == "off" }) {
				for _, i := range i {
					if i.From == t.From {
						off = n(i.Value)
					}
				}
			}
			out = append(out, []string{csvSafe(x.SKU), csvSafe(x.Name), n(t.From), n(t.Price), off, me.Currency})
		}
	}
	return fileReply(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="prices.csv"`)
		c := csv.NewWriter(w)
		c.Write(append(slices.Clone(priceHead), "Currency"))
		c.WriteAll(out)
		c.Flush()
	}), nil
}

// priceImport reads such a file. Products are found by SKU, then by name. Their prices in this list are replaced.
func (s *Server) priceImport(r *http.Request, id *Ident, tx pgx.Tx, list int64) (any, error) {
	var in struct {
		CSV string `json:"csv"`
		Try bool   `json:"try"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.CSV = strings.TrimPrefix(in.CSV, "\ufeff")
	head, _, _ := strings.Cut(in.CSV, "\n")
	c := csv.NewReader(strings.NewReader(in.CSV))
	c.FieldsPerRecord, c.LazyQuotes, c.TrimLeadingSpace = -1, true, true
	if strings.Count(head, ";") > strings.Count(head, ",") {
		c.Comma = ';'
	} else if strings.Count(head, "\t") > strings.Count(head, ",") {
		c.Comma = '\t'
	}
	all, err := c.ReadAll()
	if err != nil || len(all) < 2 {
		return nil, badField("csv", "The file needs a first row with the names of the columns, and at least one price.")
	}
	if len(all) > 50001 {
		return nil, badField("csv", "At most 50,000 rows.")
	}
	col := map[string]int{}
	for i, x := range all[0] {
		x = strings.ToLower(strings.TrimSpace(x))
		for k, names := range map[string][]string{"sku": {"sku", "code", "article", "item code"}, "name": {"product", "name", "product name", "item"}, "from": {"from quantity", "from", "quantity", "qty", "min quantity"}, "price": {"price", "unit price"}, "off": {"percent off", "off", "discount", "discount %", "% off"}} {
			if _, ok := col[k]; !ok && slices.Contains(names, x) {
				col[k] = i
			}
		}
	}
	_, a := col["sku"]
	_, b := col["name"]
	_, p := col["price"]
	_, o := col["off"]
	if !a && !b || !p && !o {
		return nil, badField("csv", "We look for the columns SKU or Product, and Price or Percent off.")
	}
	rows, err := tx.Query(r.Context(), "SELECT id,lower(trim(sku)),lower(trim(name)) FROM products")
	if err != nil {
		return nil, err
	}
	bySKU, byName, twice := map[string]int64{}, map[string]int64{}, map[string]bool{}
	for rows.Next() {
		var pid int64
		var sku, name string
		if err = rows.Scan(&pid, &sku, &name); err != nil {
			return nil, err
		}
		if sku != "" {
			twice["s"+sku] = bySKU[sku] != 0
			bySKU[sku] = pid
		}
		twice["n"+name] = byName[name] != 0
		byName[name] = pid
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	got, order, wrong := map[int64][]pricing.Item{}, []int64{}, []M{}
	say := func(n int, t string) {
		if len(wrong) < 50 {
			wrong = append(wrong, M{"row": n, "why": t})
		}
	}
	bad, count := 0, 0
	for n, x := range all[1:] {
		at := func(k string) string {
			if i, ok := col[k]; ok && i < len(x) {
				return strings.TrimSpace(x[i])
			}
			return ""
		}
		if strings.TrimSpace(strings.Join(x, "")) == "" {
			continue
		}
		num := func(k string) (float64, bool) {
			v, err := strconv.ParseFloat(strings.NewReplacer(",", "", " ", "", "%", "").Replace(at(k)), 64)
			return v, err == nil && !math.IsNaN(v)
		}
		sku, name := strings.ToLower(at("sku")), strings.ToLower(at("name"))
		pid := bySKU[sku]
		if pid == 0 {
			pid = byName[name]
		}
		i := pricing.Item{Way: "price"}
		v, okPrice := num("price")
		w, okOff := num("off")
		f, okFrom := num("from")
		i.From = f
		switch {
		case pid == 0:
			bad++
			say(n+2, "There is no product “"+cutRunes(first(at("sku"), at("name")), 60)+"”.")
			continue
		case sku != "" && twice["s"+sku] || (sku == "" || bySKU[sku] == 0) && twice["n"+name]:
			bad++
			say(n+2, "Several products are called “"+cutRunes(first(at("sku"), at("name")), 60)+"”.")
			continue
		case okOff:
			i.Way, i.Value = "off", w
		case okPrice:
			i.Value = v
		default:
			bad++
			say(n+2, "There is no price.")
			continue
		}
		if at("from") != "" && !okFrom {
			bad++
			say(n+2, "The quantity is not a number.")
			continue
		}
		if i.From == 1 {
			i.From = 0
		}
		if got[pid] == nil {
			order = append(order, pid)
		}
		if e := checkItems(append(slices.Clone(got[pid]), i)); e != nil {
			bad++
			say(n+2, e.Error())
			continue
		}
		got[pid] = append(got[pid], i)
		count++
	}
	if !in.Try {
		for _, pid := range order {
			if len(got[pid]) > 0 {
				if err = putPrices(r.Context(), tx, id.Company, list, pid, got[pid]); err != nil {
					return nil, err
				}
			}
		}
		if _, err = tx.Exec(r.Context(), "UPDATE price_lists SET updated_at=now() WHERE id=$1", list); err != nil {
			return nil, err
		}
		s.audit(r, id, "imported", "price_lists", itoa(list), M{"prices": count})
	}
	return M{"prices": count, "products": len(order), "wrong": wrong, "bad": bad}, nil
}

// v1Prices tells a website or an app what a customer pays.
func (s *Server) v1Prices(r *http.Request, k *apiKey) (any, error) {
	ctx, q := r.Context(), r.URL.Query()
	contact, err := s.v1Contact(ctx, k, q.Get("contact"))
	if err != nil {
		return nil, err
	}
	qty := 1.0
	if v := q.Get("qty"); v != "" {
		if qty, err = strconv.ParseFloat(v, 64); err != nil || !(qty > 0) {
			return nil, badField("qty", "Send a number above 0.")
		}
	}
	lines := []priced{}
	for _, x := range strings.Split(q.Get("products"), ",") {
		if n := atoi(strings.TrimSpace(x)); n != 0 {
			lines = append(lines, priced{Product: n, Qty: qty})
		}
	}
	if len(lines) == 0 || len(lines) > 200 {
		return nil, badField("products", "Send the IDs of 1 to 200 products, with commas.")
	}
	cur, out := strings.ToUpper(strings.TrimSpace(q.Get("currency"))), M{}
	return out, s.DB.Tenant(ctx, k.Company, func(tx pgx.Tx) error {
		if cur == "" {
			tx.QueryRow(ctx, "SELECT home_currency($1)", k.Company).Scan(&cur)
		} else if !curCode.MatchString(cur) {
			return badField("currency", "Use the three letters, for example PKR.")
		}
		if _, err := pricesFor(ctx, tx, k.Company, contact, 0, cur, lines); err != nil {
			return err
		}
		l := []M{}
		for _, p := range lines {
			if p.Product == 0 {
				continue
			}
			m := M{"product_id": p.Product, "qty": p.Qty, "price": p.Price, "list": p.Name, "from": p.Steps}
			if !p.Known {
				m["price"], m["problem"] = nil, "no exchange rate"
			}
			if p.Steps == nil {
				m["from"] = []any{}
			}
			l = append(l, m)
		}
		out["prices"], out["currency"] = l, cur
		return nil
	})
}

// priceReport shows what was sold, for which price, and what was left of it. Invoices, and accepted quotes that have none.
func priceReport(sp span, one, list query, cost bool) {
	const sold = `(SELECT x.*,coalesce((x.i->>'qty')::numeric,0) AS qty,coalesce((x.i->>'qty')::numeric,0)*coalesce((x.i->>'price')::numeric,0)*(1-coalesce((x.i->>'off')::numeric,0)/100)*(1-x.discount/100)*x.rate AS net,
			coalesce((x.i->>'qty')::numeric,0)*greatest(coalesce((x.i->>'list')::numeric,0),coalesce((x.i->>'price')::numeric,0))*x.rate AS full_price,nullif(x.i->>'product_id','')::bigint AS product_id,nullif(x.i->>'list_id','')::bigint AS list_id
		FROM (SELECT 'b'||b.id AS doc,b.sent_at AS at,b.contact_id,b.owner_id,b.discount,money_rate(b.currency,$3)::numeric AS rate,i FROM bills b,jsonb_array_elements(b.items) i WHERE b.kind='invoice' AND b.status IN ('open','paid') AND b.sent_at>=$1 AND b.sent_at<$2
			UNION ALL SELECT 'q'||q.id,q.answered_at,q.contact_id,q.owner_id,q.discount,money_rate(q.currency,$3)::numeric,i FROM quotes q,jsonb_array_elements(q.items) i WHERE q.status='accepted' AND q.answered_at>=$1 AND q.answered_at<$2
				AND (coalesce((i->>'option')::bool,false)=false OR coalesce((i->>'on')::bool,false)) AND NOT EXISTS (SELECT 1 FROM bills b WHERE b.quote_id=q.id AND b.status<>'void')) x WHERE coalesce(x.i->>'kind','')='') l LEFT JOIN products p ON p.id=l.product_id `
	gain := "NULL::float8 AS cost"
	if cost {
		gain = "sum(l.qty*p.cost*money_rate(p.currency,$3)::numeric)::float8 AS cost,sum(l.net) FILTER (WHERE p.cost IS NOT NULL)::float8 AS cost_of"
	}
	sums := "count(DISTINCT l.doc) AS n,coalesce(sum(l.net),0)::float8 AS amount,coalesce(sum(l.full_price),0)::float8 AS full_price," + gain
	one("totals", "SELECT "+sums+",count(DISTINCT l.contact_id) AS customers,coalesce(sum(l.net) FILTER (WHERE l.list_id IS NOT NULL),0)::float8 AS by_list,$3::text AS currency FROM "+sold, sp.from, sp.to, sp.cur)
	list("rows", "SELECT coalesce(p.name,l.i->>'name') AS name,p.id,sum(l.qty)::float8 AS qty,max(l.i->>'unit') AS unit,"+sums+" FROM "+sold+"GROUP BY 1,2 ORDER BY amount DESC,1 LIMIT 200", sp.from, sp.to, sp.cur)
	list("lists", "SELECT coalesce((SELECT name FROM price_lists x WHERE x.id=l.list_id),CASE WHEN l.product_id IS NULL THEN 'Own lines' ELSE 'Normal prices' END) AS name,"+sums+" FROM "+sold+"GROUP BY 1 ORDER BY amount DESC", sp.from, sp.to, sp.cur)
	list("people", "SELECT coalesce((SELECT name FROM users u WHERE u.id=l.owner_id),'Nobody') AS name,"+sums+" FROM "+sold+"GROUP BY 1 ORDER BY amount DESC LIMIT 50", sp.from, sp.to, sp.cur)
	list("series", "SELECT to_char(g,'YYYY-MM-DD') AS t,(SELECT coalesce(sum(l.net),0)::float8 FROM "+sold+"WHERE (l.at AT TIME ZONE $4)::date=g::date) AS amount FROM generate_series(($1::timestamptz AT TIME ZONE $4)::date,(($2::timestamptz-interval '1 second') AT TIME ZONE $4)::date,'1 day') g", sp.from, sp.to, sp.cur, sp.tz)
}
