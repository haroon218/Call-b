package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/worktime"
	"github.com/jackc/pgx/v5"
)

// The time clock: people clock in and out, by hand, with their phone or through the API. Somebody corrects and approves the weeks.

type clockSetup struct {
	On         bool   `json:"active"`
	PhoneOn    bool   `json:"phone_on"`
	PhoneGap   int    `json:"phone_gap"`
	Link       bool   `json:"link_phone"`
	Must       bool   `json:"must"`
	Office     bool   `json:"office_only"`
	Early      int    `json:"early_min"`
	Remind     int    `json:"remind_min"`
	MaxHours   int    `json:"max_hours"`
	FixDays    int    `json:"fix_days"`
	First      int    `json:"first_day"`
	Round      int    `json:"round"`
	RoundHow   string `json:"round_how"`
	RestAfter  int    `json:"rest_after"`
	Rest       int    `json:"rest"`
	Day        int    `json:"day_min"`
	Double     int    `json:"double_min"`
	Week       int    `json:"week_min"`
	DayRate    int    `json:"day_rate"`
	DoubleRate int    `json:"double_rate"`
	WeekRate   int    `json:"week_rate"`
	NightFrom  int    `json:"night_from"`
	NightTo    int    `json:"night_to"`
	NightExtra int    `json:"night_extra"`
	FreeExtra  int    `json:"free_extra"`
	TellOver   bool   `json:"tell_over"`
}

const clockCols = "active,phone_on,phone_gap,link_phone,must,office_only,early_min,remind_min,max_hours,fix_days,first_day,round,round_how,rest_after,rest,day_min,double_min,week_min,day_rate,double_rate,week_rate,night_from,night_to,night_extra,free_extra,tell_over"

func (c *clockSetup) vals() []any {
	return []any{&c.On, &c.PhoneOn, &c.PhoneGap, &c.Link, &c.Must, &c.Office, &c.Early, &c.Remind, &c.MaxHours, &c.FixDays, &c.First, &c.Round, &c.RoundHow, &c.RestAfter, &c.Rest, &c.Day, &c.Double, &c.Week, &c.DayRate, &c.DoubleRate, &c.WeekRate, &c.NightFrom, &c.NightTo, &c.NightExtra, &c.FreeExtra, &c.TellOver}
}

func (c *clockSetup) rules() worktime.Rules {
	return worktime.Rules{Round: c.Round, How: c.RoundHow, RestAfter: c.RestAfter, Rest: c.Rest, Day: c.Day, Double: c.Double, Week: c.Week, DayRate: c.DayRate, DoubleRate: c.DoubleRate, WeekRate: c.WeekRate, NightFrom: c.NightFrom, NightTo: c.NightTo, NightExtra: c.NightExtra, FreeExtra: c.FreeExtra}
}

func (s *Server) clockSetup(ctx context.Context, q db.Querier, company int64) (c clockSetup, err error) {
	c = clockSetup{PhoneGap: 15, Link: true, Remind: 10, MaxHours: 14, FixDays: 14, First: 1, RoundHow: "near", Day: 480, Week: 2400, DayRate: 150, DoubleRate: 200, WeekRate: 150, NightFrom: 1320, NightTo: 360, TellOver: true}
	if err = q.QueryRow(ctx, "SELECT "+clockCols+" FROM clock_setup WHERE company_id=$1", company).Scan(c.vals()...); db.NotFound(err) {
		err = nil
	}
	return
}

var errNoClock = conflict("Your company does not use the time clock.")

func (s *Server) clockSetupGet(r *http.Request, id *Ident) (any, error) {
	c, err := s.clockSetup(r.Context(), s.DB.Sys, id.Company)
	return M{"setup": c, "nets": id.rule != nil && len(id.rule.ranges) > 0, "phones": id.moduleOn("calls|dialer"), "currency": s.span(r, id).cur}, err
}

func (s *Server) clockSetupSet(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	c, err := s.clockSetup(ctx, s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	was := c.On
	if err = body(r, &c); err != nil {
		return nil, err
	}
	for _, x := range []struct {
		f, l       string
		v, lo, top int
	}{{"phone_gap", "The minutes offline", c.PhoneGap, 1, 240}, {"early_min", "The minutes before a shift", c.Early, 0, 240}, {"remind_min", "The minutes after the start", c.Remind, 0, 240}, {"max_hours", "The longest time at work", c.MaxHours, 4, 24},
		{"fix_days", "The days for corrections", c.FixDays, 0, 90}, {"first_day", "The first day of the week", c.First, 1, 7}, {"rest_after", "The time until a break is needed", c.RestAfter, 0, 1440}, {"rest", "The shortest break", c.Rest, 0, 240},
		{"day_min", "The normal time in a day", c.Day, 0, 1440}, {"double_min", "The second step", c.Double, 0, 1440}, {"week_min", "The normal time in a week", c.Week, 0, 10080}, {"day_rate", "The rate", c.DayRate, 100, 500}, {"double_rate", "The rate", c.DoubleRate, 100, 500}, {"week_rate", "The rate", c.WeekRate, 100, 500},
		{"night_from", "The start of the night", c.NightFrom, 0, 1439}, {"night_to", "The end of the night", c.NightTo, 0, 1439}, {"night_extra", "The extra pay", c.NightExtra, 0, 300}, {"free_extra", "The extra pay", c.FreeExtra, 0, 300}} {
		if x.v < x.lo || x.v > x.top {
			return nil, badField(x.f, fmt.Sprintf("%s must be between %d and %d.", x.l, x.lo, x.top))
		}
	}
	switch {
	case !slices.Contains([]int{0, 5, 6, 10, 15, 30}, c.Round):
		return nil, badField("round", "Choose one of the steps.")
	case !slices.Contains([]string{"near", "person", "company"}, c.RoundHow):
		return nil, badField("round_how", "Choose how to round.")
	case c.Double > 0 && (c.Day == 0 || c.Double <= c.Day):
		return nil, badField("double_min", "The second step begins after the first one.")
	case (c.Rest > 0) != (c.RestAfter > 0):
		return nil, badField("rest", "Say both: after how much work, and how long the break is.")
	case c.Office && (id.rule == nil || len(id.rule.ranges) == 0):
		return nil, badField("office_only", "Add the network of your office first, under Settings, Sign-in rules.")
	}
	l := c.vals()
	args, marks, sets := []any{id.Company}, []string{"$1"}, []string{}
	for i, k := range strings.Split(clockCols, ",") {
		args, marks, sets = append(args, l[i]), append(marks, "$"+strconv.Itoa(i+2)), append(sets, k+"=excluded."+k)
	}
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "INSERT INTO clock_setup(company_id,"+clockCols+") VALUES("+strings.Join(marks, ",")+") ON CONFLICT (company_id) DO UPDATE SET "+strings.Join(sets, ","), args...)
		return err
	}); err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "clock_setup", "", M{"active": c.On})
	if was != c.On {
		s.Hub.ToPerm(id.Company, "", "account", M{}) // the sidebar and the button at the top
	}
	s.changed("clock", id.Company)
	return s.clockSetupGet(r, id)
}

// ── one person ──

// clocker is what the clock needs to know about a person.
type clocker struct {
	User, Company int64
	Name, Email   string
	Clocks        bool
	Entry         *int64 // the open one
	From          *time.Time
	Break         *int64
}

func clockerOf(ctx context.Context, q db.Querier, company, user int64) (c clocker, err error) {
	err = q.QueryRow(ctx, `SELECT u.id,u.company_id,u.name,u.email,coalesce(p.clocks,true),e.id,e.starts_at,b.id FROM users u LEFT JOIN clock_people p ON p.user_id=u.id
		LEFT JOIN clock_entries e ON e.user_id=u.id AND e.ends_at IS NULL LEFT JOIN clock_breaks b ON b.entry_id=e.id AND b.ends_at IS NULL WHERE u.id=$1 AND u.company_id=$2 AND u.client_id IS NULL AND u.status='active'`, user, company).
		Scan(&c.User, &c.Company, &c.Name, &c.Email, &c.Clocks, &c.Entry, &c.From, &c.Break)
	if db.NotFound(err) {
		err = notFound()
	}
	return
}

// clockLock lets only one request at a time change the hours of a person.
func clockLock(ctx context.Context, tx pgx.Tx, user int64) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(75,$1::int)", user)
	return err
}

type clockDo struct {
	Do     string `json:"do"` // in, out, break or back
	Reason int64  `json:"reason_id"`
	Note   string `json:"note"`
	at     time.Time
	way    string // button or api
	ip     string
}

var clockWay = map[string]string{"in": "clock.in", "out": "clock.out", "break": "clock.break", "back": "clock.back"}

