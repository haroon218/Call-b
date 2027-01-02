package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/jackc/pgx/v5"
)

// Saved reports, dashboards, and the ready examples.

func (s *Server) reportRoutes() {
	h := s.handle
	h("GET /api/report-data", "reports.view", s.repSets)
	h("GET /api/report-data/{set}", "reports.view", s.repSets)
	h("POST /api/report-run", "reports.build|reports.ask", s.repTry)
	h("GET /api/report-ready", "reports.build", s.repReadyList)
	h("POST /api/report-ready/{key}", "reports.build", s.repReadyUse)
	h("GET /api/own-reports", "reports.view", s.repList)
	h("GET /api/own-reports/{id}", "reports.view", s.repGet)
	h("GET /api/own-reports/{id}/data", "reports.view", s.repData)
	h("POST /api/own-reports/{id}/look", "reports.view", s.repData)
	h("POST /api/own-reports", "reports.build", s.repSave)
	h("PATCH /api/own-reports/{id}", "reports.build", s.repSave)
	h("DELETE /api/own-reports/{id}", "reports.build", s.repDelete)
	h("GET /api/report-roles", "reports.build", func(r *http.Request, id *Ident) (any, error) {
		var rows json.RawMessage
		err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
			rows, err = db.List(r.Context(), tx, "SELECT id,name FROM roles WHERE 'reports.view'=ANY(permissions) ORDER BY name")
			return
		})
		return M{"rows": rows}, err
	})
	h("GET /api/report-people", "reports.mail", func(r *http.Request, id *Ident) (any, error) {
		var rows json.RawMessage
		err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
			rows, err = db.List(r.Context(), tx, "SELECT id,name FROM users WHERE status='active' AND client_id IS NULL ORDER BY name")
			return
		})
		if err != nil {
			return nil, err
		}
		if _, _, err = s.mailFrom(r.Context(), id.Company, false); err != nil && !errors.Is(err, errNoMail) {
			return nil, err
		}
		return M{"rows": rows, "mail": err == nil}, nil
	})
	h("GET /api/report-boards", "reports.view", s.boardList)
	h("GET /api/report-boards/{id}", "reports.view", s.boardGet)
	h("POST /api/report-boards", "reports.build", s.boardSave)
	h("PATCH /api/report-boards/{id}", "reports.build", s.boardSave)
	h("DELETE /api/report-boards/{id}", "reports.build", s.repDelete)
	h("POST /api/report-files", "reports.view", s.repFile)
	h("POST /api/report-mails/{id}/send", "reports.mail", s.repMailNow)
	h("GET /api/report-mails/{id}/look", "reports.mail", s.repMailLook)
	h("GET /api/report-kinds", "reports.view", s.repKindList)

	s.v1("GET /v1/reports", "data", func(r *http.Request, k *apiKey) (any, error) {
		return s.v1List(r, k, "reports", "SELECT id,name,about,def->>'data' AS data,def->>'show' AS show,updated_at FROM own_reports WHERE shared='everyone' ORDER BY id")
	})
	s.v1("GET /v1/reports/{id}", "data", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var raw []byte
		var name string
		if err = s.DB.Tenant(r.Context(), k.Company, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), "SELECT name,def FROM own_reports WHERE id=$1 AND shared='everyone'", n).Scan(&name, &raw)
		}); err != nil {
			return nil, err
		}
		var d repDef
		if err = json.Unmarshal(raw, &d); err != nil {
			return nil, err
		}
		if q := r.URL.Query(); q.Get("period") != "" {
			d.Period, d.From, d.To = q.Get("period"), q.Get("from"), q.Get("to")
		}
		id := k.ident()
		id.Super, id.Modules = true, set(k.modules) // a key that may read all lists may read their sums
		o, err := s.repRun(r.Context(), id, d, nil, 1000)
		if err != nil {
			return nil, err
		}
		return M{"id": n, "name": name, "report": o}, nil
	})
}

// who may see a report or a dashboard: its owner, those it is shared with, and the administrator when the owner has left.
const repMine = "(t.owner_id=$1 OR t.shared='everyone' OR t.shared='roles' AND $2=ANY(t.roles) OR t.owner_id IS NULL AND $3)"

