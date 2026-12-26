package api

import (
	"context"
	"encoding/json"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/secure"
)

// seedSurveys adds surveys with the answers of some months, reviews of products and mentions.
func seedSurveys(ctx context.Context, d *db.DB, co int64) error {
	run := func(sql string, args ...any) error {
		_, err := d.Sys.Exec(ctx, sql, args...)
		return err
	}
	js := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	add := func(name, kind, question, after, way string, wait int, extra string, qs ...surveyItem) (n int64, err error) {
		err = d.Sys.QueryRow(ctx, `INSERT INTO surveys(company_id,name,code,kind,question,after,way,wait_hours,since,questions,thanks,thanks_bad,make_task,tell_id,link_text,link_url,rest_days) VALUES($1,$2,$3,$4,$5,$6,$7,$8,now()-interval '120 days',$9,'Your opinion helps us to get better.',
			'We are sorry. Somebody of us will call you.',$4<>'review',(SELECT min(id) FROM users WHERE company_id=$1),CASE WHEN $4='review' THEN 'Tell others on Google too' ELSE '' END,$10,90) RETURNING id`, co, name, secure.Token(8), kind, question, after, way, wait, js(qs), extra).Scan(&n)
		return
	}
	order, err := add("After the order arrived", "recommend", "", "delivered", "email", 48, "", surveyItem{"q1", "text", "What do you like most about us?", false, nil, "good"}, surveyItem{"q2", "text", "What would make it better?", false, nil, "mid"}, surveyItem{"q3", "text", "What went wrong, and how can we put it right?", false, nil, "bad"},
		surveyItem{"q4", "many", "What was important when you chose us?", false, []string{"The price", "The quality", "A friend told me", "Fast delivery", "The advice"}, ""})
	if err != nil {
		return err
	}
	help, err := add("After help with a ticket", "happy", "How happy are you with our help?", "ticket", "email", 1, "", surveyItem{"q1", "yes", "Was your problem solved?", true, nil, ""}, surveyItem{"q2", "text", "Do you want to tell us more?", false, nil, ""})
	if err != nil {
		return err
	}
	_, err = add("Reviews of what they bought", "review", "", "delivered", "email", 168, "https://www.google.com/maps")
	if err != nil {
		return err
	}
	good := []string{"The people in the shop took their time.", "Good wood, honest price.", "Delivered on the day they said.", "They helped me to find the right size.", "Everything fits together.", "Very friendly on WhatsApp.", "The sofa is even nicer than in the pictures."}
	mid := []string{"Delivery took a week longer than I hoped.", "More colours would be nice.", "Nice, but the instructions are hard to read.", "I had to ask twice for the invoice."}
	bad := []string{"A leg was scratched and nobody called me back.", "Two days late, and no word about it.", "One screw was missing."}
	for i := range 74 {
		score := []int{10, 9, 8, 10, 7, 9, 4, 10, 9, 8, 10, 6, 9, 10, 3, 9, 7, 10}[(i*7+i/9)%18]
		if i > 40 && i%5 == 0 { // it was worse in earlier weeks
			score = 5
		}
		mood := moodOf("recommend", score)
		text := map[string]string{"good": good[i%len(good)], "mid": mid[i%len(mid)], "bad": bad[i%len(bad)]}[mood]
		if i%3 == 1 {
			text = ""
		}
		ans := M{"q4": [][]string{{"The quality"}, {"The price", "Fast delivery"}, {"A friend told me"}, {"The quality", "The advice"}}[i%4]}
		if text != "" {
			ans[map[string]string{"good": "q1", "mid": "q2", "bad": "q3"}[mood]] = text
		}
		if err = run(`INSERT INTO survey_answers(company_id,survey_id,contact_id,code,source,user_id,state,sent_at,opened_at,done_at,complete,told,score,mood,answers,words,created_at,handled_at,handled_by)
			SELECT $1,$2,(SELECT id FROM contacts WHERE company_id=$1 ORDER BY id OFFSET $3::int%(SELECT count(*) FROM contacts WHERE company_id=$1) LIMIT 1),$4,'itself',(SELECT id FROM users WHERE company_id=$1 AND role_id=(SELECT id FROM roles WHERE company_id=$1 AND name='Agent' LIMIT 1) ORDER BY id OFFSET $3::int%3 LIMIT 1),'sent',t,t+interval '3 hours',t+interval '3 hours',true,true,$5,$6,$7,$8,t,
			CASE WHEN $6='bad' AND $3::int>14 THEN t+interval '1 day' END,CASE WHEN $6='bad' AND $3::int>14 THEN (SELECT min(id) FROM users WHERE company_id=$1) END FROM (SELECT now()-make_interval(hours=>10+$3::int*28) AS t) x`, co, order, i, secure.Token(12), score, mood, js(ans), text); err != nil {
			return err
		}
	}
	for i := range 96 { // asked and silent
		if err = run("INSERT INTO survey_answers(company_id,survey_id,contact_id,code,source,state,sent_at,opened_at,created_at) SELECT $1,$2,(SELECT id FROM contacts WHERE company_id=$1 ORDER BY id DESC OFFSET $3::int%20 LIMIT 1),$4,'itself','sent',t,CASE WHEN $3::int%3=0 THEN t+interval '1 hour' END,t FROM (SELECT now()-make_interval(hours=>7+$3::int*21) AS t) x", co, order, i, secure.Token(12)); err != nil {
			return err
		}
	}
	for i := range 28 {
		score := []int{5, 4, 5, 5, 3, 5, 2, 4, 5}[i%9]
		text := ""
		if i%4 == 0 {
			text = "Quick and friendly."
		} else if score < 3 {
			text = "I had to explain the same thing three times."
		}
		if err = run(`INSERT INTO survey_answers(company_id,survey_id,contact_id,code,source,user_id,state,sent_at,opened_at,done_at,complete,told,score,mood,answers,words,created_at)
			SELECT $1,$2,(SELECT id FROM contacts WHERE company_id=$1 ORDER BY id OFFSET ($3::int*3)%20 LIMIT 1),$4,'itself',(SELECT id FROM users WHERE company_id=$1 AND role_id=(SELECT id FROM roles WHERE company_id=$1 AND name='Agent' LIMIT 1) ORDER BY id OFFSET $3::int%3 LIMIT 1),'sent',t,t,t,true,true,$5,$6,$7,$8,t FROM (SELECT now()-make_interval(hours=>5+$3::int*61) AS t) x`,
			co, help, i, secure.Token(12), score, moodOf("happy", score), js(M{"q1": score > 2, "q2": text}), text); err != nil {
			return err
		}
	}
	type rev struct {
		code, name  string
		stars, days int
		text, reply string
		status      string
	}
	for i, r := range []rev{
		{"NW-102", "Sara M.", 5, 1, "We have had it for a month now. Firm, easy to clean, and it looks great next to the oak table.", "", "waiting"},
		{"NW-103", "Usman R.", 2, 2, "The table is beautiful, but one leg arrived scratched. I wrote twice and still wait for an answer.", "", "waiting"},
		{"", "Hina A.", 5, 3, "Friendly people. They kept the lamp for me until I could collect it.", "", "shown"},
		{"NW-100", "Bilal K.", 5, 6, "Warm light, solid base. Assembly took ten minutes.", "Thank you, Bilal. Enjoy your evenings with it.", "shown"},
		{"NW-104", "Ayesha S.", 4, 9, "Comfortable chairs. I would like a darker colour as well.", "A walnut version comes in spring.", "shown"},
		{"NW-101", "", 3, 13, "Nice fabric, a little smaller than I thought.", "", "shown"},
		{"NW-102", "Imran Q.", 4, 17, "Good sofa. The delivery came later than planned.", "", "shown"},
		{"NW-103", "Zainab F.", 5, 24, "Six of us eat at it every day. Not a mark on it.", "", "shown"},
		{"NW-105", "Omar L.", 5, 31, "", "", "shown"},
		{"NW-100", "", 1, 35, "Buy cheap lamps at my shop, follow the link in my profile!", "", "hidden"},
		{"NW-102", "Nadia H.", 5, 41, "The colour is exactly as in the picture.", "", "shown"},
	} {
		if err = run(`INSERT INTO reviews(company_id,item_id,product,ref,contact_id,name,stars,text,status,why,bought,reply,replied_at,replied_by,at) SELECT $1,i.id,coalesce(i.name,''),coalesce(i.external_id,''),(SELECT id FROM contacts WHERE company_id=$1 ORDER BY id OFFSET $3::int LIMIT 1),$4,$5,$6,$7,CASE WHEN $7='hidden' THEN 'Advertising or not real' ELSE '' END,$2<>'',
			$8,CASE WHEN $8<>'' THEN now()-make_interval(days=>$9::int-1) END,CASE WHEN $8<>'' THEN (SELECT min(id) FROM users WHERE company_id=$1) END,now()-make_interval(days=>$9::int,hours=>$3::int) FROM (SELECT 1) x LEFT JOIN shop_items i ON i.company_id=$1 AND i.external_id=$2 LIMIT 1`, co, r.code, i, r.name, r.stars, r.text, r.status, r.reply, r.days); err != nil {
			return err
		}
	}
	if err = run(`INSERT INTO reviews(company_id,account_id,name,stars,text,status,source,external_id,at) SELECT $1,id,'Kashif Mehmood',5,'I recommend them. Good quality and they answer quickly.','shown','facebook','seed-1',now()-interval '8 days' FROM meta_accounts WHERE company_id=$1 AND channel='facebook'`, co); err != nil {
		return err
	}
	for i, m := range []struct {
		channel, kind, name, text string
		item                      string
		likes, comments           int
		state, reply              string
	}{
		{"instagram", "tag", "homeideas.lhr", "Our reading corner is finally ready. Lamp by @northwind.living", "NW-100", 412, 23, "open", ""},
		{"instagram", "comment", "sana.home", "@northwind.living do you have this table in walnut too?", "NW-103", 3, 0, "open", ""},
		{"facebook", "post", "Karachi Home Lovers", "Has anybody bought a sofa from Northwind? How long did the delivery take?", "", 18, 31, "open", ""},
		{"instagram", "post", "studio.miral", "Two weeks of work, one bright living room. Sofa: @northwind.living", "NW-102", 1204, 58, "done", "What a room! Thank you for choosing us."},
	} {
		if err = run(`INSERT INTO mentions(company_id,account_id,kind,media_id,comment_id,name,text,image,link,likes,comments,state,reply,replied_at,replied_by,at) SELECT $1,a.id,$3,'seed'||$4::int,CASE WHEN $3='comment' THEN 'c'||$4::int ELSE '' END,$5,$6,coalesce((SELECT image FROM shop_items WHERE company_id=$1 AND external_id=$7),''),'https://www.instagram.com/',$8,$9,$10,$11,
			CASE WHEN $11<>'' THEN now()-interval '2 days' END,CASE WHEN $11<>'' THEN (SELECT min(id) FROM users WHERE company_id=$1) END,now()-make_interval(hours=>4+$4::int*22) FROM meta_accounts a WHERE a.company_id=$1 AND a.channel=$2`, co, m.channel, m.kind, i, m.name, m.text, m.item, m.likes, m.comments, m.state, m.reply); err != nil {
			return err
		}
	}
	return run("UPDATE meta_accounts SET tags_at=now() WHERE company_id=$1", co)
}
