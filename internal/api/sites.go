package api

// Websites: a small script tells which pages, products and carts somebody looks at, where they came from, and who they are once they say so.

import (
	"context"
	"crypto/hmac"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

//go:embed site.js
var siteScript string

var siteHost = regexp.MustCompile(`^(\*\.)?([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]*[a-z0-9])?(:\d{1,5})?$`)

func siteResources() {
	boxResources()
	couponResources()
	pointResources()
	const see, edit = "outreach.view", "outreach.edit"
	define(&Resource{Name: "sites", Module: smsMod, Label: "Websites", One: "website", Table: "sites", View: see, Edit: edit, Search: []string{"name"}, Order: "t.name", Empty: "Put a small script on your website, and see who visits, what they look at and what stays in the cart.",
		Extra: "t.public_id,t.last_event_at,t.secret_enc<>'' AS secret_set,(SELECT count(*) FROM visits v WHERE v.site_id=t.id AND v.started_at>now()-interval '7 days') AS visits_7d",
		Fields: []Field{f("name", "Name", "text").R().L(), f("domains", "Web address", "tags").R().L().H("For example shop.example.com. A *. in front covers all names below it."), f("currency", "Currency", "text"), f("enabled", "On", "bool").D(true).L(), f("landing", "Count the landing pages here too", "bool").D(false),
			f("ask", "Ask visitors first", "bool").D(false).L(), f("ask_text", "Question", "long").When("ask=true"), f("ask_yes", "Button for yes", "text").When("ask=true"), f("ask_no", "Button for no", "text").When("ask=true"), f("ask_link", "Page about privacy", "text").When("ask=true"), f("respect", "Follow “do not track”", "bool").D(true),
			f("carts", "Remember carts", "bool").D(true), f("cart_minutes", "A cart is left after (minutes)", "int").D(60).B(10, 10080).When("carts=true"), f("make_contacts", "Make a contact from what the page says", "bool").D(true), f("only_signed", "Only believe signed names", "bool").D(false),
			f("skip_ips", "Do not count these internet addresses", "tags"), f("keep_days", "Keep visits for (days)", "int").D(365).B(7, 1095)},
		Before: func(h *hook) error {
			for _, k := range []string{"domains", "skip_ips"} {
				raw, ok := h.Vals[k].(string)
				if !ok {
					continue
				}
				var l []string
				json.Unmarshal([]byte(raw), &l)
				for i, v := range l {
					v = strings.ToLower(strings.TrimSpace(v))
					if k == "domains" {
						v = strings.TrimPrefix(strings.TrimPrefix(v, "https://"), "http://")
						v, _, _ = strings.Cut(v, "/")
						if !siteHost.MatchString(v) || !strings.Contains(v, ".") && !strings.HasPrefix(v, "localhost") {
							return badField(k, "“"+l[i]+"” is not a web address.")
						}
					} else if net.ParseIP(v) == nil {
						return badField(k, "“"+l[i]+"” is not an internet address.")
					}
					l[i] = v
				}
				if k == "domains" && len(l) == 0 {
					return badField(k, "Write the address of the website.")
				}
				b, _ := json.Marshal(l)
				h.Vals[k] = string(b)
			}
			if c, ok := h.Vals["currency"].(string); ok {
				if h.Vals["currency"] = strings.ToUpper(c); c != "" && !regexp.MustCompile(`^[A-Za-z]{3}$`).MatchString(c) {
					return badField("currency", "Use the three letters, for example PKR.")
				}
			}
			if h.str("landing") == "true" { // only one website counts them
				if _, err := h.Tx.Exec(h.R.Context(), "UPDATE sites SET landing=false WHERE landing AND id<>$1", h.Row); err != nil {
					return err
				}
			}
			return httpURL("ask_link", h.str("ask_link"))
		},
		Done: func(h *hook) error { h.S.siteCache.Clear(); return nil }})
	define(&Resource{Name: "visitors", Module: smsMod, Label: "Visitors", One: "visitor", Table: "visitors", View: see, Edit: edit, NoCreate: true, NoDelete: true, Search: []string{"source", "campaign", "landing"}, Order: "t.last_at DESC", Empty: "Nobody visited yet. Put the script on your website first.",
		Extra: "(SELECT path FROM site_events e WHERE e.visitor_id=t.id AND e.kind='page' ORDER BY id DESC LIMIT 1) AS page,(SELECT c.total::float8 FROM carts c WHERE c.visitor_id=t.id AND c.status IN ('open','left') AND c.pieces>0) AS cart,(SELECT coalesce(sum(o.amount),0)::float8 FROM site_sales o WHERE o.visitor_id=t.id) AS bought",
		Fields: []Field{f("contact_id", "Contact", "ref").To("contacts").RO().L(), f("last_at", "Last here", "ts").RO().L(), f("visits", "Visits", "int").RO().L(), f("pages", "Pages", "int").RO().L(), f("way", "First came from", "enum").E(siteWays...).RO().L(), f("source", "Source", "text").RO().L(), f("campaign", "Campaign", "text").RO().L(),
			f("landing", "First page", "text").RO(), f("device", "Device", "enum").E("phone", "tablet", "computer").RO().L(), f("browser", "Browser", "text").RO(), f("lang", "Language", "text").RO(), f("site_id", "Website", "ref").To("sites").RO(), f("known_at", "Known since", "ts").RO(), f("first_at", "First here", "ts").RO()}})
	define(&Resource{Name: "carts", Module: smsMod, Label: "Carts", One: "cart", Table: "carts", View: see, Edit: edit, NoCreate: true, NoDelete: true, Order: "t.updated_at DESC", Empty: "Carts of your website appear here.",
		Extra:  "t.items,t.url,t.left_at,t.told_at,t.ordered_at,t.back,(SELECT v.key FROM visitors v WHERE v.id=t.visitor_id) IS NOT NULL AS seen",
		Fields: []Field{f("contact_id", "Contact", "ref").To("contacts").RO().L(), f("status", "State", "enum").E("open", "left", "ordered", "empty").RO().L(), f("total", "Amount", "num").RO().L(), f("currency", "Currency", "text").RO().L(), f("pieces", "Pieces", "int").RO().L(), f("checkout", "Reached the checkout", "bool").RO().L(), f("updated_at", "Last change", "ts").RO().L(), f("site_id", "Website", "ref").To("sites").RO(), f("visitor_id", "Visitor", "int").RO(), f("created_at", "Started", "ts").RO()}})
}

var siteWays = []string{"direct", "search", "ads", "social", "email", "sms", "push", "whatsapp", "ai", "link", "campaign"}

type site struct {
	ID, Company                                        int64
	Name, Public, Secret, Currency                     string
	AskText, AskYes, AskNo, AskLink, PushFile          string
	Domains, SkipIPs                                   []string
	Landing, Ask, Respect, Carts, MakeContacts, Signed bool
	Days                                               int
	at                                                 time.Time
}

// siteOf reads a website by its public number. It is asked for on every page view, so it is kept for a moment.
func (s *Server) siteOf(ctx context.Context, public string) (*site, error) {
	if v, ok := s.siteCache.Load(public); ok && time.Since(v.(*site).at) < 20*time.Second {
		return v.(*site), nil
	}
	x := &site{Public: public, at: time.Now()}
	var enc string
	err := s.DB.Sys.QueryRow(ctx, `SELECT t.id,t.company_id,t.name,t.secret_enc,coalesce(nullif(t.currency,''),c.settings->>'currency','USD'),t.ask_text,t.ask_yes,t.ask_no,t.ask_link,t.push_file,t.domains,t.skip_ips,t.landing,t.ask,t.respect,t.carts,t.make_contacts,t.only_signed,t.keep_days
		FROM sites t JOIN companies c ON c.id=t.company_id AND c.status<>'suspended' AND 'outreach'=ANY(c.modules) WHERE t.public_id=$1 AND t.enabled`, public).
		Scan(&x.ID, &x.Company, &x.Name, &enc, &x.Currency, &x.AskText, &x.AskYes, &x.AskNo, &x.AskLink, &x.PushFile, &x.Domains, &x.SkipIPs, &x.Landing, &x.Ask, &x.Respect, &x.Carts, &x.MakeContacts, &x.Signed, &x.Days)
	if err != nil {
		return nil, err
	}
	if enc != "" {
		if x.Secret, err = s.Box.Open(enc); err != nil {
			return nil, err
		}
	}
	s.siteCache.Store(public, x)
	return x, nil
}

// owns says whether an address belongs to the website.
func (x *site) owns(host string) bool {
	host = strings.ToLower(host)
	name, _, _ := strings.Cut(host, ":")
	for _, d := range x.Domains {
		if rest, all := strings.CutPrefix(d, "*."); d == host || d == name || "www."+d == name || all && (name == rest || strings.HasSuffix(name, "."+rest)) {
			return true
		}
	}
	return false
}

func (s *Server) siteRoutes() {
	s.public("GET /w/{file}", s.siteFile)
	s.public("POST /w/{public}/e", s.siteHear)
	s.public("POST /w/{public}/b", s.boxHear)
	s.boxRoutes()
	s.couponRoutes()
	s.pointRoutes()
	h := s.handle
	const see, edit = "outreach.view", "outreach.edit"
	h("POST /api/sites/{id}/secret", edit, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		key := secure.Token(24)
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			t, err := tx.Exec(r.Context(), "UPDATE sites SET secret_enc=$2 WHERE id=$1", n, s.Box.Seal(key))
			if err == nil && t.RowsAffected() == 0 {
				err = notFound()
			}
			return err
		})
		s.siteCache.Clear()
		return M{"secret": key}, err
	})
	h("GET /api/site-live", see, func(r *http.Request, id *Ident) (any, error) {
		return db1(r.Context(), s, `SELECT (SELECT count(*) FROM visitors WHERE company_id=$1 AND last_at>now()-interval '5 minutes') AS now,
			(SELECT count(*) FROM visits WHERE company_id=$1 AND started_at>now()-interval '24 hours') AS day,(SELECT count(*) FROM visitors WHERE company_id=$1 AND known_at IS NOT NULL) AS known,(SELECT count(*) FROM visitors WHERE company_id=$1) AS people,
			coalesce((SELECT jsonb_agg(p) FROM (SELECT e.path,count(DISTINCT e.visitor_id) AS n FROM site_events e WHERE e.company_id=$1 AND e.kind='page' AND e.at>now()-interval '5 minutes' GROUP BY 1 ORDER BY 2 DESC,1 LIMIT 5) p),'[]') AS pages`, id.Company)
	})
	h("GET /api/visitors/{id}", see, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.visitorShown(r, id, "v.id=$1", n)
	})
	h("GET /api/contacts/{id}/website", "contacts.view|outreach.view|inbox.view", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.visitorShown(r, id, "v.contact_id=$1", n)
	})
	s.v1("GET /v1/carts", "contacts", func(r *http.Request, k *apiKey) (any, error) {
		return s.v1List(r, k, "carts", "SELECT id,contact_id,status,total::float8,currency,pieces,items,url,updated_at,left_at,ordered_at FROM carts WHERE status<>'empty' ORDER BY id DESC")
	})
}

