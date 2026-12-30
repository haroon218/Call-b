package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/haroon218/call-b/internal/commission"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/safe"
	"github.com/jackc/pgx/v5"
)

// Commissions: a plan says what counts and what it brings. The lines are worked out again and again while a month is open. Once
// somebody approved the month it stays as it is, and what changes later (a deal that is opened again, a parcel that comes back)
// is a correction in the next open month.

type commWhat struct {
	Key, Label, Mod string
	Money           bool // has an amount
	Share           string
}

var commWhats = []commWhat{
	{"deal_won", "Won deals", "crm", true, "deals"}, {"bill_sent", "Invoices that were sent", "crm", true, "bills"}, {"bill_paid", "Money that arrived for invoices", "crm", true, "bills"},
	{"order_confirmed", "Orders that somebody confirmed", "robocall", true, ""}, {"order_delivered", "Confirmed orders that were delivered", "robocall", true, ""},
	{"chat_sale", "Orders in chats", talkMod, true, ""}, {"call_success", "Calls with a success", "calls|dialer", false, ""}, {"meeting_held", "Meetings that took place", "crm", false, ""}}

func commOf(key string) *commWhat {
	for i := range commWhats {
		if commWhats[i].Key == key {
			return &commWhats[i]
		}
	}
	return nil
}

const commMods = "crm|robocall|calls|dialer|" + talkMod

type commGoal struct {
	User int64   `json:"user_id"`
	Goal float64 `json:"goal"`
}

type commPlan struct {
	ID              int64
	Name, What      string
	Active, All     bool
	Users, Teams    []int64
	Pay             string
	Rate            float64
	Steps           []commission.Step
	By              string
	Whole           bool
	Goal            float64
	Goals           []commGoal
	Every           string
	Most, Lead, Min float64
	Pipeline        *int64
	NoTax           bool
	Wait            int
	From            time.Time
	To              *time.Time
	RulesAt         time.Time
}

const commPlanCols = "id,name,what,active,everybody,user_ids,team_ids,pay,rate::float8,steps,step_by,step_whole,goal::float8,goals,every,most::float8,lead_share::float8,min_amount::float8,pipeline_id,without_tax,wait_days,starts_on::timestamp,ends_on::timestamp,rules_at"

func (p *commPlan) rules(user int64) *commission.Rules {
	g := p.Goal
	for _, x := range p.Goals {
		if x.User == user {
			g = x.Goal
		}
	}
	w := commOf(p.What)
	return &commission.Rules{Percent: p.Pay == "percent", Rate: p.Rate, Steps: p.Steps, By: p.By, Whole: p.Whole, Goal: g, Money: w.Money, Every: p.Every, Most: p.Most}
}

// commItem is one thing that counts for one person, before the rules of a plan.
type commItem struct {
	User  int64
	Ref   int64
	At    time.Time
	About string
	Path  string
	Orig  float64
	Cur   string
	Home  float64
	Share float64 // percent
	Pipe  *int64
}

// commSQL gives the items of a kind. $1 company, $2 from, $3 without tax.
func commSQL(what string) string {
	home := func(a, c, t string) string {
		return "round(" + inCur(a, c, "home_currency("+t+".company_id)") + ",2)::float8"
	}
	shared := func(kind, t, owner string) string { // who gets it: the people it is shared between, else its owner
		return " CROSS JOIN LATERAL (SELECT h.user_id,h.percent::float8 AS percent FROM comm_shares h WHERE h.kind='" + kind + "' AND h.row_id=" + t + ".id UNION ALL SELECT " + owner + ",100 WHERE NOT EXISTS (SELECT 1 FROM comm_shares h WHERE h.kind='" + kind + "' AND h.row_id=" + t + ".id)) w"
	}
	const net = "*CASE WHEN $3::bool THEN 100/(100+b.tax) ELSE 1 END"
	const orderBy = "coalesce(o.by_user_id,(SELECT c.agent_id FROM calls c WHERE c.id=o.last_call_id))"
	order := func(at, where string) string {
		return "SELECT " + orderBy + ",o.id," + at + ",o.number||CASE WHEN o.customer_name<>'' THEN ', '||o.customer_name ELSE '' END,'/orders?open='||o.id,o.amount::float8,o.currency," + home("o.amount", "o.currency", "o") + ",100::float8,NULL::bigint FROM orders o WHERE o.company_id=$1 AND " + at + ">=$2 AND o.kind='order' AND " + where + " AND " + orderBy + " IS NOT NULL AND ($3::bool OR true)"
	}
	switch what {
	case "deal_won":
		return "SELECT w.user_id,d.id,coalesce(d.closed_at,d.stage_since,d.updated_at),d.title,'/deals?open='||d.id,d.amount::float8,d.currency," + home("d.amount", "d.currency", "d") + ",w.percent,g.pipeline_id FROM deals d JOIN stages g ON g.id=d.stage_id AND g.kind='won'" + shared("deals", "d", "d.owner_id") + " WHERE d.company_id=$1 AND coalesce(d.closed_at,d.stage_since,d.updated_at)>=$2 AND w.user_id IS NOT NULL AND ($3::bool OR true)"
	case "bill_sent":
		return "SELECT w.user_id,b.id,coalesce(b.sent_at,b.date::timestamp AT TIME ZONE company_zone(b.company_id)),b.label||', '||coalesce(nullif(b.title,''),(SELECT name FROM contacts k WHERE k.id=b.contact_id),''),'/customer-invoices/'||b.id,round((b.total-b.credited)" + net + ",2)::float8,b.currency," + home("round((b.total-b.credited)"+net+",2)", "b.currency", "b") + ",w.percent,NULL::bigint FROM bills b" + shared("bills", "b", "b.owner_id") + " WHERE b.company_id=$1 AND coalesce(b.sent_at,b.date::timestamp AT TIME ZONE company_zone(b.company_id))>=$2 AND b.kind='invoice' AND b.status IN ('open','paid') AND b.total>b.credited AND w.user_id IS NOT NULL"
	case "bill_paid":
		return "SELECT w.user_id,p.id,p.paid_at,b.label||', '||coalesce(nullif(b.title,''),(SELECT name FROM contacts k WHERE k.id=b.contact_id),''),'/customer-invoices/'||b.id,round(p.amount" + net + ",2)::float8,p.currency," + home("round(p.amount"+net+",2)", "p.currency", "p") + ",w.percent,NULL::bigint FROM payments p JOIN bills b ON b.id=p.bill_id" + shared("bills", "b", "b.owner_id") + " WHERE p.company_id=$1 AND p.status='paid' AND p.paid_at>=$2 AND b.status<>'void' AND w.user_id IS NOT NULL"
	case "order_confirmed":
		return order("o.decided_at", "o.status='confirmed'")
	case "order_delivered":
		return order("o.delivery_at", "o.delivery='delivered'")
	case "chat_sale":
		return "SELECT coalesce(o.user_id,v.assignee_id),o.id,o.created_at,'C'||o.id||CASE WHEN o.name<>'' THEN ', '||o.name ELSE '' END,'/chat-orders?open='||o.id,o.amount::float8,o.currency," + home("o.amount", "o.currency", "o") + ",100::float8,NULL::bigint FROM chat_orders o LEFT JOIN conversations v ON v.id=o.conversation_id WHERE o.company_id=$1 AND o.created_at>=$2 AND o.kind='order' AND o.status IN ('accepted','sent','done') AND coalesce(o.user_id,v.assignee_id) IS NOT NULL AND ($3::bool OR true)"
	case "call_success":
		return "SELECT c.agent_id,c.id,c.ended_at,coalesce((SELECT name FROM contacts k WHERE k.id=c.contact_id),CASE WHEN c.direction='outbound' THEN c.to_number ELSE c.from_number END)||', '||d.name,'/calls/'||c.id,0::float8,'',0::float8,100::float8,NULL::bigint FROM calls c JOIN dispositions d ON d.id=c.disposition_id AND d.kind='success' WHERE c.company_id=$1 AND c.started_at>=$2 AND c.ended_at IS NOT NULL AND c.agent_id IS NOT NULL AND ($3::bool OR true)"
	case "meeting_held":
		return "SELECT m.user_id,m.id,m.starts_at,m.title,'/calendar',0::float8,'',0::float8,100::float8,NULL::bigint FROM meetings m WHERE m.company_id=$1 AND m.starts_at>=$2 AND m.status='held' AND m.kind<>'busy' AND ($3::bool OR true)"
	}
	return ""
}

type commKey struct {
	Plan, User int64
	Role       string
	Ref, From  int64
}

