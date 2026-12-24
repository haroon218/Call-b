package pbx

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// Pacing is what the dialer knows when it decides how many numbers to call now.
type Pacing struct {
	Mode       string
	Free       int     // agents ready for a call
	Ringing    int     // calls of this campaign that nobody has answered yet
	Live       int     // all calls of this campaign
	Max        int     // most calls at once
	Ratio      float64 // power: calls per free agent, predictive: upper limit
	AnswerRate float64 // share of recent attempts that a person answered
	Abandoned  float64 // percent of answered calls that found no agent
	Cap        float64 // abandon limit in percent
}

// Pace returns how many new calls to start.
func Pace(p Pacing) int {
	room := p.Max - p.Live
	want := 0
	switch p.Mode {
	case "broadcast":
		want = room
	case "progressive":
		want = p.Free - p.Ringing
	case "power":
		want = int(math.Ceil(float64(p.Free)*p.Ratio)) - p.Ringing
	case "predictive":
		r := 1.0
		if p.AnswerRate > 0 && p.Abandoned < p.Cap {
			// Aim for one answered call per free agent, and slow down as the abandon rate nears the limit.
			r = 1 + (1/p.AnswerRate-1)*(1-p.Abandoned/p.Cap)
		}
		r = math.Min(math.Max(r, 1), math.Max(p.Ratio, 1))
		want = int(math.Floor(float64(p.Free)*r)) - p.Ringing
	}
	return max(0, min(want, room))
}

type campaign struct {
	ID, Company     int64
	Name, Mode      string
	Queue, Flow     *int64
	Caller          string
	Ratio, Cap      float64
	Max, Ring       int
	Attempts, Retry int
	From, To        string
	Days            []int32
	TZ              string
	AMD             bool
	AbandonAudio    *int64
	MachineAudio    *int64
	Recycle         map[string]int
	Local           bool
	Wait            int // seconds until the message that nobody is free
}

const campaignSQL = `SELECT id,company_id,name,mode,queue_id,flow_id,caller_id,dial_ratio::float8,abandon_cap::float8,max_channels,ring_seconds,max_attempts,retry_minutes,to_char(window_start,'HH24:MI'),to_char(window_end,'HH24:MI'),days,timezone,amd,abandon_audio_id,machine_audio_id,recycle,local_presence,agent_wait_seconds FROM campaigns WHERE `

func (e *Engine) campaigns(where string, args ...any) []*campaign {
	rows, err := e.DB.Sys.Query(e.ctx, campaignSQL+where, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []*campaign{}
	for rows.Next() {
		c := &campaign{}
		if rows.Scan(&c.ID, &c.Company, &c.Name, &c.Mode, &c.Queue, &c.Flow, &c.Caller, &c.Ratio, &c.Cap, &c.Max, &c.Ring, &c.Attempts, &c.Retry, &c.From, &c.To, &c.Days, &c.TZ, &c.AMD, &c.AbandonAudio, &c.MachineAudio, &c.Recycle, &c.Local, &c.Wait) == nil {
			out = append(out, c)
		}
	}
	return out
}

// InWindow says whether calls are allowed now. days uses 1 for Monday to 7 for Sunday.
func InWindow(now time.Time, tz, from, to string, days []int32) bool {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return false
	}
	t := now.In(loc)
	if days != nil && !slices.Contains(days, int32((int(t.Weekday())+6)%7+1)) {
		return false
	}
	hm := t.Format("15:04")
	return hm >= from && hm < to
}

func (e *Engine) dialerLoop() {
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(time.Second):
		}
		if e.Online() {
			e.guard(e.dialerTick)
		}
	}
}

