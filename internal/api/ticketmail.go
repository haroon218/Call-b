package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/mail"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// Emails that become tickets, and the emails that answer them.

const mailMax = 25 << 20

func init() {
	define(&Resource{Name: "ticket_boxes", Label: "Support mailboxes", One: "mailbox", Table: "ticket_boxes", Module: "crm", View: "settings.edit", Edit: "settings.edit", Order: "t.name", Empty: "Connect the address that your customers write to. Every new email becomes a ticket.",
		Extra: "mail_way(t.token_id) AS way,t.last_error,t.looked_at,t.token,(SELECT count(*) FROM tickets x WHERE x.box_id=t.id AND x.created_at>now()-interval '30 days') AS month",
		Fields: []Field{f("name", "Name", "text").R().L(), f("address", "Email address", "email").R().L().H("The address that customers write to. Answers come back to it."), f("how", "How emails get here", "enum").E("imap", "forward").D("imap").L(),
			f("host", "IMAP server", "text").When("how=imap").H("For example imap.example.com"), f("security", "Encryption", "enum").E("tls", "starttls", "none").D("tls").When("how=imap"), f("port", "Port", "int").D(993).B(1, 65535).When("how=imap").H("Usually 993 with TLS, 143 with STARTTLS."), f("username", "User name", "text").When("how=imap"), f("password", "Password", "secret").When("how=imap").H("Many mail services want an app password here."), f("folder", "Folder", "text").D("INBOX").When("how=imap"), f("seen", "Mark emails as read when they became a ticket", "bool").D(true).When("how=imap"),
			f("mail_account_id", "Send answers over", "ref").To("mail_accounts").H("Empty: your main mail server."), f("kind_id", "Category", "ref").To("ticket_kinds").L(), f("team_id", "Team", "ref").To("ticket_teams").L(), f("ignore", "Never make tickets for these senders", "tags").D([]string{}).H("Addresses, or whole domains such as example.com"), f("enabled", "On", "bool").D(true).L(), f("last_mail_at", "Last email", "ts").RO().L()},
		Before: func(h *hook) error {
			h.together("ticket_boxes", "how", "host", "port", "security", "username", "folder")
			if a, ok := h.Vals["address"].(string); ok {
				x, err := mail.Address(a)
				if err != nil {
					return badField("address", "Enter a full email address.")
				}
				h.Vals["address"] = strings.ToLower(x)
			}
			if h.str("how") == "imap" {
				host := strings.ToLower(strings.TrimSpace(h.str("host")))
				if !mailHost.MatchString(host) {
					return badField("host", "Enter only the name of the server, for example imap.example.com")
				}
				if _, ok := h.Vals["host"]; ok {
					h.Vals["host"] = host
				}
				if h.str("security") == "none" && !h.S.Cfg.AllowPrivateHTTP {
					return badField("security", "Choose an encryption. Without it, anybody on the way could read your password.")
				}
				if h.str("username") == "" {
					return badField("username", "Enter the user name of the mailbox.")
				}
				if h.New && h.str("password") == "" {
					return badField("password", "Enter the password of the mailbox.")
				}
				if !h.New && h.str("password") == "" { // a right of Google or Microsoft goes only to their server
					var other bool
					if err := h.Tx.QueryRow(h.R.Context(), "SELECT token_id IS NOT NULL AND (host<>$2 OR username<>$3) FROM ticket_boxes WHERE id=$1", h.Row, h.str("host"), h.str("username")).Scan(&other); err != nil {
						return err
					} else if other {
						return badField("password", "This is another mailbox. Enter its password.")
					}
				}
			}
			return noToken(h, "ticket_boxes")
		},
		After: func(h *hook) error {
			// Another mailbox has other numbers. A new password is tried at once.
			q := "UPDATE ticket_boxes SET tries=0,last_error='',next_at=now() WHERE id=$1"
			for _, k := range []string{"host", "username", "folder"} {
				if _, ok := h.Vals[k]; ok {
					q = "UPDATE ticket_boxes SET tries=0,last_error='',next_at=now(),validity=0,next_uid=0 WHERE id=$1"
				}
			}
			_, err := h.Tx.Exec(h.R.Context(), q, h.Row)
			return err
		},
		Done: func(h *hook) error {
			select {
			case h.S.boxWake <- struct{}{}:
			default:
			}
			return nil
		}})
}

