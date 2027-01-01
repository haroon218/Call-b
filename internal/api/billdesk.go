package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/mail"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/jackc/pgx/v5"
)

func knownCurrency(h *hook, k string) error {
	v := strings.ToUpper(strings.TrimSpace(h.str(k)))
	if v == "" {
		return nil
	}
	h.Vals[k] = v
	var ok bool
	if h.Tx.QueryRow(h.R.Context(), "SELECT true FROM currencies WHERE code=$1", v).Scan(&ok); !ok {
		return badField(k, "Add this currency and its exchange rate first.")
	}
	return nil
}

func invoiceResources() {
	p := resources["plans"]
	p.Order = "t.position,t.price_month"
	p.Extra += ",(SELECT count(*) FROM companies c WHERE c.plan_id=t.id AND c.status='active') AS paying"
	p.Fields = append(p.Fields, f("price_year", "Price per year", "num").D(0).B(0, 1e9).L(), f("setup_fee", "Setup fee, once", "num").D(0).B(0, 1e9), f("user_price", "Each additional user, per month", "num").D(0).B(0, 1e9), f("channel_price", "Each additional call at once, per month", "num").D(0).B(0, 1e9),
		f("trial_days", "Free days", "int").D(14).B(0, 365).L(), f("public", "Offer it at sign-up", "bool").L(), f("best", "Mark it as recommended", "bool"), f("about", "Short description", "text"), f("points", "What is in it", "tags").D([]string{}), f("white_label", "Own name and address for the panel", "bool"), f("position", "Order", "int").D(0))
	p.Before = func(h *hook) error {
		if err := knownCurrency(h, "currency"); err != nil {
			return err
		}
		if v, ok := h.Vals["modules"].(string); ok {
			var m []string
			json.Unmarshal([]byte(v), &m)
			for _, x := range m {
				if !slices.Contains(AllModules(), x) {
					return badField("modules", "Unknown module: "+x)
				}
			}
		}
		return nil
	}
	p.Remove = func(h *hook) error {
		var n int
		h.Tx.QueryRow(h.R.Context(), "SELECT count(*) FROM companies WHERE plan_id=$1", h.Row).Scan(&n)
		if n > 0 {
			return conflict(fmt.Sprintf("%d companies have this plan. Give them another one first, or only stop offering it.", n))
		}
		return nil
	}

	c := resources["companies"]
	c.Extra += ",t.lock_why,t.locked_at,t.change_next,t.ends_on,t.leave_why,t.signed_up"
	c.Fields = append(c.Fields, f("cycle", "Pays every", "enum").E("month", "year").D("month"), f("next_invoice", "Next invoice", "date"), f("own_price", "Own price for the plan", "num").N().B(0, 1e9), f("discount", "Discount in percent", "num").B(0, 100), f("discount_until", "Discount until", "date"),
		f("never_lock", "Never close for an open invoice", "bool"), f("own_tax_rate", "Own tax rate in percent", "num").N().B(0, 100), f("bill_name", "Name on the invoice", "text"), f("bill_address", "Address on the invoice", "long"), f("bill_tax_id", "Tax number", "text"), f("bill_email", "Email for invoices", "email"),
		f("white_label", "Own name and address for the panel", "bool"))
	was := c.After
	c.After = func(h *hook) error {
		if was != nil {
			if err := was(h); err != nil {
				return err
			}
		}
		ctx := h.R.Context()
		if _, ok := h.Vals["next_invoice"]; ok { // the day of the month stays the same from then on
			if _, err := h.Tx.Exec(ctx, "UPDATE companies SET bill_day=extract(day FROM next_invoice) WHERE id=$1 AND next_invoice IS NOT NULL", h.Row); err != nil {
				return err
			}
		}
		if _, ok := h.Vals["trial_ends_at"]; ok {
			if _, err := h.Tx.Exec(ctx, "UPDATE companies SET trial_told=1000,status=CASE WHEN status='suspended' AND lock_why='trial' AND trial_ends_at>now() THEN 'trial' ELSE status END WHERE id=$1", h.Row); err != nil {
				return err
			}
		}
		if _, ok := h.Vals["status"]; ok { // a person decided, so the reason of the server does not count any more
			_, err := h.Tx.Exec(ctx, "UPDATE companies SET lock_why='',locked_at=CASE WHEN status='suspended' THEN coalesce(locked_at,now()) END,ends_on=CASE WHEN status='active' AND ends_on<=platform_day() THEN NULL ELSE ends_on END WHERE id=$1", h.Row)
			return err
		}
		_, err := h.Tx.Exec(ctx, "UPDATE companies SET lock_why='',locked_at=NULL WHERE id=$1 AND status<>'suspended' AND lock_why<>''", h.Row)
		return err
	}
	done := c.Done
	c.Done = func(h *hook) error {
		h.S.forget(h.Row)
		h.S.billNow()
		h.S.brandChanged(h.Row)
		if done != nil {
			return done(h)
		}
		return nil
	}

	fields := func() []Field {
		return []Field{f("number", "Invoice", "text").RO().L(), f("kind", "For", "enum").E("plan", "change", "topup", "own", "numbers", "reseller").RO().L(), f("status", "State", "enum").E("draft", "open", "paid", "void", "returned").RO().L(), f("bill_name", "Company", "text").RO(), f("total", "Total", "num").RO().L(), f("currency", "Currency", "text").RO().L(),
			f("issued_on", "Date", "date").RO().L(), f("due_on", "Due", "date").RO().L(), f("paid_at", "Paid", "ts").RO().L()}
	}
	const more = "t.code,t.plan,t.from_on,t.to_on,t.subtotal,t.tax,t.tax_name,t.tax_rate,t.tax_included,t.topup,t.note,t.paid_by,t.reference,t.lines,t.status='open' AND t.due_on<platform_day() AS late,(SELECT p.status FROM payments p WHERE p.invoice_id=t.id AND p.status='check' LIMIT 1) AS paying"
	marks := map[string]string{"late": "t.status='open' AND t.due_on<platform_day()", "open": "t.status='open'"}
	flags := [][2]string{{"open", "Not paid yet"}, {"late", "Overdue"}}
	define(&Resource{Name: "invoices", Label: "Invoices", One: "invoice", Table: "invoices", View: "invoices.view", Edit: "invoices.edit", NoCreate: true, NoDelete: true, Where: "t.status<>'draft'", Search: []string{"number"}, Order: "t.id DESC", Empty: "Invoices of your plan and of the balance appear here.", Extra: more, Fields: fields(), Marks: marks, Flags: flags})
	pf := fields()
	pf = append(pf, f("company_id", "Company", "ref").To("companies").RO(), f("bill_address", "Address", "long").RO(), f("bill_email", "Email", "text").RO(), f("sent_at", "Sent", "ts").RO(), f("opened_at", "Opened", "ts").RO(), f("made_by", "Made by", "text").RO())
	pf[3].List = true
	define(&Resource{Name: "platform_invoices", Label: "Invoices", One: "invoice", Table: "invoices", Platform: true, Where: "t.reseller_id IS NULL", NoCreate: true, NoDelete: true, Search: []string{"number", "bill_name", "reference"}, Order: "t.id DESC", Empty: "Invoices of all companies appear here.", Extra: more, Fields: pf, Marks: marks, Flags: flags})

	m := *resources["pay_methods"]
	m.Name, m.Module, m.View, m.Edit, m.Platform, m.Where = "platform_pay_methods", "", "", "", true, "t.company_id IS NULL"
	m.Empty = "Connect a payment service or enter your bank account, and companies can pay their invoices from a link."
	m.Fields = slices.Clone(m.Fields)
	define(&m)
	define(&Resource{Name: "platform_payments", Label: "Payments", One: "payment", Table: "payments", Platform: true, Where: "t.company_id IS NULL", NoCreate: true, NoDelete: true, Search: []string{"name", "about", "reference"}, Order: "t.status='check' DESC,t.id DESC", Empty: "Payments of invoices appear here.",
		Extra:  "t.code,t.invoice_id,t.problem,t.paid_by,(SELECT m.name FROM pay_methods m WHERE m.id=t.method_id) AS method",
		Fields: []Field{f("name", "Company", "text").RO().L(), f("about", "For", "text").RO().L(), f("amount", "Amount", "num").RO().L(), f("currency", "Currency", "text").RO().L(), f("status", "State", "enum").E("open", "check", "paid", "expired", "cancelled", "returned").RO().L(), f("reference", "Number", "text").RO().L(), f("created_at", "Asked", "ts").RO().L(), f("paid_at", "Paid", "ts").RO().L()},
		Marks:  map[string]string{"check": "t.status='check'"}, Flags: [][2]string{{"check", "To confirm"}}})
	define(&Resource{Name: "signups", Label: "Sign-ups", One: "sign-up", Table: "signups", Platform: true, NoCreate: true, Search: []string{"company", "name", "email", "phone"}, Order: "t.id DESC", Empty: "Companies that sign up on your page appear here.",
		Extra:  "t.made_id,t.why,t.decided_at,(SELECT c.status FROM companies c WHERE c.id=t.made_id) AS company_status,(SELECT c.next_invoice IS NOT NULL FROM companies c WHERE c.id=t.made_id) AS pays",
		Fields: []Field{f("company", "Company", "text").RO().L(), f("name", "Person", "text").RO().L(), f("email", "Email", "text").RO().L(), f("phone", "Phone", "text").RO(), f("plan_id", "Plan", "ref").To("plans").RO().L(), f("cycle", "Pays every", "enum").E("month", "year").RO(), f("status", "State", "enum").E("new", "waiting", "open", "refused").RO().L(), f("country_code", "Country code", "text").RO(), f("timezone", "Time zone", "text").RO(), f("came_from", "Came from", "text").RO(), f("ip", "Address on the internet", "text").RO(), f("created_at", "Signed up", "ts").RO().L(), f("confirmed_at", "Confirmed", "ts").RO()},
		Marks:  map[string]string{"waiting": "t.status='waiting'"}, Flags: [][2]string{{"waiting", "Waiting for you"}}})
}

