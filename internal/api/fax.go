package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/fax"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/papers"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/haroon218/call-b/internal/provision"
	"github.com/haroon218/call-b/internal/secure"
)

// Faxes go out from a fax line and come in on a number. The phone system sends and receives the pages (internal/pbx/fax.go).
// Here we make the pages, keep them, and tell people.

const (
	faxMod     = "fax"
	mostFaxes  = 200 // numbers in one go
	mostFaxing = 20 << 20
)

// faxOurs joins a fax with the number that a contact or a company has for faxes.
const faxCols = "t.created_at,t.direction,t.status,t.number,t.ours,t.name,t.title,t.pages,t.pages_done,t.tries,t.max_tries,t.next_at,t.problem,t.contact_id,t.seen_at,t.station,t.rate,t.way,t.seconds,t.about,t.about_id,t.source,t.batch,t.call_id,t.started_at,t.done_at,(t.file_id IS NOT NULL) AS file," +
	"(SELECT k.name FROM contacts k WHERE k.id=t.contact_id) AS contact,(SELECT o.name FROM organizations o WHERE o.id=t.org_id) AS company,(SELECT l.name FROM fax_lines l WHERE l.id=t.line_id) AS line,(SELECT u.name FROM users u WHERE u.id=t.user_id) AS person"

func faxResources() {
	define(&Resource{Name: "fax_lines", Module: faxMod, Label: "Fax lines", One: "fax line", Table: "fax_lines", View: "fax.view", Edit: "fax.edit", Search: []string{"name", "head"}, Order: "t.name", Empty: "A fax line says from which number you send, and who gets what arrives.",
		Extra: "(SELECT n.number FROM numbers n WHERE n.id=t.number_id) AS number,(SELECT coalesce(json_agg(n.number ORDER BY n.number),'[]') FROM numbers n WHERE n.dest_type='fax' AND n.dest_id=t.id) AS only_fax,(SELECT coalesce(json_agg(n.number ORDER BY n.number),'[]') FROM numbers n WHERE n.fax_line_id=t.id AND n.dest_type<>'fax') AS with_calls,(SELECT count(*) FROM faxes x WHERE x.line_id=t.id AND x.created_at>now()-interval '30 days') AS month",
		Fields: []Field{f("name", "Name", "text").R().L(), f("enabled", "On", "bool").D(true).L(), f("number_id", "Number the other side sees", "ref").To("numbers").H("Empty: the number of the trunk."), f("head", "Name at the top of every page", "text").H("At most 50 letters. Empty: the name of your company."),
			f("mail_to", "Send arrived faxes to these email addresses", "text").H("Separate several with a comma."), f("mail_file", "With the pages as a PDF", "bool").D(true).When("mail_to=*").H("Off: only a note that a fax is there."), f("tell_sender", "Email the sender how it went", "bool").D(true),
			f("cover", "Start with a cover page", "bool").D(false), f("cover_text", "Text on the cover page", "long").H("For example who may read the pages. It can be changed for each fax."),
			f("fine", "Fine quality", "bool").D(true).H("Small letters stay readable. A page takes about twice as long."), f("ecm", "Repeat broken parts", "bool").D(true).H("Error correction. Switch it off only when a machine has trouble with it."),
			f("tries", "Tries", "int").D(3).B(1, 10), f("pause_minutes", "Minutes between the tries", "int").D(5).B(1, 240), f("at_once", "Faxes at the same time", "int").D(2).B(1, 50)},
		Before: func(h *hook) error {
			if utf8.RuneCountInString(h.str("head")) > 50 {
				return badField("head", "Use at most 50 letters.")
			}
			if utf8.RuneCountInString(h.str("cover_text")) > 2000 {
				return badField("cover_text", "Use at most 2,000 letters.")
			}
			if v, ok := h.Vals["mail_to"].(string); ok {
				l := addresses(v)
				if len(l) > 10 || slices.ContainsFunc(l, func(a string) bool { return !goodMail(a) }) {
					return badField("mail_to", "Enter at most 10 full email addresses.")
				}
				h.Vals["mail_to"] = strings.Join(l, ", ")
			}
			return nil
		},
		Remove: func(h *hook) error {
			var n int
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT count(*) FROM numbers WHERE dest_type='fax' AND dest_id=$1", h.Row).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return conflict(fmt.Sprintf("%s lead to this fax line. Give them another destination first.", counted(n, "number")))
			}
			_, err := h.Tx.Exec(h.R.Context(), "UPDATE faxes SET status='cancelled',done_at=now() WHERE line_id=$1 AND status='waiting'", h.Row)
			return err
		},
		Done: func(h *hook) error { h.S.faxTrunks(h.R.Context()); return nil }})
	gone := func(h *hook) error {
		var status string
		var files []string
		err := h.Tx.QueryRow(h.R.Context(), "SELECT status,ARRAY(SELECT token FROM media_files m WHERE m.id IN (t.file_id,t.picture_id) AND NOT m.library AND NOT EXISTS (SELECT 1 FROM faxes o WHERE o.id<>t.id AND m.id IN (o.file_id,o.picture_id))) FROM faxes t WHERE t.id=$1", h.Row).Scan(&status, &files)
		if err != nil {
			return err
		}
		if status == "sending" || status == "receiving" {
			return conflict("This fax is on its way. Stop it first.")
		}
		if _, err = h.Tx.Exec(h.R.Context(), "DELETE FROM media_files WHERE token=ANY($1)", files); err == nil {
			for _, t := range files {
				os.Remove(h.S.mediaPath(t))
			}
		}
		return err
	}
	for _, x := range [][3]string{{"faxes_in", "in", "Faxes that arrive on your fax numbers show here."}, {"faxes_out", "out", "Send your first fax. You need a PDF or a picture and the number."}} {
		define(&Resource{Name: x[0], Module: faxMod, Label: map[string]string{"in": "Received faxes", "out": "Sent faxes"}[x[1]], One: "fax", Table: "faxes", Where: "t.direction='" + x[1] + "'", NoCreate: true, View: "fax.view", Edit: "fax.edit", Search: []string{"number", "name", "title", "station"}, Order: "t.created_at DESC,t.id DESC", Empty: x[2],
			Extra: faxCols, Fields: []Field{f("line_id", "Fax line", "ref").To("fax_lines").RO()}, Remove: gone})
	}
}

func addresses(v string) (l []string) {
	for _, a := range strings.FieldsFunc(v, func(c rune) bool { return c == ',' || c == ';' || c == ' ' || c == '\n' }) {
		if !slices.Contains(l, strings.ToLower(a)) {
			l = append(l, strings.ToLower(a))
		}
	}
	return
}

type faxTo struct {
	Number  string `json:"number"`
	Name    string `json:"name"`
	Contact int64  `json:"contact_id"`
	Org     int64  `json:"organization_id"`
}

