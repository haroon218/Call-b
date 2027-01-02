package api

import (
	"context"
	"encoding/json"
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

// Filters of every list, fields that a company adds by itself, and saved views.

type cond struct {
	F string `json:"f"` // a field, custom.<key>, or a mark such as stuck
	O string `json:"o"`
	V any    `json:"v"`
}

type customField struct {
	ID       int64    `json:"id"`
	Entity   string   `json:"entity"`
	Key      string   `json:"key"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Options  []string `json:"options"`
	Required bool     `json:"required"`
	InList   bool     `json:"in_list"`
	Help     string   `json:"help"`
	Target   string   `json:"target,omitempty"`  // where a link to a record leads
	Formula  string   `json:"formula,omitempty"` // how a sum is worked out
}

var customKinds = []string{"text", "long", "number", "date", "yes_no", "choice", "choices", "link", "person", "record", "sum"}
var customEntities = []string{"contacts", "organizations", "deals", "tickets"}

func (s *Server) customFields(ctx context.Context, q db.Querier, company int64) ([]customField, error) {
	rows, err := q.Query(ctx, "SELECT id,entity,key,name,kind,options,required,in_list,help,target,formula FROM custom_fields WHERE company_id=$1 ORDER BY entity,position,id", company)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[customField])
}

var otherScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:[^0-9/]`) // javascript:, mailto:, but not shop.example:8080
var dayForm = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// customValue checks one value of an own field.
func (c *customField) value(v any) (any, error) {
	no := func(why string) (any, error) { return nil, badField("custom."+c.Key, c.Name+" "+why) }
	if str, ok := v.(string); ok {
		v = strings.TrimSpace(strings.ReplaceAll(str, "\x00", ""))
	}
	if v == nil || v == "" {
		return nil, nil
	}
	switch c.Kind {
	case "sum": // worked out when it is read
		return nil, nil
	case "person", "record":
		n, err := strconv.ParseInt(plain(v), 10, 64)
		if err != nil || n <= 0 {
			return no("must be chosen from the list.")
		}
		return n, nil
	case "number":
		n, ok := v.(float64)
		if !ok {
			x, err := strconv.ParseFloat(strings.ReplaceAll(fmt.Sprint(v), ",", ""), 64)
			if err != nil {
				return no("must be a number.")
			}
			n = x
		}
		if n != n || n > 1e15 || n < -1e15 {
			return no("must be a number.")
		}
		return n, nil
	case "date":
		str := fmt.Sprint(v)
		if _, err := time.Parse("2006-01-02", str); err != nil || !dayForm.MatchString(str) {
			return no("must be a date.")
		}
		return str, nil
	case "yes_no":
		switch x := strings.ToLower(fmt.Sprint(v)); x {
		case "true", "yes", "1":
			return true, nil
		case "false", "no", "0":
			return false, nil
		}
		return no("must be yes or no.")
	case "choice":
		for _, o := range c.Options {
			if strings.EqualFold(o, fmt.Sprint(v)) {
				return o, nil
			}
		}
		return no("must be one of the listed options.")
	case "choices":
		l, ok := v.([]any)
		if !ok {
			for _, x := range strings.Split(fmt.Sprint(v), "|") {
				l = append(l, strings.TrimSpace(x))
			}
		}
		out := []string{}
		for _, x := range l {
			i := slices.IndexFunc(c.Options, func(o string) bool { return strings.EqualFold(o, fmt.Sprint(x)) })
			if i < 0 {
				return no("must be among the listed options.")
			}
			if !slices.Contains(out, c.Options[i]) {
				out = append(out, c.Options[i])
			}
		}
		if len(out) == 0 {
			return nil, nil
		}
		return out, nil
	case "link":
		str := fmt.Sprint(v)
		if otherScheme.MatchString(str) {
			return no("must be a web address.")
		}
		if !strings.Contains(str, "://") {
			str = "https://" + str
		}
		if httpURL("custom."+c.Key, str) != nil || len(str) > 1000 {
			return no("must be a web address.")
		}
		return str, nil
	}
	str, ok := v.(string)
	if !ok {
		str = fmt.Sprint(v)
	}
	if len(str) > map[bool]int{true: 10000, false: 500}[c.Kind == "long"] {
		return no("is too long.")
	}
	return str, nil
}

// checkCustom looks at the own fields of a record before it is saved. Values without a field of their own stay as they are.
func checkCustom(h *hook, table string) error {
	raw, ok := h.Vals["custom"].(string)
	if !ok || h.ID.Company == 0 || !slices.Contains(customEntities, table) && !isOwnType(table) {
		return nil
	}
	m := map[string]any{}
	if json.Unmarshal([]byte(raw), &m) != nil {
		return badField("custom", "This is not in the right format.")
	}
	if len(m) > 200 {
		return badField("custom", "Too many fields.")
	}
	l, err := h.S.customFields(h.R.Context(), h.Tx, h.ID.Company)
	if err != nil {
		return err
	}
	for _, c := range l {
		if c.Entity != table {
			continue
		}
		v, err := c.value(m[c.Key])
		if err != nil {
			return err
		}
		if v == nil {
			if c.Required && c.Kind != "sum" {
				return badField("custom."+c.Key, c.Name+" is required.")
			}
			delete(m, c.Key)
			continue
		}
		if c.Kind == "person" || c.Kind == "record" {
			if err := c.checkLink(h.R.Context(), h.Tx, h.ID.Company, v); err != nil {
				return err
			}
		}
		m[c.Key] = v
	}
	b, _ := json.Marshal(m)
	h.Vals["custom"] = string(b)
	return nil
}

// importCustom names the columns of a list after the own fields and leaves out values that do not fit.
func importCustom[V any](l []customField, table string, in map[string]V) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		i := slices.IndexFunc(l, func(c customField) bool {
			return c.Entity == table && (strings.EqualFold(c.Name, k) || strings.EqualFold(c.Key, k))
		})
		if i < 0 {
			out[k] = v
		} else if x, err := l[i].value(v); err == nil && x != nil {
			out[l[i].Key] = x
		}
	}
	return out // a value that does not fit its field is left out
}

