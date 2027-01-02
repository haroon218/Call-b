package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// What the team uses for quotes: the records, the editor, templates, settings, the report and the API.

func quoteResources() {
	langs := []string{"en", "ur", "ar", "es", "fr"}
	define(&Resource{Name: "quotes", Module: "crm", Label: "Quotes", One: "quote", Table: "quotes", View: "deals.view", Edit: "deals.edit", Search: []string{"title"}, Find: []string{"t.number::text", "(SELECT k.name FROM contacts k WHERE k.id=t.contact_id)"}, Empty: "Create a quote from your products.",
		Extra: "t.number,(SELECT prefix FROM quote_setup u WHERE u.company_id=t.company_id) AS prefix,t.total::float8 AS total,t.value::float8 AS value,t.monthly::float8 AS monthly,t.yearly::float8 AS yearly,t.paid::float8 AS paid,t.version,t.code,(SELECT k.phone FROM contacts k WHERE k.id=t.contact_id) AS contact_phone",
		Fields: []Field{f("title", "Title", "text").R().L(), f("contact_id", "Contact", "ref").To("contacts").L(), f("deal_id", "Deal", "ref").To("deals").L(), f("owner_id", "Looked after by", "ref").To("users").L(), f("items", "Items", "json").D([]any{}), f("discount", "Discount (%)", "num").D(0).B(0, 100), f("tax", "Tax (%)", "num").B(0, 100),
			f("tax_in", "Prices include the tax", "bool"), f("currency", "Currency", "text"), f("lang", "Language", "enum").E(langs...), f("intro", "Text at the top", "long"), f("terms", "Terms", "long"), f("pay", "Payment after accepting", "enum").E("no", "part", "full"), f("pay_share", "Part to pay at once (%)", "num").B(0.01, 100), f("sign", "The customer signs", "bool"),
			f("valid_until", "Valid until", "date").L(), f("notes", "Notes for the team", "long"), f("status", "Status", "enum").E("draft", "sent", "accepted", "declined", "expired", "withdrawn").RO().L(), f("sent_at", "Sent", "ts").RO().L(), f("opened_at", "Opened", "ts").RO(), f("answered_at", "Answered", "ts").RO(), f("created_at", "Created", "ts").RO()},
		Before: func(h *hook) error {
			ctx := h.R.Context()
			if !h.New {
				var state string
				if err := h.Tx.QueryRow(ctx, "SELECT status FROM quotes WHERE id=$1 FOR UPDATE", h.Row).Scan(&state); err != nil {
					return notFound()
				}
				if state == "accepted" && (len(h.Vals) > 1 || h.Vals["notes"] == nil) {
					return conflict("The customer has accepted this quote, so it cannot change any more. Make a copy to offer something new.")
				}
				return nil
			}
			u, err := h.S.quoteSetup(ctx, h.ID.Company)
			if err != nil {
				return err
			}
			for k, v := range map[string]string{"lang": u.Lang, "currency": u.Currency, "intro": u.Intro, "terms": u.Terms, "tax": num2(u.Tax), "tax_in": strconv.FormatBool(u.TaxIn), "pay": u.Pay, "pay_share": num2(u.Share), "sign": strconv.FormatBool(u.Sign)} {
				if _, ok := h.Vals[k]; !ok && v != "" {
					h.Vals[k] = v
				}
			}
			if _, ok := h.Vals["owner_id"]; !ok && h.ID.User != 0 {
				h.Vals["owner_id"] = itoa(h.ID.User)
			}
			if _, ok := h.Vals["valid_until"]; !ok && u.ValidDays > 0 {
				var day string
				if err = h.Tx.QueryRow(ctx, "SELECT ((now() AT TIME ZONE $1)::date+$2::int)::text", h.S.zoneOf(ctx, h.ID.Company), u.ValidDays).Scan(&day); err != nil {
					return err
				}
				h.Vals["valid_until"] = day
			}
			return nil
		},
		After: func(h *hook) error {
			ctx := h.R.Context()
			d := &quoteDoc{}
			var raw []byte
			var contact *int64
			if err := h.Tx.QueryRow(ctx, "SELECT items,discount::float8,tax::float8,tax_in,currency,contact_id FROM quotes WHERE id=$1", h.Row).Scan(&raw, &d.Discount, &d.Tax, &d.TaxIn, &d.Currency, &contact); err != nil {
				return err
			}
			if json.Unmarshal(raw, &d.Items) != nil {
				return badField("items", "The items are not in the right format.")
			}
			if err := d.check(); err != nil {
				return err
			}
			if d.Items == nil {
				d.Items = []quoteItem{}
			}
			if pricesAgain(h) {
				if _, _, err := listPrices(ctx, h.Tx, h.ID.Company, contact, d, false); err != nil {
					return err
				}
			}
			x := d.sums()
			if h.New {
				if _, err := h.Tx.Exec(ctx, "SELECT pg_advisory_xact_lock(720000000000+$1)", h.ID.Company); err != nil {
					return err
				}
			}
			_, err := h.Tx.Exec(ctx, "UPDATE quotes SET items=$2,currency=$3,total=$4,value=$5,monthly=$6,yearly=$7,updated_at=now(),number=CASE WHEN number=0 THEN (SELECT coalesce(max(number),1000)+1 FROM quotes) ELSE number END WHERE id=$1", h.Row, mustJSON(d.Items), d.Currency, x.Total, x.Value, x.Month, x.Year)
			return err
		},
		Remove: func(h *hook) error {
			var state string
			h.Tx.QueryRow(h.R.Context(), "SELECT status FROM quotes WHERE id=$1", h.Row).Scan(&state)
			if state == "accepted" {
				return conflict("The customer has accepted this quote. It stays, because it is an agreement.")
			}
			return nil
		}})
	define(&Resource{Name: "quote_templates", Module: "crm", Label: "Quote templates", One: "quote template", Table: "quote_templates", View: "deals.view", Edit: "deals.edit", Search: []string{"name", "about"}, Order: "t.position,t.name", Empty: "Save a quote that you write often, and start the next one from it.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("about", "When to use it", "text").L(), f("doc", "Content", "json").D(map[string]any{}), f("position", "Order", "int").D(0)},
		After: func(h *hook) error {
			ctx, d := h.R.Context(), &quoteDoc{Currency: "USD"}
			var raw []byte
			if err := h.Tx.QueryRow(ctx, "SELECT doc FROM quote_templates WHERE id=$1", h.Row).Scan(&raw); err != nil {
				return err
			}
			if json.Unmarshal(raw, d) != nil {
				return badField("doc", "The content is not in the right format.")
			}
			money := d.Currency
			if d.Currency == "" {
				d.Currency = "USD"
			}
			if err := d.check(); err != nil {
				return err
			}
			if d.Currency = money; d.Items == nil {
				d.Items = []quoteItem{}
			}
			for k := range d.Items { // a template is for no customer yet
				d.Items[k].List, d.Items[k].ListID, d.Items[k].Steps = nil, 0, nil
			}
			_, err := h.Tx.Exec(ctx, "UPDATE quote_templates SET doc=doc||$2::text::jsonb WHERE id=$1", h.Row, mustJSON(M{"items": d.Items, "currency": d.Currency}))
			return err
		}})
}

