package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/hours"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Reports that people build by themselves. A report names a list of the company, what is counted, and by what it is
// split. All names are looked up here; values only travel as arguments.

type repSum struct {
	Op    string `json:"op"` // count, unique, sum, avg, median, min, max, share, per
	F     string `json:"f,omitempty"`
	G     string `json:"g,omitempty"` // for per: divided by the sum of this, or by the records
	Conds []cond `json:"conds,omitempty"`
	Label string `json:"label,omitempty"`
}

type repDef struct {
	Data     string   `json:"data"`
	Show     string   `json:"show"`
	Sums     []repSum `json:"sums"`
	By       string   `json:"by"`
	Step     string   `json:"step"` // for times
	Then     string   `json:"then"`
	ThenStep string   `json:"then_step"`
	Conds    []cond   `json:"conds"`
	At       string   `json:"at"` // the time that the period looks at
	Period   string   `json:"period"`
	From     string   `json:"from,omitempty"`
	To       string   `json:"to,omitempty"`
	Sort     string   `json:"sort"` // empty: the first number, high to low; name; s1, or -s1 for low to high
	Top      int      `json:"top"`
	Rest     bool     `json:"rest"` // everything else as one line
	Cols     []string `json:"cols"` // for a list of records
	Before   bool     `json:"before"`
	Goal     float64  `json:"goal,omitempty"`
}

type repLook struct { // the records behind one number
	By   *string `json:"by"`
	Then *string `json:"then"`
}

type repField struct {
	Name     string   `json:"name"`
	Label    string   `json:"label"`
	Kind     string   `json:"kind"` // text, enum, num, money, secs, bool, ts, date, id
	Enum     []string `json:"enum,omitempty"`
	Personal bool     `json:"personal,omitempty"`
}

var (
	repShows = []string{"number", "columns", "line", "bars", "ring", "table", "grid", "rows"}
	repOps   = []string{"count", "unique", "sum", "avg", "median", "min", "max", "share", "per"}
	repSteps = []string{"hour", "day", "week", "month", "quarter", "year", "weekday", "clock"}
	// Kinds of the columns that are not just words.
	repKinds = map[string]string{
		"score": "num", "messages_in": "num", "messages_out": "num", "rating": "num", "impressions": "num", "reach": "num", "clicks": "num", "leads.leads": "num", "ads.leads": "num", "ads.messages": "num", "purchases": "num", "likes": "num", "comments": "num", "shares": "num", "saves": "num", "views": "num", "people": "num",
		"sent": "num", "delivered": "num", "read": "num", "replied": "num", "failed": "num", "attempts": "num", "risk": "num", "reopened": "num", "interruptions": "num", "tickets.number": "id", "size": "text",
		"amount": "money", "spend": "money",
		"seconds": "secs", "wait_seconds": "secs", "talk_seconds": "secs", "hold_seconds": "secs", "customer_seconds": "secs", "agent_seconds": "secs", "silent_seconds": "secs",
		"from_ad": "bool", "billed": "bool", "hidden": "bool", "deleted": "bool", "comments.answered": "bool", "day": "date",
	}
	repNames = map[string]string{
		"contact_id": "Contact", "conversation_id": "Conversation", "call_id": "Call", "deal_id": "Deal", "organization_id": "Company", "post_id": "Post", "campaign_id": "Ad campaign", "order_id": "Order", "form_id": "Form", "from_ad": "Came from an ad",
		"wait_seconds": "Waiting time", "talk_seconds": "Talk time", "hold_seconds": "Time on hold", "seconds": "Length", "agent_times.seconds": "Time", "customer_seconds": "Customer talks", "agent_seconds": "Agent talks", "silent_seconds": "Silence", "first_answer_seconds": "Time to the first answer", "solve_seconds": "Time to solve",
		"open_seconds": "Time open", "on_the_way_seconds": "Time on the way", "pay_seconds": "Time to pay", "via": "Way", "in_time": "In time", "created_at": "Created", "updated_at": "Last change", "started_at": "Start", "ended_at": "End", "closed_at": "Closed", "solved_at": "Solved", "decided_at": "Decided", "delivered_at": "Delivered on", "paid_at": "Paid on", "last_at": "Last message",
		"filled_at": "Filled in", "posted_at": "Posted", "starts_at": "Start", "guests": "Brings", "came": "Was there", "came_at": "Checked in on", "event": "Event", "ends_at": "End", "due_at": "Due", "done_at": "Done on", "changed_at": "Last news", "written_at": "Written down", "first_answer_at": "First answer", "price": "Price kind", "contacts.offers": "Wants offers", "organization": "Company", "orders.customer": "Customer company", "tickets.missed": "Missed targets", "words": "Last news",
		"ai_calls.cost": "Price", "calls.cost": "Price", "calls.via": "Way", "calls.from": "From", "calls.to": "To", "people": "People", "reached": "Target reached", "fatal": "Failed at once",
	}
	// Whose records may be opened: the same right as for the page of the module.
	repSee = map[string]string{
		"contacts": "contacts.view", "organizations": "contacts.view", "meetings": "contacts.view", "tasks": "contacts.view", "deals": "deals.view", "tickets": "tickets.view", "conversations": "inbox.view", "messages": "inbox.view", "comments": "inbox.view", "chat_orders": "inbox.view", "form_answers": "inbox.view",
		"leads": "ads.view|contacts.view", "ads": "ads.view", "posts": "meta.edit|ads.view", "broadcasts": "meta.edit", "payments": "payments.view", "event_people": evSee, "parcels": "parcels.view", "parcel_cases": "parcels.view", "returns": "returns.view", "orders": "orders.view", "calls": "calls.view", "call_texts": "calls.view", "ai_calls": "aicalls.view", "call_scores": "reports.view", "agent_times": "floor.view|users.view",
	}
	repOff = &Err{409, "module", "This report needs a part of the system that your company does not have.", ""}
)

