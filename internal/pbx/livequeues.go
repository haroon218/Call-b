package pbx

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What Asterisk itself says about its queues, over the manager interface, next to what the server knows.

type LiveMember struct {
	User      int64     `json:"user_id"`
	Name      string    `json:"name"`
	State     string    `json:"state"`
	Paused    bool      `json:"paused"`
	Reason    string    `json:"reason"`
	Level     int       `json:"level"`
	Taken     int       `json:"calls_taken"`
	LastCall  time.Time `json:"last_call"`
	InCall    bool      `json:"in_call"`
	Different string    `json:"different"` // what the server thinks, when that is something else
}

type LiveEntry struct {
	Position int    `json:"position"`
	Call     int64  `json:"call_id"`
	Channel  string `json:"channel"`
	Caller   string `json:"caller"`
	Wait     int    `json:"wait"`
	Priority int    `json:"priority"`
	Lost     bool   `json:"lost"` // no call of ours belongs to it
}

type LiveQueue struct {
	ID          int64        `json:"id"`
	Name        string       `json:"name"`
	Title       string       `json:"title"`
	Company     int64        `json:"company_id"`
	CompanyName string       `json:"company"`
	Strategy    string       `json:"strategy"`
	Max         int          `json:"max"`
	Calls       int          `json:"calls"`
	Hold        int          `json:"holdtime"`
	Talk        int          `json:"talktime"`
	Completed   int          `json:"completed"`
	Abandoned   int          `json:"abandoned"`
	Goal        int          `json:"goal_seconds"`
	InGoal      float64      `json:"in_goal"`
	Weight      int          `json:"weight"`
	Loaded      bool         `json:"loaded"` // Asterisk loads a queue with its first caller
	Members     []LiveMember `json:"members"`
	Entries     []LiveEntry  `json:"entries"`
}

var deviceStates = []string{"UNKNOWN", "NOT_INUSE", "INUSE", "BUSY", "INVALID", "UNAVAILABLE", "RINGING", "RINGINUSE", "ONHOLD"}
var nameOnly = regexp.MustCompile(` #[0-9]+$`) // the log needs the number, people do not
var memberOf = regexp.MustCompile(`^Local/a([0-9]+)@sy-agent`)

// LiveQueues asks Asterisk. company 0 means all.
func (e *Engine) LiveQueues(ctx context.Context, company int64) ([]*LiveQueue, error) {
	out := []*LiveQueue{}
	by := map[string]*LiveQueue{}
	rows, err := e.DB.Sys.Query(ctx, "SELECT q.id,native_queue(q.id,q.strategy),q.name,c.id,c.name,a.strategy,q.max_waiting,q.sla_seconds,q.priority FROM queues q JOIN companies c ON c.id=q.company_id JOIN ast_queues a ON a.name=native_queue(q.id,q.strategy) WHERE $1=0 OR c.id=$1 ORDER BY c.name,q.name", company)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		x := &LiveQueue{Members: []LiveMember{}, Entries: []LiveEntry{}}
		if err := rows.Scan(&x.ID, &x.Name, &x.Title, &x.Company, &x.CompanyName, &x.Strategy, &x.Max, &x.Goal, &x.Weight); err != nil {
			return nil, err
		}
		by[x.Name] = x
		out = append(out, x)
	}
	rows.Close()
	ev, err := e.AMI.Ask(ctx, "QueueStatus", nil)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	mine := map[string]int64{} // stand-ins by the name of their channel
	for _, q := range e.queues {
		for _, n := range q.waiting {
			if n.in != nil {
				mine[n.in.name] = n.c.ID
			}
		}
	}
	for _, x := range ev {
		num := func(k string) int { n, _ := strconv.Atoi(x[k]); return n }
		q := by[x["Queue"]]
		if q == nil {
			continue
		}
		switch x["Event"] {
		case "QueueParams":
			q.Loaded = true
			q.Calls, q.Hold, q.Talk, q.Completed, q.Abandoned = num("Calls"), num("Holdtime"), num("TalkTime"), num("Completed"), num("Abandoned")
			q.InGoal, _ = strconv.ParseFloat(x["ServicelevelPerf"], 64)
		case "QueueMember":
			m := LiveMember{Name: nameOnly.ReplaceAllString(x["Name"], ""), Paused: x["Paused"] == "1", Reason: x["PausedReason"], Level: num("Penalty")/10 + 1, Taken: num("CallsTaken"), InCall: x["InCall"] == "1"}
			if q.Strategy == "wrandom" {
				m.Level = num("Penalty") + 1
			}
			if s := num("Status"); s >= 0 && s < len(deviceStates) {
				m.State = deviceStates[s]
			}
			if t := num("LastCall"); t > 0 {
				m.LastCall = time.Unix(int64(t), 0)
			}
			if g := memberOf.FindStringSubmatch(x["Location"]); g != nil {
				m.User = atoi(g[1])
			}
			if a := e.agents[m.User]; a != nil {
				if w := a.mirror(); now.Sub(a.Since) > 3*time.Second && !e.unsent[m.User] && (w.state != m.State || w.paused != m.Paused) {
					m.Different = w.state
					if w.paused {
						m.Different += ", paused"
					}
				}
			}
			q.Members = append(q.Members, m)
		case "QueueEntry":
			n := LiveEntry{Position: num("Position"), Channel: x["Channel"], Caller: x["CallerIDNum"], Wait: num("Wait"), Priority: num("Priority"), Call: mine[x["Channel"]]}
			n.Lost = n.Call == 0 && n.Wait > 65
			q.Entries = append(q.Entries, n)
		}
	}
	for _, q := range out {
		slices.SortFunc(q.Members, func(a, b LiveMember) int { return strings.Compare(a.Name, b.Name) })
	}
	return out, nil
}

