package pbx

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/zones"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Who the dialer calls next: lists, shares, filters, calling hours where the customer lives, limits, and other numbers of the same person.

// lead is one person of a list.
type lead struct {
	id, contact, list int64
	name, phone       string
	alts              []string // other numbers of this person
	turn              int      // which number comes next: 0 is phone, n is alts[n-1]
	zone              string
	attempts, calls   int
	tally             map[string]int
	vars              map[string]string
	caller            string // the list has its own caller ID
}

func (l *lead) number() string {
	if l.turn < 1 || l.turn > len(l.alts) {
		return l.phone
	}
	return l.alts[l.turn-1]
}

// drop takes the current number away for good. It says whether another one is left.
func (l *lead) drop() bool {
	if l.turn > 0 && l.turn <= len(l.alts) {
		l.alts = slices.Delete(slices.Clone(l.alts), l.turn-1, l.turn)
		if l.turn > len(l.alts) {
			l.turn = 0
		}
		return true
	}
	if len(l.alts) == 0 {
		return false
	}
	l.phone, l.alts, l.turn = l.alts[0], slices.Clone(l.alts[1:]), 0
	return true
}

// after decides what follows a call: the new status, and the minutes until the next one.
func (l *lead) after(c *campaign, result string) (status string, wait int) {
	wait = c.Retry
	if m, ok := c.Recycle[result]; ok {
		wait = m
	}
	if l.tally == nil {
		l.tally = map[string]int{}
	}
	l.tally[result]++
	more := c.Alt != "off" && l.turn < len(l.alts)
	enough := l.attempts >= c.Attempts || c.Tries[result] > 0 && l.tally[result] >= c.Tries[result]
	switch result {
	case "answered", "callback":
		return "done", wait
	case "no call flow":
		return "failed", wait
	case "no_balance": // not a try: the call never left
		if l.calls = max(l.calls-1, 0); c.Alt != "next" || l.turn == 0 {
			l.attempts = max(l.attempts-1, 0)
		}
		l.tally[result]--
		return "pending", 5
	case "bad_number", "bad number":
		first := l.turn == 0
		if !l.drop() || c.Alt == "off" {
			return "failed", wait
		}
		if c.Alt == "after" {
			l.attempts = 0
		} else if !first && l.turn == 0 { // that was the last number of the round
			if l.attempts >= c.Attempts {
				return "failed", wait
			}
			return "pending", wait
		} else if first {
			l.attempts = max(l.attempts-1, 0)
		}
		return "pending", 0
	case "abandoned": // the person did pick up: call this number again soon
		if l.attempts >= c.Attempts {
			return "failed", wait
		}
		return "pending", min(wait, 30)
	}
	switch {
	case more && c.Alt == "next":
		l.turn++
		return "pending", 0
	case more && enough:
		l.turn++
		l.attempts, l.tally = 0, map[string]int{}
		return "pending", wait
	case enough:
		return "failed", wait
	}
	if c.Alt == "next" {
		l.turn = 0
	}
	return "pending", wait
}

// rule is what the company allows for numbers that begin with certain digits. All rules that fit count together.
type rule struct {
	Name      string
	Prefixes  []string
	Days      []int32
	From, To  string
	Off       []string // days without calls
	Day, Week int      // most calls to one number
}

func (r *rule) fits(phone string) bool {
	return len(r.Prefixes) == 0 || slices.ContainsFunc(r.Prefixes, func(p string) bool { return strings.HasPrefix(phone, p) })
}

// open says whether calls are allowed now in every zone where the number may be.
func (r *rule) open(now time.Time, zone, other string) bool {
	return inZones(now, zone, other, r.From, r.To, r.Days) && !slices.ContainsFunc(zones.Split(zone, other), func(z string) bool { return dayOff(now, z, r.Off) })
}

// dayOff knows days as "12-25" for every year or "2027-01-04" for one.
func dayOff(now time.Time, zone string, days []string) bool {
	if len(days) == 0 {
		return false
	}
	loc, err := zones.Place(zone)
	if err != nil {
		return false
	}
	t := now.In(loc)
	return slices.Contains(days, t.Format("01-02")) || slices.Contains(days, t.Format("2006-01-02"))
}

