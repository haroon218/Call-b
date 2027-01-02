package api

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// A Resource describes one table. The API, its validation and the Angular list and form screens all come from it.
type Resource struct {
	Name     string   `json:"name"`
	Label    string   `json:"label"` // plural
	One      string   `json:"one"`   // singular
	Empty    string   `json:"empty"` // shown when there are no rows
	Table    string   `json:"-"`
	View     string   `json:"-"`
	Module   string   `json:"-"` // only for companies with this module, when the permission is shared by several
	Edit     string   `json:"edit"`
	Fields   []Field  `json:"fields"`
	Search   []string `json:"search"`
	Find     []string `json:"-"` // more SQL texts that the search looks into
	Order    string   `json:"-"`
	Extra    string   `json:"-"` // extra select columns, may use t.
	Where    string   `json:"-"`
	NoCreate bool     `json:"no_create,omitempty"`
	NoDelete bool     `json:"no_delete,omitempty"`
	Platform bool     `json:"-"` // super admin only, not tied to a company

	Put   map[string]any    `json:"-"` // columns that every new row gets
	Marks map[string]string `json:"-"` // conditions with a name, for filters
	Flags [][2]string       `json:"flags,omitempty"`

	Before func(*hook) error `json:"-"` // inside the transaction, may change Vals
	After  func(*hook) error `json:"-"` // inside the transaction, row is written
	Remove func(*hook) error `json:"-"` // inside the transaction, before delete
	Done   func(*hook) error `json:"-"` // after commit, for save (Row set) and delete (Vals nil)
}

type Field struct {
	Name    string   `json:"name"`
	Label   string   `json:"label"`
	Kind    string   `json:"kind"` // text long int num bool ts date time json tags ints ref enum secret phone email virtual
	Req     bool     `json:"req,omitempty"`
	Enum    []string `json:"enum,omitempty"`
	Ref     string   `json:"ref,omitempty"` // resource name
	Help    string   `json:"help,omitempty"`
	Read    bool     `json:"read,omitempty"` // cannot be written
	List    bool     `json:"list,omitempty"` // shown in the table
	Default any      `json:"default,omitempty"`
	Min     float64  `json:"min,omitempty"`
	Max     float64  `json:"max,omitempty"`
	Once    bool     `json:"once,omitempty"` // only on create
	Null    bool     `json:"-"`              // a number that can be left empty
	Expr    string   `json:"-"`              // worked out in SQL, may use t.
	If      string   `json:"if,omitempty"`   // "field=value|value": show only then
	For     string   `json:"-"`              // a permission, or "mod:crm": for everybody else the field is not there

	By    string            `json:"by,omitempty"` // the field that decides which help is shown
	Helps map[string]string `json:"helps,omitempty"`

	Names  map[string]string `json:"names,omitempty"`  // what the options are called
	Colors map[string]string `json:"colors,omitempty"` // and their colours
}

// sql is where the value of a field comes from.
func (f *Field) sql() string {
	if f.Expr != "" {
		return "(" + f.Expr + ")"
	}
	return "t." + f.Name
}

// fields leaves out what this person may not see or their company does not use.
func (id *Ident) fields(res *Resource) *Resource {
	no := func(f Field) bool {
		m, isMod := strings.CutPrefix(f.For, "mod:")
		return f.For != "" && (isMod && !id.moduleOn(m) || !isMod && !id.Can(f.For))
	}
	if res == nil || !slices.ContainsFunc(res.Fields, no) {
		return res
	}
	c := *res
	c.Fields = slices.DeleteFunc(slices.Clone(res.Fields), no)
	return &c
}

type hook struct {
	S    *Server
	R    *http.Request
	ID   *Ident
	Tx   pgx.Tx
	Row  int64
	Vals map[string]any
	New  bool
	Out  M // merged into the reply, for values shown once
}

func (h *hook) str(k string) string { v, _ := h.Vals[k].(string); return v }

