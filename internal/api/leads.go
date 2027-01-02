package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/jackc/pgx/v5"
)

// New contacts without an owner wait in lead_waiting. A rule of the company gives each of them to a person, and watches that somebody gets in touch in time.

var leadSources = []string{"call", "whatsapp", "messenger", "instagram", "webchat", "telegram", "line", "viber", "own", "sms", "leadads", "order", "email", "api", "manual", "import"}

// leadSource is where a contact comes from, by the channel of the chat.
func leadSource(channel string) string {
	return first(map[string]string{"facebook": "messenger", "web": "webchat"}[channel], channel)
}

type leadPerson struct {
	User   int64 `json:"user_id"`
	Weight int   `json:"weight"`
}

func init() {
	define(&Resource{Name: "lead_rules", Label: "Lead rules", One: "rule", Table: "lead_rules", Module: "crm", View: "settings.edit", Edit: "settings.edit", Order: "t.position,t.id", Empty: "Without a rule, new contacts have no owner until somebody takes them.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("position", "Order", "int").D(0), f("enabled", "On", "bool").D(true).L(), f("sources", "Where the lead comes from", "tags").D([]string{}), f("conds", "Only when", "json").D([]any{}), f("people", "Who gets them", "json").D([]any{}),
			f("how", "How they are shared", "enum").E("turns", "free").D("turns").L(), f("present", "Only people who have the panel open", "bool").D(false), f("max_open", "Most open leads for each person", "int").H("0 means no limit. A person with more open leads gets no new ones.").D(0).B(0, 10000), f("minutes", "Time to get in touch, in minutes", "int").H("0 means no limit. A call, a message, an email, a note or a new stage counts.").D(0).B(0, 14400).L(),
			f("late", "When nobody does", "enum").E("next", "tell").D("next"), f("tell_user_id", "Who is told", "ref").To("users"), f("schedule_id", "Count only these hours", "ref").To("schedules"), f("task", "Add a task to call", "bool").D(true), f("email", "Send an email too", "bool").D(false)},
		Before: func(h *hook) error {
			if v := h.str("sources"); v != "" {
				var l []string
				json.Unmarshal([]byte(v), &l)
				for _, x := range l {
					if !slices.Contains(leadSources, x) {
						return badField("sources", "This source does not exist: "+x)
					}
				}
			}
			if v := h.str("conds"); v != "" {
				l, err := parseConds(v)
				if err != nil {
					return err
				}
				own, err := h.S.customFields(h.R.Context(), h.Tx, h.ID.Company)
				if err != nil {
					return err
				}
				n := 0
				if _, err = resources["contacts"].filter(l, own, 0, "UTC", func(any) string { n++; return fmt.Sprintf("$%d", n) }); err != nil {
					return err
				}
				if l == nil {
					h.Vals["conds"] = "[]"
				}
			}
			if v, ok := h.Vals["people"].(string); ok || h.New {
				var l []leadPerson
				if json.Unmarshal([]byte(first(v, "[]")), &l) != nil || len(l) == 0 || len(l) > 500 {
					return badField("people", "Choose at least one person.")
				}
				seen := map[int64]bool{}
				for i := range l {
					if l[i].Weight == 0 {
						l[i].Weight = 1
					}
					if l[i].User == 0 {
						return badField("people", "Choose a person in each line.")
					}
					if l[i].Weight < 1 || l[i].Weight > 20 || seen[l[i].User] {
						return badField("people", "Choose each person once, with a share from 1 to 20.")
					}
					seen[l[i].User] = true
					var ok bool
					if h.Tx.QueryRow(h.R.Context(), "SELECT true FROM users WHERE id=$1", l[i].User).Scan(&ok); !ok {
						return badField("people", "One of these people does not exist anymore.")
					}
				}
				b, _ := json.Marshal(l)
				h.Vals["people"] = string(b)
			}
			return nil
		}})
}

type leadRule struct {
	ID       int64
	Name     string
	Sources  []string
	Conds    json.RawMessage
	People   []leadPerson
	How      string
	Turn     map[string]int
	Present  bool
	MaxOpen  int
	Minutes  int
	Task     bool
	Email    bool
	Zone     string
	Weekly   map[string][][2]string
	Holidays []string
}

