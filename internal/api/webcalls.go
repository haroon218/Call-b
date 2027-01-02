package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/haroon218/call-b/internal/provision"
	"github.com/haroon218/call-b/internal/safe"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// Calls from a website. A visitor presses a button, the browser becomes a phone for this one call, and the call goes where the company wants:
// a queue, a call flow, a person or the AI. What the visitor types about themselves is shown to the agent, but it proves nothing.

//go:embed webcall.js
var lineScript string

//go:embed webcall.html
var linePage string
var lineTmpl = template.Must(template.New("webcall").Parse(linePage))

func lineResources() {
	list := func(l ...string) []string { return l }
	define(&Resource{Name: "web_lines", Module: "calls", Label: "Website calls", One: "call button", Table: "web_lines", View: "telephony.view", Edit: "telephony.edit", Search: list("name"), Order: "t.name", Empty: "Let visitors of your website talk to your team with one press, without a phone.",
		Extra: "t.public_id,t.seen_at,t.secret_enc<>'' AS secret_set,(SELECT count(*) FROM web_calls v WHERE v.line_id=t.id AND v.call_id IS NOT NULL AND v.created_at>now()-interval '30 days') AS calls_30d,(SELECT count(*) FROM web_calls v JOIN calls c ON c.id=v.call_id WHERE v.line_id=t.id AND c.ended_at IS NULL) AS live",
		Fields: []Field{f("name", "Name", "text").R().L(), f("domains", "Websites", "tags").D([]string{}).L().H("For example shop.example.com. A *. in front covers all names below it."), f("enabled", "On", "bool").D(true).L(), f("button", "Show the button by itself", "bool").D(true),
			f("title", "Title", "text"), f("welcome", "First words", "long").D("Talk to us right here. You need no phone, and it costs you nothing."), f("away", "When it is closed", "long").D("We are closed at the moment. Leave your number, and we call you back."), f("notice", "Note before the call", "long").H("For example that calls are recorded."),
			f("accent", "Colour", "text"), f("look", "Look", "enum").E("auto", "light", "dark").D("auto"), f("side", "Side", "enum").E("right", "left").D("right"), f("label", "Words on the button", "text").D("Call us"), f("gap_side", "Distance from the side", "int").D(20).B(0, 200), f("gap_bottom", "Distance from the bottom", "int").D(20).B(0, 300), f("phones", "Show on phones", "bool").D(true),
			f("only_on", "Only on these pages", "tags").D([]string{}), f("not_on", "Not on these pages", "tags").D([]string{}), f("ask", "Ask for", "tags").D([]string{"name"}), f("must", "They must give", "tags").D([]string{"name"}), f("topics", "What is it about", "json").D([]any{}),
			f("dest_type", "Calls go to", "enum").E("queue", "flow", "extension", "group", "room", "ai").L(), f("dest_id", "Destination", "int"), f("schedule_id", "Opening hours", "ref").To("schedules"), f("closed", "Outside the hours", "enum").E("callback", "message", "hide").D("callback"), f("call_back", "Who calls back", "enum").E("person", "queue").D("person"),
			f("max_calls", "Calls at the same time", "int").D(5).B(1, 500), f("max_minutes", "Longest call (minutes)", "int").D(60).B(1, 600), f("rate", "Ask for stars after the call", "bool").D(true), f("chat_id", "Website chat", "ref").To("web_chats"), f("account", "In the customer account", "bool").D(false)},
		Before: lineCheck, After: func(h *hook) error {
			if v, _ := h.Vals["account"].(bool); v { // one button for the account
				_, err := h.Tx.Exec(h.R.Context(), "UPDATE web_lines SET account=false WHERE id<>$1 AND account", h.Row)
				return err
			}
			return nil
		},
		Done: func(h *hook) error { h.S.lineCache.Clear(); h.S.webCache.Clear(); return nil }})
}

type lineTopic struct {
	Name  string `json:"name"`
	Queue int64  `json:"queue_id,omitempty"`
}

