package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

var billEvery = []string{"week", "month", "quarter", "half", "year"}

// billChecked counts the lines after a change and writes the sum.
func billChecked(h *hook, table string) error {
	ctx, d := h.R.Context(), &quoteDoc{}
	var raw []byte
	var contact *int64
	if err := h.Tx.QueryRow(ctx, "SELECT items,discount::float8,tax::float8,tax_in,currency,contact_id FROM "+table+" WHERE id=$1", h.Row).Scan(&raw, &d.Discount, &d.Tax, &d.TaxIn, &d.Currency, &contact); err != nil {
		return err
	}
	if json.Unmarshal(raw, &d.Items) != nil {
		return badField("items", "The items are not in the right format.")
	}
	d.Items = billItems(d.Items)
	if err := d.check(); err != nil {
		return err
	}
	if pricesAgain(h) {
		if _, _, err := listPrices(ctx, h.Tx, h.ID.Company, contact, d, false); err != nil {
			return err
		}
	}
	_, err := h.Tx.Exec(ctx, "UPDATE "+table+" SET items=$2,currency=$3,total=$4,updated_at=now() WHERE id=$1", h.Row, mustJSON(d.Items), d.Currency, d.sums().Total)
	return err
}

func billDefaults(h *hook) error {
	ctx := h.R.Context()
	q, err := h.S.quoteSetup(ctx, h.ID.Company)
	if err != nil {
		return err
	}
	u, err := h.S.billSetup(ctx, h.ID.Company)
	if err != nil {
		return err
	}
	for k, v := range map[string]string{"lang": billLang(q.Lang), "currency": q.Currency, "intro": u.Intro, "terms": u.Terms, "tax": num2(q.Tax), "tax_in": fmt.Sprint(q.TaxIn)} {
		if _, ok := h.Vals[k]; !ok && v != "" {
			h.Vals[k] = v
		}
	}
	if _, ok := h.Vals["owner_id"]; !ok && h.ID.User != 0 {
		h.Vals["owner_id"] = itoa(h.ID.User)
	}
	return nil
}

func billResources() {
	langs := []string{"en", "es", "fr"}
	lines := []Field{f("items", "Items", "json").D([]any{}), f("discount", "Discount (%)", "num").D(0).B(0, 100), f("tax", "Tax (%)", "num").B(0, 100), f("tax_in", "Prices include the tax", "bool"), f("currency", "Currency", "text"), f("lang", "Language", "enum").E(langs...), f("intro", "Text at the top", "long"), f("terms", "Terms", "long"), f("notes", "Notes for the team", "long")}
	who := []Field{f("title", "Title", "text").L(), f("contact_id", "Customer", "ref").To("contacts").L(), f("deal_id", "Deal", "ref").To("deals"), f("owner_id", "Looked after by", "ref").To("users").L()}
	define(&Resource{Name: "bills", Module: "crm", Label: "Customer invoices", One: "invoice", Table: "bills", View: "bills.view", Edit: "bills.edit", Search: []string{"title", "label", "ref"}, Find: []string{"(SELECT k.name FROM contacts k WHERE k.id=t.contact_id)"}, Order: "t.id DESC", Empty: "Write the first invoice, or let an accepted quote do it.",
		Extra:  "t.code,t.number,t.label,t.total::float8 AS total,t.paid::float8 AS paid,t.credited::float8 AS credited",
		Fields: slices.Concat(who, lines, []Field{f("date", "Date", "date").L(), f("due", "Due", "date").L(), f("ref", "Order of the customer", "text"), f("remind", "Send reminders", "bool").D(true), f("kind", "Kind", "enum").E("invoice", "credit").RO().L(), f("status", "Status", "enum").E("draft", "open", "paid", "void").RO().L(), f("sent_at", "Sent", "ts").RO().L(), f("opened_at", "Opened", "ts").RO(), f("paid_at", "Paid on", "ts").RO(), f("created_at", "Created", "ts").RO()}),
		Before: func(h *hook) error {
			if h.New {
				return billDefaults(h)
			}
			var state string
			if h.Tx.QueryRow(h.R.Context(), "SELECT status FROM bills WHERE id=$1 FOR UPDATE", h.Row).Scan(&state) != nil {
				return notFound()
			}
			if state != "draft" {
				for k := range h.Vals {
					if !slices.Contains([]string{"notes", "remind", "owner_id"}, k) {
						return conflict("The customer has this invoice, so it cannot change any more. Write a credit note, or cancel it and make a copy.")
					}
				}
			}
			return nil
		},
		After: func(h *hook) error {
			var state string
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT status FROM bills WHERE id=$1", h.Row).Scan(&state); err != nil || state != "draft" {
				return err
			}
			return billChecked(h, "bills")
		},
		Remove: func(h *hook) error {
			var state string
			h.Tx.QueryRow(h.R.Context(), "SELECT status FROM bills WHERE id=$1", h.Row).Scan(&state)
			if state != "draft" {
				return conflict("This invoice has a number, so it stays. You can cancel it.")
			}
			return nil
		}})
	define(&Resource{Name: "bill_plans", Module: "crm", Label: "Repeating invoices", One: "repeating invoice", Table: "bill_plans", View: "bills.view", Edit: "bills.edit", Search: []string{"title"}, Find: []string{"(SELECT k.name FROM contacts k WHERE k.id=t.contact_id)"}, Order: "t.status,t.next_on", Empty: "For a fee that comes back each month: care, rent, a subscription.",
		Extra:  "t.total::float8 AS total,t.quote_id,t.problem",
		Fields: slices.Concat(who, lines, []Field{f("every", "How often", "enum").E(billEvery...).D("month").L(), f("first_on", "First invoice", "date").R(), f("next_on", "Next invoice", "date").RO().L(), f("ends_on", "Last day", "date"), f("most", "How many times", "int").B(1, 1200), f("made", "Written", "int").RO().L(), f("due_days", "Days to pay", "int").D(14).B(0, 365), f("send", "Send by itself", "bool"), f("status", "Status", "enum").E("on", "paused", "ended").RO().L(), f("created_at", "Created", "ts").RO()}),
		Before: func(h *hook) error {
			if h.New {
				if v, ok := h.Vals["title"].(string); !ok || strings.TrimSpace(v) == "" {
					return badField("title", "Give it a title. The customer sees it.")
				}
				return billDefaults(h)
			}
			return nil
		},
		After: func(h *hook) error {
			var contact, most *int64
			var first, today time.Time
			var ends, next *time.Time
			var every, status string
			var made int64
			tz := h.S.zoneOf(h.R.Context(), h.ID.Company)
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT contact_id,first_on::timestamp,ends_on::timestamp,next_on::timestamp,every,most,made,status,(now() AT TIME ZONE $2)::date::timestamp FROM bill_plans WHERE id=$1", h.Row, tz).Scan(&contact, &first, &ends, &next, &every, &most, &made, &status, &today); err != nil {
				return err
			}
			switch {
			case contact == nil:
				return badField("contact_id", "Choose the customer.")
			case ends != nil && ends.Before(first):
				return badField("ends_on", "The last day is before the first one.")
			case h.New && first.Before(today.AddDate(-1, 0, 0)):
				return badField("first_on", "Choose a day in the last year or later.")
			}
			// A new day or rhythm counts from the first day again, and never writes an invoice for a day that already has one.
			if _, a := h.Vals["first_on"]; h.New || a || h.Vals["every"] != nil {
				var last *time.Time
				h.Tx.QueryRow(h.R.Context(), "SELECT max(date)::timestamp FROM bills WHERE plan_id=$1", h.Row).Scan(&last)
				n := first
				if last != nil && !n.After(*last) {
					n = planAfter(first, every, *last)
				}
				next = &n
			}
			over := most != nil && made >= *most || ends != nil && next != nil && next.After(*ends)
			if _, err := h.Tx.Exec(h.R.Context(), "UPDATE bill_plans SET next_on=CASE WHEN $3 THEN NULL ELSE $2::date END,status=CASE WHEN $3 THEN 'ended' WHEN status='ended' AND $2::date IS NOT NULL THEN 'on' ELSE status END WHERE id=$1", h.Row, next, over); err != nil {
				return err
			}
			return billChecked(h, "bill_plans")
		}})
}