func inZones(now time.Time, zone, other, from, to string, days []int32) bool {
	for _, z := range zones.Split(zone, other) {
		if !InWindow(now, z, from, to, days) {
			return false
		}
	}
	return true
}

func (e *Engine) rules(company int64) []*rule {
	rows, err := e.DB.Sys.Query(e.ctx, "SELECT name,prefixes,days,to_char(window_start,'HH24:MI'),to_char(window_end,'HH24:MI'),off_days,max_per_day,max_per_week FROM dial_rules WHERE company_id=$1 AND enabled ORDER BY id", company)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []*rule{}
	for rows.Next() {
		r := &rule{}
		if rows.Scan(&r.Name, &r.Prefixes, &r.Days, &r.From, &r.To, &r.Off, &r.Day, &r.Week) == nil {
			out = append(out, r)
		}
	}
	return out
}

const (
	numberSQL = "(CASE WHEN t.turn=0 THEN t.phone ELSE coalesce(t.alts[t.turn],t.phone) END)"
	leadsFrom = " FROM campaign_contacts t JOIN dial_lists l ON l.id=t.list_id WHERE t.campaign_id=$1"
	listOn    = " AND l.active AND (l.expires_on IS NULL OR l.expires_on>=(now() AT TIME ZONE $2)::date)"
)

// scope is the part of a campaign that may be called at this moment.
type scope struct {
	args   []any  // $1 is the campaign, $2 its time zone
	base   int    // so many args without those of hours
	filter string // the people that the campaign wants
	hours  string // where it is time to call
	shut   bool   // nowhere
}

func (s *scope) arg(v any) string { s.args = append(s.args, v); return "$" + strconv.Itoa(len(s.args)) }

func (e *Engine) scope(c *campaign, rules []*rule, now time.Time) (*scope, error) {
	s := &scope{args: []any{c.ID, c.TZ}}
	if string(c.Filter) != "[]" && len(c.Filter) > 0 && e.Office != nil {
		sql, args, err := e.Office.LeadFilter(e.ctx, c.Company, c.Filter, len(s.args)+1)
		if err != nil {
			return nil, err
		}
		s.args = append(s.args, args...)
		s.filter = sql
	}
	s.base = len(s.args)
	if !c.ByZone {
		s.shut = !InWindow(now, c.TZ, c.From, c.To, c.Days)
	} else {
		open := []string{}
		for _, z := range zones.All() {
			if inZones(now, z, c.TZ, c.From, c.To, c.Days) {
				open = append(open, z)
			}
		}
		if s.shut = len(open) == 0; !s.shut && len(open) < len(zones.All()) {
			s.hours += " AND t.zone=ANY(" + s.arg(open) + "::text[])"
		}
	}
	for _, r := range rules {
		closed := []string{}
		for _, z := range zones.All() {
			if !r.open(now, z, c.TZ) {
				closed = append(closed, z)
			}
		}
		if len(closed) == 0 {
			continue
		}
		sql := "t.zone=ANY(" + s.arg(closed) + "::text[])"
		if len(r.Prefixes) > 0 {
			like := make([]string, len(r.Prefixes))
			for i, p := range r.Prefixes {
				like[i] = p + "%"
			}
			sql += " AND " + numberSQL + " LIKE ANY(" + s.arg(like) + "::text[])"
		}
		s.hours += " AND NOT (" + sql + ")"
	}
	return s, nil
}

// fillZones writes down where new people live. Until then they are not called.
func (e *Engine) fillZones(campaign int64) {
	for range 20 {
		rows, err := e.DB.Sys.Query(e.ctx, "SELECT t.id,"+numberSQL+" FROM campaign_contacts t WHERE t.campaign_id=$1 AND t.zone IS NULL LIMIT 5000", campaign)
		if err != nil {
			return
		}
		ids, zs := []int64{}, []string{}
		var id int64
		var phone string
		pgx.ForEachRow(rows, []any{&id, &phone}, func() error {
			ids, zs = append(ids, id), append(zs, zones.Of(phone))
			return nil
		})
		if len(ids) > 0 {
			e.DB.Sys.Exec(e.ctx, "UPDATE campaign_contacts t SET zone=x.z FROM unnest($1::bigint[],$2::text[]) x(id,z) WHERE t.id=x.id", ids, zs)
		}
		if len(ids) < 5000 {
			return
		}
	}
}

