package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// Customers of a company in order confirmation. Each has its own shops, API keys, webhooks, script, balance, report and sign-in.

func clientResources() {
	define(&Resource{Name: "clients", Label: "Customers", One: "customer", Table: "clients", View: "orders.view", Edit: "clients.edit", Search: []string{"name", "contact_name", "email", "phone"}, Order: "t.name", Empty: "Add a shop owner who sends you orders to confirm. Each gets their own connection, report and balance.",
		Extra: `(SELECT json_build_object('orders',count(*),'confirmed',count(*) FILTER (WHERE status='confirmed'),'open',count(*) FILTER (WHERE status IN ('pending','calling')),'held',count(*) FILTER (WHERE status='pending' AND hold='balance')) FROM orders o WHERE o.client_id=t.id AND o.created_at>now()-interval '30 days') AS stats, t.balance, (SELECT count(*) FROM stores s WHERE s.client_id=t.id) AS stores, (SELECT count(*) FROM users u WHERE u.client_id=t.id AND u.status='active') AS logins`,
		Fields: append([]Field{f("name", "Business name", "text").R().L(), f("contact_name", "Contact person", "text").L(), f("email", "Email", "email"), f("phone", "Phone", "phone"),
			f("template_id", "Call script", "ref").To("robocall_templates").L().H("Empty: your default script."), f("caller_id", "Caller ID", "phone").H("Empty: the caller ID of the script."), f("status", "Status", "enum").E("active", "paused").D("active").L().H("paused: orders still arrive, but nobody is called."),
			f("notes", "Notes", "long"), f("billing_on", "Charge calls to a balance", "bool").D(false).H("When the balance is used up, orders of this customer wait until you add money.")}, func() []Field {
			fs := rateFields(false)
			for i := range fs {
				fs[i] = fs[i].When("billing_on=true")
				fs[i].List = false
			}
			return append(fs, f("low_balance", "Warn below", "num").D(0).B(0, 1e9).When("billing_on=true"))
		}()...),
		Done: func(h *hook) error {
			if h.Vals["status"] != nil || h.Vals["template_id"] != nil {
				h.S.DB.Sys.Exec(h.R.Context(), "UPDATE orders SET next_attempt_at=least(next_attempt_at,now()+interval '10 seconds') WHERE client_id=$1 AND status='pending' AND attempts=0 AND hold<>''", h.Row)
			}
			return nil
		}})
	add := func(res string, fs ...Field) { resources[res].Fields = append(resources[res].Fields, fs...) }
	client := f("client_id", "Customer", "ref").To("clients")
	add("stores", client.L().H("The customer this shop belongs to. Empty: your own shop."))
	add("api_keys", client.O().H("With a customer, the key can only send and read that customer's orders."))
	add("webhooks", client.H("With a customer, only results of that customer's orders are sent."))
	add("orders", client.RO().L(), f("hold", "Waiting for", "text").RO())
	resources["users"].Where = "t.client_id IS NULL"
	kb := resources["api_keys"].Before
	resources["api_keys"].Before = func(h *hook) error {
		var has bool
		if h.New {
			has = h.str("client_id") != ""
		} else {
			h.Tx.QueryRow(h.R.Context(), "SELECT client_id IS NOT NULL FROM api_keys WHERE id=$1", h.Row).Scan(&has)
		}
		if v, ok := h.Vals["scopes"].(string); ok && has && v != `["orders"]` {
			return badField("scopes", "A key of a customer can only have “orders”.")
		}
		return kb(h)
	}
	// People who work with orders may set up keys and webhooks for a customer without seeing the company's own.
}

func (s *Server) clientMoney(r *http.Request, id *Ident) (any, error) {
	n, err := s.clientOf(r, id)
	if err != nil {
		return nil, err
	}
	return s.book(r, id, id.Company, n)
}

// clientOf checks that the customer in the path belongs to this company.
func (s *Server) clientOf(r *http.Request, id *Ident) (int64, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return 0, err
	}
	var ok bool
	if s.DB.Sys.QueryRow(r.Context(), "SELECT true FROM clients WHERE id=$1 AND company_id=$2", n, id.Company).Scan(&ok); !ok {
		return 0, notFound()
	}
	return n, nil
}

