package pbx

import (
	"cmp"
	"context"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/ari"
)

// Queues are Asterisk's own (app_queue), read live from the database. Two small channels tie them to our calls:
//
//	caller ── wait bridge ── stand-in ── Queue() ── agent's half ── nothing to hear
//
// The stand-in takes the caller's place in the queue: Asterisk plays the music, tells the position, keeps the order,
// chooses the agent and counts. When it chose, its call arrives here, we ring the phones of that person, and once they
// answer the caller moves into a conversation of our own, where transfer, listening in, recording and parking work as always.
// The two silent halves stay connected until the conversation ends, so Asterisk's talk times and "last called" are true.

// native is the caller's place in Asterisk's queue.
type native struct {
	leg    *Leg
	other  string // channel ID of the half that waits in the queue
	name   string // and its name, which AMI wants
	queue  string
	bridge string
	left   chan ari.Event
}

func nativeName(q *Queue) string {
	if q.Strategy == "linear" { // see migration 044
		return fmt.Sprintf("q%dl", q.ID)
	}
	return fmt.Sprintf("q%d", q.ID)
}

// join puts a stand-in for the caller into the queue. position 0 leaves the place to the priority.
func (e *Engine) join(q *Queue, n *entry, position, wait int) (*native, error) {
	c := n.c
	x := &native{queue: nativeName(q), other: fmt.Sprintf("sy-q%d-%s", c.ID, newID("")), bridge: newID("sy-w")}
	x.left = e.expect("left:" + x.other)
	x.leg = e.newLeg(newID("sy-"), "")
	e.mu.Lock()
	vars := map[string]string{"__SY_CALL": fmt.Sprint(c.ID), "QUEUE_PRIO": fmt.Sprint(n.priority), "SY_WAIT": fmt.Sprint(max(1, wait)), "SY_POS": "", "SY_OPT": "", "CHANNEL(accountcode)": fmt.Sprint(c.Company)}
	if position > 0 {
		vars["SY_POS"] = fmt.Sprint(position)
	}
	if q.Hear == "ringing" {
		vars["SY_OPT"] = "r"
	}
	if q.NextLevel > 0 {
		vars["QUEUE_MAX_PENALTY"] = "9"
	}
	e.mu.Unlock()
	if err := e.ARI.Do(e.ctx, "POST", "/bridges/"+x.bridge, Q{"type": "mixing,dtmf_events", "name": "sy-wait-" + fmt.Sprint(c.ID)}, nil, nil); err != nil {
		e.leave(x)
		return nil, err
	}
	err := e.ARI.Do(e.ctx, "POST", "/channels", Q{"endpoint": "Local/" + x.queue + "@sy-queue/n", "app": "switchyard", "appArgs": "leg", "callerId": c.callerIDForAgents(), "timeout": "10", "channelId": x.leg.ID, "otherChannelId": x.other}, map[string]any{"variables": vars}, nil)
	if err != nil {
		e.leave(x)
		return nil, err
	}
	select {
	case <-x.leg.up:
	case <-x.leg.Done():
		e.leave(x)
		return nil, fmt.Errorf("the queue %s did not take the caller", x.queue)
	case <-c.cust.Done():
		e.leave(x)
		return nil, errHangup
	}
	var ch struct{ Name string }
	if e.ARI.Do(e.ctx, "GET", "/channels/"+x.other, nil, nil, &ch) == nil {
		x.name = ch.Name
	}
	e.ARI.Post(e.ctx, "/bridges/"+x.bridge+"/addChannel", Q{"channel": c.cust.ID + "," + x.leg.ID})
	return x, nil
}

// unwait takes the caller out of the wait bridge. Whoever answers hears them next.
func (e *Engine) unwait(x *native, c *Call) {
	if x == nil || x.bridge == "" {
		return
	}
	if c.cust.Alive() {
		e.ARI.Post(e.ctx, "/bridges/"+x.bridge+"/removeChannel", Q{"channel": c.cust.ID})
	}
	e.ARI.Delete(e.ctx, "/bridges/"+x.bridge, nil)
	x.bridge = ""
}

