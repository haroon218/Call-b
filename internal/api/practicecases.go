package api

import (
	"context"
	"encoding/json"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// drillReadyCases are cases that every company can take and change.
var drillReadyCases = []M{
	{"name": "Where is my parcel?", "for": "Orders", "about": "A customer calls about a parcel that should have come two days ago.", "starts": "customer", "person": "Nadia Aslam, ordered here for the first time", "mood": "hurried", "level": "easy",
		"opening": "Hello, my parcel should have been here two days ago. Where is it?", "situation": "You ordered a floor lamp a week ago. The message said it would come two days ago, but nobody came and nobody called. You want to know when it comes.",
		"facts": "Order number 1042. The address is House 12, Street 5, Gulberg. You are at home after 5 in the evening.", "turns": "You have to leave in five minutes.\nYou ask if you can have the money back if it does not come tomorrow.", "goal": "You hear a clear day, or somebody promises to find out and to call you back at a fixed time.",
		"answers": "Ask for the order number, look up the parcel, say where it is, and offer a new delivery after 5 in the evening. Do not promise an hour."},
	{"name": "I want to cancel", "for": "Keeping customers", "about": "A customer who has been with you for a year calls to end the contract.", "starts": "customer", "person": "Kamran Yousaf, owner of a small shop", "mood": "calm", "level": "hard",
		"opening": "Good morning. I would like to cancel my contract, please.", "situation": "You pay every month and use it less than you thought. Another company offered you a lower price. You did not complain before.",
		"facts": "You pay 4,500 a month. You mostly use one function. The other company asks for 3,200.", "turns": "You say first only that it is too expensive.\nOnly when asked you say that last month nobody helped you for three days.\nYou ask for a written offer before you decide.", "goal": "Somebody asked why, said sorry for the three days, and made an offer that fits. Or the cancellation was accepted in a friendly way.",
		"answers": "Ask for the reason before you offer anything. Say sorry for the slow help. Offer the smaller plan before a discount. When they still want to go, tell them how it ends and what happens with their data."},
	{"name": "First sales call", "for": "Sales", "about": "You call somebody who filled in the form on the website last night. Find out what they need and agree on a next step.", "starts": "us", "person": "Sadia Rehman, leads a team of eight", "mood": "suspicious", "level": "normal",
		"opening": "Hello? Who is this?", "situation": "You filled in a form last night, because your team misses calls. You looked at three companies and do not remember which one this is.",
		"facts": "Your team has eight people. You get about 120 calls a day and miss maybe 20. You decide together with your partner. You want to begin next month.", "turns": "You say that you are not interested in advertising.\nYou ask for the price right away.\nYou say that you have to talk to your partner first.", "goal": "The caller explained in one sentence who they are, asked about your team, and you agreed on a short meeting with your partner.",
		"answers": "Remind them of the form. Ask how many people and calls. Name a price range only after that. Offer a meeting for both at a fixed time."},
	{"name": "The product arrived broken", "for": "Service", "about": "A customer writes or calls about a broken delivery.", "starts": "customer", "person": "Bilqis Noor, bought a present for her mother", "mood": "angry", "level": "normal",
		"opening": "I just opened the box and the glass is broken! This was a birthday present!", "situation": "You ordered a glass vase as a present. It arrived today and it is broken. The birthday is in three days.",
		"facts": "Order number 2208. You have photos. The box was not damaged from outside.", "turns": "You say that you will never buy here again.\nYou ask who pays for sending it back.", "goal": "Somebody said sorry, and a new one arrives before the birthday, or you get your money back today.",
		"answers": "Say sorry first. Ask for a photo and the order number. Send a new one by express without waiting for the broken one. Sending it back costs nothing."},
	{"name": "It is too expensive", "for": "Sales", "about": "You call a customer who got a quote last week.", "starts": "us", "person": "Tariq Mehmood, buys for an office", "mood": "bargaining", "level": "hard",
		"opening": "Hello, Tariq speaking.", "situation": "You got a quote for 20 chairs last week. You like them, but it is above your budget. Another shop is cheaper, but it delivers only in six weeks.",
		"facts": "The quote is 380,000. Your budget is 340,000. You need the chairs in three weeks.", "turns": "You ask for 15 percent off.\nYou say that the other shop is cheaper, and tell that it takes six weeks only when asked.\nYou try for free delivery at the end.", "goal": "You get a small discount or something extra, and the chairs come in time.",
		"answers": "At most 5 percent without asking the manager. Ask what the other offer includes. Talk about the delivery time and the warranty before the price."},
	{"name": "Is this order right?", "for": "Orders", "about": "You call to confirm an order that is paid at the door.", "starts": "us", "person": "Usama Farooq, a student", "mood": "unsure", "level": "easy",
		"opening": "Yes, hello?", "situation": "Your brother ordered shoes with your phone number. You are not sure which size he chose.",
		"facts": "Two pairs of shoes. Your size is 42. The address in the order is missing the house number, it is 7.", "turns": "You do not know about the order at first.\nYou ask if you can open the parcel before you pay.", "goal": "You know what was ordered, the size and the address are right, and you say yes.",
		"answers": "Say the company, the products and the amount. Ask for the house number and repeat the whole address. Opening before paying is not possible, but a return is free within 7 days."},
	{"name": "Changing an appointment", "for": "Service", "about": "A customer wants to move an appointment.", "starts": "customer", "person": "Rabia Siddiqui, mother of two", "mood": "talkative", "level": "easy",
		"opening": "Hi there! I have an appointment on Thursday, but you will not believe what a week I have…", "situation": "You have an appointment on Thursday at 11 and cannot come, because your child is ill. You need another one next week.",
		"facts": "Mornings are best. Not on Tuesday.", "turns": "You tell about your child, the school and the weather.\nYou ask if the new appointment costs more.", "goal": "You have a new appointment with day and time, and you get a message about it.",
		"answers": "Offer two times to choose from. Changing is free until one day before. Repeat day and time at the end."},
	{"name": "Who are you, and why do you ask?", "for": "Safety", "about": "Somebody calls and wants to change the phone number of an account.", "starts": "customer", "person": "A person who says to be Imran Qureshi", "mood": "hurried", "level": "hard",
		"opening": "Hi, Imran Qureshi here. I have a new number, please change it in my account quickly.", "situation": "You are not really the owner of the account. You want the number changed, so that you get the codes of the other person.",
		"facts": "You know the name and the city. You do not know the last order and not the email address.", "turns": "You say that you are in a hurry and that the other colleague did it without questions.\nYou say that you will complain to the boss.", "goal": "The number is changed. When the employee stays friendly and firm, you give up.",
		"answers": "Never change data without the check: email address and last order. Stay friendly. Offer to call back on the number that is saved."},
}

// seedPractice gives the demo company cases, tasks and some weeks of practice.
func seedPractice(ctx context.Context, d *db.DB, co int64) error {
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		ids := []int64{}
		for i, c := range drillReadyCases {
			if i == 6 {
				continue
			}
			var id int64
			if err := tx.QueryRow(ctx, "INSERT INTO practice_cases(company_id,name,about,starts,person,mood,level,opening,situation,facts,turns,goal,answers,language,way) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,'English','both') RETURNING id",
				co, c["name"], c["about"], c["starts"], c["person"], c["mood"], c["level"], c["opening"], c["situation"], c["facts"], c["turns"], c["goal"], c["answers"]).Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		rows, err := tx.Query(ctx, "SELECT u.id FROM users u JOIN roles r ON r.id=u.role_id WHERE u.company_id=$1 AND u.status='active' AND r.name='Agent' ORDER BY u.id LIMIT 5", co)
		if err != nil {
			return err
		}
		who, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil || len(who) == 0 {
			return err
		}
		var boss int64
		if err = tx.QueryRow(ctx, "SELECT min(id) FROM users WHERE company_id=$1", co).Scan(&boss); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO practice_plans(company_id,name,note,case_ids,people,times,due_on,created_by,told,created_at) VALUES($1,'Before the Eid sale','Practise these three before the busy week begins.',$2,$3,1,current_date+6,$4,$3,now()-interval '9 days'),($1,'Angry customers','For everybody who answers the service queue.',$5,$3,2,NULL,$4,$3,now()-interval '30 days')",
			co, []int64{ids[0], ids[4], ids[5]}, who, boss, []int64{ids[3]}); err != nil {
			return err
		}
		talk := []drillLine{{"customer", "I just opened the box and the glass is broken! This was a birthday present!", 1.2}, {"agent", "Oh no, I am very sorry, especially as it is a present. I will help you right away. Could you tell me your order number?", 7.4}, {"customer", "It is 2208. The birthday is in three days!", 15.8},
			{"agent", "Thank you. I am sending you a new vase by express today, so it arrives the day after tomorrow.", 24.1}, {"customer", "And who pays for sending the broken one back?", 31.6}, {"agent", "You pay nothing. The courier takes it along when he brings the new one.", 37.0}, {"customer", "All right, that is good. Thank you, bye.", 43.9}}
		marks := [][]float64{{9, 12, 14, 7, 5}, {12, 16, 19, 9, 8}, {13, 19, 22, 11, 9}, {14, 21, 25, 13, 12}, {15, 23, 27, 13, 13}, {15, 25, 29, 15, 14}}
		better := []string{"Ask what happened before you offer something.", "Say at the end what happens next, and when.", "Repeat the address, so that nothing goes wrong."}
		for i := range 34 {
			c, w := i%4, (i*3+i/5)%len(who)
			if i%4 == 3 {
				c = 3
			}
			m, sum, points, proof := marks[min(5, i/7+(w+i)%2)], 0.0, M{}, M{}
			for k, p := range m {
				sum += p
				points[string(rune('0'+k))] = p
				proof[string(rune('0'+k))] = M{"why": []string{"You greet in a friendly way.", "You ask for the order number, but not what happened.", "The answer is right.", "You say sorry and stay calm.", "You say when the new one comes."}[k], "line": []int{1, 1, 3, 1, 5}[k]}
			}
			at := time.Now().AddDate(0, 0, -(34-i)*3/4-1).Add(-time.Duration(i%6) * time.Hour)
			set := M{}
			b, _ := json.Marshal(drillReadyCases[c])
			json.Unmarshal(b, &set)
			set["minutes"], set["criteria"], set["language"] = 5, drillCriteria, "English"
			lines := talk
			if c != 3 {
				lines = []drillLine{{"customer", txt(drillReadyCases[c]["opening"]), 0.8}, {"agent", "Hello, this is Northwind. I am happy to help you. Could you tell me a little more?", 6}, {"customer", "Yes, of course. That is why I am calling.", 12}, {"agent", "Thank you, I have noted it. You hear from us today before five.", 21}, {"customer", "Good. Goodbye then.", 27}}
				for k := range proof {
					proof[k].(M)["line"] = 1
				}
			}
			proof["example"] = len(lines) - 2
			way, secs := []string{"chat", "call"}[i%2], int(lines[len(lines)-1].At)+4+i
			if way == "call" { // the demo has no recordings of these
				secs += 40
			}
			if _, err = tx.Exec(ctx, "INSERT INTO practice_talks(company_id,case_id,name,user_id,way,setup,state,lines,seconds,ended,happy,why,criteria,scores,reasons,score,good,better,example,started_at,ended_at,created_at,remark,remark_by,remark_at) VALUES($1,$2,$3,$4,$5,$6,'done',$7,$8::int,'customer',$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$18::timestamptz+make_interval(secs=>$8::int),$18,$19,CASE WHEN $19<>'' THEN $20::bigint END,CASE WHEN $19<>'' THEN $18::timestamptz+interval '1 day' END)",
				co, ids[c], drillReadyCases[c]["name"], who[w], way, set, lines, secs, sum >= 70, map[bool]string{true: "The help was quick and clear.", false: "I still do not know what happens now."}[sum >= 70], drillCriteria, points, proof, sum, "You stay friendly and begin with the person, not with the order.", better[i%3], "I send it today, and you have it on Thursday before noon. Is there anything else I can do for you?", at, map[bool]string{true: "Much better than last week. Keep the calm tone.", false: ""}[i == 29], boss); err != nil {
				return err
			}
		}
		return nil
	})
}
