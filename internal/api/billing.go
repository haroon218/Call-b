package api

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/jackc/pgx/v5"
)

// Money of the platform: price lists, balances, and what is left between the provider's cost and the company's price.

var prefixRe = regexp.MustCompile(`^[0-9]{0,15}$`)

func rateFields(prefix bool) []Field {
	fs := []Field{}
	if prefix {
		fs = append(fs, f("deck_id", "Price list", "ref").To("rate_decks").R().O(), f("direction", "Calls", "enum").E("out", "in").D("out").L().H("out: calls to this number. in: calls that arrive on it."),
			f("prefix", "Number starts with", "text").L().H("Digits with the country code, for example 923. Empty: every other number. The longest match counts."), f("destination", "Destination", "text").L())
	}
	return append(fs, f("per_minute", "Price per minute", "num").D(0).B(0, 1e5).L(), f("connect_fee", "Fee per call", "num").D(0).B(0, 1e5).L(),
		f("first_block", "First block, s", "int").D(map[bool]int{true: 60, false: 30}[prefix]).B(1, 3600).L().H("Always charged in full once the call is answered."), f("next_block", "Next blocks, s", "int").D(map[bool]int{true: 60, false: 30}[prefix]).B(1, 3600).L().H("60 and 60 is per minute, 30 and 6 is half a minute and then every 6 seconds, 1 and 1 is per second."))
}

