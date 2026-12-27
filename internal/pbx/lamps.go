package pbx

import (
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"net/url"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/provision"
	"github.com/jackc/pgx/v5"
)

// The lamps on desk phones: a colleague, a parking place, a queue or the opening hours. Asterisk tells every phone that watches a number, we tell Asterisk.

type lampExt struct {
	company, user int64
	number        string
	ends          []string
}

type lampQueue struct {
	company, id int64
	number      string
}

type lampTime struct {
	company int64
	code    string
	h       *hours.Hours
}

// lampLoop sends what changed since the last look, and the light for new messages.
func (e *Engine) lampLoop() {
	sent, mail := map[string]string{}, map[string]string{}
	var exts []lampExt
	var queues []lampQueue
	var times []lampTime
	var read time.Time
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(700 * time.Millisecond):
		}
		if !e.Online() {
			clear(sent)
			clear(mail)
			continue
		}
		if time.Since(read) > 5*time.Second {
			exts, queues, times = e.lampWork()
			read = time.Now()
			e.mailLights(mail)
		}
		now := map[string]string{}
		set := func(company int64, number, state string) {
			now["Stasis:"+provision.LampContext(company)+"-"+number] = state
		}
		watched := map[int64]bool{}
		e.mu.Lock()
		lines := map[string]string{}
		for _, l := range e.legs {
			s := "RINGING"
			if l.answered.Load() || l.Endpoint != "" {
				s = "INUSE"
			}
			for _, ep := range []string{l.Endpoint, l.to} {
				if ep != "" && lines[ep] != "INUSE" {
					lines[ep] = s
				}
			}
		}
		for _, x := range exts {
			watched[x.company] = true
			state := "NOT_INUSE"
			a := e.agents[x.user]
			for _, ep := range x.ends {
				if s := lines[ep]; s != "" && state != "INUSE" {
					state = s
				}
			}
			if x.user != 0 && a != nil {
				switch {
				case a.call != 0:
					state = "INUSE"
				case a.ringing != 0:
					state = "RINGING"
				case state == "NOT_INUSE" && (a.State == "break" || a.Ext != nil && a.Ext.DND):
					state = "BUSY"
				case state == "NOT_INUSE" && !a.Registered:
					state = "UNAVAILABLE"
				}
			}
			set(x.company, x.number, state)
		}
		for co, ps := range e.parked {
			for slot := range ps {
				if watched[co] {
					set(co, fmt.Sprint(slot), "INUSE")
				}
			}
		}
		for _, q := range queues {
			state := "NOT_INUSE"
			if x := e.queues[q.id]; x != nil && len(x.waiting) > 0 {
				state = "RINGING"
			}
			set(q.company, q.number, state)
		}
		e.mu.Unlock()
		for _, t := range times { // lit while closed
			set(t.company, "*71"+t.code, map[bool]string{true: "NOT_INUSE", false: "INUSE"}[t.h.Open(time.Now())])
		}
		for k := range sent {
			if now[k] == "" {
				now[k] = "NOT_INUSE"
			}
		}
		for k, s := range now {
			if sent[k] != s && e.ARI.Do(e.ctx, "PUT", "/deviceStates/"+url.PathEscape(k), Q{"deviceState": s}, nil, nil) == nil {
				sent[k] = s
			}
		}
	}
}

