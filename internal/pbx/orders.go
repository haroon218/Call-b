package pbx

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/haroon218/call-b/internal/flow"
)

// KeyAction is what one key does in an order confirmation call.
type KeyAction struct {
	Key    string `json:"key"`
	Action string `json:"action"`
	Say    string `json:"say"`
}

type Script struct {
	ID       int64
	Lang     string
	Greeting string
	Keys     []KeyAction
	Queue    int64
	Flow     int64
	AI       int64 // an AI makes the call instead
	Repeat   int
	Caller   string
	Attempts int
	Retry    int
	From, To string
}

// Graph turns a script into a call flow, so robo calls run on the same engine as every other call.
func (s *Script) Graph() *flow.Graph {
	g := &flow.Graph{}
	node := func(id, typ string, d any) string {
		b, _ := json.Marshal(d)
		g.Nodes = append(g.Nodes, flow.Node{ID: id, Type: typ, Data: b})
		return id
	}
	line := func(from, port, to string) { g.Edges = append(g.Edges, flow.Edge{From: from, Port: port, To: to}) }
	keys := s.Keys
	if len(keys) == 0 {
		keys = []KeyAction{{"1", "confirm", ""}, {"2", "cancel", ""}, {"9", "repeat", ""}}
		if s.Queue != 0 {
			keys = append(keys, KeyAction{"3", "agent", ""})
		}
	}
	opts := []flow.Option{}
	for _, k := range keys {
		opts = append(opts, flow.Option{Key: k.Key, Label: k.Action})
	}
	node("start", "start", nil)
	node("menu", "menu", flow.Data{Prompt: flow.Prompt{Text: s.Greeting, Lang: s.Lang}, Options: opts, Tries: s.Repeat, Timeout: 6})
	node("bye", "hangup", nil)
	line("start", "next", "menu")
	line("menu", "none", "bye")
	say := map[string]string{"confirm": "Thank you. Your order is confirmed. Goodbye.", "cancel": "Your order is cancelled. Goodbye.", "change": "Thank you. Our team will contact you about the change. Goodbye.", "agent": "Please hold. We are connecting you to our team."}
	status := map[string]string{"confirm": "confirmed", "cancel": "cancelled", "change": "change_requested", "agent": "agent"}
	for _, k := range keys {
		port := "key:" + k.Key
		if k.Action == "repeat" {
			line("menu", port, "menu")
			continue
		}
		text := k.Say
		if text == "" {
			text = say[k.Action]
		}
		o, t := node("o"+k.Key, "order", flow.Data{Status: status[k.Action]}), node("s"+k.Key, "say", flow.Data{Prompt: flow.Prompt{Text: text, Lang: s.Lang}})
		line("menu", port, o)
		line(o, "next", t)
		if k.Action == "agent" && s.Queue != 0 {
			q := node("q"+k.Key, "queue", flow.Data{Queue: s.Queue, Priority: 20})
			line(t, "next", q)
			line(q, "after", "bye")
			line(q, "timeout", "bye")
			line(q, "full", "bye")
		} else {
			line(t, "next", "bye")
		}
	}
	return g
}

type robo struct {
	id, company, store, contact int64
	template, client            int64
	caller                      string // the customer's own caller ID
	number, name, phone         string
	amount                      float64
	currency, address, storeN   string
	items                       []struct {
		Name string `json:"name"`
		Qty  int    `json:"qty"`
	}
	vars map[string]any
}

// Vars are the values a script can use.
func (o *robo) Vars() map[string]string {
	v := map[string]string{}
	for k, x := range o.vars {
		v[k] = fmt.Sprint(x)
	}
	its := []string{}
	for _, i := range o.items {
		if i.Qty > 1 {
			its = append(its, fmt.Sprintf("%d %s", i.Qty, i.Name))
		} else {
			its = append(its, i.Name)
		}
	}
	v["customer_name"], v["name"], v["order_number"], v["currency"], v["address"], v["store"] = o.name, o.name, o.number, o.currency, o.address, o.storeN
	v["amount"] = strconv.FormatFloat(o.amount, 'f', -1, 64)
	v["items"] = csvJoin(its, 3)
	return v
}

