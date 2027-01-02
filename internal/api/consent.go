package api

import (
	"context"
	"crypto/hmac"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/secure"
)

// What people agreed to: over which ways, about which topics, since when, and the proof. The database writes the record itself; the code only says why.

//go:embed consent.html
var consentFiles embed.FS
var consentPages = template.Must(template.ParseFS(consentFiles, "consent.html"))

var askWays = []string{"email", "sms", "whatsapp"}

const offersMod = "meta|outreach"

func consentResources() {
	const see, edit = "outreach.view|meta.edit", "outreach.edit|meta.edit"
	define(&Resource{Name: "topics", Module: offersMod, Label: "Topics", One: "topic", Table: "topics", View: see, Edit: edit, Search: []string{"name"}, Order: "t.position,t.id", Empty: "Name what you write about, such as Offers or News. Customers choose what interests them.",
		Extra:  "(SELECT count(*) FROM topic_choices c WHERE c.topic_id=t.id AND c.yes) AS chosen,(SELECT count(*) FROM topic_choices c WHERE c.topic_id=t.id AND NOT c.yes) AS refused",
		Fields: []Field{f("name", "Name", "text").R().L().H("Customers see it."), f("about", "Explanation", "text").L().H("For example: one email a month."), f("chosen_only", "Only for people who chose it", "bool").D(false).L().H("Off: everybody gets it until they switch it off."), f("enabled", "On the page for customers", "bool").D(true).L(), f("position", "Order", "int").D(0)}})
	define(&Resource{Name: "consents", Module: offersMod, Label: "Consent record", One: "entry", Table: "consents", View: see, Edit: edit, NoCreate: true, NoDelete: true, Search: []string{"detail", "topic", "ip"}, Order: "t.id DESC", Empty: "Every yes and no of your customers is written down here.",
		Fields: []Field{f("at", "When", "ts").RO().L(), f("contact_id", "Contact", "ref").To("contacts").RO().L(), f("yes", "Agreed", "bool").RO().L(), f("way", "About", "enum").E("email", "sms", "whatsapp", "topic", "pause").RO().L(), f("topic", "Topic", "text").RO().L(),
			f("source", "Said by", "enum").E("page", "link", "form", "confirm", "customer", "team", "import", "api", "spam", "meta", "merge", "before", "system").RO().L(), f("detail", "Where", "text").RO().L(), f("words", "Words that were shown", "text").RO(), f("ip", "Internet address", "text").RO(), f("agent", "Browser", "text").RO(), f("by_user_id", "Colleague", "ref").To("users").RO()}})
}

// because is said to the database before a change of consent, and lands in the record.
type because struct {
	Source string `json:"source"`
	Detail string `json:"detail,omitempty"`
	Words  string `json:"words,omitempty"`
	IP     string `json:"ip,omitempty"`
	Agent  string `json:"agent,omitempty"`
	User   string `json:"user,omitempty"`
}

func sayWhy(ctx context.Context, tx pgx.Tx, w because) error {
	b, _ := json.Marshal(w)
	_, err := tx.Exec(ctx, "SELECT set_config('sy.why',$1,true)", strings.ReplaceAll(string(b), `\u0000`, ""))
	return err
}

// agree runs a change of consent with its reason.
func (s *Server) agree(ctx context.Context, company int64, w because, fn func(pgx.Tx) error) error {
	return s.DB.Tenant(ctx, company, func(tx pgx.Tx) error {
		if err := sayWhy(ctx, tx, w); err != nil {
			return err
		}
		return fn(tx)
	})
}

func (s *Server) visitor(r *http.Request, source, detail, words string) because {
	return because{Source: source, Detail: cutRunes(detail, 300), Words: cutRunes(words, 1000), IP: s.ip(r), Agent: cutRunes(r.UserAgent(), 300)}
}

func (id *Ident) because(detail string) because {
	w := because{Source: "team", Detail: cutRunes(detail, 300)}
	if id.User != 0 && !id.outside() {
		w.User = itoa(id.User)
	} else if id.User == 0 {
		w.Source = "api"
	}
	return w
}

