package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
)

// Telling Google, LinkedIn and TikTok which clicks on ads became good leads and sales, so that they look for
// more people like those. Usually only the number that they gave the click themselves is sent.

type netSales struct {
	Customer string `json:"customer"` // Google Ads account, and the manager account that is used to sign in
	Manager  string `json:"manager"`
	Account  string `json:"account"` // LinkedIn ad account
	Pixel    string `json:"pixel"`   // TikTok
	Set      string `json:"set"`     // TikTok CRM event set, for leads from its own forms
	Lead     string `json:"lead"`    // the goal over there, empty: not told
	Sale     string `json:"sale"`
	People   bool   `json:"people"` // hashed email and phone too
	Agreed   bool   `json:"agreed"` // the visitors agreed to ads (Google)
	Wait     int    `json:"wait"`   // days, so that cancelled orders are not told
}

// How long after the click a sale still counts for the ad.
const netClicks = "CASE n.kind WHEN 'tiktok' THEN interval '28 days' ELSE interval '90 days' END"

// The versions we were built against.
const linkedinVersion = "202611"

var netDigits = regexp.MustCompile(`^\d{1,20}$`)
var netPixel = regexp.MustCompile(`^[A-Za-z0-9]{8,40}$`)
var netEvents = map[string][]string{"lead": {"Lead", "SubmitForm", "CompleteRegistration", "Contact"}, "sale": {"Purchase", "CompletePayment", "PlaceAnOrder"}}

func (s *Server) netSalesRoutes() {
	h := s.handle
	h("GET /api/net/sales", netSee, func(r *http.Request, id *Ident) (any, error) {
		out := M{}
		return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
			out["rows"], err = db.List(r.Context(), tx, `SELECT n.id,n.name,n.kind,n.enabled,n.sales_since,l.name AS login,n.sales->>'lead'<>'' AS lead,n.sales->>'sale'<>'' AS sale,coalesce(l.problem,'') AS problem,CASE WHEN l.refresh_enc='' THEN l.token_until ELSE l.refresh_until END AS ends,x.sent,x.failed,x.waiting,x.amount,x.currency
				FROM networks n LEFT JOIN net_logins l ON l.id=n.login_id LEFT JOIN LATERAL (SELECT count(*) FILTER (WHERE status='sent') AS sent,count(*) FILTER (WHERE status='failed') AS failed,count(*) FILTER (WHERE status='waiting') AS waiting,coalesce(sum(amount) FILTER (WHERE status='sent'),0) AS amount,max(currency) AS currency FROM ad_results WHERE network_id=n.id AND at>now()-interval '30 days') x ON true
				WHERE n.kind<>'other' ORDER BY n.id`)
			return
		})
	})
	h("GET /api/networks/{id}/sales", netEdit, func(r *http.Request, id *Ident) (any, error) {
		n, err := s.netOf(r, id)
		if err != nil {
			return nil, err
		}
		return s.netView(r.Context(), n)
	})
	h("PUT /api/networks/{id}/sales", netEdit, s.netSalesSet)
	h("POST /api/networks/{id}/sales/test", netEdit, s.netSalesTest)
	h("GET /api/networks/{id}/sales/goals", netEdit, func(r *http.Request, id *Ident) (any, error) {
		n, err := s.netOf(r, id)
		if err != nil {
			return nil, err
		}
		if a := netClean(r.URL.Query().Get("account")); a != "" {
			n.Set.Account = a
		}
		l, err := s.linkedinGoals(r.Context(), n)
		return M{"rows": l}, netSay(err)
	})
	h("POST /api/networks/{id}/sales/goals", netEdit, s.linkedinGoalNew)
	h("POST /api/networks/{id}/sales/again", netEdit, func(r *http.Request, id *Ident) (any, error) {
		n, err := s.netOf(r, id)
		if err != nil {
			return nil, err
		}
		var l int64
		return M{"count": &l}, s.tenant(r, id, func(tx pgx.Tx) error {
			t, err := tx.Exec(r.Context(), "UPDATE ad_results SET status='waiting',tries=0,next_at=now(),problem='' WHERE network_id=$1 AND status='failed' AND at>now()-interval '7 days'", n.ID)
			l = t.RowsAffected()
			return err
		})
	})
}

type netTo struct {
	ID, Company int64
	Kind, Name  string
	Set         netSales
	Login       *int64
	Key         string // sealed
	On          bool
}

const netToCols = "SELECT n.id,n.company_id,n.kind,n.name,n.sales,n.login_id,n.sales_key_enc,n.sales_since IS NOT NULL FROM networks n "

