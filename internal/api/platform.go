package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

func db1(ctx context.Context, s *Server, sql string, args ...any) (json.RawMessage, error) {
	return db.One(ctx, s.DB.Sys, sql, args...)
}

type NewCompany struct {
	Name, Slug, Timezone string
	CountryCode          string   `json:"country_code"`
	PlanID               *int64   `json:"plan_id"`
	Modules              []string `json:"modules"`
	MaxUsers             int      `json:"max_users"`
	MaxChannels          int      `json:"max_channels"`
	TrialDays            int      `json:"trial_days"`
	AdminName            string   `json:"admin_name"`
	AdminEmail           string   `json:"admin_email"`
	AdminPassword        string   `json:"admin_password"`
	Reseller             int64    `json:"-"`
}

// CreateCompany makes the company with its first administrator, roles and sensible defaults.
func CreateCompany(ctx context.Context, d *db.DB, in NewCompany) (id int64, password string, err error) {
	in.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
	if strings.TrimSpace(in.Name) == "" {
		return 0, "", badField("name", "Name is required.")
	}
	if !regexp.MustCompile(`^[a-z][a-z0-9]{1,19}$`).MatchString(in.Slug) {
		return 0, "", badField("slug", "Use 2 to 20 small letters and digits, starting with a letter.")
	}
	if in.Timezone == "" {
		in.Timezone = "UTC"
	}
	if _, e := time.LoadLocation(in.Timezone); e != nil {
		return 0, "", badField("timezone", "Use a time zone such as Asia/Karachi.")
	}
	if !strings.Contains(in.AdminEmail, "@") {
		return 0, "", badField("admin_email", "Enter a valid email address.")
	}
	if in.AdminName == "" {
		in.AdminName = "Administrator"
	}
	password = in.AdminPassword
	if password == "" {
		password = secure.Token(9)
	}
	if p := secure.PasswordProblem(password); p != "" {
		return 0, "", badField("admin_password", p)
	}
	for _, m := range in.Modules {
		if !slices.Contains(AllModules(), m) {
			return 0, "", badField("modules", "Unknown module: "+m)
		}
	}
	err = pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		if in.PlanID != nil {
			var pm []string
			var u, c int
			if e := tx.QueryRow(ctx, "SELECT modules,max_users,max_channels FROM plans WHERE id=$1", *in.PlanID).Scan(&pm, &u, &c); e != nil {
				return badField("plan_id", "That plan does not exist.")
			}
			if len(in.Modules) == 0 {
				in.Modules = pm
			}
			if in.MaxUsers == 0 {
				in.MaxUsers = u
			}
			if in.MaxChannels == 0 {
				in.MaxChannels = c
			}
		}
		if in.Modules == nil {
			in.Modules = AllModules()
		}
		if in.MaxUsers <= 0 {
			in.MaxUsers = 10
		}
		if in.MaxChannels <= 0 {
			in.MaxChannels = 10
		}
		status := "active"
		var ends *time.Time
		if in.TrialDays > 0 {
			t := time.Now().AddDate(0, 0, in.TrialDays)
			status, ends = "trial", &t
		}
		if e := tx.QueryRow(ctx, "INSERT INTO companies(name,slug,status,plan_id,modules,max_users,max_channels,timezone,country_code,trial_ends_at,reseller_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,nullif($11::bigint,0)) RETURNING id",
			in.Name, in.Slug, status, in.PlanID, in.Modules, in.MaxUsers, in.MaxChannels, in.Timezone, digitsOnly.ReplaceAllString(in.CountryCode, ""), ends, in.Reseller).Scan(&id); e != nil {
			return e
		}
		var admin int64
		for i, r := range roleSeeds {
			var rid int64
			if e := tx.QueryRow(ctx, "INSERT INTO roles(company_id,name,description,permissions,is_system) VALUES($1,$2,$3,$4,true) RETURNING id", id, r.Name, r.Desc, r.Perms).Scan(&rid); e != nil {
				return e
			}
			if i == 0 {
				admin = rid
			}
		}
		if _, e := tx.Exec(ctx, "INSERT INTO users(company_id,role_id,name,email,password_hash,must_change_password) VALUES($1,$2,$3,$4,$5,$6)", id, admin, in.AdminName, strings.TrimSpace(in.AdminEmail), secure.HashPassword(password), in.AdminPassword == ""); e != nil {
			return e
		}
		if _, e := tx.Exec(ctx, "INSERT INTO pipelines(company_id,name) VALUES($1,'Sales')", id); e != nil {
			return e
		}
		_, e := tx.Exec(ctx, `
			WITH l AS (INSERT INTO lost_reasons(company_id,name,position) VALUES ($1::bigint,'Too expensive',0),($1,'Chose somebody else',1),($1,'No budget',2),($1,'No answer anymore',3),($1,'Does not fit',4)),
			a AS (INSERT INTO stages(company_id,name,position,kind,color,chance) VALUES ($1::bigint,'New',0,'open','#7b8fb8',20),($1,'Contacted',1,'open','#4d7ee0',40),($1,'Proposal',2,'open','#8b6bd6',70),($1,'Won',3,'won','#1d4ed8',100),($1,'Lost',4,'lost','#94a3b8',0)),
			b AS (INSERT INTO dispositions(company_id,name,kind,position) VALUES ($1,'Sale made','success',0),($1,'Interested','neutral',1),($1,'Call back later','callback',2),($1,'Not interested','failure',3),($1,'Wrong number','failure',4),($1,'Do not call again','dnc',5)),
			k AS (INSERT INTO robocall_templates(company_id,name,lang,greeting,keys,is_default) VALUES ($1,'Standard script','en','Hello {{customer_name}}. This is {{store}}. You ordered {{items}} for {{amount}} {{currency}}. Press 1 to confirm your order. Press 2 to cancel it. Press 9 to hear this again.','[{"key":"1","action":"confirm"},{"key":"2","action":"cancel"},{"key":"9","action":"repeat"}]',true))
			,lk AS (INSERT INTO leave_kinds(company_id,name,days_year,ask,notice_days,paid,private) VALUES ($1,'Holiday',20,true,7,true,false),($1,'Sick',0,false,0,true,true),($1,'Unpaid leave',0,true,7,false,false)),
			sk AS (INSERT INTO shift_kinds(company_id,name,starts,ends,parts) SELECT $1,x.a,x.b::time,x.c::time,'[{"name":"Break","after":120,"minutes":15},{"name":"Lunch","after":240,"minutes":30}]' FROM (VALUES ('Morning','08:00','16:00'),('Day','10:00','18:00'),('Evening','14:00','22:00')) x(a,b,c))
			, os AS (INSERT INTO order_setup(company_id) VALUES ($1)), cs AS (INSERT INTO case_setup(company_id) VALUES ($1)), rs AS (INSERT INTO return_setup(company_id) VALUES ($1))
			INSERT INTO break_reasons(company_id,name,max_minutes,paid) VALUES ($1,'Short break',15,true),($1,'Lunch',60,false),($1,'Meeting',60,true),($1,'Training',120,true)`, id)
		if e == nil {
			_, e = tx.Exec(ctx, "SELECT usual_signs($1),usual_returns($1)", id)
		}
		return e
	})
	return
}