func (s *Server) billRoutes() {
	h := s.handle
	s.invoicePublic()
	s.ownSubscription()
	h("GET /api/platform/setup", "super", func(r *http.Request, _ *Ident) (any, error) {
		u, err := s.setup(r.Context())
		if err != nil {
			return nil, err
		}
		out := M{}
		b, _ := json.Marshal(u)
		json.Unmarshal(b, &out)
		_, _, e := s.mailFrom(r.Context(), 0, true)
		out["has_mail"], out["signup_url"], out["today"], out["hook_url"] = e == nil, s.Cfg.PublicURL+"/signup", u.today().Format("2006-01-02"), s.Cfg.PublicURL+"/pay-hook/"
		var ways, plans, unbilled int
		s.DB.Sys.QueryRow(r.Context(), "SELECT (SELECT count(*) FROM pay_methods WHERE company_id IS NULL AND enabled),(SELECT count(*) FROM plans WHERE public),(SELECT count(*) FROM companies WHERE status='active' AND plan_id IS NOT NULL AND next_invoice IS NULL)").Scan(&ways, &plans, &unbilled)
		out["ways"], out["public_plans"], out["unbilled"] = ways, plans, unbilled
		return out, nil
	})
	h("PUT /api/platform/setup", "super", s.setupSave)
	h("GET /api/platform/subscriptions", "super", s.subscriptions)
	h("GET /api/platform/revenue", "super", s.revenue)
	s.both("POST /companies/{id}/plan", s.platformPlan)
	s.both("GET /companies/{id}/subscription", func(r *http.Request, _ *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.subPage(r.Context(), n, true)
	})
	h("GET /api/platform/pay-kinds", "super", func(*http.Request, *Ident) (any, error) { return payKinds, nil })
	h("POST /api/platform/pay-methods/{id}/check", "super", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Amount          float64
			Currency, Email string
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		return s.payMethodCheck(r, n, 0, in.Amount, in.Currency, first(in.Email, id.Email))
	})
	h("POST /api/platform/payments/{id}/{do}", "super", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		p, err := s.paymentBy(r.Context(), "p.id=$1 AND p.company_id IS NULL", n)
		if err != nil {
			return nil, notFound()
		}
		var in struct{ Reference string }
		if err = body(r, &in); err != nil {
			return nil, err
		}
		switch r.PathValue("do") {
		case "look":
			s.lookAt(r.Context(), "payment_id=$1", p.ID)
		case "paid":
			if p.Status == "paid" || p.Status == "returned" || p.Status == "cancelled" {
				return nil, conflict("This is not possible in the state it has now.")
			}
			err = s.paid(r.Context(), p.ID, 0, id.Name, first(in.Reference, p.Reference), id.User)
		case "not-paid":
			var t int64
			if s.DB.Sys.QueryRow(r.Context(), "UPDATE payments SET status='open',reference='',problem='The transfer was not found.' WHERE id=$1 AND status='check' RETURNING id", p.ID).Scan(&t) != nil {
				return nil, conflict("This is not possible in the state it has now.")
			}
			if p.Invoice != nil {
				if v, e := s.invoiceBy(r.Context(), "i.id=$1", *p.Invoice); e == nil && v.Company != nil {
					s.companyMail(r.Context(), *v.Company, v.BillEmail, "", "invoice", "We could not find your transfer for "+v.Number, "Hello,\n\nyou told us that invoice "+v.Number+" of "+v.sum()+" is paid with number "+p.Reference+". We could not find this transfer. Please check the number and the account, or pay in another way.", "Open the invoice", s.invoiceURL(v))
				}
			}
		default:
			return nil, notFound()
		}
		if err == nil {
			s.audit(r, id, r.PathValue("do"), "platform payment", p.ID, M{"amount": p.Amount, "about": p.About})
		}
		return nil, err
	})
	s.both("POST /invoices", s.invoiceWrite)
	s.both("PUT /invoices/{id}", s.invoiceWrite)
	s.both("POST /invoices/{id}/{do}", s.invoiceDo)
	s.both("GET /invoices/{id}/pdf", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		in, err := s.invoiceBy(r.Context(), "i.id=$1 AND coalesce(i.reseller_id,0)=$2", n, id.seller())
		if err != nil {
			return nil, err
		}
		return fileReply(func(w http.ResponseWriter, r *http.Request) {
			if err := s.pdfReply(w, r, in); err != nil {
				writeErr(w, r, err)
			}
		}), nil
	})
}