func (s *Server) netOf(r *http.Request, id *Ident) (*netTo, error) {
	row, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var n netTo
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), netToCols+"WHERE n.id=$1 AND n.kind<>'other'", row).Scan(&n.ID, &n.Company, &n.Kind, &n.Name, &n.Set, &n.Login, &n.Key, &n.On)
	}); db.NotFound(err) {
		return nil, notFound()
	}
	return &n, err
}

func (s *Server) netView(ctx context.Context, n *netTo) (any, error) {
	out := M{"id": n.ID, "kind": n.Kind, "name": n.Name, "on": n.On, "sales": n.Set, "key": n.Key != "", "login": nil, "app": n.Kind == "tiktok", "events": netEvents}
	var a struct {
		ID       int64      `json:"id"`
		Name     string     `json:"name"`
		Problem  string     `json:"problem"`
		Ends     *time.Time `json:"ends"`
		Provider string     `json:"-"`
	}
	if n.Login != nil {
		if err := s.DB.Sys.QueryRow(ctx, "SELECT id,name,problem,CASE WHEN refresh_enc='' THEN token_until ELSE refresh_until END FROM net_logins WHERE id=$1 AND company_id=$2", *n.Login, n.Company).Scan(&a.ID, &a.Name, &a.Problem, &a.Ends); err == nil {
			out["login"] = a
		} else if !db.NotFound(err) {
			return nil, err
		}
	}
	if n.Kind != "tiktok" {
		var own, any_ bool
		if err := s.DB.Sys.QueryRow(ctx, "SELECT coalesce(bool_or(company_id=$2),false),count(*)>0 FROM net_apps WHERE provider=$1 AND (company_id=$2 OR company_id IS NULL)", n.Kind, n.Company).Scan(&own, &any_); err != nil {
			return nil, err
		}
		out["app"], out["own"] = any_, own
	}
	return out, nil
}

func netClean(t string) string {
	return strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(t))
}

func (s *Server) netSalesSet(r *http.Request, id *Ident) (any, error) {
	n, err := s.netOf(r, id)
	if err != nil {
		return nil, err
	}
	was := n.Set
	in := struct {
		On    *bool     `json:"on"`
		Key   string    `json:"key"`
		Sales *netSales `json:"sales"`
	}{Sales: &n.Set}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if in.Sales == nil { // null
		in.Sales = &was
	}
	v := in.Sales
	for _, p := range []*string{&v.Customer, &v.Manager, &v.Account, &v.Pixel, &v.Set} {
		*p = netClean(*p)
	}
	v.Lead, v.Sale = strings.TrimSpace(v.Lead), strings.TrimSpace(v.Sale)
	if in.Key = strings.TrimSpace(in.Key); len(in.Key) > 1000 {
		return nil, badField("key", "This is too long for an access token.")
	} else if in.Key != "" {
		n.Key = s.Box.Seal(in.Key)
	}
	on := n.On
	if in.On != nil {
		on = *in.On
	}
	for _, x := range []struct{ field, v, name string }{{"customer", v.Customer, "Google Ads account"}, {"manager", v.Manager, "manager account"}} {
		if x.v != "" && (len(x.v) != 10 || !netDigits.MatchString(x.v)) {
			return nil, badField(x.field, "The number of the "+x.name+" has 10 digits, such as 123-456-7890.")
		}
	}
	if v.Account != "" && !netDigits.MatchString(v.Account) {
		return nil, badField("account", "The number of the ad account has digits only.")
	}
	if v.Pixel != "" && !netPixel.MatchString(v.Pixel) {
		return nil, badField("pixel", "The ID of the pixel has letters and digits only.")
	}
	if v.Set != "" && !netDigits.MatchString(v.Set) {
		return nil, badField("set", "The ID of the event set has digits only.")
	}
	if v.Wait < 0 || v.Wait > 5 {
		return nil, badField("wait", "Wait 5 days at most. The networks refuse sales that are older than a week.")
	}
	for k, g := range map[string]string{"lead": v.Lead, "sale": v.Sale} {
		if g == "" {
			continue
		}
		if n.Kind == "tiktok" {
			ok := false
			for _, e := range netEvents[k] {
				ok = ok || e == g
			}
			if !ok {
				return nil, badField(k, "Choose an event of TikTok.")
			}
		} else if !netDigits.MatchString(g) {
			return nil, badField(k, "Enter the number of the goal, digits only.")
		}
	}
	if on {
		if err = s.netReady(n, v); err != nil {
			return nil, err
		}
	}
	b, _ := json.Marshal(v)
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), "UPDATE networks SET sales=$2,sales_key_enc=$3,sales_since=CASE WHEN $4 THEN coalesce(sales_since,now()) END WHERE id=$1", n.ID, string(b), n.Key, on)
		return err
	}); err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "networks", n.ID, M{"sales": on, "goals": M{"lead": v.Lead, "sale": v.Sale}, "email and phone": v.People})
	s.changed("networks", n.Company)
	n.Set, n.On = *v, on
	return s.netView(r.Context(), n)
}

