package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// Record types that a company makes by itself: vehicles, policies, repairs, whatever it works with. A type becomes a Resource
// when it is asked for, so lists, forms, filters, views, bulk changes and the API treat its records like contacts or deals.

type recordStep struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Color string `json:"color"`
	Done  bool   `json:"done"` // the end of the way
}

type recordType struct {
	ID       int64        `json:"id"`
	Key      string       `json:"key"`
	Name     string       `json:"name"`
	One      string       `json:"one"`
	Icon     string       `json:"icon"`
	Title    string       `json:"title_label"`
	About    string       `json:"about"`
	Place    string       `json:"place"`
	Prefix   string       `json:"prefix"`
	Steps    []recordStep `json:"steps"`
	Contact  bool         `json:"with_contact"`
	Org      bool         `json:"with_org"`
	Owner    bool         `json:"with_owner"`
	See      []int64      `json:"see_roles"`
	Edit     []int64      `json:"edit_roles"`
	OnlyOwn  bool         `json:"only_own"`
	Position int          `json:"position"`
}

const typeCols = "id,key,name,one,icon,title_label,about,place,prefix,steps,with_contact,with_org,with_owner,see_roles,edit_roles,only_own,position"

func isOwnType(name string) bool { return strings.HasPrefix(name, "x_") }

func (s *Server) recordTypes(ctx context.Context, company int64) ([]recordType, error) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT "+typeCols+" FROM record_types WHERE company_id=$1 ORDER BY position,name,id", company)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[recordType])
}

func (s *Server) recordType(ctx context.Context, company int64, key string) *recordType {
	rows, err := s.DB.Sys.Query(ctx, "SELECT "+typeCols+" FROM record_types WHERE company_id=$1 AND key=$2", company, key)
	if err != nil {
		return nil
	}
	t, err := pgx.CollectOneRow(rows, pgx.RowToStructByPos[recordType])
	if err != nil {
		return nil
	}
	return &t
}

// may says what a person can do with the records of a type. Who changes the settings of the company can do everything.
func (t *recordType) may(id *Ident) (see, edit bool) {
	if id.system || id.Can("settings.edit") {
		return true, true
	}
	if id.User == 0 || id.Client != 0 {
		return false, false
	}
	edit = slices.Contains(t.Edit, id.Role)
	see = edit || len(t.See) == 0 || slices.Contains(t.See, id.Role)
	return see, edit || len(t.Edit) == 0 && see
}

func (t *recordType) resource(id *Ident) *Resource {
	see, edit := t.may(id)
	right := map[bool]string{true: "", false: "nobody"}
	res := &Resource{Name: t.Key, Label: t.Name, One: t.One, Table: "records", View: right[see], Edit: right[edit], Search: []string{"title"}, Find: []string{"t.custom::text", "(SELECT k.name FROM contacts k WHERE k.id=t.contact_id)"}, Order: "t.id DESC",
		Empty: first(t.About, "Add the first one, or import a list."), Where: "t.type_id=" + itoa(t.ID), Put: map[string]any{"type_id": t.ID},
		Extra: "t.step_since,(SELECT k.phone FROM contacts k WHERE k.id=t.contact_id) AS contact_phone"}
	mine := t.OnlyOwn && t.Owner && !id.system && !id.Can("settings.edit")
	if mine {
		res.Where += " AND t.owner_id=" + itoa(id.User)
	}
	res.Fields = []Field{f("title", t.Title, "text").R().L()}
	if t.Prefix != "" {
		x := f("ref", "Number", "text").X(sqlText(t.Prefix) + "||t.number").RO().L()
		res.Fields, res.Find = append(res.Fields, x), append(res.Find, x.sql())
	}
	if len(t.Steps) > 0 {
		x := f("step", "Step", "enum").D(t.Steps[0].Key).R().L()
		x.Names, x.Colors = map[string]string{}, map[string]string{}
		for _, y := range t.Steps {
			x.Enum = append(x.Enum, y.Key)
			x.Names[y.Key], x.Colors[y.Key] = y.Name, y.Color
		}
		res.Fields = append(res.Fields, x)
	}
	if t.Contact && id.moduleOn("crm|outreach") {
		res.Fields = append(res.Fields, f("contact_id", "Contact", "ref").To("contacts").L())
	}
	if t.Org && id.moduleOn("crm") {
		res.Fields = append(res.Fields, f("org_id", "Company", "ref").To("organizations").L())
	}
	if t.Owner {
		res.Fields = append(res.Fields, f("owner_id", "Owner", "ref").To("users").L())
	}
	res.Fields = append(res.Fields, f("custom", "Fields", "json").D(map[string]any{}), f("created_at", "Created", "ts").RO(), f("updated_at", "Last change", "ts").RO())
	res.Before = func(h *hook) error {
		if h.New && t.Owner && h.Vals["owner_id"] == nil && h.ID.User != 0 && (mine || h.ID.Role != 0) {
			h.Vals["owner_id"] = itoa(h.ID.User)
		}
		return nil
	}
	return res
}

