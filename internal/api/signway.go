package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/mail"
	"github.com/haroon218/call-b/internal/secure"
)

// Sign-in with another service, by OpenID Connect: Google, Microsoft, or any other one such as Okta, Keycloak or Auth0.
//
// Who somebody is comes from the subject of the service, never from the email address. The address only finds the person
// the first time, and only where it can be trusted: inside the company that chose the service, and for the services of
// the platform only when Google itself is responsible for the address. Everybody else connects the service in their own
// account first. A person of the platform always has to.

type signWay struct {
	ID          int64      `json:"id"`
	Company     int64      `json:"-"`
	Kind        string     `json:"kind"`
	Name        string     `json:"name"`
	Issuer      string     `json:"issuer"`
	Client      string     `json:"client_id"`
	Secret      string     `json:"-"`
	Domains     []string   `json:"domains"`
	Make        bool       `json:"make_people"`
	Role        int64      `json:"role_id"`
	TrustSecond bool       `json:"trust_second"`
	TrustEmail  bool       `json:"trust_email"`
	Mail        bool       `json:"mailboxes"`
	Enabled     bool       `json:"enabled"`
	LastUsed    *time.Time `json:"last_used_at"`
	LastError   string     `json:"last_error"`
	People      int        `json:"people"`

	read time.Time
}

const wayCols = "SELECT w.id,coalesce(w.company_id,0),w.kind,w.name,w.issuer,w.client_id,w.secret_enc,w.domains,w.make_people,coalesce(w.role_id,0),w.trust_second,w.trust_email,w.mailboxes,w.enabled,w.last_used_at,w.last_error,(SELECT count(*) FROM signin_links l WHERE l.way_id=w.id)::int FROM signin_ways w WHERE "

func readWay(row pgx.CollectableRow) (*signWay, error) {
	w := &signWay{read: time.Now()}
	return w, row.Scan(&w.ID, &w.Company, &w.Kind, &w.Name, &w.Issuer, &w.Client, &w.Secret, &w.Domains, &w.Make, &w.Role, &w.TrustSecond, &w.TrustEmail, &w.Mail, &w.Enabled, &w.LastUsed, &w.LastError, &w.People)
}

func (s *Server) waysBy(ctx context.Context, where string, args ...any) ([]*signWay, error) {
	rows, err := s.DB.Sys.Query(ctx, wayCols+where+" ORDER BY w.id", args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, readWay)
}

// wayOf is asked for every request of somebody who came with a service, so it remembers for a moment.
func (s *Server) wayOf(ctx context.Context, n int64) (*signWay, error) {
	if v, ok := s.signWays.Load(n); ok && time.Since(v.(*signWay).read) < 10*time.Second {
		return v.(*signWay), nil
	}
	l, err := s.waysBy(ctx, "w.id=$1", n)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, notFound()
	}
	s.signWays.Store(n, l[0])
	return l[0], nil
}

// ── the service ──

type oidcPlace struct {
	Issuer   string   `json:"issuer"`
	Auth     string   `json:"authorization_endpoint"`
	Token    string   `json:"token_endpoint"`
	Keys     string   `json:"jwks_uri"`
	Methods  []string `json:"token_endpoint_auth_methods_supported"`
	read     time.Time
	keys     map[string]any
	keysRead time.Time
}

// address is where the service describes itself.
func (s *Server) wayAddress(w *signWay) string {
	switch w.Kind {
	case "google":
		if t := s.Cfg.NetTestHost; t != "" {
			return t + "/oidc/google"
		}
		return "https://accounts.google.com"
	case "microsoft":
		if t := s.Cfg.NetTestHost; t != "" {
			return t + "/oidc/ms/" + w.Issuer + "/v2.0"
		}
		return "https://login.microsoftonline.com/" + w.Issuer + "/v2.0"
	}
	return w.Issuer
}

