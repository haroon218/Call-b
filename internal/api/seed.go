package api

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/haroon218/call-b/internal/config"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/provision"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// Seed makes a demo company for development. All people and numbers in it are invented.
//
//go:embed seed_demo.sql
var demoSQL string

func Seed(ctx context.Context, cfg *config.Config, d *db.DB, box *secure.Box, password string) error {
	var done bool
	if err := d.Sys.QueryRow(ctx, "SELECT exists(SELECT 1 FROM companies WHERE slug='northwind')").Scan(&done); err != nil || done {
		return err
	}
	if err := CreateSuper(ctx, d, "Platform Admin", "super@switchyard.test", password); err != nil {
		return err
	}
	if _, err := d.Sys.Exec(ctx, "INSERT INTO plans(name,price_month,max_users,max_channels,modules) VALUES('Starter',49,5,5,'{crm,calls,telephony,reports}'),('Social and messages',99,15,5,'{crm,meta,webchat,ai}'),('Growth',199,25,30,'{crm,calls,telephony,flows,dialer,reports}'),('Everything',499,100,100,$1)", AllModules()); err != nil {
		return err
	}
	var plan int64
	d.Sys.QueryRow(ctx, "SELECT id FROM plans WHERE name='Everything'").Scan(&plan)
	co, _, err := CreateCompany(ctx, d, NewCompany{Name: "Northwind Living", Slug: "northwind", Timezone: "Asia/Karachi", CountryCode: "92", PlanID: &plan, AdminName: "Sana Malik", AdminEmail: "admin@northwind.test", AdminPassword: password})
	if err != nil {
		return err
	}
	if _, err = d.Sys.Exec(ctx, `UPDATE companies SET settings=settings||'{"currency":"PKR"}' WHERE id=$1`, co); err != nil {
		return err
	}
	if _, _, err = CreateCompany(ctx, d, NewCompany{Name: "Bluebird Travel", Slug: "bluebird", Timezone: "Asia/Dubai", CountryCode: "971", AdminName: "Omar Aziz", AdminEmail: "admin@bluebird.test", AdminPassword: password, Modules: []string{"crm", "calls", "telephony", "reports"}, TrialDays: 14}); err != nil {
		return err
	}
	if err = seedPlatform(ctx, d, co); err != nil {
		return err
	}

	hash := secure.HashPassword(password)
	var exts, trunks, desks []int64
	err = d.Tenant(ctx, co, func(tx pgx.Tx) error {
		var ferr error
		ins := func(sql string, a ...any) (id int64) {
			if ferr == nil {
				if ferr = tx.QueryRow(ctx, sql+" RETURNING id", a...).Scan(&id); ferr != nil {
					ferr = fmt.Errorf("%w: %s", ferr, sql)
				}
			}
			return
		}
		run := func(sql string, a ...any) {
			if ferr == nil {
				if _, ferr = tx.Exec(ctx, sql, a...); ferr != nil {
					ferr = fmt.Errorf("%w: %s", ferr, sql)
				}
			}
		}
		js := func(v any) []byte { b, _ := json.Marshal(v); return b }
		one := func(sql string, a ...any) (id int64) {
			if ferr == nil {
				ferr = tx.QueryRow(ctx, sql, a...).Scan(&id)
			}
			return
		}
		sup, agt := one("SELECT id FROM roles WHERE name='Supervisor'"), one("SELECT id FROM roles WHERE name='Agent'")
		people := []struct {
			Name, Mail string
			Role       int64
		}{{"Bilal Ahmed", "bilal", sup}, {"Ayesha Khan", "ayesha", agt}, {"Hamza Tariq", "hamza", agt}, {"Zara Hussain", "zara", agt}, {"Usman Raza", "usman", agt}, {"Mariam Shah", "mariam", agt}}
		users := []int64{}
		for i, p := range people {
			u := ins("INSERT INTO users(company_id,role_id,name,email,password_hash,skills) VALUES($1,$2,$3,$4,$5,$6)", co, p.Role, p.Name, p.Mail+"@northwind.test", hash, js(M{"sales": 1 + i%5, "urdu": 5}))
			users = append(users, u)
			exts = append(exts, ins("INSERT INTO extensions(company_id,user_id,number,name) VALUES($1,$2,$3,$4)", co, u, fmt.Sprint(101+i), p.Name))
		}
		adm := one("SELECT id FROM users WHERE email='admin@northwind.test'")
		exts = append(exts, ins("INSERT INTO extensions(company_id,user_id,number,name) VALUES($1,$2,'100','Sana Malik')", co, adm))
		trunk := ins("INSERT INTO trunks(company_id,name,host,port,mode,match_ips,caller_id,max_channels) VALUES($1,'Test carrier','127.0.0.2',5080,'ip','127.0.0.2','922135550100',30)", co)
		trunks = append(trunks, trunk)
		run("INSERT INTO outbound_routes(company_id,name,trunk_id) VALUES($1,'All calls',$2)", co, trunk)
		sales := ins("INSERT INTO queues(company_id,name,number,strategy,wrapup_seconds,callback_enabled,script) VALUES($1,'Sales','600','longest_idle',15,true,$2)", co, "Hello {{name}}, thank you for calling Northwind Living. How can I help you today?\n\n• Ask which room they are furnishing\n• Offer the free fabric samples\n• Agree a delivery day before you end the call")
		support := ins("INSERT INTO queues(company_id,name,number,strategy,wrapup_seconds) VALUES($1,'Support','601','round_robin',20)", co)
		conf := ins("INSERT INTO queues(company_id,name,number,strategy,wrapup_seconds) VALUES($1,'Order desk','602','ring_all',10)", co)
		for i, u := range users {
			run("INSERT INTO queue_members(company_id,queue_id,user_id,level) VALUES($1,$2,$3,1)", co, []int64{sales, support}[i%2], u)
			run("INSERT INTO queue_members(company_id,queue_id,user_id,level) VALUES($1,$2,$3,2)", co, conf, u)
		}
		wk := M{}
		for _, day := range []string{"1", "2", "3", "4", "5", "6"} {
			wk[day] = [][]string{{"09:00", "21:00"}}
		}
		sch := ins("INSERT INTO schedules(company_id,name,timezone,weekly,holidays) VALUES($1,'Shop hours','Asia/Karachi',$2,$3)", co, js(wk), js([]string{"03-23 # Pakistan Day", "08-14 # Independence Day", "12-25 10:00-16:00 # Quaid-e-Azam Day", "12-31 09:00-17:00 # Stock count"}))
		run("UPDATE schedules SET code='10' WHERE id=$1", sch)
		keys := ins("INSERT INTO phone_keysets(company_id,name,keys) VALUES($1,'Sales team',$2)", co, js([]phoneKey{{"person", "101", ""}, {"person", "102", ""}, {"person", "103", ""}, {"person", "104", ""}, {"park", "701", ""}, {"park", "702", ""}, {"queue", "600", ""}, {"hours", "10", ""}, {"page", "20", ""}, {"voicemail", "", ""}}))
		phone := func(name, mac, brand, model string, shared bool, ext, set any) {
			desks = append(desks, ins("INSERT INTO desk_phones(company_id,name,mac,brand,model,shared,extension_id,keyset_id,secret_enc) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)", co, name, mac, brand, model, shared, ext, set, box.Seal(secure.Token(18))))
		}
		phone("Front desk", "805ec0a11001", "yealink", "T54W", false, exts[0], keys)
		phone("Sales table 1", "c074ada11002", "grandstream", "GRP2615", true, nil, keys)
		phone("Sales table 2", "0c383ea11003", "fanvil", "X6U", true, nil, keys)
		phone("Warehouse", "000413a11004", "snom", "D735", false, nil, nil)
		ins("INSERT INTO page_groups(company_id,name,number,extensions,phones) VALUES($1,'Shop floor','20',$2,$3)", co, exts[:6], desks)
		say := func(t string) M { return M{"text": t, "lang": "en"} }
		n := func(id, typ, name string, x, y int, data any) M {
			return M{"id": id, "type": typ, "name": name, "x": x, "y": y, "data": data}
		}
		e := func(f, p, t string) M { return M{"from": f, "port": p, "to": t} }
		menu := say("Welcome to Northwind Living. For sales press 1. For support press 2. To leave a message press 3.")
		menu["options"], menu["tries"], menu["timeout"] = []M{{"key": "1", "label": "Sales"}, {"key": "2", "label": "Support"}, {"key": "3", "label": "Message"}}, 3, 6
		graph := M{"nodes": []M{
			n("start", "start", "", 60, 246, M{}), n("hours", "hours", "Open now?", 676, 233, M{"schedule_id": sch}), n("menu", "menu", "Main menu", 984, 137, menu),
			n("vip", "condition", "Is a customer?", 1292, 137, M{"var": "stage", "op": "eq", "value": "customer"}), n("who", "contact", "Look up caller", 368, 233, M{"create": true}),
			n("salesq", "queue", "Sales, first in line", 1600, 124, M{"queue_id": sales, "priority": 10}), n("salesn", "queue", "Sales", 1600, 317, M{"queue_id": sales}),
			n("supq", "queue", "Support", 1292, 305, M{"queue_id": support}), n("vm", "voicemail", "Take a message", 1908, 246, M{"extension_id": exts[0], "text": "Please leave a message after the tone.", "lang": "en"}),
			n("closed", "say", "We are closed", 984, 355, say("Our shop is closed right now. Please leave a message and we will call you back.")),
		}, "edges": []M{e("start", "next", "who"), e("who", "known", "hours"), e("who", "new", "hours"), e("hours", "open", "menu"), e("hours", "closed", "closed"), e("menu", "key:1", "vip"), e("menu", "key:2", "supq"), e("menu", "key:3", "vm"), e("menu", "none", "salesn"), e("salesq", "timeout", "vm"), e("salesn", "timeout", "vm"), e("supq", "timeout", "vm"),
			e("vip", "yes", "salesq"), e("vip", "no", "salesn"), e("closed", "next", "vm")}}
		main := ins("INSERT INTO flows(company_id,name,description,draft,published,version,published_at) VALUES($1,'Main line','Greets callers, checks the hours and sends them to the right team',$2,$2,1,now())", co, js(graph))
		run("INSERT INTO flow_versions(company_id,flow_id,version,graph,user_id) VALUES($1,$2,1,$3,$4)", co, main, js(graph), adm)
		poll := say("Hello from Northwind Living. Our winter sale starts tomorrow. Press 1 to talk to our team. Press 2 to stop these calls.")
		poll["options"], poll["tries"], poll["timeout"] = []M{{"key": "1", "label": "Talk"}, {"key": "2", "label": "Stop"}}, 1, 6
		bg := M{"nodes": []M{n("start", "start", "", 60, 246, M{}), n("m", "menu", "Offer", 368, 221, poll), n("q", "queue", "Sales", 676, 149, M{"queue_id": sales}), n("t", "tag", "No more calls", 676, 342, M{"tag": "no-promo"}), n("h", "hangup", "", 984, 258, M{})}, "edges": []M{e("start", "next", "m"), e("m", "key:1", "q"), e("m", "key:2", "t"), e("t", "next", "h"), e("m", "none", "h")}}
		bflow := ins("INSERT INTO flows(company_id,name,description,draft,published,version,published_at) VALUES($1,'Sale announcement','Played by the winter broadcast campaign',$2,$2,1,now())", co, js(bg))
		run("INSERT INTO numbers(company_id,trunk_id,number,label,dest_type,dest_id) VALUES($1,$2,'922135550100','Main line','flow',$3),($1,$2,'922135550101','Sales direct','queue',$4),($1,$2,'922135550102','Bilal','extension',$5)", co, trunk, main, sales, exts[0])

		first := []string{"Ali", "Fatima", "Hassan", "Noor", "Imran", "Hina", "Kamran", "Sadia", "Tariq", "Rabia", "Faisal", "Amna", "Danish", "Iqra", "Saad", "Maha"}
		last := []string{"Qureshi", "Butt", "Siddiqui", "Farooq", "Mirza", "Sheikh", "Akhtar", "Baig"}
		cities := []string{"Karachi", "Lahore", "Islamabad", "Faisalabad", "Multan"}
		rnd := rand.New(rand.NewPCG(7, 9))
		cs := []int64{}
		names := []string{}
		for i := range 64 {
			nm := first[rnd.IntN(len(first))] + " " + last[rnd.IntN(len(last))]
			ph := fmt.Sprintf("92300555%04d", 1000+i)
			tags := []string{}
			if i%4 == 0 {
				tags = append(tags, "vip")
			}
			if i%3 == 0 {
				tags = append(tags, "winter-sale")
			}
			names = append(names, nm)
			cs = append(cs, ins("INSERT INTO contacts(company_id,name,phone,phone_norm,email,organization,city,status,source,owner_id,tags,score,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,now()-make_interval(hours=>$13))", co, nm, "+"+ph, ph, fmt.Sprintf("customer%d@example.com", i+1), []string{"", "", "Studio Eleven", "Crescent Builders"}[i%4], cities[i%5],
				[]string{"new", "contacted", "qualified", "customer", "lost"}[rnd.IntN(5)], []string{"call", "order", "whatsapp", "leadads", "import"}[i%5], users[i%len(users)], tags, rnd.IntN(90)/70*10, i*7))
		}
		run("UPDATE stages SET stuck_days=CASE name WHEN 'New' THEN 5 WHEN 'Contacted' THEN 10 ELSE 14 END WHERE company_id=$1 AND kind='open'", co)
		run("UPDATE organizations SET industry='Interior design',size='11-50',website='https://studio-eleven.example',phone='+922135550700',owner_id=$2 WHERE company_id=$1 AND name='Studio Eleven'", co, users[0])
		run("UPDATE organizations SET industry='Construction',size='51-200',website='https://crescent-builders.example',phone='+922135550800',owner_id=$2,tags='{key account}' WHERE company_id=$1 AND name='Crescent Builders'", co, users[1])
		run(`INSERT INTO custom_fields(company_id,entity,key,name,kind,options,in_list,help,position) VALUES ($1,'contacts','home_size','Home size (m²)','number','{}',true,'Ask before you offer a full room.',0),($1,'contacts','rooms','Rooms they furnish','choices','{Living room,Bedroom,Kitchen,Office}',false,'',1),
			($1,'deals','delivery_by','Wants delivery by','date','{}',true,'',0),($1,'deals','needs_fitting','Needs fitting','yes_no','{}',false,'',1),($1,'organizations','tax_number','Tax number','text','{}',false,'',0)`, co)
		run("UPDATE contacts SET custom=jsonb_build_object('home_size',60+(id%9)*20) WHERE company_id=$1 AND id%3=0", co)
		trade := ins("INSERT INTO pipelines(company_id,name,position) VALUES($1,'Trade customers',1)", co)
		run("INSERT INTO stages(company_id,pipeline_id,name,position,kind,color,chance,stuck_days) VALUES ($1,$2,'First meeting',0,'open','#7b8fb8',20,7),($1,$2,'Samples sent',1,'open','#4d7ee0',45,14),($1,$2,'Contract',2,'open','#8b6bd6',80,10),($1,$2,'Won',3,'won','#1d4ed8',100,0),($1,$2,'Lost',4,'lost','#94a3b8',0,0)", co, trade)
		stage := []int64{}
		for _, sn := range []string{"New", "Contacted", "Proposal", "Won", "Lost"} {
			stage = append(stage, one("SELECT id FROM stages WHERE name=$1 AND pipeline_id<>$2", sn, trade))
		}
		what := []string{"Living room set", "Office chairs", "Kitchen fit-out", "Curtains and blinds", "Bedroom furniture", "Café tables", "Show flat furniture"}
		for i := range 26 {
			st := []int{0, 0, 1, 1, 2, 2, 3, 3, 4}[rnd.IntN(9)]
			run("INSERT INTO deals(company_id,title,contact_id,stage_id,amount,currency,owner_id,expected_close,position,closed_at,created_at) VALUES($1,$2,$3,$4,$5,'PKR',$6,current_date+$7::int,$8,CASE WHEN $9 THEN now()-make_interval(days=>$10) END,now()-interval '20 days')", co, what[i%len(what)]+", "+names[i], cs[i], stage[st], 15000+rnd.IntN(60)*5000, users[i%len(users)], 3+rnd.IntN(60), i, st > 2, rnd.IntN(14))
		}
		for i := range 6 {
			run("INSERT INTO deals(company_id,title,contact_id,stage_id,amount,currency,owner_id,expected_close,position,created_at) SELECT $1,$2,$3,id,$4,'PKR',$5,current_date+$6::int,$7,now()-interval '12 days' FROM stages WHERE pipeline_id=$8 AND kind='open' ORDER BY position OFFSET $9 LIMIT 1", co, []string{"Fit out for 12 flats", "Yearly fabric supply", "Hotel lobby"}[i%3], cs[2+i*4], 400000+i*150000, users[i%len(users)], 10+i*6, i, trade, i%3)
		}
		run("UPDATE deals SET stage_since=now()-make_interval(days=>(id%20)::int) WHERE company_id=$1", co)
		run("UPDATE deals d SET lost_reason_id=(SELECT id FROM lost_reasons r WHERE r.company_id=$1 ORDER BY (r.id+d.id)%5 LIMIT 1) FROM stages g WHERE g.id=d.stage_id AND g.kind='lost' AND d.company_id=$1", co)
		for i := range 9 {
			run("INSERT INTO tasks(company_id,title,kind,due_at,contact_id,assignee_id) VALUES($1,$2,$3,now()+make_interval(hours=>$4),$5,$6)", co, []string{"Send fabric samples", "Call about delivery day", "Confirm measurements"}[i%3], []string{"todo", "call", "meeting"}[i%3], i*5-6, cs[i], users[i%len(users)])
		}
		seedTickets(run, ins, co, adm, sch, users, cs, names)
		for i, p := range []struct {
			N     string
			Price int
		}{{"Oslo sofa, three seats", 145000}, {"Oak dining table", 98000}, {"Linen curtains, pair", 12500}, {"Task chair", 32000}} {
			run("INSERT INTO products(company_id,name,sku,price,currency) VALUES($1,$2,$3,$4,'PKR')", co, p.N, fmt.Sprintf("NW-%03d", i+1), p.Price)
		}
		run("INSERT INTO targets(company_id,name,metric,period,goal) VALUES($1,'Team sales','won_amount','month',2000000),($1,'Team calls','calls','day',120)", co)
		run("INSERT INTO qa_forms(company_id,name,criteria) VALUES($1,'Sales call',$2)", co, js([]M{{"label": "Greeted the customer by name", "max": 10}, {"label": "Asked what they need", "max": 30}, {"label": "Offered a next step", "max": 30}, {"label": "Friendly and clear", "max": 30}}))

		run("INSERT INTO lead_rules(company_id,name,sources,people,minutes,schedule_id,position) VALUES($1,'Leads from ads and the website','{leadads,api}',$2,30,$3,0)", co, js([]M{{"user_id": users[1], "weight": 2}, {"user_id": users[2], "weight": 1}}), sch)
		run(`INSERT INTO lead_log(company_id,contact_id,rule_id,user_id,why,at,due_at,touched_at,late_at) SELECT k.company_id,k.id,(SELECT min(id) FROM lead_rules WHERE company_id=$1),k.owner_id,'rule',k.created_at,k.created_at+interval '30 minutes',CASE WHEN k.id%9<>0 THEN k.created_at+make_interval(mins=>((k.id*7919)%97)::int) END,CASE WHEN k.id%9=0 OR (k.id*7919)%97>30 THEN k.created_at+interval '30 minutes' END FROM contacts k WHERE k.company_id=$1 AND k.source='leadads' AND k.owner_id IS NOT NULL AND k.created_at<now()-interval '1 hour'`, co)
		run(`INSERT INTO email_texts(company_id,name,subject,body) VALUES($1,'After the first call','Our talk today',E'Hello {{first_name}},\n\nthank you for your time. As promised, here are the next steps:\n\n1. We measure the room.\n2. You get an offer within two days.\n\nWrite to me at any time.'),($1,'Offer reminder','Your offer from {{company}}',E'Hello {{first_name}},\n\nhave you had time to look at our offer? I am happy to answer your questions.')`, co)
		page := ins("INSERT INTO booking_pages(company_id,name,code,intro,people,minutes,step,after_min,schedule_id,place,questions,tag) VALUES($1,'Advice by phone','northwind-advice',$2,$3,30,30,15,$4,'phone',$5,'booked')", co, "Tell us about your room. We help you to find the right furniture.", users[1:4], sch, js([]M{{"name": "Which room is it about?", "need": true}, {"name": "What is your budget?", "need": false}}))
		for i := range 11 {
			run("INSERT INTO meetings(company_id,title,kind,starts_at,ends_at,user_id,contact_id,page_id,status,guest,place) SELECT $1,$2||', '||k.name,$3,t.at,t.at+make_interval(mins=>$4),$5,k.id,$6,CASE WHEN t.at>now() THEN 'planned' WHEN $7::int%4=1 THEN 'missed' ELSE 'held' END,jsonb_build_object('name',k.name,'email',k.email,'phone',k.phone_norm),$8 FROM contacts k,(SELECT (date_trunc('day',now() AT TIME ZONE 'Asia/Karachi')+make_interval(days=>$9,hours=>$10)) AT TIME ZONE 'Asia/Karachi' AS at) t WHERE k.id=$11",
				co, []string{"Advice by phone", "Showroom visit", "Measure the flat"}[i%3], []string{"phone", "visit", "visit"}[i%3], []int{30, 60, 90}[i%3], users[1+i%3], map[bool]any{true: page, false: nil}[i%3 == 0], i, []string{"", "Showroom, Gulberg III", "At the customer"}[i%3], i-4, 10+i%6, cs[i])
		}

		// Three weeks of calls, busier on weekdays and in the late morning.
		var disps []int64
		rows, err := tx.Query(ctx, "SELECT id FROM dispositions ORDER BY position")
		if err != nil {
			return err
		}
		disps, _ = pgx.CollectRows(rows, pgx.RowTo[int64])
		loc, _ := time.LoadLocation("Asia/Karachi")
		now := time.Now().In(loc)
		for day := 21; day >= 0; day-- {
			d0 := time.Date(now.Year(), now.Month(), now.Day(), 9, 0, 0, 0, loc).AddDate(0, 0, -day)
			count := 34 + rnd.IntN(22)
			if d0.Weekday() == time.Sunday {
				count = 8
			}
			for range count {
				at := d0.Add(time.Duration((rnd.Float64()+rnd.Float64())/2*11.5*3600) * time.Second)
				if at.After(now.Add(-time.Hour)) {
					continue
				}
				k := rnd.IntN(len(cs))
				u := users[1+rnd.IntN(len(users)-1)]
				q := []int64{sales, sales, support}[rnd.IntN(3)]
				ph := fmt.Sprintf("92300555%04d", 1000+k)
				wait, talk := rnd.IntN(38), 40+rnd.IntN(420)
				if rnd.IntN(100) < 62 {
					if rnd.IntN(100) < 11 {
						run("INSERT INTO calls(company_id,direction,source,from_number,to_number,status,result,queue_id,contact_id,started_at,answered_at,queued_at,ended_at,wait_seconds,hangup_by) VALUES($1,'inbound','trunk',$2,'922135550100','ended','abandoned',$3,$4,$5::timestamptz,$5,$5,$5::timestamptz+make_interval(secs=>$6),$6::int,'customer')", co, ph, q, cs[k], at, wait+20)
						continue
					}
					run("INSERT INTO calls(company_id,direction,source,from_number,to_number,status,result,queue_id,agent_id,contact_id,started_at,answered_at,queued_at,connected_at,ended_at,wait_seconds,talk_seconds,hangup_by,disposition_id) VALUES($1,'inbound','trunk',$2,'922135550100','ended','answered',$3,$4,$5,$6::timestamptz,$6,$6,$6::timestamptz+make_interval(secs=>$7),$6::timestamptz+make_interval(secs=>$7+$8),$7::int,$8::int,'customer',$9)", co, ph, q, u, cs[k], at, wait, talk, disps[rnd.IntN(4)])
				} else if rnd.IntN(100) < 30 {
					run("INSERT INTO calls(company_id,direction,source,from_number,to_number,status,result,agent_id,contact_id,started_at,ended_at,hangup_by) VALUES($1,'outbound','manual','101',$2,'ended','no_answer',$3,$4,$5::timestamptz,$5::timestamptz+interval '30 seconds','system')", co, ph, u, cs[k], at)
				} else {
					run("INSERT INTO calls(company_id,direction,source,from_number,to_number,status,result,agent_id,contact_id,started_at,answered_at,connected_at,ended_at,talk_seconds,hangup_by,disposition_id) VALUES($1,'outbound','manual','101',$2,'ended','answered',$3,$4,$5::timestamptz,$5::timestamptz+interval '9 seconds',$5::timestamptz+interval '9 seconds',$5::timestamptz+make_interval(secs=>9+$6),$6::int,'agent',$7)", co, ph, u, cs[k], at, talk, disps[rnd.IntN(4)])
				}
			}
			for _, u := range users {
				run("INSERT INTO agent_state_log(company_id,user_id,state,started_at,ended_at) SELECT $1,$2,s,$3::timestamptz+a,$3::timestamptz+b FROM (VALUES('available',interval '0',interval '3 hours'),('on_call',interval '3 hours',interval '4 hours 40 minutes'),('break',interval '4 hours 40 minutes',interval '5 hours 20 minutes'),('available',interval '5 hours 20 minutes',interval '8 hours')) v(s,a,b) WHERE $3::timestamptz+b<now()", co, u, d0)
			}
		}
		camp := ins("INSERT INTO campaigns(company_id,name,mode,queue_id,dial_ratio,max_channels,timezone,window_start,window_end,days,script,caller_id) VALUES($1,'Winter sale follow-up','progressive',$2,1.5,10,'Asia/Karachi','00:00','23:59','{1,2,3,4,5,6,7}','Hello {{name}}, this is Northwind Living. You asked about our winter sale…','922135550101')", co, sales)
		prev := ins("INSERT INTO campaigns(company_id,name,mode,queue_id,max_channels,timezone,window_start,window_end,days,script) VALUES($1,'Showroom invitations','preview',$2,5,'Asia/Karachi','00:00','23:59','{1,2,3,4,5,6,7}','Invite {{name}} to the new showroom.')", co, sales)
		run("INSERT INTO campaigns(company_id,name,mode,flow_id,max_channels,timezone) VALUES($1,'Sale announcement','broadcast',$2,10,'Asia/Karachi')", co, bflow)
		for i := range 30 {
			run("INSERT INTO campaign_contacts(company_id,campaign_id,contact_id,name,phone) VALUES($1,$2,$3,$4,$5)", co, []int64{camp, prev}[i%2], cs[i], names[i], fmt.Sprintf("92300555%04d", 1000+i))
		}
		seedDial(run, ins, co, sales, users)
		run("UPDATE robocall_templates SET is_default=false WHERE company_id=$1", co)
		script := ins("INSERT INTO robocall_templates(company_id,name,lang,greeting,keys,queue_id,is_default,window_start,window_end,retry_minutes) VALUES($1,'Cash on delivery','en',$2,$3,$4,true,'00:00','23:59',1)", co, "Hello {{customer_name}}. This is {{store}}. You ordered {{items}} for {{amount}} {{currency}}. Press 1 to confirm your order. Press 2 to cancel it. Press 3 to talk to our team. Press 9 to hear this again.",
			js([]M{{"key": "1", "action": "confirm"}, {"key": "2", "action": "cancel"}, {"key": "3", "action": "agent"}, {"key": "9", "action": "repeat"}}), conf)
		secret := box.Seal("demo-shop-secret-for-development")
		store := ins("INSERT INTO stores(company_id,platform,name,base_url,template_id,webhook_secret_enc) VALUES($1,'shopify','Northwind Online','https://northwind.example.com',$2,$3)", co, script, secret)
		for i := range 42 {
			st := []string{"confirmed", "confirmed", "confirmed", "confirmed", "cancelled", "no_answer", "agent"}[rnd.IntN(7)]
			run("INSERT INTO orders(company_id,store_id,external_id,number,customer_name,phone,amount,currency,items,status,attempts,contact_id,decided_at,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,'PKR',$8,$9,1,$10,CASE WHEN $9 IN ('confirmed','cancelled') THEN now()-make_interval(hours=>$11) END,now()-make_interval(hours=>$11))", co, store, fmt.Sprint(880000+i), fmt.Sprint(1001+i), names[i], fmt.Sprintf("92300555%04d", 1000+i), 2500+rnd.IntN(40)*500, js([]M{{"name": what[i%len(what)], "qty": 1 + i%3}}), st, cs[i], i*9+2)
		}
		seedOrders(run, ins, co, store)
		seedOutreach(run, ins, co, sales, users[0], box.Seal("Authorization: Bearer sms-key"), cfg.AllowPrivateHTTP)
		if cfg.AllowPrivateHTTP { // the development stack has a stand-in for Meta, so the inbox can be tried
			tok, sec := box.Seal("dev-token"), box.Seal("dev-app-secret")
			wa := ins("INSERT INTO meta_accounts(company_id,channel,name,external_id,waba_id,token_enc,app_secret_enc) VALUES($1,'whatsapp','Northwind WhatsApp','1000001','2000001',$2,$3)", co, tok, sec)
			run("INSERT INTO meta_accounts(company_id,channel,name,external_id,token_enc,app_secret_enc,lead_campaign_id) VALUES($1,'facebook','Northwind page','3000001',$2,$3,$4),($1,'instagram','northwind.living','4000001',$2,$3,NULL),($1,'ads','Northwind ads','5000001',$2,$3,NULL)", co, tok, sec, camp)
			run("INSERT INTO wa_templates(company_id,account_id,external_id,name,language,category,body,buttons,examples,status) VALUES($1,$2,'7000001','order_confirm','en_US','UTILITY','Hello {{1}}, please confirm your order {{2}} for {{3}}.',$3,'{Ali,1042,PKR 4500}','APPROVED')", co, wa, js([]M{{"type": "QUICK_REPLY", "text": "Confirm"}, {"type": "QUICK_REPLY", "text": "Cancel"}}))
			run("INSERT INTO wa_templates(company_id,account_id,name,language,category,body,footer,examples) VALUES($1,$2,'winter_sale','en_US','MARKETING','Hi {{1}}, our winter sale starts tomorrow. Reply YES for early access.','Northwind Living','{Ali}')", co, wa)
			if ferr == nil {
				if err := seedChats(ctx, tx, co, wa, users[1:], cs, names, ins, run); err != nil {
					return err
				}
				if ferr == nil {
					seedMails(run, ins, co, users[0])
				}
			}
		}
		return ferr
	})
	if err != nil {
		return err
	}
	// Usage is written by the system, a company cannot change it.
	if _, err = d.Sys.Exec(ctx, "INSERT INTO ai_runs(company_id,purpose,agent_id,conversation_id,outcome,tools,ms,at,model,input,output,cost) SELECT m.company_id,'answer',v.ai_agent_id,v.id,CASE WHEN m.body LIKE 'I am passing%' THEN 'handed' ELSE 'answered' END,'{search_knowledge}',1400+(m.id*37)%2600,m.created_at,'demo',2400,90,0.0031 FROM messages m JOIN conversations v ON v.id=m.conversation_id WHERE m.company_id=$1 AND m.ai", co); err != nil {
		return err
	}
	if err = seedPhoneAI(ctx, d, co); err != nil {
		return fmt.Errorf("demo AI calls: %w", err)
	}
	if err = seedPlan(ctx, d, co); err != nil {
		return err
	}
	if err = seedClock(ctx, d, co); err != nil {
		return err
	}
	if err = seedNetworks(ctx, d, co); err != nil {
		return err
	}
	if err = seedRewards(ctx, d, co); err != nil {
		return fmt.Errorf("demo rewards: %w", err)
	}
	if err = seedSurveys(ctx, d, co); err != nil {
		return fmt.Errorf("demo surveys: %w", err)
	}
	if err = seedPoints(ctx, d, co); err != nil {
		return fmt.Errorf("demo points: %w", err)
	}
	if err = seedPush(ctx, d, co, cfg.NetTestHost); err != nil {
		return err
	}
	if err = seedWebChat(ctx, d, co); err != nil {
		return err
	}
	if err = seedChatApps(ctx, box, d, co); err != nil {
		return err
	}
	if err = seedQuotes(ctx, d, co); err != nil {
		return err
	}
	if err = seedBills(ctx, d, co); err != nil {
		return fmt.Errorf("demo invoices: %w", err)
	}
	if err = seedPrices(ctx, d, co); err != nil {
		return fmt.Errorf("demo price lists: %w", err)
	}
	if err = seedPapers(ctx, cfg, d, co); err != nil {
		return fmt.Errorf("demo documents: %w", err)
	}
	if err = seedMailbox(ctx, d, co); err != nil {
		return err
	}
	if err = seedFax(ctx, cfg, d, co); err != nil {
		return err
	}
	if err = seedVideo(ctx, cfg, d, co); err != nil {
		return err
	}
	if err = seedTime(ctx, d, co); err != nil {
		return err
	}
	if err = seedTalk(ctx, d, co); err != nil {
		return fmt.Errorf("demo team chat: %w", err)
	}
	if err = seedMktPlans(ctx, d, co); err != nil {
		return fmt.Errorf("demo marketing plans: %w", err)
	}
	if err = seedEvents(ctx, d, co); err != nil {
		return err
	}
	if err = seedBlog(ctx, d, co); err != nil {
		return err
	}
	if err = seedSearch(ctx, d, co, cfg.PublicURL); err != nil {
		return err
	}
	if err = seedHelp(ctx, cfg, d, box, co); err != nil {
		return fmt.Errorf("demo help pages: %w", err)
	}
	if err = seedCallTexts(ctx, d, co); err != nil {
		return fmt.Errorf("demo calls in writing: %w", err)
	}
	if err = seedReturns(ctx, d, co); err != nil {
		return err
	}
	if err = seedCommission(ctx, d, co); err != nil {
		return fmt.Errorf("demo commissions: %w", err)
	}
	if err = seedWorkflows(ctx, d, co); err != nil {
		return fmt.Errorf("demo workflows: %w", err)
	}
	if err = seedReports(ctx, d, co); err != nil {
		return fmt.Errorf("demo reports: %w", err)
	}
	if err = seedPractice(ctx, d, co); err != nil {
		return fmt.Errorf("demo practice: %w", err)
	}
	if err = seedProjects(ctx, d, co); err != nil {
		return fmt.Errorf("demo projects: %w", err)
	}
	if err = seedVisits(ctx, d, co); err != nil {
		return fmt.Errorf("demo visits: %w", err)
	}
	if err = seedCallers(ctx, d, co); err != nil {
		return err
	}
	if err = seedJourneys(ctx, d, co); err != nil {
		return fmt.Errorf("demo journeys: %w", err)
	}
	if co == 1 { // the demo company of a fresh system
		if _, err = d.Sys.Exec(ctx, demoSQL); err != nil {
			return fmt.Errorf("demo billing: %w", err)
		}
		if _, err = d.Sys.Exec(ctx, "INSERT INTO users(company_id,client_id,name,email,password_hash) SELECT 1,id,'Sana from Zari','zari@northwind.test',$1 FROM clients WHERE company_id=1 AND name='Zari Boutique'", hash); err != nil {
			return err
		}
	}
	for _, x := range exts {
		if err = provision.Extension(ctx, d.Sys, box, x); err != nil {
			return err
		}
	}
	for _, x := range desks {
		if err = provision.Desk(ctx, d.Sys, box, x); err != nil {
			return err
		}
	}
	for _, t := range trunks {
		if err = provision.Trunk(ctx, d.Sys, box, t); err != nil {
			return err
		}
	}
	if co == 1 {
		if err = seedResellers(ctx, d, password); err != nil {
			return fmt.Errorf("demo resellers: %w", err)
		}
	}
	return nil
}