func lineCheck(h *hook) error {
	ctx := h.R.Context()
	if err := webCheck(h); err != nil { // websites, pages, colour
		return err
	}
	for k, n := range map[string]int{"notice": 500, "title": 60, "label": 40} {
		if v, ok := h.Vals[k].(string); ok && len([]rune(v)) > n {
			return badField(k, fmt.Sprintf("Write at most %d characters.", n))
		}
	}
	var ask, must []string
	was := func(key string, to *[]string) error {
		if raw, ok := h.Vals[key].(string); ok {
			return json.Unmarshal([]byte(raw), to)
		} else if h.New {
			*to = []string{"name"}
			return nil
		}
		return h.Tx.QueryRow(ctx, "SELECT "+key+" FROM web_lines WHERE id=$1", h.Row).Scan(to)
	}
	if was("ask", &ask) != nil || slices.ContainsFunc(ask, func(x string) bool { return x != "name" && x != "email" && x != "phone" }) {
		return badField("ask", "Choose from name, email and phone.")
	}
	if was("must", &must) != nil || slices.ContainsFunc(must, func(x string) bool { return !slices.Contains(ask, x) }) {
		return badField("must", "What they must give has to be asked for too.")
	}
	if raw, ok := h.Vals["topics"].(string); ok {
		var l []lineTopic
		if json.Unmarshal([]byte(raw), &l) != nil || len(l) > 12 {
			return badField("topics", "Use at most 12 topics.")
		}
		seen := map[string]bool{}
		for i := range l {
			l[i].Name = strings.TrimSpace(clean(l[i].Name))
			if n := len([]rune(l[i].Name)); n == 0 || n > 60 || seen[strings.ToLower(l[i].Name)] {
				return badField("topics", "Give every topic a name of its own, up to 60 letters.")
			}
			seen[strings.ToLower(l[i].Name)] = true
			if l[i].Queue != 0 {
				var ok bool
				if h.Tx.QueryRow(ctx, "SELECT true FROM queues WHERE id=$1", l[i].Queue).Scan(&ok); !ok {
					return badField("topics", "The queue of “"+l[i].Name+"” does not exist.")
				}
			}
		}
		if l == nil {
			l = []lineTopic{}
		}
		b, _ := json.Marshal(l)
		h.Vals["topics"] = string(b)
	}
	if v := h.str("chat_id"); v != "" {
		var other string
		if h.Tx.QueryRow(ctx, "SELECT name FROM web_lines WHERE chat_id=$1::text::bigint AND id<>$2", v, h.Row).Scan(&other); other != "" {
			return badField("chat_id", "This chat already has the button “"+other+"”.")
		}
	}
	h.together("web_lines", "dest_type", "dest_id")
	t, has := h.Vals["dest_type"].(string)
	if d := h.str("dest_id"); has && t != "" {
		tbl := map[string]string{"flow": "flows", "queue": "queues", "extension": "extensions", "group": "ring_groups", "room": "conference_rooms", "ai": phoneAgents}[t]
		var ok bool
		if h.Tx.QueryRow(ctx, "SELECT true FROM "+tbl+" WHERE id=$1::text::bigint", d).Scan(&ok); !ok {
			return badField("dest_id", "Choose where the calls go.")
		}
	} else if h.New || has {
		return badField("dest_type", "Choose where the calls go.")
	}
	return nil
}

type webLine struct {
	ID, Company                                                                                           int64
	Public, Name, Title, Welcome, Away, Notice, Accent, Look, Side, Label, Closed, CallBack, Secret, Type string
	GapSide, GapBottom, Max                                                                               int
	Phones, Button, Rate                                                                                  bool
	Domains, OnlyOn, NotOn, Ask, Must                                                                     []string
	Topics                                                                                                []lineTopic
	Schedule, Chat, Dest                                                                                  *int64
	at                                                                                                    time.Time
}

func (s *Server) webLine(ctx context.Context, public string) (*webLine, error) {
	if v, ok := s.lineCache.Load(public); ok && time.Since(v.(*webLine).at) < 20*time.Second {
		return v.(*webLine), nil
	}
	x := &webLine{Public: public, at: time.Now()}
	var enc string
	err := s.DB.Sys.QueryRow(ctx, `SELECT t.id,t.company_id,t.name,t.title,t.welcome,t.away,t.notice,t.accent,t.look,t.side,t.label,t.closed,t.call_back,t.secret_enc,coalesce(t.dest_type,''),t.gap_side,t.gap_bottom,t.max_calls,t.phones,t.button,t.rate,t.domains,t.only_on,t.not_on,t.ask,t.must,t.topics,t.schedule_id,t.chat_id,t.dest_id
		FROM web_lines t JOIN companies c ON c.id=t.company_id AND c.status<>'suspended' AND 'calls'=ANY(c.modules) WHERE t.public_id=$1 AND t.enabled`, public).
		Scan(&x.ID, &x.Company, &x.Name, &x.Title, &x.Welcome, &x.Away, &x.Notice, &x.Accent, &x.Look, &x.Side, &x.Label, &x.Closed, &x.CallBack, &enc, &x.Type, &x.GapSide, &x.GapBottom, &x.Max, &x.Phones, &x.Button, &x.Rate, &x.Domains, &x.OnlyOn, &x.NotOn, &x.Ask, &x.Must, &x.Topics, &x.Schedule, &x.Chat, &x.Dest)
	if err != nil {
		return nil, err
	}
	if enc != "" {
		if x.Secret, err = s.Box.Open(enc); err != nil {
			return nil, err
		}
	}
	s.lineCache.Store(public, x)
	return x, nil
}

func (s *Server) lineColours(ctx context.Context, x *webLine) (light, dark, title, by string) {
	b := s.brand(ctx, x.Company)
	accent := first(x.Accent, first(b.Accent, usualAccent))
	if !b.White {
		by = s.brand(ctx, 0).Name
	}
	return readable(accent, "#ffffff", "#000000"), readable(accent, "#1b2436", "#ffffff"), first(x.Title, b.Customer), by
}

