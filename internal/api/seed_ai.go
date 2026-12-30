package api

import (
	"github.com/haroon218/call-b/internal/db"

	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// seedChats fills the message part of the demo company: what the AI knows, an agent, and a month of conversations.
func seedChats(ctx context.Context, tx pgx.Tx, co, wa int64, people []int64, contacts []int64, names []string, ins func(string, ...any) int64, run func(string, ...any)) error {
	know := []struct{ kind, title, folder, text string }{
		{"article", "Delivery", "Orders", "# Time\nDelivery inside Lahore takes two working days. Karachi, Islamabad and Rawalpindi take four working days. All other cities take five to seven working days.\n\n# Price\nDelivery is free for orders of PKR 20,000 or more. Smaller orders pay PKR 900.\n\n# Large furniture\nSofas, beds and wardrobes come with two people who carry them inside and put them together. The driver calls one hour before."},
		{"article", "Returns and exchange", "Orders", "# Returns\nYou can return unused furniture within 14 days in its packaging. We collect it for PKR 1,500.\n\n# Money back\nThe money is back on your account within seven working days after we have checked the item.\n\n# Not possible\nMade to order items and opened mattresses cannot be returned."},
		{"article", "Showrooms", "Company", "Gulberg, Lahore: 24-C Main Boulevard, open Monday to Saturday from 11 to 21.\n\nClifton, Karachi: Block 5, open every day from 12 to 22. Parking is free in both showrooms."},
		{"qa", "Can I pay when the furniture arrives?", "Orders", "Yes. Cash on delivery works for orders up to PKR 150,000. For larger orders we ask for 20 percent in advance by bank transfer or card."},
		{"qa", "Which wood do you use?", "Products", "Solid sheesham and ash. Drawer bases and backs are plywood. Every product page says which wood it is made of."},
		{"qa", "How long is the guarantee?", "Products", "Five years on frames and joints, one year on fabric and foam. Keep the invoice."},
		{"qa", "How do I look after sheesham furniture?", "Products", "Wipe it with a dry cloth. Use beeswax polish twice a year. Keep it away from direct sun and from heaters."},
	}
	for _, k := range know {
		id := ins("INSERT INTO kb_sources(company_id,kind,title,folder,content) VALUES($1,$2,$3,$4,$5)", co, k.kind, k.title, k.folder, k.text)
		if id == 0 {
			return nil // ins keeps the error
		}
		if err := kbStore(ctx, tx, id, []kbPage{{k.title, "", k.text}}); err != nil {
			return err
		}
	}
	run("UPDATE kb_sources SET review_at=current_date-2 WHERE company_id=$1 AND title='Showrooms'", co)
	g := ins(`INSERT INTO ai_agents(company_id,name,enabled,about,instructions,never,intro,can_tags,tags,can_ticket,handover_when) VALUES($1,'Noor',true,'Northwind Living makes and sells solid wood furniture in Pakistan, online and in two showrooms.','Help people to choose furniture and answer questions about delivery, returns and payment. Ask for the room size before you recommend a sofa. Offer a visit to the showroom when someone cannot decide.','Promise a discount, or a delivery date that is not in the knowledge base.','Hello, I am Noor, the digital assistant of Northwind Living.',true,'{interested,wholesale,complaint}',true,'Something arrived broken, or the order is worth more than PKR 150,000.')`, co)
	for _, q := range []struct {
		text  string
		times int
	}{{"Do you deliver to Gilgit in winter?", 6}, {"Can I pay in instalments?", 4}, {"Do you take old furniture away?", 2}} {
		run("INSERT INTO ai_questions(company_id,question,times,last_at) VALUES($1,$2,$3,now()-make_interval(hours=>$3))", co, q.text, q.times)
	}

	// Labels, saved replies, automatic answers and the menus of the chat window.
	lab := map[string]int64{}
	for _, x := range [][2]string{{"Complaint", "red"}, {"Wholesale", "purple"}, {"Wants a quote", "blue"}, {"Delivery", "orange"}} {
		lab[x[0]] = ins("INSERT INTO chat_labels(company_id,name,color) VALUES($1,$2,$3)", co, x[0], x[1])
	}
	for i, x := range [][3]string{{"Greeting", "hi", "Hello {{name}}, this is {{agent}} from Northwind Living. How can I help?"}, {"Ask for the order number", "order", "Could you send me your order number? It starts with NW and is in your confirmation message."}, {"Delivery times", "delivery", "Lahore takes two working days, other cities four to seven. Delivery is free for orders of PKR 20,000 or more."}, {"Ask for a photo", "photo", "I am sorry about that. Please send me a photo of the damage, and I will arrange a replacement."}, {"Showroom Lahore", "lahore", "Our showroom is at 24-C Main Boulevard, Gulberg. We are open Monday to Saturday from 11 to 21."}} {
		run("INSERT INTO saved_replies(company_id,title,shortcut,body,used) VALUES($1,$2,$3,$4,$5)", co, x[0], x[1], x[2], 42-i*7)
	}
	run(`INSERT INTO chat_rules(company_id,name,kind,words,answer,buttons,label_id,runs,last_at) VALUES
		($1,'Catalogue','keyword','{catalogue,catalog,price list}','Hi {{name}}, what are you looking for?','{Sofas,Beds,Dining}',$2,118,now()-interval '2 hours'),
		($1,'Bank details','keyword','{bank details,account number}','You can pay by bank transfer. A colleague sends you the details with your order number.','{}',NULL,31,now()-interval '1 day')`, co, lab["Wants a quote"])
	run(`INSERT INTO chat_rules(company_id,name,kind,words,answer,link_text,link_url,comment_answers,runs,last_at) VALUES($1,'Price on a post','comment','{price,how much,kitne}','Hi {{name}}, thank you for asking. All prices are in our shop.','Open the shop','https://northwind.example/shop','{"We sent you a message, {{name}}.","Please check your messages, {{name}}."}',204,now()-interval '20 minutes')`, co)
	run(`INSERT INTO chat_rules(company_id,name,kind,answer,schedule_id,enabled,runs,last_at) SELECT $1,'Closed','away','Thank you for your message. We are closed now and answer tomorrow from 11.',id,true,56,now()-interval '9 hours' FROM schedules WHERE company_id=$1 ORDER BY id LIMIT 1`, co)
	run(`UPDATE meta_accounts SET rating_on=true,menu='{"greeting":"","starters":[{"q":"Where is my order?","a":""},{"q":"How long does delivery take?","a":""},{"q":"Where is your showroom?","a":"24-C Main Boulevard, Gulberg, Lahore. Monday to Saturday from 11 to 21."}],"items":[{"title":"Opening hours","a":"Monday to Saturday from 11 to 21.","url":""},{"title":"Talk to us","a":"A colleague will be with you shortly.","url":""}]}' WHERE id=$1`, wa)

	type line struct {
		who  byte // c customer, a AI, t team
		text string
	}
	talks := []struct {
		state, reason, summary, status string
		ago                            int // minutes since the last message
		lines                          []line
	}{
		{"on", "", "", "open", 3, []line{{'c', "Hi, do you deliver to Karachi?"}, {'a', "Yes, we do. Delivery to Karachi takes four working days, and it is free for orders of PKR 20,000 or more."}, {'c', "Great. Is the Haveli sofa solid wood?"}, {'a', "Yes, the frame is solid sheesham with a five year guarantee. How large is your room? Then I can tell you which size fits."}, {'c', "About 14 by 16 feet"}}},
		{"handed", "The dining table arrived with a broken leg.", "• Dining table arrived today with one broken leg\n• The customer sent a photo and wants a replacement, not a refund\n• Asked for an answer today", "open", 11, []line{{'c', "My dining table came today and one leg is broken!!"}, {'a', "I am sorry about that. Could you send a photo of the leg? I will pass it to a colleague straight away."}, {'c', "I want a new one, not the money back"}, {'a', "I am passing you to a colleague. They will answer here."}}},
		{"off", "", "", "open", 34, []line{{'c', "I need 24 chairs for my restaurant. Do you have a wholesale price?"}, {'t', "Hello! Yes, from 10 pieces. Which chair do you like?"}, {'c', "The ash one with the woven seat"}, {'t', "For 24 pieces that is PKR 14,500 each. Shall I send you the quote by email?"}, {'c', "Yes please"}}},
		{"", "", "", "closed", 300, []line{{'c', "What are your showroom timings in Lahore"}, {'a', "The showroom in Gulberg is open Monday to Saturday from 11 to 21, at 24-C Main Boulevard. Parking is free."}, {'c', "Thanks!"}, {'a', "You are welcome. See you soon."}}},
		{"", "", "", "closed", 1500, []line{{'c', "Can I return a mattress?"}, {'a', "Unused furniture can be returned within 14 days, but an opened mattress cannot be returned. Is yours still in its packaging?"}, {'c', "Yes still packed"}, {'a', "Then it is possible. We collect it for PKR 1,500, and the money is back within seven working days after we have checked it."}}},
	}
	rnd := rand.New(rand.NewPCG(7, 7))
	now := time.Now()
	for i := range min(60, len(contacts)) {
		t := talks[i%len(talks)]
		if i >= len(talks) { // older conversations for the reports
			t.state, t.status, t.ago = "", "closed", 1440+rnd.IntN(27*1440)
		}
		who := i
		at := now.Add(-time.Duration(t.ago+len(t.lines)*2) * time.Minute)
		last := t.lines[len(t.lines)-1]
		unread := 0
		if t.status == "open" && last.who == 'c' || t.state == "handed" {
			unread = 1
		}
		v := ins("INSERT INTO conversations(company_id,account_id,kind,peer_id,peer_name,contact_id,status,unread,last_text,last_at,last_inbound_at,ai_state,ai_agent_id,ai_reason,ai_summary,ai_handed_at,created_at) VALUES($1,$2,'dm',$3,$4,$5,$6,$7,$8,$9,$9,$10,$11,$12,$13,CASE WHEN $12<>'' THEN $9::timestamptz END,$14)",
			co, wa, fmt.Sprintf("92300555%04d", 1000+i), names[who], contacts[who], t.status, unread, last.text, now.Add(-time.Duration(t.ago)*time.Minute), t.state, g, t.reason, t.summary, at)
		if t.state == "handed" && i < 5 {
			run("UPDATE conversations SET labels=ARRAY[$2::int] WHERE id=$1", v, lab["Complaint"])
			run("INSERT INTO messages(company_id,conversation_id,direction,kind,body,status,user_id,created_at) VALUES($1,$2,'note','note','I asked the warehouse. A new table can leave tomorrow morning.','',$3,now()-interval '5 minutes')", co, v, people[0])
		} else if t.state == "off" && i < 5 {
			run("UPDATE conversations SET labels=ARRAY[$2::int,$3::int] WHERE id=$1", v, lab["Wholesale"], lab["Wants a quote"])
		} else if t.status == "closed" && i%3 > 0 {
			run("UPDATE conversations SET rating=$2,rated_at=last_at,closed_at=last_at WHERE id=$1", v, []int{5, 5, 5, 3, 5, 1, 5, 3}[i%8])
		}
		for _, l := range t.lines {
			at = at.Add(time.Duration(20+rnd.IntN(90)) * time.Second)
			switch l.who {
			case 'c':
				run("INSERT INTO messages(company_id,conversation_id,direction,kind,body,created_at) VALUES($1,$2,'in','text',$3,$4)", co, v, l.text, at)
			case 'a':
				run("INSERT INTO messages(company_id,conversation_id,direction,kind,body,status,ai,created_at) VALUES($1,$2,'out','text',$3,'read',true,$4)", co, v, l.text, at)
			case 't':
				run("INSERT INTO messages(company_id,conversation_id,direction,kind,body,status,user_id,created_at) VALUES($1,$2,'out','text',$3,'read',$4,$5)", co, v, l.text, people[i%len(people)], at)
			}
		}
	}
	seedWhatsApp(co, wa, contacts, names, ins, run)
	seedWaCalls(co, wa, ins, run)
	seedSelling(co, g, contacts, ins, run)
	seedMarketing(co, wa, contacts, ins, run)
	seedAds(co, contacts, run)
	seedSocial(co, people[0], ins, run)
	return nil
}

// seedWhatsApp fills the pages of the WhatsApp module.
func seedWhatsApp(co, wa int64, contacts []int64, names []string, ins func(string, ...any) int64, run func(string, ...any)) {
	js := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	run(`UPDATE meta_accounts SET catalog_id='6000001',catalog_at=now(),info_at=now(),rates='{"marketing":0.0473,"utility":0.0054,"service":0.0054,"authentication":0.0054}',
		info='{"display_phone_number":"+92 21 35550100","verified_name":"Northwind Living","quality_rating":"GREEN","messaging_limit_tier":"TIER_10K","name_status":"APPROVED","status":"CONNECTED"}' WHERE id=$1`, wa)
	run("UPDATE meta_accounts SET info='{\"username\":\"northwind.living\"}' WHERE company_id=$1 AND channel='instagram'", co)
	run("UPDATE messages SET price_kind='service',billable=id%4=0 WHERE company_id=$1 AND direction='out'", co)
	for i, x := range [][3]string{{"Shop window, Gulberg", "gulbergwindow", "Hi, I saw your shop window in Gulberg."}, {"Flyer in the box", "flyerinthebox", "Hello, I have a question about my new furniture."}, {"Website footer", "websitefooter", "Hi, I am on your website and have a question."}} {
		l := ins("INSERT INTO short_links(company_id,kind,code,name,account_id,text,clicks,clicked_at) VALUES($1,'chat',$2,$3,$4,$5,$6,now()-interval '3 hours')", co, x[1], x[0], wa, x[2], []int{214, 63, 402}[i])
		run("UPDATE conversations SET link_id=$2 WHERE company_id=$1 AND kind='dm' AND id%$3=1 AND link_id IS NULL", co, l, []int{6, 9, 4}[i])
	}
	for _, p := range [][5]string{{"SOFA-3", "Harbor sofa, 3 seats", "Linen sofa with oak feet", "PKR 145,000.00", "t"}, {"LAMP-1", "Arc floor lamp", "Brass lamp, 1.9 m high", "PKR 18,500.00", "t"}, {"TABLE-6", "Oak dining table", "Seats six people", "PKR 96,000.00", "t"}, {"CUSH-2", "Cushion pair", "Two velvet cushions", "PKR 4,500.00", "t"}, {"BED-K", "Haven king bed", "Bed with storage", "PKR 172,000.00", "f"}} {
		run("INSERT INTO chat_products(company_id,account_id,retailer_id,name,description,price,available,url) VALUES($1,$2,$3,$4,$5,$6,$7::text::boolean,'https://northwind.example.com/'||$3)", co, wa, p[0], p[1], p[2], p[3], p[4])
	}
	form := ins(`INSERT INTO chat_forms(company_id,account_id,external_id,name,category,invite,button,thanks,status,pages) VALUES($1,$2,'8000001','Showroom visit','APPOINTMENT_BOOKING','Choose a day that suits you.','Book a visit','Thank you, {{name}}. We will confirm your visit soon.','draft',$3)`, co, wa, js([]M{
		{"title": "Your visit", "text": "We are open Monday to Saturday from 11 to 21.", "fields": []M{{"label": "Your name", "kind": "text", "required": true, "options": []string{}, "save": "name"}, {"label": "Day", "kind": "date", "required": true, "options": []string{}, "save": ""}, {"label": "Time", "kind": "one", "required": true, "options": []string{"Morning", "Afternoon", "Evening"}, "save": ""}}},
		{"title": "What to show you", "text": "", "fields": []M{{"label": "Interested in", "kind": "many", "required": false, "options": []string{"Sofas", "Beds", "Dining", "Lamps"}, "save": ""}}}}))
	for i := range min(9, len(contacts)) {
		c := (i*5 + 3) % len(contacts)
		run("INSERT INTO chat_form_answers(company_id,form_id,conversation_id,contact_id,answers,created_at) SELECT $1,$2,(SELECT id FROM conversations WHERE contact_id=$3 LIMIT 1),$3,$4,now()-make_interval(hours=>$5)", co, form, contacts[c], js(M{"Your name": names[c], "Day": time.Now().AddDate(0, 0, 1+i).Format("2006-01-02"), "Time": []string{"Morning", "Afternoon", "Evening"}[i%3], "Interested in": []string{"Sofas, Lamps", "Beds", "Dining"}[i%3]}), 2+i*13)
	}
	for i := range min(6, len(contacts)) {
		c := (i*7 + 1) % len(contacts)
		run("INSERT INTO chat_orders(company_id,conversation_id,contact_id,name,phone,items,amount,currency,note,status,created_at) SELECT $1,(SELECT id FROM conversations WHERE contact_id=$2 LIMIT 1),$2,$3,(SELECT phone_norm FROM contacts WHERE id=$2),$4,$5,'PKR',$6,$7,now()-make_interval(hours=>$8)", co, contacts[c], names[c],
			js([]M{{"id": "LAMP-1", "name": "Arc floor lamp", "qty": 1 + i%2, "price": 18500}, {"id": "CUSH-2", "name": "Cushion pair", "qty": 2, "price": 4500}}), 18500*(1+i%2)+9000, []string{"Please deliver after 5 pm", "", ""}[i%3], []string{"new", "accepted", "sent"}[i%3], 1+i*17)
	}
	for i := range min(5, len(contacts)) {
		run("UPDATE contacts SET marketing_off_at=now()-make_interval(days=>$2),marketing_off_by=$3 WHERE id=$1", contacts[len(contacts)-1-i], 2+i*9, []string{"customer", "meta", "team"}[i%3])
	}
	run("UPDATE contacts SET marketing_on_at=created_at,marketing_on_from='Checkout in the shop' WHERE company_id=$1 AND marketing_off_at IS NULL AND id%3>0", co)
	run(`INSERT INTO wa_templates(company_id,account_id,name,language,category,body,examples,buttons,offer,status) VALUES($1,$2,'eid_offer','en_US','MARKETING','Hi {{1}}, 20% off all lamps until the clock runs out.','{Sana}','[{"type":"COPY_CODE","code":"LAMPS20"},{"type":"URL","text":"Shop lamps","url":"https://northwind.example.com/lamps","track":true}]','{"text":"20% off lamps","hours":48}','APPROVED')`, co, wa)
}

// seedWaCalls makes some calls of the last weeks WhatsApp calls, and shows who allows them. The number itself stays switched off, because only Meta can bring real calls.
func seedWaCalls(co, wa int64, ins func(string, ...any) int64, run func(string, ...any)) {
	t := ins("INSERT INTO trunks(company_id,name,kind,host,enabled) VALUES($1,'WhatsApp +922135550100','whatsapp','wa.meta.vc',false)", co)
	run(`INSERT INTO wa_lines(company_id,account_id,trunk_id,number,enabled,dest_type,dest_id,max_channels,missed_text,per_minute,currency) SELECT $1,$2,$3,'922135550100',false,'queue',(SELECT id FROM queues WHERE company_id=$1 ORDER BY id LIMIT 1),10,'Sorry we missed your call. How can we help you?',0.0112,'USD'`, co, wa, t)
	run(`UPDATE calls c SET via='whatsapp',trunk_id=$3,conversation_id=v.id FROM conversations v WHERE c.company_id=$1 AND v.account_id=$2 AND v.kind='dm' AND v.contact_id=c.contact_id AND c.source IN ('trunk','manual') AND c.id%3=0`, co, wa, t)
	run(`INSERT INTO messages(company_id,conversation_id,direction,kind,body,external_id,media,created_at)
		SELECT x.company_id,x.conversation_id,CASE x.direction WHEN 'inbound' THEN 'in' ELSE 'out' END,'call',CASE WHEN x.connected_at IS NULL THEN 'Missed WhatsApp call' ELSE 'WhatsApp call' END,'call:'||x.id,jsonb_build_object('call_id',x.id,'result',x.result,'answered',x.connected_at IS NOT NULL,'seconds',x.talk_seconds),x.started_at
		FROM (SELECT DISTINCT ON (conversation_id) * FROM calls WHERE company_id=$1 AND via='whatsapp' ORDER BY conversation_id,id DESC) x`, co)
	run(`INSERT INTO wa_permissions(company_id,account_id,peer,status,until,asked_at,answered_at,asks) SELECT $1,$2,v.peer_id,s.st,CASE s.st WHEN 'temporary' THEN now()+interval '5 days' END,now()-make_interval(hours=>(v.n*7)::int),CASE WHEN s.st<>'asked' THEN now()-make_interval(hours=>(v.n*7-1)::int) END,1
		FROM (SELECT peer_id,row_number() OVER (ORDER BY id) AS n FROM conversations WHERE account_id=$2 AND kind='dm' LIMIT 9) v CROSS JOIN LATERAL (SELECT (ARRAY['temporary','permanent','asked','temporary','refused'])[1+v.n%5] AS st) s ON CONFLICT DO NOTHING`, co, wa)
}

// seedMarketing adds customer groups, a finished broadcast with a test of two templates, a message series and the sales they brought.
func seedMarketing(co, wa int64, contacts []int64, ins func(string, ...any) int64, run func(string, ...any)) {
	js := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	run("INSERT INTO segments(company_id,name,about,rules) VALUES($1,'Good customers','Bought for 50,000 or more',$2),($1,'Quiet for a month','Bought once, silent since',$3),($1,'Agreed to offers','Everyone we may write to',$4)", co,
		js([]M{{"field": "spent", "op": "more", "value": "50000"}}), js([]M{{"field": "orders", "op": "more", "value": "1"}, {"field": "ordered", "op": "before", "value": "30"}}), js([]M{{"field": "offers", "op": "is", "value": "yes"}}))
	tpl := "INSERT INTO wa_templates(company_id,account_id,name,language,category,body,examples,buttons,status) VALUES($1,$2,$3,'en_US',$4,$5,'{Sana}',$6,'APPROVED')"
	offer := ins(tpl, co, wa, "spring_sofas", "MARKETING", "Hi {{1}}, our new sofas are here. Come and try them this week.", js([]M{{"type": "URL", "text": "See the sofas", "url": "https://northwind.example.com/sofas", "track": true}}))
	short := ins(tpl, co, wa, "spring_sofas_short", "MARKETING", "New sofas, {{1}}. Want to see them first?", js([]M{{"type": "QUICK_REPLY", "text": "Yes, show me"}}))
	welcome := ins(tpl, co, wa, "after_order", "UTILITY", "Hi {{1}}, thank you for your order. Is everything as you hoped?", "[]")
	name := js([]string{"{{name}}"})
	cast := ins("INSERT INTO wa_broadcasts(company_id,name,account_id,template_id,variables,template_b_id,variables_b,test_share,winner,quiet_days,from_hour,to_hour,status,started_at,created_at) VALUES($1,'New sofas',$2,$3,$5,$4,$5,40,'b',3,10,20,'finished',now()-interval '5 days',now()-interval '6 days')", co, wa, offer, short, name)
	series := ins("INSERT INTO sequences(company_id,name,account_id,enabled,start_on,event,steps) VALUES($1,'After an order',$2,true,'event','chat.order',$3)", co, wa,
		js([]M{{"wait": 2, "unit": "days", "only": "", "type": "send_template", "template_id": welcome, "vars": []string{"{{name}}"}}, {"wait": 14, "unit": "days", "only": "read", "type": "send_template", "template_id": offer, "vars": []string{"{{name}}"}}, {"wait": 1, "unit": "days", "only": "clicked", "type": "create_task", "text": "Call {{name}} about sofas"}}))
	for i, c := range contacts {
		if i%6 == 5 {
			continue
		}
		st, v := []string{"read", "replied", "delivered", "read", "read", "sent", "replied"}[i%7], []string{"a", "b"}[i%2]
		opened := st == "read" || st == "replied"
		run(`INSERT INTO wa_recipients(company_id,broadcast_id,phone,contact_id,name,status,variant,sent_at,updated_at,read_at,clicked_at,replied_at) SELECT $1,$2,phone_norm,id,name,$4,$5,t,t,CASE WHEN $6::boolean THEN t+interval '40 minutes' END,CASE WHEN $7::boolean THEN t+interval '1 hour' END,CASE WHEN $8::boolean THEN t+interval '2 hours' END
			FROM (SELECT *,now()-interval '5 days'+make_interval(mins=>$9) AS t FROM contacts WHERE id=$3 AND phone_norm<>'') k ON CONFLICT DO NOTHING`, co, cast, c, st, v, opened, opened && v == "a" && i%3 > 0, st == "replied", i*2)
		if i%9 == 2 {
			run(`INSERT INTO chat_orders(company_id,conversation_id,contact_id,name,phone,items,amount,currency,status,created_at) SELECT $1,(SELECT id FROM conversations WHERE contact_id=$2 LIMIT 1),id,name,phone_norm,$3,145000,'PKR','accepted',now()-interval '3 days' FROM contacts WHERE id=$2`, co, c, js([]M{{"id": "SOFA-3", "name": "Harbor sofa, 3 seats", "qty": 1, "price": 145000}}))
		}
		if i%8 == 1 {
			gone := i/8%3 == 1
			run("INSERT INTO sequence_people(company_id,sequence_id,contact_id,step,next_at,status,why,started_at,ended_at) SELECT $1,$2,$3,1,now()+make_interval(days=>$4),CASE WHEN $5::boolean THEN 'stopped' ELSE 'active' END,CASE WHEN $5 THEN 'They answered' ELSE '' END,now()-interval '4 days',CASE WHEN $5 THEN now()-interval '1 day' END", co, series, c, 3+i%9, gone)
			run("INSERT INTO wa_recipients(company_id,sequence_id,phone,contact_id,name,status,sent_at,read_at,replied_at) SELECT $1,$2,phone_norm,id,name,CASE WHEN $4::boolean THEN 'replied' ELSE 'read' END,now()-interval '2 days',now()-interval '47 hours',CASE WHEN $4 THEN now()-interval '1 day' END FROM contacts WHERE id=$3 AND phone_norm<>''", co, series, c, gone)
		}
	}
}

// seedAds fills the ads pages. The campaigns themselves come from Meta, or its stand-in.
func seedAds(co int64, contacts []int64, run func(string, ...any)) {
	js := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	const page, ads = "(SELECT id FROM meta_accounts WHERE company_id=$1 AND external_id='3000001')", "(SELECT id FROM meta_accounts WHERE company_id=$1 AND external_id='5000001')"
	run("INSERT INTO lead_forms(company_id,account_id,external_id,name,status,intro_title,intro,questions,privacy_url,website,tags) SELECT $1,"+page+",'66','Sofa offer','ACTIVE','Get a sofa offer','Tell us what you need. We call you the same day.',$2,'https://northwind.example.com/privacy','https://northwind.example.com','{sofa}'", co,
		js([]leadQuestion{{"FULL_NAME", "", nil}, {"PHONE", "", nil}, {"CUSTOM", "Sofa size?", []string{"2 seats", "3 seats", "Corner"}}}))
	run("INSERT INTO ad_audiences(company_id,account_id,name,kind,segment_id) SELECT $1,"+ads+",'Good customers','group',id FROM segments WHERE company_id=$1 AND name='Good customers'", co)
	run("INSERT INTO ad_rules(company_id,name,metric,op,value,days,min_spend,action,percent,budget_limit) VALUES($1,'Leads too expensive','cost','more',2500,3,3000,'notify',20,NULL),($1,'More money for good ads','cost','less',250,7,5000,'raise',15,9000)", co)
	for i, c := range contacts {
		if i%3 != 0 {
			continue
		}
		run(`INSERT INTO ad_leads(company_id,account_id,external_id,form,ad,campaign,contact_id,name,phone,email,answers,filled_at) SELECT $1,`+page+`,$3,'66',$4,'Winter sofas: leads',id,name,phone,email,$5,now()-make_interval(hours=>$6) FROM contacts WHERE id=$2 ON CONFLICT DO NOTHING`, co, c, strconv.Itoa(556000+i), []string{"901", "902"}[i%2], js(M{"Sofa size?": []string{"3 seats", "2 seats", "Corner"}[i/3%3]}), 9+i*7)
	}
}

// seedSelling adds a shop kept in the panel, an order and a visit that customers can make in a chat, and some that they made.
func seedSelling(co, agent int64, contacts []int64, ins func(string, ...any) int64, run func(string, ...any)) {
	js := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	shop := ins("INSERT INTO chat_shops(company_id,name,platform,currency,sync_state,delivery) VALUES($1,'Northwind shop','list','PKR','ready',$2)", co, js(M{"price": 900, "free_from": 20000, "days": "5 to 7 days", "elsewhere": true, "areas": []M{{"names": []string{"Lahore", "LHR"}, "price": 500, "days": "2 days"}, {"names": []string{"Karachi", "Islamabad", "Rawalpindi"}, "price": 900, "days": "4 days"}}}))
	var lamp, cushion int64
	for i, x := range []struct {
		name, cat, about string
		price, stock     int
		variants         []M
	}{
		{"Arc floor lamp", "Lamps", "Brass arm, marble foot, 190 cm high. Takes one E27 bulb.", 18500, 14, nil},
		{"Cushion pair", "Textiles", "Two cushions, 45 x 45 cm, washable covers.", 4500, 60, []M{{"id": "sand", "name": "Sand", "price": 4500, "available": true, "stock": 34}, {"id": "navy", "name": "Navy", "price": 4500, "available": true, "stock": 26}}},
		{"Harbor sofa, 3 seats", "Sofas", "Sheesham frame, 215 x 92 cm, removable covers.", 145000, 5, []M{{"id": "grey", "name": "Grey", "price": 145000, "available": true, "stock": 3}, {"id": "green", "name": "Olive", "price": 149000, "available": true, "stock": 2}}},
		{"Dining table, 6 seats", "Dining", "Solid ash, 180 x 90 cm, oiled.", 98000, 4, nil},
		{"Dining chair", "Dining", "Solid ash with a woven seat.", 14500, 38, nil},
		{"Bedside table", "Beds", "Sheesham, one drawer, 45 x 40 x 55 cm.", 21500, 0, nil},
	} {
		if x.variants == nil {
			x.variants = []M{}
		}
		id := ins("INSERT INTO shop_items(company_id,shop_id,external_id,name,category,description,price,currency,available,stock,variants) VALUES($1,$2,$3,$4,$5,$6,$7,'PKR',$8,$9,$10)", co, shop, fmt.Sprint("NW-", 100+i), x.name, x.cat, x.about, x.price, x.stock > 0, x.stock, js(x.variants))
		if i == 0 {
			lamp = id
		} else if i == 1 {
			cushion = id
		}
	}
	run("INSERT INTO product_waits(company_id,contact_id,item_id,want,price,source,created_at,told_at) SELECT $1::bigint,k.id,i.id,CASE WHEN i.available THEN 'price' ELSE 'stock' END,i.price,'pop-up',now()-make_interval(days=>(k.n%12)::int),CASE WHEN k.n%4=0 THEN now()-interval '1 day' END FROM (SELECT id,row_number() OVER (ORDER BY id DESC) AS n FROM contacts WHERE company_id=$1) k JOIN LATERAL (SELECT * FROM shop_items WHERE company_id=$1 ORDER BY id OFFSET k.n%6 LIMIT 1) i ON true WHERE k.n<=9", co)
	order := ins("INSERT INTO chat_services(company_id,name,kind,about,fields,shop_ids,cancel_minutes,remind_minutes,remind_text,updates) VALUES($1,'Order','order','When the customer wants to buy something.',$2,ARRAY[$3::int],60,60,'Hi {{name}}, your order is almost done. Shall I finish it for you?',$4)", co,
		js([]serviceField{ask("name", "Name", "text", true), ask("phone", "Phone", "phone", true), ask("address", "Address", "text", true), ask("city", "City", "text", true), ask("payment", "Payment", "choice", true, "Cash on delivery", "Bank transfer")}), shop,
		js([]M{{"status": "sent", "text": "Good news, {{name}}! Your order {{number}} is on its way. {{tracking}}", "template_id": 0}}))
	bank := ins("INSERT INTO pay_methods(company_id,name,kind,details,hint,last_at) VALUES($1,'Bank transfer','transfer',$2,'Usually confirmed within an hour.',now())", co, "Demo Bank\nNorthwind Living\nPK00 DEMO 0000 0000 0000")
	run("UPDATE chat_services SET pay='choice',pay_answers='{Bank transfer}',pay_first=false,pay_part=50 WHERE id=$1", order)
	for i := range min(9, len(contacts)) {
		run(`INSERT INTO payments(company_id,code,contact_id,name,phone,about,amount,currency,status,method_id,reference,paid_by,opened_at,paid_at,expires_at,created_at) SELECT $1,$3,c.id,c.name,c.phone_norm,$4,$5,'PKR',$6,CASE WHEN $6 IN ('paid','check') THEN $7::bigint END,$8,CASE WHEN $6='paid' THEN 'Bilal' ELSE '' END,
			CASE WHEN $6<>'open' THEN now()-make_interval(hours=>$9) END,CASE WHEN $6='paid' THEN now()-make_interval(hours=>$9-1) END,now()+interval '1 day',now()-make_interval(hours=>$9,mins=>25) FROM contacts c WHERE c.id=$2`,
			co, contacts[(i*3+1)%len(contacts)], shortCode()+shortCode(), []string{"Repair of the sofa", "Half in advance, corner sofa", "Delivery to Karachi"}[i%3], 3500+i*2150, []string{"paid", "open", "paid", "check", "paid", "expired"}[i%6], bank, []string{"FT-20418", "", "FT-20455", "FT-20479", "FT-20502", ""}[i%6], 3+i*21)
	}
	courier := ins("INSERT INTO couriers(company_id,name,patterns,link) VALUES($1,'Demo Express','{DX########}','https://courier.example.com/track?number={{number}}')", co)
	for i := range min(12, len(contacts)) {
		st := []string{"delivered", "on_way", "delivered", "out", "delivered", "failed", "delivered", "delivered", "returned", "on_way", "delivered", "booked"}[i]
		city, words := []string{"Lahore", "Karachi", "Islamabad"}[i%3], map[string]string{"delivered": "Delivered", "on_way": "Arrived at the sorting centre", "out": "Out for delivery", "failed": "Customer not at home", "returned": "Returned to shipper", "booked": ""}[st]
		run(`INSERT INTO parcels(company_id,courier_id,number,contact_id,name,phone,city,state,words,place,seen_at,changed_at,delivered_at,look_at,created_at,history) SELECT $1,$3,$4,c.id,c.name,c.phone_norm,$5,$6,$7,CASE WHEN $7<>'' THEN $5 ELSE '' END,t.last,t.last,CASE WHEN $6='delivered' THEN t.last END,NULL,t.first,
			CASE WHEN $7='' THEN '[]'::jsonb ELSE jsonb_build_array(jsonb_build_object('at',t.first+interval '4 hours','state','on_way','words','Picked up','place','Lahore'),jsonb_build_object('at',t.last,'state',$6::text,'words',$7::text,'place',$5::text)) END
			FROM contacts c,LATERAL (SELECT now()-make_interval(hours=>$8) AS first,now()-make_interval(hours=>$8)+make_interval(hours=>$9) AS last) t WHERE c.id=$2`, co, contacts[(i*3+2)%len(contacts)], courier, fmt.Sprint("DX204180", 11+i*7), city, st, words, 60+i*22, 26+i%4*11)
	}
	for st, t := range map[string]string{"out": "Good news, {{name}}! Your parcel comes today. Please keep your phone near you.", "failed": "{{courier}} could not deliver your parcel {{number}}. When are you at home, and is the address right?"} {
		run("INSERT INTO parcel_texts(company_id,state,enabled,text) VALUES($1,$2,true,$3)", co, st, t)
	}
	visit := ins(`INSERT INTO chat_services(company_id,name,kind,about,fields,schedule_id,slot_minutes,slot_places,cancel_minutes) VALUES($1,'Showroom visit','booking','When the customer wants to see the furniture.',$2,(SELECT id FROM schedules WHERE company_id=$1 ORDER BY id LIMIT 1),30,2,43200)`, co,
		js([]serviceField{ask("name", "Name", "text", true), ask("phone", "Phone", "phone", true), ask("day", "Day", "date", true), ask("time", "Time", "time", true), ask("", "Interested in", "text", false)}))
	run("UPDATE ai_agents SET topic='Furniture, lamps and showroom visits',service_ids=ARRAY[$2::int,$3::int],shop_ids=ARRAY[$4::int] WHERE id=$1", agent, order, visit, shop)
	const from = " SELECT $1,(SELECT id FROM conversations WHERE contact_id=c.id LIMIT 1),c.id,c.name,c.phone_norm,"
	for i := range min(8, len(contacts)) {
		c, qty := contacts[(i*5+2)%len(contacts)], 1+i%3
		run("INSERT INTO chat_orders(company_id,conversation_id,contact_id,name,phone,service_id,agent_id,shop_id,items,amount,currency,delivery,data,status,created_at)"+from+"$3,$4,$5,$6,$7,'PKR',$8,jsonb_build_object('name',c.name,'phone',c.phone_norm,'address','12 Canal View','city','Lahore','payment','Cash on delivery'),$9,now()-make_interval(hours=>$10) FROM contacts c WHERE c.id=$2", co, c, order, agent, shop,
			js([]M{{"id": "NW-101", "item_id": cushion, "name": "Cushion pair (Sand)", "qty": qty, "price": 4500}}), 4500*qty+500, 500, []string{"new", "accepted", "sent", "done"}[i%4], 5+i*37)
	}
	for i := range min(4, len(contacts)) {
		run(`INSERT INTO chat_orders(company_id,conversation_id,contact_id,name,phone,kind,service_id,agent_id,data,starts_at,status,created_at)`+from+`'booking',$3,$4,jsonb_build_object('name',c.name,'phone',c.phone_norm,'day',to_char(d,'YYYY-MM-DD'),'time',to_char(d,'HH24:MI')),d AT TIME ZONE 'Asia/Karachi',$6,now()-interval '6 hours'
			FROM contacts c,LATERAL (SELECT date_trunc('day',now())+make_interval(days=>$5,hours=>12+$5) AS d) x WHERE c.id=$2`, co, contacts[(i*7+4)%len(contacts)], visit, agent, i+1, []string{"new", "accepted"}[i%2])
	}
	run(`INSERT INTO chat_drafts(company_id,conversation_id,service_id,agent_id,data,items,missing,amount,currency,updated_at) SELECT $1,v.id,$2,$3,jsonb_build_object('name',v.peer_name),$4,'{Address,City}',18500,'PKR',now()-interval '50 minutes' FROM conversations v WHERE v.company_id=$1 AND v.kind='dm' ORDER BY v.id LIMIT 1`, co, order, agent,
		js([]M{{"item_id": lamp, "shop_id": shop, "id": "NW-100", "name": "Arc floor lamp", "qty": 1, "price": 18500}}))
}

// seedPhoneAI adds an agent that answers calls, and calls of the last two weeks with what was said.
// What was said is written by the system, a company cannot change it.
func seedPhoneAI(ctx context.Context, d *db.DB, co int64) (ferr error) {
	ins := func(sql string, a ...any) (id int64) {
		if ferr == nil {
			ferr = d.Sys.QueryRow(ctx, sql+" RETURNING id", a...).Scan(&id)
		}
		return
	}
	run := func(sql string, a ...any) {
		if ferr == nil {
			_, ferr = d.Sys.Exec(ctx, sql, a...)
		}
	}
	var contacts []int64
	var names []string
	if ferr = d.Sys.QueryRow(ctx, "SELECT array_agg(id ORDER BY id),array_agg(name ORDER BY id) FROM (SELECT id,name FROM contacts WHERE company_id=$1 AND phone_norm LIKE '92300555%' ORDER BY id LIMIT 30) x", co).Scan(&contacts, &names); ferr != nil || len(contacts) == 0 {
		return ferr
	}
	g := ins(`INSERT INTO ai_agents(company_id,kind,name,enabled,number,about,instructions,never,intro,language,handover_text,handover_when,person_type,person_id,service_ids)
		SELECT $1,'phone','Zoya',true,'710','Northwind Living makes and sells solid wood furniture in Pakistan, online and in two showrooms.','Help people to choose furniture, take orders and book visits to the showroom. Ask for the order number before you talk about a parcel.','Promise a discount.','Welcome to {{company}}. I am Zoya, the digital assistant. How can I help you?','English','I connect you with a colleague now. One moment, please.','The caller wants to complain, or asks for a special price.','queue',
		(SELECT min(id) FROM queues WHERE company_id=$1),coalesce((SELECT array_agg(id) FROM chat_services WHERE company_id=$1),'{}')`, co)
	run("INSERT INTO numbers(company_id,number,label,trunk_id,dest_type,dest_id) SELECT $1,'922135550103','AI line',(SELECT trunk_id FROM numbers WHERE company_id=$1 AND trunk_id IS NOT NULL LIMIT 1),'ai',$2 ON CONFLICT DO NOTHING", co, g)
	type said struct{ who, text string }
	for i := range 64 {
		t := []struct {
			topic, mood, how, why, sum string
			tools                      string
			l                          []said
		}{
			{"delivery time", "happy", "done", "", "Asked how long delivery to Lahore takes. It takes two days and costs PKR 500.", "{search_knowledge,end_call}", []said{{"caller", "How long does it take to deliver to Lahore?"}, {"ai", "To Lahore it takes two days, and it costs five hundred rupees. Is there anything else I can do for you?"}, {"caller", "No, that is all. Thank you."}, {"ai", "Thank you for calling. Goodbye!"}}},
			{"lamp order", "happy", "done", "", "Ordered one Arc floor lamp, cash on delivery, to Lahore.", "{find_products,order_1,confirm_request,end_call}", []said{{"caller", "I would like to order the tall lamp with the marble foot."}, {"tool", "find_products: Arc floor lamp, PKR 18,500, in stock"}, {"ai", "The Arc floor lamp costs eighteen thousand five hundred rupees, and we have it here. Where should we send it?"}, {"caller", "Twelve Canal Road in Lahore. I pay cash."}, {"ai", "One Arc floor lamp to twelve Canal Road, Lahore, nineteen thousand rupees with delivery, cash on delivery. Is that right?"}, {"caller", "Yes, that is right."}, {"tool", "confirm_request: Done."}, {"ai", "Your order is saved. It arrives within two days. Goodbye!"}}},
			{"showroom visit", "happy", "done", "", "Booked a visit to the showroom, interested in a sofa.", "{free_times_2,booking_2,confirm_request,end_call}", []said{{"caller", "Can I see the Harbor sofa somewhere?"}, {"ai", "Yes, in our showroom. Tomorrow I have eleven o'clock or half past two. What suits you?"}, {"caller", "Eleven is good."}, {"ai", "A visit tomorrow at eleven o'clock. Is that right?"}, {"caller", "Yes."}, {"tool", "confirm_request: Done."}, {"ai", "You are booked. See you tomorrow!"}}},
			{"parcel", "neutral", "done", "", "Asked where the parcel is. It is with the courier and arrives today.", "{track_parcel,end_call}", []said{{"caller", "Where is my parcel?"}, {"tool", "track_parcel: Out for delivery"}, {"ai", "It is with the courier and arrives today."}, {"caller", "Great, thanks. Bye."}, {"ai", "You are welcome. Goodbye!"}}},
			{"damaged table", "unhappy", "person", "The customer complains about a damaged table", "The dining table arrived with a scratch. The caller wants a new one and was connected to a colleague.", "{hand_over}", []said{{"caller", "My table came with a big scratch. This is not acceptable."}, {"ai", "I am sorry about that. I connect you with a colleague now."}}},
			{"special price", "neutral", "person", "The customer asks for a special price", "Wants six dining chairs and asks for a better price.", "{find_products,hand_over}", []said{{"caller", "I need six dining chairs. What is your best price?"}, {"ai", "A chair costs fourteen thousand five hundred rupees. For a special price I connect you with a colleague."}}},
			{"return", "neutral", "left", "", "Asked if a sofa can be returned, and hung up after the answer.", "{search_knowledge}", []said{{"caller", "Can I send a sofa back if I do not like it?"}, {"ai", "Yes, furniture comes back for free within fourteen days."}}},
		}[[]int{0, 1, 2, 3, 0, 4, 3, 5, 0, 6, 1, 3}[i%12]]
		k := (i * 7) % len(contacts)
		ph, secs, ago := fmt.Sprintf("92300555%04d", 1000+k), 35+(i*37)%150, i*5*60+(i*53)%240
		res := "ai"
		if t.how == "person" {
			res = "answered"
		}
		call := ins("INSERT INTO calls(company_id,direction,source,from_number,to_number,status,result,contact_id,started_at,answered_at,ended_at,talk_seconds,hangup_by,notes) SELECT $1,'inbound','trunk',$2,'922135550103','ended',$3,$4,at,at,at+make_interval(secs=>$6),$6,'customer',$7 FROM (SELECT now()-make_interval(mins=>$5) AS at) x", co, ph, res, contacts[k], ago, secs, t.sum)
		id := ins(`INSERT INTO ai_calls(company_id,call_id,agent_id,agent,contact_id,phone,name,task,started_at,ended_at,seconds,outcome,reason,summary,topic,mood,questions,answers,wait_ms,tools,price,currency)
			SELECT $1,$2,$3,'Zoya',$4,$5,$6,'AI line',at,at+make_interval(secs=>$8),$8,$9,$10,$11,$12,$13,2,3,$14,$15::text[],ceil($8/60.0)*4,'PKR' FROM (SELECT now()-make_interval(mins=>$7) AS at) x`,
			co, call, g, contacts[k], ph, names[k], ago, secs, t.how, t.why, t.sum, t.topic, t.mood, 900+(i*131)%900, t.tools)
		l := append([]said{{"ai", "Welcome to Northwind Living. I am Zoya, the digital assistant. How can I help you?"}}, t.l...)
		for n, x := range l {
			run("INSERT INTO ai_call_lines(company_id,ai_call_id,at,who,text) VALUES($1,$2,now()-make_interval(mins=>$3)+make_interval(secs=>$4),$5,$6)", co, id, ago, n*secs/len(l), x.who, x.text)
		}
	}
	seedAIDial(run, ins, co, g)
	return ferr
}