// setWay writes a yes or a no for one way of a contact.
func setWay(ctx context.Context, tx pgx.Tx, contact int64, way string, yes bool, by, from string) error {
	if way == "push" { // the browser keeps its permission, so a no can be taken back here
		t, err := tx.Exec(ctx, "UPDATE push_people SET status=CASE WHEN $2 THEN 'on' ELSE 'off' END,ended_at=CASE WHEN NOT $2 THEN now() END WHERE contact_id=$1 AND status=CASE WHEN $2 THEN 'off' ELSE 'on' END", contact, yes)
		if err == nil && t.RowsAffected() == 0 {
			return conflict("Only the person can allow notifications, in the browser.")
		}
		return err
	}
	if way == "telegram" { // who never started the bot cannot get anything there
		t, err := tx.Exec(ctx, "UPDATE chat_app_people p SET offers=$2 FROM conversations v,chat_apps t WHERE v.id=p.conversation_id AND v.contact_id=$1 AND t.id=p.app_id AND t.kind IN ('telegram','line','viber') AND p.offers<>$2", contact, yes)
		if err == nil && t.RowsAffected() == 0 {
			return conflict("This person has no chat with your bot, or this is set already.")
		}
		return err
	}
	sql := map[string]string{
		"email true": "email_off_at=NULL,email_on_at=now()", "email false": "email_off_at=coalesce(email_off_at,now()),email_on_at=NULL",
		"sms true": "sms_off_at=NULL,sms_on_at=now()", "sms false": "sms_off_at=coalesce(sms_off_at,now()),sms_on_at=NULL",
		"whatsapp true":  "marketing_off_at=NULL,marketing_off_by='',marketing_on_at=now(),marketing_on_from=$3::text",
		"whatsapp false": "marketing_off_by=CASE WHEN marketing_off_at IS NULL THEN $2::text ELSE marketing_off_by END,marketing_off_at=coalesce(marketing_off_at,now()),marketing_on_at=NULL,marketing_on_from=''"}[way+" "+fmt.Sprint(yes)]
	if sql == "" {
		return badField("way", "Choose email, sms or whatsapp.")
	}
	t, err := tx.Exec(ctx, "UPDATE contacts SET "+sql+" WHERE id=$1 AND $2::text IS NOT NULL AND $3::text IS NOT NULL", contact, by, from)
	if err == nil && t.RowsAffected() == 0 {
		return notFound()
	}
	return err
}

func setTopic(ctx context.Context, tx pgx.Tx, company, contact, topic int64, yes bool) error {
	t, err := tx.Exec(ctx, "INSERT INTO topic_choices(company_id,contact_id,topic_id,yes) SELECT $1,k.id,t.id,$4 FROM contacts k,topics t WHERE k.id=$2 AND t.id=$3 ON CONFLICT(contact_id,topic_id) DO UPDATE SET yes=$4,at=now()", company, contact, topic, yes)
	if err == nil && t.RowsAffected() == 0 {
		return notFound()
	}
	return err
}

type personWay struct {
	Key     string     `json:"way"`
	On      bool       `json:"on"`       // gets campaigns
	Has     bool       `json:"has"`      // there is an address for it
	Since   *time.Time `json:"since"`    // of the last yes or no
	Said    bool       `json:"said"`     // said yes or no, instead of never being asked
	Waiting bool       `json:"waiting"`  // the confirmation is missing
	NeedYes bool       `json:"need_yes"` // and only people who said yes get something
	Name    string     `json:"-"`
	About   string     `json:"-"`
}
type personTopic struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	About string `json:"about"`
	On    bool   `json:"on"`
	Said  bool   `json:"said"`
	Key   string `json:"-"`
}
type personChoice struct {
	Ways   []personWay   `json:"ways"`
	Topics []personTopic `json:"topics"`
	Until  *time.Time    `json:"paused_until"`
}

