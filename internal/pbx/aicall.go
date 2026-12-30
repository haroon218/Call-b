package pbx

import (
	"context"
	"errors"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"log/slog"
	"maps"
	"net"
	"strings"
	"sync/atomic"
	"time"

	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/voice"
)

// AICall is what an AI gets to work with while it talks to a caller.
type AICall struct {
	ID, Company, Agent               int64
	Contact, Order, Campaign         int64
	Phone, Name, Dir, Source, Dialed string
	Via                              string // phone, whatsapp or web
	Chat                             int64  // the conversation of a WhatsApp caller
	Brief                            int64  // the campaign that tells what to say. Campaign is 0 in a test call
	Vars                             map[string]string
	Sound                            *voice.Stream
	Keys                             <-chan string
	Taken                            atomic.Bool // a colleague takes the call over
	e                                *Engine
	c                                *Call
}

// Who tells who the caller is, as far as it is known now.
func (x *AICall) Who() (int64, string) {
	x.c.mu.Lock()
	defer x.c.mu.Unlock()
	return x.c.contact, x.c.name
}

// Know tells the call who the caller is.
func (x *AICall) Know(contact int64, name string) {
	x.c.mu.Lock()
	if contact != 0 {
		x.c.contact = contact
	}
	if name != "" {
		x.c.name = name
	}
	x.c.mu.Unlock()
	if contact != 0 {
		x.e.DB.Sys.Exec(x.e.ctx, "UPDATE calls SET contact_id=$2 WHERE id=$1", x.ID, contact)
	}
	x.e.show(x.c)
}

// Heard notes that the person said something.
func (x *AICall) Heard() {
	x.c.mu.Lock()
	x.c.heard = true
	x.c.mu.Unlock()
}

// Machine notes that an answering machine picked up.
func (x *AICall) Machine() {
	x.c.mu.Lock()
	x.c.result = "machine"
	x.c.mu.Unlock()
	x.c.log(x.e, "machine_check", map[string]any{"result": "MACHINE", "by": "ai"})
}

// Somebody says whether a colleague is free for this call now. Only of a queue can this be known.
func (x *AICall) Somebody() bool {
	d := x.e.aiPerson(x.Company, x.Agent)
	if x.Brief != 0 {
		var q *int64
		x.e.DB.Sys.QueryRow(x.e.ctx, "SELECT queue_id FROM campaigns WHERE id=$1 AND company_id=$2", x.Brief, x.Company).Scan(&q)
		if q != nil {
			d = Dest{Type: "queue", ID: *q}
		}
	}
	if d.Type != "queue" {
		return d.Type != ""
	}
	q := x.e.queue(d.ID)
	if q == nil {
		return false
	}
	x.e.loadMembers(q)
	x.e.mu.Lock()
	defer x.e.mu.Unlock()
	return len(x.e.candidates(q, nil, true)) > len(q.waiting)
}

// Decide sets the result of the order that this call is about.
func (x *AICall) Decide(status string) {
	if x.Order != 0 {
		x.e.DecideOrder(x.Order, status, "call")
		x.c.log(x.e, "order", map[string]any{"status": status})
	}
}

// AIEnd says how the AI finished. "done": everything is said. "person": somebody should take over. "fail": the AI does not work. "left": the caller is gone.
type AIEnd struct {
	How, Reason, Summary string
}

// aiPerson is where an agent sends callers who need a person. When that is gone, any queue is better than nobody.
func (e *Engine) aiPerson(company, agent int64) Dest {
	var d Dest
	var id *int64
	e.DB.Sys.QueryRow(e.ctx, "SELECT person_type,person_id,person_number FROM ai_agents WHERE id=$1 AND company_id=$2", agent, company).Scan(&d.Type, &id, &d.Number)
	if id != nil {
		d.ID = *id
	}
	if d.Type == "" || e.checkDest(company, d) != nil {
		d = Dest{}
		if e.DB.Sys.QueryRow(e.ctx, "SELECT id FROM queues WHERE company_id=$1 AND enabled ORDER BY id LIMIT 1", company).Scan(&d.ID) == nil {
			d.Type = "queue"
		}
	}
	return d
}

// toPerson leaves the AI. It is an error that carries the call on.
func (e *Engine) toPerson(c *Call, agent int64) error {
	d := e.aiPerson(c.Company, agent)
	if d.Type == "" || c.aiTimes > 5 {
		e.say(c, "", "Nobody is available. Please call again later. Goodbye.")
		return nil
	}
	return moved{d}
}

