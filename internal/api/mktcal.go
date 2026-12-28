package api

import (
	"math"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// ── one calendar for everything that goes out ──

func (s *Server) mktCalendar(r *http.Request, id *Ident) (any, error) {
	ctx, q := r.Context(), r.URL.Query()
	from, e1 := time.Parse(time.DateOnly, q.Get("from"))
	to, e2 := time.Parse(time.DateOnly, q.Get("to"))
	if e1 != nil || e2 != nil || !to.After(from) || to.Sub(from) > 100*24*time.Hour {
		return nil, bad("Choose a month.")
	}
	m, err := s.mktSetupOf(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	loc, out := m.loc(), M{}
	a, b := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc), time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, loc)
	const plan = ",(SELECT x.plan_id FROM mkt_parts x WHERE x.kind=y.kind AND x.ref=y.id::text) AS plan_id,EXISTS(SELECT 1 FROM mkt_checks c WHERE c.kind=y.kind AND c.ref=y.id AND c.state='waiting') AS asked"
	const all = `SELECT 'campaign' AS kind,id,channel AS way,name,coalesce(started_at,send_at) AS at,CASE WHEN status IN ('draft','scheduled') OR status='paused' AND started_at IS NULL THEN status ELSE 'sent' END AS state FROM outreach WHERE kind='campaign'
		UNION ALL SELECT 'broadcast',id,'whatsapp',name,coalesce(started_at,send_at),CASE WHEN started_at IS NULL AND status IN ('draft','scheduled','paused') THEN status ELSE 'sent' END FROM wa_broadcasts
		UNION ALL SELECT 'post',p.id,'post',coalesce(nullif(left(body,90),''),'A '||kind),publish_at,CASE WHEN draft THEN 'draft' WHEN EXISTS (SELECT 1 FROM post_targets t WHERE t.post_id=p.id AND t.state<>'waiting') THEN 'sent' ELSE 'scheduled' END FROM posts p
		UNION ALL SELECT 'event',id,'event',name,starts_at,CASE WHEN state='draft' THEN 'draft' WHEN ends_at<now() THEN 'sent' ELSE 'scheduled' END FROM mkt_events WHERE state<>'cancelled'
		UNION ALL SELECT 'article',id,'article',name,coalesce(publish_at,live_at),CASE state WHEN 'live' THEN 'sent' WHEN 'planned' THEN 'scheduled' ELSE 'draft' END FROM blog_posts WHERE state<>'off'`
	return out, s.tenant(r, id, func(tx pgx.Tx) error {
		// A plain day in the time zone of the company, so that every browser shows the same one.
		if out["items"], err = db.List(ctx, tx, "SELECT y.*,to_char(y.at AT TIME ZONE $3,'YYYY-MM-DD') AS day,to_char(y.at AT TIME ZONE $3,'HH24:MI') AS time"+plan+" FROM ("+all+") y WHERE y.at>=$1 AND y.at<$2 ORDER BY y.at", a, b, m.zone); err != nil {
			return err
		}
		if out["open"], err = db.List(ctx, tx, "SELECT y.*"+plan+" FROM ("+all+") y WHERE y.at IS NULL AND y.state='draft' ORDER BY y.id DESC LIMIT 30"); err != nil {
			return err
		}
		if out["plans"], err = db.List(ctx, tx, "SELECT id,name,color,to_char(starts,'YYYY-MM-DD') AS starts,to_char(ends,'YYYY-MM-DD') AS ends FROM mkt_plans WHERE starts<$2::date AND ends>=$1::date ORDER BY starts,id", from, to); err != nil {
			return err
		}
		if out["notes"], err = db.List(ctx, tx, `SELECT * FROM (SELECT 'coupon' AS kind,id,name,to_char(ends_at AT TIME ZONE $3,'YYYY-MM-DD') AS day,NULL AS until FROM coupons WHERE enabled AND ends_at>=$1 AND ends_at<$2
			UNION ALL SELECT 'popup',id,name,to_char(greatest(starts_at,$1) AT TIME ZONE $3,'YYYY-MM-DD'),to_char(ends_at AT TIME ZONE $3,'YYYY-MM-DD') FROM site_boxes WHERE enabled AND starts_at<$2 AND starts_at>=$1) z ORDER BY day`, a, b, m.zone); err != nil {
			return err
		}
		out["special"], err = db.List(ctx, tx, `SELECT d.id,d.name,to_char(d.day+make_interval(years=>y),'YYYY-MM-DD') AS day,to_char(coalesce(d.until,d.day)+make_interval(years=>y),'YYYY-MM-DD') AS until FROM mkt_days d CROSS JOIN generate_series(0,30) y WHERE (y=0 OR d.yearly) AND d.day+make_interval(years=>y)<$2::date AND coalesce(d.until,d.day)+make_interval(years=>y)>=$1::date ORDER BY 3`, from, to)
		return err
	})
}

