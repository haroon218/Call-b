package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// Marketing plans: what belongs together, what it costs, and what it brings.

const (
	mktMod  = "meta|outreach"
	mktView = "outreach.view|meta.edit|ads.view"
	mktEdit = "outreach.edit|meta.edit|ads.edit"
)

var (
	partKinds = []string{"campaign", "broadcast", "series", "ad", "post", "link", "form", "coupon", "utm", "source", "event", "article"}
	costKinds = []string{"ads", "agency", "people", "print", "event", "goods", "software", "other"}
)

func marketingResources() {
	define(&Resource{Name: "mkt_plans", Module: mktMod, Label: "Marketing plans", One: "plan", Table: "mkt_plans", View: mktView, Edit: mktEdit, Search: []string{"name"}, Order: "t.starts DESC,t.id DESC", Empty: "A plan keeps together what belongs together, with its budget.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("about", "What it is about", "long"), f("goal", "Goal", "enum").E("sales", "orders", "leads").D("sales").L(), f("target", "Goal to reach", "num").D(0).B(0, 1e12), f("starts", "Starts", "date").R().L(), f("ends", "Ends", "date").R().L(),
			f("budget", "Budget", "num").D(0).B(0, 1e12).L(), f("stop_at_budget", "Pause everything when the budget is used up", "bool").D(false), f("owner_id", "Responsible", "ref").To("users").L(), f("color", "Colour", "int").D(1).B(1, 6)},
		Before: func(h *hook) error {
			if h.New && h.Vals["owner_id"] == nil && h.ID.User != 0 {
				h.Vals["owner_id"] = itoa(h.ID.User)
			}
			h.together("mkt_plans", "starts", "ends")
			a, e1 := time.Parse(time.DateOnly, h.str("starts"))
			b, e2 := time.Parse(time.DateOnly, h.str("ends"))
			switch {
			case h.str("starts") == "" && h.str("ends") == "":
			case e1 != nil || e2 != nil:
				return badField("ends", "Choose the first and the last day.")
			case b.Before(a):
				return badField("ends", "The last day is before the first one.")
			case b.Sub(a) > 730*24*time.Hour:
				return badField("ends", "A plan can last two years at most.")
			}
			return nil
		},
		After: func(h *hook) error {
			if _, ok := h.Vals["budget"]; !ok || h.New {
				return nil
			}
			_, err := h.Tx.Exec(h.R.Context(), "UPDATE mkt_plans SET told=0 WHERE id=$1", h.Row)
			return err
		}})
	define(&Resource{Name: "mkt_costs", Module: mktMod, Label: "Costs", One: "cost", Table: "mkt_costs", View: mktView, Edit: mktEdit, Search: []string{"name"}, Order: "t.day DESC,t.id DESC", Empty: "Ads at Meta, texts and calls are counted by themselves. Write down here what else you pay for.",
		Fields: []Field{f("name", "What for", "text").R().L(), f("kind", "Kind", "enum").E(costKinds...).D("other").L(), f("amount", "Amount", "num").R().B(0, 1e12).L(), f("plan_id", "Plan", "ref").To("mkt_plans").L(), f("day", "Day", "date").R().L(), f("until", "Spread until", "date").L().H("For example the last day of a month that you pay for. Empty: all of it on one day.")},
		Before: func(h *hook) error {
			h.together("mkt_costs", "day", "until")
			if a, b := h.str("day"), h.str("until"); b != "" && b < a {
				return badField("until", "The last day is before the first one.")
			}
			return nil
		}})
	define(&Resource{Name: "mkt_days", Module: mktMod, Label: "Special days", One: "special day", Table: "mkt_days", View: mktView, Edit: mktEdit, Search: []string{"name"}, Order: "t.day", Empty: "Holidays and sales days that everybody should see in the calendar.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("day", "Day", "date").R().L(), f("until", "Until", "date").L(), f("yearly", "Every year", "bool").D(false).L()},
		Before: func(h *hook) error {
			h.together("mkt_days", "day", "until")
			a, _ := time.Parse(time.DateOnly, h.str("day"))
			if b, err := time.Parse(time.DateOnly, h.str("until")); err == nil && (b.Before(a) || b.Sub(a) > 58*24*time.Hour) {
				return badField("until", "Choose a day after the first one, at most two months later.")
			}
			return nil
		}})
}

func (s *Server) marketingRoutes() {
	h := s.handle
	h("GET /api/marketing-plans", mktView, s.plansShow)
	h("GET /api/marketing-plans/{id}", mktView, s.planShow)
	h("GET /api/marketing-plans/{id}/choices", mktView, s.planChoices)
	h("POST /api/marketing-plans/{id}/parts", mktEdit, s.planAdd)
	h("DELETE /api/marketing-plans/{id}/parts/{part}", mktEdit, s.planTake)
	h("POST /api/marketing-plans/{id}/copy", mktEdit, s.mktCopy)
	h("GET /api/marketing-setup", mktView, s.mktShow)
	h("PUT /api/marketing-setup", mktEdit, s.mktSave)
	h("GET /api/marketing-calendar", mktView, s.mktCalendar)
	h("POST /api/marketing-calendar/move", mktEdit, s.mktMove)
	h("GET /api/comparisons", mktView, s.comparisons)
	h("GET /api/marketing-checks", mktView+"|marketing.approve", s.checksShow)
	h("GET /api/marketing-checks/{id}", mktView+"|marketing.approve", s.checkShow)
	h("POST /api/marketing-checks/{id}/{act}", mktEdit+"|marketing.approve", s.checkAct)
}

// ── the setup ──

