package api

import (
	"context"
	"crypto/subtle"
	"embed"
	"errors"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"html/template"
	"io"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/jackc/pgx/v5"
)

// Payments from a link. The link leads to our page, which shows the amount and every way to pay. The service itself is asked if the money
// came. What a browser or a webhook says is only a reason to ask again.

type payment struct {
	ID, Company                                 int64
	Code                                        string
	Order, Conv, Contact, Method                *int64
	About, Name, Phone, Email, Currency, Status string
	Amount                                      float64
	Methods                                     []int64
	Reference                                   string
	Expires                                     *time.Time
	Created                                     time.Time
	Robo                                        *int64 // an order that is confirmed by phone
	Invoice                                     *int64 // an invoice of the platform; such a payment has no company
	Event                                       *int64 // the registration for an event
	Quote                                       *int64
	Bill                                        *int64 // an invoice of the company to its customer
}

const payCols = "SELECT p.id,coalesce(p.company_id,0),p.code,p.order_id,p.conversation_id,p.contact_id,p.method_id,p.about,p.name,p.phone,p.email,p.currency,p.status,p.amount::float8,p.method_ids::bigint[],p.reference,p.expires_at,p.created_at,p.robo_id,p.invoice_id,p.event_person_id,p.quote_id,p.bill_id FROM payments p WHERE "

func (s *Server) paymentBy(ctx context.Context, where string, args ...any) (*payment, error) {
	rows, err := s.DB.Sys.Query(ctx, payCols+where, args...)
	if err != nil {
		return nil, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[payment])
	return &p, err
}

func (s *Server) payURL(p *payment) string { return s.site(p.Company) + "/pay/" + p.Code }

func (p *payment) sum() string { return cash(p.Amount, p.Currency) }
func (p *payment) no() string  { return "P" + itoa(p.ID) }

// ways are the methods a customer can use for this payment.
func (s *Server) ways(ctx context.Context, company int64, only []int64, cur string) ([]payMethod, error) {
	return s.payMethods(ctx, "m.company_id IS NOT DISTINCT FROM nullif($1::bigint,0) AND m.enabled AND (cardinality($2::bigint[])=0 OR m.id=ANY($2)) AND (cardinality(m.currencies)=0 OR $3=ANY(m.currencies))", company, only, cur)
}

type payAsk struct {
	Conv     int64   `json:"conversation_id"`
	Contact  int64   `json:"contact_id"`
	Order    int64   `json:"order_id"`
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
	About    string  `json:"about"`
	Name     string  `json:"name"`
	Phone    string  `json:"phone"`
	Email    string  `json:"email"`
	Methods  []int64 `json:"method_ids"`
	Minutes  int     `json:"minutes"` // 0: no end
	Remind   int     `json:"-"`
	Send     bool    `json:"send"` // write it into the chat
	Text     string  `json:"text"`
	Robo     int64   `json:"-"`
	Invoice  int64   `json:"-"`
	Event    int64   `json:"-"` // a place at an event
	Quote    int64   `json:"-"`
	Bill     int64   `json:"-"`
}

var curCode = regexp.MustCompile(`^[A-Z]{3}$`)

func (s *Server) newPayment(ctx context.Context, company, user int64, in payAsk) (*payment, error) {
	in.Currency = strings.ToUpper(strings.TrimSpace(in.Currency))
	in.Amount = math.Round(in.Amount*100) / 100
	switch {
	case !(in.Amount > 0) || in.Amount > 1e11:
		return nil, badField("amount", "Enter an amount above 0.")
	case unitDigits[in.Currency] == 0 && units(in.Currency) == 1 && in.Amount != math.Trunc(in.Amount):
		return nil, badField("amount", in.Currency+" has no smaller unit. Enter a whole amount.")
	case !curCode.MatchString(in.Currency):
		return nil, badField("currency", "Use the three letters, for example PKR.")
	case in.Minutes < 0 || in.Minutes > 60*24*90:
		return nil, badField("minutes", "At most 90 days.")
	case in.Email != "" && !strings.Contains(in.Email, "@"):
		return nil, badField("email", "Enter a full email address.")
	}
	if in.Methods == nil {
		in.Methods = []int64{}
	}
	l, err := s.ways(ctx, company, in.Methods, in.Currency)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 && company == 0 {
		return nil, &Err{409, "no_way", "There is no way to pay in " + in.Currency + " yet. Please ask your provider.", ""}
	} else if len(l) == 0 {
		return nil, &Err{409, "no_way", "There is no way to pay in " + in.Currency + ". Add one under Payments, Ways to pay.", ""}
	}
	code := shortCode() + shortCode()
	var id int64
	err = s.DB.Sys.QueryRow(ctx, `INSERT INTO payments(company_id,code,order_id,conversation_id,contact_id,user_id,about,name,phone,email,amount,currency,method_ids,expires_at,remind_at,robo_id,invoice_id,event_person_id,quote_id,bill_id)
		VALUES(nullif($1::bigint,0),$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,CASE WHEN $14>0 THEN now()+make_interval(mins=>$14) END,CASE WHEN $15>0 THEN now()+make_interval(mins=>$15) END,$16,$17,$18,$19,$20) RETURNING id`,
		company, code, null(in.Order), null(in.Conv), null(in.Contact), null(user), cutRunes(strings.TrimSpace(in.About), 200), cutRunes(in.Name, 120), cutRunes(in.Phone, 40), cutRunes(strings.TrimSpace(in.Email), 200), in.Amount, in.Currency, in.Methods, in.Minutes, in.Remind, null(in.Robo), null(in.Invoice), null(in.Event), null(in.Quote), null(in.Bill)).Scan(&id)
	if err != nil {
		return nil, err
	}
	s.changed("payments", company)
	return s.paymentBy(ctx, "p.id=$1", id)
}