// clockAct does what somebody pressed.
func (s *Server) clockAct(ctx context.Context, company, user int64, d clockDo) (out M, err error) {
	c, err := s.clockSetup(ctx, s.DB.Sys, company)
	if err != nil {
		return nil, err
	}
	if !c.On {
		return nil, errNoClock
	}
	if clockWay[d.Do] == "" {
		return nil, bad("Say in, out, break or back.")
	}
	var p clocker
	reason, secs := "", int64(0)
	if err = s.DB.Tenant(ctx, company, func(tx pgx.Tx) error {
		if err := clockLock(ctx, tx, user); err != nil {
			return err
		}
		if p, err = clockerOf(ctx, tx, company, user); err != nil {
			return err
		}
		if !p.Clocks {
			return conflict("Working hours are not counted for " + p.Name + ".")
		}
		if d.Do != "in" && p.Entry == nil {
			return conflict("You are not clocked in.")
		}
		if d.Do != "in" && d.at.Before(*p.From) {
			return bad("This is before the start.")
		}
		switch d.Do {
		case "in":
			if p.Entry != nil {
				return conflict("You are clocked in already.")
			}
			loc := hours.Zone(s.zone(ctx, company))
			if c.Early > 0 {
				var a time.Time
				err := tx.QueryRow(ctx, "SELECT starts_at FROM shifts x WHERE user_id=$1 AND NOT draft AND ends_at>$2 AND starts_at<$2::timestamptz+interval '14 hours' ORDER BY starts_at LIMIT 1", user, d.at).Scan(&a)
				if err == nil && a.Add(-time.Duration(c.Early)*time.Minute).After(d.at) {
					return conflict("Your shift starts at " + a.In(loc).Format("15:04") + ". You can clock in from " + a.Add(-time.Duration(c.Early)*time.Minute).In(loc).Format("15:04") + ".")
				} else if err != nil && !db.NotFound(err) {
					return err
				}
			}
			if err := clockFree(ctx, tx, user, 0, d.at, d.at.Add(time.Second)); err != nil {
				return err
			}
			if err := clockUnlocked(ctx, tx, &c, loc, user, d.at); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "INSERT INTO clock_entries(company_id,user_id,starts_at,came,ip,note) VALUES($1,$2,$3,$4,$5,$6)", company, user, d.at, d.way, d.ip, cutRunes(strings.TrimSpace(d.Note), 300))
			return err
		case "break":
			if p.Break != nil {
				return conflict("Your break has begun already.")
			}
			name, paid, most := "Break", false, 0
			if d.Reason != 0 {
				if err := tx.QueryRow(ctx, "SELECT name,paid,CASE WHEN paid THEN max_minutes ELSE 0 END FROM break_reasons WHERE id=$1", d.Reason).Scan(&name, &paid, &most); db.NotFound(err) {
					return badField("reason_id", "This break does not exist anymore.")
				} else if err != nil {
					return err
				}
			}
			reason = name
			_, err := tx.Exec(ctx, "INSERT INTO clock_breaks(company_id,entry_id,user_id,starts_at,name,paid,most) VALUES($1,$2,$3,$4,$5,$6,$7)", company, *p.Entry, user, d.at, name, paid, most)
			return err
		case "back":
			if p.Break == nil {
				return conflict("You are not on a break.")
			}
			_, err := tx.Exec(ctx, "UPDATE clock_breaks SET ends_at=greatest(starts_at,$2) WHERE id=$1", *p.Break, d.at)
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE clock_breaks SET ends_at=greatest(starts_at,$2) WHERE entry_id=$1 AND ends_at IS NULL", *p.Entry, d.at); err != nil {
			return err
		}
		return tx.QueryRow(ctx, "UPDATE clock_entries SET ends_at=$2,went=$3,note=CASE WHEN $4='' THEN note ELSE trim(note||' '||$4) END WHERE id=$1 RETURNING extract(epoch FROM ends_at-starts_at)::bigint", *p.Entry, d.at, d.way, cutRunes(strings.TrimSpace(d.Note), 300)).Scan(&secs)
	}); err != nil {
		return nil, err
	}
	if c.Link || c.PhoneOn && d.Do == "out" { // the phone follows
		var now string
		s.DB.Sys.QueryRow(ctx, "SELECT state FROM agent_state_log WHERE user_id=$1 AND ended_at IS NULL ORDER BY id DESC LIMIT 1", user).Scan(&now)
		if to := map[string]string{"out": "offline", "break": "break", "back": "available"}[d.Do]; to != "" && now != "" && now != "offline" && (d.Do != "back" || now == "break") {
			s.PBX.SetState(user, to, reason)
		}
	}
	ev := M{"user_id": user, "user": p.Name, "email": p.Email, "at": d.at.UTC().Format(time.RFC3339)}
	switch d.Do {
	case "out":
		ev["seconds"] = secs
	case "break":
		ev["reason"] = reason
	}
	if s.changed("clock", company); d.Do == "in" || d.Do == "out" {
		s.Emit(company, clockWay[d.Do], ev)
	}
	return ev, nil
}

// clockFree refuses time that overlaps with other work of the person.
func clockFree(ctx context.Context, q db.Querier, user, except int64, a, b time.Time) error {
	var x time.Time
	err := q.QueryRow(ctx, "SELECT starts_at FROM clock_entries WHERE user_id=$1 AND id<>$2 AND starts_at<$4 AND coalesce(ends_at,'infinity')>$3 LIMIT 1", user, except, a, b).Scan(&x)
	if db.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return badField("starts_at", "This overlaps with other working time of the same person.")
}

// clockUnlocked refuses changes in a week that was approved.
func clockUnlocked(ctx context.Context, q db.Querier, c *clockSetup, loc *time.Location, user int64, at time.Time) error {
	var done bool
	if q.QueryRow(ctx, "SELECT true FROM clock_weeks WHERE user_id=$1 AND week=$2::date AND state='approved'", user, worktime.Monday(at, c.First, loc).Format("2006-01-02")).Scan(&done); done {
		return conflict("This week is approved. It has to be opened again before anything changes.")
	}
	return nil
}

func (s *Server) clockPress(r *http.Request, id *Ident) (any, error) {
	var d clockDo
	if err := body(r, &d); err != nil {
		return nil, err
	}
	d.at, d.way, d.ip = time.Now(), "button", s.ip(r)
	if d.Do == "in" {
		c, err := s.clockSetup(r.Context(), s.DB.Sys, id.Company)
		if err != nil {
			return nil, err
		}
		if c.Office && (id.rule == nil || !inRanges(d.ip, id.rule.ranges)) {
			return nil, &Err{403, "network", "You can clock in only from the network of your office. Your address now is " + d.ip + ".", ""}
		}
	}
	if _, err := s.clockAct(r.Context(), id.Company, id.User, d); err != nil {
		return nil, err
	}
	return s.clockMine(r, id)
}

// clockMine is what the button at the top and the page show.
func (s *Server) clockMine(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	c, err := s.clockSetup(ctx, s.DB.Sys, id.Company)
	if err != nil || !c.On {
		return M{"on": false}, err
	}
	loc := hours.Zone(s.zone(ctx, id.Company))
	now := time.Now()
	out := M{"on": true, "must": c.Must, "phone_on": c.PhoneOn && id.moduleOn("calls|dialer"), "fix_days": c.FixDays, "first_day": c.First, "day_min": c.Day, "now": now}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		p, err := clockerOf(ctx, tx, id.Company, id.User)
		if err != nil {
			return err
		}
		out["clocks"] = p.Clocks
		if out["entry"], err = db.One(ctx, tx, `SELECT e.id,e.starts_at,e.came,(SELECT json_build_object('id',b.id,'name',b.name,'starts_at',b.starts_at,'paid',b.paid,'most',b.most) FROM clock_breaks b WHERE b.entry_id=e.id AND b.ends_at IS NULL) AS rest,
			(SELECT coalesce(sum(extract(epoch FROM coalesce(b.ends_at,now())-b.starts_at)),0)::int FROM clock_breaks b WHERE b.entry_id=e.id) AS rested FROM clock_entries e WHERE e.user_id=$1 AND e.ends_at IS NULL`, id.User); err != nil && !db.NotFound(err) {
			return err
		}
		if out["shift"], err = db.One(ctx, tx, "SELECT starts_at,ends_at FROM shifts WHERE user_id=$1 AND NOT draft AND ends_at>now() AND starts_at<now()+interval '16 hours' ORDER BY starts_at LIMIT 1", id.User); err != nil && !db.NotFound(err) {
			return err
		}
		if out["reasons"], err = db.List(ctx, tx, "SELECT id,name,paid,max_minutes FROM break_reasons ORDER BY id"); err != nil {
			return err
		}
		l, err := s.clockSheets(ctx, tx, id.Company, &c, loc, now, now, []int64{id.User})
		if err != nil {
			return err
		}
		if len(l) > 0 {
			out["week"], out["day"] = l[0].Sum, worktime.Sum{}
			for _, d := range l[0].Days {
				if d.Day == now.In(loc).Format("2006-01-02") {
					out["day"] = d.Sum
				}
			}
		}
		return nil
	})
	return out, err
}

// ── weeks ──

type sheet struct {
	User    int64          `json:"user_id"`
	Name    string         `json:"name"`
	Number  string         `json:"number"`
	Week    string         `json:"week"`
	Days    []worktime.Day `json:"days"`
	Sum     worktime.Sum   `json:"sum"`
	Target  int            `json:"target"`  // minutes of the week, from the contract
	Planned int            `json:"planned"` // minutes of shifts
	Away    float64        `json:"away"`    // days of leave
	State   string         `json:"state"`
	By      string         `json:"by"`
	Open    bool           `json:"open"`  // still at work
	Check   int            `json:"check"` // forgotten to clock out, not corrected
	Asks    int            `json:"asks"`
	Pay     float64        `json:"pay"`
	Hour    float64        `json:"hour_pay"`
	pays    map[string]float64
}

