package api

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// visitReport says how many visits happened, how they went, what they brought, and who was not visited.
func visitReport(out M, sp span, one, list query) {
	const win = "v.day>=($1::timestamptz AT TIME ZONE $3)::date AND v.day<(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date+1 AND v.status<>'cancelled'"
	// without agreed amounts of the driver: the way from place to place, streets are longer than the line of a crow
	cur := "'" + safeCur(sp.cur) + "'"
	src := `(SELECT v.*,CASE WHEN lag(k.lat) OVER w IS NULL OR k.lat IS NULL OR v.in_at IS NULL THEN 0 ELSE km_between(lag(k.lat) OVER w,lag(k.lng) OVER w,k.lat,k.lng)*1.3 END AS way,k.area_id,
		coalesce((SELECT ` + inCur("q.value", "q.currency", cur) + ` FROM quotes q WHERE q.id=v.quote_id AND q.status NOT IN ('declined','withdrawn')),0)+coalesce((SELECT ` + inCur("(b.total-b.credited)", "b.currency", cur) + ` FROM bills b WHERE b.id=v.bill_id AND b.status<>'void'),0) AS sale
		FROM field_visits v JOIN contacts k ON k.id=v.contact_id WHERE ` + win + ` WINDOW w AS (PARTITION BY v.user_id,v.day ORDER BY v.in_at)) v`
	const counts = "count(*) AS n,count(*) FILTER (WHERE v.status='done') AS done,count(*) FILTER (WHERE v.status='nobody') AS nobody,count(*) FILTER (WHERE v.status='missed') AS missed,count(*) FILTER (WHERE v.result='good') AS good"
	const mins = ",round(avg(extract(epoch FROM v.out_at-v.in_at)/60) FILTER (WHERE v.status='done'))::int AS minutes"
	// what a person wrote down for the day counts, otherwise the way that we know
	const km = "(SELECT round(coalesce(sum(coalesce(d.km,y.way)),0)::numeric,1)::float8 FROM (SELECT x.user_id,x.day,sum(x.way) AS way FROM "
	ways := func(who string) string {
		return km + strings.TrimSuffix(src, " v") + " x" + who + " GROUP BY 1,2) y LEFT JOIN visit_days d ON d.user_id=y.user_id AND d.day=y.day)"
	}
	one("totals", "SELECT "+counts+",count(DISTINCT v.contact_id) FILTER (WHERE v.status='done') AS customers"+mins+",coalesce(sum(v.sale),0)::float8 AS sales,"+ways("")+" AS km FROM "+src, sp.from, sp.to, sp.tz)
	list("series", `SELECT to_char(g,'YYYY-MM-DD') AS t,count(v.id) FILTER (WHERE v.status='done') AS done,count(v.id) FILTER (WHERE v.status='nobody') AS nobody,count(v.id) FILTER (WHERE v.status='missed') AS missed
		FROM generate_series(($1::timestamptz AT TIME ZONE $3)::date::timestamp,(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date::timestamp,interval '1 `+visitStepOf(sp)+`') g LEFT JOIN field_visits v ON v.day>=g AND v.day<g+interval '1 `+visitStepOf(sp)+`' AND v.status<>'cancelled' AND v.day<=(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date GROUP BY g ORDER BY g`, sp.from, sp.to, sp.tz)
	list("people", "SELECT z.*,round((z.km*coalesce((SELECT km_price FROM visit_setup),0))::numeric,2)::float8 AS pay FROM (SELECT v.user_id AS id,coalesce(u.name,'Nobody') AS name,"+counts+",count(*) FILTER (WHERE v.away>coalesce((SELECT far_metres FROM visit_setup),300)) AS away"+mins+",coalesce(sum(v.sale),0)::float8 AS sales,"+ways(" WHERE x.user_id IS NOT DISTINCT FROM v.user_id")+" AS km FROM "+src+" LEFT JOIN users u ON u.id=v.user_id GROUP BY v.user_id,u.name) z ORDER BY z.done DESC,z.name", sp.from, sp.to, sp.tz)
	list("areas", "SELECT a.id,a.name,(SELECT count(*) FROM contacts k WHERE k.area_id=a.id) AS customers,count(DISTINCT v.contact_id) FILTER (WHERE v.status='done') AS visited,(SELECT count(*) FROM contacts k WHERE k.area_id=a.id)-count(DISTINCT v.contact_id) FILTER (WHERE v.status='done') AS left,count(v.id) FILTER (WHERE v.status='done') AS done,coalesce(sum(v.sale),0)::float8 AS sales FROM areas a LEFT JOIN "+src+" ON v.area_id=a.id WHERE a.active GROUP BY a.id ORDER BY a.position,a.id", sp.from, sp.to, sp.tz)
	list("kinds", "SELECT coalesce(g.name,'Without a kind') AS name,"+counts+mins+" FROM "+src+" LEFT JOIN visit_kinds g ON g.id=v.kind_id GROUP BY g.id,g.name ORDER BY 3 DESC", sp.from, sp.to, sp.tz)
	// what the answers say: how often each choice, how many yes, and the average of numbers
	list("answers", `SELECT p->>'label' AS label,p->>'kind' AS kind,CASE p->>'kind' WHEN 'choice' THEN v.answers->>(p->>'id') WHEN 'check' THEN CASE WHEN (v.answers->>(p->>'id'))='true' THEN 'Yes' ELSE 'No' END ELSE '' END AS answer,count(*) AS n,
		CASE p->>'kind' WHEN 'number' THEN round(avg((v.answers->>(p->>'id'))::numeric) FILTER (WHERE p->>'kind'='number'),1)::float8 END AS average
		FROM field_visits v CROSS JOIN LATERAL jsonb_array_elements(coalesce(v.steps,'[]')) p WHERE `+win+` AND p->>'kind' IN ('choice','check','number') AND v.answers ? (p->>'id') AND v.answers->>(p->>'id')<>'' GROUP BY 1,2,3 ORDER BY 1,4 DESC LIMIT 60`, sp.from, sp.to, sp.tz)
	out["currency"] = sp.cur
}

