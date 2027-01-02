package pbx

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

// monitor is a supervisor who listens to a call.
type monitor struct {
	user   int64
	mode   string
	leg    *Leg
	snoop  *Leg
	bridge string
}

// Monitor starts listening, or changes the mode of a running session. mode "" stops it.
func (e *Engine) Monitor(company, callID, user int64, mode string) error {
	c := e.Call(company, callID)
	if c == nil {
		return errors.New("this call has ended")
	}
	c.mu.Lock()
	m, talking, own, ai := c.monitors[user], c.agent != nil && c.bridge != "", c.user == user || c.peerUser == user, c.ai != ""
	c.mu.Unlock()
	if mode == "" {
		if m != nil {
			e.hangup(m.leg)
		}
		return nil
	}
	if !slices.Contains([]string{"listen", "whisper", "barge"}, mode) {
		return errors.New("unknown mode")
	}
	if !talking {
		return errors.New("you can join when an agent is on the call")
	}
	if ai && mode != "listen" {
		return errors.New("the AI is on this call. Take it over to talk to the caller")
	}
	if own {
		return errors.New("you are on this call yourself")
	}
	if m != nil {
		return e.applyMonitor(c, m, mode)
	}
	x := e.ext("company_id=$1 AND user_id=$2", company, user)
	if x == nil || !e.connected(x) {
		return errors.New("connect your own phone first")
	}
	m = &monitor{user: user}
	m.leg = e.originate(origin{endpoint: e.line(x), callerID: fmt.Sprintf(`"Monitor %s" <%s>`, safeName(c.Outside()), "0"), account: company, timeout: 20, headers: map[string]string{"X-Monitor": fmt.Sprint(c.ID)}})
	select {
	case <-m.leg.up:
	case <-m.leg.Done():
		return errors.New("your phone did not answer")
	case <-time.After(22 * time.Second):
		e.hangup(m.leg)
		return errors.New("your phone did not answer")
	}
	c.mu.Lock()
	ended := c.status == "ended"
	if !ended {
		c.monitors[user] = m
	}
	c.mu.Unlock()
	if ended {
		e.hangup(m.leg)
		return errors.New("this call has ended")
	}
	if err := e.applyMonitor(c, m, mode); err != nil {
		e.hangup(m.leg)
		c.mu.Lock()
		delete(c.monitors, user)
		c.mu.Unlock()
		return err
	}
	go e.guard(func() { e.watchMonitor(c, m) })
	return nil
}

func (e *Engine) applyMonitor(c *Call, m *monitor, mode string) error {
	c.mu.Lock()
	agent, bridge := c.agent, c.bridge
	c.mu.Unlock()
	if agent == nil || bridge == "" {
		return errors.New("you can join when an agent is on the call")
	}
	c.mu.Lock()
	wait := c.hushed && mode == "barge" && m.mode != "barge"
	c.mu.Unlock()
	if wait {
		return errors.New("the customer is giving card details now. Try again in a moment")
	}
	e.dropSnoop(c, m)
	if mode == "barge" {
		if err := e.ARI.Post(e.ctx, "/bridges/"+bridge+"/addChannel", Q{"channel": m.leg.ID}); err != nil {
			return errors.New("could not join the call")
		}
	} else {
		id := newID("sy-snoop-")
		s := e.newLeg(id, "")
		whisper := "none"
		if mode == "whisper" {
			whisper = "out"
		}
		if err := e.ARI.Post(e.ctx, "/channels/"+agent.ID+"/snoop/"+id, Q{"spy": "both", "whisper": whisper, "app": "switchyard", "appArgs": "snoop"}); err != nil {
			e.dropLeg(s, 0)
			return errors.New("could not listen to this call")
		}
		select {
		case <-s.up:
		case <-time.After(5 * time.Second):
			e.hangup(s)
			return errors.New("could not listen to this call")
		}
		b := newID("sy-")
		if err := e.ARI.Post(e.ctx, "/bridges/"+b, Q{"type": "mixing", "name": "sy-mon"}); err != nil {
			e.hangup(s)
			return errors.New("could not listen to this call")
		}
		c.mu.Lock()
		m.snoop, m.bridge = s, b
		in := m.leg.ID + "," + s.ID
		if c.hushed { // card details are being said
			in = m.leg.ID
		}
		c.mu.Unlock()
		e.ARI.Post(e.ctx, "/bridges/"+b+"/addChannel", Q{"channel": in})
	}
	c.mu.Lock()
	m.mode = mode
	hushed := c.hushed && mode != "barge"
	c.mu.Unlock()
	c.log(e, "monitor", map[string]any{"by": m.user, "mode": mode})
	e.Hub.ToUser(m.user, "monitor", map[string]any{"call_id": c.ID, "mode": mode, "hushed": hushed})
	e.show(c)
	return nil
}

