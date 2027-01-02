// Package api is the HTTP layer.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/haroon218/call-b/internal/safe"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/haroon218/call-b/internal/config"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hub"
	"github.com/haroon218/call-b/internal/mail"
	"github.com/haroon218/call-b/internal/outhttp"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type Server struct {
	dns                                                                                                                              mail.Resolver
	Cfg                                                                                                                              *config.Config
	DB                                                                                                                               *db.DB
	Box                                                                                                                              *secure.Box
	Hub                                                                                                                              *hub.Hub
	jwtKey                                                                                                                           []byte
	touch                                                                                                                            touched
	couponLocks                                                                                                                      [64]sync.Mutex
	limits                                                                                                                           *limiter
	idents                                                                                                                           sync.Map // user id -> cachedIdent
	siteCache                                                                                                                        sync.Map // public number -> website
	boxCache                                                                                                                         sync.Map // website -> its pop-ups
	lineCache                                                                                                                        sync.Map // public number -> call button on a website
	tgBusy                                                                                                                           sync.Map // bots that we are asking for messages right now
	webCache                                                                                                                         sync.Map // public number -> website chat
	web                                                                                                                              webLive
	looks                                                                                                                            sync.Map // company -> look
	mux                                                                                                                              *http.ServeMux
	wake                                                                                                                             chan struct{}
	kbWake                                                                                                                           chan struct{}
	shopWake, orderWake, parcelWake, caseWake, drillWake, journeyWake, callerWake, visitWake, projWake, blogWake, seoWake, checkWake chan struct{}
	mailLocks                                                                                                                        sync.Map
	mailTokens                                                                                                                       sync.Map // the sign-ins for mailboxes of Google and Microsoft
	mailWake, leadWake, calWake, ticketWake, boxWake, textWake, videoWake, billWake, smsWake, rewardWake, pushWake                   chan struct{}
	textSlots                                                                                                                        chan struct{} // calls that are written down at the same time
	tokens                                                                                                                           sync.Map      // access to Shopify shops, by address and key
	aiSlots                                                                                                                          chan struct{}
	graph                                                                                                                            *http.Client
	visits                                                                                                                           sync.Map // who of the platform is inside which company -> when it was last written down
	origins                                                                                                                          sync.Map // website -> when its permission was last checked

	hearing sync.Map     // voice messages that are being written out
	aiDown  sync.Map     // AI service -> until when it is left alone
	aiHTTP  *http.Client // for AI services of the platform

	signWays, places sync.Map // sign-in services and what they say about themselves
	keyMu            sync.Mutex

	phoneMu   sync.Mutex
	phoneBusy map[int64]int // agent -> calls at this moment
	phrases   phrases
	voices    sync.Map // the voices of each service, for a few minutes

	alertSince map[alertKey]time.Time // since when something is not normal; only alertTick uses it

	crmSlots  chan struct{}
	crmFields sync.Map // fields of other CRMs, for some minutes
	crmWake   chan struct{}
	autoWake  chan struct{}
	copyWake  chan struct{}

	PBX *pbx.Engine
	Out *outhttp.Client // for addresses that customers typed in
	// OrderDecided runs the follow-up of a result that a person set by hand.
	OrderDecided func(order int64, by string)
}

func New(cfg *config.Config, d *db.DB, box *secure.Box, h *hub.Hub) *Server {
	s := &Server{touch: touched{list: map[int64]map[int64]bool{}, sold: map[int64]bool{}, wake: make(chan struct{}, 1)}, phoneBusy: map[int64]int{}, Cfg: cfg, DB: d, Box: box, Hub: h, jwtKey: box.Derive("access-jwt"), limits: newLimiter(), mux: http.NewServeMux(), wake: make(chan struct{}, 1), kbWake: make(chan struct{}, 1), shopWake: make(chan struct{}, 1), visitWake: make(chan struct{}, 1), projWake: make(chan struct{}, 1), orderWake: make(chan struct{}, 1), blogWake: make(chan struct{}, 1), seoWake: make(chan struct{}, 1), checkWake: make(chan struct{}, 1), parcelWake: make(chan struct{}, 1), caseWake: make(chan struct{}, 1), drillWake: make(chan struct{}, 1), journeyWake: make(chan struct{}, 1), callerWake: make(chan struct{}, 1), mailWake: make(chan struct{}, 1), leadWake: make(chan struct{}, 1), calWake: make(chan struct{}, 1), ticketWake: make(chan struct{}, 1), boxWake: make(chan struct{}, 1), textWake: make(chan struct{}, 1), videoWake: make(chan struct{}, 1), billWake: make(chan struct{}, 1), smsWake: make(chan struct{}, 1), rewardWake: make(chan struct{}, 1), pushWake: make(chan struct{}, 1), crmWake: make(chan struct{}, 1), autoWake: make(chan struct{}, 1), copyWake: make(chan struct{}, 1), crmSlots: make(chan struct{}, 6), textSlots: make(chan struct{}, 6), aiSlots: make(chan struct{}, 8), aiHTTP: &http.Client{Timeout: 90 * time.Second}, graph: &http.Client{Timeout: 30 * time.Second}, Out: outhttp.New(cfg.AllowPrivateHTTP), dns: mail.DNS(cfg.DNSServer)}
	s.OrderDecided = func(o int64, by string) { go func() { defer safe.Catch(); s.orderDone(o, by) }() }
	s.routes()
	return s
}