// clockSheets counts the weeks that touch the time from a to b, for everybody or for some people.
func (s *Server) clockSheets(ctx context.Context, q db.Querier, company int64, c *clockSetup, loc *time.Location, a, b time.Time, users []int64) (out []*sheet, err error) {
	if users == nil {
		users = []int64{}
	}
	first := worktime.Monday(a, c.First, loc)
	weeks, last := []string{}, first
	for ; !last.After(b); last = time.Date(last.Year(), last.Month(), last.Day()+7, 0, 0, 0, 0, loc) {
		weeks = append(weeks, last.Format("2006-01-02"))
	}
	free := map[string]bool{}
	rows, err := q.Query(ctx, "SELECT day::text FROM plan_days WHERE holiday AND company_id=$1 AND day>=$2::date AND day<=$3::date", company, weeks[0], last.Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	for _, d := range l {
		free[d] = true
	}
	at := map[string]*sheet{}
	rows, err = q.Query(ctx, `SELECT u.id,u.name,coalesce(p.number,''),coalesce(p.week_min,$5)::int,coalesce(p.hour_pay,0)::float8,w.week,coalesce(k.state,''),coalesce((SELECT name FROM users y WHERE y.id=k.decided_by),''),
		(SELECT coalesce(sum(extract(epoch FROM x.ends_at-x.starts_at)/60),0)::int FROM shifts x WHERE x.user_id=u.id AND NOT x.draft AND x.starts_at>=(w.week::date::timestamp AT TIME ZONE $4) AND x.starts_at<((w.week::date+7)::timestamp AT TIME ZONE $4)),
		(SELECT coalesce(sum(v.days),0)::float8 FROM leaves v WHERE v.user_id=u.id AND v.state='approved' AND v.starts_at>=(w.week::date::timestamp AT TIME ZONE $4) AND v.starts_at<((w.week::date+7)::timestamp AT TIME ZONE $4)),
		(SELECT count(*)::int FROM clock_asks a WHERE a.user_id=u.id AND a.state='asked' AND a.starts_at>=(w.week::date::timestamp AT TIME ZONE $4) AND a.starts_at<((w.week::date+7)::timestamp AT TIME ZONE $4))
		FROM users u CROSS JOIN unnest($2::text[]) w(week) LEFT JOIN clock_people p ON p.user_id=u.id LEFT JOIN clock_weeks k ON k.user_id=u.id AND k.week=w.week::date
		WHERE u.company_id=$1 AND u.client_id IS NULL AND (cardinality($3::bigint[])=0 OR u.id=ANY($3)) AND ((u.status='active' AND coalesce(p.clocks,true)) OR k.week IS NOT NULL OR EXISTS (SELECT 1 FROM clock_entries e WHERE e.user_id=u.id AND e.starts_at>=(w.week::date::timestamp AT TIME ZONE $4) AND e.starts_at<((w.week::date+7)::timestamp AT TIME ZONE $4)))
		ORDER BY u.name,u.id,w.week`, company, weeks, users, loc.String(), c.Week)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		x := &sheet{Days: []worktime.Day{}, pays: map[string]float64{}}
		if err = rows.Scan(&x.User, &x.Name, &x.Number, &x.Target, &x.Hour, &x.Week, &x.State, &x.By, &x.Planned, &x.Away, &x.Asks); err != nil {
			rows.Close()
			return nil, err
		}
		out, at[itoa(x.User)+x.Week] = append(out, x), x
	}
	if rows.Err() != nil {
		return nil, rows.Err()
	}
	rows, err = q.Query(ctx, `SELECT e.user_id,e.starts_at,coalesce(e.ends_at,greatest(now(),e.starts_at)),e.ends_at IS NULL,e.forgotten,coalesce((SELECT json_agg(json_build_object('From',b.starts_at,'To',coalesce(b.ends_at,e.ends_at,now()),'Paid',b.paid,'Most',b.most)) FROM clock_breaks b WHERE b.entry_id=e.id),'[]')
		FROM clock_entries e WHERE e.company_id=$1 AND e.starts_at>=$2 AND e.starts_at<$3 AND (cardinality($4::bigint[])=0 OR e.user_id=ANY($4))`, company, first, last, users)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	works := map[*sheet][]worktime.Work{}
	for rows.Next() {
		var u int64
		var w worktime.Work
		var open, check bool
		var raw []byte
		if err = rows.Scan(&u, &w.From, &w.To, &open, &check, &raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &w.Breaks); err != nil {
			return nil, err
		}
		x := at[itoa(u)+worktime.Monday(w.From, c.First, loc).Format("2006-01-02")]
		if x == nil {
			continue
		}
		if x.Open = x.Open || open; check {
			x.Check++
		}
		works[x] = append(works[x], w)
	}
	for x, l := range works {
		rules := c.rules()
		if rules.Week > 0 {
			rules.Week = x.Target
		}
		x.Days, x.Sum = rules.Weekly(l, loc, free)
		for _, d := range x.Days {
			x.pays[d.Day] = rules.Pay(d.Sum, x.Hour)
			x.Pay += x.pays[d.Day]
		}
		x.Pay = math.Round(x.Pay*100) / 100
	}
	return out, rows.Err()
}

// clockWeek shows one week of one person, with every line.
func (s *Server) clockWeek(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	c, err := s.clockSetup(ctx, s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	if !c.On {
		return nil, errNoClock
	}
	loc := hours.Zone(s.zone(ctx, id.Company))
	at, user := time.Now(), id.User
	if v, err := time.ParseInLocation("2006-01-02", r.URL.Query().Get("day"), loc); err == nil {
		at = v
	}
	if u := atoi(r.URL.Query().Get("user")); u != 0 && u != id.User {
		if !id.Can("time.edit") {
			return nil, forbidden()
		}
		user = u
	}
	a := worktime.Monday(at, c.First, loc)
	b := time.Date(a.Year(), a.Month(), a.Day()+7, 0, 0, 0, 0, loc)
	out := M{"from": a.Format("2006-01-02"), "ends": b, "fix_days": c.FixDays}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		l, err := s.clockSheets(ctx, tx, id.Company, &c, loc, a, a, []int64{user})
		if err != nil {
			return err
		}
		if len(l) == 0 {
			if user == id.User {
				return conflict("You do not have to clock in, so there are no hours here.")
			}
			return notFound()
		}
		if !id.Can("time.setup") {
			l[0].Pay, l[0].Hour = 0, 0
		}
		out["sheet"] = l[0]
		if out["entries"], err = db.List(ctx, tx, `SELECT e.id,e.starts_at,e.ends_at,e.came,e.went,e.note,e.forgotten,e.changed_at,(SELECT name FROM users u WHERE u.id=e.changed_by) AS changed_by,
			(SELECT coalesce(json_agg(json_build_object('id',b.id,'name',b.name,'starts_at',b.starts_at,'ends_at',b.ends_at,'paid',b.paid) ORDER BY b.starts_at),'[]') FROM clock_breaks b WHERE b.entry_id=e.id) AS breaks FROM clock_entries e WHERE e.user_id=$1 AND e.starts_at>=$2 AND e.starts_at<$3 ORDER BY e.starts_at`, user, a, b); err != nil {
			return err
		}
		if out["asks"], err = db.List(ctx, tx, "SELECT id,entry_id,starts_at,ends_at,breaks,remove,note,state,answer,created_at FROM clock_asks WHERE user_id=$1 AND starts_at>=$2 AND starts_at<$3 AND state<>'cancelled' ORDER BY id DESC", user, a, b); err != nil {
			return err
		}
		if out["shifts"], err = db.List(ctx, tx, "SELECT id,starts_at,ends_at FROM shifts WHERE user_id=$1 AND NOT draft AND starts_at>=$2 AND starts_at<$3 ORDER BY starts_at", user, a, b); err != nil {
			return err
		}
		out["reasons"], err = db.List(ctx, tx, "SELECT id,name,paid,max_minutes FROM break_reasons ORDER BY id")
		return err
	})
	return out, err
}

// ── corrections ──

type clockBreak struct {
	From   time.Time `json:"starts_at"`
	To     time.Time `json:"ends_at"`
	Name   string    `json:"name"`
	Paid   bool      `json:"paid"`
	Reason int64     `json:"reason_id,omitempty"`
}

type clockIn struct {
	Entry  int64        `json:"entry_id"`
	User   int64        `json:"user_id"`
	From   time.Time    `json:"starts_at"`
	To     time.Time    `json:"ends_at"`
	Breaks []clockBreak `json:"breaks"`
	Remove bool         `json:"remove"`
	Note   string       `json:"note"`
}

func (in *clockIn) check() error {
	in.From, in.To, in.Note = in.From.Truncate(time.Minute), in.To.Truncate(time.Minute), cutRunes(strings.TrimSpace(in.Note), 500)
	if in.Remove {
		return nil
	}
	switch {
	case in.From.IsZero():
		return badField("starts_at", "Say when the work began.")
	case in.To.IsZero() || !in.To.After(in.From):
		return badField("ends_at", "The end must be after the start.")
	case in.To.Sub(in.From) > 24*time.Hour:
		return badField("ends_at", "One stay at work is at most 24 hours long.")
	case in.To.After(time.Now().Add(time.Minute)):
		return badField("ends_at", "This time has not come yet.")
	case len(in.Breaks) > 20:
		return badField("breaks", "There can be 20 breaks at most.")
	}
	slices.SortFunc(in.Breaks, func(a, b clockBreak) int { return a.From.Compare(b.From) })
	end := in.From
	for i := range in.Breaks {
		b := &in.Breaks[i]
		if b.From, b.To, b.Name = b.From.Truncate(time.Minute), b.To.Truncate(time.Minute), cutRunes(strings.TrimSpace(b.Name), 60); b.Name == "" {
			b.Name = "Break"
		}
		if !b.To.After(b.From) {
			return badField("breaks", "The end of a break must be after its start.")
		}
		if b.From.Before(end) || b.To.After(in.To) {
			return badField("breaks", "Breaks must lie inside the working time, one after the other.")
		}
		end = b.To
	}
	return nil
}