func (e *Engine) dropSnoop(c *Call, m *monitor) {
	c.mu.Lock()
	s, b, main := m.snoop, m.bridge, c.bridge
	m.snoop, m.bridge = nil, ""
	was := m.mode
	c.mu.Unlock()
	if was == "barge" && main != "" {
		e.ARI.Post(e.ctx, "/bridges/"+main+"/removeChannel", Q{"channel": m.leg.ID})
	}
	if b != "" {
		e.ARI.Delete(e.ctx, "/bridges/"+b, nil)
	}
	if s != nil {
		e.hangup(s)
	}
}

// watchMonitor ends the session with the call, and follows the call to a new agent after a transfer.
func (e *Engine) watchMonitor(c *Call, m *monitor) {
	t := time.NewTicker(700 * time.Millisecond)
	defer t.Stop()
	lost := 0
	for {
		select {
		case <-m.leg.Done():
			e.dropSnoop(c, m)
			c.mu.Lock()
			delete(c.monitors, m.user)
			c.mu.Unlock()
			e.Hub.ToUser(m.user, "monitor", map[string]any{"call_id": c.ID, "mode": ""})
			e.show(c)
			return
		case <-t.C:
			c.mu.Lock()
			ended, talking, broken, mode := c.status == "ended", c.agent != nil && c.bridge != "", m.mode != "barge" && (m.snoop == nil || !m.snoop.Alive()), m.mode
			c.mu.Unlock()
			if ended {
				e.hangup(m.leg)
				continue
			}
			if broken && talking && e.applyMonitor(c, m, mode) == nil {
				lost = 0
			} else if !talking {
				if lost++; lost > 40 { // the call has had no agent for half a minute
					e.hangup(m.leg)
				}
			} else {
				lost = 0
			}
		}
	}
}

// Call returns a live call of the company.
func (e *Engine) Call(company, id int64) *Call {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c := e.calls[id]; c != nil && c.Company == company {
		return c
	}
	return nil
}

// Act runs an agent's or supervisor's action on a call.
func (e *Engine) Act(company, callID, user int64, op string, d Dest, supervisor bool) error {
	c := e.Call(company, callID)
	if c == nil {
		return errors.New("this call has ended")
	}
	c.mu.Lock()
	mine, status := c.user == user || c.peerUser == user, c.status
	c.mu.Unlock()
	if op == "pickup" { // parked calls are open to every agent
		if status != "parked" {
			return errors.New("this call is no longer parked")
		}
		return e.Command(c, cmd{op: "pickup", user: user})
	}
	if !mine && !supervisor {
		return errors.New("this is not your call")
	}
	if op == "hangup" {
		c.by(map[bool]string{true: "agent", false: "supervisor"}[mine])
		if status == "talking" || status == "held" {
			return e.Command(c, cmd{op: op, user: user})
		}
		if c.cust != nil {
			e.hangup(c.cust)
		}
		c.mu.Lock()
		a := c.agent
		c.mu.Unlock()
		e.hangup(a)
		return nil
	}
	if !slices.Contains([]string{"hold", "resume", "transfer", "park", "consult", "consult_cancel", "consult_done", "conference", "record", "rec_pause", "rec_resume"}, op) {
		return errors.New("unknown action")
	}
	if op == "transfer" {
		if err := e.checkDest(company, d); err != nil {
			return err
		}
	}
	if op == "transfer" && d.Type == "user" { // whoever listens in and takes the call needs a free line for it
		c.mu.Lock()
		m := c.monitors[d.ID]
		c.mu.Unlock()
		if m != nil {
			e.hangup(m.leg)
		}
	}
	return e.Command(c, cmd{op: op, user: user, dest: d, boss: supervisor})
}

