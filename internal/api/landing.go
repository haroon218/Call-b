package api

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	std "maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Landing pages: one page for one offer, with a form of the company. Every visit and every entry is counted.

//go:embed landing.html
var landingFiles embed.FS
var landingPage = template.Must(template.ParseFS(landingFiles, "landing.html"))

type landItem struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}
type landBlock struct {
	Type   string     `json:"type"`
	Title  string     `json:"title,omitempty"`
	Text   string     `json:"text,omitempty"`
	Image  string     `json:"image,omitempty"`
	Button string     `json:"button,omitempty"`
	URL    string     `json:"url,omitempty"`
	Thanks string     `json:"thanks,omitempty"`
	Items  []landItem `json:"items,omitempty"`
}

var landSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{2,60}$`)

var landTypes = []string{"hero", "heading", "text", "image", "button", "points", "quote", "questions", "form"}

func landingResources() {
	define(&Resource{Name: "landing_pages", Module: smsMod, Label: "Landing pages", One: "landing page", Table: "landing_pages", View: "outreach.view", Edit: "outreach.edit", Search: []string{"name", "title"}, Order: "t.name", Empty: "Make a page for one offer, and send people there from an email, a text or an ad.",
		Extra:  "t.visits,t.leads,t.updated_at,EXISTS (SELECT 1 FROM landing_tests x WHERE x.page_id=t.id AND x.ended_at IS NULL) AS testing",
		Fields: []Field{f("name", "Name", "text").R().L(), f("slug", "Address", "text").R().L(), f("title", "Title", "text"), f("summary", "Summary", "text"), f("enabled", "Online", "bool").D(false).L(), f("accent", "Colour", "text"), f("form_id", "Form", "ref").To("web_forms").L(), f("blocks", "Content", "json").D([]any{})},
		Before: func(h *hook) error {
			if !h.New {
				if _, err := h.Tx.Exec(h.R.Context(), "UPDATE landing_pages SET updated_at=now() WHERE id=$1", h.Row); err != nil {
					return err
				}
			}
			if v, ok := h.Vals["slug"].(string); ok && !landSlug.MatchString(v) {
				return badField("slug", "Use 3 to 60 small letters, digits and hyphens.")
			}
			if v, ok := h.Vals["accent"].(string); ok && v != "" && !hexColor.MatchString(v) {
				return badField("accent", "Choose a colour.")
			}
			if v, ok := h.Vals["blocks"].(string); ok {
				var l []landBlock
				if json.Unmarshal([]byte(v), &l) != nil || len(l) > 40 {
					return badField("blocks", "The content is not valid.")
				}
				if err := checkBlocks(l); err != nil {
					return err
				}
				if !h.New {
					var busy bool
					h.Tx.QueryRow(h.R.Context(), "SELECT EXISTS (SELECT 1 FROM landing_tests t JOIN landing_pages p ON p.id=t.page_id WHERE p.id=$1 AND t.ended_at IS NULL AND p.blocks<>$2::jsonb)", h.Row, v).Scan(&busy)
					if busy { // the numbers would mix two pages
						return &Err{409, "conflict", "A test runs on this page. End it before you change the content.", "blocks"}
					}
				}
			}
			return nil
		}})
}

func checkBlocks(l []landBlock) error {
	for _, b := range l {
		if !slices.Contains(landTypes, b.Type) || len(b.Items) > 20 {
			return badField("blocks", "One of the parts is not valid.")
		}
		for _, u := range []string{b.Image, b.URL} {
			if u != "" && !httpAddr.MatchString(u) && !strings.HasPrefix(u, "tel:") && !strings.HasPrefix(u, "#") && !strings.HasPrefix(u, "/m/") {
				return badField("blocks", "Addresses start with https://")
			}
		}
	}
	return nil
}

func (s *Server) landingRoutes() {
	s.public("GET /lp/{slug}", s.landing)
	s.public("POST /lp/{slug}", s.landing)
	s.pageTestRoutes()
	s.handle("POST /api/landing-pages/preview", "outreach.view", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			Title  string      `json:"title"`
			Accent string      `json:"accent"`
			Form   int64       `json:"form_id"`
			Blocks []landBlock `json:"blocks"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Accent != "" && !hexColor.MatchString(in.Accent) {
			in.Accent = ""
		}
		var fields []string
		var ask string
		s.DB.Sys.QueryRow(r.Context(), "SELECT fields,ask FROM web_forms WHERE id=$1 AND company_id=$2", in.Form, id.Company).Scan(&fields, &ask)
		d, err := s.landData(r, id.Company, in.Title, "", in.Accent, in.Blocks, fields, ask)
		if err != nil {
			return nil, err
		}
		var b strings.Builder
		err = landingPage.Execute(&b, d)
		return M{"html": b.String()}, err
	})
}