// leave ends the stand-in without telling the queue anything else than that it hung up.
func (e *Engine) leave(x *native) {
	if x == nil {
		return
	}
	e.unexpect("left:" + x.other)
	if x.bridge != "" {
		e.ARI.Delete(e.ctx, "/bridges/"+x.bridge, nil)
		x.bridge = ""
	}
	e.hangup(x.leg)
}

// withdraw takes the caller out of the queue on purpose, so the queue does not count a caller who gave up.
func (e *Engine) withdraw(x *native, c *Call, why string) {
	if x == nil {
		return
	}
	e.unwait(x, c)
	if x.name == "" || !x.leg.Alive() {
		e.leave(x)
		return
	}
	if _, err := e.AMI.Ask(e.ctx, "QueueWithdrawCaller", map[string]string{"Queue": x.queue, "Caller": x.name, "WithdrawInfo": why}); err != nil {
		slog.Info("the queue did not let a caller go", "queue", x.queue, "err", err)
		e.leave(x)
		return
	}
	go func() { // the caller is out already, only their place may still be in the middle of an announcement
		defer safe.Catch()
		select {
		case <-x.left:
		case <-x.leg.Done():
		case <-time.After(time.Minute):
		}
		e.leave(x)
	}()
}

// reorder makes Asterisk's queue follow ours after a supervisor moved someone.
func (e *Engine) reorder(q *Queue) {
	e.orderMu.Lock()
	defer e.orderMu.Unlock()
	type one struct {
		name string
		prio int
	}
	e.mu.Lock()
	name, row := nativeName(q), []one{}
	for _, n := range rank(q.waiting) {
		if n.in != nil && n.in.name != "" {
			row = append(row, one{n.in.name, n.priority})
		}
	}
	e.mu.Unlock()
	for _, x := range row { // each one is put behind the equals before it, so the order of the calls is the order of the queue
		if _, err := e.AMI.Ask(e.ctx, "QueueChangePriorityCaller", map[string]string{"Queue": name, "Caller": x.name, "Priority": fmt.Sprint(x.prio), "Immediate": "yes"}); err != nil {
			slog.Debug("queue order", "queue", name, "err", err)
		}
	}
}

// refresh makes Asterisk read queues and their agents again. It also reads them by itself when somebody joins.
func (e *Engine) refresh(names []string, rules bool) {
	if !e.Online() {
		return
	}
	for _, n := range names {
		e.AMI.Ask(e.ctx, "QueueSummary", map[string]string{"Queue": n})
	}
	if rules {
		e.AMI.Ask(e.ctx, "QueueReload", map[string]string{"Rules": "yes"})
	}
}

// chosen runs when Asterisk's queue picked an agent for a caller. id is the channel that stands for the agent.
func (e *Engine) chosen(id string, user, call int64) {
	refuse := func() { e.ARI.Delete(e.ctx, "/channels/"+id, Q{"reason_code": "17"}) }
	a := e.agent(user)
	e.mu.Lock()
	var q *Queue
	var n *entry
	if c := e.calls[call]; c != nil {
		q, n = e.entryOf(c.Company, call)
	}
	if n == nil || a == nil || n.done || n.ctx.Err() != nil || n.only != 0 || !a.free() || n.c.Campaign != 0 && !a.Registered || q.out[user] {
		e.mu.Unlock()
		refuse()
		return
	}
	if _, ok := q.members[user]; !ok {
		e.mu.Unlock()
		refuse()
		return
	}
	if q.Strategy != "ring_all" && n.passed != user { // someone who just let it ring is asked again only after the others
		for _, x := range e.candidates(q, n.tried, n.c.Campaign != 0) {
			if x.User != user && x.Tried < n.tried[user] && e.levelOpen(q, n, x.Level) {
				n.passed = user // once: if Asterisk insists, there is a reason
				e.mu.Unlock()
				refuse()
				return
			}
		}
	}
	n.passed = 0
	a.ringing = call
	n.tried[user]++
	n.offering++
	e.settle(a)
	p := &party{user: user, ext: a.Ext}
	e.mu.Unlock()

	l := e.newLeg(id, "")
	ctx, cancel := context.WithCancel(n.ctx)
	defer cancel()
	stop := context.AfterFunc(l.ctx, cancel) // Asterisk's time to ring is over, or someone else answered
	win := e.offer(ctx, q, n, p, q.Ring+3)
	if win == nil {
		stop()
		e.hangup(l)
		return
	}
	stop()
	if win.user == user {
		win.held = l
		e.ARI.Post(e.ctx, "/channels/"+l.ID+"/answer", nil) // for Asterisk they talk now
	} else {
		e.hangup(l)
	}
	n.won <- win
}