type faxCover struct {
	On      *bool  `json:"on"`
	To      string `json:"to"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

// faxJob is a fax that somebody wants to send.
type faxJob struct {
	Line    int64      `json:"line_id"`
	To      []faxTo    `json:"to"`
	Files   []int64    `json:"files"`
	About   string     `json:"about"` // quote, bill or paper: its pages go along
	AboutID int64      `json:"about_id"`
	Title   string     `json:"title"`
	Cover   faxCover   `json:"cover"`
	Fine    *bool      `json:"fine"`
	At      *time.Time `json:"at"`

	company, user int64
	source        string
	more          []byte // a PDF from the API
	look          func(ctx context.Context, fn func(pgx.Tx) error) error
}

type faxLine struct {
	ID                       int64
	Name, Head, Ours, CoverT string
	Fine, Cover              bool
	Tries                    int
}

func (s *Server) faxLineOf(ctx context.Context, company, id int64) (*faxLine, error) {
	l := &faxLine{}
	err := s.DB.Sys.QueryRow(ctx, `SELECT l.id,l.name,coalesce(nullif(l.head,''),c.name),coalesce(n.number,''),l.cover_text,l.fine,l.cover,l.tries FROM fax_lines l JOIN companies c ON c.id=l.company_id LEFT JOIN numbers n ON n.id=l.number_id
		WHERE l.company_id=$1 AND l.enabled AND ($2::bigint=0 OR l.id=$2) ORDER BY l.id LIMIT 1`, company, id).Scan(&l.ID, &l.Name, &l.Head, &l.Ours, &l.CoverT, &l.Fine, &l.Cover, &l.Tries)
	if db.NotFound(err) {
		if id == 0 {
			return nil, &Err{409, "no_line", "Add a fax line first.", "line_id"}
		}
		return nil, badField("line_id", "This fax line does not exist or is switched off.")
	}
	return l, err
}

func faxPDF(field string, b []byte) ([]byte, []papers.Size, error) {
	b, sizes, err := papers.Clean(b)
	switch {
	case errors.Is(err, papers.ErrLocked):
		return nil, nil, badField(field, "This PDF is protected with a password. Save it without the password first.")
	case errors.Is(err, papers.ErrLong):
		return nil, nil, badField(field, fmt.Sprintf("The PDF has too many pages. A fax may have %d.", papers.MostPages))
	case err != nil:
		return nil, nil, badField(field, "We cannot read this file. Print it into a PDF, and try again.")
	}
	return b, sizes, nil
}

// faxPages draws everything that goes out, as the other side will see it.
func (s *Server) faxPages(ctx context.Context, j *faxJob, l *faxLine, to faxTo) ([]*fax.Page, error) {
	type doc struct {
		pdf   []byte
		sizes []papers.Size
	}
	var docs []doc
	add := func(field string, b []byte) error {
		b, sizes, err := faxPDF(field, b)
		if err == nil {
			docs = append(docs, doc{b, sizes})
		}
		return err
	}
	if j.About != "" {
		b, title, err := s.faxAbout(ctx, j)
		if err != nil {
			return nil, err
		}
		if j.Title = first(strings.TrimSpace(j.Title), title); len(b) > 0 {
			if err = add("about", b); err != nil {
				return nil, err
			}
		}
	}
	if len(j.more) > 0 {
		if err := add("file", j.more); err != nil {
			return nil, err
		}
	}
	for _, n := range j.Files {
		m, err := s.fileOf(ctx, j.company, n)
		if err != nil {
			return nil, badField("files", "One of the files is no longer there. Add it again.")
		}
		b, err := os.ReadFile(s.mediaPath(m.Token))
		if err != nil {
			return nil, badField("files", "One of the files is no longer there. Add it again.")
		}
		switch m.Mime {
		case "application/pdf":
		case "image/jpeg", "image/png":
			if b, err = fax.Picture(b); err != nil {
				return nil, badField("files", "We cannot read the picture "+m.Name+".")
			}
		default:
			return nil, badField("files", m.Name+" cannot go out as a fax. Use PDF, JPG or PNG.")
		}
		if err = add("files", b); err != nil {
			return nil, err
		}
		j.Title = first(strings.TrimSpace(j.Title), strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(m.Name, ".pdf"), ".jpg"), ".png"))
	}
	with := l.Cover
	if j.Cover.On != nil {
		with = *j.Cover.On
	}
	pages := 0
	for _, d := range docs {
		pages += len(d.sizes)
	}
	if !with && pages == 0 {
		return nil, badField("files", "Add what you want to send: a file, or a text on the cover page.")
	}
	if with {
		pages++
		b, err := s.faxCover(ctx, j, l, to, pages)
		if err != nil {
			return nil, err
		}
		var sizes []papers.Size
		if b, sizes, err = papers.Clean(b); err != nil {
			return nil, err
		}
		pages += len(sizes) - 1
		docs = append([]doc{{b, sizes}}, docs...)
	}
	if pages > papers.MostPages {
		return nil, badField("files", fmt.Sprintf("That is too long. A fax may have %d pages.", papers.MostPages))
	}
	fine := l.Fine
	if j.Fine != nil {
		fine = *j.Fine
	}
	out := []*fax.Page{}
	for _, d := range docs {
		p, err := fax.FromPDF(ctx, d.pdf, d.sizes, fine)
		if err != nil {
			slog.Error("pages of a fax", "company", j.company, "err", err)
			return nil, badField("files", "We cannot turn this file into pages for a fax. Print it into a new PDF, and try again.")
		}
		out = append(out, p...)
	}
	return out, nil
}

// faxAbout makes the PDF of a quote, an invoice or a document. j.look reads with the rights of the person.
func (s *Server) faxAbout(ctx context.Context, j *faxJob) (b []byte, title string, err error) {
	table := map[string]string{"quote": "quotes", "bill": "bills", "paper": "papers"}[j.About]
	if table == "" {
		return nil, "", badField("about", "Choose a quote, an invoice or a document.")
	}
	var ok bool
	if err = j.look(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT true FROM "+table+" WHERE id=$1", j.AboutID).Scan(&ok)
	}); err != nil {
		return nil, "", badField("about", "This does not exist any more.")
	}
	letters := conflict("We cannot write these letters into a file. Print it in the browser into a PDF, and send that.")
	switch j.About {
	case "quote":
		q, err := readQuote(ctx, s.DB.Sys, "q.id=$1 AND q.company_id=$2", j.AboutID, j.company)
		if err != nil {
			return nil, "", err
		}
		d, _, err := s.buildQuote(ctx, q)
		if err != nil {
			return nil, "", err
		}
		if !d.plain() {
			return nil, "", letters
		}
		b, err = s.quotePDF(ctx, q, d)
		return b, "Quote " + d.Number, err
	case "bill":
		x, err := readBill(ctx, s.DB.Sys, "b.id=$1 AND b.company_id=$2", j.AboutID, j.company)
		if err != nil {
			return nil, "", err
		}
		d, err := s.buildBill(ctx, x)
		if err != nil {
			return nil, "", err
		}
		if !d.plain() {
			return nil, "", letters
		}
		b, err = s.billPDF(ctx, x, d)
		return b, "Invoice " + d.Number, err
	}
	p, err := readPaper(ctx, s.DB.Sys, "p.id=$1 AND p.company_id=$2", j.AboutID, j.company)
	if err != nil {
		return nil, "", err
	}
	if p.Token == "" && p.FinalToken == "" {
		m, err := s.makePaper(ctx, p, nil)
		if err != nil {
			return nil, "", err
		}
		return m.File, p.Title, nil
	}
	b, err = s.paperFile(ctx, p)
	return b, p.Title, err
}

func (s *Server) faxCover(ctx context.Context, j *faxJob, l *faxLine, to faxTo, pages int) ([]byte, error) {
	cell := func(v string) string {
		return strings.NewReplacer("|", "/", "\n", " ", "*", "", "[", "(", "]", ")").Replace(strings.TrimSpace(v))
	}
	z, err := time.LoadLocation(s.zone(ctx, j.company))
	if err != nil {
		z = time.UTC
	}
	var b strings.Builder
	from := l.Head
	if j.user != 0 {
		var name string
		if s.DB.Sys.QueryRow(ctx, "SELECT name FROM users WHERE id=$1", j.user).Scan(&name) == nil {
			from = name + ", " + l.Head
		}
	}
	b.WriteString("# Fax\n\n| | |\n")
	for _, r := range [][2]string{{"To", first(j.Cover.To, to.Name)}, {"Fax number", plus(to.Number)}, {"From", from}, {"Our fax number", plus(l.Ours)}, {"Date", time.Now().In(z).Format("2 January 2006")}, {"Pages", fmt.Sprint(pages) + " with this one"}, {"About", first(j.Cover.Subject, j.Title)}} {
		if v := cell(r[1]); v != "" {
			fmt.Fprintf(&b, "| **%s** | %s |\n", r[0], v)
		}
	}
	text := strings.TrimSpace(first(j.Cover.Text, l.CoverT))
	if utf8.RuneCountInString(text) > 3000 {
		return nil, badField("cover", "Use at most 3,000 letters on the cover page.")
	}
	b.WriteString("\n" + plainValue.Replace(text) + "\n")
	look := s.brand(ctx, j.company)
	h := papers.Head{Name: l.Head, Title: "Fax", Words: map[string]string{}}
	if !papers.Fits(b.String()) || !papers.Fits(l.Head) {
		return nil, badField("cover", "We cannot write these letters on a cover page. Make the page yourself, and add it as a PDF.")
	}
	if look.Logo != "" {
		var mime string
		if s.DB.Sys.QueryRow(ctx, "SELECT logo,logo_mime FROM brands WHERE id=$1", look.ID).Scan(&h.Logo, &mime) == nil {
			h.Type = map[string]string{"image/png": "PNG", "image/jpeg": "JPG"}[mime]
		}
	}
	f, _, _, err := papers.Write(h, b.String(), func(string) int { return 0 })
	return f, err
}

// faxPeople checks the numbers, and finds out whose they are.
func (s *Server) faxPeople(ctx context.Context, j *faxJob) ([]faxTo, error) {
	out, seen := []faxTo{}, map[string]bool{}
	country := s.countryOf(ctx, j.company)
	for _, t := range j.To {
		if t.Contact != 0 || t.Org != 0 {
			table, id := "contacts", t.Contact
			if id == 0 {
				table, id = "organizations", t.Org
			}
			var number, name string
			sql := "SELECT coalesce(nullif(fax,''),phone),name FROM " + table + " WHERE id=$1"
			if table == "contacts" {
				sql = "SELECT coalesce(nullif(k.fax,''),(SELECT nullif(o.fax,'') FROM organizations o WHERE o.id=k.org_id),k.phone),k.name FROM contacts k WHERE k.id=$1"
			}
			if err := j.look(ctx, func(tx pgx.Tx) error { return tx.QueryRow(ctx, sql, id).Scan(&number, &name) }); err != nil {
				return nil, badField("to", "One of the people no longer exists.")
			}
			t.Number, t.Name = first(strings.TrimSpace(t.Number), number), first(strings.TrimSpace(t.Name), name)
		}
		n := NormPhone(t.Number, country)
		if len(n) < 3 || len(n) > 15 {
			return nil, badField("to", first(t.Name, "“"+cutRunes(t.Number, 30)+"”")+" has no number that we can send a fax to.")
		}
		if seen[n] {
			continue
		}
		seen[n] = true
		t.Number, t.Name = n, cutRunes(clean(strings.TrimSpace(t.Name)), 120)
		if t.Contact == 0 {
			s.DB.Sys.QueryRow(ctx, faxWho, j.company, n).Scan(&t.Contact, &t.Org)
		}
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil, badField("to", "Enter a fax number.")
	}
	if len(out) > mostFaxes {
		return nil, badField("to", fmt.Sprintf("Send to at most %d numbers in one go.", mostFaxes))
	}
	if len(out) > 1 { // what goes to many is an offer: who does not want calls gets none
		kept := out[:0]
		for _, t := range out {
			var no bool
			s.DB.Sys.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM dnc WHERE company_id=$1 AND phone=$2)", j.company, t.Number).Scan(&no)
			if !no {
				kept = append(kept, t)
			}
		}
		if out = kept; len(out) == 0 {
			return nil, badField("to", "All these numbers are on your list “Do not call”.")
		}
	}
	return out, nil
}

// faxWho finds the contact and the company of a number: their fax number first, then their phone number.
const faxWho = `SELECT coalesce((SELECT k.id FROM contacts k WHERE k.company_id=$1 AND k.fax='+'||$2 ORDER BY k.id LIMIT 1),CASE WHEN NOT EXISTS (SELECT 1 FROM organizations o WHERE o.company_id=$1 AND o.fax='+'||$2) THEN find_contact($1,$2,'') END,0),
	coalesce((SELECT o.id FROM organizations o WHERE o.company_id=$1 AND o.fax='+'||$2 ORDER BY o.id LIMIT 1),0)`

// faxSend makes the pages and puts one fax for each number in the queue.
func (s *Server) faxSend(ctx context.Context, j *faxJob) (ids []int64, batch string, skipped int, err error) {
	l, err := s.faxLineOf(ctx, j.company, j.Line)
	if err != nil {
		return nil, "", 0, err
	}
	asked := len(j.To)
	to, err := s.faxPeople(ctx, j)
	if err != nil {
		return nil, "", 0, err
	}
	at := time.Now()
	if j.At != nil && j.At.After(at) {
		if at = *j.At; at.After(time.Now().AddDate(0, 0, 90)) {
			return nil, "", 0, badField("at", "Choose a time in the next 90 days.")
		}
	}
	if len(to) > 1 {
		batch = secure.Hex(6)
	}
	with := l.Cover
	if j.Cover.On != nil {
		with = *j.Cover.On
	}
	var pdf, pic *mediaFile
	var pages int
	for i, t := range to {
		if i == 0 || with { // a cover page names who gets it
			p, err := s.faxPages(ctx, j, l, t)
			if err != nil {
				return ids, batch, 0, err
			}
			fine := l.Fine
			if j.Fine != nil {
				fine = *j.Fine
			}
			raw := fax.TIFF(p, fine)
			b, n, err := fax.ToPDF(raw)
			if err != nil {
				return ids, batch, 0, err
			}
			pages = n
			name := cutRunes(cleanName(first(j.Title, "Fax")), 100)
			if pic, err = s.keepFile(ctx, j.company, name+".tif", "image/tiff", raw); err != nil {
				return ids, batch, 0, err
			}
			if pdf, err = s.keepFile(ctx, j.company, name+".pdf", "application/pdf", b); err != nil {
				return ids, batch, 0, err
			}
		}
		var n int64
		if err = s.DB.Sys.QueryRow(ctx, `INSERT INTO faxes(company_id,line_id,direction,number,ours,name,title,contact_id,org_id,user_id,pages,max_tries,next_at,file_id,picture_id,about,about_id,source,batch)
			VALUES($1,$2,'out',$3,$4,$5,$6,nullif($7::bigint,0),nullif($8::bigint,0),nullif($9::bigint,0),$10,$11,$12,$13,$14,$15,nullif($16::bigint,0),$17,$18) RETURNING id`,
			j.company, l.ID, t.Number, l.Ours, t.Name, cutRunes(clean(first(strings.TrimSpace(j.Title), "Fax")), 200), t.Contact, t.Org, j.user, pages, l.Tries, at, pdf.ID, pic.ID, j.About, j.AboutID, first(j.source, "panel"), batch).Scan(&n); err != nil {
			return ids, batch, 0, err
		}
		ids = append(ids, n)
	}
	if s.PBX != nil {
		s.PBX.KickFax()
	}
	s.changed("faxes_out", j.company)
	return ids, batch, asked - len(to), nil
}

// FaxCame keeps the pages of a fax that arrived, and tells everybody who waits for it.
func (s *Server) FaxCame(g pbx.FaxIn) {
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Minute)
	defer stop()
	var company int64
	var line *int64
	var number, ours, lineName, mailTo string
	var withFile bool
	if err := s.DB.Sys.QueryRow(ctx, "SELECT f.company_id,f.line_id,f.number,f.ours,coalesce(l.name,''),coalesce(l.mail_to,''),coalesce(l.mail_file,true) FROM faxes f LEFT JOIN fax_lines l ON l.id=f.line_id WHERE f.id=$1", g.ID).Scan(&company, &line, &number, &ours, &lineName, &mailTo, &withFile); err != nil {
		slog.Error("fax from outside", "id", g.ID, "err", err)
		return
	}
	var file, pic *mediaFile
	pages := 0
	var pdf []byte
	if raw, err := os.ReadFile(g.File); err == nil && len(raw) > 0 {
		if b, n, e := fax.ToPDF(raw); e == nil && n > 0 {
			pdf, pages = b, n
			name := "Fax from " + first(plus(number), "a hidden number")
			if file, err = s.keepFile(ctx, company, name+".pdf", "application/pdf", b); err != nil {
				slog.Error("pages of a fax", "id", g.ID, "err", err)
			}
			pic, _ = s.keepFile(ctx, company, name+".tif", "image/tiff", raw)
		} else if e != nil {
			slog.Warn("pages of a fax", "id", g.ID, "err", e)
		}
	}
	status := "failed"
	switch {
	case g.OK && pages > 0:
		status, g.Problem = "done", ""
	case pages > 0:
		status = "partly"
	case g.OK:
		g.Problem = "The other machine sent no page."
	}
	var contact, org int64
	s.DB.Sys.QueryRow(ctx, faxWho, company, number).Scan(&contact, &org)
	id := func(m *mediaFile) int64 {
		if m == nil {
			return 0
		}
		return m.ID
	}
	station := strings.TrimSpace(clean(g.Station))
	if _, err := s.DB.Sys.Exec(ctx, `UPDATE faxes SET status=$2,problem=$3,pages=$4,pages_done=$4,file_id=nullif($5::bigint,0),picture_id=nullif($6::bigint,0),contact_id=nullif($7::bigint,0),org_id=nullif($8::bigint,0),station=$9,rate=$10,way=$11,seconds=$12,done_at=now(),
		name=coalesce((SELECT name FROM contacts WHERE id=nullif($7::bigint,0)),(SELECT name FROM organizations WHERE id=nullif($8::bigint,0)),'') WHERE id=$1`, g.ID, status, g.Problem, pages, id(file), id(pic), contact, org, cutRunes(station, 40), g.Rate, g.Way, g.Seconds); err != nil {
		slog.Error("fax from outside", "id", g.ID, "err", err)
		return
	}
	s.changed("faxes_in", company)
	if pages == 0 { // somebody only called, or the line was bad: it is in the list, nobody is disturbed
		return
	}
	who := s.faxName(ctx, g.ID)
	what := counted(pages, "page")
	text := fmt.Sprintf("A fax from %s arrived with %s.", who, what)
	if status == "partly" {
		text = fmt.Sprintf("A fax from %s broke off after %s.", who, what)
	}
	s.Hub.ToPerm(company, "fax.view", "notice", M{"text": text, "path": "/faxes/" + itoa(g.ID), "about": "faxes", "contact_id": contact})
	for _, a := range addresses(mailTo) {
		m := outMail{Company: company, Kind: "notice", To: a, Once: fmt.Sprintf("fax-%d-%s", g.ID, a), Subject: "Fax from " + who + ", " + what, Text: text + "\n\nFax line: " + lineName + "\nOur number: " + plus(ours) + "\nTheir number: " + first(plus(number), "hidden"), Button: "Open the fax", Link: s.Cfg.PublicURL + "/faxes/" + itoa(g.ID)}
		if withFile && len(pdf) > 0 && len(pdf) < 15<<20 {
			m.Attach = []mailData{{"fax-" + itoa(g.ID) + ".pdf", "application/pdf", pdf}}
		}
		if err := s.mail(ctx, m); err != nil && !errors.Is(err, errNoMail) {
			slog.Info("email with a fax", "id", g.ID, "err", err)
		}
	}
	s.Emit(company, "fax.received", s.faxEvent(ctx, g.ID))
}

func (s *Server) faxName(ctx context.Context, id int64) (v string) {
	s.DB.Sys.QueryRow(ctx, "SELECT coalesce(nullif(name,''),(SELECT name FROM contacts k WHERE k.id=f.contact_id),CASE WHEN number<>'' THEN '+'||number END,nullif(station,''),'a hidden number') FROM faxes f WHERE id=$1", id).Scan(&v)
	return
}

func (s *Server) faxEvent(ctx context.Context, id int64) M {
	m, _ := s.oneM(ctx, `SELECT f.id,f.id AS fax_id,f.status,CASE WHEN f.number<>'' THEN '+'||f.number ELSE '' END AS phone,CASE WHEN f.ours<>'' THEN '+'||f.ours ELSE '' END AS our_number,f.name,f.title,f.pages,f.pages_done,f.tries,f.problem,f.contact_id,f.user_id,f.station,coalesce(l.name,'') AS line,f.created_at,f.done_at
		FROM faxes f LEFT JOIN fax_lines l ON l.id=f.line_id WHERE f.id=$1`, id)
	return m
}

// FaxSent runs when a fax got through or when the last try failed.
func (s *Server) FaxSent(n int64) {
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	var company int64
	var user *int64
	var status, problem, title, mail string
	var pages, done int
	var tell bool
	if err := s.DB.Sys.QueryRow(ctx, "SELECT f.company_id,f.user_id,f.status,f.problem,f.title,f.pages,f.pages_done,coalesce(l.tell_sender,false),coalesce(u.email,'') FROM faxes f LEFT JOIN fax_lines l ON l.id=f.line_id LEFT JOIN users u ON u.id=f.user_id WHERE f.id=$1", n).Scan(&company, &user, &status, &problem, &title, &pages, &done, &tell, &mail); err != nil {
		return
	}
	s.changed("faxes_out", company)
	if status != "done" && status != "failed" {
		return
	}
	who := s.faxName(ctx, n)
	text := fmt.Sprintf("The fax “%s” to %s got through with %s.", title, who, counted(pages, "page"))
	if status == "failed" {
		text = fmt.Sprintf("The fax “%s” to %s did not get through. %s", title, who, problem)
		if done > 0 {
			text += fmt.Sprintf(" %d of %s arrived.", done, counted(pages, "page"))
		}
	}
	if user != nil {
		m := M{"text": text, "path": "/faxes/" + itoa(n), "about": "faxes"}
		if status == "failed" {
			m["kind"] = "error"
		}
		s.Hub.ToUser(*user, "notice", m)
		if tell && mail != "" {
			subject := "Fax sent: " + title
			if status == "failed" {
				subject = "Fax not sent: " + title
			}
			if err := s.mail(ctx, outMail{Company: company, Kind: "notice", To: mail, Once: fmt.Sprintf("fax-sent-%d-%s", n, time.Now().Format("200601021504")), Subject: subject, Text: text, Button: "Open the fax", Link: s.Cfg.PublicURL + "/faxes/" + itoa(n)}); err != nil && !errors.Is(err, errNoMail) {
				slog.Info("email about a fax", "id", n, "err", err)
			}
		}
	}
	s.Emit(company, map[string]string{"done": "fax.sent", "failed": "fax.failed"}[status], s.faxEvent(ctx, n))
}

// faxFile is the PDF of a fax.
func (s *Server) faxFile(ctx context.Context, company, id int64) ([]byte, string, error) {
	var token, name string
	err := s.DB.Sys.QueryRow(ctx, "SELECT m.token,m.name FROM faxes f JOIN media_files m ON m.id=f.file_id WHERE f.id=$1 AND f.company_id=$2", id, company).Scan(&token, &name)
	if err != nil {
		return nil, "", &Err{404, "not_found", "This fax has no pages.", ""}
	}
	b, err := os.ReadFile(s.mediaPath(token))
	if err != nil {
		return nil, "", &Err{404, "not_found", "The file is no longer stored.", ""}
	}
	return b, strings.TrimSuffix(name, ".pdf"), nil
}

func (s *Server) faxAgain(ctx context.Context, company, id int64) error {
	t, err := s.DB.Sys.Exec(ctx, `UPDATE faxes f SET status='waiting',problem='',done_at=NULL,next_at=now(),max_tries=f.tries+greatest(1,(SELECT l.tries FROM fax_lines l WHERE l.id=f.line_id)),pages_done=CASE WHEN pages_done>=pages THEN 0 ELSE pages_done END
		WHERE f.id=$1 AND f.company_id=$2 AND f.direction='out' AND f.status IN ('failed','cancelled','waiting') AND EXISTS (SELECT 1 FROM fax_lines l WHERE l.id=f.line_id AND l.enabled) AND EXISTS (SELECT 1 FROM media_files m WHERE m.id=f.picture_id)`, id, company)
	if err == nil && t.RowsAffected() == 0 {
		return conflict("This fax cannot be sent again. Its fax line or its pages are gone, or it is on its way.")
	}
	if err == nil && s.PBX != nil {
		s.PBX.KickFax()
	}
	s.changed("faxes_out", company)
	return err
}

func (s *Server) faxStop(ctx context.Context, company, id int64) error {
	var was string
	err := s.DB.Sys.QueryRow(ctx, "UPDATE faxes f SET status='cancelled',done_at=now(),problem='' FROM (SELECT id,status FROM faxes WHERE id=$1 AND company_id=$2 AND direction='out' FOR UPDATE) o WHERE o.id=f.id AND o.status IN ('waiting','sending') RETURNING o.status", id, company).Scan(&was)
	if db.NotFound(err) {
		return conflict("This fax is already over.")
	}
	if err == nil && was == "sending" && s.PBX != nil {
		s.PBX.StopFax(id)
	}
	s.changed("faxes_out", company)
	return err
}

func (s *Server) faxRoutes() {
	h := s.handle
	one := func(r *http.Request, id *Ident) (n int64, err error) {
		if n, err = pathID(r, "id"); err != nil {
			return
		}
		var ok bool
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), "SELECT true FROM faxes WHERE id=$1", n).Scan(&ok)
		})
		if db.NotFound(err) {
			err = notFound()
		}
		return
	}
	job := func(r *http.Request, id *Ident) (*faxJob, error) {
		j := &faxJob{}
		if err := body(r, j); err != nil {
			return nil, err
		}
		j.company, j.user = id.Company, id.User
		j.look = func(ctx context.Context, fn func(pgx.Tx) error) error { return s.tenant(r, id, fn) }
		if p := map[string]string{"quote": "deals.view", "bill": "bills.view", "paper": "papers.view"}[j.About]; p != "" {
			if err := id.allow(p); err != nil {
				return nil, err
			}
		}
		if len(j.Files) > 20 {
			return nil, badField("files", "Add at most 20 files.")
		}
		return j, nil
	}
	h("POST /api/fax-files", "fax.send", func(r *http.Request, id *Ident) (any, error) {
		m, err := s.takeFile(r, id, false)
		if err != nil {
			return nil, err
		}
		if !slices.Contains([]string{"application/pdf", "image/jpeg", "image/png"}, m.Mime) {
			return nil, badField("file", "Use a PDF, JPG or PNG. Programs such as Word can save a PDF.")
		}
		if m.Mime == "application/pdf" {
			b, err := os.ReadFile(s.mediaPath(m.Token))
			if err != nil {
				return nil, err
			}
			_, sizes, err := faxPDF("file", b)
			if err != nil {
				return nil, err
			}
			return M{"id": m.ID, "name": m.Name, "pages": len(sizes)}, nil
		}
		return M{"id": m.ID, "name": m.Name, "pages": 1}, nil
	})
	// The pages in black and white, as they come out of the other machine.
	h("POST /api/faxes/preview", "fax.send", func(r *http.Request, id *Ident) (any, error) {
		j, err := job(r, id)
		if err != nil {
			return nil, err
		}
		l, err := s.faxLineOf(r.Context(), id.Company, j.Line)
		if err != nil {
			return nil, err
		}
		to := faxTo{}
		if l, e := s.faxPeople(r.Context(), j); e == nil {
			to = l[0]
		}
		p, err := s.faxPages(r.Context(), j, l, to)
		if err != nil {
			return nil, err
		}
		b, _, err := fax.ToPDF(fax.TIFF(p, l.Fine))
		if err != nil {
			return nil, err
		}
		return fileReply(func(w http.ResponseWriter, r *http.Request) { sendPDF(w, "Preview", b, true) }), nil
	})
	h("POST /api/faxes", "fax.send", func(r *http.Request, id *Ident) (any, error) {
		j, err := job(r, id)
		if err != nil {
			return nil, err
		}
		ids, batch, skipped, err := s.faxSend(r.Context(), j)
		if err != nil {
			return nil, err
		}
		s.audit(r, id, "sent a fax", "faxes", ids[0], M{"numbers": len(ids), "title": j.Title})
		return M{"ids": ids, "batch": batch, "skipped": skipped}, nil
	})
	h("GET /api/fax-list", "fax.view", func(r *http.Request, id *Ident) (any, error) {
		v, ctx := r.URL.Query(), r.Context()
		dir, n := "out", qInt(r, "limit", 50, 200)
		if v.Get("dir") == "in" {
			dir = "in"
		}
		const what = " FROM faxes t WHERE t.direction=$1 AND ($2='' OR strpos(lower(concat_ws(' ',t.name,t.number,t.title,t.station)),lower($2))>0) AND ($3::bigint=0 OR t.line_id=$3) AND ($4::bigint=0 OR t.contact_id=$4) AND ($5::bigint=0 OR t.user_id=$5)"
		const state = "CASE WHEN t.direction='in' AND t.seen_at IS NULL AND t.pages>0 THEN 'new' WHEN t.direction='out' AND t.status='waiting' AND t.tries=0 AND t.next_at>now()+interval '1 minute' THEN 'later' ELSE t.status END"
		var mine int64
		if v.Get("mine") != "" {
			mine = id.User
		}
		q := strings.TrimLeft(strings.TrimSpace(v.Get("q")), "+")
		args := []any{dir, q, qInt(r, "line", 0, 1<<62), qInt(r, "contact", 0, 1<<62), mine}
		var rows, counts json.RawMessage
		err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
			if counts, err = db.List(ctx, tx, "SELECT "+state+" AS state,count(*) AS n"+what+" GROUP BY 1", args...); err == nil {
				rows, err = db.List(ctx, tx, "SELECT t.id,"+state+" AS state,"+faxCols+what+" AND ($6='' OR "+state+"=$6) ORDER BY t.created_at DESC,t.id DESC LIMIT $7 OFFSET $8", append(args, v.Get("state"), n+1, qInt(r, "skip", 0, 1<<31))...)
			}
			return
		})
		if err != nil {
			return nil, err
		}
		var l []json.RawMessage
		if err = json.Unmarshal(rows, &l); err != nil {
			return nil, err
		}
		more := len(l) > int(n)
		if more {
			l = l[:n]
		}
		return M{"rows": l, "counts": counts, "more": more}, nil
	})
	h("GET /api/fax-setup", "fax.view", func(r *http.Request, id *Ident) (any, error) {
		return s.oneM(r.Context(), `SELECT (SELECT coalesce(json_agg(json_build_object('id',l.id,'name',l.name,'number',(SELECT number FROM numbers n WHERE n.id=l.number_id),'cover',l.cover,'cover_text',l.cover_text,'fine',l.fine) ORDER BY l.id),'[]') FROM fax_lines l WHERE l.company_id=$1 AND l.enabled) AS lines,
			EXISTS (SELECT 1 FROM numbers n WHERE n.company_id=$1 AND (n.dest_type='fax' OR n.fax_line_id IS NOT NULL)) AS receives,(SELECT count(*) FROM faxes f WHERE f.company_id=$1 AND f.direction='in' AND f.seen_at IS NULL AND f.pages>0) AS unread`, id.Company)
	})
	h("GET /api/faxes/{id}", "fax.view", func(r *http.Request, id *Ident) (any, error) {
		n, err := one(r, id)
		if err != nil {
			return nil, err
		}
		m, err := s.oneM(r.Context(), "SELECT t.id,t.line_id,t.max_tries,"+faxCols+",(SELECT x.name FROM trunks x WHERE x.id=t.trunk_id) AS trunk,(SELECT u.name FROM users u WHERE u.id=t.seen_by) AS seen_name,(SELECT coalesce(json_agg(json_build_object('price',g.price,'currency',g.currency) ORDER BY g.id),'[]') FROM call_charges g WHERE g.fax_id=t.id AND g.status='done' AND g.has_price) AS prices FROM faxes t WHERE t.id=$1", n)
		if err != nil {
			return nil, err
		}
		if m["direction"] == "in" && m["seen_at"] == nil && id.User != 0 {
			s.DB.Sys.Exec(r.Context(), "UPDATE faxes SET seen_at=now(),seen_by=$2 WHERE id=$1 AND seen_at IS NULL AND status<>'receiving'", n, id.User)
			s.changed("faxes_in", id.Company)
		}
		return m, nil
	})
	h("GET /api/faxes/{id}/file", "fax.view", func(r *http.Request, id *Ident) (any, error) {
		n, err := one(r, id)
		if err != nil {
			return nil, err
		}
		b, name, err := s.faxFile(r.Context(), id.Company, n)
		if err != nil {
			return nil, err
		}
		return fileReply(func(w http.ResponseWriter, r *http.Request) { sendPDF(w, name, b, r.URL.Query().Get("save") == "") }), nil
	})
	h("POST /api/faxes/{id}/{do}", "fax.view", func(r *http.Request, id *Ident) (any, error) {
		n, err := one(r, id)
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		switch do := r.PathValue("do"); do {
		case "again", "cancel":
			if err = id.allow("fax.send"); err != nil {
				return nil, err
			}
			if do == "again" {
				err = s.faxAgain(ctx, id.Company, n)
			} else {
				err = s.faxStop(ctx, id.Company, n)
			}
			if err == nil {
				s.audit(r, id, map[string]string{"again": "sent a fax again", "cancel": "stopped a fax"}[do], "faxes", n, nil)
			}
			return nil, err
		case "unread":
			_, err = s.DB.Sys.Exec(ctx, "UPDATE faxes SET seen_at=NULL,seen_by=NULL WHERE id=$1", n)
			s.changed("faxes_in", id.Company)
			return nil, err
		case "contact":
			var in struct {
				Contact int64 `json:"contact_id"`
				Keep    bool  `json:"keep"` // the number becomes the fax number of this contact
			}
			if err = body(r, &in); err != nil {
				return nil, err
			}
			err = s.tenant(r, id, func(tx pgx.Tx) error {
				var ok bool
				if in.Contact != 0 && tx.QueryRow(ctx, "SELECT true FROM contacts WHERE id=$1", in.Contact).Scan(&ok) != nil {
					return badField("contact_id", "This contact does not exist.")
				}
				if _, err := tx.Exec(ctx, "UPDATE faxes SET contact_id=nullif($2::bigint,0),name=coalesce((SELECT name FROM contacts WHERE id=$2),'') WHERE id=$1", n, in.Contact); err != nil {
					return err
				}
				if in.Keep && in.Contact != 0 && id.Can("contacts.edit") {
					_, err := tx.Exec(ctx, "UPDATE contacts k SET fax='+'||f.number FROM faxes f WHERE f.id=$1 AND k.id=$2 AND f.number<>'' AND k.fax=''", n, in.Contact)
					return err
				}
				return nil
			})
			s.changed("faxes_in", id.Company)
			return nil, err
		case "mail":
			var in struct{ To, Text string }
			if err = body(r, &in); err != nil {
				return nil, err
			}
			l := addresses(in.To)
			if len(l) == 0 || len(l) > 10 || slices.ContainsFunc(l, func(a string) bool { return !goodMail(a) }) {
				return nil, badField("to", "Enter up to 10 full email addresses.")
			}
			b, name, err := s.faxFile(ctx, id.Company, n)
			if err != nil {
				return nil, err
			}
			for _, a := range l {
				if err = s.mail(ctx, outMail{Company: id.Company, Kind: "notice", To: a, By: id.User, Subject: name, Text: first(strings.TrimSpace(in.Text), "Here is the fax."), Reply: id.Email, Attach: []mailData{{fileWord(name) + ".pdf", "application/pdf", b}}}); err != nil {
					if errors.Is(err, errNoMail) {
						return nil, conflict("Set up a mail server first.")
					}
					return nil, badField("to", "We cannot write to "+a+": "+err.Error()+".")
				}
			}
			s.audit(r, id, "sent a fax by email", "faxes", n, M{"to": l})
			return nil, nil
		}
		return nil, notFound()
	})
	s.v1("GET /v1/faxes", "faxes", func(r *http.Request, k *apiKey) (any, error) {
		n := qInt(r, "limit", 50, 200)
		q := r.URL.Query()
		out, err := s.v1List(r, k, "faxes", v1Fax+" WHERE t.id>$1 AND ($2='' OR t.direction=$2) AND ($3='' OR t.status=$3) AND ($4=0 OR t.contact_id=$4) ORDER BY t.id LIMIT "+itoa(n), qInt(r, "after", 0, 1<<62), q.Get("direction"), q.Get("status"), qInt(r, "contact_id", 0, 1<<62))
		if err == nil {
			out["next"] = nextOf(out["faxes"].(json.RawMessage), n, "id")
		}
		return out, err
	})
	v1 := func(r *http.Request, k *apiKey, id int64) (any, error) {
		return s.v1One(r, k, "fax", v1Fax+" WHERE t.id=$1", id)
	}
	s.v1("GET /v1/faxes/{id}", "faxes", func(r *http.Request, k *apiKey) (any, error) { return v1(r, k, atoi(r.PathValue("id"))) })
	s.v1("GET /v1/faxes/{id}/file", "faxes", func(r *http.Request, k *apiKey) (any, error) {
		b, name, err := s.faxFile(r.Context(), k.Company, atoi(r.PathValue("id")))
		if err != nil {
			return nil, err
		}
		return fileReply(func(w http.ResponseWriter, r *http.Request) { sendPDF(w, name, b, false) }), nil
	})
	s.v1("POST /v1/faxes", "faxes", func(r *http.Request, k *apiKey) (any, error) {
		var in struct {
			To      any       `json:"to"`
			Line    any       `json:"line"`
			Title   string    `json:"title"`
			File    []byte    `json:"file"` // base64
			FileURL string    `json:"file_url"`
			Cover   *faxCover `json:"cover"`
			At      *time.Time
		}
		ctx := r.Context()
		if err := json.NewDecoder(io.LimitReader(r.Body, mostFaxing*3/2)).Decode(&in); err != nil {
			return nil, bad("Send JSON. “file” is a PDF, JPG or PNG in base64.")
		}
		j := &faxJob{Title: in.Title, company: k.Company, source: "api", At: in.At, more: in.File, look: func(ctx context.Context, fn func(pgx.Tx) error) error { return s.DB.Tenant(ctx, k.Company, fn) }}
		if in.Cover != nil {
			j.Cover = *in.Cover
			if j.Cover.On == nil {
				yes := true
				j.Cover.On = &yes
			}
		}
		l, ok := in.To.([]any)
		if !ok {
			l = []any{in.To}
		}
		for _, x := range l {
			if v := strings.TrimSpace(anyText(x)); v != "" {
				j.To = append(j.To, faxTo{Number: v})
			}
		}
		if v := strings.TrimSpace(anyText(in.Line)); v != "" {
			if s.DB.Sys.QueryRow(ctx, "SELECT id FROM fax_lines WHERE company_id=$1 AND (lower(name)=lower($2) OR id::text=$2) ORDER BY id LIMIT 1", k.Company, v).Scan(&j.Line) != nil {
				return nil, badField("line", "This fax line does not exist.")
			}
		}
		if in.FileURL != "" {
			if err := httpURL("file_url", in.FileURL); err != nil {
				return nil, err
			}
			code, b, err := s.Out.Get(ctx, in.FileURL, mostFaxing+1)
			if err != nil {
				return nil, badField("file_url", "We cannot get this file.")
			} else if code != 200 {
				return nil, badField("file_url", fmt.Sprintf("The server of this file answers with %d.", code))
			}
			j.more = b
		}
		if len(j.more) > mostFaxing {
			return nil, badField("file", "The file is too large. It may have 20 MB.")
		}
		if len(j.more) > 0 && !bytes.HasPrefix(j.more, []byte("%PDF")) {
			b, err := fax.Picture(j.more)
			if err != nil {
				return nil, badField("file", "Send a PDF, JPG or PNG.")
			}
			j.more = b
		}
		ids, batch, _, err := s.faxSend(ctx, j)
		if err != nil {
			return nil, err
		}
		if len(ids) == 1 {
			return v1(r, k, ids[0])
		}
		return M{"ids": ids, "batch": batch}, nil
	})
	s.v1("POST /v1/faxes/{id}/cancel", "faxes", func(r *http.Request, k *apiKey) (any, error) {
		n := atoi(r.PathValue("id"))
		if err := s.faxStop(r.Context(), k.Company, n); err != nil {
			return nil, err
		}
		return v1(r, k, n)
	})
}

const v1Fax = "SELECT t.id,t.direction,t.status,CASE WHEN t.number<>'' THEN '+'||t.number ELSE '' END AS number,CASE WHEN t.ours<>'' THEN '+'||t.ours ELSE '' END AS our_number,t.name,t.title,t.pages,t.pages_done,t.tries,t.problem,t.contact_id,(SELECT l.name FROM fax_lines l WHERE l.id=t.line_id) AS line,t.batch,t.created_at,t.done_at FROM faxes t"

func faxReport(sp span, one, list query, grid func(cols, table, at, where string) string) {
	const in = "t.created_at>=$1 AND t.created_at<$2"
	one("totals", "SELECT count(*) FILTER (WHERE t.direction='in' AND t.pages>0) AS received,coalesce(sum(t.pages) FILTER (WHERE t.direction='in'),0)::int AS pages_in,count(*) FILTER (WHERE t.direction='out') AS sent,count(*) FILTER (WHERE t.direction='out' AND t.status='done') AS through,count(*) FILTER (WHERE t.direction='out' AND t.status='failed') AS failed,coalesce(sum(t.pages_done) FILTER (WHERE t.direction='out'),0)::int AS pages_out,coalesce(avg(t.tries) FILTER (WHERE t.direction='out' AND t.status='done'),0)::float8 AS tries,coalesce(sum(t.seconds),0)::int AS seconds,(SELECT coalesce(sum(g.price),0)::float8 FROM call_charges g JOIN faxes t ON t.id=g.fax_id WHERE "+in+") AS cost,(SELECT max(g.currency) FROM call_charges g WHERE g.fax_id IS NOT NULL) AS currency FROM faxes t WHERE "+in, sp.from, sp.to)
	list("series", grid("count(x.id) FILTER (WHERE x.direction='in' AND x.pages>0) AS received,count(x.id) FILTER (WHERE x.direction='out' AND x.status='done') AS sent,count(x.id) FILTER (WHERE x.direction='out' AND x.status='failed') AS failed", "faxes", "created_at", ""), sp.from, sp.to, sp.tz)
	list("lines", "SELECT coalesce(l.name,'Deleted') AS name,count(*) FILTER (WHERE t.direction='in' AND t.pages>0) AS received,count(*) FILTER (WHERE t.direction='out') AS sent,count(*) FILTER (WHERE t.direction='out' AND t.status='done') AS through,count(*) FILTER (WHERE t.direction='out' AND t.status='failed') AS failed,coalesce(sum(t.pages_done),0)::int AS pages FROM faxes t LEFT JOIN fax_lines l ON l.id=t.line_id WHERE "+in+" GROUP BY 1 ORDER BY pages DESC", sp.from, sp.to)
	list("people", "SELECT coalesce(u.name,CASE t.source WHEN 'api' THEN 'API' ELSE 'Automatic' END) AS name,count(*) AS sent,count(*) FILTER (WHERE t.status='done') AS through,count(*) FILTER (WHERE t.status='failed') AS failed,coalesce(sum(t.pages_done),0)::int AS pages FROM faxes t LEFT JOIN users u ON u.id=t.user_id WHERE t.direction='out' AND "+in+" GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
	list("reasons", "SELECT t.problem AS name,count(*) AS n FROM faxes t WHERE t.status IN ('failed','partly') AND t.problem<>'' AND "+in+" GROUP BY 1 ORDER BY 2 DESC LIMIT 20", sp.from, sp.to)
}

// faxStep is the step “Send a fax” of automations and message series.
func (s *Server) faxStep(ctx context.Context, company, contact int64, a action, text string, vars map[string]string) error {
	j := &faxJob{Line: a.Fax, company: company, source: "automation", Title: cutRunes(strings.TrimSpace(flow.Fill(a.Subject, vars)), 120), look: func(ctx context.Context, fn func(pgx.Tx) error) error { return s.DB.Tenant(ctx, company, fn) }}
	yes, no := true, false
	j.Cover = faxCover{On: &yes, Text: text, Subject: j.Title}
	if strings.TrimSpace(text) == "" {
		j.Cover.On = &no
	}
	if a.Way == "paper" {
		for _, x := range [][2]string{{"quote", "quote_id"}, {"bill", "invoice_id"}, {"paper", "document_id"}} {
			if n := atoi(vars[x[1]]); n != 0 {
				j.About, j.AboutID = x[0], n
			}
		}
		// An invoice made from a quote names both. What happened says which one is meant.
		for p, x := range map[string][2]string{"quote.": {"quote", "quote_id"}, "invoice.": {"bill", "invoice_id"}, "document.": {"paper", "document_id"}} {
			if n := atoi(vars[x[1]]); n != 0 && strings.HasPrefix(vars["event"], p) {
				j.About, j.AboutID = x[0], n
			}
		}
		if j.About == "" {
			return errors.New("this event has no quote, invoice or document to send")
		}
	}
	to := faxTo{Contact: contact}
	if a.To == "address" {
		to = faxTo{Number: flow.Fill(a.Address, vars)}
	} else if contact == 0 {
		return errNoContact
	}
	j.To = []faxTo{to}
	_, _, _, err := s.faxSend(ctx, j)
	return err
}

// faxTrunks lets Asterisk listen for fax machines on the trunks where numbers for calls take faxes too, and nowhere else.
func (s *Server) faxTrunks(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT t.id FROM trunks t JOIN ps_endpoints e ON e.id='t'||t.id WHERE t.kind='sip' AND t.enabled AND (coalesce(e.fax_detect,'no')::text='yes')<>"+provision.HearsFax)
	if err != nil {
		slog.Error("trunks with faxes", "err", err)
		return
	}
	l, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, n := range l {
		if err := provision.Trunk(ctx, s.DB.Sys, s.Box, n); err != nil {
			slog.Error("trunk with faxes", "trunk", n, "err", err)
		}
	}
}