// sendPay writes the payment into the chat.
func (s *Server) sendPay(ctx context.Context, p *payment, text string, user any) error {
	if p.Conv == nil {
		return conflict("This payment belongs to no chat. Copy the link instead.")
	}
	c, err := s.convByID(ctx, *p.Conv)
	if err != nil {
		return err
	}
	a, err := s.account(ctx, "a.id=$1 AND a.enabled", c.account)
	if err != nil {
		return conflict("This channel is switched off.")
	}
	if _, err = c.window(a.Channel, user != nil); err != nil {
		return err
	}
	l, _ := s.ways(ctx, p.Company, p.Methods, p.Currency)
	if len(l) == 1 && l[0].Kind == "transfer" { // the number can be read without opening a page
		text = strings.TrimSpace(text + "\n\n" + l[0].Details + "\n\nSend a picture of the receipt here when it is done.")
	}
	return s.post(ctx, a, c, content{Text: cutRunes(text, 1000), Link: [2]string{cutRunes("Pay "+p.sum(), 20), s.payURL(p)}}, "", user)
}

// due is what the customer still has to pay for an order now, and what it is called.
func (svc *service) due(o *madeOrder) float64 {
	v := o.Amount
	if svc.PayFixed > 0 {
		v = svc.PayFixed
	} else if svc.PayPart < 100 {
		v = math.Round(o.Amount*float64(svc.PayPart)) / 100
		if units(o.Currency) == 1 {
			v = math.Ceil(v)
		}
	}
	return math.Max(0, math.Round((v-o.Paid)*100)/100)
}

// pays says if this order is paid from a link.
func (svc *service) pays(data map[string]string) bool {
	return svc.Pay == "always" || svc.Pay == "choice" && slices.ContainsFunc(svc.PayAnswers, func(x string) bool {
		return strings.EqualFold(strings.TrimSpace(x), strings.TrimSpace(data["payment"]))
	})
}

func (s *Server) askFor(ctx context.Context, svc *service, o *madeOrder, user int64) (*payment, error) {
	in := payAsk{Order: o.ID, Amount: svc.due(o), Currency: o.Currency, Name: o.Name, Phone: o.Phone, Email: o.Data["email"], Methods: svc.PayMethods, Minutes: svc.PayMinutes, Remind: svc.PayRemind, About: svc.Name + " " + o.Number()}
	if in.Currency == "" {
		s.DB.Sys.QueryRow(ctx, "SELECT billing_currency FROM companies WHERE id=$1", o.Company).Scan(&in.Currency)
	}
	if o.Conv != nil {
		in.Conv = *o.Conv
	}
	if o.Contact != nil {
		in.Contact = *o.Contact
	}
	return s.newPayment(ctx, o.Company, user, in)
}

// payFill puts the values of the payment into a text of the company.
func (p *payment) payFill(o *madeOrder, svc *service, t string, link string) string {
	m := map[string]string{"pay_amount": p.sum(), "pay_link": link, "paid": p.sum()}
	if o != nil {
		rest := math.Max(0, o.Amount-o.Paid)
		if p.Status != "paid" {
			rest = math.Max(0, rest-p.Amount)
		}
		m["rest"] = cash(rest, o.Currency)
		return o.fill(payHole.ReplaceAllStringFunc(t, func(h string) string {
			if v, ok := m[strings.Trim(h, "{} ")]; ok {
				return v
			}
			return h
		}))
	}
	m["name"] = first(strings.SplitN(strings.TrimSpace(p.Name), " ", 2)[0], "there")
	return strings.TrimSpace(flow.Fill(t, m))
}

// payFor asks for the money of a new order. A false answer means that the order goes on without it.
func (s *Server) payFor(ctx context.Context, a *metaAccount, c *conv, svc *service, o *madeOrder, user int64) bool {
	if svc.due(o) <= 0 {
		return false
	}
	p, err := s.askFor(ctx, svc, o, user)
	if err != nil {
		slog.Warn("payment link", "order", o.ID, "err", err)
		s.Hub.ToPerm(o.Company, "inbox.reply", "notice", M{"text": "No payment link was made for " + o.Number() + ": " + err.Error(), "conversation_id": o.Conv, "kind": "error"})
		return false
	}
	t := first(svc.PayText, map[bool]string{true: "Please pay {{pay_amount}} for {{number}} here. We start as soon as the money is there.", false: "You can pay {{pay_amount}} for {{number}} here."}[svc.PayFirst])
	if err = s.sendPay(ctx, p, p.payFill(o, svc, t, s.payURL(p)), null(user)); err != nil {
		slog.Warn("payment link", "order", o.ID, "err", err)
	}
	return true
}

// ── looking for the money ──

