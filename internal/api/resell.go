package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/jackc/pgx/v5"
)

// Resellers: a company that has companies of its own as customers. It gives them plans, calls and numbers at its own prices and writes its own
// invoices. The platform charges the reseller a wholesale price for all of it. This file is what the server does by itself; the pages of
// both sides stand in resellers.go.

const (
	sellPerm  = "reseller.manage"
	sellerMod = "reseller"
)

// sellerOf is the reseller of a company, or 0 when it belongs to the platform itself.
func (s *Server) sellerOf(ctx context.Context, company int64) (seller int64) {
	s.DB.Sys.QueryRow(ctx, "SELECT coalesce(reseller_id,0) FROM companies WHERE id=$1", company).Scan(&seller)
	return
}

// setupOf are the rules of whoever writes the invoices: the platform, or a reseller for its own customers.
func (s *Server) setupOf(ctx context.Context, q db.Querier, seller int64) (*platformSetup, error) {
	u, err := readSetup(ctx, q)
	if err == nil && seller != 0 {
		err = u.sellAs(ctx, q, seller)
	}
	return u, err
}

func (u *platformSetup) sellAs(ctx context.Context, q db.Querier, seller int64) error {
	u.Reseller, u.InvoicesOn = seller, true
	return q.QueryRow(ctx, `SELECT coalesce(nullif(legal_name,''),(SELECT name FROM companies c WHERE c.id=r.company_id)),address,tax_id,email,phone,website,send_auto,number_format,next_number,due_days,ahead_days,tax_name,tax_rate::float8,tax_included,invoice_note,remind_days,lock_after,change_plan,change_seats,can_leave,topups,topup_min::float8
		FROM resellers r WHERE company_id=$1`, seller).Scan(&u.LegalName, &u.Address, &u.TaxID, &u.Email, &u.Phone, &u.Website, &u.SendAuto, &u.NumberFormat, &u.NextNumber, &u.DueDays, &u.AheadDays, &u.TaxName, &u.TaxRate, &u.TaxIncluded, &u.InvoiceNote, &u.RemindDays, &u.LockAfter, &u.ChangePlan, &u.ChangeSeats, &u.CanLeave, &u.Topups, &u.TopupMin)
}

// sellerName is the name of whoever writes an invoice, when no legal name is set.
func (s *Server) sellerName(ctx context.Context, u *platformSetup) string {
	return s.brand(ctx, u.Reseller).Customer
}

// planFor is a plan with the name and the prices of the reseller.
func planFor(ctx context.Context, q db.Querier, seller, id int64) (*plan, error) {
	p, err := onePlan(ctx, q, id)
	if err != nil || seller == 0 {
		return p, err
	}
	l := []plan{*p}
	return &l[0], resold(ctx, q, seller, l)
}

// plansFor are the plans that a company can choose. With all, also those that are not offered.
func plansFor(ctx context.Context, q db.Querier, seller, mine int64, all bool) ([]plan, error) {
	where := "p.public OR p.id=$1 OR $2"
	if seller != 0 {
		where = "$2::bool IS NOT NULL AND (p.id=$1 OR p.id IN (SELECT x.plan_id FROM reseller_prices x WHERE x.company_id=" + itoa(seller) + "))"
	}
	l, err := readPlans(ctx, q, where, mine, all)
	if err != nil || seller == 0 {
		return l, err
	}
	if err = resold(ctx, q, seller, l); err != nil {
		return nil, err
	}
	out := []plan{}
	for _, p := range l {
		if p.Public || p.ID == mine || all {
			out = append(out, p)
		}
	}
	return out, nil
}