type commLine struct {
	ID    int64
	Key   commKey
	Month string // 2026-03-01
	Fix   bool
	Plan  *commPlan
	About string
	Path  string
	At    time.Time
	Orig  float64
	Cur   string
	Value float64
	Base  float64
	Share float64
	Rate  float64
	Per   bool
	Pay   float64
	Cut   bool
}

func (a *commLine) same(b *commLine) bool {
	near := func(x, y float64) bool { return math.Abs(x-y) < 0.00006 }
	return a.About == b.About && a.Path == b.Path && a.At.Equal(b.At) && a.Cur == b.Cur && a.Per == b.Per && a.Cut == b.Cut && near(a.Orig, b.Orig) && near(a.Value, b.Value) && near(a.Base, b.Base) && near(a.Share, b.Share) && near(a.Rate, b.Rate) && near(a.Pay, b.Pay)
}

type commBook struct {
	plans []*commPlan
	loc   *time.Location
	now   time.Time
	from  time.Time // the first day that is looked at
	teams []commTeam
	all   []int64
}

type commTeam struct {
	ID     int64
	Lead   *int64
	People []int64
}

func monthOf(t time.Time) string { return commission.Period(t, "month").Format("2006-01-02") }

func (s *Server) commBook(ctx context.Context, tx pgx.Tx, company int64) (*commBook, error) {
	var zone string
	b := &commBook{}
	if err := tx.QueryRow(ctx, "SELECT timezone FROM companies WHERE id=$1", company).Scan(&zone); err != nil {
		return nil, err
	}
	b.loc, _ = time.LoadLocation(zone)
	if b.loc == nil {
		b.loc = time.UTC
	}
	b.now = time.Now().In(b.loc)
	b.from = commission.Period(b.now.AddDate(-1, 0, 0), "year")
	rows, err := tx.Query(ctx, "SELECT "+commPlanCols+" FROM comm_plans WHERE company_id=$1 ORDER BY id", company)
	if err != nil {
		return nil, err
	}
	if b.plans, err = pgx.CollectRows(rows, pgx.RowToAddrOfStructByPos[commPlan]); err != nil {
		return nil, err
	}
	for _, p := range b.plans {
		p.From = time.Date(p.From.Year(), p.From.Month(), p.From.Day(), 0, 0, 0, 0, b.loc)
		if p.To != nil {
			t := time.Date(p.To.Year(), p.To.Month(), p.To.Day()+1, 0, 0, 0, 0, b.loc)
			p.To = &t
		}
	}
	if rows, err = tx.Query(ctx, "SELECT id,lead_id,people FROM teams WHERE company_id=$1 ORDER BY id", company); err != nil {
		return nil, err
	}
	if b.teams, err = pgx.CollectRows(rows, pgx.RowToStructByPos[commTeam]); err != nil {
		return nil, err
	}
	if rows, err = tx.Query(ctx, "SELECT id FROM users WHERE company_id=$1 AND client_id IS NULL ORDER BY id", company); err != nil {
		return nil, err
	}
	b.all, err = pgx.CollectRows(rows, pgx.RowTo[int64])
	return b, err
}

// has says whether a plan is for a person.
func (b *commBook) has(p *commPlan, user int64) bool {
	if !slices.Contains(b.all, user) {
		return false
	}
	return p.All || slices.Contains(p.Users, user) || slices.ContainsFunc(b.teams, func(t commTeam) bool {
		return slices.Contains(p.Teams, t.ID) && (t.Lead != nil && *t.Lead == user || slices.Contains(t.People, user))
	})
}

// lead is who leads the team of a person.
func (b *commBook) lead(user int64) int64 {
	for _, t := range b.teams {
		if t.Lead != nil && *t.Lead != user && slices.Contains(t.People, user) {
			return *t.Lead
		}
	}
	return 0
}

func (s *Server) commRaw(ctx context.Context, tx pgx.Tx, company int64, p *commPlan, from time.Time) ([]commItem, error) {
	rows, err := tx.Query(ctx, commSQL(p.What)+" ORDER BY 3,2,1", company, from.AddDate(0, 0, -p.Wait), p.NoTax)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[commItem])
}

// counts says whether an item counts for a plan now, and in which moment.
func (p *commPlan) counts(b *commBook, x *commItem) (time.Time, bool) {
	at := x.At.In(b.loc)
	if at.Before(p.From) || p.To != nil && !at.Before(*p.To) || p.Min > 0 && x.Home < p.Min || p.Pipeline != nil && (x.Pipe == nil || *x.Pipe != *p.Pipeline) || !b.has(p, x.User) {
		return at, false
	}
	at = at.AddDate(0, 0, p.Wait)
	return at, !at.After(b.now)
}

// work gives the lines of a plan as they are now.
func (p *commPlan) work(b *commBook, raw []commItem) []*commLine {
	by, order := map[int64][]*commLine{}, []int64{}
	for i := range raw {
		x := &raw[i]
		at, ok := p.counts(b, x)
		if !ok {
			continue
		}
		if by[x.User] == nil {
			order = append(order, x.User)
		}
		by[x.User] = append(by[x.User], &commLine{Key: commKey{p.ID, x.User, "own", x.Ref, 0}, Month: monthOf(at), Plan: p, About: x.About, Path: x.Path, At: at, Orig: x.Orig, Cur: x.Cur, Value: x.Home, Share: x.Share, Per: p.Pay == "percent"})
	}
	var out []*commLine
	for _, u := range order {
		l := by[u]
		items := make([]commission.Item, len(l))
		for i, x := range l {
			items[i] = commission.Item{At: x.At, Amount: x.Value, Share: x.Share / 100}
		}
		boss := b.lead(u)
		for i, y := range p.rules(u).Pay(items) {
			x := l[i]
			x.Base, x.Rate, x.Pay, x.Cut = y.Base, math.Round(y.Rate*10000)/10000, y.Pay, y.Cut
			out = append(out, x)
			if p.Lead > 0 && boss != 0 {
				z := *x
				z.Key.User, z.Key.Role, z.Key.From = boss, "lead", u
				z.Base, z.Rate, z.Per, z.Pay, z.Cut = x.Pay, p.Lead, true, commission.Round(x.Pay*p.Lead/100), false
				out = append(out, &z)
			}
		}
	}
	return out
}

var commLast sync.Map // company → when it was worked out

// commFresh works the lines out when that was not done in the last minute.
func (s *Server) commFresh(ctx context.Context, company int64) {
	if t, ok := commLast.Load(company); ok && time.Since(t.(time.Time)) < time.Minute {
		return
	}
	if err := s.commRun(ctx, company); err != nil {
		slog.Error("commissions", "company", company, "err", err)
	}
}

func (s *Server) commRun(ctx context.Context, company int64) error {
	tx, err := s.DB.Sys.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(7103,$1::int)", company); err != nil {
		return err
	}
	if err = asCompany(ctx, tx, company); err != nil {
		return err
	}
	n, err := s.commWork(ctx, tx, company)
	if err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	commLast.Store(company, time.Now())
	if n > 0 {
		s.changed("comm_lines", company)
	}
	return nil
}