func (e *Engine) dialerTick() {
	cs := e.campaigns("status='running' AND mode<>'preview' AND EXISTS (SELECT 1 FROM companies c WHERE c.id=company_id AND c.status<>'suspended' AND 'dialer'=ANY(c.modules)) ORDER BY id")
	usedByQueue := map[int64]int{}
	for _, c := range cs {
		if !InWindow(time.Now(), c.TZ, c.From, c.To, c.Days) {
			continue
		}
		p := Pacing{Mode: c.Mode, Max: c.Max, Ratio: c.Ratio, Cap: c.Cap}
		var q *Queue
		if c.Mode != "broadcast" {
			if c.Queue == nil {
				continue
			}
			if q = e.queue(*c.Queue); q == nil {
				continue
			}
			e.loadMembers(q)
		}
		e.mu.Lock()
		for _, k := range e.calls {
			if k.Campaign == c.ID {
				p.Live++
				k.mu.Lock()
				if k.answeredAt.IsZero() {
					p.Ringing++
				}
				k.mu.Unlock()
			}
		}
		if q != nil {
			p.Free = max(0, len(e.candidates(q, nil))-len(q.waiting)-usedByQueue[q.ID])
		}
		e.mu.Unlock()
		if c.Mode == "predictive" {
			var tries, answered, lost int
			e.DB.Sys.QueryRow(e.ctx, `SELECT count(*),count(*) FILTER (WHERE result IN ('answered','abandoned')) FROM (SELECT result FROM calls WHERE campaign_id=$1 AND ended_at IS NOT NULL ORDER BY id DESC LIMIT 100) x`, c.ID).Scan(&tries, &answered)
			if tries >= 20 {
				p.AnswerRate = float64(answered) / float64(tries)
			}
			var all int
			e.DB.Sys.QueryRow(e.ctx, `SELECT count(*) FILTER (WHERE result IN ('answered','abandoned')),count(*) FILTER (WHERE result='abandoned') FROM calls WHERE campaign_id=$1 AND started_at>now()-interval '30 days'`, c.ID).Scan(&all, &lost)
			if all > 0 {
				p.Abandoned = 100 * float64(lost) / float64(all)
			}
		}
		n := Pace(p)
		if co, err := e.company(c.Company); err == nil {
			n = min(n, co.MaxChannels-e.liveCalls(c.Company))
		}
		if q != nil {
			usedByQueue[q.ID] += p.Ringing + max(n, 0)
		}
		n = e.affordable(c, n)
		if n > 0 {
			e.dialBatch(c, n)
		}
		if p.Live == 0 && n > 0 {
			// Finished when nothing is left to try, now or later.
			var left bool
			e.DB.Sys.QueryRow(e.ctx, "SELECT exists(SELECT 1 FROM campaign_contacts WHERE campaign_id=$1 AND status IN ('pending','dialing'))", c.ID).Scan(&left)
			if !left {
				e.DB.Sys.Exec(e.ctx, "UPDATE campaigns SET status='finished' WHERE id=$1 AND status='running'", c.ID)
				e.Hub.ToPerm(c.Company, "campaigns.view", "campaign", map[string]any{"id": c.ID, "status": "finished"})
			}
		}
	}
}

// affordable keeps numbers in the list when the balance cannot pay for calling them.
func (e *Engine) affordable(c *campaign, n int) int {
	left, on := e.left(c.Company, 0)
	if !on || n <= 0 {
		return n
	}
	var phone string
	if left <= 0 || e.DB.Sys.QueryRow(e.ctx, "SELECT phone FROM campaign_contacts WHERE campaign_id=$1 AND status='pending' AND next_attempt_at<=now() ORDER BY attempts,next_attempt_at,id LIMIT 1", c.ID).Scan(&phone) != nil {
		return map[bool]int{true: 0, false: n}[left <= 0]
	}
	ls := e.lines(c.Company, phone, "")
	if len(ls) == 0 {
		return n
	}
	b, err := e.quote(c.Company, 0, ls[0].trunk, "dialer", "out", phone)
	if errors.Is(err, ErrBalance) {
		return 0
	}
	if err == nil && b.price.Amount(1) > 0 {
		n = min(n, int(left/b.price.Amount(1)))
	}
	return n
}

type target struct {
	id, contact int64
	name, phone string
	vars        map[string]string
}