// lineFile is the script for the website: the button and the window around our page.
func (s *Server) lineFile(w http.ResponseWriter, r *http.Request) error {
	h := w.Header()
	h.Set("Content-Type", "text/javascript; charset=utf-8")
	h.Set("Cache-Control", "public, max-age=60")
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	h.Set("Access-Control-Allow-Origin", "*")
	public, ok := strings.CutSuffix(r.PathValue("file"), ".js")
	x, err := s.webLine(r.Context(), public)
	if !ok || errors.Is(err, pgx.ErrNoRows) {
		io.WriteString(w, "/* This button is switched off. */")
		return nil
	} else if err != nil {
		return err
	}
	if from, err := url.Parse(r.Referer()); err == nil && (&site{Domains: x.Domains}).owns(from.Host) {
		s.DB.Sys.Exec(r.Context(), "UPDATE web_lines SET seen_at=now() WHERE id=$1 AND (seen_at IS NULL OR seen_at<now()-interval '10 minutes')", x.ID)
	}
	light, dark, title, _ := s.lineColours(r.Context(), x)
	open := s.isOpen(r.Context(), x.Company, x.Schedule)
	j, _ := json.Marshal(M{"id": x.Public, "url": s.Cfg.PublicURL + "/call/" + x.Public, "title": title, "light": light, "dark": dark, "look": x.Look, "side": x.Side, "label": x.Label, "gx": x.GapSide, "gy": x.GapBottom, "phones": x.Phones, "only": x.OnlyOn, "not": x.NotOn, "button": x.Button && (open || x.Closed != "hide"), "sites": x.Domains})
	_, err = io.WriteString(w, strings.Replace(lineScript, "__CONFIG__", string(j), 1))
	return err
}

// lineFull is the page with the call: inside the window on a website, or opened by a link or a QR code.
func (s *Server) lineFull(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	preview := r.PathValue("public") == "preview" // the panel sends the settings itself
	x, err := &webLine{Look: "auto"}, error(nil)
	if !preview {
		x, err = s.webLine(ctx, r.PathValue("public"))
	}
	if err != nil {
		return notFound()
	}
	h, sites := w.Header(), []string{"'self'"}
	domains := x.Domains
	if x.Chat != nil {
		var more []string
		s.DB.Sys.QueryRow(ctx, "SELECT domains FROM web_chats WHERE id=$1", *x.Chat).Scan(&more)
		domains = append(slices.Clone(domains), more...)
	}
	for _, d := range domains {
		for _, v := range []string{d, map[bool]string{true: "www." + d}[!strings.HasPrefix(d, "*.") && !strings.HasPrefix(d, "www.")], strings.TrimPrefix(d, "*.")} {
			if v != "" && siteHost.MatchString(v) {
				if !strings.Contains(v, ":") {
					sites = append(sites, "https://"+v+":*", "http://"+v+":*")
				}
				sites = append(sites, "https://"+v, "http://"+v)
			}
		}
	}
	// A visitor who opens the page by itself is not in a frame at all.
	if r.URL.Query().Get("in") == "" {
		sites = []string{"'none'"}
	}
	h.Del("X-Frame-Options")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Permissions-Policy", "microphone=(self), camera=(), geolocation=()")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; connect-src 'self' ws: wss:; img-src 'self' https: data:; media-src 'self' blob: data:; base-uri 'none'; form-action 'none'; frame-ancestors "+strings.Join(sites, " "))
	if preview {
		return s.linePageOut(w, r, x, M{"preview": true, "light": usualAccent, "dark": usualAccent, "title": "", "ask": []string{}, "must": []string{}, "topics": []string{}, "open": true, "framed": true})
	}
	who := M{}
	if _, g := s.acctOf(r, x.Company); g != nil {
		who = M{"name": g.Name, "email": g.Email, "phone": g.Phone, "sure": true}
	}
	c := s.lineConfig(ctx, x)
	c["who"], c["framed"] = who, r.URL.Query().Get("in") != ""
	return s.linePageOut(w, r, x, c)
}

func (s *Server) lineConfig(ctx context.Context, x *webLine) M {
	light, dark, title, by := s.lineColours(ctx, x)
	topics := []string{}
	for _, t := range x.Topics {
		topics = append(topics, t.Name)
	}
	return M{"id": x.Public, "title": title, "welcome": x.Welcome, "away": x.Away, "notice": x.Notice, "look": x.Look, "light": light, "dark": dark, "ask": x.Ask, "must": x.Must, "topics": topics, "open": s.isOpen(ctx, x.Company, x.Schedule), "closed": x.Closed, "rate": x.Rate, "by": by, "label": x.Label}
}