// QueueAction is what a person may ask of Asterisk's queue: read (settings and agents again), reset (its counters), remove (an entry without a call), states (tell all agents again).
func (e *Engine) QueueAction(ctx context.Context, op, queue, channel string) error {
	if queue != "" && !regexp.MustCompile(`^q[0-9]+l?$`).MatchString(queue) {
		return errors.New("unknown queue")
	}
	ask := func(action string, args map[string]string) error { _, err := e.AMI.Ask(ctx, action, args); return err }
	switch op {
	case "read":
		if err := ask("QueueSummary", map[string]string{"Queue": queue}); err != nil {
			return err
		}
		return ask("QueueReload", map[string]string{"Rules": "yes"})
	case "reset":
		return ask("QueueReset", map[string]string{"Queue": queue})
	case "remove":
		if queue == "" || !strings.HasPrefix(channel, "Local/q") {
			return errors.New("choose a caller")
		}
		e.mu.Lock()
		used := false
		for _, q := range e.queues {
			used = used || slices.ContainsFunc(q.waiting, func(n *entry) bool { return n.in != nil && n.in.name == channel })
		}
		e.mu.Unlock()
		if used {
			return errors.New("this caller is really waiting. Use the page Queue control of the company")
		}
		return ask("QueueWithdrawCaller", map[string]string{"Queue": queue, "Caller": channel, "WithdrawInfo": "removed by hand"})
	case "states":
		select {
		case e.mirrorAll <- struct{}{}:
		default:
		}
		return nil
	}
	return errors.New("unknown action")
}

// queueDayLoop starts the counters of a queue again at midnight of the company. "Fewest calls" means today.
func (e *Engine) queueDayLoop() {
	day := map[string]string{}
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
		if !e.Online() {
			continue
		}
		e.mu.Lock()
		list := map[string]int64{}
		for _, q := range e.queues {
			list[nativeName(q)] = q.Company
		}
		e.mu.Unlock()
		for n, co := range list {
			c, err := e.company(co)
			if err != nil {
				continue
			}
			today := time.Now().In(c.Zone()).Format(time.DateOnly)
			if was := day[n]; was != "" && was != today {
				e.AMI.Ask(e.ctx, "QueueReset", map[string]string{"Queue": n})
			}
			day[n] = today
		}
	}
}

func (r *report) native(ctx context.Context) {
	const area, page = "Queues", "/platform/live-queues"
	qs, err := r.e.LiveQueues(ctx, 0)
	if err != nil {
		if r.e.Online() {
			r.add(area, "native", "bad", "Asterisk's queues do not answer", "Callers cannot wait for an agent. "+short(err.Error()), "Check that app_queue.so is loaded (modules.conf), that extconfig.conf names the queue tables, and that the manager login may use “agent”. See deploy/asterisk.", page)
		}
		return
	}
	lost, wrong := 0, []string{}
	for _, q := range qs {
		for _, n := range q.Entries {
			if n.Lost {
				lost++
			}
		}
		for _, m := range q.Members {
			if m.Different != "" || m.State == "INVALID" {
				wrong = append(wrong, fmt.Sprintf("%s in %s", m.Name, q.Title))
			}
		}
	}
	switch {
	case lost > 0:
		r.add(area, "native", "warn", plural(lost, "place in a queue belongs", "places in queues belong")+" to nobody", "The caller is gone, but Asterisk still keeps the place.", "Remove them on the page Live queues.", page)
	case len(wrong) > 0:
		r.add(area, "native", "warn", "Asterisk sees agents in another state than the server", cut(strings.Join(wrong, ", "))+".", "Press “Tell all states again” on the page Live queues.", page)
	default:
		r.add(area, "native", "ok", "Asterisk's queues answer", fmt.Sprintf("%d queues", len(qs)), "", page)
	}
}