// visitorShown is what one person did on the websites, visit by visit.
func (s *Server) visitorShown(r *http.Request, id *Ident, where string, n int64) (any, error) {
	ctx, out := r.Context(), M{}
	return out, s.tenant(r, id, func(tx pgx.Tx) error {
		one, err := db.List(ctx, tx, "SELECT v.id,v.contact_id,v.first_at,v.last_at,v.visits,v.pages,v.way,v.source,v.campaign,v.landing,v.device,v.browser,v.lang,v.known_at,v.known_by,(SELECT name FROM sites WHERE id=v.site_id) AS site,(SELECT name FROM contacts WHERE id=v.contact_id) AS name FROM visitors v WHERE "+where+" ORDER BY v.first_at LIMIT 20", n)
		if err != nil {
			return err
		}
		out["visitors"] = one
		if out["visits"], err = db.List(ctx, tx, `SELECT t.id,t.started_at,t.pages,t.seconds,t.way,t.source,t.medium,t.campaign,t.term,t.device,(SELECT name FROM outreach WHERE id=t.outreach_id) AS sent,
			(SELECT jsonb_agg(e ORDER BY e.id) FROM (SELECT id,at,kind,name,path,amount::float8,currency,data->>'img' AS image FROM site_events WHERE visit_id=t.id ORDER BY id LIMIT 80) e) AS events
			FROM visits t JOIN visitors v ON v.id=t.visitor_id WHERE `+where+" ORDER BY t.id DESC LIMIT 15", n); err != nil {
			return err
		}
		if out["carts"], err = db.List(ctx, tx, "SELECT c.id,c.status,c.items,c.total::float8,c.currency,c.updated_at,c.checkout,c.url FROM carts c JOIN visitors v ON v.id=c.visitor_id WHERE "+where+" AND c.pieces>0 ORDER BY c.updated_at DESC LIMIT 5", n); err != nil {
			return err
		}
		if out["push"], err = db.List(ctx, tx, "SELECT p.id,p.browser,p.device,p.status,p.created_at,p.last_at FROM push_people p JOIN visitors v ON "+map[bool]string{true: "p.contact_id=v.contact_id", false: "p.visitor_id=v.id"}[strings.Contains(where, "contact_id")]+" WHERE "+where+" AND p.user_id IS NULL GROUP BY p.id ORDER BY p.last_at DESC LIMIT 10", n); err != nil {
			return err
		}
		out["sales"], err = db.List(ctx, tx, "SELECT o.number,o.amount::float8,o.currency,o.at FROM site_sales o JOIN visitors v ON v.id=o.visitor_id WHERE "+where+" ORDER BY o.at DESC LIMIT 10", n)
		return err
	})
}

