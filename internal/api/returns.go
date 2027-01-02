package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime/multipart"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/ai"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/jackc/pgx/v5"
)

// Goods that customers send back. The customer asks on a page, in the chat or through a person, the rules of the company decide,
// and at the end there is money, another product or a credit.

var returnStates = []string{"asked", "approved", "sent", "arrived", "done", "declined", "cancelled"}
var returnSays = map[string]string{"asked": "we look at the request", "approved": "the goods can be sent back", "sent": "the goods are on the way to us", "arrived": "the goods are here and are checked", "done": "finished", "declined": "not possible", "cancelled": "cancelled"}
var returnWishes = []string{"refund", "exchange", "credit"}

type returnSetup struct {
	Code     string   `json:"code"`
	On       bool     `json:"enabled"`
	Days     int      `json:"days"`
	Wishes   []string `json:"wishes"`
	Extra    float64  `json:"credit_extra"` // percent on top, for a customer who takes a credit
	CreditOK int      `json:"credit_days"`
	Keep     float64  `json:"keep_off"` // percent back for a customer who keeps the goods
	Excluded []string `json:"excluded"`
	Address  string   `json:"address"`
	How      string   `json:"how"`
	PageText string   `json:"page_text"`
	Fee      float64  `json:"fee"`
	Restock  bool     `json:"restock"`
	SendDays int      `json:"send_days"`
	Owner    *int64   `json:"owner_id"`
}

const returnSetupCols = "enabled,days,wishes,credit_extra,credit_days,keep_off,excluded,address,how,page_text,fee,restock,send_days,owner_id"

func (u *returnSetup) all() []any {
	return []any{&u.On, &u.Days, &u.Wishes, &u.Extra, &u.CreditOK, &u.Keep, &u.Excluded, &u.Address, &u.How, &u.PageText, &u.Fee, &u.Restock, &u.SendDays, &u.Owner}
}

const returnSetupGet = "SELECT company_id,code,enabled,days,wishes,credit_extra::float8,credit_days,keep_off::float8,excluded,address,how,page_text,fee::float8,restock,send_days,owner_id FROM return_setup WHERE "

func (s *Server) returnSetupBy(ctx context.Context, where string, arg any) (company int64, u *returnSetup, err error) {
	u = &returnSetup{}
	err = s.DB.Sys.QueryRow(ctx, returnSetupGet+where, arg).Scan(append([]any{&company, &u.Code}, u.all()...)...)
	return
}

func (s *Server) returnSetup(ctx context.Context, company int64) (*returnSetup, error) {
	_, u, err := s.returnSetupBy(ctx, "company_id=$1", company)
	if db.NotFound(err) {
		if _, err = s.DB.Sys.Exec(ctx, "INSERT INTO return_setup(company_id) VALUES($1) ON CONFLICT DO NOTHING", company); err == nil {
			_, u, err = s.returnSetupBy(ctx, "company_id=$1", company)
		}
	}
	return u, err
}

type returnReason struct {
	ID       int64
	Name     string
	Photo    bool
	ShopPays bool
	Days     int
	Ask      string
}

func (s *Server) returnReasons(ctx context.Context, company int64) ([]returnReason, error) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT id,name,photo,shop_pays,days,ask FROM return_reasons WHERE company_id=$1 AND active ORDER BY position,id LIMIT 50", company)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[returnReason])
}

// soldOrder is an order as it was sold, from a chat or from a shop that asks us to confirm its orders.
type soldOrder struct {
	Company                                        int64
	Chat, Robo, Contact, Conv, Shop                *int64
	No, Name, Phone, Email, City, Currency, Status string
	Amount                                         float64
	Lines                                          []soldLine
	Created                                        time.Time
	Delivered                                      *time.Time
	State                                          string // of the delivery: on_way, returned, delivered or nothing known
}

type soldLine struct {
	orderLine
	Left int `json:"left"` // not sent back yet
}

// returnLine is one product of a return. line is its place in the order.
type returnLine struct {
	Line int `json:"line"`
	orderLine
}

