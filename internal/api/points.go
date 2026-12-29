package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

const (
	pointMod  = "crm|meta|outreach"
	pointView = "outreach.view|meta.edit|settings.edit"
	pointEdit = "outreach.edit|meta.edit|settings.edit"
)

// pointAct is something that people do. The query gives contact_id and at. In it, $co is the company and $what the detail of the rule.
type pointAct struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"` // what the detail means, when there is one
	Part   string `json:"part"`
	Module string `json:"-"`
	SQL    string `json:"-"`
}

const (
	byVisitor = " JOIN visitors v ON v.id=x.visitor_id WHERE x.company_id=$co AND v.contact_id IS NOT NULL"
	byMail    = "FROM outreach_people x JOIN outreach o ON o.id=x.outreach_id WHERE x.company_id=$co AND x.contact_id IS NOT NULL AND x.turn NOT LIKE 'test%' AND "
	byOffer   = "FROM wa_recipients x WHERE x.company_id=$co AND x.contact_id IS NOT NULL AND "
)

var pointActs = []pointAct{
	{"visit", "Comes to the website", "", "Website", smsMod, "SELECT v.contact_id,x.started_at AS at FROM visits x" + byVisitor},
	{"page", "Opens a page", "Part of the address, for example /prices", "Website", smsMod, "SELECT v.contact_id,x.at FROM site_events x" + byVisitor + " AND x.kind='page' AND position(lower($what) IN lower(x.path))>0"},
	{"product", "Looks at a product", "Part of the name, or empty for all", "Website", smsMod, "SELECT v.contact_id,x.at FROM site_events x" + byVisitor + " AND x.kind='product' AND position(lower($what) IN lower(x.name))>0"},
	{"cart", "Puts something in the cart", "", "Website", smsMod, "SELECT v.contact_id,x.at FROM site_events x" + byVisitor + " AND x.kind='cart'"},
	{"search", "Searches on the website", "Part of the words, or empty for all", "Website", smsMod, "SELECT v.contact_id,x.at FROM site_events x" + byVisitor + " AND x.kind='search' AND position(lower($what) IN lower(x.name))>0"},
	{"form", "Fills a form or pop-up", "Part of its name, or empty for all", "Website", "", "SELECT contact_id,at FROM form_fills WHERE company_id=$co AND position(lower($what) IN lower(name))>0"},
	{"wait", "Waits for a product", "", "Website", smsMod, "SELECT contact_id,created_at AS at FROM product_waits WHERE company_id=$co"},
	{"mail_open", "Opens an email", "", "Email, SMS and calls", smsMod, "SELECT x.contact_id,x.opened_at AS at " + byMail + "o.channel='email' AND x.opened_at IS NOT NULL"},
	{"mail_click", "Clicks in an email or text", "", "Email, SMS and calls", smsMod, "SELECT x.contact_id,x.clicked_at AS at " + byMail + "x.clicked_at IS NOT NULL"},
	{"sms_reply", "Answers a text", "", "Email, SMS and calls", smsMod, "SELECT x.contact_id,x.replied_at AS at " + byMail + "o.channel='sms' AND x.replied_at IS NOT NULL"},
	{"robo_yes", "Says yes in a robo call", "", "Email, SMS and calls", smsMod, "SELECT x.contact_id,x.sent_at AS at " + byMail + "o.channel='call' AND x.choice='yes'"},
	{"wa_read", "Reads a broadcast", "", "Messages", "meta", "SELECT x.contact_id,x.read_at AS at " + byOffer + "x.read_at IS NOT NULL"},
	{"wa_click", "Opens the link of a broadcast", "", "Messages", "meta", "SELECT x.contact_id,x.clicked_at AS at " + byOffer + "x.clicked_at IS NOT NULL"},
	{"wa_reply", "Answers a broadcast", "", "Messages", "meta", "SELECT x.contact_id,x.replied_at AS at " + byOffer + "x.replied_at IS NOT NULL"},
	{"message", "Writes to us, once a day", "", "Messages", chatMod, "SELECT v.contact_id,max(m.created_at) AS at FROM messages m JOIN conversations v ON v.id=m.conversation_id WHERE m.company_id=$co AND m.direction='in' AND v.contact_id IS NOT NULL GROUP BY v.contact_id,m.created_at::date"},
	{"ad_lead", "Leaves the details in an ad", "", "Messages", "meta", "SELECT contact_id,filled_at AS at FROM ad_leads WHERE company_id=$co AND contact_id IS NOT NULL"},
	{"call", "Talks to us for 30 seconds or more", "", "Calls and meetings", "calls|telephony|dialer", "SELECT contact_id,started_at AS at FROM calls WHERE company_id=$co AND contact_id IS NOT NULL AND talk_seconds>=30"},
	{"called", "Calls us", "", "Calls and meetings", "calls|telephony|dialer", "SELECT contact_id,started_at AS at FROM calls WHERE company_id=$co AND contact_id IS NOT NULL AND direction='inbound'"},
	{"meeting", "Books a meeting", "", "Calls and meetings", "crm", "SELECT contact_id,created_at AS at FROM meetings WHERE company_id=$co AND contact_id IS NOT NULL AND status<>'cancelled'"},
	{"met", "Comes to a meeting", "", "Calls and meetings", "crm", "SELECT contact_id,starts_at AS at FROM meetings WHERE company_id=$co AND contact_id IS NOT NULL AND status='held'"},
	{"no_show", "Misses a meeting", "", "Calls and meetings", "crm", "SELECT contact_id,starts_at AS at FROM meetings WHERE company_id=$co AND contact_id IS NOT NULL AND status='missed'"},
	{"ticket", "Opens a ticket", "", "Calls and meetings", "crm", "SELECT contact_id,created_at AS at FROM tickets WHERE company_id=$co AND contact_id IS NOT NULL"},
	{"order", "Buys something", "", "Orders", "", "SELECT contact_id,at FROM " + salesSQL + " y WHERE company_id=$co AND contact_id IS NOT NULL"},
	{"coupon", "Uses a coupon", "", "Orders", smsMod, "SELECT contact_id,at FROM coupon_uses WHERE company_id=$co AND contact_id IS NOT NULL"},
	{"survey", "Answers a survey", "", "What they say", mktMod, "SELECT contact_id,done_at AS at FROM survey_answers WHERE company_id=$co AND contact_id IS NOT NULL AND done_at IS NOT NULL"},
	{"happy", "Is happy in a survey", "", "What they say", mktMod, "SELECT contact_id,done_at AS at FROM survey_answers WHERE company_id=$co AND contact_id IS NOT NULL AND mood='good'"},
	{"unhappy", "Is unhappy in a survey", "", "What they say", mktMod, "SELECT contact_id,done_at AS at FROM survey_answers WHERE company_id=$co AND contact_id IS NOT NULL AND mood='bad'"},
	{"review", "Writes a review", "", "What they say", mktMod, "SELECT contact_id,at FROM reviews WHERE company_id=$co AND contact_id IS NOT NULL"},
	{"off", "Wants no more offers", "", "Lost interest", "", "SELECT id AS contact_id,at FROM contacts k CROSS JOIN LATERAL (VALUES (email_off_at),(sms_off_at),(marketing_off_at)) o(at) WHERE company_id=$co AND at IS NOT NULL"},
	{"returned", "The email came back", "", "Lost interest", smsMod, "SELECT x.contact_id,x.returned_at AS at " + byMail + "x.returned_at IS NOT NULL"},
}

