package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

const (
	accessTTL  = 10 * time.Minute
	refreshTTL = 14 * 24 * time.Hour
	cookieName = "sy_refresh"
)

// What stays open when a company is closed: the way to open it again.
var openAnyway = map[string]bool{"self": true, "invoices.view": true, "invoices.edit": true, helpPerm: true}

func closedErr(why string) *Err {
	t := map[string]string{"trial": "The trial has ended. An administrator of your company can choose a plan.", "unpaid": "An invoice of your company is not paid. An administrator can pay it, then everything opens again.", "left": "This account has ended. An administrator of your company can open it again."}[why]
	return &Err{401, "closed", first(t, "This account is closed."), ""}
}

// Ident is who is calling and what they may do.
type Ident struct {
	User, Company, Role int64
	Client              int64 // set for the sign-in of a company's customer: the portal only
	Name, Email         string
	Super               bool
	Perms               map[string]bool
	Modules             map[string]bool
	MustChange          bool
	MustTwo             bool       // the second step is due and not set up: nothing else is open
	TwoBy               *time.Time // until when it can wait
	Dialer              bool       // signed in through an embedded dialer
	Closed              string     // why the company is closed: only its plan and its invoices are open
	system              bool       // automations and the API: every record of the company
	key                 bool       // a key of the public API: its scopes say what it may do
	hops                int        // how deep automations started each other
	file                *fileRun   // set while rows come from a file
	at                  time.Time
	out                 int64 // milliseconds; tokens from before have ended
	family              string
	way                 int64
	totp                bool
	rule                *signRule // what the company wants from its people; nil for its customers
	see                 string    // the limits of the role for the database, empty when it sees everything
	sees                M         // the same for the panel
	guest               *entry    // somebody of the platform inside a company, and what it allows them
	partner             int64     // the reseller whose person is inside one of its customers
	desk                bool      // speaks as the reseller, to the companies it sells to
	ended               []string  // sign-ins that were ended while their tokens still live
}

// outside says that this person does not belong to the company it works in.
func (id *Ident) outside() bool { return id.Super || id.partner != 0 }

// provides says that this person speaks for the provider: the platform, or a reseller to its own customers.
func (id *Ident) provides() bool { return id.Super || id.desk }

// seller is the reseller somebody speaks for; 0 is the platform.
func (id *Ident) seller() int64 {
	if id.desk {
		return id.Company
	}
	return 0
}

var errAuth = &Err{401, "signed_out", "Sign in to continue.", ""}

func (id *Ident) Can(perm string) bool {
	if id.MustTwo || id.Closed != "" && perm != "invoices.view" && perm != "invoices.edit" && perm != helpPerm {
		return false
	}
	if id.Client != 0 {
		return false
	}
	if a, b, ok := strings.Cut(perm, "|"); ok { // one of them is enough
		return id.Can(a) || id.Can(b)
	}
	return perm == "" || id.outside() && id.Company != 0 && id.moduleOn(permModule[perm]) || id.Perms[perm] && id.moduleOn(permModule[perm])
}

// moduleOn says whether the company has a module. For "calls|dialer" one of them is enough, for "meta+calls" both are needed.
func (id *Ident) moduleOn(m string) bool {
	if m == "" { // belongs to every company
		return true
	}
	for _, x := range strings.Split(m, "|") {
		all := true
		for _, y := range strings.Split(x, "+") {
			all = all && (y == Core || id.Modules[y])
		}
		if all {
			return true
		}
	}
	return false
}

