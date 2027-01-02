package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/jackc/pgx/v5"
)

// SMS. A service is described in the panel by the request that sends a text and by the names in its messages to us, so every service
// with an API works without new code. The platform can offer a service of its own to all companies, for a price.

type smsRecipe struct {
	Method    string   `json:"method,omitempty"`
	URL       string   `json:"url,omitempty"`
	Body      string   `json:"body,omitempty"`
	ID        string   `json:"id_path,omitempty"`    // where the answer has the number of the text
	State     string   `json:"state_path,omitempty"` // and where it says whether it was taken, when it answers with "all right" to everything
	Good      []string `json:"good,omitempty"`
	HookID    string   `json:"hook_id_path,omitempty"` // reports about texts that were sent
	HookState string   `json:"hook_state_path,omitempty"`
	Delivered []string `json:"delivered,omitempty"`
	Failed    []string `json:"failed,omitempty"`
	Read      []string `json:"read,omitempty"`      // only RCS knows this
	From      string   `json:"from_path,omitempty"` // texts of customers
	Text      string   `json:"text_path,omitempty"`
	In        string   `json:"in_path,omitempty"` // where a message says that it comes from a customer, for services that send everything alike
	InIs      string   `json:"in_is,omitempty"`
	Bare      bool     `json:"bare,omitempty"` // numbers without +
}

func (r *smsRecipe) check() error {
	u, err := url.Parse(payHole.ReplaceAllString(r.URL, "x"))
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || strings.Contains(strings.SplitN(strings.SplitN(r.URL, "://", 2)[1], "/", 2)[0], "{{") {
		return badField("url", "Enter the address of the request. It starts with https://, and the server name cannot be a value.")
	}
	for _, k := range []string{"{{to}}", "{{text}}"} {
		if !strings.Contains(r.URL+r.Body, k) {
			return badField("body", "Put "+k+" into the address or into what is sent.")
		}
	}
	if !slices.Contains([]string{"", "GET", "POST", "PUT"}, r.Method) {
		return badField("method", "Use GET, POST or PUT.")
	}
	if _, _, err := payBody(r.Body, map[string]string{"to": "1", "text": "x"}); err != nil {
		return badField("body", "This is not valid JSON.")
	}
	return nil
}

const smsMod = "outreach"

func smsResources() {
	fields := []Field{f("name", "Name", "text").R().L(), f("enabled", "On", "bool").D(true).L(), f("main", "Main service", "bool").D(false).L(), f("sender", "Sender", "text").L(), f("credentials", "Key", "secret"), f("recipe", "Request", "json").D(map[string]any{}), f("per_minute", "Texts in a minute", "int").D(120).B(1, 6000)}
	const more = "t.last_error,t.last_at,t.hook,(t.credentials_enc<>'') AS ready,(SELECT count(*) FROM sms m WHERE m.service_id=t.id AND m.direction='out' AND m.created_at>now()-interval '30 days') AS sent_30d"
	check := func(h *hook) error {
		var b []byte
		var on bool
		if err := h.Tx.QueryRow(h.R.Context(), "SELECT recipe,enabled FROM sms_services WHERE id=$1", h.Row).Scan(&b, &on); err != nil {
			return err
		}
		var r smsRecipe
		if json.Unmarshal(b, &r) != nil {
			return badField("recipe", "The request is not valid.")
		}
		return r.check()
	}
	define(&Resource{Name: "sms_services", Module: smsMod, Label: "SMS services", One: "SMS service", Table: "sms_services", View: "outreach.edit", Edit: "outreach.edit", Order: "t.main DESC,t.name", Empty: "Connect the service that sends your texts.", Extra: more, Fields: fields,
		Before: func(h *hook) error {
			if h.str("main") == "true" {
				_, err := h.Tx.Exec(h.R.Context(), "UPDATE sms_services SET main=false WHERE main AND company_id=$1 AND id<>$2", h.ID.Company, h.Row)
				return err
			}
			return nil
		}, After: check})
	define(&Resource{Name: "platform_sms_services", Platform: true, Label: "SMS services", One: "SMS service", Table: "sms_services", Where: "t.company_id IS NULL", Order: "t.main DESC,t.name", Empty: "Connect a service here, and every company can send texts without an own one. Each text is paid from its balance.", Extra: more,
		Fields: append(slices.Clone(fields), f("cost", "What one part costs you", "num").D(0).B(0, 1000).L(), f("price", "What companies pay", "num").D(0).B(0, 1000).L()), After: check})
	define(&Resource{Name: "sms", Module: smsMod, Label: "SMS messages", One: "text", Table: "sms", View: "outreach.view", Edit: "outreach.edit", NoCreate: true, NoDelete: true, Search: []string{"phone", "text"}, Order: "t.id DESC", Empty: "Texts that you send and get are here.",
		Extra: "t.source,t.parts,t.price::float8 AS price,(SELECT name FROM users u WHERE u.id=t.user_id) AS by",
		Fields: []Field{f("created_at", "Time", "ts").RO().L(), f("direction", "Direction", "enum").E("out", "in").RO().L(), f("contact_id", "Contact", "ref").To("contacts").RO().L(), f("phone", "Phone", "phone").RO().L(), f("text", "Text", "long").RO().L(), f("way", "Went as", "enum").E("sms", "rcs").RO().L(), f("status", "Status", "enum").E("pending", "sent", "delivered", "failed", "received").RO().L(),
			f("service_id", "Service", "ref").To("sms_services").RO(), f("error", "Problem", "text").RO().L(), f("delivered_at", "Delivered", "ts").RO(), f("read_at", "Read", "ts").RO(), f("fell", "Why as SMS", "text").RO()}})
	rcsResources()
}