func actOf(key string) *pointAct {
	if i := slices.IndexFunc(pointActs, func(a pointAct) bool { return a.Key == key }); i >= 0 {
		return &pointActs[i]
	}
	return nil
}

type pointRule struct {
	ID                       int64
	Kind, Act, Detail, Match string
	Rules                    []segRule
	Points, Most, Days       int
}

// valueStages are the groups of customers, the best first.
var valueStages = []string{"best", "loyal", "new", "one_time", "at_risk", "sleeping", "lost"}

func pointResources() {
	again := func(h *hook) error {
		_, err := h.S.DB.Sys.Exec(h.R.Context(), "INSERT INTO point_setup(company_id) VALUES($1) ON CONFLICT (company_id) DO UPDATE SET run_at=NULL", h.ID.Company)
		h.S.wakePoints()
		return err
	}
	define(&Resource{Name: "point_rules", Module: pointMod, Label: "Rules for points", One: "rule", Table: "point_rules", View: pointView, Edit: pointEdit, Order: "t.id", Empty: "Say what makes somebody interesting, and what shows that they want to buy.",
		Extra: "(SELECT count(*) FROM contact_points p WHERE p.rule_id=t.id) AS people",
		Fields: []Field{f("kind", "Kind", "enum").E("who", "does").D("does").O().L(), f("act", "What people do", "text").L(), f("detail", "Only", "text").L(), f("match", "Match", "enum").E("all", "any").D("all"), f("rules", "Who they are", "json").D([]any{}),
			f("points", "Points", "int").D(5).B(-500, 500).L(), f("at_most", "Counts at most so many times", "int").D(5).B(1, 1000), f("days", "Counts for days", "int").D(90).B(1, 730), f("enabled", "On", "bool").D(true).L()},
		Before: func(h *hook) error {
			h.together("point_rules", "kind", "act", "detail", "match", "rules", "points", "at_most", "days", "enabled")
			if !h.New && h.str("kind") == "" { // there is no such rule
				return notFound()
			}
			if h.str("points") == "0" {
				return badField("points", "Give or take at least one point.")
			}
			if h.str("kind") == "who" {
				var l []segRule
				if json.Unmarshal([]byte(h.str("rules")), &l) != nil || len(l) == 0 || len(l) > 10 {
					return badField("rules", "Say who gets these points.")
				}
				if slices.ContainsFunc(l, func(r segRule) bool { return r.Field == "score" || r.Field == "level" }) {
					return badField("rules", "Points cannot depend on points.")
				}
				_, _, err := segmentWhere(h.str("match"), l, 1)
				return err
			}
			a := actOf(h.str("act"))
			if a == nil || a.Module != "" && !h.ID.moduleOn(a.Module) {
				return badField("act", "Choose what people do.")
			}
			if d := strings.TrimSpace(h.str("detail")); a.Key == "page" && d == "" {
				return badField("detail", "Say which page, for example /prices.")
			} else if a.Detail == "" && d != "" {
				h.Vals["detail"] = ""
			}
			return nil
		},
		Done: again})
	define(&Resource{Name: "contact_value", Module: pointMod + "|robocall", Label: "Customers", One: "customer", Table: "contact_value", View: "contacts.view|meta.edit|settings.edit", Edit: "contacts.edit", NoCreate: true, NoDelete: true, Order: "t.spent DESC,t.id", Empty: "People appear here after their first order.",
		Fields: []Field{f("contact_id", "Customer", "ref").To("contacts").RO().L(), f("stage", "Group", "enum").E(valueStages...).RO().L(), f("orders", "Orders", "int").RO().L(), f("spent", "Spent", "num").RO().L(), f("last_at", "Last order", "ts").RO().L(), f("next_at", "Next one expected", "ts").RO().L(),
			f("year", "Next 12 months", "num").RO().L(), f("pace", "Days between orders", "int").RO(), f("first_at", "First order", "ts").RO(), f("r", "How recently (5: just now)", "int").RO(), f("f", "How often (5: most)", "int").RO(), f("m", "How much (5: most)", "int").RO()}})
}