type landField struct {
	Key, Label, Kind, Auto, Value string
	Must                          bool
}

// formFields says how the fields of a form look to a customer.
func (s *Server) formFields(ctx context.Context, company int64, fields []string) ([]landField, error) {
	own, err := s.customFields(ctx, s.DB.Sys, company)
	if err != nil {
		return nil, err
	}
	known := map[string]landField{"name": {Label: "Name", Auto: "name", Must: true}, "phone": {Label: "Phone", Kind: "tel", Auto: "tel"}, "email": {Label: "Email", Kind: "email", Auto: "email"}, "city": {Label: "City", Auto: "address-level2"}, "organization": {Label: "Company", Auto: "organization"}}
	list := []landField{}
	for _, k := range fields {
		x, ok := known[k]
		if !ok {
			x.Label = strings.ReplaceAll(k, "_", " ")
			for _, c := range own {
				if c.Key == k && c.Entity == "contacts" {
					x.Label, x.Kind = c.Name, map[string]string{"date": "date", "number": "number"}[c.Kind]
				}
			}
		}
		x.Key, x.Kind = k, first(x.Kind, "text")
		x.Must = x.Must || k == "phone" && !slices.Contains(fields, "email") || k == "email" && !slices.Contains(fields, "phone")
		list = append(list, x)
	}
	return list, nil
}

func (s *Server) landData(r *http.Request, company int64, title, about, accent string, blocks []landBlock, fields []string, ask string) (M, error) {
	ctx := r.Context()
	var name, tel string
	if err := s.DB.Sys.QueryRow(ctx, "SELECT name FROM companies WHERE id=$1", company).Scan(&name); err != nil {
		return nil, err
	}
	b := *s.brand(ctx, company)
	if accent != "" {
		b.Accent = accent
	}
	list, err := s.formFields(ctx, company, fields)
	if err != nil {
		return nil, err
	}
	picture := ""
	for _, x := range blocks {
		if x.Image != "" {
			picture = x.Image
			if strings.HasPrefix(picture, "/") {
				picture = s.site(company) + picture
			}
			break
		}
	}
	return M{"Title": title, "About": about, "Picture": picture, "Look": b.page(), "Company": first(b.Customer, name), "Phone": tel, "Blocks": blocks, "Fields": list, "Ask": ask}, nil
}

