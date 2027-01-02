package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/jackc/pgx/v5"
)

// What the pages of automations need: checks before saving, a test that changes nothing, buttons on records, web addresses and the log.

var stepTypes = append(slices.Clone(automationActions), "if", "wait", "wait_for", "set_field", "create_record", "assign", "note", "web_request", "ask_ai", "start_automation", "stop")

var hourForm = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

func automationResource() {
	r := resources["automations"]
	r.Extra = `t.runs,t.last_run_at,t.last_error,t.next_at,t.hook,t.version,(SELECT count(*) FROM automation_runs r WHERE r.automation_id=t.id AND r.status='waiting') AS waiting,(SELECT count(*) FROM automation_runs r WHERE r.automation_id=t.id AND r.status='failed' AND r.started_at>now()-interval '7 days') AS failed`
	r.Search = []string{"name", "about"}
	ev := r.field("event")
	for _, e := range autoEvents {
		if !slices.Contains(ev.Enum, e) {
			ev.Enum = append(ev.Enum, e)
		}
	}
	r.Fields = append(r.Fields, f("entity", "Kind of record", "text").L(), f("trigger", "When exactly", "json").D(map[string]any{}), f("match", "Conditions", "enum").E("all", "any").D("all"), f("once", "Only once for each record", "bool").D(false), f("about", "What it is for", "text"), f("graph", "Canvas", "json"), f("position", "Order", "int").D(0).B(0, 1000))
	r.Before = func(h *hook) error {
		if !h.New {
			var was map[string]any
			if h.Tx.QueryRow(h.R.Context(), "SELECT jsonb_build_object('event',event,'entity',entity,'trigger',trigger::text,'conditions',conditions::text,'actions',actions::text,'graph',graph::text,'enabled',enabled::text) FROM automations WHERE id=$1", h.Row).Scan(&was) != nil {
				return notFound()
			}
			if _, sent := h.Vals["enabled"]; !sent { // only for the check
				defer delete(h.Vals, "enabled")
			}
			for k, v := range was {
				if _, ok := h.Vals[k]; !ok {
					h.Vals[k] = v
				}
			}
		}
		return h.S.checkAuto(h)
	}
	r.After = func(h *hook) error {
		a := automation{Event: h.str("event")}
		json.Unmarshal([]byte(h.str("trigger")), &a.Trigger)
		_, err := h.Tx.Exec(h.R.Context(), "UPDATE automations SET updated_at=now(),last_error='',next_at=$2 WHERE id=$1", h.Row, a.nextTime(time.Now(), h.S.loc(h.R.Context(), h.ID.Company)))
		if err != nil {
			return err
		}
		return keepVersion(h)
	}
}

// keepVersion puts a canvas that was changed into the history.
func keepVersion(h *hook) error {
	ctx := h.R.Context()
	t, err := h.Tx.Exec(ctx, `INSERT INTO automation_versions(company_id,automation_id,version,graph,start,user_id) SELECT a.company_id,a.id,a.version+1,a.graph,jsonb_build_object('event',a.event,'entity',a.entity,'trigger',a.trigger,'match',a.match,'conditions',a.conditions,'once',a.once),$2
		FROM automations a WHERE a.id=$1 AND a.graph IS NOT NULL AND a.graph IS DISTINCT FROM (SELECT v.graph FROM automation_versions v WHERE v.automation_id=a.id ORDER BY v.version DESC LIMIT 1)`, h.Row, null(h.ID.User))
	if err != nil || t.RowsAffected() == 0 {
		return err
	}
	if _, err = h.Tx.Exec(ctx, "UPDATE automations SET version=version+1 WHERE id=$1", h.Row); err == nil {
		_, err = h.Tx.Exec(ctx, "DELETE FROM automation_versions v WHERE automation_id=$1 AND version<=(SELECT version FROM automations WHERE id=$1)-100 AND NOT EXISTS (SELECT 1 FROM automation_runs r WHERE r.automation_id=$1 AND r.version=v.version)", h.Row)
	}
	return err
}