var customKey = regexp.MustCompile(`^[a-z0-9_]{1,60}$`)

// column finds what a filter or an order means in SQL, and its kind.
func (res *Resource) column(name string, own []customField) (sql, kind string) {
	if key, ok := strings.CutPrefix(name, "custom."); ok && res.field("custom") != nil && customKey.MatchString(key) {
		i := slices.IndexFunc(own, func(c customField) bool { return c.Entity == res.Name && c.Key == key })
		if i < 0 {
			return "", ""
		}
		x := "t.custom->>'" + key + "'"
		switch own[i].Kind {
		case "sum":
			if sql, err := res.formula(own[i].Formula, own); err == nil {
				return "(" + sql + ")", "num"
			}
			return "", ""
		case "person", "record":
			return ownNumber(key), "ref"
		case "number":
			return "(CASE WHEN jsonb_typeof(t.custom->'" + key + "')='number' THEN (" + x + ")::numeric END)", "num"
		case "date":
			return "(CASE WHEN pg_input_is_valid(" + x + ",'date') THEN (" + x + ")::date END)", "date"
		case "yes_no":
			return "(CASE WHEN jsonb_typeof(t.custom->'" + key + "')='boolean' THEN (" + x + ")::boolean END)", "bool"
		case "choice":
			return "(" + x + ")", "enum"
		case "choices":
			return "(SELECT coalesce(array_agg(y),'{}') FROM jsonb_array_elements_text(CASE WHEN jsonb_typeof(t.custom->'" + key + "')='array' THEN t.custom->'" + key + "' ELSE '[]' END) y)", "tags"
		}
		return "(" + x + ")", "text"
	}
	if key, ok := strings.CutPrefix(name, "data."); ok && res.Name == "campaign_contacts" && !strings.ContainsAny(key, "\\\x00") { // a column of an imported file
		x := "(t.data->>'" + strings.ReplaceAll(key, "'", "''") + "')"
		return x, "text"
	}
	if key, ok := strings.CutPrefix(name, "number."); ok && res.Name == "campaign_contacts" && !strings.ContainsAny(key, "\\\x00") {
		x := "(t.data->>'" + strings.ReplaceAll(key, "'", "''") + "')"
		return "(CASE WHEN pg_input_is_valid(" + x + ",'numeric') THEN " + x + "::numeric END)", "num"
	}
	f := res.field(name)
	if f == nil || slices.Contains([]string{"secret", "virtual", "json", "ints", "time"}, f.Kind) {
		return "", ""
	}
	return f.sql(), f.Kind
}

