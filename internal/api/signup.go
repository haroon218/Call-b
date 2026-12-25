package api

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/mail"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// A company can open its own account: it fills in a form, confirms the address with a link, and starts with the free days of its plan.

const signupLife = 48 * time.Hour

func (s *Server) signupRoutes() {
	s.public("GET /api/signup", func(w http.ResponseWriter, r *http.Request) error {
		u, err := s.setup(r.Context())
		if err != nil {
			return err
		}
		if !u.SignupOn {
			writeJSON(w, 200, M{"on": false, "email": u.Email})
			return nil
		}
		plans, err := readPlans(r.Context(), s.DB.Sys, "p.public")
		if err != nil {
			return err
		}
		writeJSON(w, 200, M{"on": true, "text": u.SignupText, "plans": plans, "terms_url": u.TermsURL, "privacy_url": u.PrivacyURL, "approve": u.Approve, "tax_name": u.TaxName, "tax_rate": u.TaxRate, "tax_included": u.TaxIncluded, "modules": moduleNames(), "email": u.Email})
		return nil
	})
	s.public("POST /api/signup", s.signup)
	s.public("POST /api/signup/look", func(w http.ResponseWriter, r *http.Request) error {
		var in struct{ Token string }
		if err := body(r, &in); err != nil {
			return err
		}
		x, err := s.signupBy(w, r, in.Token)
		if err != nil {
			return err
		}
		writeJSON(w, 200, x)
		return nil
	})
	s.public("POST /api/signup/confirm", s.signupConfirm)
	s.handle("POST /api/platform/signups/{id}/{do}", "super", s.signupDecide)
}

func moduleNames() M {
	out := M{}
	for _, g := range Catalog[1:] {
		out[g.Key] = g.Label
	}
	return out
}

func (s *Server) signup(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in struct {
		Company  string `json:"company"`
		Name     string `json:"name"`
		Email    string `json:"email"`
		Phone    string `json:"phone"`
		Plan     int64  `json:"plan_id"`
		Cycle    string `json:"cycle"`
		Zone     string `json:"timezone"`
		Country  string `json:"country_code"`
		Terms    bool   `json:"terms"`
		From     string `json:"from"`
		Homepage string `json:"homepage"` // people do not see this field
	}
	if err := body(r, &in); err != nil {
		return err
	}
	u, err := s.setup(ctx)
	if err != nil {
		return err
	}
	if !u.SignupOn {
		return &Err{403, "closed", "Accounts are opened by us. Please contact us.", ""}
	}
	if !s.limits.ok("signupform:"+s.ip(r), 100, time.Hour) {
		return &Err{429, "slow_down", "Too many attempts. Wait an hour and try again.", ""}
	}
	in.Company, in.Name = strings.Join(strings.Fields(in.Company), " "), strings.Join(strings.Fields(in.Name), " ")
	if in.Company == "" || len([]rune(in.Company)) > 80 || strings.ContainsAny(in.Company, "<>\"{}") || strings.Contains(in.Company, "://") {
		return badField("company", "Enter the name of your company.")
	}
	if in.Name == "" || len([]rune(in.Name)) > 80 || strings.ContainsAny(in.Name, "<>\"{}") || strings.Contains(in.Name, "://") {
		return badField("name", "Enter your name.")
	}
	email, err := mail.Address(strings.TrimSpace(in.Email))
	if err != nil || !strings.Contains(in.Email[strings.LastIndex(in.Email, "@")+1:], ".") {
		return badField("email", "Enter your email address.")
	}
	email = strings.ToLower(email)
	domain := email[strings.LastIndex(email, "@")+1:]
	if slices.ContainsFunc(u.SignupBlock, func(d string) bool { return domain == d || strings.HasSuffix(domain, "."+d) }) {
		return badField("email", "Use the email address of your company.")
	}
	if in.Phone = strings.TrimSpace(in.Phone); len(in.Phone) > 30 {
		return badField("phone", "Check the phone number.")
	}
	if _, e := time.LoadLocation(in.Zone); e != nil || in.Zone == "" || len(in.Zone) > 60 {
		in.Zone = u.Timezone
	}
	if in.Country = digitsOnly.ReplaceAllString(in.Country, ""); len(in.Country) > 4 {
		in.Country = ""
	}
	if in.Cycle != "year" {
		in.Cycle = "month"
	}
	if (u.TermsURL != "" || u.PrivacyURL != "") && !in.Terms {
		return badField("terms", "Please read and accept the terms first.")
	}
	plans, err := readPlans(ctx, s.DB.Sys, "p.public AND p.id=$1", in.Plan)
	if err != nil {
		return err
	}
	if len(plans) == 0 {
		return badField("plan_id", "Choose a plan.")
	}
	if !s.limits.ok("signup:"+s.ip(r), 20, time.Hour) { // mistakes in the form do not count
		return &Err{429, "slow_down", "Too many sign-ups from here. Wait an hour and try again.", ""}
	}
	// The answer is the same whether the address is known or not, so nobody can find out who works here.
	answer := M{"sent": email}
	if in.Homepage != "" || !s.limits.ok("signup:"+email, 3, time.Hour) {
		writeJSON(w, 200, answer)
		return nil
	}
	brand := s.brand(ctx, 0).Name
	var known bool
	if err = s.DB.Sys.QueryRow(ctx, "SELECT exists(SELECT 1 FROM users WHERE lower(email)=$1)", email).Scan(&known); err != nil {
		return err
	}
	if known {
		err = s.mail(ctx, outMail{Kind: "signup", To: email, Subject: "You already have a sign-in for " + brand, Text: "Hello,\n\nsomebody, probably you, wanted to open an account for " + in.Company + " with this address. It already has a sign-in. If you do not know the password any more, choose a new one on the sign-in page.\n\nIf this was not you, you do not need to do anything.", Button: "Sign in", Link: s.Cfg.PublicURL + "/login"})
	} else {
		token := secure.Token(32)
		// The newest link counts.
		err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "DELETE FROM signups WHERE lower(email)=$1 AND status='new'", email); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "INSERT INTO signups(company,name,email,phone,timezone,country_code,plan_id,cycle,token_hash,ip,came_from) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)",
				in.Company, in.Name, email, in.Phone, in.Zone, in.Country, in.Plan, in.Cycle, secure.SHA(token), s.ip(r), cutRunes(in.From, 300))
			return err
		})
		if err == nil {
			err = s.mail(ctx, outMail{Kind: "signup", To: email, Subject: "Confirm your address for " + brand, Text: "Hello " + in.Name + ",\n\nthank you for your interest in " + brand + ". Confirm this address and choose a password, then your account for " + in.Company + " is ready. The link works for two days.\n\nIf you did not ask for this, you do not need to do anything.", Button: "Confirm and go on", Link: s.Cfg.PublicURL + "/welcome#" + token})
		}
	}
	if err != nil {
		return conflict("We cannot send emails at the moment. Please try again later.")
	}
	writeJSON(w, 200, answer)
	return nil
}

