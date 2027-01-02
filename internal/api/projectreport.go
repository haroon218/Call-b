package api

import (
	"context"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// projectSays is an example of what other programs get.
func projectSays(status, step, next string, done int) M {
	m := M{"id": 31, "project_id": 31, "number": "P-31", "project": "Office of Khan Traders", "contact_id": 77, "name": "Rabia Sheikh", "phone": "923001234567", "email": "rabia@example.com", "organization_id": 5, "deal_id": 40, "template": "Furnish an office", "status": status, "user_id": 4, "user": "Ayesha Khan",
		"starts_on": "2026-06-01", "ends_on": "2026-07-15", "steps": 5, "steps_done": done, "next_step": next, "hours": 22.5}
	if step != "" {
		m["step"] = step
	}
	return m
}

// projectReport says how projects go: in time or not, how many hours they take, and what an hour brings.
func projectReport(out M, sp span, one, list query) {
	cur := "'" + safeCur(sp.cur) + "'"
	const hrs = "round(coalesce(sum(h.seconds),0)/3600.0,1)::float8"
	in := "h.seconds IS NOT NULL AND h.started_at>=$1 AND h.started_at<$2"
	waiting := `(SELECT coalesce(sum(` + inCur("h.seconds/3600.0*p.rate", "p.currency", cur) + `),0) FROM project_hours h JOIN projects p ON p.id=h.project_id WHERE h.billable AND h.seconds IS NOT NULL AND p.status<>'cancelled' AND (h.bill_id IS NULL OR EXISTS (SELECT 1 FROM bills b WHERE b.id=h.bill_id AND b.status='void')))
		+(SELECT coalesce(sum(` + inCur("t.share*p.price/100", "p.currency", cur) + `),0) FROM project_steps t JOIN projects p ON p.id=t.project_id WHERE p.billing='steps' AND p.status<>'cancelled' AND t.done_at IS NOT NULL AND ` + notBilled + `)`
	billed := `(SELECT coalesce(sum(` + inCur("(b.total-b.credited)", "b.currency", cur) + `),0)::float8 FROM bills b WHERE b.status<>'void' AND b.created_at>=$1 AND b.created_at<$2 AND (b.id IN (SELECT bill_id FROM project_hours) OR b.id IN (SELECT bill_id FROM project_steps)))`
	one("totals", "SELECT (SELECT count(*) FROM projects t WHERE t.status='open') AS running,(SELECT count(*) FROM projects t WHERE t.created_at>=$1 AND t.created_at<$2) AS started,(SELECT count(*) FROM projects t WHERE t.status='done' AND t.done_at>=$1 AND t.done_at<$2) AS done,(SELECT count(*) FROM projects t WHERE "+projLate+") AS late,"+
		hrs+" AS hours,round(coalesce(sum(h.seconds) FILTER (WHERE h.billable),0)/3600.0,1)::float8 AS billable,"+billed+" AS billed,round(("+waiting+")::numeric,2)::float8 AS waiting FROM project_hours h WHERE "+in, sp.from, sp.to)
	list("series", `SELECT to_char(g,'YYYY-MM-DD') AS t,round(coalesce(sum(h.seconds) FILTER (WHERE h.billable),0)/3600.0,1)::float8 AS paid,round(coalesce(sum(h.seconds) FILTER (WHERE NOT h.billable),0)/3600.0,1)::float8 AS own
		FROM generate_series(($1::timestamptz AT TIME ZONE $3)::date::timestamp,(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date::timestamp,interval '1 `+visitStepOf(sp)+`') g LEFT JOIN project_hours h ON h.seconds IS NOT NULL AND (h.started_at AT TIME ZONE $3)>=g AND (h.started_at AT TIME ZONE $3)<g+interval '1 `+visitStepOf(sp)+`' AND h.started_at<$2 GROUP BY g ORDER BY g`, sp.from, sp.to, sp.tz)
	list("people", "SELECT coalesce(u.name,h.who) AS name,"+hrs+" AS hours,round(coalesce(sum(h.seconds) FILTER (WHERE h.billable),0)/3600.0,1)::float8 AS billable,count(DISTINCT h.project_id) AS projects,(SELECT count(*) FROM tasks k WHERE k.project_id IS NOT NULL AND k.assignee_id=u.id AND k.done_at>=$1 AND k.done_at<$2) AS tasks FROM project_hours h LEFT JOIN users u ON u.id=h.user_id WHERE "+in+" GROUP BY u.id,1 ORDER BY 2 DESC LIMIT 100", sp.from, sp.to)
	// what the finished part of a project brings for each hour, so that the next one gets the right price
	list("projects", `SELECT t.id,'P-'||t.number||' '||t.name AS name,coalesce((SELECT k.name FROM contacts k WHERE k.id=t.contact_id),'') AS customer,t.status,`+projLate+` AS late,(SELECT CASE WHEN count(*)=0 THEN 0 ELSE round(100.0*count(*) FILTER (WHERE x.done_at IS NOT NULL)/count(*)) END FROM project_steps x WHERE x.project_id=t.id)::float8 AS progress,
		t.budget_hours::float8 AS planned,y.n AS hours,CASE WHEN t.price>0 THEN round((`+inCur("t.price", "t.currency", cur)+`)::numeric,2)::float8 END AS price,CASE WHEN t.price>0 AND y.n>0 AND y.part>0 THEN round((`+inCur("t.price", "t.currency", cur)+`*y.part/100/y.n::numeric)::numeric,2)::float8 END AS hour
		FROM projects t CROSS JOIN LATERAL (SELECT round(coalesce(sum(x.seconds),0)/3600.0,1)::float8 AS n,CASE WHEN t.status='done' THEN 100 ELSE (SELECT coalesce(sum(z.share),0) FROM project_steps z WHERE z.project_id=t.id AND z.done_at IS NOT NULL) END AS part FROM project_hours x WHERE x.project_id=t.id) y
		WHERE t.status<>'cancelled' AND t.created_at<$2 AND (t.done_at IS NULL OR t.done_at>=$1) ORDER BY t.status='done',t.ends_on NULLS LAST,t.id LIMIT 100`, sp.from, sp.to)
	list("templates", `SELECT g.name,count(t.id) AS done,round(avg((SELECT max(x.ends_on)-min(x.starts_on)+1 FROM project_steps x WHERE x.project_id=t.id)))::int AS planned,round(avg(greatest(1,t.done_at::date-t.starts_on+1)))::int AS days,round(avg((SELECT coalesce(sum(x.seconds),0)/3600.0 FROM project_hours x WHERE x.project_id=t.id)),1)::float8 AS hours
		FROM project_templates g JOIN projects t ON t.template_id=g.id AND t.status='done' AND t.done_at>=$1 AND t.done_at<$2 GROUP BY g.id,g.name ORDER BY 2 DESC`, sp.from, sp.to)
	out["currency"] = sp.cur
}

// seedProjects gives the demo company two kinds of projects, and some that run, with hours.
func seedProjects(ctx context.Context, d *db.DB, co int64) error {
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT u.id FROM users u JOIN roles r ON r.id=u.role_id WHERE u.company_id=$1 AND u.status='active' AND r.name='Agent' ORDER BY u.id LIMIT 3", co)
		if err != nil {
			return err
		}
		who, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil || len(who) < 3 {
			return err
		}
		office := []projStep{{"Measure", 3, 0, "Agree on a day with the customer\nMeasure all rooms (3 h)\nTake photos"}, {"Plan and samples", 7, 30, "Draw the plan (6 h)\nBring fabric samples (2 h)\nGet a yes for the plan"}, {"Production", 21, 30, "Order the wood\nBuild the desks (40 h)\nCheck the quality (2 h)"}, {"Delivery and assembly", 3, 30, "Book the van\nPut everything together (16 h)\nTake the packaging back"}, {"Handover", 2, 10, "Walk through with the customer (1 h)\nAsk for a review"}}
		care := []projStep{{"Look at it", 2, 0, "Look at the damage (1 h)\nWrite down what is needed"}, {"Repair", 7, 0, "Get the parts\nRepair (5 h)"}, {"Bring it back", 2, 0, "Deliver (2 h)"}}
		var one, two int64
		if err = tx.QueryRow(ctx, "INSERT INTO project_templates(company_id,name,about,steps,on_won,billing,budget_hours,bill_self) VALUES($1,'Furnish an office','From the first measuring to the last chair.',$2::text::jsonb,false,'steps',80,true) RETURNING id", co, mustJSON(office)).Scan(&one); err != nil {
			return err
		}
		if err = tx.QueryRow(ctx, "INSERT INTO project_templates(company_id,name,about,steps,billing,rate,budget_hours) VALUES($1,'Repair by the hour','Customers pay for the time.',$2::text::jsonb,'hours',2500,10) RETURNING id", co, mustJSON(care)).Scan(&two); err != nil {
			return err
		}
		if rows, err = tx.Query(ctx, "SELECT id FROM contacts WHERE company_id=$1 ORDER BY id LIMIT 8", co); err != nil {
			return err
		}
		k, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil || len(k) < 8 {
			return err
		}
		for i, p := range []struct {
			name        string
			of          int64
			back, steps int // started so many days ago, and so many steps are done
			state       string
			price       float64
			lead        int64
		}{{"Showroom in Gulberg", one, 52, 5, "done", 860000, who[0]}, {"Office for 12 people", one, 24, 2, "open", 1250000, who[0]}, {"Reading room of a school", one, 19, 1, "open", 540000, who[1]}, {"Reception desk", one, 4, 0, "open", 310000, who[0]}, {"Six broken chairs", two, 9, 2, "open", 0, who[2]}, {"Table with a crack", two, 30, 3, "done", 0, who[2]}, {"Café in Model Town", one, 12, 1, "paused", 720000, who[1]}} {
			l, bill, rate, budget := office, "steps", 0, 80
			if p.of == two {
				l, bill, rate, budget = care, "hours", 2500, 10
			}
			days := 0
			for _, x := range l {
				days += x.Days
			}
			var n int64
			if err = tx.QueryRow(ctx, `INSERT INTO projects(company_id,name,about,contact_id,organization_id,template_id,lead_id,people,status,starts_on,ends_on,done_at,billing,price,rate,currency,budget_hours,shown,all_told,created_at) SELECT $1,$2,'',k.id,k.org_id,$3,$4,$5,$6,current_date-$7::int,current_date-$7::int+$8::int-1,
				CASE WHEN $6='done' THEN now()-interval '3 days' END,$9,$10,$11,'PKR',$12,true,$6='done',now()-make_interval(days=>$7::int) FROM contacts k WHERE k.id=$13 RETURNING id`, co, p.name, p.of, p.lead, []int64{who[(i+1)%3]}, p.state, p.back, days, bill, p.price, rate, budget, k[i]).Scan(&n); err != nil {
				return err
			}
			at := -p.back
			for j, x := range l {
				var st int64
				if err = tx.QueryRow(ctx, "INSERT INTO project_steps(company_id,project_id,name,position,starts_on,ends_on,share,done_at,done_by,late_told) VALUES($1,$2,$3,$4,current_date+$5::int,current_date+$6::int,$7,CASE WHEN $8 THEN least(now()-interval '1 day',(current_date+$6::int)+time '16:00') END,CASE WHEN $8 THEN $9::bigint END,true) RETURNING id",
					co, n, x.Name, j+1, at, at+max(x.Days, 1)-1, x.Share, j < p.steps, p.lead).Scan(&st); err != nil {
					return err
				}
				for q, v := range x.lines() {
					title, hours := taskLine(v)
					person := p.lead
					if q == 1 {
						person = who[(i+1)%3]
					}
					done := j < p.steps || j == p.steps && q == 0 && len(x.lines()) > 1 && p.back > 5
					if _, err = tx.Exec(ctx, "INSERT INTO tasks(company_id,title,kind,due_at,contact_id,assignee_id,project_id,step_id,position,hours,done_at) VALUES($1,$2,'todo',(current_date+$3::int)+time '12:00',$4,$5,$6,$7,$8,$9,CASE WHEN $10 THEN least(now()-interval '1 day',(current_date+$3::int)+time '11:00') END)", co, title, at+max(x.Days, 1)-1, k[i], person, n, st, q+1, hours, done); err != nil {
						return err
					}
				}
				at += x.Days
			}
			// hours on the days that are over
			if _, err = tx.Exec(ctx, `INSERT INTO project_hours(company_id,project_id,task_id,user_id,who,started_at,seconds,billable,note) SELECT $1,$2,t.id,t.assignee_id,(SELECT name FROM users WHERE id=t.assignee_id),t.done_at-make_interval(hours=>least(8,t.hours)::int),(least(8,t.hours)*3600*(0.8+(t.id%5)*0.1))::int,$3,''
				FROM tasks t WHERE t.project_id=$2 AND t.done_at IS NOT NULL AND t.hours>0`, co, n, bill == "hours"); err != nil {
				return err
			}
		}
		return nil
	})
}