func (s *Server) commWork(ctx context.Context, tx pgx.Tx, company int64) (changes int, err error) {
	b, err := s.commBook(ctx, tx, company)
	if err != nil || len(b.plans) == 0 {
		return 0, err
	}
	// what is there
	type mk struct {
		user  int64
		month string
	}
	closed := map[mk]time.Time{}
	rows, err := tx.Query(ctx, "SELECT user_id,month::text,approved_at FROM comm_months WHERE company_id=$1", company)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var k mk
		var at time.Time
		if err = rows.Scan(&k.user, &k.month, &at); err != nil {
			return 0, err
		}
		closed[k] = at
	}
	if err = rows.Err(); err != nil {
		return 0, err
	}
	plans := map[int64]*commPlan{}
	for _, p := range b.plans {
		plans[p.ID] = p
	}
	have, frozen, own := map[commKey][]*commLine{}, map[commKey]float64{}, map[commKey]*commLine{}
	if rows, err = tx.Query(ctx, "SELECT id,plan_id,user_id,role,ref_id,coalesce(from_user,0),month::text,fix,about,path,at,orig::float8,cur,value::float8,base::float8,share::float8,rate::float8,percent,amount::float8,cut FROM comm_lines WHERE company_id=$1 AND role<>'hand' AND plan_id IS NOT NULL AND at>=$2 ORDER BY id", company, b.from); err != nil {
		return 0, err
	}
	for rows.Next() {
		x := &commLine{}
		if err = rows.Scan(&x.ID, &x.Key.Plan, &x.Key.User, &x.Key.Role, &x.Key.Ref, &x.Key.From, &x.Month, &x.Fix, &x.About, &x.Path, &x.At, &x.Orig, &x.Cur, &x.Value, &x.Base, &x.Share, &x.Rate, &x.Per, &x.Pay, &x.Cut); err != nil {
			return 0, err
		}
		x.Plan = plans[x.Key.Plan]
		have[x.Key] = append(have[x.Key], x)
		if _, ok := closed[mk{x.Key.User, x.Month}]; ok {
			frozen[x.Key] += x.Pay
		}
		if !x.Fix && x.Key.Role == "own" {
			own[x.Key] = x
		}
	}
	if err = rows.Err(); err != nil {
		return 0, err
	}
	// what should be there
	this := monthOf(b.now)
	keep := map[int64]bool{}
	var put []*commLine
	want := func(l *commLine) { // a line in an open month
		for _, h := range have[l.Key] {
			if h.Month == l.Month && h.Fix == l.Fix {
				keep[h.ID], l.ID = true, h.ID
				if h.same(l) {
					return
				}
			}
		}
		put = append(put, l)
	}
	for _, p := range b.plans {
		if !p.Active || commOf(p.What) == nil {
			continue
		}
		raw, err := s.commRaw(ctx, tx, company, p, b.from)
		if err != nil {
			return 0, err
		}
		there := map[commKey]*commItem{}
		for i := range raw {
			x := &raw[i]
			k := commKey{p.ID, x.User, "own", x.Ref, 0}
			if o := own[k]; o != nil && o.Cur == x.Cur && math.Abs(o.Orig-x.Orig) < .005 {
				x.Home = o.Value // the exchange rate of the day when it counted first
			}
			there[k] = x
		}
		now := map[commKey]*commLine{}
		for _, l := range p.work(b, raw) {
			now[l.Key] = l
			if _, shut := closed[mk{l.Key.User, l.Month}]; !shut {
				want(l)
			}
		}
		// Months that are closed: the difference to what was approved.
		keys := map[commKey]bool{}
		for k := range now {
			keys[k] = true
		}
		for k := range frozen {
			keys[k] = keys[k] || k.Plan == p.ID
		}
		for k := range keys {
			if k.Plan != p.ID {
				continue
			}
			l, was := now[k], frozen[k]
			var model *commLine // the line that was approved
			for _, h := range have[k] {
				if _, shut := closed[mk{k.User, h.Month}]; shut && !h.Fix {
					model = h
				}
			}
			should := 0.0
			shutAt, shut := time.Time{}, false
			switch {
			case l != nil:
				shutAt, shut = closed[mk{k.User, l.Month}]
			case model != nil:
				shutAt, shut = closed[mk{k.User, model.Month}]
			}
			switch {
			case l != nil && !shut: // it counts in an open month now, what was approved before goes back
			case !p.RulesAt.After(shutAt):
				if l != nil {
					should = l.Pay
				}
			case model == nil: // the plan is younger than the month
				should = was
			default: // the plan changed since: the old rate, with the amount of today
				o := k
				o.User, o.Role, o.From = map[bool]int64{true: k.From, false: k.User}[k.Role == "lead"], "own", 0
				x, old := there[o], own[o]
				switch {
				case x == nil:
				case old == nil || math.Abs(x.Home-old.Value) < .005 && math.Abs(x.Share-old.Share) < .0005:
					should = model.Pay
				default:
					should = commission.Round(x.Share / 100 * old.Rate)
					if old.Per {
						should = commission.Round(x.Home * x.Share / 100 * old.Rate / 100)
					}
					if k.Role == "lead" {
						should = commission.Round(should * model.Rate / 100)
					}
				}
			}
			diff := commission.Round(should - was)
			if diff == 0 {
				continue
			}
			src := l
			if src == nil {
				src = model
			}
			if src == nil {
				continue
			}
			c := *src
			c.ID, c.Fix, c.Month, c.Pay, c.Cut, c.Plan = 0, true, this, diff, false, p
			for _, h := range have[k] { // an earlier correction stays in its month while that is open
				if _, shut := closed[mk{k.User, h.Month}]; h.Fix && !shut {
					c.Month = h.Month
				}
			}
			want(&c)
		}
	}
	// what is gone
	var gone []int64
	for _, l := range have {
		for _, h := range l {
			if _, shut := closed[mk{h.Key.User, h.Month}]; !shut && !keep[h.ID] {
				gone = append(gone, h.ID)
			}
		}
	}
	if len(gone) > 0 {
		if _, err = tx.Exec(ctx, "DELETE FROM comm_lines WHERE id=ANY($1)", gone); err != nil {
			return 0, err
		}
	}
	batch := &pgx.Batch{}
	for _, l := range put {
		if l.ID != 0 {
			batch.Queue("UPDATE comm_lines SET plan=$2,about=$3,path=$4,at=$5,orig=$6,cur=$7,value=$8,base=$9,share=$10,rate=$11,percent=$12,amount=$13,cut=$14 WHERE id=$1", l.ID, l.Plan.Name, cutRunes(l.About, 200), l.Path, l.At, l.Orig, l.Cur, l.Value, l.Base, l.Share, l.Rate, l.Per, l.Pay, l.Cut)
		} else {
			batch.Queue("INSERT INTO comm_lines(company_id,plan_id,plan,user_id,role,what,ref_id,from_user,month,fix,about,path,at,orig,cur,value,base,share,rate,percent,amount,cut) SELECT $1,$2,$3,$4,$5,$6,$7,nullif($8::bigint,0),$9::date,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22 WHERE EXISTS (SELECT 1 FROM users WHERE id=$4)",
				company, l.Key.Plan, l.Plan.Name, l.Key.User, l.Key.Role, l.Plan.What, l.Key.Ref, l.Key.From, l.Month, l.Fix, cutRunes(l.About, 200), l.Path, l.At, l.Orig, l.Cur, l.Value, l.Base, l.Share, l.Rate, l.Per, l.Pay, l.Cut)
		}
	}
	if batch.Len() > 0 {
		if err = tx.SendBatch(ctx, batch).Close(); err != nil {
			return 0, err
		}
	}
	return len(put) + len(gone), nil
}

// commTick keeps the lines of all companies fresh.
func (s *Server) commTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT DISTINCT company_id FROM comm_plans WHERE active")
	if err != nil {
		return
	}
	l, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, c := range l {
		if t, ok := commLast.Load(c); !ok || time.Since(t.(time.Time)) > 5*time.Minute {
			if err := s.commRun(ctx, c); err != nil {
				slog.Error("commissions", "company", c, "err", err)
			}
		}
	}
}

// ── plans ──

func commResources() {
	keys := []string{}
	for _, w := range commWhats {
		keys = append(keys, w.Key)
	}
	again := func(h *hook) error { return h.S.commRun(h.R.Context(), h.ID.Company) }
	define(&Resource{Name: "comm_plans", Module: commMods, Label: "Commission plans", One: "commission plan", Table: "comm_plans", View: "commissions.edit", Edit: "commissions.edit", Order: "t.active DESC,t.name", Search: []string{"name", "about"},
		Empty: "Say what counts, who earns with it, and how much. The system works out the rest and shows everybody how far they are.",
		Extra: "ARRAY(SELECT u.name FROM users u WHERE u.id=ANY(t.user_ids) ORDER BY u.name) AS names,ARRAY(SELECT m.name FROM teams m WHERE m.id=ANY(t.team_ids) ORDER BY m.name) AS team_names,home_currency(t.company_id) AS currency",
		Fields: []Field{f("name", "Name", "text").R().L(), f("about", "In your own words", "long").H("Everybody in the plan can read it."), f("what", "What counts", "enum").E(keys...).R().L(),
			f("pipeline_id", "Only this pipeline", "ref").To("pipelines").When("what=deal_won"), f("min_amount", "Only from this amount", "num").D(0).B(0, 1e12).When("what=deal_won|bill_sent|bill_paid|order_confirmed|order_delivered|chat_sale"), f("without_tax", "Without tax", "bool").D(true).When("what=bill_sent|bill_paid"),
			f("wait_days", "Count it after (days)", "int").D(0).B(0, 365).H("What is taken back in this time never counts, for example parcels that return."),
			f("everybody", "For everybody", "bool"), f("team_ids", "Teams", "ints").To("teams").When("everybody=no"), f("user_ids", "People", "ints").To("users").When("everybody=no"),
			f("pay", "They get", "enum").E("percent", "fixed").D("percent").L(), f("rate", "How much", "num").R().B(0, 1e9).L().H("A percentage of the amount, or a fixed amount for each one."),
			f("steps", "Higher rates", "json").D([]any{}).H("For example 7 from 1,000,000 on."), f("step_by", "The steps count", "enum").E("amount", "count", "goal").D("amount"), f("goal", "Goal of one person", "num").D(0).B(0, 1e12).When("step_by=goal"), f("goals", "Other goals", "json").D([]any{}).When("step_by=goal"),
			f("step_whole", "The highest rate counts for everything", "bool").H("Off: each part of the sum has its own rate, as with taxes."), f("every", "Steps start again every", "enum").E("month", "quarter", "year").D("month"),
			f("most", "Most for one person", "num").D(0).B(0, 1e12).H("In a month, quarter or year, as above. 0: no limit."), f("lead_share", "Extra for the team lead (%)", "num").D(0).B(0, 100).H("The lead gets this part of what the team earns, on top."),
			f("starts_on", "First day", "date"), f("ends_on", "Last day", "date"), f("active", "In use", "bool").D(true).L()},
		Before: commRules, Done: func(h *hook) error {
			if h.Vals == nil {
				return nil
			}
			return again(h)
		},
		Remove: func(h *hook) error { // open months forget the plan, approved ones keep their lines
			_, err := h.Tx.Exec(h.R.Context(), "DELETE FROM comm_lines l WHERE l.plan_id=$1 AND NOT EXISTS (SELECT 1 FROM comm_months m WHERE m.user_id=l.user_id AND m.month=l.month)", h.Row)
			return err
		}})
}