const leadRuleSQL = `SELECT r.id,r.name,r.sources,r.conds,r.people,r.how,r.turn,r.present,r.max_open,r.minutes,r.task,r.email,coalesce(h.timezone,''),coalesce(h.weekly,'{}'),coalesce(special_days(h),'[]') FROM lead_rules r LEFT JOIN schedules h ON h.id=r.schedule_id `

type givenLead struct {
	Contact, User, Rule        int64
	Name, Phone, Person, Email string
	RuleName                   string
	Mail                       bool
	Due                        *time.Time
}

var errNobody = errors.New("nobody can take this lead now")

// giveLead finds the rule and the person for a contact. Without a matching rule it gives back nil.
func (s *Server) giveLead(ctx context.Context, company, contact, rule int64, why string) (g *givenLead, err error) {
	err = s.DB.Tenant(ctx, company, func(tx pgx.Tx) error {
		var source, name, phone string
		var owner *int64
		if err := tx.QueryRow(ctx, "SELECT source,name,phone,owner_id FROM contacts WHERE id=$1 FOR UPDATE", contact).Scan(&source, &name, &phone, &owner); err != nil {
			if db.NotFound(err) {
				return nil
			}
			return err
		}
		if owner != nil && rule == 0 {
			return nil
		}
		where, args := "WHERE r.enabled ORDER BY r.position,r.id FOR UPDATE OF r", []any{}
		if rule != 0 {
			where, args = "WHERE r.id=$1 FOR UPDATE OF r", []any{rule}
		}
		rows, err := tx.Query(ctx, leadRuleSQL+where, args...)
		if err != nil {
			return err
		}
		rules, err := pgx.CollectRows(rows, pgx.RowToStructByPos[leadRule])
		if err != nil {
			return err
		}
		var own []customField
		for i := range rules {
			ru := &rules[i]
			if rule == 0 {
				if len(ru.Sources) == 0 && (source == "import" || source == "manual" || source == "email") || len(ru.Sources) > 0 && !slices.Contains(ru.Sources, source) {
					continue
				}
				if conds, err := parseConds(string(ru.Conds)); err != nil {
					continue
				} else if len(conds) > 0 {
					if own == nil {
						if own, err = s.customFields(ctx, tx, company); err != nil {
							return err
						}
					}
					args := []any{contact}
					w, err := resources["contacts"].filter(conds, own, 0, s.zone(ctx, company), func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) })
					if err != nil { // a field was deleted since
						slog.Warn("lead rule", "rule", ru.ID, "err", err)
						continue
					}
					var ok bool
					if err = tx.QueryRow(ctx, "SELECT exists(SELECT 1 FROM contacts t WHERE t.id=$1 AND "+strings.Join(w, " AND ")+")", args...).Scan(&ok); err != nil {
						return err
					}
					if !ok {
						continue
					}
				}
			}
			user, err := s.leadPerson(ctx, tx, ru, contact, why == "late")
			if err != nil {
				return err
			}
			g = &givenLead{Contact: contact, User: user, Rule: ru.ID, Name: name, Phone: phone, RuleName: ru.Name, Mail: ru.Email}
			due := ""
			if ru.Minutes > 0 {
				t := hours.New(ru.Zone, ru.Weekly, ru.Holidays).Add(time.Now(), time.Duration(ru.Minutes)*time.Minute)
				g.Due, due = &t, t.Format(time.RFC3339Nano)
			}
			if _, err = tx.Exec(ctx, "SELECT set_config('app.lead_why',$1,true),set_config('app.lead_rule',$2,true),set_config('app.lead_due',$3,true)", why, itoa(ru.ID), due); err != nil {
				return err
			}
			if owner != nil && *owner == user { // shared out again by hand, and it stays where it was
				if _, err = tx.Exec(ctx, "DELETE FROM lead_waiting WHERE contact_id=$1", contact); err != nil {
					return err
				}
			}
			for _, q := range []string{"UPDATE contacts SET owner_id=$2 WHERE id=$1", "UPDATE deals SET owner_id=$2 WHERE contact_id=$1 AND owner_id IS NULL", "UPDATE tasks SET assignee_id=$2 WHERE contact_id=$1 AND done_at IS NULL AND lead_rule_id IS NOT NULL"} {
				if _, err = tx.Exec(ctx, q, contact, user); err != nil {
					return err
				}
			}
			if ru.Task {
				at := time.Now()
				if g.Due != nil {
					at = *g.Due
				}
				if _, err = tx.Exec(ctx, "INSERT INTO tasks(company_id,title,kind,due_at,contact_id,assignee_id,lead_rule_id) SELECT $1,$2,'call',$3,$4,$5,$6 WHERE NOT EXISTS (SELECT 1 FROM tasks WHERE contact_id=$4 AND done_at IS NULL AND lead_rule_id IS NOT NULL)", company, "New lead: "+name, at, contact, user, ru.ID); err != nil {
					return err
				}
				if _, err = tx.Exec(ctx, "UPDATE tasks SET due_at=$2 WHERE contact_id=$1 AND done_at IS NULL AND lead_rule_id IS NOT NULL", contact, at); err != nil {
					return err
				}
			}
			turn, _ := json.Marshal(ru.Turn)
			if _, err = tx.Exec(ctx, "UPDATE lead_rules SET turn=$2 WHERE id=$1", ru.ID, turn); err != nil {
				return err
			}
			return tx.QueryRow(ctx, "SELECT name,email FROM users WHERE id=$1", user).Scan(&g.Person, &g.Email)
		}
		return nil
	})
	if err != nil {
		g = nil
	}
	return
}

