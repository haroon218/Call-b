package pbx

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/flow"
)

// Forwarding, do not disturb, ring groups, blocked callers and the codes people dial for them.

const maxForwards = 4

// away tells where the calls of an extension go now, before its phone rings. port says why the phone may not ring.
func (e *Engine) away(x *Ext) (target, port string) {
	switch {
	case x.Always != "":
		return x.Always, "always"
	case x.DND:
		return x.OnBusy, "busy"
	case e.taken(x.User):
		return x.OnBusy, "busy"
	case x.Also == "" && !e.connected(x) && !e.wakes(x):
		return x.OnOffline, "offline"
	}
	return "", ""
}

func (e *Engine) taken(user int64) bool {
	if user == 0 {
		return false
	}
	a := e.agent(user)
	if a == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return a.call != 0 || a.ringing != 0
}

// toExtension rings one person and follows their forwarding.
func (e *Engine) toExtension(c *Call, x *Ext) (string, error) {
	target, why := e.away(x)
	if why == "" {
		port, err := e.ringExtension(c, x)
		if err != nil || port == "after" {
			if port == "" && errors.Is(err, errHangup) { // the caller gave up
				e.missed(c, x)
			}
			return port, err
		}
		if target, why = x.OnNoAnswer, "no_answer"; x.OnOffline != "" && !e.connected(x) { // the app was woken and did not come
			target, why = x.OnOffline, "offline"
		}
	}
	if why != "always" {
		e.missed(c, x)
	}
	if target == "" {
		if why != "no_answer" {
			c.log(e, "unavailable", map[string]any{"extension": x.Number, "why": why})
		}
		return "no_answer", nil
	}
	return e.forward(c, x, target, why)
}

func (e *Engine) forward(c *Call, x *Ext, target, why string) (string, error) {
	if c.forwards++; c.forwards > maxForwards { // two people who forward to each other
		c.log(e, "forward_loop", map[string]any{"extension": x.Number})
		return "no_answer", nil
	}
	c.log(e, "forwarded", map[string]any{"extension": x.Number, "to": target, "why": why})
	if d, ok := e.inside(c.Company, target); ok {
		if d.Type == "extension" {
			if o := e.destExt(c.Company, d); o != nil && o.ID != x.ID {
				return e.toExtension(c, o)
			}
			return "no_answer", nil
		}
		return "", moved{d}
	}
	return e.toNumber(c, target, "")
}

// inside finds an internal number: a person, a queue or a ring group.
func (e *Engine) inside(company int64, n string) (d Dest, ok bool) {
	if len(n) > 6 || strings.HasPrefix(n, "+") {
		return
	}
	err := e.DB.Sys.QueryRow(e.ctx, `SELECT * FROM (SELECT 'extension',id FROM extensions WHERE company_id=$1 AND number=$2 AND enabled UNION ALL SELECT 'queue',id FROM queues WHERE company_id=$1 AND number=$2 AND enabled UNION ALL SELECT 'group',id FROM ring_groups WHERE company_id=$1 AND number=$2 AND enabled UNION ALL SELECT 'room',id FROM conference_rooms WHERE company_id=$1 AND number=$2 AND enabled UNION ALL SELECT 'ai',id FROM ai_agents WHERE company_id=$1 AND number=$2 AND enabled AND kind='phone') x LIMIT 1`, company, n).Scan(&d.Type, &d.ID)
	return d, err == nil
}

// mobile is the outside phone that rings together with the extension.
func (e *Engine) mobile(c *Call, x *Ext) *party {
	if x.Also == "" {
		return nil
	}
	ls := e.lines(c.Company, x.Also, "")
	if len(ls) == 0 {
		return nil
	}
	b, err := e.quote(c.Company, c.Client, ls[0].trunk, c.module(), "out", x.Also)
	if err != nil {
		c.log(e, "not_allowed", map[string]any{"trunk": ls[0].trunk, "reason": err.Error()})
		return nil
	}
	b.call = c.ID
	return &party{user: x.User, ext: x, out: &origin{endpoint: fmt.Sprintf("PJSIP/%s@t%d", ls[0].number, ls[0].trunk), callerID: ls[0].caller, account: c.Company, trunk: ls[0].trunk, bill: b}}
}

// accepts asks the person on an outside phone to press 1, so that a mailbox cannot take the call.
func (e *Engine) accepts(ctx context.Context, c *Call, l *Leg) bool {
	m, err := e.speech(c, "en", "You have a call. Press 1 to take it.")
	if err != nil {
		return false
	}
	ctx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	for range 3 {
		if k, err := e.play(ctx, l, []string{m}, "1"); err != nil {
			return false
		} else if k == "1" {
			return true
		}
		select {
		case k := <-l.digits:
			if k == "1" {
				return true
			}
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
			return false
		}
	}
	return false
}