func (s *Server) createCompany(r *http.Request, id *Ident) (any, error) {
	var in NewCompany
	if err := body(r, &in); err != nil {
		return nil, err
	}
	return s.newCompany(r, id, in)
}

func (s *Server) newCompany(r *http.Request, id *Ident, in NewCompany) (M, error) {
	cid, pw, err := CreateCompany(r.Context(), s.DB, in)
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "created", "companies", cid, M{"name": in.Name})
	out := M{"id": cid, "admin_email": in.AdminEmail, "admin_password": pw}
	if in.AdminPassword == "" { // with a mail server the administrator gets a link instead of a password that others have seen
		var admin int64
		if s.DB.Sys.QueryRow(r.Context(), "SELECT id FROM users WHERE company_id=$1 ORDER BY id LIMIT 1", cid).Scan(&admin) == nil && s.passwordLink(r.Context(), admin, "invite") == nil {
			delete(out, "admin_password")
			out["invited"] = in.AdminEmail
		}
	}
	return out, nil
}

func (s *Server) actAs(r *http.Request, id *Ident) (any, error) {
	cid, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	co, err := db1(r.Context(), s, "SELECT id,name FROM companies WHERE id=$1", cid)
	if err != nil {
		return nil, err
	}
	c := *id
	if err = s.letIn(r.Context(), &c, cid, 0); err != nil {
		return nil, err
	}
	s.audit(r, &c, "opened_company", "companies", cid, nil)
	return co, nil
}