// billStateOf is what people call the state: late and partly paid follow from the day and the money.
func billStateOf(today string) string {
	return "CASE WHEN b.kind='credit' AND b.status<>'draft' THEN 'credit' WHEN b.status='open' AND b.due<" + today + " THEN 'late' WHEN b.status='open' AND b.paid+b.credited>0 THEN 'part' ELSE b.status END"
}

const billLeft = "CASE WHEN b.kind='invoice' AND b.status='open' THEN greatest(0,b.total-b.paid-b.credited) ELSE 0 END"

func (s *Server) ownBill(r *http.Request, id *Ident) (*bill, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	b, err := readBill(r.Context(), s.DB.Sys, "b.id=$1 AND b.company_id=$2", n, id.Company)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound()
	}
	return b, err
}

func (s *Server) customerBillRoutes() {
	h := s.handle
	one := func(f func(r *http.Request, id *Ident, b *bill) (any, error)) handler {
		return func(r *http.Request, id *Ident) (any, error) {
			b, err := s.ownBill(r, id)
			if err != nil {
				return nil, err
			}
			return f(r, id, b)
		}
	}
	h("GET /api/bill-list", "bills.view", s.billList)
	h("GET /api/bills/{id}", "bills.view", one(s.billSee))
	h("POST /api/bills/preview", "bills.view", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			quoteDraft
			Date   string `json:"date"`
			Due    string `json:"due"`
			Ref    string `json:"ref"`
			Period string `json:"period"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		ctx := r.Context()
		b := &bill{Company: id.Company, Kind: "invoice", Status: "draft", Lang: billLang(in.Lang), Title: in.Title, Contact: in.Contact, Owner: in.Owner, Items: in.Items, Discount: in.Discount, Tax: in.Tax, TaxIn: in.TaxIn, Currency: in.Currency, Intro: in.Intro, Terms: in.Terms, Ref: in.Ref, Period: in.Period}
		if b.Today, _ = time.Parse("2006-01-02", time.Now().In(s.locationOf(ctx, id.Company)).Format("2006-01-02")); b.Items == nil {
			b.Items = []byte("[]")
		}
		if t, err := time.Parse("2006-01-02", in.Date); err == nil {
			b.Date = &t
		}
		if t, err := time.Parse("2006-01-02", in.Due); err == nil {
			b.Due = &t
		}
		d, err := s.buildBill(ctx, b)
		if err != nil {
			return nil, err
		}
		out := M{"error": ""}
		if err := d.check(); err != nil {
			out["error"] = err.Error()
			d.Items = slices.DeleteFunc(d.Items, func(i quoteItem) bool { return i.Name == "" })
		}
		if err = s.previewPrices(r, id, in.Contact, d, out); err != nil {
			return nil, err
		}
		out["sums"], out["due"] = d.sums(), d.Due
		out["html"], err = s.billHTML(ctx, b, d, M{"Preview": true, "Left": cash(d.sums().Total, d.Currency)})
		return out, err
	})
	h("GET /api/bills/{id}/page", "bills.view", one(func(r *http.Request, id *Ident, b *bill) (any, error) {
		d, err := b.shown()
		if err != nil {
			if d, err = s.buildBill(r.Context(), b); err != nil {
				return nil, err
			}
		}
		page, err := s.billHTML(r.Context(), b, d, nil)
		return M{"html": page}, err
	}))
	h("GET /api/bills/{id}/file.pdf", "bills.view", one(func(r *http.Request, id *Ident, b *bill) (any, error) {
		d, err := b.shown()
		if err != nil {
			if d, err = s.buildBill(r.Context(), b); err != nil {
				return nil, err
			}
		}
		if !d.plain() {
			return nil, conflict("Open the page of the customer and print it there. The file cannot show these letters.")
		}
		return fileReply(func(w http.ResponseWriter, r *http.Request) {
			if err := s.billFile(w, r.Context(), b, d); err != nil {
				writeErr(w, r, err)
			}
		}), nil
	}))
	h("POST /api/bills/{id}/{act}", "bills.edit", one(s.billAct))
	h("POST /api/quotes/{id}/invoice", "bills.edit", func(r *http.Request, id *Ident) (any, error) {
		q, err := s.ownQuote(r, id)
		if err != nil {
			return nil, err
		}
		d, err := q.shown()
		if err != nil {
			return nil, conflict("The customer has not accepted this quote yet.")
		}
		if q.Contact == nil {
			return nil, conflict("This quote has no customer. Choose one first.")
		}
		n, err := s.billFromQuote(r.Context(), q, d, id.User)
		if err != nil {
			return nil, err
		}
		if _, err = s.plansFromQuote(r.Context(), q, d, false); err != nil {
			return nil, err
		}
		s.audit(r, id, "made from a quote", "bills", n, M{"quote": q.ID})
		return M{"id": n}, nil
	})
	h("GET /api/bill-plan-list", "bills.view", s.billPlans)
	h("POST /api/bill-plans/{id}/{act}", "bills.edit", s.billPlanAct)
	h("GET /api/bill-setup", "bills.view", func(r *http.Request, id *Ident) (any, error) {
		u, err := s.billSetup(r.Context(), id.Company)
		if err != nil {
			return nil, err
		}
		q, err := s.quoteSetup(r.Context(), id.Company)
		if err != nil {
			return nil, err
		}
		ways, _ := s.ways(r.Context(), id.Company, []int64{}, q.Currency)
		var next int
		s.DB.Sys.QueryRow(r.Context(), "SELECT greatest($2::int,coalesce(max(number),0)+1) FROM bills WHERE company_id=$1 AND kind='invoice'", id.Company, u.Start).Scan(&next)
		return M{"setup": u, "ways": len(ways), "next": next, "currency": q.Currency, "tax": q.Tax, "tax_in": q.TaxIn, "tax_name": q.TaxName, "lang": billLang(q.Lang), "seller": first(q.SellName, s.brand(r.Context(), id.Company).Customer), "seller_full": q.SellAddress != ""}, nil
	})
	h("PUT /api/bill-setup", "settings.edit", s.billSetupSave)
	s.billPublic()
	s.billAPI()
}

func (s *Server) locationOf(ctx context.Context, company int64) *time.Location {
	l, err := time.LoadLocation(s.zoneOf(ctx, company))
	if err != nil {
		return time.UTC
	}
	return l
}

func (s *Server) billList(r *http.Request, id *Ident) (any, error) {
	ctx, v := r.Context(), r.URL.Query()
	n, skip := qInt(r, "limit", 50, 200), max(0, qInt(r, "skip", 0, 1e6))
	cur, today := s.span(r, id).cur, time.Now().In(s.locationOf(ctx, id.Company)).Format("2006-01-02")
	out, state := M{"currency": cur}, billStateOf("$7::text::date")
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		const w = " FROM bills b LEFT JOIN contacts k ON k.id=b.contact_id LEFT JOIN organizations o ON o.id=k.org_id WHERE ($1='' OR b.title ILIKE '%'||$1||'%' OR b.label ILIKE '%'||$1||'%' OR b.ref ILIKE '%'||$1||'%' OR k.name ILIKE '%'||$1||'%' OR k.email ILIKE '%'||$1||'%' OR o.name ILIKE '%'||$1||'%') AND ($2::bigint=0 OR b.owner_id=$2) AND ($3::bigint=0 OR b.deal_id=$3) AND ($4::bigint=0 OR b.contact_id=$4) AND ($5::bigint=0 OR b.plan_id=$5) AND ($6::bigint=0 OR b.quote_id=$6) AND $7::text<>''"
		args := []any{strings.TrimSpace(v.Get("q")), atoi(v.Get("owner")), atoi(v.Get("deal")), atoi(v.Get("contact")), atoi(v.Get("plan")), atoi(v.Get("quote")), today}
		if v.Get("owner") == "me" {
			args[1] = id.User
		}
		if out["counts"], err = db.List(ctx, tx, "SELECT "+state+" AS state,count(*) AS n,coalesce(sum("+inCur("CASE WHEN b.status='open' THEN "+billLeft+" ELSE b.total END", "b.currency", "$8")+"),0)::float8 AS value"+w+" GROUP BY 1", append(args[:7:7], cur)...); err != nil {
			return
		}
		out["rows"], err = db.List(ctx, tx, "SELECT b.id,b.kind,b.label,b.title,"+state+" AS state,b.currency,b.total::float8 AS total,b.paid::float8 AS paid,b.credited::float8 AS credited,("+billLeft+")::float8 AS left,b.date,b.due,b.sent_at,b.opened_at,b.opens,b.reminded,b.deal_id,b.quote_id,b.plan_id,b.contact_id,k.name AS contact,coalesce(o.name,k.organization) AS org,(SELECT name FROM users WHERE id=b.owner_id) AS owner"+w+" AND ($8::text='' OR "+state+"=$8 OR $8='open' AND "+state+"='part') ORDER BY b.status='draft' DESC,CASE WHEN $8::text='late' THEN b.due END,b.date DESC NULLS FIRST,b.id DESC LIMIT $9 OFFSET $10", append(args[:7:7], v.Get("state"), n+1, skip)...)
		return
	})
	if err != nil {
		return nil, err
	}
	var rows []json.RawMessage
	json.Unmarshal(out["rows"].(json.RawMessage), &rows)
	if out["more"] = int64(len(rows)) > n; int64(len(rows)) > n {
		out["rows"] = rows[:n]
	}
	return out, nil
}

func (s *Server) billSee(r *http.Request, id *Ident, b *bill) (any, error) {
	ctx := r.Context()
	row, err := db.One(ctx, s.DB.Sys, "SELECT b.*,"+billStateOf("$2::text::date")+" AS state,(SELECT name FROM users WHERE id=b.owner_id) AS owner,(SELECT title FROM deals WHERE id=b.deal_id) AS deal,(SELECT u.prefix||q.number FROM quotes q JOIN quote_setup u ON u.company_id=q.company_id WHERE q.id=b.quote_id) AS quote,(SELECT title FROM bill_plans WHERE id=b.plan_id) AS plan,(SELECT label FROM bills x WHERE x.id=b.credit_of) AS of_label,k.name AS contact,k.email AS contact_email,k.phone AS contact_phone FROM bills b LEFT JOIN contacts k ON k.id=b.contact_id WHERE b.id=$1", b.ID, dayISO(&b.Today))
	if err != nil {
		return nil, err
	}
	m := M{}
	json.Unmarshal(row, &m)
	delete(m, "doc")
	delete(m, "company_id")
	d, err := b.shown()
	if err != nil {
		if d, err = s.buildBill(ctx, b); err != nil {
			return nil, err
		}
	}
	link, company := s.billURL(b), s.brand(ctx, b.Company).Customer
	say := func(k string) string { return b.say(d, d.t(k), link, company) }
	words := M{"subject": say("m_send"), "text": say("m_send_t"), "sms": say("sms")}
	if b.Kind == "credit" {
		words = M{"subject": say("m_credit"), "text": say("m_credit_t"), "sms": say("sms_credit")}
	} else if b.late() {
		words["subject"], words["text"] = say("m_late"), say("m_late_t")
	}
	out := M{"bill": m, "number": d.Number, "url": link, "look": link + "?look=" + s.billLook(b), "words": words, "sums": d.sums(), "due": d.Due, "left": b.left(), "file": d.plain(), "chat": false, "back": max(0, roundIn(b.Paid+b.Credited-b.Total, b.Currency))}
	if b.Contact != nil {
		var ok bool
		s.DB.Sys.QueryRow(ctx, "SELECT exists(SELECT 1 FROM conversations WHERE company_id=$1 AND contact_id=$2 AND kind='dm')", b.Company, *b.Contact).Scan(&ok)
		out["chat"] = ok && id.moduleOn(chatMod)
	}
	var sms bool
	s.DB.Sys.QueryRow(ctx, "SELECT (exists(SELECT 1 FROM sms_services WHERE enabled AND (company_id=$1 OR company_id IS NULL)) OR exists(SELECT 1 FROM rcs_senders WHERE company_id=$1 AND enabled AND use='all')) AND EXISTS(SELECT 1 FROM companies WHERE id=$1 AND 'outreach'=ANY(modules))", b.Company).Scan(&sms)
	out["sms"] = sms
	for k, sql := range map[string]string{
		"events":   "SELECT e.id,e.at,e.kind,e.note,coalesce((SELECT name FROM users WHERE id=e.user_id),e.who) AS who FROM bill_events e WHERE e.bill_id=$1 ORDER BY e.id DESC LIMIT 200",
		"payments": "SELECT p.id,p.code,p.amount::float8 AS amount,p.currency,p.status,p.reference,coalesce(nullif(p.by_hand,''),(SELECT name FROM pay_methods m WHERE m.id=p.method_id)) AS way,p.paid_at,p.created_at FROM payments p WHERE (p.bill_id=$1 OR p.quote_id=(SELECT quote_id FROM bills WHERE id=$1 AND plan_id IS NULL)) AND p.status<>'cancelled' ORDER BY p.id DESC LIMIT 50",
		"credits":  "SELECT id,label,total::float8 AS total,currency,date FROM bills WHERE credit_of=$1 ORDER BY id",
	} {
		if out[k], err = db.List(ctx, s.DB.Sys, sql, b.ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Server) billAct(r *http.Request, id *Ident, b *bill) (any, error) {
	ctx := r.Context()
	var in struct {
		quoteSend
		Amount float64 `json:"amount"`
		By     string  `json:"by"`
		Ref    string  `json:"reference"`
		Day    string  `json:"day"`
		Note   string  `json:"note"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	act := r.PathValue("act")
	in.Note = strings.TrimSpace(in.Note)
	out := M{"ok": true}
	var err error
	switch act {
	case "send":
		err = s.issueBill(ctx, b, in.quoteSend, id.User, id.Name)
	case "pay": // money that came another way
		d, e := b.shown()
		if e != nil {
			return nil, conflict("Send the invoice first, or copy its link.")
		}
		err = s.billHand(ctx, b, d, in.Amount, in.By, in.Ref, in.Day, id.User, id.Name)
	case "pay-link":
		d, e := b.shown()
		if e != nil {
			return nil, conflict("Send the invoice first, or copy its link.")
		}
		p, e := s.billPayment(ctx, b, d)
		if e != nil {
			return nil, e
		}
		return M{"url": s.payURL(p)}, nil
	case "credit":
		if in.Way = first(in.Way, "link"); b.ToEmail == "" && in.Way == "email" {
			in.Way = "link"
		}
		out["id"], err = s.creditBill(ctx, b, in.Amount, in.Note, in.Way, id.User, id.Name)
	case "void":
		if b.Kind != "invoice" || b.Status != "open" || b.Paid > 0 || b.Credited > 0 {
			return nil, conflict("Only an open invoice without a payment can be cancelled. Write a credit note.")
		}
		t, e := s.DB.Sys.Exec(ctx, "UPDATE bills SET status='void',updated_at=now() WHERE id=$1 AND status='open' AND paid=0 AND credited=0", b.ID)
		if e != nil {
			return nil, e
		} else if t.RowsAffected() == 0 {
			return nil, conflict("The state of this invoice has changed. Load the page again.")
		}
		s.DB.Sys.Exec(ctx, "UPDATE payments SET status='cancelled' WHERE bill_id=$1 AND status='open'", b.ID)
		err = s.billLog(ctx, s.DB.Sys, b, "void", id.User, id.Name, in.Note)
	case "due": // more time for the customer
		t, e := time.Parse("2006-01-02", in.Day)
		if e != nil || b.Date != nil && t.Before(*b.Date) {
			return nil, badField("day", "Choose a day after the day of the invoice.")
		}
		if b.Kind != "invoice" || b.Status != "open" {
			return nil, conflict("Only an open invoice has a day it is due.")
		}
		if _, err = s.DB.Sys.Exec(ctx, "UPDATE bills b SET due=$2::date,doc=jsonb_set(b.doc,'{due}',to_jsonb($2::date::text)),late_told=$2::date<$3::date,reminded=(SELECT count(*) FROM bill_setup u,unnest(u.remind_days) x WHERE u.company_id=b.company_id AND $2::date+x<=$3::date),updated_at=now() WHERE id=$1", b.ID, t, b.Today); err == nil {
			err = s.billLog(ctx, s.DB.Sys, b, "due", id.User, id.Name, in.Day)
		}
	case "copy":
		var n int64
		err = s.DB.Sys.QueryRow(ctx, "INSERT INTO bills(company_id,title,contact_id,deal_id,owner_id,currency,lang,items,discount,tax,tax_in,intro,terms,notes,ref,total) SELECT company_id,title,contact_id,deal_id,$2,currency,lang,items,discount,tax,tax_in,intro,terms,notes,ref,total FROM bills WHERE id=$1 AND kind='invoice' RETURNING id", b.ID, null(id.User)).Scan(&n)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, conflict("A credit note cannot be copied.")
		}
		out["id"] = n
	default:
		return nil, notFound()
	}
	if err != nil {
		return nil, err
	}
	s.changed("bills", b.Company)
	s.audit(r, id, "invoice "+act, "bills", b.ID, M{"way": in.Way, "to": in.To, "note": in.Note, "amount": in.Amount})
	return out, nil
}