// toAI lets an AI talk to the caller. port is done, person or fail.
func (e *Engine) toAI(c *Call, agent int64) (port string, err error) {
	fail := func(why string) (string, error) {
		slog.Warn("AI on the phone", "call", c.ID, "agent", agent, "why", why)
		c.log(e, "ai_failed", map[string]any{"agent_id": agent, "reason": why})
		return "fail", nil
	}
	if e.AI == nil {
		return fail("not set up")
	}
	c.mu.Lock()
	c.aiTimes++
	c.mu.Unlock()
	if c.aiTimes > 5 { // a person who sends callers back to the AI
		return fail("the caller was sent to the AI too often")
	}
	name, record, free, err := e.AIReady(c.cust.ctx, c.Company, agent, c.ID)
	if err != nil {
		return fail(err.Error())
	}
	defer free()
	if err = e.answer(c, c.cust); err != nil {
		return "", err
	}
	bridge := newID("sy-")
	if err = e.ARI.Do(e.ctx, "POST", "/bridges/"+bridge, Q{"type": "mixing", "name": "sy-" + fmt.Sprint(c.ID)}, nil, nil); err != nil {
		return fail(err.Error())
	}
	defer e.ARI.Delete(e.ctx, "/bridges/"+bridge, nil)
	snd, leg, err := e.sound(c)
	if err != nil {
		return fail(err.Error())
	}
	defer snd.Close()
	defer e.hangup(leg)
	for { // keys from before belong to the menu, not to the AI
		select {
		case <-c.cust.digits:
			continue
		default:
		}
		break
	}
	if err = e.ARI.Post(e.ctx, "/bridges/"+bridge+"/addChannel", Q{"channel": c.cust.ID + "," + leg.ID}); err != nil {
		if !c.cust.Alive() {
			c.by("customer")
			return "", errHangup
		}
		return fail(err.Error())
	}
	c.mu.Lock()
	c.agent, c.bridge, c.ai, c.user = leg, bridge, name, 0
	x := &AICall{ID: c.ID, Company: c.Company, Agent: agent, Contact: c.contact, Order: c.Order, Campaign: c.Campaign, Brief: c.brief, Phone: c.Caller(), Name: c.name, Dir: c.Dir, Source: c.Source, Dialed: c.To, Via: "phone", Vars: map[string]string{}, Sound: snd, Keys: c.cust.digits, e: e, c: c}
	c.mu.Unlock()
	if c.wa != nil {
		x.Via, x.Chat = "whatsapp", c.wa.Conv
	}
	if c.web != nil {
		x.Via, x.Chat = "web", c.web.Conv
	}
	if c.Dir == "outbound" {
		x.Dialed = c.From
	}
	maps.Copy(x.Vars, flow.Shown(c.Vars))
	c.log(e, "ai", map[string]any{"agent_id": agent, "agent": name})
	c.setStatus(e, "ai")
	rec := ""
	quietly := &pauser{e: e, c: c}
	if record {
		rec = e.record(c, bridge)
	}
	defer func() {
		quietly.over("call")
		if rec != "" {
			e.ARI.Post(e.ctx, "/recordings/live/"+rec+"/stop", nil)
		}
		if c.cust.Alive() {
			e.ARI.Post(e.ctx, "/bridges/"+bridge+"/removeChannel", Q{"channel": c.cust.ID})
		}
		c.mu.Lock()
		c.agent, c.bridge, c.ai, c.recording = nil, "", "", false
		c.mu.Unlock()
	}()

	ctx, stop := context.WithCancel(c.cust.ctx)
	defer stop()
	over := make(chan AIEnd, 1)
	go func() {
		defer safe.Catch()

		end := AIEnd{How: "fail", Reason: "the AI broke off"}
		defer func() { over <- end }()
		e.guard(func() { end = e.AI(ctx, x) })
	}()
	wait := func() AIEnd { stop(); return <-over }
	for {
		select {
		case <-quietly.end:
			quietly.over("limit")
			e.show(c)
		case end := <-over:
			if !c.cust.Alive() || end.How == "left" {
				c.aiOver("customer")
				return "", errHangup
			}
			c.Vars["ai_result"], c.Vars["ai_reason"], c.Vars["ai_summary"] = end.How, end.Reason, end.Summary
			c.mu.Lock()
			c.note = strings.TrimSpace(end.Summary)
			if c.note == "" && end.How == "person" {
				c.note = end.Reason
			}
			c.mu.Unlock()
			switch end.How {
			case "done":
				c.aiOver("ai")
			case "person":
				c.log(e, "ai_person", map[string]any{"reason": end.Reason, "summary": end.Summary})
			default:
				return fail(end.Reason)
			}
			return end.How, nil
		case <-c.cust.Done():
			wait()
			c.aiOver("customer")
			return "", errHangup
		case <-leg.Done():
			wait()
			select { // when the caller hangs up, both legs end, in any order
			case <-c.cust.Done():
			case <-time.After(time.Second):
			}
			if !c.cust.Alive() {
				c.aiOver("customer")
				return "", errHangup
			}
			return fail("the sound broke off")
		case m := <-c.cmds:
			switch m.op {
			case "transfer":
				m.reply <- nil
				x.Taken.Store(true)
				end := wait()
				c.mu.Lock()
				c.note = end.Summary
				c.mu.Unlock()
				c.log(e, "transferred", map[string]any{"to": m.dest, "kind": "takeover", "by": m.user})
				m.dest.By = 0
				return "", moved{m.dest}
			case "record":
				if rec == "" {
					rec = e.record(c, bridge)
				} else {
					quietly.over("stop")
					e.ARI.Post(e.ctx, "/recordings/live/"+rec+"/stop", nil)
					rec = ""
					c.mu.Lock()
					c.recording = false
					c.mu.Unlock()
				}
				m.reply <- nil
				e.show(c)
			case "rec_pause", "rec_resume":
				var err error
				if m.op == "rec_resume" {
					err = quietly.over(resumed(m))
				} else if quietly.end != nil {
					err = quietly.begin(quietly.s, m)
				} else {
					var x *silencer
					if rec != "" {
						x = &silencer{names: []string{strings.ReplaceAll(rec, "%2F", "/")}}
					}
					err = quietly.begin(x, m)
				}
				m.reply <- err
				e.show(c)
			default:
				m.reply <- errors.New("the AI is on this call. Take it over first")
			}
		}
	}
}

