package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/secure"
)

// Invoices that a company writes to its customers. They look like quotes and count like quotes, but they have a number without holes, a day
// on which they are due, and once the customer has one, it never changes: a credit note or a cancellation corrects it.

type bill struct {
	ID, Company                                                         int64
	Code, Kind, Label, Title, Status, Currency, Lang, Intro, Terms, Ref string
	Number                                                              int
	Contact, Deal, Quote, Plan, Owner, Of                               *int64
	Items, Doc                                                          []byte
	Discount, Tax, Total, Paid, Credited                                float64
	TaxIn, Remind                                                       bool
	Date, Due                                                           *time.Time
	ToEmail, Period                                                     string
	SentAt, OpenedAt                                                    *time.Time
	Today                                                               time.Time
}

const billCols = `SELECT b.id,b.company_id,b.code,b.kind,b.label,b.title,b.status,b.currency,b.lang,b.intro,b.terms,b.ref,b.number,b.contact_id,b.deal_id,b.quote_id,b.plan_id,b.owner_id,b.credit_of,b.items,b.doc,b.discount::float8,b.tax::float8,b.total::float8,b.paid::float8,b.credited::float8,b.tax_in,b.remind,b.date::timestamp,b.due::timestamp,b.to_email,b.period,b.sent_at,b.opened_at,(now() AT TIME ZONE c.timezone)::date::timestamp FROM bills b JOIN companies c ON c.id=b.company_id WHERE `

func readBill(ctx context.Context, q db.Querier, where string, args ...any) (*bill, error) {
	rows, err := q.Query(ctx, billCols+where, args...)
	if err != nil {
		return nil, err
	}
	x, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[bill])
	return &x, err
}

func (b *bill) left() float64 {
	if b.Kind == "credit" || b.Status != "open" {
		return 0
	}
	return max(0, roundIn(b.Total-b.Paid-b.Credited, b.Currency))
}
func (b *bill) late() bool { return b.left() > 0 && b.Due != nil && b.Due.Before(b.Today) }

func (s *Server) billURL(b *bill) string { return s.site(b.Company) + "/bill/" + b.Code }
func (s *Server) billLook(b *bill) string {
	return s.lookKey(&salesQuote{Code: "bill" + b.Code})
}

type billSetup struct {
	Prefix  string  `json:"prefix"`
	Credit  string  `json:"credit_prefix"`
	Start   int     `json:"start_no"`
	Due     int     `json:"due_days"`
	Intro   string  `json:"intro"`
	Terms   string  `json:"terms"`
	Remind  []int32 `json:"remind_days"` // from the day it is due: -3 is three days before
	OnQuote string  `json:"on_quote"`
	Repeat  string  `json:"repeat_quote"`
	Attach  bool    `json:"attach"`
	Thanks  bool    `json:"thanks"`
}

func (s *Server) billSetup(ctx context.Context, company int64) (*billSetup, error) {
	if _, err := s.DB.Sys.Exec(ctx, "INSERT INTO bill_setup(company_id) VALUES($1) ON CONFLICT DO NOTHING", company); err != nil {
		return nil, err
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT prefix,credit_prefix,start_no,due_days,intro,terms,remind_days,on_quote,repeat_quote,attach,thanks FROM bill_setup WHERE company_id=$1", company)
	if err != nil {
		return nil, err
	}
	u, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[billSetup])
	return &u, err
}

func dayISO(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format("2006-01-02")
}

// buildBill makes the paper from the row, the contact and the settings.
func (s *Server) buildBill(ctx context.Context, b *bill) (*quoteDoc, error) {
	q, err := s.quoteSetup(ctx, b.Company)
	if err != nil {
		return nil, err
	}
	u, err := s.billSetup(ctx, b.Company)
	if err != nil {
		return nil, err
	}
	day := b.Today
	if b.Date != nil {
		day = *b.Date
	}
	d := &quoteDoc{Bill: b.Kind, Number: b.Label, Title: b.Title, Lang: b.Lang, Currency: b.Currency, Intro: b.Intro, Terms: b.Terms, Discount: b.Discount, Tax: b.Tax, TaxIn: b.TaxIn, TaxName: q.TaxName, Date: dayISO(&day), Due: dayISO(b.Due), Pay: "no", Ref: b.Ref, Period: b.Period,
		Seller: quoteSide{Name: first(q.SellName, s.brand(ctx, b.Company).Customer), Address: q.SellAddress, Tax: q.SellTax, Email: q.SellEmail, Phone: q.SellPhone}}
	if d.Due == "" && b.Kind == "invoice" {
		due := day.AddDate(0, 0, u.Due)
		d.Due = dayISO(&due)
	}
	if d.Number == "" {
		d.Number = map[string]string{"credit": u.Credit, "invoice": u.Prefix}[b.Kind] + "…"
	}
	if len(b.Items) == 0 {
		b.Items = []byte("[]")
	}
	if err = json.Unmarshal(b.Items, &d.Items); err != nil {
		return nil, badField("items", "The items are not in the right format.")
	}
	d.Items = billItems(d.Items)
	if b.Of != nil {
		s.DB.Sys.QueryRow(ctx, "SELECT label FROM bills WHERE id=$1 AND company_id=$2", *b.Of, b.Company).Scan(&d.Of)
	}
	return d, s.sides(ctx, d, b.Company, b.Contact, b.Owner)
}

// billItems leaves nothing to choose: an invoice has only what was bought.
func billItems(in []quoteItem) []quoteItem {
	out := []quoteItem{}
	for _, i := range in {
		if i.Kind == "" && i.Option && !i.On {
			continue
		}
		i.Every, i.Option, i.On, i.Change, i.Min, i.Max, i.Steps = "", false, false, false, 0, 0, nil
		out = append(out, i)
	}
	return out
}