// A report on a dashboard is seen with the dashboard.
const repSeen = "(" + repMine + " OR EXISTS(SELECT 1 FROM report_boards b CROSS JOIN LATERAL jsonb_array_elements(b.items) i WHERE i->>'id'=t.id::text AND (b.owner_id=$1 OR b.shared='everyone' OR b.shared='roles' AND $2=ANY(b.roles))))"

func (id *Ident) repArgs(more ...any) []any {
	return append([]any{id.User, id.Role, id.Can("settings.edit")}, more...)
}

func (s *Server) repList(r *http.Request, id *Ident) (any, error) {
	var rows json.RawMessage
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		rows, err = db.List(r.Context(), tx, "SELECT t.id,t.name,t.about,t.def,t.shared,t.roles,t.updated_at,t.owner_id=$1 AS mine,(SELECT name FROM users u WHERE u.id=t.owner_id) AS owner,(t.owner_id=$1 OR $3) AS edit,(SELECT count(*) FROM report_boards b CROSS JOIN LATERAL jsonb_array_elements(b.items) i WHERE i->>'id'=t.id::text) AS boards,(SELECT count(*) FROM report_mails m WHERE m.report_id=t.id AND m.active) AS mails FROM own_reports t WHERE "+repMine+" ORDER BY lower(t.name),t.id", id.repArgs()...)
		return
	})
	return M{"rows": rows}, err
}

func (s *Server) repGet(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var row json.RawMessage
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		row, err = db.One(r.Context(), tx, "SELECT t.id,t.name,t.about,t.def,t.shared,t.roles,t.owner_id=$1 AS mine,(SELECT name FROM users u WHERE u.id=t.owner_id) AS owner,(t.owner_id=$1 OR $3) AS edit FROM own_reports t WHERE t.id=$4 AND "+repSeen, id.repArgs(n)...)
		return
	})
	return row, err
}

func (s *Server) repDefOf(ctx context.Context, id *Ident, n int64) (name string, d repDef, err error) {
	var raw []byte
	err = s.DB.Tenant(ctx, id.Company, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT t.name,t.def FROM own_reports t WHERE t.id=$4 AND "+repSeen, id.repArgs(n)...).Scan(&name, &raw)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		err = notFound()
	}
	if err == nil {
		err = json.Unmarshal(raw, &d)
	}
	return
}

type repAsk struct {
	Def    *repDef  `json:"def"`
	Look   *repLook `json:"look"`
	Period string   `json:"period"`
	From   string   `json:"from"`
	To     string   `json:"to"`
}

func (a *repAsk) use(d *repDef) {
	if a.Period != "" {
		d.Period, d.From, d.To = a.Period, a.From, a.To
	}
}

func (s *Server) repTry(r *http.Request, id *Ident) (any, error) {
	var in repAsk
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if in.Def == nil {
		return nil, badField("def", "Say what the report shows.")
	}
	in.use(in.Def)
	return s.repRun(r.Context(), id, *in.Def, in.Look, 200)
}

func (s *Server) repData(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	in := repAsk{Period: q.Get("period"), From: q.Get("from"), To: q.Get("to")}
	if r.Method == "POST" {
		if err = body(r, &in); err != nil {
			return nil, err
		}
	}
	_, d, err := s.repDefOf(r.Context(), id, n)
	if err != nil {
		return nil, err
	}
	in.use(&d)
	return s.repRun(r.Context(), id, d, in.Look, 200)
}

type repShare struct {
	Name   *string `json:"name"`
	About  *string `json:"about"`
	Shared *string `json:"shared"`
	Roles  []int64 `json:"roles"`
}

