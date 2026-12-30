package pbx

import (
	"errors"
	"github.com/haroon218/call-b/internal/safe"
	"github.com/jackc/pgx/v5"
	"slices"
	"strings"
	"time"
)

// Ext is a phone inside the company.
type Ext struct {
	ID, Company, User int64
	Number, Name      string
	Endpoint          string
	Desks             []string // the desk phones where this person sits, next to their own phone
	Ring              int
	Voicemail, Record bool
	DND, Web          bool
	Intercom          bool
	Also              string // rings at the same time

	Always, OnBusy, OnNoAnswer, OnOffline string // forwarding
}

// Agent is a person who can take calls. All fields are guarded by Engine.mu.
type Agent struct {
	User, Company int64
	Name          string
	Skills        map[string]int
	Ext           *Ext
	Registered    bool
	Stays         bool // calls come also while the app is closed: it is woken

	State    string // offline available break wrapup
	Reason   string
	Since    time.Time // of the shown state
	shown    string
	next     string // state to take after the current call or wrap-up
	nextWhy  string
	call     int64 // talking on this call
	ringing  int64
	lastCall int64
	held     int64 // a call that waits while they take another one on a real phone
	wrap     *time.Timer
	wrapEnd  time.Time
	IdleFrom time.Time
	missed   int
	Handled  int
	Talk     time.Duration
	day      string
}

// effective is the state people see. A phone conversation always wins over the chosen state.
func (a *Agent) effective() string {
	switch {
	case a.call != 0:
		return "on_call"
	case a.ringing != 0:
		return "ringing"
	}
	return a.State
}

func (a *Agent) free() bool {
	return a.State == "available" && a.call == 0 && a.ringing == 0 && a.reach() && a.Ext != nil
}

type AgentView struct {
	User       int64      `json:"user_id"`
	Name       string     `json:"name"`
	Extension  string     `json:"extension"`
	State      string     `json:"state"`
	Chosen     string     `json:"chosen"`
	Reason     string     `json:"reason"`
	Since      time.Time  `json:"since"`
	Next       string     `json:"next"`
	Registered bool       `json:"registered"`
	Stays      bool       `json:"stays"`
	Call       int64      `json:"call_id"`
	LastCall   int64      `json:"last_call_id"`
	WrapUntil  *time.Time `json:"wrap_until,omitempty"`
	Handled    int        `json:"handled"`
	TalkSec    int        `json:"talk_seconds"`
	Queues     []int64    `json:"queues"`    // member of
	Signed     []int64    `json:"signed_in"` // and signed in to
}

func (e *Engine) agentView(a *Agent) AgentView { // caller holds e.mu
	v := AgentView{User: a.User, Name: a.Name, State: a.effective(), Chosen: a.State, Reason: a.Reason, Since: a.Since, Next: a.next, Registered: a.Registered, Stays: a.Stays, Call: a.call, LastCall: a.lastCall, Handled: a.Handled, TalkSec: int(a.Talk.Seconds()), Queues: []int64{}, Signed: []int64{}}
	if a.call == 0 {
		v.Call = a.ringing
	}
	if a.Ext != nil {
		v.Extension = a.Ext.Number
	}
	if a.State == "wrapup" {
		t := a.wrapEnd
		v.WrapUntil = &t
	}
	for id, q := range e.queues {
		if _, ok := q.members[a.User]; ok {
			v.Queues = append(v.Queues, id)
			if !q.out[a.User] {
				v.Signed = append(v.Signed, id)
			}
		}
	}
	slices.Sort(v.Queues)
	slices.Sort(v.Signed)
	return v
}

