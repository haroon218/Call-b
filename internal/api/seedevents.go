package api

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/haroon218/call-b/internal/db"
)

// seedEvents adds events that are over, one of today, and some that are still to come, with the people who registered.
func seedEvents(ctx context.Context, d *db.DB, co int64) (err error) {
	run := func(q string, args ...any) {
		if err == nil {
			if _, err = d.Sys.Exec(ctx, q, args...); err != nil {
				err = fmt.Errorf("events: %w", err)
			}
		}
	}
	// at is counted from today, midnight in the zone of the company.
	add := func(name, about, kind, state string, day, from, to, seats, guests int, price float64, qs ...surveyItem) (id int64) {
		if err != nil {
			return
		}
		if qs == nil {
			qs = []surveyItem{}
		}
		q, _ := json.Marshal(qs)
		place, address, join := "Showroom Gulberg", "12 Main Boulevard, Lahore", ""
		if kind == "online" {
			place, address, join = "", "", "https://meet.example.com/northwind"
		}
		err = d.Sys.QueryRow(ctx, `INSERT INTO mkt_events(company_id,name,about,kind,place,address,join_url,starts_at,ends_at,state,seats,guests,price,currency,questions,ask,thanks,owner_id,tag,created_at)
			SELECT $1,$2,$3,$4,$5,$6,$7,(m+make_interval(mins=>$9::int)) AT TIME ZONE z,(m+make_interval(mins=>$10::int)) AT TIME ZONE z,$8,$11,$12,$13::numeric,CASE WHEN $13::numeric>0 THEN 'PKR' ELSE '' END,$14::text::jsonb,'Tell me by email about other events and new pieces.','We look forward to seeing you.',(SELECT min(id) FROM users WHERE company_id=$1),'events',now()-interval '40 days'
			FROM (SELECT c.timezone AS z,date_trunc('day',now() AT TIME ZONE c.timezone)+make_interval(days=>$15::int) AS m FROM companies c WHERE c.id=$1) x RETURNING id`,
			co, name, about, kind, place, address, join, state, from*60, to*60, seats, guests, price, string(q), day).Scan(&id)
		return
	}
	// people registers contacts from the list, one after the other over some days.
	people := func(event int64, first, n int, state string, days int) {
		run(`INSERT INTO mkt_event_people(company_id,event_id,contact_id,code,name,email,phone,guests,answers,state,source,hold_until,created_at)
			SELECT $1,$2,k.id,replace(gen_random_uuid()::text,'-',''),k.name,k.email,k.phone_norm,CASE WHEN e.guests>0 AND k.i%4=1 THEN 1 ELSE 0 END,
				CASE WHEN e.questions='[]' THEN '{}' ELSE jsonb_build_object('q1',(ARRAY['Living room','Bedroom','Living room','Kitchen','Garden'])[1+k.i%5],'q2',CASE WHEN k.i%5=0 THEN 'Which lamp fits over a long table?' ELSE '' END) END,$5,CASE WHEN k.i%7=3 THEN 'person' ELSE 'page' END,
				CASE WHEN $5::text='unpaid' THEN now()+interval '20 hours' END,least(now()-interval '1 hour',e.starts_at-interval '3 hours')-make_interval(hours=>((k.i*37)%($6::int*24))::int)
			FROM (SELECT *,row_number() OVER (ORDER BY id) AS i FROM contacts WHERE company_id=$1 AND email<>'' AND phone_norm<>'') k,mkt_events e WHERE e.id=$2 AND k.i>$3::int AND k.i<=$3::int+$4::int`, co, event, first, n, state, days)
	}
	opening := add("Opening of the showroom in Johar Town", "Coffee, music and 15% off for everybody who comes on the first day.", "place", "closed", -23, 16, 20, 0, 3, 0)
	people(opening, 0, 46, "coming", 14)
	planned := add("Online: a small living room that feels big", "Forty minutes with our designer, then your questions.", "online", "closed", -9, 18, 19, 0, 0, 0)
	people(planned, 30, 28, "coming", 8)
	today := add("Coffee and advice", "Come by with a plan or photos of your room. Our people help you to choose.", "place", "open", 0, 9, 21, 40, 2, 0)
	people(today, 12, 19, "coming", 6)
	light := add("Workshop: light at home", "Two hours about warm light, reading light and light for guests.\n\nBring a plan of your room if you have one. There is tea and cake, and everybody takes a small lamp home.", "place", "open", 6, 16, 18, 24, 1, 0,
		surveyItem{"q1", "choice", "Which room is it about?", true, []string{"Living room", "Bedroom", "Kitchen", "Garden"}, ""}, surveyItem{"q2", "text", "What would you like to know?", false, nil, ""})
	people(light, 3, 13, "coming", 9)
	dinner := add("An evening with the designer", "Dinner for a small group, and a first look at the spring collection.", "place", "open", 11, 19, 22, 12, 0, 2500)
	people(dinner, 20, 11, "coming", 10)
	people(dinner, 31, 1, "unpaid", 1)
	people(dinner, 32, 4, "waiting", 2)
	online := add("Online: how to look after wood", "What oil does, what wax does, and what you should never do.", "online", "open", 15, 18, 19, 0, 0, 0)
	people(online, 40, 9, "coming", 5)
	add("Spring market", "Local makers in our yard.", "place", "draft", 48, 11, 18, 0, 5, 0)
	run("UPDATE mkt_events SET listed=false WHERE id=$1", planned)
	run("UPDATE mkt_event_people p SET came_at=e.starts_at+make_interval(mins=>(p.id%50)::int),told='{1440,60}' FROM mkt_events e WHERE e.id=p.event_id AND e.company_id=$1 AND (e.ends_at<now() AND p.id%10<7 OR e.id=$2 AND p.id%3=0)", co, today)
	run("UPDATE mkt_event_people p SET came_at=least(came_at,now()-make_interval(mins=>(p.id%40)::int)) WHERE event_id=$1 AND came_at IS NOT NULL", today)
	run("UPDATE mkt_event_people p SET after_at=e.ends_at FROM mkt_events e WHERE e.id=p.event_id AND e.company_id=$1 AND e.ends_at<now() AND p.came_at IS NULL", co)
	run("UPDATE mkt_event_people SET state='cancelled',why='Cancelled by the guest',cancelled_at=created_at+interval '20 hours' WHERE company_id=$1 AND came_at IS NULL AND state='coming' AND id%13=0 AND event_id<>$2", co, dinner)
	run(`WITH p AS (UPDATE mkt_event_people SET paid=2500 WHERE event_id=$2 AND state='coming' RETURNING *)
		INSERT INTO payments(company_id,code,contact_id,about,name,phone,email,amount,currency,status,method_id,paid_by,paid_at,created_at,event_person_id) SELECT $1,replace(gen_random_uuid()::text,'-',''),p.contact_id,'An evening with the designer',p.name,p.phone,p.email,2500,'PKR','paid',(SELECT min(method_id) FROM payments WHERE company_id=$1 AND status='paid'),'',p.created_at+interval '6 minutes',p.created_at,p.id FROM p`, co, dinner)
	run("INSERT INTO mkt_event_setup(company_id,title,intro) VALUES($1,'Events at Northwind Living','Workshops, evenings and online talks about living well.')", co)
	run(`INSERT INTO mkt_parts(company_id,plan_id,kind,ref) SELECT $1,id,'event',$2::bigint::text FROM mkt_plans WHERE company_id=$1 AND name='Showroom weekend' ON CONFLICT DO NOTHING`, co, today)
	return
}