func (s *Server) choices(ctx context.Context, tx pgx.Tx, contact int64) (*personChoice, error) {
	c := &personChoice{Topics: []personTopic{}}
	var mail, phone string
	var mods, need, unsure []string
	var company int64
	at := [6]*time.Time{}
	err := tx.QueryRow(ctx, `SELECT k.email,k.phone_norm||k.wa_user_id,k.company_id,coalesce(r.need_yes,'{}'),k.unsure,k.email_on_at,k.email_off_at,k.sms_on_at,k.sms_off_at,k.marketing_on_at,k.marketing_off_at,CASE WHEN k.paused_until>now() THEN k.paused_until END
		FROM contacts k LEFT JOIN consent_rules r ON r.company_id=k.company_id WHERE k.id=$1`, contact).Scan(&mail, &phone, &company, &need, &unsure, &at[0], &at[1], &at[2], &at[3], &at[4], &at[5], &c.Until)
	if err != nil {
		return nil, err
	}
	if err = s.DB.Sys.QueryRow(ctx, "SELECT modules FROM companies WHERE id=$1", company).Scan(&mods); err != nil {
		return nil, err
	}
	for i, w := range askWays {
		if mod := map[string]string{"sms": "outreach", "whatsapp": "meta"}[w]; mod != "" && !slices.Contains(mods, mod) {
			continue
		}
		on, off := at[2*i], at[2*i+1]
		x := personWay{Key: w, Has: map[string]string{"email": mail}[w] != "" || w != "email" && phone != "", Said: on != nil || off != nil, NeedYes: slices.Contains(need, w), Waiting: slices.Contains(unsure, w)}
		x.On = off == nil && !x.Waiting && (on != nil || !x.NeedYes)
		if x.Since = on; off != nil {
			x.Since = off
		}
		x.Name, x.About = map[string]string{"email": "Email", "sms": "SMS", "whatsapp": "WhatsApp"}[w], map[string]string{"email": mail}[w]
		c.Ways = append(c.Ways, x)
	}
	if slices.Contains(mods, "outreach") {
		var on, off int
		if err = tx.QueryRow(ctx, "SELECT count(*) FILTER (WHERE status='on'),count(*) FILTER (WHERE status='off') FROM push_people WHERE contact_id=$1", contact).Scan(&on, &off); err != nil {
			return nil, err
		}
		if on+off > 0 {
			c.Ways = append(c.Ways, personWay{Key: "push", Has: true, On: on > 0, Said: true, Name: "Notifications", About: "On your phone or computer"})
		}
	}
	if slices.Contains(mods, appsMod) {
		var has, on bool
		var apps string
		if err = tx.QueryRow(ctx, "SELECT count(*)>0,coalesce(bool_or(p.offers),false),coalesce(string_agg(DISTINCT initcap(t.kind),', '),'') FROM "+appFrom+" WHERE v.contact_id=$1 AND t.kind IN ('telegram','line','viber') AND p.gone_at IS NULL", contact).Scan(&has, &on, &apps); err != nil {
			return nil, err
		}
		if has {
			c.Ways = append(c.Ways, personWay{Key: "telegram", Has: true, On: on, Said: true, Name: strings.Replace(apps, "Line", "LINE", 1), About: "In the chat with our bot"})
		}
	}
	rows, err := tx.Query(ctx, "SELECT t.id,t.name,t.about,coalesce(c.yes,NOT t.chosen_only),c.yes IS NOT NULL FROM topics t LEFT JOIN topic_choices c ON c.topic_id=t.id AND c.contact_id=$1 WHERE t.enabled ORDER BY t.position,t.id", contact)
	if err != nil {
		return nil, err
	}
	var x personTopic
	_, err = pgx.ForEachRow(rows, []any{&x.ID, &x.Name, &x.About, &x.On, &x.Said}, func() error {
		x.Key = "t" + itoa(x.ID)
		c.Topics = append(c.Topics, x)
		return nil
	})
	return c, err
}

// told lets automations, series and other systems know about a change.
func (s *Server) told(company, contact int64, way string, yes bool, by string) {
	s.Emit(company, map[bool]string{true: "contact.opted_in", false: "contact.opted_out"}[yes], M{"contact_id": contact, "channel": way, "by": by})
}

func (s *Server) choiceLink(company, contact int64) string {
	if contact == 0 {
		return ""
	}
	return fmt.Sprintf("%s/my-messages/%d-%s", s.site(company), contact, s.stopKey(contact))
}

