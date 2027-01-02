package api

import (
	"context"
	"crypto/hmac"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// The chat window on a website. A visitor is a person in the Inbox like one on WhatsApp: the same rules, agents and AI answer.
// Somebody who only looks at a page is never kept. A row in web_people begins with the first message.

const (
	webMod  = "webchat"
	chatMod = "meta|" + webMod + "|" + appsMod + "|" + smsMod // the Inbox and what belongs to it
	talkMod = "meta|" + webMod + "|" + appsMod                // selling in chats
)

//go:embed webchat.js
var webScript string

//go:embed webchat.html
var webPage string
var webTmpl = template.Must(template.New("webchat").Parse(webPage))

func webResources() {
	list := func(l ...string) []string { return l }
	define(&Resource{Name: "chat_accounts", Module: chatMod, Label: "Ways to write", One: "way", Table: "meta_accounts", View: "inbox.view", Edit: "meta.edit", NoCreate: true, NoDelete: true, Where: "t.channel<>'ads'", Order: "t.channel,t.name", Empty: "Connect a channel first.",
		Fields: []Field{f("channel", "Channel", "enum").E("whatsapp", "facebook", "instagram", "telegram", "line", "viber", "web", "own", "sms").RO().L(), f("name", "Name", "text").RO().L(), f("enabled", "On", "bool").RO().L()}})
	define(&Resource{Name: "web_chats", Module: webMod, Label: "Website chats", One: "website chat", Table: "web_chats", View: "inbox.view", Edit: "webchat.edit", Search: list("name"), Order: "t.name", Empty: "Put a chat window on your website. What visitors write lands in your Inbox.",
		Extra: "t.public_id,t.account_id,t.seen_at,t.secret_enc<>'' AS secret_set,(SELECT count(*) FROM conversations v WHERE v.account_id=t.account_id AND v.created_at>now()-interval '30 days') AS chats_30d,(SELECT count(*) FROM conversations v WHERE v.account_id=t.account_id AND v.status='open') AS open_chats",
		Fields: []Field{f("name", "Name", "text").R().L(), f("domains", "Websites", "tags").D([]string{}).L().H("For example shop.example.com. A *. in front covers all names below it."), f("enabled", "On", "bool").D(true).L(),
			f("title", "Title", "text"), f("welcome", "First words", "long").D("Hello! How can we help you?"), f("away", "When nobody is there", "long").D("We are not here at the moment. Leave your message and your email address, and we answer you."),
			f("accent", "Colour", "text"), f("look", "Look", "enum").E("auto", "light", "dark").D("auto"), f("side", "Side", "enum").E("right", "left").D("right"), f("label", "Words on the button", "text"), f("gap_side", "Distance from the side", "int").D(20).B(0, 200), f("gap_bottom", "Distance from the bottom", "int").D(20).B(0, 300), f("phones", "Show on phones", "bool").D(true),
			f("lang", "Language", "enum").E("auto", "en", "ur", "ar", "es", "fr").D("auto"), f("words", "Own words", "json").D(map[string]any{}), f("ask", "Ask who it is", "enum").E("no", "away", "may", "must").D("away"), f("ask_fields", "Ask for", "tags").D([]string{"name", "email"}),
			f("schedule_id", "Opening hours", "ref").To("schedules"), f("closed", "Outside the hours", "enum").E("message", "hide").D("message"), f("only_on", "Only on these pages", "tags").D([]string{}), f("not_on", "Not on these pages", "tags").D([]string{}), f("files", "Visitors may send files", "bool").D(true), f("help", "Answers from the help pages", "bool").D(true), f("names", "Names of agents", "enum").E("first", "full", "team").D("first"),
			f("mail_unread", "Send missed answers by email", "bool").D(true), f("mail_minutes", "After (minutes)", "int").D(5).B(1, 1440), f("link_text", "Words of a link below", "text"), f("link_url", "Address of the link", "text")},
		Before: webCheck, After: webSaved,
		Remove: func(h *hook) error {
			var n, account int64
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT t.account_id,(SELECT count(*) FROM conversations v WHERE v.account_id=t.account_id) FROM web_chats t WHERE t.id=$1", h.Row).Scan(&account, &n); err != nil {
				return err
			}
			if n > 0 {
				return conflict(fmt.Sprintf("%d conversations belong to this chat. Switch it off instead, so they stay in the Inbox.", n))
			}
			if _, err := h.Tx.Exec(h.R.Context(), "UPDATE web_chats SET account_id=NULL WHERE id=$1", h.Row); err != nil { // or the chat goes with it
				return err
			}
			_, err := h.Tx.Exec(h.R.Context(), "DELETE FROM meta_accounts WHERE id=$1", account)
			return err
		},
		Done: func(h *hook) error { h.S.webCache.Clear(); return nil }})
	define(&Resource{Name: "web_invites", Module: webMod, Label: "Chat invitations", One: "invitation", Table: "web_invites", View: "inbox.view", Edit: "webchat.edit", Search: list("name", "text"), Order: "t.position,t.id", Empty: "Speak to visitors first, for example on the page with your prices.",
		Extra: "coalesce((SELECT sum(d.shown) FROM web_invite_days d WHERE d.invite_id=t.id AND d.day>current_date-30),0)::int AS shown,coalesce((SELECT sum(d.opened) FROM web_invite_days d WHERE d.invite_id=t.id AND d.day>current_date-30),0)::int AS opened,coalesce((SELECT sum(d.answered) FROM web_invite_days d WHERE d.invite_id=t.id AND d.day>current_date-30),0)::int AS answered",
		Fields: []Field{f("name", "Name", "text").R().L(), f("text", "What it says", "long").R().L(), f("enabled", "On", "bool").D(true).L(), f("position", "Order", "int").D(0), f("chat_ids", "Website chats", "ints").D([]int{}), f("buttons", "Answers to choose from", "tags").D([]string{}), f("pages", "On these pages", "tags").D([]string{}).L(), f("not_pages", "Not on these pages", "tags").D([]string{}),
			f("seconds", "After (seconds)", "int").D(15).B(0, 3600).L(), f("scroll", "After reading (percent of the page)", "int").D(0).B(0, 100), f("people", "Who", "enum").E("all", "new", "back").D("all").L(), f("device", "Where", "enum").E("all", "computer", "phone").D("all"), f("rest_days", "Again after (days)", "int").D(1).B(0, 365), f("only_open", "Only while somebody is there", "bool").D(true)},
		Before: func(h *hook) error {
			if v, ok := h.Vals["text"].(string); ok && utf8.RuneCountInString(v) > 300 {
				return badField("text", "Write at most 300 characters.")
			}
			for _, k := range []string{"pages", "not_pages"} {
				if err := webPaths(h, k); err != nil {
					return err
				}
			}
			var l []string
			if json.Unmarshal([]byte(h.str("buttons")), &l) == nil && len(l) > 5 {
				return badField("buttons", "Use at most 5 answers.")
			}
			return buttonsOK(l)
		},
		Done: func(h *hook) error { h.S.webCache.Clear(); return nil }})
}

// webPaths makes addresses such as https://shop.example.com/prices into /prices. A * stands for anything.
func webPaths(h *hook, key string) error {
	raw, ok := h.Vals[key].(string)
	if !ok {
		return nil
	}
	var l []string
	json.Unmarshal([]byte(raw), &l)
	for i, v := range l {
		v = strings.TrimSpace(v)
		if _, rest, ok := strings.Cut(v, "://"); ok {
			_, p, _ := strings.Cut(rest, "/")
			v = "/" + p
		}
		if v, _, _ = strings.Cut(v, "?"); v == "" || len(v) > 200 || !strings.HasPrefix(v, "/") && !strings.HasPrefix(v, "*") {
			return badField(key, "“"+l[i]+"” is not a page. Write it like /prices or /shop/*.")
		}
		l[i] = v
	}
	b, _ := json.Marshal(l)
	h.Vals[key] = string(b)
	return nil
}

