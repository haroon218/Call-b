package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"image"
	_ "image/jpeg" // logos
	_ "image/png"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A brand is a name, a logo, a colour and an own web address. The platform has one. Every company can have one for the pages and emails
// that its customers see. With the permission of the platform it is also used for the panel of its team.

const usualName, usualAccent = "Switchyard", "#1f4fd1"

type look struct {
	ID, Company int64
	Name        string // of the panel
	Customer    string // what customers read: the brand of the company, or its name
	Accent      string
	Title       string
	Words       string
	Host        string
	HostOK      bool
	Logo, Icon  string // addresses
	White       bool   // the panel of this company wears its own brand
	at          time.Time
}

func (s *Server) readLook(ctx context.Context, where string, arg any) (*look, error) {
	b := &look{at: time.Now()}
	var logo, icon bool
	var v int
	var company string
	err := s.DB.Sys.QueryRow(ctx, `SELECT b.id,coalesce(b.company_id,0),b.name,b.accent,b.title,b.words,b.host,b.host_ok_at IS NOT NULL,b.logo IS NOT NULL,b.icon IS NOT NULL,b.version,coalesce(c.name,''),coalesce(c.white_label OR p.white_label,false)
		FROM brands b LEFT JOIN companies c ON c.id=b.company_id LEFT JOIN plans p ON p.id=c.plan_id WHERE `+where, arg).Scan(&b.ID, &b.Company, &b.Name, &b.Accent, &b.Title, &b.Words, &b.Host, &b.HostOK, &logo, &icon, &v, &company, &b.White)
	if err != nil {
		return nil, err
	}
	if logo {
		b.Logo = fmt.Sprintf("/brand/%d/logo?v=%d", b.ID, v)
	}
	if icon {
		b.Icon = fmt.Sprintf("/brand/%d/icon?v=%d", b.ID, v)
	}
	b.Customer = first(b.Name, company)
	return b, nil
}

// brand gives the brand of a company; 0 is the platform. It is asked for every email and page, so it is kept for a few seconds.
func (s *Server) brand(ctx context.Context, company int64) *look {
	if v, ok := s.looks.Load(company); ok && time.Since(v.(*look).at) < 20*time.Second {
		return v.(*look)
	}
	b, err := s.readLook(ctx, "b.company_id IS NOT DISTINCT FROM nullif($1::bigint,0)", company)
	if err != nil {
		if b = (&look{Company: company, at: time.Now()}); company != 0 {
			s.DB.Sys.QueryRow(ctx, "SELECT name FROM companies WHERE id=$1", company).Scan(&b.Customer)
		} else {
			slog.Error("brand", "err", err)
		}
	}
	if company == 0 {
		b.Name = first(b.Name, usualName)
		b.Customer = b.Name
	} else if b.Name = first(b.Name, b.Customer); !b.White {
		b.Name = s.brand(ctx, 0).Name
		if x := s.sellerOf(ctx, company); x != 0 { // the panel wears the brand of the reseller
			if y := s.brand(ctx, x); y.White {
				b.Name = y.Name
			}
		}
	}
	s.looks.Store(company, b)
	return b
}

func (s *Server) brandChanged(company int64) {
	s.looks.Range(func(k, _ any) bool { s.looks.Delete(k); return true })
	s.changed("brands", company)
}

// site is the address that customers of a company see in links: its own one if it has one that works.
func (s *Server) site(company int64) string {
	if company != 0 {
		ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		if b := s.brand(ctx, company); b.White && b.HostOK && b.Host != "" {
			return s.scheme() + "://" + b.Host
		}
	}
	return s.Cfg.PublicURL
}

func (s *Server) scheme() string {
	a, _, _ := strings.Cut(s.Cfg.PublicURL, "://")
	return a
}

// ── colours ──

var hexColor = regexp.MustCompile(`^#[0-9a-f]{6}$`)

func light(c string) float64 { // relative luminance
	l := 0.0
	for i, w := range []float64{0.2126, 0.7152, 0.0722} {
		n, _ := strconv.ParseUint(c[1+2*i:3+2*i], 16, 8)
		x := float64(n) / 255
		if x <= 0.04045 {
			x /= 12.92
		} else {
			x = math.Pow((x+0.055)/1.055, 2.4)
		}
		l += w * x
	}
	return l
}

