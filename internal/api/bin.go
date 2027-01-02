package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/haroon218/call-b/internal/db"
)

// Recycle bin: what people delete by hand can come back for some days, with all that went with it.

const binSee = "bin.use"

// binKinds is what goes into the bin. Things that live in the telephone exchange, at Meta or at a mail service too are not in it:
// they were taken away there, and a row in our database would only look as if they were back.
var binKinds = []string{"contacts", "organizations", "deals", "tasks", "tickets", "notes", "products", "quotes", "quote_templates", "papers", "paper_templates", "price_lists", "bills", "bill_plans", "records", "orders", "callbacks",
	"flows", "flow_values", "dispositions", "call_links", "break_reasons", "phonebook", "blocked_numbers", "qa_forms", "call_words", "data_words", "practice_cases", "practice_plans", "journeys", "areas", "visit_kinds", "visit_rhythms", "projects", "project_templates", "schedules",
	"campaigns", "dial_lists", "dial_rules", "robocall_templates", "order_paths", "order_offers",
	"saved_replies", "chat_labels", "chat_rules", "chat_forms", "chat_services", "chat_shops", "ai_agents", "ai_actions", "ai_routes", "phone_agents", "kb_sources",
	"email_texts", "mail_designs", "segments", "sequences", "outreach", "landing_pages", "web_forms", "site_boxes", "web_invites", "surveys", "coupons", "point_rules", "reward_ways", "reward_gifts", "reward_levels", "mentions", "mkt_plans", "mkt_costs",
	"blog_posts", "blog_topics", "blog_authors", "blog_moves", "help_articles", "help_topics", "help_notes",
	"custom_fields", "lost_reasons", "ticket_kinds", "ticket_teams", "ticket_targets", "ticket_rules", "automations", "report_mails", "alert_rules", "targets", "comm_plans", "teams", "booking_pages", "lead_rules"}

func (s *Server) binTake(ctx context.Context, tx pgx.Tx, id *Ident, res *Resource, n int64) (int64, error) {
	if id.Company == 0 || !slices.Contains(binKinds, res.Name) && !isOwnType(res.Name) {
		return 0, nil
	}
	return s.binPut(ctx, tx, id, res.Name, res.Table, n)
}

// binPut keeps a row that the same transaction deletes next. 0 means that the company keeps nothing.
func (s *Server) binPut(ctx context.Context, tx pgx.Tx, id *Ident, res, table string, n int64) (int64, error) {
	var days int
	if err := s.DB.Sys.QueryRow(ctx, "SELECT bin_days FROM companies WHERE id=$1", id.Company).Scan(&days); err != nil || days == 0 {
		return 0, err
	}
	var bin *int64
	err := tx.QueryRow(ctx, "SELECT bin_take($1,$2,$3,$4)", res, table, n, null(id.User)).Scan(&bin)
	return deref(bin), err
}

// binRes finds the kind of a thing in the bin, if this person may work with it.
func (s *Server) binRes(ctx context.Context, id *Ident, name string) (*Resource, bool) {
	if name == "record_files" {
		return &Resource{Name: name, One: "file", Label: "Files"}, id.allow("contacts.edit") == nil || id.allow("deals.edit") == nil || id.allow("tickets.edit") == nil
	}
	res := s.resOf(ctx, id, name)
	return res, res != nil && id.hasRes(res) && id.allow(res.Edit) == nil
}

func (s *Server) binRoutes() {
	h := s.handle
	h("GET /api/bin", binSee, s.binList)
	h("GET /api/bin/{id}", binSee, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var res, tab string
		if err = s.DB.Sys.QueryRow(r.Context(), "SELECT res,tab FROM bin WHERE id=$1 AND company_id=$2", n, id.Company).Scan(&res, &tab); err != nil {
			return nil, err
		}
		if _, ok := s.binRes(r.Context(), id, res); !ok {
			return nil, notFound()
		}
		return db.List(r.Context(), s.DB.Sys, "SELECT tab,kind,sum(CASE WHEN kind='link' THEN jsonb_array_length(was->'ids') ELSE 1 END)::int AS n FROM bin_rows WHERE bin_id=$1 AND NOT main GROUP BY 1,2 ORDER BY 2 DESC,3 DESC,1", n)
	})
	// Whoever deleted something may take it back, also without the right to see the bin.
	h("POST /api/bin/restore", "", s.binBack)
	h("POST /api/bin/empty", privacyEdit, func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			IDs []int64 `json:"ids"`
			All bool    `json:"all"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if !in.All && len(in.IDs) == 0 {
			return nil, bad("Choose what to delete.")
		}
		t, err := s.DB.Sys.Exec(r.Context(), "DELETE FROM bin WHERE company_id=$1 AND ($2 OR id=ANY($3))", id.Company, in.All, notNil(in.IDs))
		if err != nil {
			return nil, err
		}
		s.audit(r, id, "emptied", "bin", 0, M{"items": t.RowsAffected()})
		s.changed("bin", id.Company)
		return M{"gone": t.RowsAffected()}, nil
	})
	h("PUT /api/bin/days", privacyEdit, func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			Days int `json:"days"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Days < 0 || in.Days > 180 {
			return nil, badField("days", "Choose 0 to 180 days.")
		}
		if _, err := s.DB.Sys.Exec(r.Context(), "UPDATE companies SET bin_days=$2 WHERE id=$1", id.Company, in.Days); err != nil {
			return nil, err
		}
		s.audit(r, id, "changed", "bin", 0, M{"days": in.Days})
		s.binTick(r.Context())
		s.changed("bin", id.Company)
		return M{"ok": true}, nil
	})
}