func repName(set, name string) string {
	if l := first(repNames[set+"."+name], repNames[name]); l != "" {
		return l
	}
	l := strings.ReplaceAll(strings.TrimSuffix(name, "_id"), "_", " ")
	return strings.ToUpper(l[:1]) + l[1:]
}

func (d *dataSet) fieldKind(c *dataCol) string {
	switch {
	case c.kind != "":
		return c.kind
	case c.Name == "id" || strings.HasSuffix(c.Name, "_id"):
		return "id"
	}
	return first(repKinds[d.Key+"."+c.Name], repKinds[c.Name], "text")
}

// repFields lists what a report can use. Texts and answers of people are only for lists of records.
func (d *dataSet) repFields(own []customField) []repField {
	l := []repField{}
	for i := range d.Cols {
		if c := &d.Cols[i]; c.Name != "own_fields" && c.Name != "items" && c.Name != "answers" {
			l = append(l, repField{Name: c.Name, Label: first(c.label, repName(d.Key, c.Name)), Kind: d.fieldKind(c), Personal: c.Personal})
		}
	}
	for _, c := range own {
		if c.Entity == d.Key && c.Kind != "sum" && c.Kind != "person" && c.Kind != "record" {
			k := map[string]string{"number": "num", "date": "date", "yes_no": "bool", "choice": "enum", "choices": "tags"}[c.Kind]
			l = append(l, repField{Name: "custom." + c.Key, Label: c.Name, Kind: first(k, "text"), Enum: c.Options, Personal: c.Kind == "text" || c.Kind == "long" || c.Kind == "link"})
		}
	}
	return l
}

// repTable is the list as a table t, in which every column has its plain name.
func (d *dataSet) repTable() (string, *Resource) {
	res, cols := &Resource{Name: d.Key}, []string{}
	for i := range d.Cols {
		c, name := &d.Cols[i], d.Cols[i].Name
		kind := d.fieldKind(c)
		switch kind {
		case "money", "secs":
			kind = "num"
		case "id":
			kind = "text"
		}
		if name == "own_fields" {
			name, kind = "custom", "json"
		}
		cols = append(cols, "("+c.sql+`) AS "`+name+`"`)
		res.Fields = append(res.Fields, Field{Name: name, Kind: kind, Expr: `t."` + name + `"`})
	}
	return "(SELECT " + strings.Join(cols, ",") + " FROM " + d.from + ") t", res
}

// ── periods ──

var repPeriods = []string{"today", "yesterday", "7d", "30d", "90d", "365d", "week", "last_week", "month", "last_month", "quarter", "last_quarter", "year", "last_year", "all", "custom"}

// periodOf gives the first moment and the moment after the last, and the same for the time before.
func periodOf(key, from, to string, now time.Time) (a, b, c, d time.Time, err error) {
	loc := now.Location()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	next, month, year := day.AddDate(0, 0, 1), time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc), time.Date(now.Year(), 1, 1, 0, 0, 0, 0, loc)
	week, quarter := day.AddDate(0, 0, -(int(now.Weekday())+6)%7), month.AddDate(0, -(int(now.Month())-1)%3, 0)
	whole := func(start time.Time, y, m, dd int, last bool) {
		a, b = start, next
		if last {
			a, b = start.AddDate(-y, -m, -dd), start
			c, d = a.AddDate(-y, -m, -dd), a
			return
		}
		c = a.AddDate(-y, -m, -dd)
		if d = c.AddDate(0, 0, int(math.Round(b.Sub(a).Hours()/24))); d.After(a) { // the 31st day of a month after a short one
			d = a
		}
	}
	switch key {
	case "today":
		whole(day, 0, 0, 1, false)
	case "yesterday":
		whole(day, 0, 0, 1, true)
	case "week", "last_week":
		whole(week, 0, 0, 7, key != "week")
	case "month", "last_month":
		whole(month, 0, 1, 0, key != "month")
	case "quarter", "last_quarter":
		whole(quarter, 0, 3, 0, key != "quarter")
	case "year", "last_year":
		whole(year, 1, 0, 0, key != "year")
	case "all":
		a, b = time.Date(2000, 1, 1, 0, 0, 0, 0, loc), time.Date(2200, 1, 1, 0, 0, 0, 0, loc)
	case "custom":
		var e1, e2 error
		a, e1 = time.ParseInLocation("2006-01-02", from, loc)
		b, e2 = time.ParseInLocation("2006-01-02", to, loc)
		if e1 != nil || e2 != nil || b.Before(a) || a.Year() < 2000 || b.Year() > 2199 {
			return a, b, c, d, badField("from", "Choose the first and the last day.")
		}
		b = b.AddDate(0, 0, 1)
		n := int(math.Round(b.Sub(a).Hours() / 24))
		c, d = a.AddDate(0, 0, -n), a
	default:
		n := map[string]int{"7d": 7, "30d": 30, "90d": 90, "365d": 365}[first(key, "30d")]
		if n == 0 {
			return a, b, c, d, badField("period", "Choose a period.")
		}
		a, b = next.AddDate(0, 0, -n), next
		c, d = a.AddDate(0, 0, -n), a
	}
	return
}

