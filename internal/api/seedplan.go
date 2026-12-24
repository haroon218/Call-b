package api

import (
	"context"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// seedPlan gives the demo company a plan for three weeks, leave, leaderboards and alerts.
func seedPlan(ctx context.Context, d *db.DB, co int64) error {
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		for _, q := range []string{
			"INSERT INTO plan_setup(company_id,remind_min,max_away) VALUES($1,30,2) ON CONFLICT DO NOTHING",
			// Five agents: each works five days, and the evening moves around. Last week, this week, and the first days of next week as a draft.
			`INSERT INTO shifts(company_id,user_id,kind_id,starts_at,ends_at,parts,draft) SELECT $1,u.id,k.id,(d+k.starts) AT TIME ZONE c.timezone,(d+k.ends) AT TIME ZONE c.timezone,k.parts,w=1
				FROM companies c CROSS JOIN generate_series(-1,1) w CROSS JOIN generate_series(0,6) g CROSS JOIN LATERAL (SELECT (date_trunc('week',now() AT TIME ZONE c.timezone)+(w*7+g)*interval '1 day')::date AS d) x
				JOIN LATERAL (SELECT id,row_number() OVER (ORDER BY id)::int-1 AS n FROM users WHERE company_id=$1 AND email IN ('ayesha@northwind.test','hamza@northwind.test','zara@northwind.test','usman@northwind.test','mariam@northwind.test')) u ON (u.n+g+w+7)%7 NOT IN (5,6) AND (w<1 OR g<4)
				JOIN LATERAL (SELECT *,row_number() OVER (ORDER BY starts)::int-1 AS n FROM shift_kinds WHERE company_id=$1) k ON k.n=(u.n+w+1)%3 WHERE c.id=$1`,
			// One shift that anybody can take, and one that somebody wants to give away.
			`INSERT INTO shifts(company_id,kind_id,starts_at,ends_at,parts,note) SELECT $1,k.id,(d+k.starts) AT TIME ZONE c.timezone,(d+k.ends) AT TIME ZONE c.timezone,k.parts,'Extra help for the weekend' FROM companies c CROSS JOIN LATERAL (SELECT ((now() AT TIME ZONE c.timezone)::date+2)::date AS d) x JOIN shift_kinds k ON k.company_id=$1 AND k.name='Evening' WHERE c.id=$1`,
			`INSERT INTO shift_swaps(company_id,shift_id,from_user,note) SELECT $1,s.id,s.user_id,'My sister gets married' FROM shifts s JOIN users u ON u.id=s.user_id AND u.email='zara@northwind.test' WHERE s.company_id=$1 AND NOT s.draft AND s.starts_at>now()+interval '12 hours' ORDER BY s.starts_at LIMIT 1`,
			`INSERT INTO leaves(company_id,user_id,kind_id,starts_at,ends_at,days,state,note,decided_by,decided_at,created_at) SELECT $1,u.id,k.id,(x.a+(now() AT TIME ZONE c.timezone)::date)::timestamp AT TIME ZONE c.timezone,(x.b+(now() AT TIME ZONE c.timezone)::date)::timestamp AT TIME ZONE c.timezone,(SELECT count(*) FROM generate_series(x.a,x.b-1) g WHERE extract(isodow FROM (now() AT TIME ZONE c.timezone)::date+g)<6),x.state,x.note,CASE WHEN x.state='approved' THEN (SELECT id FROM users WHERE company_id=$1 AND email='bilal@northwind.test') END,CASE WHEN x.state='approved' THEN now()-interval '1 day' END,now()-interval '2 days'
				FROM companies c CROSS JOIN (VALUES ('hamza@northwind.test','Holiday',15,20,5,'asked','Family visit'),('mariam@northwind.test','Holiday',17,19,2,'asked',''),('usman@northwind.test','Holiday',12,15,3,'approved','Trip to Hunza'),('ayesha@northwind.test','Sick',-20,-18,2,'approved','')) x(mail,kind,a,b,days,state,note) JOIN users u ON u.company_id=$1 AND u.email=x.mail JOIN leave_kinds k ON k.company_id=$1 AND k.name=x.kind WHERE c.id=$1`,
			"INSERT INTO plan_days(company_id,day,name,factor) SELECT $1,((now() AT TIME ZONE timezone)::date+9)::date,'Winter sale begins',170 FROM companies WHERE id=$1",
			`INSERT INTO boards(company_id,name,period,points,goal,prize,people) SELECT $1,'Team of the week','week','[{"what":"calls_answered","points":1},{"what":"tickets_solved","points":3},{"what":"good_scores","points":5},{"what":"low_scores","points":-3},{"what":"chat_stars","points":4}]',400,'Lunch for the whole team',array_agg(id) FROM users WHERE company_id=$1 AND email IN ('ayesha@northwind.test','hamza@northwind.test','zara@northwind.test','usman@northwind.test','mariam@northwind.test')`,
			`INSERT INTO boards(company_id,name,period,points,show,prize) VALUES($1,'Sales race','month','[{"what":"deals_won","points":10},{"what":"won_amount","points":0.1},{"what":"meetings_held","points":5}]','top','A free day')`,
			`INSERT INTO alert_rules(company_id,name,what,most,hold_seconds,tell,email,repeat_min) SELECT $1,x.name,x.what,x.most,x.hold,ARRAY(SELECT id FROM users WHERE company_id=$1 AND email='bilal@northwind.test'),x.email,x.rep FROM (VALUES ('Line of callers','waiting',5,20,false,0),('Long wait','wait',180,0,false,5),('Long break','break',30,0,false,0),('Phone problem','phone',0,60,true,0)) x(name,what,most,hold,email,rep)`,
			`INSERT INTO alerts(company_id,rule_id,subject,what,text,value,queue_id,started_at,ended_at,seen_by,seen_at) SELECT $1,r.id,'queue:'||q.id,r.what,x.text,x.v,q.id,now()-x.ago,now()-x.ago+x.long,CASE WHEN x.seen THEN u.id END,CASE WHEN x.seen THEN now()-x.ago+interval '40 seconds' END
				FROM (VALUES ('waiting','Support','Support: 7 callers wait',7,interval '26 hours',interval '4 minutes',true),('wait','Sales','Sales: somebody waits for more than 3 minutes',212,interval '30 hours',interval '70 seconds',false),('wait','Support','Support: somebody waits for more than 3 minutes',305,interval '3 days',interval '3 minutes',true)) x(what,queue,text,v,ago,long,seen)
				JOIN alert_rules r ON r.company_id=$1 AND r.what=x.what JOIN queues q ON q.company_id=$1 AND q.name=x.queue JOIN users u ON u.company_id=$1 AND u.email='bilal@northwind.test'`,
		} {
			if _, err := tx.Exec(ctx, q, co); err != nil {
				return err
			}
		}
		return nil
	})
}
