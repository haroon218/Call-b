package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// Time spent on tickets: a clock for each person, minutes by hand, and an invoice from what may be charged.

const longTimer = 12 * time.Hour

func (s *Server) ticketTimeRoutes() {
	h := s.handle
	h("POST /api/tickets/{id}/clock", "tickets.edit", s.ticketClock)
	h("POST /api/tickets/{id}/time", "tickets.edit", s.ticketTimeAdd)
	h("PUT /api/ticket-times/{id}", "tickets.edit", s.ticketTimeSet)
	h("DELETE /api/ticket-times/{id}", "tickets.edit", func(r *http.Request, id *Ident) (any, error) {
		x, err := s.ticketTime(r, id)
		if err != nil {
			return nil, err
		}
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			_, err := tx.Exec(r.Context(), "DELETE FROM ticket_times WHERE id=$1", x.ID)
			return err
		}); err == nil {
			s.audit(r, id, "deleted", "ticket_times", x.ID, M{"ticket": x.Ticket, "seconds": deref(x.Seconds)})
			s.ticketMoved(id, x.Ticket)
		}
		return nil, err
	})
	h("POST /api/tickets/{id}/bill", "bills.edit", s.ticketBill)
	// The clock that runs, wherever the person is in the panel.
	h("GET /api/me/ticket-clock", "tickets.view", func(r *http.Request, id *Ident) (any, error) {
		var out any
		err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
			out, err = db.One(r.Context(), tx, "SELECT x.id,x.ticket_id,x.started_at,"+ticketRef+" AS ref,t.subject FROM ticket_times x JOIN tickets t ON t.id=x.ticket_id WHERE x.user_id=$1 AND x.seconds IS NULL", id.User)
			if db.NotFound(err) {
				out, err = nil, nil
			}
			return err
		})
		return M{"clock": out}, err
	})
}

func (s *Server) ticketMoved(id *Ident, ticket int64) {
	s.Hub.ToPerm(id.Company, "tickets.view", "ticket", M{"id": ticket, "by": id.User})
	s.Hub.ToUser(id.User, "ticket_clock", M{})
}

// timeOf is the part of the ticket page about time.
func (s *Server) timeOf(ctx context.Context, tx pgx.Tx, id *Ident, ticket int64, set *ticketSetup) (M, error) {
	if !set.TimeOn {
		return M{"on": false}, nil
	}
	rows, err := db.List(ctx, tx, "SELECT x.id,x.user_id,coalesce((SELECT u.name FROM users u WHERE u.id=x.user_id),x.who) AS who,x.started_at,x.seconds,x.billable,x.note,x.bill_id,(SELECT b.number FROM bills b WHERE b.id=x.bill_id) AS bill FROM ticket_times x WHERE x.ticket_id=$1 ORDER BY x.started_at DESC,x.id DESC LIMIT 300", ticket)
	return M{"on": true, "rows": rows, "bill": set.TimeBill, "price": set.HourPrice, "currency": s.currencyOf(ctx, id.Company)}, err
}

type spentTime struct {
	ID, Ticket int64
	User       *int64
	Seconds    *int64
	Bill       *int64
}

