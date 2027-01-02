package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// Order confirmation: what is known about a buyer, how risky an order is, and what happens with it.

const ordersMod = "robocall"

type orderSetup struct {
	Mid       int      `json:"risk_mid"`
	High      int      `json:"risk_high"`
	Across    bool     `json:"across_clients"`
	Twin      int      `json:"twin_hours"`
	Block     int      `json:"block_returns"`
	Words     int      `json:"min_words"`
	Number    bool     `json:"need_number"`
	Cities    []string `json:"cities"`
	Far       bool     `json:"far_cities"` // a city that is not on the list makes the address incomplete
	Digits    int      `json:"code_digits"`
	Minutes   int      `json:"code_minutes"`
	Tries     int      `json:"code_tries"`
	DayMax    int      `json:"code_day_max"`
	CodeText  string   `json:"code_text"`
	CodeLang  string   `json:"code_lang"`
	Caller    string   `json:"code_caller"`
	Template  *int64   `json:"code_template_id"`
	First     string   `json:"code_first"`
	Page      bool     `json:"page_on"`
	PageText  string   `json:"page_text"`
	PageAddr  bool     `json:"page_address"`
	PageStop  bool     `json:"page_cancel"`
	PageEmail bool     `json:"page_mail"`
}

const setupCols = "risk_mid,risk_high,across_clients,twin_hours,block_returns,min_words,need_number,cities,far_cities,code_digits,code_minutes,code_tries,code_day_max,code_text,code_lang,code_caller,code_template_id,code_first,page_on,page_text,page_address,page_cancel,page_mail"

func (u *orderSetup) all() []any {
	return []any{&u.Mid, &u.High, &u.Across, &u.Twin, &u.Block, &u.Words, &u.Number, &u.Cities, &u.Far, &u.Digits, &u.Minutes, &u.Tries, &u.DayMax, &u.CodeText, &u.CodeLang, &u.Caller, &u.Template, &u.First, &u.Page, &u.PageText, &u.PageAddr, &u.PageStop, &u.PageEmail}
}

// orderSetup are the settings of a company. The row is made when it is first needed.
func (s *Server) orderSetup(ctx context.Context, company int64) (*orderSetup, error) {
	u := &orderSetup{}
	err := s.DB.Sys.QueryRow(ctx, "SELECT "+setupCols+" FROM order_setup WHERE company_id=$1", company).Scan(u.all()...)
	if db.NotFound(err) {
		if _, err = s.DB.Sys.Exec(ctx, "INSERT INTO order_setup(company_id) VALUES($1) ON CONFLICT DO NOTHING", company); err == nil {
			err = s.DB.Sys.QueryRow(ctx, "SELECT "+setupCols+" FROM order_setup WHERE company_id=$1", company).Scan(u.all()...)
		}
	}
	return u, err
}

func (u *orderSetup) level(risk int) string {
	switch {
	case risk >= u.High:
		return "high"
	case risk >= u.Mid:
		return "medium"
	}
	return "low"
}

// lacks says what an address does not have. Nobody can check every address of the world, so the company chooses what it needs.
func (u *orderSetup) lacks(address, city string) []string {
	out := []string{}
	words := strings.FieldsFunc(address, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) })
	if len(words) == 0 {
		return []string{"address"}
	}
	town := strings.ToLower(city)
	if n := len(slices.DeleteFunc(slices.Clone(words), func(w string) bool { return strings.Contains(town, strings.ToLower(w)) && len(w) > 2 })); n < u.Words { // the city alone does not make it longer
		out = append(out, "words")
	}
	if u.Number && !strings.ContainsFunc(address, unicode.IsDigit) {
		out = append(out, "number")
	}
	same := map[string]bool{}
	for _, w := range words {
		same[strings.ToLower(w)] = true
	}
	if len(words) > 2 && len(same) == 1 { // "test test test"
		out = append(out, "sense")
	}
	if u.Far && len(u.Cities) > 0 {
		all := " " + strings.ToLower(strings.Join(words, " ")+" "+city) + " "
		if !slices.ContainsFunc(u.Cities, func(c string) bool { return strings.Contains(all, " "+strings.ToLower(strings.TrimSpace(c))+" ") }) {
			out = append(out, "city")
		}
	}
	return out
}

var orderStatus = []string{"pending", "calling", "confirmed", "cancelled", "change_requested", "agent", "no_answer", "failed", "review"}

