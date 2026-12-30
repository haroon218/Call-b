package pbx

import (
	"context"
	"fmt"
	"github.com/haroon218/call-b/internal/ari"
	"github.com/haroon218/call-b/internal/safe"
	"log/slog"
	"slices"
	"strings"
	"time"
)

type Queue struct {
	ID, Company            int64
	Name, Number, Strategy string
	Ring, Wrapup           int
	MaxWait, MaxWaiting    int
	SLA, Priority          int
	Skill, MOH             string
	Welcome                int64
	ElseAI                 int64 // answers when nobody comes in time
	AnnounceEvery          int
	Announce, Callback     bool
	Record, Enabled        bool
	Hear, Tell             string         // music or ringing; what the agent is told before the caller comes on
	NextLevel              int            // seconds until the next level may help, 0: at once
	PauseAfter, SameAgent  int            // missed calls until a break; seconds to wait for the agent they know
	members                map[int64]int  // user -> level
	out                    map[int64]bool // members who are signed out of this queue
	WarnWaiting, WarnSecs  int
	waiting                []*entry
}

// entry is one caller waiting in a queue.
type entry struct {
	c        *Call
	since    time.Time
	priority int
	ctx      context.Context
	cancel   context.CancelFunc
	won      chan *party
	done     bool          // somebody took the call
	offering int           // phones that ring for this caller now
	only     int64         // wait for this agent: a supervisor chose them, or they know each other
	until    time.Time     // but not longer than this
	poke     chan struct{} // only has changed
	tried    map[int64]int
	passed   int64
	in       *native // the place in Asterisk's queue
	joined   time.Time
}

func (n *entry) nudge() {
	select {
	case n.poke <- struct{}{}:
	default:
	}
}

func (e *Engine) loadQueue(id int64) *Queue {
	q := &Queue{ID: id, members: map[int64]int{}, out: map[int64]bool{}}
	var welcome *int64
	var message int64
	var said string
	err := e.DB.Sys.QueryRow(e.ctx, `SELECT company_id,name,number,strategy,ring_seconds,wrapup_seconds,max_wait_seconds,max_waiting,sla_seconds,priority,lower(required_skill),(SELECT musiconhold FROM ast_queues a WHERE a.name=native_queue(queues.id,queues.strategy)),welcome_audio_id,announce_seconds,announce_position,callback_enabled,record_calls,enabled,warn_waiting,warn_seconds,coalesce(else_ai_id,0),hear,tell_agent,next_level_seconds,pause_after_missed,same_agent_seconds,coalesce(message_audio_id,0),native_say FROM queues WHERE id=$1`, id).
		Scan(&q.Company, &q.Name, &q.Number, &q.Strategy, &q.Ring, &q.Wrapup, &q.MaxWait, &q.MaxWaiting, &q.SLA, &q.Priority, &q.Skill, &q.MOH, &welcome, &q.AnnounceEvery, &q.Announce, &q.Callback, &q.Record, &q.Enabled, &q.WarnWaiting, &q.WarnSecs, &q.ElseAI, &q.Hear, &q.Tell, &q.NextLevel, &q.PauseAfter, &q.SameAgent, &message, &said)
	if err != nil {
		return nil
	}
	if welcome != nil {
		q.Welcome = *welcome
	}
	if say := e.saysWhileWaiting(q, message); say != said {
		e.DB.Sys.Exec(e.ctx, "UPDATE queues SET native_say=$2 WHERE id=$1", id, say)
	}
	rows, err := e.DB.Sys.Query(e.ctx, "SELECT user_id,level,signed_in FROM queue_members WHERE queue_id=$1", id)
	if err != nil {
		return nil
	}
	for rows.Next() {
		var u int64
		var l int
		var in bool
		rows.Scan(&u, &l, &in)
		q.members[u] = l
		if !in {
			q.out[u] = true
		}
	}
	rows.Close()
	e.mu.Lock()
	defer e.mu.Unlock()
	if old := e.queues[id]; old != nil { // keep the callers
		w := old.waiting
		*old = *q
		old.waiting = w
		return old
	}
	e.queues[id] = q
	return q
}

