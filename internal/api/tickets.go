package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// A ticket is a conversation about one problem. Whoever writes a line into tickets, ticketTick sorts it, gives it to a person, and watches the answer times.

var ticketSources = []string{"person", "email", "page", "chat", "call", "flow", "ai", "automation", "api"}
var priorities = []string{"low", "normal", "high", "urgent"}

const ticketDue = "CASE WHEN t.status<>'resolved' THEN least(CASE WHEN t.first_at IS NULL THEN t.first_due END,t.next_due,t.solve_due) END"
const ticketRef = "coalesce((SELECT x.prefix FROM ticket_setup x WHERE x.company_id=t.company_id),'#')||t.number"

func init() {
	prio := []string{"", "low", "normal", "high", "urgent"}
	define(&Resource{Name: "tickets", Label: "Tickets", One: "ticket", Table: "tickets", View: "tickets.view", Edit: "tickets.edit", Where: "t.merged_into IS NULL", Order: "t.last_at DESC", Search: []string{"subject", "body", "email"}, Find: []string{ticketRef, "(SELECT k.name FROM contacts k WHERE k.id=t.contact_id)"}, Empty: "No tickets here.",
		Extra: "(SELECT k.phone FROM contacts k WHERE k.id=t.contact_id) AS contact_phone,t.unread,t.late,t.asked_at,t.conversation_id", Fields: []Field{f("ref", "Number", "text").X(ticketRef).RO().L(), f("subject", "Subject", "text").R().L(), f("contact_id", "Contact", "ref").To("contacts").L(),
			f("status", "Status", "enum").E("open", "waiting", "hold", "resolved").D("open").L().H("Waiting: the customer must answer. On hold: something else must happen first."), f("due_at", "Due", "ts").X(ticketDue).RO().L(), f("priority", "Priority", "enum").E(priorities...).D("normal").L(), f("kind_id", "Category", "ref").To("ticket_kinds").L(), f("team_id", "Team", "ref").To("ticket_teams"), f("assignee_id", "Assigned to", "ref").To("users").L(),
			f("last_at", "Last activity", "ts").RO().L(), f("email", "Email of the customer", "email").H("Answers go to this address. Without it, the address of the contact is used."), f("tags", "Tags", "tags").D([]string{}), f("body", "Details", "long"),
			f("source", "Came by", "enum").E(ticketSources...).RO(), f("created_at", "Opened", "ts").RO(), f("resolved_at", "Solved", "ts").RO(), f("rating", "Rating", "int").RO(), f("spent", "Minutes spent", "int").X("(SELECT round(sum(x.seconds)/60.0)::int FROM ticket_times x WHERE x.ticket_id=t.id)").RO(),
			f("contact_tags", "Tags of the contact", "tags").X("coalesce((SELECT k.tags FROM contacts k WHERE k.id=t.contact_id),'{}')").RO(), f("organization", "Company of the contact", "text").X("(SELECT k.organization FROM contacts k WHERE k.id=t.contact_id)").RO(), f("custom", "Extra fields", "json")},
		Marks: map[string]string{"late": ticketDue + "<now()", "soon": ticketDue + " BETWEEN now() AND now()+interval '1 hour'", "asked": "t.status<>'resolved' AND (t.first_need AND t.first_at IS NULL OR t.asked_at IS NOT NULL)", "unread": "t.unread"}, Flags: [][2]string{{"late", "Late"}, {"soon", "Due within an hour"}, {"asked", "The customer waits for an answer"}, {"unread", "Not read yet"}},
		Before: func(h *hook) error {
			if !h.New && h.str("status") == "resolved" {
				return h.S.needTime(h.R.Context(), h.Tx, h.Row)
			}
			return nil
		},
		After: func(h *hook) error {
			if o, ok := h.R.Context().Value(originKey{}).([2]int64); ok && h.New {
				_, err := h.Tx.Exec(h.R.Context(), "UPDATE tickets SET updated_at=now(),conversation_id=nullif($2::bigint,0),call_id=nullif($3::bigint,0),source=CASE WHEN $2::bigint>0 THEN 'chat' ELSE 'call' END WHERE id=$1", h.Row, o[0], o[1])
				return err
			}
			_, err := h.Tx.Exec(h.R.Context(), "UPDATE tickets SET updated_at=now() WHERE id=$1", h.Row)
			return err
		},
		Done: func(h *hook) error {
			if h.ID.file.quiet() {
				return nil
			}
			h.S.wakeTickets()
			h.S.Hub.ToPerm(h.ID.Company, "tickets.view", "ticket", M{"id": h.Row, "by": h.ID.User})
			return nil
		}})
	define(&Resource{Name: "ticket_teams", Label: "Teams", One: "team", Table: "ticket_teams", Module: "crm", View: "tickets.view", Edit: "settings.edit", Order: "t.name", Empty: "Without a team, new tickets wait until somebody takes them.",
		Extra:  "(SELECT count(*) FROM tickets x WHERE x.team_id=t.id AND x.status<>'resolved' AND x.merged_into IS NULL) AS open,(SELECT count(*) FROM tickets x WHERE x.team_id=t.id AND x.status='open' AND x.assignee_id IS NULL AND x.merged_into IS NULL) AS nobody,ARRAY(SELECT u.name FROM users u WHERE u.id=ANY(t.people) ORDER BY u.name) AS names",
		Fields: []Field{f("name", "Name", "text").R().L(), f("people", "People", "ints").To("users").L(), f("lead_id", "Lead", "ref").To("users").H("Steps of the answer times can tell this person.").L(), f("how", "New tickets", "enum").E("none", "turns", "free").D("none").L(), f("present", "Only people who have the panel open", "bool").D(false), f("max_open", "Most open tickets for each person", "int").D(0).B(0, 10000).H("0 means no limit. A person with more open tickets gets no new ones.")},
		Before: func(h *hook) error {
			if v, ok := h.Vals["people"].(string); ok || h.New {
				var l []int64
				json.Unmarshal([]byte(first(v, "[]")), &l)
				var n int
				if err := h.Tx.QueryRow(h.R.Context(), "SELECT count(*) FROM users WHERE id=ANY($1)", l).Scan(&n); err != nil {
					return err
				}
				if len(l) == 0 || n != len(l) {
					return badField("people", "Choose at least one person.")
				}
			}
			return nil
		}, Done: func(h *hook) error { h.S.wakeTickets(); return nil }})
	define(&Resource{Name: "ticket_kinds", Label: "Categories", One: "category", Table: "ticket_kinds", Module: "crm", View: "tickets.view", Edit: "settings.edit", Order: "t.position,t.name", Empty: "Categories say what a ticket is about. They choose the team and show in the report where problems come from.",
		Extra:  "(SELECT count(*) FROM tickets x WHERE x.kind_id=t.id AND x.status<>'resolved' AND x.merged_into IS NULL) AS open",
		Fields: []Field{f("name", "Name", "text").R().L(), f("team_id", "Team", "ref").To("ticket_teams").L(), f("assignee_id", "Person", "ref").To("users").L().H("Every ticket of this category goes to this person."), f("priority", "Priority", "enum").E(prio...).D("").L().H("Empty: it stays as it is."), f("public", "Customers can choose it on the support page", "bool").D(true).L(), f("position", "Order", "int").D(0), f("enabled", "On", "bool").D(true).L()}})
	define(&Resource{Name: "ticket_targets", Label: "Answer times", One: "answer times", Table: "ticket_targets", Module: "crm", View: "tickets.view", Edit: "settings.edit", Order: "t.position,t.id", Empty: "Say how fast customers get an answer. The first line that fits a ticket counts.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("position", "Order", "int").D(0), f("enabled", "On", "bool").D(true).L(), f("conds", "Only when", "json").D([]any{}), f("times", "Times in hours", "json").D([]any{}).L(), f("schedule_id", "Count only these hours", "ref").To("schedules").L().H("Empty: day and night."),
			f("hold", "The time to solve stands still while a ticket is on hold", "bool").D(true), f("steps", "What happens", "json").D([]any{})},
		Before: targetBefore, Done: func(h *hook) error {
			h.S.DB.Sys.Exec(h.R.Context(), "UPDATE tickets SET dirty=true WHERE company_id=$1 AND status<>'resolved'", h.ID.Company)
			h.S.wakeTickets()
			return nil
		}})
	define(&Resource{Name: "ticket_rules", Label: "Ticket rules", One: "rule", Table: "ticket_rules", Module: "crm", View: "settings.edit", Edit: "settings.edit", Order: "t.position,t.id", Empty: "Rules sort new tickets by their words, their sender or anything else you know.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("position", "Order", "int").D(0), f("enabled", "On", "bool").D(true).L(), f("sources", "Came by", "tags").D([]string{}), f("words", "One of these words is in it", "tags").D([]string{}).L(), f("conds", "Only when", "json").D([]any{}),
			f("kind_id", "Category", "ref").To("ticket_kinds").L(), f("team_id", "Team", "ref").To("ticket_teams").L(), f("assignee_id", "Person", "ref").To("users").L(), f("priority", "Priority", "enum").E(prio...).D("").L(), f("tags", "Add tags", "tags").D([]string{}), f("last", "No other rule after this one", "bool").D(false)},
		Before: func(h *hook) error {
			if v := h.str("sources"); v != "" {
				var l []string
				json.Unmarshal([]byte(v), &l)
				for _, x := range l {
					if !slices.Contains(ticketSources, x) {
						return badField("sources", "This source does not exist: "+x)
					}
				}
			}
			return ticketConds(h)
		}})
}