// levelOpen says whether a level may help already. Caller holds e.mu.
func (e *Engine) levelOpen(q *Queue, n *entry, level int) bool {
	return q.NextLevel == 0 || level <= 1+int(time.Since(n.joined).Seconds())/q.NextLevel
}

// offer rings one agent for a waiting caller. It returns who took the call.
func (e *Engine) offer(ctx context.Context, q *Queue, n *entry, p *party, secs int) *party {
	n.c.log(e, "offered", map[string]any{"users": []int64{p.user}, "queue": q.Name})
	v := e.view(n.c)
	v.Status = "ringing"
	e.Hub.ToUser(p.user, "call", v)
	win := e.ring(ctx, n.c, []*party{p}, secs)
	if win != nil && win.user == p.user && q.Tell != "nothing" {
		e.whisper(q, n, win.leg)
	}
	e.mu.Lock()
	taken := n.done || n.ctx.Err() != nil
	if win != nil && !taken && win.leg.Alive() {
		n.done = true
	} else if win != nil {
		defer e.hangup(win.leg)
		win = nil
	}
	if a := e.agents[p.user]; a != nil {
		if a.ringing == n.c.ID && (win == nil || win.user != p.user) {
			a.ringing = 0
		}
		if win == nil && !taken {
			a.missed++
			if q.PauseAfter > 0 && a.missed >= q.PauseAfter && a.State == "available" { // stop sending calls to an empty chair
				a.State, a.Reason, a.missed = "break", fmt.Sprintf("Missed %d calls", a.missed), 0
				if q.PauseAfter == 1 {
					a.Reason = "Missed a call"
				}
			}
		}
		if win == nil || win.user != p.user {
			e.settle(a)
		}
	}
	n.offering--
	e.dirty[n.c.Company] = true
	e.mu.Unlock()
	if win == nil || win.user != p.user {
		e.Hub.ToUser(p.user, "call_end", map[string]any{"id": n.c.ID, "result": map[bool]string{true: "taken", false: "missed"}[taken || win != nil]})
	}
	if win == nil && !taken {
		n.c.log(e, "missed", map[string]any{"users": []int64{p.user}})
	}
	return win
}

// whisper says to the agent which queue the caller comes from, before they are connected.
func (e *Engine) whisper(q *Queue, n *entry, l *Leg) {
	text := q.Name + "."
	if s := int(time.Since(n.since).Seconds()); q.Tell == "queue_and_wait" && s >= 10 {
		text += fmt.Sprintf(" Waiting %d seconds.", s/10*10)
		if s >= 90 {
			text = q.Name + fmt.Sprintf(". Waiting %d minutes.", (s+30)/60)
		}
	}
	if m, err := e.speech(n.c, "", text); err == nil {
		e.play(l.ctx, l, []string{m}, "")
	}
}

// ── what Asterisk knows about agents ──

type mirrored struct {
	state, reason string
	paused        bool
}

func (a *Agent) mirror() mirrored { // caller holds e.mu
	m := mirrored{state: "NOT_INUSE", paused: a.State == "break"}
	if m.paused {
		m.reason = cmp.Or(a.Reason, "Break")
	}
	switch {
	case a.call != 0:
		m.state = "INUSE"
	case a.ringing != 0:
		m.state = "RINGING"
	case a.State == "offline" || !a.reach() || a.Ext == nil:
		m.state = "UNAVAILABLE"
	case a.State == "wrapup":
		m.state = "BUSY"
	}
	return m
}

