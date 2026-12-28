package api

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"

	"github.com/haroon218/call-b/internal/article"
	"github.com/haroon218/call-b/internal/db"
)

type demoArticle struct {
	Name, Slug, Summary, Word, Topic, Author, Tags, Body string
	Pic, Days, Pull                                      int // days since it went online, visits on a normal day
	State                                                string
}

var demoArticles = []demoArticle{
	{Name: "How high should a lamp hang over a dining table?", Slug: "lamp-over-dining-table", Word: "lamp over dining table", Topic: "light", Author: "sana-iqbal", Tags: "{lamps,dining room}", Pic: 1, Days: 88, Pull: 19, State: "live",
		Summary: "Between 60 and 75 cm above the table top. Here is how to find the right height for your room, and what to do when the ceiling is high.",
		Body: `<p>Hang the lamp so that its lower edge is 60 to 75 cm above the table top. At this height the light falls on the plates, and nobody looks into the bulb or bumps their head when they stand up.</p>
<div data-part="contents"></div>
<h2>Measure from the table, not from the ceiling</h2><p>Many guides give a distance from the ceiling. That only works for one room height. Put the chair where you usually sit, ask somebody to hold the lamp, and look across the table. You should see the person opposite you, not the lamp.</p><p>With a ceiling higher than three metres, add about 7 cm for every 30 cm of extra height. The lamp then looks as if it belongs to the room.</p>
<h2>How wide the lamp should be</h2><p>A single lamp looks right when it is between half and two thirds as wide as the table. Over a long table, two or three small lamps in a row spread the light better than one large one.</p>
<table><thead><tr><th>Table</th><th>One lamp</th><th>Several lamps</th></tr></thead><tbody><tr><td>120 cm, four people</td><td>50 to 60 cm wide</td><td>not needed</td></tr><tr><td>180 cm, six people</td><td>70 to 90 cm wide</td><td>two lamps of 30 cm</td></tr><tr><td>240 cm, eight people</td><td>one long lamp</td><td>three lamps of 30 cm</td></tr></tbody></table>
<h2>Which light suits a meal</h2><p>Choose warm light, about 2700 Kelvin on the box. Food looks better in it, and it is easier to stay at the table for another hour. A dimmer helps: bright for homework, soft for guests.</p><blockquote><p>Buy the bulb and the lamp on the same day. Most lamps that customers bring back only had the wrong bulb.</p></blockquote>
<div data-part="products" data-ids="LAMPS"></div>
<h2>Questions we hear often</h2><details><summary>What if the table moves?</summary><p>Use a cable with a hook in the ceiling. You can then hang the lamp over the new place without a new hole for the wires.</p></details><details><summary>Can the lamp hang lower than 60 cm?</summary><p>Yes, if it is small and does not dazzle. Sit down and look before the electrician makes it final.</p></details>`},
	{Name: "Seven ways to make a small living room feel bigger", Slug: "small-living-room", Word: "small living room ideas", Topic: "rooms", Author: "omar-farid", Tags: "{living room,small rooms}", Pic: 0, Days: 71, Pull: 27, State: "live",
		Summary: "Legs under the sofa, light in the corners and one large carpet: small changes that make a small room feel open.",
		Body: `<p>A small living room feels larger when you see more of the floor and more of the walls. You do not need less furniture for that, only furniture that lets the eye pass.</p>
<h2>1. Choose a sofa with legs</h2><p>When you see the floor go on under the sofa, the room looks deeper. A gap of 12 to 15 cm is enough, and it is easier to clean.</p>
<h2>2. Pull it away from the wall</h2><p>It sounds wrong, but a hand's width between sofa and wall makes the room look less full. The shadow behind it gives depth.</p>
<h2>3. One large carpet instead of two small ones</h2><p>Small carpets cut the floor into pieces. The front legs of all seats should stand on the same carpet.</p>
<h2>4. Light in the corners</h2><p>One lamp in the middle leaves the corners dark, and dark corners make a room end early. Put a floor lamp in the corner farthest from the door. <a href="/blog/BLOG/lamp-over-dining-table">Here is what to know about lamps over a table</a>.</p>
<h2>5. Hang the curtains high and wide</h2><p>Fix the rail close to the ceiling and let it reach 20 cm past the window on both sides. The window looks larger and lets in more light.</p>
<h2>6. A mirror across from the window</h2><p>It shows the view twice. A mirror across from a full shelf shows the shelf twice, so look first.</p>
<h2>7. Keep one wall quiet</h2><p>Choose one wall on which nothing hangs. The eye needs a place to rest.</p><div data-part="button" data-text="Look at small sofas" data-url="https://shop.example.com/sofas"></div>`},
	{Name: "Oil or wax? How to look after a wooden table", Slug: "oil-or-wax-wooden-table", Word: "oil or wax for wooden table", Topic: "care", Author: "sana-iqbal", Tags: "{wood,care}", Pic: 2, Days: 54, Pull: 14, State: "live",
		Summary: "Oil goes into the wood, wax lies on top. Which one your table needs, how often, and how to take away a ring from a glass.",
		Body: `<p>Oil goes into the wood and protects it from inside. Wax stays on the surface and feels softer, but hot cups leave marks on it. For a dining table that is used every day, take oil.</p>
<h2>Find out what is on your table now</h2><p>Put a drop of water on a place that nobody sees. If it stays round for ten minutes, the old layer still works. If the wood turns dark, it needs new oil.</p>
<h2>How to oil a table in one evening</h2><ol><li>Clean it with a damp cloth and let it dry for an hour.</li><li>Rub it with fine sandpaper, number 240, along the grain.</li><li>Wipe away the dust and put on a thin layer of oil with a cotton cloth.</li><li>Wait 20 minutes, then wipe away everything that did not go in.</li><li>Leave the table alone until the next morning.</li></ol><p>Spread the cloth out flat to dry before you throw it away. A ball of cloth with oil can catch fire by itself.</p>
<h2>How often it needs it</h2><p>A new table wants oil after three months, then once or twice a year. Look at the places where people sit: they get dry first.</p>
<h2>A ring from a glass</h2><p>White rings are in the wax. Rub them with a little oil and a soft cloth. Dark rings are in the wood, and only sandpaper and new oil help.</p>`},
	{Name: "Which mattress is right for you? A guide without marketing words", Slug: "which-mattress", Word: "which mattress is right for me", Topic: "rooms", Author: "omar-farid", Tags: "{bedroom,sleep}", Pic: 3, Days: 39, Pull: 22, State: "live",
		Summary: "Your weight and the way you sleep matter more than the number on the label. Three questions lead you to the right mattress.",
		Body: `<p>The right mattress keeps your back straight when you lie on your side. Your weight and the way you sleep decide which one does that, not the number of springs.</p>
<h2>How do you sleep?</h2><p>On your side, the shoulder has to sink in, so choose a softer one. On your back or your stomach, a firmer one keeps the hips from hanging down.</p>
<h2>How much do you weigh?</h2><p>Below 60 kg, a firm mattress feels like a board. Above 90 kg, a soft one gives way. Two people with very different weights sleep better on two mattresses in one frame.</p>
<h2>Do you get warm at night?</h2><p>Springs let air through, foam keeps the warmth. In a room without cooling, that makes the difference in June.</p>
<h2>Try it for ten minutes</h2><p>Lie down in the shop the way you sleep, not on your back with your shoes on. Take your own pillow. After ten minutes you feel the places that press.</p><div data-part="event" data-id="EVENT"></div>`},
	{Name: "Warm or cold light: what the numbers on the box mean", Slug: "warm-or-cold-light", Word: "warm or cold light", Topic: "light", Author: "sana-iqbal", Tags: "{lamps,bulbs}", Pic: 5, Days: 23, Pull: 11, State: "live",
		Summary: "Kelvin says how warm, lumen says how bright. With two numbers you buy the right bulb for every room.",
		Body: `<p>Two numbers matter when you buy a bulb. Kelvin says how warm the light looks: the lower, the warmer. Lumen says how bright it is.</p>
<h2>The right number for each room</h2><ul><li>Living room and bedroom: 2700 Kelvin</li><li>Kitchen and bathroom: 3000 to 4000 Kelvin</li><li>Desk: 4000 Kelvin</li></ul>
<h2>Forget about watts</h2><p>Watts say what a bulb uses, not what it gives. An old bulb of 60 watts gave about 800 lumen, and a new one does that with 8 watts.</p>
<h2>One room, one colour</h2><p>Mixed light makes a room look restless. Use the same Kelvin number for all lamps that you see at the same time. For the table, read <a href="/blog/BLOG/lamp-over-dining-table">how high a lamp should hang</a>.</p>`},
	{Name: "What a good sofa is made of", Slug: "what-a-good-sofa-is-made-of", Word: "how to choose a good sofa", Topic: "rooms", Author: "omar-farid", Tags: "{living room,sofas}", Pic: 4, Days: 6, Pull: 31, State: "live",
		Summary: "Lift one corner, sit on the edge, and ask about the frame. How to see in five minutes if a sofa will last.",
		Body: `<p>You can judge a sofa in five minutes. Lift one front corner by 15 cm: if the other front leg does not come up as well, the frame bends, and it will creak in a few years.</p>
<h2>The frame</h2><p>Dry hardwood lasts longest. Plywood is fine if it is thick. Ask how the corners are joined: screws and glue hold, staples alone do not.</p>
<h2>The seat</h2><p>Sit on the edge and stand up. The cushion should be flat again after a moment. Foam below 30 kg per cubic metre gets a hollow within two years.</p>
<h2>The fabric</h2><p>Ask for the number of rubs. For a family, 25,000 is a good start. If you have a cat, choose a tight weave without loops.</p>
<h2>What to ask before you pay</h2><p>How long is the guarantee on the frame? Can you buy the covers again? Does the sofa fit through your door? Bring the width of the door and of the stairs with you.</p>`},
	{Name: "A reading corner in half a square metre", Slug: "reading-corner", Word: "reading corner ideas", Topic: "rooms", Author: "sana-iqbal", Tags: "{small rooms,lamps}", Pic: 5, Days: -4, State: "planned",
		Summary: "One chair, one lamp, one place for a cup. How to find the right corner and what it needs.",
		Body:    `<p>A reading corner needs less space than you think: a chair, a lamp that shines over your shoulder, and a place to put a cup.</p><h2>Find the corner</h2><p>Look for the place where you sit down with your phone. That is where you already like to be. Daylight from the side is better than from the front.</p><h2>The lamp</h2><p>The light should come from behind, a little higher than your head, on the side of the hand with which you do not turn the pages.</p>`},
	{Name: "How to clean brass without scratches", Slug: "clean-brass", Word: "how to clean brass", Topic: "care", Author: "sana-iqbal", Tags: "{care,lamps}", Pic: 1, State: "draft",
		Summary: "", Body: `<p>Warm water, a drop of soap and a soft cloth are enough for most brass. Do this before you try anything stronger.</p><h2>If it has gone dark</h2><p>[Sana: please write here which polish we use in the workshop.]</p>`},
}