// netReady says what is missing.
func (s *Server) netReady(n *netTo, v *netSales) error {
	switch {
	case n.Kind != "tiktok" && n.Login == nil:
		return badField("login", "Sign in first.")
	case n.Kind == "google" && v.Customer == "":
		return badField("customer", "Enter the number of the Google Ads account.")
	case n.Kind == "linkedin" && v.Account == "":
		return badField("account", "Enter the number of the ad account.")
	case n.Kind == "tiktok" && v.Pixel == "":
		return badField("pixel", "Enter the ID of the pixel.")
	case n.Kind == "tiktok" && n.Key == "":
		return badField("key", "Enter the access token.")
	case v.Lead == "" && v.Sale == "":
		return badField("sale", "Choose what is told: sales, good leads, or both.")
	}
	return nil
}

// netSay makes an answer for a person of an error.
func netSay(err error) error {
	if err == nil {
		return nil
	}
	var e *Err
	if errors.As(err, &e) {
		return err
	}
	if errors.Is(err, errSignIn) {
		return bad("The sign-in has ended. Sign in again.")
	}
	return bad(err.Error())
}

// ── what the networks want ──

// netRow is one result on its way.
type netRow struct {
	ID       int64
	Event    string // lead or sale
	Who      netWho
	Amount   *float64
	Currency string
	At       time.Time
	Email    string
	Phone    string // digits with the country code
}

type netWho struct {
	Click map[string]string `json:"click"`
	Lead  string            `json:"lead,omitempty"`
	Page  string            `json:"page,omitempty"`
}

func (x *netRow) id() string { return "sy-" + itoa(x.ID) }

