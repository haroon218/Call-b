package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/jackc/pgx/v5"
)

// What customers can do in a chat: order, book, leave their details, or anything else a company sets up in the panel.
// A chat fills a draft, the customer confirms a summary, and only the server turns that into an order, exactly once.

var orderStates = []string{"new", "accepted", "sent", "done", "cancelled"}

type serviceField struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Kind     string   `json:"kind"`
	Required bool     `json:"required"`
	Options  []string `json:"options"`
	Help     string   `json:"help"`
	If       string   `json:"if_key,omitempty"` // asked only when an earlier question has this answer
	Is       string   `json:"if_is,omitempty"`
}

func (x *serviceField) asked(data map[string]string) bool {
	return x.If == "" || strings.EqualFold(data[x.If], x.Is)
}

var fieldKinds = []string{"text", "number", "phone", "email", "date", "time", "choice", "yesno"}

// these keys mean something: shops, contacts and bookings use them.
var knownKeys = []string{"name", "phone", "email", "address", "city", "note", "payment", "day", "time"}

func serviceResources() {
	define(&Resource{Name: "chat_services", Module: sellMod, Label: "Chat services", One: "chat service", Table: "chat_services", View: "inbox.view", Edit: "meta.edit", Order: "t.name", Empty: "Say what customers can do in a chat: order, book a time, ask for a call.",
		Extra: "(SELECT count(*) FROM chat_orders o WHERE o.service_id=t.id AND o.created_at>now()-interval '30 days') AS done_30d,(SELECT count(*) FROM chat_drafts d WHERE d.service_id=t.id) AS open,(SELECT array_agg(g.name ORDER BY g.name) FROM ai_agents g WHERE t.id=ANY(g.service_ids)) AS agents",
		Fields: []Field{f("name", "Name", "text").R().L(), f("kind", "Kind", "enum").E("order", "booking", "lead", "request").R().O().L(), f("enabled", "On", "bool").D(true).L(), f("about", "When to use it", "long"), f("fields", "What to ask for", "json").D([]any{}), f("shop_ids", "Shops", "ints").D([]int{}),
			f("min_amount", "Smallest order", "num").D(0).B(0, 1e11), f("max_amount", "Largest order", "num").D(0).B(0, 1e11), f("max_qty", "Most pieces of one product", "int").D(20).B(1, 100000), f("max_open", "Most of one customer in a day", "int").D(5).B(1, 100),
			f("confirm", "The customer confirms a summary", "bool").D(true), f("confirm_text", "Words above the summary", "long"), f("yes_label", "Button to confirm", "text").D("Confirm"), f("no_label", "Button to change", "text").D("Change"), f("done_text", "Words after it is done", "long"),
			f("schedule_id", "Times you offer", "ref").To("schedules"), f("slot_minutes", "Length (minutes)", "int").D(30).B(5, 1440), f("slot_places", "Customers at the same time", "int").D(1).B(1, 1000), f("slot_days", "Days ahead", "int").D(30).B(1, 365), f("notice_minutes", "At the earliest in (minutes)", "int").D(60).B(0, 43200),
			f("cancel_minutes", "Customers can cancel for (minutes)", "int").D(0).B(0, 525600), f("action_id", "Send it to your system", "ref").To("ai_actions"), f("call_confirm", "Confirm by a call", "bool").D(false), f("call_first", "Wait for the call before the shop gets it", "bool").D(false), f("script_id", "Call script", "ref").To("robocall_templates"),
			f("updates", "Messages when the state changes", "json").D([]any{}), f("remind_minutes", "Remind after (minutes)", "int").D(0).B(0, 1380), f("remind_text", "Reminder", "long"), f("tag", "Tag for the contact", "text"), f("make_deal", "Open a deal", "bool").D(false), f("make_ticket", "Open a ticket", "bool").D(false), f("notify_user_id", "Tell", "ref").To("users")},
		Before: func(h *hook) error {
			if v, ok := h.Vals["fields"].(string); ok {
				var l []serviceField
				if json.Unmarshal([]byte(v), &l) != nil || len(l) > 30 {
					return badField("fields", "At most 30 questions.")
				}
				seen := map[string]bool{}
				for i := range l {
					x := &l[i]
					if x.Label = strings.TrimSpace(x.Label); x.Label == "" {
						return badField("fields", "Give every question a name.")
					}
					if !slices.Contains(knownKeys, x.Key) {
						x.Key = fieldKey(x.Label, i)
					}
					if seen[x.Key] {
						return badField("fields", "“"+x.Label+"” is asked twice.")
					}
					if x.If != "" {
						n := slices.IndexFunc(l[:i], func(y serviceField) bool { return y.Key == x.If || strings.EqualFold(y.Label, x.If) })
						if n < 0 {
							return badField("fields", "“"+x.Label+"” depends on a question that must stand above it.")
						}
						y := l[n]
						if y.Kind == "yesno" && x.Is != "yes" && x.Is != "no" || y.Kind == "choice" && !slices.Contains(y.Options, x.Is) || y.Kind != "yesno" && y.Kind != "choice" {
							return badField("fields", "Choose with which answer “"+x.Label+"” is asked.")
						}
						if h.Vals["kind"] == "booking" && (x.Key == "day" || x.Key == "time") {
							return badField("fields", "A booking always needs “"+x.Label+"”.")
						}
						x.If = y.Key
					}
					seen[x.Key] = true
					if !slices.Contains(fieldKinds, x.Kind) || x.Kind == "choice" && (len(x.Options) == 0 || len(x.Options) > 50) {
						return badField("fields", "“"+x.Label+"” needs its choices.")
					}
				}
				b, _ := json.Marshal(l)
				h.Vals["fields"] = string(b)
			}
			if v, ok := h.Vals["updates"].(string); ok {
				var l []serviceUpdate
				if json.Unmarshal([]byte(v), &l) != nil || len(l) > 10 || slices.ContainsFunc(l, func(x serviceUpdate) bool { return !slices.Contains(orderStates[1:], x.Status) }) {
					return badField("updates", "Choose a state for every message.")
				}
			}
			for _, k := range []string{"yes_label", "no_label"} {
				if v, ok := h.Vals[k].(string); ok && (v == "" || len([]rune(v)) > 20) {
					return badField(k, "WhatsApp allows 1 to 20 letters on a button.")
				}
			}
			if h.str("call_first") == "true" && h.str("call_confirm") == "false" {
				h.Vals["call_first"] = "false"
			}
			return nil
		},
		After: func(h *hook) error {
			var msg string
			err := h.Tx.QueryRow(h.R.Context(), `SELECT CASE WHEN kind='booking' AND schedule_id IS NULL THEN 'schedule_id:Choose the opening hours in which people can book.' WHEN kind='order' AND cardinality(shop_ids)=0 THEN 'shop_ids:Choose the shop whose products can be ordered.'
				WHEN kind<>'order' AND NOT fields @> '[{"required":true}]' THEN 'fields:At least one question must be required.' WHEN call_confirm AND NOT fields @> '[{"key":"phone","required":true}]' THEN 'call_confirm:A call needs the phone number. Ask for it as a required question.'
				WHEN remind_minutes>0 AND remind_text='' THEN 'remind_text:Write the reminder.' ELSE '' END FROM chat_services WHERE id=$1`, h.Row).Scan(&msg)
			if err == nil && msg != "" {
				k, t, _ := strings.Cut(msg, ":")
				return badField(k, t)
			}
			return err
		}})
	define(&Resource{Name: "chat_drafts", Module: sellMod, Label: "Unfinished", One: "unfinished request", Table: "chat_drafts", View: "inbox.view", Edit: "inbox.reply", NoCreate: true, Order: "t.updated_at DESC", Empty: "Customers who began to order or book, but did not finish, appear here.",
		Extra:  "t.items,t.data,t.missing,t.shown_at,t.reminded_at,t.conversation_id,(SELECT coalesce(nullif(v.peer_name,''),k.name,v.peer_id) FROM conversations v LEFT JOIN contacts k ON k.id=v.contact_id WHERE v.id=t.conversation_id) AS customer,(SELECT a.channel FROM conversations v JOIN meta_accounts a ON a.id=v.account_id WHERE v.id=t.conversation_id) AS channel,(SELECT s.kind FROM chat_services s WHERE s.id=t.service_id) AS kind,(SELECT v.last_inbound_at FROM conversations v WHERE v.id=t.conversation_id) AS last_inbound_at",
		Fields: []Field{f("service_id", "Service", "ref").To("chat_services").RO().L(), f("amount", "Amount", "num").RO().L(), f("currency", "Currency", "text").RO(), f("updated_at", "Last change", "ts").RO().L()}})

	r := resources["ai_agents"]
	r.Fields = append(r.Fields, f("topic", "What this agent is for", "long"), f("shop_ids", "Shops it knows", "ints").D([]int{}), f("service_ids", "What customers can do", "ints").D([]int{}), f("can_actions", "Use AI actions", "bool").D(true), f("action_ids", "Actions", "ints").D([]int{}))
	define(&Resource{Name: "ai_routes", Module: "ai", Label: "Who answers what", One: "rule", Table: "ai_routes", View: "ai.edit", Edit: "ai.edit", Order: "t.position,t.id", Empty: "With several agents on one number, rules decide who answers.",
		Extra:  "t.used,t.used_at",
		Fields: []Field{f("name", "Name", "text").R().L(), f("kind", "When", "enum").E("words", "ad", "link").D("words").R().L(), f("words", "Words", "tags").D([]string{}), f("link_id", "Chat link", "ref").To("chat_links"), f("agent_id", "Agent", "ref").To("ai_agents").L(), f("item_id", "Product", "ref").To("shop_items").L(), f("note", "Tell the AI", "long"), f("enabled", "On", "bool").D(true).L(), f("position", "Order", "int").D(0)},
		After: func(h *hook) error {
			var msg string
			err := h.Tx.QueryRow(h.R.Context(), `SELECT CASE WHEN kind='link' AND link_id IS NULL THEN 'link_id:Choose the chat link.' WHEN kind<>'link' AND cardinality(words)=0 THEN 'words:Enter at least one word.' WHEN agent_id IS NULL AND item_id IS NULL AND note='' THEN 'agent_id:Choose an agent, a product, or write what the AI should know.' ELSE '' END FROM ai_routes WHERE id=$1`, h.Row).Scan(&msg)
			if err == nil && msg != "" {
				k, t, _ := strings.Cut(msg, ":")
				return badField(k, t)
			}
			return err
		}})
}