// dataSet is what reports can count of a type: nothing for a person who may not see it.
func (t *recordType) dataSet(id *Ident, own []customField) *dataSet {
	see, _ := t.may(id)
	if !see {
		return nil
	}
	named := func(c dataCol, label string) dataCol { c.label = label; return c }
	d := &dataSet{Key: t.Key, Label: t.Name, About: first(t.About, "Records that your company made by itself."), Module: Core, from: "records t JOIN record_types y ON y.id=t.type_id AND y.id=" + itoa(t.ID), id: "t.id", at: "t.created_at",
		Cols: []dataCol{col("id", "t.id"), named(pers("title", "t.title"), t.Title)}}
	if t.Prefix != "" {
		d.Cols = append(d.Cols, col("number", sqlText(t.Prefix)+"||t.number").as("id"))
	}
	if len(t.Steps) > 0 {
		name, done := "CASE t.step", "t.step IN (''"
		for _, x := range t.Steps {
			name += " WHEN " + sqlText(x.Key) + " THEN " + sqlText(x.Name)
			if x.Done {
				done += "," + sqlText(x.Key)
			}
		}
		d.Cols = append(d.Cols, col("step", name+" END"), named(col("done", done+")").as("bool"), "Finished"), named(col("step_seconds", "extract(epoch FROM now()-t.step_since)::bigint").as("secs"), "Time in this step"))
	}
	if t.Contact && id.moduleOn("crm|outreach") {
		d.Cols = append(d.Cols, col("contact_id", "t.contact_id"), named(pers("contact", "(SELECT k.name FROM contacts k WHERE k.id=t.contact_id)"), "Name of the contact"))
	}
	if t.Org && id.moduleOn("crm") {
		d.Cols = append(d.Cols, named(col("organization", "(SELECT o.name FROM organizations o WHERE o.id=t.org_id)"), "Company"))
	}
	if t.Owner {
		d.Cols = append(d.Cols, col("owner", "(SELECT u.name FROM users u WHERE u.id=t.owner_id)"))
		if t.OnlyOwn && !id.system && !id.Can("settings.edit") {
			d.from += " AND t.owner_id=" + itoa(id.User)
		}
	}
	res := t.resource(id)
	for i := range own {
		c := &own[i]
		if c.Entity != t.Key {
			continue
		}
		switch c.Kind {
		case "sum":
			if x, err := res.formula(c.Formula, own); err == nil {
				d.Cols = append(d.Cols, named(col("own_"+c.Key, x).as("num"), c.Name))
			}
		case "person", "record":
			d.Cols = append(d.Cols, named(col("own_"+c.Key, c.labelSQL()), c.Name))
		}
	}
	d.Cols = append(d.Cols, col("own_fields", "t.custom"), stamp("created_at", "t.created_at"), stamp("updated_at", "t.updated_at"), named(stamp("step_since", "t.step_since"), "In this step since"))
	return d
}

func sqlText(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, "\x00", ""), "'", "''") + "'"
}

// resOf finds a resource by its name, also one that the company made.
func (s *Server) resOf(ctx context.Context, id *Ident, name string) *Resource {
	if isOwnType(name) {
		if id.Company == 0 {
			return nil
		}
		if t := s.recordType(ctx, id.Company, name); t != nil {
			return t.resource(id)
		}
		return nil
	}
	res := resources[name]
	if name == "custom_fields" && id.Company != 0 {
		res = s.withTypes(id, res, must(s.recordTypes(ctx, id.Company)))
	}
	return id.fields(res)
}

// ownOf reads the own fields of a company, for a list that has some.
func (s *Server) ownOf(ctx context.Context, id *Ident, res *Resource) []customField {
	if id.Company == 0 || res.Platform || res.field("custom") == nil {
		return nil
	}
	return must(s.customFields(ctx, s.DB.Sys, id.Company))
}

// withTypes lets own fields belong to own record types too, and lead to them. A company without contacts has only its own types.
func (s *Server) withTypes(id *Ident, res *Resource, types []recordType) *Resource {
	c := *res
	c.Fields, c.Module = slices.Clone(res.Fields), ""
	base := []string{}
	if id.moduleOn("crm|outreach") {
		base = append(base, customEntities...)
	} else {
		c.View = "settings.edit"
	}
	for _, name := range []string{"entity", "target"} {
		x := c.field(name)
		x.Enum, x.Names = slices.Clone(base), map[string]string{"organizations": "Companies"}
		for _, t := range types {
			x.Enum, x.Names[t.Key] = append(x.Enum, t.Key), t.Name
		}
	}
	return &c
}

// checkField looks at an own field before it is saved: where it leads, and if its formula can be worked out.
func (s *Server) checkField(h *hook) error {
	entity := h.str("entity")
	if p, sent := h.Vals["position"]; h.New && (!sent || p == nil || fmt.Sprint(p) == "0") { // new ones come last
		var n int64
		h.Tx.QueryRow(h.R.Context(), "SELECT coalesce(max(position),-1)+1 FROM custom_fields WHERE entity=$1", entity).Scan(&n)
		h.Vals["position"] = itoa(n)
	}
	switch h.str("kind") {
	case "record":
		if h.str("target") == "" {
			return badField("target", "Choose where the link leads.")
		}
	case "sum":
		res := s.resOf(h.R.Context(), h.ID, entity)
		if res == nil {
			return badField("entity", "Choose what it belongs to.")
		}
		own, err := s.customFields(h.R.Context(), h.Tx, h.ID.Company)
		if err != nil {
			return err
		}
		if strings.TrimSpace(h.str("formula")) == "" {
			return badField("formula", "Say how it is worked out.")
		}
		if _, err = res.formula(h.str("formula"), own); err != nil {
			return badField("formula", "This cannot be worked out: "+err.Error()+".")
		}
	}
	return nil
}

// ownMenu adds the pages of the record types to the sidebar.
func (s *Server) ownMenu(ctx context.Context, id *Ident) []MenuItem {
	l := id.menuFor()
	types, _ := s.recordTypes(ctx, id.Company)
	groups := map[string]bool{}
	for _, m := range l {
		groups[m.Group] = true
	}
	for _, t := range types {
		see, _ := t.may(id)
		if !see {
			continue
		}
		m := MenuItem{Key: t.Key, Label: t.Name, Icon: t.Icon, Path: "/records/" + t.Key, Group: t.Place, Part: "", Module: Core}
		if !groups[m.Group] {
			m.Group = "Records"
		}
		at := -1
		for i, x := range l { // after the first part of the group, before its setup and reports
			if x.Group == m.Group && (at < 0 || x.Part == l[at].Part) {
				at = i
			}
		}
		if at < 0 { // a group of its own, before the team and the settings
			if at = slices.IndexFunc(l, func(x MenuItem) bool { return x.Group == "Team" || x.Group == "Reports" || x.Group == "Settings" }); at < 0 {
				at = len(l)
			}
			at--
		} else {
			m.Part = l[at].Part
		}
		l = slices.Insert(l, at+1, m)
	}
	return l
}

