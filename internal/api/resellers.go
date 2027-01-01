package api

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/mail"
	"github.com/jackc/pgx/v5"
)

// The pages of resellers, and those on which the platform looks after them.

// sumsOf adds what was sold and what it cost, from reseller_costs k.
const sumsOf = "coalesce(sum(k.sold),0)::float8 AS sold,coalesce(sum(k.amount),0)::float8 AS cost"

// maySell refuses a plan that a reseller does not have or has no price for.
func (s *Server) maySell(ctx context.Context, seller, plan int64) error {
	var may, priced bool
	err := s.DB.Sys.QueryRow(ctx, "SELECT r.plan_ids='{}' AND p.public OR p.id=ANY(r.plan_ids),EXISTS(SELECT 1 FROM reseller_prices x WHERE x.company_id=r.company_id AND x.plan_id=p.id) FROM resellers r,plans p WHERE r.company_id=$1 AND p.id=$2", seller, plan).Scan(&may, &priced)
	if db.NotFound(err) || err == nil && !may {
		return badField("plan_id", "You cannot sell this plan.")
	}
	if err == nil && !priced {
		err = badField("plan_id", "Enter your prices for this plan first, under Prices.")
	}
	return err
}

// reportSpan reads the days of a report; without them it is this month.
func reportSpan(r *http.Request, today time.Time) (from, to time.Time, err error) {
	from, to = time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC), today
	q := r.URL.Query()
	if v := q.Get("from"); v != "" {
		if from, err = time.Parse("2006-01-02", v); err != nil {
			return from, to, badField("from", "Choose a day.")
		}
	}
	if v := q.Get("to"); v != "" {
		if to, err = time.Parse("2006-01-02", v); err != nil {
			return from, to, badField("to", "Choose a day.")
		}
	}
	if to.Before(from) || days(from, to) > 800 {
		return from, to, badField("to", "Choose at most two years.")
	}
	return
}

// resellerNumbers are the sums of one reseller for some days.
func (s *Server) resellerNumbers(ctx context.Context, seller int64, from, to time.Time, out M) (err error) {
	list := func(k, sql string) {
		if err == nil {
			out[k], err = db.List(ctx, s.DB.Sys, sql, seller, from, to)
		}
	}
	const at = " FROM reseller_costs k WHERE k.company_id=$1 AND k.day BETWEEN $2 AND $3"
	if out["sum"], err = db1(ctx, s, "SELECT "+sumsOf+at, seller, from, to); err != nil {
		return
	}
	list("kinds", "SELECT k.kind,"+sumsOf+at+" GROUP BY k.kind ORDER BY sum(k.sold) DESC")
	list("customers", "SELECT c.id,c.name,c.status,"+sumsOf+",coalesce(sum(k.sold) FILTER (WHERE k.kind IN ('plan','setup')),0)::float8 AS plans,coalesce(sum(k.sold) FILTER (WHERE k.kind='call'),0)::float8 AS calls FROM companies c LEFT JOIN reseller_costs k ON k.customer_id=c.id AND k.company_id=$1 AND k.day BETWEEN $2 AND $3 WHERE c.reseller_id=$1 OR k.company_id IS NOT NULL GROUP BY c.id ORDER BY sum(k.sold) DESC NULLS LAST,c.name")
	step, form := "day", "YYYY-MM-DD"
	if days(from, to) > 92 {
		step, form = "month", "YYYY-MM"
	}
	list("days", "SELECT to_char(d,'"+form+"') AS day,"+sumsOf+" FROM generate_series(date_trunc('"+step+"',$2::timestamp),$3::timestamp,interval '1 "+step+"') d LEFT JOIN reseller_costs k ON k.company_id=$1 AND date_trunc('"+step+"',k.day)=d AND k.day BETWEEN $2 AND $3 GROUP BY d ORDER BY d")
	out["by"] = step
	return
}

const resellerTerms = "r.active,r.plan_off::float8 AS plan_off,r.usage_off::float8 AS usage_off,r.number_off::float8 AS number_off,r.deck_id,(SELECT name FROM rate_decks d WHERE d.id=r.deck_id) AS deck,r.plan_ids,r.max_companies,r.may_enter"