func contrast(a, b string) float64 {
	x, y := light(a), light(b)
	return (math.Max(x, y) + 0.05) / (math.Min(x, y) + 0.05)
}

func mix(a, b string, part float64) string {
	out := "#"
	for i := 0; i < 3; i++ {
		x, _ := strconv.ParseUint(a[1+2*i:3+2*i], 16, 8)
		y, _ := strconv.ParseUint(b[1+2*i:3+2*i], 16, 8)
		out += fmt.Sprintf("%02x", int(math.Round(float64(x)*(1-part)+float64(y)*part)))
	}
	return out
}

// readable moves a colour towards black or white until text in it can be read on the ground.
func readable(c, ground, to string) string {
	for p := 0.0; p <= 1; p += 0.04 {
		if x := mix(c, to, p); contrast(x, ground) >= 4.5 {
			return x
		}
	}
	return to
}

func (b *look) onLight() string { return readable(first(b.Accent, usualAccent), "#ffffff", "#000000") }
func (b *look) onDark() string  { return readable(first(b.Accent, usualAccent), "#1b2436", "#ffffff") }

// page is what the pages for customers put into their head and above their title.
type pageLook struct {
	Head, Logo template.HTML
}

func (b *look) page() pageLook {
	var p pageLook
	if b.Accent != "" {
		a := b.onLight()
		p.Head = template.HTML(fmt.Sprintf("<style>:root{--a:%s;--ah:%s;--as:%s}</style>", a, mix(a, "#000000", 0.14), mix(a, "#ffffff", 0.9)))
	}
	if b.Logo != "" {
		p.Logo = template.HTML(`<img class="logo" src="` + html.EscapeString(b.Logo) + `" alt="` + html.EscapeString(b.Customer) + `">`)
	}
	return p
}

// shown is what the panel gets.
func (b *look) shown() M {
	m := M{"name": b.Name, "logo": b.Logo, "icon": b.Icon, "title": b.Title, "words": b.Words}
	if b.Accent != "" {
		l, d := b.onLight(), b.onDark()
		m["accent"] = M{"light": l, "dark": d, "soft_light": mix(l, "#ffffff", 0.88), "soft_dark": mix(d, "#151c2a", 0.78), "rail": mix(l, "#0b1222", 0.78), "rail_on": mix(l, "#0b1222", 0.55)}
	}
	return m
}

// ── addresses ──

func (s *Server) proofOf(host string) string {
	m := hmac.New(sha256.New, s.jwtKey)
	m.Write([]byte("host:" + host))
	return hex.EncodeToString(m.Sum(nil))[:32]
}

func hostOf(r *http.Request) string { return strings.ToLower(strings.TrimSuffix(r.Host, ".")) }

