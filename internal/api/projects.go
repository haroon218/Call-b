package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// Projects are what happens after the sale. A template says which steps there are and what to do in each of them. A project starts by hand,
// from a won deal, from an automation or from another program. A step is done when all its tasks are, and then the next people hear of it.
// Hours and finished steps become invoices.

const (
	projSee  = "projects.view"
	projEdit = "projects.edit"
)

// projStep is one step of a template. The tasks stand below each other, one in each line.
type projStep struct {
	Name  string  `json:"name"`
	Days  int     `json:"days"`
	Share float64 `json:"share"`
	Tasks string  `json:"tasks"`
}

var taskHours = regexp.MustCompile(`^(.*\S)\s*\((\d{1,3}(?:[.,]\d{1,2})?)\s*h\)$`)

// taskLine reads “Measure the rooms (2 h)”.
func taskLine(v string) (title string, hours *float64) {
	if m := taskHours.FindStringSubmatch(v); m != nil {
		if n, err := strconv.ParseFloat(strings.Replace(m[2], ",", ".", 1), 64); err == nil {
			return m[1], &n
		}
	}
	return v, nil
}

func (p projStep) lines() (l []string) {
	for _, x := range strings.Split(p.Tasks, "\n") {
		if x = line(x); x != "" {
			l = append(l, x)
		}
	}
	return
}

func checkProjSteps(raw string) (string, error) {
	var l []projStep
	if raw == "" {
		raw = "[]"
	}
	if json.Unmarshal([]byte(raw), &l) != nil {
		return "", badField("steps", "These steps cannot be read.")
	}
	if len(l) > 40 {
		return "", badField("steps", "A project has at most 40 steps.")
	}
	sum := 0.0
	for i := range l {
		p, at := &l[i], fmt.Sprintf("Step %d: ", i+1)
		if p.Name = line(p.Name); p.Name == "" || utf8.RuneCountInString(p.Name) > 200 {
			return "", badField("steps", at+"write a name with at most 200 letters.")
		}
		if p.Days < 0 || p.Days > 730 {
			return "", badField("steps", at+"enter 0 to 730 days.")
		}
		if p.Share < 0 || p.Share > 100 {
			return "", badField("steps", at+"enter 0 to 100 percent.")
		}
		t := p.lines()
		if len(t) > 50 {
			return "", badField("steps", at+"write at most 50 tasks.")
		}
		for _, x := range t {
			if utf8.RuneCountInString(x) > 300 {
				return "", badField("steps", at+"a task has at most 300 letters.")
			}
		}
		p.Tasks = strings.Join(t, "\n")
		sum += p.Share
	}
	if sum > 100.001 {
		return "", badField("steps", "The steps add up to more than 100 percent of the price.")
	}
	return mustJSON(noNil(l)), nil
}

func init() {
	money := func(h *hook) error {
		if h.str("billing") == "hours" && atofz(h.str("rate")) == 0 {
			return badField("rate", "Enter the price of one hour.")
		}
		return nil
	}
	define(&Resource{Name: "project_templates", Module: "crm", Label: "Project templates", One: "template", Table: "project_templates", View: projSee, Edit: projEdit, Search: []string{"name", "about"}, Order: "t.name,t.id", Empty: "A template says which steps a project has and what to do in each of them. A new project then starts with everything in place.",
		Extra: "jsonb_array_length(t.steps) AS todo,(SELECT count(*) FROM projects p WHERE p.template_id=t.id) AS used",
		Fields: []Field{f("name", "Name", "text").R().L(), f("about", "What it is for", "long").L(), f("steps", "Steps", "json").D([]any{}), f("on_won", "Start by itself when a deal is won", "bool").D(false).L(), f("pipeline_id", "Only deals of this pipeline", "ref").To("pipelines").When("on_won=true"),
			f("billing", "What the customer pays", "enum").E("none", "steps", "hours").D("none").L(), f("rate", "Price of one hour", "num").D(0).B(0, 1e7).When("billing=hours"), f("budget_hours", "Planned hours", "num").D(0).B(0, 1e5).H("0: no limit. The person in charge hears when 80 percent and when all of them are used."),
			f("bill_self", "Write the invoice by itself when a step is done", "bool").D(false).When("billing=steps").H("As a draft. Somebody looks at it and sends it."), f("shown", "The customer sees the steps in the customer account", "bool").D(true), f("active", "In use", "bool").D(true).L()},
		Before: func(h *hook) (err error) {
			if v, ok := h.Vals["steps"]; ok && v != nil {
				if h.Vals["steps"], err = checkProjSteps(h.str("steps")); err != nil {
					return
				}
			}
			h.together("project_templates", "billing", "rate")
			return money(h)
		}})
	const step = "(SELECT x.name FROM project_steps x WHERE x.project_id=t.id AND x.done_at IS NULL ORDER BY x.position,x.id LIMIT 1)"
	define(&Resource{Name: "projects", Module: "crm", Label: "Projects", One: "project", Table: "projects", View: projSee, Edit: projEdit, Search: []string{"name", "about"}, Find: []string{"(SELECT k.name FROM contacts k WHERE k.id=t.contact_id)", "(SELECT o.name FROM organizations o WHERE o.id=t.organization_id)", "'P-'||t.number"},
		Order: "t.status<>'open',t.ends_on NULLS LAST,t.id DESC", NoCreate: true, Empty: "A project holds the steps, the tasks, the hours and the invoices of a job. Start one by hand, or let a won deal start it.",
		Extra: "t.number,(SELECT count(*) FROM project_steps x WHERE x.project_id=t.id) AS steps,(SELECT count(*) FROM project_steps x WHERE x.project_id=t.id AND x.done_at IS NOT NULL) AS steps_done,t.currency",
		Marks: map[string]string{"mine": "(t.lead_id=:me OR :me=ANY(t.people))", "late": projLate}, Flags: [][2]string{{"mine", "My projects"}, {"late", "Late"}},
		Fields: []Field{f("name", "Name", "text").R().L(), f("contact_id", "Customer", "ref").To("contacts").L(), f("organization_id", "Company", "ref").To("organizations"), f("lead_id", "In charge", "ref").To("users").L(), f("people", "Team", "ints").D([]int{}).To("users"),
			f("status", "State", "enum").E("open", "paused", "done", "cancelled").RO().L(), f("progress", "Done", "int").X("(SELECT CASE WHEN count(*)=0 THEN CASE WHEN t.status='done' THEN 100 ELSE 0 END ELSE 100*count(*) FILTER (WHERE x.done_at IS NOT NULL)/count(*) END FROM project_steps x WHERE x.project_id=t.id)").L(), f("now", "Now", "text").X("CASE WHEN t.status IN ('open','paused') THEN " + step + " END").L(),
			f("starts_on", "Starts", "date"), f("ends_on", "Ends", "date").L(), f("billing", "What the customer pays", "enum").E("none", "steps", "hours").D("none"), f("price", "Price of the whole project", "num").D(0).B(0, 1e12).When("billing=steps"), f("rate", "Price of one hour", "num").D(0).B(0, 1e7).When("billing=hours"),
			f("budget_hours", "Planned hours", "num").D(0).B(0, 1e5), f("hours", "Hours", "num").X("SELECT round(coalesce(sum(x.seconds),0)/3600.0,1)::float8 FROM project_hours x WHERE x.project_id=t.id").L(), f("bill_self", "Write the invoice by itself when a step is done", "bool").D(false).When("billing=steps"), f("shown", "The customer sees the steps in the customer account", "bool").D(false),
			f("deal_id", "Deal", "ref").To("deals"), f("template_id", "Template", "ref").To("project_templates").RO(), f("about", "About", "long"), f("created_at", "Added", "ts").RO()},
		Before: func(h *hook) error {
			h.together("projects", "billing", "rate")
			if err := money(h); err != nil {
				return err
			}
			h.together("projects", "starts_on", "ends_on")
			if a, b := h.str("starts_on"), h.str("ends_on"); a != "" && b != "" && b < a {
				return badField("ends_on", "The end is before the start.")
			}
			if v, ok := h.Vals["starts_on"]; ok && (v == nil || v == "") {
				return badField("starts_on", "Choose the first day.")
			}
			if _, ok := h.Vals["budget_hours"]; ok {
				_, err := h.Tx.Exec(h.R.Context(), "UPDATE projects SET budget_told=0 WHERE id=$1", h.Row)
				return err
			}
			return nil
		},
		Remove: func(h *hook) error {
			var n int
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT (SELECT count(*) FROM project_steps WHERE project_id=$1 AND bill_id IS NOT NULL)+(SELECT count(*) FROM project_hours WHERE project_id=$1 AND bill_id IS NOT NULL)", h.Row).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return conflict("There are invoices for this project. Finish or cancel it instead.")
			}
			return nil
		},
		Done: func(h *hook) error { wake(h.S.projWake); h.S.changed("tasks", h.ID.Company); return nil }})
	define(&Resource{Name: "project_hours", Module: "crm", Label: "Hours in projects", One: "entry", Table: "project_hours", View: projSee, Edit: projSee, Search: []string{"note", "who"}, Order: "t.started_at DESC,t.id DESC", NoCreate: true, NoDelete: true, Empty: "Hours appear here when somebody starts the clock in a project or writes down the time.",
		Marks: map[string]string{"open": "(t.billable AND t.seconds IS NOT NULL AND " + notBilled + ")"}, Flags: [][2]string{{"open", "Not on an invoice yet"}},
		Fields: []Field{f("started_at", "When", "ts").RO().L(), f("project_id", "Project", "ref").To("projects").RO().L(), f("user_id", "Person", "ref").To("users").RO().L(), f("task_id", "Task", "ref").To("tasks").RO().L(), f("note", "What was done", "text").RO().L(), f("hours", "Hours", "num").X("round(t.seconds/3600.0,2)::float8").L(),
			f("billable", "The customer pays", "bool").RO().L(), f("bill_id", "Invoice", "ref").To("bills").RO().Only("bills.view")}})
}