// quoteDraft is a quote that is being written: what the editor shows before it is saved.
type quoteDraft struct {
	ID       int64           `json:"id"`
	Title    string          `json:"title"`
	Contact  *int64          `json:"contact_id"`
	Owner    *int64          `json:"owner_id"`
	Items    json.RawMessage `json:"items"`
	Discount float64         `json:"discount"`
	Tax      float64         `json:"tax"`
	TaxIn    bool            `json:"tax_in"`
	Currency string          `json:"currency"`
	Lang     string          `json:"lang"`
	Intro    string          `json:"intro"`
	Terms    string          `json:"terms"`
	Pay      string          `json:"pay"`
	Share    float64         `json:"pay_share"`
	Sign     bool            `json:"sign"`
	Valid    string          `json:"valid_until"`
}

func (s *Server) quoteRoutes() {
	h := s.handle
	one := func(f func(r *http.Request, id *Ident, q *salesQuote) (any, error)) handler {
		return func(r *http.Request, id *Ident) (any, error) {
			q, err := s.ownQuote(r, id)
			if err != nil {
				return nil, err
			}
			return f(r, id, q)
		}
	}
	h("GET /api/quote-list", "deals.view", s.quoteList)
	h("GET /api/quotes/{id}", "deals.view", one(s.quoteSee))
	h("POST /api/quotes/preview", "deals.view", func(r *http.Request, id *Ident) (any, error) {
		var in quoteDraft
		if err := body(r, &in); err != nil {
			return nil, err
		}
		ctx := r.Context()
		q := &salesQuote{Company: id.Company, Status: "draft", Today: time.Now(), Lang: "en"}
		if in.ID != 0 {
			old, err := readQuote(ctx, s.DB.Sys, "q.id=$1 AND q.company_id=$2", in.ID, id.Company)
			if err != nil {
				return nil, notFound()
			}
			q.Number, q.Today = old.Number, old.Today
		}
		q.Title, q.Contact, q.Owner, q.Items, q.Discount, q.Tax, q.TaxIn, q.Currency, q.Intro, q.Terms, q.Pay, q.Share, q.Sign = first(in.Title, "Untitled"), in.Contact, in.Owner, in.Items, in.Discount, in.Tax, in.TaxIn, in.Currency, in.Intro, in.Terms, in.Pay, in.Share, in.Sign
		if quoteWords[in.Lang] != nil {
			q.Lang = in.Lang
		}
		if len(in.Items) == 0 {
			q.Items = []byte("[]")
		}
		if t, err := time.Parse("2006-01-02", in.Valid); err == nil {
			q.Valid = &t
		}
		d, u, err := s.buildQuote(ctx, q)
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
		x := d.sums()
		v, err := s.quoteHTML(ctx, q, d, M{"Preview": true, "Open": len(d.Items) > 0, "Late": false, "Nonce": ""})
		if err != nil {
			return nil, err
		}
		var b bytes.Buffer
		if err = quoteTmpl.Execute(&b, v); err != nil {
			return nil, err
		}
		out["html"], out["sums"], out["now"], out["over"] = b.String(), x, d.now(x), u.MaxOff != nil && x.Off > *u.MaxOff
		return out, nil
	})
	h("GET /api/quotes/{id}/versions/{v}", "deals.view", one(func(r *http.Request, id *Ident, q *salesQuote) (any, error) {
		if r.PathValue("v") == "0" { // what the customer has now, signature included
			d, err := q.shown()
			if err != nil {
				return nil, notFound()
			}
			v, err := s.quoteHTML(r.Context(), q, d, M{"Open": false, "Quiet": true, "Nonce": ""})
			if err != nil {
				return nil, err
			}
			var b bytes.Buffer
			err = quoteTmpl.Execute(&b, v)
			return M{"html": b.String()}, err
		}
		var raw []byte
		if s.DB.Sys.QueryRow(r.Context(), "SELECT doc FROM quote_versions WHERE quote_id=$1 AND version=$2", q.ID, atoi(r.PathValue("v"))).Scan(&raw) != nil {
			return nil, notFound()
		}
		d := &quoteDoc{}
		if err := json.Unmarshal(raw, d); err != nil {
			return nil, err
		}
		c := *q
		c.Status, c.ID = "withdrawn", 0
		v, err := s.quoteHTML(r.Context(), &c, d, M{"Preview": true, "Open": false, "Late": false, "Nonce": ""})
		if err != nil {
			return nil, err
		}
		v["Q"] = &salesQuote{Status: "old"}
		var b bytes.Buffer
		err = quoteTmpl.Execute(&b, v)
		return M{"html": b.String()}, err
	}))
	h("GET /api/quotes/{id}/file.pdf", "deals.view", one(func(r *http.Request, id *Ident, q *salesQuote) (any, error) {
		d, err := q.shown()
		if err != nil || q.Status != "accepted" && q.Status != "declined" {
			if d, _, err = s.buildQuote(r.Context(), q); err != nil {
				return nil, err
			}
		}
		if !d.plain() {
			return nil, conflict("Open the page of the customer and print it there. The file cannot show these letters.")
		}
		return fileReply(func(w http.ResponseWriter, r *http.Request) {
			if err := s.quoteFile(w, r, q, d); err != nil {
				writeErr(w, r, err)
			}
		}), nil
	}))
	h("GET /api/quotes/{id}/signature", "deals.view", one(func(r *http.Request, id *Ident, q *salesQuote) (any, error) {
		if q.Signature == nil {
			return nil, notFound()
		}
		return fileReply(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "private, max-age=3600")
			w.Write(q.Signature)
		}), nil
	}))
	h("POST /api/quotes/{id}/{act}", "deals.edit", one(s.quoteAct))
	h("GET /api/quote-setup", "deals.view", func(r *http.Request, id *Ident) (any, error) {
		u, err := s.quoteSetup(r.Context(), id.Company)
		if err != nil {
			return nil, err
		}
		look := s.brand(r.Context(), id.Company)
		ways, _ := s.ways(r.Context(), id.Company, []int64{}, u.Currency)
		return M{"ways": len(ways), "setup": u, "seller": look.Customer, "agree": M{"en": quoteWords["en"]["agree"]}, "words": quoteWords}, nil
	})
	h("PUT /api/quote-setup", "settings.edit", s.quoteSetupSave)
	s.quotePublic()
	s.quoteAPI()
}