func (s *Server) linePageOut(w http.ResponseWriter, r *http.Request, x *webLine, c M) error {
	icon := ""
	if x.Company != 0 {
		icon = s.brand(r.Context(), x.Company).Icon
	}
	j, _ := json.Marshal(c)
	return lineTmpl.Execute(w, M{"Title": c["title"], "Icon": icon, "Config": string(j), "Look": x.Look, "Light": template.CSS(fmt.Sprint(c["light"])), "Dark": template.CSS(fmt.Sprint(c["dark"]))})
}

type lineSaid struct {
	ID    int64  `json:"id"`
	Key   string `json:"key"`
	Name  string `json:"name"`
	Phone string `json:"phone"`
	Email string `json:"email"`
	Topic string `json:"topic"`
	Note  string `json:"note"`
	Page  string `json:"page"`
	Title string `json:"title"`
	Trap  string `json:"company"` // people do not see this field
	Stars int    `json:"stars"`
	Width int    `json:"w"`
	Chat  *struct {
		ID    string `json:"id"`
		Token string `json:"t"`
	} `json:"chat"`
	Who *struct {
		User  string `json:"user"`
		Email string `json:"email"`
		Phone string `json:"phone"`
		Name  string `json:"name"`
		Sign  string `json:"signature"`
	} `json:"who"`
}

// lineAct is what our own page asks. The window on a foreign website asks nothing itself, so only our own address is let in.
func (s *Server) lineAct(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	w.Header().Set("Cache-Control", "no-store")
	x, err := s.webLine(ctx, r.PathValue("public"))
	if errors.Is(err, pgx.ErrNoRows) {
		return &Err{410, "off", "This button is switched off.", ""}
	} else if err != nil {
		return err
	}
	from, err := url.Parse(r.Header.Get("Origin"))
	ours, _ := url.Parse(s.site(x.Company))
	main, _ := url.Parse(s.Cfg.PublicURL)
	if err != nil || from.Host == "" || from.Host != ours.Host && from.Host != main.Host && from.Host != r.Host {
		return &Err{403, "wrong_site", "Open the call window from the website.", ""}
	}
	if robotAgent.MatchString(r.UserAgent()) || !s.limits.ok("line:"+s.ip(r), 240, time.Minute) {
		return &Err{429, "slow_down", "Too many requests. Try again in a minute.", ""}
	}
	var in lineSaid
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<10))
	if err != nil || json.Unmarshal(raw, &in) != nil {
		return bad("This could not be read.")
	}
	var out any
	switch act := r.PathValue("act"); act {
	case "start":
		out, err = s.lineStart(r, x, &in)
	case "callback":
		out, err = s.lineBack(r, x, &in)
	case "state", "rate", "bye":
		var call *int64
		var open bool
		sum := sha256.Sum256([]byte(in.Key))
		if err = s.DB.Sys.QueryRow(ctx, "SELECT call_id,open FROM web_calls WHERE id=$1 AND line_id=$2 AND key_hash=$3 AND created_at>now()-interval '1 day'", in.ID, x.ID, sum[:]).Scan(&call, &open); err != nil {
			return notFound()
		}
		switch act {
		case "state":
			v, live := s.PBX.WebState(in.ID)
			if live == 0 && call == nil && open {
				v.Status = "calling" // the browser is on its way
			}
			if live == 0 && call != nil { // a call that was over before the browser asked again
				s.DB.Sys.QueryRow(ctx, "SELECT connected_at IS NOT NULL FROM calls WHERE id=$1", *call).Scan(&v.Talked)
			}
			var camera string
			if live != 0 && call != nil { // the person on the phone asked to see something
				s.DB.Sys.QueryRow(ctx, "SELECT token FROM video_rooms WHERE call_id=$1 AND kind='call' AND enabled AND ends_at>now() ORDER BY id DESC LIMIT 1", *call).Scan(&camera)
				if camera != "" {
					camera = s.videoURL(x.Company, camera)
				}
			}
			out = struct {
				pbx.WebState
				Camera string `json:"camera,omitempty"`
			}{v, camera}
		case "bye": // the visitor changed their mind before the call began
			if call == nil && open {
				s.PBX.WebOver(in.ID)
			}
		case "rate":
			if in.Stars < 1 || in.Stars > 5 || !x.Rate {
				return badField("stars", "Choose one to five stars.")
			}
			var dir, fromN, to string
			if call == nil {
				return notFound()
			}
			if e := s.DB.Sys.QueryRow(ctx, "UPDATE calls SET rating=$2,rating_of=5 WHERE id=$1 AND rating IS NULL AND connected_at IS NOT NULL RETURNING direction,from_number,to_number", *call, in.Stars).Scan(&dir, &fromN, &to); e == nil {
				s.Emit(x.Company, "call.rated", M{"id": *call, "from": fromN, "to": to, "direction": dir, "rating": in.Stars, "of": 5})
			} else if !db.NotFound(e) {
				return e
			}
		}
	default:
		return notFound()
	}
	if err != nil {
		return err
	}
	if out == nil {
		w.WriteHeader(204)
		return nil
	}
	writeJSON(w, 200, out)
	return nil
}