// ── own fields: links, people and sums ──

var linkTargets = map[string]string{"contacts": "name", "organizations": "name", "deals": "title", "tickets": "subject"}

func ownNumber(key string) string {
	return "(CASE WHEN jsonb_typeof(t.custom->'" + key + "')='number' THEN (t.custom->>'" + key + "')::numeric END)"
}

// linkTable is where the name of a linked record is.
func linkTable(ref string) (table, column string) {
	if isOwnType(ref) {
		return "records", "title"
	}
	if ref == "users" {
		return ref, "name"
	}
	return ref, linkTargets[ref]
}

func (c *customField) labelSQL() string {
	tbl, col := "users", "name"
	if c.Kind == "record" {
		tbl, col = linkTable(c.Target)
	}
	if col == "" {
		return "NULL"
	}
	return "(SELECT r." + col + " FROM " + tbl + " r WHERE r.id=" + ownNumber(c.Key) + ")"
}

// selectWith is the list with what own fields add: the names behind links, and values that are worked out.
func (res *Resource) selectWith(own []customField) string {
	sums, names := []string{}, []string{}
	for i := range own {
		c := &own[i]
		if c.Entity != res.Name {
			continue
		}
		switch c.Kind {
		case "sum":
			if x, err := res.formula(c.Formula, own); err == nil {
				sums = append(sums, "jsonb_strip_nulls(jsonb_build_object('"+c.Key+"',"+x+"))")
			}
		case "person", "record":
			names = append(names, "jsonb_strip_nulls(jsonb_build_object('"+c.Key+"',"+c.labelSQL()+"))")
		}
	}
	sel := res.selectSQL()
	if len(sums) > 0 {
		sel = strings.Replace(sel, "t.custom AS custom", "(t.custom||"+strings.Join(sums, "||")+") AS custom", 1)
	}
	if len(names) > 0 {
		sel = strings.Replace(sel, " FROM "+res.Table+" t", ","+strings.Join(names, "||")+" AS custom_labels FROM "+res.Table+" t", 1)
	}
	return sel
}

var formulaPart = regexp.MustCompile(`\s*(?:(\d+(?:\.\d+)?)|\{([a-z0-9_]{1,60})\}|(today)|([-+*/()]))`)

// formula turns "{price} * {months}" or "{ends} - today" into SQL. Dates count in days. Only names of fields and numbers pass.
func (res *Resource) formula(text string, own []customField) (string, error) {
	type tok struct{ kind, v string }
	l, at := []tok{}, 0
	text = strings.TrimSpace(text)
	for at < len(text) {
		m := formulaPart.FindStringSubmatchIndex(text[at:])
		if m == nil || m[0] != 0 {
			return "", errors.New("“" + cutRunes(text[at:], 20) + "” is not understood. Use fields, numbers and + - * / ( ).")
		}
		for g := 1; g <= 4; g++ {
			if m[2*g] >= 0 {
				l = append(l, tok{[]string{"", "num", "field", "today", "op"}[g], text[at+m[2*g] : at+m[2*g+1]]})
			}
		}
		if at += m[1]; len(l) > 60 {
			return "", errors.New("this is too long")
		}
	}
	i := 0
	var sum func(int) (string, error)
	atom := func(deep int) (string, error) {
		if i >= len(l) {
			return "", errors.New("something is missing at the end")
		}
		t := l[i]
		i++
		switch t.kind {
		case "num":
			return t.v + "::numeric", nil
		case "today":
			return "(CURRENT_DATE-DATE '2000-01-01')::numeric", nil
		case "field":
			name := "custom." + t.v
			if f := res.field(t.v); f != nil {
				name = t.v
			}
			for _, c := range own {
				if c.Entity == res.Name && c.Key == t.v && c.Kind == "sum" {
					return "", errors.New("“" + c.Name + "” is worked out itself and cannot be used here")
				}
			}
			switch x, kind := res.column(name, own); kind {
			case "num", "int":
				return x, nil
			case "date":
				return "(" + x + "-DATE '2000-01-01')::numeric", nil
			case "ts":
				return "((" + x + ")::date-DATE '2000-01-01')::numeric", nil
			}
			return "", errors.New("“" + t.v + "” is not a number or a date")
		}
		if t.v == "(" && deep < 10 {
			x, err := sum(deep + 1)
			if err != nil {
				return "", err
			}
			if i >= len(l) || l[i].v != ")" {
				return "", errors.New("a bracket is not closed")
			}
			i++
			return "(" + x + ")", nil
		}
		return "", errors.New("“" + t.v + "” is in the wrong place")
	}
	product := func(deep int) (string, error) {
		x, err := atom(deep)
		for err == nil && i < len(l) && (l[i].v == "*" || l[i].v == "/") {
			op := l[i].v
			i++
			var y string
			if y, err = atom(deep); op == "/" {
				y = "nullif(" + y + ",0)"
			}
			x += op + y
		}
		return x, err
	}
	sum = func(deep int) (string, error) {
		x, err := product(deep)
		for err == nil && i < len(l) && (l[i].v == "+" || l[i].v == "-") {
			op := l[i].v
			i++
			var y string
			y, err = product(deep)
			x += op + y
		}
		return x, err
	}
	x, err := sum(0)
	if err == nil && i < len(l) {
		err = errors.New("“" + l[i].v + "” is in the wrong place")
	}
	return "trim_scale(round((" + x + "),4))", err
}