// siteFile is the script of one website with its settings inside.
func (s *Server) siteFile(w http.ResponseWriter, r *http.Request) error {
	if f := r.PathValue("file"); f == "box.js" || f == "reviews.js" || f == "preview" {
		return s.boxFile(w, f)
	}
	public, ok := strings.CutSuffix(r.PathValue("file"), ".js")
	x, err := s.siteOf(r.Context(), public)
	h := w.Header()
	h.Set("Content-Type", "text/javascript; charset=utf-8")
	h.Set("Cache-Control", "public, max-age=300")
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	h.Set("Access-Control-Allow-Origin", "*")
	if !ok || errors.Is(err, pgx.ErrNoRows) {
		fmt.Fprint(w, "/* This website is switched off. */")
		return nil
	} else if err != nil {
		return err
	}
	b := s.brand(r.Context(), x.Company)
	accent := b.onLight()
	u, err := s.pushOf(r.Context(), x.Company)
	if err != nil {
		return err
	}
	c := M{"id": x.Public, "url": s.Cfg.PublicURL + "/w/" + x.Public, "origin": s.Cfg.PublicURL, "days": x.Days, "ask": x.Ask, "respect": x.Respect, "carts": x.Carts, "text": first(x.AskText, "May we remember your visit, to show you what fits and to remind you of your cart?"), "yes": first(x.AskYes, "Yes"), "no": first(x.AskNo, "No"), "more": x.AskLink, "moreText": "More about it", "push": M{"url": s.site(x.Company) + "/push/" + x.Public, "key": u.Public, "file": x.PushFile},
		"accent": accent, "on": "#ffffff", "offText": "This browser is not counted any more.", "onText": "This browser is counted again."}
	j, _ := json.Marshal(c)
	_, err = io.WriteString(w, strings.Replace(siteScript, "__CONFIG__", string(j), 1))
	return err
}

type heard struct {
	Key   string            `json:"v"`
	URL   string            `json:"u"`
	Marks map[string]string `json:"q"`
	From  string            `json:"r"`
	Width int               `json:"w"`
	Lang  string            `json:"l"`
	Secs  int               `json:"s"`
	Code  string            `json:"c"` // of the campaign link that brought them
	Who   *struct {
		Email     string `json:"email"`
		Phone     string `json:"phone"`
		Name      string `json:"name"`
		City      string `json:"city"`
		Signature string `json:"signature"`
		Offers    string `json:"offers"` // the words next to a ticked box
	} `json:"who"`
	Events []siteEvent `json:"e"`
}

type siteEvent struct {
	Kind  string          `json:"k"`
	Name  string          `json:"n"`
	Path  string          `json:"p"`
	Ref   string          `json:"id"`
	Price *float64        `json:"price"`
	Cur   string          `json:"cur"`
	Img   string          `json:"img"`
	Stock *bool           `json:"stock"`
	Items []siteItem      `json:"items"`
	Total *float64        `json:"total"`
	URL   string          `json:"url"`
	Data  json.RawMessage `json:"d"`
	Codes []string        `json:"codes"`
}

type siteItem struct {
	ID      string   `json:"id"`
	Variant string   `json:"variant,omitempty"`
	Name    string   `json:"name"`
	Qty     float64  `json:"qty"`
	Price   *float64 `json:"price,omitempty"`
	URL     string   `json:"url,omitempty"`
	Img     string   `json:"img,omitempty"`
	Item    int64    `json:"item_id,omitempty"`
}

var (
	visitorKey = regexp.MustCompile(`^[a-f0-9]{16,40}$`)
	robotAgent = regexp.MustCompile(`(?i)bot\b|crawl|spider|slurp|facebookexternalhit|lighthouse|pingdom|preview|python|curl/|^$`)
	anyLink    = regexp.MustCompile(`(?i)(https?://|www\.)\S*`)
)

func (s *Server) siteHear(w http.ResponseWriter, r *http.Request) error {
	ctx, h := r.Context(), w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Cache-Control", "no-store")
	x, err := s.siteOf(ctx, r.PathValue("public"))
	if errors.Is(err, pgx.ErrNoRows) {
		w.WriteHeader(204)
		return nil
	} else if err != nil {
		return err
	}
	var in heard
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil || json.Unmarshal(raw, &in) != nil || len(in.Events) > 40 {
		return bad("This could not be read.")
	}
	u, err := url.Parse(in.URL)
	from, _ := url.Parse(r.Header.Get("Origin"))
	ours, _ := url.Parse(s.site(x.Company))
	if err != nil || from == nil || !x.owns(u.Host) && !(x.Landing && u.Host == ours.Host) || !x.owns(from.Host) && !(x.Landing && from.Host == ours.Host) {
		return &Err{403, "wrong_site", "This address is not on the list of the website.", ""}
	}
	ip := s.ip(r)
	if robotAgent.MatchString(r.UserAgent()) || slices.Contains(x.SkipIPs, ip) || !s.limits.ok("site:"+ip, 300, time.Minute) {
		w.WriteHeader(204)
		return nil
	}
	known := visitorKey.MatchString(in.Key)
	s.DB.Sys.Exec(ctx, "UPDATE sites SET last_event_at=now() WHERE id=$1 AND (last_event_at IS NULL OR last_event_at<now()-interval '20 seconds')", x.ID)
	for _, e := range in.Events {
		if e.Kind == "page" {
			s.DB.Sys.Exec(ctx, "INSERT INTO site_days(company_id,site_id,day,path,views,unknown) SELECT $1,$2,(now() AT TIME ZONE timezone)::date,$3,1,$4 FROM companies WHERE id=$1 ON CONFLICT (site_id,day,path) DO UPDATE SET views=site_days.views+1,unknown=site_days.unknown+$4", x.Company, x.ID, cutRunes(first(clean(e.Path), "/"), 300), map[bool]int{false: 1}[known])
		}
	}
	out := M{}
	if known {
		if out, err = s.siteWrite(r, x, &in, u); err != nil {
			return err
		}
	}
	if slices.ContainsFunc(in.Events, func(e siteEvent) bool { return e.Kind == "page" }) && out["other"] == nil {
		l, err := s.boxesFor(r, x, in.Key, whence(in.Marks, in.From, x).way)
		if err != nil {
			slog.Error("pop-ups", "err", err)
		} else if len(l) > 0 {
			out["boxes"] = l
		}
	}
	if len(out) == 0 {
		w.WriteHeader(204)
		return nil
	}
	writeJSON(w, 200, out)
	return nil
}