const quoteState = "CASE WHEN q.status='draft' AND q.asked_at IS NOT NULL THEN 'waiting' ELSE q.status END"

func (s *Server) quoteList(r *http.Request, id *Ident) (any, error) {
	ctx, v := r.Context(), r.URL.Query()
	n, skip := qInt(r, "limit", 50, 200), max(0, qInt(r, "skip", 0, 1e6))
	cur := s.span(r, id).cur
	out := M{"currency": cur}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		// Counts look at the same search, but at every state, so the choice above the list shows where the others are.
		const w = " FROM quotes q LEFT JOIN contacts k ON k.id=q.contact_id LEFT JOIN organizations o ON o.id=k.org_id WHERE ($1='' OR q.title ILIKE '%'||$1||'%' OR k.name ILIKE '%'||$1||'%' OR k.email ILIKE '%'||$1||'%' OR o.name ILIKE '%'||$1||'%' OR q.number::text=regexp_replace($1,'\\D','','g')) AND ($2=0 OR q.owner_id=$2) AND ($3=0 OR q.deal_id=$3) AND ($4=0 OR q.contact_id=$4)"
		args := []any{strings.TrimSpace(v.Get("q")), atoi(v.Get("owner")), atoi(v.Get("deal")), atoi(v.Get("contact"))}
		if v.Get("owner") == "me" {
			args[1] = id.User
		}
		var err error
		if out["counts"], err = db.List(ctx, tx, "SELECT "+quoteState+" AS state,count(*) AS n,sum(q.value*money_rate(q.currency,$5))::float8 AS value"+w+" GROUP BY 1", append(args[:4:4], cur)...); err != nil {
			return err
		}
		out["rows"], err = db.List(ctx, tx, "SELECT q.id,q.number,q.title,"+quoteState+" AS state,q.currency,q.total::float8 AS total,q.monthly::float8 AS monthly,q.yearly::float8 AS yearly,q.paid::float8 AS paid,q.valid_until,q.sent_at,q.opened_at,q.seen_at,q.opens,q.answered_at,q.updated_at,q.version,q.deal_id,q.contact_id,k.name AS contact,coalesce(o.name,k.organization) AS org,(SELECT name FROM users WHERE id=q.owner_id) AS owner,"+
			"(SELECT e.kind='question' FROM quote_events e WHERE e.quote_id=q.id AND e.kind IN ('question','answer') ORDER BY e.id DESC LIMIT 1) AS asks"+w+" AND ($5='' OR "+quoteState+"=$5) ORDER BY q.updated_at DESC,q.id DESC LIMIT $6 OFFSET $7", append(args, v.Get("state"), n+1, skip)...)
		return err
	})
	if err != nil {
		return nil, err
	}
	u, err := s.quoteSetup(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	var rows []json.RawMessage
	json.Unmarshal(out["rows"].(json.RawMessage), &rows)
	if out["more"] = int64(len(rows)) > n; int64(len(rows)) > n {
		out["rows"] = rows[:n]
	}
	out["prefix"] = u.Prefix
	return out, nil
}