func commRules(h *hook) error {
	ctx := h.R.Context()
	keys := []string{"what", "pipeline_id", "min_amount", "without_tax", "wait_days", "everybody", "team_ids", "user_ids", "pay", "rate", "steps", "step_by", "goal", "goals", "step_whole", "every", "most", "lead_share", "starts_on", "ends_on"}
	if !h.New && !slices.ContainsFunc(keys, func(k string) bool { _, ok := h.Vals[k]; return ok }) {
		return nil
	}
	rules, now := false, map[string]string{} // what the plan is after this
	for _, k := range keys {
		var was string
		if !h.New {
			h.Tx.QueryRow(ctx, "SELECT coalesce(to_jsonb(t)->>$2,'') FROM comm_plans t WHERE id=$1", h.Row, k).Scan(&was)
		}
		now[k] = was
		if v, ok := h.Vals[k]; ok {
			if now[k] = plain(v); v == true || v == false {
				now[k] = fmt.Sprint(v)
			}
			rules = rules || !sameValue(was, now[k])
		}
	}
	str := func(k string) string { return now[k] }
	w := commOf(str("what"))
	if w == nil || !h.ID.moduleOn(w.Mod) {
		return badField("what", "Choose from the list.")
	}
	if !w.Money && str("pay") == "percent" {
		return badField("pay", "This has no amount. Choose a fixed amount for each one.")
	}
	var rate, goal float64
	fmt.Sscan(now["rate"], &rate)
	fmt.Sscan(now["goal"], &goal)
	if str("pay") == "percent" && rate > 100 {
		return badField("rate", "A percentage is at most 100.")
	}
	ids := func(k string) (l []int64) { json.Unmarshal([]byte(first(str(k), "[]")), &l); return }
	if now["everybody"] != "true" && len(ids("team_ids")) == 0 && len(ids("user_ids")) == 0 {
		return badField("user_ids", "Choose people or teams, or switch on “For everybody”.")
	}
	var steps []commission.Step
	if json.Unmarshal([]byte(first(str("steps"), "[]")), &steps) != nil {
		return badField("steps", "Every step needs a number and a rate.")
	}
	if len(steps) > 12 {
		return badField("steps", "Use at most 12 steps.")
	}
	slices.SortFunc(steps, func(a, b commission.Step) int { return int(math.Copysign(1, a.From-b.From)) })
	for i, x := range steps {
		if !(x.From > 0) || x.From > 1e12 || !(x.Rate >= 0) || x.Rate > 1e9 || str("pay") == "percent" && x.Rate > 100 {
			return badField("steps", "A step begins above 0 and has a rate; a percentage is at most 100.")
		}
		if i > 0 && steps[i-1].From == x.From {
			return badField("steps", "Two steps begin at the same number.")
		}
	}
	if len(steps) > 0 && str("step_by") == "amount" && !w.Money {
		return badField("step_by", "This has no amount. Count the number instead.")
	}
	var goals []commGoal
	if json.Unmarshal([]byte(first(str("goals"), "[]")), &goals) != nil {
		return badField("goals", "Every line needs a person and a goal.")
	}
	seen := map[int64]bool{}
	for _, g := range goals {
		if g.User == 0 || !(g.Goal > 0) || g.Goal > 1e12 || seen[g.User] {
			return badField("goals", "Every line needs another person and a goal above 0.")
		}
		seen[g.User] = true
	}
	if len(goals) > 0 {
		l := []int64{}
		for u := range seen {
			l = append(l, u)
		}
		var n int
		if h.Tx.QueryRow(ctx, "SELECT count(*) FROM users WHERE id=ANY($1)", l).Scan(&n); n != len(l) {
			return badField("goals", "Choose people from the list.")
		}
	}
	if len(steps) > 0 && str("step_by") == "goal" && !(goal > 0) {
		return badField("goal", "Enter the goal that the steps are a percentage of.")
	}
	raw, _ := json.Marshal(steps)
	if _, ok := h.Vals["steps"]; ok {
		h.Vals["steps"] = string(raw)
	}
	if h.New && str("starts_on") == "" { // not the past by surprise
		now["starts_on"] = time.Now().Format("2006-01") + "-01"
		h.Vals["starts_on"] = now["starts_on"]
	}
	if str("starts_on") == "" {
		return badField("starts_on", "Enter the first day.")
	}
	if e := str("ends_on"); e != "" && e < str("starts_on") {
		return badField("ends_on", "The last day is before the first.")
	}
	if rules && !h.New {
		_, err := h.Tx.Exec(ctx, "UPDATE comm_plans SET rules_at=now() WHERE id=$1", h.Row)
		return err
	}
	return nil
}

// sameValue compares a stored value with a sent one, whatever their writing: 5 and 5.0000, [1, 2] and [1,2].
func sameValue(a, b string) bool {
	if a == b {
		return true
	}
	var x, y any
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
		return false
	}
	p, _ := json.Marshal(x)
	q, _ := json.Marshal(y)
	return string(p) == string(q)
}

// ── what people see ──

func (s *Server) commMonth(ctx context.Context, company int64, v string) (time.Time, *time.Location, error) {
	var zone string
	s.DB.Sys.QueryRow(ctx, "SELECT timezone FROM companies WHERE id=$1", company).Scan(&zone)
	loc, err := time.LoadLocation(zone)
	if err != nil {
		loc = time.UTC
	}
	now := time.Now().In(loc)
	if v == "" {
		return commission.Period(now, "month"), loc, nil
	}
	t, err := time.ParseInLocation("2006-01", v, loc)
	if err != nil || t.After(now) || t.Before(now.AddDate(-20, 0, 0)) {
		return t, loc, bad("Choose a month.")
	}
	return t, loc, nil
}