// ── one report ──

type repQuery struct {
	d      *repDef
	set    *dataSet
	table  string
	res    *Resource
	own    []customField
	fields []repField
	user   int64
	zone   string
	args   []any
}

func (q *repQuery) arg(v any) string {
	q.args = append(q.args, v)
	return "$" + itoa(int64(len(q.args)))
}

func (q *repQuery) field(name string) *repField {
	i := slices.IndexFunc(q.fields, func(f repField) bool { return f.Name == name })
	if i < 0 {
		return nil
	}
	return &q.fields[i]
}

func (q *repQuery) col(name string) string { sql, _ := q.res.column(name, q.own); return sql }

func (q *repQuery) conds(l []cond) (string, error) {
	w, err := q.res.filter(l, q.own, q.user, q.zone, q.arg)
	return strings.Join(w, " AND "), err
}

// part is a value to split by, as text. An empty text means that there is none.
func (q *repQuery) part(name, step string) string {
	f, c := q.field(name), q.col(name)
	switch f.Kind {
	case "ts", "date":
		at := c + "::timestamp"
		if f.Kind == "ts" {
			at = "(" + c + " AT TIME ZONE " + q.arg(q.zone) + "::text)"
		}
		switch step {
		case "hour":
			return "coalesce(to_char(" + at + ",'YYYY-MM-DD HH24:00'),'')"
		case "week":
			return "coalesce(to_char(date_trunc('week'," + at + "),'YYYY-MM-DD'),'')"
		case "month":
			return "coalesce(to_char(" + at + ",'YYYY-MM'),'')"
		case "quarter":
			return `coalesce(to_char(` + at + `,'YYYY-"Q"Q'),'')`
		case "year":
			return "coalesce(to_char(" + at + ",'YYYY'),'')"
		case "weekday":
			return "coalesce(extract(isodow FROM " + at + ")::int::text,'')"
		case "clock":
			return "coalesce(extract(hour FROM " + at + ")::int::text,'')"
		}
		return "coalesce(to_char(" + at + ",'YYYY-MM-DD'),'')"
	case "bool":
		return "CASE WHEN " + c + " THEN 'yes' ELSE 'no' END"
	case "tags":
		return "array_to_string(" + c + ",', ')"
	}
	return "coalesce(" + c + "::text,'')"
}

func (q *repQuery) sum(m *repSum) (string, error) {
	where, err := q.conds(m.Conds)
	if err != nil {
		return "", err
	}
	only := ""
	if where != "" {
		only = " FILTER (WHERE " + where + ")"
	}
	c := ""
	if m.F != "" {
		c = q.col(m.F)
	}
	switch m.Op {
	case "count":
		return "count(*)" + only + "::float8", nil
	case "share":
		return "100.0*count(*)" + only + "/nullif(count(*),0)::float8", nil
	case "unique":
		return "count(DISTINCT " + c + ")" + only + "::float8", nil
	case "sum":
		return "coalesce(sum(" + c + ")" + only + ",0)::float8", nil
	case "median":
		return "(percentile_cont(0.5) WITHIN GROUP (ORDER BY " + c + ")" + only + ")::float8", nil
	case "per":
		by := "count(*)" + only
		if m.G != "" {
			by = "sum(" + q.col(m.G) + ")" + only
		}
		return "(sum(" + c + ")" + only + "::float8/nullif(" + by + ",0)::float8)", nil
	}
	return m.Op + "(" + c + ")" + only + "::float8", nil // avg, min, max
}