// together adds what is saved when only a part of these fields is sent, so that a kind and its target are always checked as one.
func (h *hook) together(table string, keys ...string) {
	if h.New || !slices.ContainsFunc(keys, func(k string) bool { _, ok := h.Vals[k]; return ok }) {
		return
	}
	for _, k := range keys {
		if _, ok := h.Vals[k]; ok {
			continue
		}
		var v *string
		if h.Tx.QueryRow(h.R.Context(), "SELECT "+k+"::text FROM "+table+" WHERE id=$1", h.Row).Scan(&v); v != nil {
			h.Vals[k] = *v
		}
	}
}

var casts = map[string]string{"text": "text", "long": "text", "phone": "text", "email": "text", "enum": "text", "int": "bigint", "ref": "bigint", "num": "numeric", "bool": "boolean", "ts": "timestamptz", "date": "date", "time": "time", "json": "jsonb"}

func (res *Resource) field(n string) *Field {
	for i := range res.Fields {
		if res.Fields[i].Name == n {
			return &res.Fields[i]
		}
	}
	return nil
}

func (res *Resource) selectSQL() string {
	c := []string{"t.id"}
	for _, f := range res.Fields {
		switch f.Kind {
		case "virtual":
		case "secret":
			c = append(c, "(t."+f.Name+"_enc<>'') AS "+f.Name+"_set")
		case "time":
			c = append(c, "to_char(t."+f.Name+",'HH24:MI') AS "+f.Name)
		case "ref":
			ref := resources[f.Ref]
			label := "name"
			if ref != nil {
				label = first(map[string]string{"tickets": "subject", "deals": "title", "tasks": "title", "numbers": "number", "bills": "number"}[ref.Table], label)
			}
			tbl := f.Ref
			if ref != nil {
				tbl = ref.Table
			}
			c = append(c, f.sql()+" AS "+f.Name, fmt.Sprintf("(SELECT r.%s FROM %s r WHERE r.id=%s) AS %s_label", label, tbl, f.sql(), f.Name))
		case "ints":
			c = append(c, f.sql()+" AS "+f.Name)
			if ref := resources[f.Ref]; f.List && ref != nil {
				c = append(c, fmt.Sprintf("ARRAY(SELECT r.name FROM %s r WHERE r.id=ANY(%s) ORDER BY r.name) AS %s_names", ref.Table, f.sql(), f.Name))
			}
		default:
			c = append(c, f.sql()+" AS "+f.Name)
		}
	}
	if res.Extra != "" {
		c = append(c, res.Extra)
	}
	return "SELECT " + strings.Join(c, ",") + " FROM " + res.Table + " t"
}

// clean checks one incoming value and returns it as text for SQL (nil = NULL).
func (f *Field) clean(v any) (*string, error) {
	str := func(s string) (*string, error) { return &s, nil }
	miss := badField(f.Name, f.Label+" is required.")
	if v == nil || v == "" {
		if f.Req {
			return nil, miss
		}
		switch f.Kind {
		case "text", "long", "phone", "email", "enum":
			return str("")
		}
		return nil, nil
	}
	switch f.Kind {
	case "text", "long", "phone", "email", "enum", "secret", "ts", "date", "time":
		s, ok := v.(string)
		if !ok {
			return nil, badField(f.Name, f.Label+" must be text.")
		}
		s = strings.TrimSpace(s)
		if s == "" && f.Req {
			return nil, miss
		}
		limit := 500
		if f.Kind == "long" || f.Kind == "secret" {
			limit = 20000
		}
		if len(s) > limit {
			return nil, badField(f.Name, f.Label+" is too long.")
		}
		if strings.ContainsRune(s, 0) {
			return nil, badField(f.Name, f.Label+" has characters that are not allowed.")
		}
		if f.Kind == "enum" && !slices.Contains(f.Enum, s) {
			return nil, badField(f.Name, f.Label+" must be one of the listed options.")
		}
		if f.Kind == "email" && (!strings.Contains(s, "@") || strings.ContainsAny(s, " ,;")) {
			return nil, badField(f.Name, "Enter a valid email address.")
		}
		return str(s)
	case "int", "num", "ref":
		var n float64
		switch x := v.(type) {
		case float64:
			n = x
		case string:
			p, err := strconv.ParseFloat(x, 64)
			if err != nil {
				return nil, badField(f.Name, f.Label+" must be a number.")
			}
			n = p
		default:
			return nil, badField(f.Name, f.Label+" must be a number.")
		}
		if math.IsNaN(n) || math.IsInf(n, 0) || f.Kind != "num" && n != math.Trunc(n) {
			return nil, badField(f.Name, f.Label+" must be a whole number.")
		}
		if (f.Min != 0 || f.Max != 0) && (n < f.Min || n > f.Max) {
			return nil, badField(f.Name, fmt.Sprintf("%s must be between %g and %g.", f.Label, f.Min, f.Max))
		}
		return str(strconv.FormatFloat(n, 'f', -1, 64))
	case "bool":
		b, ok := v.(bool)
		if !ok {
			return nil, badField(f.Name, f.Label+" must be on or off.")
		}
		return str(strconv.FormatBool(b))
	case "json", "tags", "ints":
		if f.Kind != "json" {
			a, ok := v.([]any)
			if !ok {
				return nil, badField(f.Name, f.Label+" must be a list.")
			}
			for _, x := range a {
				_, isS := x.(string)
				_, isN := x.(float64)
				if f.Kind == "tags" && !isS || f.Kind == "ints" && !isN {
					return nil, badField(f.Name, f.Label+" has a value of the wrong type.")
				}
			}
		}
		b, _ := json.Marshal(v)
		return str(string(b))
	}
	return nil, nil
}

