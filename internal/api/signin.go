package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/safe"
	"github.com/haroon218/call-b/internal/secure"
)

// How people sign in: a second step for everybody, the networks of the office, how long a sign-in lasts, and the devices.
// A company decides for its people. The platform has a line of its own for the people who run it. The customers of a
// company who use the portal are guests: none of this is about them.

type signNet struct {
	Name string `json:"name"`
	Net  string `json:"net"`
}

type signRule struct {
	TwoStep    bool       `json:"two_step"`
	Days       int        `json:"two_step_days"`
	From       *time.Time `json:"two_step_from"`
	Password   string     `json:"password_for"`
	Roles      []int64    `json:"password_roles"`
	SharedWays bool       `json:"shared_ways"`
	NetsOn     bool       `json:"nets_on"`
	Nets       []signNet  `json:"nets"`
	Free       []int64    `json:"nets_free"`
	Idle       int        `json:"idle_minutes"`
	MaxDays    int        `json:"max_days"`
	TellNew    bool       `json:"tell_new_device"`

	by     time.Time // when the person needs the second step
	ranges []netip.Prefix
}

func usualRule() *signRule {
	return &signRule{Days: 7, Password: "all", Roles: []int64{}, SharedWays: true, Nets: []signNet{}, Free: []int64{}}
}

// readRule reads the line of a company for a person who came at a certain time.
func readRule(b []byte, born time.Time) *signRule {
	u := usualRule()
	if len(b) == 0 {
		return u
	}
	if err := json.Unmarshal(b, u); err != nil {
		slog.Error("sign-in rules", "err", err)
		return u
	}
	if u.From != nil {
		if u.by = *u.From; born.After(u.by) {
			u.by = born
		}
		u.by = u.by.AddDate(0, 0, u.Days)
	}
	for _, n := range u.Nets {
		if p, err := netip.ParsePrefix(n.Net); err == nil {
			u.ranges = append(u.ranges, p)
		}
	}
	return u
}

// over says whether a sign-in lasted long enough. seen is when the browser last asked for a new token, which it does every ten minutes.
func (u *signRule) over(start, seen time.Time) bool {
	return u != nil && (u.MaxDays > 0 && time.Since(start) > time.Duration(u.MaxDays)*24*time.Hour || u.Idle > 0 && time.Since(seen) > time.Duration(u.Idle)*time.Minute+accessTTL+time.Minute)
}

func inRanges(ip string, l []netip.Prefix) bool {
	a, err := netip.ParseAddr(ip)
	return err == nil && slices.ContainsFunc(l, func(p netip.Prefix) bool { return p.Contains(a.Unmap()) })
}

// fromHere refuses people outside the networks of their company.
func (id *Ident) fromHere(ip string) error {
	if u := id.rule; u == nil || !u.NetsOn || slices.Contains(u.Free, id.Role) || inRanges(ip, u.ranges) {
		return nil
	}
	return &Err{403, "network", "Your company allows this only from its own network. Your address now is " + ip + ".", ""}
}

// settle fits a person to the way they signed in.
func (s *Server) settle(ctx context.Context, id *Ident) error {
	if id.way != 0 {
		id.MustChange = false // they never use the password
	}
	id.MustTwo, id.TwoBy = false, nil
	if u := id.rule; u != nil && u.TwoStep && !id.totp && !s.trustsSecond(ctx, id.way) {
		by := u.by
		id.TwoBy, id.MustTwo = &by, time.Now().After(by)
	}
	return nil
}

func (s *Server) trustsSecond(ctx context.Context, way int64) bool {
	if way == 0 {
		return false
	}
	x, err := s.wayOf(ctx, way)
	return err == nil && x.TrustSecond
}

func (s *Server) endFamily(ctx context.Context, user int64, family string) {
	if _, err := s.DB.Sys.Exec(context.WithoutCancel(ctx), "UPDATE sessions SET revoked_at=now() WHERE user_id=$1 AND family=$2::text::uuid AND revoked_at IS NULL", user, family); err != nil {
		slog.Error("sign out", "err", err)
	}
	s.DB.Sys.Exec(context.WithoutCancel(ctx), "DELETE FROM app_devices WHERE user_id=$1 AND family=$2::text::uuid", user, family)
	s.reachChanged(user)
	s.idents.Delete(user)
}