type consentRules struct {
	Need    []string `json:"need_yes"`
	Title   string   `json:"page_title"`
	Text    string   `json:"page_text"`
	Pause   bool     `json:"pause"`
	Subject string   `json:"confirm_subject"`
	Body    string   `json:"confirm_text"`
	Button  string   `json:"confirm_button"`
	Again   int      `json:"confirm_again"`
	Footer  string   `json:"footer"`
}

func (s *Server) consentRules(ctx context.Context, company int64) (c consentRules, err error) {
	c = consentRules{Need: []string{}, Pause: true, Again: 24}
	err = s.DB.Sys.QueryRow(ctx, "SELECT need_yes,page_title,page_text,pause,confirm_subject,confirm_text,confirm_button,confirm_again,footer FROM consent_rules WHERE company_id=$1", company).Scan(&c.Need, &c.Title, &c.Text, &c.Pause, &c.Subject, &c.Body, &c.Button, &c.Again, &c.Footer)
	if db.NotFound(err) {
		err = nil
	}
	c.Title, c.Text = first(c.Title, "What may we send you?"), first(c.Text, "Choose what you want to get from us. You can change it at any time.")
	c.Subject, c.Button = first(c.Subject, "Please confirm your email address"), first(c.Button, "Yes, that is me")
	c.Body = first(c.Body, "You asked for news and offers from us. Press the button to confirm your address. If it was not you, do nothing, and you hear nothing more.")
	return
}

// ── confirming an address ──

func (s *Server) confirmKey(contact int64, mail string) string {
	return secure.HMACHex(string(s.Box.Derive("confirm-email")), []byte(itoa(contact)+" "+strings.ToLower(strings.TrimSpace(mail))))[:32]
}

// askAddress sends the email with the button. An address gets at most three in 30 days, whoever types it into a form.
func (s *Server) askAddress(ctx context.Context, company, contact int64) error {
	var to string
	err := s.DB.Sys.QueryRow(ctx, `UPDATE contacts SET email_asked_at=now(),email_asks=CASE WHEN email_asked_at<now()-interval '30 days' THEN 1 ELSE email_asks+1 END WHERE id=$1 AND company_id=$2 AND email LIKE '%_@_%' AND (email_asked_at IS NULL OR email_asked_at<now()-interval '30 days' OR email_asks<3 AND email_asked_at<now()-interval '1 minute') RETURNING email`, contact, company).Scan(&to)
	if db.NotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	c, err := s.consentRules(ctx, company)
	if err != nil {
		return err
	}
	return s.mail(ctx, outMail{Company: company, Kind: "confirm", To: to, Subject: c.Subject, Text: c.Body, Button: c.Button, Link: fmt.Sprintf("%s/confirm-email/%d-%s", s.site(company), contact, s.confirmKey(contact, to)), Contact: contact})
}

// confirmTick asks once more when the first email had no answer.
func (s *Server) confirmTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT k.company_id,k.id FROM contacts k JOIN companies c ON c.id=k.company_id AND c.status<>'suspended' LEFT JOIN consent_rules r ON r.company_id=k.company_id WHERE 'email'=ANY(k.unsure) AND k.email_asks=1 AND coalesce(r.confirm_again,24)>0 AND k.email_asked_at BETWEEN now()-interval '14 days' AND now()-make_interval(hours=>coalesce(r.confirm_again,24)) LIMIT 200")
	if err != nil {
		slog.Error("confirm", "err", err)
		return
	}
	var co, n int64
	list := [][2]int64{}
	pgx.ForEachRow(rows, []any{&co, &n}, func() error { list = append(list, [2]int64{co, n}); return nil })
	for _, x := range list {
		if err := s.askAddress(ctx, x[0], x[1]); err != nil {
			slog.Error("confirm", "contact", x[1], "err", err)
		}
	}
}

