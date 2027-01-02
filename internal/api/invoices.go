package api

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/jackc/pgx/v5"
)

// What a company pays the platform. A period of a plan is charged once, before it starts. The calls are paid from the balance instead;
// money for it can be added with an invoice too. An invoice that stays open closes the panel for all but the pages with which it is paid.

// platformSetup is the one row of platform_setup.
type platformSetup struct {
	LegalName    string   `json:"legal_name"`
	Address      string   `json:"address"`
	TaxID        string   `json:"tax_id"`
	Email        string   `json:"email"`
	Phone        string   `json:"phone"`
	Website      string   `json:"website"`
	Timezone     string   `json:"timezone"`
	InvoicesOn   bool     `json:"invoices_on"`
	SendAuto     bool     `json:"send_auto"`
	NumberFormat string   `json:"number_format"`
	NextNumber   int      `json:"next_number"`
	DueDays      int      `json:"due_days"`
	AheadDays    int      `json:"ahead_days"`
	TaxName      string   `json:"tax_name"`
	TaxRate      float64  `json:"tax_rate"`
	TaxIncluded  bool     `json:"tax_included"`
	InvoiceNote  string   `json:"invoice_note"`
	RemindDays   []int    `json:"remind_days"`
	LockAfter    int      `json:"lock_after"`
	TrialRemind  []int    `json:"trial_remind"`
	ChangePlan   bool     `json:"change_plan"`
	ChangeSeats  bool     `json:"change_seats"`
	CanLeave     bool     `json:"can_leave"`
	Topups       bool     `json:"topups"`
	TopupMin     float64  `json:"topup_min"`
	SignupOn     bool     `json:"signup_on"`
	Approve      bool     `json:"signup_approve"`
	SignupText   string   `json:"signup_text"`
	TermsURL     string   `json:"terms_url"`
	PrivacyURL   string   `json:"privacy_url"`
	SignupBlock  []string `json:"signup_block"`
	SignupTell   string   `json:"signup_tell"`
	PaysCalls    bool     `json:"signup_pays_calls"`
	SignupCredit float64  `json:"signup_credit"`
	SignupDeck   *int64   `json:"signup_deck_id"`
	Reseller     int64    `json:"-" db:"-"` // who writes the invoices: 0 is the platform
}

const setupList = `legal_name,address,tax_id,email,phone,website,timezone,invoices_on,send_auto,number_format,next_number,due_days,ahead_days,tax_name,tax_rate::float8,tax_included,invoice_note,remind_days,lock_after,trial_remind,
	change_plan,change_seats,can_leave,topups,topup_min::float8,signup_on,signup_approve,signup_text,terms_url,privacy_url,signup_block,signup_tell,signup_pays_calls,signup_credit::float8,signup_deck_id`

func readSetup(ctx context.Context, q db.Querier) (*platformSetup, error) {
	rows, err := q.Query(ctx, "SELECT "+setupList+" FROM platform_setup")
	if err != nil {
		return nil, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToAddrOfStructByPos[platformSetup])
}

func (s *Server) setup(ctx context.Context) (*platformSetup, error) { return readSetup(ctx, s.DB.Sys) }