func webCheck(h *hook) error {
	if raw, ok := h.Vals["domains"].(string); ok {
		var l []string
		json.Unmarshal([]byte(raw), &l)
		for i, v := range l {
			v = strings.ToLower(strings.TrimSpace(v))
			v = strings.TrimPrefix(strings.TrimPrefix(v, "https://"), "http://")
			v, _, _ = strings.Cut(v, "/")
			if !siteHost.MatchString(v) || !strings.Contains(v, ".") && !strings.HasPrefix(v, "localhost") {
				return badField("domains", "“"+l[i]+"” is not a web address.")
			}
			l[i] = v
		}
		b, _ := json.Marshal(l)
		h.Vals["domains"] = string(b)
	}
	for _, k := range []string{"only_on", "not_on"} {
		if err := webPaths(h, k); err != nil {
			return err
		}
	}
	for k, n := range map[string]int{"title": 60, "welcome": 500, "away": 500, "label": 40, "link_text": 60} {
		if v, ok := h.Vals[k].(string); ok && utf8.RuneCountInString(v) > n {
			return badField(k, fmt.Sprintf("Write at most %d characters.", n))
		}
	}
	if v, ok := h.Vals["accent"].(string); ok {
		if h.Vals["accent"] = strings.ToLower(v); v != "" && !hexColor.MatchString(strings.ToLower(v)) {
			return badField("accent", "Choose a colour.")
		}
	}
	if raw, ok := h.Vals["words"].(string); ok {
		var m map[string]string
		if json.Unmarshal([]byte(raw), &m) != nil || len(m) > 60 {
			return badField("words", "These words cannot be saved.")
		}
		for k, v := range m {
			if v = strings.TrimSpace(v); v == "" || len(k) > 20 {
				delete(m, k)
			} else {
				m[k] = cutRunes(v, 300)
			}
		}
		b, _ := json.Marshal(m)
		h.Vals["words"] = string(b)
	}
	if raw, ok := h.Vals["ask_fields"].(string); ok {
		var l []string
		json.Unmarshal([]byte(raw), &l)
		if len(l) == 0 || slices.ContainsFunc(l, func(x string) bool { return x != "name" && x != "email" && x != "phone" }) {
			return badField("ask_fields", "Choose at least one of name, email and phone.")
		}
	}
	return httpURL("link_url", h.str("link_url"))
}

// webSaved keeps the way into the Inbox that belongs to a chat.
func webSaved(h *hook) error {
	ctx := h.R.Context()
	if !h.New {
		_, err := h.Tx.Exec(ctx, "UPDATE meta_accounts a SET name=t.name,enabled=t.enabled FROM web_chats t WHERE t.id=$1 AND a.id=t.account_id", h.Row)
		return err
	}
	_, err := h.Tx.Exec(ctx, "WITH a AS (INSERT INTO meta_accounts(company_id,channel,name,external_id,enabled) SELECT company_id,'web',name,'web-'||id,enabled FROM web_chats WHERE id=$1 RETURNING id) UPDATE web_chats SET account_id=(SELECT id FROM a) WHERE id=$1", h.Row)
	return err
}

// ── one chat ──

type webInvite struct {
	ID       int64    `json:"id"`
	Text     string   `json:"text"`
	Buttons  []string `json:"buttons"`
	Pages    []string `json:"pages"`
	NotPages []string `json:"not"`
	Seconds  int      `json:"after"`
	Scroll   int      `json:"scroll"`
	People   string   `json:"people"`
	Device   string   `json:"device"`
	Rest     int      `json:"rest"`
	OnlyOpen bool     `json:"open"`
}

type webChat struct {
	ID, Company, Account                                                     int64
	Public, Name, Title, Welcome, Away, Accent, Look, Side, Label, Lang, Ask string
	Closed, Names, Secret, LinkText, LinkURL                                 string
	GapSide, GapBottom, MailMinutes                                          int
	Phones, Files, MailUnread, Rate, Help                                    bool
	Domains, Fields, OnlyOn, NotOn                                           []string
	Words                                                                    map[string]string
	Schedule                                                                 *int64
	Line, LineLabel                                                          string // the call button in this chat
	Menu                                                                     chatMenu
	Invites                                                                  []webInvite
	at                                                                       time.Time
}

func (s *Server) webChat(ctx context.Context, public string) (*webChat, error) {
	if v, ok := s.webCache.Load(public); ok && time.Since(v.(*webChat).at) < 20*time.Second {
		return v.(*webChat), nil
	}
	x := &webChat{Public: public, at: time.Now()}
	var enc string
	err := s.DB.Sys.QueryRow(ctx, `SELECT t.id,t.company_id,t.account_id,t.name,t.title,t.welcome,t.away,t.accent,t.look,t.side,t.label,t.lang,t.ask,t.closed,t.names,t.secret_enc,t.link_text,t.link_url,t.gap_side,t.gap_bottom,t.mail_minutes,t.phones,t.files,t.mail_unread,t.domains,t.ask_fields,t.only_on,t.not_on,t.words,t.schedule_id,a.menu,a.rating_on,t.help
		FROM web_chats t JOIN meta_accounts a ON a.id=t.account_id JOIN companies c ON c.id=t.company_id AND c.status<>'suspended' AND 'webchat'=ANY(c.modules) WHERE t.public_id=$1 AND t.enabled`, public).
		Scan(&x.ID, &x.Company, &x.Account, &x.Name, &x.Title, &x.Welcome, &x.Away, &x.Accent, &x.Look, &x.Side, &x.Label, &x.Lang, &x.Ask, &x.Closed, &x.Names, &enc, &x.LinkText, &x.LinkURL, &x.GapSide, &x.GapBottom, &x.MailMinutes, &x.Phones, &x.Files, &x.MailUnread, &x.Domains, &x.Fields, &x.OnlyOn, &x.NotOn, &x.Words, &x.Schedule, &x.Menu, &x.Rate, &x.Help)
	if err != nil {
		return nil, err
	}
	if enc != "" {
		if x.Secret, err = s.Box.Open(enc); err != nil {
			return nil, err
		}
	}
	s.DB.Sys.QueryRow(ctx, "SELECT l.public_id,l.label FROM web_lines l JOIN companies c ON c.id=l.company_id AND 'calls'=ANY(c.modules) WHERE l.chat_id=$1 AND l.enabled", x.ID).Scan(&x.Line, &x.LineLabel)
	rows, err := s.DB.Sys.Query(ctx, "SELECT id,text,buttons,pages,not_pages,seconds,scroll,people,device,rest_days,only_open FROM web_invites WHERE company_id=$1 AND enabled AND (chat_ids='{}' OR $2=ANY(chat_ids)) ORDER BY position,id LIMIT 30", x.Company, x.ID)
	if err != nil {
		return nil, err
	}
	if x.Invites, err = pgx.CollectRows(rows, pgx.RowToStructByPos[webInvite]); err != nil {
		return nil, err
	}
	s.webCache.Store(public, x)
	return x, nil
}

// open says whether somebody answers now: a person within the opening hours, or an AI that answers by itself.
func (s *Server) webOpen(ctx context.Context, x *webChat) bool {
	if s.isOpen(ctx, x.Company, x.Schedule) {
		return true
	}
	g := s.agentFor(ctx, x.Company, x.Account)
	return g != nil && g.Mode == "answer"
}

// config is what the script of the page needs to draw the window.
func (s *Server) webConfig(ctx context.Context, x *webChat, page bool) M {
	b := s.brand(ctx, x.Company)
	accent := first(x.Accent, first(b.Accent, usualAccent))
	starters, items := []M{}, []M{}
	for i, q := range x.Menu.Starters {
		starters = append(starters, M{"t": q.Q, "p": fmt.Sprintf("start:%d", i)})
	}
	for i, q := range x.Menu.Items {
		if q.URL != "" {
			items = append(items, M{"t": q.Title, "u": q.URL})
		} else {
			items = append(items, M{"t": q.Title, "p": fmt.Sprintf("menu:%d", i)})
		}
	}
	by := ""
	if !b.White {
		by = s.brand(ctx, 0).Name
	}
	var call any
	if x.Line != "" {
		if l, err := s.webLine(ctx, x.Line); err == nil && (l.Closed != "hide" || s.isOpen(ctx, l.Company, l.Schedule)) {
			call = M{"url": s.Cfg.PublicURL + "/call/" + x.Line + "?in=1", "label": first(x.LineLabel, "Call us")}
		}
	}
	return M{"call": call, "id": x.Public, "url": s.Cfg.PublicURL + "/c/" + x.Public, "title": first(x.Title, b.Customer), "welcome": x.Welcome, "away": x.Away, "light": readable(accent, "#ffffff", "#000000"), "dark": readable(accent, "#1b2436", "#ffffff"), "look": x.Look, "side": x.Side, "label": x.Label, "gx": x.GapSide, "gy": x.GapBottom, "phones": x.Phones,
		"lang": x.Lang, "words": x.Words, "ask": x.Ask, "fields": x.Fields, "hide": x.Closed == "hide", "only": x.OnlyOn, "not": x.NotOn, "files": x.Files, "starters": starters, "items": items, "invites": x.Invites, "rate": x.Rate, "linkText": x.LinkText, "linkUrl": x.LinkURL, "by": by, "page": page, "help": s.webHelps(ctx, x)}
}