// payMethodCheck asks a payment service for a link, to see that the key works.
func (s *Server) payMethodCheck(r *http.Request, method, company int64, amount float64, cur, email string) (any, error) {
	if cur = strings.ToUpper(cur); !curCode.MatchString(cur) || amount <= 0 {
		return nil, bad("Enter an amount and a currency for the test.")
	}
	m, err := s.payMethods(r.Context(), "m.id=$1 AND m.company_id IS NOT DISTINCT FROM nullif($2::bigint,0)", method, company)
	if err != nil {
		return nil, err
	}
	if len(m) == 0 {
		return nil, notFound()
	}
	if m[0].Kind == "transfer" {
		return nil, bad("A transfer has nothing to test.")
	}
	p := &payment{Company: company, Code: "test" + shortCode(), Amount: amount, Currency: cur, About: "Test", Email: email}
	ext, link, err := s.makeLink(r.Context(), &m[0], p)
	if err != nil {
		return nil, &Err{502, "payment_service", asText(err), ""}
	}
	state, _, err := s.linkState(r.Context(), &m[0], ext, p.Code, p.Currency)
	if err != nil {
		s.payNote(r.Context(), &m[0], err)
		return nil, &Err{502, "payment_service", "The link was made, but its state could not be read. " + asText(err), ""}
	}
	if state == "paid" {
		return nil, &Err{502, "payment_service", "A new link counts as paid already. Check the words that mean paid.", ""}
	}
	return M{"link": link, "id": ext}, nil
}

// gift books balance that a company does not pay.
func (s *Server) gift(ctx context.Context, company int64, amount float64) error {
	return pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		_, err := pbx.Post(ctx, tx, pbx.Entry{Company: company, Kind: "topup", Amount: amount, Note: "To start with", By: "Sign-up"})
		return err
	})
}

func (s *Server) billNow() {
	select {
	case s.billWake <- struct{}{}:
	default:
	}
}

var webAddress = regexp.MustCompile(`^https?://[^\s]+\.[^\s]+$`)

// check looks at what somebody entered. Numbers of invoices below next are used.
func (u *platformSetup) check(next int) error {
	for k, v := range map[string]*string{"email": &u.Email, "signup_tell": &u.SignupTell} {
		if *v = strings.TrimSpace(*v); *v != "" {
			var err error
			if *v, err = mail.Address(*v); err != nil {
				return badField(k, "Enter one email address.")
			}
		}
	}
	for k, v := range map[string]*string{"terms_url": &u.TermsURL, "privacy_url": &u.PrivacyURL} {
		if *v = strings.TrimSpace(*v); *v != "" && !webAddress.MatchString(*v) {
			return badField(k, "Enter a full address that starts with https://")
		}
	}
	if u.RemindDays == nil {
		u.RemindDays = []int{}
	}
	if u.TrialRemind == nil {
		u.TrialRemind = []int{}
	}
	slices.Sort(u.RemindDays)
	slices.Sort(u.TrialRemind)
	u.RemindDays, u.TrialRemind = slices.Compact(u.RemindDays), slices.Compact(u.TrialRemind)
	block := []string{}
	for _, d := range u.SignupBlock {
		if d = strings.ToLower(strings.TrimLeft(strings.TrimSpace(d), "@.")); d != "" {
			block = append(block, d)
		}
	}
	u.SignupBlock = block
	switch {
	case !strings.Contains(u.NumberFormat, "{{number}}") || len(u.NumberFormat) > 60:
		return badField("number_format", "The form of the number needs {{number}}.")
	case u.NextNumber < 1:
		return badField("next_number", "Start with 1 or more.")
	case u.NextNumber < next:
		return badField("next_number", fmt.Sprintf("Numbers up to %d are used already.", next-1))
	case u.DueDays < 0 || u.DueDays > 180 || u.AheadDays < 0 || u.AheadDays > 60:
		return badField("due_days", "At most 180 days to pay, and at most 60 days before a period.")
	case !(u.TaxRate >= 0 && u.TaxRate <= 100):
		return badField("tax_rate", "Between 0 and 100.")
	case slices.ContainsFunc(u.RemindDays, func(d int) bool { return d < -60 || d > 180 }) || len(u.RemindDays) > 8:
		return badField("remind_days", "At most 8 reminders, up to 60 days before and 180 days after.")
	case slices.ContainsFunc(u.TrialRemind, func(d int) bool { return d < 1 || d > 90 }) || len(u.TrialRemind) > 8:
		return badField("trial_remind", "Between 1 and 90 days before the end.")
	case u.LockAfter < 0 || u.LockAfter > 365:
		return badField("lock_after", "Between 0 and 365 days.")
	case !(u.TopupMin > 0 && u.TopupMin <= 1e7):
		return badField("topup_min", "Enter an amount above 0.")
	case !(u.SignupCredit >= 0 && u.SignupCredit <= 1e6):
		return badField("signup_credit", "Between 0 and 1,000,000.")
	case u.InvoicesOn && strings.TrimSpace(u.LegalName) == "":
		return badField("legal_name", "Enter who writes the invoices first.")
	}
	return nil
}