func (s *Server) billPlans(r *http.Request, id *Ident) (any, error) {
	cur, out := s.span(r, id).cur, M{}
	out["currency"] = cur
	const month = "(CASE p.every WHEN 'week' THEN p.total*52/12 WHEN 'month' THEN p.total WHEN 'quarter' THEN p.total/3 WHEN 'half' THEN p.total/6 ELSE p.total/12 END)"
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if out["totals"], err = db.One(r.Context(), tx, "SELECT count(*) FILTER (WHERE status='on') AS active,count(*) FILTER (WHERE status='paused') AS paused,count(*) FILTER (WHERE status='ended') AS ended,coalesce(sum("+inCur(month, "p.currency", "$1")+") FILTER (WHERE status='on'),0)::float8 AS monthly,count(*) FILTER (WHERE problem<>'') AS problems FROM bill_plans p", cur); err != nil {
			return
		}
		out["rows"], err = db.List(r.Context(), tx, "SELECT p.id,p.title,p.every,p.total::float8 AS total,p.currency,p.next_on,p.ends_on,p.made,p.most,p.send,p.status,p.problem,p.quote_id,p.contact_id,k.name AS contact,(SELECT o.name FROM organizations o WHERE o.id=k.org_id) AS org,(SELECT coalesce(sum(b.total-b.credited),0)::float8 FROM bills b WHERE b.plan_id=p.id AND b.status IN ('open','paid')) AS billed,(SELECT coalesce(sum("+billLeft+"),0)::float8 FROM bills b WHERE b.plan_id=p.id) AS left FROM bill_plans p LEFT JOIN contacts k ON k.id=p.contact_id WHERE ($1::bigint=0 OR p.contact_id=$1) ORDER BY p.status='ended',p.next_on NULLS LAST,p.id DESC LIMIT 500", qInt(r, "contact", 0, 1<<62))
		return
	})
	return out, err
}