func (d *repDef) check(q *repQuery) error {
	if !slices.Contains(repShows, d.Show) {
		return badField("show", "Choose how to show the report.")
	}
	if d.At = first(d.At, q.set.when()); q.field(d.At) == nil || !slices.Contains([]string{"ts", "date"}, q.field(d.At).Kind) {
		return badField("at", "Choose which time counts for the period.")
	}
	if d.Show == "rows" {
		d.Cols = slices.DeleteFunc(slices.Clone(d.Cols), func(c string) bool { return q.field(c) == nil })
		if len(d.Cols) > 20 {
			return badField("cols", "Choose at most 20 columns.")
		}
		if len(d.Cols) == 0 {
			d.Cols = q.usual()
		}
		return nil
	}
	if len(d.Sums) == 0 {
		return badField("sums", "Say what the report counts.")
	}
	if len(d.Sums) > 8 {
		return badField("sums", "Choose at most 8 numbers.")
	}
	if d.Show != "table" && d.Show != "number" && d.Then != "" || slices.Contains([]string{"ring", "bars", "grid"}, d.Show) {
		d.Sums = d.Sums[:1] // these show one number
	}
	for i := range d.Sums {
		m := &d.Sums[i]
		if !slices.Contains(repOps, m.Op) {
			return badField("sums", "Say what the report counts.")
		}
		m.Label = cutRunes(line(m.Label), 60)
		if m.Op == "count" {
			m.F, m.G = "", ""
			continue
		}
		if m.Op == "share" {
			if m.F, m.G = "", ""; len(m.Conds) == 0 {
				return badField("sums", "Say which part you mean: add a condition to the share.")
			}
			continue
		}
		f := q.field(m.F)
		if f == nil {
			return badField("sums", "One of the numbers uses a field that does not exist anymore.")
		}
		number := func(f *repField) bool { return f != nil && slices.Contains([]string{"num", "money", "secs"}, f.Kind) }
		if m.Op != "unique" && !number(f) {
			return badField("sums", f.Label+" is not a number.")
		}
		if m.Op == "per" && m.G != "" && !number(q.field(m.G)) {
			return badField("sums", "Choose a number to divide by.")
		}
	}
	for _, x := range [][3]string{{d.By, d.Step, "by"}, {d.Then, d.ThenStep, "then"}} {
		if x[0] == "" {
			continue
		}
		f := q.field(x[0])
		if f == nil {
			return badField(x[2], "The report is split by a field that does not exist anymore.")
		}
		if f.Kind == "ts" || f.Kind == "date" {
			if !slices.Contains(repSteps, x[1]) {
				return badField(x[2], "Choose hours, days, weeks or months.")
			}
		}
	}
	switch {
	case d.Show == "number":
		d.By, d.Then = "", ""
	case d.By == "":
		return badField("by", "Choose what the report is split by.")
	case d.Show == "grid" && d.Then == "":
		return badField("then", "Choose what goes across.")
	case d.Show == "table" || d.Show == "ring" || d.Show == "bars":
		d.Then = ""
	case d.Show == "line" && len(d.Sums) > 1:
		d.Then = ""
	}
	if d.Then == d.By && d.Step == d.ThenStep {
		d.Then = ""
	}
	if most := map[string]int{"table": 1000, "grid": 1000, "ring": 6}[d.Show]; d.Top <= 0 || most != 0 && d.Top > most || most == 0 && d.Top > 60 {
		d.Top = map[string]int{"table": 100, "grid": 50, "ring": 5, "columns": 24}[d.Show]
		if d.Top == 0 {
			d.Top = 12
		}
	}
	return nil
}

// when is the column that belongs to the time of the list.
func (d *dataSet) when() string {
	for _, c := range d.Cols {
		if c.sql == d.at {
			return c.Name
		}
	}
	for _, c := range d.Cols {
		if c.kind == "ts" {
			return c.Name
		}
	}
	return "created_at"
}

// usual are good columns for a list of records.
func (q *repQuery) usual() []string {
	l := []string{q.d.At}
	for _, f := range q.fields {
		if f.Kind != "id" && f.Name != q.d.At && f.Name != "currency" && f.Name != "text" && f.Name != "email" && !strings.HasPrefix(f.Name, "custom.") && len(l) < 8 {
			l = append(l, f.Name)
		}
	}
	return l
}

type repOut struct {
	Show   string           `json:"show"`
	By     *repField        `json:"by,omitempty"`
	Step   string           `json:"step,omitempty"`
	Across *repField        `json:"across,omitempty"`
	ThenAt string           `json:"then_step,omitempty"`
	Then   []string         `json:"then,omitempty"`
	Sums   []repField       `json:"sums,omitempty"` // s0, s1 … with the kind of each number
	Cols   []repField       `json:"cols,omitempty"`
	Rows   []map[string]any `json:"rows"`
	Total  map[string]any   `json:"total,omitempty"`
	Before map[string]any   `json:"before,omitempty"`
	More   int              `json:"more,omitempty"`  // names that did not fit
	Count  int              `json:"count,omitempty"` // of records
	Cur    string           `json:"currency,omitempty"`
	Mixed  bool             `json:"mixed,omitempty"` // amounts in several currencies
	From   time.Time        `json:"from"`
	To     time.Time        `json:"to"`
	All    bool             `json:"all,omitempty"`
	Look   bool             `json:"look"` // the records may be opened
	Data   string           `json:"data"`
	Goal   float64          `json:"goal,omitempty"`
}

const restKey = "\x01rest"

func (s *Server) repQuery(ctx context.Context, tx pgx.Tx, id *Ident, d *repDef) (*repQuery, error) {
	own, err := s.customFields(ctx, tx, id.Company)
	if err != nil {
		return nil, err
	}
	set := dataSetOf(d.Data)
	if isOwnType(d.Data) {
		if t := s.recordType(ctx, id.Company, d.Data); t != nil {
			set = t.dataSet(id, own)
		}
	}
	if set == nil {
		return nil, badField("data", "Choose what the report is about.")
	}
	if !id.moduleOn(set.Module) {
		return nil, repOff
	}
	q := &repQuery{d: d, set: set, own: own, user: id.User, zone: s.zone(ctx, id.Company)}
	q.table, q.res = set.repTable()
	q.fields = set.repFields(own)
	return q, nil
}