const (
	projLate = "(t.status='open' AND (t.ends_on<current_date OR EXISTS (SELECT 1 FROM project_steps x WHERE x.project_id=t.id AND x.done_at IS NULL AND x.ends_on<current_date)))"
	// on no invoice, or only on one that does not count anymore
	notBilled = "(t.bill_id IS NULL OR EXISTS (SELECT 1 FROM bills b WHERE b.id=t.bill_id AND b.status='void'))"
)

func atofz(v string) float64 { n, _ := strconv.ParseFloat(strings.TrimSpace(v), 64); return n }

// ── starting ──

type newProject struct {
	Name     string   `json:"name"`
	About    string   `json:"about"`
	Template int64    `json:"template_id"`
	Contact  int64    `json:"contact_id"`
	Org      int64    `json:"organization_id"`
	Deal     int64    `json:"deal_id"`
	Lead     int64    `json:"lead_id"`
	People   []int64  `json:"people"`
	Starts   string   `json:"starts_on"`
	Ends     string   `json:"ends_on"`
	Billing  string   `json:"billing"`
	Price    *float64 `json:"price"`
	Rate     *float64 `json:"rate"`
	Budget   *float64 `json:"budget_hours"`
	Shown    *bool    `json:"shown"`
	BillSelf *bool    `json:"bill_self"`
	cur      string
}

func ifSet[T any](v *T, or T) T {
	if v != nil {
		return *v
	}
	return or
}

// projectStart writes a project with the steps and tasks of its template, one step after the other from the first day on.
func (s *Server) projectStart(ctx context.Context, tx pgx.Tx, company, by int64, in newProject) (id int64, err error) {
	loc := s.locationOf(ctx, company)
	start, err := time.ParseInLocation("2006-01-02", first(in.Starts, time.Now().In(loc).Format("2006-01-02")), loc)
	if err != nil {
		return 0, badField("starts_on", "Write the day like 2026-08-01.")
	}
	t := struct {
		Name, About, Billing string
		Rate, Budget         float64
		Self, Shown          bool
		Steps                []projStep
	}{Billing: "none"}
	if in.Template != 0 {
		var raw []byte
		if err = tx.QueryRow(ctx, "SELECT name,about,billing,rate::float8,budget_hours::float8,bill_self,shown,steps FROM project_templates WHERE id=$1 AND company_id=$2 AND active", in.Template, company).Scan(&t.Name, &t.About, &t.Billing, &t.Rate, &t.Budget, &t.Self, &t.Shown, &raw); err != nil {
			if db.NotFound(err) {
				return 0, badField("template_id", "This template does not exist, or it is not in use.")
			}
			return 0, err
		}
		if err = json.Unmarshal(raw, &t.Steps); err != nil {
			return 0, err
		}
	}
	for _, x := range []struct {
		f, sql, say string
		id          int64
	}{{"contact_id", "SELECT 1 FROM contacts WHERE id=$1 AND company_id=$2", "This contact does not exist.", in.Contact}, {"organization_id", "SELECT 1 FROM organizations WHERE id=$1 AND company_id=$2", "This company does not exist.", in.Org},
		{"deal_id", "SELECT 1 FROM deals WHERE id=$1 AND company_id=$2", "This deal does not exist.", in.Deal}, {"lead_id", "SELECT 1 FROM users WHERE id=$1 AND company_id=$2 AND status='active'", "This person does not exist, or cannot sign in.", in.Lead}} {
		var ok int
		if x.id != 0 && tx.QueryRow(ctx, x.sql, x.id, company).Scan(&ok) != nil {
			return 0, badField(x.f, x.say)
		}
	}
	if in.Deal != 0 { // what the deal says, unless somebody said otherwise
		var title, cur string
		var contact, org, owner int64
		var amount float64
		if err = tx.QueryRow(ctx, "SELECT title,coalesce(contact_id,0),coalesce(org_id,0),coalesce(owner_id,0),amount::float8,currency FROM deals WHERE id=$1", in.Deal).Scan(&title, &contact, &org, &owner, &amount, &cur); err != nil {
			return 0, err
		}
		in.Name = first(in.Name, title)
		if in.Contact == 0 && in.Org == 0 {
			in.Contact, in.Org = contact, org
		}
		if in.Lead == 0 {
			in.Lead = owner
		}
		if in.Price == nil {
			in.Price, in.cur = &amount, cur
		}
	}
	if in.Org == 0 && in.Contact != 0 {
		tx.QueryRow(ctx, "SELECT coalesce(org_id,0) FROM contacts WHERE id=$1", in.Contact).Scan(&in.Org)
	}
	if in.Lead == 0 {
		in.Lead = by
	}
	if in.Name == "" && in.Contact != 0 {
		tx.QueryRow(ctx, "SELECT name FROM contacts WHERE id=$1", in.Contact).Scan(&in.Name)
		in.Name = strings.Trim(t.Name+", "+in.Name, ", ")
	}
	if in.Name = line(first(in.Name, t.Name)); in.Name == "" || utf8.RuneCountInString(in.Name) > 200 {
		return 0, badField("name", "Write a name with at most 200 letters.")
	}
	bill, rate, price, budget := first(in.Billing, t.Billing), ifSet(in.Rate, t.Rate), ifSet(in.Price, 0), ifSet(in.Budget, t.Budget)
	if !slices.Contains([]string{"none", "steps", "hours"}, bill) {
		return 0, badField("billing", "Choose from the list.")
	}
	if rate < 0 || rate > 1e7 || bill == "hours" && rate == 0 {
		return 0, badField("rate", "Enter the price of one hour.")
	}
	if price < 0 || price > 1e12 {
		return 0, badField("price", "Enter an amount of zero or more.")
	}
	if budget < 0 || budget > 1e5 {
		return 0, badField("budget_hours", "Enter 0 to 100,000 hours.")
	}
	var end *time.Time
	if in.Ends != "" {
		d, err := time.ParseInLocation("2006-01-02", in.Ends, loc)
		if err != nil || d.Before(start) {
			return 0, badField("ends_on", "Choose a day after the start.")
		}
		end = &d
	}
	type part struct {
		projStep
		from, to time.Time
	}
	day, parts := start, []part{}
	for _, p := range t.Steps {
		x := part{p, day, day}
		if p.Days == 0 && len(parts) > 0 { // on the last day of the step before
			x.from = parts[len(parts)-1].to
			x.to = x.from
		}
		if p.Days > 0 {
			day = day.AddDate(0, 0, p.Days)
			x.to = day.AddDate(0, 0, -1)
		}
		parts = append(parts, x)
	}
	if end == nil && len(parts) > 0 {
		end = &parts[len(parts)-1].to
	}
	slices.Sort(in.People)
	in.People = slices.DeleteFunc(slices.Compact(in.People), func(u int64) bool { return u == in.Lead || u == 0 })
	var all int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM users WHERE id=ANY($1) AND company_id=$2", noNil(in.People), company).Scan(&all); err != nil {
		return 0, err
	} else if all != len(in.People) {
		return 0, badField("people", "One of these people does not exist anymore.")
	}
	if err = tx.QueryRow(ctx, `INSERT INTO projects(company_id,name,about,contact_id,organization_id,deal_id,template_id,lead_id,people,starts_on,ends_on,billing,price,rate,currency,budget_hours,bill_self,shown,created_by)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::text::date,$11::text::date,$12,$13,$14,$15,$16,$17,$18,$19) RETURNING id`, company, in.Name, cutRunes(strings.TrimSpace(first(in.About, t.About)), 5000), null(in.Contact), null(in.Org), null(in.Deal), null(in.Template), null(in.Lead), noNil(in.People),
		start.Format("2006-01-02"), null2(dayISO(end)), bill, price, rate, first(in.cur, s.currencyOf(ctx, company)), budget, ifSet(in.BillSelf, t.Self), ifSet(in.Shown, t.Shown), null(by)).Scan(&id); err != nil {
		return 0, err
	}
	for i, p := range parts {
		var n int64
		if err = tx.QueryRow(ctx, "INSERT INTO project_steps(company_id,project_id,name,position,starts_on,ends_on,share) VALUES($1,$2,$3,$4,$5::text::date,$6::text::date,$7) RETURNING id", company, id, p.Name, i+1, p.from.Format("2006-01-02"), p.to.Format("2006-01-02"), p.Share).Scan(&n); err != nil {
			return 0, err
		}
		for k, v := range p.lines() {
			title, hours := taskLine(v)
			if _, err = tx.Exec(ctx, "INSERT INTO tasks(company_id,title,kind,due_at,contact_id,assignee_id,project_id,step_id,position,hours) VALUES($1,$2,'todo',$3,$4,$5,$6,$7,$8,$9)", company, title, p.to.Add(17*time.Hour), null(in.Contact), null(in.Lead), id, n, k+1, hours); err != nil {
				return 0, err
			}
		}
	}
	return id, nil
}

