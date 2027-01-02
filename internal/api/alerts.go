package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/jackc/pgx/v5"
)

// Alerts: the company says what is not normal, how long it may last, and who hears about it.

// alertSee may see the alerts. alertMods have something that can go wrong.
const (
	alertSee  = "floor.view|meta.edit|telephony.edit"
	alertMods = "calls|dialer|robocall|outreach|telephony|" + chatMod
)

type alertWhat struct {
	Key, Label, Unit, Module string
	Queues                   bool // looks at queues
	Lo, Hi, Usual            float64
	Hint                     string
}

var alertWhats = []alertWhat{
	{"waiting", "More callers wait than", "callers", "calls", true, 0, 10000, 5, ""},
	{"wait", "Somebody waits longer than", "seconds", "calls", true, 1, 86400, 120, ""},
	{"in_time", "Fewer calls answered in time than", "%", "calls", true, 1, 100, 70, "Calls of today, from the tenth call on. Each queue has its own time."},
	{"lost", "More callers hang up than", "%", "calls", true, 0, 100, 15, "Calls of today, from the tenth call on."},
	{"ready", "Fewer agents ready or in a call than", "agents", "calls|dialer", true, 1, 1000, 1, ""},
	{"away", "Nobody in a shift takes calls. More people missing than", "people", "calls|dialer", false, 0, 1000, 0, "People whose shift has begun, and who are not signed in after the minutes that the planning settings allow."},
	{"break", "A break is longer than", "minutes", "calls|dialer", false, 1, 1440, 30, ""},
	{"wrapup", "Work after a call is longer than", "minutes", "calls|dialer", false, 1, 1440, 10, ""},
	{"call", "A call is longer than", "minutes", "calls|dialer", false, 1, 1440, 45, ""},
	{"busy", "More calls than usual", "% of a usual half hour", "calls", true, 101, 5000, 200, "The calls of the last 30 minutes, compared to the forecast."},
	{"chats", "A chat waits for an answer longer than", "minutes", chatMod, false, 1, 10080, 60, ""},
	{"numbers", "Fewer caller numbers may call than", "numbers", callersMod, false, 1, 10000, 1, "A number that rests, or that made all its calls for today, does not count."},
	{"phone", "The phone system has a problem", "", "telephony|calls|dialer", false, 0, 0, 0, "A line that does not work, a carrier that refuses the sign-in, and everything else that is red on the page Phone health."},
}

func alertOf(key string) *alertWhat {
	for i := range alertWhats {
		if alertWhats[i].Key == key {
			return &alertWhats[i]
		}
	}
	return nil
}

func alertResources() {
	keys := []string{}
	for _, w := range alertWhats {
		keys = append(keys, w.Key)
	}
	define(&Resource{Name: "alert_rules", Module: "calls|dialer|meta|telephony|robocall|outreach", Label: "Alert rules", One: "alert rule", Table: "alert_rules", View: "settings.edit", Edit: "settings.edit", Order: "t.id", Empty: "Say when somebody must know at once, for example when more than five callers wait.",
		Extra: "(SELECT count(*) FROM alerts a WHERE a.rule_id=t.id AND a.started_at>now()-interval '30 days') AS month",
		Fields: []Field{f("name", "Name", "text").R().L(), f("what", "Tell when", "enum").E(keys...).R().L(), f("most", "Limit", "num").D(1).L().When("what=waiting|wait|in_time|lost|ready|away|break|wrapup|call|busy|chats|numbers"), f("queues", "Only these queues", "ints").To("queues").When("what=waiting|wait|in_time|lost|ready|busy").H("Leave it empty for all queues. Each queue counts for itself."),
			f("hold_seconds", "It must last (seconds)", "int").D(0).B(0, 3600).H("So that a short peak does not disturb anybody."), f("tell", "Tell these people", "ints").To("users").L().H("Everybody who sees the live floor finds it on the page Alerts too."), f("email", "Also by email", "bool"),
			f("repeat_min", "Tell again every (minutes)", "int").D(0).B(0, 1440).H("Until somebody has seen it. 0 tells once."), f("schedule_id", "Only in these opening hours", "ref").To("schedules"), f("active", "In use", "bool").D(true).L(), f("month", "Times in 30 days", "virtual").RO().L()},
		Before: func(h *hook) error {
			h.together("alert_rules", "what", "most")
			w := alertOf(h.str("what"))
			if w == nil || !h.ID.moduleOn(w.Module) {
				return badField("what", "Choose from the list.")
			}
			var v float64
			fmt.Sscan(fmt.Sprint(h.Vals["most"]), &v)
			if w.Unit != "" && (v < w.Lo || v > w.Hi) {
				return badField("most", fmt.Sprintf("The limit must be from %g to %g %s.", w.Lo, w.Hi, w.Unit))
			}
			return nil
		},
		After: func(h *hook) error { // the old meaning does not count anymore
			_, err := h.Tx.Exec(h.R.Context(), "UPDATE alerts SET ended_at=now() WHERE rule_id=$1 AND ended_at IS NULL", h.Row)
			return err
		}})
}

