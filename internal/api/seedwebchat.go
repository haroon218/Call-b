package api

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// seedWebChat adds a chat window, invitations, and conversations of four weeks on the website and by SMS. All people in it are made up.
func seedWebChat(ctx context.Context, d *db.DB, co int64) error {
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) (err error) {
		one := func(q string, args ...any) (id int64) {
			if err == nil {
				if err = tx.QueryRow(ctx, q, args...).Scan(&id); err != nil {
					err = fmt.Errorf("website chat: %w", err)
				}
			}
			return
		}
		run := func(q string, args ...any) {
			if err == nil {
				if _, err = tx.Exec(ctx, q, args...); err != nil {
					err = fmt.Errorf("website chat: %w", err)
				}
			}
		}
		web := one("INSERT INTO meta_accounts(company_id,channel,name,external_id,menu,rating_on) VALUES($1,'web','Shop chat','web-shop',$2::text::jsonb,true) RETURNING id", co, `{"starters":[{"q":"Where is my order?","a":""},{"q":"Do you deliver to my city?","a":""},{"q":"I want to visit a showroom","a":""}]}`)
		sms := one("INSERT INTO meta_accounts(company_id,channel,name,external_id) VALUES($1,'sms','SMS','sms') RETURNING id", co)
		chat := one("INSERT INTO web_chats(company_id,account_id,name,domains,title,welcome,seen_at) SELECT $1,$2,'Shop chat',coalesce((SELECT domains FROM sites WHERE company_id=$1 ORDER BY id LIMIT 1),'{northwind.example.com}'),'Northwind Living','Hello! Ask us anything about furniture, delivery or your order.',now()-interval '2 minutes' RETURNING id", co, web)
		var team []int64
		if err == nil {
			rows, e := tx.Query(ctx, "SELECT id FROM users WHERE company_id=$1 ORDER BY id LIMIT 5", co)
			if team, err = pgx.CollectRows(rows, pgx.RowTo[int64]); e != nil {
				err = e
			}
		}
		if err != nil {
			return err
		}
		run("UPDATE ai_agents SET account_ids=account_ids||$2::int WHERE company_id=$1 AND name='Noor' AND account_ids<>'{}'", co, web)
		ask := one("INSERT INTO web_invites(company_id,name,position,text,buttons,pages,seconds) VALUES($1,'Help on the sofa page',1,'Not sure which sofa fits your room? Tell us its size, and we help you choose.','{Help me choose,Do you have samples?}','{/sofas,/sofas/*}',20) RETURNING id", co)
		cart := one("INSERT INTO web_invites(company_id,name,position,text,pages,seconds,people) VALUES($1,'Questions at the checkout',2,'Any question before you order? We answer in a minute.','{/checkout}',45,'all') RETURNING id", co)
		run("INSERT INTO web_invite_days(company_id,invite_id,day,shown,opened,answered) SELECT $1,i,current_date-n,40+(n*13+i::int*7)%25,7+(n+i::int)%5,3+(n*2)%3 FROM generate_series(0,27) n,unnest($2::bigint[]) i", co, []int64{ask, cart})

		type line struct{ who, text string } // c the visitor, a the AI, t the team
		talks := []struct {
			name, email, page, title, from, device string
			ago                                    int // minutes
			lines                                  []line
		}{
			{"Sadia Noor", "sadia.noor@example.com", "/sofas/oslo", "Oslo three-seater sofa", "https://www.google.com/", "computer", 3, []line{{"c", "Hello, my living room is 4 by 5 metres. Is the Oslo sofa too big for it?"}, {"t", "Hello Sadia! The Oslo is 2.30 m wide, so it fits well on the longer wall."}, {"c", "Great. Can I see the fabric first?"}}},
			{"", "", "/delivery", "Delivery", "", "phone", 9, []line{{"c", "Do you deliver to Multan?"}}},
			{"Imran Shah", "imran.shah@example.com", "/checkout", "Checkout", "https://www.instagram.com/", "phone", 55, []line{{"c", "Can I pay when it arrives?"}, {"a", "Yes. You can pay in cash when we deliver, or by card now."}, {"c", "Perfect, thank you"}}},
			{"", "", "/lamps", "Lamps", "https://www.google.com/", "computer", 130, []line{{"c", "Is the brass lamp available in black?"}, {"a", "The brass lamp comes in brass and in matt black. Both are in stock."}}},
		}
		pages := []string{"/", "/sofas", "/sofas/oslo", "/lamps", "/tables", "/checkout", "/delivery"}
		asks := []string{"Do you have this in oak?", "How long does delivery take?", "Can I return it?", "Is there a showroom in Karachi?", "Do you take old furniture with you?", "Can I change my order?"}
		answers := []string{"Yes, oak and walnut are both available.", "Two days inside Lahore, four days to other cities.", "Yes, within 14 days when it is unused.", "Yes, in Clifton. It is open every day from 12 to 9.", "Yes, for a small fee. Tell us when you order.", "Yes, as long as it has not left the warehouse."}
		for i := range 90 {
			t := talks[0]
			t.name, t.email, t.device, t.from = "", "", []string{"computer", "phone", "phone"}[i%3], []string{"https://www.google.com/", "", "https://www.facebook.com/", "https://www.instagram.com/"}[i%4]
			if i%3 == 0 {
				t.name, t.email = []string{"Hina Aziz", "Omar Sheikh", "Rabia Khan", "Faisal Iqbal", "Nida Rauf"}[i/3%5], fmt.Sprintf("visitor%d@example.com", i)
			}
			t.page, t.ago = pages[(i*5)%len(pages)], 300+i*430+(i%7)*41
			t.title = "Northwind Living"
			t.lines = []line{{"c", asks[i%6]}}
			switch {
			case i%9 == 4: // nobody answered
			case i%5 < 3:
				t.lines = append(t.lines, line{"a", answers[i%6]}, line{"c", "Thank you!"})
			default:
				t.lines = append(t.lines, line{"t", answers[i%6]})
			}
			talks = append(talks, t)
		}
		for i, t := range talks {
			at := time.Now().Add(-time.Duration(t.ago+len(t.lines)) * time.Minute)
			status, unread, rating := "open", 0, any(nil)
			if i >= 4 {
				status = "closed"
				if i%4 == 1 {
					rating = []int{5, 4, 5, 5, 2, 5}[i%6]
				}
			} else if t.lines[len(t.lines)-1].who == "c" {
				unread = 1
			}
			ai := ""
			for _, l := range t.lines {
				if l.who == "a" {
					ai = "on"
				}
			}
			last := time.Now().Add(-time.Duration(t.ago) * time.Minute)
			var invite any
			if i%8 == 2 {
				invite = []int64{ask, cart}[i%2]
			}
			p := one("INSERT INTO web_people(company_id,chat_id,name,email,first_page,page,page_title,pages,came_from,lang,zone,device,browser,first_at,last_at,invite_id) VALUES($1,$2,$3,$4,$5,$5,$6,$7::text::jsonb,$8,'en-GB','Asia/Karachi',$9,$10,$11,$12,$13) RETURNING id", co, chat, t.name, t.email, "northwind.example.com"+t.page, t.title,
				webTrail(t.page, t.title, at), t.from, t.device, []string{"Chrome", "Safari", "Edge"}[i%3], at, last, invite)
			v := one(`INSERT INTO conversations(company_id,account_id,kind,peer_id,peer_name,status,unread,last_text,last_at,last_inbound_at,ai_state,ai_agent_id,created_at,rating,rated_at,closed_at,contact_id)
				SELECT $1,$2,'dm','Visitor '||$3::bigint,$4,$5,$6,$7,$8::timestamptz,$8,$9,CASE WHEN $9<>'' THEN (SELECT id FROM ai_agents WHERE company_id=$1 AND name='Noor' LIMIT 1) END,$10,$11::int,CASE WHEN $11::int IS NOT NULL THEN $8::timestamptz END,CASE WHEN $5='closed' THEN $8::timestamptz END,NULL RETURNING id`, co, web, p, t.name, status, unread, t.lines[len(t.lines)-1].text, last, ai, at, rating)
			run("UPDATE web_people SET conversation_id=$2 WHERE id=$1", p, v)
			for n, l := range t.lines {
				at = at.Add(time.Duration(25+(i*17+n*11)%80) * time.Second)
				switch l.who {
				case "c":
					run("INSERT INTO messages(company_id,conversation_id,direction,kind,body,external_id,created_at) VALUES($1,$2,'in','text',$3,$4,$5)", co, v, l.text, fmt.Sprintf("web-%d-demo%04d", p, n), at)
				case "a":
					run("INSERT INTO messages(company_id,conversation_id,direction,kind,body,status,ai,created_at) VALUES($1,$2,'out','text',$3,'read',true,$4)", co, v, l.text, at)
				default:
					run("INSERT INTO messages(company_id,conversation_id,direction,kind,body,status,user_id,created_at) VALUES($1,$2,'out','text',$3,'read',$4,$5)", co, v, l.text, team[i%len(team)], at)
				}
			}
			run("UPDATE web_people SET seen_message=coalesce((SELECT max(id) FROM messages WHERE conversation_id=$2),0) WHERE id=$1", p, v)
		}
		v := one(`INSERT INTO conversations(company_id,account_id,kind,peer_id,peer_name,contact_id,status,unread,last_text,last_at,last_inbound_at,created_at) SELECT $1,$2,'dm',phone_norm,name,id,'open',1,'Can you come after 5 in the evening?',now()-interval '14 minutes',now()-interval '14 minutes',now()-interval '1 day' FROM contacts WHERE company_id=$1 AND phone_norm<>'' ORDER BY id OFFSET 6 LIMIT 1 RETURNING id`, co, sms)
		run("INSERT INTO messages(company_id,conversation_id,direction,kind,body,status,created_at) VALUES($1,$2,'out','text','Northwind Living: your table arrives tomorrow. Reply here if the time does not suit you.','delivered',now()-interval '1 day'),($1,$2,'in','text','Can you come after 5 in the evening?','',now()-interval '14 minutes')", co, v)
		return
	})
}

func webTrail(page, title string, at time.Time) string {
	l := []M{{"page": "northwind.example.com" + page, "title": title, "at": at}}
	if page != "/" {
		l = append(l, M{"page": "northwind.example.com/", "title": "Northwind Living", "at": at.Add(-2 * time.Minute)})
	}
	b, _ := json.Marshal(l)
	return string(b)
}