func (e *Engine) queue(id int64) *Queue {
	e.mu.Lock()
	q := e.queues[id]
	e.mu.Unlock()
	if q == nil {
		q = e.loadQueue(id)
	}
	return q
}

func (e *Engine) reloadQueues(company int64) {
	rows, err := e.DB.Sys.Query(e.ctx, "SELECT id FROM queues WHERE company_id=$1", company)
	if err != nil {
		return
	}
	live := map[int64]bool{}
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		live[id] = true
	}
	rows.Close()
	names, rules := []string{}, false
	for id := range live {
		if q := e.loadQueue(id); q != nil {
			names, rules = append(names, nativeName(q)), rules || q.NextLevel > 0
		}
	}
	go func() {
		defer safe.Catch()
		e.refresh(names, rules)
		select { // new members do not have the state of the person yet
		case e.mirrorAll <- struct{}{}:
		default:
		}
	}()
	e.mu.Lock()
	for id, q := range e.queues {
		if q.Company == company && !live[id] && len(q.waiting) == 0 {
			delete(e.queues, id)
		}
	}
	e.mu.Unlock()
}

// candidate is what the ring strategies look at.
type candidate struct {
	User     int64
	Level    int
	Tried    int
	Idle     time.Time
	Handled  int
	SkillLvl int
}

// candidates are who can take a call now. here: only with a phone that is connected, for callers who cannot wait until an app woke up. Caller holds e.mu.
func (e *Engine) candidates(q *Queue, tried map[int64]int, here bool) []candidate {
	out := []candidate{}
	for u, lvl := range q.members {
		a := e.agents[u]
		if a == nil || !a.free() || here && !a.Registered || q.out[u] {
			continue
		}
		c := candidate{User: u, Level: lvl, Tried: tried[u], Idle: a.IdleFrom, Handled: a.Handled}
		if q.Strategy == "skills" && q.Skill != "" {
			if c.SkillLvl = a.Skills[q.Skill]; c.SkillLvl == 0 {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

// dispatchLoop serves callers who wait for one certain agent. Everybody else is matched by Asterisk's queue, see native.go.
func (e *Engine) dispatchLoop() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-e.kick:
		case <-t.C:
		}
		e.guard(e.dispatch)
	}
}

func (e *Engine) dispatch() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, q := range e.queues {
		for _, n := range rank(q.waiting) {
			if n.only == 0 || n.offering > 0 || n.done || n.ctx.Err() != nil {
				continue
			}
			a := e.agents[n.only] // also someone on a break or outside the queue
			if a == nil || a.State == "offline" || a.Ext == nil || !a.reach() || !n.until.IsZero() && (time.Now().After(n.until) || a.State == "break") {
				n.only = 0
				e.dirty[q.Company] = true
				n.nudge()
				continue
			}
			if a.call != 0 || a.ringing != 0 || a.State == "wrapup" {
				continue // wait for them
			}
			a.ringing = n.c.ID
			n.tried[a.User]++
			n.offering++
			e.settle(a)
			p := &party{user: a.User, ext: a.Ext}
			go e.guard(func() {
				if win := e.offer(n.ctx, q, n, p, q.Ring); win != nil {
					n.won <- win
					return
				}
				e.mu.Lock()
				n.only = 0 // not there: back to everyone
				e.mu.Unlock()
				n.nudge()
			})
		}
	}
}