type alertRule struct {
	ID, Company int64
	Name, What  string
	Most        float64
	Hold        int
	Queues      []int64
	Tell        []int64
	Email       bool
	Repeat      int
	Zone        string
	HoursZone   *string
	Weekly      []byte
	Holidays    []byte
}

// finding is something that is not normal now.
type finding struct {
	subject, text string
	value         float64
	queue, user   int64
	since         time.Time // when known
}

type openAlert struct {
	id   int64
	told time.Time
	seen bool
}

type alertKey struct {
	rule    int64
	subject string
}

func (s *Server) alertTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `SELECT a.id,a.company_id,a.name,a.what,a.most::float8,a.hold_seconds,a.queues,a.tell,a.email,a.repeat_min,c.timezone,h.timezone,h.weekly::text::bytea,special_days(h)::text::bytea FROM alert_rules a JOIN companies c ON c.id=a.company_id AND c.status IN ('active','trial') LEFT JOIN schedules h ON h.id=a.schedule_id WHERE a.active ORDER BY a.company_id,a.id`)
	if err != nil {
		slog.Error("alerts", "err", err)
		return
	}
	rules, err := pgx.CollectRows(rows, pgx.RowToStructByPos[alertRule])
	if err != nil {
		slog.Error("alerts", "err", err)
		return
	}
	open := map[alertKey]openAlert{}
	if rows, err = s.DB.Sys.Query(ctx, "SELECT id,rule_id,subject,told_at,seen_at IS NOT NULL FROM alerts WHERE ended_at IS NULL"); err != nil {
		slog.Error("alerts", "err", err)
		return
	}
	var k alertKey
	var o openAlert
	if _, err = pgx.ForEachRow(rows, []any{&o.id, &k.rule, &k.subject, &o.told, &o.seen}, func() error { open[k] = o; return nil }); err != nil {
		slog.Error("alerts", "err", err)
		return
	}
	now := time.Now()
	seen := map[alertKey]bool{}
	skip := map[int64]bool{} // rules that could not be looked at: their alerts stay
	for len(rules) > 0 {
		n := 1
		for n < len(rules) && rules[n].Company == rules[0].Company {
			n++
		}
		w := &alertLook{s: s, ctx: ctx, company: rules[0].Company, now: now, zone: hours.Zone(rules[0].Zone)}
		for _, r := range rules[:n] {
			if len(r.Weekly) > 0 {
				var weekly map[string][][2]string
				var off []string
				json.Unmarshal(r.Weekly, &weekly)
				json.Unmarshal(r.Holidays, &off)
				zone := r.Zone
				if r.HoursZone != nil {
					zone = *r.HoursZone
				}
				if !hours.New(zone, weekly, off).Open(now) {
					continue
				}
			}
			l, err := w.find(&r)
			if err != nil {
				slog.Error("alerts", "rule", r.ID, "err", err)
				skip[r.ID] = true
				continue
			}
			for _, f := range l {
				k := alertKey{r.ID, f.subject}
				seen[k] = true
				if s.alertSince == nil {
					s.alertSince = map[alertKey]time.Time{}
				}
				if s.alertSince[k].IsZero() {
					s.alertSince[k] = now
				}
				o, there := open[k]
				if !there {
					if now.Sub(s.alertSince[k]) >= time.Duration(r.Hold)*time.Second {
						s.alertStart(ctx, &r, f)
					}
					continue
				}
				s.DB.Sys.Exec(ctx, "UPDATE alerts SET value=$2,text=$3 WHERE id=$1 AND (value,text) IS DISTINCT FROM ($2::numeric,$3)", o.id, f.value, f.text)
				if r.Repeat > 0 && !o.seen && now.Sub(o.told) >= time.Duration(r.Repeat)*time.Minute {
					s.DB.Sys.Exec(ctx, "UPDATE alerts SET told_at=now() WHERE id=$1", o.id)
					s.alertTell(ctx, &r, f)
				}
			}
		}
		rules = rules[n:]
	}
	for k := range s.alertSince {
		if !seen[k] && !skip[k.rule] {
			delete(s.alertSince, k)
		}
	}
	for k, o := range open {
		if seen[k] || skip[k.rule] {
			continue
		}
		var company int64
		var name, what, text string
		var from time.Time
		if s.DB.Sys.QueryRow(ctx, "UPDATE alerts a SET ended_at=now() WHERE a.id=$1 AND a.ended_at IS NULL RETURNING a.company_id,coalesce((SELECT name FROM alert_rules r WHERE r.id=a.rule_id),''),a.what,a.text,a.started_at", o.id).Scan(&company, &name, &what, &text, &from) == nil {
			s.Hub.ToPerm(company, alertSee, "alert", M{"id": o.id, "ended": true})
			s.Emit(company, "alert.ended", M{"id": o.id, "rule": name, "what": what, "text": text, "started_at": from, "seconds": int(now.Sub(from).Seconds())})
		}
	}
}