// ── sending ──

type outSMS struct {
	Company               int64
	Phone, Text, Source   string
	Contact, User, Person int64
	Service               int64
	Marketing             bool // advertising stops when a customer said no
	Rich                  M    // the message for phones with RCS, in the format of Google
}

var errNoSMS = errors.New("no SMS service is set up")

// smsFrom finds the service of a company: the chosen one, its main one, any own one, else that of the platform.
func (s *Server) smsFrom(ctx context.Context, company, wish int64) (id int64, err error) {
	err = s.DB.Sys.QueryRow(ctx, "SELECT id FROM sms_services WHERE enabled AND (company_id=$1 OR company_id IS NULL) ORDER BY id=$2 AND company_id IS NOT NULL DESC,company_id IS NULL,main DESC,id LIMIT 1", company, wish).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errNoSMS
	}
	return
}

const gsm7 = "@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞÆæßÉ !\"#¤%&'()*+,-./0123456789:;<=>?¡ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§¿abcdefghijklmnopqrstuvwxyzäöñüà"

// smsParts counts the parts that a text costs. One sign outside the simple alphabet makes all parts shorter.
func smsParts(t string) int {
	n, wide := 0, false
	for _, c := range t {
		switch {
		case strings.ContainsRune(gsm7, c):
			n++
		case strings.ContainsRune("^{}\\[~]|€\f", c):
			n += 2
		default:
			wide = true
		}
	}
	one, many := 160, 153
	if wide {
		n = 0
		for _, c := range t {
			if n++; c > 0xffff {
				n++
			}
		}
		one, many = 70, 67
	}
	if n <= one {
		return 1
	}
	return (n + many - 1) / many
}

func (s *Server) sendSMS(ctx context.Context, m outSMS) (id int64, err error) {
	m.Text = strings.TrimSpace(strings.ReplaceAll(m.Text, "\x00", ""))
	if m.Text == "" || utf8.RuneCountInString(m.Text) > 1530 {
		return 0, badField("text", "Write a text of at most 1530 characters.")
	}
	phone := NormPhone(m.Phone, s.countryOf(ctx, m.Company))
	if len(phone) < 7 || len(phone) > 15 {
		return 0, badField("phone", "This is not a phone number.")
	}
	var on, off bool
	if err = s.DB.Sys.QueryRow(ctx, "SELECT 'outreach'=ANY(modules),EXISTS(SELECT 1 FROM contacts WHERE company_id=$1 AND (phone_norm=$2 OR alt_norm=$2) AND sms_off_at IS NOT NULL) FROM companies WHERE id=$1 AND status<>'suspended'", m.Company, phone).Scan(&on, &off); err != nil {
		return 0, err
	}
	if !on {
		return 0, fmt.Errorf("%w: SMS is not part of the plan", errNoSMS)
	}
	if off && m.User != 0 && m.Source != "inbox" { // somebody typed it: the same rule as in the Inbox
		return 0, conflict("This person wrote STOP, so they get no more texts from you.")
	}
	if off && m.Marketing {
		return 0, errors.New("this contact does not want texts")
	}
	rcs := s.rcsFor(ctx, m.Company, len(m.Rich) > 0)
	if m.Service, err = s.smsFrom(ctx, m.Company, m.Service); err != nil && (rcs == 0 || !errors.Is(err, errNoSMS)) {
		return 0, err
	}
	var rich any
	if rcs != 0 && len(m.Rich) > 0 {
		rich = mustJSON(m.Rich)
	}
	err = s.DB.Sys.QueryRow(ctx, `INSERT INTO sms(company_id,service_id,phone,sender,text,parts,source,contact_id,user_id,person_id,way,rcs_id,rich) SELECT $1,nullif($2::bigint,0),$3,coalesce((SELECT sender FROM sms_services WHERE id=$2),''),$4,$5,$6,coalesce(nullif($7::bigint,0),find_contact($1,$3)),nullif($8::bigint,0),nullif($9::bigint,0),CASE WHEN $10::bigint=0 THEN 'sms' ELSE 'rcs' END,nullif($10::bigint,0),$11::text::jsonb RETURNING id`,
		m.Company, m.Service, phone, m.Text, smsParts(m.Text), first(m.Source, "person"), m.Contact, m.User, m.Person, rcs, rich).Scan(&id)
	if err == nil {
		select {
		case s.smsWake <- struct{}{}:
		default:
		}
	}
	return
}