// boughtBy finds an order by the number that the customer knows.
func (s *Server) boughtBy(ctx context.Context, company int64, no string) (*soldOrder, error) {
	no = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(no), "#"))
	if no == "" {
		return nil, notFound()
	}
	b := &soldOrder{Company: company}
	var items, data []byte
	var robo *int64
	err := s.DB.Sys.QueryRow(ctx, `SELECT o.id,o.contact_id,o.conversation_id,o.shop_id,coalesce(nullif(o.external_number,''),'C'||o.id),o.name,o.phone,o.currency,o.status,o.amount::float8,o.items,o.data,o.created_at,o.robo_id,
		coalesce((SELECT max(p.delivered_at) FROM parcels p WHERE p.order_id=o.id),CASE WHEN o.status='done' THEN o.done_at END),coalesce((SELECT p.state FROM parcels p WHERE p.order_id=o.id ORDER BY p.id DESC LIMIT 1),CASE o.status WHEN 'sent' THEN 'on_way' WHEN 'done' THEN 'delivered' ELSE '' END)
		FROM chat_orders o WHERE o.company_id=$1 AND o.kind='order' AND (upper($2)='C'||o.id OR ltrim(o.external_number,'#')=$2 OR o.external_id=$2) ORDER BY o.id DESC LIMIT 1`, company, no).
		Scan(&b.Chat, &b.Contact, &b.Conv, &b.Shop, &b.No, &b.Name, &b.Phone, &b.Currency, &b.Status, &b.Amount, &items, &data, &b.Created, &robo, &b.Delivered, &b.State)
	if err == nil {
		b.Robo = robo
		var d map[string]string
		json.Unmarshal(data, &d)
		b.Email, b.City = d["email"], d["city"]
	} else if db.NotFound(err) {
		id, e := s.orderByNumber(ctx, company, 0, no)
		if e != nil {
			if db.NotFound(e) {
				return nil, notFound()
			}
			return nil, e
		}
		var way string
		err = s.DB.Sys.QueryRow(ctx, `SELECT o.id,o.contact_id,coalesce(nullif(o.number,''),o.external_id),o.customer_name,o.phone,o.email,o.city,o.currency,o.status,o.amount::float8,o.items,o.created_at,CASE WHEN o.delivery='delivered' THEN o.delivery_at END,o.delivery FROM orders o WHERE o.id=$1`, id).
			Scan(&b.Robo, &b.Contact, &b.No, &b.Name, &b.Phone, &b.Email, &b.City, &b.Currency, &b.Status, &b.Amount, &items, &b.Created, &b.Delivered, &way)
		b.State = map[string]string{"sent": "on_way", "failed": "on_way", "delivered": "delivered", "returned": "returned"}[way]
	}
	if err != nil {
		return nil, err
	}
	if b.Email == "" && b.Contact != nil {
		s.DB.Sys.QueryRow(ctx, "SELECT email FROM contacts WHERE id=$1", *b.Contact).Scan(&b.Email)
	}
	var lines []orderLine
	json.Unmarshal(items, &lines)
	gone := map[int]int{}
	rows, err := s.DB.Sys.Query(ctx, "SELECT (i->>'line')::int,(i->>'qty')::int FROM returns r,jsonb_array_elements(r.items) i WHERE r.company_id=$1 AND (r.chat_order_id=$2 OR r.order_id=$3) AND r.state NOT IN ('declined','cancelled')", company, b.Chat, b.Robo)
	if err != nil {
		return nil, err
	}
	var l, q int
	if _, err = pgx.ForEachRow(rows, []any{&l, &q}, func() error { gone[l] += q; return nil }); err != nil {
		return nil, err
	}
	for i, x := range lines {
		if x.Qty < 1 {
			x.Qty = 1
		}
		b.Lines = append(b.Lines, soldLine{x, max(0, x.Qty-gone[i])})
	}
	return b, nil
}

// theirs says if an order belongs to the person who asks: the phone number or the email address of the order.
func (b *soldOrder) theirs(proof, country string) bool {
	proof = strings.ToLower(strings.TrimSpace(proof))
	if strings.Contains(proof, "@") {
		return b.Email != "" && strings.EqualFold(b.Email, proof)
	}
	n := NormPhone(proof, country)
	return len(n) >= 7 && n == NormPhone(b.Phone, country)
}

// late says why an order cannot be sent back, in words for the customer. days is the longest time that a reason allows.
func (b *soldOrder) late(days int) string {
	if b.Status == "cancelled" {
		return "This order was cancelled."
	}
	switch b.State {
	case "on_way", "out", "booked", "failed":
		return "This order has not arrived yet. You can send it back after it came."
	case "returned":
		return "This order came back to us already."
	}
	if !slices.ContainsFunc(b.Lines, func(l soldLine) bool { return l.Left > 0 }) {
		if len(b.Lines) == 0 {
			return "We cannot see the products of this order. Please write to us."
		}
		return "Everything from this order is part of a return already."
	}
	from := b.Created.AddDate(0, 0, 7) // nobody told us when it came
	if b.Delivered != nil {
		from = *b.Delivered
	}
	if time.Now().After(from.AddDate(0, 0, days+1)) {
		return fmt.Sprintf("Orders can be sent back within %s after they came. This time is over.", counted(days, "day"))
	}
	return ""
}

func (u *returnSetup) blocked(name string) bool {
	n := plainWords(name)
	return slices.ContainsFunc(u.Excluded, func(w string) bool {
		w = strings.TrimSpace(plainWords(w))
		return w != "" && strings.Contains(n, " "+w+" ")
	})
}

func (u *returnSetup) longest(l []returnReason) int {
	d := u.Days
	for _, r := range l {
		d = max(d, r.Days)
	}
	return d
}

type backLine struct {
	Line int `json:"line"`
	Qty  int `json:"quantity"`
}

type returnAsk struct {
	Lines   []backLine `json:"items"`
	Reason  int64      `json:"reason_id"`
	Words   string     `json:"words"`
	Wish    string     `json:"wish"`
	Instead string     `json:"instead"`
	Photos  []int64    `json:"-"`
	Source  string     `json:"-"` // page, chat, person, api
	User    int64      `json:"-"`
	Who     string     `json:"-"`
	Conv    int64      `json:"-"`
}

type sentBack struct {
	ID, Company                            int64
	Code                                   string
	Chat, Robo, Contact, Conv              *int64
	OrderNo, Name, Phone, Email, City      string
	Lines                                  []returnLine
	Whole                                  bool
	Reason, Words                          string
	Photos                                 []int64
	Wish, Instead, State                   string
	Amount, Fee                            float64
	Currency                               string
	ShopPays, SendBack                     bool
	Why, Tracking, Carrier, Way, Reference string
	PaidBack                               float64
	Credit                                 string
	NewOrder                               *int64
	Restocked                              bool
	Source                                 string
	Decided, Created                       time.Time
}

const returnCols = "SELECT r.id,r.company_id,r.code,r.chat_order_id,r.order_id,r.contact_id,r.conversation_id,r.order_no,r.name,r.phone,r.email,r.city,r.items,r.whole,r.reason,r.words,r.photos,r.wish,r.instead,r.state,r.amount::float8,r.fee::float8,r.currency,r.shop_pays,r.send_back,r.why,r.tracking,r.carrier,r.way,r.reference,r.paid_back::float8,r.credit,r.new_order_id,r.restocked,r.source,coalesce(r.decided_at,r.created_at),r.created_at FROM returns r WHERE "

