package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/secure"
)

// Signing in at Google, LinkedIn and TikTok. Each of them wants an app: the platform enters one for everybody,
// and a company may use its own. The person comes back to /hooks/signin, which leads on to the panel of the
// company. Only the person who started can finish there, so nobody can hand a sign-in to somebody else.

const signEdit = netEdit + "|meta.edit"

type netMaker struct {
	Name, Auth, Token string
	Scopes            map[string]string // what we ask for, by goal
	Extra             url.Values
	Client, Sep       string // how it calls the client ID, and what stands between the scopes
}

func (m *netMaker) scope(goal string) string {
	if m.Sep == "" {
		return m.Scopes[goal]
	}
	return strings.ReplaceAll(m.Scopes[goal], " ", m.Sep)
}

func (m *netMaker) client() string { return first(m.Client, "client_id") }

var netMakers = map[string]*netMaker{
	"google": {Name: "Google", Auth: "gauth", Token: "gtoken", Extra: url.Values{"access_type": {"offline"}, "prompt": {"consent"}},
		Scopes: map[string]string{"sales": "openid email https://www.googleapis.com/auth/datamanager", "search": "openid email https://www.googleapis.com/auth/webmasters", "business": "openid email https://www.googleapis.com/auth/business.manage",
			"youtube": "openid email https://www.googleapis.com/auth/youtube.upload https://www.googleapis.com/auth/youtube.readonly"}},
	"linkedin": {Name: "LinkedIn", Auth: "liauth", Token: "litoken", Scopes: map[string]string{"sales": "r_ads rw_conversions"}},
	// LinkedIn gives the right to post on pages only to an app that has no other product.
	"linkedin_pages": {Name: "LinkedIn", Auth: "liauth", Token: "litoken", Scopes: map[string]string{"pages": "rw_organization_admin w_organization_social"}},
	"tiktok":         {Name: "TikTok", Auth: "ttauth", Token: "tttoken", Client: "client_key", Sep: ",", Scopes: map[string]string{"posts": "user.info.basic video.publish"}},
}

var netHosts = map[string]string{
	"gauth": "https://accounts.google.com/o/oauth2/v2/auth", "gtoken": "https://oauth2.googleapis.com/token", "gdm": "https://datamanager.googleapis.com",
	"liauth": "https://www.linkedin.com/oauth/v2/authorization", "litoken": "https://www.linkedin.com/oauth/v2/accessToken", "li": "https://api.linkedin.com",
	"ttbiz": "https://business-api.tiktok.com", "ttopen": "https://open.tiktokapis.com", "ttauth": "https://www.tiktok.com/v2/auth/authorize/", "tttoken": "https://open.tiktokapis.com/v2/oauth/token/",
	"gapi": "https://www.googleapis.com", "gsc": "https://searchconsole.googleapis.com", "indexnow": "https://api.indexnow.org", "gbacc": "https://mybusinessaccountmanagement.googleapis.com", "gbinfo": "https://mybusinessbusinessinformation.googleapis.com", "gbiz": "https://mybusiness.googleapis.com",
}

func (s *Server) netAt(name string) string {
	if t := s.Cfg.NetTestHost; t != "" { // a stand-in for development
		return t + "/" + name
	}
	return netHosts[name]
}

func (s *Server) netWeb(who, host, token string, why ...string) *crmWeb {
	w := &crmWeb{http: s.Out.HTTP(30 * time.Second), who: who, base: s.netAt(host), head: map[string]string{}, why: crmWhy(why...)}
	if token != "" {
		w.head["Authorization"] = "Bearer " + token
	}
	return w
}

func (s *Server) signBack() string { return s.Cfg.PublicURL + "/hooks/signin" }