func (s *Server) oidcGet(ctx context.Context, address string, into any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	res, err := s.Out.HTTP(15 * time.Second).Do(req)
	if err != nil {
		return errors.New("the service cannot be reached: " + shortErr(err))
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != 200 {
		return fmt.Errorf("the service answered with %d", res.StatusCode)
	}
	if json.Unmarshal(b, into) != nil {
		return errors.New("the service did not answer as OpenID Connect asks for")
	}
	return nil
}

func (s *Server) placeOf(ctx context.Context, w *signWay) (*oidcPlace, error) {
	at := s.wayAddress(w)
	if v, ok := s.places.Load(at); ok && time.Since(v.(*oidcPlace).read) < time.Hour {
		return v.(*oidcPlace), nil
	}
	p := &oidcPlace{read: time.Now()}
	if err := s.oidcGet(ctx, strings.TrimRight(at, "/")+"/.well-known/openid-configuration", p); err != nil {
		return nil, err
	}
	// The directory of Microsoft may be named by its domain; the answer has its number.
	if w.Kind != "microsoft" && strings.TrimRight(p.Issuer, "/") != strings.TrimRight(at, "/") {
		return nil, errors.New("the service calls itself " + cutRunes(p.Issuer, 120) + ", not " + at)
	}
	for _, x := range []string{p.Auth, p.Token, p.Keys} {
		u, err := url.Parse(x)
		if err != nil || u.Host == "" || u.Scheme != "https" && !s.Cfg.AllowPrivateHTTP {
			return nil, errors.New("the service names addresses that are not safe")
		}
	}
	s.places.Store(at, p)
	return p, nil
}

func (s *Server) keyOf(ctx context.Context, w *signWay, p *oidcPlace, kid string) (any, error) {
	s.keyMu.Lock()
	defer s.keyMu.Unlock()
	if k := p.keys[kid]; k != nil && time.Since(p.keysRead) < time.Hour {
		return k, nil
	}
	if time.Since(p.keysRead) > 10*time.Second { // a new key: ask, but not again and again for a wrong one
		var in struct {
			Keys []struct{ Kty, Kid, Use, N, E, Crv, X, Y string }
		}
		if err := s.oidcGet(ctx, p.Keys, &in); err != nil {
			return nil, err
		}
		p.keys, p.keysRead = map[string]any{}, time.Now()
		num := func(v string) *big.Int {
			b, _ := base64.RawURLEncoding.DecodeString(strings.TrimRight(v, "="))
			return new(big.Int).SetBytes(b)
		}
		for _, k := range in.Keys {
			if k.Use != "" && k.Use != "sig" {
				continue
			}
			switch k.Kty {
			case "RSA":
				if n, e := num(k.N), num(k.E); n.BitLen() >= 2048 && e.IsInt64() && e.Int64() > 2 && e.Int64() < 1<<31 {
					p.keys[k.Kid] = &rsa.PublicKey{N: n, E: int(e.Int64())}
				}
			case "EC":
				if c := map[string]elliptic.Curve{"P-256": elliptic.P256(), "P-384": elliptic.P384()}[k.Crv]; c != nil {
					key := &ecdsa.PublicKey{Curve: c, X: num(k.X), Y: num(k.Y)}
					if _, err := key.ECDH(); err == nil { // on the curve
						p.keys[k.Kid] = key
					}
				}
			}
		}
	}
	if k := p.keys[kid]; k != nil {
		return k, nil
	}
	return nil, errors.New("the service signed with a key that it does not name")
}

type wayPerson struct {
	jwt.RegisteredClaims
	Nonce    string `json:"nonce"`
	Azp      string `json:"azp"`
	Email    string `json:"email"`
	Verified any    `json:"email_verified"` // some services send "true"
	Name     string `json:"name"`
	Login    string `json:"preferred_username"`
	Hosted   string `json:"hd"`
	Tenant   string `json:"tid"`
}

func (p *wayPerson) sure() bool { return p.Verified == true || p.Verified == "true" }

// personFrom changes the code into a person.
func (s *Server) personFrom(ctx context.Context, w *signWay, code, verifier, nonce string) (*wayPerson, tokenReply, error) {
	p, err := s.placeOf(ctx, w)
	if err != nil {
		return nil, tokenReply{}, err
	}
	out, err := s.tokenAsk(ctx, w, p, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {s.wayBack()}, "code_verifier": {verifier}})
	if err != nil {
		return nil, out, err
	}
	who, err := s.checkedID(ctx, w, p, out.ID, nonce)
	return who, out, err
}

func (s *Server) checkedID(ctx context.Context, w *signWay, p *oidcPlace, signed, nonce string) (*wayPerson, error) {
	who := &wayPerson{}
	if _, err := jwt.ParseWithClaims(signed, who, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		return s.keyOf(ctx, w, p, kid)
	}, jwt.WithValidMethods([]string{"RS256", "RS384", "RS512", "PS256", "ES256", "ES384"}), jwt.WithAudience(w.Client), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithLeeway(2*time.Minute)); err != nil {
		return nil, errors.New("the answer of the service is not valid: " + cutRunes(err.Error(), 160))
	}
	issuer := p.Issuer
	if w.Kind == "microsoft" && uuidForm.MatchString(who.Tenant) {
		issuer = strings.ReplaceAll(issuer, "{tenantid}", who.Tenant)
	}
	switch {
	case who.Issuer != issuer && !(w.Kind == "google" && "https://"+who.Issuer == issuer):
		return nil, errors.New("the answer comes from another service")
	case who.Subject == "" || !secure.Equal(who.Nonce, nonce):
		return nil, errors.New("the answer does not belong to this sign-in")
	case len(who.Audience) > 1 && who.Azp != w.Client:
		return nil, errors.New("the answer is meant for another program")
	}
	return who, nil
}

// addressOf is the email address of the person, or nothing where it must not be believed.
func (w *signWay) addressOf(p *wayPerson) string {
	a, err := mail.Address(strings.ToLower(strings.TrimSpace(p.Email)))
	_, domain, _ := strings.Cut(a, "@")
	ok := false
	switch w.Kind {
	case "google": // responsible for its own addresses and for those of its business customers only
		ok = p.sure() && (domain == "gmail.com" || p.Hosted != "")
	case "microsoft": // the directory of one company; in the service for everybody anyone can write any address
		if err != nil {
			a, err = mail.Address(strings.ToLower(p.Login))
			_, domain, _ = strings.Cut(a, "@")
		}
		ok = w.Company != 0
	case "oidc":
		ok = w.Company != 0 && (p.sure() || w.TrustEmail)
	}
	if err != nil || !ok || len(w.Domains) > 0 && !slices.Contains(w.Domains, domain) {
		return ""
	}
	return a
}

// ── the way there and back ──

const stateCookie = "sy_signin"

func (s *Server) wayBack() string { return s.Cfg.PublicURL + "/hooks/sign-in" }

func (s *Server) siteFor(r *http.Request, company int64) string {
	if company == 0 {
		if b := s.lookAtHost(r.Context(), hostOf(r)); b.Company != 0 {
			company = b.Company
		}
	}
	if own := s.site(company); strings.HasSuffix(own, "://"+hostOf(r)) {
		return own
	}
	return s.Cfg.PublicURL
}