// secondStep takes a code of the app, or one of the codes that were written down.
func (s *Server) secondStep(ctx context.Context, user int64, sealed string, last int64, code string) (bool, error) {
	code = strings.ToLower(strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' {
			return -1
		}
		return r
	}, code))
	if len(code) > 6 {
		t, err := s.DB.Sys.Exec(ctx, "UPDATE user_codes SET used_at=now() WHERE user_id=$1 AND code_hash=$2 AND used_at IS NULL", user, secure.SHA(code))
		return err == nil && t.RowsAffected() == 1, err
	}
	plain, err := s.Box.Open(sealed)
	if err != nil {
		return false, err
	}
	step := secure.CheckTOTP(plain, code, time.Now(), last)
	if step == 0 {
		return false, nil
	}
	t, err := s.DB.Sys.Exec(ctx, "UPDATE users SET totp_last_step=$2 WHERE id=$1 AND totp_last_step<$2", user, step) // two requests with one code: only the first
	return err == nil && t.RowsAffected() == 1, err
}

const codeLetters = "abcdefghjkmnpqrstuvwxyz23456789" // nothing that looks alike

func newCode() string {
	raw, out := secure.SHA(secure.Token(32)), make([]byte, 10)
	for i := range out {
		out[i] = codeLetters[(int(raw[2*i])<<8|int(raw[2*i+1]))%len(codeLetters)]
	}
	return string(out)
}

func (s *Server) newCodes(ctx context.Context, user int64) ([]string, error) {
	show := []string{}
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM user_codes WHERE user_id=$1", user); err != nil {
			return err
		}
		for range 10 {
			c := newCode()
			if _, err := tx.Exec(ctx, "INSERT INTO user_codes(user_id,code_hash) VALUES($1,$2)", user, secure.SHA(c)); err != nil {
				return err
			}
			show = append(show, c[:5]+"-"+c[5:])
		}
		return nil
	})
	return show, err
}

const deviceCookie = "sy_device"

// newDevice remembers the browser, and tells the person about one that was never here before.
func (s *Server) newDevice(w http.ResponseWriter, r *http.Request, id *Ident) {
	ctx, tok := context.WithoutCancel(r.Context()), ""
	if c, err := r.Cookie(deviceCookie); err == nil && len(c.Value) < 100 {
		tok = c.Value
	}
	var others, known bool
	s.DB.Sys.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM user_devices WHERE user_id=$1),EXISTS (SELECT 1 FROM user_devices WHERE user_id=$1 AND device_hash=$2)", id.User, secure.SHA(tok)).Scan(&others, &known)
	if tok == "" {
		tok = secure.Token(24)
		http.SetCookie(w, &http.Cookie{Name: deviceCookie, Value: tok, Path: "/api/auth", HttpOnly: true, Secure: s.Cfg.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: 400 * 24 * 3600})
	}
	s.DB.Sys.Exec(ctx, "INSERT INTO user_devices(user_id,device_hash) VALUES($1,$2) ON CONFLICT (user_id,device_hash) DO UPDATE SET last_at=now()", id.User, secure.SHA(tok))
	if known || !others || id.rule == nil || !id.rule.TellNew {
		return
	}
	text := "Hello " + id.Name + ",\n\nsomebody just signed in to your account with a device that we did not know yet:\n\n" + deviceName(r.UserAgent()) + ", address " + s.ip(r) + "\n\nIf it was you, there is nothing to do. If not, choose a new password now: that signs out every device."
	go func() {
		defer safe.Catch()
		ctx, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		if err := s.mail(ctx, outMail{Company: id.Company, Kind: "security", To: id.Email, User: id.User, Subject: "New sign-in to your account", Text: text, Button: "Look at my devices", Link: s.site(id.Company) + "/account"}); err != nil {
			slog.Warn("new device", "err", err)
		}
	}()
}