func clean(v string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(v, ""), "\x00", ""))
}

// ourLink keeps an address only when it is on the website itself: it may end up in an email to the customer.
func (x *site) ourLink(v string) string {
	if u, err := url.Parse(clean(v)); err == nil && (u.Scheme == "https" || u.Scheme == "http") && x.owns(u.Host) && len(v) < 1000 {
		return u.String()
	}
	return ""
}

func (x *site) picture(v string) string {
	if strings.HasPrefix(v, "//") {
		v = "https:" + v
	}
	if u, err := url.Parse(clean(v)); err == nil && u.Scheme == "https" && u.Host == "cdn.shopify.com" && len(v) < 1000 {
		return u.String()
	}
	return x.ourLink(v)
}

func plainName(v string) string {
	return cutRunes(strings.TrimSpace(anyLink.ReplaceAllString(clean(v), "")), 200)
}

func amountOf(v *float64) any {
	if v == nil || math.IsNaN(*v) || *v < 0 || *v > 1e11 {
		return nil
	}
	return math.Round(*v*100) / 100
}

// siteWrite puts down what a browser told, and answers what the script must know.
func (s *Server) siteWrite(r *http.Request, x *site, in *heard, u *url.URL) (M, error) {
	ctx, out := r.Context(), M{}
	came := whence(in.Marks, in.From, x)
	device, browser := deviceOf(r.UserAgent(), in.Width)
	path := cutRunes(first(clean(u.Path), "/"), 300)
	var visitor, visit int64
	var contact, sent *int64
	var fresh bool
	if in.Code != "" && len(in.Code) < 60 {
		var by int64
		var mail string
		var c *int64
		if s.DB.Sys.QueryRow(ctx, "SELECT o.id,o.channel,p.contact_id FROM outreach_people p JOIN outreach o ON o.id=p.outreach_id WHERE p.code=$1 AND p.company_id=$2 AND p.sent_at>now()-interval '60 days'", in.Code, x.Company).Scan(&by, &mail, &c) == nil {
			sent, contact = &by, c
			if came.way == "direct" || came.way == "link" {
				came.way = map[string]string{"email": "email", "sms": "sms", "push": "push"}[mail]
			}
		}
	}
	tell := []func(){}
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		var was *int64
		if err := tx.QueryRow(ctx, `INSERT INTO visitors(company_id,site_id,key,way,source,campaign,landing,device,browser,lang) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) ON CONFLICT(site_id,key) DO UPDATE SET last_at=now(),device=$8,browser=$9 RETURNING id,contact_id`,
			x.Company, x.ID, in.Key, came.way, came.source, came.campaign, path, device, browser, cutRunes(clean(in.Lang), 20)).Scan(&visitor, &was); err != nil {
			return err
		}
		if was != nil {
			if contact != nil && *contact != *was {
				out["other"] = true // a second person at this computer
				contact = nil
				sent = nil
				in.Events = nil
			} else {
				contact = was
			}
		} else if contact != nil {
			if err := knowVisitor(ctx, tx, visitor, *contact, "link"); err != nil {
				return err
			}
		}
		// The same visit goes on for half an hour. Coming back over another campaign is a new one.
		var way, source, campaign string
		if err := tx.QueryRow(ctx, "SELECT id,way,source,campaign FROM visits WHERE visitor_id=$1 AND last_at>now()-interval '30 minutes' ORDER BY id DESC LIMIT 1", visitor).Scan(&visit, &way, &source, &campaign); err != nil && !db.NotFound(err) {
			return err
		}
		if visit == 0 || came.way != "direct" && in.Secs == 0 && len(in.Events) > 0 && in.Events[0].Kind == "page" && (came.way != way || came.source != source || came.campaign != campaign) && sent == nil {
			if in.Secs > 0 && len(in.Events) == 0 {
				return nil // only the time of a visit that is over
			}
			fresh = true
			click, _ := json.Marshal(came.click)
			if err := tx.QueryRow(ctx, "INSERT INTO visits(company_id,site_id,visitor_id,way,source,medium,campaign,term,content,click,landing,leaving,device) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11,$12) RETURNING id", x.Company, x.ID, visitor, came.way, came.source, came.medium, came.campaign, came.term, came.content, click, path, device).Scan(&visit); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "UPDATE visitors SET visits=visits+1 WHERE id=$1", visitor); err != nil {
				return err
			}
		}
		if sent != nil {
			if _, err := tx.Exec(ctx, "UPDATE visits SET outreach_id=$2,way=$3 WHERE id=$1", visit, *sent, came.way); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "UPDATE visitors SET way=$2 WHERE id=$1 AND visits<=1", visitor, came.way); err != nil {
				return err
			}
		}
		pages := 0
		for i := range in.Events {
			f, err := s.siteEvent(ctx, tx, x, &in.Events[i], visitor, visit, contact, path)
			if err != nil {
				return err
			}
			if in.Events[i].Kind == "page" {
				pages++
			}
			if f != nil {
				tell = append(tell, f)
			}
		}
		_, err := tx.Exec(ctx, "WITH v AS (UPDATE visitors SET pages=pages+$2 WHERE id=$3) UPDATE visits SET last_at=now(),pages=pages+$2,seconds=least(seconds+$4,86400),leaving=CASE WHEN $2>0 THEN $5 ELSE leaving END WHERE id=$1", visit, pages, visitor, min(max(in.Secs, 0), 3600), path)
		return err
	})
	if err != nil {
		return nil, err
	}
	if in.Who != nil && out["other"] == nil {
		if err := s.siteWho(r, x, in, visitor, contact, out); err != nil {
			var no *Err
			if !errors.As(err, &no) {
				return nil, err
			}
			out["error"] = no.Message // the page made a mistake, the visit counts all the same
		}
	}
	for _, f := range tell {
		f()
	}
	if contact != nil && fresh && visit != 0 {
		s.Emit(x.Company, "site.visit", M{"contact_id": *contact, "site": x.Name, "path": path, "way": came.way, "source": came.source, "campaign": came.campaign})
	}
	if s.limits.ok("sitelive:"+itoa(x.Company), 1, 4*time.Second) {
		s.Hub.ToPerm(x.Company, "outreach.view", "changed", M{"res": "visitors"})
	}
	return out, nil
}