func (x *repShare) check(ctx context.Context, tx pgx.Tx, fresh bool) error {
	if fresh && x.Name == nil {
		x.Name = new(string)
	}
	if x.Name != nil {
		if *x.Name = line(*x.Name); *x.Name == "" || len(*x.Name) > 200 {
			return badField("name", "Give it a name.")
		}
	}
	if x.About != nil {
		*x.About = cutRunes(strings.TrimSpace(strings.ReplaceAll(*x.About, "\x00", "")), 500)
	}
	if x.Shared != nil && !slices.Contains([]string{"me", "everyone", "roles"}, *x.Shared) {
		return badField("shared", "Choose who sees it.")
	}
	if x.Shared != nil && *x.Shared == "roles" {
		var n int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM roles WHERE id=ANY($1)", x.Roles).Scan(&n); err != nil {
			return err
		}
		if len(x.Roles) == 0 || n != len(x.Roles) {
			return badField("roles", "Choose at least one role.")
		}
	} else if x.Shared != nil {
		x.Roles = []int64{}
	}
	return nil
}

func (s *Server) repSave(r *http.Request, id *Ident) (any, error) {
	var in struct {
		repShare
		Def *repDef `json:"def"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	var n int64
	fresh := r.Method == "POST"
	if !fresh {
		var err error
		if n, err = pathID(r, "id"); err != nil {
			return nil, err
		}
	}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		if err := in.check(ctx, tx, fresh); err != nil {
			return err
		}
		var def []byte
		if in.Def != nil {
			q, err := s.repQuery(ctx, tx, id, in.Def)
			if err != nil {
				return err
			}
			if err = in.Def.check(q); err != nil {
				return err
			}
			if _, _, _, _, err = periodOf(in.Def.Period, in.Def.From, in.Def.To, time.Now().In(hours.Zone(q.zone))); err != nil {
				return err
			}
			for _, l := range append([][]cond{in.Def.Conds}, func() (l [][]cond) {
				for _, m := range in.Def.Sums {
					l = append(l, m.Conds)
				}
				return
			}()...) {
				if _, err = q.conds(l); err != nil {
					return err
				}
			}
			def, _ = json.Marshal(in.Def)
		} else if fresh {
			return badField("def", "Say what the report shows.")
		}
		if fresh {
			var many int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM own_reports").Scan(&many); err != nil || many >= 1000 {
				return first2(err, conflict("There are 1000 reports already. Delete those that nobody needs."))
			}
			return tx.QueryRow(ctx, "INSERT INTO own_reports(company_id,name,about,def,owner_id,shared,roles) VALUES($1,$2,coalesce($3,''),$4,nullif($5,0),coalesce($6,'me'),coalesce($7::bigint[],'{}')) RETURNING id", id.Company, in.Name, in.About, def, id.User, in.Shared, in.Roles).Scan(&n)
		}
		t, err := tx.Exec(ctx, "UPDATE own_reports t SET name=coalesce($4,name),about=coalesce($5,about),def=coalesce($6::jsonb,def),shared=coalesce($7,shared),roles=CASE WHEN $7::text IS NULL THEN roles ELSE $8::bigint[] END,updated_at=now() WHERE id=$9 AND (owner_id=$1 OR $3) AND "+repMine, id.repArgs(in.Name, in.About, def, in.Shared, in.Roles, n)...)
		if err == nil && t.RowsAffected() == 0 {
			err = &Err{403, "forbidden", "Only the person who made this report can change it. Make a copy for yourself.", ""}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, map[bool]string{true: "create", false: "update"}[fresh], "own_reports", n, M{"name": wordOf(in.Name)})
	return M{"id": n}, nil
}

func (s *Server) repDelete(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	table := "own_reports"
	if strings.Contains(r.URL.Path, "/report-boards/") {
		table = "report_boards"
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		t, err := tx.Exec(r.Context(), "DELETE FROM "+table+" t WHERE id=$4 AND (owner_id=$1 OR $3) AND "+repMine, id.repArgs(n)...)
		if err == nil && t.RowsAffected() == 0 {
			err = &Err{403, "forbidden", "Only the person who made this can delete it.", ""}
		}
		if err == nil && table == "own_reports" { // it leaves the dashboards too
			_, err = tx.Exec(r.Context(), "UPDATE report_boards SET items=(SELECT coalesce(jsonb_agg(i),'[]') FROM jsonb_array_elements(items) i WHERE i->>'id'<>$1::text) WHERE items @> jsonb_build_array(jsonb_build_object('id',$2::bigint))", itoa(n), n)
		}
		return err
	})
	if err == nil {
		s.audit(r, id, "delete", table, n, nil)
	}
	return nil, err
}

func wordOf(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

// ── dashboards ──

type boardItem struct {
	ID int64 `json:"id"`
	W  int   `json:"w"` // of four columns
}

func (s *Server) boardList(r *http.Request, id *Ident) (any, error) {
	var rows json.RawMessage
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		rows, err = db.List(r.Context(), tx, "SELECT t.id,t.name,t.about,jsonb_array_length(t.items) AS n,t.shared,t.owner_id=$1 AS mine,(SELECT name FROM users u WHERE u.id=t.owner_id) AS owner,t.updated_at FROM report_boards t WHERE "+repMine+" ORDER BY t.owner_id=$1 DESC NULLS LAST,lower(t.name),t.id", id.repArgs()...)
		return
	})
	return M{"rows": rows}, err
}

func (s *Server) boardGet(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var row json.RawMessage
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		row, err = db.One(r.Context(), tx, "SELECT t.id,t.name,t.about,t.items,t.shared,t.roles,t.owner_id=$1 AS mine,(SELECT name FROM users u WHERE u.id=t.owner_id) AS owner,(t.owner_id=$1 OR $3) AS edit,(SELECT coalesce(json_agg(json_build_object('id',o.id,'name',o.name,'about',o.about,'show',o.def->>'show','period',o.def->>'period','edit',(o.owner_id=$1 OR $3))),'[]') FROM own_reports o WHERE EXISTS(SELECT 1 FROM jsonb_array_elements(t.items) i WHERE i->>'id'=o.id::text)) AS reports FROM report_boards t WHERE t.id=$4 AND "+repMine, id.repArgs(n)...)
		return
	})
	return row, err
}

func (s *Server) boardSave(r *http.Request, id *Ident) (any, error) {
	var in struct {
		repShare
		Items *[]boardItem `json:"items"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	var n int64
	fresh := r.Method == "POST"
	if !fresh {
		var err error
		if n, err = pathID(r, "id"); err != nil {
			return nil, err
		}
	}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		if err := in.check(ctx, tx, fresh); err != nil {
			return err
		}
		var items []byte
		if in.Items != nil {
			ids := []int64{}
			for i := range *in.Items {
				x := &(*in.Items)[i]
				x.W = min(4, max(1, x.W))
				if slices.Contains(ids, x.ID) {
					return badField("items", "A report can be on a dashboard only once.")
				}
				ids = append(ids, x.ID)
			}
			if len(ids) > 24 {
				return badField("items", "A dashboard holds at most 24 reports.")
			}
			var ok int // nobody opens a report of somebody else by putting it on a dashboard
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM own_reports t WHERE t.id=ANY($4) AND "+repSeen, id.repArgs(ids)...).Scan(&ok); err != nil {
				return err
			}
			if ok != len(ids) {
				return badField("items", "One of the reports was deleted or is not shared with you.")
			}
			items, _ = json.Marshal(*in.Items)
		}
		if fresh {
			return tx.QueryRow(ctx, "INSERT INTO report_boards(company_id,name,about,items,owner_id,shared,roles) VALUES($1,$2,coalesce($3,''),coalesce($4,'[]'::jsonb),nullif($5,0),coalesce($6,'me'),coalesce($7::bigint[],'{}')) RETURNING id", id.Company, in.Name, in.About, items, id.User, in.Shared, in.Roles).Scan(&n)
		}
		t, err := tx.Exec(ctx, "UPDATE report_boards t SET name=coalesce($4,name),about=coalesce($5,about),items=coalesce($6::jsonb,items),shared=coalesce($7,shared),roles=CASE WHEN $7::text IS NULL THEN roles ELSE $8::bigint[] END,updated_at=now() WHERE id=$9 AND (owner_id=$1 OR $3) AND "+repMine, id.repArgs(in.Name, in.About, items, in.Shared, in.Roles, n)...)
		if err == nil && t.RowsAffected() == 0 {
			err = &Err{403, "forbidden", "Only the person who made this dashboard can change it.", ""}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, map[bool]string{true: "create", false: "update"}[fresh], "report_boards", n, M{"name": wordOf(in.Name)})
	return M{"id": n}, nil
}