// settle records a visible state change and tells the browser. Caller holds e.mu.
func (e *Engine) settle(a *Agent) {
	now := time.Now()
	if s := a.effective(); s != a.shown {
		a.shown, a.Since = s, now
		if a.free() {
			a.IdleFrom = now
		}
		user, company, reason := a.User, a.Company, a.Reason
		if s != "break" {
			reason = ""
		}
		go func() {
			defer safe.Catch()

			e.DB.Sys.Exec(e.ctx, "WITH x AS (UPDATE agent_state_log SET ended_at=$4 WHERE user_id=$2 AND ended_at IS NULL) INSERT INTO agent_state_log(company_id,user_id,state,started_at,reason) VALUES($1,$2,$3,$4,$5)", company, user, s, now, reason)
		}()
	}
	e.reflect(a.User)
	v := e.agentView(a)
	e.dirty[a.Company] = true
	e.Hub.ToUser(a.User, "agent", v) // never waits, and keeps the order of events
	if a.free() {
		e.Kick()
	}
}

// agent returns the agent, loading it on first use.
func (e *Engine) agent(user int64) *Agent {
	e.mu.Lock()
	a := e.agents[user]
	e.mu.Unlock()
	if a != nil {
		return a
	}
	return e.loadAgent(user)
}

func (e *Engine) loadAgent(user int64) *Agent {
	var company int64
	var name string
	var skills map[string]int
	if err := e.DB.Sys.QueryRow(e.ctx, "SELECT company_id,name,skills FROM users WHERE id=$1 AND company_id IS NOT NULL AND status='active'", user).Scan(&company, &name, &skills); err != nil {
		return nil
	}
	co, err := e.company(company)
	if err != nil {
		return nil
	}
	ext := e.ext("user_id=$1", user)
	reg := false
	if ext != nil {
		reg = e.connected(ext)
	}
	stay := false
	if ext != nil && e.Reach != nil {
		_, stay = e.Reach(user)
	}
	day := time.Now().In(co.Zone()).Format("2006-01-02")
	var n, secs int
	e.DB.Sys.QueryRow(e.ctx, "SELECT count(*),coalesce(sum(talk_seconds),0)::int FROM calls WHERE agent_id=$1 AND connected_at IS NOT NULL AND started_at >= ($2::date::timestamp AT TIME ZONE $3)", user, day, co.Zone().String()).Scan(&n, &secs)
	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.agents[user]
	if a == nil {
		a = &Agent{User: user, Company: company, State: "offline", shown: "offline", Since: time.Now()}
		e.agents[user] = a
	}
	a.Name, a.Skills, a.Ext, a.Registered, a.Stays = name, map[string]int{}, ext, reg, stay
	a.Handled, a.Talk, a.day = n, time.Duration(secs)*time.Second, day
	for k, v := range skills {
		a.Skills[strings.ToLower(k)] = v
	}
	e.reflect(user)
	return a
}

// reloadAgents refreshes names, skills and extensions after an edit.
func (e *Engine) reloadAgents(company int64) {
	e.mu.Lock()
	ids := []int64{}
	for id, a := range e.agents {
		if a.Company == company {
			ids = append(ids, id)
		}
	}
	e.mu.Unlock()
	for _, id := range ids {
		if e.loadAgent(id) == nil { // disabled
			e.mu.Lock()
			delete(e.agents, id)
			e.mu.Unlock()
			continue
		}
		e.Hub.ToUser(id, "desk", map[string]any{}) // queues or phone changed: an open desk loads again
	}
}

func (e *Engine) ext(where string, args ...any) *Ext {
	x := &Ext{}
	var user *int64
	var ep *string
	err := e.DB.Sys.QueryRow(e.ctx, "SELECT id,company_id,user_id,number,name,endpoint_id,ring_seconds,voicemail,record_calls,dnd,kind='webrtc',intercom,also_ring,fwd_always,fwd_busy,fwd_no_answer,fwd_offline,ARRAY(SELECT d.endpoint_id FROM desk_phones d WHERE d.extension_id=extensions.id AND d.enabled AND d.endpoint_id IS NOT NULL ORDER BY d.id) FROM extensions WHERE enabled AND ("+where+")", args...).Scan(&x.ID, &x.Company, &user, &x.Number, &x.Name, &ep, &x.Ring, &x.Voicemail, &x.Record, &x.DND, &x.Web, &x.Intercom, &x.Also, &x.Always, &x.OnBusy, &x.OnNoAnswer, &x.OnOffline, &x.Desks)
	if err != nil || ep == nil {
		return nil
	}
	x.Endpoint = *ep
	if user != nil {
		x.User = *user
	}
	return x
}