// leadPerson chooses who gets the next lead of a rule, and moves the turns on.
func (s *Server) leadPerson(ctx context.Context, tx pgx.Tx, ru *leadRule, contact int64, others bool) (int64, error) {
	ids := []int64{}
	for _, p := range ru.People {
		ids = append(ids, p.User)
	}
	rows, err := tx.Query(ctx, "SELECT u.id,(SELECT count(*) FROM contacts k WHERE k.owner_id=u.id AND k.status IN ('new','contacted')) FROM users u WHERE u.id=ANY($1) AND u.status='active' AND NOT EXISTS (SELECT 1 FROM leaves v WHERE v.user_id=u.id AND v.state='approved' AND v.starts_at<=now() AND v.ends_at>now()) AND NOT ($2 AND EXISTS (SELECT 1 FROM lead_log l WHERE l.contact_id=$3 AND l.user_id=u.id AND l.at>now()-interval '30 days'))", ids, others, contact)
	if err != nil {
		return 0, err
	}
	type one struct {
		ID   int64
		Open int
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[one])
	if err != nil {
		return 0, err
	}
	open := map[int64]int{}
	for _, x := range list {
		if (ru.MaxOpen == 0 || x.Open < ru.MaxOpen) && (!ru.Present || s.Hub.Online(x.ID)) {
			open[x.ID] = x.Open
		}
	}
	user := ru.next(open)
	if user == 0 {
		return 0, errNobody
	}
	return user, nil
}

// next takes the person with the fewest open leads, or the one whose turn it is. People who are away do not catch up later.
func (ru *leadRule) next(open map[int64]int) (user int64) {
	if ru.Turn == nil {
		ru.Turn = map[string]int{}
	}
	sum, best, load := 0, 0, 0.0
	for _, p := range ru.People {
		n, ok := open[p.User]
		if !ok {
			continue
		}
		w := max(p.Weight, 1)
		if ru.How == "free" {
			if l := float64(n) / float64(w); user == 0 || l < load {
				user, load = p.User, l
			}
			continue
		}
		sum += w
		ru.Turn[itoa(p.User)] += w
		if t := ru.Turn[itoa(p.User)]; user == 0 || t > best {
			user, best = p.User, t
		}
	}
	if user != 0 && ru.How != "free" {
		ru.Turn[itoa(user)] -= sum
	}
	return
}