func (s *Server) resellerRoutes() {
	s.partner("GET /overview", func(r *http.Request, id *Ident) (any, error) {
		ctx := r.Context()
		out, err := s.oneM(ctx, "SELECT "+resellerTerms+`,c.billing_on,c.balance::float8 AS balance,(c.balance+c.credit_limit)::float8 AS "left",c.billing_currency AS currency,r.deck_id IS NOT NULL OR c.price_deck_id IS NOT NULL AS has_calls,
			(SELECT count(*) FROM reseller_prices x WHERE x.company_id=c.id AND x.on_sale) AS priced,
			(SELECT count(*) FROM companies y WHERE y.reseller_id=c.id) AS companies,(SELECT count(*) FROM companies y WHERE y.reseller_id=c.id AND y.status='active') AS active,(SELECT count(*) FROM companies y WHERE y.reseller_id=c.id AND y.status='trial') AS trial,(SELECT count(*) FROM companies y WHERE y.reseller_id=c.id AND y.status='suspended') AS closed,
			(SELECT count(*) FROM prov_requests q WHERE q.reseller_id=c.id AND q.status='open') AS help,(SELECT coalesce(round(sum(amount),2),0)::float8 FROM reseller_items i WHERE i.company_id=c.id AND i.billed_id IS NULL) AS unbilled
			FROM resellers r JOIN companies c ON c.id=r.company_id WHERE c.id=$1`, id.Company)
		if err != nil {
			return nil, err
		}
		u, err := s.setup(ctx)
		if err != nil {
			return nil, err
		}
		if out["open"], err = db.List(ctx, s.DB.Sys, "SELECT currency,sum(total)::float8 AS sum,count(*) AS n,count(*) FILTER (WHERE due_on<platform_day()) AS late FROM invoices WHERE reseller_id=$1 AND status='open' GROUP BY currency", id.Company); err != nil {
			return nil, err
		}
		if out["low"], err = db.List(ctx, s.DB.Sys, "SELECT id,name,balance::float8 AS balance,low_balance::float8 AS low_balance,balance+credit_limit<=0 AS empty FROM companies WHERE reseller_id=$1 AND status<>'suspended' AND balance<=greatest(low_balance,0) AND EXISTS(SELECT 1 FROM ledger l WHERE l.company_id=companies.id) ORDER BY balance LIMIT 10", id.Company); err != nil {
			return nil, err
		}
		from := time.Date(u.today().Year(), u.today().Month(), 1, 0, 0, 0, 0, time.UTC)
		if err = s.resellerNumbers(ctx, id.Company, from.AddDate(0, -5, 0), u.today(), out); err != nil {
			return nil, err
		}
		out["month"], err = db1(ctx, s, "SELECT "+sumsOf+" FROM reseller_costs k WHERE k.company_id=$1 AND k.day>=$2", id.Company, from)
		return out, err
	})
	s.partner("GET /report", func(r *http.Request, id *Ident) (any, error) {
		u, err := s.setup(r.Context())
		if err != nil {
			return nil, err
		}
		from, to, err := reportSpan(r, u.today())
		if err != nil {
			return nil, err
		}
		out := M{"from": from, "to": to, "currency": s.balanceCur(r.Context(), id.Company)}
		return out, s.resellerNumbers(r.Context(), id.Company, from, to, out)
	})
	s.partner("GET /companies", func(r *http.Request, id *Ident) (any, error) {
		rows, err := db.List(r.Context(), s.DB.Sys, `SELECT c.id,c.name,c.status,c.lock_why,c.trial_ends_at,c.next_invoice,c.ends_on,coalesce(nullif(x.name,''),p.name) AS plan,c.cycle,c.max_users,c.balance::float8 AS balance,c.billing_currency AS currency,c.created_at,(SELECT count(*) FROM users u WHERE u.company_id=c.id AND u.status='active' AND u.client_id IS NULL) AS users,
			(SELECT max(last_login_at) FROM users u WHERE u.company_id=c.id) AS seen_at,(SELECT coalesce(sum(sold),0)::float8 FROM reseller_costs k WHERE k.customer_id=c.id AND k.company_id=$1 AND k.day>=date_trunc('month',platform_day())) AS sold,(SELECT coalesce(sum(amount),0)::float8 FROM reseller_costs k WHERE k.customer_id=c.id AND k.company_id=$1 AND k.day>=date_trunc('month',platform_day())) AS cost,
			EXISTS(SELECT 1 FROM invoices i WHERE i.company_id=c.id AND i.status='open' AND i.due_on<platform_day()) AS late
			FROM companies c LEFT JOIN plans p ON p.id=c.plan_id LEFT JOIN reseller_prices x ON x.company_id=$1 AND x.plan_id=p.id WHERE c.reseller_id=$1 AND ($2::text='' OR c.name ILIKE '%'||$2||'%') ORDER BY c.name`, id.Company, likeIn(r.URL.Query().Get("q")))
		if err != nil {
			return nil, err
		}
		plans, err := s.sellable(r.Context(), id.Company)
		return M{"rows": rows, "plans": plans}, err
	})
	s.partner("POST /companies", s.partnerCompany)
	s.partner("GET /companies/{id}", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		out, err := s.oneM(ctx, `SELECT c.id,c.name,c.slug,c.status,c.lock_why,c.timezone,c.modules,c.trial_ends_at,c.ends_on,c.next_invoice,c.cycle,c.plan_id,c.max_users,c.max_channels,c.balance::float8 AS balance,c.credit_limit::float8 AS credit_limit,c.low_balance::float8 AS low_balance,c.billing_currency AS currency,c.call_up::float8 AS call_up,c.own_price::float8 AS own_price,c.discount::float8 AS discount,c.discount_until,c.never_lock,
			c.bill_name,c.bill_address,c.bill_tax_id,c.bill_email,c.own_tax_rate::float8 AS own_tax_rate,c.created_at,r.may_enter,r.call_up::float8 AS usual_call_up FROM companies c JOIN resellers r ON r.company_id=c.reseller_id WHERE c.id=$1`, n)
		if err != nil {
			return nil, err
		}
		list := func(k, sql string, args ...any) {
			if err == nil {
				out[k], err = db.List(ctx, s.DB.Sys, sql, append([]any{n}, args...)...)
			}
		}
		list("people", "SELECT u.id,u.name,u.email,u.status,u.last_login_at,ro.name AS role FROM users u LEFT JOIN roles ro ON ro.id=u.role_id WHERE u.company_id=$1 AND u.client_id IS NULL ORDER BY u.status='active' DESC,u.name LIMIT 200")
		list("numbers", "SELECT n.id,n.number,n.label,"+inMoney("coalesce("+numRent+",0)*num_up($1)")+" AS rent FROM numbers n LEFT JOIN num_groups g ON g.id=n.group_id WHERE n.company_id=$1 ORDER BY n.number", out["currency"])
		list("use", "SELECT k.kind,"+sumsOf+" FROM reseller_costs k WHERE k.customer_id=$1 AND k.company_id=$2 AND k.day>platform_day()-30 GROUP BY k.kind ORDER BY sum(k.sold) DESC", id.Company)
		list("invoices", "SELECT id,number,kind,status,total::float8 AS total,currency,issued_on,due_on,status='open' AND due_on<platform_day() AS late FROM invoices WHERE company_id=$1 AND reseller_id=$2 ORDER BY id DESC LIMIT 50", id.Company)
		if err == nil {
			out["plans"], err = s.sellable(ctx, id.Company)
		}
		return out, err
	})
	s.partner("PATCH /companies/{id}", s.partnerChange)
	s.partner("POST /companies/{id}/open", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		c := *id
		c.desk = false
		if err = s.partnerIn(r.Context(), &c, n); err != nil {
			return nil, err
		}
		s.audit(r, &c, "opened_company", "companies", n, nil)
		return db1(r.Context(), s, "SELECT id,name FROM companies WHERE id=$1", n)
	})
	s.partner("GET /invoices", func(r *http.Request, id *Ident) (any, error) {
		q := r.URL.Query()
		rows, err := db.List(r.Context(), s.DB.Sys, `SELECT i.id,i.company_id,i.code,i.number,i.kind,i.status,i.bill_name,i.bill_address,i.bill_email,i.plan,i.lines,i.from_on,i.to_on,i.issued_on,i.due_on,i.subtotal::float8 AS subtotal,i.tax::float8 AS tax,i.tax_name,i.tax_rate::float8 AS tax_rate,i.total::float8 AS total,i.currency,i.note,i.paid_at,i.paid_by,i.reference,i.sent_at,i.opened_at,i.status='open' AND i.due_on<platform_day() AS late,
			(SELECT p.id FROM payments p WHERE p.invoice_id=i.id AND p.status='check' LIMIT 1) AS paying FROM invoices i WHERE i.reseller_id=$1 AND ($2::text='' OR i.status=$2 OR $2='late' AND i.status='open' AND i.due_on<platform_day()) AND ($3::text='' OR i.number ILIKE '%'||$3||'%' OR i.bill_name ILIKE '%'||$3||'%' OR i.reference ILIKE '%'||$3||'%') AND ($4::bigint=0 OR i.company_id=$4) AND ($5::bigint=0 OR i.id=$5) ORDER BY i.id DESC LIMIT 500`,
			id.Company, q.Get("status"), likeIn(q.Get("q")), atoi(q.Get("company")), atoi(q.Get("id")))
		if err != nil {
			return nil, err
		}
		out, err := s.oneM(r.Context(), "SELECT count(*) FILTER (WHERE status='draft') AS draft,count(*) FILTER (WHERE status='open') AS open,count(*) FILTER (WHERE status='open' AND due_on<platform_day()) AS late,count(*) FILTER (WHERE status='paid') AS paid,(SELECT count(*) FROM pay_methods m WHERE m.company_id=$1 AND m.enabled) AS ways FROM invoices WHERE reseller_id=$1", id.Company)
		if err != nil {
			return nil, err
		}
		out["rows"], out["has_mail"] = rows, s.canMail(r.Context(), id.Company) || s.canMail(r.Context(), 0)
		out["companies"], err = db.List(r.Context(), s.DB.Sys, "SELECT id,name FROM companies WHERE reseller_id=$1 ORDER BY name", id.Company)
		return out, err
	})
	s.partner("GET /prices", func(r *http.Request, id *Ident) (any, error) {
		out, err := s.oneM(r.Context(), "SELECT "+resellerTerms+",r.call_up::float8 AS call_up,r.number_up::float8 AS number_up,c.billing_currency AS currency,coalesce((SELECT name FROM rate_decks d WHERE d.id=coalesce(r.deck_id,c.price_deck_id)),'') AS calls FROM resellers r JOIN companies c ON c.id=r.company_id WHERE r.company_id=$1", id.Company)
		if err != nil {
			return nil, err
		}
		out["rows"], err = db.List(r.Context(), s.DB.Sys, `SELECT p.id,p.name AS plan,p.currency,p.max_users,p.max_channels,p.modules,p.price_month::float8 AS list_month,p.price_year::float8 AS list_year,p.setup_fee::float8 AS list_setup,p.user_price::float8 AS list_user,p.channel_price::float8 AS list_channel,
			coalesce(x.name,'') AS name,coalesce(x.about,'') AS about,coalesce(x.price_month,p.price_month)::float8 AS price_month,coalesce(x.price_year,p.price_year)::float8 AS price_year,coalesce(x.setup_fee,p.setup_fee)::float8 AS setup_fee,coalesce(x.user_price,p.user_price)::float8 AS user_price,coalesce(x.channel_price,p.channel_price)::float8 AS channel_price,coalesce(x.on_sale,false) AS on_sale,x.plan_id IS NOT NULL AS priced,
			(SELECT count(*) FROM companies c WHERE c.reseller_id=$1 AND c.plan_id=p.id) AS companies FROM plans p JOIN resellers r ON r.company_id=$1 LEFT JOIN reseller_prices x ON x.company_id=$1 AND x.plan_id=p.id
			WHERE r.plan_ids='{}' AND p.public OR p.id=ANY(r.plan_ids) OR EXISTS(SELECT 1 FROM companies c WHERE c.reseller_id=$1 AND c.plan_id=p.id) ORDER BY p.position,p.price_month`, id.Company)
		return out, err
	})
	s.partner("PUT /prices", s.partnerPrices)
	s.partner("GET /settings", func(r *http.Request, id *Ident) (any, error) {
		ctx := r.Context()
		out, err := s.oneM(ctx, "SELECT legal_name,address,tax_id,email,phone,website,send_auto,number_format,next_number,due_days,ahead_days,tax_name,tax_rate::float8 AS tax_rate,tax_included,invoice_note,remind_days,lock_after,change_plan,change_seats,can_leave,topups,topup_min::float8 AS topup_min,own_help,help_email,help_intro,help_topics,(SELECT count(*) FROM pay_methods m WHERE m.company_id=$1 AND m.enabled) AS ways,(SELECT name FROM companies WHERE id=$1) AS name FROM resellers WHERE company_id=$1", id.Company)
		if err != nil {
			return nil, err
		}
		b := s.brand(ctx, id.Company)
		out["has_mail"], out["own_mail"], out["white"], out["panel"], out["today"] = s.canMail(ctx, 0), s.canMail(ctx, id.Company), b.White, s.panelSite(ctx, id.Company), time.Now()
		return out, nil
	})
	s.partner("PUT /settings", s.partnerSettings)
	s.platformResellers()
}