func null2(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// projectNew tells everybody about a project that was just written.
func (s *Server) projectNew(ctx context.Context, company, id, by int64) {
	var name string
	var number int
	var people []int64
	if s.DB.Sys.QueryRow(ctx, "SELECT name,number,people||coalesce(lead_id,0) FROM projects WHERE id=$1", id).Scan(&name, &number, &people) == nil {
		s.tellPeople(ctx, company, slices.DeleteFunc(people, func(u int64) bool { return u == 0 || u == by }), "project", fmt.Sprintf("You work in the project P-%d %s", number, name), "Open the project", "/projects/"+itoa(id))
	}
	s.changed("projects", company)
	s.changed("tasks", company)
	s.projectEvent(ctx, company, id, "project.started", nil)
}

func (s *Server) projectEvent(ctx context.Context, company, id int64, event string, more M) {
	var m M
	if s.DB.Sys.QueryRow(ctx, `SELECT jsonb_build_object('id',p.id,'project_id',p.id,'number','P-'||p.number,'project',p.name,'contact_id',p.contact_id,'name',coalesce(k.name,o.name,''),'phone',coalesce(k.phone,''),'email',coalesce(k.email,''),'organization_id',p.organization_id,'deal_id',p.deal_id,
		'template',coalesce((SELECT t.name FROM project_templates t WHERE t.id=p.template_id),''),'status',p.status,'user_id',p.lead_id,'user',coalesce(u.name,''),'starts_on',p.starts_on,'ends_on',p.ends_on,
		'steps',(SELECT count(*) FROM project_steps x WHERE x.project_id=p.id),'steps_done',(SELECT count(*) FROM project_steps x WHERE x.project_id=p.id AND x.done_at IS NOT NULL),'next_step',coalesce((SELECT x.name FROM project_steps x WHERE x.project_id=p.id AND x.done_at IS NULL ORDER BY x.position,x.id LIMIT 1),''),
		'hours',(SELECT round(coalesce(sum(x.seconds),0)/3600.0,2)::float8 FROM project_hours x WHERE x.project_id=p.id))
		FROM projects p LEFT JOIN contacts k ON k.id=p.contact_id LEFT JOIN organizations o ON o.id=p.organization_id LEFT JOIN users u ON u.id=p.lead_id WHERE p.id=$1`, id).Scan(&m) != nil {
		return
	}
	for k, v := range more {
		m[k] = v
	}
	s.Emit(company, event, m)
}

// projectWon starts the projects that belong to a won deal, once for each deal and template.
func (s *Server) projectWon(ctx context.Context, company, deal int64) {
	var made []int64
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('deal project',$1))", deal); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT t.id FROM project_templates t JOIN deals d ON d.id=$2 AND d.company_id=$1 JOIN stages g ON g.id=d.stage_id AND g.kind='won' WHERE t.company_id=$1 AND t.active AND t.on_won AND (t.pipeline_id IS NULL OR t.pipeline_id=g.pipeline_id)
			AND NOT EXISTS (SELECT 1 FROM projects p WHERE p.deal_id=d.id AND p.template_id=t.id) ORDER BY t.id LIMIT 5`, company, deal)
		if err != nil {
			return err
		}
		l, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		for _, t := range l {
			n, err := s.projectStart(ctx, tx, company, 0, newProject{Template: t, Deal: deal})
			if err != nil {
				return err
			}
			made = append(made, n)
		}
		return nil
	})
	if err != nil {
		slog.Warn("project of a won deal", "deal", deal, "err", err)
		return
	}
	for _, n := range made {
		s.projectNew(ctx, company, n, 0)
	}
}

// projectStepRun is the step “Start a project” of automations and message series.
func (s *Server) projectStepRun(ctx context.Context, company, contact int64, a action, text string) error {
	if contact == 0 {
		return errNoContact
	}
	if a.Kind == 0 {
		return errors.New("no project template is chosen")
	}
	var n int64
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) (err error) {
		var open bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM projects WHERE contact_id=$1 AND template_id=$2 AND status IN ('open','paused'))", contact, a.Kind).Scan(&open); err != nil || open {
			return // one like this runs already
		}
		in := newProject{Template: a.Kind, Contact: contact, Lead: a.User, Name: cutRunes(text, 200), Starts: time.Now().In(s.locationOf(ctx, company)).AddDate(0, 0, a.Days).Format("2006-01-02")}
		if in.Lead == 0 {
			tx.QueryRow(ctx, "SELECT coalesce(owner_id,0) FROM contacts WHERE id=$1 AND company_id=$2", contact, company).Scan(&in.Lead)
		}
		n, err = s.projectStart(ctx, tx, company, 0, in)
		return
	})
	if err == nil && n != 0 {
		s.projectNew(ctx, company, n, 0)
	}
	return err
}

// ── one project ──

type project struct {
	ID, Number               int64
	Name, Status, Billing    string
	Contact, Org, Lead, Deal *int64
	People                   []int64
	Price, Rate, Budget      float64
	Currency                 string
	Starts                   time.Time
	Ends                     *time.Time
}

func (p *project) ref() string { return "P-" + itoa(p.Number) }

// projectBy finds the project of the address, if this person may see it.
func (s *Server) projectBy(r *http.Request, id *Ident) (*project, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return s.projectOf(r, id, n)
}

func (s *Server) projectOf(r *http.Request, id *Ident, n int64) (p *project, err error) {
	return p, s.tenant(r, id, func(tx pgx.Tx) error {
		p = &project{}
		err := tx.QueryRow(r.Context(), "SELECT id,number,name,status,billing,contact_id,organization_id,lead_id,deal_id,people,price::float8,rate::float8,budget_hours::float8,currency,starts_on,ends_on FROM projects WHERE id=$1", n).
			Scan(&p.ID, &p.Number, &p.Name, &p.Status, &p.Billing, &p.Contact, &p.Org, &p.Lead, &p.Deal, &p.People, &p.Price, &p.Rate, &p.Budget, &p.Currency, &p.Starts, &p.Ends)
		if db.NotFound(err) {
			return notFound()
		}
		return err
	})
}

func (s *Server) projectSee(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	p, err := s.projectBy(r, id)
	if err != nil {
		return nil, err
	}
	out := M{"can": M{"edit": id.Can(projEdit), "bill": id.Can("bills.edit"), "times": id.Can("time.edit"), "money": id.Can("bills.view") || id.Can(projEdit)}, "today": time.Now().In(s.locationOf(ctx, id.Company)).Format("2006-01-02")}
	// Who may see the project sees all of it, also the name of a customer and the tasks of others.
	if out["project"], err = db.One(ctx, s.DB.Sys, `SELECT t.*,t.price::float8 AS price,t.rate::float8 AS rate,t.budget_hours::float8 AS budget_hours,(SELECT k.name FROM contacts k WHERE k.id=t.contact_id) AS contact,(SELECT o.name FROM organizations o WHERE o.id=t.organization_id) AS organization,(SELECT d.title FROM deals d WHERE d.id=t.deal_id) AS deal,
		(SELECT x.name FROM project_templates x WHERE x.id=t.template_id) AS template,`+who("t.lead_id")+` AS lead,(SELECT coalesce(json_agg(json_build_object('id',u.id,'name',u.name) ORDER BY u.name),'[]') FROM users u WHERE u.id=ANY(t.people)) AS team,`+projLate+` AS late FROM projects t WHERE t.id=$1`, p.ID); err != nil {
		return nil, err
	}
	for _, q := range []struct{ key, sql string }{
		{"steps", "SELECT t.id,t.name,t.starts_on,t.ends_on,t.share::float8 AS share,t.done_at," + who("t.done_by") + " AS done_by,t.bill_id,(SELECT b.number FROM bills b WHERE b.id=t.bill_id) AS bill,NOT " + notBilled + " AS billed FROM project_steps t WHERE t.project_id=$1 ORDER BY t.position,t.id"},
		{"tasks", "SELECT t.id,t.title,t.step_id,t.due_at,t.done_at,t.assignee_id," + who("t.assignee_id") + " AS person,t.hours::float8 AS hours,t.notes,(SELECT coalesce(sum(x.seconds),0) FROM project_hours x WHERE x.task_id=t.id) AS seconds FROM tasks t LEFT JOIN project_steps q ON q.id=t.step_id WHERE t.project_id=$1 ORDER BY q.position NULLS LAST,t.position,t.id"},
		{"hours", "SELECT t.id,t.user_id,coalesce(" + who("t.user_id") + ",t.who) AS who,t.task_id,(SELECT k.title FROM tasks k WHERE k.id=t.task_id) AS task,t.started_at,t.seconds,t.billable,t.note,t.bill_id,NOT " + notBilled + " AS billed FROM project_hours t WHERE t.project_id=$1 ORDER BY t.seconds IS NOT NULL,t.started_at DESC,t.id DESC LIMIT 400"},
		{"files", "SELECT f.id,f.name,f.mime,f.size,f.kind,f.note,f.at,f.shared," + who("f.user_id") + " AS who FROM record_files f WHERE f.project_id=$1 ORDER BY f.id DESC LIMIT 200"}} {
		if out[q.key], err = db.List(ctx, s.DB.Sys, q.sql, p.ID); err != nil {
			return nil, err
		}
	}
	if out["sums"], err = db.One(ctx, s.DB.Sys, `SELECT coalesce(sum(t.seconds),0) AS seconds,coalesce(sum(t.seconds) FILTER (WHERE t.billable),0) AS billable,coalesce(sum(t.seconds) FILTER (WHERE t.billable AND `+notBilled+`),0) AS open,
		(SELECT coalesce(sum(round(t.share*$2::numeric/100,2)),0)::float8 FROM project_steps t WHERE t.project_id=$1 AND t.done_at IS NOT NULL AND `+notBilled+`) AS steps_open FROM project_hours t WHERE t.project_id=$1`, p.ID, p.Price); err != nil {
		return nil, err
	}
	if id.Can("bills.view") {
		out["bills"], err = db.List(ctx, s.DB.Sys, "SELECT b.id,b.number,b.title,b.status,b.total::float8 AS total,b.currency,b.created_at FROM bills b WHERE b.id IN (SELECT bill_id FROM project_hours WHERE project_id=$1 UNION SELECT bill_id FROM project_steps WHERE project_id=$1) ORDER BY b.id", p.ID)
	}
	return out, err
}

func (s *Server) projectMoved(id *Ident, p int64) {
	s.changed("projects", id.Company)
	s.changed("tasks", id.Company)
}

// ── steps and tasks ──

type stepIn struct {
	Name   *string  `json:"name"`
	Starts *string  `json:"starts_on"`
	Ends   *string  `json:"ends_on"`
	Share  *float64 `json:"share"`
}

func (in *stepIn) check() error {
	if in.Name != nil {
		if *in.Name = line(*in.Name); *in.Name == "" || utf8.RuneCountInString(*in.Name) > 200 {
			return badField("name", "Write a name with at most 200 letters.")
		}
	}
	for k, v := range map[string]*string{"starts_on": in.Starts, "ends_on": in.Ends} {
		if v != nil && *v != "" {
			if _, err := time.Parse("2006-01-02", *v); err != nil {
				return badField(k, "Write the day like 2026-08-01.")
			}
		}
	}
	if in.Starts != nil && in.Ends != nil && *in.Starts != "" && *in.Ends != "" && *in.Ends < *in.Starts {
		return badField("ends_on", "The end is before the start.")
	}
	if in.Share != nil && (*in.Share < 0 || *in.Share > 100) {
		return badField("share", "Enter 0 to 100 percent.")
	}
	return nil
}

// projectShares makes sure that the steps are not more than the whole.
func projectShares(ctx context.Context, tx pgx.Tx, p int64) error {
	var sum float64
	if err := tx.QueryRow(ctx, "SELECT coalesce(sum(share),0)::float8 FROM project_steps WHERE project_id=$1", p).Scan(&sum); err != nil {
		return err
	}
	if sum > 100.001 {
		return badField("share", "The steps add up to more than 100 percent of the price.")
	}
	return nil
}

func (s *Server) stepSave(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	p, err := s.projectBy(r, id)
	if err != nil {
		return nil, err
	}
	var in stepIn
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if err = in.check(); err != nil {
		return nil, err
	}
	var n int64
	if r.PathValue("step") != "" {
		if n, err = pathID(r, "step"); err != nil {
			return nil, err
		}
	} else if in.Name == nil {
		return nil, badField("name", "Write a name.")
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		if n == 0 {
			if err := tx.QueryRow(ctx, "INSERT INTO project_steps(company_id,project_id,name,position,starts_on,ends_on,share) SELECT $1,$2,$3,coalesce(max(position),0)+1,nullif($4,'')::date,nullif($5,'')::date,$6 FROM project_steps WHERE project_id=$2 HAVING count(*)<100 RETURNING id", id.Company, p.ID, *in.Name, ifSet(in.Starts, ""), ifSet(in.Ends, ""), ifSet(in.Share, 0)).Scan(&n); db.NotFound(err) {
				return conflict("A project has at most 100 steps.")
			} else if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "UPDATE projects SET all_told=false WHERE id=$1", p.ID); err != nil {
				return err
			}
			return projectShares(ctx, tx, p.ID)
		}
		var billed, wrong bool
		if err := tx.QueryRow(ctx, "SELECT NOT "+notBilled+" FROM project_steps t WHERE t.id=$1 AND t.project_id=$2 FOR UPDATE", n, p.ID).Scan(&billed); db.NotFound(err) {
			return notFound()
		} else if err != nil {
			return err
		}
		if billed && in.Share != nil {
			return conflict("This step is on an invoice already. Its part of the price cannot change.")
		}
		if err := tx.QueryRow(ctx, `SELECT coalesce(CASE WHEN $3::text IS NULL THEN ends_on ELSE nullif($3,'')::date END<CASE WHEN $2::text IS NULL THEN starts_on ELSE nullif($2,'')::date END,false) FROM project_steps WHERE id=$1`, n, in.Starts, in.Ends).Scan(&wrong); err != nil {
			return err
		} else if wrong {
			return badField("ends_on", "The end is before the start.")
		}
		if _, err := tx.Exec(ctx, "UPDATE project_steps SET name=coalesce($2,name),starts_on=CASE WHEN $3::text IS NULL THEN starts_on ELSE nullif($3,'')::date END,ends_on=CASE WHEN $4::text IS NULL THEN ends_on ELSE nullif($4,'')::date END,share=coalesce($5,share),late_told=late_told AND $4::text IS NULL,updated_at=now() WHERE id=$1", n, in.Name, in.Starts, in.Ends, in.Share); err != nil {
			return err
		}
		return projectShares(ctx, tx, p.ID)
	})
	if err != nil {
		return nil, err
	}
	s.projectMoved(id, p.ID)
	return M{"id": n}, nil
}

func (s *Server) stepDrop(r *http.Request, id *Ident) (any, error) {
	p, err := s.projectBy(r, id)
	if err != nil {
		return nil, err
	}
	n, err := pathID(r, "step")
	if err != nil {
		return nil, err
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		var left, hours int
		if err := tx.QueryRow(r.Context(), "SELECT (SELECT count(*) FROM tasks WHERE step_id=$1 AND done_at IS NULL),count(*) FROM project_steps WHERE id=$1 AND project_id=$2 AND bill_id IS NULL", n, p.ID).Scan(&left, &hours); err != nil {
			return err
		}
		if hours == 0 {
			return conflict("This step does not exist anymore, or it is on an invoice.")
		}
		if left > 0 {
			return conflict("There are open tasks in this step. Finish them, or move them to another step.")
		}
		_, err := tx.Exec(r.Context(), "DELETE FROM project_steps WHERE id=$1", n)
		return err
	})
	if err == nil {
		s.audit(r, id, "deleted", "project_steps", n, M{"project": p.ID})
		s.projectSteps(r.Context(), p.ID, id.User)
		s.projectMoved(id, p.ID)
	}
	return nil, err
}

// stepDone closes a step with all its tasks, or opens it again.
func (s *Server) stepDone(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	p, err := s.projectBy(r, id)
	if err != nil {
		return nil, err
	}
	n, err := pathID(r, "step")
	if err != nil {
		return nil, err
	}
	var in struct {
		On bool `json:"on"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if p.Status != "open" {
		return nil, conflict("The project does not run. Open it again first.")
	}
	over := false
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		var done, billed bool
		if err := tx.QueryRow(ctx, "SELECT t.done_at IS NOT NULL,NOT "+notBilled+" FROM project_steps t WHERE t.id=$1 AND t.project_id=$2 FOR UPDATE", n, p.ID).Scan(&done, &billed); db.NotFound(err) {
			return notFound()
		} else if err != nil {
			return err
		}
		if done == in.On {
			return nil
		}
		if !in.On && billed {
			return conflict("This step is on an invoice already.")
		}
		if over = in.On; over {
			if _, err := tx.Exec(ctx, "UPDATE tasks SET done_at=now() WHERE step_id=$1 AND done_at IS NULL", n); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "UPDATE project_steps SET done_at=now(),done_by=$2,updated_at=now() WHERE id=$1", n, id.User)
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE projects SET all_told=false WHERE id=$1", p.ID); err != nil {
			return err
		}
		// the last task opens again, or the step would close at once
		if _, err := tx.Exec(ctx, "UPDATE tasks SET done_at=NULL WHERE id=(SELECT id FROM tasks WHERE step_id=$1 ORDER BY done_at DESC,position DESC LIMIT 1)", n); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE project_steps SET done_at=NULL,done_by=NULL,updated_at=now() WHERE id=$1", n)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.projectMoved(id, p.ID)
	if over {
		s.stepOver(ctx, n, id.User)
	}
	return M{"ok": true}, nil
}