// checkLinks makes sure that people and records behind links belong to this company.
func (c *customField) checkLink(ctx context.Context, tx pgx.Tx, company int64, v any) error {
	n, _ := v.(int64)
	q, args := "SELECT exists(SELECT 1 FROM users WHERE id=$1)", []any{n}
	if c.Kind == "record" {
		if q = "SELECT exists(SELECT 1 FROM " + c.Target + " WHERE id=$1)"; isOwnType(c.Target) {
			q, args = "SELECT exists(SELECT 1 FROM records r JOIN record_types y ON y.id=r.type_id WHERE r.id=$1 AND y.key=$2 AND y.company_id=$3)", append(args, c.Target, company)
		} else if linkTargets[c.Target] == "" {
			return badField("custom."+c.Key, c.Name+": this kind of record does not exist any more.")
		}
	}
	var ok bool
	if err := tx.QueryRow(ctx, q, args...).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return badField("custom."+c.Key, c.Name+": that item does not exist.")
	}
	return nil
}

// ── types: made and changed in the settings ──

var typePlaces = []string{"Records", "Work", "Sales", "Support", "Call centre", "Orders", "Messages", "Marketing"}
var typeKey = regexp.MustCompile(`[^a-z0-9]+`)
var typeColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
var typeIcon = regexp.MustCompile(`^[a-z]{2,20}$`)

const maxTypes = 60

func slug(s string, most int) string {
	k := strings.Trim(typeKey.ReplaceAllString(strings.ToLower(s), "_"), "_")
	if len(k) > most {
		k = strings.Trim(k[:most], "_")
	}
	return k
}

func (t *recordType) check() error {
	t.Name, t.One, t.Title, t.About, t.Prefix = strings.TrimSpace(t.Name), strings.TrimSpace(t.One), strings.TrimSpace(t.Title), strings.TrimSpace(t.About), strings.TrimSpace(t.Prefix)
	switch {
	case t.Name == "" || len([]rune(t.Name)) > 40:
		return badField("name", "Give it a name of at most 40 characters.")
	case t.One == "" || len([]rune(t.One)) > 40:
		return badField("one", "Say what one of them is called.")
	case len([]rune(t.About)) > 200:
		return badField("about", "Use at most 200 characters.")
	case len([]rune(t.Prefix)) > 10:
		return badField("prefix", "Use at most 10 characters.")
	case len(t.Steps) > 20:
		return badField("steps", "At most 20 steps.")
	}
	if t.Title = first(cutRunes(t.Title, 40), "Name"); !typeIcon.MatchString(t.Icon) {
		t.Icon = "box"
	}
	if !slices.Contains(typePlaces, t.Place) {
		t.Place = typePlaces[0]
	}
	keys := map[string]bool{}
	for i := range t.Steps {
		x := &t.Steps[i]
		if x.Name = cutRunes(strings.TrimSpace(x.Name), 40); x.Name == "" {
			return badField("steps", "Every step needs a name.")
		}
		if !customKey.MatchString(x.Key) {
			x.Key = first(slug(x.Name, 40), "step")
		}
		for k, n := x.Key, 2; keys[x.Key]; n++ {
			x.Key = k + "_" + strconv.Itoa(n)
		}
		if keys[x.Key] = true; !typeColor.MatchString(x.Color) {
			x.Color = "#64748b"
		}
	}
	if t.Steps == nil {
		t.Steps = []recordStep{}
	}
	if t.See == nil {
		t.See = []int64{}
	}
	if t.Edit == nil {
		t.Edit = []int64{}
	}
	return nil
}

func (s *Server) recordRoutes() {
	h := s.handle
	h("GET /api/record-types", "settings.edit", func(r *http.Request, id *Ident) (any, error) {
		return db.List(r.Context(), s.DB.Sys, "SELECT "+typeCols+",(SELECT count(*) FROM records r WHERE r.type_id=t.id) AS records,(SELECT count(*) FROM custom_fields c WHERE c.company_id=t.company_id AND c.entity=t.key) AS fields,(SELECT count(*) FROM automations a WHERE a.company_id=t.company_id AND a.entity=t.key AND a.enabled) AS automations FROM record_types t WHERE company_id=$1 ORDER BY position,name,id", id.Company)
	})
	h("GET /api/record-types/{id}", "settings.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return db.One(r.Context(), s.DB.Sys, "SELECT "+typeCols+",(SELECT count(*) FROM records r WHERE r.type_id=t.id) AS records FROM record_types t WHERE company_id=$1 AND id=$2", id.Company, n)
	})
	h("POST /api/record-types", "settings.edit", s.typeSave)
	h("PATCH /api/record-types/{id}", "settings.edit", s.typeSave)
	h("DELETE /api/record-types/{id}", "settings.edit", s.typeDelete)
	h("GET /api/records/{res}/{id}/view", "", s.recordView)
	h("POST /api/records/{res}/{id}/notes", "", s.recordNote)
	h("DELETE /api/records/{res}/{id}/notes/{note}", "", s.recordNoteDrop)
	h("GET /api/records/{res}/export", "", s.recordExport)
	h("POST /api/records/{res}/import", "", s.recordImport)
	h("GET /api/related/{res}/{id}", "", s.related)
	s.recordAPI()

}