func (e *Engine) registered(endpoint string) (ok bool) {
	e.DB.Sys.QueryRow(e.ctx, "SELECT exists(SELECT 1 FROM ps_contacts WHERE endpoint=$1 AND expiration_time>extract(epoch FROM now()))", endpoint).Scan(&ok)
	return
}

// phones are the devices of an extension that are connected now: the own phone first, then the desks.
func (e *Engine) phones(x *Ext) []string {
	if len(x.Desks) == 0 {
		if e.registered(x.Endpoint) {
			return []string{x.Endpoint}
		}
		return nil
	}
	rows, err := e.DB.Sys.Query(e.ctx, "SELECT DISTINCT endpoint FROM ps_contacts WHERE endpoint=ANY($1) AND expiration_time>extract(epoch FROM now())", append([]string{x.Endpoint}, x.Desks...))
	if err != nil {
		return nil
	}
	on, _ := pgx.CollectRows(rows, pgx.RowTo[string])
	slices.SortFunc(on, func(a, b string) int { return slices.Index(x.Desks, a) - slices.Index(x.Desks, b) }) // the own one is not in the list: -1
	return on
}

func (e *Engine) connected(x *Ext) bool { return len(e.phones(x)) > 0 }

// line is the phone to ring when only one can: the browser or own phone, else the desk.
func (e *Engine) line(x *Ext) string {
	if on := e.phones(x); len(on) > 0 {
		return "PJSIP/" + on[0]
	}
	return "PJSIP/" + x.Endpoint
}

// refreshPhone runs when Asterisk reports that a device came or went.
func (e *Engine) refreshPhone(endpoint string) {
	time.Sleep(150 * time.Millisecond) // the contact row is written around the same moment
	e.mu.Lock()
	var who *Agent
	for _, a := range e.agents {
		if a.Ext != nil && (a.Ext.Endpoint == endpoint || slices.Contains(a.Ext.Desks, endpoint)) {
			who = a
		}
	}
	e.mu.Unlock()
	if who == nil {
		return
	}
	on := e.connected(who.Ext)
	e.mu.Lock()
	defer e.mu.Unlock()
	if who.Registered != on {
		who.Registered = on
		if on && who.free() {
			who.IdleFrom = time.Now()
		}
		e.settle(who)
	}
}

// phoneLoop compares what we know with the registrations in the database. Asterisk stays silent when a device
// comes back with the same address, and when a registration simply runs out.
func (e *Engine) phoneLoop() {
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
		rows, err := e.DB.Sys.Query(e.ctx, "SELECT DISTINCT endpoint FROM ps_contacts WHERE endpoint LIKE 'c%' AND expiration_time>extract(epoch FROM now())")
		if err != nil {
			continue
		}
		eps, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			continue
		}
		on := map[string]bool{}
		for _, x := range eps {
			on[x] = true
		}
		e.mu.Lock()
		for _, a := range e.agents {
			if a.Ext != nil && a.Registered != (on[a.Ext.Endpoint] || slices.ContainsFunc(a.Ext.Desks, func(d string) bool { return on[d] })) {
				a.Registered = !a.Registered
				if a.free() {
					a.IdleFrom = time.Now()
				}
				e.settle(a)
			}
		}
		e.mu.Unlock()
	}
}