type mktSetup struct {
	Credit  string   `json:"credit"`
	Days    int      `json:"days"`
	Margin  float64  `json:"margin"`
	Mail    float64  `json:"mail_price"`
	SMS     float64  `json:"sms_price"`
	Call    float64  `json:"call_price"`
	Approve []string `json:"approve"`
	From    int      `json:"approve_from"`
	Two     bool     `json:"two_people"`
	Hold    int      `json:"hold_pct"`

	Since *time.Time `json:"hold_since"`
	Cur   string     `json:"currency"`
	zone  string
	bills string // the currency of the bills
}

func (s *Server) mktSetupOf(ctx context.Context, company int64) (*mktSetup, error) {
	m := &mktSetup{Credit: "last", Days: 7, Margin: 100, Approve: []string{}}
	err := s.DB.Sys.QueryRow(ctx, `SELECT coalesce(u.credit,'last'),coalesce(u.days,7),coalesce(u.margin,100)::float8,coalesce(u.mail_price,0)::float8,coalesce(u.sms_price,0)::float8,coalesce(u.call_price,0)::float8,coalesce(u.approve,'{}'),coalesce(u.approve_from,0),coalesce(u.two_people,false),coalesce(u.hold_pct,0),u.hold_since,x.cur,c.timezone,c.billing_currency
		FROM companies c CROSS JOIN LATERAL (SELECT coalesce(nullif(c.settings->>'currency',''),'USD') AS cur) x LEFT JOIN mkt_setup u ON u.company_id=c.id WHERE c.id=$1`, company).
		Scan(&m.Credit, &m.Days, &m.Margin, &m.Mail, &m.SMS, &m.Call, &m.Approve, &m.From, &m.Two, &m.Hold, &m.Since, &m.Cur, &m.zone, &m.bills)
	return m, err
}

func (s *Server) mktShow(r *http.Request, id *Ident) (any, error) {
	return s.mktSetupOf(r.Context(), id.Company)
}

func (s *Server) mktSave(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	m, err := s.mktSetupOf(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	was := *m
	was.Approve = slices.Clone(m.Approve)
	var in struct {
		*mktSetup
		Fresh bool `json:"new_group"`
	}
	in.mktSetup = m
	if err = body(r, &in); err != nil {
		return nil, err
	}
	switch {
	case !slices.Contains([]string{"first", "last", "equal", "ends"}, m.Credit):
		return nil, badField("credit", "Choose who gets the credit for a sale.")
	case m.Days < 1 || m.Days > 180:
		return nil, badField("days", "Choose between 1 and 180 days.")
	case !(m.Margin >= 1 && m.Margin <= 100):
		return nil, badField("margin", "Choose between 1 and 100 percent.")
	case !(m.Mail >= 0 && m.SMS >= 0 && m.Call >= 0 && m.Mail+m.SMS+m.Call < 1e6):
		return nil, bad("A price cannot be less than 0.")
	case m.Hold < 0 || m.Hold > 50:
		return nil, badField("hold_pct", "Leave out at most half of your customers.")
	case m.From < 0:
		return nil, badField("approve_from", "Choose a number of people.")
	case slices.ContainsFunc(m.Approve, func(k string) bool { return checkSQL[k] == "" }):
		return nil, badField("approve", "Choose what needs an approval.")
	}
	if !id.Can("marketing.approve") && (!slices.Equal(m.Approve, was.Approve) || m.From != was.From || m.Two != was.Two) {
		return nil, forbidden()
	}
	if m.Approve == nil {
		m.Approve = []string{}
	}
	fresh := m.Hold > 0 && (was.Hold == 0 || in.Fresh)
	_, err = s.DB.Sys.Exec(ctx, `INSERT INTO mkt_setup AS u(company_id,credit,days,margin,mail_price,sms_price,call_price,approve,approve_from,two_people,hold_pct,hold_since) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,CASE WHEN $11::int>0 THEN now() END)
		ON CONFLICT (company_id) DO UPDATE SET credit=$2,days=$3,margin=$4,mail_price=$5,sms_price=$6,call_price=$7,approve=$8,approve_from=$9,two_people=$10,hold_pct=$11,hold_no=u.hold_no+$12::int,hold_since=CASE WHEN $11::int=0 THEN NULL WHEN $12::int=1 OR $11::int<>u.hold_pct THEN now() ELSE u.hold_since END`,
		id.Company, m.Credit, m.Days, m.Margin, m.Mail, m.SMS, m.Call, m.Approve, m.From, m.Two, m.Hold, map[bool]int{true: 1}[fresh])
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "mkt_setup", id.Company, M{"credit": m.Credit, "days": m.Days, "approve": m.Approve, "hold_pct": m.Hold})
	return s.mktSetupOf(ctx, id.Company)
}

// ── what it costs and what it brings ──