func (s *Server) checkAuto(h *hook) error {
	ctx := h.R.Context()
	event, entity := h.str("event"), h.str("entity")
	var t autoTrigger
	if json.Unmarshal([]byte(first(h.str("trigger"), "{}")), &t) != nil {
		return badField("trigger", "The start is not in the right format.")
	}
	id := s.engine(ctx, h.ID.Company, "", 0)
	needs := strings.HasPrefix(event, "record.") || event == "date" || event == "button" || event == "schedule" && t.Each
	if e, _ := eventRow(event); e != "" {
		entity = e
	} else if !needs {
		entity = ""
	}
	h.Vals["entity"] = entity
	var res *Resource
	if needs {
		if res = s.autoRes(ctx, id, entity); res == nil {
			return badField("entity", "Choose which kind of record it is about.")
		}
	} else if x, ok := eventInfo[event]; ok && !allows(id.mods(), x.module) {
		return badField("event", "This needs a module that your company does not have.")
	}
	own, err := s.customFields(ctx, h.Tx, h.ID.Company)
	if err != nil {
		return err
	}
	switch {
	case event == "date":
		if _, kind := res.column(t.Field, own); kind != "date" && kind != "ts" {
			return badField("trigger", "Choose the date it looks at.")
		}
		if t.Days < 0 || t.Days > 3650 {
			return badField("trigger", "Use between 0 and 3650 days.")
		}
	case event == "record.changed" && t.Field != "":
		if c, _ := res.column(t.Field, own); c == "" && res.field(t.Field) == nil {
			return badField("trigger", "Choose the field that changes.")
		}
	case event == "schedule" && !slices.Contains([]string{"hour", "day", "week", "month"}, t.Every):
		return badField("trigger", "Choose how often it runs.")
	case event == "chat":
		if !allows(id.mods(), chatMod) {
			return badField("event", "This needs a module that your company does not have.")
		}
		if err := t.checkChat(); err != nil {
			return err
		}
		var gone int
		if h.Tx.QueryRow(ctx, "SELECT (SELECT count(*) FROM unnest($1::bigint[]) x WHERE NOT EXISTS (SELECT 1 FROM meta_accounts a WHERE a.id=x AND a.company_id=$3))+(CASE WHEN $2::bigint=0 OR EXISTS (SELECT 1 FROM schedules WHERE id=$2 AND company_id=$3) THEN 0 ELSE 1 END)", t.Accounts, t.Schedule, h.ID.Company).Scan(&gone) != nil || gone > 0 {
			return badField("trigger", "A chosen account or the opening hours do not exist any more.")
		}
	case event == "button" && (strings.TrimSpace(t.Label) == "" || len([]rune(t.Label)) > 40):
		return badField("trigger", "Say what is written on the button, with at most 40 characters.")
	}
	if t.At != "" && !hourForm.MatchString(t.At) {
		return badField("trigger", "The time is not right.")
	}
	var conds []autoCond
	if json.Unmarshal([]byte(first(h.str("conditions"), "[]")), &conds) != nil {
		return badField("conditions", "The conditions are not in the right format.")
	}
	if err := s.checkConds(ctx, h, id, conds, entity, own); err != nil {
		return badField("conditions", err.Error())
	}
	if g := h.str("graph"); g != "" && g != "null" {
		var x autoGraph
		if json.Unmarshal([]byte(g), &x) != nil {
			return badField("graph", "The workflow is not in the right format.")
		}
		l, err := s.checkGraph(h, id, &x, entity, own)
		if err != nil {
			return err
		}
		if h.str("enabled") != "false" && len(l) > 0 { // what is off may be unfinished
			name := "Start"
			for _, n := range x.Nodes {
				if n.ID == l[0].Node && n.Type != "start" {
					name = first(n.Name, upper(strings.ReplaceAll(n.Type, "_", " ")))
				}
			}
			return badField("graph", "“"+name+"”: "+l[0].Message)
		}
		b, _ := json.Marshal(x.steps())
		h.Vals["actions"] = string(b)
		return nil
	}
	var steps []step
	if json.Unmarshal([]byte(first(h.str("actions"), "[]")), &steps) != nil {
		return badField("actions", "The steps are not in the right format.")
	}
	if n, deep := countSteps(steps, 1); n == 0 || n > maxSteps || deep > 8 {
		return badField("actions", "Add between 1 and "+strconv.Itoa(maxSteps)+" steps, with at most 8 branches inside each other.")
	}
	return s.checkSteps(h, id, steps, "", entity, own)
}

type wrong string

func (w wrong) Error() string { return string(w) }