func netHash(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// netMail follows the rules of Google: Gmail ignores dots, and everything after a plus sign.
func netMail(t string, google bool) string {
	t = strings.ToLower(strings.TrimSpace(t))
	name, at, ok := strings.Cut(t, "@")
	if ok && google && (at == "gmail.com" || at == "googlemail.com") {
		name, _, _ = strings.Cut(name, "+")
		t = strings.ReplaceAll(name, ".", "") + "@" + at
	}
	return t
}

// netTell sends one result. For Google it gives the number under which one can ask later what became of it.
func (s *Server) netTell(ctx context.Context, n *netTo, x *netRow, try bool) (string, error) {
	goal := n.Set.Sale
	if x.Event == "lead" {
		goal = n.Set.Lead
	}
	if goal == "" {
		return "", &crmErr{Code: 400, Text: "This goal is switched off."}
	}
	if !n.Set.People && !try {
		x.Email, x.Phone = "", ""
	}
	nobody := &crmErr{Code: 400, Text: "Nothing is known that " + netName(n.Kind) + " could find the person by. Sending the email address and the phone number too would help."}
	switch n.Kind {
	case "google":
		tok, err := s.netToken(ctx, *n.Login)
		if err != nil {
			return "", err
		}
		acc := func(a string) M { return M{"accountType": "GOOGLE_ADS", "accountId": a} }
		e := M{"eventTimestamp": x.At.UTC().Format(time.RFC3339), "transactionId": x.id(), "eventSource": "WEB"}
		ids, people := M{}, []M{}
		for _, k := range []string{"gclid", "gbraid", "wbraid"} { // one of them, the best first
			if v := x.Who.Click[k]; v != "" {
				ids[k] = v
				break
			}
		}
		if x.Who.Lead != "" {
			ids["leadId"] = x.Who.Lead
		}
		if len(ids) > 0 {
			e["adIdentifiers"] = ids
		}
		if x.Email != "" {
			people = append(people, M{"emailAddress": netHash(netMail(x.Email, true))})
		}
		if x.Phone != "" {
			people = append(people, M{"phoneNumber": netHash("+" + x.Phone)})
		}
		if len(people) > 0 {
			e["userData"] = M{"userIdentifiers": people}
		} else if len(ids) == 0 {
			return "", nobody
		}
		if x.Amount != nil {
			e["conversionValue"], e["currency"] = *x.Amount, x.Currency
		}
		in := M{"destinations": []M{{"operatingAccount": acc(n.Set.Customer), "loginAccount": acc(first(n.Set.Manager, n.Set.Customer)), "productDestinationId": goal}}, "encoding": "HEX", "events": []M{e}}
		if n.Set.Agreed {
			in["consent"] = M{"adUserData": "CONSENT_GRANTED", "adPersonalization": "CONSENT_GRANTED"}
		}
		if try {
			in["validateOnly"] = true
		}
		a, err := s.netWeb("Google", "gdm", tok, "error.details.1.fieldViolations.0.description", "error.details.0.fieldViolations.0.description", "error.details.1.fieldViolations.0.reason").do(ctx, "POST", "/v1/events:ingest", in)
		return flow.Pick(a, "requestId"), s.netUnsigned(ctx, n, err)
	case "linkedin":
		tok, err := s.netToken(ctx, *n.Login)
		if err != nil {
			return "", err
		}
		ids := []M{}
		add := func(k, v string) { ids = append(ids, M{"idType": k, "idValue": v}) }
		if v := x.Who.Click["li_fat_id"]; v != "" {
			add("LINKEDIN_FIRST_PARTY_ADS_TRACKING_UUID", v)
		}
		if x.Email != "" {
			add("SHA256_EMAIL", netHash(netMail(x.Email, false)))
		}
		if x.Phone != "" {
			add("SHA256_PHONE", netHash(x.Phone))
		}
		who := M{"userIds": ids}
		if strings.HasPrefix(x.Who.Lead, "urn:li:leadGenFormResponse:") {
			who["lead"] = x.Who.Lead
		} else if len(ids) == 0 {
			return "", nobody
		}
		e := M{"conversion": "urn:lla:llaPartnerConversion:" + goal, "conversionHappenedAt": x.At.UnixMilli(), "user": who, "eventId": x.id()}
		if x.Amount != nil {
			e["conversionValue"] = M{"currencyCode": x.Currency, "amount": strconv.FormatFloat(*x.Amount, 'f', 2, 64)}
		}
		_, err = s.linkedin(tok).do(ctx, "POST", "/rest/conversionEvents", e)
		return "", s.netUnsigned(ctx, n, err)
	case "tiktok":
		key, err := s.Box.Open(n.Key)
		if err != nil {
			return "", errSignIn
		}
		who, e, in := M{}, M{"event": goal, "event_time": x.At.Unix(), "event_id": x.id()}, M{"event_source": "web", "event_source_id": n.Set.Pixel}
		if v := x.Who.Click["ttclid"]; v != "" {
			who["ttclid"] = v
		}
		if x.Email != "" {
			who["email"] = []string{netHash(netMail(x.Email, false))}
		}
		if x.Phone != "" {
			who["phone"] = []string{netHash("+" + x.Phone)}
		}
		if len(who) == 0 && (x.Who.Lead == "" || n.Set.Set == "") {
			return "", nobody
		}
		e["user"], e["page"] = who, M{"url": first(x.Who.Page, s.site(n.Company))}
		if x.Who.Lead != "" && n.Set.Set != "" { // a lead from a form of TikTok is a CRM event, which must have a name of its own
			in["event_source"], in["event_source_id"] = "crm", n.Set.Set
			e["event"], e["lead"] = map[string]string{"lead": "Good lead", "sale": "Sale"}[x.Event], M{"lead_id": x.Who.Lead, "lead_event_source": "CRM"}
			delete(who, "ttclid")
			delete(e, "page")
		}
		if x.Amount != nil {
			e["properties"] = M{"currency": x.Currency, "value": *x.Amount}
		}
		if try {
			in["test_event_code"] = x.Who.Lead
			delete(e, "lead")
		}
		in["data"] = []M{e}
		return "", s.tiktokSend(ctx, key, in)
	}
	return "", errors.New("unknown network")
}

func netName(kind string) string {
	return map[string]string{"google": "Google", "linkedin": "LinkedIn", "tiktok": "TikTok"}[kind]
}

// netUnsigned notices a sign-in that was taken back at the network.
func (s *Server) netUnsigned(ctx context.Context, n *netTo, err error) error {
	var e *crmErr
	if !errors.As(err, &e) || e.Code != 401 || n.Login == nil {
		return err
	}
	// The token may just be old: a new one is fetched next time. If that is refused too, netToken tells the person.
	s.DB.Sys.Exec(ctx, "UPDATE net_logins SET token_until=now() WHERE id=$1", *n.Login)
	if _, err := s.netToken(ctx, *n.Login); err != nil {
		return err
	}
	return &crmErr{Code: 503, Text: e.Text}
}

func (s *Server) linkedin(tok string) *crmWeb {
	w := s.netWeb("LinkedIn", "li", tok)
	w.head["Linkedin-Version"], w.head["X-Restli-Protocol-Version"] = linkedinVersion, "2.0.0"
	return w
}

// tiktokSend posts an event. TikTok answers 200 even when it refuses, with a code in the answer.
func (s *Server) tiktokSend(ctx context.Context, key string, in M) error {
	w := s.netWeb("TikTok", "ttbiz", "")
	w.head["Access-Token"] = key
	a, err := w.do(ctx, "POST", "/open_api/v1.3/event/track/", in)
	if err != nil {
		return err
	}
	code, _ := strconv.Atoi(flow.Pick(a, "code"))
	if code == 0 {
		return nil
	}
	e := &crmErr{Code: 400, Text: "TikTok refused it: " + cutRunes(first(flow.Pick(a, "message"), "error "+itoa(int64(code))), 300)}
	if code >= 50000 || code == 40100 || code == 40016 {
		e.Code = 503
	}
	return e
}

type netGoal struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

func (s *Server) linkedinGoals(ctx context.Context, n *netTo) ([]netGoal, error) {
	if n.Kind != "linkedin" {
		return nil, notFound()
	}
	if n.Login == nil {
		return nil, badField("login", "Sign in first.")
	}
	if !netDigits.MatchString(n.Set.Account) {
		return nil, badField("account", "Enter the number of the ad account.")
	}
	tok, err := s.netToken(ctx, *n.Login)
	if err != nil {
		return nil, err
	}
	a, err := s.linkedin(tok).do(ctx, "GET", "/rest/conversions?q=account&account="+url.QueryEscape("urn:li:sponsoredAccount:"+n.Set.Account), nil)
	if err = s.netUnsigned(ctx, n, err); err != nil {
		return nil, err
	}
	l := []netGoal{}
	top, _ := a.(map[string]any)
	rows, _ := top["elements"].([]any)
	for _, x := range rows {
		if flow.Pick(x, "conversionMethod") == "CONVERSIONS_API" && flow.Pick(x, "enabled") == "true" {
			l = append(l, netGoal{flow.Pick(x, "id"), flow.Pick(x, "name"), flow.Pick(x, "type")})
		}
	}
	return l, nil
}

func (s *Server) linkedinGoalNew(r *http.Request, id *Ident) (any, error) {
	n, err := s.netOf(r, id)
	if err != nil {
		return nil, err
	}
	var in struct{ Account, What string }
	if err = body(r, &in); err != nil {
		return nil, err
	}
	kind := map[string]string{"lead": "QUALIFIED_LEAD", "sale": "PURCHASE"}[in.What]
	if in.Account = netClean(in.Account); kind == "" || n.Kind != "linkedin" || n.Login == nil || !netDigits.MatchString(in.Account) {
		return nil, badField("account", "Sign in and enter the number of the ad account first.")
	}
	tok, err := s.netToken(r.Context(), *n.Login)
	if err != nil {
		return nil, netSay(err)
	}
	name := map[string]string{"lead": "Good lead", "sale": "Sale"}[in.What] + " (CRM)"
	a, err := s.linkedin(tok).do(r.Context(), "POST", "/rest/conversions?autoAssociationType=ALL_CAMPAIGNS", M{"name": name, "account": "urn:li:sponsoredAccount:" + in.Account, "conversionMethod": "CONVERSIONS_API",
		"postClickAttributionWindowSize": 90, "viewThroughAttributionWindowSize": 30, "attributionType": "LAST_TOUCH_BY_CAMPAIGN", "type": kind})
	if err = s.netUnsigned(r.Context(), n, err); err != nil {
		return nil, netSay(err)
	}
	g := netGoal{flow.Pick(a, "id"), name, kind}
	if g.ID == "" {
		return nil, bad("LinkedIn made the goal but did not say its number. Load the goals again.")
	}
	s.audit(r, id, "created a goal", "networks", n.ID, M{"goal": g.ID, "name": name})
	return g, nil
}

func (s *Server) netSalesTest(r *http.Request, id *Ident) (any, error) {
	n, err := s.netOf(r, id)
	if err != nil {
		return nil, err
	}
	var in struct{ Code string }
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if err = s.netReady(n, &n.Set); err != nil {
		return nil, err
	}
	if !s.limits.ok("netsales:"+itoa(n.ID), 10, time.Minute) {
		return nil, &Err{429, "slow_down", "Wait a minute before the next test.", ""}
	}
	ctx, one := r.Context(), 1.0
	switch n.Kind {
	case "linkedin": // a test would count as a sale there, so the goals are looked at instead
		l, err := s.linkedinGoals(ctx, n)
		if err != nil {
			return nil, netSay(err)
		}
		for _, g := range []string{n.Set.Lead, n.Set.Sale} {
			ok := g == ""
			for _, x := range l {
				ok = ok || x.ID == g
			}
			if !ok {
				return nil, bad("Goal " + g + " is not in this ad account, or it is switched off there.")
			}
		}
		return M{"text": "The sign-in works and LinkedIn knows the goals. No test sale was sent, because it would count."}, nil
	case "tiktok":
		if in.Code = strings.TrimSpace(in.Code); in.Code == "" || len(in.Code) > 60 {
			return nil, badField("code", "Enter the test code from the Events Manager of TikTok.")
		}
	}
	for _, k := range []string{"lead", "sale"} {
		if k == "lead" && n.Set.Lead == "" || k == "sale" && n.Set.Sale == "" {
			continue
		}
		x := &netRow{Event: k, At: time.Now().Add(-time.Minute), Email: "test@example.com"}
		if k == "sale" {
			x.Amount, x.Currency = &one, "USD"
		}
		if n.Kind == "tiktok" {
			t := *n
			t.Set.Set = "" // the test page of TikTok shows web events
			x.Who.Lead = in.Code
			x.ID = time.Now().UnixNano()
			n = &t
		}
		if _, err = s.netTell(ctx, n, x, true); err != nil {
			return nil, netSay(err)
		}
	}
	return M{"text": map[string]string{"google": "Google accepts the account and the goals. The test does not count as a sale.", "tiktok": "TikTok took the test. It shows up under Test events in a moment."}[n.Kind]}, nil
}

// ── on their way ──

// Where people came from: a click on an ad that led to our website, or a lead form of the network.
const netCame = `came AS MATERIALIZED (
	SELECT n.id AS net,vr.contact_id,v.started_at AS at,v.click,'' AS lead,coalesce('https://'||replace(w.domains[1],'*.','')||v.landing,'') AS page FROM net n JOIN visits v ON v.company_id=n.company_id JOIN visitors vr ON vr.id=v.visitor_id JOIN sites w ON w.id=v.site_id
		WHERE vr.contact_id IS NOT NULL AND v.started_at>now()-interval '98 days' AND v.click ?| CASE n.kind WHEN 'google' THEN '{gclid,gbraid,wbraid}'::text[] WHEN 'tiktok' THEN '{ttclid}' ELSE '{li_fat_id}' END
	UNION ALL SELECT n.id,l.contact_id,l.filled_at,CASE WHEN l.click='' THEN '{}' ELSE jsonb_build_object(CASE n.kind WHEN 'google' THEN 'gclid' WHEN 'tiktok' THEN 'ttclid' ELSE 'li_fat_id' END,l.click) END,CASE WHEN l.external_id ~ '^h[0-9a-f]{24}$' THEN '' ELSE l.external_id END,''
		FROM net n JOIN ad_leads l ON l.network_id=n.id WHERE l.contact_id IS NOT NULL AND l.filled_at>now()-interval '98 days')`
const netOn = `net AS (SELECT n.* FROM networks n JOIN companies c ON c.id=n.company_id WHERE n.sales_since IS NOT NULL AND n.enabled AND c.status<>'suspended')`
const netWhoSQL = `json_build_object('click',m.click,'lead',m.lead,'page',m.page)`

func (s *Server) netSalesTick(ctx context.Context) {
	for _, q := range []string{
		// Somebody new came through an ad and became a good lead.
		`WITH ` + netOn + `,` + netCame + ` INSERT INTO ad_results(company_id,network_id,contact_id,key,event,who,at)
			SELECT DISTINCT ON (n.id,k.id) n.company_id,n.id,k.id,'lead:'||k.id,'lead',` + netWhoSQL + `,now() FROM net n JOIN came m ON m.net=n.id JOIN contacts k ON k.id=m.contact_id
			WHERE n.sales->>'lead'<>'' AND k.status IN ('qualified','customer') AND k.created_at>m.at-interval '1 day' AND m.at>=n.sales_since-interval '7 days' AND m.at<now()-interval '1 minute' AND NOT EXISTS (SELECT 1 FROM ad_results o WHERE o.network_id=n.id AND o.contact_id=k.id AND o.event='lead') ORDER BY n.id,k.id,m.at DESC ON CONFLICT DO NOTHING`,
		// Somebody bought after a click. The last click before the sale counts.
		`WITH ` + netOn + `,` + netCame + ` INSERT INTO ad_results(company_id,network_id,contact_id,key,event,who,amount,currency,at)
			SELECT DISTINCT ON (n.id,m.contact_id,y.at,y.amount) n.company_id,n.id,m.contact_id,'sale:'||m.contact_id||':'||extract(epoch FROM y.at)::bigint||':'||y.amount,'sale',` + netWhoSQL + `,y.amount,y.currency,y.at
			FROM net n JOIN came m ON m.net=n.id JOIN ` + salesSQL + ` y ON y.company_id=n.company_id AND y.contact_id=m.contact_id AND y.at>m.at AND y.at<m.at+` + netClicks + `
			WHERE n.sales->>'sale'<>'' AND y.at>=n.sales_since AND y.at>now()-interval '7 days' AND y.at<=now()-make_interval(days=>coalesce((n.sales->>'wait')::int,0)) AND y.amount>0 AND y.currency<>'' AND NOT EXISTS (SELECT 1 FROM ad_results o WHERE o.network_id=n.id AND o.contact_id=m.contact_id AND o.event='sale' AND o.at=y.at AND o.amount=y.amount) ORDER BY n.id,m.contact_id,y.at,y.amount,m.at DESC ON CONFLICT DO NOTHING`,
	} {
		if _, err := s.DB.Sys.Exec(ctx, q); err != nil {
			slog.Error("results for networks", "err", err)
			return
		}
	}
	rows, err := s.DB.Sys.Query(ctx, `SELECT x.id,x.network_id,x.event,x.who,x.amount::float8,x.currency,x.at,coalesce(k.email,''),coalesce(k.phone_norm,'') FROM ad_results x JOIN networks n ON n.id=x.network_id JOIN companies c ON c.id=n.company_id LEFT JOIN contacts k ON k.id=x.contact_id
		WHERE x.status='waiting' AND x.next_at<=now() AND n.sales_since IS NOT NULL AND n.enabled AND c.status<>'suspended' ORDER BY x.next_at,x.id LIMIT 100`)
	if err != nil {
		slog.Error("results for networks", "err", err)
		return
	}
	type item struct {
		netRow
		Net int64
	}
	l, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x item, err error) {
		err = r.Scan(&x.ID, &x.Net, &x.Event, &x.Who, &x.Amount, &x.Currency, &x.At, &x.Email, &x.Phone)
		return
	})
	if err != nil {
		slog.Error("results for networks", "err", err)
		return
	}
	nets, stop := map[int64]*netTo{}, map[int64]bool{}
	for _, x := range l {
		if stop[x.Net] {
			continue
		}
		n := nets[x.Net]
		if n == nil {
			if n, err = s.netByID(ctx, x.Net); err != nil {
				continue
			}
			nets[x.Net] = n
		}
		var ref string
		if n.Kind != "tiktok" && n.Login == nil {
			err = errSignIn
		} else {
			ref, err = s.netTell(ctx, n, &x.netRow, false)
		}
		s.netSent(ctx, n, x.ID, ref, err)
		var e *crmErr
		stop[x.Net] = errors.Is(err, errSignIn) || errors.As(err, &e) && (e.Code == 429 || e.Code >= 500)
	}
	s.netLook(ctx)
}