// ── reading mailboxes ──

type mailBox struct {
	ID, Company                                         int64
	Address, Host, Security, User, Password, Folder, Co string
	Port                                                int
	Seen                                                bool
	Ignore                                              []string
	Validity, Next                                      int64
	Tries                                               int
	Name                                                string
	Token                                               int64
}

const boxCols = "b.id,b.company_id,b.address,b.host,b.security,b.username,b.password_enc,b.folder,(SELECT c.name FROM companies c WHERE c.id=b.company_id),b.port,b.seen,b.ignore,b.validity,b.next_uid,b.tries,b.name,coalesce(b.token_id,0)"

func (s *Server) boxTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `UPDATE ticket_boxes b SET next_at=now()+interval '10 minutes' WHERE b.id = ANY(ARRAY(SELECT x.id FROM ticket_boxes x JOIN companies c ON c.id=x.company_id AND c.status IN ('active','trial') AND 'crm'=ANY(c.modules) WHERE x.enabled AND x.how='imap' AND x.next_at<=now() ORDER BY x.next_at LIMIT 50 FOR UPDATE OF x SKIP LOCKED)) RETURNING `+boxCols)
	if err != nil {
		slog.Error("mailboxes", "err", err)
		return
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[mailBox])
	if err != nil {
		slog.Error("mailboxes", "err", err)
		return
	}
	sem := make(chan struct{}, 8)
	for i := range list {
		sem <- struct{}{}
		go func() {
			defer func() {
				if p := recover(); p != nil {
					slog.Error("mailbox", "id", list[i].ID, "err", p)
				}
				<-sem
			}()
			s.boxRead(ctx, &list[i])
		}()
	}
	for range cap(sem) {
		sem <- struct{}{}
	}
}

func (s *Server) openBox(ctx context.Context, b *mailBox) (*mail.Box, error) {
	a := mail.Account{Host: b.Host, Port: b.Port, Security: b.Security, User: b.User, Dial: s.Out.Dial}
	var err error
	if b.Token != 0 {
		if a.Token, err = s.mailToken(ctx, b.Token); err != nil {
			return nil, err
		}
	} else if a.Password, err = s.Box.Open(b.Password); err != nil {
		return nil, errors.New("the password could not be read. Enter it again")
	}
	return mail.OpenBox(ctx, a, b.Folder)
}

func (s *Server) boxRead(ctx context.Context, b *mailBox) {
	ctx, stop := context.WithTimeout(ctx, 5*time.Minute)
	defer stop()
	more, note := false, ""
	err := func() error {
		m, err := s.openBox(ctx, b)
		if err != nil {
			return err
		}
		defer m.Close()
		if b.Next == 0 || int64(m.Validity) != b.Validity { // the first time: what is already there stays there
			_, err = s.DB.Sys.Exec(ctx, "UPDATE ticket_boxes SET validity=$2,next_uid=$3 WHERE id=$1", b.ID, m.Validity, m.Next)
			return err
		}
		list, err := m.Since(uint32(b.Next))
		if err != nil {
			return err
		}
		if len(list) > 50 {
			list, more = list[:50], true
		}
		for _, n := range list {
			raw, err := m.Fetch(n, mailMax)
			if errors.Is(err, mail.ErrLarge) {
				note, err = "An email was larger than 25 MB and stayed in the mailbox.", nil
			} else if err == nil && raw != nil {
				if err = s.ticketMail(ctx, b, raw); err == nil && b.Seen {
					err = m.Seen(n)
				}
			}
			if err != nil {
				return err
			}
			if _, err = s.DB.Sys.Exec(ctx, "UPDATE ticket_boxes SET next_uid=$2 WHERE id=$1", b.ID, int64(n)+1); err != nil {
				return err
			}
		}
		return nil
	}()
	wait := time.Minute
	if s.Cfg.AllowPrivateHTTP { // tests do not wait
		wait = 3 * time.Second
	}
	if more {
		wait = 0
	}
	if err == nil {
		s.DB.Sys.Exec(ctx, "UPDATE ticket_boxes SET tries=0,last_error=$2,looked_at=now(),next_at=now()+make_interval(secs=>$3) WHERE id=$1", b.ID, note, wait.Seconds())
		if b.Tries > 0 || note != "" {
			s.changed("ticket_boxes", b.Company)
		}
		return
	}
	clean, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer done()
	wait *= time.Duration(min(b.Tries+1, 30))
	s.DB.Sys.Exec(clean, "UPDATE ticket_boxes SET tries=tries+1,last_error=$2,looked_at=now(),next_at=now()+make_interval(secs=>$3) WHERE id=$1", b.ID, shortErr(err), wait.Seconds())
	s.changed("ticket_boxes", b.Company)
	if b.Tries == 2 {
		s.Hub.ToPerm(b.Company, "settings.edit", "notice", M{"text": "The mailbox " + b.Name + " cannot be read: " + shortErr(err), "kind": "error"})
	}
}