func (b *bill) shown() (*quoteDoc, error) {
	if b.Doc == nil {
		return nil, notFound()
	}
	d := &quoteDoc{}
	return d, json.Unmarshal(b.Doc, d)
}

// say fills the words of a message.
func (b *bill) say(d *quoteDoc, t, link, company string) string {
	due := d.Due
	if v, err := time.Parse("2006-01-02", d.Due); err == nil {
		due = dateIn(v, d.Lang)
	}
	left := b.left()
	if b.Status == "draft" {
		left = d.sums().Total - b.Paid
	}
	t = strings.NewReplacer("{{due}}", due, "{{left}}", cash(left, d.Currency), "{{paid}}", cash(b.Paid, d.Currency)).Replace(t)
	return d.fill(t, d.sums(), link, company)
}

func (s *Server) billLog(ctx context.Context, q interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, b *bill, kind string, user int64, who, note string) error {
	_, err := q.Exec(ctx, "INSERT INTO bill_events(company_id,bill_id,kind,user_id,who,note) VALUES($1,$2,$3,$4,$5,$6)", b.Company, b.ID, kind, null(user), cutRunes(who, 200), cutRunes(note, 3000))
	return err
}

func (s *Server) billEmit(ctx context.Context, b *bill, ev string, more M) {
	d, err := b.shown()
	if err != nil {
		return
	}
	m := M{"id": b.ID, "invoice_id": b.ID, "kind": b.Kind, "number": d.Number, "title": d.Title, "total": b.Total, "paid": b.Paid, "left": b.left(), "currency": b.Currency, "due": d.Due, "contact_id": b.Contact, "deal_id": b.Deal, "quote_id": b.Quote, "name": d.To.Name, "email": first(b.ToEmail, d.To.Email), "phone": d.To.Phone, "url": s.billURL(b)}
	for k, x := range more {
		m[k] = x
	}
	s.Emit(b.Company, ev, m)
}

func (s *Server) tellBill(ctx context.Context, b *bill, text string) {
	s.changed("bills", b.Company)
	path := "/customer-invoices/" + itoa(b.ID)
	if b.Owner != nil {
		s.tellPeople(ctx, b.Company, []int64{*b.Owner}, "bill", text, "Open the invoice", path)
		return
	}
	s.Hub.ToPerm(b.Company, "bills.edit", "notice", M{"text": text, "path": path})
}