func (s *Server) returnBy(ctx context.Context, where string, args ...any) (*sentBack, error) {
	rows, err := s.DB.Sys.Query(ctx, returnCols+where, args...)
	if err != nil {
		return nil, err
	}
	r, err := pgx.CollectOneRow(rows, pgx.RowToStructByPos[sentBack])
	if db.NotFound(err) {
		return nil, notFound()
	}
	return &r, err
}

func (r *sentBack) no() string { return "R" + itoa(r.ID) }

func (s *Server) returnURL(r *sentBack) string { return s.site(r.Company) + "/send-back/r/" + r.Code }

func (r *sentBack) names() string {
	l := []string{}
	for _, x := range r.Lines {
		l = append(l, map[bool]string{true: strconv.Itoa(x.Qty) + " × "}[x.Qty > 1]+x.Name)
	}
	return strings.Join(l, ", ")
}

// makeReturn checks a request and keeps it. Then the rules decide, or a person.
func (s *Server) makeReturn(ctx context.Context, b *soldOrder, in returnAsk) (*sentBack, error) {
	u, err := s.returnSetup(ctx, b.Company)
	if err != nil {
		return nil, err
	}
	l, err := s.returnReasons(ctx, b.Company)
	if err != nil {
		return nil, err
	}
	own := in.Source == "person"
	if !own && !u.On {
		return nil, conflict("Returns are not possible here. Please write to us.")
	}
	i := slices.IndexFunc(l, func(x returnReason) bool { return x.ID == in.Reason })
	if i < 0 {
		return nil, badField("reason_id", "Choose the reason.")
	}
	why := l[i]
	if t := b.late(max(u.Days, why.Days)); t != "" && (!own || b.Status == "cancelled" || b.State == "returned") {
		return nil, conflict(t)
	}
	lines, sum, all := []returnLine{}, 0.0, true
	for _, x := range in.Lines {
		if x.Qty <= 0 {
			continue
		}
		if x.Line < 0 || x.Line >= len(b.Lines) || slices.ContainsFunc(lines, func(y returnLine) bool { return y.Line == x.Line }) {
			return nil, badField("items", "This product is not part of the order.")
		}
		y := b.Lines[x.Line]
		if x.Qty > y.Left {
			return nil, badField("items", fmt.Sprintf("Of “%s”, at most %d can be sent back.", y.Name, y.Left))
		}
		if !own && u.blocked(y.Name) {
			return nil, badField("items", "“"+y.Name+"” cannot be sent back.")
		}
		y.Qty = x.Qty
		lines = append(lines, returnLine{x.Line, y.orderLine})
		sum += y.Price * float64(x.Qty)
	}
	if len(lines) == 0 {
		return nil, badField("items", "Choose what you want to send back.")
	}
	full := 0.0
	for i, x := range b.Lines {
		full += x.Price * float64(x.Qty)
		if !slices.ContainsFunc(lines, func(y returnLine) bool { return y.Line == i && y.Qty == x.Qty }) {
			all = false
		}
	}
	switch { // a discount on the whole order belongs to every product of it
	case full == 0 && all:
		sum = b.Amount
	case full > 0 && b.Amount > 0 && b.Amount < full:
		sum *= b.Amount / full
	}
	wishes := slices.Clone(u.Wishes)
	if u.Keep > 0 {
		wishes = append(wishes, "keep")
	}
	if in.Wish = first(in.Wish, "refund"); own && !slices.Contains(append(slices.Clone(returnWishes), "keep"), in.Wish) || !own && !slices.Contains(wishes, in.Wish) {
		return nil, badField("wish", "Choose what you would like.")
	}
	if in.Instead = cutRunes(strings.TrimSpace(in.Instead), 300); in.Wish == "exchange" && in.Instead == "" && !own {
		return nil, badField("instead", "Write what you would like to have instead.")
	}
	if in.Words = cutRunes(strings.TrimSpace(in.Words), 1000); why.Photo && !own && len(in.Photos) == 0 {
		return nil, badField("photo", first(why.Ask, "Please add a photo."))
	}
	fee := 0.0
	if !why.ShopPays && in.Wish == "refund" {
		fee = min(u.Fee, sum)
	}
	if in.Wish == "keep" {
		sum = sum * u.Keep / 100
	}
	sum = roundIn(sum, first(b.Currency, "USD"))
	var conv any
	if conv = b.Conv; in.Conv != 0 {
		conv = in.Conv
	}
	var id int64
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		// two requests at the same moment must not take the same piece
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(32,$1::int)", b.Company); err != nil {
			return err
		}
		for _, x := range lines {
			var n int
			if err := tx.QueryRow(ctx, "SELECT coalesce(sum((i->>'qty')::int),0) FROM returns r,jsonb_array_elements(r.items) i WHERE r.company_id=$1 AND (r.chat_order_id=$2 OR r.order_id=$3) AND r.state NOT IN ('declined','cancelled') AND (i->>'line')::int=$4", b.Company, b.Chat, b.Robo, x.Line).Scan(&n); err != nil {
				return err
			}
			if y := b.Lines[x.Line]; n+x.Qty > y.Qty {
				return conflict("“" + y.Name + "” is part of a return already.")
			}
		}
		return tx.QueryRow(ctx, `INSERT INTO returns(company_id,chat_order_id,order_id,contact_id,conversation_id,order_no,name,phone,email,city,items,whole,reason_id,reason,words,photos,wish,instead,amount,fee,currency,shop_pays,source,user_id,delivered_at,history)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::text::jsonb,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,jsonb_build_array(jsonb_build_object('at',now(),'what','asked','text','','who',$26::text))) RETURNING id`,
			b.Company, b.Chat, b.Robo, b.Contact, conv, b.No, b.Name, b.Phone, b.Email, b.City, mustJSON(lines), all, why.ID, why.Name, in.Words, append([]int64{}, in.Photos...), in.Wish, in.Instead, sum, fee, b.Currency, why.ShopPays, in.Source, null(in.User), b.Delivered, in.Who).Scan(&id)
	})
	if err != nil {
		return nil, err
	}
	r, err := s.returnBy(ctx, "r.id=$1", id)
	if err != nil {
		return nil, err
	}
	s.changed("returns", b.Company)
	s.Emit(b.Company, "return.asked", s.returnData(r))
	return r, s.judgeReturn(ctx, r)
}

