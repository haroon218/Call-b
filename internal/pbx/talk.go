package pbx

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"
)

type party struct {
	leg  *Leg
	user int64
	ext  *Ext
	out  *origin // an outside phone that has to press 1 to take the call
}

// talk connects the customer with an agent leg and handles everything that can happen during the conversation.
// It returns moved when the call should continue elsewhere, errHangup when the customer left, or nil when the other side left.
func (e *Engine) talk(c *Call, p party, record bool, moh string) error {
	bridge := newID("sy-")
	if err := e.ARI.Do(e.ctx, "POST", "/bridges/"+bridge, Q{"type": "mixing,dtmf_events", "name": "sy-" + fmt.Sprint(c.ID)}, nil, nil); err != nil {
		e.hangup(p.leg)
		return err
	}
	if moh == "" {
		moh = "default"
	}
	begin := time.Now()
	c.publish()
	c.mu.Lock()
	first := c.connected.IsZero()
	c.agent, c.user, c.bridge, c.status = p.leg, p.user, bridge, "talking"
	c.left = false
	if first {
		c.connected = begin
	}
	c.mu.Unlock()
	e.setBusy(p.user, c.ID, true)
	add := func(l *Leg) { e.ARI.Post(e.ctx, "/bridges/"+bridge+"/addChannel", Q{"channel": l.ID}) }
	del := func(l *Leg) {
		if l.Alive() {
			e.ARI.Post(e.ctx, "/bridges/"+bridge+"/removeChannel", Q{"channel": l.ID})
		}
	}
	add(c.cust)
	add(p.leg)
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET status='talking', connected_at=coalesce(connected_at,now()), agent_id=coalesce(nullif($2,0),agent_id) WHERE id=$1", c.ID, p.user)
	c.log(e, "connected", map[string]any{"user_id": p.user, "extension": extNumber(p.ext)})
	if first && c.onConnect != nil {
		c.onConnect()
	}
	rec := ""
	if record {
		rec = e.record(c, bridge)
	}
	e.show(c)

	var consult *party
	var extra []*party // conference
	held := false
	setHeld := func(on bool) {
		if on == held {
			return
		}
		held = on
		c.mu.Lock()
		if on {
			c.heldAt, c.status = time.Now(), "held"
		} else {
			c.hold += time.Since(c.heldAt)
			c.status = "talking"
		}
		c.mu.Unlock()
		if on {
			del(c.cust)
			e.moh(c.cust, moh, true)
		} else {
			e.moh(c.cust, moh, false)
			add(c.cust)
		}
		c.log(e, map[bool]string{true: "held", false: "resumed"}[on], nil)
	}
	setConsult := func(state, to string) {
		c.mu.Lock()
		c.consult, c.consultTo = state, to
		c.mu.Unlock()
	}
	setMembers := func() { c.mu.Lock(); c.members = len(extra); c.mu.Unlock() }
	// guest tells someone who was asked into this call how it stands for them. An empty status takes it off their screen.
	guest := func(x *party, status string) {
		if x.user == 0 {
			return
		}
		if status == "" {
			e.Hub.ToUser(x.user, "call_end", map[string]any{"id": c.ID, "result": "left"})
			return
		}
		v := e.view(c)
		v.Status, v.Consult, v.ConsultTo = status, "guest", v.UserName
		e.Hub.ToUser(x.user, "call", v)
	}
	showAll := func() {
		e.show(c)
		if consult != nil {
			guest(consult, map[bool]string{true: "talking", false: "ringing"}[consult.leg.answered.Load()])
		}
		for _, x := range extra {
			guest(x, "talking")
		}
	}
	// cleanup runs once, whatever the reason for leaving.
	defer func() {
		if held {
			c.mu.Lock()
			c.hold += time.Since(c.heldAt)
			c.mu.Unlock()
		}
		if consult != nil {
			e.hangup(consult.leg)
			e.setBusy(consult.user, c.ID, false)
			guest(consult, "")
		}
		for _, x := range extra {
			e.hangup(x.leg)
			e.setBusy(x.user, c.ID, false)
			guest(x, "")
		}
		setConsult("", "")
		if rec != "" {
			e.ARI.Post(e.ctx, "/recordings/live/"+rec+"/stop", nil)
		}
		e.ARI.Delete(e.ctx, "/bridges/"+bridge, nil)
		c.mu.Lock()
		c.talk += time.Since(begin)
		last := c.user
		c.bridge, c.agent, c.members, c.recording = "", nil, 0, false
		c.left = true
		c.mu.Unlock()
		e.hangup(p.leg)
		e.doneTalking(last, c)
		if last != 0 && c.cust.Alive() { // the call goes on without this agent: take it off their screen
			e.Hub.ToUser(last, "call_end", map[string]any{"id": c.ID, "result": "left"})
		}
	}()

	promote := func(x *party) { // x becomes the agent of this call
		old := p
		p = *x
		c.mu.Lock()
		c.agent, c.user = p.leg, p.user
		c.mu.Unlock()
		e.DB.Sys.Exec(e.ctx, "UPDATE calls SET agent_id=coalesce(nullif($2,0),agent_id) WHERE id=$1", c.ID, p.user)
		if old.user != 0 && old.user != p.user {
			e.Hub.ToUser(old.user, "call_end", map[string]any{"id": c.ID, "result": "transferred"})
		}
		e.hangup(old.leg)
		e.doneTalking(old.user, c)
	}
	cid := func() string { return c.callerIDForAgents() }

	for {
		var consultUp, consultGone <-chan struct{}
		if consult != nil {
			consultGone = consult.leg.Done()
			if !consult.leg.answered.Load() {
				consultUp = consult.leg.up
			}
		}
		var extraGone <-chan struct{}
		if len(extra) > 0 {
			extraGone = extra[0].leg.Done()
		}
		select {
		case <-c.cust.Done():
			if len(extra) > 0 && p.leg.Alive() { // the others may finish their conversation
				select {
				case <-p.leg.Done():
				case <-extra[0].leg.Done():
				}
			}
			c.by("customer")
			return errHangup

		case <-p.leg.Done():
			switch {
			case consult != nil && consult.leg.answered.Load(): // hanging up during a consultation completes the transfer
				setHeld(false)
				x := consult
				consult = nil
				setConsult("", "")
				c.log(e, "transferred", map[string]any{"to": extNumber(x.ext), "kind": "attended"})
				promote(x)
			case len(extra) > 0:
				x := extra[0]
				extra = extra[1:]
				setMembers()
				setHeld(false)
				promote(x)
			default:
				c.by("agent")
				return nil
			}
			showAll()

		case <-extraGone:
			e.setBusy(extra[0].user, c.ID, false)
			guest(extra[0], "")
			extra = extra[1:]
			setMembers()
			showAll()

		case <-consultUp:
			add(consult.leg)
			setConsult("talking", c.consultTo)
			e.setBusy(consult.user, c.ID, true)
			showAll()

		case <-consultGone:
			e.setBusy(consult.user, c.ID, false)
			guest(consult, "")
			consult = nil
			setConsult("", "")
			setHeld(false)
			e.Hub.ToUser(p.user, "notice", map[string]any{"text": "They did not answer or hung up. You are back with the caller."})
			showAll()

		case m := <-c.cmds:
			var err error
			switch m.op {
			case "hold":
				if consult != nil {
					err = errors.New("finish the consultation first")
				} else {
					setHeld(true)
				}
			case "resume":
				if consult != nil {
					err = errors.New("finish the consultation first")
				} else {
					setHeld(false)
				}
			case "transfer":
				m.reply <- nil
				c.log(e, "transferred", map[string]any{"to": m.dest, "kind": "blind", "by": m.user})
				if held {
					e.moh(c.cust, moh, false)
					held = false
					c.mu.Lock()
					c.hold += time.Since(c.heldAt)
					c.mu.Unlock()
				}
				del(c.cust)
				m.dest.By = p.user
				return moved{m.dest}
			case "park":
				m.reply <- nil
				del(c.cust)
				return moved{Dest{Type: "park", By: p.user}}
			case "consult":
				if consult != nil {
					err = errors.New("you are already calling someone")
					break
				}
				var x *party
				if x, err = e.reach(c, m.dest, cid()); err == nil {
					setHeld(true)
					consult = x
					e.setRinging(x.user, c.ID)
					setConsult("ringing", x.label(m.dest))
					c.log(e, "consult", map[string]any{"to": x.label(m.dest)})
				}
			case "consult_cancel":
				if consult == nil {
					err = errors.New("there is no consultation")
					break
				}
				e.hangup(consult.leg)
			case "consult_done", "conference":
				if m.op == "consult_done" && consult == nil && len(extra) > 0 { // leave the conference, the others go on
					x := extra[0]
					extra = extra[1:]
					setMembers()
					setHeld(false)
					c.log(e, "transferred", map[string]any{"to": extNumber(x.ext), "kind": "attended"})
					promote(x)
					break
				}
				if consult == nil || !consult.leg.answered.Load() {
					err = errors.New("wait until they answer")
					break
				}
				x := consult
				consult = nil
				setConsult("", "")
				setHeld(false)
				if m.op == "conference" {
					extra = append(extra, x)
					setMembers()
					c.log(e, "conference", map[string]any{"with": extNumber(x.ext)})
				} else {
					c.log(e, "transferred", map[string]any{"to": extNumber(x.ext), "kind": "attended"})
					promote(x)
				}
			case "record":
				if rec == "" {
					rec = e.record(c, bridge)
				} else {
					e.ARI.Post(e.ctx, "/recordings/live/"+rec+"/stop", nil)
					rec = ""
					c.mu.Lock()
					c.recording = false
					c.mu.Unlock()
				}
			case "add": // barge
				add(m.leg)
			case "remove":
				del(m.leg)
			case "hangup":
				m.reply <- nil
				c.by("agent")
				if m.user == p.user && c.cust.Alive() { // like putting down the phone: a flow may go on, with a survey for example
					return nil
				}
				return errHangup // the caller of talk ends the customer leg
			default:
				err = errors.New("not possible during a conversation")
			}
			select {
			case m.reply <- err:
			default:
			}
			showAll()
		}
	}
}

