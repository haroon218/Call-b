package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// Who sees which customers and records. A role sees everything, what its teams have, or only its own.
// The database applies it (083_teams.sql): every question of a person carries their limits, so no page can forget it.

// seeKinds are what a role can be limited in, and the tables with an owner that go with each.
var seeKinds = []string{"contacts", "deals", "tickets", "chats", "calls"}

// seeOwner is the column of the person who has a record, for the kinds that get their maker as owner.
var seeOwner = map[string][2]string{"contacts": {"contacts", "owner_id"}, "organizations": {"contacts", "owner_id"}, "deals": {"deals", "owner_id"}, "tasks": {"contacts", "assignee_id"}}

type seeRule struct {
	Contacts, Deals, Tickets, Chats, Calls string
	Free, Help                             *bool
}

func (x *seeRule) of(kind string) string {
	return map[string]string{"contacts": x.Contacts, "deals": x.Deals, "tickets": x.Tickets, "chats": x.Chats, "calls": x.Calls}[kind]
}
func (x *seeRule) limits() bool {
	return slices.ContainsFunc(seeKinds, func(k string) bool { return x.of(k) == "own" || x.of(k) == "team" })
}

func seeRank(v string) int { return map[string]int{"own": 1, "team": 2}[v] }

// checkSees looks at what a role is going to see. Nobody can give a role more than they see themselves.
func checkSees(h *hook) error {
	v, ok := h.Vals["sees"].(string)
	if !ok {
		return nil
	}
	var x seeRule
	d := json.NewDecoder(strings.NewReader(v))
	d.DisallowUnknownFields()
	if d.Decode(&x) != nil {
		return badField("sees", "Choose what this role sees.")
	}
	for _, k := range seeKinds {
		if !slices.Contains([]string{"", "own", "team", "all"}, x.of(k)) {
			return badField("sees", "Choose own, team or all.")
		}
		if have, _ := h.ID.sees[k].(string); have != "" && (seeRank(x.of(k)) == 0 || seeRank(x.of(k)) > seeRank(have)) {
			return badField("sees", "You can only let a role see what you see yourself.")
		}
	}
	return nil
}

// teamPeople finds the teams somebody belongs to, with the teams below those they lead, and who works in them.
const teamPeople = `WITH RECURSIVE t AS (SELECT id,people,lead_id,lead_id IS NOT DISTINCT FROM $2::bigint AS down FROM teams WHERE company_id=$1 AND (lead_id=$2 OR $2=ANY(people))
	UNION SELECT c.id,c.people,c.lead_id,true FROM teams c JOIN t ON c.parent_id=t.id AND t.down)
	SELECT coalesce((SELECT array_agg(DISTINCT id) FROM t),'{}'),coalesce((SELECT array_agg(DISTINCT p) FROM t,unnest(people||lead_id) p WHERE p IS NOT NULL),'{}')`

func (s *Server) loadSees(ctx context.Context, id *Ident) error {
	var raw []byte
	if err := s.DB.Sys.QueryRow(ctx, "SELECT sees FROM roles WHERE id=$1", id.Role).Scan(&raw); err != nil {
		return err
	}
	var x seeRule
	if json.Unmarshal(raw, &x) != nil || !x.limits() {
		return nil
	}
	var teams, team, desks []int64
	if err := s.DB.Sys.QueryRow(ctx, teamPeople, id.Company, id.User).Scan(&teams, &team); err != nil {
		return err
	}
	if err := s.DB.Sys.QueryRow(ctx, "SELECT coalesce(array_agg(id),'{}') FROM ticket_teams WHERE company_id=$1 AND (lead_id=$2 OR $2=ANY(people))", id.Company, id.User).Scan(&desks); err != nil {
		return err
	}
	free, help := x.Free == nil || *x.Free, x.Help == nil || *x.Help
	see := M{"me": id.User, "teams": teams, "help": help}
	id.sees = M{"free": free, "help": help}
	for _, k := range seeKinds {
		way := x.of(k)
		if seeRank(way) == 0 {
			continue
		}
		l := []int64{id.User}
		if way == "team" {
			for _, p := range team {
				if p != id.User {
					l = append(l, p)
				}
			}
		}
		if free {
			l = append(l, 0) // what nobody has yet
		}
		see[k], id.sees[k] = l, way
	}
	if x.Tickets == "team" {
		see["desks"] = desks
	}
	b, err := json.Marshal(see)
	id.see = string(b)
	return err
}

// limit gives the limits of a person to a transaction.
func (id *Ident) limit(ctx context.Context, tx pgx.Tx) error {
	if id.see == "" || id.system || id.key {
		return nil
	}
	_, err := tx.Exec(ctx, "SELECT set_config('app.see',$1,true),set_config('app.passed','',true)", id.see)
	return err
}