func (s *Server) setupSave(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	u, err := s.setup(ctx)
	if err != nil {
		return nil, err
	}
	was := *u
	if err = body(r, u); err != nil {
		return nil, err
	}
	if _, err := time.LoadLocation(u.Timezone); err != nil || u.Timezone == "" {
		return nil, badField("timezone", "Use a time zone such as Asia/Karachi.")
	}
	if err = u.check(was.NextNumber); err != nil {
		return nil, err
	}
	if u.SignupOn {
		if _, _, err := s.mailFrom(ctx, 0, true); err != nil {
			return nil, badField("signup_on", "Set up the mail server first. A sign-up is confirmed with an email.")
		}
		var plans, priced int
		var deck bool
		if err = s.DB.Sys.QueryRow(ctx, "SELECT count(*),count(*) FILTER (WHERE modules && '{calls,dialer,robocall}'),exists(SELECT 1 FROM rate_decks WHERE id=$1 AND kind='price') FROM plans WHERE public", u.SignupDeck).Scan(&plans, &priced, &deck); err != nil {
			return nil, err
		}
		if plans == 0 {
			return nil, badField("signup_on", "Offer at least one plan at sign-up first. You find it in the plan.")
		}
		if priced > 0 && u.PaysCalls && !deck {
			return nil, badField("signup_deck_id", "Choose what new companies pay for calls. Without it they could call over your carriers for free.")
		}
	}
	if _, err = s.DB.Sys.Exec(ctx, `UPDATE platform_setup SET legal_name=$1,address=$2,tax_id=$3,email=$4,phone=$5,website=$6,timezone=$7,invoices_on=$8,send_auto=$9,number_format=$10,next_number=greatest(next_number,$11),due_days=$12,ahead_days=$13,tax_name=$14,tax_rate=$15,tax_included=$16,invoice_note=$17,remind_days=$18,lock_after=$19,trial_remind=$20,
		change_plan=$21,change_seats=$22,can_leave=$23,topups=$24,topup_min=$25,signup_on=$26,signup_approve=$27,signup_text=$28,terms_url=$29,privacy_url=$30,signup_block=$31,signup_tell=$32,signup_pays_calls=$33,signup_credit=$34,signup_deck_id=$35`,
		strings.TrimSpace(u.LegalName), strings.TrimSpace(u.Address), strings.TrimSpace(u.TaxID), u.Email, strings.TrimSpace(u.Phone), strings.TrimSpace(u.Website), u.Timezone, u.InvoicesOn, u.SendAuto, strings.TrimSpace(u.NumberFormat), u.NextNumber, u.DueDays, u.AheadDays, strings.TrimSpace(u.TaxName), u.TaxRate, u.TaxIncluded, u.InvoiceNote, u.RemindDays, u.LockAfter, u.TrialRemind,
		u.ChangePlan, u.ChangeSeats, u.CanLeave, u.Topups, u.TopupMin, u.SignupOn, u.Approve, u.SignupText, u.TermsURL, u.PrivacyURL, u.SignupBlock, u.SignupTell, u.PaysCalls, u.SignupCredit, u.SignupDeck); err != nil {
		return nil, err
	}
	s.billNow()
	s.audit(r, id, "changed", "platform setup", "", M{"invoices": u.InvoicesOn, "signup": u.SignupOn})
	return nil, nil
}

// ── invoices by hand ──