func (s *Server) billPlanAct(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT p.id,p.company_id,p.every,p.first_on::timestamp,coalesce(p.next_on,p.first_on)::timestamp,p.ends_on::timestamp,p.made,p.most,p.send,p.due_days,p.title,coalesce(k.email,''),p.lang FROM bill_plans p LEFT JOIN contacts k ON k.id=p.contact_id WHERE p.id=$1 AND p.company_id=$2", n, id.Company)
	if err != nil {
		return nil, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[billPlan])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound()
	} else if err != nil {
		return nil, err
	}
	today, _ := time.Parse("2006-01-02", time.Now().In(s.locationOf(ctx, id.Company)).Format("2006-01-02"))
	act := r.PathValue("act")
	switch act {
	case "pause":
		_, err = s.DB.Sys.Exec(ctx, "UPDATE bill_plans SET status='paused',updated_at=now() WHERE id=$1 AND status='on'", n)
	case "resume": // what fell into the pause is not written afterwards
		next := p.Next
		if next.Before(today) {
			next = planAfter(p.First, p.Every, today.AddDate(0, 0, -1))
		}
		if p.Ends != nil && next.After(*p.Ends) {
			return nil, conflict("The last day is over. Choose a later one first.")
		}
		_, err = s.DB.Sys.Exec(ctx, "UPDATE bill_plans SET status='on',next_on=$2::date,updated_at=now() WHERE id=$1 AND status='paused'", n, next)
	case "end":
		_, err = s.DB.Sys.Exec(ctx, "UPDATE bill_plans SET status='ended',next_on=NULL,updated_at=now() WHERE id=$1", n)
	case "now": // the next one a little earlier
		before := p.Made
		if err = s.planRun(ctx, &p, true); err == nil {
			var made int
			var bill int64
			s.DB.Sys.QueryRow(ctx, "SELECT made,coalesce((SELECT max(id) FROM bills WHERE plan_id=p.id),0) FROM bill_plans p WHERE id=$1", n).Scan(&made, &bill)
			if made == before {
				return nil, conflict("This repeating invoice is not running.")
			}
			s.audit(r, id, "wrote early", "bill_plans", n, nil)
			return M{"id": bill}, nil
		}
	default:
		return nil, notFound()
	}
	if err != nil {
		return nil, err
	}
	s.changed("bill_plans", id.Company)
	s.audit(r, id, "repeating invoice "+act, "bill_plans", n, nil)
	return M{"ok": true}, nil
}