// projectSteps closes steps whose tasks are all done and opens those that got a new one. 0: of every project.
func (s *Server) projectSteps(ctx context.Context, project, by int64) {
	rows, err := s.DB.Sys.Query(ctx, `UPDATE project_steps s SET done_at=NULL,done_by=NULL,updated_at=now() FROM projects p WHERE p.id=s.project_id AND p.status='open' AND ($1::bigint=0 OR p.id=$1) AND s.done_at IS NOT NULL AND s.bill_id IS NULL AND EXISTS (SELECT 1 FROM tasks t WHERE t.step_id=s.id AND t.done_at IS NULL) RETURNING s.company_id,p.id`, project)
	if err != nil {
		slog.Error("projects: steps", "err", err)
		return
	}
	back, _ := pgx.CollectRows(rows, pgx.RowToStructByPos[struct{ Company, ID int64 }])
	for _, x := range back {
		s.DB.Sys.Exec(ctx, "UPDATE projects SET all_told=false WHERE id=$1", x.ID)
		s.changed("projects", x.Company)
	}
	if rows, err = s.DB.Sys.Query(ctx, `UPDATE project_steps s SET done_at=now(),done_by=$2,updated_at=now() FROM projects p WHERE p.id=s.project_id AND p.status='open' AND ($1::bigint=0 OR p.id=$1) AND s.done_at IS NULL AND EXISTS (SELECT 1 FROM tasks t WHERE t.step_id=s.id) AND NOT EXISTS (SELECT 1 FROM tasks t WHERE t.step_id=s.id AND t.done_at IS NULL) RETURNING s.id`, project, null(by)); err != nil {
		slog.Error("projects: steps", "err", err)
		return
	}
	done, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, n := range done {
		s.stepOver(ctx, n, by)
	}
}