func (s *Server) landing(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var id, company int64
	var title, about, accent, ask, count string
	var raw []byte
	var form *string
	var fields []string
	err := s.DB.Sys.QueryRow(ctx, `SELECT p.id,p.company_id,coalesce(nullif(p.title,''),p.name),p.summary,p.accent,p.blocks,f.public_id,coalesce(ARRAY(SELECT jsonb_array_elements_text(to_jsonb(f.fields))),'{}'),coalesce(f.ask,''),coalesce((SELECT t.public_id FROM sites t WHERE t.company_id=p.company_id AND t.landing AND t.enabled LIMIT 1),'') FROM landing_pages p JOIN companies c ON c.id=p.company_id AND c.status<>'suspended' AND 'outreach'=ANY(c.modules)
		LEFT JOIN web_forms f ON f.id=p.form_id AND f.enabled WHERE p.slug=$1 AND p.enabled`, r.PathValue("slug")).Scan(&id, &company, &title, &about, &accent, &raw, &form, &fields, &ask, &count)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "This page does not exist.", 404)
		return nil
	} else if err != nil {
		return err
	}
	var test int64
	var share int
	var second []byte
	version := ""
	if s.DB.Sys.QueryRow(ctx, "SELECT id,share,blocks_b FROM landing_tests WHERE page_id=$1 AND ended_at IS NULL", id).Scan(&test, &share, &second) == nil {
		version = versionFor(test, share, s.ip(r), r.UserAgent())
		if v := r.URL.Query().Get("v"); r.Method == http.MethodPost && (v == "a" || v == "b") {
			version = v // the one that the form was on
		}
		if version == "b" {
			raw = second
		}
	}
	var blocks []landBlock
	json.Unmarshal(raw, &blocks)
	d, err := s.landData(r, company, title, about, accent, blocks, fields, ask)
	if err != nil {
		return err
	}
	from := url.Values{}
	for _, k := range []string{"utm_source", "utm_medium", "utm_campaign"} {
		if v := r.URL.Query().Get(k); v != "" {
			from.Set(k, cutRunes(v, 100))
		}
	}
	d["Count"] = count
	q := url.Values{}
	std.Copy(q, from)
	if version != "" {
		q.Set("v", version)
	}
	d["Query"] = template.URL(q.Encode())
	code := 200
	if r.Method == http.MethodPost {
		if !s.limits.ok("form:"+s.ip(r), 10, time.Minute) {
			return &Err{429, "slow_down", "Too many entries. Try again in a minute.", ""}
		}
		r.Body = http.MaxBytesReader(w, r.Body, 100<<10)
		if r.ParseForm() != nil || form == nil {
			return bad("The form could not be read.")
		}
		vals := map[string]string{}
		for k := range r.PostForm {
			vals[k] = strings.TrimSpace(r.PostForm.Get(k))
		}
		_, next, err := s.formEntry(r, *form, vals, "landing", M{"page": title, "page_id": id, "utm_source": from.Get("utm_source"), "utm_medium": from.Get("utm_medium"), "utm_campaign": from.Get("utm_campaign")})
		var no *Err
		switch {
		case errors.As(err, &no) && no.Status < 500:
			d["Bad"], code = no.Message, 422
			for i, f := range d["Fields"].([]landField) {
				d["Fields"].([]landField)[i].Value = vals[f.Key]
			}
		case err != nil:
			return err
		default:
			if vals["_website"] == "" {
				s.DB.Sys.Exec(ctx, "WITH p AS (UPDATE landing_pages SET leads=leads+1 WHERE id=$1) INSERT INTO landing_days(company_id,page_id,day,leads) SELECT $2,$1,(now() AT TIME ZONE timezone)::date,1 FROM companies WHERE id=$2 ON CONFLICT (page_id,day) DO UPDATE SET leads=landing_days.leads+1", id, company)
				if s.limits.ok("testlead:"+itoa(test)+":"+s.ip(r), 1, 24*time.Hour) { // whoever sends the form again is one person
					s.countTest(ctx, test, version, "leads")
				}
			}
			if next != "" {
				http.Redirect(w, r, next, http.StatusSeeOther)
				return nil
			}
			d["Done"] = true
		}
	} else if s.limits.ok("visit:"+s.ip(r)+":"+itoa(id), 1, 30*time.Minute) {
		s.DB.Sys.Exec(ctx, "WITH p AS (UPDATE landing_pages SET visits=visits+1 WHERE id=$1) INSERT INTO landing_days(company_id,page_id,day,visits) SELECT $2,$1,(now() AT TIME ZONE timezone)::date,1 FROM companies WHERE id=$2 ON CONFLICT (page_id,day) DO UPDATE SET visits=landing_days.visits+1", id, company)
		if !robotAgent.MatchString(r.UserAgent()) {
			s.countTest(ctx, test, version, "visits")
		}
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' https: data:; form-action 'self' https:; base-uri 'none'; frame-ancestors 'none'"+map[bool]string{true: "; script-src 'self'; connect-src 'self'"}[count != ""])
	w.WriteHeader(code)
	return landingPage.Execute(w, d)
}
