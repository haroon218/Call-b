package api

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// seedQuotes adds settings, two templates and six weeks of quotes. All customers in it are made up.
func seedQuotes(ctx context.Context, d *db.DB, co int64) error {
	err := pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		const terms = "Half of the amount is due when you accept, the rest on delivery.\nDelivery and assembly take place within four weeks.\nThe furniture stays ours until it is paid in full. You have two years of warranty on wood and fabric."
		const intro = "Thank you for visiting our showroom. Here is what we talked about. You can add or leave out what is optional."
		if _, err := tx.Exec(ctx, `INSERT INTO quote_setup(company_id,prefix,intro,terms,tax,tax_name,pay,pay_share,max_discount,seller_name,seller_address,seller_tax,seller_email,seller_phone) VALUES($1,'NW-Q',$2,$3,18,'GST','part',50,15,'Northwind Living','12 Main Boulevard, Gulberg'||chr(10)||'Lahore','NTN 4210077-3','sales@northwind.test','+92 42 111 000 777')`, co, intro, terms); err != nil {
			return err
		}
		tax0 := 0.0
		sets := [][]quoteItem{
			{{Kind: "head", Name: "Living room"}, {Name: "Oslo sofa, three seats", Text: "Fabric: linen, sand. Oak legs.", Qty: 1, Price: 145000}, {Name: "Linen curtains, pair", Text: "Made to measure, up to 2.8 m high.", Qty: 2, Price: 12500, Off: 10, Change: true, Min: 1, Max: 8}, {Name: "Floor lamp Arc", Qty: 1, Price: 18500, Option: true, On: true}, {Kind: "head", Name: "Service"}, {Name: "Delivery and assembly", Qty: 1, Price: 6000, Tax: &tax0}, {Name: "Yearly care for wood and fabric", Text: "We come once a year, clean and oil everything.", Qty: 1, Price: 9000, Every: "year", Option: true}},
			{{Name: "Task chair", Text: "Height, arms and back can be set.", Qty: 12, Price: 32000, Off: 8, Change: true, Min: 5, Max: 40}, {Name: "Oak desk, 160 cm", Qty: 12, Price: 54000, Off: 8}, {Name: "Sound panels", Text: "Wool felt, for the wall behind the desks.", Qty: 6, Price: 7800, Option: true}, {Name: "Delivery and assembly", Qty: 1, Price: 24000, Tax: &tax0}, {Name: "Office care", Text: "Repairs within two working days.", Qty: 1, Price: 8500, Every: "month"}},
			{{Name: "Oak dining table", Qty: 1, Price: 98000}, {Name: "Dining chair, oak", Qty: 6, Price: 14500, Change: true, Min: 2, Max: 12}, {Name: "Bench instead of two chairs", Qty: 1, Price: 31000, Option: true}, {Name: "Delivery and assembly", Qty: 1, Price: 5000, Tax: &tax0}},
		}
		for _, l := range sets {
			for i := range l {
				l[i].ID = fmt.Sprintf("l%d", i+1)
			}
		}
		for i, t := range []struct{ N, A string }{{"Living room", "After a visit in the showroom"}, {"Office for a team", "Desks, chairs and care for companies"}, {"Dining room", "Table and chairs"}} {
			if _, err := tx.Exec(ctx, "INSERT INTO quote_templates(company_id,name,about,doc,position) VALUES($1,$2,$3,$4::text::jsonb,$5)", co, t.N, t.A, mustJSON(M{"title": t.N, "items": sets[i], "currency": "PKR"}), i); err != nil {
				return err
			}
		}
		type who struct {
			ID            int64
			Name, Em, Tel string
			Deal          *int64
		}
		rows, err := tx.Query(ctx, "SELECT k.id,k.name,k.email,k.phone,(SELECT min(id) FROM deals d WHERE d.contact_id=k.id) FROM contacts k WHERE k.company_id=$1 AND k.email<>'' ORDER BY k.id LIMIT 28", co)
		if err != nil {
			return err
		}
		people, err := pgx.CollectRows(rows, pgx.RowToStructByPos[who])
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, "SELECT u.id,u.name,u.email,'',NULL::bigint FROM users u WHERE u.company_id=$1 AND u.status='active' ORDER BY u.id LIMIT 5", co)
		if err != nil {
			return err
		}
		team, err := pgx.CollectRows(rows, pgx.RowToStructByPos[who])
		if err != nil || len(team) == 0 || len(people) == 0 {
			return err
		}
		titles := []string{"Living room for the new house", "Office for 12 people", "Dining room"}
		now := time.Now()
		for i := range 28 {
			p, u, k := people[i%len(people)], team[i%len(team)], i%3
			state := []string{"accepted", "accepted", "sent", "declined", "accepted", "expired", "sent"}[i%7]
			age := 40 - i*3/2
			if i >= 25 {
				state, age = "draft", 1
			} else if state == "sent" {
				age = 2 + i%6
			} else if state == "expired" {
				age = 34 + i%7
			}
			doc := quoteDoc{Number: fmt.Sprintf("NW-Q%d", 1001+i), Title: titles[k], Lang: "en", Currency: "PKR", Intro: intro, Terms: terms, Items: append([]quoteItem{}, sets[k]...), Tax: 18, TaxName: "GST", Pay: "part", Share: 50, Sign: true, Date: now.AddDate(0, 0, -age).Format("2006-01-02"), Valid: now.AddDate(0, 0, 30-age).Format("2006-01-02"),
				Seller: quoteSide{Name: "Northwind Living", Address: "12 Main Boulevard, Gulberg\nLahore", Tax: "NTN 4210077-3", Email: "sales@northwind.test", Phone: "+92 42 111 000 777"}, To: quoteSide{Name: p.Name, Email: p.Em, Phone: p.Tel}, Sender: quoteSide{Name: u.Name, Email: u.Em}}
			if i%4 == 1 {
				doc.Discount = 5
			}
			if state == "accepted" && i%2 == 0 {
				for j := range doc.Items {
					doc.Items[j].On = doc.Items[j].Option
				}
			}
			x, b := doc.sums(), mustJSON(doc)
			var id int64
			if err = tx.QueryRow(ctx, `INSERT INTO quotes(company_id,number,title,contact_id,deal_id,owner_id,items,discount,tax,currency,status,valid_until,lang,intro,terms,pay,pay_share,sign,total,value,monthly,yearly,created_at,updated_at)
				VALUES($1,$2,$3,$4,$5,$6,$7::text::jsonb,$8,18,'PKR',$9,$10::text::date,'en',$11,$12,'part',50,true,$13,$14,$15,$16,now()-make_interval(days=>$17::int,hours=>2),now()-make_interval(days=>$17::int)) RETURNING id`,
				co, 1001+i, doc.Title, p.ID, p.Deal, u.ID, mustJSON(doc.Items), doc.Discount, state, doc.Valid, intro, terms, x.Total, x.Value, x.Month, x.Year, age).Scan(&id); err != nil {
				return err
			}
			if state == "draft" {
				if i == 25 { // one waits for an approval
					if _, err = tx.Exec(ctx, "UPDATE quotes SET discount=20,total=round(total*0.8,2),value=round(value*0.8,2),asked_at=now()-interval '2 hours',asked_by=$2 WHERE id=$1", id, u.ID); err == nil {
						_, err = tx.Exec(ctx, "INSERT INTO quote_events(company_id,quote_id,kind,user_id,who,note,at) VALUES($1,$2,'asked',$3,$4,'They furnish two more flats this year if the price fits.',now()-interval '2 hours')", co, id, u.ID, u.Name)
					}
					if err != nil {
						return err
					}
				}
				continue
			}
			wait := 5 + i*11%70 // hours until the answer
			opened := state != "expired" && !(state == "sent" && i%2 == 0)
			if _, err = tx.Exec(ctx, `UPDATE quotes SET doc=$2::text::jsonb,doc_hash=$3,version=1,to_email=$4,sent_at=now()-make_interval(days=>$5::int),sent_by=$6,opened_at=CASE WHEN $7 THEN now()-make_interval(days=>$5::int)+interval '3 hours' END,seen_at=CASE WHEN $7 THEN now()-make_interval(days=>$5::int)+interval '4 hours' END,opens=CASE WHEN $7 THEN 1+$8::int%4 ELSE 0 END,read_seconds=CASE WHEN $7 THEN 40+$8::int*17%200 ELSE 0 END,reminded=9,end_told=true,
				answered_at=CASE WHEN $9 IN ('accepted','declined') THEN least(now()-interval '1 hour',now()-make_interval(days=>$5::int)+make_interval(hours=>$10::int)) END,updated_at=least(now()-interval '1 hour',now()-make_interval(days=>$5::int)+make_interval(hours=>$10::int)) WHERE id=$1`, id, b, doc.print(), p.Em, age, u.ID, opened, i, state, wait); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, "INSERT INTO quote_versions(quote_id,version,company_id,doc,total,user_id,at) SELECT id,1,company_id,doc,total,sent_by,sent_at FROM quotes WHERE id=$1", id); err != nil {
				return err
			}
			log := func(kind, by, note, at string) {
				if err == nil {
					_, err = tx.Exec(ctx, "INSERT INTO quote_events(company_id,quote_id,kind,user_id,who,note,version,at) SELECT q.company_id,q.id,$2,CASE WHEN $3='' THEN q.owner_id END,$3,$4,1,"+at+" FROM quotes q WHERE q.id=$1", id, kind, by, note)
				}
			}
			log("sent_email", "", p.Em, "q.sent_at")
			if opened {
				log("opened", p.Name, "", "q.opened_at")
			}
			if state == "sent" && i%7 == 2 && opened {
				log("question", p.Name, "Is the assembly on a Saturday possible?", "q.opened_at+interval '20 minutes'")
			}
			switch state {
			case "accepted":
				if err == nil {
					_, err = tx.Exec(ctx, "UPDATE quotes SET signer=$2,signer_ip='203.0.113.'||(10+$3::int),seal=encode(sha256(convert_to(doc::text||$2,'UTF8')),'hex'),paid=CASE WHEN $3::int%2=0 THEN round(total/2,2) ELSE 0 END WHERE id=$1", id, p.Name, i)
				}
				log("accepted", p.Name, "", "q.answered_at")
			case "declined":
				r := i / 7 % 4
				if err == nil {
					_, err = tx.Exec(ctx, "UPDATE quotes SET reason=$2,reason_note=$3 WHERE id=$1", id, quoteReasons[r], []string{"Another shop is a little cheaper.", "We move in half a year later.", "", "We need a corner sofa."}[r])
				}
				log("declined", p.Name, "", "q.answered_at")
			case "expired":
				log("expired", "", "", "q.valid_until::timestamptz")
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("demo quotes: %w", err)
	}
	return nil
}