func (f *Field) column() (string, string) {
	switch f.Kind {
	case "secret":
		return f.Name + "_enc", "$%d::text"
	case "tags":
		return f.Name, "ARRAY(SELECT jsonb_array_elements_text($%d::text::jsonb))"
	case "ints":
		return f.Name, "ARRAY(SELECT jsonb_array_elements_text($%d::text::jsonb)::int)"
	}
	return f.Name, "$%d::text::" + casts[f.Kind]
}

func (s *Server) within(r *http.Request, id *Ident, res *Resource, fn func(pgx.Tx) error) error {
	if res.Platform {
		return pgx.BeginFunc(r.Context(), s.DB.Sys, fn)
	}
	return s.tenant(r, id, fn)
}

func (s *Server) res(r *http.Request, id *Ident, write bool) (*Resource, error) {
	res := s.resOf(r.Context(), id, r.PathValue("res"))
	if res == nil {
		return nil, notFound()
	}
	p := res.View
	if write {
		p = res.Edit
	}
	if res.Platform {
		p = "super"
	}
	if !id.hasRes(res) {
		return nil, forbidden()
	}
	return res, id.allow(p)
}

func (id *Ident) hasRes(res *Resource) bool { return res.Module == "" || id.moduleOn(res.Module) }

// where turns the search and the filters of a list address into SQL.
func (s *Server) where(r *http.Request, id *Ident, res *Resource) (where []string, args []any, own []customField, err error) {
	q := r.URL.Query()
	args = []any{}
	arg := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(len(args)) }
	where = []string{"true"}
	if res.Where != "" {
		where = append(where, res.Where)
	}
	if t := strings.TrimSpace(q.Get("q")); t != "" && len(res.Search) > 0 {
		p := arg("%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(t) + "%")
		or := []string{}
		for _, c := range res.Search {
			or = append(or, "t."+c+" ILIKE "+p)
		}
		for _, c := range res.Find {
			or = append(or, c+" ILIKE "+p)
		}
		where = append(where, "("+strings.Join(or, " OR ")+")")
	}
	for k, v := range q {
		n, ok := strings.CutPrefix(k, "f.")
		if m := res.Marks[v[0]]; ok && n == "is" && m != "" {
			where = append(where, "("+strings.ReplaceAll(m, ":me", itoa(id.User))+")")
			continue
		}
		f := res.field(n)
		if !ok || f == nil || f.Kind == "secret" || f.Kind == "virtual" || v[0] == "" {
			continue
		}
		n = f.sql()
		switch {
		case v[0] == "null":
			where = append(where, n+" IS NULL")
		case v[0] == "notnull":
			where = append(where, n+" IS NOT NULL")
		case v[0] == "me" && f.Kind == "ref":
			where = append(where, n+"="+arg(id.User))
		case f.Kind == "enum" && v[0][0] == '!':
			where = append(where, n+"::text <> "+arg(v[0][1:]))
		case f.Kind == "enum" && strings.Contains(v[0], ","): // any of several
			where = append(where, n+"::text = ANY(string_to_array("+arg(v[0])+",','))")
		case f.Kind == "tags":
			where = append(where, arg(v[0])+"::text = ANY("+n+")")
		default:
			where = append(where, n+"::text = "+arg(v[0]))
		}
	}
	conds, err := parseConds(q.Get("w"))
	if err != nil {
		return nil, nil, nil, err
	}
	if res.field("custom") != nil && !res.Platform {
		if own, err = s.customFields(r.Context(), s.DB.Sys, id.Company); err != nil {
			return nil, nil, nil, err
		}
	}
	if len(conds) > 0 {
		more, err := res.filter(conds, own, id.User, s.zone(r.Context(), id.Company), arg)
		if err != nil {
			return nil, nil, nil, err
		}
		where = append(where, more...)
	}
	return where, args, own, nil
}