func (id *Ident) allow(perm string) error {
	if id.MustChange && perm != "self" {
		return &Err{403, "must_change_password", "Choose a new password first.", ""}
	}
	if id.MustTwo && perm != "self" {
		return &Err{403, "two_step_needed", "Set up the second step of your sign-in first.", ""}
	}
	if id.Client != 0 && perm != "self" && perm != "client" {
		return forbidden()
	}
	if id.Closed != "" && !openAnyway[perm] {
		return &Err{403, "closed", "This is closed until your company has a paid plan.", ""}
	}
	switch perm {
	case "client":
		if id.Client != 0 && id.moduleOn("robocall") {
			return nil
		}
		return forbidden()
	case "self":
		if id.Dialer {
			return forbidden()
		}
		return nil
	case "super":
		if id.Super {
			return nil
		}
		return forbidden()
	}
	if id.Company == 0 {
		return &Err{403, "no_company", "Open a company first.", ""}
	}
	if !id.Can(perm) {
		return forbidden()
	}
	return nil
}

func (s *Server) loadIdent(ctx context.Context, user int64) (*Ident, error) {
	if v, ok := s.idents.Load(user); ok && time.Since(v.(*Ident).at) < 5*time.Second {
		c := *v.(*Ident)
		return &c, nil
	}
	id := &Ident{User: user, at: time.Now()}
	var company, role, client *int64
	var perms, mods []string
	var status string
	var cstatus, why *string
	var trialOver bool
	var rule []byte
	var born time.Time
	err := s.DB.Sys.QueryRow(ctx, `SELECT u.name,u.email,u.is_super,u.company_id,u.role_id,u.status,u.must_change_password,coalesce(r.permissions,'{}'),coalesce(c.modules,'{}'),c.status,c.lock_why,
		coalesce(c.status='trial' AND c.trial_ends_at<now(),false),u.client_id,coalesce(floor(extract(epoch FROM u.signed_out_at)*1000),0)::bigint,u.totp_enabled,u.created_at,
		(SELECT row_to_json(x) FROM signin_rules x WHERE coalesce(x.company_id,0)=coalesce(u.company_id,0)),ARRAY(SELECT DISTINCT family::text FROM sessions x WHERE x.user_id=u.id AND x.revoked_at>now()-interval '12 minutes')
		FROM users u LEFT JOIN roles r ON r.id=u.role_id LEFT JOIN companies c ON c.id=u.company_id WHERE u.id=$1`, user).
		Scan(&id.Name, &id.Email, &id.Super, &company, &role, &status, &id.MustChange, &perms, &mods, &cstatus, &why, &trialOver, &client, &id.out, &id.totp, &born, &rule, &id.ended)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errAuth
	}
	if err != nil {
		return nil, err
	}
	if status != "active" {
		return nil, errAuth
	}
	if cstatus != nil && *cstatus == "suspended" {
		if id.Closed = wordOf(why); id.Closed == "" {
			return nil, &Err{401, "suspended", "This company account is suspended. Contact your provider.", ""}
		}
	} else if trialOver {
		id.Closed = "trial"
	}
	if id.Closed != "" && (client != nil || !slices.Contains(perms, "invoices.view")) {
		return nil, closedErr(id.Closed)
	}
	if company != nil {
		id.Company = *company
	}
	if role != nil {
		id.Role = *role
	}
	if client != nil {
		id.Client, id.Super, perms = *client, false, nil
	}
	id.Perms, id.Modules = set(perms), set(mods)
	if client == nil {
		id.rule = readRule(rule, born)
	}
	if client == nil && company != nil && role != nil {
		if err = s.loadSees(ctx, id); err != nil {
			return nil, err
		}
	}
	s.idents.Store(user, id)
	c := *id
	return &c, nil
}

func set(v []string) map[string]bool {
	m := map[string]bool{}
	for _, x := range v {
		m[x] = true
	}
	return m
}

