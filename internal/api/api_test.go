package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/haroon218/call-b/internal/config"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hub"
	"github.com/haroon218/call-b/internal/outhttp"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// These tests use the development database (scripts/dev-up.sh). They make their own two companies and delete them.
type env struct {
	t    *testing.T
	s    *Server
	h    http.Handler
	d    *db.DB
	a, b int64
	tag  string
}

const pass = "Test-password-123"

func setup(t *testing.T) *env {
	raw, err := os.ReadFile(cmp.Or(os.Getenv("SY_ENV"), "../../run/dev.env"))
	if err != nil {
		t.Skip("no development database: run scripts/dev-up.sh")
	}
	for _, l := range strings.Split(string(raw), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			t.Setenv(k, v)
		}
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	d, err := db.Open(ctx, cfg.AppDB, cfg.SysDB)
	if err != nil {
		t.Fatal(err)
	}
	box, _ := secure.NewBox(cfg.SecretKey)
	e := &env{t: t, d: d, s: New(cfg, d, box, hub.New()), tag: fmt.Sprintf("t%x", time.Now().UnixNano())}
	e.h = e.s.Handler()
	for i, p := range []*int64{&e.a, &e.b} {
		if *p, _, err = CreateCompany(ctx, d, NewCompany{Name: "Test " + e.tag, Slug: fmt.Sprintf("%s%d", e.tag[:14], i), CountryCode: "92", AdminEmail: fmt.Sprintf("%s-%d@t.test", e.tag, i), AdminPassword: pass}); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, q := range []string{"DELETE FROM deals WHERE company_id=ANY($1)", "UPDATE users SET role_id=NULL WHERE company_id=ANY($1)", "DELETE FROM companies WHERE id=ANY($1)"} {
			if _, err := d.Sys.Exec(ctx, q, []int64{e.a, e.b}); err != nil {
				t.Error(err)
			}
		}
		d.Sys.Exec(ctx, "DELETE FROM users WHERE email=$1", e.tag+"-super@t.test")
		done := make(chan struct{}) // each test has its own connections, and the database only so many
		go func() { d.App.Close(); d.Sys.Close(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second): // something in the background still reads
		}
	})
	return e
}