// tellLead tells the person about the new lead.
func (s *Server) tellLead(ctx context.Context, company int64, g *givenLead, why string) {
	text := "New lead for you: " + first(g.Name, g.Phone)
	if g.Due != nil {
		text += ". Get in touch by " + g.Due.In(hours.Zone(s.zone(ctx, company))).Format("Monday 15:04")
	}
	s.Hub.ToUser(g.User, "notice", M{"text": text, "contact_id": g.Contact})
	s.changed("contacts", company)
	s.changed("tasks", company)
	s.Emit(company, "lead.assigned", M{"contact_id": g.Contact, "name": g.Name, "phone": g.Phone, "user_id": g.User, "user": g.Person, "rule": g.RuleName, "why": why, "due_at": g.Due})
	if g.Mail {
		if err := s.mail(ctx, outMail{Company: company, Kind: "lead", To: g.Email, User: g.User, Contact: g.Contact, Subject: "New lead: " + first(g.Name, g.Phone), Text: text + ".\n\n" + strings.TrimSpace(g.Name+"\n"+g.Phone), Button: "Open the contact", Link: s.Cfg.PublicURL + "/contacts/" + itoa(g.Contact)}); err != nil && !errors.Is(err, errNoMail) {
			slog.Warn("email about a lead", "err", err)
		}
	}
}

func (s *Server) leadTick(ctx context.Context) {
	for {
		rows, err := s.DB.Sys.Query(ctx, `UPDATE lead_waiting w SET next_at=now()+interval '30 seconds' FROM companies c WHERE w.contact_id = ANY(ARRAY(SELECT contact_id FROM lead_waiting WHERE next_at<=now() ORDER BY next_at,contact_id LIMIT 100 FOR UPDATE SKIP LOCKED)) AND c.id=w.company_id
			RETURNING w.contact_id,w.company_id,coalesce(w.rule_id,0),c.status IN ('active','trial') AND 'crm'=ANY(c.modules)`)
		if err != nil {
			slog.Error("leads", "err", err)
			return
		}
		type wait struct {
			Contact, Company, Rule int64
			On                     bool
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[wait])
		if err != nil || len(list) == 0 {
			break
		}
		slices.SortFunc(list, func(a, b wait) int { return int(a.Contact - b.Contact) }) // first come, first served
		for _, w := range list {
			var g *givenLead
			if w.On {
				g, err = s.giveLead(ctx, w.Company, w.Contact, w.Rule, "rule")
				if errors.Is(err, errNobody) {
					s.DB.Sys.Exec(ctx, "UPDATE lead_waiting SET held=true WHERE contact_id=$1", w.Contact)
					continue
				}
				if err != nil {
					slog.Error("leads", "contact", w.Contact, "err", err)
					continue
				}
			}
			if g == nil {
				s.DB.Sys.Exec(ctx, "DELETE FROM lead_waiting WHERE contact_id=$1", w.Contact)
				continue
			}
			s.tellLead(ctx, w.Company, g, "rule")
		}
		if len(list) < 100 {
			break
		}
	}
	// The first call, message, email, note or meeting after a lead was given counts as getting in touch.
	if _, err := s.DB.Sys.Exec(ctx, `WITH t AS (UPDATE lead_log l SET touched_at=x.at FROM (SELECT l.id,least(
			(SELECT min(c.started_at) FROM calls c WHERE c.contact_id=l.contact_id AND c.agent_id IS NOT NULL AND c.started_at>=l.at AND (c.direction='outbound' OR c.connected_at IS NOT NULL)),
			(SELECT min(m.created_at) FROM messages m JOIN conversations v ON v.id=m.conversation_id WHERE v.contact_id=l.contact_id AND m.direction='out' AND m.user_id IS NOT NULL AND m.created_at>=l.at),
			(SELECT min(e.created_at) FROM emails e WHERE e.contact_id=l.contact_id AND e.by_user_id IS NOT NULL AND e.created_at>=l.at),
			(SELECT min(n.created_at) FROM notes n WHERE n.contact_id=l.contact_id AND n.user_id IS NOT NULL AND n.created_at>=l.at),
			(SELECT min(m.created_at) FROM meetings m WHERE m.contact_id=l.contact_id AND m.created_by IS NOT NULL AND m.created_at>=l.at)) AS at
			FROM lead_log l WHERE l.touched_at IS NULL AND l.ended_at IS NULL AND l.at>now()-interval '30 days') x WHERE l.id=x.id AND x.at IS NOT NULL RETURNING l.contact_id,l.touched_at)
		UPDATE tasks k SET done_at=t.touched_at FROM t WHERE k.contact_id=t.contact_id AND k.lead_rule_id IS NOT NULL AND k.done_at IS NULL`); err != nil {
		slog.Error("leads", "err", err)
	}
	rows, err := s.DB.Sys.Query(ctx, `UPDATE lead_log l SET late_at=now() FROM contacts k,lead_rules r WHERE l.due_at<now() AND l.touched_at IS NULL AND l.ended_at IS NULL AND l.late_at IS NULL AND l.at>now()-interval '30 days' AND k.id=l.contact_id AND r.id=l.rule_id
		RETURNING l.company_id,l.contact_id,l.rule_id,k.name,k.phone,coalesce((SELECT name FROM users u WHERE u.id=l.user_id),''),r.late,coalesce(r.tell_user_id,0),r.email,r.name`)
	if err != nil {
		slog.Error("leads", "err", err)
		return
	}
	type late struct {
		Company, Contact, Rule    int64
		Name, Phone, Person, Then string
		Tell                      int64
		Mail                      bool
		RuleName                  string
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[late])
	if err != nil {
		slog.Error("leads", "err", err)
		return
	}
	for _, l := range list {
		s.Emit(l.Company, "lead.late", M{"contact_id": l.Contact, "name": l.Name, "phone": l.Phone, "user": l.Person, "rule": l.RuleName})
		if l.Then == "next" {
			if g, err := s.giveLead(ctx, l.Company, l.Contact, l.Rule, "late"); err == nil && g != nil {
				s.tellLead(ctx, l.Company, g, "late")
				continue
			} else if err != nil && !errors.Is(err, errNobody) {
				slog.Error("leads", "contact", l.Contact, "err", err)
			}
		}
		text := "Nobody has called " + first(l.Name, l.Phone) + " yet. The lead is with " + first(l.Person, "nobody") + "."
		if l.Tell == 0 {
			s.Hub.ToPerm(l.Company, "settings.edit", "notice", M{"text": text, "contact_id": l.Contact, "kind": "error"})
			continue
		}
		s.Hub.ToUser(l.Tell, "notice", M{"text": text, "contact_id": l.Contact, "kind": "error"})
		if l.Mail {
			var to string
			if s.DB.Sys.QueryRow(ctx, "SELECT email FROM users WHERE id=$1 AND status='active'", l.Tell).Scan(&to) == nil {
				s.mail(ctx, outMail{Company: l.Company, Kind: "lead", To: to, User: l.Tell, Contact: l.Contact, Subject: "This lead still waits: " + first(l.Name, l.Phone), Text: text, Button: "Open the contact", Link: s.Cfg.PublicURL + "/contacts/" + itoa(l.Contact)})
			}
		}
	}
}