func (s *Server) identToken(ctx context.Context, token, actAs string) (*Ident, error) {
	var claims signClaims
	_, err := jwt.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) { return s.jwtKey, nil }, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired())
	if err != nil {
		return nil, errAuth
	}
	uid, _ := strconv.ParseInt(claims.Subject, 10, 64)
	id, err := s.loadIdent(ctx, uid)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(claims.Audience, "dialer") && (claims.IssuedAt == nil || claims.IssuedAt.UnixMilli()+1 < id.out) {
		return nil, errAuth
	}
	if claims.Family != "" && slices.Contains(id.ended, claims.Family) {
		return nil, errAuth
	}
	id.family, id.way = claims.Family, claims.Way
	if !slices.Contains(claims.Audience, "dialer") {
		if err = s.settle(ctx, id); err != nil {
			return nil, err
		}
	}
	if id.Closed != "" && slices.Contains(claims.Audience, "dialer") {
		return nil, closedErr(id.Closed)
	}
	if slices.Contains(claims.Audience, "dialer") { // a customer's website holds this token: desk rights only
		var ok bool
		if s.DB.Sys.QueryRow(ctx, "SELECT true FROM api_keys WHERE id=$1::text::bigint AND company_id=$2 AND revoked_at IS NULL", claims.ID, id.Company).Scan(&ok); !ok || id.Super {
			return nil, errAuth
		}
		id.Dialer, id.MustChange = true, false
		keep := map[string]bool{}
		for _, p := range []string{"agent.use", "contacts.view"} {
			keep[p] = id.Perms[p]
		}
		id.Perms = keep
	}
	if id.Super && actAs != "" {
		cid, _ := strconv.ParseInt(actAs, 10, 64)
		if err = s.letIn(ctx, id, cid, 0); err != nil {
			return nil, err
		}
	} else if actAs != "" && !id.Dialer && id.Client == 0 && id.Can(sellPerm) { // a reseller inside one of its customers
		if cid, _ := strconv.ParseInt(actAs, 10, 64); cid != id.Company {
			if err = s.partnerIn(ctx, id, cid); err != nil {
				return nil, err
			}
		}
	}
	return id, nil
}

func (s *Server) identify(r *http.Request) (*Ident, error) {
	t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return nil, errAuth
	}
	id, err := s.identToken(r.Context(), t, r.Header.Get("X-Company"))
	if err == nil {
		err = id.fromHere(s.ip(r))
	}
	if err != nil {
		return nil, err
	}
	return id, nil
}

// signClaims also say with which sign-in a token was made: it ends together with it.
type signClaims struct {
	jwt.RegisteredClaims
	Family string `json:"fam,omitempty"`
	Way    int64  `json:"way,omitempty"`
}

func (s *Server) accessToken(user int64, family string, way int64) string {
	t, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, signClaims{jwt.RegisteredClaims{Subject: strconv.FormatInt(user, 10),
		IssuedAt: jwt.NewNumericDate(time.Now()), ExpiresAt: jwt.NewNumericDate(time.Now().Add(accessTTL))}, family, way}).SignedString(s.jwtKey)
	return t
}

func (s *Server) setCookie(w http.ResponseWriter, v string, age time.Duration) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: v, Path: "/api/auth", HttpOnly: true, Secure: s.Cfg.CookieSecure, SameSite: http.SameSiteStrictMode, MaxAge: int(age.Seconds())})
}

// newSession keeps one sign-in. family and start are empty for a new one; it returns the family.
func (s *Server) newSession(ctx context.Context, w http.ResponseWriter, r *http.Request, user int64, family string, way int64, start time.Time) (string, error) {
	tok := secure.Token(32)
	if family == "" {
		if err := s.DB.Sys.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&family); err != nil {
			return "", err
		}
		start = time.Now()
	}
	ua := r.UserAgent()
	if len(ua) > 200 {
		ua = ua[:200]
	}
	_, err := s.DB.Sys.Exec(ctx, "INSERT INTO sessions(user_id,family,token_hash,expires_at,ip,user_agent,way_id,started_at) VALUES($1,$2::text::uuid,$3,$4,$5,$6,$7,$8)", user, family, secure.SHA(tok), time.Now().Add(refreshTTL), s.ip(r), ua, null(way), start)
	if err == nil {
		s.setCookie(w, tok, refreshTTL)
	}
	return family, err
}