// judgeReturn lets the rules decide. The first rule that fits counts. Without one, a person looks at it.
func (s *Server) judgeReturn(ctx context.Context, r *sentBack) error {
	type rule struct {
		ID       int64
		Conds    json.RawMessage
		Act, Say string
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT id,conds,act,say FROM return_rules WHERE company_id=$1 AND active ORDER BY position,id LIMIT 100", r.Company)
	if err != nil {
		return err
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[rule])
	if err != nil {
		return err
	}
	zone := s.zone(ctx, r.Company)
	for _, x := range l {
		sql, args, err := returnFilter(x.Conds, zone, 2)
		if err != nil {
			continue // a rule that cannot be read any more does not count
		}
		var ok bool
		if err = s.DB.Tenant(ctx, r.Company, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT "+sql+" FROM returns t WHERE t.id=$1", append([]any{r.ID}, args...)...).Scan(&ok)
		}); err != nil {
			slog.Error("return rule", "rule", x.ID, "err", err)
			continue
		}
		if !ok {
			continue
		}
		s.DB.Sys.Exec(ctx, "UPDATE returns SET rule_id=$2 WHERE id=$1", r.ID, x.ID)
		if x.Act == "review" {
			break
		}
		return s.decideReturn(ctx, r, x.Act, x.Say, 0, "")
	}
	s.sayReturn(ctx, r, "asked")
	s.returnNotice(ctx, r, "wants to send something back from order "+r.OrderNo+": "+r.Reason+".")
	return nil
}

func (s *Server) returnNotice(ctx context.Context, r *sentBack, what string) {
	path, say := "/returns?open="+itoa(r.ID), first(r.Name, r.Phone, "A customer")+" "+what
	if u, err := s.returnSetup(ctx, r.Company); err == nil && u.Owner != nil {
		s.tellPeople(ctx, r.Company, []int64{*u.Owner}, "parcels", say, "Open it", path)
		return
	}
	s.Hub.ToPerm(r.Company, "returns.edit", "notice", M{"text": say, "link": path})
}

// returnFilter turns the conditions of a rule into SQL on returns t.
func returnFilter(raw json.RawMessage, zone string, from int) (string, []any, error) {
	l, err := parseConds(string(raw))
	if err != nil || len(l) == 0 {
		return "true", nil, err
	}
	args := []any{}
	arg := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(from+len(args)-1) }
	parts, err := resources["returns"].filter(l, nil, 0, zone, arg)
	if err != nil || len(parts) == 0 {
		return "true", args, err
	}
	return "coalesce(" + strings.Join(parts, " AND ") + ",false)", args, nil
}

const returnLog = "history=(CASE WHEN jsonb_array_length(history)>60 THEN history-1 ELSE history END)||jsonb_build_object('at',now(),'what',$2::text,'text',$3::text,'who',$4::text)"

// decideReturn says yes, no, or yes without sending anything back.
func (s *Server) decideReturn(ctx context.Context, r *sentBack, act, why string, user int64, who string) error {
	why = cutRunes(strings.TrimSpace(why), 500)
	back := act == "approve" && r.Wish != "keep"
	state := map[string]string{"approve": "approved", "keep": "arrived", "decline": "declined"}[act]
	if state == "" {
		return badField("act", "Choose yes or no.")
	}
	if act == "approve" && !back {
		state = "arrived"
	}
	t, err := s.DB.Sys.Exec(ctx, "UPDATE returns SET state=$5,send_back=$6,why=$3,decided_at=now(),user_id=coalesce($7,user_id),"+returnLog+" WHERE id=$1 AND state IN ('asked','approved','declined')", r.ID, state, why, who, state, back, null(user))
	if err != nil {
		return err
	} else if t.RowsAffected() == 0 {
		return conflict("This return is further already.")
	}
	if err = s.again(ctx, r); err != nil {
		return err
	}
	if state == "arrived" { // the customer keeps the goods, so it is about the money now
		s.returnNotice(ctx, r, "keeps the goods of return "+r.no()+". Give "+cash(r.Amount, r.Currency)+" back.")
		return nil
	}
	s.sayReturn(ctx, r, state)
	return nil
}

func (s *Server) again(ctx context.Context, r *sentBack) error {
	x, err := s.returnBy(ctx, "r.id=$1", r.ID)
	if err != nil {
		return err
	}
	*r = *x
	s.changed("returns", r.Company)
	s.Emit(r.Company, "return.changed", s.returnData(r))
	return nil
}

func (s *Server) returnData(r *sentBack) M {
	items := []M{}
	for _, l := range r.Lines {
		items = append(items, M{"name": l.Name, "sku": l.SKU, "quantity": l.Qty, "price": l.Price})
	}
	return M{"return_id": r.ID, "number": r.no(), "order_number": r.OrderNo, "state": r.State, "items": items, "reason": r.Reason, "words": r.Words, "wish": r.Wish, "instead": r.Instead, "amount": r.Amount, "fee": r.Fee, "currency": r.Currency, "send_back": r.SendBack, "why": r.Why, "tracking": r.Tracking, "paid_back": r.PaidBack, "credit_code": r.Credit, "new_order_id": deref(r.NewOrder),
		"name": r.Name, "phone": r.Phone, "email": r.Email, "contact_id": deref(r.Contact), "conversation_id": deref(r.Conv), "link": s.returnURL(r), "created_at": r.Created}
}