func (e *Engine) checkDest(company int64, d Dest) error {
	switch d.Type {
	case "queue":
		if q := e.queue(d.ID); q == nil || q.Company != company || !q.Enabled {
			return errors.New("choose a queue")
		}
	case "extension", "user":
		if e.destExt(company, d) == nil {
			return errors.New("this person has no extension")
		}
	case "number":
		if !numberRe.MatchString(d.Number) || len(e.lines(company, d.Number, "")) == 0 {
			return errors.New("this number cannot be called")
		}
		if co, err := e.company(company); err == nil && e.barred(company, Norm(d.Number, co.Country)) {
			return ErrBarred
		}
	case "group":
		var ok bool
		if e.DB.Sys.QueryRow(e.ctx, "SELECT true FROM ring_groups WHERE id=$1 AND company_id=$2 AND enabled", d.ID, company).Scan(&ok); !ok {
			return errors.New("choose a ring group")
		}
	case "room":
		if e.roomInfo(company, d.ID) == nil {
			return errors.New("choose a conference room")
		}
	case "flow":
		if _, err := e.loadFlow(company, d.ID); err != nil {
			return err
		}
	case "ai":
		var ok bool
		if e.DB.Sys.QueryRow(e.ctx, "SELECT true FROM ai_agents a JOIN companies c ON c.id=a.company_id AND 'ai'=ANY(c.modules) WHERE a.id=$1 AND a.company_id=$2 AND a.kind='phone' AND a.enabled", d.ID, company).Scan(&ok); !ok {
			return errors.New("choose a phone agent of the AI")
		}
	default:
		return errors.New("choose where to transfer the call")
	}
	return nil
}

// free is the phone of somebody who can begin a call now.
func (e *Engine) free(company, user int64) (*Ext, error) {
	if !e.Online() {
		return nil, ErrOffline
	}
	x := e.ext("company_id=$1 AND user_id=$2", company, user)
	if x == nil || !e.connected(x) {
		return nil, errors.New("connect your phone first")
	}
	if a := e.agent(user); a != nil {
		e.mu.Lock()
		defer e.mu.Unlock()
		if a.call != 0 || a.ringing != 0 {
			return nil, errors.New("finish your current call first")
		}
	}
	return x, nil
}

// Practice rings the phone of somebody, and then the AI plays the customer of this practice call.
func (e *Engine) Practice(company, user, talk int64) error {
	x, err := e.free(company, user)
	if err != nil {
		return err
	}
	go e.guard(func() {
		l := e.originate(origin{endpoint: e.line(x), callerID: `"Practice" <*78>`, account: company, timeout: 25, headers: e.auto(e.line(x))})
		select {
		case <-l.up:
		case <-l.Done():
			return
		}
		e.startInside(l, x, "practice", "Practice", Dest{Type: "practice", ID: talk})
	})
	return nil
}

// ClickToCall rings the user's own phone first and then dials the number. For desk phones and the API.
// chat calls the person of a WhatsApp conversation instead of the number.
func (e *Engine) ClickToCall(ctx context.Context, company, user int64, number string, chat int64) error {
	x, err := e.free(company, user)
	if err != nil {
		return err
	}
	if chat != 0 {
		w, _, err := e.waChat(company, chat)
		if err != nil {
			return err
		}
		if number = w.Peer; !numberRe.MatchString(number) {
			number = "0"
		}
	} else if !numberRe.MatchString(number) || len(number) < 3 {
		return errors.New("this is not a valid number")
	}
	go e.guard(func() {
		l := e.originate(origin{endpoint: e.line(x), callerID: fmt.Sprintf(`"%s" <%s>`, number, number), account: company, timeout: 25, headers: e.auto(e.line(x))})
		select {
		case <-l.up:
		case <-l.Done():
			return
		}
		e.startCall(l, x, number, "click", func(h string) string {
			if h == "X-Chat" && chat != 0 {
				return fmt.Sprint(chat)
			}
			return ""
		})
	})
	return nil
}