func (s *Server) balanceCur(ctx context.Context, company int64) (cur string) {
	s.DB.Sys.QueryRow(ctx, "SELECT billing_currency FROM companies WHERE id=$1", company).Scan(&cur)
	return
}

// sellable are the plans that a reseller can give to a company now.
func (s *Server) sellable(ctx context.Context, seller int64) ([]plan, error) {
	l, err := plansFor(ctx, s.DB.Sys, seller, 0, true)
	return slices.DeleteFunc(l, func(p plan) bool { return !p.Public }), err
}

func (s *Server) partnerCompany(r *http.Request, id *Ident) (any, error) {
	var in struct {
		NewCompany
		Cycle string `json:"cycle"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	if in.PlanID == nil {
		return nil, badField("plan_id", "Choose a plan.")
	}
	if err := s.maySell(ctx, id.Company, *in.PlanID); err != nil {
		return nil, err
	}
	if in.TrialDays < 0 || in.TrialDays > 90 {
		return nil, badField("trial_days", "Between 0 and 90 free days.")
	}
	var most, have int
	if err := s.DB.Sys.QueryRow(ctx, "SELECT max_companies,(SELECT count(*) FROM companies WHERE reseller_id=$1) FROM resellers WHERE company_id=$1", id.Company).Scan(&most, &have); err != nil {
		return nil, err
	}
	if most > 0 && have >= most {
		return nil, conflict(fmt.Sprintf("You have %d of the %d companies that were agreed. Ask the platform for more.", have, most))
	}
	c := in.NewCompany
	c.Modules, c.MaxUsers, c.MaxChannels, c.AdminPassword, c.Reseller = nil, 0, 0, "", id.Company
	if c.Slug == "" {
		slug, err := slugFor(ctx, s.DB.Sys, c.Name)
		if err != nil {
			return nil, err
		}
		c.Slug = slug
	}
	out, err := s.newCompany(r, id, c)
	if err != nil {
		return nil, err
	}
	n := out["id"].(int64)
	s.DB.Sys.Exec(ctx, "UPDATE companies SET cycle=$2 WHERE id=$1", n, map[bool]string{true: "year", false: "month"}[in.Cycle == "year"])
	if in.TrialDays == 0 { // the first period starts today
		q, err := s.choosePlan(ctx, n, planAsk{Plan: *in.PlanID, Cycle: in.Cycle}, id.Name, true)
		if err != nil {
			out["problem"] = explain(err).Message
		} else {
			out["invoice"] = q.Invoice
		}
	}
	s.billNow()
	return out, nil
}

// partnerChange changes what a reseller may decide about a customer.
func (s *Server) partnerChange(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	in := struct {
		Name     string   `json:"name"`
		Status   string   `json:"status"`
		Credit   float64  `json:"credit_limit"`
		Low      float64  `json:"low_balance"`
		CallUp   *float64 `json:"call_up"`
		Own      *float64 `json:"own_price"`
		Discount float64  `json:"discount"`
		Until    *string  `json:"discount_until"`
		Never    bool     `json:"never_lock"`
		BillName string   `json:"bill_name"`
		BillAddr string   `json:"bill_address"`
		BillTax  string   `json:"bill_tax_id"`
		BillMail string   `json:"bill_email"`
		TaxRate  *float64 `json:"own_tax_rate"`
		Trial    *string  `json:"trial_ends_at"`
	}{}
	ctx := r.Context()
	var was string
	if err = s.DB.Sys.QueryRow(ctx, "SELECT name,status,credit_limit::float8,low_balance::float8,call_up::float8,own_price::float8,discount::float8,discount_until::text,never_lock,bill_name,bill_address,bill_tax_id,bill_email,own_tax_rate::float8,trial_ends_at::date::text FROM companies WHERE id=$1", n).
		Scan(&in.Name, &in.Status, &in.Credit, &in.Low, &in.CallUp, &in.Own, &in.Discount, &in.Until, &in.Never, &in.BillName, &in.BillAddr, &in.BillTax, &in.BillMail, &in.TaxRate, &in.Trial); err != nil {
		return nil, err
	}
	was = in.Status
	if err = body(r, &in); err != nil {
		return nil, err
	}
	num := func(v *float64, lo, hi float64) bool { return v == nil || !math.IsNaN(*v) && *v >= lo && *v <= hi }
	date := func(v *string) bool {
		if v == nil || *v == "" {
			return true
		}
		_, err := time.Parse("2006-01-02", *v)
		return err == nil
	}
	in.Name = cutRunes(line(in.Name), 120)
	if in.BillMail = strings.TrimSpace(in.BillMail); in.BillMail != "" {
		if in.BillMail, err = mail.Address(in.BillMail); err != nil {
			return nil, badField("bill_email", "Enter one email address.")
		}
	}
	switch {
	case in.Name == "":
		return nil, badField("name", "Name is required.")
	case in.Status != was && in.Status != "active" && in.Status != "suspended":
		return nil, badField("status", "Choose open or closed.")
	case !num(&in.Credit, 0, 1e9):
		return nil, badField("credit_limit", "Enter 0 or more.")
	case !num(&in.Low, 0, 1e9):
		return nil, badField("low_balance", "Enter 0 or more.")
	case !num(in.CallUp, 0, 1000):
		return nil, badField("call_up", "Between 0 and 1,000 percent.")
	case !num(in.Own, 0, 1e9):
		return nil, badField("own_price", "Enter a price.")
	case !num(&in.Discount, 0, 100):
		return nil, badField("discount", "Between 0 and 100.")
	case !num(in.TaxRate, 0, 100):
		return nil, badField("own_tax_rate", "Between 0 and 100.")
	case !date(in.Until):
		return nil, badField("discount_until", "Choose a day.")
	case !date(in.Trial):
		return nil, badField("trial_ends_at", "Choose a day.")
	case len(in.BillName) > 200 || len(in.BillAddr) > 600 || len(in.BillTax) > 60:
		return nil, bad("One of the texts is too long.")
	}
	// A person decided, so the reason of the server does not count any more.
	_, err = s.DB.Sys.Exec(ctx, `UPDATE companies SET name=$2,status=$3,credit_limit=$4,low_balance=$5,call_up=$6,own_price=$7,discount=$8,discount_until=nullif($9,'')::date,never_lock=$10,bill_name=$11,bill_address=$12,bill_tax_id=$13,bill_email=$14,own_tax_rate=$15,
		trial_told=CASE WHEN trial_ends_at::date IS DISTINCT FROM nullif($16,'')::date THEN 1000 ELSE trial_told END,trial_ends_at=CASE WHEN trial_ends_at::date IS DISTINCT FROM nullif($16,'')::date AND status='trial' THEN nullif($16,'')::date ELSE trial_ends_at END,
		lock_why=CASE WHEN status<>$3 THEN '' ELSE lock_why END,locked_at=CASE WHEN status<>$3 THEN CASE WHEN $3='suspended' THEN now() END ELSE locked_at END,ends_on=CASE WHEN status<>$3 AND $3='active' AND ends_on<=platform_day() THEN NULL ELSE ends_on END WHERE id=$1`,
		n, in.Name, in.Status, in.Credit, in.Low, in.CallUp, in.Own, in.Discount, first(deref2(in.Until)), in.Never, strings.TrimSpace(in.BillName), strings.TrimSpace(in.BillAddr), strings.TrimSpace(in.BillTax), in.BillMail, in.TaxRate, first(deref2(in.Trial)))
	if err != nil {
		return nil, err
	}
	if in.Status == "suspended" && was != "suspended" && s.PBX != nil {
		s.PBX.EndCalls(n)
	}
	s.forget(n)
	s.brandChanged(n)
	s.billNow()
	s.audit(r, id, map[bool]string{true: "changed", false: map[string]string{"suspended": "closed", "active": "opened"}[in.Status]}[in.Status == was], "companies", n, M{"name": in.Name})
	return nil, nil
}

func deref2(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func (s *Server) partnerPrices(r *http.Request, id *Ident) (any, error) {
	var in struct {
		CallUp   float64 `json:"call_up"`
		NumberUp float64 `json:"number_up"`
		Rows     []struct {
			ID      int64   `json:"id"`
			Name    string  `json:"name"`
			About   string  `json:"about"`
			Month   float64 `json:"price_month"`
			Year    float64 `json:"price_year"`
			Setup   float64 `json:"setup_fee"`
			User    float64 `json:"user_price"`
			Channel float64 `json:"channel_price"`
			OnSale  bool    `json:"on_sale"`
			Priced  bool    `json:"priced"`
		} `json:"rows"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if !(in.CallUp >= 0 && in.CallUp <= 1000) {
		return nil, badField("call_up", "Between 0 and 1,000 percent.")
	}
	if !(in.NumberUp >= 0 && in.NumberUp <= 1000) {
		return nil, badField("number_up", "Between 0 and 1,000 percent.")
	}
	err := pgx.BeginFunc(r.Context(), s.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), "UPDATE resellers SET call_up=$2,number_up=$3 WHERE company_id=$1", id.Company, in.CallUp, in.NumberUp); err != nil {
			return err
		}
		for _, x := range in.Rows {
			if !x.Priced && !x.OnSale {
				continue
			}
			for _, v := range []float64{x.Month, x.Year, x.Setup, x.User, x.Channel} {
				if !(v >= 0 && v <= 1e9) {
					return badField("rows", "A price cannot be below 0.")
				}
			}
			t, err := tx.Exec(r.Context(), `INSERT INTO reseller_prices(company_id,plan_id,name,about,price_month,price_year,setup_fee,user_price,channel_price,on_sale) SELECT $1,p.id,$3,$4,$5,$6,$7,$8,$9,$10 FROM plans p JOIN resellers r ON r.company_id=$1 WHERE p.id=$2 AND (r.plan_ids='{}' AND p.public OR p.id=ANY(r.plan_ids) OR EXISTS(SELECT 1 FROM companies c WHERE c.reseller_id=$1 AND c.plan_id=p.id))
				ON CONFLICT (company_id,plan_id) DO UPDATE SET name=excluded.name,about=excluded.about,price_month=excluded.price_month,price_year=excluded.price_year,setup_fee=excluded.setup_fee,user_price=excluded.user_price,channel_price=excluded.channel_price,on_sale=excluded.on_sale`,
				id.Company, x.ID, cutRunes(line(x.Name), 80), cutRunes(line(x.About), 300), round2(x.Month), round2(x.Year), round2(x.Setup), round2(x.User), round2(x.Channel), x.OnSale)
			if err != nil {
				return err
			}
			if t.RowsAffected() == 0 {
				return badField("rows", "You cannot sell one of these plans any more. Load the page again.")
			}
		}
		return nil
	})
	if err == nil {
		s.audit(r, id, "changed", "reseller prices", id.Company, M{"call_up": in.CallUp, "number_up": in.NumberUp})
	}
	return nil, err
}

