package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"io"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// ── API for customers' own systems ──

type apiKey struct {
	ID, Company, Client int64
	Name                string
	Scopes, modules     []string
}

// What each permission of a key needs. An empty module means that every company has it.
var scopeModule = map[string]string{"emails": "crm", "hours": "", "commissions": commMods, "help": helpMod, "files": "crm", "orders": "robocall", "calls": "calls", "dialer": "calls", "contacts": "crm|meta|outreach", "messages": chatMod, "posts": "meta", "payments": payMod, "parcels": "meta|crm|robocall", "outreach": smsMod, "tickets": "crm", "quotes": "crm", "documents": "crm", "faxes": faxMod, "video": videoMod, "products": "crm", "invoices": "crm", "knowledge": "ai", "data": "", "events": "", "records": "", "privacy": "", "articles": mktMod, "search": mktMod}

// v1 adds an address of the public API. One of the permissions in "a|b" is enough; an empty scope takes every key.
func (s *Server) v1(pattern, scope string, h func(r *http.Request, k *apiKey) (any, error)) {
	s.public(pattern, func(w http.ResponseWriter, r *http.Request) error {
		tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if tok == "" {
			tok = r.Header.Get("X-Api-Key")
		}
		k := &apiKey{}
		err := s.DB.Sys.QueryRow(r.Context(), "SELECT k.name,k.id,k.company_id,coalesce(k.client_id,0),k.scopes,c.modules FROM api_keys k JOIN companies c ON c.id=k.company_id AND c.status<>'suspended' AND NOT (c.status='trial' AND coalesce(c.trial_ends_at<now(),false)) WHERE k.key_hash=$1 AND k.revoked_at IS NULL", secure.SHA(tok)).Scan(&k.Name, &k.ID, &k.Company, &k.Client, &k.Scopes, &k.modules)
		if err != nil {
			if !s.limits.ok("badkey:"+s.ip(r), 30, time.Minute) {
				return &Err{429, "slow_down", "Too many requests. Wait a minute.", ""}
			}
			return &Err{401, "bad_key", "The API key is missing, wrong or revoked.", ""}
		}
		if scope != "" {
			has := slices.DeleteFunc(strings.Split(scope, "|"), func(x string) bool { return !slices.Contains(k.Scopes, x) || k.Client != 0 && x != "orders" })
			if len(has) == 0 {
				return &Err{403, "scope", "This API key does not have the “" + strings.ReplaceAll(scope, "|", "” or “") + "” permission.", ""}
			}
			if !slices.ContainsFunc(has, func(x string) bool { return allows(k.modules, scopeModule[x]) }) {
				return &Err{403, "module", "This feature is not part of the company's plan.", ""}
			}
		}
		if !s.limits.ok("key:"+itoa(k.ID), 600, time.Minute) {
			w.Header().Set("Retry-After", "60")
			return &Err{429, "slow_down", "Too many requests. At most 600 a minute.", ""}
		}
		s.DB.Sys.Exec(r.Context(), "UPDATE api_keys SET last_used_at=now() WHERE id=$1 AND (last_used_at IS NULL OR last_used_at<now()-interval '1 minute')", k.ID)
		idem := r.Header.Get("Idempotency-Key")
		if idem == "" || r.Method != http.MethodPost || strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
			v, err := h(r, k)
			if err != nil {
				return err
			}
			if f, ok := v.(fileReply); ok {
				f(w, r)
				return nil
			}
			if v == nil {
				v = M{"ok": true}
			}
			writeJSON(w, 200, v)
			return nil
		}
		return s.once(w, r, k, idem, h)
	})
}

// once answers a repeated request with the first answer, so that a retry never sends a message twice.
func (s *Server) once(w http.ResponseWriter, r *http.Request, k *apiKey, idem string, h func(r *http.Request, k *apiKey) (any, error)) error {
	if len(idem) > 200 {
		return bad("The Idempotency-Key is too long.")
	}
	b, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 2<<20))
	if err != nil {
		return &Err{413, "too_large", "The request is too large.", ""}
	}
	r.Body = io.NopCloser(bytes.NewReader(b))
	sum, ctx := secure.SHA(r.URL.Path+"\n"+string(b)), context.WithoutCancel(r.Context())
	t, err := s.DB.Sys.Exec(ctx, "INSERT INTO api_replies(key_id,idem,company_id,sum) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING", k.ID, idem, k.Company, sum)
	if err != nil {
		return err
	}
	if t.RowsAffected() == 0 {
		var same bool
		var old json.RawMessage
		if err = s.DB.Sys.QueryRow(ctx, "SELECT sum=$3,coalesce(reply,'null') FROM api_replies WHERE key_id=$1 AND idem=$2", k.ID, idem, sum).Scan(&same, &old); err != nil {
			return err
		}
		if !same {
			return &Err{422, "key_reused", "This Idempotency-Key was used for a different request.", ""}
		}
		if string(old) == "null" {
			return &Err{409, "in_progress", "The first request with this Idempotency-Key has no answer yet. Try again in a moment.", ""}
		}
		w.Header().Set("Idempotency-Replayed", "true")
		writeJSON(w, 200, old)
		return nil
	}
	v, err := h(r, k)
	if err != nil {
		s.DB.Sys.Exec(ctx, "DELETE FROM api_replies WHERE key_id=$1 AND idem=$2", k.ID, idem)
		return err
	}
	if v == nil {
		v = M{"ok": true}
	}
	reply, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err = s.DB.Sys.Exec(ctx, "UPDATE api_replies SET reply=$3 WHERE key_id=$1 AND idem=$2", k.ID, idem, reply); err != nil {
		return err
	}
	writeJSON(w, 200, json.RawMessage(reply))
	return nil
}

// OrderIn is an order from any source.
type OrderIn struct {
	ID          string         `json:"id"`
	Number      string         `json:"number"`
	Customer    string         `json:"customer_name"`
	Phone       string         `json:"phone"`
	Amount      float64        `json:"amount"`
	Currency    string         `json:"currency"`
	Items       []OrderItem    `json:"items"`
	Address     string         `json:"address"`
	City        string         `json:"city"`
	CallbackURL string         `json:"callback_url"`
	Template    int64          `json:"script_id"`
	Variables   map[string]any `json:"variables"`
	Email       string         `json:"email"`
	Coupons     []string       `json:"coupons"` // codes that the buyer used
}
type OrderItem struct {
	Name  string  `json:"name"`
	Qty   int     `json:"qty"`
	Price float64 `json:"price,omitempty"`
}

