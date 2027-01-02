package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/flow"
	"github.com/jackc/pgx/v5"
)

// Ways to be paid. A payment service is described by a recipe: one request that makes a link, one that asks for its state.
// The known services are recipes too, so a company can connect any other service in the panel, without new code.

type recipe struct {
	Method     string   `json:"method,omitempty"`
	URL        string   `json:"url,omitempty"`
	Body       string   `json:"body,omitempty"`      // JSON, or a form when it does not start with {
	ID         string   `json:"id_path,omitempty"`   // where the answer has the ID
	Link       string   `json:"link_path,omitempty"` // and the link to pay
	CheckURL   string   `json:"check_url,omitempty"`
	CheckBody  string   `json:"check_body,omitempty"` // empty: GET
	State      string   `json:"state_path,omitempty"` // several with commas
	Paid       []string `json:"paid,omitempty"`
	Closed     []string `json:"closed,omitempty"`
	Amount     string   `json:"amount_path,omitempty"` // what was paid, to compare
	Small      bool     `json:"small_units,omitempty"` // the service counts in cents
	NeedsEmail bool     `json:"needs_email,omitempty"`
	Hours      int      `json:"hours,omitempty"` // how long its links live
}

type payKind struct {
	Kind   string      `json:"kind"`
	Name   string      `json:"name"`
	Hint   string      `json:"hint"`
	Fields [][2]string `json:"fields"` // what the company enters
	Page   string      `json:"page"`   // where it is found
	auth   string      // Bearer or Basic, before the credentials
	recipe recipe
}

var payKinds = []payKind{
	{Kind: "stripe", Name: "Stripe", Hint: "Cards, Apple Pay, Google Pay and what you turned on in Stripe.", Fields: [][2]string{{"key", "Secret key"}}, Page: "https://dashboard.stripe.com/apikeys", auth: "Bearer", recipe: recipe{
		Method: "POST", URL: "https://api.stripe.com/v1/checkout/sessions", ID: "id", Link: "url", CheckURL: "https://api.stripe.com/v1/checkout/sessions/{{id}}", State: "payment_status,status", Paid: []string{"paid"}, Closed: []string{"expired"}, Amount: "amount_total", Small: true, Hours: 24,
		Body: "mode=payment&client_reference_id={{code}}&success_url={{return_url}}&cancel_url={{page_url}}&customer_email={{email}}&line_items[0][quantity]=1&line_items[0][price_data][currency]={{currency_small}}&line_items[0][price_data][unit_amount]={{amount}}&line_items[0][price_data][product_data][name]={{about}}"}},
	{Kind: "razorpay", Name: "Razorpay", Hint: "Cards, UPI, net banking and wallets in India.", Fields: [][2]string{{"id", "Key ID"}, {"key", "Key secret"}}, Page: "https://dashboard.razorpay.com/app/keys", auth: "Basic", recipe: recipe{
		Method: "POST", URL: "https://api.razorpay.com/v1/payment_links", ID: "id", Link: "short_url", CheckURL: "https://api.razorpay.com/v1/payment_links/{{id}}", State: "status", Paid: []string{"paid"}, Closed: []string{"expired", "cancelled"}, Amount: "amount_paid", Small: true, Hours: 48,
		Body: `{"amount":{{amount}},"currency":"{{currency}}","reference_id":"{{code}}-{{time}}","description":"{{about}}","customer":{"name":"{{name}}","contact":"{{phone}}","email":"{{email}}"},"notify":{"sms":false,"email":false},"callback_url":"{{return_url}}","callback_method":"get"}`}},
	{Kind: "paystack", Name: "Paystack", Hint: "Cards, bank and mobile money in Nigeria, Ghana, South Africa and Kenya.", Fields: [][2]string{{"key", "Secret key"}}, Page: "https://dashboard.paystack.com/#/settings/developers", auth: "Bearer", recipe: recipe{
		Method: "POST", URL: "https://api.paystack.co/transaction/initialize", ID: "data.reference", Link: "data.authorization_url", CheckURL: "https://api.paystack.co/transaction/verify/{{id}}", State: "data.status", Paid: []string{"success"}, Closed: []string{"reversed"}, Amount: "data.amount", Small: true, NeedsEmail: true, Hours: 24,
		Body: `{"email":"{{email}}","amount":{{amount}},"currency":"{{currency}}","reference":"{{code}}-{{time}}","callback_url":"{{return_url}}"}`}},
	{Kind: "service", Name: "Another payment service", Hint: "Every service that makes a link through its API. You describe the two requests once."},
	{Kind: "transfer", Name: "Bank or wallet transfer", Hint: "The customer sees your account number and sends the receipt. Your team confirms the money."},
}