func (s *Server) platformStats(r *http.Request, id *Ident) (any, error) {
	out := M{}
	head, err := db1(r.Context(), s, `SELECT (SELECT count(*) FROM companies) companies,(SELECT count(*) FROM companies WHERE status='active') active,(SELECT count(*) FROM companies WHERE status='trial') trial,(SELECT count(*) FROM companies WHERE status='suspended') suspended,
		(SELECT count(*) FROM users WHERE NOT is_super AND status='active' AND client_id IS NULL) users,(SELECT count(*) FROM calls WHERE started_at>now()-interval '24 hours') calls_24h,(SELECT count(*) FROM calls WHERE ended_at IS NULL) live_calls,
		(SELECT coalesce(sum(p.price_month),0) FROM companies c JOIN plans p ON p.id=c.plan_id WHERE c.status='active') mrr,(SELECT pg_database_size(current_database())) db_bytes`)
	if err != nil {
		return nil, err
	}
	days, err := db.List(r.Context(), s.DB.Sys, `SELECT to_char(d,'YYYY-MM-DD') AS day,(SELECT count(*) FROM calls WHERE started_at>=d AND started_at<d+interval '1 day') calls FROM generate_series(current_date-29,current_date,interval '1 day') d`)
	if err != nil {
		return nil, err
	}
	top, err := db.List(r.Context(), s.DB.Sys, `SELECT c.id,c.name,c.max_channels,count(k.id) calls,coalesce(sum(k.talk_seconds),0)/60 minutes FROM companies c LEFT JOIN calls k ON k.company_id=c.id AND k.started_at>now()-interval '30 days' GROUP BY c.id ORDER BY 4 DESC LIMIT 8`)
	out["head"], out["days"], out["top"] = head, days, top
	if s.PBX != nil {
		out["asterisk"] = s.PBX.Health(r.Context())
	}
	return out, err
}

// ── Asterisk tables: every row Asterisk reads can be seen and changed here ──

type astTable struct {
	Name, Label, Hint, Key string
	ReadOnly               bool
	Managed                string // rows with ids matching this are written by the panel
	Reload                 []string
}