func (s *Server) list(r *http.Request, id *Ident) (any, error) {
	res, err := s.res(r, id, false)
	if err != nil {
		return nil, err
	}
	where, args, own, err := s.where(r, id, res)
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	order := res.Order
	if order == "" {
		order = "t.id DESC"
	}
	if so := q.Get("sort"); so != "" {
		name, desc := strings.CutPrefix(so, "-")
		if c, _ := res.column(name, own); c != "" && strings.HasPrefix(name, "custom.") {
			order = c + map[bool]string{true: " DESC NULLS LAST", false: " ASC NULLS LAST"}[desc] + ", t.id DESC"
		} else if f := res.field(name); f != nil && f.Kind != "secret" && f.Kind != "virtual" {
			order = f.sql() + map[bool]string{true: " DESC NULLS LAST", false: " ASC NULLS LAST"}[desc] + ", t.id DESC"
		}
	}
	size, _ := strconv.Atoi(q.Get("size"))
	if size < 1 || size > 500 {
		size = 50
	}
	page, _ := strconv.Atoi(q.Get("page"))
	page = min(max(page, 1), 1_000_000)
	w := " WHERE " + strings.Join(where, " AND ")
	var total int64
	var rows json.RawMessage
	err = s.within(r, id, res, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), "SELECT count(*) FROM "+res.Table+" t"+w, args...).Scan(&total); err != nil {
			return err
		}
		rows, err = db.List(r.Context(), tx, res.selectWith(own)+w+" ORDER BY "+order+fmt.Sprintf(" LIMIT %d OFFSET %d", size, (page-1)*size), args...)
		return err
	})
	return M{"rows": rows, "total": total}, err
}

func (s *Server) get(r *http.Request, id *Ident) (any, error) {
	res, err := s.res(r, id, false)
	if err != nil {
		return nil, err
	}
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var out json.RawMessage
	err = s.within(r, id, res, func(tx pgx.Tx) error {
		w := " WHERE t.id=$1"
		if res.Where != "" {
			w += " AND " + res.Where
		}
		out, err = db.One(r.Context(), tx, res.selectWith(s.ownOf(r.Context(), id, res))+w, n)
		return err
	})
	return out, err
}

func (s *Server) save(r *http.Request, id *Ident) (any, error) {
	res, err := s.res(r, id, true)
	if err != nil {
		return nil, err
	}
	var row int64
	if r.Method == http.MethodPost {
		if res.NoCreate {
			return nil, notFound()
		}
	} else if row, err = pathID(r, "id"); err != nil {
		return nil, err
	}
	in := map[string]any{}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	return s.saveRow(r, id, res, row, in)
}