// wayStart prepares a sign-in. The cookie ties it to this browser, so nobody can hand a finished one to somebody else.
func (s *Server) wayStart(w http.ResponseWriter, r *http.Request, way *signWay, link int64, hint, mailFor string) (string, error) {
	ctx := r.Context()
	p, err := s.placeOf(ctx, way)
	if err != nil {
		s.wayTrouble(ctx, way, err)
		return "", conflict(upper(way.Name) + " does not answer now. Try again in a moment, or ask your administrator.")
	}
	state, nonce, verifier, mine := secure.Token(24), secure.Token(24), secure.Token(48), secure.Token(24)
	if _, err = s.DB.Sys.Exec(ctx, "INSERT INTO signin_states(state,way_id,nonce,verifier,browser,site,link_user,mail_for) VALUES($1,$2,$3,$4,$5,$6,$7,$8)", state, way.ID, nonce, verifier, secure.SHA(mine), s.siteFor(r, way.Company), null(link), mailFor); err != nil {
		return "", err
	}
	s.stateKeep(w, mine, 15*time.Minute)
	u, err := url.Parse(p.Auth)
	if err != nil {
		return "", err
	}
	q := u.Query()
	for k, v := range map[string]string{"response_type": "code", "response_mode": "query", "client_id": way.Client, "redirect_uri": s.wayBack(), "scope": "openid email profile", "state": state, "nonce": nonce,
		"code_challenge": base64.RawURLEncoding.EncodeToString(secure.SHA(verifier)), "code_challenge_method": "S256", "login_hint": hint} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if way.Kind != "oidc" {
		q.Set("prompt", "select_account")
	}
	if way.Kind == "google" && len(way.Domains) == 1 && way.Domains[0] != "gmail.com" {
		q.Set("hd", way.Domains[0])
	}
	if mailFor != "" { // a longer right: to read and send emails until it is taken back
		if q.Set("prompt", "consent"); way.Kind == "google" {
			q.Set("scope", "openid email https://mail.google.com/")
			q.Set("access_type", "offline")
			q.Del("hd")
		} else {
			q.Set("scope", "openid email profile offline_access "+mailScopes)
		}
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (s *Server) stateKeep(w http.ResponseWriter, v string, age time.Duration) {
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: v, Path: "/api/auth", HttpOnly: true, Secure: s.Cfg.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: int(age.Seconds())})
}

func (s *Server) wayTrouble(ctx context.Context, w *signWay, err error) {
	slog.Warn("sign-in service", "way", w.ID, "err", err)
	s.DB.Sys.Exec(context.WithoutCancel(ctx), "UPDATE signin_ways SET last_error=$2 WHERE id=$1", w.ID, cutRunes(upper(err.Error()), 400))
}

// openWay finds a service that can be used now.
func (s *Server) openWay(ctx context.Context, n int64) (*signWay, error) {
	l, err := s.waysBy(ctx, "w.id=$1 AND w.enabled AND NOT EXISTS (SELECT 1 FROM companies c WHERE c.id=w.company_id AND c.status='suspended' AND coalesce(c.lock_why,'')='')", n)
	if err == nil && len(l) == 0 {
		err = notFound()
	}
	if err != nil {
		return nil, err
	}
	return l[0], nil
}