func (s *Server) webFile(w http.ResponseWriter, r *http.Request) error {
	h := w.Header()
	h.Set("Content-Type", "text/javascript; charset=utf-8")
	h.Set("Cache-Control", "public, max-age=120")
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	h.Set("Access-Control-Allow-Origin", "*")
	file := r.PathValue("file")
	if file == "preview.js" { // the panel sends the settings itself
		_, err := io.WriteString(w, strings.Replace(webScript, "__CONFIG__", "null", 1))
		return err
	} else if file == "preview" {
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; img-src 'self' https: data:; base-uri 'none'; frame-ancestors 'self'")
		_, err := io.WriteString(w, `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>Preview</title><style>body{margin:0;background:#f4f6fa}main{max-width:900px;margin:auto;padding:28px 24px;display:grid;gap:18px}i{display:block;border-radius:8px;background:#dfe5ef}</style><main aria-hidden="true"><i style="height:26px;width:34%"></i><i style="height:210px"></i><i style="height:14px;width:92%"></i><i style="height:14px;width:84%"></i><i style="height:14px;width:60%"></i><i style="height:180px"></i></main><script src="/c/preview.js"></script></html>`)
		return err
	}
	public, ok := strings.CutSuffix(file, ".js")
	x, err := s.webChat(r.Context(), public)
	if !ok || errors.Is(err, pgx.ErrNoRows) {
		io.WriteString(w, "/* This chat is switched off. */")
		return nil
	} else if err != nil {
		return err
	}
	j, _ := json.Marshal(s.webConfig(r.Context(), x, r.URL.Query().Get("page") != ""))
	_, err = io.WriteString(w, strings.Replace(webScript, "__CONFIG__", string(j), 1))
	return err
}

// webFull is the chat as a page of its own, for a link, a QR code, or a company without a website.
func (s *Server) webFull(w http.ResponseWriter, r *http.Request) error {
	x, err := s.webChat(r.Context(), r.PathValue("public"))
	if err != nil {
		return notFound()
	}
	b := s.brand(r.Context(), x.Company)
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; connect-src 'self'; img-src 'self' https: data: blob:; media-src 'self'; frame-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	return webTmpl.Execute(w, M{"Title": first(x.Title, b.Customer), "Script": "/c/" + x.Public + ".js?page=1", "Icon": b.Icon})
}

// ── who is there now ──

// webLive knows the pages that are open at this moment. A page that lost its line asks again, so nothing is kept for it.
type webLive struct {
	mu sync.Mutex
	on map[int64]map[chan string]bool // conversation -> pages
}

func (l *webLive) join(conv int64) chan string {
	ch := make(chan string, 16)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.on == nil {
		l.on = map[int64]map[chan string]bool{}
	}
	if l.on[conv] == nil {
		l.on[conv] = map[chan string]bool{}
	}
	l.on[conv][ch] = true
	return ch
}

func (l *webLive) leave(conv int64, ch chan string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if delete(l.on[conv], ch); len(l.on[conv]) == 0 {
		delete(l.on, conv)
	}
}

func (l *webLive) pages(conv int64) int { l.mu.Lock(); defer l.mu.Unlock(); return len(l.on[conv]) }

func (l *webLive) tell(conv int64, what string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for ch := range l.on[conv] {
		select {
		case ch <- what:
		default: // it reads everything new with the next word anyway
		}
	}
}

// ── a visitor ──

type webPerson struct {
	ID                                int64
	Conv                              *int64
	Name, Email, Phone, Signed, Nonce string
	Seen                              int64
}

const webPersonSQL = "SELECT id,conversation_id,name,email,phone,signed,nonce,seen_message FROM web_people WHERE "

func (s *Server) webToken(p *webPerson) string {
	return itoa(p.ID) + "-" + secure.HMACHex(string(s.Box.Derive("web chat")), []byte(itoa(p.ID)+":"+p.Nonce))[:40]
}

func (s *Server) webBy(ctx context.Context, where string, args ...any) (*webPerson, error) {
	p := &webPerson{}
	return p, s.DB.Sys.QueryRow(ctx, webPersonSQL+where, args...).Scan(&p.ID, &p.Conv, &p.Name, &p.Email, &p.Phone, &p.Signed, &p.Nonce, &p.Seen)
}

// webWho reads the token that the browser keeps.
func (s *Server) webWho(ctx context.Context, x *webChat, token string) *webPerson {
	n, _, ok := strings.Cut(token, "-")
	id, err := strconv.ParseInt(n, 10, 64)
	if !ok || err != nil {
		return nil
	}
	p, err := s.webBy(ctx, "id=$1 AND chat_id=$2", id, x.ID)
	if err != nil || !hmac.Equal([]byte(token), []byte(s.webToken(p))) {
		return nil
	}
	return p
}

// webLink opens the conversation from an email. It works for 30 days.
func (s *Server) webLink(company int64, public string, person int64, nonce string) string {
	until := time.Now().Add(30 * 24 * time.Hour).Unix()
	return fmt.Sprintf("%s/chat/%s#c=%d-%d-%s", s.site(company), public, person, until, s.webLinkKey(person, until, nonce))
}

func (s *Server) webLinkKey(person, until int64, nonce string) string {
	return secure.HMACHex(string(s.Box.Derive("web chat link")), []byte(fmt.Sprintf("%d:%d:%s", person, until, nonce)))[:40]
}

type webSaid struct {
	Token   string `json:"t"`
	Link    string `json:"c"` // from an email
	After   int64  `json:"after"`
	URL     string `json:"u"`
	Title   string `json:"ti"`
	From    string `json:"r"`
	Lang    string `json:"l"`
	Zone    string `json:"z"`
	Width   int    `json:"w"`
	Visitor string `json:"v"`
	Text    string `json:"text"`
	Payload string `json:"p"`
	ID      string `json:"id"` // made by the page, so the same message never counts twice
	Name    string `json:"name"`
	Email   string `json:"email"`
	Phone   string `json:"phone"`
	Trap    string `json:"company"` // people do not see this field, programs fill it in
	Invite  int64  `json:"inv"`
	Kind    string `json:"k"`
	Message int64  `json:"m"`
	Rating  int    `json:"rating"`
	Who     *struct {
		User  string `json:"user"`
		Email string `json:"email"`
		Phone string `json:"phone"`
		Name  string `json:"name"`
		Sign  string `json:"signature"`
	} `json:"who"`
}

var webID = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)
var webMail = regexp.MustCompile(`^[^\s@<>"]{1,100}@[^\s@<>"]{1,150}\.[^\s@<>".]{2,30}$`)