// issueBill gives a draft its number and sends it, or sends once more what the customer already has.
func (s *Server) issueBill(ctx context.Context, b *bill, in quoteSend, user int64, name string) error {
	if b.Status == "void" {
		return conflict("This invoice is cancelled. Make a copy.")
	}
	u, err := s.billSetup(ctx, b.Company)
	if err != nil {
		return err
	}
	fresh := b.Status == "draft"
	var d *quoteDoc
	if fresh {
		if b.Plan != nil && b.Due != nil && b.Due.Before(b.Today) { // sent later than planned: the customer still gets the full time
			due := b.Today.AddDate(0, 0, u.Due)
			b.Due = &due
		}
		if d, err = s.buildBill(ctx, b); err != nil {
			return err
		}
		if err = d.check(); err != nil {
			return err
		}
		switch {
		case !slices.ContainsFunc(d.Items, func(i quoteItem) bool { return i.Kind == "" }):
			return badField("items", "Add at least one line.")
		case d.sums().Total <= 0:
			return badField("items", "The total is 0. There is nothing to pay.")
		case b.Contact == nil:
			return badField("contact_id", "Choose the customer.")
		case d.Due < d.Date && b.Kind == "invoice":
			return badField("due", "The day it is due is before the day of the invoice.")
		}
	} else if d, err = b.shown(); err != nil {
		return err
	}
	var chat int64
	switch in.Way {
	case "email":
		if in.To = first(strings.TrimSpace(in.To), b.ToEmail, d.To.Email); !goodMail(in.To) {
			return badField("to", "Enter a full email address.")
		}
		if len(in.Subject) > 300 || len(in.Text) > 10000 {
			return badField("text", "The text is too long.")
		}
	case "sms":
		in.To = first(strings.TrimSpace(in.To), d.To.Phone)
	case "chat":
		if b.Contact == nil || s.DB.Sys.QueryRow(ctx, "SELECT id FROM conversations WHERE company_id=$1 AND contact_id=$2 AND kind='dm' ORDER BY last_at DESC LIMIT 1", b.Company, *b.Contact).Scan(&chat) != nil {
			return conflict("This contact has no conversation yet.")
		}
	case "link", "api":
	default:
		return badField("way", "Choose email, sms, chat or link.")
	}
	link, company := s.billURL(b), s.brand(ctx, b.Company).Customer
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if fresh {
			if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(730000000000+$1)", b.Company); err != nil {
				return err
			}
			var status string
			if err := tx.QueryRow(ctx, "SELECT status FROM bills WHERE id=$1 FOR UPDATE", b.ID).Scan(&status); err != nil {
				return notFound()
			} else if status != "draft" {
				return conflict("Somebody else has just sent this invoice.")
			}
			start := u.Start
			if b.Kind == "credit" {
				start = 1
			}
			if err := tx.QueryRow(ctx, "SELECT greatest($3::int,coalesce(max(number),0)+1) FROM bills WHERE company_id=$1 AND kind=$2", b.Company, b.Kind, start).Scan(&b.Number); err != nil {
				return err
			}
			b.Label = map[string]string{"credit": u.Credit, "invoice": u.Prefix}[b.Kind] + strconv.Itoa(b.Number)
			for _, t := range []*string{&in.Subject, &in.Text} { // somebody changed the words while the draft had no number
				*t = strings.ReplaceAll(*t, d.Number, b.Label)
			}
			d.Number = b.Label
			b.Total, b.Status = d.sums().Total, "open"
			doc := mustJSON(d)
			// Reminders whose day is already over are not sent all at once.
			if _, err := tx.Exec(ctx, `UPDATE bills SET number=$2,label=$3,doc=$4::text::jsonb,items=$5::text::jsonb,total=$6,date=$7::text::date,due=nullif($8::text,'')::date,status='open',sent_at=now(),updated_at=now(),
				reminded=(SELECT count(*) FROM unnest($9::int[]) x WHERE nullif($8::text,'')::date+x<=$10::date) WHERE id=$1`, b.ID, b.Number, b.Label, doc, mustJSON(d.Items), b.Total, d.Date, d.Due, u.Remind, b.Today); err != nil {
				return err
			}
			b.Doc = []byte(doc)
		}
		words := map[string][2]string{"credit": {"m_credit", "m_credit_t"}, "invoice": {"m_send", "m_send_t"}}[b.Kind]
		short := map[string]string{"credit": "sms_credit", "invoice": "sms"}[b.Kind]
		switch in.Way {
		case "email":
			m := outMail{Company: b.Company, Kind: "bill", To: in.To, By: user, Contact: deref(b.Contact), Deal: deref(b.Deal), Subject: b.say(d, first(strings.TrimSpace(in.Subject), d.t(words[0])), link, company), Text: b.say(d, first(strings.TrimSpace(in.Text), d.t(words[1])), link, company), Button: d.t("m_open"), Link: link, Reply: first(d.Sender.Email, d.Seller.Email), FromName: d.Sender.Name}
			for _, c := range strings.FieldsFunc(in.CC, func(c rune) bool { return c == ',' || c == ';' || c == ' ' }) {
				if !goodMail(c) || len(m.CC) >= 5 {
					return badField("cc", "Enter at most 5 full email addresses.")
				}
				m.CC = append(m.CC, c)
			}
			if u.Attach && d.plain() {
				if f, e := s.billPDF(ctx, b, d); e == nil {
					m.Attach = []mailData{{fileWord(d.Number) + ".pdf", "application/pdf", f}}
				} else {
					slog.Error("invoice file", "bill", b.ID, "err", e)
				}
			}
			if err := s.mail(ctx, m); errors.Is(err, errNoMail) {
				return conflict("Your company cannot send email yet. Connect an email account, or copy the link.")
			} else if errors.Is(err, errBlocked) {
				return badField("to", upper(err.Error())+".")
			} else if err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "UPDATE bills SET to_email=$2 WHERE id=$1", b.ID, in.To)
			return err
		case "sms", "chat":
			t := b.say(d, first(strings.TrimSpace(in.Text), d.t(short)), link, company)
			if !strings.Contains(t, link) {
				t += "\n" + link
			}
			if in.Way == "chat" {
				return s.chatSay(ctx, chat, t)
			}
			if _, err := s.sendSMS(ctx, outSMS{Company: b.Company, Phone: in.To, Text: t, Source: "bill", Contact: deref(b.Contact), User: user}); errors.Is(err, errNoSMS) {
				return conflict("Your company has no SMS service yet.")
			} else if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.billSettle(ctx, b.ID)
	if b, err = readBill(ctx, s.DB.Sys, "b.id=$1", b.ID); err != nil {
		return err
	}
	s.billLog(ctx, s.DB.Sys, b, "sent_"+in.Way, user, name, map[string]string{"email": in.To, "sms": in.To}[in.Way])
	if fresh {
		s.billEmit(ctx, b, map[string]string{"credit": "invoice.credited", "invoice": "invoice.sent"}[b.Kind], M{"way": in.Way})
	}
	s.changed("bills", b.Company)
	return nil
}

// billSettle works out if everything is paid. It says true when that is new.
func (s *Server) billSettle(ctx context.Context, id int64) bool {
	var now, was string
	err := s.DB.Sys.QueryRow(ctx, `WITH w AS (SELECT id,status FROM bills WHERE id=$1 FOR UPDATE) UPDATE bills b SET status=CASE WHEN b.kind='invoice' AND b.paid+b.credited<b.total-0.011 THEN 'open' ELSE 'paid' END,
		paid_at=CASE WHEN b.kind='invoice' AND b.paid+b.credited<b.total-0.011 THEN NULL ELSE coalesce(b.paid_at,now()) END,updated_at=now() FROM w WHERE b.id=w.id AND w.status IN ('open','paid') RETURNING b.status,w.status`, id).Scan(&now, &was)
	return err == nil && now == "paid" && was != "paid"
}

// billMoney books an amount and tells the people who should know.
func (s *Server) billMoney(ctx context.Context, id int64, amount float64, kind, who, note string, user int64) {
	if _, err := s.DB.Sys.Exec(ctx, "UPDATE bills SET paid=greatest(0,paid+$2),updated_at=now() WHERE id=$1", id, amount); err != nil {
		slog.Error("invoice paid", "bill", id, "err", err)
		return
	}
	done := s.billSettle(ctx, id)
	b, err := readBill(ctx, s.DB.Sys, "b.id=$1", id)
	if err != nil {
		return
	}
	s.billLog(ctx, s.DB.Sys, b, kind, user, who, note)
	s.changed("bills", b.Company)
	d, err := b.shown()
	if err != nil || amount < 0 {
		return
	}
	tell := user == 0 || user != deref(b.Owner) // nobody needs news about what they did themselves
	if !done && tell {
		s.tellBill(ctx, b, fmt.Sprintf("%s for %s, %s still open", note, d.Number, cash(b.left(), b.Currency)))
	}
	if !done {
		return
	}
	s.billEmit(ctx, b, "invoice.paid", nil)
	if tell {
		s.tellBill(ctx, b, "The invoice "+d.Number+" is paid: "+cash(b.Paid, b.Currency))
	}
	u, err := s.billSetup(ctx, b.Company)
	if to := first(b.ToEmail, d.To.Email); err == nil && u.Thanks && to != "" {
		link := s.billURL(b)
		if e := s.mail(ctx, outMail{Company: b.Company, Kind: "bill", To: to, Contact: deref(b.Contact), Deal: deref(b.Deal), Once: fmt.Sprintf("bill-paid-%d", b.ID), Subject: b.say(d, d.t("m_paid"), link, ""), Text: b.say(d, d.t("m_paid_t"), link, ""), Button: d.t("m_open"), Link: link, Reply: first(d.Sender.Email, d.Seller.Email), FromName: d.Sender.Name}); e != nil && !errors.Is(e, errNoMail) {
			slog.Info("invoice thanks", "bill", b.ID, "err", e)
		}
	}
}

