package api

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// seedBills makes invoices from the accepted quotes of the demo company, three that repeat, and a credit note.
func seedBills(ctx context.Context, d *db.DB, co int64) error {
	const terms = "Please pay without deductions and write the number of the invoice on your transfer."
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO bill_setup(company_id,prefix,credit_prefix,terms) VALUES($1,'NW-','NW-C',$2) ON CONFLICT DO NOTHING", co, terms); err != nil {
			return err
		}
		type from struct {
			ID, Contact, Owner int64
			Deal               *int64
			Doc                []byte
			Age                int
		}
		rows, err := tx.Query(ctx, "SELECT id,contact_id,owner_id,deal_id,doc,extract(day FROM now()-coalesce(answered_at,updated_at))::int FROM quotes WHERE company_id=$1 AND status='accepted' AND contact_id IS NOT NULL AND owner_id IS NOT NULL ORDER BY answered_at", co)
		if err != nil {
			return err
		}
		quotes, err := pgx.CollectRows(rows, pgx.RowToStructByPos[from])
		if err != nil || len(quotes) == 0 {
			return err
		}
		n, now := 1000, time.Now()
		add := func(q from, doc quoteDoc, quote, plan *int64, age, due int, state string, share float64) (id int64, err error) {
			day, end := now.AddDate(0, 0, -age), now.AddDate(0, 0, due-age)
			doc.Items, doc.Date, doc.Due, doc.Pay, doc.Sign, doc.Bill, doc.Terms, doc.Intro, doc.Valid = billItems(doc.Items), dayISO(&day), dayISO(&end), "no", false, "invoice", terms, "", ""
			label, raw := "", any(nil)
			if state != "draft" {
				n++
				label = fmt.Sprintf("NW-%d", n)
				doc.Number = label
				raw = mustJSON(doc)
			}
			total := doc.sums().Total
			num := 0
			if label != "" {
				num = n
			}
			if err = tx.QueryRow(ctx, `INSERT INTO bills(company_id,number,label,title,status,contact_id,deal_id,quote_id,plan_id,owner_id,currency,items,discount,tax,terms,date,due,period,doc,total,paid,to_email,sent_at,opened_at,seen_at,opens,reminded,late_told,paid_at,created_at,updated_at)
				SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12::text::jsonb,$13,$14,$15,$16::text::date,$17::text::date,$18,$19::text::jsonb,$20,round($20::numeric*$21::numeric,2),CASE WHEN $5='draft' THEN '' ELSE k.email END,t,CASE WHEN $2::int%5<>0 THEN t+interval '4 hours' END,CASE WHEN $2::int%5<>0 THEN t+interval '9 hours' END,CASE WHEN $2::int%5<>0 THEN 1+$2::int%3 ELSE 0 END,CASE WHEN $22::int<0 THEN 4 ELSE 0 END,$22::int<0,CASE WHEN $5='paid' THEN least(now()-interval '2 hours',t+interval '6 days') END,coalesce(t,now()-interval '3 hours'),coalesce(t,now()-interval '3 hours')
				FROM contacts k,(SELECT CASE WHEN $5='draft' THEN NULL ELSE now()-make_interval(days=>$23::int) END AS t) x WHERE k.id=$6 RETURNING id`,
				co, num, label, doc.Title, state, q.Contact, q.Deal, quote, plan, q.Owner, doc.Currency, mustJSON(doc.Items), doc.Discount, doc.Tax, terms, doc.Date, doc.Due, doc.Period, raw, total, share, due-age, age).Scan(&id); err != nil {
				return
			}
			first := "from_quote"
			if plan != nil {
				first = "from_plan"
			}
			if _, err = tx.Exec(ctx, "INSERT INTO bill_events(company_id,bill_id,kind,at) SELECT company_id,id,$2,created_at-interval '1 hour' FROM bills WHERE id=$1", id, first); err != nil || state == "draft" {
				return
			}
			if _, err = tx.Exec(ctx, "INSERT INTO bill_events(company_id,bill_id,kind,user_id,who,note,at) SELECT * FROM (SELECT company_id,id,'sent_email',owner_id,'',to_email,sent_at FROM bills WHERE id=$1 UNION ALL SELECT b.company_id,b.id,'opened',NULL,k.name,'',b.opened_at FROM bills b JOIN contacts k ON k.id=b.contact_id WHERE b.id=$1 AND b.opened_at IS NOT NULL UNION ALL SELECT company_id,id,'late',NULL,'','',due+interval '9 hours' FROM bills WHERE id=$1 AND late_told) x ORDER BY 7", id); err != nil {
				return
			}
			if share > 0 {
				by := []string{"Bank transfer", "Cash", "Cheque"}[n%3]
				_, err = tx.Exec(ctx, `INSERT INTO payments(company_id,code,contact_id,bill_id,name,phone,email,about,amount,currency,status,by_hand,reference,paid_by,paid_at,created_at) SELECT b.company_id,replace(gen_random_uuid()::text,'-',''),b.contact_id,b.id,k.name,k.phone_norm,k.email,'Invoice '||b.label,b.paid,b.currency,'paid',$2,'TT '||(4000+b.id),(SELECT name FROM users WHERE id=b.owner_id),least(now()-interval '2 hours',b.sent_at+interval '6 days'),b.sent_at FROM bills b JOIN contacts k ON k.id=b.contact_id WHERE b.id=$1`, id, by)
				if err == nil {
					_, err = tx.Exec(ctx, "INSERT INTO bill_events(company_id,bill_id,kind,user_id,note,at) SELECT b.company_id,b.id,'paid',b.owner_id,to_char(b.paid,'FM999,999,999,990')||' '||b.currency||', '||$2,least(now()-interval '2 hours',b.sent_at+interval '6 days') FROM bills b WHERE b.id=$1", id, by)
				}
			}
			return
		}
		paid := int64(0)
		for i, q := range quotes {
			var doc quoteDoc
			if err = json.Unmarshal(q.Doc, &doc); err != nil {
				return err
			}
			state, share, due := "paid", 1.0, 14
			switch {
			case i >= len(quotes)-2:
				state, share = "draft", 0
			case i%3 == 1:
				state, share, due = "open", 0.5, 7+i%5*9
			case i%4 == 2:
				state, share, due = "open", 0, 5
			}
			id, err := add(q, doc, &q.ID, nil, max(1, q.Age), due, state, share)
			if err != nil {
				return err
			}
			if state == "paid" && paid == 0 {
				paid = id
			}
		}
		// a care contract, a rent and a yearly check
		for i, p := range []struct {
			Title, Every, Line string
			Price              float64
			Send               bool
			Made               int
		}{{"Care for the office furniture", "month", "Care, cleaning and small repairs", 9500, true, 3}, {"Rent of the event chairs", "month", "40 folding chairs", 22000, true, 2}, {"Yearly check", "year", "Check of all moving parts", 18000, false, 0}} {
			q := quotes[i*2%len(quotes)]
			doc := quoteDoc{}
			if err = json.Unmarshal(q.Doc, &doc); err != nil {
				return err
			}
			doc.Title, doc.Discount, doc.Items = p.Title, 0, []quoteItem{{ID: "a", Name: p.Line, Qty: 1, Price: p.Price}}
			first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1-p.Made, 4)
			if now.Day() < 6 {
				first = first.AddDate(0, -1, 0)
			}
			next := addMonths(first, p.Made)
			var id int64
			if err = tx.QueryRow(ctx, "INSERT INTO bill_plans(company_id,title,contact_id,deal_id,owner_id,every,first_on,next_on,made,send,currency,items,tax,terms,total,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'PKR',$11::text::jsonb,18,$12,$13,least(now(),$7::date-2)) RETURNING id", co, p.Title, q.Contact, q.Deal, q.Owner, p.Every, first, next, p.Made, p.Send, mustJSON(doc.Items), terms, doc.sums().Total).Scan(&id); err != nil {
				return err
			}
			for k := range p.Made {
				on := addMonths(first, k)
				doc.Period = dateIn(on, "en") + " – " + dateIn(planAfter(first, p.Every, on).AddDate(0, 0, -1), "en")
				state, share := "paid", 1.0
				age := int(now.Sub(on).Hours() / 24)
				if age < 0 {
					continue
				}
				if k == p.Made-1 {
					state, share = "open", 0
				}
				if _, err = add(q, doc, nil, &id, age, 14, state, share); err != nil {
					return err
				}
			}
		}
		if paid == 0 {
			return nil
		}
		var credit int64
		if err = tx.QueryRow(ctx, `INSERT INTO bills(company_id,kind,number,label,title,status,credit_of,contact_id,deal_id,owner_id,currency,items,tax,date,doc,total,to_email,sent_at,created_at) SELECT company_id,'credit',1,'NW-C1',title,'open',id,contact_id,deal_id,owner_id,currency,i,0,(now()-interval '3 days')::date,
			(doc-'due')||jsonb_build_object('bill','credit','number','NW-C1','of',label,'items',i,'discount',0,'tax',0,'date',to_char(now()-interval '3 days','YYYY-MM-DD')),5000,to_email,now()-interval '3 days',now()-interval '3 days' FROM bills,(SELECT '[{"id":"a","name":"A scratch on the table","qty":1,"price":5000}]'::jsonb AS i) x WHERE id=$1 RETURNING id`, paid).Scan(&credit); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "INSERT INTO bill_events(company_id,bill_id,kind,user_id,note,at) SELECT company_id,id,'sent_email',owner_id,to_email,sent_at FROM bills WHERE id=$1 UNION ALL SELECT company_id,credit_of,'credited',owner_id,'NW-C1, 5,000 PKR. A scratch on the table',sent_at FROM bills WHERE id=$1", credit)
		if err == nil {
			_, err = tx.Exec(ctx, "UPDATE bills SET credited=5000 WHERE id=$1", paid)
		}
		return err
	})
}