// ── ready reports ──

type readyReport struct {
	Key, Name, About string
	Def              string
}

type readyBoard struct {
	Key, Name, About, Module string
	Items                    string // report:width
}

var readyReports = []readyReport{
	{"calls_day", "Calls each day", "Incoming and outgoing calls over time.", `{"data":"calls","show":"columns","sums":[{"op":"count","label":"Calls"}],"by":"started_at","step":"day","then":"direction","conds":[{"f":"direction","o":"in","v":["inbound","outbound"]}],"period":"30d"}`},
	{"answer_rate", "Answer rate", "How many of the incoming calls were answered, compared with the time before.", `{"data":"calls","show":"number","sums":[{"op":"share","label":"Answered","conds":[{"f":"answered","o":"is","v":true}]},{"op":"count","label":"Incoming calls"}],"conds":[{"f":"direction","o":"in","v":["inbound"]}],"period":"7d","before":true,"goal":90}`},
	{"missed_queue", "Missed calls by queue", "Where callers hung up before somebody answered.", `{"data":"calls","show":"bars","sums":[{"op":"count","label":"Missed calls"}],"by":"queue","conds":[{"f":"direction","o":"in","v":["inbound"]},{"f":"answered","o":"is","v":false},{"f":"queue","o":"set"}],"period":"7d"}`},
	{"busy_hours", "When people call", "Incoming calls by weekday and hour.", `{"data":"calls","show":"grid","sums":[{"op":"count","label":"Calls"}],"by":"started_at","step":"clock","then":"started_at","then_step":"weekday","conds":[{"f":"direction","o":"in","v":["inbound"]}],"period":"30d"}`},
	{"agent_calls", "Calls of each person", "Calls, talk time and waiting time of the callers for every agent.", `{"data":"calls","show":"table","sums":[{"op":"count","label":"Calls"},{"op":"sum","f":"talk_seconds","label":"Talk time"},{"op":"avg","f":"talk_seconds","label":"Average talk"},{"op":"avg","f":"wait_seconds","label":"Average wait"}],"by":"agent","conds":[{"f":"answered","o":"is","v":true},{"f":"agent","o":"set"}],"period":"7d","before":true}`},
	{"outcomes", "Outcomes of calls", "What your agents chose at the end of the call.", `{"data":"calls","show":"ring","sums":[{"op":"count","label":"Calls"}],"by":"outcome","conds":[{"f":"outcome","o":"set"}],"period":"30d","top":5}`},
	{"team_time", "How the time was used", "Hours on calls, available, in wrap-up and on breaks.", `{"data":"agent_times","show":"grid","sums":[{"op":"sum","f":"seconds","label":"Time"}],"by":"person","then":"state","period":"7d"}`},
	{"scores", "Scores over time", "The average score of the calls, week by week.", `{"data":"call_scores","show":"line","sums":[{"op":"avg","f":"score","label":"Average score"}],"by":"created_at","step":"week","period":"90d"}`},
	{"topics", "What people talk about", "Topics of the calls that were written down.", `{"data":"call_texts","show":"bars","sums":[{"op":"count","label":"Calls"}],"by":"topic","period":"30d"}`},
	{"campaign_wins", "Results of campaigns", "Calls, reached people and talk time of every campaign.", `{"data":"calls","show":"table","sums":[{"op":"count","label":"Calls"},{"op":"share","label":"Connected","conds":[{"f":"answered","o":"is","v":true}]},{"op":"sum","f":"talk_seconds","label":"Talk time"},{"op":"sum","f":"cost","label":"Price of the calls"}],"by":"campaign","conds":[{"f":"campaign","o":"set"}],"period":"30d"}`},
	{"campaign_days", "Campaign calls each day", "How many calls your campaigns made.", `{"data":"calls","show":"columns","sums":[{"op":"count","label":"Calls"}],"by":"started_at","step":"day","then":"campaign","conds":[{"f":"campaign","o":"set"}],"period":"30d"}`},
	{"won_month", "Won each month", "The value of the deals that you won.", `{"data":"deals","show":"columns","sums":[{"op":"sum","f":"amount","label":"Won"}],"by":"closed_at","step":"month","at":"closed_at","conds":[{"f":"result","o":"in","v":["won"]}],"period":"365d"}`},
	{"open_deals", "Open deals by stage", "What is still in the pipeline.", `{"data":"deals","show":"bars","sums":[{"op":"sum","f":"amount","label":"Value"}],"by":"stage","conds":[{"f":"result","o":"in","v":["open"]}],"period":"all"}`},
	{"win_rate", "Won or lost by person", "How many deals each person closes, and how much they bring.", `{"data":"deals","show":"table","sums":[{"op":"count","label":"Closed deals"},{"op":"share","label":"Won","conds":[{"f":"result","o":"in","v":["won"]}]},{"op":"sum","f":"amount","label":"Value won","conds":[{"f":"result","o":"in","v":["won"]}]},{"op":"avg","f":"open_seconds","label":"Time to close"}],"by":"owner","at":"closed_at","conds":[{"f":"result","o":"in","v":["won","lost"]}],"period":"90d"}`},
	{"won_total", "Won this month", "Compared with the same days of the month before.", `{"data":"deals","show":"number","sums":[{"op":"sum","f":"amount","label":"Won"},{"op":"count","label":"Deals"}],"at":"closed_at","conds":[{"f":"result","o":"in","v":["won"]}],"period":"month","before":true}`},
	{"new_contacts", "New contacts by source", "Where new people come from.", `{"data":"contacts","show":"columns","sums":[{"op":"count","label":"New contacts"}],"by":"created_at","step":"week","then":"source","period":"90d"}`},
	{"late_tasks", "Tasks of each person", "Done, and done too late.", `{"data":"tasks","show":"table","sums":[{"op":"count","label":"Tasks"},{"op":"share","label":"Done","conds":[{"f":"done","o":"is","v":true}]},{"op":"share","label":"Late","conds":[{"f":"late","o":"is","v":true}]}],"by":"person","period":"30d"}`},
	{"tickets_week", "New tickets", "How many tickets come in, by where they come from.", `{"data":"tickets","show":"columns","sums":[{"op":"count","label":"Tickets"}],"by":"created_at","step":"day","then":"source","period":"30d"}`},
	{"ticket_people", "Tickets of each person", "Tickets, time to the first answer and to the solution, and ratings.", `{"data":"tickets","show":"table","sums":[{"op":"count","label":"Tickets"},{"op":"median","f":"first_answer_seconds","label":"First answer"},{"op":"median","f":"solve_seconds","label":"Solved after"},{"op":"share","label":"In time","conds":[{"f":"in_time","o":"is","v":true}]},{"op":"avg","f":"rating","label":"Rating"}],"by":"person","period":"30d"}`},
	{"ticket_kinds", "What customers ask for", "Tickets by category.", `{"data":"tickets","show":"ring","sums":[{"op":"count","label":"Tickets"}],"by":"category","period":"90d"}`},
	{"in_time", "Answered in time", "The share of tickets for which every target was kept.", `{"data":"tickets","show":"number","sums":[{"op":"share","label":"In time","conds":[{"f":"in_time","o":"is","v":true}]},{"op":"count","label":"Tickets"}],"period":"30d","before":true,"goal":95}`},
	{"order_state", "Orders by decision", "Confirmed, cancelled and not answered, day by day.", `{"data":"orders","show":"columns","sums":[{"op":"count","label":"Orders"}],"by":"created_at","step":"day","then":"status","conds":[{"f":"kind","o":"in","v":["order"]}],"period":"30d"}`},
	{"order_shops", "Shops compared", "Orders, confirmed orders, value and returns of each shop.", `{"data":"orders","show":"table","sums":[{"op":"count","label":"Orders"},{"op":"share","label":"Confirmed","conds":[{"f":"status","o":"in","v":["confirmed"]}]},{"op":"sum","f":"amount","label":"Value"},{"op":"share","label":"Came back","conds":[{"f":"delivery","o":"in","v":["returned"]}]}],"by":"shop","conds":[{"f":"kind","o":"in","v":["order"]}],"period":"30d"}`},
	{"returns_city", "Returns by city", "Parcels that came back, by city.", `{"data":"orders","show":"bars","sums":[{"op":"count","label":"Came back"}],"by":"city","at":"created_at","conds":[{"f":"delivery","o":"in","v":["returned"]}],"period":"90d"}`},
	{"confirmed_value", "Confirmed value", "What the confirmed orders are worth.", `{"data":"orders","show":"number","sums":[{"op":"sum","f":"amount","label":"Confirmed","conds":[{"f":"status","o":"in","v":["confirmed"]}]},{"op":"count","label":"Orders"}],"conds":[{"f":"kind","o":"in","v":["order"]}],"period":"7d","before":true}`},
	{"messages_day", "Messages each day", "Messages in and out.", `{"data":"messages","show":"line","sums":[{"op":"count","label":"Messages"}],"by":"created_at","step":"day","then":"direction","period":"30d"}`},
	{"chats_agent", "Conversations of each person", "Conversations and ratings.", `{"data":"conversations","show":"table","sums":[{"op":"count","label":"Conversations"},{"op":"avg","f":"messages_out","label":"Answers for each"},{"op":"avg","f":"rating","label":"Rating"}],"by":"assignee","period":"30d"}`},
	{"written_by", "Who answers", "Messages written by people, by the AI and automatically.", `{"data":"messages","show":"ring","sums":[{"op":"count","label":"Messages"}],"by":"written_by","conds":[{"f":"direction","o":"in","v":["out"]}],"period":"30d"}`},
	{"chat_sales", "Orders from chats", "The value of what customers order in chats.", `{"data":"chat_orders","show":"columns","sums":[{"op":"sum","f":"amount","label":"Value"}],"by":"created_at","step":"week","conds":[{"f":"kind","o":"in","v":["order"]}],"period":"90d"}`},
	{"ad_costs", "What a lead costs", "Money spent, leads, and the price of one lead for each campaign.", `{"data":"ads","show":"table","sums":[{"op":"sum","f":"spend","label":"Spent"},{"op":"sum","f":"leads","label":"Leads"},{"op":"per","f":"spend","g":"leads","label":"One lead costs"},{"op":"sum","f":"clicks","label":"Clicks"}],"by":"campaign","period":"30d"}`},
	{"ad_days", "Money spent on ads", "Day by day.", `{"data":"ads","show":"line","sums":[{"op":"sum","f":"spend","label":"Spent"}],"by":"day","step":"day","period":"30d","before":true}`},
	{"payments_state", "Payments", "What was asked for, paid and still open.", `{"data":"payments","show":"table","sums":[{"op":"count","label":"Payments"},{"op":"sum","f":"amount","label":"Amount"},{"op":"median","f":"pay_seconds","label":"Paid after"}],"by":"status","period":"30d"}`},
	{"courier_days", "Couriers compared", "Parcels, delivered parcels and time on the way.", `{"data":"parcels","show":"table","sums":[{"op":"count","label":"Parcels"},{"op":"share","label":"Delivered","conds":[{"f":"state","o":"in","v":["delivered"]}]},{"op":"avg","f":"on_the_way_seconds","label":"On the way"}],"by":"courier","period":"90d"}`},
	{"ai_ends", "How AI calls ended", "Finished by the AI, or passed to a person.", `{"data":"ai_calls","show":"ring","sums":[{"op":"count","label":"Calls"}],"by":"outcome","period":"30d"}`},
	{"ai_topics", "Why people call the AI", "Topics of the calls.", `{"data":"ai_calls","show":"bars","sums":[{"op":"count","label":"Calls"}],"by":"topic","period":"30d"}`},
}