var dummyHash = secure.HashPassword("not-a-real-password")

func (s *Server) login(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Email, Password, Code string }
	if err := body(r, &in); err != nil {
		return err
	}
	// A whole office can share one address, so only failures count towards the small limit.
	if !s.limits.ok("logins:"+s.ip(r), 600, 5*time.Minute) || !s.limits.ok("login:"+s.ip(r), 30, 5*time.Minute) {
		return &Err{429, "slow_down", "Too many attempts. Wait a few minutes and try again.", ""}
	}
	ctx := r.Context()
	var uid, last int64
	var hash, status string
	var sec *string
	var totp bool
	var locked *time.Time
	err := s.DB.Sys.QueryRow(ctx, "SELECT id,password_hash,status,totp_secret,totp_enabled,totp_last_step,locked_until FROM users WHERE lower(email)=lower($1)", strings.TrimSpace(in.Email)).Scan(&uid, &hash, &status, &sec, &totp, &last, &locked)
	wrong := &Err{401, "wrong_login", "The email or password is not right.", ""}
	if errors.Is(err, pgx.ErrNoRows) {
		secure.CheckPassword(dummyHash, in.Password) // same time as a real check
		return wrong
	}
	if err != nil {
		return err
	}
	if locked != nil && locked.After(time.Now()) {
		secure.CheckPassword(dummyHash, in.Password)
		return wrong
	}
	fail := func(e *Err) error {
		s.DB.Sys.Exec(ctx, "UPDATE users SET failed_logins=failed_logins+1, locked_until=CASE WHEN failed_logins+1>=8 THEN now()+interval '15 minutes' END WHERE id=$1", uid)
		return e
	}
	if !secure.CheckPassword(hash, in.Password) || status != "active" {
		return fail(wrong)
	}
	if totp {
		if in.Code == "" {
			return &Err{401, "code_needed", "Enter the 6-digit code from your authenticator app.", "code"}
		}
		if ok, err := s.secondStep(ctx, uid, *sec, last, in.Code); err != nil {
			return err
		} else if !ok {
			return fail(&Err{401, "wrong_code", "That code is not right or was already used.", "code"})
		}
	}
	id, err := s.loadIdent(ctx, uid)
	if err != nil {
		return err
	}
	if err = s.mayUsePassword(ctx, id); err != nil {
		return err
	}
	s.limits.forgive("login:" + s.ip(r))
	access, err := s.enter(w, r, id, 0, "")
	if err != nil {
		return err
	}
	writeJSON(w, 200, M{"access": access})
	return nil
}

// enter begins a sign-in after everything about the person was checked.
func (s *Server) enter(w http.ResponseWriter, r *http.Request, id *Ident, way int64, by string) (string, error) {
	ctx := r.Context()
	if err := id.fromHere(s.ip(r)); err != nil {
		s.audit(r, id, "login_refused", "user", id.User, M{"why": "network"})
		return "", err
	}
	s.DB.Sys.Exec(ctx, "UPDATE users SET failed_logins=0, locked_until=NULL, last_login_at=now() WHERE id=$1", id.User)
	fam, err := s.newSession(ctx, w, r, id.User, "", way, time.Time{})
	if err != nil {
		return "", err
	}
	s.newDevice(w, r, id)
	s.audit(r, id, "login", "user", id.User, M{"by": by})
	return s.accessToken(id.User, fam, way), nil
}