// knowVisitor joins what a browser did with a contact.
func knowVisitor(ctx context.Context, tx pgx.Tx, visitor, contact int64, by string) error {
	for _, q := range []string{"UPDATE visitors SET contact_id=$2,known_at=coalesce(known_at,now()),known_by=$3 WHERE id=$1 AND contact_id IS NULL", "UPDATE carts SET contact_id=$2 WHERE visitor_id=$1 AND contact_id IS NULL AND $3<>''", "UPDATE push_people SET contact_id=$2 WHERE visitor_id=$1 AND contact_id IS NULL AND user_id IS NULL AND $3<>''", "UPDATE site_sales SET contact_id=$2 WHERE visitor_id=$1 AND contact_id IS NULL AND $3<>''"} {
		if _, err := tx.Exec(ctx, q, visitor, contact, by); err != nil {
			return err
		}
	}
	return nil
}

// siteEvent writes one thing down. What it returns tells automations about it, after everything is saved.
func (s *Server) siteEvent(ctx context.Context, tx pgx.Tx, x *site, e *siteEvent, visitor, visit int64, contact *int64, path string) (func(), error) {
	name, cur, ref := plainName(e.Name), strings.ToUpper(cutRunes(clean(e.Cur), 3)), cutRunes(clean(e.Ref), 200)
	if cur == "" {
		cur = x.Currency
	}
	data := M{}
	add := func(kind, name string, item *int64, amount any) error {
		b, _ := json.Marshal(data)
		_, err := tx.Exec(ctx, "INSERT INTO site_events(company_id,site_id,visitor_id,visit_id,kind,name,path,ref,item_id,amount,currency,data) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)", x.Company, x.ID, visitor, visit, kind, name, path, ref, item, amount, map[bool]string{true: cur}[amount != nil], b)
		return err
	}
	mark := func() {
		if contact != nil {
			s.didSomething(x.Company, *contact)
		}
	}
	emit := func(event string, m M) func() {
		if contact == nil {
			return nil
		}
		m["contact_id"], m["site"], m["path"] = *contact, x.Name, path
		return func() { s.Emit(x.Company, event, m) }
	}
	switch e.Kind {
	case "page":
		if e.Path != "" {
			path = cutRunes(clean(e.Path), 300)
		}
		return emit("site.page", M{"page": name}), add("page", name, nil, nil)
	case "search":
		return mark, add("search", name, nil, nil)
	case "checkout":
		var again bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM site_events WHERE visit_id=$1 AND kind='checkout')", visit).Scan(&again); err != nil || again {
			return nil, err
		}
		if _, err := tx.Exec(ctx, "UPDATE carts SET checkout=true,updated_at=now() WHERE visitor_id=$1 AND status IN ('open','left')", visitor); err != nil {
			return nil, err
		}
		return nil, add("checkout", "", nil, nil)
	case "product":
		if name == "" {
			return nil, nil
		}
		var again bool // once in a visit is enough
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM site_events WHERE visit_id=$1 AND kind='product' AND ref=$2)", visit, ref).Scan(&again); err != nil || again {
			return nil, err
		}
		item, img, err := itemOf(ctx, tx, x.Company, x.Domains, ref, path)
		if err != nil {
			return nil, err
		}
		img = first(img, x.picture(e.Img))
		link := x.ourLink("https://" + strings.TrimPrefix(x.Domains[0], "*.") + path)
		data["img"], data["stock"] = img, e.Stock == nil || *e.Stock
		return emit("site.product", M{"product": name, "product_id": ref, "item_id": item, "price": amountOf(e.Price), "currency": cur, "url": link, "image": img}), add("product", name, item, amountOf(e.Price))
	case "cart":
		if !x.Carts {
			return nil, nil
		}
		return nil, s.siteCart(ctx, tx, x, e, visitor, contact, cur, func(total any, n int) error { return add("cart", fmt.Sprint(n), nil, total) })
	case "order":
		if ref == "" {
			return nil, nil
		}
		return s.siteOrder(ctx, tx, x, e, visitor, visit, contact, ref, cur, emit, add)
	case "own":
		if name == "" {
			return nil, nil
		}
		m := M{}
		if len(e.Data) < 4000 {
			var d map[string]any
			json.Unmarshal(e.Data, &d)
			for k, v := range d {
				if len(k) < 40 && len(m) < 20 {
					m[k] = cutRunes(clean(fmt.Sprint(v)), 300)
				}
			}
		}
		data["more"] = m
		return emit("site.event", M{"name": name, "data": m}), add("own", name, nil, nil)
	}
	return nil, nil
}

// itemOf finds a product of the connected shops by its number, its article number or its address. Two shops may use the same numbers: then the shop of this website counts.
func itemOf(ctx context.Context, tx pgx.Tx, company int64, hosts []string, ref, path string) (*int64, string, error) {
	var id int64
	var img string
	err := tx.QueryRow(ctx, "SELECT id,image FROM shop_items WHERE company_id=$1 AND NOT hidden AND ($2<>'' AND (external_id=$2 OR sku=$2 OR external_id LIKE '%/'||$2) OR $3<>'' AND length($3)>1 AND rtrim(regexp_replace(url,'^https?://[^/]+|[?#].*$','','g'),'/')=rtrim($3,'/')) ORDER BY regexp_replace(url,'^https?://([^/]+).*$','\\1')=ANY($4) DESC,$3<>'' AND rtrim(regexp_replace(url,'^https?://[^/]+|[?#].*$','','g'),'/')=rtrim($3,'/') DESC,external_id=$2 DESC,id LIMIT 1", company, strings.NewReplacer("%", "", "_", "").Replace(ref), path, hosts).Scan(&id, &img)
	if db.NotFound(err) {
		return nil, "", nil
	}
	return &id, img, err
}