// Each sale and each new contact is shared among the marketing that reached this person before. Whatever brought a new contact is written down a moment after it.
// $1 from, $2 to, $3 currency, $4 days, $5 time zone, $6 a thousand emails, $7 currency of the bills, $8 a text, $9 a minute.
var mktCredit = `got AS MATERIALIZED (SELECT 'sale' AS what,'s'||row_number() OVER () AS n,contact_id,at,` + inCur("amount", "currency", "$3") + ` AS amount FROM ` + salesSQL + ` y WHERE at>=$1 AND at<$2 UNION ALL SELECT 'lead','l'||id,id,created_at,0 FROM contacts WHERE created_at>=$1 AND created_at<$2),
	seen AS (SELECT g.what,g.n,g.at,g.amount,t.kind,t.ref,min(t.at) AS a,max(t.at) AS z FROM got g JOIN mkt_touches t ON t.contact_id=g.contact_id AND t.at>g.at-make_interval(days=>$4::int) AND t.at<=g.at+CASE WHEN g.what='lead' AND t.kind IN ('ad','form','link','utm','source','event','article') THEN interval '1 hour' ELSE interval '0' END GROUP BY 1,2,3,4,5,6),
	ranked AS (SELECT *,(row_number() OVER (PARTITION BY n ORDER BY a,kind,ref)=1)::int AS f,(row_number() OVER (PARTITION BY n ORDER BY z DESC,kind,ref)=1)::int AS l,count(*) OVER (PARTITION BY n) AS c FROM seen),
	credit AS MATERIALIZED (SELECT what,n,amount,kind,ref,a,(at AT TIME ZONE $5)::date AS day,f::float8 AS first,l::float8 AS last,1.0::float8/c AS equal,CASE WHEN m=0 THEN (f+l)*0.5 ELSE (f+l)*0.4+CASE WHEN f+l=0 THEN 0.2/m ELSE 0 END END::float8 AS ends FROM (SELECT *,sum(CASE WHEN f+l=0 THEN 1 ELSE 0 END) OVER (PARTITION BY n) AS m FROM ranked) x)`

const mktWork = `work AS MATERIALIZED (SELECT 'campaign' AS kind,p.outreach_id::text AS ref,(p.sent_at AT TIME ZONE $5)::date AS day,count(*) AS people,sum(CASE o.channel WHEN 'email' THEN $6::float8/1000
			WHEN 'sms' THEN (SELECT coalesce(sum(CASE WHEN m.price>0 THEN m.price*money_rate($7,$3) ELSE m.parts*$8::float8 END),0) FROM sms m WHERE m.person_id=p.id AND m.status<>'failed')
			ELSE (SELECT coalesce(sum(CASE WHEN h.price>0 THEN h.price*money_rate($7,$3) ELSE $9::float8*extract(epoch FROM k.ended_at-k.answered_at)/60 END),0) FROM calls k LEFT JOIN call_charges h ON h.call_id=k.id AND h.status='done' WHERE k.id=p.call_id) END)::float8 AS cost
			FROM outreach_people p JOIN outreach o ON o.id=p.outreach_id WHERE p.sent_at>=$1 AND p.sent_at<$2 AND p.turn NOT LIKE 'test%' GROUP BY 1,2,3
		UNION ALL SELECT CASE WHEN broadcast_id IS NULL THEN 'series' ELSE 'broadcast' END,coalesce(broadcast_id,sequence_id)::text,(sent_at AT TIME ZONE $5)::date,count(*),sum(coalesce((SELECT (a.rates->>lower(coalesce(t.category,'marketing')))::float8*money_rate(a.rate_currency,$3) FROM meta_accounts a LEFT JOIN wa_templates t ON t.id=b.template_id WHERE a.id=coalesce(b.account_id,q.account_id)),0))
			FROM wa_recipients r LEFT JOIN wa_broadcasts b ON b.id=r.broadcast_id LEFT JOIN sequences q ON q.id=r.sequence_id WHERE r.sent_at>=$1 AND r.sent_at<$2 GROUP BY 1,2,3
		UNION ALL SELECT 'series',source_id::text,(at AT TIME ZONE $5)::date,count(*),sum(CASE way WHEN 'email' THEN $6::float8/1000 WHEN 'sms' THEN $8::float8 ELSE 0 END) FROM touches WHERE source='series' AND way<>'whatsapp' AND source_id IS NOT NULL AND at>=$1 AND at<$2 GROUP BY 1,2,3
		UNION ALL SELECT 'ad',c.id::text,i.day,i.reach,(i.spend*money_rate(c.currency,$3))::float8 FROM ad_insights i JOIN ad_campaigns c ON c.id=i.ad_campaign_id WHERE i.day>=($1::timestamptz AT TIME ZONE $5)::date AND i.day<=(($2::timestamptz-interval '1 second') AT TIME ZONE $5)::date
		UNION ALL SELECT 'post',t.post_id::text,(x.posted_at AT TIME ZONE $5)::date,sum(x.reach),0 FROM post_targets t JOIN social_posts x ON x.account_id=t.account_id AND x.external_id=t.external_id WHERE t.external_id<>'' AND x.posted_at>=$1 AND x.posted_at<$2 GROUP BY 2,3
		UNION ALL SELECT 'link',link_id::text,(link_at AT TIME ZONE $5)::date,count(*),0 FROM conversations WHERE link_id IS NOT NULL AND link_at>=$1 AND link_at<$2 GROUP BY 2,3
		UNION ALL SELECT 'form',form_id::text,(at AT TIME ZONE $5)::date,count(*),0 FROM form_fills WHERE form_id IS NOT NULL AND at>=$1 AND at<$2 GROUP BY 2,3
		UNION ALL SELECT 'coupon',coupon_id::text,(at AT TIME ZONE $5)::date,count(*),0 FROM coupon_uses WHERE at>=$1 AND at<$2 GROUP BY 2,3
		UNION ALL SELECT CASE WHEN campaign<>'' THEN 'utm' ELSE 'source' END,coalesce(nullif(lower(campaign),''),nullif(lower(source),''),way),(started_at AT TIME ZONE $5)::date,count(DISTINCT visitor_id),0 FROM visits WHERE outreach_id IS NULL AND way NOT IN ('','direct') AND started_at>=$1 AND started_at<$2 GROUP BY 1,2,3
		UNION ALL SELECT 'event',event_id::text,(created_at AT TIME ZONE $5)::date,count(*),0 FROM mkt_event_people WHERE state<>'cancelled' AND created_at>=$1 AND created_at<$2 GROUP BY 2,3
		UNION ALL SELECT 'article',post_id::text,day,sum(visits),0 FROM blog_days WHERE day>=($1::timestamptz AT TIME ZONE $5)::date AND day<=(($2::timestamptz-interval '1 second') AT TIME ZONE $5)::date GROUP BY 2,3)`

