package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/jackc/pgx/v5"
)

// The number shop. The platform sorts its numbers into groups with a price, and a company takes one by itself. The rent is paid like
// everything else of that company: from its balance when it has one, otherwise on the invoice of its plan.

const buyPerm = "numbers.buy"

const numRent = "coalesce(n.own_rent,g.rent)"

// numOurs is what the platform gets of the rent: a reseller pays less, and puts its own share on top for its customers.
const numOurs = numRent + "*num_up(n.company_id)*num_share(n.company_id)"

// numFree are the numbers of the shop that company $1 can take.
const numFree = ` FROM numbers n JOIN num_groups g ON g.id=n.group_id LEFT JOIN trunks t ON t.id=n.trunk_id WHERE n.company_id IS NULL AND g.for_sale AND (n.rest_until IS NULL OR n.rest_until<=platform_day())
	AND (t.id IS NULL OR t.company_id IS NULL AND t.enabled AND (t.everyone OR EXISTS (SELECT 1 FROM trunk_companies y WHERE y.trunk_id=t.id AND y.company_id=$1)))
	AND NOT EXISTS (SELECT 1 FROM num_orders o WHERE o.number_id=n.id AND o.state='asked')`

// inMoney is a price of a group in the currency of parameter $2, or in its own when that is empty.
func inMoney(what string) string {
	return "round(" + what + "*coalesce((SELECT per_base FROM currencies WHERE code=$2),1)/coalesce((SELECT per_base FROM currencies WHERE code=g.currency),1),2)::float8"
}

// numPay is how a company pays for its numbers.
type numPay struct {
	How      string // balance, plan, invoice, or free when the platform writes no invoices
	Currency string
	Left     float64 // on the balance
	x        *sub
}

func howPaid(ctx context.Context, q db.Querier, u *platformSetup, company int64, lock bool) (p *numPay, err error) {
	p = &numPay{}
	var on bool
	if p.x, err = readSub(ctx, q, company, lock); err != nil {
		return
	}
	if err = q.QueryRow(ctx, "SELECT billing_on,billing_currency,(balance+credit_limit)::float8 FROM companies WHERE id=$1", company).Scan(&on, &p.Currency, &p.Left); err != nil {
		return
	}
	switch {
	case on:
		p.How = "balance"
	case !u.InvoicesOn:
		p.How = "free"
	case p.x.plan != nil && p.x.Next != nil:
		p.How, p.Currency = "plan", p.x.plan.Currency
	default:
		p.How = "invoice"
	}
	return
}

// monthsIn is how many months lie between two days: whole ones, and the days of the one that is not full.
func monthsIn(a, b time.Time) float64 {
	n, at := 0.0, a
	for {
		next := after(at, "month", a.Day())
		if next.After(b) {
			return n + float64(days(at, b))/float64(days(at, next))
		}
		n, at = n+1, next
	}
}