type waitingSMS struct {
	ID, Company, Service int64
	Phone, Sender, Text  string
	Parts, Tries         int
}

func (s *Server) smsTick(ctx context.Context) {
	s.rcsTick(ctx)
	rows, err := s.DB.Sys.Query(ctx, `SELECT v.id,greatest(0,v.per_minute-(SELECT count(*) FROM sms m WHERE m.service_id=v.id AND m.way='sms' AND m.sent_at>now()-interval '1 minute'))::int FROM sms_services v WHERE EXISTS (SELECT 1 FROM sms m WHERE m.service_id=v.id AND m.way='sms' AND m.status='pending' AND m.next_at<=now())`)
	if err != nil {
		slog.Error("sms", "err", err)
		return
	}
	type room struct {
		ID   int64
		Left int
	}
	services, err := pgx.CollectRows(rows, pgx.RowToStructByPos[room])
	if err != nil {
		slog.Error("sms", "err", err)
		return
	}
	var wg sync.WaitGroup
	for _, v := range services {
		wg.Go(func() { defer safe.Catch(); s.smsOut(ctx, v.ID, min(v.Left, 60)) })
	}
	wg.Wait()
}

func (s *Server) smsOut(ctx context.Context, service int64, n int) {
	rows, err := s.DB.Sys.Query(ctx, `UPDATE sms SET tries=tries+1,next_at=now()+interval '5 minutes' WHERE id = ANY(ARRAY(SELECT m.id FROM sms m JOIN companies c ON c.id=m.company_id AND c.status<>'suspended' WHERE m.service_id=$1 AND m.way='sms' AND m.status='pending' AND m.next_at<=now() ORDER BY m.id LIMIT $2 FOR UPDATE OF m SKIP LOCKED)) RETURNING id,company_id,service_id,phone,sender,text,parts,tries`, service, n)
	if err != nil {
		slog.Error("sms", "err", err)
		return
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[waitingSMS])
	if err != nil || len(list) == 0 {
		return
	}
	var r smsRecipe
	var b []byte
	var enc, hook string
	var ours bool
	if err = s.DB.Sys.QueryRow(ctx, "SELECT recipe,credentials_enc,hook,company_id IS NULL FROM sms_services WHERE id=$1", service).Scan(&b, &enc, &hook, &ours); err != nil {
		return
	}
	json.Unmarshal(b, &r)
	sem, seen := make(chan struct{}, 8), map[int64]bool{}
	for _, m := range list {
		seen[m.Company] = true
		sem <- struct{}{}
		go func() { defer safe.Catch(); defer func() { <-sem }(); s.oneSMS(ctx, m, &r, enc, hook, ours) }()
	}
	for range cap(sem) {
		sem <- struct{}{}
	}
	for c := range seen {
		s.Hub.ToPerm(c, "outreach.view", "sms", M{})
	}
}

// smsHook is the address a service sends its reports and the texts of customers to.
func (s *Server) smsHook(hook string) string { return s.Cfg.PublicURL + "/sms-hook/" + hook }

