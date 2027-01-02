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
	// An RCS sender that rests: turning it on needs the key of a real agent. Some texts of the last campaign went through it.
	sender := ins("INSERT INTO rcs_senders(company_id,name,enabled,main,agent,credentials_enc,last_at,seen_at) VALUES($1,'Northwind Living',false,true,'northwind_demo_agent',$2,now()-interval '2 days',now()-interval '2 days')", co, key)
	run("UPDATE sms SET way='rcs',rcs_id=$2,read_at=CASE WHEN id%3<>0 AND status='delivered' THEN delivered_at+interval '9 minutes' END WHERE company_id=$1 AND direction='out' AND source='campaign' AND id%2=0", co, sender)
	run("UPDATE sms SET rcs_id=$2,fell=CASE WHEN id%7=0 THEN 'It did not reach the phone within 10 minutes.' ELSE 'This phone shows no RCS.' END WHERE company_id=$1 AND direction='out' AND source='campaign' AND id%2=1", co, sender)
	seedSite(run, ins, co, dev)
}

// seedSite makes a website with the visits, carts and orders of a month.
func seedSite(run func(string, ...any), ins func(string, ...any) int64, co int64, dev bool) {
	hosts := []string{"northwind.example.com"}
	if dev {
		hosts = append(hosts, "localhost:9900")
	}
	id := ins("INSERT INTO sites(company_id,name,domains,currency,last_event_at) VALUES($1,'Northwind shop',$2,'PKR',now()-interval '3 minutes')", co, hosts)
	run(`INSERT INTO visitors(company_id,site_id,key,contact_id,known_at,known_by,first_at,last_at,way,source,campaign,landing,device,browser,lang)
		SELECT $1::bigint,$2::bigint,md5($2::bigint::text||'v'||n),k.id,CASE WHEN k.id IS NOT NULL THEN at+interval '4 minutes' END,CASE WHEN k.id IS NULL THEN '' WHEN n%2=0 THEN 'form' ELSE 'link' END,at,at,w.way,w.source,w.campaign,(ARRAY['/','/sofas','/lamps','/sale','/p/oslo'])[1+n%5],(ARRAY['phone','phone','phone','computer','tablet'])[1+(n*7)%5],(ARRAY['Chrome','Safari','Chrome','Samsung Internet'])[1+n%4],'en'
		FROM (SELECT n,now()-make_interval(days=>(n*n*7)%30,mins=>(n*37)%600+4) AS at,(n*13)%20 AS h FROM generate_series(1,240) n) g
		JOIN (VALUES (0,3,'search','Google',''),(4,6,'social','Instagram',''),(7,9,'ads','facebook','Autumn sofas'),(10,12,'email','newsletter','Autumn collection'),(13,14,'whatsapp','WhatsApp',''),(15,15,'ai','ChatGPT',''),(16,17,'direct','',''),(18,18,'sms','sms','Showroom weekend'),(19,19,'link','homestyle.example','')) w(a,b,way,source,campaign) ON h BETWEEN a AND b
		LEFT JOIN LATERAL (SELECT id FROM contacts WHERE company_id=$1 AND n%4=0 ORDER BY id OFFSET n/4 LIMIT 1) k ON true`, co, id)
	run(`INSERT INTO visits(company_id,site_id,visitor_id,started_at,last_at,pages,seconds,way,source,medium,campaign,landing,leaving,device)
		SELECT company_id,site_id,id,at,at+make_interval(secs=>sec),p,sec,CASE WHEN r=0 THEN way ELSE 'direct' END,CASE WHEN r=0 THEN source ELSE '' END,'',CASE WHEN r=0 THEN campaign ELSE '' END,landing,'/',device FROM (SELECT v.*,r,least(first_at+make_interval(days=>r*2,hours=>r),now()-make_interval(mins=>(v.id%200)::int+2)) AS at,1+((v.id*5+r)%7)::int AS p,(20+(v.id*41+r*17)%400)::int AS sec FROM visitors v,generate_series(0,(v.id%3)::int) r WHERE v.site_id=$1::bigint) x`, id)
	run("UPDATE visitors v SET visits=x.n,pages=x.p,last_at=x.at FROM (SELECT visitor_id,count(*) AS n,sum(pages) AS p,max(last_at) AS at FROM visits WHERE site_id=$1 GROUP BY 1) x WHERE x.visitor_id=v.id", id)
	run(`INSERT INTO site_events(company_id,site_id,visitor_id,visit_id,at,kind,name,path) SELECT company_id,site_id,visitor_id,id,started_at+make_interval(secs=>i*25),'page',(ARRAY['Northwind Living','Sofas','Lamps','Autumn sale','Showrooms','Delivery','About us'])[1+(id+i)%7],CASE WHEN i=0 THEN landing ELSE (ARRAY['/','/sofas','/lamps','/sale','/showrooms','/delivery','/about'])[1+(id+i)%7] END FROM visits,generate_series(0,pages-1) i WHERE site_id=$1::bigint`, id)
	const things = "(VALUES (0,'NW-101','Oslo sofa',89000,'/p/oslo'),(1,'NW-204','Loft floor lamp',12500,'/p/loft-lamp'),(2,'NW-330','Rustic coffee table',24900,'/p/coffee-table'),(3,'NW-118','Wool rug 2 x 3 m',38500,'/p/wool-rug')) p(n,sku,name,price,path)"
	run(`INSERT INTO site_events(company_id,site_id,visitor_id,visit_id,at,kind,name,path,ref,amount,currency) SELECT company_id,site_id,visitor_id,id,started_at+interval '40 seconds','product',p.name,p.path,p.sku,p.price,'PKR' FROM visits JOIN `+things+` ON p.n=id%4 OR p.n=(id*3)%7 WHERE site_id=$1::bigint AND pages>2`, id)
	run(`INSERT INTO carts(company_id,site_id,visitor_id,contact_id,status,items,pieces,total,currency,url,checkout,left_at,told_at,ordered_at,back,created_at,updated_at)
		SELECT v.company_id,v.site_id,v.id,v.contact_id,CASE v.id%5 WHEN 0 THEN 'ordered' WHEN 1 THEN 'ordered' ELSE 'left' END,jsonb_build_array(jsonb_build_object('id',p.sku,'name',p.name,'qty',1+v.id%2,'price',p.price)),1+v.id%2,p.price*(1+v.id%2),'PKR','https://northwind.example.com/cart',v.id%5<3,CASE WHEN v.id%5<>0 THEN v.last_at END,CASE WHEN v.id%5>1 AND v.contact_id IS NOT NULL THEN v.last_at END,CASE WHEN v.id%5<2 THEN v.last_at END,v.id%5=1,v.last_at,v.last_at
		FROM visitors v JOIN `+things+` ON p.n=v.id%4 WHERE v.site_id=$1::bigint AND v.pages>7`, id)
	run(`INSERT INTO site_events(company_id,site_id,visitor_id,visit_id,at,kind,name,amount,currency) SELECT c.company_id,c.site_id,c.visitor_id,x.id,x.last_at,k.kind,k.name,k.amount,CASE WHEN k.amount IS NULL THEN '' ELSE 'PKR' END FROM carts c JOIN LATERAL (SELECT id,last_at FROM visits WHERE visitor_id=c.visitor_id ORDER BY started_at DESC LIMIT 1) x ON true
		JOIN LATERAL (VALUES ('cart',c.pieces::text,c.total,true),('checkout','',NULL,c.checkout),('order',(41000+c.id)::text,c.total,c.status='ordered')) k(kind,name,amount,ok) ON k.ok WHERE c.site_id=$1::bigint`, id)
	run(`INSERT INTO site_sales(company_id,site_id,visitor_id,visit_id,contact_id,number,amount,currency,items,at) SELECT c.company_id,c.site_id,c.visitor_id,x.id,c.contact_id,(41000+c.id)::text,c.total,'PKR',c.items,c.ordered_at FROM carts c JOIN LATERAL (SELECT id FROM visits WHERE visitor_id=c.visitor_id ORDER BY (campaign<>'') DESC,started_at LIMIT 1) x ON true WHERE c.site_id=$1::bigint AND c.status='ordered'`, id)
	run("INSERT INTO site_events(company_id,site_id,visitor_id,visit_id,at,kind,name) SELECT company_id,site_id,visitor_id,id,last_at,'search',(ARRAY['corner sofa','floor lamp','rug','bed','delivery time'])[1+id%5] FROM visits WHERE site_id=$1::bigint AND id%6=0", id)
	run("INSERT INTO site_days(company_id,site_id,day,path,views,unknown) SELECT company_id,site_id,at::date,path,count(*)+count(*)/8,count(*)/8 FROM site_events WHERE site_id=$1 AND kind='page' GROUP BY 1,2,3,4", id)
	news := ins("INSERT INTO web_forms(company_id,name,fields,tag,ask,ask_ways) VALUES($1,'Newsletter','[\"email\"]','newsletter','Yes, send me offers by email. I can stop at any time.','{email}')", co)
	for i, b := range []struct {
		name, kind, content, other, rules string
		form                              any
		shown, good                       int
	}{
		{"10% off the first order", "middle", `{"goal":"form","title":"10% off your first order","text":"Join our list. You get the code at once, and our best offers later.","button":"Send me the code","no":"No, thank you","done_title":"Welcome!","done_text":"This is your code. It works on everything.","code":"WELCOME10"}`, `{"goal":"form","title":"Take 10% off today","text":"One email, one code, and ideas for your home.","button":"Get 10% off","no":"No, thank you","done_title":"Welcome!","done_text":"This is your code. It works on everything.","code":"WELCOME10"}`, `{"after":8,"scroll":40,"who":"unknown","again":14}`, news, 38, 7},
		{"Free delivery", "bottom", `{"goal":"note","text":"Only {{missing}} until free delivery.","free_from":50000,"reached":"Your delivery is free."}`, "", `{"cart":"has"}`, nil, 21, 0},
		{"Questions on WhatsApp", "corner", `{"goal":"link","title":"Questions about this?","text":"We answer in a few minutes.","button":"Write on WhatsApp","url":"https://wa.me/923001112233"}`, "", `{"after":25,"again":3,"pages":["/sofas"]}`, nil, 26, 3},
	} {
		n := ins("INSERT INTO site_boxes(company_id,site_id,name,kind,form_id,content,other,rules,position,enabled) VALUES($1,$2,$3,$4,$5,$6::text::jsonb,nullif($7::text,'')::jsonb,$8::text::jsonb,$9,true)", co, id, b.name, b.kind, b.form, b.content, b.other, b.rules, i)
		run("INSERT INTO site_box_days(company_id,box_id,day,version,shown,clicked,done,closed) SELECT $1::bigint,$2::bigint,current_date-d,v,$3::int+(d*7)%11,CASE WHEN $5::boolean THEN 0 ELSE $4::int+d%2*($4::int/3) END,CASE WHEN $5 THEN $4+(d*3)%3+v-1 ELSE 0 END,$3/2+(d*5)%7 FROM generate_series(0,27) d,generate_series(1,CASE WHEN $6::text='' THEN 1 ELSE 2 END) v", co, n, b.shown, b.good, b.form != nil, b.other)
		if b.form != nil {
			run("INSERT INTO site_box_people(company_id,box_id,visitor_id,version,at) SELECT $1::bigint,$2::bigint,id,1+id%2,first_at FROM visitors WHERE site_id=$3::bigint AND contact_id IS NOT NULL", co, n, id)
		}
	}
	run("UPDATE visits SET told_at=last_at WHERE site_id=$1", id)
	seedCoupons(run, ins, co)
}