func (s *Server) wayPublic() {
	slow := func(r *http.Request) error {
		if !s.limits.ok("ways:"+s.ip(r), 900, 5*time.Minute) {
			return &Err{429, "slow_down", "Too many attempts. Wait a few minutes and try again.", ""}
		}
		return nil
	}
	show := func(l []*signWay) []M {
		out := []M{}
		for _, w := range l {
			out = append(out, M{"id": w.ID, "kind": w.Kind, "name": w.Name})
		}
		return out
	}
	// What stands on the sign-in page: the services of the platform, and those of a company at its own address or with its short name.
	s.public("GET /api/auth/ways", func(w http.ResponseWriter, r *http.Request) error {
		if err := slow(r); err != nil {
			return err
		}
		ctx, name := r.Context(), ""
		co := s.lookAtHost(ctx, hostOf(r)).Company
		if co == 0 {
			if c := r.URL.Query().Get("c"); c != "" {
				s.DB.Sys.QueryRow(ctx, "SELECT c.id FROM companies c WHERE c.slug=$1 AND EXISTS (SELECT 1 FROM signin_ways w WHERE w.company_id=c.id AND w.enabled)", c).Scan(&co)
			}
		}
		shared := true
		if co != 0 {
			u, err := s.ruleOf(ctx, co)
			if err != nil {
				return err
			}
			shared = u.SharedWays
			s.DB.Sys.QueryRow(ctx, "SELECT name FROM companies WHERE id=$1", co).Scan(&name)
		}
		l, err := s.waysBy(ctx, "w.enabled AND (w.company_id=nullif($1::bigint,0) OR w.company_id IS NULL AND $2)", co, shared)
		if err != nil {
			return err
		}
		var find bool
		if co == 0 {
			s.DB.Sys.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM signin_domains d JOIN signin_ways w ON w.company_id=d.company_id AND w.enabled WHERE d.ok_at IS NOT NULL)").Scan(&find)
		}
		writeJSON(w, 200, M{"ways": show(l), "company": name, "find": find})
		return nil
	})
	// Somebody types the address, and the domain says where they sign in. The answer does not say who has an account.
	s.public("POST /api/auth/ways", func(w http.ResponseWriter, r *http.Request) error {
		if err := slow(r); err != nil {
			return err
		}
		var in struct{ Email string }
		if err := body(r, &in); err != nil {
			return err
		}
		_, domain, _ := strings.Cut(strings.ToLower(strings.TrimSpace(in.Email)), "@")
		l, err := s.waysBy(r.Context(), "w.enabled AND w.company_id=(SELECT company_id FROM signin_domains WHERE domain=$1 AND ok_at IS NOT NULL)", domain)
		writeJSON(w, 200, M{"ways": show(l)})
		return err
	})
	s.public("GET /api/auth/go/{id}", func(w http.ResponseWriter, r *http.Request) error {
		to := func(err error) error {
			http.Redirect(w, r, "/login?sign=service", http.StatusFound)
			return nil
		}
		if err := slow(r); err != nil {
			return to(err)
		}
		n, err := pathID(r, "id")
		if err != nil {
			return to(err)
		}
		way, err := s.openWay(r.Context(), n)
		if err != nil {
			return to(err)
		}
		u, err := s.wayStart(w, r, way, 0, cutRunes(r.URL.Query().Get("email"), 200), "")
		if err != nil {
			return to(err)
		}
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, u, http.StatusFound)
		return nil
	})
	// The service knows one address only. From there it goes on to the address where the person began, which has the cookie.
	s.public("GET /hooks/sign-in", func(w http.ResponseWriter, r *http.Request) error {
		q, site := r.URL.Query(), s.Cfg.PublicURL
		s.DB.Sys.QueryRow(r.Context(), "SELECT site FROM signin_states WHERE state=$1", q.Get("state")).Scan(&site)
		on := url.Values{"state": {q.Get("state")}}
		for _, k := range []string{"code", "error"} {
			if v := q.Get(k); v != "" {
				on.Set(k, v)
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, site+"/api/auth/back?"+on.Encode(), http.StatusFound)
		return nil
	})
	s.public("GET /api/auth/back", s.wayReturn)
	s.public("POST /api/auth/code", s.wayCode)
	s.handle("GET /api/me/ways", "self", func(r *http.Request, id *Ident) (any, error) {
		if id.rule == nil {
			return M{"rows": []M{}}, nil
		}
		var own int64
		s.DB.Sys.QueryRow(r.Context(), "SELECT coalesce(company_id,0) FROM users WHERE id=$1", id.User).Scan(&own)
		rows, err := db.List(r.Context(), s.DB.Sys, `SELECT w.id,w.kind,w.name,l.id IS NOT NULL AS linked,l.email,l.last_at FROM signin_ways w LEFT JOIN signin_links l ON l.way_id=w.id AND l.user_id=$1
			WHERE w.enabled AND (coalesce(w.company_id,0)=$2 OR w.company_id IS NULL AND $3) ORDER BY w.id`, id.User, own, id.rule.SharedWays)
		return M{"rows": rows}, err
	})
	s.public("POST /api/me/ways/{id}", func(w http.ResponseWriter, r *http.Request) error { // it sets a cookie
		id, err := s.identify(r)
		if err == nil {
			err = id.allow("self")
		}
		if err != nil {
			return err
		}
		var in struct{ Password string }
		if err = body(r, &in); err != nil {
			return err
		}
		if err = s.askPassword(r, id, in.Password); err != nil {
			return err
		}
		n, err := pathID(r, "id")
		if err != nil {
			return err
		}
		way, err := s.openWay(r.Context(), n)
		if err != nil {
			return err
		}
		if !s.mayUse(r.Context(), way, id) {
			return notFound()
		}
		u, err := s.wayStart(w, r, way, id.User, id.Email, "")
		if err != nil {
			return err
		}
		writeJSON(w, 200, M{"url": u})
		return nil
	})
	s.handle("DELETE /api/me/ways/{id}", "self", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		if id.way == n {
			return nil, conflict("You are signed in with it now. Sign in with your password first.")
		}
		t, err := s.DB.Sys.Exec(r.Context(), "DELETE FROM signin_links WHERE user_id=$1 AND way_id=$2", id.User, n)
		if err == nil && t.RowsAffected() == 0 {
			err = notFound()
		}
		if err != nil {
			return nil, err
		}
		s.DB.Sys.Exec(r.Context(), "UPDATE sessions SET revoked_at=now() WHERE user_id=$1 AND way_id=$2 AND revoked_at IS NULL", id.User, n)
		s.idents.Delete(id.User)
		s.audit(r, id, "way_removed", "user", id.User, nil)
		return nil, nil
	})
}

// mayUse says whether a person can come with a service: one of their own company, or one of the platform if the company allows it.
func (s *Server) mayUse(ctx context.Context, w *signWay, id *Ident) bool {
	var own int64
	var guest bool
	if s.DB.Sys.QueryRow(ctx, "SELECT coalesce(company_id,0),client_id IS NOT NULL FROM users WHERE id=$1", id.User).Scan(&own, &guest) != nil || guest {
		return false
	}
	return w.Company == own || w.Company == 0 && (id.rule == nil || id.rule.SharedWays)
}

// What can go wrong at the sign-in page. The words are in the panel; only the key is in the address.
type signStop string

func (e signStop) Error() string { return string(e) }

func (s *Server) wayReturn(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	linking, err := s.wayFinish(w, r)
	to := "/"
	if linking {
		to = "/account"
	}
	var stop signStop
	var e *Err
	switch {
	case err == nil:
	case errors.As(err, &stop):
		to = map[bool]string{true: "/account", false: "/login"}[linking]
		if stop == "mailserver" || stop == "mailbox" {
			to = map[signStop]string{"mailserver": "/mail-server", "mailbox": "/support-mailboxes"}[stop]
		}
		to += "?sign=" + string(stop)
	case errors.As(err, &e) && slices.Contains([]string{"network", "suspended", "closed"}, e.Code):
		to = "/login?sign=" + e.Code
	default:
		slog.Error("sign-in with a service", "err", err)
		to = "/login?sign=service"
	}
	http.Redirect(w, r, to, http.StatusFound)
	return nil
}