func (e *Engine) script(company, id int64) *Script {
	s := &Script{}
	var q, f, a *int64
	where := "id=$2"
	if id == 0 {
		where = "$2=0 ORDER BY is_default DESC, id LIMIT 1"
	}
	if e.DB.Sys.QueryRow(e.ctx, "SELECT id,ai_agent_id,lang,greeting,keys,queue_id,flow_id,repeat_times,caller_id,max_attempts,retry_minutes,to_char(window_start,'HH24:MI'),to_char(window_end,'HH24:MI') FROM robocall_templates WHERE company_id=$1 AND "+where, company, id).
		Scan(&s.ID, &a, &s.Lang, &s.Greeting, &s.Keys, &q, &f, &s.Repeat, &s.Caller, &s.Attempts, &s.Retry, &s.From, &s.To) != nil {
		return nil
	}
	if q != nil {
		s.Queue = *q
	}
	if f != nil {
		s.Flow = *f
	}
	if a != nil {
		s.AI = *a
	}
	return s
}

func (e *Engine) orderLoop() {
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
		if e.Online() {
			e.guard(e.orderTick)
		}
	}
}

func (e *Engine) orderTick() {
	rows, err := e.DB.Sys.Query(e.ctx, `SELECT o.id,o.company_id,coalesce(o.store_id,0),coalesce(o.contact_id,0),coalesce(o.template_id,s.template_id,k.template_id,0),coalesce(o.client_id,0),coalesce(k.caller_id,''),o.number,o.customer_name,o.phone,o.amount::float8,o.currency,o.address,coalesce(k.name,s.name,c.name),o.items,o.variables
		FROM orders o JOIN companies c ON c.id=o.company_id AND c.status<>'suspended' AND 'robocall'=ANY(c.modules) LEFT JOIN stores s ON s.id=o.store_id LEFT JOIN clients k ON k.id=o.client_id WHERE coalesce(k.status,'active')='active' AND o.status='pending' AND o.next_attempt_at<=now() ORDER BY o.next_attempt_at LIMIT 100`)
	if err != nil {
		return
	}
	list := []*robo{}
	for rows.Next() {
		o := &robo{}
		var items, vars json.RawMessage
		if rows.Scan(&o.id, &o.company, &o.store, &o.contact, &o.template, &o.client, &o.caller, &o.number, &o.name, &o.phone, &o.amount, &o.currency, &o.address, &o.storeN, &items, &vars) == nil {
			json.Unmarshal(items, &o.items)
			json.Unmarshal(vars, &o.vars)
			list = append(list, o)
		}
	}
	rows.Close()
	started := map[int64]int{}
	for _, o := range list {
		co, err := e.company(o.company)
		if err != nil {
			continue
		}
		// Robo calls leave a fifth of the lines (at least one) for people.
		if e.liveCalls(o.company)+started[o.company] >= max(1, co.MaxChannels-max(1, co.MaxChannels/5)) {
			continue
		}
		s := e.script(o.company, o.template)
		if s == nil {
			e.DB.Sys.Exec(e.ctx, "UPDATE orders SET next_attempt_at=now()+interval '5 minutes' WHERE id=$1", o.id)
			continue
		}
		if !InWindow(time.Now(), co.Timezone, s.From, s.To, nil) {
			continue
		}
		if err := e.canPayOrder(o); err != nil { // the order waits, no try is used up
			e.DB.Sys.Exec(e.ctx, "UPDATE orders SET hold=$2, next_attempt_at=now()+interval '30 seconds' WHERE id=$1 AND status='pending'", o.id, holdFor(err))
			continue
		}
		var blocked bool
		e.DB.Sys.QueryRow(e.ctx, "SELECT exists(SELECT 1 FROM dnc WHERE company_id=$1 AND phone=$2)", o.company, Norm(o.phone, co.Country)).Scan(&blocked)
		if blocked {
			e.DecideOrder(o.id, "failed", "system")
			continue
		}
		tag, _ := e.DB.Sys.Exec(e.ctx, "UPDATE orders SET status='calling', attempts=attempts+1, hold='' WHERE id=$1 AND status='pending'", o.id)
		if tag.RowsAffected() == 0 {
			continue
		}
		started[o.company]++
		go e.guard(func() { e.callOrder(o, s) })
	}
}

