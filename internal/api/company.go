package api

import (
	"net/http"
	"strings"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/provision"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// companyPage is everything the platform owner needs about one customer.
func (s *Server) companyPage(r *http.Request, _ *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	ctx, out := r.Context(), M{"modules": Catalog[1:], "brings": brings}
	if out["company"], err = db.One(ctx, s.DB.Sys, resources["companies"].selectSQL()+" WHERE t.id=$1", n); err != nil {
		return nil, notFound()
	}
	q := func(k, sql string) {
		if err == nil {
			out[k], err = db.List(ctx, s.DB.Sys, sql, n)
		}
	}
	q("people", `SELECT u.id,u.name,u.email,u.status,u.last_login_at,u.role_id,ro.name AS role,x.number AS extension FROM users u LEFT JOIN roles ro ON ro.id=u.role_id LEFT JOIN LATERAL (SELECT number FROM extensions x WHERE x.user_id=u.id AND x.enabled ORDER BY id LIMIT 1) x ON true
		WHERE u.company_id=$1 AND u.client_id IS NULL ORDER BY u.status='active' DESC,u.name`)
	q("roles", "SELECT id,name,'agent.use'=ANY(permissions) AS can_call FROM roles WHERE company_id=$1 ORDER BY id")
	q("numbers", "SELECT n.id,n.number,n.label,n.dest_type,t.name AS trunk FROM numbers n LEFT JOIN trunks t ON t.id=n.trunk_id WHERE n.company_id=$1 ORDER BY n.number")
	q("trunks", "SELECT t.id,t.name,t.company_id IS NOT NULL AS own,t.enabled FROM trunks t WHERE t.kind='sip' AND (t.company_id=$1 OR t.company_id IS NULL AND (t.everyone OR EXISTS (SELECT 1 FROM trunk_companies c WHERE c.trunk_id=t.id AND c.company_id=$1))) ORDER BY t.name")
	if err == nil {
		out["money"], err = db.One(ctx, s.DB.Sys, "SELECT billing_on,balance::float8,billing_currency AS currency,(SELECT name FROM rate_decks d WHERE d.id=c.price_deck_id) AS prices FROM companies c WHERE id=$1", n)
	}
	if h := s.PBX.LastHealth(); h != nil {
		out["health"] = h.ForCompany(n)
	}
	return out, err
}

// companyPerson adds a sign-in to a company, with a phone when the role takes calls.
func (s *Server) companyPerson(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	// A new sign-in is a door into the company, so it takes the same permission.
	if e, err := s.entryOf(r.Context(), n, 0); err != nil {
		return nil, err
	} else if e.Why == "" || e.Level != "change" {
		return nil, &Err{403, "need_access", "The company adds its people itself. To do it for them, ask for access with the right to change things.", ""}
	}
	var in struct {
		Name  string `json:"name"`
		Email string `json:"email"`
		Role  int64  `json:"role_id"`
		Phone bool   `json:"phone"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	in.Name, in.Email = strings.TrimSpace(in.Name), strings.TrimSpace(in.Email)
	if in.Name == "" {
		return nil, badField("name", "Name is required.")
	}
	if at := strings.IndexByte(in.Email, '@'); at < 1 || at == len(in.Email)-1 || strings.ContainsAny(in.Email, " <>,") {
		return nil, badField("email", "Enter a valid email address.")
	}
	pw := secure.Token(9)
	var user, ext int64
	var number string
	ctx := r.Context()
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		var most, have int
		if e := tx.QueryRow(ctx, "SELECT max_users,(SELECT count(*) FROM users WHERE company_id=$1 AND status='active' AND client_id IS NULL) FROM companies WHERE id=$1 FOR UPDATE", n).Scan(&most, &have); e != nil {
			return notFound()
		}
		if have >= most {
			return conflict("This company has reached its number of users. Raise the limit first.")
		}
		var ok bool
		if tx.QueryRow(ctx, "SELECT true FROM roles WHERE id=$1 AND company_id=$2", in.Role, n).Scan(&ok); !ok {
			return badField("role_id", "Choose a role.")
		}
		ok = false
		if tx.QueryRow(ctx, "SELECT true FROM users WHERE lower(email)=lower($1)", in.Email).Scan(&ok); ok {
			return badField("email", "Someone already signs in with this address.")
		}
		if e := tx.QueryRow(ctx, "INSERT INTO users(company_id,role_id,name,email,password_hash,must_change_password) VALUES($1,$2,$3,$4,$5,true) RETURNING id", n, in.Role, in.Name, in.Email, secure.HashPassword(pw)).Scan(&user); e != nil {
			return e
		}
		if !in.Phone {
			return nil
		}
		return tx.QueryRow(ctx, `INSERT INTO extensions(company_id,user_id,number,name,kind) SELECT $1,$2,g::text,$3,'webrtc' FROM generate_series(100,99999) g
			WHERE NOT EXISTS (SELECT 1 FROM extensions WHERE company_id=$1 AND number=g::text) AND NOT EXISTS (SELECT 1 FROM queues WHERE company_id=$1 AND number=g::text) AND NOT EXISTS (SELECT 1 FROM ring_groups WHERE company_id=$1 AND number=g::text) ORDER BY g LIMIT 1 RETURNING id,number`, n, user, in.Name).Scan(&ext, &number)
	})
	if err != nil {
		return nil, err
	}
	if ext != 0 {
		if err = provision.Extension(ctx, s.DB.Sys, s.Box, ext); err != nil {
			return nil, err
		}
		s.PBX.Changed("extensions", n)
	}
	s.audit(r, id, "created", "users", user, M{"company": n, "email": in.Email})
	return M{"id": user, "email": in.Email, "password": pw, "extension": number}, nil
}