func (s *Server) binList(r *http.Request, id *Ident) (any, error) {
	ctx, q := r.Context(), r.URL.Query()
	rows, err := s.DB.Sys.Query(ctx, "SELECT res,count(*)::int FROM bin WHERE company_id=$1 GROUP BY 1 ORDER BY 1", id.Company)
	if err != nil {
		return nil, err
	}
	type kind struct {
		Res   string `json:"res"`
		Label string `json:"label"`
		N     int    `json:"n"`
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (k kind, err error) { return k, row.Scan(&k.Res, &k.N) })
	if err != nil {
		return nil, err
	}
	kinds, may, one := []kind{}, []string{}, map[string]string{}
	for _, k := range all {
		if res, ok := s.binRes(ctx, id, k.Res); ok {
			k.Label = res.Label
			kinds, may, one[k.Res] = append(kinds, k), append(may, k.Res), res.One
		}
	}
	want := may
	if x := q.Get("kind"); x != "" {
		want = []string{}
		if slices.Contains(may, x) {
			want = []string{x}
		}
	}
	args := []any{id.Company, want, "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.TrimSpace(q.Get("q"))) + "%", qInt(r, "before", 0, 1<<53)}
	list, err := db.List(ctx, s.DB.Sys, "SELECT b.id,b.res,b.title,b.who,b.at,b.n,b.row_id,b.at+make_interval(days=>c.bin_days) AS until FROM bin b JOIN companies c ON c.id=b.company_id WHERE b.company_id=$1 AND b.res=ANY($2) AND (b.title ILIKE $3 OR b.who ILIKE $3) AND ($4::bigint=0 OR b.id<$4) ORDER BY b.id DESC LIMIT 51", args...)
	if err != nil {
		return nil, err
	}
	var days int
	if err = s.DB.Sys.QueryRow(ctx, "SELECT bin_days FROM companies WHERE id=$1", id.Company).Scan(&days); err != nil {
		return nil, err
	}
	return M{"rows": list, "kinds": kinds, "one": one, "days": days}, nil
}

func (s *Server) binBack(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if len(in.IDs) == 0 || len(in.IDs) > 5000 {
		return nil, bad("Choose what to bring back.")
	}
	slices.Sort(in.IDs) // what was deleted last may hang on what was deleted first, so the newest comes first
	in.IDs = slices.Compact(in.IDs)
	slices.Reverse(in.IDs)
	done, failed, lost, why, last := 0, 0, 0, "", M{}
	for _, n := range in.IDs {
		var res string
		var row, by int64
		err := s.DB.Sys.QueryRow(ctx, "SELECT res,row_id,coalesce(user_id,0) FROM bin WHERE id=$1 AND company_id=$2", n, id.Company).Scan(&res, &row, &by)
		var x struct{ Back, Lost int }
		if err == nil {
			def, ok := s.binRes(ctx, id, res)
			if !ok || by != id.User && id.allow(binSee) != nil {
				return nil, forbidden()
			}
			if err = s.tenant(r, id, func(tx pgx.Tx) error {
				var raw []byte
				if err := tx.QueryRow(ctx, "SELECT bin_give($1)", n).Scan(&raw); err != nil {
					return err
				}
				if raw == nil {
					return notFound()
				}
				return json.Unmarshal(raw, &x)
			}); err == nil && def.Done != nil {
				err = def.Done(&hook{S: s, R: r, ID: id, Row: row})
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			failed++
			if why == "" {
				why = binWhy(err)
			}
			slog.Info("recycle bin", "row", n, "err", err)
			continue
		}
		done++
		lost += x.Lost
		last = M{"res": res, "id": row}
		s.audit(r, id, "restored", res, row, nil)
		s.changed(res, id.Company)
		if res == "comm_plans" {
			commLast.Delete(id.Company) // what happened meanwhile counts too
		}
	}
	if done == 0 {
		return nil, conflict(why)
	}
	s.changed("bin", id.Company)
	return M{"done": done, "failed": failed, "why": why, "lost": lost, "last": last}, nil
}

func binWhy(err error) string {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch {
		case pg.Code == "23505":
			return "Something with the same name, number or address was made since. Change or delete that first."
		case pg.Message == "bin_place" || pg.Code == "23503" || pg.Code == "23502":
			return "It belongs to something that is deleted too. Bring that back first."
		}
	}
	if db.NotFound(err) {
		return "It is no longer in the recycle bin."
	}
	return explain(err).Message
}

// binTick deletes for good what lay long enough. The files go with the hourly sweep, once no row names them.
func (s *Server) binTick(ctx context.Context) {
	s.DB.Sys.Exec(ctx, "DELETE FROM bin b USING companies c WHERE c.id=b.company_id AND b.at<now()-make_interval(days=>c.bin_days)")
}