func (s *Server) oneSMS(ctx context.Context, m waitingSMS, r *smsRecipe, enc, hook string, ours bool) {
	var final bool
	ext := ""
	err := func() error {
		if ours {
			if err := s.smsMoney(ctx, m); err != nil {
				final = true
				return err
			}
		}
		to := "+" + m.Phone
		if r.Bare {
			to = m.Phone
		}
		x, err := s.askWeb(ctx, "the SMS service", "", enc, first(r.Method, "POST"), r.URL, r.Body, map[string]string{"to": to, "from": m.Sender, "text": m.Text, "id": itoa(m.ID), "hook_url": s.smsHook(hook)})
		var no *webErr
		if errors.As(err, &no) {
			final = no.code >= 400 && no.code < 500 && no.code != 408 && no.code != 429
		}
		if err != nil {
			if r.ID == "" && r.State == "" && strings.HasSuffix(err.Error(), "did not answer with JSON") { // it took the text and only says "OK"
				return nil
			}
			return err
		}
		if r.State != "" {
			said := strings.TrimSpace(flow.Pick(x, r.State))
			if !slices.ContainsFunc(r.Good, func(g string) bool { return strings.EqualFold(g, said) }) {
				final = true
				return errors.New("the SMS service refused the text: " + cutRunes(first(said, "no reason given"), 200))
			}
		}
		if r.ID != "" {
			ext = cutRunes(flow.Pick(x, r.ID), 200)
		}
		return nil
	}()
	switch {
	case err == nil:
		_, err = s.DB.Sys.Exec(ctx, "UPDATE sms SET status=CASE WHEN status='pending' THEN 'sent' ELSE status END,sent_at=now(),error='',external_id=$2 WHERE id=$1", m.ID, ext)
		s.DB.Sys.Exec(ctx, "UPDATE sms_services SET last_error='',last_at=now() WHERE id=$1", m.Service)
		if ours {
			s.smsCharge(ctx, m)
		}
	case final || m.Tries >= 4:
		err2 := err
		slog.Warn("sms", "company", m.Company, "err", err)
		s.DB.Sys.Exec(ctx, "UPDATE sms_services SET last_error=$2 WHERE id=$1", m.Service, shortErr(err))
		_, err = s.DB.Sys.Exec(ctx, "UPDATE sms SET status='failed',error=$2 WHERE id=$1", m.ID, shortErr(err))
		s.Emit(m.Company, "sms.failed", M{"sms_id": m.ID, "phone": m.Phone})
		s.messageStatus(ctx, m.Company, "sms-"+itoa(m.ID), "failed", shortErr(err2))
	default:
		_, err = s.DB.Sys.Exec(ctx, "UPDATE sms SET error=$2,next_at=now()+make_interval(mins=>$3) WHERE id=$1", m.ID, shortErr(err), m.Tries*2)
	}
	if err != nil {
		slog.Error("sms", "err", err)
	}
}

// smsPrice is what one text over a service of the platform costs the company, in its own currency.
const smsPrice = `SELECT (v.price*m.parts*coalesce(y.per_base,1))::float8,c.billing_on,can_use(c.id)::float8 FROM sms m JOIN sms_services v ON v.id=m.service_id JOIN companies c ON c.id=m.company_id LEFT JOIN currencies y ON y.code=c.billing_currency WHERE m.id=$1`

func (s *Server) smsMoney(ctx context.Context, m waitingSMS) error {
	var price, left float64
	var on bool
	if err := s.DB.Sys.QueryRow(ctx, smsPrice, m.ID).Scan(&price, &on, &left); err != nil {
		return err
	}
	if on && price > 0 && left < price {
		return errors.New("The balance is used up. Texts go out again after a top-up.")
	}
	return nil
}

func (s *Server) smsCharge(ctx context.Context, m waitingSMS) {
	err := pgx.BeginFunc(context.WithoutCancel(ctx), s.DB.Sys, func(tx pgx.Tx) error {
		var price, left float64
		var on bool
		if err := tx.QueryRow(ctx, smsPrice, m.ID).Scan(&price, &on, &left); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE sms m SET price=$2,price_base=v.price*m.parts,cost_base=v.cost*m.parts FROM sms_services v WHERE v.id=m.service_id AND m.id=$1", m.ID, price); err != nil || !on || price <= 0 {
			return err
		}
		_, err := pbx.Post(ctx, tx, pbx.Entry{Company: m.Company, Kind: "sms", Amount: -price, Reference: "sms:" + itoa(m.ID), Note: m.Phone})
		return err
	})
	if err != nil {
		slog.Error("sms charge", "sms", m.ID, "err", err)
	}
}

// ── what services tell us ──

var stopWord = regexp.MustCompile(`(?i)^\W*(stop|stopall|unsubscribe|cancel|end|quit)\W*$`)
var startWord = regexp.MustCompile(`(?i)^\W*(start|unstop|subscribe)\W*$`)

