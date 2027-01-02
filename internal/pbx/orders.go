package pbx

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/voice"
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

	AddressText string

	// What the path of one order adds.
	Address bool   // ask if the address is right before the order counts as confirmed
	Offer   *offer // one more product after that
	Again   bool   // the parcel could not be handed over
}

type offer struct{ Text, Key, Yes, Lang string }

const againGreeting = "Hello {{customer_name}}. This is {{store}}. We could not hand over your order {{order_number}}. Press 1 if we should bring it again. Press 2 if you do not want it. Press 9 to hear this again."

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
	say := map[string]string{"confirm": "Thank you. Your order is confirmed. Goodbye.", "cancel": "Your order is cancelled. Goodbye.", "change": "Thank you. Our team will contact you about the change. Goodbye.", "agent": "Please hold. We are connecting you to our team.", "pay": "Thank you. We have sent you a link to pay. Goodbye."}
	if s.Again {
		say["confirm"], say["cancel"] = "Thank you. We will bring it again. Goodbye.", "Thank you. The parcel goes back to the shop. Goodbye."
	}
	status := map[string]string{"confirm": "confirmed", "cancel": "cancelled", "change": "change_requested", "agent": "agent", "pay": "confirmed"}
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
		// The questions come between the key and the decision. Who hangs up in between has said yes already.
		at, out := "menu", port
		then := func(id string) { line(at, out, id); at, out = id, "next" }
		if (k.Action == "confirm" || k.Action == "pay") && (s.Address || s.Offer != nil) {
			then(node("w"+k.Key, "order", flow.Data{Status: "wish"}))
			end := o
			if s.Offer != nil {
				end = node("f"+k.Key, "order", flow.Data{Status: "offer_said"})
			}
			if s.Address {
				a := node("a"+k.Key, "menu", flow.Data{Prompt: flow.Prompt{Text: or(s.AddressText, "We send it to {{address}}. Press 1 if this address is complete. Press 2 to say your address again."), Lang: s.Lang}, Options: []flow.Option{{Key: "1", Label: "right"}, {Key: "2", Label: "new"}}, Tries: 2, Timeout: 6})
				n := node("n"+k.Key, "order", flow.Data{Status: "address"})
				then(a)
				line(a, "key:1", end)
				line(a, "none", end)
				line(a, "key:2", n)
				line(n, "next", end)
			} else {
				then(end)
			}
			if s.Offer != nil {
				no := "2"
				if s.Offer.Key == no {
					no = "1"
				}
				lang := or(s.Offer.Lang, s.Lang)
				m := node("m"+k.Key, "menu", flow.Data{Prompt: flow.Prompt{Text: s.Offer.Text, Lang: lang}, Options: []flow.Option{{Key: s.Offer.Key, Label: "yes"}, {Key: no, Label: "no"}}, Tries: 1, Timeout: 6})
				y, d := node("y"+k.Key, "order", flow.Data{Status: "offer_taken"}), node("d"+k.Key, "order", flow.Data{Status: "offer_declined"})
				ys := node("t"+k.Key, "say", flow.Data{Prompt: flow.Prompt{Text: or(s.Offer.Yes, "We have added it to your order."), Lang: lang}})
				line(end, "next", m)
				line(m, "key:"+s.Offer.Key, y)
				line(m, "key:"+no, d)
				line(m, "none", d)
				line(y, "next", ys)
				line(ys, "next", o)
				line(d, "next", o)
			}
		} else {
			line(at, out, o)
		}
		if k.Action == "pay" {
			l := node("l"+k.Key, "order", flow.Data{Status: "link"})
			line(o, "next", l)
			line(l, "next", t)
		} else {
			line(o, "next", t)
		}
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

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// orderStep does what the order step of a call flow says. Most words are a decision, the others are something else about the order.
func (x *callIO) orderStep(ctx context.Context, what string) error {
	c := x.c
	note := func(value string) error {
		c.log(x.e, "order", map[string]any{"status": what})
		if x.e.OrderNote == nil {
			return nil
		}
		t, stop := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second) // it counts even when the customer hangs up now
		defer stop()
		if err := x.e.OrderNote(t, c.Order, what, value); err != nil {
			c.log(x.e, "error", map[string]any{"message": err.Error()})
		}
		return nil
	}
	switch what {
	case "wish": // said yes, but questions follow
		c.Vars["_wish"] = "confirmed"
		return nil
	case "offer_said", "offer_taken", "offer_declined", "link":
		return note("")
	case "address":
		said, err := x.address(ctx)
		if said != "" {
			c.Vars["address"] = said
			note(said)
		}
		return err
	}
	if what == "confirmed" && c.Vars["_wish"] != "" {
		what = c.Vars["_wish"]
	}
	delete(c.Vars, "_wish")
	x.e.DecideOrder(c.Order, what, "call")
	c.log(x.e, "order", map[string]any{"status": what})
	return nil
}