const orderCols = "SELECT id,external_id,number,customer_name,phone,amount,currency,status,attempts,decided_at,created_at,risk,address,address_ok,address_lacks,delivery,link FROM orders"

// intake stores an order once. Sending the same ID again changes nothing.
func (s *Server) intake(ctx context.Context, company, store, client int64, o OrderIn) (id int64, fresh bool, err error) {
	if o.ID == "" {
		return 0, false, badField("id", "Send the order ID of your shop as “id”.")
	}
	if len(o.ID) > 200 || len(o.Items) > 200 || len(o.Address) > 2000 || len(o.City) > 200 || len(o.Email) > 300 {
		return 0, false, bad("The order is too large.")
	}
	if o.CallbackURL != "" {
		if err = httpURL("callback_url", o.CallbackURL); err != nil {
			return
		}
	}
	phone := NormPhone(o.Phone, s.countryOf(ctx, company))
	if len(phone) < 7 || len(phone) > 15 {
		return 0, false, badField("phone", "The order has no valid phone number.")
	}
	if o.Number == "" {
		o.Number = o.ID
	}
	if o.Customer == "" {
		o.Customer = phone
	}
	items, _ := json.Marshal(o.Items)
	if o.Items == nil {
		items = []byte("[]")
	}
	vars, _ := json.Marshal(o.Variables)
	if o.Variables == nil {
		vars = []byte("{}")
	}
	var st, tp, cl any
	var v *verdict
	if client != 0 {
		cl = client
	}
	if store != 0 {
		st = store
	}
	if o.Template != 0 {
		tp = o.Template
	}
	err = s.DB.Tenant(ctx, company, func(tx pgx.Tx) error {
		if o.Template != 0 {
			var ok bool
			if tx.QueryRow(ctx, "SELECT true FROM robocall_templates WHERE id=$1", o.Template).Scan(&ok); !ok {
				return badField("script_id", "This call script does not exist.")
			}
		}
		if err := tx.QueryRow(ctx, "SELECT id FROM orders WHERE store_id IS NOT DISTINCT FROM $1 AND external_id=$2 AND client_id IS NOT DISTINCT FROM $3::bigint", st, o.ID, cl).Scan(&id); err == nil {
			return nil
		}
		var contact int64
		if tx.QueryRow(ctx, "SELECT id FROM contacts WHERE id=find_contact($1,$2,$3)", company, phone, o.Email).Scan(&contact) != nil {
			if err := tx.QueryRow(ctx, "INSERT INTO contacts(company_id,name,phone,phone_norm,email,address,source,status) VALUES($1,$2,$3,$3,$4,$5,'order','customer') RETURNING id", company, o.Customer, phone, o.Email, o.Address).Scan(&contact); err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, "UPDATE contacts SET phone='+'||$2,phone_norm=$2 WHERE id=$1 AND phone_norm=''", contact, phone); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `INSERT INTO orders(company_id,store_id,template_id,external_id,number,customer_name,phone,amount,currency,items,address,callback_url,variables,contact_id,client_id,city,email,link,next_attempt_at)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,now()+make_interval(mins=>coalesce((SELECT delay_minutes FROM robocall_templates t WHERE t.id=order_script($1,$3,$2,$15)),0)))
			ON CONFLICT DO NOTHING RETURNING id`, company, st, tp, o.ID, o.Number, o.Customer, phone, o.Amount, o.Currency, items, o.Address, o.CallbackURL, vars, contact, cl, o.City, o.Email, shortCode()+shortCode()).Scan(&id)
		if db.NotFound(err) { // the same order arrived twice at the same moment
			return tx.QueryRow(ctx, "SELECT id FROM orders WHERE store_id IS NOT DISTINCT FROM $1 AND external_id=$2 AND client_id IS NOT DISTINCT FROM $3::bigint", st, o.ID, cl).Scan(&id)
		}
		if fresh = err == nil; fresh {
			v, err = s.judge(ctx, tx, company, id)
		}
		return err
	})
	if fresh && err == nil {
		var who *int64
		if len(o.Coupons) > 0 && s.DB.Sys.QueryRow(ctx, "SELECT contact_id FROM orders WHERE id=$1", id).Scan(&who) == nil {
			s.couponUsed(ctx, company, o.Coupons, who, first(o.Number, o.ID), o.Amount, o.Currency)
		}
		s.Hub.ToPerm(company, "orders.view", "order", M{"id": id})
		go func() { defer safe.Catch(); s.judged(company, id, v) }()
	}
	return
}

// stopOrder ends calling for an order that was cancelled in the shop.
func (s *Server) stopOrder(ctx context.Context, company int64, store any, client int64, external string) (bool, error) {
	tag, err := s.DB.Sys.Exec(ctx, "UPDATE orders SET status='cancelled', decided_at=now(), decided_by='shop' WHERE company_id=$1 AND store_id IS NOT DISTINCT FROM $2::bigint AND external_id=$3 AND ($4::bigint=0 OR client_id=$4) AND status IN ('pending','no_answer','failed','review')", company, store, external, client)
	return err == nil && tag.RowsAffected() > 0, err
}

