package pbx

import (
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/zones"
)

// Numbers that call much lose their good name: phone companies mark them, and people stop answering.
// The company says when a number rests (internal/api/callers.go decides it). Here another number takes over.

type ownCaller struct {
	number, state string
	trunk         int64
	most          int // calls today; 0: no limit
}

// callerBook is what is known about the numbers of a company for some seconds.
type callerBook struct {
	at   time.Time
	on   bool
	wait bool // without a number that may call, nobody is called
	list []*ownCaller
	used map[string]int
}

const callerLife = 10 * time.Second

func bareCaller(n string) string { return strings.TrimPrefix(n, "+") }

// ForgetCallers makes a change of the rules or of a number count at once.
func (e *Engine) ForgetCallers(company int64) {
	e.callerMu.Lock()
	delete(e.callerBooks, company)
	e.callerMu.Unlock()
}

// WarmLimit is how many calls a number may make on a day while it gets used to calling. 0: it is done with that.
func WarmLimit(day, first, most int) int {
	if day < 0 || day >= 14 {
		return most
	}
	n := first * (day + 1)
	if most > 0 && n >= most {
		return most
	}
	return n
}

func (e *Engine) callerBook(company int64) *callerBook {
	e.callerMu.Lock()
	b := e.callerBooks[company]
	e.callerMu.Unlock()
	if b != nil && time.Since(b.at) < callerLife {
		return b
	}
	b = &callerBook{at: time.Now(), used: map[string]int{}}
	var none, tz string
	var most, first int
	var warm bool
	// without rules, what somebody said about a single number still counts
	err := e.DB.Sys.QueryRow(e.ctx, `SELECT on_ OR EXISTS(SELECT 1 FROM caller_states s WHERE s.company_id=c.id AND (s.state IN ('rest','off') OR s.day_calls IS NOT NULL)),CASE WHEN on_ THEN r.none ELSE 'go' END,CASE WHEN on_ THEN r.day_calls ELSE 0 END,on_ AND r.warm,coalesce(r.warm_calls,0),c.timezone
		FROM companies c LEFT JOIN caller_rules r ON r.company_id=c.id CROSS JOIN LATERAL (SELECT coalesce(r.enabled,false)) x(on_) WHERE c.id=$1`, company).Scan(&b.on, &none, &most, &warm, &first, &tz)
	if err == nil && b.on {
		b.wait = none == "wait"
		today := time.Now()
		if z, err := zones.Place(tz); err == nil {
			today = today.In(z)
		}
		rows, err := e.DB.Sys.Query(e.ctx, `SELECT coalesce(n.number,s.number),coalesce(s.state,'ok'),coalesce(n.trunk_id,0),s.day_calls,s.warm_from FROM (SELECT number,trunk_id FROM numbers WHERE company_id=$1 AND dest_type<>'fax' AND (ends_on IS NULL OR ends_on>=now()::date)) n
			FULL JOIN (SELECT * FROM caller_states WHERE company_id=$1) s ON s.number=n.number ORDER BY n.number NULLS LAST`, company)
		if err == nil {
			var o ownCaller
			var own *int
			var from *time.Time
			_, err = pgx.ForEachRow(rows, []any{&o.number, &o.state, &o.trunk, &own, &from}, func() error {
				x := o
				if x.most = most; own != nil {
					x.most = *own
				}
				if warm && from != nil {
					day := int(time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC).Sub(*from).Hours() / 24)
					x.most = WarmLimit(day, first, x.most)
				}
				b.list = append(b.list, &x)
				return nil
			})
		}
		if err == nil {
			rows, err = e.DB.Sys.Query(e.ctx, "SELECT ltrim(from_number,'+'),count(*) FROM calls WHERE company_id=$1 AND direction='outbound' AND started_at>=date_trunc('day',now() AT TIME ZONE $2) AT TIME ZONE $2 GROUP BY 1", company, tz)
		}
		if err == nil {
			var n string
			var k int
			_, err = pgx.ForEachRow(rows, []any{&n, &k}, func() error { b.used[n] = k; return nil })
		}
		if err != nil {
			slog.Error("caller numbers", "company", company, "err", err)
			b.on = false
		}
	}
	e.callerMu.Lock()
	if e.callerBooks == nil {
		e.callerBooks = map[int64]*callerBook{}
	}
	e.callerBooks[company] = b
	e.callerMu.Unlock()
	return b
}