// formConsent writes down what somebody ticked, or did not tick, in a form.
func (s *Server) formConsent(r *http.Request, company, contact int64, fresh bool, form, words string, ways []string, topic *int64, confirm, ticked bool) error {
	ctx := r.Context()
	if len(ways) == 0 {
		ways = []string{"email"}
	}
	if words == "" && !confirm {
		return nil
	}
	if words != "" && !ticked {
		if !fresh { // what they said before counts
			return nil
		}
		_, err := s.DB.Sys.Exec(ctx, "UPDATE contacts SET unsure=$2 WHERE id=$1", contact, ways)
		return err
	}
	why := s.visitor(r, "form", form, words)
	var mail string
	var off, yes bool
	if err := s.DB.Sys.QueryRow(ctx, "SELECT email,email_off_at IS NOT NULL,email_on_at IS NOT NULL FROM contacts WHERE id=$1", contact).Scan(&mail, &off, &yes); err != nil {
		return err
	}
	// Someone who left before may have been typed in by a stranger, so the address must answer itself.
	ask := mail != "" && slices.Contains(ways, "email") && !yes && (confirm || off)
	err := s.agree(ctx, company, why, func(tx pgx.Tx) error {
		if ask {
			b, _ := json.Marshal(M{"form": form, "words": words, "topic": topic})
			if _, err := tx.Exec(ctx, "UPDATE contacts SET email_ask=$2,unsure=CASE WHEN $3 THEN ARRAY(SELECT DISTINCT unnest(unsure||'{email}')) ELSE unsure END WHERE id=$1", contact, b, fresh); err != nil {
				return err
			}
		}
		if words == "" {
			return nil // it only asks for the confirmation
		}
		for _, w := range ways {
			if w == "email" && (ask || mail == "") {
				continue
			}
			if err := setWay(ctx, tx, contact, w, true, "customer", "Form: "+form); err != nil {
				return err
			}
		}
		if topic != nil && !ask {
			return setTopic(ctx, tx, company, contact, *topic, true)
		}
		return nil
	})
	if err == nil && ask {
		err = s.askAddress(ctx, company, contact)
	}
	for _, w := range ways {
		if err == nil && words != "" && (w != "email" || !ask && mail != "") {
			s.told(company, contact, w, true, "customer")
		}
	}
	return err
}

// ── the pages of the customer ──

func (s *Server) consentLook(ctx context.Context, company int64, d M) error {
	var co string
	if err := s.DB.Sys.QueryRow(ctx, "SELECT name FROM companies WHERE id=$1", company).Scan(&co); err != nil {
		return err
	}
	b := s.brand(ctx, company)
	d["Company"], d["Look"] = first(b.Customer, co), b.page()
	return nil
}

func (s *Server) consentPage(w http.ResponseWriter, r *http.Request, name string, company int64, d M) error {
	if err := s.consentLook(r.Context(), company, d); err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' https: data:; form-action 'self'; frame-ancestors 'self'; base-uri 'none'")
	return consentPages.ExecuteTemplate(w, name, d)
}