func (s *Server) pointRoutes() {
	h := s.handle
	h("GET /api/points", pointView, s.pointsShow)
	h("PUT /api/points", pointEdit, s.pointsSet)
	h("POST /api/points/examples", pointEdit, s.pointsExamples)
	h("GET /api/contacts/{id}/points", "contacts.view", s.pointsOf)
	h("GET /api/customer-value", "contacts.view|meta.edit|settings.edit|reports.view", s.valueShow)
	h("POST /api/customer-value/{stage}/group", "outreach.edit|meta.edit", s.valueGroup)
}

// ── working it out ──

// touched collects the contacts that did something. Their points are worked out again some seconds later.
type touched struct {
	sync.Mutex
	list map[int64]map[int64]bool // company, contacts
	sold map[int64]bool           // companies with a new sale
	wake chan struct{}
}

func (s *Server) wakePoints() {
	select {
	case s.touch.wake <- struct{}{}:
	default:
	}
}

// didSomething says that a contact did something, so that the points are looked at soon.
func (s *Server) didSomething(company, contact int64) {
	if contact == 0 {
		return
	}
	t := &s.touch
	t.Lock()
	defer t.Unlock()
	if t.list[company] == nil {
		t.list[company] = map[int64]bool{}
	}
	t.list[company][contact] = true
}

// touchEvent reads who an event is about.
// The events that say somebody bought.
var bought = []string{"deal.won", "quote.accepted", "payment.paid", "chat.order", "order.confirmed", "site.order"}

func (s *Server) touchEvent(company int64, event string, data []byte) {
	if event == "contact.level" || event == "customer.group" || strings.HasPrefix(event, "record.") {
		return
	}
	var d struct {
		Contact *int64 `json:"contact_id"`
	}
	if json.Unmarshal(data, &d) != nil || d.Contact == nil {
		return
	}
	if slices.Contains(bought, event) { // who buys is a customer in every module, whichever module the sale came through
		ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		if t, err := s.DB.Sys.Exec(ctx, "UPDATE contacts SET status='customer',updated_at=now() WHERE id=$1 AND company_id=$2 AND status<>'customer'", *d.Contact, company); err == nil && t.RowsAffected() > 0 {
			s.changed("contacts", company)
		}
		stop()
	}
	s.didSomething(company, *d.Contact)
	if strings.Contains(event, "order") || strings.HasPrefix(event, "deal.") {
		s.touch.Lock()
		s.touch.sold[company] = true
		s.touch.Unlock()
	}
}

func (s *Server) pointsTick(ctx context.Context) {
	t := &s.touch
	t.Lock()
	list, sold := t.list, t.sold
	t.list, t.sold = map[int64]map[int64]bool{}, map[int64]bool{}
	t.Unlock()
	for company, who := range list {
		ids := make([]int64, 0, len(who))
		for id := range who {
			ids = append(ids, id)
		}
		var ready bool // before the first full run nothing is known to compare with
		s.DB.Sys.QueryRow(ctx, "SELECT run_at IS NOT NULL FROM point_setup WHERE company_id=$1", company).Scan(&ready)
		if ready {
			s.pointsRun(ctx, company, ids, false)
		}
	}
	for company := range sold {
		s.valueRun(ctx, company, false)
	}
	s.DB.Sys.Exec(ctx, "INSERT INTO point_setup(company_id) SELECT id FROM companies c WHERE NOT EXISTS (SELECT 1 FROM point_setup p WHERE p.company_id=c.id) ON CONFLICT DO NOTHING")
	rows, err := s.DB.Sys.Query(ctx, "SELECT company_id,run_at IS NULL,value_at IS NULL FROM point_setup WHERE run_at IS NULL OR value_at IS NULL OR run_at<now()-interval '1 hour' ORDER BY run_at NULLS FIRST LIMIT 20")
	if err != nil {
		slog.Error("points", "err", err)
		return
	}
	type due struct {
		Company      int64
		Fresh, First bool
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[due])
	if err != nil {
		slog.Error("points", "err", err)
		return
	}
	for _, d := range all {
		s.valueRun(ctx, d.Company, d.First) // first, because a rule may ask for the group
		s.pointsRun(ctx, d.Company, nil, d.Fresh)
	}
}

type levelMove struct {
	ID       int64
	Old, New string
	Points   int
}

