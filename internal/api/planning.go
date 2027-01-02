package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/staff"
	"github.com/jackc/pgx/v5"
)

// Staff planning: who is needed when, who works when, who is away, and what people arrange among themselves.

type planSetup struct {
	Goal      int   `json:"goal"`       // percent of the calls answered in the time of the queue
	BusyMax   int   `json:"busy_max"`   // percent of the time that agents are busy
	Shrink    int   `json:"shrink"`     // percent of the planned people who are not there in the end
	Weeks     int   `json:"weeks"`      // weeks of the past that the forecast looks at
	Grow      int   `json:"grow"`       // percent more calls than in the past
	WorkDays  []int `json:"work_days"`  // for counting leave
	MaxAway   int   `json:"max_away"`   // people on leave on the same day; 0 is no limit
	SwapCheck bool  `json:"swap_check"` // somebody approves swaps
	LateMin   int   `json:"late_min"`
	WeekHours int   `json:"week_hours"`
	RestHours int   `json:"rest_hours"`
	RemindMin int   `json:"remind_min"` // tell people before their shift; 0 is never
}

func (s *Server) planSetup(ctx context.Context, q db.Querier, company int64) (p planSetup, err error) {
	p = planSetup{Goal: 80, BusyMax: 85, Shrink: 15, Weeks: 6, WorkDays: []int{1, 2, 3, 4, 5}, SwapCheck: true, LateMin: 5, WeekHours: 45, RestHours: 10}
	err = q.QueryRow(ctx, "SELECT goal,busy_max,shrink,weeks,grow,work_days,max_away,swap_check,late_min,week_hours,rest_hours,remind_min FROM plan_setup WHERE company_id=$1", company).
		Scan(&p.Goal, &p.BusyMax, &p.Shrink, &p.Weeks, &p.Grow, &p.WorkDays, &p.MaxAway, &p.SwapCheck, &p.LateMin, &p.WeekHours, &p.RestHours, &p.RemindMin)
	if db.NotFound(err) {
		err = nil
	}
	return
}

func (s *Server) planSetupSet(r *http.Request, id *Ident) (any, error) {
	p, err := s.planSetup(r.Context(), s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	if err = body(r, &p); err != nil {
		return nil, err
	}
	for _, x := range []struct {
		f, l       string
		v, lo, top int
	}{{"goal", "The goal", p.Goal, 1, 99}, {"busy_max", "The most busy time", p.BusyMax, 30, 100}, {"shrink", "The share of people who are not there", p.Shrink, 0, 70}, {"weeks", "The number of weeks", p.Weeks, 1, 26}, {"grow", "The growth", p.Grow, -90, 500}, {"max_away", "The number of people away", p.MaxAway, 0, 10000},
		{"late_min", "The minutes", p.LateMin, 0, 240}, {"week_hours", "The hours in a week", p.WeekHours, 1, 100}, {"rest_hours", "The rest between shifts", p.RestHours, 0, 24}, {"remind_min", "The minutes", p.RemindMin, 0, 1440}} {
		if x.v < x.lo || x.v > x.top {
			return nil, badField(x.f, fmt.Sprintf("%s must be from %d to %d.", x.l, x.lo, x.top))
		}
	}
	slices.Sort(p.WorkDays)
	if p.WorkDays = slices.Compact(p.WorkDays); len(p.WorkDays) == 0 || p.WorkDays[0] < 1 || p.WorkDays[len(p.WorkDays)-1] > 7 {
		return nil, badField("work_days", "Choose at least one day.")
	}
	return p, s.tenant(r, id, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), `INSERT INTO plan_setup(company_id,goal,busy_max,shrink,weeks,grow,work_days,max_away,swap_check,late_min,week_hours,rest_hours,remind_min) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
			ON CONFLICT (company_id) DO UPDATE SET goal=$2,busy_max=$3,shrink=$4,weeks=$5,grow=$6,work_days=$7,max_away=$8,swap_check=$9,late_min=$10,week_hours=$11,rest_hours=$12,remind_min=$13`, id.Company, p.Goal, p.BusyMax, p.Shrink, p.Weeks, p.Grow, p.WorkDays, p.MaxAway, p.SwapCheck, p.LateMin, p.WeekHours, p.RestHours, p.RemindMin)
		s.audit(r, id, "changed", "plan_setup", itoa(id.Company), p)
		return err
	})
}

// planParts checks the times inside a shift when somebody takes no calls. most is the length of the shift in minutes.
func planParts(v string, most int) (string, error) {
	l := []staff.Part{}
	if json.Unmarshal([]byte(v), &l) != nil {
		return "", badField("parts", "The breaks are not in the right format.")
	}
	if len(l) > 12 {
		return "", badField("parts", "A shift has at most 12 breaks.")
	}
	slices.SortStableFunc(l, func(a, b staff.Part) int { return a.After - b.After })
	end := 0
	for i := range l {
		if l[i].Name = cutRunes(strings.TrimSpace(l[i].Name), 60); l[i].Name == "" {
			l[i].Name = "Break"
		}
		if l[i].Minutes < 1 || l[i].Minutes > 600 || l[i].After < 0 {
			return "", badField("parts", l[i].Name+" needs a start and a length.")
		}
		if l[i].After < end {
			return "", badField("parts", l[i].Name+" begins before the one before it is over.")
		}
		if end = l[i].After + l[i].Minutes; end > most {
			return "", badField("parts", l[i].Name+" is longer than the shift.")
		}
	}
	b, _ := json.Marshal(l)
	return string(b), nil
}

func clockMin(v string) int {
	var h, m int
	fmt.Sscanf(v, "%d:%d", &h, &m)
	return h*60 + m
}

func planResources() {
	define(&Resource{Name: "shift_kinds", Label: "Shift types", One: "shift type", Table: "shift_kinds", View: "users.view", Edit: "plan.edit", Order: "t.starts,t.id", Empty: "Add the shifts that your team works, for example Morning and Evening.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("starts", "Starts", "time").D("09:00").R().L(), f("ends", "Ends", "time").D("17:00").R().L().H("Before the start: it ends on the next day."),
			f("parts", "Breaks and other times without calls", "json").D([]any{}), f("days", "Only on these days", "ints").H("Leave it empty for every day."), f("auto", "Use it when shifts are suggested", "bool").D(true).L()},
		Before: func(h *hook) error {
			h.together("shift_kinds", "starts", "ends", "parts")
			if v, ok := h.Vals["parts"].(string); ok {
				a, b := clockMin(h.str("starts")), clockMin(h.str("ends"))
				if b <= a {
					b += 1440
				}
				p, err := planParts(v, b-a)
				if err != nil {
					return err
				}
				h.Vals["parts"] = p
			}
			if v, ok := h.Vals["days"].(string); ok {
				var l []int
				if json.Unmarshal([]byte(v), &l); slices.ContainsFunc(l, func(d int) bool { return d < 1 || d > 7 }) {
					return badField("days", "Choose from Monday to Sunday.")
				}
			}
			return nil
		}})
	define(&Resource{Name: "shifts", Label: "Shifts", One: "shift", Table: "shifts", View: "users.view", Edit: "plan.edit", Order: "t.starts_at DESC", Empty: "Plan who works when.",
		Fields: []Field{f("user_id", "Person", "ref").To("users").L().H("Leave it empty for a shift that people can take themselves."), f("starts_at", "Starts", "ts").R().L(), f("ends_at", "Ends", "ts").R().L(), f("parts", "Breaks and other times without calls", "json").D([]any{}),
			f("kind_id", "Shift type", "ref").To("shift_kinds"), f("draft", "Draft", "bool").L().H("Only planners see a draft."), f("adherence", "Worked so far (%)", "virtual").RO().L(), f("note", "Note", "text").L()},
		Extra: `(SELECT round(100*least(1,coalesce(sum(extract(epoch FROM least(coalesce(l.ended_at,now()),t.ends_at)-greatest(l.started_at,t.starts_at))),0)/greatest(1,extract(epoch FROM least(now(),t.ends_at)-t.starts_at)))) FROM agent_state_log l WHERE l.user_id=t.user_id AND l.state NOT IN ('offline','break') AND l.started_at<t.ends_at AND coalesce(l.ended_at,now())>t.starts_at AND t.starts_at<now()) AS adherence`,
		Before: func(h *hook) error {
			h.together("shifts", "user_id", "starts_at", "ends_at", "parts")
			a, e1 := time.Parse(time.RFC3339, tsText(h.Vals["starts_at"]))
			b, e2 := time.Parse(time.RFC3339, tsText(h.Vals["ends_at"]))
			if e1 != nil || e2 != nil {
				return nil // the field says it
			}
			if !b.After(a) {
				return badField("ends_at", "The end must be after the start.")
			}
			if b.Sub(a) > 24*time.Hour {
				return badField("ends_at", "A shift is at most 24 hours long.")
			}
			if v, ok := h.Vals["parts"].(string); ok {
				p, err := planParts(v, int(b.Sub(a).Minutes()))
				if err != nil {
					return err
				}
				h.Vals["parts"] = p
			}
			u := atoi(fmt.Sprint(h.Vals["user_id"]))
			if u == 0 {
				return nil
			}
			return free(h.R.Context(), h.Tx, u, a, b, h.Row)
		},
		After: func(h *hook) error { // people hear about it when it is not a draft anymore
			var u *int64
			var draft bool
			var a, b time.Time
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT user_id,draft,starts_at,ends_at FROM shifts WHERE id=$1", h.Row).Scan(&u, &draft, &a, &b); err != nil {
				return err
			}
			if u != nil && *u != h.ID.User && !draft && b.After(time.Now()) {
				text := map[bool]string{true: "New shift: ", false: "Your shift changed: "}[h.New] + spanText(a, b, hours.Zone(h.S.zone(h.R.Context(), h.ID.Company)))
				user := *u
				h.S.later(func(ctx context.Context) { h.S.tellPlan(ctx, h.ID.Company, user, text) })
			}
			return nil
		}})
	define(&Resource{Name: "leave_kinds", Label: "Leave types", One: "leave type", Table: "leave_kinds", View: "", Edit: "plan.edit", Order: "t.id", Empty: "Add the reasons for which people are away.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("days_year", "Days in a year", "num").D(0).B(0, 366).L().H("What each person has in a calendar year. 0 is without a limit."), f("ask", "Somebody approves it", "bool").D(true).L().H("Without this, people enter it themselves, for example when they are sick."),
			f("notice_days", "Ask at least this many days before", "int").D(0).B(0, 365).L(), f("paid", "Paid", "bool").D(true).L(), f("private", "Colleagues only see “away”", "bool").L(), f("active", "In use", "bool").D(true).L()}})
	define(&Resource{Name: "plan_days", Label: "Special days", One: "special day", Table: "plan_days", View: "users.view", Edit: "plan.edit", Order: "t.day DESC", Empty: "Add holidays, and days with more or fewer calls than usual, for example a sale.",
		Fields: []Field{f("day", "Day", "date").R().L(), f("name", "Name", "text").R().L(), f("holiday", "Holiday", "bool").L().H("Work on this day counts as work on a holiday in the time clock."), f("factor", "Calls compared to a usual day (%)", "int").D(100).B(0, 1000).L().H("200 is twice as many, 0 is none. Days in the past count too, so that they do not spoil the forecast."), f("queues", "Only these queues", "ints").To("queues").H("Leave it empty for all queues.")}})
	define(&Resource{Name: "leaves", Label: "Leave", One: "leave", Table: "leaves", View: "plan.edit", Edit: "plan.edit", NoCreate: true, NoDelete: true, Order: "t.starts_at DESC", Empty: "Nobody asked for leave yet.",
		Marks:  map[string]string{"asked": "t.state='asked'", "coming": "t.state='approved' AND t.ends_at>now()", "now": "t.state='approved' AND t.starts_at<=now() AND t.ends_at>now()"},
		Fields: []Field{f("user_id", "Person", "ref").To("users").RO().L(), f("kind_id", "Leave type", "ref").To("leave_kinds").RO().L(), f("starts_at", "From", "ts").RO().L(), f("ends_at", "To", "ts").RO().L(), f("whole", "Whole days", "bool").RO(), f("days", "Days", "num").RO().L(), f("state", "State", "enum").E("asked", "approved", "denied", "cancelled").RO().L(), f("note", "Note", "text").RO().L(), f("answer", "Answer", "text").RO(), f("created_at", "Asked", "ts").RO()}})
}