// ── many rows at once ──

type picked struct {
	IDs []int64        `json:"ids"`
	All bool           `json:"all"` // everything that the list with these filters shows
	Set map[string]any `json:"set"`
	Add map[string]any `json:"add"` // tags to add
	Cut map[string]any `json:"cut"` // tags to take away
	Del bool           `json:"delete"`
}

const bulkMax = 5000

func (s *Server) pick(r *http.Request, id *Ident, res *Resource, in *picked) ([]int64, error) {
	if !in.All && len(in.IDs) == 0 {
		return nil, bad("Choose at least one line.")
	}
	where, args, _, err := s.where(r, id, res)
	if err != nil {
		return nil, err
	}
	if !in.All {
		args = append(args, in.IDs)
		where = append(where, fmt.Sprintf("t.id=ANY($%d)", len(args)))
	}
	var out []int64
	err = s.within(r, id, res, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), fmt.Sprintf("SELECT t.id FROM %s t WHERE %s ORDER BY t.id LIMIT %d", res.Table, strings.Join(where, " AND "), bulkMax+1), args...)
		if err == nil {
			out, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		}
		return err
	})
	if err == nil && len(out) > bulkMax {
		err = bad("This is more than 5,000 lines. Use a filter to make the list shorter.")
	}
	return out, err
}