func (s *Server) smsReport(w http.ResponseWriter, r *http.Request) error {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil {
		return bad("This is too much.")
	}
	var service, company int64
	var raw []byte
	if s.DB.Sys.QueryRow(r.Context(), "SELECT id,coalesce(company_id,0),recipe FROM sms_services WHERE hook=$1", r.PathValue("hook")).Scan(&service, &company, &raw) != nil {
		return notFound()
	}
	var re smsRecipe
	json.Unmarshal(raw, &re)
	var x any
	if json.Unmarshal(b, &x) != nil { // a form, or values in the address
		m := map[string]any{}
		v, _ := url.ParseQuery(string(b))
		for _, l := range []url.Values{r.URL.Query(), v} {
			for k := range l {
				m[k] = l.Get(k)
			}
		}
		x = m
	}
	pick := func(p string) string {
		for _, p := range strings.Split(p, ",") {
			if p = strings.TrimSpace(p); p != "" {
				if v := flow.Pick(x, p); v != "" {
					return v
				}
			}
		}
		return ""
	}
	ctx := r.Context()
	theirs := re.In != "" && strings.EqualFold(pick(re.In), re.InIs)
	if state := pick(re.HookState); !theirs && state != "" && pick(re.HookID) != "" {
		is := func(l []string) bool {
			return slices.ContainsFunc(l, func(g string) bool { return strings.EqualFold(g, state) })
		}
		now := map[bool]string{true: "delivered"}[is(re.Delivered)]
		if is(re.Failed) {
			now = "failed"
		}
		if now != "" {
			var co, id int64
			var phone string
			if s.DB.Sys.QueryRow(ctx, "UPDATE sms SET status=$3,delivered_at=CASE WHEN $3='delivered' THEN now() END,error=CASE WHEN $3='failed' THEN $4 ELSE '' END WHERE service_id=$1 AND external_id=$2 AND direction='out' AND status<>$3 AND status<>'delivered' RETURNING company_id,id,phone", service, pick(re.HookID), now, "The phone company says: "+cutRunes(state, 200)).Scan(&co, &id, &phone) == nil {
				s.Hub.ToPerm(co, "outreach.view", "sms", M{})
				s.Emit(co, "sms."+now, M{"sms_id": id, "phone": phone})
				s.messageStatus(ctx, co, "sms-"+itoa(id), now, map[bool]string{true: "The phone company says: " + cutRunes(state, 200)}[now == "failed"])
			}
		}
	} else if text, from := pick(re.Text), pick(re.From); text != "" && from != "" && (theirs || re.In == "") {
		s.textIn(ctx, inText{Company: company, Service: service, From: from, Text: text, Ext: pick(re.HookID)})
	}
	w.Header().Set("Content-Type", "text/xml")
	io.WriteString(w, "<Response></Response>")
	return nil
}

// inText is what a customer wrote, by SMS over a service or by RCS over a sender.
type inText struct {
	Company, Service, Sender int64
	From, Text, Ext, Kind    string
	Media                    M
}

// textIn takes a text of a customer. Over a service of the platform it belongs to the company that wrote to this number last.
func (s *Server) textIn(ctx context.Context, x inText) {
	service, company, from, text, ext := x.Service, x.Company, x.From, x.Text, x.Ext
	phone := strings.TrimLeft(notInNumber.ReplaceAllString(from, ""), "0")
	if company == 0 {
		if s.DB.Sys.QueryRow(ctx, "SELECT company_id FROM sms WHERE service_id=$1 AND phone=$2 AND direction='out' ORDER BY id DESC LIMIT 1", service, phone).Scan(&company) != nil {
			return
		}
	} else {
		phone = NormPhone(from, s.countryOf(ctx, company))
	}
	text = cutRunes(strings.ReplaceAll(text, "\x00", ""), 2000)
	var id int64
	var contact, owner *int64
	var name string
	if s.DB.Sys.QueryRow(ctx, "SELECT id,owner_id,name FROM contacts WHERE id=find_contact($1,$2)", company, phone).Scan(&contact, &owner, &name) != nil {
		contact = nil
	}
	if err := s.DB.Sys.QueryRow(ctx, "INSERT INTO sms(company_id,service_id,direction,phone,text,parts,status,source,external_id,contact_id,sent_at,way,rcs_id) SELECT $1,nullif($2::bigint,0),'in',$3,$4,$5,'received','customer',$6,$7,now(),CASE WHEN $8::bigint=0 THEN 'sms' ELSE 'rcs' END,nullif($8::bigint,0) WHERE $6='' OR NOT EXISTS (SELECT 1 FROM sms WHERE service_id IS NOT DISTINCT FROM nullif($2::bigint,0) AND rcs_id IS NOT DISTINCT FROM nullif($8::bigint,0) AND external_id=$6 AND direction='in') RETURNING id", company, service, phone, text, smsParts(text), ext, contact, x.Sender).Scan(&id); err != nil {
		return
	}
	s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET replied_at=coalesce(replied_at,now()) WHERE id=(SELECT person_id FROM sms WHERE company_id=$1 AND phone=$2 AND direction='out' AND person_id IS NOT NULL AND created_at>now()-interval '7 days' ORDER BY id DESC LIMIT 1)", company, phone)
	conv, inbox := s.smsTalk(ctx, company, phone, name, id, x)
	switch {
	case stopWord.MatchString(text):
		s.agree(ctx, company, because{Source: "customer", Detail: "SMS: " + cutRunes(text, 60)}, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "UPDATE contacts SET sms_off_at=coalesce(sms_off_at,now()),sms_on_at=NULL WHERE phone_norm=$1 OR alt_norm=$1", phone)
			return err
		})
		s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET stopped_at=coalesce(stopped_at,now()) WHERE id=(SELECT person_id FROM sms WHERE company_id=$1 AND phone=$2 AND direction='out' AND person_id IS NOT NULL ORDER BY id DESC LIMIT 1)", company, phone)
		s.Emit(company, "contact.opted_out", M{"contact_id": contact, "phone": phone, "name": name, "channel": "sms"})
	case startWord.MatchString(text):
		s.agree(ctx, company, because{Source: "customer", Detail: "SMS: " + cutRunes(text, 60)}, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "UPDATE contacts SET sms_off_at=NULL,sms_on_at=now() WHERE phone_norm=$1 OR alt_norm=$1", phone)
			return err
		})
	default:
		n := M{"text": "SMS from " + first(name, "+"+phone) + ": " + cutRunes(text, 120), "contact_id": contact}
		if conv != 0 {
			n["conversation_id"] = conv
		}
		if owner != nil {
			s.Hub.ToUser(*owner, "notice", n)
		} else {
			s.Hub.ToPerm(company, "outreach.edit", "notice", n)
		}
	}
	s.Hub.ToPerm(company, "outreach.view", "sms", M{})
	s.Emit(company, "sms.received", M{"sms_id": id, "contact_id": contact, "phone": phone, "name": name, "text": text})
	if inbox != nil {
		inbox()
	}
}