func (s *Server) publicRoutes() {
	s.v1("POST /v1/orders", "orders", func(r *http.Request, k *apiKey) (any, error) {
		var o OrderIn
		if err := body(r, &o); err != nil {
			return nil, err
		}
		if k.Client != 0 && o.Template != 0 {
			return nil, badField("script_id", "The script is chosen by your provider.")
		}
		id, fresh, err := s.intake(r.Context(), k.Company, 0, k.Client, o)
		if err != nil {
			return nil, err
		}
		one, err := db.One(r.Context(), s.DB.Sys, orderCols+" WHERE id=$1", id)
		return M{"order": one, "created": fresh}, err
	})
	s.v1("GET /v1/orders/{id}", "orders", func(r *http.Request, k *apiKey) (any, error) { // your own order ID
		one, err := db.One(r.Context(), s.DB.Sys, orderCols+" WHERE company_id=$1 AND external_id=$2 AND ($3::bigint=0 OR client_id=$3) ORDER BY client_id NULLS FIRST, store_id NULLS FIRST", k.Company, r.PathValue("id"), k.Client)
		return M{"order": one}, err
	})
	s.v1("POST /v1/orders/{id}/cancel", "orders", func(r *http.Request, k *apiKey) (any, error) {
		ok, err := s.stopOrder(r.Context(), k.Company, nil, k.Client, r.PathValue("id"))
		return M{"stopped": ok}, err
	})
	agent := func(ctx context.Context, company int64, email, ext string) (id int64, err error) {
		err = s.DB.Sys.QueryRow(ctx, "SELECT u.id FROM users u LEFT JOIN extensions x ON x.user_id=u.id WHERE u.company_id=$1 AND u.status='active' AND (($2<>'' AND lower(u.email)=lower($2)) OR ($3<>'' AND x.number=$3)) LIMIT 1", company, email, ext).Scan(&id)
		if err != nil {
			err = &Err{404, "no_agent", "No active agent has this email or extension.", "agent_email"}
		}
		return
	}
	s.v1("POST /v1/calls", "calls", func(r *http.Request, k *apiKey) (any, error) {
		var in struct {
			Agent_email, Extension, Number string
			Sure                           bool
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if !in.Sure {
			if err := s.wantsNoCalls(r.Context(), k.Company, in.Number); err != nil {
				return nil, err
			}
		}
		u, err := agent(r.Context(), k.Company, in.Agent_email, in.Extension)
		if err != nil {
			return nil, err
		}
		return nil, s.pbxErr(s.PBX.ClickToCall(r.Context(), k.Company, u, cleanNumber(in.Number), 0))
	})
	s.v1("GET /v1/calls/{id}", "calls", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		one, err := db.One(r.Context(), s.DB.Sys, "SELECT id,direction,from_number,to_number,status,result,started_at,connected_at,ended_at,wait_seconds,talk_seconds,(SELECT email FROM users u WHERE u.id=c.agent_id) AS agent_email,(SELECT name FROM dispositions d WHERE d.id=c.disposition_id) AS outcome,notes FROM calls c WHERE id=$1 AND company_id=$2", n, k.Company)
		return M{"call": one}, err
	})
	s.v1("POST /v1/calls/{id}/recording", "calls", s.v1Recording)
	s.v1("GET /v1/calls/{id}/text", "calls", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var ok bool
		if err = s.DB.Sys.QueryRow(r.Context(), "SELECT true FROM call_texts WHERE call_id=$1 AND company_id=$2 AND state='done'", n, k.Company).Scan(&ok); err != nil {
			return nil, err
		}
		t, err := s.textEvent(r.Context(), n)
		if err != nil {
			return nil, err
		}
		l, err := db.List(r.Context(), s.DB.Sys, "SELECT l.at,l.who,(SELECT u.email FROM users u WHERE u.id=l.user_id) AS agent_email,l.ms,l.body AS text FROM call_lines l WHERE l.call_id=$1 ORDER BY l.at,l.id LIMIT 3000", n)
		return M{"text": t, "lines": l}, err
	})
	s.v1("GET /v1/contacts", "contacts", func(r *http.Request, k *apiKey) (any, error) {
		q := r.URL.Query()
		var rows json.RawMessage
		err := s.DB.Tenant(r.Context(), k.Company, func(tx pgx.Tx) (err error) {
			rows, err = db.List(r.Context(), tx, "SELECT id,name,phone_norm AS phone,email,organization,city,status,source,tags,custom,created_at FROM contacts WHERE ($1='' OR phone_norm=$1 OR alt_norm=$1) AND ($2='' OR lower(email)=lower($2)) AND id>$3 ORDER BY id LIMIT 100", NormPhone(q.Get("phone"), s.countryOf(r.Context(), k.Company)), q.Get("email"), atoi(q.Get("after")))
			return
		})
		return M{"contacts": rows}, err
	})
	s.v1("POST /v1/contacts", "contacts", func(r *http.Request, k *apiKey) (any, error) {
		var in leadIn
		if err := body(r, &in); err != nil {
			return nil, err
		}
		id, fresh, err := s.lead(r.Context(), k.Company, "api", in)
		return M{"id": id, "created": fresh}, err
	})
	s.v1("POST /v1/dialer/token", "dialer", func(r *http.Request, k *apiKey) (any, error) {
		var in struct{ Agent_email, Extension string }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		u, err := agent(r.Context(), k.Company, in.Agent_email, in.Extension)
		if err != nil {
			return nil, err
		}
		t, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{Subject: itoa(u), Audience: jwt.ClaimStrings{"dialer"}, ID: itoa(k.ID), IssuedAt: jwt.NewNumericDate(time.Now()), ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}).SignedString(s.jwtKey)
		return M{"token": t, "expires_in": 3600}, err
	})

	// web forms: called by visitors' browsers
	cors := func(w http.ResponseWriter) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	}
	s.public("OPTIONS /v1/forms/{public}", func(w http.ResponseWriter, r *http.Request) error { cors(w); w.WriteHeader(204); return nil })
	s.public("GET /v1/forms/{public}", func(w http.ResponseWriter, r *http.Request) error {
		cors(w)
		one, err := db.One(r.Context(), s.DB.Sys, "SELECT f.name,f.fields,f.redirect_url,f.ask FROM web_forms f JOIN companies c ON c.id=f.company_id AND c.status<>'suspended' WHERE f.public_id=$1 AND f.enabled", r.PathValue("public"))
		if err == nil {
			writeJSON(w, 200, one)
		}
		return err
	})
	s.public("POST /v1/forms/{public}", s.formPost(cors))
	s.public("POST /hooks/store/{public}", s.storeHook)
}

func atoi(v string) int64 { n, _ := strconv.ParseInt(v, 10, 64); return n }