func (s *Server) alertStart(ctx context.Context, r *alertRule, f finding) {
	var id int64
	if err := s.DB.Sys.QueryRow(ctx, "INSERT INTO alerts(company_id,rule_id,subject,what,text,value,queue_id,user_id) VALUES($1,$2,$3,$4,$5,$6,nullif($7::bigint,0),nullif($8::bigint,0)) ON CONFLICT DO NOTHING RETURNING id", r.Company, r.ID, f.subject, r.What, f.text, f.value, f.queue, f.user).Scan(&id); err != nil {
		if !db.NotFound(err) {
			slog.Error("alerts", "rule", r.ID, "err", err)
		}
		return
	}
	s.Hub.ToPerm(r.Company, alertSee, "alert", M{"id": id, "text": f.text})
	s.alertTell(ctx, r, f)
	s.Emit(r.Company, "alert.started", M{"id": id, "rule": r.Name, "what": r.What, "text": f.text, "value": f.value, "queue_id": null(f.queue), "user_id": null(f.user)})
}

func (s *Server) alertTell(ctx context.Context, r *alertRule, f finding) {
	for _, u := range r.Tell {
		s.Hub.ToUser(u, "notice", M{"text": f.text, "kind": "error", "path": "/alerts"})
	}
	if !r.Email || len(r.Tell) == 0 {
		return
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT id,email FROM users WHERE id=ANY($1) AND company_id=$2 AND status='active'", r.Tell, r.Company)
	if err != nil {
		return
	}
	type to struct {
		ID    int64
		Email string
	}
	l, _ := pgx.CollectRows(rows, pgx.RowToStructByPos[to])
	for _, x := range l {
		if err := s.mail(ctx, outMail{Company: r.Company, Kind: "alert", To: x.Email, User: x.ID, Subject: cutRunes(r.Name+": "+f.text, 150), Text: f.text + ".", Button: "Open the alerts", Link: s.Cfg.PublicURL + "/alerts"}); err != nil && !strings.Contains(err.Error(), "mail server") {
			slog.Warn("email about an alert", "err", err)
		}
	}
}

// alertLook reads the state of a company at most once for all its rules.
type alertLook struct {
	s       *Server
	ctx     context.Context
	company int64
	now     time.Time
	zone    *time.Location
	floor   *pbx.Floor
	chats   []finding
	read    bool
}

func (w *alertLook) live() (*pbx.Floor, error) {
	if w.floor == nil {
		if w.s.PBX == nil {
			return &pbx.Floor{}, nil
		}
		f, err := w.s.PBX.Floor(w.ctx, w.company)
		if err != nil {
			return nil, err
		}
		w.floor = f
	}
	return w.floor, nil
}

func (w *alertLook) find(r *alertRule) (out []finding, err error) {
	switch r.What {
	case "waiting", "wait", "in_time", "lost", "ready":
		f, err := w.live()
		if err != nil {
			return nil, err
		}
		for _, q := range f.Queues {
			if len(r.Queues) > 0 && !slices.Contains(r.Queues, q.ID) {
				continue
			}
			if x, ok := queueFinding(r, &q, w.now); ok {
				out = append(out, x)
			}
		}
	case "break", "wrapup":
		f, err := w.live()
		if err != nil {
			return nil, err
		}
		for _, a := range f.Agents {
			if m := w.now.Sub(a.Since).Minutes(); a.State == r.What && m > r.Most {
				what := " works after a call since "
				if r.What == "break" {
					what = " is on a break since "
				}
				if a.Reason != "" && r.What == "break" {
					what = " is away (" + a.Reason + ") since "
				}
				out = append(out, finding{subject: "user:" + itoa(a.User), text: a.Name + what + a.Since.In(w.zone).Format("15:04"), value: float64(int(m)), user: a.User})
			}
		}
	case "call":
		rows, err := w.s.DB.Sys.Query(w.ctx, "SELECT c.id,c.connected_at,coalesce(u.id,0),coalesce(u.name,'Somebody') FROM calls c LEFT JOIN users u ON u.id=c.agent_id WHERE c.company_id=$1 AND c.ended_at IS NULL AND c.connected_at<$2 AND c.started_at>now()-interval '2 days'", w.company, w.now.Add(-time.Duration(r.Most*float64(time.Minute))))
		if err != nil {
			return nil, err
		}
		var c, u int64
		var at time.Time
		var name string
		_, err = pgx.ForEachRow(rows, []any{&c, &at, &u, &name}, func() error {
			out = append(out, finding{subject: "call:" + itoa(c), text: name + " is in the same call since " + at.In(w.zone).Format("15:04"), value: float64(int(w.now.Sub(at).Minutes())), user: u})
			return nil
		})
		return out, err
	case "away":
		rows, err := w.s.DB.Sys.Query(w.ctx, `SELECT u.name FROM shifts x JOIN users u ON u.id=x.user_id AND u.status='active' LEFT JOIN plan_setup p ON p.company_id=x.company_id WHERE x.company_id=$1 AND NOT x.draft AND x.ends_at>now()+interval '5 minutes' AND x.starts_at<now()-coalesce(p.late_min,5)*interval '1 minute'
			AND NOT EXISTS (SELECT 1 FROM agent_state_log g WHERE g.user_id=x.user_id AND g.ended_at IS NULL AND g.state<>'offline') AND NOT EXISTS (SELECT 1 FROM leaves l WHERE l.user_id=x.user_id AND l.state='approved' AND l.starts_at<=now() AND l.ends_at>now()) ORDER BY u.name`, w.company)
		if err != nil {
			return nil, err
		}
		l, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil || float64(len(l)) <= r.Most {
			return nil, err
		}
		who := strings.Join(l[:min(4, len(l))], ", ")
		if len(l) > 4 {
			who += " and " + itoa(int64(len(l)-4)) + " more"
		}
		return []finding{{subject: "away", text: "Not signed in although the shift has begun: " + who, value: float64(len(l))}}, nil
	case "busy":
		return w.busy(r)
	case "numbers":
		if w.s.PBX == nil {
			return nil, nil
		}
		can, all := w.s.PBX.CallersLeft(w.company)
		if all == 0 || float64(can) >= r.Most {
			return nil, nil
		}
		return []finding{{subject: "numbers", text: fmt.Sprintf("Only %d of %s may call now", can, many(all, "caller number", "caller numbers")), value: float64(can)}}, nil
	case "chats":
		rows, err := w.s.DB.Sys.Query(w.ctx, "SELECT count(*),min(last_inbound_at) FROM conversations WHERE company_id=$1 AND status='open' AND unread>0 AND kind<>'comment' AND NOT blocked AND (snoozed_until IS NULL OR snoozed_until<now()) AND last_inbound_at<$2", w.company, w.now.Add(-time.Duration(r.Most*float64(time.Minute))))
		if err != nil {
			return nil, err
		}
		var n int
		var at *time.Time
		if _, err = pgx.ForEachRow(rows, []any{&n, &at}, func() error { return nil }); err != nil || n == 0 || at == nil {
			return nil, err
		}
		return []finding{{subject: "chats", text: many(n, "chat waits", "chats wait") + " for an answer, the oldest since " + at.In(w.zone).Format("Mon 15:04"), value: float64(int(w.now.Sub(*at).Minutes()))}}, nil
	case "phone":
		rows, err := w.s.DB.Sys.Query(w.ctx, "SELECT key,title FROM health_events WHERE company_id=$1 AND ended_at IS NULL AND level='bad'", w.company)
		if err != nil {
			return nil, err
		}
		var key, title string
		_, err = pgx.ForEachRow(rows, []any{&key, &title}, func() error {
			out = append(out, finding{subject: "phone:" + cutRunes(key, 150), text: title, value: 1})
			return nil
		})
		return out, err
	}
	return
}

// queueFinding looks at one queue.
func queueFinding(r *alertRule, q *pbx.QueueView, now time.Time) (f finding, bad bool) {
	f = finding{subject: "queue:" + itoa(q.ID), queue: q.ID}
	pct := func(a, b int) float64 { return float64(100 * a / max(1, b)) }
	switch r.What {
	case "waiting":
		f.value = float64(len(q.Waiting))
		f.text = q.Name + ": " + many(len(q.Waiting), "caller waits", "callers wait")
		return f, f.value > r.Most
	case "wait":
		for _, x := range q.Waiting {
			f.value = max(f.value, float64(int(now.Sub(x.Since).Seconds())))
		}
		f.text = fmt.Sprintf("%s: somebody waits for more than %s", q.Name, secsText(int(r.Most)))
		return f, f.value > r.Most
	case "in_time":
		f.value = pct(q.InSLA, q.Offered)
		f.text = fmt.Sprintf("%s: only %g%% of the calls of today were answered in time", q.Name, f.value)
		return f, q.Offered >= 10 && f.value < r.Most
	case "lost":
		f.value = pct(q.Abandoned, q.Offered)
		f.text = fmt.Sprintf("%s: %g%% of the callers of today hung up before somebody answered", q.Name, f.value)
		return f, q.Offered >= 10 && f.value > r.Most
	case "ready":
		f.value = float64(q.Ready + q.Busy)
		f.text = q.Name + ": nobody takes calls"
		if f.value > 0 {
			f.text = q.Name + ": only " + many(int(f.value), "agent takes calls", "agents take calls")
		}
		return f, f.value < r.Most
	}
	return
}

func secsText(n int) string {
	if n >= 120 && n%60 == 0 {
		return many(n/60, "minute", "minutes")
	}
	return many(n, "second", "seconds")
}

// busy compares the last half hour with the forecast of each queue.
func (w *alertLook) busy(r *alertRule) (out []finding, err error) {
	rows, err := w.s.DB.Sys.Query(w.ctx, "SELECT q.id,q.name,count(c.id) FROM queues q JOIN calls c ON c.queue_id=q.id AND c.direction='inbound' AND c.started_at>now()-interval '30 minutes' WHERE q.company_id=$1 AND q.enabled AND (cardinality($2::bigint[])=0 OR q.id=ANY($2)) GROUP BY 1,2 HAVING count(c.id)>=5", w.company, append([]int64{}, r.Queues...))
	if err != nil {
		return nil, err
	}
	type row struct {
		ID   int64
		Name string
		N    int
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil || len(l) == 0 {
		return nil, err
	}
	err = w.s.DB.Tenant(w.ctx, w.company, func(tx pgx.Tx) error {
		p, err := w.s.planSetup(w.ctx, tx, w.company)
		if err != nil {
			return err
		}
		at := w.now.In(w.zone)
		day := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, w.zone)
		slot := int(at.Sub(day) / (30 * time.Minute))
		for _, x := range l {
			n, err := w.s.need(w.ctx, tx, p, w.zone, day, 1, x.ID)
			if err != nil {
				return err
			}
			if n.Weeks < 2 || slot >= len(n.Calls) {
				continue
			}
			usual := max(1, n.Calls[slot]) // the half hour that runs, and the one before
			if slot > 0 {
				usual = max(usual, n.Calls[slot-1])
			}
			if v := float64(int(100 * float64(x.N) / usual)); v > r.Most {
				out = append(out, finding{subject: "queue:" + itoa(x.ID), queue: x.ID, value: v, text: fmt.Sprintf("%s: %d calls in the last 30 minutes, usual are %.0f", x.Name, x.N, usual)})
			}
		}
		return nil
	})
	return
}

func (s *Server) alertRoutes() {
	h := s.handle
	// The small numbers in the menu: what waits for this person.
	h("GET /api/badges", "", func(r *http.Request, id *Ident) (any, error) {
		a, l, m, c := 0, 0, 0, 0
		err := s.tenant(r, id, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), `SELECT (SELECT count(*) FROM alerts a WHERE ended_at IS NULL AND seen_at IS NULL AND ($1 AND a.what<>'chats' OR $2 AND a.what='chats')),
				CASE WHEN $3 THEN (SELECT count(*) FROM leaves WHERE state='asked')+(SELECT count(*) FROM shift_swaps x JOIN shifts t ON t.id=x.shift_id WHERE x.state='taken' AND t.starts_at>now()) ELSE 0 END,
				(SELECT count(*) FROM shift_swaps x JOIN shifts t ON t.id=x.shift_id WHERE x.state='open' AND x.to_user=$4 AND t.starts_at>now()),
				CASE WHEN $5 THEN (SELECT count(*) FROM clock_asks a WHERE a.state='asked' AND a.user_id<>$4 AND EXISTS (SELECT 1 FROM clock_setup WHERE active)) ELSE 0 END`, id.Can("floor.view"), id.Can("meta.edit"), id.Can("plan.edit"), id.User, id.Can("time.edit")).Scan(&a, &l, &m, &c)
		})
		out := M{"alerts": a, "leave": l, "my-plan": m, "time-fixes": c}
		if err == nil && id.Can("bills.edit") && id.moduleOn("crm") {
			var n int
			if s.DB.Sys.QueryRow(r.Context(), "SELECT count(*) FROM bills b JOIN companies c ON c.id=b.company_id WHERE b.company_id=$1 AND b.kind='invoice' AND b.status='open' AND b.due<(now() AT TIME ZONE c.timezone)::date", id.Company).Scan(&n) == nil {
				out["bills"] = n
			}
		}
		if err == nil && id.Can("practice.use") && id.moduleOn(drillMod) {
			var n int
			if s.tenant(r, id, func(tx pgx.Tx) error {
				return tx.QueryRow(r.Context(), "SELECT count(*) FROM practice_steps WHERE user_id=$1 AND passed<times", id.User).Scan(&n)
			}) == nil {
				out["practice"] = n
			}
		}
		if err == nil && id.Can("talk.use") {
			out["talk"] = s.talkUnread(r.Context(), id)
		}
		if err == nil && !id.outside() {
			s.helpBadges(r.Context(), id, out)
		}
		if err == nil && id.Can(sellPerm) && id.moduleOn(sellerMod) {
			err = s.DB.Sys.QueryRow(r.Context(), "SELECT (SELECT count(*) FROM prov_requests WHERE reseller_id=$1 AND status='open'),(SELECT count(*) FROM payments p JOIN invoices i ON i.id=p.invoice_id WHERE i.reseller_id=$1 AND p.status='check')", id.Company).Scan(&a, &l)
			out["partner-help"], out["partner-invoices"] = a, l
		}
		if err == nil && id.Can("invoices.view") {
			out["account"], err = s.accountNote(r.Context(), id.Company)
		}
		return out, err
	})
	h("GET /api/platform/todo", "super", func(r *http.Request, _ *Ident) (any, error) {
		return db1(r.Context(), s, `SELECT (SELECT count(*) FROM signups WHERE status='waiting') AS "p-signups",(SELECT count(*) FROM payments WHERE company_id IS NULL AND status='check') AS "p-paid",
			(SELECT count(*) FROM prov_requests WHERE status='open' AND reseller_id IS NULL) AS "p-help"`)
	})
	h("GET /api/alerts", alertSee, func(r *http.Request, id *Ident) (any, error) {
		out := M{}
		err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
			const cols = "SELECT a.id,a.what,a.text,a.value::float8 AS value,a.queue_id,a.user_id,a.started_at,a.ended_at,a.seen_at,(SELECT name FROM users u WHERE u.id=a.seen_by) AS seen,coalesce((SELECT name FROM alert_rules r WHERE r.id=a.rule_id),'') AS rule FROM alerts a WHERE "
			// Chats and calls have their own readers.
			see := "($1 OR a.what='chats') AND ($2 OR a.what<>'chats') AND "
			if out["open"], err = db.List(r.Context(), tx, cols+see+"a.ended_at IS NULL ORDER BY a.seen_at IS NOT NULL,a.started_at DESC LIMIT 200", id.Can("floor.view"), id.Can("meta.edit")); err != nil {
				return
			}
			if out["past"], err = db.List(r.Context(), tx, cols+see+"a.ended_at IS NOT NULL ORDER BY a.started_at DESC LIMIT 100", id.Can("floor.view"), id.Can("meta.edit")); err != nil {
				return
			}
			var n int
			err = tx.QueryRow(r.Context(), "SELECT count(*) FROM alert_rules WHERE active").Scan(&n)
			out["rules"] = n
			return
		})
		return out, err
	})
	h("GET /api/alert-kinds", "settings.edit", func(r *http.Request, id *Ident) (any, error) {
		l := []M{}
		for _, a := range alertWhats {
			if id.moduleOn(a.Module) {
				l = append(l, M{"key": a.Key, "label": a.Label, "unit": a.Unit, "queues": a.Queues, "usual": a.Usual, "hint": a.Hint})
			}
		}
		return M{"rows": l}, nil
	})
	h("POST /api/alerts/{id}/seen", alertSee, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			t, err := tx.Exec(r.Context(), "UPDATE alerts SET seen_by=$2,seen_at=now() WHERE id=$1 AND seen_at IS NULL", n, id.User)
			if err == nil && t.RowsAffected() == 0 {
				return conflict("Somebody has seen it already.")
			}
			return err
		})
		if err == nil {
			s.Hub.ToPerm(id.Company, alertSee, "alert", M{"id": n, "seen": id.Name})
		}
		return M{"ok": true}, err
	})
}