func orderResources() {
	n := func(name, label string) Field { return f(name, label, "int").RO() }
	define(&Resource{Name: "orders", Label: "Orders", One: "order", Table: "orders", View: "orders.view", Edit: "orders.edit", NoCreate: true, Search: []string{"number", "customer_name", "phone", "external_id"}, Empty: "Orders appear here when a connected shop or the API sends them.",
		Extra: "t.items, t.last_call_id, t.variables, t.risk_why, t.twin_id, t.link, t.parent_id, (SELECT p.name FROM order_paths p WHERE p.id=t.path_id) AS path, (SELECT o.item FROM order_offers o WHERE o.id=t.offer_id) AS offer, (SELECT w.number FROM orders w WHERE w.id=t.twin_id) AS twin_number",
		Marks: map[string]string{"proven": "t.code_ok", "wants_person": "t.status IN ('review','agent','change_requested')"},
		Fields: []Field{f("number", "Order", "text").RO().L(), f("customer_name", "Buyer", "text").L(), f("phone", "Phone", "phone").RO().L(), f("amount", "Amount", "num").RO().L(), f("currency", "Currency", "text").RO(), f("risk", "Risk points", "int").RO(), f("level", "Risk", "enum").E("low", "medium", "high").X("coalesce((SELECT CASE WHEN t.risk>=u.risk_high THEN 'high' WHEN t.risk>=u.risk_mid THEN 'medium' END FROM order_setup u WHERE u.company_id=t.company_id),'low')").RO().L(), f("store_id", "Store", "ref").To("stores").RO().L(),
			f("status", "Status", "enum").E(orderStatus...).L(), f("attempts", "Tries", "int").RO().L(), f("next_attempt_at", "Next try", "ts").RO(), f("decided_at", "Decided", "ts").RO(), f("decided_by", "Decided by", "text").RO(), f("created_at", "Received", "ts").RO().L(),
			f("kind", "Call about", "enum").E("order", "undelivered").RO(), f("delivery", "Delivery", "enum").E("", "sent", "failed", "delivered", "returned").RO().L(), f("delivery_at", "Delivery changed", "ts").RO(), f("delivery_note", "Words of the courier", "text").RO(),
			f("address", "Address", "long"), f("city", "City", "text"), f("email", "Email", "email").RO(), f("note", "Note", "long"), f("address_ok", "Address is complete", "bool").RO(), f("address_lacks", "Missing in the address", "tags").RO(), f("old_address", "Address before", "text").RO(),
			f("path_id", "Path", "ref").To("order_paths").RO(), n("past_orders", "Orders before"), n("past_delivered", "Delivered before"), n("past_returned", "Came back before"), n("past_cancelled", "Cancelled before"), n("past_unanswered", "Not answered before"), n("day_orders", "Other orders in a day"),
			f("twin", "The same order twice", "bool").X("(t.twin_id IS NOT NULL)").RO(), f("blocked", "Blocked buyer", "bool").RO(), f("code_ok", "Phone number proven by a code", "bool").RO(), f("offer_state", "Offer", "enum").E("", "said", "taken", "declined").RO(), f("offer_amount", "Sold with the offer", "num").RO(), f("paid", "Paid", "num").RO(),
			f("hour", "Hour of the order", "int").X("extract(hour FROM t.created_at AT TIME ZONE company_zone(t.company_id))::int").RO(), f("products", "Products", "text").X("(SELECT string_agg(i->>'name',', ') FROM jsonb_array_elements(CASE WHEN jsonb_typeof(t.items)='array' THEN t.items ELSE '[]' END) i)").RO(),
			f("pieces", "Number of pieces", "int").X("(SELECT sum(CASE WHEN jsonb_typeof(i->'qty')='number' THEN (i->>'qty')::numeric ELSE 1 END)::int FROM jsonb_array_elements(CASE WHEN jsonb_typeof(t.items)='array' THEN t.items ELSE '[]' END) i)").RO()},
		Before: func(h *hook) error {
			if h.str("status") != "" {
				h.Vals["decided_by"], h.Vals["decided_at"] = "agent", nil
				if _, err := h.Tx.Exec(h.R.Context(), "UPDATE orders SET by_user_id=CASE WHEN $2 THEN nullif($3::bigint,0) END WHERE id=$1", h.Row, h.str("status") == "confirmed", h.ID.User); err != nil { // who earns the commission
					return err
				}
				if st := h.str("status"); st == "confirmed" || st == "cancelled" {
					h.Vals["decided_at"] = time.Now().Format(time.RFC3339)
				}
			}
			if v, ok := h.Vals["address"].(string); ok { // the first address stays readable
				_, err := h.Tx.Exec(h.R.Context(), "UPDATE orders SET old_address=address WHERE id=$1 AND old_address='' AND address<>$2", h.Row, v)
				return err
			}
			return nil
		},
		After: func(h *hook) error { // a new address is looked at again
			if _, ok := h.Vals["address"]; !ok && h.Vals["city"] == nil {
				return nil
			}
			u, err := h.S.orderSetup(h.R.Context(), h.ID.Company)
			if err != nil {
				return err
			}
			var a, c string
			if err = h.Tx.QueryRow(h.R.Context(), "SELECT address,city FROM orders WHERE id=$1", h.Row).Scan(&a, &c); err != nil {
				return err
			}
			l := u.lacks(a, c)
			_, err = h.Tx.Exec(h.R.Context(), "UPDATE orders SET address_ok=$2,address_lacks=$3 WHERE id=$1", h.Row, len(l) == 0, l)
			return err
		},
		Done: func(h *hook) error {
			if h.str("status") != "" && h.S.OrderDecided != nil {
				h.S.OrderDecided(h.Row, "agent")
			}
			if _, ok := h.Vals["address"]; ok {
				go func() { defer safe.Catch(); h.S.orderChanged(h.Row, "address") }()
			}
			return nil
		}})

	conds := func(h *hook) error {
		v, ok := h.Vals["conds"].(string)
		if !ok {
			return nil
		}
		if _, _, err := h.S.orderFilter(json.RawMessage(v), "UTC", 1); err != nil {
			return err
		}
		return nil
	}
	cond := f("conds", "Which orders", "json").D([]any{})
	define(&Resource{Name: "risk_signs", Label: "Risk signs", One: "risk sign", Table: "risk_signs", Module: ordersMod, View: "orders.view", Edit: "orders.edit", Order: "t.position,t.id", Empty: "A sign gives points to an order. The points together are its risk, from 0 to 100.",
		Fields: []Field{f("name", "Name", "text").R().L().H("Your team reads this next to the order."), cond, f("points", "Points", "int").D(10).B(-100, 100).L().H("Below 0 for good signs, such as many parcels that were delivered."), f("active", "Counts", "bool").D(true).L(), f("position", "Position", "int").D(0)}, Before: conds})
	define(&Resource{Name: "order_paths", Label: "Order paths", One: "path", Table: "order_paths", Module: ordersMod, View: "orders.view", Edit: "orders.edit", Order: "t.position,t.id", Empty: "Without paths, every order is called with your default script.",
		Extra: "(SELECT count(*) FROM orders o WHERE o.path_id=t.id AND o.created_at>now()-interval '30 days') AS used",
		Fields: []Field{f("name", "Name", "text").R().L(), f("occasion", "For", "enum").E("new", "undelivered").D("new").L(), cond, f("act", "What happens", "enum").E("call", "confirm", "review", "cancel").D("call").L(), f("script_id", "Call script", "ref").To("robocall_templates").When("act=call").H("Empty: the script of the shop, or your default script."),
			f("ask_address", "Ask for the address in the call", "enum").E("bad", "always", "never").D("bad").When("occasion=new"), f("offers", "Make an offer after the confirmation", "bool").D(true).When("occasion=new"), f("pay_now", "Offer to pay now on the order page", "bool").D(false).When("occasion=new"), f("pay_off", "Discount for paying now (%)", "num").D(0).B(0, 90).When("pay_now=true"),
			f("active", "On", "bool").D(true).L(), f("position", "Position", "int").D(0)}, Before: conds})
	define(&Resource{Name: "order_offers", Label: "Offers", One: "offer", Table: "order_offers", Module: ordersMod, View: "orders.view", Edit: "orders.edit", Order: "t.position,t.id", Search: []string{"name", "item"}, Empty: "After a customer confirms, the call can offer one more thing. One key adds it to the order.",
		Extra: "(SELECT json_build_object('said',count(*) FILTER (WHERE o.offer_state<>''),'taken',count(*) FILTER (WHERE o.offer_state='taken'),'amount',coalesce(sum(o.offer_amount),0)::float8) FROM orders o WHERE o.offer_id=t.id AND o.created_at>now()-interval '30 days') AS result",
		Fields: []Field{f("name", "Name", "text").R().L(), cond, f("item", "Product", "text").R().L().H("This line is added to the order and to the shop."), f("sku", "SKU", "text"), f("price", "Price", "num").D(0).B(0, 1e9).L().H("In the currency of the order."), f("text", "What the customer hears", "long").R().H("For example: Add a leather belt for only {{offer_price}} {{currency}}. Press 1 to add it, or 2 for no."),
			f("yes_key", "Key for yes", "enum").E("1", "2", "3", "4", "5", "6", "7", "8", "9").D("1"), f("yes_text", "After yes", "text").H("Empty: “We have added it to your order.”"), f("lang", "Language", "text").H("Empty: the language of the call script."), f("active", "On", "bool").D(true).L(), f("position", "Position", "int").D(0)}, Before: conds})
	define(&Resource{Name: "blocked_buyers", Label: "Blocked buyers", One: "blocked buyer", Table: "blocked_buyers", Module: ordersMod, View: "orders.view", Edit: "orders.edit", Order: "t.created_at DESC", Search: []string{"phone", "name", "reason"}, Empty: "Orders of blocked buyers are not called. A person decides about them, or a path does.",
		Fields: []Field{f("phone", "Phone", "phone").R().O().L(), f("name", "Name", "text").L(), f("reason", "Reason", "text").L(), f("until", "Until", "date").L().H("Empty: for ever."), f("by_rule", "Blocked by a rule", "bool").RO().L(), f("created_at", "Since", "ts").RO().L()},
		Before: func(h *hook) error {
			if h.New {
				h.Vals["user_id"] = null(h.ID.User)
				p := NormPhone(h.str("phone"), h.S.countryOf(h.R.Context(), h.ID.Company))
				if len(p) < 7 || len(p) > 15 {
					return badField("phone", "Enter a full phone number.")
				}
				h.Vals["phone"] = p
			}
			return nil
		}})
	define(&Resource{Name: "order_codes", Label: "One-time codes", One: "code", Table: "order_codes", Module: ordersMod, View: "orders.view", Edit: "orders.edit", NoCreate: true, NoDelete: true, Order: "t.id DESC", Search: []string{"phone", "order_ref"}, Empty: "Your shop asks for a code with the API. We call the buyer and read it out.",
		Extra: "t.call_id",
		Fields: []Field{f("phone", "Phone", "phone").RO().L(), f("way", "Sent by", "enum").E("call", "whatsapp").RO().L(), f("status", "Status", "enum").E("sent", "right", "wrong", "expired", "failed").X("CASE WHEN t.status='sent' AND t.expires_at<now() THEN 'expired' ELSE t.status END").RO().L(), f("order_ref", "Order", "text").RO().L(), f("tries", "Tries", "int").RO().L(),
			f("problem", "Problem", "text").RO(), f("client_id", "Customer", "ref").To("clients").RO(), f("created_at", "Sent", "ts").RO().L(), f("right_at", "Entered", "ts").RO()}})
}