// partName is the name of a part, and nothing when it was deleted.
const partName = `CASE x.kind WHEN 'campaign' THEN (SELECT name FROM outreach WHERE id::text=x.ref) WHEN 'broadcast' THEN (SELECT name FROM wa_broadcasts WHERE id::text=x.ref) WHEN 'series' THEN (SELECT name FROM sequences WHERE id::text=x.ref) WHEN 'ad' THEN CASE WHEN x.ref='?' THEN 'Another ad' ELSE (SELECT name FROM ad_campaigns WHERE id::text=x.ref) END
	WHEN 'post' THEN (SELECT coalesce(nullif(left(body,90),''),'A '||kind) FROM posts WHERE id::text=x.ref) WHEN 'link' THEN (SELECT name FROM short_links WHERE id::text=x.ref) WHEN 'form' THEN (SELECT name FROM web_forms WHERE id::text=x.ref) WHEN 'coupon' THEN (SELECT name FROM coupons WHERE id::text=x.ref) WHEN 'event' THEN (SELECT name FROM mkt_events WHERE id::text=x.ref) WHEN 'article' THEN (SELECT name FROM blog_posts WHERE id::text=x.ref) ELSE x.ref END`

// partWay tells emails, texts and robo calls apart.
const partWay = `CASE WHEN x.kind='campaign' THEN coalesce((SELECT channel FROM outreach WHERE id::text=x.ref),'email') ELSE x.kind END`

// spentOf is the part of a cost that falls into some days.
func spentOf(from, to string) string {
	return "(k.amount*greatest(0,least(coalesce(k.until,k.day)," + to + ")-greatest(k.day," + from + ")+1)/(coalesce(k.until,k.day)-k.day+1))::float8"
}

func (m *mktSetup) args(from, to time.Time) []any {
	return []any{from, to, m.Cur, m.Days, m.zone, m.Mail, m.bills, m.SMS, m.Call}
}

func (m *mktSetup) loc() *time.Location {
	if l, err := time.LoadLocation(m.zone); err == nil {
		return l
	}
	return time.UTC
}

// planFigures adds up the plans that match. A sale still counts for a plan in the days after its end in which it can get the credit.
func planFigures(ctx context.Context, tx pgx.Tx, m *mktSetup, where string, extra ...any) (json.RawMessage, error) {
	n := 10
	for range extra {
		where = strings.Replace(where, "$?", "$"+strconv.Itoa(n), 1)
		n++
	}
	var a, b *time.Time
	where1 := where
	for i := range extra {
		where1 = strings.Replace(where1, "$"+strconv.Itoa(10+i), "$"+strconv.Itoa(1+i), 1)
	}
	if err := tx.QueryRow(ctx, "SELECT min(p.starts),max(p.ends) FROM mkt_plans p WHERE "+where1, extra...).Scan(&a, &b); err != nil || a == nil {
		return json.RawMessage("[]"), err
	}
	loc := m.loc()
	from, to := time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, loc), time.Date(b.Year(), b.Month(), b.Day()+1+m.Days, 0, 0, 0, 0, loc)
	today := "(now() AT TIME ZONE $5)::date"
	return db.List(ctx, tx, "WITH "+mktCredit+","+mktWork+` SELECT p.id,p.name,p.about,p.goal,p.target::float8,p.starts,p.ends,p.budget::float8,p.stop_at_budget,p.owner_id,p.color,p.told,(SELECT name FROM users u WHERE u.id=p.owner_id) AS owner,CASE WHEN p.starts>`+today+` THEN 'coming' WHEN p.ends<`+today+` THEN 'over' ELSE 'running' END AS state,
		(SELECT count(*) FROM mkt_parts x WHERE x.plan_id=p.id) AS parts,c.orders,c.amount,c.leads,(w.cost+k.spent)::float8 AS spent,k.later AS later,w.people
		FROM mkt_plans p CROSS JOIN LATERAL (SELECT coalesce(sum(c.`+m.Credit+`) FILTER (WHERE c.what='sale'),0)::float8 AS orders,coalesce(sum(c.`+m.Credit+`*c.amount),0)::float8 AS amount,coalesce(sum(c.`+m.Credit+`) FILTER (WHERE c.what='lead'),0)::float8 AS leads FROM mkt_parts x JOIN credit c ON c.kind=x.kind AND c.ref=x.ref WHERE x.plan_id=p.id AND c.day>=p.starts AND c.day<=p.ends+$4::int) c
		CROSS JOIN LATERAL (SELECT coalesce(sum(w.cost),0)::float8 AS cost,coalesce(sum(w.people),0)::bigint AS people FROM mkt_parts x JOIN work w ON w.kind=x.kind AND w.ref=x.ref WHERE x.plan_id=p.id AND w.day BETWEEN p.starts AND p.ends) w
		CROSS JOIN LATERAL (SELECT coalesce(sum(`+spentOf("k.day", today)+`),0) AS spent,coalesce(sum(k.amount),0)::float8-coalesce(sum(`+spentOf("k.day", today)+`),0) AS later FROM mkt_costs k WHERE k.plan_id=p.id) k
		WHERE `+where+" ORDER BY p.starts DESC,p.id DESC", append(m.args(from, to), extra...)...)
}

func (s *Server) plansShow(r *http.Request, id *Ident) (any, error) {
	m, err := s.mktSetupOf(r.Context(), id.Company)
	if err != nil {
		return nil, err
	}
	out := M{"setup": m}
	return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out["plans"], err = planFigures(r.Context(), tx, m, "p.ends>current_date-550")
		return err
	})
}