// ── texts in the Inbox ──

// smsAccount is the way into the Inbox for texts. It is there from the first text on; the company can switch it off.
func (s *Server) smsAccount(ctx context.Context, company int64) (*metaAccount, error) {
	if _, err := s.DB.Sys.Exec(ctx, "INSERT INTO meta_accounts(company_id,channel,name,external_id) SELECT id,'sms','SMS','sms' FROM companies WHERE id=$1 AND 'outreach'=ANY(modules) ON CONFLICT DO NOTHING", company); err != nil {
		return nil, err
	}
	return s.account(ctx, "a.company_id=$1 AND a.channel='sms' AND a.enabled", company)
}

// smsTalk puts a text of a customer into the Inbox. The second part, the answers of rules and the AI, comes after the word
// "stop" has done its work. Stop and start themselves are only shown.
func (s *Server) smsTalk(ctx context.Context, company int64, phone, name string, id int64, x inText) (int64, func()) {
	text := x.Text
	if len(phone) < 7 {
		return 0, nil // the name of a company, nobody can answer that
	}
	a, err := s.smsAccount(ctx, company)
	if err != nil {
		return 0, nil
	}
	conv, err := s.talk(ctx, a, "dm", phone, name)
	if err != nil {
		slog.Error("SMS in the Inbox", "err", err)
		return 0, nil
	}
	s.smsFill(ctx, company, conv, phone, id)
	ext, kind, media := "sms-"+itoa(id), first(x.Kind, "text"), x.Media
	if media == nil {
		media = M{}
	}
	if x.Sender != 0 {
		media["rcs"] = true
	}
	if stopWord.MatchString(text) || startWord.MatchString(text) {
		s.addMessage(ctx, company, conv, "in", "text", text, ext, M{}, nil)
		return conv, nil
	}
	if t, p := s.smsPick(ctx, conv, text); p != "" && x.Kind == "" {
		text, kind, media["payload"] = t, "button", p
	}
	return conv, func() {
		if err := s.receive(ctx, a, "dm", phone, name, "in", kind, text, ext, media, nil); err != nil {
			slog.Error("SMS in the Inbox", "err", err)
		}
	}
}