// tryLink makes a link at the service, or gives the last one again while it is new.
func (s *Server) tryLink(ctx context.Context, m *payMethod, p *payment) (string, error) {
	var old string
	if s.DB.Sys.QueryRow(ctx, "SELECT url FROM payment_tries WHERE payment_id=$1 AND method_id=$2 AND state='open' AND created_at>now()-interval '15 minutes' AND until>now()+interval '10 minutes' ORDER BY id DESC LIMIT 1", p.ID, m.ID).Scan(&old) == nil {
		return old, nil
	}
	id, link, err := s.makeLink(ctx, m, p)
	if err != nil {
		return "", err
	}
	_, err = s.DB.Sys.Exec(ctx, "INSERT INTO payment_tries(company_id,payment_id,method_id,external_id,url,until) VALUES(nullif($1::bigint,0),$2,$3,$4,$5,now()+make_interval(hours=>$6)) ON CONFLICT (method_id,external_id) DO UPDATE SET url=excluded.url,until=excluded.until,state='open' WHERE payment_tries.payment_id=excluded.payment_id", p.Company, p.ID, m.ID, id, link, m.recipe().Hours+1)
	return link, err
}

// lookAt asks the services about open links. Only one process asks about a link at a time.
func (s *Server) lookAt(ctx context.Context, where string, args ...any) {
	rows, err := s.DB.Sys.Query(ctx, `UPDATE payment_tries t SET looks=looks+1,look_at=now()+least(make_interval(secs=>20*power(1.35,least(looks,25))),interval '30 minutes') WHERE id = ANY(ARRAY(SELECT id FROM payment_tries WHERE state='open' AND `+where+` ORDER BY look_at LIMIT 40 FOR UPDATE SKIP LOCKED)) RETURNING t.id,t.payment_id,t.method_id,t.external_id,t.until<now()`, args...)
	if err != nil {
		slog.Error("payments", "err", err)
		return
	}
	type try struct {
		ID, Payment, Method int64
		Ext                 string
		Over                bool
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[try])
	if err != nil {
		slog.Error("payments", "err", err)
	}
	for _, t := range l {
		m, err := s.payMethods(ctx, "m.id=$1", t.Method)
		if err != nil || len(m) == 0 {
			continue
		}
		p, err := s.paymentBy(ctx, "p.id=$1", t.Payment)
		if err != nil {
			continue
		}
		state, amount, err := s.linkState(ctx, &m[0], t.Ext, p.Code, p.Currency)
		if err != nil {
			slog.Warn("payment service", "payment", p.ID, "err", err)
			s.payNote(ctx, &m[0], err)
			if t.Over {
				s.DB.Sys.Exec(ctx, "UPDATE payment_tries SET state='closed' WHERE id=$1 AND state='open'", t.ID)
			}
			continue
		}
		if state == "" && t.Over {
			state = "closed"
		}
		if state == "" {
			continue
		}
		if r, e := s.DB.Sys.Exec(ctx, "UPDATE payment_tries SET state=$2 WHERE id=$1 AND state='open'", t.ID, state); e != nil || r.RowsAffected() == 0 || state != "paid" {
			continue
		}
		if amount != nil && *amount < p.Amount-0.005 {
			s.DB.Sys.Exec(ctx, "UPDATE payments SET status='check',method_id=$2,problem=$3 WHERE id=$1 AND status<>'paid'", p.ID, t.Method, "Only "+cash(*amount, p.Currency)+" arrived.")
			s.payNotice(ctx, p, "paid only "+cash(*amount, p.Currency)+" of "+p.sum()+".")
			continue
		}
		s.paid(ctx, p.ID, t.Method, m[0].Name, t.Ext, 0)
	}
}

func (s *Server) payNotice(ctx context.Context, p *payment, what string) {
	if p.Invoice != nil {
		s.platformPayment(ctx, p, what)
		return
	}
	s.changed("payments", p.Company)
	s.Hub.ToPerm(p.Company, "payments.view", "notice", M{"text": first(p.Name, p.Phone, "A customer") + " " + what, "conversation_id": p.Conv, "payment_id": p.ID})
}

func (s *Server) payEvent(p *payment, ev string) {
	if p.Company == 0 || p.Invoice != nil { // the invoices of a provider are not the business of its shop
		return
	}
	s.Emit(p.Company, ev, M{"payment_id": p.ID, "status": p.Status, "amount": p.Amount, "currency": p.Currency, "about": p.About, "order_id": p.Order, "conversation_id": p.Conv, "contact_id": p.Contact, "name": p.Name, "phone": p.Phone, "reference": p.Reference})
}

