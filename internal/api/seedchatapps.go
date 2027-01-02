package api

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/secure"
)

// seedChatApps adds a Telegram bot, a LINE account, a Viber bot and an own channel with conversations of four weeks, and a campaign by Telegram. All people in it are made up.
func seedChatApps(ctx context.Context, box *secure.Box, d *db.DB, co int64) error {
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) (err error) {
		one := func(q string, args ...any) (id int64) {
			if err == nil {
				if err = tx.QueryRow(ctx, q, args...).Scan(&id); err != nil {
					err = fmt.Errorf("chat apps: %w", err)
				}
			}
			return
		}
		run := func(q string, args ...any) {
			if err == nil {
				if _, err = tx.Exec(ctx, q, args...); err != nil {
					err = fmt.Errorf("chat apps: %w", err)
				}
			}
		}
		token := box.Seal("7000000001:AAEdemoDemoDemoDemoDemoDemoDemoDemo_") // only the stand-in of the tests knows it
		tg := one("INSERT INTO meta_accounts(company_id,channel,name,external_id,token_enc,app_secret_enc,info,info_at,menu,rating_on) VALUES($1,'telegram','Northwind bot','7000000001',$2,$3,'{\"username\":\"northwind_living_bot\",\"display_name\":\"Northwind Living\"}',now(),$4::text::jsonb,true) RETURNING id", co, token, box.Seal(secure.Hex(32)),
			`{"starters":[{"q":"Where is my order?","a":""},{"q":"Show me new pieces","a":""},{"q":"Talk to a person","a":""}],"items":[{"title":"Showrooms","url":"https://northwind.example.com/showrooms","a":""}]}`)
		bot := one("INSERT INTO chat_apps(company_id,account_id,kind,name,token_enc,username,about,greeting,ask_phone,state,checked_at,seen_at) VALUES($1,$2,'telegram','Northwind bot',$3,'northwind_living_bot','Furniture for people who stay at home gladly.','Ask about furniture, delivery or your order. We answer every day from 9 to 9.','may','on',now(),now()-interval '4 minutes') RETURNING id", co, tg, token)
		line := one("INSERT INTO meta_accounts(company_id,channel,name,external_id) VALUES($1,'own','Northwind app','own-demo') RETURNING id", co)
		app := one("INSERT INTO chat_apps(company_id,account_id,kind,name,state,checked_at,seen_at) VALUES($1,$2,'own','Northwind app','on',now(),now()-interval '31 minutes') RETURNING id", co, line)
		if err != nil {
			return err
		}
		rows, e := tx.Query(ctx, "SELECT id FROM users WHERE company_id=$1 ORDER BY id LIMIT 5", co)
		if e != nil {
			return e
		}
		team, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		type msg struct{ who, text string } // c the customer, a the AI, t the team
		now := [][]msg{
			{{"c", "Hello, is the walnut table still available?"}, {"t", "Hello! Yes, two are left in the Lahore showroom."}, {"c", "Can you keep one for me until Saturday?"}},
			{{"c", "Started the chat"}, {"t", "Hello! How can we help you?"}, {"c", "I want to change the address of my order"}},
			{{"c", "How much is delivery to Faisalabad?"}, {"a", "Delivery to Faisalabad is 1,500 rupees, and free from 50,000 rupees."}, {"c", "Thank you"}},
		}
		asks := []string{"When does my order arrive?", "Do you have this sofa in grey?", "Can I pay by card on delivery?", "Is the showroom open on Sunday?", "I want to return a lamp", "Do you make beds in my size?"}
		answers := []string{"It leaves our warehouse today and arrives in two days.", "Yes, light grey and dark grey are both in stock.", "Yes, our driver brings a card terminal.", "Yes, from 12 to 9 in the evening.", "Of course. We collect it at your door within 14 days.", "Yes, tell us the size and we send you a price today."}
		names := []string{"Adeel Farooq", "Mehwish Raza", "Taha Siddiqui", "Komal Javed", "Waqas Anwar", "Iqra Malik", "Junaid Khalid", "Sobia Nasir", "Rehan Butt", "Anum Tariq"}
		for i := range 64 {
			account, where, lines := tg, bot, []msg{{"c", asks[i%6]}}
			if i%5 == 4 {
				account, where = line, app
			}
			ago, status, unread := 400+i*590+(i%7)*53, "closed", 0
			if i < len(now) {
				account, where, lines, ago, status = tg, bot, now[i], []int{4, 26, 75}[i], "open"
				if i < 2 {
					unread = 1
				}
			} else if i%11 != 7 {
				lines = append(lines, msg{map[bool]string{true: "a", false: "t"}[i%5 < 2], answers[i%6]}, msg{"c", "Great, thank you!"})
			}
			ai := ""
			for _, l := range lines {
				if l.who == "a" {
					ai = "on"
				}
			}
			var rating any
			if status == "closed" && i%4 == 1 {
				rating = []int{5, 5, 4, 5, 3}[i%5]
			}
			last := time.Now().Add(-time.Duration(ago) * time.Minute)
			at, name := last.Add(-time.Duration(len(lines)*2)*time.Minute), names[i%10]
			peer := fmt.Sprint(880000000 + i)
			if account == line {
				peer = fmt.Sprintf("app-user-%d", 4100+i)
			}
			v := one(`INSERT INTO conversations(company_id,account_id,kind,peer_id,peer_name,status,unread,last_text,last_at,last_inbound_at,ai_state,ai_agent_id,created_at,rating,rated_at,closed_at,contact_id)
				SELECT $1,$2,'dm',$3,$4,$5,$6,$7,$8::timestamptz,$8,$9,CASE WHEN $9<>'' THEN (SELECT id FROM ai_agents WHERE company_id=$1 AND name='Noor' LIMIT 1) END,$10,$11::int,CASE WHEN $11::int IS NOT NULL THEN $8::timestamptz END,CASE WHEN $5='closed' THEN $8::timestamptz END,
					CASE WHEN $12 THEN (SELECT id FROM contacts WHERE company_id=$1 AND phone_norm<>'' ORDER BY id OFFSET $13 LIMIT 1) END RETURNING id`, co, account, peer, name, status, unread, lines[len(lines)-1].text, last, ai, at, rating, i%3 == 0, 12+i/3)
			run(`INSERT INTO chat_app_people(company_id,app_id,conversation_id,user_id,username,name,lang,phone,proved,asked_at,offers,gone_at,first_at,last_at)
				SELECT $1,$2,$3,$4,$5,$6,'en',coalesce(k.phone_norm,''),k.id IS NOT NULL,CASE WHEN k.id IS NOT NULL THEN $7::timestamptz END,$8,CASE WHEN $9 THEN $10::timestamptz END,$7,$10 FROM conversations v LEFT JOIN contacts k ON k.id=v.contact_id WHERE v.id=$3`, co, where, v, peer, map[bool]string{true: fmt.Sprintf("demo_person_%d", i)}[account == tg && i%2 == 0], name, at, i%13 != 5, i%17 == 9, last)
			for n, l := range lines {
				ext, when := fmt.Sprintf("demo-app-%d-%d", i, n), at.Add(time.Duration(n*2)*time.Minute)
				if account == tg {
					ext = fmt.Sprintf("tg-%d-%s-%d", tg, peer, n+1)
				}
				dir, by := "out", any(nil)
				if l.who == "c" {
					dir = "in"
				} else if l.who == "t" {
					by = team[i%len(team)]
				}
				run("INSERT INTO messages(company_id,conversation_id,direction,kind,body,external_id,status,ai,user_id,created_at) VALUES($1,$2,$3,'text',$4,$5,CASE WHEN $3='out' THEN 'sent' ELSE '' END,$6,$7,$8)", co, v, dir, l.text, ext, l.who == "a", by, when)
			}
		}
		// LINE and Viber: customers abroad and overseas families. They come after the others, so the numbers above stay as they are.
		abroad := []struct {
			channel, name, ext, user, token, secret string
			most, used                              int
			people                                  []string
		}{
			{"line", "Northwind Japan", "U6e6f727468776e6400000000000000aa", "@northwind", "line-ok-demo", "3c6e0b8a9c15224a8228b9a98ca1531d", 5000, 1312, []string{"Aiko Tanaka", "Haruto Sato", "Yui Nakamura", "Somchai P.", "Ren Ito"}},
			{"viber", "Northwind Manila", "pa:7000000000000001", "northwindliving", "viber-ok-demo", "", 0, 0, []string{"Maria Santos", "Jose Reyes", "Angela Cruz", "Nikos Papas", "Liza Ramos"}},
		}
		words := [][]msg{
			{{"c", "Hi, do you ship to my country?"}, {"t", "Hello! Yes, in ten to fourteen days. Which city is it?"}, {"c", "Here is my address, can you check the price?"}},
			{{"c", "Is the oak lamp still on offer?"}, {"a", "Yes, the oak lamp is 20% less until Sunday."}, {"c", "Great, I will order it"}},
			{{"c", "My parcel says delivered but I have nothing"}, {"t", "We are sorry. We ask the courier now and write to you today."}},
			{{"c", "What is the return time of furniture?"}, {"a", "You can send furniture back within 14 days."}, {"c", "Thank you"}},
		}
		for a, x := range abroad {
			secret := ""
			if x.secret != "" {
				secret = box.Seal(x.secret)
			}
			info, _ := json.Marshal(M{"username": x.user, "display_name": x.name})
			account := one("INSERT INTO meta_accounts(company_id,channel,name,external_id,token_enc,app_secret_enc,info,info_at) VALUES($1,$2,$3,$4,$5,$6,$7::text::jsonb,now()) RETURNING id", co, x.channel, x.name, x.ext, box.Seal(x.token), box.Seal(secure.Hex(32)), string(info))
			where := one("INSERT INTO chat_apps(company_id,account_id,kind,name,token_enc,secret_enc,username,most,used,state,checked_at,seen_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,'on',now(),now()-interval '18 minutes') RETURNING id", co, account, x.channel, x.name, box.Seal(x.token), secret, x.user, x.most, x.used)
			for i := range 13 {
				lines, status, ago := words[(i+a)%4], "closed", 2000+i*2300+a*700
				if i == 0 {
					status, ago = "open", 18+a*40
				}
				last := time.Now().Add(-time.Duration(ago) * time.Minute)
				at, peer := last.Add(-time.Duration(len(lines)*3)*time.Minute), fmt.Sprintf("U%032x", 7700+i)
				if x.channel == "viber" {
					peer = fmt.Sprintf("demoViberPerson%02d==", i)
				}
				ai := ""
				if lines[1].who == "a" {
					ai = "on"
				}
				v := one(`INSERT INTO conversations(company_id,account_id,kind,peer_id,peer_name,status,unread,last_text,last_at,last_inbound_at,ai_state,ai_agent_id,created_at,closed_at)
					SELECT $1,$2,'dm',$3,$4,$5,CASE WHEN $5='open' THEN 1 ELSE 0 END,$6,$7::timestamptz,$7,$8,CASE WHEN $8<>'' THEN (SELECT id FROM ai_agents WHERE company_id=$1 AND name='Noor' LIMIT 1) END,$9,CASE WHEN $5='closed' THEN $7::timestamptz END RETURNING id`, co, account, peer, x.people[i%5], status, lines[len(lines)-1].text, last, ai, at)
				run("INSERT INTO chat_app_people(company_id,app_id,conversation_id,user_id,name,lang,offers,first_at,last_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)", co, where, v, peer, x.people[i%5], []string{"ja", "en"}[a], i%6 != 4, at, last)
				for n, l := range lines {
					dir, by := "out", any(nil)
					if l.who == "c" {
						dir = "in"
					} else if l.who == "t" {
						by = team[i%len(team)]
					}
					run("INSERT INTO messages(company_id,conversation_id,direction,kind,body,external_id,status,ai,user_id,created_at) VALUES($1,$2,$3,'text',$4,$5,CASE WHEN $3='out' THEN $6 ELSE '' END,$7,$8,$9)", co, v, dir, l.text, fmt.Sprintf("%s-demo-%d-%d", x.channel, i, n), []string{"sent", "read"}[a], l.who == "a", by, at.Add(time.Duration(n*3)*time.Minute))
				}
			}
		}
		camp := func(name, status string, c M, days int) int64 {
			b, _ := json.Marshal(c)
			return one(`INSERT INTO outreach(company_id,name,channel,status,everyone,content,send_at,started_at,finished_at,created_at,created_by) SELECT $1,$2,'telegram',$3,true,$4::text::jsonb,at,at,at+interval '3 minutes',coalesce(at,now()),(SELECT min(id) FROM users WHERE company_id=$1) FROM (SELECT CASE WHEN $3='finished' THEN now()-make_interval(days=>$5) END AS at) x RETURNING id`, co, name, status, string(b), days)
		}
		sent := camp("Reading corner", "finished", M{"text": "Hello {{first_name}}, our reading corner is here: armchair, lamp and side table together for 20% less until Sunday.", "button": "See the corner", "url": "https://northwind.example.com/reading-corner"}, 5)
		camp("Ramadan hours", "draft", M{"text": "Hello {{first_name}}, during Ramadan our showrooms are open from 11 to 5 and again from 8 to midnight.", "button": "Find a showroom", "url": "https://northwind.example.com/showrooms"}, 0)
		run(`INSERT INTO outreach_people(company_id,outreach_id,contact_id,address,name,status,sent_at,clicked_at,replied_at,error) SELECT p.company_id,$2::bigint,v.contact_id,p.id::text,p.name,CASE WHEN p.gone_at IS NULL THEN 'delivered' ELSE 'failed' END,at,CASE WHEN p.id%5 IN (1,2) AND p.gone_at IS NULL THEN at+interval '14 minutes' END,CASE WHEN p.id%9=3 AND p.gone_at IS NULL THEN at+interval '40 minutes' END,CASE WHEN p.gone_at IS NULL THEN '' ELSE 'This person gets no messages from the bot any more.' END
			FROM chat_app_people p JOIN conversations v ON v.id=p.conversation_id,(SELECT now()-interval '5 days' AS at) x WHERE p.company_id=$1 AND p.app_id=$3 AND p.offers ON CONFLICT DO NOTHING`, co, sent, bot)
		run("INSERT INTO outreach_links(company_id,outreach_id,n,url,place,clicks,people) SELECT $1,$2::bigint,1,'https://northwind.example.com/reading-corner','button',count(*)+4,count(*) FROM outreach_people WHERE outreach_id=$2 AND clicked_at IS NOT NULL", co, sent)
		return
	})
}
