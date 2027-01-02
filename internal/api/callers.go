package api

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/pbx"
)

// Caller numbers wear out: phone companies mark numbers that call much, and people stop answering them.
// The company says when a number rests. internal/pbx/callers.go lets another number step in.

const (
	callersMod = "dialer|robocall|outreach"
	callersSee = "telephony.view|campaigns.edit"
)

type callerRules struct {
	On        bool   `json:"enabled"`
	Days      int    `json:"days"`
	MinCalls  int    `json:"min_calls"`
	Low       int    `json:"low"`
	Fall      int    `json:"fall"`
	Short     int    `json:"short"`
	RestDays  int    `json:"rest_days"`
	Longer    bool   `json:"longer"`
	DayCalls  int    `json:"day_calls"`
	Warm      bool   `json:"warm"`
	WarmCalls int    `json:"warm_calls"`
	None      string `json:"none"`
}

const callerCols = "enabled,days,min_calls,low,fall,short,rest_days,longer,day_calls,warm,warm_calls,none"

func (c *callerRules) into() []any {
	return []any{&c.On, &c.Days, &c.MinCalls, &c.Low, &c.Fall, &c.Short, &c.RestDays, &c.Longer, &c.DayCalls, &c.Warm, &c.WarmCalls, &c.None}
}

func (s *Server) callerRules(ctx context.Context, company int64) (*callerRules, error) {
	c := &callerRules{Days: 7, MinCalls: 50, Low: 10, Fall: 40, Short: 50, RestDays: 7, Longer: true, WarmCalls: 30, None: "go"}
	err := s.DB.Sys.QueryRow(ctx, "SELECT "+callerCols+" FROM caller_rules WHERE company_id=$1", company).Scan(c.into()...)
	if db.NotFound(err) {
		err = nil
	}
	return c, err
}

// callerCount is how the calls of a number went: in the days that count, and in the 30 days before them.
type callerCount struct {
	Calls, People, Short          int
	BeforeCalls, BeforePeople     int
	Today, Failed                 int
	rate, rateBefore, shortShare_ *float64
}

func percent(a, b int) *float64 {
	if b == 0 {
		return nil
	}
	v := math.Round(1000*float64(a)/float64(b)) / 10
	return &v
}

// tired says why a number has to rest, or "".
func (c *callerRules) tired(n *callerCount) string {
	if n.Calls < c.MinCalls {
		return ""
	}
	rate := 100 * float64(n.People) / float64(n.Calls)
	switch {
	case c.Low > 0 && rate < float64(c.Low):
		return "low"
	case c.Fall > 0 && n.BeforeCalls >= c.MinCalls && n.BeforePeople > 0 && rate < 100*float64(n.BeforePeople)/float64(n.BeforeCalls)*(1-float64(c.Fall)/100):
		return "fall"
	case c.Short > 0 && n.People >= 20 && 100*float64(n.Short)/float64(n.People) >= float64(c.Short):
		return "short"
	}
	return ""
}