// paid books the money once, lets a waiting order go on, and tells the customer.
func (s *Server) paid(ctx context.Context, id, method int64, by, ref string, user int64) error {
	var was string
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT status FROM payments WHERE id=$1 FOR UPDATE", id).Scan(&was); err != nil {
			return err
		}
		if was == "paid" || was == "returned" {
			return nil
		}
		if _, err := tx.Exec(ctx, "UPDATE payments SET status='paid',paid_at=now(),method_id=coalesce($2,method_id),paid_by=$3,reference=CASE WHEN $4<>'' THEN $4 ELSE reference END,problem='',remind_at=NULL WHERE id=$1", id, null(method), by, cutRunes(ref, 200)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE chat_orders o SET paid=o.paid+p.amount,paid_tell_at=now() FROM payments p WHERE p.id=$1 AND o.id=p.order_id", id)
		return err
	})
	if err != nil {
		slog.Error("payment", "payment", id, "err", err)
		return err
	}
	p, err := s.paymentBy(ctx, "p.id=$1", id)
	if err != nil {
		return err
	}
	if was == "paid" || was == "returned" {
		s.DB.Sys.Exec(ctx, "UPDATE payments SET problem=$2 WHERE id=$1", id, "Paid twice. The second time with "+by+", "+ref+". Give that money back.")
		s.payNotice(ctx, p, "paid "+p.no()+" twice. Give the second payment back.")
		return nil
	}
	s.payEvent(p, "payment.paid")
	if p.Bill == nil { // an invoice tells the one who looks after it
		s.payNotice(ctx, p, "paid "+p.sum()+map[bool]string{true: " for " + p.About}[p.About != ""]+".")
	}
	if p.Invoice != nil {
		return s.invoicePaid(ctx, *p.Invoice, by, first(ref, p.Reference), nil)
	}
	if p.Robo != nil {
		s.orderPaid(ctx, *p.Robo, p)
		return nil
	}
	if p.Event != nil {
		s.evPaid(ctx, *p.Event, p)
		return nil
	}
	if p.Bill != nil {
		s.billPaid(ctx, *p.Bill, p, user, by)
		return nil
	}
	if p.Quote != nil {
		s.quotePaid(ctx, *p.Quote, p)
		return nil
	}
	var o *madeOrder
	var svc *service
	if p.Order != nil {
		if o, err = s.chatOrderByID(ctx, *p.Order); err != nil {
			return nil
		}
		s.changed("chat_orders", p.Company)
		if o.Service != nil {
			svc, _ = s.service(ctx, p.Company, *o.Service)
		}
		if o.Status == "cancelled" {
			s.DB.Sys.Exec(ctx, "UPDATE payments SET problem='The order was cancelled before the money came. Give it back, or make a new order.' WHERE id=$1", id)
			s.payNotice(ctx, p, "paid for "+o.Number()+", which was cancelled before.")
			return nil
		}
	}
	waited := false
	if o != nil && svc != nil && svc.PayFirst && svc.pays(o.Data) {
		waited = true
		if t, e := s.DB.Sys.Exec(ctx, "UPDATE chat_orders SET push='waiting',push_at=now() WHERE id=$1 AND push='held'", o.ID); e == nil && t.RowsAffected() > 0 {
			s.pushOne(ctx, o.ID, 12*time.Second)
			if x, e := s.chatOrderByID(ctx, o.ID); e == nil {
				o = x
			}
		}
	}
	s.wakePush()
	if p.Conv == nil {
		return nil
	}
	t := "Thank you, we have your payment of {{paid}}."
	if svc != nil {
		if t = first(svc.PaidText, t); waited {
			t += "\n" + svc.doneText()
		}
	}
	if e := s.chatSay(ctx, *p.Conv, p.payFill(o, svc, t, "")); e != nil {
		slog.Info("payment thanks", "payment", id, "err", e)
	}
	return nil
}

// chatSay writes a message into a chat while Meta allows it.
func (s *Server) chatSay(ctx context.Context, conv int64, t string) error {
	c, err := s.convByID(ctx, conv)
	if err != nil {
		return err
	}
	a, err := s.account(ctx, "a.id=$1 AND a.enabled", c.account)
	if err != nil {
		return err
	}
	if _, err = c.window(a.Channel, false); err != nil {
		return err
	}
	return s.post(ctx, a, c, content{Text: t}, "", nil)
}

// payTick looks for money, reminds, ends what was not paid, and tells shops about money that came later.
func (s *Server) payTick(ctx context.Context) {
	s.lookAt(ctx, "look_at<=now()")
	ids := func(sql string) []int64 {
		rows, err := s.DB.Sys.Query(ctx, sql)
		if err != nil {
			slog.Error("payments", "err", err)
			return nil
		}
		l, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
		return l
	}
	for _, id := range ids("UPDATE payments SET remind_at=NULL WHERE status='open' AND remind_at<=now() RETURNING id") {
		if p, err := s.paymentBy(ctx, "p.id=$1", id); err == nil && p.Conv != nil {
			if err = s.sendPay(ctx, p, "Your payment of "+p.sum()+map[bool]string{true: " for " + p.About}[p.About != ""]+" is still open.", nil); err != nil {
				slog.Info("payment reminder", "payment", id, "err", err)
			}
		}
	}
	for _, id := range ids("SELECT id FROM payments WHERE status='open' AND expires_at<=now() ORDER BY expires_at LIMIT 50") {
		s.lookAt(ctx, "payment_id=$1", id) // the money may have come a second ago
		var order *int64
		if s.DB.Sys.QueryRow(ctx, "UPDATE payments SET status='expired' WHERE id=$1 AND status='open' RETURNING order_id", id).Scan(&order) != nil {
			continue
		}
		p, err := s.paymentBy(ctx, "p.id=$1", id)
		if err != nil {
			continue
		}
		s.changed("payments", p.Company)
		s.payEvent(p, "payment.expired")
		if order == nil {
			continue
		}
		o, err := s.chatOrderByID(ctx, *order)
		if err != nil || o.Service == nil || o.Status == "cancelled" || o.Paid > 0 {
			continue
		}
		svc, err := s.service(ctx, o.Company, *o.Service)
		if err != nil || !svc.PayFirst || !svc.pays(o.Data) {
			continue
		}
		if err = s.cancelOrder(ctx, o, "payment"); err != nil {
			slog.Warn("order without payment", "order", o.ID, "err", err)
			continue
		}
		if o.Conv != nil && !slices.ContainsFunc(svc.Updates, func(u serviceUpdate) bool { return u.Status == "cancelled" }) {
			s.chatSay(ctx, *o.Conv, o.fill("{{number}} was not paid in time, so it is cancelled. Write to us if you still want it."))
		}
	}
	for _, id := range ids("UPDATE chat_orders SET paid_tell_at=now()+interval '10 minutes' WHERE paid_tell_at<=now() AND paid<>paid_told AND push='done' AND status<>'cancelled' AND created_at>now()-interval '60 days' RETURNING id") {
		s.tellPaid(ctx, id)
	}
}