func (s *Server) formPost(cors func(http.ResponseWriter)) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		cors(w)
		if !s.limits.ok("form:"+s.ip(r), 10, time.Minute) {
			return &Err{429, "slow_down", "Too many entries. Try again in a minute.", ""}
		}
		vals := map[string]string{}
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			if err := body(r, &vals); err != nil {
				return err
			}
		} else {
			r.Body = http.MaxBytesReader(w, r.Body, 100<<10)
			if r.ParseForm() != nil {
				return bad("The form could not be read.")
			}
			for k := range r.PostForm {
				vals[k] = r.PostForm.Get(k)
			}
		}
		_, next, err := s.formEntry(r, r.PathValue("public"), vals, "api", nil)
		if err != nil {
			return err
		}
		if next != "" && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Redirect(w, r, next, http.StatusSeeOther)
			return nil
		}
		writeJSON(w, 200, M{"ok": true, "redirect_url": next})
		return nil
	}
}

// formEntry makes a contact from what somebody wrote into a form. more says where it came from.
func (s *Server) formEntry(r *http.Request, public string, vals map[string]string, source string, more M) (who int64, next string, err error) {
	ctx := r.Context()
	var form, company int64
	var owner, camp, topic *int64
	var name, ask string
	var ways []string
	var confirm bool
	var fields []string
	var tag string
	if err = s.DB.Sys.QueryRow(ctx, "SELECT f.id,f.company_id,f.owner_id,f.campaign_id,f.fields,f.tag,f.redirect_url,f.name,f.ask,f.ask_ways,f.topic_id,f.confirm FROM web_forms f JOIN companies c ON c.id=f.company_id AND c.status<>'suspended' WHERE f.public_id=$1 AND f.enabled", public).Scan(&form, &company, &owner, &camp, &fields, &tag, &next, &name, &ask, &ways, &topic, &confirm); err != nil {
		return 0, "", err
	}
	if vals["_website"] != "" || vals["website"] != "" && !slices.Contains(fields, "website") { // a hidden field that only robots fill in
		return 0, "", nil
	}
	in := leadIn{Custom: map[string]any{}, Owner: owner, Campaign: camp}
	for _, f := range fields {
		v := vals[f]
		if len(v) > 2000 {
			return 0, "", badField(f, "This is too long.")
		}
		switch f {
		case "name":
			in.Name = v
		case "phone":
			in.Phone = v
		case "email":
			if in.Email = strings.TrimSpace(v); in.Email != "" {
				if a, err := mail.ParseAddress(in.Email); err != nil || a.Address != in.Email || !strings.Contains(in.Email[strings.LastIndex(in.Email, "@"):], ".") {
					return 0, "", badField(f, "This is not an email address.")
				}
			}
		case "city":
			in.City = v
		case "organization":
			in.Organization = v
		default:
			if v != "" {
				in.Custom[f] = v
			}
		}
	}
	if tag != "" {
		in.Tags = []string{tag}
	}
	var fresh bool
	who, fresh, err = s.lead(ctx, company, source, in)
	if err != nil {
		return 0, "", err
	}
	s.visitorForm(ctx, company, who, vals["_visitor"])
	if err := s.formConsent(r, company, who, fresh, name, ask, ways, topic, confirm, vals["_offers"] != ""); err != nil {
		return 0, "", err
	}
	said := M{"contact_id": who, "name": in.Name, "phone": in.Phone, "email": in.Email, "form_id": form}
	for k, v := range more {
		if v != "" {
			said[k] = v
		}
	}
	s.DB.Sys.Exec(ctx, "INSERT INTO form_fills(company_id,contact_id,form_id,name) VALUES($1,$2,$3,$4)", company, who, form, name)
	s.Emit(company, "lead.received", said)
	s.DB.Sys.Exec(ctx, "UPDATE web_forms SET submissions=submissions+1 WHERE id=$1", form)
	return who, next, nil
}

type leadIn struct {
	Name         string         `json:"name"`
	Phone        string         `json:"phone"`
	Email        string         `json:"email"`
	Organization string         `json:"organization"`
	City         string         `json:"city"`
	Address      string         `json:"address"`
	Tags         []string       `json:"tags"`
	Custom       map[string]any `json:"custom"`
	Campaign     *int64         `json:"campaign_id"` // also call this person in a campaign
	Owner        *int64         `json:"-"`
}

// lead adds a contact, or completes the one with the same phone or email.
func (s *Server) lead(ctx context.Context, company int64, source string, in leadIn) (id int64, fresh bool, err error) {
	phone := NormPhone(in.Phone, s.countryOf(ctx, company))
	if in.Name == "" {
		in.Name = in.Phone + in.Email
	}
	if phone == "" && in.Email == "" {
		return 0, false, badField("phone", "A phone number or an email address is needed.")
	}
	if len(in.Name) > 300 || len(phone) > 20 || len(in.Email) > 300 || len(in.Tags) > 50 {
		return 0, false, bad("One of the values is too long.")
	}
	if in.Tags == nil {
		in.Tags = []string{}
	}
	if len(in.Custom) > 0 {
		own, err := s.customFields(ctx, s.DB.Sys, company)
		if err != nil {
			return 0, false, err
		}
		in.Custom = importCustom(own, "contacts", in.Custom)
	}
	cj, _ := json.Marshal(in.Custom)
	if in.Custom == nil {
		cj = []byte("{}")
	}
	err = s.DB.Tenant(ctx, company, func(tx pgx.Tx) error {
		e := tx.QueryRow(ctx, "SELECT id FROM contacts WHERE id=find_contact($1,$2,$3)", company, phone, in.Email).Scan(&id)
		if db.NotFound(e) {
			fresh = true
			e = tx.QueryRow(ctx, "INSERT INTO contacts(company_id,name,phone,phone_norm,email,organization,city,address,tags,custom,source,owner_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id", company, in.Name, in.Phone, phone, in.Email, in.Organization, in.City, in.Address, in.Tags, cj, source, in.Owner).Scan(&id)
		} else if e == nil {
			_, e = tx.Exec(ctx, "UPDATE contacts SET email=coalesce(nullif(email,''),$2),organization=coalesce(nullif(organization,''),$3),city=coalesce(nullif(city,''),$4),address=coalesce(nullif(address,''),$5),tags=ARRAY(SELECT DISTINCT unnest(tags||$6::text[])),custom=custom||$7,phone=CASE WHEN phone_norm='' THEN $8 ELSE phone END,phone_norm=CASE WHEN phone_norm='' THEN $9 ELSE phone_norm END,updated_at=now() WHERE id=$1", id, in.Email, in.Organization, in.City, in.Address, in.Tags, cj, in.Phone, phone)
		}
		if e == nil && in.Campaign != nil && phone == "" { // known by the address: we have their number already
			e = tx.QueryRow(ctx, "SELECT phone_norm FROM contacts WHERE id=$1", id).Scan(&phone)
		}
		if e == nil && in.Campaign != nil && phone != "" {
			_, e = tx.Exec(ctx, "INSERT INTO campaign_contacts(company_id,campaign_id,contact_id,name,phone,data) SELECT $1,id,$3,$4,$5,$6 FROM campaigns WHERE id=$2 ON CONFLICT DO NOTHING", company, *in.Campaign, id, in.Name, phone, cj)
		}
		return e
	})
	if fresh && err == nil {
		s.Emit(company, "contact.created", M{"id": id, "contact_id": id, "name": in.Name, "phone": phone, "source": source})
	}
	return
}

