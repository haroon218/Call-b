package pbx

import (
	"cmp"
	"context"
	"fmt"
	"time"
)

// People with the app on a phone: a call wakes the app, the phone in it comes back, and then it rings there.

// Rings is what the devices of a person show about a call.
type Rings struct {
	Company, User, Call int64
	From, Name, Where   string
	Secs                int
	End                 string // empty while it rings: missed, taken or refused
	By                  string // who took it; empty when it was the person
	Keep                bool   // to be read later, not only on the devices
}

type ringKey struct{ user, call int64 }

// reach says whether calls can come to this person: over a connected phone, or because their app can be woken.
func (a *Agent) reach() bool { return a.Registered || a.Stays }

// wakes says whether an app of this person rings for calls while it is closed.
func (e *Engine) wakes(x *Ext) bool {
	if x.User == 0 || e.Reach == nil {
		return false
	}
	calls, _ := e.Reach(x.User)
	return calls
}

// DeviceChanged reads again how a person can be reached.
func (e *Engine) DeviceChanged(user int64) {
	e.mu.Lock()
	a := e.agents[user]
	e.mu.Unlock()
	if a == nil || e.Reach == nil {
		return
	}
	_, stay := e.Reach(user)
	e.mu.Lock()
	defer e.mu.Unlock()
	if a.Stays != stay {
		a.Stays = stay
		if !stay && !a.Registered && a.State != "offline" && a.call == 0 && !e.Hub.Online(user) { // nothing left that could ring
			a.State, a.Reason = "offline", ""
		}
		e.settle(a)
	}
}

// CheckStays reads it again for everybody who is reached through a closed app.
func (e *Engine) CheckStays() {
	l := []int64{}
	e.mu.Lock()
	for u, a := range e.agents {
		if a.Stays {
			l = append(l, u)
		}
	}
	e.mu.Unlock()
	for _, u := range l {
		e.DeviceChanged(u)
	}
}

// Refuse ends the ringing for one person, for example with the button on their lock screen.
func (e *Engine) Refuse(user, call int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	no := e.rings[ringKey{user, call}]
	if no == nil {
		return false
	}
	select {
	case <-no:
	default:
		close(no)
	}
	return true
}

// summon tells the devices of the people whose phone is not there, or who do not look at the panel. It gives the way to refuse.
func (e *Engine) summon(c *Call, ps []*party, secs int) (done func(win *party)) {
	told := map[int64]bool{}
	where := ""
	if q := c.queue; q != 0 {
		e.mu.Lock()
		if x := e.queues[q]; x != nil {
			where = x.Name
		}
		e.mu.Unlock()
	}
	for _, p := range ps {
		if p.out != nil || p.user == 0 || c.intercom || c.Campaign != 0 {
			continue
		}
		e.mu.Lock()
		if p.no = e.rings[ringKey{p.user, c.ID}]; p.no == nil {
			p.no = make(chan struct{})
			e.rings[ringKey{p.user, c.ID}] = p.no
		}
		e.mu.Unlock()
		if told[p.user] || !p.late && e.Hub.Awake(p.user) || !p.late && !e.wakes(p.ext) {
			continue
		}
		told[p.user] = true
		if e.Ring != nil {
			e.Ring(Rings{Company: c.Company, User: p.user, Call: c.ID, From: c.Outside(), Name: c.caller(), Where: where, Secs: secs})
		}
	}
	return func(win *party) {
		by := ""
		if win != nil && win.user != 0 {
			if a := e.agent(win.user); a != nil {
				by = a.Name
			}
		}
		seen := map[int64]bool{}
		for _, p := range ps {
			if p.no == nil || seen[p.user] {
				continue
			}
			seen[p.user] = true
			end := "missed"
			if win != nil {
				end = "taken"
			}
			e.mu.Lock()
			select {
			case <-p.no:
				end = "refused"
			default:
			}
			delete(e.rings, ringKey{p.user, c.ID})
			e.mu.Unlock()
			if told[p.user] && e.Ring != nil {
				if win != nil && win.user == p.user {
					by = "" // on one of their own devices
				}
				e.Ring(Rings{Company: c.Company, User: p.user, Call: c.ID, From: c.Outside(), Name: c.caller(), Where: where, End: end, By: by})
			}
		}
	}
}

func (c *Call) caller() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.name
}

// missed tells a person that a call for them was not answered.
func (e *Engine) missed(c *Call, x *Ext) {
	if x.User != 0 && e.Ring != nil && c.Campaign == 0 && !c.intercom {
		e.Ring(Rings{Company: c.Company, User: x.User, Call: c.ID, From: c.Outside(), Name: c.caller(), End: "missed", Keep: true})
	}
}

// lateLeg waits until the woken app has its phone back, and rings it.
func (e *Engine) lateLeg(ctx context.Context, c *Call, p *party, end time.Time) bool {
	for {
		if on := e.phones(p.ext); len(on) > 0 {
			l := e.originate(origin{endpoint: "PJSIP/" + on[0], callerID: c.callerIDForAgents(), account: c.Company, timeout: max(3, int(time.Until(end).Seconds())), headers: map[string]string{"X-Call-Id": fmt.Sprint(c.ID)}})
			e.mu.Lock()
			p.leg, p.at = l, on[0]
			over := p.over
			e.mu.Unlock()
			if over {
				e.hangup(l)
			}
			return !over
		}
		select {
		case <-ctx.Done():
			return false
		case <-p.no:
			return false
		case <-time.After(300 * time.Millisecond):
		}
		e.mu.Lock()
		over := p.over
		e.mu.Unlock()
		if over || time.Now().After(end) {
			return false
		}
	}
}

// drop ends the ringing of one device, also when its phone was still on the way.
func (e *Engine) drop(p *party) {
	e.mu.Lock()
	p.over = true
	l := p.leg
	e.mu.Unlock()
	if l != nil {
		e.hangup(l)
	}
}

// ringLeg starts the phone of a person that is connected.
func (e *Engine) ringLeg(c *Call, p *party, secs int) *Leg {
	hdr := map[string]string{}
	if c.Campaign != 0 || c.intercom { // the customer is already waiting, so the phone answers by itself
		hdr = e.auto(cmp.Or(p.at, p.ext.Endpoint))
	}
	hdr["X-Call-Id"] = fmt.Sprint(c.ID)
	return e.originate(origin{endpoint: "PJSIP/" + cmp.Or(p.at, p.ext.Endpoint), callerID: c.callerIDForAgents(), account: c.Company, timeout: secs, headers: hdr})
}
