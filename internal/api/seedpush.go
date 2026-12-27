package api

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// seedPush adds browsers that take notifications, what they got in the last weeks, and a campaign. Their addresses belong to nobody.
func seedPush(ctx context.Context, d *db.DB, co int64, test string) error {
	if test == "" {
		test = "https://demo.invalid"
	}
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) (err error) {
		run := func(q string, args ...any) {
			if err == nil {
				if _, err = tx.Exec(ctx, q, args...); err != nil {
					err = fmt.Errorf("notifications: %w", err)
				}
			}
		}
		ask, _ := json.Marshal(M{"goal": "push", "title": "Hear about new pieces first", "text": "One or two short notifications in a week, also when this page is closed.", "button": "Yes, tell me", "no": "Not now", "done_title": "Done", "done_text": "You hear from us."})
		run(`INSERT INTO push_people(company_id,site_id,visitor_id,contact_id,code,endpoint,p256dh,auth,page,device,browser,lang,status,created_at,last_at,ended_at)
			SELECT company_id,site_id,id,contact_id,md5('push'||id),$2||'/push/demo-'||md5(id::text),'BNcRdreALRFXTkOOUHK1EtK2wtaz5Ry4YfYCA_0QTpQtUbVlUls0VJXg7A8u-Ts1XbjhazAkj7I99e8QcYP7DkM','tBHItJI5svbpez7KI4CCXg',landing,CASE WHEN browser='Safari' THEN 'computer' ELSE device END,browser,lang,
				CASE id%17 WHEN 3 THEN 'off' WHEN 5 THEN 'gone' ELSE 'on' END,least(first_at+interval '2 minutes',now()),last_at,CASE WHEN id%17 IN (3,5) THEN now()-make_interval(hours=>(id%200)::int) END
			FROM visitors WHERE company_id=$1 AND id%5<2`, co, test)
		run(`INSERT INTO pushes(company_id,people_id,contact_id,source,code,title,text,url,until,status,created_at,sent_at,shown_at,clicked_at)
			SELECT company_id,id,contact_id,'welcome',md5('hello'||id),'Thank you!','From now on you hear from us here.','https://northwind.example.com/',created_at+interval '1 hour','shown',created_at,created_at,created_at+interval '1 second',CASE WHEN id%6=0 THEN created_at+interval '1 minute' END FROM push_people WHERE company_id=$1`, co)
		run(`INSERT INTO pushes(company_id,people_id,contact_id,source,code,title,text,url,topic,until,status,created_at,sent_at,shown_at,clicked_at)
			SELECT p.company_id,p.id,p.contact_id,'cart',md5('cart'||c.id),'Your cart is still here',c.items->0->>'name',c.url,'cart',c.left_at+interval '12 hours',CASE WHEN c.id%5=0 THEN 'sent' ELSE 'shown' END,c.left_at,c.left_at,CASE WHEN c.id%5<>0 THEN c.left_at+interval '2 seconds' END,CASE WHEN c.id%5 IN (1,2) THEN c.left_at+interval '9 minutes' END
			FROM carts c JOIN push_people p ON p.visitor_id=c.visitor_id WHERE c.company_id=$1 AND c.left_at IS NOT NULL`, co)
		run("UPDATE carts SET push_at=left_at WHERE company_id=$1 AND left_at IS NOT NULL", co)
		camp := func(name, status, title, text, link string, days int) (id int64) {
			if err == nil {
				c, _ := json.Marshal(M{"subject": title, "text": text, "url": link, "hours": 24})
				err = tx.QueryRow(ctx, `INSERT INTO outreach(company_id,name,channel,status,everyone,content,send_at,started_at,finished_at,created_at,created_by) SELECT $1,$2,'push',$3,true,$4::text::jsonb,at,at,at+interval '4 minutes',coalesce(at,now()),(SELECT min(id) FROM users WHERE company_id=$1) FROM (SELECT CASE WHEN $3='finished' THEN now()-make_interval(days=>$5) END AS at) x RETURNING id`, co, name, status, string(c), days).Scan(&id)
			}
			return
		}
		sent := camp("New lamps are here", "finished", "New lamps are here", "Brass, glass and linen. In the showroom from Sunday.", "https://northwind.example.com/lamps", 6)
		camp("Weekend in the showroom", "draft", "{{first_name | or Hello}}, coffee is on us", "Saturday and Sunday from 12 to 6, with 15% off every rug.", "https://northwind.example.com/showrooms", 0)
		run(`INSERT INTO outreach_people(company_id,outreach_id,contact_id,address,name,status,sent_at,opened_at,clicked_at) SELECT p.company_id,$2::bigint,p.contact_id,p.id::text,coalesce(k.name,'Visitor, '||p.browser||' on a '||p.device),CASE WHEN p.id%7=0 THEN 'sent' ELSE 'delivered' END,at,CASE WHEN p.id%7 IN (1,2) THEN at+interval '20 minutes' END,CASE WHEN p.id%7 IN (1,2) THEN at+interval '20 minutes' END
			FROM push_people p LEFT JOIN contacts k ON k.id=p.contact_id,(SELECT now()-interval '6 days' AS at) x WHERE p.company_id=$1 AND p.created_at<x.at ON CONFLICT DO NOTHING`, co, sent)
		run(`INSERT INTO pushes(company_id,people_id,contact_id,person_id,source,code,title,text,url,until,status,created_at,sent_at,shown_at,clicked_at) SELECT x.company_id,x.address::bigint,x.contact_id,x.id,'campaign',md5('camp'||x.id),'New lamps are here','Brass, glass and linen. In the showroom from Sunday.','https://northwind.example.com/lamps',x.sent_at+interval '1 day',CASE WHEN x.status='sent' THEN 'sent' ELSE 'shown' END,x.sent_at,x.sent_at,CASE WHEN x.status<>'sent' THEN x.sent_at+interval '3 seconds' END,x.clicked_at FROM outreach_people x WHERE x.outreach_id=$1`, sent)
		run(`WITH b AS (INSERT INTO site_boxes(company_id,site_id,name,kind,content,rules,position,enabled) SELECT company_id,id,'Notifications','corner',$2::text::jsonb,'{"after":20,"again":30}',9,true FROM sites WHERE company_id=$1 ORDER BY id LIMIT 1 RETURNING id,company_id) INSERT INTO site_box_days(company_id,box_id,day,version,shown,clicked,done,closed) SELECT b.company_id,b.id,current_date-n,1,30+(n*7)%11,4+n%3,3+n%3,14+(n*5)%7 FROM b,generate_series(0,27) n`, co, string(ask))
		return
	})
}