// deviceName says what a person would call it.
func deviceName(ua string) string {
	in := func(l ...[2]string) string {
		for _, x := range l {
			if strings.Contains(ua, x[0]) {
				return x[1]
			}
		}
		return ""
	}
	prog := in([2]string{"Edg", "Edge"}, [2]string{"OPR/", "Opera"}, [2]string{"SamsungBrowser", "Samsung Internet"}, [2]string{"Firefox/", "Firefox"}, [2]string{"FxiOS", "Firefox"}, [2]string{"CriOS", "Chrome"}, [2]string{"Chrome/", "Chrome"}, [2]string{"Safari/", "Safari"})
	on := in([2]string{"iPhone", "iPhone"}, [2]string{"iPad", "iPad"}, [2]string{"Android", "Android"}, [2]string{"Windows", "Windows"}, [2]string{"CrOS", "Chromebook"}, [2]string{"Mac OS X", "Mac"}, [2]string{"Linux", "Linux"})
	switch {
	case prog != "" && on != "":
		return prog + " on " + on
	case prog+on != "":
		return prog + on
	}
	return "Another program"
}

// ── the panel ──

func (s *Server) signinRoutes() {
	h := s.handle
	of := func(perm string) func(*Ident) int64 {
		return func(id *Ident) int64 {
			if perm == "super" {
				return 0
			}
			return id.Company
		}
	}
	for _, x := range []struct{ at, perm string }{{"/api/signin", "security.edit"}, {"/api/platform/signin", "super"}} {
		co := of(x.perm)
		h("GET "+x.at+"/rules", x.perm, func(r *http.Request, id *Ident) (any, error) { return s.rulePage(r, co(id)) })
		h("PUT "+x.at+"/rules", x.perm, func(r *http.Request, id *Ident) (any, error) { return s.ruleSave(r, id, co(id)) })
		h("POST "+x.at+"/remind", x.perm, func(r *http.Request, id *Ident) (any, error) { return s.twoStepRemind(r, id, co(id)) })
		h("GET "+x.at+"/people", x.perm, func(r *http.Request, id *Ident) (any, error) { return s.signPeople(r, id, co(id)) })
		h("DELETE "+x.at+"/people/{id}/devices", x.perm, func(r *http.Request, id *Ident) (any, error) { return s.personOut(r, id, co(id)) })
		h("DELETE "+x.at+"/people/{id}/devices/{family}", x.perm, func(r *http.Request, id *Ident) (any, error) { return s.personOut(r, id, co(id)) })
		h("DELETE "+x.at+"/people/{id}/two-step", x.perm, func(r *http.Request, id *Ident) (any, error) { return s.twoStepReset(r, id, co(id)) })
		s.wayRoutes(x.at, x.perm, co)
	}
	h("GET /api/me/devices", "self", func(r *http.Request, id *Ident) (any, error) {
		rows, err := s.devicesOf(r.Context(), "x.user_id=$1", id.User)
		for _, d := range rows {
			d["now"] = d["family"] == id.family
		}
		var left, all int
		s.DB.Sys.QueryRow(r.Context(), "SELECT count(*) FILTER (WHERE used_at IS NULL),count(*) FROM user_codes WHERE user_id=$1", id.User).Scan(&left, &all)
		return M{"rows": rows, "codes_left": left, "codes": all}, err
	})
	h("DELETE /api/me/devices", "self", func(r *http.Request, id *Ident) (any, error) { // everywhere but here
		_, err := s.DB.Sys.Exec(r.Context(), "UPDATE sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL AND family::text<>$2", id.User, id.family)
		s.idents.Delete(id.User)
		s.audit(r, id, "signed_out", "user", id.User, M{"devices": "all others"})
		return nil, err
	})
	h("DELETE /api/me/devices/{family}", "self", func(r *http.Request, id *Ident) (any, error) {
		return nil, s.familyOut(r, id, id.User, r.PathValue("family"))
	})
	h("POST /api/me/codes", "self", func(r *http.Request, id *Ident) (any, error) {
		if !id.totp {
			return nil, conflict("Turn on the second step first.")
		}
		var in struct{ Password string }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if err := s.askPassword(r, id, in.Password); err != nil {
			return nil, err
		}
		l, err := s.newCodes(r.Context(), id.User)
		s.audit(r, id, "new_codes", "user", id.User, nil)
		return M{"codes": l}, err
	})
	s.wayPublic()
}

// askPassword makes sure that it is really the person. Who signed in with another service has no password to ask for.
func (s *Server) askPassword(r *http.Request, id *Ident, pw string) error {
	if id.way != 0 {
		return nil
	}
	key := "pw:" + strconv.FormatInt(id.User, 10)
	if !s.limits.ok(key, 10, 10*time.Minute) {
		return &Err{429, "slow_down", "Too many attempts. Wait a few minutes and try again.", ""}
	}
	var hash string
	if err := s.DB.Sys.QueryRow(r.Context(), "SELECT password_hash FROM users WHERE id=$1", id.User).Scan(&hash); err != nil {
		return err
	}
	if !secure.CheckPassword(hash, pw) {
		return badField("password", "The password is not right.")
	}
	s.limits.forgive(key) // only wrong ones count
	return nil
}

