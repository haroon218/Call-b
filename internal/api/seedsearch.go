package api

import (
	"context"
	"fmt"
	"strings"

	"github.com/haroon218/call-b/internal/db"
)

// seedSearch gives the example company numbers of Google search, pages with their state, readers from AI companies, and two checks of its website.
func seedSearch(ctx context.Context, d *db.DB, co int64, public string) (err error) {
	run := func(sql string, args ...any) {
		if err == nil {
			if _, err = d.Sys.Exec(ctx, sql, args...); err != nil {
				err = fmt.Errorf("demo search: %w (%s)", err, cutRunes(sql, 70))
			}
		}
	}
	var code string
	var user, site int64
	if err = d.Sys.QueryRow(ctx, "SELECT code,(SELECT min(id) FROM users WHERE company_id=$1) FROM blog_setup WHERE company_id=$1", co).Scan(&code, &user); err != nil {
		return
	}
	blog := public + "/blog/" + code
	run("INSERT INTO seo_setup(company_id,site_url,every,most,warn_ids) VALUES($1,'https://www.northwind.test/','week',200,ARRAY[$2::bigint])", co, user)
	if err != nil {
		return
	}
	if err = d.Sys.QueryRow(ctx, `INSERT INTO seo_sites(company_id,url,level,enabled,synced_to,back_to,unsure_from,synced_at,pairs_at,maps) VALUES($1,$2||'/','siteOwner',true,current_date-1,current_date-100,current_date-2,now()-interval '2 hours',now()-interval '2 hours',
		jsonb_build_array(jsonb_build_object('url',$2||'/sitemap.xml','sent_at',now()-interval '86 days','read_at',now()-interval '9 hours','pending',false,'warnings',0,'errors',0,'pages',12))) RETURNING id`, co, blog).Scan(&site); err != nil {
		return
	}
	// word, article, how often it is shown on a normal day, place, people who click in percent (0 = as usual), how the number changes over the time in percent
	words := [][]any{
		{"lamp over dining table", "lamp-over-dining-table", 46, 3.1, 0, 60}, {"how high to hang a lamp over a table", "lamp-over-dining-table", 31, 2.4, 0, 45}, {"dining table lamp height", "lamp-over-dining-table", 28, 5.2, 0, 30}, {"pendant light height", "lamp-over-dining-table", 64, 11.6, 0, 80},
		{"lamp height in cm", "lamp-over-dining-table", 12, 4.4, 0, 10}, {"two lamps over long table", "lamp-over-dining-table", 9, 2.9, 0, 0}, {"small living room ideas", "small-living-room", 92, 7.8, 0, 70}, {"make a small room look bigger", "small-living-room", 55, 4.3, 0, 35}, {"sofa for small living room", "small-living-room", 33, 9.4, 0, 20},
		{"living room lahore flat", "small-living-room", 8, 1.7, 0, 0}, {"mirror in small room", "small-living-room", 21, 6.1, 0, -20}, {"tiny living room", "small-living-room", 41, 14.2, 0, 60}, {"oil or wax for wooden table", "oil-or-wax-wooden-table", 27, 2.2, 0, 15}, {"wood oil table", "oil-or-wax-wooden-table", 38, 6.8, 0, -45},
		{"how often to oil a wooden table", "oil-or-wax-wooden-table", 14, 3.6, 0, -30}, {"remove water ring from wood", "oil-or-wax-wooden-table", 47, 8.7, 0, 25}, {"wax wooden furniture", "oil-or-wax-wooden-table", 19, 12.9, 0, 0}, {"which mattress is right for me", "which-mattress", 36, 5.2, 0, 40}, {"mattress for back pain", "which-mattress", 88, 16.3, 0, 50},
		{"soft or firm mattress", "which-mattress", 42, 5.0, 0.9, 30}, {"mattress size pakistan", "which-mattress", 17, 3.3, 0, 20}, {"side sleeper mattress", "which-mattress", 29, 9.9, 0, 0}, {"warm or cold light", "warm-or-cold-light", 34, 5.8, 0, 90}, {"2700 or 4000 kelvin", "warm-or-cold-light", 23, 4.1, 0, 85},
		{"light for kitchen kelvin", "warm-or-cold-light", 18, 10.4, 0, 60}, {"best light for reading", "warm-or-cold-light", 26, 13.1, 0, 0}, {"lamp for reading corner", "warm-or-cold-light", 24, 6.4, 0, 60},
		{"dining table lamp height", "warm-or-cold-light", 13, 12.5, 0, 0}, {"small living room ideas", "which-mattress", 24, 18.8, 0, 0}, {"northwind furniture", "", 15, 1.1, 0, 25}, {"northwind lahore", "", 9, 1.0, 0, 10}, {"furniture blog", "", 12, 21.5, 0, 0},
	}
	list := []string{}
	for _, w := range words {
		page := blog
		if w[1] != "" {
			page += "/" + w[1].(string)
		}
		list = append(list, fmt.Sprintf("('%s','%s',%v,%v::float8,%v::float8,%v)", w[0], page, w[2], w[3], w[4], w[5]))
	}
	run(`WITH w(word,page,seen,place,rate,grow) AS (VALUES `+strings.Join(list, ",")+`),
		n AS (SELECT g::date AS day,w.word,w.page,w.place+(abs(hashtext(w.word||g::date))%9-4)*w.place/40 AS place,w.rate,greatest(0,round(w.seen*(1+w.grow/100.0*((g::date-current_date)+50)/50.0)*CASE WHEN extract(isodow FROM g)>5 THEN 1.25 ELSE 1 END*(0.82+abs(hashtext(g::date||w.word))%37/100.0)*CASE WHEN g::date=current_date-1 THEN 0.4 ELSE 1 END))::int AS shown
			FROM w,generate_series(current_date-100,current_date-1,interval '1 day') g WHERE NOT EXISTS (SELECT 1 FROM blog_posts p WHERE p.company_id=$1::bigint AND w.page LIKE '%/'||p.slug AND p.live_at::date>g::date-3)),
		c AS (SELECT *,least(shown,round(shown*CASE WHEN rate>0 THEN rate/100 ELSE 0.34/power(place,1.18) END*(0.8+abs(hashtext(word||day||'c'))%41/100.0)))::int AS clicks FROM n WHERE shown>0),
		x AS (INSERT INTO seo_facts(company_id,site_id,kind,day,name,clicks,shown,place)
			SELECT $1::bigint,$2::bigint,'word',day,word,sum(clicks),sum(shown),sum(place*shown)/sum(shown) FROM c GROUP BY day,word
			UNION ALL SELECT $1::bigint,$2::bigint,'page',day,page,round(sum(clicks)*1.3),round(sum(shown)*1.45),sum(place*shown)/sum(shown)+0.6 FROM c GROUP BY day,page
			UNION ALL SELECT $1::bigint,$2::bigint,'day',day,'',round(sum(clicks)*1.3),round(sum(shown)*1.4),sum(place*shown)/sum(shown)+0.6 FROM c GROUP BY day
			UNION ALL SELECT $1::bigint,$2::bigint,'device',day,v.n,round(sum(clicks)*1.3*v.s),round(sum(shown)*1.4*v.s),sum(place*shown)/sum(shown)+v.p FROM c,(VALUES('MOBILE',0.71,0.3),('DESKTOP',0.26,1.4),('TABLET',0.03,0.8)) v(n,s,p) GROUP BY day,v.n,v.s,v.p
			UNION ALL SELECT $1::bigint,$2::bigint,'country',day,v.n,round(sum(clicks)*1.3*v.s),round(sum(shown)*1.4*v.s),sum(place*shown)/sum(shown)+v.p FROM c,(VALUES('pak',0.63,0),('are',0.12,1.1),('gbr',0.1,2.3),('usa',0.08,4.8),('ind',0.07,3.9)) v(n,s,p) GROUP BY day,v.n,v.s,v.p
			UNION ALL SELECT $1::bigint,$2::bigint,'aipage',day,page,round(sum(clicks)*0.05),round(sum(shown)*0.17*(1+(day-current_date+100)/90.0)),0 FROM c WHERE page LIKE '%-%' GROUP BY day,page
			UNION ALL SELECT $1::bigint,$2::bigint,'ai',day,'',round(sum(clicks)*0.05),round(sum(shown)*0.17*(1+(day-current_date+100)/90.0)),0 FROM c WHERE page LIKE '%-%' GROUP BY day)
		INSERT INTO seo_pairs(company_id,site_id,word,page,clicks,shown,place) SELECT $1::bigint,$2::bigint,word,page,sum(clicks),sum(shown),sum(place*shown)/sum(shown) FROM c WHERE day>current_date-29 GROUP BY word,page`, co, site)
	run("INSERT INTO seo_watch(company_id,site_id,word) SELECT $1,$2,x FROM unnest(ARRAY['small living room ideas','pendant light height','mattress for back pain','buy dining table lahore']) x", co, site)
	run(`INSERT INTO seo_index(company_id,site_id,url,state,reason,crawled_at,google_url,rich,rich_bad,since,checked_at) SELECT $1,$2,$3||'/'||slug,CASE WHEN slug LIKE 'what-a-good%' THEN 'out' ELSE 'in' END,CASE WHEN slug LIKE 'what-a-good%' THEN 'Crawled - currently not indexed' ELSE 'Submitted and indexed' END,
		now()-(id*7||' hours')::interval,CASE WHEN slug LIKE 'what-a-good%' THEN '' ELSE $3||'/'||slug END,CASE WHEN slug LIKE 'what-a-good%' THEN '{}' ELSE '{Breadcrumbs,Article}' END::text[],0,live_at+interval '4 days',now()-interval '1 day' FROM blog_posts WHERE company_id=$1 AND state='live'`, co, site, blog)
	run(`INSERT INTO seo_index(company_id,site_id,url,state,reason,crawled_at,google_url) VALUES($1,$2,$3,'in','Submitted and indexed',now()-interval '20 hours',$3),($1,$2,$3||'/topic/light','in','Submitted and indexed',now()-interval '6 days',$3||'/topic/light'),($1,$2,$3||'/topic/rooms','unknown','URL is unknown to Google',NULL,'')`, co, site, blog)
	run(`INSERT INTO seo_tells(company_id,url,at,state) SELECT $1,$2||'/'||slug,live_at,'done' FROM blog_posts WHERE company_id=$1 AND state='live' ORDER BY live_at`, co, blog)
	run(`INSERT INTO seo_bots(company_id,day,bot,visits,last_at) SELECT $1,g::date,b.n,1+abs(hashtext(b.n||g::date))%b.v,least(now(),g+interval '15 hours') FROM generate_series(current_date-60,current_date,interval '1 day') g,(VALUES('Googlebot',14),('bingbot',7),('OAI-SearchBot',5),('GPTBot',4),('ChatGPT-User',3),('ClaudeBot',3),('PerplexityBot',2),('Applebot',2)) b(n,v)
		WHERE b.v>4 OR abs(hashtext(g::date||b.n))%5<b.v`, co)

	// Two checks of the shop: the second one has a new mistake, and some of the old ones are gone.
	shop := "https://www.northwind.test"
	pages := [][]any{ // path, code, ms, KB, title, description, h1, words, deep, links in, in map, found
		{"/", 200, 310, 88, "Northwind: lamps, sofas and tables from Lahore", "Furniture and lamps for small and large homes, delivered in Pakistan within a week.", "Good things for your home", 420, 0, 21, true, true}, {"/lamps", 200, 280, 74, "Lamps", "Hanging lamps, table lamps and floor lamps.", "Lamps", 260, 1, 21, true, true}, {"/lamps/dhanak-hanging-lamp", 200, 340, 96, "Dhanak hanging lamp", "", "Dhanak hanging lamp", 180, 2, 6, true, true},
		{"/lamps/chiragh-table-lamp", 200, 330, 92, "Chiragh table lamp", "", "Chiragh table lamp", 164, 2, 5, true, true}, {"/lamps/minar-floor-lamp", 200, 350, 95, "Minar floor lamp", "A tall lamp with a linen shade, 160 cm.", "Minar floor lamp", 72, 2, 4, true, true}, {"/sofas", 200, 300, 79, "Sofas", "Sofas for two, three and more people.", "Sofas", 240, 1, 21, true, true},
		{"/sofas/ravi-sofa", 200, 2280, 3310, "Ravi sofa with three seats", "A calm sofa with a frame of beech wood.", "Ravi sofa", 310, 2, 7, true, true}, {"/sofas/chenab-corner-sofa", 200, 1890, 2980, "Chenab corner sofa", "A corner sofa for large rooms.", "Chenab corner sofa", 290, 2, 5, true, true}, {"/tables", 200, 290, 71, "Tables", "Dining tables and coffee tables of solid wood.", "Tables", 210, 1, 21, true, true},
		{"/tables/sheesham-dining-table", 200, 360, 101, "Sheesham dining table", "A table for six people, oiled by hand.", "Sheesham dining table", 330, 2, 6, true, true}, {"/sale", 200, 270, 66, "Sale", "", "", 95, 1, 21, true, true}, {"/delivery", 200, 220, 41, "Delivery and returns", "How we deliver, and how you send something back.", "Delivery and returns", 520, 1, 21, true, true},
		{"/about", 200, 230, 52, "About Northwind", "Who we are and where our workshop is.", "About us", 380, 1, 21, true, true}, {"/contact", 200, 210, 38, "Contact", "Our phone number, address and opening hours.", "Contact", 130, 1, 21, true, true}, {"/warranty-2024", 200, 240, 44, "Delivery and returns", "Our warranty of 2024.", "Warranty", 260, 99, 0, true, true},
		{"/cart", 200, 190, 33, "Cart", "", "Cart", 24, 1, 21, false, false}, {"/winter-sale", 404, 90, 9, "", "", "", 0, 2, 2, true, true}, {"/collections/old-lamps", 301, 70, 0, "", "", "", 0, 2, 3, false, true},
	}
	finds := func(n int) [][4]string { // kind, page, note, address
		f := [][4]string{{"map_bad", "/winter-sale", "404", ""}, {"slow", "/sofas/ravi-sofa", "2.3", ""}, {"slow", "/sofas/chenab-corner-sofa", "1.9", ""}, {"big", "/sofas/ravi-sofa", "3.2", ""}, {"big", "/sofas/chenab-corner-sofa", "2.9", ""}, {"no_about", "/lamps/dhanak-hanging-lamp", "", ""}, {"no_about", "/lamps/chiragh-table-lamp", "", ""}, {"no_about", "/sale", "", ""},
			{"no_h1", "/sale", "", ""}, {"thin", "/sale", "95", ""}, {"thin", "/lamps/minar-floor-lamp", "72", ""}, {"same_title", "/delivery", "Delivery and returns", "/warranty-2024"}, {"same_title", "/warranty-2024", "Delivery and returns", "/delivery"}, {"alone", "/warranty-2024", "", ""}, {"moved_link", "/lamps", "Older lamps", "/collections/old-lamps"},
			{"no_alt", "/lamps/dhanak-hanging-lamp", "3", ""}, {"no_alt", "/sofas/ravi-sofa", "5", ""}, {"hidden", "/cart", "", ""}, {"blocked", "", "", "/checkout"}}
		if n == 1 {
			return append(f, [4]string{"no_phone", "/contact", "", ""}, [4]string{"no_title", "/about", "", ""}, [4]string{"no_alt", "/about", "4", ""}, [4]string{"broken_out", "/about", "Our workshop", "https://workshop.example.test/tour"})
		}
		return append(f, [4]string{"broken", "/", "Winter sale", "/winter-sale"}, [4]string{"broken", "/sale", "See all of the winter sale", "/winter-sale"})
	}
	for n := 1; n <= 2 && err == nil; n++ {
		var id int64
		if err = d.Sys.QueryRow(ctx, "INSERT INTO seo_checks(company_id,url,most,state,pages,seen,score,at,done_at) SELECT $1,$2||'/',200,'done',$3,$3,$4,t,t+interval '48 seconds' FROM (SELECT now()-make_interval(days=>$5::int) AS t) a RETURNING id", co, shop, len(pages), []int{0, 45, 55}[n], (2-n)*7+1).Scan(&id); err != nil {
			return
		}
		many := map[string]int{}
		all := []checkFind{}
		for _, f := range finds(n) {
			many[f[1]]++
			if strings.HasPrefix(f[3], "/") {
				f[3] = shop + f[3]
			}
			all = append(all, checkFind{f[0], f[1], f[2], f[3]})
		}
		run("UPDATE seo_checks SET score=$2 WHERE id=$1", id, checkScore(all, len(pages)))
		for _, p := range pages {
			run("INSERT INTO seo_check_pages(company_id,check_id,url,code,ms,size,title,about,h1,words,deep,links_in,links_out,in_map,found,moved_to,problems) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,22,$13,$14,$15,$16)", co, id, shop+p[0].(string), p[1], p[2], p[3].(int)*1024, p[4], p[5], p[6], p[7], p[8], p[9], p[10], p[11], map[bool]string{true: shop + "/lamps"}[p[1] == 301], many[p[0].(string)])
		}
		for _, f := range all {
			run("INSERT INTO seo_check_finds(company_id,check_id,kind,page_id,note,url) SELECT $1,$2,$3,(SELECT id FROM seo_check_pages WHERE check_id=$2 AND url=$4 AND $5),$6,$7", co, id, f.Kind, shop+f.Page, f.Page != "", f.Note, f.URL)
		}
	}
	return
}