// orderFilter turns conditions into SQL on orders t. Nothing at all fits every order.
func (s *Server) orderFilter(raw json.RawMessage, zone string, from int) (string, []any, error) {
	l, err := parseConds(string(raw))
	if err != nil || len(l) == 0 {
		return "true", nil, err
	}
	args := []any{}
	arg := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(from+len(args)-1) }
	parts, err := resources["orders"].filter(l, nil, 0, zone, arg)
	if err != nil {
		return "", nil, err
	}
	if len(parts) == 0 {
		return "true", args, nil
	}
	return "coalesce(" + strings.Join(parts, " AND ") + ",false)", args, nil
}

type orderRule struct {
	ID     int64
	Name   string
	Conds  json.RawMessage
	Points int
}

// which says for each rule if it fits the order. A rule that cannot be read anymore does not count.
func (s *Server) which(ctx context.Context, tx pgx.Tx, order int64, zone string, l []orderRule) ([]bool, error) {
	if len(l) == 0 {
		return nil, nil
	}
	args, cols := []any{order}, []string{}
	for _, r := range l {
		sql, a, err := s.orderFilter(r.Conds, zone, len(args)+1)
		if err != nil {
			sql, a = "false", nil
		}
		args, cols = append(args, a...), append(cols, sql)
	}
	out := []bool{}
	return out, tx.QueryRow(ctx, "SELECT ARRAY["+strings.Join(cols, ",")+"] FROM orders t WHERE t.id=$1", args...).Scan(&out)
}

func rulesOf(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]orderRule, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[orderRule])
}

type verdict struct {
	Risk int      `json:"risk"`
	Why  []M      `json:"why"`
	Path string   `json:"path"`
	Act  string   `json:"act"`
	Lack []string `json:"address_lacks"`
}

// judge looks at a new order: the history of the phone number, the address, the signs, and then the path.
func (s *Server) judge(ctx context.Context, tx pgx.Tx, company, order int64) (*verdict, error) {
	u, err := s.orderSetup(ctx, company)
	if err != nil {
		return nil, err
	}
	zone := s.zone(ctx, company)
	var address, city, kind string
	var blocked bool
	err = tx.QueryRow(ctx, `UPDATE orders o SET past_orders=h.n,past_delivered=h.delivered,past_returned=h.returned,past_cancelled=h.cancelled,past_unanswered=h.unanswered,day_orders=h.day,
		blocked=EXISTS(SELECT 1 FROM blocked_buyers b WHERE b.phone=o.phone AND (b.until IS NULL OR b.until>=(now() AT TIME ZONE $3)::date)),
		code_ok=EXISTS(SELECT 1 FROM order_codes c WHERE c.phone=o.phone AND c.client_id IS NOT DISTINCT FROM o.client_id AND c.status='right' AND c.right_at>now()-interval '1 day'),
		twin_id=(SELECT x.id FROM orders x WHERE x.phone=o.phone AND x.client_id IS NOT DISTINCT FROM o.client_id AND x.id<o.id AND x.kind='order' AND $4>0 AND x.created_at>o.created_at-make_interval(hours=>$4) AND x.status<>'cancelled' AND x.amount=o.amount AND x.currency=o.currency ORDER BY x.id DESC LIMIT 1)
		FROM (SELECT count(x.id) AS n,count(*) FILTER (WHERE x.delivery='delivered') AS delivered,count(*) FILTER (WHERE x.delivery='returned') AS returned,count(*) FILTER (WHERE x.status='cancelled') AS cancelled,count(*) FILTER (WHERE x.status='no_answer') AS unanswered,
			count(*) FILTER (WHERE x.created_at>y.created_at-interval '1 day') AS day
			FROM orders y LEFT JOIN orders x ON x.phone=y.phone AND x.id<y.id AND x.kind='order' AND x.external_id NOT LIKE 'test-%' AND ($2 OR x.client_id IS NOT DISTINCT FROM y.client_id) WHERE y.id=$1) h
		WHERE o.id=$1 RETURNING o.address,o.city,o.kind,o.blocked`, order, u.Across, zone, u.Twin).Scan(&address, &city, &kind, &blocked)
	if err != nil {
		return nil, err
	}
	v := &verdict{Why: []M{}, Act: "call", Lack: u.lacks(address, city)}
	if _, err = tx.Exec(ctx, "UPDATE orders SET address_ok=$2,address_lacks=$3 WHERE id=$1", order, len(v.Lack) == 0, v.Lack); err != nil {
		return nil, err
	}
	signs, err := rulesOf(ctx, tx, "SELECT id,name,conds,points FROM risk_signs WHERE active ORDER BY position,id LIMIT 100")
	if err != nil {
		return nil, err
	}
	fit, err := s.which(ctx, tx, order, zone, signs)
	if err != nil {
		return nil, err
	}
	for i, r := range signs {
		if fit[i] {
			v.Risk += r.Points
			v.Why = append(v.Why, M{"name": r.Name, "points": r.Points})
		}
	}
	v.Risk = max(0, min(100, v.Risk))
	why, _ := json.Marshal(v.Why)
	if _, err = tx.Exec(ctx, "UPDATE orders SET risk=$2,risk_why=$3 WHERE id=$1", order, v.Risk, why); err != nil {
		return nil, err
	}
	paths, err := rulesOf(ctx, tx, "SELECT id,name,conds,0 FROM order_paths WHERE active AND occasion=$1 ORDER BY position,id LIMIT 100", map[bool]string{true: "undelivered", false: "new"}[kind == "undelivered"])
	if err != nil {
		return nil, err
	}
	if fit, err = s.which(ctx, tx, order, zone, paths); err != nil {
		return nil, err
	}
	offers := true
	if i := slices.Index(fit, true); i >= 0 {
		v.Path = paths[i].Name
		if err = tx.QueryRow(ctx, "UPDATE orders o SET path_id=p.id,template_id=coalesce(o.template_id,p.script_id) FROM order_paths p WHERE o.id=$1 AND p.id=$2 RETURNING p.act,p.offers", order, paths[i].ID).Scan(&v.Act, &offers); err != nil {
			return nil, err
		}
	} else if blocked || kind == "undelivered" {
		v.Act = "review"
	}
	if offers && kind == "order" && v.Act == "call" {
		l, err := rulesOf(ctx, tx, "SELECT id,name,conds,0 FROM order_offers WHERE active ORDER BY position,id LIMIT 100")
		if err != nil {
			return nil, err
		}
		if fit, err = s.which(ctx, tx, order, zone, l); err != nil {
			return nil, err
		}
		if i := slices.Index(fit, true); i >= 0 {
			_, err = tx.Exec(ctx, "UPDATE orders SET offer_id=$2 WHERE id=$1", order, l[i].ID)
		}
		if err != nil {
			return nil, err
		}
	}
	if st := map[string]string{"confirm": "confirmed", "cancel": "cancelled", "review": "review"}[v.Act]; st != "" {
		_, err = tx.Exec(ctx, "UPDATE orders SET status=$2,decided_by='rule',decided_at=CASE WHEN $2<>'review' THEN now() END WHERE id=$1", order, st)
	}
	return v, err
}