var peopleOf = "x.client_id IS NULL AND x.status='active' AND coalesce(x.company_id,0)=$1"

func (s *Server) ruleOf(ctx context.Context, company int64) (*signRule, error) {
	var b []byte
	err := s.DB.Sys.QueryRow(ctx, "SELECT row_to_json(x) FROM signin_rules x WHERE coalesce(company_id,0)=$1", company).Scan(&b)
	if err != nil && !db.NotFound(err) {
		return nil, err
	}
	return readRule(b, time.Time{}), nil
}

func (s *Server) rulePage(r *http.Request, company int64) (any, error) {
	ctx := r.Context()
	u, err := s.ruleOf(ctx, company)
	if err != nil {
		return nil, err
	}
	people, err := db.List(ctx, s.DB.Sys, `SELECT x.id,x.name,x.email,x.role_id,x.totp_enabled AS two_step,coalesce((SELECT w.trust_second FROM sessions z JOIN signin_ways w ON w.id=z.way_id WHERE z.user_id=x.id ORDER BY z.id DESC LIMIT 1),false) AS by_service,
		(SELECT z.ip FROM sessions z WHERE z.user_id=x.id AND z.revoked_at IS NULL AND z.used_at IS NULL AND z.expires_at>now() ORDER BY z.id DESC LIMIT 1) AS ip FROM users x WHERE `+peopleOf+" ORDER BY x.name", company)
	if err != nil {
		return nil, err
	}
	var ways int
	var mails bool
	s.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM signin_ways WHERE enabled AND (coalesce(company_id,0)=$1)", company).Scan(&ways)
	if _, _, e := s.mailFrom(ctx, company, true); e == nil {
		mails = true
	}
	return M{"rule": u, "people": people, "ip": s.ip(r), "ways": ways, "mail": mails}, nil
}

// netOf reads a network or one address as a person types it.
func netOf(v string) (string, error) {
	v = strings.TrimSpace(v)
	p, err := netip.ParsePrefix(v)
	if err != nil {
		a, e := netip.ParseAddr(v)
		if e != nil {
			return "", errors.New("“" + v + "” is no address. Write for example 203.0.113.7 or 203.0.113.0/24")
		}
		a = a.Unmap()
		p = netip.PrefixFrom(a, a.BitLen())
	}
	if p = p.Masked(); p.Addr().Is4() && p.Bits() < 8 || p.Addr().Is6() && p.Bits() < 16 {
		return "", errors.New(v + " is almost the whole internet. Choose a smaller network")
	}
	return p.String(), nil
}