func ticketConds(h *hook) error {
	v := h.str("conds")
	if v == "" {
		return nil
	}
	l, err := parseConds(v)
	if err != nil {
		return err
	}
	own, err := h.S.customFields(h.R.Context(), h.Tx, h.ID.Company)
	if err != nil {
		return err
	}
	n := 0
	if _, err = resources["tickets"].filter(l, own, 0, "UTC", func(any) string { n++; return fmt.Sprintf("$%d", n) }); err != nil {
		return err
	}
	if l == nil {
		h.Vals["conds"] = "[]"
	}
	return nil
}

type ticketTime struct {
	Priority string  `json:"priority"`
	First    float64 `json:"first"`
	Next     float64 `json:"next"`
	Solve    float64 `json:"solve"`
}

type ticketStep struct {
	At      string `json:"at"` // before or late
	Minutes int    `json:"minutes"`
	Do      string `json:"do"`
	User    int64  `json:"user_id"`
}

var ticketSteps = []string{"tell_person", "tell_team", "tell_lead", "tell_user", "give_user", "give_lead", "raise"}

func targetBefore(h *hook) error {
	if err := ticketConds(h); err != nil {
		return err
	}
	if v, ok := h.Vals["times"].(string); ok || h.New {
		var l []ticketTime
		if json.Unmarshal([]byte(first(v, "[]")), &l) != nil || len(l) == 0 {
			return badField("times", "Add a line for at least one priority.")
		}
		seen := map[string]bool{}
		for i := range l {
			if l[i].Priority != "" && !slices.Contains(priorities, l[i].Priority) || seen[l[i].Priority] {
				return badField("times", "Choose each priority once.")
			}
			seen[l[i].Priority] = true
			any := false
			for _, n := range []float64{l[i].First, l[i].Next, l[i].Solve} {
				if n < 0 || n > 8760 {
					return badField("times", "Enter hours from 0 to 8760. 0.5 is half an hour.")
				}
				any = any || n > 0
			}
			if !any {
				return badField("times", "Enter at least one time in each line.")
			}
		}
		b, _ := json.Marshal(l)
		h.Vals["times"] = string(b)
	}
	if v, ok := h.Vals["steps"].(string); ok {
		var l []ticketStep
		if json.Unmarshal([]byte(v), &l) != nil || len(l) > 20 {
			return badField("steps", "These steps could not be read.")
		}
		for i := range l {
			l[i].At = first(l[i].At, "before")
			if l[i].At != "before" && l[i].At != "late" || !slices.Contains(ticketSteps, l[i].Do) || l[i].Minutes < 0 || l[i].Minutes > 100000 {
				return badField("steps", "Choose in each step what happens and when.")
			}
			if strings.HasSuffix(l[i].Do, "_user") {
				var ok bool
				if h.Tx.QueryRow(h.R.Context(), "SELECT true FROM users WHERE id=$1", l[i].User).Scan(&ok); !ok {
					return badField("steps", "Choose the person of each step.")
				}
			}
		}
		b, _ := json.Marshal(l)
		if l == nil {
			b = []byte("[]")
		}
		h.Vals["steps"] = string(b)
	}
	return nil
}

