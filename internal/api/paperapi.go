package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/papers"
	"github.com/haroon218/call-b/internal/secure"
)

// What the team uses for documents: the records, the editor, sending, the report and the API.

func paperResources() {
	fields := func(more ...Field) []Field {
		return append([]Field{f("title", "Title", "text").R().L(), f("about", "Notes for the team", "text"), f("does", "What people do", "enum").E("sign", "read").D("sign").L(), f("made", "Made from", "enum").E("text", "file").D("text")}, more...)
	}
	guard := func(h *hook) error {
		if h.New {
			if _, ok := h.Vals["owner_id"]; !ok && h.ID.User != 0 {
				h.Vals["owner_id"] = itoa(h.ID.User)
			}
			return nil
		}
		var state string
		var template bool
		if h.Tx.QueryRow(h.R.Context(), "SELECT status,template FROM papers WHERE id=$1 FOR UPDATE", h.Row).Scan(&state, &template) != nil {
			return notFound()
		}
		if template || state == "draft" {
			return nil
		}
		for k := range h.Vals { // what belongs to the team may change at any time, the document may not
			if !slices.Contains([]string{"about", "owner_id", "deal_id"}, k) {
				return conflict("This document is out already. Make a copy to change it.")
			}
		}
		return nil
	}
	touch := func(h *hook) error {
		ctx := h.R.Context()
		if h.New {
			if _, err := h.Tx.Exec(ctx, `INSERT INTO paper_people(company_id,paper_id,n,part,does,auto) SELECT p.company_id,p.id,v.n,v.part,CASE p.does WHEN 'read' THEN 'read' ELSE 'sign' END,v.auto FROM papers p,(VALUES(1,'Customer','contact'),(2,'Company','owner')) v(n,part,auto)
				WHERE p.id=$1 AND (p.does='sign' OR v.n=1)`, h.Row); err != nil {
				return err
			}
		}
		_, err := h.Tx.Exec(ctx, "UPDATE papers SET updated_at=now() WHERE id=$1", h.Row)
		return err
	}
	define(&Resource{Name: "papers", Module: paperMod, Label: "Documents", One: "document", Table: "papers", View: "papers.view", Edit: "papers.edit", Where: "NOT t.template", Search: []string{"title"}, Find: []string{"(SELECT k.name FROM contacts k WHERE k.id=t.contact_id)"}, Empty: "Send a contract that customers sign on their phone, or a brochure and see who reads it.",
		Fields: fields(f("contact_id", "Contact", "ref").To("contacts").L(), f("deal_id", "Deal", "ref").To("deals").L(), f("owner_id", "Looked after by", "ref").To("users").L(),
			f("status", "Status", "enum").E("draft", "sent", "done", "declined", "expired", "cancelled").RO().L(), f("sent_at", "Sent", "ts").RO().L(), f("done_at", "Finished", "ts").RO().L(), f("ends_on", "Runs out", "date").RO(), f("pages", "Pages", "int").RO(), f("created_at", "Created", "ts").RO()),
		Before: guard, After: touch,
		Remove: func(h *hook) error {
			var state string
			h.Tx.QueryRow(h.R.Context(), "SELECT status FROM papers WHERE id=$1", h.Row).Scan(&state)
			if state == "done" {
				return conflict("Everybody has signed this document. It stays, because it is an agreement.")
			}
			return nil
		}})
	define(&Resource{Name: "paper_templates", Module: paperMod, Label: "Document templates", One: "document template", Table: "papers", View: "papers.view", Edit: "papers.edit", Where: "t.template", Put: map[string]any{"template": true}, Search: []string{"title", "about"}, Order: "t.title", Empty: "Write a contract once, with blanks for the name and the price, and send it with two clicks.",
		Fields: fields(f("owner_id", "Looked after by", "ref").To("users"), f("pages", "Pages", "int").RO(), f("updated_at", "Changed", "ts").RO().L()), Before: guard, After: touch})
}

func (s *Server) ownPaper(r *http.Request, id *Ident) (*signPaper, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	p, err := readPaper(r.Context(), s.DB.Sys, "p.id=$1 AND p.company_id=$2", n, id.Company)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound()
	}
	return p, err
}

// paperDraft is everything that the editor saves in one go. Places point to people by their number in this list.
type paperDraft struct {
	Title     string            `json:"title"`
	About     string            `json:"about"`
	Does      string            `json:"does"`
	Lang      string            `json:"lang"`
	Body      string            `json:"body"`
	Fills     map[string]string `json:"fills"`
	Marks     []papers.Mark     `json:"marks"`
	Contact   *int64            `json:"contact_id"`
	Deal      *int64            `json:"deal_id"`
	Owner     *int64            `json:"owner_id"`
	InOrder   bool              `json:"in_order"`
	Message   string            `json:"message"`
	ValidDays int               `json:"valid_days"`
	Remind    int               `json:"remind"`
	Proof     bool              `json:"proof"`
	Take      bool              `json:"take"`
	OpenAsk   bool              `json:"open_ask"`
	People    []paperPerson     `json:"people"`
}