func (e *env) do(tok, method, path string, in any, h ...string) (int, map[string]any) {
	e.t.Helper()
	var b io.Reader
	switch x := in.(type) {
	case nil:
	case []byte:
		b = bytes.NewReader(x)
	default:
		j, _ := json.Marshal(in)
		b = bytes.NewReader(j)
	}
	r := httptest.NewRequest(method, path, b)
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	for i := 0; i+1 < len(h); i += 2 {
		r.Header.Set(h[i], h[i+1])
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	out := map[string]any{}
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (e *env) login(mail string) string {
	e.t.Helper()
	c, o := e.do("", "POST", "/api/auth/login", M{"email": mail, "password": pass})
	if c != 200 {
		e.t.Fatalf("login %s: %d %v", mail, c, o)
	}
	return o["access"].(string)
}

func (e *env) must(tok, method, path string, in any) map[string]any {
	e.t.Helper()
	c, o := e.do(tok, method, path, in)
	if c != 200 {
		e.t.Fatalf("%s %s: %d %v", method, path, c, o)
	}
	return o
}

func (e *env) deny(want int, tok, method, path string, in any, h ...string) {
	e.t.Helper()
	if c, o := e.do(tok, method, path, in, h...); c != want {
		e.t.Errorf("%s %s: got %d %v, want %d", method, path, c, o, want)
	}
}

func TestTenantsAreSeparate(t *testing.T) {
	e := setup(t)
	a, b := e.login(e.tag+"-0@t.test"), e.login(e.tag+"-1@t.test")
	id := e.must(b, "POST", "/api/r/contacts", M{"name": "Secret person", "phone": "0300 1234567"})["id"]
	p := fmt.Sprintf("/api/r/contacts/%.0f", id)
	e.deny(404, a, "GET", p, nil)
	e.deny(404, a, "PATCH", p, M{"name": "x"})
	e.deny(404, a, "DELETE", p, nil)
	e.deny(404, a, "GET", fmt.Sprintf("/api/contacts/%.0f/timeline", id), nil)
	e.deny(400, a, "POST", "/api/r/deals", M{"title": "Steal", "contact_id": id, "stage_id": 1})
	e.deny(404, a, "POST", "/api/contacts/merge", M{"keep": id, "drop": 1})
	if n := e.must(a, "GET", "/api/r/contacts", nil)["total"]; n != 0.0 {
		t.Errorf("company A sees %v contacts", n)
	}
	// X-Company is for the platform admin only.
	c, o := e.do(a, "GET", "/api/r/contacts", nil, "X-Company", fmt.Sprint(e.b))
	if c != 200 || o["total"] != 0.0 {
		t.Errorf("X-Company from a normal user: %d %v", c, o)
	}
	// Row-level security itself, for every table that belongs to a company.
	ctx := context.Background()
	rows, _ := e.d.Sys.Query(ctx, "SELECT table_name FROM information_schema.columns WHERE table_schema='public' AND column_name='company_id' AND table_name NOT IN ('trunks','brands','signin_rules','signin_ways','signin_domains','privacy_setup','data_requests','erasures','erased_later','data_keep','data_swept','bin','bin_rows','talk_rooms','talk_messages','talk_members','notices','app_devices','portal_keys','portal_sessions','company_copies','copy_setup','prov_setup','prov_requests','prov_messages','prov_notes','prov_files','prov_access','prov_visits','num_orders','num_log')") // all but the first cannot be read by companies at all
	tables, _ := pgx.CollectRows(rows, pgx.RowTo[string])
	if len(tables) < 40 {
		t.Fatalf("only %d tables found", len(tables))
	}
	for _, tb := range tables {
		if err := e.d.Tenant(ctx, e.a, func(tx pgx.Tx) error {
			var n int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+tb+" WHERE company_id IS DISTINCT FROM $1", e.a).Scan(&n); err != nil {
				return err
			}
			if n != 0 {
				t.Errorf("%s shows %d rows of other companies", tb, n)
			}
			return nil
		}); err != nil {
			t.Errorf("%s: %v", tb, err)
		}
	}
	for _, tb := range []string{"notices", "app_devices", "portal_keys", "portal_sessions", "app_keys"} {
		if err := e.d.Tenant(ctx, e.a, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, "SELECT 1 FROM "+tb); return err }); err == nil {
			t.Errorf("%s can be read with the rights of a company", tb)
		}
	}
	var n int
	if err := e.d.App.QueryRow(ctx, "SELECT count(*) FROM contacts").Scan(&n); err != nil || n != 0 {
		t.Errorf("without a company nothing may be visible: %d %v", n, err)
	}
	if err := e.d.App.QueryRow(ctx, "SELECT count(*) FROM ps_auths").Scan(&n); err == nil {
		t.Error("the tenant role can read SIP passwords")
	}
	if err := e.d.App.QueryRow(ctx, "SELECT count(*) FROM sessions").Scan(&n); err == nil {
		t.Error("the tenant role can read sessions")
	}
}