func (s *Server) typeSave(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	t := recordType{Contact: true, Owner: true, Icon: "box"}
	var n int64
	if r.Method == http.MethodPatch {
		var err error
		if n, err = pathID(r, "id"); err != nil {
			return nil, err
		}
		rows, err := s.DB.Sys.Query(ctx, "SELECT "+typeCols+" FROM record_types WHERE company_id=$1 AND id=$2", id.Company, n)
		if err != nil {
			return nil, err
		}
		if t, err = pgx.CollectOneRow(rows, pgx.RowToStructByPos[recordType]); err != nil {
			return nil, notFound()
		}
	}
	old := t
	in := struct {
		recordType
		Fields []struct {
			Name, Kind, Target, Formula, Help string
			Options                           []string
			Required                          bool
			InList                            bool `json:"in_list"`
		} `json:"fields"`
	}{recordType: t}
	if n != 0 { // lists are sent whole
		in.Steps, in.See, in.Edit = nil, nil, nil
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if t = in.recordType; n != 0 {
		if t.Steps == nil {
			t.Steps = old.Steps
		}
		if t.See == nil {
			t.See = old.See
		}
		if t.Edit == nil {
			t.Edit = old.Edit
		}
	}
	t.ID, t.Key = old.ID, old.Key
	if err := t.check(); err != nil {
		return nil, err
	}
	steps, _ := json.Marshal(t.Steps)
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		if n != 0 {
			gone := []string{}
			for _, x := range old.Steps {
				if !slices.ContainsFunc(t.Steps, func(y recordStep) bool { return y.Key == x.Key }) {
					gone = append(gone, x.Key)
				}
			}
			to := ""
			if len(t.Steps) > 0 {
				to = t.Steps[0].Key
			}
			if len(gone) > 0 || len(old.Steps) == 0 && to != "" { // records in a step that is gone go back to the first one
				if _, err := tx.Exec(ctx, "UPDATE records SET step=$2 WHERE type_id=$1 AND (step=ANY($3) OR step='')", n, to, gone); err != nil {
					return err
				}
			}
			_, err := tx.Exec(ctx, "UPDATE record_types SET name=$2,one=$3,icon=$4,title_label=$5,about=$6,place=$7,prefix=$8,steps=$9,with_contact=$10,with_org=$11,with_owner=$12,see_roles=$13,edit_roles=$14,only_own=$15,position=$16 WHERE id=$1",
				n, t.Name, t.One, t.Icon, t.Title, t.About, t.Place, t.Prefix, steps, t.Contact, t.Org, t.Owner, t.See, t.Edit, t.OnlyOwn, t.Position)
			return err
		}
		var have int
		var taken []string
		if err := tx.QueryRow(ctx, "SELECT count(*),coalesce(array_agg(key),'{}') FROM record_types").Scan(&have, &taken); err != nil {
			return err
		}
		if have >= maxTypes {
			return conflict("At most " + strconv.Itoa(maxTypes) + " kinds of records.")
		}
		base := "x_" + first(slug(t.Name, 40), "records")
		t.Key = base
		for i := 2; slices.Contains(taken, t.Key); i++ {
			t.Key = base + "_" + strconv.Itoa(i)
		}
		if err := tx.QueryRow(ctx, "INSERT INTO record_types(company_id,key,name,one,icon,title_label,about,place,prefix,steps,with_contact,with_org,with_owner,see_roles,edit_roles,only_own,position) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17) RETURNING id",
			id.Company, t.Key, t.Name, t.One, t.Icon, t.Title, t.About, t.Place, t.Prefix, steps, t.Contact, t.Org, t.Owner, t.See, t.Edit, t.OnlyOwn, have).Scan(&t.ID); err != nil {
			return err
		}
		for i, x := range in.Fields { // of a ready example
			key := first(slug(x.Name, 50), "field_"+strconv.Itoa(i+1))
			if !slices.Contains(customKinds, x.Kind) || x.Kind == "record" && linkTargets[x.Target] == "" || x.Name == "" || len(in.Fields) > 60 {
				return badField("fields", "A field is not right: "+x.Name)
			}
			if _, err := tx.Exec(ctx, "INSERT INTO custom_fields(company_id,entity,key,name,kind,options,required,in_list,help,target,formula,position) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)", id.Company, t.Key, key, x.Name, x.Kind, append([]string{}, x.Options...), x.Required, x.InList, x.Help, x.Target, x.Formula, i); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, map[bool]string{true: "created", false: "changed"}[n == 0], "record_types", t.ID, M{"name": t.Name})
	s.Hub.ToPerm(id.Company, "", "changed", M{"res": "record_types"})
	return t, nil
}

func (s *Server) typeDelete(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct{ Records *int64 } // the number of records that the person saw
	if err = body(r, &in); err != nil {
		return nil, err
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		var key string
		var have int64
		if err := tx.QueryRow(ctx, "SELECT key,(SELECT count(*) FROM records WHERE type_id=t.id) FROM record_types t WHERE id=$1 FOR UPDATE", n).Scan(&key, &have); err != nil {
			return notFound()
		}
		if have > 0 && (in.Records == nil || *in.Records < have) {
			return &Err{409, "not_empty", fmt.Sprintf("%d records would be deleted with it. Look again, then confirm.", have), ""}
		}
		for _, q := range []string{"DELETE FROM automations WHERE entity=$1", "DELETE FROM custom_fields WHERE entity=$1 OR target=$1", "DELETE FROM saved_views WHERE resource=$1"} {
			if _, err := tx.Exec(ctx, q, key); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, "DELETE FROM record_types WHERE id=$1", n)
		return err
	})
	if err == nil {
		s.audit(r, id, "deleted", "record_types", n, nil)
		s.Hub.ToPerm(id.Company, "", "changed", M{"res": "record_types"})
	}
	return nil, err
}

// ── one record ──

// ownRecord checks the right to a record of an own type, and that it is there.
func (s *Server) ownRecord(r *http.Request, id *Ident, write bool) (*Resource, int64, error) {
	if !isOwnType(r.PathValue("res")) {
		return nil, 0, notFound()
	}
	res, err := s.res(r, id, write)
	if err != nil {
		return nil, 0, err
	}
	n, err := pathID(r, "id")
	if err != nil {
		return nil, 0, err
	}
	var ok bool
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), "SELECT exists(SELECT 1 FROM records t WHERE t.id=$1 AND "+res.Where+")", n).Scan(&ok)
	})
	if err == nil && !ok {
		err = notFound()
	}
	return res, n, err
}

