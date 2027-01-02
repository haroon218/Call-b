package api

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"net/http"
	netmail "net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/mail"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// Emails that a person writes to contacts, over the own mailbox or over that of the company.

func init() {
	define(&Resource{Name: "email_texts", Label: "Email texts", One: "text", Table: "email_texts", Module: "crm", View: "contacts.edit", Edit: "contacts.edit", Search: []string{"name", "subject"}, Order: "t.name", Empty: "Write a text once and use it in every email.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("subject", "Subject", "text").R().L(), f("body", "Text", "long").R().H("These words are filled in: {{first_name}}, {{name}}, {{organization}}, {{city}}, {{me}} and {{company}}."), f("created_at", "Added", "ts").RO().L()}})
}

var webLink = regexp.MustCompile(`https?://[^\s<>"]+[^\s<>".,;:!?)]`)

// plainHTML looks like an email that somebody typed.
func plainHTML(body string) string {
	var b strings.Builder
	at := 0
	body = strings.ReplaceAll(body, "\r\n", "\n")
	for _, m := range webLink.FindAllStringIndex(body, -1) {
		l := html.EscapeString(body[m[0]:m[1]])
		b.WriteString(html.EscapeString(body[at:m[0]]) + `<a href="` + l + `">` + l + `</a>`)
		at = m[1]
	}
	b.WriteString(html.EscapeString(body[at:]))
	return `<!doctype html><html><body><div style="font-family:Segoe UI,Helvetica,Arial,sans-serif;font-size:15px;line-height:1.5">` + strings.ReplaceAll(b.String(), "\n", "<br>\n") + `</div></body></html>`
}

func (s *Server) stopKey(contact int64) string {
	return secure.HMACHex(string(s.Box.Derive("stop-emails")), []byte(itoa(contact)))[:32]
}

// stopLink is where a contact ends the automatic emails.
func (s *Server) stopLink(kind string, contact int64) string {
	if contact == 0 || kind != "automation" && kind != "bulk" && kind != "outreach" {
		return ""
	}
	return fmt.Sprintf("%s/stop-emails/%d-%s", s.Cfg.PublicURL, contact, s.stopKey(contact))
}

type mailDraft struct {
	Subject string   `json:"subject"`
	Text    string   `json:"text"`
	CC      []string `json:"cc"`
	From    string   `json:"from"` // own or company
	Files   []int64  `json:"files"`
	Deal    int64    `json:"deal_id"`
	At      string   `json:"at"`
	Answer  int64    `json:"answer"` // the email of the contact that this one answers
	Remind  int      `json:"remind"` // days without an answer until a task comes
	picked
}

// writeMail sends one email to each of the contacts.
func (s *Server) writeMail(r *http.Request, id *Ident, in *mailDraft, ids []int64) (done, skipped int, err error) {
	ctx := r.Context()
	in.Subject, in.Text = strings.TrimSpace(in.Subject), strings.TrimSpace(in.Text)
	if in.Subject == "" || len(in.Subject) > 500 {
		return 0, 0, badField("subject", "Write a subject.")
	}
	if in.Text == "" || len(in.Text) > 100000 {
		return 0, 0, badField("text", "Write a text.")
	}
	if in.Remind < 0 || in.Remind > 90 {
		return 0, 0, badField("remind", "Between 1 and 90 days.")
	}
	m := outMail{Company: id.Company, Kind: "personal", By: id.User, Deal: in.Deal}
	if len(ids) > 1 {
		m.Kind = "bulk"
	}
	if in.At != "" {
		if m.At, err = time.Parse(time.RFC3339, in.At); err != nil || m.At.After(time.Now().AddDate(0, 6, 0)) {
			return 0, 0, badField("at", "Choose a time in the next six months.")
		}
	}
	if len(in.CC) > 10 {
		return 0, 0, badField("cc", "At most 10 addresses.")
	}
	for _, c := range in.CC {
		a, e := mail.Address(c)
		if e != nil {
			return 0, 0, badField("cc", c+" is not an email address.")
		}
		m.CC = append(m.CC, a)
	}
	size := int64(0)
	if len(in.Files) > 10 {
		return 0, 0, badField("files", "At most 10 files.")
	}
	for _, n := range in.Files {
		x, e := s.fileOf(ctx, id.Company, n)
		if e != nil {
			return 0, 0, badField("files", "One of the files does not exist anymore.")
		}
		size += x.Size
		m.Files = append(m.Files, mailFile{Name: x.Name, Media: n})
	}
	if size > 15<<20 {
		return 0, 0, badField("files", "The files are too large for an email. Together they may have 15 MB.")
	}
	var me, email, company string
	var own int64
	if err = s.DB.Sys.QueryRow(ctx, "SELECT u.name,u.email,c.name,coalesce((SELECT a.id FROM mail_accounts a WHERE a.user_id=u.id AND a.enabled),0) FROM users u JOIN companies c ON c.id=u.company_id WHERE u.id=$1", id.User).Scan(&me, &email, &company, &own); err != nil {
		return
	}
	if in.From == "own" {
		if own == 0 {
			return 0, 0, badField("from", "Your own mailbox is not set up. You find it under Your account.")
		}
		m.Account = own
	} else {
		if _, _, err = s.mailFrom(ctx, id.Company, false); errors.Is(err, errNoMail) {
			return 0, 0, conflict("No mail server is set up yet. Connect your own mailbox under Your account, or ask your administrator.")
		} else if err != nil {
			return
		}
		m.FromName, m.Reply = me+" ("+company+")", email
	}
	type person struct {
		ID                              int64
		Name, Email, Organization, City string
		Off                             bool
	}
	var list []person
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		if in.Deal != 0 {
			var ok bool
			if tx.QueryRow(ctx, "SELECT true FROM deals WHERE id=$1", in.Deal).Scan(&ok); !ok {
				return badField("deal_id", "This deal does not exist anymore.")
			}
		}
		if in.Answer != 0 && len(ids) == 1 {
			if err := s.answerTo(ctx, tx, id, in.Answer, ids[0], &m); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, "SELECT id,name,email,organization,city,email_off_at IS NOT NULL FROM contacts WHERE id=ANY($1) ORDER BY id", ids)
		if err == nil {
			list, err = pgx.CollectRows(rows, pgx.RowToStructByPos[person])
		}
		return err
	})
	if err != nil {
		return
	}
	seen := map[string]bool{}
	for _, k := range list {
		if to, e := mail.Address(k.Email); e != nil || seen[strings.ToLower(to)] || k.Off && len(ids) > 1 {
			if len(ids) == 1 {
				return 0, 0, bad("This contact has no email address.")
			}
			skipped++
			continue
		} else {
			seen[strings.ToLower(to)] = true
		}
		vars := map[string]string{"name": k.Name, "first_name": strings.SplitN(strings.TrimSpace(k.Name), " ", 2)[0], "organization": k.Organization, "city": k.City, "me": me, "company": company, "email": k.Email}
		x := m
		x.To, x.Contact, x.Subject, x.Text = k.Email, k.ID, flow.Fill(in.Subject, vars), flow.Fill(in.Text, vars)
		if in.Remind > 0 {
			if x.Task, err = s.mailRemind(r, id, &x, k.Name, in.Remind); err != nil {
				return
			}
		}
		if err = s.mail(ctx, x); err != nil {
			if done == 0 {
				err = conflict("The email was not sent: " + err.Error())
			} else {
				err = conflict(fmt.Sprintf("%d emails are on their way, then it stopped: %s", done, err.Error()))
			}
			return
		}
		done++
	}
	s.changed("contacts", id.Company)
	return
}