func (s *Server) browserOf(r *http.Request) []byte {
	c, err := r.Cookie(stateCookie)
	if err != nil {
		return secure.SHA("nobody" + secure.Token(8))
	}
	return secure.SHA(c.Value)
}

func (s *Server) wayFinish(w http.ResponseWriter, r *http.Request) (linking bool, err error) {
	ctx, q := r.Context(), r.URL.Query()
	if !s.limits.ok("ways:"+s.ip(r), 900, 5*time.Minute) {
		return false, signStop("slow")
	}
	var n, link int64
	var nonce, verifier, mailFor string
	// The row can be used once, whatever happens next.
	err = s.DB.Sys.QueryRow(ctx, "UPDATE signin_states SET verifier='' FROM (SELECT state,verifier v FROM signin_states WHERE state=$1 FOR UPDATE) o WHERE signin_states.state=o.state AND browser=$2 AND o.v<>'' AND at>now()-interval '15 minutes' RETURNING way_id,nonce,o.v,coalesce(link_user,0),mail_for", q.Get("state"), s.browserOf(r)).
		Scan(&n, &nonce, &verifier, &link, &mailFor)
	if db.NotFound(err) {
		return false, signStop("old")
	} else if err != nil {
		return false, err
	}
	linking = link != 0
	if q.Get("error") != "" || q.Get("code") == "" {
		return linking, signStop("stopped")
	}
	way, err := s.openWay(ctx, n)
	if err != nil {
		return linking, signStop("service")
	}
	who, tokens, err := s.personFrom(ctx, way, q.Get("code"), verifier, nonce)
	if err != nil {
		s.wayTrouble(ctx, way, err)
		return linking, signStop("service")
	}
	s.DB.Sys.Exec(ctx, "UPDATE signin_ways SET last_used_at=now(),last_error='' WHERE id=$1", way.ID)
	if linking {
		id, err := s.loadIdent(ctx, link)
		if err != nil {
			return true, err
		}
		if mailFor != "" {
			if err = s.mailLinked(r, id, way, mailFor, who, tokens); err == nil {
				err = signStop("mail" + mailFor)
			}
			return true, err
		}
		t, err := s.DB.Sys.Exec(ctx, "INSERT INTO signin_links(way_id,user_id,subject,email) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING", way.ID, link, who.Subject, cutRunes(first(who.Email, who.Login), 200))
		if err != nil {
			return true, err
		}
		if t.RowsAffected() == 0 {
			return true, signStop("taken")
		}
		s.audit(r, id, "way_added", "user", link, M{"service": way.Name})
		return true, signStop("linked")
	}
	id, err := s.wayPersonHere(r, way, who)
	if err != nil {
		return false, err
	}
	if id.totp && !way.TrustSecond {
		if _, err = s.DB.Sys.Exec(ctx, "UPDATE signin_states SET user_id=$2,at=now() WHERE state=$1", q.Get("state"), id.User); err != nil {
			return false, err
		}
		return false, signStop("code")
	}
	s.stateKeep(w, "", -time.Hour)
	_, err = s.enter(w, r, id, way.ID, way.Name)
	return false, err
}

// wayPersonHere finds the person, or makes a new one where the company wants that.
func (s *Server) wayPersonHere(r *http.Request, way *signWay, who *wayPerson) (*Ident, error) {
	ctx := r.Context()
	var user, own int64
	var status string
	var super, guest bool
	err := s.DB.Sys.QueryRow(ctx, "SELECT u.id,u.status FROM signin_links l JOIN users u ON u.id=l.user_id WHERE l.way_id=$1 AND l.subject=$2", way.ID, who.Subject).Scan(&user, &status)
	if err != nil && !db.NotFound(err) {
		return nil, err
	}
	if user == 0 {
		address := way.addressOf(who)
		if address == "" {
			return nil, signStop("unknown")
		}
		err = s.DB.Sys.QueryRow(ctx, "SELECT id,status,coalesce(company_id,0),is_super,client_id IS NOT NULL FROM users WHERE lower(email)=$1", address).Scan(&user, &status, &own, &super, &guest)
		switch {
		case db.NotFound(err):
			if user, err = s.wayNewPerson(r, way, who, address); err != nil {
				return nil, err
			}
			status = "active"
		case err != nil:
			return nil, err
		case super || guest || way.Company != 0 && own != way.Company:
			return nil, signStop("unknown")
		}
		t, err := s.DB.Sys.Exec(ctx, "INSERT INTO signin_links(way_id,user_id,subject,email) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING", way.ID, user, who.Subject, address)
		if err != nil {
			return nil, err
		}
		if t.RowsAffected() == 0 { // the address went on to somebody else at the service
			return nil, signStop("other")
		}
	}
	if status != "active" {
		return nil, signStop("unknown")
	}
	id, err := s.loadIdent(ctx, user)
	if err != nil {
		return nil, err
	}
	if !s.mayUse(ctx, way, id) {
		return nil, signStop("unknown")
	}
	s.DB.Sys.Exec(ctx, "UPDATE signin_links SET last_at=now() WHERE way_id=$1 AND user_id=$2", way.ID, user)
	return id, nil
}

