package api

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/papers"
	"github.com/haroon218/call-b/internal/secure"
)

// The page where people read and sign a document. The pages of the file are drawn in the browser; the places lie on top of them.

//go:embed paper.html
var paperHTML string

//go:embed paper.js
var paperJS []byte

//go:embed papercheck.html
var paperCheckHTML string

var (
	paperTmpl      = template.Must(template.New("paper").Parse(paperHTML))
	paperCheckTmpl = template.Must(template.New("check").Parse(paperCheckHTML))
	paperJSHash    = papers.Hash(paperJS)[:12]
)

func paperHead(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data: blob:; script-src 'self' 'wasm-unsafe-eval'; worker-src 'self' blob:; connect-src 'self'; form-action 'self'; frame-ancestors 'self'; base-uri 'none'")
}

func paperGone(w http.ResponseWriter) error {
	w.Header().Set("X-Robots-Tag", "noindex")
	http.Error(w, "This link does not exist.", 404)
	return nil
}

func paperCookie(x *paperPerson) string { return "sy_doc_" + itoa(x.ID) }

func (s *Server) paperKey(x *paperPerson) string {
	if x.ProvedAt == nil {
		return ""
	}
	return secure.HMACHex(hex.EncodeToString(s.Box.Derive("document-code")), []byte(x.Code+strconv.FormatInt(x.ProvedAt.UnixMicro(), 10)))
}

// proved says whether this browser entered the code, if the document asks for one.
func (s *Server) proved(r *http.Request, p *signPaper, x *paperPerson) bool {
	if !p.Proof || x == nil {
		return true
	}
	c, err := r.Cookie(paperCookie(x))
	return err == nil && secure.Equal(c.Value, s.paperKey(x)) && time.Since(*x.ProvedAt) < 12*time.Hour
}

type paperPage struct {
	T, D                       map[string]string
	Lang, Title, From, Ends    string
	Gate                       string // code, who, turn, shut or nothing
	Bad, To, State, StateText  string
	Message, My, JS            string
	File, Base                 string
	Look                       pageLook
	Company                    string
	Data                       template.JS
	Take, Final, Sent, Sending bool
}

func (s *Server) paperShow(w http.ResponseWriter, r *http.Request, p *signPaper, x *paperPerson, all []paperPerson, base string, bad string) error {
	ctx := r.Context()
	look := s.brand(ctx, p.Company)
	v := &paperPage{T: map[string]string{}, Lang: p.Lang, Title: p.Title, Look: look.page(), Company: look.Customer, Base: base, JS: "/sign/page.js?v=" + paperJSHash, Bad: bad, Take: p.Take || p.Does == "sign"}
	for k := range paperWords["en"] {
		v.T[k] = p.t(k)
	}
	sender := look.Customer
	if p.Owner != nil {
		var name string
		if s.DB.Sys.QueryRow(ctx, "SELECT name FROM users WHERE id=$1 AND company_id=$2", *p.Owner, p.Company).Scan(&name) == nil {
			sender = strings.Join(notEmpty(name, look.Customer), ", ")
		}
	}
	me := x
	if me == nil {
		me = &paperPerson{Does: "read"}
	}
	v.From = p.fill(p.t("from"), me, map[string]string{"sender": sender})
	if v.My, _ = s.acctOf(r, p.Company); x == nil {
		v.My = ""
	}
	marks, open := []papers.Mark{}, false
	switch {
	case x == nil && p.OpenAsk && p.Does == "read":
		v.Gate = "who"
	case p.Status == "cancelled" || p.Status == "expired" || p.Status == "declined" || p.Status == "sent" && p.late() && me.acts() && me.Status != "done":
		v.Gate, v.State, v.StateText = "shut", p.t(map[string]string{"cancelled": "cancelled", "declined": "declined"}[p.Status]), p.t("shut_t")
		v.State = first(v.State, p.t("expired"))
	case !s.proved(r, p, x):
		v.Gate = "code"
		way, to := s.pinWay(ctx, p, x)
		v.To, v.Sent = p.fill(p.t("code_t"), x, map[string]string{"to": to}), r.URL.Query().Get("code") == "1"
		if way == "" {
			v.Bad, v.To = p.t("pin_no"), ""
		}
	case p.Status == "done":
		v.State, v.StateText, v.Final = p.t("all_done"), p.t("all_done_t"), p.FinalToken != ""
	case me.Status == "done":
		v.State, v.StateText = p.t(map[string]string{"sign": "done", "approve": "done_a"}[me.Does]), p.t("done_t")
	case me.acts():
		if err := p.turn(x, all); errors.Is(err, errPaperTurn) {
			v.Gate, v.State, v.StateText = "turn", p.t("turn"), p.t("turn_t")
			break
		} else if err != nil {
			v.Gate, v.State, v.StateText = "shut", p.t("expired"), p.t("shut_t")
			break
		}
		open, v.Message = true, p.Message
		if p.Ends != nil {
			v.Ends = p.fill(p.t("ends"), x, nil)
		}
		for _, m := range p.Marks {
			if m.Who == x.N {
				marks = append(marks, m)
			}
		}
	default:
		v.Message = p.Message
	}
	if v.Gate == "" {
		v.File = base + "/file"
		b, err := json.Marshal(M{"base": base, "file": v.File, "hash": p.Hash, "open": open, "does": me.Does, "name": me.Name, "marks": marks, "today": paperDay(p.Today, p.Lang), "t": v.T}) // json.Marshal writes < and > as signs that cannot end the script
		if err != nil {
			return err
		}
		v.Data = template.JS(b)
	}
	var b bytes.Buffer
	if err := paperTmpl.Execute(&b, v); err != nil {
		return err
	}
	paperHead(w)
	if bad != "" {
		w.WriteHeader(409)
	}
	_, err := w.Write(b.Bytes())
	return err
}