func lastDay(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// rentLines charges the numbers of a company up to a day and says what stands on the invoice.
func rentLines(ctx context.Context, tx pgx.Tx, company int64, cur string, to time.Time, by string) ([]billLine, error) {
	rows, err := tx.Query(ctx, "SELECT n.id,n.number,g.name,"+inMoney(numRent+"*num_up($1)")+",n.paid_to,n.ends_on FROM numbers n JOIN num_groups g ON g.id=n.group_id WHERE n.company_id=$1 AND "+numRent+">0 AND n.paid_to<$3 AND (n.ends_on IS NULL OR n.ends_on>n.paid_to) AND NOT EXISTS (SELECT 1 FROM companies c WHERE c.id=$1 AND c.billing_on) ORDER BY n.paid_to,n.number FOR UPDATE OF n", company, cur, to)
	if err != nil {
		return nil, err
	}
	type num struct {
		ID           int64
		Number, Kind string
		Rent         float64
		From         time.Time
		Ends         *time.Time
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[num])
	if err != nil {
		return nil, err
	}
	type key struct {
		from, to time.Time
		rent     float64
	}
	var keys []key
	sets := map[key][]string{}
	for _, n := range list {
		end := to
		if n.Ends != nil {
			end = lastDay(to, *n.Ends)
		}
		k := key{n.From, end, n.Rent}
		if sets[k] == nil {
			keys = append(keys, k)
		}
		sets[k] = append(sets[k], n.Number)
		if err = numPaid(ctx, tx, n.ID, company, round2(n.Rent*monthsIn(n.From, end)), cur, n.From, end, by); err != nil {
			return nil, err
		}
	}
	var out []billLine
	for _, k := range keys {
		l, price := sets[k], round2(k.rent*monthsIn(k.from, k.to))
		what := "Phone number " + l[0]
		if len(l) > 1 {
			what = fmt.Sprintf("%d phone numbers", len(l))
			if len(l) < 6 {
				what = "Phone numbers " + strings.Join(l, ", ")
			}
		}
		out = append(out, billLine{what + ", " + span2(k.from, k.to), float64(len(l)), price, round2(price * float64(len(l)))})
	}
	return out, nil
}

// numPaid notes that a number is paid up to a day.
func numPaid(ctx context.Context, tx pgx.Tx, number, company int64, amount float64, cur string, from, to time.Time, by string) error {
	_, err := tx.Exec(ctx, `WITH n AS (UPDATE numbers SET paid_to=$6 WHERE id=$1 RETURNING id,number,group_id)
		INSERT INTO num_log(company_id,number_id,number,group_name,what,amount,currency,usd,cost_usd,from_on,to_on,by) SELECT $2,n.id,n.number,coalesce(g.name,''),'paid',$3,$4,$3*num_share($2)/coalesce((SELECT per_base FROM currencies WHERE code=$4),1),
		coalesce(g.cost,0)*$8/coalesce((SELECT per_base FROM currencies WHERE code=g.currency),1),$5,$6,$7 FROM n LEFT JOIN num_groups g ON g.id=n.group_id`, number, company, amount, cur, from, to, by, monthsIn(from, to))
	if err != nil {
		return err
	}
	return resellNumber(ctx, tx, company, number, amount, cur, span2(from, to))
}

// resellNumber charges the reseller for a number of its customer.
func resellNumber(ctx context.Context, tx pgx.Tx, company, number int64, amount float64, cur, what string) error {
	var share float64
	var no string
	if err := tx.QueryRow(ctx, "SELECT num_share($1)::float8,(SELECT number FROM numbers WHERE id=$2)", company, number).Scan(&share, &no); err != nil {
		return err
	}
	return pbx.Resell(ctx, tx, pbx.Sale{Customer: company, Kind: "number", Cost: amount * share, Sold: amount, Currency: cur, Note: no + ", " + what})
}

func setBy(ctx context.Context, tx pgx.Tx, by string) error {
	_, err := tx.Exec(ctx, "SELECT set_config('sy.by',$1,true)", by)
	return err
}

// giveNumber moves a number of the shop to a company and charges the setup and the first time.
func (s *Server) giveNumber(ctx context.Context, tx pgx.Tx, u *platformSetup, company, number int64, label, by string) (invoice int64, err error) {
	p, err := howPaid(ctx, tx, u, company, true)
	if err != nil {
		return 0, err
	}
	var no string
	var setup, rent float64
	err = tx.QueryRow(ctx, "SELECT n.number,"+inMoney("g.setup*num_up($3)")+","+inMoney(numRent+"*num_up($3)")+" FROM numbers n JOIN num_groups g ON g.id=n.group_id WHERE n.id=$1 AND n.company_id IS NULL FOR UPDATE OF n", number, p.Currency, company).Scan(&no, &setup, &rent)
	if db.NotFound(err) {
		return 0, conflict("This number was just taken. Choose another one.")
	}
	if err != nil {
		return 0, err
	}
	today := u.today()
	if p.How == "balance" && setup+rent > 0 && p.Left < setup+rent {
		return 0, &Err{409, "balance", "The number costs " + cash(setup+rent, p.Currency) + " for the first month, and " + cash(math.Max(0, p.Left), p.Currency) + " is left on the balance. Top up first.", ""}
	}
	if err = setBy(ctx, tx, by); err != nil {
		return 0, err
	}
	if _, err = tx.Exec(ctx, "UPDATE numbers SET company_id=$2,label=$3 WHERE id=$1", number, company, label); err != nil {
		return 0, err
	}
	month := after(today, "month", today.Day())
	if p.How == "balance" {
		if setup > 0 {
			if _, err = pbx.Post(ctx, tx, pbx.Entry{Company: company, Kind: "number", Amount: -setup, Note: "Setup of " + no, By: by}); err != nil {
				return 0, err
			}
			if err = resellNumber(ctx, tx, company, number, setup, p.Currency, "setup"); err != nil {
				return 0, err
			}
		}
		if rent > 0 {
			if _, err = pbx.Post(ctx, tx, pbx.Entry{Company: company, Kind: "number", Amount: -rent, Note: no + ", " + span2(today, month), By: by}); err == nil {
				err = numPaid(ctx, tx, number, company, rent, p.Currency, today, month, by)
			}
		}
		return 0, err
	}
	if p.How == "free" {
		return 0, nil
	}
	to := month
	if p.How == "plan" && p.x.Next.After(today) {
		to = *p.x.Next
	}
	l, err := rentLines(ctx, tx, company, p.Currency, to, by)
	if err != nil {
		return 0, err
	}
	if setup > 0 {
		l = append(l, billLine{"Setup of " + no + ", once", 1, setup, setup})
	}
	if sumOf(l) <= 0 {
		return 0, nil
	}
	return s.numInvoice(ctx, tx, u, p, l, today, to, by)
}

func (s *Server) numInvoice(ctx context.Context, tx pgx.Tx, u *platformSetup, p *numPay, l []billLine, from, to time.Time, by string) (id int64, err error) {
	if id, err = makeInvoice(ctx, tx, u, p.x, newInvoice{Kind: "numbers", Lines: l, From: &from, To: &to, By: by, Currency: p.Currency}); err == nil {
		err = issue(ctx, tx, u, s.sellerName(ctx, u), id, u.today().AddDate(0, 0, u.DueDays))
	}
	return
}

// numberTick takes back what was given back, and charges the rent that does not stand on the invoice of a plan.
func (s *Server) numberTick(ctx context.Context) {
	u, err := s.setup(ctx)
	if err != nil {
		slog.Error("numbers", "err", err)
		return
	}
	today := u.today()
	pairs := func(sql string) (l [][2]int64) {
		rows, err := s.DB.Sys.Query(ctx, sql, today)
		if err != nil {
			slog.Error("numbers", "err", err)
			return nil
		}
		defer rows.Close()
		for rows.Next() {
			var x [2]int64
			if rows.Scan(&x[0], &x[1]) == nil {
				l = append(l, x)
			}
		}
		return
	}
	for _, x := range pairs("SELECT id,company_id FROM numbers WHERE ends_on<=$1 AND company_id IS NOT NULL") {
		err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
			if err := setBy(ctx, tx, "The end of the time"); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "UPDATE numbers SET company_id=NULL WHERE id=$1 AND ends_on<=$2", x[0], today)
			return err
		})
		if err != nil {
			slog.Error("give a number back", "number", x[0], "err", err)
		}
		s.changed("numbers", x[1])
	}
	const due = " FROM numbers n JOIN companies c ON c.id=n.company_id JOIN num_groups g ON g.id=n.group_id WHERE n.paid_to<=$1 AND " + numRent + ">0 AND c.status<>'suspended' AND (n.ends_on IS NULL OR n.ends_on>n.paid_to)"
	for _, x := range pairs("SELECT n.id,c.id" + due + " AND c.billing_on ORDER BY n.id LIMIT 2000") {
		if err := s.rentFromBalance(ctx, x[0], x[1], today); err != nil {
			slog.Error("rent of a number", "number", x[0], "err", err)
		}
	}
	if !u.InvoicesOn { // the customers of a reseller always pay from a balance
		return
	}
	for _, x := range pairs("SELECT DISTINCT c.id,0::bigint" + due + " AND NOT c.billing_on AND c.status='active' AND (c.plan_id IS NULL OR c.next_invoice IS NULL) LIMIT 500") {
		var id int64
		err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
			p, err := howPaid(ctx, tx, u, x[0], true)
			if err != nil || p.How != "invoice" {
				return err
			}
			to := after(today, "month", today.Day())
			l, err := rentLines(ctx, tx, x[0], p.Currency, to, "Every month")
			if err != nil || sumOf(l) <= 0 {
				return err
			}
			id, err = s.numInvoice(ctx, tx, u, p, l, today, to, "Every month")
			return err
		})
		if err != nil {
			slog.Error("invoice of numbers", "company", x[0], "err", err)
		} else if id != 0 {
			s.issued(ctx, id)
		}
	}
}