// tenantAs runs fn in a transaction that sees what this person may see.
func (s *Server) tenantAs(ctx context.Context, id *Ident, fn func(pgx.Tx) error) error {
	return s.DB.Tenant(ctx, id.Company, func(tx pgx.Tx) error {
		if err := id.limit(ctx, tx); err != nil {
			return err
		}
		return fn(tx)
	})
}

// sees says whether a person may see one record. It is for the places that work with the rights of the server.
func (s *Server) sees(ctx context.Context, id *Ident, table string, row int64) bool {
	if id.see == "" || id.system || id.key {
		return true
	}
	var ok bool
	s.tenantAs(ctx, id, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+pgx.Identifier{table}.Sanitize()+" WHERE id=$1)", row).Scan(&ok)
	})
	return ok
}

// seePaths are the pages of one record, for messages that lead there.
var seePaths = map[string]string{"faxes": "faxes", "quotes": "quotes", "documents": "papers", "customer-invoices": "bills", "deals": "deals", "tickets": "tickets", "contacts": "contacts", "companies": "organizations"}

// maySee keeps live messages about customers away from people who do not see those customers.
func (s *Server) maySee(id *Ident, typ string, data any, ask bool) (ok, sure bool) {
	m, is := data.(M)
	if id.see == "" || !is {
		return true, true
	}
	table, row := "", int64(0)
	switch {
	case typ == "inbox" || typ == "inbox.typing":
		table, row = "conversations", rowOf(m["id"])
	case rowOf(m["conversation_id"]) != 0:
		table, row = "conversations", rowOf(m["conversation_id"])
	case rowOf(m["contact_id"]) != 0:
		table, row = "contacts", rowOf(m["contact_id"])
	case typ == "ticket":
		table, row = "tickets", rowOf(m["id"])
	default:
		p, _ := m["path"].(string)
		if p == "" {
			p, _ = m["link"].(string)
		}
		if l := strings.Split(strings.Trim(p, "/"), "/"); len(l) > 1 {
			table, row = seePaths[l[0]], atoi(l[1])
		}
	}
	if table == "" || row == 0 {
		return true, true
	}
	if !ask {
		return false, false
	}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	return s.sees(ctx, id, table, row), true
}

func rowOf(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case *int64:
		return deref(x)
	case int:
		return int64(x)
	}
	return 0
}

// ownFirst makes the person who adds a record its owner when they would not see it otherwise, and says who has a customer already.
func ownFirst(h *hook, res string) error {
	way, ok := seeOwner[res]
	if !ok || h.ID.see == "" || h.ID.system || h.ID.key || h.ID.sees[way[0]] == nil {
		return nil
	}
	if v, given := h.Vals[way[1]]; h.New && (!given || v == nil) {
		h.Vals[way[1]] = itoa(h.ID.User)
	}
	if res != "contacts" || h.Vals["phone"] == nil && h.Vals["email"] == nil {
		return nil
	}
	name, err := h.S.takenBy(h.R.Context(), h.ID, NormPhone(h.str("phone"), h.S.country(h)), h.str("email"), h.Row)
	if err != nil || name == "" {
		return err
	}
	field := "phone"
	if h.str("phone") == "" {
		field = "email"
	}
	return badField(field, "This customer is already with "+name+". Ask them to share the contact with you.")
}

// takenBy finds the colleague who has this customer, when the person who asks does not see that.
func (s *Server) takenBy(ctx context.Context, id *Ident, phone, email string, but int64) (string, error) {
	if id.see == "" || id.system || id.key || phone == "" && email == "" {
		return "", nil
	}
	var row int64
	var name string
	err := s.DB.Sys.QueryRow(ctx, `SELECT k.id,coalesce(u.name,'a colleague') FROM contacts k LEFT JOIN users u ON u.id=k.owner_id WHERE k.company_id=$1 AND k.id<>$4 AND ($2<>'' AND (k.phone_norm=$2 OR k.alt_norm=$2) OR $3<>'' AND lower(k.email)=lower($3)) ORDER BY k.id LIMIT 1`, id.Company, phone, email, but).Scan(&row, &name)
	if db.NotFound(err) {
		return "", nil
	}
	if err != nil || s.sees(ctx, id, "contacts", row) {
		return "", err
	}
	return name, nil
}