// ring calls several phones at once. The first to answer wins, the others stop ringing.
func (e *Engine) ring(ctx context.Context, c *Call, ps []*party, secs int) *party {
	type res struct {
		i  int
		ok bool
	}
	for _, p := range ps[:len(ps):len(ps)] { // every device of a person rings
		if p.out != nil {
			continue
		}
		on := e.phones(p.ext)
		p.late = len(on) == 0 && !c.intercom && c.Campaign == 0 && e.wakes(p.ext)
		for i, d := range on {
			if i == 0 {
				p.at = d
			} else {
				ps = append(ps, &party{user: p.user, ext: p.ext, at: d})
			}
		}
	}
	told := e.summon(c, ps, secs)
	end := time.Now().Add(time.Duration(secs) * time.Second)
	ch := make(chan res, len(ps))
	for i, p := range ps {
		if p.out != nil {
			o := *p.out
			o.timeout = secs
			p.leg = e.originate(o)
		} else if !p.late {
			p.leg = e.ringLeg(c, p, secs)
		}
		go func() {
			defer safe.Catch()
			if p.late && !e.lateLeg(ctx, c, p, end) {
				ch <- res{i, false}
				return
			}
			select {
			case <-p.leg.up:
				ch <- res{i, p.out == nil || e.accepts(ctx, c, p.leg)}
			case <-p.leg.Done():
				ch <- res{i, false}
			case <-p.no: // nil when nobody can refuse
				ch <- res{i, false}
			}
		}()
	}
	win := -1
	extra := 3
	for _, p := range ps {
		if p.out != nil {
			extra = 15 // time to press 1
		}
	}
	limit := time.After(time.Duration(secs+extra) * time.Second)
wait:
	for range ps {
		select {
		case r := <-ch:
			if r.ok && ps[r.i].leg.Alive() {
				win = r.i
				break wait
			}
			e.drop(ps[r.i])
		case g := <-c.grab:
			for _, p := range ps {
				e.drop(p)
			}
			told(g)
			c.log(e, "picked_up", map[string]any{"by": extNumber(g.ext)})
			return g
		case <-ctx.Done():
			break wait
		case <-limit:
			break wait
		}
	}
	for i, p := range ps {
		if i != win {
			e.drop(p)
		}
	}
	if win < 0 {
		told(nil)
		return nil
	}
	told(ps[win])
	return ps[win]
}