func tsText(v any) string {
	t, _ := v.(string)
	if x, err := time.Parse("2006-01-02 15:04:05-07", t); err == nil {
		return x.Format(time.RFC3339)
	}
	return t
}

// spanText says a time of work for people.
func spanText(a, b time.Time, loc *time.Location) string {
	return a.In(loc).Format("Monday 2 January, 15:04") + " to " + b.In(loc).Format("15:04")
}

// free refuses a shift when the person is away or works at that time already.
func free(ctx context.Context, q db.Querier, user int64, a, b time.Time, except int64) error {
	var why, name string
	err := q.QueryRow(ctx, `SELECT x.why,u.name FROM users u JOIN LATERAL (SELECT 'away' AS why FROM leaves l WHERE l.user_id=u.id AND l.state='approved' AND l.starts_at<$3 AND l.ends_at>$2 UNION ALL SELECT 'shift' FROM shifts x WHERE x.user_id=u.id AND x.starts_at<$3 AND x.ends_at>$2 AND x.id<>$4) x ON true WHERE u.id=$1 LIMIT 1`, user, a, b, except).Scan(&why, &name)
	if db.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if why == "away" {
		return conflict(name + " is on leave at that time.")
	}
	return conflict(name + " has another shift at that time.")
}

func (s *Server) later(fn func(ctx context.Context)) {
	go func() {
		ctx, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		time.Sleep(200 * time.Millisecond) // after the transaction
		defer func() {
			if p := recover(); p != nil {
				slog.Error("planning", "err", p)
			}
		}()
		fn(ctx)
	}()
}

func (s *Server) tellPlan(ctx context.Context, company, user int64, text string) {
	s.tellPeople(ctx, company, []int64{user}, "plan", text, "Open your schedule", "/my-schedule")
}

// tellPeople shows a notice, and writes an email to those who are not signed in and want it.
func (s *Server) tellPeople(ctx context.Context, company int64, users []int64, pref, text, button, path string) {
	s.tellMore(ctx, company, users, pref, text, "", button, path)
}

// tellMore tells people, with some more words in the email. It goes out over the mail server of the company.
func (s *Server) tellMore(ctx context.Context, company int64, users []int64, pref, text, more, button, path string) {
	for _, u := range users {
		if pref != "talk" { // the message itself was one
			s.Hub.ToUser(u, "notice", M{"text": text, "path": path})
		}
		s.Hub.ToUser(u, "changed", M{"res": "plan"})
		if s.Hub.Online(u) {
			continue
		}
		var to string
		if s.DB.Sys.QueryRow(ctx, "SELECT email FROM users WHERE id=$1 AND company_id=$2 AND status='active' AND coalesce(prefs->'notify'->>$3,'true')='true'", u, company, pref).Scan(&to) != nil {
			continue
		}
		if err := s.mail(ctx, outMail{Company: company, Kind: pref, To: to, User: u, Subject: cutRunes(text, 150), Text: strings.TrimSpace(strings.TrimSuffix(text, ".") + ".\n\n" + more), Button: button, Link: s.Cfg.PublicURL + path}); err != nil && !errors.Is(err, errNoMail) {
			slog.Warn("email about the plan", "err", err)
		}
	}
}

// planners are the people who decide about leave and swaps.
func (s *Server) planners(ctx context.Context, company, except int64) (l []int64) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT u.id FROM users u JOIN roles r ON r.id=u.role_id WHERE u.company_id=$1 AND u.status='active' AND 'plan.edit'=ANY(r.permissions) AND u.id<>$2", company, except)
	if err == nil {
		l, _ = pgx.CollectRows(rows, pgx.RowTo[int64])
	}
	return
}

// ── what is needed ──

type planQueue struct {
	ID     int64
	Name   string
	Within int
	Wrapup int
	hist   []staff.Week // calls
	talk   float64
	calls  float64
	week   staff.Week
	last   []float64 // the last seven days as they were
}

type planNeed struct {
	Calls  []float64 `json:"calls"`
	Need   []int     `json:"need"`   // on the phone
	Plan   []int     `json:"plan"`   // to plan, with those who will not be there
	AHT    int       `json:"aht"`    // seconds for one call
	Within int       `json:"within"` // seconds
	Off    *float64  `json:"off"`    // how far the forecast of the last seven days was off
	Weeks  int       `json:"weeks"`  // of history
	Trend  *float64  `json:"trend"`  // the last two weeks against the weeks before
	Rows   []M       `json:"queues"` // each queue
	queues []planQueue
}