var hostName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,24}$`)

// lookAtHost is the brand of the address in the browser.
func (s *Server) lookAtHost(ctx context.Context, host string) *look {
	if u, err := url.Parse(s.Cfg.PublicURL); err != nil || host == "" || host == u.Host {
		return s.brand(ctx, 0)
	}
	if v, ok := s.looks.Load("host:" + host); ok && time.Since(v.(*look).at) < 20*time.Second {
		return v.(*look)
	}
	var co int64
	b := s.brand(ctx, 0)
	if s.DB.Sys.QueryRow(ctx, "SELECT coalesce(company_id,0) FROM brands WHERE host=$1 AND host<>''", host).Scan(&co) == nil && co != 0 {
		if x := s.brand(ctx, co); x.White {
			b = x
		}
	}
	c := *b
	c.at = time.Now()
	s.looks.Store("host:"+host, &c)
	return b
}

func (s *Server) brandRoutes() {
	h := s.handle
	s.public("GET /api/brand", func(w http.ResponseWriter, r *http.Request) error {
		b := s.lookAtHost(r.Context(), hostOf(r))
		out := b.shown()
		_, _, err := s.mailFrom(r.Context(), 0, true)
		out["reset"] = err == nil
		if u, e := s.setup(r.Context()); e == nil && b.Company == 0 { // people do not sign up at the address of another company
			out["signup"], out["help"] = u.SignupOn && err == nil, u.Email
		}
		writeJSON(w, 200, out)
		return nil
	})
	s.public("GET /brand/{id}/{what}", func(w http.ResponseWriter, r *http.Request) error {
		col := map[string]string{"logo": "logo", "icon": "icon"}[r.PathValue("what")]
		n, err := pathID(r, "id")
		if err != nil || col == "" {
			return notFound()
		}
		var b []byte
		var mime string
		if s.DB.Sys.QueryRow(r.Context(), "SELECT "+col+","+col+"_mime FROM brands WHERE id=$1 AND "+col+" IS NOT NULL", n).Scan(&b, &mime) != nil {
			return notFound()
		}
		h := w.Header()
		h.Set("Content-Type", mime)
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
		h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		h.Set("Cross-Origin-Resource-Policy", "cross-origin") // emails show it too
		w.Write(b)
		return nil
	})
	// Caddy asks here before it gets a certificate for an address, and the check of an address asks if it really leads here.
	s.public("GET /brand-host", func(w http.ResponseWriter, r *http.Request) error {
		d := strings.ToLower(r.URL.Query().Get("domain"))
		var ok bool
		u, _ := url.Parse(s.Cfg.PublicURL)
		if u != nil && d == u.Hostname() {
			ok = true
		} else {
			s.DB.Sys.QueryRow(r.Context(), "SELECT c.white_label OR coalesce(p.white_label,false) FROM brands b JOIN companies c ON c.id=b.company_id AND c.status<>'suspended' LEFT JOIN plans p ON p.id=c.plan_id WHERE b.host=$1 AND b.host<>''", d).Scan(&ok)
		}
		if !ok {
			return notFound()
		}
		writeJSON(w, 200, M{"proof": s.proofOf(d)})
		return nil
	})
	for _, x := range [][2]string{{"/api/own-brand", "settings.edit"}, {"/api/platform/brand", "super"}} {
		plat := x[1] == "super"
		of := func(id *Ident) int64 {
			if plat {
				return 0
			}
			return id.Company
		}
		h("GET "+x[0], x[1], func(r *http.Request, id *Ident) (any, error) { return s.brandPage(r.Context(), of(id)) })
		h("PUT "+x[0], x[1], func(r *http.Request, id *Ident) (any, error) { return s.brandSave(r, id, of(id)) })
		h("PUT "+x[0]+"/{what}", x[1], func(r *http.Request, id *Ident) (any, error) { return s.brandPicture(r, id, of(id)) })
	}
	h("POST /api/own-brand/check", "settings.edit", s.hostCheck)
}

func (s *Server) brandPage(ctx context.Context, company int64) (any, error) {
	if company != 0 {
		if _, err := s.DB.Sys.Exec(ctx, "INSERT INTO brands(company_id) VALUES($1) ON CONFLICT (company_id) DO NOTHING", company); err != nil {
			return nil, err
		}
	}
	b, err := s.readLook(ctx, "b.company_id IS NOT DISTINCT FROM nullif($1::bigint,0)", company)
	if err != nil {
		return nil, err
	}
	u, _ := url.Parse(s.Cfg.PublicURL)
	out := M{"name": b.Name, "accent": b.Accent, "title": b.Title, "words": b.Words, "host": b.Host, "host_ok": b.HostOK, "logo": b.Logo, "icon": b.Icon, "white": b.White || company == 0, "server": u.Hostname(), "usual": usualName}
	if company != 0 {
		var name string
		s.DB.Sys.QueryRow(ctx, "SELECT name FROM companies WHERE id=$1", company).Scan(&name)
		out["usual"], out["panel"] = name, s.brand(ctx, 0).Name
	}
	return out, nil
}

func (s *Server) brandSave(r *http.Request, id *Ident, company int64) (any, error) {
	var in struct{ Name, Accent, Title, Words, Host string }
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.Accent, in.Host = strings.ToLower(strings.TrimSpace(in.Accent)), strings.ToLower(strings.Trim(strings.TrimSpace(in.Host), "/."))
	in.Host = strings.TrimPrefix(strings.TrimPrefix(in.Host, "https://"), "http://")
	switch {
	case in.Accent != "" && !hexColor.MatchString(in.Accent):
		return nil, badField("accent", "Use a colour such as #1f4fd1.")
	case len([]rune(in.Name)) > 60 || len([]rune(in.Title)) > 90 || len([]rune(in.Words)) > 400:
		return nil, bad("One of the texts is too long.")
	case company == 0 && in.Host != "":
		in.Host = ""
	case in.Host != "" && !hostName.MatchString(in.Host):
		return nil, badField("host", "Enter an address such as panel.yourcompany.com.")
	}
	ctx := r.Context()
	b, err := s.readLook(ctx, "b.company_id IS NOT DISTINCT FROM nullif($1::bigint,0)", company)
	if err != nil {
		return nil, err
	}
	if in.Host != b.Host && in.Host != "" {
		if u, _ := url.Parse(s.Cfg.PublicURL); !b.White {
			return nil, badField("host", "An own address needs the permission of your provider.")
		} else if u != nil && (in.Host == u.Hostname() || strings.HasSuffix(in.Host, "."+u.Hostname())) {
			return nil, badField("host", "This address belongs to the platform.")
		}
	}
	_, err = s.DB.Sys.Exec(ctx, "UPDATE brands SET name=$2,accent=$3,title=$4,words=$5,host=$6,host_ok_at=CASE WHEN host=$6 THEN host_ok_at END WHERE id=$1", b.ID, strings.TrimSpace(in.Name), in.Accent, strings.TrimSpace(in.Title), strings.TrimSpace(in.Words), in.Host)
	if e := explain(err); err != nil && e.Status == 409 {
		return nil, badField("host", "Another company uses this address.")
	} else if err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "brand", b.ID, M{"name": in.Name, "accent": in.Accent, "host": in.Host})
	s.brandChanged(company)
	return s.brandPage(ctx, company)
}

func (s *Server) brandPicture(r *http.Request, id *Ident, company int64) (any, error) {
	what := r.PathValue("what")
	if what != "logo" && what != "icon" {
		return nil, notFound()
	}
	var in struct{ Data string }
	if err := body(r, &in); err != nil {
		return nil, err
	}
	var pic []byte
	mime := ""
	if in.Data != "" {
		_, d, _ := strings.Cut(in.Data, ",")
		b, err := base64.StdEncoding.DecodeString(first(d, in.Data))
		if err != nil || len(b) == 0 {
			return nil, bad("The picture could not be read.")
		}
		if len(b) > 800<<10 {
			return nil, badField(what, "The picture is larger than 800 KB. Use a smaller one.")
		}
		c, kind, err := image.DecodeConfig(bytes.NewReader(b))
		if err != nil || kind != "png" && kind != "jpeg" {
			return nil, badField(what, "Use a PNG or JPEG picture.")
		}
		if c.Width > 3000 || c.Height > 3000 || c.Width < 16 || c.Height < 16 {
			return nil, badField(what, "Use a picture between 16 and 3000 pixels.")
		}
		pic, mime = b, "image/"+kind
	}
	if _, err := s.DB.Sys.Exec(r.Context(), "UPDATE brands SET "+what+"=$2,"+what+"_mime=$3,version=version+1 WHERE company_id IS NOT DISTINCT FROM nullif($1::bigint,0)", company, pic, mime); err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "brand", what, M{"bytes": len(pic)})
	s.brandChanged(company)
	return s.brandPage(r.Context(), company)
}

// hostCheck asks the address itself. Only our own server knows the right answer.
func (s *Server) hostCheck(r *http.Request, id *Ident) (any, error) {
	if !s.limits.ok("host:"+itoa(id.Company), 20, 10*time.Minute) {
		return nil, &Err{429, "slow_down", "Too many checks. Wait a few minutes and try again.", ""}
	}
	b, err := s.readLook(r.Context(), "b.company_id=$1", id.Company)
	if err != nil || b.Host == "" {
		return nil, bad("Enter and save the address first.")
	}
	ctx, stop := context.WithTimeout(r.Context(), 20*time.Second)
	defer stop()
	code, reply, err := s.Out.Do(ctx, "GET", s.scheme()+"://"+b.Host+"/brand-host?domain="+b.Host, nil, "")
	var x struct{ Proof string }
	json.Unmarshal(reply, &x)
	ok := err == nil && code == 200 && hmac.Equal([]byte(x.Proof), []byte(s.proofOf(b.Host)))
	if _, e := s.DB.Sys.Exec(r.Context(), "UPDATE brands SET host_ok_at=CASE WHEN $2 THEN now() END WHERE id=$1", b.ID, ok); e != nil {
		return nil, e
	}
	s.brandChanged(id.Company)
	why := ""
	switch {
	case ok:
	case err != nil:
		why = "The address does not answer yet. A new entry at your domain provider can take a few hours."
	default:
		why = "The address answers, but it is another server. Check the entry at your domain provider."
	}
	return M{"ok": ok, "why": why}, nil
}