// waitInQueue holds the caller until an agent answers. port tells why it ended when p is nil.
func (e *Engine) waitInQueue(c *Call, q *Queue, priority int, patience time.Duration) (p *party, port string, err error) {
	e.mu.Lock()
	full := !q.Enabled || len(q.waiting) >= q.MaxWaiting
	e.mu.Unlock()
	if full {
		return nil, "full", nil
	}
	if c.Dir == "inbound" {
		if err = e.answer(c, c.cust); err != nil {
			return nil, "", err
		}
	}
	now := time.Now()
	c.mu.Lock()
	c.queue = q.ID
	if c.queuedAt.IsZero() {
		c.queuedAt = now
	}
	c.mu.Unlock()
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET queue_id=$2, queued_at=coalesce(queued_at,now()) WHERE id=$1", c.ID, q.ID)
	if q.Welcome != 0 {
		if m := e.audio(c.Company, q.Welcome); m != "" {
			if _, err = e.play(c.cust.ctx, c.cust, []string{m}, ""); err != nil {
				c.by("customer")
				return nil, "", errHangup
			}
		}
	}
	c.setStatus(e, "queued")
	c.log(e, "queued", map[string]any{"queue": q.Name})
	ctx, cancel := context.WithCancel(c.cust.ctx)
	if !c.keepSince.IsZero() { // moved from another queue: the time already waited counts
		now, c.keepSince = c.keepSince, time.Time{}
	}
	n := &entry{c: c, since: now, priority: priority, ctx: ctx, cancel: cancel, won: make(chan *party, 1), poke: make(chan struct{}, 1), tried: map[int64]int{}}
	if q.SameAgent > 0 {
		if u := e.knownAgent(c, q); u != 0 {
			n.only, n.until = u, time.Now().Add(time.Duration(q.SameAgent)*time.Second)
			c.log(e, "waits_for", map[string]any{"user_id": u})
		}
	}
	e.mu.Lock()
	q.waiting = append(q.waiting, n)
	e.dirty[c.Company] = true
	e.mu.Unlock()
	defer func() {
		cancel()
		e.mu.Lock()
		q.waiting = slices.DeleteFunc(q.waiting, func(x *entry) bool { return x == n })
		in := n.in
		n.in = nil
		e.dirty[c.Company] = true
		e.mu.Unlock()
		if p == nil { // an agent may have answered in the last moment
			select {
			case late := <-n.won:
				e.hangup(late.leg)
				if late.held != nil {
					e.hangup(late.held)
				}
				e.setBusy(late.user, 0, false)
			default:
			}
			e.leave(in)
		}
	}()
	maxWait := time.Duration(q.MaxWait) * time.Second
	if patience > 0 {
		maxWait = patience
	}
	end := time.Now().Add(maxWait)
	spare := 5 * time.Second // Asterisk tells the end itself
	if patience > 0 {
		spare = 0
	}
	limit := time.NewTimer(maxWait + spare)
	defer limit.Stop()

	// While the caller has no place in Asterisk's queue, they hear the music from us.
	music := false
	hold := func(on bool) {
		if on == music {
			return
		}
		music = on
		if q.Hear != "ringing" {
			e.moh(c.cust, q.MOH, on)
		} else if on {
			e.ARI.Post(e.ctx, "/channels/"+c.cust.ID+"/ring", nil)
		} else {
			e.ARI.Delete(e.ctx, "/channels/"+c.cust.ID+"/ring", nil)
		}
	}
	var in *native // same as n.in, which others read under the lock
	place := func(x *native) {
		in = x
		e.mu.Lock()
		n.in = x
		e.mu.Unlock()
	}
	again := time.NewTimer(0) // join now
	defer again.Stop()
	fails := 0
	e.mu.Lock()
	if n.only != 0 {
		again.Stop()
	}
	e.mu.Unlock()
	e.Kick()
	if n.only != 0 {
		hold(true)
	}
	out := func(why string) { // leaves the queue without being counted as someone who gave up
		x := in
		place(nil)
		e.withdraw(x, c, why)
		hold(false)
	}
	// order handles what an agent or supervisor asks for while the caller waits.
	order := func(m cmd) error {
		if m.op != "transfer" {
			m.reply <- fmt.Errorf("the caller is still waiting in the queue")
			return nil
		}
		m.reply <- nil
		out("transferred")
		if m.dest.Type == "queue" {
			c.keepSince = n.since
		}
		c.log(e, "transferred", map[string]any{"to": m.dest, "kind": "from_queue", "by": m.user})
		return moved{m.dest}
	}
	timeout := func() (*party, string, error) {
		c.log(e, "queue_timeout", nil)
		return nil, "timeout", nil
	}
	for {
		var left chan ari.Event
		var gone <-chan struct{}
		if in != nil {
			left, gone = in.left, in.leg.Done()
		}
		select {
		case <-again.C:
			if in != nil {
				continue
			}
			e.mu.Lock()
			pos, only := slices.Index(rank(q.waiting), n)+1, n.only
			n.joined = time.Now()
			e.mu.Unlock()
			if only != 0 {
				continue
			}
			x, err := e.join(q, n, pos, int(time.Until(end).Round(time.Second).Seconds()))
			if err == errHangup {
				continue // Done tells
			}
			if err != nil {
				if fails++; fails > 5 {
					slog.Error("Asterisk's queue does not take callers", "queue", q.ID, "err", err)
					hold(false)
					return timeout()
				}
				hold(true)
				again.Reset(time.Duration(fails) * time.Second)
				continue
			}
			hold(false)
			place(x)
		case <-n.poke: // to one agent, or back to everybody
			e.mu.Lock()
			only := n.only
			e.mu.Unlock()
			if only != 0 && in != nil {
				out("one agent")
				hold(true)
				e.Kick()
			} else if only == 0 && in == nil {
				again.Reset(0)
			}
		case w := <-n.won:
			x := in
			place(nil)
			if w.held != nil {
				e.unwait(x, c)
				w.in = x
			} else {
				e.withdraw(x, c, "taken")
			}
			hold(false)
			p = w
			if !c.cust.Alive() {
				p = nil
				e.hangup(w.leg)
				e.endNative(w, false)
				e.setBusy(w.user, 0, false)
				c.by("customer")
				return nil, "", errHangup
			}
			return p, "", nil
		case <-c.cust.Done():
			c.by("customer")
			c.log(e, "abandoned", map[string]any{"waited": int(time.Since(now).Seconds())})
			return nil, "", errHangup
		case ev := <-left:
			x := in
			place(nil)
			e.unwait(x, c)
			e.leave(x)
			why := ""
			if len(ev.Args) > 1 {
				why = ev.Args[1]
			}
			switch why {
			case "TIMEOUT":
				return timeout()
			case "FULL":
				return nil, "full", nil
			case "JOINEMPTY", "LEAVEEMPTY", "JOINUNAVAIL", "LEAVEUNAVAIL":
				c.log(e, "queue_empty", nil)
				return nil, "empty", nil
			}
			hold(true)
			again.Reset(300 * time.Millisecond)
		case <-gone:
			if len(left) > 0 {
				continue
			}
			x := in
			place(nil)
			e.unwait(x, c)
			e.leave(x)
			hold(true)
			again.Reset(time.Second)
		case <-limit.C:
			e.mu.Lock()
			rings := n.offering > 0 && patience == 0
			e.mu.Unlock()
			if rings { // let it ring to the end
				limit.Reset(time.Second)
				continue
			}
			out("timeout")
			return timeout()
		case d := <-c.cust.digits:
			if q.Callback && d == "1" {
				out("callback")
				e.addCallback(c, q)
				e.say(c, "", "We will call you back as soon as it is your turn. Goodbye.")
				c.mu.Lock()
				c.result = "callback"
				c.mu.Unlock()
				return nil, "", errHangup
			}
		case m := <-c.cmds:
			if to := order(m); to != nil {
				return nil, "", to
			}
		}
	}
}