// ── settings ──

type ticketSetup struct {
	Prefix     string  `json:"prefix"`
	Sender     string  `json:"sender"`
	Box        *int64  `json:"box_id"`
	Above      bool    `json:"above"`
	Confirm    bool    `json:"confirm"`
	ConfirmTxt string  `json:"confirm_text"`
	Solved     bool    `json:"solved"`
	SolvedTxt  string  `json:"solved_text"`
	Rate       bool    `json:"rate"`
	RateTxt    string  `json:"rate_text"`
	After      string  `json:"after_answer"`
	Reopen     int     `json:"reopen_days"`
	Remind     int     `json:"remind_days"`
	RemindTxt  string  `json:"remind_text"`
	Close      int     `json:"close_days"`
	Page       bool    `json:"page"`
	Code       string  `json:"page_code"`
	Title      string  `json:"page_title"`
	Intro      string  `json:"page_intro"`
	Thanks     string  `json:"page_thanks"`
	Phone      bool    `json:"page_phone"`
	Files      bool    `json:"page_files"`
	TimeOn     bool    `json:"time_on"`
	TimeBill   bool    `json:"time_bill"`
	TimeNeed   bool    `json:"time_need"`
	HourPrice  float64 `json:"hour_price"`
	URL        string  `json:"page_url" db:"-"`
}

const (
	confirmText = "Hello {{first_name}},\n\nthank you for your message. We have it under the number {{number}} and will answer you as soon as we can.\n\nIf you want to add something, just answer this email."
	solvedText  = "Hello {{first_name}},\n\nwe think that your request {{number}} is solved.\n\nIf something is still open, just answer this email."
	remindText  = "Hello {{first_name}},\n\nwe still wait for your answer to our last message about {{subject}}. We need it to go on."
	rateText    = "How did we do?"
)

func (s *Server) ticketSetup(ctx context.Context, q db.Querier, company int64) (t *ticketSetup, err error) {
	rows, err := q.Query(ctx, `INSERT INTO ticket_setup AS s(company_id) VALUES($1) ON CONFLICT(company_id) DO UPDATE SET prefix=s.prefix
		RETURNING prefix,sender,box_id,above,confirm,confirm_text,solved,solved_text,rate,rate_text,after_answer,reopen_days,remind_days,remind_text,close_days,page,page_code,page_title,page_intro,page_thanks,page_phone,page_files,time_on,time_bill,time_need,hour_price::float8`, company)
	if err != nil {
		return nil, err
	}
	t, err = pgx.CollectExactlyOneRow(rows, pgx.RowToAddrOfStructByPos[ticketSetup])
	if err == nil {
		t.URL = s.site(company) + "/support/" + t.Code
	}
	return
}