func (in *paperDraft) check(p *signPaper) error {
	in.Title, in.Message = strings.TrimSpace(clean(in.Title)), strings.TrimSpace(clean(in.Message))
	switch {
	case in.Title == "":
		return badField("title", "Give the document a title.")
	case len(in.Title) > 200:
		return badField("title", "The title is too long.")
	case in.Does != "sign" && in.Does != "read":
		return badField("does", "Choose sign or read.")
	case paperWords[in.Lang] == nil:
		return badField("lang", "Choose one of the languages.")
	case len(in.Body) > 200000:
		return badField("body", "The text is too long.")
	case len(in.Message) > 3000:
		return badField("message", "The message is too long.")
	case len(in.Fills) > 100:
		return badField("fills", "A text can have 100 blanks.")
	case in.ValidDays < 0 || in.ValidDays > 365:
		return badField("valid_days", "Choose 0 to 365 days.")
	case in.Remind < 0 || in.Remind > 30:
		return badField("remind", "Choose 0 to 30 days.")
	case len(in.People) > 30:
		return badField("people", "A document can go to 30 people.")
	}
	in.Body = strings.ReplaceAll(in.Body, "\x00", "")
	for k, v := range in.Fills {
		if len(k) > 60 || len(v) > 2000 {
			return badField("fills", "A value is too long.")
		}
	}
	for i := range in.People {
		x := &in.People[i]
		x.N, x.Name, x.Email, x.Phone, x.Part = i+1, cutRunes(strings.TrimSpace(line(x.Name)), 200), cutRunes(strings.TrimSpace(line(x.Email)), 200), cutRunes(strings.TrimSpace(line(x.Phone)), 40), cutRunes(strings.TrimSpace(line(x.Part)), 60)
		x.Part = strings.NewReplacer("|", "", "]", "", "[", "").Replace(x.Part)
		if in.Does == "read" {
			x.Does = "read"
		}
		if !slices.Contains([]string{"sign", "approve", "copy", "read"}, x.Does) || in.Does == "sign" && x.Does == "read" {
			return badField("people", "Choose what this person does.")
		}
		if x.Way = first(x.Way, "email"); !slices.Contains([]string{"email", "sms", "chat", "link"}, x.Way) || !slices.Contains([]string{"", "contact", "owner"}, x.Auto) {
			return badField("people", "Choose how this person gets the document.")
		}
		if x.Email != "" && !goodMail(x.Email) {
			return badField("people", "“"+x.Email+"” is not a full email address.")
		}
		if x.Part != "" && slices.ContainsFunc(in.People[:i], func(y paperPerson) bool { return strings.EqualFold(y.Part, x.Part) }) {
			return badField("people", "Two people have the role “"+x.Part+"”. Give them different roles.")
		}
	}
	if p.Made == "file" {
		return checkMarks(in.Marks, len(in.People), max(p.Pages, 1))
	}
	in.Marks = nil
	return nil
}

func (s *Server) paperSave(r *http.Request, id *Ident, p *signPaper, in *paperDraft) error {
	if !p.Template && p.Status != "draft" {
		return conflict("This document is out already. Make a copy to change it.")
	}
	if err := in.check(p); err != nil {
		return err
	}
	ctx := r.Context()
	fills, _ := json.Marshal(in.Fills)
	if in.Fills == nil {
		fills = []byte("{}")
	}
	marks, _ := json.Marshal(append([]papers.Mark{}, in.Marks...))
	if p.Template {
		in.Contact, in.Deal = nil, nil
	}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		for what, x := range map[string]*int64{"contacts": in.Contact, "deals": in.Deal, "users": in.Owner} { // only what this person may see
			var ok bool
			if x != nil && tx.QueryRow(ctx, "SELECT true FROM "+what+" WHERE id=$1 AND company_id=$2", *x, id.Company).Scan(&ok) != nil {
				return badField(map[string]string{"contacts": "contact_id", "deals": "deal_id", "users": "owner_id"}[what], "This no longer exists.")
			}
		}
		t, err := tx.Exec(ctx, `UPDATE papers SET title=$2,about=$3,does=$4,lang=$5,body=$6,fills=$7,marks=$8,contact_id=$9,deal_id=$10,owner_id=$11,in_order=$12,message=$13,valid_days=$14,remind=$15,proof=$16,take=$17,open_ask=$18,updated_at=now() WHERE id=$1 AND (template OR status='draft')`,
			p.ID, in.Title, cutRunes(clean(in.About), 2000), in.Does, in.Lang, in.Body, string(fills), string(marks), in.Contact, in.Deal, in.Owner, in.InOrder, in.Message, in.ValidDays, in.Remind, in.Proof, in.Take, in.OpenAsk)
		if err != nil {
			return err
		} else if t.RowsAffected() == 0 {
			return conflict("This document is out already. Make a copy to change it.")
		}
		return savePeople(ctx, tx, p, in.People)
	})
	if err == nil {
		s.changed("papers", id.Company)
	}
	return err
}

func savePeople(ctx context.Context, tx pgx.Tx, p *signPaper, l []paperPerson) error {
	if _, err := tx.Exec(ctx, "DELETE FROM paper_people WHERE paper_id=$1", p.ID); err != nil {
		return err
	}
	for _, x := range l {
		if x.Auto != "" { // they are looked up when the document goes out
			x.Name, x.Email, x.Phone, x.Contact, x.User = "", "", "", nil, nil
		}
		for what, y := range map[string]*int64{"contacts": x.Contact, "users": x.User} {
			var ok bool
			if y != nil && tx.QueryRow(ctx, "SELECT true FROM "+what+" WHERE id=$1 AND company_id=$2", *y, p.Company).Scan(&ok) != nil {
				return badField("people", x.Name+" no longer exists.")
			}
		}
		if x.User != nil {
			if err := tx.QueryRow(ctx, "SELECT name,email FROM users WHERE id=$1", *x.User).Scan(&x.Name, &x.Email); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, "INSERT INTO paper_people(company_id,paper_id,n,part,does,auto,name,email,phone,contact_id,user_id,way) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)", p.Company, p.ID, x.N, x.Part, x.Does, x.Auto, x.Name, x.Email, x.Phone, x.Contact, x.User, x.Way); err != nil {
			return err
		}
	}
	return nil
}