// today is the date where the platform is.
func (u *platformSetup) today() time.Time {
	loc, err := time.LoadLocation(u.Timezone)
	if err != nil {
		loc = time.UTC
	}
	y, m, d := time.Now().In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

func dateText(t time.Time) string { return t.Format("2 January 2006") }

func span2(a, b time.Time) string { // the last day is included
	b = b.AddDate(0, 0, -1)
	if a.Year() == b.Year() {
		return a.Format("2 January") + " to " + dateText(b)
	}
	return dateText(a) + " to " + dateText(b)
}

// after is the day on which the next period starts. A company that began on the 31st pays on the last day of shorter months.
func after(d time.Time, cycle string, day int) time.Time {
	n := 1
	if cycle == "year" {
		n = 12
	}
	first := time.Date(d.Year(), d.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(day, last)-1)
}

func before(d time.Time, cycle string, day int) time.Time {
	n := 1
	if cycle == "year" {
		n = 12
	}
	first := time.Date(d.Year(), d.Month()-time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(day, last)-1)
}

func days(a, b time.Time) int { return int(math.Round(b.Sub(a).Hours() / 24)) }

// ── the subscription of a company ──

type plan struct {
	ID          int64    `json:"id"`
	Name        string   `json:"name"`
	Currency    string   `json:"currency"`
	Month       float64  `json:"price_month"`
	Year        float64  `json:"price_year"`
	Setup       float64  `json:"setup_fee"`
	User        float64  `json:"user_price"`
	Channel     float64  `json:"channel_price"`
	MaxUsers    int      `json:"max_users"`
	MaxChannels int      `json:"max_channels"`
	Modules     []string `json:"modules"`
	TrialDays   int      `json:"trial_days"`
	Public      bool     `json:"public"`
	About       string   `json:"about"`
	Points      []string `json:"points"`
	Best        bool     `json:"best"`
	White       bool     `json:"white_label"`
}

const planCols = "p.id,p.name,p.currency,p.price_month::float8,p.price_year::float8,p.setup_fee::float8,p.user_price::float8,p.channel_price::float8,p.max_users,p.max_channels,p.modules,p.trial_days,p.public,p.about,p.points,p.best,p.white_label"

func readPlans(ctx context.Context, q db.Querier, where string, args ...any) ([]plan, error) {
	rows, err := q.Query(ctx, "SELECT "+planCols+" FROM plans p WHERE "+where+" ORDER BY p.position,p.price_month,p.id", args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[plan])
}

func onePlan(ctx context.Context, q db.Querier, id int64) (*plan, error) {
	l, err := readPlans(ctx, q, "p.id=$1", id)
	if err == nil && len(l) == 0 {
		err = badField("plan_id", "That plan does not exist.")
	}
	if err != nil {
		return nil, err
	}
	return &l[0], nil
}

// price of the plan itself for one period.
func (p *plan) price(cycle string) float64 {
	if cycle == "year" {
		if p.Year > 0 {
			return p.Year
		}
		return round2(p.Month * 12)
	}
	return p.Month
}

type wish struct { // what a company wants from the next period on
	Plan     int64  `json:"plan"`
	Cycle    string `json:"cycle"`
	Users    int    `json:"users"`
	Channels int    `json:"channels"`
}

type sub struct {
	ID                    int64
	Name, Status, Lock    string
	PlanID                *int64
	Cycle                 string
	Next                  *time.Time
	Day                   int
	SetupPaid             bool
	Own                   *float64
	Discount              float64
	DiscountUntil         *time.Time
	Wish                  *wish
	Ends                  *time.Time
	Users, Channels       int
	TrialEnds             *time.Time
	BillName, BillAddress string
	BillTax, BillEmail    string
	OwnTax                *float64
	NeverLock             bool
	Used                  int // people that work there now
	Reseller              int64

	plan *plan
}

const subCols = `c.id,c.name,c.status,c.lock_why,c.plan_id,c.cycle,c.next_invoice,c.bill_day,c.setup_paid,c.own_price::float8,c.discount::float8,c.discount_until,c.change_next,c.ends_on,c.max_users,c.max_channels,c.trial_ends_at,c.bill_name,c.bill_address,c.bill_tax_id,c.bill_email,c.own_tax_rate::float8,c.never_lock,
	(SELECT count(*) FROM users u WHERE u.company_id=c.id AND u.status='active' AND u.client_id IS NULL)::int,coalesce(c.reseller_id,0)`

func readSub(ctx context.Context, q db.Querier, company int64, lock bool) (*sub, error) {
	sql := "SELECT " + subCols + " FROM companies c WHERE c.id=$1"
	if lock {
		sql += " FOR UPDATE OF c"
	}
	x := &sub{}
	err := q.QueryRow(ctx, sql, company).Scan(&x.ID, &x.Name, &x.Status, &x.Lock, &x.PlanID, &x.Cycle, &x.Next, &x.Day, &x.SetupPaid, &x.Own, &x.Discount, &x.DiscountUntil, &x.Wish, &x.Ends, &x.Users, &x.Channels, &x.TrialEnds, &x.BillName, &x.BillAddress, &x.BillTax, &x.BillEmail, &x.OwnTax, &x.NeverLock, &x.Used, &x.Reseller)
	if err == nil && x.PlanID != nil {
		x.plan, err = planFor(ctx, q, x.Reseller, *x.PlanID)
	}
	return x, err
}

func (x *sub) extra() (users, channels int) {
	if x.plan == nil {
		return
	}
	return max(0, x.Users-x.plan.MaxUsers), max(0, x.Channels-x.plan.MaxChannels)
}

// off is the discount that counts on a day.
func (x *sub) off(on time.Time) float64 {
	if x.DiscountUntil != nil && on.After(*x.DiscountUntil) {
		return 0
	}
	return x.Discount
}

type billLine struct {
	Text   string  `json:"text"`
	Qty    float64 `json:"qty"`
	Price  float64 `json:"price"`
	Amount float64 `json:"amount"`
}

// lines are what a period costs.
func (x *sub) lines(from, to time.Time) (l []billLine) {
	p := x.plan
	months, per := 1.0, "month"
	if x.Cycle == "year" {
		months, per = 12, "year"
	}
	base := p.price(x.Cycle)
	if x.Own != nil {
		base = *x.Own
	}
	l = append(l, billLine{p.Name + ", " + span2(from, to), 1, base, base})
	add := func(n int, one string, many string, price float64) {
		if n > 0 && price > 0 {
			l = append(l, billLine{map[bool]string{true: one, false: many}[n == 1] + ", per " + per, float64(n), price * months, round2(price * months * float64(n))})
		}
	}
	u, c := x.extra()
	add(u, "Additional user", "Additional users", p.User)
	add(c, "Additional call at once", "Additional calls at once", p.Channel)
	if d := x.off(from); d > 0 {
		v := -round2(sumOf(l) * d / 100)
		l = append(l, billLine{"Discount " + strconv.FormatFloat(d, 'f', -1, 64) + "%", 1, v, v})
	}
	return
}

func sumOf(l []billLine) (v float64) {
	for _, x := range l {
		v += x.Amount
	}
	return round2(v)
}

// ── invoices ──

type seller struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Tax     string `json:"tax_id"`
	Email   string `json:"email"`
	Phone   string `json:"phone"`
	Website string `json:"website"`
}

type invoice struct {
	ID                                              int64
	Company                                         *int64
	Code, Number, Kind, Status                      string
	Issued, Due, From, To                           *time.Time
	Currency                                        string
	Lines                                           []billLine
	Plan                                            string
	Subtotal                                        float64
	TaxName                                         string
	TaxRate, Tax                                    float64
	Included                                        bool
	Total, Topup                                    float64
	Seller                                          seller
	BillName, BillAddress, BillTax, BillEmail, Note string
	PaidAt                                          *time.Time
	PaidBy, Reference                               string
	Reminded                                        []int
	Reseller                                        *int64
}

const invoiceCols = `i.id,i.company_id,i.code,coalesce(i.number,''),i.kind,i.status,i.issued_on,i.due_on,i.from_on,i.to_on,i.currency,i.lines,i.plan,i.subtotal::float8,i.tax_name,i.tax_rate::float8,i.tax::float8,i.tax_included,i.total::float8,i.topup::float8,i.seller,i.bill_name,i.bill_address,i.bill_tax_id,i.bill_email,i.note,i.paid_at,i.paid_by,i.reference,i.reminded,i.reseller_id`

