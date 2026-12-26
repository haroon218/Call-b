package api

import (
	"encoding/json"
	"fmt"
)

// seedMails gives the demo products pictures and prices from before, rewrites the finished email with products and pictures, counts its clicks,
// adds the second send to those who did not open, an email that is chosen for each person, and two designs.
func seedMails(run func(string, ...any), ins func(string, ...any) int64, co, admin int64) {
	js := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	pic := func(n int) string { return fmt.Sprintf("/m/%064x", co*100+int64(n)+0x5e1d) }
	for name, x := range map[string]struct{ pic, old int }{"Arc floor lamp": {1, 24000}, "Cushion pair": {4, 0}, "Harbor sofa, 3 seats": {0, 169000}, "Dining table, 6 seats": {2, 112000}, "Dining chair": {6, 0}, "Bedside table": {7, 0}} {
		run("UPDATE shop_items SET image=$3,old_price=nullif($4::int,0),url='https://northwind.example.com/p/'||trim(both '-' from regexp_replace(lower(name),'[^a-z0-9]+','-','g')) WHERE company_id=$1 AND name=$2", co, name, pic(x.pic), x.old)
	}
	const shop = "https://northwind.example.com"
	social := block{Type: "links", Cols: []blockCol{{Title: "Instagram", URL: "https://instagram.com/northwind.example"}, {Title: "Facebook", URL: "https://facebook.com/northwind.example"}}}
	autumn := M{"subject": "{{first_name | or Hello}}, the autumn collection is here", "preview": "Warm light, solid oak and 15% off this week", "subject_again": "Did you see the new lamps?", "blocks": []block{
		{Type: "image", Text: "A dining room in warm light", URL: pic(6), Link: shop + "/autumn"},
		{Type: "heading", Text: "Warm light for long evenings"},
		{Type: "text", Text: "Hello {{first_name | or there}},\n\nour autumn collection is in the showroom and online. This week every lamp is **15% cheaper**."},
		{Type: "button", Text: "See the collection", URL: shop + "/autumn"},
		{Type: "products", From: "cheaper", Count: 2, Wide: 2, Text: "See it"},
		{Type: "text", Text: "**Do you need help with your room?** Bring a photo to our showroom, or just answer this email.", Tint: true},
		{Type: "button", Text: "Find the showroom", URL: shop + "/showroom", Align: "center"}, social}}
	run("UPDATE outreach SET content=$2,best_hour=true,again_days=3,again_at=finished_at+interval '3 days' WHERE company_id=$1 AND name='Autumn collection'", co, js(autumn))
	run("DELETE FROM outreach_links WHERE outreach_id IN (SELECT id FROM outreach WHERE company_id=$1 AND name='Autumn collection')", co)
	// each person clicked in one or two places: most on the first button, some on a product
	for i, l := range []struct {
		place, url string
		every, of  int
	}{{"0", shop + "/autumn", 5, 0}, {"3", shop + "/autumn", 2, 0}, {"4", shop + "/p/arc-floor-lamp", 3, 1}, {"4", shop + "/p/harbor-sofa-3-seats", 6, 2}, {"6", shop + "/showroom", 7, 3}, {"7", "https://instagram.com/northwind.example", 11, 4}} {
		id := ins("INSERT INTO outreach_links(company_id,outreach_id,n,url,place) SELECT $1,id,$2,$3,$4 FROM outreach WHERE company_id=$1 AND name='Autumn collection'", co, i+1, l.url, l.place)
		run("INSERT INTO outreach_clicks(company_id,link_id,person_id,at) SELECT $1,$2,p.id,p.clicked_at FROM outreach_people p JOIN outreach_links l ON l.id=$2 WHERE p.outreach_id=l.outreach_id AND p.clicked_at IS NOT NULL AND abs(hashtext(p.contact_id::text||'c'))%$3::int=$4::int%$3::int", co, id, l.every, l.of)
		run("UPDATE outreach_links l SET people=x.n,clicks=x.n+x.n/3 FROM (SELECT count(*) AS n FROM outreach_clicks WHERE link_id=$1) x WHERE l.id=$1", id)
	}
	again := ins("INSERT INTO outreach(company_id,name,channel,status,everyone,content,send_at,started_at,finished_at,created_by,again_of) SELECT company_id,'Autumn collection, once more',channel,'finished',true,content||'{\"subject\":\"Did you see the new lamps?\",\"subject_again\":\"\"}',finished_at+interval '3 days',finished_at+interval '3 days',finished_at+interval '3 days 2 hours',created_by,id FROM outreach WHERE company_id=$1 AND name='Autumn collection'", co)
	run(`INSERT INTO outreach_people(company_id,outreach_id,contact_id,address,name,status,sent_at,opened_at,clicked_at)
		SELECT p.company_id,$1,p.contact_id,p.address,p.name,'delivered',p.sent_at+interval '3 days',CASE WHEN p.contact_id%4=0 THEN p.sent_at+interval '3 days 5 hours' END,CASE WHEN p.contact_id%8=0 THEN p.sent_at+interval '3 days 5 hours 2 minutes' END
		FROM outreach_people p JOIN outreach o ON o.id=$1 AND o.again_of=p.outreach_id WHERE p.sent_at IS NOT NULL AND p.opened_at IS NULL AND p.status<>'failed'`, again)
	run("INSERT INTO outreach(company_id,name,channel,status,everyone,content,best_hour,created_by) VALUES($1,'Chosen for you','email','draft',true,$2,true,$3)", co, js(M{"subject": "{{first_name | or Hello}}, still thinking about it?", "preview": "What you looked at, and a few things like it", "blocks": []block{
		{Type: "heading", Text: "You looked at these"}, {Type: "products", From: "looked", Count: 2, Wide: 2, Text: "See it"}, {Type: "heading", Text: "You may like these too"}, {Type: "products", From: "like", Count: 2, Wide: 2}, social}}), admin)
	for name, c := range map[string]M{
		"Letter of the month": {"subject": "News from Northwind Living", "style": mailStyle{Logo: "center", Font: "serif", Back: "#efe9e1", Accent: "#8a4b2a"}, "blocks": []block{{Type: "image", Text: "A quiet corner to read", URL: pic(5)}, {Type: "heading", Text: "A quiet corner to read", Align: "center"}, {Type: "text", Text: "Hello {{first_name | or there}},\n\nthis month we show how one lamp and one chair make a room.", Align: "center"},
			{Type: "columns", Cols: []blockCol{{Image: pic(1), Title: "The lamp", Text: "Warm light from 190 cm", Word: "Read more", URL: shop + "/ideas/lamp"}, {Image: pic(6), Title: "The chair", Text: "Solid ash and a woven seat", Word: "Read more", URL: shop + "/ideas/chair"}}}, social}},
		"Sale": {"subject": "These cost less now", "style": mailStyle{Logo: "center"}, "blocks": []block{{Type: "heading", Text: "These cost less now", Align: "center"}, {Type: "products", From: "cheaper", Count: 4, Wide: 2, Text: "Take it"}, {Type: "button", Text: "See the whole sale", URL: shop + "/sale", Align: "center"}, social}},
	} {
		run("INSERT INTO mail_designs(company_id,name,content,created_by) VALUES($1,$2,$3,$4)", co, name, js(c), admin)
	}
}