// webAct is the door for all that a page asks.
func (s *Server) webAct(w http.ResponseWriter, r *http.Request) error {
	ctx, h := r.Context(), w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Cache-Control", "no-store")
	x, err := s.webChat(ctx, r.PathValue("public"))
	if errors.Is(err, pgx.ErrNoRows) {
		return &Err{410, "off", "This chat is switched off.", ""}
	} else if err != nil {
		return err
	}
	from, err := url.Parse(r.Header.Get("Origin"))
	ours, _ := url.Parse(s.site(x.Company))
	main, _ := url.Parse(s.Cfg.PublicURL)
	own := err == nil && (from.Host == ours.Host || from.Host == main.Host || from.Host == r.Host)
	if err != nil || !own && !(&site{Domains: x.Domains}).owns(from.Host) {
		return &Err{403, "wrong_site", "This website is not on the list of the chat.", ""}
	}
	ip := s.ip(r)
	if robotAgent.MatchString(r.UserAgent()) || !s.limits.ok("web:"+ip, 240, time.Minute) {
		return &Err{429, "slow_down", "Too many requests. Try again in a minute.", ""}
	}
	act := r.PathValue("act")
	if act == "file" {
		return s.webUpload(w, r, x)
	}
	var in webSaid
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil || json.Unmarshal(raw, &in) != nil {
		return bad("This could not be read.")
	}
	var out any
	switch act {
	case "hi":
		out, err = s.webHi(r, x, &in)
	case "say":
		out, err = s.webSay(r, x, &in)
	case "help":
		out, err = s.webHelp(r, x, &in)
	case "live":
		return s.webStream(w, r, x, &in)
	case "invite":
		if in.Kind == "shown" || in.Kind == "opened" {
			s.webInvited(ctx, x, in.Invite, in.Kind)
		}
	default:
		p := s.webWho(ctx, x, in.Token)
		if p == nil || p.Conv == nil {
			return notFound()
		}
		out, err = s.webDo(r, x, p, act, &in)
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

func (s *Server) webInvited(ctx context.Context, x *webChat, invite int64, what string) {
	if slices.ContainsFunc(x.Invites, func(i webInvite) bool { return i.ID == invite }) {
		s.DB.Sys.Exec(ctx, "INSERT INTO web_invite_days(company_id,invite_id,day,"+what+") SELECT $1,$2,(now() AT TIME ZONE timezone)::date,1 FROM companies WHERE id=$1 ON CONFLICT (invite_id,day) DO UPDATE SET "+what+"=web_invite_days."+what+"+1", x.Company, invite)
	}
}

func (s *Server) webHi(r *http.Request, x *webChat, in *webSaid) (any, error) {
	ctx := r.Context()
	s.DB.Sys.Exec(ctx, "UPDATE web_chats SET seen_at=now() WHERE id=$1 AND (seen_at IS NULL OR seen_at<now()-interval '1 minute')", x.ID)
	out := M{"open": s.webOpen(ctx, x)}
	p := s.webWho(ctx, x, in.Token)
	if l := strings.Split(in.Link, "-"); p == nil && len(l) == 3 {
		until, _ := strconv.ParseInt(l[1], 10, 64)
		if q, err := s.webBy(ctx, "id=$1 AND chat_id=$2", atoi(l[0]), x.ID); err == nil && until > time.Now().Unix() && hmac.Equal([]byte(l[2]), []byte(s.webLinkKey(q.ID, until, q.Nonce))) {
			p = q
			out["t"] = s.webToken(p)
		}
	}
	signed, err := s.webSigned(x, in)
	if err != nil {
		return nil, err
	}
	if signed != "" && (p == nil || p.Signed != signed) {
		q, err := s.webBy(ctx, "chat_id=$1 AND signed=$2", x.ID, signed)
		switch {
		case err == nil: // the same customer on another device
			p = q
			out["t"] = s.webToken(p)
		case !db.NotFound(err):
			return nil, err
		case p != nil && p.Signed != "": // somebody else signed in here
			p = nil
			out["t"] = ""
		case p != nil: // the person in this browser just signed in
			if _, err = s.DB.Sys.Exec(ctx, "UPDATE web_people SET signed=$2 WHERE id=$1", p.ID, signed); err != nil {
				return nil, err
			}
			p.Signed = signed
			if err = s.webProved(ctx, x, p, in); err != nil {
				return nil, err
			}
		}
	} else if signed == "" && in.Token != "" && p == nil {
		out["t"] = "" // the conversation is gone
	}
	if p == nil {
		return out, nil
	}
	s.webSeen(ctx, x, p, in, r)
	out["me"] = M{"name": p.Name, "email": p.Email, "phone": p.Phone}
	if p.Conv != nil {
		if out["messages"], err = s.webMessages(ctx, x, *p.Conv, 0); err != nil {
			return nil, err
		}
		out["seen"] = p.Seen
	}
	return out, nil
}

// webSigned gives back who the website says this is, when it proves it.
func (s *Server) webSigned(x *webChat, in *webSaid) (string, error) {
	w := in.Who
	if w == nil || w.Sign == "" {
		return "", nil
	}
	w.User, w.Email, w.Phone = strings.TrimSpace(clean(w.User)), strings.TrimSpace(clean(w.Email)), strings.TrimSpace(clean(w.Phone))
	if x.Secret == "" || w.User+w.Email+w.Phone == "" || !hmac.Equal([]byte(secure.HMACHex(x.Secret, []byte(w.User+"\n"+w.Email+"\n"+w.Phone))), []byte(strings.ToLower(w.Sign))) {
		return "", &Err{403, "bad_signature", "The signature is wrong.", ""}
	}
	return cutRunes(first(w.User, strings.ToLower(w.Email), w.Phone), 200), nil
}

// webProved joins the visitor with the contact that the website vouches for.
func (s *Server) webProved(ctx context.Context, x *webChat, p *webPerson, in *webSaid) error {
	w := in.Who
	p.Name, p.Email, p.Phone = first(plainName(w.Name), p.Name), first(strings.ToLower(w.Email), p.Email), first(w.Phone, p.Phone)
	if _, err := s.DB.Sys.Exec(ctx, "UPDATE web_people SET name=$2,email=$3,phone=$4 WHERE id=$1", p.ID, p.Name, p.Email, p.Phone); err != nil || p.Conv == nil {
		return err
	}
	var contact *int64
	if w.Email != "" || w.Phone != "" {
		id, _, err := s.lead(ctx, x.Company, "webchat", leadIn{Name: plainName(w.Name), Phone: w.Phone, Email: strings.ToLower(w.Email)})
		if err != nil {
			slog.Warn("website chat", "err", err)
		} else {
			contact = &id
		}
	}
	b, _ := json.Marshal(M{"proved": M{"phone": NormPhone(w.Phone, s.countryOf(ctx, x.Company)), "email": strings.ToLower(w.Email), "user": w.User}})
	_, err := s.DB.Sys.Exec(ctx, "UPDATE conversations SET context=context||$2,contact_id=coalesce($3,contact_id),peer_name=coalesce(nullif($4,''),peer_name) WHERE id=$1", *p.Conv, b, contact, p.Name)
	return err
}

// webSeen keeps on which page the visitor is.
func (s *Server) webSeen(ctx context.Context, x *webChat, p *webPerson, in *webSaid, r *http.Request) {
	u, err := url.Parse(in.URL)
	if err != nil || u.Host == "" {
		s.DB.Sys.Exec(ctx, "UPDATE web_people SET last_at=now() WHERE id=$1", p.ID)
		return
	}
	device, browser := deviceOf(r.UserAgent(), in.Width)
	page, title := cutRunes(clean(u.Host+u.Path), 300), cutRunes(clean(in.Title), 150)
	if strings.HasPrefix(u.Path, "/chat/"+x.Public) {
		page, title = "chat", ""
	}
	at := time.Now().UTC().Format(time.RFC3339)
	b, _ := json.Marshal([]M{{"page": page, "title": title, "at": at}})
	s.DB.Sys.Exec(ctx, `UPDATE web_people SET last_at=now(),pages=CASE WHEN page=$2 THEN pages ELSE (SELECT coalesce(jsonb_agg(e),'[]') FROM (SELECT e FROM jsonb_array_elements($4::jsonb||pages) WITH ORDINALITY q(e,n) ORDER BY n LIMIT 25) z) END,first_page=CASE WHEN first_page='' THEN $2 ELSE first_page END,page=$2,page_title=$3,
		device=$5,browser=$6,lang=coalesce(nullif($7,''),lang),zone=coalesce(nullif($8,''),zone),came_from=CASE WHEN came_from='' THEN $9 ELSE came_from END,visitor=coalesce(nullif($10,''),visitor) WHERE id=$1`,
		p.ID, page, title, b, device, browser, cutRunes(clean(in.Lang), 20), cutRunes(clean(in.Zone), 60), cutRunes(clean(in.From), 300), map[bool]string{true: in.Visitor}[visitorKey.MatchString(in.Visitor)])
	if p.Conv != nil {
		s.Hub.ToPerm(x.Company, "inbox.view", "inbox.visitor", M{"id": *p.Conv})
	}
}

// ── writing ──

// webNew makes the person and the conversation with the first message.
func (s *Server) webNew(r *http.Request, x *webChat, in *webSaid) (*webPerson, error) {
	ctx := r.Context()
	if !s.limits.ok("webnew:"+s.ip(r), 20, time.Hour) {
		return nil, &Err{429, "slow_down", "Too many new chats from here. Try again later.", ""}
	}
	signed, err := s.webSigned(x, in)
	if err != nil {
		return nil, err
	}
	if signed != "" {
		if p, err := s.webBy(ctx, "chat_id=$1 AND signed=$2", x.ID, signed); err == nil {
			return p, nil
		}
	}
	p := &webPerson{Signed: signed}
	err = s.DB.Sys.QueryRow(ctx, "INSERT INTO web_people(company_id,chat_id,signed) VALUES($1,$2,$3) RETURNING id,nonce", x.Company, x.ID, signed).Scan(&p.ID, &p.Nonce)
	return p, err
}

// webKnow keeps what the visitor typed about themselves. It is never a proof, so it does not open the data of an existing contact.
func (s *Server) webKnow(ctx context.Context, x *webChat, a *metaAccount, p *webPerson, in *webSaid) error {
	name, mail, phone := cutRunes(plainName(in.Name), 100), strings.ToLower(strings.TrimSpace(clean(in.Email))), ""
	if mail != "" && !webMail.MatchString(mail) {
		return badField("email", "This is not an email address.")
	}
	if in.Phone != "" {
		if phone = NormPhone(clean(in.Phone), s.countryOf(ctx, x.Company)); len(phone) < 7 || len(phone) > 15 {
			return badField("phone", "This is not a phone number.")
		}
	}
	if name+mail+phone == "" || p.Signed != "" {
		return nil
	}
	p.Name, p.Email, p.Phone = first(name, p.Name), first(mail, p.Email), first(phone, p.Phone)
	if _, err := s.DB.Sys.Exec(ctx, "UPDATE web_people SET name=$2,email=$3,phone=$4 WHERE id=$1", p.ID, p.Name, p.Email, p.Phone); err != nil || p.Conv == nil {
		return err
	}
	return s.webLinkUp(ctx, x, a, p)
}

// webLinkUp makes a contact of somebody new. For somebody we may know it only leaves a hint for the team.
func (s *Server) webLinkUp(ctx context.Context, x *webChat, a *metaAccount, p *webPerson) error {
	var contact, known *int64
	if err := s.DB.Sys.QueryRow(ctx, "SELECT contact_id FROM conversations WHERE id=$1", *p.Conv).Scan(&contact); err != nil {
		return err
	}
	said := M{"name": p.Name, "email": p.Email, "phone": p.Phone}
	if contact == nil && p.Email+p.Phone != "" {
		if s.DB.Sys.QueryRow(ctx, "SELECT id FROM contacts WHERE company_id=$1 AND ($2<>'' AND lower(email)=$2 OR $3<>'' AND phone_norm=$3) ORDER BY id LIMIT 1", x.Company, p.Email, p.Phone).Scan(&known) != nil {
			phone := p.Phone
			if phone != "" {
				phone = "+" + phone
			}
			id, _, err := s.lead(ctx, x.Company, "webchat", leadIn{Name: p.Name, Phone: phone, Email: p.Email})
			if err != nil {
				return err
			}
			contact, known = &id, nil
		}
	}
	b, _ := json.Marshal(M{"said": said, "maybe": known})
	_, err := s.DB.Sys.Exec(ctx, "UPDATE conversations SET context=context||$2,contact_id=coalesce(contact_id,$3),peer_name=coalesce(nullif($4,''),peer_name) WHERE id=$1", *p.Conv, b, contact, p.Name)
	s.Hub.ToPerm(x.Company, "inbox.view", "inbox", M{"id": *p.Conv})
	return err
}

// webEnter finds or makes everything a message needs.
func (s *Server) webEnter(r *http.Request, x *webChat, in *webSaid) (*webPerson, *metaAccount, bool, error) {
	ctx := r.Context()
	if in.Trap != "" {
		return nil, nil, false, bad("This could not be sent.")
	}
	a, err := s.account(ctx, "a.id=$1 AND a.enabled", x.Account)
	if err != nil {
		return nil, nil, false, &Err{410, "off", "This chat is switched off.", ""}
	}
	p, fresh := s.webWho(ctx, x, in.Token), false
	if p == nil {
		if err = s.webMust(ctx, x, in); err != nil {
			return nil, nil, false, err
		}
		if p, err = s.webNew(r, x, in); err != nil {
			return nil, nil, false, err
		}
		fresh = true
	}
	if !s.limits.ok("websay:"+itoa(p.ID), 20, time.Minute) {
		return nil, nil, false, &Err{429, "slow_down", "That was fast. Please wait a moment.", ""}
	}
	if p.Conv == nil {
		if err = s.webKnow(ctx, x, a, p, in); err != nil {
			return nil, nil, false, err
		}
		conv, err := s.talk(ctx, a, "dm", "Visitor "+itoa(p.ID), p.Name)
		if err != nil {
			return nil, nil, false, err
		}
		p.Conv = &conv
		if _, err = s.DB.Sys.Exec(ctx, "UPDATE web_people SET conversation_id=$2,invite_id=nullif($3::bigint,0) WHERE id=$1", p.ID, conv, in.Invite); err != nil {
			return nil, nil, false, err
		}
		if p.Signed != "" && in.Who != nil {
			err = s.webProved(ctx, x, p, in)
		} else {
			err = s.webLinkUp(ctx, x, a, p)
		}
		if err != nil {
			return nil, nil, false, err
		}
		if i := slices.IndexFunc(x.Invites, func(i webInvite) bool { return i.ID == in.Invite }); i >= 0 {
			s.webInvited(ctx, x, in.Invite, "answered")
			b, _ := json.Marshal(M{"invite": x.Invites[i].Text})
			s.DB.Sys.Exec(ctx, "UPDATE conversations SET context=context||$2 WHERE id=$1", conv, b)
		}
	} else if err = s.webKnow(ctx, x, a, p, in); err != nil {
		return nil, nil, false, err
	}
	s.webSeen(ctx, x, p, in, r)
	return p, a, fresh, nil
}

// webMust checks what a visitor has to say before the first message.
func (s *Server) webMust(ctx context.Context, x *webChat, in *webSaid) error {
	if x.Ask != "must" || in.Who != nil && in.Who.Sign != "" {
		return nil
	}
	for _, k := range x.Fields {
		v := map[string]string{"name": in.Name, "email": in.Email, "phone": in.Phone}[k]
		if strings.TrimSpace(v) == "" {
			return badField(k, map[string]string{"name": "Tell us your name.", "email": "Tell us your email address.", "phone": "Tell us your phone number."}[k])
		}
	}
	return nil
}

func (s *Server) webSay(r *http.Request, x *webChat, in *webSaid) (any, error) {
	in.Text = strings.TrimSpace(strings.ReplaceAll(in.Text, "\x00", ""))
	if in.Text == "" || utf8.RuneCountInString(in.Text) > 4000 {
		return nil, badField("text", "Write a message of at most 4000 characters.")
	}
	if !webID.MatchString(in.ID) {
		return nil, bad("This could not be read.")
	}
	p, a, _, err := s.webEnter(r, x, in)
	if err != nil {
		return nil, err
	}
	ctx := context.WithoutCancel(r.Context()) // the page may close, the message counts
	media, kind := M{}, "text"
	if in.Payload != "" && s.webOffered(ctx, x, *p.Conv, in.Payload) {
		media["payload"], kind = in.Payload, "button"
	}
	if err = s.receive(ctx, a, "dm", "Visitor "+itoa(p.ID), "", "in", kind, in.Text, "web-"+itoa(p.ID)+"-"+in.ID, media, nil); err != nil {
		return nil, err
	}
	return s.webReply(ctx, x, p, in.After)
}

// webOffered says whether we really offered this button, so that nobody makes up an answer.
func (s *Server) webOffered(ctx context.Context, x *webChat, conv int64, payload string) (ok bool) {
	for i := range x.Menu.Starters {
		ok = ok || payload == fmt.Sprintf("start:%d", i)
	}
	for i := range x.Menu.Items {
		ok = ok || payload == fmt.Sprintf("menu:%d", i)
	}
	if !ok {
		b, _ := json.Marshal([]M{{"payload": payload}})
		s.DB.Sys.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM messages m JOIN chat_sent c ON c.company_id=m.company_id AND c.external_id=m.external_id WHERE m.conversation_id=$1 AND c.wire->'quick_replies' @> $2::jsonb)", conv, b).Scan(&ok)
	}
	return
}

func (s *Server) webReply(ctx context.Context, x *webChat, p *webPerson, after int64) (any, error) {
	l, err := s.webMessages(ctx, x, *p.Conv, after)
	return M{"t": s.webToken(p), "messages": l, "me": M{"name": p.Name, "email": p.Email, "phone": p.Phone}}, err
}

func (s *Server) webUpload(w http.ResponseWriter, r *http.Request, x *webChat) error {
	if !x.Files {
		return bad("Files cannot be sent here.")
	}
	if r.ContentLength > 11<<20 {
		return badField("file", "Choose a file of at most 10 MB.")
	}
	r.Body = http.MaxBytesReader(w, r.Body, 11<<20)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		return badField("file", "Choose a file of at most 10 MB.")
	}
	var in webSaid
	if json.Unmarshal([]byte(r.FormValue("in")), &in) != nil || !webID.MatchString(in.ID) {
		return bad("This could not be read.")
	}
	if !s.limits.ok("webfile:"+s.ip(r), 20, time.Hour) {
		return &Err{429, "slow_down", "Too many files. Try again later.", ""}
	}
	p, a, _, err := s.webEnter(r, x, &in)
	if err != nil {
		return err
	}
	var gone bool
	if s.DB.Sys.QueryRow(r.Context(), "SELECT blocked FROM conversations WHERE id=$1", *p.Conv).Scan(&gone); gone {
		return bad("Files cannot be sent here.")
	}
	f, err := s.takeFile(r, &Ident{Company: x.Company}, false)
	if err != nil {
		return err
	}
	ctx := context.WithoutCancel(r.Context())
	if err = s.receive(ctx, a, "dm", "Visitor "+itoa(p.ID), "", "in", f.kind(), "", "web-"+itoa(p.ID)+"-"+in.ID, M{"file": f.Token, "name": f.Name, "mime": f.Mime}, nil); err != nil {
		return err
	}
	out, err := s.webReply(ctx, x, p, in.After)
	if err == nil {
		writeJSON(w, 200, out)
	}
	return err
}