func (s *Server) ticketSetupSet(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	t, err := s.ticketSetup(ctx, s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	code := t.Code
	if err = body(r, t); err != nil {
		return nil, err
	}
	t.Prefix = strings.TrimSpace(t.Prefix)
	if !regexp.MustCompile(`^[A-Za-z#-]{0,8}$`).MatchString(t.Prefix) {
		return nil, badField("prefix", "Use up to 8 letters, # and -.")
	}
	if t.Sender != "company" && t.Sender != "person" {
		return nil, badField("sender", "Choose who the customer sees.")
	}
	if !slices.Contains([]string{"open", "waiting", "resolved"}, t.After) {
		return nil, badField("after_answer", "Choose the status after an answer.")
	}
	for k, v := range map[string]int{"reopen_days": t.Reopen, "remind_days": t.Remind, "close_days": t.Close} {
		if v < 0 || v > 365 {
			return nil, badField(k, "Enter 0 to 365 days.")
		}
	}
	if t.Close > 0 && t.Remind >= t.Close {
		return nil, badField("close_days", "Close it after the reminder, not before.")
	}
	for k, v := range map[string]string{"confirm_text": t.ConfirmTxt, "solved_text": t.SolvedTxt, "remind_text": t.RemindTxt, "page_intro": t.Intro, "page_thanks": t.Thanks} {
		if len(v) > 5000 {
			return nil, badField(k, "This text is too long.")
		}
	}
	if len(t.Title) > 200 || len(t.RateTxt) > 300 {
		return nil, badField("page_title", "This text is too long.")
	}
	if t.HourPrice < 0 || t.HourPrice > 1e9 {
		return nil, badField("hour_price", "Enter a price from 0.")
	}
	if t.Box != nil && *t.Box == 0 {
		t.Box = nil
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		if t.Box != nil {
			var ok bool
			if tx.QueryRow(ctx, "SELECT true FROM ticket_boxes WHERE id=$1", *t.Box).Scan(&ok); !ok {
				return badField("box_id", "This mailbox does not exist anymore.")
			}
		}
		_, err := tx.Exec(ctx, `UPDATE ticket_setup SET prefix=$2,sender=$3,box_id=$4,above=$5,confirm=$6,confirm_text=$7,solved=$8,solved_text=$9,rate=$10,rate_text=$11,after_answer=$12,reopen_days=$13,remind_days=$14,remind_text=$15,close_days=$16,page=$17,page_title=$18,page_intro=$19,page_thanks=$20,page_phone=$21,page_files=$22,time_on=$23,time_bill=$24,time_need=$25,hour_price=$26 WHERE company_id=$1`,
			id.Company, t.Prefix, t.Sender, t.Box, t.Above, t.Confirm, strings.TrimSpace(t.ConfirmTxt), t.Solved, strings.TrimSpace(t.SolvedTxt), t.Rate, strings.TrimSpace(t.RateTxt), t.After, t.Reopen, t.Remind, strings.TrimSpace(t.RemindTxt), t.Close, t.Page, strings.TrimSpace(t.Title), strings.TrimSpace(t.Intro), strings.TrimSpace(t.Thanks), t.Phone, t.Files, t.TimeOn, t.TimeBill, t.TimeNeed, t.HourPrice)
		if err == nil { // reminders may be due earlier now
			_, err = tx.Exec(ctx, "UPDATE tickets SET dirty=true WHERE status='waiting'")
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "ticket_setup", id.Company, nil)
	s.wakeTickets()
	t.Code, t.URL = code, s.site(id.Company)+"/support/"+code
	return t, nil
}

// ── the worker ──

func (s *Server) wakeTickets() {
	select {
	case s.ticketWake <- struct{}{}:
	default:
	}
}

type ticket struct {
	ID, Company, Number                                  int64
	Code, Subject, Body, Status, Priority, Source, Email string
	Cc, Tags                                             []string
	Kind, Team, Assignee, Contact, Box, Conv, Call, By   *int64
	Ready, FirstNeed, Unread                             bool
	Created, StatusAt, LastAt                            time.Time
	FirstAt, FirstDue, AskedAt, NextDue, ClockAt, Solve  *time.Time
	Worked                                               int
	Late                                                 []string
	Told                                                 map[string]any
	Reminded, Resolved                                   *time.Time
	Rating                                               *int
	Merged                                               *int64
	Prefix, ContactName, Person, PersonEmail             string
}

func (t *ticket) ref() string { return t.Prefix + itoa(t.Number) }

const ticketSQL = `SELECT t.id,t.company_id,t.number,t.code,t.subject,t.body,t.status,t.priority,t.source,t.email,t.cc,t.tags,t.kind_id,t.team_id,t.assignee_id,t.contact_id,t.box_id,t.conversation_id,t.call_id,t.made_by,t.ready,t.first_need,t.unread,t.created_at,t.status_at,t.last_at,
	t.first_at,t.first_due,t.asked_at,t.next_due,t.clock_at,t.solve_due,t.worked,t.late,t.told,t.reminded_at,t.resolved_at,t.rating::int,t.merged_into,coalesce((SELECT x.prefix FROM ticket_setup x WHERE x.company_id=t.company_id),'#'),
	coalesce((SELECT k.name FROM contacts k WHERE k.id=t.contact_id),''),coalesce((SELECT u.name FROM users u WHERE u.id=t.assignee_id),''),coalesce((SELECT u.email FROM users u WHERE u.id=t.assignee_id),'') FROM tickets t WHERE `

func getTicket(ctx context.Context, q db.Querier, where string, args ...any) (*ticket, error) {
	rows, err := q.Query(ctx, ticketSQL+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToAddrOfStructByPos[ticket])
}

// companyName is not in ticketSQL, because a company cannot read the table of the companies.
func (s *Server) companyName(ctx context.Context, company int64) (name string) {
	s.DB.Sys.QueryRow(ctx, "SELECT name FROM companies WHERE id=$1", company).Scan(&name)
	return
}

func (s *Server) ticketTick(ctx context.Context) {
	for range 50 {
		rows, err := s.DB.Sys.Query(ctx, `SELECT t.id,t.company_id FROM tickets t JOIN companies c ON c.id=t.company_id AND c.status IN ('active','trial') AND 'crm'=ANY(c.modules) WHERE t.dirty OR NOT t.ready OR t.look_at<=now() ORDER BY t.id LIMIT 200`)
		if err != nil {
			slog.Error("tickets", "err", err)
			return
		}
		type one struct{ ID, Company int64 }
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[one])
		if err != nil || len(list) == 0 {
			return
		}
		for _, x := range list {
			if err = s.ticketWork(ctx, x.Company, x.ID); err != nil {
				slog.Error("tickets", "id", x.ID, "err", err)
				s.DB.Sys.Exec(ctx, "UPDATE tickets SET dirty=false,ready=true,look_at=now()+interval '5 minutes' WHERE id=$1", x.ID) // it must not stop the others
			}
		}
	}
}

// ticketFits says whether the conditions of a rule or target hold for a ticket.
func (s *Server) ticketFits(ctx context.Context, tx pgx.Tx, company, id int64, raw json.RawMessage) (ok bool, err error) {
	conds, err := parseConds(string(raw))
	if err != nil || len(conds) == 0 {
		return err == nil, nil
	}
	own, err := s.customFields(ctx, tx, company)
	if err != nil {
		return false, err
	}
	args := []any{id}
	w, err := resources["tickets"].filter(conds, own, 0, s.zone(ctx, company), func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) })
	if err != nil { // a field was deleted since
		return false, nil
	}
	if len(w) == 0 {
		return true, nil
	}
	err = tx.QueryRow(ctx, "SELECT exists(SELECT 1 FROM tickets t WHERE t.id=$1 AND "+strings.Join(w, " AND ")+")", args...).Scan(&ok)
	return
}

