package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/mail"
	"github.com/haroon218/call-b/internal/secure"
)

// Customer accounts: the page where a customer signs in with a code, without a password, and sees everything between them and the company.
// It holds nothing of its own: every line leads to the page of the ticket, quote, invoice, order or appointment that exists anyway.

//go:embed custacct.html
var portalHTML string
var portalTmpl = template.Must(template.New("account").Parse(portalHTML))

const portalMod = "crm|robocall|meta"
const portalEdit = "portal.edit"

// portalPart is one page of the account. A company decides which ones its customers see.
type portalPart struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	About string `json:"about"`
	Mod   string `json:"-"`
}

var portalParts = []portalPart{
	{"tickets", "Requests", "Their tickets with the answers, and a button to write a new one.", "crm"},
	{"quotes", "Quotes", "What you sent them. They read, sign or refuse there.", "crm"},
	{"papers", "Documents", "What they signed, and what waits for them.", "crm"},
	{"invoices", "Invoices", "What is open and what is paid, with the button to pay.", "crm|meta"},
	{"orders", "Orders", "Orders and parcels, and where they are.", "robocall|meta|crm"},
	{"meetings", "Appointments", "What they booked, events they come to, and your booking pages.", "crm|outreach|meta"},
	{"projects", "Projects", "The steps of their projects, and what comes next. Only projects that you show.", "crm"},
	{"files", "Files", "Files that you share with them, and what they send you.", "crm"},
	{"rewards", "Points", "Their points and gifts, when you use the rewards program.", mktMod},
	{"choices", "Messages from us", "Which offers they want, and the request for their data.", "meta|outreach|crm"},
}

type portal struct {
	Company            int64
	Code               string
	On                 bool
	Title, Intro, Home string
	Ways, Parts        []string
	New, Edit, Files   bool
	Days               int
	Mods               []string
	Name               string
}

func (p *portal) has(mods string) bool {
	return slices.ContainsFunc(strings.Split(mods, "|"), func(m string) bool { return slices.Contains(p.Mods, m) })
}

func (p *portal) shows(key string) bool {
	return slices.Contains(p.Parts, key) && slices.ContainsFunc(portalParts, func(x portalPart) bool { return x.Key == key && p.has(x.Mod) })
}

func (s *Server) portalOf(ctx context.Context, where string, arg any) (*portal, error) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT p.company_id,p.code,p.enabled AND c.status<>'suspended' AND c.modules && '{crm,robocall,meta}',p.title,p.intro,p.home_url,p.ways,p.parts,p.new_ok,p.edit_me,p.files_in,p.days,c.modules,c.name FROM portal_setup p JOIN companies c ON c.id=p.company_id WHERE "+where, arg)
	if err != nil {
		return nil, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToAddrOfStructByPos[portal])
}

func (s *Server) portalAt(p *portal) string { return s.site(p.Company) + "/my/" + p.Code }

// portalLink is the address of the account page, empty when the company does not use it.
func (s *Server) portalLink(ctx context.Context, company int64) string {
	if p, err := s.portalOf(ctx, "p.company_id=$1", company); err == nil && p.On {
		return s.portalAt(p)
	}
	return ""
}

// ── who it is ──

// patron is a customer who has proved an address. Who that is in the contacts is looked up each time, so a changed address or a block counts at once.
type patron struct {
	Session                                int64
	Way, Addr                              string
	IDs                                    []int64 // the same person, sometimes twice in the contacts
	Whole                                  []int64 // with the colleagues, for people who see everything of their company
	Orgs                                   []int64
	Main                                   int64
	Name, Email, Phone, City, Address, Org string
	Owner                                  int64
}

func portalCookie(company int64) string { return "my_" + itoa(company) }

func hashOf(v string) []byte { h := sha256.Sum256([]byte(v)); return h[:] }

func (s *Server) patronOf(ctx context.Context, company int64, way, addr string) (*patron, error) {
	g := &patron{Way: way, Addr: addr}
	where := map[string]string{"email": "lower(k.email)=$2", "sms": "k.phone_norm=$2", "contact": "k.id::text=$2"}[way]
	if where == "" || addr == "" {
		return nil, notFound()
	}
	rows, err := s.DB.Sys.Query(ctx, `SELECT k.id,k.name,k.email,k.phone,k.city,k.address,coalesce((SELECT o.name FROM organizations o WHERE o.id=k.org_id),k.organization),coalesce(k.owner_id,0),coalesce(k.org_id,0),coalesce(x.whole,false)
		FROM contacts k LEFT JOIN portal_people x ON x.contact_id=k.id WHERE k.company_id=$1 AND NOT coalesce(x.blocked,false) AND `+where+" ORDER BY k.id LIMIT 50", company, addr)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x patron
		var org int64
		var whole bool
		if err = rows.Scan(&x.Main, &x.Name, &x.Email, &x.Phone, &x.City, &x.Address, &x.Org, &x.Owner, &org, &whole); err != nil {
			return nil, err
		}
		if g.Main == 0 {
			x.Way, x.Addr = g.Way, g.Addr
			*g = x
		}
		g.IDs = append(g.IDs, x.Main)
		if whole && org != 0 && !slices.Contains(g.Orgs, org) {
			g.Orgs = append(g.Orgs, org)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if g.Main == 0 {
		return nil, notFound()
	}
	g.Whole = g.IDs
	if len(g.Orgs) > 0 {
		if rows, err = s.DB.Sys.Query(ctx, "SELECT id FROM contacts WHERE company_id=$1 AND (org_id=ANY($2) OR id=ANY($3))", company, g.Orgs, g.IDs); err != nil {
			return nil, err
		}
		if g.Whole, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil {
			return nil, err
		}
	} else {
		g.Orgs = []int64{}
	}
	return g, nil
}

// patron finds who is signed in with this browser.
func (s *Server) patron(r *http.Request, p *portal) *patron {
	c, err := r.Cookie(portalCookie(p.Company))
	if err != nil || len(c.Value) < 20 {
		return nil
	}
	ctx := r.Context()
	var id int64
	var way, addr string
	var old bool
	if s.DB.Sys.QueryRow(ctx, "SELECT id,way,address,last_at<now()-interval '1 minute' FROM portal_sessions WHERE key_hash=$1 AND company_id=$2 AND ends_at>now()", hashOf(c.Value), p.Company).Scan(&id, &way, &addr, &old) != nil {
		return nil
	}
	g, err := s.patronOf(ctx, p.Company, way, addr)
	if err != nil {
		return nil
	}
	g.Session = id
	if old {
		s.DB.Sys.Exec(ctx, "UPDATE portal_sessions SET last_at=now(),ends_at=now()+make_interval(days=>$2) WHERE id=$1", id, p.Days)
		s.DB.Sys.Exec(ctx, "UPDATE portal_people SET last_at=now() WHERE contact_id=$1", g.Main)
	}
	return g
}

// acctOf fills the forms of other public pages for a customer who is signed in, and gives the way back to the account.
func (s *Server) acctOf(r *http.Request, company int64) (link string, g *patron) {
	if _, err := r.Cookie(portalCookie(company)); err != nil {
		return "", nil
	}
	p, err := s.portalOf(r.Context(), "p.company_id=$1", company)
	if err != nil || !p.On {
		return "", nil
	}
	if g = s.patron(r, p); g == nil {
		return "", nil
	}
	return "/my/" + p.Code, g
}

func (g *patron) fill(v map[string]string) {
	if g != nil {
		v["name"], v["email"], v["phone"] = g.Name, g.Email, g.Phone
	}
}

func (s *Server) patronIn(w http.ResponseWriter, r *http.Request, p *portal, way, addr string) error {
	ctx := r.Context()
	g, err := s.patronOf(ctx, p.Company, way, addr)
	if err != nil {
		return err
	}
	key := secure.Token(32)
	dev, br := deviceOf(r.UserAgent(), 0)
	if _, err = s.DB.Sys.Exec(ctx, "INSERT INTO portal_sessions(company_id,way,address,key_hash,ends_at,ip,device) VALUES($1,$2,$3,$4,now()+make_interval(days=>$5),$6,$7)", p.Company, way, addr, hashOf(key), p.Days, s.ip(r), cutRunes(strings.TrimSpace(br+" "+dev), 80)); err != nil {
		return err
	}
	var visits int
	if err = s.DB.Sys.QueryRow(ctx, "INSERT INTO portal_people(contact_id,company_id,first_at,last_at,visits) VALUES($1,$2,now(),now(),1) ON CONFLICT(contact_id) DO UPDATE SET first_at=coalesce(portal_people.first_at,now()),last_at=now(),visits=portal_people.visits+1 RETURNING visits", g.Main, p.Company).Scan(&visits); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: portalCookie(p.Company), Value: key, Path: "/", MaxAge: p.Days * 86400, HttpOnly: true, Secure: s.scheme() == "https", SameSite: http.SameSiteLaxMode})
	if visits == 1 {
		s.Emit(p.Company, "account.opened", M{"contact_id": g.Main, "name": g.Name, "email": g.Email, "phone": g.Phone})
	}
	s.changed("portal_people", p.Company)
	return nil
}

// ── codes and links ──

var errWait = errors.New("wait")