// judged does what the path said, after the order is stored.
func (s *Server) judged(company, order int64, v *verdict) {
	if v.Act != "call" {
		s.orderDone(order, "rule")
		return
	}
	// Some companies ask on WhatsApp first, and call only who does not answer there.
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	var tpl int64
	var mins int
	var o orderShort
	if s.DB.Sys.QueryRow(ctx, "SELECT t.wa_template_id,t.wa_first_minutes FROM orders o JOIN robocall_templates t ON t.id=order_script(o.company_id,o.template_id,o.store_id,o.client_id) WHERE o.id=$1 AND t.wa_first_minutes>0 AND t.wa_template_id IS NOT NULL AND o.status='pending'", order).Scan(&tpl, &mins) != nil {
		return
	}
	if err := s.shortOrder(ctx, order, &o); err != nil {
		return
	}
	if err := s.sendOrderTemplate(ctx, company, tpl, order, o.Phone, s.orderVars(&o)); err != nil {
		slog.Info("WhatsApp before the call", "order", order, "err", err) // then the call comes at once
		return
	}
	s.DB.Sys.Exec(ctx, "UPDATE orders SET asked_at=now(),next_attempt_at=greatest(next_attempt_at,now()+make_interval(mins=>$2)) WHERE id=$1 AND status='pending' AND attempts=0", order, mins)
}

type orderShort struct {
	ID, Company, Client                                             int64
	Ext, Number, Name, Phone, Currency, Status, Address, City, Link string
	Email, Kind, Offer                                              string
	Amount, Paid                                                    float64
	Path, Contact, Parent                                           *int64
	Items                                                           []OrderItem
	Created                                                         time.Time
}

func (s *Server) shortOrder(ctx context.Context, id int64, o *orderShort) error {
	return s.DB.Sys.QueryRow(ctx, "SELECT id,company_id,coalesce(client_id,0),external_id,number,customer_name,phone,currency,status,address,city,coalesce(link,''),email,kind,offer_state,amount::float8,paid::float8,path_id,contact_id,parent_id,items,created_at FROM orders WHERE id=$1", id).
		Scan(&o.ID, &o.Company, &o.Client, &o.Ext, &o.Number, &o.Name, &o.Phone, &o.Currency, &o.Status, &o.Address, &o.City, &o.Link, &o.Email, &o.Kind, &o.Offer, &o.Amount, &o.Paid, &o.Path, &o.Contact, &o.Parent, &o.Items, &o.Created)
}

func (s *Server) orderURL(company int64, link string) string { return s.site(company) + "/o/" + link }

// orderVars fill {{1}} to {{4}} of a WhatsApp template: name, number, amount and the page of the order.
func (s *Server) orderVars(o *orderShort) []string {
	return []string{o.Name, o.Number, strings.TrimSpace(o.Currency + " " + strconv.FormatFloat(o.Amount, 'f', -1, 64)), s.orderURL(o.Company, o.Link)}
}

// OrderNote keeps what a customer said in the call beside yes or no.
func (s *Server) OrderNote(ctx context.Context, order int64, what, value string) error {
	switch what {
	case "address":
		value = cutRunes(strings.TrimSpace(value), 500)
		if value == "" {
			return nil
		}
		return s.newAddress(ctx, order, value, "")
	case "address_said": // nobody has checked it
		text := "The buyer said a new address in the call. Listen to the recording and write it in."
		if value != "" {
			text = "The buyer said a new address in the call: “" + cutRunes(value, 500) + "”. Listen to the recording before you write it in."
		}
		_, err := s.DB.Sys.Exec(ctx, "UPDATE orders SET note=trim(both E'\n' from note||E'\n'||$2) WHERE id=$1", order, text)
		return err
	case "offer_said", "offer_declined":
		_, err := s.DB.Sys.Exec(ctx, "UPDATE orders SET offer_state=$2 WHERE id=$1 AND offer_state<>'taken'", order, strings.TrimPrefix(what, "offer_"))
		return err
	case "offer_taken":
		return s.takeOffer(ctx, order)
	case "link":
		var o orderShort
		var tpl int64
		if err := s.shortOrder(ctx, order, &o); err != nil {
			return err
		}
		if s.DB.Sys.QueryRow(ctx, "SELECT coalesce(wa_template_id,0) FROM robocall_templates t WHERE t.id=order_script($1,(SELECT template_id FROM orders WHERE id=$2),(SELECT store_id FROM orders WHERE id=$2),nullif($3,0))", o.Company, order, o.Client).Scan(&tpl); tpl != 0 {
			return s.sendOrderTemplate(ctx, o.Company, tpl, order, o.Phone, s.orderVars(&o))
		}
		return s.orderMail(ctx, &o)
	}
	return nil
}