// webDo is all that only somebody with a conversation can do.
func (s *Server) webDo(r *http.Request, x *webChat, p *webPerson, act string, in *webSaid) (any, error) {
	ctx, conv := r.Context(), *p.Conv
	switch act {
	case "new":
		s.webSeen(ctx, x, p, in, r)
		return s.webReply(ctx, x, p, in.After)
	case "page":
		s.webSeen(ctx, x, p, in, r)
	case "typing":
		if s.limits.ok("webtype:"+itoa(conv), 1, 3*time.Second) {
			s.Hub.ToPerm(x.Company, "inbox.view", "inbox.visitor", M{"id": conv, "typing": true})
		}
	case "read":
		if _, err := s.DB.Sys.Exec(ctx, "UPDATE web_people SET seen_message=greatest(seen_message,$2),last_at=now() WHERE id=$1", p.ID, in.Message); err != nil {
			return nil, err
		}
		if t, err := s.DB.Sys.Exec(ctx, "UPDATE messages SET status='read' WHERE conversation_id=$1 AND id<=$2 AND direction='out' AND status IN ('sent','delivered')", conv, in.Message); err == nil && t.RowsAffected() > 0 {
			s.Hub.ToPerm(x.Company, "inbox.view", "inbox", M{"id": conv, "status": "read"})
		}
	case "me":
		a, err := s.account(ctx, "a.id=$1", x.Account)
		if err != nil {
			return nil, err
		}
		if err = s.webKnow(ctx, x, a, p, in); err != nil {
			return nil, err
		}
		return M{"me": M{"name": p.Name, "email": p.Email, "phone": p.Phone}}, nil
	case "rate":
		if in.Rating < 1 || in.Rating > 5 {
			return nil, badField("rating", "Choose 1 to 5.")
		}
		if t, err := s.DB.Sys.Exec(ctx, "UPDATE conversations SET rating=$2,rated_at=now() WHERE id=$1 AND NOT blocked", conv, in.Rating); err != nil || t.RowsAffected() == 0 {
			return nil, err
		}
		if in.Text = strings.TrimSpace(in.Text); in.Text != "" {
			b, _ := json.Marshal(M{"rated": cutRunes(in.Text, 1000)})
			s.DB.Sys.Exec(ctx, "UPDATE conversations SET context=context||$2 WHERE id=$1", conv, b)
		}
		s.Hub.ToPerm(x.Company, "inbox.view", "inbox", M{"id": conv})
		s.Emit(x.Company, "conversation.rated", M{"conversation_id": conv, "channel": "web", "rating": in.Rating})
	case "end":
		if _, err := s.DB.Sys.Exec(ctx, "UPDATE conversations SET status='closed',closed_at=now(),snoozed_until=NULL,ai_state='',ai_due_at=NULL,ai_reason='' WHERE id=$1 AND status='open'", conv); err != nil {
			return nil, err
		}
		s.Hub.ToPerm(x.Company, "inbox.view", "inbox", M{"id": conv})
		s.Emit(x.Company, "conversation.closed", M{"conversation_id": conv, "user_id": nil})
	default:
		return nil, notFound()
	}
	return nil, nil
}