// aiOver notes that the call ended with the AI.
func (c *Call) aiOver(by string) {
	c.by(by)
	c.mu.Lock()
	if c.result == "" && c.connected.IsZero() {
		c.result = "ai"
	}
	c.mu.Unlock()
}

// sound opens a line between Asterisk and this program that carries only sound.
func (e *Engine) sound(c *Call) (*voice.Stream, *Leg, error) {
	snd, err := voice.Open("127.0.0.1", 8000) // Asterisk ignores packets with 16 kHz: they have no fixed payload type
	if err != nil {
		return nil, nil, err
	}
	l := e.newLeg(newID("sy-"), "ai")
	bad := func(err error) (*voice.Stream, *Leg, error) {
		e.hangup(l)
		snd.Close()
		return nil, nil, err
	}
	if err = e.ARI.Do(e.ctx, "POST", "/channels/externalMedia", Q{"app": "switchyard", "channelId": l.ID, "external_host": snd.Addr(), "format": "slin"}, nil, nil); err != nil {
		return bad(err)
	}
	select {
	case <-l.up:
	case <-l.Done():
		return bad(errors.New("the sound channel did not open"))
	case <-time.After(5 * time.Second):
		return bad(errors.New("the sound channel did not open in time"))
	}
	at := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	for _, k := range []string{"UNICASTRTP_LOCAL_ADDRESS", "UNICASTRTP_LOCAL_PORT"} {
		var v struct{ Value string }
		if err = e.ARI.Do(e.ctx, "GET", "/channels/"+l.ID+"/variable", Q{"variable": k}, nil, &v); err != nil {
			return bad(err)
		}
		if k == "UNICASTRTP_LOCAL_PORT" {
			at.Port = int(atoi(v.Value))
		} else if ip := net.ParseIP(v.Value); ip != nil && !ip.IsUnspecified() {
			at.IP = ip
		}
	}
	if at.Port == 0 {
		return bad(errors.New("Asterisk gave no port for the sound"))
	}
	snd.Peer(at)
	return snd, l, nil
}