func (s *Server) bulk(r *http.Request, id *Ident) (any, error) {
	res, err := s.res(r, id, true)
	if err != nil {
		return nil, err
	}
	var in picked
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if !in.Del && len(in.Set)+len(in.Add)+len(in.Cut) == 0 {
		return nil, bad("Choose what to change.")
	}
	for _, m := range []map[string]any{in.Add, in.Cut} {
		for k, v := range m {
			if f := res.field(k); f == nil || f.Kind != "tags" || f.Read {
				return nil, badField(k, "Only tags can be added or taken away.")
			} else if l, ok := v.([]any); !ok || len(l) > 50 {
				return nil, badField(k, "Give a list of tags.")
			}
		}
	}
	ids, err := s.pick(r, id, res, &in)
	if err != nil {
		return nil, err
	}
	done, failed, why, bin := 0, 0, "", []int64{}
	for _, n := range ids {
		if in.Del {
			var b int64
			if b, err = s.removeRow(r, id, res, n); b > 0 {
				bin = append(bin, b)
			}
		} else {
			set := map[string]any{}
			for k, v := range in.Set {
				set[k] = v
			}
			if err = s.bulkTags(r, id, res, n, &in, set); err == nil {
				_, err = s.saveRow(r, id, res, n, set)
			}
		}
		if err == nil {
			done++
			continue
		}
		if r.Context().Err() != nil {
			return nil, err
		}
		if failed++; why == "" {
			why = explain(err).Message
		}
	}
	return M{"done": done, "failed": failed, "why": why, "bin": bin}, nil
}

func (s *Server) bulkTags(r *http.Request, id *Ident, res *Resource, n int64, in *picked, set map[string]any) error {
	keys := map[string]bool{}
	for k := range in.Add {
		keys[k] = true
	}
	for k := range in.Cut {
		keys[k] = true
	}
	for k := range keys {
		var have []string
		if err := s.within(r, id, res, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), "SELECT "+k+" FROM "+res.Table+" WHERE id=$1", n).Scan(&have)
		}); err != nil {
			return err
		}
		out := []any{}
		cut, _ := in.Cut[k].([]any)
		for _, t := range have {
			if !slices.Contains(cut, any(t)) {
				out = append(out, t)
			}
		}
		add, _ := in.Add[k].([]any)
		for _, t := range add {
			if !slices.Contains(out, t) {
				out = append(out, t)
			}
		}
		set[k] = out
	}
	return nil
}

// ── panel ──

func (s *Server) leadRoutes() {
	h := s.handle
	h("POST /api/r/{res}/bulk", "self", s.bulk)
	h("POST /api/leads/share/{rule}", "contacts.edit", func(r *http.Request, id *Ident) (any, error) {
		if !id.moduleOn("crm") {
			return nil, forbidden()
		}
		rule, err := pathID(r, "rule")
		if err != nil {
			return nil, err
		}
		var in picked
		if err = body(r, &in); err != nil {
			return nil, err
		}
		ids, err := s.pick(r, id, resources["contacts"], &in)
		if err != nil {
			return nil, err
		}
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			var ok bool
			if tx.QueryRow(r.Context(), "SELECT true FROM lead_rules WHERE id=$1", rule).Scan(&ok); !ok {
				return notFound()
			}
			_, err := tx.Exec(r.Context(), "INSERT INTO lead_waiting(contact_id,company_id,rule_id) SELECT unnest($1::bigint[]),$2,$3 ON CONFLICT (contact_id) DO UPDATE SET rule_id=$3,next_at=now(),held=false", ids, id.Company, rule)
			return err
		})
		s.audit(r, id, "shared out", "contacts", nil, M{"rule": rule, "contacts": len(ids)})
		select {
		case s.leadWake <- struct{}{}:
		default:
		}
		return M{"done": len(ids)}, err
	})
	h("GET /api/leads/rules", "contacts.edit", func(r *http.Request, id *Ident) (any, error) { // for the choice in the list of contacts
		if !id.moduleOn("crm") {
			return []any{}, nil
		}
		var out json.RawMessage
		err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
			out, err = db.List(r.Context(), tx, "SELECT id,name FROM lead_rules ORDER BY position,id")
			return
		})
		return out, err
	})
	h("GET /api/leads/state", "settings.edit", func(r *http.Request, id *Ident) (any, error) {
		if !id.moduleOn("crm") {
			return nil, forbidden()
		}
		out := M{}
		var people []struct {
			ID     int64  `json:"id"`
			Name   string `json:"name"`
			Status string `json:"status"`
			Open   int    `json:"open"`
			Here   bool   `json:"here"`
		}
		err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
			ctx := r.Context()
			if out["waiting"], err = db.One(ctx, tx, "SELECT count(*) FILTER (WHERE held) AS held,count(*) AS n,min(created_at) FILTER (WHERE held) AS since FROM lead_waiting"); err != nil {
				return
			}
			if out["rules"], err = db.List(ctx, tx, `SELECT r.id,count(l.id) AS given,count(l.id) FILTER (WHERE l.at>now()-interval '1 day') AS today,count(l.touched_at) AS touched,count(l.late_at) AS late,coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM l.touched_at-l.at)),0)::int AS wait
				FROM lead_rules r LEFT JOIN lead_log l ON l.rule_id=r.id AND l.at>now()-interval '30 days' GROUP BY r.id`); err != nil {
				return
			}
			rows, err := tx.Query(ctx, "SELECT u.id,u.name,u.status,(SELECT count(*) FROM contacts k WHERE k.owner_id=u.id AND k.status IN ('new','contacted'))::int,false FROM users u WHERE u.id IN (SELECT (p->>'user_id')::bigint FROM lead_rules,jsonb_array_elements(people) p) ORDER BY u.name")
			if err == nil {
				people, err = pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
					ID     int64  `json:"id"`
					Name   string `json:"name"`
					Status string `json:"status"`
					Open   int    `json:"open"`
					Here   bool   `json:"here"`
				}])
			}
			return err
		})
		for i := range people {
			people[i].Here = s.Hub.Online(people[i].ID)
		}
		out["people"] = people
		return out, err
	})
}