func (s *Server) wayNewPerson(r *http.Request, way *signWay, who *wayPerson, address string) (int64, error) {
	if way.Company == 0 || !way.Make || way.Role == 0 {
		return 0, signStop("unknown")
	}
	ctx := r.Context()
	var user int64
	name := cutRunes(strings.TrimSpace(first(who.Name, address)), 120)
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		var max, n int
		if err := tx.QueryRow(ctx, "SELECT max_users FROM companies WHERE id=$1 FOR UPDATE", way.Company).Scan(&max); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM users WHERE company_id=$1 AND status='active' AND client_id IS NULL", way.Company).Scan(&n); err != nil {
			return err
		}
		if n >= max {
			return signStop("full")
		}
		return tx.QueryRow(ctx, "INSERT INTO users(company_id,role_id,name,email,password_hash) VALUES($1,$2,$3,$4,$5) RETURNING id", way.Company, way.Role, name, address, secure.HashPassword(secure.Token(32))).Scan(&user)
	})
	if err != nil {
		return 0, err
	}
	s.audit(r, &Ident{User: user, Company: way.Company, Name: name}, "created", "users", user, M{"by": way.Name})
	s.changed("users", way.Company)
	return user, nil
}

// wayCode is the second step of somebody who came back from a service that does not ask for one itself.
func (s *Server) wayCode(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Code string }
	if err := body(r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	if !s.limits.ok("login:"+s.ip(r), 30, 5*time.Minute) {
		return &Err{429, "slow_down", "Too many attempts. Wait a few minutes and try again.", ""}
	}
	var state, sealed string
	var user, n, last int64
	err := s.DB.Sys.QueryRow(ctx, `UPDATE signin_states t SET tries=tries+1 FROM users u WHERE u.id=t.user_id AND t.browser=$1 AND t.at>now()-interval '10 minutes' AND t.tries<6 AND u.status='active' AND u.totp_enabled
		RETURNING t.state,t.way_id,u.id,u.totp_secret,u.totp_last_step`, s.browserOf(r)).Scan(&state, &n, &user, &sealed, &last)
	if db.NotFound(err) {
		return &Err{410, "old", "This took too long. Begin the sign-in again.", ""}
	} else if err != nil {
		return err
	}
	if ok, err := s.secondStep(ctx, user, sealed, last, in.Code); err != nil {
		return err
	} else if !ok {
		return &Err{401, "wrong_code", "That code is not right or was already used.", "code"}
	}
	s.limits.forgive("login:" + s.ip(r))
	s.DB.Sys.Exec(ctx, "DELETE FROM signin_states WHERE state=$1", state)
	way, err := s.openWay(ctx, n)
	if err != nil {
		return err
	}
	id, err := s.loadIdent(ctx, user)
	if err != nil {
		return err
	}
	if !s.mayUse(ctx, way, id) {
		return errAuth
	}
	s.stateKeep(w, "", -time.Hour)
	access, err := s.enter(w, r, id, n, way.Name)
	if err != nil {
		return err
	}
	writeJSON(w, 200, M{"access": access})
	return nil
}

// ── the panel ──

var (
	tenantForm = regexp.MustCompile(`^([0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}|([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,24})$`)
	everybody  = []string{"common", "organizations", "consumers"}
)

