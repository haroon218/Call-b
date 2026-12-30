package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"log/slog"
	"math/big"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/papers"
	"github.com/haroon218/call-b/internal/secure"
)

// Documents that people sign, approve or only read. Every document is a PDF in the end: an uploaded one, or one that is made from a text
// with blanks and places. While it is out, everybody sees the same file; who signs puts their answers on top of it.

func init() { papers.Plain, papers.Bold = fontPlain, fontBold }

const (
	paperMod  = "crm"
	paperMost = 25 << 20
)

type signPaper struct {
	ID, Company                          int64
	Template                             bool
	Title, About, Does, Made, Lang, Body string
	Fills                                map[string]string
	Token, FileName                      string
	Size                                 int64
	Pages                                int
	Marks                                []papers.Mark
	Contact, Deal, Owner, From           *int64
	Status                               string
	InOrder                              bool
	Message                              string
	Ends                                 *time.Time
	ValidDays, Remind                    int
	Proof, Take                          bool
	OpenCode                             string
	OpenAsk                              bool
	Hash, FinalToken, FinalHash          string
	SentAt, DoneAt                       *time.Time
	Zone                                 string
	Today                                time.Time
}

type paperPerson struct {
	ID        int64                    `json:"id"`
	N         int                      `json:"n"`
	Part      string                   `json:"part"`
	Does      string                   `json:"does"`
	Auto      string                   `json:"auto"`
	Name      string                   `json:"name"`
	Email     string                   `json:"email"`
	Phone     string                   `json:"phone"`
	Contact   *int64                   `json:"contact_id"`
	User      *int64                   `json:"user_id"`
	Code      string                   `json:"-"`
	Way       string                   `json:"way"`
	Status    string                   `json:"status"`
	SentAt    *time.Time               `json:"sent_at"`
	FirstAt   *time.Time               `json:"first_at"`
	LastAt    *time.Time               `json:"last_at"`
	Opens     int                      `json:"opens"`
	Seconds   int                      `json:"seconds"`
	Answers   map[string]papers.Answer `json:"-"`
	Signature []byte                   `json:"-"`
	Initials  []byte                   `json:"-"`
	DoneAt    *time.Time               `json:"done_at"`
	IP        string                   `json:"ip"`
	Device    string                   `json:"device"`
	Reason    string                   `json:"reason"`
	Reminded  int                      `json:"reminded"`
	ProvedAt  *time.Time               `json:"proved_at"`
}

// acts says whether the document waits for this person.
func (x *paperPerson) acts() bool { return x.Does == "sign" || x.Does == "approve" }
func (x *paperPerson) open() bool { return x.acts() && x.Status != "done" && x.Status != "declined" }

const paperCols = `SELECT p.id,p.company_id,p.template,p.title,p.about,p.does,p.made,p.lang,p.body,p.fills,p.token,p.file_name,p.size,p.pages,p.marks,p.contact_id,p.deal_id,p.owner_id,p.from_id,p.status,p.in_order,p.message,p.ends_on::timestamp,p.valid_days,p.remind,
	p.proof,p.take,p.open_code,p.open_ask,p.hash,p.final_token,p.final_hash,p.sent_at,p.done_at,c.timezone,(now() AT TIME ZONE c.timezone)::date::timestamp FROM papers p JOIN companies c ON c.id=p.company_id WHERE `

func readPaper(ctx context.Context, q db.Querier, where string, args ...any) (*signPaper, error) {
	rows, err := q.Query(ctx, paperCols+where, args...)
	if err != nil {
		return nil, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[signPaper])
	return &p, err
}

func paperPeople(ctx context.Context, q db.Querier, paper int64) ([]paperPerson, error) {
	rows, err := q.Query(ctx, "SELECT id,n,part,does,auto,name,email,phone,contact_id,user_id,code,way,status,sent_at,first_at,last_at,opens,seconds,answers,signature,initials,done_at,ip,device,reason,reminded,pin_ok_at FROM paper_people WHERE paper_id=$1 ORDER BY n", paper)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[paperPerson])
}

func (p *signPaper) late() bool { return p.Ends != nil && p.Ends.Before(p.Today) }
func (p *signPaper) t(k string) string {
	if v := paperWords[p.Lang][k]; v != "" {
		return v
	}
	return paperWords["en"][k]
}

func (s *Server) paperURL(p *signPaper, x *paperPerson) string {
	return s.site(p.Company) + "/sign/" + x.Code
}

func (s *Server) paperLog(ctx context.Context, q interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, p *signPaper, person int64, kind string, user int64, who, note, ip string) error {
	_, err := q.Exec(ctx, "INSERT INTO paper_log(company_id,paper_id,person_id,kind,user_id,who,note,ip) VALUES($1,$2,$3,$4,$5,$6,$7,$8)", p.Company, p.ID, null(person), kind, null(user), cutRunes(who, 200), cutRunes(note, 2000), ip)
	return err
}

func (s *Server) paperEmit(p *signPaper, x *paperPerson, ev string, more M) {
	m := M{"id": p.ID, "document_id": p.ID, "title": p.Title, "does": p.Does, "status": p.Status, "contact_id": p.Contact, "deal_id": p.Deal, "url": s.site(p.Company) + "/documents/" + itoa(p.ID)}
	if x != nil {
		m["name"], m["email"], m["phone"], m["part"] = x.Name, x.Email, x.Phone, x.Part
		if x.Contact != nil {
			m["contact_id"] = *x.Contact
		}
	}
	for k, v := range more {
		m[k] = v
	}
	s.Emit(p.Company, ev, m)
}