func (s *Server) boxTest(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Sys.Query(r.Context(), "SELECT "+boxCols+" FROM ticket_boxes b WHERE b.id=$1 AND b.company_id=$2 AND b.how='imap'", n, id.Company)
	if err != nil {
		return nil, err
	}
	b, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[mailBox])
	if err != nil {
		return nil, notFound()
	}
	if !s.limits.ok("box-test:"+itoa(id.Company), 20, 10*time.Minute) {
		return nil, &Err{429, "slow_down", "Too many tries. Wait some minutes.", ""}
	}
	ctx, stop := context.WithTimeout(r.Context(), 40*time.Second)
	defer stop()
	m, err := s.openBox(ctx, &b)
	if err != nil {
		return nil, bad(upper(shortErr(err)) + ".")
	}
	m.Close()
	s.DB.Sys.Exec(ctx, "UPDATE ticket_boxes SET tries=0,last_error='',next_at=now() WHERE id=$1", n)
	s.changed("ticket_boxes", id.Company)
	return M{"ok": true}, nil
}

// mailHook takes emails that a mail service forwards: as the plain email, or in the forms of SendGrid ("email") and Mailgun ("body-mime").
func (s *Server) mailHook(w http.ResponseWriter, r *http.Request) error {
	token := r.PathValue("token")
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(token) {
		return notFound()
	}
	rows, err := s.DB.Sys.Query(r.Context(), "SELECT "+boxCols+" FROM ticket_boxes b JOIN companies c ON c.id=b.company_id AND c.status IN ('active','trial') AND 'crm'=ANY(c.modules) WHERE b.token=$1 AND b.how='forward' AND b.enabled", token)
	if err != nil {
		return err
	}
	b, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[mailBox])
	if err != nil {
		return notFound()
	}
	if !s.limits.ok("mail-hook:"+itoa(b.ID), 600, 10*time.Minute) {
		return &Err{429, "slow_down", "Too many emails. Try again in some minutes.", ""}
	}
	r.Body = http.MaxBytesReader(w, r.Body, mailMax+1<<20)
	var raw []byte
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") || strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		r.ParseMultipartForm(8 << 20)
		for _, k := range []string{"email", "body-mime", "message", "raw"} {
			if v := r.FormValue(k); v != "" && raw == nil {
				raw = []byte(v)
			} else if r.MultipartForm != nil && len(r.MultipartForm.File[k]) > 0 && raw == nil {
				if f, err := r.MultipartForm.File[k][0].Open(); err == nil {
					raw, _ = io.ReadAll(f)
					f.Close()
				}
			}
		}
		if r.MultipartForm != nil {
			r.MultipartForm.RemoveAll()
		}
	} else if raw, err = io.ReadAll(r.Body); err != nil {
		return &Err{413, "too_large", "This email is too large.", ""}
	}
	if len(raw) == 0 {
		return bad("Send the whole email, with its headers.")
	}
	if _, err = mail.Read(raw); err != nil {
		return bad(upper(err.Error()) + ".")
	}
	if err = s.ticketMail(r.Context(), &b, raw); err != nil {
		return err
	}
	s.DB.Sys.Exec(r.Context(), "UPDATE ticket_boxes SET looked_at=now() WHERE id=$1", b.ID)
	writeJSON(w, 200, M{"ok": true})
	return nil
}