func (s *Server) invoiceWrite(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Company int64      `json:"company_id"`
		Lines   []billLine `json:"lines"`
		Days    *int       `json:"due_days"`
		Note    string     `json:"note"`
		Cur     string     `json:"currency"`
		Issue   bool       `json:"issue"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	old := int64(0)
	if r.PathValue("id") != "" {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		old = n
	}
	l := []billLine{}
	for _, x := range in.Lines {
		if x.Text = strings.TrimSpace(x.Text); x.Text == "" && x.Price == 0 {
			continue
		}
		if x.Text == "" || len([]rune(x.Text)) > 300 {
			return nil, badField("lines", "Write for what each line is.")
		}
		if math.IsNaN(x.Qty) || x.Qty <= 0 || x.Qty > 1e6 || math.IsNaN(x.Price) || math.Abs(x.Price) > 1e9 {
			return nil, badField("lines", "Check the quantity and the price of “"+x.Text+"”.")
		}
		x.Amount = round2(x.Qty * x.Price)
		l = append(l, x)
	}
	if len(l) == 0 || len(l) > 60 {
		return nil, badField("lines", "Add at least one line.")
	}
	if sumOf(l) < 0 {
		return nil, badField("lines", "The sum cannot be below 0.")
	}
	ctx := r.Context()
	u, err := s.setupOf(ctx, s.DB.Sys, id.seller())
	if err != nil {
		return nil, err
	}
	if in.Issue && strings.TrimSpace(u.LegalName) == "" {
		return nil, bad("Enter who writes the invoices first, under Invoice settings.")
	}
	due := u.DueDays
	if in.Days != nil {
		if due = *in.Days; due < 0 || due > 365 {
			return nil, badField("due_days", "Between 0 and 365 days.")
		}
	}
	var n int64
	name := s.sellerName(ctx, u)
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		kind := "own"
		var from, to *time.Time
		if old != 0 { // the draft is written again
			v, err := readInvoices(ctx, tx, "i.id=$1 AND i.status='draft' AND coalesce(i.reseller_id,0)=$2 FOR UPDATE", old, id.seller())
			if err != nil {
				return err
			}
			if len(v) == 0 || v[0].Company == nil {
				return conflict("Only a draft can be changed. Cancel the invoice and write a new one.")
			}
			in.Company, kind, from, to, in.Cur = *v[0].Company, v[0].Kind, v[0].From, v[0].To, first(in.Cur, v[0].Currency)
			if _, err = tx.Exec(ctx, "DELETE FROM invoices WHERE id=$1", old); err != nil {
				return err
			}
		}
		x, err := readSub(ctx, tx, in.Company, false)
		if err != nil || x.Reseller != id.seller() {
			return badField("company_id", "Choose a company.")
		}
		if in.Cur = strings.ToUpper(in.Cur); in.Cur == "" {
			tx.QueryRow(ctx, "SELECT coalesce((SELECT currency FROM plans p WHERE p.id=c.plan_id),billing_currency) FROM companies c WHERE id=$1", in.Company).Scan(&in.Cur)
		}
		var ok bool
		if tx.QueryRow(ctx, "SELECT true FROM currencies WHERE code=$1", in.Cur).Scan(&ok); !ok {
			return badField("currency", "Add this currency and its exchange rate first.")
		}
		if n, err = makeInvoice(ctx, tx, u, x, newInvoice{Kind: kind, Lines: l, From: from, To: to, Note: strings.TrimSpace(in.Note), By: id.Name, Currency: in.Cur}); err != nil || !in.Issue {
			return err
		}
		return issue(ctx, tx, u, name, n, u.today().AddDate(0, 0, due))
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, map[bool]string{true: "issued", false: "drafted"}[in.Issue], "invoice", n, M{"company": in.Company, "total": sumOf(l)})
	if in.Issue {
		s.issued(ctx, n)
	}
	return M{"id": n}, nil
}

func (s *Server) invoiceDo(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		By, Reference, On, Why string
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	v, err := s.invoiceBy(ctx, "i.id=$1 AND coalesce(i.reseller_id,0)=$2", n, id.seller())
	if err != nil {
		return nil, err
	}
	do := r.PathValue("do")
	exec := func(sql string, args ...any) error {
		t, err := s.DB.Sys.Exec(ctx, sql, append([]any{n}, args...)...)
		if err == nil && t.RowsAffected() == 0 {
			err = conflict("This is not possible in the state it has now.")
		}
		return err
	}
	switch do {
	case "issue":
		u, e := s.setupOf(ctx, s.DB.Sys, id.seller())
		if e != nil {
			return nil, e
		}
		if strings.TrimSpace(u.LegalName) == "" {
			return nil, bad("Enter who writes the invoices first, under Invoice settings.")
		}
		from := u.today()
		if v.From != nil {
			from = maxTime(from, *v.From)
		}
		name := s.sellerName(ctx, u)
		if err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error { return issue(ctx, tx, u, name, n, from.AddDate(0, 0, u.DueDays)) }); err == nil {
			s.issued(ctx, n)
		}
	case "send":
		if v.Status == "draft" || v.Status == "void" {
			return nil, conflict("Only an issued invoice can be sent.")
		}
		if v.Company == nil {
			return nil, conflict("The company was deleted.")
		}
		if !s.canMail(ctx, id.seller()) {
			return nil, conflict("No mail server is set up yet, so no email can be sent.")
		}
		s.invoiceMail(ctx, v, map[bool]string{true: "paid", false: "new"}[v.Status == "paid"])
	case "paid":
		var on *time.Time
		if in.On != "" {
			d, e := time.Parse("2006-01-02", in.On)
			if e != nil || d.After(time.Now().AddDate(0, 0, 1)) {
				return nil, badField("on", "Enter the day on which the money came.")
			}
			on = &d
		}
		err = s.invoicePaid(ctx, n, first(strings.TrimSpace(in.By), "bank transfer"), strings.TrimSpace(in.Reference), on)
	case "void":
		if strings.TrimSpace(in.Why) == "" {
			return nil, badField("why", "Write why the invoice is cancelled.")
		}
		if err = exec("UPDATE invoices SET status='void',note=CASE WHEN note='' THEN $2 ELSE note||E'\\n'||$2 END WHERE id=$1 AND status='open'", "Cancelled: "+cutRunes(strings.TrimSpace(in.Why), 300)); err == nil {
			s.DB.Sys.Exec(ctx, "UPDATE payments SET status='cancelled' WHERE invoice_id=$1 AND status IN ('open','check')", n)
			if v.Company != nil {
				var open bool
				if e := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) (e error) { open, e = reopen(ctx, tx, *v.Company, false); return }); e == nil && open {
					s.forget(*v.Company)
				}
			}
		}
	case "returned":
		if v.Topup > 0 {
			return nil, conflict("This money is in the balance of the company. Take it off there with a correction.")
		}
		err = exec("UPDATE invoices SET status='returned',note=CASE WHEN note='' THEN $2 ELSE note||E'\\n'||$2 END WHERE id=$1 AND status='paid'", "Money given back. "+cutRunes(strings.TrimSpace(in.Why), 300))
	case "delete":
		err = exec("DELETE FROM invoices WHERE id=$1 AND status='draft'")
	default:
		return nil, notFound()
	}
	if err != nil {
		return nil, err
	}
	s.changed("invoices", deref(v.Company))
	s.audit(r, id, do, "invoice", n, M{"number": v.Number, "total": v.Total, "reference": in.Reference, "why": in.Why})
	return nil, nil
}

// ── what a company sees ──

func (s *Server) subPage(ctx context.Context, company int64, all bool) (any, error) {
	x, err := readSub(ctx, s.DB.Sys, company, false)
	if err != nil {
		return nil, notFound()
	}
	u, err := s.setupOf(ctx, s.DB.Sys, x.Reseller)
	if err != nil {
		return nil, err
	}
	plans, err := plansFor(ctx, s.DB.Sys, x.Reseller, deref(x.PlanID), all)
	if err != nil {
		return nil, err
	}
	eu, ec := x.extra()
	out := M{"id": x.ID, "name": x.Name, "status": x.Status, "closed": x.Lock, "plan": x.plan, "cycle": x.Cycle, "next": x.Next, "change": x.Wish, "ends_on": x.Ends, "trial_ends_at": x.TrialEnds, "users": x.Users, "channels": x.Channels, "used": x.Used, "extra_users": eu, "extra_channels": ec, "plans": plans,
		"bill": M{"bill_name": x.BillName, "bill_address": x.BillAddress, "bill_tax_id": x.BillTax, "bill_email": x.BillEmail}, "may": M{"plan": u.ChangePlan || all, "seats": u.ChangeSeats || all, "leave": u.CanLeave, "topup": u.Topups}, "topup_min": u.TopupMin, "tax_name": u.TaxName, "tax_rate": u.TaxRate, "tax_included": u.TaxIncluded, "help": u.Email, "help_phone": u.Phone, "today": u.today()}
	if x.OwnTax != nil {
		out["tax_rate"] = *x.OwnTax
	}
	if x.plan != nil {
		from := u.today()
		if x.Next != nil {
			from = *x.Next
		}
		n := x
		if x.Wish != nil {
			if p, e := planFor(ctx, s.DB.Sys, x.Reseller, x.Wish.Plan); e == nil {
				n = x.with(p, *x.Wish)
			}
		}
		l := n.lines(from, after(from, n.Cycle, n.Day))
		out["next_lines"], out["next_sum"] = l, sumOf(l)
		cur := x.lines(from, after(from, x.Cycle, x.Day))
		out["each"] = sumOf(cur)
	}
	open, err := db.List(ctx, s.DB.Sys, "SELECT id,number,code,total::float8,currency,due_on,kind,due_on<$2::date AS late,(SELECT true FROM payments p WHERE p.invoice_id=i.id AND p.status='check' LIMIT 1) AS checking,CASE WHEN kind IN ('plan','change','numbers','reseller') AND $3>0 AND NOT (SELECT never_lock FROM companies c WHERE c.id=i.company_id) THEN due_on+$3+1 END AS closes_on FROM invoices i WHERE company_id=$1 AND status='open' ORDER BY due_on", company, u.today(), u.LockAfter)
	if err != nil {
		return nil, err
	}
	out["open"] = open
	return out, nil
}

type planAsk struct {
	Plan     int64  `json:"plan_id"`
	Cycle    string `json:"cycle"`
	Users    int    `json:"users"`
	Channels int    `json:"channels"`
	Preview  bool   `json:"preview"`
	Start    string `json:"start"` // the platform can begin on another day
}

type rollback struct{}

func (rollback) Error() string { return "only a preview" }

func (s *Server) choosePlan(ctx context.Context, company int64, in planAsk, by string, all bool) (*quote, error) {
	u, err := s.setupOf(ctx, s.DB.Sys, s.sellerOf(ctx, company))
	if err != nil {
		return nil, err
	}
	name := s.sellerName(ctx, u)
	var q *quote
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		x, err := readSub(ctx, tx, company, true)
		if err != nil {
			return notFound()
		}
		p, err := planFor(ctx, tx, x.Reseller, in.Plan)
		if err != nil {
			return err
		}
		if !all {
			mine := x.PlanID != nil && *x.PlanID == p.ID
			switch {
			case !p.Public && !mine:
				return badField("plan_id", "That plan does not exist.")
			case !mine && !u.ChangePlan && x.Lock != "trial" && x.Lock != "left" && x.Status != "trial":
				return conflict("Contact your provider to change the plan.")
			case !u.ChangeSeats && (in.Users > max(x.Users, p.MaxUsers) || in.Channels > max(x.Channels, p.MaxChannels)):
				return conflict("Contact your provider for more users.")
			}
		}
		if in.Cycle == "" {
			in.Cycle = x.Cycle
		}
		if q, err = changeSub(ctx, tx, u, name, x, p, wish{p.ID, in.Cycle, in.Users, in.Channels}, by); err != nil {
			return err
		}
		if in.Preview {
			return rollback{}
		}
		return nil
	})
	if _, ok := err.(rollback); ok {
		q.Invoice = 0
		return q, nil
	}
	if err != nil {
		return nil, err
	}
	s.forget(company)
	s.brandChanged(company)
	s.changed("companies", company)
	if q.Invoice != 0 {
		s.issued(ctx, q.Invoice)
	}
	return q, nil
}

func (s *Server) ownSubscription() {
	h := s.handle
	h("GET /api/subscription", "invoices.view", func(r *http.Request, id *Ident) (any, error) { return s.subPage(r.Context(), id.Company, false) })
	h("POST /api/subscription", "invoices.edit", func(r *http.Request, id *Ident) (any, error) {
		var in planAsk
		if err := body(r, &in); err != nil {
			return nil, err
		}
		q, err := s.choosePlan(r.Context(), id.Company, in, id.Name, false)
		if err != nil {
			return nil, err
		}
		if !in.Preview {
			s.audit(r, id, "chose", "plan", in.Plan, M{"cycle": in.Cycle, "users": in.Users, "total": q.Total})
			s.tellSeller(r.Context(), s.sellerOf(r.Context(), id.Company), "A plan was changed: "+s.companyName(r.Context(), id.Company), s.companyName(r.Context(), id.Company)+" changed its plan or its number of people.", "/platform/companies/"+itoa(id.Company))
			if q.Invoice != 0 && q.Total > 0 {
				if v, e := s.invoiceBy(r.Context(), "i.id=$1", q.Invoice); e == nil {
					link, e := s.payLink(r.Context(), v)
					return M{"quote": q, "url": link, "no_way": e != nil}, nil
				}
			}
		}
		return M{"quote": q}, nil
	})
	h("DELETE /api/subscription/change", "invoices.edit", func(r *http.Request, id *Ident) (any, error) {
		_, err := s.DB.Sys.Exec(r.Context(), "UPDATE companies SET change_next=NULL WHERE id=$1", id.Company)
		s.audit(r, id, "took back", "plan change", "", nil)
		return nil, err
	})
	h("PUT /api/subscription/bill", "invoices.edit", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			Name    string `json:"bill_name"`
			Address string `json:"bill_address"`
			Tax     string `json:"bill_tax_id"`
			Email   string `json:"bill_email"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Email = strings.TrimSpace(in.Email); in.Email != "" {
			a, err := mail.Address(in.Email)
			if err != nil {
				return nil, badField("bill_email", "Enter one email address.")
			}
			in.Email = a
		}
		if len(in.Name) > 200 || len(in.Address) > 600 || len(in.Tax) > 60 {
			return nil, bad("One of the texts is too long.")
		}
		_, err := s.DB.Sys.Exec(r.Context(), "UPDATE companies SET bill_name=$2,bill_address=$3,bill_tax_id=$4,bill_email=$5 WHERE id=$1", id.Company, strings.TrimSpace(in.Name), strings.TrimSpace(in.Address), strings.TrimSpace(in.Tax), in.Email)
		s.audit(r, id, "changed", "invoice address", "", nil)
		return nil, err
	})
	h("POST /api/subscription/leave", "invoices.edit", func(r *http.Request, id *Ident) (any, error) {
		var in struct{ Why string }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		u, err := s.setupOf(r.Context(), s.DB.Sys, s.sellerOf(r.Context(), id.Company))
		if err != nil {
			return nil, err
		}
		if !u.CanLeave {
			return nil, conflict("Contact your provider to end the account.")
		}
		var on time.Time // what is paid for can be used
		if err = s.DB.Sys.QueryRow(r.Context(), "UPDATE companies SET ends_on=greatest(coalesce(next_invoice,trial_ends_at::date,$3::date),$3::date),leave_why=$2,change_next=NULL WHERE id=$1 AND status<>'suspended' RETURNING ends_on", id.Company, cutRunes(strings.TrimSpace(in.Why), 1000), u.today()).Scan(&on); err != nil {
			return nil, conflict("This account is closed already.")
		}
		name := s.companyName(r.Context(), id.Company)
		s.audit(r, id, "ends", "account", id.Company, M{"on": on.Format("2006-01-02"), "why": in.Why})
		s.tellSeller(r.Context(), u.Reseller, name+" wants to leave", name+" ends the account on "+dateText(on)+".\n\n"+first(strings.TrimSpace(in.Why), "No reason was given."), "/platform/companies/"+itoa(id.Company))
		s.companyMail(r.Context(), id.Company, "", "", "account", "Your account ends on "+dateText(on), "Hello,\n\nyou ended the account of "+name+". Everything works until "+dateText(on)+", and no more invoices are written. If you change your mind, you can take it back until then.", "Open my plan", s.Cfg.PublicURL+"/your-plan")
		return M{"on": on}, nil
	})
	h("DELETE /api/subscription/leave", "invoices.edit", func(r *http.Request, id *Ident) (any, error) {
		_, err := s.DB.Sys.Exec(r.Context(), "UPDATE companies SET ends_on=NULL,leave_why='' WHERE id=$1 AND status<>'suspended'", id.Company)
		s.audit(r, id, "stays", "account", id.Company, nil)
		return nil, err
	})
	h("POST /api/invoices/{id}/pay", "invoices.edit", func(r *http.Request, id *Ident) (any, error) {
		in, err := s.ownInvoice(r, id)
		if err != nil {
			return nil, err
		}
		link, err := s.payLink(r.Context(), in)
		return M{"url": link}, err
	})
	h("GET /api/invoices/{id}/pdf", "invoices.view", func(r *http.Request, id *Ident) (any, error) {
		in, err := s.ownInvoice(r, id)
		if err != nil {
			return nil, err
		}
		return fileReply(func(w http.ResponseWriter, r *http.Request) {
			if err := s.pdfReply(w, r, in); err != nil {
				writeErr(w, r, err)
			}
		}), nil
	})
	h("POST /api/subscription/topup", "invoices.edit", func(r *http.Request, id *Ident) (any, error) {
		var in struct{ Amount float64 }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		ctx := r.Context()
		u, err := s.setupOf(ctx, s.DB.Sys, s.sellerOf(ctx, id.Company))
		if err != nil {
			return nil, err
		}
		if in.Amount = round2(in.Amount); !u.Topups {
			return nil, conflict("Contact your provider to add balance.")
		} else if !(in.Amount >= u.TopupMin) || in.Amount > 1e7 {
			return nil, badField("amount", "Enter at least "+cash(u.TopupMin, "")+".")
		}
		if !s.limits.ok("topup:"+itoa(id.Company), 20, time.Hour) {
			return nil, &Err{429, "slow_down", "Too many attempts. Wait a while and try again.", ""}
		}
		var n int64
		name := s.sellerName(ctx, u)
		err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
			x, err := readSub(ctx, tx, id.Company, true)
			if err != nil {
				return err
			}
			var cur string
			var on bool
			if err = tx.QueryRow(ctx, "SELECT billing_currency,billing_on FROM companies WHERE id=$1", id.Company).Scan(&cur, &on); err != nil {
				return err
			}
			if !on {
				return conflict("Your calls are not paid from a balance.")
			}
			// Only one open request at a time, so that nobody pays an old one.
			if _, err = tx.Exec(ctx, "WITH v AS (UPDATE invoices SET status='void',note='Another amount was chosen.' WHERE company_id=$1 AND status='open' AND kind='topup' AND NOT EXISTS (SELECT 1 FROM payments p WHERE p.invoice_id=invoices.id AND p.status='check') RETURNING id) UPDATE payments SET status='cancelled' WHERE invoice_id IN (SELECT id FROM v) AND status='open'", id.Company); err != nil {
				return err
			}
			x.plan = nil
			if n, err = makeInvoice(ctx, tx, u, x, newInvoice{Kind: "topup", Lines: []billLine{{"Balance for calls", 1, in.Amount, in.Amount}}, Topup: in.Amount, By: id.Name, Currency: cur}); err != nil {
				return err
			}
			return issue(ctx, tx, u, name, n, u.today().AddDate(0, 0, u.DueDays))
		})
		if err != nil {
			return nil, err
		}
		v, err := s.invoiceBy(ctx, "i.id=$1", n)
		if err != nil {
			return nil, err
		}
		s.changed("invoices", id.Company)
		s.audit(r, id, "asked for balance", "invoice", n, M{"amount": in.Amount})
		link, e := s.payLink(ctx, v)
		if e != nil { // no way to pay online: the invoice goes out by email
			s.invoiceMail(ctx, v, "new")
		}
		return M{"url": link, "number": v.Number, "no_way": e != nil}, nil
	})
}