// ── shops ──

var hexSig = regexp.MustCompile(`^(sha256=)?([0-9a-f]{64})$`)

func (s *Server) storeHook(w http.ResponseWriter, r *http.Request) error {
	var id, company, client int64
	var platform, enc string
	var cod, enabled bool
	err := s.DB.Sys.QueryRow(r.Context(), "SELECT s.id,s.company_id,coalesce(s.client_id,0),s.platform,s.webhook_secret_enc,s.only_cod,s.enabled FROM stores s JOIN companies c ON c.id=s.company_id AND c.status<>'suspended' WHERE s.public_id=$1", r.PathValue("public")).Scan(&id, &company, &client, &platform, &enc, &cod, &enabled)
	if err != nil {
		return err
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 5<<20))
	if err != nil {
		return &Err{413, "too_large", "The request is too large.", ""}
	}
	ok := func(msg string) error { writeJSON(w, 200, M{"ok": true, "note": msg}); return nil }
	if platform == "woocommerce" && r.Header.Get("X-WC-Webhook-Topic") == "" && strings.HasPrefix(string(b), "webhook_id=") {
		return ok("ping") // WooCommerce sends this without a signature when the webhook is saved
	}
	if platform == "magento" || platform == "daraz" {
		return ok("we ask this shop ourselves")
	}
	secret, err := s.Box.Open(enc)
	if err != nil {
		return err
	}
	var good bool
	switch platform {
	case "shopify":
		good = secure.Equal(r.Header.Get("X-Shopify-Hmac-Sha256"), secure.HMACBase64(secret, b))
	case "woocommerce":
		good = secure.Equal(r.Header.Get("X-WC-Webhook-Signature"), secure.HMACBase64(secret, b))
	default:
		if m := hexSig.FindStringSubmatch(r.Header.Get("X-Signature")); m != nil {
			good = secure.Equal(m[2], secure.HMACHex(secret, b))
		}
	}
	if !good {
		return &Err{401, "bad_signature", "The signature does not match the webhook secret.", ""}
	}
	s.DB.Sys.Exec(r.Context(), "UPDATE stores SET last_event_at=now() WHERE id=$1", id)
	if !enabled {
		return ok("this store is switched off")
	}
	var o OrderIn
	var stop, isCOD bool
	switch platform {
	case "shopify":
		o, isCOD, err = shopifyOrder(b)
		topic := r.Header.Get("X-Shopify-Topic")
		stop = topic == "orders/cancelled"
		if topic != "" && topic != "orders/create" && !stop {
			return ok("ignored " + topic)
		}
	case "woocommerce":
		o, isCOD, stop, err = wooOrder(b)
		if t := r.Header.Get("X-WC-Webhook-Topic"); t != "order.created" && !stop {
			return ok("ignored " + t)
		}
	default:
		isCOD = true
		if err = json.Unmarshal(b, &o); err != nil {
			err = bad("The order is not valid JSON.")
		}
	}
	if err != nil {
		return err
	}
	if stop {
		_, err = s.stopOrder(r.Context(), company, id, 0, o.ID)
		if err != nil {
			return err
		}
		return ok("stopped")
	}
	if cod && !isCOD {
		return ok("already paid, no call needed")
	}
	var asked bool // an order from a chat that is confirmed by its own call
	if s.DB.Sys.QueryRow(r.Context(), "SELECT true FROM chat_orders o WHERE o.company_id=$1 AND o.created_at>now()-interval '2 days' AND (o.external_id=$2 OR position('chat, C'||o.id||'\"' in $3)>0 OR position('\"C'||o.id||'\"' in $3)>0) AND EXISTS (SELECT 1 FROM chat_services v WHERE v.id=o.service_id AND v.call_confirm) LIMIT 1", company, o.ID, string(b)).Scan(&asked); asked {
		return ok("this order from a chat has its own call")
	}
	n, _, err := s.intake(r.Context(), company, id, client, o)
	var e *Err
	if errors.As(err, &e) { // answering with an error would make the shop switch the webhook off
		slog.Warn("shop order skipped", "store", id, "why", e.Message)
		return ok(e.Message)
	}
	if err != nil {
		return err
	}
	writeJSON(w, 200, M{"ok": true, "id": n})
	return nil
}

func num(v string) float64 { f, _ := strconv.ParseFloat(v, 64); return f }

func first(v ...string) string {
	for _, x := range v {
		if strings.TrimSpace(x) != "" {
			return strings.TrimSpace(x)
		}
	}
	return ""
}