// ── one email ──

var ticketToken = regexp.MustCompile(`^t([0-9]{1,18})\.[0-9A-Za-z_-]+\.([0-9a-f]{20})@`)

func (s *Server) ticketOf(ctx context.Context, b *mailBox, m *mail.Incoming) (*ticket, error) {
	var n int64
	for _, x := range slices.Backward(m.References) { // our own sign in the number of the email that this one answers
		if t := ticketToken.FindStringSubmatch(x); t != nil && secure.Equal(t[2], s.ticketMac(atoi(t[1]))) {
			n = atoi(t[1])
			break
		}
	}
	if n == 0 && len(m.References) > 0 {
		s.DB.Sys.QueryRow(ctx, "SELECT ticket_id FROM ticket_items WHERE company_id=$1 AND message_id=ANY($2) ORDER BY id DESC LIMIT 1", b.Company, m.References).Scan(&n)
	}
	if n == 0 { // the number in the subject counts only for somebody who already writes in this ticket
		var prefix string
		s.DB.Sys.QueryRow(ctx, "SELECT prefix FROM ticket_setup WHERE company_id=$1", b.Company).Scan(&prefix)
		for _, x := range regexp.MustCompile(`\[`+regexp.QuoteMeta(prefix)+`(\d{1,15})\]`).FindAllStringSubmatch(m.Subject, 5) {
			num, _ := strconv.ParseInt(x[1], 10, 64)
			s.DB.Sys.QueryRow(ctx, "SELECT t.id FROM tickets t LEFT JOIN contacts k ON k.id=t.contact_id WHERE t.company_id=$1 AND t.number=$2 AND (lower($3) IN (lower(t.email),lower(k.email)) OR lower($3)=ANY(SELECT lower(c) FROM unnest(t.cc) c))", b.Company, num, m.From.Address).Scan(&n)
		}
	}
	for range 10 { // on to the ticket that it was joined with
		if n == 0 {
			return nil, nil
		}
		t, err := getTicket(ctx, s.DB.Sys, "t.id=$1 AND t.company_id=$2", n, b.Company)
		if db.NotFound(err) {
			return nil, nil
		} else if err != nil || t.Merged == nil {
			return t, err
		}
		n = *t.Merged
	}
	return nil, nil
}