// tellPaid marks the order as paid in its shop.
func (s *Server) tellPaid(ctx context.Context, id int64) {
	o, err := s.chatOrderByID(ctx, id)
	if err != nil {
		return
	}
	if o.Shop != nil && o.Ext != "" && o.Paid >= o.Amount-0.005 {
		x, e := s.shop(ctx, *o.Shop)
		if e != nil {
			return
		}
		if l := s.link(x); l != nil && x.On {
			c, stop := context.WithTimeout(ctx, 15*time.Second)
			err = l.paid(c, o.Ext, o.Paid, o.Currency)
			stop()
		}
	}
	var f *shopErr
	if err != nil && !(errors.As(err, &f) && f.final) {
		slog.Warn("payment for the shop", "order", id, "err", err)
		return
	}
	if err != nil {
		s.Hub.ToPerm(o.Company, "inbox.reply", "notice", M{"text": o.Number() + " is paid, but the shop could not be told: " + err.Error(), "conversation_id": o.Conv, "kind": "error"})
	}
	s.DB.Sys.Exec(ctx, "UPDATE chat_orders SET paid_told=$2,paid_tell_at=NULL WHERE id=$1", id, o.Paid)
}

// receipt takes a picture in a chat with an open transfer as the proof of it.
func (s *Server) receipt(ctx context.Context, a *metaAccount, conv, msg int64) bool {
	var id int64
	if s.DB.Sys.QueryRow(ctx, `UPDATE payments p SET status='check',proof_id=$2,method_id=(SELECT m.id FROM pay_methods m WHERE m.company_id=p.company_id AND m.enabled AND m.kind='transfer' AND (cardinality(p.method_ids)=0 OR m.id=ANY(p.method_ids)) AND (cardinality(m.currencies)=0 OR p.currency=ANY(m.currencies)) ORDER BY m.position,m.id LIMIT 1)
		WHERE p.id=(SELECT id FROM payments x WHERE x.conversation_id=$1 AND x.company_id=$3 AND x.status IN ('open','check') AND EXISTS(SELECT 1 FROM pay_methods m WHERE m.company_id=x.company_id AND m.enabled AND m.kind='transfer' AND (cardinality(x.method_ids)=0 OR m.id=ANY(x.method_ids)) AND (cardinality(m.currencies)=0 OR x.currency=ANY(m.currencies))) ORDER BY id DESC LIMIT 1) RETURNING id`, conv, msg, a.Company).Scan(&id) != nil {
		return false
	}
	if p, err := s.paymentBy(ctx, "p.id=$1", id); err == nil {
		s.payEvent(p, "payment.check")
		s.payNotice(ctx, p, "sent a picture for the payment of "+p.sum()+". Check your account and confirm it under Payments.")
	}
	return true
}

// ── the page of the customer ──

//go:embed pay.html
var payFiles embed.FS
var payPage = template.Must(template.ParseFS(payFiles, "pay.html"))

func (s *Server) payShow(w http.ResponseWriter, r *http.Request, p *payment, note, bad string) error {
	ctx := r.Context()
	d := M{"P": p, "Sum": p.sum(), "No": p.no(), "Note": note, "Bad": bad, "Wait": false}
	var company, zone string
	if p.Invoice != nil {
		in, err := s.invoiceBy(ctx, "i.id=$1", *p.Invoice)
		if err != nil {
			return notFound()
		}
		company, zone = in.Seller.Name, "UTC"
		d["Invoice"], d["Items"], d["Total"] = in, in.rows(), cash(in.Total, in.Currency)
		d["No"] = in.Number
	} else if err := s.DB.Sys.QueryRow(ctx, "SELECT name,timezone FROM companies WHERE id=$1 AND status<>'suspended'", p.Company).Scan(&company, &zone); err != nil {
		return notFound()
	}
	look := s.brand(ctx, p.Company)
	if company = first(look.Customer, company); p.Invoice == nil {
		d["Look"] = look.page()
	} else {
		d["Look"] = s.brand(ctx, p.Company).page()
	}
	if p.Expires != nil && p.Status == "open" {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			loc = time.UTC
		}
		d["Until"] = p.Expires.In(loc).Format("2 January 2006, 15:04 MST")
	}
	d["Company"] = company
	if p.Event != nil {
		if x, err := s.evPerson(ctx, "p.id=$1", *p.Event); err == nil {
			d["Ticket"] = "/pass/" + x.Code
		}
	}
	if p.Quote != nil {
		var code string
		if s.DB.Sys.QueryRow(ctx, "SELECT code FROM quotes WHERE id=$1", *p.Quote).Scan(&code) == nil {
			d["Quote"] = "/quote/" + code
		}
	}
	if p.Bill != nil {
		var code string
		if s.DB.Sys.QueryRow(ctx, "SELECT code FROM bills WHERE id=$1", *p.Bill).Scan(&code) == nil {
			d["Bill"] = "/bill/" + code
		}
	}
	if p.Order != nil {
		if o, err := s.chatOrderByID(ctx, *p.Order); err == nil {
			l := []M{}
			for _, i := range o.Items {
				l = append(l, M{"Name": i.Name, "Qty": i.Qty, "Sum": cash(i.Price*float64(i.Qty), o.Currency)})
			}
			d["Items"], d["Total"], d["Part"] = l, cash(o.Amount, o.Currency), math.Abs(o.Amount-p.Amount) > 0.005 && o.Amount > 0
			if o.Delivery > 0 {
				d["Delivery"] = cash(o.Delivery, o.Currency)
			}
		}
	}
	l, err := s.ways(ctx, p.Company, p.Methods, p.Currency)
	if err != nil {
		return err
	}
	ways := []M{}
	for i := range l {
		m := &l[i]
		ways = append(ways, M{"ID": m.ID, "Name": m.Name, "Hint": m.Hint, "Transfer": m.Kind == "transfer", "Details": m.Details, "Email": m.recipe().NeedsEmail && p.Email == ""})
	}
	d["Ways"], d["One"] = ways, len(ways) == 1
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; frame-ancestors 'none'; base-uri 'none'")
	if strings.HasSuffix(r.URL.Path, "/back") && p.Status == "open" && bad == "" {
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if d["Wait"] = n < 20; n < 20 {
			h.Set("Refresh", fmt.Sprintf("4; url=/pay/%s/back?n=%d", p.Code, n+1))
		}
	}
	if bad != "" {
		w.WriteHeader(409)
	}
	return payPage.Execute(w, d)
}