// paperCopy starts a document, or a template, from another one. The file stays the same one on the disk; it goes when nobody needs it any more.
func paperCopy(ctx context.Context, tx pgx.Tx, company, from int64, template bool, title string, contact, deal, owner *int64) (n int64, err error) {
	err = tx.QueryRow(ctx, `INSERT INTO papers(company_id,template,title,about,does,made,lang,body,fills,token,file_name,size,pages,marks,contact_id,deal_id,owner_id,from_id,in_order,message,valid_days,remind,proof,take,open_ask)
		SELECT company_id,$3,coalesce(nullif($4,''),title),CASE WHEN template THEN '' ELSE about END,does,made,lang,body,CASE WHEN $3 THEN '{}' ELSE fills END,CASE made WHEN 'file' THEN token ELSE '' END,file_name,CASE made WHEN 'file' THEN size ELSE 0 END,CASE made WHEN 'file' THEN pages ELSE 0 END,CASE made WHEN 'file' THEN marks ELSE '[]' END,
			$5,$6,$7,CASE WHEN template THEN id ELSE from_id END,in_order,message,valid_days,remind,proof,take,open_ask FROM papers WHERE id=$1 AND company_id=$2 RETURNING id`, from, company, template, cutRunes(strings.TrimSpace(title), 200), contact, deal, owner).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, notFound()
	} else if err != nil {
		return 0, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO paper_people(company_id,paper_id,n,part,does,auto,name,email,phone,contact_id,user_id,way) SELECT x.company_id,$2,row_number() OVER (ORDER BY x.n),x.part,x.does,x.auto,CASE WHEN x.auto='' AND NOT ($3 AND x.contact_id IS NOT NULL) THEN x.name ELSE '' END,CASE WHEN x.auto='' AND NOT ($3 AND x.contact_id IS NOT NULL) THEN x.email ELSE '' END,
		CASE WHEN x.auto='' AND NOT ($3 AND x.contact_id IS NOT NULL) THEN x.phone ELSE '' END,CASE WHEN x.auto='' AND NOT $3 THEN x.contact_id END,CASE WHEN x.auto='' THEN x.user_id END,x.way FROM paper_people x WHERE x.paper_id=$1 AND NOT (x.does='read' AND x.way='link' AND x.auto='')`, from, n, template)
	return n, err
}

func (s *Server) paperRoutes() {
	h := s.handle
	one := func(f func(r *http.Request, id *Ident, p *signPaper) (any, error)) handler {
		return func(r *http.Request, id *Ident) (any, error) {
			p, err := s.ownPaper(r, id)
			if err != nil {
				return nil, err
			}
			return f(r, id, p)
		}
	}
	h("GET /api/paper-list", "papers.view", s.paperList)
	h("GET /api/papers/{id}", "papers.view", one(s.paperSee))
	h("PUT /api/papers/{id}", "papers.edit", one(func(r *http.Request, id *Ident, p *signPaper) (any, error) {
		var in paperDraft
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if err := s.paperSave(r, id, p, &in); err != nil {
			return nil, err
		}
		p, err := readPaper(r.Context(), s.DB.Sys, "p.id=$1", p.ID)
		if err != nil {
			return nil, err
		}
		return s.paperSee(r, id, p)
	}))
	h("POST /api/paper-new", "papers.edit", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			From     int64  `json:"from"`
			Template bool   `json:"template"`
			Title    string `json:"title"`
			Contact  *int64 `json:"contact_id"`
			Deal     *int64 `json:"deal_id"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		var n int64
		ctx := r.Context()
		err := s.tenant(r, id, func(tx pgx.Tx) error {
			var ok bool
			if tx.QueryRow(ctx, "SELECT true FROM papers WHERE id=$1", in.From).Scan(&ok) != nil { // with the limits of this person
				return notFound()
			}
			if in.Deal != nil {
				var k *int64
				if tx.QueryRow(ctx, "SELECT contact_id FROM deals WHERE id=$1", *in.Deal).Scan(&k) != nil {
					return badField("deal_id", "This deal does not exist.")
				}
				if in.Contact == nil {
					in.Contact = k
				}
			}
			if in.Contact != nil && tx.QueryRow(ctx, "SELECT true FROM contacts WHERE id=$1", *in.Contact).Scan(&ok) != nil {
				return badField("contact_id", "This contact does not exist.")
			}
			owner := &id.User
			if id.User == 0 {
				owner = nil
			}
			var err error
			n, err = paperCopy(ctx, tx, id.Company, in.From, in.Template, in.Title, in.Contact, in.Deal, owner)
			return err
		})
		if err != nil {
			return nil, err
		}
		s.changed("papers", id.Company)
		return M{"id": n}, nil
	})
	h("POST /api/papers/{id}/upload", "papers.edit", one(func(r *http.Request, id *Ident, p *signPaper) (any, error) {
		r.Body = http.MaxBytesReader(nil, r.Body, paperMost+1<<20)
		f, head, err := r.FormFile("file")
		if err != nil {
			return nil, badField("file", "Choose a PDF of at most 25 MB.")
		}
		defer f.Close()
		if err = s.paperUpload(r.Context(), p, head.Filename, f); err != nil {
			return nil, err
		}
		s.changed("papers", id.Company)
		p, err = readPaper(r.Context(), s.DB.Sys, "p.id=$1", p.ID)
		if err != nil {
			return nil, err
		}
		return s.paperSee(r, id, p)
	}))
	h("GET /api/papers/{id}/file.pdf", "papers.view", one(func(r *http.Request, id *Ident, p *signPaper) (any, error) {
		b, err := s.paperBytes(r, p)
		if err != nil {
			return nil, err
		}
		return fileReply(func(w http.ResponseWriter, r *http.Request) { sendPDF(w, p.Title, b, r.URL.Query().Get("look") != "") }), nil
	}))
	// The editor shows the pages of a text before it is saved.
	h("POST /api/papers/{id}/preview", "papers.view", one(func(r *http.Request, id *Ident, p *signPaper) (any, error) {
		var in paperDraft
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if err := in.check(p); err != nil {
			return nil, err
		}
		p.Title, p.Does, p.Lang, p.Body, p.Fills, p.Contact, p.Deal, p.Owner = in.Title, in.Does, in.Lang, in.Body, in.Fills, in.Contact, in.Deal, in.Owner
		if p.Made != "text" {
			return nil, conflict("This document is an uploaded file.")
		}
		if err := s.tenant(r, id, func(tx pgx.Tx) error { // the text is filled with the rights of the server
			for what, x := range map[string]**int64{"contacts": &p.Contact, "deals": &p.Deal} {
				var ok bool
				if *x != nil && tx.QueryRow(r.Context(), "SELECT true FROM "+what+" WHERE id=$1", **x).Scan(&ok) != nil {
					*x = nil
				}
			}
			return nil
		}); err != nil {
			return nil, err
		}
		m, err := s.makePaper(r.Context(), p, in.People)
		if err != nil {
			return nil, err
		}
		return M{"file": m.File, "marks": m.Marks, "pages": m.Pages, "open": m.Open, "unknown": m.Unknown, "vars": m.Vars}, nil
	}))
	h("GET /api/papers/{id}/people/{n}/signature", "papers.view", one(func(r *http.Request, id *Ident, p *signPaper) (any, error) {
		var b []byte
		if s.DB.Sys.QueryRow(r.Context(), "SELECT signature FROM paper_people WHERE paper_id=$1 AND n=$2 AND signature IS NOT NULL", p.ID, atoi(r.PathValue("n"))).Scan(&b) != nil {
			return nil, notFound()
		}
		return fileReply(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "private, max-age=3600")
			w.Write(b)
		}), nil
	}))
	h("POST /api/papers/{id}/{act}", "papers.edit", one(s.paperAct))
	s.paperPublic()
	s.paperAPI()
}