func (s *Server) netByID(ctx context.Context, id int64) (*netTo, error) {
	var n netTo
	err := s.DB.Sys.QueryRow(ctx, netToCols+"WHERE n.id=$1", id).Scan(&n.ID, &n.Company, &n.Kind, &n.Name, &n.Set, &n.Login, &n.Key, &n.On)
	return &n, err
}

func (s *Server) netSent(ctx context.Context, n *netTo, row int64, ref string, err error) {
	var e *crmErr
	switch {
	case err == nil:
		_, err = s.DB.Sys.Exec(ctx, "UPDATE ad_results SET status='sent',sent_at=now(),problem='',request=$2,look_at=CASE WHEN $2<>'' THEN now()+interval '30 minutes' END WHERE id=$1", row, ref)
	case errors.Is(err, errSignIn): // it waits for a person, for as long as the network would still take it
		_, err = s.DB.Sys.Exec(ctx, "UPDATE ad_results SET problem='Waits until somebody signs in again.',next_at=now()+interval '1 hour',status=CASE WHEN at<now()-interval '7 days' THEN 'failed' ELSE status END WHERE network_id=$1 AND status='waiting'", n.ID)
	case errors.As(err, &e) && e.Code < 500 && e.Code != 429 && e.Code != 408:
		_, err = s.DB.Sys.Exec(ctx, "UPDATE ad_results SET status='failed',tries=tries+1,problem=$2 WHERE id=$1", row, cutRunes(e.Text, 300))
	default:
		_, err = s.DB.Sys.Exec(ctx, "UPDATE ad_results SET tries=tries+1,problem=$2,status=CASE WHEN tries>=8 THEN 'failed' ELSE 'waiting' END,next_at=now()+make_interval(mins=>5*(tries+1)*(tries+1)) WHERE id=$1", row, cutRunes(err.Error(), 300))
	}
	if err != nil {
		slog.Error("results for networks", "err", err)
	}
}