func (s *Server) newAddress(ctx context.Context, order int64, address, city string) error {
	var company int64
	var was, town string
	if err := s.DB.Sys.QueryRow(ctx, "SELECT company_id,address,city FROM orders WHERE id=$1", order).Scan(&company, &was, &town); err != nil {
		return err
	}
	u, err := s.orderSetup(ctx, company)
	if err != nil {
		return err
	}
	city = first(city, town)
	l := u.lacks(address, city)
	_, err = s.DB.Sys.Exec(ctx, "UPDATE orders SET old_address=CASE WHEN old_address='' THEN address ELSE old_address END,address=$2,city=$3,address_ok=$4,address_lacks=$5 WHERE id=$1", order, address, city, len(l) == 0, l)
	if err == nil {
		go func() { defer safe.Catch(); s.orderChanged(order, "address") }()
	}
	return err
}

// takeOffer adds the product of the offer to the order, once.
func (s *Server) takeOffer(ctx context.Context, order int64) error {
	t, err := s.DB.Sys.Exec(ctx, `UPDATE orders o SET offer_state='taken',offer_amount=f.price,amount=o.amount+f.price,items=o.items||jsonb_build_array(jsonb_build_object('name',f.item,'qty',1,'price',f.price))
		FROM order_offers f WHERE o.id=$1 AND f.id=o.offer_id AND o.offer_state<>'taken'`, order)
	if err == nil && t.RowsAffected() > 0 {
		go func() { defer safe.Catch(); s.orderChanged(order, "offer") }()
	}
	return err
}

// orderChanged tells the shop and the webhooks about a new address or one more product.
func (s *Server) orderChanged(order int64, what string) {
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Minute)
	defer stop()
	var o orderShort
	if s.shortOrder(ctx, order, &o) != nil {
		return
	}
	s.Hub.ToPerm(o.Company, "orders.view", "order", M{"id": order, "status": o.Status})
	s.Emit(o.Company, "order.changed", M{"id": o.Ext, "order_id": order, "number": o.Number, "what": what, "amount": o.Amount, "currency": o.Currency, "address": o.Address, "city": o.City, "items": o.Items, "client_id": o.Client, "contact_id": deref(o.Contact)})
	var platform, base, creds string
	var back bool
	var store int64
	if s.DB.Sys.QueryRow(ctx, "SELECT s.id,s.platform,s.base_url,s.credentials_enc,s.write_back FROM orders o JOIN stores s ON s.id=o.store_id WHERE o.id=$1", order).Scan(&store, &platform, &base, &creds, &back) != nil || !back || creds == "" || base == "" {
		return
	}
	cred, err := s.Box.Open(creds)
	if err == nil {
		var item, sku string
		var price float64
		if what == "offer" {
			if err = s.DB.Sys.QueryRow(ctx, "SELECT f.item,f.sku,f.price::float8 FROM orders o JOIN order_offers f ON f.id=o.offer_id WHERE o.id=$1", order).Scan(&item, &sku, &price); err != nil {
				return
			}
		}
		switch {
		case platform == "shopify" && what == "offer":
			err = s.shopifyAdd(ctx, base, cred, o.Ext, item, price, o.Currency)
		case platform == "shopify":
			err = s.shopifyAddress(ctx, base, cred, o.Ext, o.Address, o.City)
		case platform == "woocommerce" && what == "offer":
			err = s.wooPut(ctx, base, cred, o.Ext, M{"fee_lines": []M{{"name": strings.TrimSpace(item + " " + sku), "total": strconv.FormatFloat(price, 'f', 2, 64)}}})
		case platform == "woocommerce":
			a := M{"address_1": o.Address, "address_2": ""}
			if o.City != "" {
				a["city"] = o.City
			}
			err = s.wooPut(ctx, base, cred, o.Ext, M{"shipping": a})
		case platform == "magento":
			var x *shop
			if x, err = s.storeOf(ctx, store); err == nil && what == "offer" { // Magento cannot add a product to an order that exists
				err = magento{shopCall{s, x}}.note(ctx, o.Ext, "The customer also wants: "+strings.TrimSpace(item+" "+sku)+", "+cash(price, o.Currency)+". Please add it.")
			} else if err == nil {
				err = magento{shopCall{s, x}}.address(ctx, o.Ext, o.Address, o.City)
			}
		case platform == "daraz":
			err = errors.New("Daraz does not allow changes of an order from outside. Change it in the Seller Center")
		}
	}
	if err != nil {
		slog.Warn("shop change", "order", order, "err", err)
		s.Hub.ToPerm(o.Company, "orders.edit", "notice", M{"text": "Order " + o.Number + " could not be changed in the shop: " + err.Error(), "kind": "error"})
	}
}

// orderMail sends the page of the order by email.
func (s *Server) orderMail(ctx context.Context, o *orderShort) error {
	if o.Email == "" {
		return errors.New("the order has no email address")
	}
	var shop string
	s.DB.Sys.QueryRow(ctx, "SELECT coalesce(k.name,s.name,c.name) FROM orders o JOIN companies c ON c.id=o.company_id LEFT JOIN stores s ON s.id=o.store_id LEFT JOIN clients k ON k.id=o.client_id WHERE o.id=$1", o.ID).Scan(&shop)
	return s.mail(ctx, outMail{Company: o.Company, Kind: "order", To: o.Email, Subject: "Please confirm your order " + o.Number, FromName: shop,
		Text: "Hello " + o.Name + ",\n\nplease look at your order " + o.Number + " from " + shop + " and tell us if everything is right. We send it when you have confirmed.", Button: "Look at my order", Link: s.orderURL(o.Company, o.Link), Once: fmt.Sprintf("order-%d-%s", o.ID, o.Status), Contact: deref(o.Contact)})
}

// ── delivery ──

var deliveryWords = map[string]string{"sent": "sent", "shipped": "sent", "out": "sent", "on_way": "sent", "booked": "sent", "failed": "failed", "undelivered": "failed", "attempted": "failed", "delivered": "delivered", "done": "delivered", "completed": "delivered", "returned": "returned", "return": "returned", "rto": "returned", "refused": "returned"}

// delivered notes what became of the parcel. This is where the history of a buyer comes from.
func (s *Server) delivered(ctx context.Context, company, order int64, state, note string) (bool, error) {
	return s.deliveredBy(ctx, company, order, state, note, false)
}