func (s *Server) ticketMail(ctx context.Context, b *mailBox, raw []byte) error {
	m, err := mail.Read(raw)
	if err != nil {
		slog.Info("email left out", "mailbox", b.ID, "why", err)
		return nil
	}
	if m.ID == "" {
		x := sha256.Sum256(raw)
		m.ID = hex.EncodeToString(x[:16]) + "@without-number"
	}
	s.returnedIn(ctx, b.Company, 0, m)
	from := strings.ToLower(m.From.Address)
	var known, own bool
	var staff *int64
	if err = s.DB.Sys.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ticket_items WHERE company_id=$1 AND message_id=$2),
		EXISTS (SELECT 1 FROM ticket_boxes WHERE company_id=$1 AND lower(address)=$3) OR EXISTS (SELECT 1 FROM mail_accounts WHERE company_id=$1 AND user_id IS NULL AND lower(from_email)=$3),
		(SELECT id FROM users WHERE company_id=$1 AND lower(email)=$3 AND status='active' LIMIT 1)`, b.Company, m.ID, from).Scan(&known, &own, &staff); err != nil {
		return err
	}
	_, domain, _ := strings.Cut(from, "@")
	if known || own || from == b.Address || slices.ContainsFunc(b.Ignore, func(x string) bool {
		x = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(x), "@"))
		return x != "" && (x == from || x == domain || strings.HasSuffix(domain, "."+x))
	}) {
		return nil
	}
	s.DB.Sys.Exec(ctx, "UPDATE ticket_boxes SET last_mail_at=now() WHERE id=$1", b.ID)
	t, err := s.ticketOf(ctx, b, m)
	if err != nil {
		return err
	}
	if t == nil && (m.Auto == "bounce" || m.Auto == "reply" || m.Auto == "list") {
		return nil // nothing to answer
	}
	set, err := s.ticketSetup(ctx, s.DB.Sys, b.Company)
	if err != nil {
		return err
	}
	it := ticketItem{Kind: "in", Via: "email", Who: cutRunes(m.From.Name, 150), Address: m.From.Address, Body: cutBytes(m.Text, 200000), Quoted: cutBytes(m.Quoted, 100000), Message: m.ID, Data: M{}}
	for _, c := range append(slices.Clone(m.To), m.Cc...) {
		if c = strings.ToLower(c); c != b.Address && c != from && !slices.Contains(it.CC, c) && len(it.CC) < 20 {
			it.CC = append(it.CC, c)
		}
	}
	if m.Auto != "" {
		it.Data["auto"] = m.Auto
	}
	var old *int64
	if t != nil && m.Auto == "" && t.Status == "resolved" && t.Resolved != nil && time.Since(*t.Resolved) > time.Duration(set.Reopen)*24*time.Hour {
		old, t = &t.ID, nil
	}
	if t != nil {
		if m.Auto != "" || staff != nil && !strings.EqualFold(from, t.Email) { // a colleague answers by email: only the team sees it
			it.Kind = "note"
		} else if !strings.EqualFold(from, t.Email) && !slices.ContainsFunc(t.Cc, func(c string) bool { return strings.EqualFold(c, from) }) && !strings.EqualFold(from, s.contactMail(ctx, t.Contact)) {
			it.Data["other"] = true
		}
		return s.ticketAdd(ctx, t, it, m.Files)
	}
	n, _, err := s.lead(ctx, b.Company, "email", leadIn{Name: first(cutRunes(m.From.Name, 150), from), Email: m.From.Address})
	var e *Err
	if err != nil && !errors.As(err, &e) {
		return err
	}
	if m.NoReply {
		it.Data["no_reply"] = true
	}
	_, err = s.ticketMake(ctx, newTicket{Company: b.Company, Source: "email", Box: b.ID, Contact: n, Subject: m.Subject, Email: first(m.ReplyTo, m.From.Address), CC: it.CC, Follows: old, At: m.At}, it, m.Files)
	return err
}

func (s *Server) contactMail(ctx context.Context, n *int64) (e string) {
	if n != nil {
		s.DB.Sys.QueryRow(ctx, "SELECT email FROM contacts WHERE id=$1", *n).Scan(&e)
	}
	return
}

func cutBytes(s string, n int) string {
	if len(s) > n {
		s = strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}

// ── writing into a ticket ──

type ticketItem struct {
	Kind, Via    string
	User         int64
	Who, Address string
	CC           []string
	Body, Quoted string
	Files        []mediaFile
	Message      string
	Data         M
}

type newTicket struct {
	Company, Box, Contact, Kind, User int64
	Source, Subject, Email, Priority  string
	CC, Tags                          []string
	Follows                           *int64
	At                                time.Time
}

func (s *Server) ticketMake(ctx context.Context, n newTicket, it ticketItem, files []mail.File) (*ticket, error) {
	var id int64
	subject := cutRunes(strings.TrimSpace(regexp.MustCompile(`(?i)^\s*((re|aw|fwd?|wg|sv|antw)\s*:\s*)+`).ReplaceAllString(n.Subject, "")), 300)
	if subject == "" {
		subject = first(cutRunes(strings.Join(strings.Fields(it.Body), " "), 80), "Without a subject")
	}
	if n.CC == nil {
		n.CC = []string{}
	}
	if n.Tags == nil {
		n.Tags = []string{}
	}
	err := s.DB.Tenant(ctx, n.Company, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "INSERT INTO tickets(company_id,source,subject,body,email,cc,tags,contact_id,box_id,kind_id,priority,follows,made_by) VALUES($1,$2,$3,$4,$5,$6,$7,nullif($8,0),nullif($9,0),nullif($10,0),$11,$12,nullif($13,0)) RETURNING id",
			n.Company, n.Source, subject, cutRunes(it.Body, 5000), n.Email, n.CC, n.Tags, n.Contact, n.Box, n.Kind, first(n.Priority, "normal"), n.Follows, n.User).Scan(&id); err != nil {
			return err
		}
		return s.ticketWrite(ctx, tx, n.Company, id, &it, files)
	})
	if err != nil {
		return nil, err
	}
	s.wakeTickets()
	return getTicket(ctx, s.DB.Sys, "t.id=$1", id)
}

// ticketWrite adds one entry and keeps its files.
func (s *Server) ticketWrite(ctx context.Context, tx pgx.Tx, company, id int64, it *ticketItem, files []mail.File) error {
	left := []string{}
	for _, f := range files {
		m, err := s.keepMailFile(ctx, tx, company, id, 0, f)
		if err != nil {
			return err
		}
		if m == nil {
			left = append(left, f.Name)
			continue
		}
		it.Files = append(it.Files, *m)
	}
	if it.Data == nil {
		it.Data = M{}
	}
	if len(left) > 0 {
		it.Data["left_out"] = left
	}
	if it.CC == nil {
		it.CC = []string{}
	}
	if it.Files == nil {
		it.Files = []mediaFile{}
	}
	fj, _ := json.Marshal(it.Files)
	dj, _ := json.Marshal(it.Data)
	var msg any
	if it.Message != "" {
		msg = it.Message
	}
	_, err := tx.Exec(ctx, "INSERT INTO ticket_items(company_id,ticket_id,kind,via,user_id,who,address,cc,body,quoted,files,message_id,data) VALUES($1,$2,$3,$4,nullif($5,0),$6,$7,$8,$9,$10,$11,$12,$13)",
		company, id, it.Kind, it.Via, it.User, it.Who, it.Address, it.CC, it.Body, it.Quoted, fj, msg, dj)
	return err
}

var badFile = regexp.MustCompile(`(?i)\.(exe|com|bat|cmd|scr|pif|js|jse|vbs|vbe|wsf|ps1|msi|jar|lnk|hta|reg|apk|dll|iso|img)$`)

// keepMailFile saves a file that came with an email. Programs stay out.
func (s *Server) keepMailFile(ctx context.Context, tx pgx.Tx, company, ticket, own int64, f mail.File) (*mediaFile, error) {
	name := strings.Map(func(c rune) rune {
		if c < 32 || strings.ContainsRune(`"\/<>`, c) {
			return '_'
		}
		return c
	}, cutRunes(filepath.Base(f.Name), 150))
	if badFile.MatchString(name) || len(f.Data) == 0 {
		return nil, nil
	}
	mime := strings.ToLower(f.Mime)
	if real := strings.SplitN(http.DetectContentType(f.Data), ";", 2)[0]; strings.HasPrefix(real, "image/") {
		mime = real
	} else if strings.HasPrefix(mime, "image/") || strings.HasPrefix(mime, "text/") && mime != "text/plain" && mime != "text/csv" || mime == "" { // it is not what it says it is, or it would run in a browser
		mime = "application/octet-stream"
	}
	m := &mediaFile{Name: name, Mime: mime, Size: int64(len(f.Data))}
	if err := os.MkdirAll(s.Cfg.MediaDir, 0o750); err != nil {
		return nil, err
	}
	if err := tx.QueryRow(ctx, "INSERT INTO media_files(company_id,name,mime,size,library,ticket_id,mail_id) VALUES($1,$2,$3,$4,false,nullif($5::bigint,0),nullif($6::bigint,0)) RETURNING id,token", company, m.Name, m.Mime, m.Size, ticket, own).Scan(&m.ID, &m.Token); err != nil {
		return nil, err
	}
	m.URL = s.fileURL(m.Token)
	return m, os.WriteFile(s.mediaPath(m.Token), f.Data, 0o640)
}