// need works out the calls and people for each half hour from start on. queue 0 is all queues together.
func (s *Server) need(ctx context.Context, tx pgx.Tx, p planSetup, loc *time.Location, start time.Time, days int, queue int64) (*planNeed, error) {
	rows, err := tx.Query(ctx, "SELECT id,name,sla_seconds,wrapup_seconds FROM queues WHERE enabled AND ($1=0 OR id=$1) ORDER BY name", queue)
	if err != nil {
		return nil, err
	}
	out := &planNeed{Calls: make([]float64, days*staff.Day), Need: make([]int, days*staff.Day), Plan: make([]int, days*staff.Day), Rows: []M{}}
	at := map[int64]int{}
	var q planQueue
	if _, err = pgx.ForEachRow(rows, []any{&q.ID, &q.Name, &q.Within, &q.Wrapup}, func() error {
		at[q.ID] = len(out.queues)
		out.queues = append(out.queues, q)
		return nil
	}); err != nil {
		return nil, err
	}
	// Special days: how many calls, compared to a usual day.
	type special struct {
		factor float64
		queues []int64
	}
	marks := map[string][]special{}
	if rows, err = tx.Query(ctx, "SELECT to_char(day,'YYYY-MM-DD'),factor,queues FROM plan_days"); err != nil {
		return nil, err
	}
	var day string
	var factor int
	var only []int64
	if _, err = pgx.ForEachRow(rows, []any{&day, &factor, &only}, func() error {
		marks[day] = append(marks[day], special{float64(factor) / 100, slices.Clone(only)})
		return nil
	}); err != nil {
		return nil, err
	}
	times := func(day time.Time, queue int64) float64 {
		f := 1.0
		for _, m := range marks[day.Format("2006-01-02")] {
			if len(m.queues) == 0 || slices.Contains(m.queues, queue) {
				f *= m.factor
			}
		}
		return f
	}
	// The past, by day, up to the end of yesterday. One week more, to compare the forecast with the last seven days.
	now := time.Now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	from := today.AddDate(0, 0, -7*(p.Weeks+1))
	past := (p.Weeks + 1) * 7
	hist := make([][][staff.Day]float64, len(out.queues))
	for i := range hist {
		hist[i] = make([][staff.Day]float64, past)
	}
	talk := make([][2]float64, len(out.queues))
	if rows, err = tx.Query(ctx, `SELECT c.queue_id,(c.started_at AT TIME ZONE $2)::date-($3::timestamptz AT TIME ZONE $2)::date AS d,(extract(hour FROM c.started_at AT TIME ZONE $2)*2+floor(extract(minute FROM c.started_at AT TIME ZONE $2)/30))::int AS s,count(*)::float8,
		coalesce(sum(c.talk_seconds+c.hold_seconds) FILTER (WHERE c.connected_at IS NOT NULL),0)::float8,count(c.connected_at)::float8
		FROM calls c WHERE c.direction='inbound' AND c.queue_id IS NOT NULL AND c.started_at>=$3 AND c.started_at<$1 AND ($4=0 OR c.queue_id=$4) GROUP BY 1,2,3`, today, loc.String(), from, queue); err != nil {
		return nil, err
	}
	var qid int64
	var d, slot int
	var n, secs, got float64
	first := past
	if _, err = pgx.ForEachRow(rows, []any{&qid, &d, &slot, &n, &secs, &got}, func() error {
		if i, ok := at[qid]; ok && d >= 0 && d < past && slot >= 0 && slot < staff.Day {
			hist[i][d][slot] += n
			talk[i][0] += secs
			talk[i][1] += got
			first = min(first, d)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if first == past { // no calls yet
		return out, nil
	}
	first -= first % 7
	out.Weeks = (past - first + 6) / 7
	// weeks puts the days before end into weeks from Monday on, without days that were closed or have no history.
	weeks := func(i, end int) []staff.Week {
		l := []staff.Week{}
		for w := 0; end-7*w > first && w < p.Weeks; w++ {
			var k staff.Week
			for j := range k {
				k[j] = -1
			}
			for x := max(first, end-7*(w+1)); x < end-7*w; x++ {
				date := from.AddDate(0, 0, x)
				f := times(date, out.queues[i].ID)
				if f < 0.05 {
					continue
				}
				wd := (int(date.Weekday()) + 6) % 7
				for s := range staff.Day {
					k[wd*staff.Day+s] = hist[i][x][s] / f
				}
			}
			l = append(l, k)
		}
		return l
	}
	said, was := []float64{}, []float64{}
	var recent, before, nr, nb float64
	for i := range out.queues {
		q := &out.queues[i]
		if talk[i][1] > 0 {
			q.talk = talk[i][0] / talk[i][1]
		}
		q.week = staff.Usual(weeks(i, past))
		if past-first >= 21 { // enough to leave out the last week and look at it
			old := staff.Usual(weeks(i, past-7))
			for x := past - 7; x < past; x++ {
				date := from.AddDate(0, 0, x)
				a, b := 0.0, 0.0
				for s := range staff.Day {
					a += old[(int(date.Weekday())+6)%7*staff.Day+s] * times(date, q.ID)
					b += hist[i][x][s]
				}
				said, was = append(said, a), append(was, b)
			}
		}
		for x := first; x < past; x++ {
			sum := 0.0
			for _, v := range hist[i][x] {
				sum += v
			}
			if x >= past-14 {
				recent, nr = recent+sum, nr+1
			} else {
				before, nb = before+sum, nb+1
			}
		}
	}
	if len(said) > 0 {
		v := math.Round(100 * staff.Off(said, was))
		out.Off = &v
	}
	if nr > 0 && nb >= 14 && before > 0 {
		v := math.Round(100 * ((recent/nr)/(before/nb) - 1))
		out.Trend = &v
	}
	goal, busy := float64(p.Goal)/100, float64(p.BusyMax)/100
	grow := 1 + float64(p.Grow)/100
	work, within := 0.0, math.Inf(1)
	each := make([]float64, len(out.queues)) // calls of each queue
	hoursOf := make([]float64, len(out.queues))
	top := make([]int, len(out.queues))
	total := 0.0
	for k := range out.Calls {
		t := start.Add(time.Duration(k) * staff.Slot).In(loc)
		pos := (int(t.Weekday())+6)%7*staff.Day + t.Hour()*2 + t.Minute()/30
		calls, load := 0.0, 0.0
		for i := range out.queues {
			q := &out.queues[i]
			c := q.week[pos] * times(t, q.ID) * grow
			aht := max(30, q.talk+float64(q.Wrapup))
			n := staff.People(c, aht, float64(q.Within), goal, busy)
			each[i] += c
			hoursOf[i] += float64(n) / 2
			top[i] = max(top[i], n)
			calls += c
			load += c * aht
			if c > 0.05 {
				within = min(within, float64(q.Within))
			}
		}
		out.Calls[k] = math.Round(calls*10) / 10
		if calls > 0 {
			w := within
			if math.IsInf(w, 1) {
				w = 20
			}
			out.Need[k] = staff.People(calls, load/calls, w, goal, busy)
			out.Plan[k] = int(math.Ceil(float64(out.Need[k])/(1-float64(p.Shrink)/100) - 1e-9))
		}
		total += calls
		work += load
	}
	if total > 0 {
		out.AHT = int(math.Round(work / total))
	}
	if !math.IsInf(within, 1) {
		out.Within = int(within)
	}
	for i, q := range out.queues {
		if each[i] > 0.5 {
			out.Rows = append(out.Rows, M{"id": q.ID, "name": q.Name, "calls": math.Round(each[i]), "aht": int(max(30, q.talk+float64(q.Wrapup))), "within": q.Within, "hours": hoursOf[i], "top": top[i]})
		}
	}
	return out, nil
}

// ── the plan ──

func planRange(r *http.Request, loc *time.Location) (start time.Time, days int, err error) {
	q := r.URL.Query()
	if start, err = time.ParseInLocation("2006-01-02", q.Get("from"), loc); err != nil {
		return start, 0, badField("from", "Give the first day.")
	}
	if days = int(atoi(q.Get("days"))); days == 0 {
		days = 7
	}
	if days < 1 || days > 42 {
		return start, 0, badField("days", "Look at 1 to 42 days.")
	}
	return
}

type planShift struct {
	ID    int64        `json:"id"`
	User  *int64       `json:"user_id"`
	Kind  *int64       `json:"kind_id"`
	From  time.Time    `json:"starts_at"`
	To    time.Time    `json:"ends_at"`
	Parts []staff.Part `json:"parts"`
	Draft bool         `json:"draft"`
	Note  string       `json:"note"`
	Swap  *string      `json:"swap"`
}

func planShifts(ctx context.Context, q db.Querier, where string, args ...any) ([]planShift, error) {
	rows, err := q.Query(ctx, "SELECT t.id,t.user_id,t.kind_id,t.starts_at,t.ends_at,t.parts,t.draft,t.note,(SELECT w.state FROM shift_swaps w WHERE w.shift_id=t.id AND w.state IN ('open','taken')) FROM shifts t WHERE "+where+" ORDER BY t.starts_at,t.id LIMIT 5000", args...)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[planShift])
	if l == nil {
		l = []planShift{}
	}
	return l, err
}

func (s *Server) plan(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	loc := hours.Zone(s.zone(ctx, id.Company))
	start, days, err := planRange(r, loc)
	if err != nil {
		return nil, err
	}
	end := time.Date(start.Year(), start.Month(), start.Day()+days, 0, 0, 0, 0, loc)
	queue := atoi(r.URL.Query().Get("queue"))
	out := M{"from": start.Format("2006-01-02"), "days": days, "edit": id.Can("plan.edit")}
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		p, err := s.planSetup(ctx, tx, id.Company)
		if err != nil {
			return err
		}
		out["setup"] = p
		if out["people"], err = db.List(ctx, tx, "SELECT u.id,u.name,coalesce((SELECT array_agg(m.queue_id) FROM queue_members m WHERE m.user_id=u.id),'{}') AS queues FROM users u WHERE u.status='active' AND u.client_id IS NULL ORDER BY u.name"); err != nil {
			return
		}
		draft := "" // planners see what is not decided yet
		if !id.Can("plan.edit") {
			draft = " AND NOT t.draft"
		}
		shifts, err := planShifts(ctx, tx, "t.starts_at<$2 AND t.ends_at>$1"+draft, start, end)
		if err != nil {
			return err
		}
		out["shifts"] = shifts
		if out["leaves"], err = db.List(ctx, tx, "SELECT l.id,l.user_id,CASE WHEN k.private AND NOT $3 THEN 'Away' ELSE coalesce(k.name,'Away') END AS name,l.starts_at,l.ends_at,l.whole,l.state FROM leaves l LEFT JOIN leave_kinds k ON k.id=l.kind_id WHERE l.starts_at<$2 AND l.ends_at>$1 AND (l.state='approved' OR $3 AND l.state='asked') ORDER BY l.starts_at", start, end, id.Can("plan.edit")); err != nil {
			return
		}
		if out["days_off"], err = db.List(ctx, tx, "SELECT to_char(day,'YYYY-MM-DD') AS day,name,factor FROM plan_days WHERE day>=$1::date AND day<$2::date ORDER BY day", start.Format("2006-01-02"), end.Format("2006-01-02")); err != nil {
			return
		}
		if !id.moduleOn("calls") {
			return nil
		}
		n, err := s.need(ctx, tx, p, loc, start, days, queue)
		if err != nil {
			return err
		}
		if n.Weeks > 0 {
			out["need"] = n
		}
		have, err := planHave(ctx, tx, shifts, start, days, queue)
		if err != nil {
			return err
		}
		out["have"] = have
		return nil
	})
	return out, err
}

// planHave counts who is planned for calls in each half hour: people of the queue, or of any queue.
func planHave(ctx context.Context, tx pgx.Tx, shifts []planShift, start time.Time, days int, queue int64) ([]float64, error) {
	rows, err := tx.Query(ctx, "SELECT DISTINCT user_id FROM queue_members WHERE $1=0 OR queue_id=$1", queue)
	if err != nil {
		return nil, err
	}
	in, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	have := make([]float64, days*staff.Day)
	for _, x := range shifts {
		if x.User != nil && slices.Contains(in, *x.User) {
			staff.Cover(have, start, staff.Span{From: x.From, To: x.To}, x.Parts)
		}
	}
	for i := range have {
		have[i] = math.Round(have[i]*100) / 100
	}
	return have, nil
}