func (s *Server) partnerSettings(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	u, err := s.setupOf(ctx, s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	next := u.NextNumber
	in := struct {
		*platformSetup
		OwnHelp bool     `json:"own_help"`
		Mail    string   `json:"help_email"`
		Intro   string   `json:"help_intro"`
		Topics  []string `json:"help_topics"`
	}{platformSetup: u}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if err = u.check(next); err != nil {
		return nil, err
	}
	if in.Mail = strings.TrimSpace(in.Mail); in.Mail != "" && !goodMail(in.Mail) {
		return nil, badField("help_email", "Enter a valid email address.")
	}
	if in.Intro = strings.TrimSpace(clean(in.Intro)); len([]rune(in.Intro)) > 1000 {
		return nil, badField("help_intro", "At most 1,000 characters.")
	}
	topics := []string{}
	for _, t := range in.Topics {
		if t = cutRunes(line(t), 60); t != "" && !slices.Contains(topics, t) {
			topics = append(topics, t)
		}
	}
	if len(topics) > 30 {
		return nil, badField("help_topics", "At most 30 topics.")
	}
	_, err = s.DB.Sys.Exec(ctx, `UPDATE resellers SET legal_name=$2,address=$3,tax_id=$4,email=$5,phone=$6,website=$7,send_auto=$8,number_format=$9,next_number=greatest(next_number,$10),due_days=$11,ahead_days=$12,tax_name=$13,tax_rate=$14,tax_included=$15,invoice_note=$16,remind_days=$17,lock_after=$18,
		change_plan=$19,change_seats=$20,can_leave=$21,topups=$22,topup_min=$23,own_help=$24,help_email=$25,help_intro=$26,help_topics=$27 WHERE company_id=$1`, id.Company,
		strings.TrimSpace(u.LegalName), strings.TrimSpace(u.Address), strings.TrimSpace(u.TaxID), u.Email, strings.TrimSpace(u.Phone), strings.TrimSpace(u.Website), u.SendAuto, strings.TrimSpace(u.NumberFormat), u.NextNumber, u.DueDays, u.AheadDays, strings.TrimSpace(u.TaxName), u.TaxRate, u.TaxIncluded, u.InvoiceNote, u.RemindDays, u.LockAfter,
		u.ChangePlan, u.ChangeSeats, u.CanLeave, u.Topups, u.TopupMin, in.OwnHelp, in.Mail, in.Intro, topics)
	if err == nil {
		s.billNow()
		s.audit(r, id, "changed", "reseller settings", id.Company, nil)
	}
	return nil, err
}

// ── the platform looks after its resellers ──

func (s *Server) platformResellers() {
	h := s.handle
	h("GET /api/platform/resellers", "super", func(r *http.Request, _ *Ident) (any, error) {
		ctx := r.Context()
		u, err := s.setup(ctx)
		if err != nil {
			return nil, err
		}
		from, to, err := reportSpan(r, u.today())
		if err != nil {
			return nil, err
		}
		out := M{"from": from, "to": to}
		list := func(k, sql string, args ...any) {
			if err == nil {
				out[k], err = db.List(ctx, s.DB.Sys, sql, args...)
			}
		}
		const at = " FROM reseller_costs k WHERE k.day BETWEEN $1 AND $2"
		list("rows", "SELECT c.id,c.name,c.status,c.billing_on,c.balance::float8 AS balance,c.billing_currency AS currency,"+resellerTerms+`,(SELECT count(*) FROM companies y WHERE y.reseller_id=c.id) AS companies,(SELECT count(*) FROM companies y WHERE y.reseller_id=c.id AND y.status='active') AS paying,
			coalesce((SELECT sum(k.usd)`+at+` AND k.company_id=c.id),0)::float8 AS usd,(SELECT coalesce(round(sum(amount),2),0)::float8 FROM reseller_items i WHERE i.company_id=c.id AND i.billed_id IS NULL) AS unbilled,
			(SELECT coalesce(sum(total),0)::float8 FROM invoices i WHERE i.company_id=c.id AND i.status='open') AS owes,EXISTS(SELECT 1 FROM invoices i WHERE i.company_id=c.id AND i.status='open' AND i.due_on<platform_day()) AS late FROM resellers r JOIN companies c ON c.id=r.company_id ORDER BY r.active DESC,c.name`, from, to)
		list("kinds", "SELECT k.kind,sum(k.usd)::float8 AS usd"+at+" GROUP BY 1 ORDER BY 2 DESC", from, to)
		step, form := "day", "YYYY-MM-DD"
		if days(from, to) > 92 {
			step, form = "month", "YYYY-MM"
		}
		list("days", "SELECT to_char(d,'"+form+"') AS day,coalesce(sum(k.usd),0)::float8 AS usd FROM generate_series(date_trunc('"+step+"',$1::timestamp),$2::timestamp,interval '1 "+step+"') d LEFT JOIN reseller_costs k ON date_trunc('"+step+"',k.day)=d AND k.day BETWEEN $1 AND $2 GROUP BY d ORDER BY d", from, to)
		list("decks", "SELECT id,name,currency FROM rate_decks WHERE kind='price' ORDER BY name")
		list("plans", "SELECT id,name,public FROM plans ORDER BY position,price_month")
		list("others", "SELECT id,name FROM companies c WHERE reseller_id IS NULL AND NOT EXISTS(SELECT 1 FROM resellers r WHERE r.company_id=c.id) ORDER BY name")
		return out, err
	})
	h("GET /api/platform/resellers/{id}", "super", func(r *http.Request, _ *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		u, err := s.setup(ctx)
		if err != nil {
			return nil, err
		}
		from, to, err := reportSpan(r, u.today())
		if err != nil {
			return nil, err
		}
		out, err := s.oneM(ctx, "SELECT c.id,c.name,c.status,c.billing_on,c.balance::float8 AS balance,c.billing_currency AS currency,(SELECT name FROM rate_decks d WHERE d.id=c.price_deck_id) AS own_deck,"+resellerTerms+" FROM resellers r JOIN companies c ON c.id=r.company_id WHERE c.id=$1", n)
		if err != nil {
			return nil, err
		}
		if out["items"], err = db.List(ctx, s.DB.Sys, "SELECT customer,kind,what,month,days,round(amount,2)::float8 AS amount,currency FROM reseller_items WHERE company_id=$1 AND billed_id IS NULL ORDER BY month,customer,kind LIMIT 1000", n); err != nil {
			return nil, err
		}
		if out["invoices"], err = db.List(ctx, s.DB.Sys, "SELECT id,number,status,total::float8 AS total,currency,issued_on,due_on FROM invoices WHERE company_id=$1 AND kind='reseller' ORDER BY id DESC LIMIT 36", n); err != nil {
			return nil, err
		}
		return out, s.resellerNumbers(ctx, n, from, to, out)
	})
	h("POST /api/platform/resellers", "super", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			Company int64 `json:"company_id"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		ctx := r.Context()
		var seller *int64
		var name string
		if s.DB.Sys.QueryRow(ctx, "SELECT reseller_id,name FROM companies WHERE id=$1", in.Company).Scan(&seller, &name) != nil {
			return nil, badField("company_id", "Choose a company.")
		}
		if seller != nil {
			return nil, badField("company_id", "This company is the customer of a reseller itself.")
		}
		if _, err := s.DB.Sys.Exec(ctx, "INSERT INTO resellers(company_id) VALUES($1) ON CONFLICT (company_id) DO UPDATE SET active=true", in.Company); err != nil {
			return nil, err
		}
		_, err := s.DB.Sys.Exec(ctx, "UPDATE companies SET modules=modules WHERE id=$1", in.Company)
		s.forget(in.Company)
		s.audit(r, id, "made a reseller", "companies", in.Company, M{"name": name})
		return M{"id": in.Company}, err
	})
	h("PUT /api/platform/resellers/{id}", "super", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Active    bool    `json:"active"`
			PlanOff   float64 `json:"plan_off"`
			UsageOff  float64 `json:"usage_off"`
			NumberOff float64 `json:"number_off"`
			Deck      *int64  `json:"deck_id"`
			Plans     []int64 `json:"plan_ids"`
			Most      int     `json:"max_companies"`
			Enter     bool    `json:"may_enter"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		for k, v := range map[string]float64{"plan_off": in.PlanOff, "usage_off": in.UsageOff, "number_off": in.NumberOff} {
			if !(v >= 0 && v <= 100) {
				return nil, badField(k, "Between 0 and 100 percent.")
			}
		}
		if in.Most < 0 || in.Most > 1e6 {
			return nil, badField("max_companies", "Enter 0 for no limit.")
		}
		if in.Plans == nil {
			in.Plans = []int64{}
		}
		ctx := r.Context()
		var customers, wrong int
		var deck bool
		if err = s.DB.Sys.QueryRow(ctx, "SELECT (SELECT count(*) FROM companies WHERE reseller_id=$1),(SELECT count(*) FROM unnest($2::bigint[]) x WHERE NOT EXISTS(SELECT 1 FROM plans p WHERE p.id=x)),$3::bigint IS NULL OR EXISTS(SELECT 1 FROM rate_decks WHERE id=$3 AND kind='price')", n, in.Plans, in.Deck).Scan(&customers, &wrong, &deck); err != nil {
			return nil, err
		}
		if wrong > 0 {
			return nil, badField("plan_ids", "One of the plans does not exist any more.")
		}
		if !deck {
			return nil, badField("deck_id", "Choose a price list.")
		}
		if !in.Active && customers > 0 {
			return nil, conflict("This reseller has " + counted(customers, "customer") + ". Move them first.")
		}
		t, err := s.DB.Sys.Exec(ctx, "UPDATE resellers SET active=$2,plan_off=$3,usage_off=$4,number_off=$5,deck_id=$6,plan_ids=$7,max_companies=$8,may_enter=$9 WHERE company_id=$1", n, in.Active, in.PlanOff, in.UsageOff, in.NumberOff, in.Deck, in.Plans, in.Most, in.Enter)
		if err != nil {
			return nil, err
		}
		if t.RowsAffected() == 0 {
			return nil, notFound()
		}
		_, err = s.DB.Sys.Exec(ctx, "UPDATE companies SET modules=modules WHERE id=$1", n)
		s.forget(n)
		s.audit(r, id, "changed", "reseller terms", n, M{"plan_off": in.PlanOff, "usage_off": in.UsageOff, "number_off": in.NumberOff, "active": in.Active})
		return nil, err
	})
	h("POST /api/platform/companies/{id}/reseller", "super", s.moveCompany)
}