func seedBlog(ctx context.Context, d *db.DB, co int64) (err error) {
	run := func(q string, args ...any) {
		if err == nil {
			if _, err = d.Sys.Exec(ctx, q, args...); err != nil {
				err = fmt.Errorf("demo blog: %w", err)
			}
		}
	}
	run(`INSERT INTO blog_setup(company_id,code,title,intro,home_url,form_id,form_title,form_text,form_button) SELECT $1,'northwind','Good to know','Advice from our workshop and our showrooms: light, wood, sofas and small rooms.','https://shop.example.com',(SELECT id FROM web_forms WHERE company_id=$1 AND name='Newsletter'),'One good idea a month','New articles and pieces from the workshop, by email. No more than that.','Send me ideas'`, co)
	run(`INSERT INTO blog_authors(company_id,name,slug,role,about) VALUES($1,'Sana Iqbal','sana-iqbal','Lighting designer','Sana plans the light for our showrooms and helps customers at the workshop evenings.'),($1,'Omar Farid','omar-farid','Interior designer','Omar has measured more living rooms in Lahore than anybody else in the team, most of them small.')`, co)
	run(`INSERT INTO blog_topics(company_id,name,slug,about,position) VALUES($1,'Light','light','Which lamp, how high, how bright.',1),($1,'Rooms','rooms','Ideas for rooms as they are, not as they look in a catalogue.',2),($1,'Care','care','So that good things stay good.',3)`, co)
	rnd := rand.New(rand.NewPCG(8, 4))
	for _, a := range demoArticles {
		if err != nil {
			break
		}
		var lamps string
		var event int64
		if err = d.Sys.QueryRow(ctx, "SELECT coalesce((SELECT string_agg(id::text,',') FROM (SELECT id FROM shop_items WHERE company_id=$1 AND name ILIKE '%lamp%' AND NOT hidden ORDER BY id LIMIT 3) x),''),coalesce((SELECT id FROM mkt_events WHERE company_id=$1 AND state='open' ORDER BY starts_at DESC LIMIT 1),0)", co).Scan(&lamps, &event); err != nil {
			return err
		}
		text := strings.NewReplacer("LAMPS", lamps, "/BLOG/", "/northwind/", "EVENT", itoa(event)).Replace(a.Body)
		text = article.Clean(text)
		f := &blogText{Name: a.Name, Summary: a.Summary, Word: a.Word, Slug: a.Slug, Picture: fmt.Sprintf("/m/%064x", co*100+int64(a.Pic)+0x5e1d), Body: text}
		facts := article.Read(text)
		_, score := article.Check(&article.Page{Title: f.Name, Summary: f.Summary, Slug: f.Slug, Word: f.Word, Picture: f.Picture, Author: true, Topic: true, F: facts, Own: func(string) bool { return false }})
		var id int64
		if err = d.Sys.QueryRow(ctx, `INSERT INTO blog_posts(company_id,name,slug,summary,body,picture,word,topic_id,author_id,tags,state,live_at,publish_at,words,score,mailed_at,user_id,created_at,updated_at)
			SELECT $1,$2,$3,$4,$5,$6,$7,(SELECT id FROM blog_topics WHERE company_id=$1 AND slug=$8),(SELECT id FROM blog_authors WHERE company_id=$1 AND slug=$9),$10::text[],$11,CASE WHEN $11='live' THEN t END,CASE WHEN $11='planned' THEN t END,$13,$14,CASE WHEN $11='live' THEN now() END,(SELECT min(id) FROM users WHERE company_id=$1),least(now(),coalesce(t,now()))-interval '3 days',least(now(),coalesce(t,now()))
			FROM (SELECT (date_trunc('day',now() AT TIME ZONE timezone)-make_interval(days=>$12::int)+interval '9 hours') AT TIME ZONE timezone AS t FROM companies WHERE id=$1) x RETURNING id`,
			co, f.Name, f.Slug, f.Summary, f.Body, f.Picture, f.Word, a.Topic, a.Author, a.Tags, a.State, a.Days, facts.Words, score).Scan(&id); err != nil {
			return fmt.Errorf("demo blog: %w", err)
		}
		run("INSERT INTO blog_versions(company_id,post_id,name,summary,body,words) SELECT company_id,id,name,summary,body,words FROM blog_posts WHERE id=$1", id)
		// A search brings little at first and more from week to week; an email or a post brings many on one day.
		for day := a.Days; day >= 1 && a.State == "live"; day-- {
			age := float64(a.Days - day)
			grow := min(1, 0.15+age/45)
			for _, w := range []struct {
				way, source string
				share       float64
			}{{"search", "Google", 0.62 * grow}, {"search", "Bing", 0.05 * grow}, {"ai", "ChatGPT", 0.07 * grow}, {"social", "Facebook", 0.5 / (1 + age/2)}, {"social", "Instagram", 0.3 / (1 + age/2)}, {"email", "blog", 0.9 / (1 + age*2)}, {"direct", "", 0.09}, {"inside", "", 0.16 * grow}} {
				n := int(float64(a.Pull)*w.share*(0.6+rnd.Float64()*0.8) + rnd.Float64()*0.6)
				if n == 0 {
					continue
				}
				run("INSERT INTO blog_days(company_id,post_id,day,way,source,visits,reads) SELECT $1,$2,(now() AT TIME ZONE timezone)::date-$3::int,$4,$5,$6,$7 FROM companies WHERE id=$1", co, id, day, w.way, w.source, n, int(float64(n)*(0.3+rnd.Float64()*0.3)))
			}
		}
	}
	// Who left their name under an article.
	run(`WITH k AS (SELECT id,row_number() OVER (ORDER BY id DESC) AS i FROM contacts WHERE company_id=$1 AND email<>'' LIMIT 34),p AS (SELECT id,live_at,row_number() OVER (ORDER BY id) AS i FROM blog_posts WHERE company_id=$1 AND state='live')
		INSERT INTO blog_leads(company_id,post_id,contact_id,at) SELECT $1,p.id,k.id,now()-(now()-p.live_at)*((k.i*17%100)/100.0) FROM k JOIN p ON p.i=1+(k.i*k.i)%6`, co)
	run(`UPDATE blog_days d SET leads=x.n FROM (SELECT l.post_id,(l.at AT TIME ZONE c.timezone)::date AS day,count(*) AS n FROM blog_leads l JOIN companies c ON c.id=l.company_id WHERE c.id=$1 GROUP BY 1,2) x WHERE d.post_id=x.post_id AND d.day=x.day AND d.way='search' AND d.source='Google'`, co)
	run("UPDATE blog_posts p SET visits=x.v,reads=x.r,leads=x.l FROM (SELECT post_id,sum(visits) AS v,sum(reads) AS r,sum(leads) AS l FROM blog_days GROUP BY 1) x WHERE x.post_id=p.id AND p.company_id=$1", co)
	run("UPDATE blog_topics t SET main_id=(SELECT id FROM blog_posts WHERE company_id=$1 AND slug='lamp-over-dining-table') WHERE company_id=$1 AND slug='light'", co)
	run("INSERT INTO blog_moves(company_id,slug,post_id,used) SELECT $1,'dining-table-lamp-height',id,41 FROM blog_posts WHERE company_id=$1 AND slug='lamp-over-dining-table'", co)
	return
}