func seedCoupons(run func(string, ...any), ins func(string, ...any) int64, co int64) {
	hi := ins("INSERT INTO coupons(company_id,name,kind,prefix,worth,value,currency,min_amount,days,agents,created_at) VALUES($1,'Welcome','personal','HI','percent',10,'PKR',5000,14,true,now()-interval '40 days')", co)
	back := ins("INSERT INTO coupons(company_id,name,kind,worth,value,currency,days,created_at) VALUES($1,'Cart reminder','personal','amount',1500,'PKR',3,now()-interval '40 days')", co)
	eid := ins("INSERT INTO coupons(company_id,name,kind,code,worth,currency,ends_at,created_at) VALUES($1,'Free delivery week','shared','FREEWEEK','shipping','PKR',now()+interval '9 days',now()-interval '20 days')", co)
	run(`INSERT INTO coupon_codes(company_id,coupon_id,code,shared,contact_id,source,given_at,until) SELECT $1::bigint,c.id,CASE WHEN c.id=$4::bigint THEN 'FREEWEEK' ELSE c.prefix||upper(substr(translate(md5(c.id::text||k.id::text||'x'),'01','QZ'),1,8)) END,c.id=$4,k.id,
		(ARRAY['pop-up','series','campaign','by hand'])[1+(k.n+c.id)%4],now()-make_interval(days=>((k.n*5+c.id)%28)::int,mins=>(k.n*41)::int),CASE WHEN c.id=$4 THEN now()+interval '9 days' ELSE now()-make_interval(days=>((k.n*5+c.id)%28)::int-c.days) END
		FROM (SELECT id,row_number() OVER (ORDER BY id) AS n FROM contacts WHERE company_id=$1) k JOIN coupons c ON c.id IN ($2::bigint,$3::bigint,$4) WHERE k.n<=60 AND (k.n+c.id)%3<>0 AND abs(hashtext(c.name||k.id::text))%10<4+(c.id-$2)*2`, co, hi, back, eid)
	run(`INSERT INTO coupon_uses(company_id,coupon_id,code_id,contact_id,number,amount,currency,at) SELECT company_id,coupon_id,id,contact_id,(52000+id)::text,(ARRAY[12500,24900,38500,89000,7400])[1+abs(hashtext(code||id::text))%5],'PKR',least(given_at+interval '19 hours',now()-interval '20 minutes') FROM coupon_codes WHERE company_id=$1 AND abs(hashtext(id::text||code))%10<2+coupon_id%3*2`, co)
	run("UPDATE coupon_codes c SET used_at=u.at FROM coupon_uses u WHERE u.code_id=c.id AND c.company_id=$1", co)
	mail := func(wait int, unit, subject, text string, coupon int64) M {
		m := M{"wait": wait, "unit": unit, "only": "", "type": "send_email", "to": "contact", "subject": subject, "text": text}
		if coupon != 0 {
			m["coupon_id"] = coupon
		}
		return m
	}
	for _, q := range []struct {
		name, event string
		steps       []M
	}{
		{"Cart left behind", "site.cart_left", []M{mail(1, "hours", "Your cart is still here", "Hello {{first_name}},\n\nyou left {{products}} in your cart. We kept everything for you:\n\n{{url}}", 0), mail(2, "days", "A little help with your cart", "Hello {{first_name}},\n\nwith the code **{{coupon}}** you get {{coupon_gives}}, until {{coupon_until}}.\n\n{{url}}", back)}},
		{"Back in stock", "product.back", []M{mail(0, "minutes", "{{product}} is back", "Hello {{first_name}},\n\n{{product}} is in stock again, for {{currency}} {{price}}:\n\n{{url}}", 0)}},
	} {
		steps, _ := json.Marshal(q.steps)
		run("INSERT INTO sequences(company_id,name,enabled,start_on,event,steps,stop_on_order,again_days) VALUES($1,$2,true,'event',$3,$4::text::jsonb,$5,30)", co, q.name, q.event, string(steps), q.event != "product.back")
	}
}