// stepOver is what follows after a step: the next people hear of it, other programs too, and the invoice is written.
func (s *Server) stepOver(ctx context.Context, step, by int64) {
	var co, p int64
	var name, project, next string
	var number int
	var lead, nextID *int64
	var self, told bool
	if s.DB.Sys.QueryRow(ctx, `SELECT s.company_id,p.id,s.name,p.name,p.number,p.lead_id,p.bill_self AND p.billing='steps' AND s.share>0 AND p.price>0,p.all_told,n.id,coalesce(n.name,'') FROM project_steps s JOIN projects p ON p.id=s.project_id
		LEFT JOIN LATERAL (SELECT x.id,x.name FROM project_steps x WHERE x.project_id=p.id AND x.done_at IS NULL ORDER BY x.position,x.id LIMIT 1) n ON true WHERE s.id=$1`, step).Scan(&co, &p, &name, &project, &number, &lead, &self, &told, &nextID, &next) != nil {
		return
	}
	path, title := "/projects/"+itoa(p), fmt.Sprintf("P-%d %s", number, project)
	if nextID != nil {
		rows, err := s.DB.Sys.Query(ctx, "SELECT DISTINCT assignee_id FROM tasks WHERE step_id=$1 AND done_at IS NULL AND assignee_id IS NOT NULL UNION SELECT $2::bigint WHERE $2::bigint IS NOT NULL", *nextID, lead)
		if err == nil {
			l, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
			s.tellPeople(ctx, co, slices.DeleteFunc(l, func(u int64) bool { return u == by }), "project", fmt.Sprintf("%s: “%s” is done. Next is “%s”", title, name, next), "Open the project", path)
		}
	} else if !told && lead != nil {
		s.DB.Sys.Exec(ctx, "UPDATE projects SET all_told=true WHERE id=$1", p)
		if *lead != by {
			s.tellPeople(ctx, co, []int64{*lead}, "project", title+": all steps are done. Look at it and finish the project", "Open the project", path)
		}
	}
	s.projectEvent(ctx, co, p, "project.step_done", M{"step": name})
	s.changed("projects", co)
	if self {
		if n, err := s.projectBill(ctx, co, by, p, false); err != nil {
			slog.Info("project invoice", "project", p, "err", err)
			if lead != nil {
				s.tellPeople(ctx, co, []int64{*lead}, "project", title+": the invoice for “"+name+"” could not be written. "+asText(err), "Open the project", path)
			}
		} else if lead != nil {
			s.tellPeople(ctx, co, []int64{*lead}, "project", title+": the invoice for “"+name+"” waits as a draft", "Open the invoice", "/customer-invoices/"+itoa(n))
		}
	}
}

type taskIn struct {
	Title  *string          `json:"title"`
	Step   *int64           `json:"step_id"`
	Person *int64           `json:"assignee_id"`
	Due    *string          `json:"due"`
	Hours  *json.RawMessage `json:"hours"`
	Notes  *string          `json:"notes"`
	Done   *bool            `json:"done"`
	Ids    []int64          `json:"order"`
}

// projectTask adds a task to a project, or changes one.
func (s *Server) projectTask(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	p, err := s.projectBy(r, id)
	if err != nil {
		return nil, err
	}
	var in taskIn
	if err = body(r, &in); err != nil {
		return nil, err
	}
	var n int64
	if r.PathValue("task") != "" {
		if n, err = pathID(r, "task"); err != nil {
			return nil, err
		}
	} else if in.Title == nil {
		return nil, badField("title", "Write what to do.")
	}
	if p.Status == "done" || p.Status == "cancelled" {
		return nil, conflict("This project is over. Open it again first.")
	}
	if in.Title != nil {
		if *in.Title = line(*in.Title); *in.Title == "" || utf8.RuneCountInString(*in.Title) > 300 {
			return nil, badField("title", "Write what to do, with at most 300 letters.")
		}
	}
	var hours *float64
	setHours := in.Hours != nil
	if setHours && string(*in.Hours) != "null" && string(*in.Hours) != `""` {
		v, err := strconv.ParseFloat(strings.Trim(string(*in.Hours), `"`), 64)
		if err != nil || v < 0 || v > 1000 {
			return nil, badField("hours", "Enter 0 to 1,000 hours.")
		}
		hours = &v
	} else if in.Title != nil && n == 0 { // “Measure (2 h)”
		*in.Title, hours = taskLine(*in.Title)
	}
	var due any
	if in.Due != nil && *in.Due != "" {
		d, err := time.ParseInLocation("2006-01-02", *in.Due, s.locationOf(ctx, id.Company))
		if err != nil {
			return nil, badField("due", "Write the day like 2026-08-01.")
		}
		due = d.Add(17 * time.Hour)
	}
	if in.Notes != nil && utf8.RuneCountInString(*in.Notes) > 5000 {
		return nil, badField("notes", "Write at most 5,000 letters.")
	}
	var was, now int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		if in.Step != nil && *in.Step != 0 {
			var ok int
			if tx.QueryRow(ctx, "SELECT 1 FROM project_steps WHERE id=$1 AND project_id=$2", *in.Step, p.ID).Scan(&ok) != nil {
				return badField("step_id", "This step does not exist in the project.")
			}
		}
		if in.Person != nil && *in.Person != 0 {
			var ok int
			if s.DB.Sys.QueryRow(ctx, "SELECT 1 FROM users WHERE id=$1 AND company_id=$2 AND status='active'", *in.Person, id.Company).Scan(&ok) != nil {
				return badField("assignee_id", "This person does not exist, or cannot sign in.")
			}
			now = *in.Person
		}
		if n == 0 {
			var left int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM tasks WHERE project_id=$1", p.ID).Scan(&left); err != nil {
				return err
			} else if left >= 1000 {
				return conflict("A project has at most 1,000 tasks.")
			}
			if in.Person == nil {
				now = deref(p.Lead)
			}
			if due == nil && in.Step != nil {
				var d *time.Time
				if tx.QueryRow(ctx, "SELECT ends_on FROM project_steps WHERE id=$1", *in.Step).Scan(&d) == nil && d != nil {
					due = time.Date(d.Year(), d.Month(), d.Day(), 17, 0, 0, 0, s.locationOf(ctx, id.Company))
				}
			}
			return tx.QueryRow(ctx, "INSERT INTO tasks(company_id,title,kind,due_at,contact_id,assignee_id,notes,project_id,step_id,position,hours) SELECT $1,$2,'todo',$3,$4,$5,$6,$7,$8,coalesce(max(position),0)+1,$9 FROM tasks WHERE project_id=$7 RETURNING id",
				id.Company, *in.Title, due, p.Contact, null(now), ifSet(in.Notes, ""), p.ID, null(ifSet(in.Step, 0)), hours).Scan(&n)
		}
		err := tx.QueryRow(ctx, `WITH w AS (SELECT id,assignee_id FROM tasks WHERE id=$1 AND project_id=$2 FOR UPDATE) UPDATE tasks t SET title=coalesce($3,t.title),step_id=CASE WHEN $4::bigint IS NULL THEN t.step_id ELSE nullif($4,0) END,assignee_id=CASE WHEN $5::bigint IS NULL THEN t.assignee_id ELSE nullif($5,0) END,
			due_at=CASE WHEN $6 THEN $7 ELSE t.due_at END,hours=CASE WHEN $8 THEN $9 ELSE t.hours END,notes=coalesce($10,t.notes),done_at=CASE WHEN $11::boolean IS NULL THEN t.done_at WHEN $11 THEN coalesce(t.done_at,now()) END FROM w WHERE t.id=w.id RETURNING coalesce(w.assignee_id,0)`,
			n, p.ID, in.Title, in.Step, in.Person, in.Due != nil, due, setHours, hours, in.Notes, in.Done).Scan(&was)
		if db.NotFound(err) {
			return notFound()
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	s.projectSteps(ctx, p.ID, id.User)
	s.projectMoved(id, p.ID)
	if now != 0 && now != was && now != id.User {
		var title string
		s.DB.Sys.QueryRow(ctx, "SELECT title FROM tasks WHERE id=$1", n).Scan(&title)
		s.tellPeople(ctx, id.Company, []int64{now}, "project", fmt.Sprintf("%s %s: “%s” is yours now", p.ref(), p.Name, title), "Open the project", "/projects/"+itoa(p.ID))
	}
	return M{"id": n}, nil
}

func (s *Server) projectTaskDrop(r *http.Request, id *Ident) (any, error) {
	p, err := s.projectBy(r, id)
	if err != nil {
		return nil, err
	}
	n, err := pathID(r, "task")
	if err != nil {
		return nil, err
	}
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		var ok int
		if tx.QueryRow(r.Context(), "SELECT 1 FROM tasks WHERE id=$1 AND project_id=$2", n, p.ID).Scan(&ok) != nil {
			return notFound()
		}
		if _, err := s.binPut(r.Context(), tx, id, "tasks", "tasks", n); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(), "DELETE FROM tasks WHERE id=$1", n)
		return err
	}); err != nil {
		return nil, err
	}
	s.audit(r, id, "deleted", "tasks", n, M{"project": p.ID})
	s.projectSteps(r.Context(), p.ID, id.User)
	s.projectMoved(id, p.ID)
	return nil, nil
}