func leadReport(sp span, one, list query, grid func(cols, table, at, where string) string) {
	one("totals", `SELECT (SELECT count(*) FROM contacts WHERE created_at>=$1 AND created_at<$2) AS n,(SELECT count(*) FROM contacts WHERE created_at>=$1 AND created_at<$2 AND status='customer') AS won,count(*) AS given,count(touched_at) AS touched,count(late_at) AS late,count(due_at) AS timed,
		coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM touched_at-at)),0)::int AS wait,(SELECT count(*) FROM lead_waiting WHERE held) AS held FROM lead_log WHERE at>=$1 AND at<$2`, sp.from, sp.to)
	list("series", grid("count(x.id) AS n", "contacts", "created_at", ""), sp.from, sp.to, sp.tz)
	list("sources", `SELECT k.source AS name,count(*) AS n,count(*) FILTER (WHERE k.status='customer') AS customers,count(*) FILTER (WHERE k.owner_id IS NULL) AS free,coalesce(sum(d.won),0)::float8 AS won FROM contacts k LEFT JOIN LATERAL (SELECT sum(`+atHome("d")+`) AS won FROM deals d JOIN stages g ON g.id=d.stage_id AND g.kind='won' WHERE d.contact_id=k.id) d ON true
		WHERE k.created_at>=$1 AND k.created_at<$2 GROUP BY 1 ORDER BY 2 DESC`, sp.from, sp.to)
	list("rows", `SELECT u.name,count(*) AS given,count(l.touched_at) AS touched,count(l.late_at) AS late,coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM l.touched_at-l.at)),0)::int AS wait,count(DISTINCT l.contact_id) FILTER (WHERE k.status='customer' AND k.owner_id=u.id) AS customers
		FROM lead_log l JOIN users u ON u.id=l.user_id JOIN contacts k ON k.id=l.contact_id WHERE l.at>=$1 AND l.at<$2 GROUP BY u.id ORDER BY 2 DESC`, sp.from, sp.to)
	// How fast somebody got in touch, and what became of it.
	list("speed", `SELECT b.name,count(k.id) AS n,count(k.id) FILTER (WHERE k.status IN ('qualified','customer')) AS good FROM (VALUES (1,'Within 5 minutes',0,300),(2,'5 to 30 minutes',300,1800),(3,'30 minutes to 4 hours',1800,14400),(4,'4 hours to a day',14400,86400),(5,'Later than a day',86400,2147483647)) b(p,name,a,z)
		LEFT JOIN (SELECT DISTINCT ON (contact_id) contact_id,extract(epoch FROM touched_at-at) AS s FROM lead_log WHERE at>=$1 AND at<$2 AND touched_at IS NOT NULL ORDER BY contact_id,id) l ON l.s>=b.a AND l.s<b.z LEFT JOIN contacts k ON k.id=l.contact_id GROUP BY b.p,b.name ORDER BY b.p`, sp.from, sp.to)
}
