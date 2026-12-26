package api

import (
	"encoding/json"
	"fmt"
)

// seedOutreach makes campaigns by email, SMS and robo call of the last weeks, reminders and a landing page.
func seedOutreach(run func(string, ...any), ins func(string, ...any) int64, co, queue, admin int64, key string, dev bool) {
	js := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	recipe := smsRecipe{URL: "https://sms.example.com/v1/messages", Body: `{"to":"{{to}}","from":"{{from}}","text":"{{text}}","hook":"{{hook_url}}"}`, ID: "data.id", HookID: "MessageSid", HookState: "MessageStatus", Delivered: []string{"delivered"}, Failed: []string{"failed", "undelivered"}, From: "From", Text: "Body"}
	if dev {
		recipe.URL = "http://127.0.0.1:9700/v1/messages"
	}
	run("INSERT INTO sms_services(company_id,name,sender,credentials_enc,recipe,main) VALUES($1,'City SMS','Northwind',$2,$3,true)", co, key, js(recipe))
	run(`INSERT INTO topics(company_id,name,about,chosen_only,position) VALUES($1,'Offers','Prices and new furniture, twice a month',false,1),($1,'Ideas for your home','One letter each month',false,2),($1,'Workshops','Evenings in our showroom',true,3)`, co)
	run(`INSERT INTO consent_rules(company_id,footer) VALUES($1,'Northwind Living, Plot 9, Shahrah-e-Faisal, Karachi') ON CONFLICT DO NOTHING`, co)
	yes := func(k, act, label, say string) M { return M{"key": k, "action": act, "label": label, "say": say} }
	camp := func(name, channel, status string, days int, content M) int64 {
		return ins("INSERT INTO outreach(company_id,name,channel,status,everyone,content,send_at,started_at,finished_at,created_by) VALUES($1,$2,$3,$4,true,$5,CASE WHEN $4<>'draft' THEN now()-make_interval(days=>$6) END,CASE WHEN $4<>'draft' THEN now()-make_interval(days=>$6) END,CASE WHEN $4='finished' THEN now()-make_interval(days=>$6)+interval '3 hours' END,$7)", co, name, channel, status, js(content), days, admin)
	}
	fill := func(id int64, channel string, days, share int) {
		col := map[bool]string{true: "email", false: "phone_norm"}[channel == "email"]
		run(`INSERT INTO outreach_people(company_id,outreach_id,contact_id,address,name,status,sent_at,opened_at,clicked_at,replied_at,stopped_at,choice,pressed,error)
			SELECT $1::bigint,$2::bigint,id,`+col+`,name,CASE WHEN h<4 THEN 'failed' WHEN $3::text='call' THEN CASE WHEN h<30 THEN 'no_answer' ELSE 'answered' END ELSE 'delivered' END,at,CASE WHEN $3='email' AND h>45 THEN at+make_interval(mins=>h*3) END,CASE WHEN $3<>'call' AND h>76 THEN at+make_interval(mins=>h*3+1) END,
			CASE WHEN $3='sms' AND h BETWEEN 40 AND 52 THEN at+make_interval(mins=>h) END,CASE WHEN h=99 THEN at+interval '1 hour' END,CASE WHEN $3<>'call' OR h<30 THEN '' WHEN h>62 THEN 'yes' WHEN h>50 THEN 'no' WHEN h>43 THEN 'agent' WHEN h>38 THEN 'machine' ELSE '' END,
			CASE WHEN $3<>'call' OR h<=43 THEN '' WHEN h>62 THEN '1' WHEN h>50 THEN '2' ELSE '3' END,CASE WHEN h<4 THEN CASE $3 WHEN 'email' THEN 'This address does not exist.' ELSE 'This number is not in use.' END ELSE '' END
			FROM (SELECT id,name,`+col+`,abs(hashtext(id::text||'-'||$2::bigint::text))%100 AS h,now()-make_interval(days=>$4::int)+make_interval(mins=>(id%170)::int) AS at FROM contacts WHERE company_id=$1::bigint AND `+col+`<>'') k WHERE abs(hashtext($2::bigint::text||'x'||id::text))%100<$5::int ON CONFLICT DO NOTHING`, co, id, channel, days, share)
	}
	mail := camp("Autumn collection", "email", "finished", 12, M{"subject": "{{first_name}}, the autumn collection is here", "preview": "Warm light, solid oak and 15% off this week", "blocks": []block{{Type: "heading", Text: "Warm light for long evenings"}, {Type: "text", Text: "Hello {{first_name}},\n\nour autumn collection is in the showroom and online. This week every lamp is 15% cheaper."}, {Type: "button", Text: "See the collection", URL: "https://northwind.example.com/autumn"}, {Type: "line"}, {Type: "text", Text: "Do you need help with your room? Just answer this email."}}})
	fill(mail, "email", 12, 95)
	for i, l := range []string{"https://northwind.example.com/autumn", "https://northwind.example.com/showroom"} {
		run("INSERT INTO outreach_links(company_id,outreach_id,n,url,clicks,people) SELECT $1,$2,$3,$4,count(*)*2,count(*) FROM outreach_people WHERE outreach_id=$2 AND clicked_at IS NOT NULL AND id%4>=$5", co, mail, i+1, l, i*3)
	}
	camp("Winter clearance", "email", "draft", 0, M{"subject": "Last pieces, up to 40% off", "blocks": []block{{Type: "heading", Text: "Last pieces"}, {Type: "text", Text: "Hello {{first_name}},\n\nwe make room for spring. The last pieces of winter are up to 40% cheaper."}, {Type: "button", Text: "See the last pieces", URL: "https://northwind.example.com/sale"}}})
	fill(camp("Showroom weekend", "sms", "finished", 5, M{"text": "Hello {{first_name}}, our showroom in Lahore is open this Saturday and Sunday until 10 pm. Directions: https://northwind.example.com/showroom Reply STOP to end."}), "sms", 5, 80)
	fill(camp("Showroom weekend invitation", "call", "finished", 4, M{"text": "Hello {{first_name}}. This is Northwind Living. Our showroom in Lahore is open this weekend until ten in the evening. Press 1 if you want to come, 2 if not, or 3 to talk to our team.", "lang": "en", "times": 2, "queue_id": queue, "attempts": 2, "retry_minutes": 30, "machine": "message", "machine_text": "Hello, this is Northwind Living. Our showroom is open this weekend until ten in the evening. We look forward to seeing you.",
		"keys": []M{yes("1", "yes", "Wants to come", "Lovely. See you at the weekend. Goodbye."), yes("2", "no", "Does not come", ""), yes("3", "agent", "Wants to talk", ""), yes("9", "stop", "Wants no calls", "")}}), "call", 4, 60)
	run("INSERT INTO outreach(company_id,name,channel,kind,status,content,about,offset_n,offset_unit,offset_side,from_hour,to_hour,started_at,created_by) VALUES($1,'Appointment tomorrow','sms','reminder','running',$2,'meeting',1,'days','before',9,20,now(),$3)", co, js(M{"text": "Hello {{first_name}}, we expect you on {{date}} at {{time}}: {{title}}. Reply if you need another time. Northwind Living"}), admin)
	run("INSERT INTO outreach(company_id,name,channel,kind,status,content,about,offset_n,offset_unit,offset_side,from_hour,to_hour,created_by) VALUES($1,'Quote runs out','email','reminder','draft',$2,'quote',3,'days','before',9,18,$3)", co, js(M{"subject": "Your offer ends on {{date}}", "blocks": []block{{Type: "text", Text: "Hello {{first_name}},\n\nour offer “{{title}}” over {{amount}} is valid until {{date}}. Do you have questions? Just answer this email."}}}), admin)
	run("INSERT INTO outreach(company_id,name,channel,kind,status,content,from_hour,to_hour,started_at,created_by) VALUES($1,'Payment is late','call','demand','running',$2,0,24,now(),$3)", co, js(M{"text": "Hello {{first_name}}. This is Northwind Living. A payment of {{amount}} is still open. Press 1 if you pay today, or 2 to get the link by SMS.", "lang": "en", "times": 2, "attempts": 2, "retry_minutes": 60, "keys": []M{yes("1", "yes", "Pays today", ""), {"key": "2", "action": "sms", "label": "Wants the link", "text": "Pay here: {{link}} Northwind Living"}}}), admin)
	form := ins("INSERT INTO web_forms(company_id,name,fields,tag) VALUES($1,'Showroom visit','[\"name\",\"phone\",\"email\",\"city\"]','showroom')", co)
	page := ins("INSERT INTO landing_pages(company_id,name,slug,title,summary,enabled,form_id,blocks) VALUES($1,'Showroom weekend','northwind-showroom','Lamps you can see and touch','Our showroom in Lahore is open this weekend until 10 pm.',true,$2,$3)", co, form, js([]landBlock{
		{Type: "hero", Title: "Lamps you can see and touch", Text: "Our showroom in Lahore is open this weekend until 10 pm. Bring a photo of your room, and we find the right light together.", Button: "Tell us when you come"},
		{Type: "points", Items: []landItem{{"300 lamps on show", "All of them switched on, so that you see the real light."}, {"Advice for your room", "Our team plans with you, free of charge."}, {"15% off at the weekend", "On everything that you take home or order in the showroom."}}},
		{Type: "quote", Title: "Rabia Sheikh, Lahore", Text: "I came with one photo and left with a plan for the whole flat."},
		{Type: "questions", Items: []landItem{{"Where do I park?", "Behind the building, free of charge."}, {"Can you deliver?", "Yes, in Lahore on the next day, in other cities within four days."}}},
		{Type: "form", Title: "We save you a seat", Button: "I am coming", Thanks: "Thank you. We look forward to seeing you."}}))
	for i := range 14 {
		run("INSERT INTO landing_days(company_id,page_id,day,visits,leads) VALUES($1,$2,current_date-$3::int,$4,$5)", co, page, i, 22+(i*17)%31, 1+(i*5)%4)
	}
	run("UPDATE landing_pages p SET visits=(SELECT sum(visits) FROM landing_days WHERE page_id=p.id),leads=(SELECT sum(leads) FROM landing_days WHERE page_id=p.id) WHERE id=$1", page)
	run("UPDATE contacts SET sms_off_at=now()-interval '4 days' WHERE company_id=$1 AND id IN (SELECT contact_id FROM outreach_people WHERE stopped_at IS NOT NULL)", co)
	for i, t := range []string{"Is the showroom open on Sunday too?", "Yes, I will come at 5", "Thank you!"} {
		run("INSERT INTO sms(company_id,direction,phone,text,status,source,contact_id,created_at) SELECT $1,'in',phone_norm,$2,'received','customer',id,now()-interval '5 days'+make_interval(mins=>$3) FROM contacts WHERE company_id=$1 AND phone_norm<>'' ORDER BY id OFFSET $4 LIMIT 1", co, t, 40+i*25, 3+i)
	}
	run(fmt.Sprintf("INSERT INTO sms(company_id,direction,phone,text,status,source,contact_id,person_id,service_id,parts,created_at,sent_at,delivered_at) SELECT x.company_id,'out',x.address,'Hello '||split_part(x.name,' ',1)||%s,CASE x.status WHEN 'failed' THEN 'failed' ELSE 'delivered' END,'campaign',x.contact_id,x.id,(SELECT id FROM sms_services WHERE company_id=$1 LIMIT 1),2,x.sent_at,x.sent_at,x.sent_at+interval '20 seconds' FROM outreach_people x JOIN outreach o ON o.id=x.outreach_id AND o.channel='sms' WHERE x.company_id=$1", "', our showroom in Lahore is open this Saturday and Sunday until 10 pm.'"), co)
}