func (s *Server) wayRoutes(at, perm string, co func(*Ident) int64) {
	h := s.handle
	page := func(r *http.Request, company int64) (any, error) {
		ctx := r.Context()
		l, err := s.waysBy(ctx, "coalesce(w.company_id,0)=$1", company)
		if err != nil {
			return nil, err
		}
		if l == nil {
			l = []*signWay{}
		}
		out := M{"rows": l, "back": s.wayBack(), "address": s.site(company) + "/login"}
		if company != 0 {
			var slug string
			s.DB.Sys.QueryRow(ctx, "SELECT slug FROM companies WHERE id=$1", company).Scan(&slug)
			if s.site(company) == s.Cfg.PublicURL {
				out["address"] = s.Cfg.PublicURL + "/login?c=" + url.QueryEscape(slug)
			}
			if out["domains"], err = db.List(ctx, s.DB.Sys, "SELECT id,domain,code,ok_at,checked_at FROM signin_domains WHERE company_id=$1 ORDER BY domain", company); err != nil {
				return nil, err
			}
			if out["shared"], err = db.List(ctx, s.DB.Sys, "SELECT id,kind,name FROM signin_ways WHERE company_id IS NULL AND enabled ORDER BY id"); err != nil {
				return nil, err
			}
			u, err := s.ruleOf(ctx, company)
			if err != nil {
				return nil, err
			}
			out["shared_ways"] = u.SharedWays
		}
		return out, nil
	}
	h("GET "+at+"/ways", perm, func(r *http.Request, id *Ident) (any, error) { return page(r, co(id)) })
	save := func(r *http.Request, id *Ident) (any, error) {
		ctx, company := r.Context(), co(id)
		if err := s.fullRights(ctx, id, company); err != nil {
			return nil, err
		}
		w := &signWay{Enabled: true, Company: company, Domains: []string{}}
		if r.PathValue("id") != "" {
			n, err := pathID(r, "id")
			if err != nil {
				return nil, err
			}
			l, err := s.waysBy(ctx, "w.id=$1 AND coalesce(w.company_id,0)=$2", n, company)
			if err != nil {
				return nil, err
			} else if len(l) == 0 {
				return nil, notFound()
			}
			w = l[0]
		}
		was := *w
		in := struct {
			*signWay
			Secret string `json:"secret"`
		}{signWay: w}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		w.ID, w.Company = was.ID, company
		if was.ID != 0 {
			w.Kind = was.Kind
		}
		if err := s.wayCheck(ctx, id, w); err != nil {
			return nil, err
		}
		other := was.ID == 0 || was.Client != w.Client || was.Issuer != w.Issuer
		if in.Secret = strings.TrimSpace(in.Secret); in.Secret != "" {
			w.Secret = s.Box.Seal(in.Secret)
		} else if w.Secret = was.Secret; other {
			return nil, badField("secret", "Enter the client secret.")
		}
		if w.Enabled {
			s.places.Delete(s.wayAddress(w)) // saving asks the service again
			if _, err := s.placeOf(ctx, w); err != nil {
				return nil, badField(map[bool]string{true: "issuer", false: "name"}[w.Kind != "google"], upper(err.Error())+".")
			}
		}
		if was.ID != 0 && was.Enabled && !w.Enabled {
			if err := s.lastWay(ctx, w); err != nil {
				return nil, err
			}
		}
		err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
			if was.ID != 0 && other { // who somebody was at the old service means nothing at the new one
				if _, err := tx.Exec(ctx, "DELETE FROM signin_links WHERE way_id=$1", w.ID); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, "UPDATE sessions SET revoked_at=now() WHERE way_id=$1 AND revoked_at IS NULL", w.ID); err != nil {
					return err
				}
			}
			if was.ID == 0 {
				return tx.QueryRow(ctx, "INSERT INTO signin_ways(company_id,kind,name,issuer,client_id,secret_enc,domains,make_people,role_id,trust_second,trust_email,mailboxes,enabled) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING id",
					null(company), w.Kind, w.Name, w.Issuer, w.Client, w.Secret, w.Domains, w.Make, null(w.Role), w.TrustSecond, w.TrustEmail, w.Mail, w.Enabled).Scan(&w.ID)
			}
			_, err := tx.Exec(ctx, "UPDATE signin_ways SET name=$2,issuer=$3,client_id=$4,secret_enc=$5,domains=$6,make_people=$7,role_id=$8,trust_second=$9,trust_email=$10,mailboxes=$11,enabled=$12 WHERE id=$1",
				w.ID, w.Name, w.Issuer, w.Client, w.Secret, w.Domains, w.Make, null(w.Role), w.TrustSecond, w.TrustEmail, w.Mail, w.Enabled)
			return err
		})
		if err != nil {
			return nil, err
		}
		s.signWays.Delete(w.ID)
		s.forgetPeople()
		s.audit(r, id, map[bool]string{true: "created", false: "changed"}[was.ID == 0], "signin_ways", w.ID, M{"name": w.Name, "kind": w.Kind, "client_id": w.Client, "issuer": w.Issuer, "on": w.Enabled, "new_people": w.Make, "trust_second": w.TrustSecond})
		s.changed("devices", company)
		return page(r, company)
	}
	h("POST "+at+"/ways", perm, save)
	h("PUT "+at+"/ways/{id}", perm, save)
	h("DELETE "+at+"/ways/{id}", perm, func(r *http.Request, id *Ident) (any, error) {
		ctx, company := r.Context(), co(id)
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		l, err := s.waysBy(ctx, "w.id=$1 AND coalesce(w.company_id,0)=$2", n, company)
		if err != nil {
			return nil, err
		} else if len(l) == 0 {
			return nil, notFound()
		}
		if err = s.lastWay(ctx, l[0]); err != nil {
			return nil, err
		}
		if _, err = s.DB.Sys.Exec(ctx, "DELETE FROM signin_ways WHERE id=$1", n); err != nil { // its sign-ins go with it
			return nil, err
		}
		s.signWays.Delete(n)
		s.forgetPeople()
		s.audit(r, id, "deleted", "signin_ways", n, M{"name": l[0].Name})
		s.changed("devices", company)
		return page(r, company)
	})
	if perm == "super" {
		return
	}
	h("POST "+at+"/domains", perm, func(r *http.Request, id *Ident) (any, error) {
		var in struct{ Domain string }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		d := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(in.Domain)), "@")
		if !hostName.MatchString(d) {
			return nil, badField("domain", "Write what comes after the @ in your email addresses, for example example.com")
		}
		if _, err := s.DB.Sys.Exec(r.Context(), "INSERT INTO signin_domains(company_id,domain,code) VALUES($1,$2,$3)", id.Company, d, "sign-in="+secure.Hex(16)); err != nil {
			return nil, err
		}
		s.audit(r, id, "created", "signin_domains", d, nil)
		return page(r, id.Company)
	})
	h("POST "+at+"/domains/{id}/check", perm, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx, stop := context.WithTimeout(r.Context(), 12*time.Second)
		defer stop()
		var domain, code string
		if err = s.DB.Sys.QueryRow(ctx, "SELECT domain,code FROM signin_domains WHERE id=$1 AND company_id=$2", n, id.Company).Scan(&domain, &code); err != nil {
			return nil, notFound()
		}
		l, err := s.dns.LookupTXT(ctx, "_signin."+domain)
		var none *net.DNSError
		if err != nil && !(errors.As(err, &none) && none.IsNotFound) {
			return nil, conflict("The DNS did not answer. Try again in some minutes.")
		}
		ok := slices.ContainsFunc(l, func(v string) bool { return secure.Equal(strings.TrimSpace(v), code) })
		if ok { // whoever can write the record owns the domain, even if another company had it before
			err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, "UPDATE signin_domains SET ok_at=NULL WHERE domain=$1 AND id<>$2", domain, n); err != nil {
					return err
				}
				_, err := tx.Exec(ctx, "UPDATE signin_domains SET ok_at=coalesce(ok_at,now()),checked_at=now() WHERE id=$1", n)
				return err
			})
		} else {
			_, err = s.DB.Sys.Exec(ctx, "UPDATE signin_domains SET ok_at=NULL,checked_at=now() WHERE id=$1", n)
		}
		if err != nil {
			return nil, err
		}
		return page(r, id.Company)
	})
	h("DELETE "+at+"/domains/{id}", perm, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		t, err := s.DB.Sys.Exec(r.Context(), "DELETE FROM signin_domains WHERE id=$1 AND company_id=$2", n, id.Company)
		if err != nil {
			return nil, err
		} else if t.RowsAffected() == 0 {
			return nil, notFound()
		}
		s.audit(r, id, "deleted", "signin_domains", n, nil)
		return page(r, id.Company)
	})
}