func (s *Server) billSetupSave(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	u, err := s.billSetup(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	if err = body(r, u); err != nil {
		return nil, err
	}
	u.Prefix, u.Credit = strings.TrimSpace(u.Prefix), strings.TrimSpace(u.Credit)
	var last int
	s.DB.Sys.QueryRow(ctx, "SELECT coalesce(max(number),0) FROM bills WHERE company_id=$1 AND kind='invoice'", id.Company).Scan(&last)
	switch {
	case len([]rune(u.Prefix)) > 12:
		return nil, badField("prefix", "At most 12 letters.")
	case len([]rune(u.Credit)) > 12:
		return nil, badField("credit_prefix", "At most 12 letters.")
	case u.Prefix == u.Credit:
		return nil, badField("credit_prefix", "Credit notes need another beginning than invoices.")
	case u.Start < 1 || u.Start > 1e9:
		return nil, badField("start_no", "Enter a number above 0.")
	case u.Due < 0 || u.Due > 365:
		return nil, badField("due_days", "Enter a number of days up to 365.")
	case len(u.Remind) > 8 || !slices.IsSorted(u.Remind) || slices.ContainsFunc(u.Remind, func(d int32) bool { return d < -90 || d > 365 }):
		return nil, badField("remind_days", "Enter at most 8 numbers of days, the smallest first.")
	case !slices.Contains([]string{"no", "draft", "send"}, u.OnQuote):
		return nil, badField("on_quote", "Choose what happens.")
	case !slices.Contains([]string{"no", "draft", "send"}, u.Repeat):
		return nil, badField("repeat_quote", "Choose what happens.")
	case len(u.Intro) > 10000 || len(u.Terms) > 60000:
		return nil, bad("One of the texts is too long.")
	}
	if u.Remind == nil {
		u.Remind = []int32{}
	}
	if _, err = s.DB.Sys.Exec(ctx, "UPDATE bill_setup SET prefix=$2,credit_prefix=$3,start_no=$4,due_days=$5,intro=$6,terms=$7,remind_days=$8,on_quote=$9,repeat_quote=$10,attach=$11,thanks=$12 WHERE company_id=$1", id.Company, u.Prefix, u.Credit, u.Start, u.Due, u.Intro, u.Terms, u.Remind, u.OnQuote, u.Repeat, u.Attach, u.Thanks); err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "bill_setup", id.Company, nil)
	return M{"setup": u, "next": max(last+1, u.Start)}, nil
}