// pointsRun works out the points of these contacts, or of all. Quiet: nobody is told about new levels.
func (s *Server) pointsRun(ctx context.Context, company int64, ids []int64, quiet bool) {
	fail := func(err error) { slog.Error("points", "company", company, "err", err) }
	var moves []levelMove
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(7701,$1::int)", company); err != nil {
			return err
		}
		// Nobody changes the settings or a rule while everybody is counted, so that no change gets lost.
		lock := map[bool]string{true: " FOR UPDATE"}[ids == nil]
		var warm, hot, half int
		if err := tx.QueryRow(ctx, "SELECT warm,hot,half_days FROM point_setup WHERE company_id=$1"+lock, company).Scan(&warm, &hot, &half); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "SELECT id,kind,act,detail,match,rules,points,at_most,days FROM point_rules WHERE company_id=$1 AND enabled ORDER BY id FOR KEY SHARE", company)
		if err != nil {
			return err
		}
		rules, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x pointRule, err error) {
			var raw []byte
			if err = r.Scan(&x.ID, &x.Kind, &x.Act, &x.Detail, &x.Match, &raw, &x.Points, &x.Most, &x.Days); err == nil {
				err = json.Unmarshal(raw, &x.Rules)
			}
			return x, err
		})
		if err != nil {
			return err
		}
		args := []any{company, ids}
		arg := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(len(args)) }
		parts := []string{"SELECT NULL::bigint AS contact_id,NULL::bigint AS rule_id,0 AS points,0 AS times,NULL::timestamptz AS last_at WHERE false"}
		for _, r := range rules {
			if r.Kind == "who" {
				where, vals, err := segmentWhere(r.Match, r.Rules, len(args)+1)
				if err != nil { // the group or topic is gone
					continue
				}
				args = append(args, vals...)
				parts = append(parts, fmt.Sprintf("SELECT k.id,%s::bigint,%s::int,1,NULL FROM contacts k WHERE k.company_id=$1 AND ($2::bigint[] IS NULL OR k.id=ANY($2)) AND %s", arg(r.ID), arg(r.Points), where))
				continue
			}
			a := actOf(r.Act)
			if a == nil {
				continue
			}
			src := strings.ReplaceAll(a.SQL, "$co", "$1")
			if strings.Contains(src, "$what") {
				src = strings.ReplaceAll(src, "$what", arg(strings.TrimSpace(r.Detail))+"::text")
			}
			weight := "1"
			if half > 0 {
				weight = "power(0.5,extract(epoch FROM now()-at)/86400/" + arg(half) + "::float8)"
			}
			parts = append(parts, fmt.Sprintf("SELECT contact_id,%s::bigint,round(%s::int*sum(w))::int,count(*)::int,max(at) FROM (SELECT contact_id,at,%s AS w,row_number() OVER (PARTITION BY contact_id ORDER BY at DESC) AS n FROM (%s) e WHERE at<=now() AND at>now()-make_interval(days=>%s::int) AND ($2::bigint[] IS NULL OR contact_id=ANY($2))) x WHERE n<=%s::int GROUP BY contact_id",
				arg(r.ID), arg(r.Points), weight, src, arg(r.Days), arg(r.Most)))
		}
		level := "CASE WHEN total>=" + arg(hot) + "::int THEN 'hot' WHEN total>=" + arg(warm) + "::int THEN 'warm' ELSE 'cold' END"
		rows, err = tx.Query(ctx, `WITH p AS MATERIALIZED (SELECT x.* FROM (`+strings.Join(parts, " UNION ALL ")+`) x JOIN contacts k ON k.id=x.contact_id AND k.company_id=$1 WHERE x.points<>0),
			gone AS (DELETE FROM contact_points o WHERE o.company_id=$1 AND ($2::bigint[] IS NULL OR o.contact_id=ANY($2)) AND NOT EXISTS (SELECT 1 FROM p WHERE p.contact_id=o.contact_id AND p.rule_id=o.rule_id)),
			kept AS (INSERT INTO contact_points(contact_id,rule_id,company_id,points,times,last_at) SELECT contact_id,rule_id,$1,points,times,last_at FROM p ON CONFLICT (contact_id,rule_id) DO UPDATE SET points=excluded.points,times=excluded.times,last_at=excluded.last_at
				WHERE (contact_points.points,contact_points.times,contact_points.last_at) IS DISTINCT FROM (excluded.points,excluded.times,excluded.last_at)),
			n AS (SELECT k.id,k.score,c.level AS old,coalesce(c.hand+k.score-c.total,k.score) AS hand,coalesce(w.who,0)::int AS who,coalesce(w.does,0)::int AS does FROM contacts k LEFT JOIN contact_scores c ON c.contact_id=k.id
				LEFT JOIN (SELECT p.contact_id,sum(p.points) FILTER (WHERE r.kind='who') AS who,sum(p.points) FILTER (WHERE r.kind<>'who') AS does FROM p JOIN point_rules r ON r.id=p.rule_id GROUP BY 1) w ON w.contact_id=k.id
				WHERE k.company_id=$1 AND ($2::bigint[] IS NULL OR k.id=ANY($2))),
			t AS (SELECT *,`+level+` AS level FROM (SELECT *,greatest(-1000,least(1000,hand+who+does)) AS total FROM n) y),
			s AS (INSERT INTO contact_scores(contact_id,company_id,hand,who,does,total,level) SELECT id,$1,hand,who,does,total,level FROM t ON CONFLICT (contact_id) DO UPDATE SET hand=excluded.hand,who=excluded.who,does=excluded.does,total=excluded.total,level=excluded.level,level_at=CASE WHEN contact_scores.level=excluded.level THEN contact_scores.level_at ELSE now() END
				WHERE (contact_scores.hand,contact_scores.who,contact_scores.does,contact_scores.total,contact_scores.level) IS DISTINCT FROM (excluded.hand,excluded.who,excluded.does,excluded.total,excluded.level)),
			c AS (UPDATE contacts k SET score=t.total FROM t WHERE k.id=t.id AND k.score<>t.total)
			SELECT id,coalesce(old,'cold'),level,total FROM t WHERE coalesce(old,'cold')<>level ORDER BY id`, args...)
		if err != nil {
			return err
		}
		if moves, err = pgx.CollectRows(rows, pgx.RowToStructByPos[levelMove]); err != nil || ids != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE point_setup SET run_at=now() WHERE company_id=$1", company)
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO customer_days(company_id,day,kind,name,n) SELECT $1,(now() AT TIME ZONE c.timezone)::date,'level',l,count(x.contact_id) FROM companies c CROSS JOIN unnest('{hot,warm,cold}'::text[]) l LEFT JOIN contact_scores x ON x.company_id=$1 AND x.level=l WHERE c.id=$1 GROUP BY 2,l
				ON CONFLICT (company_id,day,kind,name) DO UPDATE SET n=excluded.n`, company)
		}
		return err
	})
	if err != nil {
		fail(err)
		if ids == nil { // not at once again
			s.DB.Sys.Exec(ctx, "UPDATE point_setup SET run_at=now() WHERE company_id=$1", company)
		}
		return
	}
	if !quiet {
		for _, m := range moves {
			s.Emit(company, "contact.level", M{"contact_id": m.ID, "level": m.New, "before": m.Old, "points": m.Points})
		}
	}
}

type stageMove struct {
	ID       int64
	Old, New string
	Orders   int
	Spent    float64
	Days     int
}

// valueRun sorts everybody who bought something into groups. Somebody is late when they waited clearly longer than usual between two orders.
func (s *Server) valueRun(ctx context.Context, company int64, quiet bool) {
	var moves []stageMove
	cur := ""
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(7702,$1::int)", company); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "SELECT coalesce(nullif(settings->>'currency',''),'USD') FROM companies WHERE id=$1", company).Scan(&cur); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SELECT 1 FROM point_setup WHERE company_id=$1 FOR UPDATE", company); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `WITH u AS (SELECT * FROM point_setup WHERE company_id=$1),
			b AS (SELECT y.contact_id,count(*)::int AS orders,sum(coalesce(y.amount,0)*coalesce((SELECT per_base FROM currencies WHERE code=$2)/nullif(c.per_base,0),1)) AS spent,min(y.at) AS first_at,max(y.at) AS last_at FROM `+salesSQL+` y LEFT JOIN currencies c ON c.code=y.currency
				WHERE y.company_id=$1 AND EXISTS (SELECT 1 FROM contacts k WHERE k.id=y.contact_id AND k.company_id=$1) GROUP BY 1),
			g AS (SELECT *,CASE WHEN orders>1 THEN greatest(1,extract(epoch FROM last_at-first_at)/86400/(orders-1)) END AS own FROM b),
			o AS (SELECT coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY own),60) AS usual FROM g),
			p AS (SELECT g.*,(CASE WHEN orders>2 THEN own WHEN orders=2 THEN (own+usual)/2 ELSE usual END) AS pace,extract(epoch FROM now()-last_at)/86400 AS days,percent_rank() OVER (ORDER BY last_at) AS rr,percent_rank() OVER (ORDER BY orders) AS fr,percent_rank() OVER (ORDER BY spent) AS mr FROM g,o),
			q AS (SELECT p.*,least(5,1+floor(rr*5))::smallint AS r,least(5,1+floor(fr*5))::smallint AS f,least(5,1+floor(mr*5))::smallint AS m,CASE WHEN u.late_days>0 THEN u.late_days ELSE pace*1.5+7 END AS late,CASE WHEN u.lost_days>0 THEN u.lost_days ELSE pace*4+30 END AS lost,u.new_days FROM p,u),
			t AS (SELECT q.*,CASE WHEN days>lost THEN 'lost' WHEN days>late THEN CASE WHEN orders>1 AND f>=3 AND m>=3 THEN 'at_risk' ELSE 'sleeping' END WHEN orders=1 THEN CASE WHEN days<=new_days THEN 'new' ELSE 'one_time' END WHEN f>=4 AND m>=4 THEN 'best' ELSE 'loyal' END AS stage FROM q),
			was AS (SELECT contact_id,stage FROM contact_value WHERE company_id=$1),
			gone AS (DELETE FROM contact_value v WHERE company_id=$1 AND NOT EXISTS (SELECT 1 FROM b WHERE b.contact_id=v.contact_id)),
			s AS (INSERT INTO contact_value(contact_id,company_id,orders,spent,first_at,last_at,pace,next_at,year,r,f,m,stage) SELECT contact_id,$1,orders,spent,first_at,last_at,round(pace),CASE WHEN stage<>'lost' AND orders>1 THEN last_at+make_interval(secs=>pace*86400) END,CASE WHEN stage IN ('best','loyal') THEN round(spent/orders*365/pace) END,r,f,m,stage FROM t
				ON CONFLICT (contact_id) DO UPDATE SET orders=excluded.orders,spent=excluded.spent,first_at=excluded.first_at,last_at=excluded.last_at,pace=excluded.pace,next_at=excluded.next_at,year=excluded.year,r=excluded.r,f=excluded.f,m=excluded.m,stage=excluded.stage,stage_at=CASE WHEN contact_value.stage=excluded.stage THEN contact_value.stage_at ELSE now() END
				WHERE (contact_value.orders,contact_value.spent,contact_value.last_at,contact_value.pace,contact_value.r,contact_value.f,contact_value.m,contact_value.stage) IS DISTINCT FROM (excluded.orders,excluded.spent,excluded.last_at,excluded.pace,excluded.r,excluded.f,excluded.m,excluded.stage))
			SELECT t.contact_id,coalesce(was.stage,''),t.stage,t.orders,t.spent::float8,t.days::int FROM t LEFT JOIN was USING(contact_id) WHERE t.stage IS DISTINCT FROM was.stage ORDER BY 1`, company, cur)
		if err != nil {
			return err
		}
		if moves, err = pgx.CollectRows(rows, pgx.RowToStructByPos[stageMove]); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "UPDATE point_setup SET value_at=now() WHERE company_id=$1", company); err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO customer_days(company_id,day,kind,name,n) SELECT $1,(now() AT TIME ZONE c.timezone)::date,'value',l,count(x.contact_id) FROM companies c CROSS JOIN unnest($2::text[]) l LEFT JOIN contact_value x ON x.company_id=$1 AND x.stage=l WHERE c.id=$1 GROUP BY 2,l
				ON CONFLICT (company_id,day,kind,name) DO UPDATE SET n=excluded.n`, company, valueStages)
		}
		return err
	})
	if err != nil {
		slog.Error("customer value", "company", company, "err", err)
		s.DB.Sys.Exec(ctx, "UPDATE point_setup SET value_at=now() WHERE company_id=$1", company)
		return
	}
	if !quiet {
		for _, m := range moves {
			s.Emit(company, "customer.group", M{"contact_id": m.ID, "group": m.New, "before": m.Old, "orders": m.Orders, "spent": m.Spent, "currency": cur, "days": m.Days})
		}
	}
}