// fullRights: whoever chooses the service can sign in as anybody of the company. So only somebody who may do everything anyway can.
func (s *Server) fullRights(ctx context.Context, id *Ident, company int64) error {
	if id.Super || company == 0 {
		return nil
	}
	var all []string
	if err := s.DB.Sys.QueryRow(ctx, "SELECT coalesce(array_agg(DISTINCT p),'{}') FROM users u JOIN roles r ON r.id=u.role_id CROSS JOIN unnest(r.permissions) p WHERE u.company_id=$1 AND u.status='active'", company).Scan(&all); err != nil {
		return err
	}
	if !hasAll(id, all) {
		return &Err{403, "forbidden", "With a sign-in service you could open every account. Only somebody with all rights of the company can set it up.", ""}
	}
	return nil
}

// lastWay keeps the only service while people have no password.
func (s *Server) lastWay(ctx context.Context, w *signWay) error {
	if w.Company == 0 { // companies may count on a service of the platform
		var name string
		err := s.DB.Sys.QueryRow(ctx, `SELECT c.name FROM signin_rules u JOIN companies c ON c.id=u.company_id WHERE u.password_for='roles' AND u.shared_ways AND c.status<>'suspended'
			AND NOT EXISTS (SELECT 1 FROM signin_ways x WHERE x.enabled AND x.id<>$1 AND (x.company_id=c.id OR x.company_id IS NULL)) ORDER BY c.name LIMIT 1`, w.ID).Scan(&name)
		if err == nil {
			return conflict(name + " lets its people sign in with this service only. They have to allow passwords again first.")
		} else if !db.NotFound(err) {
			return err
		}
	}
	u, err := s.ruleOf(ctx, w.Company)
	if err != nil || u.Password == "all" {
		return err
	}
	var more bool
	if err = s.DB.Sys.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM signin_ways WHERE enabled AND id<>$1 AND (coalesce(company_id,0)=$2 OR company_id IS NULL AND $3))", w.ID, w.Company, u.SharedWays).Scan(&more); err == nil && !more {
		err = conflict("Your people sign in with this service only. Allow passwords again under Sign-in rules first.")
	}
	return err
}

func (s *Server) wayCheck(ctx context.Context, id *Ident, w *signWay) error {
	usual := map[string]string{"google": "Google", "microsoft": "Microsoft", "oidc": ""}
	if _, ok := usual[w.Kind]; !ok {
		return badField("kind", "Choose a service.")
	}
	if w.Name = cutRunes(first(strings.TrimSpace(w.Name), usual[w.Kind]), 60); w.Name == "" {
		return badField("name", "Give it the name that your people know.")
	}
	if w.Client = strings.TrimSpace(w.Client); w.Client == "" || len(w.Client) > 300 {
		return badField("client_id", "Enter the client ID.")
	}
	w.Issuer = strings.TrimSpace(w.Issuer)
	switch w.Kind {
	case "google":
		w.Issuer = ""
	case "microsoft":
		w.Issuer = strings.ToLower(w.Issuer)
		if w.Company == 0 && w.Issuer == "" {
			w.Issuer = "organizations"
		}
		if shared := slices.Contains(everybody, w.Issuer); shared && w.Company != 0 || !shared && !tenantForm.MatchString(w.Issuer) {
			return badField("issuer", "Enter the directory (tenant) ID of your company. You find it in Microsoft Entra under Overview.")
		}
	default:
		u, err := url.Parse(w.Issuer)
		if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil || u.Scheme != "https" && !(s.Cfg.AllowPrivateHTTP && u.Scheme == "http") {
			return badField("issuer", "Enter the address of the service. It starts with https://")
		}
		w.Issuer = strings.TrimRight(w.Issuer, "/")
	}
	l := []string{}
	for _, d := range w.Domains {
		if d = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(d)), "@"); d == "" {
			continue
		}
		if !hostName.MatchString(d) {
			return badField("domains", "“"+d+"” is no domain. Write for example example.com")
		}
		l = append(l, d)
	}
	slices.Sort(l)
	if w.Domains = slices.Compact(l); len(l) > 50 {
		return badField("domains", "There can be 50 domains at most.")
	}
	if w.Company == 0 {
		w.Make, w.Role, w.TrustEmail = false, 0, false
	}
	if !w.Make {
		w.Role = 0
		return nil
	}
	if w.Kind == "google" && len(w.Domains) == 0 {
		return badField("domains", "Write the domain of your company. Otherwise everybody with a Google account would get in.")
	}
	var perms []string
	if s.DB.Sys.QueryRow(ctx, "SELECT permissions FROM roles WHERE id=$1 AND company_id=$2", w.Role, w.Company).Scan(&perms) != nil {
		return badField("role_id", "Choose the role that new people get.")
	}
	if !hasAll(id, perms) {
		return badField("role_id", "This role has permissions that you do not have yourself.")
	}
	return nil
}