func (s *Server) siteCart(ctx context.Context, tx pgx.Tx, x *site, e *siteEvent, visitor int64, contact *int64, cur string, note func(any, int) error) error {
	items, pieces, sum := []siteItem{}, 0, 0.0
	for _, i := range e.Items[:min(len(e.Items), 60)] {
		i.Name, i.ID, i.Variant, i.Qty = plainName(i.Name), cutRunes(clean(i.ID), 200), cutRunes(clean(i.Variant), 100), math.Round(min(max(i.Qty, 1), 9999))
		link := x.ourLink(i.URL)
		p := ""
		if u, err := url.Parse(link); err == nil {
			p = u.Path
		}
		item, img, err := itemOf(ctx, tx, x.Company, x.Domains, i.ID, p)
		if err != nil {
			return err
		}
		if item != nil {
			i.Item = *item
		}
		if i.URL, i.Img = link, first(img, x.picture(i.Img)); amountOf(i.Price) == nil {
			i.Price = nil
		} else {
			sum += *i.Price * i.Qty
		}
		if i.Name != "" {
			items, pieces = append(items, i), pieces+int(i.Qty)
		}
	}
	b, _ := json.Marshal(items)
	if pieces == 0 {
		_, err := tx.Exec(ctx, "UPDATE carts SET status='empty',items='[]',pieces=0,total=0,updated_at=now() WHERE visitor_id=$1 AND status IN ('open','left')", visitor)
		return err
	}
	total := amountOf(e.Total)
	if total == nil {
		total = math.Round(sum*100) / 100
	}
	if _, err := tx.Exec(ctx, `INSERT INTO carts(company_id,site_id,visitor_id,contact_id,items,pieces,total,currency,url) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)
		ON CONFLICT (visitor_id) WHERE status IN ('open','left') DO UPDATE SET items=$5,pieces=$6,total=$7,currency=$8,url=$9,contact_id=coalesce(carts.contact_id,$4),status='open',told_at=CASE WHEN carts.told_at>now()-interval '1 day' THEN carts.told_at END,push_at=CASE WHEN carts.push_at>now()-interval '1 day' THEN carts.push_at END,updated_at=now()`,
		x.Company, x.ID, visitor, contact, b, pieces, total, cur, x.ourLink(e.URL)); err != nil {
		return err
	}
	return note(total, pieces)
}

func (s *Server) siteOrder(ctx context.Context, tx pgx.Tx, x *site, e *siteEvent, visitor, visit int64, contact *int64, number, cur string, emit func(string, M) func(), add func(string, string, *int64, any) error) (func(), error) {
	number = strings.TrimPrefix(number, "#")
	var cart int64
	var had []byte
	var worth float64
	if err := tx.QueryRow(ctx, "UPDATE carts SET status='ordered',ordered_at=now(),back=left_at IS NOT NULL WHERE visitor_id=$1 AND status IN ('open','left') RETURNING id,items,total::float8", visitor).Scan(&cart, &had, &worth); err != nil && !db.NotFound(err) {
		return nil, err
	}
	total := amountOf(e.Price)
	if total == nil && cart != 0 {
		total = worth
	}
	items := had
	if len(e.Items) > 0 {
		for i := range e.Items {
			e.Items[i].Name, e.Items[i].URL, e.Items[i].Img = plainName(e.Items[i].Name), "", ""
		}
		items, _ = json.Marshal(e.Items[:min(len(e.Items), 60)])
	}
	if items == nil {
		items = []byte("[]")
	}
	var id int64
	var amount float64
	err := tx.QueryRow(ctx, `INSERT INTO site_sales(company_id,site_id,visitor_id,visit_id,contact_id,number,amount,currency,items,order_id) SELECT $1,$2,$3,$4,coalesce($5,o.contact_id),$6,coalesce($7::numeric,o.amount,0),$8,$9,o.id FROM (SELECT 1) one LEFT JOIN LATERAL (SELECT id,contact_id,amount FROM orders WHERE company_id=$1 AND kind='order' AND (number IN ($6,'#'||$6) OR external_id=$6) ORDER BY id DESC LIMIT 1) o ON true
		ON CONFLICT (site_id,number) DO NOTHING RETURNING id,amount::float8`, x.Company, x.ID, visitor, visit, contact, number, total, cur, items).Scan(&id, &amount)
	if db.NotFound(err) {
		return nil, nil // the page was opened again
	} else if err != nil {
		return nil, err
	}
	tell := emit("site.order", M{"number": number, "amount": amount, "currency": cur})
	return func() {
		if tell != nil {
			tell()
		}
		s.couponUsed(context.WithoutCancel(ctx), x.Company, e.Codes, contact, number, amount, cur)
	}, add("order", number, nil, amount)
}

// siteWho believes a page about who somebody is. Without a signature it can only point at a contact or make a new one, never change one.
func (s *Server) siteWho(r *http.Request, x *site, in *heard, visitor int64, was *int64, out M) error {
	ctx, w := r.Context(), in.Who
	mail, phone := strings.ToLower(strings.TrimSpace(clean(w.Email))), NormPhone(clean(w.Phone), s.countryOf(ctx, x.Company))
	if mail == "" && phone == "" {
		return badField("email", "An email address or a phone number is needed.")
	}
	signed := x.Secret != "" && w.Signature != "" && hmac.Equal([]byte(secure.HMACHex(x.Secret, []byte(first(mail, phone)))), []byte(strings.ToLower(w.Signature)))
	if x.Signed && !signed {
		return bad("The signature is missing or wrong.")
	}
	if !s.limits.ok("form:"+s.ip(r), 10, time.Minute) {
		return bad("Too many names. Try again in a minute.")
	}
	var contact int64
	var made bool
	err := s.DB.Sys.QueryRow(ctx, "SELECT id FROM contacts WHERE company_id=$1 AND ($2<>'' AND lower(email)=$2 OR $3<>'' AND phone_norm=$3) ORDER BY lower(email)=$2 DESC,id LIMIT 1", x.Company, mail, phone).Scan(&contact)
	if err != nil && !db.NotFound(err) {
		return err
	}
	if contact == 0 && !x.MakeContacts {
		return nil
	}
	if contact == 0 || signed {
		if contact, made, err = s.lead(ctx, x.Company, "website", leadIn{Name: plainName(w.Name), Phone: clean(w.Phone), Email: mail, City: plainName(w.City)}); err != nil {
			return err
		}
	}
	if was != nil && *was != contact {
		out["other"] = true
		return nil
	}
	if w.Offers != "" {
		if err := s.formConsent(r, x.Company, contact, made, x.Name, cutRunes(clean(w.Offers), 500), []string{"email"}, nil, false, true); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error { return knowVisitor(ctx, tx, visitor, contact, "page") })
}

// visitorForm joins the visitor with the contact that a form of ours just made.
func (s *Server) visitorForm(ctx context.Context, company, contact int64, mark string) {
	public, key, ok := strings.Cut(mark, ".")
	if !ok || !visitorKey.MatchString(key) {
		return
	}
	var id int64
	if s.DB.Sys.QueryRow(ctx, "SELECT v.id FROM visitors v JOIN sites t ON t.id=v.site_id WHERE t.public_id=$1 AND t.company_id=$2 AND v.key=$3 AND v.contact_id IS NULL", public, company, key).Scan(&id) != nil {
		return
	}
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO site_events(company_id,site_id,visitor_id,visit_id,kind) SELECT company_id,site_id,visitor_id,id,'form' FROM visits WHERE visitor_id=$1 ORDER BY id DESC LIMIT 1", id); err != nil {
			return err
		}
		return knowVisitor(ctx, tx, id, contact, "form")
	})
	if err != nil {
		slog.Error("visitor of a form", "err", err)
	}
}

// ── where people come from ──

type origin struct {
	way, source, medium, campaign, term, content string
	click                                        map[string]string
}