// commHas says whether a person has a page with commissions.
func (s *Server) commHas(ctx context.Context, company, user int64) (yes bool) {
	s.DB.Sys.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM comm_plans p WHERE p.company_id=$1 AND p.active AND (p.everybody OR $2=ANY(p.user_ids) OR EXISTS(SELECT 1 FROM teams t WHERE t.id=ANY(p.team_ids) AND (t.lead_id=$2 OR $2=ANY(t.people))) OR p.lead_share>0 AND EXISTS(SELECT 1 FROM teams t WHERE t.company_id=$1 AND t.lead_id=$2)))
		OR EXISTS(SELECT 1 FROM comm_lines l WHERE l.user_id=$2)`, company, user).Scan(&yes)
	return
}

const commLineCols = "l.id,l.plan_id,l.plan,l.what,l.ref_id,l.role,(SELECT name FROM users u WHERE u.id=l.from_user) AS from_name,l.fix,l.about,l.path,l.at,l.orig::float8,l.cur,l.base::float8,l.share::float8,l.rate::float8,l.percent,l.amount::float8,l.cut,l.question,l.asked_at,l.answer,l.answered_at,(SELECT name FROM users u WHERE u.id=l.answered_by) AS answered_by,(SELECT name FROM users u WHERE u.id=l.by_user_id) AS by_name"

func (s *Server) commSheet(ctx context.Context, company, user int64, month time.Time, loc *time.Location) (M, error) {
	s.commFresh(ctx, company)
	out, m := M{"month": month.Format("2006-01"), "over": month.Format("2006-01") < time.Now().In(loc).Format("2006-01")}, month.Format("2006-01-02")
	err := s.DB.Tenant(ctx, company, func(tx pgx.Tx) (err error) {
		if out["person"], err = db.One(ctx, tx, "SELECT id,name,email FROM users WHERE id=$1", user); err != nil {
			return err
		}
		if out["lines"], err = db.List(ctx, tx, "SELECT "+commLineCols+" FROM comm_lines l WHERE l.user_id=$1 AND l.month=$2::date ORDER BY l.at DESC,l.id DESC LIMIT 5000", user, m); err != nil {
			return err
		}
		if out["totals"], err = db.One(ctx, tx, "SELECT coalesce(sum(amount),0)::float8 AS amount,coalesce(sum(base) FILTER (WHERE role='own' AND NOT fix),0)::float8 AS base,count(*) FILTER (WHERE role='own' AND NOT fix) AS items,coalesce(sum(amount) FILTER (WHERE role='lead'),0)::float8 AS lead,coalesce(sum(amount) FILTER (WHERE role='hand'),0)::float8 AS hand,coalesce(sum(amount) FILTER (WHERE fix),0)::float8 AS fixed,home_currency($3) AS currency FROM comm_lines WHERE user_id=$1 AND month=$2::date", user, m, company); err != nil {
			return err
		}
		if out["months"], err = db.List(ctx, tx, `SELECT to_char(g,'YYYY-MM') AS month,coalesce(sum(l.amount),0)::float8 AS amount,coalesce((SELECT state FROM comm_months c WHERE c.user_id=$1 AND c.month=g::date),'open') AS state
			FROM generate_series($2::date-interval '11 months',$2::date,interval '1 month') g LEFT JOIN comm_lines l ON l.user_id=$1 AND l.month=g::date GROUP BY g ORDER BY g`, user, commission.Period(time.Now().In(loc), "month").Format("2006-01-02")); err != nil {
			return err
		}
		state, e := db.One(ctx, tx, "SELECT state,total::float8,currency,approved_at,paid_on,paid_ref,(SELECT name FROM users u WHERE u.id=c.approved_by) AS approved_by FROM comm_months c WHERE user_id=$1 AND month=$2::date", user, m)
		if e == nil {
			out["closed"] = state
		} else if !db.NotFound(e) {
			return e
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out["plans"], err = s.commStand(ctx, company, user, month)
	return out, err
}

// commStand is how far a person is in each plan, and what the open deals would bring.
func (s *Server) commStand(ctx context.Context, company, user int64, month time.Time) ([]M, error) {
	tx, err := s.DB.Sys.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	b, err := s.commBook(ctx, tx, company)
	if err != nil {
		return nil, err
	}
	out := []M{}
	end := month.AddDate(0, 1, 0)
	for _, p := range b.plans {
		if !p.Active || commOf(p.What) == nil || !b.has(p, user) || !p.From.Before(end) || p.To != nil && !p.To.After(month) {
			continue
		}
		var items []commission.Item
		r, start := p.rules(user), commission.Period(month, p.Every)
		rows, err := tx.Query(ctx, "SELECT at,value::float8,share::float8/100 FROM comm_lines WHERE user_id=$1 AND plan_id=$2 AND role='own' AND NOT fix AND month>=$3::date AND month<=$4::date ORDER BY at,id", user, p.ID, start.Format("2006-01-02"), month.Format("2006-01-02"))
		if err != nil {
			return nil, err
		}
		if items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[commission.Item]); err != nil {
			return nil, err
		}
		sum, rate, next := r.Reached(items)
		x := M{"id": p.ID, "name": p.Name, "what": p.What, "pay": p.Pay, "rate": rate, "sum": sum, "by": p.By, "every": p.Every, "goal": r.Goal, "steps": p.Steps, "base_rate": p.Rate, "whole": p.Whole, "most": p.Most, "lead_share": p.Lead, "wait_days": p.Wait, "money": r.Money && (p.By == "amount" || p.By == "goal")}
		if next != nil {
			x["next"] = M{"from": next.From, "rate": next.Rate, "left": commission.Round(next.From - sum)}
		}
		var about string
		tx.QueryRow(ctx, "SELECT about FROM comm_plans WHERE id=$1", p.ID).Scan(&about)
		x["about"] = about
		if p.What == "deal_won" && !end.Before(b.now) {
			var n int
			var amount float64
			if err := tx.QueryRow(ctx, "SELECT count(*),coalesce(sum("+atHome("d")+"),0)::float8 FROM deals d JOIN stages g ON g.id=d.stage_id AND g.kind='open' WHERE d.company_id=$1 AND d.owner_id=$2 AND d.amount>0 AND ($3::bigint IS NULL OR g.pipeline_id=$3) AND "+atHome("d")+">=$4", company, user, p.Pipeline, p.Min).Scan(&n, &amount); err != nil {
				return nil, err
			}
			could := rate * float64(n)
			if p.Pay == "percent" {
				could = amount * rate / 100
			}
			x["open"] = M{"deals": n, "amount": commission.Round(amount), "brings": commission.Round(could)}
		}
		out = append(out, x)
	}
	return out, nil
}

func (s *Server) commMine(r *http.Request, id *Ident) (any, error) {
	m, loc, err := s.commMonth(r.Context(), id.Company, r.URL.Query().Get("month"))
	if err != nil {
		return nil, err
	}
	return s.commSheet(r.Context(), id.Company, id.User, m, loc)
}

func (s *Server) commOne(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "user")
	if err != nil {
		return nil, err
	}
	m, loc, err := s.commMonth(r.Context(), id.Company, r.URL.Query().Get("month"))
	if err != nil {
		return nil, err
	}
	return s.commSheet(r.Context(), id.Company, n, m, loc)
}

const commPeople = `SELECT u.id,u.name,u.email,u.status,count(l.id) FILTER (WHERE l.role='own' AND NOT l.fix) AS items,coalesce(sum(l.base) FILTER (WHERE l.role='own' AND NOT l.fix),0)::float8 AS base,coalesce(sum(l.amount),0)::float8 AS amount,coalesce(sum(l.amount) FILTER (WHERE l.fix),0)::float8 AS fixed,coalesce(sum(l.amount) FILTER (WHERE l.role='hand'),0)::float8 AS hand,
	coalesce(sum(l.amount) FILTER (WHERE l.role='lead'),0)::float8 AS lead,count(*) FILTER (WHERE l.question<>'' AND l.answer='') AS asks,coalesce(c.state,'open') AS state,c.approved_at,c.paid_on,c.paid_ref FROM users u LEFT JOIN comm_lines l ON l.user_id=u.id AND l.month=$1::date LEFT JOIN comm_months c ON c.user_id=u.id AND c.month=$1::date
	GROUP BY u.id,c.id HAVING count(l.id)>0 OR c.id IS NOT NULL ORDER BY amount DESC,u.name`

func (s *Server) commList(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	m, loc, err := s.commMonth(ctx, id.Company, r.URL.Query().Get("month"))
	if err != nil {
		return nil, err
	}
	s.commFresh(ctx, id.Company)
	this := commission.Period(time.Now().In(loc), "month")
	out := M{"month": m.Format("2006-01"), "over": m.Before(this), "may_own": s.commAlone(ctx, id)}
	return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if out["rows"], err = db.List(ctx, tx, commPeople, m.Format("2006-01-02")); err != nil {
			return
		}
		if out["currency"], err = db.One(ctx, tx, "SELECT home_currency($1) AS code", id.Company); err != nil {
			return
		}
		out["months"], err = db.List(ctx, tx, `SELECT to_char(g,'YYYY-MM') AS month,coalesce(sum(l.amount),0)::float8 AS amount,count(DISTINCT l.user_id) FILTER (WHERE NOT EXISTS (SELECT 1 FROM comm_months c WHERE c.user_id=l.user_id AND c.month=l.month)) AS open,(SELECT count(*) FROM comm_months c WHERE c.month=g::date AND c.state='approved') AS approved
			FROM generate_series($1::date-interval '11 months',$1::date,interval '1 month') g LEFT JOIN comm_lines l ON l.month=g::date GROUP BY g ORDER BY g`, this.Format("2006-01-02"))
		return
	})
}

// commAlone: somebody else has to approve my own commission, if there is somebody else who can.
func (s *Server) commAlone(ctx context.Context, id *Ident) bool {
	for _, u := range s.withPerm(ctx, id.Company, "commissions.edit") {
		if u != id.User {
			return false
		}
	}
	return true
}

func (s *Server) commApprove(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Month string  `json:"month"`
		Users []int64 `json:"users"`
		To    string  `json:"to"` // approved, open, paid
		On    string  `json:"on"`
		Ref   string  `json:"ref"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	m, loc, err := s.commMonth(ctx, id.Company, first(in.Month, "-"))
	if err != nil {
		return nil, err
	}
	if len(in.Users) == 0 || len(in.Users) > 5000 {
		return nil, bad("Choose the people.")
	}
	now := time.Now().In(loc)
	if in.To == "approved" && !m.Before(commission.Period(now, "month")) {
		return nil, conflict("This month is not over yet. You can approve it from the first day of the next month on.")
	}
	in.Ref = cutRunes(strings.TrimSpace(clean(in.Ref)), 100)
	day := now
	if in.To == "paid" && in.On != "" {
		if day, err = time.ParseInLocation("2006-01-02", in.On, loc); err != nil || day.After(now.AddDate(1, 0, 0)) || day.Before(now.AddDate(-5, 0, 0)) {
			return nil, badField("on", "Enter the day of the payment.")
		}
	}
	if !slices.Contains([]string{"approved", "open", "paid"}, in.To) {
		return nil, bad("Choose what to do.")
	}
	if err = s.commRun(ctx, id.Company); err != nil {
		return nil, err
	}
	alone, month := s.commAlone(ctx, id), m.Format("2006-01-02")
	type row struct {
		User             int64
		Name, Email, Was string
		Sum              float64
		Cur              string
		Asks, Lines      int
	}
	done, left := []row{}, []M{}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(7103,$1::int)", id.Company); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT u.id,u.name,u.email,coalesce((SELECT state FROM comm_months c WHERE c.user_id=u.id AND c.month=$2::date),'open'),coalesce(sum(l.amount),0)::float8,home_currency($3),count(*) FILTER (WHERE l.question<>'' AND l.answer=''),count(l.id)
			FROM users u LEFT JOIN comm_lines l ON l.user_id=u.id AND l.month=$2::date WHERE u.id=ANY($1) GROUP BY u.id ORDER BY u.name`, in.Users, month, id.Company)
		if err != nil {
			return err
		}
		l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
		if err != nil {
			return err
		}
		for _, x := range l {
			why := ""
			switch {
			case x.Was == in.To || x.Was == "paid" && in.To == "approved":
				continue
			case x.User == id.User && !alone:
				why = "somebody else has to decide about your own commission"
			case in.To == "approved" && x.Asks > 0:
				why = "a question waits for an answer"
			case in.To == "approved" && x.Lines == 0:
				why = "has no commission in this month"
			case in.To == "paid" && x.Was == "open":
				why = "is not approved yet"
			case in.To == "open" && x.Was == "paid":
				why = "is paid already"
			}
			if why != "" {
				left = append(left, M{"user_id": x.User, "name": x.Name, "why": why})
				continue
			}
			switch in.To {
			case "approved":
				_, err = tx.Exec(ctx, "INSERT INTO comm_months(company_id,user_id,month,total,currency,approved_by) VALUES($1,$2,$3::date,$4,$5,$6)", id.Company, x.User, month, x.Sum, x.Cur, id.User)
			case "paid":
				_, err = tx.Exec(ctx, "UPDATE comm_months SET state='paid',paid_on=$3::date,paid_ref=$4,paid_by=$5 WHERE user_id=$1 AND month=$2::date", x.User, month, day.Format("2006-01-02"), in.Ref, id.User)
			case "open":
				_, err = tx.Exec(ctx, "DELETE FROM comm_months WHERE user_id=$1 AND month=$2::date", x.User, month)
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
			s.audit(r, id, map[string]string{"open": "opened again", "approved": "approved", "paid": "marked as paid"}[in.To], "comm_months", month, M{"users": ids, "reference": in.Ref})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	commLast.Delete(id.Company)
	name := m.Format("January 2006")
	for _, x := range done {
		sum := fmt.Sprintf("%s %s", groupNum(x.Sum), x.Cur)
		switch in.To {
		case "approved":
			s.commTell(id.Company, x.User, m, "Your commission for "+name+" is approved: "+sum+".", false)
		case "paid":
			s.commTell(id.Company, x.User, m, "Your commission for "+name+" is paid: "+sum+".", false)
		}
		if in.To != "open" {
			v := M{"user_id": x.User, "user": x.Name, "email": x.Email, "month": m.Format("2006-01"), "amount": x.Sum, "currency": x.Cur, "by": id.Name}
			if in.To == "paid" {
				v["paid_on"], v["reference"] = day.Format("2006-01-02"), in.Ref
			}
			s.Emit(id.Company, "commission."+in.To, v)
		}
	}
	s.changed("comm_lines", id.Company)
	return M{"done": len(done), "left": left}, nil
}

func groupNum(v float64) string {
	t := fmt.Sprintf("%.2f", math.Abs(v))
	a, b, _ := strings.Cut(t, ".")
	for i := len(a) - 3; i > 0; i -= 3 {
		a = a[:i] + "," + a[i:]
	}
	if b != "00" {
		a += "." + b
	}
	if v < 0 {
		return "-" + a
	}
	return a
}

func (s *Server) commTell(company, user int64, month time.Time, text string, bad bool) {
	go func() {
		defer safe.Catch()
		ctx, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		s.keep(ctx, note{Company: company, User: user, Kind: "work", Text: text, Path: "/my-commission?month=" + month.Format("2006-01"), Bad: bad})
	}()
}

// commHand writes an amount by hand: a bonus, or something that is taken off.
func (s *Server) commHand(r *http.Request, id *Ident) (any, error) {
	var in struct {
		User   int64   `json:"user_id"`
		Month  string  `json:"month"`
		Amount float64 `json:"amount"`
		About  string  `json:"about"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	m, _, err := s.commMonth(ctx, id.Company, in.Month)
	if err != nil {
		return nil, err
	}
	in.About, in.Amount = cutRunes(strings.TrimSpace(clean(in.About)), 200), commission.Round(in.Amount)
	if in.Amount == 0 || math.Abs(in.Amount) > 1e10 {
		return nil, badField("amount", "Enter an amount. With a minus it is taken off.")
	}
	if in.About == "" {
		return nil, badField("about", "Say what it is for. The person sees it.")
	}
	if in.User == id.User && !s.commAlone(ctx, id) {
		return nil, badField("user_id", "Somebody else has to decide about your own commission.")
	}
	out := M{}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		if err := commOpen(ctx, tx, in.User, m); err != nil {
			return err
		}
		var n int64
		if err := tx.QueryRow(ctx, "INSERT INTO comm_lines(company_id,user_id,month,role,about,at,amount,by_user_id) SELECT $1,u.id,$3::date,'hand',$4,least(now(),($3::date+interval '1 month'-interval '1 hour')),$5,$6 FROM users u WHERE u.id=$2 AND u.client_id IS NULL RETURNING id", id.Company, in.User, m.Format("2006-01-02"), in.About, in.Amount, id.User).Scan(&n); err != nil {
			if db.NotFound(err) {
				return badField("user_id", "Choose a person from the list.")
			}
			return err
		}
		out["id"] = n
		s.audit(r, id, "created", "comm_lines", n, M{"user": in.User, "month": m.Format("2006-01"), "amount": in.Amount, "for": in.About})
		return nil
	})
	if err == nil {
		s.commTell(id.Company, in.User, m, map[bool]string{true: "You get an extra ", false: "Taken off your commission: "}[in.Amount > 0]+groupNum(math.Abs(in.Amount))+": "+in.About, in.Amount < 0)
		s.changed("comm_lines", id.Company)
	}
	return out, err
}