// linePerson checks what the visitor typed, and finds out what is proved.
func (s *Server) linePerson(r *http.Request, x *webLine, in *lineSaid, mustPhone bool) (proved string, sure bool, contact, conv *int64, err error) {
	ctx := r.Context()
	in.Name, in.Email, in.Phone, in.Topic = cutRunes(plainName(in.Name), 100), strings.ToLower(strings.TrimSpace(clean(in.Email))), strings.TrimSpace(clean(in.Phone)), strings.TrimSpace(clean(in.Topic))
	country := s.countryOf(ctx, x.Company)
	if w := in.Who; w != nil && w.Sign != "" { // the website vouches for who it is
		w.User, w.Email, w.Phone = strings.TrimSpace(clean(w.User)), strings.TrimSpace(clean(w.Email)), strings.TrimSpace(clean(w.Phone))
		if x.Secret == "" || w.User+w.Email+w.Phone == "" || !hmac.Equal([]byte(secure.HMACHex(x.Secret, []byte(w.User+"\n"+w.Email+"\n"+w.Phone))), []byte(strings.ToLower(w.Sign))) {
			return "", false, nil, nil, &Err{403, "bad_signature", "The signature is wrong.", ""}
		}
		proved, in.Name, in.Email, in.Phone = "signature", first(plainName(w.Name), in.Name), first(strings.ToLower(w.Email), in.Email), first(w.Phone, in.Phone)
		sure = w.Phone != ""
		if w.Email+w.Phone != "" {
			id, _, e := s.lead(ctx, x.Company, "call", leadIn{Name: in.Name, Phone: w.Phone, Email: strings.ToLower(w.Email)})
			if e != nil {
				slog.Warn("website call", "err", e)
			} else {
				contact = &id
			}
		}
	} else if _, g := s.acctOf(r, x.Company); g != nil {
		proved, contact, in.Name, in.Email, in.Phone = "account", &g.Main, g.Name, first(g.Email, in.Email), first(g.Phone, in.Phone)
		sure = g.Phone != ""
	}
	if in.Chat != nil && x.Chat != nil {
		if c, e := s.webChat(ctx, in.Chat.ID); e == nil && c.Company == x.Company && c.ID == *x.Chat {
			if p := s.webWho(ctx, c, in.Chat.Token); p != nil && p.Conv != nil {
				conv = p.Conv
				if proved == "" {
					proved, in.Name, in.Email, in.Phone = "chat", first(in.Name, p.Name), first(in.Email, p.Email), first(in.Phone, p.Phone)
					var phone string
					s.DB.Sys.QueryRow(ctx, "SELECT contact_id,coalesce(context->'proved'->>'phone','') FROM conversations WHERE id=$1", *conv).Scan(&contact, &phone)
					if p.Signed != "" { // the website vouched for them in the chat
						if proved = "signature"; phone != "" {
							in.Phone, sure = "+"+phone, true
						}
					}
				}
			}
		}
	}
	if in.Phone != "" {
		if in.Phone = NormPhone(in.Phone, country); len(in.Phone) < 7 || len(in.Phone) > 15 {
			return "", false, nil, nil, badField("phone", "This is not a phone number.")
		}
	} else if mustPhone {
		return "", false, nil, nil, badField("phone", "Enter the number that we should call.")
	}
	if in.Email != "" && !webMail.MatchString(in.Email) {
		return "", false, nil, nil, badField("email", "This is not an email address.")
	}
	for _, k := range x.Must {
		if v := map[string]string{"name": in.Name, "phone": in.Phone, "email": in.Email}[k]; v == "" && proved != "signature" && proved != "account" && !(mustPhone && k == "email") {
			return "", false, nil, nil, badField(k, map[string]string{"name": "Tell us your name.", "phone": "Tell us your phone number.", "email": "Tell us your email address."}[k])
		}
	}
	if len(x.Topics) > 0 && !slices.ContainsFunc(x.Topics, func(t lineTopic) bool { return t.Name == in.Topic }) {
		return "", false, nil, nil, badField("topic", "Choose what it is about.")
	} else if len(x.Topics) == 0 {
		in.Topic = ""
	}
	return
}

func (x *webLine) queue(topic string) *int64 {
	for _, t := range x.Topics {
		if t.Name == topic && t.Queue != 0 {
			return &t.Queue
		}
	}
	return nil
}

func lineWhere(in *lineSaid) (page, title string) {
	if u, err := url.Parse(in.Page); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
		page = cutRunes(clean(u.Host+u.Path), 300) // without what stands behind the ?, that may be private
	}
	return page, cutRunes(clean(in.Title), 150)
}