// projectOrder puts the steps, or the tasks of one step, into another order.
func (s *Server) projectOrder(r *http.Request, id *Ident) (any, error) {
	p, err := s.projectBy(r, id)
	if err != nil {
		return nil, err
	}
	var in struct {
		Steps []int64 `json:"steps"`
		Tasks []int64 `json:"tasks"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if len(in.Steps) > 0 && !id.Can(projEdit) {
		return nil, forbidden()
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		for t, l := range map[string][]int64{"project_steps": in.Steps, "tasks": in.Tasks} {
			if len(l) > 0 {
				if _, err := tx.Exec(r.Context(), "UPDATE "+t+" x SET position=o.n FROM unnest($1::bigint[]) WITH ORDINALITY o(id,n) WHERE x.id=o.id AND x.project_id=$2", l, p.ID); err != nil {
					return err
				}
			}
		}
		return nil
	})
	s.projectMoved(id, p.ID)
	return M{"ok": true}, err
}

// projectStatus pauses, finishes, cancels or opens a project.
func (s *Server) projectStatus(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	p, err := s.projectBy(r, id)
	if err != nil {
		return nil, err
	}
	var in struct {
		Status string `json:"status"`
		Sure   bool   `json:"sure"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if !slices.Contains([]string{"open", "paused", "done", "cancelled"}, in.Status) {
		return nil, badField("status", "Choose from the list.")
	}
	if in.Status == p.Status {
		return M{"ok": true}, nil
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		var steps, tasks int
		if err := tx.QueryRow(ctx, "SELECT (SELECT count(*) FROM project_steps WHERE project_id=$1 AND done_at IS NULL),(SELECT count(*) FROM tasks WHERE project_id=$1 AND done_at IS NULL)", p.ID).Scan(&steps, &tasks); err != nil {
			return err
		}
		if in.Status == "done" && steps+tasks > 0 && !in.Sure {
			return &Err{409, "still_open", fmt.Sprintf("Still open: %s and %s.", counted(steps, "step"), counted(tasks, "task")), ""}
		}
		over := in.Status == "done" || in.Status == "cancelled"
		if over { // nobody keeps a clock or a task of something that is over
			if _, err := tx.Exec(ctx, "UPDATE project_hours SET seconds=greatest(1,least(86400,extract(epoch FROM now()-started_at)))::int WHERE project_id=$1 AND seconds IS NULL", p.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "UPDATE tasks SET done_at=now() WHERE project_id=$1 AND done_at IS NULL", p.ID); err != nil {
				return err
			}
		}
		if in.Status == "done" {
			if _, err := tx.Exec(ctx, "UPDATE project_steps SET done_at=now(),done_by=$2 WHERE project_id=$1 AND done_at IS NULL", p.ID, id.User); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, "UPDATE projects SET status=$2,done_at=CASE WHEN $3 THEN now() END,all_told=$3,updated_at=now() WHERE id=$1", p.ID, in.Status, over)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "projects", p.ID, M{"from": p.Status, "to": in.Status})
	s.projectMoved(id, p.ID)
	s.Hub.ToPerm(id.Company, projSee, "ticket_clock", M{})
	if in.Status == "done" {
		s.projectEvent(ctx, id.Company, p.ID, "project.done", nil)
	}
	return M{"ok": true}, nil
}

// projectShift moves everything that is not done yet by some days.
func (s *Server) projectShift(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	p, err := s.projectBy(r, id)
	if err != nil {
		return nil, err
	}
	var in struct {
		Days int   `json:"days"`
		Step int64 `json:"step_id"` // from this one on
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if in.Days == 0 || in.Days < -730 || in.Days > 730 {
		return nil, badField("days", "Enter up to 730 days.")
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		from := 0
		if in.Step != 0 {
			if tx.QueryRow(ctx, "SELECT position FROM project_steps WHERE id=$1 AND project_id=$2", in.Step, p.ID).Scan(&from) != nil {
				return notFound()
			}
		}
		if _, err := tx.Exec(ctx, "UPDATE tasks t SET due_at=t.due_at+make_interval(days=>$2::int) WHERE t.project_id=$1 AND t.done_at IS NULL AND (t.step_id IS NULL AND $3::int=0 OR t.step_id IN (SELECT id FROM project_steps WHERE project_id=$1 AND position>=$3))", p.ID, in.Days, from); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE project_steps SET starts_on=starts_on+$2::int,ends_on=ends_on+$2::int,late_told=false,updated_at=now() WHERE project_id=$1 AND done_at IS NULL AND position>=$3", p.ID, in.Days, from); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE projects p SET starts_on=CASE WHEN $3::int=0 AND NOT EXISTS (SELECT 1 FROM project_steps x WHERE x.project_id=p.id AND x.done_at IS NOT NULL) THEN p.starts_on+$2::int ELSE p.starts_on END,
			ends_on=greatest(p.starts_on,p.ends_on+$2::int),updated_at=now() WHERE p.id=$1`, p.ID, in.Days, from)
		return err
	})
	s.projectMoved(id, p.ID)
	return M{"ok": true}, err
}

// ── hours ──

// projectClock starts or stops the clock. One clock runs for each person, here or on a ticket.
func (s *Server) projectClock(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	p, err := s.projectBy(r, id)
	if err != nil {
		return nil, err
	}
	var in struct {
		On   bool    `json:"on"`
		Task int64   `json:"task_id"`
		Note *string `json:"note"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if in.On && p.Status != "open" {
		return nil, conflict("This project does not run. Open it again first.")
	}
	var ticket *int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		if in.Task != 0 {
			var ok int
			if tx.QueryRow(ctx, "SELECT 1 FROM tasks WHERE id=$1 AND project_id=$2", in.Task, p.ID).Scan(&ok) != nil {
				return badField("task_id", "This task does not exist in the project.")
			}
		}
		tx.QueryRow(ctx, "SELECT ticket_id FROM ticket_times WHERE user_id=$1 AND seconds IS NULL", id.User).Scan(&ticket)
		if err := stopClock(ctx, tx, id.User, in.Note); err != nil || !in.On {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO project_hours(company_id,project_id,task_id,user_id,who,billable) VALUES($1,$2,$3,$4,$5,$6)", id.Company, p.ID, null(in.Task), id.User, id.Name, p.Billing == "hours")
		return err
	})
	if err != nil {
		return nil, err
	}
	if ticket != nil {
		s.ticketMoved(id, *ticket)
	}
	s.Hub.ToUser(id.User, "ticket_clock", M{})
	s.changed("projects", id.Company)
	wake(s.projWake)
	return M{"ok": true}, nil
}

func (s *Server) projectTimeAdd(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	p, err := s.projectBy(r, id)
	if err != nil {
		return nil, err
	}
	var in struct {
		timeIn
		Task int64 `json:"task_id"`
		User int64 `json:"user_id"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	at, err := in.check(s.locationOf(ctx, id.Company))
	if err != nil {
		return nil, err
	}
	user, name := id.User, id.Name
	if in.User != 0 && in.User != id.User {
		if !id.Can("time.edit") {
			return nil, forbidden()
		}
		if s.DB.Sys.QueryRow(ctx, "SELECT id,name FROM users WHERE id=$1 AND company_id=$2", in.User, id.Company).Scan(&user, &name) != nil {
			return nil, badField("user_id", "This person does not exist.")
		}
	}
	var n int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		var ok int
		if in.Task != 0 && tx.QueryRow(ctx, "SELECT 1 FROM tasks WHERE id=$1 AND project_id=$2", in.Task, p.ID).Scan(&ok) != nil {
			return badField("task_id", "This task does not exist in the project.")
		}
		return tx.QueryRow(ctx, "INSERT INTO project_hours(company_id,project_id,task_id,user_id,who,started_at,seconds,billable,note) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id", id.Company, p.ID, null(in.Task), user, name, at, int(in.Minutes*60), in.Billable, in.Note).Scan(&n)
	})
	if err != nil {
		return nil, err
	}
	s.changed("projects", id.Company)
	wake(s.projWake)
	return M{"id": n}, nil
}

// projectTime changes or deletes one entry: the own ones, or all of them for who corrects working hours.
func (s *Server) projectTime(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	drop := r.Method == http.MethodDelete
	var in struct {
		timeIn
		Task int64 `json:"task_id"`
	}
	var at time.Time
	if !drop {
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if at, err = in.check(s.locationOf(ctx, id.Company)); err != nil {
			return nil, err
		}
	}
	var user, secs *int64
	var p int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		var billed bool
		if err := tx.QueryRow(ctx, "SELECT t.project_id,t.user_id,t.seconds::bigint,NOT "+notBilled+" FROM project_hours t WHERE t.id=$1 FOR UPDATE", n).Scan(&p, &user, &secs, &billed); db.NotFound(err) {
			return notFound()
		} else if err != nil {
			return err
		}
		if deref(user) != id.User && !id.Can("time.edit") {
			return forbidden()
		}
		if billed {
			return conflict("This time is on an invoice. Delete the draft of the invoice first.")
		}
		if drop {
			_, err := tx.Exec(ctx, "DELETE FROM project_hours WHERE id=$1", n)
			return err
		}
		if secs == nil {
			return conflict("The clock still runs. Stop it first.")
		}
		var ok int
		if in.Task != 0 && tx.QueryRow(ctx, "SELECT 1 FROM tasks WHERE id=$1 AND project_id=$2", in.Task, p).Scan(&ok) != nil {
			return badField("task_id", "This task does not exist in the project.")
		}
		_, err := tx.Exec(ctx, "UPDATE project_hours SET seconds=$2,note=$3,billable=$4,task_id=$5,bill_id=NULL,started_at=CASE WHEN $6='' THEN started_at ELSE $7 END WHERE id=$1", n, int(in.Minutes*60), in.Note, in.Billable, null(in.Task), in.Day, at)
		return err
	})
	if err != nil {
		return nil, err
	}
	if drop {
		s.audit(r, id, "deleted", "project_hours", n, M{"project": p, "seconds": deref(secs)})
	} else {
		s.audit(r, id, "changed", "project_hours", n, M{"project": p, "from": deref(secs), "to": int(in.Minutes * 60)})
	}
	s.changed("projects", id.Company)
	s.Hub.ToUser(id.User, "ticket_clock", M{})
	wake(s.projWake)
	return M{"ok": true}, nil
}

// ── invoices ──

// projectBill makes the draft of an invoice out of finished steps and of hours that are on none yet.
func (s *Server) projectBill(ctx context.Context, company, by, project int64, each bool) (bill int64, err error) {
	u, err := s.billSetup(ctx, company)
	if err != nil {
		return 0, err
	}
	loc := s.locationOf(ctx, company)
	var ref string
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		var name, cur string
		var number int64
		var contact, deal *int64
		var price, rate float64
		if err := tx.QueryRow(ctx, "SELECT p.name,p.number,p.price::float8,p.rate::float8,p.currency,p.deal_id,coalesce(p.contact_id,(SELECT k.id FROM contacts k WHERE k.org_id=p.organization_id ORDER BY k.id LIMIT 1)) FROM projects p WHERE p.id=$1 AND p.company_id=$2 FOR UPDATE", project, company).Scan(&name, &number, &price, &rate, &cur, &deal, &contact); err != nil {
			return err
		}
		ref = fmt.Sprintf("P-%d %s", number, name)
		if contact == nil {
			return conflict("This project has no customer. An invoice needs one.")
		}
		lines, steps, hours := []quoteItem{}, []int64{}, []int64{}
		rows, err := tx.Query(ctx, "SELECT t.id,t.name,round(t.share*$2::numeric/100,2)::float8 FROM project_steps t WHERE t.project_id=$1 AND t.done_at IS NOT NULL AND t.share>0 AND "+notBilled+" ORDER BY t.position,t.id", project, price)
		if err != nil {
			return err
		}
		l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
			ID     int64
			Name   string
			Amount float64
		}])
		if err != nil {
			return err
		}
		for _, x := range l {
			if x.Amount > 0 {
				lines = append(lines, quoteItem{ID: "s" + itoa(x.ID), Name: cutRunes(x.Name, 150), Qty: 1, Price: x.Amount})
				steps = append(steps, x.ID)
			}
		}
		if rows, err = tx.Query(ctx, "SELECT t.id,t.seconds::bigint,t.started_at,coalesce(nullif((SELECT k.title FROM tasks k WHERE k.id=t.task_id),''),nullif(t.note,''),'') FROM project_hours t WHERE t.project_id=$1 AND t.billable AND t.seconds IS NOT NULL AND "+notBilled+" ORDER BY t.started_at,t.id", project); err != nil {
			return err
		}
		type part struct {
			ID, Seconds int64
			At          time.Time
			What        string
		}
		all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[part])
		if err != nil {
			return err
		}
		if len(all) > 0 && rate <= 0 {
			if len(lines) == 0 {
				return conflict("Enter the price of one hour in the project first.")
			}
			all = nil
		}
		groups, order := map[string]*part{}, []string{}
		last := map[string]time.Time{}
		for i, x := range all {
			hours = append(hours, x.ID)
			key := x.What
			if each {
				key = strconv.Itoa(i)
			}
			if g := groups[key]; g != nil {
				g.Seconds += x.Seconds
				last[key] = x.At
				continue
			}
			groups[key], order = &x, append(order, key)
			last[key] = x.At
		}
		for i, k := range order {
			g := groups[k]
			days := dateIn(g.At.In(loc), billLang(""))
			if to := dateIn(last[k].In(loc), billLang("")); to != days {
				days += " – " + to
			}
			lines = append(lines, quoteItem{ID: fmt.Sprintf("h%d", i+1), Name: first(cutRunes(g.What, 150), "Work on "+cutRunes(name, 120)), Text: days, Qty: math.Max(0.01, math.Round(float64(g.Seconds)/36)/100), Unit: "h", Price: rate})
		}
		if len(lines) == 0 {
			return conflict("There is nothing to charge yet: no finished step with a part of the price, and no open hours that the customer pays for.")
		}
		if len(lines) > 200 {
			return conflict("This would be more than 200 lines. Let the hours of a task stand in one line.")
		}
		if err = tx.QueryRow(ctx, `INSERT INTO bills(company_id,title,contact_id,deal_id,owner_id,currency,items,intro,terms,to_email) SELECT $1,$2,k.id,$3,$4,$5,$6::text::jsonb,$7,$8,k.email FROM contacts k WHERE k.id=$9 RETURNING id`,
			company, cutRunes(ref, 200), deal, null(by), first(cur, s.currencyOf(ctx, company)), mustJSON(billItems(lines)), u.Intro, u.Terms, *contact).Scan(&bill); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "UPDATE project_steps SET bill_id=$2 WHERE id=ANY($1)", steps, bill); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE project_hours SET bill_id=$2 WHERE id=ANY($1)", hours, bill)
		return err
	})
	if err != nil {
		return 0, err
	}
	b, err := readBill(ctx, s.DB.Sys, "b.id=$1", bill)
	if err != nil {
		return 0, err
	}
	if d, err := s.buildBill(ctx, b); err == nil {
		s.DB.Sys.Exec(ctx, "UPDATE bills SET total=$2 WHERE id=$1", bill, d.sums().Total)
	}
	s.billLog(ctx, s.DB.Sys, b, "from_project", by, "", ref)
	s.changed("bills", company)
	s.changed("projects", company)
	return bill, nil
}

// ── the plan: all projects beside each other, and who has how much to do ──

func (s *Server) projectPlan(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	loc := s.locationOf(ctx, id.Company)
	now := time.Now().In(loc)
	from := now.AddDate(0, 0, -(int(now.Weekday())+6)%7-7)
	if v := r.URL.Query().Get("from"); v != "" {
		d, err := time.ParseInLocation("2006-01-02", v, loc)
		if err != nil {
			return nil, badField("from", "Write the day like 2026-08-01.")
		}
		from = d.AddDate(0, 0, -(int(d.Weekday())+6)%7)
	}
	weeks := int(qInt(r, "weeks", 10, 52))
	a, b := from.Format("2006-01-02"), from.AddDate(0, 0, 7*weeks-1).Format("2006-01-02")
	out := M{"from": a, "to": b, "weeks": weeks, "today": now.Format("2006-01-02")}
	mine := ""
	if r.URL.Query().Get("mine") != "" {
		mine = " AND (t.lead_id=" + itoa(id.User) + " OR " + itoa(id.User) + "=ANY(t.people) OR EXISTS (SELECT 1 FROM tasks k WHERE k.project_id=t.id AND k.assignee_id=" + itoa(id.User) + " AND k.done_at IS NULL))"
	}
	return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if out["rows"], err = db.List(ctx, tx, `SELECT t.id,t.number,t.name,(SELECT k.name FROM contacts k WHERE k.id=t.contact_id) AS contact,`+who("t.lead_id")+` AS lead,t.starts_on,t.ends_on,t.status,`+projLate+` AS late,
			(SELECT coalesce(json_agg(json_build_object('id',x.id,'name',x.name,'starts_on',x.starts_on,'ends_on',x.ends_on,'done',x.done_at IS NOT NULL,'late',x.done_at IS NULL AND x.ends_on<$3::text::date) ORDER BY x.position,x.id),'[]') FROM project_steps x WHERE x.project_id=t.id) AS steps
			FROM projects t WHERE (t.status IN ('open','paused') OR t.status='done' AND t.done_at>=$1::text::date) AND t.starts_on<=$2::text::date AND (coalesce(t.ends_on,t.starts_on)>=$1::text::date OR t.status='open')`+mine+` ORDER BY t.status='done',t.starts_on,t.id LIMIT 200`, a, b, out["today"]); err != nil {
			return
		}
		// late work is due now
		out["people"], err = db.List(ctx, tx, `SELECT u.id,u.name,json_agg(coalesce(h.n,0) ORDER BY w) AS hours,sum(coalesce(h.n,0))::float8 AS total,sum(coalesce(h.tasks,0)) AS tasks FROM (SELECT DISTINCT k.assignee_id AS id FROM tasks k JOIN projects t ON t.id=k.project_id AND t.status='open' WHERE k.done_at IS NULL AND k.assignee_id IS NOT NULL`+mine+`) z
			JOIN users u ON u.id=z.id CROSS JOIN generate_series(0,$3::int-1) w LEFT JOIN LATERAL (SELECT sum(coalesce(k.hours,0))::float8 AS n,count(*) AS tasks FROM tasks k JOIN projects t ON t.id=k.project_id AND t.status='open' WHERE k.done_at IS NULL AND k.assignee_id=u.id
				AND greatest((k.due_at AT TIME ZONE $2)::date,$4::text::date)>=$1::text::date+w*7 AND greatest((k.due_at AT TIME ZONE $2)::date,$4::text::date)<$1::text::date+w*7+7) h ON true GROUP BY u.id,u.name ORDER BY u.name`, a, loc.String(), weeks, out["today"])
		return
	})
}

// ── the clock in the background ──

func (s *Server) projectTick(ctx context.Context) {
	s.projectSteps(ctx, 0, 0)
	rows, err := s.DB.Sys.Query(ctx, "UPDATE project_hours x SET seconds=60,note=trim(x.note||' (forgotten clock)') FROM projects p WHERE p.id=x.project_id AND x.seconds IS NULL AND x.started_at<now()-make_interval(secs=>$1) RETURNING x.company_id,coalesce(x.user_id,0),p.id,'P-'||p.number", longTimer.Seconds())
	if err != nil {
		slog.Error("projects: clocks", "err", err)
		return
	}
	type told struct {
		Company, User, ID int64
		Ref               string
	}
	l, _ := pgx.CollectRows(rows, pgx.RowToStructByPos[told])
	for _, x := range l {
		if x.User != 0 {
			s.tellPeople(ctx, x.Company, []int64{x.User}, "project", "Your clock on the project "+x.Ref+" ran for 12 hours and was stopped. Write down the real time.", "Open the project", "/projects/"+itoa(x.ID))
			s.Hub.ToUser(x.User, "ticket_clock", M{})
		}
	}
	// a step is late: the person in charge hears of it once
	if rows, err = s.DB.Sys.Query(ctx, `UPDATE project_steps s SET late_told=true FROM projects p JOIN companies c ON c.id=p.company_id AND c.status<>'suspended' WHERE p.id=s.project_id AND p.status='open' AND s.done_at IS NULL AND NOT s.late_told AND s.ends_on<(now() AT TIME ZONE c.timezone)::date AND extract(hour FROM now() AT TIME ZONE c.timezone)>=8
		AND NOT EXISTS (SELECT 1 FROM project_steps b WHERE b.project_id=p.id AND b.done_at IS NULL AND (b.position,b.id)<(s.position,s.id)) RETURNING s.company_id,coalesce(p.lead_id,0),p.id,'P-'||p.number||' '||p.name||chr(1)||s.name`); err != nil {
		slog.Error("projects: late", "err", err)
		return
	}
	l, _ = pgx.CollectRows(rows, pgx.RowToStructByPos[told])
	for _, x := range l {
		title, step, _ := strings.Cut(x.Ref, "\x01")
		if x.User != 0 {
			s.tellPeople(ctx, x.Company, []int64{x.User}, "project", title+": “"+step+"” is late", "Open the project", "/projects/"+itoa(x.ID))
		}
		s.projectEvent(ctx, x.Company, x.ID, "project.late", M{"step": step})
	}
	// the planned hours run out
	if rows, err = s.DB.Sys.Query(ctx, `WITH h AS (SELECT p.id,CASE WHEN sum(x.seconds)/3600.0>=p.budget_hours THEN 100 WHEN sum(x.seconds)/3600.0>=p.budget_hours*0.8 THEN 80 ELSE 0 END AS n FROM projects p JOIN project_hours x ON x.project_id=p.id WHERE p.status='open' AND p.budget_hours>0 AND p.budget_told<100 GROUP BY p.id)
		UPDATE projects p SET budget_told=h.n FROM h WHERE h.id=p.id AND h.n>p.budget_told RETURNING p.company_id,coalesce(p.lead_id,0),p.id,'P-'||p.number||' '||p.name||': '||CASE WHEN h.n=100 THEN 'all planned hours are used' ELSE '80 percent of the planned hours are used' END`); err != nil {
		slog.Error("projects: hours", "err", err)
		return
	}
	l, _ = pgx.CollectRows(rows, pgx.RowToStructByPos[told])
	for _, x := range l {
		if x.User != 0 {
			s.tellPeople(ctx, x.Company, []int64{x.User}, "project", x.Ref, "Open the project", "/projects/"+itoa(x.ID))
		}
		if strings.HasSuffix(x.Ref, "all planned hours are used") {
			s.projectEvent(ctx, x.Company, x.ID, "project.hours_used", nil)
		}
	}
}

// portalProjects is what a customer sees of the work for them.
func (s *Server) portalProjects(ctx context.Context, p *portal, g *patron, loc *time.Location) (*portalView, error) {
	v := &portalView{Key: "projects", Name: "Projects", Empty: "There are no projects."}
	if !p.has("crm") {
		return v, nil
	}
	rows, err := s.DB.Sys.Query(ctx, `SELECT p.name,p.status,p.starts_on,p.ends_on,coalesce((SELECT json_agg(json_build_array(x.name,x.done_at IS NOT NULL) ORDER BY x.position,x.id) FROM project_steps x WHERE x.project_id=p.id),'[]') FROM projects p
		WHERE p.company_id=$1 AND p.shown AND p.status<>'cancelled' AND (p.contact_id=ANY($2) OR p.organization_id=ANY($3)) ORDER BY p.status='done',p.id DESC LIMIT 100`, p.Company, g.IDs, g.Orgs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x portalRow
		var st string
		var end *time.Time
		var steps [][2]any
		if err = rows.Scan(&x.Title, &st, &x.at, &end, &steps); err != nil {
			return nil, err
		}
		x.Date = "Since " + x.at.Format("2 January 2006")
		if end != nil && st != "done" {
			x.Date += ", until about " + end.Format("2 January 2006")
		}
		was, next, done := []string{}, "", 0
		for _, k := range steps {
			if name, _ := k[0].(string); k[1] == true {
				was = append(was, name)
				done++
			} else if next == "" {
				next = name
			}
		}
		if len(was) > 0 {
			x.Sub = "Done: " + strings.Join(was, ", ")
		}
		switch {
		case st == "done":
			x.State, x.Tone, x.Sub = "Finished", "done", ""
		case st == "paused":
			x.State, x.Tone = "Paused", "off"
		case next != "":
			x.State = fmt.Sprintf("Step %d of %d: %s", done+1, len(steps), next)
		default:
			x.State = "In work"
		}
		v.Rows = append(v.Rows, x)
	}
	return v, rows.Err()
}

// ── routes ──

func (s *Server) projectRoutes() {
	h := func(path, perm string, fn handler) {
		s.handle(path, perm, func(r *http.Request, id *Ident) (any, error) {
			if !id.moduleOn("crm") {
				return nil, forbidden()
			}
			return fn(r, id)
		})
	}
	h("POST /api/projects", projEdit, func(r *http.Request, id *Ident) (any, error) {
		var in newProject
		if err := body(r, &in); err != nil {
			return nil, err
		}
		var n int64
		if err := s.tenant(r, id, func(tx pgx.Tx) (err error) { n, err = s.projectStart(r.Context(), tx, id.Company, id.User, in); return }); err != nil {
			return nil, err
		}
		s.audit(r, id, "created", "projects", n, M{"name": in.Name})
		s.projectNew(r.Context(), id.Company, n, id.User)
		return M{"id": n}, nil
	})
	h("GET /api/projects/{id}", projSee, s.projectSee)
	h("POST /api/projects/{id}/steps", projEdit, s.stepSave)
	h("PATCH /api/projects/{id}/steps/{step}", projEdit, s.stepSave)
	h("DELETE /api/projects/{id}/steps/{step}", projEdit, s.stepDrop)
	h("POST /api/projects/{id}/steps/{step}/done", projSee, s.stepDone)
	h("POST /api/projects/{id}/tasks", projSee, s.projectTask)
	h("PATCH /api/projects/{id}/tasks/{task}", projSee, s.projectTask)
	h("DELETE /api/projects/{id}/tasks/{task}", projEdit, s.projectTaskDrop)
	h("POST /api/projects/{id}/order", projSee, s.projectOrder)
	h("POST /api/projects/{id}/status", projEdit, s.projectStatus)
	h("POST /api/projects/{id}/shift", projEdit, s.projectShift)
	h("POST /api/projects/{id}/clock", projSee, s.projectClock)
	h("POST /api/projects/{id}/hours", projSee, s.projectTimeAdd)
	h("PUT /api/project-hours/{id}", projSee, s.projectTime)
	h("DELETE /api/project-hours/{id}", projSee, s.projectTime)
	h("POST /api/projects/{id}/bill", "bills.edit", func(r *http.Request, id *Ident) (any, error) {
		p, err := s.projectBy(r, id)
		if err != nil {
			return nil, err
		}
		var in struct {
			Each bool `json:"each"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		n, err := s.projectBill(r.Context(), id.Company, id.User, p.ID, in.Each)
		return M{"id": n}, err
	})
	h("POST /api/projects/{id}/files", projSee, func(r *http.Request, id *Ident) (any, error) {
		p, err := s.projectBy(r, id)
		if err != nil {
			return nil, err
		}
		res, row := "contacts", deref(p.Contact)
		if row == 0 {
			res, row = "organizations", deref(p.Org)
		}
		if row == 0 {
			return nil, conflict("Files are kept with the customer. Choose the customer of this project first.")
		}
		out, err := s.fileAdd(r, id, res, row, "project")
		if err != nil {
			return nil, err
		}
		_, err = s.DB.Sys.Exec(r.Context(), "UPDATE record_files SET project_id=$2 WHERE id=ANY($1) AND company_id=$3", out.(M)["ids"], p.ID, id.Company)
		s.changed("projects", id.Company)
		return out, err
	})
	h("GET /api/project-plan", projSee, s.projectPlan)
	h("GET /api/me/project-clock", projSee, func(r *http.Request, id *Ident) (any, error) {
		out, err := db.One(r.Context(), s.DB.Sys, "SELECT x.id,x.project_id,x.task_id,x.started_at,'P-'||p.number AS ref,p.name AS subject FROM project_hours x JOIN projects p ON p.id=x.project_id WHERE x.user_id=$1 AND x.company_id=$2 AND x.seconds IS NULL", id.User, id.Company)
		if db.NotFound(err) {
			return M{"clock": nil}, nil
		}
		return M{"clock": out}, err
	})
	s.v1("GET /v1/projects", "contacts", func(r *http.Request, k *apiKey) (any, error) {
		out := M{}
		return out, s.DB.Tenant(r.Context(), k.Company, func(tx pgx.Tx) (err error) {
			out["projects"], err = db.List(r.Context(), tx, `SELECT p.id,'P-'||p.number AS number,p.name,p.status,p.contact_id,p.organization_id,p.deal_id,p.lead_id AS user_id,p.starts_on,p.ends_on,p.done_at,p.price::float8 AS price,p.currency,
				(SELECT round(coalesce(sum(x.seconds),0)/3600.0,2)::float8 FROM project_hours x WHERE x.project_id=p.id) AS hours,
				(SELECT coalesce(json_agg(json_build_object('id',x.id,'name',x.name,'starts_on',x.starts_on,'ends_on',x.ends_on,'done_at',x.done_at) ORDER BY x.position,x.id),'[]') FROM project_steps x WHERE x.project_id=p.id) AS steps FROM projects p
				WHERE ($1::bigint=0 OR p.contact_id=$1) AND ($2::bigint=0 OR p.id<$2) AND ($3='' OR p.status=$3) ORDER BY p.id DESC LIMIT 200`, qInt(r, "contact_id", 0, 1<<62), qInt(r, "before", 0, 1<<62), r.URL.Query().Get("status"))
			return
		})
	})
	s.v1("POST /v1/projects", "contacts", func(r *http.Request, k *apiKey) (any, error) {
		var in newProject
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Name == "" && in.Template == 0 && in.Deal == 0 {
			return nil, badField("name", "Write a name, or choose a template or a deal.")
		}
		var n int64
		if err := s.DB.Tenant(r.Context(), k.Company, func(tx pgx.Tx) (err error) {
			n, err = s.projectStart(r.Context(), tx, k.Company, 0, in)
			return
		}); err != nil {
			return nil, err
		}
		s.projectNew(r.Context(), k.Company, n, 0)
		return M{"id": n}, nil
	})
}