func commOpen(ctx context.Context, tx pgx.Tx, user int64, m time.Time) error {
	var shut bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM comm_months WHERE user_id=$1 AND month=$2::date)", user, m.Format("2006-01-02")).Scan(&shut); err != nil {
		return err
	}
	if shut {
		return conflict("This month is approved already. Choose the current month, or open it again first.")
	}
	return nil
}

func (s *Server) commHandDrop(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		var u int64
		var m time.Time
		if err := tx.QueryRow(r.Context(), "SELECT user_id,month::timestamp FROM comm_lines WHERE id=$1 AND role='hand'", n).Scan(&u, &m); err != nil {
			return err
		}
		if err := commOpen(r.Context(), tx, u, m); err != nil {
			return err
		}
		s.audit(r, id, "deleted", "comm_lines", n, nil)
		_, err := tx.Exec(r.Context(), "DELETE FROM comm_lines WHERE id=$1", n)
		return err
	})
	if err == nil {
		s.changed("comm_lines", id.Company)
	}
	return M{}, err
}

// commAsk: a person thinks that a line is wrong. commAnswer: somebody explains it.
func (s *Server) commAsk(r *http.Request, id *Ident) (any, error) {
	n, text, err := commText(r)
	if err != nil {
		return nil, err
	}
	var about string
	var m time.Time
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		err := tx.QueryRow(r.Context(), "UPDATE comm_lines l SET question=$3,asked_at=now(),answer='',answered_by=NULL,answered_at=NULL WHERE id=$1 AND user_id=$2 AND NOT EXISTS (SELECT 1 FROM comm_months c WHERE c.user_id=l.user_id AND c.month=l.month AND c.state='paid') RETURNING coalesce(nullif(about,''),plan),month::timestamp", n, id.User, text).Scan(&about, &m)
		if db.NotFound(err) {
			return conflict("This line cannot be asked about any more.")
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	to := s.withPerm(r.Context(), id.Company, "commissions.edit")
	go func() {
		defer safe.Catch()
		ctx, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		for _, u := range to {
			if u != id.User {
				s.keep(ctx, note{Company: id.Company, User: u, Kind: "work", Text: id.Name + " asks about a commission: " + about, Path: "/commissions?month=" + m.Format("2006-01") + "&person=" + itoa(id.User), Tag: "comm:" + itoa(n)})
			}
		}
	}()
	s.changed("comm_lines", id.Company)
	return M{}, nil
}

func commText(r *http.Request) (int64, string, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return 0, "", err
	}
	var in struct {
		Text string `json:"text"`
	}
	if err := body(r, &in); err != nil {
		return 0, "", err
	}
	in.Text = cutRunes(strings.TrimSpace(clean(in.Text)), 1000)
	if in.Text == "" {
		return 0, "", badField("text", "Write a few words.")
	}
	return n, in.Text, nil
}

