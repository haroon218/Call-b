package api

import (
	"context"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// seedClock gives the demo company a time clock with the hours of the shifts that are over.
func seedClock(ctx context.Context, d *db.DB, co int64) error {
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		for _, q := range []string{
			"INSERT INTO clock_setup(company_id,active,remind_min,night_extra,free_extra,rest_after,rest) VALUES($1,true,0,25,100,360,30) ON CONFLICT DO NOTHING",
			`INSERT INTO clock_people(user_id,company_id,clocks,week_min,hour_pay,number) SELECT u.id,$1,u.email<>'admin@northwind.test',CASE WHEN u.email='mariam@northwind.test' THEN 1800 END,CASE WHEN u.email='admin@northwind.test' THEN 0 ELSE 450+25*(u.id%5) END,'NW-'||lpad(u.id::text,3,'0') FROM users u WHERE u.company_id=$1 AND u.client_id IS NULL ON CONFLICT DO NOTHING`,
			// People come a few minutes early or late, and some stay longer.
			`INSERT INTO clock_entries(company_id,user_id,starts_at,ends_at,came,went) SELECT $1,s.user_id,s.starts_at+((s.id*7)%13-8)*interval '1 minute',s.ends_at+CASE WHEN s.id%6=0 THEN 75 ELSE (s.id*5)%11-2 END*interval '1 minute',CASE WHEN s.id%2=0 THEN 'phone' ELSE 'button' END,CASE WHEN s.id%2=0 THEN 'phone' ELSE 'button' END
				FROM shifts s WHERE s.company_id=$1 AND s.user_id IS NOT NULL AND NOT s.draft AND s.ends_at<now()-interval '2 hours'`,
			`INSERT INTO clock_breaks(company_id,entry_id,user_id,starts_at,ends_at,name,paid,most) SELECT $1,e.id,e.user_id,e.starts_at+x.after,e.starts_at+x.after+x.long+(e.id%7)*interval '1 minute',b.name,b.paid,CASE WHEN b.paid THEN b.max_minutes ELSE 0 END
				FROM clock_entries e CROSS JOIN (VALUES ('Short break',interval '2 hours',interval '10 minutes'),('Lunch',interval '4 hours',interval '31 minutes')) x(name,after,long) JOIN break_reasons b ON b.company_id=$1 AND b.name=x.name WHERE e.company_id=$1`,
			// Somebody forgot to clock out, and somebody asks for a correction.
			`UPDATE clock_entries SET went='forgotten',forgotten=true WHERE id=(SELECT e.id FROM clock_entries e JOIN users u ON u.id=e.user_id AND u.email='usman@northwind.test' WHERE e.company_id=$1 ORDER BY e.starts_at DESC LIMIT 1)`,
			`INSERT INTO clock_asks(company_id,user_id,entry_id,starts_at,ends_at,breaks,note) SELECT $1,e.user_id,e.id,date_trunc('minute',e.starts_at),date_trunc('minute',e.ends_at)+interval '45 minutes',(SELECT coalesce(jsonb_agg(jsonb_build_object('name',b.name,'paid',b.paid,'starts_at',b.starts_at,'ends_at',b.ends_at) ORDER BY b.starts_at),'[]') FROM clock_breaks b WHERE b.entry_id=e.id),'I helped a customer after my shift and had already clocked out' FROM clock_entries e JOIN users u ON u.id=e.user_id AND u.email='hamza@northwind.test' WHERE e.company_id=$1 ORDER BY e.starts_at DESC LIMIT 1`,
			// Two people say that their last week is right.
			`INSERT INTO clock_weeks(company_id,user_id,week,state,sent_at) SELECT $1,u.id,(date_trunc('week',now() AT TIME ZONE c.timezone)-interval '7 days')::date,'sent',now()-interval '20 hours' FROM users u JOIN companies c ON c.id=u.company_id WHERE u.company_id=$1 AND u.email IN ('ayesha@northwind.test','zara@northwind.test')`,
		} {
			if _, err := tx.Exec(ctx, q, co); err != nil {
				return err
			}
		}
		return nil
	})
}