func (s *Server) billPaid(ctx context.Context, id int64, p *payment, user int64, by string) {
	var hand string
	var typed bool // written down by the team, not paid on the page
	s.DB.Sys.QueryRow(ctx, "SELECT coalesce(nullif(p.by_hand,''),(SELECT name FROM pay_methods m WHERE m.id=p.method_id),''),p.by_hand<>'' FROM payments p WHERE p.id=$1", p.ID).Scan(&hand, &typed)
	who := p.Name
	if typed {
		who = by
	} else {
		user = 0
	}
	s.DB.Sys.Exec(ctx, "UPDATE quotes q SET paid=q.paid+$2,updated_at=now() FROM bills b WHERE b.id=$1 AND q.id=b.quote_id AND b.plan_id IS NULL", id, p.Amount)
	s.billMoney(ctx, id, p.Amount, "paid", who, p.sum()+map[bool]string{true: ", " + hand}[hand != ""]+map[bool]string{true: ", " + p.Reference}[p.Reference != ""], user)
}

func (s *Server) billUnpaid(ctx context.Context, id int64, p *payment, user int64, name string) {
	s.DB.Sys.Exec(ctx, "UPDATE quotes q SET paid=greatest(0,q.paid-$2),updated_at=now() FROM bills b WHERE b.id=$1 AND q.id=b.quote_id AND b.plan_id IS NULL", id, p.Amount)
	s.billMoney(ctx, id, -p.Amount, "returned", name, p.sum(), user)
}

// billOfQuotePaid takes what was paid on the page of the quote into the invoice of the same quote.
func (s *Server) billOfQuotePaid(ctx context.Context, quote int64, p *payment, amount float64) {
	var id int64
	if s.DB.Sys.QueryRow(ctx, "SELECT id FROM bills WHERE quote_id=$1 AND kind='invoice' AND status<>'void' AND plan_id IS NULL ORDER BY id LIMIT 1", quote).Scan(&id) == nil {
		s.billMoney(ctx, id, amount, map[bool]string{true: "paid", false: "returned"}[amount > 0], p.Name, p.sum(), 0)
	}
}

func (s *Server) billPayment(ctx context.Context, b *bill, d *quoteDoc) (*payment, error) {
	left := b.left()
	if left <= 0 {
		return nil, conflict("There is nothing to pay.")
	}
	if p, err := s.paymentBy(ctx, "p.bill_id=$1 AND p.status IN ('open','check') ORDER BY p.id DESC LIMIT 1", b.ID); err == nil && (p.Status == "check" || sameSum(p.Amount, left)) {
		return p, nil
	}
	s.DB.Sys.Exec(ctx, "UPDATE payments SET status='cancelled' WHERE bill_id=$1 AND status='open'", b.ID)
	return s.newPayment(ctx, b.Company, deref(b.Owner), payAsk{Bill: b.ID, Contact: deref(b.Contact), Amount: left, Currency: b.Currency, About: strings.Join(notEmpty(d.Number, d.Title), ", "), Name: first(d.To.Name, d.To.Org), Phone: d.To.Phone, Email: first(b.ToEmail, d.To.Email)})
}

// billHand writes down money that came another way: cash, a transfer, a cheque.
func (s *Server) billHand(ctx context.Context, b *bill, d *quoteDoc, amount float64, way, ref, day string, user int64, name string) error {
	left := b.left()
	amount = roundIn(amount, b.Currency)
	switch {
	case left <= 0:
		return conflict("There is nothing to pay.")
	case !(amount > 0):
		return badField("amount", "Enter an amount above 0.")
	case amount > left+0.011:
		return badField("amount", "That is more than what is open: "+cash(left, b.Currency)+".")
	}
	at := time.Now()
	if day != "" && day != dayISO(&b.Today) {
		t, err := time.Parse("2006-01-02", day)
		if err != nil || t.After(b.Today) || t.Before(b.Today.AddDate(-3, 0, 0)) {
			return badField("day", "Choose a day that is not in the future.")
		}
		at = t.Add(12 * time.Hour)
	}
	way = cutRunes(first(strings.TrimSpace(way), "Another way"), 60)
	var id int64
	if err := s.DB.Sys.QueryRow(ctx, `INSERT INTO payments(company_id,code,contact_id,user_id,about,name,phone,email,amount,currency,method_ids,bill_id,by_hand,reference) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'{}',$11,$12,$13) RETURNING id`,
		b.Company, shortCode()+shortCode(), b.Contact, null(user), cutRunes(strings.Join(notEmpty(d.Number, d.Title), ", "), 200), cutRunes(first(d.To.Name, d.To.Org), 120), cutRunes(d.To.Phone, 40), cutRunes(d.To.Email, 200), amount, b.Currency, b.ID, way, cutRunes(strings.TrimSpace(ref), 200)).Scan(&id); err != nil {
		return err
	}
	s.DB.Sys.Exec(ctx, "UPDATE payments SET status='cancelled' WHERE bill_id=$1 AND status='open' AND id<>$2", b.ID, id)
	if err := s.paid(ctx, id, 0, name, "", user); err != nil {
		return err
	}
	_, err := s.DB.Sys.Exec(ctx, "UPDATE payments SET paid_at=$2 WHERE id=$1", id, at)
	return err
}