func (s *Server) lineStart(r *http.Request, x *webLine, in *lineSaid) (any, error) {
	ctx := r.Context()
	if in.Trap != "" || !s.limits.ok("linestart:"+s.ip(r), 20, 10*time.Minute) {
		return nil, &Err{429, "slow_down", "Too many calls from here. Try again in a few minutes.", ""}
	}
	if !s.isOpen(ctx, x.Company, x.Schedule) {
		return nil, &Err{409, "closed", x.Away, ""}
	}
	proved, sure, contact, conv, err := s.linePerson(r, x, in, false)
	if err != nil {
		return nil, err
	}
	if s.PBX.WebLoad(x.ID) >= x.Max {
		return nil, &Err{409, "busy", "All lines are busy. Try again in a few minutes, or leave your number.", ""}
	}
	// Somebody who starts many calls and never talks must not fill the phone system with sign-ins.
	var waiting int
	s.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM web_calls WHERE line_id=$1 AND open AND call_id IS NULL", x.ID).Scan(&waiting)
	if waiting >= x.Max+20 {
		return nil, &Err{409, "busy", "All lines are busy. Try again in a few minutes, or leave your number.", ""}
	}
	page, title := lineWhere(in)
	device, browser := deviceOf(r.UserAgent(), in.Width)
	key, pass := secure.Token(24), secure.Token(24)
	sum := sha256.Sum256([]byte(key))
	var id int64
	if err = s.DB.Sys.QueryRow(ctx, `INSERT INTO web_calls(company_id,line_id,key_hash,name,phone,email,topic,queue_id,page,page_title,proved,contact_id,conversation_id,device,browser,ip,phone_ok) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17) RETURNING id`,
		x.Company, x.ID, sum[:], in.Name, in.Phone, in.Email, in.Topic, x.queue(in.Topic), page, title, proved, contact, conv, device, browser, s.ip(r), sure).Scan(&id); err != nil {
		return nil, err
	}
	ep := pbx.WebEndpoint(id)
	if err = provision.Web(ctx, s.DB.Sys, x.Company, ep, in.Name, in.Phone, pass); err != nil {
		return nil, err
	}
	return M{"id": id, "key": key, "user": ep, "password": pass, "realm": provision.Realm, "ice": s.ice(ep)}, nil
}

// ice is how a browser finds its way through a firewall. With a secret, every caller gets a sign-in of their own for a few hours.
func (s *Server) ice(who string) []M {
	l := []M{}
	if s.Cfg.StunServer != "" {
		l = append(l, M{"urls": "stun:" + s.Cfg.StunServer})
	}
	if s.Cfg.TurnServer != "" {
		user, pass := s.Cfg.TurnUser, s.Cfg.TurnPass
		if s.Cfg.TurnSecret != "" {
			user = fmt.Sprintf("%d:%s", time.Now().Add(12*time.Hour).Unix(), who)
			m := hmac.New(sha1.New, []byte(s.Cfg.TurnSecret))
			m.Write([]byte(user))
			pass = base64.StdEncoding.EncodeToString(m.Sum(nil))
		}
		l = append(l, M{"urls": "turn:" + s.Cfg.TurnServer, "username": user, "credential": pass})
	}
	return l
}