// lampWork reads what companies with desk phones may watch.
func (e *Engine) lampWork() (exts []lampExt, queues []lampQueue, times []lampTime) {
	const has = " IN (SELECT company_id FROM desk_phones WHERE enabled UNION SELECT company_id FROM extensions WHERE kind='sip' AND enabled)"
	if rows, err := e.DB.Sys.Query(e.ctx, "SELECT x.company_id,coalesce(x.user_id,0),x.number,array_remove(ARRAY[x.endpoint_id]||ARRAY(SELECT endpoint_id FROM desk_phones d WHERE d.extension_id=x.id AND d.enabled),NULL) FROM extensions x WHERE x.enabled AND x.company_id"+has); err == nil {
		exts, _ = pgx.CollectRows(rows, func(r pgx.CollectableRow) (x lampExt, err error) {
			err = r.Scan(&x.company, &x.user, &x.number, &x.ends)
			return
		})
	}
	for _, x := range exts {
		if x.user != 0 {
			e.agent(x.user) // so that it is known whether they are there
		}
	}
	if rows, err := e.DB.Sys.Query(e.ctx, "SELECT company_id,id,number FROM queues WHERE enabled AND number<>'' AND company_id"+has); err == nil {
		queues, _ = pgx.CollectRows(rows, func(r pgx.CollectableRow) (q lampQueue, err error) {
			err = r.Scan(&q.company, &q.id, &q.number)
			return
		})
	}
	if rows, err := e.DB.Sys.Query(e.ctx, "SELECT company_id,code,timezone,weekly,special_days(schedules) FROM schedules WHERE code<>'' AND company_id"+has); err == nil {
		times, _ = pgx.CollectRows(rows, func(r pgx.CollectableRow) (t lampTime, err error) {
			var tz string
			var weekly map[string][][2]string
			var days []string
			err = r.Scan(&t.company, &t.code, &tz, &weekly, &days)
			t.h = hours.New(tz, weekly, days)
			return
		})
	}
	return
}

// mailLights lights the lamp for messages on every connected phone whose number changed, or which has just come back.
func (e *Engine) mailLights(sent map[string]string) {
	rows, err := e.DB.Sys.Query(e.ctx, `SELECT DISTINCT ON (p.endpoint) p.endpoint,p.id,(SELECT count(*) FILTER (WHERE r.heard_at IS NULL) FROM recordings r WHERE r.kind='voicemail' AND r.extension_id=x.id),(SELECT count(*) FILTER (WHERE r.heard_at IS NOT NULL) FROM recordings r WHERE r.kind='voicemail' AND r.extension_id=x.id)
		FROM ps_contacts p LEFT JOIN desk_phones d ON d.endpoint_id=p.endpoint AND d.enabled LEFT JOIN extensions x ON x.id=d.extension_id OR (x.endpoint_id=p.endpoint AND x.kind='sip')
		WHERE p.expiration_time>extract(epoch FROM now()) AND (d.id IS NOT NULL OR x.id IS NOT NULL) ORDER BY p.endpoint`)
	if err != nil {
		return
	}
	todo, now := map[string][2]int{}, map[string]string{}
	var ep, contact string
	var fresh, old int
	pgx.ForEachRow(rows, []any{&ep, &contact, &fresh, &old}, func() error {
		now[ep] = fmt.Sprint(contact, " ", fresh, " ", old)
		if sent[ep] != now[ep] {
			todo[ep] = [2]int{fresh, old}
		}
		return nil
	})
	for ep := range sent {
		if now[ep] == "" {
			delete(sent, ep)
		}
	}
	for ep, n := range todo {
		text := []string{"Content-Type=application/simple-message-summary", "Event=message-summary",
			"Content=Messages-Waiting: " + map[bool]string{true: "yes", false: "no"}[n[0] > 0], fmt.Sprintf("Content=Voice-Message: %d/%d (0/0)", n[0], n[1])}
		if _, err := e.AMI.AskAll(e.ctx, "PJSIPNotify", url.Values{"Endpoint": {ep}, "Variable": {strings.Join(text, ",")}}); err == nil {
			sent[ep] = now[ep]
		}
	}
}

// ReloadLamps makes Asterisk read which companies have lamps. Several changes in a row count as one.
func (e *Engine) ReloadLamps() {
	if !e.Online() || !e.lampsDue.CompareAndSwap(false, true) {
		return
	}
	time.AfterFunc(time.Second, func() {
		defer safe.Catch()
		e.lampsDue.Store(false)
		e.ReloadModule(e.ctx, "pbx_config.so")
	})
}

// ResyncAll asks every connected phone of a company to read its settings again, a few each second.
func (e *Engine) ResyncAll(company int64) {
	rows, err := e.DB.Sys.Query(e.ctx, "SELECT DISTINCT d.endpoint_id FROM desk_phones d JOIN ps_contacts p ON p.endpoint=d.endpoint_id WHERE d.company_id=$1 AND d.enabled", company)
	if err != nil {
		return
	}
	eps, _ := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, ep := range eps {
		e.Resync(ep, false)
		time.Sleep(200 * time.Millisecond)
	}
}