// creditBill gives back all or a part of an invoice with a credit note that has its own number.
func (s *Server) creditBill(ctx context.Context, b *bill, amount float64, why, way string, user int64, name string) (int64, error) {
	d, err := b.shown()
	if err != nil || b.Kind != "invoice" || b.Status != "open" && b.Status != "paid" {
		return 0, conflict("Only an invoice that the customer has can get a credit note.")
	}
	most := roundIn(b.Total-b.Credited, b.Currency)
	if amount = roundIn(amount, b.Currency); amount == 0 {
		amount = most
	}
	if !(amount > 0) || amount > most+0.001 {
		return 0, badField("amount", "Enter an amount up to "+cash(most, b.Currency)+".")
	}
	items, disc, taxIn := mustJSON(d.Items), d.Discount, d.TaxIn
	if !sameSum(amount, b.Total) { // a part: one line, with the tax inside it
		items, disc, taxIn = mustJSON([]quoteItem{{ID: "l1", Name: first(strings.TrimSpace(why), d.t("credit_line")), Qty: 1, Price: amount}}), 0, true
	}
	var n int64
	if err = s.DB.Sys.QueryRow(ctx, `INSERT INTO bills(company_id,kind,credit_of,title,contact_id,deal_id,owner_id,currency,lang,items,discount,tax,tax_in,intro,total,ref) SELECT company_id,'credit',id,title,contact_id,deal_id,$2,currency,lang,$3::text::jsonb,$4,tax,$5,$6,$7,ref FROM bills WHERE id=$1 RETURNING id`,
		b.ID, null(user), items, disc, taxIn, cutRunes(strings.TrimSpace(why), 2000), amount).Scan(&n); err != nil {
		return 0, err
	}
	c, err := readBill(ctx, s.DB.Sys, "b.id=$1", n)
	if err == nil {
		err = s.issueBill(ctx, c, quoteSend{Way: way, To: b.ToEmail}, user, name)
	}
	if err != nil {
		s.DB.Sys.Exec(ctx, "DELETE FROM bills WHERE id=$1 AND status='draft'", n)
		return 0, err
	}
	if x, e := readBill(ctx, s.DB.Sys, "b.id=$1", n); e == nil {
		c = x
	}
	if _, err = s.DB.Sys.Exec(ctx, "UPDATE bills SET credited=credited+$2 WHERE id=$1", b.ID, amount); err != nil {
		return 0, err
	}
	s.DB.Sys.Exec(ctx, "UPDATE payments SET status='cancelled' WHERE bill_id=$1 AND status='open'", b.ID)
	s.billSettle(ctx, b.ID)
	s.billLog(ctx, s.DB.Sys, b, "credited", user, name, c.Label+", "+cash(amount, b.Currency)+map[bool]string{true: ". " + strings.TrimSpace(why)}[strings.TrimSpace(why) != ""])
	s.changed("bills", b.Company)
	return n, nil
}

// ── from a quote ──

// billsOfQuote prepares what follows from an accepted quote: the invoice for the beginning, and the one that comes again for monthly or yearly lines.
func (s *Server) billsOfQuote(ctx context.Context, q *salesQuote, d *quoteDoc, user int64) {
	u, err := s.billSetup(ctx, q.Company)
	if err != nil || q.Contact == nil {
		return
	}
	if u.OnQuote != "no" {
		n, err := s.billFromQuote(ctx, q, d, user)
		if err == nil && u.OnQuote == "send" {
			if b, e := readBill(ctx, s.DB.Sys, "b.id=$1", n); e == nil && b.Status == "draft" {
				err = s.issueBill(ctx, b, quoteSend{Way: "email", To: q.ToEmail}, 0, "")
			}
		}
		if err != nil {
			slog.Info("invoice of quote", "quote", q.ID, "err", err)
		}
	}
	if u.Repeat != "no" {
		if _, err := s.plansFromQuote(ctx, q, d, u.Repeat == "send"); err != nil {
			slog.Error("repeating invoice of quote", "quote", q.ID, "err", err)
		}
	}
}

func (s *Server) billFromQuote(ctx context.Context, q *salesQuote, d *quoteDoc, user int64) (n int64, err error) {
	if q.Status != "accepted" {
		return 0, conflict("The customer has not accepted this quote yet.")
	}
	if s.DB.Sys.QueryRow(ctx, "SELECT id FROM bills WHERE quote_id=$1 AND kind='invoice' AND status<>'void' AND plan_id IS NULL ORDER BY id LIMIT 1", q.ID).Scan(&n) == nil {
		return n, nil
	}
	lines := []quoteItem{}
	for _, i := range d.Items {
		if i.Kind == "" && !i.counts() {
			continue
		}
		if step := map[string][2]int{"month": {0, 1}, "year": {1, 0}}[i.Every]; i.Every != "" {
			i.Text = strings.TrimSpace(i.Text + "\n" + dateIn(q.Today, billLang(d.Lang)) + " – " + dateIn(addMonths(q.Today, step[0]*12+step[1]).AddDate(0, 0, -1), billLang(d.Lang)))
		}
		lines = append(lines, i)
	}
	u, err := s.billSetup(ctx, q.Company)
	if err != nil {
		return 0, err
	}
	err = s.DB.Sys.QueryRow(ctx, `INSERT INTO bills(company_id,title,contact_id,deal_id,quote_id,owner_id,currency,lang,items,discount,tax,tax_in,intro,terms,total,paid,to_email) SELECT q.company_id,q.title,q.contact_id,q.deal_id,q.id,coalesce(q.owner_id,$2),q.currency,$3,$4::text::jsonb,q.discount,q.tax,q.tax_in,$5,$6,q.total,q.paid,q.to_email FROM quotes q WHERE q.id=$1 RETURNING id`,
		q.ID, null(user), billLang(d.Lang), mustJSON(billItems(lines)), u.Intro, u.Terms).Scan(&n)
	if err != nil {
		return 0, err
	}
	if b, e := readBill(ctx, s.DB.Sys, "b.id=$1", n); e == nil {
		s.billLog(ctx, s.DB.Sys, b, "from_quote", user, "", d.Number)
	}
	s.changed("bills", q.Company)
	return n, nil
}