func billingResources() {
	define(&Resource{Name: "rate_decks", Label: "Price lists", One: "price list", Table: "rate_decks", Platform: true, Search: []string{"name"}, Order: "t.kind,t.name", Empty: "Add what your provider charges, then what your companies pay.",
		Extra:  "(SELECT count(*) FROM rates r WHERE r.deck_id=t.id) AS rates,(SELECT count(*) FROM companies c WHERE t.id IN (c.price_deck_id,c.order_deck_id,c.dialer_deck_id,c.own_trunk_deck_id)) AS companies,(SELECT count(*) FROM trunks x WHERE x.cost_deck_id=t.id) AS trunks",
		Fields: []Field{f("name", "Name", "text").R().L(), f("kind", "For", "enum").E("cost", "price").D("price").R().L().O().H("cost: what a provider charges you. price: what you charge a company."), f("currency", "Currency", "text").D("USD").R().L(), f("notes", "Notes", "long")},
		Before: func(h *hook) error {
			if v, ok := h.Vals["currency"].(string); ok {
				h.Vals["currency"] = strings.ToUpper(v)
				var known bool
				if h.Tx.QueryRow(h.R.Context(), "SELECT true FROM currencies WHERE code=$1", strings.ToUpper(v)).Scan(&known); !known {
					return badField("currency", "Add this currency and its exchange rate first.")
				}
				var used int
				h.Tx.QueryRow(h.R.Context(), "SELECT count(*) FROM companies c WHERE $1 IN (c.price_deck_id,c.order_deck_id,c.dialer_deck_id,c.own_trunk_deck_id) AND billing_currency<>$2", h.Row, strings.ToUpper(v)).Scan(&used)
				if used > 0 {
					return badField("currency", "Companies with another currency use this list.")
				}
			}
			return nil
		}})
	define(&Resource{Name: "rates", Label: "Prices", One: "price", Table: "rates", Platform: true, Search: []string{"prefix", "destination"}, Order: "t.direction DESC,t.prefix", Empty: "No prices yet. Add one, or import a CSV file from your provider.",
		Fields: rateFields(true), Before: func(h *hook) error {
			if v, ok := h.Vals["prefix"].(string); ok {
				v = strings.TrimPrefix(strings.ReplaceAll(v, " ", ""), "+")
				if !prefixRe.MatchString(v) {
					return badField("prefix", "Use digits only.")
				}
				h.Vals["prefix"] = v
			}
			return nil
		}})
	define(&Resource{Name: "currencies", Label: "Currencies", One: "currency", Table: "(SELECT ascii(substr(code,1,1))*1000000+ascii(substr(code,2,1))*1000+ascii(substr(code,3,1)) AS id,code AS name,per_base FROM currencies)", Platform: true, NoCreate: true, NoDelete: true, Order: "t.name",
		Fields: []Field{f("name", "Currency", "text").RO().L(), f("per_base", "Units for 1 USD", "num").RO().L()}})
	// The platform decides the money settings of a company.
	add := func(res string, fs ...Field) { resources[res].Fields = append(resources[res].Fields, fs...) }
	add("companies", f("billing_on", "Charge calls to a balance", "bool").L().H("Off: calls are free for the company and only your cost is recorded."), f("billing_currency", "Currency", "text"), f("balance", "Balance", "num").RO().L(),
		f("credit_limit", "May go below zero by", "num").B(0, 1e9), f("low_balance", "Warn below", "num").B(0, 1e9), f("price_deck_id", "Price list", "ref").To("rate_decks"), f("order_deck_id", "Other prices for order confirmation", "ref").To("rate_decks"),
		f("dialer_deck_id", "Other prices for the auto dialer", "ref").To("rate_decks"), f("own_trunk_deck_id", "Prices on the company's own trunks", "ref").To("rate_decks").H("Empty: calls over its own trunks are free."))
	add("shared_trunks", f("cost_deck_id", "What this provider charges", "ref").To("rate_decks").L())
	before := resources["companies"].Before
	resources["companies"].Before = func(h *hook) error {
		if err := before(h); err != nil {
			return err
		}
		ctx := h.R.Context()
		var cur string
		h.Tx.QueryRow(ctx, "SELECT billing_currency FROM companies WHERE id=$1", h.Row).Scan(&cur)
		if v := strings.ToUpper(h.str("billing_currency")); v != "" && v != cur {
			var known, used bool
			h.Tx.QueryRow(ctx, "SELECT exists(SELECT 1 FROM currencies WHERE code=$1),exists(SELECT 1 FROM ledger WHERE company_id=$2 AND client_id IS NULL)", v, h.Row).Scan(&known, &used)
			if !known {
				return badField("billing_currency", "Add this currency and its exchange rate first.")
			}
			if used {
				return badField("billing_currency", "The currency is fixed once the balance has been used.")
			}
			cur, h.Vals["billing_currency"] = v, v
		}
		for _, k := range []string{"price_deck_id", "order_deck_id", "dialer_deck_id", "own_trunk_deck_id"} {
			if v := h.str(k); v != "" {
				var kind, c string
				if h.Tx.QueryRow(ctx, "SELECT kind,currency FROM rate_decks WHERE id=$1::text::bigint", v).Scan(&kind, &c); kind != "price" {
					return badField(k, "This is a list of provider costs. Choose a price list for companies.")
				} else if c != cur {
					return badField(k, "This list is in "+c+", the company pays in "+cur+".")
				}
			}
		}
		return nil
	}
	tb := resources["shared_trunks"].Before
	resources["shared_trunks"].Before = func(h *hook) error {
		if v := h.str("cost_deck_id"); v != "" {
			var kind string
			if h.Tx.QueryRow(h.R.Context(), "SELECT kind FROM rate_decks WHERE id=$1::text::bigint", v).Scan(&kind); kind != "cost" {
				return badField("cost_deck_id", "Choose a list with provider costs.")
			}
		}
		return tb(h)
	}
}