// clockSave writes a line of working time, new or changed.
func (s *Server) clockSave(ctx context.Context, tx pgx.Tx, c *clockSetup, loc *time.Location, company, user, by int64, in *clockIn) (int64, error) {
	if err := clockLock(ctx, tx, user); err != nil {
		return 0, err
	}
	if in.Entry != 0 {
		var was time.Time
		if err := tx.QueryRow(ctx, "SELECT starts_at FROM clock_entries WHERE id=$1 AND user_id=$2 FOR UPDATE", in.Entry, user).Scan(&was); db.NotFound(err) {
			return 0, conflict("This line is gone.")
		} else if err != nil {
			return 0, err
		}
		if err := clockUnlocked(ctx, tx, c, loc, user, was); err != nil {
			return 0, err
		}
		if in.Remove {
			_, err := tx.Exec(ctx, "DELETE FROM clock_entries WHERE id=$1", in.Entry)
			return in.Entry, err
		}
	}
	if err := clockUnlocked(ctx, tx, c, loc, user, in.From); err != nil {
		return 0, err
	}
	if err := clockFree(ctx, tx, user, in.Entry, in.From, in.To); err != nil {
		return 0, err
	}
	n := in.Entry
	var err error
	if n == 0 {
		err = tx.QueryRow(ctx, "INSERT INTO clock_entries(company_id,user_id,starts_at,ends_at,came,went,note,changed_by,changed_at) VALUES($1,$2,$3,$4,'team','team',$5,$6,now()) RETURNING id", company, user, in.From, in.To, in.Note, by).Scan(&n)
	} else if _, err = tx.Exec(ctx, "UPDATE clock_entries SET starts_at=$2,ends_at=$3,went=CASE WHEN went='' OR forgotten THEN 'team' ELSE went END,forgotten=false,note=$4,changed_by=$5,changed_at=now() WHERE id=$1", n, in.From, in.To, in.Note, by); err == nil {
		_, err = tx.Exec(ctx, "DELETE FROM clock_breaks WHERE entry_id=$1", n)
	}
	if err != nil {
		return 0, err
	}
	for _, b := range in.Breaks {
		if _, err = tx.Exec(ctx, `INSERT INTO clock_breaks(company_id,entry_id,user_id,starts_at,ends_at,name,paid,most) SELECT $1,$2,$3,$4,$5,$6,$7,CASE WHEN $7 THEN coalesce((SELECT max(max_minutes) FROM break_reasons WHERE paid AND name=$6),0) ELSE 0 END`, company, n, user, b.From, b.To, b.Name, b.Paid); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// clockEdit is for people who correct the hours of others: add, change or delete a line.
func (s *Server) clockEdit(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	in := clockIn{}
	if r.Method != "DELETE" {
		if err := body(r, &in); err != nil {
			return nil, err
		}
	}
	in.Entry, in.Remove = 0, r.Method == "DELETE"
	if r.PathValue("id") != "" {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		in.Entry = n
	}
	if err := in.check(); err != nil {
		return nil, err
	}
	c, err := s.clockSetup(ctx, s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	if !c.On {
		return nil, errNoClock
	}
	loc := hours.Zone(s.zone(ctx, id.Company))
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		if in.Entry != 0 {
			if err := tx.QueryRow(ctx, "SELECT user_id FROM clock_entries WHERE id=$1", in.Entry).Scan(&in.User); db.NotFound(err) {
				return notFound()
			} else if err != nil {
				return err
			}
		}
		if _, err := clockerOf(ctx, tx, id.Company, in.User); err != nil {
			return badField("user_id", "Choose a person.")
		}
		if in.User == id.User && !s.onlyOne(ctx, tx, "time.edit", id.User) {
			return conflict("Somebody else has to change your own hours. Ask for a correction under My hours.")
		}
		old, _ := db.One(ctx, tx, "SELECT starts_at,ends_at FROM clock_entries WHERE id=$1", in.Entry)
		n, err := s.clockSave(ctx, tx, &c, loc, id.Company, in.User, id.User, &in)
		if err != nil {
			return err
		}
		do := "changed"
		if in.Remove {
			do = "deleted"
		} else if in.Entry == 0 {
			do = "added"
		}
		in.Entry = n
		s.audit(r, id, do, "clock_entries", itoa(n), M{"user_id": in.User, "before": old, "starts_at": in.From, "ends_at": in.To, "note": in.Note})
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.changed("clock", id.Company)
	if in.User != id.User {
		s.later(func(ctx context.Context) {
			day := in.From.In(loc).Format("Monday, 2 January")
			if in.Remove {
				day = "a day"
			}
			s.tellPeople(ctx, id.Company, []int64{in.User}, "hours", id.Name+" corrected your working hours of "+day+".", "Look at it", "/my-hours")
		})
	}
	return M{"id": in.Entry}, nil
}

// onlyOne: when nobody else may decide, a person decides alone.
func (s *Server) onlyOne(ctx context.Context, tx pgx.Tx, perm string, user int64) bool {
	n := 0
	tx.QueryRow(ctx, "SELECT count(*) FROM users u JOIN roles r ON r.id=u.role_id WHERE u.status='active' AND $2=ANY(r.permissions) AND u.id<>$1", user, perm).Scan(&n)
	return n == 0
}

func (s *Server) whoCan(ctx context.Context, company int64, perm string, except int64) (l []int64) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT u.id FROM users u JOIN roles r ON r.id=u.role_id WHERE u.company_id=$1 AND u.status='active' AND $3=ANY(r.permissions) AND u.id<>$2", company, except, perm)
	if err == nil {
		l, _ = pgx.CollectRows(rows, pgx.RowTo[int64])
	}
	return
}

// clockAsk is how people ask for a correction of their own hours.
func (s *Server) clockAsk(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	var in clockIn
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if err := in.check(); err != nil {
		return nil, err
	}
	if in.Note == "" {
		return nil, badField("note", "Say what happened, so that somebody can decide.")
	}
	c, err := s.clockSetup(ctx, s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	if !c.On {
		return nil, errNoClock
	}
	if c.FixDays == 0 {
		return nil, conflict("Corrections are made by your planner. Talk to them.")
	}
	loc := hours.Zone(s.zone(ctx, id.Company))
	if in.Breaks == nil {
		in.Breaks = []clockBreak{}
	}
	var n int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		if in.Entry != 0 {
			var a time.Time
			var b *time.Time
			if err := tx.QueryRow(ctx, "SELECT starts_at,ends_at FROM clock_entries WHERE id=$1 AND user_id=$2", in.Entry, id.User).Scan(&a, &b); db.NotFound(err) {
				return notFound()
			} else if err != nil {
				return err
			}
			if in.Remove {
				if in.From, in.To = a, a.Add(time.Minute); b != nil {
					in.To = *b
				}
			}
		} else if in.Remove {
			return bad("Say which line should go.")
		}
		if in.From.Before(time.Now().AddDate(0, 0, -c.FixDays)) {
			return badField("starts_at", fmt.Sprintf("Corrections are possible for the last %d days.", c.FixDays))
		}
		if err := clockUnlocked(ctx, tx, &c, loc, id.User, in.From); err != nil {
			return err
		}
		if !in.Remove {
			if err := clockFree(ctx, tx, id.User, in.Entry, in.From, in.To); err != nil {
				return err
			}
		}
		if in.Entry != 0 {
			if _, err := tx.Exec(ctx, "UPDATE clock_asks SET state='cancelled' WHERE entry_id=$1 AND state='asked'", in.Entry); err != nil {
				return err
			}
		}
		return tx.QueryRow(ctx, "INSERT INTO clock_asks(company_id,user_id,entry_id,starts_at,ends_at,breaks,remove,note) VALUES($1,$2,nullif($3::bigint,0),$4,$5,$6,$7,$8) RETURNING id", id.Company, id.User, in.Entry, in.From, in.To, in.Breaks, in.Remove, in.Note).Scan(&n)
	})
	if err != nil {
		return nil, err
	}
	s.changed("clock", id.Company)
	s.later(func(ctx context.Context) {
		s.tellPeople(ctx, id.Company, s.whoCan(ctx, id.Company, "time.edit", id.User), "hours", id.Name+" asks for a correction of "+in.From.In(loc).Format("Monday, 2 January")+": "+cutRunes(in.Note, 120), "Decide", "/time-corrections")
	})
	return M{"id": n}, nil
}

func (s *Server) clockAskCancel(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		t, err := tx.Exec(r.Context(), "UPDATE clock_asks SET state='cancelled',decided_at=now() WHERE id=$1 AND user_id=$2 AND state='asked'", n, id.User)
		if err == nil && t.RowsAffected() == 0 {
			return conflict("Somebody decided this already.")
		}
		return err
	})
	s.changed("clock", id.Company)
	return M{"ok": true}, err
}

// clockAsks lists what waits for a decision, and what was decided.
func (s *Server) clockAsks(r *http.Request, id *Ident) (any, error) {
	out := M{}
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		const cols = `SELECT a.id,a.user_id,u.name AS person,a.entry_id,a.starts_at,a.ends_at,a.breaks,a.remove,a.note,a.state,a.answer,a.created_at,a.decided_at,(SELECT name FROM users y WHERE y.id=a.decided_by) AS decided_by,
			(SELECT json_build_object('starts_at',e.starts_at,'ends_at',e.ends_at,'forgotten',e.forgotten,'breaks',(SELECT coalesce(json_agg(json_build_object('name',b.name,'starts_at',b.starts_at,'ends_at',b.ends_at) ORDER BY b.starts_at),'[]') FROM clock_breaks b WHERE b.entry_id=e.id)) FROM clock_entries e WHERE e.id=a.entry_id AND a.state='asked') AS was,
			(SELECT json_agg(json_build_object('starts_at',x.starts_at,'ends_at',x.ends_at)) FROM shifts x WHERE x.user_id=a.user_id AND NOT x.draft AND x.starts_at<a.ends_at AND x.ends_at>a.starts_at) AS shifts FROM clock_asks a JOIN users u ON u.id=a.user_id `
		if out["asked"], err = db.List(r.Context(), tx, cols+"WHERE a.state='asked' ORDER BY a.starts_at LIMIT 300"); err != nil {
			return
		}
		out["done"], err = db.List(r.Context(), tx, cols+"WHERE a.state IN ('approved','denied') ORDER BY a.decided_at DESC LIMIT 50")
		return
	})
	return out, err
}