func (s *Server) plansFromQuote(ctx context.Context, q *salesQuote, d *quoteDoc, send bool) (made []int64, err error) {
	u, err := s.billSetup(ctx, q.Company)
	if err != nil {
		return nil, err
	}
	for _, every := range []string{"month", "year"} {
		c := *d
		c.Items = slices.DeleteFunc(slices.Clone(d.Items), func(i quoteItem) bool { return i.Kind != "" || !i.counts() || i.Every != every })
		if len(c.Items) == 0 {
			continue
		}
		for i := range c.Items {
			c.Items[i].Every = ""
		}
		next := addMonths(q.Today, map[string]int{"month": 1, "year": 12}[every])
		var n int64
		e := s.DB.Sys.QueryRow(ctx, `INSERT INTO bill_plans(company_id,title,contact_id,deal_id,quote_id,owner_id,every,first_on,next_on,send,due_days,currency,lang,items,discount,tax,tax_in,intro,terms,total)
			SELECT q.company_id,q.title,q.contact_id,q.deal_id,q.id,q.owner_id,$2,$3::date,$3::date,$4,$5,q.currency,$6,$7::text::jsonb,q.discount,q.tax,q.tax_in,$8,$9,$10 FROM quotes q WHERE q.id=$1 AND NOT EXISTS (SELECT 1 FROM bill_plans p WHERE p.quote_id=q.id AND p.every=$2) RETURNING id`,
			q.ID, every, next, send, u.Due, billLang(d.Lang), mustJSON(billItems(c.Items)), u.Intro, u.Terms, c.sums().Total).Scan(&n)
		if errors.Is(e, pgx.ErrNoRows) {
			continue
		} else if e != nil {
			return made, e
		}
		made = append(made, n)
	}
	if len(made) > 0 {
		s.changed("bill_plans", q.Company)
	}
	return made, nil
}

func billLang(l string) string {
	if billWords[l] == nil {
		return "en"
	}
	return l
}

// addMonths keeps the end of a month at the end: 31 January and one month is 28 February.
func addMonths(t time.Time, n int) time.Time {
	y, m, d := t.Date()
	last := time.Date(y, m+time.Month(n)+1, 0, 0, 0, 0, 0, t.Location()).Day()
	return time.Date(y, m+time.Month(n), min(d, last), 0, 0, 0, 0, t.Location())
}

var planMonths = map[string]int{"month": 1, "quarter": 3, "half": 6, "year": 12}

// planDay is the day of the nth invoice. It always counts from the first day, so 31 January comes back to the 31st in March.
func planDay(from time.Time, every string, n int) time.Time {
	if every == "week" {
		return from.AddDate(0, 0, 7*n)
	}
	return addMonths(from, planMonths[every]*n)
}

func planAfter(from time.Time, every string, after time.Time) time.Time {
	for n := 0; n < 3000; n++ {
		if t := planDay(from, every, n); t.After(after) {
			return t
		}
	}
	return after.AddDate(1, 0, 0)
}

// ── what happens with time ──

type billPlan struct {
	ID, Company       int64
	Every             string
	First, Next       time.Time
	Ends              *time.Time
	Made              int
	Most              *int
	Send              bool
	Due               int
	Title, Mail, Lang string
}