func (s *Server) checkConds(ctx context.Context, h *hook, id *Ident, l []autoCond, entity string, own []customField) error {
	if len(l) > 30 {
		return wrong("At most 30 conditions.")
	}
	for _, c := range l {
		if c.F == "" {
			if c.Field == "" {
				return wrong("A condition has no field.")
			}
			if !slices.Contains([]string{"", "eq", "ne", "gt", "lt", "contains", "starts", "empty", "set"}, c.Op) {
				return wrong("A condition compares in a way that does not exist.")
			}
			continue
		}
		kind, name, _ := strings.Cut(c.F, ":")
		e := entity
		switch kind {
		case "var":
			if name == "" {
				return wrong("A condition has no field.")
			}
			if !slices.Contains([]string{"is", "in", "not", "has", "hasnt", "eq", "ne", "gt", "lt", "contains", "starts", "empty", "set"}, c.O) {
				return wrong("A condition compares in a way that does not exist.")
			}
			continue
		case "contact":
			e = "contacts"
		case "record":
		default:
			return wrong("A condition is not in the right format.")
		}
		res := s.autoRes(ctx, id, e)
		if res == nil {
			return wrong("A condition looks at a record that is not there with this start.")
		}
		if v, ok := c.V.(string); ok && strings.Contains(v, "{{") {
			c.V = nil
		}
		if _, err := res.filter([]cond{{name, c.O, c.V}}, own, 0, "UTC", func(any) string { return "$1" }); err != nil {
			return wrong("A condition uses a field that does not exist, or a value that does not fit it.")
		}
	}
	return nil
}