// result is the end of a return in one sentence for the customer.
func (r *sentBack) result() string {
	if r.State != "done" {
		return ""
	}
	t := []string{}
	if r.PaidBack > 0 {
		t = append(t, cash(r.PaidBack, r.Currency)+" comes back to you"+map[bool]string{true: " (" + r.Way + ")"}[r.Way != ""]+".")
	}
	if r.Credit != "" {
		t = append(t, "Your credit code is "+r.Credit+".")
	}
	if r.NewOrder != nil {
		t = append(t, "Your new order is C"+itoa(*r.NewOrder)+".")
	}
	return strings.Join(t, " ")
}

// sayReturn tells the customer about a state, when the company has a message for it.
func (s *Server) sayReturn(ctx context.Context, r *sentBack, state string) {
	if r.Source == "chat" && time.Since(r.Created) < 20*time.Second && state != "done" {
		return // the AI says it in the same moment
	}
	var words string
	var template int64
	var sms, mail bool
	if s.DB.Sys.QueryRow(ctx, "SELECT text,coalesce(template_id,0),by_sms,by_mail FROM return_texts WHERE company_id=$1 AND state=$2 AND enabled", r.Company, state).Scan(&words, &template, &sms, &mail) != nil {
		return
	}
	link := s.returnURL(r)
	v := map[string]string{"name": first(strings.SplitN(strings.TrimSpace(r.Name), " ", 2)[0], "there"), "number": r.no(), "order": r.OrderNo, "items": r.names(), "reason": r.Why, "amount": cash(r.Amount-r.Fee, r.Currency), "result": r.result(), "link": link, "code": r.Credit}
	ways := s.reach(ctx, orderNews{Company: r.Company, Conv: deref(r.Conv), Contact: deref(r.Contact), Template: template, Phone: NormPhone(r.Phone, s.countryOf(ctx, r.Company)), Email: r.Email, Text: strings.TrimSpace(flow.Fill(words, v)), Subject: "Your return " + r.no() + ", order " + r.OrderNo, Button: "See the return", Link: link, Source: "return", Kind: "order",
		Vars: []string{v["name"], r.no(), first(r.result(), r.Why, link)}, SMS: sms, Mail: mail, Once: fmt.Sprintf("return-%d-%s-%d", r.ID, state, r.Decided.Unix())})
	if len(ways) > 0 {
		s.DB.Sys.Exec(ctx, "UPDATE returns SET "+returnLog+" WHERE id=$1", r.ID, "told", "The customer was told by "+inWays(ways)+".", "")
	}
}

// sendReturn: the goods are on their way to the company.
func (s *Server) sendReturn(ctx context.Context, r *sentBack, tracking, carrier, who string) error {
	tracking, carrier = cutRunes(strings.TrimSpace(tracking), 80), cutRunes(strings.TrimSpace(carrier), 80)
	t, err := s.DB.Sys.Exec(ctx, "UPDATE returns SET state='sent',tracking=$5,carrier=$6,sent_at=coalesce(sent_at,now()),"+returnLog+" WHERE id=$1 AND state IN ('approved','sent')", r.ID, "sent", strings.Trim(carrier+" "+tracking, " "), who, tracking, carrier)
	if err != nil {
		return err
	} else if t.RowsAffected() == 0 {
		return conflict("This is not possible any more.")
	}
	return s.again(ctx, r)
}

func (s *Server) cancelReturn(ctx context.Context, r *sentBack, why, who string) error {
	t, err := s.DB.Sys.Exec(ctx, "UPDATE returns SET state='cancelled',"+returnLog+" WHERE id=$1 AND state IN ('asked','approved','sent','arrived')", r.ID, "cancelled", cutRunes(why, 300), who)
	if err != nil {
		return err
	} else if t.RowsAffected() == 0 {
		return conflict("This return is finished already.")
	}
	return s.again(ctx, r)
}

// arriveReturn: the goods are here. They go back on the shelf of a list that is kept in the panel.
func (s *Server) arriveReturn(ctx context.Context, r *sentBack, restock bool, note, who string) error {
	t, err := s.DB.Sys.Exec(ctx, "UPDATE returns SET state='arrived',arrived_at=now(),note=CASE WHEN $3<>'' THEN trim(both E'\n' from note||E'\n'||$3) ELSE note END,"+returnLog+" WHERE id=$1 AND state IN ('approved','sent')", r.ID, "arrived", cutRunes(strings.TrimSpace(note), 500), who)
	if err != nil {
		return err
	} else if t.RowsAffected() == 0 {
		return conflict("These goods have arrived already.")
	}
	if restock {
		s.restock(ctx, r)
	}
	if err = s.again(ctx, r); err != nil {
		return err
	}
	s.sayReturn(ctx, r, "arrived")
	return nil
}

func (s *Server) restock(ctx context.Context, r *sentBack) {
	l := []orderLine{}
	for _, x := range r.Lines {
		if x.Item != 0 {
			l = append(l, x.orderLine)
		}
	}
	if r.Restocked || r.Chat == nil || len(l) == 0 {
		return
	}
	var shop int64
	if s.DB.Sys.QueryRow(ctx, "SELECT p.id FROM chat_orders o JOIN chat_shops p ON p.id=o.shop_id AND p.platform='list' WHERE o.id=$1", *r.Chat).Scan(&shop) != nil {
		return // a connected shop keeps its own stock
	}
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if err := takeStock(ctx, tx, l, -1); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE returns SET restocked=true WHERE id=$1", r.ID)
		return err
	})
	if err != nil {
		slog.Warn("stock after a return", "return", r.ID, "err", err)
		return
	}
	s.changed("shop_items", r.Company)
}