func (e *Engine) claim(c *campaign, n int, user int64) []target {
	e.DB.Sys.Exec(e.ctx, `UPDATE campaign_contacts x SET status='dnc', result='do not call' FROM dnc d WHERE x.campaign_id=$1 AND x.status='pending' AND d.company_id=x.company_id AND d.phone=x.phone`, c.ID)
	set := "status='dialing', attempts=attempts+1"
	if user != 0 {
		set = fmt.Sprintf("locked_by=%d, next_attempt_at=now()+interval '10 minutes'", user)
	}
	rows, err := e.DB.Sys.Query(e.ctx, `UPDATE campaign_contacts SET `+set+` WHERE id IN (SELECT id FROM campaign_contacts WHERE campaign_id=$1 AND status='pending' AND next_attempt_at<=now() ORDER BY attempts, next_attempt_at, id LIMIT $2 FOR UPDATE SKIP LOCKED)
		RETURNING id,coalesce(contact_id,0),name,phone,data`, c.ID, n)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []target{}
	for rows.Next() {
		var t target
		var raw json.RawMessage
		rows.Scan(&t.id, &t.contact, &t.name, &t.phone, &raw)
		t.vars = map[string]string{}
		var d map[string]any
		json.Unmarshal(raw, &d)
		for k, v := range d {
			t.vars[k] = fmt.Sprint(v)
		}
		t.vars["name"], t.vars["phone"] = t.name, t.phone
		out = append(out, t)
	}
	return out
}

func (e *Engine) dialBatch(c *campaign, n int) {
	for _, t := range e.claim(c, n, 0) {
		go e.guard(func() { e.dialTarget(c, t) })
	}
}

// localCaller picks the company number that looks most like the number being called.
func (e *Engine) localCaller(company int64, phone string) (best string) {
	rows, err := e.DB.Sys.Query(e.ctx, "SELECT number FROM numbers WHERE company_id=$1 ORDER BY id", company)
	if err != nil {
		return
	}
	defer rows.Close()
	most := 0
	for rows.Next() {
		var n string
		rows.Scan(&n)
		i := 0
		for i < len(n) && i < len(phone) && n[i] == phone[i] {
			i++
		}
		if i > most {
			best, most = n, i
		}
	}
	return
}

func (e *Engine) dialTarget(c *campaign, t target) {
	caller := c.Caller
	if c.Local {
		if n := e.localCaller(c.Company, t.phone); n != "" {
			caller = n
		}
	}
	o := outbound{company: c.Company, number: t.phone, source: "campaign", caller: caller, ring: c.Ring, campaign: c.ID, contact: t.contact, vars: t.vars, amd: c.AMD}
	if c.Mode == "broadcast" {
		if c.Flow == nil {
			e.settleTarget(c, t.id, 0, "no call flow")
			return
		}
		o.dest = Dest{Type: "flow", ID: *c.Flow}
	} else {
		o.then = func(k *Call) error {
			k.noAgentWithin = time.Duration(c.Wait) * time.Second
			port, err := e.toQueue(k, *c.Queue, 10)
			if err == nil && port != "after" && k.cust.Alive() {
				k.mu.Lock()
				k.result = "abandoned"
				k.mu.Unlock()
				if m := ""; c.AbandonAudio != nil {
					if m = e.audio(c.Company, *c.AbandonAudio); m != "" {
						e.play(k.cust.ctx, k.cust, []string{m}, "")
						return nil
					}
				}
				e.say(k, "", "Hello. We called you, but all our agents are busy right now. We will try again later. Goodbye.")
			}
			return err
		}
	}
	if c.MachineAudio != nil {
		o.prepare = func(k *Call) { k.Vars["_machine_audio"] = fmt.Sprint(*c.MachineAudio) }
	}
	k, err := e.dialCustomer(o)
	if k == nil {
		e.settleTarget(c, t.id, 0, fmt.Sprint(err))
		return
	}
	res := k.result
	if c.Mode == "broadcast" && res == "ivr" {
		res = "answered"
	}
	e.settleTarget(c, t.id, k.ID, res)
}