// Err is an error that is safe to show to the user.
type Err struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Field   string `json:"field,omitempty"`
}

func (e *Err) Error() string { return e.Message }

func bad(msg string) *Err             { return &Err{400, "invalid", msg, ""} }
func badField(field, msg string) *Err { return &Err{400, "invalid", msg, field} }
func forbidden() *Err                 { return &Err{403, "forbidden", "Your role does not allow this.", ""} }
func notFound() *Err                  { return &Err{404, "not_found", "This item does not exist or was deleted.", ""} }
func conflict(msg string) *Err        { return &Err{409, "conflict", msg, ""} }

type M = map[string]any
type handler func(r *http.Request, id *Ident) (any, error)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// explain turns an error into words for people.
func explain(err error) *Err {
	var e *Err
	if errors.As(err, &e) {
		return e
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "23505":
			return conflict("This already exists. Use a different name or number.")
		case "23503":
			return conflict("Something else still uses this item, so it cannot be removed.")
		case "23514", "22P02", "22007", "22008", "22003", "23502":
			return bad("One of the values is not allowed.")
		}
	}
	if db.NotFound(err) {
		return notFound()
	}
	if errors.Is(err, errNoMail) {
		return conflict("No mail server is set up, so no email can go out. Add one under Settings, Mail server.")
	}
	return &Err{500, "internal", "Something went wrong on the server. Try again.", ""}
}

func writeErr(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	e := explain(err)
	if e.Status == 500 {
		slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	writeJSON(w, e.Status, M{"error": e})
}

// handle registers a route. perm "" = any signed-in company user, "super" = platform admin, "self" = any signed-in user.
// metaOnly says whether an address is about Meta itself. Some rights of Meta also count for the AI on the phone, which sells
// with the same services and shops, but a company without Meta must not get further than that.
func metaOnly(pattern string) bool {
	_, path, _ := strings.Cut(pattern, " /api/")
	first, _, _ := strings.Cut(path, "/")
	if strings.HasPrefix(path, "social/posts") || path == "social/calendar" || path == "social/times" || path == "ads/write" {
		return false // posts also go to LinkedIn, TikTok, YouTube and Google
	}
	return slices.Contains([]string{"inbox", "meta", "social", "ads", "wa-calls", "wa-chat"}, first)
}

// chatPath says whether an address belongs to the Inbox, which also has chats of websites and SMS.
func chatPath(pattern string) bool {
	_, path, _ := strings.Cut(pattern, " /api/")
	return path == "inbox" || strings.HasPrefix(path, "inbox/") || path == "meta/accounts/{id}/chat"
}

func (s *Server) handle(pattern, perm string, h handler) {
	meta, chats := metaOnly(pattern), chatPath(pattern)
	about := seeRoute(pattern)
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		id, err := s.identify(r)
		if err == nil {
			err = id.allow(perm)
		}
		if err == nil && (chats && !id.moduleOn(chatMod) || meta && !chats && !id.moduleOn("meta")) && id.Company != 0 {
			err = forbidden()
		}
		if err == nil {
			err = id.mayChange(pattern, perm)
		}
		if err == nil {
			err = s.seesPath(r, id, about)
		}
		if err != nil {
			writeErr(w, r, err)
			return
		}
		v, err := h(r, id)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if f, ok := v.(fileReply); ok {
			f(w, r)
			return
		}
		if v == nil {
			v = M{"ok": true}
		}
		writeJSON(w, 200, v)
	})
}

type fileReply func(http.ResponseWriter, *http.Request)

func (s *Server) public(pattern string, h func(w http.ResponseWriter, r *http.Request) error) {
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if err := h(w, r); err != nil {
			writeErr(w, r, err)
		}
	})
}