type paperVisit struct {
	Key     string         `json:"key"`
	Seconds int            `json:"s"`
	Pages   map[string]int `json:"pages"`
	Got     bool           `json:"got"`
}

// paperSeen counts a visit: a page that is really looked at says so. Programs that open every link of an email do not.
func (s *Server) paperSeen(ctx context.Context, r *http.Request, p *signPaper, x *paperPerson, in *paperVisit) error {
	if len(in.Key) < 8 || len(in.Key) > 40 || len(in.Pages) > papers.MostPages || p.Status == "draft" {
		return nil
	}
	in.Seconds = min(60, max(0, in.Seconds))
	pages, sum := map[string]int{}, 0
	for k, n := range in.Pages {
		if q := atoi(k); q > 0 && q <= int64(p.Pages) && n > 0 && sum+n <= 60 {
			pages[itoa(q)], sum = n, sum+n
		}
	}
	var person any
	if x != nil {
		person = x.ID
	}
	var fresh bool
	// What was counted before stays, and the new seconds go on top, page by page.
	err := s.DB.Sys.QueryRow(ctx, `INSERT INTO paper_looks AS l (company_id,paper_id,person_id,key,seconds,pages,got,device) VALUES($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (paper_id,key) DO UPDATE SET last_at=now(),seconds=least(l.seconds+EXCLUDED.seconds,86400),got=l.got OR EXCLUDED.got,
			pages=(SELECT coalesce(jsonb_object_agg(k,n),'{}') FROM (SELECT k,least(sum(v::int),86400) AS n FROM (SELECT * FROM jsonb_each_text(l.pages) UNION ALL SELECT * FROM jsonb_each_text(EXCLUDED.pages)) a(k,v) GROUP BY k) b)
		WHERE l.person_id IS NOT DISTINCT FROM EXCLUDED.person_id RETURNING xmax=0`, p.Company, p.ID, person, in.Key, in.Seconds, mustJSON(pages), in.Got, deviceName(r.UserAgent())).Scan(&fresh)
	if err != nil {
		return nil // a key of somebody else
	}
	if x == nil {
		if fresh {
			s.paperLog(ctx, s.DB.Sys, p, 0, "visit", 0, "", "", s.ip(r))
			s.changed("papers", p.Company)
		}
		return nil
	}
	var was bool
	err = s.DB.Sys.QueryRow(ctx, `WITH o AS (SELECT first_at IS NULL AS f FROM paper_people WHERE id=$1 FOR UPDATE) UPDATE paper_people SET first_at=coalesce(first_at,now()),last_at=now(),opens=opens+$2,seconds=least(seconds+$3,86400),status=CASE WHEN status IN ('wait','sent') THEN 'seen' ELSE status END FROM o WHERE id=$1 RETURNING o.f`,
		x.ID, map[bool]int{true: 1}[fresh], in.Seconds).Scan(&was)
	if err != nil {
		return err
	}
	if was {
		if err = s.paperLog(ctx, s.DB.Sys, p, x.ID, "opened", 0, x.Name, "", s.ip(r)); err != nil {
			return err
		}
		s.paperEmit(p, x, "document.opened", nil)
		s.tellPaper(ctx, p, x.Name+" is reading “"+p.Title+"”")
	} else if fresh {
		s.changed("papers", p.Company)
	}
	return nil
}