// lineBack writes down that somebody wants to be called.
func (s *Server) lineBack(r *http.Request, x *webLine, in *lineSaid) (any, error) {
	ctx := r.Context()
	if in.Trap != "" || !s.limits.ok("lineback:"+s.ip(r), 5, time.Hour) || !s.limits.ok(fmt.Sprint("lineback:", x.ID), 100, time.Hour) {
		return nil, &Err{429, "slow_down", "Too many requests. Try again later.", ""}
	}
	if x.Closed != "callback" {
		return nil, notFound()
	}
	_, _, contact, _, err := s.linePerson(r, x, in, true)
	if err != nil {
		return nil, err
	}
	if !s.limits.ok(fmt.Sprint("lineback:", x.Company, ":", in.Phone), 3, 24*time.Hour) { // nobody can have a stranger called again and again
		return M{"ok": true}, nil
	}
	if contact == nil {
		id, _, err := s.lead(ctx, x.Company, "call", leadIn{Name: in.Name, Phone: "+" + in.Phone})
		if err != nil {
			return nil, err
		}
		contact = &id
	}
	due, tz := time.Now(), ""
	if x.Schedule != nil {
		var weekly map[string][][2]string
		var special []string
		if s.DB.Sys.QueryRow(ctx, "SELECT timezone,weekly,special_days(schedules) FROM schedules WHERE id=$1", *x.Schedule).Scan(&tz, &weekly, &special) == nil && !pbx.IsOpen(due, tz, weekly, special) {
			if n := hours.New(tz, weekly, special).Next(due); !n.IsZero() {
				due = n
			}
		}
	}
	queue := x.queue(in.Topic)
	if queue == nil && x.Type == "queue" {
		queue = x.Dest
	}
	if c := s.countryOf(ctx, x.Company); x.CallBack != "queue" || c == "" || !strings.HasPrefix(in.Phone, c) {
		queue = nil // a person looks at it first
	}
	page, _ := lineWhere(in)
	note := "From the website"
	for _, v := range []string{in.Topic, cutRunes(strings.TrimSpace(clean(in.Note)), 300)} {
		if v != "" {
			note += ". " + v
		}
	}
	if page != "" {
		note += " (" + page + ")"
	}
	err = s.DB.Tenant(ctx, x.Company, func(tx pgx.Tx) error {
		t, err := tx.Exec(ctx, "UPDATE callbacks SET note=$2,due_at=least(due_at,$3),contact_id=coalesce(contact_id,$4) WHERE phone=$1 AND status='pending'", in.Phone, note, due, contact)
		if err != nil || t.RowsAffected() > 0 {
			return err
		}
		_, err = tx.Exec(ctx, "INSERT INTO callbacks(company_id,queue_id,phone,contact_id,due_at,note) VALUES($1,$2,$3,$4,$5,$6)", x.Company, queue, in.Phone, contact, due, note)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.changed("callbacks", x.Company)
	s.Emit(x.Company, "call.callback", M{"phone": in.Phone, "name": in.Name, "contact_id": *contact, "topic": in.Topic, "note": note, "due_at": due})
	return M{"ok": true}, nil
}

// ── during and after the call ──

// WebArrived finds out whom the visitor may be. What they typed never opens the data of a customer: the agent only gets a hint.
func (s *Server) WebArrived(w *pbx.WebCall, company int64) {
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if w.Contact != 0 {
		s.DB.Sys.QueryRow(ctx, "SELECT name FROM contacts WHERE id=$1 AND company_id=$2", w.Contact, company).Scan(&w.Who)
		return
	}
	if w.Phone+w.Email == "" {
		return
	}
	if s.DB.Sys.QueryRow(ctx, "SELECT id,name FROM contacts WHERE company_id=$1 AND ($2<>'' AND lower(email)=$2 OR $3<>'' AND phone_norm=$3) ORDER BY id LIMIT 1", company, w.Email, w.Phone).Scan(&w.Maybe, &w.Looks) == nil {
		return
	}
	phone := w.Phone
	if phone != "" {
		phone = "+" + phone
	}
	if id, _, err := s.lead(ctx, company, "call", leadIn{Name: w.Who, Phone: phone, Email: w.Email}); err != nil {
		slog.Warn("website call", "err", err)
	} else {
		w.Contact = id
	}
}

// WebEnded writes the call into the chat that it came from.
func (s *Server) WebEnded(call int64, w *pbx.WebCall, company int64, result string, talk int, user int64) {
	go func() {
		defer safe.Catch()
		ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		answered := result == "answered" || talk > 0
		text := "Missed call from the chat"
		if answered {
			text = "Call from the chat, " + mmss(talk)
		}
		var who any
		if user != 0 {
			who = user
		}
		media, _ := json.Marshal(M{"call_id": call, "result": result, "answered": answered, "seconds": talk})
		t, err := s.DB.Sys.Exec(ctx, "INSERT INTO messages(company_id,conversation_id,direction,kind,body,external_id,media,user_id) VALUES($1,$2,'in','call',$3,$4,$5,$6) ON CONFLICT DO NOTHING", company, w.Conv, text, fmt.Sprintf("call:%d", call), media, who)
		if err != nil || t.RowsAffected() == 0 {
			return
		}
		s.DB.Sys.Exec(ctx, "UPDATE conversations SET last_text=$2,last_at=now(),unread=unread+$3 WHERE id=$1", w.Conv, text, map[bool]int{false: 1}[answered])
		s.Hub.ToPerm(company, "inbox.view", "inbox", M{"id": w.Conv, "direction": "in", "text": text})
	}()
}

// webCallTick takes sign-ins away that nobody used, and forgets where old calls came from.
func (s *Server) webCallTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT id FROM web_calls WHERE open AND created_at<now()-interval '3 minutes' AND (call_id IS NULL OR EXISTS (SELECT 1 FROM calls c WHERE c.id=call_id AND c.ended_at IS NOT NULL)) LIMIT 200")
	if err != nil {
		return
	}
	ids, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, id := range ids {
		s.PBX.WebOver(id)
	}
	s.DB.Sys.Exec(ctx, "DELETE FROM web_calls WHERE call_id IS NULL AND NOT open AND created_at<now()-interval '1 day'")
	s.DB.Sys.Exec(ctx, "UPDATE web_calls SET ip='' WHERE ip<>'' AND created_at<now()-interval '30 days'")
}

func (s *Server) lineRoutes() {
	s.public("GET /webcall/{file}", s.lineFile)
	s.public("POST /webcall/{public}/{act}", s.lineAct)
	s.public("GET /call/{public}", s.lineFull)
	s.handle("POST /api/web-lines/{id}/secret", "telephony.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		key := secure.Token(24)
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			t, err := tx.Exec(r.Context(), "UPDATE web_lines SET secret_enc=$2 WHERE id=$1", n, s.Box.Seal(key))
			if err == nil && t.RowsAffected() == 0 {
				err = notFound()
			}
			return err
		})
		if err != nil {
			return nil, err
		}
		s.lineCache.Clear()
		s.audit(r, id, "made a new secret", "web_lines", n, nil)
		return M{"secret": key}, nil
	})
	// The preview in the panel shows settings that are not saved yet.
	s.handle("POST /api/web-lines/preview", "telephony.view", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			Title, Welcome, Away, Notice, Accent, Look, Label, Closed string
			Ask, Must                                                 []string
			Topics                                                    []lineTopic
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Accent != "" && !hexColor.MatchString(in.Accent) {
			in.Accent = ""
		}
		x := &webLine{Company: id.Company, Title: in.Title, Welcome: in.Welcome, Away: in.Away, Notice: in.Notice, Accent: in.Accent, Look: in.Look, Label: in.Label, Closed: in.Closed, Ask: in.Ask, Must: in.Must, Topics: in.Topics}
		return s.lineConfig(r.Context(), x), nil
	})
	// The agent has heard who it is: the call belongs to this contact.
	s.handle("POST /api/calls/{id}/contact", "agent.use|calls.view", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Contact int64 `json:"contact_id"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if !id.Can("contacts.view") {
			return nil, forbidden()
		}
		ctx, name := r.Context(), ""
		var conv *int64
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			var agent *int64
			if err := tx.QueryRow(ctx, "SELECT agent_id,conversation_id FROM calls WHERE id=$1", n).Scan(&agent, &conv); err != nil {
				return err
			}
			if (agent == nil || *agent != id.User) && !id.Can("calls.view") {
				return forbidden()
			}
			if err := tx.QueryRow(ctx, "SELECT name FROM contacts WHERE id=$1", in.Contact).Scan(&name); db.NotFound(err) {
				return badField("contact_id", "This contact does not exist.")
			} else if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "UPDATE calls SET contact_id=$2 WHERE id=$1", n, in.Contact); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "UPDATE web_calls SET contact_id=$2 WHERE call_id=$1", n, in.Contact)
			return err
		})
		if err != nil {
			return nil, err
		}
		s.PBX.SetContact(id.Company, n, in.Contact, name)
		s.audit(r, id, "set the contact", "calls", n, M{"contact": name})
		return M{"name": name}, nil
	})
}

// ── report ──

func lineReport(sp span, one, list query, grid func(cols, table, at, where string) string) {
	const from = " FROM web_calls v JOIN calls c ON c.id=v.call_id LEFT JOIN web_lines x ON x.id=v.line_id WHERE c.started_at>=$1 AND c.started_at<$2 AND c.ended_at IS NOT NULL "
	const sums = "count(*) AS calls,count(c.connected_at) AS talked,count(*) FILTER (WHERE c.connected_at IS NULL) AS missed,coalesce(avg(c.wait_seconds) FILTER (WHERE c.connected_at IS NOT NULL),0)::int AS wait,coalesce(avg(c.talk_seconds) FILTER (WHERE c.connected_at IS NOT NULL),0)::int AS talk,round(avg(c.rating::numeric*5/nullif(c.rating_of,0)),1)::float8 AS stars"
	one("totals", "SELECT "+sums+",count(DISTINCT v.contact_id) AS contacts,count(*) FILTER (WHERE v.proved<>'') AS proved,(SELECT count(*) FROM web_calls z WHERE z.created_at>=$1 AND z.created_at<$2 AND z.call_id IS NULL) AS stopped"+from, sp.from, sp.to)
	list("series", grid("count(x.id) FILTER (WHERE x.connected_at IS NOT NULL) AS talked,count(x.id) FILTER (WHERE x.connected_at IS NULL) AS missed", "calls", "started_at", " AND x.via='web' AND x.ended_at IS NOT NULL"), sp.from, sp.to, sp.tz)
	list("rows", "SELECT coalesce(x.name,'Deleted') AS name,"+sums+from+"GROUP BY x.id,x.name ORDER BY 2 DESC LIMIT 50", sp.from, sp.to)
	list("topics", "SELECT coalesce(nullif(v.topic,''),'No topic') AS name,"+sums+from+"GROUP BY 1 ORDER BY 2 DESC LIMIT 30", sp.from, sp.to)
	list("pages", "SELECT coalesce(nullif(v.page,''),'Link or QR code') AS name,"+sums+from+"GROUP BY 1 ORDER BY 2 DESC LIMIT 20", sp.from, sp.to)
	list("devices", "SELECT coalesce(nullif(v.device,''),'Not known') AS name,count(*) AS n"+from+"GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
	list("hours", "SELECT h AS name,(SELECT count(*)"+from+"AND extract(hour FROM c.started_at AT TIME ZONE $3)=h) AS n FROM generate_series(0,23) h ORDER BY h", sp.from, sp.to, sp.tz)
}