var readyBoards = []readyBoard{
	{"calls", "Call centre", "Calls, answer rate, queues and people at a glance.", "calls", "answer_rate:2,outcomes:2,calls_day:4,missed_queue:2,topics:2,agent_calls:4,busy_hours:4"},
	{"dialer", "Campaigns", "What your campaigns bring.", "dialer", "campaign_days:4,campaign_wins:4"},
	{"sales", "Sales", "Money won, the pipeline and new contacts.", "crm", "won_total:2,open_deals:2,won_month:4,win_rate:4,new_contacts:4"},
	{"support", "Support", "New tickets, speed and ratings.", "crm", "in_time:2,ticket_kinds:2,tickets_week:4,ticket_people:4"},
	{"orders", "Order confirmation", "Decisions, shops and returns.", "robocall", "confirmed_value:2,returns_city:2,order_state:4,order_shops:4"},
	{"messages", "Messages", "Volume, who answers, and what is sold in chats.", chatMod, "written_by:2,chat_sales:2,messages_day:4,chats_agent:4"},
	{"ads", "Ads", "What the ads cost and bring.", "meta", "ad_days:4,ad_costs:4"},
}

func readyOf(key string) *readyReport {
	for i := range readyReports {
		if readyReports[i].Key == key {
			return &readyReports[i]
		}
	}
	return nil
}