// endNative tells Asterisk's queue that the conversation is over, and who ended it.
func (e *Engine) endNative(p *party, agent bool) {
	if p.held != nil && agent {
		e.hangup(p.held)
	}
	if p.in != nil {
		if agent { // the queue notes the end before the stand-in goes
			select {
			case <-p.in.leg.Done():
			case <-time.After(time.Second):
			}
		}
		e.leave(p.in)
		if !agent && p.held != nil { // Asterisk ends the other half itself. If we did it at once, the queue could note that the agent hung up
			select {
			case <-p.held.Done():
			case <-time.After(time.Second):
			}
		}
	}
	if p.held != nil {
		e.hangup(p.held)
	}
}

// knownAgent is who spoke to this customer last, when they belong to the queue and are here.
func (e *Engine) knownAgent(c *Call, q *Queue) int64 {
	c.mu.Lock()
	contact, phone := c.contact, c.Outside()
	c.mu.Unlock()
	var u int64
	e.DB.Sys.QueryRow(e.ctx, `SELECT agent_id FROM calls WHERE company_id=$1 AND id<>$2 AND agent_id IS NOT NULL AND connected_at IS NOT NULL AND started_at>now()-interval '90 days'
		AND (contact_id=nullif($3::bigint,0) OR from_number=$4 AND direction='inbound' OR to_number=$4 AND direction='outbound') ORDER BY id DESC LIMIT 1`, c.Company, c.ID, contact, phone).Scan(&u)
	if u == 0 {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.agents[u]
	if _, ok := q.members[u]; !ok || a == nil || q.out[u] || !a.reach() || a.State == "offline" || a.State == "break" {
		return 0
	}
	return u
}

func (e *Engine) addCallback(c *Call, q *Queue) {
	c.mu.Lock()
	ct := c.contact
	c.mu.Unlock()
	e.DB.Sys.Exec(e.ctx, "INSERT INTO callbacks(company_id,queue_id,phone,contact_id,call_id) SELECT $1,$2,$3,nullif($4,0),$5 WHERE NOT EXISTS (SELECT 1 FROM callbacks WHERE company_id=$1 AND phone=$3 AND status='pending')", c.Company, q.ID, c.Outside(), ct, c.ID)
	c.log(e, "callback_requested", nil)
}

// callbackLoop calls people back when an agent of their queue is free and nobody is waiting.
func (e *Engine) callbackLoop() {
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
		if !e.Online() {
			continue
		}
		e.remindCallbacks()
		rows, err := e.DB.Sys.Query(e.ctx, "SELECT id,company_id,queue_id,phone FROM callbacks WHERE status='pending' AND due_at<=now() AND queue_id IS NOT NULL AND user_id IS NULL ORDER BY id LIMIT 50")
		if err != nil {
			continue
		}
		type cb struct {
			id, company, queue int64
			phone              string
		}
		list := []cb{}
		for rows.Next() {
			var x cb
			rows.Scan(&x.id, &x.company, &x.queue, &x.phone)
			list = append(list, x)
		}
		rows.Close()
		used := map[int64]bool{}
		for _, x := range list {
			q := e.queue(x.queue)
			if q == nil || used[q.ID] {
				continue
			}
			e.loadMembers(q)
			e.mu.Lock()
			ok := len(q.waiting) == 0 && len(e.candidates(q, nil, true)) > 0
			e.mu.Unlock()
			if !ok {
				continue
			}
			used[q.ID] = true
			tag, _ := e.DB.Sys.Exec(e.ctx, "UPDATE callbacks SET status='dialing', attempts=attempts+1 WHERE id=$1 AND status='pending'", x.id)
			if tag.RowsAffected() == 0 {
				continue
			}
			go e.guard(func() {
				c, _ := e.dialCustomer(outbound{company: x.company, number: x.phone, source: "callback", ring: 30, dest: Dest{Type: "queue", ID: x.queue, Priority: 50}})
				ok := c != nil && !c.connected.IsZero()
				e.DB.Sys.Exec(e.ctx, "UPDATE callbacks SET done_at=CASE WHEN $2 THEN now() END, status=CASE WHEN $2 THEN 'done' WHEN attempts>=5 THEN 'failed' ELSE 'pending' END, due_at=now()+interval '10 minutes' WHERE id=$1", x.id, ok)
			})
		}
	}
}

// remindCallbacks tells people when it is time to call someone back.
func (e *Engine) remindCallbacks() {
	rows, err := e.DB.Sys.Query(e.ctx, "UPDATE callbacks b SET told_at=now() WHERE status='pending' AND user_id IS NOT NULL AND due_at<=now() AND told_at IS NULL RETURNING id,user_id,phone,note,coalesce((SELECT name FROM contacts c WHERE c.id=b.contact_id),'')")
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, user int64
		var phone, note, name string
		if rows.Scan(&id, &user, &phone, &note, &name) == nil {
			e.Hub.ToUser(user, "callback", map[string]any{"id": id, "phone": phone, "name": name, "note": note})
		}
	}
}

// loadMembers makes sure the agents of a queue are known, for example right after a restart.
func (e *Engine) loadMembers(q *Queue) {
	e.mu.Lock()
	miss := []int64{}
	for u := range q.members {
		if e.agents[u] == nil {
			miss = append(miss, u)
		}
	}
	e.mu.Unlock()
	for _, u := range miss {
		e.loadAgent(u)
	}
}

func safeName(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`"<>\,;`, r) {
			return -1
		}
		return r
	}, s))
}
