package pbx

import (
	"errors"
	"github.com/haroon218/call-b/internal/safe"
	"slices"
	"sort"
	"time"
)

// What supervisors do to a caller who is still waiting, and what agents do to their own place in a queue.

var ErrNotWaiting = errors.New("this caller is no longer waiting")

// ahead reports whether a is served before b in the same queue.
func ahead(a, b *entry) bool {
	if a.priority != b.priority {
		return a.priority > b.priority
	}
	return a.since.Before(b.since)
}

// rank sorts the callers of a queue into the order in which they are served.
func rank(w []*entry) []*entry {
	out := slices.Clone(w)
	sort.SliceStable(out, func(i, j int) bool { return ahead(out[i], out[j]) })
	return out
}

func (e *Engine) entryOf(company, call int64) (*Queue, *entry) { // caller holds e.mu
	for _, q := range e.queues {
		if q.Company != company {
			continue
		}
		for _, n := range q.waiting {
			if n.c.ID == call {
				return q, n
			}
		}
	}
	return nil, nil
}

// QueueCall changes the place of a waiting caller. op: priority (exact value), first, last, up, down, give (to one agent), release.
func (e *Engine) QueueCall(company, call, by int64, op string, priority int, user int64) error {
	var a *Agent
	if op == "give" {
		if a = e.agent(user); a == nil || a.Company != company {
			return errors.New("this person cannot take calls")
		}
	}
	e.mu.Lock()
	q, n := e.entryOf(company, call)
	if n == nil {
		e.mu.Unlock()
		return ErrNotWaiting
	}
	row := rank(q.waiting)
	at := slices.Index(row, n)
	was, log := n.priority, map[string]any{"by": by, "queue": q.Name}
	switch op {
	case "priority":
		n.priority = max(-1000, min(1000, priority))
	case "first":
		if at > 0 {
			n.priority = row[0].priority + 1
		}
	case "last":
		if at < len(row)-1 {
			n.priority = row[len(row)-1].priority - 1
		}
	case "up", "down": // step over exactly one neighbour, everyone else keeps their order
		to := at - 1
		if op == "down" {
			to = at + 1
		}
		if to >= 0 && to < len(row) {
			row[at], row[to] = row[to], row[at]
			renumber(row)
		}
	case "give":
		switch {
		case a.Ext == nil || !a.Registered:
			e.mu.Unlock()
			return errors.New("the phone of this person is not connected")
		case a.State == "offline":
			e.mu.Unlock()
			return errors.New("this person is offline")
		}
		n.only, n.until = user, time.Time{}
		log["user_id"] = user
	case "release":
		n.only = 0
	default:
		e.mu.Unlock()
		return errors.New("unknown action")
	}
	if n.priority != was {
		log["from"], log["to"] = was, n.priority
	}
	n.c.priority = n.priority // stays with the caller in the next queue
	e.dirty[company] = true
	e.mu.Unlock()
	n.c.log(e, "queue_"+op, log)
	if op == "give" || op == "release" {
		n.nudge()
	} else if n.priority != was || op == "up" || op == "down" {
		go func() { defer safe.Catch(); e.reorder(q) }()
	}
	e.Kick()
	return nil
}

// renumber gives the smallest set of priorities that yields this order. Callers who wait longer win a tie.
func renumber(row []*entry) {
	for i := len(row) - 2; i >= 0; i-- {
		a, b := row[i], row[i+1]
		if ahead(a, b) {
			continue
		}
		a.priority = b.priority
		if !ahead(a, b) {
			a.priority++
		}
	}
}

// SignQueue signs a person in to or out of one queue, or all of theirs when queue is 0. A person may join an open queue by themselves.
func (e *Engine) SignQueue(company, user, queue int64, in bool) error {
	if in && queue != 0 {
		e.DB.Sys.Exec(e.ctx, "INSERT INTO queue_members(company_id,queue_id,user_id) SELECT company_id,id,$2 FROM queues WHERE id=$1 AND company_id=$3 AND open_join AND enabled ON CONFLICT DO NOTHING", queue, user, company)
	}
	t, err := e.DB.Sys.Exec(e.ctx, "UPDATE queue_members SET signed_in=$4,changed_at=CASE WHEN signed_in=$4 THEN changed_at ELSE now() END WHERE user_id=$1 AND company_id=$2 AND ($3::bigint=0 OR queue_id=$3)", user, company, queue, in)
	if err != nil {
		return err
	}
	if t.RowsAffected() == 0 {
		return errors.New("this person does not belong to the queue")
	}
	e.reloadQueues(company)
	if a := e.agent(user); a != nil {
		e.mu.Lock()
		if in && a.free() {
			a.IdleFrom = time.Now()
		}
		e.settle(a)
		e.mu.Unlock()
	}
	e.Kick()
	return nil
}