// ticketWork sorts a new ticket and brings its times up to date.
func (s *Server) ticketWork(ctx context.Context, company, n int64) error {
	var after []func()
	err := s.DB.Tenant(ctx, company, func(tx pgx.Tx) error {
		t, err := getTicket(ctx, tx, "t.id=$1 FOR UPDATE OF t", n)
		if db.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		set, err := s.ticketSetup(ctx, tx, company)
		if err != nil {
			return err
		}
		fresh := !t.Ready
		if fresh {
			if err = s.ticketSort(ctx, tx, t); err != nil {
				return err
			}
			after = append(after, func() {
				if (t.Source == "email" || t.Source == "page" || t.Source == "api") && set.Confirm && t.Status != "resolved" {
					s.ticketAuto(ctx, t, first(set.ConfirmTxt, confirmText), "confirm")
				}
				s.Emit(company, "ticket.created", t.event())
			})
		}
		var again *time.Time // somebody may take it later
		if t.Assignee == nil && t.Team != nil && t.Status == "open" && t.Merged == nil {
			who, wait, err := s.ticketPerson(ctx, tx, *t.Team)
			if err != nil {
				return err
			}
			if who != 0 {
				if _, err = tx.Exec(ctx, "SELECT set_config('app.ticket_why','turn',true)"); err != nil {
					return err
				}
				if _, err = tx.Exec(ctx, "UPDATE tickets SET assignee_id=$2 WHERE id=$1", n, who); err != nil {
					return err
				}
				if t, err = getTicket(ctx, tx, "t.id=$1", n); err != nil {
					return err
				}
			} else if wait {
				x := time.Now().Add(time.Minute)
				again = &x
			}
		}
		now := time.Now()
		tg, h, err := s.ticketTarget(ctx, tx, t)
		if err != nil {
			return err
		}
		dues, steps := t.clock(tg, h, now)
		looks := []time.Time{}
		if again != nil {
			looks = append(looks, *again)
		}
		if t.Told == nil {
			t.Told = map[string]any{}
		}
		keep := map[string]any{}
		var acts []ticketStep
		if t.Status != "resolved" { // a missed target is told once, however often the clock stands still
			for k := range t.Told {
				if strings.HasPrefix(k, "late:first") || strings.HasPrefix(k, "late:solve") {
					keep[k] = true
				}
			}
		}
		for what, due := range dues {
			miss := "late:" + what // not the time itself: a higher priority moves it, and the steps must not run again
			if what == "next" {
				miss += ":" + itoa(t.AskedAt.Unix())
			}
			if !due.After(now) {
				if !slices.Contains(t.Late, what) {
					t.Late = append(t.Late, what)
				}
				if keep[miss] = true; t.Told[miss] == nil {
					if _, err = tx.Exec(ctx, "INSERT INTO ticket_items(company_id,ticket_id,kind,data) VALUES($1,$2,'event',jsonb_build_object('late',$3::text))", company, n, what); err != nil {
						return err
					}
					what, due := what, due
					after = append(after, func() {
						e := t.event()
						e["what"], e["due_at"] = what, due
						s.Emit(company, "ticket.late", e)
					})
				}
			} else {
				looks = append(looks, due)
			}
			for i, st := range steps {
				at := due.Add(time.Duration(st.Minutes) * time.Minute)
				if st.At == "before" {
					at = due.Add(-time.Duration(st.Minutes) * time.Minute)
				}
				k := fmt.Sprintf("%s:%d:%d", what, due.Unix(), i)
				if st.At == "late" {
					k = fmt.Sprintf("%s:%d", miss, i)
				}
				switch {
				case t.Told[k] != nil:
					keep[k] = true
				case at.After(now):
					looks = append(looks, at)
				default:
					keep[k] = true
					if st.At == "late" || due.After(now) { // no reminder of a target that is already missed
						acts = append(acts, st)
						if strings.HasPrefix(st.Do, "tell") {
							what, due, late := what, due, st.At == "late"
							after = append(after, func() { s.ticketStepTell(ctx, t, st, what, due, late) })
						}
					}
				}
			}
		}
		if t.Assignee != nil {
			keep["person"] = float64(*t.Assignee)
			if p, _ := t.Told["person"].(float64); int64(p) != *t.Assignee && t.Status != "resolved" {
				var by *int64 // nobody needs a note about what they did
				tx.QueryRow(ctx, "SELECT user_id FROM ticket_items WHERE ticket_id=$1 AND kind='event' AND data ? 'person' ORDER BY id DESC LIMIT 1", n).Scan(&by)
				if fresh && by == nil {
					by = t.By
				}
				if by == nil || *by != *t.Assignee {
					after = append(after, func() { s.ticketTell(ctx, t, *t.Assignee, "Ticket for you: "+t.ref()+" "+t.Subject) })
				}
			}
		}
		if t.Status == "resolved" && t.Merged == nil {
			k := fmt.Sprintf("solved:%d", t.StatusAt.Unix())
			if keep[k] = true; t.Told[k] == nil && !fresh {
				after = append(after, func() { s.ticketSolved(ctx, t, set) })
			}
		}
		if t.Status == "waiting" {
			day := func(n int) time.Time { return t.StatusAt.AddDate(0, 0, n) }
			if set.Remind > 0 && t.Reminded == nil {
				if at := day(set.Remind); at.After(now) {
					looks = append(looks, at)
				} else {
					t.Reminded = &now
					after = append(after, func() { s.ticketAuto(ctx, t, first(set.RemindTxt, remindText), "remind") })
				}
			}
			if set.Close > 0 {
				if at := day(set.Close); at.After(now) {
					looks = append(looks, at)
				} else {
					acts = append(acts, ticketStep{Do: "close"})
				}
			}
		}
		var look *time.Time
		for _, x := range looks {
			if look == nil || x.Before(*look) {
				look = &x
			}
		}
		told, _ := json.Marshal(keep)
		var target *int64
		if tg != nil {
			target = &tg.ID
		}
		if _, err = tx.Exec(ctx, "UPDATE tickets SET ready=true,dirty=false,look_at=$2,target_id=$3,first_due=$4,next_due=$5,solve_due=$6,worked=$7,clock_at=$8,late=$9,told=$10,reminded_at=$11 WHERE id=$1", n, look, target, t.FirstDue, t.NextDue, t.Solve, t.Worked, t.ClockAt, t.Late, told, t.Reminded); err != nil {
			return err
		}
		for _, a := range acts {
			q, args := "", []any{n}
			switch a.Do {
			case "give_user":
				q, args = "UPDATE tickets SET assignee_id=$2 WHERE id=$1", append(args, a.User)
			case "give_lead":
				q = "UPDATE tickets t SET assignee_id=m.lead_id FROM ticket_teams m WHERE t.id=$1 AND m.id=t.team_id AND m.lead_id IS NOT NULL"
			case "raise":
				q = "UPDATE tickets SET priority=CASE priority WHEN 'low' THEN 'normal' WHEN 'normal' THEN 'high' ELSE 'urgent' END WHERE id=$1"
			case "close":
				q = "UPDATE tickets SET status='resolved' WHERE id=$1"
			default:
				continue
			}
			if _, err = tx.Exec(ctx, "SELECT set_config('app.ticket_why',$1,true)", map[bool]string{true: "silence", false: "late"}[a.Do == "close"]); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, q, args...); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, f := range after {
		f()
	}
	s.ticketShow(company, n, 0)
	return nil
}

func (s *Server) ticketShow(company, n, by int64) {
	s.changed("tickets", company)
	s.Hub.ToPerm(company, "tickets.view", "ticket", M{"id": n, "by": by})
}

type ticketTarget struct {
	ID       int64
	Conds    json.RawMessage
	Times    []ticketTime
	Hold     bool
	Steps    []ticketStep
	Zone     string
	Weekly   map[string][][2]string
	Holidays []string
	Always   bool
	time     ticketTime
}

// ticketTarget finds the first target that fits. Without opening hours, every hour counts.
func (s *Server) ticketTarget(ctx context.Context, tx pgx.Tx, t *ticket) (*ticketTarget, *hours.Hours, error) {
	rows, err := tx.Query(ctx, "SELECT g.id,g.conds,g.times,g.hold,g.steps,coalesce(h.timezone,''),coalesce(h.weekly,'{}'),coalesce(special_days(h),'[]'),h.id IS NULL FROM ticket_targets g LEFT JOIN schedules h ON h.id=g.schedule_id WHERE g.enabled ORDER BY g.position,g.id")
	if err != nil {
		return nil, nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (g ticketTarget, err error) {
		err = r.Scan(&g.ID, &g.Conds, &g.Times, &g.Hold, &g.Steps, &g.Zone, &g.Weekly, &g.Holidays, &g.Always)
		return
	})
	if err != nil {
		return nil, nil, err
	}
	for i := range list {
		g := &list[i]
		at := slices.IndexFunc(g.Times, func(x ticketTime) bool { return x.Priority == t.Priority })
		if at < 0 {
			at = slices.IndexFunc(g.Times, func(x ticketTime) bool { return x.Priority == "" })
		}
		if at < 0 {
			continue
		}
		if ok, err := s.ticketFits(ctx, tx, t.Company, t.ID, g.Conds); err != nil {
			return nil, nil, err
		} else if !ok {
			continue
		}
		g.time = g.Times[at]
		if g.Always {
			return g, nil, nil
		}
		return g, hours.New(g.Zone, g.Weekly, g.Holidays), nil
	}
	return nil, nil, nil
}

// clock works out when the answers are due. The time to solve stands still while the customer must answer.
func (t *ticket) clock(g *ticketTarget, h *hours.Hours, now time.Time) (map[string]time.Time, []ticketStep) {
	add := func(at time.Time, hrs float64) *time.Time {
		d := time.Duration(hrs * float64(time.Hour))
		x := at.Add(d)
		if h != nil && d > 0 {
			x = h.Add(at, d)
		}
		return &x
	}
	between := func(a, b time.Time) int {
		if h != nil {
			return int(h.Between(a, b).Seconds())
		}
		return max(0, int(b.Sub(a).Seconds()))
	}
	runs := t.Merged == nil && (t.Status == "open" || t.Status == "hold" && g != nil && !g.Hold)
	if t.ClockAt != nil && !runs {
		t.Worked += between(*t.ClockAt, t.StatusAt)
		t.ClockAt = nil
	} else if t.ClockAt == nil && runs {
		at := t.StatusAt
		t.ClockAt = &at
	}
	firstDue := t.FirstDue
	t.FirstDue, t.NextDue, t.Solve = nil, nil, nil
	dues := map[string]time.Time{}
	if t.Status == "resolved" || t.Merged != nil {
		t.FirstDue = firstDue
		return dues, nil
	}
	if g == nil {
		return dues, nil
	}
	if t.FirstNeed && g.time.First > 0 {
		t.FirstDue = add(t.Created, g.time.First)
		if t.FirstAt == nil {
			dues["first"] = *t.FirstDue
		} else if t.FirstAt.After(*t.FirstDue) && !slices.Contains(t.Late, "first") {
			t.Late = append(t.Late, "first")
		}
	}
	if t.AskedAt != nil && g.time.Next > 0 {
		t.NextDue = add(*t.AskedAt, g.time.Next)
		dues["next"] = *t.NextDue
	}
	if t.ClockAt != nil && g.time.Solve > 0 {
		t.Solve = add(*t.ClockAt, g.time.Solve-float64(t.Worked)/3600)
		dues["solve"] = *t.Solve
	}
	return dues, g.Steps
}

// ticketSort finds the customer, the category, the team and the priority of a new ticket.
func (s *Server) ticketSort(ctx context.Context, tx pgx.Tx, t *ticket) error {
	if _, err := tx.Exec(ctx, "SELECT set_config('app.ticket_quiet','1',true)"); err != nil {
		return err
	}
	if t.Contact == nil && t.Email != "" {
		if _, err := tx.Exec(ctx, "UPDATE tickets SET contact_id=(SELECT id FROM contacts WHERE lower(email)=lower($2) ORDER BY id LIMIT 1) WHERE id=$1", t.ID, t.Email); err != nil {
			return err
		}
	}
	type change struct {
		Kind, Team, Person *int64
		Priority           string
		Tags               []string
	}
	apply := func(c change) error {
		if c.Tags == nil {
			c.Tags = []string{}
		}
		// What somebody chose by hand stays.
		_, err := tx.Exec(ctx, "UPDATE tickets SET kind_id=coalesce(kind_id,$2),team_id=coalesce(team_id,$3),assignee_id=coalesce(assignee_id,$4),priority=CASE WHEN priority='normal' AND $5<>'' THEN $5 ELSE priority END,tags=ARRAY(SELECT DISTINCT x FROM unnest(tags||$6::text[]) x) WHERE id=$1", t.ID, c.Kind, c.Team, c.Person, c.Priority, c.Tags)
		return err
	}
	rows, err := tx.Query(ctx, "SELECT id,name,sources,words,conds,kind_id,team_id,assignee_id,priority,tags,last FROM ticket_rules WHERE enabled ORDER BY position,id")
	if err != nil {
		return err
	}
	type rule struct {
		ID             int64
		Name           string
		Sources, Words []string
		Conds          json.RawMessage
		change
		Last bool
	}
	rules, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x rule, err error) {
		err = r.Scan(&x.ID, &x.Name, &x.Sources, &x.Words, &x.Conds, &x.Kind, &x.Team, &x.Person, &x.Priority, &x.Tags, &x.Last)
		return
	})
	if err != nil {
		return err
	}
	text, used := t.Subject+"\n"+t.Body, []string{}
	for _, r := range rules {
		if len(r.Sources) > 0 && !slices.Contains(r.Sources, t.Source) || len(r.Words) > 0 && !hasWord(text, r.Words) {
			continue
		}
		if ok, err := s.ticketFits(ctx, tx, t.Company, t.ID, r.Conds); err != nil {
			return err
		} else if !ok {
			continue
		}
		if err = apply(r.change); err != nil {
			return err
		}
		if used = append(used, r.Name); r.Last {
			break
		}
	}
	for _, q := range []string{"SELECT b.kind_id,b.team_id,NULL::bigint,'' FROM ticket_boxes b JOIN tickets t ON t.box_id=b.id WHERE t.id=$1", "SELECT NULL::bigint,k.team_id,k.assignee_id,k.priority FROM ticket_kinds k JOIN tickets t ON t.kind_id=k.id WHERE t.id=$1"} {
		var c change
		if err = tx.QueryRow(ctx, q, t.ID).Scan(&c.Kind, &c.Team, &c.Person, &c.Priority); err == nil {
			err = apply(c)
		}
		if err != nil && !db.NotFound(err) {
			return err
		}
	}
	if len(used) > 0 {
		if _, err = tx.Exec(ctx, "INSERT INTO ticket_items(company_id,ticket_id,kind,data) VALUES($1,$2,'event',jsonb_build_object('rules',$3::text[]))", t.Company, t.ID, used); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, "SELECT set_config('app.ticket_quiet','',true)"); err != nil {
		return err
	}
	x, err := getTicket(ctx, tx, "t.id=$1", t.ID)
	if err == nil {
		*t = *x
	}
	return err
}