func payKindOf(kind string) *payKind {
	i := slices.IndexFunc(payKinds, func(k payKind) bool { return k.Kind == kind })
	if i < 0 {
		return nil
	}
	return &payKinds[i]
}

type payMethod struct {
	ID, Company       int64
	Name, Kind, Hint  string
	On                bool
	Enc               string
	Currencies        []string
	Details, Recipe   string
	Hook, CompanyName string
}

func (s *Server) payMethods(ctx context.Context, where string, args ...any) ([]payMethod, error) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT m.id,coalesce(m.company_id,0),m.name,m.kind,m.hint,m.enabled,m.credentials_enc,m.currencies,m.details,m.recipe::text,m.hook,coalesce(c.name,'') FROM pay_methods m LEFT JOIN companies c ON c.id=m.company_id WHERE "+where+" ORDER BY m.position,m.id", args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[payMethod])
}

func (m *payMethod) recipe() (r recipe) {
	k := payKindOf(m.Kind)
	if k == nil {
		return
	}
	if r = k.recipe; m.Kind == "service" {
		json.Unmarshal([]byte(m.Recipe), &r)
	}
	r.Hours = cmp.Or(r.Hours, 24)
	r.Method = first(r.Method, "POST")
	return
}

// Currencies whose smallest unit is not a hundredth.
var unitDigits = map[string]int{"BIF": 0, "CLP": 0, "DJF": 0, "GNF": 0, "JPY": 0, "KMF": 0, "KRW": 0, "MGA": 0, "PYG": 0, "RWF": 0, "VND": 0, "VUV": 0, "XAF": 0, "XOF": 0, "XPF": 0, "BHD": 3, "JOD": 3, "KWD": 3, "OMR": 3, "TND": 3}

func units(cur string) float64 {
	n, ok := unitDigits[cur]
	if !ok {
		n = 2
	}
	return math.Pow10(n)
}