func (b *callerBook) of(number string) *ownCaller {
	if i := slices.IndexFunc(b.list, func(x *ownCaller) bool { return x.number == bareCaller(number) }); i >= 0 {
		return b.list[i]
	}
	return nil
}

// fit says whether this number may make an automatic call now. Numbers that nobody entered may.
func (b *callerBook) fit(x *ownCaller) bool {
	return x == nil || x.state != "rest" && x.state != "off" && (x.most == 0 || b.used[x.number] < x.most)
}

// pick finds the number that calls instead of want: on the same line, in the same place as the person who is called, and with the fewest calls today.
func (b *callerBook) pick(want, to string) string {
	line := int64(0)
	if x := b.of(want); x != nil {
		line = x.trunk
	}
	to = bareCaller(to)
	like := func(n string) (k int) {
		for k < len(n) && k < len(to) && n[k] == to[k] {
			k++
		}
		return
	}
	var best *ownCaller
	for _, x := range b.list {
		if x.trunk == 0 || !b.fit(x) { // a number that the company does not have cannot step in
			continue
		}
		if best == nil {
			best = x
			continue
		}
		for _, d := range []int{btoi(x.trunk == line) - btoi(best.trunk == line), like(x.number) - like(best.number), b.used[best.number] - b.used[x.number]} {
			if d != 0 {
				if d > 0 {
					best = x
				}
				break
			}
		}
	}
	if best == nil {
		return ""
	}
	return best.number
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// CallerFor returns the number that makes an automatic call. ok is false when every number rests and the company wants to wait.
func (e *Engine) CallerFor(company int64, want, to string) (caller string, ok bool) {
	b := e.callerBook(company)
	if !b.on {
		return want, true
	}
	if want == "" { // the line would choose
		if l := e.lines(company, to, ""); len(l) > 0 {
			want = l[0].caller
		}
	}
	e.callerMu.Lock()
	defer e.callerMu.Unlock()
	if b.fit(b.of(want)) {
		return want, true
	}
	if n := b.pick(want, to); n != "" {
		return n, true
	}
	return want, !b.wait
}

// usedCaller counts a call at once, so that many calls in the same second do not all take one number.
func (e *Engine) usedCaller(company int64, number string) {
	e.callerMu.Lock()
	if b := e.callerBooks[company]; b != nil && b.on {
		b.used[bareCaller(number)]++
	}
	e.callerMu.Unlock()
}

// fitCallers leaves the numbers that may call now.
func (e *Engine) fitCallers(company int64, l []string) []string {
	b := e.callerBook(company)
	if !b.on {
		return l
	}
	e.callerMu.Lock()
	defer e.callerMu.Unlock()
	return slices.DeleteFunc(slices.Clone(l), func(n string) bool { return !b.fit(b.of(n)) })
}

// someCaller says whether a campaign has a number to call with.
func (e *Engine) someCaller(c *campaign) bool {
	if len(c.Callers) == 0 {
		_, ok := e.CallerFor(c.Company, c.Caller, "")
		return ok
	}
	if len(e.fitCallers(c.Company, c.Callers)) > 0 {
		return true
	}
	_, ok := e.CallerFor(c.Company, c.Callers[0], "")
	return ok
}

// automatic are the calls that no person starts.
func automatic(source string) bool {
	return source == "campaign" || source == "order" || source == "robo" || source == "test"
}

// CallersLeft says how many numbers of a company may make automatic calls now, and how many it has.
func (e *Engine) CallersLeft(company int64) (can, all int) {
	b := e.callerBook(company)
	if !b.on {
		return 0, 0
	}
	e.callerMu.Lock()
	defer e.callerMu.Unlock()
	for _, x := range b.list {
		if x.trunk == 0 || x.state == "off" {
			continue
		}
		if all++; b.fit(x) {
			can++
		}
	}
	return
}
