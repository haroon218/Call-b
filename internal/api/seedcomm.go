package api

import (
	"context"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// seedCommission gives the demo company three plans, a month that is paid, one that is approved, and the current one.
func seedCommission(ctx context.Context, d *db.DB, co int64) error {
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		run := func(l ...string) error {
			for _, q := range l {
				if _, err := tx.Exec(ctx, q, co); err != nil {
					return err
				}
			}
			return nil
		}
		const month = "date_trunc('month',now() AT TIME ZONE company_zone($1))"
		if err := run(
			`INSERT INTO comm_plans(company_id,name,about,what,team_ids,pay,rate,steps,step_by,every,lead_share,starts_on) SELECT $1,'Sales commission','3 percent of every deal that you win. More from 300,000 in a month on, and again from 1,000,000.','deal_won',array_agg(id),'percent',3,'[{"from":300000,"rate":4},{"from":1000000,"rate":5}]','amount','month',10,(`+month+`-interval '3 months')::date FROM teams WHERE company_id=$1 AND name='Sales'`,
			`INSERT INTO comm_plans(company_id,name,about,what,everybody,pay,rate,steps,step_by,goal,every,most,starts_on) VALUES($1,'Paid invoices','1 percent of what customers pay on your invoices, without tax. Reach your goal of the quarter and the rate goes up.','bill_paid',true,'percent',1,'[{"from":75,"rate":1.25},{"from":100,"rate":1.5}]','goal',2000000,'quarter',100000,(`+month+`-interval '3 months')::date)`,
			`INSERT INTO comm_plans(company_id,name,about,what,team_ids,pay,rate,steps,step_by,every,starts_on) SELECT $1,'Successful calls','A fixed amount for each call that ends with a sale.','call_success',array_agg(id),'fixed',100,'[{"from":20,"rate":150}]','count','month',(`+month+`-interval '3 months')::date FROM teams WHERE company_id=$1 AND name IN ('Sales','Support')`,
			`INSERT INTO comm_shares(company_id,kind,row_id,user_id,percent) SELECT $1,'deals',x.id,u.id,CASE WHEN u.id=x.owner_id THEN 70 ELSE 30 END FROM (SELECT d.id,d.owner_id FROM deals d JOIN stages g ON g.id=d.stage_id AND g.kind='won' WHERE d.company_id=$1 AND d.owner_id IS NOT NULL ORDER BY d.amount DESC LIMIT 1) x JOIN users u ON u.id=x.owner_id OR u.id=(SELECT min(id) FROM users WHERE company_id=$1 AND client_id IS NULL AND id<>x.owner_id AND email LIKE 'hamza%')`); err != nil {
			return err
		}
		if _, err := (&Server{DB: d}).commWork(ctx, tx, co); err != nil {
			return err
		}
		const admin = "(SELECT id FROM users WHERE company_id=$1 AND email LIKE 'admin@%')"
		return run(
			`INSERT INTO comm_lines(company_id,user_id,month,role,about,at,amount,by_user_id) SELECT $1,id,(`+month+`-interval '1 month')::date,'hand','Best score in customer reviews',now()-interval '32 days',5000,`+admin+` FROM users WHERE company_id=$1 AND email LIKE 'ayesha@%'`,
			`INSERT INTO comm_months(company_id,user_id,month,state,total,currency,approved_by,approved_at,paid_on,paid_ref,paid_by) SELECT $1,user_id,month,CASE WHEN month<(`+month+`-interval '1 month')::date THEN 'paid' ELSE 'approved' END,sum(amount),home_currency($1),`+admin+`,month+interval '1 month 1 day 6 hours',CASE WHEN month<(`+month+`-interval '1 month')::date THEN (month+interval '1 month 4 days')::date END,CASE WHEN month<(`+month+`-interval '1 month')::date THEN 'Salary of '||to_char(month,'FMMonth') ELSE '' END,`+admin+`
				FROM comm_lines WHERE company_id=$1 AND month<`+month+`::date GROUP BY user_id,month HAVING month<(`+month+`-interval '1 month')::date OR user_id%2=0`,
			`UPDATE comm_lines SET question='Hamza helped me with this one. Can we share it?',asked_at=now()-interval '3 hours' WHERE id=(SELECT l.id FROM comm_lines l JOIN users u ON u.id=l.user_id WHERE l.company_id=$1 AND l.role='own' AND l.month=`+month+`::date AND u.email LIKE 'ayesha@%' ORDER BY l.amount DESC LIMIT 1)`)
	})
}