func (s *Server) customerBillTick(ctx context.Context) {
	const live = " AND c.status<>'suspended' AND 'crm'=ANY(c.modules)"
	rows, err := s.DB.Sys.Query(ctx, "SELECT p.id,p.company_id,p.every,p.first_on::timestamp,p.next_on::timestamp,p.ends_on::timestamp,p.made,p.most,p.send,p.due_days,p.title,coalesce(k.email,''),p.lang FROM bill_plans p JOIN companies c ON c.id=p.company_id LEFT JOIN contacts k ON k.id=p.contact_id WHERE p.status='on' AND p.next_on<=(now() AT TIME ZONE c.timezone)::date AND extract(hour FROM now() AT TIME ZONE c.timezone)>=6"+live+" ORDER BY p.next_on LIMIT 200")
	if err == nil {
		var l []billPlan
		if l, err = pgx.CollectRows(rows, pgx.RowToStructByPos[billPlan]); err == nil {
			for _, p := range l {
				if e := s.planRun(ctx, &p, false); e != nil {
					slog.Error("repeating invoice", "plan", p.ID, "err", e)
				}
			}
		}
	}
	if err != nil && ctx.Err() == nil {
		slog.Error("repeating invoices", "err", err)
	}
	take := func(q string) (l []int64) {
		rows, err := s.DB.Sys.Query(ctx, q)
		if err == nil {
			l, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		}
		if err != nil && ctx.Err() == nil {
			slog.Error("invoices", "err", err)
		}
		return l
	}
	const today = "(now() AT TIME ZONE c.timezone)::date"
	for _, n := range take("UPDATE bills b SET late_told=true FROM companies c WHERE c.id=b.company_id AND b.status='open' AND b.kind='invoice' AND NOT b.late_told AND b.due<" + today + live + " RETURNING b.id") {
		if b, err := readBill(ctx, s.DB.Sys, "b.id=$1", n); err == nil {
			s.billLog(ctx, s.DB.Sys, b, "late", 0, "", cash(b.left(), b.Currency))
			s.billEmit(ctx, b, "invoice.late", nil)
			if d, e := b.shown(); e == nil {
				s.tellBill(ctx, b, "The invoice "+d.Number+" for "+first(d.To.Name, d.To.Org, "a customer")+" is late: "+cash(b.left(), b.Currency))
			}
		}
	}
	// Reminders count from the day it is due, go out in the daytime of the company, and stop with the money.
	const passed = "(SELECT count(*)::int FROM unnest(u.remind_days) x WHERE b.due+x<=" + today + ")"
	for _, n := range take("UPDATE bills b SET reminded=" + passed + ",reminded_at=now() FROM companies c,bill_setup u WHERE c.id=b.company_id AND u.company_id=c.id AND b.status='open' AND b.kind='invoice' AND b.remind AND b.to_email<>'' AND extract(hour FROM now() AT TIME ZONE c.timezone) BETWEEN 9 AND 18 AND b.reminded<" + passed + live + " RETURNING b.id") {
		b, err := readBill(ctx, s.DB.Sys, "b.id=$1", n)
		if err != nil {
			continue
		}
		d, err := b.shown()
		if err != nil {
			continue
		}
		k, link := "m_soon", s.billURL(b)
		if b.late() {
			k = "m_late"
		}
		if err = s.mail(ctx, outMail{Company: b.Company, Kind: "bill", To: b.ToEmail, Contact: deref(b.Contact), Deal: deref(b.Deal), Subject: b.say(d, d.t(k), link, ""), Text: b.say(d, d.t(k+"_t"), link, ""), Button: d.t("m_open"), Link: link, Reply: first(d.Sender.Email, d.Seller.Email), FromName: d.Sender.Name}); err != nil {
			slog.Info("invoice reminder", "bill", n, "err", err)
			continue
		}
		s.billLog(ctx, s.DB.Sys, b, "reminded", 0, "", b.ToEmail)
		s.changed("bills", b.Company)
	}
}

// planRun writes the next invoice of a plan, and sends it when the plan says so.
func (s *Server) planRun(ctx context.Context, p *billPlan, early bool) error {
	next := planAfter(p.First, p.Every, p.Next)
	lang := billLang(p.Lang)
	period := dateIn(p.Next, lang) + " – " + dateIn(next.AddDate(0, 0, -1), lang)
	var n int64
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		ended := p.Most != nil && p.Made+1 >= *p.Most || p.Ends != nil && next.After(*p.Ends)
		t, err := tx.Exec(ctx, "UPDATE bill_plans SET made=made+1,next_on=CASE WHEN $3 THEN NULL ELSE $2::date END,status=CASE WHEN $3 THEN 'ended' ELSE status END,problem='',updated_at=now() WHERE id=$1 AND status='on' AND next_on=$4::date", p.ID, next, ended, p.Next)
		if err != nil || t.RowsAffected() == 0 {
			return err
		}
		// Written early, it still carries the day it belongs to.
		err = tx.QueryRow(ctx, `INSERT INTO bills(company_id,title,contact_id,deal_id,quote_id,plan_id,owner_id,currency,lang,items,discount,tax,tax_in,intro,terms,total,to_email,date,due,period)
			SELECT p.company_id,p.title,p.contact_id,p.deal_id,p.quote_id,p.id,p.owner_id,p.currency,p.lang,p.items,p.discount,p.tax,p.tax_in,p.intro,p.terms,p.total,$2,$3::date,$3::date+p.due_days,$4 FROM bill_plans p WHERE p.id=$1 ON CONFLICT DO NOTHING RETURNING id`, p.ID, p.Mail, p.Next, period).Scan(&n)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil || n == 0 {
		return err
	}
	b, err := readBill(ctx, s.DB.Sys, "b.id=$1", n)
	if err != nil {
		return err
	}
	s.billLog(ctx, s.DB.Sys, b, "from_plan", 0, "", period)
	s.changed("bill_plans", b.Company)
	s.changed("bills", b.Company)
	if !p.Send || early {
		s.tellBill(ctx, b, "The invoice “"+p.Title+"” is ready. Look at it and send it")
		return nil
	}
	if err = s.issueBill(ctx, b, quoteSend{Way: "email", To: p.Mail}, 0, ""); err != nil {
		why := err.Error()
		var e *Err
		if errors.As(err, &e) {
			why = e.Message
		}
		s.DB.Sys.Exec(ctx, "UPDATE bill_plans SET problem=$2 WHERE id=$1", p.ID, cutRunes(why, 300))
		s.tellBill(ctx, b, "The invoice “"+p.Title+"” could not be sent: "+why)
	}
	return nil
}

// ── the paper ──

func (s *Server) billRows(b *bill, d *quoteDoc) (rows [][3]string) {
	if b.Kind == "credit" || b.Paid <= 0 && b.Credited <= 0 {
		return nil
	}
	if b.Paid > 0 {
		rows = append(rows, [3]string{d.t("paid"), "−" + cash(b.Paid, d.Currency), ""})
	}
	if b.Credited > 0 {
		rows = append(rows, [3]string{d.t("credited"), "−" + cash(b.Credited, d.Currency), ""})
	}
	return append(rows, [3]string{d.t("left"), cash(max(0, roundIn(b.Total-b.Paid-b.Credited, d.Currency)), d.Currency), "1"})
}