type returnEnd struct {
	Wish      string    `json:"wish"` // refund, credit or exchange
	Amount    float64   `json:"amount"`
	Way       string    `json:"way"`
	Reference string    `json:"reference"`
	Bill      int64     `json:"bill_id"`   // an invoice that gets a credit note
	Items     []endLine `json:"new_items"` // what the customer gets instead
}

type endLine struct {
	Item    int64   `json:"item_id"`
	Variant string  `json:"variant"`
	Name    string  `json:"name"`
	Qty     int     `json:"qty"`
	Price   float64 `json:"price"`
}

// endReturn gives the customer money, a credit or another product.
func (s *Server) endReturn(ctx context.Context, r *sentBack, in returnEnd, user int64, who string) error {
	u, err := s.returnSetup(ctx, r.Company)
	if err != nil {
		return err
	}
	if r.State != "arrived" {
		return conflict("The goods have to arrive first.")
	}
	if in.Wish = first(in.Wish, map[string]string{"keep": "refund"}[r.Wish], r.Wish); !slices.Contains(returnWishes, in.Wish) {
		return badField("wish", "Choose money, a credit or another product.")
	}
	in.Way, in.Reference, in.Amount = cutRunes(strings.TrimSpace(in.Way), 60), cutRunes(strings.TrimSpace(in.Reference), 100), roundIn(in.Amount, first(r.Currency, "USD"))
	if in.Amount < 0 || in.Amount > 1e12 || math.IsNaN(in.Amount) {
		return badField("amount", "Enter an amount.")
	}
	var bl *bill
	if in.Wish == "refund" {
		if in.Amount == 0 {
			return badField("amount", "Enter how much you gave back.")
		}
		if in.Way == "" {
			return badField("way", "Say how the money went back.")
		}
		if in.Bill != 0 {
			if bl, err = readBill(ctx, s.DB.Sys, "b.id=$1", in.Bill); err != nil || bl.Company != r.Company {
				return badField("bill_id", "This invoice does not exist.")
			}
		}
	}
	if in.Wish == "credit" && in.Amount == 0 {
		return badField("amount", "Enter the worth of the credit.")
	}
	lines, total := []orderLine{}, 0.0
	var shop *int64
	if in.Wish == "exchange" {
		if r.Chat != nil {
			s.DB.Sys.QueryRow(ctx, "SELECT shop_id FROM chat_orders WHERE id=$1", *r.Chat).Scan(&shop)
		}
		for _, x := range in.Items {
			l := orderLine{Name: cutRunes(strings.TrimSpace(x.Name), 200), Qty: max(1, x.Qty), Price: max(0, x.Price)}
			if x.Item != 0 {
				var b []byte
				var sid int64
				if err = s.DB.Sys.QueryRow(ctx, "SELECT name,shop_id,external_id,sku,image,variants FROM shop_items WHERE id=$1 AND company_id=$2", x.Item, r.Company).Scan(&l.Name, &sid, &l.Product, &l.SKU, &l.Image, &b); err != nil {
					return badField("new_items", "One of the products does not exist any more.")
				}
				l.Item, l.Shop, shop = x.Item, sid, &sid
				var vs []variant
				json.Unmarshal(b, &vs)
				if i := slices.IndexFunc(vs, func(v variant) bool { return v.ID == x.Variant }); i >= 0 {
					l.Variant, l.SKU, l.Name = vs[i].ID, first(vs[i].SKU, l.SKU), l.Name+", "+vs[i].Name
				} else if len(vs) > 1 {
					return badField("new_items", "Choose which “"+l.Name+"”.")
				}
			}
			if l.Name == "" {
				continue
			}
			lines, total = append(lines, l), total+l.Price*float64(l.Qty)
		}
		if len(lines) == 0 {
			return badField("new_items", "Choose what the customer gets instead.")
		}
	}
	// Only one person finishes a return, also when two press at the same moment.
	t, err := s.DB.Sys.Exec(ctx, "UPDATE returns SET state='done',done_at=now(),user_id=$5,way=$6,reference=$7,paid_back=$8,wish=CASE WHEN wish='keep' THEN wish ELSE $9 END,"+returnLog+" WHERE id=$1 AND state='arrived'", r.ID, "done", map[string]string{"refund": cash(in.Amount, r.Currency) + " given back: " + in.Way + map[bool]string{true: ", " + in.Reference}[in.Reference != ""], "credit": "Credit of " + cash(in.Amount, r.Currency), "exchange": "Another product"}[in.Wish], who, null(user), in.Way, in.Reference, map[bool]float64{true: in.Amount}[in.Wish == "refund"], in.Wish)
	if err != nil {
		return err
	} else if t.RowsAffected() == 0 {
		return conflict("This return is finished already.")
	}
	back := func(err error) error {
		s.DB.Sys.Exec(ctx, "UPDATE returns SET state='arrived',done_at=NULL,paid_back=0,way='',reference='',history=history- -1 WHERE id=$1", r.ID)
		return err
	}
	switch in.Wish {
	case "refund":
		if bl != nil {
			why := "Return " + r.no() + ", order " + r.OrderNo
			n, err := int64(0), errNoSMS
			if goodMail(bl.ToEmail) {
				n, err = s.creditBill(ctx, bl, in.Amount, why, "email", user, who)
			}
			if err != nil { // without an email it is in the account of the customer
				n, err = s.creditBill(ctx, bl, in.Amount, why, "link", user, who)
			}
			if err != nil {
				return back(err)
			}
			s.DB.Sys.Exec(ctx, "UPDATE returns SET bill_id=$2 WHERE id=$1", r.ID, n)
		}
	case "credit":
		sum := roundIn(in.Amount, first(r.Currency, "USD"))
		var id int64
		if err = s.DB.Sys.QueryRow(ctx, "INSERT INTO coupons(company_id,name,kind,prefix,shop_id,worth,value,currency,note,days,once,combine,enabled,for_return) SELECT $1,$2,'personal','R'||$3::text||'-',(SELECT shop_id FROM chat_orders o JOIN chat_shops p ON p.id=o.shop_id AND p.platform IN ('shopify','woocommerce','magento') WHERE o.id=$4),'amount',$5,$6,'',$7,true,true,true,true RETURNING id",
			r.Company, "Credit for return "+r.no(), itoa(r.ID), r.Chat, sum, r.Currency, u.CreditOK).Scan(&id); err != nil {
			return back(err)
		}
		c, err := s.freshCode(ctx, r.Company, id, deref(r.Contact), "return")
		if err != nil {
			s.DB.Sys.Exec(ctx, "DELETE FROM coupons WHERE id=$1 AND for_return", id)
			return back(conflict("The credit could not be made in the shop: " + asText(err)))
		}
		s.DB.Sys.Exec(ctx, "UPDATE returns SET coupon_id=$2,credit=$3 WHERE id=$1", r.ID, id, c.Code)
	case "exchange":
		var id int64
		err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
			if shop != nil {
				var list bool
				if err := tx.QueryRow(ctx, "SELECT platform='list' FROM chat_shops WHERE id=$1", *shop).Scan(&list); err != nil {
					return err
				}
				own := slices.DeleteFunc(slices.Clone(lines), func(l orderLine) bool { return l.Item == 0 })
				if list && len(own) > 0 {
					if err := takeStock(ctx, tx, own, 1); errors.Is(err, errFull) {
						return badField("new_items", "There is not enough of this product in stock.")
					} else if err != nil {
						return err
					}
				}
			}
			return tx.QueryRow(ctx, `INSERT INTO chat_orders(company_id,conversation_id,contact_id,name,phone,items,amount,currency,note,kind,user_id,shop_id,data,status,service_id)
				SELECT $1,$2,$3,$4,$5,$6::text::jsonb,$7,$8,$9,'order',$10,$11,coalesce((SELECT data FROM chat_orders WHERE id=$12),(SELECT jsonb_build_object('name',customer_name,'phone',phone,'address',address,'city',city,'email',email) FROM orders WHERE id=$13),'{}'),'accepted',(SELECT service_id FROM chat_orders WHERE id=$12) RETURNING id`,
				r.Company, r.Conv, r.Contact, r.Name, r.Phone, mustJSON(lines), total, r.Currency, "Exchange for return "+r.no(), null(user), shop, r.Chat, r.Robo).Scan(&id)
		})
		if err != nil {
			return back(err)
		}
		s.DB.Sys.Exec(ctx, "UPDATE returns SET new_order_id=$2 WHERE id=$1", r.ID, id)
		s.changed("chat_orders", r.Company)
		s.changed("shop_items", r.Company)
	}
	if err = s.again(ctx, r); err != nil {
		return err
	}
	s.sayReturn(ctx, r, "done")
	return nil
}

