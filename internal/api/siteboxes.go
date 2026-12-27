package api

// Pop-ups, slide-ins and bars: who sees one, when, and what comes out of it.

import (
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

//go:embed sitebox.js
var boxScript string

type boxContent struct {
	Goal      string  `json:"goal"` // form, link, code, note
	Title     string  `json:"title,omitempty"`
	Text      string  `json:"text,omitempty"`
	Button    string  `json:"button,omitempty"`
	URL       string  `json:"url,omitempty"`
	No        string  `json:"no,omitempty"` // words of a link that closes it
	Code      string  `json:"code,omitempty"`
	Image     string  `json:"image,omitempty"`
	ImageAlt  string  `json:"image_alt,omitempty"`
	Picture   string  `json:"picture,omitempty"` // top, or beside the words
	DoneTitle string  `json:"done_title,omitempty"`
	DoneText  string  `json:"done_text,omitempty"`
	Look      string  `json:"look,omitempty"` // light, dark, auto
	Accent    string  `json:"accent,omitempty"`
	Font      string  `json:"font,omitempty"` // page: the letters of the website
	Left      bool    `json:"left,omitempty"`
	Countdown bool    `json:"countdown,omitempty"`
	Days      string  `json:"days,omitempty"` // words under the clock
	Hours     string  `json:"hours,omitempty"`
	Mins      string  `json:"mins,omitempty"`
	Secs      string  `json:"secs,omitempty"`
	FreeFrom  float64 `json:"free_from,omitempty"` // {{missing}} is what the cart lacks to this amount
	Reached   string  `json:"reached,omitempty"`
	Close     string  `json:"close,omitempty"` // for screen readers
	Copy      string  `json:"copy,omitempty"`
	Copied    string  `json:"copied,omitempty"`
	Coupon    int64   `json:"coupon,omitempty"` // an own code for whoever fills in the form
	Wait      string  `json:"wait,omitempty"`   // stock or price: tell them about the product of the page
}

type boxRules struct {
	After    *float64 `json:"after,omitempty"`  // seconds
	Scroll   int      `json:"scroll,omitempty"` // percent of the page
	Leaving  bool     `json:"leaving,omitempty"`
	Pages    []string `json:"pages,omitempty"`
	NotPages []string `json:"not_pages,omitempty"`
	Device   string   `json:"device,omitempty"`
	Cart     string   `json:"cart,omitempty"` // has, empty
	CartMin  float64  `json:"cart_min,omitempty"`
	Again    int      `json:"again,omitempty"`   // days; 0: once in a visit
	Product  string   `json:"product,omitempty"` // any, in, out: only on pages of a product
	Ways     []string `json:"ways,omitempty"`
	Who      string   `json:"who,omitempty"` // new, back, unknown, known, not_bought, bought
}

func (c *boxContent) check(field string) error {
	if !slices.Contains([]string{"form", "link", "code", "note", "push"}, c.Goal) {
		return badField(field, "Choose what it should bring.")
	}
	if c.Title == "" && c.Text == "" {
		return badField(field, "Write a title or a text.")
	}
	if c.Goal == "link" && (c.Button == "" || c.URL == "") {
		return badField(field, "Write the words on the button and where it leads.")
	}
	if c.Goal == "code" && c.Code == "" {
		return badField(field, "Write the code.")
	}
	if (c.Goal == "form" || c.Goal == "push") && c.Button == "" {
		return badField(field, "Write the words on the button.")
	}
	if u := c.URL; u != "" && !httpAddr.MatchString(u) && !strings.HasPrefix(u, "tel:") && !strings.HasPrefix(u, "mailto:") && (!strings.HasPrefix(u, "/") || strings.HasPrefix(u, "//")) {
		return badField(field, "The address of the button starts with https:// or, on your own website, with /")
	}
	if c.Image != "" && !strings.HasPrefix(c.Image, "https://") && !strings.HasPrefix(c.Image, "/m/") {
		return badField(field, "The address of the picture starts with https://")
	}
	if c.Accent != "" && !hexColor.MatchString(c.Accent) {
		return badField(field, "Choose a colour.")
	}
	if c.Coupon != 0 && c.Goal != "form" || c.Wait != "" && (c.Goal != "form" || c.Wait != "stock" && c.Wait != "price") {
		return badField(field, "Only a form can give an own code or tell people about a product.")
	}
	if len(c.Title) > 300 || len(c.Text) > 2000 || c.FreeFrom < 0 {
		return badField(field, "This is too long.")
	}
	return nil
}

func boxResources() {
	define(&Resource{Name: "site_boxes", Module: smsMod, Label: "Pop-ups", One: "pop-up", Table: "site_boxes", View: "outreach.view", Edit: "outreach.edit", Search: []string{"name"}, Order: "t.position,t.id DESC", Empty: "Ask for an email address, show an offer before somebody leaves, or tell how much is missing for free delivery.",
		Extra: "t.updated_at,(SELECT name FROM sites WHERE id=t.site_id) AS site,(SELECT jsonb_build_object('shown',coalesce(sum(shown),0),'clicked',coalesce(sum(clicked),0),'done',coalesce(sum(done),0),'closed',coalesce(sum(closed),0)) FROM site_box_days d WHERE d.box_id=t.id AND d.day>current_date-30) AS month",
		Fields: []Field{f("name", "Name", "text").R().L(), f("site_id", "Website", "ref").To("sites").R().L(), f("kind", "Kind", "enum").E("middle", "corner", "top", "bottom").D("middle").L(), f("enabled", "On", "bool").D(false).L(), f("form_id", "Form", "ref").To("web_forms"), f("segment_id", "Customer group", "ref").To("segments"),
			f("content", "Content", "json").D(M{}), f("other", "Second version", "json").N(), f("rules", "When and for whom", "json").D(M{}), f("starts_at", "From", "ts"), f("ends_at", "Until", "ts"), f("position", "Order", "int").D(0)},
		Before: func(h *hook) error {
			ctx := h.R.Context()
			if !h.New {
				if _, err := h.Tx.Exec(ctx, "UPDATE site_boxes SET updated_at=now() WHERE id=$1", h.Row); err != nil {
					return err
				}
			}
			goals := []string{}
			for _, k := range []string{"content", "other"} {
				if v, ok := h.Vals[k].(string); ok && v != "null" && v != "" {
					var c boxContent
					if json.Unmarshal([]byte(v), &c) != nil {
						return badField(k, "The content is not valid.")
					}
					if err := c.check(k); err != nil {
						return err
					}
					if c.Coupon != 0 {
						var ok bool
						if h.Tx.QueryRow(ctx, "SELECT true FROM coupons WHERE id=$1", c.Coupon).Scan(&ok) != nil {
							return badField(k, "This coupon does not exist any more.")
						}
					}
					b, _ := json.Marshal(c)
					h.Vals[k] = string(b)
					goals = append(goals, c.Goal)
				} else if ok && k == "other" {
					h.Vals[k] = nil
				}
			}
			if v, ok := h.Vals["rules"].(string); ok {
				var r boxRules
				if json.Unmarshal([]byte(v), &r) != nil || r.Scroll < 0 || r.Scroll > 100 || r.Again < 0 || r.Again > 365 || r.CartMin < 0 || r.After != nil && (*r.After < 0 || *r.After > 3600) || len(r.Pages)+len(r.NotPages) > 50 ||
					!slices.Contains([]string{"", "phone", "computer"}, r.Device) || !slices.Contains([]string{"", "has", "empty"}, r.Cart) || !slices.Contains([]string{"", "any", "in", "out"}, r.Product) || !slices.Contains([]string{"", "new", "back", "unknown", "known", "bought", "not_bought"}, r.Who) || slices.ContainsFunc(r.Ways, func(w string) bool { return !slices.Contains(siteWays, w) }) {
					return badField("rules", "One of the rules is not valid.")
				}
				b, _ := json.Marshal(r)
				h.Vals["rules"] = string(b)
			}
			if v, ok := h.Vals["form_id"]; slices.Contains(goals, "form") && (h.New || ok) && v == nil {
				return badField("form_id", "Choose a form.")
			}
			return nil
		},
		Done: func(h *hook) error {
			h.S.boxCache.Clear()
			return nil
		}})
}

type siteBox struct {
	ID      int64       `json:"id"`
	Kind    string      `json:"kind"`
	Content boxContent  `json:"content"`
	Other   *boxContent `json:"other,omitempty"`
	Rules   boxRules    `json:"rules"`
	Ends    *time.Time  `json:"ends,omitempty"`
	Fields  []M         `json:"fields,omitempty"`
	Ask     string      `json:"ask,omitempty"`
	Accent  string      `json:"accent"`
	Light   string      `json:"light"`
	Cur     string      `json:"currency"`
	form    *int64
	group   *int64
	starts  *time.Time
}

type boxList struct {
	at time.Time
	l  []siteBox
}

// dress adds what a box needs to be shown: the fields of its form and the colours of the company.
func (s *Server) dress(r *http.Request, company int64, b *siteBox) error {
	k := s.brand(r.Context(), company)
	b.Accent, b.Light = k.onLight(), k.onDark()
	for _, c := range []*boxContent{&b.Content, b.Other} {
		if c != nil && strings.HasPrefix(c.Image, "/m/") {
			c.Image = s.site(company) + c.Image
		}
	}
	if b.form == nil {
		return nil
	}
	var names []string
	if err := s.DB.Sys.QueryRow(r.Context(), "SELECT fields,ask FROM web_forms WHERE id=$1 AND company_id=$2", *b.form, company).Scan(&names, &b.Ask); db.NotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	if len(names) == 0 {
		names = []string{"name", "phone", "email"}
	}
	l, err := s.formFields(r.Context(), company, names)
	for _, f := range l {
		b.Fields = append(b.Fields, M{"name": f.Key, "label": f.Label, "type": f.Kind, "auto": f.Auto, "need": f.Must})
	}
	return err
}

func (s *Server) boxesOf(r *http.Request, x *site) ([]siteBox, error) {
	if v, ok := s.boxCache.Load(x.ID); ok && time.Since(v.(boxList).at) < 20*time.Second {
		return v.(boxList).l, nil
	}
	rows, err := s.DB.Sys.Query(r.Context(), "SELECT id,kind,content,other,rules,starts_at,ends_at,form_id,segment_id FROM site_boxes WHERE site_id=$1 AND enabled AND (ends_at IS NULL OR ends_at>now()) ORDER BY position,id LIMIT 30", x.ID)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (b siteBox, err error) {
		err = r.Scan(&b.ID, &b.Kind, &b.Content, &b.Other, &b.Rules, &b.starts, &b.Ends, &b.form, &b.group)
		b.Cur = x.Currency
		return
	})
	if err != nil {
		return nil, err
	}
	for i := range l {
		if err := s.dress(r, x.Company, &l[i]); err != nil {
			return nil, err
		}
	}
	s.boxCache.Store(x.ID, boxList{time.Now(), l})
	return l, nil
}