func (s *Server) planShow(r *http.Request, id *Ident) (any, error) {
	ctx, n := r.Context(), atoi(r.PathValue("id"))
	m, err := s.mktSetupOf(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	out := M{"setup": m}
	return out, s.tenant(r, id, func(tx pgx.Tx) error {
		l, err := planFigures(ctx, tx, m, "p.id=$?", n)
		if err != nil {
			return err
		}
		one := mapsOf(l)
		if len(one) == 0 {
			return notFound()
		}
		out["plan"] = one[0]
		var a, b time.Time
		if err = tx.QueryRow(ctx, "SELECT starts,ends FROM mkt_plans WHERE id=$1", n).Scan(&a, &b); err != nil {
			return err
		}
		loc := m.loc()
		args := append(m.args(time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, loc), time.Date(b.Year(), b.Month(), b.Day()+1+m.Days, 0, 0, 0, 0, loc)), n)
		with := "WITH " + mktCredit + "," + mktWork
		if out["parts"], err = db.List(ctx, tx, with+` SELECT x.id,x.kind,x.ref,`+partWay+` AS way,`+partName+` AS name,CASE WHEN x.kind='campaign' THEN (SELECT status FROM outreach WHERE id::text=x.ref) WHEN x.kind='broadcast' THEN (SELECT status FROM wa_broadcasts WHERE id::text=x.ref) ELSE '' END AS status,c.*,w.* FROM mkt_parts x JOIN mkt_plans p ON p.id=x.plan_id
			CROSS JOIN LATERAL (SELECT coalesce(sum(c.`+m.Credit+`) FILTER (WHERE c.what='sale'),0)::float8 AS orders,coalesce(sum(c.`+m.Credit+`*c.amount),0)::float8 AS amount,coalesce(sum(c.`+m.Credit+`) FILTER (WHERE c.what='lead'),0)::float8 AS leads FROM credit c WHERE c.kind=x.kind AND c.ref=x.ref) c
			CROSS JOIN LATERAL (SELECT coalesce(sum(w.cost),0)::float8 AS cost,coalesce(sum(w.people),0)::bigint AS people FROM work w WHERE w.kind=x.kind AND w.ref=x.ref AND w.day BETWEEN p.starts AND p.ends) w WHERE x.plan_id=$10 ORDER BY c.amount DESC,w.cost DESC,x.id`, args...); err != nil {
			return err
		}
		// Day by day, added up, until today.
		out["days"], err = db.List(ctx, tx, with+`,p AS (SELECT * FROM mkt_plans WHERE id=$10),d AS (SELECT g::date AS day FROM p,generate_series(p.starts,least(p.ends,(now() AT TIME ZONE $5)::date),interval '1 day') g),
			one AS (SELECT d.day,(SELECT coalesce(sum(c.`+m.Credit+`*c.amount),0) FROM mkt_parts x JOIN credit c ON c.kind=x.kind AND c.ref=x.ref WHERE x.plan_id=$10 AND c.day=d.day)::float8 AS amount,
				((SELECT coalesce(sum(w.cost),0) FROM mkt_parts x JOIN work w ON w.kind=x.kind AND w.ref=x.ref WHERE x.plan_id=$10 AND w.day=d.day)+(SELECT coalesce(sum(`+spentOf("d.day", "d.day")+`),0) FROM mkt_costs k WHERE k.plan_id=$10))::float8 AS cost FROM d)
			SELECT to_char(day,'YYYY-MM-DD') AS day,sum(amount) OVER (ORDER BY day)::float8 AS amount,sum(cost) OVER (ORDER BY day)::float8 AS cost FROM one ORDER BY day`, args...)
		return err
	})
}

// planThings is everything that can belong to a plan.
const planThings = `SELECT 'campaign' AS kind,id::text AS ref,name,channel AS way,coalesce(started_at,send_at,created_at) AS at FROM outreach WHERE kind<>'step'
	UNION ALL SELECT 'broadcast',id::text,name,'broadcast',coalesce(started_at,send_at,created_at) FROM wa_broadcasts UNION ALL SELECT 'series',id::text,name,'series',created_at FROM sequences UNION ALL SELECT 'ad',id::text,name,'ad',synced_at FROM ad_campaigns
	UNION ALL SELECT 'post',id::text,coalesce(nullif(left(body,90),''),'A '||kind),'post',coalesce(publish_at,created_at) FROM posts UNION ALL SELECT 'link',id::text,name,'link',created_at FROM short_links WHERE kind<>'message' UNION ALL SELECT 'form',id::text,name,'form',created_at FROM web_forms
	UNION ALL SELECT 'coupon',id::text,name,'coupon',created_at FROM coupons UNION ALL SELECT 'event',id::text,name,'event',starts_at FROM mkt_events UNION ALL SELECT 'article',id::text,name,'article',coalesce(live_at,publish_at,created_at) FROM blog_posts
	UNION ALL SELECT * FROM (SELECT CASE WHEN campaign<>'' THEN 'utm' ELSE 'source' END AS kind,coalesce(nullif(lower(campaign),''),nullif(lower(source),''),way) AS ref,max(coalesce(nullif(campaign,''),nullif(source,''),way)),CASE WHEN max(campaign)<>'' THEN 'utm' ELSE 'source' END,max(started_at) FROM visits WHERE outreach_id IS NULL AND way NOT IN ('','direct') AND started_at>now()-interval '400 days' GROUP BY 1,2) v`