func readInvoices(ctx context.Context, q db.Querier, where string, args ...any) ([]invoice, error) {
	rows, err := q.Query(ctx, "SELECT "+invoiceCols+" FROM invoices i WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[invoice])
}

func (s *Server) invoiceBy(ctx context.Context, where string, args ...any) (*invoice, error) {
	l, err := readInvoices(ctx, s.DB.Sys, where, args...)
	if err == nil && len(l) == 0 {
		err = notFound()
	}
	if err != nil {
		return nil, err
	}
	return &l[0], nil
}

func (in *invoice) no() string  { return first(in.Number, "Draft") }
func (in *invoice) sum() string { return cash(in.Total, in.Currency) }

// rows are the lines for a page.
func (in *invoice) rows() (l []M) {
	for _, x := range in.Lines {
		l = append(l, M{"Name": x.Text, "Qty": strconv.FormatFloat(x.Qty, 'f', -1, 64), "Price": cash(x.Price, in.Currency), "Sum": cash(x.Amount, in.Currency)})
	}
	return
}

func (s *Server) invoiceURL(in *invoice) string {
	return s.site(deref(in.Reseller)) + "/invoice/" + in.Code
}

type newInvoice struct {
	Kind     string
	Lines    []billLine
	From, To *time.Time
	Topup    float64
	Note     string
	By       string
	Currency string
	Tax      bool
}

// tax works out the sums of an invoice.
func taxed(lines []billLine, rate float64, included bool) (sub, tax, total float64) {
	v := sumOf(lines)
	if included {
		tax = round2(v * rate / (100 + rate))
		return round2(v - tax), tax, v
	}
	tax = round2(v * rate / 100)
	return v, tax, round2(v + tax)
}

// makeInvoice writes a draft.
func makeInvoice(ctx context.Context, tx pgx.Tx, u *platformSetup, x *sub, d newInvoice) (id int64, err error) {
	cur, name := d.Currency, ""
	if x.plan != nil {
		cur, name = first(cur, x.plan.Currency), x.plan.Name
	}
	rate := u.TaxRate
	if x.OwnTax != nil {
		rate = *x.OwnTax
	}
	sub, tax, total := taxed(d.Lines, rate, u.TaxIncluded)
	if total < 0 {
		return 0, conflict("The sum of an invoice cannot be below 0.")
	}
	lines, _ := json.Marshal(d.Lines)
	err = tx.QueryRow(ctx, `INSERT INTO invoices(company_id,code,kind,from_on,to_on,currency,lines,plan,subtotal,tax_name,tax_rate,tax,tax_included,total,topup,bill_name,bill_address,bill_tax_id,bill_email,note,made_by,reseller_id)
		VALUES(nullif($1::bigint,0),$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,nullif($22::bigint,0)) RETURNING id`, x.ID, shortCode()+shortCode()+shortCode(), d.Kind, d.From, d.To, first(cur, "USD"), lines, name,
		sub, u.TaxName, rate, tax, u.TaxIncluded, total, d.Topup, first(x.BillName, x.Name), x.BillAddress, x.BillTax, x.BillEmail, d.Note, d.By, u.Reseller).Scan(&id)
	return
}

// issue gives a draft its number. From then on it does not change any more.
func issue(ctx context.Context, tx pgx.Tx, u *platformSetup, name string, id int64, due time.Time) error {
	var n int
	var form string
	sql, args := "UPDATE platform_setup SET next_number=next_number+1 RETURNING next_number-1,number_format", []any{}
	if u.Reseller != 0 {
		sql, args = "UPDATE resellers SET next_number=next_number+1 WHERE company_id=$1 RETURNING next_number-1,number_format", []any{u.Reseller}
	}
	if err := tx.QueryRow(ctx, sql, args...).Scan(&n, &form); err != nil {
		return err
	}
	on := u.today()
	if due.Before(on) {
		due = on
	}
	no := strings.NewReplacer("{{year}}", on.Format("2006"), "{{month}}", on.Format("01"), "{{number}}", fmt.Sprintf("%05d", n)).Replace(form)
	who, _ := json.Marshal(seller{first(u.LegalName, name), u.Address, u.TaxID, u.Email, u.Phone, u.Website})
	t, err := tx.Exec(ctx, `UPDATE invoices SET number=$2,issued_on=$3,due_on=$4,seller=$5,status=CASE WHEN total=0 THEN 'paid' ELSE 'open' END,paid_at=CASE WHEN total=0 THEN now() END,paid_by=CASE WHEN total=0 THEN 'Nothing to pay' ELSE '' END,
		per_base=coalesce((SELECT per_base FROM currencies c WHERE c.code=invoices.currency),1) WHERE id=$1 AND status='draft'`, id, no, on, due, who)
	if err == nil && t.RowsAffected() == 0 {
		err = conflict("Only a draft can be issued.")
	}
	return err
}

// ── changes ──

type quote struct {
	Now     bool       `json:"now"` // starts at once
	Lines   []billLine `json:"lines"`
	Sub     float64    `json:"subtotal"`
	Tax     float64    `json:"tax"`
	TaxName string     `json:"tax_name"`
	Total   float64    `json:"total"`
	From    *time.Time `json:"from"` // the day from which the change counts
	Each    float64    `json:"each"` // what a full period costs from then on, before tax
	Cycle   string     `json:"cycle"`
	Invoice int64      `json:"invoice"`
	Open    bool       `json:"open"` // the panel stays closed until it is paid
}

func (x *sub) with(p *plan, w wish) *sub {
	n := *x
	n.plan, n.PlanID, n.Cycle, n.Users, n.Channels = p, &p.ID, w.Cycle, w.Users, w.Channels
	if x.PlanID == nil || *x.PlanID != p.ID || x.Cycle != w.Cycle {
		n.Own = nil // a price that was agreed belongs to one plan
	}
	return &n
}

// changeSub changes the plan, the period or the number of people. More starts now and is paid for the days that are left.
// Less starts with the next period. Without a running period the first one starts.
func changeSub(ctx context.Context, tx pgx.Tx, u *platformSetup, name string, x *sub, p *plan, w wish, by string) (*quote, error) {
	if w.Cycle != "month" && w.Cycle != "year" {
		w.Cycle = "month"
	}
	w.Plan, w.Users, w.Channels = p.ID, max(w.Users, p.MaxUsers), max(w.Channels, p.MaxChannels)
	if w.Users > 100000 || w.Channels > 100000 {
		return nil, bad("That is too many.")
	}
	if p.User == 0 && w.Users > p.MaxUsers && w.Users > x.Users {
		return nil, badField("users", "This plan has "+strconv.Itoa(p.MaxUsers)+" users. Choose a larger plan for more.")
	}
	if p.Channel == 0 && w.Channels > p.MaxChannels && w.Channels > x.Channels {
		return nil, badField("channels", "This plan has "+strconv.Itoa(p.MaxChannels)+" calls at once. Choose a larger plan for more.")
	}
	if x.Used > w.Users {
		return nil, badField("users", fmt.Sprintf("%d people have a sign-in now. Switch off %d of them first, or choose more users.", x.Used, x.Used-w.Users))
	}
	today, n := u.today(), x.with(p, w)
	var mods []string // nil: what the company has stays
	if x.PlanID == nil || *x.PlanID != p.ID {
		mods = p.Modules
	}
	apply := func(more string, args ...any) error {
		sql := "UPDATE companies SET plan_id=$2,cycle=$3,max_users=$4,max_channels=$5,own_price=$6,change_next=NULL,modules=coalesce($7::text[],modules)"
		_, err := tx.Exec(ctx, sql+more+" WHERE id=$1", append([]any{x.ID, p.ID, w.Cycle, w.Users, w.Channels, n.Own, mods}, args...)...)
		return err
	}
	q := &quote{TaxName: u.TaxName, Cycle: w.Cycle}
	bill := func(kind string, l []billLine, from, to time.Time, due time.Time) error {
		id, err := makeInvoice(ctx, tx, u, n, newInvoice{Kind: kind, Lines: l, From: &from, To: &to, By: by})
		if err != nil {
			return err
		}
		q.Invoice, q.Lines = id, l
		if err = tx.QueryRow(ctx, "SELECT subtotal::float8,tax::float8,total::float8 FROM invoices WHERE id=$1", id).Scan(&q.Sub, &q.Tax, &q.Total); err != nil {
			return err
		}
		return issue(ctx, tx, u, name, id, due)
	}
	full := func(from time.Time) float64 { return sumOf(n.lines(from, after(from, w.Cycle, n.Day))) }
	running := x.Next != nil && x.plan != nil && x.Status != "trial" && x.Lock != "trial" && x.Lock != "left"
	if !running { // the first period, or the first after a break
		closed := x.Status == "suspended" && (x.Lock == "trial" || x.Lock == "left")
		if x.Status == "suspended" && !closed {
			return nil, conflict("This account is closed. Contact your provider.")
		}
		start := today
		if x.Status == "trial" && x.TrialEnds != nil && x.TrialEnds.After(time.Now()) { // the free days stay free
			if d := x.TrialEnds.UTC().Truncate(24 * time.Hour); d.After(start) {
				start = d
			}
		}
		n.Day = start.Day()
		next := after(start, w.Cycle, n.Day)
		l := n.lines(start, next)
		if p.Setup > 0 && !x.SetupPaid {
			l = append(l, billLine{"Setup, once", 1, p.Setup, p.Setup})
		}
		if err := voidOpen(ctx, tx, x.ID, "Another plan was chosen"); err != nil {
			return nil, err
		}
		due := start.AddDate(0, 0, u.DueDays)
		if closed {
			due = today
		}
		if err := bill("plan", l, start, next, due); err != nil {
			return nil, err
		}
		more := ",next_invoice=$8,bill_day=$9,setup_paid=true,ends_on=NULL,leave_why='',trial_ends_at=CASE WHEN $10 THEN trial_ends_at END,status=CASE WHEN $10 THEN status ELSE 'active' END,lock_why=CASE WHEN $10 THEN lock_why ELSE '' END,locked_at=CASE WHEN $10 THEN locked_at END"
		q.Now, q.From, q.Each, q.Open = true, &start, full(start), closed && q.Total > 0
		return q, apply(more, next, n.Day, q.Open)
	}
	from := before(*x.Next, x.Cycle, x.Day)
	total, left := days(from, *x.Next), max(0, days(today, *x.Next))
	oldFull, newFull := sumOf(x.lines(from, *x.Next)), 0.0
	n.Day = x.Day
	if w.Cycle == x.Cycle {
		newFull = sumOf(n.lines(from, *x.Next))
	}
	same := w.Cycle == x.Cycle && newFull == oldFull && x.PlanID != nil && *x.PlanID == p.ID && w.Users == x.Users && w.Channels == x.Channels
	switch {
	case same: // takes back what was wished before
		q.Now, q.Each = true, oldFull
		_, err := tx.Exec(ctx, "UPDATE companies SET change_next=NULL WHERE id=$1", x.ID)
		return q, err
	case x.plan.Currency != p.Currency:
		return nil, conflict("The new plan has another currency. Contact your provider.")
	case x.Status == "suspended":
		return nil, conflict("Pay the open invoice first.")
	case w.Cycle == "year" && x.Cycle == "month": // a year starts today, and the rest of the month is given back
		n.Day = today.Day()
		next := after(today, "year", n.Day)
		l := n.lines(today, next)
		if back := round2(oldFull * float64(left) / float64(max(1, total))); back > 0 && left > 0 {
			l = append(l, billLine{fmt.Sprintf("Not used from %s, %s", x.plan.Name, span2(today, *x.Next)), 1, -back, -back})
		}
		if err := bill("plan", l, today, next, today.AddDate(0, 0, u.DueDays)); err != nil {
			return nil, err
		}
		q.Now, q.From, q.Each = true, &today, full(today)
		return q, apply(",next_invoice=$8,bill_day=$9", next, n.Day)
	case w.Cycle == x.Cycle && newFull >= oldFull:
		if more := round2((newFull - oldFull) * float64(left) / float64(max(1, total))); more > 0 {
			what := "Change from " + x.plan.Name + " to " + p.Name
			if *x.PlanID == p.ID {
				what = strings.Join(slices.DeleteFunc([]string{more1(w.Users-x.Users, "user"), more1(w.Channels-x.Channels, "call at once")}, func(t string) bool { return t == "" }), ", ")
				what = first(what, "Change of "+p.Name)
			}
			l := []billLine{{fmt.Sprintf("%s, %s (%d of %d days)", what, span2(today, *x.Next), left, total), 1, more, more}}
			if err := bill("change", l, today, *x.Next, today.AddDate(0, 0, u.DueDays)); err != nil {
				return nil, err
			}
		}
		q.Now, q.From, q.Each = true, &today, newFull
		return q, apply("")
	}
	j, _ := json.Marshal(w)
	q.From, q.Each = x.Next, full(*x.Next)
	_, err := tx.Exec(ctx, "UPDATE companies SET change_next=$2 WHERE id=$1", x.ID, j)
	return q, err
}

func more1(n int, what string) string {
	switch {
	case n <= 0:
		return ""
	case n == 1:
		return "1 more " + what
	case what == "user":
		return strconv.Itoa(n) + " more users"
	}
	return strconv.Itoa(n) + " more calls at once"
}

// voidOpen takes back invoices of a plan that were not paid.
func voidOpen(ctx context.Context, tx pgx.Tx, company int64, why string) error {
	_, err := tx.Exec(ctx, "WITH v AS (UPDATE invoices SET status='void',note=CASE WHEN note='' THEN $2 ELSE note||E'\n'||$2 END WHERE company_id=$1 AND status='open' AND kind IN ('plan','change') RETURNING id) UPDATE payments SET status='cancelled' WHERE invoice_id IN (SELECT id FROM v) AND status IN ('open','check')", company, why+".")
	return err
}

// ── money that came ──

// invoicePaid books the money of an invoice once, and opens the panel again when nothing else is open.
func (s *Server) invoicePaid(ctx context.Context, id int64, by, ref string, on *time.Time) error {
	var co *int64
	var topup float64
	var number, kind, name string
	var opened bool
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, "UPDATE invoices SET status='paid',paid_at=coalesce($4,now()),paid_by=$2,reference=$3 WHERE id=$1 AND status='open' RETURNING company_id,topup::float8,number,kind,bill_name", id, cutRunes(by, 120), cutRunes(ref, 200), on).Scan(&co, &topup, &number, &kind, &name)
		if err == pgx.ErrNoRows {
			return conflict("This invoice is not open.")
		}
		if err != nil || co == nil {
			return err
		}
		if _, err = tx.Exec(ctx, "UPDATE payments SET status='cancelled' WHERE invoice_id=$1 AND status IN ('open','check')", id); err != nil {
			return err
		}
		if topup > 0 {
			if _, err = pbx.Post(ctx, tx, pbx.Entry{Company: *co, Kind: "topup", Amount: topup, Reference: number, Note: "Paid with " + by, By: "Invoice"}); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, "UPDATE orders SET next_attempt_at=now() WHERE company_id=$1 AND status='pending' AND hold='balance'", *co); err != nil {
				return err
			}
		}
		opened, err = reopen(ctx, tx, *co, kind == "plan")
		return err
	})
	if err != nil {
		return err
	}
	if co == nil {
		return nil
	}
	if opened {
		s.forget(*co)
	}
	s.changed("invoices", *co)
	s.Hub.ToPerm(*co, "billing.view", "balance", M{})
	s.Hub.ToPerm(*co, "invoices.view", "notice", M{"text": "Invoice " + number + " is paid. Thank you!", "path": "/invoices"})
	if in, e := s.invoiceBy(ctx, "i.id=$1", id); e == nil {
		s.invoiceMail(ctx, in, "paid")
		s.tellSeller(ctx, deref(in.Reseller), "Paid: "+number+", "+in.sum()+" from "+name, name+" paid invoice "+number+" of "+in.sum()+" with "+by+".", "/platform/invoices?id="+itoa(id))
	}
	return nil
}