func (d *quoteDoc) billFacts() [][2]string {
	day := func(t string) string {
		if v, err := time.Parse("2006-01-02", t); err == nil {
			return dateIn(v, d.Lang)
		}
		return ""
	}
	l := [][2]string{{d.t("date"), day(d.Date)}, {d.t("due"), day(d.Due)}, {d.t("period"), d.Period}, {d.t("of"), d.Of}, {d.t("ref"), d.Ref}}
	return slices.DeleteFunc(l, func(f [2]string) bool { return f[1] == "" })
}

func (s *Server) billPDF(ctx context.Context, b *bill, d *quoteDoc) ([]byte, error) {
	v := d.view()
	bits := paperBits{Name: d.t(b.Kind), Facts: d.billFacts(), Rows: s.billRows(b, d), Done: true}
	if b.left() > 0 {
		bits.Link, bits.LinkText = s.billURL(b), d.t("pay_here")+": "+s.billURL(b)
	}
	return s.paperPDF(ctx, b.Company, d, v, bits)
}

func (s *Server) billFile(w http.ResponseWriter, ctx context.Context, b *bill, d *quoteDoc) error {
	f, err := s.billPDF(ctx, b, d)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "application/pdf")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Content-Disposition", `attachment; filename="`+fileWord(first(b.Label, "invoice"))+`.pdf"`)
	_, err = w.Write(f)
	return err
}

func (s *Server) billHTML(ctx context.Context, b *bill, d *quoteDoc, more M) (string, error) {
	v := d.view()
	words := map[string]string{}
	for _, l := range []map[string]string{quoteWords["en"], billWords["en"], quoteWords[d.Lang], billWords[d.Lang]} {
		for k, t := range l {
			words[k] = t
		}
	}
	v["B"], v["T"], v["Look"], v["Preview"], v["Name"], v["Facts"], v["Rows"], v["Plain"], v["LookKey"] = b, words, s.brand(ctx, b.Company).page(), false, d.t(b.Kind), d.billFacts(), s.billRows(b, d), d.plain(), s.billLook(b)
	v["Late"], v["Nonce"], v["PayNow"] = b.late(), "", ""
	if left := b.left(); left > 0 {
		v["Left"] = cash(left, d.Currency)
		if l, err := s.ways(ctx, b.Company, []int64{}, d.Currency); err == nil && len(l) > 0 {
			v["PayNow"] = strings.ReplaceAll(d.t("pay"), "{{sum}}", cash(left, d.Currency))
		}
	}
	for k, x := range more {
		v[k] = x
	}
	var out bytes.Buffer
	err := billTmpl.Execute(&out, v)
	return out.String(), err
}

func (s *Server) billPublic() {
	open := func(f func(w http.ResponseWriter, r *http.Request, b *bill, d *quoteDoc, look bool) error) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			ctx := r.Context()
			b, err := readBill(ctx, s.DB.Sys, "b.code=$1 AND c.status<>'suspended' AND 'crm'=ANY(c.modules)", r.PathValue("code"))
			look := err == nil && secure.Equal(r.URL.Query().Get("look"), s.billLook(b))
			var d *quoteDoc
			if err == nil {
				if d, err = b.shown(); err != nil && look {
					d, err = s.buildBill(ctx, b)
				}
			}
			if err != nil {
				w.Header().Set("X-Robots-Tag", "noindex")
				http.Error(w, "This link does not exist.", 404)
				return nil
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
			return f(w, r, b, d, look)
		}
	}
	s.public("GET /bill/{code}", open(func(w http.ResponseWriter, r *http.Request, b *bill, d *quoteDoc, look bool) error {
		nonce := secure.Token(16)
		my := ""
		if !look {
			my, _ = s.acctOf(r, b.Company)
		}
		page, err := s.billHTML(r.Context(), b, d, M{"Preview": look, "Nonce": nonce, "My": my})
		if err != nil {
			return err
		}
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Robots-Tag", "noindex")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; script-src 'nonce-"+nonce+"'; connect-src 'self'; form-action 'self'; frame-ancestors 'self'; base-uri 'none'")
		_, err = w.Write([]byte(page))
		return err
	}))
	s.public("GET /bill/{code}/file.pdf", open(func(w http.ResponseWriter, r *http.Request, b *bill, d *quoteDoc, look bool) error {
		if !d.plain() {
			http.Redirect(w, r, "/bill/"+b.Code+map[bool]string{true: "?look=" + r.URL.Query().Get("look")}[look], http.StatusSeeOther)
			return nil
		}
		return s.billFile(w, r.Context(), b, d)
	}))
	s.public("POST /bill/{code}/seen", open(func(w http.ResponseWriter, r *http.Request, b *bill, d *quoteDoc, look bool) error {
		if !look && s.limits.ok("bill-seen:"+b.Code+s.ip(r), 20, time.Minute) {
			if _, err := s.DB.Sys.Exec(r.Context(), "UPDATE bills SET opened_at=coalesce(opened_at,now()),seen_at=now(),opens=opens+1 WHERE id=$1", b.ID); err != nil {
				return err
			}
			if b.OpenedAt == nil {
				s.billLog(r.Context(), s.DB.Sys, b, "opened", 0, d.To.Name, "")
				s.billEmit(r.Context(), b, "invoice.opened", nil)
			}
			s.changed("bills", b.Company)
		}
		w.WriteHeader(204)
		return nil
	}))
	s.public("POST /bill/{code}", open(func(w http.ResponseWriter, r *http.Request, b *bill, d *quoteDoc, look bool) error {
		to := "/bill/" + b.Code
		if !look && s.limits.ok("bill:"+b.Code, 40, time.Hour) {
			p, err := s.billPayment(r.Context(), b, d)
			var e *Err
			if err == nil {
				to = "/pay/" + p.Code
			} else if !errors.As(err, &e) {
				return err
			}
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
		return nil
	}))
}