// mailbox reads and keeps the own mailbox of a person.
func (s *Server) mailbox(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	var row int64
	err := s.DB.Sys.QueryRow(ctx, "SELECT id FROM mail_accounts WHERE user_id=$1", id.User).Scan(&row)
	if err != nil && !db.NotFound(err) {
		return nil, err
	}
	switch r.Method {
	case http.MethodDelete:
		_, err = s.DB.Sys.Exec(ctx, "WITH a AS (DELETE FROM mail_accounts WHERE user_id=$1 RETURNING token_id) DELETE FROM mail_tokens WHERE id IN (SELECT token_id FROM a)", id.User)
		s.audit(r, id, "deleted", "own_mailbox", nil, nil)
		return nil, err
	case http.MethodPut:
		var in struct {
			Host, Security, Username, Password string
			Port                               int
			Email                              string `json:"from_email"`
			Name                               string `json:"from_name"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if in.Port < 1 || in.Port > 65535 {
			return nil, badField("port", "Between 1 and 65535.")
		}
		if in.Security != "starttls" && in.Security != "tls" && in.Security != "none" {
			return nil, badField("security", "Choose an encryption.")
		}
		if in.Email == "" {
			return nil, badField("from_email", "Enter your email address.")
		}
		if len(in.Host)+len(in.Username)+len(in.Password)+len(in.Name) > 2000 {
			return nil, bad("One of the values is too long.")
		}
		if in.Password == "" { // a mailbox of Google or Microsoft: only the name is free
			if t, err := s.DB.Sys.Exec(ctx, "UPDATE mail_accounts SET from_name=$2 WHERE user_id=$1 AND token_id IS NOT NULL", id.User, strings.TrimSpace(in.Name)); err != nil {
				return nil, err
			} else if t.RowsAffected() > 0 {
				break
			}
		}
		h := &hook{S: s, R: r, ID: id, New: row == 0, Row: row, Vals: map[string]any{"host": in.Host, "security": in.Security, "port": itoa(int64(in.Port)), "from_email": in.Email}}
		if in.Password != "" {
			h.Vals["password"] = in.Password
		}
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			h.Tx = tx
			if err := mailBefore(h); err != nil {
				return err
			}
			pw := ""
			if in.Password != "" {
				pw = s.Box.Seal(in.Password)
			}
			_, err := tx.Exec(ctx, `INSERT INTO mail_accounts(company_id,user_id,name,host,port,security,username,password_enc,from_name,from_email,main,enabled) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,false,true)
				ON CONFLICT (user_id) WHERE user_id IS NOT NULL DO UPDATE SET host=$4,port=$5,security=$6,username=$7,password_enc=CASE WHEN $8='' THEN mail_accounts.password_enc ELSE $8 END,from_name=$9,from_email=$10,last_error='',checked_at=NULL,token_id=NULL,in_state=CASE WHEN mail_accounts.from_email=$10 THEN mail_accounts.in_state ELSE '{}' END`, id.Company, id.User, "Mailbox of "+id.Name, h.str("host"), in.Port, in.Security, strings.TrimSpace(in.Username), pw, strings.TrimSpace(in.Name), h.str("from_email"))
			return err
		})
		if err != nil {
			return nil, err
		}
		s.audit(r, id, "changed", "own_mailbox", nil, nil)
	case http.MethodPost: // a test
		if row == 0 {
			return nil, notFound()
		}
		if !s.limits.ok("mailtest:"+itoa(id.User), 15, 10*time.Minute) {
			return nil, &Err{429, "slow_down", "Too many tests. Wait a few minutes and try again.", ""}
		}
		c, stop := context.WithTimeout(ctx, 25*time.Second)
		defer stop()
		a, _, _, err := s.mailAccount(c, row)
		if err != nil {
			return nil, err
		}
		a.From = netmail.Address{Name: first(a.From.Name, id.Name), Address: a.From.Address}
		text := "This is a test. Your mailbox works here."
		problem := ""
		if err = mail.Send(c, a, mail.Message{ID: mail.NewID(a.From.Address), To: []string{a.From.Address}, Subject: "Test of your mailbox", Text: text + "\n", HTML: plainHTML(text)}, time.Now()); err != nil {
			problem = shortErr(err)
		}
		_, err = s.DB.Sys.Exec(ctx, "UPDATE mail_accounts SET checked_at=now(),last_error=$2 WHERE id=$1", row, problem)
		return M{"to": a.From.Address, "problem": problem}, err
	}
	b, err := db.One(ctx, s.DB.Sys, "SELECT "+mailboxCols+" FROM mail_accounts WHERE user_id=$1", id.User)
	if db.NotFound(err) {
		b, err = []byte("{}"), nil
	}
	return M{"box": b, "ways": s.mailWays(ctx, id)}, err
}

var stopPage = template.Must(template.New("stop").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex"><title>Emails from {{.Company}}</title><style>body{margin:0;background:#eef1f7;color:#0f172a;font:16px/1.5 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif}main{max-width:440px;margin:12vh auto 0;padding:28px;background:#fff;border:1px solid #dbe1ec;border-radius:14px}h1{margin:0 0 8px;font-size:22px}a{color:#1d4ed8}button{margin-top:12px;min-height:48px;width:100%;border:0;border-radius:10px;background:#1d4ed8;color:#fff;font:inherit;font-weight:600;cursor:pointer}button:focus-visible{outline:3px solid #93b4ff;outline-offset:2px}</style></head><body><main>{{if .Done}}<h1>Done</h1><p>{{.Company}} sends you no more automatic emails. You still get answers when you write.</p><p><a href="{{.More}}">Choose what else you get from us</a></p>{{else}}<h1>Stop these emails?</h1><p>{{.Company}} will send you no more automatic emails.</p><form method="post"><button>Stop the emails</button></form><p style="margin:16px 0 0"><a href="{{.More}}">Or choose what you get</a></p>{{end}}</main></body></html>`))