type signupRow struct {
	ID      int64  `json:"-"`
	Company string `json:"company"`
	Name    string `json:"name"`
	Email   string `json:"email"`
	Days    int    `json:"trial_days"`
	Plan    string `json:"plan"`
	Status  string `json:"status"`
}

func (s *Server) signupBy(w http.ResponseWriter, r *http.Request, token string) (*signupRow, error) {
	if !s.limits.ok("signuplink:"+s.ip(r), 60, 10*time.Minute) {
		return nil, &Err{429, "slow_down", "Too many attempts. Wait a few minutes and try again.", ""}
	}
	x := &signupRow{}
	if len(token) < 20 || s.DB.Sys.QueryRow(r.Context(), "SELECT x.id,x.company,x.name,x.email,coalesce(p.trial_days,0),coalesce(p.name,''),x.status FROM signups x LEFT JOIN plans p ON p.id=x.plan_id WHERE x.token_hash=$1 AND x.status='new' AND x.created_at>$2", secure.SHA(token), time.Now().Add(-signupLife)).
		Scan(&x.ID, &x.Company, &x.Name, &x.Email, &x.Days, &x.Plan, &x.Status) != nil {
		return nil, &Err{404, "not_found", "This link was used already, or it is older than two days. Sign up again, it takes a minute.", ""}
	}
	return x, nil
}

func (s *Server) signupConfirm(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in struct{ Token, Password string }
	if err := body(r, &in); err != nil {
		return err
	}
	x, err := s.signupBy(w, r, in.Token)
	if err != nil {
		return err
	}
	if p := secure.PasswordProblem(in.Password); p != "" {
		return badField("password", p)
	}
	u, err := s.setup(ctx)
	if err != nil {
		return err
	}
	// The link works once, also when it is pressed twice at the same time.
	t, err := s.DB.Sys.Exec(ctx, "UPDATE signups SET token_hash=NULL,password_hash=$2,confirmed_at=now(),status='waiting' WHERE id=$1 AND status='new'", x.ID, secure.HashPassword(in.Password))
	if err != nil {
		return err
	}
	if t.RowsAffected() == 0 {
		return conflict("This link was used already.")
	}
	s.changed("signups", 0)
	if u.Approve {
		s.tellOwner(ctx, x.Company+" wants to sign up", x.Name+" ("+x.Email+") wants to open an account for "+x.Company+". Look at it and decide.", "/platform/signups")
		writeJSON(w, 200, M{"waiting": true, "email": x.Email})
		return nil
	}
	if _, err = s.openSignup(ctx, u, x.ID); err != nil {
		s.DB.Sys.Exec(ctx, "UPDATE signups SET status='new',token_hash=$2,confirmed_at=NULL,password_hash='' WHERE id=$1 AND status='waiting'", x.ID, secure.SHA(in.Token))
		return err
	}
	s.tellOwner(ctx, x.Company+" signed up", x.Name+" ("+x.Email+") opened an account for "+x.Company+" with the plan "+x.Plan+".", "/platform/signups")
	writeJSON(w, 200, M{"email": x.Email})
	return nil
}