func (s *Server) refresh(w http.ResponseWriter, r *http.Request) error {
	if r.Header.Get("X-Requested-With") == "" {
		return errAuth
	}
	c, err := r.Cookie(cookieName)
	if err != nil {
		return errAuth
	}
	ctx := r.Context()
	var sid, uid int64
	var family string
	var used, revoked *time.Time
	var exp, start, made time.Time
	var way int64
	err = s.DB.Sys.QueryRow(ctx, "SELECT id,user_id,family::text,used_at,revoked_at,expires_at,started_at,created_at,coalesce(way_id,0) FROM sessions WHERE token_hash=$1", secure.SHA(c.Value)).Scan(&sid, &uid, &family, &used, &revoked, &exp, &start, &made, &way)
	if err != nil || revoked != nil || exp.Before(time.Now()) {
		return errAuth
	}
	id, err := s.loadIdent(ctx, uid)
	if err != nil {
		return err
	}
	if id.rule.over(start, made) {
		s.endFamily(ctx, uid, family)
		return errAuth
	}
	if err = id.fromHere(s.ip(r)); err != nil {
		return err
	}
	if used != nil {
		// Two tabs may refresh at the same moment. Later reuse means the cookie was copied: end the whole session.
		if time.Since(*used) > 20*time.Second {
			s.endFamily(ctx, uid, family)
			return errAuth
		}
		writeJSON(w, 200, M{"access": s.accessToken(uid, family, way)})
		return nil
	}
	tag, err := s.DB.Sys.Exec(ctx, "UPDATE sessions SET used_at=now() WHERE id=$1 AND used_at IS NULL", sid)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		if _, err = s.newSession(ctx, w, r, uid, family, way, start); err != nil {
			return err
		}
	}
	writeJSON(w, 200, M{"access": s.accessToken(uid, family, way)})
	return nil
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) error {
	if c, err := r.Cookie(cookieName); err == nil {
		var user int64
		var family string
		if s.DB.Sys.QueryRow(r.Context(), "SELECT user_id,family::text FROM sessions WHERE token_hash=$1", secure.SHA(c.Value)).Scan(&user, &family) == nil {
			s.endFamily(r.Context(), user, family)
		}
	}
	s.setCookie(w, "", -time.Hour)
	writeJSON(w, 200, M{"ok": true})
	return nil
}

func (s *Server) dropUser(ctx context.Context, user int64) {
	s.idents.Delete(user)
	s.DB.Sys.Exec(ctx, "UPDATE sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL", user)
	s.DB.Sys.Exec(ctx, "UPDATE users SET signed_out_at=$2 WHERE id=$1", user, time.Now())
	s.idents.Delete(user)
}