func (s *Server) ownInvoice(r *http.Request, id *Ident) (*invoice, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return s.invoiceBy(r.Context(), "i.id=$1 AND i.company_id=$2 AND i.status<>'draft'", n, id.Company)
}

// platformPlan changes the plan of a company, or begins to charge it.
func (s *Server) platformPlan(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in planAsk
	if err = body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	if id.desk {
		if err = s.maySell(ctx, id.Company, in.Plan); err != nil {
			return nil, err
		}
	}
	if in.Start != "" { // no invoice now; the first one is written on that day
		d, e := time.Parse("2006-01-02", in.Start)
		if e != nil || d.Before(time.Now().AddDate(-1, 0, 0)) || d.After(time.Now().AddDate(3, 0, 0)) {
			return nil, badField("start", "Choose a day within the last year or the next three.")
		}
		p, e := planFor(ctx, s.DB.Sys, s.sellerOf(ctx, n), in.Plan)
		if e != nil {
			return nil, e
		}
		if in.Cycle != "year" {
			in.Cycle = "month"
		}
		if in.Preview {
			x, e := readSub(ctx, s.DB.Sys, n, false)
			if e != nil {
				return nil, notFound()
			}
			w := x.with(p, wish{p.ID, in.Cycle, max(in.Users, p.MaxUsers), max(in.Channels, p.MaxChannels)})
			w.Day = d.Day()
			l := w.lines(d, after(d, in.Cycle, d.Day()))
			return M{"quote": quote{Lines: l, Sub: sumOf(l), Total: sumOf(l), From: &d, Each: sumOf(l), Cycle: in.Cycle}}, nil
		}
		t, e := s.DB.Sys.Exec(ctx, "UPDATE companies SET modules=CASE WHEN plan_id IS DISTINCT FROM $2 THEN $8 ELSE modules END,plan_id=$2,cycle=$3,max_users=$4,max_channels=$5,next_invoice=$6,bill_day=$7,status='active',lock_why='',locked_at=NULL,trial_ends_at=NULL,ends_on=NULL,change_next=NULL WHERE id=$1",
			n, p.ID, in.Cycle, max(in.Users, p.MaxUsers), max(in.Channels, p.MaxChannels), d, d.Day(), p.Modules)
		if e != nil {
			return nil, e
		}
		if t.RowsAffected() == 0 {
			return nil, notFound()
		}
		s.forget(n)
		s.audit(r, id, "charges from", "plan", p.ID, M{"company": n, "start": in.Start, "cycle": in.Cycle})
		return M{"quote": quote{From: &d, Cycle: in.Cycle}}, nil
	}
	q, err := s.choosePlan(ctx, n, in, id.Name, true)
	if err != nil {
		return nil, err
	}
	if !in.Preview {
		s.audit(r, id, "changed", "plan", in.Plan, M{"company": n, "cycle": in.Cycle, "total": q.Total})
	}
	return M{"quote": q}, nil
}