func (s *Server) quoteSee(r *http.Request, id *Ident, q *salesQuote) (any, error) {
	ctx := r.Context()
	row, err := db.One(ctx, s.DB.Sys, "SELECT q.*,"+quoteState+" AS state,q.signature IS NOT NULL AS drawn,(SELECT name FROM users WHERE id=q.owner_id) AS owner,(SELECT name FROM users WHERE id=q.asked_by) AS asked_name,(SELECT name FROM users WHERE id=q.approved_by) AS approved_name,(SELECT title FROM deals WHERE id=q.deal_id) AS deal,k.name AS contact,k.email AS contact_email,k.phone AS contact_phone FROM quotes q LEFT JOIN contacts k ON k.id=q.contact_id WHERE q.id=$1", q.ID)
	if err != nil {
		return nil, err
	}
	m := M{}
	json.Unmarshal(row, &m)
	for _, k := range []string{"signature", "doc", "company_id", "approved_hash", "doc_hash"} {
		delete(m, k)
	}
	d, u, err := s.buildQuote(ctx, q)
	if err != nil {
		return nil, err
	}
	x, company := d.sums(), s.brand(ctx, q.Company).Customer
	say := func(k string) string { return d.fill(d.t(k), x, s.quoteURL(q), company) }
	out := M{"quote": m, "number": d.Number, "url": s.quoteURL(q), "look": s.quoteURL(q) + "?look=" + s.lookKey(q), "words": M{"subject": say("m_send"), "text": say("m_send_t"), "sms": say("sms")}, "changed": false, "can_approve": id.Can("quotes.approve"), "chat": false}
	out["sums"], out["now"], out["file"] = x, d.now(x), d.plain()
	out["needs"] = q.Status != "accepted" && s.quoteNeeds(u, q, d, id.Can("quotes.approve"))
	if old, e := q.shown(); e == nil && q.Status == "sent" {
		out["changed"] = old.print() != d.print()
	}
	if q.Contact != nil {
		var ok bool
		s.DB.Sys.QueryRow(ctx, "SELECT exists(SELECT 1 FROM conversations WHERE company_id=$1 AND contact_id=$2 AND kind='dm')", q.Company, *q.Contact).Scan(&ok)
		out["chat"] = ok && id.moduleOn(chatMod)
	}
	var sms bool
	s.DB.Sys.QueryRow(ctx, "SELECT (exists(SELECT 1 FROM sms_services WHERE enabled AND (company_id=$1 OR company_id IS NULL)) OR exists(SELECT 1 FROM rcs_senders WHERE company_id=$1 AND enabled AND use='all')) AND EXISTS(SELECT 1 FROM companies WHERE id=$1 AND 'outreach'=ANY(modules))", q.Company).Scan(&sms)
	out["sms"] = sms
	for k, sql := range map[string]string{
		"events":   "SELECT e.id,e.at,e.kind,e.note,e.version,coalesce((SELECT name FROM users WHERE id=e.user_id),e.who) AS who FROM quote_events e WHERE e.quote_id=$1 ORDER BY e.id DESC LIMIT 200",
		"versions": "SELECT v.version,v.at,v.total::float8 AS total,(SELECT name FROM users WHERE id=v.user_id) AS by FROM quote_versions v WHERE v.quote_id=$1 ORDER BY v.version DESC LIMIT 50",
		"payments": "SELECT p.id,p.code,p.amount::float8 AS amount,p.currency,p.status,p.paid_at,p.created_at FROM payments p WHERE p.quote_id=$1 ORDER BY p.id DESC LIMIT 20",
	} {
		if out[k], err = db.List(ctx, s.DB.Sys, sql, q.ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Server) quoteAct(r *http.Request, id *Ident, q *salesQuote) (any, error) {
	ctx := r.Context()
	var in struct {
		quoteSend
		Note   string `json:"note"`
		Reason string `json:"reason"`
		Name   string `json:"name"`
		Yes    bool   `json:"yes"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	act, may := r.PathValue("act"), id.Can("quotes.approve")
	in.Note = strings.TrimSpace(in.Note)
	set := func(kind, note, sql string, args ...any) error {
		t, err := s.DB.Sys.Exec(ctx, "UPDATE quotes SET updated_at=now(),"+sql, append([]any{q.ID}, args...)...)
		if err != nil {
			return err
		} else if t.RowsAffected() == 0 {
			return conflict("The state of this quote has changed. Load the page again.")
		}
		s.changed("quotes", q.Company)
		return s.quoteLog(ctx, s.DB.Sys, q, kind, id.User, id.Name, note)
	}
	var err error
	switch act {
	case "send":
		err = s.sendQuote(ctx, q, in.quoteSend, id.User, id.Name, may)
	case "ask":
		d, u, e := s.buildQuote(ctx, q)
		if e != nil {
			return nil, e
		}
		if !s.quoteNeeds(u, q, d, false) {
			return nil, conflict("This quote needs no approval. You can send it.")
		}
		if err = set("asked", in.Note, "asked_at=now(),asked_by=$2 WHERE id=$1 AND status<>'accepted'", null(id.User)); err == nil {
			s.tellPeople(ctx, q.Company, s.quoteBosses(r, id), "quote", fmt.Sprintf("%s asks you to approve the quote %s (%s%% off)", id.Name, d.Number, num2(d.sums().Off)), "Open the quote", "/quotes/"+itoa(q.ID))
		}
	case "approve":
		if !may {
			return nil, forbidden()
		}
		d, _, e := s.buildQuote(ctx, q)
		if e != nil {
			return nil, e
		}
		var by *int64
		s.DB.Sys.QueryRow(ctx, "SELECT asked_by FROM quotes WHERE id=$1", q.ID).Scan(&by)
		if in.Yes {
			err = set("approved", in.Note, "asked_at=NULL,approved_hash=$2,approved_by=$3 WHERE id=$1 AND asked_at IS NOT NULL", d.print(), null(id.User))
		} else if in.Note == "" {
			return nil, badField("note", "Write what should change.")
		} else {
			err = set("refused", in.Note, "asked_at=NULL,approved_hash='' WHERE id=$1 AND asked_at IS NOT NULL")
		}
		if err == nil && by != nil && *by != id.User {
			t := fmt.Sprintf("%s approved the quote %s. You can send it now", id.Name, d.Number)
			if !in.Yes {
				t = fmt.Sprintf("%s did not approve the quote %s: %s", id.Name, d.Number, cutRunes(in.Note, 200))
			}
			s.tellPeople(ctx, q.Company, []int64{*by}, "quote", t, "Open the quote", "/quotes/"+itoa(q.ID))
		}
	case "withdraw":
		err = set("withdrawn", in.Note, "status='withdrawn' WHERE id=$1 AND status IN ('sent','expired','declined')")
	case "accept": // the customer said yes on the phone, or signed on paper
		if in.Name = strings.TrimSpace(in.Name); in.Name == "" {
			return nil, badField("name", "Write who accepted it.")
		}
		if q.Doc == nil {
			return nil, conflict("Send the quote first, or copy its link.")
		}
		if q.Status == "expired" || q.Status == "declined" {
			if _, err = s.DB.Sys.Exec(ctx, "UPDATE quotes SET status='sent' WHERE id=$1 AND status IN ('expired','declined')", q.ID); err != nil {
				return nil, err
			}
		}
		_, err = s.acceptQuote(ctx, q.ID, quoteYes{Name: in.Name, ByHand: true, User: id.User, Note: in.Note})
	case "decline":
		err = s.declineQuote(ctx, q, in.Reason, in.Note, id.User, id.Name)
	case "answer":
		if in.Text = strings.TrimSpace(in.Text); in.Text == "" || len(in.Text) > 5000 {
			return nil, badField("text", "Write your answer.")
		}
		d, e := q.shown()
		if e != nil {
			return nil, e
		}
		if err = s.quoteLog(ctx, s.DB.Sys, q, "answer", id.User, id.Name, in.Text); err == nil {
			s.changed("quotes", q.Company)
			if to := first(q.ToEmail, d.To.Email); to != "" {
				if e := s.mail(ctx, outMail{Company: q.Company, Kind: "quote", To: to, By: id.User, Contact: deref(q.Contact), Deal: deref(q.Deal), Subject: d.fill(d.t("m_answer"), d.sums(), "", ""), Text: in.Text, Button: d.t("m_open"), Link: s.quoteURL(q) + "#talk", FromName: id.Name, Reply: d.Sender.Email}); e != nil {
					return M{"ok": true, "note": "The answer is on the page. The email could not be sent."}, nil
				}
			}
		}
	case "copy":
		var n int64
		err = s.DB.Sys.QueryRow(ctx, `INSERT INTO quotes(company_id,title,contact_id,deal_id,owner_id,items,discount,tax,tax_in,currency,lang,intro,terms,pay,pay_share,sign,notes,total,value,monthly,yearly,valid_until,number)
			SELECT q.company_id,q.title,q.contact_id,q.deal_id,$2,q.items,q.discount,q.tax,q.tax_in,q.currency,q.lang,q.intro,q.terms,q.pay,q.pay_share,q.sign,q.notes,q.total,q.value,q.monthly,q.yearly,CASE WHEN u.valid_days>0 THEN (now() AT TIME ZONE c.timezone)::date+u.valid_days END,(SELECT max(number)+1 FROM quotes WHERE company_id=q.company_id)
			FROM quotes q JOIN companies c ON c.id=q.company_id JOIN quote_setup u ON u.company_id=c.id WHERE q.id=$1 RETURNING id`, q.ID, null(id.User)).Scan(&n)
		s.changed("quotes", q.Company)
		s.audit(r, id, "copied", "quotes", n, M{"from": q.ID})
		return M{"id": n}, err
	case "pay-link":
		if q.Status != "accepted" {
			return nil, conflict("There is nothing to pay before the customer accepts.")
		}
		d, e := q.shown()
		if e != nil {
			return nil, e
		}
		p, e := s.quotePayment(ctx, q, d)
		if e != nil {
			return nil, e
		}
		return M{"url": s.payURL(p)}, nil
	default:
		return nil, notFound()
	}
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "quote "+act, "quotes", q.ID, M{"way": in.Way, "to": in.To, "note": in.Note})
	return M{"ok": true}, nil
}

// quoteBosses are the people who may approve a discount.
func (s *Server) quoteBosses(r *http.Request, id *Ident) (l []int64) {
	rows, err := s.DB.Sys.Query(r.Context(), "SELECT u.id FROM users u JOIN roles r ON r.id=u.role_id WHERE u.company_id=$1 AND u.status='active' AND ('quotes.approve'=ANY(r.permissions) OR '*'=ANY(r.permissions)) AND u.id<>$2", id.Company, id.User)
	if err == nil {
		l, _ = pgx.CollectRows(rows, pgx.RowTo[int64])
	}
	return
}

func (s *Server) quoteSetupSave(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	u, err := s.quoteSetup(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	if err = body(r, u); err != nil {
		return nil, err
	}
	u.Prefix, u.Currency = strings.TrimSpace(u.Prefix), strings.ToUpper(strings.TrimSpace(u.Currency))
	switch {
	case len([]rune(u.Prefix)) > 12:
		return nil, badField("prefix", "At most 12 letters.")
	case u.ValidDays < 0 || u.ValidDays > 730:
		return nil, badField("valid_days", "Enter a number of days up to 730. 0 means no last day.")
	case quoteWords[u.Lang] == nil:
		return nil, badField("lang", "Choose a language from the list.")
	case !curCode.MatchString(u.Currency):
		return nil, badField("currency", "Use the three letters, for example PKR.")
	case !(u.Tax >= 0 && u.Tax <= 100):
		return nil, badField("tax", "Enter a number from 0 to 100.")
	case u.Pay != "no" && u.Pay != "part" && u.Pay != "full":
		return nil, badField("pay", "Choose when the customer pays.")
	case !(u.Share > 0 && u.Share <= 100):
		return nil, badField("pay_share", "Enter a part from 1 to 100%.")
	case u.MaxOff != nil && !(*u.MaxOff >= 0 && *u.MaxOff <= 100):
		return nil, badField("max_discount", "Enter a number from 0 to 100, or leave it empty.")
	case len(u.Remind) > 5 || !slices.IsSorted(u.Remind) || slices.ContainsFunc(u.Remind, func(d int32) bool { return d < 1 || d > 365 }):
		return nil, badField("remind_days", "Enter at most 5 numbers of days, the smallest first.")
	case u.Before < 0 || u.Before > 60:
		return nil, badField("remind_before", "Enter a number of days up to 60. 0 means no email.")
	case u.SellEmail != "" && !goodMail(u.SellEmail):
		return nil, badField("seller_email", "Enter a full email address.")
	case len(u.Intro) > 10000 || len(u.Terms) > 60000 || len(u.Agree) > 1000 || len(u.SellName)+len(u.SellAddress)+len(u.SellTax)+len(u.SellPhone) > 2000:
		return nil, bad("One of the texts is too long.")
	}
	if u.Remind == nil {
		u.Remind = []int32{}
	}
	if _, err = s.DB.Sys.Exec(ctx, `UPDATE quote_setup SET prefix=$2,valid_days=$3,lang=$4,currency=$5,intro=$6,terms=$7,tax=$8,tax_in=$9,tax_name=$10,pay=$11,pay_share=$12,sign=$13,agree=$14,max_discount=$15,remind_days=$16,remind_before=$17,win_deal=$18,seller_name=$19,seller_address=$20,seller_tax=$21,seller_email=$22,seller_phone=$23 WHERE company_id=$1`,
		id.Company, u.Prefix, u.ValidDays, u.Lang, u.Currency, u.Intro, u.Terms, u.Tax, u.TaxIn, strings.TrimSpace(u.TaxName), u.Pay, u.Share, u.Sign, strings.TrimSpace(u.Agree), u.MaxOff, u.Remind, u.Before, u.WinDeal, strings.TrimSpace(u.SellName), strings.TrimSpace(u.SellAddress), strings.TrimSpace(u.SellTax), strings.TrimSpace(u.SellEmail), strings.TrimSpace(u.SellPhone)); err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "quote_setup", id.Company, nil)
	return u, nil
}

// ── the API for other systems ──

const v1Quote = "SELECT t.id,(SELECT prefix FROM quote_setup u WHERE u.company_id=t.company_id)||t.number AS number,t.title,t.status,t.contact_id,t.deal_id,t.currency,t.total::float8 AS total,t.value::float8 AS value,t.monthly::float8 AS monthly,t.yearly::float8 AS yearly,t.paid::float8 AS paid,t.valid_until,t.sent_at,t.opened_at,t.answered_at,t.signer,t.reason,t.code,coalesce(CASE WHEN t.status='draft' THEN NULL ELSE t.doc->'items' END,t.items) AS items FROM quotes t WHERE true"

func (s *Server) quoteAPI() {
	fix := func(k *apiKey, raw json.RawMessage) any {
		var l []M
		json.Unmarshal(raw, &l)
		for _, m := range l {
			m["url"] = s.site(k.Company) + "/quote/" + fmt.Sprint(m["code"])
			delete(m, "code")
		}
		return l
	}
	see := func(r *http.Request, k *apiKey, n int64) (any, error) {
		out, err := s.v1List(r, k, "quote", v1Quote+" AND t.id=$1", n)
		if err != nil {
			return nil, err
		}
		l := fix(k, out["quote"].(json.RawMessage)).([]M)
		if len(l) == 0 {
			return nil, notFound()
		}
		return M{"quote": l[0]}, nil
	}
	s.v1("GET /v1/quotes", "quotes", func(r *http.Request, k *apiKey) (any, error) {
		n := max(1, qInt(r, "limit", 50, 200))
		out, err := s.v1List(r, k, "quotes", v1Quote+" AND t.id>$1 AND ($2='' OR t.status=$2) AND ($3=0 OR t.contact_id=$3) AND ($4=0 OR t.deal_id=$4) ORDER BY t.id LIMIT "+itoa(n), qInt(r, "after", 0, 1<<62), r.URL.Query().Get("status"), qInt(r, "contact_id", 0, 1<<62), qInt(r, "deal_id", 0, 1<<62))
		if err != nil {
			return nil, err
		}
		raw := out["quotes"].(json.RawMessage)
		return M{"quotes": fix(k, raw), "next": nextOf(raw, n, "id")}, nil
	})
	s.v1("GET /v1/quotes/{id}", "quotes", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return see(r, k, n)
	})
	send := func(r *http.Request, k *apiKey, n int64, in quoteSend) error {
		q, err := readQuote(r.Context(), s.DB.Sys, "q.id=$1 AND q.company_id=$2", n, k.Company)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound()
		} else if err != nil {
			return err
		}
		return s.sendQuote(r.Context(), q, in, 0, "API: "+k.Name, false)
	}
	s.v1("POST /v1/quotes", "quotes", func(r *http.Request, k *apiKey) (any, error) {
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
		if t := strings.TrimSpace(anyText(in["template"])); t != "" {
			var raw []byte
			if s.DB.Sys.QueryRow(ctx, "SELECT doc FROM quote_templates WHERE company_id=$1 AND (lower(name)=lower($2) OR id::text=$2) ORDER BY id LIMIT 1", k.Company, t).Scan(&raw) != nil {
				return nil, badField("template", "This template does not exist.")
			}
			doc := map[string]any{}
			json.Unmarshal(raw, &doc)
			if l, ok := doc["items"].([]any); ok {
				items = append(l, items...)
			}
			for f, v := range doc {
				if _, ok := in[f]; !ok && v != "" && f != "items" {
					in[f] = v
				}
			}
		}
		if in["items"], err = s.v1Lines(ctx, k, items, contact, anyText(in["currency"])); err != nil {
			return nil, err
		}
		out, err := s.saveRow(r, k.ident(), resources["quotes"], 0, in)
		if err != nil {
			return nil, err
		}
		var made struct{ ID int64 }
		json.Unmarshal(out.(json.RawMessage), &made)
		if way != "" {
			if err = send(r, k, made.ID, quoteSend{Way: way, Text: anyText(in["text"])}); err != nil {
				return nil, err
			}
		}
		return see(r, k, made.ID)
	})
	s.v1("POST /v1/quotes/{id}/send", "quotes", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in quoteSend
		if err = body(r, &in); err != nil {
			return nil, err
		}
		in.Way = first(in.Way, "email")
		if err = send(r, k, n, in); err != nil {
			return nil, err
		}
		return see(r, k, n)
	})
}

// v1Contact finds a contact by its ID, a phone number or an email address.
func (s *Server) v1Contact(ctx context.Context, k *apiKey, who string) (contact int64, err error) {
	if who = strings.TrimSpace(who); who == "" {
		return 0, nil
	}
	q, arg := "id=$2", any(atoi(who))
	if strings.Contains(who, "@") {
		q, arg = "lower(email)=lower($2)", who
	} else if strings.HasPrefix(who, "+") || strings.HasPrefix(who, "0") {
		q, arg = "(phone_norm=$2 OR alt_norm=$2)", NormPhone(who, s.countryOf(ctx, k.Company))
	}
	if s.DB.Sys.QueryRow(ctx, "SELECT id FROM contacts WHERE company_id=$1 AND "+q+" ORDER BY id LIMIT 1", k.Company, arg).Scan(&contact) != nil {
		return 0, badField("contact", "This contact does not exist. Add it first.")
	}
	return contact, nil
}

// v1Lines completes lines that name only a product, with the price that this customer has.
func (s *Server) v1Lines(ctx context.Context, k *apiKey, items []any, contact int64, cur string) ([]any, error) {
	if items == nil {
		return []any{}, nil
	}
	ask, at := []priced{}, []map[string]any{}
	for i, x := range items {
		m, ok := x.(map[string]any)
		if !ok {
			return nil, badField("items", "Each line is an object.")
		}
		if m["qty"] == nil {
			m["qty"] = 1.0
		}
		if p := atoi(anyText(m["product_id"])); p != 0 {
			var name, about, unit, every string
			var tax *float64
			if s.DB.Sys.QueryRow(ctx, "SELECT name,description,unit,every,tax::float8 FROM products WHERE company_id=$1 AND id=$2", k.Company, p).Scan(&name, &about, &unit, &every, &tax) != nil {
				return nil, badField("items", fmt.Sprintf("Line %d: this product does not exist.", i+1))
			}
			for f, v := range map[string]any{"name": name, "text": about, "unit": unit, "every": every} {
				if m[f] == nil {
					m[f] = v
				}
			}
			if m["tax"] == nil && tax != nil {
				m["tax"] = *tax
			}
			if m["price"] == nil {
				q, _ := strconv.ParseFloat(anyText(m["qty"]), 64)
				ask, at = append(ask, priced{Product: p, Qty: q}), append(at, m)
			}
		}
	}
	if len(ask) == 0 {
		return items, nil
	}
	if cur == "" {
		u, err := s.quoteSetup(ctx, k.Company)
		if err != nil {
			return nil, err
		}
		cur = u.Currency
	}
	cur = strings.ToUpper(strings.TrimSpace(cur))
	return items, s.DB.Tenant(ctx, k.Company, func(tx pgx.Tx) error {
		if cur == "" {
			tx.QueryRow(ctx, "SELECT home_currency($1)", k.Company).Scan(&cur)
		}
		if _, err := pricesFor(ctx, tx, k.Company, contact, 0, cur, ask); err != nil {
			return err
		}
		for i, p := range ask {
			if !p.Known {
				return badField("currency", "There is no exchange rate from the currency of the product into "+cur+". Send a price, or add the rate under Currencies.")
			}
			at[i]["price"] = p.Price
		}
		return nil
	})
}

func anyText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}

// ── the report ──

func quoteReport(sp span, one, list query, grid func(cols, table, at, where string) string) {
	const w = " FROM quotes q WHERE q.sent_at>=$1 AND q.sent_at<$2 "
	const sums = "count(*) AS sent,count(q.opened_at) AS opened,count(*) FILTER (WHERE q.status='accepted') AS accepted,count(*) FILTER (WHERE q.status='declined') AS declined,count(*) FILTER (WHERE q.status='expired') AS expired,count(*) FILTER (WHERE q.status='sent') AS open," +
		"coalesce(sum(q.value*money_rate(q.currency,$3)),0)::float8 AS value,coalesce(sum(q.value*money_rate(q.currency,$3)) FILTER (WHERE q.status='accepted'),0)::float8 AS won,coalesce(sum(q.value*money_rate(q.currency,$3)) FILTER (WHERE q.status='sent'),0)::float8 AS waiting"
	one("totals", "SELECT "+sums+",coalesce(sum(q.paid*money_rate(q.currency,$3)),0)::float8 AS paid,coalesce(sum(q.monthly*money_rate(q.currency,$3)) FILTER (WHERE q.status='accepted'),0)::float8 AS monthly,round((percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM q.answered_at-q.sent_at)/3600) FILTER (WHERE q.status IN ('accepted','declined') AND NOT q.by_hand))::numeric,1)::float8 AS hours,$3::text AS currency"+w, sp.from, sp.to, sp.cur)
	list("series", grid("count(x.id) FILTER (WHERE x.status='accepted') AS accepted,count(x.id) FILTER (WHERE x.status IN ('declined','expired','withdrawn')) AS lost,count(x.id) FILTER (WHERE x.status='sent') AS open", "quotes", "sent_at", ""), sp.from, sp.to, sp.tz)
	list("people", "SELECT coalesce((SELECT name FROM users u WHERE u.id=q.owner_id),'Nobody') AS name,"+sums+w+"GROUP BY q.owner_id ORDER BY won DESC,sent DESC", sp.from, sp.to, sp.cur)
	list("reasons", "SELECT CASE q.reason WHEN 'price' THEN 'The price' WHEN 'time' THEN 'The time is not right' WHEN 'other' THEN 'Chose somebody else' WHEN 'need' THEN 'Not what they need' ELSE 'Something else' END AS name,count(*) AS n"+w+"AND q.status='declined' GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
	list("notes", "SELECT q.id,q.title,q.reason_note AS note,q.answered_at"+w+"AND q.status='declined' AND q.reason_note<>'' ORDER BY q.answered_at DESC LIMIT 20", sp.from, sp.to)
	const lines = " FROM quotes q,jsonb_array_elements(q.doc->'items') i WHERE q.sent_at>=$1 AND q.sent_at<$2 AND jsonb_typeof(q.doc->'items')='array' AND coalesce(i->>'kind','')='' "
	list("products", "SELECT i->>'name' AS name,count(DISTINCT q.id) AS sent,count(DISTINCT q.id) FILTER (WHERE q.status='accepted') AS accepted,coalesce(sum((i->>'qty')::numeric*(i->>'price')::numeric*(1-coalesce((i->>'off')::numeric,0)/100)*money_rate(q.currency,$3)::numeric) FILTER (WHERE q.status='accepted' AND NOT (coalesce((i->>'option')::bool,false) AND NOT coalesce((i->>'on')::bool,false))),0)::float8 AS won"+lines+"GROUP BY 1 ORDER BY won DESC,sent DESC LIMIT 25", sp.from, sp.to, sp.cur)
	list("options", "SELECT i->>'name' AS name,count(*) AS offered,count(*) FILTER (WHERE (i->>'on')::bool) AS taken"+lines+"AND q.status='accepted' AND (i->>'option')::bool GROUP BY 1 ORDER BY 2 DESC LIMIT 15", sp.from, sp.to)
}