func (s *Server) recordView(r *http.Request, id *Ident) (any, error) {
	res, n, err := s.ownRecord(r, id, false)
	if err != nil {
		return nil, err
	}
	ctx, out := r.Context(), M{}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		own, err := s.customFields(ctx, tx, id.Company)
		if err != nil {
			return err
		}
		if out["record"], err = db.One(ctx, tx, res.selectWith(own)+" WHERE t.id=$1", n); err != nil {
			return err
		}
		log, err := db.List(ctx, tx, "SELECT l.id,l.kind,l.body,l.was,l.now,l.auto,l.at,l.user_id,(SELECT u.name FROM users u WHERE u.id=l.user_id) AS user FROM record_log l WHERE l.record_id=$1 ORDER BY l.id DESC LIMIT 300", n)
		if err != nil {
			return err
		}
		out["log"] = log
		l := []map[string]any{}
		if err = json.Unmarshal(log, &l); err != nil {
			return err
		}
		out["names"], err = res.logNames(ctx, tx, own, l)
		return err
	})
	return out, err
}

// logNames says what the people and records are called that a history only knows by their number: "owner_id:5".
func (res *Resource) logNames(ctx context.Context, tx pgx.Tx, own []customField, log []map[string]any) (map[string]string, error) {
	out, refs := map[string]string{}, map[string]string{}
	for _, f := range res.Fields {
		if f.Kind == "ref" {
			refs[f.Name] = f.Ref
		}
	}
	for _, c := range own {
		if c.Entity == res.Name && c.Kind == "person" {
			refs["custom."+c.Key] = "users"
		} else if c.Entity == res.Name && c.Kind == "record" {
			refs["custom."+c.Key] = c.Target
		}
	}
	for k, ref := range refs {
		tbl, col := linkTable(ref)
		if col == "" {
			continue
		}
		ids := []string{}
		for _, x := range log {
			for _, side := range []string{"was", "now"} {
				if m, ok := x[side].(map[string]any); ok && m[k] != nil {
					ids = append(ids, plain(m[k]))
				}
			}
		}
		if len(ids) == 0 {
			continue
		}
		rows, err := tx.Query(ctx, "SELECT v,(SELECT r."+col+" FROM "+tbl+" r WHERE r.id=v::bigint) FROM unnest($1::text[]) v WHERE v~'^[0-9]{1,18}$'", ids)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			var name *string
			if err = rows.Scan(&id, &name); err != nil {
				rows.Close()
				return nil, err
			}
			if name != nil {
				out[k+":"+id] = *name
			}
		}
		if rows.Close(); rows.Err() != nil {
			return nil, rows.Err()
		}
	}
	return out, nil
}

func (s *Server) recordNote(r *http.Request, id *Ident) (any, error) {
	_, n, err := s.ownRecord(r, id, false) // who may see a record may say something about it
	if err != nil {
		return nil, err
	}
	var in struct{ Text string }
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if in.Text = strings.TrimSpace(in.Text); in.Text == "" || len(in.Text) > 10000 {
		return nil, badField("text", "Write a note of at most 10,000 characters.")
	}
	return nil, s.tenant(r, id, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), "INSERT INTO record_log(company_id,record_id,kind,user_id,body) VALUES($1,$2,'note',$3,$4)", id.Company, n, null(id.User), in.Text)
		return err
	})
}

func (s *Server) recordNoteDrop(r *http.Request, id *Ident) (any, error) {
	_, n, err := s.ownRecord(r, id, false)
	if err != nil {
		return nil, err
	}
	note, err := pathID(r, "note")
	if err != nil {
		return nil, err
	}
	return nil, s.tenant(r, id, func(tx pgx.Tx) error {
		t, err := tx.Exec(r.Context(), "DELETE FROM record_log WHERE id=$1 AND record_id=$2 AND kind='note' AND (user_id=$3 OR $4)", note, n, id.User, id.Can("settings.edit"))
		if err == nil && t.RowsAffected() == 0 {
			err = notFound()
		}
		return err
	})
}

// related lists the own records that belong to a contact, a company, a deal, a ticket or another own record.
func (s *Server) related(r *http.Request, id *Ident) (any, error) {
	name := r.PathValue("res")
	base, err := s.res(r, id, false)
	if err != nil {
		return nil, err
	}
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	if linkTargets[name] == "" && !isOwnType(name) {
		return nil, notFound()
	}
	ctx := r.Context()
	types, err := s.recordTypes(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	out := []M{}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		var ok bool
		if tx.QueryRow(ctx, "SELECT exists(SELECT 1 FROM "+base.Table+" t WHERE t.id=$1 AND "+first(base.Where, "true")+")", n).Scan(&ok); !ok {
			return notFound()
		}
		own, err := s.customFields(ctx, tx, id.Company)
		if err != nil {
			return err
		}
		add := func(res *Resource, by, field, label, cond string) error {
			if id.allow(res.View) != nil || !id.hasRes(res) {
				return nil
			}
			var total int64
			w := " WHERE " + first(res.Where, "true") + " AND " + cond
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+res.Table+" t"+w, n).Scan(&total); err != nil {
				return err
			}
			rows, err := db.List(ctx, tx, res.selectWith(own)+w+" ORDER BY t.id DESC LIMIT 20", n)
			out = append(out, M{"res": res.Name, "label": res.Label, "one": res.One, "by": label, "field": field, "key": by, "total": total, "rows": rows, "can_edit": id.Can(res.Edit) && res.Edit != "nobody"})
			return err
		}
		for i := range types {
			res := types[i].resource(id)
			if name == "contacts" && types[i].Contact || name == "organizations" && types[i].Org {
				col := map[string]string{"contacts": "contact_id", "organizations": "org_id"}[name]
				if err := add(res, col, col, "", "t."+col+"=$1"); err != nil {
					return err
				}
			}
		}
		for i := range own { // links that lead here
			c := &own[i]
			if c.Kind != "record" || c.Target != name {
				continue
			}
			res := resources[c.Entity]
			if t := slices.IndexFunc(types, func(t recordType) bool { return t.Key == c.Entity }); t >= 0 {
				res = types[t].resource(id)
			}
			if res == nil {
				continue
			}
			if err := add(res, "custom."+c.Key, c.Key, c.Name, "t.custom @> jsonb_build_object('"+c.Key+"',$1::bigint)"); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// ── lists in and out ──

func (s *Server) recordExport(r *http.Request, id *Ident) (any, error) {
	if !isOwnType(r.PathValue("res")) {
		return nil, notFound()
	}
	res, err := s.res(r, id, false)
	if err != nil {
		return nil, err
	}
	where, args, own, err := s.where(r, id, res)
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "exported", res.Name, "", nil)
	return fileReply(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+strings.TrimPrefix(res.Name, "x_")+`.csv"`)
		cw, loc := csv.NewWriter(w), s.loc(r.Context(), id.Company)
		defer cw.Flush()
		s.tenant(r, id, func(tx pgx.Tx) error {
			rows, err := tx.Query(r.Context(), "SELECT row_to_json(x) FROM ("+res.selectWith(own)+" WHERE "+strings.Join(where, " AND ")+" ORDER BY t.id) x", args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			head := []string{}
			for _, f := range res.Fields {
				if f.Name != "custom" {
					head = append(head, f.Label)
				}
			}
			for _, c := range own {
				if c.Entity == res.Name {
					head = append(head, c.Name)
				}
			}
			cw.Write(head)
			for rows.Next() {
				var x map[string]any
				if err := rows.Scan(&x); err != nil {
					return err
				}
				v := res.said(own, x, loc)
				line := []string{}
				for _, f := range res.Fields {
					if f.Name != "custom" {
						line = append(line, csvSafe(v[strings.TrimSuffix(f.Name, "_id")]))
					}
				}
				for _, c := range own {
					if c.Entity == res.Name {
						line = append(line, csvSafe(v[c.Key]))
					}
				}
				cw.Write(line)
			}
			return rows.Err()
		})
	}), nil
}