var (
	searchHosts = map[string]string{"google": "Google", "bing": "Bing", "duckduckgo": "DuckDuckGo", "yahoo": "Yahoo", "yandex": "Yandex", "baidu": "Baidu", "ecosia": "Ecosia", "brave": "Brave", "qwant": "Qwant", "startpage": "Startpage"}
	socialHosts = map[string]string{"facebook": "Facebook", "fb": "Facebook", "instagram": "Instagram", "tiktok": "TikTok", "youtube": "YouTube", "linkedin": "LinkedIn", "lnkd": "LinkedIn", "twitter": "X", "t.co": "X", "x.com": "X", "pinterest": "Pinterest", "reddit": "Reddit", "snapchat": "Snapchat", "threads": "Threads", "t.me": "Telegram"}
	aiHosts     = map[string]string{"chatgpt": "ChatGPT", "openai": "ChatGPT", "perplexity": "Perplexity", "claude": "Claude", "gemini.google": "Gemini", "copilot": "Copilot"}
	clickOf     = map[string]string{"gclid": "Google", "gbraid": "Google", "wbraid": "Google", "fbclid": "Facebook", "ttclid": "TikTok", "msclkid": "Bing", "li_fat_id": "LinkedIn", "twclid": "X", "sclid": "Snapchat", "epik": "Pinterest"}
)

func hostIn(host string, l map[string]string) string {
	parts := strings.Split(strings.TrimPrefix(host, "www."), ".")
	for k, v := range l {
		if strings.Contains(k, ".") && (host == k || strings.HasSuffix(host, "."+k) || strings.HasPrefix(host, k+".")) || slices.Contains(parts, k) {
			return v
		}
	}
	return ""
}

func whence(q map[string]string, from string, x *site) origin {
	get := func(k string) string { return cutRunes(clean(q[k]), 150) }
	o := origin{way: "direct", source: get("utm_source"), medium: strings.ToLower(get("utm_medium")), campaign: get("utm_campaign"), term: get("utm_term"), content: get("utm_content"), click: map[string]string{}}
	network := ""
	for k, v := range clickOf {
		if id := cutRunes(clean(q[k]), 300); id != "" {
			o.click[k] = id
			network = v
		}
	}
	host := ""
	if u, err := url.Parse(from); err == nil && u.Host != "" && !x.owns(u.Host) {
		host = strings.ToLower(u.Hostname())
	}
	ai, search, social := hostIn(host, aiHosts), hostIn(host, searchHosts), hostIn(host, socialHosts)
	said := strings.ToLower(o.source)
	paid := regexp.MustCompile(`cpc|ppc|paid|ads?$|^ad|display|cpm|retarget`).MatchString(o.medium)
	switch {
	case paid || network != "" && o.click["fbclid"] == "": // a Facebook click number comes with every link, paid or not
		o.way = "ads"
		o.source = first(o.source, network)
	case strings.Contains(o.medium, "email") || said == "newsletter" || said == "email":
		o.way = "email"
	case o.medium == "sms" || said == "sms":
		o.way = "sms"
	case o.medium == "push" || said == "push":
		o.way = "push"
	case strings.Contains(said, "whatsapp") || o.medium == "whatsapp" || strings.HasSuffix(host, "whatsapp.com") || host == "wa.me":
		o.way, o.source = "whatsapp", first(o.source, "WhatsApp")
	case ai != "" || hostIn(said, aiHosts) != "":
		o.way, o.source = "ai", first(ai, hostIn(said, aiHosts))
	case search != "":
		o.way, o.source = "search", first(o.source, search)
	case social != "" || o.click["fbclid"] != "" || strings.Contains(o.medium, "social"):
		o.way, o.source = "social", first(o.source, social, "Facebook")
	case o.source != "" || o.campaign != "":
		o.way = "campaign"
	case host != "":
		o.way, o.source = "link", strings.TrimPrefix(host, "www.")
	}
	return o
}

func deviceOf(agent string, width int) (device, browser string) {
	device = "computer"
	switch {
	case regexp.MustCompile(`(?i)ipad|tablet|kindle|silk`).MatchString(agent) || strings.Contains(agent, "Android") && !strings.Contains(agent, "Mobile"):
		device = "tablet"
	case regexp.MustCompile(`(?i)mobi|iphone|ipod`).MatchString(agent) || width > 0 && width < 500:
		device = "phone"
	}
	for _, b := range [][2]string{{"Edg", "Edge"}, {"OPR/", "Opera"}, {"SamsungBrowser", "Samsung Internet"}, {"FBAN", "Facebook"}, {"FBAV", "Facebook"}, {"Instagram", "Instagram"}, {"Firefox", "Firefox"}, {"FxiOS", "Firefox"}, {"CriOS", "Chrome"}, {"Chrome", "Chrome"}, {"Safari", "Safari"}} {
		if strings.Contains(agent, b[0]) {
			return device, b[1]
		}
	}
	return device, "Other"
}

// ── carts that stay behind ──

// cartTick marks carts that nobody touched for a while and tells automations about those of known people.
func (s *Server) cartTick(ctx context.Context) {
	if _, err := s.DB.Sys.Exec(ctx, "UPDATE carts c SET status='left',left_at=now() FROM sites t WHERE t.id=c.site_id AND c.status='open' AND c.updated_at<now()-make_interval(mins=>t.cart_minutes)"); err != nil {
		slog.Error("carts", "err", err)
		return
	}
	type left struct {
		id, company, contact int64
		site, currency, url  string
		total                float64
		pieces               int
		checkout             bool
		items                []siteItem
	}
	s.pushCarts(ctx)
	// Somebody who becomes known within two days is told as well.
	rows, err := s.DB.Sys.Query(ctx, `UPDATE carts c SET told_at=now() FROM sites t JOIN companies m ON m.id=t.company_id AND m.status<>'suspended' WHERE t.id=c.site_id AND c.status='left' AND c.told_at IS NULL AND c.contact_id IS NOT NULL AND c.left_at>now()-interval '2 days'
		RETURNING c.id,c.company_id,c.contact_id,t.name,c.currency,coalesce(nullif(c.url,''),'https://'||ltrim(t.domains[1],'*.')||'/'),c.total::float8,c.pieces,c.checkout,c.items`)
	if err != nil {
		slog.Error("carts", "err", err)
		return
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x left, err error) {
		err = r.Scan(&x.id, &x.company, &x.contact, &x.site, &x.currency, &x.url, &x.total, &x.pieces, &x.checkout, &x.items)
		return
	})
	if err != nil {
		slog.Error("carts", "err", err)
	}
	for _, c := range list {
		names, one := []string{}, siteItem{}
		for _, i := range c.items {
			names = append(names, i.Name)
			if one.Price == nil || i.Price != nil && *i.Price > *one.Price {
				one = i
			}
		}
		s.Emit(c.company, "site.cart_left", M{"contact_id": c.contact, "cart_id": c.id, "site": c.site, "total": c.total, "currency": c.currency, "pieces": c.pieces, "url": c.url, "products": strings.Join(names, ", "), "product": one.Name, "image": one.Img, "checkout": c.checkout})
		s.changed("carts", c.company)
	}
}