func shopifyOrder(b []byte) (o OrderIn, cod bool, err error) {
	type addr struct{ Name, Phone, Address1, Address2, City, Country string }
	var in struct {
		ID       json.Number `json:"id"`
		Name     string      `json:"name"`
		Email    string      `json:"email"`
		Phone    string      `json:"phone"`
		Total    string      `json:"total_price"`
		Currency string      `json:"currency"`
		Gateways []string    `json:"payment_gateway_names"`
		Paid     string      `json:"financial_status"`
		Customer struct {
			First string `json:"first_name"`
			Last  string `json:"last_name"`
			Phone string `json:"phone"`
		} `json:"customer"`
		Ship  addr `json:"shipping_address"`
		Bill  addr `json:"billing_address"`
		Lines []struct {
			Title string `json:"title"`
			Qty   int    `json:"quantity"`
			Price string `json:"price"`
		} `json:"line_items"`
		Codes []struct{ Code string } `json:"discount_codes"`
	}
	if json.Unmarshal(b, &in) != nil || in.ID == "" {
		return o, false, bad("This is not a Shopify order.")
	}
	o = OrderIn{ID: in.ID.String(), Number: strings.TrimPrefix(in.Name, "#"), Email: in.Email, Amount: num(in.Total), Currency: in.Currency,
		Phone: first(in.Ship.Phone, in.Phone, in.Customer.Phone, in.Bill.Phone), City: in.Ship.City, Customer: first(in.Ship.Name, in.Customer.First+" "+in.Customer.Last, in.Bill.Name),
		Address: strings.Join(slices.DeleteFunc([]string{in.Ship.Address1, in.Ship.Address2, in.Ship.City, in.Ship.Country}, func(v string) bool { return v == "" }), ", ")}
	for _, l := range in.Lines {
		o.Items = append(o.Items, OrderItem{l.Title, l.Qty, num(l.Price)})
	}
	for _, d := range in.Codes {
		o.Coupons = append(o.Coupons, d.Code)
	}
	for _, g := range in.Gateways {
		g = strings.ToLower(g)
		cod = cod || strings.Contains(g, "cash on delivery") || strings.Contains(g, "cod")
	}
	if len(in.Gateways) == 0 && in.Paid == "pending" {
		cod = true
	}
	return
}

func wooOrder(b []byte) (o OrderIn, cod, stop bool, err error) {
	type addr struct{ First_name, Last_name, Phone, Email, Address_1, Address_2, City, Country string }
	var in struct {
		ID       json.Number `json:"id"`
		Number   string      `json:"number"`
		Status   string      `json:"status"`
		Total    string      `json:"total"`
		Currency string      `json:"currency"`
		Method   string      `json:"payment_method"`
		Bill     addr        `json:"billing"`
		Ship     addr        `json:"shipping"`
		Lines    []struct {
			Name  string `json:"name"`
			Qty   int    `json:"quantity"`
			Total string `json:"total"`
		} `json:"line_items"`
		Coupons []struct{ Code string } `json:"coupon_lines"`
	}
	if json.Unmarshal(b, &in) != nil || in.ID == "" {
		return o, false, false, bad("This is not a WooCommerce order.")
	}
	a := in.Ship
	if a.Address_1 == "" {
		a = in.Bill
	}
	o = OrderIn{ID: in.ID.String(), Number: in.Number, Email: in.Bill.Email, Amount: num(in.Total), Currency: in.Currency, City: a.City, Phone: first(in.Bill.Phone, in.Ship.Phone), Customer: first(in.Bill.First_name + " " + in.Bill.Last_name),
		Address: strings.Join(slices.DeleteFunc([]string{a.Address_1, a.Address_2, a.City, a.Country}, func(v string) bool { return v == "" }), ", ")}
	for _, d := range in.Coupons {
		o.Coupons = append(o.Coupons, d.Code)
	}
	for _, l := range in.Lines {
		o.Items = append(o.Items, OrderItem{l.Name, l.Qty, num(l.Total) / float64(max(l.Qty, 1))})
	}
	return o, in.Method == "cod", in.Status == "cancelled", nil
}

// orderDone runs after an order got a result: webhooks, the shop, and WhatsApp when nobody answered.
func (s *Server) orderDone(order int64, by string) {
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Minute)
	defer stop()
	var o struct {
		company, store, contact, tpl, client                                        int64
		ext, number, name, phone, currency, status, callback, platform, base, creds string
		amount                                                                      float64
		back, asked                                                                 bool
		kind                                                                        string
	}
	err := s.DB.Sys.QueryRow(ctx, `SELECT o.company_id,coalesce(o.store_id,0),coalesce(o.contact_id,0),coalesce((SELECT wa_template_id FROM robocall_templates t WHERE t.id=order_script(o.company_id,o.template_id,o.store_id,o.client_id)),0),coalesce(o.client_id,0),
		o.external_id,o.number,o.customer_name,o.phone,o.currency,o.status,o.callback_url,coalesce(s.platform,''),coalesce(s.base_url,''),coalesce(s.credentials_enc,''),o.amount::float8,coalesce(s.write_back,false),o.asked_at IS NOT NULL,o.kind FROM orders o LEFT JOIN stores s ON s.id=o.store_id WHERE o.id=$1`, order).
		Scan(&o.company, &o.store, &o.contact, &o.tpl, &o.client, &o.ext, &o.number, &o.name, &o.phone, &o.currency, &o.status, &o.callback, &o.platform, &o.base, &o.creds, &o.amount, &o.back, &o.asked, &o.kind)
	if err != nil {
		slog.Error("order result", "err", err)
		return
	}
	s.Hub.ToPerm(o.company, "orders.view", "order", M{"id": order, "status": o.status})
	if strings.HasPrefix(o.ext, "chat-") {
		s.called(ctx, order, o.status)
	}
	if o.status == "pending" || o.status == "calling" {
		return
	}
	s.DB.Sys.Exec(ctx, "UPDATE orders SET decided_by=$2 WHERE id=$1 AND decided_by=''", order, by)
	if o.kind == "undelivered" {
		s.againDone(ctx, order, by)
		return
	}
	if o.status == "review" {
		s.Hub.ToPerm(o.company, "orders.edit", "notice", M{"text": "Order " + o.number + " of " + o.name + " waits for your decision.", "link": "/orders?open=" + itoa(order)})
	}
	data := M{"id": o.ext, "order_id": order, "number": o.number, "customer_name": o.name, "phone": o.phone, "amount": o.amount, "currency": o.currency, "status": o.status, "by": by, "contact_id": o.contact, "client_id": o.client}
	s.Emit(o.company, "order."+o.status, data)
	if o.callback != "" {
		b, _ := json.Marshal(data)
		s.DB.Sys.Exec(ctx, "INSERT INTO webhook_deliveries(company_id,url,event,payload) VALUES($1,$2,$3,$4)", o.company, o.callback, "order."+o.status, b)
		s.wakeWorker()
	}
	if o.back && o.creds != "" && o.base != "" {
		cred, err := s.Box.Open(o.creds)
		if err == nil {
			switch o.platform {
			case "shopify":
				err = s.shopifyBack(ctx, o.base, cred, o.ext, o.status)
			case "woocommerce":
				err = s.wooBack(ctx, o.base, cred, o.ext, o.status)
			case "magento", "daraz":
				var x *shop
				if x, err = s.storeOf(ctx, o.store); err == nil {
					err = s.link(x).(interface {
						back(ctx context.Context, ext, status string) error
					}).back(ctx, o.ext, o.status)
				}
			}
		}
		if err != nil {
			slog.Warn("shop write-back", "order", order, "err", err)
			s.Hub.ToPerm(o.company, "orders.edit", "notice", M{"text": "Order " + o.number + " could not be updated in the shop: " + err.Error(), "kind": "error"})
		}
	}
	if o.status == "no_answer" {
		var x orderShort
		if s.shortOrder(ctx, order, &x) != nil {
			return
		}
		if o.tpl != 0 && !o.asked {
			if err := s.sendOrderTemplate(ctx, o.company, o.tpl, order, o.phone, s.orderVars(&x)); err != nil {
				slog.Warn("WhatsApp after no answer", "order", order, "err", err)
			}
		}
		if u, err := s.orderSetup(ctx, o.company); err == nil && u.Page && u.PageEmail && x.Email != "" {
			if err = s.orderMail(ctx, &x); err != nil {
				slog.Info("email after no answer", "order", order, "err", err)
			}
		}
	}
}