// said is a record in words: every field with its value, links and people by their name, steps by theirs.
func (res *Resource) said(own []customField, x map[string]any, loc *time.Location) map[string]string {
	out := map[string]string{"id": plain(x["id"])}
	for i := range res.Fields {
		f := &res.Fields[i]
		if f.Name == "custom" || f.Kind == "secret" || f.Kind == "virtual" {
			continue
		}
		v := plain(x[f.Name])
		switch {
		case f.Kind == "ref":
			out[f.Name] = v
			out[strings.TrimSuffix(f.Name, "_id")] = plain(x[f.Name+"_label"])
			continue
		case f.Kind == "ts" && len(v) >= 16:
			if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
				v = t.In(loc).Format("2006-01-02 15:04")
			}
		case f.Names != nil && v != "":
			out[f.Name+"_key"] = v
			v = first(f.Names[v], v)
		}
		out[f.Name] = v
	}
	custom, _ := x["custom"].(map[string]any)
	names, _ := x["custom_labels"].(map[string]any)
	for i := range own {
		c := &own[i]
		if c.Entity != res.Name {
			continue
		}
		v := plain(custom[c.Key])
		if c.Kind == "person" || c.Kind == "record" {
			out[c.Key+"_id"] = v
			v = plain(names[c.Key])
		}
		if _, taken := out[c.Key]; !taken {
			out[c.Key] = v
		}
		out["custom."+c.Key] = v
	}
	return out
}

// value reads what a person typed or a file holds into the form that saveRow takes. Names stand for people and records.
func (s *Server) readValue(ctx context.Context, tx pgx.Tx, company int64, f *Field, v string) (any, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, nil
	}
	switch f.Kind {
	case "bool":
		return slices.Contains([]string{"true", "yes", "1", "on"}, strings.ToLower(v)), nil
	case "tags":
		l := []any{}
		for _, x := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '|' || r == ';' }) {
			if x = strings.TrimSpace(x); x != "" {
				l = append(l, x)
			}
		}
		return l, nil
	case "enum":
		for _, o := range f.Enum {
			if strings.EqualFold(o, v) || strings.EqualFold(f.Names[o], v) {
				return o, nil
			}
		}
		return v, nil
	case "num", "int":
		return strings.ReplaceAll(v, ",", ""), nil
	case "date":
		return day10(v), nil
	case "ref":
		res := resources[f.Ref]
		if res == nil {
			return v, nil
		}
		n, err := s.linkByName(ctx, tx, company, f.Ref, v)
		if err != nil {
			return nil, badField(f.Name, f.Label+": nothing is called “"+cutRunes(v, 40)+"”.")
		}
		return itoa(n), nil
	}
	return v, nil
}

// linkByName finds a person or a record by its ID, name, email, phone number or title.
func (s *Server) linkByName(ctx context.Context, tx pgx.Tx, company int64, target, v string) (int64, error) {
	var n int64
	q := ""
	switch target {
	case "users":
		q = "SELECT id FROM users WHERE id::text=$1 OR lower(email)=lower($1) OR lower(name)=lower($1) ORDER BY id::text=$1 DESC LIMIT 1"
	case "contacts":
		q = "SELECT id FROM contacts WHERE id::text=$1 OR lower(email)=lower($1) OR lower(name)=lower($1) OR phone_norm=$2 AND $2<>'' ORDER BY id::text=$1 DESC,phone_norm=$2 DESC,id LIMIT 1"
		return n, tx.QueryRow(ctx, q, v, map[bool]string{true: NormPhone(v, s.countryOf(ctx, company)), false: ""}[len(digitsOnly.ReplaceAllString(v, "")) >= 7]).Scan(&n)
	case "deals":
		q = "SELECT id FROM deals WHERE id::text=$1 OR lower(title)=lower($1) ORDER BY id::text=$1 DESC,id DESC LIMIT 1"
	case "tickets":
		q = "SELECT id FROM tickets WHERE id::text=$1 OR number::text=ltrim($1,'#') ORDER BY id::text=$1 DESC,id DESC LIMIT 1"
	default:
		if isOwnType(target) {
			return n, tx.QueryRow(ctx, "SELECT r.id FROM records r JOIN record_types y ON y.id=r.type_id AND y.key=$2 WHERE r.id::text=$1 OR lower(r.title)=lower($1) OR y.prefix<>'' AND y.prefix||r.number=$1 ORDER BY r.id::text=$1 DESC,r.id LIMIT 1", v, target).Scan(&n)
		}
		res := resources[target]
		if res == nil || res.Platform || res.field("name") == nil {
			return strconv.ParseInt(v, 10, 64)
		}
		q = "SELECT t.id FROM " + res.Table + " t WHERE (" + first(res.Where, "true") + ") AND (t.id::text=$1 OR lower(t.name)=lower($1)) ORDER BY t.id::text=$1 DESC,t.id LIMIT 1"
	}
	return n, tx.QueryRow(ctx, q, v).Scan(&n)
}