func (s *Server) rentFromBalance(ctx context.Context, number, company int64, today time.Time) error {
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		for range 24 {
			var no string
			var rent float64
			var from time.Time
			var ends *time.Time
			var day int
			var cur string
			if err := tx.QueryRow(ctx, "SELECT billing_currency FROM companies WHERE id=$1 AND billing_on FOR UPDATE", company).Scan(&cur); err != nil {
				return err
			}
			err := tx.QueryRow(ctx, "SELECT n.number,"+inMoney(numRent+"*num_up(n.company_id)")+",n.paid_to,n.ends_on,extract(day FROM coalesce(n.taken_on,n.paid_to))::int FROM numbers n JOIN num_groups g ON g.id=n.group_id WHERE n.id=$1 AND n.company_id=$3 AND n.paid_to<=$4 AND "+numRent+">0 AND (n.ends_on IS NULL OR n.ends_on>n.paid_to) FOR UPDATE OF n",
				number, cur, company, today).Scan(&no, &rent, &from, &ends, &day)
			if db.NotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			to, amount := after(from, "month", day), rent
			if ends != nil && ends.Before(to) {
				to, amount = *ends, round2(rent*monthsIn(from, *ends))
			}
			if _, err = pbx.Post(ctx, tx, pbx.Entry{Company: company, Kind: "number", Amount: -amount, Note: no + ", " + span2(from, to), By: "Every month"}); err != nil {
				return err
			}
			if err = numPaid(ctx, tx, number, company, amount, cur, from, to, "Every month"); err != nil {
				return err
			}
		}
		return nil
	})
	if db.NotFound(err) {
		return nil
	}
	if err == nil {
		s.Hub.ToPerm(company, "billing.view", "balance", M{})
	}
	return err
}