func (s *Server) checkSteps(h *hook, id *Ident, l []step, path, entity string, own []customField) error {
	for i := range l {
		at := path + strconv.Itoa(i+1)
		if err := s.checkStep(h, id, &l[i], entity, own, false); err != nil {
			return badField("actions", "Step "+strings.NewReplacer(".a", " yes ", ".b", " no ").Replace(at)+": "+err.Error())
		}
		if t := l[i].Type; t == "if" || t == "wait_for" {
			if err := s.checkSteps(h, id, l[i].Then, at+".a", entity, own); err != nil {
				return err
			}
			if err := s.checkSteps(h, id, l[i].Else, at+".b", entity, own); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkStep says what is missing in one step.
func (s *Server) checkStep(h *hook, id *Ident, x *step, entity string, own []customField, canvas bool) error {
	ctx := h.R.Context()
	there := func(table string, n int64) bool {
		var ok bool
		h.Tx.QueryRow(ctx, "SELECT true FROM "+table+" WHERE id=$1", n).Scan(&ok)
		return ok
	}
	if canvas && slices.Contains(canvasSteps, x.Type) {
		return s.checkCanvasStep(h, id, x, entity, own, there)
	}
	if !slices.Contains(stepTypes, x.Type) {
		return wrong("this step does not exist.")
	}
	if err := x.mailProblem(); err != nil {
		return wrong(err.Error() + ".")
	}
	aim := entity
	switch x.Target {
	case "contact":
		aim = "contacts"
	case "made":
		aim = "" // known when it runs
	}
	switch x.Type {
	case "if", "wait_for":
		if x.Type == "if" && len(x.Conds) == 0 {
			return wrong("add a condition.")
		}
		if err := s.checkConds(ctx, h, id, x.Conds, entity, own); err != nil {
			return wrong(err.Error())
		}
		if x.Type == "wait_for" {
			if _, ok := eventInfo[x.Event]; !ok && x.Event != "record.changed" || slices.Contains(loud, x.Event) {
				return wrong("choose what it waits for.")
			}
			if x.Event == "record.changed" && (entity == "" || len(x.Conds) == 0) {
				return wrong("say what the record must be like.")
			}
			if d := x.length(); d < time.Minute || d > 400*24*time.Hour {
				return wrong("say how long it waits, up to 400 days.")
			}
		}
	case "wait":
		if d := x.length(); x.Until == "" && d < time.Minute && x.At == "" || d > 400*24*time.Hour {
			return wrong("say how long it waits, up to 400 days.")
		}
		if x.At != "" && !hourForm.MatchString(x.At) {
			return wrong("the time is not right.")
		}
	case "set_field":
		if aim != "" {
			res := s.autoRes(ctx, id, aim)
			if res == nil {
				return wrong("there is no such record with this start.")
			}
			if label, _ := res.kindOf(x.Field, own); label == "" {
				return wrong("choose the field.")
			}
		} else if x.Target != "made" || x.Field == "" {
			return wrong("choose the record and the field.")
		}
	case "create_record":
		res := s.autoRes(ctx, id, x.Entity)
		if res == nil || !isOwnType(x.Entity) && !autoEntities[x.Entity].make {
			return wrong("choose what is made.")
		}
		for k := range x.Values {
			if label, _ := res.kindOf(k, own); label == "" {
				return wrong("the field “" + cutRunes(k, 40) + "” does not exist.")
			}
		}
	case "assign":
		if aim == "" && x.Target != "made" {
			return wrong("there is no record with this start.")
		}
		if len(x.Users) == 0 || len(x.Users) > 200 {
			return wrong("choose who can get it.")
		}
	case "note", "notify", "add_tag", "create_task", "create_ticket":
		if strings.TrimSpace(x.Text) == "" {
			return wrong("write the text.")
		}
	case "ask_ai":
		if !id.moduleOn("ai") {
			return wrong("this needs the AI module.")
		}
		if strings.TrimSpace(x.Text) == "" || len(x.Text) > 8000 {
			return wrong("write what the AI does.")
		}
		if !sharedName.MatchString(first(x.As, "answer")) {
			return wrong("the name of the answer has letters, digits and _ only.")
		}
	case "web_request":
		if !strings.HasPrefix(x.URL, "{{") {
			if err := httpURL("url", flow.Fill(x.URL, map[string]string{})); err != nil {
				return wrong("enter a web address that begins with https://.")
			}
		}
		if !slices.Contains([]string{"", "GET", "POST", "PUT", "PATCH", "DELETE"}, x.Method) || len(x.Headers) > 20 || len(x.Send) > 60 || len(x.Save) > 30 || len(x.Body) > 100000 {
			return wrong("the request is not right.")
		}
		for _, p := range x.Save {
			if p.Name != "" && !sharedName.MatchString(p.Name) {
				return wrong("the names of saved values have letters, digits and _ only.")
			}
		}
	case "start_automation":
		if !there("automations", x.Auto) {
			return wrong("choose an automation.")
		}
	case "team_chat":
		if x.Room == 0 || strings.TrimSpace(x.Text) == "" {
			return wrong("choose a room and write the message.")
		}
	case "add_to_campaign":
		if !there("campaigns", x.Campaign) {
			return wrong("choose a campaign.")
		}
	case "start_sequence":
		if !there("sequences", x.Sequence) {
			return wrong("choose a series.")
		}
	case "send_template":
		if !there("wa_templates", x.Template) {
			return wrong("choose a template.")
		}
	case "send_document":
		var ok bool
		if x.Paper == 0 || h.Tx.QueryRow(ctx, "SELECT true FROM papers WHERE id=$1 AND template", x.Paper).Scan(&ok) != nil {
			return wrong("choose a document template.")
		}
		if !slices.Contains([]string{"", "email", "sms", "chat"}, x.Way) {
			return wrong("choose how the document goes out.")
		}
	}
	return nil
}

// ── routes ──

func (s *Server) autoRoutes() {
	h := s.handle
	h("GET /api/automations/kit", "api.edit", s.autoKit)
	h("POST /api/automations/try", "api.edit", s.autoTry)
	h("POST /api/automations/talk", "api.edit", s.autoTalking)
	h("POST /api/automations/count", "api.edit", s.autoCount)
	h("GET /api/automation-buttons/{res}", "", s.autoButtons)
	h("POST /api/automations/{id}/press", "", s.autoPress)
	h("GET /api/automations/{id}/web", "api.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var hook string
		var last json.RawMessage
		if s.DB.Sys.QueryRow(r.Context(), "SELECT hook,last_data FROM automations WHERE id=$1 AND company_id=$2", n, id.Company).Scan(&hook, &last) != nil {
			return nil, notFound()
		}
		return M{"url": strings.TrimRight(s.Cfg.PublicURL, "/") + "/hooks/auto/" + hook, "last": last}, nil
	})
	h("GET /api/automation-runs", "api.edit", s.autoRuns)
	h("GET /api/automation-runs/{id}", "api.edit", func(r *http.Request, id *Ident) (out any, err error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
			out, err = db.One(r.Context(), tx, "SELECT r.id,r.automation_id,a.name,r.status,r.event,r.entity,r.row_id,r.contact_id,(SELECT k.name FROM contacts k WHERE k.id=r.contact_id) AS contact,r.title,r.vars,r.log,r.error,r.wake_at,r.wait_event,r.started_at,r.ended_at,r.version,r.parent_id,r.root_id,CASE WHEN r.status='failed' THEN r.steps->r.pc->>'p' ELSE '' END AS failed_at,(SELECT v.graph FROM automation_versions v WHERE v.automation_id=r.automation_id AND v.version=r.version) AS graph,coalesce((SELECT json_agg(json_build_object('id',x.id,'status',x.status,'log',x.log) ORDER BY x.id) FROM automation_runs x WHERE x.root_id=r.id AND x.id<>r.id),'[]') AS others,(SELECT u.name FROM users u WHERE u.id=r.user_id) AS user FROM automation_runs r JOIN automations a ON a.id=r.automation_id WHERE r.id=$1", n)
			return
		})
		return
	})
	h("POST /api/automation-runs/{id}/{do}", "api.edit", s.autoRunDo)
	h("POST /api/automation-runs/{id}/from", "api.edit", s.autoFrom)
	h("POST /api/automations/check", "api.edit", s.autoCheck)
	h("GET /api/automations/{id}/traffic", "api.edit", s.autoTraffic)
	h("GET /api/automations/{id}/versions", "api.edit", func(r *http.Request, id *Ident) (out any, err error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
			out, err = db.List(r.Context(), tx, "SELECT v.version,v.at,(SELECT name FROM users u WHERE u.id=v.user_id) AS by,jsonb_array_length(v.graph->'nodes')-1 AS boxes,(SELECT count(*) FROM automation_runs r WHERE r.automation_id=v.automation_id AND r.version=v.version) AS runs FROM automation_versions v WHERE v.automation_id=$1 ORDER BY v.version DESC", n)
			return
		})
		return
	})
	h("GET /api/automations/{id}/versions/{version}", "api.edit", func(r *http.Request, id *Ident) (out any, err error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
			out, err = db.One(r.Context(), tx, "SELECT version,at,graph,start FROM automation_versions WHERE automation_id=$1 AND version=$2", n, atoi(r.PathValue("version")))
			return
		})
		return
	})
	h("GET /api/workflows", "", s.workflows)
	h("POST /api/automations/{id}/stop-all", "api.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var count int64
		var stopped []int64
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			rows, err := tx.Query(r.Context(), "UPDATE automation_runs SET status='stopped',ended_at=now(),wait_event='',wait_ref='',wake_at=NULL WHERE automation_id=$1 AND status IN ('waiting','ready') RETURNING id", n)
			if err == nil {
				stopped, err = pgx.CollectRows(rows, pgx.RowTo[int64])
			}
			count = int64(len(stopped))
			return err
		})
		for _, x := range stopped {
			s.autoOver(r.Context(), x)
		}
		s.audit(r, id, "stopped runs of", "automations", n, M{"runs": count})
		return M{"stopped": count}, err
	})
	s.public("POST /hooks/auto/{token}", s.autoHook)
	s.public("GET /hooks/auto/{token}", s.autoHook)
}

