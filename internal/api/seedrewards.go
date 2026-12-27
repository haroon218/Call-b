package api

import (
	"context"

	"github.com/haroon218/call-b/internal/db"
)

// seedRewards adds a program for points with gifts, levels and friends. The points themselves come from the orders of the demo, with the first count.
func seedRewards(ctx context.Context, d *db.DB, co int64) error {
	for _, q := range []string{
		`INSERT INTO coupons(company_id,name,kind,prefix,worth,value,currency,min_amount,note,days,once,enabled) VALUES
			($1,'Points: 1,000 off','personal','THX','amount',1000,'PKR',10000,'',90,false,true),($1,'Points: free delivery','personal','DEL','shipping',0,'',0,'',90,false,true),($1,'For friends','personal','HI','percent',10,'',15000,'',30,true,true)`,
		`INSERT INTO reward_setup(company_id,enabled,name,intro,terms,per_amount,per_points,since,wait_days,blind_days,friend_on,friend_points,friend_coupon_id,friend_min,friend_words,hand_most)
			SELECT $1,true,'Home Club','Collect points with every order and get something back.','Points count 14 days after your order arrived, when it cannot come back any more. They stay for 12 months after your last order.',100,1,now()-interval '150 days',14,30,true,500,id,15000,'We bought our furniture here. With my link you get 10% off your first order:',300 FROM coupons WHERE company_id=$1 AND name='For friends' ORDER BY id DESC LIMIT 1`,
		`INSERT INTO reward_levels(company_id,name,starts,times,bonus,perks) VALUES($1,'Silver',0,1,0,''),($1,'Gold',100000,1.25,200,'Free delivery on every order'),($1,'Platinum',300000,1.5,500,'Free delivery, and new things a week before everybody else')`,
		`INSERT INTO reward_ways(company_id,act,points,at_most,since) VALUES($1,'join',100,1,now()-interval '150 days'),($1,'first',200,1,now()-interval '150 days'),($1,'birthday',250,1,now()),($1,'review',50,5,now()-interval '60 days'),($1,'survey',20,4,now()-interval '30 days')`,
		`INSERT INTO reward_gifts(company_id,name,note,points,coupon_id,by_hand,at_most) SELECT $1,x.name,x.note,x.points,(SELECT id FROM coupons WHERE company_id=$1 AND name=x.coupon ORDER BY id DESC LIMIT 1),x.coupon='',x.most FROM (VALUES
			('Free delivery','For one order',300,'Points: free delivery',0),('1,000 off','From an order of 10,000',500,'Points: 1,000 off',0),('A cushion of your choice','We put it into your next parcel',800,'',2)) x(name,note,points,coupon,most)`,
		`INSERT INTO reward_gifts(company_id,name,note,points,by_hand,level_id) SELECT $1,'An hour with our designer','In your home or on video',1500,true,id FROM reward_levels WHERE company_id=$1 AND name='Gold'`,
		// The best customers took gifts already.
		`INSERT INTO reward_members(company_id,contact_id,friend_code,source,joined_at) SELECT $1,contact_id,` + friendCode + `,'order',min(at) FROM sale_states($1) WHERE state<>'gone' AND at>now()-interval '150 days' GROUP BY contact_id`,
		`INSERT INTO reward_moves(company_id,contact_id,kind,points,at,good_at,note,user_id) SELECT $1,contact_id,'hand',CASE n WHEN 1 THEN 900 WHEN 2 THEN 300 ELSE 150 END,now()-make_interval(days=>(n*6)::int),now(),CASE n WHEN 1 THEN 'Points of the old paper card' WHEN 2 THEN 'The sofa came two days late' ELSE 'Showed us photos of the living room' END,(SELECT id FROM users WHERE company_id=$1 ORDER BY id OFFSET n%2 LIMIT 1)
			FROM (SELECT contact_id,row_number() OVER (ORDER BY contact_id) AS n FROM reward_members WHERE company_id=$1) x WHERE n<=4`,
		`WITH g AS (SELECT x.contact_id,x.n,g.* FROM (SELECT contact_id,row_number() OVER (ORDER BY contact_id) AS n FROM reward_members WHERE company_id=$1) x JOIN LATERAL (SELECT * FROM reward_gifts WHERE company_id=$1 AND points<=CASE x.n WHEN 1 THEN 800 ELSE 300 END ORDER BY points DESC LIMIT 1) g ON true WHERE x.n<=2),
			c AS (INSERT INTO coupon_codes(company_id,coupon_id,code,contact_id,source,given_at,until) SELECT $1,coupon_id,'DEL'||upper(substr(md5(random()::text),1,8)),contact_id,'reward',now()-interval '3 days',now()+interval '87 days' FROM g WHERE coupon_id IS NOT NULL RETURNING contact_id,code,until)
			INSERT INTO reward_moves(company_id,contact_id,kind,points,at,good_at,note,gift_id,open,code,until) SELECT $1,g.contact_id,'gift',-g.points,now()-interval '3 days',now(),g.name,g.id,g.by_hand,coalesce(c.code,''),c.until FROM g LEFT JOIN c ON c.contact_id=g.contact_id`,
		// Friends: some ordered, one looks odd, one only had a look.
		`WITH s AS (SELECT DISTINCT ON (contact_id) contact_id,sale,at,amount FROM sale_states($1) WHERE state<>'gone' AND amount>=15000 ORDER BY contact_id,at),
			o AS (SELECT *,row_number() OVER (ORDER BY at DESC) AS n FROM s WHERE at>now()-interval '100 days'),
			b AS (SELECT contact_id,row_number() OVER (ORDER BY contact_id) AS n FROM reward_members WHERE company_id=$1)
			INSERT INTO reward_friends(company_id,contact_id,friend_id,state,signs,ip,sale,amount,at,ordered_at) SELECT $1,b.contact_id,o.contact_id,'ordered','{}','203.0.113.'||o.n,o.sale,o.amount,o.at-interval '2 days',o.at FROM o JOIN b ON b.n=1+o.n%2 AND b.contact_id<>o.contact_id WHERE o.n<=5 ON CONFLICT DO NOTHING`,
		`UPDATE reward_friends SET signs='{ip,name}' WHERE id=(SELECT max(id) FROM reward_friends WHERE company_id=$1 AND state='ordered')`,
		`INSERT INTO reward_friends(company_id,contact_id,friend_id,ip,at) SELECT $1,(SELECT contact_id FROM reward_members WHERE company_id=$1 ORDER BY contact_id LIMIT 1),k.id,'203.0.113.40',now()-interval '1 day' FROM contacts k WHERE k.company_id=$1 AND NOT EXISTS (SELECT 1 FROM sale_states($1) s WHERE s.contact_id=k.id) AND NOT EXISTS (SELECT 1 FROM reward_friends f WHERE f.friend_id=k.id) ORDER BY k.id DESC LIMIT 2`,
	} {
		if _, err := d.Sys.Exec(ctx, q, co); err != nil {
			return err
		}
	}
	return nil
}