// ── the API for other systems ──

const v1Bill = "SELECT t.id,t.kind,t.label AS number,t.title,t.status,t.contact_id,t.deal_id,t.quote_id,t.currency,t.total::float8 AS total,t.paid::float8 AS paid,t.credited::float8 AS credited,(CASE WHEN t.kind='invoice' AND t.status='open' THEN greatest(0,t.total-t.paid-t.credited) ELSE 0 END)::float8 AS left,t.date,t.due,t.ref AS reference,t.sent_at,t.opened_at,t.paid_at,t.code,t.items FROM bills t WHERE true"

func (s *Server) billAPI() {
	fix := func(k *apiKey, raw json.RawMessage) []M {
		var l []M
		json.Unmarshal(raw, &l)
		for _, m := range l {
			m["url"] = s.site(k.Company) + "/bill/" + fmt.Sprint(m["code"])
			delete(m, "code")
		}
		return l
	}
	see := func(r *http.Request, k *apiKey, n int64) (any, error) {
		out, err := s.v1List(r, k, "invoice", v1Bill+" AND t.id=$1", n)
		if err != nil {
			return nil, err
		}
		l := fix(k, out["invoice"].(json.RawMessage))
		if len(l) == 0 {
			return nil, notFound()
		}
		return M{"invoice": l[0]}, nil
	}
	own := func(r *http.Request, k *apiKey) (*bill, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		b, err := readBill(r.Context(), s.DB.Sys, "b.id=$1 AND b.company_id=$2", n, k.Company)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound()
		}
		return b, err
	}
	s.v1("GET /v1/invoices", "invoices", func(r *http.Request, k *apiKey) (any, error) {
		n := max(1, qInt(r, "limit", 50, 200))
		out, err := s.v1List(r, k, "invoices", v1Bill+" AND t.id>$1 AND ($2='' OR t.status=$2) AND ($3=0 OR t.contact_id=$3) ORDER BY t.id LIMIT "+itoa(n), qInt(r, "after", 0, 1<<62), r.URL.Query().Get("status"), qInt(r, "contact_id", 0, 1<<62))
		if err != nil {
			return nil, err
		}
		raw := out["invoices"].(json.RawMessage)
		return M{"invoices": fix(k, raw), "next": nextOf(raw, n, "id")}, nil
	})
	s.v1("GET /v1/invoices/{id}", "invoices", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return see(r, k, n)
	})
	s.v1("POST /v1/invoices", "invoices", func(r *http.Request, k *apiKey) (any, error) {
		in, ctx := map[string]any{}, r.Context()
		if err := body(r, &in); err != nil {
			return nil, err
		}
		way, _ := in["send"].(string)
		if way != "" && !slices.Contains([]string{"email", "sms", "chat", "link"}, way) {
			return nil, badField("send", "Use email, sms, chat or link.")
		}
		contact, err := s.v1Contact(ctx, k, first(anyText(in["contact"]), anyText(in["contact_id"])))
		if err != nil {
			return nil, err
		}
		if contact != 0 {
			in["contact_id"] = float64(contact)
		}
		items, _ := in["items"].([]any)
		if in["items"], err = s.v1Lines(ctx, k, items, contact, anyText(in["currency"])); err != nil {
			return nil, err
		}
		if v, ok := in["reference"]; ok {
			in["ref"] = v
		}
		out, err := s.saveRow(r, k.ident(), resources["bills"], 0, in)
		if err != nil {
			return nil, err
		}
		var made struct{ ID int64 }
		json.Unmarshal(out.(json.RawMessage), &made)
		if way != "" {
			b, err := readBill(ctx, s.DB.Sys, "b.id=$1", made.ID)
			if err == nil {
				err = s.issueBill(ctx, b, quoteSend{Way: way, Text: anyText(in["text"])}, 0, "API: "+k.Name)
			}
			if err != nil {
				return nil, err
			}
		}
		return see(r, k, made.ID)
	})
	s.v1("POST /v1/invoices/{id}/send", "invoices", func(r *http.Request, k *apiKey) (any, error) {
		b, err := own(r, k)
		if err != nil {
			return nil, err
		}
		var in quoteSend
		if err = body(r, &in); err != nil {
			return nil, err
		}
		in.Way = first(in.Way, "email")
		if err = s.issueBill(r.Context(), b, in, 0, "API: "+k.Name); err != nil {
			return nil, err
		}
		return see(r, k, b.ID)
	})
	s.v1("POST /v1/invoices/{id}/payments", "invoices", func(r *http.Request, k *apiKey) (any, error) {
		b, err := own(r, k)
		if err != nil {
			return nil, err
		}
		var in struct {
			Amount    float64 `json:"amount"`
			Way       string  `json:"way"`
			Reference string  `json:"reference"`
			Day       string  `json:"day"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		d, err := b.shown()
		if err != nil {
			return nil, conflict("This invoice is a draft. Send it first.")
		}
		if err = s.billHand(r.Context(), b, d, in.Amount, in.Way, in.Reference, in.Day, 0, "API: "+k.Name); err != nil {
			return nil, err
		}
		return see(r, k, b.ID)
	})
}

// ── the report ──

func billReport(sp span, one, list query) {
	const w = " FROM bills b WHERE b.kind='invoice' AND b.status IN ('open','paid') AND b.sent_at>=$1 AND b.sent_at<$2 "
	left := inCur(billLeft, "b.currency", "$3")
	today := "(now() AT TIME ZONE $4)::date"
	const month = "(CASE p.every WHEN 'week' THEN p.total*52/12 WHEN 'month' THEN p.total WHEN 'quarter' THEN p.total/3 WHEN 'half' THEN p.total/6 ELSE p.total/12 END)"
	one("totals", "SELECT count(*) AS n,count(*) FILTER (WHERE b.status='paid') AS done,coalesce(sum("+inCur("b.total", "b.currency", "$3")+"),0)::float8 AS total,"+
		"(SELECT coalesce(sum("+inCur("p.amount", "p.currency", "$3")+"),0)::float8 FROM payments p WHERE p.bill_id IS NOT NULL AND p.status='paid' AND p.paid_at>=$1 AND p.paid_at<$2) AS paid,"+
		"(SELECT coalesce(sum("+left+"),0)::float8 FROM bills b) AS open,(SELECT count(*) FROM bills b WHERE b.kind='invoice' AND b.status='open') AS open_n,"+
		"(SELECT coalesce(sum("+left+"),0)::float8 FROM bills b WHERE b.due<"+today+") AS late,(SELECT count(*) FROM bills b WHERE b.kind='invoice' AND b.status='open' AND b.due<"+today+") AS late_n,"+
		"(SELECT coalesce(sum("+inCur("c.total", "c.currency", "$3")+"),0)::float8 FROM bills c WHERE c.kind='credit' AND c.sent_at>=$1 AND c.sent_at<$2) AS credited,"+
		"round((avg(extract(epoch FROM b.paid_at-b.sent_at)/86400) FILTER (WHERE b.status='paid'))::numeric,1)::float8 AS days,"+
		"(SELECT coalesce(sum("+inCur(month, "p.currency", "$3")+"),0)::float8 FROM bill_plans p WHERE p.status='on') AS monthly,$3::text AS currency"+w, sp.from, sp.to, sp.cur, sp.tz)
	fm := sp.form()
	in := func(col string) string {
		return col + ">=(g AT TIME ZONE $4) AND " + col + "<((g+interval '1 " + sp.step + "') AT TIME ZONE $4) AND " + col + "<$2"
	}
	list("series", "SELECT to_char(g,'"+fm+"') AS t,(SELECT coalesce(sum("+inCur("b.total", "b.currency", "$3")+"),0)::float8 FROM bills b WHERE b.kind='invoice' AND b.status IN ('open','paid') AND "+in("b.sent_at")+") AS total,(SELECT coalesce(sum("+inCur("p.amount", "p.currency", "$3")+"),0)::float8 FROM payments p WHERE p.bill_id IS NOT NULL AND p.status='paid' AND "+in("p.paid_at")+") AS paid FROM generate_series($1::timestamptz AT TIME ZONE $4,($2::timestamptz AT TIME ZONE $4)-interval '1 minute',interval '1 "+sp.step+"') g ORDER BY g", sp.from, sp.to, sp.cur, sp.tz)
	list("ages", "SELECT name,count(b.id) AS n,coalesce(sum("+inCur(billLeft, "b.currency", "$1")+"),0)::float8 AS amount FROM (VALUES (1,'Not due yet',-100000,0),(2,'1 to 30 days late',1,30),(3,'31 to 60 days late',31,60),(4,'61 to 90 days late',61,90),(5,'More than 90 days late',91,100000)) a(o,name,lo,hi) LEFT JOIN bills b ON b.kind='invoice' AND b.status='open' AND coalesce((now() AT TIME ZONE $2)::date-b.due,0) BETWEEN lo AND hi GROUP BY o,name ORDER BY o", sp.cur, sp.tz)
	list("owing", "SELECT k.id,coalesce(o.name,k.name,'Nobody') AS name,count(*) AS n,sum("+inCur(billLeft, "b.currency", "$1")+")::float8 AS amount,coalesce(sum("+inCur(billLeft, "b.currency", "$1")+") FILTER (WHERE b.due<(now() AT TIME ZONE $2)::date),0)::float8 AS late,min(b.due) AS oldest FROM bills b LEFT JOIN contacts k ON k.id=b.contact_id LEFT JOIN organizations o ON o.id=k.org_id WHERE b.kind='invoice' AND b.status='open' GROUP BY k.id,2 ORDER BY amount DESC LIMIT 20", sp.cur, sp.tz)
	list("items", "SELECT i->>'name' AS name,count(DISTINCT b.id) AS n,sum((i->>'qty')::numeric*(i->>'price')::numeric*(1-coalesce((i->>'off')::numeric,0)/100)*money_rate(b.currency,$3)::numeric)::float8 AS amount FROM bills b,jsonb_array_elements(b.items) i WHERE b.kind='invoice' AND b.status IN ('open','paid') AND b.sent_at>=$1 AND b.sent_at<$2 AND coalesce(i->>'kind','')='' GROUP BY 1 ORDER BY amount DESC LIMIT 25", sp.from, sp.to, sp.cur)
	list("ways", "SELECT coalesce((SELECT name FROM pay_methods m WHERE m.id=p.method_id),nullif(p.by_hand,''),'Another way') AS name,count(*) AS n,sum("+inCur("p.amount", "p.currency", "$3")+")::float8 AS amount FROM payments p WHERE p.bill_id IS NOT NULL AND p.status='paid' AND p.paid_at>=$1 AND p.paid_at<$2 GROUP BY 1 ORDER BY amount DESC", sp.from, sp.to, sp.cur)
}