// filter turns conditions into SQL. Values only travel as arguments.
func (res *Resource) filter(l []cond, own []customField, user int64, zone string, arg func(any) string) ([]string, error) {
	out := []string{}
	for _, c := range l {
		if sql, ok := res.Marks[c.F]; ok {
			sql = strings.ReplaceAll(sql, ":me", itoa(user))
			if c.O == "not" {
				sql = "NOT (" + sql + ")"
			}
			out = append(out, "("+sql+")")
			continue
		}
		col, kind := res.column(c.F, own)
		no := &Err{400, "filter", "A filter uses a field that does not exist anymore. Remove it.", c.F}
		if col == "" {
			return nil, no
		}
		text := fmt.Sprint(c.V)
		if c.V == nil {
			text = ""
		}
		list := []string{}
		if a, ok := c.V.([]any); ok {
			for _, x := range a {
				if n, ok := x.(float64); ok {
					x = strconv.FormatFloat(n, 'f', -1, 64)
				}
				if x == "me" {
					x = itoa(user)
				}
				list = append(list, fmt.Sprint(x))
			}
		} else if n, ok := c.V.(float64); ok {
			text = strconv.FormatFloat(n, 'f', -1, 64)
		}
		if len(list) == 0 && text != "" {
			if text == "me" {
				text = itoa(user)
			}
			list = []string{text}
		}
		isText := slices.Contains([]string{"text", "long", "phone", "email", "enum"}, kind)
		empty := col + " IS NULL"
		if isText {
			empty = "coalesce(" + col + "::text,'')=''"
		} else if kind == "tags" {
			empty = "cardinality(" + col + ")=0"
		}
		sql := ""
		switch {
		case c.O == "empty":
			sql = empty
		case c.O == "set":
			sql = "NOT (" + empty + ")"
		case text == "" && len(list) == 0: // not filled in yet
			continue
		case kind == "tags" && c.O == "in":
			sql = col + "::text[] && " + arg(list) + "::text[]"
		case kind == "tags" && c.O == "not":
			sql = "NOT " + col + "::text[] && " + arg(list) + "::text[]"
		case kind == "bool":
			sql = "coalesce(" + col + ",false)=" + arg(text == "true") + "::boolean"
		case kind == "num" && (c.O == "in" || c.O == "is" || c.O == "not"):
			if _, err := strconv.ParseFloat(text, 64); err != nil {
				return nil, no
			}
			sql = col + map[bool]string{true: " IS DISTINCT FROM ", false: "="}[c.O == "not"] + arg(text) + "::text::numeric"
		case c.O == "in" || c.O == "is" || c.O == "not":
			val := "coalesce(" + col + "::text,'')"
			for i, x := range list {
				if isText {
					val, list[i] = "lower(coalesce("+col+"::text,''))", strings.ToLower(x)
				}
			}
			sql = val + map[bool]string{true: " <> ALL(", false: " = ANY("}[c.O == "not"] + arg(list) + "::text[])"
		case isText && (c.O == "has" || c.O == "hasnt"):
			sql = "coalesce(" + col + "::text,'') ILIKE " + arg("%"+strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(text)+"%")
			if c.O == "hasnt" {
				sql = "NOT " + sql
			}
		case (kind == "num" || kind == "int") && (c.O == "gt" || c.O == "lt"):
			n, err := strconv.ParseFloat(text, 64)
			if err != nil {
				return nil, no
			}
			sql = col + map[string]string{"gt": ">=", "lt": "<="}[c.O] + arg(strconv.FormatFloat(n, 'f', -1, 64)) + "::text::numeric"
		case kind == "ts" || kind == "date":
			day := col
			if kind == "ts" {
				day = "(" + col + " AT TIME ZONE " + arg(zone) + ")::date"
			}
			today := func() string { return "(now() AT TIME ZONE " + arg(zone) + ")::date" }
			switch c.O {
			case "last", "next", "older":
				n, err := strconv.Atoi(text)
				if err != nil || n < 0 || n > 36500 {
					return nil, no
				}
				d := arg(n) + "::int"
				t := today()
				sql = map[string]string{"last": day + " BETWEEN " + t + "-" + d + " AND " + t, "next": day + " BETWEEN " + t + " AND " + t + "+" + d, "older": day + " < " + t + "-" + d}[c.O]
			case "before", "after":
				if _, err := time.Parse("2006-01-02", text); err != nil {
					return nil, no
				}
				sql = day + map[string]string{"before": "<", "after": ">"}[c.O] + arg(text) + "::text::date"
			}
		}
		if sql == "" {
			return nil, no
		}
		out = append(out, "("+sql+")")
	}
	return out, nil
}