func (s *Server) writeRoutes() {
	h := s.handle
	for _, m := range []string{"GET", "PUT", "POST", "DELETE"} {
		h(m+" /api/me/mailbox", "contacts.edit|tickets.edit", s.mailbox)
	}
	h("GET /api/email/options", "contacts.edit", func(r *http.Request, id *Ident) (any, error) {
		ctx := r.Context()
		_, _, e := s.mailFrom(ctx, id.Company, false)
		out := M{"company": e == nil}
		var own, sign string
		s.DB.Sys.QueryRow(ctx, "SELECT coalesce((SELECT a.from_email FROM mail_accounts a WHERE a.user_id=u.id AND a.enabled),''),coalesce(u.prefs->>'signature','') FROM users u WHERE u.id=$1", id.User).Scan(&own, &sign)
		out["own"], out["signature"] = own, sign
		err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
			out["texts"], err = db.List(ctx, tx, "SELECT id,name,subject,body FROM email_texts ORDER BY name")
			return
		})
		return out, err
	})
	h("POST /api/email/files", "contacts.edit", func(r *http.Request, id *Ident) (any, error) {
		return s.takeFile(r, id, false)
	})
	h("POST /api/email/send", "contacts.edit", func(r *http.Request, id *Ident) (any, error) {
		if !id.moduleOn("crm") {
			return nil, forbidden()
		}
		var in mailDraft
		if err := body(r, &in); err != nil {
			return nil, err
		}
		ids, err := s.pick(r, id, resources["contacts"], &in.picked)
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			return nil, notFound()
		}
		if len(ids) > 1000 {
			return nil, bad("At most 1,000 contacts at once. Use a filter to make the list shorter.")
		}
		if !s.limits.ok("write:"+itoa(id.User), 300, time.Hour) || len(ids) > 1 && !s.limits.ok("writemany:"+itoa(id.User), 10, time.Hour) {
			return nil, &Err{429, "slow_down", "You have sent many emails in the last hour. Try again later.", ""}
		}
		done, skipped, err := s.writeMail(r, id, &in, ids)
		if err != nil {
			return nil, err
		}
		s.audit(r, id, "sent", "emails", nil, M{"contacts": done})
		return M{"done": done, "skipped": skipped}, nil
	})
	h("GET /api/email/{id}", "contacts.view", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.oneMail(r, id, n)
	})
	h("DELETE /api/email/{id}", "contacts.edit", func(r *http.Request, id *Ident) (any, error) { // one that waits for its time
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		tag, err := s.DB.Sys.Exec(r.Context(), "DELETE FROM emails WHERE id=$1 AND company_id=$2 AND status='pending' AND attempts=0 AND kind IN ('personal','bulk') AND (by_user_id=$3 OR $4)", n, id.Company, id.User, id.Can("settings.edit"))
		if err == nil && tag.RowsAffected() == 0 {
			err = conflict("This email is on its way already, or somebody else wrote it.")
		}
		return nil, err
	})
	h("PUT /api/contacts/{id}/emails", "contacts.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct{ On bool }
		if err = body(r, &in); err != nil {
			return nil, err
		}
		return nil, s.agree(r.Context(), id.Company, id.because(""), func(tx pgx.Tx) error { return setWay(r.Context(), tx, n, "email", in.On, "team", "") })
	})
	stop := func(done bool) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			n, key, _ := strings.Cut(r.PathValue("key"), "-")
			var company string
			var co int64
			var off bool
			if !hmac.Equal([]byte(key), []byte(s.stopKey(atoi(n)))) || s.DB.Sys.QueryRow(r.Context(), "SELECT c.name,c.id,k.email_off_at IS NOT NULL FROM contacts k JOIN companies c ON c.id=k.company_id WHERE k.id=$1", atoi(n)).Scan(&company, &co, &off) != nil {
				http.Error(w, "This link does not exist.", 404)
				return nil
			}
			if done {
				if err := s.agree(r.Context(), co, s.visitor(r, "link", "", ""), func(tx pgx.Tx) error { return setWay(r.Context(), tx, atoi(n), "email", false, "customer", "") }); err != nil {
					return err
				}
				s.stopped(r.Context(), atoi(n), r.URL.Query().Get("c"))
				if !off {
					s.told(co, atoi(n), "email", false, "customer")
				}
			}
			h := w.Header()
			h.Set("Content-Type", "text/html; charset=utf-8")
			h.Set("Cache-Control", "no-store")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
			return stopPage.Execute(w, M{"Company": company, "Done": done, "More": strings.Replace(s.choiceLink(co, atoi(n)), s.site(co), "", 1) + map[bool]string{true: "?c=" + r.URL.Query().Get("c")}[landSlug.MatchString(r.URL.Query().Get("c"))]})
		}
	}
	s.public("GET /stop-emails/{key}", stop(false))
	s.public("POST /stop-emails/{key}", stop(true))
}

func (s *Server) oneMail(r *http.Request, id *Ident, n int64) (any, error) {
	var out json.RawMessage
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out, err = db.One(r.Context(), tx, `SELECT e.id,e.kind,e.to_email,e.cc,e.subject,e.body,e.status,e.error,e.created_at,e.sent_at,e.next_attempt_at,e.attempts,(SELECT name FROM users u WHERE u.id=e.by_user_id) AS by,ARRAY(SELECT f->>'name' FROM jsonb_array_elements(e.files) f) AS files,e.by_user_id=$2 AS mine
			FROM emails e WHERE e.id=$1 AND e.contact_id IS NOT NULL AND e.kind IN ('personal','bulk','automation','meeting')`, n, id.User)
		return
	})
	return out, err
}