// smsFill adds the texts that went out another way since the last message: from a campaign, an automation or the page of a contact.
func (s *Server) smsFill(ctx context.Context, company, conv int64, phone string, before int64) {
	_, err := s.DB.Sys.Exec(ctx, `INSERT INTO messages(company_id,conversation_id,direction,kind,body,external_id,status,error,user_id,created_at)
		SELECT * FROM (SELECT x.company_id,$2::bigint,'out','text',x.text,'sms-'||x.id,CASE x.status WHEN 'delivered' THEN 'delivered' WHEN 'failed' THEN 'failed' ELSE 'sent' END,x.error,x.user_id,x.created_at FROM sms x
		WHERE x.company_id=$1 AND x.phone=$3 AND x.direction='out' AND x.created_at>now()-interval '60 days' AND ($4=0 OR x.id<$4)
			AND x.created_at>coalesce((SELECT max(m.created_at) FROM messages m WHERE m.conversation_id=$2),'-infinity') ORDER BY x.id DESC LIMIT 30) y ORDER BY y.created_at ON CONFLICT DO NOTHING`, company, conv, phone, before)
	if err != nil {
		slog.Error("SMS in the Inbox", "err", err)
	}
}

// smsPick finds the button that a customer means with "2" or with its words.
func (s *Server) smsPick(ctx context.Context, conv int64, text string) (title, payload string) {
	var wire M
	if s.DB.Sys.QueryRow(ctx, "SELECT coalesce(c.wire,'{}') FROM messages m LEFT JOIN chat_sent c ON c.company_id=m.company_id AND c.external_id=m.external_id WHERE m.conversation_id=$1 AND m.direction='out' AND m.created_at>now()-interval '3 days' ORDER BY m.id DESC LIMIT 1", conv).Scan(&wire) != nil {
		return
	}
	said := strings.Trim(strings.TrimSpace(text), ".)")
	for i, b := range objs(wire["quick_replies"]) {
		if t := txt(b["title"]); said == fmt.Sprint(i+1) || plainText(said) != "" && plainText(said) == plainText(t) {
			return t, txt(b["payload"])
		}
	}
	return
}

// saySMS sends a message of the Inbox as a text. Buttons become numbers, everything else an address.
func (s *Server) saySMS(ctx context.Context, a *metaAccount, c *conv, m M) (string, error) {
	var off bool
	if s.DB.Sys.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM contacts WHERE company_id=$1 AND (phone_norm=$2 OR alt_norm=$2) AND sms_off_at IS NOT NULL)", a.Company, c.peer).Scan(&off); off {
		return "", conflict("This person wrote STOP, so they get no more texts from you.")
	}
	s.smsFill(ctx, a.Company, c.id, c.peer, 0)
	var service int64 // the number they know
	s.DB.Sys.QueryRow(ctx, "SELECT coalesce(service_id,0) FROM sms WHERE company_id=$1 AND phone=$2 ORDER BY id DESC LIMIT 1", a.Company, c.peer).Scan(&service)
	id, err := s.sendSMS(ctx, outSMS{Company: a.Company, Phone: "+" + c.peer, Text: flat(m), Source: "inbox", Contact: deref(c.contact), Service: service, Rich: rcsWire(m, s.Cfg.PublicURL)})
	if err != nil {
		var e *Err
		if !errors.As(err, &e) {
			err = conflict(upper(err.Error()) + ".")
		}
		return "", err
	}
	ext := "sms-" + itoa(id)
	return ext, s.keepSent(ctx, a, ext, m)
}

// flat writes what a chat shows as buttons, cards and files in plain words.
func flat(m M) string {
	b, _ := json.Marshal(m)
	var x M
	json.Unmarshal(b, &x)
	l := []string{txt(x["text"])}
	for i, q := range objs(x["quick_replies"]) {
		l = append(l, fmt.Sprintf("%d %s", i+1, txt(q["title"])))
	}
	if at, ok := x["attachment"].(map[string]any); ok {
		p, _ := at["payload"].(map[string]any)
		l = append(l, txt(p["text"]), txt(p["url"]))
		for _, b := range objs(p["buttons"]) {
			l = append(l, txt(b["title"])+": "+txt(b["url"]))
		}
		for i, e := range objs(p["elements"]) {
			if i == 3 {
				break
			}
			t := strings.Trim(txt(e["title"])+", "+strings.ReplaceAll(txt(e["subtitle"]), "\n", ", "), ", ")
			if b := objs(e["buttons"]); len(b) > 0 {
				t += " " + txt(b[0]["url"])
			}
			l = append(l, t)
		}
	}
	return strings.Join(slices.DeleteFunc(l, func(t string) bool { return strings.TrimSpace(t) == "" }), "\n")
}