func (s *Server) myMessages(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	n, key, _ := strings.Cut(r.PathValue("key"), "-")
	contact := atoi(n)
	var company int64
	if !hmac.Equal([]byte(key), []byte(s.stopKey(contact))) || s.DB.Sys.QueryRow(ctx, "SELECT k.company_id FROM contacts k JOIN companies c ON c.id=k.company_id AND c.status<>'suspended' WHERE k.id=$1", contact).Scan(&company) != nil {
		http.Error(w, "This link does not exist.", 404)
		return nil
	}
	rules, err := s.consentRules(ctx, company)
	if err != nil {
		return err
	}
	saved := ""
	if r.Method == http.MethodPost {
		if !s.limits.ok("choice:"+n, 30, time.Hour) {
			return &Err{429, "slow_down", "Too many changes. Try again later.", ""}
		}
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
		if r.ParseForm() != nil {
			return bad("The page could not be read.")
		}
		none := r.PostForm.Get("act") == "none"
		type change struct {
			way string
			yes bool
		}
		var done []change
		err = s.agree(ctx, company, s.visitor(r, "page", "", rules.Title), func(tx pgx.Tx) error {
			c, err := s.choices(ctx, tx, contact)
			if err != nil {
				return err
			}
			for _, x := range c.Ways {
				want := !none && r.PostForm.Get(x.Key) != ""
				if !x.Has || want == x.On && (want || x.Said) {
					continue
				}
				if err = setWay(ctx, tx, contact, x.Key, want, "customer", "Choice page"); err != nil {
					return err
				}
				done = append(done, change{x.Key, want})
			}
			for _, x := range c.Topics {
				if want := r.PostForm.Get(x.Key) != ""; !none && want != x.On {
					if err = setTopic(ctx, tx, company, contact, x.ID, want); err != nil {
						return err
					}
				}
			}
			if p := r.PostForm.Get("pause"); !none && rules.Pause && slices.Contains([]string{"0", "30", "90"}, p) {
				_, err = tx.Exec(ctx, "UPDATE contacts SET paused_until=CASE WHEN $2::int=0 THEN NULL ELSE now()+make_interval(days=>$2::int) END WHERE id=$1", contact, int(atoi(p)))
			}
			return err
		})
		if err != nil {
			return err
		}
		if none && slices.ContainsFunc(done, func(c change) bool { return c.way == "email" }) {
			s.stopped(ctx, contact, r.URL.Query().Get("c"))
		}
		for _, c := range done {
			s.told(company, contact, c.way, c.yes, "customer")
		}
		s.changed("contacts", company)
		saved = map[bool]string{true: "Done. You get no more messages from us, except about your orders and questions.", false: "Saved. Thank you."}[none]
	}
	var c *personChoice
	if err = s.DB.Tenant(ctx, company, func(tx pgx.Tx) error { c, err = s.choices(ctx, tx, contact); return err }); err != nil {
		return err
	}
	c.Ways = slices.DeleteFunc(c.Ways, func(x personWay) bool { return !x.Has })
	until := ""
	if c.Until != nil {
		until = c.Until.Format("2 January 2006")
	}
	return s.consentPage(w, r, "choice", company, M{"Title": rules.Title, "Text": rules.Text, "Ways": c.Ways, "Topics": c.Topics, "Pause": rules.Pause, "Until": until, "Saved": saved, "Data": s.dataPage(ctx, company)})
}

// stopped counts the campaign whose email made somebody leave.
func (s *Server) stopped(ctx context.Context, contact int64, code string) {
	s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET stopped_at=coalesce(stopped_at,now()) WHERE contact_id=$1 AND id=(SELECT id FROM outreach_people WHERE contact_id=$1 AND ($2='' OR code=$2) AND address LIKE '%@%' ORDER BY id DESC LIMIT 1)", contact, code)
}

func (s *Server) confirmEmail(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	n, key, _ := strings.Cut(r.PathValue("key"), "-")
	contact := atoi(n)
	var company int64
	var mail string
	var raw []byte
	var had bool
	if s.DB.Sys.QueryRow(ctx, "SELECT k.company_id,k.email,k.email_ask,k.email_on_at IS NOT NULL FROM contacts k JOIN companies c ON c.id=k.company_id AND c.status<>'suspended' WHERE k.id=$1", contact).Scan(&company, &mail, &raw, &had) != nil || !hmac.Equal([]byte(key), []byte(s.confirmKey(contact, mail))) {
		http.Error(w, "This link does not exist.", 404)
		return nil
	}
	rules, err := s.consentRules(ctx, company)
	if err != nil {
		return err
	}
	d := M{"Title": rules.Subject, "Text": rules.Body, "Button": rules.Button}
	if r.Method == http.MethodPost { // programs that look at links in emails only open them
		var ask struct {
			Form, Words string
			Topic       *int64
		}
		json.Unmarshal(raw, &ask)
		if !had {
			err = s.agree(ctx, company, s.visitor(r, "confirm", ask.Form, first(ask.Words, rules.Body)), func(tx pgx.Tx) error {
				if ask.Topic != nil {
					if err := setTopic(ctx, tx, company, contact, *ask.Topic, true); err != nil {
						var gone *Err
						if !errors.As(err, &gone) {
							return err
						}
					}
				}
				return setWay(ctx, tx, contact, "email", true, "customer", "")
			})
			if err != nil {
				return err
			}
			s.told(company, contact, "email", true, "customer")
			s.Emit(company, "contact.confirmed", M{"contact_id": contact, "email": mail, "form": ask.Form})
			s.changed("contacts", company)
		}
		d["Saved"] = mail + " is confirmed. You hear from us soon."
	}
	return s.consentPage(w, r, "confirm", company, d)
}