type takeIn struct {
	Label string  `json:"label"`
	Text  string  `json:"text"`
	Files []int64 `json:"files"`
}

func (s *Server) numberShop() {
	h := s.handle
	shopSetup := func(ctx context.Context) (on bool, most int, intro string, err error) {
		err = s.DB.Sys.QueryRow(ctx, "SELECT shop_on,max_numbers,intro FROM num_setup").Scan(&on, &most, &intro)
		return
	}
	h("GET /api/number-shop", "telephony.view", func(r *http.Request, id *Ident) (any, error) {
		ctx, q := r.Context(), r.URL.Query()
		on, most, intro, err := shopSetup(ctx)
		if err != nil {
			return nil, err
		}
		u, err := s.setupOf(ctx, s.DB.Sys, s.sellerOf(ctx, id.Company))
		if err != nil {
			return nil, err
		}
		p, err := howPaid(ctx, s.DB.Sys, u, id.Company, false)
		if err != nil {
			return nil, err
		}
		out := M{"on": on, "intro": intro, "most": most, "pay": p.How, "currency": p.Currency, "left": p.Left, "next": p.x.Next, "may": id.Can(buyPerm) && (id.guest == nil || id.guest.Level == "change"), "rows": []M{}, "total": 0}
		list := func(k, sql string, args ...any) {
			if err == nil {
				out[k], err = db.List(ctx, s.DB.Sys, sql, args...)
			}
		}
		if on {
			free := numFree + " AND ($2<>'' OR true)"
			list("places", "SELECT g.country,g.city,g.kind,count(*) AS n"+numFree+" GROUP BY 1,2,3 ORDER BY 1,2,3", id.Company)
			free += " AND ($3='' OR g.country=$3) AND ($4='' OR g.city=$4) AND ($5='' OR g.kind=$5) AND ($6='' OR n.number LIKE '%'||$6||'%')"
			args := []any{id.Company, p.Currency, q.Get("country"), q.Get("city"), q.Get("kind"), digitsOnly.ReplaceAllString(q.Get("q"), "")}
			page := max(0, min(atoi(q.Get("page")), 1000))
			list("rows", "SELECT n.id,n.number,g.name AS group_name,g.country,g.city,g.kind,g.check_first,g.papers,"+inMoney("g.setup*num_up($1)")+" AS setup,"+inMoney(numRent+"*num_up($1)")+" AS rent"+free+" ORDER BY g.position,"+numRent+",n.number LIMIT 30 OFFSET "+itoa(page*30), args...)
			if err == nil {
				var n int
				err = s.DB.Sys.QueryRow(ctx, "SELECT count(*)"+free, args...).Scan(&n)
				out["total"] = n
			}
		}
		list("mine", "SELECT n.id,n.number,n.label,coalesce(g.name,'') AS group_name,coalesce(g.city,'') AS city,coalesce(g.country,'') AS country,coalesce(g.kind,'') AS kind,"+inMoney("coalesce("+numRent+",0)*num_up($1)")+" AS rent,n.taken_on,n.paid_to,n.ends_on,n.dest_type FROM numbers n LEFT JOIN num_groups g ON g.id=n.group_id LEFT JOIN trunks t ON t.id=n.trunk_id WHERE n.company_id=$1 AND (n.group_id IS NOT NULL OR t.company_id IS NULL) ORDER BY n.number LIMIT 2000", id.Company, p.Currency)
		list("orders", "SELECT id,number,state,request_id,name,answer,at,decided_at FROM num_orders WHERE company_id=$1 AND (state='asked' OR at>now()-interval '30 days') ORDER BY state='asked' DESC,id DESC LIMIT 50", id.Company)
		list("log", "SELECT number,what,amount::float8 AS amount,currency,from_on,to_on,by,at FROM num_log WHERE company_id=$1 ORDER BY id DESC LIMIT 100", id.Company)
		return out, err
	})
	h("POST /api/number-shop/files", buyPerm, func(r *http.Request, id *Ident) (any, error) { return s.helpFileAdd(r, id, id.Company) })
	h("POST /api/number-shop/{id}/take", buyPerm, func(r *http.Request, id *Ident) (any, error) {
		ctx := r.Context()
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in takeIn
		if err = body(r, &in); err != nil {
			return nil, err
		}
		in.Label, in.Text = cutRunes(line(in.Label), 80), strings.TrimSpace(in.Text)
		if len([]rune(in.Text)) > 5000 || len(in.Files) > 10 {
			return nil, badField("text", "Use up to 5,000 letters and 10 files.")
		}
		on, most, _, err := shopSetup(ctx)
		if err != nil {
			return nil, err
		}
		if !on {
			return nil, conflict("Your provider does not offer numbers here.")
		}
		u, err := s.setupOf(ctx, s.DB.Sys, s.sellerOf(ctx, id.Company))
		if err != nil {
			return nil, err
		}
		var invoice, asked int64
		var no string
		err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
			var status string
			var has int
			if err := tx.QueryRow(ctx, "SELECT c.status,(SELECT count(*) FROM numbers n JOIN num_groups g ON g.id=n.group_id WHERE n.company_id=c.id)+(SELECT count(*) FROM num_orders o WHERE o.company_id=c.id AND o.state='asked') FROM companies c WHERE c.id=$1 FOR UPDATE OF c", id.Company).Scan(&status, &has); err != nil {
				return err
			}
			if most > 0 && has >= most {
				return conflict(fmt.Sprintf("You have %d of the %d numbers that you can take. Ask your provider for more.", has, most))
			}
			var check bool
			var papers, group string
			err := tx.QueryRow(ctx, "SELECT n.number,g.check_first,g.papers,g.name"+numFree+" AND n.id=$2 FOR UPDATE OF n", id.Company, n).Scan(&no, &check, &papers, &group)
			if db.NotFound(err) {
				return conflict("This number was just taken. Choose another one.")
			}
			if err != nil {
				return err
			}
			if p, err := howPaid(ctx, tx, u, id.Company, false); err != nil {
				return err
			} else if status == "trial" && p.How != "balance" {
				return conflict("Choose a plan first. Then you can take numbers.")
			}
			if !check {
				invoice, err = s.giveNumber(ctx, tx, u, id.Company, n, in.Label, id.Name)
				return err
			}
			if in.Text == "" && len(in.Files) == 0 {
				return badField("text", "Send what is asked for, or write why it is missing.")
			}
			if err = tx.QueryRow(ctx, "INSERT INTO prov_requests(company_id,user_id,name,topic,subject,page,seen_at) VALUES($1,$2,$3,'',$4,'/number-shop',now()) RETURNING id", id.Company, id.User, id.Name, "We would like the number "+no).Scan(&asked); err != nil {
				return err
			}
			if err = s.helpSay(ctx, tx, id, id.Company, asked, &helpIn{Text: first(in.Text, "The papers for the number are attached."), Files: in.Files}); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, "INSERT INTO num_orders(company_id,number_id,number,label,request_id,user_id,name) VALUES($1,$2,$3,$4,$5,$6,$7)", id.Company, n, no, in.Label, asked, id.User, id.Name)
			if dup(err) {
				err = conflict("This number was just taken. Choose another one.")
			}
			return err
		})
		if err != nil {
			return nil, err
		}
		s.audit(r, id, map[bool]string{true: "asked for", false: "took"}[asked != 0], "numbers", n, M{"number": no})
		s.changed("numbers", id.Company)
		if invoice != 0 {
			s.issued(ctx, invoice)
		}
		if asked != 0 {
			s.helpChanged(id.Company)
			s.tellPlatform(ctx, nil, id.Company, "would like the number "+no, id.Name+" wrote: "+in.Text, "/platform/help-requests/"+itoa(asked))
		}
		return M{"invoice": invoice, "request": asked}, nil
	})
	h("POST /api/number-shop/{id}/{do}", buyPerm, func(r *http.Request, id *Ident) (any, error) {
		ctx := r.Context()
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Now bool `json:"now"`
		}
		if r.ContentLength > 0 {
			if err = body(r, &in); err != nil {
				return nil, err
			}
		}
		u, err := s.setup(ctx)
		if err != nil {
			return nil, err
		}
		do := r.PathValue("do")
		var no string
		switch do {
		case "withdraw":
			if s.DB.Sys.QueryRow(ctx, "UPDATE num_orders SET state='withdrawn',decided_at=now(),decided_name=$3 WHERE id=$1 AND company_id=$2 AND state='asked' RETURNING number", n, id.Company, id.Name).Scan(&no) != nil {
				return nil, conflict("This was decided already.")
			}
		case "back", "keep":
			err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
				var paid, ends *time.Time
				err := tx.QueryRow(ctx, "SELECT n.number,n.paid_to,n.ends_on FROM numbers n LEFT JOIN trunks t ON t.id=n.trunk_id WHERE n.id=$1 AND n.company_id=$2 AND (n.group_id IS NOT NULL OR t.company_id IS NULL) FOR UPDATE OF n", n, id.Company).Scan(&no, &paid, &ends)
				if db.NotFound(err) {
					return notFound()
				}
				if err != nil {
					return err
				}
				if err = setBy(ctx, tx, id.Name); err != nil {
					return err
				}
				today := u.today()
				what, end := "ends", &today
				if do == "keep" {
					if ends == nil {
						return nil
					}
					what, end = "stays", nil
				} else if !in.Now && paid != nil && paid.After(today) {
					end = paid
				} else {
					_, err = tx.Exec(ctx, "UPDATE numbers SET company_id=NULL WHERE id=$1", n)
					return err
				}
				if _, err = tx.Exec(ctx, "UPDATE numbers SET ends_on=$2 WHERE id=$1", n, end); err == nil {
					_, err = tx.Exec(ctx, "INSERT INTO num_log(company_id,number_id,number,what,to_on,by) VALUES($1,$2,$3,$4,$5,$6)", id.Company, n, no, what, end, id.Name)
				}
				return err
			})
		default:
			err = notFound()
		}
		if err != nil {
			return nil, err
		}
		s.audit(r, id, map[string]string{"back": "gave back", "keep": "keeps", "withdraw": "took back the wish for"}[do], "numbers", n, M{"number": no})
		s.changed("numbers", id.Company)
		return nil, nil
	})

	// ── the platform ──
	h("GET /api/platform/number-shop", "super", func(r *http.Request, _ *Ident) (any, error) {
		out, err := s.oneM(r.Context(), "SELECT shop_on,rest_days,max_numbers,intro FROM num_setup")
		if err != nil {
			return nil, err
		}
		if out["groups"], err = db.List(r.Context(), s.DB.Sys, `SELECT g.id,g.name,g.country,g.city,g.kind,g.currency,g.setup::float8 AS setup,g.rent::float8 AS rent,g.cost::float8 AS cost,g.check_first,g.papers,g.for_sale,g.position,count(n.id) AS n,count(n.company_id) AS used,
			count(n.id) FILTER (WHERE n.company_id IS NULL AND n.rest_until>platform_day()) AS rest FROM num_groups g LEFT JOIN numbers n ON n.group_id=g.id GROUP BY g.id ORDER BY g.position,g.name`); err == nil {
			out["currencies"], err = db.List(r.Context(), s.DB.Sys, "SELECT code FROM currencies ORDER BY code")
		}
		return out, err
	})
	h("PUT /api/platform/number-shop", "super", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			On    bool   `json:"shop_on"`
			Rest  int    `json:"rest_days"`
			Most  int    `json:"max_numbers"`
			Intro string `json:"intro"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Rest < 0 || in.Rest > 365 {
			return nil, badField("rest_days", "Enter 0 to 365 days.")
		}
		if in.Most < 0 || in.Most > 100000 {
			return nil, badField("max_numbers", "Enter 0 for no limit, or up to 100,000.")
		}
		if in.Intro = strings.TrimSpace(in.Intro); len([]rune(in.Intro)) > 1000 {
			return nil, badField("intro", "Use up to 1,000 letters.")
		}
		_, err := s.DB.Sys.Exec(r.Context(), "UPDATE num_setup SET shop_on=$1,rest_days=$2,max_numbers=$3,intro=$4", in.On, in.Rest, in.Most, in.Intro)
		if err == nil {
			s.audit(r, id, "changed", "number shop", 0, M{"on": in.On})
		}
		return nil, err
	})
	h("POST /api/platform/number-groups", "super", s.numGroupSave)
	h("DELETE /api/platform/number-groups/{id}", "super", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var used int
		s.DB.Sys.QueryRow(r.Context(), "SELECT count(*) FROM numbers WHERE group_id=$1 AND company_id IS NOT NULL", n).Scan(&used)
		if used > 0 {
			return nil, conflict(fmt.Sprintf("Companies use %d of the numbers of this group and pay its price.", used) + " Move them to another group first, or take the group off the shop.")
		}
		if _, err = s.DB.Sys.Exec(r.Context(), "DELETE FROM num_groups WHERE id=$1", n); err == nil {
			s.audit(r, id, "deleted", "number group", n, nil)
		}
		return nil, err
	})
	h("POST /api/platform/numbers/group", "super", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			IDs   []int64         `json:"ids"`
			Group *int64          `json:"group_id"`
			Rent  json.RawMessage `json:"own_rent"` // left out: as it is; null: the price of the group
			Ready bool            `json:"ready"`    // back on the shop without waiting
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if len(in.IDs) == 0 {
			return nil, bad("Choose numbers.")
		}
		var rent *float64
		if len(in.Rent) > 0 {
			if json.Unmarshal(in.Rent, &rent) != nil || rent != nil && (*rent < 0 || *rent > 1e9 || math.IsNaN(*rent)) {
				return nil, badField("own_rent", "Enter a price.")
			}
		}
		var wrong int
		if s.DB.Sys.QueryRow(r.Context(), "SELECT count(*) FROM numbers n JOIN trunks t ON t.id=n.trunk_id WHERE n.id=ANY($1) AND t.company_id IS NOT NULL", in.IDs).Scan(&wrong); wrong > 0 {
			return nil, conflict("Numbers on the own line of a company cannot be sold.")
		}
		_, err := s.DB.Sys.Exec(r.Context(), "UPDATE numbers SET paid_to=CASE WHEN company_id IS NOT NULL AND group_id IS NULL AND $2::bigint IS NOT NULL THEN platform_day() ELSE paid_to END,group_id=$2,own_rent=CASE WHEN $3 THEN $4::numeric ELSE own_rent END,rest_until=CASE WHEN $5 THEN NULL ELSE rest_until END WHERE id=ANY($1)", in.IDs, in.Group, len(in.Rent) > 0, rent, in.Ready)
		if err == nil {
			s.audit(r, id, "priced", "numbers", 0, M{"ids": in.IDs, "group": in.Group})
		}
		return nil, err
	})
	h("GET /api/platform/help/{id}/number", "super", func(r *http.Request, _ *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		l, err := db.List(r.Context(), s.DB.Sys, "SELECT o.id,o.number,o.state,o.label,o.answer,o.decided_name,o.decided_at,g.name AS group_name,g.papers,g.currency,"+numRent+"::float8 AS rent FROM num_orders o LEFT JOIN numbers n ON n.id=o.number_id LEFT JOIN num_groups g ON g.id=n.group_id WHERE o.request_id=$1", n)
		return M{"rows": l}, err
	})
	h("POST /api/platform/number-orders/{id}/{do}", "super", s.numOrderDo)
	h("GET /api/platform/number-report", "super", func(r *http.Request, _ *Ident) (any, error) {
		ctx, out := r.Context(), M{}
		var err error
		list := func(k, sql string) {
			if err == nil {
				out[k], err = db.List(ctx, s.DB.Sys, sql)
			}
		}
		const in = "coalesce((SELECT per_base FROM currencies WHERE code=g.currency),1)"
		if out["now"], err = db1(ctx, s, "SELECT count(*) AS n,count(*) FILTER (WHERE n.company_id IS NOT NULL) AS used,count(*) FILTER (WHERE n.company_id IS NULL AND n.rest_until>platform_day()) AS rest,count(*) FILTER (WHERE n.ends_on IS NOT NULL) AS ending,round(coalesce(sum("+numOurs+"/"+in+") FILTER (WHERE n.company_id IS NOT NULL),0),2)::float8 AS rent,round(coalesce(sum(g.cost/"+in+"),0),2)::float8 AS cost FROM numbers n JOIN num_groups g ON g.id=n.group_id"); err != nil {
			return nil, err
		}
		list("months", `SELECT to_char(m,'YYYY-MM') AS t,(SELECT coalesce(sum(usd),0)::float8 FROM num_log WHERE what='paid' AND at>=m AND at<m+interval '1 month') AS paid,(SELECT count(*) FROM num_log WHERE what='taken' AND at>=m AND at<m+interval '1 month') AS taken,(SELECT count(*) FROM num_log WHERE what='back' AND at>=m AND at<m+interval '1 month') AS back
			FROM generate_series(date_trunc('month',now())-interval '11 months',date_trunc('month',now()),interval '1 month') m`)
		list("groups", "SELECT g.name,count(n.id) AS n,count(n.company_id) AS used,round(coalesce(sum("+numOurs+"/"+in+") FILTER (WHERE n.company_id IS NOT NULL),0),2)::float8 AS rent,round(coalesce(count(n.id)*g.cost/"+in+",0),2)::float8 AS cost FROM num_groups g LEFT JOIN numbers n ON n.group_id=g.id GROUP BY g.id ORDER BY rent DESC,g.name")
		list("companies", "SELECT c.id,c.name,count(*) AS n,round(sum("+numOurs+"/"+in+"),2)::float8 AS rent,round(sum(g.cost/"+in+"),2)::float8 AS cost FROM numbers n JOIN num_groups g ON g.id=n.group_id JOIN companies c ON c.id=n.company_id GROUP BY c.id ORDER BY rent DESC,c.name LIMIT 50")
		list("log", "SELECT l.number,l.what,l.amount::float8 AS amount,l.currency,l.by,l.at,c.name AS company,l.company_id FROM num_log l LEFT JOIN companies c ON c.id=l.company_id WHERE l.what<>'paid' ORDER BY l.id DESC LIMIT 40")
		return out, err
	})
}

var numKinds = []string{"local", "mobile", "national", "tollfree"}

func (s *Server) numGroupSave(r *http.Request, id *Ident) (any, error) {
	var in struct {
		ID       int64   `json:"id"`
		Name     string  `json:"name"`
		Country  string  `json:"country"`
		City     string  `json:"city"`
		Kind     string  `json:"kind"`
		Currency string  `json:"currency"`
		Setup    float64 `json:"setup"`
		Rent     float64 `json:"rent"`
		Cost     float64 `json:"cost"`
		Check    bool    `json:"check_first"`
		Papers   string  `json:"papers"`
		Sale     bool    `json:"for_sale"`
		Position int     `json:"position"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.Name, in.Country, in.City, in.Papers, in.Currency = cutRunes(line(in.Name), 80), cutRunes(line(in.Country), 60), cutRunes(line(in.City), 60), strings.TrimSpace(in.Papers), strings.ToUpper(strings.TrimSpace(in.Currency))
	if in.Name == "" {
		return nil, badField("name", "Enter a name.")
	}
	if in.Country == "" {
		return nil, badField("country", "Enter the country.")
	}
	if !slices.Contains(numKinds, in.Kind) {
		return nil, badField("kind", "Choose a kind.")
	}
	for k, v := range map[string]float64{"setup": in.Setup, "rent": in.Rent, "cost": in.Cost} {
		if math.IsNaN(v) || v < 0 || v > 1e9 {
			return nil, badField(k, "Enter a price of 0 or more.")
		}
	}
	if len([]rune(in.Papers)) > 2000 {
		return nil, badField("papers", "Use up to 2,000 letters.")
	}
	if in.Check && in.Papers == "" {
		return nil, badField("papers", "Write what the company has to send.")
	}
	var known bool
	if s.DB.Sys.QueryRow(r.Context(), "SELECT true FROM currencies WHERE code=$1", in.Currency).Scan(&known); !known {
		return nil, badField("currency", "Choose a currency that is set up under Currencies.")
	}
	args := []any{in.Name, in.Country, in.City, in.Kind, in.Currency, in.Setup, in.Rent, in.Cost, in.Check, in.Papers, in.Sale, in.Position}
	sql := "INSERT INTO num_groups(name,country,city,kind,currency,setup,rent,cost,check_first,papers,for_sale,position) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id"
	if in.ID != 0 {
		sql, args = "UPDATE num_groups SET name=$1,country=$2,city=$3,kind=$4,currency=$5,setup=$6,rent=$7,cost=$8,check_first=$9,papers=$10,for_sale=$11,position=$12 WHERE id=$13 RETURNING id", append(args, in.ID)
	}
	err := s.DB.Sys.QueryRow(r.Context(), sql, args...).Scan(&in.ID)
	if db.NotFound(err) {
		return nil, notFound()
	}
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "saved", "number group", in.ID, M{"name": in.Name, "rent": in.Rent})
	return M{"id": in.ID}, nil
}