func (s *Server) netSignRoutes() {
	h := s.handle
	// The apps. $1 is the company, or nothing for the platform.
	for _, x := range []struct{ at, perm string }{{"/api/platform/net-apps", "super"}, {"/api/net/apps", signEdit}} {
		of := func(id *Ident) any {
			if x.perm == "super" {
				return nil
			}
			return id.Company
		}
		h("GET "+x.at, x.perm, func(r *http.Request, id *Ident) (any, error) {
			rows, err := db.List(r.Context(), s.DB.Sys, `SELECT p AS provider,a.client_id,a.id IS NOT NULL AS set,(SELECT count(*) FROM net_logins l WHERE l.app_id=a.id) AS logins,
				$1::bigint IS NOT NULL AND EXISTS (SELECT 1 FROM net_apps o WHERE o.provider=p AND o.company_id IS NULL) AS shared FROM unnest($2::text[]) WITH ORDINALITY u(p,n) LEFT JOIN net_apps a ON a.provider=p AND a.company_id IS NOT DISTINCT FROM $1::bigint ORDER BY n`, of(id), []string{"google", "linkedin", "linkedin_pages", "tiktok"})
			return M{"rows": rows, "back": s.signBack()}, err
		})
		h("PUT "+x.at+"/{provider}", x.perm, func(r *http.Request, id *Ident) (any, error) {
			m := netMakers[r.PathValue("provider")]
			if m == nil {
				return nil, notFound()
			}
			var in struct {
				Client string `json:"client_id"`
				Secret string `json:"secret"`
			}
			if err := body(r, &in); err != nil {
				return nil, err
			}
			if in.Client = strings.TrimSpace(in.Client); in.Client == "" || len(in.Client) > 300 {
				return nil, badField("client_id", "Enter the client ID.")
			}
			ctx, enc := r.Context(), ""
			if in.Secret = strings.TrimSpace(in.Secret); in.Secret != "" {
				if len(in.Secret) > 500 {
					return nil, badField("secret", "This is too long for a client secret.")
				}
				enc = s.Box.Seal(in.Secret)
			}
			var row int64
			var was string
			err := s.DB.Sys.QueryRow(ctx, "SELECT id,client_id FROM net_apps WHERE provider=$1 AND company_id IS NOT DISTINCT FROM $2::bigint", r.PathValue("provider"), of(id)).Scan(&row, &was)
			if err != nil && !db.NotFound(err) {
				return nil, err
			}
			if enc == "" && was != in.Client {
				return nil, badField("secret", "Enter the client secret.")
			}
			if row != 0 && was != in.Client { // sign-ins of another app are worth nothing
				if _, err = s.DB.Sys.Exec(ctx, "DELETE FROM net_logins WHERE app_id=$1", row); err != nil {
					return nil, err
				}
			}
			if _, err = s.DB.Sys.Exec(ctx, "INSERT INTO net_apps(company_id,provider,client_id,secret_enc) VALUES($1,$2,$3,$4) ON CONFLICT (company_id,provider) DO UPDATE SET client_id=excluded.client_id,secret_enc=coalesce(nullif(excluded.secret_enc,''),net_apps.secret_enc)", of(id), r.PathValue("provider"), in.Client, enc); err != nil {
				return nil, err
			}
			s.audit(r, id, "changed", "net_apps", r.PathValue("provider"), M{"client_id": in.Client})
			return M{"ok": true}, nil
		})
		h("DELETE "+x.at+"/{provider}", x.perm, func(r *http.Request, id *Ident) (any, error) {
			t, err := s.DB.Sys.Exec(r.Context(), "DELETE FROM net_apps WHERE provider=$1 AND company_id IS NOT DISTINCT FROM $2::bigint", r.PathValue("provider"), of(id))
			if err == nil && t.RowsAffected() == 0 {
				return nil, notFound()
			}
			s.audit(r, id, "deleted", "net_apps", r.PathValue("provider"), nil)
			return M{"ok": true}, err
		})
	}
	h("POST /api/net/signin", signEdit, s.signStart)
	h("POST /api/net/signin/finish", signEdit, s.signFinish)
	h("DELETE /api/net/logins/{id}", signEdit, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			t, err := tx.Exec(r.Context(), "DELETE FROM net_logins WHERE id=$1", n)
			if err == nil && t.RowsAffected() == 0 {
				return notFound()
			}
			return err
		}); err != nil {
			return nil, err
		}
		s.audit(r, id, "deleted", "net_logins", n, nil)
		return M{"ok": true}, nil
	})
	s.public("GET /hooks/signin", func(w http.ResponseWriter, r *http.Request) error {
		q := r.URL.Query()
		site := s.Cfg.PublicURL
		s.DB.Sys.QueryRow(r.Context(), "SELECT site FROM net_states WHERE state=$1", q.Get("state")).Scan(&site)
		on := url.Values{"state": {q.Get("state")}}
		for _, k := range []string{"code", "error"} {
			if v := q.Get(k); v != "" {
				on.Set(k, v)
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, site+"/signed-in?"+on.Encode(), http.StatusFound)
		return nil
	})
}

