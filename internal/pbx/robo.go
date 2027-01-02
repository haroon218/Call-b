package pbx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/flow"
)

// Robo calls of campaigns, reminders and other systems: the call says something, the person presses a key or talks to an AI or an agent.

// RoboActions is what a key can do.
var RoboActions = []string{"yes", "no", "agent", "sms", "repeat", "stop"}

type RoboKey struct {
	Key    string `json:"key"`
	Action string `json:"action"`
	Label  string `json:"label,omitempty"` // what it means to the team, for the report
	Say    string `json:"say,omitempty"`
	Text   string `json:"text,omitempty"` // the SMS that this key sends
	Tag    string `json:"tag,omitempty"`  // for the contact
}

type RoboScript struct {
	Text     string    `json:"text,omitempty"`
	Lang     string    `json:"lang,omitempty"`
	Audio    int64     `json:"audio_id,omitempty"`
	Keys     []RoboKey `json:"keys,omitempty"`
	Times    int       `json:"times,omitempty"` // how often it is said when nobody presses a key
	Queue    int64     `json:"queue_id,omitempty"`
	Flow     int64     `json:"flow_id,omitempty"` // a call flow instead of all this
	Caller   string    `json:"caller_id,omitempty"`
	Attempts int       `json:"attempts,omitempty"`
	Retry    int       `json:"retry_minutes,omitempty"`
	Machine  string    `json:"machine,omitempty"` // when an answering machine picks up: "" talk anyway, hang up, or leave a message
	Message  string    `json:"machine_text,omitempty"`
}

type roboPerson struct {
	ID, Outreach, Company, Contact int64
	Turn, Phone, Name              string
	Tries                          int
	S                              RoboScript
	Vars                           map[string]string
	Zone                           string
	From, To, PerHour              int
	Days                           []int32
	On                             bool
}

func (e *Engine) roboLoop() {
	// Calls that ran when the server stopped are tried again.
	e.DB.Sys.Exec(e.ctx, "UPDATE outreach_people p SET status='pending',next_at=now()+interval '1 minute' FROM outreach o WHERE o.id=p.outreach_id AND o.channel='call' AND p.status='working'")
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
		if e.Online() {
			e.guard(e.roboTick)
		}
	}
}

func (e *Engine) roboTick() {
	rows, err := e.DB.Sys.Query(e.ctx, `SELECT o.id,o.company_id,o.content,c.timezone,o.from_hour,o.to_hour,o.weekdays,o.per_hour,o.status='running',(SELECT count(*) FROM outreach_people y WHERE y.outreach_id=o.id AND y.sent_at>now()-interval '1 hour')
		FROM outreach o JOIN companies c ON c.id=o.company_id AND c.status<>'suspended' AND 'outreach'=ANY(c.modules)
		WHERE o.channel='call' AND EXISTS (SELECT 1 FROM outreach_people p WHERE p.outreach_id=o.id AND p.status='pending' AND p.next_at<=now() AND (o.status='running' OR p.turn LIKE 'test%')) ORDER BY o.kind IN ('demand','step') DESC,o.id`)
	if err != nil {
		slog.Error("robo calls", "err", err)
		return
	}
	type camp struct {
		roboPerson
		used int
	}
	list := []*camp{}
	for rows.Next() {
		o := &camp{}
		var b []byte
		if rows.Scan(&o.Outreach, &o.Company, &b, &o.Zone, &o.From, &o.To, &o.Days, &o.PerHour, &o.On, &o.used) == nil && json.Unmarshal(b, &o.S) == nil {
			list = append(list, o)
		}
	}
	rows.Close()
	for _, o := range list {
		co, err := e.company(o.Company)
		if err != nil {
			continue
		}
		real := o.On && InWindow(time.Now(), o.Zone, fmt.Sprintf("%02d:00", o.From), fmt.Sprintf("%02d:00", o.To), o.Days)
		// Like calls for orders, they leave a fifth of the lines (at least one) for people.
		room := max(1, co.MaxChannels-max(1, co.MaxChannels/5)) - e.liveCalls(o.Company)
		if o.PerHour > 0 && real {
			room = min(room, o.PerHour-o.used)
		}
		if room <= 0 {
			continue
		}
		if _, ok := e.CallerFor(o.Company, o.S.Caller, ""); !ok { // every number rests
			continue
		}
		if real {
			e.DB.Sys.Exec(e.ctx, "UPDATE outreach_people p SET status='skipped',error='Got enough offers lately.' FROM outreach x WHERE x.id=p.outreach_id AND x.kind='campaign' AND NOT x.past_limit AND p.id = ANY(ARRAY(SELECT id FROM outreach_people WHERE outreach_id=$1 AND status='pending' AND tries=0 AND next_at<=now() AND turn NOT LIKE 'test%' ORDER BY next_at,id LIMIT 20)) AND p.contact_id IS NOT NULL AND NOT may_touch(p.company_id,p.contact_id)", o.Outreach)
		}
		rows, err := e.DB.Sys.Query(e.ctx, `WITH p AS (UPDATE outreach_people SET status='working',tries=tries+1,next_at=now(),sent_at=now() WHERE id = ANY(ARRAY(SELECT id FROM outreach_people WHERE outreach_id=$1 AND status='pending' AND next_at<=now() AND (turn LIKE 'test%' OR $3) ORDER BY turn LIKE 'test%' DESC,next_at,id LIMIT $2 FOR UPDATE SKIP LOCKED)) RETURNING *)
			SELECT p.id,coalesce(p.contact_id,0),p.turn,p.address,p.name,p.tries,p.vars,coalesce(k.email,''),coalesce(k.city,''),coalesce(k.organization,''),coalesce(k.custom,'{}') FROM p LEFT JOIN contacts k ON k.id=p.contact_id`, o.Outreach, min(room, 10), real)
		if err != nil {
			slog.Error("robo calls", "err", err)
			continue
		}
		go1 := []*roboPerson{}
		for rows.Next() {
			p := o.roboPerson
			var email, city, org string
			var given map[string]string
			var own map[string]any
			if rows.Scan(&p.ID, &p.Contact, &p.Turn, &p.Phone, &p.Name, &p.Tries, &given, &email, &city, &org, &own) != nil {
				continue
			}
			p.Vars = map[string]string{"name": p.Name, "customer_name": p.Name, "first_name": strings.SplitN(strings.TrimSpace(p.Name), " ", 2)[0], "email": email, "city": city, "organization": org, "company": co.Name}
			for k, v := range own {
				if v != nil {
					p.Vars[k] = fmt.Sprint(v)
				}
			}
			for k, v := range given {
				p.Vars[k] = v
			}
			go1 = append(go1, &p)
		}
		rows.Close()
		for _, p := range go1 {
			go e.guard(func() { e.roboCall(p) })
		}
		if len(go1) > 0 {
			e.Hub.ToPerm(o.Company, "outreach.view", "outreach", map[string]any{"id": o.Outreach})
		}
	}
}

