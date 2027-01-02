package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"html"
	"log/slog"
	"net/http"
	netmail "net/mail"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/haroon218/call-b/internal/mail"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// Emails wait in a table and go out in the background, over the mail server of the company or, when it has none, over that of the platform.

var mailHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`)

func init() {
	fields := func(own bool) []Field {
		l := []Field{f("name", "Name", "text").R().L(), f("host", "Mail server", "text").R().L().H("For example smtp.example.com. Your email service names it under SMTP."), f("port", "Port", "int").D(587).B(1, 65535).L(),
			f("security", "Encryption", "enum").E("starttls", "tls", "none").D("starttls").R().H("Port 587 usually needs starttls, port 465 tls."), f("username", "Sign-in name", "text"), f("password", "Password", "secret").H("Services with a second step at sign-in need an app password."),
			f("from_email", "Sender address", "email").R().L(), f("from_name", "Sender name", "text").H("Empty: the name of the company."), f("reply_to", "Answers go to", "email").H("Empty: the sender address."),
			f("main", "Main mail server", "bool").D(false).L().H("Sends everything that has no other server."), f("enabled", "Enabled", "bool").D(true).L()}
		if own {
			l = append(l, f("for_campaigns", "Use for email campaigns", "bool").D(false).H("Campaigns from an address of their own do not harm your invoices and answers when people complain."), f("day_limit", "Emails of campaigns in a day", "int").D(0).B(0, 10000000).H("0: no limit."),
				f("warm", "Start slowly", "bool").D(false).H("For a new address or server: 50 emails on the first day, then half as many more each day. Receivers do not trust somebody new who sends thousands at once."))
		}
		return append(l, f("back_host", "Mailbox for returned emails", "text").H("IMAP server of the sender address, for example imap.example.com. We read only the reports about emails that did not arrive. Empty: do not read."), f("back_port", "Port of the mailbox", "int").D(993).B(1, 65535), f("back_security", "Encryption of the mailbox", "enum").E("tls", "starttls", "none").D("tls"),
			f("back_username", "Sign-in name of the mailbox", "text"), f("back_password", "Password of the mailbox", "secret"), f("checked_at", "Tested", "ts").RO(), f("last_error", "Problem", "text").RO(), f("back_error", "Problem with the mailbox", "text").RO(), f("back_at", "Last returned email", "ts").RO())
	}
	log := []Field{f("created_at", "When", "ts").RO().L(), f("to_email", "To", "text").RO().L(), f("subject", "Subject", "text").RO().L(), f("kind", "Kind", "text").RO().L(), f("status", "Status", "enum").E("pending", "sent", "failed").RO().L(), f("error", "Problem", "text").RO().L(),
		f("attempts", "Tries", "int").RO(), f("sent_at", "Sent", "ts").RO(), f("body", "Text", "long").RO()}
	define(&Resource{Name: "mail_accounts", Label: "Mail servers", One: "mail server", Table: "mail_accounts", View: "settings.edit", Edit: "settings.edit", Where: "t.user_id IS NULL", Extra: "mail_way(t.token_id) AS way", Order: "t.main DESC,t.name", Empty: "Without your own mail server, emails go out over the server of the platform.", Fields: fields(true), Before: mailBefore, After: mailAfter})
	define(&Resource{Name: "platform_mail_accounts", Label: "Mail servers", One: "mail server", Table: "mail_accounts", Platform: true, Where: "t.company_id IS NULL", Order: "t.main DESC,t.name", Empty: "Add a mail server. Invitations and new passwords need it.", Fields: fields(false), Before: mailBefore, After: mailAfter})
	define(&Resource{Name: "emails", Label: "Sent emails", One: "email", Table: "emails", View: "settings.edit", Edit: "settings.edit", NoCreate: true, NoDelete: true, Search: []string{"to_email", "subject"}, Empty: "No email was sent yet.", Fields: log})
	define(&Resource{Name: "platform_emails", Label: "Sent emails", One: "email", Table: "emails", Platform: true, NoCreate: true, NoDelete: true, Search: []string{"to_email", "subject"}, Empty: "No email was sent yet.", Extra: "(SELECT c.name FROM companies c WHERE c.id=t.company_id) AS company", Where: "(t.company_id IS NULL OR t.shared)",
		Fields: slices.DeleteFunc(slices.Clone(log), func(f Field) bool { return f.Name == "body" })}) // what a company writes is not for the platform
}

// noToken ends the sign-in with Google or Microsoft when somebody enters a password in its place.
func noToken(h *hook, table string) error {
	if h.New || h.str("password") == "" {
		return nil
	}
	_, err := h.Tx.Exec(h.R.Context(), "UPDATE "+table+" SET token_id=NULL WHERE id=$1 AND token_id IS NOT NULL", h.Row)
	return err
}

func mailBefore(h *hook) error {
	h.together("mail_accounts", "host", "security", "port")
	_, given := h.Vals["host"]
	host := strings.ToLower(strings.TrimSpace(h.str("host")))
	if given {
		if !mailHost.MatchString(host) {
			return badField("host", "Enter only the name of the server, for example smtp.example.com")
		}
		h.Vals["host"] = host
	}
	if v, ok := h.Vals["back_host"]; ok && v != nil && fmt.Sprint(v) != "" {
		if v = strings.ToLower(strings.TrimSpace(fmt.Sprint(v))); !mailHost.MatchString(v.(string)) {
			return badField("back_host", "Enter only the name of the server, for example imap.example.com")
		}
		h.Vals["back_host"] = v
	}
	if h.str("back_security") == "none" && !h.S.Cfg.AllowPrivateHTTP {
		return badField("back_security", "Choose an encryption. Without it, anybody on the way could read your password.")
	}
	if h.str("security") == "none" && !h.ID.Super && !h.S.Cfg.AllowPrivateHTTP {
		return badField("security", "Choose an encryption. Without it, anybody on the way could read your password.")
	}
	for _, k := range []string{"from_email", "reply_to"} {
		if v := h.str(k); v != "" {
			a, err := mail.Address(v)
			if err != nil {
				return badField(k, "Enter one email address.")
			}
			h.Vals[k] = a
		}
	}
	if !h.New && given { // a saved password goes only to the server it was entered for
		var was string
		var has bool
		if err := h.Tx.QueryRow(h.R.Context(), "SELECT host,password_enc<>'' OR token_id IS NOT NULL FROM mail_accounts WHERE id=$1", h.Row).Scan(&was, &has); err != nil {
			return err
		}
		if has && was != host && h.str("password") == "" {
			return badField("password", "The server has changed. Enter the password again.")
		}
	}
	if err := noToken(h, "mail_accounts"); err != nil {
		return err
	}
	if v, ok := h.Vals["back_host"].(string); ok && !h.New {
		var was string
		var has bool
		if err := h.Tx.QueryRow(h.R.Context(), "SELECT back_host,back_password_enc<>'' FROM mail_accounts WHERE id=$1", h.Row).Scan(&was, &has); err != nil {
			return err
		}
		if has && was != v && v != "" && h.str("back_password") == "" {
			return badField("back_password", "The mailbox has changed. Enter its password again.")
		}
	}
	return nil
}

func mailAfter(h *hook) error {
	ctx := h.R.Context()
	same := "company_id IS NOT DISTINCT FROM (SELECT company_id FROM mail_accounts WHERE id=$1) AND user_id IS NULL"
	if h.str("main") == "true" {
		if _, err := h.Tx.Exec(ctx, "UPDATE mail_accounts SET main=false WHERE id<>$1 AND "+same, h.Row); err != nil {
			return err
		}
	}
	if h.str("for_campaigns") == "true" {
		if _, err := h.Tx.Exec(ctx, "UPDATE mail_accounts SET for_campaigns=false WHERE id<>$1 AND "+same, h.Row); err != nil {
			return err
		}
	}
	if _, err := h.Tx.Exec(ctx, "UPDATE mail_accounts SET warm_from=CASE WHEN warm THEN coalesce(warm_from,now()) END,back_next=now(),back_error='' WHERE id=$1", h.Row); err != nil {
		return err
	}
	_, err := h.Tx.Exec(ctx, "UPDATE mail_accounts SET main=true WHERE id=$1 AND NOT EXISTS (SELECT 1 FROM mail_accounts m WHERE m.main AND m."+strings.Replace(same, "AND user_id", "AND m.user_id", 1)+")", h.Row)
	return err
}

type mailFile struct {
	Name      string `json:"name"`
	Recording int64  `json:"recording,omitempty"`
	Media     int64  `json:"media,omitempty"`
	Calendar  string `json:"calendar,omitempty"` // the file itself
}

type outMail struct {
	Company, Account int64 // no company: from the platform
	Kind, To         string
	Subject, Text    string
	Button, Link     string
	Files            []mailFile
	User, Contact    int64
	Once             string // the same email never goes out twice
	CC               []string
	FromName, Reply  string
	By, Deal         int64     // who wrote it
	At               time.Time // not before
	ID, After        string    // the number of this email and of the one it answers
	Refs             []string
	Ticket, Person   int64
	Task             int64      // the reminder for when nobody answers
	HTML             string     // a ready page in place of the words
	Attach           []mailData // files that belong to this email alone
}

type mailData struct {
	Name string `json:"name"`
	Mime string `json:"mime"`
	Data []byte `json:"data"`
}

var errNoMail = errors.New("no mail server is set up")

// mailFrom finds the mail server for a company. Sign-in emails always may use the server of the platform.
func (s *Server) mailFrom(ctx context.Context, company int64, signIn bool) (id int64, shared bool, err error) {
	err = s.DB.Sys.QueryRow(ctx, `SELECT id,company_id IS NULL AND $1<>0 FROM mail_accounts WHERE enabled AND user_id IS NULL AND (company_id=$1 OR company_id IS NULL AND ($1=0 OR $2 OR (SELECT shared FROM mail_platform)))
		ORDER BY company_id IS NULL,main DESC,id LIMIT 1`, company, signIn).Scan(&id, &shared)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errNoMail
	}
	return
}

// mailFor is the server for one kind of email: campaigns may have their own.
func (s *Server) mailFor(ctx context.Context, company int64, kind string) (id int64, shared bool, err error) {
	if kind == "outreach" && company != 0 && s.DB.Sys.QueryRow(ctx, "SELECT id FROM mail_accounts WHERE company_id=$1 AND enabled AND user_id IS NULL AND for_campaigns LIMIT 1", company).Scan(&id) == nil {
		return id, false, nil
	}
	return s.mailFrom(ctx, company, kind == "invite" || kind == "reset" || kind == "security")
}

var errBlocked = errors.New("this address is blocked: emails came back, or the person called them spam")

// mail puts an email in the queue.
func (s *Server) mail(ctx context.Context, m outMail) error {
	to, err := mail.Address(m.To)
	if err != nil {
		return err
	}
	signIn, shared := m.Kind == "invite" || m.Kind == "reset" || m.Kind == "security", false
	if m.Account == 0 {
		if m.Account, shared, err = s.mailFor(ctx, m.Company, m.Kind); err != nil {
			return err
		}
	}
	status, problem := "pending", ""
	if m.Company != 0 && !signIn { // an address that does not exist gets nothing, somebody who called it spam gets no more offers
		var why string
		if s.DB.Sys.QueryRow(ctx, "SELECT why FROM mail_blocked WHERE company_id=$1 AND address=lower($2) AND why<>''", m.Company, to).Scan(&why) == nil {
			offer := m.Kind == "outreach" || m.Kind == "bulk" || m.Kind == "automation"
			if m.Kind == "outreach" {
				return errBlocked
			}
			if why == "returned" || offer {
				status, problem = "failed", "Not sent: "+errBlocked.Error()+"."
			}
		}
	}
	if shared && !signIn {
		var full bool
		if err = s.DB.Sys.QueryRow(ctx, "SELECT (SELECT count(*) FROM emails WHERE company_id=$1 AND shared AND created_at>now()-interval '1 day')>=day_limit FROM mail_platform", m.Company).Scan(&full); err != nil {
			return err
		}
		if full {
			return errors.New("the limit of emails over the mail server of the platform is reached for today")
		}
	}
	if m.Files == nil {
		m.Files = []mailFile{}
	}
	files, _ := json.Marshal(m.Files)
	if m.Attach == nil {
		m.Attach = []mailData{}
	}
	attach, _ := json.Marshal(m.Attach)
	link := ""
	if m.Link != "" {
		link = s.Box.Seal(m.Link)
	}
	subject := strings.Join(strings.Fields(m.Subject), " ")
	if r := []rune(subject); len(r) > 250 {
		subject = string(r[:250])
	}
	if m.CC == nil {
		m.CC = []string{}
	}
	if m.Refs == nil {
		m.Refs = []string{}
	}
	_, err = s.DB.Sys.Exec(ctx, `INSERT INTO emails(company_id,account_id,shared,kind,to_email,subject,body,button,link_enc,files,user_id,contact_id,once,cc,from_name,reply_to,by_user_id,deal_id,next_attempt_at,message_id,in_reply_to,refs,html,attached,ticket_id,person_id,status,error,task_id) VALUES(nullif($1,0),$2,$3,$4,$5,$6,$7,$8,$9,$10,nullif($11,0),nullif($12,0),nullif($13,''),$14,$15,$16,nullif($17,0),nullif($18,0),greatest($19,now()),$20,$21,$22,$23,$24,nullif($25,0),nullif($26::bigint,0),$27,$28,nullif($29::bigint,0)) ON CONFLICT DO NOTHING`,
		m.Company, m.Account, shared, m.Kind, to, subject, strings.ReplaceAll(m.Text, "\x00", ""), m.Button, link, files, m.User, m.Contact, m.Once, m.CC, m.FromName, m.Reply, m.By, m.Deal, m.At, m.ID, m.After, m.Refs, m.HTML, attach, m.Ticket, m.Person, status, problem, m.Task)
	if err == nil {
		select {
		case s.mailWake <- struct{}{}:
		default:
		}
	}
	return err
}

func (s *Server) mailAccount(ctx context.Context, id int64) (a mail.Account, company int64, enabled bool, err error) {
	var pw, name, email string
	var token *int64
	err = s.DB.Sys.QueryRow(ctx, "SELECT host,port,security,username,password_enc,from_name,from_email,reply_to,coalesce(company_id,0),enabled,token_id FROM mail_accounts WHERE id=$1", id).Scan(&a.Host, &a.Port, &a.Security, &a.User, &pw, &name, &email, &a.ReplyTo, &company, &enabled, &token)
	if err != nil {
		return
	}
	if token != nil {
		if a.Token, err = s.mailToken(ctx, *token); err != nil {
			err = mail.AccountError{Err: err}
			return
		}
	} else if pw != "" {
		if a.Password, err = s.Box.Open(pw); err != nil {
			return
		}
	}
	a.From = netmail.Address{Name: name, Address: email}
	if company != 0 { // an address that a customer typed in
		a.Dial = s.Out.Dial
	}
	a.Sign = s.signature(ctx, id)
	return
}

type waitingMail struct {
	ID, Company, Account            int64
	Kind, To, Subject, Body, Button string
	Link, MessageID, CompanyName    string
	Files                           []mailFile
	Attempts                        int
	CC                              []string
	FromName, Reply                 string
	Contact                         int64
	After                           string
	Refs                            []string
	HTML                            string
	Attach                          []mailData
}

func (s *Server) mailTick(ctx context.Context) {
	for {
		rows, err := s.DB.Sys.Query(ctx, `UPDATE emails e SET attempts=attempts+1,next_attempt_at=now()+interval '5 minutes' WHERE id = ANY(ARRAY(SELECT id FROM emails WHERE status='pending' AND next_attempt_at<=now() ORDER BY id LIMIT 20 FOR UPDATE SKIP LOCKED))
			RETURNING id,coalesce(company_id,0),coalesce(account_id,0),kind,to_email,subject,body,button,link_enc,message_id,coalesce((SELECT name FROM companies c WHERE c.id=e.company_id),''),files,attempts,cc,from_name,reply_to,coalesce(contact_id,0),in_reply_to,refs,html,attached`)
		if err != nil {
			slog.Error("emails", "err", err)
			return
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[waitingMail])
		if err != nil || len(list) == 0 {
			return
		}
		sem := make(chan struct{}, 5)
		for _, m := range list {
			sem <- struct{}{}
			go func() { defer safe.Catch(); defer func() { <-sem }(); s.mailOut(ctx, m) }()
		}
		for range cap(sem) {
			sem <- struct{}{}
		}
	}
}

func (s *Server) mailOut(ctx context.Context, m waitingMail) {
	ctx, stop := context.WithTimeout(ctx, 2*time.Minute)
	defer stop()
	err := func() error {
		if m.Account == 0 {
			return mail.Permanent{Err: errors.New("the mail server of this email was deleted")}
		}
		a, owner, on, err := s.mailAccount(ctx, m.Account)
		if err != nil {
			return err
		}
		if !on {
			return mail.Permanent{Err: errors.New("the mail server is switched off")}
		}
		if a.From.Name == "" || owner == 0 && m.CompanyName != "" { // over the server of the platform, but in the name of the company
			a.From.Name = first(m.CompanyName, a.From.Name, s.brand(ctx, 0).Name)
		}
		if m.FromName != "" { // a person writes
			a.From.Name = m.FromName
		}
		a.ReplyTo = first(m.Reply, a.ReplyTo)
		if m.MessageID == "" { // the same for every try, so that a second copy is recognised
			m.MessageID = mail.NewID(a.From.Address)
			if _, err = s.DB.Sys.Exec(ctx, "UPDATE emails SET message_id=$2 WHERE id=$1", m.ID, m.MessageID); err != nil {
				return err
			}
		}
		link := ""
		if m.Link != "" {
			if link, err = s.Box.Open(m.Link); err != nil {
				return mail.Permanent{Err: err}
			}
		}
		msg := mail.Message{ID: m.MessageID, To: []string{m.To}, Cc: m.CC, Subject: m.Subject, InReplyTo: m.After, References: m.Refs, Headers: map[string]string{}}
		typed := m.Kind == "personal" || m.Kind == "ticket" // a person wrote it
		if !typed {
			msg.Headers["Auto-Submitted"] = "auto-generated"
		}
		for _, f := range m.Files {
			if f.Calendar != "" {
				msg.Files = append(msg.Files, mail.File{Name: f.Name, Mime: "text/calendar; charset=utf-8", Data: []byte(f.Calendar)})
				continue
			}
			if f.Media != 0 {
				x, err := s.fileOf(ctx, m.Company, f.Media)
				if err != nil {
					return mail.Permanent{Err: errors.New("the file " + f.Name + " was deleted")}
				}
				b, err := os.ReadFile(s.mediaPath(x.Token))
				if err != nil {
					return err
				}
				msg.Files = append(msg.Files, mail.File{Name: x.Name, Mime: x.Mime, Data: b})
				continue
			}
			var path string
			if s.DB.Sys.QueryRow(ctx, "SELECT path FROM recordings WHERE id=$1 AND company_id=$2", f.Recording, m.Company).Scan(&path) == nil {
				if b, err := os.ReadFile(filepath.Join(s.Cfg.RecordingsDir, filepath.Clean("/"+path))); err == nil && len(b) < 15<<20 {
					msg.Files = append(msg.Files, mail.File{Name: f.Name, Mime: "audio/wav", Data: b})
				}
			}
		}
		for _, f := range m.Attach {
			msg.Files = append(msg.Files, mail.File{Name: f.Name, Mime: f.Mime, Data: f.Data})
		}
		body := m.Body
		if typed {
			msg.Text, msg.HTML = body+"\n", plainHTML(body)
			return mail.Send(ctx, a, msg, time.Now())
		}
		if off := s.stopLink(m.Kind, m.Contact); off != "" {
			body += "\n\nNo more of these emails: " + off
			msg.Headers["List-Unsubscribe"], msg.Headers["List-Unsubscribe-Post"] = "<"+off+">", "List-Unsubscribe=One-Click"
		}
		b := s.brand(ctx, m.Company)
		if own := s.site(m.Company); own != s.Cfg.PublicURL { // links lead to the address of the company
			body, link, m.HTML = strings.ReplaceAll(body, s.Cfg.PublicURL+"/", own+"/"), strings.ReplaceAll(link, s.Cfg.PublicURL+"/", own+"/"), strings.ReplaceAll(m.HTML, s.Cfg.PublicURL+"/", own+"/")
		}
		logo := ""
		if b.Logo != "" {
			logo = s.site(m.Company) + b.Logo
		}
		msg.Text, msg.HTML = mailText(body, m.Button, link), mailFrame(first(b.Customer, m.CompanyName), logo, b.onLight(), body, m.Button, link)
		if m.HTML != "" {
			msg.HTML = m.HTML
		}
		return mail.Send(ctx, a, msg, time.Now())
	}()
	var final mail.Permanent
	var acc mail.AccountError
	broken := errors.As(err, &acc)
	switch {
	case err == nil:
		_, err = s.DB.Sys.Exec(ctx, "UPDATE emails SET status='sent',sent_at=now(),error='',link_enc='',attached='[]' WHERE id=$1", m.ID)
		s.DB.Sys.Exec(ctx, "UPDATE mail_accounts SET last_error='' WHERE id=$1 AND last_error<>''", m.Account)
	case errors.As(err, &final) && !broken || m.Attempts > len(backoff): // a wrong password can be corrected, a wrong address cannot
		_, err = s.DB.Sys.Exec(ctx, "UPDATE emails SET status='failed',error=$2,link_enc='',attached='[]' WHERE id=$1", m.ID, shortErr(err))
	default:
		if broken {
			s.DB.Sys.Exec(ctx, "UPDATE mail_accounts SET last_error=$2 WHERE id=$1", m.Account, shortErr(err))
		}
		_, err = s.DB.Sys.Exec(ctx, "UPDATE emails SET error=$2,next_attempt_at=now()+make_interval(secs=>$3) WHERE id=$1", m.ID, shortErr(err), backoff[m.Attempts-1].Seconds())
	}
	if err != nil {
		slog.Error("emails", "err", err)
	}
	var none mail.GoneError
	if errors.As(final.Err, &none) && len(m.CC) == 0 { // the server said at once that nobody has this address
		if _, err := s.wentBack(context.WithoutCancel(ctx), returnedMail{Company: m.Company, IDs: []string{m.MessageID}, Returned: mail.Returned{Address: m.To, Hard: true, Why: none.Error()}}); err != nil {
			slog.Error("emails", "err", err)
		}
	}
	s.changed("emails", m.Company)
	if m.Kind == "personal" {
		s.changed("mail_in", m.Company) // the conversation with the contact
	}
}

func shortErr(err error) string {
	t := strings.ReplaceAll(strings.ToValidUTF8(err.Error(), ""), "\x00", "")
	if r := []rune(t); len(r) > 400 {
		t = string(r[:400])
	}
	return t
}

func mailText(body, button, link string) string {
	body = boldText.ReplaceAllString(body, "$1")
	if link != "" {
		body += "\n\n" + first(button, "Open") + ":\n" + link
	}
	return body + "\n"
}

// mailHTML sets the same words in a quiet frame that every mail program shows.
func mailHTML(from, body, button, link string) string {
	return mailFrame(from, "", "#1d4ed8", body, button, link)
}

// mailWords shows **bold** words and makes links clickable. Everything else stays text.
func mailWords(p, accent string) string {
	plain := func(t string) string {
		return strings.ReplaceAll(boldText.ReplaceAllString(html.EscapeString(t), "<b>$1</b>"), "\n", "<br>")
	}
	var b strings.Builder
	at := 0
	for _, m := range webLink.FindAllStringIndex(p, -1) {
		l := html.EscapeString(p[m[0]:m[1]])
		b.WriteString(plain(p[at:m[0]]) + `<a href="` + l + `" style="color:` + accent + `">` + l + `</a>`)
		at = m[1]
	}
	return b.String() + plain(p[at:])
}

// mailFrame wears the logo and the colour of a brand.
func mailFrame(from, logo, accent, body, button, link string) string {
	var b strings.Builder
	head := html.EscapeString(from)
	if logo != "" {
		head = `<img src="` + html.EscapeString(logo) + `" alt="` + head + `" height="40" style="height:40px;max-width:220px;display:block">`
	}
	b.WriteString(`<!doctype html><html><body style="margin:0;padding:28px 12px;background:#f3f5f9;font-family:Segoe UI,Helvetica,Arial,sans-serif;color:#16203a"><table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr><td align="center"><table role="presentation" width="560" cellpadding="0" cellspacing="0" style="max-width:560px;width:100%;background:#ffffff;border:1px solid #dfe4ee;border-radius:8px"><tr><td style="padding:22px 28px 0;font-size:15px;font-weight:600">` + head + `</td></tr><tr><td style="padding:10px 28px 26px;font-size:15px;line-height:1.55">`)
	for _, p := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			b.WriteString(`<p style="margin:12px 0">` + mailWords(p, accent) + `</p>`)
		}
	}
	if link != "" {
		l := html.EscapeString(link)
		b.WriteString(`<p style="margin:22px 0 12px"><a href="` + l + `" style="display:inline-block;background:` + accent + `;color:#ffffff;text-decoration:none;font-weight:600;padding:11px 20px;border-radius:6px">` + html.EscapeString(first(button, "Open")) + `</a></p><p style="margin:12px 0;font-size:12.5px;color:#5b6784;word-break:break-all">` + l + `</p>`)
	}
	b.WriteString(`</td></tr></table></td></tr></table></body></html>`)
	return b.String()
}

// ── sign-in emails ──

// passwordLink makes a link with which one person chooses a password. Older links of the person stop working.
func (s *Server) passwordLink(ctx context.Context, user int64, purpose string) error {
	var email, name, company string
	var co int64
	if err := s.DB.Sys.QueryRow(ctx, "SELECT u.email,u.name,coalesce(u.company_id,0),coalesce(c.name,'') FROM users u LEFT JOIN companies c ON c.id=u.company_id WHERE u.id=$1 AND u.status='active'", user).Scan(&email, &name, &co, &company); err != nil {
		return err
	}
	if _, _, err := s.mailFrom(ctx, co, true); err != nil {
		return err
	}
	life, token := 7*24*time.Hour, secure.Token(32)
	panel := s.panelLook(ctx, co).Name
	m := outMail{Company: co, Kind: purpose, To: email, User: user, Subject: "Your sign-in for " + first(company, panel), Button: "Choose a password", Link: s.panelSite(ctx, co) + "/set-password#" + token,
		Text: "Hello " + name + ",\n\nyou can now work in the panel of " + first(company, panel) + ". Choose your own password first. You sign in with this email address.\n\nThe link works once, for 7 days."}
	if purpose == "reset" {
		life = time.Hour
		m.Subject, m.Text = "Choose a new password", "Hello "+name+",\n\nsomebody asked for a new password for this email address. The link works once, for one hour.\n\nIf it was not you, do nothing. Your password stays as it is."
	}
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM password_links WHERE user_id=$1", user); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO password_links(token_hash,user_id,purpose,expires_at) VALUES($1,$2,$3,$4)", secure.SHA(token), user, purpose, time.Now().Add(life))
		return err
	})
	if err != nil {
		return err
	}
	return s.mail(ctx, m)
}

func (s *Server) forgot(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Email string }
	if err := body(r, &in); err != nil {
		return err
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if !s.limits.ok("forgot:"+s.ip(r), 20, 15*time.Minute) {
		return &Err{429, "slow_down", "Too many attempts. Wait a few minutes and try again.", ""}
	}
	if _, err := mail.Address(email); err != nil {
		return badField("email", "Enter your full email address, such as name@company.com.")
	}
	// The answer and its time are the same whether the address is known or not.
	if s.limits.ok("forgot:"+email, 3, time.Hour) {
		go func() {
			defer safe.Catch()

			ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
			defer stop()
			var user int64
			if s.DB.Sys.QueryRow(ctx, "SELECT id FROM users WHERE lower(email)=$1 AND status='active'", email).Scan(&user) == nil {
				if err := s.passwordLink(ctx, user, "reset"); err != nil {
					slog.Error("password email", "err", err)
				}
			}
		}()
	}
	writeJSON(w, 200, M{"ok": true})
	return nil
}

var errLink = &Err{410, "link", "This link was used already or is too old. Ask for a new one.", ""}

func (s *Server) linkOwner(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Token string }
	if err := body(r, &in); err != nil {
		return err
	}
	if !s.limits.ok("link:"+s.ip(r), 60, 15*time.Minute) {
		return &Err{429, "slow_down", "Too many attempts. Wait a few minutes and try again.", ""}
	}
	var email, purpose string
	if s.DB.Sys.QueryRow(r.Context(), "SELECT u.email,l.purpose FROM password_links l JOIN users u ON u.id=l.user_id WHERE l.token_hash=$1 AND l.used_at IS NULL AND l.expires_at>now() AND u.status='active'", secure.SHA(in.Token)).Scan(&email, &purpose) != nil {
		return errLink
	}
	writeJSON(w, 200, M{"email": email, "purpose": purpose})
	return nil
}

func (s *Server) linkPassword(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Token, Password string }
	if err := body(r, &in); err != nil {
		return err
	}
	if !s.limits.ok("link:"+s.ip(r), 60, 15*time.Minute) {
		return &Err{429, "slow_down", "Too many attempts. Wait a few minutes and try again.", ""}
	}
	if p := secure.PasswordProblem(in.Password); p != "" {
		return badField("password", p)
	}
	ctx := r.Context()
	var user int64
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "UPDATE password_links l SET used_at=now() FROM users u WHERE l.token_hash=$1 AND l.used_at IS NULL AND l.expires_at>now() AND u.id=l.user_id AND u.status='active' RETURNING l.user_id", secure.SHA(in.Token)).Scan(&user); err != nil {
			return errLink
		}
		_, err := tx.Exec(ctx, "UPDATE users SET password_hash=$2,must_change_password=false,failed_logins=0,locked_until=NULL WHERE id=$1", user, secure.HashPassword(in.Password))
		return err
	})
	if err != nil {
		return err
	}
	s.dropUser(ctx, user) // signs out every device
	if id, err := s.loadIdent(ctx, user); err == nil {
		s.audit(r, id, "password_changed", "user", user, M{"by": "email link"})
	}
	writeJSON(w, 200, M{"ok": true})
	return nil
}

func (s *Server) userLink(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var perms []string
	var seen bool
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), "SELECT coalesce(r.permissions,'{}'),u.last_login_at IS NOT NULL FROM users u LEFT JOIN roles r ON r.id=u.role_id WHERE u.id=$1 AND u.status='active' AND u.client_id IS NULL", n).Scan(&perms, &seen)
	})
	if err != nil {
		return nil, notFound()
	}
	if !id.outside() && !hasAll(id, perms) {
		return nil, &Err{403, "forbidden", "This person has more access than you, so you cannot change their account.", ""}
	}
	if err = s.passwordLink(r.Context(), n, map[bool]string{true: "reset", false: "invite"}[seen]); errors.Is(err, errNoMail) {
		return nil, conflict("No mail server is set up yet, so no email can be sent.")
	}
	if err == nil {
		s.audit(r, id, "sent a password link", "users", n, nil)
	}
	return nil, err
}

// ── calls that nobody took ──

// mailCall tells people by email about a voicemail or a missed call: the owner of the phone if they want it, and the addresses of a queue or ring group.
func (s *Server) mailCall(ctx context.Context, company int64, data []byte) {
	var ev struct {
		ID        int64
		Direction string
		Result    string
	}
	if json.Unmarshal(data, &ev) != nil || ev.Direction != "inbound" || ev.Result == "answered" || ev.Result == "blocked" {
		return
	}
	var from, to, name, zone, queue string
	var at time.Time
	var rec, ext int64
	var secs int
	var contact *int64
	var lists []string
	err := s.DB.Sys.QueryRow(ctx, `SELECT c.from_number,c.to_number,coalesce(k.name,''),co.timezone,c.started_at,c.contact_id,coalesce(q.name,''),coalesce(v.id,0),coalesce(v.seconds,0)::int,coalesce(v.extension_id,CASE WHEN n.dest_type='extension' THEN n.dest_id END,0),
		coalesce(q.notify_emails,'{}')||coalesce((SELECT g.notify_emails FROM call_events e JOIN ring_groups g ON g.company_id=c.company_id AND g.name=e.detail->>'group' WHERE e.call_id=c.id AND e.type='missed' ORDER BY e.id DESC LIMIT 1),'{}')
		FROM calls c JOIN companies co ON co.id=c.company_id LEFT JOIN contacts k ON k.id=c.contact_id LEFT JOIN queues q ON q.id=c.queue_id LEFT JOIN LATERAL (SELECT * FROM recordings r WHERE r.call_id=c.id AND r.kind='voicemail' ORDER BY r.id DESC LIMIT 1) v ON true
		LEFT JOIN numbers n ON n.company_id=c.company_id AND n.number=c.to_number WHERE c.id=$1 AND c.company_id=$2 AND c.connected_at IS NULL`, ev.ID, company).Scan(&from, &to, &name, &zone, &at, &contact, &queue, &rec, &secs, &ext, &lists)
	if err != nil {
		return
	}
	mailbox := rec != 0
	if mailbox && s.voicemailOut(ctx, company, rec) {
		return // voicemailTick comes back with the text
	}
	if ext != 0 {
		var email string
		var user int64
		var want, withFile bool
		if s.DB.Sys.QueryRow(ctx, "SELECT u.id,u.email,coalesce((u.prefs->'notify'->>$2)::boolean,$2='voicemail'),coalesce((u.prefs->'notify'->>'sound')::boolean,true) FROM extensions x JOIN users u ON u.id=x.user_id AND u.status='active' WHERE x.id=$1", ext, map[bool]string{true: "voicemail", false: "missed"}[mailbox]).Scan(&user, &email, &want, &withFile) == nil && want {
			s.mailCallTo(ctx, company, ev.ID, rec, email, from, to, name, queue, zone, at, secs, contact, user, withFile)
		}
	}
	for _, l := range lists {
		s.mailCallTo(ctx, company, ev.ID, rec, l, from, to, name, queue, zone, at, secs, contact, 0, true)
	}
}

func (s *Server) mailCallTo(ctx context.Context, company, call, rec int64, email, from, to, name, queue, zone string, at time.Time, secs int, contact *int64, user int64, withFile bool) {
	if l, err := time.LoadLocation(zone); err == nil {
		at = at.In(l)
	}
	who := from
	if name != "" {
		who = name + " (" + from + ")"
	}
	m := outMail{Company: company, Kind: "missed", To: email, User: user, Contact: deref(contact), Subject: "Missed call from " + first(name, from), Button: "Open missed calls", Link: s.Cfg.PublicURL + "/missed", Once: fmt.Sprintf("call:%d:%s", call, strings.ToLower(email)),
		Text: "Nobody took this call.\n\nFrom: " + who + "\nTo: " + to + "\nWhen: " + at.Format("Monday, 2 January 2006, 15:04")}
	if rec != 0 {
		m.Kind, m.Subject, m.Button, m.Link = "voicemail", "Voicemail from "+first(name, from), "Open voicemail", s.Cfg.PublicURL+"/voicemail"
		m.Text = strings.Replace(m.Text, "Nobody took this call.", "There is a new message for you.", 1) + fmt.Sprintf("\nLength: %d:%02d", secs/60, secs%60)
		var words, gist, back string
		var urgent bool
		s.DB.Sys.QueryRow(ctx, "SELECT words,gist,call_back,urgent FROM recordings WHERE id=$1", rec).Scan(&words, &gist, &back, &urgent)
		if urgent {
			m.Subject = "Urgent: " + strings.ToLower(m.Subject[:1]) + m.Subject[1:]
		}
		if back != "" {
			m.Text += "\nCall back: " + back
		}
		if gist != "" {
			m.Text = gist + "\n\n" + m.Text
		}
		if words != "" {
			m.Text += "\n\nWhat was said:\n" + words
		}
		if withFile {
			m.Files = []mailFile{{Name: "voicemail-" + at.Format("2006-01-02-1504") + ".wav", Recording: rec}}
			m.Text += "\n\nThe message is attached."
		}
	}
	if queue != "" {
		m.Text += "\nQueue: " + queue
	}
	if err := s.mail(ctx, m); err != nil && !errors.Is(err, errNoMail) {
		slog.Warn("email about a call", "company", company, "err", err)
	}
}

// taskMails reminds people of a task at the time it is due.
func (s *Server) taskMails(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `SELECT t.id,t.company_id,t.title,t.notes,coalesce(k.name,''),coalesce(k.phone,''),u.id,u.email,extract(epoch FROM t.due_at)::bigint FROM tasks t JOIN users u ON u.id=t.assignee_id AND u.status='active' JOIN companies c ON c.id=t.company_id AND c.status IN ('active','trial') LEFT JOIN contacts k ON k.id=t.contact_id
		WHERE t.done_at IS NULL AND t.due_at BETWEEN now()-interval '30 minutes' AND now() AND u.prefs->'notify'->>'task'='true' AND NOT EXISTS (SELECT 1 FROM emails e WHERE e.once='task:'||t.id||':'||extract(epoch FROM t.due_at)::bigint) LIMIT 500`)
	if err != nil {
		slog.Error("task emails", "err", err)
		return
	}
	type due struct {
		ID, Company               int64
		Title, Notes, Name, Phone string
		User                      int64
		Email                     string
		At                        int64
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[due])
	if err != nil {
		slog.Error("task emails", "err", err)
		return
	}
	for _, t := range list {
		text := t.Title
		if t.Name != "" {
			text += "\n\nContact: " + strings.TrimSpace(t.Name+" "+t.Phone)
		}
		if t.Notes != "" {
			text += "\n\n" + t.Notes
		}
		if err := s.mail(ctx, outMail{Company: t.Company, Kind: "task", To: t.Email, User: t.User, Subject: "Due now: " + t.Title, Text: text, Button: "Open tasks", Link: s.Cfg.PublicURL + "/tasks", Once: fmt.Sprintf("task:%d:%d", t.ID, t.At)}); err != nil && !errors.Is(err, errNoMail) {
			slog.Warn("task email", "err", err)
		}
	}
}

// emailList checks a list of addresses.
func emailList(h *hook, key string) error {
	v, ok := h.Vals[key].(string)
	if !ok {
		return nil
	}
	var l []string
	if json.Unmarshal([]byte(v), &l) != nil || len(l) > 20 {
		return badField(key, "Add at most 20 addresses.")
	}
	for i, x := range l {
		a, err := mail.Address(x)
		if err != nil {
			return badField(key, x+" is not an email address.")
		}
		l[i] = a
	}
	b, _ := json.Marshal(l)
	h.Vals[key] = string(b)
	return nil
}

// mailProblem says what an email step still needs.
func (a action) mailProblem() error {
	switch {
	case a.Type == "robo_call" && a.Outreach == 0:
		return errors.New("choose what is sent")
	case a.Type == "send_sms" && (strings.TrimSpace(a.Text) == "" || len(a.Text) > 5000):
		return errors.New("write the text of the SMS")
	case a.Type == "send_push" && (strings.TrimSpace(a.Subject) == "" || utf8.RuneCountInString(a.Subject) > 120 || utf8.RuneCountInString(a.Text) > 500):
		return errors.New("write a title for the notification of at most 120 characters, and a text of at most 500")
	case a.Type == "send_push" && a.URL != "" && !okLink.MatchString(strings.TrimSpace(a.URL)):
		return errors.New("the address of the notification starts with https://")
	case a.Type == "send_telegram" && (strings.TrimSpace(a.Text) == "" || utf8.RuneCountInString(a.Text) > 4000 || utf8.RuneCountInString(a.Subject) > 60):
		return errors.New("write the Telegram message of at most 4000 characters, and at most 60 on the button")
	case a.Type == "send_telegram" && (a.URL != "" && !okLink.MatchString(strings.TrimSpace(a.URL)) || (a.URL == "") != (strings.TrimSpace(a.Subject) == "")):
		return errors.New("the button in Telegram needs words and an address that starts with https://")
	case a.Type == "send_video" && (!slices.Contains([]string{"", "email", "sms", "chat"}, a.Way) || utf8.RuneCountInString(a.Text) > 1000 || utf8.RuneCountInString(a.Subject) > 120 || a.Hours < 0 || a.Hours > 24*90):
		return errors.New("choose how the link goes out, and write at most 1000 characters")
	case a.Type == "start_project" && a.Kind == 0:
		return errors.New("choose a project template")
	case a.Type == "start_project" && (a.Days < 0 || a.Days > 365 || utf8.RuneCountInString(a.Text) > 200):
		return errors.New("choose at most 365 days, and write at most 200 letters")
	case a.Type == "plan_visit" && (a.Days < 0 || a.Days > 365 || utf8.RuneCountInString(a.Text) > 300):
		return errors.New("choose at most 365 days, and write at most 300 letters")
	case a.Type == "send_fax" && (utf8.RuneCountInString(a.Text) > 3000 || utf8.RuneCountInString(a.Subject) > 120):
		return errors.New("write at most 3000 letters on the cover page, and a title of at most 120")
	case a.Type == "send_fax" && strings.TrimSpace(a.Text) == "" && a.Way != "paper":
		return errors.New("write the text of the fax, or send the document of the event")
	case a.Type == "send_fax" && a.To == "address" && strings.TrimSpace(a.Address) == "":
		return errors.New("enter the number that gets the fax")
	case a.Type == "send_sms" && a.To == "address" && strings.TrimSpace(a.Address) == "":
		return errors.New("enter the number that gets the SMS")
	}
	if a.Type != "send_email" {
		return nil
	}
	if strings.TrimSpace(a.Subject) == "" || strings.TrimSpace(a.Text) == "" || len(a.Text) > 20000 {
		return errors.New("write a subject and a text for the email")
	}
	switch a.To {
	case "contact":
	case "person":
		if a.User == 0 {
			return errors.New("choose who gets the email")
		}
	case "address":
		if _, err := mail.Address(a.Address); err != nil {
			return errors.New("enter one email address")
		}
	default:
		return errors.New("choose who gets the email")
	}
	return nil
}

// ── panel ──

func (s *Server) mailRoutes() {
	s.public("GET /api/auth/options", func(w http.ResponseWriter, r *http.Request) error {
		_, _, err := s.mailFrom(r.Context(), 0, true)
		writeJSON(w, 200, M{"reset": err == nil})
		return nil
	})
	s.public("POST /api/auth/forgot", s.forgot)
	s.public("POST /api/auth/link", s.linkOwner)
	s.public("POST /api/auth/link/password", s.linkPassword)
	s.handle("POST /api/users/{id}/link", "users.edit", s.userLink)
	s.handle("GET /api/mail/state", "settings.edit", func(r *http.Request, id *Ident) (any, error) {
		return db1(r.Context(), s, `SELECT exists(SELECT 1 FROM mail_accounts WHERE company_id=$1 AND enabled AND user_id IS NULL) AS own,p.shared AND a.id IS NOT NULL AS shared,coalesce(a.from_email,'') AS platform_from,p.day_limit,
			(SELECT count(*) FROM emails WHERE company_id=$1 AND shared AND created_at>now()-interval '1 day') AS used,(SELECT count(*) FROM emails WHERE company_id=$1 AND status='pending' AND attempts>0) AS stuck
			FROM mail_platform p LEFT JOIN LATERAL (SELECT id,from_email FROM mail_accounts WHERE company_id IS NULL AND enabled ORDER BY main DESC,id LIMIT 1) a ON true`, id.Company)
	})
	s.handle("GET /api/platform/mail", "super", func(r *http.Request, _ *Ident) (any, error) {
		return db1(r.Context(), s, "SELECT shared,day_limit,(SELECT count(*) FROM emails WHERE created_at>now()-interval '1 day' AND (company_id IS NULL OR shared)) AS today,(SELECT count(*) FROM emails WHERE status='pending' AND attempts>0 AND (company_id IS NULL OR shared)) AS stuck FROM mail_platform")
	})
	s.handle("PUT /api/platform/mail", "super", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			Shared   bool `json:"shared"`
			DayLimit int  `json:"day_limit"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.DayLimit < 1 || in.DayLimit > 1000000 {
			return nil, badField("day_limit", "Between 1 and 1,000,000 emails.")
		}
		_, err := s.DB.Sys.Exec(r.Context(), "UPDATE mail_platform SET shared=$1,day_limit=$2", in.Shared, in.DayLimit)
		s.audit(r, id, "changed", "mail_platform", nil, M{"shared": in.Shared, "day_limit": in.DayLimit})
		return nil, err
	})
	test := func(own bool) handler {
		return func(r *http.Request, id *Ident) (any, error) {
			n, err := pathID(r, "id")
			if err != nil {
				return nil, err
			}
			var in struct{ To string }
			if err = body(r, &in); err != nil {
				return nil, err
			}
			to, err := mail.Address(first(in.To, id.Email))
			if err != nil {
				return nil, badField("to", "Enter one email address.")
			}
			if !s.limits.ok("mailtest:"+itoa(id.User), 15, 10*time.Minute) {
				return nil, &Err{429, "slow_down", "Too many tests. Wait a few minutes and try again.", ""}
			}
			ctx, stop := context.WithTimeout(r.Context(), 25*time.Second)
			defer stop()
			a, company, _, err := s.mailAccount(ctx, n)
			if err != nil || own && company != id.Company || !own && company != 0 {
				return nil, notFound()
			}
			who := s.brand(ctx, 0).Name
			if own {
				s.DB.Sys.QueryRow(ctx, "SELECT name FROM companies WHERE id=$1", id.Company).Scan(&who)
			}
			a.From.Name = first(a.From.Name, who)
			text := "This is a test. Your mail server works."
			err = mail.Send(ctx, a, mail.Message{ID: mail.NewID(a.From.Address), To: []string{to}, Subject: "Test from " + who, Text: text + "\n", HTML: mailHTML(who, text, "", "")}, time.Now())
			problem := ""
			if err != nil {
				problem = shortErr(err)
			}
			s.DB.Sys.Exec(r.Context(), "UPDATE mail_accounts SET checked_at=now(),last_error=$2 WHERE id=$1", n, problem)
			if err == nil { // what was waiting for a working server goes out now
				s.DB.Sys.Exec(r.Context(), "UPDATE emails SET next_attempt_at=now() WHERE account_id=$1 AND status='pending'", n)
			}
			return M{"to": to, "problem": problem}, nil
		}
	}
	s.handle("POST /api/mail/accounts/{id}/test", "settings.edit", test(true))
	s.handle("POST /api/platform/mail/accounts/{id}/test", "super", test(false))
	again := func(own bool) handler {
		return func(r *http.Request, id *Ident) (any, error) {
			n, err := pathID(r, "id")
			if err != nil {
				return nil, err
			}
			var kind, status string
			var co int64
			var user *int64
			var from int64
			if s.DB.Sys.QueryRow(r.Context(), "SELECT kind,status,coalesce(company_id,0),user_id,coalesce((SELECT a.id FROM mail_accounts a WHERE a.id=emails.account_id AND a.user_id IS NOT NULL AND a.enabled),0) FROM emails WHERE id=$1 AND (company_id IS NULL OR shared OR $2)", n, own).Scan(&kind, &status, &co, &user, &from) != nil || own && co != id.Company {
				return nil, notFound()
			}
			if status == "sent" {
				return nil, conflict("This email was sent already.")
			}
			if kind == "invite" || kind == "reset" {
				return nil, conflict("This email had a link that works once. Send the person a new link under People.")
			}
			account, shared, err := from, false, error(nil)
			if from == 0 {
				account, shared, err = s.mailFrom(r.Context(), co, false)
			}
			if err != nil {
				return nil, conflict("No mail server is set up yet, so no email can be sent.")
			}
			_, err = s.DB.Sys.Exec(r.Context(), "UPDATE emails SET status='pending',attempts=0,next_attempt_at=now(),error='',account_id=$2,shared=$3 WHERE id=$1", n, account, shared)
			select {
			case s.mailWake <- struct{}{}:
			default:
			}
			return nil, err
		}
	}
	s.handle("POST /api/mail/{id}/again", "settings.edit", again(true))
	s.handle("POST /api/platform/mail/{id}/again", "super", again(false))
}