func (s *Server) commAnswer(r *http.Request, id *Ident) (any, error) {
	n, text, err := commText(r)
	if err != nil {
		return nil, err
	}
	var u int64
	var about string
	var m time.Time
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), "UPDATE comm_lines SET answer=$2,answered_by=$3,answered_at=now() WHERE id=$1 AND question<>'' RETURNING user_id,coalesce(nullif(about,''),plan),month::timestamp", n, text, id.User).Scan(&u, &about, &m)
	})
	if err != nil {
		return nil, err
	}
	s.commTell(id.Company, u, m, id.Name+" answered your question about "+about+": "+text, false)
	s.changed("comm_lines", id.Company)
	return M{}, nil
}

// ── who shares a deal or an invoice ──

func (s *Server) commShares(r *http.Request, id *Ident) (any, error) {
	kind, n, err := commRow(r, id, false)
	if err != nil {
		return nil, err
	}
	out := M{}
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if out["on"], err = db.One(r.Context(), tx, "SELECT EXISTS(SELECT 1 FROM comm_plans WHERE active AND what=ANY($1)) AS yes", map[string][]string{"deals": {"deal_won"}, "bills": {"bill_sent", "bill_paid"}}[kind]); err != nil {
			return
		}
		if out["owner"], err = db.One(r.Context(), tx, "SELECT owner_id AS id,(SELECT name FROM users u WHERE u.id=t.owner_id) AS name FROM "+kind+" t WHERE id=$1", n); err != nil { // also says who may see it
			return
		}
		out["rows"], err = db.List(r.Context(), tx, "SELECT h.user_id,u.name,h.percent::float8 FROM comm_shares h JOIN users u ON u.id=h.user_id WHERE h.kind=$1 AND h.row_id=$2 ORDER BY h.percent DESC,u.name", kind, n)
		return
	})
	return out, err
}

func commRow(r *http.Request, id *Ident, edit bool) (string, int64, error) {
	kind := r.PathValue("kind")
	perm := map[string]string{"deals": "deals.", "bills": "bills."}[kind]
	if perm == "" {
		return "", 0, notFound()
	}
	if !id.Can(perm + map[bool]string{true: "edit", false: "view"}[edit]) {
		return "", 0, forbidden()
	}
	n, err := pathID(r, "id")
	return kind, n, err
}

func (s *Server) commSetShares(r *http.Request, id *Ident) (any, error) {
	kind, n, err := commRow(r, id, true)
	if err != nil {
		return nil, err
	}
	var in struct {
		Rows []struct {
			User    int64   `json:"user_id"`
			Percent float64 `json:"percent"`
		} `json:"rows"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	sum, seen := 0.0, map[int64]bool{}
	for _, x := range in.Rows {
		if x.User == 0 || seen[x.User] {
			return nil, badField("rows", "Choose each person once.")
		}
		if !(x.Percent > 0) || x.Percent > 100 {
			return nil, badField("rows", "Every person needs a part between 0 and 100 percent.")
		}
		seen[x.User] = true
		sum += x.Percent
	}
	if len(in.Rows) > 10 {
		return nil, badField("rows", "Use at most 10 people.")
	}
	if len(in.Rows) > 0 && math.Abs(sum-100) > .01 {
		return nil, badField("rows", fmt.Sprintf("Together it must be 100 percent, now it is %g.", math.Round(sum*100)/100))
	}
	ctx := r.Context()
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		var owner *int64
		if err := tx.QueryRow(ctx, "SELECT owner_id FROM "+kind+" WHERE id=$1 FOR UPDATE", n).Scan(&owner); err != nil {
			return err
		}
		if !id.Can("commissions.edit") && (owner == nil || *owner != id.User) { // nobody takes a part of what others sold
			return &Err{403, "forbidden", "Only the owner, or who decides about commissions, can share it.", ""}
		}
		if _, err := tx.Exec(ctx, "DELETE FROM comm_shares WHERE kind=$1 AND row_id=$2", kind, n); err != nil {
			return err
		}
		for _, x := range in.Rows {
			t, err := tx.Exec(ctx, "INSERT INTO comm_shares(company_id,kind,row_id,user_id,percent) SELECT $1,$2,$3,id,$5 FROM users WHERE id=$4 AND client_id IS NULL", id.Company, kind, n, x.User, x.Percent)
			if err != nil {
				return err
			}
			if t.RowsAffected() == 0 {
				return badField("rows", "Choose people from the list.")
			}
		}
		s.audit(r, id, "shared the commission of", kind, n, in.Rows)
		return nil
	})
	if err != nil {
		return nil, err
	}
	commLast.Delete(id.Company)
	return M{}, s.commRun(ctx, id.Company)
}

// ── trying a plan, files, report ──

// commTry shows what a plan would have brought in the last three months.
func (s *Server) commTry(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	tx, err := s.DB.Sys.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	b, err := s.commBook(ctx, tx, id.Company)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(b.plans, func(p *commPlan) bool { return p.ID == n })
	if i < 0 {
		return nil, notFound()
	}
	p := b.plans[i]
	from := commission.Period(b.now.AddDate(0, 0, 1-b.now.Day()).AddDate(0, -3, 0), "month")
	p.From, p.To = commission.Period(from, p.Every), nil
	raw, err := s.commRaw(ctx, tx, id.Company, p, p.From)
	if err != nil {
		return nil, err
	}
	names := map[int64]string{}
	rows, err := tx.Query(ctx, "SELECT id,name FROM users WHERE company_id=$1", id.Company)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var u int64
		var t string
		if err = rows.Scan(&u, &t); err != nil {
			return nil, err
		}
		names[u] = t
	}
	months := []string{}
	for i := range 3 {
		months = append(months, from.AddDate(0, i, 0).Format("2006-01"))
	}
	by, base, total := map[int64]map[string]float64{}, 0.0, 0.0
	for _, l := range p.work(b, raw) {
		m := l.Month[:7]
		if !slices.Contains(months, m) {
			continue
		}
		if by[l.Key.User] == nil {
			by[l.Key.User] = map[string]float64{}
		}
		by[l.Key.User][m] = commission.Round(by[l.Key.User][m] + l.Pay)
		total += l.Pay
		if l.Key.Role == "own" {
			base += l.Base
		}
	}
	people := []M{}
	for u, m := range by {
		sum := 0.0
		for _, v := range m {
			sum += v
		}
		people = append(people, M{"user_id": u, "name": names[u], "months": m, "sum": commission.Round(sum)})
	}
	slices.SortFunc(people, func(a, b M) int { return int(math.Copysign(1, b["sum"].(float64)-a["sum"].(float64))) })
	return M{"months": months, "people": people, "total": commission.Round(total), "base": commission.Round(base)}, nil
}

// commFile is the list for the payroll: one line for each person, or everything that counted.
func (s *Server) commFile(r *http.Request, id *Ident) (any, error) {
	ctx, q := r.Context(), r.URL.Query()
	m, _, err := s.commMonth(ctx, id.Company, q.Get("month"))
	if err != nil {
		return nil, err
	}
	user := atoi(q.Get("person"))
	if r.PathValue("own") != "" || !id.Can("commissions.view") {
		user = id.User
	}
	s.commFresh(ctx, id.Company)
	s.audit(r, id, "exported", "commissions", m.Format("2006-01"), nil)
	return fileReply(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="commission-`+m.Format("2006-01")+`.csv"`)
		w.Write([]byte("\ufeff"))
		c := csv.NewWriter(w)
		defer c.Flush()
		num := func(v float64) string { return fmt.Sprintf("%.2f", v) }
		err := s.tenant(r, id, func(tx pgx.Tx) error {
			if user == 0 && q.Get("all") == "" {
				rows, err := tx.Query(ctx, "SELECT x.name,x.email,x.items,x.base,x.amount-x.lead-x.hand-x.fixed,x.lead,x.fixed,x.hand,x.amount,home_currency($2),x.state,coalesce(x.paid_on::text,''),coalesce(x.paid_ref,'') FROM ("+commPeople+") x", m.Format("2006-01-02"), id.Company)
				if err != nil {
					return err
				}
				defer rows.Close()
				c.Write([]string{"Person", "Email", "Items", "Sales", "Commission", "As team lead", "Corrections", "Extra", "Total", "Currency", "State", "Paid on", "Reference"})
				for rows.Next() {
					var name, mail, cur, state, on, ref string
					var n int
					var v [6]float64
					if err := rows.Scan(&name, &mail, &n, &v[0], &v[1], &v[2], &v[3], &v[4], &v[5], &cur, &state, &on, &ref); err != nil {
						return err
					}
					c.Write([]string{csvSafe(name), csvSafe(mail), fmt.Sprint(n), num(v[0]), num(v[1]), num(v[2]), num(v[3]), num(v[4]), num(v[5]), cur, state, on, csvSafe(ref)})
				}
				return rows.Err()
			}
			rows, err := tx.Query(ctx, "SELECT u.name,to_char(l.at AT TIME ZONE company_zone(l.company_id),'YYYY-MM-DD'),l.plan,l.about,coalesce((SELECT name FROM users f WHERE f.id=l.from_user),''),l.role,l.fix,l.base::float8,l.share::float8,l.rate::float8,l.percent,l.amount::float8,home_currency(l.company_id) FROM comm_lines l JOIN users u ON u.id=l.user_id WHERE l.month=$1::date AND ($2::bigint=0 OR l.user_id=$2) ORDER BY u.name,l.at,l.id", m.Format("2006-01-02"), user)
			if err != nil {
				return err
			}
			defer rows.Close()
			c.Write([]string{"Person", "Day", "Plan", "For", "Kind", "Counts", "Part %", "Rate", "Commission", "Currency"})
			for rows.Next() {
				var who, day, plan, about, from, role, cur string
				var fix, per bool
				var base, share, rate, pay float64
				if err := rows.Scan(&who, &day, &plan, &about, &from, &role, &fix, &base, &share, &rate, &per, &pay, &cur); err != nil {
					return err
				}
				kind := map[string]string{"own": "Own", "lead": "Team lead, " + from, "hand": "Extra"}[role]
				if fix {
					kind = "Correction"
				}
				rt := fmt.Sprintf("%g", rate)
				if per {
					rt += "%"
				}
				if role == "hand" {
					rt = ""
				}
				c.Write([]string{csvSafe(who), day, csvSafe(plan), csvSafe(about), csvSafe(kind), num(base), fmt.Sprintf("%g", share), rt, num(pay), cur})
			}
			return rows.Err()
		})
		if err != nil {
			slog.Error("commission file", "err", err)
		}
	}), nil
}