// address asks for the address and records it. When the AI can hear, it reads the address back and the customer says if it is right.
func (x *callIO) address(ctx context.Context) (string, error) {
	e, c := x.e, x.c
	var lang, ask, done string
	e.DB.Sys.QueryRow(ctx, "SELECT t.lang,t.address_ask,t.address_done FROM orders o JOIN robocall_templates t ON t.id=order_script(o.company_id,o.template_id,o.store_id,o.client_id) WHERE o.id=$1", c.Order).Scan(&lang, &ask, &done)
	lang, done = or(lang, "en"), or(done, "Thank you, we have written it down.")
	unsure := func(said string) { // somebody has to listen and write it in
		c.Vars["_wish"] = "change_requested"
		x.noteAddress(said)
	}
	said, some := "", false
	for try := range 2 {
		if _, err := x.Play(ctx, flow.Prompt{Text: flow.Fill(or(ask, "Please say your full address after the tone. Then press the hash key."), c.Vars), Lang: lang}, ""); err != nil {
			if some {
				unsure(said)
			}
			return "", err
		}
		name := fmt.Sprintf("c%d/%s/address-%d-%d", c.Company, time.Now().UTC().Format("2006/01/02"), c.ID, try+1)
		secs, file := x.record(name)
		if secs < 2 {
			os.Remove(file)
			if !c.cust.Alive() {
				if some {
					unsure(said)
				}
				return "", errHangup
			}
			continue
		}
		some = true
		e.DB.Sys.Exec(e.ctx, "INSERT INTO recordings(company_id,call_id,kind,path,seconds) VALUES($1,$2,'address',$3,$4)", c.Company, c.ID, name+".wav", secs)
		if said = x.written(context.WithoutCancel(ctx), file); said == "" || !c.cust.Alive() {
			break
		}
		k, err := x.Play(ctx, flow.Prompt{Text: "We wrote down: " + said + ". Press 1 if this is right. Press 2 to say it again.", Lang: lang}, "12")
		if err == nil && k == "" {
			k, err = x.Digits(ctx, 1, 6*time.Second)
		}
		if err != nil {
			unsure(said)
			return "", err
		}
		if k == "1" {
			_, err = x.Play(ctx, flow.Prompt{Text: done, Lang: lang}, "")
			return said, err
		}
	}
	if !some {
		return "", nil
	}
	unsure(said)
	_, err := x.Play(ctx, flow.Prompt{Text: done, Lang: lang}, "")
	return "", err
}

// record keeps what the customer says until they press the hash key or are silent.
func (x *callIO) record(name string) (secs int, file string) {
	e := x.e
	file = filepath.Join(e.Cfg.RecordingsDir, filepath.FromSlash(name)+".wav")
	ch := e.expect("rec:" + name)
	defer e.unexpect("rec:" + name)
	if e.ARI.Post(e.ctx, "/channels/"+x.c.cust.ID+"/record", Q{"name": name, "format": "wav", "maxDurationSeconds": "60", "maxSilenceSeconds": "4", "beep": "true", "terminateOn": "#", "ifExists": "overwrite"}) != nil {
		return 0, file
	}
	select {
	case ev := <-ch:
		if ev.Type == "RecordingFinished" {
			secs = ev.Recording.Duration
		}
	case <-time.After(80 * time.Second):
	}
	return secs, file
}