// clientLogin makes a sign-in for a customer. They see their own orders, report, connection and balance, nothing else.
func (s *Server) clientLogin(r *http.Request, id *Ident) (any, error) {
	n, err := s.clientOf(r, id)
	if err != nil {
		return nil, err
	}
	var in struct{ Name, Email string }
	if err = body(r, &in); err != nil {
		return nil, err
	}
	in.Email = strings.TrimSpace(in.Email)
	if !strings.Contains(in.Email, "@") || strings.ContainsAny(in.Email, " ,;") {
		return nil, badField("email", "Enter a valid email address.")
	}
	if strings.TrimSpace(in.Name) == "" {
		in.Name = in.Email
	}
	var many int
	if s.DB.Sys.QueryRow(r.Context(), "SELECT count(*) FROM users WHERE client_id=$1", n).Scan(&many); many >= 20 {
		return nil, conflict("A customer can have at most 20 sign-ins.")
	}
	pw := secure.Token(9)
	var uid int64
	if err = s.DB.Sys.QueryRow(r.Context(), "INSERT INTO users(company_id,client_id,name,email,password_hash,must_change_password) VALUES($1,$2,$3,$4,$5,true) RETURNING id", id.Company, n, in.Name, in.Email, secure.HashPassword(pw)).Scan(&uid); err != nil {
		return nil, err
	}
	s.audit(r, id, "created", "customer sign-in", uid, M{"email": in.Email, "customer": n})
	return M{"id": uid, "email": in.Email, "password": pw}, nil
}

func (s *Server) clientLoginDelete(r *http.Request, id *Ident) (any, error) {
	n, err := s.clientOf(r, id)
	if err != nil {
		return nil, err
	}
	u, err := pathID(r, "user")
	if err != nil {
		return nil, err
	}
	s.dropUser(r.Context(), u)
	tag, err := s.DB.Sys.Exec(r.Context(), "DELETE FROM users WHERE id=$1 AND client_id=$2", u, n)
	if err == nil && tag.RowsAffected() == 0 {
		err = notFound()
	}
	s.audit(r, id, "deleted", "customer sign-in", u, M{"customer": n})
	return nil, err
}

func (s *Server) clientPage(r *http.Request, id *Ident) (any, error) {
	n, err := s.clientOf(r, id)
	if err != nil {
		return nil, err
	}
	return s.clientView(r, id, n)
}

// clientView is everything about one customer, for the company and for the customer's own portal.
func (s *Server) clientView(r *http.Request, id *Ident, n int64) (any, error) {
	ctx, sp, out := r.Context(), s.span(r, id), M{}
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		one := func(key, sql string, a ...any) {
			if err == nil {
				out[key], err = db.One(ctx, tx, sql, a...)
			}
		}
		list := func(key, sql string, a ...any) {
			if err == nil {
				out[key], err = db.List(ctx, tx, sql, a...)
			}
		}
		one("client", "SELECT id,name,contact_name,email,phone,status,billing_on,balance::float8,per_minute::float8,connect_fee::float8,first_block,next_block,low_balance::float8 FROM clients WHERE id=$1", n)
		orderReport(out, sp, one, list, n)
		list("stores", "SELECT id,name,platform,base_url,public_id,enabled,last_event_at,webhook_secret_enc<>'' AS signed FROM stores WHERE client_id=$1 ORDER BY id", n)
		list("keys", "SELECT id,name,prefix,last_used_at,created_at FROM api_keys WHERE client_id=$1 AND revoked_at IS NULL ORDER BY id", n)
		list("webhooks", "SELECT id,name,url,events,enabled FROM webhooks WHERE client_id=$1 ORDER BY id", n)
		list("logins", "SELECT id,name,email,last_login_at FROM users WHERE client_id=$1 ORDER BY id", n)
		list("ledger", ledgerCols+"WHERE client_id=$1 ORDER BY id DESC LIMIT 100", n)
		one("usage", "SELECT count(*) AS calls,coalesce(sum(client_billed_seconds),0) AS billed,coalesce(sum(client_price),0)::float8 AS price FROM call_charges WHERE client_id=$1 AND status='done' AND started_at>=$2 AND started_at<$3", n, sp.from, sp.to)
		return
	})
	return out, err
}