func parseConds(raw string) ([]cond, error) {
	var l []cond
	if raw == "" {
		return nil, nil
	}
	if json.Unmarshal([]byte(raw), &l) != nil || len(l) > 30 {
		return nil, &Err{400, "filter", "The filter is not in the right format.", ""}
	}
	return l, nil
}

func init() {
	define(&Resource{Name: "custom_fields", Label: "Own fields", One: "field", Table: "custom_fields", Module: "crm|outreach", View: "contacts.view", Edit: "settings.edit", Order: "t.entity,t.position,t.id", Empty: "Add what your company needs to know, for example the size of a flat or the date a contract ends.",
		Fields: []Field{f("entity", "Belongs to", "enum").E(customEntities...).R().O().L(), f("name", "Name", "text").R().L(), f("kind", "Kind", "enum").E(customKinds...).D("text").R().O().L(), f("options", "Options", "tags").D([]string{}).When("kind=choice|choices"),
			f("target", "Leads to", "enum").E(customEntities...).When("kind=record"), f("formula", "How it is worked out", "text").When("kind=sum").H("With fields in brackets, numbers and + - * / ( ). For example {price} * {months}, or {ends_on} - today for the days that are left."),
			f("required", "Must be filled in", "bool").D(false).L(), f("in_list", "Show as a column in the list", "bool").D(false).L(), f("help", "Hint under the field", "text"), f("position", "Position", "int").D(0).L(), f("key", "Name in the API", "text").RO()},
		Before: func(h *hook) error {
			h.together("custom_fields", "kind", "options", "entity", "target", "formula")
			if err := h.S.checkField(h); err != nil {
				return err
			}
			if o, ok := h.Vals["options"].(string); ok && strings.HasPrefix(h.str("kind"), "choice") {
				var l []string
				if json.Unmarshal([]byte(o), &l) != nil { // together reads it as {a,b}
					return nil
				}
				if len(l) == 0 || len(l) > 200 {
					return badField("options", "Add between 1 and 200 options.")
				}
			} else if h.New && strings.HasPrefix(h.str("kind"), "choice") {
				return badField("options", "Add at least one option.")
			}
			return nil
		},
		After: func(h *hook) error {
			if !h.New {
				return nil
			}
			ctx := h.R.Context()
			var n int
			if err := h.Tx.QueryRow(ctx, "SELECT count(*) FROM custom_fields WHERE entity=$1", h.str("entity")).Scan(&n); err != nil {
				return err
			}
			if n > 60 {
				return conflict("At most 60 own fields for each kind of record.")
			}
			key := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(h.str("name")), "_"), "_")
			if key == "" {
				key = "field_" + itoa(h.Row)
			}
			if len(key) > 50 {
				key = strings.Trim(key[:50], "_")
			}
			var taken bool
			h.Tx.QueryRow(ctx, "SELECT exists(SELECT 1 FROM custom_fields WHERE entity=$1 AND key=$2 AND id<>$3)", h.str("entity"), key, h.Row).Scan(&taken)
			if taken {
				key += "_" + itoa(h.Row)
			}
			_, err := h.Tx.Exec(ctx, "UPDATE custom_fields SET key=$2 WHERE id=$1", h.Row, key)
			return err
		}})
}