// noteAddress keeps an address that nobody has checked. A person listens to the recording.
func (x *callIO) noteAddress(said string) {
	if x.e.OrderNote != nil {
		x.e.OrderNote(x.e.ctx, x.c.Order, "address_said", said)
	}
	x.c.log(x.e, "order", map[string]any{"status": "address"})
}

// written gives the words of a recording, or nothing when no AI that hears is set up.
func (x *callIO) written(ctx context.Context, file string) string {
	if x.e.Office == nil {
		return ""
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	pcm, rate, err := voice.Samples(b)
	if err != nil {
		return ""
	}
	if rate == 8000 {
		pcm = voice.Double(pcm)
	}
	t, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	said, err := x.e.Office.HearCaller(t, x.c.Company, x.c.ID, voice.WAV(pcm, 16000))
	if err != nil {
		x.c.log(x.e, "error", map[string]any{"message": err.Error()})
	}
	return strings.Join(strings.Fields(said), " ")
}

// SayTo calls a number and only says something, such as a code. It returns how the call ended.
func (e *Engine) SayTo(company, client int64, number, caller, source string, p flow.Prompt, started func(call int64)) (string, error) {
	var broken error // a call without a voice helps nobody
	c, err := e.dialCustomer(outbound{company: company, client: client, number: number, caller: caller, source: source, ring: 35, prepare: func(c *Call) { started(c.ID) }, then: func(c *Call) error {
		time.Sleep(600 * time.Millisecond)
		x := &callIO{e: e, c: c}
		var m []string
		if m, broken = x.media(p); broken != nil {
			return broken
		}
		_, err := e.play(c.cust.ctx, c.cust, m, "")
		return err
	}})
	if broken != nil {
		return "", broken
	}
	if c == nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.answeredAt.IsZero() && c.result == "" {
		return "failed", err
	}
	return c.result, nil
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
	vars  map[string]any
	kind  string
	own   bool   // the order or its path chose the script
	ask   string // when to ask for the address
	ok    bool   // the address is complete
	risk  int
	link  string
	offer *offer
	item  string
	price float64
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
	v["order_kind"], v["risk"], v["address_ok"], v["order_link"], v["offer_item"], v["offer_price"] = o.kind, strconv.Itoa(o.risk), map[bool]string{true: "yes", false: "no"}[o.ok], o.link, o.item, ""
	if o.item != "" {
		v["offer_price"] = strconv.FormatFloat(o.price, 'f', -1, 64)
	}
	return v
}

func (e *Engine) script(company, id int64) *Script {
	s := &Script{}
	var q, f, a *int64
	where := "id=$2"
	if id == 0 {
		where = "$2=0 ORDER BY is_default DESC, id LIMIT 1"
	}
	if e.DB.Sys.QueryRow(e.ctx, "SELECT id,ai_agent_id,lang,greeting,keys,queue_id,flow_id,repeat_times,caller_id,max_attempts,retry_minutes,to_char(window_start,'HH24:MI'),to_char(window_end,'HH24:MI'),address_text FROM robocall_templates WHERE company_id=$1 AND "+where, company, id).
		Scan(&s.ID, &a, &s.Lang, &s.Greeting, &s.Keys, &q, &f, &s.Repeat, &s.Caller, &s.Attempts, &s.Retry, &s.From, &s.To, &s.AddressText) != nil {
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

// orderTick calls the next orders, some of each company, so that one with many does not keep the others waiting.
func (e *Engine) orderTick() {
	rows, err := e.DB.Sys.Query(e.ctx, `SELECT o.id,o.company_id,coalesce(o.store_id,0),coalesce(o.contact_id,0),coalesce(o.template_id,s.template_id,k.template_id,0),o.template_id IS NOT NULL,coalesce(o.client_id,0),coalesce(k.caller_id,''),o.number,o.customer_name,o.phone,o.amount::float8,o.currency,o.address,coalesce(k.name,s.name,c.name),o.items,o.variables,o.kind,coalesce(p.ask_address,'bad'),o.address_ok,o.risk,coalesce(o.link,''),coalesce(f.text,''),coalesce(f.yes_key,''),coalesce(f.yes_text,''),coalesce(f.lang,''),coalesce(f.item,''),coalesce(f.price,0)::float8
		FROM orders o JOIN companies c ON c.id=o.company_id AND c.status<>'suspended' AND 'robocall'=ANY(c.modules) LEFT JOIN stores s ON s.id=o.store_id LEFT JOIN clients k ON k.id=o.client_id LEFT JOIN order_paths p ON p.id=o.path_id LEFT JOIN order_offers f ON f.id=o.offer_id AND f.active AND o.offer_state='' WHERE coalesce(k.status,'active')='active' AND o.id IN (SELECT id FROM (SELECT id,row_number() OVER (PARTITION BY company_id ORDER BY next_attempt_at,id) AS n FROM orders WHERE status='pending' AND next_attempt_at<=now()) x WHERE n<=25) ORDER BY o.next_attempt_at LIMIT 1000`)
	if err != nil {
		return
	}
	list := []*robo{}
	for rows.Next() {
		o := &robo{}
		var items, vars json.RawMessage
		f := offer{}
		if rows.Scan(&o.id, &o.company, &o.store, &o.contact, &o.template, &o.own, &o.client, &o.caller, &o.number, &o.name, &o.phone, &o.amount, &o.currency, &o.address, &o.storeN, &items, &vars, &o.kind, &o.ask, &o.ok, &o.risk, &o.link, &f.Text, &f.Key, &f.Yes, &f.Lang, &o.item, &o.price) == nil {
			if f.Text != "" && o.kind == "order" {
				o.offer = &f
			}
			if o.link != "" {
				o.link = e.Cfg.PublicURL + "/o/" + o.link
			}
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
		s.Offer, s.Again = o.offer, o.kind == "undelivered"
		s.Address = o.kind == "order" && o.address != "" && (o.ask == "always" || o.ask == "bad" && !o.ok) || o.kind == "order" && o.address == "" && o.ask != "never" && !o.ok
		if s.Again && !o.own { // the words of a new order do not fit here
			s.Greeting, s.Keys, s.Flow, s.AI, s.Lang = againGreeting, nil, 0, 0, "en"
		}
		if o.address == "" && s.Address {
			s.AddressText = "Your order has no address yet. Press 2 to say your address, or 1 to go on without it."
		}
		if !InWindow(time.Now(), co.Timezone, s.From, s.To, nil) { // it leaves the front of the line, so that others are not kept waiting
			e.DB.Sys.Exec(e.ctx, "UPDATE orders SET hold='quiet', next_attempt_at=now()+interval '1 minute' WHERE id=$1 AND status='pending'", o.id)
			continue
		}
		if err := e.canPayOrder(o); err != nil { // the order waits, no try is used up
			e.DB.Sys.Exec(e.ctx, "UPDATE orders SET hold=$2, next_attempt_at=now()+interval '30 seconds' WHERE id=$1 AND status='pending'", o.id, holdFor(err))
			continue
		}
		if _, ok := e.CallerFor(o.company, cmp.Or(o.caller, s.Caller), o.phone); !ok { // every number rests
			e.DB.Sys.Exec(e.ctx, "UPDATE orders SET hold='callers', next_attempt_at=now()+interval '5 minutes' WHERE id=$1 AND status='pending'", o.id)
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

// wish is what the customer chose before the last questions, when no step has stored it yet.
func (c *Call) wish() string {
	if c == nil {
		return ""
	}
	return c.Vars["_wish"]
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
	c, _ := e.dialCustomer(out)
	if c != nil && c.result == "no_balance" { // it ran out between the check and the call
		e.DB.Sys.Exec(e.ctx, "UPDATE orders SET status='pending', attempts=greatest(attempts-1,0), hold='balance', next_attempt_at=now()+interval '30 seconds' WHERE id=$1 AND status='calling'", o.id)
		return
	}
	if w := c.wish(); w != "" { // said yes and hung up during the questions
		e.DecideOrder(o.id, w, "call")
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
	tag, err := e.DB.Sys.Exec(e.ctx, "UPDATE orders SET status=$2, decided_at=CASE WHEN $2 IN ('confirmed','cancelled','change_requested') THEN now() ELSE decided_at END WHERE id=$1 AND status<>$2 AND ($3<>'system' OR status IN ('pending','calling'))", id, status, by)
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