func body(r *http.Request, v any) error {
	b, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 2<<20))
	if err != nil {
		return &Err{413, "too_large", "The request is too large.", ""}
	}
	if len(b) == 0 {
		b = []byte("{}")
	}
	if json.Unmarshal(b, v) != nil {
		return bad("The request is not valid JSON.")
	}
	return nil
}

func pathID(r *http.Request, name string) (int64, error) {
	n, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil {
		return 0, notFound()
	}
	return n, nil
}

func (s *Server) ip(r *http.Request) string {
	if s.Cfg.TrustProxy {
		if v := r.Header.Get("X-Real-IP"); net.ParseIP(v) != nil {
			return v
		}
	}
	h, _, _ := net.SplitHostPort(r.RemoteAddr)
	return h
}

func (s *Server) audit(r *http.Request, id *Ident, action, entity string, entityID any, detail any) {
	if m, ok := detail.(M); ok { // nothing about what was left empty
		full := M{}
		for k, v := range m {
			if v != nil && v != "" && v != int64(0) && v != 0 {
				full[k] = v
			}
		}
		detail = full
	}
	d, _ := json.Marshal(detail)
	if detail == nil {
		d = []byte("{}")
	}
	var company *int64
	if id.Company != 0 {
		company = &id.Company
	}
	_, err := s.DB.Sys.Exec(context.WithoutCancel(r.Context()), "INSERT INTO audit_logs(company_id,user_id,user_name,action,entity,entity_id,detail,ip) VALUES($1,$2,$3,$4,$5,$6::text,$7,$8)",
		company, null(id.User), id.Name, action, entity, toText(entityID), d, s.ip(r))
	if err != nil {
		slog.Error("audit", "err", err)
	}
}

func toText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case int64:
		return strconv.FormatInt(x, 10)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func (s *Server) tenant(r *http.Request, id *Ident, fn func(pgx.Tx) error) error {
	return s.tenantAs(r.Context(), id, fn)
}

func (s *Server) Handler() http.Handler {
	static := s.static()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if p := recover(); p != nil && p != http.ErrAbortHandler {
				slog.Error("panic", "path", r.URL.Path, "err", p, "stack", string(debug.Stack()))
				writeJSON(w, 500, M{"error": &Err{Code: "internal", Message: "Something went wrong on the server. Try again."}})
			}
		}()
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		if s.Cfg.CookieSecure {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if origin := r.Header.Get("Origin"); origin != "" && strings.HasPrefix(r.URL.Path, "/api/") && slices.Contains(s.Cfg.CORSOrigins, origin) {
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Company, X-Requested-With")
			h.Set("Access-Control-Allow-Methods", "GET, POST, PATCH, PUT, DELETE")
			h.Set("Vary", "Origin")
			if r.Method == http.MethodOptions {
				w.WriteHeader(204)
				return
			}
		}
		p := r.URL.Path
		if o := r.Header.Get("Origin"); o != "" && h.Get("Access-Control-Allow-Origin") == "" && strings.HasPrefix(p, "/api/") && !strings.HasPrefix(p, "/api/auth/") && s.embedOrigin(r.Context(), o) {
			// Websites that embed the dialer. No cookies: they sign in with a short-lived token.
			h.Set("Access-Control-Allow-Origin", o)
			h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			h.Set("Access-Control-Allow-Methods", "GET, POST, DELETE")
			h.Set("Access-Control-Max-Age", "600")
			h.Add("Vary", "Origin")
			if r.Method == http.MethodOptions {
				w.WriteHeader(204)
				return
			}
		}
		if strings.HasPrefix(p, "/api/") || p == "/app.webmanifest" || strings.HasPrefix(p, "/v1/") || strings.HasPrefix(p, "/hooks/") || strings.HasPrefix(p, "/rcs-hook/") || strings.HasPrefix(p, "/m/") || strings.HasPrefix(p, "/p/") || strings.HasPrefix(p, "/parcel/") || strings.HasPrefix(p, "/send-back/") || strings.HasPrefix(p, "/l/") || strings.HasPrefix(p, "/my/") || strings.HasPrefix(p, "/my-messages/") || strings.HasPrefix(p, "/push/") || strings.HasPrefix(p, "/your-data/") || strings.HasPrefix(p, "/my-data/") || strings.HasPrefix(p, "/w/") || strings.HasPrefix(p, "/c/") || strings.HasPrefix(p, "/chat/") || strings.HasPrefix(p, "/webcall/") || strings.HasPrefix(p, "/meet/") || strings.HasPrefix(p, "/call/") || strings.HasPrefix(p, "/confirm-email/") || strings.HasPrefix(p, "/pay/") || strings.HasPrefix(p, "/invoice/") || strings.HasPrefix(p, "/brand/") || p == "/brand-host" || strings.HasPrefix(p, "/o/") || strings.HasPrefix(p, "/book/") || p == "/help" || p == "/help-page.js" || strings.HasPrefix(p, "/help/") || strings.HasPrefix(p, "/survey/") || strings.HasPrefix(p, "/event/") || strings.HasPrefix(p, "/events-of/") || strings.HasPrefix(p, "/pass/") || strings.HasPrefix(p, "/quote/") || strings.HasPrefix(p, "/bill/") || strings.HasPrefix(p, "/rewards/") || strings.HasPrefix(p, "/friend/") || strings.HasPrefix(p, "/booked/") || strings.HasPrefix(p, "/ticket/") || strings.HasPrefix(p, "/support/") || strings.HasPrefix(p, "/cal/") || strings.HasPrefix(p, "/stop-emails/") || strings.HasPrefix(p, "/pay-hook/") || strings.HasPrefix(p, "/parcel-hook/") || strings.HasPrefix(p, "/sms-hook/") || strings.HasPrefix(p, "/e/") || strings.HasPrefix(p, "/lp/") || p == "/blog" || strings.HasPrefix(p, "/blog/") || strings.HasPrefix(p, "/blog-read") || strings.HasPrefix(p, "/sign/") || strings.HasPrefix(p, "/doc/") || p == "/robots.txt" || p == "/sitemap.xml" || p == "/sip-ws" || p == "/healthz" {
			s.mux.ServeHTTP(w, r)
			return
		}
		static.ServeHTTP(w, r)
	})
}