// suggest fills the gaps with drafts.
func (s *Server) planSuggest(r *http.Request, id *Ident) (any, error) {
	var in struct {
		From  string
		Days  int
		Queue int64
		Kinds []int64
		Open  bool
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	loc := hours.Zone(s.zone(ctx, id.Company))
	start, err := time.ParseInLocation("2006-01-02", in.From, loc)
	if err != nil {
		return nil, badField("from", "Give the first day.")
	}
	if in.Days == 0 {
		in.Days = 7
	}
	if in.Days < 1 || in.Days > 28 {
		return nil, badField("days", "Plan 1 to 28 days.")
	}
	made, short, asked, missing := 0, 0, 0, 0.0
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		p, err := s.planSetup(ctx, tx, id.Company)
		if err != nil {
			return err
		}
		n, err := s.need(ctx, tx, p, loc, start, in.Days, in.Queue)
		if err != nil {
			return err
		}
		if n.Weeks == 0 {
			return conflict("There are no calls in the queues yet. The forecast needs at least some days of calls.")
		}
		rows, err := tx.Query(ctx, "SELECT id,to_char(starts,'HH24:MI'),to_char(ends,'HH24:MI'),parts,days FROM shift_kinds WHERE CASE WHEN cardinality($1::bigint[])=0 THEN auto ELSE id=ANY($1) END ORDER BY starts,id", append([]int64{}, in.Kinds...))
		if err != nil {
			return err
		}
		kinds := []staff.Kind{}
		var k staff.Kind
		var a, b string
		if _, err = pgx.ForEachRow(rows, []any{&k.ID, &a, &b, &k.Parts, &k.Days}, func() error {
			if k.From, k.To = clockMin(a), clockMin(b); k.To <= k.From {
				k.To += 1440
			}
			x := k
			x.Parts, x.Days = slices.Clone(k.Parts), slices.Clone(k.Days)
			kinds = append(kinds, x)
			k.Parts, k.Days = nil, nil
			return nil
		}); err != nil {
			return err
		}
		if len(kinds) == 0 {
			return conflict("Add a shift type first, for example from 9 to 17.")
		}
		end := time.Date(start.Year(), start.Month(), start.Day()+in.Days, 0, 0, 0, 0, loc)
		if rows, err = tx.Query(ctx, "SELECT u.id FROM users u WHERE u.status='active' AND EXISTS (SELECT 1 FROM queue_members m WHERE m.user_id=u.id AND ($1=0 OR m.queue_id=$1)) ORDER BY u.id", in.Queue); err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return conflict("Nobody is in this queue. Assign people first.")
		}
		people := make([]staff.Person, len(ids))
		at := map[int64]int{}
		for i, u := range ids {
			people[i].ID, at[u] = u, i
		}
		shifts, err := planShifts(ctx, tx, "t.starts_at<$2::timestamptz+interval '2 days' AND t.ends_at>$1::timestamptz-interval '7 days'", start, end)
		if err != nil {
			return err
		}
		have, err := planHave(ctx, tx, shifts, start, in.Days, in.Queue)
		if err != nil {
			return err
		}
		for _, x := range shifts {
			if x.User == nil { // open shifts will be taken by somebody
				staff.Cover(have, start, staff.Span{From: x.From, To: x.To}, x.Parts)
			} else if i, ok := at[*x.User]; ok {
				people[i].Has = append(people[i].Has, staff.Span{From: x.From.In(loc), To: x.To.In(loc)})
			}
		}
		if rows, err = tx.Query(ctx, "SELECT user_id,starts_at,ends_at,state='asked' FROM leaves WHERE state IN ('asked','approved') AND starts_at<$2::timestamptz+interval '1 day' AND ends_at>$1", start, end); err != nil {
			return err
		}
		var u int64
		var sp staff.Span
		var open bool
		if _, err = pgx.ForEachRow(rows, []any{&u, &sp.From, &sp.To, &open}, func() error {
			if i, ok := at[u]; ok {
				people[i].Away = append(people[i].Away, sp)
				if open {
					asked++
				}
			}
			return nil
		}); err != nil {
			return err
		}
		need := make([]float64, len(n.Plan))
		now := time.Now()
		for i, v := range n.Plan {
			if start.Add(time.Duration(i) * staff.Slot).After(now) {
				need[i] = float64(v)
			}
		}
		list, few := staff.Propose(need, have, start, loc, kinds, people, staff.Rules{WeekHours: float64(p.WeekHours), Rest: time.Duration(p.RestHours) * time.Hour, Days: len(p.WorkDays), Open: in.Open})
		short = few
		for _, x := range list {
			if !x.From.After(now) {
				continue
			}
			i := slices.IndexFunc(kinds, func(k staff.Kind) bool { return k.ID == x.Kind })
			if kinds[i].Parts == nil {
				kinds[i].Parts = []staff.Part{}
			}
			if _, err = tx.Exec(ctx, "INSERT INTO shifts(company_id,user_id,kind_id,starts_at,ends_at,parts,draft) VALUES($1,nullif($2::bigint,0),$3,$4,$5,$6,true)", id.Company, x.Person, x.Kind, x.From, x.To, kinds[i].Parts); err != nil {
				return err
			}
			made++
			staff.Cover(have, start, staff.Span{From: x.From, To: x.To}, kinds[i].Parts)
		}
		for i := range need { // hours for which a whole shift is not worth it, or nobody is free
			missing += max(0, need[i]-have[i]) / 2
		}
		s.audit(r, id, "suggested", "shifts", in.From, M{"shifts": made, "short": short})
		return nil
	})
	return M{"made": made, "short": short, "asked": asked, "missing": math.Round(missing)}, err
}

// planCopy copies a week as drafts, planPublish shows drafts to the people, planClear deletes drafts.
func (s *Server) planCopy(r *http.Request, id *Ident) (any, error) {
	var in struct {
		From, To string
		Days     int
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	loc := hours.Zone(s.zone(ctx, id.Company))
	a, e1 := time.ParseInLocation("2006-01-02", in.From, loc)
	b, e2 := time.ParseInLocation("2006-01-02", in.To, loc)
	if in.Days == 0 {
		in.Days = 7
	}
	if e1 != nil || e2 != nil || in.Days < 1 || in.Days > 42 || a.Equal(b) {
		return nil, bad("Choose the days to copy, and where they go.")
	}
	made, left := 0, 0
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		l, err := planShifts(ctx, tx, "t.starts_at>=$1 AND t.starts_at<$2", a, time.Date(a.Year(), a.Month(), a.Day()+in.Days, 0, 0, 0, 0, loc))
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return conflict("There are no shifts in that week.")
		}
		move := int(math.Round(b.Sub(a).Hours() / 24))
		for _, x := range l {
			from, to := x.From.In(loc), x.To.In(loc)
			from, to = time.Date(from.Year(), from.Month(), from.Day()+move, from.Hour(), from.Minute(), 0, 0, loc), time.Date(to.Year(), to.Month(), to.Day()+move, to.Hour(), to.Minute(), 0, 0, loc)
			var user int64
			if x.User != nil {
				user = *x.User
				var ok bool
				if err = tx.QueryRow(ctx, "SELECT status='active' FROM users WHERE id=$1", user).Scan(&ok); err != nil {
					return err
				}
				var e *Err
				if err = free(ctx, tx, user, from, to, 0); errors.As(err, &e) || !ok {
					left++
					continue
				} else if err != nil {
					return err
				}
			}
			if x.Parts == nil {
				x.Parts = []staff.Part{}
			}
			if _, err = tx.Exec(ctx, "INSERT INTO shifts(company_id,user_id,kind_id,starts_at,ends_at,parts,draft,note) VALUES($1,nullif($2::bigint,0),$3,$4,$5,$6,true,$7)", id.Company, user, x.Kind, from, to, x.Parts, x.Note); err != nil {
				return err
			}
			made++
		}
		s.audit(r, id, "copied", "shifts", in.To, M{"from": in.From, "shifts": made})
		return nil
	})
	return M{"made": made, "left": left}, err
}

func (s *Server) planDrafts(publish bool) handler {
	return func(r *http.Request, id *Ident) (any, error) {
		ctx := r.Context()
		loc := hours.Zone(s.zone(ctx, id.Company))
		start, days, err := planRange(r, loc)
		if err != nil {
			return nil, err
		}
		end := time.Date(start.Year(), start.Month(), start.Day()+days, 0, 0, 0, 0, loc)
		n, count := 0, map[int64]int{}
		open := 0
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			sql := "DELETE FROM shifts WHERE draft AND starts_at>=$1 AND starts_at<$2 RETURNING coalesce(user_id,0),ends_at>now()"
			if publish {
				sql = "UPDATE shifts SET draft=false WHERE draft AND starts_at>=$1 AND starts_at<$2 RETURNING coalesce(user_id,0),ends_at>now()"
			}
			rows, err := tx.Query(ctx, sql, start, end)
			if err != nil {
				return err
			}
			var u int64
			var coming bool
			_, err = pgx.ForEachRow(rows, []any{&u, &coming}, func() error {
				n++
				if coming && u != 0 {
					count[u]++
				} else if coming {
					open++
				}
				return nil
			})
			s.audit(r, id, map[bool]string{true: "published", false: "deleted_drafts"}[publish], "shifts", start.Format("2006-01-02"), M{"shifts": n})
			return err
		}); err != nil || !publish {
			return M{"n": n}, err
		}
		s.later(func(ctx context.Context) {
			for u, k := range count {
				if u != id.User {
					s.tellPlan(ctx, id.Company, u, fmt.Sprintf("Your plan is ready: %s from %s", many(k, "shift", "shifts"), start.Format("2 January")))
				}
			}
			if open > 0 {
				rows, err := s.DB.Sys.Query(ctx, "SELECT DISTINCT m.user_id FROM queue_members m JOIN users u ON u.id=m.user_id AND u.status='active' WHERE m.company_id=$1", id.Company)
				if err != nil {
					return
				}
				l, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
				for _, u := range l {
					s.Hub.ToUser(u, "notice", M{"text": many(open, "shift is", "shifts are") + " free. You can take one", "path": "/my-schedule"})
				}
			}
		})
		s.Emit(id.Company, "plan.published", M{"from": start.Format("2006-01-02"), "days": days, "shifts": n, "people": len(count)})
		return M{"n": n}, nil
	}
}