// numOrderDo decides about a number for which papers had to be sent.
func (s *Server) numOrderDo(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Answer string `json:"answer"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	in.Answer = cutRunes(strings.TrimSpace(in.Answer), 2000)
	give := r.PathValue("do") == "give"
	if !give && r.PathValue("do") != "refuse" {
		return nil, notFound()
	}
	if !give && in.Answer == "" {
		return nil, badField("answer", "Write why, the company reads it.")
	}
	var company, invoice int64
	var number, request *int64
	var user *int64
	var no, label string
	say := ""
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, "UPDATE num_orders SET state=$2,answer=$3,decided_at=now(),decided_name=$4 WHERE id=$1 AND state='asked' RETURNING company_id,number_id,request_id,number,label,user_id", n, map[bool]string{true: "given", false: "refused"}[give], in.Answer, id.Name).Scan(&company, &number, &request, &no, &label, &user)
		if db.NotFound(err) {
			return conflict("This was decided already.")
		}
		if err != nil {
			return err
		}
		say = first(in.Answer, "The number "+no+" is yours now. Choose where its calls go under Numbers.")
		if give {
			if number == nil {
				return conflict("This number does not exist any more.")
			}
			u, err := s.setupOf(ctx, tx, s.sellerOf(ctx, company))
			if err != nil {
				return err
			}
			if invoice, err = s.giveNumber(ctx, tx, u, company, *number, label, id.Name); err != nil {
				return err
			}
		}
		if request == nil {
			return nil
		}
		if err = s.helpSay(ctx, tx, id, company, *request, &helpIn{Text: say}); err == nil {
			_, err = tx.Exec(ctx, "UPDATE prov_requests SET status='solved',solved_at=now(),changed_at=now(),answered_at=coalesce(answered_at,now()),assigned_to=coalesce(assigned_to,$2) WHERE id=$1", *request, id.User)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, map[bool]string{true: "gave", false: "refused"}[give], "numbers", deref(number), M{"number": no, "company": company})
	s.changed("numbers", company)
	s.helpChanged(company)
	if invoice != 0 {
		s.issued(ctx, invoice)
	}
	s.tellOne(ctx, company, deref(user), map[bool]string{true: "You have the number " + no, false: "You cannot have the number " + no}[give], say, "See your numbers", "/number-shop")
	return nil, nil
}