func (s *Server) consentRoutes() {
	h := s.handle
	s.public("GET /my-messages/{key}", s.myMessages)
	s.public("POST /my-messages/{key}", s.myMessages)
	s.public("GET /confirm-email/{key}", s.confirmEmail)
	s.public("POST /confirm-email/{key}", s.confirmEmail)
	const see, edit = "outreach.view|meta.edit", "outreach.edit|meta.edit"
	h("GET /api/consent-rules", see, func(r *http.Request, id *Ident) (any, error) {
		c, err := s.consentRules(r.Context(), id.Company)
		if err != nil {
			return nil, err
		}
		n, err := db1(r.Context(), s, `SELECT count(*) AS people,count(email_on_at) AS email,count(sms_on_at) AS sms,count(marketing_on_at) AS whatsapp,count(*) FILTER (WHERE 'email'=ANY(unsure) AND email_asks>0) AS waiting,count(*) FILTER (WHERE paused_until>now()) AS paused,
			count(*) FILTER (WHERE email LIKE '%_@_%' AND email_off_at IS NULL) AS email_open,count(*) FILTER (WHERE phone_norm<>'' AND sms_off_at IS NULL) AS sms_open,count(*) FILTER (WHERE phone_norm<>'' AND marketing_off_at IS NULL) AS whatsapp_open,
			(SELECT k.id FROM contacts k WHERE k.company_id=$1 AND k.email<>'' ORDER BY k.id LIMIT 1) AS example FROM contacts WHERE company_id=$1`, id.Company)
		var counts struct{ Example *int64 }
		json.Unmarshal(n, &counts)
		out := M{"rules": c, "counts": n}
		if counts.Example != nil {
			out["example"] = s.choiceLink(id.Company, *counts.Example)
		}
		return out, err
	})
	h("POST /api/consent-rules/preview", see, func(r *http.Request, id *Ident) (any, error) {
		var c consentRules
		if err := body(r, &c); err != nil {
			return nil, err
		}
		std, err := s.consentRules(r.Context(), 0)
		if err != nil {
			return nil, err
		}
		rows, err := s.DB.Sys.Query(r.Context(), "SELECT name,about,NOT chosen_only FROM topics WHERE company_id=$1 AND enabled ORDER BY position,id", id.Company)
		if err != nil {
			return nil, err
		}
		topics := []personTopic{}
		var x personTopic
		if _, err = pgx.ForEachRow(rows, []any{&x.Name, &x.About, &x.On}, func() error { topics = append(topics, x); return nil }); err != nil {
			return nil, err
		}
		ways := []personWay{{Name: "Email", About: "ayesha@example.com", On: true}}
		if id.moduleOn("outreach") {
			ways = append(ways, personWay{Name: "SMS", On: true})
		}
		if id.moduleOn("meta") {
			ways = append(ways, personWay{Name: "WhatsApp", On: true})
		}
		out := M{}
		for name, d := range map[string]M{"choice": {"Title": first(c.Title, std.Title), "Text": first(c.Text, std.Text), "Ways": ways, "Topics": topics, "Pause": c.Pause}, "confirm": {"Title": first(c.Subject, std.Subject), "Text": first(c.Body, std.Body), "Button": first(c.Button, std.Button)}} {
			if err := s.consentLook(r.Context(), id.Company, d); err != nil {
				return nil, err
			}
			var b strings.Builder
			if err := consentPages.ExecuteTemplate(&b, name, d); err != nil {
				return nil, err
			}
			out[name] = b.String()
		}
		return out, nil
	})
	h("PUT /api/consent-rules", edit, func(r *http.Request, id *Ident) (any, error) {
		var c consentRules
		if err := body(r, &c); err != nil {
			return nil, err
		}
		for _, w := range c.Need {
			if !slices.Contains(askWays, w) {
				return nil, badField("need_yes", "Choose email, sms or whatsapp.")
			}
		}
		for k, v := range map[string]string{"page_title": c.Title, "confirm_subject": c.Subject, "confirm_button": c.Button} {
			if len(v) > 200 || strings.ContainsAny(v, "\r\n") {
				return nil, badField(k, "One line, at most 200 letters.")
			}
		}
		if len(c.Text) > 2000 || len(c.Body) > 4000 || len(c.Footer) > 1000 {
			return nil, bad("One of the texts is too long.")
		}
		if c.Again < 0 || c.Again > 240 {
			return nil, badField("confirm_again", "Between 0 and 240 hours.")
		}
		if c.Need == nil {
			c.Need = []string{}
		}
		_, err := s.DB.Sys.Exec(r.Context(), "INSERT INTO consent_rules(company_id,need_yes,page_title,page_text,pause,confirm_subject,confirm_text,confirm_button,confirm_again,footer) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) ON CONFLICT(company_id) DO UPDATE SET need_yes=$2,page_title=$3,page_text=$4,pause=$5,confirm_subject=$6,confirm_text=$7,confirm_button=$8,confirm_again=$9,footer=$10",
			id.Company, c.Need, strings.TrimSpace(c.Title), strings.TrimSpace(c.Text), c.Pause, strings.TrimSpace(c.Subject), strings.TrimSpace(c.Body), strings.TrimSpace(c.Button), c.Again, strings.TrimSpace(c.Footer))
		s.audit(r, id, "changed", "consent_rules", id.Company, M{"need_yes": c.Need})
		return nil, err
	})
	h("GET /api/contacts/{id}/consent", "contacts.view|"+see, s.contactConsent)
	h("PUT /api/contacts/{id}/consent", "contacts.edit|inbox.reply|"+edit, s.contactConsentSet)
}