var astTables = []astTable{
	{Name: "ast_config_static", Label: "Config files", Hint: "Dialplan, RTP, CDR, CEL, answering-machine detection and global PJSIP settings, by file and section.", Key: "id", Reload: []string{"pbx_config.so", "res_rtp_asterisk.so", "cdr_adaptive_odbc.so", "cel_odbc.so", "app_amd.so", "res_musiconhold.so", "app_queue.so"}},
	{Name: "ps_transports", Label: "Transports", Hint: "Addresses and ports Asterisk listens on. Changes need an Asterisk restart.", Key: "id"},
	{Name: "ps_endpoints", Label: "Endpoints", Hint: "Phones and trunks. Read live at every call.", Key: "id", Managed: `^[ct][0-9]`},
	{Name: "ps_auths", Label: "Auths", Hint: "Sign-in details for endpoints and trunks.", Key: "id", Managed: `^[ct][0-9]`},
	{Name: "ps_aors", Label: "AORs", Hint: "Where an endpoint can be reached and how many devices may register.", Key: "id", Managed: `^[ct][0-9]`},
	{Name: "ps_contacts", Label: "Registered devices", Hint: "Devices that are registered now. Asterisk writes these rows.", Key: "id", ReadOnly: true},
	{Name: "ps_registrations", Label: "Trunk registrations", Hint: "Sign-ins from Asterisk to SIP providers.", Key: "id", Managed: `^t[0-9]`, Reload: []string{"res_pjsip_outbound_registration.so"}},
	{Name: "ps_endpoint_id_ips", Label: "IP identification", Hint: "Which addresses belong to which trunk.", Key: "id", Managed: `^t[0-9]`},
	{Name: "ps_domain_aliases", Label: "Domain aliases", Hint: "Other SIP domains that mean the same server.", Key: "id"},
	{Name: "musiconhold", Label: "Music on hold", Hint: "Music classes for queues and held calls.", Key: "name", Reload: []string{"res_musiconhold.so"}},
	{Name: "musiconhold_entry", Label: "Music files", Hint: "Files in playlist classes.", Key: "name", Reload: []string{"res_musiconhold.so"}},
	{Name: "ast_queues", Label: "Queues", Hint: "What app_queue reads for each queue. The page Queues of the company changes it.", Key: "name", ReadOnly: true},
	{Name: "ast_queue_members", Label: "Queue agents", Hint: "Who answers which queue. The server tells Asterisk who is free (Stasis:agent-…).", Key: "uniqueid", ReadOnly: true},
	{Name: "ast_queue_rules", Label: "Queue rules", Hint: "From which second the next level may answer.", Key: "rule_name", ReadOnly: true},
	{Name: "queue_log", Label: "Queue log", Hint: "Asterisk's own log of queues: who waited, who was asked, who answered, who gave up.", Key: "id", ReadOnly: true},
	{Name: "cel", Label: "Channel events (CEL)", Hint: "Every channel event that Asterisk logged.", Key: "id", ReadOnly: true},
	{Name: "cdr", Label: "Call records (CDR)", Hint: "Raw call records from Asterisk.", Key: "id", ReadOnly: true},
}

func astTab(r *http.Request) (*astTable, error) {
	for i := range astTables {
		if astTables[i].Name == r.PathValue("table") {
			return &astTables[i], nil
		}
	}
	return nil, notFound()
}

type column struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

func (s *Server) columns(ctx context.Context, t string) ([]column, error) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT column_name,data_type FROM information_schema.columns WHERE table_schema='public' AND table_name=$1 ORDER BY ordinal_position", t)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[column])
}

func (s *Server) astList(r *http.Request, id *Ident) (any, error) {
	out := []M{}
	for _, t := range astTables {
		var n int64
		if err := s.DB.Sys.QueryRow(r.Context(), "SELECT count(*) FROM "+t.Name).Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, M{"name": t.Name, "label": t.Label, "hint": t.Hint, "key": t.Key, "read_only": t.ReadOnly, "managed": t.Managed, "rows": n})
	}
	return out, nil
}

func (s *Server) astRows(r *http.Request, id *Ident) (any, error) {
	t, err := astTab(r)
	if err != nil {
		return nil, err
	}
	cols, err := s.columns(r.Context(), t.Name)
	if err != nil {
		return nil, err
	}
	order := "t." + t.Key
	row := "t.ctid::text"
	if strings.HasPrefix(t.Name, "ast_queue") { // views have no places on disk
		row = "t." + t.Key
	}
	if t.Name == "cel" || t.Name == "cdr" || t.Name == "queue_log" {
		order += " DESC"
	} else if t.Name == "ast_config_static" {
		order = "filename,cat_metric DESC,var_metric"
	}
	rows, err := db.List(r.Context(), s.DB.Sys, "SELECT "+row+" AS _row, t.* FROM "+t.Name+" t WHERE $1='' OR to_jsonb(t)::text ILIKE '%'||$1||'%' ORDER BY "+order+" LIMIT 500", r.URL.Query().Get("q"))
	if err != nil {
		return nil, err
	}
	// Secrets are never shown again, even to the platform admin.
	var list []M
	json.Unmarshal(rows, &list)
	for _, m := range list {
		for _, k := range []string{"password", "md5_cred"} {
			if v, _ := m[k].(string); v != "" {
				m[k] = "••••••"
			}
		}
		if m["filename"] == "ari.conf" && m["var_name"] == "password" {
			m["var_val"] = "••••••"
		}
	}
	return M{"columns": cols, "rows": list, "key": t.Key, "read_only": t.ReadOnly, "managed": t.Managed}, nil
}