// portalSend makes a code and a link and sends them. Nobody learns from the answer whether we know the address.
func (s *Server) portalSend(ctx context.Context, p *portal, kind, way, addr string, contact int64, ip string) (public string, err error) {
	n, _ := rand.Int(rand.Reader, big.NewInt(1000000))
	code, link := fmt.Sprintf("%06d", n.Int64()), secure.Token(32)
	public = secure.Token(16)
	var hour int
	if s.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM portal_keys WHERE company_id=$1 AND address=$2 AND created_at>now()-interval '1 hour'", p.Company, addr).Scan(&hour); hour >= 5 {
		return public, errWait
	}
	if kind != "invite" {
		s.DB.Sys.Exec(ctx, "UPDATE portal_keys SET ends_at=now() WHERE company_id=$1 AND address=$2 AND kind=$3 AND used_at IS NULL", p.Company, addr, kind) // only the newest counts
	}
	last := map[string]string{"invite": "7 days", "code": "15 minutes", "change": "15 minutes"}[kind]
	if _, err = s.DB.Sys.Exec(ctx, "INSERT INTO portal_keys(company_id,public,kind,way,address,contact_id,code_hash,link_hash,ends_at,ip) VALUES($1,$2,$3,$4,$5,$6,$7,$8,now()+$9::text::interval,$10)",
		p.Company, public, kind, way, addr, null(contact), hashOf(public+code), hashOf(link), last, ip); err != nil {
		return
	}
	at, name := s.portalAt(p)+"/in/"+link, first(s.brand(ctx, p.Company).Customer, p.Name)
	if way == "sms" {
		_, err = s.sendSMS(ctx, outSMS{Company: p.Company, Phone: addr, Text: code + " is your code for " + name + ". It works for 15 minutes. Do not give it to anybody.", Source: "code", Contact: contact})
		return
	}
	m := outMail{Company: p.Company, Kind: "security", To: addr, Contact: contact, Subject: code + " is your code for " + name, Button: "Sign in", Link: at,
		Text: "Your code is " + code + "\n\nType it on the page where you asked for it, or press the button. It works for 15 minutes.\n\nIf you did not ask for it, you do not have to do anything. Nobody gets in without this email."}
	switch kind {
	case "invite":
		m.Subject, m.Button = "Your account with "+name, "Open my account"
		m.Text = "You can now see everything in one place: " + p.words() + ".\n\nYou need no password. Press the button once, and afterwards we send you a code whenever you sign in with this email address.\n\nThe button works for 7 days."
	case "change":
		m.Subject, m.Button, m.Link = code+" confirms your new address", "", ""
		m.Text = "Your code is " + code + "\n\nType it on the page where you changed your email address. It works for 15 minutes.\n\nIf that was not you, you do not have to do anything."
	}
	return public, s.mail(ctx, m)
}

// portalNobody treats somebody who gets no code like everybody else: a row that no code fits, and the same end after five. Otherwise the answers would tell who is a customer.
func (s *Server) portalNobody(ctx context.Context, p *portal, way, addr, ip string) error {
	t, err := s.DB.Sys.Exec(ctx, "INSERT INTO portal_keys(company_id,public,kind,way,address,code_hash,ends_at,ip) SELECT $1,$2,'code',$3,$4,$5,now(),$6 WHERE (SELECT count(*) FROM portal_keys WHERE company_id=$1 AND address=$4 AND created_at>now()-interval '1 hour')<5",
		p.Company, secure.Token(16), way, addr, hashOf(secure.Token(32)), ip)
	if err == nil && t.RowsAffected() == 0 {
		err = errWait
	}
	return err
}

// words names what a customer finds, for the invitation.
func (p *portal) words() string {
	l := []string{}
	for _, x := range portalParts {
		if p.shows(x.Key) && x.Key != "choices" && x.Key != "rewards" {
			l = append(l, "your "+strings.ToLower(x.Name))
		}
	}
	if len(l) == 0 {
		return "what we do for you"
	}
	if len(l) == 1 {
		return l[0]
	}
	return strings.Join(l[:len(l)-1], ", ") + " and " + l[len(l)-1]
}

type portalKey struct {
	ID        int64
	Kind, Way string
	Addr      string
	Contact   int64
}

const portalKeyCols = "id,kind,way,address,coalesce(contact_id,0)"

// portalCheck compares a typed code. Each try counts before the code is compared, so that many tries at once do not help.
func (s *Server) portalCheck(ctx context.Context, p *portal, public, code string) (*portalKey, string) {
	var k portalKey
	var hash []byte
	var tries int
	if s.DB.Sys.QueryRow(ctx, "UPDATE portal_keys SET tries=tries+1 WHERE company_id=$1 AND public=$2 AND used_at IS NULL AND ends_at>now() AND kind IN ('code','change') RETURNING "+portalKeyCols+",code_hash,tries", p.Company, public).Scan(&k.ID, &k.Kind, &k.Way, &k.Addr, &k.Contact, &hash, &tries) != nil {
		return nil, "This code is wrong or too old. Ask for a new one."
	}
	if tries > 5 {
		return nil, "Too many tries. Ask for a new code."
	}
	if !secure.Equal(string(hash), string(hashOf(public+digitsOnly.ReplaceAllString(code, "")))) {
		return nil, "This is not the code. Look at the newest message."
	}
	if t, err := s.DB.Sys.Exec(ctx, "UPDATE portal_keys SET used_at=now() WHERE id=$1 AND used_at IS NULL", k.ID); err != nil || t.RowsAffected() != 1 {
		return nil, "This code was used already. Ask for a new one."
	}
	return &k, ""
}

// portalAddr reads what somebody typed: an email address, or a phone number where the company sends codes by SMS.
func (s *Server) portalAddr(ctx context.Context, p *portal, v string) (way, addr, wrong string) {
	v = strings.TrimSpace(v)
	sms := slices.Contains(p.Ways, "sms")
	if strings.Contains(v, "@") || !sms {
		a, err := mail.Address(v)
		if err != nil || !slices.Contains(p.Ways, "email") {
			return "", "", map[bool]string{true: "Enter your full email address or your phone number.", false: "Enter your full email address."}[sms]
		}
		return "email", strings.ToLower(a), ""
	}
	if n := NormPhone(v, s.countryOf(ctx, p.Company)); numberOK.MatchString(n) {
		return "sms", n, ""
	}
	return "", "", map[bool]string{true: "Enter your full email address or your phone number.", false: "Enter your phone number."}[slices.Contains(p.Ways, "email")]
}

// ── the pages ──

type portalRow struct {
	Title, Sub, Who, State, Tone, Sum, Date string
	Link, Button, Track                     string
	Need                                    bool // the customer has something to do
	at                                      time.Time
}

type portalView struct {
	Key, Name, Path, Empty string
	Rows                   []portalRow
	Need                   int
	Links                  []M
	Note                   string
	Open                   string // the sum of what is open
}