// paperBytes is the file for the team. A draft that is written as a text is made on the spot.
func (s *Server) paperBytes(r *http.Request, p *signPaper) ([]byte, error) {
	if p.Status == "draft" && p.Made == "text" {
		people, err := paperPeople(r.Context(), s.DB.Sys, p.ID)
		if err != nil {
			return nil, err
		}
		m, err := s.makePaper(r.Context(), p, people)
		if err != nil {
			return nil, err
		}
		return m.File, nil
	}
	return s.paperFile(r.Context(), p)
}

func sendPDF(w http.ResponseWriter, title string, b []byte, inline bool) {
	h := w.Header()
	h.Set("Content-Type", "application/pdf")
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Content-Disposition", map[bool]string{true: "inline", false: "attachment"}[inline]+"; filename*=UTF-8''"+url.PathEscape(cleanName(first(title, "document"))+".pdf"))
	w.Write(b)
}

func (s *Server) paperList(r *http.Request, id *Ident) (any, error) {
	ctx, v := r.Context(), r.URL.Query()
	n, skip := qInt(r, "limit", 50, 200), max(0, qInt(r, "skip", 0, 1e6))
	out := M{}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		const w = " FROM papers p LEFT JOIN contacts k ON k.id=p.contact_id WHERE NOT p.template AND ($1='' OR p.title ILIKE '%'||$1||'%' OR k.name ILIKE '%'||$1||'%' OR EXISTS (SELECT 1 FROM paper_people x WHERE x.paper_id=p.id AND (x.name ILIKE '%'||$1||'%' OR x.email ILIKE '%'||$1||'%'))) AND ($2=0 OR p.owner_id=$2) AND ($3=0 OR p.deal_id=$3) AND ($4=0 OR p.contact_id=$4 OR EXISTS (SELECT 1 FROM paper_people x WHERE x.paper_id=p.id AND x.contact_id=$4)) AND ($5='' OR p.does=$5)"
		args := []any{strings.TrimSpace(v.Get("q")), atoi(v.Get("owner")), atoi(v.Get("deal")), atoi(v.Get("contact")), v.Get("does")}
		if v.Get("owner") == "me" {
			args[1] = id.User
		}
		var err error
		if out["counts"], err = db.List(ctx, tx, "SELECT p.status AS state,count(*) AS n"+w+" GROUP BY 1", args...); err != nil {
			return err
		}
		out["rows"], err = db.List(ctx, tx, "SELECT p.id,p.title,p.does,p.made,p.status AS state,p.pages,p.sent_at,p.done_at,p.ends_on,p.updated_at,p.contact_id,k.name AS contact,p.deal_id,(SELECT title FROM deals d WHERE d.id=p.deal_id) AS deal,(SELECT name FROM users u WHERE u.id=p.owner_id) AS owner,p.open_code<>'' AS everybody,"+
			"(SELECT count(*) FROM paper_looks l WHERE l.paper_id=p.id) AS looks,(SELECT coalesce(sum(seconds),0) FROM paper_looks l WHERE l.paper_id=p.id) AS seconds,"+
			"(SELECT coalesce(json_agg(json_build_object('name',coalesce(nullif(x.name,''),nullif(x.part,''),'?'),'does',x.does,'status',x.status) ORDER BY x.n),'[]') FROM (SELECT * FROM paper_people x WHERE x.paper_id=p.id ORDER BY x.n LIMIT 8) x) AS people,(SELECT count(*) FROM paper_people x WHERE x.paper_id=p.id) AS n"+
			w+" AND ($6='' OR p.status=$6) ORDER BY p.updated_at DESC,p.id DESC LIMIT $7 OFFSET $8", append(args, v.Get("state"), n+1, skip)...)
		return err
	})
	if err != nil {
		return nil, err
	}
	var rows []json.RawMessage
	json.Unmarshal(out["rows"].(json.RawMessage), &rows)
	if out["more"] = int64(len(rows)) > n; int64(len(rows)) > n {
		out["rows"] = rows[:n]
	}
	return out, nil
}

