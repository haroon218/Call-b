package api

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/provision"
	"github.com/haroon218/call-b/internal/secure"
)

var resources = map[string]*Resource{}

var digitsPlus = regexp.MustCompile(`[^0-9+]`)

func define(r *Resource) { resources[r.Name] = r }

func f(name, label, kind string) Field { return Field{Name: name, Label: label, Kind: kind} }
func (x Field) R() Field               { x.Req = true; return x }
func (x Field) L() Field               { x.List = true; return x }
func (x Field) RO() Field              { x.Read = true; return x }
func (x Field) X(e string) Field       { x.Expr, x.Read = e, true; return x }
func (x Field) D(v any) Field          { x.Default = v; return x }
func (x Field) H(h string) Field       { x.Help = h; return x }
func (x Field) To(r string) Field      { x.Ref = r; return x }
func (x Field) E(v ...string) Field    { x.Enum = v; return x }
func (x Field) B(lo, hi float64) Field { x.Min, x.Max = lo, hi; return x }
func (x Field) O() Field               { x.Once = true; return x }
func (x Field) N() Field               { x.Null = true; return x }
func (x Field) Only(p string) Field    { x.For = p; return x }
func (x Field) When(c string) Field    { x.If = c; return x }

// HelpBy is a help text for each value of another field.
func (x Field) HelpBy(by string, l map[string]string) Field { x.By, x.Helps = by, l; return x }

var digitsOnly = regexp.MustCompile(`[^0-9]`)

// NormPhone turns "0300-1234567" or "+92 300 1234567" into digits with country code, so that they match.
func NormPhone(raw, country string) string {
	raw = strings.TrimSpace(raw)
	d := digitsOnly.ReplaceAllString(raw, "")
	switch {
	case strings.HasPrefix(raw, "+"):
		return d
	case strings.HasPrefix(d, "00"):
		return d[2:]
	case strings.HasPrefix(d, "0") && country != "" && len(d) >= 7:
		return country + d[1:]
	}
	return d
}

func (s *Server) country(h *hook) (c string) {
	h.S.DB.Sys.QueryRow(h.R.Context(), "SELECT country_code FROM companies WHERE id=$1", h.ID.Company).Scan(&c)
	return
}

// companyDefault fills what a company has chosen for itself: its currency, and the first stage of its pipeline.
func companyDefault(h *hook, f *Field) any {
	var v any
	switch {
	case h.ID.Company == 0:
	case f.Name == "currency":
		h.S.DB.Sys.QueryRow(h.R.Context(), "SELECT nullif(settings->>'currency','') FROM companies WHERE id=$1", h.ID.Company).Scan(&v)
	case f.Name == "stage_id":
		var id *int64
		if h.Tx.QueryRow(h.R.Context(), "SELECT g.id FROM stages g JOIN pipelines p ON p.id=g.pipeline_id WHERE g.kind='open' ORDER BY p.position,p.id,g.position,g.id LIMIT 1").Scan(&id); id != nil {
			return float64(*id)
		}
	}
	return v
}

// dealStuck is a deal that stays longer in its stage than the company wants.
const dealStuck = "SELECT g.kind='open' AND g.stuck_days>0 AND t.stage_since<now()-make_interval(days=>g.stuck_days) FROM stages g WHERE g.id=t.stage_id"

func validTZ(h *hook) error {
	if v, ok := h.Vals["timezone"].(string); ok {
		if _, err := time.LoadLocation(v); err != nil || v == "" || v == "Local" {
			return badField("timezone", "Use a time zone such as Asia/Karachi.")
		}
	}
	return nil
}

func hasAll(id *Ident, perms []string) bool {
	if id.outside() {
		return true
	}
	for _, p := range perms {
		if !id.Perms[p] {
			return false
		}
	}
	return true
}

func httpURL(field, v string) error {
	if v != "" && !strings.HasPrefix(v, "https://") && !strings.HasPrefix(v, "http://") {
		return badField(field, "Enter a full address that starts with https://")
	}
	return nil
}