// fieldKey makes the name of a question for the AI and for {{values}}.
func fieldKey(label string, n int) string {
	k := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(label), "_"), "_")
	if k == "" || k[0] < 'a' || slices.Contains(knownKeys, k) || slices.Contains([]string{"items", "number", "total", "delivery", "tracking", "tracking_url", "order_url", "full_name"}, k) {
		k = "q" + strconv.Itoa(n+1) + "_" + k
	}
	return strings.Trim(k[:min(len(k), 40)], "_")
}

type serviceUpdate struct {
	Status   string `json:"status"`
	Text     string `json:"text"`
	Template int64  `json:"template_id"` // for WhatsApp, when the customer has been silent for a day
}

type service struct {
	ID, Company                               int64
	Name, Kind, About                         string
	Fields                                    []serviceField
	Shops                                     []int64
	Min, Max                                  float64
	MaxQty, MaxOpen                           int
	Confirm                                   bool
	ConfirmText, Yes, No, Done                string
	Schedule                                  *int64
	Slot, Places, Days, Notice, CancelMinutes int
	Action                                    *int64
	Call, CallFirst                           bool
	Script                                    *int64
	Updates                                   []serviceUpdate
	Tag                                       string
	Deal, Ticket                              bool
	Notify                                    *int64
	Zone                                      string
	Modules                                   []string
	Pay                                       string // no, choice, always
	PayAnswers                                []string
	PayMethods                                []int64
	PayPart                                   int
	PayFixed                                  float64
	PayFirst                                  bool
	PayMinutes, PayRemind                     int
	PayText, PaidText                         string
}

func (svc *service) doneText() string {
	return first(svc.Done, map[string]string{"order": "Thank you! Your order {{number}} is placed.", "booking": "Thank you! You are booked for {{day}} at {{time}}. Your number is {{number}}."}[svc.Kind], "Thank you! We have your request. Your number is {{number}}.")
}