// boxesFor picks the boxes this visitor may see. What only the browser knows, such as the cart and the page, it checks itself.
func (s *Server) boxesFor(r *http.Request, x *site, key, way string) ([]siteBox, error) {
	all, err := s.boxesOf(r, x)
	if err != nil || len(all) == 0 {
		return nil, err
	}
	ctx, now, visits, bought := r.Context(), time.Now(), 1, false
	var contact *int64
	if visitorKey.MatchString(key) {
		err := s.DB.Sys.QueryRow(ctx, `SELECT v.contact_id,v.visits,EXISTS (SELECT 1 FROM site_sales o WHERE o.visitor_id=v.id) OR v.contact_id IS NOT NULL AND EXISTS (SELECT 1 FROM `+salesSQL+` o WHERE o.contact_id=v.contact_id AND o.company_id=v.company_id),
			coalesce((SELECT way FROM visits t WHERE t.visitor_id=v.id ORDER BY id DESC LIMIT 1),$3) FROM visitors v WHERE v.site_id=$1 AND v.key=$2`, x.ID, key, way).Scan(&contact, &visits, &bought, &way)
		if err != nil && !db.NotFound(err) {
			return nil, err
		}
	}
	out := []siteBox{}
	for _, b := range all {
		who := map[string]bool{"": true, "new": visits <= 1, "back": visits > 1, "unknown": contact == nil, "known": contact != nil, "bought": bought, "not_bought": !bought}[b.Rules.Who]
		if !who || b.starts != nil && now.Before(*b.starts) || b.Ends != nil && now.After(*b.Ends) || len(b.Rules.Ways) > 0 && !slices.Contains(b.Rules.Ways, way) {
			continue
		}
		if b.group != nil {
			if contact == nil {
				continue
			}
			var in bool
			err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
				g, err := readSegment(ctx, tx, *b.group)
				if err != nil {
					return err
				}
				where, args, err := segmentWhere(g.Match, g.Rules, 2)
				if err != nil {
					return err
				}
				return tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM contacts k WHERE k.id=$1 AND ("+where+"))", append([]any{*contact}, args...)...).Scan(&in)
			})
			if err != nil {
				return nil, err
			}
			if !in {
				continue
			}
		}
		b.Rules.Who, b.Rules.Ways = "", nil // nobody else needs to know why
		out = append(out, b)
	}
	return out, nil
}