// againDone reports what a buyer said about a parcel that could not be handed over.
func (s *Server) againDone(ctx context.Context, order int64, by string) {
	var o orderShort
	if s.shortOrder(ctx, order, &o) != nil {
		return
	}
	if by != "rule" || o.Status == "review" {
		s.caseCalled(ctx, &o)
	}
	if o.Parent != nil {
		s.againTold(ctx, *o.Parent, o.Status, by, o.Address)
	}
}

// againTold brings the answer about a parcel to its order, to the shop and to the team.
func (s *Server) againTold(ctx context.Context, order int64, status, by, address string) {
	word := map[string]string{"confirmed": "wants the parcel again", "cancelled": "does not want the parcel", "no_answer": "did not answer the call about the parcel", "change_requested": "wants something changed before the parcel comes again", "agent": "wants to talk to somebody about the parcel", "review": "could not get the parcel. Decide what happens", "failed": "could not be called about the parcel"}[status]
	if word == "" {
		return
	}
	var ext, callback string
	if s.DB.Sys.QueryRow(ctx, "UPDATE orders SET note=trim(both E'\n' from note||E'\n'||$2),address=CASE WHEN $3<>'' THEN $3 ELSE address END WHERE id=$1 RETURNING external_id,callback_url", order, "The buyer "+word+".", address).Scan(&ext, &callback) != nil {
		return
	}
	var o orderShort
	if s.shortOrder(ctx, order, &o) != nil {
		return
	}
	event := map[string]string{"confirmed": "order.redeliver", "cancelled": "order.refused"}[status]
	s.Hub.ToPerm(o.Company, "orders.edit", "notice", M{"text": o.Name + " " + word + " (order " + o.Number + ")."})
	if event == "" {
		return
	}
	data := M{"id": ext, "order_id": order, "number": o.Number, "customer_name": o.Name, "phone": o.Phone, "address": o.Address, "city": o.City, "status": status, "by": by, "client_id": o.Client, "contact_id": deref(o.Contact)}
	s.Emit(o.Company, event, data)
	if callback != "" {
		b, _ := json.Marshal(data)
		s.DB.Sys.Exec(ctx, "INSERT INTO webhook_deliveries(company_id,url,event,payload) VALUES($1,$2,$3,$4)", o.Company, callback, event, b)
		s.wakeWorker()
	}
}

const shopifyVersion = "2026-10" // until October 2027, then Shopify answers with its oldest supported version

func (s *Server) shopifyBack(ctx context.Context, base, token, ext, status string) error {
	if !regexp.MustCompile(`^[0-9]+$`).MatchString(ext) {
		return errors.New("the order ID is not from Shopify")
	}
	token, err := s.shopifyToken(ctx, base, token)
	if err != nil {
		return err
	}
	call := func(q string, vars M) error {
		_, err := s.shopifyAsk(ctx, base, token, q, vars)
		return err
	}
	gid := "gid://shopify/Order/" + ext
	if err := call("mutation($id:ID!,$tags:[String!]!){tagsAdd(id:$id,tags:$tags){userErrors{message}}}", M{"id": gid, "tags": []string{"call-" + strings.ReplaceAll(status, "_", "-")}}); err != nil {
		return err
	}
	if status == "cancelled" {
		return call(`mutation($id:ID!){orderCancel(orderId:$id,reason:CUSTOMER,restock:true,notifyCustomer:false,staffNote:"Cancelled by the customer on the confirmation call"){orderCancelUserErrors{message}}}`, M{"id": gid})
	}
	return nil
}