func (s *Server) services(ctx context.Context, where string, args ...any) ([]service, error) {
	rows, err := s.DB.Sys.Query(ctx, `SELECT s.id,s.company_id,s.name,s.kind,s.about,s.fields,s.shop_ids::bigint[],s.min_amount::float8,s.max_amount::float8,s.max_qty,s.max_open,s.confirm,s.confirm_text,s.yes_label,s.no_label,s.done_text,s.schedule_id,s.slot_minutes,s.slot_places,s.slot_days,s.notice_minutes,s.cancel_minutes,
		s.action_id,s.call_confirm AND 'robocall'=ANY(c.modules),s.call_first,s.script_id,s.updates,s.tag,s.make_deal AND 'crm'=ANY(c.modules),s.make_ticket AND 'crm'=ANY(c.modules),s.notify_user_id,c.timezone,c.modules,s.pay,s.pay_answers,s.pay_method_ids::bigint[],s.pay_part,s.pay_fixed::float8,s.pay_first,s.pay_minutes,s.pay_remind,s.pay_text,s.paid_text FROM chat_services s JOIN companies c ON c.id=s.company_id AND c.modules && '{meta,ai}' WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[service])
	for i := range l {
		if x := &l[i]; x.Kind == "booking" { // a booking always needs a day and a time
			for _, k := range [][3]string{{"day", "Day", "date"}, {"time", "Time", "time"}} {
				if !slices.ContainsFunc(x.Fields, func(f serviceField) bool { return f.Key == k[0] }) {
					x.Fields = append(x.Fields, serviceField{Key: k[0], Label: k[1], Kind: k[2]})
				}
				for n := range x.Fields {
					if x.Fields[n].Key == k[0] {
						x.Fields[n].Kind, x.Fields[n].Required, x.Fields[n].If = k[2], true, ""
					}
				}
			}
		}
	}
	return l, err
}

func (s *Server) service(ctx context.Context, company, id int64) (*service, error) {
	l, err := s.services(ctx, "s.company_id=$1 AND s.id=$2", company, id)
	if err == nil && len(l) == 0 {
		err = notFound()
	}
	if err != nil {
		return nil, err
	}
	return &l[0], nil
}

// ── the draft ──

type orderLine struct {
	Item    int64   `json:"item_id"`
	Shop    int64   `json:"shop_id"`
	Product string  `json:"id"` // of the shop
	Variant string  `json:"variant,omitempty"`
	SKU     string  `json:"sku,omitempty"`
	Name    string  `json:"name"`
	Qty     int     `json:"qty"`
	Price   float64 `json:"price"`
	Image   string  `json:"image,omitempty"`
}

type want struct {
	Item   int64  `json:"item_id"`
	Option string `json:"option"`
	Qty    int    `json:"quantity"`
}

type draft struct {
	ID       int64             `json:"id"`
	Conv     int64             `json:"conversation_id"`
	Service  int64             `json:"service_id"`
	Data     map[string]string `json:"data"`
	Items    []orderLine       `json:"items"`
	Missing  []string          `json:"missing"`
	Problems []string          `json:"problems"`
	Sub      float64           `json:"subtotal"`
	Delivery float64           `json:"delivery"`
	Days     string            `json:"days"`
	Total    float64           `json:"amount"`
	Currency string            `json:"currency"`
	Seal     string            `json:"-"`
	Shown    *time.Time        `json:"shown_at"`
	starts   *time.Time
	shop     *shop
}

func (d *draft) ready() bool { return len(d.Missing) == 0 && len(d.Problems) == 0 }

// checked cleans one answer. An empty text with an error says what is wrong with it.
func (s *Server) checked(ctx context.Context, svc *service, x serviceField, v string) (string, error) {
	if v = strings.TrimSpace(v); v == "" {
		return "", nil
	}
	if len([]rune(v)) > 1000 {
		return "", errors.New("is too long")
	}
	switch x.Kind {
	case "phone":
		n := NormPhone(v, s.countryOf(ctx, svc.Company))
		if len(n) < 7 || len(n) > 15 {
			return "", errors.New("is not a phone number")
		}
		return n, nil
	case "email":
		a, err := mail.ParseAddress(v)
		if err != nil || !strings.Contains(a.Address[strings.LastIndex(a.Address, "@"):], ".") {
			return "", errors.New("is not an email address")
		}
		return a.Address, nil
	case "number":
		n, err := strconv.ParseFloat(strings.ReplaceAll(v, ",", ""), 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return "", errors.New("must be a number")
		}
		return strconv.FormatFloat(n, 'f', -1, 64), nil
	case "date":
		t, err := time.Parse("2006-01-02", v)
		if err != nil {
			return "", errors.New("must be a date like 2026-05-31")
		}
		return t.Format("2006-01-02"), nil
	case "time":
		t, err := time.Parse("15:04", v)
		if err != nil {
			return "", errors.New("must be a time like 14:30")
		}
		return t.Format("15:04"), nil
	case "yesno":
		switch strings.ToLower(v) {
		case "yes", "true", "1":
			return "yes", nil
		case "no", "false", "0":
			return "no", nil
		}
		return "", errors.New("must be yes or no")
	case "choice":
		for _, o := range x.Options {
			if plainText(o) == plainText(v) {
				return o, nil
			}
		}
		return "", errors.New("must be one of: " + strings.Join(x.Options, ", "))
	}
	return v, nil
}

// check fills a draft with what is true now: prices, stock, delivery and free times come from the source.
func (s *Server) check(ctx context.Context, svc *service, d *draft, given map[string]string, wants []want) error {
	d.Service, d.Missing, d.Problems, d.Sub, d.Delivery, d.Days, d.Total, d.starts, d.shop = svc.ID, []string{}, []string{}, 0, 0, "", 0, nil, nil
	if d.Data == nil {
		d.Data = map[string]string{}
	}
	if d.Items == nil { // a new draft and a stored one must have the same seal
		d.Items = []orderLine{}
	}
	oops := func(f string, a ...any) { d.Problems = append(d.Problems, fmt.Sprintf(f, a...)) }
	keep := map[string]string{}
	for _, x := range svc.Fields {
		if !x.asked(keep) {
			continue
		}
		v, err := s.checked(ctx, svc, x, given[x.Key])
		if err != nil {
			oops("%s %s.", x.Label, err)
		}
		if keep[x.Key] = first(v, d.Data[x.Key]); keep[x.Key] == "" {
			if delete(keep, x.Key); x.Required && err == nil {
				d.Missing = append(d.Missing, x.Label)
			}
		}
	}
	d.Data = keep
	if svc.Kind == "order" {
		if err := s.checkItems(ctx, svc, d, wants, oops); err != nil {
			return err
		}
	}
	if svc.Kind == "booking" && d.Data["day"] != "" && d.Data["time"] != "" {
		at, why := s.bookable(ctx, svc, d.Data["day"], d.Data["time"])
		if why != "" {
			oops("%s", why)
		} else {
			d.starts = &at
		}
	}
	if d.Conv != 0 {
		var n int
		s.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM chat_orders WHERE conversation_id=$1 AND service_id=$2 AND status<>'cancelled' AND created_at>now()-interval '24 hours'", d.Conv, svc.ID).Scan(&n)
		if n >= svc.MaxOpen {
			oops("This customer has %d of these since yesterday already. A colleague must look at it. Hand over.", n)
		}
	}
	b, _ := json.Marshal([]any{d.Service, d.Data, d.Items, d.Total})
	h := sha256.Sum256(b)
	d.Seal = hex.EncodeToString(h[:6])
	return nil
}

func (s *Server) checkItems(ctx context.Context, svc *service, d *draft, wants []want, oops func(string, ...any)) error {
	if wants == nil { // look at the same things again
		for _, l := range d.Items {
			wants = append(wants, want{l.Item, l.Variant, l.Qty})
		}
	}
	d.Items = []orderLine{}
	if len(wants) == 0 {
		d.Missing = append([]string{"Products"}, d.Missing...)
		return nil
	}
	if len(wants) > 50 {
		oops("At most 50 products fit in one order.")
		return nil
	}
	ids := []int64{}
	for _, w := range wants {
		ids = append(ids, w.Item)
	}
	items, err := s.items(ctx, "JOIN chat_shops s ON s.id=i.shop_id AND s.enabled WHERE i.company_id=$1 AND i.id=ANY($2) AND i.shop_id=ANY($3) AND NOT i.hidden", svc.Company, ids, svc.Shops)
	if err != nil {
		return err
	}
	if !s.freshen(ctx, items) {
		oops("The shop does not answer at the moment, so price and stock cannot be checked. Try again in a minute, or hand over.")
	}
	used := map[string]int{}
	for _, w := range wants {
		k := slices.IndexFunc(items, func(i shopItem) bool { return i.ID == w.Item })
		if k < 0 {
			oops("There is no product with the id %d. Search again.", w.Item)
			continue
		}
		i := &items[k]
		l := orderLine{Item: i.ID, Shop: i.Shop, Product: i.External, SKU: i.SKU, Name: i.Name, Qty: max(w.Qty, 1), Price: i.Price, Image: i.Image}
		ok, stock := i.Available, i.Stock
		if len(i.Variants) == 1 && w.Option == "" {
			w.Option = i.Variants[0].ID
		}
		if len(i.Variants) > 0 {
			n := slices.IndexFunc(i.Variants, func(v variant) bool {
				return v.ID == w.Option || w.Option != "" && plainText(v.Name) == plainText(w.Option)
			})
			if n < 0 {
				names := []string{}
				for _, v := range i.Variants[:min(len(i.Variants), 40)] {
					if v.Available {
						names = append(names, v.Name+" [option "+v.ID+"]")
					}
				}
				oops("%s comes in several options, ask which one: %s.", i.Name, strings.Join(names, ", "))
				continue
			}
			v := i.Variants[n]
			l.Variant, l.SKU, l.Price, ok, stock = v.ID, first(v.SKU, i.SKU), v.Price, i.Available && v.Available, v.Stock
			if v.Name != i.Name {
				l.Name += " (" + v.Name + ")"
			}
		}
		key := fmt.Sprint(l.Item, "/", l.Variant)
		used[key] += l.Qty
		switch {
		case !ok || stock != nil && *stock <= 0:
			oops("%s is not in stock.", l.Name)
			continue
		case stock != nil && used[key] > *stock:
			oops("Only %d of %s are in stock.", *stock, l.Name)
		case used[key] > svc.MaxQty:
			oops("At most %d of %s can be ordered in the chat. Offer a colleague for more.", svc.MaxQty, l.Name)
		}
		if n := slices.IndexFunc(d.Items, func(x orderLine) bool { return x.Item == l.Item && x.Variant == l.Variant }); n >= 0 {
			d.Items[n].Qty += l.Qty
		} else {
			d.Items = append(d.Items, l)
		}
		d.Currency = i.Money
	}
	for _, l := range d.Items {
		if l.Shop != d.Items[0].Shop {
			oops("Products of two shops need two orders. Finish one order first.")
			break
		}
		d.Sub += l.Price * float64(l.Qty)
	}
	d.Sub = math.Round(d.Sub*100) / 100
	if len(d.Items) == 0 {
		return nil
	}
	if d.shop, err = s.shop(ctx, d.Items[0].Shop); err != nil {
		return err
	}
	d.Currency = cmp.Or(d.Currency, d.shop.Currency)
	hasCity := slices.ContainsFunc(svc.Fields, func(f serviceField) bool { return f.Key == "city" })
	if svc.delivers(d) && (d.Data["city"] != "" || !hasCity) {
		var ok bool
		if d.Delivery, d.Days, ok = d.shop.Delivery.cost(d.Data["city"], d.Sub); !ok && hasCity {
			oops("The shop does not deliver to %s.", d.Data["city"])
		}
	}
	d.Total = d.Sub + d.Delivery
	if svc.Min > 0 && d.Sub < svc.Min {
		oops("The smallest order is %s.", cash(svc.Min, d.Currency))
	}
	if svc.Max > 0 && d.Total > svc.Max {
		oops("Orders above %s are taken by a colleague. Hand over.", cash(svc.Max, d.Currency))
	}
	return nil
}

func (s *Server) loadDraft(ctx context.Context, conv int64) (*draft, error) {
	d := &draft{}
	var data, items []byte
	err := s.DB.Sys.QueryRow(ctx, "SELECT id,conversation_id,service_id,data,items,missing,amount::float8,currency,seal,shown_at FROM chat_drafts WHERE conversation_id=$1", conv).Scan(&d.ID, &d.Conv, &d.Service, &data, &items, &d.Missing, &d.Total, &d.Currency, &d.Seal, &d.Shown)
	if err == nil {
		if err = json.Unmarshal(data, &d.Data); err == nil {
			err = json.Unmarshal(items, &d.Items)
		}
	}
	return d, err
}

func (s *Server) keepDraft(ctx context.Context, company int64, d *draft, agent, user int64) error {
	data, _ := json.Marshal(d.Data)
	items, _ := json.Marshal(d.Items)
	if d.Items == nil {
		items = []byte("[]")
	}
	err := s.DB.Sys.QueryRow(ctx, `INSERT INTO chat_drafts(company_id,conversation_id,service_id,agent_id,user_id,data,items,missing,amount,currency,seal) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		ON CONFLICT (conversation_id) DO UPDATE SET service_id=excluded.service_id,agent_id=coalesce(excluded.agent_id,chat_drafts.agent_id),user_id=coalesce(excluded.user_id,chat_drafts.user_id),data=excluded.data,items=excluded.items,missing=excluded.missing,amount=excluded.amount,currency=excluded.currency,
		shown_at=CASE WHEN chat_drafts.seal=excluded.seal THEN chat_drafts.shown_at END,seal=excluded.seal,updated_at=now() RETURNING id`, company, d.Conv, d.Service, null(agent), null(user), data, items, append(slices.Clone(d.Missing), d.Problems...), d.Total, d.Currency, d.Seal).Scan(&d.ID)
	s.changed("chat_drafts", company)
	return err
}

// ── the summary ──

// delivers is false when the address depends on an answer, such as pick-up.
func (svc *service) delivers(d *draft) bool {
	return !slices.ContainsFunc(svc.Fields, func(x serviceField) bool { return (x.Key == "address" || x.Key == "city") && !x.asked(d.Data) })
}

func (svc *service) summary(d *draft) string {
	l := []string{first(svc.ConfirmText, map[string]string{"order": "Is this order correct?", "booking": "Is this booking correct?"}[svc.Kind], "Is this correct?"), ""}
	for _, i := range d.Items {
		l = append(l, fmt.Sprintf("%d × %s: %s", i.Qty, i.Name, cash(i.Price*float64(i.Qty), d.Currency)))
	}
	if len(d.Items) > 0 && !svc.delivers(d) {
		l = append(l, "Total: "+cash(d.Total, d.Currency), "")
	} else if len(d.Items) > 0 {
		t := "Delivery: " + map[bool]string{true: "free", false: cash(d.Delivery, d.Currency)}[d.Delivery == 0]
		if d.Days != "" {
			t += " (" + d.Days + ")"
		}
		l = append(l, t, "Total: "+cash(d.Total, d.Currency), "")
	}
	for _, x := range svc.Fields {
		if v := d.Data[x.Key]; v != "" {
			l = append(l, x.Label+": "+svc.show(x, v))
		}
	}
	return strings.TrimSpace(strings.Join(l, "\n"))
}

func (svc *service) show(x serviceField, v string) string {
	switch x.Kind {
	case "phone":
		return plus(v)
	case "date":
		if t, err := time.Parse("2006-01-02", v); err == nil {
			return t.Format("Monday, 2 January 2006")
		}
	}
	return v
}

// askConfirm sends the summary with the buttons.
func (s *Server) askConfirm(ctx context.Context, a *metaAccount, c *conv, svc *service, d *draft, user any) error {
	t, pay := svc.summary(d), fmt.Sprintf("svc:%d:%s", d.ID, d.Seal)
	if len([]rune(t)) > 1000 { // the limit of a message with buttons
		if err := s.post(ctx, a, c, content{Text: cutRunes(t, 1900)}, "", user); err != nil {
			return err
		}
		t = first(cutRunes(svc.ConfirmText, 900), "Is this correct?")
	}
	if err := s.post(ctx, a, c, content{Text: t, Buttons: []string{svc.Yes, svc.No}}, pay, user); err != nil {
		return err
	}
	_, err := s.DB.Sys.Exec(ctx, "UPDATE chat_drafts SET shown_at=now(),updated_at=now() WHERE id=$1 AND seal=$2", d.ID, d.Seal)
	return err
}

var svcButton = regexp.MustCompile(`^svc:(\d+):([0-9a-f]+):([01])$`)

// pressed handles the buttons below a summary. done means that nobody else has to answer.
func (s *Server) pressed(ctx context.Context, a *metaAccount, c *conv, payload string) (done bool) {
	m := svcButton.FindStringSubmatch(payload)
	if m == nil {
		return false
	}
	if m[3] == "1" {
		return false // the AI or a person asks what to change
	}
	d, err := s.loadDraft(ctx, c.id)
	if db.NotFound(err) || err == nil && itoa(d.ID) != m[1] {
		var no string // pressed twice, or an old summary
		if s.DB.Sys.QueryRow(ctx, "SELECT coalesce(nullif(external_number,''),'C'||id) FROM chat_orders WHERE conversation_id=$1 AND status<>'cancelled' AND created_at>now()-interval '1 day' ORDER BY id DESC LIMIT 1", c.id).Scan(&no) == nil {
			s.post(ctx, a, c, content{Text: "This is already done. Your number is " + no + "."}, "", nil)
			return true
		}
		return false
	}
	if err != nil {
		slog.Error("confirm in chat", "err", err)
		return false
	}
	svc, err := s.service(ctx, a.Company, d.Service)
	if err != nil {
		return false
	}
	if d.Seal != m[2] { // the customer changed something after this summary
		if err = s.check(ctx, svc, d, nil, nil); err == nil && d.ready() && s.keepDraft(ctx, a.Company, d, 0, 0) == nil && s.askConfirm(ctx, a, c, svc, d, nil) == nil {
			return true
		}
		return false
	}
	_, again, err := s.finish(ctx, a, c, svc, d, "customer", 0)
	if err != nil {
		slog.Error("confirm in chat", "err", err)
		var g *agent
		if l, e := s.agents(ctx, "a.id=(SELECT ai_agent_id FROM conversations WHERE id=$1)", c.id); e == nil && len(l) > 0 {
			g = &l[0]
		} else {
			g = &agent{}
		}
		s.handOver(ctx, a, c, g, "“"+svc.Name+"” was confirmed but could not be saved.", "", g.HandText)
		return true
	}
	return !again || d.ready()
}

// finish turns a confirmed draft into an order or a request. again means that something changed and the customer must look once more.
func (s *Server) finish(ctx context.Context, a *metaAccount, c *conv, svc *service, d *draft, by string, user int64) (id int64, again bool, err error) {
	was := d.Seal
	if err = s.check(ctx, svc, d, nil, nil); err != nil {
		return
	}
	if d.Seal != was || !d.ready() {
		if err = s.keepDraft(ctx, a.Company, d, 0, user); err != nil {
			return
		}
		if d.ready() {
			if err = s.post(ctx, a, c, content{Text: "Something changed in the meantime. Please check again."}, "", nil); err == nil {
				err = s.askConfirm(ctx, a, c, svc, d, nil)
			}
		}
		return 0, true, err
	}
	phone := d.Data["phone"]
	if phone == "" {
		phone = waPhone(a, c)
	}
	name := first(d.Data["name"], c.name)
	pays := by != "test" && svc.pays(d.Data) && svc.due(&madeOrder{Amount: d.Total, Currency: d.Currency}) > 0
	if pays { // without a way to pay the order goes on as usual
		cur := d.Currency
		if cur == "" {
			s.DB.Sys.QueryRow(ctx, "SELECT billing_currency FROM companies WHERE id=$1", a.Company).Scan(&cur)
		}
		l, e := s.ways(ctx, a.Company, svc.PayMethods, cur)
		if pays = e == nil && len(l) > 0; !pays {
			s.Hub.ToPerm(a.Company, "inbox.reply", "notice", M{"text": "“" + svc.Name + "” has no way to pay in " + cur + ", so no link was sent.", "conversation_id": c.id, "kind": "error"})
		}
	}
	// Who pays in advance, or is on the phone right now, has confirmed enough and is not called.
	push, callIt := "", svc.Call && phone != "" && talking(ctx) == nil && !(pays && svc.PayFirst)
	if svc.Kind == "order" && d.shop != nil && d.shop.Platform != "list" && d.shop.Send || svc.Action != nil {
		push = map[bool]string{true: "held", false: "waiting"}[callIt && svc.CallFirst || pays && svc.PayFirst]
	}
	items, _ := json.Marshal(d.Items)
	if d.Items == nil {
		items = []byte("[]")
	}
	data, _ := json.Marshal(d.Data)
	var agent, contact *int64
	contact = c.contact
	full := false
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		// Whoever takes the draft away makes the order. A second press finds nothing.
		if e := tx.QueryRow(ctx, "DELETE FROM chat_drafts WHERE id=$1 AND seal=$2 RETURNING agent_id", d.ID, d.Seal).Scan(&agent); e != nil {
			return e
		}
		if d.starts != nil {
			if e := svc.place(ctx, tx, *d.starts); e != nil {
				full = errors.Is(e, errFull)
				return e
			}
		}
		if d.shop != nil && d.shop.Platform == "list" {
			if e := takeStock(ctx, tx, d.Items, 1); e != nil {
				full = errors.Is(e, errFull)
				return e
			}
		}
		var shopID any
		if d.shop != nil {
			shopID = d.shop.ID
		}
		return tx.QueryRow(ctx, `INSERT INTO chat_orders(company_id,conversation_id,contact_id,name,phone,items,amount,currency,note,kind,service_id,agent_id,user_id,shop_id,data,delivery,starts_at,push,push_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,now()) RETURNING id`,
			a.Company, c.id, contact, name, phone, items, d.Total, d.Currency, d.Data["note"], svc.Kind, svc.ID, agent, null(user), shopID, data, d.Delivery, d.starts, push).Scan(&id)
	})
	if full { // the last place or piece went to someone else a moment ago
		if err = s.check(ctx, svc, d, nil, nil); err == nil {
			err = s.keepDraft(ctx, a.Company, d, 0, user)
		}
		return 0, true, err
	}
	if db.NotFound(err) {
		return 0, false, nil // another press was faster
	}
	if err != nil {
		return
	}
	s.changed("chat_orders", a.Company)
	s.changed("chat_drafts", a.Company)
	s.known(ctx, a, c, svc, d)
	if push == "waiting" { // most shops answer at once, so the customer gets the number of the shop
		s.pushOne(ctx, id, 12*time.Second)
	}
	if callIt {
		s.callOrder(ctx, svc, id, name, phone, d)
	}
	o, e := s.chatOrderByID(ctx, id)
	if e != nil {
		return id, false, e
	}
	if by != "test" && !(pays && svc.PayFirst) {
		s.post(ctx, a, c, content{Text: o.fill(svc.doneText())}, "", null(user))
	}
	if pays && !s.payFor(ctx, a, c, svc, o, user) && svc.PayFirst { // no link could be made, so the order must not wait for ever
		s.DB.Sys.Exec(ctx, "UPDATE chat_orders SET push='waiting',push_at=now() WHERE id=$1 AND push='held'", id)
		s.wakePush()
		s.post(ctx, a, c, content{Text: o.fill(svc.doneText())}, "", null(user))
	}
	ev := M{"order_id": id, "conversation_id": c.id, "contact_id": c.contact, "name": name, "phone": phone, "items": d.Items, "amount": d.Total, "currency": d.Currency, "note": d.Data["note"], "service": svc.Name, "kind": svc.Kind, "answers": d.Data, "number": o.Number(), "delivery": d.Delivery}
	what := map[string]string{"order": "ordered for " + cash(d.Total, d.Currency), "booking": "booked " + d.Data["day"] + " " + d.Data["time"]}[svc.Kind]
	note := M{"text": first(name, c.peer) + " " + first(what, "sent “"+svc.Name+"”") + ".", "conversation_id": c.id}
	if svc.Kind == "order" {
		s.Emit(a.Company, "chat.order", ev)
	} else {
		s.Emit(a.Company, "chat.request", ev)
	}
	if svc.Notify != nil {
		s.Hub.ToUser(*svc.Notify, "notice", note)
	} else {
		s.Hub.ToPerm(a.Company, "inbox.reply", "notice", note)
	}
	return id, false, nil
}

// place holds a time for one booking, or says that the last place is gone.
func (svc *service) place(ctx context.Context, tx pgx.Tx, at time.Time) error {
	var n int
	if _, e := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(23,$1::int)", svc.ID); e != nil {
		return e
	}
	if e := tx.QueryRow(ctx, "SELECT count(*) FROM chat_orders WHERE service_id=$1 AND status<>'cancelled' AND starts_at>$2::timestamptz-make_interval(mins=>$3) AND starts_at<$2::timestamptz+make_interval(mins=>$3)", svc.ID, at, svc.Slot).Scan(&n); e != nil {
		return e
	}
	if n >= svc.Places {
		return errFull
	}
	return nil
}

var errFull = errors.New("no longer free")

// takeStock changes the stock of a list that is kept in the panel. n is 1 to take and -1 to give back.
func takeStock(ctx context.Context, tx pgx.Tx, items []orderLine, n int) error {
	items = slices.SortedFunc(slices.Values(items), func(a, b orderLine) int { return cmp.Compare(a.Item, b.Item) })
	for _, l := range items {
		var stock *int
		var vb []byte
		if err := tx.QueryRow(ctx, "SELECT stock,variants FROM shop_items WHERE id=$1 FOR UPDATE", l.Item).Scan(&stock, &vb); err != nil {
			if db.NotFound(err) && n < 0 {
				continue
			}
			return err
		}
		if l.Variant != "" {
			var vs []variant
			json.Unmarshal(vb, &vs)
			for i := range vs {
				if v := &vs[i]; v.ID == l.Variant && v.Stock != nil {
					left := *v.Stock - n*l.Qty
					if left < 0 {
						return errFull
					}
					v.Stock = &left
				}
			}
			b, _ := json.Marshal(vs)
			if _, err := tx.Exec(ctx, "UPDATE shop_items SET variants=$2 WHERE id=$1", l.Item, b); err != nil {
				return err
			}
		} else if stock != nil {
			if *stock-n*l.Qty < 0 {
				return errFull
			}
			if _, err := tx.Exec(ctx, "UPDATE shop_items SET stock=stock-$2 WHERE id=$1", l.Item, n*l.Qty); err != nil {
				return err
			}
		}
	}
	return nil
}

// known keeps what the customer said about themselves, and starts the work of the team.
func (s *Server) known(ctx context.Context, a *metaAccount, c *conv, svc *service, d *draft) {
	if c.contact == nil && a.Channel != "whatsapp" && (d.Data["phone"] != "" || d.Data["email"] != "") {
		var taken bool // a number that someone only types never opens the data of an existing customer
		s.DB.Sys.QueryRow(ctx, "SELECT true FROM contacts WHERE company_id=$1 AND ($2<>'' AND phone_norm=$2 OR $3<>'' AND lower(email)=lower($3)) LIMIT 1", a.Company, d.Data["phone"], d.Data["email"]).Scan(&taken)
		if !taken {
			if id, _, err := s.lead(ctx, a.Company, leadSource(a.Channel), leadIn{Name: first(d.Data["name"], c.name), Phone: d.Data["phone"], Email: d.Data["email"], City: d.Data["city"], Address: d.Data["address"]}); err == nil {
				c.contact = &id
				s.DB.Sys.Exec(ctx, "UPDATE conversations SET contact_id=$2 WHERE id=$1", c.id, id)
				s.DB.Sys.Exec(ctx, "UPDATE chat_orders SET contact_id=$2 WHERE conversation_id=$1 AND contact_id IS NULL", c.id, id)
			}
		}
	}
	if c.contact == nil {
		return
	}
	if _, err := s.DB.Sys.Exec(ctx, "UPDATE contacts SET name=CASE WHEN $3<>'' AND (name='' OR name=phone OR name=phone_norm) THEN $3 ELSE name END,email=coalesce(nullif(email,''),$4),city=coalesce(nullif(city,''),$5),address=coalesce(nullif(address,''),$6),tags=CASE WHEN $7<>'' THEN ARRAY(SELECT DISTINCT unnest(tags||$7::text)) ELSE tags END,updated_at=now() WHERE id=$1 AND company_id=$2",
		*c.contact, a.Company, cutRunes(d.Data["name"], 200), d.Data["email"], cutRunes(d.Data["city"], 100), cutRunes(d.Data["address"], 500), svc.Tag); err != nil {
		slog.Error("contact from chat", "err", err)
	}
	title := svc.Name + ": " + first(d.Data["name"], c.name, c.peer)
	if svc.Deal {
		if err := s.runAction(ctx, a.Company, *c.contact, action{Type: "create_deal", Text: strings.ReplaceAll(title, "{{", "{"), Amount: d.Total, User: deref(svc.Notify)}, map[string]string{}); err != nil {
			slog.Warn("deal from chat", "err", err)
		}
	}
	if svc.Ticket {
		s.DB.Sys.Exec(ctx, "INSERT INTO tickets(company_id,contact_id,subject,body,assignee_id,source,conversation_id) VALUES($1,$2,$3,$4,$5,'chat',$6)", a.Company, *c.contact, cutRunes(title, 300), strings.TrimPrefix(svc.summary(d), "Is this correct?\n\n"), svc.Notify, c.id)
		s.wakeTickets()
		s.changed("tickets", a.Company)
	}
}

// callOrder gives the order to the module that confirms orders by phone.
func (s *Server) callOrder(ctx context.Context, svc *service, id int64, name, phone string, d *draft) {
	o := OrderIn{ID: "chat-" + itoa(id), Number: "C" + itoa(id), Customer: name, Phone: phone, Amount: d.Total, Currency: d.Currency, Address: strings.Trim(d.Data["address"]+", "+d.Data["city"], ", "), Template: deref(svc.Script)}
	for _, l := range d.Items {
		o.Items = append(o.Items, OrderItem{l.Name, l.Qty, l.Price})
	}
	n, _, err := s.intake(ctx, svc.Company, 0, 0, o)
	if err != nil {
		slog.Warn("confirmation call for a chat order", "order", id, "err", err)
		s.Hub.ToPerm(svc.Company, "inbox.reply", "notice", M{"text": "Order C" + itoa(id) + " cannot be confirmed by phone: " + err.Error(), "kind": "error"})
		return
	}
	s.DB.Sys.Exec(ctx, "UPDATE chat_orders SET robo_id=$2 WHERE id=$1", id, n)
}

// called brings the result of the confirmation call back.
func (s *Server) called(ctx context.Context, robo int64, status string) {
	o, err := s.chatOrderBy(ctx, "o.robo_id=$1", robo)
	if err != nil {
		return
	}
	switch status {
	case "confirmed":
		s.DB.Sys.Exec(ctx, "UPDATE chat_orders SET push='waiting',push_at=now() WHERE id=$1 AND push='held'", o.ID)
		s.wakePush()
		if o.Status == "new" {
			s.setOrder(ctx, o, "accepted", "call", nil)
		}
	case "cancelled":
		if err = s.cancelOrder(ctx, o, "call"); err != nil {
			s.Hub.ToPerm(o.Company, "inbox.reply", "notice", M{"text": "The customer cancelled " + o.Number() + " by phone, but the shop did not: " + err.Error(), "kind": "error"})
		}
	case "no_answer", "failed", "change_requested":
		s.Hub.ToPerm(o.Company, "inbox.reply", "notice", M{"text": "The call for " + o.Number() + " of " + o.Name + map[string]string{"no_answer": " was not answered.", "failed": " did not work.", "change_requested": " ended with a wish to change the order."}[status], "conversation_id": o.Conv})
	}
}

func (s *Server) wakePush() { wake(s.orderWake) }

func wake(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// ── orders that exist ──

type madeOrder struct {
	ID, Company                                        int64
	Conv, Contact, Service, Shop                       *int64
	Kind, Name, Phone, Currency, Status, Push          string
	Ext, ExtNo, URL, Track, TrackURL, SvcName, Channel string
	Amount, Delivery                                   float64
	Items                                              []orderLine
	Data                                               map[string]string
	Starts                                             *time.Time
	Created                                            time.Time
	Zone                                               string
	Paid                                               float64
	PayState                                           string // of the last payment that was asked for
}

func (o *madeOrder) Number() string { return first(o.ExtNo, "C"+itoa(o.ID)) }
func (o *madeOrder) ref() string    { return "C" + itoa(o.ID) }

func (o *madeOrder) fill(t string) string {
	m := map[string]string{}
	for k, v := range o.Data {
		m[k] = v
	}
	m["name"], m["full_name"] = first(strings.SplitN(strings.TrimSpace(o.Name), " ", 2)[0], "there"), o.Name
	m["number"], m["total"], m["delivery"], m["tracking"], m["tracking_url"], m["order_url"] = o.Number(), cash(o.Amount, o.Currency), cash(o.Delivery, o.Currency), o.Track, o.TrackURL, o.URL
	if o.Starts != nil {
		if loc, err := time.LoadLocation(o.Zone); err == nil {
			m["day"], m["time"] = o.Starts.In(loc).Format("Monday, 2 January"), o.Starts.In(loc).Format("15:04")
		}
	}
	l := []string{}
	for _, i := range o.Items {
		l = append(l, fmt.Sprintf("%d × %s", i.Qty, i.Name))
	}
	m["items"] = strings.Join(l, ", ")
	return strings.TrimSpace(flow.Fill(t, m))
}

const madeCols = `SELECT o.id,o.company_id,o.conversation_id,o.contact_id,o.service_id,o.shop_id,o.kind,o.name,o.phone,o.currency,o.status,o.push,o.external_id,o.external_number,o.external_url,o.tracking,o.tracking_url,coalesce(s.name,'Order'),coalesce(a.channel,''),o.amount::float8,o.delivery::float8,o.items,o.data,o.starts_at,o.created_at,c.timezone,o.paid::float8,coalesce((SELECT p.status FROM payments p WHERE p.order_id=o.id ORDER BY p.id DESC LIMIT 1),'')
	FROM chat_orders o JOIN companies c ON c.id=o.company_id LEFT JOIN chat_services s ON s.id=o.service_id LEFT JOIN conversations v ON v.id=o.conversation_id LEFT JOIN meta_accounts a ON a.id=v.account_id WHERE `

func (s *Server) chatOrdersBy(ctx context.Context, where string, args ...any) ([]madeOrder, error) {
	rows, err := s.DB.Sys.Query(ctx, madeCols+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (o madeOrder, err error) {
		var items, data []byte
		if err = r.Scan(&o.ID, &o.Company, &o.Conv, &o.Contact, &o.Service, &o.Shop, &o.Kind, &o.Name, &o.Phone, &o.Currency, &o.Status, &o.Push, &o.Ext, &o.ExtNo, &o.URL, &o.Track, &o.TrackURL, &o.SvcName, &o.Channel, &o.Amount, &o.Delivery, &items, &data, &o.Starts, &o.Created, &o.Zone, &o.Paid, &o.PayState); err == nil {
			json.Unmarshal(items, &o.Items) // carts from WhatsApp have other rows, that is fine
			json.Unmarshal(data, &o.Data)
		}
		return
	})
}

func (s *Server) chatOrderBy(ctx context.Context, where string, args ...any) (*madeOrder, error) {
	l, err := s.chatOrdersBy(ctx, where, args...)
	if err == nil && len(l) == 0 {
		err = pgx.ErrNoRows
	}
	if err != nil {
		return nil, err
	}
	return &l[0], nil
}

func (s *Server) chatOrderByID(ctx context.Context, id int64) (*madeOrder, error) {
	return s.chatOrderBy(ctx, "o.id=$1", id)
}

// setOrder changes the state once, tells the customer, and tells other systems.
func (s *Server) setOrder(ctx context.Context, o *madeOrder, status, by string, p *placed) bool {
	if p != nil {
		o.Track, o.TrackURL = first(p.Tracking, o.Track), first(p.TrackingURL, o.TrackURL)
	}
	t, err := s.DB.Sys.Exec(ctx, "UPDATE chat_orders SET status=$2,tracking=$3,tracking_url=$4,cancelled_by=CASE WHEN $2='cancelled' THEN $5 ELSE cancelled_by END WHERE id=$1 AND status<>$2 AND status<>'cancelled'", o.ID, status, o.Track, o.TrackURL, by)
	if err != nil || t.RowsAffected() == 0 {
		return false
	}
	o.Status = status
	if o.Track != "" {
		wake(s.parcelWake)
	}
	s.moved(ctx, o, by)
	return true
}

func (s *Server) moved(ctx context.Context, o *madeOrder, by string) {
	s.changed("chat_orders", o.Company)
	s.Emit(o.Company, "chat.order_changed", M{"order_id": o.ID, "number": o.Number(), "kind": o.Kind, "status": o.Status, "by": by, "contact_id": o.Contact, "conversation_id": o.Conv, "tracking": o.Track})
	if o.Service == nil || by == "customer" { // the customer knows, the chat answers directly
		return
	}
	svc, err := s.service(ctx, o.Company, *o.Service)
	if err != nil {
		return
	}
	for _, u := range svc.Updates {
		if u.Status != o.Status {
			continue
		}
		if o.Conv != nil && u.Text != "" {
			c, e := s.convByID(ctx, *o.Conv)
			if e != nil {
				return
			}
			a, e := s.account(ctx, "a.id=$1 AND a.enabled", c.account)
			if e != nil {
				return
			}
			if _, e = c.window(a.Channel, false); e == nil {
				if e = s.post(ctx, a, c, content{Text: o.fill(u.Text)}, "", nil); e == nil {
					return
				}
			}
		}
		if u.Template != 0 && o.Phone != "" {
			if e := s.SendTemplate(ctx, o.Company, u.Template, o.Phone, []string{o.fill("{{name}}"), o.Number(), first(o.Track, cash(o.Amount, o.Currency))}); e != nil {
				slog.Warn("order update", "order", o.ID, "err", e)
			}
		}
		return
	}
}

// cancelOrder stops an order everywhere. The error says why it cannot be stopped any more.
func (s *Server) cancelOrder(ctx context.Context, o *madeOrder, by string) error {
	if o.Status == "cancelled" {
		return nil
	}
	// An order that waits to be made in the shop is not made at all.
	t, err := s.DB.Sys.Exec(ctx, "UPDATE chat_orders SET push='' WHERE id=$1 AND push IN ('held','waiting','failed') AND push_tries=0", o.ID)
	if err != nil {
		return err
	}
	if t.RowsAffected() == 0 {
		if o, err = s.chatOrderByID(ctx, o.ID); err != nil {
			return err
		}
		if o.Push == "waiting" || o.Push == "sending" {
			return errors.New("the shop is just getting this order, try again in a few minutes")
		}
		if o.Push == "done" && o.Shop != nil && o.Ext != "" {
			x, e := s.shop(ctx, *o.Shop)
			if e != nil {
				return e
			}
			if l := s.link(x); l != nil {
				if e = l.cancel(ctx, o.Ext); e != nil {
					return e
				}
			}
		}
	}
	if !s.setOrder(ctx, o, "cancelled", by, nil) {
		return nil
	}
	s.giveBack(ctx, o)
	if t, e := s.DB.Sys.Exec(ctx, "UPDATE payments SET status='cancelled' WHERE order_id=$1 AND status IN ('open','check')", o.ID); e == nil && t.RowsAffected() > 0 {
		s.changed("payments", o.Company)
	}
	if o.Paid > 0 {
		s.DB.Sys.Exec(ctx, "UPDATE payments SET problem='The order was cancelled. Give the money back.' WHERE order_id=$1 AND status='paid'", o.ID)
		s.Hub.ToPerm(o.Company, "payments.view", "notice", M{"text": o.Number() + " was cancelled, but " + cash(o.Paid, o.Currency) + " is paid. Give the money back.", "conversation_id": o.Conv})
	}
	if by != "call" {
		s.stopOrder(ctx, o.Company, nil, 0, "chat-"+itoa(o.ID))
	}
	return nil
}

func (s *Server) giveBack(ctx context.Context, o *madeOrder) {
	if o.Shop == nil {
		return
	}
	if x, err := s.shop(ctx, *o.Shop); err == nil && x.Platform == "list" {
		if err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error { return takeStock(ctx, tx, o.Items, -1) }); err != nil {
			slog.Warn("stock after a cancelled order", "order", o.ID, "err", err)
		}
		s.changed("shop_items", o.Company)
	}
}

// ── giving orders to the shop, once ──

var pushWait = []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 3 * time.Hour, 6 * time.Hour}

func (s *Server) pushTick(ctx context.Context) {
	for range 20 {
		var id int64
		if s.DB.Sys.QueryRow(ctx, "SELECT id FROM chat_orders WHERE status<>'cancelled' AND push IN ('waiting','sending') AND push_at<=now() ORDER BY push_at LIMIT 1").Scan(&id) != nil {
			return
		}
		s.pushOne(ctx, id, 90*time.Second)
	}
}

// pushOne makes the order in the shop. Only one process can hold it. After a first try the shop is asked if it already has the order.
func (s *Server) pushOne(ctx context.Context, id int64, most time.Duration) {
	var tries int
	if s.DB.Sys.QueryRow(ctx, "UPDATE chat_orders SET push='sending',push_at=now()+interval '3 minutes',push_tries=push_tries+1 WHERE id=$1 AND status<>'cancelled' AND push IN ('waiting','sending') AND push_at<=now() RETURNING push_tries", id).Scan(&tries) != nil {
		return
	}
	o, err := s.chatOrderByID(ctx, id)
	if err != nil {
		slog.Error("order for the shop", "order", id, "err", err)
		return
	}
	c, stop := context.WithTimeout(ctx, most)
	defer stop()
	p, err := s.pushTo(c, o, tries)
	if err == nil {
		s.DB.Sys.Exec(ctx, "UPDATE chat_orders SET push='done',push_error='',external_id=$2,external_number=$3,external_url=$4,checked_at=now(),paid_told=$5,status=CASE WHEN status='new' THEN 'accepted' ELSE status END WHERE id=$1", id, p.ID, p.Number, p.URL, o.Paid)
		s.changed("chat_orders", o.Company)
		return
	}
	var e *shopErr
	final := errors.As(err, &e) && e.final || tries > len(pushWait)
	msg := cutRunes(upper(err.Error())+".", 400)
	if final {
		s.DB.Sys.Exec(ctx, "UPDATE chat_orders SET push='failed',push_error=$2 WHERE id=$1", id, msg)
	} else {
		s.DB.Sys.Exec(ctx, "UPDATE chat_orders SET push='waiting',push_error=$2,push_at=now()+make_interval(secs=>$3) WHERE id=$1", id, msg, pushWait[tries-1].Seconds())
	}
	s.changed("chat_orders", o.Company)
	if final || tries == 2 {
		s.Hub.ToPerm(o.Company, "inbox.reply", "notice", M{"text": "Order " + o.ref() + " of " + o.Name + " is not in the shop" + map[bool]string{true: "", false: " yet"}[final] + ": " + msg, "conversation_id": o.Conv, "kind": "error"})
	}
	if final {
		s.Emit(o.Company, "chat.order_failed", M{"order_id": o.ID, "number": o.ref(), "name": o.Name, "phone": o.Phone, "amount": o.Amount, "currency": o.Currency, "problem": msg, "conversation_id": o.Conv, "contact_id": o.Contact})
	}
}

func (s *Server) pushTo(ctx context.Context, o *madeOrder, tries int) (*placed, error) {
	var act *int64
	if o.Service != nil {
		s.DB.Sys.QueryRow(ctx, "SELECT action_id FROM chat_services WHERE id=$1", *o.Service).Scan(&act)
	}
	var x *shop
	if o.Shop != nil {
		var err error
		if x, err = s.shop(ctx, *o.Shop); err != nil {
			return nil, err
		}
	}
	p := &placed{}
	if x != nil && x.Send && x.Platform != "list" {
		l := s.link(x)
		if tries > 1 {
			old, err := l.find(ctx, o.ref(), o.Created)
			if err != nil {
				return nil, err
			}
			if old != nil {
				return old, nil
			}
		}
		var err error
		if p, err = l.order(ctx, &chatOrder{Ref: o.ref(), Name: first(o.Name, "Customer"), Phone: o.Phone, Email: o.Data["email"], Address: o.Data["address"], City: o.Data["city"], Note: s.orderNote(ctx, o), Payment: o.Data["payment"], Currency: o.Currency, Items: o.Items, Delivery: o.Delivery, Total: o.Amount, Paid: o.Paid}); err != nil {
			return nil, err
		}
	}
	if act != nil {
		vals := map[string]string{"number": o.ref(), "amount": strconv.FormatFloat(o.Amount, 'f', 2, 64), "currency": o.Currency, "items": o.fill("{{items}}"), "service": o.SvcName, "customer_name": o.Name, "customer_phone": o.Phone}
		for k, v := range o.Data {
			vals[k] = v
		}
		j, _ := json.Marshal(o.Items)
		reply, err := s.callAction(ctx, o.Company, *act, vals, map[string]string{"items_json": string(j)})
		if err != nil {
			return nil, &shopErr{err.Error(), false}
		}
		var r struct {
			ID, Number anyID
			URL        string
		}
		if json.Unmarshal([]byte(reply), &r) == nil && p.ID == "" { // your system may answer with its own number
			p.ID, p.Number, p.URL = r.ID.String(), first(r.Number.String(), r.ID.String()), r.URL
		}
	}
	return p, nil
}

// orderNote puts the questions that a shop has no place for into the note.
func (s *Server) orderNote(ctx context.Context, o *madeOrder) string {
	l := []string{}
	if o.Data["note"] != "" {
		l = append(l, o.Data["note"])
	}
	if o.Service != nil {
		if svc, err := s.service(ctx, o.Company, *o.Service); err == nil {
			for _, f := range svc.Fields {
				if v := o.Data[f.Key]; v != "" && !slices.Contains(knownKeys, f.Key) {
					l = append(l, f.Label+": "+v)
				}
			}
		}
	}
	return strings.Join(l, "\n")
}

// callAction runs one of the company's AI actions. plain values are escaped, raw values are put into the body as they are.
func (s *Server) callAction(ctx context.Context, company, id int64, vals, raw map[string]string) (string, error) {
	var method, u, heads, body string
	if s.DB.Sys.QueryRow(ctx, "SELECT method,url,headers_enc,body FROM ai_actions WHERE company_id=$1 AND id=$2 AND enabled", company, id).Scan(&method, &u, &heads, &body) != nil {
		return "", errors.New("the action is switched off")
	}
	inURL, inBody := map[string]string{}, map[string]string{}
	for k, v := range vals {
		inURL[k] = strings.ReplaceAll(url.QueryEscape(v), "+", "%20")
		j, _ := json.Marshal(v)
		inBody[k] = string(j[1 : len(j)-1])
	}
	for k, v := range raw {
		inBody[k] = v
	}
	h := []flow.Header{}
	if t, err := s.Box.Open(heads); err == nil {
		for _, x := range strings.Split(t, "\n") {
			if k, v, ok := strings.Cut(x, ":"); ok {
				h = append(h, flow.Header{Name: strings.TrimSpace(k), Value: strings.TrimSpace(v)})
			}
		}
	}
	b := ""
	if method != "GET" {
		b = flow.Fill(body, inBody)
	}
	c, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	code, reply, err := s.Out.Do(c, method, flow.Fill(u, inURL), h, b)
	msg := ""
	if err != nil {
		msg = "could not be reached"
	} else if code < 200 || code > 299 {
		msg = "answered " + strconv.Itoa(code)
	}
	s.DB.Sys.Exec(ctx, "UPDATE ai_actions SET runs=runs+1,last_at=now(),last_error=$2 WHERE id=$1", id, msg)
	if msg != "" {
		return "", errors.New("the system " + msg)
	}
	return strings.ToValidUTF8(string(reply), ""), nil
}

// chatOrderTick asks shops how orders are getting on, and reminds customers who stopped in the middle.
func (s *Server) chatOrderTick(ctx context.Context) {
	l, err := s.chatOrdersBy(ctx, "o.id IN (SELECT id FROM chat_orders WHERE push='done' AND external_id<>'' AND shop_id IS NOT NULL AND status IN ('new','accepted','sent') AND created_at>now()-interval '45 days' AND checked_at<now()-CASE WHEN created_at>now()-interval '3 days' THEN interval '10 minutes' ELSE interval '1 hour' END ORDER BY checked_at LIMIT 40)")
	if err != nil {
		slog.Error("orders of shops", "err", err)
	}
	for i := range l {
		s.look(ctx, &l[i])
	}
	s.remind(ctx)
}

// look reads the state of one order from its shop.
func (s *Server) look(ctx context.Context, o *madeOrder) {
	s.DB.Sys.Exec(ctx, "UPDATE chat_orders SET checked_at=now() WHERE id=$1", o.ID)
	if o.Shop == nil || o.Ext == "" || o.Push != "done" {
		return
	}
	x, err := s.shop(ctx, *o.Shop)
	if err != nil || !x.On {
		return
	}
	k := s.link(x)
	if k == nil {
		return
	}
	c, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	p, err := k.status(c, o.Ext)
	if err != nil {
		slog.Warn("order in the shop", "order", o.ID, "err", err)
		return
	}
	if p.Status != "" && slices.Index(orderStates, p.Status) > slices.Index(orderStates, o.Status) {
		s.setOrder(ctx, o, p.Status, "shop", p)
	} else if p.Tracking != "" && p.Tracking != o.Track {
		o.Track, o.TrackURL = p.Tracking, p.TrackingURL
		s.DB.Sys.Exec(ctx, "UPDATE chat_orders SET tracking=$2,tracking_url=$3 WHERE id=$1", o.ID, o.Track, o.TrackURL)
	}
}

func (s *Server) remind(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `UPDATE chat_drafts d SET reminded_at=now() FROM chat_services s,conversations v,meta_accounts a WHERE s.id=d.service_id AND v.id=d.conversation_id AND a.id=v.account_id AND a.enabled AND s.enabled AND s.remind_minutes>0 AND d.reminded_at IS NULL AND v.status='open' AND NOT v.blocked
		AND greatest(d.updated_at,v.last_at)<now()-make_interval(mins=>s.remind_minutes) AND v.last_inbound_at>now()-interval '23 hours 30 minutes' AND v.ai_state NOT IN ('off','handed') RETURNING d.conversation_id,s.remind_text,s.company_id`)
	if err != nil {
		slog.Error("reminders", "err", err)
		return
	}
	type due struct {
		conv    int64
		text    string
		company int64
	}
	l, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x due, err error) { err = r.Scan(&x.conv, &x.text, &x.company); return })
	if err != nil {
		slog.Error("reminders", "err", err)
	}
	for _, x := range l {
		c, err := s.convByID(ctx, x.conv)
		if err != nil {
			continue
		}
		a, err := s.account(ctx, "a.id=$1 AND a.enabled", c.account)
		if err != nil {
			continue
		}
		if err = s.post(ctx, a, c, content{Text: fillName(x.text, c.name)}, "", nil); err != nil {
			slog.Warn("reminder", "err", err)
			continue
		}
		d, err := s.loadDraft(ctx, x.conv)
		if err != nil || d.Shown == nil {
			continue
		}
		if svc, err := s.service(ctx, x.company, d.Service); err == nil && s.check(ctx, svc, d, nil, nil) == nil && d.ready() && s.keepDraft(ctx, x.company, d, 0, 0) == nil {
			s.askConfirm(ctx, a, c, svc, d, nil)
		}
	}
}

// ── times to book ──

type slot struct {
	at   time.Time
	free int
}

// slots are the times of a day that can still be booked.
func (s *Server) slots(ctx context.Context, svc *service, day string) ([]slot, string) {
	var tz string
	var weekly map[string][][2]string
	var holidays []string
	if svc.Schedule == nil || s.DB.Sys.QueryRow(ctx, "SELECT timezone,weekly,special_days(schedules) FROM schedules WHERE id=$1 AND company_id=$2", *svc.Schedule, svc.Company).Scan(&tz, &weekly, &holidays) != nil {
		return nil, "There are no times to book at the moment."
	}
	loc, err := time.LoadLocation(first(tz, svc.Zone))
	if err != nil {
		loc = time.UTC
	}
	d, err := time.ParseInLocation("2006-01-02", day, loc)
	now := time.Now()
	if err != nil {
		return nil, "The day must be a date like 2026-05-31."
	}
	if d.AddDate(0, 0, 1).Before(now) {
		return nil, "This day is in the past."
	}
	if d.After(now.AddDate(0, 0, svc.Days)) {
		return nil, fmt.Sprintf("Only the next %d days can be booked.", svc.Days)
	}
	taken := map[int64]int{}
	rows, err := s.DB.Sys.Query(ctx, "SELECT starts_at FROM chat_orders WHERE service_id=$1 AND status<>'cancelled' AND starts_at>=$2 AND starts_at<$3", svc.ID, d, d.AddDate(0, 0, 1))
	if err != nil {
		return nil, "The times cannot be read at the moment."
	}
	l, _ := pgx.CollectRows(rows, pgx.RowTo[time.Time])
	out := []slot{}
	for m := 0; m < 24*60; m += svc.Slot {
		at := time.Date(d.Year(), d.Month(), d.Day(), 0, m, 0, 0, loc)
		end := at.Add(time.Duration(svc.Slot)*time.Minute - time.Second)
		if at.Before(now.Add(time.Duration(svc.Notice)*time.Minute)) || !pbx.IsOpen(at, loc.String(), weekly, holidays) || !pbx.IsOpen(end, loc.String(), weekly, holidays) {
			continue
		}
		for _, t := range l {
			if t.Before(at.Add(time.Duration(svc.Slot)*time.Minute)) && t.Add(time.Duration(svc.Slot)*time.Minute).After(at) {
				taken[at.Unix()]++
			}
		}
		if n := svc.Places - taken[at.Unix()]; n > 0 {
			out = append(out, slot{at, n})
		}
	}
	return out, ""
}

func (s *Server) bookable(ctx context.Context, svc *service, day, clock string) (time.Time, string) {
	l, why := s.slots(ctx, svc, day)
	if why != "" {
		return time.Time{}, why
	}
	names := []string{}
	for _, x := range l {
		if x.at.Format("15:04") == clock {
			return x.at, ""
		}
		names = append(names, x.at.Format("15:04"))
	}
	if len(names) == 0 {
		return time.Time{}, "Nothing is free on this day. Offer another day."
	}
	return time.Time{}, clock + " is not free. Free on this day: " + strings.Join(names, ", ") + "."
}

// ── the panel ──

func (s *Server) serviceRoutes() {
	h := s.handle
	h("GET /api/chat-draft/{id}", "inbox.view", func(r *http.Request, id *Ident) (any, error) {
		c, a, err := s.loadConv(r, id)
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		var d *draft
		if x, e := s.loadDraft(ctx, c.id); e == nil {
			d = x
		} else if !db.NotFound(e) {
			return nil, e
		}
		l, err := s.services(ctx, "s.company_id=$1 AND s.enabled ORDER BY s.name", id.Company)
		if err != nil {
			return nil, err
		}
		svcs := []M{}
		for _, x := range l {
			svcs = append(svcs, M{"id": x.ID, "name": x.Name, "kind": x.Kind, "fields": x.Fields, "confirm": x.Confirm})
		}
		var orders json.RawMessage
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			var e error
			orders, e = db.List(ctx, tx, "SELECT o.id,o.kind,o.items,o.data,o.amount,o.currency,o.status,o.push,o.push_error,o.starts_at,o.created_at,coalesce(nullif(o.external_number,''),'C'||o.id) AS number,o.external_url,o.tracking,o.tracking_url,o.paid,(SELECT p.status FROM payments p WHERE p.order_id=o.id ORDER BY p.id DESC LIMIT 1) AS pay_state,coalesce(s.name,CASE WHEN o.data='{}' THEN 'Cart from WhatsApp' ELSE 'Deleted service' END) AS service FROM chat_orders o LEFT JOIN chat_services s ON s.id=o.service_id WHERE o.conversation_id=$1 OR o.contact_id=$2 ORDER BY o.id DESC LIMIT 20", c.id, c.contact)
			return e
		})
		known := M{"name": c.name}
		if p := waPhone(a, c); p != "" {
			known["phone"] = p
		}
		for k, v := range s.lastAnswers(ctx, id.Company, c) {
			known[k] = v
		}
		return M{"services": svcs, "draft": d, "orders": orders, "known": known}, err
	})
	h("PUT /api/chat-draft/{id}", "inbox.reply", func(r *http.Request, id *Ident) (any, error) {
		c, a, err := s.loadConv(r, id)
		if err != nil {
			return nil, err
		}
		if c.kind != "dm" {
			return nil, bad("This works in direct messages only.")
		}
		var in struct {
			Service int64             `json:"service_id"`
			Data    map[string]string `json:"data"`
			Items   []want            `json:"items"`
			Then    string            `json:"then"` // "" only save, "ask" send the summary, "done" the customer agreed already
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		ctx := r.Context()
		svc, err := s.service(ctx, id.Company, in.Service)
		if err != nil {
			return nil, err
		}
		if in.Items == nil {
			in.Items = []want{}
		}
		d := &draft{Conv: c.id, Data: map[string]string{}} // the form of the panel always has everything
		if err = s.check(ctx, svc, d, in.Data, in.Items); err != nil {
			return nil, err
		}
		if err = s.keepDraft(ctx, id.Company, d, 0, id.User); err != nil {
			return nil, err
		}
		if in.Then != "" && !d.ready() {
			return M{"draft": d}, nil
		}
		switch in.Then {
		case "ask":
			err = metaErr(s.askConfirm(ctx, a, c, svc, d, id.User))
		case "done":
			n, again, e := s.finish(ctx, a, c, svc, d, "person", id.User)
			if e == nil && again {
				return M{"draft": d}, nil
			}
			s.audit(r, id, "ordered in chat for a customer", "chat_orders", n, nil)
			return M{"id": n}, e
		}
		return M{"draft": d, "summary": svc.summary(d)}, err
	})
	h("DELETE /api/chat-draft/{id}", "inbox.reply", func(r *http.Request, id *Ident) (any, error) {
		c, _, err := s.loadConv(r, id)
		if err == nil {
			_, err = s.DB.Sys.Exec(r.Context(), "DELETE FROM chat_drafts WHERE conversation_id=$1", c.id)
			s.changed("chat_drafts", id.Company)
		}
		return nil, err
	})
	own := func(r *http.Request, id *Ident) (*madeOrder, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		if !id.moduleOn(sellMod) {
			return nil, forbidden()
		}
		o, err := s.chatOrderBy(r.Context(), "o.id=$1 AND o.company_id=$2", n, id.Company)
		if db.NotFound(err) {
			err = notFound()
		}
		return o, err
	}
	h("POST /api/chat-orders/{id}/retry", "inbox.reply", func(r *http.Request, id *Ident) (any, error) {
		o, err := own(r, id)
		if err != nil {
			return nil, err
		}
		if _, err = s.DB.Sys.Exec(r.Context(), "UPDATE chat_orders SET push='waiting',push_at=now(),push_tries=least(greatest(push_tries,1),2) WHERE id=$1 AND status<>'cancelled' AND push IN ('failed','waiting','held')", o.ID); err != nil {
			return nil, err
		}
		s.pushOne(r.Context(), o.ID, 15*time.Second)
		if o, err = s.chatOrderByID(r.Context(), o.ID); err == nil && o.Push != "done" {
			var why string
			s.DB.Sys.QueryRow(r.Context(), "SELECT push_error FROM chat_orders WHERE id=$1", o.ID).Scan(&why)
			err = &Err{502, "shop", first(why, "The shop has not taken it yet."), ""}
		}
		return nil, err
	})
	h("POST /api/chat-orders/{id}/state", "inbox.reply", func(r *http.Request, id *Ident) (any, error) {
		o, err := own(r, id)
		if err != nil {
			return nil, err
		}
		var in struct{ Status, Tracking, Link string }
		if err = body(r, &in); err != nil {
			return nil, err
		}
		return nil, s.orderState(r.Context(), o, in.Status, "team", in.Tracking, in.Link)
	})
	h("GET /api/chat-services/{id}/times", "inbox.view", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		svc, err := s.service(r.Context(), id.Company, n)
		if err != nil {
			return nil, err
		}
		l, why := s.slots(r.Context(), svc, r.URL.Query().Get("day"))
		out := []M{}
		for _, x := range l {
			out = append(out, M{"time": x.at.Format("15:04"), "free": x.free})
		}
		return M{"times": out, "why": why}, nil
	})
	// For your own system: the state of an order that was made in a chat.
	s.v1("POST /v1/chat-orders/{id}/state", "messages", func(r *http.Request, k *apiKey) (any, error) {
		var in struct {
			Status   string `json:"status"`
			Tracking string `json:"tracking"`
			Link     string `json:"tracking_url"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		o, err := s.chatOrderBy(r.Context(), "o.company_id=$1 AND ('C'||o.id=$2 OR o.id::text=$2 OR o.external_id=$2) AND 'meta'=ANY(c.modules)", k.Company, r.PathValue("id"))
		if db.NotFound(err) {
			return nil, notFound()
		}
		if err != nil {
			return nil, err
		}
		return M{"id": o.ID, "status": in.Status}, s.orderState(r.Context(), o, in.Status, "api", in.Tracking, in.Link)
	})
}