// slugFor makes the short name from the name of a company.
func slugFor(ctx context.Context, q db.Querier, name string) (string, error) {
	base := []rune{}
	for _, c := range strings.ToLower(name) {
		if c < unicode.MaxASCII && (unicode.IsLetter(c) || unicode.IsDigit(c) && len(base) > 0) {
			base = append(base, c)
		}
	}
	if len(base) < 2 {
		base = []rune("company")
	}
	if len(base) > 15 {
		base = base[:15]
	}
	try := string(base)
	for i := range 12 {
		var used bool
		if err := q.QueryRow(ctx, "SELECT exists(SELECT 1 FROM companies WHERE slug=$1)", try).Scan(&used); err != nil || !used {
			return try, err
		}
		if i < 6 {
			try = fmt.Sprintf("%s%d", string(base), i+2)
		} else {
			try = string(base) + hex.EncodeToString(secure.SHA(secure.Token(8)))[:4]
		}
	}
	return "", conflict("No short name is free for this company.")
}

func (s *Server) openSignup(ctx context.Context, u *platformSetup, id int64) (int64, error) {
	var in NewCompany
	var hash, cycle, phone string
	var modules []string
	if err := s.DB.Sys.QueryRow(ctx, "SELECT x.company,x.name,x.email,x.phone,x.timezone,x.country_code,x.plan_id,x.cycle,x.password_hash,coalesce(p.trial_days,0),coalesce(p.modules,'{}') FROM signups x LEFT JOIN plans p ON p.id=x.plan_id WHERE x.id=$1 AND x.status='waiting'", id).
		Scan(&in.Name, &in.AdminName, &in.AdminEmail, &phone, &in.Timezone, &in.CountryCode, &in.PlanID, &cycle, &hash, &in.TrialDays, &modules); err != nil {
		return 0, conflict("This sign-up is not waiting any more.")
	}
	if in.PlanID == nil {
		return 0, conflict("The plan does not exist any more.")
	}
	var err error
	if in.Slug, err = slugFor(ctx, s.DB.Sys, in.Name); err != nil {
		return 0, err
	}
	// Without free days the account opens for the choice of the plan: the first invoice comes before anything else.
	ask := in.TrialDays == 0
	if ask {
		in.TrialDays = 1
	}
	co, _, err := CreateCompany(ctx, s.DB, in)
	if err != nil {
		return 0, explain(err)
	}
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE users SET password_hash=$2,must_change_password=false WHERE company_id=$1", co, hash); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE companies SET signed_up=true,cycle=$2,billing_on=$3,price_deck_id=CASE WHEN $3 THEN $4::bigint END,status=CASE WHEN $5 THEN 'suspended' ELSE status END,lock_why=CASE WHEN $5 THEN 'trial' ELSE '' END WHERE id=$1", co, cycle, u.PaysCalls, u.SignupDeck, ask); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE signups SET status='open',made_id=$2,password_hash='',decided_at=now() WHERE id=$1", id, co)
		return err
	})
	if err != nil {
		return co, err
	}
	if u.PaysCalls && u.SignupCredit > 0 {
		err = s.gift(ctx, co, u.SignupCredit)
	}
	s.changed("companies", 0)
	return co, err
}

func (s *Server) signupDecide(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	var in struct{ Why string }
	if err = body(r, &in); err != nil {
		return nil, err
	}
	var company, name, email string
	if err = s.DB.Sys.QueryRow(ctx, "SELECT company,name,email FROM signups WHERE id=$1", n).Scan(&company, &name, &email); err != nil {
		return nil, notFound()
	}
	brand, out := s.brand(ctx, 0).Name, M{}
	switch r.PathValue("do") {
	case "open":
		u, err := s.setup(ctx)
		if err != nil {
			return nil, err
		}
		co, err := s.openSignup(ctx, u, n)
		if err != nil {
			return nil, err
		}
		out["id"] = co
		s.mail(ctx, outMail{Kind: "signup", To: email, Subject: "Your account for " + company + " is open", Text: "Hello " + name + ",\n\nyour account is ready. Sign in with this address and the password you chose.", Button: "Sign in", Link: s.Cfg.PublicURL + "/login"})
	case "refuse":
		why := cutRunes(strings.TrimSpace(in.Why), 500)
		t, err := s.DB.Sys.Exec(ctx, "UPDATE signups SET status='refused',why=$2,password_hash='',token_hash=NULL,decided_at=now() WHERE id=$1 AND status='waiting'", n, why)
		if err != nil {
			return nil, err
		}
		if t.RowsAffected() == 0 {
			return nil, conflict("This sign-up is not waiting any more.")
		}
		if why != "" { // without a reason nothing is sent
			s.mail(ctx, outMail{Kind: "signup", To: email, Subject: "Your account for " + company, Text: "Hello " + name + ",\n\nthank you for your interest in " + brand + ". We cannot open an account for " + company + ".\n\n" + why})
		}
	default:
		return nil, notFound()
	}
	s.audit(r, id, r.PathValue("do"), "sign-up", n, M{"company": company})
	return out, nil
}
