package api

import (
	"context"

	"github.com/haroon218/call-b/internal/db"
)

// seedTime writes down how long the demo team worked on its tickets, and links the calls with another system.
func seedTime(ctx context.Context, d *db.DB, co int64) error {
	for _, q := range []string{
		"INSERT INTO ticket_setup(company_id,hour_price) VALUES($1,2500) ON CONFLICT(company_id) DO UPDATE SET hour_price=2500",
		`INSERT INTO ticket_times(company_id,ticket_id,user_id,who,started_at,seconds,billable,note)
			SELECT $1,t.id,u.id,u.name,least(t.created_at+interval '25 minutes',now()-interval '20 minutes'),(ARRAY[540,1260,2700,900,3900,1500])[1+t.number%6],t.number%4=1,
				CASE WHEN t.subject LIKE 'Drawer%' THEN 'Sent the instructions, then a technician' WHEN t.subject LIKE 'Invoice%' THEN 'Wrote the invoice again' WHEN t.subject LIKE 'Wrong%' OR t.subject LIKE 'Refund%' THEN 'Checked the order, talked to the warehouse' ELSE 'Talked to the customer' END
			FROM tickets t JOIN users u ON u.id=t.assignee_id WHERE t.company_id=$1 AND t.number%5<>0 AND t.merged_into IS NULL`,
		`INSERT INTO call_links(company_id,name,url,opens,position) VALUES($1,'Open in the ERP','https://erp.example/customers?phone={{phone}}','button',1),($1,'Order in the shop','https://shop.example/admin/orders?search={{phone}}','button',2)`,
		"UPDATE companies SET start_done=ARRAY['company','stages','outcomes','dial-rules'] WHERE id=$1",
	} {
		if _, err := d.Sys.Exec(ctx, q, co); err != nil {
			return err
		}
	}
	return nil
}
