package api

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// seedTalk lets the demo team talk: a room for all, a group, and a question about a customer.
func seedTalk(ctx context.Context, d *db.DB, co int64) error {
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		type line struct {
			who, text string
			ago       time.Duration
			res       string
		}
		room := func(kind, name, about, by string, in []string, l []line) error {
			var n int64
			pair := "NULL"
			if kind == "direct" {
				pair = "(SELECT string_agg(id::text,':' ORDER BY id) FROM users WHERE company_id=$1 AND split_part(email,'@',1)=ANY($6::text[]))"
			}
			if err := tx.QueryRow(ctx, "INSERT INTO talk_rooms(company_id,kind,name,about,created_by,pair,created_at) SELECT $1,$2,$3,$4,(SELECT id FROM users WHERE company_id=$1 AND split_part(email,'@',1)=$5),"+pair+",now()-interval '9 days' WHERE $6::text[] IS NOT NULL RETURNING id", co, kind, name, about, by, in).Scan(&n); err != nil {
				return err
			}
			for _, m := range l {
				if _, err := tx.Exec(ctx, `INSERT INTO talk_messages(company_id,room_id,user_id,who,body,at,link_res,link_id,link_title) SELECT $1,$2,u.id,u.name,$4,$5,CASE WHEN k.id IS NULL THEN '' ELSE $6 END,k.id,coalesce(k.title,'') FROM users u LEFT JOIN LATERAL (
					SELECT id,name AS title FROM (SELECT id,name FROM contacts WHERE company_id=$1 AND $6='contacts' AND name<>'' ORDER BY id LIMIT 1) a UNION ALL SELECT id,title FROM (SELECT id,title FROM deals WHERE company_id=$1 AND $6='deals' ORDER BY id LIMIT 1) b UNION ALL SELECT id,title FROM (SELECT id,'#'||number||' '||subject AS title FROM tickets WHERE company_id=$1 AND $6='tickets' ORDER BY id DESC LIMIT 1) c) k ON true
					WHERE u.company_id=$1 AND split_part(u.email,'@',1)=$3`, co, n, m.who, m.text, time.Now().Add(-m.ago), m.res); err != nil {
					return err
				}
			}
			_, err := tx.Exec(ctx, "WITH r AS (UPDATE talk_rooms SET last_at=(SELECT max(at) FROM talk_messages WHERE room_id=$1) WHERE id=$1) INSERT INTO talk_members(room_id,user_id,company_id,read_to,mailed_to) SELECT $1,u.id,$2,x.m,x.m FROM users u,(SELECT max(id) AS m FROM talk_messages WHERE room_id=$1) x WHERE u.company_id=$2 AND split_part(u.email,'@',1)=ANY($3)", n, co, in)
			return err
		}
		const day = 24 * time.Hour
		if err := room("open", "Everybody", "News for the whole team", "admin", []string{"admin", "bilal", "ayesha", "hamza", "zara", "usman", "mariam"}, []line{
			{"admin", "Welcome to the team chat. News for everybody comes here.", 8 * day, ""}, {"admin", "The office is closed on Friday. Please move your callbacks to Thursday.", 3 * day, ""}, {"mariam", "Done for the support team.", 3*day - time.Hour, ""}}); err != nil {
			return err
		}
		if err := room("group", "Deliveries", "Vans, drivers and late parcels", "bilal", []string{"bilal", "ayesha", "hamza", "usman"}, []line{
			{"usman", "The van to Lahore leaves at two today, not at noon.", 26 * time.Hour, ""}, {"bilal", "Thanks. I tell the three customers who wait for it.", 25 * time.Hour, ""}, {"hamza", "Who knows more about this one? The customer asked twice.", 5 * time.Hour, "tickets"}, {"usman", "I do. I write to them before six.", 4 * time.Hour, ""}}); err != nil {
			return err
		}
		return room("direct", "", "", "ayesha", []string{"ayesha", "bilal"}, []line{
			{"ayesha", "May I give 10 percent here? They take the table and six chairs.", 7 * time.Hour, "deals"}, {"bilal", "Yes, if they pay half of it now.", 6 * time.Hour, ""}, {"ayesha", "They agreed. The quote is out.", 5 * time.Hour, ""}})
	})
}
