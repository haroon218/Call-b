package pbx

import (
	"cmp"
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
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
	members                map[int64]int  // user -> level
	out                    map[int64]bool // members who are signed out of this queue
	WarnWaiting, WarnSecs  int
	waiting                []*entry
	cursor                 int64 // last user served, for round robin
}

// entry is one caller waiting in a queue.
type entry struct {
	c        *Call
	since    time.Time
	priority int
	ctx      context.Context
	cancel   context.CancelFunc
	won      chan *party
	offering bool
	only     int64 // a supervisor chose this agent
	tried    map[int64]int
}

func (e *Engine) loadQueue(id int64) *Queue {
	q := &Queue{ID: id, members: map[int64]int{}, out: map[int64]bool{}}
	var welcome *int64
	err := e.DB.Sys.QueryRow(e.ctx, `SELECT company_id,name,number,strategy,ring_seconds,wrapup_seconds,max_wait_seconds,max_waiting,sla_seconds,priority,lower(required_skill),moh_class,welcome_audio_id,announce_seconds,announce_position,callback_enabled,record_calls,enabled,warn_waiting,warn_seconds,coalesce(else_ai_id,0) FROM queues WHERE id=$1`, id).
		Scan(&q.Company, &q.Name, &q.Number, &q.Strategy, &q.Ring, &q.Wrapup, &q.MaxWait, &q.MaxWaiting, &q.SLA, &q.Priority, &q.Skill, &q.MOH, &welcome, &q.AnnounceEvery, &q.Announce, &q.Callback, &q.Record, &q.Enabled, &q.WarnWaiting, &q.WarnSecs, &q.ElseAI)
	if err != nil {
		return nil
	}
	if welcome != nil {
		q.Welcome = *welcome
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
		w, cur := old.waiting, old.cursor
		*old = *q
		old.waiting, old.cursor = w, cur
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
	for id := range live {
		e.loadQueue(id)
	}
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

// order sorts agents into the sequence in which they should be tried. It is pure, so tests cover every strategy.
func order(strategy string, cs []candidate, cursor int64) []candidate {
	out := slices.Clone(cs)
	if strategy == "random" {
		rand.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	}
	turn := func(u int64) int64 { // round robin: the next ID after the cursor comes first
		if u > cursor {
			return u - cursor
		}
		return u + 1<<40
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Tried != b.Tried {
			return a.Tried < b.Tried
		}
		if a.Level != b.Level {
			return a.Level < b.Level
		}
		switch strategy {
		case "round_robin":
			return turn(a.User) < turn(b.User)
		case "fewest_calls":
			if a.Handled != b.Handled {
				return a.Handled < b.Handled
			}
			return a.Idle.Before(b.Idle)
		case "skills":
			if a.SkillLvl != b.SkillLvl {
				return a.SkillLvl > b.SkillLvl
			}
			return a.Idle.Before(b.Idle)
		case "linear":
			return a.User < b.User
		case "random":
			return false
		}
		return a.Idle.Before(b.Idle) // longest_idle, ring_all
	})
	return out
}

func (e *Engine) candidates(q *Queue, tried map[int64]int) []candidate { // caller holds e.mu
	out := []candidate{}
	for u, lvl := range q.members {
		a := e.agents[u]
		if a == nil || !a.free() || q.out[u] {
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

// dispatchLoop matches waiting callers with free agents. One loop serves all queues, so priorities hold across queues.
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
	type item struct {
		q *Queue
		n *entry
	}
	items := []item{}
	for _, q := range e.queues {
		if !q.Enabled {
			continue
		}
		for _, n := range q.waiting {
			if !n.offering && n.ctx.Err() == nil {
				items = append(items, item{q, n})
			}
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if pa, pb := a.q.Priority+a.n.priority, b.q.Priority+b.n.priority; pa != pb {
			return pa > pb
		}
		return a.n.since.Before(b.n.since)
	})
	for _, it := range items {
		var cs []candidate
		if u := it.n.only; u != 0 { // a supervisor chose: also someone on a break or outside the queue
			a := e.agents[u]
			if a == nil || a.State == "offline" || a.Ext == nil || !a.Registered {
				it.n.only = 0
				e.dirty[it.q.Company] = true
				continue
			}
			if a.call != 0 || a.ringing != 0 || a.State == "wrapup" {
				continue // wait for them
			}
			cs = []candidate{{User: u}}
		} else {
			cs = order(it.q.Strategy, e.candidates(it.q, it.n.tried), it.q.cursor)
		}
		if len(cs) == 0 {
			continue
		}
		if it.q.Strategy == "ring_all" && it.n.only == 0 {
			lvl, tried := cs[0].Level, cs[0].Tried
			n := 0
			for n < len(cs) && cs[n].Level == lvl && cs[n].Tried == tried && n < 30 {
				n++
			}
			cs = cs[:n]
		} else {
			cs = cs[:1]
		}
		ps := []*party{}
		for _, c := range cs {
			a := e.agents[c.User]
			a.ringing = it.n.c.ID
			it.n.tried[c.User]++
			it.q.cursor = c.User
			e.settle(a)
			ps = append(ps, &party{user: c.User, ext: a.Ext})
		}
		it.n.offering = true
		q, n := it.q, it.n
		go e.guard(func() { e.offer(q, n, ps) })
	}
}

func (e *Engine) offer(q *Queue, n *entry, ps []*party) {
	n.c.log(e, "offered", map[string]any{"users": users(ps), "queue": q.Name})
	v := e.view(n.c)
	v.Status = "ringing"
	for _, p := range ps {
		e.Hub.ToUser(p.user, "call", v)
	}
	win := e.ring(n.ctx, n.c, ps, q.Ring)
	for _, p := range ps {
		if win == nil || p.user != win.user {
			e.Hub.ToUser(p.user, "call_end", map[string]any{"id": n.c.ID, "result": map[bool]string{true: "missed", false: "taken"}[win == nil && n.ctx.Err() == nil]})
		}
	}
	e.mu.Lock()
	for _, p := range ps {
		a := e.agents[p.user]
		if a == nil {
			continue
		}
		if a.ringing == n.c.ID {
			a.ringing = 0
		}
		if win == nil && n.ctx.Err() == nil {
			a.missed++
			if a.missed >= 3 && a.State == "available" { // stop sending calls to an empty chair
				a.State, a.Reason, a.missed = "break", "Missed 3 calls", 0
			}
		}
		if win == nil || p.user != win.user {
			e.settle(a)
		}
	}
	n.offering = false
	if win == nil {
		n.only = 0 // not there: back to everyone
	}
	e.mu.Unlock()
	if win == nil {
		if n.ctx.Err() == nil {
			n.c.log(e, "missed", map[string]any{"users": users(ps)})
		}
		e.Kick()
		return
	}
	select {
	case n.won <- win:
	default:
		e.hangup(win.leg)
	}
}

func users(ps []*party) []int64 {
	out := []int64{}
	for _, p := range ps {
		out = append(out, p.user)
	}
	return out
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
		for i, d := range e.phones(p.ext) {
			if i == 0 {
				p.at = d
			} else {
				ps = append(ps, &party{user: p.user, ext: p.ext, at: d})
			}
		}
	}
	ch := make(chan res, len(ps))
	for i, p := range ps {
		if p.out != nil {
			o := *p.out
			o.timeout = secs
			p.leg = e.originate(o)
		} else {
			hdr := map[string]string{}
			if c.Campaign != 0 || c.intercom { // the customer is already waiting, so the phone answers by itself
				hdr = e.auto(cmp.Or(p.at, p.ext.Endpoint))
			}
			hdr["X-Call-Id"] = fmt.Sprint(c.ID)
			p.leg = e.originate(origin{endpoint: "PJSIP/" + cmp.Or(p.at, p.ext.Endpoint), callerID: c.callerIDForAgents(), account: c.Company, timeout: secs, headers: hdr})
		}
		go func() {
			select {
			case <-p.leg.up:
				ch <- res{i, p.out == nil || e.accepts(ctx, c, p.leg)}
			case <-p.leg.Done():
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
			e.hangup(ps[r.i].leg)
		case g := <-c.grab:
			for _, p := range ps {
				e.hangup(p.leg)
			}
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
			e.hangup(p.leg)
		}
	}
	if win < 0 {
		return nil
	}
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
	n := &entry{c: c, since: now, priority: priority, ctx: ctx, cancel: cancel, won: make(chan *party, 1), tried: map[int64]int{}}
	e.mu.Lock()
	q.waiting = append(q.waiting, n)
	e.dirty[c.Company] = true
	e.mu.Unlock()
	e.Kick()
	e.moh(c.cust, q.MOH, true)
	defer func() {
		cancel()
		e.mu.Lock()
		q.waiting = slices.DeleteFunc(q.waiting, func(x *entry) bool { return x == n })
		e.dirty[c.Company] = true
		e.mu.Unlock()
		if p == nil { // an agent may have answered in the last moment
			select {
			case late := <-n.won:
				e.hangup(late.leg)
				e.setBusy(late.user, 0, false)
			default:
			}
		}
	}()
	maxWait := time.Duration(q.MaxWait) * time.Second
	if patience > 0 {
		maxWait = patience
	}
	limit := time.After(maxWait)
	every := time.Duration(max(q.AnnounceEvery, 15)) * time.Second
	announce := time.NewTimer(5 * time.Second)
	if (!q.Announce && !q.Callback) || patience > 0 {
		announce.Stop()
	}
	won := func(w *party) (*party, string, error) {
		if !c.cust.Alive() {
			e.hangup(w.leg)
			e.setBusy(w.user, 0, false)
			return nil, "", errHangup
		}
		return w, "", nil
	}
	// order handles what an agent or supervisor asks for while the caller waits.
	order := func(m cmd) error {
		if m.op != "transfer" {
			m.reply <- fmt.Errorf("the caller is still waiting in the queue")
			return nil
		}
		m.reply <- nil
		e.moh(c.cust, "", false)
		if m.dest.Type == "queue" {
			c.keepSince = n.since
		}
		c.log(e, "transferred", map[string]any{"to": m.dest, "kind": "from_queue", "by": m.user})
		return moved{m.dest}
	}
	for {
		select {
		case w := <-n.won:
			e.moh(c.cust, "", false)
			return won(w)
		case <-c.cust.Done():
			c.by("customer")
			c.log(e, "abandoned", map[string]any{"waited": int(time.Since(now).Seconds())})
			return nil, "", errHangup
		case <-limit:
			e.moh(c.cust, "", false)
			c.log(e, "queue_timeout", nil)
			return nil, "timeout", nil
		case d := <-c.cust.digits:
			if q.Callback && d == "1" {
				e.moh(c.cust, "", false)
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
		case <-announce.C:
			media := []string{}
			if q.Announce {
				pos := e.position(q, n)
				if pos == 1 {
					media = append(media, "sound:queue-youarenext")
				} else {
					media = append(media, "sound:queue-thereare", fmt.Sprintf("number:%d", pos), "sound:queue-callswaiting")
				}
				media = append(media, "sound:queue-thankyou")
			}
			if q.Callback {
				if m, err := e.speech(c, "", "To keep your place and be called back, press 1."); err == nil {
					media = append(media, m)
				}
			}
			// Play without missing an agent who answers during the message.
			pctx, stop := context.WithCancel(ctx)
			key := make(chan string, 1)
			go func() { k, _ := e.play(pctx, c.cust, media, "1"); key <- k }()
			e.moh(c.cust, "", false)
			select {
			case k := <-key:
				if k == "1" {
					c.cust.digits <- "1"
				}
			case w := <-n.won:
				stop()
				<-key
				return won(w)
			case m := <-c.cmds:
				if to := order(m); to != nil {
					stop()
					<-key
					return nil, "", to
				}
			}
			stop()
			e.moh(c.cust, q.MOH, true)
			announce.Reset(every)
		}
	}
}

func (e *Engine) position(q *Queue, n *entry) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	pos := 1
	for _, x := range q.waiting {
		if x != n && ahead(x, n) {
			pos++
		}
	}
	return pos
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
			ok := len(q.waiting) == 0 && len(e.candidates(q, nil)) > 0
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