// boxHear counts what happens with a box, and takes what somebody wrote into it.
func (s *Server) boxHear(w http.ResponseWriter, r *http.Request) error {
	ctx, h := r.Context(), w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Cache-Control", "no-store")
	x, err := s.siteOf(ctx, r.PathValue("public"))
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound()
	} else if err != nil {
		return err
	}
	var in struct {
		Box     int64             `json:"box"`
		Version int               `json:"n"`
		Key     string            `json:"v"`
		Act     string            `json:"a"`
		Page    string            `json:"p"`
		Product string            `json:"r"`
		Values  map[string]string `json:"f"`
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil || json.Unmarshal(raw, &in) != nil || !slices.Contains([]string{"shown", "clicked", "closed", "done"}, in.Act) {
		return bad("This could not be read.")
	}
	from, _ := url.Parse(r.Header.Get("Origin"))
	ours, _ := url.Parse(s.site(x.Company))
	if from == nil || !x.owns(from.Host) && !(x.Landing && from.Host == ours.Host) {
		return &Err{403, "wrong_site", "This address is not on the list of the website.", ""}
	}
	if ip := s.ip(r); robotAgent.MatchString(r.UserAgent()) || slices.Contains(x.SkipIPs, ip) || !s.limits.ok("box:"+ip, 60, time.Minute) {
		if in.Act == "done" {
			return &Err{429, "slow_down", "Too many entries. Try again in a minute.", ""}
		}
		w.WriteHeader(204)
		return nil
	}
	l, err := s.boxesOf(r, x)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(l, func(b siteBox) bool { return b.ID == in.Box })
	if i < 0 {
		return notFound()
	}
	b, out := l[i], M{}
	c := &b.Content
	if in.Version = 1 + map[bool]int{true: 1}[in.Version == 2 && b.Other != nil]; in.Version == 2 {
		c = b.Other
	}
	if in.Act == "done" {
		if c.Goal != "form" || b.form == nil {
			return bad("This pop-up has no form.")
		}
		if !s.limits.ok("form:"+s.ip(r), 10, time.Minute) {
			return &Err{429, "slow_down", "Too many entries. Try again in a minute.", ""}
		}
		var form, name string
		if err := s.DB.Sys.QueryRow(ctx, "SELECT f.public_id,b.name FROM web_forms f JOIN site_boxes b ON b.id=$3 WHERE f.id=$1 AND f.company_id=$2", *b.form, x.Company, b.ID).Scan(&form, &name); err != nil {
			return bad("This form does not exist any more.")
		}
		if in.Values == nil {
			in.Values = map[string]string{}
		}
		for _, f := range b.Fields {
			if k := f["name"].(string); f["need"] == true && strings.TrimSpace(in.Values[k]) == "" {
				return badField(k, f["label"].(string)+" is missing.")
			}
		}
		if visitorKey.MatchString(in.Key) {
			in.Values["_visitor"] = x.Public + "." + in.Key
		}
		who, next, err := s.formEntry(r, form, in.Values, "website", M{"popup": name, "popup_id": b.ID, "page": cutRunes(clean(in.Page), 300)})
		if err != nil {
			return err
		}
		if in.Values["_website"] != "" {
			writeJSON(w, 200, out)
			return nil
		}
		if next != "" {
			out["next"] = next
		}
		if c.Wait != "" && who != 0 {
			var item *int64
			if err := s.DB.Tenant(ctx, x.Company, func(tx pgx.Tx) (err error) {
				item, _, err = itemOf(ctx, tx, x.Company, x.Domains, cutRunes(clean(in.Product), 200), cutRunes(clean(in.Page), 300))
				return
			}); err == nil && item != nil {
				err = s.waitFor(ctx, x.Company, who, *item, c.Wait, "pop-up")
			}
			if err != nil {
				slog.Error("pop-up", "id", b.ID, "err", err)
			}
		}
		if c.Coupon != 0 && who != 0 {
			g, err := s.giveCode(ctx, x.Company, c.Coupon, who, "pop-up")
			switch {
			case err == nil:
				out["code"], out["until"] = g.Code, s.dayWords(ctx, x.Company, g.Until)
			case errors.Is(err, errUsedCode):
				out["code"] = "" // the words afterwards are enough
			default: // the entry counts all the same
				slog.Error("pop-up", "id", b.ID, "err", err)
				s.Hub.ToPerm(x.Company, "outreach.edit", "notice", M{"text": "A pop-up could not give a code: " + err.Error() + ".", "link": "/coupons/" + itoa(c.Coupon), "kind": "error"})
			}
		}
	}
	col := in.Act // one of four fixed words
	if _, err := s.DB.Sys.Exec(ctx, "INSERT INTO site_box_days(company_id,box_id,day,version,"+col+") SELECT $1,$2,(now() AT TIME ZONE timezone)::date,$3,1 FROM companies WHERE id=$1 ON CONFLICT (box_id,day,version) DO UPDATE SET "+col+"=site_box_days."+col+"+1", x.Company, b.ID, in.Version); err != nil {
		return err
	}
	if (in.Act == "done" || in.Act == "clicked") && visitorKey.MatchString(in.Key) {
		s.DB.Sys.Exec(ctx, "INSERT INTO site_box_people(company_id,box_id,visitor_id,version) SELECT $1,$2,id,$4 FROM visitors WHERE site_id=$5 AND key=$3 ON CONFLICT DO NOTHING", x.Company, b.ID, in.Key, in.Version, x.ID)
	}
	if len(out) == 0 && in.Act != "done" {
		w.WriteHeader(204)
		return nil
	}
	writeJSON(w, 200, out)
	return nil
}