func (s *Server) ruleSave(r *http.Request, id *Ident, company int64) (any, error) {
	ctx := r.Context()
	was, err := s.ruleOf(ctx, company)
	if err != nil {
		return nil, err
	}
	in := *was
	if err = body(r, &in); err != nil {
		return nil, err
	}
	mine := id.outside() == (company == 0) // somebody of the provider who looks after a company is not bound by its rules
	if in.Days < 0 || in.Days > 60 {
		return nil, badField("two_step_days", "Choose 0 to 60 days.")
	}
	if in.Idle != 0 && (in.Idle < 5 || in.Idle > 1440) {
		return nil, badField("idle_minutes", "Choose 5 to 1440 minutes, or 0 for never.")
	}
	if in.MaxDays < 0 || in.MaxDays > 365 {
		return nil, badField("max_days", "Choose 1 to 365 days, or 0 for never.")
	}
	if in.From = was.From; !in.TwoStep {
		in.From = nil
	} else if in.From == nil {
		now := time.Now()
		in.From = &now
	}
	roles := func(field string, l []int64) ([]int64, error) {
		if company == 0 {
			return []int64{}, nil
		}
		slices.Sort(l)
		l = slices.Compact(l)
		var n int
		if err := s.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM roles WHERE company_id=$1 AND id=ANY($2)", company, append([]int64{}, l...)).Scan(&n); err != nil {
			return nil, err
		} else if n != len(l) {
			return nil, badField(field, "One of the roles does not exist.")
		}
		return append([]int64{}, l...), nil
	}
	if in.Roles, err = roles("password_roles", in.Roles); err != nil {
		return nil, err
	}
	if in.Free, err = roles("nets_free", in.Free); err != nil {
		return nil, err
	}
	if len(in.Nets) > 100 {
		return nil, badField("nets", "There can be 100 networks at most.")
	}
	in.ranges = nil
	nets := []signNet{}
	for _, n := range in.Nets {
		if n.Net == "" && n.Name == "" {
			continue
		}
		v, err := netOf(n.Net)
		if err != nil {
			return nil, badField("nets", upper(err.Error())+".")
		}
		nets = append(nets, signNet{cutRunes(strings.TrimSpace(n.Name), 60), v})
		in.ranges = append(in.ranges, netip.MustParsePrefix(v))
	}
	if in.Nets = nets; in.NetsOn && len(nets) == 0 {
		return nil, badField("nets", "Add the network of your office first.")
	}
	if ip := s.ip(r); in.NetsOn && mine && !slices.Contains(in.Free, id.Role) && !inRanges(ip, in.ranges) {
		return nil, badField("nets", "Your own address "+ip+" is not in the list. You would lock yourself out.")
	}
	switch in.Password {
	case "all":
	case "roles":
		var ways int
		if err = s.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM signin_ways w WHERE w.enabled AND (coalesce(w.company_id,0)=$1 OR w.company_id IS NULL AND $2)", company, in.SharedWays).Scan(&ways); err != nil {
			return nil, err
		} else if ways == 0 {
			return nil, badField("password_for", "Connect Google, Microsoft or your own service first. Without it nobody could sign in.")
		}
		if mine && !slices.Contains(in.Roles, id.Role) && !s.cameBy(ctx, id.User, company, in.SharedWays) {
			return nil, badField("password_for", "Sign in once with the service yourself, or let your own role keep the password. You would lock yourself out.")
		}
	default:
		return nil, badField("password_for", "Choose who may use a password.")
	}
	if in.TellNew && !was.TellNew {
		if _, _, err = s.mailFrom(ctx, company, true); errors.Is(err, errNoMail) {
			return nil, badField("tell_new_device", "Connect a mail server first, under Sending email.")
		} else if err != nil {
			return nil, err
		}
	}
	n, _ := json.Marshal(in.Nets)
	if _, err = s.DB.Sys.Exec(ctx, `INSERT INTO signin_rules(company_id,two_step,two_step_days,two_step_from,password_for,password_roles,shared_ways,nets_on,nets,nets_free,idle_minutes,max_days,tell_new_device) VALUES(nullif($1::bigint,0),$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
		ON CONFLICT ((coalesce(company_id,0))) DO UPDATE SET two_step=excluded.two_step,two_step_days=excluded.two_step_days,two_step_from=excluded.two_step_from,password_for=excluded.password_for,password_roles=excluded.password_roles,shared_ways=excluded.shared_ways,
		nets_on=excluded.nets_on,nets=excluded.nets,nets_free=excluded.nets_free,idle_minutes=excluded.idle_minutes,max_days=excluded.max_days,tell_new_device=excluded.tell_new_device`,
		company, in.TwoStep, in.Days, in.From, in.Password, in.Roles, in.SharedWays, in.NetsOn, n, in.Free, in.Idle, in.MaxDays, in.TellNew); err != nil {
		return nil, err
	}
	s.forgetPeople()
	old, _ := json.Marshal(was)
	now, _ := json.Marshal(in)
	s.audit(r, id, "changed", "signin_rules", company, M{"from": json.RawMessage(old), "to": json.RawMessage(now)})
	s.changed("devices", company)
	return s.rulePage(r, company)
}

// forgetPeople makes a new rule count at once.
func (s *Server) forgetPeople() {
	s.idents.Range(func(k, _ any) bool { s.idents.Delete(k); return true })
}

func (s *Server) cameBy(ctx context.Context, user, company int64, shared bool) (ok bool) {
	s.DB.Sys.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM signin_links l JOIN signin_ways w ON w.id=l.way_id WHERE l.user_id=$1 AND l.last_at IS NOT NULL AND w.enabled AND (coalesce(w.company_id,0)=$2 OR w.company_id IS NULL AND $3))", user, company, shared).Scan(&ok)
	return
}