// ── what a visitor sees ──

type webMessage struct {
	ID      int64     `json:"id"`
	Mine    bool      `json:"me"`
	Kind    string    `json:"kind"`
	Text    string    `json:"text"`
	At      time.Time `json:"at"`
	By      string    `json:"by,omitempty"`
	AI      bool      `json:"ai,omitempty"`
	CID     string    `json:"cid,omitempty"`
	File    M         `json:"file,omitempty"`
	Buttons []M       `json:"buttons,omitempty"`
	Cards   []M       `json:"cards,omitempty"`
}

// webMessages lists what was said, without notes, and without what a visitor should not see.
func (s *Server) webMessages(ctx context.Context, x *webChat, conv, after int64) ([]webMessage, error) {
	rows, err := s.DB.Sys.Query(ctx, `SELECT * FROM (SELECT m.id,m.direction,m.kind,m.body,m.created_at,m.media,m.ai,coalesce((SELECT name FROM users u WHERE u.id=m.user_id),''),coalesce(CASE WHEN m.ai THEN (SELECT g.name FROM ai_agents g JOIN conversations v ON v.ai_agent_id=g.id WHERE v.id=m.conversation_id) END,''),coalesce(c.wire,'{}'),coalesce(m.external_id,'')
		FROM messages m LEFT JOIN chat_sent c ON c.company_id=m.company_id AND c.external_id=m.external_id WHERE m.conversation_id=$1 AND m.id>$2 AND m.direction IN ('in','out') AND m.status<>'failed' AND NOT m.hidden AND NOT m.gone ORDER BY m.id DESC LIMIT 100) q ORDER BY 1`, conv, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []webMessage{}
	for rows.Next() {
		var m webMessage
		var dir, person, robot, ext string
		var media, wire M
		if err = rows.Scan(&m.ID, &dir, &m.Kind, &m.Text, &m.At, &media, &m.AI, &person, &robot, &wire, &ext); err != nil {
			return nil, err
		}
		if l := strings.SplitN(ext, "-", 3); dir == "in" && len(l) == 3 {
			m.CID = l[2]
		}
		if m.Mine = dir == "in"; !m.Mine {
			switch {
			case m.AI:
				m.By = robot
			case x.Names == "first":
				m.By = firstName(person)
			case x.Names == "full":
				m.By = person
			}
		}
		if t, _ := media["file"].(string); t != "" {
			m.File = M{"url": s.fileURL(t), "name": media["name"], "mime": media["mime"]}
		}
		if q, ok := wire["quick_replies"].([]any); ok {
			for _, b := range q {
				if b, ok := b.(map[string]any); ok {
					m.Buttons = append(m.Buttons, M{"t": b["title"], "p": b["payload"]})
				}
			}
		}
		if t, ok := wire["attachment"].(map[string]any); ok {
			p, _ := t["payload"].(map[string]any)
			for _, b := range objs(p["buttons"]) {
				m.Buttons = append(m.Buttons, M{"t": b["title"], "u": b["url"]})
			}
			for _, e := range objs(p["elements"]) {
				card := M{"title": e["title"], "text": e["subtitle"], "image": e["image_url"]}
				if l := objs(e["buttons"]); len(l) > 0 {
					card["u"] = l[0]["url"]
				}
				m.Cards = append(m.Cards, card)
			}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func objs(v any) (l []map[string]any) {
	a, _ := v.([]any)
	for _, x := range a {
		if m, ok := x.(map[string]any); ok {
			l = append(l, m)
		}
	}
	return
}

// webStream sends new messages the moment they are written.
func (s *Server) webStream(w http.ResponseWriter, r *http.Request, x *webChat, in *webSaid) error {
	ctx := r.Context()
	p := s.webWho(ctx, x, in.Token)
	if p == nil || p.Conv == nil {
		return notFound()
	}
	if s.web.pages(*p.Conv) >= 10 || !s.limits.ok("weblive:"+s.ip(r), 60, time.Minute) {
		return &Err{429, "slow_down", "Too many pages are open.", ""}
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("X-Accel-Buffering", "no")
	c := http.NewResponseController(w)
	ch := s.web.join(*p.Conv)
	here := func() { s.Hub.ToPerm(x.Company, "inbox.view", "inbox.visitor", M{"id": *p.Conv}) }
	defer func() {
		s.web.leave(*p.Conv, ch)
		s.DB.Sys.Exec(context.WithoutCancel(ctx), "UPDATE web_people SET last_at=now() WHERE id=$1", p.ID)
		here()
	}()
	s.DB.Sys.Exec(ctx, "UPDATE web_people SET last_at=now() WHERE id=$1", p.ID)
	here()
	put := func(v any) error {
		b, _ := json.Marshal(v)
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return err
		}
		return c.Flush()
	}
	after := in.After
	news := func() error {
		l, err := s.webMessages(ctx, x, *p.Conv, after)
		if err != nil || len(l) == 0 {
			return err
		}
		after = l[len(l)-1].ID
		return put(M{"messages": l})
	}
	if put(M{"open": s.webOpen(ctx, x)}) != nil || news() != nil {
		return nil
	}
	tick, end := time.NewTicker(20*time.Second), time.NewTimer(5*time.Minute)
	defer tick.Stop()
	defer end.Stop()
	for {
		var err error
		select {
		case <-ctx.Done():
			return nil
		case <-end.C:
			return nil // the page comes back, so nobody stays for ever on an old line
		case <-tick.C:
			if err = news(); err == nil {
				err = put(M{})
			}
		case what := <-ch:
			switch what {
			case "typing":
				err = put(M{"typing": true})
			case "stop": // the conversation is gone
				return nil
			default:
				err = news()
			}
		}
		if err != nil {
			return nil
		}
	}
}

// ── on our side ──

// keepSent is the way out for channels that we serve ourselves. The page reads the message from the conversation, only what
// does not fit there is kept beside it: buttons with their meaning, and cards.
func (s *Server) keepSent(ctx context.Context, a *metaAccount, ext string, m M) error {
	if m["quick_replies"] == nil && m["attachment"] == nil {
		return nil
	}
	b, _ := json.Marshal(m)
	_, err := s.DB.Sys.Exec(ctx, "INSERT INTO chat_sent(company_id,external_id,wire) VALUES($1,$2,$3) ON CONFLICT DO NOTHING", a.Company, ext, b)
	return err
}

// webVisitor is what the team sees next to a website conversation.
func (s *Server) webVisitor(ctx context.Context, tx pgx.Tx, conv int64) (json.RawMessage, error) {
	b, err := db.List(ctx, tx, `SELECT p.id,p.name,p.email,p.phone,p.signed<>'' AS signed,p.page,p.page_title,p.pages,p.came_from,p.lang,p.zone,p.device,p.browser,p.first_at,p.last_at,p.seen_message,p.mailed_on,w.name AS chat,w.id AS chat_id,w.mail_unread,
		(SELECT v.id FROM visitors v WHERE v.company_id=p.company_id AND v.key=p.visitor LIMIT 1) AS visitor_id,(SELECT i.name FROM web_invites i WHERE i.id=p.invite_id) AS invite FROM web_people p JOIN web_chats w ON w.id=p.chat_id WHERE p.conversation_id=$1`, conv)
	if err != nil || len(b) < 3 {
		return nil, err
	}
	var l []M
	if err = json.Unmarshal(b, &l); err != nil {
		return nil, err
	}
	l[0]["online"] = s.web.pages(conv) > 0
	return json.Marshal(l[0])
}

// webTick sends answers by email that a visitor did not see, because they left the page.
func (s *Server) webTick(ctx context.Context) {
	type late struct {
		ID, Company, Conv, Last    int64
		Email, Name, Public, Nonce string
		Title                      string
		Contact                    *int64
	}
	rows, err := s.DB.Sys.Query(ctx, `SELECT p.id,p.company_id,p.conversation_id,q.last,p.email,p.name,w.public_id,p.nonce,w.title,v.contact_id FROM web_people p JOIN web_chats w ON w.id=p.chat_id AND w.enabled AND w.mail_unread JOIN companies c ON c.id=p.company_id AND c.status<>'suspended' AND 'webchat'=ANY(c.modules)
		JOIN conversations v ON v.id=p.conversation_id AND NOT v.blocked
		JOIN LATERAL (SELECT max(m.id) AS last,min(m.created_at) AS at FROM messages m WHERE m.conversation_id=p.conversation_id AND m.direction='out' AND (m.user_id IS NOT NULL OR m.ai) AND m.id>greatest(p.seen_message,p.mailed_message) AND m.status<>'failed' AND NOT m.gone) q ON q.last IS NOT NULL
		WHERE p.email<>'' AND p.last_at>now()-interval '7 days' AND p.last_at<now()-interval '1 minute' AND q.at<now()-make_interval(mins=>w.mail_minutes) AND (p.mailed_on IS DISTINCT FROM current_date OR p.mails<5) LIMIT 50`)
	if err != nil {
		slog.Error("website chat", "err", err)
		return
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[late])
	if err != nil {
		slog.Error("website chat", "err", err)
		return
	}
	for _, p := range l {
		if s.web.pages(p.Conv) > 0 {
			continue
		}
		var said string
		if s.DB.Sys.QueryRow(ctx, "SELECT string_agg(coalesce(nullif(m.body,''),'['||m.kind||']'),E'\n\n' ORDER BY m.id) FROM messages m,web_people p WHERE p.id=$1 AND m.conversation_id=p.conversation_id AND m.direction='out' AND (m.user_id IS NOT NULL OR m.ai) AND m.id>greatest(p.seen_message,p.mailed_message) AND m.status<>'failed' AND NOT m.gone", p.ID).Scan(&said) != nil {
			continue
		}
		if t, err := s.DB.Sys.Exec(ctx, "UPDATE web_people SET mails=CASE WHEN mailed_on=current_date THEN mails+1 ELSE 1 END,mailed_on=current_date,mailed_message=$2 WHERE id=$1 AND mailed_message<$2", p.ID, p.Last); err != nil || t.RowsAffected() == 0 {
			continue
		}
		who := first(p.Title, s.brand(ctx, p.Company).Customer)
		if err := s.mail(ctx, outMail{Company: p.Company, Kind: "webchat", To: p.Email, Contact: deref(p.Contact), FromName: who, Subject: "Our answer to your message", Text: cutRunes(said, 6000) + "\n\nYou wrote to us in the chat on our website. You can go on there whenever you like.", Button: "Continue the chat", Link: s.webLink(p.Company, p.Public, p.ID, p.Nonce), Once: fmt.Sprintf("webchat:%d:%d", p.ID, p.Last)}); err != nil {
			slog.Warn("website chat email", "company", p.Company, "err", err)
			continue
		}
		s.Hub.ToPerm(p.Company, "inbox.view", "inbox.visitor", M{"id": p.Conv})
	}
}

func (s *Server) webRoutes() {
	s.public("GET /c/{file}", s.webFile)
	s.public("POST /c/{public}/{act}", s.webAct)
	s.public("GET /chat/{public}", s.webFull)
	h := s.handle
	h("POST /api/web-chats/{id}/secret", "webchat.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		key := secure.Token(24)
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			t, err := tx.Exec(r.Context(), "UPDATE web_chats SET secret_enc=$2 WHERE id=$1", n, s.Box.Seal(key))
			if err == nil && t.RowsAffected() == 0 {
				err = notFound()
			}
			return err
		})
		if err == nil {
			s.webCache.Clear()
			s.audit(r, id, "made a new secret", "web_chats", n, nil)
		}
		return M{"secret": key}, err
	})
	// The preview in the panel draws the window with settings that are not saved yet.
	h("POST /api/web-chats/preview", "inbox.view", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			Account                                               int64 `json:"account_id"`
			Title, Welcome, Away, Accent, Look, Side, Label, Lang string
			Ask                                                   string
			LinkText                                              string   `json:"link_text"`
			LinkURL                                               string   `json:"link_url"`
			Fields                                                []string `json:"ask_fields"`
			Files, Help                                           bool
			Words                                                 map[string]string
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Accent != "" && !hexColor.MatchString(in.Accent) {
			in.Accent = ""
		}
		x := &webChat{Company: id.Company, Title: in.Title, Welcome: in.Welcome, Away: in.Away, Accent: in.Accent, Look: in.Look, Side: in.Side, Label: in.Label, Lang: in.Lang, Ask: in.Ask, LinkText: in.LinkText, LinkURL: in.LinkURL, Fields: in.Fields, Files: in.Files, Help: in.Help, Words: in.Words, GapSide: 20, GapBottom: 20, Phones: true, OnlyOn: []string{}, NotOn: []string{}, Invites: []webInvite{}}
		s.DB.Sys.QueryRow(r.Context(), "SELECT menu FROM meta_accounts WHERE id=$1 AND company_id=$2", in.Account, id.Company).Scan(&x.Menu)
		return s.webConfig(r.Context(), x, false), nil
	})
	h("GET /api/inbox-sms", "meta.edit|outreach.edit", func(r *http.Request, id *Ident) (any, error) {
		on := true
		var n int64
		if err := s.DB.Sys.QueryRow(r.Context(), "SELECT coalesce((SELECT enabled FROM meta_accounts WHERE company_id=$1 AND channel='sms'),true),(SELECT count(*) FROM sms WHERE company_id=$1 AND direction='in' AND created_at>now()-interval '30 days')", id.Company).Scan(&on, &n); err != nil {
			return nil, err
		}
		_, err := s.smsFrom(r.Context(), id.Company, 0)
		return M{"on": on, "received_30d": n, "ready": err == nil}, nil
	})
	h("PUT /api/inbox-sms", "meta.edit|outreach.edit", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			On bool `json:"on"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if !id.moduleOn(smsMod) {
			return nil, forbidden()
		}
		if _, err := s.smsAccount(r.Context(), id.Company); err != nil && !db.NotFound(err) {
			return nil, err
		}
		_, err := s.DB.Sys.Exec(r.Context(), "UPDATE meta_accounts SET enabled=$2 WHERE company_id=$1 AND channel='sms'", id.Company, in.On)
		s.audit(r, id, "changed", "inbox_sms", 0, M{"on": in.On})
		return nil, err
	})
}

// webFileOf opens a file that a visitor sent.
func (s *Server) webFileOf(ctx context.Context, company int64, m M) (*os.File, string, error) {
	t, _ := m["file"].(string)
	var mime string
	if t == "" || s.DB.Sys.QueryRow(ctx, "SELECT mime FROM media_files WHERE token=$1 AND company_id=$2", t, company).Scan(&mime) != nil {
		return nil, "", notFound()
	}
	f, err := os.Open(s.mediaPath(t))
	if err != nil {
		return nil, "", notFound()
	}
	return f, mime, nil
}

// ── report ──

func webReport(sp span, one, list query, grid func(cols, table, at, where string) string) {
	const chats = " FROM conversations v JOIN meta_accounts a ON a.id=v.account_id AND a.channel='web' LEFT JOIN web_people p ON p.conversation_id=v.id "
	const when = " WHERE v.created_at>=$1 AND v.created_at<$2 "
	const answer = "(SELECT min(m.created_at) FROM messages m WHERE m.conversation_id=v.id AND m.direction='out' AND (m.user_id IS NOT NULL OR m.ai))"
	const person = "EXISTS (SELECT 1 FROM messages m WHERE m.conversation_id=v.id AND m.direction='out' AND m.user_id IS NOT NULL)"
	const robot = "EXISTS (SELECT 1 FROM messages m WHERE m.conversation_id=v.id AND m.ai)"
	one("totals", "SELECT count(*) AS chats,count(*) FILTER (WHERE "+answer+" IS NULL) AS missed,count(*) FILTER (WHERE "+robot+" AND NOT "+person+" AND v.ai_state<>'handed') AS by_ai,count(*) FILTER (WHERE "+person+") AS by_people,coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM "+answer+"-v.created_at)),0)::int AS wait,count(*) FILTER (WHERE v.contact_id IS NOT NULL) AS contacts,count(*) FILTER (WHERE EXISTS (SELECT 1 FROM chat_orders o WHERE o.conversation_id=v.id)) AS orders,round(avg(v.rating),1)::float8 AS stars,count(v.rating) AS rated"+chats+when, sp.from, sp.to)
	list("series", grid("count(x.id) AS chats", "conversations", "created_at", " AND x.account_id IN (SELECT id FROM meta_accounts WHERE channel='web')"), sp.from, sp.to, sp.tz)
	list("hours", "SELECT h AS name,(SELECT count(*)"+chats+when+"AND extract(hour FROM v.created_at AT TIME ZONE $3)=h) AS n FROM generate_series(0,23) h ORDER BY h", sp.from, sp.to, sp.tz)
	list("pages", "SELECT coalesce(nullif(p.first_page,''),'Not known') AS name,count(*) AS chats,count(*) FILTER (WHERE "+answer+" IS NULL) AS missed,count(*) FILTER (WHERE v.contact_id IS NOT NULL) AS contacts"+chats+when+"GROUP BY 1 ORDER BY 2 DESC LIMIT 15", sp.from, sp.to)
	list("rows", "SELECT a.name,count(*) AS chats,count(*) FILTER (WHERE "+answer+" IS NULL) AS missed,count(*) FILTER (WHERE "+robot+" AND NOT "+person+") AS by_ai,coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM "+answer+"-v.created_at)),0)::int AS wait,round(avg(v.rating),1)::float8 AS stars"+chats+when+"GROUP BY a.id ORDER BY 2 DESC", sp.from, sp.to)
	list("people", "SELECT u.name,count(DISTINCT v.id) AS chats,count(m.id) AS messages,round(avg(v.rating) FILTER (WHERE v.assignee_id=u.id),1)::float8 AS stars FROM messages m JOIN users u ON u.id=m.user_id JOIN conversations v ON v.id=m.conversation_id JOIN meta_accounts a ON a.id=v.account_id AND a.channel='web' WHERE m.direction='out' AND m.created_at>=$1 AND m.created_at<$2 GROUP BY u.id ORDER BY 2 DESC LIMIT 50", sp.from, sp.to)
	list("invites", "SELECT i.name,sum(d.shown)::int AS shown,sum(d.opened)::int AS opened,sum(d.answered)::int AS answered FROM web_invite_days d JOIN web_invites i ON i.id=d.invite_id WHERE d.day>=($1::timestamptz AT TIME ZONE $3)::date AND d.day<=($2::timestamptz AT TIME ZONE $3)::date GROUP BY i.id ORDER BY 2 DESC LIMIT 30", sp.from, sp.to, sp.tz)
	list("devices", "SELECT coalesce(nullif(p.device,''),'Not known') AS name,count(*) AS n"+chats+when+"GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
}