// toGroup rings the people of a group. all: together. order and random: one after the other.
func (e *Engine) toGroup(c *Call, id int64, follow bool) (string, error) {
	var strategy, elseType, elseNumber, name string
	var secs int
	var record bool
	var elseID *int64
	if e.DB.Sys.QueryRow(e.ctx, "SELECT name,strategy,ring_seconds,record_calls,else_type,else_id,else_number FROM ring_groups WHERE id=$1 AND company_id=$2 AND enabled", id, c.Company).Scan(&name, &strategy, &secs, &record, &elseType, &elseID, &elseNumber) != nil {
		return "no_answer", errors.New("ring group not found")
	}
	rows, err := e.DB.Sys.Query(e.ctx, "SELECT extension_id FROM ring_group_members WHERE group_id=$1 ORDER BY position,id", id)
	if err != nil {
		return "", err
	}
	ids := []int64{}
	for rows.Next() {
		var n int64
		rows.Scan(&n)
		ids = append(ids, n)
	}
	rows.Close()
	if strategy == "random" {
		rand.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	}
	c.log(e, "ring_group", map[string]any{"group": name})
	c.setStatus(e, "ringing")
	e.ARI.Post(e.ctx, "/channels/"+c.cust.ID+"/ring", nil)
	defer e.ARI.Delete(e.ctx, "/channels/"+c.cust.ID+"/ring", nil)
	try := func(ids []int64) (*party, error) {
		ps := []*party{}
		people := []int64{}
		rung := []*Ext{}
		for _, n := range ids {
			x := e.ext("company_id=$1 AND id=$2", c.Company, n)
			if x == nil || x.DND || !e.reserve(x.User, c.ID) {
				continue
			}
			if x.User != 0 {
				people = append(people, x.User)
				rung = append(rung, x)
				v := e.view(c)
				v.Status = "ringing"
				e.Hub.ToUser(x.User, "call", v)
			}
			if e.connected(x) || e.wakes(x) {
				ps = append(ps, &party{user: x.User, ext: x})
			}
			if m := e.mobile(c, x); m != nil {
				ps = append(ps, m)
			}
		}
		var p *party
		if len(ps) > 0 {
			p = e.ring(c.cust.ctx, c, ps, secs)
		}
		for _, u := range people {
			e.release(u, c.ID)
			if p == nil || p.user != u {
				e.Hub.ToUser(u, "call_end", map[string]any{"id": c.ID, "result": map[bool]string{true: "missed", false: "taken"}[p == nil]})
			}
		}
		if p == nil {
			for _, x := range rung {
				e.missed(c, x)
			}
		}
		if !c.cust.Alive() {
			if p != nil {
				e.hangup(p.leg)
			}
			c.by("customer")
			return nil, errHangup
		}
		return p, nil
	}
	var p *party
	if strategy == "all" {
		p, err = try(ids)
	} else {
		for _, n := range ids {
			if p, err = try([]int64{n}); p != nil || err != nil {
				break
			}
		}
	}
	if err != nil {
		return "", err
	}
	if p != nil {
		if err := e.answer(c, c.cust); err != nil {
			e.hangup(p.leg)
			return "", err
		}
		e.ARI.Delete(e.ctx, "/channels/"+c.cust.ID+"/ring", nil)
		return "after", e.talk(c, *p, record, "")
	}
	c.log(e, "missed", map[string]any{"group": name})
	if follow && elseType != "" {
		if c.forwards++; c.forwards <= maxForwards {
			d := Dest{Type: elseType, Number: elseNumber}
			if elseID != nil {
				d.ID = *elseID
			}
			return "", moved{d}
		}
	}
	return "no_answer", nil
}