type originCheck struct {
	ok bool
	at time.Time
}

func (s *Server) embedOrigin(ctx context.Context, origin string) bool {
	if v, ok := s.origins.Load(origin); ok && time.Since(v.(originCheck).at) < 30*time.Second {
		return v.(originCheck).ok
	}
	var ok bool
	s.DB.Sys.QueryRow(ctx, "SELECT exists(SELECT 1 FROM api_keys WHERE $1=ANY(allowed_origins) AND revoked_at IS NULL)", origin).Scan(&ok)
	if ok || len(origin) < 200 {
		n := 0
		s.origins.Range(func(any, any) bool { n++; return true })
		if n > 5000 {
			s.origins.Clear()
		}
		s.origins.Store(origin, originCheck{ok, time.Now()})
	}
	return ok
}

// static serves the built Angular app, with index.html for client-side routes.
func (s *Server) static() http.Handler {
	fs := http.Dir(s.Cfg.StaticDir)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Cfg.StaticDir == "" {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		h.Set("Permissions-Policy", "microphone=(self), camera=(self), geolocation=(self)")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https:; media-src 'self' blob:; connect-src 'self' ws: wss:; frame-ancestors 'none'; base-uri 'self'; object-src 'none'")
		p := filepath.Clean("/" + r.URL.Path)
		if st, err := os.Stat(filepath.Join(s.Cfg.StaticDir, p)); err != nil || st.IsDir() {
			if strings.HasPrefix(p, "/sdk/") && filepath.Ext(p) != "" {
				http.NotFound(w, r)
				return
			}
			h.Set("Cache-Control", "no-cache")
			http.ServeFile(w, r, filepath.Join(s.Cfg.StaticDir, "index.html"))
			return
		}
		if strings.HasPrefix(p, "/sdk/") { // loaded by other websites
			h.Set("Access-Control-Allow-Origin", "*")
			h.Set("Cross-Origin-Resource-Policy", "cross-origin")
			h.Set("Cache-Control", "public, max-age=300")
		} else if p != "/index.html" && p != "/sw.js" {
			h.Set("Cache-Control", "public, max-age=86400")
		}
		http.FileServer(fs).ServeHTTP(w, r)
	})
}

// limiter is a small fixed-window rate limiter.
type limiter struct {
	mu sync.Mutex
	m  map[string]*window
}
type window struct {
	n     int
	until time.Time
}

func newLimiter() *limiter { return &limiter{m: map[string]*window{}} }

func (l *limiter) ok(key string, max int, per time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if len(l.m) > 20000 {
		for k, w := range l.m {
			if now.After(w.until) {
				delete(l.m, k)
			}
		}
	}
	w := l.m[key]
	if w == nil || now.After(w.until) {
		w = &window{until: now.Add(per)}
		l.m[key] = w
	}
	w.n++
	return w.n <= max
}

// forgive takes back one counted attempt.
func (l *limiter) forgive(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if w := l.m[key]; w != nil && w.n > 0 {
		w.n--
	}
}