// ── saved views ──

func (s *Server) viewRoutes() {
	may := func(id *Ident, name string) error {
		res := s.resOf(context.Background(), id, name)
		if res == nil || res.Platform || !id.hasRes(res) {
			return notFound()
		}
		return id.allow(res.View)
	}
	s.handle("GET /api/views/{res}", "", func(r *http.Request, id *Ident) (out any, err error) {
		if err = may(id, r.PathValue("res")); err != nil {
			return nil, err
		}
		err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
			out, err = db.List(r.Context(), tx, "SELECT v.id,v.name,v.filters,v.columns,v.sort,v.shared,v.user_id=$2 AS mine,(SELECT name FROM users u WHERE u.id=v.user_id) AS by FROM saved_views v WHERE v.resource=$1 AND (v.shared OR v.user_id=$2) ORDER BY v.name,v.id", r.PathValue("res"), id.User)
			return
		})
		return
	})
	save := func(r *http.Request, id *Ident) (any, error) {
		name := r.PathValue("res")
		if err := may(id, name); err != nil {
			return nil, err
		}
		var in struct {
			ID      int64
			Name    string
			Filters []cond
			Columns []string
			Sort    string
			Shared  bool
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Name = strings.TrimSpace(in.Name); in.Name == "" || len([]rune(in.Name)) > 60 {
			return nil, badField("name", "Give the view a name of at most 60 characters.")
		}
		if len(in.Filters) > 30 || len(in.Columns) > 40 || len(in.Sort) > 80 {
			return nil, bad("Too many filters or columns.")
		}
		if in.Filters == nil {
			in.Filters = []cond{}
		}
		if in.Columns == nil {
			in.Columns = []string{}
		}
		b, _ := json.Marshal(in.Filters)
		err := s.tenant(r, id, func(tx pgx.Tx) error {
			if _, err := s.resOf(r.Context(), id, name).filter(in.Filters, must(s.customFields(r.Context(), tx, id.Company)), id.User, "UTC", func(any) string { return "$1" }); err != nil {
				return err
			}
			if in.ID == 0 {
				return tx.QueryRow(r.Context(), "INSERT INTO saved_views(company_id,user_id,resource,name,filters,columns,sort,shared) VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id", id.Company, id.User, name, in.Name, b, in.Columns, in.Sort, in.Shared).Scan(&in.ID)
			}
			t, err := tx.Exec(r.Context(), "UPDATE saved_views SET name=$3,filters=$4,columns=$5,sort=$6,shared=$7 WHERE id=$1 AND resource=$2 AND (user_id=$8 OR shared AND $9)", in.ID, name, in.Name, b, in.Columns, in.Sort, in.Shared, id.User, id.Can("settings.edit"))
			if err == nil && t.RowsAffected() == 0 {
				return &Err{403, "forbidden", "Only the person who made this view can change it. Save it under a new name.", ""}
			}
			return err
		})
		return M{"id": in.ID}, err
	}
	s.handle("POST /api/views/{res}", "", save)
	s.handle("DELETE /api/views/{res}/{id}", "", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return nil, s.tenant(r, id, func(tx pgx.Tx) error {
			t, err := tx.Exec(r.Context(), "DELETE FROM saved_views WHERE id=$1 AND (user_id=$2 OR shared AND $3)", n, id.User, id.Can("settings.edit"))
			if err == nil && t.RowsAffected() == 0 {
				return notFound()
			}
			return err
		})
	})
}

func must[T any](v T, _ error) T { return v }