func day10(v string) string {
	for _, l := range []string{"2006-01-02", time.RFC3339, "2006-01-02 15:04:05", "2006-01-02 15:04", "02.01.2006", "2.1.2006", "02/01/2006", "2/1/2006", "2 Jan 2006", "2 January 2006", "Jan 2, 2006"} {
		if t, err := time.Parse(l, v); err == nil {
			return t.Format("2006-01-02")
		}
	}
	return v
}

// rowIn turns named values into a row for saveRow. Own fields are named custom.<key>, or by their name.
func (s *Server) rowIn(ctx context.Context, tx pgx.Tx, company int64, res *Resource, own []customField, in map[string]string, now map[string]any) (map[string]any, error) {
	out, custom := map[string]any{}, map[string]any{}
	for k, v := range now {
		custom[k] = v
	}
	touched := false
	for k, v := range in {
		if f := res.field(k); f != nil && k != "custom" {
			if f.Read {
				continue
			}
			x, err := s.readValue(ctx, tx, company, f, v)
			if err != nil {
				return nil, err
			}
			out[k] = x
			continue
		}
		key := strings.TrimPrefix(k, "custom.")
		i := slices.IndexFunc(own, func(c customField) bool {
			return c.Entity == res.Name && (c.Key == key || strings.EqualFold(c.Name, key))
		})
		if i < 0 {
			return nil, badField(k, "There is no field “"+cutRunes(k, 60)+"”.")
		}
		c := &own[i]
		touched = true
		v = strings.TrimSpace(v)
		switch {
		case c.Kind == "sum":
		case v == "":
			delete(custom, c.Key)
		case c.Kind == "person" || c.Kind == "record":
			n, err := s.linkByName(ctx, tx, company, map[bool]string{true: "users", false: c.Target}[c.Kind == "person"], v)
			if err != nil {
				return nil, badField("custom."+c.Key, c.Name+": nothing is called “"+cutRunes(v, 40)+"”.")
			}
			custom[c.Key] = n
		case c.Kind == "date":
			custom[c.Key] = day10(v)
		case c.Kind == "choices":
			custom[c.Key] = strings.ReplaceAll(strings.ReplaceAll(v, ", ", "|"), ";", "|")
		default:
			custom[c.Key] = v
		}
	}
	if touched {
		out["custom"] = custom
	}
	return out, nil
}

func (s *Server) recordImport(r *http.Request, id *Ident) (any, error) {
	if !isOwnType(r.PathValue("res")) {
		return nil, notFound()
	}
	res, err := s.res(r, id, true)
	if err != nil {
		return nil, err
	}
	var in struct {
		CSV   string            `json:"csv"`
		Map   map[string]string `json:"map"`
		Match string            `json:"match"` // a record with the same value in this field is changed
	}
	if err = bigBody(r, &in); err != nil {
		return nil, err
	}
	if in.Map["title"] == "" {
		return nil, badField("map", "Choose the column for “"+res.field("title").Label+"”.")
	}
	own, err := s.customFields(r.Context(), s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	match := ""
	if in.Match != "" {
		if match, _ = res.column(in.Match, own); match == "" || in.Map[in.Match] == "" {
			return nil, badField("match", "Choose a field that is in the file.")
		}
	}
	ctx := context.WithoutCancel(r.Context())
	r = r.WithContext(ctx)
	added, updated, skipped, line, problems := 0, 0, 0, 1, []string{}
	err = readCSV(in.CSV, func(get func(string) string, _ map[string]string) error {
		line++
		vals := map[string]string{}
		for k, h := range in.Map {
			if x := ""; h != "" {
				if x = get(h); x != "" {
					vals[k] = x
				}
			}
		}
		if vals["title"] == "" || added+updated >= 50000 {
			skipped++
			return nil
		}
		var row int64
		var was map[string]any
		var full map[string]any
		e := s.tenant(r, id, func(tx pgx.Tx) (err error) {
			if match != "" && vals[in.Match] != "" {
				err = tx.QueryRow(ctx, "SELECT t.id,t.custom FROM records t WHERE "+res.Where+" AND lower(("+match+")::text)=lower($1) ORDER BY t.id LIMIT 1", vals[in.Match]).Scan(&row, &was)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
			}
			full, err = s.rowIn(ctx, tx, id.Company, res, own, vals, was)
			return err
		})
		if e == nil {
			_, e = s.saveRow(r, id, res, row, full)
		}
		var why *Err
		switch {
		case errors.As(e, &why):
			if skipped++; len(problems) < 5 {
				problems = append(problems, fmt.Sprintf("Line %d: %s", line, why.Message))
			}
		case e != nil:
			return e
		case row != 0:
			updated++
		default:
			added++
		}
		return nil
	})
	return M{"added": added, "updated": updated, "skipped": skipped, "problems": problems}, err
}
