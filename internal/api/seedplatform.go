package api

import (
	"context"
	"fmt"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// seedPlatform fills the pages of the platform: a year of invoices, sign-ups and announcements.
func seedPlatform(ctx context.Context, d *db.DB, co int64) error {
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		for _, q := range []string{
			`UPDATE platform_setup SET legal_name='Switchyard Demo Ltd',address=E'12 Harbour Road\nKarachi',tax_id='PK-7781204',email='billing@switchyard.test',phone='+92 21 111 000 111',website='switchyard.test',timezone='Asia/Karachi',invoices_on=true,tax_name='Sales tax',tax_rate=15,invoice_note='Please write the number of the invoice on your transfer.'`,
			`UPDATE plans SET price_year=price_month*10,user_price=9,channel_price=6,trial_days=14,public=true,position=id*10`,
			`UPDATE plans SET about='A small team that calls and sells.',points='{"Reports for the team"}' WHERE name='Starter'`,
			`UPDATE plans SET about='Shops that answer on WhatsApp, Instagram and Facebook.',points='{"One inbox for all chats","AI that answers and takes orders"}' WHERE name='Social and messages'`,
			`UPDATE plans SET about='A call centre with queues, call flows and a dialer.',points='{"Calls customers from lists","Live view of the floor"}',best=true WHERE name='Growth'`,
			`UPDATE plans SET about='Every module, for larger teams.',points='{"Your own name and address"}',white_label=true WHERE name='Everything'`,
		} {
			if _, err := tx.Exec(ctx, q); err != nil {
				return err
			}
		}
		if err := seedProvider(ctx, tx, co); err != nil {
			return err
		}
		if err := seedNumbers(ctx, tx); err != nil {
			return err
		}
		u, err := readSetup(ctx, tx)
		if err != nil {
			return err
		}
		today := u.today()
		next := time.Date(today.Year(), today.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		if days(today, next) <= u.AheadDays+2 { // no new invoice on the first day
			next = next.AddDate(0, 1, 0)
		}
		if _, err = tx.Exec(ctx, "UPDATE companies SET next_invoice=$2,bill_day=1,setup_paid=true,never_lock=true,bill_name='Northwind Living (Pvt) Ltd',bill_address=E'Plot 9, Shahrah-e-Faisal\nKarachi',bill_email='accounts@northwind.test' WHERE id=$1", co, next); err != nil {
			return err
		}
		others := []struct {
			name, plan string
			price      float64
			from, to   int // months ago
		}{{"Harbour Clinics", "Growth", 199, 11, 0}, {"Cedar Foods", "Starter", 49, 8, 0}, {"Atlas Couriers", "Growth", 199, 6, 2}, {"Fern & Co", "Social and messages", 99, 4, 0}}
		bill := func(company *int64, name, plan string, price float64, from time.Time, late int) error {
			to := after(from, "month", 1)
			x := &sub{ID: deref(company), Name: name, BillName: name, Day: 1}
			n, err := makeInvoice(ctx, tx, u, x, newInvoice{Kind: "plan", Lines: []billLine{{plan + ", " + span2(from, to), 1, price, price}}, From: &from, To: &to, By: "Every month", Currency: "USD"})
			if err != nil {
				return err
			}
			// The numbers are given in the order of the days.
			if err = issue(ctx, tx, u, "Switchyard", n, today); err != nil {
				return err
			}
			on := from.AddDate(0, 0, -7)
			_, err = tx.Exec(ctx, `UPDATE invoices SET company_id=$2,plan=$3,issued_on=$4,due_on=$4::date+$5::int,sent_at=$4::date+interval '9 hours',created_at=$4::date+interval '9 hours',number=replace(number,to_char($6::date,'YYYY'),to_char($4::date,'YYYY')),
				status=CASE WHEN $7<0 THEN 'open' ELSE 'paid' END,paid_at=CASE WHEN $7>=0 THEN least(now(),$4::date+$5::int-3+$7::int+interval '11 hours') END,paid_by=CASE WHEN $7>=0 THEN 'bank transfer' ELSE '' END,reference=CASE WHEN $7>=0 THEN 'TRX-'||(40000+$1*37) ELSE '' END,reminded=CASE WHEN $7<0 THEN '{-3,1,7}'::int[] ELSE '{}' END WHERE id=$1`,
				n, company, plan, on, u.DueDays, today, late)
			return err
		}
		for m := 11; m >= 0; m-- {
			from := time.Date(today.Year(), today.Month()-time.Month(m), 1, 0, 0, 0, 0, time.UTC)
			if err = bill(&co, "Northwind Living (Pvt) Ltd", "Everything", 499, from, m%4); err != nil {
				return err
			}
			for i, o := range others {
				if m > o.from || m < o.to {
					continue
				}
				late := (m + i) % 5
				if o.name == "Cedar Foods" && m == 0 {
					late = -1
				}
				if err = bill(nil, o.name, o.plan, o.price, from, late); err != nil {
					return err
				}
			}
		}
		for i, x := range [][4]string{{"Maple Dental", "Iris Khan", "iris@mapledental.test", "waiting"}, {"Coral Tours", "Bruno Diaz", "bruno@coraltours.test", "new"}, {"Quick Loans 24", "J. Smith", "js@quickloans.test", "refused"}} {
			if _, err = tx.Exec(ctx, `INSERT INTO signups(company,name,email,timezone,country_code,plan_id,status,came_from,created_at,confirmed_at,why) VALUES($1,$2,$3,'Asia/Karachi','92',(SELECT id FROM plans WHERE name='Growth'),$4,$5,now()-make_interval(hours=>$6),CASE WHEN $4<>'new' THEN now()-make_interval(hours=>$6) END,CASE WHEN $4='refused' THEN 'We do not work with lenders.' ELSE '' END)`,
				x[0], x[1], x[2], x[3], []string{"google", "a friend", ""}[i], i*29+3); err != nil {
				return err
			}
		}
		work := today.AddDate(0, 0, 9).Add(20 * time.Hour)
		_, err = tx.Exec(ctx, `INSERT INTO news(title,body,kind,live,banner,starts_at,ends_at,work_from,work_to,link,link_text,made_by) VALUES
			('Build your own reports',E'Choose what to count, how to split it and how to show it. Put several reports on one dashboard, and let them come by email every morning.','new',true,false,now()-interval '6 days',NULL,NULL,NULL,'/own-reports','Open the reports','Platform'),
			('Desk phones set themselves up',E'Type in the address on the back of a phone and connect it. It fetches its name, its keys and its lines by itself.','new',true,false,now()-interval '26 days',NULL,NULL,NULL,'/desk-phones','Look at the desk phones','Platform'),
			('Work on the server at night',E'We move to a faster server. Calls that run at that time are cut, and new calls work again after a few minutes.','maintenance',true,false,now()-interval '1 day',$2,$1,$2,'','','Platform')`, work, work.Add(90*time.Minute))
		if err != nil {
			return fmt.Errorf("announcements: %w", err)
		}
		return nil
	})
}