func (s *Server) mayUsePassword(ctx context.Context, id *Ident) error {
	if u := id.rule; u == nil || u.Password == "all" || slices.Contains(u.Roles, id.Role) {
		return nil
	}
	return &Err{403, "use_service", "Your company signs in with another service, not with a password.", ""}
}

func (s *Server) twoStepRemind(r *http.Request, id *Ident, company int64) (any, error) {
	ctx := r.Context()
	u, err := s.ruleOf(ctx, company)
	if err != nil {
		return nil, err
	}
	if !s.limits.ok("remind:"+strconv.FormatInt(company, 10), 2, time.Hour) {
		return nil, &Err{429, "slow_down", "They got an email in the last hour already.", ""}
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT x.id,x.name,x.email,x.created_at FROM users x WHERE NOT x.totp_enabled AND "+peopleOf, company)
	if err != nil {
		return nil, err
	}
	type person struct {
		ID          int64
		Name, Email string
		Born        time.Time
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[person])
	if err != nil {
		return nil, err
	}
	sent := 0
	for _, p := range l {
		text := "Hello " + p.Name + ",\n\nplease turn on the second step for your sign-in. You need an authenticator app on your phone, for example the one of Google or Microsoft. It takes one minute."
		if u.TwoStep && u.From != nil {
			by := *u.From
			if p.Born.After(by) {
				by = p.Born
			}
			if by = by.AddDate(0, 0, u.Days); by.After(time.Now()) {
				text += "\n\nWithout it your account is closed from " + by.Format("2 January") + " on, until you have done it."
			}
		}
		if err = s.mail(ctx, outMail{Company: company, Kind: "security", To: p.Email, User: p.ID, Subject: "Turn on the second step for your sign-in", Text: text, Button: "Turn it on", Link: s.site(company) + "/account"}); err != nil {
			break
		}
		sent++
	}
	if errors.Is(err, errNoMail) {
		return nil, conflict("No mail server is set up yet.")
	}
	return M{"sent": sent}, err
}

// maps reads rows that are worked on before they go out.
func (s *Server) maps(ctx context.Context, q string, args ...any) ([]M, error) {
	b, err := db.List(ctx, s.DB.Sys, q, args...)
	out := []M{}
	if err == nil {
		err = json.Unmarshal(b, &out)
	}
	return out, err
}

func (s *Server) devicesOf(ctx context.Context, where string, args ...any) ([]M, error) {
	rows, err := s.maps(ctx, `SELECT x.user_id,x.family::text AS family,x.ip,x.user_agent,x.started_at,x.created_at AS seen_at,w.name AS way,w.kind AS way_kind FROM sessions x LEFT JOIN signin_ways w ON w.id=x.way_id
		WHERE x.revoked_at IS NULL AND x.used_at IS NULL AND x.expires_at>now() AND `+where+" ORDER BY x.created_at DESC LIMIT 2000", args...)
	for _, d := range rows {
		ua, _ := d["user_agent"].(string)
		d["device"] = deviceName(ua)
		delete(d, "user_agent")
	}
	return rows, err
}

func (s *Server) signPeople(r *http.Request, id *Ident, company int64) (any, error) {
	ctx := r.Context()
	u, err := s.ruleOf(ctx, company)
	if err != nil {
		return nil, err
	}
	people, err := s.maps(ctx, `SELECT x.id,x.name,x.email,coalesce(r.name,'') AS role,x.role_id,x.totp_enabled AS two_step,x.last_login_at,x.created_at,x.locked_until>now() AS locked,
		(SELECT coalesce(json_agg(json_build_object('name',w.name,'kind',w.kind,'email',l.email) ORDER BY w.name),'[]') FROM signin_links l JOIN signin_ways w ON w.id=l.way_id WHERE l.user_id=x.id) AS links
		FROM users x LEFT JOIN roles r ON r.id=x.role_id WHERE `+peopleOf+" ORDER BY x.name", company)
	if err != nil {
		return nil, err
	}
	devices, err := s.devicesOf(ctx, "x.user_id IN (SELECT x.id FROM users x WHERE "+peopleOf+")", company)
	if err != nil {
		return nil, err
	}
	by := map[any][]M{}
	for _, d := range devices {
		d["now"] = d["family"] == id.family
		d["outside"] = u.NetsOn && !inRanges(toText(d["ip"]), u.ranges)
		by[d["user_id"]] = append(by[d["user_id"]], d)
	}
	for _, p := range people {
		p["devices"] = append([]M{}, by[p["id"]]...)
	}
	return M{"people": people, "two_step": u.TwoStep}, nil
}

var uuidForm = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func (s *Server) familyOut(r *http.Request, id *Ident, user int64, family string) error {
	if !uuidForm.MatchString(family) {
		return notFound()
	}
	var ok bool
	if s.DB.Sys.QueryRow(r.Context(), "SELECT true FROM sessions WHERE user_id=$1 AND family=$2::text::uuid AND revoked_at IS NULL LIMIT 1", user, family).Scan(&ok); !ok {
		return notFound()
	}
	s.endFamily(r.Context(), user, family)
	s.audit(r, id, "signed_out", "user", user, M{"devices": "one"})
	s.changed("devices", id.Company)
	return nil
}

// personIn finds somebody of the company, or of the platform.
func (s *Server) personIn(r *http.Request, company int64) (int64, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return 0, err
	}
	var ok bool
	if s.DB.Sys.QueryRow(r.Context(), "SELECT true FROM users x WHERE x.id=$2 AND "+peopleOf, company, n).Scan(&ok); !ok {
		return 0, notFound()
	}
	return n, nil
}