// callerCounts looks at the automatic calls of all numbers of a company. Calls before the last rest of a number do not count anymore.
func (s *Server) callerCounts(ctx context.Context, company int64, days int, tz string) (map[string]*callerCount, error) {
	const rang, yes = "c.result NOT IN ('failed','no_balance')", "c.answered_at IS NOT NULL AND c.result NOT IN ('machine','failed','no_balance')"
	rows, err := s.DB.Sys.Query(ctx, `SELECT x.number,count(*) FILTER (WHERE x.now AND x.rang),count(*) FILTER (WHERE x.now AND x.yes),count(*) FILTER (WHERE x.now AND x.yes AND x.short),
		count(*) FILTER (WHERE x.old AND x.rang),count(*) FILTER (WHERE x.old AND x.yes),count(*) FILTER (WHERE x.today),count(*) FILTER (WHERE x.now AND x.result='failed')
		FROM (SELECT ltrim(c.from_number,'+') AS number,c.result,`+rang+` AS rang,`+yes+` AS yes,c.ended_at-c.answered_at<interval '6 seconds' AS short,
			c.started_at>=greatest(now()-make_interval(days=>$2::int),coalesce(s.fresh_at,'-infinity')) AS now,c.started_at<now()-make_interval(days=>$2::int) AS old,c.started_at>=date_trunc('day',now() AT TIME ZONE $3) AT TIME ZONE $3 AS today
			FROM calls c LEFT JOIN caller_states s ON s.company_id=c.company_id AND s.number=ltrim(c.from_number,'+')
			WHERE c.company_id=$1 AND c.direction='outbound' AND c.source IN ('campaign','order','robo') AND c.ended_at IS NOT NULL AND c.from_number<>'' AND c.started_at>=now()-make_interval(days=>$2::int+30)) x GROUP BY 1`, company, days, tz)
	if err != nil {
		return nil, err
	}
	out := map[string]*callerCount{}
	var n string
	var c callerCount
	_, err = pgx.ForEachRow(rows, []any{&n, &c.Calls, &c.People, &c.Short, &c.BeforeCalls, &c.BeforePeople, &c.Today, &c.Failed}, func() error {
		x := c
		x.rate, x.rateBefore, x.shortShare_ = percent(x.People, x.Calls), percent(x.BeforePeople, x.BeforeCalls), percent(x.Short, x.People)
		out[n] = &x
		return nil
	})
	return out, err
}

// callerWhy are the words for people.
func callerWhy(why string, n *callerCount) string {
	p := func(v *float64) string {
		if v == nil {
			return "0%"
		}
		return fmt.Sprintf("%g%%", *v)
	}
	switch why {
	case "low":
		return "Only " + p(n.rate) + " of its calls are answered"
	case "fall":
		return "Answered calls fell from " + p(n.rateBefore) + " to " + p(n.rate)
	case "short":
		return p(n.shortShare_) + " of the people hang up at once"
	}
	return "Somebody of the team let it rest"
}