// SetState is the agent's own choice, or a supervisor's.
func (e *Engine) SetState(user int64, state, reason string) error {
	if !slices.Contains([]string{"available", "break", "offline"}, state) {
		return errors.New("unknown state")
	}
	a := e.agent(user)
	if a == nil {
		return errors.New("this person cannot take calls")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if state == "available" && a.Ext == nil {
		return errors.New("this person has no extension yet, ask an administrator to add one")
	}
	if a.call != 0 { // take effect when the call ends
		a.next, a.nextWhy = state, reason
		e.settle(a)
		return nil
	}
	if a.wrap != nil {
		a.wrap.Stop()
		a.wrap = nil
	}
	a.State, a.Reason, a.next, a.missed = state, reason, "", 0
	if state == "available" {
		a.IdleFrom = time.Now()
	}
	if a.shown == "break" && state == "break" {
		a.shown = "" // a new break reason starts a new entry
	}
	e.settle(a)
	return nil
}

func (e *Engine) setBusy(user, call int64, on bool) {
	if user == 0 {
		return
	}
	a := e.agent(user)
	if a == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	a.ringing = 0
	switch {
	case on:
		if a.call != 0 && a.call != call { // a second call from a real phone, while the first one waits
			a.held = a.call
		}
		a.call, a.lastCall, a.missed = call, call, 0
	case a.call == call:
		a.call = 0
		e.unhold(a)
	case a.held == call:
		a.held = 0
	}
	e.settle(a)
}

// unhold goes back to the call that waited. Caller holds e.mu.
func (e *Engine) unhold(a *Agent) bool {
	id := a.held
	a.held = 0
	if e.calls[id] == nil {
		return false
	}
	a.call = id
	return true
}

// setRinging marks someone whose phone rings for a consultation, so no other call reaches them. setBusy ends it.
func (e *Engine) setRinging(user, call int64) {
	if a := e.agent(user); user != 0 && a != nil {
		e.mu.Lock()
		a.ringing = call
		e.settle(a)
		e.mu.Unlock()
	}
}

// doneTalking frees the agent and starts wrap-up for queue and campaign calls.
func (e *Engine) doneTalking(user int64, c *Call) {
	if user == 0 {
		return
	}
	a := e.agent(user)
	if a == nil {
		return
	}
	c.mu.Lock()
	qid := c.queue
	c.mu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if a.held == c.ID {
		a.held = 0
	}
	if a.call != c.ID {
		return
	}
	a.call = 0
	a.Handled++
	a.Talk += time.Since(a.Since)
	if e.unhold(a) {
		e.settle(a)
		return
	}
	secs := 0
	if q := e.queues[qid]; q != nil && a.State == "available" {
		secs = q.Wrapup
	}
	if secs > 0 {
		a.State, a.wrapEnd = "wrapup", time.Now().Add(time.Duration(secs)*time.Second)
		a.wrap = time.AfterFunc(time.Duration(secs)*time.Second, func() { defer safe.Catch(); e.EndWrap(user) })
	} else if a.next != "" {
		a.State, a.Reason, a.next = a.next, a.nextWhy, ""
	}
	e.settle(a)
}

// EndWrap finishes wrap-up early or on time.
func (e *Engine) EndWrap(user int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.agents[user]
	if a == nil || a.State != "wrapup" {
		return
	}
	if a.wrap != nil {
		a.wrap.Stop()
		a.wrap = nil
	}
	a.State = "available"
	if a.next != "" {
		a.State, a.Reason, a.next = a.next, a.nextWhy, ""
	}
	e.settle(a)
}

// ExtendWrap gives the agent more time to finish notes.
func (e *Engine) ExtendWrap(user int64, by time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.agents[user]
	if a == nil || a.State != "wrapup" || a.wrap == nil || time.Until(a.wrapEnd) > 10*time.Minute {
		return
	}
	a.wrapEnd = a.wrapEnd.Add(by)
	a.wrap.Reset(time.Until(a.wrapEnd))
	e.settle(a)
}

// OnlineChanged takes agents out of the queues when their last browser tab is closed.
func (e *Engine) OnlineChanged(company, user int64, online bool) {
	if online {
		return
	}
	time.AfterFunc(25*time.Second, func() {
		defer safe.Catch()
		e.mu.Lock()
		a := e.agents[user]
		e.mu.Unlock()
		if a == nil || e.Hub.Online(user) {
			return
		}
		e.mu.Lock()
		// Desk phones keep working without a browser.
		web := a.Ext == nil || !a.reach()
		skip := a.State == "offline" || !web
		e.mu.Unlock()
		if !skip {
			e.SetState(user, "offline", "")
		}
	})
}