func many(n int, one, more string) string {
	if n == 1 {
		return "1 " + one
	}
	return itoa(int64(n)) + " " + more
}

// planNow says who should work now, and who does.
func (s *Server) planNow(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	var out M
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		p, err := s.planSetup(ctx, tx, id.Company)
		if err != nil {
			return err
		}
		l, err := db.List(ctx, tx, `SELECT x.id,x.user_id,u.name,x.starts_at,x.ends_at,x.parts,coalesce(l.state,'offline') AS state,coalesce(l.reason,'') AS reason,l.started_at AS since,
			(SELECT min(g.started_at) FROM agent_state_log g WHERE g.user_id=x.user_id AND g.state<>'offline' AND g.started_at<x.ends_at AND coalesce(g.ended_at,now())>x.starts_at) AS came
			FROM shifts x JOIN users u ON u.id=x.user_id LEFT JOIN LATERAL (SELECT state,reason,started_at FROM agent_state_log g WHERE g.user_id=x.user_id AND g.ended_at IS NULL ORDER BY g.id DESC LIMIT 1) l ON true
			WHERE NOT x.draft AND x.starts_at<=now() AND x.ends_at>now() ORDER BY u.name`)
		out = M{"rows": l, "late_min": p.LateMin}
		return err
	})
	return out, err
}

// ── leave ──

// leaveDays counts the days of work between two times.
func leaveDays(a, b time.Time, whole bool, loc *time.Location, work []int) float64 {
	a, b = a.In(loc), b.In(loc)
	n := 0.0
	for d := time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, loc); d.Before(b); d = d.AddDate(0, 0, 1) {
		if !slices.Contains(work, (int(d.Weekday())+6)%7+1) {
			continue
		}
		if whole {
			n++
			continue
		}
		x, y := d, d.AddDate(0, 0, 1)
		if a.After(x) {
			x = a
		}
		if b.Before(y) {
			y = b
		}
		n += min(1, y.Sub(x).Hours()/8)
	}
	return math.Round(n*4) / 4
}

type leaveIn struct {
	User  int64  `json:"user_id"`
	Kind  int64  `json:"kind_id"`
	From  string `json:"from"` // day, or time when it is not whole days
	To    string `json:"to"`
	Whole *bool  `json:"whole"`
	Note  string `json:"note"`
}

// leaveAdd is used by people for themselves, and by planners for others.
func (s *Server) leaveAdd(r *http.Request, id *Ident) (any, error) {
	var in leaveIn
	if err := body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	loc := hours.Zone(s.zone(ctx, id.Company))
	planner := id.Can("plan.edit")
	if in.User == 0 {
		in.User = id.User
	}
	if in.User != id.User && !planner {
		return nil, forbidden()
	}
	whole := in.Whole == nil || *in.Whole
	var a, b time.Time
	var e1, e2 error
	if whole {
		a, e1 = time.ParseInLocation("2006-01-02", in.From, loc)
		if b, e2 = time.ParseInLocation("2006-01-02", first(in.To, in.From), loc); e2 == nil {
			b = b.AddDate(0, 0, 1)
		}
	} else {
		a, e1 = time.Parse(time.RFC3339, in.From)
		b, e2 = time.Parse(time.RFC3339, in.To)
	}
	if e1 != nil {
		return nil, badField("from", "Give the first day.")
	}
	if e2 != nil || !b.After(a) {
		return nil, badField("to", "The end must be after the start.")
	}
	if b.Sub(a) > 366*24*time.Hour {
		return nil, badField("to", "At most one year at once.")
	}
	var n int64
	state, name, kind := "asked", "", ""
	left := 0
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		p, err := s.planSetup(ctx, tx, id.Company)
		if err != nil {
			return err
		}
		if err = tx.QueryRow(ctx, "SELECT name FROM users WHERE id=$1 AND client_id IS NULL AND status='active' FOR UPDATE", in.User).Scan(&name); db.NotFound(err) {
			return badField("user_id", "Choose a person.")
		} else if err != nil {
			return err
		}
		var most float64
		var ask bool
		var notice int
		if err = tx.QueryRow(ctx, "SELECT name,days_year::float8,ask,notice_days FROM leave_kinds WHERE id=$1 AND active", in.Kind).Scan(&kind, &most, &ask, &notice); db.NotFound(err) {
			return badField("kind_id", "Choose what kind of leave it is.")
		} else if err != nil {
			return err
		}
		var clash bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM leaves WHERE user_id=$1 AND state IN ('asked','approved') AND starts_at<$3 AND ends_at>$2)", in.User, a, b).Scan(&clash); err != nil {
			return err
		}
		if clash {
			return conflict("There is leave at that time already.")
		}
		own := in.User == id.User && !planner
		if own {
			if notice > 0 && time.Until(a) < time.Duration(notice)*24*time.Hour-24*time.Hour {
				return badField("from", fmt.Sprintf("%s must be asked for at least %s before.", kind, many(notice, "day", "days")))
			}
			if ask && b.Before(time.Now()) {
				return badField("to", "This is over already.")
			}
		}
		days := leaveDays(a, b, whole, loc, p.WorkDays)
		if most > 0 { // by calendar year, also when the leave goes over the end of a year
			for y := a.In(loc).Year(); y <= b.Add(-time.Second).In(loc).Year(); y++ {
				used, err := leaveUsed(ctx, tx, in.User, in.Kind, y, loc, p.WorkDays)
				if err != nil {
					return err
				}
				x, z := time.Date(y, 1, 1, 0, 0, 0, 0, loc), time.Date(y+1, 1, 1, 0, 0, 0, 0, loc)
				if a.After(x) {
					x = a
				}
				if b.Before(z) {
					z = b
				}
				if d := leaveDays(x, z, whole, loc, p.WorkDays); own && used+d > most {
					return badField("to", fmt.Sprintf("That is %g days, but only %g of %g are left in %d.", d, max(0, most-used), most, y))
				}
			}
		}
		if !ask || planner {
			state = "approved"
		}
		if err = tx.QueryRow(ctx, "INSERT INTO leaves(company_id,user_id,kind_id,starts_at,ends_at,whole,days,state,note,decided_by,decided_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,CASE WHEN $10 THEN $11::bigint END,CASE WHEN $8='approved' THEN now() END) RETURNING id",
			id.Company, in.User, in.Kind, a, b, whole, days, state, cutRunes(strings.TrimSpace(in.Note), 1000), planner, id.User).Scan(&n); err != nil {
			return err
		}
		if state == "approved" {
			if left, err = leaveShifts(ctx, tx, in.User, a, b); err != nil {
				return err
			}
		}
		s.audit(r, id, "created", "leaves", itoa(n), M{"user_id": in.User, "from": in.From, "to": in.To, "state": state})
		return nil
	})
	if err != nil {
		return nil, err
	}
	when := dayText(a, b, whole, loc)
	s.changed("leaves", id.Company)
	s.later(func(ctx context.Context) {
		switch {
		case in.User != id.User:
			s.tellPlan(ctx, id.Company, in.User, "You are on leave "+when)
		case state == "asked":
			s.tellPeople(ctx, id.Company, s.planners(ctx, id.Company, id.User), "plan", name+" asks for leave "+when, "Decide", "/leave")
		default:
			t := name + " is away " + when
			if left > 0 {
				t += ". " + many(left, "shift is", "shifts are") + " free now"
			}
			s.tellPeople(ctx, id.Company, s.planners(ctx, id.Company, id.User), "plan", t, "Open the plan", "/shifts")
		}
	})
	s.Emit(id.Company, map[bool]string{true: "leave.approved", false: "leave.asked"}[state == "approved"], M{"id": n, "user_id": in.User, "user": name, "kind": kind, "starts_at": a, "ends_at": b})
	return M{"id": n, "state": state, "open": left}, nil
}

func dayText(a, b time.Time, whole bool, loc *time.Location) string {
	if !whole {
		return "on " + spanText(a, b, loc)
	}
	x, y := a.In(loc), b.Add(-time.Second).In(loc)
	if x.YearDay() == y.YearDay() && x.Year() == y.Year() {
		return "on " + x.Format("2 January")
	}
	return "from " + x.Format("2 January") + " to " + y.Format("2 January")
}

// leaveUsed adds up the days of a person in a year, also those that nobody decided yet.
func leaveUsed(ctx context.Context, q db.Querier, user, kind int64, year int, loc *time.Location, work []int) (float64, error) {
	x, z := time.Date(year, 1, 1, 0, 0, 0, 0, loc), time.Date(year+1, 1, 1, 0, 0, 0, 0, loc)
	rows, err := q.Query(ctx, "SELECT greatest(starts_at,$3),least(ends_at,$4),whole FROM leaves WHERE user_id=$1 AND kind_id=$2 AND state IN ('asked','approved') AND starts_at<$4 AND ends_at>$3", user, kind, x, z)
	if err != nil {
		return 0, err
	}
	n := 0.0
	var a, b time.Time
	var whole bool
	_, err = pgx.ForEachRow(rows, []any{&a, &b, &whole}, func() error { n += leaveDays(a, b, whole, loc, work); return nil })
	return n, err
}