// returnTick reminds customers who did not send the goods, and ends what never came.
func (s *Server) returnTick(ctx context.Context) {
	due := func(sql string) []int64 {
		rows, err := s.DB.Sys.Query(ctx, sql)
		if err != nil {
			slog.Error("returns", "err", err)
			return nil
		}
		l, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
		return l
	}
	const from = " FROM return_setup u,companies k WHERE u.company_id=r.company_id AND k.id=r.company_id AND k.status<>'suspended' AND u.send_days>0 AND r.state='approved' AND r.decided_at<now()-"
	for _, id := range due("UPDATE returns r SET reminded_at=now()" + from + "make_interval(days=>u.send_days)/2 AND r.reminded_at IS NULL RETURNING r.id") {
		if r, err := s.returnBy(ctx, "r.id=$1", id); err == nil {
			s.sayReturn(ctx, r, "remind")
		}
	}
	for _, id := range due("SELECT r.id FROM returns r,return_setup u,companies k WHERE u.company_id=r.company_id AND k.id=r.company_id AND k.status<>'suspended' AND u.send_days>0 AND r.state='approved' AND r.reminded_at IS NOT NULL AND r.decided_at<now()-make_interval(days=>u.send_days) LIMIT 200") {
		if r, err := s.returnBy(ctx, "r.id=$1", id); err == nil {
			s.cancelReturn(ctx, r, "The goods were never sent.", "")
		}
	}
}

// ── photos ──

// takePhotos keeps the pictures of a form. Only real pictures, and not too many.
func (s *Server) takePhotos(ctx context.Context, company int64, l []*multipart.FileHeader) ([]int64, error) {
	ids := []int64{}
	for _, h := range l {
		if h.Size == 0 {
			continue
		}
		f, err := h.Open()
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(f, 10<<20+1))
		f.Close()
		if err != nil {
			return nil, err
		}
		mime := strings.SplitN(http.DetectContentType(b), ";", 2)[0]
		if len(b) > 10<<20 || !slices.Contains([]string{"image/jpeg", "image/png", "image/webp"}, mime) {
			return nil, badField("photo", "Use photos as JPG, PNG or WebP with at most 10 MB each.")
		}
		m, err := s.keepFile(ctx, company, "photo-"+strconv.Itoa(len(ids)+1)+map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp"}[mime], mime, b)
		if err != nil {
			return nil, err
		}
		ids = append(ids, m.ID)
	}
	return ids, nil
}