// repSees says whether somebody may read the records and the names in them.
func repSees(id *Ident, set string) bool { return isOwnType(set) || id.Can(repSee[set]) }

func (s *Server) repRun(ctx context.Context, id *Ident, def repDef, look *repLook, limit int) (*repOut, error) {
	d := &def
	var out *repOut
	err := s.tenantAs(ctx, id, func(tx pgx.Tx) error {
		q, err := s.repQuery(ctx, tx, id, d)
		if err != nil {
			return err
		}
		if err = d.check(q); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "SELECT set_config('TimeZone',$1,true),set_config('statement_timeout','20s',true)", q.zone); err != nil {
			return err
		}
		out, err = q.run(ctx, tx, repSees(id, d.Data), look, limit)
		return err
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "57014" {
		err = &Err{422, "slow", "This takes too long. Choose a shorter time or fewer numbers.", ""}
	}
	return out, err
}

func (q *repQuery) run(ctx context.Context, tx pgx.Tx, sees bool, look *repLook, limit int) (*repOut, error) {
	d := q.d
	a, b, c, e, err := periodOf(d.Period, d.From, d.To, time.Now().In(hours.Zone(q.zone)))
	if err != nil {
		return nil, err
	}
	o := &repOut{Show: d.Show, Data: d.Data, From: a, To: b, All: d.Period == "all", Look: sees, Goal: d.Goal, Rows: []map[string]any{}}
	personal := func(name string) bool { f := q.field(name); return f != nil && f.Personal }
	if !sees && (d.Show == "rows" || look != nil) {
		return nil, &Err{403, "forbidden", "You may not see these records.", ""}
	}
	if !sees && (personal(d.By) || personal(d.Then)) {
		return nil, &Err{403, "forbidden", "This report shows names or numbers of customers that you may not see.", ""}
	}
	where := func(from, to time.Time) (string, error) {
		w := []string{}
		if !(o.All && from.Equal(a)) {
			at := q.col(d.At)
			w = append(w, at+">="+q.arg(from), at+"<"+q.arg(to))
		}
		x, err := q.conds(d.Conds)
		if x != "" {
			w = append(w, x)
		}
		if len(w) == 0 {
			w = []string{"true"}
		}
		return strings.Join(w, " AND "), err
	}
	if d.Show == "rows" || look != nil {
		return o, q.list(ctx, tx, o, where, a, b, look, limit)
	}

	// The names of the numbers.
	money := false
	for i, m := range d.Sums {
		x := repField{Name: "s" + strconv.Itoa(i), Label: m.Label, Kind: "num"}
		f, g := q.field(m.F), q.field(m.G)
		if f != nil && m.Op != "unique" {
			x.Kind = f.Kind
			money = money || f.Kind == "money"
		}
		if m.Op == "share" {
			x.Kind = "pct"
		}
		if x.Label == "" {
			l := ""
			if f != nil {
				l = f.Label
			}
			x.Label = map[string]string{"count": q.set.Label, "unique": "Different: " + l, "sum": l, "avg": "Average: " + l, "median": "Middle value: " + l, "min": "Lowest: " + l, "max": "Highest: " + l, "share": "Share", "per": l + " for each"}[m.Op]
			if m.Op == "per" && g != nil {
				x.Label += " " + strings.ToLower(g.Label)
			}
		}
		o.Sums = append(o.Sums, x)
	}
	sums := func() (string, error) {
		l := []string{}
		for i := range d.Sums {
			x, err := q.sum(&d.Sums[i])
			if err != nil {
				return "", err
			}
			l = append(l, x+" AS s"+strconv.Itoa(i))
		}
		return strings.Join(l, ","), nil
	}
	total := func(from, to time.Time) (map[string]any, error) {
		q.args = nil
		x, err := sums()
		if err != nil {
			return nil, err
		}
		w, err := where(from, to)
		if err != nil {
			return nil, err
		}
		l, err := q.rows(ctx, tx, "SELECT "+x+",count(*)::int AS n FROM "+q.table+" WHERE "+w)
		if err != nil || len(l) == 0 {
			return nil, err
		}
		return l[0], nil
	}
	if o.Total, err = total(a, b); err != nil {
		return nil, err
	}
	o.Count = int(asNumber(o.Total["n"]))
	delete(o.Total, "n")
	if d.Before && !o.All {
		if o.Before, err = total(c, e); err != nil {
			return nil, err
		}
		delete(o.Before, "n")
	}
	if money && q.field("currency") != nil {
		q.args = nil
		w, err := where(a, b)
		if err != nil {
			return nil, err
		}
		l, err := q.rows(ctx, tx, `SELECT DISTINCT t."currency" AS c FROM `+q.table+" WHERE "+w+` AND coalesce(t."currency",'')<>'' LIMIT 3`)
		if err != nil {
			return nil, err
		}
		if o.Mixed = len(l) > 1; len(l) == 1 {
			o.Cur, _ = l[0]["c"].(string)
		}
	}
	if d.By == "" {
		return o, nil
	}

	by := *q.field(d.By)
	o.By = &by
	timed := by.Kind == "ts" || by.Kind == "date"
	if timed {
		o.Step = d.Step
	}
	// top finds the biggest names of one split.
	top := func(name, step string, n int) (l []string, more int, err error) {
		q.args = nil
		x, err := q.sum(&d.Sums[0])
		if err != nil {
			return nil, 0, err
		}
		p := q.part(name, step)
		w, err := where(a, b)
		if err != nil {
			return nil, 0, err
		}
		order := "2 DESC NULLS LAST,1"
		if f := q.field(name); f.Kind == "ts" || f.Kind == "date" {
			order = "1"
			if step == "weekday" || step == "clock" {
				order = "length(" + p + "),1"
			}
		} else if name == d.By {
			if s, low := strings.CutPrefix(d.Sort, "-"); d.Sort == "name" {
				order = "1"
			} else if i, err := strconv.Atoi(strings.TrimPrefix(s, "s")); err == nil && i >= 0 && i < len(d.Sums) {
				if x, err = q.sum(&d.Sums[i]); err != nil {
					return nil, 0, err
				}
				if low {
					order = "2 NULLS LAST,1"
				}
			}
		}
		r, err := q.rows(ctx, tx, "SELECT k,(count(*) OVER ())::int AS n FROM (SELECT "+p+" AS k,"+x+" AS v FROM "+q.table+" WHERE "+w+" GROUP BY 1 ORDER BY "+order+") y LIMIT "+strconv.Itoa(n))
		for _, y := range r {
			l = append(l, y["k"].(string))
			more = int(asNumber(y["n"])) - len(r)
		}
		return l, more, err
	}
	names, most := []string{}, d.Top
	if timed {
		most = 400
	}
	if names, o.More, err = top(d.By, d.Step, most); err != nil {
		return nil, err
	}
	if timed && o.More > 0 {
		return nil, badField("step", "These are too many points for the period. Choose days, weeks or months.")
	}
	if d.Then != "" {
		f := *q.field(d.Then)
		o.Across = &f
		n := map[bool]int{true: 24, false: 5}[d.Show == "grid"]
		if (f.Kind == "ts" || f.Kind == "date") && d.Show != "grid" {
			n = 12
		}
		var left int
		if o.Then, left, err = top(d.Then, d.ThenStep, n); err != nil {
			return nil, err
		}
		if o.ThenAt = d.ThenStep; f.Kind != "ts" && f.Kind != "date" {
			o.ThenAt = ""
		}
		if left > 0 {
			o.Then = append(o.Then, restKey)
		}
	}
	group := func(from, to time.Time, then bool) ([]map[string]any, error) {
		q.args = nil
		p := q.part(d.By, d.Step)
		if !timed {
			p = "CASE WHEN " + p + "=ANY(" + q.arg(names) + "::text[]) THEN " + p + " ELSE E'\\x01rest' END"
		}
		t, by := "", " GROUP BY 1"
		if then {
			t = q.part(d.Then, d.ThenStep)
			t = "CASE WHEN " + t + "=ANY(" + q.arg(o.Then) + "::text[]) THEN " + t + " ELSE E'\\x01rest' END AS th,"
			by = " GROUP BY 1,2"
		}
		x, err := sums()
		if err != nil {
			return nil, err
		}
		w, err := where(from, to)
		if err != nil {
			return nil, err
		}
		return q.rows(ctx, tx, "SELECT "+p+" AS k,"+t+x+" FROM "+q.table+" WHERE "+w+by)
	}
	l, err := group(a, b, false)
	if err != nil {
		return nil, err
	}
	at := map[string]map[string]any{}
	for _, r := range l {
		at[r["k"].(string)] = r
	}
	keys := names
	if timed {
		keys = fillSteps(d.Step, names, a, b, o.All, d.By == d.At)
		if len(keys) > 400 {
			return nil, badField("step", "These are too many points for the period. Choose days, weeks or months.")
		}
	} else if at[restKey] != nil && (d.Rest || d.Show == "ring") {
		keys = append(slices.Clone(keys), restKey)
	}
	for _, k := range keys {
		r := at[k]
		if r == nil {
			if r = map[string]any{"k": k}; true {
				for i, m := range d.Sums {
					if m.Op == "count" || m.Op == "sum" || m.Op == "unique" {
						r["s"+strconv.Itoa(i)] = 0.0
					} else {
						r["s"+strconv.Itoa(i)] = nil
					}
				}
			}
			at[k] = r
		}
		o.Rows = append(o.Rows, r)
	}
	if d.Before && !o.All && d.Then == "" && d.Step != "hour" {
		was, err := group(c, e, false)
		if err != nil {
			return nil, err
		}
		old := map[string]map[string]any{}
		for _, r := range was {
			old[r["k"].(string)] = r
		}
		line := d.By == d.At && timed && d.Step != "weekday" && d.Step != "clock"
		var past []string
		if line {
			past = fillSteps(d.Step, nil, c, e, false, true)
		}
		for i, r := range o.Rows {
			k, _ := r["k"].(string)
			if line {
				if i >= len(past) {
					break
				}
				k = past[i]
			}
			for j, m := range d.Sums {
				n := "s" + strconv.Itoa(j)
				if x := old[k]; x != nil {
					r["b"+n[1:]] = x[n]
				} else if m.Op == "count" || m.Op == "sum" || m.Op == "unique" {
					r["b"+n[1:]] = 0.0
				}
			}
		}
	}
	if d.Then != "" {
		l, err := group(a, b, true)
		if err != nil {
			return nil, err
		}
		for _, r := range l {
			if x := at[r["k"].(string)]; x != nil {
				x["v"+strconv.Itoa(slices.Index(o.Then, r["th"].(string)))] = r["s0"]
			}
		}
	}
	return o, nil
}

// fillSteps lists every hour, day or month, also when nothing happened.
func fillSteps(step string, have []string, a, b time.Time, all, period bool) []string {
	out := []string{}
	switch step {
	case "weekday":
		for i := 1; i <= 7; i++ {
			out = append(out, strconv.Itoa(i))
		}
	case "clock":
		for i := range 24 {
			out = append(out, strconv.Itoa(i))
		}
	}
	if len(out) > 0 {
		if slices.Contains(have, "") {
			out = append(out, "")
		}
		return out
	}
	form := map[string]string{"hour": "2006-01-02 15:00", "month": "2006-01", "year": "2006"}[step]
	key := func(t time.Time) string {
		if step == "quarter" {
			return fmt.Sprintf("%d-Q%d", t.Year(), (int(t.Month())+2)/3)
		}
		return t.Format(first(form, "2006-01-02"))
	}
	if all || !period { // from the first to the last that is there
		known := slices.DeleteFunc(slices.Clone(have), func(k string) bool { return k == "" })
		if len(known) == 0 {
			return have
		}
		slices.Sort(known)
		x, y := known[0], known[len(known)-1]
		read := func(k string) time.Time {
			if step == "quarter" && len(k) == 7 {
				n, _ := strconv.Atoi(k[6:])
				k = fmt.Sprintf("%s-%02d", k[:4], n*3-2)
				t, _ := time.ParseInLocation("2006-01", k, a.Location())
				return t
			}
			t, _ := time.ParseInLocation(first(form, "2006-01-02"), k, a.Location())
			return t
		}
		if a = read(x); a.IsZero() {
			return have
		}
		if b = read(y).Add(time.Second); b.Year() > a.Year()+400 {
			return have
		}
	}
	if now := time.Now(); b.After(now) && !all && period && a.Before(now) && step == "hour" {
		b = now
	}
	t := a
	switch step {
	case "week":
		t = t.AddDate(0, 0, -(int(t.Weekday())+6)%7)
	case "month":
		t = time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
	case "quarter":
		t = time.Date(t.Year(), t.Month()-time.Month((int(t.Month())-1)%3), 1, 0, 0, 0, 0, t.Location())
	case "year":
		t = time.Date(t.Year(), 1, 1, 0, 0, 0, 0, t.Location())
	}
	for t.Before(b) && len(out) <= 400 {
		if k := key(t); len(out) == 0 || out[len(out)-1] != k {
			out = append(out, k)
		}
		switch step {
		case "hour":
			t = t.Add(time.Hour)
		case "week":
			t = t.AddDate(0, 0, 7)
		case "month":
			t = t.AddDate(0, 1, 0)
		case "quarter":
			t = t.AddDate(0, 3, 0)
		case "year":
			t = t.AddDate(1, 0, 0)
		default:
			t = t.AddDate(0, 0, 1)
		}
	}
	for _, k := range have { // records without this time, or outside the period
		if !slices.Contains(out, k) && (k == "" || !period) {
			out = append(out, k)
		}
	}
	return out
}

// list gives the records themselves.
func (q *repQuery) list(ctx context.Context, tx pgx.Tx, o *repOut, where func(a, b time.Time) (string, error), a, b time.Time, look *repLook, limit int) error {
	d := q.d
	o.Show = "rows"
	cols := d.Cols
	if look != nil {
		cols = q.usual()
		if d.By != "" && !slices.Contains(cols, d.By) && q.field(d.By).Kind != "id" {
			cols = append(cols, d.By)
		}
	}
	q.args = nil
	w, err := where(a, b)
	if err != nil {
		return err
	}
	if look != nil {
		for _, x := range [][2]string{{d.By, d.Step}, {d.Then, d.ThenStep}} {
			v := look.By
			if x[0] == d.Then && x[0] != d.By || x[0] == d.Then && x[1] != d.Step {
				v = look.Then
			}
			if x[0] == "" || v == nil || *v == restKey {
				continue
			}
			w += " AND " + q.part(x[0], x[1]) + "=" + q.arg(*v) + "::text"
		}
	}
	sel := []string{}
	for i, c := range cols {
		f := *q.field(c)
		x := q.col(c)
		switch f.Kind {
		case "ts", "date":
		case "num", "money", "secs":
			x += "::float8"
		case "tags":
			x = "array_to_string(" + x + ",', ')"
		case "bool":
		default:
			x = "left(" + x + "::text,400)"
		}
		o.Cols = append(o.Cols, f)
		sel = append(sel, x+" AS c"+strconv.Itoa(i))
	}
	n, err := q.rows(ctx, tx, "SELECT count(*)::int AS n FROM "+q.table+" WHERE "+w)
	if err != nil {
		return err
	}
	o.Count = int(asNumber(n[0]["n"]))
	if limit <= 0 {
		limit = 200
	}
	at := q.col(d.At)
	link := ""
	for _, k := range []string{"id", "contact_id", "call_id", "conversation_id"} {
		if q.field(k) != nil {
			link += ",t." + `"` + k + `"::text AS ` + k
		}
	}
	o.Rows, err = q.rows(ctx, tx, "SELECT "+strings.Join(sel, ",")+link+" FROM "+q.table+" WHERE "+w+" ORDER BY "+at+` DESC NULLS LAST,t."id" DESC LIMIT `+strconv.Itoa(limit))
	return err
}

func (q *repQuery) rows(ctx context.Context, tx pgx.Tx, sql string) ([]map[string]any, error) {
	r, err := tx.Query(ctx, sql, q.args...)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(r, pgx.RowToMap)
	if l == nil {
		l = []map[string]any{}
	}
	return l, err
}

func asNumber(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int32:
		return float64(x)
	case int64:
		return float64(x)
	case int:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	}
	return 0
}