// lockAfter is after how many days an open invoice i closes the panel: whoever wrote it decides.
const lockAfter = "coalesce((SELECT lock_after FROM resellers y WHERE y.company_id=i.reseller_id),(SELECT lock_after FROM platform_setup))"

// reopen lets a company in again that was closed for money.
func reopen(ctx context.Context, tx pgx.Tx, company int64, planPaid bool) (bool, error) {
	t, err := tx.Exec(ctx, "UPDATE companies c SET status='active',lock_why='',locked_at=NULL,trial_ends_at=NULL WHERE id=$1 AND status='suspended' AND (lock_why='unpaid' OR $2 AND lock_why IN ('trial','left')) AND NOT EXISTS (SELECT 1 FROM invoices i WHERE i.company_id=c.id AND i.reseller_id IS NOT DISTINCT FROM c.reseller_id AND i.status='open' AND i.kind IN ('plan','change','numbers','reseller') AND i.due_on+"+lockAfter+"<$3::date)", company, planPaid, time.Now().UTC())
	return err == nil && t.RowsAffected() > 0, err
}

// forget makes the next request of everybody in a company read their rights again.
func (s *Server) forget(company int64) {
	s.idents.Range(func(k, v any) bool {
		if v.(*Ident).Company == company {
			s.idents.Delete(k)
		}
		return true
	})
	s.Hub.ToPerm(company, "", "account", M{})
}