// mktMove gives something that did not go out yet another day, at the same hour.
func (s *Server) mktMove(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Kind, Day string
		ID        int64
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	day, err := time.Parse(time.DateOnly, in.Day)
	if err != nil {
		return nil, badField("day", "Choose a day.")
	}
	ctx := r.Context()
	m, err := s.mktSetupOf(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	table, col, may := "", "send_at", ""
	switch in.Kind {
	case "campaign":
		table, may = "outreach", "outreach.edit"
	case "broadcast":
		table, may = "wa_broadcasts", "meta.edit"
	case "post":
		table, col, may = "posts", "publish_at", postEdit
	case "event":
		table, col, may = "mkt_events", "starts_at", evEdit
	case "article":
		table, col, may = "blog_posts", "publish_at", blogEdit
	default:
		return nil, notFound()
	}
	if !id.Can(may) {
		return nil, forbidden()
	}
	return nil, s.tenant(r, id, func(tx pgx.Tx) error {
		free := "status IN ('draft','scheduled','paused') AND started_at IS NULL"
		if in.Kind == "post" {
			free = "(draft OR NOT EXISTS (SELECT 1 FROM post_targets t WHERE t.post_id=x.id AND t.state<>'waiting'))"
		}
		if in.Kind == "article" {
			free = "state IN ('draft','planned')"
		}
		if in.Kind == "event" {
			var n int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM mkt_event_people WHERE event_id=$1 AND state<>'cancelled'", in.ID).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return conflict("People registered already. Change the time in the event itself, so that they hear about it.")
			}
			free = "state<>'cancelled' AND ends_at>now()"
		}
		var was *time.Time
		var ok bool
		if err := tx.QueryRow(ctx, "SELECT "+col+","+free+" FROM "+table+" x WHERE id=$1 FOR UPDATE", in.ID).Scan(&was, &ok); err != nil {
			return err
		}
		if !ok && in.Kind == "event" {
			return conflict("This event is over or cancelled.")
		}
		if !ok {
			return conflict("This went out already.")
		}
		at := time.Date(day.Year(), day.Month(), day.Day(), 10, 0, 0, 0, m.loc())
		if was != nil {
			w := was.In(m.loc())
			at = time.Date(day.Year(), day.Month(), day.Day(), w.Hour(), w.Minute(), 0, 0, m.loc())
		}
		if at.Before(time.Now()) {
			return badField("day", "This time is over already. Choose a later day.")
		}
		if in.Kind == "event" {
			_, err := tx.Exec(ctx, "UPDATE mkt_events SET starts_at=$2::timestamptz,ends_at=$2::timestamptz+(ends_at-starts_at) WHERE id=$1", in.ID, at)
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE "+table+" SET "+col+"=$2 WHERE id=$1", in.ID, at); err != nil {
			return err
		}
		if in.Kind == "post" {
			_, err := tx.Exec(ctx, "UPDATE post_targets SET next_at=$2 WHERE post_id=$1 AND state='waiting'", in.ID, at)
			return err
		}
		return nil
	})
}

// ── people who get nothing, to compare ──

// sureOf says how sure it is that two shares of buyers differ, from 0 to 1.
func sureOf(n1, b1, n0, b0 float64) float64 {
	if n1 == 0 || n0 == 0 || b1+b0 == 0 || b1+b0 == n1+n0 {
		return 0
	}
	p := (b1 + b0) / (n1 + n0)
	z := math.Abs(b1/n1-b0/n0) / math.Sqrt(p*(1-p)*(1/n1+1/n0))
	return math.Erf(z / math.Sqrt2)
}