// ticketTime finds an entry that this person may change: the own ones, or all of them for who corrects working hours.
func (s *Server) ticketTime(r *http.Request, id *Ident) (x *spentTime, err error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		x = &spentTime{}
		err := tx.QueryRow(r.Context(), "SELECT id,ticket_id,user_id,seconds::bigint,bill_id FROM ticket_times WHERE id=$1", n).Scan(&x.ID, &x.Ticket, &x.User, &x.Seconds, &x.Bill)
		if db.NotFound(err) {
			return notFound()
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if deref(x.User) != id.User && !id.Can("time.edit") {
		return nil, forbidden()
	}
	if x.Bill != nil {
		return nil, conflict("This time is on an invoice. Delete the draft of the invoice first.")
	}
	return x, nil
}

// ticketClock starts or stops the clock. Somebody works on one ticket at a time, so the clock on another one stops.
func (s *Server) ticketClock(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	t, err := s.ticketByPath(r, id)
	if err != nil {
		return nil, err
	}
	var in struct {
		On   bool    `json:"on"`
		Note *string `json:"note"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	set, err := s.ticketSetup(ctx, s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	if !set.TimeOn {
		return nil, conflict("Time on tickets is switched off in the ticket settings.")
	}
	if t.Merged != nil {
		return nil, conflict("This ticket was joined with another one. Work on that one.")
	}
	var other *int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		if in.On {
			var n int64
			if err := tx.QueryRow(ctx, "SELECT ticket_id FROM ticket_times WHERE user_id=$1 AND seconds IS NULL FOR UPDATE", id.User).Scan(&n); err == nil {
				if n == t.ID {
					return nil // it runs already, perhaps in another window
				}
				other = &n
			} else if !db.NotFound(err) {
				return err
			}
		}
		if err := stopClock(ctx, tx, id.User, in.Note); err != nil || !in.On {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO ticket_times(company_id,ticket_id,user_id,who,billable) VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING", id.Company, t.ID, id.User, id.Name, set.TimeBill)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.ticketMoved(id, t.ID)
	if other != nil {
		s.ticketMoved(id, *other)
	}
	return M{"ok": true, "stopped": other}, nil
}

// stopClock ends the running clock of a person. Less than ten seconds was a wrong click and leaves nothing.
func stopClock(ctx context.Context, tx pgx.Tx, user int64, note *string) error {
	if _, err := tx.Exec(ctx, "DELETE FROM ticket_times WHERE user_id=$1 AND seconds IS NULL AND now()-started_at<interval '10 seconds'", user); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "DELETE FROM project_hours WHERE user_id=$1 AND seconds IS NULL AND now()-started_at<interval '10 seconds'", user); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "UPDATE project_hours SET seconds=least(86400,extract(epoch FROM now()-started_at))::int,note=coalesce(left($2,1000),note) WHERE user_id=$1 AND seconds IS NULL", user, note); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "UPDATE ticket_times SET seconds=least(86400,extract(epoch FROM now()-started_at))::int,note=coalesce(left($2,1000),note) WHERE user_id=$1 AND seconds IS NULL", user, note)
	return err
}

type timeIn struct {
	Minutes  float64 `json:"minutes"`
	Note     string  `json:"note"`
	Billable bool    `json:"billable"`
	Day      string  `json:"day"`
}

func (in *timeIn) check(loc *time.Location) (time.Time, error) {
	if in.Minutes < 1 || in.Minutes > 1440 {
		return time.Time{}, badField("minutes", "Enter 1 minute to 24 hours.")
	}
	if in.Note = strings.TrimSpace(in.Note); len([]rune(in.Note)) > 1000 {
		return time.Time{}, badField("note", "Write at most 1,000 characters.")
	}
	at := time.Now()
	if in.Day != "" && in.Day != at.In(loc).Format("2006-01-02") {
		d, err := time.ParseInLocation("2006-01-02", in.Day, loc)
		if err != nil || d.After(at) || d.Before(at.AddDate(-1, 0, 0)) {
			return time.Time{}, badField("day", "Choose a day of the last year.")
		}
		at = d.Add(12 * time.Hour)
	}
	return at, nil
}

func (s *Server) ticketTimeAdd(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	t, err := s.ticketByPath(r, id)
	if err != nil {
		return nil, err
	}
	var in timeIn
	if err = body(r, &in); err != nil {
		return nil, err
	}
	set, err := s.ticketSetup(ctx, s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	if !set.TimeOn {
		return nil, conflict("Time on tickets is switched off in the ticket settings.")
	}
	at, err := in.check(s.locationOf(ctx, id.Company))
	if err != nil {
		return nil, err
	}
	var n int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "INSERT INTO ticket_times(company_id,ticket_id,user_id,who,started_at,seconds,billable,note) VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id", id.Company, t.ID, id.User, id.Name, at, int(in.Minutes*60), in.Billable, in.Note).Scan(&n)
	})
	if err != nil {
		return nil, err
	}
	s.ticketMoved(id, t.ID)
	return M{"id": n}, nil
}

func (s *Server) ticketTimeSet(r *http.Request, id *Ident) (any, error) {
	x, err := s.ticketTime(r, id)
	if err != nil {
		return nil, err
	}
	var in timeIn
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if x.Seconds == nil {
		return nil, conflict("The clock still runs. Stop it first.")
	}
	at, err := in.check(s.locationOf(r.Context(), id.Company))
	if err != nil {
		return nil, err
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), "UPDATE ticket_times SET seconds=$2,note=$3,billable=$4,started_at=CASE WHEN $5='' THEN started_at ELSE $6 END WHERE id=$1", x.ID, int(in.Minutes*60), in.Note, in.Billable, in.Day, at)
		return err
	})
	if err == nil {
		s.audit(r, id, "changed", "ticket_times", x.ID, M{"ticket": x.Ticket, "from": deref(x.Seconds), "to": int(in.Minutes * 60)})
		s.ticketMoved(id, x.Ticket)
	}
	return M{"ok": true}, err
}

// needTime stops a ticket from being solved while nobody has said how long it took.
func (s *Server) needTime(ctx context.Context, tx pgx.Tx, ticket int64) error {
	var miss bool
	err := tx.QueryRow(ctx, "SELECT s.time_on AND s.time_need AND NOT EXISTS (SELECT 1 FROM ticket_times x WHERE x.ticket_id=t.id) FROM tickets t JOIN ticket_setup s ON s.company_id=t.company_id WHERE t.id=$1 AND t.status<>'resolved'", ticket).Scan(&miss)
	if err != nil && !db.NotFound(err) {
		return err
	}
	if miss {
		return badField("status", "Write down the time first. Your company asks for it before a ticket is solved.")
	}
	return nil
}

// ticketBill makes the draft of an invoice from the time that may be charged and is on none yet.
func (s *Server) ticketBill(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	t, err := s.ticketByPath(r, id)
	if err != nil {
		return nil, err
	}
	if !id.Can("tickets.edit") {
		return nil, forbidden()
	}
	if t.Contact == nil {
		return nil, conflict("This ticket has no contact. An invoice needs one.")
	}
	set, err := s.ticketSetup(ctx, s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	if set.HourPrice <= 0 {
		return nil, conflict("Set the price of one hour in the ticket settings first.")
	}
	u, err := s.billSetup(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	var bill int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		type part struct {
			ID, Seconds int64
			At          time.Time
			Note        string
		}
		rows, err := tx.Query(ctx, "SELECT id,seconds::bigint,started_at,note FROM ticket_times WHERE ticket_id=$1 AND billable AND bill_id IS NULL AND seconds IS NOT NULL ORDER BY started_at,id FOR UPDATE", t.ID)
		if err != nil {
			return err
		}
		l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[part])
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return conflict("There is no billable time that is not on an invoice yet.")
		}
		loc, lines, ids := s.locationOf(ctx, id.Company), []quoteItem{}, []int64{}
		for i, x := range l {
			lines = append(lines, quoteItem{ID: fmt.Sprintf("t%d", i+1), Name: first(cutRunes(x.Note, 150), "Work on "+t.ref()), Text: dateIn(x.At.In(loc), billLang("")), Qty: float64(x.Seconds*100/3600) / 100, Unit: "h", Price: set.HourPrice})
			if lines[i].Qty == 0 {
				lines[i].Qty = 0.01
			}
			ids = append(ids, x.ID)
		}
		if err = tx.QueryRow(ctx, `INSERT INTO bills(company_id,title,contact_id,owner_id,currency,items,intro,terms,to_email) SELECT $1,$2,k.id,$3,$4,$5::text::jsonb,$6,$7,k.email FROM contacts k WHERE k.id=$8 RETURNING id`,
			id.Company, cutRunes(t.ref()+" "+t.Subject, 200), id.User, s.currencyOf(ctx, id.Company), mustJSON(billItems(lines)), u.Intro, u.Terms, *t.Contact).Scan(&bill); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE ticket_times SET bill_id=$2 WHERE id=ANY($1)", ids, bill)
		return err
	})
	if err != nil {
		return nil, err
	}
	b, err := readBill(ctx, s.DB.Sys, "b.id=$1", bill)
	if err != nil {
		return nil, err
	}
	if d, err := s.buildBill(ctx, b); err == nil {
		s.DB.Sys.Exec(ctx, "UPDATE bills SET total=$2 WHERE id=$1", bill, d.sums().Total)
	}
	s.billLog(ctx, s.DB.Sys, b, "from_ticket", id.User, "", t.ref())
	s.changed("bills", id.Company)
	s.ticketMoved(id, t.ID)
	return M{"id": bill}, nil
}

// ticketTimeTick stops clocks that somebody forgot, and says so.
func (s *Server) ticketTimeTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "UPDATE ticket_times x SET seconds=60,note=trim(x.note||' (forgotten clock)') FROM tickets t WHERE t.id=x.ticket_id AND x.seconds IS NULL AND x.started_at<now()-make_interval(secs=>$1) RETURNING x.company_id,x.user_id,x.ticket_id,"+ticketRef, longTimer.Seconds())
	if err != nil {
		return
	}
	type late struct {
		Company int64
		User    *int64
		Ticket  int64
		Ref     string
	}
	l, _ := pgx.CollectRows(rows, pgx.RowToStructByPos[late])
	for _, x := range l {
		if x.User != nil {
			s.tellPeople(ctx, x.Company, []int64{*x.User}, "tickets", "Your clock on ticket "+x.Ref+" ran for 12 hours and was stopped. Write down the real time.", "Open the ticket", "/tickets/"+itoa(x.Ticket))
			s.Hub.ToUser(*x.User, "ticket_clock", M{})
		}
	}
}