func (s *Server) currencySave(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Code    string
		PerBase float64 `json:"per_base"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.Code = strings.ToUpper(strings.TrimSpace(in.Code))
	if !regexp.MustCompile(`^[A-Z]{3}$`).MatchString(in.Code) {
		return nil, badField("code", "Use the three letters of the currency, such as PKR.")
	}
	if in.PerBase <= 0 || in.PerBase > 1e9 || math.IsNaN(in.PerBase) {
		return nil, badField("per_base", "Enter how much one US dollar is worth.")
	}
	if in.Code == "USD" && in.PerBase != 1 {
		return nil, badField("per_base", "The US dollar is the base currency and stays 1.")
	}
	_, err := s.DB.Sys.Exec(r.Context(), "INSERT INTO currencies(code,per_base) VALUES($1,$2) ON CONFLICT (code) DO UPDATE SET per_base=excluded.per_base", in.Code, in.PerBase)
	s.audit(r, id, "changed", "currencies", in.Code, M{"per_base": in.PerBase})
	return nil, err
}

// ratesImport reads a provider's price list. Rows with the same prefix are replaced.
func (s *Server) ratesImport(r *http.Request, id *Ident) (any, error) {
	deck, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		CSV     string            `json:"csv"`
		Map     map[string]string `json:"map"`
		Replace bool              `json:"replace"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if in.Map["prefix"] == "" || in.Map["per_minute"] == "" {
		return nil, badField("map", "Choose the columns with the prefix and the price per minute.")
	}
	n, row := 0, 1
	err = pgx.BeginFunc(r.Context(), s.DB.Sys, func(tx pgx.Tx) error {
		var ok bool
		if tx.QueryRow(r.Context(), "SELECT true FROM rate_decks WHERE id=$1", deck).Scan(&ok); !ok {
			return notFound()
		}
		if in.Replace {
			if _, err := tx.Exec(r.Context(), "DELETE FROM rates WHERE deck_id=$1", deck); err != nil {
				return err
			}
		}
		return readCSV(in.CSV, func(get func(string) string, _ map[string]string) error {
			row++
			p := strings.TrimPrefix(strings.ReplaceAll(get(in.Map["prefix"]), " ", ""), "+")
			if p == "" && get(in.Map["per_minute"]) == "" {
				return nil
			}
			num := func(k string, def, lo, hi float64) (float64, error) {
				v := strings.TrimLeft(strings.TrimSpace(get(in.Map[k])), "$€£")
				if in.Map[k] == "" || v == "" {
					return def, nil
				}
				x, err := strconv.ParseFloat(v, 64)
				if err != nil || math.IsNaN(x) || x < lo || x > hi {
					return 0, badField("csv", fmt.Sprintf("Row %d: “%s” is not a valid number.", row, v))
				}
				return x, nil
			}
			if !prefixRe.MatchString(p) {
				return badField("csv", fmt.Sprintf("Row %d: “%s” is not a prefix.", row, p))
			}
			pm, e1 := num("per_minute", 0, 0, 1e5)
			fee, e2 := num("connect_fee", 0, 0, 1e5)
			a, e3 := num("first_block", 60, 1, 3600)
			b, e4 := num("next_block", 60, 1, 3600)
			for _, e := range []error{e1, e2, e3, e4} {
				if e != nil {
					return e
				}
			}
			dir := "out"
			if d := strings.ToLower(get(in.Map["direction"])); in.Map["direction"] != "" && strings.HasPrefix(d, "in") {
				dir = "in"
			}
			n++
			_, err := tx.Exec(r.Context(), "INSERT INTO rates(deck_id,direction,prefix,destination,per_minute,connect_fee,first_block,next_block) VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT (deck_id,direction,prefix) DO UPDATE SET destination=excluded.destination,per_minute=excluded.per_minute,connect_fee=excluded.connect_fee,first_block=excluded.first_block,next_block=excluded.next_block",
				deck, dir, p, get(in.Map["destination"]), pm, fee, int(a), int(b))
			return err
		})
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "imported", "rates", deck, M{"rows": n})
	return M{"rows": n}, nil
}

type moneyIn struct {
	Kind      string  `json:"kind"`
	Amount    float64 `json:"amount"`
	Reference string  `json:"reference"`
	Note      string  `json:"note"`
	Once      string  `json:"once"` // made by the form, so that a second click does not book twice
}

func (in *moneyIn) check() error {
	if in.Kind == "" {
		in.Kind = "topup"
	}
	in.Amount = math.Round(in.Amount*100) / 100
	switch {
	case in.Kind != "topup" && in.Kind != "refund" && in.Kind != "correction":
		return badField("kind", "Choose top-up, refund or correction.")
	case math.IsNaN(in.Amount) || in.Amount == 0 || math.Abs(in.Amount) > 1e9:
		return badField("amount", "Enter an amount.")
	case in.Kind != "correction" && in.Amount < 0:
		return badField("amount", "Use a correction to take money off.")
	case in.Kind == "correction" && strings.TrimSpace(in.Note) == "":
		return badField("note", "Write why the balance is corrected.")
	case len(in.Reference) > 200 || len(in.Note) > 1000:
		return bad("The text is too long.")
	}
	return nil
}

func (s *Server) book(r *http.Request, id *Ident, company, client int64) (any, error) {
	var in moneyIn
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if err := in.check(); err != nil {
		return nil, err
	}
	if in.Once != "" && !s.limits.ok("money:"+itoa(id.User)+":"+in.Once, 1, 10*time.Minute) {
		return nil, conflict("This payment has been booked already.")
	}
	var bal float64
	err := pgx.BeginFunc(r.Context(), s.DB.Sys, func(tx pgx.Tx) (err error) {
		bal, err = pbx.Post(r.Context(), tx, pbx.Entry{Company: company, Client: client, Kind: in.Kind, Amount: in.Amount, Reference: strings.TrimSpace(in.Reference), Note: strings.TrimSpace(in.Note), By: id.Name})
		if err != nil || bal <= 0 {
			return err
		}
		// Orders that waited for money are called right away.
		_, err = tx.Exec(r.Context(), "UPDATE orders SET next_attempt_at=now() WHERE company_id=$1 AND ($2::bigint=0 OR client_id=$2) AND status='pending' AND hold='balance'", company, client)
		return err
	})
	if err != nil {
		if in.Once != "" {
			s.limits.forgive("money:" + itoa(id.User) + ":" + in.Once)
		}
		return nil, err
	}
	s.audit(r, id, in.Kind, map[bool]string{true: "company balance", false: "customer balance"}[client == 0], max(client, map[bool]int64{true: company}[client == 0]), M{"amount": in.Amount, "balance": bal, "reference": in.Reference, "note": in.Note})
	s.Hub.ToPerm(company, "billing.view", "balance", M{})
	return M{"balance": bal}, nil
}

func (s *Server) companyMoney(r *http.Request, id *Ident) (any, error) {
	cid, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return s.book(r, id, cid, 0)
}

const ledgerCols = "SELECT l.id,l.kind,l.amount,l.balance,l.reference,l.note,l.user_name,l.created_at,l.charge_id FROM ledger l "

func (s *Server) companyLedger(r *http.Request, _ *Ident) (any, error) {
	cid, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	rows, err := db.List(r.Context(), s.DB.Sys, ledgerCols+"WHERE company_id=$1 AND client_id IS NULL AND ($2='' OR (kind<>'call')) ORDER BY id DESC LIMIT 200", cid, r.URL.Query().Get("money"))
	return M{"rows": rows}, err
}

// margin is the platform's own report: cost, price and what is left. Amounts are in US dollars at the exchange rate of the call.
func (s *Server) margin(r *http.Request, id *Ident) (any, error) {
	sp := s.span(r, id)
	ctx, out := r.Context(), M{"from": sp.from, "to": sp.to}
	company := atoi(r.URL.Query().Get("company"))
	const w = " WHERE x.status='done' AND x.started_at>=$1 AND x.started_at<$2 AND ($3::bigint=0 OR x.company_id=$3) "
	const sum = "count(*) AS calls,coalesce(sum(x.seconds),0) AS seconds,coalesce(sum(x.billed_seconds),0) AS billed,coalesce(sum(x.cost_base),0)::float8 AS cost,coalesce(sum(x.price_base) FILTER (WHERE c.billing_on),0)::float8 AS price,coalesce(sum(x.price_base) FILTER (WHERE c.billing_on),0)::float8-coalesce(sum(x.cost_base),0)::float8 AS profit"
	const from = " FROM call_charges x JOIN companies c ON c.id=x.company_id "
	var err error
	list := func(key, sql string) {
		if err == nil {
			out[key], err = db.List(ctx, s.DB.Sys, sql, sp.from, sp.to, company)
		}
	}
	if out["totals"], err = db1(ctx, s, "SELECT "+sum+",count(*) FILTER (WHERE NOT x.has_cost AND x.direction='out') AS no_cost,count(*) FILTER (WHERE NOT x.has_price AND x.direction='out') AS no_price"+from+w, sp.from, sp.to, company); err != nil {
		return nil, err
	}
	list("companies", "SELECT c.id,c.name,c.billing_on,c.billing_currency AS currency,c.balance::float8 AS balance,"+sum+from+w+"GROUP BY c.id ORDER BY profit DESC LIMIT 200")
	list("trunks", "SELECT t.id,coalesce(t.name,'Removed trunk') AS name,"+sum+from+"LEFT JOIN trunks t ON t.id=x.trunk_id"+w+"GROUP BY t.id,t.name ORDER BY cost DESC LIMIT 50")
	list("destinations", "SELECT CASE WHEN x.destination<>'' THEN x.destination WHEN x.prefix<>'' THEN '+'||x.prefix ELSE 'Other' END AS name,x.direction,"+sum+from+w+"GROUP BY 1,2 ORDER BY price DESC,cost DESC LIMIT 50")
	list("modules", "SELECT x.module AS name,"+sum+from+w+"GROUP BY 1 ORDER BY 2 DESC")
	list("days", "SELECT to_char(g,'YYYY-MM-DD') AS t,coalesce(sum(x.cost_base),0)::float8 AS cost,coalesce(sum(x.price_base) FILTER (WHERE c.billing_on),0)::float8 AS price FROM generate_series($1::timestamptz,$2::timestamptz-interval '1 minute',interval '1 day') g LEFT JOIN call_charges x ON x.status='done' AND x.started_at>=g AND x.started_at<g+interval '1 day' AND ($3::bigint=0 OR x.company_id=$3) LEFT JOIN companies c ON c.id=x.company_id GROUP BY g ORDER BY g")
	if err == nil {
		out["low"], err = db.List(ctx, s.DB.Sys, "SELECT id,name,balance::float8,credit_limit::float8,low_balance::float8,billing_currency AS currency,balance+credit_limit<=0 AS empty FROM companies WHERE billing_on AND status<>'suspended' AND (balance+credit_limit<=0 OR balance<low_balance) ORDER BY balance+credit_limit<=0 DESC,balance LIMIT 50")
	}
	return out, err
}

// rateTry shows what a call would cost and earn, block by block.
func (s *Server) rateTry(r *http.Request, _ *Ident) (any, error) {
	var in struct {
		Deck      int64
		Direction string
		Number    string
		Seconds   int
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	n := digitsOnly.ReplaceAllString(in.Number, "")
	if n == "" || in.Seconds < 1 || in.Seconds > 86400 {
		return nil, bad("Enter a number and a length in seconds.")
	}
	if in.Direction != "in" {
		in.Direction = "out"
	}
	rate, prefix, dest, cur, ok := pbx.FindRate(r.Context(), s.DB.Sys, in.Deck, in.Direction, n)
	if !ok {
		return M{"found": false}, nil
	}
	return M{"found": true, "prefix": prefix, "destination": dest, "currency": cur, "per_minute": rate.PerMinute, "connect_fee": rate.Fee, "first_block": rate.First, "next_block": rate.Next, "billed": rate.Billed(in.Seconds), "amount": rate.Amount(in.Seconds)}, nil
}

// billing is what a company sees of its own balance. Provider costs are never part of it.
func (s *Server) billing(r *http.Request, id *Ident) (any, error) {
	ctx, sp, out := r.Context(), s.span(r, id), M{}
	var err error
	if out["account"], err = db1(ctx, s, "SELECT billing_on,billing_currency AS currency,balance::float8,credit_limit::float8,low_balance::float8,balance+credit_limit<=0 AS empty,price_deck_id IS NOT NULL AS priced FROM companies WHERE id=$1", id.Company); err != nil {
		return nil, err
	}
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if out["modules"], err = db.List(ctx, tx, "SELECT module AS name,count(*) AS calls,sum(seconds) AS seconds,sum(billed_seconds) AS billed,sum(price)::float8 AS price FROM call_charges WHERE status='done' AND started_at>=$1 AND started_at<$2 GROUP BY 1 ORDER BY 5 DESC", sp.from, sp.to); err != nil {
			return
		}
		if out["destinations"], err = db.List(ctx, tx, "SELECT CASE WHEN destination<>'' THEN destination WHEN prefix<>'' THEN '+'||prefix ELSE 'Other' END AS name,direction,count(*) AS calls,sum(billed_seconds) AS billed,sum(price)::float8 AS price FROM call_charges WHERE status='done' AND started_at>=$1 AND started_at<$2 GROUP BY 1,2 ORDER BY 5 DESC LIMIT 30", sp.from, sp.to); err != nil {
			return
		}
		if out["days"], err = db.List(ctx, tx, "SELECT to_char(g,'YYYY-MM-DD') AS t,coalesce(sum(price) FILTER (WHERE module='calls'),0)::float8 AS calls,coalesce(sum(price) FILTER (WHERE module='orders'),0)::float8 AS orders,coalesce(sum(price) FILTER (WHERE module='dialer'),0)::float8 AS dialer FROM generate_series($1::timestamptz AT TIME ZONE $3,($2::timestamptz AT TIME ZONE $3)-interval '1 minute',interval '1 day') g LEFT JOIN call_charges x ON x.status='done' AND x.started_at>=(g AT TIME ZONE $3) AND x.started_at<((g+interval '1 day') AT TIME ZONE $3) GROUP BY g ORDER BY g", sp.from, sp.to, sp.tz); err != nil {
			return
		}
		out["payments"], err = db.List(ctx, tx, ledgerCols+"WHERE client_id IS NULL AND kind<>'call' ORDER BY id DESC LIMIT 100")
		return
	})
	if err != nil {
		return nil, err
	}
	out["rates"], err = db.List(ctx, s.DB.Sys, `SELECT x.use,r.direction,r.prefix,r.destination,r.per_minute::float8,r.connect_fee::float8,r.first_block,r.next_block FROM companies c CROSS JOIN LATERAL (VALUES ('All calls',c.price_deck_id),('Order confirmation',c.order_deck_id),('Auto dialer',c.dialer_deck_id),('Own trunks',c.own_trunk_deck_id)) x(use,deck) JOIN rates r ON r.deck_id=x.deck WHERE c.id=$1 ORDER BY 1,2 DESC,3 LIMIT 1000`, id.Company)
	return out, err
}

func (s *Server) charges(r *http.Request, id *Ident) (any, error) {
	q := r.URL.Query()
	page := max(1, min(100000, atoi(q.Get("page"))))
	out := M{}
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		var rows json.RawMessage
		var total int
		const w = " FROM call_charges x WHERE status='done' AND ($1='' OR module=$1) AND ($2='' OR number LIKE '%'||$2||'%') "
		a := []any{q.Get("module"), digitsOnly.ReplaceAllString(q.Get("q"), "")}
		if err = tx.QueryRow(r.Context(), "SELECT count(*)"+w, a...).Scan(&total); err != nil {
			return
		}
		rows, err = db.List(r.Context(), tx, "SELECT x.id,x.call_id,x.module,x.direction,x.number,x.destination,x.started_at,x.seconds,x.billed_seconds,x.per_minute::float8,x.connect_fee::float8,x.first_block,x.next_block,x.price::float8,x.currency"+w+fmt.Sprintf("ORDER BY id DESC LIMIT 50 OFFSET %d", (page-1)*50), a...)
		out["rows"], out["total"] = rows, total
		return
	})
	return out, err
}