func (s *Server) siteSweep(ctx context.Context) {
	for _, q := range []string{
		"DELETE FROM visits v USING sites t WHERE t.id=v.site_id AND v.last_at<now()-make_interval(days=>t.keep_days)",
		"DELETE FROM visitors v USING sites t WHERE t.id=v.site_id AND v.last_at<now()-make_interval(days=>t.keep_days)",
		"DELETE FROM site_days WHERE day<current_date-1100",
	} {
		if _, err := s.DB.Sys.Exec(ctx, q); err != nil {
			slog.Error("old visits", "err", err)
		}
	}
}

// siteReport is what visitors of the websites did, and where the buyers came from.
func siteReport(sp span, one, list query, grid func(cols, table, at, where string) string) {
	const in = "started_at>=$1 AND started_at<$2"
	one("totals", `SELECT (SELECT coalesce(sum(views),0) FROM site_days WHERE day>=($1 AT TIME ZONE $3)::date AND day<($2 AT TIME ZONE $3)::date) AS views,(SELECT coalesce(sum(unknown),0) FROM site_days WHERE day>=($1 AT TIME ZONE $3)::date AND day<($2 AT TIME ZONE $3)::date) AS unknown,
		count(*) AS visits,count(DISTINCT visitor_id) AS people,count(*) FILTER (WHERE pages<2) AS one_page,coalesce(avg(seconds),0)::int AS seconds,(SELECT count(*) FROM visitors WHERE known_at>=$1 AND known_at<$2) AS known FROM visits WHERE `+in, sp.from, sp.to, sp.tz)
	one("money", "SELECT count(*) AS orders,"+money("true")+" AS amount,count(*) FILTER (WHERE contact_id IS NOT NULL) AS known,$3::text AS currency FROM site_sales WHERE at>=$1 AND at<$2", sp.from, sp.to, sp.cur)
	one("carts", "SELECT count(*) FILTER (WHERE status='left' OR back) AS lost,coalesce(sum(total) FILTER (WHERE status='left' AND currency IN ($3,'')),0)::float8 AS amount,count(*) FILTER (WHERE back) AS back,coalesce(sum(total) FILTER (WHERE back AND currency IN ($3,'')),0)::float8 AS back_amount FROM carts WHERE pieces>0 AND updated_at>=$1 AND updated_at<$2", sp.from, sp.to, sp.cur)
	list("series", grid("count(x.id) AS visits", "visits", "started_at", ""), sp.from, sp.to, sp.tz)
	list("funnel", `SELECT n AS name,c AS n FROM (SELECT count(DISTINCT visit_id) AS a,count(DISTINCT visit_id) FILTER (WHERE kind='product') AS b,count(DISTINCT visit_id) FILTER (WHERE kind='cart') AS d,count(DISTINCT visit_id) FILTER (WHERE kind='checkout') AS e,count(DISTINCT visit_id) FILTER (WHERE kind='order') AS f FROM site_events WHERE at>=$1 AND at<$2) x
		CROSS JOIN LATERAL (VALUES (1,'Visited',a),(2,'Looked at a product',b),(3,'Put something in the cart',d),(4,'Went to the checkout',e),(5,'Ordered',f)) y(i,n,c) ORDER BY i`, sp.from, sp.to)
	const sold = "LEFT JOIN LATERAL (SELECT count(*) AS n,coalesce(sum(o.amount) FILTER (WHERE o.currency IN ($3,'')),0) AS a FROM site_sales o WHERE o.visit_id=v.id) o ON true"
	list("rows", "SELECT v.way,v.source AS name,v.campaign,count(*) AS visits,count(DISTINCT v.visitor_id) AS people,(count(*) FILTER (WHERE v.pages<2))::int AS one_page,sum(o.n)::int AS orders,sum(o.a)::float8 AS amount FROM visits v "+sold+" WHERE v."+in+" GROUP BY 1,2,3 ORDER BY amount DESC,visits DESC LIMIT 60", sp.from, sp.to, sp.cur)
	list("ways", "SELECT way AS name,count(*) AS n FROM visits WHERE "+in+" GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
	list("devices", "SELECT device AS name,count(*) AS n FROM visits WHERE "+in+" GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
	list("pages", "SELECT path AS name,sum(views)::int AS n FROM site_days WHERE day>=($1 AT TIME ZONE $3)::date AND day<($2 AT TIME ZONE $3)::date GROUP BY 1 ORDER BY 2 DESC LIMIT 12", sp.from, sp.to, sp.tz)
	list("products", "SELECT max(name) AS name,count(DISTINCT visitor_id) AS n FROM site_events WHERE kind='product' AND at>=$1 AND at<$2 GROUP BY ref ORDER BY 2 DESC LIMIT 12", sp.from, sp.to)
	list("searches", "SELECT lower(name) AS name,count(*) AS n FROM site_events WHERE kind='search' AND name<>'' AND at>=$1 AND at<$2 GROUP BY 1 ORDER BY 2 DESC LIMIT 12", sp.from, sp.to)
}

// siteLink adds to an address on a website of the company who comes and from which campaign.
func (s *Server) siteLink(ctx context.Context, company int64, to, code string) string {
	u, err := url.Parse(to)
	if err != nil {
		return to
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT domains,landing FROM sites WHERE company_id=$1 AND enabled", company)
	if err != nil {
		return to
	}
	list, _ := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x site, err error) { err = r.Scan(&x.Domains, &x.Landing); return })
	ours, _ := url.Parse(s.site(company))
	if !slices.ContainsFunc(list, func(x site) bool { return x.owns(u.Host) || x.Landing && ours != nil && u.Host == ours.Host }) {
		return to
	}
	q := u.Query()
	q.Set("sy", code)
	if q.Get("utm_source") == "" && q.Get("utm_campaign") == "" {
		var name, way string
		if s.DB.Sys.QueryRow(ctx, "SELECT o.name,o.channel FROM outreach_people p JOIN outreach o ON o.id=p.outreach_id WHERE p.code=$1", code).Scan(&name, &way) == nil {
			q.Set("utm_source", map[string]string{"email": "newsletter"}[way])
			if way != "email" {
				q.Set("utm_source", way)
			}
			q.Set("utm_medium", way)
			q.Set("utm_campaign", name)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}