// repSets lists what reports can be about, with the fields of one list and the words that are in use.
func (s *Server) repSets(r *http.Request, id *Ident) (any, error) {
	if one := r.PathValue("set"); one != "" {
		return s.repSet(r.Context(), id, one)
	}
	l, err := s.repAllSets(r.Context(), id)
	return M{"sets": l}, err
}

type repSetInfo struct {
	Key    string     `json:"key"`
	Label  string     `json:"label"`
	About  string     `json:"about"`
	Group  string     `json:"group"`
	At     string     `json:"at"`
	See    bool       `json:"see"`
	Fields []repField `json:"fields,omitempty"`
}

func (s *Server) repAllSets(ctx context.Context, id *Ident) ([]repSetInfo, error) {
	return s.repSetList(ctx, id, "")
}

func (s *Server) repSet(ctx context.Context, id *Ident, one string) (*repSetInfo, error) {
	l, err := s.repSetList(ctx, id, one)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, notFound()
	}
	return &l[0], nil
}

func (s *Server) repSetList(ctx context.Context, id *Ident, one string) ([]repSetInfo, error) {
	l := []repSetInfo{}
	err := s.tenantAs(ctx, id, func(tx pgx.Tx) error {
		own, err := s.customFields(ctx, tx, id.Company)
		if err != nil {
			return err
		}
		all := make([]*dataSet, 0, len(dataSets))
		for i := range dataSets {
			all = append(all, &dataSets[i])
		}
		types, err := s.recordTypes(ctx, id.Company)
		if err != nil {
			return err
		}
		for i := range types {
			if d := types[i].dataSet(id, own); d != nil {
				all = append(all, d)
			}
		}
		for _, d := range all {
			if !id.moduleOn(d.Module) || one != "" && d.Key != one {
				continue
			}
			x := repSetInfo{Key: d.Key, Label: d.Label, About: d.About, Group: first(repGroup[d.Key], "Your own records"), At: d.when(), See: repSees(id, d.Key)}
			if one != "" {
				x.Fields = d.repFields(own)
				table, _ := d.repTable()
				cols, at := []string{}, []int{}
				for j, f := range x.Fields {
					if f.Kind == "text" && !f.Personal && !strings.HasPrefix(f.Name, "custom.") && f.Name != "text" && f.Name != "tags" && f.Name != "link" {
						cols, at = append(cols, `(SELECT array_agg(DISTINCT left(x."`+f.Name+`"::text,120)) FROM x WHERE x."`+f.Name+`"::text<>'')`), append(at, j)
					}
				}
				if len(cols) > 0 { // words that repeat become a choice
					if _, err = tx.Exec(ctx, "SELECT set_config('statement_timeout','15s',true)"); err != nil {
						return err
					}
					v := make([][]string, len(cols))
					p := make([]any, len(cols))
					for j := range v {
						p[j] = &v[j]
					}
					if err = tx.QueryRow(ctx, "WITH x AS MATERIALIZED (SELECT t.* FROM "+table+` ORDER BY t."`+d.when()+`" DESC NULLS LAST LIMIT 5000) SELECT `+strings.Join(cols, ",")).Scan(p...); err != nil {
						return err
					}
					for j, words := range v {
						if len(words) > 0 && len(words) <= 80 {
							x.Fields[at[j]].Kind, x.Fields[at[j]].Enum = "enum", words
						}
					}
				}
			}
			l = append(l, x)
		}
		return nil
	})
	return l, err
}

var repGroup = map[string]string{
	"calls": "Calls", "call_texts": "Calls", "call_scores": "Calls", "agent_times": "Team", "ai_calls": "AI calls", "contacts": "Sales", "organizations": "Sales", "deals": "Sales", "meetings": "Sales", "tasks": "Sales", "tickets": "Support", "orders": "Order confirmation",
	"conversations": "Messages", "messages": "Messages", "comments": "Messages", "form_answers": "Messages", "chat_orders": "Messages", "broadcasts": "Marketing", "leads": "Marketing", "ads": "Marketing", "posts": "Marketing", "event_people": "Marketing", "payments": "Payments", "parcels": "Parcels", "parcel_cases": "Parcels", "returns": "Parcels",
}