// deliveredBy knows if a parcel brought the news. Then its delivery problem is open already.
func (s *Server) deliveredBy(ctx context.Context, company, order int64, state, note string, parcel bool) (bool, error) {
	var phone, name, kind string
	var client int64
	tag, err := s.DB.Sys.Exec(ctx, "UPDATE orders SET delivery=$3,delivery_at=now(),delivery_note=$4 WHERE id=$1 AND company_id=$2 AND kind='order' AND (delivery<>$3 OR $3='failed' AND delivery_note<>$4)", order, company, state, cutRunes(note, 300))
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	if err = s.DB.Sys.QueryRow(ctx, "SELECT phone,customer_name,kind,coalesce(client_id,0) FROM orders WHERE id=$1", order).Scan(&phone, &name, &kind, &client); err != nil {
		return false, err
	}
	s.Hub.ToPerm(company, "orders.view", "order", M{"id": order})
	if state == "delivered" || state == "returned" {
		s.closeCase(ctx, 0, order, state)
	}
	s.DB.Sys.Exec(ctx, "UPDATE orders SET status='cancelled',decided_at=now(),decided_by='rule' WHERE parent_id=$1 AND status IN ('pending','review') AND $2<>'failed'", order, state) // the question is answered
	switch state {
	case "returned":
		u, err := s.orderSetup(ctx, company)
		if err == nil && u.Block > 0 {
			_, err = s.DB.Sys.Exec(ctx, `INSERT INTO blocked_buyers(company_id,phone,name,reason,by_rule) SELECT $1,$2,$3,n||' parcels came back',true FROM (SELECT count(*) AS n FROM orders WHERE company_id=$1 AND phone=$2 AND delivery='returned') x WHERE n>=$4 ON CONFLICT DO NOTHING`, company, phone, name, u.Block)
		}
		return true, err
	case "failed":
		if u, err := s.caseSetup(ctx, company); err == nil && u.On { // the settings of the delivery problems say when to call
			if !parcel {
				s.openCase(ctx, company, nil, order, note)
			}
			return true, nil
		}
		return true, s.askAgain(ctx, company, order)
	}
	return true, nil
}

// againOrder makes the question about a parcel that could not be handed over. It is called like an order.
func againOrder(ctx context.Context, tx pgx.Tx, order int64) (id int64, err error) {
	err = tx.QueryRow(ctx, `INSERT INTO orders(company_id,store_id,client_id,contact_id,parent_id,kind,external_id,number,customer_name,phone,amount,currency,items,address,city,email,variables,callback_url,link,delivery,delivery_note)
		SELECT company_id,store_id,client_id,contact_id,id,'undelivered',external_id||' (parcel '||(SELECT count(*)+1 FROM orders WHERE parent_id=$1)||')',number,customer_name,phone,amount,currency,items,address,city,email,variables||jsonb_build_object('courier_said',delivery_note),callback_url,$2,'failed',delivery_note FROM orders WHERE id=$1 RETURNING id`, order, shortCode()+shortCode()).Scan(&id)
	return
}

// askAgain calls a buyer whose parcel could not be handed over, when a path says so.
func (s *Server) askAgain(ctx context.Context, company, order int64) error {
	var v *verdict
	var id int64
	err := s.DB.Tenant(ctx, company, func(tx pgx.Tx) error {
		var any bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM order_paths WHERE active AND occasion='undelivered') AND NOT EXISTS(SELECT 1 FROM orders WHERE parent_id=$1 AND status IN ('pending','calling','review'))", order).Scan(&any); err != nil || !any {
			return err
		}
		var err error
		if id, err = againOrder(ctx, tx, order); err != nil {
			return err
		}
		v, err = s.judge(ctx, tx, company, id)
		return err
	})
	if err == nil && v != nil {
		go func() { defer safe.Catch(); s.judged(company, id, v) }()
	}
	return err
}

// orderByNumber finds an order by our own ID, by the ID of the shop or by its number.
func (s *Server) orderByNumber(ctx context.Context, company, client int64, ref string) (id int64, err error) {
	err = s.DB.Sys.QueryRow(ctx, "SELECT id FROM orders WHERE company_id=$1 AND kind='order' AND ($3::bigint=0 OR client_id=$3) AND (external_id=$2 OR number=$2 OR number=ltrim($2,'#')) ORDER BY external_id=$2 DESC,id DESC LIMIT 1", company, strings.TrimSpace(ref), client).Scan(&id)
	return
}

// parcelOrder brings the news of a courier to the order. Chat orders have their own link to it.
func (s *Server) parcelOrder(ctx context.Context, p *parcel) {
	state := deliveryWords[p.State]
	if state == "" {
		return
	}
	var id int64
	if p.Order != nil {
		s.DB.Sys.QueryRow(ctx, "SELECT coalesce(robo_id,0) FROM chat_orders WHERE id=$1", *p.Order).Scan(&id)
	}
	if id == 0 && p.OrderNo != "" {
		id, _ = s.orderByNumber(ctx, p.Company, 0, p.OrderNo)
	}
	if id != 0 {
		if _, err := s.deliveredBy(ctx, p.Company, id, state, p.Words, true); err != nil {
			slog.Warn("delivery of an order", "order", id, "err", err)
		}
	}
}

// deliveryImport reads the list of a courier: which parcels arrived and which came back.
func (s *Server) deliveryImport(r *http.Request, id *Ident) (any, error) {
	var in struct {
		CSV   string            `json:"csv"`
		Map   map[string]string `json:"map"`
		State string            `json:"state"`
	}
	if err := bigBody(r, &in); err != nil {
		return nil, err
	}
	if in.Map["number"] == "" && in.Map["phone"] == "" {
		return nil, badField("map", "Choose the column with the order number or the phone number.")
	}
	if in.State = deliveryWords[in.State]; in.State == "" && in.Map["state"] == "" {
		return nil, badField("state", "Say what the file is about: delivered or returned.")
	}
	ctx, country := r.Context(), s.countryOf(r.Context(), id.Company)
	added, missing, unclear, row := 0, 0, 0, 0
	err := readCSV(in.CSV, func(get func(string) string, _ map[string]string) error {
		if row++; row > 20000 {
			return badField("csv", "At most 20,000 lines at once.")
		}
		g := func(k string) string {
			if in.Map[k] == "" {
				return ""
			}
			return strings.TrimSpace(get(in.Map[k]))
		}
		state := in.State
		if w := strings.ToLower(g("state")); w != "" {
			state = deliveryWords[strings.ReplaceAll(w, " ", "_")]
			for _, k := range []string{"return", "rto", "refus", "undeliver", "not deliver", "fail", "deliver", "transit", "out for"} {
				if state == "" && strings.Contains(w, k) {
					state = map[string]string{"return": "returned", "rto": "returned", "refus": "returned", "undeliver": "failed", "not deliver": "failed", "fail": "failed", "deliver": "delivered", "transit": "sent", "out for": "sent"}[k]
				}
			}
		}
		if state == "" {
			unclear++
			return nil
		}
		var order int64
		if n := g("number"); n != "" {
			order, _ = s.orderByNumber(ctx, id.Company, 0, n)
		}
		if p := NormPhone(g("phone"), country); order == 0 && g("number") == "" && len(p) >= 7 {
			s.DB.Sys.QueryRow(ctx, "SELECT id FROM orders WHERE company_id=$1 AND phone=$2 AND kind='order' ORDER BY delivery='' DESC,id DESC LIMIT 1", id.Company, p).Scan(&order)
		}
		if order == 0 {
			missing++
			return nil
		}
		if _, err := s.delivered(ctx, id.Company, order, state, g("note")); err != nil {
			return err
		}
		added++
		return nil
	})
	if err == nil {
		s.audit(r, id, "imported", "deliveries", "", M{"added": added})
	}
	problems := []string{}
	if missing > 0 {
		problems = append(problems, fmt.Sprintf("%d %s no order here.", missing, map[bool]string{true: "line has", false: "lines have"}[missing == 1]))
	}
	if unclear > 0 {
		problems = append(problems, fmt.Sprintf("%d %s not clear: we know delivered, returned, failed and on the way.", unclear, map[bool]string{true: "line is", false: "lines are"}[unclear == 1]))
	}
	return M{"added": added, "missing": missing, "unclear": unclear, "problems": problems}, err
}