func (s *Server) portalHTML(w http.ResponseWriter, r *http.Request, p *portal, d M, code int) error {
	b := s.brand(r.Context(), p.Company)
	d["P"], d["Base"], d["Look"], d["Company"] = p, "/my/"+p.Code, b.page(), first(b.Customer, p.Name)
	if d["V"] == nil {
		d["V"] = map[string]string{}
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Robots-Tag", "noindex")
	nonce := secure.Token(16)
	d["Nonce"] = nonce
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; script-src 'nonce-"+nonce+"'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(code)
	return portalTmpl.Execute(w, d)
}

var portalState = map[string][2]string{
	"open": {"We are working on it", ""}, "hold": {"We are working on it", ""}, "waiting": {"We wait for your answer", "need"}, "resolved": {"Solved", "done"},
}

func (s *Server) portalTickets(ctx context.Context, p *portal, g *patron, loc *time.Location) (*portalView, error) {
	v := &portalView{Key: "tickets", Name: "Requests", Empty: "You have not written to us yet."}
	rows, err := s.DB.Sys.Query(ctx, `SELECT t.code,t.subject,coalesce((SELECT u.prefix FROM ticket_setup u WHERE u.company_id=t.company_id),'')||t.number,coalesce((SELECT k.name FROM ticket_kinds k WHERE k.id=t.kind_id AND k.public),''),t.status,coalesce(t.last_at,t.created_at),
		CASE WHEN t.contact_id=ANY($3) THEN '' ELSE coalesce((SELECT name FROM contacts WHERE id=t.contact_id),'') END FROM tickets t WHERE t.company_id=$1 AND t.contact_id=ANY($2) AND t.merged_into IS NULL
		AND (t.source IN ('page','email','chat') OR EXISTS (SELECT 1 FROM ticket_items i WHERE i.ticket_id=t.id AND i.kind IN ('in','out'))) ORDER BY t.status='resolved',coalesce(t.last_at,t.created_at) DESC LIMIT 200`, p.Company, g.Whole, g.IDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x portalRow
		var code, ref, kind, st string
		if err = rows.Scan(&code, &x.Title, &ref, &kind, &st, &x.at, &x.Who); err != nil {
			return nil, err
		}
		x.Sub, x.Link, x.State, x.Tone, x.Need, x.Button = strings.Trim(ref+", "+kind, ", "), "/ticket/"+code, portalState[st][0], portalState[st][1], st == "waiting", map[bool]string{true: "Answer", false: "Open"}[st == "waiting"]
		v.Rows = append(v.Rows, x)
	}
	var page string
	if s.DB.Sys.QueryRow(ctx, "SELECT page_code FROM ticket_setup WHERE company_id=$1 AND page", p.Company).Scan(&page) == nil {
		v.Links = append(v.Links, M{"Name": "New request", "Path": "/support/" + page, "Main": true})
	}
	if h, err := s.helpOf(ctx, p.Company); err == nil && h.Enabled {
		v.Links = append(v.Links, M{"Name": "Look for an answer", "Path": s.helpAt(h)})
	}
	return v, rows.Err()
}

func (s *Server) portalQuotes(ctx context.Context, p *portal, g *patron, loc *time.Location) (*portalView, error) {
	v := &portalView{Key: "quotes", Name: "Quotes", Empty: "There is no quote for you yet."}
	rows, err := s.DB.Sys.Query(ctx, `SELECT q.code,q.title,coalesce((SELECT u.prefix FROM quote_setup u WHERE u.company_id=q.company_id),'')||q.number,q.status,q.total::float8,q.currency,coalesce(q.sent_at,q.created_at),q.valid_until,q.valid_until<(now() AT TIME ZONE $4)::date,
		CASE WHEN q.contact_id=ANY($3) THEN '' ELSE coalesce((SELECT name FROM contacts WHERE id=q.contact_id),'') END FROM quotes q WHERE q.company_id=$1 AND q.contact_id=ANY($2) AND q.status<>'draft' AND q.doc IS NOT NULL ORDER BY q.status<>'sent',coalesce(q.sent_at,q.created_at) DESC LIMIT 200`, p.Company, g.Whole, g.IDs, loc.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x portalRow
		var code, ref, st, cur string
		var sum float64
		var until *time.Time
		var late *bool
		if err = rows.Scan(&code, &x.Title, &ref, &st, &sum, &cur, &x.at, &until, &late, &x.Who); err != nil {
			return nil, err
		}
		x.Sub, x.Link, x.Button, x.Sum = ref, "/quote/"+code, "Open", cash(sum, cur)
		switch {
		case st == "accepted":
			x.State, x.Tone = "Accepted", "done"
		case st == "declined":
			x.State, x.Tone = "Refused", "off"
		case st == "expired" || late != nil && *late:
			x.State, x.Tone = "Ended", "off"
		default:
			x.State, x.Tone, x.Need, x.Button = "Waits for your answer", "need", true, "Read and answer"
			if until != nil {
				x.Sub += ", valid until " + until.Format("2 January 2006")
			}
		}
		v.Rows = append(v.Rows, x)
	}
	return v, rows.Err()
}

func (s *Server) portalBills(ctx context.Context, p *portal, g *patron, loc *time.Location) (*portalView, error) {
	v := &portalView{Key: "invoices", Name: "Invoices", Empty: "There is no invoice for you yet."}
	sums := map[string]float64{}
	if p.has("crm") {
		rows, err := s.DB.Sys.Query(ctx, `SELECT b.code,coalesce(nullif(b.title,''),b.label),b.label,b.kind,`+billStateOf("(now() AT TIME ZONE $4)::date")+`,b.total::float8,(`+billLeft+`)::float8,b.currency,b.due,coalesce(b.date::timestamptz,b.created_at),
			CASE WHEN b.contact_id=ANY($3) THEN '' ELSE coalesce((SELECT name FROM contacts WHERE id=b.contact_id),'') END FROM bills b WHERE b.company_id=$1 AND b.contact_id=ANY($2) AND b.status<>'draft' AND b.doc IS NOT NULL ORDER BY b.status<>'open',b.due,b.id DESC LIMIT 300`, p.Company, g.Whole, g.IDs, loc.String())
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var x portalRow
			var code, label, kind, st, cur string
			var total, left float64
			var due *time.Time
			if err = rows.Scan(&code, &x.Title, &label, &kind, &st, &total, &left, &cur, &due, &x.at, &x.Who); err != nil {
				return nil, err
			}
			x.Link, x.Button, x.Sum, x.Sub = "/bill/"+code, "Open", cash(total, cur), label
			if x.Title == label {
				x.Sub = ""
			}
			switch st {
			case "paid":
				x.State, x.Tone = "Paid", "done"
			case "void":
				x.State, x.Tone = "Not valid any more", "off"
			case "credit":
				x.State, x.Tone = "Credit note", "done"
			default:
				x.Need, x.Button, x.State, x.Tone = true, "Open and pay", "Open", "need"
				if due != nil {
					x.State = "Pay by " + due.Format("2 January")
				}
				if st == "late" {
					x.State, x.Tone = "Was due on "+due.Format("2 January"), "late"
				}
				if left < total {
					x.Sub = strings.Trim(x.Sub+", "+cash(left, cur)+" is still open", ", ")
				}
				sums[cur] += left
			}
			v.Rows = append(v.Rows, x)
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	// amounts that somebody asked for without an invoice
	rows, err := s.DB.Sys.Query(ctx, "SELECT code,coalesce(nullif(about,''),'Payment'),amount::float8,currency,status,created_at FROM payments WHERE company_id=$1 AND contact_id=ANY($2) AND bill_id IS NULL AND quote_id IS NULL AND invoice_id IS NULL AND (status IN ('check','paid') OR status='open' AND (expires_at IS NULL OR expires_at>now())) ORDER BY id DESC LIMIT 100", p.Company, g.IDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x portalRow
		var code, cur, st string
		var sum float64
		if err = rows.Scan(&code, &x.Title, &sum, &cur, &st, &x.at); err != nil {
			return nil, err
		}
		x.Link, x.Sum, x.Button = "/pay/"+code, cash(sum, cur), "Open"
		switch st {
		case "paid":
			x.State, x.Tone = "Paid", "done"
		case "check":
			x.State = "We look for your payment"
		default:
			x.State, x.Tone, x.Need, x.Button = "Open", "need", true, "Pay"
			sums[cur] += sum
		}
		v.Rows = append(v.Rows, x)
	}
	slices.SortStableFunc(v.Rows, func(a, b portalRow) int {
		if a.Need != b.Need {
			return map[bool]int{true: -1, false: 1}[a.Need]
		}
		if a.Need {
			return 0
		}
		return b.at.Compare(a.at)
	})
	l := []string{}
	for c, x := range sums {
		if x > 0 {
			l = append(l, cash(x, c))
		}
	}
	slices.Sort(l)
	v.Open = strings.Join(l, " and ")
	return v, rows.Err()
}

func (s *Server) portalBuys(ctx context.Context, p *portal, g *patron, loc *time.Location) (*portalView, error) {
	v := &portalView{Key: "orders", Name: "Orders", Empty: "You have no orders yet."}
	names := func(l []OrderItem) string {
		out := []string{}
		for _, x := range l {
			n := x.Name
			if x.Qty > 1 {
				n = fmt.Sprintf("%v × %s", x.Qty, n)
			}
			if n != "" {
				out = append(out, n)
			}
		}
		if len(out) > 3 {
			out = append(out[:3], fmt.Sprintf("and %d more", len(out)-3))
		}
		return cutRunes(strings.Join(out, ", "), 160)
	}
	type parcelBit struct{ State, Url, Number string }
	page := false
	if u, err := s.orderSetup(ctx, p.Company); err == nil {
		page = u.Page
	}
	back, err := s.returnSetup(ctx, p.Company)
	if err != nil || !back.On {
		back = nil
	}
	rows, err := s.DB.Sys.Query(ctx, `SELECT * FROM (
		SELECT coalesce(nullif(o.external_number,''),'C'||o.id),o.items,o.amount::float8,o.currency,CASE o.status WHEN 'new' THEN 'got' WHEN 'accepted' THEN 'made' ELSE o.status END,o.created_at AS at,'',coalesce(o.tracking_url,''),coalesce((SELECT p.state||'|'||p.number||'|'||p.url FROM parcels p WHERE p.order_id=o.id ORDER BY p.id DESC LIMIT 1),''),
			coalesce((SELECT k.code FROM parcel_cases k JOIN parcels p ON p.id=k.parcel_id WHERE p.order_id=o.id AND k.state='ask' LIMIT 1),''),coalesce((SELECT r.code||'|R'||r.id||'|'||r.state FROM returns r WHERE r.chat_order_id=o.id AND r.state<>'cancelled' ORDER BY r.id DESC LIMIT 1),'')
			FROM chat_orders o WHERE o.company_id=$1 AND o.contact_id=ANY($2) AND o.kind='order'
		UNION ALL
		SELECT coalesce(nullif(o.number,''),o.external_id),o.items,o.amount::float8,o.currency,CASE WHEN o.delivery<>'' THEN o.delivery WHEN o.status IN ('pending','calling','no_answer','review') THEN 'ask' WHEN o.status IN ('confirmed','cancelled') THEN o.status ELSE 'got' END,o.created_at,coalesce(o.link,''),'',
			coalesce((SELECT p.state||'|'||p.number||'|'||p.url FROM parcels p WHERE p.company_id=o.company_id AND p.order_number IN (o.number,o.external_id) AND p.order_number<>'' AND p.contact_id=ANY($2) ORDER BY p.id DESC LIMIT 1),''),
			coalesce((SELECT k.code FROM parcel_cases k WHERE k.order_id=o.id AND k.state='ask' LIMIT 1),''),coalesce((SELECT r.code||'|R'||r.id||'|'||r.state FROM returns r WHERE r.order_id=o.id AND r.state<>'cancelled' ORDER BY r.id DESC LIMIT 1),'')
			FROM orders o WHERE o.company_id=$1 AND o.contact_id=ANY($2) AND o.kind='order' AND NOT EXISTS (SELECT 1 FROM chat_orders c WHERE c.robo_id=o.id)
		) x ORDER BY at DESC LIMIT 200`, p.Company, g.IDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x portalRow
		var no, cur, st, link, track, par, prob, ret string
		var items []OrderItem
		var sum float64
		if err = rows.Scan(&no, &items, &sum, &cur, &st, &x.at, &link, &track, &par, &prob, &ret); err != nil {
			return nil, err
		}
		x.Title, x.Sub, x.Track = "Order "+no, names(items), track
		if sum > 0 {
			x.Sum = cash(sum, cur)
		}
		if f := strings.SplitN(par, "|", 3); len(f) == 3 {
			x.Track = first(f[2], x.Track)
			st = map[string]string{"booked": "made", "on_way": "sent", "out": "out", "failed": "failed", "delivered": "done", "returned": "returned"}[f[0]]
			x.Sub = strings.Trim(x.Sub+", parcel "+f[1], ", ")
		}
		switch st {
		case "ask":
			x.State = "We have it and call you to confirm it"
			if page && link != "" {
				x.State, x.Tone, x.Need, x.Link, x.Button = "Waits for your yes", "need", true, "/o/"+link, "Confirm"
			}
		case "got":
			x.State = "We have it"
		case "made", "confirmed":
			x.State = "Being prepared"
		case "sent":
			x.State = "On the way"
		case "out":
			x.State, x.Tone = "Arrives today", "need"
		case "failed":
			x.State, x.Tone = "Nobody could take it", "late"
		case "done", "delivered":
			x.State, x.Tone = "Delivered", "done"
		case "returned":
			x.State, x.Tone = "Came back to us", "off"
		case "cancelled":
			x.State, x.Tone = "Cancelled", "off"
		}
		if prob != "" {
			x.State, x.Tone, x.Need, x.Link, x.Button = "Nobody could take it. When should it come again?", "need", true, "/parcel/"+prob, "Tell us"
		}
		if f := strings.SplitN(ret, "|", 3); len(f) == 3 {
			x.State, x.Link, x.Button = "Return "+f[1]+": "+returnSays[f[2]], "/send-back/r/"+f[0], "See the return"
			if x.Tone = "done"; f[2] == "approved" {
				x.Tone, x.Need = "need", true
			}
		} else if back != nil && (st == "done" || st == "delivered") && time.Since(x.at) < time.Duration(back.Days+30)*24*time.Hour {
			x.Link, x.Button = "/send-back/"+back.Code+"?order="+url.QueryEscape(no), "Send something back"
		}
		if !webURL(x.Track) {
			x.Track = ""
		}
		v.Rows = append(v.Rows, x)
	}
	return v, rows.Err()
}

func webURL(v string) bool {
	return strings.HasPrefix(v, "https://") || strings.HasPrefix(v, "http://")
}

func (s *Server) portalMeetings(ctx context.Context, p *portal, g *patron, loc *time.Location) (*portalView, error) {
	v := &portalView{Key: "meetings", Name: "Appointments", Empty: "You have no appointments."}
	rows, err := s.DB.Sys.Query(ctx, `SELECT * FROM (
		SELECT m.title AS title,m.starts_at AS at,m.ends_at AS till,m.status AS state,CASE WHEN m.page_id IS NOT NULL THEN '/booked/'||m.code ELSE '' END AS link,m.place AS place,'m' AS what FROM meetings m WHERE m.company_id=$1 AND m.contact_id=ANY($2) AND m.kind<>'busy' AND (m.page_id IS NOT NULL OR m.invite)
		UNION ALL SELECT o.name,o.starts_at,o.starts_at,o.status,'','','b' FROM chat_orders o WHERE o.company_id=$1 AND o.contact_id=ANY($2) AND o.kind='booking' AND o.starts_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM meetings m WHERE m.chat_order_id=o.id)
		UNION ALL SELECT 'Visit by '||u.name,(f.day+coalesce(f.at,'12:00'))::timestamp AT TIME ZONE c.timezone,(f.day+1)::timestamp AT TIME ZONE c.timezone,f.status,'','',CASE WHEN f.at IS NULL THEN 'd' ELSE 'v' END FROM field_visits f JOIN users u ON u.id=f.user_id JOIN companies c ON c.id=f.company_id WHERE f.company_id=$1 AND f.contact_id=ANY($2) AND f.status IN ('planned','there','done') AND (f.told_at IS NOT NULL OR f.at IS NOT NULL)
		UNION ALL SELECT e.name,e.starts_at,e.ends_at,x.state,'/pass/'||x.code,'','e' FROM mkt_event_people x JOIN mkt_events e ON e.id=x.event_id WHERE x.company_id=$1 AND x.contact_id=ANY($2)
		) x ORDER BY till<now(),CASE WHEN till<now() THEN -extract(epoch FROM at) ELSE extract(epoch FROM at) END LIMIT 200`, p.Company, g.IDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x portalRow
		var till time.Time
		var st, place, what string
		if err = rows.Scan(&x.Title, &x.at, &till, &st, &x.Link, &place, &what); err != nil {
			return nil, err
		}
		if what == "b" {
			x.Title = "Booking"
		}
		x.Date, x.Sub = x.at.In(loc).Format("Monday, 2 January 2006, 15:04"), place
		if what == "d" { // the day is known, the hour is not
			x.Date = x.at.In(loc).Format("Monday, 2 January 2006")
		}
		if webURL(place) {
			x.Sub = ""
		}
		past := till.Before(time.Now())
		switch {
		case st == "cancelled":
			x.State, x.Tone = "Cancelled", "off"
		case past && st == "missed":
			x.State, x.Tone = "Missed", "off"
		case past:
			x.State, x.Tone = "Over", "off"
		case st == "unpaid":
			x.State, x.Tone, x.Need = "Not paid yet", "need", true
		case st == "waiting":
			x.State = "On the waiting list"
		default:
			x.State, x.Tone = "Planned", "done"
		}
		if x.Link != "" {
			x.Button = map[bool]string{true: "Open", false: "Change"}[past || st == "cancelled" || what == "e"]
		}
		v.Rows = append(v.Rows, x)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if p.has("crm") {
		b, err := s.DB.Sys.Query(ctx, "SELECT name,code FROM booking_pages WHERE company_id=$1 AND enabled ORDER BY id LIMIT 6", p.Company)
		if err != nil {
			return nil, err
		}
		defer b.Close()
		for b.Next() {
			var name, code string
			if err = b.Scan(&name, &code); err != nil {
				return nil, err
			}
			v.Links = append(v.Links, M{"Name": "Book: " + name, "Path": "/book/" + code, "Main": len(v.Links) == 0})
		}
	}
	return v, nil
}

const portalFileSQL = "f.company_id=$1 AND f.shared AND (f.contact_id=ANY($2) OR f.deal_id IN (SELECT id FROM deals WHERE company_id=$1 AND contact_id=ANY($2)) OR f.organization_id=ANY($3))"

func (s *Server) portalFiles(ctx context.Context, p *portal, g *patron, loc *time.Location) (*portalView, error) {
	v := &portalView{Key: "files", Name: "Files", Empty: "There are no files for you yet."}
	rows, err := s.DB.Sys.Query(ctx, "SELECT f.id,f.name,f.kind,f.size,f.ends_on,f.at,f.source='customer',f.got_at IS NULL FROM record_files f WHERE "+portalFileSQL+" ORDER BY f.id DESC LIMIT 300", p.Company, g.Whole, g.Orgs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x portalRow
		var id, size int64
		var kind string
		var ends *time.Time
		var mine, fresh bool
		if err = rows.Scan(&id, &x.Title, &kind, &size, &ends, &x.at, &mine, &fresh); err != nil {
			return nil, err
		}
		x.Link, x.Button, x.Sub = "/my/"+p.Code+"/file/"+itoa(id), "Download", strings.Trim(kind+", "+sizeWord(size), ", ")
		if ends != nil {
			x.Sub += ", valid until " + ends.Format("2 January 2006")
		}
		if mine {
			x.State = "Sent by you"
		} else if fresh {
			x.State, x.Tone = "New", "need"
		}
		v.Rows = append(v.Rows, x)
	}
	return v, rows.Err()
}

func sizeWord(n int64) string {
	if n < 1<<20 {
		return fmt.Sprintf("%d KB", max(1, n/1024))
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

func (s *Server) portalViews(ctx context.Context, p *portal, g *patron) (l []*portalView, err error) {
	loc := hours.Zone(s.zone(ctx, p.Company))
	for _, x := range []struct {
		key string
		f   func(context.Context, *portal, *patron, *time.Location) (*portalView, error)
	}{{"tickets", s.portalTickets}, {"quotes", s.portalQuotes}, {"papers", s.portalPapers}, {"invoices", s.portalBills}, {"orders", s.portalBuys}, {"meetings", s.portalMeetings}, {"projects", s.portalProjects}, {"files", s.portalFiles}} {
		if !p.shows(x.key) {
			continue
		}
		v, err := x.f(ctx, p, g, loc)
		if err != nil {
			return nil, fmt.Errorf("account, %s: %w", x.key, err)
		}
		v.Path = "/my/" + p.Code + "/" + v.Key
		for i := range v.Rows {
			if v.Rows[i].Need {
				v.Need++
			}
			if v.Rows[i].Date == "" && !v.Rows[i].at.IsZero() {
				v.Rows[i].Date = v.Rows[i].at.In(loc).Format("2 January 2006")
			}
		}
		l = append(l, v)
	}
	return
}

// portalMore are the points and choices, which have pages of their own.
func (s *Server) portalMore(ctx context.Context, p *portal, g *patron) (l []M) {
	if p.shows("rewards") {
		if u, err := s.rewardsOf(ctx, "r.company_id=$1", p.Company); err == nil && u.On {
			var code string
			var points int
			if s.DB.Sys.QueryRow(ctx, "SELECT code,balance FROM reward_members WHERE company_id=$1 AND contact_id=ANY($2) AND NOT blocked ORDER BY balance DESC LIMIT 1", p.Company, g.IDs).Scan(&code, &points) == nil {
				l = append(l, M{"Name": first(u.Name, "Your points"), "Sub": fmt.Sprintf("You have %d %s.", points, first(u.Unit, "points")), "Path": "/rewards/" + code})
			} else {
				l = append(l, M{"Name": first(u.Name, "Our rewards"), "Sub": "Take part and collect points.", "Path": "/rewards/in/" + u.Code})
			}
		}
	}
	if p.shows("choices") {
		if p.has("meta|outreach") {
			l = append(l, M{"Name": "Messages from us", "Sub": "Choose what you want to hear about.", "Path": strings.TrimPrefix(s.choiceLink(p.Company, g.Main), s.site(p.Company))})
		}
		if at := s.dataPage(ctx, p.Company); at != "" {
			l = append(l, M{"Name": "Your data", "Sub": "Ask for a copy, or for something to be corrected or deleted.", "Path": strings.TrimPrefix(at, s.site(p.Company))})
		}
	}
	return
}

// open wraps the public pages: it finds the company and limits how often somebody asks.
func (s *Server) portalPages() {
	open := func(f func(w http.ResponseWriter, r *http.Request, p *portal) error) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			if !s.limits.ok("my:"+s.ip(r), 120, time.Minute) {
				return &Err{429, "slow_down", "Too many requests. Wait a minute.", ""}
			}
			p, err := s.portalOf(r.Context(), "p.code=$1", r.PathValue("code"))
			if err != nil || !p.On {
				http.Error(w, "This page does not exist.", 404)
				return nil
			}
			return f(w, r, p)
		}
	}
	s.public("GET /my/{code}", open(func(w http.ResponseWriter, r *http.Request, p *portal) error {
		g := s.patron(r, p)
		if g == nil {
			return s.portalHTML(w, r, p, M{"Page": "in", "Next": portalNext(r.URL.Query().Get("next"))}, 200)
		}
		return s.portalHome(w, r, p, g, M{"Page": "home"}, 200)
	}))
	s.public("POST /my/{code}", open(s.portalSignIn))
	s.public("GET /my/{code}/in/{key}", open(s.portalKeyPage))
	s.public("POST /my/{code}/in/{key}", open(s.portalKeyPage))
	s.public("GET /my/{code}/file/{id}", open(s.portalFile))
	s.public("GET /my/{code}/{page}", open(func(w http.ResponseWriter, r *http.Request, p *portal) error {
		g := s.patron(r, p)
		page := r.PathValue("page")
		if g == nil {
			http.Redirect(w, r, "/my/"+p.Code+"?next="+portalNext(page), http.StatusSeeOther)
			return nil
		}
		return s.portalHome(w, r, p, g, M{"Page": page}, 200)
	}))
	s.public("POST /my/{code}/{page}", open(s.portalDo))
}

var portalPage = regexp.MustCompile(`^(tickets|quotes|papers|invoices|orders|meetings|projects|files|me)$`)

func portalNext(v string) string {
	if portalPage.MatchString(v) {
		return v
	}
	return ""
}

func (s *Server) portalHome(w http.ResponseWriter, r *http.Request, p *portal, g *patron, d M, code int) error {
	ctx, page := r.Context(), d["Page"].(string)
	l, err := s.portalViews(ctx, p, g)
	if err != nil {
		return err
	}
	d["G"], d["Views"], d["Ok"] = g, l, r.URL.Query().Get("ok") != "" && d["Bad"] == nil
	switch page {
	case "home":
		need := []M{}
		for _, v := range l {
			for _, x := range v.Rows {
				if x.Need {
					need = append(need, M{"Row": x, "Of": v.Name})
				}
			}
		}
		d["Need"], d["More"] = need, s.portalMore(ctx, p, g)
		var line, label string
		s.DB.Sys.QueryRow(ctx, "SELECT l.public_id,l.label FROM web_lines l JOIN companies c ON c.id=l.company_id AND 'calls'=ANY(c.modules) WHERE l.company_id=$1 AND l.account AND l.enabled ORDER BY l.id LIMIT 1", p.Company).Scan(&line, &label)
		if x, err := s.webLine(ctx, line); err == nil && line != "" && (x.Closed != "hide" || s.isOpen(ctx, x.Company, x.Schedule)) {
			d["Call"] = M{"Path": "/call/" + line, "Name": first(label, "Call us")}
		}
		loc := hours.Zone(s.zone(ctx, p.Company))
		for _, v := range l {
			if v.Key == "meetings" && len(v.Rows) > 0 && v.Rows[0].at.After(time.Now()) && v.Rows[0].Tone == "done" {
				d["NextOn"], d["Next"] = v.Rows[0].at.In(loc).Format("Monday, 2 January, 15:04"), v.Rows[0]
			}
		}
	case "me":
		var n int
		s.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM portal_sessions WHERE company_id=$1 AND way=$2 AND address=$3 AND ends_at>now()", p.Company, g.Way, g.Addr).Scan(&n)
		d["Devices"], d["SMS"] = n, slices.Contains(p.Ways, "sms")
	default:
		i := slices.IndexFunc(l, func(v *portalView) bool { return v.Key == page })
		if i < 0 {
			http.Error(w, "This page does not exist.", 404)
			return nil
		}
		d["View"] = l[i]
	}
	return s.portalHTML(w, r, p, d, code)
}

func (s *Server) portalSignIn(w http.ResponseWriter, r *http.Request, p *portal) error {
	ctx := r.Context()
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if r.ParseForm() != nil {
		return bad("The form could not be read.")
	}
	f := func(k string) string { return strings.TrimSpace(r.PostForm.Get(k)) }
	d := M{"Page": "in", "V": map[string]string{"address": f("address"), "name": f("name")}, "Next": portalNext(f("next"))}
	again := func(t string) error { d["Bad"] = t; return s.portalHTML(w, r, p, d, 400) }
	if f("website") != "" { // only robots fill this in
		return s.portalHTML(w, r, p, d, 200)
	}
	if f("act") == "code" {
		d["Page"], d["Key"] = "code", f("key")
		if !s.limits.ok("my-code:"+s.ip(r), 30, 10*time.Minute) {
			return again("Too many tries from here. Wait some minutes.")
		}
		k, wrong := s.portalCheck(ctx, p, f("key"), f("code"))
		if wrong != "" {
			return again(wrong)
		}
		if k.Kind != "code" {
			return again("This is not the code.")
		}
		if err := s.portalFirst(ctx, p, k, f("name")); err != nil {
			return again("We cannot open an account for this address. Write to us.")
		}
		if err := s.patronIn(w, r, p, k.Way, k.Addr); err != nil {
			return again("We cannot open an account for this address. Write to us.")
		}
		http.Redirect(w, r, strings.TrimSuffix("/my/"+p.Code+"/"+portalNext(f("next")), "/"), http.StatusSeeOther)
		return nil
	}
	way, addr, wrong := s.portalAddr(ctx, p, f("address"))
	if wrong != "" {
		return again(wrong)
	}
	if !s.limits.ok("my-ask:"+s.ip(r), 30, 10*time.Minute) {
		return again("Too many tries from here. Wait some minutes.")
	}
	d["Page"], d["Key"], d["To"], d["Way"] = "code", secure.Token(16), first(f("address"), addr), way
	_, err := s.patronOf(ctx, p.Company, way, addr)
	blocked := false
	if err != nil {
		s.DB.Sys.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM portal_people x JOIN contacts k ON k.id=x.contact_id WHERE k.company_id=$1 AND x.blocked AND ($2='email' AND lower(k.email)=$3 OR $2='sms' AND k.phone_norm=$3))", p.Company, way, addr).Scan(&blocked)
	}
	if err == nil || p.New && !blocked && s.limits.ok("my-new:"+itoa(p.Company), 100, time.Hour) { // codes by SMS cost money
		key, err := s.portalSend(ctx, p, "code", way, addr, 0, s.ip(r))
		switch {
		case errors.Is(err, errWait):
			return again("We sent several codes already. Look at the newest one, or wait an hour.")
		case err != nil:
			slog.Warn("code for an account", "company", p.Company, "way", way, "err", err)
			d["Page"] = "in"
			return again("We cannot send you a code right now. Try again later.")
		}
		d["Key"] = key
	} else if s.portalNobody(ctx, p, way, addr, s.ip(r)) != nil {
		return again("We sent several codes already. Look at the newest one, or wait an hour.")
	}
	return s.portalHTML(w, r, p, d, 200)
}

// portalFirst makes a contact of somebody new, when the company wants that.
func (s *Server) portalFirst(ctx context.Context, p *portal, k *portalKey, name string) error {
	if _, err := s.patronOf(ctx, p.Company, k.Way, k.Addr); err == nil || !p.New {
		return err
	}
	in := leadIn{Name: cutRunes(name, 150)}
	if k.Way == "email" {
		in.Email = k.Addr
	} else {
		in.Phone = "+" + k.Addr
	}
	_, _, err := s.lead(ctx, p.Company, "account", in)
	return err
}

// portalKeyPage is where the button of an email leads. Programs that look at links only open the page, so a person presses once more.
func (s *Server) portalKeyPage(w http.ResponseWriter, r *http.Request, p *portal) error {
	ctx, key := r.Context(), r.PathValue("key")
	var k portalKey
	if s.DB.Sys.QueryRow(ctx, "SELECT "+portalKeyCols+" FROM portal_keys WHERE company_id=$1 AND link_hash=$2 AND used_at IS NULL AND ends_at>now() AND kind IN ('code','invite','link')", p.Company, hashOf(key)).Scan(&k.ID, &k.Kind, &k.Way, &k.Addr, &k.Contact) != nil {
		if s.patron(r, p) != nil {
			http.Redirect(w, r, "/my/"+p.Code, http.StatusSeeOther)
			return nil
		}
		return s.portalHTML(w, r, p, M{"Page": "in", "Bad": "This link was used already or is too old. Sign in with a code."}, 410)
	}
	if r.Method != http.MethodPost {
		return s.portalHTML(w, r, p, M{"Page": "press"}, 200)
	}
	if t, err := s.DB.Sys.Exec(ctx, "UPDATE portal_keys SET used_at=now() WHERE id=$1 AND used_at IS NULL", k.ID); err != nil || t.RowsAffected() != 1 {
		return s.portalHTML(w, r, p, M{"Page": "in", "Bad": "This link was used already. Sign in with a code."}, 410)
	}
	err := s.portalFirst(ctx, p, &k, "")
	if err == nil {
		err = s.patronIn(w, r, p, k.Way, k.Addr)
	}
	if err != nil {
		return s.portalHTML(w, r, p, M{"Page": "in", "Bad": "We cannot open an account for this address. Write to us."}, 403)
	}
	http.Redirect(w, r, "/my/"+p.Code, http.StatusSeeOther)
	return nil
}

func (s *Server) portalFile(w http.ResponseWriter, r *http.Request, p *portal) error {
	g := s.patron(r, p)
	if g == nil {
		http.Redirect(w, r, "/my/"+p.Code+"?next=files", http.StatusSeeOther)
		return nil
	}
	var f recordFile
	if !p.shows("files") || s.DB.Sys.QueryRow(r.Context(), "SELECT f.id,f.name,f.mime,f.token FROM record_files f WHERE "+portalFileSQL+" AND f.id=$4", p.Company, g.Whole, g.Orgs, atoi(r.PathValue("id"))).Scan(&f.ID, &f.Name, &f.Mime, &f.Token) != nil {
		http.Error(w, "This file does not exist.", 404)
		return nil
	}
	v, err := s.sendFile(&f)
	if err != nil {
		http.Error(w, "This file does not exist.", 404)
		return nil
	}
	s.DB.Sys.Exec(r.Context(), "UPDATE record_files SET got_at=coalesce(got_at,now()) WHERE id=$1 AND source<>'customer'", f.ID)
	v.(fileReply)(w, r)
	return nil
}

// portalDo is everything that a signed-in customer changes.
func (s *Server) portalDo(w http.ResponseWriter, r *http.Request, p *portal) error {
	ctx, page := r.Context(), r.PathValue("page")
	g := s.patron(r, p)
	if g == nil {
		http.Redirect(w, r, "/my/"+p.Code, http.StatusSeeOther)
		return nil
	}
	back := func(d M, code int) error { d["Page"] = page; return s.portalHome(w, r, p, g, d, code) }
	if !s.limits.ok("my-do:"+itoa(g.Session), 40, 10*time.Minute) {
		return &Err{429, "slow_down", "Too many changes. Wait some minutes.", ""}
	}
	if page == "files" {
		if !p.Files || !p.shows("files") {
			return back(M{"Bad": "Files cannot be sent here."}, 403)
		}
		r.Body = http.MaxBytesReader(w, r.Body, 55<<20)
		id := &Ident{Company: p.Company, system: true, key: true}
		out, err := s.fileAdd(r, id, "contacts", g.Main, "customer")
		var e *Err
		if errors.As(err, &e) {
			return back(M{"Bad": e.Message}, 400)
		} else if err != nil {
			return err
		}
		n := len(out.(M)["ids"].([]int64))
		if g.Owner != 0 {
			s.tellPeople(ctx, p.Company, []int64{g.Owner}, "plan", g.Name+map[bool]string{true: " sent you a file", false: fmt.Sprintf(" sent you %d files", n)}[n == 1], "Open the contact", "/contacts/"+itoa(g.Main))
		}
		http.Redirect(w, r, "/my/"+p.Code+"/files?ok=1", http.StatusSeeOther)
		return nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if r.ParseForm() != nil {
		return bad("The form could not be read.")
	}
	f := func(k string) string { return strings.TrimSpace(strings.ReplaceAll(r.PostForm.Get(k), "\x00", "")) }
	if page == "out" {
		q := "DELETE FROM portal_sessions WHERE id=$1"
		if f("all") != "" {
			q = "DELETE FROM portal_sessions x USING portal_sessions me WHERE me.id=$1 AND x.company_id=me.company_id AND x.way=me.way AND x.address=me.address"
		}
		if _, err := s.DB.Sys.Exec(ctx, q, g.Session); err != nil {
			return err
		}
		http.SetCookie(w, &http.Cookie{Name: portalCookie(p.Company), Path: "/", MaxAge: -1, HttpOnly: true})
		http.Redirect(w, r, "/my/"+p.Code, http.StatusSeeOther)
		return nil
	}
	if page != "me" || !p.Edit {
		http.Error(w, "This page does not exist.", 404)
		return nil
	}
	switch f("act") {
	case "save":
		name := f("name")
		if name == "" || len([]rune(name)) > 150 || len([]rune(f("city"))) > 150 || len([]rune(f("address"))) > 400 {
			return back(M{"Bad": "Enter your name, and at most 400 letters for the address."}, 400)
		}
		if _, err := s.DB.Sys.Exec(ctx, "UPDATE contacts SET name=$2,city=$3,address=$4,updated_at=now() WHERE id=$1 AND (name,city,address)<>($2,$3,$4)", g.Main, name, f("city"), f("address")); err != nil {
			return err
		}
		s.portalNoted(r, p, g, M{"name": name, "city": f("city"), "address": f("address")})
		http.Redirect(w, r, "/my/"+p.Code+"/me?ok=1", http.StatusSeeOther)
		return nil
	case "change":
		way, addr, wrong := s.portalAddr(ctx, p, f("new"))
		if wrong != "" {
			return back(M{"Bad": wrong}, 400)
		}
		if way == g.Way && addr == g.Addr {
			return back(M{"Bad": "This is the address you use already."}, 400)
		}
		key, err := s.portalSend(ctx, p, "change", way, addr, g.Main, s.ip(r))
		if errors.Is(err, errWait) {
			return back(M{"Bad": "We sent several codes already. Wait an hour."}, 429)
		} else if err != nil {
			return back(M{"Bad": "We cannot send you a code right now. Try again later."}, 409)
		}
		return back(M{"Change": key, "To": f("new")}, 200)
	case "code":
		k, wrong := s.portalCheck(ctx, p, f("key"), f("code"))
		if wrong == "" && (k.Kind != "change" || !slices.Contains(g.IDs, k.Contact)) {
			wrong = "This is not the code."
		}
		if wrong != "" {
			return back(M{"Bad": wrong, "Change": f("key"), "To": f("to")}, 400)
		}
		q, val := "UPDATE contacts SET email=$2,updated_at=now() WHERE id=$1", k.Addr
		if k.Way == "sms" {
			q, val = "UPDATE contacts SET phone='+'||$2,phone_norm=$2,updated_at=now() WHERE id=$1", k.Addr
		}
		if _, err := s.DB.Sys.Exec(ctx, q, k.Contact, val); err != nil {
			slog.Warn("new address of a customer", "err", err)
			return back(M{"Bad": "This address belongs to another account. Write to us."}, 409)
		}
		if k.Way == g.Way { // they go on with the new one, and other devices with the old one are out
			s.DB.Sys.Exec(ctx, "UPDATE portal_sessions SET address=$2 WHERE id=$1", g.Session, k.Addr)
			s.DB.Sys.Exec(ctx, "DELETE FROM portal_sessions WHERE company_id=$1 AND way=$2 AND address=$3", p.Company, g.Way, g.Addr)
		}
		s.portalNoted(r, p, g, M{map[bool]string{true: "phone", false: "email"}[k.Way == "sms"]: k.Addr})
		http.Redirect(w, r, "/my/"+p.Code+"/me?ok=1", http.StatusSeeOther)
		return nil
	}
	return back(M{}, 200)
}

func (s *Server) portalNoted(r *http.Request, p *portal, g *patron, what M) {
	what["by"] = "the customer, in their account"
	s.audit(r, &Ident{Company: p.Company, system: true}, "changed", "contacts", g.Main, what)
	s.changed("contacts", p.Company)
	s.Emit(p.Company, "account.changed", M{"contact_id": g.Main, "name": g.Name})
}

// ── the panel ──

func (s *Server) portalRoutes() {
	s.portalPages()
	h := func(pattern, perm string, f func(r *http.Request, id *Ident) (any, error)) {
		s.handle(pattern, perm, func(r *http.Request, id *Ident) (any, error) {
			if !id.moduleOn(portalMod) {
				return nil, forbidden()
			}
			return f(r, id)
		})
	}
	h("GET /api/customer-accounts/setup", portalEdit, s.portalShow)
	h("PUT /api/customer-accounts/setup", portalEdit, s.portalSave)
	h("GET /api/customer-accounts", portalEdit, s.portalList)
	h("GET /api/customer-accounts/{contact}", portalEdit+"|contacts.view", s.portalBox)
	h("PUT /api/customer-accounts/{contact}", portalEdit, s.portalSet)
	h("POST /api/customer-accounts/{contact}/invite", portalEdit+"|contacts.edit", s.portalInvite)
	h("PUT /api/files/{id}/share", "", func(r *http.Request, id *Ident) (any, error) {
		var in struct{ Shared bool }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		f, err := s.recordFile(r, id, true)
		if err != nil {
			return nil, err
		}
		if f.Rec != nil {
			return nil, bad("Customers see files of contacts, companies and deals. Put the file there.")
		}
		_, err = s.DB.Sys.Exec(r.Context(), "UPDATE record_files SET shared=$2,got_at=CASE WHEN $2 THEN got_at END WHERE id=$1", f.ID, in.Shared)
		s.audit(r, id, map[bool]string{true: "shared", false: "stopped sharing"}[in.Shared], "record_files", f.ID, M{"name": f.Name})
		s.changed("record_files", id.Company)
		return in, err
	})
	s.v1("POST /v1/account-links", "contacts", func(r *http.Request, k *apiKey) (any, error) {
		var in struct {
			Contact int64  `json:"contact_id"`
			Email   string `json:"email"`
			Phone   string `json:"phone"`
			Page    string `json:"page"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		p, err := s.portalOf(r.Context(), "p.company_id=$1", k.Company)
		if err != nil || !p.On {
			return nil, conflict("Customer accounts are switched off. Switch them on under Account page settings.")
		}
		var id int64
		if s.DB.Sys.QueryRow(r.Context(), "SELECT id FROM contacts WHERE company_id=$1 AND ($2::bigint>0 AND id=$2 OR $2::bigint=0 AND id=find_contact($1,$3,$4))", k.Company, in.Contact, NormPhone(in.Phone, s.countryOf(r.Context(), k.Company)), in.Email).Scan(&id) != nil {
			return nil, notFound()
		}
		if _, err = s.patronOf(r.Context(), k.Company, "contact", itoa(id)); err != nil {
			return nil, conflict("This customer is blocked from their account.")
		}
		key := secure.Token(32)
		if _, err = s.DB.Sys.Exec(r.Context(), "INSERT INTO portal_keys(company_id,public,kind,way,address,contact_id,link_hash,ends_at) VALUES($1,$2,'link','contact',$3,$4,$5,now()+interval '5 minutes')", k.Company, secure.Token(16), itoa(id), id, hashOf(key)); err != nil {
			return nil, err
		}
		return M{"url": s.portalAt(p) + "/in/" + key, "contact_id": id, "expires_in": 300}, nil
	})
}

func (s *Server) portalShow(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	if _, err := s.DB.Sys.Exec(ctx, "INSERT INTO portal_setup(company_id) VALUES($1) ON CONFLICT DO NOTHING", id.Company); err != nil {
		return nil, err
	}
	p, err := s.portalOf(ctx, "p.company_id=$1", id.Company)
	if err != nil {
		return nil, err
	}
	set, err := db.One(ctx, s.DB.Sys, "SELECT enabled,code,title,intro,home_url,ways,parts,new_ok,edit_me,files_in,days FROM portal_setup WHERE company_id=$1", id.Company)
	if err != nil {
		return nil, err
	}
	parts, miss := []portalPart{}, []M{}
	for _, x := range portalParts {
		if p.has(x.Mod) {
			parts = append(parts, x)
		}
	}
	add := func(text, path string) { miss = append(miss, M{"text": text, "path": path}) }
	if _, _, err := s.mailFrom(ctx, id.Company, true); err != nil && slices.Contains(p.Ways, "email") {
		add("There is no mail server, so nobody gets a code by email.", "/mail-server")
	}
	_, smsErr := s.smsFrom(ctx, id.Company, 0)
	if s.rcsFor(ctx, id.Company, false) != 0 {
		smsErr = nil
	}
	if smsErr != nil && slices.Contains(p.Ways, "sms") {
		add("There is no SMS service, so nobody gets a code on the phone.", "/sms-services")
	}
	if p.shows("tickets") {
		var page bool
		if s.DB.Sys.QueryRow(ctx, "SELECT page FROM ticket_setup WHERE company_id=$1", id.Company).Scan(&page); !page {
			add("The support form is off, so customers see their requests but cannot write a new one.", "/support-page")
		}
	}
	return M{"setup": set, "parts": parts, "url": s.portalAt(p), "missing": miss, "sms": slices.Contains(p.Mods, "outreach")}, nil
}

var portalCode = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{2,39}$`)

func (s *Server) portalSave(r *http.Request, id *Ident) (any, error) {
	var in struct {
		On    bool     `json:"enabled"`
		Code  string   `json:"code"`
		Title string   `json:"title"`
		Intro string   `json:"intro"`
		Home  string   `json:"home_url"`
		Ways  []string `json:"ways"`
		Parts []string `json:"parts"`
		New   bool     `json:"new_ok"`
		Edit  bool     `json:"edit_me"`
		Files bool     `json:"files_in"`
		Days  int      `json:"days"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.Code, in.Home = strings.ToLower(strings.TrimSpace(in.Code)), strings.TrimSpace(in.Home)
	switch {
	case !portalCode.MatchString(in.Code):
		return nil, badField("code", "Use 3 to 40 small letters, digits and hyphens.")
	case len([]rune(in.Title)) > 100 || len([]rune(in.Intro)) > 400:
		return nil, badField("intro", "The title may have 100 letters, the words below it 400.")
	case in.Home != "" && !webURL(in.Home):
		return nil, badField("home_url", "Start the address of your website with https://.")
	case in.Days < 1 || in.Days > 365:
		return nil, badField("days", "Choose between 1 and 365 days.")
	case len(in.Ways) == 0 || slices.ContainsFunc(in.Ways, func(v string) bool { return v != "email" && v != "sms" }):
		return nil, badField("ways", "Choose how customers get their code.")
	}
	slices.Sort(in.Ways)
	in.Ways = slices.Compact(in.Ways)
	parts := []string{}
	for _, x := range portalParts {
		if slices.Contains(in.Parts, x.Key) {
			parts = append(parts, x.Key)
		}
	}
	if len(parts) == 0 {
		return nil, badField("parts", "Choose what customers see.")
	}
	t, err := s.DB.Sys.Exec(r.Context(), `INSERT INTO portal_setup(company_id,enabled,code,title,intro,home_url,ways,parts,new_ok,edit_me,files_in,days) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		ON CONFLICT(company_id) DO UPDATE SET enabled=$2,code=$3,title=$4,intro=$5,home_url=$6,ways=$7,parts=$8,new_ok=$9,edit_me=$10,files_in=$11,days=$12`, id.Company, in.On, in.Code, strings.TrimSpace(in.Title), strings.TrimSpace(in.Intro), in.Home, in.Ways, parts, in.New, in.Edit, in.Files, in.Days)
	if dup(err) {
		return nil, badField("code", "Another page has this address already.")
	} else if err != nil || t.RowsAffected() == 0 {
		return nil, first2(err, notFound())
	}
	s.audit(r, id, "changed", "portal_setup", id.Company, M{"enabled": in.On, "parts": strings.Join(parts, " "), "ways": strings.Join(in.Ways, " ")})
	s.changed("portal_setup", id.Company)
	return s.portalShow(r, id)
}

// portalList are the customers with an account. What somebody may see of the contacts counts here too.
func (s *Server) portalList(r *http.Request, id *Ident) (any, error) {
	q := r.URL.Query()
	page := max(1, int(atoi(q.Get("page"))))
	out := M{}
	return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		where := "($1='' OR k.name ILIKE '%'||$1||'%' OR k.email ILIKE '%'||$1||'%' OR k.phone ILIKE '%'||$1||'%' OR k.organization ILIKE '%'||$1||'%')"
		where += map[string]string{"in": " AND x.first_at IS NOT NULL", "invited": " AND x.first_at IS NULL AND x.invited_at IS NOT NULL AND NOT x.blocked", "blocked": " AND x.blocked", "whole": " AND x.whole"}[q.Get("show")]
		find := cutRunes(strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.TrimSpace(q.Get("q"))), 100)
		if out["rows"], err = db.List(ctx, tx, "SELECT k.id,k.name,k.email,k.phone,coalesce((SELECT o.name FROM organizations o WHERE o.id=k.org_id),k.organization) AS organization,x.first_at,x.last_at,x.visits,x.blocked,x.whole,x.invited_at FROM portal_people x JOIN contacts k ON k.id=x.contact_id WHERE "+where+" ORDER BY coalesce(x.last_at,x.invited_at) DESC NULLS LAST,k.id LIMIT 50 OFFSET $2", find, (page-1)*50); err != nil {
			return
		}
		out["totals"], err = db.One(ctx, tx, "SELECT count(*) FILTER (WHERE "+where+") AS total,count(*) FILTER (WHERE x.first_at IS NOT NULL) AS people,count(*) FILTER (WHERE x.last_at>now()-interval '30 days') AS month,count(*) FILTER (WHERE x.first_at IS NULL AND x.invited_at IS NOT NULL) AS invited,count(*) FILTER (WHERE x.blocked) AS blocked,(SELECT count(*) FROM record_files WHERE source='customer' AND at>now()-interval '30 days') AS files FROM portal_people x JOIN contacts k ON k.id=x.contact_id", find)
		return
	})
}

// seenContact checks that this person may see the contact, and gives what the account needs.
func (s *Server) seenContact(r *http.Request, id *Ident) (n int64, name, email, phone string, err error) {
	if n, err = pathID(r, "contact"); err != nil {
		return
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		if tx.QueryRow(r.Context(), "SELECT name,email,phone FROM contacts WHERE id=$1", n).Scan(&name, &email, &phone) != nil {
			return notFound()
		}
		return nil
	})
	return
}

func (s *Server) portalBox(r *http.Request, id *Ident) (any, error) {
	n, _, email, phone, err := s.seenContact(r, id)
	if err != nil {
		return nil, err
	}
	p, err := s.portalOf(r.Context(), "p.company_id=$1", id.Company)
	if err != nil || !p.On {
		return M{"on": false}, nil
	}
	row, err := db.One(r.Context(), s.DB.Sys, "SELECT x.first_at,x.last_at,coalesce(x.visits,0) AS visits,coalesce(x.blocked,false) AS blocked,coalesce(x.whole,false) AS whole,x.invited_at,(SELECT name FROM users WHERE id=x.invited_by) AS invited_by,k.org_id IS NOT NULL AS has_org,(SELECT count(*) FROM contacts z WHERE z.org_id=k.org_id) AS colleagues FROM contacts k LEFT JOIN portal_people x ON x.contact_id=k.id WHERE k.id=$1", n)
	if err != nil {
		return nil, err
	}
	return M{"on": true, "account": row, "email": email != "" && slices.Contains(p.Ways, "email"), "phone": phone != "" && slices.Contains(p.Ways, "sms"), "url": s.portalAt(p), "may": id.Can(portalEdit), "invite": id.Can(portalEdit) || id.Can("contacts.edit")}, nil
}

func (s *Server) portalSet(r *http.Request, id *Ident) (any, error) {
	n, name, email, _, err := s.seenContact(r, id)
	if err != nil {
		return nil, err
	}
	var in struct{ Blocked, Whole *bool }
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if in.Whole != nil && *in.Whole {
		var org *int64
		if s.DB.Sys.QueryRow(r.Context(), "SELECT org_id FROM contacts WHERE id=$1", n).Scan(&org); org == nil {
			return nil, bad("Connect this contact to a company first. Then they can see what belongs to it.")
		}
	}
	if _, err = s.DB.Sys.Exec(r.Context(), "INSERT INTO portal_people(contact_id,company_id,blocked,whole) VALUES($1,$2,coalesce($3,false),coalesce($4,false)) ON CONFLICT(contact_id) DO UPDATE SET blocked=coalesce($3,portal_people.blocked),whole=coalesce($4,portal_people.whole)", n, id.Company, in.Blocked, in.Whole); err != nil {
		return nil, err
	}
	if in.Blocked != nil && *in.Blocked { // signed out on every device at once
		s.DB.Sys.Exec(r.Context(), "DELETE FROM portal_sessions WHERE company_id=$1 AND (way='email' AND address=lower($2) OR way='sms' AND address=(SELECT phone_norm FROM contacts WHERE id=$3) OR way='contact' AND address=$3::text)", id.Company, email, n)
	}
	s.audit(r, id, "changed", "portal_people", n, M{"name": name, "blocked": in.Blocked, "whole_company": in.Whole})
	s.changed("portal_people", id.Company)
	return s.portalBox(r, id)
}

func (s *Server) portalInvite(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	n, name, email, _, err := s.seenContact(r, id)
	if err != nil {
		return nil, err
	}
	p, err := s.portalOf(ctx, "p.company_id=$1", id.Company)
	if err != nil || !p.On {
		return nil, conflict("Customer accounts are switched off.")
	}
	addr, bads := mail.Address(email)
	if bads != nil {
		return nil, bad("This contact has no email address.")
	}
	if _, err = s.patronOf(ctx, p.Company, "email", strings.ToLower(addr)); err != nil {
		return nil, conflict("This customer is blocked from their account.")
	}
	if _, err = s.portalSend(ctx, p, "invite", "email", strings.ToLower(addr), n, ""); errors.Is(err, errWait) {
		return nil, &Err{429, "too_many", "This customer got several emails in the last hour. Wait a little.", ""}
	} else if errors.Is(err, errNoMail) {
		return nil, conflict("Your company cannot send email yet. Connect an email account.")
	} else if err != nil {
		return nil, err
	}
	if _, err = s.DB.Sys.Exec(ctx, "INSERT INTO portal_people(contact_id,company_id,invited_at,invited_by) VALUES($1,$2,now(),$3) ON CONFLICT(contact_id) DO UPDATE SET invited_at=now(),invited_by=$3", n, id.Company, null(id.User)); err != nil {
		return nil, err
	}
	s.audit(r, id, "invited", "portal_people", n, M{"name": name})
	s.changed("portal_people", id.Company)
	return s.portalBox(r, id)
}

// portalTick throws old codes and sign-ins away.
func (s *Server) portalTick(ctx context.Context) {
	for _, q := range []string{"DELETE FROM portal_keys WHERE ends_at<now()-interval '1 day'", "DELETE FROM portal_sessions WHERE ends_at<now()"} {
		if _, err := s.DB.Sys.Exec(ctx, q); err != nil {
			slog.Error("customer accounts", "err", err)
		}
	}
}

// portalPapers are the documents of this person: what they sign, and the signed files.
func (s *Server) portalPapers(ctx context.Context, p *portal, g *patron, loc *time.Location) (*portalView, error) {
	v := &portalView{Key: "papers", Name: "Documents", Empty: "There is no document for you yet."}
	rows, err := s.DB.Sys.Query(ctx, `SELECT x.code,q.title,q.status,x.status,x.does,q.in_order AND EXISTS (SELECT 1 FROM paper_people y WHERE y.paper_id=q.id AND y.n<x.n AND y.does IN ('sign','approve') AND y.status<>'done'),coalesce(q.done_at,q.sent_at,q.created_at),q.ends_on,q.ends_on<(now() AT TIME ZONE $4)::date,
		CASE WHEN x.contact_id=ANY($3) THEN '' ELSE x.name END FROM paper_people x JOIN papers q ON q.id=x.paper_id WHERE q.company_id=$1 AND NOT q.template AND x.contact_id=ANY($2) AND q.status IN ('sent','done','declined','expired') AND (x.does<>'copy' OR q.status='done') ORDER BY q.status<>'sent',coalesce(q.sent_at,q.created_at) DESC LIMIT 200`, p.Company, g.Whole, g.IDs, loc.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x portalRow
		var code, st, mine, does string
		var later bool
		var until *time.Time
		var late *bool
		if err = rows.Scan(&code, &x.Title, &st, &mine, &does, &later, &x.at, &until, &late, &x.Who); err != nil {
			return nil, err
		}
		x.Link, x.Button = "/sign/"+code, "Open"
		acts := does == "sign" || does == "approve"
		switch {
		case st == "done":
			x.State, x.Tone = "Signed by everybody", "done"
		case st == "declined":
			x.State, x.Tone = "Declined", "off"
		case !acts:
			x.State, x.Tone, x.Button = "To read", "", "Read"
		case mine == "done":
			x.State, x.Tone = "You signed, others follow", "done"
		case st == "expired" || late != nil && *late:
			x.State, x.Tone = "Ended", "off"
		case later:
			x.State, x.Tone = "Somebody else signs first", ""
		default:
			x.State, x.Tone, x.Need, x.Button = "Waits for your signature", "need", true, "Read and sign"
			if does == "approve" {
				x.State, x.Button = "Waits for your approval", "Read and approve"
			}
			if until != nil {
				x.Sub = "Open until " + until.Format("2 January 2006")
			}
		}
		v.Rows = append(v.Rows, x)
	}
	return v, rows.Err()
}