// payLink gives the page on which an invoice is paid.
func (s *Server) payLink(ctx context.Context, in *invoice) (string, error) {
	if in.Status != "open" {
		return "", conflict("This invoice is not open.")
	}
	if p, err := s.paymentBy(ctx, "p.invoice_id=$1 AND p.status IN ('open','check') AND p.amount=$2 ORDER BY p.id DESC LIMIT 1", in.ID, in.Total); err == nil {
		return s.payURL(p), nil
	}
	p, err := s.newPayment(ctx, deref(in.Reseller), 0, payAsk{Invoice: in.ID, Amount: in.Total, Currency: in.Currency, About: "Invoice " + in.Number, Name: in.BillName, Email: in.BillEmail})
	if err != nil {
		return "", err
	}
	return s.payURL(p), nil
}

// platformPayment tells the owners about a payment that needs a person.
func (s *Server) platformPayment(ctx context.Context, p *payment, what string) {
	if strings.HasPrefix(what, "paid "+p.sum()) { // invoicePaid tells it
		return
	}
	s.tellSeller(ctx, p.Company, first(p.Name, "A company")+": "+p.About, first(p.Name, "A company")+" "+what, "/platform/payments")
}

// tellOwner sends an email to the address of the platform, if there is one.
// superTell writes a notice for everybody who runs the platform.
func (s *Server) superTell(ctx context.Context, text, path string) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT id FROM users WHERE company_id IS NULL AND status='active'")
	if err != nil {
		return
	}
	l, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, u := range l {
		s.keep(ctx, note{User: u, Kind: "other", Text: text, Path: path})
	}
}