// ── buyers ──

const buyerSQL = `SELECT o.phone,(array_agg(o.customer_name ORDER BY o.id DESC))[1] AS name,(array_agg(o.city ORDER BY o.id DESC))[1] AS city,count(*)::int AS orders,count(*) FILTER (WHERE o.status='confirmed')::int AS confirmed,count(*) FILTER (WHERE o.status='cancelled')::int AS cancelled,
	count(*) FILTER (WHERE o.status='no_answer')::int AS no_answer,count(*) FILTER (WHERE o.delivery='delivered')::int AS delivered,count(*) FILTER (WHERE o.delivery='returned')::int AS returned,
	coalesce(sum(o.amount) FILTER (WHERE o.delivery='delivered'),0)::float8 AS bought,coalesce(sum(o.amount) FILTER (WHERE o.delivery='returned'),0)::float8 AS lost,(array_agg(o.currency ORDER BY o.id DESC))[1] AS currency,max(o.created_at) AS last_at,(array_agg(o.risk ORDER BY o.id DESC))[1] AS risk
	FROM orders o WHERE o.kind='order' AND o.external_id NOT LIKE 'test-%'`

func (s *Server) buyers(r *http.Request, id *Ident) (any, error) {
	q := r.URL.Query()
	page, size := max(1, min(100000, atoi(q.Get("page")))), max(1, min(200, atoi(first(q.Get("size"), "50"))))
	show := map[string]string{"": "true", "returned": "y.returned>0", "loyal": "y.delivered>1 AND y.returned=0", "blocked": "b.id IS NOT NULL", "unanswered": "y.no_answer>0"}[q.Get("show")]
	order := map[string]string{"": "y.last_at DESC", "last_at": "y.last_at DESC", "orders": "y.orders DESC,y.last_at DESC", "returned": "y.returned DESC,y.last_at DESC", "lost": "y.lost DESC", "bought": "y.bought DESC", "delivered": "y.delivered DESC,y.last_at DESC"}[q.Get("sort")]
	if show == "" || order == "" {
		return nil, bad("This list does not exist.")
	}
	out := M{}
	return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
		from := "(" + buyerSQL + " AND ($1='' OR o.phone LIKE '%'||regexp_replace(ltrim($1,'+0'),'[^0-9]','','g')||'%' AND $1~'[0-9]' OR o.customer_name ILIKE '%'||$1||'%') GROUP BY o.phone) y LEFT JOIN blocked_buyers b ON b.phone=y.phone AND (b.until IS NULL OR b.until>=company_day(b.company_id)) WHERE " + show
		text := strings.NewReplacer("%", "", "_", "").Replace(q.Get("q"))
		if out["rows"], err = db.List(r.Context(), tx, "SELECT y.*,b.id AS blocked_id,b.reason,b.until FROM "+from+" ORDER BY "+order+",y.phone LIMIT $2 OFFSET $3", text, size, (page-1)*size); err != nil {
			return
		}
		var n int
		err = tx.QueryRow(r.Context(), "SELECT count(*) FROM "+from, text).Scan(&n)
		out["total"] = n
		return
	})
}

func (s *Server) buyer(r *http.Request, id *Ident) (any, error) {
	out, phone := M{}, r.PathValue("phone")
	return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if out["buyer"], err = db.One(r.Context(), tx, "SELECT y.*,b.id AS blocked_id,b.reason,b.until,b.by_rule,b.created_at AS blocked_at FROM ("+buyerSQL+" AND o.phone=$1 GROUP BY o.phone) y LEFT JOIN blocked_buyers b ON b.phone=y.phone AND (b.until IS NULL OR b.until>=company_day(b.company_id))", phone); err != nil {
			return
		}
		out["orders"], err = db.List(r.Context(), tx, "SELECT id,number,amount::float8,currency,status,delivery,risk,address,created_at FROM orders WHERE phone=$1 AND kind='order' ORDER BY id DESC LIMIT 100", phone)
		return
	})
}

// ── trying the rules ──