func init() {
	define(&Resource{Name: "teams", Label: "Teams", One: "team", Table: "teams", View: "users.view", Edit: "roles.edit", Order: "t.name", Search: []string{"name"}, Empty: "Put people who work together into a team. A role can then see what its team has.",
		Extra: "ARRAY(SELECT u.name FROM users u WHERE u.id=ANY(t.people) AND u.id IS DISTINCT FROM t.lead_id ORDER BY u.name) AS names",
		Fields: []Field{f("name", "Name", "text").R().L(), f("about", "What the team does", "text").L(), f("parent_id", "Part of", "ref").To("teams").L().H("The lead of that team also sees what this team has."), f("lead_id", "Lead", "ref").To("users").L().H("Sees what everybody in the team and in the teams below has."),
			f("people", "People", "ints").To("users").L()},
		Before: func(h *hook) error {
			ctx := h.R.Context()
			h.together("teams", "people", "lead_id")
			var l []int64
			json.Unmarshal([]byte(first(h.str("people"), "[]")), &l)
			if len(l) == 0 && h.str("lead_id") == "" && (h.New || h.Vals["people"] != nil) {
				return badField("people", "Choose at least one person.")
			}
			if n := h.str("name"); n != "" {
				var taken bool
				if err := h.Tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM teams WHERE lower(name)=lower($1) AND id<>$2)", n, h.Row).Scan(&taken); err != nil {
					return err
				} else if taken {
					return badField("name", "There is a team with this name already.")
				}
			}
			if up := h.str("parent_id"); up != "" && !h.New {
				var round bool
				if err := h.Tx.QueryRow(ctx, "WITH RECURSIVE t AS (SELECT id,parent_id FROM teams WHERE id=$1::text::bigint UNION SELECT x.id,x.parent_id FROM teams x JOIN t ON x.id=t.parent_id) SELECT EXISTS (SELECT 1 FROM t WHERE id=$2)", up, h.Row).Scan(&round); err != nil {
					return err
				} else if round {
					return badField("parent_id", "This team would be part of itself.")
				}
			}
			return nil
		},
		Done: func(h *hook) error { h.S.idents.Clear(); return nil }})
}

// shareKinds are the records that can be shared one by one: their table, what is needed to change them, and their name.
var shareKinds = map[string][2]string{"contacts": {"contacts.edit", "name"}, "organizations": {"contacts.edit", "name"}, "deals": {"deals.edit", "title"}, "tickets": {"tickets.edit", "subject"}}