func (s *Server) paperPublic() {
	const live = " AND NOT p.template AND p.status<>'draft' AND c.status<>'suspended' AND 'crm'=ANY(c.modules)"
	type fn func(w http.ResponseWriter, r *http.Request, p *signPaper, x *paperPerson, all []paperPerson, base string) error
	mine := func(f fn) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			ctx, code := r.Context(), r.PathValue("code")
			if len(code) != 64 {
				return paperGone(w)
			}
			p, err := readPaper(ctx, s.DB.Sys, "p.id=(SELECT paper_id FROM paper_people WHERE code=$1)"+live, code)
			if err != nil {
				return paperGone(w)
			}
			all, err := paperPeople(ctx, s.DB.Sys, p.ID)
			if err != nil {
				return err
			}
			i := slices.IndexFunc(all, func(x paperPerson) bool { return x.Code == code })
			if i < 0 || all[i].Does == "copy" && p.Status != "done" {
				return paperGone(w)
			}
			r.Body = http.MaxBytesReader(w, r.Body, 3<<20)
			return f(w, r, p, &all[i], all, "/sign/"+code)
		}
	}
	everybody := func(f fn) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			code := r.PathValue("code")
			p, err := readPaper(r.Context(), s.DB.Sys, "p.open_code=$1 AND p.open_code<>'' AND p.does='read'"+live, code)
			if err != nil {
				return paperGone(w)
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
			return f(w, r, p, nil, nil, "/doc/"+code)
		}
	}
	show := func(w http.ResponseWriter, r *http.Request, p *signPaper, x *paperPerson, all []paperPerson, base string) error {
		return s.paperShow(w, r, p, x, all, base, "")
	}
	file := func(w http.ResponseWriter, r *http.Request, p *signPaper, x *paperPerson, all []paperPerson, base string) error {
		if p.Status != "sent" && p.Status != "done" || x == nil && p.OpenAsk || !s.proved(r, p, x) || x != nil && x.acts() && x.Status != "done" && p.turn(x, all) != nil {
			return paperGone(w)
		}
		if !s.limits.ok("paper-file:"+s.ip(r), 120, time.Minute) {
			return &Err{429, "slow_down", p.t("slow"), ""}
		}
		b, err := s.paperFile(r.Context(), p)
		if err != nil {
			return err
		}
		sendPDF(w, p.Title, b, r.URL.Query().Get("save") == "" || p.Does == "read" && !p.Take)
		return nil
	}
	seen := func(w http.ResponseWriter, r *http.Request, p *signPaper, x *paperPerson, all []paperPerson, base string) error {
		var in paperVisit
		if err := body(r, &in); err == nil && s.limits.ok("paper-seen:"+base+s.ip(r), 40, time.Minute) && s.proved(r, p, x) {
			if err = s.paperSeen(r.Context(), r, p, x, &in); err != nil {
				slog.Error("document visit", "paper", p.ID, "err", err)
			}
		}
		w.WriteHeader(204)
		return nil
	}
	s.public("GET /sign/{code}", mine(show))
	s.public("GET /doc/{code}", everybody(show))
	s.public("GET /sign/{code}/file", mine(file))
	s.public("GET /doc/{code}/file", everybody(file))
	s.public("POST /sign/{code}/seen", mine(seen))
	s.public("POST /doc/{code}/seen", everybody(seen))
	s.public("GET /sign/page.js", func(w http.ResponseWriter, r *http.Request) error {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, err := w.Write(paperJS)
		return err
	})
	s.public("POST /sign/{code}/done", mine(func(w http.ResponseWriter, r *http.Request, p *signPaper, x *paperPerson, all []paperPerson, base string) error {
		if !s.limits.ok("paper-sign:"+itoa(x.ID), 30, time.Hour) {
			return &Err{429, "slow_down", p.t("slow"), ""}
		}
		if !s.proved(r, p, x) {
			return &Err{403, "code", p.t("code_h"), ""}
		}
		b, err := io.ReadAll(r.Body)
		var in paperYes
		if err != nil || json.Unmarshal(b, &in) != nil {
			return bad("The answer could not be read.")
		}
		if !in.Agree {
			return badField("agree", p.t("need_agree"))
		}
		in.IP, in.Device = s.ip(r), r.UserAgent()
		if err = s.signedBy(r.Context(), p.ID, x.ID, &in, ""); errors.Is(err, errPaperShut) || errors.Is(err, errPaperTurn) {
			return conflict(p.t("changed"))
		} else if err != nil {
			return err
		}
		writeJSON(w, 200, M{"ok": true})
		return nil
	}))
	s.public("POST /sign/{code}/decline", mine(func(w http.ResponseWriter, r *http.Request, p *signPaper, x *paperPerson, all []paperPerson, base string) error {
		var in struct {
			Reason string `json:"reason"`
		}
		if err := body(r, &in); err != nil {
			return err
		}
		if !s.proved(r, p, x) {
			return &Err{403, "code", p.t("code_h"), ""}
		}
		if err := s.signedBy(r.Context(), p.ID, x.ID, nil, strings.TrimSpace(clean(in.Reason))); errors.Is(err, errPaperShut) || errors.Is(err, errPaperTurn) {
			return conflict(p.t("changed"))
		} else if err != nil {
			return err
		}
		writeJSON(w, 200, M{"ok": true})
		return nil
	}))
	s.public("POST /sign/{code}/code", mine(func(w http.ResponseWriter, r *http.Request, p *signPaper, x *paperPerson, all []paperPerson, base string) error {
		if !p.Proof {
			http.Redirect(w, r, base, http.StatusSeeOther)
			return nil
		}
		if !s.limits.ok("paper-code:"+itoa(x.ID), 6, time.Hour) {
			return s.paperShow(w, r, p, x, all, base, p.t("slow"))
		}
		if _, err := s.paperPin(r.Context(), p, x); err != nil {
			return s.paperShow(w, r, p, x, all, base, plainErr(err))
		}
		http.Redirect(w, r, base+"?code=1", http.StatusSeeOther)
		return nil
	}))
	s.public("POST /sign/{code}/open", mine(func(w http.ResponseWriter, r *http.Request, p *signPaper, x *paperPerson, all []paperPerson, base string) error {
		ok, err := s.paperPinTry(r.Context(), p, x, r.PostFormValue("code"), s.ip(r))
		if err != nil {
			return err
		}
		if !ok {
			r.URL.RawQuery = "code=1"
			return s.paperShow(w, r, p, x, all, base, p.t("code_bad"))
		}
		l, err := paperPeople(r.Context(), s.DB.Sys, p.ID)
		if err != nil {
			return err
		}
		for i := range l {
			if l[i].ID == x.ID {
				http.SetCookie(w, &http.Cookie{Name: paperCookie(x), Value: s.paperKey(&l[i]), Path: base, MaxAge: 12 * 3600, HttpOnly: true, Secure: s.Cfg.CookieSecure, SameSite: http.SameSiteLaxMode})
			}
		}
		http.Redirect(w, r, base, http.StatusSeeOther)
		return nil
	}))
	// Who opens the link for everybody says who they are, and gets an own link.
	s.public("POST /doc/{code}/who", everybody(func(w http.ResponseWriter, r *http.Request, p *signPaper, _ *paperPerson, _ []paperPerson, base string) error {
		ctx := r.Context()
		name, mail := cutRunes(strings.TrimSpace(line(r.PostFormValue("name"))), 120), strings.TrimSpace(r.PostFormValue("email"))
		if len([]rune(name)) < 2 || !goodMail(mail) || len(mail) > 200 {
			return s.paperShow(w, r, p, nil, nil, base, p.t("who_bad"))
		}
		if !s.limits.ok("paper-who:"+s.ip(r), 20, time.Hour) || !s.limits.ok("paper-who:"+itoa(p.ID), 1000, 24*time.Hour) {
			return s.paperShow(w, r, p, nil, nil, base, p.t("slow"))
		}
		contact, err := s.contactOf(ctx, p.Company, "", mail)
		if err != nil {
			return err
		}
		if contact == 0 {
			if err = s.DB.Sys.QueryRow(ctx, "INSERT INTO contacts(company_id,name,email,source,owner_id) VALUES($1,$2,$3,'document',$4) RETURNING id", p.Company, name, mail, p.Owner).Scan(&contact); err != nil {
				return err
			}
			s.changed("contacts", p.Company)
		}
		var code string // a new row each time: nobody gets the link of somebody else by typing their address
		if err = s.DB.Sys.QueryRow(ctx, "INSERT INTO paper_people(company_id,paper_id,n,does,name,email,way,contact_id,status,sent_at) SELECT $1,$2,coalesce(max(n),0)+1,'read',$3,$4,'link',$5,'sent',now() FROM paper_people WHERE paper_id=$2 RETURNING code", p.Company, p.ID, name, mail, contact).Scan(&code); err != nil {
			return err
		}
		http.Redirect(w, r, "/sign/"+code, http.StatusSeeOther)
		return nil
	}))
	// Everybody who has a file can see whether it is the one that was signed.
	check := func(w http.ResponseWriter, r *http.Request, v M) error {
		look := s.brand(r.Context(), 0)
		v["Look"], v["Name"] = look.page(), look.Customer
		var b bytes.Buffer
		if err := paperCheckTmpl.Execute(&b, v); err != nil {
			return err
		}
		paperHead(w)
		_, err := w.Write(b.Bytes())
		return err
	}
	s.public("GET /sign/check", func(w http.ResponseWriter, r *http.Request) error { return check(w, r, M{}) })
	s.public("POST /sign/check", func(w http.ResponseWriter, r *http.Request) error {
		if !s.limits.ok("paper-check:"+s.ip(r), 20, 10*time.Minute) {
			return check(w, r, M{"Bad": "Too many tries. Wait a little."})
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2*paperMost)
		f, _, err := r.FormFile("file")
		if err != nil {
			return check(w, r, M{"Bad": "Choose the PDF that you want to check."})
		}
		defer f.Close()
		b, err := io.ReadAll(f)
		if err != nil {
			return check(w, r, M{"Bad": "The file is too large."})
		}
		var title, company, zone string
		var at time.Time
		var n int
		if s.DB.Sys.QueryRow(r.Context(), "SELECT p.title,c.name,c.timezone,p.done_at,(SELECT count(*) FROM paper_people x WHERE x.paper_id=p.id AND x.status='done') FROM papers p JOIN companies c ON c.id=p.company_id WHERE p.final_hash=$1 AND p.status='done'", papers.Hash(b)).Scan(&title, &company, &zone, &at, &n) != nil {
			return check(w, r, M{"No": true})
		}
		if loc, e := time.LoadLocation(zone); e == nil {
			at = at.In(loc)
		}
		return check(w, r, M{"Yes": true, "Title": title, "Company": company, "At": at.Format("2 January 2006, 15:04 MST"), "N": n})
	})
}