// autoKit lists what an automation can start with, and the values that each start brings.
func (s *Server) autoKit(r *http.Request, id *Ident) (any, error) {
	events := []M{}
	for _, e := range WebhookEvents {
		x := eventInfo[e]
		if slices.Contains(loud, e) || strings.HasPrefix(e, "record.") || !allows(id.mods(), x.module) {
			continue
		}
		keys := []string{}
		for k, v := range x.Sample {
			switch v.(type) {
			case []M, M, []any:
			default:
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		entity, _ := eventRow(e)
		if entity != "" && s.autoRes(r.Context(), s.engine(r.Context(), id.Company, "", 0), entity) == nil {
			entity = ""
		}
		events = append(events, M{"name": e, "about": x.About, "values": keys, "entity": entity})
	}
	kinds := []M{}
	eng := s.engine(r.Context(), id.Company, "", 0)
	names := []string{"contacts", "organizations", "deals", "tickets", "tasks", "meetings", "orders"}
	types, err := s.recordTypes(r.Context(), id.Company)
	if err != nil {
		return nil, err
	}
	for _, t := range types {
		names = append(names, t.Key)
	}
	own, err := s.customFields(r.Context(), s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	for _, n := range names {
		res := s.autoRes(r.Context(), eng, n)
		if res == nil {
			continue
		}
		l := []customField{}
		for _, c := range own {
			if c.Entity == n {
				l = append(l, c)
			}
		}
		kinds = append(kinds, M{"key": n, "def": res, "own": l, "make": isOwnType(n) || autoEntities[n].make, "owner": isOwnType(n) && res.field("owner_id") != nil || autoEntities[n].owner != ""})
	}
	return M{"events": events, "kinds": kinds, "steps": stepTypes, "canvas": canvasSteps, "ai": id.moduleOn("ai"), "phrases": chatPhrases}, nil
}

type autoDraft struct {
	ID      int64       `json:"id"`
	Name    string      `json:"name"`
	Event   string      `json:"event"`
	Entity  string      `json:"entity"`
	Trigger autoTrigger `json:"trigger"`
	Match   string      `json:"match"`
	Conds   []autoCond  `json:"conditions"`
	Steps   []step      `json:"actions"`
	Once    bool        `json:"once"`
	Row     int64       `json:"row_id"`
	Contact int64       `json:"contact_id"`
	Values  M           `json:"values"`
	Late    bool        `json:"late"`
	Graph   *autoGraph  `json:"graph"`
}

func (d *autoDraft) rule(company int64) *automation {
	a := &automation{ID: d.ID, Company: company, Name: first(d.Name, "Test"), Event: d.Event, Entity: d.Entity, Trigger: d.Trigger, Match: d.Match, Conds: d.Conds, Steps: d.Steps, Once: d.Once, Graph: d.Graph}
	if e, _ := eventRow(d.Event); e != "" {
		a.Entity = e
	}
	return a
}

// autoTry goes through an automation with a real record and says what each step would do. Nothing is changed or sent.
func (s *Server) autoTry(r *http.Request, id *Ident) (any, error) {
	var in autoDraft
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if n, _ := countSteps(in.Steps, 1); n > maxSteps {
		return nil, bad("Too many steps.")
	}
	ctx, a := r.Context(), in.rule(id.Company)
	b, _ := json.Marshal(in.Values)
	vars, contact := s.eventVars(ctx, id.Company, b)
	if x, ok := eventInfo[in.Event]; ok && len(in.Values) == 0 { // example values, but never an example person
		for k, v := range x.Sample {
			if t := plain(v); vars[k] == "" && k != "id" && !strings.HasSuffix(k, "_id") {
				vars[k] = t
			}
		}
	}
	if in.Contact != 0 {
		contact = in.Contact
	}
	run := &autoRun{Company: id.Company, Auto: in.ID, Name: a.Name, Event: a.Event, Entity: a.Entity, Row: in.Row, Contact: contact, Vars: vars, Prog: a.program(), dry: true, late: in.Late}
	eng := s.engine(ctx, id.Company, "Automation: "+a.Name, 1)
	full := cloneMap(vars)
	if in.Row != 0 {
		n, ok := s.loadRow(ctx, eng, a.Entity, in.Row, "record.", full)
		if !ok {
			return nil, notFound()
		}
		if run.Contact == 0 {
			run.Contact = n
		}
	}
	s.contactVars(ctx, eng, run.Contact, full)
	ok, notes, err := s.holds(ctx, eng, a.Conds, a.Match, a.Entity, in.Row, run.Contact, full)
	if err != nil {
		return nil, bad(inWords(err) + ".")
	}
	out := M{"starts": ok, "conditions": notes}
	s.dryRun(ctx, eng, run)
	if run.Log == nil {
		run.Log = []M{}
	}
	out["log"] = run.Log
	return out, nil
}

// dryRun goes through the steps without doing anything.
func (s *Server) dryRun(ctx context.Context, eng *Ident, run *autoRun) {
	for n := 0; n < 500; n++ {
		if run.PC >= len(run.Prog) { // in a test the ways of a fork go one after the other
			if len(run.later) == 0 {
				break
			}
			run.PC, run.later = run.later[0], run.later[1:]
			delete(run.Vars, "_loops")
		}
		o := run.Prog[run.PC]
		if o.Step.Type == "join" && len(run.later) > 0 {
			run.note(o, "Waits for the other ways.", nil)
			run.PC = len(run.Prog)
			continue
		}
		before, notes := cloneMap(run.Vars), len(run.Log)
		port, _, err := s.autoStep(ctx, eng, run, o)
		if err != nil {
			if run.note(o, "", err); !o.Step.GoOn && o.Step.OnError == "" {
				break
			}
			if port = "ok"; o.Step.OnError == "way" {
				port = "failed"
			} else if l := o.Step.ports(); o.G && len(l) > 0 {
				port = l[0]
			}
		}
		if len(run.Log) > notes {
			fresh := map[string]string{}
			for k, v := range run.Vars {
				if was, ok := before[k]; !ok || was != v {
					fresh[k] = v
				}
			}
			run.mark(port, fresh)
		}
		if run.PC = run.way(o, port); run.PC < 0 {
			run.PC = len(run.Prog)
		}
	}
}

// autoCount says how many records a date or a schedule is about, before it is turned on.
func (s *Server) autoCount(r *http.Request, id *Ident) (any, error) {
	var in autoDraft
	if err := body(r, &in); err != nil {
		return nil, err
	}
	a := in.rule(id.Company)
	loc := s.loc(r.Context(), id.Company)
	next := a.nextTime(time.Now(), loc)
	if next == nil {
		return M{}, nil
	}
	out := M{"next_at": next}
	if a.Event == "date" || a.Trigger.Each {
		ids, err := s.clockRows(r.Context(), a, next.In(loc), 5000)
		if err != nil {
			return nil, bad(inWords(err) + ".")
		}
		out["records"] = len(ids)
	}
	return out, nil
}

// ── buttons ──

func (t *autoTrigger) open(id *Ident) bool {
	return len(t.Roles) == 0 || slices.Contains(t.Roles, id.Role) || id.Can("settings.edit")
}

func (s *Server) autoButtons(r *http.Request, id *Ident) (any, error) {
	res := s.resOf(r.Context(), id, r.PathValue("res"))
	out := []M{}
	if res == nil || !id.hasRes(res) || !id.Can(res.Edit) {
		return out, nil
	}
	l, err := s.autoList(r.Context(), "a.company_id=$1 AND a.event='button' AND a.entity=$2 AND a.enabled ORDER BY a.name,a.id", id.Company, res.Name)
	for _, a := range l {
		if a.Trigger.open(id) {
			out = append(out, M{"id": a.ID, "label": a.Trigger.Label, "ask": a.Trigger.Ask, "name": a.Name})
		}
	}
	return out, err
}

func (s *Server) autoPress(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	in := struct {
		IDs    []int64 `json:"ids"`
		Answer string  `json:"answer"`
	}{}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	l, err := s.autoList(r.Context(), "a.id=$1 AND a.company_id=$2 AND a.event='button' AND a.enabled", n, id.Company)
	if err != nil || len(l) == 0 {
		return nil, notFound()
	}
	a := &l[0]
	res := s.resOf(r.Context(), id, a.Entity)
	if res == nil || !id.hasRes(res) || !id.Can(res.Edit) || !a.Trigger.open(id) {
		return nil, forbidden()
	}
	if len(in.IDs) == 0 || len(in.IDs) > 500 {
		return nil, bad("Choose between 1 and 500 records.")
	}
	var ids []int64 // only what this person can see
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), "SELECT t.id FROM "+res.Table+" t WHERE t.id=ANY($1) AND "+first(res.Where, "true"), in.IDs)
		if err == nil {
			ids, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		}
		return err
	}); err != nil {
		return nil, err
	}
	vars := map[string]string{"answer": cutRunes(strings.TrimSpace(in.Answer), 4000), "pressed_by": id.Name}
	started, why := 0, ""
	for _, row := range ids {
		run, err := s.autoStart(r.Context(), a, a.Entity, row, 0, vars, 0, id.User)
		if run != 0 {
			started++
		} else if err != nil {
			why = inWords(err) + "."
		} else if why == "" {
			why = "Its conditions are not met, or it ran for this record before."
		}
	}
	s.audit(r, id, "pressed", "automations", n, M{"records": len(ids)})
	return M{"started": started, "of": len(in.IDs), "why": why}, nil
}