// reserve keeps a person for a ringing call. It says no when they are busy.
func (e *Engine) reserve(user, call int64) bool {
	if user == 0 {
		return true
	}
	a := e.agent(user)
	if a == nil {
		return true
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if a.call != 0 || a.ringing != 0 {
		return false
	}
	a.ringing = call
	e.settle(a)
	return true
}

func (e *Engine) release(user, call int64) {
	if a := e.agent(user); user != 0 && a != nil {
		e.mu.Lock()
		if a.ringing == call {
			a.ringing = 0
			e.settle(a)
		}
		e.mu.Unlock()
	}
}

// blocked looks a caller up in the company's block list. An entry that ends with * blocks everything that starts like it.
func (e *Engine) blocked(co *Company, from string) string {
	n := Norm(from, co.Country)
	if from == "anonymous" {
		n = "anonymous"
	}
	var action string
	if e.DB.Sys.QueryRow(e.ctx, "UPDATE blocked_numbers SET hits=hits+1,last_at=now() WHERE id=(SELECT id FROM blocked_numbers WHERE company_id=$1 AND (phone=$2 OR (right(phone,1)='*' AND starts_with($2,left(phone,-1)))) ORDER BY length(phone) DESC LIMIT 1) RETURNING action", co.ID, n).Scan(&action) != nil {
		return ""
	}
	return action
}

var codeRe = regexp.MustCompile(`^\*(71|72|73|74|75|76|77|78|79|97|98|45|46|8)([0-9]*)$`)

// code runs what a person dials with a star: *45 and *46 (with or without a queue number) sign in to and out of queues, *78 and *79 do not disturb on and off, *72<number> and *73 forwarding on and off, *8<extension> takes a ringing call, *8 alone any one nearby, *71<code> switches opening hours, *74<extension> speaks without ringing, *75<group> pages, *97 plays messages, *98 records the greeting, *76 and *77 sign out of and in at a shared phone.
func (e *Engine) code(l *Leg, x *Ext, dialed string) bool {
	m := codeRe.FindStringSubmatch(dialed)
	if m == nil {
		return false
	}
	tell := func(text string) { e.tell(l, x.Company, text) }
	set := func(sql, done string, a ...any) {
		if _, err := e.DB.Sys.Exec(e.ctx, "UPDATE extensions SET "+sql+" WHERE id=$1", append([]any{x.ID}, a...)...); err != nil {
			done = "This did not work. Try again."
		}
		e.Hub.ToUser(x.User, "forwarding", map[string]any{})
		tell(done)
	}
	if x.ID == 0 && m[1] != "75" {
		tell("Nobody is signed in at this phone. Dial star seven seven to sign in.")
		return true
	}
	switch m[1] {
	case "71":
		e.switchHours(l, x, m[2])
	case "74":
		if o := e.ext("company_id=$1 AND number=$2", x.Company, m[2]); o == nil || o.ID == x.ID {
			tell("There is no colleague with this number.")
		} else {
			return false // startCall does it
		}
	case "75":
		e.pageFrom(l, x, m[2])
	case "76", "77":
		tell("This phone belongs to one person.")
	case "97":
		e.listen(l, x, m[2])
	case "98":
		e.recordGreeting(l, x)
	case "45", "46": // sign in to or out of all queues, or the one with this number
		var q int64
		in := m[1] == "45"
		if m[2] != "" {
			e.DB.Sys.QueryRow(e.ctx, "SELECT id FROM queues WHERE company_id=$1 AND number=$2 AND enabled", x.Company, m[2]).Scan(&q)
		}
		if x.User == 0 || m[2] != "" && q == 0 || e.SignQueue(x.Company, x.User, q, in) != nil {
			tell("You do not belong to this queue.")
			break
		}
		if in {
			if a := e.agent(x.User); a != nil && a.State == "offline" {
				e.SetState(x.User, "available", "")
			}
			tell("You are signed in.")
			break
		}
		if q == 0 {
			e.SetState(x.User, "offline", "")
		}
		tell("You are signed out.")
	case "78":
		set("dnd=true", "Do not disturb is on.")
	case "79":
		set("dnd=false", "Do not disturb is off.")
	case "73":
		set("fwd_always=''", "Your calls are no longer forwarded.")
	case "72":
		if err := e.CheckForward(x.Company, x.ID, m[2]); err != nil {
			tell("Calls cannot be forwarded to this number.")
		} else {
			set("fwd_always=$2", "Your calls are now forwarded.", m[2])
		}
	case "8":
		var o *Ext
		var c *Call
		if m[2] == "" {
			c = e.ringingNear(x)
		} else {
			o = e.ext("company_id=$1 AND number=$2", x.Company, m[2])
		}
		if o != nil && o.User != 0 {
			if a := e.agent(o.User); a != nil {
				e.mu.Lock()
				c = e.calls[a.ringing]
				e.mu.Unlock()
			}
		}
		if c == nil {
			tell("This phone is not ringing.")
			return true
		}
		if e.ARI.Post(e.ctx, "/channels/"+l.ID+"/answer", nil) != nil {
			e.hangup(l)
			return true
		}
		l.markUp()
		select {
		case c.grab <- &party{leg: l, user: x.User, ext: x}:
		case <-time.After(2 * time.Second):
			tell("Someone else has taken this call.")
		}
	}
	return true
}

// CheckForward tells whether calls of an extension may go to a number.
func (e *Engine) CheckForward(company, ext int64, n string) error {
	if n == "" {
		return nil
	}
	if d, ok := e.inside(company, n); ok {
		if d.Type == "extension" && d.ID == ext {
			return errors.New("This is the same extension.")
		}
		return nil
	}
	if len(n) <= 6 && !strings.HasPrefix(n, "+") {
		return errors.New("No extension, queue or ring group has this number.")
	}
	if !numberRe.MatchString(n) || len(e.lines(company, n, "")) == 0 {
		return errors.New("There is no trunk or route for this number.")
	}
	return nil
}

// mailbox decides whether an unanswered call may leave a message.
func (e *Engine) mailbox(c *Call, x *Ext) error {
	if x.Voicemail {
		return e.voicemail(c, x, flow.Prompt{})
	}
	e.say(c, "", "Nobody is available. Please call again later. Goodbye.")
	return nil
}