// ticketPerson chooses who of a team gets the next ticket. wait: somebody may be free later.
func (s *Server) ticketPerson(ctx context.Context, tx pgx.Tx, team int64) (who int64, wait bool, err error) {
	var how string
	var present bool
	var most int
	var last *int64
	var people []int64
	if err = tx.QueryRow(ctx, "SELECT how,present,max_open,last_id,people FROM ticket_teams WHERE id=$1 FOR UPDATE", team).Scan(&how, &present, &most, &last, &people); err != nil || how == "none" {
		return 0, false, err
	}
	rows, err := tx.Query(ctx, "SELECT u.id,(SELECT count(*) FROM tickets t WHERE t.assignee_id=u.id AND t.status IN ('open','hold') AND t.merged_into IS NULL)::int,EXISTS (SELECT 1 FROM leaves v WHERE v.user_id=u.id AND v.state='approved' AND v.starts_at<=now() AND v.ends_at>now()) FROM users u WHERE u.id=ANY($1) AND u.status='active'", people)
	if err != nil {
		return
	}
	open := map[int64]int{}
	var id int64
	var n int
	var away bool
	if _, err = pgx.ForEachRow(rows, []any{&id, &n, &away}, func() error {
		if !away && (most == 0 || n < most) && (!present || s.Hub.Online(id)) {
			open[id] = n
		}
		return nil
	}); err != nil {
		return
	}
	at := 0
	if last != nil {
		at = slices.Index(people, *last) + 1
	}
	for i := range people { // the next one in the row; or of those with the fewest tickets
		p := people[(at+i)%len(people)]
		if n, ok := open[p]; ok && (who == 0 || how == "free" && n < open[who]) {
			who = p
			if how == "turns" {
				break
			}
		}
	}
	if who == 0 {
		return 0, true, nil
	}
	_, err = tx.Exec(ctx, "UPDATE ticket_teams SET last_id=$2 WHERE id=$1", team, who)
	return
}