func (s *Server) me(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	out := M{"id": id.User, "name": id.Name, "email": id.Email, "super": id.Super, "must_change_password": id.MustChange, "perms": []string{}, "menu": []MenuItem{}, "company": nil, "closed": id.Closed}
	var prefs json.RawMessage
	var totp bool
	if err := s.DB.Sys.QueryRow(ctx, "SELECT prefs,totp_enabled FROM users WHERE id=$1", id.User).Scan(&prefs, &totp); err != nil {
		return nil, err
	}
	out["prefs"], out["totp"] = prefs, totp
	if out["must_two_step"] = id.MustTwo; id.TwoBy != nil {
		out["two_step_by"] = id.TwoBy
	}
	if id.rule != nil {
		out["idle_minutes"], out["two_step_rule"] = id.rule.Idle, id.rule.TwoStep
	}
	if id.Company == 0 {
		return out, nil
	}
	if id.Client != 0 {
		co, err := db1(ctx, s, "SELECT id,name,slug,timezone,json_build_object('currency',settings->'currency') AS settings FROM companies WHERE id=$1", id.Company)
		out["company"], out["client"] = co, M{"id": id.Client, "name": s.clientName(ctx, id.Client)}
		return out, err
	}
	co, err := db1(ctx, s, "SELECT id,name,slug,timezone,country_code,modules,settings FROM companies WHERE id=$1", id.Company)
	if err != nil {
		return nil, err
	}
	out["company"], out["sees"] = co, id.sees
	if out["partner"] = id.partner; id.guest != nil {
		out["guest"] = M{"why": id.guest.Why, "level": id.guest.Level, "until": id.guest.Until}
	}
	var side struct{ Order, Hidden []string }
	if id.Role != 0 {
		var raw json.RawMessage
		if s.DB.Sys.QueryRow(ctx, "SELECT sidebar FROM roles WHERE id=$1", id.Role).Scan(&raw) == nil {
			json.Unmarshal(raw, &side)
		}
	}
	var clock bool
	s.DB.Sys.QueryRow(ctx, "SELECT active FROM clock_setup WHERE company_id=$1", id.Company).Scan(&clock)
	out["clock"] = clock
	var talk bool
	var binDays int
	s.DB.Sys.QueryRow(ctx, "SELECT talk_on,bin_days FROM companies WHERE id=$1", id.Company).Scan(&talk, &binDays)
	out["bin"] = binDays // how long deleted things can come back
	talk = talk && !id.outside() && id.Can("talk.use")
	out["talk"] = talk
	perms := []string{}
	for _, p := range AllPerms() {
		if id.Can(p) {
			perms = append(perms, p)
		}
	}
	hidden, never := set(side.Hidden), false
	if !clock { // the settings stay, to turn it on
		for _, k := range []string{"my-hours", "who-is-here", "time-sheets", "time-fixes", "time-people", "r-hours"} {
			hidden[k] = true
		}
	} else if s.DB.Sys.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM clock_people p WHERE p.user_id=$1 AND NOT p.clocks AND NOT EXISTS(SELECT 1 FROM clock_entries e WHERE e.user_id=$1))", id.User).Scan(&never) == nil && never {
		hidden["my-hours"] = true // who never clocks in has no hours to see
	}
	if id.outside() || !s.commHas(r.Context(), id.Company, id.User) {
		hidden["my-commission"] = true // nobody without a plan needs the page
	}
	if !talk {
		hidden["talk"] = true
	}
	var own bool
	if started := false; s.DB.Sys.QueryRow(ctx, "SELECT start_off IS NOT NULL FROM companies WHERE id=$1", id.Company).Scan(&started) == nil && started {
		hidden["start"] = true
	}
	if s.DB.Sys.QueryRow(ctx, "SELECT ai_own FROM companies WHERE id=$1", id.Company).Scan(&own); !own {
		hidden["ai-own"] = true // only with the permission of the platform owner
	}
	look := s.brand(ctx, id.Company)
	if out["brand"] = look.shown(); !look.White {
		out["brand"] = s.panelLook(ctx, id.Company).shown()
	}
	out["menu"] = arrange(s.ownMenu(ctx, id), side.Order, func(m MenuItem) bool { return !hidden[m.Key] && id.Can(m.Perm) })
	out["perms"] = perms
	var ext json.RawMessage
	if s.DB.Sys.QueryRow(ctx, "SELECT json_build_object('number',number,'kind',kind) FROM extensions WHERE user_id=$1 AND enabled", id.User).Scan(&ext) == nil {
		out["extension"] = ext
	}
	return out, nil
}

func (s *Server) changePassword(r *http.Request, id *Ident) (any, error) {
	var in struct{ Current, Next string }
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if !s.limits.ok("pw:"+strconv.FormatInt(id.User, 10), 10, 10*time.Minute) {
		return nil, &Err{429, "slow_down", "Too many attempts. Wait a few minutes and try again.", ""}
	}
	var hash string
	if err := s.DB.Sys.QueryRow(r.Context(), "SELECT password_hash FROM users WHERE id=$1", id.User).Scan(&hash); err != nil {
		return nil, err
	}
	if !secure.CheckPassword(hash, in.Current) {
		return nil, badField("current", "The current password is not right.")
	}
	if p := secure.PasswordProblem(in.Next); p != "" {
		return nil, badField("next", p)
	}
	if in.Next == in.Current {
		return nil, badField("next", "Choose a password you have not used here.")
	}
	if _, err := s.DB.Sys.Exec(r.Context(), "UPDATE users SET password_hash=$2, must_change_password=false WHERE id=$1", id.User, secure.HashPassword(in.Next)); err != nil {
		return nil, err
	}
	s.dropUser(r.Context(), id.User) // signs out every device
	s.audit(r, id, "password_changed", "user", id.User, nil)
	return nil, nil
}