func TestRoles(t *testing.T) {
	e := setup(t)
	adm := e.login(e.tag + "-0@t.test")
	roles := map[string]any{}
	for _, r := range e.must(adm, "GET", "/api/r/roles", nil)["rows"].([]any) {
		roles[r.(M)["name"].(string)] = r.(M)["id"]
	}
	mk := func(name string, role any) (float64, string) {
		mail := name + "-" + e.tag + "@t.test"
		id := e.must(adm, "POST", "/api/r/users", M{"name": name, "email": mail, "role_id": role, "password": pass})["id"].(float64)
		e.d.Sys.Exec(context.Background(), "UPDATE users SET must_change_password=false WHERE id=$1", int64(id))
		return id, mail
	}
	agID, agMail := mk("agent", roles["Agent"])
	agent := e.login(agMail)
	for _, x := range [][2]string{{"GET", "/api/r/users"}, {"GET", "/api/r/audit_logs"}, {"GET", "/api/r/api_keys"}, {"POST", "/api/r/roles"}, {"GET", "/api/floor"}, {"GET", "/api/reports/calls"}, {"GET", "/api/contacts/export"}, {"PUT", "/api/company"}, {"GET", "/api/platform/stats"}, {"GET", "/api/platform/asterisk"}, {"GET", "/api/r/companies"}, {"POST", "/api/flows/check"}} {
		e.deny(403, agent, x[0], x[1], M{})
	}
	e.deny(403, adm, "GET", "/api/platform/asterisk/ps_endpoints", nil)
	e.deny(403, adm, "POST", fmt.Sprintf("/api/platform/companies/%d/open", e.b), nil)

	// Someone who may edit users must not climb: no role above their own, no takeover of an administrator.
	hr := e.must(adm, "POST", "/api/r/roles", M{"name": "HR", "permissions": []string{"users.view", "users.edit", "roles.edit"}})["id"]
	_, hrMail := mk("hr", hr)
	h := e.login(hrMail)
	me := e.must(adm, "GET", "/api/me", nil)["id"]
	e.deny(403, h, "PATCH", fmt.Sprintf("/api/r/users/%.0f", agID), M{"role_id": roles["Administrator"]})
	e.deny(403, h, "PATCH", fmt.Sprintf("/api/r/users/%.0f", me), M{"password": "Another-password-1"})
	e.deny(400, h, "POST", "/api/r/roles", M{"name": "Boss", "permissions": []string{"settings.edit"}})
	e.deny(400, h, "PATCH", fmt.Sprintf("/api/r/roles/%.0f", hr), M{"permissions": AllPerms()})

	// The sidebar follows the role.
	e.must(adm, "PATCH", fmt.Sprintf("/api/r/roles/%.0f", roles["Agent"]), M{"sidebar": M{"order": []string{"calendar", "tasks"}, "hidden": []string{"home"}}})
	menu := e.must(agent, "GET", "/api/me", nil)["menu"].([]any)
	if menu[0].(M)["key"] != "calendar" || menu[1].(M)["key"] != "tasks" {
		t.Errorf("menu order: %v", menu)
	}
	for _, m := range menu {
		if k := m.(M)["key"]; k == "home" || k == "team" {
			t.Errorf("%v must not be in the menu", k)
		}
	}
	// A module that is switched off is gone for everybody.
	e.d.Sys.Exec(context.Background(), "UPDATE companies SET modules='{calls}' WHERE id=$1", e.a)
	e.s.idents.Clear()
	e.deny(403, adm, "GET", "/api/r/contacts", nil)
	// Disabled people lose access at once.
	e.must(adm, "PATCH", fmt.Sprintf("/api/r/users/%.0f", agID), M{"status": "disabled"})
	e.deny(401, agent, "GET", "/api/me", nil)
	e.deny(401, "", "POST", "/api/auth/login", M{"email": agMail, "password": pass})
}

func TestLoginLock(t *testing.T) {
	e := setup(t)
	mail := e.tag + "-0@t.test"
	for range 12 {
		e.do("", "POST", "/api/auth/login", M{"email": mail, "password": "wrong"})
	}
	if c, _ := e.do("", "POST", "/api/auth/login", M{"email": mail, "password": pass}); c == 200 {
		t.Error("the account must be locked for a while after many wrong passwords")
	}
	e.deny(401, "nonsense", "GET", "/api/me", nil)
}

// Many agents behind one office address start their shift together.
func TestOfficeSignsIn(t *testing.T) {
	e := setup(t)
	for i := range 45 {
		if c, b := e.do("", "POST", "/api/auth/login", M{"email": e.tag + "-0@t.test", "password": pass}); c != 200 {
			t.Fatalf("sign-in %d of the same office: %d %v", i, c, b)
		}
	}
	codes := map[int]int{}
	for range 40 {
		c, _ := e.do("", "POST", "/api/auth/login", M{"email": "nobody@t.test", "password": "wrong"})
		codes[c]++
	}
	if codes[429] == 0 {
		t.Error("guessing must be slowed down", codes)
	}
}