// resold puts the prices of a reseller into plans. A plan that it does not sell keeps the usual price and is not offered.
func resold(ctx context.Context, q db.Querier, seller int64, l []plan) error {
	rows, err := q.Query(ctx, "SELECT x.plan_id,x.name,x.about,x.price_month::float8,x.price_year::float8,x.setup_fee::float8,x.user_price::float8,x.channel_price::float8,x.on_sale AND (r.plan_ids='{}' AND p.public OR p.id=ANY(r.plan_ids)) FROM reseller_prices x JOIN resellers r ON r.company_id=x.company_id JOIN plans p ON p.id=x.plan_id WHERE x.company_id=$1", seller)
	if err != nil {
		return err
	}
	defer rows.Close()
	for i := range l {
		l[i].Public = false
	}
	for rows.Next() {
		var id int64
		var x plan
		if err = rows.Scan(&id, &x.Name, &x.About, &x.Month, &x.Year, &x.Setup, &x.User, &x.Channel, &x.Public); err != nil {
			return err
		}
		for i := range l {
			if p := &l[i]; p.ID == id {
				p.Name, p.About, p.Month, p.Year, p.Setup, p.User, p.Channel, p.Public = first(x.Name, p.Name), first(x.About, p.About), x.Month, x.Year, x.Setup, x.User, x.Channel, x.Public
			}
		}
	}
	return rows.Err()
}

// ── telling people ──

func (s *Server) canMail(ctx context.Context, seller int64) bool {
	_, _, err := s.mailFrom(ctx, seller, true)
	return err == nil
}

// sellerMail writes to a company for its provider. A reseller without an own mail server writes through the one of the platform, with its name.
func (s *Server) sellerMail(ctx context.Context, seller int64, m outMail) error {
	if m.Company = seller; seller != 0 {
		err := s.mail(ctx, m)
		if !errors.Is(err, errNoMail) {
			return err
		}
		m.Company, m.FromName = 0, s.brand(ctx, seller).Customer
	}
	return s.mail(ctx, m)
}

// ourPath is the page of a reseller that shows the same as one of the platform.
func ourPath(seller int64, path string) string {
	if seller != 0 {
		return strings.Replace(path, "/platform/", "/partner/", 1)
	}
	return path
}

// tellSeller tells whoever writes the invoices about them: the owners of the platform, or the people of a reseller.
func (s *Server) tellSeller(ctx context.Context, seller int64, subject, text, path string) {
	if seller == 0 {
		s.tellOwner(ctx, subject, text, path)
		return
	}
	var box string
	s.DB.Sys.QueryRow(ctx, "SELECT email FROM resellers WHERE company_id=$1", seller).Scan(&box)
	path = ourPath(seller, path)
	for _, u := range s.withPerm(ctx, seller, sellPerm) {
		s.keep(ctx, note{Company: seller, User: u, Kind: "other", Text: subject, Path: path})
	}
	if box != "" {
		if err := s.mail(ctx, outMail{Kind: "platform", To: box, Subject: subject, Text: text, Button: "Open the panel", Link: s.Cfg.PublicURL + path}); err != nil && !errors.Is(err, errNoMail) {
			slog.Warn("email to a reseller", "err", err)
		}
	}
}

// tellProvider tells the one who asked, or everybody who helps, on the side that looks after a company.
func (s *Server) tellProvider(ctx context.Context, one *int64, seller, company int64, text, more, path string) {
	if seller == 0 {
		s.tellPlatform(ctx, one, company, text, more, path)
		return
	}
	var name, box string
	if s.DB.Sys.QueryRow(ctx, "SELECT c.name,r.help_email FROM companies c JOIN resellers r ON r.company_id=$2 WHERE c.id=$1", company, seller).Scan(&name, &box) != nil {
		return
	}
	text, path = name+" "+text, ourPath(seller, path)
	for _, u := range s.withPerm(ctx, seller, sellPerm) {
		if one == nil && box != "" { // the whole team reads its own mailbox
			s.Hub.ToUser(u, "notice", M{"text": text, "path": path})
		} else if one == nil || *one == u {
			s.tellOne(ctx, seller, u, text, more, "Open it", path)
		}
	}
	if one == nil && box != "" {
		s.helpMail(ctx, seller, box, 0, text, more, "Open it", path)
	}
}

// ── the look ──

// panelLook is what the people of a company see in the panel: its own brand if it may have one, that of its reseller, or that of the platform.
func (s *Server) panelLook(ctx context.Context, company int64) *look {
	if company != 0 {
		if b := s.brand(ctx, company); b.White {
			return b
		}
		if x := s.sellerOf(ctx, company); x != 0 {
			if b := s.brand(ctx, x); b.White {
				return b
			}
		}
	}
	return s.brand(ctx, 0)
}