// ── what the panel shows ──

func (s *Server) pointsShow(r *http.Request, id *Ident) (any, error) {
	ctx, out := r.Context(), M{}
	acts := []pointAct{}
	for _, a := range pointActs {
		if a.Module == "" || id.moduleOn(a.Module) {
			acts = append(acts, a)
		}
	}
	out["acts"] = acts
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		for k, q := range map[string]string{
			"setup":  "SELECT warm,hot,half_days,run_at FROM point_setup",
			"levels": "SELECT count(*) FILTER (WHERE level='hot') AS hot,count(*) FILTER (WHERE level='warm') AS warm,count(*) FILTER (WHERE level='cold') AS cold,(SELECT count(*) FROM contacts) AS people FROM contact_scores"} {
			if out[k], err = db.One(ctx, tx, q); err != nil && !db.NotFound(err) {
				return err
			}
		}
		if out["rules"], err = db.List(ctx, tx, "SELECT r.id,r.kind,r.act,r.detail,r.match,r.rules,r.points,r.at_most,r.days,r.enabled,(SELECT count(*) FROM contact_points p WHERE p.rule_id=r.id) AS people FROM point_rules r ORDER BY r.id"); err != nil {
			return err
		}
		out["top"], err = db.List(ctx, tx, `SELECT k.id,k.name,s.total,s.who,s.does,s.hand,s.level,s.level_at,(SELECT json_agg(x) FROM (SELECT p.rule_id,p.points,p.times,p.last_at FROM contact_points p WHERE p.contact_id=k.id ORDER BY abs(p.points) DESC,p.rule_id LIMIT 3) x) AS why
			FROM contact_scores s JOIN contacts k ON k.id=s.contact_id WHERE s.total>0 ORDER BY s.total DESC,k.id LIMIT 10`)
		return err
	})
	return out, err
}

