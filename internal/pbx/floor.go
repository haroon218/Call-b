package pbx

import (
	"cmp"
	"context"
	"slices"
	"sort"
	"time"
)

type WaitView struct {
	Call     int64     `json:"call_id"`
	From     string    `json:"from"`
	Name     string    `json:"name"`
	Since    time.Time `json:"since"`
	Priority int       `json:"priority"`
	Ringing  bool      `json:"ringing"`
	Only     int64     `json:"for_user"` // kept for this agent
	Contact  int64     `json:"contact_id"`
	Via      string    `json:"via"`
}

// Member is one agent's place in a queue.
type Member struct {
	User  int64 `json:"user_id"`
	Level int   `json:"level"`
	In    bool  `json:"signed_in"`
}

type QueueView struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	SLA       int        `json:"sla_seconds"`
	MaxWait   int        `json:"max_wait"`
	Strategy  string     `json:"strategy"`
	Waiting   []WaitView `json:"waiting"`
	Members   []Member   `json:"members"`
	Priority  int        `json:"priority"`
	WarnCount int        `json:"warn_waiting"`
	WarnSecs  int        `json:"warn_seconds"`
	Ready     int        `json:"ready"`
	Busy      int        `json:"busy"`
	Paused    int        `json:"paused"`
	Offered   int        `json:"offered"`
	Answered  int        `json:"answered"`
	InSLA     int        `json:"in_sla"`
	Abandoned int        `json:"abandoned"`
	AvgWait   int        `json:"avg_wait"`
	AvgTalk   int        `json:"avg_talk"`
}

type Floor struct {
	At     time.Time   `json:"at"`
	Online bool        `json:"online"`
	Queues []QueueView `json:"queues"`
	Agents []AgentView `json:"agents"`
	Calls  []View      `json:"calls"`
	Rooms  []RoomView  `json:"rooms"`
}