// signStart gives the address of the sign-in page. ref is the network that the sign-in is for.
func (s *Server) signStart(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Provider string `json:"provider"`
		Goal     string `json:"goal"`
		Ref      *int64 `json:"ref"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	m := netMakers[in.Provider]
	if m == nil || m.Scopes[in.Goal] == "" {
		return nil, badField("provider", "Choose a network.")
	}
	ctx := r.Context()
	if in.Goal == "sales" {
		if in.Ref == nil {
			return nil, badField("ref", "Choose a network.")
		}
		if err := s.tenant(r, id, func(tx pgx.Tx) error {
			var kind string
			err := tx.QueryRow(ctx, "SELECT kind FROM networks WHERE id=$1", *in.Ref).Scan(&kind)
			if db.NotFound(err) || err == nil && kind != in.Provider {
				return badField("ref", "Choose a network.")
			}
			return err
		}); err != nil {
			return nil, err
		}
	}
	var app int64
	var client string
	err := s.DB.Sys.QueryRow(ctx, "SELECT id,client_id FROM net_apps WHERE provider=$1 AND (company_id=$2 OR company_id IS NULL) ORDER BY company_id NULLS LAST LIMIT 1", in.Provider, id.Company).Scan(&app, &client)
	if db.NotFound(err) {
		return nil, conflict("There is no app for " + m.Name + " yet. Enter your own one, or ask your provider to add one.")
	} else if err != nil {
		return nil, err
	}
	// Back to where the person is signed in: the address of the platform, or the own one of the company.
	site := s.Cfg.PublicURL
	if own := s.site(id.Company); strings.HasSuffix(own, "://"+r.Host) {
		site = own
	}
	state := secure.Token(24)
	if _, err = s.DB.Sys.Exec(ctx, "WITH old AS (DELETE FROM net_states WHERE at<now()-interval '1 hour') INSERT INTO net_states(state,company_id,user_id,app_id,provider,goal,ref,site) VALUES($1,$2,$3,$4,$5,$6,$7,$8)", state, id.Company, id.User, app, in.Provider, in.Goal, in.Ref, site); err != nil {
		return nil, err
	}
	q := url.Values{"response_type": {"code"}, m.client(): {client}, "redirect_uri": {s.signBack()}, "scope": {m.scope(in.Goal)}, "state": {state}}
	for k, v := range m.Extra {
		q[k] = v
	}
	return M{"url": s.netAt(m.Auth) + "?" + q.Encode()}, nil
}

// signFinish changes the code into tokens.
func (s *Server) signFinish(r *http.Request, id *Ident) (any, error) {
	var in struct {
		State string `json:"state"`
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	var app int64
	var provider, goal, client, enc string
	var ref *int64
	err := s.DB.Sys.QueryRow(ctx, "WITH x AS (DELETE FROM net_states WHERE state=$1 AND company_id=$2 AND user_id=$3 RETURNING *) SELECT x.app_id,x.provider,x.goal,x.ref,a.client_id,a.secret_enc FROM x JOIN net_apps a ON a.id=x.app_id WHERE x.at>now()-interval '1 hour'", in.State, id.Company, id.User).
		Scan(&app, &provider, &goal, &ref, &client, &enc)
	if db.NotFound(err) {
		return nil, bad("This sign-in is too old, or somebody else started it. Start again.")
	} else if err != nil {
		return nil, err
	}
	m := netMakers[provider]
	if in.Error != "" || in.Code == "" {
		return nil, bad(m.Name + " was not connected, because the sign-in was stopped.")
	}
	secret, err := s.Box.Open(enc)
	if err != nil {
		return nil, bad("The secret of the app could not be read. Enter it again.")
	}
	x, err := s.netWeb(m.Name, m.Token, "").do(ctx, "POST", s.netAt(m.Token), url.Values{"grant_type": {"authorization_code"}, "code": {in.Code}, m.client(): {client}, "client_secret": {secret}, "redirect_uri": {s.signBack()}})
	if err != nil {
		return nil, bad(err.Error())
	}
	t := s.netTokens(x)
	if t.token == "" {
		return nil, bad(m.Name + " answered without a token. Try again.")
	}
	if provider == "google" && t.refresh == "" {
		return nil, bad("Google gave a sign-in for one hour only. Remove our access in your Google account, then sign in again.")
	}
	for _, k := range strings.Fields(strings.ReplaceAll(m.Scopes[goal], "openid email", "")) {
		if t.scopes != "" && !strings.Contains(" "+strings.ReplaceAll(t.scopes, ",", " ")+" ", " "+k+" ") {
			return nil, bad("You did not allow everything that is needed. Sign in again and leave all boxes ticked.")
		}
	}
	name := first(netWhose(flow.Pick(x, "id_token")), id.Name)
	kind, chans := "", []found(nil)
	for k, x := range channelLogin {
		if x == [2]string{provider, goal} {
			kind = k
		}
	}
	if kind != "" {
		if chans, err = s.netFind(ctx, kind, t.token); err != nil {
			return nil, netSay(err)
		}
		if len(chans) == 0 {
			return nil, bad("Nothing was found under this sign-in that you may post to. Sign in as somebody who manages it.")
		}
		if name == id.Name {
			name = map[bool]string{true: chans[0].Name, false: name}[kind == "tiktok"]
		}
	}
	var login int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "INSERT INTO net_logins(company_id,app_id,provider,goal,name,scopes,token_enc,token_until,refresh_enc,refresh_until,user_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING id",
			id.Company, app, provider, goal, name, t.scopes, s.Box.Seal(t.token), t.until, s.netSeal(t.refresh), t.refreshUntil, id.User).Scan(&login); err != nil {
			return err
		}
		if kind != "" {
			if err := s.channelsCame(ctx, tx, id.Company, login, kind, chans); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "DELETE FROM net_logins l WHERE provider=$1 AND goal=$2 AND id<>$3 AND NOT EXISTS (SELECT 1 FROM net_channels n WHERE n.login_id=l.id)", provider, goal, login)
			return err
		}
		if goal == "search" { // one sign-in for the numbers of Google; the new one takes the place of the old
			_, err := tx.Exec(ctx, "DELETE FROM net_logins WHERE provider=$1 AND goal=$2 AND id<>$3", provider, goal, login)
			return err
		}
		if goal != "sales" || ref == nil {
			return nil
		}
		// The new sign-in takes the place of the old one, wherever that was used.
		if _, err := tx.Exec(ctx, "UPDATE networks SET login_id=$2 WHERE id=$1 OR login_id IN (SELECT o.id FROM net_logins o JOIN networks n ON n.login_id=o.id WHERE n.id=$1 AND o.name=$3)", *ref, login, name); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE ad_results SET next_at=now() WHERE network_id=$1 AND status='waiting'", *ref); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "DELETE FROM net_logins l WHERE provider=$1 AND goal='sales' AND id<>$2 AND NOT EXISTS (SELECT 1 FROM networks n WHERE n.login_id=l.id)", provider, login)
		return err
	})
	if err != nil {
		return nil, err
	}
	if goal == "search" {
		if _, err = s.seoSetupOf(ctx, id.Company); err == nil {
			s.DB.Sys.Exec(ctx, "UPDATE seo_setup SET warn_ids=ARRAY[$2::bigint] WHERE company_id=$1 AND warn_ids='{}'", id.Company, id.User)
		}
		n, err := s.seoList(ctx, id.Company, login)
		if err != nil {
			return nil, netSay(err)
		}
		chans = make([]found, n)
		wake(s.seoWake)
	}
	s.audit(r, id, "signed in", "net_logins", login, M{"network": m.Name, "as": name})
	s.changed("networks", id.Company)
	s.changed("net_channels", id.Company)
	return M{"id": login, "goal": goal, "ref": ref, "name": name, "network": m.Name, "found": len(chans)}, nil
}

func (s *Server) netSeal(t string) string {
	if t == "" {
		return ""
	}
	return s.Box.Seal(t)
}

type netTokens struct {
	token, refresh, scopes string
	until                  time.Time
	refreshUntil           *time.Time
}

func (s *Server) netTokens(x any) (t netTokens) {
	secs := func(k string, usual float64) time.Duration {
		n, _ := json.Number(flow.Pick(x, k)).Float64()
		if n <= 0 {
			n = usual
		}
		return time.Duration(n) * time.Second
	}
	t.token, t.refresh, t.scopes = flow.Pick(x, "access_token"), flow.Pick(x, "refresh_token"), flow.Pick(x, "scope")
	t.until = time.Now().Add(secs("expires_in", 3000))
	if n := max(secs("refresh_token_expires_in", 0), secs("refresh_expires_in", 0)); n > 0 {
		at := time.Now().Add(n)
		t.refreshUntil = &at
	}
	return
}

// netWhose reads the email address in the ID token. It came straight from Google over an encrypted line, so its signature needs no check.
func netWhose(jwt string) string {
	p := strings.Split(jwt, ".")
	if len(p) != 3 {
		return ""
	}
	b, err := base64.RawURLEncoding.DecodeString(p[1])
	var x struct{ Email string }
	if err != nil || json.Unmarshal(b, &x) != nil {
		return ""
	}
	return cutRunes(x.Email, 200)
}

// errSignIn means that a person has to sign in again. Nothing gets lost until then.
var errSignIn = errors.New("sign in again")

// netGates keep two from renewing the same sign-in at once: TikTok takes each refresh token only one time.
var netGates sync.Map

// netToken gives a token that works.
func (s *Server) netToken(ctx context.Context, login int64) (string, error) {
	g, _ := netGates.LoadOrStore(login, &sync.Mutex{})
	g.(*sync.Mutex).Lock()
	defer g.(*sync.Mutex).Unlock()
	var co int64
	var user *int64
	var provider, enc, renew, client, secret, problem string
	var until time.Time
	err := s.DB.Sys.QueryRow(ctx, "SELECT l.company_id,l.user_id,l.provider,l.token_enc,l.token_until,l.refresh_enc,l.problem,a.client_id,a.secret_enc FROM net_logins l JOIN net_apps a ON a.id=l.app_id WHERE l.id=$1", login).
		Scan(&co, &user, &provider, &enc, &until, &renew, &problem, &client, &secret)
	if db.NotFound(err) {
		return "", errSignIn
	} else if err != nil {
		return "", err
	}
	if time.Until(until) > 2*time.Minute && problem == "" {
		return s.Box.Open(enc)
	}
	if renew == "" || problem != "" {
		s.netLost(ctx, login, co, user, provider)
		return "", errSignIn
	}
	if secret, err = s.Box.Open(secret); err != nil {
		return "", err
	}
	if renew, err = s.Box.Open(renew); err != nil {
		return "", err
	}
	m := netMakers[provider]
	x, err := s.netWeb(m.Name, m.Token, "").do(ctx, "POST", s.netAt(m.Token), url.Values{"grant_type": {"refresh_token"}, "refresh_token": {renew}, m.client(): {client}, "client_secret": {secret}})
	var e *crmErr
	if errors.As(err, &e) && (e.Code == 400 || e.Code == 401) {
		s.netLost(ctx, login, co, user, provider)
		return "", errSignIn
	} else if err != nil {
		return "", err
	}
	t := s.netTokens(x)
	if t.token == "" && flow.Pick(x, "error") == "invalid_grant" { // TikTok says no with 200
		s.netLost(ctx, login, co, user, provider)
		return "", errSignIn
	}
	if t.token == "" {
		return "", errors.New(m.Name + " answered without a token")
	}
	_, err = s.DB.Sys.Exec(ctx, "UPDATE net_logins SET token_enc=$2,token_until=$3,refresh_enc=coalesce(nullif($4,''),refresh_enc),refresh_until=coalesce($5,refresh_until) WHERE id=$1", login, s.Box.Seal(t.token), t.until, s.netSeal(t.refresh), t.refreshUntil)
	return t.token, err
}

// netLost marks a sign-in that ended and tells the person who made it, once.
func (s *Server) netLost(ctx context.Context, login, co int64, user *int64, provider string) {
	var goal string
	if s.DB.Sys.QueryRow(ctx, "UPDATE net_logins SET problem='The sign-in has ended. Sign in again.' WHERE id=$1 AND problem='' RETURNING goal", login).Scan(&goal) != nil {
		return
	}
	s.changed("networks", co)
	s.changed("net_channels", co)
	s.changed("seo", co)
	if user != nil {
		s.tellPeople(ctx, co, []int64{*user}, "plan", "The sign-in at "+netMakers[provider].Name+" has ended. Sign in again", "Sign in again", netPath(goal))
	}
}

// signTick warns a week before a sign-in ends that cannot be renewed.
func (s *Server) signTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "UPDATE net_logins SET warned_at=now() WHERE warned_at IS NULL AND problem='' AND user_id IS NOT NULL AND CASE WHEN refresh_enc='' THEN token_until ELSE refresh_until END<now()+interval '7 days' AND created_at<now()-interval '1 day' RETURNING company_id,user_id,provider,goal")
	if err != nil {
		return
	}
	type gone struct {
		Company, User  int64
		Provider, Goal string
	}
	l, _ := pgx.CollectRows(rows, pgx.RowToStructByPos[gone])
	for _, x := range l {
		s.tellPeople(ctx, x.Company, []int64{x.User}, "plan", "The sign-in at "+netMakers[x.Provider].Name+" ends within a week. Sign in again", "Sign in again", netPath(x.Goal))
	}
}

// netPath is the page where a sign-in can be renewed.
func netPath(goal string) string {
	if goal == "sales" {
		return "/ad-results"
	}
	if goal == "search" {
		return "/search-setup"
	}
	return "/channels"
}
