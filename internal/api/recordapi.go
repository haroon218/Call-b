package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The public API for own record types. A type is named without its x_, a field by its key.

func (s *Server) recordAPI() {
	find := func(r *http.Request, k *apiKey) (*Ident, *Resource, []customField, error) {
		id := s.engine(r.Context(), k.Company, "API: "+k.Name, 0)
		t := s.recordType(r.Context(), k.Company, "x_"+r.PathValue("type"))
		if t == nil {
			return nil, nil, nil, &Err{404, "not_found", "There is no such kind of record. GET /v1/record-types lists them.", ""}
		}
		res := t.resource(id)
		own, err := s.customFields(r.Context(), s.DB.Sys, k.Company)
		return id, res, own, err
	}
	show := func(res *Resource, own []customField, x map[string]any) M {
		out := M{}
		for _, k := range []string{"id", "title", "step", "created_at", "updated_at"} {
			if v, ok := x[k]; ok {
				out[k] = v
			}
		}
		if res.field("ref") != nil {
			out["number"] = x["ref"]
		}
		tie := func(v, label any) any {
			if v == nil {
				return nil
			}
			return M{"id": v, "name": label}
		}
		for k, n := range map[string]string{"contact_id": "contact", "org_id": "company", "owner_id": "owner"} {
			if res.field(k) != nil {
				out[n] = tie(x[k], x[k+"_label"])
			}
		}
		custom, _ := x["custom"].(map[string]any)
		names, _ := x["custom_labels"].(map[string]any)
		fs := M{}
		for _, c := range own {
			if c.Entity == res.Name {
				if fs[c.Key] = custom[c.Key]; c.Kind == "person" || c.Kind == "record" {
					fs[c.Key] = tie(custom[c.Key], names[c.Key])
				}
			}
		}
		out["fields"] = fs
		return out
	}
	one := func(r *http.Request, id *Ident, res *Resource, own []customField, n int64) (any, error) {
		var x map[string]any
		err := s.tenant(r, id, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), "SELECT row_to_json(x) FROM ("+res.selectWith(own)+" WHERE t.id=$1 AND "+res.Where+") x", n).Scan(&x)
		})
		if err != nil {
			return nil, notFound()
		}
		return show(res, own, x), nil
	}
	s.v1("GET /v1/record-types", "records", func(r *http.Request, k *apiKey) (any, error) {
		types, err := s.recordTypes(r.Context(), k.Company)
		if err != nil {
			return nil, err
		}
		own, err := s.customFields(r.Context(), s.DB.Sys, k.Company)
		out := []M{}
		for _, t := range types {
			fs := []M{}
			for _, c := range own {
				if c.Entity == t.Key {
					x := M{"key": c.Key, "name": c.Name, "kind": c.Kind, "required": c.Required}
					if len(c.Options) > 0 {
						x["options"] = c.Options
					}
					if c.Target != "" {
						x["leads_to"] = strings.TrimPrefix(c.Target, "x_")
					}
					fs = append(fs, x)
				}
			}
			steps := []M{}
			for _, y := range t.Steps {
				steps = append(steps, M{"key": y.Key, "name": y.Name, "done": y.Done})
			}
			out = append(out, M{"type": strings.TrimPrefix(t.Key, "x_"), "name": t.Name, "one": t.One, "steps": steps, "fields": fs})
		}
		return M{"record_types": out}, err
	})
	s.v1("GET /v1/records/{type}", "records", func(r *http.Request, k *apiKey) (any, error) {
		id, res, own, err := find(r, k)
		if err != nil {
			return nil, err
		}
		q, args := r.URL.Query(), []any{}
		arg := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(len(args)) }
		where := []string{res.Where, "t.id>" + arg(atoi(q.Get("after")))}
		conds := []cond{}
		for name, v := range q {
			switch name {
			case "after", "limit":
			case "changed_since":
				t, err := time.Parse(time.RFC3339, v[0])
				if err != nil {
					return nil, badField(name, "Write the time like 2026-05-31T09:00:00Z.")
				}
				where = append(where, "t.updated_at>="+arg(t))
			case "q":
				p := arg("%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(v[0]) + "%")
				where = append(where, "(t.title ILIKE "+p+" OR t.custom::text ILIKE "+p+")")
			default:
				if res.field(name) == nil {
					name = "custom." + name
				}
				conds = append(conds, cond{name, "is", v[0]})
			}
		}
		w, err := res.filter(conds, own, 0, "UTC", arg)
		if err != nil {
			return nil, &Err{400, "filter", "There is no such field, or the value does not fit it.", ""}
		}
		limit := int64(100)
		if n := atoi(q.Get("limit")); n > 0 && n < 100 {
			limit = n
		}
		out := []M{}
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			rows, err := tx.Query(r.Context(), "SELECT row_to_json(x) FROM ("+res.selectWith(own)+" WHERE "+strings.Join(append(where, w...), " AND ")+" ORDER BY t.id LIMIT "+itoa(limit)+") x", args...)
			if err != nil {
				return err
			}
			l, err := pgx.CollectRows(rows, pgx.RowTo[map[string]any])
			for _, x := range l {
				out = append(out, show(res, own, x))
			}
			return err
		})
		return M{"records": out}, err
	})
	s.v1("GET /v1/records/{type}/{id}", "records", func(r *http.Request, k *apiKey) (any, error) {
		id, res, own, err := find(r, k)
		if err != nil {
			return nil, err
		}
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return one(r, id, res, own, n)
	})
	save := func(r *http.Request, k *apiKey) (any, error) {
		id, res, own, err := find(r, k)
		if err != nil {
			return nil, err
		}
		in := map[string]any{}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		match, _ := in["match"].(string)
		delete(in, "match")
		vals := map[string]string{}
		put := func(k string, v any) {
			switch k {
			case "contact", "owner":
				k += "_id"
			case "company":
				k = "org_id"
			}
			if l, ok := v.([]any); ok {
				t := []string{}
				for _, x := range l {
					t = append(t, plain(x))
				}
				v = strings.Join(t, "|")
			}
			vals[k] = plain(v)
		}
		for k, v := range in {
			if m, ok := v.(map[string]any); ok && k == "fields" {
				for f, x := range m {
					put("custom."+f, x)
				}
			} else {
				put(k, v)
			}
		}
		var row int64
		if r.Method == http.MethodPatch {
			if row, err = pathID(r, "id"); err != nil {
				return nil, err
			}
		}
		var full map[string]any
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			var was map[string]any
			if match != "" && row == 0 { // the same value in this field: that record is changed
				name := match
				if res.field(name) == nil {
					name = "custom." + strings.TrimPrefix(match, "custom.")
				}
				col, _ := res.column(name, own)
				if col == "" || vals[name] == "" {
					return badField("match", "Name a field that is in the request.")
				}
				if tx.QueryRow(r.Context(), "SELECT t.id FROM records t WHERE "+res.Where+" AND lower(("+col+")::text)=lower($1) ORDER BY t.id LIMIT 1", vals[name]).Scan(&row) != nil {
					row = 0
				}
			}
			if row != 0 && tx.QueryRow(r.Context(), "SELECT t.custom FROM records t WHERE t.id=$1 AND "+res.Where, row).Scan(&was) != nil {
				return notFound()
			}
			full, err = s.rowIn(r.Context(), tx, id.Company, res, own, vals, was)
			return err
		})
		if err != nil {
			return nil, err
		}
		out, err := s.saveRow(r, id, res, row, full)
		if err != nil {
			return nil, err
		}
		var made struct{ ID int64 }
		b, _ := json.Marshal(out)
		json.Unmarshal(b, &made)
		x, err := one(r, id, res, own, made.ID)
		if m, ok := x.(M); ok {
			m["created"] = row == 0
		}
		return x, err
	}
	s.v1("POST /v1/records/{type}", "records", save)
	s.v1("PATCH /v1/records/{type}/{id}", "records", save)
	s.v1("DELETE /v1/records/{type}/{id}", "records", func(r *http.Request, k *apiKey) (any, error) {
		id, res, _, err := find(r, k)
		if err != nil {
			return nil, err
		}
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		_, err = s.removeRow(r, id, res, n)
		return M{"ok": true}, err
	})
	s.v1("POST /v1/records/{type}/{id}/notes", "records", func(r *http.Request, k *apiKey) (any, error) {
		id, res, _, err := find(r, k)
		if err != nil {
			return nil, err
		}
		n, err := pathID(r, "id")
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
		return M{"ok": true}, s.tenant(r, id, func(tx pgx.Tx) error {
			t, err := tx.Exec(r.Context(), "INSERT INTO record_log(company_id,record_id,kind,body,auto) SELECT t.company_id,t.id,'note',$2,true FROM records t WHERE t.id=$1 AND "+res.Where, n, in.Text)
			if err == nil && t.RowsAffected() == 0 {
				return notFound()
			}
			return err
		})
	})
}