// ── web address ──

func (s *Server) autoHook(w http.ResponseWriter, r *http.Request) error {
	tok := r.PathValue("token")
	if !s.limits.ok("auto:"+tok, 300, time.Minute) {
		return &Err{429, "slow_down", "Too many requests. At most 300 a minute.", ""}
	}
	l, err := s.autoList(r.Context(), "a.hook=$1 AND a.event='web'", tok)
	if err != nil || len(l) == 0 {
		return notFound()
	}
	raw, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 512<<10))
	if err != nil {
		return &Err{413, "too_large", "The request is too large.", ""}
	}
	var doc any
	switch {
	case strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded"):
		q, _ := url.ParseQuery(string(raw))
		m := M{}
		for k, v := range q {
			m[k] = strings.Join(v, ", ")
		}
		doc = map[string]any(m)
	case len(raw) > 0:
		if json.Unmarshal(raw, &doc) != nil {
			return bad("The request is not valid JSON.")
		}
	}
	m, _ := doc.(map[string]any)
	if m == nil {
		if m = map[string]any{}; doc != nil {
			m["items"] = doc
		}
	}
	for k, v := range r.URL.Query() {
		if _, ok := m[k]; !ok {
			m[k] = strings.Join(v, ", ")
		}
	}
	b, _ := json.Marshal(m)
	s.DB.Sys.Exec(r.Context(), "UPDATE automations SET last_data=$2 WHERE id=$1", l[0].ID, b)
	var on bool
	s.DB.Sys.QueryRow(r.Context(), "SELECT enabled FROM automations WHERE id=$1", l[0].ID).Scan(&on)
	if !on {
		writeJSON(w, 202, M{"ok": true, "started": false, "why": "The automation is off."})
		return nil
	}
	vars, contact := s.eventVars(r.Context(), l[0].Company, b)
	run, err := s.autoStart(r.Context(), &l[0], "", 0, contact, vars, 0, 0)
	if err != nil {
		return err
	}
	if run != 0 && l[0].Graph != nil && slices.ContainsFunc(l[0].Graph.Nodes, func(n autoNode) bool { return n.Type == "answer_web" }) {
		if code, b, done := s.autoReplied(r.Context(), run, 25*time.Second); done && b != "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			io.WriteString(w, b)
			return nil
		}
	}
	writeJSON(w, 202, M{"ok": true, "started": run != 0})
	return nil
}