// Why Google did not count a sale, in words that say what to do.
var googleWhy = map[string]string{
	"CLICK_NOT_FOUND": "Google does not know this click. Is it the right Google Ads account?", "INVALID_GCLID": "Google does not know this click. Is it the right Google Ads account?", "INVALID_OPERATING_ACCOUNT_FOR_CLICK": "The click belongs to another Google Ads account.",
	"EXPIRED_CLICK": "The click is too old for this goal.", "TOO_RECENT_CLICK": "The click was only hours old. Google asks for some time in between.", "CONVERSION_PRECEDES_CLICK": "The sale was before the click.",
	"DUPLICATE_GCLID": "Google had this sale already.", "DUPLICATE_TRANSACTION_ID": "Google had this sale already.", "DESTINATION_TOO_RECENTLY_CREATED": "The goal is too new. Google takes sales for it after a few hours.",
	"DESTINATION_ACCOUNT_ENHANCED_CONVERSIONS_TERMS_NOT_SIGNED": "Accept the terms for customer data in Google Ads first, under Goals, Settings.",
	"NO_CONSENT": "Google wants to know that the person agreed. Switch on “Our visitors agreed” if that is so.", "UNKNOWN_CONSENT": "Google wants to know that the person agreed. Switch on “Our visitors agreed” if that is so.", "DENIED_CONSENT": "The person did not agree to ads.",
	"EVENT_TOO_OLD": "The sale is too old.",
}