func (s *Server) seesRoutes() {
	h := s.handle
	kind := func(r *http.Request, id *Ident) (string, int64, error) {
		k := r.PathValue("kind")
		x, ok := shareKinds[k]
		if !ok || !id.hasRes(resources[k]) {
			return "", 0, notFound()
		}
		if err := id.allow(x[0]); err != nil {
			return "", 0, err
		}
		n, err := pathID(r, "id")
		if err == nil && !s.sees(r.Context(), id, k, n) {
			err = notFound()
		}
		return k, n, err
	}
	h("GET /api/shares/{kind}/{id}", "", func(r *http.Request, id *Ident) (any, error) {
		k, n, err := kind(r, id)
		if err != nil {
			return nil, err
		}
		out := M{}
		err = s.DB.Tenant(r.Context(), id.Company, func(tx pgx.Tx) (err error) {
			if out["rows"], err = db.List(r.Context(), tx, `SELECT x.id,x.user_id,x.team_id,coalesce(u.name,t.name) AS name,x.team_id IS NOT NULL AS team,x.until,x.until<current_date AS over,x.note,(SELECT name FROM users b WHERE b.id=x.by_user_id) AS by,x.at
				FROM record_shares x LEFT JOIN users u ON u.id=x.user_id LEFT JOIN teams t ON t.id=x.team_id WHERE x.kind=$1 AND x.row_id=$2 ORDER BY x.at`, k, n); err != nil {
				return
			}
			// With a role that sees everything nobody needs a share: then the box stays away.
			var on bool
			err = tx.QueryRow(r.Context(), "SELECT EXISTS (SELECT 1 FROM roles WHERE sees->>'contacts' IN ('own','team') OR sees->>'deals' IN ('own','team') OR sees->>'tickets' IN ('own','team'))").Scan(&on)
			out["on"] = on
			return
		})
		return out, err
	})
	h("GET /api/share-with", "", func(r *http.Request, id *Ident) (any, error) {
		var out json.RawMessage
		err := s.DB.Tenant(r.Context(), id.Company, func(tx pgx.Tx) (err error) {
			out, err = db.List(r.Context(), tx, "SELECT * FROM (SELECT 'team' AS kind,id,name FROM teams UNION ALL SELECT 'user',id,name FROM users WHERE status='active' AND client_id IS NULL AND NOT is_super AND id<>$1) x ORDER BY kind,name", id.User)
			return
		})
		return out, err
	})
	h("POST /api/shares/{kind}/{id}", "", func(r *http.Request, id *Ident) (any, error) {
		k, n, err := kind(r, id)
		if err != nil {
			return nil, err
		}
		var in struct {
			User  *int64 `json:"user_id"`
			Team  *int64 `json:"team_id"`
			Until string `json:"until"`
			Note  string `json:"note"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if (in.User == nil) == (in.Team == nil) {
			return nil, badField("who", "Choose a person or a team.")
		}
		if in.Until != "" {
			if d, err := time.Parse(time.DateOnly, in.Until); err != nil || d.Before(time.Now().AddDate(0, 0, -1)) {
				return nil, badField("until", "Choose a day from today on.")
			}
		}
		if len([]rune(in.Note)) > 300 {
			return nil, badField("note", "Use at most 300 characters.")
		}
		var title string
		var tell []int64
		err = s.DB.Tenant(r.Context(), id.Company, func(tx pgx.Tx) error {
			ctx := r.Context()
			q, a := "SELECT ARRAY[id] FROM users WHERE id=$1 AND client_id IS NULL", in.User
			if in.Team != nil {
				q, a = "SELECT ARRAY(SELECT DISTINCT p FROM unnest(people||lead_id) p WHERE p IS NOT NULL) FROM teams WHERE id=$1", in.Team
			}
			if err := tx.QueryRow(ctx, q, a).Scan(&tell); db.NotFound(err) {
				return badField("who", "This person or team does not exist.")
			} else if err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, "SELECT "+shareKinds[k][1]+" FROM "+k+" WHERE id=$1", n).Scan(&title); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO record_shares(company_id,kind,row_id,user_id,team_id,until,note,by_user_id) VALUES($1,$2,$3,$4,$5,nullif($6,'')::date,$7,$8)
				ON CONFLICT (company_id,kind,row_id,coalesce(user_id,0),coalesce(team_id,0)) DO UPDATE SET until=excluded.until,note=excluded.note,by_user_id=excluded.by_user_id,at=now()`, id.Company, k, n, in.User, in.Team, in.Until, strings.TrimSpace(in.Note), null(id.User))
			return err
		})
		if err != nil {
			return nil, err
		}
		for _, u := range tell {
			if u != id.User {
				s.Hub.ToUser(u, "notice", M{"text": id.Name + " shared “" + cutRunes(first(title, "a record"), 80) + "” with you.", "link": recordPath(k, n)})
			}
		}
		s.audit(r, id, "shared", k, n, M{"user_id": in.User, "team_id": in.Team, "until": in.Until})
		return nil, nil
	})
	h("DELETE /api/shares/{kind}/{id}/{share}", "", func(r *http.Request, id *Ident) (any, error) {
		k, n, err := kind(r, id)
		if err != nil {
			return nil, err
		}
		err = s.DB.Tenant(r.Context(), id.Company, func(tx pgx.Tx) error {
			tag, err := tx.Exec(r.Context(), "DELETE FROM record_shares WHERE id=$1 AND kind=$2 AND row_id=$3", atoi(r.PathValue("share")), k, n)
			if err == nil && tag.RowsAffected() == 0 {
				return notFound()
			}
			return err
		})
		if err == nil {
			s.audit(r, id, "stopped sharing", k, n, nil)
		}
		return nil, err
	})
	// Why somebody sees what they see: for the page of a role and for questions of the team.
	h("GET /api/sees", "self", func(r *http.Request, id *Ident) (any, error) { return M{"sees": id.sees}, nil })
}

// seeTables are the pages about one record: the part of the address before its number, and the table it is in.
// Most of them read the record with the limits of the person anyway. This closes those that work with the rights of the server.
var seeTables = map[string]string{"contacts": "contacts", "organizations": "organizations", "deals": "deals", "tickets": "tickets", "inbox": "conversations", "chat-draft": "conversations", "wa-chat": "conversations",
	"calls": "calls", "recordings": "recordings", "quotes": "quotes", "papers": "papers", "faxes": "faxes", "bills": "bills", "bill-plans": "bill_plans", "files": "record_files", "qa-reviews": "qa_reviews", "email": "emails", "inbox/media": "messages", "messages/hear": "messages"}

type seePath struct{ table, key string }

// seeRoute finds the table that an address is about, and the name of the number in it.
func seeRoute(pattern string) seePath {
	_, p, _ := strings.Cut(pattern, " /api/")
	at, rest, ok := strings.Cut(p, "/{")
	key, _, end := strings.Cut(rest, "}")
	if !ok || !end || seeTables[at] == "" {
		return seePath{}
	}
	return seePath{seeTables[at], key}
}

func (s *Server) seesPath(r *http.Request, id *Ident, p seePath) error {
	if p.table == "" || id.see == "" {
		return nil
	}
	if n := atoi(r.PathValue(p.key)); n > 0 && !s.sees(r.Context(), id, p.table, n) {
		return notFound()
	}
	return nil
}