// saveRow adds a row (row 0) or changes one.
func (s *Server) saveRow(r *http.Request, id *Ident, res *Resource, row int64, in map[string]any) (any, error) {
	h := &hook{S: s, R: r, ID: id, Vals: map[string]any{}, New: row == 0, Row: row, Out: M{}}
	var out json.RawMessage
	err := s.within(r, id, res, func(tx pgx.Tx) error {
		h.Tx = tx
		for i := range res.Fields {
			f := &res.Fields[i]
			v, given := in[f.Name]
			if f.Read || f.Once && !h.New {
				continue
			}
			if !given {
				if !h.New {
					continue
				}
				if d := companyDefault(h, f); d != nil {
					v = d
				} else if f.Default != nil {
					v = f.Default
				} else if !f.Req {
					continue
				}
			}
			if f.Kind == "virtual" {
				h.Vals[f.Name] = v
				continue
			}
			if f.Kind == "secret" && (v == nil || v == "") { // blank keeps the stored secret
				if h.New && f.Req {
					return badField(f.Name, f.Label+" is required.")
				}
				continue
			}
			c, err := f.clean(normalizeDefault(v))
			if err != nil {
				return err
			}
			if c == nil {
				if f.Kind == "ref" || f.Kind == "ts" || f.Kind == "date" || f.Null {
					h.Vals[f.Name] = nil
				} // other empty values keep the column default
				continue
			}
			if f.Kind == "ref" {
				// Foreign keys ignore row-level security, so check that this company may use the target.
				tbl, only := f.Ref, "true"
				if t := resources[f.Ref]; t != nil {
					tbl, only = t.Table, first(t.Where, only)
				}
				var ok bool
				if err := tx.QueryRow(r.Context(), "SELECT exists(SELECT 1 FROM "+tbl+" t WHERE t.id=$1::text::bigint AND ("+only+"))", *c).Scan(&ok); err != nil {
					return err
				}
				if !ok {
					return badField(f.Name, f.Label+": that item does not exist.")
				}
			}
			if t := resources[f.Ref]; f.Kind == "ints" && t != nil {
				// What was deleted, or belongs to another company, drops out of the list.
				if err := tx.QueryRow(r.Context(), "SELECT coalesce(jsonb_agg(x.v ORDER BY x.n),'[]')::text FROM jsonb_array_elements($1::text::jsonb) WITH ORDINALITY x(v,n) WHERE x.v::text::numeric IN (SELECT t.id FROM "+t.Table+" t WHERE "+first(t.Where, "true")+")", *c).Scan(c); err != nil {
					return err
				}
			}
			h.Vals[f.Name] = *c
		}
		if err := checkCustom(h, res.Name); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), "SELECT set_config('app.user_id',$1,true),set_config('app.hops',$2,true)", itoa(id.User), strconv.Itoa(id.hops)); err != nil {
			return err
		}
		if id.file.quiet() {
			if _, err := tx.Exec(r.Context(), "SELECT set_config('app.quiet','1',true)"); err != nil {
				return err
			}
		}
		if err := ownFirst(h, res.Name); err != nil {
			return err
		}
		if res.Before != nil {
			if err := res.Before(h); err != nil {
				return err
			}
		}
		cols, vals, args := []string{}, []string{}, []any{}
		for i := range res.Fields {
			f := &res.Fields[i]
			v, ok := h.Vals[f.Name]
			if !ok || f.Kind == "virtual" {
				continue
			}
			if f.Kind == "secret" {
				v = s.Box.Seal(v.(string))
			}
			col, cast := f.column()
			args = append(args, v)
			cols, vals = append(cols, col), append(vals, fmt.Sprintf(cast, len(args)))
		}
		if h.New {
			if by, ok := h.Vals["created_by"]; ok && res.field("created_by") == nil { // no form has this one, a hook says it
				args = append(args, by)
				cols, vals = append(cols, "created_by"), append(vals, fmt.Sprintf("$%d", len(args)))
			}
			if !res.Platform {
				args = append(args, id.Company)
				cols, vals = append(cols, "company_id"), append(vals, fmt.Sprintf("$%d", len(args)))
			}
			for k, v := range res.Put {
				args = append(args, v)
				cols, vals = append(cols, k), append(vals, fmt.Sprintf("$%d", len(args)))
			}
			if err := tx.QueryRow(r.Context(), "INSERT INTO "+res.Table+"("+strings.Join(cols, ",")+") VALUES("+strings.Join(vals, ",")+") RETURNING id", args...).Scan(&h.Row); err != nil {
				return err
			}
		} else if len(cols) > 0 {
			set := []string{}
			for i := range cols {
				set = append(set, cols[i]+"="+vals[i])
			}
			args = append(args, h.Row)
			w := fmt.Sprintf(" WHERE id=$%d", len(args))
			if res.Where != "" {
				w += " AND " + strings.ReplaceAll(res.Where, "t.", "")
			}
			tag, err := tx.Exec(r.Context(), "UPDATE "+res.Table+" SET "+strings.Join(set, ",")+w, args...)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return notFound()
			}
		}
		if res.After != nil {
			if err := res.After(h); err != nil {
				return err
			}
		}
		if id.file != nil {
			if err := id.file.stamp(h, res); err != nil || id.file.dry {
				return orElse(err, errDry)
			}
		}
		var err error
		out, err = db.One(r.Context(), tx, res.selectWith(s.ownOf(r.Context(), id, res))+" WHERE t.id=$1", h.Row)
		return err
	})
	if err != nil {
		return nil, err
	}
	if res.Done != nil {
		if err = res.Done(h); err != nil {
			return nil, err
		}
	}
	if id.file != nil { // the import says once what it did
		id.file.row = h.Row
		return nil, nil
	}
	changed := []string{}
	for k := range h.Vals {
		changed = append(changed, k)
	}
	slices.Sort(changed)
	s.audit(r, id, map[bool]string{true: "created", false: "changed"}[h.New], res.Name, h.Row, M{"fields": changed})
	s.changed(res.Name, id.Company)
	if len(h.Out) > 0 {
		m := M{}
		json.Unmarshal(out, &m)
		m["once"] = h.Out // the form shows these one time
		for k, v := range h.Out {
			m[k] = v
		}
		return m, nil
	}
	return out, nil
}