func (s *Server) paymentRoutes() {
	h := s.handle
	open := func(f func(w http.ResponseWriter, r *http.Request, p *payment) error) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			p, err := s.paymentBy(r.Context(), "p.code=$1", r.PathValue("code"))
			if err != nil {
				http.Error(w, "This link does not exist.", 404)
				return nil
			}
			return f(w, r, p)
		}
	}
	s.public("GET /pay/{code}", open(func(w http.ResponseWriter, r *http.Request, p *payment) error {
		s.DB.Sys.Exec(r.Context(), "UPDATE payments SET opened_at=now() WHERE id=$1 AND opened_at IS NULL", p.ID)
		return s.payShow(w, r, p, "", "")
	}))
	s.public("GET /pay/{code}/back", open(func(w http.ResponseWriter, r *http.Request, p *payment) error {
		if p.Status != "paid" { // the page asks every few seconds, but not for ever
			s.lookAt(r.Context(), "payment_id=$1 AND NOT EXISTS (SELECT 1 FROM payment_tries y WHERE y.payment_id=$1 AND y.looks>60)", p.ID)
			if x, err := s.paymentBy(r.Context(), "p.id=$1", p.ID); err == nil {
				p = x
			}
		}
		return s.payShow(w, r, p, "", "")
	}))
	s.public("POST /pay/{code}/go", open(func(w http.ResponseWriter, r *http.Request, p *payment) error {
		ctx := r.Context()
		r.Body = http.MaxBytesReader(w, r.Body, 1<<14)
		if p.Status != "open" {
			http.Redirect(w, r, "/pay/"+p.Code, http.StatusSeeOther)
			return nil
		}
		l, err := s.ways(ctx, p.Company, p.Methods, p.Currency)
		if err != nil {
			return err
		}
		n := slices.IndexFunc(l, func(m payMethod) bool { return itoa(m.ID) == r.FormValue("way") && m.Kind != "transfer" })
		if n < 0 {
			return s.payShow(w, r, p, "", "Choose how you want to pay.")
		}
		if e := strings.TrimSpace(r.FormValue("email")); e != "" && p.Email == "" {
			if len(e) > 200 || !regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`).MatchString(e) {
				return s.payShow(w, r, p, "", "Enter a full email address.")
			}
			p.Email = e
			s.DB.Sys.Exec(ctx, "UPDATE payments SET email=$2 WHERE id=$1", p.ID, e)
		}
		if l[n].recipe().NeedsEmail && p.Email == "" {
			return s.payShow(w, r, p, "", "Enter your email address. The payment service needs it.")
		}
		link, err := s.tryLink(ctx, &l[n], p)
		if err != nil {
			slog.Warn("payment service", "payment", p.ID, "err", err)
			s.payNotice(ctx, p, "could not pay with "+l[n].Name+": "+err.Error())
			return s.payShow(w, r, p, "", "This way to pay does not work at the moment. Choose another one, or try again in a few minutes.")
		}
		http.Redirect(w, r, link, http.StatusSeeOther)
		return nil
	}))
	s.public("POST /pay/{code}/sent", open(func(w http.ResponseWriter, r *http.Request, p *payment) error {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<14)
		ref := cutRunes(strings.TrimSpace(r.FormValue("reference")), 120)
		if ref == "" {
			return s.payShow(w, r, p, "", "Enter the number of your transfer, so that we can find it.")
		}
		l, err := s.ways(r.Context(), p.Company, p.Methods, p.Currency)
		if err != nil {
			return err
		}
		n := slices.IndexFunc(l, func(m payMethod) bool { return itoa(m.ID) == r.FormValue("way") && m.Kind == "transfer" })
		if n >= 0 && (p.Status == "open" || p.Status == "check") {
			if _, err = s.DB.Sys.Exec(r.Context(), "UPDATE payments SET status='check',reference=$2,method_id=$3 WHERE id=$1 AND status IN ('open','check')", p.ID, ref, l[n].ID); err != nil {
				return err
			}
			if p.Status, p.Reference = "check", ref; true {
				s.payEvent(p, "payment.check")
				s.payNotice(r.Context(), p, "says that "+p.sum()+" is sent, number "+ref+". Check your account and confirm it under Payments.")
			}
		}
		http.Redirect(w, r, "/pay/"+p.Code, http.StatusSeeOther)
		return nil
	}))
	// The payment services call this address. It is only a hint: the state is always asked from the service.
	s.public("POST /pay-hook/{hook}", func(w http.ResponseWriter, r *http.Request) error {
		m, err := s.payMethods(r.Context(), "m.hook=$1", r.PathValue("hook"))
		if err != nil || len(m) == 0 || subtle.ConstantTimeCompare([]byte(m[0].Hook), []byte(r.PathValue("hook"))) != 1 {
			return notFound()
		}
		b, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<18))
		go func() {
			defer safe.Catch()

			ctx, stop := context.WithTimeout(context.Background(), time.Minute)
			defer stop()
			s.lookAt(ctx, "method_id=$1 AND strpos($2,external_id)>0 AND looks<200", m[0].ID, strings.ToValidUTF8(strings.ReplaceAll(string(b), "\x00", ""), ""))
		}()
		writeJSON(w, 200, M{"ok": true})
		return nil
	})

	h("GET /api/pay/usual", "payments.view", func(r *http.Request, id *Ident) (any, error) {
		var cur string
		err := s.DB.Sys.QueryRow(r.Context(), "SELECT coalesce((SELECT currency FROM payments WHERE company_id=$1 ORDER BY id DESC LIMIT 1),nullif(billing_currency,''),'') FROM companies WHERE id=$1", id.Company).Scan(&cur)
		return M{"currency": cur, "hooks": s.Cfg.PublicURL + "/pay-hook/"}, err
	})
	h("GET /api/pay/kinds", "payments.view", func(*http.Request, *Ident) (any, error) { return payKinds, nil })
	h("POST /api/pay/methods/{id}/check", "payments.edit", func(r *http.Request, id *Ident) (any, error) {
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
		return s.payMethodCheck(r, n, id.Company, in.Amount, in.Currency, in.Email)
	})
	h("POST /api/payments", "payments.view", func(r *http.Request, id *Ident) (any, error) {
		var in payAsk
		if err := body(r, &in); err != nil {
			return nil, err
		}
		p, err := s.payNew(r.Context(), id.Company, id.User, in)
		if err != nil {
			return nil, err
		}
		s.audit(r, id, "asked for a payment", "payments", p.ID, M{"amount": p.Amount, "currency": p.Currency})
		return M{"id": p.ID, "url": s.payURL(p), "status": p.Status}, nil
	})
	h("GET /api/payments/{id}", "payments.view", func(r *http.Request, id *Ident) (any, error) {
		p, err := s.ownPayment(r, id)
		if err != nil {
			return nil, err
		}
		tries, err := db.List(r.Context(), s.DB.Sys, "SELECT t.id,m.name,t.external_id,t.state,t.created_at FROM payment_tries t JOIN pay_methods m ON m.id=t.method_id WHERE t.payment_id=$1 ORDER BY t.id DESC", p.ID)
		return M{"id": p.ID, "url": s.payURL(p), "tries": tries}, err
	})
	h("POST /api/payments/{id}/{do}", "payments.view", func(r *http.Request, id *Ident) (any, error) {
		p, err := s.ownPayment(r, id)
		if err != nil {
			return nil, err
		}
		var in struct{ Reference, Text string }
		if err = body(r, &in); err != nil {
			return nil, err
		}
		do, ctx := r.PathValue("do"), r.Context()
		if slices.Contains([]string{"paid", "not-paid", "returned"}, do) && !id.Perms["payments.check"] {
			return nil, forbidden()
		}
		set := func(sql string, args ...any) error {
			t, err := s.DB.Sys.Exec(ctx, "UPDATE payments SET "+sql, append([]any{p.ID}, args...)...)
			if err == nil && t.RowsAffected() == 0 {
				err = conflict("This is not possible in the state it has now.")
			}
			s.changed("payments", p.Company)
			return err
		}
		switch do {
		case "send":
			if p.Status != "open" {
				return nil, conflict("This payment is not open any more.")
			}
			err = metaErr(s.sendPay(ctx, p, first(in.Text, "Your payment of "+p.sum()+map[bool]string{true: " for " + p.About}[p.About != ""]+"."), id.User))
		case "look":
			s.lookAt(ctx, "payment_id=$1", p.ID)
		case "paid":
			if p.Status == "paid" || p.Status == "returned" {
				return nil, conflict("This is paid already.")
			}
			var m int64
			if p.Method != nil {
				m = *p.Method
			}
			err = s.paid(ctx, p.ID, m, id.Name, in.Reference, id.User)
		case "not-paid":
			if err = set("status='open',proof_id=NULL,problem='',expires_at=CASE WHEN expires_at<now()+interval '1 day' THEN now()+interval '1 day' ELSE expires_at END WHERE id=$1 AND status='check'"); err == nil && p.Conv != nil {
				s.chatSay(ctx, *p.Conv, first(in.Text, "We could not find your payment of "+p.sum()+" yet. Please check it and send us the receipt again."))
			}
		case "cancel":
			err = set("status='cancelled' WHERE id=$1 AND status IN ('open','check')")
		case "returned":
			if err = set("status='returned',problem='',reference=CASE WHEN $2<>'' THEN $2 ELSE reference END WHERE id=$1 AND status='paid'", cutRunes(in.Reference, 200)); err == nil && p.Order != nil {
				s.DB.Sys.Exec(ctx, "UPDATE chat_orders SET paid=greatest(0,paid-$2) WHERE id=$1", *p.Order, p.Amount)
				s.changed("chat_orders", p.Company)
			}
			if err == nil && p.Event != nil {
				s.DB.Sys.Exec(ctx, "UPDATE mkt_event_people SET paid=greatest(0,paid-$2) WHERE id=$1", *p.Event, p.Amount)
				s.changed("mkt_event_people", p.Company)
			}
			if err == nil && p.Quote != nil {
				s.DB.Sys.Exec(ctx, "UPDATE quotes SET paid=greatest(0,paid-$2) WHERE id=$1", *p.Quote, p.Amount)
				s.billOfQuotePaid(ctx, *p.Quote, p, -p.Amount)
				s.changed("quotes", p.Company)
			}
			if err == nil && p.Bill != nil {
				s.billUnpaid(ctx, *p.Bill, p, id.User, id.Name)
			}
		default:
			return nil, notFound()
		}
		if err == nil {
			s.audit(r, id, "payment "+do, "payments", p.ID, M{"amount": p.Amount, "currency": p.Currency, "reference": in.Reference})
		}
		return nil, err
	})

	v1 := func(p *payment) M {
		return M{"id": p.ID, "url": s.payURL(p), "status": p.Status, "amount": p.Amount, "currency": p.Currency, "about": p.About, "order_id": p.Order, "conversation_id": p.Conv, "contact_id": p.Contact, "reference": p.Reference, "created_at": p.Created}
	}
	s.v1("POST /v1/payments", "payments", func(r *http.Request, k *apiKey) (any, error) {
		var in payAsk
		if err := body(r, &in); err != nil {
			return nil, err
		}
		p, err := s.payNew(r.Context(), k.Company, 0, in)
		if err != nil {
			return nil, err
		}
		return v1(p), nil
	})
	s.v1("GET /v1/payments/{id}", "payments", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		p, err := s.paymentBy(r.Context(), "p.id=$1 AND p.company_id=$2", n, k.Company)
		if err != nil {
			return nil, err
		}
		return v1(p), nil
	})
}

func (s *Server) ownPayment(r *http.Request, id *Ident) (*payment, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	if !id.moduleOn(payMod) {
		return nil, forbidden()
	}
	return s.paymentBy(r.Context(), "p.id=$1 AND p.company_id=$2", n, id.Company)
}

// payNew makes a payment that a person or another system asks for. What belongs together is checked and filled in here.
func (s *Server) payNew(ctx context.Context, company, user int64, in payAsk) (*payment, error) {
	if in.Order != 0 {
		o, err := s.chatOrderBy(ctx, "o.id=$1 AND o.company_id=$2", in.Order, company)
		if err != nil {
			return nil, err
		}
		if o.Status == "cancelled" {
			return nil, conflict("This order is cancelled.")
		}
		if in.Amount == 0 {
			in.Amount = math.Round((o.Amount-o.Paid)*100) / 100
		}
		in.Currency, in.Name, in.Phone, in.Email = first(in.Currency, o.Currency), first(in.Name, o.Name), first(in.Phone, o.Phone), first(in.Email, o.Data["email"])
		in.About = first(in.About, o.SvcName+" "+o.Number())
		if o.Conv != nil {
			in.Conv = *o.Conv
		}
		if o.Contact != nil {
			in.Contact = *o.Contact
		}
	}
	if in.Conv != 0 {
		var ours bool
		if s.DB.Sys.QueryRow(ctx, "SELECT company_id=$2 FROM conversations WHERE id=$1", in.Conv, company).Scan(&ours); !ours {
			return nil, notFound()
		}
		c, err := s.convByID(ctx, in.Conv)
		if err != nil {
			return nil, err
		}
		if in.Name = first(in.Name, c.name); c.contact != nil {
			in.Contact = *c.contact
		}
	}
	if in.Contact != 0 {
		var name, phone, email string
		if err := s.DB.Sys.QueryRow(ctx, "SELECT name,coalesce(phone,''),coalesce(email,'') FROM contacts WHERE id=$1 AND company_id=$2", in.Contact, company).Scan(&name, &phone, &email); err != nil {
			return nil, err
		}
		in.Name, in.Phone, in.Email = first(in.Name, name), first(in.Phone, phone), first(in.Email, email)
	}
	if in.Currency == "" {
		s.DB.Sys.QueryRow(ctx, "SELECT billing_currency FROM companies WHERE id=$1", company).Scan(&in.Currency)
	}
	p, err := s.newPayment(ctx, company, user, in)
	if err != nil || !in.Send {
		return p, err
	}
	return p, metaErr(s.sendPay(ctx, p, first(in.Text, "Your payment of "+p.sum()+map[bool]string{true: " for " + p.About}[p.About != ""]+"."), null(user)))
}
