package pbx

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/zones"
	"github.com/jackc/pgx/v5"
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
	case "ai": // each line of the AI is an agent that is always there
		want = p.Free - p.Ringing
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
	ByZone          bool
	PerDay, Fresh   int // calls to one person a day; percent of the calls for people who are new
	Order, Mix, Alt string
	Filter          json.RawMessage
	StartAt, StopAt *time.Time
	Callers         []string
	CallerMax       int
	Tries           map[string]int // most calls with this result
	KeepOpen        bool
	Schedule        *int64
	Agent           *int64 // the AI that talks
	MachineText     string
}

const campaignSQL = `SELECT id,company_id,name,mode,queue_id,flow_id,caller_id,dial_ratio::float8,abandon_cap::float8,max_channels,ring_seconds,max_attempts,retry_minutes,to_char(window_start,'HH24:MI'),to_char(window_end,'HH24:MI'),days,timezone,amd,abandon_audio_id,machine_audio_id,recycle,local_presence,agent_wait_seconds,by_zone,max_per_day,fresh_share,lead_order,mix,alt_mode,filter,start_at,stop_at,callers,caller_max,tries,keep_open,schedule_id,agent_id,machine_text FROM campaigns WHERE `

func (e *Engine) campaigns(where string, args ...any) []*campaign {
	rows, err := e.DB.Sys.Query(e.ctx, campaignSQL+where, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []*campaign{}
	for rows.Next() {
		c := &campaign{}
		if rows.Scan(&c.ID, &c.Company, &c.Name, &c.Mode, &c.Queue, &c.Flow, &c.Caller, &c.Ratio, &c.Cap, &c.Max, &c.Ring, &c.Attempts, &c.Retry, &c.From, &c.To, &c.Days, &c.TZ, &c.AMD, &c.AbandonAudio, &c.MachineAudio, &c.Recycle, &c.Local, &c.Wait, &c.ByZone, &c.PerDay, &c.Fresh, &c.Order, &c.Mix, &c.Alt, &c.Filter, &c.StartAt, &c.StopAt, &c.Callers, &c.CallerMax, &c.Tries, &c.KeepOpen, &c.Schedule, &c.Agent, &c.MachineText) == nil {
			out = append(out, c)
		}
	}
	return out
}

// InWindow says whether calls are allowed now. days uses 1 for Monday to 7 for Sunday.
func InWindow(now time.Time, tz, from, to string, days []int32) bool {
	loc, err := zones.Place(tz)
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
	cs := e.campaigns("status='running' AND mode<>'preview' AND EXISTS (SELECT 1 FROM companies c WHERE c.id=company_id AND c.status<>'suspended' AND 'dialer'=ANY(c.modules)) ORDER BY priority DESC,id")
	usedByQueue, usedByAI := map[int64]int{}, map[int64]int{}
	for _, c := range cs {
		if !e.running(c) {
			continue
		}
		p := Pacing{Mode: c.Mode, Max: c.Max, Ratio: c.Ratio, Cap: c.Cap}
		var q *Queue
		lines := 0
		if c.Mode == "ai" {
			if c.Agent == nil || e.AIRoom == nil {
				continue
			}
			var err error
			if lines, err = e.AIRoom(e.ctx, c.Company, *c.Agent); err != nil {
				continue
			}
		} else if c.Mode != "broadcast" {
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
				if k.answeredAt.IsZero() || c.Mode == "ai" && k.aiTimes == 0 { // on its way to an agent
					p.Ringing++
				}
				k.mu.Unlock()
			}
		}
		if q != nil {
			p.Free = max(0, len(e.candidates(q, nil, true))-len(q.waiting)-usedByQueue[q.ID])
		} else if c.Mode == "ai" {
			p.Free = max(0, lines-usedByAI[*c.Agent])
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
		} else if c.Mode == "ai" {
			usedByAI[*c.Agent] += p.Ringing + max(n, 0)
		}
		if len(c.Callers) > 0 && n > 0 && len(e.fitCallers(c.Company, c.Callers)) > 0 { // when all rest, another number steps in
			if free, used := e.callers(c); c.CallerMax > 0 {
				room := 0
				for _, x := range free {
					room += c.CallerMax - used[strings.TrimPrefix(x, "+")]
				}
				n = min(n, room)
			}
		}
		if n > 0 && !e.someCaller(c) {
			n = 0
		}
		n = e.affordable(c, n)
		if n > 0 {
			e.dialBatch(c, n)
		}
		if p.Live == 0 && n > 0 && !c.KeepOpen && !e.anyLeft(c) {
			e.DB.Sys.Exec(e.ctx, "UPDATE campaigns SET status='finished' WHERE id=$1 AND status='running'", c.ID)
			e.Hub.ToPerm(c.Company, "campaigns.view", "campaign", map[string]any{"id": c.ID, "status": "finished"})
		}
	}
}