func (s *Server) planChoices(r *http.Request, id *Ident) (rows any, err error) {
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		rows, err = db.List(r.Context(), tx, "SELECT y.*,x.plan_id,(SELECT name FROM mkt_plans p WHERE p.id=x.plan_id) AS plan FROM ("+planThings+") y LEFT JOIN mkt_parts x ON x.kind=y.kind AND x.ref=y.ref ORDER BY y.at DESC NULLS LAST LIMIT 1000")
		return err
	})
	return rows, err
}

// planAdd puts something into a plan. What was in another one moves. Plan 0 only takes it out.
func (s *Server) planAdd(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Parts []struct{ Kind, Ref string } `json:"parts"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	n, ctx := atoi(r.PathValue("id")), r.Context()
	if len(in.Parts) == 0 || len(in.Parts) > 200 {
		return nil, bad("Choose what belongs to the plan.")
	}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		var ok bool
		if n != 0 && tx.QueryRow(ctx, "SELECT true FROM mkt_plans WHERE id=$1", n).Scan(&ok) != nil {
			return notFound()
		}
		for _, p := range in.Parts {
			p.Ref = strings.ToLower(strings.TrimSpace(p.Ref))
			if !slices.Contains(partKinds, p.Kind) || p.Ref == "" || len(p.Ref) > 200 {
				return bad("Choose what belongs to the plan.")
			}
			if n == 0 {
				if _, err := tx.Exec(ctx, "DELETE FROM mkt_parts WHERE kind=$1 AND ref=$2", p.Kind, p.Ref); err != nil {
					return err
				}
				continue
			}
			// The word of an address may be written down before the first visit comes.
			if p.Kind != "utm" && p.Kind != "source" && tx.QueryRow(ctx, "SELECT true FROM ("+planThings+") y WHERE kind=$1 AND ref=$2 LIMIT 1", p.Kind, p.Ref).Scan(&ok) != nil {
				return conflict("Something that you chose was deleted. Load the page again.")
			}
			if _, err := tx.Exec(ctx, "INSERT INTO mkt_parts(company_id,plan_id,kind,ref) VALUES($1,$2,$3,$4) ON CONFLICT (company_id,kind,ref) DO UPDATE SET plan_id=$2", id.Company, n, p.Kind, p.Ref); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.changed("mkt_plans", id.Company)
	}
	return nil, err
}

func (s *Server) planTake(r *http.Request, id *Ident) (any, error) {
	return nil, s.tenant(r, id, func(tx pgx.Tx) error {
		t, err := tx.Exec(r.Context(), "DELETE FROM mkt_parts WHERE id=$1 AND plan_id=$2", atoi(r.PathValue("part")), atoi(r.PathValue("id")))
		if err == nil && t.RowsAffected() == 0 {
			err = notFound()
		}
		return err
	})
}

// mktCopy makes the same plan again, right after this one, with its costs but without its parts.
func (s *Server) mktCopy(r *http.Request, id *Ident) (any, error) {
	var to int64
	n, ctx := atoi(r.PathValue("id")), r.Context()
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "INSERT INTO mkt_plans(company_id,name,about,goal,target,starts,ends,budget,stop_at_budget,owner_id,color) SELECT company_id,left('Copy of '||name,200),about,goal,target,ends+1,ends+1+(ends-starts),budget,stop_at_budget,owner_id,color FROM mkt_plans WHERE id=$1 RETURNING id", n).Scan(&to); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO mkt_costs(company_id,plan_id,name,kind,amount,day,until) SELECT k.company_id,$2,k.name,k.kind,k.amount,k.day+(p.ends-p.starts+1),k.until+(p.ends-p.starts+1) FROM mkt_costs k JOIN mkt_plans p ON p.id=k.plan_id WHERE p.id=$1", n, to)
		if err != nil {
			return err
		}
		// Messages come along as drafts. Ads, posts, coupons and links stay with the first plan.
		for _, x := range []struct{ kind, perm, sql string }{
			{"campaign", "outreach.edit", copyCampaign},
			{"broadcast", "meta.edit", `INSERT INTO wa_broadcasts(company_id,name,account_id,template_id,variables,segment_id,quiet_days,from_hour,to_hour,template_b_id,variables_b,test_share,test_hours,test_by,topic_id,hold_share)
				SELECT company_id,left('Copy of '||name,200),account_id,template_id,variables,segment_id,quiet_days,from_hour,to_hour,template_b_id,variables_b,test_share,test_hours,test_by,topic_id,hold_share FROM wa_broadcasts WHERE id=$1 AND $2::bigint IS NOT NULL RETURNING id`},
		} {
			if !id.Can(x.perm) {
				continue
			}
			rows, err := tx.Query(ctx, "SELECT ref::bigint FROM mkt_parts WHERE plan_id=$1 AND kind=$2 ORDER BY id", n, x.kind)
			if err != nil {
				return err
			}
			refs, err := pgx.CollectRows(rows, pgx.RowTo[int64])
			if err != nil {
				return err
			}
			for _, ref := range refs {
				var made int64
				if err = tx.QueryRow(ctx, x.sql, ref, id.User).Scan(&made); db.NotFound(err) {
					continue // it was deleted
				} else if err != nil {
					return err
				}
				if _, err = tx.Exec(ctx, "INSERT INTO mkt_parts(company_id,plan_id,kind,ref) VALUES($1,$2,$3,$4)", id.Company, to, x.kind, itoa(made)); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return M{"id": to}, err
}

// mktTick looks at the budgets of the plans that run.
func (s *Server) mktTick(ctx context.Context) {
	s.tidyChecks(ctx)
	rows, err := s.DB.Sys.Query(ctx, "SELECT DISTINCT p.company_id FROM mkt_plans p JOIN companies c ON c.id=p.company_id AND c.status<>'suspended' AND c.modules && '{meta,outreach}'::text[] WHERE p.budget>0 AND p.told<100 AND p.starts<=current_date+1 AND p.ends>=current_date-1")
	if err != nil {
		slog.Error("marketing plans", "err", err)
		return
	}
	for _, company := range must(pgx.CollectRows(rows, pgx.RowTo[int64])) {
		m, err := s.mktSetupOf(ctx, company)
		if err != nil {
			continue
		}
		var l json.RawMessage
		if err = s.DB.Tenant(ctx, company, func(tx pgx.Tx) (err error) {
			l, err = planFigures(ctx, tx, m, "p.budget>0 AND p.told<100 AND p.starts<=current_date+1 AND p.ends>=current_date-1")
			return err
		}); err != nil {
			slog.Error("marketing plans", "company", company, "err", err)
			continue
		}
		for _, p := range mapsOf(l) {
			budget, spent, told := p["budget"].(float64), p["spent"].(float64), toInt(p["told"])
			share := int(math.Floor(spent / budget * 100))
			step := 0
			switch {
			case share >= 100:
				step = 100
			case share >= 80:
				step = 80
			}
			if step <= told {
				continue
			}
			n := int64(toInt(p["id"]))
			if t, err := s.DB.Sys.Exec(ctx, "UPDATE mkt_plans SET told=$2 WHERE id=$1 AND told<$2", n, step); err != nil || t.RowsAffected() == 0 {
				continue
			}
			text := fmt.Sprintf("“%v” used %d%% of its budget", p["name"], share)
			if step == 100 {
				text = fmt.Sprintf("“%v” used up its budget", p["name"])
				if p["stop_at_budget"] == true {
					text += s.planStop(ctx, company, n)
				}
			}
			s.tellPeople(ctx, company, s.planPeople(ctx, company, n), "plan", text, "Open the plan", "/marketing-plans/"+itoa(n))
			s.Emit(company, "plan.budget", M{"plan_id": n, "plan": p["name"], "percent": share, "spent": spent, "budget": budget, "currency": m.Cur})
			s.changed("mkt_plans", company)
		}
	}
}

// mapsOf reads rows that the database wrote as JSON.
func mapsOf(b json.RawMessage) (l []M) {
	if json.Unmarshal(b, &l) != nil {
		var one M
		if json.Unmarshal(b, &one) == nil && one != nil {
			l = []M{one}
		}
	}
	return l
}

func toInt(v any) int { n, _ := strconv.ParseFloat(fmt.Sprint(v), 64); return int(n) }

// planPeople is who answers for a plan, or else everybody who may change plans.
func (s *Server) planPeople(ctx context.Context, company, plan int64) []int64 {
	rows, err := s.DB.Sys.Query(ctx, "SELECT owner_id FROM mkt_plans WHERE id=$1 AND owner_id IS NOT NULL", plan)
	if err != nil {
		return nil
	}
	if l := must(pgx.CollectRows(rows, pgx.RowTo[int64])); len(l) > 0 {
		return l
	}
	return s.whoMay(ctx, company, strings.Split(mktEdit, "|"), 0)
}

// whoMay lists the active users with one of these rights, but not this one.
func (s *Server) whoMay(ctx context.Context, company int64, perms []string, not int64) []int64 {
	rows, err := s.DB.Sys.Query(ctx, "SELECT u.id FROM users u JOIN roles r ON r.id=u.role_id WHERE u.company_id=$1 AND u.status='active' AND r.permissions && $2 AND u.id<>$3 ORDER BY u.id LIMIT 50", company, perms, not)
	if err != nil {
		slog.Error("who may", "err", err)
		return nil
	}
	return must(pgx.CollectRows(rows, pgx.RowTo[int64]))
}

// planStop pauses what still costs money, and says what it did.
func (s *Server) planStop(ctx context.Context, company, plan int64) string {
	n := 0
	for _, q := range []string{
		"UPDATE outreach SET status='paused',why='The budget of the plan is used up.' WHERE company_id=$2 AND kind='campaign' AND status IN ('running','scheduled') AND id::text IN (SELECT ref FROM mkt_parts WHERE plan_id=$1 AND kind='campaign')",
		"UPDATE wa_broadcasts SET status='paused' WHERE company_id=$2 AND status IN ('sending','scheduled') AND id::text IN (SELECT ref FROM mkt_parts WHERE plan_id=$1 AND kind='broadcast')",
	} {
		t, err := s.DB.Sys.Exec(ctx, q, plan, company)
		if err != nil {
			slog.Error("stop a plan", "err", err)
			continue
		}
		n += int(t.RowsAffected())
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT id,account_id,external_id,name FROM ad_campaigns WHERE company_id=$2 AND status='ACTIVE' AND id::text IN (SELECT ref FROM mkt_parts WHERE plan_id=$1 AND kind='ad')", plan, company)
	if err != nil {
		return ""
	}
	failed := []string{}
	for _, c := range must(pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
		ID, Account int64
		Ext, Name   string
	}])) {
		a, err := s.account(ctx, "a.id=$1 AND a.enabled", c.Account)
		if err == nil {
			err = s.g(ctx, a.Token, "POST", c.Ext, nil, M{"status": "PAUSED"}, nil)
		}
		if err != nil {
			failed = append(failed, c.Name)
			continue
		}
		s.DB.Sys.Exec(ctx, "UPDATE ad_campaigns SET status='PAUSED',effective_status='PAUSED' WHERE id=$1", c.ID)
		n++
	}
	s.changed("outreach", company)
	text := ". Nothing had to be paused"
	if n > 0 {
		text = fmt.Sprintf(". Paused by itself: %d", n)
	}
	if len(failed) > 0 {
		text += ". Meta did not let us pause " + strings.Join(failed, ", ")
	}
	return text
}

// ── the report ──

// creditReport: what each kind of marketing brought by every way to share the credit, what it cost, and the way of customers until they buy.
func (s *Server) creditReport(ctx context.Context, company int64, sp span, out M, one, list query) error {
	m, err := s.mktSetupOf(ctx, company)
	if err != nil {
		return err
	}
	args, with := m.args(sp.from, sp.to), "WITH "+mktCredit+","+mktWork
	out["setup"] = m
	own := spentOf("($1::timestamptz AT TIME ZONE $5)::date", "(($2::timestamptz-interval '1 second') AT TIME ZONE $5)::date")
	one("totals", with+` SELECT (SELECT count(*) FROM got WHERE what='sale') AS all_orders,(SELECT coalesce(sum(amount),0)::float8 FROM got) AS all_amount,(SELECT count(DISTINCT n) FROM credit WHERE what='sale') AS orders,(SELECT coalesce(sum(last*amount),0)::float8 FROM credit) AS amount,(SELECT count(DISTINCT n) FROM credit WHERE what='lead') AS leads,
		(SELECT coalesce(sum(cost),0)::float8 FROM work) AS counted,(SELECT coalesce(sum(`+own+`),0) FROM mkt_costs k) AS own,(SELECT count(*) FROM (SELECT contact_id,min(at) AS at FROM `+salesSQL+` y WHERE contact_id IS NOT NULL GROUP BY 1) f WHERE f.at>=$1 AND f.at<$2 AND EXISTS (SELECT 1 FROM got g JOIN credit c ON c.n=g.n WHERE g.what='sale' AND g.contact_id=f.contact_id)) AS buyers,$3::text AS currency`, args...)
	list("rows", with+` SELECT x.*,`+partWay+` AS way,coalesce(`+partName+`,'Deleted') AS name,(SELECT p.name FROM mkt_parts q JOIN mkt_plans p ON p.id=q.plan_id WHERE q.kind=x.kind AND q.ref=x.ref) AS plan FROM (SELECT coalesce(c.kind,w.kind) AS kind,coalesce(c.ref,w.ref) AS ref,coalesce(w.people,0) AS people,coalesce(w.cost,0)::float8 AS cost,coalesce(c.orders,0) AS orders,coalesce(c.leads,0) AS leads,coalesce(c.first,0) AS first,coalesce(c.last,0) AS last,coalesce(c.equal,0) AS equal,coalesce(c.ends,0) AS ends
			FROM (SELECT kind,ref,sum(`+m.Credit+`) FILTER (WHERE what='sale') AS orders,sum(`+m.Credit+`) FILTER (WHERE what='lead') AS leads,sum(first*amount) AS first,sum(last*amount) AS last,sum(equal*amount) AS equal,sum(ends*amount) AS ends FROM credit GROUP BY 1,2) c FULL JOIN (SELECT kind,ref,sum(people)::bigint AS people,sum(cost) AS cost FROM work GROUP BY 1,2) w ON w.kind=c.kind AND w.ref=c.ref) x
		ORDER BY x.`+m.Credit+` DESC,x.cost DESC,x.people DESC LIMIT 200`, args...)
	list("ways", with+` SELECT way AS name,count(DISTINCT n) AS n,sum(amount*share)::float8 AS amount FROM (SELECT x.n,x.amount,x.`+m.Credit+` AS share,`+partWay+` AS way FROM credit x WHERE x.what='sale') z GROUP BY 1 ORDER BY 3 DESC`, args...)
	list("paths", with+` SELECT path,count(*) AS n,sum(amount)::float8 AS amount FROM (SELECT n,max(amount) AS amount,(array_agg(way ORDER BY a))[1:5] AS path FROM (SELECT x.n,x.a,x.amount,`+partWay+` AS way FROM credit x WHERE x.what='sale') z GROUP BY n) y GROUP BY 1 ORDER BY 2 DESC,3 DESC LIMIT 10`, args...)
	list("steps", with+` SELECT least(c,6)::int AS steps,count(*) AS n FROM (SELECT n,count(*) AS c FROM credit WHERE what='sale' GROUP BY 1) z GROUP BY 1 ORDER BY 1`, args...)
	list("wait", with+` SELECT w AS name,count(*) AS n FROM (SELECT CASE WHEN d<1 THEN 0 WHEN d<4 THEN 1 WHEN d<8 THEN 2 WHEN d<15 THEN 3 WHEN d<31 THEN 4 ELSE 5 END AS w FROM (SELECT g.n,extract(epoch FROM g.at-min(c.a))/86400 AS d FROM got g JOIN credit c ON c.n=g.n WHERE g.what='sale' GROUP BY 1,g.at) z) y GROUP BY 1 ORDER BY 1`, args...)
	list("days", with+` SELECT to_char(g,'YYYY-MM-DD') AS t,(SELECT coalesce(sum(last*amount),0) FROM credit WHERE day=g::date)::float8 AS amount,((SELECT coalesce(sum(cost),0) FROM work WHERE day=g::date)+(SELECT coalesce(sum(`+spentOf("g::date", "g::date")+`),0) FROM mkt_costs k))::float8 AS cost FROM generate_series(($1::timestamptz AT TIME ZONE $5)::date,(($2::timestamptz-interval '1 second') AT TIME ZONE $5)::date,interval '1 day') g ORDER BY g`, args...)
	list("costs", `SELECT kind AS name,sum(`+strings.NewReplacer("$5", "$3").Replace(own)+`)::float8 AS amount FROM mkt_costs k GROUP BY 1 HAVING sum(`+strings.NewReplacer("$5", "$3").Replace(own)+`)>0 ORDER BY 2 DESC`, sp.from, sp.to, m.zone)
	return nil
}