// shopifyAsk sends one request to the API of Shopify. What Shopify calls a user error is an error here.
func (s *Server) shopifyAsk(ctx context.Context, base, token, q string, vars M) (map[string]any, error) {
	b, _ := json.Marshal(M{"query": q, "variables": vars})
	code, reply, err := s.Out.Do(ctx, "POST", strings.TrimRight(base, "/")+"/admin/api/"+shopifyVersion+"/graphql.json", []flow.Header{{Name: "X-Shopify-Access-Token", Value: token}}, string(b))
	if err != nil {
		return nil, err
	}
	var out struct {
		Errors any            `json:"errors"`
		Data   map[string]any `json:"data"`
	}
	json.Unmarshal(reply, &out)
	if l, ok := out.Errors.([]any); ok && len(l) > 0 {
		if m, ok := dig(l[0], "message").(string); ok {
			return nil, errors.New("Shopify: " + cutRunes(m, 200))
		}
	}
	if code != 200 || out.Errors != nil {
		return nil, fmt.Errorf("Shopify answered %d", code)
	}
	for _, d := range out.Data {
		for _, k := range []string{"userErrors", "orderCancelUserErrors"} {
			if l, ok := dig(d, k).([]any); ok && len(l) > 0 {
				m, _ := dig(l[0], "message").(string)
				return nil, errors.New(first(m, "Shopify refused the change"))
			}
		}
	}
	return out.Data, nil
}

// wooPut changes an order of WooCommerce.
func (s *Server) wooPut(ctx context.Context, base, cred, ext string, v M) error {
	b, _ := json.Marshal(v)
	code, _, err := s.Out.Do(ctx, "PUT", strings.TrimRight(base, "/")+"/wp-json/wc/v3/orders/"+url.PathEscape(ext), []flow.Header{{Name: "Authorization", Value: "Basic " + base64.StdEncoding.EncodeToString([]byte(cred))}}, string(b))
	if err == nil && code/100 != 2 {
		err = fmt.Errorf("WooCommerce answered %d", code)
	}
	return err
}

func (s *Server) wooBack(ctx context.Context, base, cred, ext, status string) error {
	auth := []flow.Header{{Name: "Authorization", Value: "Basic " + base64.StdEncoding.EncodeToString([]byte(cred))}}
	root := strings.TrimRight(base, "/") + "/wp-json/wc/v3/orders/" + url.PathEscape(ext)
	call := func(method, u string, v M) error {
		b, _ := json.Marshal(v)
		code, _, err := s.Out.Do(ctx, method, u, auth, string(b))
		if err == nil && code/100 != 2 {
			err = fmt.Errorf("WooCommerce answered %d", code)
		}
		return err
	}
	if st := map[string]string{"confirmed": "processing", "cancelled": "cancelled", "no_answer": "on-hold", "change_requested": "on-hold"}[status]; st != "" {
		if err := call("PUT", root, M{"status": st}); err != nil {
			return err
		}
	}
	return call("POST", root+"/notes", M{"note": "Confirmation call: " + strings.ReplaceAll(status, "_", " ")})
}

// orderTest adds a sample order, so people can hear their script on their own phone.
func (s *Server) orderTest(r *http.Request, id *Ident) (any, error) {
	var in OrderIn
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.ID, in.Number, in.CallbackURL = "test-"+secure.Token(6), first(in.Number, "1042"), ""
	if in.Customer == "" {
		in.Customer = id.Name
	}
	if in.Items == nil {
		in.Items = []OrderItem{{"Blue shirt", 2, 0}, {"Leather belt", 1, 0}}
	}
	if in.Amount == 0 {
		in.Amount, in.Currency = 4500, "PKR"
	}
	n, _, err := s.intake(r.Context(), id.Company, 0, 0, in)
	return M{"id": n}, err
}

func (s *Server) orderRetry(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return nil, s.tenant(r, id, func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), "UPDATE orders SET status='pending', attempts=0, next_attempt_at=now(), decided_at=NULL, decided_by='', hold='' WHERE id=$1 AND status<>'calling'", n)
		if err == nil && tag.RowsAffected() == 0 {
			err = conflict("This order is being called right now.")
		}
		return err
	})
}

// ── numbers on shared trunks, given out by the platform ──

func (s *Server) platformNumbers(r *http.Request, _ *Ident) (any, error) {
	return db.List(r.Context(), s.DB.Sys, "SELECT n.id,n.number,n.label,n.trunk_id,t.name AS trunk,n.company_id,c.name AS company,n.dest_type,n.group_id,g.name AS group_name,g.for_sale,g.currency,n.own_rent::float8 AS own_rent,g.rent::float8 AS rent,n.taken_on,n.paid_to,n.ends_on,CASE WHEN n.rest_until>platform_day() THEN n.rest_until END AS rest_until,EXISTS (SELECT 1 FROM num_orders o WHERE o.number_id=n.id AND o.state='asked') AS asked,t.company_id IS NOT NULL AS theirs FROM numbers n LEFT JOIN num_groups g ON g.id=n.group_id LEFT JOIN trunks t ON t.id=n.trunk_id LEFT JOIN companies c ON c.id=n.company_id ORDER BY n.number LIMIT 50000")
}

func (s *Server) platformNumberSave(r *http.Request, id *Ident) (any, error) {
	var in struct {
		ID      int64  `json:"id"`
		Number  string `json:"number"`
		Trunk   int64  `json:"trunk_id"`
		Company *int64 `json:"company_id"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.Number = digitsOnly.ReplaceAllString(in.Number, "")
	if len(in.Number) < 3 || len(in.Number) > 15 {
		return nil, badField("number", "Enter 3 to 15 digits.")
	}
	var err error
	if in.ID == 0 {
		err = s.DB.Sys.QueryRow(r.Context(), "INSERT INTO numbers(number,trunk_id,company_id) VALUES($1,$2,$3) RETURNING id", in.Number, in.Trunk, in.Company).Scan(&in.ID)
	} else {
		_, err = s.DB.Sys.Exec(r.Context(), "UPDATE numbers SET number=$2,trunk_id=$3,dest_type=CASE WHEN company_id IS DISTINCT FROM $4 THEN '' ELSE dest_type END,dest_id=CASE WHEN company_id IS DISTINCT FROM $4 THEN NULL ELSE dest_id END,company_id=$4 WHERE id=$1", in.ID, in.Number, in.Trunk, in.Company)
	}
	if err == nil {
		s.audit(r, id, "assigned", "numbers", in.ID, M{"number": in.Number, "company": in.Company})
	}
	return M{"id": in.ID}, err
}

func (s *Server) platformNumberDelete(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	_, err = s.DB.Sys.Exec(r.Context(), "DELETE FROM numbers WHERE id=$1", n)
	s.audit(r, id, "deleted", "numbers", n, nil)
	return nil, err
}
