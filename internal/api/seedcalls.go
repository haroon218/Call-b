package api

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

type demoTalk struct {
	topic, reason, summary, mood, result, good, better string
	steps                                              []M
	points                                             []float64 // of 10, 30, 30, 30
	why                                                [4]string
	at                                                 [4]int // the line that shows it
	hit                                                map[int]int
	l                                                  [][2]string // c or a, and what was said
}

// Words that the demo company looks for: 0 complaint, 1 cancel, 2 other shops, 3 thanks missing, 4 discount.
var demoTalks = []demoTalk{
	{"delivery time", "Wanted to know when the sofa arrives.", "The sofa from last week is packed and leaves the store tomorrow. {{agent}} promised a message with the exact time.", "happy", "solved", "You gave the customer a clear day right away instead of asking them to wait.", "Say the number of the order back, so that the customer knows you look at the right one.",
		[]M{{"text": "Send a message with the delivery time tomorrow morning", "who": "us"}}, []float64{10, 28, 30, 30}, [4]string{"The customer was greeted by name.", "Asked for the order and the address.", "Promised a message with the exact time.", "Calm and clear in the whole call."}, [4]int{0, 2, 6, 4}, nil,
		[][2]string{{"a", "Northwind Living, this is {{agent}}. Hello {{customer}}, how can I help you?"}, {"c", "Hello, I ordered a sofa last week and I would like to know when it comes."}, {"a", "Let me look. Is it the grey Harbor sofa to Gulberg?"}, {"c", "Yes, that is the one."}, {"a", "It is packed, and it leaves our store tomorrow morning. It should be with you in the afternoon."}, {"c", "Great. Can somebody call me before?"}, {"a", "I send you a message with the exact time tomorrow morning. Is there anything else?"}, {"c", "No, that is all. Thank you very much."}, {"a", "Thank you for calling. Have a nice day."}}},
	{"damaged table", "The dining table arrived with a scratch.", "The oak table came with a deep scratch and the customer was upset. {{agent}} said sorry and sends a new table on Thursday; the old one is picked up on the same day.", "unhappy", "open", "You said sorry first and offered a new table without a discussion.", "Let the customer finish before you explain. They had to start again twice.",
		[]M{{"text": "Send a new oak table on Thursday and pick up the old one", "who": "us"}, {"text": "Send two photos of the scratch", "who": "customer"}}, []float64{10, 25, 30, 20}, [4]string{"Greeted the customer by name.", "Asked where the scratch is, but not if anything else was damaged.", "A new table comes on Thursday.", "Friendly, but talked over the customer."}, [4]int{0, 2, 6, 4}, map[int]int{0: 1},
		[][2]string{{"a", "Northwind Living, {{agent}} speaking. Hello {{customer}}."}, {"c", "Hello. My table came today and it is broken. There is a big scratch on the top, this is a real problem."}, {"a", "I am very sorry about that. Where exactly is the scratch?"}, {"c", "Right in the middle. We have guests on Friday and I wanted to"}, {"a", "I understand. We can send you a new one."}, {"c", "I wanted to use it on Friday. When would the new one come?"}, {"a", "On Thursday, and the driver takes the old table back. Can you send us two photos?"}, {"c", "All right, I will send them. But please be on time."}, {"a", "We will. Thank you, and sorry again."}}},
	{"price of a sofa", "Asked for the price of the three seat sofa.", "Interested in the Oslo sofa, but has a lower offer from another shop. Asked for a better price; {{agent}} offered free delivery and writes an offer today.", "neutral", "open", "You asked how the room looks before you talked about the price.", "Ask what the other offer includes. That shows what the difference really is.",
		[]M{{"text": "Write an offer for the Oslo sofa with free delivery today", "who": "us"}}, []float64{10, 30, 24, 28}, [4]string{"Greeted by name.", "Asked about the room and the size.", "An offer comes today, but no day for the next talk was set.", "Friendly and to the point."}, [4]int{0, 2, 8, 6}, map[int]int{2: 5, 4: 7},
		[][2]string{{"a", "Hello {{customer}}, this is {{agent}} from Northwind Living."}, {"c", "Hi, what does the Oslo sofa with three seats cost?"}, {"a", "It costs one hundred and forty five thousand rupees. How large is the room it is for?"}, {"c", "About five by four metres."}, {"a", "Then the three seats fit well, and there is still space for a chair."}, {"c", "Another shop has one that looks the same for less."}, {"a", "Ours is solid wood, and you have a guarantee of five years."}, {"c", "Can you give me a discount?"}, {"a", "I can offer free delivery, and I write you an offer today. Would that help?"}, {"c", "Yes, please send it. Thank you."}}},
	{"cancel an order", "Wanted to cancel the curtains.", "The customer wanted to cancel the curtains because delivery takes too long. {{agent}} cancelled the order and did not offer another way.", "unhappy", "unsolved", "You were quick and did not make it hard for the customer.", "Ask for the reason before you cancel. Curtains in another colour were in stock.",
		[]M{}, []float64{0, 5, 0, 15}, [4]string{"No name and no greeting.", "Did not ask why.", "No other way was offered.", "Polite, but short."}, [4]int{0, 2, 4, 4}, map[int]int{1: 1, 3: 0},
		[][2]string{{"a", "Northwind."}, {"c", "I want to cancel my order. The curtains take three weeks, that is too long."}, {"a", "What is the number of the order?"}, {"c", "One zero four two."}, {"a", "Okay, it is cancelled."}, {"c", "That is all?"}, {"a", "Yes, you get a message."}, {"c", "Fine. Goodbye."}}},
	{"showroom hours", "Asked when the showroom is open.", "Wanted to know if the showroom is open on Sunday. It is, from twelve to six. The customer comes with the family to look at beds.", "happy", "solved", "You asked what the customer wants to see and told the colleagues in the showroom.", "Offer a fixed time. People with an appointment buy more often.",
		[]M{{"text": "Visit the showroom on Sunday", "who": "customer"}}, []float64{10, 30, 20, 30}, [4]string{"Greeted by name.", "Asked what the customer wants to see.", "The visit was agreed without a time.", "Warm and helpful."}, [4]int{0, 4, 6, 6}, nil,
		[][2]string{{"a", "Northwind Living, {{agent}} speaking. Hello {{customer}}, how are you?"}, {"c", "Fine, thank you. Is the showroom open on Sunday?"}, {"a", "Yes, from twelve to six in the evening."}, {"c", "Good, then we come with the family."}, {"a", "What would you like to see? Then I tell my colleagues."}, {"c", "Beds, and maybe a wardrobe."}, {"a", "Wonderful, they will show you everything. Parking is behind the house."}, {"c", "Thank you, see you on Sunday."}, {"a", "Thank you. See you then."}}},
	{"refund", "Waits for the money of a returned chair.", "Returned a task chair two weeks ago and has not got the money. {{agent}} found that the store never checked the return and asks accounting to pay today.", "unhappy", "open", "You found the real reason instead of asking the customer to wait longer.", "Give a day by which the money is there. The customer asked twice.",
		[]M{{"text": "Ask accounting to pay back the task chair today", "who": "us"}, {"text": "Call the customer when the money is sent", "who": "us"}}, []float64{10, 30, 15, 25}, [4]string{"Greeted by name.", "Asked when and how the chair was sent back.", "No day was given for the money.", "Stayed calm."}, [4]int{0, 2, 6, 4}, map[int]int{0: 5},
		[][2]string{{"a", "Hello {{customer}}, this is {{agent}} from Northwind Living."}, {"c", "I sent a chair back two weeks ago, and I still have no money."}, {"a", "I am sorry. Do you know on which day the driver took it?"}, {"c", "On the second, in the morning."}, {"a", "I see it here. The store has not checked it yet, so nobody told accounting."}, {"c", "That is not acceptable. When do I get my money?"}, {"a", "I ask them to pay it today, and I call you when it is sent."}, {"c", "I hope so."}, {"a", "Thank you for your patience."}}},
}