func (x *readyReport) def() (d repDef) {
	json.Unmarshal([]byte(x.Def), &d)
	return
}

func (s *Server) repReadyList(_ *http.Request, id *Ident) (any, error) {
	l, b := []M{}, []M{}
	for i := range readyReports {
		x := &readyReports[i]
		if d := x.def(); id.moduleOn(dataSetOf(d.Data).Module) {
			l = append(l, M{"key": x.Key, "name": x.Name, "about": x.About, "show": d.Show, "group": repGroup[d.Data]})
		}
	}
	for _, x := range readyBoards {
		if !id.moduleOn(x.Module) {
			continue
		}
		names := []string{}
		for _, it := range strings.Split(x.Items, ",") {
			k, _, _ := strings.Cut(it, ":")
			if y := readyOf(k); id.moduleOn(dataSetOf(y.def().Data).Module) {
				names = append(names, y.Name)
			}
		}
		b = append(b, M{"key": x.Key, "name": x.Name, "about": x.About, "reports": names})
	}
	return M{"reports": l, "boards": b}, nil
}

func (s *Server) repReadyUse(r *http.Request, id *Ident) (any, error) {
	key, board := r.PathValue("key"), r.URL.Query().Get("as") == "board"
	out := M{}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		n, err := readyMake(r.Context(), tx, id, key, board, "me")
		out["id"] = n
		return err
	})
	if err == nil {
		s.audit(r, id, "create", map[bool]string{true: "report_boards", false: "own_reports"}[board], out["id"], M{"from": key})
	}
	return out, err
}