// netLook asks Google what became of the sales, because it checks them only after it took them.
func (s *Server) netLook(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT x.id,x.network_id,x.request,x.sent_at,x.tries FROM ad_results x JOIN networks n ON n.id=x.network_id WHERE x.look_at<=now() AND n.login_id IS NOT NULL ORDER BY x.look_at LIMIT 50")
	if err != nil {
		return
	}
	type ask struct {
		ID, Net int64
		Request string
		Sent    time.Time
		Tries   int
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ask])
	if err != nil {
		slog.Error("results for networks", "err", err)
		return
	}
	for _, x := range l {
		n, err := s.netByID(ctx, x.Net)
		if err != nil || n.Login == nil {
			continue
		}
		later := func() {
			// Google needs up to a day. After three days nothing more is to be expected.
			s.DB.Sys.Exec(ctx, "UPDATE ad_results SET look_at=CASE WHEN sent_at>now()-interval '3 days' THEN now()+interval '3 hours' END WHERE id=$1", x.ID)
		}
		tok, err := s.netToken(ctx, *n.Login)
		if err != nil {
			later()
			continue
		}
		a, err := s.netWeb("Google", "gdm", tok).do(ctx, "GET", "/v1/requestStatus:retrieve?requestId="+url.QueryEscape(x.Request), nil)
		at := "requestStatusPerDestination.0."
		switch state := flow.Pick(a, at+"requestStatus"); {
		case err != nil || state == "PROCESSING" || state == "":
			later()
		case state == "SUCCESS":
			s.DB.Sys.Exec(ctx, "UPDATE ad_results SET look_at=NULL WHERE id=$1", x.ID)
		default:
			why := strings.TrimPrefix(flow.Pick(a, at+"errorInfo.errorCounts.0.reason"), "PROCESSING_ERROR_REASON_")
			if (why == "TOO_RECENT_CLICK" || why == "DESTINATION_TOO_RECENTLY_CREATED" || why == "INTERNAL_ERROR") && x.Tries < 4 { // these are worth another try
				s.DB.Sys.Exec(ctx, "UPDATE ad_results SET status='waiting',look_at=NULL,tries=tries+1,problem=$2,next_at=now()+interval '8 hours' WHERE id=$1", x.ID, first(googleWhy[why], "Google asked to try again later."))
				continue
			}
			s.DB.Sys.Exec(ctx, "UPDATE ad_results SET status='failed',look_at=NULL,problem=$2 WHERE id=$1", x.ID, first(googleWhy[why], fmt.Sprintf("Google did not count it: %s.", strings.ToLower(strings.ReplaceAll(first(why, "no reason given"), "_", " ")))))
		}
	}
}