// settleTarget stores the result of an attempt and plans the next one.
func (e *Engine) settleTarget(c *campaign, id, call int64, result string) {
	status, wait := "pending", c.Retry
	if m, ok := c.Recycle[result]; ok {
		wait = m
	}
	switch result {
	case "answered", "callback":
		status = "done"
	case "bad_number", "no call flow", "bad number":
		status = "failed"
	case "abandoned":
		wait = min(wait, 30)
	case "no_balance": // not a try: the call never left
		e.DB.Sys.Exec(e.ctx, "UPDATE campaign_contacts SET attempts=greatest(attempts-1,0) WHERE id=$1", id)
		wait = 5
	}
	// A disposition such as "call back later" may already have planned this entry: then keep that plan.
	e.DB.Sys.Exec(e.ctx, `UPDATE campaign_contacts SET result=$3, last_call_id=nullif($4,0), locked_by=NULL,
		status=CASE WHEN status='dnc' THEN 'dnc' WHEN $2='pending' AND attempts>=$5 THEN 'failed' ELSE $2 END,
		next_attempt_at=now()+make_interval(mins=>$6) WHERE id=$1 AND (status='dialing' OR locked_by IS NOT NULL)`, id, status, result, call, c.Attempts, wait)
	e.Hub.ToPerm(c.Company, "campaigns.view", "campaign", map[string]any{"id": c.ID})
}

// NextPreview reserves the next number of a preview campaign for an agent.
func (e *Engine) NextPreview(company, campaignID, user int64) (map[string]any, error) {
	cs := e.campaigns("id=$1 AND company_id=$2 AND mode='preview' AND status='running'", campaignID, company)
	if len(cs) == 0 {
		return nil, errors.New("this campaign is not running")
	}
	c := cs[0]
	if !InWindow(time.Now(), c.TZ, c.From, c.To, c.Days) {
		return nil, errors.New("it is outside the calling hours of this campaign")
	}
	ts := e.claim(c, 1, user)
	if len(ts) == 0 {
		return nil, errors.New("there is nobody left to call right now")
	}
	t := ts[0]
	return map[string]any{"id": t.id, "name": t.name, "phone": t.phone, "contact_id": t.contact, "vars": t.vars}, nil
}

// SkipPreview gives a reserved number back.
func (e *Engine) SkipPreview(company, entry, user int64) {
	e.DB.Sys.Exec(e.ctx, "UPDATE campaign_contacts SET locked_by=NULL, next_attempt_at=now()+interval '1 hour', result='skipped' WHERE id=$1 AND company_id=$2 AND locked_by=$3 AND status='pending'", entry, company, user)
}

// attachPreview connects a manual call with the list entry the agent was looking at.
func (e *Engine) attachPreview(c *Call, entry, user int64) {
	var camp, contact int64
	var name string
	if e.DB.Sys.QueryRow(e.ctx, "UPDATE campaign_contacts SET status='dialing', attempts=attempts+1 WHERE id=$1 AND company_id=$2 AND locked_by=$3 AND status='pending' RETURNING campaign_id,coalesce(contact_id,0),name", entry, c.Company, user).Scan(&camp, &contact, &name) != nil {
		return
	}
	cs := e.campaigns("id=$1", camp)
	if len(cs) == 0 {
		return
	}
	c.Campaign, c.Source = camp, "campaign"
	if cs[0].Queue != nil {
		e.queue(*cs[0].Queue)
		c.mu.Lock()
		c.queue = *cs[0].Queue
		c.mu.Unlock()
	}
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET campaign_id=$2, source='campaign', contact_id=nullif($3,0) WHERE id=$1", c.ID, camp, contact)
	c.onEnd = func(k *Call) { e.settleTarget(cs[0], entry, k.ID, k.result) }
}

func csvJoin(items []string, n int) string {
	if len(items) > n {
		return strings.Join(items[:n], ", ") + fmt.Sprintf(" and %d more", len(items)-n)
	}
	return strings.Join(items, ", ")
}