func (s *Server) astSave(r *http.Request, id *Ident) (any, error) {
	t, err := astTab(r)
	if err != nil {
		return nil, err
	}
	if t.ReadOnly {
		return nil, bad("Asterisk writes this table. It cannot be changed here.")
	}
	var in struct {
		Row    string
		Values map[string]any
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	cols, err := s.columns(r.Context(), t.Name)
	if err != nil {
		return nil, err
	}
	names, vals, args := []string{}, []string{}, []any{}
	for _, c := range cols {
		v, ok := in.Values[c.Name]
		if !ok || v == "••••••" || t.Key == "id" && c.Name == "id" && t.Name == "ast_config_static" {
			continue
		}
		var a any
		if v != nil && v != "" {
			a = fmt.Sprint(v)
		}
		args = append(args, a)
		names, vals = append(names, `"`+c.Name+`"`), append(vals, fmt.Sprintf("$%d::text::%s", len(args), c.Type))
	}
	if len(names) == 0 {
		return nil, bad("There is nothing to save.")
	}
	if in.Row == "" {
		_, err = s.DB.Sys.Exec(r.Context(), "INSERT INTO "+t.Name+"("+strings.Join(names, ",")+") VALUES("+strings.Join(vals, ",")+")", args...)
	} else {
		set := []string{}
		for i := range names {
			set = append(set, names[i]+"="+vals[i])
		}
		args = append(args, in.Row)
		tag, e := s.DB.Sys.Exec(r.Context(), "UPDATE "+t.Name+" SET "+strings.Join(set, ",")+fmt.Sprintf(" WHERE ctid=$%d::text::tid", len(args)), args...)
		if err = e; err == nil && tag.RowsAffected() == 0 {
			err = conflict("Someone changed this row meanwhile. Reload the table and try again.")
		}
	}
	if err != nil {
		return nil, err
	}
	keys := []string{}
	for k := range in.Values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	s.audit(r, id, "changed", t.Name, in.Values[t.Key], M{"fields": keys})
	return M{"reload": len(t.Reload) > 0}, nil
}

func (s *Server) astDelete(r *http.Request, id *Ident) (any, error) {
	t, err := astTab(r)
	if err != nil {
		return nil, err
	}
	if t.ReadOnly {
		return nil, bad("Asterisk writes this table. It cannot be changed here.")
	}
	tag, err := s.DB.Sys.Exec(r.Context(), "DELETE FROM "+t.Name+" WHERE ctid=$1::text::tid", r.URL.Query().Get("row"))
	if err == nil && tag.RowsAffected() == 0 {
		err = notFound()
	}
	if err == nil {
		s.audit(r, id, "deleted", t.Name, r.URL.Query().Get("row"), nil)
	}
	return nil, err
}

func (s *Server) astReload(r *http.Request, id *Ident) (any, error) {
	t, err := astTab(r)
	if err != nil {
		return nil, err
	}
	if s.PBX == nil {
		return nil, conflict("Asterisk is not connected.")
	}
	for _, m := range t.Reload {
		if err = s.PBX.ReloadModule(r.Context(), m); err != nil {
			return nil, &Err{502, "asterisk", "Asterisk could not reload " + m + ".", ""}
		}
	}
	s.audit(r, id, "reloaded", t.Name, "", nil)
	return nil, nil
}

// CreateSuper adds or resets a platform administrator.
func CreateSuper(ctx context.Context, d *db.DB, name, email, password string) error {
	if p := secure.PasswordProblem(password); p != "" {
		return errors.New(p)
	}
	_, err := d.Sys.Exec(ctx, `INSERT INTO users(name,email,password_hash,is_super) VALUES($1,$2,$3,true) ON CONFLICT (lower(email)) DO UPDATE SET password_hash=excluded.password_hash WHERE users.is_super`, name, email, secure.HashPassword(password))
	return err
}