// ── what the platform earns ──

// monthly is what one company pays in a month, in US dollars, before tax.
const monthly = `(CASE WHEN c.reseller_id IS NOT NULL OR c.plan_id IS NULL OR c.next_invoice IS NULL OR c.status<>'active' THEN 0 ELSE (coalesce(c.own_price,CASE WHEN c.cycle='year' THEN coalesce(nullif(p.price_year,0),p.price_month*12) ELSE p.price_month END)/CASE WHEN c.cycle='year' THEN 12 ELSE 1 END
	+greatest(0,c.max_users-p.max_users)*p.user_price+greatest(0,c.max_channels-p.max_channels)*p.channel_price)*(1-CASE WHEN c.discount_until IS NULL OR c.discount_until>=platform_day() THEN c.discount ELSE 0 END/100)/coalesce(cu.per_base,1) END)`

const subFrom = " FROM companies c LEFT JOIN plans p ON p.id=c.plan_id LEFT JOIN currencies cu ON cu.code=p.currency "

func (s *Server) subscriptions(r *http.Request, _ *Ident) (any, error) {
	rows, err := db.List(r.Context(), s.DB.Sys, `SELECT c.id,c.name,c.status,(SELECT name FROM companies y WHERE y.id=c.reseller_id) AS reseller,c.lock_why,p.name AS plan,p.currency,c.cycle,c.next_invoice,c.ends_on,c.trial_ends_at,c.change_next IS NOT NULL AS changes,c.max_users,(SELECT count(*) FROM users u WHERE u.company_id=c.id AND u.status='active' AND u.client_id IS NULL) AS users,round(`+monthly+`,2)::float8 AS month_usd,
		(SELECT json_agg(json_build_object('sum',x.sum,'currency',x.currency,'late',x.late)) FROM (SELECT currency,sum(total)::float8 AS sum,bool_or(due_on<platform_day()) AS late FROM invoices i WHERE i.company_id=c.id AND i.status='open' AND i.reseller_id IS NULL GROUP BY currency) x) AS owes`+subFrom+"ORDER BY c.name")
	return M{"rows": rows}, err
}

