package api

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// seedProvider writes a few conversations with the provider. The demo company lets its provider in at any time, so that everything can be tried.
func seedProvider(ctx context.Context, tx pgx.Tx, co int64) error {
	if _, err := tx.Exec(ctx, "INSERT INTO prov_setup(company_id,entry) VALUES($1,'always') ON CONFLICT DO NOTHING", co); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "UPDATE prov_platform SET intro='We answer from Monday to Saturday, 9:00 to 18:00. If calls do not work at all, mark it as urgent.'"); err != nil {
		return err
	}
	for _, x := range []struct {
		topic, subject, page, status string
		urgent                       bool
		hours                        int
		said                         []string // the first from the company, then by turns
		note                         string
	}{
		{"Phone lines", "Callers from one network hear nothing for the first seconds", "/queues", "open", true, 3, []string{"Since this morning, callers from one mobile network hear nothing for about three seconds after we answer. Other networks are fine."}, "The same carrier changed its codecs last night. Ask them first."},
		{"Question", "Can we get a second number for Lahore?", "/numbers", "answered", false, 30, []string{"We open an office in Lahore in two weeks and need a number with the 042 code.", "Yes. Two are free: 042 3555 0142 and 042 3555 0177. Which one do you like?"}, ""},
		{"Invoices", "Tax number on the invoice", "/invoices", "solved", false, 220, []string{"Our tax number is missing on the last invoice. The accountant needs it.", "It is on the invoice now, and on every new one. You can load it again under Invoices.", "Got it, thank you."}, ""},
	} {
		var n int64
		if err := tx.QueryRow(ctx, `INSERT INTO prov_requests(company_id,user_id,name,topic,subject,urgent,page,status,created_at,changed_at,answered_at,solved_at,seen_at,happy,assigned_to)
			SELECT $1,u.id,u.name,$2,$3,$4,$5,$6,now()-make_interval(hours=>$7),now()-make_interval(hours=>$7)+interval '50 minutes',CASE WHEN $6<>'open' THEN now()-make_interval(hours=>$7)+interval '40 minutes' END,CASE WHEN $6='solved' THEN now()-make_interval(hours=>$7)+interval '50 minutes' END,
			CASE WHEN $6<>'answered' THEN now() END,CASE WHEN $6='solved' THEN true END,CASE WHEN $6<>'open' THEN (SELECT min(id) FROM users WHERE is_super) END FROM users u WHERE u.company_id=$1 ORDER BY u.id LIMIT 1 RETURNING id`, co, x.topic, x.subject, x.urgent, x.page, x.status, x.hours).Scan(&n); err != nil {
			return err
		}
		for i, t := range x.said {
			if _, err := tx.Exec(ctx, `INSERT INTO prov_messages(company_id,request_id,provider,user_id,name,text,at) SELECT $1,$2,$3,u.id,u.name,$4,now()-make_interval(hours=>$5,mins=>-20*$6) FROM users u WHERE CASE WHEN $3 THEN u.is_super ELSE u.company_id=$1 END ORDER BY u.id LIMIT 1`, co, n, i%2 == 1, t, x.hours, i); err != nil {
				return err
			}
		}
		if x.note != "" {
			if _, err := tx.Exec(ctx, "INSERT INTO prov_notes(company_id,request_id,user_id,name,text,at) SELECT $1,$2,id,name,$3,now()-interval '2 hours' FROM users WHERE is_super ORDER BY id LIMIT 1", co, n, x.note); err != nil {
				return err
			}
		}
	}
	return nil
}