// autoReplied waits for the answer that a run gives with the step “Answer the request”. done is also true when it ended without one.
func (s *Server) autoReplied(ctx context.Context, run int64, wait time.Duration) (code int, body string, done bool) {
	ctx, stop := context.WithTimeout(ctx, wait)
	defer stop()
	for pause := 30 * time.Millisecond; ; pause = min(pause*3/2, 500*time.Millisecond) {
		var reply *struct {
			Code int
			Body string
		}
		var over bool
		if s.DB.Sys.QueryRow(ctx, "SELECT reply,status IN ('done','failed','stopped') AND NOT EXISTS (SELECT 1 FROM automation_runs x WHERE x.root_id=r.id AND x.status IN ('ready','running','waiting')) FROM automation_runs r WHERE id=$1", run).Scan(&reply, &over) != nil {
			return 0, "", false
		}
		if reply != nil {
			return reply.Code, reply.Body, true
		}
		if over {
			return 200, "", true
		}
		select {
		case <-ctx.Done():
			return 0, "", false
		case <-time.After(pause):
		}
	}
}

// ── log ──

func (s *Server) autoRuns(r *http.Request, id *Ident) (any, error) {
	q := r.URL.Query()
	args := []any{}
	arg := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(len(args)) }
	where := []string{"true"}
	if v := q.Get("automation"); v != "" {
		where = append(where, "r.automation_id="+arg(atoi(v)))
	}
	if v := q.Get("status"); v == "going" {
		where = append(where, "r.status IN ('ready','running','waiting')")
	} else if v != "" {
		where = append(where, "r.status="+arg(v))
	}
	if v := q.Get("entity"); v != "" {
		where = append(where, "r.entity="+arg(v), "r.row_id="+arg(atoi(q.Get("row"))))
	}
	if v := strings.TrimSpace(q.Get("q")); v != "" {
		p := arg("%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(v) + "%")
		where = append(where, "(r.title ILIKE "+p+" OR EXISTS (SELECT 1 FROM contacts k WHERE k.id=r.contact_id AND k.name ILIKE "+p+"))")
	}
	page := min(max(atoi(q.Get("page")), 1), 100000)
	w := strings.Join(where, " AND ")
	out := M{}
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		var total int64
		if err = tx.QueryRow(r.Context(), "SELECT count(*) FROM automation_runs r WHERE "+w, args...).Scan(&total); err != nil {
			return
		}
		out["total"] = total
		out["rows"], err = db.List(r.Context(), tx, "SELECT r.id,r.automation_id,a.name,a.enabled,r.status,r.event,r.entity,r.row_id,r.contact_id,(SELECT k.name FROM contacts k WHERE k.id=r.contact_id) AS contact,r.title,r.error,r.wake_at,r.wait_event,r.started_at,r.ended_at,jsonb_array_length(r.log) AS steps FROM automation_runs r JOIN automations a ON a.id=r.automation_id WHERE "+w+" ORDER BY r.id DESC LIMIT 50 OFFSET "+strconv.FormatInt((page-1)*50, 10), args...)
		return
	})
	return out, err
}

func (s *Server) autoRunDo(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	q, what := "", r.PathValue("do")
	switch what {
	case "stop":
		q = "UPDATE automation_runs SET status='stopped',ended_at=now(),wait_event='',wait_ref='',wake_at=NULL WHERE id=$1 AND status IN ('waiting','ready','running')"
	case "now": // do not wait any longer; with an event, as if it did not come
		q = "UPDATE automation_runs SET wake_at=now() WHERE id=$1 AND status IN ('waiting','ready')"
	case "again": // from the step that failed
		q = "UPDATE automation_runs SET status='ready',error='',ended_at=NULL,wait='{}',wake_at=NULL WHERE id=$1 AND status='failed'"
	default:
		return nil, notFound()
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		t, err := tx.Exec(r.Context(), q, n)
		if err == nil && t.RowsAffected() == 0 {
			return conflict("This run is over, or it goes on already.")
		}
		return err
	})
	if err == nil {
		s.audit(r, id, what+" run", "automation_runs", n, nil)
		if what == "stop" {
			s.autoOver(r.Context(), n)
		}
		select {
		case s.autoWake <- struct{}{}:
		default:
		}
	}
	return nil, err
}