func (e *Engine) roboEnd(p *roboPerson, status, why string) {
	e.DB.Sys.Exec(e.ctx, "UPDATE outreach_people SET status=$2,error=$3 WHERE id=$1 AND status='working'", p.ID, status, why)
	e.Hub.ToPerm(p.Company, "outreach.view", "outreach", map[string]any{"id": p.Outreach})
}

func (e *Engine) roboCall(p *roboPerson) {
	co, err := e.company(p.Company)
	if err != nil {
		return
	}
	test := strings.HasPrefix(p.Turn, "test")
	var no bool
	if e.DB.Sys.QueryRow(e.ctx, "SELECT exists(SELECT 1 FROM dnc WHERE company_id=$1 AND phone=$2)", p.Company, Norm(p.Phone, co.Country)).Scan(&no); no && !test {
		e.roboEnd(p, "skipped", "Is on the do-not-call list.")
		return
	}
	s := &p.S
	choice := ""
	out := outbound{company: p.Company, number: p.Phone, source: "robo", caller: s.Caller, ring: 35, contact: p.Contact, vars: p.Vars, amd: s.Machine != "" && !test}
	out.prepare = func(c *Call) { e.DB.Sys.Exec(e.ctx, "UPDATE outreach_people SET call_id=$2 WHERE id=$1", p.ID, c.ID) }
	if s.Machine == "message" && strings.TrimSpace(s.Message) != "" {
		out.machine = &flow.Prompt{Text: flow.Fill(s.Message, p.Vars), Lang: s.Lang}
	}
	out.then = func(c *Call) error {
		if s.Flow != 0 {
			g, err := e.loadFlow(p.Company, s.Flow)
			if err != nil {
				return err
			}
			c.FlowID = s.Flow
			e.DB.Sys.Exec(e.ctx, "UPDATE calls SET flow_id=$2 WHERE id=$1", c.ID, s.Flow)
			return e.playFlow(c, g)
		}
		return e.roboTalk(c, p, &choice)
	}
	c, err := e.dialCustomer(out)
	result, up := "failed", false
	if c != nil && s.Flow != 0 {
		e.DB.Sys.Exec(e.ctx, "UPDATE outreach_people SET got=$2 WHERE id=$1", p.ID, c.Vars)
	}
	if c != nil {
		c.mu.Lock()
		result, up = c.result, !c.answeredAt.IsZero()
		c.mu.Unlock()
	}
	switch {
	case result == "no_balance" || errors.Is(err, ErrBalance): // it waits, and no try is used up
		e.DB.Sys.Exec(e.ctx, "UPDATE outreach_people SET status='pending',tries=greatest(tries-1,0),next_at=now()+interval '5 minutes',sent_at=NULL,error='The balance is used up.' WHERE id=$1 AND status='working'", p.ID)
	case errors.Is(err, ErrNoPrice) || errors.Is(err, ErrBarred) || c == nil:
		why := "The number could not be called."
		if err != nil {
			why = err.Error()
		}
		e.roboEnd(p, "failed", why)
	case result == "machine" && s.Machine == "message":
		e.DB.Sys.Exec(e.ctx, "UPDATE outreach_people SET choice='machine' WHERE id=$1", p.ID)
		e.roboEnd(p, "answered", "")
	case up && result != "machine":
		e.roboEnd(p, "answered", "")
	case !test && p.Tries < max(s.Attempts, 1):
		e.DB.Sys.Exec(e.ctx, "UPDATE outreach_people SET status='pending',next_at=now()+make_interval(mins=>$2) WHERE id=$1 AND status='working'", p.ID, max(s.Retry, 1))
	default:
		e.roboEnd(p, "no_answer", map[bool]string{true: "An answering machine picked up."}[result == "machine"])
	}
	if up || result != "" {
		var state string
		if e.DB.Sys.QueryRow(e.ctx, "SELECT status FROM outreach_people WHERE id=$1", p.ID).Scan(&state); state == "answered" || state == "no_answer" || state == "failed" {
			e.Emit(p.Company, "robo_call.ended", map[string]any{"id": p.ID, "campaign_id": p.Outreach, "contact_id": nullID(p.Contact), "name": p.Name, "phone": p.Phone, "status": state, "choice": choice})
		}
	}
}