// ── telling people ──

func (t *ticket) event() M {
	return M{"id": t.ID, "ticket_id": t.ID, "number": t.ref(), "subject": t.Subject, "status": t.Status, "priority": t.Priority, "source": t.Source, "contact_id": t.Contact, "name": t.ContactName, "email": t.Email, "kind_id": t.Kind, "team_id": t.Team, "user_id": t.Assignee, "user": t.Person}
}

func (s *Server) ticketLink(n int64) string { return s.Cfg.PublicURL + "/tickets/" + itoa(n) }

// ticketTell shows a note in the panel, or sends an email to somebody who is away.
func (s *Server) ticketTell(ctx context.Context, t *ticket, user int64, text string) {
	s.Hub.ToUser(user, "notice", M{"text": text, "ticket_id": t.ID})
	if s.Hub.Online(user) {
		return
	}
	var to string
	if s.DB.Sys.QueryRow(ctx, "SELECT email FROM users WHERE id=$1 AND company_id=$2 AND status='active' AND coalesce(prefs->'notify'->>'ticket','true')='true'", user, t.Company).Scan(&to) != nil {
		return
	}
	if err := s.mail(ctx, outMail{Company: t.Company, Kind: "ticket_note", To: to, User: user, Subject: text, Text: text + "\n\n" + strings.TrimSpace(t.ContactName+"\n"+cutRunes(t.Body, 600)), Button: "Open the ticket", Link: s.ticketLink(t.ID)}); err != nil && !errors.Is(err, errNoMail) {
		slog.Warn("email about a ticket", "err", err)
	}
}