func (s *Server) tellOwner(ctx context.Context, subject, text, path string) {
	u, err := s.setup(ctx)
	if err != nil || first(u.SignupTell, u.Email) == "" {
		return
	}
	s.superTell(ctx, subject, path)
	if err = s.mail(ctx, outMail{Kind: "platform", To: first(u.SignupTell, u.Email), Subject: subject, Text: text, Button: "Open the panel", Link: s.Cfg.PublicURL + path}); err != nil && err != errNoMail {
		slog.Warn("email to the platform", "err", err)
	}
}

// ── emails ──

// billTo are the people that get the invoices of a company.
func (s *Server) billTo(ctx context.Context, company int64, own string) []string {
	if own != "" {
		return []string{own}
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT u.email FROM users u JOIN roles r ON r.id=u.role_id WHERE u.company_id=$1 AND u.status='active' AND u.client_id IS NULL AND 'invoices.view'=ANY(r.permissions) ORDER BY u.id LIMIT 5", company)
	if err != nil {
		return nil
	}
	l, _ := pgx.CollectRows(rows, pgx.RowTo[string])
	return l
}

func (s *Server) companyMail(ctx context.Context, company int64, own, once, kind, subject, text, button, link string, files ...mailData) {
	seller := s.sellerOf(ctx, company)
	for _, to := range s.billTo(ctx, company, own) {
		key := ""
		if once != "" {
			key = once + ":" + to
		}
		if err := s.sellerMail(ctx, seller, outMail{Kind: kind, To: to, Subject: subject, Text: text, Button: button, Link: link, Once: key, Attach: files}); err != nil {
			slog.Warn("email to a company", "company", company, "kind", kind, "err", err)
			return
		}
	}
}

func (s *Server) invoiceMail(ctx context.Context, in *invoice, why string) {
	if in.Company == nil || in.Status == "draft" {
		return
	}
	brand := s.brand(ctx, deref(in.Reseller)).Customer
	due := ""
	if in.Due != nil {
		due = dateText(*in.Due)
	}
	var subject, text string
	button := "Look at it and pay"
	switch why {
	case "new":
		subject, text = "Invoice "+in.Number+" from "+brand, fmt.Sprintf("Hello,\n\nhere is invoice %s of %s. Please pay it by %s.", in.Number, in.sum(), due)
		if in.Status == "paid" {
			text, button = "Hello,\n\nhere is invoice "+in.Number+". There is nothing to pay.", "Look at it"
		}
	case "paid":
		subject, text, button = "Thank you, "+in.Number+" is paid", fmt.Sprintf("Hello,\n\nwe have your payment of %s for invoice %s. Thank you! The invoice with the payment is attached.", in.sum(), in.Number), "Look at it"
	case "soon":
		subject, text = "Invoice "+in.Number+" is due on "+due, fmt.Sprintf("Hello,\n\ninvoice %s of %s is due on %s. If you have paid it already, you do not need to do anything.", in.Number, in.sum(), due)
	default:
		subject, text = "Invoice "+in.Number+" is still open", fmt.Sprintf("Hello,\n\ninvoice %s of %s was due on %s, and we have not received the money yet.", in.Number, in.sum(), due)
		if why != "late" {
			text += " Without a payment the panel closes on " + why + ". Your data stays, and everything opens again as soon as the invoice is paid."
		}
	}
	files := []mailData{}
	if b, err := s.invoicePDF(ctx, in); err == nil {
		files = append(files, mailData{Name: in.Number + ".pdf", Mime: "application/pdf", Data: b})
	} else {
		slog.Error("invoice file", "invoice", in.ID, "err", err)
	}
	s.companyMail(ctx, *in.Company, in.BillEmail, "", "invoice", subject, text, button, s.invoiceURL(in), files...)
	s.DB.Sys.Exec(ctx, "UPDATE invoices SET sent_at=now() WHERE id=$1", in.ID)
}

// ── every minute ──

func (s *Server) billTick(ctx context.Context) {
	u, err := s.setup(ctx)
	if err != nil {
		slog.Error("invoices", "err", err)
		return
	}
	s.trialTick(ctx, u)
	today := u.today()
	ids := func(sql string, args ...any) []int64 {
		rows, err := s.DB.Sys.Query(ctx, sql, args...)
		if err != nil {
			slog.Error("invoices", "err", err)
			return nil
		}
		l, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			slog.Error("invoices", "err", err)
		}
		return l
	}
	for _, id := range ids("SELECT id FROM companies WHERE ends_on<=$1 AND status<>'suspended'", today) {
		if t, err := s.DB.Sys.Exec(ctx, "UPDATE companies SET status='suspended',lock_why='left',locked_at=now(),next_invoice=NULL,change_next=NULL WHERE id=$1 AND ends_on<=$2 AND status<>'suspended'", id, today); err == nil && t.RowsAffected() > 0 {
			s.forget(id)
			s.companyMail(ctx, id, "", "", "account", "Your account has ended", "Hello,\n\nyour account ended today, as you asked. Your data is still here. If you want to come back, sign in and choose a plan.", "Sign in", s.Cfg.PublicURL+"/your-plan")
		}
	}
	s.numberTick(ctx)
	s.resellerTick(ctx, u)
	who := map[int64]*platformSetup{0: u} // who writes the invoices
	of := func(seller int64) *platformSetup {
		if who[seller] == nil {
			x := *u
			if err := x.sellAs(ctx, s.DB.Sys, seller); err != nil {
				slog.Error("invoices of a reseller", "company", seller, "err", err)
				return u
			}
			who[seller] = &x
		}
		return who[seller]
	}
	{
		for _, id := range ids("SELECT id FROM companies WHERE status='active' AND plan_id IS NOT NULL AND next_invoice<=$1::date+coalesce((SELECT ahead_days FROM resellers y WHERE y.company_id=reseller_id),$2::int) AND (ends_on IS NULL OR next_invoice<ends_on) AND (reseller_id IS NOT NULL OR $3) ORDER BY id LIMIT 200", today, u.AheadDays, u.InvoicesOn) {
			if err := s.nextInvoice(ctx, of(s.sellerOf(ctx, id)), id); err != nil {
				slog.Error("invoice of a period", "company", id, "err", err)
			}
		}
	}
	open, err := readInvoices(ctx, s.DB.Sys, "i.status='open' AND i.kind<>'topup' AND i.company_id IS NOT NULL")
	if err != nil {
		slog.Error("invoices", "err", err)
		return
	}
	for i := range open {
		in := &open[i]
		u := of(deref(in.Reseller))
		late, told := days(*in.Due, today), slices.Clone(in.Reminded)
		for _, d := range u.RemindDays {
			if late >= d && !slices.Contains(told, d) {
				told = append(told, d)
			}
		}
		if len(told) > len(in.Reminded) {
			// An invoice that is issued late starts with the reminders that are still ahead.
			fresh := in.Issued != nil && days(*in.Issued, today) == 0
			if t, err := s.DB.Sys.Exec(ctx, "UPDATE invoices SET reminded=$2 WHERE id=$1 AND status='open' AND reminded=$3", in.ID, told, in.Reminded); err == nil && t.RowsAffected() > 0 && !fresh {
				why := "late"
				if late <= 0 {
					why = "soon"
				} else if x, e := readSub(ctx, s.DB.Sys, *in.Company, false); e == nil && in.Kind != "own" && u.LockAfter > 0 && !x.NeverLock && x.Status == "active" && late <= u.LockAfter {
					why = dateText(in.Due.AddDate(0, 0, u.LockAfter+1))
				}
				s.invoiceMail(ctx, in, why)
				s.Hub.ToPerm(*in.Company, "invoices.view", "account", M{})
			}
		}
		if u.LockAfter > 0 && late > u.LockAfter && (in.Kind == "plan" || in.Kind == "change" || in.Kind == "numbers" || in.Kind == "reseller") {
			if t, err := s.DB.Sys.Exec(ctx, "UPDATE companies SET status='suspended',lock_why='unpaid',locked_at=now() WHERE id=$1 AND status='active' AND NOT never_lock AND reseller_id IS NOT DISTINCT FROM $2", *in.Company, in.Reseller); err == nil && t.RowsAffected() > 0 {
				s.forget(*in.Company)
				s.companyMail(ctx, *in.Company, in.BillEmail, "", "account", "The panel is closed until invoice "+in.Number+" is paid", fmt.Sprintf("Hello,\n\ninvoice %s of %s is open since %s, so the panel and the calls are closed now. Your data is safe. As soon as the invoice is paid, everything works again.", in.Number, in.sum(), dateText(*in.Due)), "Pay now", s.invoiceURL(in))
				s.tellSeller(ctx, deref(in.Reseller), in.BillName+" is closed: "+in.Number+" was not paid", in.BillName+" did not pay invoice "+in.Number+" of "+in.sum()+", which was due on "+dateText(*in.Due)+". The panel is closed for this company.", "/platform/invoices?id="+itoa(in.ID))
			}
		}
	}
}