// rest lets a number rest. days 0: as the rules say.
func (s *Server) restCaller(ctx context.Context, company int64, number, why string, days int, c *callerRules, n *callerCount, user int64) (time.Time, error) {
	if days == 0 {
		days = c.RestDays
		if c.Longer {
			var k int
			if err := s.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM caller_rests WHERE company_id=$1 AND number=$2 AND why<>'hand' AND began_at>now()-interval '90 days'", company, number).Scan(&k); err != nil {
				return time.Time{}, err
			}
			days = min(max(60, c.RestDays), days<<min(k, 6))
		}
	}
	if n == nil {
		n = &callerCount{}
	}
	until := time.Now().Add(time.Duration(days) * 24 * time.Hour)
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE caller_rests SET ended_at=now() WHERE company_id=$1 AND number=$2 AND ended_at IS NULL", company, number); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO caller_rests(company_id,number,until,why,calls,rate,rate_before,short,by_user) VALUES($1,$2,$3,$4,$5,$6,$7,$8,nullif($9::bigint,0))", company, number, until, why, n.Calls, n.rate, n.rateBefore, n.shortShare_, user); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO caller_states(company_id,number,state,until,why,by_user) VALUES($1,$2,'rest',$3,$4,nullif($5::bigint,0))
			ON CONFLICT (company_id,number) DO UPDATE SET state='rest',until=$3,why=$4,by_user=nullif($5::bigint,0),since=now()`, company, number, until, why, user)
		return err
	})
	s.callersChanged(company)
	return until, err
}

func (s *Server) callersChanged(company int64) {
	if s.PBX != nil {
		s.PBX.ForgetCallers(company)
	}
	s.changed("caller_numbers", company)
}

// backCaller ends a rest. The number starts slowly when the company wants that.
func (s *Server) backCaller(ctx context.Context, company int64, number, state string) error {
	if _, err := s.DB.Sys.Exec(ctx, "UPDATE caller_rests SET ended_at=now() WHERE company_id=$1 AND number=$2 AND ended_at IS NULL", company, number); err != nil {
		return err
	}
	_, err := s.DB.Sys.Exec(ctx, `INSERT INTO caller_states(company_id,number,state) VALUES($1,$2,$3) ON CONFLICT (company_id,number) DO UPDATE SET fresh_at=CASE WHEN caller_states.state='rest' THEN now() ELSE caller_states.fresh_at END,
		warm_from=CASE WHEN caller_states.state='rest' AND EXISTS(SELECT 1 FROM caller_rules r WHERE r.company_id=$1 AND r.enabled AND r.warm) THEN (now() AT TIME ZONE (SELECT timezone FROM companies WHERE id=$1))::date ELSE caller_states.warm_from END,state=$3,until=NULL,why='',by_user=NULL,since=now()`, company, number, state)
	s.callersChanged(company)
	return err
}

func (s *Server) callerTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT s.company_id,s.number FROM caller_states s JOIN companies c ON c.id=s.company_id WHERE s.state='rest' AND s.until<=now() AND c.status<>'suspended'")
	if err != nil {
		slog.Error("caller numbers", "err", err)
		return
	}
	type one struct {
		Company int64
		Number  string
	}
	over, err := pgx.CollectRows(rows, pgx.RowToStructByPos[one])
	for _, x := range over {
		if err = s.backCaller(ctx, x.Company, x.Number, "ok"); err != nil {
			slog.Error("caller numbers", "err", err)
			continue
		}
		s.Emit(x.Company, "number.back", M{"number": x.Number, "label": s.callerLabel(ctx, x.Company, x.Number)})
	}
	rows, err = s.DB.Sys.Query(ctx, "SELECT r.company_id,c.timezone FROM caller_rules r JOIN companies c ON c.id=r.company_id WHERE r.enabled AND c.status<>'suspended' AND c.modules && ARRAY['dialer','robocall','outreach'] ORDER BY 1")
	if err != nil {
		slog.Error("caller numbers", "err", err)
		return
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[one])
	if err != nil {
		slog.Error("caller numbers", "err", err)
	}
	for _, x := range l {
		if err := s.lookAtCallers(ctx, x.Company, x.Number); err != nil {
			slog.Error("caller numbers", "company", x.Company, "err", err)
		}
	}
}

func (s *Server) callerLabel(ctx context.Context, company int64, number string) (l string) {
	s.DB.Sys.QueryRow(ctx, "SELECT label FROM numbers WHERE company_id=$1 AND number=$2", company, number).Scan(&l)
	return
}

func (s *Server) lookAtCallers(ctx context.Context, company int64, tz string) error {
	c, err := s.callerRules(ctx, company)
	if err != nil || !c.On {
		return err
	}
	if c.Warm { // numbers that came after the rules, and that never called
		if _, err = s.DB.Sys.Exec(ctx, `INSERT INTO caller_states(company_id,number,warm_from) SELECT n.company_id,n.number,(now() AT TIME ZONE $2)::date FROM numbers n WHERE n.company_id=$1 AND n.created_at>now()-interval '14 days'
			AND NOT EXISTS (SELECT 1 FROM calls c WHERE c.company_id=$1 AND c.direction='outbound' AND c.from_number=n.number) ON CONFLICT DO NOTHING`, company, tz); err != nil {
			return err
		}
	}
	got, err := s.callerCounts(ctx, company, c.Days, tz)
	if err != nil {
		return err
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT number,state FROM caller_states WHERE company_id=$1 AND state<>'ok'", company)
	if err != nil {
		return err
	}
	var number, state string
	if _, err = pgx.ForEachRow(rows, []any{&number, &state}, func() error { delete(got, number); return nil }); err != nil {
		return err
	}
	for number, n := range got {
		why := c.tired(n)
		if why == "" {
			continue
		}
		until, err := s.restCaller(ctx, company, number, why, 0, c, n, 0)
		if err != nil {
			return err
		}
		instead := ""
		if s.PBX != nil {
			if x, ok := s.PBX.CallerFor(company, number, ""); ok && x != number {
				instead = x
			}
		}
		text := callerWhy(why, n)
		s.Hub.ToPerm(company, "telephony.edit", "notice", M{"text": plus(number) + " rests. " + text + ".", "kind": "info", "path": "/caller-numbers"})
		s.Emit(company, "number.resting", M{"number": number, "label": s.callerLabel(ctx, company, number), "reason": why, "text": text, "until": until, "calls": n.Calls, "answered_percent": n.rate, "answered_percent_before": n.rateBefore, "instead": instead})
	}
	return nil
}

var callerRe = regexp.MustCompile(`^[0-9]{3,15}$`)

// callerList is every number that calls, or could.
func (s *Server) callerList(ctx context.Context, company int64) (M, error) {
	c, err := s.callerRules(ctx, company)
	if err != nil {
		return nil, err
	}
	var tz string
	if err = s.DB.Sys.QueryRow(ctx, "SELECT timezone FROM companies WHERE id=$1", company).Scan(&tz); err != nil {
		return nil, err
	}
	got, err := s.callerCounts(ctx, company, c.Days, tz)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Sys.Query(ctx, `SELECT coalesce(n.number,s.number) AS number,n.id,coalesce(n.label,'') AS label,n.dest_type,n.ends_on::text,(SELECT t.name FROM trunks t WHERE t.id=n.trunk_id) AS trunk,coalesce(s.state,'ok') AS state,s.until,s.why,s.since,s.day_calls,s.warm_from::text,
			CASE WHEN s.warm_from IS NOT NULL THEN (now() AT TIME ZONE $2)::date-s.warm_from END AS warm_day,(SELECT u.name FROM users u WHERE u.id=s.by_user) AS by_name,
			(SELECT count(*) FROM caller_rests r WHERE r.company_id=$1 AND r.number=coalesce(n.number,s.number) AND r.why<>'hand' AND r.began_at>now()-interval '90 days') AS rests
		FROM (SELECT * FROM numbers WHERE company_id=$1) n FULL JOIN (SELECT * FROM caller_states WHERE company_id=$1) s ON s.number=n.number`, company, tz)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(rows, pgx.RowToMap)
	if err != nil {
		return nil, err
	}
	out := []M{}
	add := func(m M) {
		n := m["number"].(string)
		x := got[n]
		if x == nil {
			x = &callerCount{}
		}
		most := c.DayCalls
		if v, ok := m["day_calls"].(int32); ok {
			most = int(v)
		}
		if d, ok := m["warm_day"].(int32); ok && c.On && c.Warm {
			full := most
			if most = pbx.WarmLimit(int(d), c.WarmCalls, full); most != full {
				m["warming"] = true
			}
		}
		if !c.On && m["day_calls"] == nil {
			most = 0
		}
		m["most"], m["today"], m["calls"], m["people"], m["rate"], m["rate_before"], m["short"], m["failed"] = most, x.Today, x.Calls, x.People, x.rate, x.rateBefore, x.shortShare_, x.Failed
		m["tired"] = c.tired(x)
		if x.Calls < c.MinCalls {
			m["few"] = true
		}
		delete(got, n)
		out = append(out, m)
	}
	for _, m := range l {
		if m["dest_type"] == "fax" && m["state"] == "ok" && got[m["number"].(string)] == nil { // only for faxes
			continue
		}
		add(m)
	}
	rest := []string{}
	for n := range got { // typed into a campaign by hand
		rest = append(rest, n)
	}
	for _, n := range rest {
		add(M{"number": n, "state": "ok", "label": "", "rests": int64(0)})
	}
	uses, err := s.callerUses(ctx, company)
	if err != nil {
		return nil, err
	}
	for _, m := range out {
		m["uses"] = uses[m["number"].(string)]
	}
	slices.SortFunc(out, func(a, b M) int {
		if d := b["calls"].(int) - a["calls"].(int); d != 0 {
			return d
		}
		return strings.Compare(a["number"].(string), b["number"].(string))
	})
	return M{"rules": c, "rows": out}, nil
}

// callerPlaces are the settings that name a number to call with.
var callerPlaces = []struct{ kind, table, name, where, path string }{
	{"campaign", "campaigns", "name", "status<>'finished'", "/campaigns/"},
	{"list", "dial_lists", "name", "true", "/lead-lists/"},
	{"order", "robocall_templates", "name", "true", "/call-scripts?open="},
	{"client", "clients", "name", "true", "/customers/"},
}

func (s *Server) callerUses(ctx context.Context, company int64) (map[string][]M, error) {
	q := "SELECT 'campaign' AS kind,id,name,ltrim(x,'+') AS number FROM campaigns,unnest(callers) x WHERE company_id=$1 AND status<>'finished' UNION SELECT 'robo',id,name,ltrim(content->>'caller_id','+') FROM outreach WHERE company_id=$1 AND channel='call' AND status NOT IN ('done','finished','cancelled') AND content->>'caller_id'<>''"
	for _, p := range callerPlaces {
		q += " UNION SELECT '" + p.kind + "',id," + p.name + ",ltrim(caller_id,'+') FROM " + p.table + " WHERE company_id=$1 AND caller_id<>'' AND " + p.where
	}
	rows, err := s.DB.Sys.Query(ctx, q+" ORDER BY 1,3", company)
	if err != nil {
		return nil, err
	}
	out := map[string][]M{}
	var kind, name, number string
	var id int64
	_, err = pgx.ForEachRow(rows, []any{&kind, &id, &name, &number}, func() error {
		out[number] = append(out[number], M{"kind": kind, "id": id, "name": name})
		return nil
	})
	return out, err
}

func (s *Server) callerRoutes() {
	h := s.handle
	ready := func(id *Ident) error {
		if !id.moduleOn(callersMod) {
			return forbidden()
		}
		return nil
	}
	number := func(r *http.Request) (string, error) {
		n := strings.TrimPrefix(r.PathValue("number"), "+")
		if !callerRe.MatchString(n) {
			return "", notFound()
		}
		return n, nil
	}
	h("GET /api/caller-rules", callersSee, func(r *http.Request, id *Ident) (any, error) {
		if err := ready(id); err != nil {
			return nil, err
		}
		return s.callerRules(r.Context(), id.Company)
	})
	h("PUT /api/caller-rules", "telephony.edit", func(r *http.Request, id *Ident) (any, error) {
		if err := ready(id); err != nil {
			return nil, err
		}
		c, err := s.callerRules(r.Context(), id.Company)
		if err != nil {
			return nil, err
		}
		if err = body(r, c); err != nil {
			return nil, err
		}
		for _, x := range []struct {
			f         string
			v, lo, hi int
		}{{"days", c.Days, 1, 30}, {"min_calls", c.MinCalls, 10, 10000}, {"low", c.Low, 0, 90}, {"fall", c.Fall, 0, 95}, {"short", c.Short, 0, 100}, {"rest_days", c.RestDays, 1, 90}, {"day_calls", c.DayCalls, 0, 100000}, {"warm_calls", c.WarmCalls, 1, 10000}} {
			if x.v < x.lo || x.v > x.hi {
				return nil, badField(x.f, fmt.Sprintf("Enter a number from %d to %d.", x.lo, x.hi))
			}
		}
		if c.None != "go" && c.None != "wait" {
			return nil, badField("none", "Choose from the list.")
		}
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			_, err := tx.Exec(r.Context(), "INSERT INTO caller_rules(company_id,"+callerCols+") VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) ON CONFLICT (company_id) DO UPDATE SET ("+callerCols+",updated_at)=($2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,now())", append([]any{id.Company}, c.into()...)...)
			return err
		})
		if err != nil {
			return nil, err
		}
		s.audit(r, id, "changed", "caller_rules", itoa(id.Company), c)
		s.callersChanged(id.Company)
		wake(s.callerWake)
		return c, nil
	})
	h("GET /api/caller-numbers", callersSee, func(r *http.Request, id *Ident) (any, error) {
		if err := ready(id); err != nil {
			return nil, err
		}
		return s.callerList(r.Context(), id.Company)
	})
	h("GET /api/caller-numbers/{number}", callersSee, func(r *http.Request, id *Ident) (any, error) {
		if err := ready(id); err != nil {
			return nil, err
		}
		n, err := number(r)
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		all, err := s.callerList(ctx, id.Company)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(all["rows"].([]M), func(m M) bool { return m["number"] == n })
		if i < 0 {
			return nil, notFound()
		}
		out := all["rows"].([]M)[i]
		if out["series"], err = db.List(ctx, s.DB.Sys, `SELECT to_char(d,'YYYY-MM-DD') AS t,count(c.id) FILTER (WHERE c.answered_at IS NOT NULL AND c.result<>'machine') AS people,count(c.id) FILTER (WHERE c.answered_at IS NULL OR c.result='machine') AS missed
			FROM (SELECT timezone FROM companies WHERE id=$1) w(tz) CROSS JOIN LATERAL generate_series((now() AT TIME ZONE w.tz)::date-41,(now() AT TIME ZONE w.tz)::date,'1 day') d
			LEFT JOIN calls c ON c.company_id=$1 AND c.direction='outbound' AND c.source IN ('campaign','order','robo') AND c.from_number IN ($2,'+'||$2) AND c.ended_at IS NOT NULL AND c.result NOT IN ('failed','no_balance') AND c.started_at>=d AT TIME ZONE w.tz AND c.started_at<(d+interval '1 day') AT TIME ZONE w.tz GROUP BY d ORDER BY d`, id.Company, n); err != nil {
			return nil, err
		}
		if out["history"], err = db.List(ctx, s.DB.Sys, "SELECT r.began_at,r.until,r.ended_at,r.why,r.calls,r.rate,r.rate_before,r.short,(SELECT u.name FROM users u WHERE u.id=r.by_user) AS by_name FROM caller_rests r WHERE r.company_id=$1 AND r.number=$2 ORDER BY r.id DESC LIMIT 20", id.Company, n); err != nil {
			return nil, err
		}
		out["instead"] = ""
		if s.PBX != nil && (out["state"] == "rest" || out["state"] == "off") {
			if x, ok := s.PBX.CallerFor(id.Company, n, ""); ok && x != n {
				out["instead"] = x
			}
		}
		return out, nil
	})
	h("POST /api/caller-numbers/{number}/act", "telephony.edit", func(r *http.Request, id *Ident) (any, error) {
		if err := ready(id); err != nil {
			return nil, err
		}
		n, err := number(r)
		if err != nil {
			return nil, err
		}
		var in struct {
			Do   string `json:"do"`
			Days int    `json:"days"`
			Most *int   `json:"most"`
			With string `json:"with"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		ctx := r.Context()
		all, err := s.callerList(ctx, id.Company)
		if err != nil {
			return nil, err
		}
		rows := all["rows"].([]M)
		at := func(n string) M {
			if i := slices.IndexFunc(rows, func(m M) bool { return m["number"] == n }); i >= 0 {
				return rows[i]
			}
			return nil
		}
		me := at(n)
		if me == nil {
			return nil, notFound()
		}
		switch in.Do {
		case "rest":
			if in.Days < 1 || in.Days > 365 {
				return nil, badField("days", "Enter a number from 1 to 365.")
			}
			_, err = s.restCaller(ctx, id.Company, n, "hand", in.Days, nil, &callerCount{Calls: me["calls"].(int), rate: me["rate"].(*float64), rateBefore: me["rate_before"].(*float64), shortShare_: me["short"].(*float64)}, id.User)
		case "ok", "keep", "off":
			err = s.backCaller(ctx, id.Company, n, in.Do)
		case "most":
			if in.Most != nil && (*in.Most < 0 || *in.Most > 100000) {
				return nil, badField("most", "Enter a number from 0 to 100000.")
			}
			_, err = s.DB.Sys.Exec(ctx, "INSERT INTO caller_states(company_id,number,day_calls) VALUES($1,$2,$3) ON CONFLICT (company_id,number) DO UPDATE SET day_calls=$3", id.Company, n, in.Most)
			s.callersChanged(id.Company)
		case "replace": // from now on everything that calls with n uses the other number
			with := strings.TrimPrefix(in.With, "+")
			if o := at(with); o == nil || o["id"] == nil || with == n {
				return nil, badField("with", "Choose another number of your company.")
			}
			if !id.Can("campaigns.edit") && id.moduleOn("dialer") {
				return nil, forbidden()
			}
			var k int64
			if k, err = s.replaceCaller(r, id, n, with); err == nil {
				s.audit(r, id, "changed", "caller_numbers", n, M{"do": in.Do, "with": with, "places": k})
				s.callersChanged(id.Company)
				return M{"ok": true, "places": k}, nil
			}
		default:
			return nil, bad("Nothing to do.")
		}
		if err != nil {
			return nil, err
		}
		s.audit(r, id, "changed", "caller_numbers", n, in)
		return M{"ok": true}, nil
	})
	s.v1("GET /v1/caller-numbers", "calls", func(r *http.Request, k *apiKey) (any, error) {
		all, err := s.callerList(r.Context(), k.Company)
		if err != nil {
			return nil, err
		}
		out := []M{}
		for _, m := range all["rows"].([]M) {
			out = append(out, M{"number": m["number"], "label": m["label"], "state": m["state"], "rests_until": m["until"], "calls": m["calls"], "answered_percent": m["rate"], "answered_percent_before": m["rate_before"], "calls_today": m["today"], "most_today": m["most"]})
		}
		return M{"numbers": out}, nil
	})
}