// running says whether a campaign works at this moment. After its last day it ends.
func (e *Engine) running(c *campaign) bool {
	now := time.Now()
	if c.StartAt != nil && now.Before(*c.StartAt) {
		return false
	}
	if c.StopAt != nil && now.After(*c.StopAt) {
		e.DB.Sys.Exec(e.ctx, "UPDATE campaigns SET status='finished' WHERE id=$1 AND status='running'", c.ID)
		e.Hub.ToPerm(c.Company, "campaigns.view", "campaign", map[string]any{"id": c.ID, "status": "finished"})
		return false
	}
	if c.Schedule != nil {
		if open, known := e.openNow(c.Company, *c.Schedule); known && !open {
			return false
		}
	}
	return true
}

// anyLeft says whether there is somebody to try, now or later.
func (e *Engine) anyLeft(c *campaign) bool {
	s, err := e.scope(c, nil, time.Now())
	if err != nil {
		return true
	}
	filter := ""
	if s.filter != "" {
		filter = " AND " + s.filter
	}
	left := true
	e.DB.Sys.QueryRow(e.ctx, "SELECT exists(SELECT 1"+leadsFrom+" AND (t.status='dialing' OR t.status='pending'"+listOn+filter+"))", s.args[:s.base]...).Scan(&left)
	return left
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

func (e *Engine) dialBatch(c *campaign, n int) {
	ls, err := e.take(c, n, 0)
	if err != nil {
		slog.Error("dialer", "campaign", c.ID, "error", err)
	}
	free, used := []string{}, map[string]int{}
	if len(ls) > 0 && len(c.Callers) > 0 {
		free, used = e.callers(c)
	}
	for _, l := range ls {
		caller := l.caller
		switch {
		case caller != "":
		case len(c.Callers) > 0:
			room := slices.DeleteFunc(slices.Clone(free), func(x string) bool { return c.CallerMax > 0 && used[strings.TrimPrefix(x, "+")] >= c.CallerMax })
			if len(room) == 0 {
				room = free
			}
			if c.Local {
				caller = nearest(room, l.number())
			}
			if caller == "" && len(room) > 0 {
				caller = slices.MinFunc(room, func(a, b string) int { return used[strings.TrimPrefix(a, "+")] - used[strings.TrimPrefix(b, "+")] })
			}
			used[strings.TrimPrefix(caller, "+")]++
		case c.Local:
			caller = e.localCaller(c.Company, l.number())
		}
		go e.guard(func() { e.dialTarget(c, l, first(caller, c.Caller)) })
	}
}

// localCaller picks the company number that looks most like the number being called.
func (e *Engine) localCaller(company int64, phone string) string {
	rows, err := e.DB.Sys.Query(e.ctx, "SELECT number FROM numbers WHERE company_id=$1 ORDER BY id", company)
	if err != nil {
		return ""
	}
	list, _ := pgx.CollectRows(rows, pgx.RowTo[string])
	return nearest(e.fitCallers(company, list), phone)
}

// TestCampaign calls one number the way the campaign does. Nobody's list changes.
func (e *Engine) TestCampaign(company, id int64, phone, name string) error {
	cs := e.campaigns("id=$1 AND company_id=$2", id, company)
	if len(cs) == 0 {
		return errors.New("campaign not found")
	}
	if !numberRe.MatchString(phone) {
		return errors.New("bad number")
	}
	c := *cs[0]
	c.AMD = false
	if c.Mode == "ai" {
		if c.Agent == nil {
			return errors.New("choose the AI agent of this campaign first")
		} else if _, err := e.AIRoom(e.ctx, company, *c.Agent); err != nil {
			return fmt.Errorf("the AI cannot call now: %w", err)
		}
	}
	go e.guard(func() {
		e.dialTarget(&c, &lead{phone: phone, name: name, vars: map[string]string{"name": name, "phone": phone}}, c.Caller)
	})
	return nil
}

func (e *Engine) dialTarget(c *campaign, t *lead, caller string) {
	o := outbound{company: c.Company, number: t.number(), source: "campaign", caller: caller, ring: c.Ring, campaign: c.ID, contact: t.contact, vars: t.vars, amd: c.AMD, lead: t.id, list: t.list}
	if t.id == 0 {
		o.campaign, o.source = 0, "test"
	}
	switch c.Mode {
	case "ai":
		if c.Agent == nil {
			e.settleTarget(c, t, 0, "failed")
			return
		}
		if c.MachineText != "" {
			o.machine = &flow.Prompt{Text: flow.Fill(c.MachineText, t.vars)}
		}
		o.then = func(k *Call) error { return e.aiCampaign(k, c) }
	case "broadcast":
		if c.Flow == nil {
			e.settleTarget(c, t, 0, "no call flow")
			return
		}
		o.dest = Dest{Type: "flow", ID: *c.Flow}
	default:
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
	o.prepare = func(k *Call) {
		if c.MachineAudio != nil {
			k.Vars["_machine_audio"] = fmt.Sprint(*c.MachineAudio)
		}
		e.DB.Sys.Exec(e.ctx, "UPDATE campaign_contacts SET last_call_id=$2 WHERE id=$1", t.id, k.ID) // an outcome that is chosen during the call finds its entry
	}
	k, err := e.dialCustomer(o)
	if k == nil {
		e.settleTarget(c, t, 0, fmt.Sprint(err))
		return
	}
	res := k.result
	switch {
	case c.Mode == "broadcast" && res == "ivr":
		res = "answered"
	case res == "ai" && k.heard:
		res = "answered"
	case res == "ai" && c.Mode == "ai": // picked up, and hung up without a word
		res = "hung_up"
	case res == "ai":
		res = "answered"
	}
	e.settleTarget(c, t, k.ID, res)
}

// aiCampaign lets the AI of a campaign talk. When it cannot, or when it hands over, the queue of the campaign takes the call.
func (e *Engine) aiCampaign(k *Call, c *campaign) error {
	k.brief = c.ID
	port, err := e.toAI(k, *c.Agent)
	if err != nil || port == "done" {
		return err
	}
	if c.Queue != nil {
		return moved{Dest{Type: "queue", ID: *c.Queue, Priority: 10}}
	}
	if port == "person" {
		return e.toPerson(k, *c.Agent)
	}
	k.mu.Lock()
	k.result = "abandoned"
	k.mu.Unlock()
	e.say(k, "", "Hello. We called you, but nobody is free right now. We will try again later. Goodbye.")
	return nil
}

// settleTarget stores the result of an attempt and plans the next one.
func (e *Engine) settleTarget(c *campaign, l *lead, call int64, result string) {
	if l.id == 0 {
		return
	}
	defer e.Hub.ToPerm(c.Company, "campaigns.view", "campaign", map[string]any{"id": c.ID})
	tx, err := e.DB.Sys.Begin(e.ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(e.ctx)
	// An outcome such as "call back later" may already have planned this entry: then keep that plan.
	if tx.QueryRow(e.ctx, "SELECT phone,alts,turn,attempts,calls,tally FROM campaign_contacts WHERE id=$1 AND status='dialing' FOR UPDATE", l.id).Scan(&l.phone, &l.alts, &l.turn, &l.attempts, &l.calls, &l.tally) != nil {
		return
	}
	status, wait := l.after(c, result)
	if err := e.keep(tx, l, status, wait, result); err != nil {
		slog.Error("dialer", "entry", l.id, "error", err)
		return
	}
	if call != 0 {
		tx.Exec(e.ctx, "UPDATE campaign_contacts SET last_call_id=$2 WHERE id=$1", l.id, call)
	}
	tx.Commit(e.ctx)
}

// NextPreview reserves the next number of a preview campaign for an agent.
func (e *Engine) NextPreview(company, campaignID, user int64) (map[string]any, error) {
	cs := e.campaigns("id=$1 AND company_id=$2 AND mode='preview' AND status='running'", campaignID, company)
	if len(cs) == 0 {
		return nil, errors.New("this campaign is not running")
	}
	c := cs[0]
	if !e.running(c) {
		return nil, errors.New("this campaign does not call at this time")
	}
	s, err := e.scope(c, nil, time.Now())
	if err != nil {
		return nil, err
	}
	if s.shut {
		return nil, errors.New("it is outside the calling hours of this campaign")
	}
	ts, err := e.take(c, 1, user)
	if err != nil {
		return nil, err
	}
	if len(ts) == 0 {
		return nil, errors.New("there is nobody left to call right now")
	}
	t := ts[0]
	return map[string]any{"id": t.id, "name": t.name, "phone": t.number(), "contact_id": t.contact, "vars": t.vars, "attempts": t.attempts, "list_id": t.list, "others": slices.DeleteFunc(append([]string{t.phone}, t.alts...), func(x string) bool { return x == t.number() })}, nil
}

// SkipPreview gives a reserved number back.
func (e *Engine) SkipPreview(company, entry, user int64) {
	e.DB.Sys.Exec(e.ctx, "UPDATE campaign_contacts SET locked_by=NULL, next_attempt_at=now()+interval '1 hour', result='skipped' WHERE id=$1 AND company_id=$2 AND locked_by=$3 AND status='pending'", entry, company, user)
}

// listed are the columns of the imported file, without what the call itself knows.
func listed(vars map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range vars {
		if v != "" && k != "name" && k != "phone" && !strings.HasPrefix(k, "_") {
			out[k] = v
		}
	}
	return out
}

// attachPreview connects a manual call with the list entry the agent was looking at.
func (e *Engine) attachPreview(c *Call, user int64) {
	l := &lead{}
	var camp int64
	var data map[string]any
	if e.DB.Sys.QueryRow(e.ctx, "SELECT id,campaign_id,coalesce(contact_id,0),list_id,name,data FROM campaign_contacts WHERE company_id=$1 AND locked_by=$2 AND status='pending' AND campaign_id IS NOT NULL AND (phone=$3 OR $3=ANY(alts)) ORDER BY next_attempt_at DESC LIMIT 1", c.Company, user, Norm(c.To, c.co.Country)).Scan(&l.id, &camp, &l.contact, &l.list, &l.name, &data) != nil {
		return
	}
	cs := e.campaigns("id=$1", camp)
	if len(cs) == 0 {
		return
	}
	e.DB.Sys.Exec(e.ctx, "UPDATE campaign_contacts SET status='dialing',attempts=attempts+CASE WHEN $2 AND turn>0 THEN 0 ELSE 1 END,calls=calls+1,last_at=now(),last_call_id=$3,waits='',turn=coalesce(array_position(alts,$4),0) WHERE id=$1", l.id, cs[0].Alt == "next", c.ID, Norm(c.To, c.co.Country))
	c.Campaign, c.List, c.Source = camp, l.list, "campaign"
	for k, v := range data {
		c.Vars[k] = fmt.Sprint(v)
	}
	c.facts = listed(c.Vars)
	c.Vars["name"], c.name = l.name, l.name
	if cs[0].Queue != nil {
		e.queue(*cs[0].Queue)
		c.mu.Lock()
		c.queue = *cs[0].Queue
		c.mu.Unlock()
	}
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET campaign_id=$2, source='campaign', contact_id=nullif($3,0), lead_id=$4, list_id=$5 WHERE id=$1", c.ID, camp, l.contact, l.id, l.list)
	c.onEnd = func(k *Call) { e.settleTarget(cs[0], l, k.ID, k.result) }
}

func csvJoin(items []string, n int) string {
	if len(items) > n {
		return strings.Join(items[:n], ", ") + fmt.Sprintf(" and %d more", len(items)-n)
	}
	return strings.Join(items, ", ")
}