func visitStepOf(sp span) string {
	if sp.step == "week" {
		return "week"
	}
	return "day"
}

// seedVisits gives the demo company areas, kinds of visits, some weeks of visits and a route for today.
func seedVisits(ctx context.Context, d *db.DB, co int64) error {
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT u.id FROM users u JOIN roles r ON r.id=u.role_id WHERE u.company_id=$1 AND u.status='active' AND r.name='Agent' ORDER BY u.id LIMIT 3", co)
		if err != nil {
			return err
		}
		who, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil || len(who) < 3 {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO areas(company_id,name,about,cities,words,lat,lng,km,user_id,assign,position) VALUES
			($1,'Gulberg and Model Town','Shops along the boulevard and around the market.','{}','{Gulberg,"Model Town",Garden Town}',NULL,NULL,NULL,$2,true,1),
			($1,'Rest of Lahore','Everything in the city outside Gulberg.','{Lahore}','{}',31.5204,74.3587,25,$3,true,2),
			($1,'Karachi','Clifton, Saddar and the harbour.','{Karachi}','{}',NULL,NULL,NULL,$4,false,3),($1,'North','Islamabad and Rawalpindi.','{Islamabad,Rawalpindi}','{}',NULL,NULL,NULL,NULL,false,4)`, co, who[0], who[1], who[2]); err != nil {
			return err
		}
		spots := []struct {
			street   string
			lat, lng float64
		}{{"12 Main Boulevard, Gulberg III", 31.5102, 74.3441}, {"Liberty Market, Gulberg III", 31.5113, 74.3476}, {"45-B, Model Town", 31.4811, 74.3243}, {"Ferozepur Road, Garden Town", 31.5009, 74.3260}, {"MM Alam Road, Gulberg II", 31.5165, 74.3520}, {"Y Block, DHA Phase 3", 31.4745, 74.3768},
			{"Mall Road, Anarkali", 31.5664, 74.3141}, {"Link Road, Model Town", 31.4722, 74.3195}, {"Main Market, Gulberg II", 31.5208, 74.3498}, {"Johar Town, Block G1", 31.4697, 74.2728}}
		if rows, err = tx.Query(ctx, "SELECT id FROM contacts WHERE company_id=$1 AND city='Lahore' ORDER BY id LIMIT $2", co, len(spots)); err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		for i, n := range ids {
			if _, err = tx.Exec(ctx, "UPDATE contacts SET address=$2,lat=$3,lng=$4,place_from='visit' WHERE id=$1", n, spots[i].street, spots[i].lat, spots[i].lng); err != nil {
				return err
			}
		}
		// the others find their area by the town
		if _, err = tx.Exec(ctx, "UPDATE contacts SET area_id=area_for(company_id,city,address,lat,lng) WHERE company_id=$1", co); err != nil {
			return err
		}
		steps := []visitStep{{ID: "s1", Kind: "check", Label: "Our lamps stand at the front", Need: true}, {ID: "s2", Kind: "number", Label: "Pieces in the shop"}, {ID: "s3", Kind: "choice", Label: "Condition of the shelf", Of: []string{"Good", "Needs work", "Empty"}, Need: true}, {ID: "s4", Kind: "photo", Label: "Photo of the shelf"}, {ID: "s5", Kind: "text", Label: "What do customers ask for?"}}
		var shop, first, service int64
		if err = tx.QueryRow(ctx, "INSERT INTO visit_kinds(company_id,name,about,minutes,steps,position) VALUES($1,'Shop visit','Looking after shops that sell our lamps and chairs.',30,$2::text::jsonb,1) RETURNING id", co, mustJSON(steps)).Scan(&shop); err != nil {
			return err
		}
		if err = tx.QueryRow(ctx, "INSERT INTO visit_kinds(company_id,name,about,minutes,steps,position) VALUES($1,'First visit','Getting to know a new customer.',45,$2::text::jsonb,2) RETURNING id", co, mustJSON([]visitStep{{ID: "f1", Kind: "text", Label: "Who decides here?", Need: true}, {ID: "f2", Kind: "choice", Label: "Size of the shop", Of: []string{"Small", "Medium", "Large"}}, {ID: "f3", Kind: "photo", Label: "Photo from outside"}})).Scan(&first); err != nil {
			return err
		}
		if err = tx.QueryRow(ctx, "INSERT INTO visit_kinds(company_id,name,about,minutes,steps,position) VALUES($1,'Delivery and assembly','Bringing furniture and putting it together.',90,$2::text::jsonb,3) RETURNING id", co, mustJSON([]visitStep{{ID: "d1", Kind: "check", Label: "Everything is complete", Need: true}, {ID: "d2", Kind: "check", Label: "Packaging taken along"}, {ID: "d3", Kind: "signature", Label: "Signature of the customer", Need: true}})).Scan(&service); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO visit_setup(company_id,km_price,tell,again_days) VALUES($1,35,'',0)", co); err != nil {
			return err
		}
		words := []string{"Wants ten more of the small lamps in July.", "The shelf stood behind a pillar, we moved it to the window.", "Talked about the new chairs. Decides after Eid.", "Everything sold out, sends the order on Monday.", "The owner was away, his brother took the catalogue."}
		if rows, err = tx.Query(ctx, "SELECT id,coalesce(CASE WHEN area_id IS NULL THEN 0 ELSE area_id END,0),coalesce(lat,0),coalesce(lng,0) FROM contacts WHERE company_id=$1 AND city IN ('Lahore','Karachi') ORDER BY lat IS NULL,id LIMIT 24", co); err != nil {
			return err
		}
		type spot struct {
			ID, Area int64
			Lat, Lng float64
		}
		l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[spot])
		if err != nil {
			return err
		}
		var gulberg int64
		tx.QueryRow(ctx, "SELECT min(id) FROM areas WHERE company_id=$1", co).Scan(&gulberg)
		for back := 27; back > 0; back-- {
			for k := range 4 {
				x := l[(back*4+k*5)%len(l)]
				u := who[2]
				if x.Lat != 0 {
					u = who[1]
				}
				if x.Area == gulberg {
					u = who[0]
				}
				state, result := "done", []string{"good", "good", "later", "good", "no"}[(back+k)%5]
				if (back*3+k)%11 == 0 {
					state, result = "nobody", ""
				} else if (back*3+k)%17 == 0 {
					state, result = "missed", ""
				}
				if _, err = tx.Exec(ctx, `INSERT INTO field_visits(company_id,contact_id,user_id,kind_id,day,position,minutes,aim,status,steps,answers,in_at,in_lat,in_lng,in_acc,away,out_at,result,notes,source,created_at)
					SELECT $1,$2,$3,$4,x.d,$5,30,'',$6,CASE WHEN $6='done' THEN $7::text::jsonb END,CASE WHEN $6='done' THEN $8::text::jsonb ELSE '{}' END,CASE WHEN $6<>'missed' THEN x.a END,CASE WHEN $6<>'missed' THEN nullif($9::float8,0) END,CASE WHEN $6<>'missed' THEN nullif($10::float8,0) END,18,CASE WHEN $6<>'missed' AND $9::float8<>0 THEN $11::int END,CASE WHEN $6<>'missed' THEN x.a+make_interval(mins=>$12::int) END,$13,$14,'hand',now()-make_interval(days=>$15::int+3)
					FROM (SELECT (now() AT TIME ZONE 'Asia/Karachi')::date-$15::int AS d,(((now() AT TIME ZONE 'Asia/Karachi')::date-$15::int)+time '09:30'+make_interval(mins=>$5::int*55)) AT TIME ZONE 'Asia/Karachi' AS a) x WHERE extract(isodow FROM x.d)<6`,
					co, x.ID, u, shop, k, state, mustJSON(steps), mustJSON(M{"s1": (back+k)%4 != 0, "s2": 6 + (back*7+k*3)%19, "s3": []string{"Good", "Good", "Needs work", "Good", "Empty"}[(back+k*2)%5], "s5": ""}), x.Lat, x.Lng, 12+(back*13+k*29)%90, 18+(back*5+k*11)%35, result, map[bool]string{true: words[(back+k)%5]}[state == "done" && (back+k)%2 == 0], back); err != nil {
					return err
				}
			}
		}
		// the route of today, one visit is over already
		plan := []struct {
			n, hour int
			aim     string
			kind    int64
		}{{0, 0, "Show the new lamps", shop}, {7, 0, "", shop}, {1, 0, "Take back two broken chairs", shop}, {2, 13, "Meets with the owner", first}, {4, 0, "", shop}, {3, 0, "", shop}}
		for i, p := range plan {
			if p.n >= len(ids) {
				break
			}
			var at any
			if p.hour > 0 {
				at = fmt.Sprintf("%02d:00", p.hour)
			}
			if _, err = tx.Exec(ctx, "INSERT INTO field_visits(company_id,contact_id,user_id,kind_id,day,at,position,minutes,aim) VALUES($1,$2,$3,$4,(now() AT TIME ZONE 'Asia/Karachi')::date,$5::text::time,$6,$7,$8)", co, ids[p.n], who[0], p.kind, at, i+1, map[bool]int{true: 45, false: 30}[p.kind == first], p.aim); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(ctx, "INSERT INTO visit_rhythms(company_id,name,area_ids,every_days,weekdays,kind_id,who,per_day,ahead,ran_at,created_at) SELECT $1,'Shops in Lahore, every three weeks',array_agg(id),21,'{1,2,3,4,5}',$2,'area',6,7,NULL,$3 FROM areas WHERE company_id=$1 AND position<3", co, shop, time.Now().AddDate(0, 0, -28)); err != nil {
			return err
		}
		return nil
	})
}