// ticketAdd writes what came in for a ticket that exists, and tells the team.
func (s *Server) ticketAdd(ctx context.Context, t *ticket, it ticketItem, files []mail.File) error {
	err := s.DB.Tenant(ctx, t.Company, func(tx pgx.Tx) error {
		if err := s.ticketWrite(ctx, tx, t.Company, t.ID, &it, files); err != nil {
			return err
		}
		if it.Kind != "in" {
			return nil
		}
		_, err := tx.Exec(ctx, "SELECT set_config('app.ticket_why','customer',true)")
		if err == nil {
			_, err = tx.Exec(ctx, "UPDATE tickets SET status='open' WHERE id=$1 AND status<>'open'", t.ID)
		}
		return err
	})
	if err != nil {
		return err
	}
	s.wakeTickets()
	s.ticketShow(t.Company, t.ID, 0)
	if it.Kind == "in" {
		e := t.event()
		e["status"], e["text"], e["from"] = "open", cutRunes(it.Body, 5000), first(it.Who, it.Address)
		s.Emit(t.Company, "ticket.replied", e)
	}
	if t.Assignee != nil && it.User != *t.Assignee {
		say := map[bool]string{true: "New answer in ", false: "New note in "}[it.Kind == "in"]
		if it.Data["auto"] == "bounce" {
			say = "Your answer did not arrive: "
		}
		s.ticketTell(ctx, t, *t.Assignee, say+t.ref()+" "+t.Subject)
	}
	return nil
}