// panelSite is the address at which the people of a company sign in.
func (s *Server) panelSite(ctx context.Context, company int64) string {
	return s.site(s.panelLook(ctx, company).Company)
}

// ── a reseller inside its customer ──

func (s *Server) partnerIn(ctx context.Context, id *Ident, company int64) error {
	var ok bool
	if s.DB.Sys.QueryRow(ctx, "SELECT r.may_enter FROM companies c JOIN resellers r ON r.company_id=c.reseller_id AND r.active WHERE c.id=$1 AND c.reseller_id=$2", company, id.Company).Scan(&ok) != nil {
		return notFound()
	}
	if !ok {
		return &Err{403, "need_access", "You may not open the accounts of your customers. Ask the platform.", ""}
	}
	id.Role = 0
	return s.letIn(ctx, id, company, id.Company)
}

// ── every minute: what resellers owe ──

// resellerTick charges resellers for the plans of their customers, day by day, and writes their invoices when a month is over.
func (s *Server) resellerTick(ctx context.Context, u *platformSetup) {
	today := u.today()
	rows, err := s.DB.Sys.Query(ctx, "SELECT id FROM companies WHERE reseller_id IS NOT NULL AND (resold_to IS NULL OR resold_to<=$1) ORDER BY id LIMIT 2000", today)
	if err != nil {
		slog.Error("resellers", "err", err)
		return
	}
	l, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, c := range l {
		if err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error { return resellDays(ctx, tx, c, today) }); err != nil && !db.NotFound(err) {
			slog.Error("plan of a reseller's customer", "company", c, "err", err)
		}
	}
	if !u.InvoicesOn {
		return
	}
	month := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	rows, err = s.DB.Sys.Query(ctx, "SELECT company_id FROM reseller_items WHERE billed_id IS NULL AND month<$1 GROUP BY company_id HAVING round(sum(amount),2)>0", month)
	if err != nil {
		slog.Error("resellers", "err", err)
		return
	}
	l, _ = pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, c := range l {
		if err = s.resellerInvoice(ctx, u, c, month); err != nil {
			slog.Error("invoice of a reseller", "company", c, "err", err)
		}
	}
}

// resellDays charges the days of one customer up to today. Only days on which it is active count.
func resellDays(ctx context.Context, tx pgx.Tx, company int64, today time.Time) error {
	x, err := readSub(ctx, tx, company, true)
	if err != nil || x.Reseller == 0 {
		return err
	}
	var from *time.Time
	var off float64
	var setUp bool
	if err = tx.QueryRow(ctx, "SELECT c.resold_to,r.plan_off::float8,EXISTS(SELECT 1 FROM reseller_costs k WHERE k.customer_id=c.id AND k.kind='setup') FROM companies c JOIN resellers r ON r.company_id=c.reseller_id WHERE c.id=$1", company).Scan(&from, &off, &setUp); err != nil {
		return err
	}
	if from == nil || from.Before(today.AddDate(0, 0, -62)) {
		from = &today
	}
	if x.plan != nil && x.Status == "active" {
		ours := *x
		if ours.plan, err = onePlan(ctx, tx, x.plan.ID); err != nil {
			return err
		}
		ours.Own, ours.Discount = nil, 0
		day := func(y *sub, d time.Time) float64 {
			to := after(d, y.Cycle, d.Day())
			return sumOf(y.lines(d, to)) / float64(max(1, days(d, to)))
		}
		for d := *from; !d.After(today); d = d.AddDate(0, 0, 1) {
			if err = pbx.Resell(ctx, tx, pbx.Sale{Customer: company, Kind: "plan", What: ours.plan.Name, Cost: day(&ours, d) * (1 - off/100), Sold: day(x, d), Currency: ours.plan.Currency, Day: d, Days: 1}); err != nil {
				return err
			}
		}
		if !setUp && (ours.plan.Setup > 0 || x.plan.Setup > 0) {
			if err = pbx.Resell(ctx, tx, pbx.Sale{Customer: company, Kind: "setup", What: ours.plan.Name, Cost: ours.plan.Setup * (1 - off/100), Sold: x.plan.Setup, Currency: ours.plan.Currency, Day: today}); err != nil {
				return err
			}
		}
	}
	next := today // a company that starts to pay today counts today
	if x.plan != nil && x.Status == "active" {
		next = today.AddDate(0, 0, 1)
	}
	_, err = tx.Exec(ctx, "UPDATE companies SET resold_to=greatest(resold_to,$2) WHERE id=$1", company, next)
	return err
}