// leaveShifts takes the person out of the shifts at that time. Others can take those that are published.
func leaveShifts(ctx context.Context, tx pgx.Tx, user int64, a, b time.Time) (int, error) {
	if _, err := tx.Exec(ctx, "UPDATE shift_swaps SET state='cancelled',done_at=now() WHERE state IN ('open','taken') AND (shift_id IN (SELECT id FROM shifts WHERE user_id=$1 AND starts_at<$3 AND ends_at>$2) OR taker=$1 AND shift_id IN (SELECT id FROM shifts WHERE starts_at<$3 AND ends_at>$2))", user, a, b); err != nil {
		return 0, err
	}
	t, err := tx.Exec(ctx, "UPDATE shifts SET user_id=NULL WHERE user_id=$1 AND starts_at<$3 AND ends_at>$2 AND starts_at>now()", user, a, b)
	return int(t.RowsAffected()), err
}

func (s *Server) leaveAnswer(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		OK   bool `json:"ok"`
		Text string
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	loc := hours.Zone(s.zone(ctx, id.Company))
	state := map[bool]string{true: "approved", false: "denied"}[in.OK]
	var user int64
	var a, b time.Time
	var whole bool
	var name, kind string
	left := 0
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, "UPDATE leaves l SET state=$2,answer=$3,decided_by=$4,decided_at=now() FROM users u WHERE l.id=$1 AND l.state='asked' AND u.id=l.user_id RETURNING l.user_id,l.starts_at,l.ends_at,l.whole,u.name,coalesce((SELECT name FROM leave_kinds k WHERE k.id=l.kind_id),'')", n, state, cutRunes(strings.TrimSpace(in.Text), 1000), id.User).Scan(&user, &a, &b, &whole, &name, &kind)
		if db.NotFound(err) {
			return conflict("Somebody decided this already, or it was taken back.")
		}
		if err == nil && user == id.User && !s.onlyPlanner(ctx, tx, id.User) {
			return &Err{403, "own_leave", "Somebody else must decide about your own leave.", ""}
		}
		if err == nil && in.OK {
			left, err = leaveShifts(ctx, tx, user, a, b)
		}
		s.audit(r, id, state, "leaves", itoa(n), nil)
		return err
	}); err != nil {
		return nil, err
	}
	s.changed("leaves", id.Company)
	text := "Your leave " + dayText(a, b, whole, loc) + " is " + state
	if t := strings.TrimSpace(in.Text); t != "" {
		text += ": " + cutRunes(t, 200)
	}
	s.later(func(ctx context.Context) { s.tellPlan(ctx, id.Company, user, text) })
	s.Emit(id.Company, "leave."+state, M{"id": n, "user_id": user, "user": name, "kind": kind, "starts_at": a, "ends_at": b})
	return M{"state": state, "open": left}, nil
}

// onlyPlanner: in a small company the only planner decides alone.
func (s *Server) onlyPlanner(ctx context.Context, tx pgx.Tx, user int64) bool {
	n := 0
	tx.QueryRow(ctx, "SELECT count(*) FROM users u JOIN roles r ON r.id=u.role_id WHERE u.status='active' AND 'plan.edit'=ANY(r.permissions) AND u.id<>$1", user).Scan(&n)
	return n == 0
}

// leaveCancel takes a request or approved leave back. Shifts that others took in the meantime stay with them.
func (s *Server) leaveCancel(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	loc := hours.Zone(s.zone(ctx, id.Company))
	var user int64
	var a, b time.Time
	var whole bool
	var name, was string
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, "SELECT l.user_id,l.starts_at,l.ends_at,l.whole,u.name,l.state FROM leaves l JOIN users u ON u.id=l.user_id WHERE l.id=$1 AND ($2 OR l.user_id=$3) FOR UPDATE OF l", n, id.Can("plan.edit"), id.User).Scan(&user, &a, &b, &whole, &name, &was)
		if db.NotFound(err) {
			return notFound()
		}
		if err != nil {
			return err
		}
		if was != "asked" && was != "approved" {
			return conflict("This leave does not count anymore.")
		}
		if !id.Can("plan.edit") && !a.After(time.Now()) {
			return conflict("It has begun already. Ask your planner.")
		}
		_, err = tx.Exec(ctx, "UPDATE leaves SET state='cancelled',decided_at=now() WHERE id=$1", n)
		s.audit(r, id, "cancelled", "leaves", itoa(n), nil)
		return err
	}); err != nil {
		return nil, err
	}
	s.changed("leaves", id.Company)
	when := dayText(a, b, whole, loc)
	s.later(func(ctx context.Context) {
		if user != id.User {
			s.tellPlan(ctx, id.Company, user, "Your leave "+when+" is cancelled")
		} else if was == "approved" {
			s.tellPeople(ctx, id.Company, s.planners(ctx, id.Company, id.User), "plan", name+" does not take the leave "+when, "Open the plan", "/shifts")
		}
	})
	s.Emit(id.Company, "leave.cancelled", M{"id": n, "user_id": user, "user": name, "starts_at": a, "ends_at": b})
	return M{"state": "cancelled"}, nil
}

// leaveList shows requests with what a planner needs to decide: who else is away, the shifts, and the days that are left.
func (s *Server) leaveList(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	loc := hours.Zone(s.zone(ctx, id.Company))
	year := int(atoi(r.URL.Query().Get("year")))
	if year < 2000 || year > 2200 {
		year = time.Now().In(loc).Year()
	}
	out := M{"year": year}
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		p, err := s.planSetup(ctx, tx, id.Company)
		if err != nil {
			return err
		}
		out["max_away"] = p.MaxAway
		const cols = `SELECT l.id,l.user_id,u.name AS person,k.name AS kind,l.kind_id,l.starts_at,l.ends_at,l.whole,l.days::float8 AS days,l.state,l.note,l.answer,l.created_at,l.decided_at,(SELECT name FROM users d WHERE d.id=l.decided_by) AS decided,
			(SELECT count(*) FROM shifts x WHERE x.user_id=l.user_id AND x.starts_at<l.ends_at AND x.ends_at>l.starts_at) AS shifts,
			(SELECT coalesce(json_agg(json_build_object('name',y.name,'starts_at',o.starts_at,'ends_at',o.ends_at,'state',o.state) ORDER BY o.starts_at),'[]') FROM leaves o JOIN users y ON y.id=o.user_id WHERE o.id<>l.id AND o.user_id<>l.user_id AND o.state IN ('approved','asked') AND o.starts_at<l.ends_at AND o.ends_at>l.starts_at) AS others
			FROM leaves l JOIN users u ON u.id=l.user_id LEFT JOIN leave_kinds k ON k.id=l.kind_id `
		if out["asked"], err = db.List(ctx, tx, cols+"WHERE l.state='asked' ORDER BY l.starts_at LIMIT 200"); err != nil {
			return
		}
		if out["coming"], err = db.List(ctx, tx, cols+"WHERE l.state='approved' AND l.ends_at>now() ORDER BY l.starts_at LIMIT 200"); err != nil {
			return
		}
		out["days"], err = leaveTotals(ctx, tx, 0, year, loc, p.WorkDays)
		return
	})
	return out, err
}

// leaveTotals counts used and planned days of each person (or one) for the kinds with a limit, and for all others.
func leaveTotals(ctx context.Context, tx pgx.Tx, user int64, year int, loc *time.Location, work []int) ([]M, error) {
	x, z := time.Date(year, 1, 1, 0, 0, 0, 0, loc), time.Date(year+1, 1, 1, 0, 0, 0, 0, loc)
	rows, err := tx.Query(ctx, `SELECT u.id,u.name,k.id,k.name,k.days_year::float8,coalesce(greatest(l.starts_at,$2),now()),coalesce(least(l.ends_at,$3),now()),coalesce(l.whole,true),coalesce(l.state,'') FROM users u CROSS JOIN leave_kinds k
		LEFT JOIN leaves l ON l.user_id=u.id AND l.kind_id=k.id AND l.state IN ('asked','approved') AND l.starts_at<$3 AND l.ends_at>$2 WHERE u.status='active' AND u.client_id IS NULL AND ($1=0 OR u.id=$1) AND (k.active OR l.id IS NOT NULL) ORDER BY u.name,u.id,k.id`, user, x, z)
	if err != nil {
		return nil, err
	}
	out := []M{}
	var u, k int64
	var name, kind, state string
	var most float64
	var a, b time.Time
	var whole bool
	var last [2]int64
	_, err = pgx.ForEachRow(rows, []any{&u, &name, &k, &kind, &most, &a, &b, &whole, &state}, func() error {
		if last != [2]int64{u, k} {
			last = [2]int64{u, k}
			out = append(out, M{"user_id": u, "person": name, "kind_id": k, "kind": kind, "most": most, "used": 0.0, "asked": 0.0})
		}
		if state != "" {
			key := map[bool]string{true: "used", false: "asked"}[state == "approved"]
			m := out[len(out)-1]
			m[key] = m[key].(float64) + leaveDays(a, b, whole, loc, work)
		}
		return nil
	})
	return out, err
}

// ── what people see and arrange themselves ──