func (e *Engine) reflect(user int64) { // caller holds e.mu
	e.unsent[user] = true
	select {
	case e.mirrorKick <- struct{}{}:
	default:
	}
}

// mirrorLoop tells Asterisk's queues who is free. One loop, so a newer state never arrives before an older one.
func (e *Engine) mirrorLoop() {
	sent := map[int64]mirrored{}
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-e.mirrorKick:
		case <-e.mirrorAll: // Asterisk came back, or members changed
			clear(sent)
			e.mu.Lock()
			for u := range e.agents {
				e.unsent[u] = true
			}
			e.mu.Unlock()
		}
		if !e.Online() {
			continue
		}
		for {
			e.mu.Lock()
			var a *Agent
			for u := range e.unsent {
				delete(e.unsent, u)
				if a = e.agents[u]; a != nil {
					break
				}
			}
			if a == nil {
				e.mu.Unlock()
				break
			}
			m, user := a.mirror(), a.User
			e.mu.Unlock()
			old, had := sent[user]
			if old == m && had {
				continue
			}
			if !had || old.state != m.state {
				if err := e.ARI.Do(e.ctx, "PUT", "/deviceStates/"+url.PathEscape(fmt.Sprintf("Stasis:agent-%d", user)), Q{"deviceState": m.state}, nil, nil); err != nil {
					slog.Debug("agent state", "user", user, "err", err)
					continue
				}
			}
			if !had || old.paused != m.paused || old.reason != m.reason {
				t, err := e.DB.Sys.Exec(e.ctx, "UPDATE queue_members SET paused=$2,pause_reason=$3 WHERE user_id=$1 AND (paused,pause_reason) IS DISTINCT FROM ($2,$3)", user, m.paused, m.reason)
				if err == nil && (t.RowsAffected() > 0 || had) {
					e.AMI.Ask(e.ctx, "QueuePause", map[string]string{"Interface": agentInterface(user), "Paused": fmt.Sprint(m.paused), "Reason": m.reason}) // refused when no queue with this person is in memory: it reads the table then
				}
			}
			sent[user] = m
		}
	}
}

func agentInterface(user int64) string { return fmt.Sprintf("Local/a%08d@sy-agent/n", user) }

// clearStates forgets what a previous process said about agents who are not here yet.
func (e *Engine) clearStates() {
	var all []struct{ Name, State string }
	if e.ARI.Do(e.ctx, "GET", "/deviceStates", nil, nil, &all) != nil {
		return
	}
	for _, x := range all {
		u, ok := strings.CutPrefix(x.Name, "Stasis:agent-")
		if id, err := strconv.ParseInt(u, 10, 64); ok && err == nil && x.State != "UNAVAILABLE" {
			e.mu.Lock()
			known := e.agents[id] != nil
			e.mu.Unlock()
			if !known {
				e.ARI.Do(e.ctx, "PUT", "/deviceStates/"+url.PathEscape(x.Name), Q{"deviceState": "UNAVAILABLE"}, nil, nil)
			}
		}
	}
}

// saysWhileWaiting are the sounds that Asterisk repeats to waiting callers: the offer of a call back, and the queue's own message.
func (e *Engine) saysWhileWaiting(q *Queue, message int64) string {
	out := []string{}
	if co, err := e.company(q.Company); err == nil && q.Callback {
		if m, err := e.speech(&Call{Company: q.Company, co: co}, "", "To keep your place and be called back, press 1."); err == nil {
			out = append(out, strings.TrimPrefix(m, "sound:"))
		}
	}
	if message != 0 {
		if m := e.audio(q.Company, message); m != "" {
			out = append(out, strings.TrimPrefix(m, "sound:"))
		}
	}
	out = slices.DeleteFunc(out, func(s string) bool { return strings.ContainsAny(s, ",;|&") })
	return strings.Join(out, ",")
}