// ── the AI ──

func (w *agentWork) returnTools(ctx context.Context) []ai.Tool {
	s, g := w.s, w.g
	if w.c == nil {
		return nil
	}
	u, err := s.returnSetup(ctx, g.Company)
	if err != nil || !u.On {
		return nil
	}
	l, err := s.returnReasons(ctx, g.Company)
	if err != nil || len(l) == 0 {
		return nil
	}
	mine := func(no string) (*soldOrder, string) {
		b, err := s.boughtBy(ctx, g.Company, no)
		if err != nil || !(b.Conv != nil && *b.Conv == w.c.id || b.Contact != nil && w.c.contact != nil && *b.Contact == *w.c.contact || b.theirs(waPhone(w.a, w.c), "")) {
			return nil, "This customer has no order with this number. Ask for the number once more. An order that was made with another phone number can be sent back on this page: " + s.returnPage(g.Company, u, "")
		}
		if t := b.late(u.longest(l)); t != "" {
			return nil, t
		}
		return b, ""
	}
	names, wishes := []string{}, slices.Clone(u.Wishes)
	for _, x := range l {
		names = append(names, x.Name)
	}
	if u.Keep > 0 {
		wishes = append(wishes, "keep")
	}
	about := "refund = money back, exchange = another product, credit = a credit for the shop"
	if u.Extra > 0 {
		about += " that is worth " + strconv.FormatFloat(u.Extra, 'f', -1, 64) + "% more"
	}
	if u.Keep > 0 {
		about += ", keep = keep the goods and get " + strconv.FormatFloat(u.Keep, 'f', -1, 64) + "% of the price back"
	}
	no := str("the number of the order, such as C14 or 1042")
	return []ai.Tool{
		{Name: "return_look", About: "Shows what of an order can be sent back. Use it when the customer wants to return, exchange or complain about goods that arrived.", Props: M{"order": no}, Run: func(ctx context.Context, in json.RawMessage) ([]ai.Part, error) {
			var q struct{ Order string }
			json.Unmarshal(in, &q)
			if x, err := s.returnBy(ctx, "r.company_id=$1 AND (r.conversation_id=$2 OR r.contact_id=$3) AND (upper($4)='R'||r.id OR r.order_no=ltrim($4,'#')) AND r.state NOT IN ('declined','cancelled') ORDER BY r.id DESC LIMIT 1", g.Company, w.c.id, w.c.contact, strings.TrimSpace(q.Order)); err == nil {
				return text("There is a return for it: " + x.no() + ", " + x.names() + ". State: " + returnSays[x.State] + ". " + x.result() + " Its page: " + s.returnURL(x)), nil
			}
			b, why := mine(q.Order)
			if b == nil {
				return text(why), nil
			}
			t := []string{}
			for i, x := range b.Lines {
				if x.Left > 0 {
					t = append(t, fmt.Sprintf("line %d: %d × %s, %s each%s", i, x.Left, x.Name, cash(x.Price, b.Currency), map[bool]string{true: " (cannot be sent back)"}[u.blocked(x.Name)]))
				}
			}
			return text("Order " + b.No + ": " + strings.Join(t, "; ") + ". Ask what, why (" + strings.Join(names, " | ") + ") and what the customer would like: " + about + "."), nil
		}},
		{Name: "return_ask", About: "Asks for a return after the customer said what, why and what they would like. Look at the order with return_look first.", Props: M{"order": no,
			"items":  M{"type": "array", "items": M{"type": "object", "additionalProperties": false, "required": []string{"line", "quantity"}, "properties": M{"line": M{"type": "integer"}, "quantity": M{"type": "integer"}}}},
			"reason": M{"type": "string", "enum": names}, "wish": M{"type": "string", "enum": wishes, "description": about}, "instead": str("for an exchange: what the customer wants instead, otherwise empty"), "words": str("what the customer says about it, in one sentence")},
			Run: func(ctx context.Context, in json.RawMessage) ([]ai.Part, error) {
				var q struct {
					Order, Reason, Wish, Instead, Words string
					Items                               []backLine
				}
				json.Unmarshal(in, &q)
				b, why := mine(q.Order)
				if b == nil {
					return text(why), nil
				}
				i := slices.Index(names, q.Reason)
				if i < 0 {
					return text("Choose one of these reasons: " + strings.Join(names, " | ")), nil
				}
				if l[i].Photo {
					return text("For this reason the company needs a photo. Send the customer this page, where photos can be added: " + s.returnPage(g.Company, u, b.No)), nil
				}
				if w.dry {
					return text("The return would be asked for now."), nil
				}
				r, err := s.makeReturn(ctx, b, returnAsk{Lines: q.Items, Reason: l[i].ID, Words: q.Words, Wish: q.Wish, Instead: q.Instead, Source: "chat", Conv: w.c.id})
				var e *Err
				if errors.As(err, &e) {
					return text("This does not work: " + e.Message), nil
				} else if err != nil {
					return nil, errors.New("this cannot be saved at the moment")
				}
				return text("The return has the number " + r.no() + ". State: " + returnSays[r.State] + ". " + r.Why + map[bool]string{true: " Send the goods to: " + u.Address}[r.State == "approved" && u.Address != ""] + " Everything is on this page: " + s.returnURL(r)), nil
			}}}
}

func (s *Server) returnPage(company int64, u *returnSetup, order string) string {
	return s.site(company) + "/send-back/" + u.Code + map[bool]string{true: "?order=" + order}[order != ""]
}