func (s *Server) myPlan(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	loc := hours.Zone(s.zone(ctx, id.Company))
	now := time.Now().In(loc)
	from := time.Date(now.Year(), now.Month(), now.Day()-(int(now.Weekday())+6)%7, 0, 0, 0, 0, loc)
	if v, err := time.ParseInLocation("2006-01-02", r.URL.Query().Get("from"), loc); err == nil {
		from = v
	}
	to := from.AddDate(0, 0, 42)
	out := M{"from": from.Format("2006-01-02")}
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		p, err := s.planSetup(ctx, tx, id.Company)
		if err != nil {
			return err
		}
		out["swap_check"] = p.SwapCheck
		if out["shifts"], err = planShifts(ctx, tx, "NOT t.draft AND t.user_id=$3 AND t.starts_at<$2 AND t.ends_at>$1", from, to, id.User); err != nil {
			return
		}
		if out["open"], err = planShifts(ctx, tx, `NOT t.draft AND t.user_id IS NULL AND t.starts_at>now() AND t.starts_at<$1 AND NOT EXISTS (SELECT 1 FROM shift_swaps w WHERE w.shift_id=t.id AND w.state='taken')
			AND NOT EXISTS (SELECT 1 FROM shifts o WHERE o.user_id=$2 AND NOT o.draft AND o.starts_at<t.ends_at AND o.ends_at>t.starts_at) AND NOT EXISTS (SELECT 1 FROM leaves l WHERE l.user_id=$2 AND l.state='approved' AND l.starts_at<t.ends_at AND l.ends_at>t.starts_at)`, to, id.User); err != nil {
			return
		}
		const swap = `SELECT w.id,w.shift_id,w.state,w.note,w.answer,w.from_user,(SELECT name FROM users u WHERE u.id=w.from_user) AS from_name,w.to_user,(SELECT name FROM users u WHERE u.id=w.to_user) AS to_name,w.taker,(SELECT name FROM users u WHERE u.id=w.taker) AS taker_name,x.starts_at,x.ends_at,b.starts_at AS back_starts,b.ends_at AS back_ends,w.at,w.done_at FROM shift_swaps w JOIN shifts x ON x.id=w.shift_id LEFT JOIN shifts b ON b.id=w.back_id `
		if out["offers"], err = db.List(ctx, tx, swap+`WHERE w.state='open' AND x.starts_at>now() AND w.from_user IS DISTINCT FROM $1 AND (w.to_user=$1 OR w.to_user IS NULL) AND NOT EXISTS (SELECT 1 FROM leaves l WHERE l.user_id=$1 AND l.state='approved' AND l.starts_at<x.ends_at AND l.ends_at>x.starts_at)
			AND NOT EXISTS (SELECT 1 FROM shifts o WHERE o.user_id=$1 AND o.id IS DISTINCT FROM w.back_id AND NOT o.draft AND o.starts_at<x.ends_at AND o.ends_at>x.starts_at) ORDER BY x.starts_at LIMIT 50`, id.User); err != nil {
			return
		}
		if out["mine"], err = db.List(ctx, tx, swap+"WHERE (w.from_user=$1 OR w.taker=$1) AND (w.state IN ('open','taken') OR w.done_at>now()-interval '7 days') AND w.state<>'cancelled' ORDER BY x.starts_at LIMIT 50", id.User); err != nil {
			return
		}
		if out["leaves"], err = db.List(ctx, tx, "SELECT l.id,k.name AS kind,l.starts_at,l.ends_at,l.whole,l.days::float8 AS days,l.state,l.note,l.answer,(SELECT name FROM users d WHERE d.id=l.decided_by) AS decided FROM leaves l LEFT JOIN leave_kinds k ON k.id=l.kind_id WHERE l.user_id=$1 AND (l.ends_at>$2 OR l.created_at>now()-interval '30 days') AND NOT (l.state='cancelled' AND l.decided_at<now()-interval '7 days') ORDER BY l.starts_at", id.User, from); err != nil {
			return
		}
		if out["days"], err = leaveTotals(ctx, tx, id.User, now.Year(), loc, p.WorkDays); err != nil {
			return
		}
		if out["kinds"], err = db.List(ctx, tx, "SELECT id,name,ask,notice_days,days_year::float8 AS days_year FROM leave_kinds WHERE active ORDER BY id"); err != nil {
			return
		}
		// Colleagues with whom a shift can be swapped: name, and their shifts in the next weeks.
		out["colleagues"], err = db.List(ctx, tx, `SELECT u.id,u.name,coalesce((SELECT json_agg(json_build_object('id',x.id,'starts_at',x.starts_at,'ends_at',x.ends_at) ORDER BY x.starts_at) FROM shifts x WHERE x.user_id=u.id AND NOT x.draft AND x.starts_at>now() AND x.starts_at<$2),'[]') AS shifts
			FROM users u WHERE u.id<>$1 AND u.status='active' AND u.client_id IS NULL AND EXISTS (SELECT 1 FROM shifts x WHERE x.user_id=u.id AND NOT x.draft AND x.starts_at>now()-interval '30 days') ORDER BY u.name`, id.User, to)
		return
	})
	return out, err
}

// swapOffer gives a shift away: to anybody, or to a colleague, also for one of theirs. A planner decides when the company wants that.
func (s *Server) swapOffer(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		To   int64 `json:"to_user"`
		Back int64 `json:"back_id"`
		Note string
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	loc := hours.Zone(s.zone(ctx, id.Company))
	var a, b time.Time
	tell := []int64{}
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT starts_at,ends_at FROM shifts WHERE id=$1 AND user_id=$2 AND NOT draft FOR UPDATE", n, id.User).Scan(&a, &b); db.NotFound(err) {
			return notFound()
		} else if err != nil {
			return err
		}
		if !a.After(time.Now()) {
			return conflict("This shift has begun already.")
		}
		if in.Back != 0 {
			var x, y time.Time
			if err := tx.QueryRow(ctx, "SELECT user_id,starts_at,ends_at FROM shifts WHERE id=$1 AND NOT draft AND user_id IS NOT NULL AND user_id<>$2 AND starts_at>now()", in.Back, id.User).Scan(&in.To, &x, &y); db.NotFound(err) {
				return badField("back_id", "Choose a shift of a colleague.")
			} else if err != nil {
				return err
			}
			if err := free(ctx, tx, id.User, x, y, n); err != nil {
				return err
			}
		}
		if in.To != 0 {
			if in.To == id.User {
				return badField("to_user", "Choose a colleague.")
			}
			var ok bool
			if tx.QueryRow(ctx, "SELECT true FROM users WHERE id=$1 AND status='active' AND client_id IS NULL", in.To).Scan(&ok); !ok {
				return badField("to_user", "Choose a colleague.")
			}
			if err := free(ctx, tx, in.To, a, b, in.Back); err != nil {
				return err
			}
			tell = append(tell, in.To)
		}
		if _, err := tx.Exec(ctx, "INSERT INTO shift_swaps(company_id,shift_id,from_user,to_user,back_id,note) VALUES($1,$2,$3,nullif($4::bigint,0),nullif($5::bigint,0),$6)", id.Company, n, id.User, in.To, in.Back, cutRunes(strings.TrimSpace(in.Note), 500)); err != nil {
			if dup(err) {
				return conflict("This shift is offered already.")
			}
			return err
		}
		if in.To != 0 {
			return nil
		}
		rows, err := tx.Query(ctx, `SELECT DISTINCT u.id FROM users u JOIN shifts x ON x.user_id=u.id AND x.starts_at>now()-interval '30 days' WHERE u.id<>$1 AND u.status='active' AND NOT EXISTS (SELECT 1 FROM shifts o WHERE o.user_id=u.id AND o.starts_at<$3 AND o.ends_at>$2) AND NOT EXISTS (SELECT 1 FROM leaves l WHERE l.user_id=u.id AND l.state='approved' AND l.starts_at<$3 AND l.ends_at>$2)`, id.User, a, b)
		if err != nil {
			return err
		}
		tell, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		return err
	}); err != nil {
		return nil, err
	}
	s.changed("plan", id.Company)
	text := id.Name + map[bool]string{true: " wants to swap a shift with you: ", false: " gives a shift away: "}[in.Back != 0] + spanText(a, b, loc)
	s.later(func(ctx context.Context) {
		s.tellPeople(ctx, id.Company, tell, "plan", text, "Look at it", "/my-schedule")
	})
	return M{"ok": true}, nil
}

// shiftTake: somebody wants a shift that nobody has.
func (s *Server) shiftTake(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var swap int64
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		var ok bool
		if err := tx.QueryRow(r.Context(), "SELECT true FROM shifts WHERE id=$1 AND user_id IS NULL AND NOT draft AND starts_at>now() FOR UPDATE", n).Scan(&ok); db.NotFound(err) {
			return conflict("Somebody else has this shift now.")
		} else if err != nil {
			return err
		}
		err := tx.QueryRow(r.Context(), "INSERT INTO shift_swaps(company_id,shift_id) VALUES($1,$2) RETURNING id", id.Company, n).Scan(&swap)
		if dup(err) {
			return conflict("Somebody else asked for this shift already.")
		}
		return err
	}); err != nil {
		return nil, err
	}
	out, err := s.swapAccept(r, id, swap)
	if err != nil {
		s.DB.Sys.Exec(r.Context(), "DELETE FROM shift_swaps WHERE id=$1 AND state='open'", swap)
	}
	return out, err
}

