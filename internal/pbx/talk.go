package pbx

import (
	"errors"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/haroon218/call-b/internal/ari"
)

type party struct {
	leg  *Leg
	user int64
	ext  *Ext
	out  *origin // an outside phone that has to press 1 to take the call
	at   string  // the device that rings, when the person has several
	held *Leg    // Asterisk's queue sees this channel as the agent
	in   *native // and this as the caller
	late bool    // the phone is not there yet, the app was woken
	over bool    // it must not ring any more; guarded by Engine.mu
	no   chan struct{}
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
		moh = e.holdMusic(c.Company)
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
	quiet := e.keepMixing(bridge)
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET status='talking', connected_at=coalesce(connected_at,now()), agent_id=coalesce(nullif($2,0),agent_id) WHERE id=$1", c.ID, p.user)
	c.log(e, "connected", map[string]any{"user_id": p.user, "extension": extNumber(p.ext)})
	if first && c.onConnect != nil {
		c.onConnect()
	}
	var rec *tape
	quietly := &pauser{e: e, c: c}
	if record {
		rec = e.tape(c)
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
		quietly.over("call")
		if rec != nil {
			rec.end()
		}
		quiet()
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

	var keys keypad
	var lost chan struct{}      // closes when a phone that transferred its other side has had time enough
	promote := func(x *party) { // x becomes the agent of this call
		old := p
		p, lost, keys = *x, nil, keypad{}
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
	for len(p.leg.digits) > 0 {
		<-p.leg.digits
	}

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
		gone := p.leg.Done()
		if lost != nil {
			gone = lost
		}
		var pressed <-chan string
		if p.hard() {
			pressed = p.leg.digits
		}
		select {
		case d := <-pressed:
			if op, n := keys.press(d); op != "" {
				go e.guard(func() { e.phoneOp(c, p, op, n) })
			}
			continue
		case <-keys.late:
			if op, n := keys.end(); op != "" {
				go e.guard(func() { e.phoneOp(c, p, op, n) })
			}
			continue

		case <-quietly.end:
			quietly.over("limit")
			e.Hub.ToUser(p.user, "notice", map[string]any{"text": "The recording goes on. Pause it again if the customer still gives card details."})
			showAll()

		case <-c.cust.Done():
			if len(extra) > 0 && p.leg.Alive() { // the others may finish their conversation
				select {
				case <-p.leg.Done():
				case <-extra[0].leg.Done():
				}
			}
			c.by("customer")
			return errHangup

		case <-gone:
			if p.leg.referred.Swap(false) { // the other side comes back in a moment with the number that was dialed
				lost = make(chan struct{})
				time.AfterFunc(5*time.Second, func() { defer safe.Catch(); close(lost) })
				continue
			}
			switch {
			case consult != nil && consult.leg.answered.Load(): // hanging up during a consultation completes the transfer
				setHeld(false)
				x := consult
				consult = nil
				setConsult("", "")
				c.log(e, "transferred", map[string]any{"to": extNumber(x.ext), "kind": "attended", "user_id": x.user})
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
					c.log(e, "transferred", map[string]any{"to": extNumber(x.ext), "kind": "attended", "user_id": x.user})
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
					c.log(e, "transferred", map[string]any{"to": extNumber(x.ext), "kind": "attended", "user_id": x.user})
					promote(x)
				}
			case "record":
				if rec == nil {
					rec = e.tape(c)
				} else if !m.boss && !e.RecordRules(e.ctx, c.Company).Stop {
					err = errors.New("your company records the whole call. You can pause it while the customer gives card details")
				} else {
					quietly.over("stop")
					rec.end()
					rec = nil
					c.mu.Lock()
					c.recording = false
					c.mu.Unlock()
				}
			case "rec_pause":
				var x *silencer
				if rec != nil {
					x = &rec.silencer
				}
				err = quietly.begin(x, m)
			case "rec_resume":
				err = quietly.over(resumed(m))
			case "replace": // the phone joined its two calls: whoever it asked goes on here
				add(m.party.leg)
				setHeld(false)
				c.log(e, "transferred", map[string]any{"to": extNumber(m.party.ext), "kind": "attended", "user_id": m.party.user})
				e.setBusy(m.party.user, c.ID, true)
				promote(m.party)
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
	now := time.Now()
	name := recordName(c, now)
	ch := e.expect("rec:" + name)
	if err := e.ARI.Post(e.ctx, "/bridges/"+bridge+"/record", Q{"name": name, "format": "wav", "ifExists": "overwrite"}); err != nil {
		e.unexpect("rec:" + name)
		c.log(e, "recording_failed", map[string]any{"error": err.Error()})
		return ""
	}
	c.mu.Lock()
	c.recording = true
	q, user := c.queue, c.user
	c.mu.Unlock()
	go func() {
		defer safe.Catch()
		defer e.unexpect("rec:" + name)
		select {
		case ev := <-ch:
			if ev.Type == "RecordingFinished" {
				e.DB.Sys.Exec(e.ctx, "INSERT INTO recordings(company_id,call_id,path,seconds,queue_id,started_at,user_id,gaps) VALUES($4,$1,$5,$3,nullif($6,0),$2,nullif($7,0),"+gapsOf+")", c.ID, now, ev.Recording.Duration, c.Company, name+".wav", q, user)
			}
		case <-time.After(12 * time.Hour):
		case <-e.ctx.Done():
		}
	}()
	return urlName(name)
}

func recordName(c *Call, at time.Time) string {
	return fmt.Sprintf("c%d/%s/%d-%d", c.Company, at.UTC().Format("2006/01/02"), c.ID, at.UnixMilli())
}

// keepMixing adds a silent participant to a bridge. With only two, Asterisk passes sound on directly: those who listen, such as recordings
// and supervisors, then miss one side now and then, and a recording ends when a phone sends nothing for two seconds.
func (e *Engine) keepMixing(bridge string) (stop func()) {
	id := newID("sy-quiet-")
	if err := e.ARI.Post(e.ctx, "/bridges/"+bridge+"/play/"+id, Q{"media": "tone:0/60000"}); err != nil {
		return func() {}
	}
	return func() { e.ARI.Delete(e.ctx, "/playbacks/"+id, nil) }
}

// tape records a conversation as the customer hears it. When the call will be written down, both sides are also kept alone.
type tape struct {
	stop chan struct{}
	once sync.Once
	silencer
}

func (t *tape) end() {
	if t != nil {
		t.once.Do(func() { close(t.stop) })
	}
}

func (e *Engine) tape(c *Call) *tape {
	t := &tape{stop: make(chan struct{})}
	now := time.Now()
	name := recordName(c, now)
	c.mu.Lock()
	c.recording = true
	q, user := c.queue, c.user
	c.mu.Unlock()
	go func() {
		defer safe.Catch()
		all := e.side(c, name, "both", now)
		if all == nil {
			c.log(e, "recording_failed", map[string]any{"error": "the phone system refused it"})
			c.mu.Lock()
			c.recording = false
			c.mu.Unlock()
			return
		}
		t.add(e, name)
		var in, out *side
		if e.wantsText(c, q) {
			for _, x := range []struct {
				s         **side
				name, spy string
			}{{&in, name + "-in", "in"}, {&out, name + "-out", "out"}} {
				if *x.s = e.side(c, x.name, x.spy, now); *x.s != nil {
					t.add(e, x.name)
				}
			}
		}
		select {
		case <-t.stop:
		case <-c.cust.ctx.Done():
		case <-time.After(12 * time.Hour):
		case <-e.ctx.Done():
			return
		}
		secs, ok := all.done(e)
		_, one := in.done(e)
		_, two := out.done(e)
		both, skew := ok && one && two, []int{0, 0}
		if both {
			skew = []int{in.skew - all.skew, out.skew - all.skew}
		} else if in != nil || out != nil {
			DropSides(filepath.Join(e.Cfg.RecordingsDir, filepath.FromSlash(name)+".wav"))
		}
		if !ok {
			return
		}
		at := now.Add(time.Duration(all.skew) * time.Millisecond)
		e.DB.Sys.Exec(e.ctx, "INSERT INTO recordings(company_id,call_id,path,seconds,queue_id,started_at,sides,skew,user_id,gaps) VALUES($4,$1,$5,$3,nullif($6,0),$2,$7,$8,nullif($9,0),"+gapsOf+")", c.ID, at, secs, c.Company, name+".wav", q, both, skew, user)
		if both && c.Source != "practice" {
			e.DB.Sys.Exec(e.ctx, "INSERT INTO call_texts(company_id,call_id,queue_id) VALUES($1,$2,nullif($3,0)) ON CONFLICT(call_id) DO UPDATE SET state='waiting',next_at=now(),tries=0,heard=false", c.Company, c.ID, q)
		}
	}()
	return t
}

// SideFiles are the two files next to a recording: what the customer says, and what they hear.
func SideFiles(path string) [2]string {
	p := strings.TrimSuffix(path, ".wav")
	return [2]string{p + "-in.wav", p + "-out.wav"}
}

func DropSides(path string) {
	for _, f := range SideFiles(path) {
		os.Remove(f)
	}
}

// wantsText says whether this call is one that the company wants to have written down. Whether it was long enough is known at its end.
func (e *Engine) wantsText(c *Call, queue int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.write == 0 { // all parts of a call are kept, or none
		var share int
		c.write = -1
		if e.DB.Sys.QueryRow(e.ctx, "SELECT t.share FROM call_text_setup t JOIN companies co ON co.id=t.company_id WHERE t.company_id=$1 AND t.enabled AND co.modules @> '{ai,reports}' AND $2=ANY(t.directions) AND (t.queues='{}' OR $3=ANY(t.queues))", c.Company, c.Dir, queue).Scan(&share) == nil && rand.IntN(100) < share {
			c.write = 1
		}
	}
	return c.write > 0
}

type side struct {
	end  chan ari.Event
	name string
	skew int // milliseconds after the conversation began
}

// tap listens to the customer's line. It stays for the whole call: one that is opened while another of the same line closes can stay silent.
func (e *Engine) tap(c *Call, spy string) *Leg {
	c.mu.Lock()
	key := spy + c.cust.ID
	l := c.taps[key]
	c.mu.Unlock()
	if l != nil && l.Alive() {
		return l
	}
	l = e.newLeg(newID("sy-snoop-"), "")
	if err := e.ARI.Post(e.ctx, "/channels/"+c.cust.ID+"/snoop/"+l.ID, Q{"spy": spy, "whisper": "none", "app": "switchyard", "appArgs": "snoop"}); err != nil {
		e.dropLeg(l, 0)
		return nil
	}
	select {
	case <-l.up:
	case <-time.After(5 * time.Second):
		e.hangup(l)
		return nil
	}
	c.mu.Lock()
	if c.taps == nil {
		c.taps = map[string]*Leg{}
	}
	c.taps[key] = l
	c.mu.Unlock()
	return l
}

// side records one direction of the customer's line, or both.
func (e *Engine) side(c *Call, name, spy string, from time.Time) *side {
	l := e.tap(c, spy)
	if l == nil {
		return nil
	}
	s := &side{name: name, end: e.expect("rec:" + name)}
	if err := e.ARI.Post(e.ctx, "/channels/"+l.ID+"/record", Q{"name": name, "format": "wav", "ifExists": "overwrite"}); err != nil {
		e.unexpect("rec:" + name)
		return nil
	}
	s.skew = int(time.Since(from).Milliseconds())
	return s
}

// done stops it and waits for the file.
func (s *side) done(e *Engine) (secs int, ok bool) {
	if s == nil {
		return
	}
	defer e.unexpect("rec:" + s.name)
	e.ARI.Post(e.ctx, "/recordings/live/"+urlName(s.name)+"/stop", nil)
	select {
	case ev := <-s.end:
		return ev.Recording.Duration, ev.Type == "RecordingFinished"
	case <-time.After(5 * time.Second):
		return
	}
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