// compare turns the counts of two groups into what the marketing added.
func compare(x M) {
	n := func(k string) float64 { v, _ := x[k].(float64); return v }
	n1, b1, a1, n0, b0, a0 := n("n1"), n("b1"), n("a1"), n("n0"), n("b0"), n("a0")
	x["sure"] = sureOf(n1, b1, n0, b0)
	x["extra_buyers"], x["extra"] = 0.0, 0.0
	if n1 > 0 && n0 > 0 {
		x["extra_buyers"], x["extra"] = b1-b0/n0*n1, a1-a0/n0*n1
	}
}

// Two groups of people g(contact_id,at,held), and what they bought in the days after.
const twoGroups = `count(*) FILTER (WHERE NOT held)::float8 AS n1,count(*) FILTER (WHERE NOT held AND a.n>0)::float8 AS b1,coalesce(sum(a.amount) FILTER (WHERE NOT held),0)::float8 AS a1,count(*) FILTER (WHERE held)::float8 AS n0,count(*) FILTER (WHERE held AND a.n>0)::float8 AS b0,coalesce(sum(a.amount) FILTER (WHERE held),0)::float8 AS a0`

func (s *Server) comparisons(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	m, err := s.mktSetupOf(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	out := M{"setup": m}
	return out, s.tenant(r, id, func(tx pgx.Tx) error {
		if m.Hold > 0 && m.Since != nil {
			// Everybody who could get marketing when the group was made. People who said no are in neither group.
			raw, err := db.One(ctx, tx, `SELECT `+twoGroups+` FROM (SELECT k.id AS contact_id,greatest(k.created_at,$1) AS at,held_back(k.company_id,k.id) AS held FROM contacts k WHERE (k.email LIKE '%_@_%' AND k.email_off_at IS NULL OR length(k.phone_norm)>6 AND (k.sms_off_at IS NULL OR k.marketing_off_at IS NULL))) g
				LEFT JOIN LATERAL (SELECT count(*) AS n,sum(y.amount) FILTER (WHERE y.currency IN ($2,'')) AS amount FROM `+salesSQL+` y WHERE y.contact_id=g.contact_id AND y.at>=g.at) a ON true`, *m.Since, m.Cur)
			if err != nil {
				return err
			}
			x := mapsOf(raw)[0]
			compare(x)
			out["all"] = x
		}
		rows, err := db.List(ctx, tx, `WITH g AS (SELECT 'campaign' AS kind,p.outreach_id AS ref,p.contact_id,min(p.sent_at) AS at,false AS held FROM outreach_people p JOIN outreach o ON o.id=p.outreach_id AND o.hold_share>0 WHERE p.sent_at IS NOT NULL AND p.contact_id IS NOT NULL AND p.turn NOT LIKE 'test%' GROUP BY 1,2,3
				UNION ALL SELECT 'broadcast',p.broadcast_id,p.contact_id,min(p.sent_at),false FROM wa_recipients p JOIN wa_broadcasts b ON b.id=p.broadcast_id AND b.hold_share>0 WHERE p.sent_at IS NOT NULL AND p.contact_id IS NOT NULL GROUP BY 1,2,3
				UNION ALL SELECT kind,ref,contact_id,at,true FROM mkt_held)
			SELECT g.kind,g.ref,CASE g.kind WHEN 'campaign' THEN (SELECT name FROM outreach WHERE id=g.ref) ELSE (SELECT name FROM wa_broadcasts WHERE id=g.ref) END AS name,CASE g.kind WHEN 'campaign' THEN (SELECT channel FROM outreach WHERE id=g.ref) ELSE 'broadcast' END AS way,min(g.at) AS at,min(g.at)+make_interval(days=>$1::int)<now() AS over,`+twoGroups+`
			FROM g LEFT JOIN LATERAL (SELECT count(*) AS n,sum(y.amount) FILTER (WHERE y.currency IN ($2,'')) AS amount FROM `+salesSQL+` y WHERE y.contact_id=g.contact_id AND y.at>=g.at AND y.at<g.at+make_interval(days=>$1::int)) a ON true GROUP BY g.kind,g.ref ORDER BY at DESC LIMIT 100`, m.Days, m.Cur)
		if err != nil {
			return err
		}
		live := []M{}
		for _, x := range mapsOf(rows) {
			if x["name"] != nil {
				compare(x)
				live = append(live, x)
			}
		}
		out["rows"] = live
		return nil
	})
}