func (s *Server) trialTick(ctx context.Context, u *platformSetup) {
	type over struct {
		ID   int64
		Name string
		Ends time.Time
		Told int
	}
	read := func(sql string) []over {
		rows, err := s.DB.Sys.Query(ctx, sql)
		if err != nil {
			slog.Error("trials", "err", err)
			return nil
		}
		l, _ := pgx.CollectRows(rows, pgx.RowToStructByPos[over])
		return l
	}
	for _, x := range read("UPDATE companies SET status='suspended',lock_why='trial',locked_at=now() WHERE status='trial' AND trial_ends_at<now() RETURNING id,name,trial_ends_at,trial_told") {
		s.forget(x.ID)
		s.companyMail(ctx, x.ID, "", "", "account", "Your trial has ended", "Hello,\n\nthe trial of "+x.Name+" has ended. Your data is still here. Sign in and choose a plan, and everything goes on where you stopped.", "Choose a plan", s.Cfg.PublicURL+"/your-plan")
	}
	for _, x := range read("SELECT id,name,trial_ends_at,trial_told FROM companies WHERE status='trial' AND trial_ends_at IS NOT NULL") {
		left, hit := int(math.Ceil(time.Until(x.Ends).Hours()/24)), 0
		for _, d := range u.TrialRemind {
			if left <= d && x.Told > d && (hit == 0 || d < hit) {
				hit = d
			}
		}
		if hit == 0 {
			continue
		}
		if t, err := s.DB.Sys.Exec(ctx, "UPDATE companies SET trial_told=$2 WHERE id=$1 AND trial_told>$2", x.ID, hit); err != nil || t.RowsAffected() == 0 {
			continue
		}
		when := fmt.Sprintf("in %d days", left)
		if left <= 1 {
			when = "tomorrow"
		}
		s.companyMail(ctx, x.ID, "", "", "account", "Your trial ends "+when, "Hello,\n\nthe trial of "+x.Name+" ends "+when+". Choose a plan to keep everything as it is. The free days that are left stay free.", "Choose a plan", s.Cfg.PublicURL+"/your-plan")
	}
}