const orderSums = "count(*) AS orders,count(*) FILTER (WHERE status='confirmed') AS confirmed,count(*) FILTER (WHERE status='cancelled') AS cancelled,count(*) FILTER (WHERE status IN ('pending','calling')) AS open,count(*) FILTER (WHERE status='no_answer') AS no_answer,count(*) FILTER (WHERE status IN ('agent','change_requested')) AS people,count(*) FILTER (WHERE status='review') AS review,count(*) FILTER (WHERE status='failed') AS failed,count(*) FILTER (WHERE status='pending' AND hold='balance') AS held,coalesce(sum(amount) FILTER (WHERE status='confirmed'),0)::float8 AS confirmed_amount,coalesce(sum(amount) FILTER (WHERE status='cancelled'),0)::float8 AS cancelled_amount,round(coalesce(avg(attempts) FILTER (WHERE status IN ('confirmed','cancelled')),0),1) AS tries"

// orderReport fills the numbers for all orders, or for one customer.
func orderReport(out M, sp span, one, list func(key, sql string, a ...any), client int64) {
	fm := map[string]string{"hour": "YYYY-MM-DD HH24:00", "day": "YYYY-MM-DD"}[sp.step]
	const w = " AND ($3::bigint=0 OR client_id=$3) "
	one("totals", "SELECT "+orderSums+" FROM orders WHERE kind='order' AND created_at>=$1 AND created_at<$2"+w, sp.from, sp.to, client)
	list("series", "SELECT to_char(g,'"+fm+"') AS t,count(o.id) FILTER (WHERE status='confirmed') AS confirmed,count(o.id) FILTER (WHERE status='cancelled') AS cancelled,count(o.id) FILTER (WHERE status NOT IN ('confirmed','cancelled')) AS other FROM generate_series($1::timestamptz AT TIME ZONE $4,($2::timestamptz AT TIME ZONE $4)-interval '1 minute',interval '1 "+sp.step+"') g LEFT JOIN orders o ON o.kind='order' AND o.created_at>=(g AT TIME ZONE $4) AND o.created_at<((g+interval '1 "+sp.step+"') AT TIME ZONE $4)"+w+"GROUP BY g ORDER BY g", sp.from, sp.to, client, sp.tz)
}

func (s *Server) portal(r *http.Request, id *Ident) (any, error) {
	return s.clientView(r, id, id.Client)
}

func (s *Server) portalOrders(r *http.Request, id *Ident) (any, error) {
	q := r.URL.Query()
	page := max(1, min(100000, atoi(q.Get("page"))))
	out := M{}
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		var rows json.RawMessage
		var total int
		const w = " FROM orders WHERE client_id=$1 AND kind='order' AND ($2='' OR status=$2) AND ($3='' OR number ILIKE '%'||$3||'%' OR customer_name ILIKE '%'||$3||'%' OR phone LIKE '%'||$3||'%') "
		a := []any{id.Client, q.Get("status"), strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q.Get("q"))}
		if err = tx.QueryRow(r.Context(), "SELECT count(*)"+w, a...).Scan(&total); err != nil {
			return
		}
		rows, err = db.List(r.Context(), tx, "SELECT id,external_id,number,customer_name,phone,amount::float8,currency,status,attempts,hold,decided_at,created_at"+w+fmt.Sprintf("ORDER BY created_at DESC,id DESC LIMIT 50 OFFSET %d", (page-1)*50), a...)
		out["rows"], out["total"] = rows, total
		return
	})
	return out, err
}

type clientStore struct {
	Name     string
	Platform string
	BaseURL  string `json:"base_url"`
	Secret   string `json:"webhook_secret"`
	Creds    string `json:"credentials"`
}

