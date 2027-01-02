package api

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/mail"
)

// seedMailbox gives two colleagues of the demo company emails in both directions.
func seedMailbox(ctx context.Context, d *db.DB, co int64) error {
	type line struct {
		dir, subject, text string
		ago                time.Duration
	}
	day, hour := 24*time.Hour, time.Hour
	talks := []struct {
		user  string
		skip  int
		lines []line
	}{
		{"bilal@northwind.test", 0, []line{
			{"out", "Your reading corner", "Hello {{name}},\n\nthank you for your visit. Here is what we spoke about: the arc floor lamp in brass and the wool rug in 200 x 300 cm.\n\nShall I keep both for you until Friday?\n\nBilal", 3*day + 4*hour},
			{"in", "Re: Your reading corner", "Dear Bilal,\n\nyes please, keep both. Is the lamp also there in black? And could you deliver on a Saturday?\n\nKind regards", 2*day + 7*hour},
			{"out", "Re: Your reading corner", "Hello {{name}},\n\nthe lamp is there in black too, for the same price. Saturday works: between 10 and 2.\n\nBilal", 2*day + 5*hour},
			{"in", "Re: Your reading corner", "Perfect, then black and Saturday. Please send me the invoice to this address.", 3 * hour}}},
		{"bilal@northwind.test", 1, []line{
			{"out", "Offer for your office", "Hello {{name}},\n\nas promised, our prices for twelve desk lamps. From ten pieces on you save 12%.\n\nBilal", 5 * day}}},
		{"bilal@northwind.test", 2, []line{
			{"in", "Colour of the curtains", "Hello,\n\nthe curtains arrived, but the colour looks warmer than in the showroom. Is that the linen in sand or in oat?\n\nThank you", 26 * hour},
			{"out", "Re: Colour of the curtains", "Hello {{name}},\n\nyou have the one in oat, sand is a little cooler. I can send you a sample today. If you like it better, we change them without costs.\n\nBilal", 22 * hour}}},
		{"ayesha@northwind.test", 3, []line{
			{"out", "How do you like your sofa?", "Hello {{name}},\n\nyour sofa has been with you for two weeks. Is everything as you expected?\n\nAyesha", 4 * day},
			{"in", "Re: How do you like your sofa?", "Hi Ayesha, we love it! My sister wants the same one. Can she get your number?", 3*day + 20*hour}}},
		{"admin@northwind.test", 4, []line{
			{"in", "Working together", "Hello Sana,\n\nwe furnish four guest houses next spring and look for a partner for lamps and rugs. Could we talk next week?\n\nBest regards", 5 * hour}}},
	}
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		for _, t := range talks {
			var user, contact int64
			var name, email, mine string
			if err := tx.QueryRow(ctx, "SELECT id,email FROM users WHERE company_id=$1 AND email=$2", co, t.user).Scan(&user, &mine); err != nil {
				return err
			}
			err := tx.QueryRow(ctx, "SELECT id,name,lower(email) FROM contacts WHERE company_id=$1 AND email<>'' ORDER BY id OFFSET $2 LIMIT 1", co, t.skip*3).Scan(&contact, &name, &email)
			if db.NotFound(err) {
				continue
			} else if err != nil {
				return err
			}
			var sent int64
			for i, l := range t.lines {
				text, at := fillName(l.text, name), time.Now().Add(-l.ago)
				if l.dir == "out" {
					err = tx.QueryRow(ctx, "INSERT INTO emails(company_id,kind,to_email,subject,body,status,message_id,contact_id,by_user_id,created_at,sent_at) VALUES($1,'personal',$2,$3,$4,'sent',$5,$6,$7,$8,$8) RETURNING id", co, email, l.subject, text, mail.NewID(mine), contact, user, at).Scan(&sent)
				} else {
					_, err = tx.Exec(ctx, "INSERT INTO mail_in(company_id,user_id,contact_id,email_id,message_id,who,address,to_list,subject,body,seen_at,at) VALUES($1,$2,$3,nullif($4::bigint,0),$5,$6,$7,$8,$9,$10,$11,$12)", co, user, contact, sent, mail.NewID(email), name, email, []string{mine}, l.subject, text, map[bool]*time.Time{true: nil, false: &at}[i == len(t.lines)-1 && l.ago < day], at)
					if err == nil && sent != 0 {
						_, err = tx.Exec(ctx, "UPDATE emails SET answered_at=$2 WHERE id=$1 AND answered_at IS NULL", sent, at)
					}
				}
				if err != nil {
					return err
				}
			}
		}
		return nil
	})
}