// nextInvoice charges the next period of a company.
func (s *Server) nextInvoice(ctx context.Context, u *platformSetup, company int64) error {
	name := s.sellerName(ctx, u)
	for range 24 { // more than one when the server was off, or when the start lies in the past
		var id int64
		done := false
		err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
			x, err := readSub(ctx, tx, company, true)
			if err != nil {
				return err
			}
			if x.Status != "active" || x.plan == nil || x.Next == nil || x.Next.After(u.today().AddDate(0, 0, u.AheadDays)) || x.Ends != nil && !x.Next.Before(*x.Ends) {
				done = true
				return nil
			}
			if w := x.Wish; w != nil {
				p, err := planFor(ctx, tx, x.Reseller, w.Plan)
				if err != nil {
					return err
				}
				if w.Users < x.Used { // people were added since; they are not thrown out
					w.Users = x.Used
				}
				n := x.with(p, *w)
				if *x.PlanID != p.ID {
					_, err = tx.Exec(ctx, "UPDATE companies SET modules=$2 WHERE id=$1", x.ID, p.Modules)
				}
				if err == nil {
					_, err = tx.Exec(ctx, "UPDATE companies SET plan_id=$2,cycle=$3,max_users=$4,max_channels=$5,own_price=$6,change_next=NULL WHERE id=$1", x.ID, p.ID, n.Cycle, n.Users, n.Channels, n.Own)
				}
				if err != nil {
					return err
				}
				x = n
			}
			from, to := *x.Next, after(*x.Next, x.Cycle, x.Day)
			l := x.lines(from, to)
			if x.plan.Setup > 0 && !x.SetupPaid {
				l = append(l, billLine{"Setup, once", 1, x.plan.Setup, x.plan.Setup})
			}
			nums, err := rentLines(ctx, tx, x.ID, x.plan.Currency, to, "Every "+x.Cycle)
			if err != nil {
				return err
			}
			if l = append(l, nums...); sumOf(l) > 0 {
				if id, err = makeInvoice(ctx, tx, u, x, newInvoice{Kind: "plan", Lines: l, From: &from, To: &to, By: "Every " + x.Cycle}); err != nil {
					return err
				}
				if u.SendAuto {
					if err = issue(ctx, tx, u, name, id, maxTime(from, u.today()).AddDate(0, 0, u.DueDays)); err != nil {
						return err
					}
				}
			}
			_, err = tx.Exec(ctx, "UPDATE companies SET next_invoice=$2,setup_paid=true WHERE id=$1", company, to)
			return err
		})
		if err != nil || done {
			return err
		}
		s.forget(company)
		if id != 0 && u.SendAuto {
			s.issued(ctx, id)
		}
	}
	return nil
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// issued sends a new invoice.
func (s *Server) issued(ctx context.Context, id int64) {
	in, err := s.invoiceBy(ctx, "i.id=$1", id)
	if err != nil {
		slog.Error("invoice", "invoice", id, "err", err)
		return
	}
	s.changed("invoices", deref(in.Company))
	s.invoiceMail(ctx, in, "new")
}

// ── the page of an invoice ──

//go:embed invoice.html
var invoiceFiles embed.FS
var invoicePage = template.Must(template.ParseFS(invoiceFiles, "invoice.html"))

func (s *Server) invoicePublic() {
	open := func(f func(w http.ResponseWriter, r *http.Request, in *invoice) error) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			in, err := s.invoiceBy(r.Context(), "i.code=$1 AND i.status<>'draft'", r.PathValue("code"))
			if err != nil {
				http.Error(w, "This invoice does not exist.", 404)
				return nil
			}
			return f(w, r, in)
		}
	}
	show := func(w http.ResponseWriter, r *http.Request, in *invoice, bad string) error {
		look := s.brand(r.Context(), deref(in.Reseller))
		d := M{"I": in, "Rows": in.rows(), "Subtotal": cash(in.Subtotal, in.Currency), "Tax": cash(in.Tax, in.Currency), "Total": in.sum(), "Look": look.page(), "Bad": bad, "Late": false, "Name": look.Customer, "Rate": strconv.FormatFloat(in.TaxRate, 'f', -1, 64)}
		if in.Issued != nil {
			d["Issued"] = dateText(*in.Issued)
		}
		if in.Due != nil {
			d["Due"], d["Late"] = dateText(*in.Due), in.Status == "open" && in.Due.AddDate(0, 0, 1).Before(time.Now())
		}
		if in.PaidAt != nil {
			d["PaidOn"] = dateText(*in.PaidAt)
		}
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Robots-Tag", "noindex")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		return invoicePage.Execute(w, d)
	}
	s.public("GET /invoice/{code}", open(func(w http.ResponseWriter, r *http.Request, in *invoice) error {
		s.DB.Sys.Exec(r.Context(), "UPDATE invoices SET opened_at=now() WHERE id=$1 AND opened_at IS NULL", in.ID)
		return show(w, r, in, "")
	}))
	s.public("GET /invoice/{code}/pdf", open(func(w http.ResponseWriter, r *http.Request, in *invoice) error {
		return s.pdfReply(w, r, in)
	}))
	s.public("POST /invoice/{code}/pay", open(func(w http.ResponseWriter, r *http.Request, in *invoice) error {
		if !s.limits.ok("payinvoice:"+s.ip(r), 40, 10*time.Minute) {
			return show(w, r, in, "Too many attempts. Wait a few minutes and try again.")
		}
		link, err := s.payLink(r.Context(), in)
		if err != nil {
			return show(w, r, in, explain(err).Message)
		}
		http.Redirect(w, r, link, http.StatusSeeOther)
		return nil
	}))
}

func (s *Server) pdfReply(w http.ResponseWriter, r *http.Request, in *invoice) error {
	b, err := s.invoicePDF(r.Context(), in)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "application/pdf")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Disposition", `attachment; filename="`+strings.Map(func(c rune) rune {
		if c < 33 || c > 126 || strings.ContainsRune(`"\/`, c) {
			return '-'
		}
		return c
	}, in.no())+`.pdf"`)
	_, err = w.Write(b)
	return err
}
