package api

import (
	"context"

	"github.com/haroon218/call-b/internal/db"
)

// seedMktPlans adds plans with their parts, budgets and costs, special days, one question for an approval and a comparison group.
func seedMktPlans(ctx context.Context, d *db.DB, co int64) error {
	for _, q := range []string{
		`INSERT INTO mkt_setup(company_id,credit,days,margin,mail_price,sms_price,call_price,approve,approve_from,hold_pct) VALUES($1,'last',7,42,250,2.4,6,'{campaign,broadcast}',500,0) ON CONFLICT (company_id) DO NOTHING`,
		`UPDATE outreach SET hold_share=10 WHERE company_id=$1 AND name='Autumn collection'`,
		// What went out in the demo was written in one go, so nobody noted it as a contact with the customer yet.
		`INSERT INTO touches(company_id,contact_id,at,way,source,source_id,person) SELECT p.company_id,p.contact_id,p.sent_at,o.channel,'campaign',o.id,p.id FROM outreach_people p JOIN outreach o ON o.id=p.outreach_id AND o.kind='campaign' WHERE p.company_id=$1 AND p.sent_at IS NOT NULL AND p.contact_id IS NOT NULL ON CONFLICT DO NOTHING`,
		`INSERT INTO mkt_held(company_id,kind,ref,contact_id,at) SELECT $1,'campaign',o.id,k.id,o.started_at FROM outreach o JOIN contacts k ON k.company_id=$1 AND NOT EXISTS (SELECT 1 FROM outreach_people p WHERE p.outreach_id=o.id AND p.contact_id=k.id) AND NOT EXISTS (SELECT 1 FROM ` + salesSQL + ` y WHERE y.contact_id=k.id AND y.at>=o.started_at) WHERE o.company_id=$1 AND o.name='Autumn collection' AND o.started_at IS NOT NULL ORDER BY k.id LIMIT 8 ON CONFLICT DO NOTHING`,
		`WITH p AS (INSERT INTO mkt_plans(company_id,name,about,goal,target,starts,ends,budget,owner_id,color)
				SELECT $1,n,a,g,t,current_date+s::int,current_date+e::int,b,(SELECT id FROM users WHERE company_id=$1 AND email LIKE 'admin@%' LIMIT 1),c FROM (VALUES
				('Autumn collection','New sofas and lamps for the season. Email first, then WhatsApp and ads for people who looked at them.','sales',1500000,-24,9,180000,1),('Showroom weekend','Two days with coffee and advice in Lahore.','leads',60,-9,3,60000,2),
				('Winter clearance','Everything from last year has to go before the new stock comes.','orders',120,12,40,240000,5),('Summer lamps','','sales',400000,-130,-95,90000,3)) v(n,a,g,t,s,e,b,c) RETURNING id,name),
			x AS (INSERT INTO mkt_parts(company_id,plan_id,kind,ref) SELECT $1,p.id,'campaign',o.id::text FROM p JOIN outreach o ON o.company_id=$1 AND o.kind='campaign' AND (o.name LIKE p.name||'%') ON CONFLICT DO NOTHING),
			y AS (INSERT INTO mkt_parts(company_id,plan_id,kind,ref) SELECT $1,p.id,v.k,v.r FROM p JOIN (SELECT 'broadcast' AS k,(SELECT min(id)::text FROM wa_broadcasts WHERE company_id=$1) AS r UNION ALL SELECT 'ad',id::text FROM ad_campaigns WHERE company_id=$1 AND name LIKE 'Winter sofas%' UNION ALL SELECT 'utm','autumn sofas') v ON v.r IS NOT NULL WHERE p.name='Autumn collection' ON CONFLICT DO NOTHING)
			INSERT INTO mkt_costs(company_id,plan_id,name,kind,amount,day,until) SELECT $1,p.id,v.n,v.k,v.a,current_date+v.d::int,current_date+v.u::int FROM p JOIN (VALUES ('Autumn collection','Photos of the new sofas','agency',38000,-24,NULL),('Autumn collection','Banner on homestyle.example','ads',24000,-20,9),('Showroom weekend','Flyers and a banner','print',14500,-8,NULL),
				('Showroom weekend','Coffee and cake','event',9000,1,NULL),('Winter clearance','Signs for the shop windows','print',22000,10,NULL),('Summer lamps','Two short films','agency',64000,-128,NULL)) v(p,n,k,a,d,u) ON v.p=p.name`,
		`INSERT INTO mkt_costs(company_id,name,kind,amount,day,until) SELECT $1,'Design software','software',9500,date_trunc('month',current_date)::date,(date_trunc('month',current_date)+interval '1 month - 1 day')::date`,
		`INSERT INTO mkt_days(company_id,name,day,until,yearly) SELECT $1,v.n,v.d::date,v.u::date,true FROM (VALUES ('New Year','2024-01-01',NULL),('Pakistan Day','2024-03-23',NULL),('Independence Day','2024-08-14',NULL),('Black Friday week','2024-11-24','2024-11-30'),('Year-end sale','2024-12-26','2024-12-31')) v(n,d,u)`,
	} {
		if _, err := d.Sys.Exec(ctx, q, co); err != nil {
			return err
		}
	}
	// Ayesha asks for an approval of the draft for winter.
	var ref int64
	var print, name string
	var n int
	if d.Sys.QueryRow(ctx, "SELECT id FROM outreach WHERE company_id=$1 AND name='Winter clearance'", co).Scan(&ref) != nil {
		return nil
	}
	if err := d.Sys.QueryRow(ctx, checkSQL["campaign"], ref, co).Scan(&name, &n, &print); err != nil {
		return err
	}
	_, err := d.Sys.Exec(ctx, "INSERT INTO mkt_checks(company_id,kind,ref,name,people,print,asked_by,asked_at) SELECT $1,'campaign',$2,$3,(SELECT count(*) FROM contacts WHERE company_id=$1),$4,(SELECT id FROM users WHERE company_id=$1 AND email LIKE 'ayesha@%' LIMIT 1),now()-interval '3 hours'", co, ref, name, print)
	return err
}