// replaceCaller writes another number into every setting that calls with this one.
func (s *Server) replaceCaller(r *http.Request, id *Ident, old, now string) (k int64, err error) {
	ctx := r.Context()
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		qs := []string{"UPDATE campaigns SET callers=(SELECT array_agg(DISTINCT CASE WHEN ltrim(x,'+')=$1 THEN $2 ELSE x END) FROM unnest(callers) x) WHERE status<>'finished' AND EXISTS (SELECT 1 FROM unnest(callers) x WHERE ltrim(x,'+')=$1)",
			"UPDATE outreach SET content=jsonb_set(content,'{caller_id}',to_jsonb($2::text)) WHERE channel='call' AND ltrim(content->>'caller_id','+')=$1"}
		for _, p := range callerPlaces {
			qs = append(qs, "UPDATE "+p.table+" SET caller_id=$2 WHERE ltrim(caller_id,'+')=$1 AND "+p.where)
		}
		for _, q := range qs {
			t, err := tx.Exec(ctx, q, old, now)
			if err != nil {
				return err
			}
			k += t.RowsAffected()
		}
		return nil
	})
	return
}

// seedCallers shows numbers with good and bad weeks.
func seedCallers(ctx context.Context, d *db.DB, co int64) error {
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		for _, q := range []string{
			"INSERT INTO caller_rules(company_id,enabled,warm) VALUES($1,true,true) ON CONFLICT DO NOTHING",
			`INSERT INTO caller_states(company_id,number,state,since,fresh_at) SELECT $1,number,CASE WHEN number='922135550100' THEN 'keep' WHEN number='922135550102' THEN 'off' ELSE 'ok' END,now()-interval '13 days',CASE WHEN number='922135550101' THEN now()-interval '13 days' END
				FROM numbers WHERE company_id=$1 AND number IN ('922135550100','922135550101','922135550102') ON CONFLICT DO NOTHING`,
			`INSERT INTO caller_rests(company_id,number,began_at,until,ended_at,why,calls,rate,rate_before,short) SELECT $1,number,now()-interval '20 days',now()-interval '13 days',now()-interval '13 days','fall',214,17.3,44.6,8.1 FROM numbers WHERE company_id=$1 AND number='922135550101'`,
		} {
			if _, err := tx.Exec(ctx, q, co); err != nil {
				return err
			}
		}
		return nil
	})
}