func TestSessionReuse(t *testing.T) {
	e := setup(t)
	call := func(path, cookie string) (int, string) {
		r := httptest.NewRequest("POST", path, strings.NewReader(fmt.Sprintf(`{"email":"%s-1@t.test","password":"%s"}`, e.tag, pass)))
		r.Header.Set("X-Requested-With", "switchyard")
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: cookieName, Value: cookie})
		}
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		v := ""
		for _, c := range w.Result().Cookies() {
			if c.Name == cookieName {
				v = c.Value
				if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
					t.Error("the refresh cookie must be HttpOnly and SameSite=Strict")
				}
			}
		}
		return w.Code, v
	}
	_, first := call("/api/auth/login", "")
	c, second := call("/api/auth/refresh", first)
	if c != 200 || second == "" || second == first {
		t.Fatalf("refresh: %d", c)
	}
	e.d.Sys.Exec(context.Background(), "UPDATE sessions SET used_at=now()-interval '5 minutes' WHERE used_at IS NOT NULL")
	if c, _ = call("/api/auth/refresh", first); c != 401 {
		t.Errorf("a stolen old cookie gave %d", c)
	}
	if c, _ = call("/api/auth/refresh", second); c != 401 {
		t.Errorf("after a theft the whole session must end, got %d", c)
	}
}

func TestDialerToken(t *testing.T) {
	e := setup(t)
	adm := e.login(e.tag + "-0@t.test")
	key := e.must(adm, "POST", "/api/r/api_keys", M{"name": "site", "scopes": []string{"dialer"}, "allowed_origins": []string{"https://shop.example"}})["key"].(string)
	c, o := e.do(key, "POST", "/v1/dialer/token", M{"agent_email": e.tag + "-0@t.test"})
	if c != 200 {
		t.Fatal(c, o)
	}
	tok := o["token"].(string)
	e.deny(404, key, "POST", "/v1/dialer/token", M{"agent_email": e.tag + "-1@t.test"}) // someone from another company
	e.deny(403, key, "POST", "/v1/orders", M{})
	// The administrator's token from a website can only use the phone.
	for _, p := range []string{"/api/me", "/api/r/users", "/api/r/api_keys", "/api/floor", "/api/reports/calls"} {
		e.deny(403, tok, "GET", p, nil)
	}
	pre := func(origin string) string {
		r := httptest.NewRequest("OPTIONS", "/api/desk", nil)
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		return w.Header().Get("Access-Control-Allow-Origin")
	}
	if pre("https://shop.example") != "https://shop.example" || pre("https://evil.example") != "" {
		t.Error("only listed websites may embed the dialer")
	}
	e.d.Sys.Exec(context.Background(), "UPDATE api_keys SET revoked_at=now() WHERE company_id=$1", e.a)
	e.deny(401, tok, "GET", "/api/calls", nil)
}

func TestSecretsStayHidden(t *testing.T) {
	e := setup(t)
	adm := e.login(e.tag + "-0@t.test")
	id := e.must(adm, "POST", "/api/r/trunks", M{"name": "T", "host": "sip.example.com", "username": "bob", "secret": "very-secret-value"})["id"]
	raw, _ := json.Marshal(e.must(adm, "GET", fmt.Sprintf("/api/r/trunks/%.0f", id), nil))
	if strings.Contains(string(raw), "very-secret") {
		t.Errorf("secret in the reply: %s", raw)
	}
	var enc string
	e.d.Sys.QueryRow(context.Background(), "SELECT secret_enc FROM trunks WHERE id=$1", int64(id.(float64))).Scan(&enc)
	if enc == "" || strings.Contains(enc, "very-secret") {
		t.Errorf("stored without encryption: %q", enc)
	}
	e.deny(400, adm, "POST", "/api/r/trunks", M{"name": "T", "host": "x\n[evil]", "username": "b", "secret": "s"})
	e.must(adm, "DELETE", fmt.Sprintf("/api/r/trunks/%.0f", id), nil)
}