func (s *Server) pointsSet(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Warm, Hot *int
		Half      *int `json:"half_days"`
		New       *int `json:"new_days"`
		Late      *int `json:"late_days"`
		Lost      *int `json:"lost_days"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	for k, v := range map[string]*int{"half_days": in.Half, "new_days": in.New, "late_days": in.Late, "lost_days": in.Lost} {
		if v != nil && (*v < 0 || *v > 3650) {
			return nil, badField(k, "Use 0 to 3650 days.")
		}
	}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		var warm, hot, late, lost int
		if err := tx.QueryRow(r.Context(), `INSERT INTO point_setup(company_id,warm,hot,half_days,new_days,late_days,lost_days) VALUES($1,coalesce($2,30),coalesce($3,60),coalesce($4,30),coalesce($5,30),coalesce($6,0),coalesce($7,0))
			ON CONFLICT (company_id) DO UPDATE SET warm=coalesce($2,point_setup.warm),hot=coalesce($3,point_setup.hot),half_days=coalesce($4,point_setup.half_days),new_days=coalesce($5,point_setup.new_days),late_days=coalesce($6,point_setup.late_days),lost_days=coalesce($7,point_setup.lost_days),run_at=NULL,value_at=NULL RETURNING warm,hot,late_days,lost_days`,
			id.Company, in.Warm, in.Hot, in.Half, in.New, in.Late, in.Lost).Scan(&warm, &hot, &late, &lost); err != nil {
			return err
		}
		if warm < 1 || hot <= warm || hot > 1000 {
			return badField("hot", "Hot needs more points than warm, and warm at least one.")
		}
		if late > 0 && lost > 0 && lost <= late {
			return badField("lost_days", "Somebody is lost later than late.")
		}
		return nil
	})
	if err == nil {
		s.wakePoints()
	}
	return M{"ok": true}, err
}

// examplePoints are rules to start with, for the modules that the company has.
var examplePoints = []pointRule{
	{Kind: "does", Act: "page", Detail: "/price", Points: 10, Most: 3, Days: 60}, {Kind: "does", Act: "product", Points: 4, Most: 5, Days: 60}, {Kind: "does", Act: "cart", Points: 15, Most: 2, Days: 30}, {Kind: "does", Act: "form", Points: 20, Most: 2, Days: 90},
	{Kind: "does", Act: "mail_click", Points: 8, Most: 4, Days: 60}, {Kind: "does", Act: "mail_open", Points: 2, Most: 5, Days: 60}, {Kind: "does", Act: "message", Points: 10, Most: 3, Days: 60}, {Kind: "does", Act: "ad_lead", Points: 20, Most: 1, Days: 60},
	{Kind: "does", Act: "call", Points: 10, Most: 3, Days: 60}, {Kind: "does", Act: "meeting", Points: 25, Most: 2, Days: 60}, {Kind: "does", Act: "no_show", Points: -10, Most: 2, Days: 60}, {Kind: "does", Act: "off", Points: -40, Most: 1, Days: 365},
	{Kind: "who", Points: 10, Rules: []segRule{{Field: "orders", Op: "more", Value: "1"}}}, {Kind: "who", Points: 5, Rules: []segRule{{Field: "offers", Op: "is", Value: "yes"}}},
}

func (s *Server) pointsExamples(r *http.Request, id *Ident) (any, error) {
	n := 0
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		var some bool
		if err := tx.QueryRow(r.Context(), "SELECT EXISTS (SELECT 1 FROM point_rules)").Scan(&some); err != nil {
			return err
		} else if some {
			return conflict("There are rules already.")
		}
		for _, x := range examplePoints {
			if a := actOf(x.Act); a != nil && a.Module != "" && !id.moduleOn(a.Module) {
				continue
			}
			rules, _ := json.Marshal(append([]segRule{}, x.Rules...))
			if _, err := tx.Exec(r.Context(), "INSERT INTO point_rules(company_id,kind,act,detail,rules,points,at_most,days) VALUES($1,$2,$3,$4,$5,$6,greatest(1,$7),greatest(1,$8))", id.Company, x.Kind, x.Act, x.Detail, string(rules), x.Points, x.Most, x.Days); err != nil {
				return err
			}
			n++
		}
		_, err := tx.Exec(r.Context(), "INSERT INTO point_setup(company_id) VALUES($1) ON CONFLICT (company_id) DO UPDATE SET run_at=NULL", id.Company)
		return err
	})
	if err == nil {
		s.wakePoints()
	}
	return M{"added": n}, err
}

// pointsOf says why a contact has these points, and what the contact is worth.
func (s *Server) pointsOf(r *http.Request, id *Ident) (any, error) {
	ctx, contact, out := r.Context(), atoi(r.PathValue("id")), M{}
	var there bool
	if err := s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT true FROM contacts WHERE id=$1", contact).Scan(&there)
	}); err != nil {
		return nil, err
	}
	labels := M{}
	for _, a := range pointActs {
		labels[a.Key] = a.Label
	}
	out["acts"] = labels
	return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if out["points"], err = db.One(ctx, tx, "SELECT s.total,s.hand,s.who,s.does,s.level,s.level_at,u.warm,u.hot,(SELECT count(*) FROM point_rules) AS rules FROM contact_scores s CROSS JOIN point_setup u WHERE s.contact_id=$1", contact); err != nil && !db.NotFound(err) {
			return err
		}
		if out["why"], err = db.List(ctx, tx, "SELECT p.points,p.times,p.last_at,r.kind,r.act,r.detail,r.rules,r.match FROM contact_points p JOIN point_rules r ON r.id=p.rule_id WHERE p.contact_id=$1 ORDER BY abs(p.points) DESC,r.id", contact); err != nil {
			return err
		}
		if out["value"], err = db.One(ctx, tx, "SELECT v.orders,v.spent::float8,v.first_at,v.last_at,v.next_at,v.year::float8,v.pace,v.r,v.f,v.m,v.stage,v.stage_at,$2::text AS currency FROM contact_value v WHERE v.contact_id=$1", contact, s.moneyOf(ctx, id.Company)); db.NotFound(err) {
			err = nil
		}
		return err
	})
}

func (s *Server) moneyOf(ctx context.Context, company int64) (cur string) {
	cur = "USD"
	s.DB.Sys.QueryRow(ctx, "SELECT coalesce(nullif(settings->>'currency',''),'USD') FROM companies WHERE id=$1", company).Scan(&cur)
	return cur
}

func (s *Server) valueShow(r *http.Request, id *Ident) (any, error) {
	ctx, out := r.Context(), M{"currency": s.moneyOf(r.Context(), id.Company)}
	return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if out["setup"], err = db.One(ctx, tx, "SELECT new_days,late_days,lost_days,value_at FROM point_setup"); err != nil && !db.NotFound(err) {
			return err
		}
		if out["totals"], err = db.One(ctx, tx, "SELECT count(*) AS people,coalesce(sum(spent),0)::float8 AS spent,coalesce(sum(orders),0)::int AS orders,count(*) FILTER (WHERE orders>1) AS again,coalesce(sum(year),0)::float8 AS year,coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY pace) FILTER (WHERE orders>1),0)::int AS pace FROM contact_value"); err != nil {
			return err
		}
		out["groups"], err = db.List(ctx, tx, `SELECT g.name,count(v.id) AS people,coalesce(sum(v.spent),0)::float8 AS spent,coalesce(sum(v.orders),0)::int AS orders,coalesce(avg(extract(epoch FROM now()-v.last_at)/86400),0)::int AS days,(SELECT sum(d.n)::int FROM customer_days d WHERE d.kind='value' AND d.name=g.name AND d.day=(SELECT max(day) FROM customer_days WHERE kind='value' AND day<=current_date-30)) AS before
			FROM unnest($1::text[]) WITH ORDINALITY g(name,i) LEFT JOIN contact_value v ON v.stage=g.name GROUP BY g.name,g.i ORDER BY g.i`, valueStages)
		return err
	})
}

// valueGroup gives the customer group for a group by value, so that a campaign can go to it.
func (s *Server) valueGroup(r *http.Request, id *Ident) (any, error) {
	stage := r.PathValue("stage")
	if !slices.Contains(valueStages, stage) {
		return nil, notFound()
	}
	names := map[string]string{"best": "Best customers", "loyal": "Customers who come back", "new": "New customers", "one_time": "Bought once", "at_risk": "Good customers who are late", "sleeping": "Sleeping customers", "lost": "Lost customers"}
	var n int64
	name := names[stage]
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		rules, _ := json.Marshal([]segRule{{Field: "value", Op: "is", Value: stage}})
		err := tx.QueryRow(r.Context(), "SELECT id,name FROM segments WHERE rules=$1::jsonb ORDER BY id LIMIT 1", string(rules)).Scan(&n, &name)
		if db.NotFound(err) {
			err = tx.QueryRow(r.Context(), "INSERT INTO segments(company_id,name,match,rules) VALUES($1,$2,'all',$3) RETURNING id", id.Company, name, string(rules)).Scan(&n)
		}
		return err
	})
	return M{"id": n, "name": name}, err
}

// customersReport: the groups, how they moved, who comes back, and which rules give points.
func customersReport(sp span, one, list query) {
	one("totals", "SELECT count(*) AS people,coalesce(sum(spent),0)::float8 AS spent,count(*) FILTER (WHERE orders>1) AS again,coalesce(sum(year),0)::float8 AS year,count(*) FILTER (WHERE first_at>=$1 AND first_at<$2) AS fresh,count(*) FILTER (WHERE stage IN ('at_risk','sleeping','lost') AND stage_at>=$1 AND stage_at<$2) AS left,$3::text AS currency FROM contact_value", sp.from, sp.to, sp.cur)
	list("groups", "SELECT g.name,count(v.id) AS n,coalesce(sum(v.spent),0)::float8 AS amount FROM unnest($1::text[]) WITH ORDINALITY g(name,i) LEFT JOIN contact_value v ON v.stage=g.name GROUP BY g.name,g.i ORDER BY g.i", valueStages)
	list("grid", "SELECT r,f,count(*) AS n,sum(spent)::float8 AS amount FROM contact_value GROUP BY 1,2 ORDER BY 1,2")
	list("days", "SELECT day,"+dayCols(valueStages)+" FROM customer_days WHERE kind='value' AND day>=($1 AT TIME ZONE $3)::date AND day<=(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date GROUP BY day ORDER BY day", sp.from, sp.to, sp.tz)
	list("levels", "SELECT day,"+dayCols([]string{"hot", "warm"})+" FROM customer_days WHERE kind='level' AND day>=($1 AT TIME ZONE $3)::date AND day<=(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date GROUP BY day ORDER BY day", sp.from, sp.to, sp.tz)
	list("rules", "SELECT r.kind,r.act,r.detail,r.rules,r.points,count(p.contact_id) AS people,coalesce(sum(p.points),0)::int AS given,count(*) FILTER (WHERE s.level='hot') AS hot FROM point_rules r LEFT JOIN contact_points p ON p.rule_id=r.id LEFT JOIN contact_scores s ON s.contact_id=p.contact_id WHERE r.enabled GROUP BY r.id ORDER BY abs(coalesce(sum(p.points),0)) DESC LIMIT 15")
	// Of those who bought for the first time in a month: how many bought again within so many months.
	list("again", `WITH o AS (SELECT contact_id,at,row_number() OVER (PARTITION BY contact_id ORDER BY at) AS n FROM `+salesSQL+` y WHERE contact_id IS NOT NULL),
		b AS (SELECT a.contact_id,a.at,(SELECT min(z.at) FROM o z WHERE z.contact_id=a.contact_id AND z.n=2) AS second FROM o a WHERE a.n=1 AND a.at>=date_trunc('month',now() AT TIME ZONE $1) AT TIME ZONE $1-interval '11 months')
		SELECT to_char(date_trunc('month',at AT TIME ZONE $1),'YYYY-MM-DD') AS month,count(*) AS people,`+monthsAgain()+` FROM b GROUP BY 1 ORDER BY 1`, sp.tz)
}

func dayCols(names []string) string {
	l := []string{}
	for _, n := range names {
		l = append(l, "coalesce(sum(n) FILTER (WHERE name='"+n+"'),0)::int AS "+n)
	}
	return strings.Join(l, ",")
}

// monthsAgain counts second orders within 1 to 6 months. A month that is not over yet for everybody stays empty.
func monthsAgain() string {
	l := []string{}
	for i := 1; i <= 6; i++ {
		l = append(l, fmt.Sprintf("CASE WHEN max(at)+interval '%d months'<=now() THEN count(*) FILTER (WHERE second<=at+interval '%d months')::int END AS m%d", i, i, i))
	}
	return strings.Join(l, ",")
}