func (s *Server) swapAccept(r *http.Request, id *Ident, n int64) (any, error) {
	ctx := r.Context()
	loc := hours.Zone(s.zone(ctx, id.Company))
	state := "done"
	var from *int64
	var a, b time.Time
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		p, err := s.planSetup(ctx, tx, id.Company)
		if err != nil {
			return err
		}
		var shift int64
		var to, back *int64
		if err = tx.QueryRow(ctx, "SELECT w.shift_id,w.from_user,w.to_user,w.back_id,x.starts_at,x.ends_at FROM shift_swaps w JOIN shifts x ON x.id=w.shift_id WHERE w.id=$1 AND w.state='open' FOR UPDATE", n).Scan(&shift, &from, &to, &back, &a, &b); db.NotFound(err) {
			return conflict("This offer is over.")
		} else if err != nil {
			return err
		}
		if from != nil && *from == id.User || to != nil && *to != id.User {
			return forbidden()
		}
		if !a.After(time.Now()) {
			return conflict("This shift has begun already.")
		}
		except := int64(0)
		if back != nil {
			except = *back
		}
		if err = free(ctx, tx, id.User, a, b, except); err != nil {
			return err
		}
		if p.SwapCheck && !id.Can("plan.edit") {
			state = "taken"
			_, err = tx.Exec(ctx, "UPDATE shift_swaps SET state='taken',taker=$2 WHERE id=$1", n, id.User)
			return err
		}
		if _, err = tx.Exec(ctx, "UPDATE shift_swaps SET taker=$2 WHERE id=$1", n, id.User); err != nil {
			return err
		}
		return swapDo(ctx, tx, n, id.User)
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "took", "shift_swaps", itoa(n), M{"state": state})
	s.changed("plan", id.Company)
	when := spanText(a, b, loc)
	s.later(func(ctx context.Context) {
		if state == "taken" {
			s.tellPeople(ctx, id.Company, s.planners(ctx, id.Company, id.User), "plan", id.Name+" wants to take a shift: "+when, "Decide", "/leave")
		} else if from != nil {
			s.tellPlan(ctx, id.Company, *from, id.Name+" takes your shift: "+when)
		}
	})
	return M{"state": state}, nil
}

// swapDo gives the shifts to their new people, when that is still possible.
func swapDo(ctx context.Context, tx pgx.Tx, n, by int64) error {
	var shift, taker int64
	var from, back *int64
	var a, b time.Time
	if err := tx.QueryRow(ctx, "SELECT w.shift_id,w.from_user,w.back_id,w.taker,x.starts_at,x.ends_at FROM shift_swaps w JOIN shifts x ON x.id=w.shift_id WHERE w.id=$1 AND x.user_id IS NOT DISTINCT FROM w.from_user FOR UPDATE", n).Scan(&shift, &from, &back, &taker, &a, &b); db.NotFound(err) {
		return conflict("The shift belongs to somebody else now.")
	} else if err != nil {
		return err
	}
	except := int64(0)
	if back != nil {
		except = *back
		var x, y time.Time
		if err := tx.QueryRow(ctx, "SELECT starts_at,ends_at FROM shifts WHERE id=$1 AND user_id=$2 FOR UPDATE", *back, taker).Scan(&x, &y); db.NotFound(err) {
			return conflict("The other shift belongs to somebody else now.")
		} else if err != nil {
			return err
		}
		if err := free(ctx, tx, *from, x, y, shift); err != nil {
			return err
		}
	}
	if err := free(ctx, tx, taker, a, b, except); err != nil {
		return err
	}
	if back != nil {
		if _, err := tx.Exec(ctx, "UPDATE shifts SET user_id=$2 WHERE id=$1", *back, *from); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, "UPDATE shifts SET user_id=$2,reminded_at=NULL WHERE id=$1", shift, taker); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "UPDATE shift_swaps SET state='done',decided_by=$2,done_at=now() WHERE id=$1", n, by)
	return err
}

// swapList is for planners: what waits for them.
func (s *Server) swapList(r *http.Request, id *Ident) (any, error) {
	var out any
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out, err = db.List(r.Context(), tx, `SELECT w.id,w.state,w.note,w.at,(SELECT name FROM users u WHERE u.id=w.from_user) AS from_name,(SELECT name FROM users u WHERE u.id=w.to_user) AS to_name,(SELECT name FROM users u WHERE u.id=w.taker) AS taker_name,x.starts_at,x.ends_at,b.starts_at AS back_starts,b.ends_at AS back_ends
			FROM shift_swaps w JOIN shifts x ON x.id=w.shift_id LEFT JOIN shifts b ON b.id=w.back_id WHERE w.state IN ('open','taken') AND x.starts_at>now() ORDER BY w.state DESC,x.starts_at LIMIT 200`)
		return
	})
	return M{"rows": out}, err
}

func (s *Server) swapAnswer(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		OK   bool `json:"ok"`
		Text string
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	loc := hours.Zone(s.zone(ctx, id.Company))
	var from *int64
	var taker int64
	var a, b time.Time
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT w.from_user,w.taker,x.starts_at,x.ends_at FROM shift_swaps w JOIN shifts x ON x.id=w.shift_id WHERE w.id=$1 AND w.state='taken' FOR UPDATE", n).Scan(&from, &taker, &a, &b); db.NotFound(err) {
			return conflict("Somebody decided this already, or it was taken back.")
		} else if err != nil {
			return err
		}
		s.audit(r, id, map[bool]string{true: "approved", false: "denied"}[in.OK], "shift_swaps", itoa(n), nil)
		if in.OK {
			return swapDo(ctx, tx, n, id.User)
		}
		_, err := tx.Exec(ctx, "UPDATE shift_swaps SET state='denied',answer=$3,decided_by=$2,done_at=now() WHERE id=$1", n, id.User, cutRunes(strings.TrimSpace(in.Text), 500))
		return err
	}); err != nil {
		return nil, err
	}
	s.changed("plan", id.Company)
	when := spanText(a, b, loc)
	s.later(func(ctx context.Context) {
		if in.OK {
			s.tellPlan(ctx, id.Company, taker, "The shift is yours: "+when)
			if from != nil {
				s.tellPlan(ctx, id.Company, *from, "Your shift goes to a colleague: "+when)
			}
			return
		}
		l := []int64{taker}
		if from != nil {
			l = append(l, *from)
		}
		s.tellPeople(ctx, id.Company, l, "plan", "This shift stays as it was: "+when, "Open your schedule", "/my-schedule")
	})
	return M{"ok": true}, nil
}

func (s *Server) swapCancel(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		// The one who offered takes it back; the one who took it, or was asked, says no.
		t, err := tx.Exec(r.Context(), `UPDATE shift_swaps SET state=CASE WHEN from_user IS NOT NULL AND from_user<>$2 AND to_user IS NULL AND NOT $3 THEN 'open' ELSE 'cancelled' END,taker=NULL,done_at=now() WHERE id=$1 AND state IN ('open','taken') AND ($3 OR from_user=$2 OR taker=$2 OR to_user=$2)`, n, id.User, id.Can("plan.edit"))
		if err == nil && t.RowsAffected() == 0 {
			return notFound()
		}
		return err
	})
	s.changed("plan", id.Company)
	return M{"ok": true}, err
}

func (s *Server) planRoutes() {
	h := s.handle
	h("GET /api/planning", "users.view", s.plan)
	h("GET /api/planning/now", "users.view", s.planNow)
	h("POST /api/planning/suggest", "plan.edit", s.planSuggest)
	h("POST /api/planning/copy", "plan.edit", s.planCopy)
	h("POST /api/planning/publish", "plan.edit", s.planDrafts(true))
	h("POST /api/planning/clear", "plan.edit", s.planDrafts(false))
	h("GET /api/planning/setup", "plan.edit", func(r *http.Request, id *Ident) (any, error) { return s.planSetup(r.Context(), s.DB.Sys, id.Company) })
	h("PUT /api/planning/setup", "plan.edit", s.planSetupSet)
	h("GET /api/my-plan", "", s.myPlan)
	h("POST /api/leaves", "", s.leaveAdd)
	h("GET /api/leaves", "plan.edit", s.leaveList)
	h("POST /api/leaves/{id}/answer", "plan.edit", s.leaveAnswer)
	h("POST /api/leaves/{id}/cancel", "", s.leaveCancel)
	h("POST /api/shifts/{id}/offer", "", s.swapOffer)
	h("POST /api/shifts/{id}/take", "", s.shiftTake)
	h("GET /api/swaps", "plan.edit", s.swapList)
	h("POST /api/swaps/{id}/accept", "", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.swapAccept(r, id, n)
	})
	h("POST /api/swaps/{id}/answer", "plan.edit", s.swapAnswer)
	h("POST /api/swaps/{id}/cancel", "", s.swapCancel)
}

// planTick reminds people of their shifts and closes offers whose shift has begun.
func (s *Server) planTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "UPDATE shifts x SET reminded_at=now() FROM plan_setup p,companies c WHERE p.company_id=x.company_id AND c.id=x.company_id AND c.status IN ('active','trial') AND p.remind_min>0 AND NOT x.draft AND x.user_id IS NOT NULL AND x.reminded_at IS NULL AND x.starts_at>now() AND x.starts_at<=now()+p.remind_min*interval '1 minute' RETURNING x.company_id,x.user_id,x.starts_at,x.ends_at,c.timezone")
	if err != nil {
		slog.Error("planning", "err", err)
		return
	}
	type due struct {
		Company, User int64
		A, B          time.Time
		Zone          string
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[due])
	if err != nil {
		slog.Error("planning", "err", err)
	}
	for _, d := range l {
		s.tellPlan(ctx, d.Company, d.User, "Your shift: "+spanText(d.A, d.B, hours.Zone(d.Zone)))
	}
	if _, err = s.DB.Sys.Exec(ctx, "UPDATE shift_swaps w SET state='cancelled',done_at=now() FROM shifts x WHERE x.id=w.shift_id AND w.state IN ('open','taken') AND x.starts_at<now()"); err != nil {
		slog.Error("planning", "err", err)
	}
}