func commReport(sp span, one, list query, grid func(cols, table, at, where string) string) {
	const in = " l.at>=$1 AND l.at<$2 "
	const sums = "coalesce(sum(l.amount),0)::float8 AS amount,coalesce(sum(l.base) FILTER (WHERE l.role='own' AND NOT l.fix),0)::float8 AS base,count(*) FILTER (WHERE l.role='own' AND NOT l.fix) AS items,coalesce(sum(l.amount) FILTER (WHERE l.role='lead'),0)::float8 AS lead,coalesce(sum(l.amount) FILTER (WHERE l.fix),0)::float8 AS fixed,coalesce(sum(l.amount) FILTER (WHERE l.role='hand'),0)::float8 AS hand"
	const state = "(SELECT c.state FROM comm_months c WHERE c.user_id=l.user_id AND c.month=l.month)"
	one("totals", "SELECT "+sums+",count(DISTINCT l.user_id) AS people,coalesce(sum(l.amount) FILTER (WHERE "+state+"='paid'),0)::float8 AS paid,coalesce(sum(l.amount) FILTER (WHERE "+state+"='approved'),0)::float8 AS approved,coalesce(sum(l.amount) FILTER (WHERE "+state+" IS NULL),0)::float8 AS open,max(home_currency(l.company_id)) AS currency FROM comm_lines l WHERE"+in, sp.from, sp.to)
	list("series", grid("coalesce(sum(x.amount) FILTER (WHERE x.amount>0),0)::float8 AS amount", "comm_lines", "at", ""), sp.from, sp.to, sp.tz)
	list("rows", "SELECT u.id,u.name,"+sums+" FROM comm_lines l JOIN users u ON u.id=l.user_id WHERE"+in+"GROUP BY u.id ORDER BY 3 DESC LIMIT 500", sp.from, sp.to)
	list("plans", "SELECT coalesce(nullif(l.plan,''),'By hand') AS name,"+sums+" FROM comm_lines l WHERE"+in+"GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
	list("what", "SELECT coalesce(nullif(l.what,''),'hand') AS name,coalesce(sum(l.amount),0)::float8 AS n FROM comm_lines l WHERE"+in+"GROUP BY 1 HAVING sum(l.amount)>0 ORDER BY 2 DESC", sp.from, sp.to)
}

// commReportFor is the report, only for who may see what others earn.
func commReportFor(id *Ident, sp span, one, list query, grid func(cols, table, at, where string) string) error {
	if !id.Can("commissions.view") {
		return forbidden()
	}
	commReport(sp, one, list, grid)
	return nil
}

func (s *Server) commRoutes() {
	h := s.handle
	s.v1("GET /v1/commissions", "commissions", func(r *http.Request, k *apiKey) (any, error) {
		ctx := r.Context()
		m, _, err := s.commMonth(ctx, k.Company, r.URL.Query().Get("month"))
		if err != nil {
			return nil, badField("month", "Say the month as 2026-03.")
		}
		s.commFresh(ctx, k.Company)
		var l any
		err = s.DB.Tenant(ctx, k.Company, func(tx pgx.Tx) (err error) {
			l, err = db.List(ctx, tx, "SELECT x.id AS user_id,x.name,x.email,x.items,x.base AS sales,x.amount,x.fixed AS corrections,x.hand AS extra,home_currency($2) AS currency,x.state,x.approved_at,x.paid_on,x.paid_ref AS reference FROM ("+commPeople+") x", m.Format("2006-01-02"), k.Company)
			return
		})
		return M{"month": m.Format("2006-01"), "commissions": l}, err
	})
	on := func(fn func(*http.Request, *Ident) (any, error)) func(*http.Request, *Ident) (any, error) {
		return func(r *http.Request, id *Ident) (any, error) {
			if id.Company == 0 || id.Client != 0 || !id.moduleOn(commMods) {
				return nil, forbidden()
			}
			return fn(r, id)
		}
	}
	h("GET /api/commissions/mine", "self", on(s.commMine))
	h("GET /api/commissions/mine/{own}", "self", on(s.commFile))
	h("POST /api/commissions/lines/{id}/ask", "self", on(s.commAsk))
	h("GET /api/commissions", "commissions.view", on(s.commList))
	h("GET /api/commissions/file", "commissions.view", on(s.commFile))
	h("GET /api/commissions/people/{user}", "commissions.view", on(s.commOne))
	h("POST /api/commissions/months", "commissions.edit", on(s.commApprove))
	h("POST /api/commissions/lines", "commissions.edit", on(s.commHand))
	h("DELETE /api/commissions/lines/{id}", "commissions.edit", on(s.commHandDrop))
	h("POST /api/commissions/lines/{id}/answer", "commissions.edit", on(s.commAnswer))
	h("GET /api/commission-plans/{id}/try", "commissions.edit", on(s.commTry))
	h("GET /api/commission-shares/{kind}/{id}", "", on(s.commShares))
	h("PUT /api/commission-shares/{kind}/{id}", "", on(s.commSetShares))
}