func (c *Call) by(who string) {
	c.mu.Lock()
	if c.hangupBy == "" {
		c.hangupBy = who
	}
	c.mu.Unlock()
}

func (c *Call) callerIDForAgents() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.Outside()
	name := safeName(c.name)
	if name == "" {
		name = n
	}
	return fmt.Sprintf(`"%s" <%s>`, name, n)
}

func (p *party) label(d Dest) string {
	if p.ext != nil {
		return p.ext.Name + " (" + p.ext.Number + ")"
	}
	return d.Number
}

func extNumber(x *Ext) string {
	if x == nil {
		return ""
	}
	return x.Number
}

// record starts a recording of the bridge and stores it when it ends.
func (e *Engine) record(c *Call, bridge string) string {
	now := time.Now().UTC()
	name := fmt.Sprintf("c%d/%s/%d-%d", c.Company, now.Format("2006/01/02"), c.ID, now.UnixMilli())
	ch := e.expect("rec:" + name)
	if err := e.ARI.Post(e.ctx, "/bridges/"+bridge+"/record", Q{"name": name, "format": "wav", "ifExists": "overwrite"}); err != nil {
		e.unexpect("rec:" + name)
		c.log(e, "recording_failed", map[string]any{"error": err.Error()})
		return ""
	}
	c.mu.Lock()
	c.recording = true
	q := c.queue
	c.mu.Unlock()
	go func() {
		defer e.unexpect("rec:" + name)
		select {
		case ev := <-ch:
			if ev.Type == "RecordingFinished" {
				e.DB.Sys.Exec(e.ctx, "INSERT INTO recordings(company_id,call_id,path,seconds,queue_id) VALUES($1,$2,$3,$4,nullif($5,0))", c.Company, c.ID, filepath.ToSlash(name)+".wav", ev.Recording.Duration, q)
			}
		case <-time.After(12 * time.Hour):
		case <-e.ctx.Done():
		}
	}()
	return urlName(name)
}

// urlName escapes the slashes of a recording name for use in an ARI path.
func urlName(n string) string {
	out := ""
	for _, r := range n {
		if r == '/' {
			out += "%2F"
		} else {
			out += string(r)
		}
	}
	return out
}

// Command sends an action to a running conversation.
func (e *Engine) Command(c *Call, m cmd) error {
	m.reply = make(chan error, 1)
	select {
	case c.cmds <- m:
	case <-time.After(3 * time.Second):
		return errors.New("this is not possible at this moment of the call")
	}
	select {
	case err := <-m.reply:
		return err
	case <-time.After(10 * time.Second):
		return errors.New("the phone system did not answer in time")
	}
}
