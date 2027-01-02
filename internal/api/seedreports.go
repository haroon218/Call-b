package api

import (
	"context"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// seedReports gives the demo company three dashboards and a report that arrives every morning.
func seedReports(ctx context.Context, d *db.DB, co int64) error {
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		id, mods := &Ident{Company: co}, []string{}
		if err := tx.QueryRow(ctx, "SELECT u.id,c.modules FROM users u JOIN companies c ON c.id=u.company_id WHERE u.company_id=$1 ORDER BY u.id LIMIT 1", co).Scan(&id.User, &mods); err != nil {
			return err
		}
		id.Modules = set(mods)
		for _, b := range readyBoards {
			if !id.moduleOn(b.Module) || b.Key != "calls" && b.Key != "sales" && b.Key != "orders" {
				continue
			}
			if _, err := readyMake(ctx, tx, id, b.Key, true, "everyone"); err != nil {
				return err
			}
		}
		for _, x := range [][3]string{{"robocall", "Refused", "An order with the status Cancelled."}, {"robocall", "Big order", "An order of at least 50,000 PKR."}, {"calls", "Lahore line", "Calls to the queue Sales."}} {
			if id.Modules[x[0]] && id.Modules["ai"] {
				if _, err := tx.Exec(ctx, "INSERT INTO data_words(company_id,word,means) VALUES($1,$2,$3)", id.Company, x[1], x[2]); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec(ctx, "INSERT INTO report_mails(company_id,name,what,kind,period,every,days,at,people,file,owner_id,active) SELECT $1,'Calls of yesterday','module','calls','yesterday','day','{1,2,3,4,5}','08:10',ARRAY[$2::bigint],'none',$2,false WHERE 'calls'=ANY($3::text[])", co, id.User, mods)
		return err
	})
}