func normalizeDefault(v any) any {
	switch x := v.(type) {
	case int:
		return float64(x)
	case []string:
		a := make([]any, len(x))
		for i := range x {
			a[i] = x[i]
		}
		return a
	case []int:
		a := make([]any, len(x))
		for i := range x {
			a[i] = float64(x[i])
		}
		return a
	}
	return v
}

func (s *Server) remove(r *http.Request, id *Ident) (any, error) {
	res, err := s.res(r, id, true)
	if err != nil {
		return nil, err
	}
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	bin, err := s.removeRow(r, id, res, n)
	if err != nil || bin == 0 {
		return nil, err
	}
	return M{"bin": []int64{bin}}, nil
}

// removeRow deletes one row. It gives the number under which it lies in the recycle bin, or 0.
func (s *Server) removeRow(r *http.Request, id *Ident, res *Resource, n int64) (int64, error) {
	if res.NoDelete {
		return 0, bad("This item cannot be deleted.")
	}
	var bin int64
	err := s.within(r, id, res, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), "SELECT set_config('app.user_id',$1,true),set_config('app.quiet',$2,true)", itoa(id.User), map[bool]string{true: "1"}[id.file.quiet()]); err != nil {
			return err
		}
		if id.see != "" { // the recycle bin works with the rights of the server
			var there bool
			if tx.QueryRow(r.Context(), "SELECT true FROM "+res.Table+" WHERE id=$1", n).Scan(&there); !there {
				return notFound()
			}
		}
		var err error
		if bin, err = s.binTake(r.Context(), tx, id, res, n); err != nil {
			return err
		}
		if res.Remove != nil {
			if err := res.Remove(&hook{S: s, R: r, ID: id, Tx: tx, Row: n}); err != nil {
				return err
			}
		}
		w := ""
		if res.Where != "" {
			w = " AND " + strings.ReplaceAll(res.Where, "t.", "")
		}
		tag, err := tx.Exec(r.Context(), "DELETE FROM "+res.Table+" WHERE id=$1"+w, n)
		if err == nil && tag.RowsAffected() == 0 {
			return notFound()
		}
		return err
	})
	if err != nil {
		return 0, err
	}
	if res.Done != nil {
		if err = res.Done(&hook{S: s, R: r, ID: id, Row: n}); err != nil {
			return 0, err
		}
	}
	if id.file != nil {
		return bin, nil
	}
	s.audit(r, id, "deleted", res.Name, n, nil)
	s.changed(res.Name, id.Company)
	if bin > 0 {
		s.changed("bin", id.Company)
	}
	return bin, nil
}