func (s *Server) ticketStepTell(ctx context.Context, t *ticket, st ticketStep, what string, due time.Time, late bool) {
	name := map[string]string{"first": "the first answer", "next": "the next answer", "solve": "the solution"}[what]
	text := fmt.Sprintf("%s %s: %s is due at %s", t.ref(), t.Subject, name, due.In(hours.Zone(s.zone(ctx, t.Company))).Format("Monday 15:04"))
	if late {
		text = fmt.Sprintf("Late: %s for %s %s", name, t.ref(), t.Subject)
	}
	var to []int64
	switch st.Do {
	case "tell_user":
		to = []int64{st.User}
	case "tell_person":
		if t.Assignee != nil {
			to = []int64{*t.Assignee}
			break
		}
		fallthrough // nobody has it yet, so the team must know
	case "tell_team":
		s.DB.Sys.QueryRow(ctx, "SELECT people FROM ticket_teams WHERE id=$1", t.Team).Scan(&to)
	case "tell_lead":
		var lead *int64
		if s.DB.Sys.QueryRow(ctx, "SELECT lead_id FROM ticket_teams WHERE id=$1", t.Team).Scan(&lead); lead != nil {
			to = []int64{*lead}
		}
	}
	for _, u := range to {
		s.ticketTell(ctx, t, u, text)
	}
}

func (s *Server) ticketFill(ctx context.Context, t *ticket, text string) string {
	name, _, _ := strings.Cut(strings.TrimSpace(t.ContactName), " ")
	if strings.Contains(name, "@") || name == "" {
		text = regexp.MustCompile(` ?\{\{\s*first_name\s*\}\}`).ReplaceAllString(text, "")
	}
	return flow.Fill(text, map[string]string{"first_name": name, "name": t.ContactName, "number": t.ref(), "subject": t.Subject, "company": s.companyName(ctx, t.Company), "me": t.Person})
}

func (s *Server) ticketMac(n int64) string {
	return secure.HMACHex(string(s.Box.Derive("ticket-mail")), []byte(itoa(n)))[:20]
}