func (r *recipe) amount(v float64, cur string) string {
	if r.Small {
		return strconv.FormatInt(int64(math.Round(v*units(cur))), 10)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

var payHole = regexp.MustCompile(`\{\{\s*[a-z_]+\s*\}\}`)

// payBody fills the body. Fields without a value are left out, because many services refuse empty ones.
func payBody(t string, vals map[string]string) (body, mime string, err error) {
	if t = strings.TrimSpace(t); t == "" {
		return "", "", nil
	}
	if t[0] != '{' && t[0] != '[' {
		l := []string{}
		for _, p := range strings.Split(strings.ReplaceAll(t, "\n", ""), "&") {
			k, v, _ := strings.Cut(p, "=")
			if v = flow.Fill(v, vals); v != "" {
				l = append(l, url.QueryEscape(strings.TrimSpace(k))+"="+url.QueryEscape(v))
			}
		}
		return strings.Join(l, "&"), "application/x-www-form-urlencoded", nil
	}
	in := map[string]string{}
	for k, v := range vals {
		j, _ := json.Marshal(v)
		in[k] = string(j[1 : len(j)-1])
	}
	d := json.NewDecoder(strings.NewReader(flow.Fill(t, in)))
	d.UseNumber()
	var x any
	if d.Decode(&x) != nil {
		return "", "", errors.New("the request is not valid JSON")
	}
	b, err := json.Marshal(noEmpty(x))
	return string(b), "application/json", err
}

func noEmpty(x any) any {
	switch v := x.(type) {
	case map[string]any:
		for k, y := range v {
			if v[k] = noEmpty(y); v[k] == "" {
				delete(v, k)
			}
		}
	case []any:
		for i := range v {
			v[i] = noEmpty(v[i])
		}
	}
	return x
}

// notJSON: the request worked, but nothing that we can read came back.
type notJSON struct{ who string }

func (e *notJSON) Error() string { return e.who + " did not answer with JSON" }

func (s *Server) payCall(ctx context.Context, m *payMethod, method, u, body string, vals map[string]string) (any, error) {
	return s.askWeb(ctx, "the payment service", payKindOf(m.Kind).auth, m.Enc, method, u, body, vals)
}

// askWeb asks a service that a company described in the panel. auth is Bearer or Basic, or empty when the saved key is a list of headers.
func (s *Server) askWeb(ctx context.Context, who, auth, enc, method, u, body string, vals map[string]string) (any, error) {
	esc := map[string]string{}
	for k, v := range vals {
		esc[k] = strings.ReplaceAll(url.QueryEscape(v), "+", "%20")
	}
	b, mime, err := payBody(body, vals)
	if err != nil {
		return nil, err
	}
	h := []flow.Header{{Name: "Accept", Value: "application/json"}}
	if mime != "" {
		h = append(h, flow.Header{Name: "Content-Type", Value: mime})
	}
	cred := ""
	if enc != "" {
		if cred, err = s.Box.Open(enc); err != nil {
			return nil, errors.New("the key could not be read. Enter it again")
		}
	}
	if auth != "" {
		if auth == "Basic" {
			cred = base64.StdEncoding.EncodeToString([]byte(cred))
		}
		h = append(h, flow.Header{Name: "Authorization", Value: auth + " " + cred})
	} else {
		for _, l := range strings.Split(cred, "\n") {
			if k, v, ok := strings.Cut(l, ":"); ok {
				v = strings.TrimSpace(v)
				if p, ok := strings.CutPrefix(v, "Basic "); ok && strings.Contains(p, ":") { // user:password as it was given
					v = "Basic " + base64.StdEncoding.EncodeToString([]byte(p))
				}
				h = append(h, flow.Header{Name: strings.TrimSpace(k), Value: v})
			}
		}
	}
	c, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	code, reply, err := s.Out.Do(c, method, flow.Fill(u, esc), h, b)
	if err != nil {
		return nil, errors.New(who + " could not be reached")
	}
	d := json.NewDecoder(bytes.NewReader(reply))
	d.UseNumber()
	var x any
	bad := d.Decode(&x)
	if code < 200 || code > 299 {
		why := ""
		for _, p := range []string{"error.message", "error.description", "message", "error", "errors.0.message", "detail", "meta.message"} {
			if t := flow.Pick(x, p); t != "" && !strings.HasPrefix(t, "{") && !strings.HasPrefix(t, "[") {
				why = ": " + cutRunes(t, 250)
				break
			}
		}
		return nil, &webErr{code, who + " answered " + strconv.Itoa(code) + why}
	}
	if bad != nil {
		return nil, &notJSON{who}
	}
	return x, nil
}

type webErr struct {
	code int
	text string
}

func (e *webErr) Error() string { return e.text }

// makeLink asks the service for a link to pay.
func (s *Server) makeLink(ctx context.Context, m *payMethod, p *payment) (id, link string, err error) {
	r := m.recipe()
	vals := map[string]string{"amount": r.amount(p.Amount, p.Currency), "currency": p.Currency, "currency_small": strings.ToLower(p.Currency), "code": p.Code, "time": strconv.FormatInt(time.Now().UnixMilli()%1e10, 36), "about": first(p.About, "Payment to "+m.CompanyName), "name": p.Name, "phone": plus(p.Phone), "email": p.Email,
		"return_url": s.payURL(p) + "/back", "page_url": s.payURL(p), "hook_url": s.Cfg.PublicURL + "/pay-hook/" + m.Hook}
	x, err := s.payCall(ctx, m, r.Method, r.URL, r.Body, vals)
	if err == nil {
		id, link = flow.Pick(x, r.ID), flow.Pick(x, r.Link)
		if u, e := url.Parse(link); e != nil || u.Scheme != "https" && u.Scheme != "http" {
			err = errors.New("the answer of the payment service has no link at “" + r.Link + "”")
		} else if id == "" {
			err = errors.New("the answer of the payment service has no ID at “" + r.ID + "”")
		}
	}
	s.payNote(ctx, m, err)
	return
}

func asText(err error) string { return cutRunes(upper(strings.TrimRight(err.Error(), ". "))+".", 400) }

func (s *Server) payNote(ctx context.Context, m *payMethod, err error) {
	msg := ""
	if err != nil {
		msg = asText(err)
	}
	s.DB.Sys.Exec(ctx, "UPDATE pay_methods SET last_error=$2,last_at=now() WHERE id=$1", m.ID, msg)
	s.changed("pay_methods", m.Company)
}

// linkState asks for the state of a link: "", "paid" or "closed", and what was paid when the service says it.
func (s *Server) linkState(ctx context.Context, m *payMethod, ext, code, cur string) (state string, amount *float64, err error) {
	r := m.recipe()
	method := "GET"
	if r.CheckBody != "" {
		method = "POST"
	}
	x, err := s.payCall(ctx, m, method, r.CheckURL, r.CheckBody, map[string]string{"id": ext, "code": code})
	if err != nil {
		return
	}
	for _, p := range strings.Split(r.State, ",") {
		v := strings.TrimSpace(flow.Pick(x, strings.TrimSpace(p)))
		same := func(w string) bool { return v != "" && strings.EqualFold(v, strings.TrimSpace(w)) }
		if slices.ContainsFunc(r.Paid, same) {
			state = "paid"
			break
		}
		if slices.ContainsFunc(r.Closed, same) {
			state = "closed"
		}
	}
	if r.Amount != "" {
		if f, e := strconv.ParseFloat(flow.Pick(x, r.Amount), 64); e == nil {
			if r.Small {
				f /= units(cur)
			}
			amount = &f
		}
	}
	return
}

func payResources() {
	define(&Resource{Name: "pay_methods", Module: payMod, Label: "Ways to pay", One: "way to pay", Table: "pay_methods", View: "payments.view", Edit: "payments.edit", Order: "t.position,t.name", Empty: "Connect a payment service, or enter your bank account, and customers can pay from a link.",
		Extra: "t.last_error,t.last_at,t.hook,(t.credentials_enc<>'') AS ready,(SELECT count(*) FROM payments p WHERE p.method_id=t.id AND p.status='paid' AND p.paid_at>now()-interval '30 days') AS paid_30d",
		Fields: []Field{f("name", "Name", "text").R().L(), f("kind", "Kind", "text").R().O().L(), f("enabled", "On", "bool").D(true).L(), f("hint", "Words for the customer", "text"), f("credentials", "Key", "secret"), f("currencies", "Currencies", "tags").D([]string{}), f("details", "Account details", "long"),
			f("recipe", "Requests", "json").D(map[string]any{}), f("position", "Order", "int").D(0)},
		Before: func(h *hook) error {
			kind := h.str("kind")
			if h.New {
				k := payKindOf(kind)
				if k == nil {
					return badField("kind", "Choose how customers pay.")
				}
				if h.str("credentials") == "" && len(k.Fields) > 0 {
					return badField("credentials", "Enter the key from your account there.")
				}
			}
			if v, ok := h.Vals["credentials"].(string); ok && strings.ContainsAny(v, "\r") {
				h.Vals["credentials"] = strings.ReplaceAll(v, "\r", "")
			}
			if v, ok := h.Vals["currencies"].(string); ok {
				var l []string
				json.Unmarshal([]byte(v), &l)
				for i, c := range l {
					if l[i] = strings.ToUpper(strings.TrimSpace(c)); !regexp.MustCompile(`^[A-Z]{3}$`).MatchString(l[i]) {
						return badField("currencies", "Use the three letters, for example PKR.")
					}
				}
				b, _ := json.Marshal(l)
				h.Vals["currencies"] = string(b)
			}
			return nil
		},
		After: func(h *hook) error {
			var kind, details, rec string
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT kind,details,recipe::text FROM pay_methods WHERE id=$1", h.Row).Scan(&kind, &details, &rec); err != nil {
				return err
			}
			if kind == "transfer" && strings.TrimSpace(details) == "" {
				return badField("details", "Enter the account number that customers send the money to.")
			}
			if kind == "service" {
				var r recipe
				if json.Unmarshal([]byte(rec), &r) != nil {
					return badField("recipe", "The requests are not valid.")
				}
				return r.check()
			}
			return nil
		}})
	define(&Resource{Name: "payments", Module: payMod, Label: "Payments", One: "payment", Table: "payments", View: "payments.view", Edit: "payments.edit", NoCreate: true, NoDelete: true, Search: []string{"name", "phone", "about", "reference", "code"}, Order: "t.id DESC", Empty: "Payments that you ask customers for appear here.",
		Extra:  "t.code,t.order_id,t.reference,t.problem,t.paid_by,t.opened_at,t.expires_at,(SELECT coalesce(nullif(o.external_number,''),'C'||o.id) FROM chat_orders o WHERE o.id=t.order_id) AS number,(SELECT m.name FROM pay_methods m WHERE m.id=t.method_id) AS method,(SELECT u.name FROM users u WHERE u.id=t.user_id) AS by,(SELECT coalesce(g.media->>'file','') FROM messages g WHERE g.id=t.proof_id) AS proof_file,t.proof_id",
		Fields: []Field{f("name", "Customer", "text").RO().L(), f("phone", "Phone", "text").RO().L(), f("about", "For", "text").RO().L(), f("amount", "Amount", "num").RO().L(), f("currency", "Currency", "text").RO().L(), f("status", "State", "enum").E("open", "check", "paid", "expired", "cancelled", "returned").RO().L(), f("created_at", "Asked", "ts").RO().L(), f("paid_at", "Paid", "ts").RO().L(), f("conversation_id", "Chat", "int").RO(), f("contact_id", "Contact", "int").RO()}})
	r := resources["chat_services"]
	r.Fields = append(r.Fields, f("pay", "Payment link", "enum").E("no", "choice", "always").D("no"), f("pay_answers", "Answers that mean paying now", "tags").D([]string{}), f("pay_method_ids", "Ways to pay", "ints").D([]int{}), f("pay_part", "Part to pay (percent)", "int").D(100).B(1, 100), f("pay_fixed", "Fixed amount", "num").D(0).B(0, 1e11), f("pay_first", "Wait for the money", "bool").D(true),
		f("pay_minutes", "Time to pay (minutes)", "int").D(1440).B(0, 43200), f("pay_remind", "Remind after (minutes)", "int").D(0).B(0, 1380), f("pay_text", "Words with the link", "long"), f("paid_text", "Words after the payment", "long"))
	was := r.After
	r.After = func(h *hook) error {
		if err := was(h); err != nil {
			return err
		}
		var msg string
		err := h.Tx.QueryRow(h.R.Context(), `SELECT CASE WHEN pay='no' THEN '' WHEN NOT EXISTS(SELECT 1 FROM pay_methods m WHERE m.company_id=t.company_id AND m.enabled) THEN 'pay:Set up a way to pay first, under Payments.' WHEN pay='choice' AND cardinality(pay_answers)=0 THEN 'pay_answers:Write the answer that means paying now, for example Online.'
			WHEN pay='choice' AND NOT fields @> '[{"key":"payment"}]' THEN 'pay_answers:Ask the question “Payment” in this service, so that customers can choose.' WHEN kind<>'order' AND pay_fixed=0 THEN 'pay_fixed:Enter how much a customer pays.' WHEN pay_remind>0 AND pay_minutes>0 AND pay_remind>=pay_minutes THEN 'pay_remind:Remind before the time to pay is over.' ELSE '' END FROM chat_services t WHERE id=$1`, h.Row).Scan(&msg)
		if err == nil && msg != "" {
			k, t, _ := strings.Cut(msg, ":")
			return badField(k, t)
		}
		return err
	}
}

func (r *recipe) check() error {
	for _, x := range []struct{ field, v, name string }{{"url", r.URL, "address that makes the link"}, {"check_url", r.CheckURL, "address that tells the state"}} {
		u, err := url.Parse(payHole.ReplaceAllString(x.v, "x"))
		if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || strings.Contains(strings.SplitN(strings.SplitN(x.v, "://", 2)[1], "/", 2)[0], "{{") {
			return badField(x.field, "Enter the "+x.name+". It starts with https://, and the server name cannot be a value.")
		}
	}
	for _, x := range [][3]string{{"id_path", r.ID, "Say where the answer has the ID, for example data.id"}, {"link_path", r.Link, "Say where the answer has the link, for example data.url"}, {"state_path", r.State, "Say where the answer has the state, for example data.status"}, {"paid", strings.Join(r.Paid, ""), "Write the word that means paid, for example paid."}} {
		if strings.TrimSpace(x[1]) == "" {
			return badField(x[0], x[2])
		}
	}
	if r.Method != "" && r.Method != "POST" && r.Method != "GET" && r.Method != "PUT" {
		return badField("method", "Use POST, PUT or GET.")
	}
	for f, b := range map[string]string{"body": r.Body, "check_body": r.CheckBody} {
		if _, _, err := payBody(b, map[string]string{"amount": "1"}); err != nil {
			return badField(f, "This is not valid JSON. Put texts in quotes, for example \"{{currency}}\", and numbers without: {{amount}}.")
		}
	}
	return nil
}