func (s *Server) paperSee(r *http.Request, id *Ident, p *signPaper) (any, error) {
	ctx := r.Context()
	people, err := paperPeople(ctx, s.DB.Sys, p.ID)
	if err != nil {
		return nil, err
	}
	draft := p.Status == "draft" || p.Template
	if draft {
		s.whoIs(ctx, p, people)
	}
	l := []M{}
	for i := range people {
		x := &people[i]
		m := M{}
		b, _ := json.Marshal(x)
		json.Unmarshal(b, &m)
		m["device"], m["mine"], m["drawn"] = map[bool]string{true: deviceName(x.Device)}[x.Device != ""], x.User != nil && *x.User == id.User, x.Signature != nil
		m["turn"] = p.turn(x, people) == nil
		vals := []M{}
		for _, k := range p.Marks {
			if a, ok := x.Answers[k.ID]; ok && k.Kind != "sign" && k.Kind != "initials" {
				vals = append(vals, M{"label": first(k.Label, paperWords["en"]["k_"+k.Kind]), "text": a.Text})
			}
		}
		m["answers"] = vals
		l = append(l, m)
	}
	out := M{"id": p.ID, "template": p.Template, "title": p.Title, "about": p.About, "does": p.Does, "made": p.Made, "lang": p.Lang, "body": p.Body, "fills": p.Fills, "file_name": p.FileName, "size": p.Size, "pages": p.Pages, "marks": p.Marks, "contact_id": p.Contact, "deal_id": p.Deal, "owner_id": p.Owner, "from_id": p.From,
		"status": p.Status, "in_order": p.InOrder, "message": p.Message, "ends_on": nil, "valid_days": p.ValidDays, "remind": p.Remind, "proof": p.Proof, "take": p.Take, "open_ask": p.OpenAsk, "open_url": "", "hash": p.Hash, "final_hash": p.FinalHash, "ready": p.FinalToken != "", "sent_at": p.SentAt, "done_at": p.DoneAt, "people": l, "editable": draft && id.Can("papers.edit"), "check_url": s.site(p.Company) + "/sign/check"}
	if p.Ends != nil {
		out["ends_on"] = p.Ends.Format("2006-01-02")
	}
	if p.OpenCode != "" {
		out["open_url"] = s.site(p.Company) + "/doc/" + p.OpenCode
	}
	if draft {
		_, _, e := s.mailFor(ctx, p.Company, "document")
		out["mail"] = e == nil
		_, e = s.smsFrom(ctx, p.Company, 0)
		out["sms"] = e == nil && id.moduleOn(smsMod)
		vars := s.paperVars(ctx, p)
		out["vars"] = vars
		own, err := s.customFields(ctx, s.DB.Sys, p.Company)
		if err != nil {
			return nil, err
		}
		more := []M{}
		for _, c := range own {
			if c.Entity == "contacts" {
				more = append(more, M{"key": "own_" + c.Key, "label": c.Name})
			}
		}
		out["own"] = more
	}
	names := M{}
	for k, q := range map[string]string{"contact": "SELECT name FROM contacts WHERE id=$1", "deal": "SELECT title FROM deals WHERE id=$1", "owner": "SELECT name FROM users WHERE id=$1", "from": "SELECT title FROM papers WHERE id=$1"} {
		if x := map[string]*int64{"contact": p.Contact, "deal": p.Deal, "owner": p.Owner, "from": p.From}[k]; x != nil {
			var t string
			s.DB.Sys.QueryRow(ctx, q, *x).Scan(&t)
			names[k] = t
		}
	}
	out["names"] = names
	for k, sql := range map[string]string{
		"log":   "SELECT e.id,e.at,e.kind,e.note,e.ip,CASE WHEN e.kind IN ('asked','reminded') THEN e.who ELSE coalesce((SELECT name FROM users WHERE id=e.user_id),e.who) END AS who FROM paper_log e WHERE e.paper_id=$1 ORDER BY e.id DESC LIMIT 300",
		"looks": "SELECT l.id,l.at,l.last_at,l.seconds,l.pages,l.got,l.device,(SELECT name FROM paper_people x WHERE x.id=l.person_id) AS who FROM paper_looks l WHERE l.paper_id=$1 ORDER BY l.id DESC LIMIT 200",
	} {
		if out[k], err = db.List(ctx, s.DB.Sys, sql, p.ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Server) paperAct(r *http.Request, id *Ident, p *signPaper) (any, error) {
	ctx := r.Context()
	var in struct {
		N     int    `json:"n"`
		Name  string `json:"name"`
		Email string `json:"email"`
		Phone string `json:"phone"`
		Way   string `json:"way"`
		Note  string `json:"note"`
		Days  int    `json:"days"`
		On    bool   `json:"on"`
		Tell  bool   `json:"tell"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if p.Template {
		return nil, conflict("This is a template. Make a document from it first.")
	}
	people, err := paperPeople(ctx, s.DB.Sys, p.ID)
	if err != nil {
		return nil, err
	}
	pick := func() (*paperPerson, error) {
		for i := range people {
			if people[i].N == in.N {
				return &people[i], nil
			}
		}
		return nil, badField("n", "This person is not in the document.")
	}
	log := func(person int64, kind, who, note string) error {
		s.changed("papers", p.Company)
		return s.paperLog(ctx, s.DB.Sys, p, person, kind, id.User, first(who, id.Name), note, "")
	}
	problems := []string{}
	switch r.PathValue("act") {
	case "send":
		l, err := s.sendPaper(ctx, p, id.User, id.Name)
		if err != nil {
			return nil, err
		}
		problems = append(problems, l...)
		s.audit(r, id, "sent", "papers", p.ID, M{"title": p.Title})
	case "remind":
		x, err := pick()
		if err != nil {
			return nil, err
		}
		if p.Status != "sent" || p.turn(x, people) != nil && x.Does != "read" {
			return nil, conflict("The document does not wait for this person now.")
		}
		kind := "remind"
		if x.Status == "wait" || x.Does == "read" {
			kind = "send"
		}
		if x.Way == "link" {
			return nil, conflict("This person gets no messages. Copy the link and pass it on.")
		}
		if !s.limits.ok("paper-remind:"+itoa(x.ID), 5, time.Hour) {
			return nil, &Err{429, "slow_down", "This person got several messages in the last hour already.", ""}
		}
		if err = s.sendPaperTo(ctx, p, x, kind, id.User); err != nil {
			return nil, err
		}
		s.changed("papers", p.Company)
	case "link":
		x, err := pick()
		if err != nil {
			return nil, err
		}
		if p.Status == "draft" || x.Does == "copy" && p.Status != "done" {
			return nil, conflict("Send the document first.")
		}
		if x.User != nil && *x.User != id.User {
			return nil, &Err{403, "not_yours", "Only " + x.Name + " can open their own page. They find the button in this document.", ""}
		}
		if x.Status == "wait" && p.turn(x, people) == nil {
			s.DB.Sys.Exec(ctx, "UPDATE paper_people SET status='sent',sent_at=now() WHERE id=$1 AND status='wait'", x.ID)
		}
		if x.User == nil { // it stands in the history, because this link signs in the name of the person
			if err = log(x.ID, "link", "", x.Name); err != nil {
				return nil, err
			}
		}
		return M{"url": s.paperURL(p, x)}, nil
	case "person": // a wrong address, or somebody else signs
		x, err := pick()
		if err != nil {
			return nil, err
		}
		if p.Status != "sent" || x.Status == "done" || x.Status == "declined" {
			return nil, conflict("This person cannot change any more.")
		}
		old := x.Name + " " + first(x.Email, x.Phone)
		x.Name, x.Email, x.Phone, x.Way = cutRunes(strings.TrimSpace(line(in.Name)), 200), strings.TrimSpace(in.Email), strings.TrimSpace(in.Phone), first(in.Way, x.Way)
		switch {
		case len([]rune(x.Name)) < 2:
			return nil, badField("name", "Enter the name.")
		case (x.Way == "email" || x.Email != "") && !goodMail(x.Email):
			return nil, badField("email", "Enter a full email address.")
		case x.Way == "sms" && len(NormPhone(x.Phone, s.countryOf(ctx, p.Company))) < 7:
			return nil, badField("phone", "Enter a phone number.")
		case !slices.Contains([]string{"email", "sms", "chat", "link"}, x.Way):
			return nil, badField("way", "Choose how this person gets the document.")
		}
		x.Code = secure.Hex(32) // the old link ends
		if _, err = s.DB.Sys.Exec(ctx, "UPDATE paper_people SET name=$2,email=$3,phone=$4,way=$5,code=$6,status='wait',first_at=NULL,reminded=0,reminded_at=NULL,pin=NULL,pin_ok_at=NULL WHERE id=$1", x.ID, x.Name, x.Email, x.Phone, x.Way, x.Code); err != nil {
			return nil, err
		}
		if err = log(x.ID, "person", "", strings.TrimSpace(old)+" → "+strings.TrimSpace(x.Name+" "+first(x.Email, x.Phone))); err != nil {
			return nil, err
		}
		problems = append(problems, s.paperInvite(ctx, p, id.User)...)
	case "add": // one more reader
		if p.Does != "read" || p.Status != "sent" {
			return nil, conflict("Only documents to read can go to more people later.")
		}
		x := paperPerson{Name: strings.TrimSpace(line(in.Name)), Email: strings.TrimSpace(in.Email), Phone: strings.TrimSpace(in.Phone), Way: first(in.Way, "email")}
		if len([]rune(x.Name)) < 2 {
			return nil, badField("name", "Enter the name.")
		}
		if (x.Way == "email" || x.Email != "") && !goodMail(x.Email) {
			return nil, badField("email", "Enter a full email address.")
		}
		if !slices.Contains([]string{"email", "sms", "link"}, x.Way) {
			return nil, badField("way", "Choose how this person gets the document.")
		}
		if len(people) >= 500 {
			return nil, conflict("A document can go to 500 readers. Use the link for everybody.")
		}
		contact, _ := s.contactOf(ctx, p.Company, "", x.Email)
		if _, err = s.DB.Sys.Exec(ctx, "INSERT INTO paper_people(company_id,paper_id,n,does,name,email,phone,way,contact_id) SELECT $1,$2,coalesce(max(n),0)+1,'read',$3,$4,$5,$6,$7 FROM paper_people WHERE paper_id=$2", p.Company, p.ID, cutRunes(x.Name, 200), x.Email, x.Phone, x.Way, null(contact)); err != nil {
			return nil, err
		}
		problems = append(problems, s.paperInvite(ctx, p, id.User)...)
		s.changed("papers", p.Company)
	case "open": // the link for everybody
		if p.Does != "read" {
			return nil, conflict("A document to sign has a link for each person.")
		}
		code := ""
		if in.On {
			code = first(p.OpenCode, secure.Hex(16))
		}
		if _, err = s.DB.Sys.Exec(ctx, "UPDATE papers SET open_code=$2,updated_at=now() WHERE id=$1", p.ID, code); err != nil {
			return nil, err
		}
		if err = log(0, map[bool]string{true: "open_on", false: "open_off"}[in.On], "", ""); err != nil {
			return nil, err
		}
	case "cancel":
		t, err := s.DB.Sys.Exec(ctx, "UPDATE papers SET status='cancelled',open_code='',done_at=now(),updated_at=now() WHERE id=$1 AND status='sent'", p.ID)
		if err != nil {
			return nil, err
		} else if t.RowsAffected() == 0 {
			return nil, conflict("The state of this document has changed. Load the page again.")
		}
		if err = log(0, "cancelled", "", strings.TrimSpace(in.Note)); err != nil {
			return nil, err
		}
		s.audit(r, id, "withdrew", "papers", p.ID, M{"title": p.Title})
		if in.Tell {
			for i := range people {
				if x := &people[i]; x.SentAt != nil && x.acts() && (x.Way == "email" || x.Way == "sms") {
					if e := s.sendPaperTo(ctx, p, x, "cancel", id.User); e != nil {
						problems = append(problems, x.Name+": "+plainErr(e))
					}
				}
			}
		}
	case "extend":
		if in.Days < 1 || in.Days > 365 {
			return nil, badField("days", "Choose 1 to 365 days.")
		}
		t, err := s.DB.Sys.Exec(ctx, "UPDATE papers SET status='sent',ends_on=$2::date+$3::int,updated_at=now() WHERE id=$1 AND status IN ('sent','expired')", p.ID, p.Today.Format("2006-01-02"), in.Days)
		if err != nil {
			return nil, err
		} else if t.RowsAffected() == 0 {
			return nil, conflict("The state of this document has changed. Load the page again.")
		}
		if err = log(0, "extended", "", fmt.Sprint(in.Days)); err != nil {
			return nil, err
		}
	default:
		return nil, notFound()
	}
	if p, err = readPaper(ctx, s.DB.Sys, "p.id=$1", p.ID); err != nil {
		return nil, err
	}
	out, err := s.paperSee(r, id, p)
	if err != nil {
		return nil, err
	}
	out.(M)["problems"] = problems
	return out, nil
}

// contactOf finds a contact by phone or email. 0 means that there is none.
func (s *Server) contactOf(ctx context.Context, company int64, phone, mail string) (n int64, err error) {
	err = s.DB.Sys.QueryRow(ctx, "SELECT id FROM contacts WHERE id=find_contact($1,$2,$3)", company, phone, mail).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return
}

// paperFrom makes a document from a template and sends it, for automations and the API.
func (s *Server) paperFrom(ctx context.Context, company, template, contact int64, deal, owner *int64, title string, fills map[string]string, way string, user int64, name string) (n int64, problems []string, err error) {
	err = s.DB.Tenant(ctx, company, func(tx pgx.Tx) (err error) {
		var ok bool
		if tx.QueryRow(ctx, "SELECT true FROM papers WHERE id=$1 AND template", template).Scan(&ok) != nil {
			return errors.New("this document template no longer exists")
		}
		var k *int64
		if contact != 0 {
			k = &contact
			if owner == nil {
				tx.QueryRow(ctx, "SELECT owner_id FROM contacts WHERE id=$1", contact).Scan(&owner)
			}
		}
		if owner == nil { // the customer has nobody: whoever the template names
			tx.QueryRow(ctx, "SELECT owner_id FROM papers WHERE id=$1", template).Scan(&owner)
		}
		if n, err = paperCopy(ctx, tx, company, template, false, title, k, deal, owner); err != nil {
			return err
		}
		if way != "" {
			if _, err = tx.Exec(ctx, "UPDATE paper_people SET way=$2 WHERE paper_id=$1 AND auto='contact'", n, way); err != nil {
				return err
			}
		}
		if len(fills) > 0 {
			_, err = tx.Exec(ctx, "UPDATE papers SET fills=fills||$2::text::jsonb WHERE id=$1", n, mustJSON(fills))
		}
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	s.changed("papers", company)
	p, err := readPaper(ctx, s.DB.Sys, "p.id=$1", n)
	if err != nil {
		return n, nil, err
	}
	problems, err = s.sendPaper(ctx, p, user, name)
	return n, problems, err
}

// ── the API for other programs ──

const v1Paper = `SELECT t.id,t.title,t.does,t.status,t.contact_id,t.deal_id,t.owner_id,t.from_id AS template_id,t.pages,t.ends_on,t.sent_at,t.done_at,t.final_hash AS sha256,t.final_token<>'' AS signed_file,t.created_at,
	(SELECT coalesce(json_agg(json_build_object('n',x.n,'role',x.part,'does',x.does,'name',x.name,'email',x.email,'phone',x.phone,'status',x.status,'opened_at',x.first_at,'done_at',x.done_at,'seconds',x.seconds,'reason',x.reason,
		'values',(SELECT coalesce(json_object_agg(coalesce(nullif(m->>'label',''),m->>'id'),x.answers->(m->>'id')->>'text'),'{}') FROM jsonb_array_elements(t.marks) m WHERE x.answers ? (m->>'id') AND m->>'kind' NOT IN ('sign','initials'))) ORDER BY x.n),'[]') FROM paper_people x WHERE x.paper_id=t.id) AS people FROM papers t WHERE NOT t.template`

func (s *Server) paperAPI() {
	see := func(r *http.Request, k *apiKey, n int64) (any, error) {
		out, err := s.v1List(r, k, "document", v1Paper+" AND t.id=$1", n)
		if err != nil {
			return nil, err
		}
		var l []json.RawMessage
		json.Unmarshal(out["document"].(json.RawMessage), &l)
		if len(l) == 0 {
			return nil, notFound()
		}
		return M{"document": l[0]}, nil
	}
	s.v1("GET /v1/documents", "documents", func(r *http.Request, k *apiKey) (any, error) {
		n := max(1, qInt(r, "limit", 50, 200))
		out, err := s.v1List(r, k, "documents", v1Paper+" AND t.id>$1 AND ($2='' OR t.status=$2) AND ($3=0 OR t.contact_id=$3) AND ($4=0 OR t.deal_id=$4) ORDER BY t.id LIMIT "+itoa(n), qInt(r, "after", 0, 1<<62), r.URL.Query().Get("status"), qInt(r, "contact_id", 0, 1<<62), qInt(r, "deal_id", 0, 1<<62))
		if err != nil {
			return nil, err
		}
		out["next"] = nextOf(out["documents"].(json.RawMessage), n, "id")
		return out, nil
	})
	s.v1("GET /v1/document-templates", "documents", func(r *http.Request, k *apiKey) (any, error) {
		known := map[string]string{} // these fill themselves
		for _, k := range []string{"name", "first_name", "email", "phone", "company", "sender", "sender_email", "today", "deal", "amount", "currency"} {
			known[k] = "x"
		}
		own, err := s.customFields(r.Context(), s.DB.Sys, k.Company)
		if err != nil {
			return nil, err
		}
		for _, f := range own {
			if f.Entity == "contacts" {
				known[f.Key] = "x"
			}
		}
		rows := []M{}
		q, err := s.DB.Sys.Query(r.Context(), "SELECT id,title,about,does,body FROM papers WHERE company_id=$1 AND template ORDER BY title", k.Company)
		if err != nil {
			return nil, err
		}
		defer q.Close()
		for q.Next() {
			var n int64
			var title, about, does, text string
			if err = q.Scan(&n, &title, &about, &does, &text); err != nil {
				return nil, err
			}
			rows = append(rows, M{"id": n, "title": title, "about": about, "does": does, "blanks": blanks(text, known)})
		}
		return M{"templates": rows}, q.Err()
	})
	one := func(r *http.Request, k *apiKey) (*signPaper, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		p, err := readPaper(r.Context(), s.DB.Sys, "p.id=$1 AND p.company_id=$2 AND NOT p.template", n, k.Company)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound()
		}
		return p, err
	}
	s.v1("GET /v1/documents/{id}", "documents", func(r *http.Request, k *apiKey) (any, error) {
		p, err := one(r, k)
		if err != nil {
			return nil, err
		}
		return see(r, k, p.ID)
	})
	s.v1("GET /v1/documents/{id}/file", "documents", func(r *http.Request, k *apiKey) (any, error) {
		p, err := one(r, k)
		if err != nil {
			return nil, err
		}
		b, err := s.paperBytes(r, p)
		if err != nil {
			return nil, err
		}
		return fileReply(func(w http.ResponseWriter, r *http.Request) { sendPDF(w, p.Title, b, false) }), nil
	})
	s.v1("POST /v1/documents", "documents", func(r *http.Request, k *apiKey) (any, error) {
		var in struct {
			Template any               `json:"template"`
			Contact  any               `json:"contact"`
			Deal     *int64            `json:"deal_id"`
			Title    string            `json:"title"`
			Values   map[string]string `json:"values"`
			Way      string            `json:"way"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		ctx := r.Context()
		if in.Way != "" && !slices.Contains([]string{"email", "sms", "chat", "link"}, in.Way) {
			return nil, badField("way", "Use email, sms, chat or link.")
		}
		var n int64
		if s.DB.Sys.QueryRow(ctx, "SELECT id FROM papers WHERE company_id=$1 AND template AND (lower(title)=lower($2) OR id::text=$2) ORDER BY id LIMIT 1", k.Company, strings.TrimSpace(anyText(in.Template))).Scan(&n) != nil {
			return nil, badField("template", "This template does not exist.")
		}
		contact, err := s.v1Contact(ctx, k, anyText(in.Contact))
		if err != nil {
			return nil, err
		} else if contact == 0 {
			return nil, badField("contact", "Say who gets the document.")
		}
		if in.Deal != nil {
			var ok bool
			if s.DB.Sys.QueryRow(ctx, "SELECT true FROM deals WHERE id=$1 AND company_id=$2", *in.Deal, k.Company).Scan(&ok) != nil {
				return nil, badField("deal_id", "This deal does not exist.")
			}
		}
		if len(in.Values) > 100 {
			return nil, badField("values", "A text can have 100 blanks.")
		}
		made, problems, err := s.paperFrom(ctx, k.Company, n, contact, in.Deal, nil, in.Title, in.Values, in.Way, 0, "API: "+k.Name)
		if err != nil {
			if made != 0 { // nothing went out, so nothing stays
				s.DB.Sys.Exec(ctx, "DELETE FROM papers WHERE id=$1 AND status='draft'", made)
			}
			return nil, err
		}
		out, err := see(r, k, made)
		if err != nil {
			return nil, err
		}
		links := []M{}
		if p, e := readPaper(ctx, s.DB.Sys, "p.id=$1", made); e == nil {
			l, _ := paperPeople(ctx, s.DB.Sys, made)
			for i := range l {
				if l[i].User == nil && l[i].Does != "copy" {
					links = append(links, M{"n": l[i].N, "name": l[i].Name, "url": s.paperURL(p, &l[i])})
				}
			}
		}
		out.(M)["links"], out.(M)["problems"] = links, append([]string{}, problems...)
		return out, nil
	})
	s.v1("POST /v1/documents/{id}/cancel", "documents", func(r *http.Request, k *apiKey) (any, error) {
		p, err := one(r, k)
		if err != nil {
			return nil, err
		}
		t, err := s.DB.Sys.Exec(r.Context(), "UPDATE papers SET status='cancelled',open_code='',done_at=now(),updated_at=now() WHERE id=$1 AND status='sent'", p.ID)
		if err != nil {
			return nil, err
		} else if t.RowsAffected() == 0 {
			return nil, conflict("Only a document that is out can be withdrawn.")
		}
		s.paperLog(r.Context(), s.DB.Sys, p, 0, "cancelled", 0, "API: "+k.Name, "", "")
		s.changed("papers", k.Company)
		return see(r, k, p.ID)
	})
}

// ── the report ──

func paperReport(sp span, one, list query, grid func(cols, table, at, where string) string) {
	const w = " FROM papers p WHERE NOT p.template AND p.sent_at>=$1 AND p.sent_at<$2 "
	const sums = "count(*) FILTER (WHERE p.does='sign') AS sent,count(*) FILTER (WHERE p.does='sign' AND EXISTS (SELECT 1 FROM paper_people x WHERE x.paper_id=p.id AND x.first_at IS NOT NULL)) AS opened,count(*) FILTER (WHERE p.does='sign' AND p.status='done') AS done,count(*) FILTER (WHERE p.status='declined') AS declined,count(*) FILTER (WHERE p.status='expired') AS expired,count(*) FILTER (WHERE p.does='sign' AND p.status='sent') AS waiting," +
		"round((percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM p.done_at-p.sent_at)/3600) FILTER (WHERE p.status='done'))::numeric,1)::float8 AS hours"
	one("totals", "SELECT "+sums+",count(*) FILTER (WHERE p.does='read') AS shared"+w, sp.from, sp.to)
	list("series", grid("count(x.id) FILTER (WHERE x.status='done') AS done,count(x.id) FILTER (WHERE x.status IN ('declined','expired','cancelled')) AS lost,count(x.id) FILTER (WHERE x.status='sent') AS open", "papers", "sent_at", " AND NOT x.template AND x.does='sign'"), sp.from, sp.to, sp.tz)
	list("templates", "SELECT coalesce((SELECT f.title FROM papers f WHERE f.id=p.from_id),'Without a template') AS name,"+sums+w+"AND p.does='sign' GROUP BY 1 ORDER BY 2 DESC LIMIT 50", sp.from, sp.to)
	list("people", "SELECT coalesce((SELECT u.name FROM users u WHERE u.id=p.owner_id),'Nobody') AS name,"+sums+w+"AND p.does='sign' GROUP BY 1 ORDER BY 2 DESC LIMIT 100", sp.from, sp.to)
	list("reasons", "SELECT x.reason AS name,p.title,x.name AS who,x.done_at AS at,p.id"+" FROM papers p JOIN paper_people x ON x.paper_id=p.id AND x.status='declined' WHERE NOT p.template AND x.done_at>=$1 AND x.done_at<$2 ORDER BY x.done_at DESC LIMIT 50", sp.from, sp.to)
	list("reading", "SELECT p.id,p.title AS name,count(*) AS visits,count(DISTINCT l.person_id) AS readers,coalesce(sum(l.seconds),0)::int AS seconds,round(avg(l.seconds))::int AS each,count(*) FILTER (WHERE l.got) AS got,max(l.last_at) AS last_at FROM paper_looks l JOIN papers p ON p.id=l.paper_id AND p.does='read' WHERE l.at>=$1 AND l.at<$2 GROUP BY 1,2 ORDER BY 3 DESC LIMIT 100", sp.from, sp.to)
}