func (s *Server) smsRoutes() {
	s.public("GET /sms-hook/{hook}", s.smsReport)
	s.public("POST /sms-hook/{hook}", s.smsReport)
	s.rcsRoutes()
	h := s.handle
	h("GET /api/sms/state", "self", func(r *http.Request, id *Ident) (any, error) {
		_, err := s.smsFrom(r.Context(), id.Company, 0)
		own := false
		s.DB.Sys.QueryRow(r.Context(), "SELECT exists(SELECT 1 FROM sms_services WHERE company_id=$1 AND enabled)", id.Company).Scan(&own)
		rcs := s.rcsFor(r.Context(), id.Company, true) != 0
		return M{"ready": (err == nil || rcs) && id.moduleOn(smsMod), "rcs": rcs && id.moduleOn(smsMod), "own": own, "hooks": s.smsHook("")}, nil
	})
	// One text to a contact, or to a number.
	h("POST /api/sms", "contacts.edit|outreach.edit", func(r *http.Request, id *Ident) (any, error) {
		if !id.moduleOn(smsMod) {
			return nil, forbidden()
		}
		var in struct {
			Contact int64  `json:"contact_id"`
			Phone   string `json:"phone"`
			Text    string `json:"text"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Contact != 0 {
			var name, email, city, org string
			err := s.tenant(r, id, func(tx pgx.Tx) error {
				return tx.QueryRow(r.Context(), "SELECT name,phone_norm,email,city,organization FROM contacts WHERE id=$1", in.Contact).Scan(&name, &in.Phone, &email, &city, &org)
			})
			if err != nil {
				return nil, err
			}
			in.Text = flow.Fill(in.Text, map[string]string{"name": name, "first_name": firstName(name), "email": email, "city": city, "organization": org, "me": id.Name})
		}
		n, err := s.sendSMS(r.Context(), outSMS{Company: id.Company, Phone: in.Phone, Text: in.Text, Contact: in.Contact, User: id.User})
		if err != nil {
			var e *Err
			if !errors.As(err, &e) {
				err = conflict("The text was not sent: " + err.Error() + ".")
			}
			return nil, err
		}
		return M{"id": n, "parts": smsParts(in.Text)}, nil
	})
	test := func(where string) handler {
		return func(r *http.Request, id *Ident) (any, error) {
			n, err := pathID(r, "id")
			if err != nil {
				return nil, err
			}
			var in struct{ Phone string }
			if err = body(r, &in); err != nil {
				return nil, err
			}
			phone := NormPhone(in.Phone, s.countryOf(r.Context(), id.Company))
			if len(phone) < 7 {
				return nil, badField("phone", "Enter your phone number with the country code.")
			}
			var re smsRecipe
			var b []byte
			var enc, hook, sender string
			if err = s.DB.Sys.QueryRow(r.Context(), "SELECT recipe,credentials_enc,hook,sender FROM sms_services WHERE id=$1 AND "+where, n, id.Company).Scan(&b, &enc, &hook, &sender); err != nil {
				return nil, err
			}
			json.Unmarshal(b, &re)
			to := "+" + phone
			if re.Bare {
				to = phone
			}
			x, err := s.askWeb(r.Context(), "the SMS service", "", enc, first(re.Method, "POST"), re.URL, re.Body, map[string]string{"to": to, "from": sender, "text": "This is a test. Your SMS service works.", "id": "test", "hook_url": s.smsHook(hook)})
			if err != nil && !(re.ID == "" && re.State == "" && strings.HasSuffix(err.Error(), "did not answer with JSON")) {
				s.DB.Sys.Exec(r.Context(), "UPDATE sms_services SET last_error=$2 WHERE id=$1", n, shortErr(err))
				return nil, conflict(asText(err))
			}
			s.DB.Sys.Exec(r.Context(), "UPDATE sms_services SET last_error='',last_at=now() WHERE id=$1", n)
			out := M{"answer": x}
			if re.ID != "" {
				out["id"] = flow.Pick(x, re.ID)
			}
			if re.State != "" {
				out["state"] = flow.Pick(x, re.State)
				out["good"] = slices.ContainsFunc(re.Good, func(g string) bool { return strings.EqualFold(g, strings.TrimSpace(flow.Pick(x, re.State))) })
			}
			return out, nil
		}
	}
	h("POST /api/sms/services/{id}/test", "outreach.edit", test("company_id=$2"))
	h("POST /api/platform/sms/{id}/test", "super", test("company_id IS NULL AND $2=$2"))
	h("PUT /api/contacts/{id}/texts", "contacts.edit|outreach.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct{ On bool }
		if err = body(r, &in); err != nil {
			return nil, err
		}
		return nil, s.agree(r.Context(), id.Company, id.because(""), func(tx pgx.Tx) error { return setWay(r.Context(), tx, n, "sms", in.On, "team", "") })
	})
}

func firstName(n string) string { return strings.SplitN(strings.TrimSpace(n), " ", 2)[0] }