func (s *Server) revenue(r *http.Request, _ *Ident) (any, error) {
	ctx, out := r.Context(), M{}
	var err error
	one := func(k, sql string) {
		if err == nil {
			out[k], err = db1(ctx, s, sql)
		}
	}
	list := func(k, sql string) {
		if err == nil {
			out[k], err = db.List(ctx, s.DB.Sys, sql)
		}
	}
	one("now", `SELECT coalesce(sum(`+monthly+`),0)::float8 AS mrr,count(*) FILTER (WHERE `+monthly+`>0) AS paying,count(*) FILTER (WHERE c.status='trial') AS trial,count(*) FILTER (WHERE c.lock_why='unpaid') AS closed,count(*) FILTER (WHERE c.ends_on IS NOT NULL AND c.status<>'suspended') AS leaving,
		(SELECT coalesce(sum(total/per_base),0)::float8 FROM invoices WHERE reseller_id IS NULL AND status='open') AS open,(SELECT coalesce(sum(total/per_base),0)::float8 FROM invoices WHERE reseller_id IS NULL AND status='open' AND due_on<platform_day()) AS late,(SELECT count(*) FROM invoices WHERE reseller_id IS NULL AND status='open' AND due_on<platform_day()) AS late_count,
		(SELECT coalesce(sum(subtotal/per_base),0)::float8 FROM invoices WHERE reseller_id IS NULL AND status='paid' AND paid_at>=date_trunc('month',now())) AS paid_month`+subFrom)
	list("months", `SELECT to_char(m,'YYYY-MM') AS t,(SELECT coalesce(sum(subtotal/per_base),0)::float8 FROM invoices i WHERE i.reseller_id IS NULL AND i.status IN ('open','paid') AND i.kind<>'topup' AND i.issued_on>=m AND i.issued_on<m+interval '1 month') AS billed,
		(SELECT coalesce(sum(subtotal/per_base),0)::float8 FROM invoices i WHERE i.reseller_id IS NULL AND i.status='paid' AND i.kind<>'topup' AND i.paid_at>=m AND i.paid_at<m+interval '1 month') AS paid,(SELECT coalesce(sum(subtotal/per_base),0)::float8 FROM invoices i WHERE i.reseller_id IS NULL AND i.status='paid' AND i.kind='topup' AND i.paid_at>=m AND i.paid_at<m+interval '1 month') AS topup,
		(SELECT count(*) FROM companies c WHERE c.created_at>=m AND c.created_at<m+interval '1 month') AS new,(SELECT count(*) FROM companies c WHERE c.lock_why IN ('left','unpaid') AND c.locked_at>=m AND c.locked_at<m+interval '1 month') AS lost
		FROM generate_series(date_trunc('month',now())-interval '11 months',date_trunc('month',now()),interval '1 month') m`)
	list("plans", "SELECT p.name,count(*) FILTER (WHERE c.status='active') AS companies,coalesce(sum("+monthly+"),0)::float8 AS month FROM plans p LEFT JOIN companies c ON c.plan_id=p.id LEFT JOIN currencies cu ON cu.code=p.currency GROUP BY p.id,p.name ORDER BY month DESC,p.name")
	list("ages", `SELECT a.name,count(i.id) AS invoices,coalesce(sum(i.total/i.per_base),0)::float8 AS sum FROM (VALUES (1,'Not due yet',-100000,0),(2,'1 to 30 days late',1,30),(3,'31 to 60 days late',31,60),(4,'More than 60 days late',61,100000)) a(n,name,lo,hi)
		LEFT JOIN invoices i ON i.status='open' AND i.reseller_id IS NULL AND platform_day()-i.due_on BETWEEN a.lo AND a.hi GROUP BY a.n,a.name ORDER BY a.n`)
	one("signups", `SELECT count(*) AS all,count(*) FILTER (WHERE confirmed_at IS NOT NULL) AS confirmed,count(*) FILTER (WHERE status='open') AS open,count(*) FILTER (WHERE EXISTS (SELECT 1 FROM invoices i WHERE i.company_id=made_id AND i.status='paid')) AS paid FROM signups WHERE created_at>now()-interval '90 days'`)
	list("owing", "SELECT i.company_id AS id,i.bill_name AS name,sum(i.total)::float8 AS sum,i.currency,max(platform_day()-i.due_on) AS days FROM invoices i WHERE i.reseller_id IS NULL AND i.status='open' AND i.due_on<platform_day() GROUP BY 1,2,4 ORDER BY max(i.total/i.per_base) DESC LIMIT 20")
	list("reasons", "SELECT id,name,leave_why AS why,coalesce(ends_on,locked_at::date) AS on FROM companies WHERE leave_why<>'' OR lock_why='left' ORDER BY coalesce(ends_on,locked_at::date) DESC LIMIT 20")
	return out, err
}

// accountNote is what the administrators see above every page: the most pressing thing about the account, or nothing.
func (s *Server) accountNote(ctx context.Context, company int64) (any, error) {
	l, err := db.One(ctx, s.DB.Sys, `SELECT * FROM (
		SELECT 1 AS n,'late' AS kind,i.number AS what,i.due_on AS "on",CASE WHEN c.never_lock OR `+lockAfter+`=0 OR i.kind NOT IN ('plan','change','numbers','reseller') THEN NULL ELSE i.due_on+`+lockAfter+`+1 END AS closes FROM invoices i JOIN companies c ON c.id=i.company_id,platform_setup p
			WHERE i.company_id=$1 AND i.status='open' AND i.kind<>'topup' AND i.due_on<(now() AT TIME ZONE p.timezone)::date AND NOT EXISTS (SELECT 1 FROM payments y WHERE y.invoice_id=i.id AND y.status='check')
		UNION ALL SELECT 2,'ends','',ends_on,ends_on FROM companies WHERE id=$1 AND ends_on IS NOT NULL
		UNION ALL SELECT 3,'trial','',trial_ends_at::date,NULL FROM companies WHERE id=$1 AND status='trial' AND trial_ends_at<now()+interval '7 days') x ORDER BY n,"on" LIMIT 1`, company)
	if db.NotFound(err) {
		return nil, nil
	}
	return l, err
}