func (c *campaign) order() string {
	o := map[string]string{"new": "t.added_at DESC,t.id DESC", "old": "t.added_at,t.id", "random": "random()", "score": "(SELECT k.score FROM contacts k WHERE k.id=t.contact_id) DESC NULLS LAST,t.attempts,t.id"}[c.Order]
	if o == "" {
		o = "t.attempts,t.next_attempt_at,t.id"
	}
	if c.Mix == "order" {
		o = "l.position,l.id," + o
	}
	return "(t.result='callback') DESC,t.priority DESC," + o
}

// split shares n calls between several parts, so that over time each gets its part. done counts the calls so far.
func split(n int, share, done map[int64]int) map[int64]int {
	out := map[int64]int{}
	ids := []int64{}
	for id, s := range share {
		if s > 0 {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for ; n > 0 && len(ids) > 0; n-- {
		best := ids[0]
		for _, id := range ids[1:] {
			if (done[id]+out[id]+1)*share[best] < (done[best]+out[best]+1)*share[id] {
				best = id
			}
		}
		out[best]++
	}
	return out
}

// take reserves up to n people. An agent who looks at a person first gives their id as user.
func (e *Engine) take(c *campaign, n int, user int64) ([]*lead, error) {
	rules := e.rules(c.Company)
	s, err := e.scope(c, rules, time.Now())
	if err != nil || s.shut {
		return nil, err
	}
	e.fillZones(c.ID)
	counts := e.mixed(c.ID)
	fresh := func(cond string, n int) []*lead { // the mix of new people and later tries
		if c.Fresh <= 0 {
			return e.pick(c, s, rules, cond, n, user)
		}
		parts := split(n, map[int64]int{-1: c.Fresh, -2: 100 - c.Fresh}, counts)
		a := e.pick(c, s, rules, cond+" AND t.calls=0", parts[-1], user)
		b := e.pick(c, s, rules, cond+" AND t.calls>0", n-len(a), user)
		out := append(a, b...)
		if len(out) < n {
			more := e.pick(c, s, rules, cond+" AND t.calls=0", n-len(out), user)
			a, out = append(a, more...), append(out, more...)
		}
		e.count(c.ID, -1, len(a))
		e.count(c.ID, -2, len(b))
		return out
	}
	if c.Mix != "share" {
		return fresh("", n), nil
	}
	share, last := map[int64]int{}, []int64{}
	rows, err := e.DB.Sys.Query(e.ctx, "SELECT l.id,l.share FROM dial_lists l WHERE l.campaign_id=$1"+listOn+" ORDER BY l.position,l.id", c.ID, c.TZ)
	if err != nil {
		return nil, err
	}
	var id int64
	var sh int
	pgx.ForEachRow(rows, []any{&id, &sh}, func() error {
		if share[id] = sh; sh == 0 {
			last = append(last, id)
		}
		return nil
	})
	out := []*lead{}
	for len(out) < n {
		parts := split(n-len(out), share, counts)
		if len(parts) == 0 {
			break
		}
		for id, k := range parts {
			got := fresh(" AND t.list_id="+strconv.FormatInt(id, 10), k)
			out = append(out, got...)
			e.count(c.ID, id, len(got))
			counts[id] += len(got)
			if len(got) < k { // empty for now: the others get its part
				delete(share, id)
			}
		}
	}
	for _, id := range last { // no share: only when nobody else is left
		if len(out) < n {
			out = append(out, fresh(" AND t.list_id="+strconv.FormatInt(id, 10), n-len(out))...)
		}
	}
	return out, nil
}

// mixed returns how many calls each list got since the start of the server. New people are -1, later tries -2.
func (e *Engine) mixed(campaign int64) map[int64]int {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[int64]int{}
	for k, v := range e.mix[campaign] {
		out[k] = v
	}
	return out
}

func (e *Engine) count(campaign, part int64, n int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.mix == nil {
		e.mix = map[int64]map[int64]int{}
	}
	m := e.mix[campaign]
	if m == nil {
		m = map[int64]int{}
		e.mix[campaign] = m
	}
	if m[part] += n; m[part] > 1000 { // the last hundreds count, not last year
		for k := range m {
			m[k] /= 2
		}
	}
}

// facts is what is known about the number that comes next.
type facts struct {
	blocked        bool // on the do-not-call list
	talking        bool // on a call with somebody here
	mine           int  // calls to this person today, by this campaign
	day, week      int  // calls to this number today and in the last 7 days, by all campaigns
	number         string
	zone, timezone string
}

// verdict says whether a call may leave now. until is when to look again, why is the reason for the panel.
func (c *campaign) verdict(f facts, rules []*rule, now time.Time) (why string, until time.Time) {
	loc, err := zones.Place(zones.Split(f.zone, c.TZ)[0])
	if err != nil {
		loc = time.UTC
	}
	t := now.In(loc)
	tomorrow := time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 1, 0, loc)
	switch {
	case f.blocked:
		return "dnc", now
	case f.talking:
		return "talking", now.Add(10 * time.Minute)
	case c.PerDay > 0 && f.mine >= c.PerDay:
		return "day", tomorrow
	}
	for _, r := range rules {
		if !r.fits(f.number) {
			continue
		}
		if r.Day > 0 && f.day >= r.Day {
			return "day", tomorrow
		}
		if r.Week > 0 && f.week >= r.Week {
			return "week", tomorrow
		}
	}
	return "", now
}

const factsSQL = `SELECT t.id,coalesce(t.contact_id,0),t.list_id,t.name,t.phone,t.alts,t.turn,coalesce(t.zone,''),t.attempts,t.calls,t.tally,t.data,l.caller_id,
	EXISTS (SELECT 1 FROM dnc d WHERE d.company_id=t.company_id AND d.phone=x.n),
	EXISTS (SELECT 1 FROM calls k WHERE k.company_id=t.company_id AND k.ended_at IS NULL AND k.started_at>now()-interval '6 hours' AND (k.to_number=x.n OR k.from_number=x.n)),
	(SELECT count(*) FROM calls k WHERE k.company_id=t.company_id AND k.campaign_id=t.campaign_id AND k.to_number=ANY(t.alts||t.phone) AND k.started_at>=z.day AND k.result<>ALL('{no_balance,failed,bad_number}')),
	y.day,y.week
	FROM campaign_contacts t JOIN dial_lists l ON l.id=t.list_id CROSS JOIN LATERAL (SELECT ` + numberSQL + ` AS n,coalesce(nullif(split_part(t.zone,'|',1),''),$2) AS tz) x CROSS JOIN LATERAL (SELECT date_trunc('day',now() AT TIME ZONE x.tz) AT TIME ZONE x.tz AS day) z
	CROSS JOIN LATERAL (SELECT count(*) FILTER (WHERE k.started_at>=z.day) AS day,count(*) AS week FROM calls k WHERE k.company_id=t.company_id AND k.to_number=x.n AND k.campaign_id IS NOT NULL AND k.started_at>now()-interval '7 days' AND k.result<>ALL('{no_balance,failed,bad_number}')) y
	WHERE t.id=ANY($1)`

func (e *Engine) pick(c *campaign, s *scope, rules []*rule, cond string, n int, user int64) []*lead {
	out := []*lead{}
	for round := 0; round < 6 && len(out) < n; round++ {
		more, seen, err := e.pickOnce(c, s, rules, cond, n-len(out), user)
		if err != nil {
			slog.Error("dialer", "campaign", c.ID, "error", err)
			break
		}
		if out = append(out, more...); seen == 0 {
			break
		}
	}
	return out
}

func (e *Engine) pickOnce(c *campaign, s *scope, rules []*rule, cond string, n int, user int64) (out []*lead, seen int, err error) {
	tx, err := e.DB.Sys.Begin(e.ctx)
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback(e.ctx)
	filter := ""
	if s.filter != "" {
		filter = " AND " + s.filter
	}
	rows, err := tx.Query(e.ctx, "SELECT t.id"+leadsFrom+listOn+" AND t.status='pending' AND t.next_attempt_at<=now() AND t.zone IS NOT NULL"+filter+s.hours+cond+" ORDER BY "+c.order()+fmt.Sprintf(" LIMIT %d FOR UPDATE OF t SKIP LOCKED", max(n, 0)), s.args...)
	if err != nil {
		return nil, 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil || len(ids) == 0 {
		return nil, 0, err
	}
	if rows, err = tx.Query(e.ctx, factsSQL, ids, c.TZ); err != nil {
		return nil, 0, err
	}
	type seenLead struct {
		*lead
		facts
	}
	all := []seenLead{}
	for rows.Next() {
		l, f := &lead{}, facts{}
		var data map[string]any
		if err = rows.Scan(&l.id, &l.contact, &l.list, &l.name, &l.phone, &l.alts, &l.turn, &l.zone, &l.attempts, &l.calls, &l.tally, &data, &l.caller, &f.blocked, &f.talking, &f.mine, &f.day, &f.week); err != nil {
			rows.Close()
			return nil, 0, err
		}
		l.vars = map[string]string{}
		for k, v := range data {
			l.vars[k] = fmt.Sprint(v)
		}
		f.number, f.zone = l.number(), l.zone
		l.vars["name"], l.vars["phone"] = l.name, f.number
		all = append(all, seenLead{l, f})
	}
	rows.Close()
	now := time.Now()
	for _, x := range all {
		why, until := c.verdict(x.facts, rules, now)
		switch {
		case why == "dnc":
			if c.Alt != "off" && x.drop() {
				err = e.keep(tx, x.lead, "pending", 0, "")
			} else {
				_, err = tx.Exec(e.ctx, "UPDATE campaign_contacts SET status='dnc',result='do not call',waits='' WHERE id=$1", x.id)
			}
		case why != "":
			_, err = tx.Exec(e.ctx, "UPDATE campaign_contacts SET next_attempt_at=$2,waits=$3 WHERE id=$1", x.id, until, why)
		case user != 0:
			_, err = tx.Exec(e.ctx, "UPDATE campaign_contacts SET locked_by=$2,next_attempt_at=now()+interval '10 minutes',waits='' WHERE id=$1", x.id, user)
			out = append(out, x.lead)
		default:
			x.begin(c)
			_, err = tx.Exec(e.ctx, "UPDATE campaign_contacts SET status='dialing',attempts=$2,calls=$3,last_at=now(),waits='' WHERE id=$1", x.id, x.attempts, x.calls)
			out = append(out, x.lead)
		}
		if err != nil {
			return nil, 0, err
		}
	}
	return out, len(all), tx.Commit(e.ctx)
}

// begin counts a call. All numbers of a person, one after the other, are one try.
func (l *lead) begin(c *campaign) {
	l.calls++
	if c.Alt != "next" || l.turn == 0 {
		l.attempts++
	}
}

// keep stores the numbers and counters of a person. Another entry may have the number already: then this one ends.
func (e *Engine) keep(tx pgx.Tx, l *lead, status string, wait int, result string) error {
	if l.tally == nil {
		l.tally = map[string]int{}
	}
	sp, err := tx.Begin(e.ctx)
	if err != nil {
		return err
	}
	_, err = sp.Exec(e.ctx, `UPDATE campaign_contacts SET phone=$2,alts=$3,turn=$4,attempts=$5,calls=$6,tally=$7,status=$8,next_attempt_at=now()+make_interval(mins=>$9),result=coalesce(nullif($10,''),result),locked_by=NULL,waits='',
		zone=CASE WHEN phone=$2 AND turn=$4 AND alts=$3 THEN zone END WHERE id=$1`, l.id, l.phone, l.alts, l.turn, l.attempts, l.calls, l.tally, status, wait, result)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		sp.Rollback(e.ctx)
		_, err = tx.Exec(e.ctx, "UPDATE campaign_contacts SET status='failed',result='double',locked_by=NULL,waits='' WHERE id=$1", l.id)
		return err
	}
	if err != nil {
		sp.Rollback(e.ctx)
		return err
	}
	return sp.Commit(e.ctx)
}

// callers returns the caller IDs that a campaign may still use now, the least used first.
func (e *Engine) callers(c *campaign) (free []string, used map[string]int) {
	used = map[string]int{}
	rows, err := e.DB.Sys.Query(e.ctx, "SELECT from_number,count(*) FROM calls WHERE company_id=$1 AND campaign_id IS NOT NULL AND direction='outbound' AND started_at>=date_trunc('day',now() AT TIME ZONE $2) AT TIME ZONE $2 GROUP BY 1", c.Company, c.TZ)
	if err != nil {
		return c.Callers, used
	}
	var n string
	var k int
	pgx.ForEachRow(rows, []any{&n, &k}, func() error { used[strings.TrimPrefix(n, "+")] += k; return nil })
	for _, x := range e.fitCallers(c.Company, c.Callers) {
		if c.CallerMax == 0 || used[strings.TrimPrefix(x, "+")] < c.CallerMax {
			free = append(free, x)
		}
	}
	slices.SortStableFunc(free, func(a, b string) int { return used[strings.TrimPrefix(a, "+")] - used[strings.TrimPrefix(b, "+")] })
	return free, used
}

// nearest picks the number that looks most like the one being called.
func nearest(list []string, phone string) (best string) {
	most := 0
	for _, x := range list {
		n, i := strings.TrimPrefix(x, "+"), 0
		for i < len(n) && i < len(phone) && n[i] == phone[i] {
			i++
		}
		if i > most {
			best, most = x, i
		}
	}
	return
}

// CampaignState explains what a campaign can do now, and why nobody is called when nobody is.
func (e *Engine) CampaignState(company, id int64) (map[string]any, error) {
	cs := e.campaigns("id=$1 AND company_id=$2", id, company)
	if len(cs) == 0 {
		return nil, pgx.ErrNoRows
	}
	c, now := cs[0], time.Now()
	rules := e.rules(company)
	s, err := e.scope(c, rules, now)
	out, why := map[string]any{}, []map[string]string{}
	say := func(level, text, fix string) {
		why = append(why, map[string]string{"level": level, "text": text, "path": fix})
	}
	if err != nil {
		say("bad", "The conditions of this campaign use a field that does not exist anymore. Nobody is called until you change them.", "")
		s = &scope{args: []any{c.ID, c.TZ}, base: 2}
	}
	e.fillZones(c.ID)
	filter, open := "true", "true"+s.hours
	if s.filter != "" {
		filter = s.filter
	}
	if s.shut {
		open = "false" + s.hours
	}
	var n struct{ total, pending, ready, later, limit, talking, shut, out, off, dialing, done, failed, dnc, people, double int }
	const on = "(l.active AND (l.expires_on IS NULL OR l.expires_on>=(now() AT TIME ZONE $2)::date))"
	due := "t.status='pending' AND " + on + " AND " + filter
	err = e.DB.Sys.QueryRow(e.ctx, `SELECT count(*),count(*) FILTER (WHERE t.status='pending'),count(*) FILTER (WHERE `+due+` AND t.next_attempt_at<=now() AND `+open+`),count(*) FILTER (WHERE `+due+` AND t.next_attempt_at>now() AND t.waits=''),
		count(*) FILTER (WHERE `+due+` AND t.next_attempt_at>now() AND t.waits IN ('day','week')),count(*) FILTER (WHERE `+due+` AND t.next_attempt_at>now() AND t.waits='talking'),count(*) FILTER (WHERE `+due+` AND t.next_attempt_at<=now() AND NOT (`+open+`)),
		count(*) FILTER (WHERE t.status='pending' AND `+on+` AND NOT `+filter+`),count(*) FILTER (WHERE t.status='pending' AND NOT `+on+`),count(*) FILTER (WHERE t.status='dialing'),count(*) FILTER (WHERE t.status='done'),count(*) FILTER (WHERE t.status='failed'),count(*) FILTER (WHERE t.status='dnc'),count(*) FILTER (WHERE t.calls>0)`+leadsFrom, s.args...).
		Scan(&n.total, &n.pending, &n.ready, &n.later, &n.limit, &n.talking, &n.shut, &n.out, &n.off, &n.dialing, &n.done, &n.failed, &n.dnc, &n.people)
	if err != nil {
		return nil, err
	}
	e.DB.Sys.QueryRow(e.ctx, "SELECT count(*) FROM campaign_contacts t JOIN dial_lists l ON l.id=t.list_id WHERE l.campaign_id=$1 AND t.campaign_id IS NULL", c.ID).Scan(&n.double)
	out["counts"] = map[string]int{"total": n.total, "pending": n.pending, "ready": n.ready, "later": n.later, "limit": n.limit, "talking": n.talking, "shut": n.shut, "out": n.out, "off": n.off, "dialing": n.dialing, "done": n.done, "failed": n.failed, "dnc": n.dnc, "called": n.people, "double": n.double}
	var next *time.Time
	e.DB.Sys.QueryRow(e.ctx, "SELECT min(t.next_attempt_at)"+leadsFrom+" AND "+due+" AND t.next_attempt_at>now()", s.args[:s.base]...).Scan(&next)
	out["next_at"] = next

	// Where the people are, and what time it is there.
	places := []map[string]any{}
	if rows, err := e.DB.Sys.Query(e.ctx, "SELECT coalesce(t.zone,''),count(*)"+leadsFrom+" AND t.status='pending' AND $2::text<>'' GROUP BY 1 ORDER BY 2 DESC LIMIT 12", c.ID, c.TZ); err == nil {
		var z string
		var k int
		pgx.ForEachRow(rows, []any{&z, &k}, func() error {
			first := zones.Main(z, c.TZ)
			t := now
			if loc, err := zones.Place(first); err == nil {
				t = now.In(loc)
			}
			is := InWindow(now, c.TZ, c.From, c.To, c.Days)
			if c.ByZone {
				is = inZones(now, z, c.TZ, c.From, c.To, c.Days)
			}
			for _, r := range rules {
				is = is && (len(r.Prefixes) > 0 || r.open(now, z, c.TZ))
			}
			places = append(places, map[string]any{"zone": first, "known": z != "", "more": strings.Count(z, "|"), "people": k, "time": t.Format("15:04"), "open": is})
			return nil
		})
	}
	out["zones"] = places

	ready, signed := 0, 0
	var dead error
	if c.Mode == "ai" {
		if dead = errors.New("choose the AI agent that calls"); c.Agent != nil && e.AIRoom != nil {
			ready, dead = e.AIRoom(e.ctx, company, *c.Agent)
		}
	} else if c.Queue != nil && c.Mode != "broadcast" {
		if q := e.queue(*c.Queue); q != nil {
			e.loadMembers(q)
			e.mu.Lock()
			ready = len(e.candidates(q, nil, true))
			e.mu.Unlock()
		}
		e.DB.Sys.QueryRow(e.ctx, "SELECT count(*) FROM queue_members WHERE queue_id=$1 AND signed_in", *c.Queue).Scan(&signed)
	}
	out["agents"] = map[string]int{"ready": ready, "signed": signed}

	left, bills := e.left(company, 0)
	free, _ := e.callers(c)
	many := func(k int, one, more string) string {
		if k == 1 {
			return "1 " + one
		}
		return strconv.Itoa(k) + " " + more
	}
	switch {
	case n.total == 0:
		say("warn", "This campaign has no people yet. Add a list.", "/lead-lists")
	case n.pending == 0 && n.dialing == 0:
		say("info", "Everybody in the lists is finished. Add people, or call a list again.", "/lead-lists")
	}
	if c.StartAt != nil && now.Before(*c.StartAt) {
		say("info", "It begins later, at the time you set.", "")
	}
	if c.StopAt != nil && now.After(*c.StopAt) {
		say("warn", "The last day of this campaign is over.", "")
	}
	if c.Schedule != nil {
		if is, known := e.openNow(company, *c.Schedule); known && !is {
			say("info", "You are closed now, and this campaign keeps to your opening hours.", "/opening-hours")
		}
	}
	if n.pending > 0 {
		switch {
		case n.ready == 0 && n.shut > 0:
			say("info", "It is not the time to call where these people live: "+many(n.shut, "person waits", "people wait")+" for the calling hours.", "/calling-rules")
		case n.ready == 0 && n.later > 0:
			say("info", many(n.later, "person waits", "people wait")+" for the next try.", "")
		}
		if n.limit > 0 {
			say("info", many(n.limit, "person was", "people were")+" called as often as allowed. The next call is on another day.", "/calling-rules")
		}
		if n.out > 0 {
			say("info", many(n.out, "person does", "people do")+" not fit the conditions of this campaign, so nobody calls them.", "")
		}
		if n.off > 0 {
			say("info", many(n.off, "person is", "people are")+" in lists that are switched off or over.", "/lead-lists")
		}
	}
	if n.double > 0 {
		say("info", many(n.double, "person is", "people are")+" in more than one list of this campaign. They are called once.", "")
	}
	if dead != nil {
		say("bad", "The AI cannot call: "+strings.TrimRight(dead.Error(), ".")+".", "/phone-agents")
	} else if c.Mode == "ai" && ready == 0 && n.pending > 0 {
		say("info", "All lines of the AI agent are busy right now.", "")
	}
	if c.Mode != "broadcast" && c.Mode != "ai" && c.Queue != nil && n.pending > 0 {
		if signed == 0 {
			say("warn", "Nobody is signed in to the queue of this campaign.", "/queue-agents")
		} else if ready == 0 && c.Mode != "preview" {
			say("info", "No agent is free right now.", "")
		}
	}
	if b := e.callerBook(company); b.on {
		own := c.Callers
		if len(own) == 0 {
			own = []string{c.Caller}
		}
		rest := 0
		for _, n := range own {
			if x := b.of(n); x != nil && !b.fit(x) {
				rest++
			}
		}
		if !e.someCaller(c) {
			say("bad", "Every caller number rests or made its calls for today, so nobody is called.", "/caller-numbers")
		} else if rest == len(own) {
			n, _ := e.CallerFor(company, own[0], "")
			say("info", "The caller number of this campaign rests. "+n+" calls instead.", "/caller-numbers")
		} else if rest > 0 {
			say("info", many(rest, "caller number", "caller numbers")+" of this campaign cannot call now. The others go on.", "/caller-numbers")
		}
		if rest == len(own) {
			free = own // said above
		}
	}
	if len(c.Callers) > 0 && len(free) == 0 {
		say("warn", "All caller IDs of this campaign made as many calls today as you allow.", "")
	}
	if bills && left <= 0 {
		say("bad", "The balance is used up, so no call can leave.", "/billing")
	}
	out["why"] = why
	return out, nil
}

// LeadPeople counts who a campaign would call with these conditions, before they are saved.
func (e *Engine) LeadPeople(company, id int64, filter json.RawMessage) (fit, all int, err error) {
	cs := e.campaigns("id=$1 AND company_id=$2", id, company)
	if len(cs) == 0 {
		return 0, 0, pgx.ErrNoRows
	}
	c := cs[0]
	c.Filter = filter
	s, err := e.scope(c, nil, time.Now())
	if err != nil {
		return 0, 0, err
	}
	if s.filter == "" {
		s.filter = "true"
	}
	err = e.DB.Sys.QueryRow(e.ctx, "SELECT count(*) FILTER (WHERE "+s.filter+"),count(*)"+leadsFrom+" AND t.status='pending'"+listOn, s.args[:s.base]...).Scan(&fit, &all)
	return
}