func (s *Server) personOut(r *http.Request, id *Ident, company int64) (any, error) {
	n, err := s.personIn(r, company)
	if err != nil {
		return nil, err
	}
	if f := r.PathValue("family"); f != "" {
		if err = s.familyOut(r, id, n, f); err != nil {
			return nil, err
		}
		return s.signPeople(r, id, company)
	}
	s.dropUser(r.Context(), n)
	s.audit(r, id, "signed_out", "user", n, M{"devices": "all"})
	s.changed("devices", company)
	return s.signPeople(r, id, company)
}

// twoStepReset is for somebody who lost the phone and the codes.
func (s *Server) twoStepReset(r *http.Request, id *Ident, company int64) (any, error) {
	n, err := s.personIn(r, company)
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	if n == id.User {
		return nil, bad("Turn your own second step off under Your account.")
	}
	var perms []string
	if err = s.DB.Sys.QueryRow(ctx, "SELECT coalesce(r.permissions,'{}') FROM users u LEFT JOIN roles r ON r.id=u.role_id WHERE u.id=$1", n).Scan(&perms); err != nil {
		return nil, err
	}
	if !hasAll(id, perms) {
		return nil, &Err{403, "forbidden", "This person has more access than you, so you cannot change their account.", ""}
	}
	if err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM user_codes WHERE user_id=$1", n); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE users SET totp_enabled=false,totp_secret=NULL WHERE id=$1", n)
		return err
	}); err != nil {
		return nil, err
	}
	s.dropUser(ctx, n)
	s.audit(r, id, "two_step_reset", "user", n, nil)
	s.changed("devices", company)
	return s.signPeople(r, id, company)
}

// Unlock is for the people who run the server when nobody can get in any more: it takes back the sign-in rules of the platform,
// and with an email address the second step and the lock of that person.
func Unlock(ctx context.Context, d *db.DB, args []string) error {
	if len(args) > 1 {
		return errors.New("usage: switchyard unlock [email]")
	}
	if _, err := d.Sys.Exec(ctx, "DELETE FROM signin_rules WHERE company_id IS NULL"); err != nil {
		return err
	}
	fmt.Println("The sign-in rules of the platform are back to the beginning.")
	if len(args) == 0 {
		return nil
	}
	var user int64
	if err := d.Sys.QueryRow(ctx, "UPDATE users SET totp_enabled=false,totp_secret=NULL,failed_logins=0,locked_until=NULL WHERE lower(email)=lower($1) RETURNING id", args[0]).Scan(&user); err != nil {
		return fmt.Errorf("nobody has the address %s", args[0])
	}
	if _, err := d.Sys.Exec(ctx, "DELETE FROM user_codes WHERE user_id=$1", user); err != nil {
		return err
	}
	d.Sys.Exec(ctx, "INSERT INTO audit_logs(company_id,user_name,action,entity,entity_id) SELECT company_id,'Server','two_step_removed','user',id::text FROM users WHERE id=$1", user)
	fmt.Println("The second step of " + args[0] + " is off.")
	return nil
}