func (s *Server) clockAnswer(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var a struct {
		OK   bool   `json:"ok"`
		Text string `json:"text"`
	}
	if err = body(r, &a); err != nil {
		return nil, err
	}
	ctx := r.Context()
	c, err := s.clockSetup(ctx, s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	loc := hours.Zone(s.zone(ctx, id.Company))
	in, state := clockIn{}, "denied"
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		var raw []byte
		if err := tx.QueryRow(ctx, "SELECT user_id,coalesce(entry_id,0),starts_at,ends_at,breaks,remove,note FROM clock_asks WHERE id=$1 AND state='asked' FOR UPDATE", n).Scan(&in.User, &in.Entry, &in.From, &in.To, &raw, &in.Remove, &in.Note); db.NotFound(err) {
			return conflict("Somebody decided this already, or it was taken back.")
		} else if err != nil {
			return err
		}
		if in.User == id.User && !s.onlyOne(ctx, tx, "time.edit", id.User) {
			return conflict("Somebody else has to decide about your own hours.")
		}
		if err := json.Unmarshal(raw, &in.Breaks); err != nil {
			return err
		}
		if a.OK {
			state = "approved"
			if _, err := s.clockSave(ctx, tx, &c, loc, id.Company, in.User, id.User, &in); err != nil {
				return err
			}
		}
		if s.audit(r, id, state, "clock_asks", itoa(n), M{"user_id": in.User}); in.Remove && a.OK {
			return nil // it went together with its line
		}
		_, err := tx.Exec(ctx, "UPDATE clock_asks SET state=$2,answer=$3,decided_by=$4,decided_at=now() WHERE id=$1", n, state, cutRunes(strings.TrimSpace(a.Text), 500), id.User)
		return err
	}); err != nil {
		return nil, err
	}
	s.changed("clock", id.Company)
	s.later(func(ctx context.Context) {
		text := map[bool]string{true: "Your correction is accepted: ", false: "Your correction is refused: "}[a.OK] + in.From.In(loc).Format("Monday, 2 January") + "."
		if a.Text != "" {
			text += " " + cutRunes(a.Text, 200)
		}
		s.tellPeople(ctx, id.Company, []int64{in.User}, "hours", text, "Open your hours", "/my-hours")
	})
	return M{"state": state}, nil
}

// ── approving ──

func (s *Server) clockList(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	c, err := s.clockSetup(ctx, s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	if !c.On {
		return nil, errNoClock
	}
	loc := hours.Zone(s.zone(ctx, id.Company))
	at := time.Now()
	if v, err := time.ParseInLocation("2006-01-02", r.URL.Query().Get("day"), loc); err == nil {
		at = v
	}
	a := worktime.Monday(at, c.First, loc)
	out := M{"from": a.Format("2006-01-02"), "over": time.Now().After(time.Date(a.Year(), a.Month(), a.Day()+7, 0, 0, 0, 0, loc)), "currency": s.span(r, id).cur, "money": id.Can("time.setup"), "free": []string{}}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		l, err := s.clockSheets(ctx, tx, id.Company, &c, loc, a, a, nil)
		if err != nil {
			return err
		}
		if !id.Can("time.setup") {
			for _, x := range l {
				x.Pay, x.Hour = 0, 0
			}
		}
		if out["rows"] = l; l == nil {
			out["rows"] = []M{}
		}
		out["free"], err = db.List(ctx, tx, "SELECT day::text,name FROM plan_days WHERE holiday AND day>=$1::date AND day<$1::date+7 ORDER BY day", a.Format("2006-01-02"))
		return err
	})
	return out, err
}

// clockSend: a person says that the own week is right.
func (s *Server) clockSend(r *http.Request, id *Ident) (any, error) {
	return s.clockMark(r, id, []int64{id.User}, "sent")
}

func (s *Server) clockApprove(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Users []int64 `json:"users"`
		Open  bool    `json:"open"` // open them again
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if len(in.Users) == 0 || len(in.Users) > 1000 {
		return nil, bad("Choose the people.")
	}
	return s.clockMark(r, id, in.Users, map[bool]string{false: "approved", true: ""}[in.Open])
}

// clockMark changes the state of a week for some people, and says who has to wait and why.
func (s *Server) clockMark(r *http.Request, id *Ident, users []int64, state string) (any, error) {
	ctx := r.Context()
	c, err := s.clockSetup(ctx, s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	if !c.On {
		return nil, errNoClock
	}
	loc := hours.Zone(s.zone(ctx, id.Company))
	at, err := time.ParseInLocation("2006-01-02", r.PathValue("week"), loc)
	if err != nil {
		return nil, bad("Choose a week.")
	}
	a := worktime.Monday(at, c.First, loc)
	week := a.Format("2006-01-02")
	if state != "" && time.Now().Before(time.Date(a.Year(), a.Month(), a.Day()+7, 0, 0, 0, 0, loc)) {
		return nil, conflict("This week is not over yet.")
	}
	done, left := []*sheet{}, []M{}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		slices.Sort(users)
		for _, u := range users { // nobody changes the hours in the meantime
			if err := clockLock(ctx, tx, u); err != nil {
				return err
			}
		}
		l, err := s.clockSheets(ctx, tx, id.Company, &c, loc, a, a, users)
		if err != nil {
			return err
		}
		alone := s.onlyOne(ctx, tx, "time.edit", id.User)
		for _, x := range l {
			why := ""
			switch {
			case state == "" && x.State == "", state == "approved" && x.State == "approved":
				continue
			case state == "sent" && x.State == "approved":
				why = "is approved already"
			case state != "sent" && x.User == id.User && !alone:
				why = "somebody else has to approve your own hours"
			case state != "" && x.Open:
				why = "is still clocked in"
			case state == "approved" && x.Asks > 0:
				why = "a correction waits for an answer"
			case state != "" && x.Check > 0:
				why = "forgot to clock out, correct the time first"
			}
			if why != "" {
				left = append(left, M{"user_id": x.User, "name": x.Name, "why": why})
				continue
			}
			if state == "" {
				_, err = tx.Exec(ctx, "DELETE FROM clock_weeks WHERE user_id=$1 AND week=$2::date", x.User, week)
			} else {
				_, err = tx.Exec(ctx, `INSERT INTO clock_weeks(company_id,user_id,week,state,sums,sent_at,decided_by,decided_at) VALUES($1,$2,$3::date,$4,$5,CASE WHEN $4='sent' THEN now() END,CASE WHEN $4='approved' THEN $6::bigint END,CASE WHEN $4='approved' THEN now() END)
					ON CONFLICT (user_id,week) DO UPDATE SET state=excluded.state,sums=excluded.sums,sent_at=coalesce(clock_weeks.sent_at,excluded.sent_at),decided_by=excluded.decided_by,decided_at=excluded.decided_at`, id.Company, x.User, week, state, x.Sum, id.User)
			}
			if err != nil {
				return err
			}
			done = append(done, x)
		}
		if len(done) > 0 {
			ids := []int64{}
			for _, x := range done {
				ids = append(ids, x.User)
			}
			s.audit(r, id, map[string]string{"": "opened again", "sent": "sent", "approved": "approved"}[state], "clock_weeks", week, M{"users": ids})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if state == "sent" && len(left) > 0 {
		return nil, conflict("This week cannot be sent: " + strings.Replace(fmt.Sprint(left[0]["why"]), "forgot to clock out, correct the time first", "you forgot to clock out once. Ask for a correction first", 1) + ".")
	}
	s.changed("clock", id.Company)
	name := a.Format("2 January")
	for _, x := range done {
		if state == "approved" {
			s.Emit(id.Company, "hours.approved", M{"user_id": x.User, "user": x.Name, "number": x.Number, "week": week, "minutes": x.Sum, "by": id.Name})
		}
	}
	s.later(func(ctx context.Context) {
		if state == "sent" {
			s.tellPeople(ctx, id.Company, s.whoCan(ctx, id.Company, "time.edit", id.User), "hours", id.Name+" sent the hours of the week of "+name+".", "Look at them", "/time-sheets?day="+week)
			return
		}
		for _, x := range done {
			if x.User != id.User {
				s.tellPeople(ctx, id.Company, []int64{x.User}, "hours", map[string]string{"approved": "Your hours of the week of " + name + " are approved.", "": "Your hours of the week of " + name + " are open again."}[state], "Open your hours", "/my-hours?day="+week)
			}
		}
	})
	return M{"done": len(done), "left": left}, nil
}

// ── who is here ──

func (s *Server) clockNow(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	c, err := s.clockSetup(ctx, s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	if !c.On {
		return nil, errNoClock
	}
	out := M{"at": time.Now()}
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		late, err := s.planSetup(ctx, tx, id.Company)
		if err != nil {
			return err
		}
		out["rows"], err = db.List(ctx, tx, `SELECT u.id,u.name,(SELECT name FROM roles r WHERE r.id=u.role_id) AS role,e.id AS entry_id,e.starts_at,e.came,b.name AS rest,b.starts_at AS rest_at,b.most,x.starts_at AS shift_from,x.ends_at AS shift_to,v.name AS leave,
			(SELECT max(o.ends_at) FROM clock_entries o WHERE o.user_id=u.id AND o.ends_at>now()-interval '16 hours') AS left_at,(SELECT g.state FROM agent_state_log g WHERE g.user_id=u.id AND g.ended_at IS NULL ORDER BY g.id DESC LIMIT 1) AS phone,
			CASE WHEN b.id IS NOT NULL THEN 'break' WHEN e.id IS NOT NULL THEN 'here' WHEN v.name IS NOT NULL THEN 'leave' WHEN x.starts_at<now()-$1*interval '1 minute' AND NOT EXISTS (SELECT 1 FROM clock_entries o WHERE o.user_id=u.id AND o.ends_at>x.starts_at) THEN 'late' WHEN x.starts_at>now() AND x.starts_at<now()+interval '12 hours' THEN 'soon' ELSE 'away' END AS state
			FROM users u LEFT JOIN clock_people p ON p.user_id=u.id LEFT JOIN clock_entries e ON e.user_id=u.id AND e.ends_at IS NULL LEFT JOIN clock_breaks b ON b.entry_id=e.id AND b.ends_at IS NULL
			LEFT JOIN LATERAL (SELECT starts_at,ends_at FROM shifts x WHERE x.user_id=u.id AND NOT x.draft AND x.ends_at>now() AND x.starts_at<now()+interval '12 hours' ORDER BY x.starts_at LIMIT 1) x ON true
			LEFT JOIN LATERAL (SELECT CASE WHEN k.private THEN 'Away' ELSE coalesce(k.name,'Away') END AS name FROM leaves l LEFT JOIN leave_kinds k ON k.id=l.kind_id WHERE l.user_id=u.id AND l.state='approved' AND l.starts_at<=now() AND l.ends_at>now() LIMIT 1) v ON true
			WHERE u.status='active' AND u.client_id IS NULL AND (coalesce(p.clocks,true) OR e.id IS NOT NULL) ORDER BY u.name`, late.LateMin)
		return
	})
	return out, err
}

// clockFor lets a supervisor clock somebody in or out who cannot do it.
func (s *Server) clockFor(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "user")
	if err != nil {
		return nil, err
	}
	var d clockDo
	if err = body(r, &d); err != nil {
		return nil, err
	}
	d.at, d.way = time.Now(), "team"
	if n == id.User {
		return nil, conflict("Use your own clock.")
	}
	out, err := s.clockAct(r.Context(), id.Company, n, d)
	if err == nil {
		s.audit(r, id, "clocked "+d.Do, "users", itoa(n), nil)
	}
	return out, err
}