func (s *Server) totpStart(r *http.Request, id *Ident) (any, error) {
	sec := secure.NewTOTPSecret()
	tag, err := s.DB.Sys.Exec(r.Context(), "UPDATE users SET totp_secret=$2 WHERE id=$1 AND NOT totp_enabled", id.User, s.Box.Seal(sec))
	if err == nil && tag.RowsAffected() == 0 {
		err = conflict("Two-step sign-in is already on.")
	}
	who := url.QueryEscape(strings.ReplaceAll(s.brand(r.Context(), id.Company).Name, ":", " "))
	who = strings.ReplaceAll(who, "+", "%20")
	return M{"secret": sec, "uri": "otpauth://totp/" + who + ":" + id.Email + "?secret=" + sec + "&issuer=" + who}, err
}

func (s *Server) totpSet(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Code string
		On   bool
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if !s.limits.ok("totp:"+strconv.FormatInt(id.User, 10), 10, 10*time.Minute) {
		return nil, &Err{429, "slow_down", "Too many attempts. Wait a few minutes and try again.", ""}
	}
	var sec *string
	var last int64
	if err := s.DB.Sys.QueryRow(r.Context(), "SELECT totp_secret,totp_last_step FROM users WHERE id=$1", id.User).Scan(&sec, &last); err != nil {
		return nil, err
	}
	if sec == nil {
		return nil, bad("Start the setup first.")
	}
	if !in.On { // with the app or a code that was written down: for a new phone too, even where the company demands the second step
		if ok, err := s.secondStep(r.Context(), id.User, *sec, last, in.Code); err != nil {
			return nil, err
		} else if !ok {
			return nil, badField("code", "That code is not right.")
		}
		if _, err := s.DB.Sys.Exec(r.Context(), "UPDATE users SET totp_enabled=false,totp_secret=NULL WHERE id=$1", id.User); err != nil {
			return nil, err
		}
	} else {
		plain, err := s.Box.Open(*sec)
		if err != nil {
			return nil, err
		}
		step := secure.CheckTOTP(plain, in.Code, time.Now(), last)
		if step == 0 {
			return nil, badField("code", "That code is not right.")
		}
		if _, err = s.DB.Sys.Exec(r.Context(), "UPDATE users SET totp_enabled=true,totp_last_step=$2 WHERE id=$1", id.User, step); err != nil {
			return nil, err
		}
	}
	s.idents.Delete(id.User)
	s.audit(r, id, map[bool]string{true: "two_step_on", false: "two_step_off"}[in.On], "user", id.User, nil)
	s.changed("devices", id.Company)
	if !in.On {
		_, err := s.DB.Sys.Exec(r.Context(), "DELETE FROM user_codes WHERE user_id=$1", id.User)
		return nil, err
	}
	codes, err := s.newCodes(r.Context(), id.User)
	return M{"ok": true, "codes": codes}, err
}

func (s *Server) savePrefs(r *http.Request, id *Ident) (any, error) {
	var in map[string]any
	if err := body(r, &in); err != nil {
		return nil, err
	}
	b, _ := json.Marshal(in)
	if len(b) > 8000 {
		return nil, bad("Too many preferences.")
	}
	_, err := s.DB.Sys.Exec(r.Context(), "UPDATE users SET prefs=prefs||$2 WHERE id=$1", id.User, b)
	return nil, err
}

func init() { jwt.TimePrecision = time.Millisecond } // so that signing out and in again within one second works
