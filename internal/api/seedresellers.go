package api

import (
	"context"
	"fmt"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/jackc/pgx/v5"
)

// seedResellers makes a reseller with three companies and five months of business.
func seedResellers(ctx context.Context, d *db.DB, password string) error {
	plans := map[string]int64{}
	rows, err := d.Sys.Query(ctx, "SELECT name,id FROM plans")
	if err != nil {
		return err
	}
	var name string
	var n int64
	if _, err = pgx.ForEachRow(rows, []any{&name, &n}, func() error { plans[name] = n; return nil }); err != nil {
		return err
	}
	make_ := func(name, slug, admin, mail, plan string, seller int64, trial int) (int64, error) {
		p := plans[plan]
		id, _, err := CreateCompany(ctx, d, NewCompany{Name: name, Slug: slug, Timezone: "Asia/Karachi", CountryCode: "92", PlanID: &p, AdminName: admin, AdminEmail: mail, AdminPassword: password, TrialDays: trial, Reseller: seller})
		return id, err
	}
	me, err := make_("Indus Telecom", "indus", "Kamran Baig", "admin@indus.test", "Everything", 0, 0)
	if err != nil {
		return err
	}
	if _, err = d.Sys.Exec(ctx, "UPDATE companies SET status='active',trial_ends_at=NULL,billing_on=true,billing_currency='USD',never_lock=true,price_deck_id=(SELECT id FROM rate_decks WHERE kind='price' ORDER BY id LIMIT 1) WHERE id=$1", me); err != nil {
		return err
	}
	if _, err = d.Sys.Exec(ctx, `INSERT INTO resellers(company_id,plan_off,usage_off,number_off,legal_name,address,tax_id,email,phone,website,number_format,due_days,tax_name,tax_rate,invoice_note,remind_days,lock_after,help_intro,help_topics,call_up,number_up)
		VALUES($1,30,10,10,'Indus Telecom (Pvt) Ltd',E'Mall Road 41\nLahore','PK-5520981','billing@indus.test','+92 42 111 222 333','indus.test','IND-{{year}}-{{number}}',14,'Sales tax',5,'Thank you for working with us.','{-3,1,7}',21,'We answer on working days from 9 to 6.','{Phones,Invoices,Numbers}',35,20)`, me); err != nil {
		return err
	}
	if _, err = d.Sys.Exec(ctx, `INSERT INTO reseller_prices(company_id,plan_id,name,about,price_month,price_year,setup_fee,user_price,channel_price,on_sale) SELECT $1,id,CASE name WHEN 'Starter' THEN 'Indus Start' WHEN 'Growth' THEN 'Indus Call Centre' ELSE 'Indus Social' END,about,round(price_month*1.1),round(price_month*1.1)*10,50,10,7,true FROM plans WHERE name IN ('Starter','Growth','Social and messages')`, me); err != nil {
		return err
	}
	if _, err = d.Sys.Exec(ctx, "UPDATE companies SET modules=modules WHERE id=$1", me); err != nil { // brings the module
		return err
	}
	kids := []struct {
		name, slug, admin, plan string
		months, trial           int
		calls                   float64
	}{{"Palm Travel", "palmtravel", "Nadia Rafiq", "Growth", 5, 0, 3.4}, {"Cedar Clinic", "cedarclinic", "Dr Imran Shah", "Starter", 3, 0, 1.1}, {"Lotus Textiles", "lotus", "Hina Javed", "Social and messages", 0, 14, 0}}
	for _, k := range kids {
		id, err := make_(k.name, k.slug, k.admin, "admin@"+k.slug+".test", k.plan, me, k.trial)
		if err != nil {
			return err
		}
		err = pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
			u, err := readSetup(ctx, tx)
			if err != nil {
				return err
			}
			if err = u.sellAs(ctx, tx, me); err != nil {
				return err
			}
			today := u.today()
			if _, err = tx.Exec(ctx, "INSERT INTO prov_requests(company_id,user_id,name,topic,subject,status,reseller_id,created_at,changed_at) SELECT $1,u.id,u.name,$3,$4,'open',$2,now()-make_interval(hours=>$5),now()-make_interval(hours=>$5) FROM users u WHERE u.company_id=$1 AND $4<>''", id, me, "Phones", map[string]string{"palmtravel": "Calls to Dubai are cut after a minute", "lotus": "Which plan has the phone?"}[k.slug], 5+k.trial); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, "INSERT INTO prov_messages(provider,request_id,company_id,user_id,name,text,at) SELECT false,id,company_id,user_id,name,subject||'. Can you please have a look?',created_at FROM prov_requests WHERE company_id=$1", id); err != nil {
				return err
			}
			if k.trial > 0 {
				return nil
			}
			start := time.Date(today.Year(), today.Month()-time.Month(k.months), 1, 0, 0, 0, 0, time.UTC)
			next := time.Date(today.Year(), today.Month()+1, 1, 0, 0, 0, 0, time.UTC)
			if days(today, next) <= u.AheadDays+2 {
				next = next.AddDate(0, 1, 0)
			}
			if _, err = tx.Exec(ctx, "UPDATE companies SET status='active',trial_ends_at=NULL,cycle='month',bill_day=1,setup_paid=true,next_invoice=$2,resold_to=$3::date+1,created_at=$4,low_balance=5,bill_email='accounts@'||slug||'.test' WHERE id=$1", id, next, today, start); err != nil {
				return err
			}
			if _, err = pbx.Post(ctx, tx, pbx.Entry{Company: id, Kind: "topup", Amount: 200, Reference: "Bank transfer", By: k.admin}); err != nil {
				return err
			}
			ours, err := onePlan(ctx, tx, plans[k.plan])
			if err != nil {
				return err
			}
			l, err := plansFor(ctx, tx, me, plans[k.plan], false)
			if err != nil || len(l) == 0 {
				return fmt.Errorf("price of %s: %w", k.plan, err)
			}
			var theirs plan
			for _, p := range l {
				if p.ID == plans[k.plan] {
					theirs = p
				}
			}
			for day, i := start, 0; !day.After(today); day, i = day.AddDate(0, 0, 1), i+1 {
				in := float64(days(day, after(day, "month", day.Day())))
				if err = pbx.Resell(ctx, tx, pbx.Sale{Customer: id, Kind: "plan", What: ours.Name, Cost: ours.Month / in * .7, Sold: theirs.Month / in, Currency: "USD", Day: day, Days: 1}); err != nil {
					return err
				}
				if w := day.Weekday(); k.calls > 0 && w != time.Saturday && w != time.Sunday { // the sums are old, so the balance stays as it is
					whole := k.calls * (1 + float64(i%7)/10)
					if _, err = tx.Exec(ctx, "INSERT INTO reseller_costs(company_id,customer_id,day,kind,amount,usd,sold) VALUES($1,$2,$3,'call',$4,$4,$5)", me, id, day, whole, whole*1.35); err != nil {
						return err
					}
				}
			}
			for m := start; !m.After(today); m = m.AddDate(0, 1, 0) {
				to := after(m, "month", 1)
				n, err := makeInvoice(ctx, tx, u, &sub{ID: id, Name: k.name, BillName: k.name, Day: 1, Reseller: me}, newInvoice{Kind: "plan", Lines: []billLine{{theirs.Name + ", " + span2(m, to), 1, theirs.Month, theirs.Month}}, From: &m, To: &to, By: "Every month", Currency: "USD"})
				if err != nil {
					return err
				}
				if err = issue(ctx, tx, u, "Indus Telecom", n, today); err != nil {
					return err
				}
				if _, err = tx.Exec(ctx, "UPDATE invoices SET plan=$2,issued_on=$3::date-7,due_on=$3::date+7,sent_at=$3::date-7,created_at=$3::date-7,status=CASE WHEN $4 THEN 'open' ELSE 'paid' END,paid_at=CASE WHEN NOT $4 THEN least(now(),$3::date+2) END,paid_by=CASE WHEN $4 THEN '' ELSE 'bank transfer' END WHERE id=$1", n, theirs.Name, m, k.slug == "cedarclinic" && !to.Before(today)); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("%s: %w", k.name, err)
		}
	}
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error { // what the reseller paid the platform for the months before this one
		u, err := readSetup(ctx, tx)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "SELECT month,round(sum(amount),2)::float8 FROM reseller_items WHERE company_id=$1 AND month<date_trunc('month',platform_day()) GROUP BY month ORDER BY month", me)
		if err != nil {
			return err
		}
		type month struct {
			Month time.Time
			Sum   float64
		}
		l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[month])
		if err != nil {
			return err
		}
		for _, x := range l {
			to := x.Month.AddDate(0, 1, 0)
			n, err := makeInvoice(ctx, tx, u, &sub{ID: me, Name: "Indus Telecom", BillName: "Indus Telecom (Pvt) Ltd", Day: 1}, newInvoice{Kind: "reseller", Lines: []billLine{{"Plans of your companies, " + x.Month.Format("January 2006"), 1, x.Sum, x.Sum}}, From: &x.Month, To: &to, By: "Every month", Currency: "USD"})
			if err != nil {
				return err
			}
			if err = issue(ctx, tx, u, "Switchyard", n, u.today()); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, "UPDATE invoices SET issued_on=$2,due_on=$2::date+14,sent_at=$2,created_at=$2,status='paid',paid_at=least(now(),$2::date+4),paid_by='bank transfer' WHERE id=$1", n, to); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, "UPDATE reseller_items SET billed_id=$2 WHERE company_id=$1 AND month=$3", me, n, x.Month); err != nil {
				return err
			}
		}
		if _, err = pbx.Post(ctx, tx, pbx.Entry{Company: me, Kind: "topup", Amount: 500, Reference: "Bank transfer", By: "Platform"}); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE ledger SET created_at=now()-interval '9 days' WHERE company_id=$1 OR company_id IN (SELECT id FROM companies WHERE reseller_id=$1)", me)
		return err
	})
}