// ── emails to the customer ──

// ticketFrom finds the mail server and the address that the customer answers to.
func (s *Server) ticketFrom(ctx context.Context, t *ticket) (account int64, from, reply string, err error) {
	s.DB.Sys.QueryRow(ctx, `SELECT coalesce((SELECT a.id FROM mail_accounts a WHERE a.id=b.mail_account_id AND a.enabled),0),b.address FROM ticket_boxes b WHERE b.company_id=$1 AND b.enabled ORDER BY b.id=$2 DESC NULLS LAST,b.id=(SELECT x.box_id FROM ticket_setup x WHERE x.company_id=$1) DESC NULLS LAST,b.id LIMIT 1`, t.Company, t.Box).Scan(&account, &reply)
	if account == 0 {
		if account, _, err = s.mailFrom(ctx, t.Company, false); err != nil {
			return
		}
	}
	err = s.DB.Sys.QueryRow(ctx, "SELECT from_email FROM mail_accounts WHERE id=$1", account).Scan(&from)
	return
}

func (s *Server) ticketNumber(t *ticket, from string) string {
	_, domain, _ := strings.Cut(from, "@")
	return fmt.Sprintf("t%d.%s.%s@%s", t.ID, secure.Token(9), s.ticketMac(t.ID), first(domain, "localhost"))
}

// ticketRefs are the last emails of a ticket, so that mail programs show them as one conversation.
func (s *Server) ticketRefs(ctx context.Context, t *ticket) (after string, refs []string) {
	s.DB.Sys.QueryRow(ctx, "SELECT array_agg(message_id ORDER BY id) FROM (SELECT id,message_id FROM ticket_items WHERE ticket_id=$1 AND message_id IS NOT NULL AND message_id NOT LIKE '%@without-number' AND kind IN ('in','out') ORDER BY id DESC LIMIT 8) x", t.ID).Scan(&refs)
	if len(refs) > 0 {
		after = refs[len(refs)-1]
	}
	return
}

func (t *ticket) mailSubject() string {
	re := ""
	if t.Source == "email" {
		re = "Re: "
	}
	return re + t.Subject + " [" + t.ref() + "]"
}

func (s *Server) ticketView(t *ticket) string { return s.site(t.Company) + "/ticket/" + t.Code }