func (s *Server) clockPeople(r *http.Request, id *Ident) (any, error) {
	var out any
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out, err = db.List(r.Context(), tx, "SELECT u.id,u.name,(SELECT name FROM roles x WHERE x.id=u.role_id) AS role,coalesce(p.clocks,true) AS clocks,p.week_min,coalesce(p.hour_pay,0)::float8 AS hour_pay,coalesce(p.number,'') AS number FROM users u LEFT JOIN clock_people p ON p.user_id=u.id WHERE u.status='active' AND u.client_id IS NULL ORDER BY u.name")
		return
	})
	return out, err
}

func (s *Server) clockPerson(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "user")
	if err != nil {
		return nil, err
	}
	var in struct {
		Clocks bool    `json:"clocks"`
		Week   *int    `json:"week_min"`
		Pay    float64 `json:"hour_pay"`
		Number string  `json:"number"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if in.Week != nil && (*in.Week < 0 || *in.Week > 10080) {
		return nil, badField("week_min", "A week has at most 168 hours.")
	}
	if in.Pay < 0 || in.Pay > 9999999999 {
		return nil, badField("hour_pay", "This is not a price for an hour.")
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		if _, err := clockerOf(r.Context(), tx, id.Company, n); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(), "INSERT INTO clock_people(user_id,company_id,clocks,week_min,hour_pay,number) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT (user_id) DO UPDATE SET clocks=excluded.clocks,week_min=excluded.week_min,hour_pay=excluded.hour_pay,number=excluded.number", n, id.Company, in.Clocks, in.Week, in.Pay, cutRunes(strings.TrimSpace(in.Number), 60))
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "clock_people", itoa(n), M{"clocks": in.Clocks, "week_min": in.Week})
	s.changed("clock", id.Company)
	return M{"ok": true}, nil
}

// ── report, file for the payroll, API ──

type hourRow struct {
	User   int64   `json:"id"`
	Name   string  `json:"name"`
	Number string  `json:"number"`
	Days   int     `json:"days"`
	Plan   int     `json:"planned"`
	Pay    float64 `json:"pay"`
	Open   int     `json:"weeks_open"` // weeks that nobody approved
	worktime.Sum
}

type hourDay struct {
	*sheet
	Day worktime.Day
	Pay float64
}

// clockSpan gives each day of each person between two times. The rules of a week still look at the whole week.
func (s *Server) clockSpan(ctx context.Context, q db.Querier, company int64, a, b time.Time, loc *time.Location, users []int64) (days []hourDay, sheets []*sheet, err error) {
	c, err := s.clockSetup(ctx, q, company)
	if err != nil {
		return
	}
	if sheets, err = s.clockSheets(ctx, q, company, &c, loc, a, b.Add(-time.Second), users); err != nil {
		return
	}
	from, to := a.In(loc).Format("2006-01-02"), b.Add(-time.Second).In(loc).Format("2006-01-02")
	for _, x := range sheets {
		for _, d := range x.Days {
			if d.Day >= from && d.Day <= to {
				days = append(days, hourDay{x, d, x.pays[d.Day]})
			}
		}
	}
	return
}

func (s *Server) hoursReport(ctx context.Context, tx pgx.Tx, id *Ident, sp span, out M) error {
	loc := hours.Zone(sp.tz)
	days, _, err := s.clockSpan(ctx, tx, id.Company, sp.from, sp.to, loc, nil)
	if err != nil {
		return err
	}
	money := id.Can("time.setup")
	rows, at, open := []*hourRow{}, map[int64]*hourRow{}, map[string]bool{}
	var all hourRow
	type point struct {
		T      string `json:"t"`
		Normal int    `json:"normal"`
		Over   int    `json:"over"`
	}
	series, when := []*point{}, map[string]*point{}
	key := func(t time.Time) string {
		if sp.step == "month" {
			return t.Format("2006-01-01")
		} else if sp.step == "week" {
			return worktime.Monday(t, 1, loc).Format("2006-01-02")
		}
		return t.Format("2006-01-02")
	}
	for t := sp.from.In(loc); t.Before(sp.to); t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc) {
		if k := key(t); when[k] == nil {
			when[k] = &point{T: k}
			series = append(series, when[k])
		}
	}
	for _, d := range days {
		x := at[d.User]
		if x == nil {
			x = &hourRow{User: d.User, Name: d.Name, Number: d.Number}
			at[d.User], rows = x, append(rows, x)
		}
		x.Days++
		x.Add(d.Day.Sum)
		if money {
			x.Pay += d.Pay
		}
		if k := itoa(d.User) + d.Week; d.State != "approved" && !open[k] {
			open[k] = true
			x.Open++
		}
		t, _ := time.ParseInLocation("2006-01-02", d.Day.Day, loc)
		if p := when[key(t)]; p != nil {
			p.Normal += d.Day.Normal
			p.Over += d.Day.Over + d.Day.Double + d.Day.Week
		}
	}
	plan := map[int64]int{}
	l, err := tx.Query(ctx, "SELECT user_id,sum(extract(epoch FROM ends_at-starts_at)/60)::int FROM shifts WHERE NOT draft AND user_id IS NOT NULL AND starts_at>=$1 AND starts_at<$2 GROUP BY 1", sp.from, sp.to)
	if err != nil {
		return err
	}
	for l.Next() {
		var u int64
		var n int
		if err = l.Scan(&u, &n); err != nil {
			l.Close()
			return err
		}
		plan[u] = n
	}
	if l.Err() != nil {
		return l.Err()
	}
	for _, x := range rows {
		x.Plan, x.Pay = plan[x.User], math.Round(x.Pay*100)/100
		all.Add(x.Sum)
		all.Days, all.Plan, all.Pay, all.Open = all.Days+x.Days, all.Plan+x.Plan, all.Pay+x.Pay, all.Open+x.Open
	}
	slices.SortFunc(rows, func(a, b *hourRow) int { return b.Paid - a.Paid })
	out["totals"], out["rows"], out["series"], out["money"], out["currency"] = M{"people": len(rows), "days": all.Days, "paid": all.Paid, "over": all.Over + all.Double + all.Week, "night": all.Night, "free": all.Free, "planned": all.Plan, "pay": math.Round(all.Pay*100) / 100, "open": all.Open}, rows, series, money, sp.cur
	out["rests"], err = db.List(ctx, tx, "SELECT name,(sum(extract(epoch FROM coalesce(ends_at,now())-starts_at))/60)::int AS n,count(*) AS times,bool_and(paid) AS paid FROM clock_breaks WHERE starts_at>=$1 AND starts_at<$2 GROUP BY 1 ORDER BY 2 DESC LIMIT 20", sp.from, sp.to)
	return err
}

func minText(n int) string { return strconv.FormatFloat(float64(n)/60, 'f', 2, 64) }

// clockFile is a CSV file for the payroll: a line for each person, or for each day.
func (s *Server) clockFile(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	loc := hours.Zone(s.zone(ctx, id.Company))
	a, e1 := time.ParseInLocation("2006-01-02", r.URL.Query().Get("from"), loc)
	b, e2 := time.ParseInLocation("2006-01-02", r.URL.Query().Get("to"), loc)
	if e1 != nil || e2 != nil || b.Before(a) || b.Sub(a) > 400*24*time.Hour {
		return nil, bad("Choose the first and the last day, at most a year.")
	}
	byDay, money := r.URL.Query().Get("by") == "day", id.Can("time.setup")
	var days []hourDay
	if err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		days, _, err = s.clockSpan(ctx, tx, id.Company, a, time.Date(b.Year(), b.Month(), b.Day()+1, 0, 0, 0, 0, loc), loc, nil)
		return
	}); err != nil {
		return nil, err
	}
	s.audit(r, id, "exported", "clock_entries", "", M{"from": r.URL.Query().Get("from"), "to": r.URL.Query().Get("to")})
	return fileReply(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="working-hours.csv"`)
		cw := csv.NewWriter(w)
		head := []string{"number", "name"}
		if byDay {
			head = append(head, "day")
		} else {
			head = append(head, "days")
		}
		head = append(head, "hours", "normal", "overtime_day", "overtime_day_2", "overtime_week", "night", "holiday", "breaks", "approved")
		if money {
			head = append(head, "hour_pay", "pay")
		}
		cw.Write(head)
		line := func(x *sheet, k string, n worktime.Sum, ok bool, pay float64) {
			l := []string{csvSafe(x.Number), csvSafe(x.Name), k, minText(n.Paid), minText(n.Normal), minText(n.Over), minText(n.Double), minText(n.Week), minText(n.Night), minText(n.Free), minText(n.Rest), map[bool]string{true: "yes", false: "no"}[ok]}
			if money {
				l = append(l, strconv.FormatFloat(x.Hour, 'f', 2, 64), strconv.FormatFloat(pay, 'f', 2, 64))
			}
			cw.Write(l)
		}
		for i := 0; i < len(days); {
			var n worktime.Sum
			x, j, ok, pay := days[i].sheet, i, true, 0.0
			for ; j < len(days) && days[j].User == x.User; j++ {
				d := days[j]
				if byDay {
					line(d.sheet, d.Day.Day, d.Day.Sum, d.State == "approved", d.Pay)
					continue
				}
				n.Add(d.Day.Sum)
				ok, pay = ok && d.State == "approved", pay+d.Pay
			}
			if !byDay {
				line(x, strconv.Itoa(j-i), n, ok, pay)
			}
			i = j
		}
		cw.Flush()
	}), nil
}