// tellPaper writes to the person who looks after the document, or to everybody who may change documents.
func (s *Server) tellPaper(ctx context.Context, p *signPaper, text string) {
	s.changed("papers", p.Company)
	path := "/documents/" + itoa(p.ID)
	if p.Owner != nil {
		s.tellPeople(ctx, p.Company, []int64{*p.Owner}, "document", text, "Open the document", path)
		return
	}
	s.Hub.ToPerm(p.Company, "papers.edit", "notice", M{"text": text, "path": path})
}

// ── the text and its blanks ──

var blankRe = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.]+)\s*(?:\|[^{}]*)?\}\}`)

// paperVars are the blanks that fill themselves.
func (s *Server) paperVars(ctx context.Context, p *signPaper) map[string]string {
	v := map[string]string{}
	if p.Contact != nil {
		v = s.ContactVars(ctx, p.Company, *p.Contact)
		delete(v, "owner")
		v["first_name"] = firstName(v["name"])
		var phone string
		s.DB.Sys.QueryRow(ctx, "SELECT phone FROM contacts WHERE id=$1 AND company_id=$2", *p.Contact, p.Company).Scan(&phone)
		v["phone"] = phone
	}
	if p.Deal != nil {
		var title, cur string
		var sum float64
		if s.DB.Sys.QueryRow(ctx, "SELECT title,amount::float8,currency FROM deals WHERE id=$1 AND company_id=$2", *p.Deal, p.Company).Scan(&title, &sum, &cur) == nil {
			v["deal"], v["amount"], v["currency"] = title, cash(sum, cur), cur
		}
	}
	if p.Owner != nil {
		var name, mail string
		if s.DB.Sys.QueryRow(ctx, "SELECT name,email FROM users WHERE id=$1 AND company_id=$2", *p.Owner, p.Company).Scan(&name, &mail) == nil {
			v["sender"], v["sender_email"] = name, mail
		}
	}
	v["company"], v["today"] = s.brand(ctx, p.Company).Customer, paperDay(p.Today, p.Lang)
	return v
}

var paperMonths = map[string][]string{
	"es": {"enero", "febrero", "marzo", "abril", "mayo", "junio", "julio", "agosto", "septiembre", "octubre", "noviembre", "diciembre"},
	"fr": {"janvier", "février", "mars", "avril", "mai", "juin", "juillet", "août", "septembre", "octobre", "novembre", "décembre"},
}

func paperDay(t time.Time, lang string) string {
	m := paperMonths[lang]
	if m == nil {
		return t.Format("2 January 2006")
	}
	of := map[string]string{"es": " de "}[lang]
	of = first(of, " ")
	return fmt.Sprint(t.Day()) + of + m[t.Month()-1] + of + fmt.Sprint(t.Year())
}

// blanks lists what is still open in the text, in the order of the text.
func blanks(body string, vars map[string]string) []string {
	l := []string{}
	for _, m := range blankRe.FindAllStringSubmatch(body, -1) {
		if strings.TrimSpace(vars[m[1]]) == "" && !strings.Contains(m[0], "|") && !slices.Contains(l, m[1]) {
			l = append(l, m[1])
		}
	}
	return l
}

type madePaper struct {
	File    []byte
	Marks   []papers.Mark
	Pages   int
	Open    []string // blanks without a value
	Unknown []string // people that the text names and nobody is
	Vars    map[string]string
}

var plainValue = strings.NewReplacer("[[", "[ [", "]]", "] ]", "**", "*", "|", "/", "\n", " ", "\r", " ")

// makePaper turns the text into pages, or reads the uploaded file.
func (s *Server) makePaper(ctx context.Context, p *signPaper, people []paperPerson) (*madePaper, error) {
	if p.Made == "file" {
		if p.Token == "" {
			return nil, badField("file", "Upload a PDF first.")
		}
		b, err := os.ReadFile(s.mediaPath(p.Token))
		if err != nil {
			return nil, &Err{404, "not_found", "The file is no longer stored.", ""}
		}
		return &madePaper{File: b, Marks: p.Marks, Pages: p.Pages, Open: []string{}, Unknown: []string{}}, nil
	}
	m := &madePaper{Vars: s.paperVars(ctx, p), Unknown: []string{}}
	for k, v := range p.Fills {
		if strings.TrimSpace(v) != "" {
			m.Vars[k] = v
		}
	}
	m.Open = blanks(p.Body, m.Vars)
	safe := map[string]string{}
	for k, v := range m.Vars {
		safe[k] = plainValue.Replace(v)
	}
	for _, k := range m.Open { // a blank is visible as long as it is one
		safe[k] = "_____"
	}
	body := flow.Fill(p.Body, safe)
	if !papers.Fits(body) || !papers.Fits(p.Title) {
		return nil, conflict("We cannot write these letters into a file. Make the document in a word processor, and upload it as a PDF.")
	}
	look := s.brand(ctx, p.Company)
	h := papers.Head{Name: look.Customer, Title: p.Title, Foot: strings.Join(notEmpty(look.Customer, p.Title), "   "), Words: map[string]string{}}
	for _, k := range papers.Kinds {
		h.Words[k] = p.t("k_" + k)
	}
	if u, err := s.quoteSetup(ctx, p.Company); err == nil {
		h.Name = first(u.SellName, h.Name)
		h.Line = strings.Join(notEmpty(u.SellAddress, u.SellEmail, u.SellPhone), "\n")
	}
	if !papers.Fits(h.Name + h.Line + h.Foot) {
		h.Line = ""
	}
	if look.Logo != "" {
		var mime string
		if s.DB.Sys.QueryRow(ctx, "SELECT logo,logo_mime FROM brands WHERE id=$1", look.ID).Scan(&h.Logo, &mime) == nil {
			h.Type = map[string]string{"image/png": "PNG", "image/jpeg": "JPG"}[mime]
		}
	}
	var err error
	m.File, m.Marks, m.Pages, err = papers.Write(h, body, func(who string) int {
		for _, x := range people {
			if strings.EqualFold(who, x.Part) || strings.EqualFold(who, x.Name) {
				return x.N
			}
		}
		if who = first(who, "?"); !slices.Contains(m.Unknown, who) {
			m.Unknown = append(m.Unknown, who)
		}
		return 0
	})
	if err != nil {
		slog.Error("document", "paper", p.ID, "err", err)
		return nil, conflict("The file could not be made from this text.")
	}
	if m.Pages > papers.MostPages {
		return nil, badField("body", "The text is too long.")
	}
	return m, nil
}

// whoIs fills in people that stand for the customer or for the sender.
func (s *Server) whoIs(ctx context.Context, p *signPaper, l []paperPerson) {
	for i := range l {
		x := &l[i]
		if x.Auto == "contact" && p.Contact != nil {
			x.Contact = p.Contact
			s.DB.Sys.QueryRow(ctx, "SELECT name,email,phone FROM contacts WHERE id=$1 AND company_id=$2", *p.Contact, p.Company).Scan(&x.Name, &x.Email, &x.Phone)
		} else if x.Auto == "owner" && p.Owner != nil {
			x.User = p.Owner
			s.DB.Sys.QueryRow(ctx, "SELECT name,email FROM users WHERE id=$1 AND company_id=$2", *p.Owner, p.Company).Scan(&x.Name, &x.Email)
		}
	}
}

func checkMarks(l []papers.Mark, people, pages int) error {
	if len(l) > papers.MostMarks {
		return badField("marks", fmt.Sprintf("A document can have %d places.", papers.MostMarks))
	}
	seen := map[string]bool{}
	for _, m := range l {
		if m.ID == "" || len(m.ID) > 40 || seen[m.ID] || !slices.Contains(papers.Kinds, m.Kind) || m.Page < 1 || m.Page > pages || m.W < .005 || m.H < .003 || m.X < 0 || m.Y < 0 || m.X+m.W > 1.001 || m.Y+m.H > 1.001 || len(m.Label) > 300 || len(m.Options) > 30 {
			return badField("marks", "A place is not on the page.")
		}
		if m.Who < 0 || m.Who > people {
			return badField("marks", "A place belongs to nobody.")
		}
		if m.Kind == "choice" && len(m.Options) < 2 {
			return badField("marks", "A choice needs at least two answers.")
		}
		seen[m.ID] = true
	}
	return nil
}

// ── sending ──

// sendPaper sends a draft to its people. What could not be sent to somebody comes back as a list; the document is out anyway, and the link can be copied.
func (s *Server) sendPaper(ctx context.Context, p *signPaper, user int64, name string) (problems []string, err error) {
	if p.Template {
		return nil, conflict("This is a template. Make a document from it first.")
	}
	if p.Status != "draft" {
		return nil, conflict("This document is out already.")
	}
	people, err := paperPeople(ctx, s.DB.Sys, p.ID)
	if err != nil {
		return nil, err
	}
	s.whoIs(ctx, p, people)
	acting := 0
	for i := range people {
		x := &people[i]
		called := first(x.Part, "Person "+fmt.Sprint(x.N))
		if x.Name = strings.TrimSpace(x.Name); len([]rune(x.Name)) < 2 {
			return nil, badField("people", called+" has no name yet.")
		}
		if x.Way == "email" && !goodMail(x.Email) || x.Email != "" && !goodMail(x.Email) {
			return nil, badField("people", x.Name+" has no valid email address.")
		}
		if x.Way == "sms" && len(NormPhone(x.Phone, s.countryOf(ctx, p.Company))) < 7 {
			return nil, badField("people", x.Name+" has no phone number.")
		}
		if x.Way == "chat" && x.Contact == nil {
			return nil, badField("people", x.Name+" is no contact, so there is no conversation.")
		}
		if x.acts() {
			acting++
		}
	}
	if p.Does == "sign" && acting == 0 {
		return nil, badField("people", "Add somebody who signs or approves.")
	}
	if p.Does == "read" && len(people) == 0 && p.OpenCode == "" {
		return nil, badField("people", "Add somebody who gets the document, or switch on the link for everybody.")
	}
	if slices.ContainsFunc(people, func(x paperPerson) bool { return x.Way == "email" }) {
		if _, _, err = s.mailFor(ctx, p.Company, "document"); err != nil {
			return nil, conflict("Your company cannot send email yet. Connect an email account, or choose “Copy the link”.")
		}
	}
	m, err := s.makePaper(ctx, p, people)
	if err != nil {
		return nil, err
	}
	if len(m.Open) > 0 {
		return nil, badField("fills", "Fill in: "+strings.Join(m.Open, ", ")+".")
	}
	if len(m.Unknown) > 0 {
		return nil, badField("people", "The text has places for “"+strings.Join(m.Unknown, "”, “")+"”, but nobody in the list has this role.")
	}
	if p.Does == "sign" {
		if err = checkMarks(m.Marks, len(people), m.Pages); err != nil {
			return nil, err
		}
		for _, k := range m.Marks {
			if k.Who == 0 {
				return nil, badField("marks", "A place on page "+fmt.Sprint(k.Page)+" belongs to nobody yet.")
			}
			if x := people[k.Who-1]; x.Does != "sign" {
				return nil, badField("marks", "There is a place for "+x.Name+" on page "+fmt.Sprint(k.Page)+", but "+first(x.Part, x.Name)+" does not sign.")
			}
		}
	} else {
		m.Marks = nil
	}
	token, size := p.Token, p.Size
	if p.Made == "text" {
		token, size = secure.Hex(32), int64(len(m.File))
		if err = s.keepPaper(ctx, p.Company, token, m.File); err != nil {
			return nil, err
		}
	}
	marks, _ := json.Marshal(append([]papers.Mark{}, m.Marks...))
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		t, err := tx.Exec(ctx, `UPDATE papers SET status='sent',sent_at=now(),sent_by=$2,token=$3,size=$4,pages=$5,marks=$6,hash=$7,ends_on=CASE WHEN does='sign' AND valid_days>0 THEN $8::date+valid_days END,updated_at=now() WHERE id=$1 AND status='draft'`,
			p.ID, null(user), token, size, m.Pages, string(marks), papers.Hash(m.File), p.Today.Format("2006-01-02"))
		if err != nil {
			return err
		} else if t.RowsAffected() == 0 {
			return conflict("This document is out already.")
		}
		for _, x := range people {
			if _, err = tx.Exec(ctx, "UPDATE paper_people SET name=$2,email=$3,phone=$4,contact_id=$5,user_id=$6,status='wait' WHERE id=$1", x.ID, x.Name, strings.TrimSpace(x.Email), x.Phone, x.Contact, x.User); err != nil {
				return err
			}
		}
		return s.paperLog(ctx, tx, p, 0, "sent", user, name, "", "")
	})
	if err != nil {
		if token != p.Token {
			os.Remove(s.mediaPath(token))
		}
		return nil, err
	}
	if p, err = readPaper(ctx, s.DB.Sys, "p.id=$1", p.ID); err != nil {
		return nil, err
	}
	s.paperEmit(p, nil, "document.sent", nil)
	problems = s.paperInvite(ctx, p, user)
	s.changed("papers", p.Company)
	return problems, nil
}

func (s *Server) keepPaper(ctx context.Context, company int64, token string, b []byte) error {
	used, most, err := s.fileSpace(ctx, company)
	if err != nil {
		return err
	}
	if used+int64(len(b)) > most {
		return &Err{409, "full", "The space for files is used up. Delete old files, or ask for more space.", "file"}
	}
	if err = os.MkdirAll(s.Cfg.MediaDir, 0o750); err != nil {
		return err
	}
	return keepFile(s.mediaPath(token), bytes.NewReader(b))
}

// fileSpace says how much of its space for files a company uses: files on records and documents.
func (s *Server) fileSpace(ctx context.Context, company int64) (used, most int64, err error) {
	err = s.DB.Sys.QueryRow(ctx, "SELECT (coalesce((SELECT sum(size) FROM record_files WHERE company_id=$1),0)+coalesce((SELECT sum(size) FROM papers WHERE company_id=$1),0))::bigint,files_mb::bigint*1048576 FROM companies WHERE id=$1", company).Scan(&used, &most)
	return
}

// invite writes to everybody whose turn it is and who has not heard of it yet.
func (s *Server) paperInvite(ctx context.Context, p *signPaper, user int64) (problems []string) {
	people, err := paperPeople(ctx, s.DB.Sys, p.ID)
	if err != nil {
		slog.Error("document people", "paper", p.ID, "err", err)
		return nil
	}
	for i := range people {
		x := &people[i]
		if x.Does == "copy" || x.Status != "wait" {
			continue
		}
		if err := s.sendPaperTo(ctx, p, x, "send", user); err != nil {
			problems = append(problems, x.Name+": "+plainErr(err))
		}
		if p.InOrder && x.acts() {
			break
		}
	}
	return problems
}

func plainErr(err error) string {
	var e *Err
	if errors.As(err, &e) {
		return e.Message
	}
	return upper(err.Error()) + "."
}

func (p *signPaper) fill(t string, x *paperPerson, more map[string]string) string {
	v := map[string]string{"name": first(firstName(x.Name), x.Name), "title": p.Title, "ends": "", "message": p.Message, "sender": "", "company": "", "link": ""}
	if p.Ends != nil {
		v["ends"] = paperDay(*p.Ends, p.Lang)
	}
	for k, y := range more {
		v[k] = y
	}
	return strings.TrimSpace(flow.Fill(t, v))
}

// sendPaperTo writes one message about a document: send, remind, done or cancel.
func (s *Server) sendPaperTo(ctx context.Context, p *signPaper, x *paperPerson, kind string, user int64) error {
	link, company := s.paperURL(p, x), s.brand(ctx, p.Company).Customer
	var sender, reply string
	if p.Owner != nil {
		s.DB.Sys.QueryRow(ctx, "SELECT name,email FROM users WHERE id=$1 AND company_id=$2", *p.Owner, p.Company).Scan(&sender, &reply)
	}
	more := map[string]string{"sender": first(sender, company), "company": company, "link": link}
	word := map[string]string{"sign": "sign", "approve": "approve", "read": "read", "copy": "read"}[x.Does]
	var err error
	switch way := x.Way; way {
	case "email":
		key := "m_" + kind
		if kind == "send" {
			key += "_" + word
		}
		text := p.t(key + "_t")
		if kind == "send" && p.Message != "" {
			text = strings.Replace(text, "\n\n", "\n\n{{message}}\n\n", 1)
		}
		if p.Ends != nil && (kind == "send" || kind == "remind") && x.acts() {
			text = strings.Replace(text, "\n\n"+p.t("m_bye"), "\n\n"+p.t("m_ends")+"\n\n"+p.t("m_bye"), 1)
		}
		m := outMail{Company: p.Company, Kind: "document", To: x.Email, By: user, Contact: deref(x.Contact), Deal: deref(p.Deal), Subject: cutRunes(p.fill(p.t(key), x, more), 250), Text: p.fill(text, x, more), Button: p.t("m_open_" + word), Link: link, Reply: reply, FromName: sender}
		if kind == "cancel" {
			m.Button, m.Link = "", ""
		}
		err = s.mail(ctx, m)
		if errors.Is(err, errNoMail) {
			err = conflict("Your company cannot send email yet.")
		}
	case "sms", "chat":
		text := p.fill(p.t("sms_"+first(map[string]string{"remind": "remind", "cancel": "cancel"}[kind], word)), x, more)
		if way == "sms" {
			_, err = s.sendSMS(ctx, outSMS{Company: p.Company, Phone: x.Phone, Text: text, Source: "document", Contact: deref(x.Contact), User: user})
			if errors.Is(err, errNoSMS) {
				err = conflict("Your company has no SMS service yet.")
			}
		} else {
			var chat int64
			if s.DB.Sys.QueryRow(ctx, "SELECT id FROM conversations WHERE company_id=$1 AND contact_id=$2 AND kind='dm' ORDER BY last_at DESC LIMIT 1", p.Company, x.Contact).Scan(&chat) != nil {
				err = conflict("There is no conversation with this contact yet.")
			} else {
				err = s.chatSay(ctx, chat, text)
			}
		}
	}
	if err != nil {
		s.paperLog(ctx, s.DB.Sys, p, x.ID, "failed", user, x.Name, plainErr(err), "")
		return err
	}
	switch kind {
	case "send":
		_, err = s.DB.Sys.Exec(ctx, "UPDATE paper_people SET sent_at=now(),status=CASE WHEN status='wait' THEN 'sent' ELSE status END WHERE id=$1", x.ID)
		if err == nil {
			err = s.paperLog(ctx, s.DB.Sys, p, x.ID, "asked", user, x.Name, x.Way, "")
		}
		if err == nil && x.User != nil && x.acts() { // colleagues hear it in the panel too
			s.tellPeople(ctx, p.Company, []int64{*x.User}, "document", "“"+p.Title+"” waits for your "+map[string]string{"sign": "signature", "approve": "approval"}[x.Does], "Open the document", "/documents/"+itoa(p.ID))
		}
	case "remind":
		err = s.paperLog(ctx, s.DB.Sys, p, x.ID, "reminded", user, x.Name, x.Way, "")
	}
	return err
}

// ── signing ──

type paperYes struct {
	Hash      string            `json:"hash"`
	Values    map[string]string `json:"values"`
	Pics      map[string]string `json:"pics"` // letters that we cannot write, drawn by the browser
	Signature string            `json:"signature"`
	Initials  string            `json:"initials"`
	Agree     bool              `json:"agree"`
	IP        string            `json:"-"`
	Device    string            `json:"-"`
}

// drawn reads a picture that a browser made.
func drawn(v string, w, h int) []byte {
	pic, ok := strings.CutPrefix(v, "data:image/png;base64,")
	if !ok || len(pic) > 300<<10 {
		return nil
	}
	b, err := base64.StdEncoding.DecodeString(pic)
	if err != nil {
		return nil
	}
	if c, err := png.DecodeConfig(bytes.NewReader(b)); err != nil || c.Width > w || c.Height > h || c.Width < 2 || c.Height < 2 {
		return nil
	}
	if _, err = png.Decode(bytes.NewReader(b)); err != nil { // a broken picture must not break the file later
		return nil
	}
	return b
}

// answer takes what a person wrote, and checks it against the places of this person.
func (p *signPaper) answer(x *paperPerson, in *paperYes) (map[string]papers.Answer, []byte, []byte, error) {
	out := map[string]papers.Answer{}
	sign, short := drawn(in.Signature, 1600, 800), drawn(in.Initials, 1200, 800)
	if x.Does == "sign" && sign == nil {
		return nil, nil, nil, badField("signature", p.t("need_sign"))
	}
	for _, m := range p.Marks {
		if m.Who != x.N {
			continue
		}
		a := papers.Answer{Text: strings.TrimSpace(clean(in.Values[m.ID]))}
		if m.Kind != "text" || m.H < .03 {
			a.Text = strings.Join(strings.Fields(a.Text), " ")
		}
		switch m.Kind {
		case "sign":
			a = papers.Answer{Text: x.Name, Pic: sign}
		case "initials":
			if short == nil {
				return nil, nil, nil, badField(m.ID, p.t("need_initials"))
			}
			a = papers.Answer{Text: x.Name, Pic: short}
		case "date":
			a.Text = paperDay(p.Today, p.Lang)
		case "name":
			a.Text = first(a.Text, x.Name)
		case "check":
			if a.Text != "" {
				a.Text = "yes"
			}
		case "choice":
			if a.Text != "" && !slices.Contains(m.Options, a.Text) {
				return nil, nil, nil, badField(m.ID, p.t("need_choice"))
			}
		}
		if a.Text = cutRunes(a.Text, 1000); a.Text == "" {
			if m.Need {
				return nil, nil, nil, badField(m.ID, p.t("need_all"))
			}
			continue
		}
		if a.Pic == nil && !papers.Fits(a.Text) {
			if a.Pic = drawn(in.Pics[m.ID], 2400, 1200); a.Pic == nil {
				return nil, nil, nil, badField(m.ID, p.t("need_letters"))
			}
		}
		out[m.ID] = a
	}
	return out, sign, short, nil
}

var (
	errPaperShut = errors.New("this document takes no answers now")
	errPaperTurn = errors.New("somebody else is first")
)

// turn says whether this person may answer now.
func (p *signPaper) turn(x *paperPerson, all []paperPerson) error {
	if p.Status != "sent" || p.late() || !x.open() {
		return errPaperShut
	}
	if p.InOrder {
		for i := range all {
			if all[i].N < x.N && all[i].open() {
				return errPaperTurn
			}
		}
	}
	return nil
}

// signedBy takes the answer of one person: yes with values, or no with a reason.
func (s *Server) signedBy(ctx context.Context, paper, person int64, in *paperYes, reason string) error {
	var p *signPaper
	var x *paperPerson
	last := false
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) (err error) {
		if _, err = tx.Exec(ctx, "SELECT 1 FROM papers WHERE id=$1 FOR UPDATE", paper); err != nil {
			return err
		}
		if p, err = readPaper(ctx, tx, "p.id=$1", paper); err != nil {
			return err
		}
		all, err := paperPeople(ctx, tx, paper)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(all, func(y paperPerson) bool { return y.ID == person })
		if i < 0 {
			return errPaperShut
		}
		x = &all[i]
		if err = p.turn(x, all); err != nil {
			return err
		}
		if in == nil {
			if _, err = tx.Exec(ctx, "UPDATE paper_people SET status='declined',reason=$2,done_at=now() WHERE id=$1", x.ID, cutRunes(reason, 2000)); err == nil {
				if _, err = tx.Exec(ctx, "UPDATE papers SET status='declined',done_at=now(),updated_at=now() WHERE id=$1", p.ID); err == nil {
					err = s.paperLog(ctx, tx, p, x.ID, "declined", 0, x.Name, reason, "")
				}
			}
			p.Status = "declined"
			return err
		}
		if in.Hash != p.Hash {
			return conflict(p.t("changed"))
		}
		got, sign, short, err := p.answer(x, in)
		if err != nil {
			return err
		}
		b, _ := json.Marshal(got)
		if _, err = tx.Exec(ctx, "UPDATE paper_people SET status='done',answers=$2,signature=$3,initials=$4,done_at=date_trunc('second',now()),ip=$5,device=$6,first_at=coalesce(first_at,now()) WHERE id=$1", x.ID, string(b), sign, short, in.IP, cutRunes(in.Device, 300)); err != nil {
			return err
		}
		x.Status = "done"
		if err = s.paperLog(ctx, tx, p, x.ID, map[string]string{"sign": "signed", "approve": "approved"}[x.Does], 0, x.Name, "", in.IP); err != nil {
			return err
		}
		if last = !slices.ContainsFunc(all, func(y paperPerson) bool { return y.open() }); last {
			p.Status = "done"
			if _, err = tx.Exec(ctx, "UPDATE papers SET status='done',done_at=date_trunc('second',now()),updated_at=now() WHERE id=$1", p.ID); err == nil {
				err = s.paperLog(ctx, tx, p, 0, "done", 0, "", "", "")
			}
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE papers SET updated_at=now() WHERE id=$1", p.ID)
		return err
	})
	if err != nil {
		return err
	}
	if in == nil {
		s.paperEmit(p, x, "document.declined", M{"reason": reason})
		s.tellPaper(ctx, p, x.Name+" refused to sign “"+p.Title+"”"+map[bool]string{true: ": " + cutRunes(reason, 120)}[reason != ""])
		return nil
	}
	s.paperEmit(p, x, "document.signed", M{"left": !last})
	if !last {
		s.tellPaper(ctx, p, x.Name+map[string]string{"sign": " signed", "approve": " approved"}[x.Does]+" “"+p.Title+"”")
		if p.InOrder {
			s.paperInvite(ctx, p, 0)
		}
		return nil
	}
	if err = s.finishPaper(ctx, p.ID); err != nil {
		slog.Error("signed document", "paper", p.ID, "err", err) // the clock tries again
	}
	s.tellPaper(ctx, p, "“"+p.Title+"” is signed by everybody")
	return nil
}

// soFar are the answers of everybody who is done.
func soFar(people []paperPerson) map[string]papers.Answer {
	m := map[string]papers.Answer{}
	for _, x := range people {
		if x.Status == "done" {
			for k, a := range x.Answers {
				m[k] = a
			}
		}
	}
	return m
}

// paperFile is the document as it is now: the finished file, or the one that is out with all answers so far.
func (s *Server) paperFile(ctx context.Context, p *signPaper) ([]byte, error) {
	if p.FinalToken != "" {
		if b, err := os.ReadFile(s.mediaPath(p.FinalToken)); err == nil {
			return b, nil
		}
	}
	if p.Token == "" {
		return nil, notFound()
	}
	b, err := os.ReadFile(s.mediaPath(p.Token))
	if err != nil {
		return nil, &Err{404, "not_found", "The file is no longer stored.", ""}
	}
	if p.Status == "draft" || p.Does == "read" || p.Template {
		return b, nil
	}
	people, err := paperPeople(ctx, s.DB.Sys, p.ID)
	if err != nil {
		return nil, err
	}
	a := soFar(people)
	if len(a) == 0 {
		return b, nil
	}
	return papers.Stamp(b, p.Marks, a, "", nil)
}

// finishPaper makes the signed file with its proof, keeps it and sends it to everybody.
func (s *Server) finishPaper(ctx context.Context, id int64) error {
	p, err := readPaper(ctx, s.DB.Sys, "p.id=$1", id)
	if err != nil {
		return err
	}
	if p.Status != "done" || p.FinalToken != "" {
		return nil
	}
	s.DB.Sys.Exec(ctx, "UPDATE papers SET final_tries=final_tries+1 WHERE id=$1", id)
	people, err := paperPeople(ctx, s.DB.Sys, id)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(s.mediaPath(p.Token))
	if err != nil {
		return err
	}
	proof, err := s.paperProof(ctx, p, people)
	if err != nil {
		return err
	}
	file, err := papers.Stamp(b, p.Marks, soFar(people), p.t("p_no")+" "+p.Hash[:16], proof)
	if err != nil {
		return err
	}
	token := secure.Hex(32)
	if err = os.MkdirAll(s.Cfg.MediaDir, 0o750); err != nil {
		return err
	}
	if err = keepFile(s.mediaPath(token), bytes.NewReader(file)); err != nil { // also when the space is used up: this file must exist
		return err
	}
	t, err := s.DB.Sys.Exec(ctx, "UPDATE papers SET final_token=$2,final_hash=$3,size=size+$4 WHERE id=$1 AND final_token=''", id, token, papers.Hash(file), len(file))
	if err != nil || t.RowsAffected() == 0 {
		os.Remove(s.mediaPath(token))
		return err
	}
	p.FinalToken = token
	s.paperEmit(p, nil, "document.done", M{"file_sha256": papers.Hash(file)})
	s.changed("papers", p.Company)
	company := s.brand(ctx, p.Company).Customer
	for i := range people {
		x := &people[i]
		if x.Email == "" {
			continue
		}
		more := map[string]string{"company": company, "sender": company}
		m := outMail{Company: p.Company, Kind: "document", To: x.Email, Contact: deref(x.Contact), Deal: deref(p.Deal), Once: fmt.Sprintf("document-done-%d-%d", p.ID, x.ID), Subject: cutRunes(p.fill(p.t("m_done"), x, more), 250), Text: p.fill(p.t("m_done_t"), x, more), Button: p.t("m_open_read"), Link: s.paperURL(p, x)}
		if len(file) < 8<<20 {
			m.Attach = []mailData{{fileWord(p.Title) + ".pdf", "application/pdf", file}}
		}
		if e := s.mail(ctx, m); e != nil && !errors.Is(e, errNoMail) {
			slog.Info("signed copy", "paper", p.ID, "err", e)
		}
	}
	return nil
}

func (s *Server) paperProof(ctx context.Context, p *signPaper, people []paperPerson) ([]byte, error) {
	loc, err := time.LoadLocation(p.Zone)
	if err != nil {
		loc = time.UTC
	}
	when := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.In(loc).Format("2006-01-02 15:04:05 MST")
	}
	look := s.brand(ctx, p.Company)
	r, g, b := rgb(look.onLight())
	fit := func(v string) string { // letters that we cannot write stay readable elsewhere
		if papers.Fits(v) {
			return v
		}
		return "–"
	}
	x := papers.Proof{Title: p.t("p_title"), About: p.t("p_about"), LogTitle: p.t("p_log"), Color: [3]int{r, g, b}, Foot: p.t("p_check") + " " + s.site(p.Company) + "/sign/check",
		Facts: [][2]string{{p.t("p_doc"), fit(p.Title)}, {p.t("p_from"), fit(look.Customer)}, {p.t("p_pages"), fmt.Sprint(p.Pages)}, {p.t("p_sent"), when(p.SentAt)}, {p.t("p_done"), when(p.DoneAt)}, {p.t("p_no"), p.Hash}}}
	for _, y := range people {
		if !y.acts() {
			continue
		}
		how := p.t("p_link_" + y.Way)
		if y.ProvedAt != nil {
			how += ", " + p.t("p_pin")
		}
		x.People = append(x.People, papers.Entry{Name: fit(y.Name), Pic: y.Signature, Facts: [][2]string{{p.t("p_part"), fit(y.Part)}, {p.t("p_mail"), y.Email}, {p.t("p_phone"), y.Phone}, {p.t("p_how"), how}, {p.t("p_seen"), when(y.FirstAt)},
			{p.t(map[string]string{"sign": "p_signed", "approve": "p_approved"}[y.Does]), when(y.DoneAt)}, {p.t("p_ip"), y.IP}, {p.t("p_device"), fit(deviceName(y.Device))}}})
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT at,kind,who,ip FROM paper_log WHERE paper_id=$1 AND kind IN ('sent','asked','opened','proved','signed','approved','reminded','done') ORDER BY id LIMIT 200", p.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var at time.Time
		var kind, who, ip string
		if err = rows.Scan(&at, &kind, &who, &ip); err != nil {
			return nil, err
		}
		if strings.HasPrefix(who, "API") {
			who = ""
		}
		x.Log = append(x.Log, [2]string{when(&at)[:19], strings.Join(notEmpty(p.t("l_"+kind), fit(who), ip), ", ")})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return x.PDF()
}

// ── the code that proves who opens the document ──

func (s *Server) paperPin(ctx context.Context, p *signPaper, x *paperPerson) (to string, err error) {
	n, _ := rand.Int(rand.Reader, big.NewInt(1000000))
	pin := fmt.Sprintf("%06d", n.Int64())
	sum := sha256.Sum256([]byte(x.Code + pin))
	t, err := s.DB.Sys.Exec(ctx, "UPDATE paper_people SET pin=$2,pin_at=now(),pin_tries=0 WHERE id=$1 AND (pin_at IS NULL OR pin_at<now()-interval '40 seconds')", x.ID, sum[:])
	if err != nil {
		return "", err
	}
	company := s.brand(ctx, p.Company).Customer
	way, to := s.pinWay(ctx, p, x)
	if t.RowsAffected() == 0 { // one is on the way
		return to, nil
	}
	text := p.fill(p.t("pin_t"), x, map[string]string{"company": company, "code": pin})
	switch way {
	case "sms":
		_, err = s.sendSMS(ctx, outSMS{Company: p.Company, Phone: x.Phone, Text: text, Source: "document", Contact: deref(x.Contact)})
	case "email":
		err = s.mail(ctx, outMail{Company: p.Company, Kind: "document", To: x.Email, Contact: deref(x.Contact), Subject: p.fill(p.t("pin"), x, map[string]string{"code": pin}), Text: text})
	default:
		err = errNoSMS
	}
	if err != nil {
		slog.Info("document code", "paper", p.ID, "err", err)
		return "", conflict(p.t("pin_no"))
	}
	return to, nil
}

// pinWay prefers the way that the link did not take, so that the code proves something new.
func (s *Server) pinWay(ctx context.Context, p *signPaper, x *paperPerson) (way, shown string) {
	_, e := s.smsFrom(ctx, p.Company, 0)
	sms, mail := e == nil && x.Phone != "", x.Email != ""
	if sms && (x.Way != "sms" || !mail) {
		d := digitsOf(x.Phone)
		return "sms", "••••" + d[max(0, len(d)-3):]
	}
	if mail {
		a, b, _ := strings.Cut(x.Email, "@")
		return "email", string([]rune(a)[:1]) + "•••@" + b
	}
	return "", ""
}

func digitsOf(t string) string {
	return strings.Map(func(c rune) rune {
		if c < '0' || c > '9' {
			return -1
		}
		return c
	}, t)
}

func (s *Server) paperPinTry(ctx context.Context, p *signPaper, x *paperPerson, pin, ip string) (bool, error) {
	sum := sha256.Sum256([]byte(x.Code + digitsOf(pin)))
	var ok bool
	err := s.DB.Sys.QueryRow(ctx, `UPDATE paper_people SET pin_tries=pin_tries+1,pin_ok_at=CASE WHEN pin=$2 THEN now() ELSE pin_ok_at END,pin=CASE WHEN pin=$2 THEN NULL ELSE pin END
		WHERE id=$1 AND pin IS NOT NULL AND pin_tries<6 AND pin_at>now()-interval '15 minutes' RETURNING pin IS NULL`, x.ID, sum[:]).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	} else if err != nil || !ok {
		return false, err
	}
	return true, s.paperLog(ctx, s.DB.Sys, p, x.ID, "proved", 0, x.Name, "", ip)
}

// ── the clock ──

func (s *Server) paperTick(ctx context.Context) {
	take := func(q string) (l []int64) {
		rows, err := s.DB.Sys.Query(ctx, q)
		if err == nil {
			l, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		}
		if err != nil && ctx.Err() == nil {
			slog.Error("documents", "err", err)
		}
		return l
	}
	for _, n := range take("UPDATE papers p SET status='expired',updated_at=now() FROM companies c WHERE c.id=p.company_id AND p.status='sent' AND p.ends_on<(now() AT TIME ZONE c.timezone)::date RETURNING p.id") {
		if p, err := readPaper(ctx, s.DB.Sys, "p.id=$1", n); err == nil {
			s.paperLog(ctx, s.DB.Sys, p, 0, "expired", 0, "", "", "")
			s.paperEmit(p, nil, "document.expired", nil)
			s.tellPaper(ctx, p, "Nobody finished “"+p.Title+"” in time. The document ran out.")
		}
	}
	for _, n := range take("SELECT id FROM papers WHERE status='done' AND final_token='' AND token<>'' AND final_tries<6 AND done_at<now()-make_interval(mins=>final_tries*3) AND updated_at<now()-interval '30 seconds' LIMIT 20") {
		if err := s.finishPaper(ctx, n); err != nil {
			slog.Error("signed document", "paper", n, "err", err)
		}
	}
	// Reminders go out in the daytime of the company, and five at most.
	for _, n := range take(`UPDATE paper_people x SET reminded=reminded+1,reminded_at=now() FROM papers p,companies c WHERE p.id=x.paper_id AND c.id=p.company_id AND p.status='sent' AND p.does='sign' AND p.remind>0 AND x.does IN ('sign','approve') AND x.status IN ('sent','seen') AND x.way IN ('email','sms') AND x.reminded<5
		AND greatest(x.sent_at,x.reminded_at)<now()-make_interval(days=>p.remind) AND extract(hour FROM now() AT TIME ZONE c.timezone) BETWEEN 9 AND 18 AND c.status<>'suspended' AND 'crm'=ANY(c.modules) RETURNING x.id`) {
		var paper int64
		if s.DB.Sys.QueryRow(ctx, "SELECT paper_id FROM paper_people WHERE id=$1", n).Scan(&paper) != nil {
			continue
		}
		p, err := readPaper(ctx, s.DB.Sys, "p.id=$1", paper)
		if err != nil {
			continue
		}
		people, _ := paperPeople(ctx, s.DB.Sys, paper)
		if i := slices.IndexFunc(people, func(x paperPerson) bool { return x.ID == n }); i >= 0 {
			if err = s.sendPaperTo(ctx, p, &people[i], "remind", 0); err != nil {
				slog.Info("document reminder", "paper", paper, "err", err)
			}
			s.changed("papers", p.Company)
		}
	}
}

// upload reads a PDF from a form, checks it, and keeps it for a draft.
func (s *Server) paperUpload(ctx context.Context, p *signPaper, name string, in io.Reader) error {
	b, err := io.ReadAll(io.LimitReader(in, paperMost+1))
	if err != nil {
		return err
	}
	if len(b) > paperMost {
		return badField("file", "The file is too large. A document may have 25 MB.")
	}
	b, sizes, err := papers.Clean(b)
	switch {
	case errors.Is(err, papers.ErrLocked):
		return badField("file", "This PDF is protected with a password. Save it without the password first.")
	case errors.Is(err, papers.ErrLong):
		return badField("file", fmt.Sprintf("The PDF has too many pages. A document may have %d.", papers.MostPages))
	case err != nil:
		slog.Info("document upload", "err", err)
		return badField("file", "This is not a PDF that we can read. Print it into a new PDF, and try again.")
	}
	token := secure.Hex(32)
	if err = s.keepPaper(ctx, p.Company, token, b); err != nil {
		return err
	}
	// Places on pages that are gone go too.
	marks := slices.DeleteFunc(append([]papers.Mark{}, p.Marks...), func(m papers.Mark) bool { return m.Page > len(sizes) })
	if p.Made == "text" {
		marks = []papers.Mark{}
	}
	raw, _ := json.Marshal(marks)
	t, err := s.DB.Sys.Exec(ctx, "UPDATE papers SET made='file',token=$2,file_name=$3,size=$4,pages=$5,marks=$6,updated_at=now() WHERE id=$1 AND (status='draft' OR template)", p.ID, token, cleanName(name), len(b), len(sizes), string(raw))
	if err == nil && t.RowsAffected() == 0 {
		err = conflict("This document is out already. Make a copy to change it.")
	}
	if err != nil {
		os.Remove(s.mediaPath(token))
	}
	return err
}
