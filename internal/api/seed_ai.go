package api

import (
	"context"
	"fmt"
	"math/rand/v2"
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
	return nil
}