func readyMake(ctx context.Context, tx pgx.Tx, id *Ident, key string, board bool, shared string) (n int64, err error) {
	one := func(x *readyReport) (n int64, err error) {
		if x == nil || !id.moduleOn(dataSetOf(x.def().Data).Module) {
			return 0, notFound()
		}
		def, _ := json.Marshal(x.def())
		// The same report is not made twice for one dashboard after the other.
		err = tx.QueryRow(ctx, "SELECT id FROM own_reports WHERE owner_id=$1 AND name=$2 AND def=$3::jsonb", id.User, x.Name, def).Scan(&n)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, "INSERT INTO own_reports(company_id,name,about,def,owner_id,shared) VALUES($1,$2,$3,$4,nullif($5,0),$6) RETURNING id", id.Company, x.Name, x.About, def, id.User, shared).Scan(&n)
		}
		return
	}
	if !board {
		return one(readyOf(key))
	}
	i := slices.IndexFunc(readyBoards, func(b readyBoard) bool { return b.Key == key })
	if i < 0 || !id.moduleOn(readyBoards[i].Module) {
		return 0, notFound()
	}
	b, items := readyBoards[i], []boardItem{}
	for _, it := range strings.Split(b.Items, ",") {
		k, w, _ := strings.Cut(it, ":")
		if x := readyOf(k); id.moduleOn(dataSetOf(x.def().Data).Module) {
			n, err := one(x)
			if err != nil {
				return 0, err
			}
			items = append(items, boardItem{n, int(atoi(w))})
		}
	}
	j, _ := json.Marshal(items)
	err = tx.QueryRow(ctx, "INSERT INTO report_boards(company_id,name,about,items,owner_id,shared) VALUES($1,$2,$3,$4,nullif($5,0),$6) RETURNING id", id.Company, b.Name, b.About, j, id.User, shared).Scan(&n)
	return
}