func TestPrivateAddresses(t *testing.T) {
	for _, a := range []string{"127.0.0.1", "10.1.2.3", "169.254.169.254", "192.168.1.1", "::1", "::ffff:127.0.0.1", "fd00::1", "100.64.0.1", "0.0.0.0", "64:ff9b::7f00:1"} {
		if !outhttp.Private(netip.MustParseAddr(a)) {
			t.Errorf("%s must be refused", a)
		}
	}
	if outhttp.Private(netip.MustParseAddr("93.184.216.34")) {
		t.Error("public addresses must work")
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	if _, _, err := outhttp.New(false).Do(context.Background(), "GET", srv.URL, nil, ""); err == nil {
		t.Error("a request to this machine went through")
	}
}

func TestSmall(t *testing.T) {
	for in, want := range map[string]string{"0300-1234567": "923001234567", "+92 300 1234567": "923001234567", "0092300": "92300", "923001234567": "923001234567", "": ""} {
		if got := NormPhone(in, "92"); got != want {
			t.Errorf("NormPhone(%q)=%q", in, got)
		}
	}
	if TemplateVars("a {{1}} b {{2}} {{1}}") != 2 || TemplateVars("{{2}}") != -1 || TemplateVars("none") != 0 {
		t.Error("TemplateVars")
	}
	if csvSafe("=1+1") != "'=1+1" || csvSafe("+92 300") != "+92 300" || csvSafe("Ali") != "Ali" {
		t.Error("csvSafe")
	}
	o, cod, err := shopifyOrder([]byte(`{"id":5512345678901,"name":"#1001","total_price":"12.50","payment_gateway_names":["shopify_payments"],"customer":{"first_name":"A","last_name":"B","phone":"+1 555"}}`))
	if err != nil || cod || o.ID != "5512345678901" || o.Number != "1001" || o.Customer != "A B" || o.Phone != "+1 555" {
		t.Errorf("%+v %v %v", o, cod, err)
	}
	_, cod, stop, err := wooOrder([]byte(`{"id":7,"status":"cancelled","payment_method":"cod","billing":{"first_name":"A","phone":"1"}}`))
	if err != nil || !cod || !stop {
		t.Error("wooOrder")
	}
}

func TestImport(t *testing.T) {
	e := setup(t)
	adm := e.login(e.tag + "-0@t.test")
	csv := "\ufeffFull name;Mobile;Colour\nAli;0300 1111111;red\nAli again;+92 300 1111111;blue\n;;\n\"Quoted; name\";0300 2222222;\n"
	o := e.must(adm, "POST", "/api/contacts/import", M{"csv": csv, "map": M{"name": "Full name", "phone": "Mobile"}, "tag": "fair"})
	if o["added"] != 2.0 || o["updated"] != 1.0 || o["skipped"] != 1.0 {
		t.Errorf("%v", o)
	}
	rows := e.must(adm, "GET", "/api/r/contacts?q=Quoted", nil)["rows"].([]any)
	if len(rows) != 1 || rows[0].(M)["name"] != "Quoted; name" {
		t.Errorf("%v", rows)
	}
}

// The form shows only what the server marks as shown one time, never a whole row.
func TestOnce(t *testing.T) {
	e := setup(t)
	b := e.must(e.login(e.tag+"-0@t.test"), "POST", "/api/r/tickets", M{"subject": "x"})
	if b["once"] != nil {
		t.Error("a ticket has nothing to show once", b)
	}
}

// The numbers that managers look at: score, forecast, targets, scorecards and shifts.
func TestManagersNumbers(t *testing.T) {
	e := setup(t)
	tok := e.login(e.tag + "-0@t.test")
	ctx := context.Background()
	val := func(dst any, q string, args ...any) {
		t.Helper()
		if err := e.d.Sys.QueryRow(ctx, q, args...).Scan(dst); err != nil {
			t.Fatal(q, err)
		}
	}
	num := func(m map[string]any, k string) float64 { f, _ := m[k].(float64); return f }
	add := func(res string, in M) int64 { return int64(num(e.must(tok, "POST", "/api/r/"+res, in), "id")) }
	var me, open, won, call int64
	val(&me, "SELECT id FROM users WHERE email=$1", e.tag+"-0@t.test")
	val(&open, "SELECT id FROM stages WHERE company_id=$1 AND kind='open' ORDER BY position LIMIT 1", e.a)
	val(&won, "SELECT id FROM stages WHERE company_id=$1 AND kind='won' LIMIT 1", e.a)

	next := time.Now().UTC().AddDate(0, 0, 40)
	add("deals", M{"title": "one", "amount": 100, "stage_id": open, "expected_close": next.Format("2006-01-02")})
	add("deals", M{"title": "two", "amount": 50, "stage_id": open, "expected_close": next.Format("2006-01-02")})
	d := add("deals", M{"title": "three", "amount": 70, "stage_id": open, "owner_id": me})
	e.must(tok, "PATCH", fmt.Sprintf("/api/r/deals/%d", d), M{"stage_id": won})
	fc, _ := e.must(tok, "GET", "/api/reports/sales", nil)["forecast"].([]any)
	if len(fc) != 1 || num(fc[0].(map[string]any), "amount") != 150 || fc[0].(map[string]any)["month"] != next.Format("2006-01") {
		t.Error("forecast", fc)
	}

	add("targets", M{"name": "team", "metric": "won_amount", "period": "month", "goal": 1000})
	add("targets", M{"name": "mine", "metric": "won_deals", "period": "week", "goal": 2, "user_id": me})
	got := map[string]float64{}
	for _, x := range e.must(tok, "GET", "/api/home", nil)["targets"].([]any) {
		m := x.(map[string]any)
		got[m["name"].(string)] = num(m, "value")
	}
	if got["team"] != 70 || got["mine"] != 1 {
		t.Error("targets", got)
	}

	newCall := "INSERT INTO calls(company_id,direction,from_number,to_number,agent_id,connected_at,ended_at,status) VALUES($1,'inbound','1','2',$2,now(),now(),'ended') RETURNING id"
	val(&call, newCall, e.a, me)
	form := add("qa_forms", M{"name": "Card", "criteria": []M{{"label": "Greeting", "max": 5}, {"label": "Close", "max": 15}}})
	add("qa_reviews", M{"call_id": call, "form_id": form, "scores": M{"0": 5, "1": 100}}) // more than the most counts as the most
	val(&call, newCall, e.a, me)
	add("qa_reviews", M{"call_id": call, "form_id": form, "scores": M{"0": 2, "1": 8}})
	for _, x := range e.must(tok, "GET", "/api/reports/agents", nil)["rows"].([]any) {
		if m := x.(map[string]any); int64(num(m, "id")) == me && fmt.Sprint(m["qa"]) != "75" {
			t.Error("average of 100 and 50 percent", m["qa"])
		}
	}

	// Two hours of a four hour shift are over, one of them worked.
	h := func(n int) time.Time { return time.Now().Add(time.Duration(n) * time.Hour) }
	if _, err := e.d.Sys.Exec(ctx, "INSERT INTO agent_state_log(company_id,user_id,state,started_at,ended_at) VALUES($1,$2,'offline',$3,$4),($1,$2,'available',$4,$5),($1,$2,'break',$5,NULL)", e.a, me, h(-3), h(-2), h(-1)); err != nil {
		t.Fatal(err)
	}
	add("shifts", M{"user_id": me, "starts_at": h(-2), "ends_at": h(2)})
	r := e.must(tok, "GET", "/api/r/shifts", nil)["rows"].([]any)[0].(map[string]any)
	if a := num(r, "adherence"); a < 49 || a > 51 {
		t.Error("adherence", r["adherence"])
	}
	e.deny(400, tok, "POST", "/api/r/shifts", M{"user_id": me, "starts_at": h(2), "ends_at": h(-2)})

	c := add("contacts", M{"name": "Lead", "phone": "03001112233"})
	add("automations", M{"name": "score", "event": "deal.won", "actions": []M{{"type": "add_score", "points": 15}}})
	d = add("deals", M{"title": "four", "amount": 1, "stage_id": open, "contact_id": c})
	e.must(tok, "PATCH", fmt.Sprintf("/api/r/deals/%d", d), M{"stage_id": won})
	var score int
	for i := 0; i < 400 && score == 0; i++ { // the job looks every five seconds, later when the machine is busy
		time.Sleep(100 * time.Millisecond)
		val(&score, "SELECT score FROM contacts WHERE id=$1", c)
	}
	if score != 15 {
		t.Error("score", score)
	}
}