func init() {
	define(&Resource{Name: "users", Label: "Team", One: "person", Table: "users", View: "users.view", Edit: "users.edit", Search: []string{"name", "email"}, Order: "t.name", Where: "NOT t.is_super", NoDelete: true,
		Empty: "Add the people who will use this company account.",
		Extra: "(SELECT number FROM extensions e WHERE e.user_id=t.id) AS extension",
		Fields: []Field{f("name", "Name", "text").R().L(), f("email", "Email", "email").R().L(), f("role_id", "Role", "ref").To("roles").R().L(),
			f("password", "Password", "virtual").H("Empty: they get an email with a link to choose their own. Without a mail server you see a password once."), f("status", "Status", "enum").E("active", "disabled").D("active").L(),
			f("skills", "Skills", "json").H("Skill names with a level from 1 to 5, used by skill-based queues."), f("last_login_at", "Last sign-in", "ts").RO().L(), f("must_change_password", "Must change password", "bool").RO(), f("password_hash", "", "virtual").RO(), f("totp_enabled", "Two-step sign-in", "bool").RO()},
		Before: func(h *hook) error {
			ctx := h.R.Context()
			if h.New {
				var n, max int
				h.S.DB.Sys.QueryRow(ctx, "SELECT max_users,(SELECT count(*) FROM users WHERE company_id=c.id AND status='active' AND client_id IS NULL) FROM companies c WHERE id=$1", h.ID.Company).Scan(&max, &n)
				if n >= max {
					return conflict(fmt.Sprintf("Your plan allows %d users. Disable someone or ask your provider for more.", max))
				}
			} else if !h.ID.outside() {
				// Nobody may edit an account that is more powerful than their own.
				var cur []string
				if err := h.Tx.QueryRow(ctx, "SELECT coalesce(r.permissions,'{}') FROM users u LEFT JOIN roles r ON r.id=u.role_id WHERE u.id=$1", h.Row).Scan(&cur); err != nil {
					return err
				}
				if !hasAll(h.ID, cur) {
					return &Err{403, "forbidden", "This person has more access than you, so you cannot change their account.", ""}
				}
				if h.Row == h.ID.User && (h.Vals["role_id"] != nil || h.str("status") == "disabled") {
					var same bool
					h.Tx.QueryRow(ctx, "SELECT role_id::text=$2 FROM users WHERE id=$1", h.Row, h.str("role_id")).Scan(&same)
					if !same || h.str("status") == "disabled" {
						return bad("You cannot change your own role or disable yourself.")
					}
				}
			}
			if v := h.str("role_id"); v != "" {
				var perms []string
				if err := h.Tx.QueryRow(ctx, "SELECT permissions FROM roles WHERE id=$1::text::bigint", v).Scan(&perms); err != nil {
					return err
				}
				if !hasAll(h.ID, perms) {
					return badField("role_id", "This role has permissions that you do not have yourself.")
				}
			}
			return nil
		},
		After: func(h *hook) error {
			pw := h.str("password")
			if pw == "" && !h.New {
				return nil
			}
			if pw == "" {
				pw = secure.Token(24)
				if _, _, err := h.S.mailFrom(h.R.Context(), h.ID.Company, true); err == nil && h.str("status") != "disabled" {
					h.Out["invited"] = h.str("email") // the link goes out in Done, after the account is saved
				} else {
					pw = secure.Token(9)
					h.Out["password"] = pw
				}
			}
			if p := secure.PasswordProblem(pw); p != "" {
				return badField("password", p)
			}
			_, err := h.Tx.Exec(h.R.Context(), "UPDATE users SET password_hash=$2, must_change_password=true, failed_logins=0, locked_until=NULL WHERE id=$1", h.Row, secure.HashPassword(pw))
			return err
		},
		Done: func(h *hook) error {
			if h.str("password") != "" || h.str("status") == "disabled" {
				h.S.dropUser(h.R.Context(), h.Row)
			}
			h.S.idents.Delete(h.Row)
			if h.Out["invited"] != nil {
				return h.S.passwordLink(h.R.Context(), h.Row, "invite")
			}
			return nil
		}})

	define(&Resource{Name: "roles", Label: "Roles", One: "role", Table: "roles", View: "users.view", Edit: "roles.edit", Search: []string{"name"}, Order: "t.id", Empty: "Create a role to decide what people can see and do.",
		Extra:  "(SELECT count(*) FROM users u WHERE u.role_id=t.id) AS people",
		Fields: []Field{f("name", "Name", "text").R().L(), f("description", "Description", "text").L(), f("permissions", "Permissions", "tags").D([]string{}), f("sidebar", "Sidebar", "json").D(map[string]any{"order": []any{}, "hidden": []any{}}), f("sees", "Sees", "json").D(map[string]any{}), f("is_system", "Built in", "bool").RO()},
		Before: func(h *hook) error {
			if h.Row != 0 && h.Row == h.ID.Role {
				return bad("You cannot change your own role. Ask another administrator.")
			}
			if !h.New && !h.ID.outside() {
				var cur []string
				if err := h.Tx.QueryRow(h.R.Context(), "SELECT permissions FROM roles WHERE id=$1", h.Row).Scan(&cur); err != nil {
					return err
				}
				if !hasAll(h.ID, cur) {
					return &Err{403, "forbidden", "This role has permissions that you do not have yourself.", ""}
				}
			}
			if v, ok := h.Vals["permissions"].(string); ok {
				var p []string
				json.Unmarshal([]byte(v), &p)
				for _, x := range p {
					if permModule[x] == "" {
						return badField("permissions", "Unknown permission: "+x)
					}
				}
				if !hasAll(h.ID, p) {
					return badField("permissions", "You can only give permissions that you have yourself.")
				}
			}
			return checkSees(h)
		},
		Remove: func(h *hook) error {
			if h.Row == h.ID.Role {
				return bad("You cannot delete your own role.")
			}
			return nil
		},
		Done: func(h *hook) error { h.S.idents.Clear(); return nil }})

	define(&Resource{Name: "contacts", Label: "Contacts", One: "contact", Table: "contacts", View: "contacts.view", Edit: "contacts.edit", Search: []string{"name", "phone", "phone_norm", "email", "organization", "alt_phone", "alt_norm"},
		Empty: "Contacts appear here when you add them, import a list, or when someone calls or messages you.",
		Extra: "t.phone_norm, (SELECT max(started_at) FROM calls c WHERE c.contact_id=t.id) AS last_call_at",
		Fields: []Field{f("name", "Name", "text").R().L(), f("phone", "Phone", "phone").L(), f("email", "Email", "email").L(), f("organization", "Company", "text").L(), f("org_id", "Company record", "ref").To("organizations").RO(), f("job_title", "Job title", "text"),
			f("status", "Stage", "enum").E("new", "contacted", "qualified", "customer", "lost").D("new").L(), f("source", "Source", "enum").E("manual", "call", "import", "whatsapp", "messenger", "instagram", "website", "webchat", "telegram", "line", "viber", "own", "sms", "leadads", "order", "email", "api", "crm").D("manual").L(),
			f("owner_id", "Owner", "ref").To("users").L(), f("city", "City", "text"), f("price_list_id", "Price list", "ref").To("price_lists").Only("mod:crm").H("Empty: the list of the company, of a group, or the normal prices."), f("address", "Address", "long"), f("alt_phone", "Second phone", "phone"), f("fax", "Fax", "phone"), f("tags", "Tags", "tags").D([]string{}), f("custom", "Extra fields", "json"), f("email_off_at", "No automatic emails since", "ts").RO(), f("sms_off_at", "No texts since", "ts").RO(), f("created_at", "Added", "ts").RO().L()},
		After: func(h *hook) error {
			if h.New || h.Vals["phone"] != nil {
				_, err := h.Tx.Exec(h.R.Context(), "UPDATE contacts SET phone_norm=$2, updated_at=now() WHERE id=$1", h.Row, NormPhone(h.str("phone"), h.S.country(h)))
				return err
			}
			_, err := h.Tx.Exec(h.R.Context(), "UPDATE contacts SET updated_at=now() WHERE id=$1", h.Row)
			return err
		}})
	define(&Resource{Name: "organizations", Label: "Companies", One: "company", Table: "organizations", Module: "crm", View: "contacts.view", Edit: "contacts.edit", Search: []string{"name", "website", "phone", "email", "city"}, Order: "t.name", Empty: "Companies appear here when a contact has one, or when you add them.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("website", "Website", "text").L(), f("phone", "Phone", "phone").L(), f("fax", "Fax", "phone"), f("email", "Email", "email"), f("industry", "Industry", "text").L(), f("size", "People who work there", "enum").E("1-10", "11-50", "51-200", "201-1000", "1000+"), f("city", "City", "text").L(), f("address", "Address", "long"),
			f("price_list_id", "Price list", "ref").To("price_lists").H("Everybody of this company pays these prices in quotes and invoices."), f("owner_id", "Owner", "ref").To("users").L(), f("tags", "Tags", "tags").D([]string{}), f("about", "About", "long"), f("custom", "Extra fields", "json"), f("people", "People", "int").X("SELECT count(*) FROM contacts k WHERE k.org_id=t.id").L(), f("open_deals", "Open deals", "int").X("SELECT count(*) FROM deals d JOIN stages g ON g.id=d.stage_id AND g.kind='open' WHERE d.org_id=t.id").L(), f("created_at", "Added", "ts").RO()},
		Before: func(h *hook) error {
			if h.Vals["name"] == nil {
				return nil
			}
			var taken bool
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT exists(SELECT 1 FROM organizations WHERE lower(name)=lower($1) AND id<>$2)", h.str("name"), h.Row).Scan(&taken); err != nil {
				return err
			}
			if taken {
				return badField("name", "There is a company with this name already.")
			}
			return nil
		},
		After: func(h *hook) error {
			_, err := h.Tx.Exec(h.R.Context(), "UPDATE organizations SET updated_at=now() WHERE id=$1", h.Row)
			return err
		}})
	define(&Resource{Name: "pipelines", Label: "Pipelines", One: "pipeline", Table: "pipelines", Module: "crm", View: "deals.view", Edit: "settings.edit", Order: "t.position,t.id", Empty: "Add a pipeline for each kind of business, for example sales and renewals.",
		Extra:  "(SELECT count(*) FROM deals d JOIN stages g ON g.id=d.stage_id WHERE g.pipeline_id=t.id) AS deals",
		Fields: []Field{f("name", "Name", "text").R().L(), f("position", "Position", "int").D(0), f("ask_reason", "Ask why when a deal is lost", "bool").D(true).L()},
		After: func(h *hook) error {
			if !h.New {
				return nil
			}
			_, err := h.Tx.Exec(h.R.Context(), "INSERT INTO stages(company_id,pipeline_id,name,position,kind,color,chance) VALUES ($1,$2,'New',0,'open','#7b8fb8',25),($1,$2,'In talks',1,'open','#4d7ee0',50),($1,$2,'Offer sent',2,'open','#8b6bd6',75),($1,$2,'Won',3,'won','#1d4ed8',100),($1,$2,'Lost',4,'lost','#94a3b8',0)", h.ID.Company, h.Row)
			return err
		},
		Remove: func(h *hook) error {
			var deals, left int
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT (SELECT count(*) FROM deals d JOIN stages g ON g.id=d.stage_id WHERE g.pipeline_id=$1),(SELECT count(*) FROM pipelines WHERE id<>$1)", h.Row).Scan(&deals, &left); err != nil {
				return err
			}
			if deals > 0 {
				return conflict(fmt.Sprintf("There are %d deals in this pipeline. Move or delete them first.", deals))
			}
			if left == 0 {
				return conflict("This is the only pipeline. Rename it instead.")
			}
			return nil
		}})
	define(&Resource{Name: "stages", Label: "Deal stages", One: "stage", Table: "stages", View: "deals.view", Edit: "settings.edit", Order: "(SELECT position FROM pipelines p WHERE p.id=t.pipeline_id),t.pipeline_id,t.position,t.id", Empty: "Add stages to build your pipeline.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("pipeline_id", "Pipeline", "ref").To("pipelines").O().L(), f("position", "Position", "int").L().D(0), f("kind", "Meaning", "enum").E("open", "won", "lost").D("open").L(), f("chance", "Chance to win (%)", "int").D(50).B(0, 100).L().When("kind=open").H("For the forecast."),
			f("stuck_days", "Warn after days in this stage", "int").D(0).B(0, 3650).L().When("kind=open").H("0: never."), f("color", "Colour", "text").D("#64748b")},
		Remove: func(h *hook) error {
			var n int
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT count(*) FROM deals WHERE stage_id=$1", h.Row).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return conflict(fmt.Sprintf("There are %d deals in this stage. Move them first.", n))
			}
			return nil
		}})
	define(&Resource{Name: "lost_reasons", Label: "Reasons for lost deals", One: "reason", Table: "lost_reasons", Module: "crm", View: "deals.view", Edit: "settings.edit", Order: "t.position,t.id", Empty: "Add the usual reasons. The sales report counts them.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("position", "Position", "int").D(0).L()}})
	define(&Resource{Name: "deals", Label: "Deals", One: "deal", Table: "deals", View: "deals.view", Edit: "deals.edit", Search: []string{"title"}, Order: "t.position,t.id", Empty: "No deals yet.",
		Marks: map[string]string{"stuck": dealStuck, "open": "(SELECT g.kind FROM stages g WHERE g.id=t.stage_id)='open'"}, Flags: [][2]string{{"stuck", "Too long in its stage"}, {"open", "Still open"}},
		Extra: "(SELECT k.phone FROM contacts k WHERE k.id=t.contact_id) AS contact_phone,(" + dealStuck + ") AS stuck,round(" + atHome("t") + ",2) AS home_amount,home_currency(t.company_id) AS home_currency",
		Fields: []Field{f("title", "Title", "text").R().L(), f("contact_id", "Contact", "ref").To("contacts").L(), f("org_id", "Company", "ref").To("organizations"), f("pipeline_id", "Pipeline", "ref").To("pipelines").X("SELECT g.pipeline_id FROM stages g WHERE g.id=t.stage_id"), f("stage_id", "Stage", "ref").To("stages").R().L(), f("lost_reason_id", "Why was it lost?", "ref").To("lost_reasons"), f("lost_note", "More about it", "text"),
			f("amount", "Amount", "num").D(0).B(0, 1e12).L(), f("currency", "Currency", "text").D("USD"), f("owner_id", "Owner", "ref").To("users").L(), f("expected_close", "Expected close", "date").L(), f("position", "Position", "num").D(0), f("notes", "Notes", "long"), f("custom", "Extra fields", "json"), f("stage_since", "In this stage since", "ts").RO(), f("closed_at", "Closed", "ts").RO(), f("created_at", "Created", "ts").RO()},
		Before: func(h *hook) error {
			if h.Vals["stage_id"] == nil || h.Vals["lost_reason_id"] != nil {
				return nil
			}
			var ask bool
			err := h.Tx.QueryRow(h.R.Context(), "SELECT g.kind='lost' AND p.ask_reason AND exists(SELECT 1 FROM lost_reasons) AND NOT exists(SELECT 1 FROM deals d WHERE d.id=$2 AND (d.lost_reason_id IS NOT NULL OR d.stage_id=g.id)) FROM stages g JOIN pipelines p ON p.id=g.pipeline_id WHERE g.id=$1::text::bigint", h.str("stage_id"), h.Row).Scan(&ask)
			if err == nil && ask && h.ID.moduleOn("crm") && h.ID.file == nil { // old deals from a file have no reason
				return badField("lost_reason_id", "Choose why this deal was lost.")
			}
			return err
		},
		After: func(h *hook) error {
			_, err := h.Tx.Exec(h.R.Context(), "UPDATE deals d SET updated_at=now(), closed_at=CASE WHEN s.kind='open' THEN NULL ELSE coalesce(d.closed_at,now()) END FROM stages s WHERE s.id=d.stage_id AND d.id=$1", h.Row)
			return err
		}})
	define(&Resource{Name: "tasks", Label: "Tasks", One: "task", Table: "tasks", View: "contacts.view", Edit: "contacts.edit", Search: []string{"title"}, Order: "t.done_at NULLS FIRST, t.due_at NULLS LAST", Empty: "Nothing to do. Add a task or a call-back reminder.",
		Extra: "(SELECT k.phone FROM contacts k WHERE k.id=t.contact_id) AS contact_phone", Fields: []Field{f("title", "Task", "text").R().L(), f("kind", "Type", "enum").E("call", "email", "meeting", "todo").D("call").L(), f("due_at", "Due", "ts").L(), f("contact_id", "Contact", "ref").To("contacts").L(), f("assignee_id", "Assigned to", "ref").To("users").L(), f("project_id", "Project", "ref").To("projects").RO().L().Only(projSee), f("step", "Step", "text").X("(SELECT x.name FROM project_steps x WHERE x.id=t.step_id)").Only(projSee), f("done_at", "Done", "ts"), f("notes", "Notes", "long")},
		Done: func(h *hook) error { // a step of a project is done with its last task
			if h.Vals == nil {
				wake(h.S.projWake)
				return nil
			}
			var p *int64
			if h.S.DB.Sys.QueryRow(h.R.Context(), "SELECT project_id FROM tasks WHERE id=$1", h.Row).Scan(&p) == nil && p != nil {
				h.S.projectSteps(h.R.Context(), *p, h.ID.User)
				h.S.changed("projects", h.ID.Company)
			}
			return nil
		}})
	define(&Resource{Name: "notes", Label: "Notes", One: "note", Table: "notes", View: "contacts.view", Edit: "contacts.edit", Empty: "No notes yet.",
		Fields: []Field{f("contact_id", "Contact", "ref").To("contacts").R().O(), f("body", "Note", "long").R().L(), f("user_id", "By", "ref").To("users").RO().L(), f("created_at", "Written", "ts").RO().L()},
		After: func(h *hook) error {
			if !h.New {
				return nil
			}
			_, err := h.Tx.Exec(h.R.Context(), "UPDATE notes SET user_id=$2 WHERE id=$1", h.Row, h.ID.User)
			return err
		}})
	define(&Resource{Name: "dispositions", Label: "Call outcomes", One: "outcome", Table: "dispositions", View: "", Edit: "settings.edit", Order: "t.position,t.id", Empty: "Add the outcomes agents can choose after a call.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("kind", "Meaning", "enum").E("success", "neutral", "failure", "callback", "dnc").D("neutral").L().H("“callback” schedules another call. “dnc” adds the number to the do-not-call list."), f("again_minutes", "In a campaign, call again after (minutes)", "int").D(0).B(0, 525600).L().H("0: the person is finished. For example 10080 for one week later."), f("position", "Position", "int").D(0).L()}})
	define(&Resource{Name: "break_reasons", Label: "Break reasons", One: "break reason", Table: "break_reasons", View: "", Edit: "settings.edit", Order: "t.id", Empty: "Add reasons agents can pick when they take a break.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("max_minutes", "Minutes allowed", "int").D(15).B(1, 480).L(), f("paid", "Paid", "bool").D(true).L()}})

	// ── phone system ──
	define(&Resource{Name: "extensions", Label: "Extensions", One: "extension", Table: "extensions", View: "telephony.view", Edit: "telephony.edit", Search: []string{"number", "name"}, Order: "t.number", Empty: "Give each person an extension so that they can take calls in the browser or on a desk phone.",
		Extra: "t.endpoint_id",
		Fields: []Field{f("number", "Number", "text").R().L().H("2 to 6 digits, for example 101."), f("name", "Name", "text").R().L(), f("user_id", "Person", "ref").To("users").L(), f("kind", "Phone", "enum").E("webrtc", "sip").D("webrtc").L().H("webrtc: softphone in the browser. sip: desk phone or app."),
			f("secret", "SIP password", "secret").When("kind=sip").H("Leave empty to create one. It is shown once."), f("ring_seconds", "Ring for (seconds)", "int").D(25).B(5, 120), f("voicemail", "Voicemail", "bool").D(true).L(), f("record_calls", "Record calls", "bool").D(true), f("enabled", "Enabled", "bool").D(true).L()},
		Before: func(h *hook) error {
			if n, ok := h.Vals["number"].(string); ok {
				if err := numberFree(h, "extensions", n); err != nil {
					return err
				}
			}
			if h.New && h.str("kind") == "sip" && h.str("secret") == "" {
				h.Vals["secret"] = secure.Token(15)
				h.Out["secret"] = h.Vals["secret"]
			}
			if p := h.str("secret"); p != "" && len(p) < 12 {
				return badField("secret", "Use at least 12 characters. Weak SIP passwords are attacked within hours.")
			}
			if !h.New && (h.ID.file == nil || !h.ID.file.dry) { // a phone signs in again only when its way in changes, not when someone forwards their calls
				kind, _ := h.Vals["kind"].(string)
				on, set := h.Vals["enabled"].(bool)
				h.S.DB.Sys.Exec(h.R.Context(), "DELETE FROM ps_contacts WHERE endpoint=(SELECT endpoint_id FROM extensions WHERE id=$1 AND company_id=$2 AND ($3 OR $4 OR ($5<>'' AND kind<>$5)))", h.Row, h.ID.Company, h.str("secret") != "", set && !on, kind)
			}
			return nil
		},
		Remove: func(h *hook) error {
			var ep *string
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT endpoint_id FROM extensions WHERE id=$1", h.Row).Scan(&ep); err != nil {
				return err
			}
			if ep != nil {
				return provision.Remove(h.R.Context(), h.S.DB.Sys, *ep)
			}
			return nil
		},
		Done: func(h *hook) error { return provision.Extension(h.R.Context(), h.S.DB.Sys, h.S.Box, h.Row) }})

	trunkFields := []Field{f("name", "Name", "text").R().L(), f("host", "Provider address", "text").R().L().H("Host name or IP from your SIP provider."), f("port", "Port", "int").D(5060).B(1, 65535), f("mode", "Sign-in", "enum").E("register", "ip").D("register").L().H("By IP address means that the provider trusts the address of your server."),
		f("username", "Username", "text"), f("secret", "Password", "secret"), f("transport", "Connection", "enum").E("transport-udp", "transport-tcp", "transport-tls").D("transport-udp").H("Encrypted lines usually have a port of their own, most often 5061."),
		f("media", "Sound", "enum").E("plain", "srtp_maybe", "srtp_only").D("plain").When("transport=transport-tls").H("Encrypted sound (SRTP). With “only encrypted”, a call without it is refused."), f("ca", "Authority of the provider", "long").When("transport=transport-tls").H("Only when the certificate of the provider is not from a public authority. Paste the text that begins with BEGIN CERTIFICATE. Only this trunk trusts it."), f("codecs", "Codecs", "text").D("ulaw,alaw,g722"),
		f("match_ips", "Provider IPs", "text").H("Comma separated. Incoming calls are accepted only from these. Empty: use the provider address."), f("number_format", "Numbers are sent", "enum").E("as_dialed", "plus", "digits", "double_zero", "national").D("as_dialed").H("How the provider wants to see a number."),
		f("country_code", "Country code of the provider", "text").When("number_format=national").H("For example 92. Numbers of this country are sent with a 0 in front, all others with 00."), f("tech_prefix", "Tech prefix", "text").H("Digits that some providers want in front of every number."), f("caller_id", "Default caller ID", "phone"), f("max_channels", "Max calls", "int").D(30).B(1, 5000), f("t38", "Faxes over the internet (T.38)", "bool").D(false).H("Ask your provider if they have it. Faxes are then not sent as sound, and fewer break off."), f("enabled", "Enabled", "bool").D(true).L()}
	trunkBefore := func(h *hook) error {
		if v, ok := h.Vals["host"].(string); ok && !provision.ValidHost(v) {
			return badField("host", "Enter a host name or an IP address.")
		}
		if v, ok := h.Vals["codecs"].(string); ok && !provision.ValidCodecs(v) {
			return badField("codecs", "Use names such as ulaw,alaw,g722,opus separated by commas.")
		}
		if v := h.str("match_ips"); v != "" && !provision.ValidIPs(v) {
			return badField("match_ips", "Enter IP addresses or ranges separated by commas.")
		}
		if v := h.str("username"); !provision.ValidSIPUser(v) {
			return badField("username", "The username has characters that are not allowed.")
		}
		if v := h.str("caller_id"); !provision.ValidNumber(v) {
			return badField("caller_id", "Enter digits only, with an optional +.")
		}
		if v := h.str("country_code"); !regexp.MustCompile(`^[0-9]{0,4}$`).MatchString(v) {
			return badField("country_code", "Enter one to four digits, without + or 0.")
		} else if h.str("number_format") == "national" && v == "" {
			return badField("country_code", "Enter the country code, for example 92.")
		}
		if v := h.str("tech_prefix"); !regexp.MustCompile(`^[0-9*#]{0,12}$`).MatchString(v) {
			return badField("tech_prefix", "Use up to 12 digits, * or #.")
		}
		if v := h.str("ca"); strings.TrimSpace(v) != "" {
			if err := provision.ReadCA(v); err != nil {
				return badField("ca", err.Error())
			}
		}
		if v, ok := h.Vals["transport"].(string); ok && v != "transport-tls" { // the keys of the sound would be sent in the clear
			if h.New && strings.HasPrefix(h.str("media"), "srtp") {
				return badField("media", "Encrypted sound needs an encrypted connection.")
			}
			h.Vals["media"], h.Vals["ca"] = "plain", ""
		} else if strings.HasPrefix(h.str("media"), "srtp") {
			var now string
			if h.Tx.QueryRow(h.R.Context(), "SELECT transport FROM trunks WHERE id=$1", h.Row).Scan(&now); !ok && now != "transport-tls" {
				return badField("media", "Encrypted sound needs an encrypted connection.")
			}
		}
		if h.New && h.str("mode") == "register" && (h.str("username") == "" || h.str("secret") == "") {
			return badField("username", "Registering needs a username and a password.")
		}
		return nil
	}
	trunkRemove := func(h *hook) error {
		var ok bool
		if h.Tx.QueryRow(h.R.Context(), "SELECT true FROM trunks WHERE id=$1 AND (company_id=$2 OR $3)", h.Row, h.ID.Company, h.ID.Company == 0).Scan(&ok) != nil {
			return notFound()
		}
		h.S.DB.Sys.Exec(h.R.Context(), "DELETE FROM ps_transports WHERE id='transport-tls-t'||$1::text", h.Row)
		return provision.Remove(h.R.Context(), h.S.DB.Sys, provision.TrunkEndpoint(h.Row))
	}
	trunkDone := func(h *hook) error { return h.S.trunkSaved(h.R.Context(), h.Row) }
	define(&Resource{Name: "trunks", Module: lineMods, Label: "Trunks", One: "trunk", Table: "trunks", View: "telephony.view", Edit: "telephony.edit", Search: []string{"name", "host"}, Order: "t.name", Where: "t.kind='sip'", Empty: "Connect a SIP provider to make and receive outside calls.",
		Extra: "(t.company_id IS NULL) AS shared, t.endpoint_id, (t.transport='transport-tls') AS encrypted, t.tls_ok, t.tls_problem, t.tls_issuer, t.tls_until, t.tls_at", Fields: trunkFields, Before: trunkBefore, Remove: trunkRemove, Done: trunkDone})
	define(&Resource{Name: "shared_trunks", Label: "Carriers", One: "carrier", Table: "trunks", Platform: true, Where: "t.company_id IS NULL AND t.kind='sip'", Search: []string{"name", "host"}, Order: "t.name", Empty: "Add the SIP provider that carries the calls of your companies.",
		Extra: "t.endpoint_id,(t.transport='transport-tls') AS encrypted,t.tls_ok,t.tls_problem,t.tls_issuer,t.tls_until,t.tls_at,(SELECT count(*) FROM numbers n WHERE n.trunk_id=t.id) AS numbers,(SELECT count(*) FROM trunk_companies c WHERE c.trunk_id=t.id) AS companies", Fields: append(slices.Clone(trunkFields), f("everyone", "For every company", "bool").D(true).L().H("Off: only the companies you choose on the page of this carrier.")), Before: trunkBefore, Remove: trunkRemove, Done: trunkDone})

	define(&Resource{Name: "prefixes", Label: "Prefixes", One: "rule", Table: "prefixes", Platform: true, Search: []string{"prefix", "name"}, Order: "t.prefix,t.priority", Empty: "Choose a carrier for the first digits of a number, or close a destination.",
		Fields: []Field{f("prefix", "Number starts with", "text").L().H("With the country code, without + or 00. For example 92300. Empty matches every number."), f("name", "Destination", "text").L(), f("action", "What happens", "enum").E("route", "block", "allow").D("route").R().L().H("Allow is an exception from a shorter prefix that is refused."),
			f("trunk_id", "Carrier", "ref").To("shared_trunks").L().When("action=route"), f("strip_digits", "Remove first digits", "int").D(0).B(0, 15).When("action=route"), f("prepend", "Then add", "text").When("action=route"), f("priority", "Order", "int").D(10).L().When("action=route").H("Lower is tried first. The next carrier is tried when one fails."),
			f("company_id", "Only for", "ref").To("companies").L().H("Empty: for every company."), f("enabled", "Enabled", "bool").D(true).L()},
		Before: func(h *hook) error {
			if v, ok := h.Vals["prefix"].(string); ok {
				v = strings.TrimPrefix(strings.TrimPrefix(digitsPlus.ReplaceAllString(v, ""), "+"), "00")
				if !regexp.MustCompile(`^[0-9]{0,15}$`).MatchString(v) {
					return badField("prefix", "Enter up to 15 digits.")
				}
				h.Vals["prefix"] = v
			}
			if v := h.str("prepend"); !regexp.MustCompile(`^[+0-9*#]{0,15}$`).MatchString(v) {
				return badField("prepend", "Use digits, +, * or #.")
			}
			act := h.str("action")
			if act == "" && !h.New {
				h.Tx.QueryRow(h.R.Context(), "SELECT action FROM prefixes WHERE id=$1", h.Row).Scan(&act)
			}
			if act == "route" || act == "" {
				_, sent := h.Vals["trunk_id"]
				if (h.New || sent || h.str("action") != "") && h.str("trunk_id") == "" {
					return badField("trunk_id", "Choose the carrier for these numbers.")
				}
			} else {
				h.Vals["trunk_id"], h.Vals["strip_digits"], h.Vals["prepend"] = nil, "0", ""
			}
			return nil
		}})

	define(&Resource{Name: "numbers", Label: "Numbers", One: "number", Table: "numbers", View: "telephony.view", Edit: "telephony.edit", Search: []string{"number", "label"}, Order: "t.number", Empty: "Add your phone numbers and choose where their calls go.",
		Fields: []Field{f("number", "Number", "phone").R().L().H("Exactly as the provider sends it, for example 922135550100."), f("label", "Label", "text").L(), f("trunk_id", "Trunk", "ref").To("trunks").R().L(), f("dest_type", "Calls go to", "enum").E("flow", "queue", "extension", "group", "room", "ai", "fax").L(), f("dest_id", "Destination", "int"), f("fax_line_id", "Faxes on this number go to", "ref").To("fax_lines").Only("mod:fax").H("For a number that people call too. When a fax machine is on the line, the call goes to this fax line.")},
		Before: func(h *hook) error {
			ctx := h.R.Context()
			if v, ok := h.Vals["number"].(string); ok {
				v = strings.TrimPrefix(regexp.MustCompile(`[\s()-]`).ReplaceAllString(v, ""), "+")
				if !regexp.MustCompile(`^[0-9]{3,15}$`).MatchString(v) {
					return badField("number", "Enter 3 to 15 digits.")
				}
				h.Vals["number"] = v
			}
			if v := h.str("trunk_id"); v != "" {
				var own bool
				if h.Tx.QueryRow(ctx, "SELECT company_id IS NOT NULL FROM trunks WHERE id=$1::text::bigint", v).Scan(&own); !own && !h.ID.Super {
					var same bool
					h.Tx.QueryRow(ctx, "SELECT trunk_id::text=$2 AND ($3='' OR number=$3) FROM numbers WHERE id=$1", h.Row, v, h.str("number")).Scan(&same)
					if !same {
						return badField("trunk_id", "Numbers on a shared trunk are assigned by your provider.")
					}
				}
			}
			h.together("numbers", "dest_type", "dest_id")
			t, hasT := h.Vals["dest_type"].(string)
			d := h.str("dest_id")
			if hasT && t != "" {
				tbl := map[string]string{"flow": "flows", "queue": "queues", "extension": "extensions", "group": "ring_groups", "room": "conference_rooms", "ai": phoneAgents, "fax": "fax_lines"}[t]
				var ok bool
				if h.Tx.QueryRow(ctx, "SELECT true FROM "+tbl+" WHERE id=$1::text::bigint", d).Scan(&ok); !ok {
					return badField("dest_id", "Choose where calls to this number go.")
				}
			} else if d != "" && !hasT {
				return badField("dest_type", "Choose the kind of destination too.")
			}
			return nil
		},
		Remove: func(h *hook) error { // a number of the provider is given back, it does not disappear
			var theirs bool
			h.Tx.QueryRow(h.R.Context(), "SELECT n.group_id IS NOT NULL OR t.id IS NOT NULL AND t.company_id IS NULL FROM numbers n LEFT JOIN trunks t ON t.id=n.trunk_id WHERE n.id=$1", h.Row).Scan(&theirs)
			if theirs && !h.ID.Super {
				return conflict("This number belongs to your provider. Give it back under Get a number.")
			}
			return nil
		},
		Done: func(h *hook) error { h.S.faxTrunks(h.R.Context()); return nil }})
	define(&Resource{Name: "outbound_routes", Module: lineMods, Label: "Outbound routes", One: "route", Table: "outbound_routes", View: "telephony.view", Edit: "telephony.edit", Order: "t.priority,length(t.prefix) DESC", Empty: "Add a route to choose the trunk for outgoing calls.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("prefix", "Number starts with", "text").L().H("Empty matches every number."), f("trunk_id", "Trunk", "ref").To("trunks").R().L(), f("strip_digits", "Remove first digits", "int").D(0).B(0, 15), f("prepend", "Then add", "text"), f("caller_id", "Caller ID", "phone").L(), f("priority", "Priority", "int").D(10).L().H("Lower is tried first."), f("enabled", "Enabled", "bool").D(true).L()},
		Before: func(h *hook) error {
			for _, k := range []string{"prefix", "prepend", "caller_id"} {
				if !provision.ValidNumber(h.str(k)) {
					return badField(k, "Enter digits only, with an optional +.")
				}
			}
			return nil
		}})
	define(&Resource{Name: "schedules", Label: "Opening hours", One: "schedule", Table: "schedules", View: "", Edit: "telephony.edit|settings.edit", Order: "t.name", Empty: "Add opening hours to use in call flows.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("timezone", "Time zone", "text").D("UTC").R().L(), f("weekly", "Weekly hours", "json").D(map[string]any{}), f("holidays", "Closed on", "json").D([]any{})}, Before: validTZ})
	define(&Resource{Name: "audio_files", Label: "Audio", One: "audio file", Table: "audio_files", View: "", Edit: "telephony.edit", Search: []string{"name"}, Order: "t.name", NoCreate: true, Empty: "Upload a recording or type text to turn into speech.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("kind", "Type", "text").RO().L(), f("tts_text", "Text", "long").RO(), f("tts_lang", "Language", "text").RO(), f("seconds", "Length", "num").RO().L(), f("created_at", "Added", "ts").RO().L()}})

	define(&Resource{Name: "hold_music", Label: "Hold music", One: "hold music", Table: "hold_music", Module: "calls|telephony|dialer", View: "telephony.view|queues.view", Edit: "telephony.edit", Search: []string{"name"}, Order: "t.main DESC,t.name", Empty: "Callers hear standard music. Add your own from files on the page Audio.",
		Extra:  "(SELECT count(*) FROM queues q WHERE q.music_id=t.id) AS queues",
		Fields: []Field{f("name", "Name", "text").R().L(), f("files", "Audio files", "ints").To("audio_files").R().L().H("Played one after the other, then from the beginning. A file with a spoken offer between two songs works well."), f("seconds", "Length", "num").X("(SELECT round(sum(a.seconds)) FROM audio_files a WHERE a.id=ANY(t.files))").L(), f("shuffle", "Start with another file for each caller", "bool").D(false), f("main", "Main hold music", "bool").D(false).L().H("For held calls, and for queues without their own.")},
		Before: func(h *hook) error {
			if v, ok := h.Vals["files"].(string); ok && (v == "[]" || v == "") {
				return badField("files", "Choose at least one audio file.")
			}
			if h.str("main") == "true" {
				_, err := h.Tx.Exec(h.R.Context(), "UPDATE hold_music SET main=false WHERE main AND id<>$1", h.Row)
				return err
			}
			return nil
		}})

	// ── queues ──
	define(&Resource{Name: "queues", Label: "Queues", One: "queue", Table: "queues", View: "queues.view", Edit: "queues.edit", Search: []string{"name"}, Order: "t.name", Empty: "Create a queue and add agents to it.",
		Extra: "(SELECT count(*) FROM queue_members m WHERE m.queue_id=t.id) AS members,(SELECT count(*) FROM queue_members m WHERE m.queue_id=t.id AND m.signed_in) AS signed_in",
		Fields: []Field{f("name", "Name", "text").R().L(), f("number", "Internal number", "text").L().H("Agents can dial or transfer to it."), f("enabled", "Enabled", "bool").D(true).L(),
			// who gets the call
			f("strategy", "Ring order", "enum").E("longest_idle", "round_robin", "fewest_calls", "ring_all", "skills", "linear", "random", "weighted").D("longest_idle").L(), f("required_skill", "Skill needed", "text").When("strategy=skills"),
			f("ring_seconds", "Ring each agent for (seconds)", "int").D(20).B(5, 120), f("next_level_seconds", "Ask the next level after (seconds)", "int").D(0).B(0, 3600).H("0: at once, when everybody of a level is busy."), f("same_agent_seconds", "Wait for the agent they know (seconds)", "int").D(0).B(0, 600).H("The one who spoke to this customer last. 0: off."),
			f("priority", "Priority", "int").D(0).B(-100, 100).H("Higher is served first when agents work in several queues."), f("open_join", "Agents may join by themselves", "bool").D(false),
			// what callers hear
			f("welcome_audio_id", "Welcome message", "ref").To("audio_files"), f("hear", "While waiting they hear", "enum").E("music", "ringing").D("music"), f("music_id", "Hold music", "ref").To("hold_music").When("hear=music").H("Empty: the main hold music of the company."), f("announce_position", "Tell callers their position", "bool").D(true), f("announce_wait", "Tell callers how long it may take", "bool").D(false),
			f("announce_seconds", "Every (seconds)", "int").D(45).B(15, 600), f("message_audio_id", "Repeated message", "ref").To("audio_files").H("For example your website or your offers."), f("message_seconds", "Repeat it every (seconds)", "int").D(60).B(15, 1800), f("callback_enabled", "Offer a call back", "bool").D(false).H("Callers can press 1 to keep their place and be called back."),
			// limits
			f("max_wait_seconds", "Longest wait (seconds)", "int").D(300).B(5, 7200), f("max_waiting", "Most callers waiting", "int").D(50).B(1, 1000), f("when_empty", "When no agent is there", "enum").E("let_in", "nobody_here", "nobody_ready").D("let_in").H("Callers who are not let in go on as if nobody answered in time."), f("leave_empty", "The same for callers who already wait", "bool").D(false).When("when_empty=nobody_here|nobody_ready"),
			f("else_ai_id", "When nobody answers in time", "ref").To("phone_agents").H("An AI agent takes the caller. Empty: they hear that everybody is busy. In a call flow the step decides."),
			// agents
			f("wrapup_seconds", "Wrap-up after a call (seconds)", "int").D(20).B(0, 900), f("pause_after_missed", "Break after missed calls", "int").D(3).B(0, 20).H("An agent who misses this many calls in a row goes on a break. 0: never."), f("tell_agent", "Tell the agent before the caller comes on", "enum").E("nothing", "queue", "queue_and_wait").D("nothing"),
			f("record_calls", "Record calls", "bool").D(true), f("script", "Agent script", "long").H("Shown to the agent. Use {{name}}, {{phone}} or any call variable."),
			// goals
			f("sla_seconds", "Answer target (seconds)", "int").D(20).B(1, 3600).L(), f("warn_waiting", "Warn when callers wait: more than", "int").D(5).B(1, 1000), f("warn_seconds", "Warn when someone waits (seconds)", "int").D(60).B(5, 7200), f("notify_emails", "Email these people about missed calls and voicemail", "tags").D([]string{}).H("One address each. Empty: nobody.")},
		Before: func(h *hook) error {
			if err := emailList(h, "notify_emails"); err != nil {
				return err
			}
			if n := h.str("number"); n != "" {
				if err := numberFree(h, "queues", n); err != nil {
					return err
				}
			}

			return nil
		}})
	define(&Resource{Name: "queue_members", Label: "Agents", One: "agent", Table: "queue_members", View: "queues.view", Edit: "queues.edit", Order: "t.level,t.id", Empty: "Nobody answers this queue yet.",
		Fields: []Field{f("queue_id", "Queue", "ref").To("queues").R().O(), f("user_id", "Person", "ref").To("users").R().L().O(), f("level", "Level", "int").D(1).B(1, 10).L().H("Level 1 rings first."), f("signed_in", "Signed in", "bool").D(true).L()}})
	const what = `CASE t.event WHEN 'ENTERQUEUE' THEN 'Started to wait'||coalesce(', at place '||nullif(t.data3,''),'') WHEN 'CONNECT' THEN 'Answered after '||t.data1||' s' WHEN 'COMPLETEAGENT' THEN 'Ended by the agent after '||t.data2||' s' WHEN 'COMPLETECALLER' THEN 'Ended by the caller after '||t.data2||' s'
		WHEN 'RINGNOANSWER' THEN 'Not answered, rang '||(t.data1::numeric/1000)::int||' s' WHEN 'ABANDON' THEN 'Gave up after '||t.data3||' s, at place '||t.data1 WHEN 'EXITWITHTIMEOUT' THEN 'Waited too long, '||t.data3||' s' WHEN 'EXITEMPTY' THEN 'No agent was there any more' WHEN 'WITHDRAW' THEN CASE t.data4 WHEN 'callback' THEN 'Asked for a call back' WHEN 'transferred' THEN 'Moved elsewhere' WHEN 'one agent' THEN 'Given to one agent' WHEN 'taken' THEN 'Taken by a colleague' WHEN 'timeout' THEN 'Nobody was free in time' ELSE 'Taken out' END
		WHEN 'PAUSEALL' THEN 'Break'||coalesce(': '||nullif(t.data1,''),'') WHEN 'UNPAUSEALL' THEN 'Back from the break' ELSE initcap(lower(t.event)) END`
	define(&Resource{Name: "queue_log", Label: "Queue log", One: "entry", Table: "queue_log", View: "floor.view", Edit: "floor.view", NoCreate: true, NoDelete: true, Search: []string{"event"}, Empty: "Nobody waited in a queue yet.",
		Fields: []Field{f("at", "When", "ts").RO().L(), f("queue_id", "Queue", "ref").To("queues").RO().L(), f("event", "Kind", "enum").E("ENTERQUEUE", "CONNECT", "COMPLETEAGENT", "COMPLETECALLER", "RINGNOANSWER", "ABANDON", "EXITWITHTIMEOUT", "EXITEMPTY", "WITHDRAW", "PAUSEALL", "UNPAUSEALL").RO(), f("what", "What happened", "text").X(what).L(), f("user_id", "Agent", "ref").To("users").RO().L(), f("call_id", "Call", "long").X("t.call_id::text").L()}})
	define(&Resource{Name: "callbacks", Label: "Callbacks", One: "callback", Table: "callbacks", View: "callbacks.view", Edit: "callbacks.view", Order: "t.status IN ('done','failed'), t.due_at", Empty: "Callers who asked for a call back appear here.",
		Fields: []Field{f("phone", "Phone", "phone").R().O().L(), f("contact_id", "Contact", "ref").To("contacts").RO().L(), f("queue_id", "Queue", "ref").To("queues").L().H("The system calls as soon as an agent of this queue is free."), f("user_id", "Person", "ref").To("users").L().H("This person gets a reminder and calls."), f("due_at", "When", "ts").L(), f("note", "Note", "text").L(), f("status", "Status", "enum").E("pending", "dialing", "done", "failed").L(), f("attempts", "Tries", "int").RO().L(), f("done_at", "Called at", "ts").RO()},
		Before: callbackBefore})

	// ── dialer: see dialer.go ──
	define(&Resource{Name: "dnc", Label: "Do not call", One: "number", Table: "dnc", View: "campaigns.view|outreach.view", Edit: "campaigns.edit|outreach.edit", Search: []string{"phone"}, Empty: "Numbers here are never dialed by campaigns or robo calls.",
		Fields: []Field{f("phone", "Phone", "phone").R().L(), f("reason", "Reason", "text").L(), f("created_at", "Added", "ts").RO().L()},
		Before: func(h *hook) error {
			if v, ok := h.Vals["phone"].(string); ok {
				h.Vals["phone"] = NormPhone(v, h.S.country(h))
				if h.str("phone") == "" {
					return badField("phone", "Enter a phone number.")
				}
			}
			return nil
		}})

	// ── order confirmation ──
	define(&Resource{Name: "robocall_templates", Label: "Call scripts", One: "script", Table: "robocall_templates", View: "orders.view", Edit: "orders.edit", Order: "t.name", Empty: "Write what customers hear and what each key does.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("lang", "Language", "text").D("en").L(), f("greeting", "Message", "long").R().H("Use {{customer_name}}, {{order_number}}, {{amount}}, {{currency}}, {{items}}, {{store}}."), f("keys", "Keys", "json").D([]any{}), f("queue_id", "Talk to agents in", "ref").To("queues").L(), f("flow_id", "Use a call flow instead", "ref").To("flows"), f("ai_agent_id", "Let an AI agent call instead", "ref").To("phone_agents").H("It talks with the customer about the order. The keys below still work when the AI is not available."),
			f("repeat_times", "Repeat the message", "int").D(2).B(1, 5), f("caller_id", "Caller ID", "phone"), f("max_attempts", "Tries", "int").D(3).B(1, 10).L(), f("retry_minutes", "Wait between tries (minutes)", "int").D(30).B(1, 1440), f("delay_minutes", "Wait after the order (minutes)", "int").D(0).B(0, 1440), f("wa_first_minutes", "Ask on WhatsApp first, call after (minutes)", "int").D(0).B(0, 1440).H("0: call at once. Needs a WhatsApp template with buttons for yes and no."), f("address_text", "Question about the address", "long").H("Empty: “We will send it to {{address}}. Press 1 if this address is complete, or 2 to say it again.”"), f("address_ask", "Before the customer says the address", "text").H("Empty: “Please say your full address after the tone. Then press the hash key.”"), f("address_done", "After the address", "text").H("Empty: “Thank you, we have written it down.”"), f("window_start", "Call from", "time").D("09:00"), f("window_end", "Call until", "time").D("21:00"), f("is_default", "Default script", "bool").D(false).L()},
		Before: func(h *hook) error {
			v, ok := h.Vals["keys"].(string)
			if !ok {
				return nil
			}
			var keys []struct{ Key, Action, Say string }
			if json.Unmarshal([]byte(v), &keys) != nil {
				return badField("keys", "The keys are not in the right format.")
			}
			seen := map[string]bool{}
			for _, k := range keys {
				if !regexp.MustCompile(`^[0-9]$`).MatchString(k.Key) || seen[k.Key] {
					return badField("keys", "Use each key from 0 to 9 once.")
				}
				seen[k.Key] = true
				if !slices.Contains([]string{"confirm", "cancel", "change", "agent", "repeat", "pay"}, k.Action) {
					return badField("keys", "Choose what key "+k.Key+" does.")
				}
			}
			return nil
		},
		After: func(h *hook) error {
			if h.str("is_default") == "true" {
				_, err := h.Tx.Exec(h.R.Context(), "UPDATE robocall_templates SET is_default=false WHERE id<>$1 AND is_default", h.Row)
				return err
			}
			return nil
		}})
	define(&Resource{Name: "stores", Label: "Online shops", One: "shop", Table: "stores", View: "orders.view", Edit: "orders.edit", Order: "t.name", Empty: "Connect a shop so that new orders are confirmed by phone.",
		Extra: "t.public_id, t.last_event_at, t.account, t.tokens_until, t.read_at, t.read_error, t.no_phone",
		Fields: []Field{f("name", "Name", "text").R().L(), f("platform", "Platform", "enum").E("shopify", "woocommerce", "magento", "daraz", "custom").R().O().L(), f("base_url", "Shop address", "text").L().HelpBy("platform", map[string]string{"shopify": "For example https://my-shop.myshopify.com", "woocommerce": "For example https://shop.example.com", "magento": "For example https://shop.example.com", "daraz": "Pakistan: https://api.daraz.pk. Bangladesh: https://api.daraz.com.bd. Sri Lanka: https://api.daraz.lk. Nepal: https://api.daraz.com.np"}),
			f("webhook_secret", "Webhook secret", "secret").When("platform=shopify|woocommerce|custom").HelpBy("platform", map[string]string{"shopify": "The signing secret that Shopify shows under Notifications, Webhooks.", "woocommerce": "The secret that you typed in the webhook. Leave it empty and we create one.", "custom": "Your shop signs its requests with it. Leave it empty and we create one."}),
			f("credentials", "API access", "secret").When("platform=shopify|woocommerce|magento|daraz").HelpBy("platform", map[string]string{"shopify": "To write the result back: the Admin API access token, or client ID:client secret.", "woocommerce": "To write the result back: consumer_key:consumer_secret.", "magento": "The four values of an integration, with colons between them: consumer key, consumer secret, access token, token secret. Or only the access token.", "daraz": "The key and the secret of your app at open.daraz.com, with a colon between them."}), f("read_minutes", "Look for new orders every (minutes)", "int").D(3).B(1, 1440).When("platform=magento|daraz"), f("template_id", "Call script", "ref").To("robocall_templates").L(), f("only_cod", "Only cash on delivery", "bool").D(true).L(), f("write_back", "Update the order in the shop", "bool").D(true), f("enabled", "Enabled", "bool").D(true).L()},
		Before: func(h *hook) error {
			if h.New && h.str("webhook_secret") == "" {
				h.Vals["webhook_secret"] = secure.Token(24)
				if p := h.str("platform"); p != "magento" && p != "daraz" { // we ask these two for orders
					h.Out["webhook_secret"] = h.Vals["webhook_secret"]
				}
			}
			if u := h.str("base_url"); h.New && u == "" && (h.str("platform") == "magento" || h.str("platform") == "daraz") {
				return badField("base_url", "Enter the address of the shop. We ask it for new orders.")
			}
			if c, ok := h.Vals["credentials"].(string); ok && c != "" {
				if !h.New { // another key needs its own sign-in
					h.Tx.Exec(h.R.Context(), "UPDATE stores SET tokens_enc='',tokens_until=NULL,account='',read_error='' WHERE id=$1 AND platform='daraz'", h.Row)
				}
			}
			return httpURL("base_url", h.str("base_url"))
		},
		Done: func(h *hook) error {
			if h.Vals != nil {
				h.S.DB.Sys.Exec(h.R.Context(), "UPDATE stores SET read_due_at=now() WHERE id=$1", h.Row)
			}
			return nil
		}})
	define(&Resource{Name: "api_keys", Label: "API keys", One: "API key", Table: "api_keys", View: "api.edit", Edit: "api.edit", Empty: "Create a key to send orders, start calls or embed the dialer.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("prefix", "Starts with", "text").RO().L(), f("scopes", "Can", "tags").R().L().H("messages: read and send messages. contacts: read and write contacts. posts: plan posts. knowledge: fill and ask the knowledge base. data: read lists and reports. events: subscribe to events. articles: read and write articles of the blog. search: read the numbers of Google search. orders: send orders. calls: start calls. dialer: sign agents in to the embedded dialer."), f("allowed_origins", "Allowed websites", "tags").D([]string{}).H("Sites that may embed the dialer, for example https://crm.example.com"), f("last_used_at", "Last used", "ts").RO().L(), f("revoked_at", "Revoked", "ts")},
		Before: func(h *hook) error {
			if v, ok := h.Vals["scopes"].(string); ok {
				var sc []string
				json.Unmarshal([]byte(v), &sc)
				if len(sc) == 0 {
					return badField("scopes", "Choose at least one.")
				}
				for _, x := range sc {
					if !slices.Contains(scopeNames, x) {
						return badField("scopes", "Unknown scope: "+x)
					}
				}
			}
			if v, ok := h.Vals["allowed_origins"].(string); ok {
				var o []string
				json.Unmarshal([]byte(v), &o)
				for _, x := range o {
					if !regexp.MustCompile(`^https?://[A-Za-z0-9.-]+(:[0-9]+)?$`).MatchString(x) {
						return badField("allowed_origins", "Write sites as https://example.com without a path.")
					}
				}
			}
			if h.New {
				k := "sy_" + secure.Token(30)
				h.Out["key"] = k
				h.Vals["_key"] = k
			}
			return nil
		}})
	define(&Resource{Name: "webhooks", Label: "Webhooks", One: "webhook", Table: "webhooks", View: "api.edit", Edit: "api.edit", Empty: "Get a signed request when something happens.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("url", "Address", "text").R().L(), f("events", "Events", "tags").R().L().H("What we tell the other system."), f("format", "Written for", "enum").E("json", "slack", "discord", "teams").D("json").L().H("json is for your own software and tools like Zapier, Make and n8n. The others write a sentence into a channel."), f("secret", "Signing secret", "secret"), f("enabled", "Enabled", "bool").D(true).L()},
		Before: func(h *hook) error {
			if v, ok := h.Vals["events"].(string); ok {
				var ev []string
				json.Unmarshal([]byte(v), &ev)
				for _, x := range ev {
					if !slices.Contains(WebhookEvents, x) {
						return badField("events", "Unknown event: "+x)
					}
				}
			}
			if h.New && h.str("secret") == "" {
				h.Vals["secret"] = "whsec_" + secure.Token(24)
				h.Out["secret"] = h.Vals["secret"]
			}
			return httpURL("url", h.str("url"))
		}})
	define(&Resource{Name: "webhook_deliveries", Label: "Deliveries", One: "delivery", Table: "webhook_deliveries", View: "api.edit", Edit: "api.edit", NoCreate: true, NoDelete: true, Empty: "Nothing sent yet.",
		Fields: []Field{f("event", "Event", "text").RO().L(), f("url", "Address", "text").RO().L(), f("status", "Status", "enum").E("pending", "delivered", "failed").RO().L(), f("attempts", "Tries", "int").RO().L(), f("response_code", "Reply", "int").RO().L(), f("response", "Reply text", "long").RO(), f("payload", "Payload", "json").RO(), f("created_at", "Created", "ts").RO().L()}})
	define(&Resource{Name: "audit_logs", Label: "Audit log", One: "entry", Table: "audit_logs", View: "audit.view", Edit: "audit.view", NoCreate: true, NoDelete: true, Search: []string{"user_name", "action", "entity"}, Empty: "Nothing recorded yet.",
		Fields: []Field{f("created_at", "When", "ts").RO().L(), f("user_name", "Who", "text").RO().L(), f("action", "Did", "text").RO().L(), f("entity", "To", "text").RO().L(), f("entity_id", "ID", "text").RO().L(), f("detail", "Details", "json").RO().L(), f("ip", "IP", "text").RO().L()}})

	// ── platform ──
	define(&Resource{Name: "plans", Label: "Plans", One: "plan", Table: "plans", Platform: true, Order: "t.price_month", Empty: "Create plans to give companies the same limits and modules.",
		Extra:  "(SELECT count(*) FROM companies c WHERE c.plan_id=t.id) AS companies",
		Fields: []Field{f("name", "Name", "text").R().L(), f("price_month", "Price per month", "num").D(0).B(0, 1e9).L(), f("currency", "Currency", "text").D("USD"), f("max_users", "Users", "int").D(10).B(1, 100000).L(), f("max_channels", "Calls at once", "int").D(10).B(1, 100000).L(), f("modules", "Modules", "tags").D([]string{}).L()}})
	define(&Resource{Name: "companies", Label: "Companies", One: "company", Table: "companies", Platform: true, Search: []string{"name", "slug"}, NoCreate: true, Order: "t.name", Empty: "Create your first customer.",
		Extra: `(SELECT count(*) FROM users u WHERE u.company_id=t.id AND u.status='active' AND u.client_id IS NULL) AS users,(SELECT count(*) FROM calls c WHERE c.company_id=t.id AND c.started_at>now()-interval '30 days') AS calls_30d,
			(SELECT coalesce(sum(talk_seconds),0)/60 FROM calls c WHERE c.company_id=t.id AND c.started_at>now()-interval '30 days') AS minutes_30d,t.reseller_id,(SELECT y.name FROM companies y WHERE y.id=t.reseller_id) AS reseller`,
		Fields: []Field{f("name", "Name", "text").R().L(), f("slug", "Short name", "text").RO().L(), f("status", "Status", "enum").E("trial", "active", "suspended").D("active").L(), f("plan_id", "Plan", "ref").To("plans").L(), f("modules", "Modules", "tags"), f("max_users", "Users", "int").B(1, 100000), f("max_channels", "Calls at once", "int").B(1, 100000), f("files_mb", "Space for files (MB)", "int").B(0, 10000000).H("Files on contacts, companies and deals. 0: no files."), f("timezone", "Time zone", "text"), f("country_code", "Country code", "text"), f("trial_ends_at", "Trial ends", "ts"), f("created_at", "Created", "ts").RO().L()},
		Before: func(h *hook) error {
			if cur := h.str("billing_currency"); cur != "" && !h.New {
				var theirs int
				h.Tx.QueryRow(h.R.Context(), "SELECT count(*) FROM companies c WHERE c.reseller_id=$1 AND c.billing_currency<>$2", h.Row, cur).Scan(&theirs)
				if theirs > 0 {
					return badField("billing_currency", "The customers of this reseller count in its currency. Move them first.")
				}
			}
			if v, ok := h.Vals["modules"].(string); ok {
				var m []string
				json.Unmarshal([]byte(v), &m)
				for _, x := range m {
					if x != sellerMod && !slices.Contains(AllModules(), x) {
						return badField("modules", "Unknown module: "+x)
					}
				}
			}
			return validTZ(h)
		},
		Remove: func(h *hook) error {
			var live int
			h.Tx.QueryRow(h.R.Context(), "SELECT count(*) FROM companies WHERE id=$1 AND status<>'suspended'", h.Row).Scan(&live)
			if live > 0 {
				return conflict("Suspend the company first. Deleting removes all of its data.")
			}
			var theirs int
			h.Tx.QueryRow(h.R.Context(), "SELECT count(*) FROM companies WHERE reseller_id=$1", h.Row).Scan(&theirs)
			if theirs > 0 {
				return conflict("This company is a reseller and has " + counted(theirs, "customer") + ". Move them first, under Resellers.")
			}
			if _, err := h.Tx.Exec(h.R.Context(), "WITH v AS (UPDATE invoices SET status='void' WHERE reseller_id=$1 AND status IN ('open','draft') RETURNING id) UPDATE payments SET status='cancelled' WHERE invoice_id IN (SELECT id FROM v) AND status IN ('open','check')", h.Row); err != nil {
				return err
			}
			if h.S.PBX != nil {
				h.S.PBX.EndCalls(h.Row)
			}
			rows, err := h.Tx.Query(h.R.Context(), "SELECT endpoint_id FROM extensions WHERE company_id=$1 AND endpoint_id IS NOT NULL UNION SELECT endpoint_id FROM desk_phones WHERE company_id=$1 AND endpoint_id IS NOT NULL UNION SELECT endpoint_id FROM trunks WHERE company_id=$1 AND endpoint_id IS NOT NULL", h.Row)
			if err != nil {
				return err
			}
			eps := []string{}
			for rows.Next() {
				var e string
				rows.Scan(&e)
				eps = append(eps, e)
			}
			rows.Close()
			for _, e := range eps {
				for _, t := range []string{"ps_endpoints", "ps_auths", "ps_aors", "ps_registrations", "ps_endpoint_id_ips"} {
					if _, err := h.Tx.Exec(h.R.Context(), "DELETE FROM "+t+" WHERE id IN ($1::text,$1::text||'-out')", e); err != nil {
						return err
					}
				}
			}
			// Deals point at stages without cascade, and users at roles.
			for _, q := range []string{"DELETE FROM deals WHERE company_id=$1", "UPDATE numbers n SET company_id=NULL,dest_type='',dest_id=NULL WHERE n.company_id=$1 AND (n.group_id IS NOT NULL OR EXISTS (SELECT 1 FROM trunks t WHERE t.id=n.trunk_id AND t.company_id IS NULL))", "DELETE FROM numbers WHERE company_id=$1", "UPDATE users SET role_id=NULL WHERE company_id=$1"} {
				if _, err := h.Tx.Exec(h.R.Context(), q, h.Row); err != nil {
					return err
				}
			}
			return nil
		},
		Done: func(h *hook) error { h.S.idents.Clear(); return nil }})

	orderResources()
	commResources()
	metaResources()
	webResources()
	appResources()
	lineResources()
	chatResources()
	moreResources()
	callcentreResources()
	billingResources()
	clientResources()
	whatsappResources()
	waCallResources()
	richResources()
	shopResources()
	serviceResources()
	aiCallResources()
	payResources()
	parcelResources()
	returnResources()
	caseResources()
	smsResources()
	outreachResources()
	marketingResources()
	pushResources()
	surveyResources()
	eventResources()
	blogResources()
	helpResources()
	rewardResources()
	networkResources()
	channelResources()
	reviewResources()
	mentionResources()
	crmResources()
	landingResources()
	growthResources()
	consentResources()
	siteResources()
	planResources()
	boardResources()
	alertResources()
	repResources()
	askResources()
	drillResources()
	defineJourneys()
	invoiceResources()
	newsResources()
	adsResources()
	openResources()
	phoneResources()
	dialerResources()
	automationResource()
	// api_keys stores a hash; the key itself is only in the reply.
	resources["api_keys"].After = func(h *hook) error {
		k, ok := h.Vals["_key"].(string)
		if !ok {
			return nil
		}
		_, err := h.Tx.Exec(h.R.Context(), "UPDATE api_keys SET prefix=$2, key_hash=$3 WHERE id=$1", h.Row, k[:9], secure.SHA(k))
		return err
	}
}

// WebhookEvents a customer can subscribe to.
var WebhookEvents = []string{"automation.failed", "clock.in", "clock.out", "hours.approved", "hours.overtime", "commission.approved", "commission.paid", "practice.scored", "journey.stopped", "journey.done", "visit.started", "visit.done", "visit.nobody", "visit.missed", "project.started", "project.step_done", "project.late", "project.hours_used", "project.done", "number.resting", "number.back", "data_request.created", "person.erased", "email.received", "video.waiting", "video.ended", "video.notes", "call.started", "call.answered", "call.ended", "call.callback", "call.rated", "ai_call.ended", "call.written", "order.confirmed", "order.cancelled", "order.review", "order.changed", "order.paid", "order.redeliver", "order.refused", "order.change_requested", "order.agent", "order.no_answer", "order.failed", "parcel.problem", "parcel.answered", "return.asked", "return.changed", "balance.low", "balance.empty", "contact.created", "email.returned", "email.spam", "lead.assigned", "lead.late", "ticket.created", "ticket.replied", "ticket.answered", "ticket.late", "ticket.resolved", "ticket.rated", "meeting.booked", "meeting.moved", "meeting.cancelled", "meeting.soon", "meeting.held", "leave.asked", "leave.approved", "leave.denied", "leave.cancelled", "plan.published", "alert.started", "alert.ended", "meeting.missed", "deal.stuck", "quote.sent", "quote.opened", "quote.question", "quote.accepted", "quote.declined", "quote.expired", "quote.paid", "fax.received", "fax.sent", "fax.failed", "document.sent", "document.opened", "document.signed", "document.declined", "document.done", "document.expired", "invoice.sent", "invoice.opened", "invoice.paid", "invoice.late", "invoice.credited", "help.published", "help.feedback", "account.opened", "account.changed", "file.added", "file.ending", "voicemail.received", "message.received", "message.heard", "conversation.handed_over", "conversation.closed", "conversation.rated", "form.answered", "link.clicked", "chat.order", "chat.order_changed", "chat.order_failed", "chat.request", "sms.received", "sms.delivered", "sms.failed", "robo_call.answered", "robo_call.ended", "payment.paid", "payment.check", "payment.expired", "parcel.moved", "contact.confirmed", "site.visit", "site.page", "site.product", "site.cart_left", "site.notifications_on", "site.product_left", "product.wanted", "product.back", "product.cheaper", "coupon.given", "coupon.used", "contact.level", "customer.group", "plan.budget", "marketing.check", "survey.answered", "event.registered", "event.waiting", "event.cancelled", "event.came", "event.missed", "article.published", "reward.joined", "reward.earned", "reward.level", "reward.taken", "reward.expiring", "reward.changed", "friend.joined", "friend.ordered", "review.received", "mention.received", "site.order", "site.event", "contact.opted_out", "contact.opted_in", "whatsapp.number_changed", "whatsapp.call_permission", "lead.received", "ads.rule", "post.published", "post.failed", "deal.won", "deal.lost", "record.created", "record.changed", "record.deleted", "message.sent", "message.status"}

// loud events come with every message. They go to webhooks, but start no automations: an automation that sends a message would start itself.
var loud = []string{"message.sent", "message.status"}

var scopeNames = []string{"hours", "commissions", "messages", "contacts", "posts", "knowledge", "data", "events", "orders", "calls", "dialer", "payments", "parcels", "tickets", "quotes", "documents", "emails", "faxes", "video", "products", "invoices", "outreach", "records", "articles", "help", "search", "privacy", "files"}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