// boxFile is the script that draws boxes, and the empty page in which the panel shows how one looks.
func (s *Server) boxFile(w http.ResponseWriter, name string) error {
	h := w.Header()
	h.Set("Cache-Control", "public, max-age=300")
	if name != "preview" {
		h.Set("Content-Type", "text/javascript; charset=utf-8")
		h.Set("Cross-Origin-Resource-Policy", "cross-origin")
		_, err := io.WriteString(w, map[bool]string{true: boxScript, false: reviewScript}[name == "box.js"])
		return err
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; img-src 'self' https:; base-uri 'none'; frame-ancestors 'self'")
	_, err := io.WriteString(w, `<!doctype html><html lang="en" data-preview="1"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>Preview</title><style>body{margin:0;background:#f4f6fa}main{max-width:900px;margin:auto;padding:28px 24px;display:grid;gap:18px}i{display:block;border-radius:8px;background:#dfe5ef}</style><main aria-hidden="true"><i style="height:26px;width:34%"></i><i style="height:210px"></i><i style="height:14px;width:92%"></i><i style="height:14px;width:84%"></i><i style="height:14px;width:60%"></i><i style="height:180px"></i></main><script src="/w/box.js"></script></html>`)
	return err
}

func (s *Server) boxRoutes() {
	h := s.handle
	const see, edit = "outreach.view", "outreach.edit"
	h("POST /api/site-boxes/preview", see, func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			siteBox
			Form *int64 `json:"form_id"`
			Site int64  `json:"site_id"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		b := in.siteBox
		b.form = in.Form
		s.DB.Sys.QueryRow(r.Context(), "SELECT currency FROM sites WHERE id=$1 AND company_id=$2", in.Site, id.Company).Scan(&b.Cur)
		return b, s.dress(r, id.Company, &b)
	})
	h("GET /api/site-boxes/{id}/results", see, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		days, _ := strconv.Atoi(r.URL.Query().Get("days"))
		if days < 1 || days > 366 {
			days = 30
		}
		out := M{"days": days}
		return out, s.tenant(r, id, func(tx pgx.Tx) error {
			var err error
			if out["versions"], err = db.List(r.Context(), tx, `SELECT v.n AS version,coalesce(sum(d.shown),0)::int AS shown,coalesce(sum(d.clicked),0)::int AS clicked,coalesce(sum(d.done),0)::int AS done,coalesce(sum(d.closed),0)::int AS closed,
				(SELECT count(*) FROM site_box_people p JOIN site_sales o ON o.visitor_id=p.visitor_id AND o.at BETWEEN p.at AND p.at+interval '30 days' WHERE p.box_id=$1 AND p.version=v.n AND p.at>now()-make_interval(days=>$2))::int AS orders,
				(SELECT coalesce(sum(o.amount),0) FROM site_box_people p JOIN site_sales o ON o.visitor_id=p.visitor_id AND o.at BETWEEN p.at AND p.at+interval '30 days' WHERE p.box_id=$1 AND p.version=v.n AND p.at>now()-make_interval(days=>$2))::float8 AS amount
				FROM (VALUES (1),(2)) v(n) LEFT JOIN site_box_days d ON d.box_id=$1 AND d.version=v.n AND d.day>current_date-$2::int GROUP BY v.n ORDER BY v.n`, n, days); err != nil {
				return err
			}
			out["series"], err = db.List(r.Context(), tx, "SELECT day::text AS t,sum(shown)::int AS shown,sum(clicked+done)::int AS good FROM site_box_days WHERE box_id=$1 AND day>current_date-$2::int GROUP BY 1 ORDER BY 1", n, days)
			return err
		})
	})
}