// resellerInvoice writes what a reseller owes for the months before a day.
func (s *Server) resellerInvoice(ctx context.Context, u *platformSetup, company int64, month time.Time) error {
	type item struct {
		Customer, Kind, What string
		Month                time.Time
		Days                 int
		Amount               float64
		Currency             string
	}
	made := []int64{}
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		x, err := readSub(ctx, tx, company, true)
		if err != nil {
			return err
		}
		x.plan = nil
		rows, err := tx.Query(ctx, "SELECT customer,kind,what,month,days,round(amount,2)::float8,currency FROM reseller_items WHERE company_id=$1 AND billed_id IS NULL AND month<$2 ORDER BY currency,month,customer,kind,what", company, month)
		if err != nil {
			return err
		}
		l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[item])
		if err != nil {
			return err
		}
		for len(l) > 0 {
			cur, from := l[0].Currency, l[0].Month
			var lines []billLine
			n := 0
			for ; n < len(l) && l[n].Currency == cur; n++ {
				i := l[n]
				what := map[string]string{"plan": "plan " + i.What + ", " + counted(i.Days, "day"), "setup": "setup of the plan " + i.What, "number": "phone numbers", "call": "calls", "sms": "text messages", "ai": "AI"}[i.Kind]
				lines = append(lines, billLine{i.Customer + ": " + what + ", " + i.Month.Format("January 2006"), 1, i.Amount, i.Amount})
			}
			l = l[n:]
			id, err := makeInvoice(ctx, tx, u, x, newInvoice{Kind: "reseller", Lines: lines, From: &from, To: &month, By: "Every month", Currency: cur})
			if err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, "UPDATE reseller_items SET billed_id=$3 WHERE company_id=$1 AND billed_id IS NULL AND month<$2 AND currency=$4", company, month, id, cur); err != nil {
				return err
			}
			if !u.SendAuto {
				continue
			}
			if err = issue(ctx, tx, u, s.sellerName(ctx, u), id, u.today().AddDate(0, 0, u.DueDays)); err != nil {
				return err
			}
			made = append(made, id)
		}
		return nil
	})
	if err == nil {
		for _, n := range made {
			s.issued(ctx, n)
		}
	}
	return err
}

// ── both sides ──

// both is a page that the platform has for its companies, and a reseller for the companies it sells to.
func (s *Server) both(route string, fn handler) {
	method, path, _ := strings.Cut(route, " ")
	s.handle(method+" /api/platform"+path, "super", fn)
	s.partner(route, fn)
}

// partner is a page of resellers only. A company in the address has to be a customer of the reseller.
func (s *Server) partner(route string, fn handler) {
	method, path, _ := strings.Cut(route, " ")
	s.handle(method+" /api/partner"+path, sellPerm, func(r *http.Request, id *Ident) (any, error) {
		me := *id
		me.desk = true
		if strings.HasPrefix(path, "/companies/{id}") {
			n, err := pathID(r, "id")
			if err != nil {
				return nil, err
			}
			if s.sellerOf(r.Context(), n) != id.Company {
				return nil, notFound()
			}
		}
		return fn(r, &me)
	})
}

// helpSetup says who answers the questions of a company, and how.
func (s *Server) helpSetup(ctx context.Context, company int64) (seller int64, out M, err error) {
	if seller = s.sellerOf(ctx, company); seller != 0 {
		if out, err = s.oneM(ctx, "SELECT true AS help_on,help_email AS email,help_intro AS intro,help_topics AS topics FROM resellers WHERE company_id=$1 AND own_help", seller); err == nil || !db.NotFound(err) {
			return
		}
		seller = 0
	}
	out, err = s.provSetup(ctx)
	return
}