// Floor is a full picture of what happens in a company right now, with today's numbers.
func (e *Engine) Floor(ctx context.Context, company int64) (*Floor, error) {
	co, err := e.company(company)
	if err != nil {
		return nil, err
	}
	// Know all queues and agents, also those that have been quiet since the last restart.
	rows, err := e.DB.Sys.Query(ctx, "SELECT id FROM queues WHERE company_id=$1 AND enabled", company)
	if err != nil {
		return nil, err
	}
	ids := []int64{}
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		e.queue(id)
	}
	if rows, err = e.DB.Sys.Query(ctx, "SELECT u.id FROM users u WHERE u.company_id=$1 AND u.status='active' AND (EXISTS (SELECT 1 FROM extensions x WHERE x.user_id=u.id AND x.enabled) OR EXISTS (SELECT 1 FROM queue_members m WHERE m.user_id=u.id))", company); err != nil {
		return nil, err
	}
	us := []int64{}
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		us = append(us, id)
	}
	rows.Close()
	for _, u := range us {
		e.agent(u)
	}
	today := time.Now().In(co.Zone()).Format("2006-01-02")
	type stat struct{ offered, answered, sla, lost, wait, talk int }
	stats := map[int64]stat{}
	if rows, err = e.DB.Sys.Query(ctx, `SELECT c.queue_id,count(*),count(c.connected_at),count(*) FILTER (WHERE c.connected_at IS NOT NULL AND c.wait_seconds<=q.sla_seconds),count(*) FILTER (WHERE c.result='abandoned'),
		coalesce(avg(c.wait_seconds) FILTER (WHERE c.connected_at IS NOT NULL),0)::int,coalesce(avg(c.talk_seconds) FILTER (WHERE c.connected_at IS NOT NULL),0)::int
		FROM calls c JOIN queues q ON q.id=c.queue_id WHERE c.company_id=$1 AND c.queued_at IS NOT NULL AND c.ended_at IS NOT NULL AND c.started_at>=($2::date::timestamp AT TIME ZONE $3) GROUP BY 1`, company, today, co.Zone().String()); err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var s stat
		rows.Scan(&id, &s.offered, &s.answered, &s.sla, &s.lost, &s.wait, &s.talk)
		stats[id] = s
	}
	rows.Close()

	f := &Floor{At: time.Now(), Online: e.Online(), Queues: []QueueView{}, Agents: []AgentView{}, Calls: []View{}, Rooms: e.roomViews(company)}
	live := []*Call{}
	e.mu.Lock()
	for _, q := range e.queues {
		if q.Company != company || !q.Enabled {
			continue
		}
		s := stats[q.ID]
		v := QueueView{ID: q.ID, Name: q.Name, SLA: q.SLA, MaxWait: q.MaxWait, Strategy: q.Strategy, Waiting: []WaitView{}, Members: []Member{}, Priority: q.Priority, WarnCount: q.WarnWaiting, WarnSecs: q.WarnSecs, Offered: s.offered, Answered: s.answered, InSLA: s.sla, Abandoned: s.lost, AvgWait: s.wait, AvgTalk: s.talk}
		for u, lvl := range q.members {
			if e.agents[u] != nil {
				v.Members = append(v.Members, Member{u, lvl, !q.out[u]})
			}
			if a := e.agents[u]; a != nil && !q.out[u] {
				switch a.effective() {
				case "available":
					if a.Registered {
						v.Ready++
					} else {
						v.Paused++
					}
				case "on_call", "ringing", "wrapup":
					v.Busy++
				case "break":
					v.Paused++
				}
			}
		}
		slices.SortFunc(v.Members, func(a, b Member) int { return cmp.Or(a.Level-b.Level, int(a.User-b.User)) })
		for _, n := range rank(q.waiting) {
			n.c.mu.Lock()
			v.Waiting = append(v.Waiting, WaitView{Call: n.c.ID, From: n.c.Outside(), Name: n.c.name, Since: n.since, Priority: n.priority, Ringing: n.offering > 0, Only: n.only, Contact: n.c.contact, Via: n.c.via()})
			n.c.mu.Unlock()
		}
		f.Queues = append(f.Queues, v)
	}
	for _, a := range e.agents {
		if a.Company == company {
			f.Agents = append(f.Agents, e.agentView(a))
		}
	}
	for _, c := range e.calls {
		if c.Company == company {
			live = append(live, c)
		}
	}
	e.mu.Unlock()
	for _, c := range live {
		f.Calls = append(f.Calls, e.view(c))
	}
	sort.Slice(f.Queues, func(i, j int) bool { return f.Queues[i].Name < f.Queues[j].Name })
	sort.Slice(f.Agents, func(i, j int) bool { return f.Agents[i].Name < f.Agents[j].Name })
	sort.Slice(f.Calls, func(i, j int) bool { return f.Calls[i].ID < f.Calls[j].ID })
	return f, nil
}

// pushLoop sends the live floor to supervisors, at most once a second and only after a change.
func (e *Engine) pushLoop() {
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(time.Second):
		}
		e.mu.Lock()
		todo := []int64{}
		for c := range e.dirty {
			todo = append(todo, c)
		}
		clear(e.dirty)
		e.mu.Unlock()
		for _, c := range todo {
			if e.Hub.HasPerm(c, "floor.view") {
				if f, err := e.Floor(e.ctx, c); err == nil {
					e.Hub.ToPerm(c, "floor.view", "floor", f)
				}
			}
		}
	}
}

// Desk is what an agent's screen needs when it opens.
func (e *Engine) Desk(company, user int64) map[string]any {
	out := map[string]any{"agent": nil, "call": nil, "online": e.Online(), "parked": []View{}}
	a := e.agent(user)
	if a == nil {
		return out
	}
	e.mu.Lock()
	out["agent"] = e.agentView(a)
	id, rings := a.call, false
	if id == 0 {
		id, rings = a.ringing, true
	}
	c := e.calls[id]
	ps := []*Call{}
	for _, p := range e.parked[company] {
		ps = append(ps, p)
	}
	e.mu.Unlock()
	if c != nil {
		v := e.viewFor(c, user)
		if rings {
			v.Status = "ringing"
		}
		out["call"] = v
	}
	vs := []View{}
	for _, p := range ps {
		vs = append(vs, e.view(p))
	}
	out["parked"] = vs
	return out
}