// connect gives a customer one more way to send orders. It is used by the company and by the customer.
func (s *Server) connect(r *http.Request, id *Ident, client int64) (any, error) {
	var in struct {
		Kind string `json:"kind"` // store key webhook
		clientStore
		URL string `json:"url"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.Name = first(in.Name, map[string]string{"store": "Shop", "key": "API key", "webhook": "Results"}[in.Kind])
	if len(in.Name) > 100 || len(in.Creds) > 2000 || len(in.Secret) > 500 {
		return nil, bad("The text is too long.")
	}
	out := M{}
	var n int64
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		var many int
		if err := tx.QueryRow(ctx, "SELECT (SELECT count(*) FROM stores WHERE client_id=$1)+(SELECT count(*) FROM api_keys WHERE client_id=$1 AND revoked_at IS NULL)+(SELECT count(*) FROM webhooks WHERE client_id=$1)", client).Scan(&many); err != nil {
			return err
		}
		if many >= 60 {
			return conflict("There are too many connections. Remove one first.")
		}
		switch in.Kind {
		case "store":
			if in.Platform != "shopify" && in.Platform != "woocommerce" && in.Platform != "custom" {
				return badField("platform", "Choose the shop system.")
			}
			if err := httpURL("base_url", in.BaseURL); err != nil {
				return err
			}
			if in.Secret == "" {
				in.Secret = secure.Token(24)
				out["webhook_secret"] = in.Secret
			}
			creds := ""
			if in.Creds != "" {
				creds = s.Box.Seal(in.Creds)
			}
			var pub string
			err := tx.QueryRow(ctx, "INSERT INTO stores(company_id,client_id,platform,name,base_url,webhook_secret_enc,credentials_enc,only_cod) VALUES($1,$2,$3,$4,$5,$6,$7,$3<>'custom') RETURNING id,public_id", id.Company, client, in.Platform, in.Name, in.BaseURL, s.Box.Seal(in.Secret), creds).Scan(&n, &pub)
			out["public_id"] = pub
			return err
		case "key":
			k := "sy_" + secure.Token(30)
			out["key"] = k
			return tx.QueryRow(ctx, "INSERT INTO api_keys(company_id,client_id,name,scopes,prefix,key_hash) VALUES($1,$2,$3,'{orders}',$4,$5) RETURNING id", id.Company, client, in.Name, k[:9], secure.SHA(k)).Scan(&n)
		case "webhook":
			if in.URL == "" {
				return badField("url", "Enter the address that gets the results.")
			}
			if err := httpURL("url", in.URL); err != nil {
				return err
			}
			sec := "whsec_" + secure.Token(24)
			out["secret"] = sec
			return tx.QueryRow(ctx, "INSERT INTO webhooks(company_id,client_id,name,url,events,secret_enc) VALUES($1,$2,$3,$4,'{order.confirmed,order.cancelled,order.change_requested,order.agent,order.no_answer,order.failed}',$5) RETURNING id", id.Company, client, in.Name, in.URL, s.Box.Seal(sec)).Scan(&n)
		}
		return bad("Choose a store, a key or a webhook.")
	})
	if err != nil {
		return nil, err
	}
	out["id"] = n
	s.audit(r, id, "created", "customer "+in.Kind, n, M{"customer": client, "name": in.Name})
	return out, nil
}

func (s *Server) disconnect(r *http.Request, id *Ident, client int64) (any, error) {
	n, err := pathID(r, "item")
	if err != nil {
		return nil, err
	}
	sql := map[string]string{"store": "DELETE FROM stores WHERE id=$1 AND client_id=$2", "key": "UPDATE api_keys SET revoked_at=now() WHERE id=$1 AND client_id=$2 AND revoked_at IS NULL", "webhook": "DELETE FROM webhooks WHERE id=$1 AND client_id=$2"}[r.PathValue("kind")]
	if sql == "" {
		return nil, notFound()
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), sql, n, client)
		if err == nil && tag.RowsAffected() == 0 {
			err = notFound()
		}
		return err
	})
	if err == nil {
		s.audit(r, id, "deleted", "customer "+r.PathValue("kind"), n, M{"customer": client})
	}
	return nil, err
}

// ordersImport reads orders from a file, for customers without a shop system.
func (s *Server) ordersImport(r *http.Request, id *Ident) (any, error) {
	var in struct {
		CSV    string            `json:"csv"`
		Map    map[string]string `json:"map"`
		Client int64             `json:"client_id"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if id.Client != 0 {
		in.Client = id.Client
	}
	if in.Client != 0 {
		var ok bool
		if s.DB.Sys.QueryRow(r.Context(), "SELECT true FROM clients WHERE id=$1 AND company_id=$2", in.Client, id.Company).Scan(&ok); !ok {
			return nil, badField("client_id", "That customer does not exist.")
		}
	}
	if in.Map["id"] == "" || in.Map["phone"] == "" {
		return nil, badField("map", "Choose the columns with the order ID and the phone number.")
	}
	added, skipped, problems, row := 0, 0, []string{}, 1
	err := readCSV(in.CSV, func(get func(string) string, _ map[string]string) error {
		row++
		if row > 5001 {
			return badField("csv", "Import at most 5,000 orders at once.")
		}
		g := func(k string) string {
			if in.Map[k] == "" {
				return ""
			}
			return get(in.Map[k])
		}
		o := OrderIn{ID: g("id"), Number: g("number"), Customer: g("customer_name"), Phone: g("phone"), Amount: num(strings.ReplaceAll(g("amount"), ",", "")), Currency: g("currency"), Address: g("address")}
		if v := g("items"); v != "" {
			o.Items = []OrderItem{{v, 1, 0}}
		}
		_, fresh, err := s.intake(r.Context(), id.Company, 0, in.Client, o)
		if e, ok := err.(*Err); ok {
			skipped++
			if len(problems) < 10 {
				problems = append(problems, fmt.Sprintf("Row %d: %s", row, e.Message))
			}
			return nil
		}
		if err != nil {
			return err
		}
		if fresh {
			added++
		} else {
			skipped++
		}
		return nil
	})
	if err == nil {
		s.audit(r, id, "imported", "orders", 0, M{"added": added, "customer": in.Client})
	}
	return M{"added": added, "skipped": skipped, "problems": problems}, err
}

func (s *Server) clientRoutes() {
	h := s.handle
	h("GET /api/clients/{id}", "orders.view", s.clientPage)
	h("POST /api/clients/{id}/money", "clients.edit", s.clientMoney)
	h("POST /api/clients/{id}/logins", "clients.edit", s.clientLogin)
	h("DELETE /api/clients/{id}/logins/{user}", "clients.edit", s.clientLoginDelete)
	of := func(fn func(*http.Request, *Ident, int64) (any, error)) handler {
		return func(r *http.Request, id *Ident) (any, error) {
			n, err := s.clientOf(r, id)
			if err != nil {
				return nil, err
			}
			return fn(r, id, n)
		}
	}
	own := func(fn func(*http.Request, *Ident, int64) (any, error)) handler {
		return func(r *http.Request, id *Ident) (any, error) { return fn(r, id, id.Client) }
	}
	h("POST /api/clients/{id}/connect", "clients.edit", of(s.connect))
	h("DELETE /api/clients/{id}/connect/{kind}/{item}", "clients.edit", of(s.disconnect))
	h("POST /api/orders/import", "orders.edit", s.ordersImport)
	h("GET /api/portal", "client", s.portal)
	h("GET /api/portal/orders", "client", s.portalOrders)
	h("POST /api/portal/orders/import", "client", s.ordersImport)
	h("POST /api/portal/connect", "client", own(s.connect))
	h("DELETE /api/portal/connect/{kind}/{item}", "client", own(s.disconnect))
	h("POST /api/portal/orders/{id}/cancel", "client", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return nil, s.tenant(r, id, func(tx pgx.Tx) error {
			tag, err := tx.Exec(r.Context(), "UPDATE orders SET status='cancelled',decided_at=now() WHERE id=$1 AND client_id=$2 AND status IN ('pending','no_answer','failed','review')", n, id.Client)
			if err == nil && tag.RowsAffected() == 0 {
				err = conflict("This order can no longer be stopped.")
			}
			return err
		})
	})
}

func (s *Server) clientName(ctx context.Context, id int64) (n string) {
	s.DB.Sys.QueryRow(ctx, "SELECT name FROM clients WHERE id=$1", id).Scan(&n)
	return
}