// seedCallTexts gives the demo company calls that were written down and scored.
func seedCallTexts(ctx context.Context, d *db.DB, co int64) error {
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) (ferr error) {
		run := func(sql string, a ...any) {
			if ferr == nil {
				_, ferr = tx.Exec(ctx, sql, a...)
			}
		}
		ins := func(sql string, a ...any) (id int64) {
			if ferr == nil {
				ferr = tx.QueryRow(ctx, sql+" RETURNING id", a...).Scan(&id)
			}
			return
		}
		list := func(sql string, a ...any) (l []M) {
			rows, err := tx.Query(ctx, sql, a...)
			if err != nil {
				ferr = err
				return
			}
			for rows.Next() {
				m, _ := pgx.RowToMap(rows)
				l = append(l, m)
			}
			if err = rows.Err(); err != nil {
				ferr = err
			}
			return
		}
		var admin int64
		if err := tx.QueryRow(ctx, "SELECT min(u.id) FROM users u JOIN roles r ON r.id=u.role_id WHERE u.company_id=$1 AND 'settings.edit'=ANY(r.permissions)", co).Scan(&admin); err != nil {
			return err
		}
		fillCallTexts(run, ins, list, co, admin)
		return
	})
}

func fillCallTexts(run func(string, ...any), ins func(string, ...any) int64, list func(string, ...any) []M, co, admin int64) {
	words := []int64{}
	for i, w := range []struct {
		name, mode, side, tag string
		w                     []string
	}{{"Complaint", "said", "customer", "complaint", []string{"not acceptable", "a real problem", "broken", "complaint"}}, {"Wants to cancel", "said", "customer", "", []string{"cancel", "cancel my order", "send it back"}}, {"Another shop", "said", "customer", "", []string{"another shop", "cheaper", "other shop"}},
		{"No greeting", "missing", "agent", "", []string{"hello", "good morning", "good evening", "welcome"}}, {"Asks for a discount", "said", "customer", "", []string{"discount", "best price", "special price"}}} {
		people := []int64{}
		if i == 0 {
			people = append(people, admin)
		}
		words = append(words, ins("INSERT INTO call_words(company_id,name,words,mode,side,tag,people) VALUES($1,$2,$3,$4,$5,$6,$7)", co, w.name, w.w, w.mode, w.side, w.tag, people))
	}
	crit := []M{{"label": "Greeted the customer by name", "max": 10, "help": "Says the name of the company and the name of the customer in the first two sentences.", "fatal": false}, {"label": "Asked what they need", "max": 30, "help": "At least one open question before an answer or a price.", "fatal": false},
		{"label": "Offered a next step", "max": 30, "help": "Says what happens next and on which day.", "fatal": false}, {"label": "Friendly and clear", "max": 30, "help": "Lets the customer finish and does not use inside words.", "fatal": false}}
	run("UPDATE qa_forms SET criteria=$2,auto=true,people=$3 WHERE company_id=$1", co, crit, []int64{admin})
	run("INSERT INTO call_text_setup(company_id,enabled,about) VALUES($1,false,'Northwind Living sells furniture online and in two showrooms. Harbor and Oslo are sofas, Arc is a floor lamp.')", co)
	for i, c := range list(`SELECT c.id,c.agent_id,c.queue_id,c.connected_at,c.talk_seconds,coalesce(k.name,'') AS customer,u.name AS agent FROM calls c JOIN users u ON u.id=c.agent_id LEFT JOIN contacts k ON k.id=c.contact_id WHERE c.company_id=$1 AND c.result='answered' AND c.talk_seconds>40 AND c.connected_at IS NOT NULL ORDER BY c.started_at`, co) {
		if i%4 == 3 {
			continue
		}
		agent, _ := c["agent_id"].(int64)
		n := []int{0, 1, 2, 4, 0, 5, 2, 4, 3, 0, 4, 1, 2, 0}[(i*5+int(agent)*3)%14]
		if agent%3 == 0 && n == 3 { // somebody is better than the others
			n = 4
		}
		t := demoTalks[n]
		talk, _ := c["talk_seconds"].(int32)
		at, _ := c["connected_at"].(time.Time)
		say := strings.NewReplacer("{{agent}}", strings.Fields(fmt.Sprint(c["agent"]))[0], "{{customer}}", strings.Fields(fmt.Sprint(c["customer"], " there"))[0])
		length := 0
		for _, x := range t.l {
			length += len(x[1]) + 12
		}
		var ids []int64
		var body []string
		ms, sum := 600, [2]int{}
		quiet := 0
		for k, x := range t.l {
			long := int(float64(len(x[1])) / float64(length) * float64(talk) * 1000 * 0.86)
			who, user, side := "customer", any(nil), 0
			if x[0] == "a" {
				who, user, side = "agent", agent, 1
			}
			line := say.Replace(x[1])
			ids = append(ids, ins("INSERT INTO call_lines(company_id,call_id,who,user_id,at,at_ms,ms,body) VALUES($1,$2,$3,$4,$5,$6,$7,$8)", co, c["id"], who, user, at.Add(time.Duration(ms)*time.Millisecond), ms, long, line))
			body, sum[side] = append(body, line), sum[side]+long
			gap := int(float64(talk) * 1000 * 0.012 * float64(1+(k*7+i)%3))
			if gap > 1500 {
				quiet += gap
			}
			ms += long + gap
		}
		run(`INSERT INTO call_texts(company_id,call_id,state,heard,at,done_at,user_id,queue_id,seconds,customer_ms,agent_ms,quiet_ms,longest_ms,cuts,summary,topic,reason,result,mood,next_steps,good,better,body) VALUES($1,$2,'done',true,$3,$3::timestamptz+interval '1 minute',$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)`,
			co, c["id"], at.Add(time.Duration(talk)*time.Second), agent, c["queue_id"], talk, sum[0], sum[1], quiet, min(quiet, int(talk)*36), []int{0, 2, 1, 0, 0, 1}[n], say.Replace(t.summary), t.topic, t.reason, t.result, t.mood, t.steps, t.good, t.better, strings.Join(body, "\n"))
		for w, line := range t.hit {
			var of any = ids[line]
			if w == 3 {
				of = nil
			}
			run("INSERT INTO call_hits(company_id,call_id,word_id,n,line_id,at) VALUES($1,$2,$3,$4,$5,$6)", co, c["id"], words[w], map[bool]int{true: 0, false: 1}[w == 3], of, at)
		}
		if t.hit != nil {
			if _, ok := t.hit[0]; ok {
				run("UPDATE calls SET tags=array_append(tags,'complaint') WHERE id=$1", c["id"])
			}
		}
		points, proof, score := M{}, M{}, 0.0
		for q, p := range t.points {
			if d := float64((i*3+q*5+int(agent))%4) - 2; p > 4 {
				p = math.Max(0, math.Min(p+2*d, []float64{10, 30, 30, 30}[q]))
			}
			points[strconv.Itoa(q)] = p
			proof[strconv.Itoa(q)] = M{"why": t.why[q], "line": ids[t.at[q]]}
			score += p
		}
		state, by, final, note := "open", any(nil), score, ""
		var own any = points
		if i%6 == 0 {
			state, by = "done", admin
			if i%12 == 0 && score < 95 {
				p := M{}
				for k, v := range points {
					p[k] = v
				}
				p["2"] = math.Min(30, points["2"].(float64)+5)
				own, final = p, score-points["2"].(float64)+p["2"].(float64)
			}
		} else if n == 5 && i%5 == 2 {
			state, note = "disputed", "I did give a day: I said that they pay it today."
		}
		run(`INSERT INTO qa_reviews(company_id,call_id,form_id,agent_id,reviewer_id,scores,score,comment,created_at,criteria,by_ai,state,evidence,ai_scores,ai_score,dispute,disputed_at) SELECT $1,$2,min(id),$3,$4,$5,$6,$7,$8,$9,true,$10,$11,$12,$13,$14,CASE WHEN $14<>'' THEN now()-interval '3 hours' END FROM qa_forms WHERE company_id=$1`,
			co, c["id"], agent, by, own, final, t.good+" "+t.better, at.Add(time.Duration(talk+60)*time.Second), crit, state, proof, points, score, note)
	}
	run(`INSERT INTO call_lines(company_id,call_id,who,at,ms,body) SELECT a.company_id,a.call_id,CASE x.who WHEN 'ai' THEN 'ai' ELSE 'customer' END,x.at,x.ms,x.text FROM ai_call_lines x JOIN ai_calls a ON a.id=x.ai_call_id WHERE a.company_id=$1 AND x.who IN ('caller','ai') ORDER BY x.id`, co)
	run(`INSERT INTO call_texts(company_id,call_id,state,heard,at,done_at,seconds,summary,topic,mood,body) SELECT a.company_id,a.call_id,'done',true,a.ended_at,a.ended_at,a.seconds,a.summary,a.topic,a.mood,(SELECT string_agg(l.body,E'\n' ORDER BY l.id) FROM call_lines l WHERE l.call_id=a.call_id) FROM ai_calls a WHERE a.company_id=$1 AND a.ended_at IS NOT NULL ON CONFLICT DO NOTHING`, co)
}