// orderTry judges an order that does not exist, or shows what the rules would have done with the last ones.
func (s *Server) orderTry(r *http.Request, id *Ident) (any, error) {
	var in struct {
		OrderIn
		Pieces int `json:"pieces"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	phone := NormPhone(in.Phone, s.countryOf(r.Context(), id.Company))
	if len(phone) < 7 || len(phone) > 15 {
		return nil, badField("phone", "Enter a full phone number.")
	}
	items, _ := json.Marshal([]OrderItem{{first(in.Number, "Test product"), max(1, in.Pieces), 0}})
	var v *verdict
	out := M{}
	undo := errors.New("only a test")
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		var n int64
		err := tx.QueryRow(r.Context(), "INSERT INTO orders(company_id,external_id,number,customer_name,phone,amount,currency,items,address,city) VALUES($1,$2,'test',$3,$4,$5,$6,$7,$8,$9) RETURNING id", id.Company, "try-"+shortCode(), first(in.Customer, phone), phone, in.Amount, in.Currency, items, in.Address, in.City).Scan(&n)
		if err == nil {
			v, err = s.judge(r.Context(), tx, id.Company, n)
		}
		if err == nil {
			out["order"], err = db.One(r.Context(), tx, "SELECT o.past_orders,o.past_delivered,o.past_returned,o.past_cancelled,o.past_unanswered,o.day_orders,o.twin_id IS NOT NULL AS twin,o.blocked,o.code_ok,(SELECT name FROM robocall_templates t WHERE t.id=order_script(o.company_id,o.template_id,o.store_id,o.client_id)) AS script,(SELECT item FROM order_offers f WHERE f.id=o.offer_id) AS offer FROM orders o WHERE o.id=$1", n)
		}
		if err == nil {
			err = undo
		}
		return err
	})
	if !errors.Is(err, undo) {
		return nil, err
	}
	u, err := s.orderSetup(r.Context(), id.Company)
	out["verdict"], out["level"] = v, u.level(v.Risk)
	return out, err
}

// pathState counts what the paths did, and what became of the orders by their risk.
func (s *Server) pathState(r *http.Request, id *Ident) (any, error) {
	u, err := s.orderSetup(r.Context(), id.Company)
	if err != nil {
		return nil, err
	}
	out := M{"risk_mid": u.Mid, "risk_high": u.High}
	return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out["paths"], err = db.List(r.Context(), tx, `SELECT coalesce(p.id,0) AS id,count(*)::int AS n,count(*) FILTER (WHERE o.status='confirmed')::int AS confirmed,count(*) FILTER (WHERE o.status='cancelled')::int AS cancelled,count(*) FILTER (WHERE o.status='review')::int AS review,
			count(*) FILTER (WHERE o.delivery='delivered')::int AS delivered,count(*) FILTER (WHERE o.delivery='returned')::int AS returned FROM orders o LEFT JOIN order_paths p ON p.id=o.path_id WHERE o.created_at>now()-interval '30 days' AND o.external_id NOT LIKE 'test-%' GROUP BY 1`)
		if err != nil {
			return
		}
		out["signs"], err = db.List(r.Context(), tx, `SELECT w->>'name' AS name,count(*)::int AS n,count(*) FILTER (WHERE o.delivery='delivered')::int AS delivered,count(*) FILTER (WHERE o.delivery='returned')::int AS returned FROM orders o,jsonb_array_elements(o.risk_why) w WHERE o.kind='order' AND o.created_at>now()-interval '90 days' GROUP BY 1`)
		return
	})
}

var codeWord = regexp.MustCompile(`\{\{\s*code\s*\}\}`)

func (s *Server) orderSetupSave(r *http.Request, id *Ident) (any, error) {
	u, err := s.orderSetup(r.Context(), id.Company)
	if err != nil {
		return nil, err
	}
	if err = body(r, u); err != nil {
		return nil, err
	}
	for _, c := range []struct {
		field     string
		v, lo, hi int
	}{{"risk_mid", u.Mid, 1, 100}, {"risk_high", u.High, 1, 100}, {"twin_hours", u.Twin, 0, 720}, {"block_returns", u.Block, 0, 100}, {"min_words", u.Words, 0, 30}, {"code_digits", u.Digits, 4, 8}, {"code_minutes", u.Minutes, 1, 60}, {"code_tries", u.Tries, 1, 10}, {"code_day_max", u.DayMax, 1, 50}} {
		if c.v < c.lo || c.v > c.hi {
			return nil, badField(c.field, fmt.Sprintf("Enter a number from %d to %d.", c.lo, c.hi))
		}
	}
	if u.High <= u.Mid {
		return nil, badField("risk_high", "High risk must begin above medium risk.")
	}
	if u.First != "call" && u.First != "whatsapp" {
		return nil, badField("code_first", "Choose call or WhatsApp.")
	}
	if u.CodeText != "" && !codeWord.MatchString(u.CodeText) {
		return nil, badField("code_text", "Write {{code}} where the code is read out.")
	}
	if len(u.CodeText) > 500 || len(u.PageText) > 1000 || len(u.Cities) > 2000 {
		return nil, bad("One of the texts is too long.")
	}
	if u.Cities == nil {
		u.Cities = []string{}
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		if u.Template != nil {
			var ok bool
			if tx.QueryRow(r.Context(), "SELECT true FROM wa_templates WHERE id=$1", *u.Template).Scan(&ok); !ok {
				return badField("code_template_id", "This template does not exist.")
			}
		}
		cols := strings.Split(setupCols, ",")
		set, args := []string{}, []any{id.Company}
		for i, c := range cols {
			set, args = append(set, c+"=$"+strconv.Itoa(i+2)), append(args, u.all()[i])
		}
		_, err := tx.Exec(r.Context(), "UPDATE order_setup SET "+strings.Join(set, ",")+" WHERE company_id=$1", args...)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "order_setup", "", nil)
	return u, nil
}

// sameSum compares two amounts of money.
func sameSum(a, b float64) bool { return math.Abs(a-b) < 0.005 }

func (s *Server) orderRoutes() {
	h := s.handle
	h("GET /api/order-setup", "orders.view", func(r *http.Request, id *Ident) (any, error) { return s.orderSetup(r.Context(), id.Company) })
	h("PUT /api/order-setup", "orders.edit", s.orderSetupSave)
	h("GET /api/order-paths/state", "orders.view", s.pathState)
	h("POST /api/order-paths/try", "orders.view", s.orderTry)
	h("POST /api/risk-signs/usual", "orders.edit", func(r *http.Request, id *Ident) (any, error) {
		return nil, s.tenant(r, id, func(tx pgx.Tx) error {
			var n int
			if err := tx.QueryRow(r.Context(), "SELECT count(*) FROM risk_signs").Scan(&n); err != nil || n > 0 {
				return first2(err, conflict("You have signs already."))
			}
			_, err := tx.Exec(r.Context(), "SELECT usual_signs($1)", id.Company)
			return err
		})
	})
	h("GET /api/buyers", "orders.view", s.buyers)
	h("GET /api/buyers/{phone}", "orders.view", s.buyer)
	h("POST /api/buyers/import", "orders.edit", s.deliveryImport)
	h("POST /api/orders/{id}/delivery", "orders.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct{ State, Note string }
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if deliveryWords[in.State] == "" {
			return nil, badField("state", "Choose sent, failed, delivered or returned.")
		}
		if s.DB.Sys.QueryRow(r.Context(), "SELECT id FROM orders WHERE id=$1 AND company_id=$2 AND kind='order'", n, id.Company).Scan(&n) != nil {
			return nil, notFound()
		}
		s.audit(r, id, "delivery", "orders", n, M{"state": in.State})
		_, err = s.delivered(r.Context(), id.Company, n, deliveryWords[in.State], in.Note)
		return nil, err
	})
	h("POST /api/orders/{id}/call", "orders.edit", func(r *http.Request, id *Ident) (any, error) { // from "a person decides" to the call
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return nil, s.tenant(r, id, func(tx pgx.Tx) error {
			t, err := tx.Exec(r.Context(), "UPDATE orders SET status='pending',next_attempt_at=now(),decided_by='',decided_at=NULL WHERE id=$1 AND status='review'", n)
			if err == nil && t.RowsAffected() == 0 {
				err = conflict("This order does not wait for a decision any more.")
			}
			return err
		})
	})
	s.codeRoutes()
	s.orderPageRoutes()
}