func (s *Server) orderState(ctx context.Context, o *madeOrder, status, by, tracking, link string) error {
	if !slices.Contains(orderStates, status) {
		return badField("status", "Choose a state.")
	}
	if o.Status == "cancelled" && status != "cancelled" {
		return conflict("This is cancelled. Make a new one.")
	}
	if err := httpURL("tracking_url", link); err != nil {
		return err
	}
	if status == "cancelled" {
		if err := s.cancelOrder(ctx, o, by); err != nil {
			return &Err{502, "shop", upper(err.Error()) + ".", ""}
		}
		return nil
	}
	s.setOrder(ctx, o, status, by, &placed{Tracking: cutRunes(tracking, 200), TrackingURL: link})
	return nil
}

// lastAnswers are the details of the last order of this customer, so they need not be typed again.
func (s *Server) lastAnswers(ctx context.Context, company int64, c *conv) map[string]string {
	var b []byte
	m := map[string]string{}
	if s.DB.Sys.QueryRow(ctx, "SELECT data FROM chat_orders WHERE company_id=$1 AND conversation_id=$2 AND data<>'{}' ORDER BY id DESC LIMIT 1", company, c.id).Scan(&b) == nil {
		json.Unmarshal(b, &m)
	}
	for _, k := range []string{"day", "time", "note", "payment"} {
		delete(m, k)
	}
	return m
}