// canPayOrder checks the balances before an order is called.
func (e *Engine) canPayOrder(o *robo) error {
	ls := e.lines(o.company, o.phone, "")
	if len(ls) == 0 {
		if e.Blocked(o.company, o.client) {
			return ErrBalance
		}
		return nil
	}
	_, err := e.quote(o.company, o.client, ls[0].trunk, "orders", "out", o.phone)
	return err
}

func (e *Engine) callOrder(o *robo, s *Script) {
	caller := s.Caller
	if o.caller != "" {
		caller = o.caller
	}
	out := outbound{company: o.company, number: o.phone, source: "order", caller: caller, ring: 35, order: o.id, client: o.client, contact: o.contact, vars: o.Vars()}
	out.prepare = func(c *Call) { e.DB.Sys.Exec(e.ctx, "UPDATE orders SET last_call_id=$2 WHERE id=$1", o.id, c.ID) }
	out.then = func(c *Call) error {
		if s.AI != 0 { // when the AI cannot, the keys below do it
			port, err := e.toAI(c, s.AI)
			if err != nil || port == "done" {
				return err
			}
			if port == "person" {
				return e.toPerson(c, s.AI)
			}
		}
		g := s.Graph()
		if s.Flow != 0 {
			f, err := e.loadFlow(o.company, s.Flow)
			if err != nil {
				return err
			}
			g = f
		}
		return e.playFlow(c, g)
	}
	if c, _ := e.dialCustomer(out); c != nil && c.result == "no_balance" { // it ran out between the check and the call
		e.DB.Sys.Exec(e.ctx, "UPDATE orders SET status='pending', attempts=greatest(attempts-1,0), hold='balance', next_attempt_at=now()+interval '30 seconds' WHERE id=$1 AND status='calling'", o.id)
		return
	}
	// Still "calling" means that the customer made no choice.
	var last bool
	if e.DB.Sys.QueryRow(e.ctx, "UPDATE orders SET status=CASE WHEN attempts>=$2 THEN 'calling' ELSE 'pending' END, next_attempt_at=now()+make_interval(mins=>$3) WHERE id=$1 AND status='calling' RETURNING status='calling'", o.id, s.Attempts, s.Retry).Scan(&last) == nil && last {
		e.DecideOrder(o.id, "no_answer", "system")
	}
}

// decideOrder stores the customer's choice.
func (e *Engine) DecideOrder(id int64, status, by string) {
	if !slices.Contains([]string{"confirmed", "cancelled", "change_requested", "agent", "no_answer", "failed"}, status) {
		return
	}
	tag, err := e.DB.Sys.Exec(e.ctx, "UPDATE orders SET status=$2, decided_at=CASE WHEN $2 IN ('confirmed','cancelled','change_requested') THEN now() ELSE decided_at END WHERE id=$1 AND status<>$2", id, status)
	if err != nil || tag.RowsAffected() == 0 {
		return
	}
	if e.OnOrder != nil {
		go e.guard(func() { e.OnOrder(id, by) })
	}
}

// holdFor is the short word for what an order waits for.
func holdFor(err error) string {
	switch {
	case errors.Is(err, ErrBalance):
		return "balance"
	case errors.Is(err, ErrBarred):
		return "barred"
	}
	return "price"
}