func (s *Server) contactConsent(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	out := M{}
	return out, s.tenant(r, id, func(tx pgx.Tx) error {
		c, err := s.choices(r.Context(), tx, n)
		if err != nil {
			return err
		}
		out["ways"], out["topics"], out["paused_until"], out["link"] = c.Ways, c.Topics, c.Until, s.choiceLink(id.Company, n)
		out["record"], err = db.List(r.Context(), tx, "SELECT c.at,c.way,c.topic,c.yes,c.source,c.detail,c.words,c.ip,(SELECT name FROM users WHERE id=c.by_user_id) AS by FROM consents c WHERE c.contact_id=$1 ORDER BY c.id DESC LIMIT 100", n)
		return err
	})
}

func (s *Server) contactConsentSet(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Way   string `json:"way"`
		Topic int64  `json:"topic_id"`
		On    bool   `json:"on"`
		From  string `json:"from"`
		Pause *int   `json:"pause_days"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if in.From = strings.TrimSpace(in.From); in.On && in.Pause == nil && in.From == "" {
		return nil, badField("from", "Write where this person agreed.")
	}
	if in.Pause != nil && (*in.Pause < 0 || *in.Pause > 365) {
		return nil, badField("pause_days", "Between 0 and 365 days.")
	}
	err = s.agree(r.Context(), id.Company, id.because(in.From), func(tx pgx.Tx) error {
		switch {
		case in.Pause != nil:
			t, err := tx.Exec(r.Context(), "UPDATE contacts SET paused_until=CASE WHEN $2::int=0 THEN NULL ELSE now()+make_interval(days=>$2::int) END WHERE id=$1", n, *in.Pause)
			if err == nil && t.RowsAffected() == 0 {
				err = notFound()
			}
			return err
		case in.Topic != 0:
			return setTopic(r.Context(), tx, id.Company, n, in.Topic, in.On)
		}
		return setWay(r.Context(), tx, n, in.Way, in.On, "team", cutRunes(in.From, 200))
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, map[bool]string{true: "allowed offers", false: "stopped offers"}[in.On], "contacts", n, M{"way": in.Way, "from": in.From})
	if in.Way != "" && in.Pause == nil && in.Topic == 0 {
		s.told(id.Company, n, in.Way, in.On, "team")
	}
	s.changed("contacts", id.Company)
	return nil, nil
}