// moveCompany gives a company to a reseller, or takes it back to the platform.
func (s *Server) moveCompany(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Reseller int64 `json:"reseller_id"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	var was int64
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		var cur, name string
		var balance float64
		var sells bool
		if err := tx.QueryRow(ctx, "SELECT coalesce(reseller_id,0),name,billing_currency,balance::float8,EXISTS(SELECT 1 FROM resellers r WHERE r.company_id=c.id AND r.active) OR EXISTS(SELECT 1 FROM companies y WHERE y.reseller_id=c.id) FROM companies c WHERE id=$1 FOR UPDATE", n).Scan(&was, &name, &cur, &balance, &sells); err != nil {
			if db.NotFound(err) {
				return notFound()
			}
			return err
		}
		if in.Reseller == was {
			return nil
		}
		if in.Reseller != 0 {
			var theirs string
			if sells || in.Reseller == n {
				return badField("reseller_id", "A reseller cannot be the customer of a reseller.")
			}
			if tx.QueryRow(ctx, "SELECT c.billing_currency FROM companies c JOIN resellers r ON r.company_id=c.id AND r.active WHERE c.id=$1", in.Reseller).Scan(&theirs) != nil {
				return badField("reseller_id", "Choose a reseller.")
			}
			if theirs != cur && math.Abs(balance) >= 0.005 {
				return conflict(name + " has " + cash(balance, cur) + " on its balance, and this reseller counts in " + theirs + ". Bring the balance to 0 first.")
			}
		}
		// What a company allowed one provider does not count for the next one.
		if _, err := tx.Exec(ctx, "UPDATE prov_access SET state=CASE state WHEN 'live' THEN 'over' ELSE 'withdrawn' END,ended_at=now(),ended_name=$2 WHERE company_id=$1 AND state IN ('live','asked')", n, id.Name); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE prov_requests SET reseller_id=(SELECT r.company_id FROM resellers r WHERE r.company_id=$2 AND r.own_help),assigned_to=NULL WHERE company_id=$1 AND status<>'solved'", n, in.Reseller); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE companies SET reseller_id=nullif($2::bigint,0),resold_to=NULL,call_up=NULL,own_price=NULL,own_trunk_deck_id=CASE WHEN $2=0 THEN own_trunk_deck_id END WHERE id=$1", n, in.Reseller)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.sendHome(n)
	s.forget(n)
	s.brandChanged(n)
	s.billNow()
	s.audit(r, id, "moved", "companies", n, M{"from": was, "to": in.Reseller})
	return nil, nil
}