// ticketAuto sends an email that nobody wrote by hand. It never answers a machine.
func (s *Server) ticketAuto(ctx context.Context, t *ticket, text, what string) {
	if t.Email == "" {
		return
	}
	var no bool
	if s.DB.Sys.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM ticket_items WHERE ticket_id=$1 AND kind='in' AND data ? 'no_reply')", t.ID).Scan(&no); no {
		return
	}
	if !s.limits.ok(fmt.Sprintf("ticket-auto:%d:%s", t.Company, strings.ToLower(t.Email)), 6, time.Hour) {
		slog.Warn("too many automatic emails about tickets", "company", t.Company)
		return
	}
	account, from, reply, err := s.ticketFrom(ctx, t)
	if err == nil {
		after, refs := s.ticketRefs(ctx, t)
		button, link := "Open your request", s.ticketView(t)
		if what == "solved" {
			button = "Rate our help"
		}
		err = s.mail(ctx, outMail{Company: t.Company, Account: account, Kind: "ticket_auto", To: t.Email, Contact: deref(t.Contact), Subject: t.mailSubject(), Text: s.ticketFill(ctx, t, text), Button: button, Link: link, Reply: reply, ID: s.ticketNumber(t, from), After: after, Refs: refs, Ticket: t.ID})
	}
	if err != nil {
		if !errors.Is(err, errNoMail) {
			slog.Warn("email about a ticket", "err", err)
		}
		return
	}
	s.DB.Sys.Exec(ctx, "INSERT INTO ticket_items(company_id,ticket_id,kind,data) VALUES($1,$2,'event',jsonb_build_object('mail',$3::text))", t.Company, t.ID, what)
}

// ticketSolved tells the customer, and asks how it was.
func (s *Server) ticketSolved(ctx context.Context, t *ticket, set *ticketSetup) {
	s.Emit(t.Company, "ticket.resolved", t.event())
	if !set.Solved {
		return
	}
	text := first(set.SolvedTxt, solvedText)
	if set.Rate {
		text += "\n\n" + first(set.RateTxt, rateText)
	}
	s.ticketAuto(ctx, t, text, map[bool]string{true: "solved", false: "closed"}[set.Rate])
}

// ticketSend is the answer of a person.
func (s *Server) ticketSend(ctx context.Context, t *ticket, set *ticketSetup, id *Ident, text string, cc []string, files []mediaFile) (string, error) {
	account, from, reply, err := s.ticketFrom(ctx, t)
	if errors.Is(err, errNoMail) {
		return "", conflict("No mail server is set up yet. Ask your administrator to add one under Mail servers.")
	} else if err != nil {
		return "", err
	}
	name := s.companyName(ctx, t.Company)
	if set.Sender == "person" {
		name = id.Name + " (" + s.companyName(ctx, t.Company) + ")"
	}
	m := outMail{Company: t.Company, Account: account, Kind: "ticket", To: t.Email, CC: cc, Contact: deref(t.Contact), By: id.User, Subject: t.mailSubject(), FromName: name, Reply: reply, ID: s.ticketNumber(t, from), Ticket: t.ID}
	m.After, m.Refs = s.ticketRefs(ctx, t)
	for _, f := range files {
		m.Files = append(m.Files, mailFile{Name: f.Name, Media: f.ID})
	}
	if set.Above {
		m.Text = "--- " + mail.Above + " ---\n\n"
	}
	m.Text += text
	var who, was string
	var at time.Time
	if s.DB.Sys.QueryRow(ctx, "SELECT coalesce(nullif(who,''),address),body,at FROM ticket_items WHERE ticket_id=$1 AND kind='in' AND body<>'' ORDER BY id DESC LIMIT 1", t.ID).Scan(&who, &was, &at) == nil {
		m.Text += fmt.Sprintf("\n\nOn %s, %s wrote:\n> %s", at.In(hours.Zone(s.zone(ctx, t.Company))).Format("2 January 2006 15:04"), who, strings.ReplaceAll(cutRunes(was, 3000), "\n", "\n> "))
	}
	return m.ID, s.mail(ctx, m)
}
