package api

// seedTickets fills the support part of the demo company: teams, categories, answer times, rules and four weeks of tickets.
func seedTickets(run func(string, ...any), ins func(string, ...any) int64, co, admin, hours int64, users, contacts []int64, names []string) {
	fix := ins("INSERT INTO ticket_teams(company_id,name,people,lead_id,how) VALUES($1,'Repairs',$2,$3,'free')", co, []int64{users[1], users[2], users[4]}, users[0])
	bill := ins("INSERT INTO ticket_teams(company_id,name,people,lead_id,how) VALUES($1,'Orders and billing',$2,$3,'turns')", co, []int64{users[3], users[5]}, users[0])
	// Who works together: the lead of the whole team, sales and support below.
	all := ins("INSERT INTO teams(company_id,name,about,lead_id) VALUES($1,'Customer team','Everybody who talks to customers',$2)", co, users[0])
	ins("INSERT INTO teams(company_id,name,about,parent_id,lead_id,people) VALUES($1,'Sales','Shops, hotels and builders',$2,$3,$4)", co, all, users[2], []int64{users[2], users[4]})
	ins("INSERT INTO teams(company_id,name,about,parent_id,people) VALUES($1,'Support','Deliveries, repairs and complaints',$2,$3)", co, all, []int64{users[1], users[3], users[5]})
	kind := map[string]int64{}
	for i, k := range []struct {
		N, P string
		T    int64
	}{{"Damaged or broken", "high", fix}, {"Delivery", "", bill}, {"Invoice and payment", "", bill}, {"Assembly", "", fix}, {"Return", "", bill}} {
		kind[k.N] = ins("INSERT INTO ticket_kinds(company_id,name,position,team_id,priority) VALUES($1,$2,$3,$4,$5)", co, k.N, i, k.T, k.P)
	}
	steps := `[{"at":"before","minutes":30,"do":"tell_person"},{"at":"late","minutes":0,"do":"tell_lead"},{"at":"late","minutes":240,"do":"raise"}]`
	run(`INSERT INTO ticket_targets(company_id,name,position,schedule_id,conds,times,steps) VALUES
		($1,'VIP customers',0,$2,'[{"f":"contact_tags","o":"in","v":["vip"]}]','[{"priority":"urgent","first":0.5,"next":1,"solve":4},{"priority":"","first":1,"next":4,"solve":24}]',$3),
		($1,'Everybody',1,$2,'[]','[{"priority":"urgent","first":1,"next":2,"solve":8},{"priority":"high","first":2,"next":4,"solve":24},{"priority":"","first":6,"next":12,"solve":60}]',$3)`, co, hours, steps)
	run(`INSERT INTO ticket_rules(company_id,name,position,words,kind_id,tags) VALUES($1,'Something is broken',0,'{broken,damaged,scratch,stuck,"does not close"}',$2,'{}'),($1,'About money',1,'{invoice,refund,payment,tax}',$3,'{}'),($1,'Where is my order',2,'{delivery,"not arrived",courier}',$4,'{}')`,
		co, kind["Damaged or broken"], kind["Invoice and payment"], kind["Delivery"])
	box := ins("INSERT INTO ticket_boxes(company_id,name,address,how) VALUES($1,'Support','help@northwind.test','forward')", co)
	run("INSERT INTO ticket_setup(company_id,box_id,page,page_title,page_intro,page_phone) VALUES($1,$2,true,'How can we help?','Tell us what happened. We answer within one working day.',true) ON CONFLICT(company_id) DO UPDATE SET box_id=$2,page=true,page_title=excluded.page_title,page_intro=excluded.page_intro,page_phone=true", co, box)
	run("SELECT set_config('app.ticket_quiet','1',true)")
	list := []struct{ Subject, Text, Answer, Kind string }{
		{"Drawer does not close", "The left drawer of the sideboard is stuck since yesterday. It stops halfway.", "I am sorry to hear that. A colleague comes tomorrow between ten and twelve and brings a new rail.", "Damaged or broken"},
		{"Wrong colour delivered", "I ordered the sofa in sand, but it is dark grey. What can we do?", "That is our mistake. We exchange it for free. Does Thursday suit you?", "Return"},
		{"Invoice needs a tax number", "Please write our tax number 4210-77 on the invoice, otherwise we cannot book it.", "Done. The new invoice is attached to your order.", "Invoice and payment"},
		{"When does my table arrive?", "The delivery was planned for Monday and nobody came.", "The courier had a breakdown. The table comes tomorrow morning, the driver calls you one hour before.", "Delivery"},
		{"Two screws are missing", "The bag for the task chair has only four of the six screws.", "We sent the missing screws today by post.", "Assembly"},
		{"Scratch on the dining table", "There is a long scratch on the table top. I attach no photo yet, tell me if you need one.", "A photo would help us, please. Then we decide if we polish it or bring a new top.", "Damaged or broken"},
		{"Refund for the curtains", "I sent the curtains back two weeks ago. When do I get my money?", "The refund left our account today. It takes two or three days until you see it.", "Invoice and payment"},
	}
	for i := range 38 {
		x, c := list[i%len(list)], i%len(contacts)
		src, state, team := []string{"email", "email", "page", "call", "person", "ai"}[i%6], "resolved", bill
		if x.Kind == "Damaged or broken" || x.Kind == "Assembly" {
			team = fix
		}
		age := 27*24*60 - i*1020 // minutes
		if i >= 27 {
			age, state = (38-i)*(38-i)*21-12, []string{"open", "waiting", "open", "hold", "open"}[i%5]
			if i >= 34 {
				state = "open"
			}
		}
		var who any = []int64{users[1], users[2], users[4]}[i%3]
		if team == bill {
			who = []int64{users[3], users[5]}[i%2]
		}
		if i == 36 {
			who = nil
		}
		asks := src == "email" || src == "page" || src == "ai"
		t := ins(`INSERT INTO tickets(company_id,subject,body,priority,source,contact_id,assignee_id,team_id,kind_id,box_id,ready,created_at,status_at,clock_at,last_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,true,now()-make_interval(mins=>$11),now()-make_interval(mins=>$11),now()-make_interval(mins=>$11),now()-make_interval(mins=>$11))`,
			co, x.Subject, x.Text, []string{"normal", "normal", "high", "normal", "urgent", "low", "high"}[i%7], src, contacts[c], who, team, kind[x.Kind], map[bool]any{true: box, false: nil}[src == "email"], age)
		say := func(kind, via, text string, user any, name string, ago int) {
			run("INSERT INTO ticket_items(company_id,ticket_id,kind,via,user_id,who,body,at) VALUES($1,$2,$3,$4,$5,$6,$7,now()-make_interval(mins=>$8))", co, t, kind, via, user, name, text, ago)
		}
		if asks {
			say("in", map[string]string{"email": "email", "page": "page", "ai": ""}[src], x.Text, nil, names[c], age)
		}
		if state == "resolved" || i < 34 && i != 30 {
			wait := 8 + (i*37)%170 // how long the first answer took
			say("out", "email", x.Answer, who, "", age-wait)
			if i%4 == 0 {
				say("in", "email", "Thank you, that is fine for me.", nil, names[c], age-wait-9)
			}
			if i%5 == 1 {
				say("note", "", "The customer prefers a call in the evening.", users[0], "", age-wait-4)
			}
		}
		if state != "open" {
			run("UPDATE tickets SET status=$2 WHERE id=$1", t, state)
		}
		if state == "resolved" {
			done := age - 200 - (i*181)%2100
			var stars any
			if i%3 != 1 {
				stars = []int{5, 4, 5, 2, 5, 3}[i%6]
			}
			run(`UPDATE tickets SET resolved_at=now()-make_interval(mins=>$2),status_at=now()-make_interval(mins=>$2),last_at=now()-make_interval(mins=>$2),rating=$3::int,rated_at=CASE WHEN $3::int IS NOT NULL THEN now()-make_interval(mins=>$2-30) END,rating_text=coalesce(CASE $3::int WHEN 2 THEN 'It took too long until somebody answered.' WHEN 5 THEN CASE WHEN $4::int%2=0 THEN 'Very quick and friendly.' END END,''),
				target_id=(SELECT g.id FROM ticket_targets g WHERE g.company_id=$5 AND (g.conds='[]' OR EXISTS (SELECT 1 FROM contacts k WHERE k.id=contact_id AND 'vip'=ANY(k.tags))) ORDER BY g.position LIMIT 1),late=CASE WHEN $4::int%7=3 THEN '{first}'::text[] WHEN $4::int%9=5 THEN '{solve}' ELSE '{}' END WHERE id=$1`, t, max(done, 60), stars, i, co)
			run("UPDATE tickets SET dirty=false,look_at=NULL,told=jsonb_build_object('person',assignee_id,'solved:'||floor(extract(epoch FROM status_at))::bigint,true) WHERE id=$1", t)
		} else {
			run("UPDATE tickets SET told=jsonb_build_object('person',assignee_id) WHERE id=$1", t)
		}
	}
	run("SELECT set_config('app.ticket_quiet','',true)")
}