func nullID(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}

// roboTalk says the text and does what the pressed key means.
func (e *Engine) roboTalk(c *Call, p *roboPerson, choice *string) error {
	if err := e.answer(c, c.cust); err != nil {
		return err
	}
	c.setStatus(e, "ivr")
	s, x, ctx := &p.S, &callIO{e: e, c: c}, c.cust.ctx
	time.Sleep(500 * time.Millisecond) // people say hello first
	keys, does := "", map[string]RoboKey{}
	for _, k := range s.Keys {
		keys += k.Key
		does[k.Key] = k
	}
	say := func(t string) error {
		if strings.TrimSpace(t) == "" {
			return nil
		}
		_, err := x.Play(ctx, flow.Prompt{Text: flow.Fill(t, p.Vars), Lang: s.Lang}, "")
		return err
	}
	main := flow.Prompt{Text: flow.Fill(s.Text, p.Vars), Lang: s.Lang, Audio: s.Audio}
	for left := min(max(s.Times, 1), 5); left > 0; left-- {
		key, err := x.Play(ctx, main, keys)
		if err != nil {
			return err
		}
		if keys == "" {
			return nil
		}
		if key == "" {
			if key, err = x.Digits(ctx, 1, 6*time.Second); err != nil {
				return err
			}
		}
		k, ok := does[key]
		if !ok {
			continue
		}
		c.log(e, "robo_key", map[string]any{"key": key, "action": k.Action, "label": k.Label})
		if k.Action == "repeat" {
			left = min(left+1, 5) // hearing it again uses up no turn
			if s.Times < 10 {
				s.Times++
				continue
			}
			return nil
		}
		*choice = k.Action
		e.DB.Sys.Exec(e.ctx, "UPDATE outreach_people SET pressed=$2,choice=$3 WHERE id=$1", p.ID, key, k.Action)
		id, _ := x.who()
		if k.Tag != "" && id != 0 {
			x.Tag(ctx, k.Tag)
		}
		e.Emit(p.Company, "robo_call.answered", map[string]any{"id": p.ID, "campaign_id": p.Outreach, "contact_id": nullID(id), "name": p.Name, "phone": p.Phone, "key": key, "choice": k.Action, "label": k.Label})
		usual := map[string]string{"yes": "Thank you. Goodbye.", "no": "Thank you. Goodbye.", "agent": "Please hold. We are connecting you to our team.", "sms": "Thank you. We have sent you a message. Goodbye.", "stop": "All right. We will not call you again. Goodbye."}[k.Action]
		switch k.Action {
		case "sms":
			if e.Office == nil {
				return errNoOffice
			}
			if err := e.Office.SendSMS(e.ctx, p.Company, id, p.Phone, flow.Fill(k.Text, p.Vars), "robo"); err != nil {
				c.log(e, "error", map[string]any{"message": err.Error()})
				usual = "We could not send the message. Goodbye."
				k.Say = ""
			}
		case "stop":
			e.DB.Sys.Exec(e.ctx, "INSERT INTO dnc(company_id,phone,reason) VALUES($1,$2,'Pressed a key in a robo call') ON CONFLICT DO NOTHING", p.Company, Norm(p.Phone, c.co.Country))
			e.DB.Sys.Exec(e.ctx, "UPDATE outreach_people SET stopped_at=now() WHERE id=$1", p.ID)
		}
		if err := say(or(k.Say, usual)); err != nil {
			return err
		}
		if k.Action == "agent" && s.Queue != 0 {
			_, err := x.Queue(ctx, s.Queue, 20)
			return err
		}
		return nil
	}
	return nil
}

func (x *callIO) SMS(ctx context.Context, to, text string) error {
	if x.e.Office == nil {
		return errNoOffice
	}
	id, _ := x.who()
	if to = strings.TrimSpace(to); to == "" {
		to = x.c.Caller()
	} else {
		id = 0
	}
	ctx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	return x.e.Office.SendSMS(ctx, x.c.Company, id, to, text, "flow")
}