// clockWho finds a person for the API: by ID, email address or the number in the payroll.
func (s *Server) clockWho(ctx context.Context, company int64, v string) (n int64, err error) {
	w := strings.TrimSpace(v)
	if w == "" {
		return 0, badField("person", "Say who it is: the ID, the email address or the payroll number.")
	}
	err = s.DB.Sys.QueryRow(ctx, "SELECT u.id FROM users u LEFT JOIN clock_people p ON p.user_id=u.id WHERE u.company_id=$1 AND u.status='active' AND u.client_id IS NULL AND (lower(u.email)=lower($2) OR p.number=$2 OR u.id::text=$2) ORDER BY lower(u.email)=lower($2) DESC,p.number=$2 DESC NULLS LAST LIMIT 1", company, w).Scan(&n)
	if db.NotFound(err) {
		err = badField("person", "Nobody of the team has this ID, email address or payroll number.")
	}
	return
}

func (s *Server) clockRoutes() {
	h := s.handle
	h("GET /api/clock", "", s.clockMine)
	h("POST /api/clock", "", s.clockPress)
	h("GET /api/clock/week", "", s.clockWeek)
	h("POST /api/clock/weeks/{week}/send", "", s.clockSend)
	h("POST /api/clock/asks", "", s.clockAsk)
	h("POST /api/clock/asks/{id}/cancel", "", s.clockAskCancel)
	h("GET /api/clock/asks", "time.edit", s.clockAsks)
	h("POST /api/clock/asks/{id}/answer", "time.edit", s.clockAnswer)
	h("GET /api/clock/now", "time.edit", s.clockNow)
	h("POST /api/clock/people/{user}/press", "time.edit", s.clockFor)
	h("GET /api/clock/sheets", "time.edit", s.clockList)
	h("POST /api/clock/weeks/{week}/approve", "time.edit", s.clockApprove)
	h("POST /api/clock/entries", "time.edit", s.clockEdit)
	h("PUT /api/clock/entries/{id}", "time.edit", s.clockEdit)
	h("DELETE /api/clock/entries/{id}", "time.edit", s.clockEdit)
	h("GET /api/clock/file", "time.edit", s.clockFile)
	h("GET /api/clock/setup", "time.setup", s.clockSetupGet)
	h("PUT /api/clock/setup", "time.setup", s.clockSetupSet)
	h("GET /api/clock/people", "time.setup", s.clockPeople)
	h("PUT /api/clock/people/{user}", "time.setup", s.clockPerson)
	s.v1("POST /v1/clock", "hours", func(r *http.Request, k *apiKey) (any, error) {
		var in struct {
			Person json.RawMessage `json:"person"`
			Do     string          `json:"do"`
			Reason string          `json:"reason"`
			Note   string          `json:"note"`
			At     time.Time       `json:"at"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		u, err := s.clockWho(r.Context(), k.Company, strings.Trim(string(in.Person), `"`)) // a number or a text
		if err != nil {
			return nil, err
		}
		d := clockDo{Do: in.Do, Note: in.Note, at: time.Now(), way: "api", ip: s.ip(r)}
		if !in.At.IsZero() { // a terminal that had no network for a while
			if d.at = in.At; d.at.After(time.Now().Add(time.Minute)) || d.at.Before(time.Now().Add(-24*time.Hour)) {
				return nil, badField("at", "The time must be within the last 24 hours.")
			}
		}
		if in.Reason != "" {
			s.DB.Sys.QueryRow(r.Context(), "SELECT id FROM break_reasons WHERE company_id=$1 AND lower(name)=lower($2) LIMIT 1", k.Company, in.Reason).Scan(&d.Reason)
			if d.Reason == 0 {
				return nil, badField("reason", "There is no break with this name.")
			}
		}
		return s.clockAct(r.Context(), k.Company, u, d)
	})
	s.v1("GET /v1/hours", "hours", func(r *http.Request, k *apiKey) (any, error) {
		ctx := r.Context()
		loc := hours.Zone(s.zone(ctx, k.Company))
		a, e1 := time.ParseInLocation("2006-01-02", r.URL.Query().Get("from"), loc)
		b, e2 := time.ParseInLocation("2006-01-02", r.URL.Query().Get("to"), loc)
		if e1 != nil || e2 != nil || b.Before(a) || b.Sub(a) > 93*24*time.Hour {
			return nil, badField("from", "Say “from” and “to” as 2026-03-01, at most 92 days apart.")
		}
		users := []int64{}
		if v := r.URL.Query().Get("person"); v != "" {
			u, err := s.clockWho(ctx, k.Company, v)
			if err != nil {
				return nil, err
			}
			users = append(users, u)
		}
		out := []M{}
		err := s.DB.Tenant(ctx, k.Company, func(tx pgx.Tx) error {
			l, _, err := s.clockSpan(ctx, tx, k.Company, a, time.Date(b.Year(), b.Month(), b.Day()+1, 0, 0, 0, 0, loc), loc, users)
			for _, d := range l {
				out = append(out, M{"user_id": d.User, "name": d.Name, "number": d.Number, "day": d.Day.Day, "minutes": d.Day.Sum, "approved": d.State == "approved"})
			}
			return err
		})
		return M{"hours": out}, err
	})
}

// clockMust says no when somebody wants calls without being clocked in.
func (s *Server) clockMust(ctx context.Context, company, user int64, self bool) error {
	var no bool
	if s.DB.Sys.QueryRow(ctx, "SELECT true FROM clock_setup c LEFT JOIN clock_people p ON p.user_id=$2 WHERE c.company_id=$1 AND c.active AND c.must AND NOT c.phone_on AND coalesce(p.clocks,true) AND NOT EXISTS (SELECT 1 FROM clock_entries e WHERE e.user_id=$2 AND e.ends_at IS NULL)", company, user).Scan(&no); !no {
		return nil
	}
	if self {
		return &Err{409, "clock_in", "Clock in first. Then you can take calls.", ""}
	}
	return &Err{409, "clock_in", "This person has to clock in first.", ""}
}

// hourTick follows the phones, ends what was forgotten, and tells people about it.
func (s *Server) hourTick(ctx context.Context) {
	run := func(what, sql string, args ...any) []clockDue {
		rows, err := s.DB.Sys.Query(ctx, sql, args...)
		if err == nil {
			var l []clockDue
			if l, err = pgx.CollectRows(rows, pgx.RowToStructByPos[clockDue]); err == nil {
				return l
			}
		}
		if !errors.Is(err, context.Canceled) {
			slog.Error("time clock", "at", what, "err", err)
		}
		return nil
	}
	const live = " JOIN companies k ON k.id=c.company_id AND k.status IN ('active','trial') "
	changed := map[int64]bool{}
	for _, d := range run("phone in", `INSERT INTO clock_entries(company_id,user_id,starts_at,came) SELECT c.company_id,g.user_id,greatest(g.started_at,o.at),'phone' FROM clock_setup c`+live+`JOIN agent_state_log g ON g.company_id=c.company_id AND g.ended_at IS NULL AND g.state<>'offline'
		JOIN users u ON u.id=g.user_id AND u.status='active' LEFT JOIN clock_people p ON p.user_id=g.user_id LEFT JOIN LATERAL (SELECT max(e.ends_at) AS at FROM clock_entries e WHERE e.user_id=g.user_id) o ON true
		WHERE c.active AND c.phone_on AND coalesce(p.clocks,true) AND NOT EXISTS (SELECT 1 FROM clock_entries e WHERE e.user_id=g.user_id AND e.ends_at IS NULL) AND (o.at IS NULL OR g.started_at>=o.at)
		AND NOT EXISTS (SELECT 1 FROM clock_weeks w WHERE w.user_id=g.user_id AND w.state='approved' AND g.started_at>=(w.week::timestamp AT TIME ZONE k.timezone) AND g.started_at<((w.week+7)::timestamp AT TIME ZONE k.timezone))
		ON CONFLICT DO NOTHING RETURNING company_id,user_id,starts_at,(SELECT name FROM users u WHERE u.id=user_id),(SELECT timezone FROM companies k WHERE k.id=company_id)`) {
		changed[d.Company] = true
		s.Emit(d.Company, "clock.in", M{"user_id": d.User, "user": d.Name, "at": d.At.UTC().Format(time.RFC3339)})
	}
	// Breaks at the phone are breaks of the clock.
	const linked = " FROM clock_setup c" + live + "JOIN clock_entries e ON e.company_id=c.company_id AND e.ends_at IS NULL JOIN agent_state_log g ON g.user_id=e.user_id AND g.state='break' AND g.started_at>=e.starts_at-interval '10 seconds' "
	run("same break", "UPDATE clock_breaks b SET log_id=g.id"+linked+"WHERE b.entry_id=e.id AND b.log_id IS NULL AND c.active AND (c.link_phone OR c.phone_on) AND abs(extract(epoch FROM g.started_at-b.starts_at))<60 AND NOT EXISTS (SELECT 1 FROM clock_breaks x WHERE x.log_id=g.id) RETURNING b.company_id,b.user_id,b.starts_at,b.name,''")
	for _, d := range run("break ends", "UPDATE clock_breaks b SET ends_at=greatest(b.starts_at,g.ended_at) FROM agent_state_log g WHERE g.id=b.log_id AND b.ends_at IS NULL AND g.ended_at IS NOT NULL RETURNING b.company_id,b.user_id,b.starts_at,b.name,''") {
		changed[d.Company] = true
	}
	for _, d := range run("break", `INSERT INTO clock_breaks(company_id,entry_id,user_id,starts_at,ends_at,name,paid,most,log_id) SELECT e.company_id,e.id,e.user_id,greatest(g.started_at,e.starts_at),g.ended_at,coalesce(nullif(g.reason,''),'Break'),coalesce(q.paid,false),CASE WHEN q.paid THEN q.max_minutes ELSE 0 END,g.id`+linked+
		`LEFT JOIN LATERAL (SELECT paid,max_minutes FROM break_reasons q WHERE q.company_id=e.company_id AND q.name=g.reason LIMIT 1) q ON true WHERE c.active AND (c.link_phone OR c.phone_on) AND e.changed_at IS NULL AND (g.ended_at IS NULL OR g.ended_at>e.starts_at)
		AND NOT EXISTS (SELECT 1 FROM clock_breaks x WHERE x.log_id=g.id OR x.entry_id=e.id AND x.starts_at<coalesce(g.ended_at,'infinity') AND coalesce(x.ends_at,'infinity')>g.started_at) ON CONFLICT DO NOTHING RETURNING company_id,user_id,starts_at,name,''`) {
		changed[d.Company] = true
	}
	const gone = `WITH x AS (SELECT e.id,greatest(e.starts_at,CASE WHEN g.state='offline' THEN g.started_at ELSE g.ended_at END) AS at FROM clock_setup c` + live + `JOIN clock_entries e ON e.company_id=c.company_id AND e.ends_at IS NULL AND e.came='phone'
		JOIN LATERAL (SELECT state,started_at,ended_at FROM agent_state_log g WHERE g.user_id=e.user_id ORDER BY g.id DESC LIMIT 1) g ON g.state='offline' AND g.started_at<now()-c.phone_gap*interval '1 minute' OR g.state<>'offline' AND g.ended_at<now()-c.phone_gap*interval '1 minute' WHERE c.active AND c.phone_on),
		b AS (UPDATE clock_breaks b SET ends_at=greatest(b.starts_at,x.at) FROM x WHERE b.entry_id=x.id AND b.ends_at IS NULL)
		UPDATE clock_entries e SET ends_at=x.at,went='phone' FROM x WHERE e.id=x.id RETURNING e.company_id,e.user_id,e.ends_at,(SELECT name FROM users u WHERE u.id=e.user_id),''`
	for _, d := range run("phone out", gone) {
		changed[d.Company] = true
		s.Emit(d.Company, "clock.out", M{"user_id": d.User, "user": d.Name, "at": d.At.UTC().Format(time.RFC3339)})
	}
	// Nobody works for so long: the end of the shift counts, or a normal day, until somebody corrects it.
	for _, d := range run("forgotten", `WITH x AS (SELECT e.id,least(now(),coalesce((SELECT max(y.ends_at) FROM shifts y WHERE y.user_id=e.user_id AND NOT y.draft AND y.starts_at<e.starts_at+interval '6 hours' AND y.ends_at>e.starts_at),e.starts_at+(CASE WHEN c.day_min>0 THEN least(c.day_min,c.max_hours*60) ELSE 480 END)*interval '1 minute')) AS at
		FROM clock_setup c`+live+`JOIN clock_entries e ON e.company_id=c.company_id AND e.ends_at IS NULL AND e.starts_at<now()-c.max_hours*interval '1 hour' WHERE c.active), b AS (UPDATE clock_breaks b SET ends_at=greatest(b.starts_at,least(x.at,b.starts_at+interval '1 hour')) FROM x WHERE b.entry_id=x.id AND b.ends_at IS NULL)
		UPDATE clock_entries e SET ends_at=x.at,went='forgotten',forgotten=true FROM x WHERE e.id=x.id RETURNING e.company_id,e.user_id,e.ends_at,(SELECT name FROM users u WHERE u.id=e.user_id),(SELECT timezone FROM companies k WHERE k.id=e.company_id)`) {
		changed[d.Company] = true
		at := d.At.In(hours.Zone(d.Zone)).Format("Monday, 2 January 15:04")
		s.tellPeople(ctx, d.Company, []int64{d.User}, "hours", "You did not clock out. We wrote down "+at+". Correct it if this is wrong.", "Open your hours", "/my-hours")
		s.tellPeople(ctx, d.Company, s.whoCan(ctx, d.Company, "time.edit", d.User), "hours", d.Name+" did not clock out. "+at+" is written down until somebody corrects it.", "Open the time sheets", "/time-sheets")
	}
	for _, d := range run("reminder", `UPDATE shifts x SET clock_told_at=now() FROM clock_setup c`+live+`WHERE c.company_id=x.company_id AND c.active AND c.remind_min>0 AND NOT x.draft AND x.user_id IS NOT NULL AND x.clock_told_at IS NULL AND x.starts_at<now()-c.remind_min*interval '1 minute' AND x.starts_at>now()-interval '4 hours' AND x.ends_at>now()
		AND NOT EXISTS (SELECT 1 FROM clock_entries e WHERE e.user_id=x.user_id AND (e.ends_at IS NULL OR e.ends_at>x.starts_at)) AND NOT EXISTS (SELECT 1 FROM clock_people p WHERE p.user_id=x.user_id AND NOT p.clocks)
		AND NOT EXISTS (SELECT 1 FROM leaves l WHERE l.user_id=x.user_id AND l.state='approved' AND l.starts_at<x.ends_at AND l.ends_at>x.starts_at) RETURNING x.company_id,x.user_id,x.starts_at,'',k.timezone`) {
		s.tellPeople(ctx, d.Company, []int64{d.User}, "hours", "Your shift began at "+d.At.In(hours.Zone(d.Zone)).Format("15:04")+". You are not clocked in yet.", "Clock in", "/my-hours")
	}
	for c := range changed {
		s.changed("clock", c)
	}
}

type clockDue struct {
	Company, User int64
	At            time.Time
	Name, Zone    string
}

// clockOver tells once a week when somebody works longer than the normal week.
func (s *Server) clockOver(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT c.company_id,k.timezone,array_agg(e.user_id) FROM clock_setup c JOIN companies k ON k.id=c.company_id AND k.status IN ('active','trial') JOIN clock_entries e ON e.company_id=c.company_id AND e.ends_at IS NULL WHERE c.active AND c.tell_over AND c.week_min>0 GROUP BY 1,2")
	if err != nil {
		return
	}
	type row struct {
		Company int64
		Zone    string
		Users   []int64
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		slog.Error("time clock", "at", "overtime", "err", err)
	}
	for _, x := range l {
		c, err := s.clockSetup(ctx, s.DB.Sys, x.Company)
		if err != nil {
			continue
		}
		sheets, err := s.clockSheets(ctx, s.DB.Sys, x.Company, &c, hours.Zone(x.Zone), time.Now(), time.Now(), x.Users)
		if err != nil {
			slog.Error("time clock", "at", "overtime", "err", err)
			continue
		}
		for _, w := range sheets {
			if w.Target == 0 || w.Sum.Paid <= w.Target {
				continue
			}
			t, err := s.DB.Sys.Exec(ctx, "INSERT INTO clock_people(user_id,company_id,over_told) VALUES($1,$2,$3::date) ON CONFLICT (user_id) DO UPDATE SET over_told=excluded.over_told WHERE clock_people.over_told IS DISTINCT FROM excluded.over_told", w.User, x.Company, w.Week)
			if err != nil || t.RowsAffected() == 0 {
				continue
			}
			s.tellPeople(ctx, x.Company, s.whoCan(ctx, x.Company, "time.edit", w.User), "hours", fmt.Sprintf("%s has worked more than %s hours this week. From now on it is overtime.", w.Name, strconv.FormatFloat(math.Round(float64(w.Target)/6)/10, 'f', -1, 64)), "Open the time sheets", "/time-sheets")
			s.Emit(x.Company, "hours.overtime", M{"user_id": w.User, "user": w.Name, "week": w.Week, "minutes": w.Sum.Paid, "target": w.Target})
		}
	}
}
