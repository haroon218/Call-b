package api

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// WhatsApp numbers: health, profile and cost. Who may get offers, who is blocked, and links that open a chat.

func whatsappResources() {
	define(&Resource{Name: "chat_links", Module: "meta|" + appsMod, Label: "Chat links", One: "chat link", Table: "short_links", View: "meta.edit", Edit: "meta.edit", Search: []string{"name", "text"}, Order: "t.id DESC", Where: "t.kind='chat'", Empty: "A link or QR code that opens a chat with you. You see how many people used it.",
		Extra:  "t.code,t.clicks,t.calls,t.clicked_at,t.created_at,(SELECT channel FROM meta_accounts a WHERE a.id=t.account_id) AS channel,(SELECT count(*) FROM conversations v WHERE v.link_id=t.id) AS chats",
		Fields: []Field{f("name", "Name", "text").R().L().H("Where you use it, for example Shop window or Flyer March."), f("account_id", "Account", "ref").To("chat_accounts").R().O().L(), f("text", "First message", "text").L().H("WhatsApp only: the customer finds this text already written."), f("opens", "Opens", "enum").E("chat", "call").D("chat").L().H("A call link works for WhatsApp numbers that take calls.")},
		Before: func(h *hook) error {
			if !h.New {
				return nil
			}
			var ch string
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT channel FROM meta_accounts WHERE id=$1::text::bigint", fmt.Sprint(h.Vals["account_id"])).Scan(&ch); err != nil || !slices.Contains([]string{"whatsapp", "facebook", "instagram", "telegram", "line", "viber"}, ch) {
				return badField("account_id", "Choose a WhatsApp number, Facebook page, Instagram account, or a bot of Telegram, LINE or Viber.")
			}
			if h.str("opens") == "call" {
				var on bool
				if h.Tx.QueryRow(h.R.Context(), "SELECT enabled FROM wa_lines WHERE account_id=$1::text::bigint", fmt.Sprint(h.Vals["account_id"])).Scan(&on); !on {
					return badField("opens", "Switch on calls for this number first, on the page Call numbers.")
				}
			}
			return nil
		}})
	resources["contacts"].Extra = strings.TrimPrefix(resources["contacts"].Extra+",t.marketing_off_at,t.marketing_off_by,t.marketing_on_at,t.marketing_on_from", ",")
}

func shortCode() string {
	b := make([]byte, 9)
	rand.Read(b)
	const abc = "abcdefghijkmnpqrstuvwxyz23456789"
	for i := range b {
		b[i] = abc[b[i]%32]
	}
	return string(b)
}

func (s *Server) whatsappRoutes() {
	h := s.handle
	h("GET /api/meta/numbers", "meta.edit", s.numbers)
	h("GET /api/meta/accounts/{id}/profile", "meta.edit", s.profileGet)
	h("PUT /api/meta/accounts/{id}/profile", "meta.edit", s.profileSet)
	h("PUT /api/meta/accounts/{id}/consent", "meta.edit", s.consentSet)
	h("PUT /api/meta/accounts/{id}/rates", "meta.edit", s.ratesSet)
	h("PUT /api/inbox/{id}/block", "inbox.reply", s.block)
	h("PUT /api/contacts/{id}/marketing", "inbox.reply|contacts.edit", s.marketingSet)
	h("GET /api/meta/opt-outs", "meta.edit", s.optOuts)
	s.public("GET /l/{code}", s.follow)
}

// ── who we talk to ──

// People with a WhatsApp username may hide their number. Meta then sends an ID like US.13491208655302741918.
var waUser = regexp.MustCompile(`^[A-Z]{2}\.[A-Za-z0-9.]+$`)

// waTo puts the receiver into a message.
func waTo(peer string, m M) M {
	out := M{"messaging_product": "whatsapp", "recipient_type": "individual"}
	for k, v := range m {
		out[k] = v
	}
	if waUser.MatchString(peer) {
		out["recipient"] = peer
	} else {
		out["to"] = peer
	}
	return out
}

// waPeer finds the key of the conversation. The same person can write with and without their number.
func (s *Server) waPeer(ctx context.Context, a *metaAccount, phone, user string) string {
	if user == "" {
		return phone
	}
	var id int64
	var peer string
	err := s.DB.Sys.QueryRow(ctx, "SELECT id,peer_id FROM conversations WHERE account_id=$1 AND kind='dm' AND peer_user=$2 ORDER BY id LIMIT 1", a.ID, user).Scan(&id, &peer)
	if phone == "" {
		return first(peer, user)
	}
	if err == nil && waUser.MatchString(peer) { // now we also know the number
		var other bool
		s.DB.Sys.QueryRow(ctx, "SELECT exists(SELECT 1 FROM conversations WHERE account_id=$1 AND kind='dm' AND peer_id=$2)", a.ID, phone).Scan(&other)
		if other {
			s.DB.Sys.Exec(ctx, "UPDATE conversations SET peer_user='' WHERE id=$1", id)
		} else {
			s.DB.Sys.Exec(ctx, "UPDATE conversations SET peer_id=$2 WHERE id=$1", id, phone)
			s.DB.Sys.Exec(ctx, "UPDATE contacts SET phone='+'||$2,phone_norm=$2 WHERE company_id=$1 AND wa_user_id=$3 AND phone_norm='' AND NOT EXISTS (SELECT 1 FROM contacts x WHERE x.company_id=$1 AND x.phone_norm=$2)", a.Company, phone, user)
		}
	}
	return phone
}

// newPerson makes a contact for someone who wrote on WhatsApp.
func (s *Server) newPerson(ctx context.Context, a *metaAccount, peer, name string) *int64 {
	var id int64
	if waUser.MatchString(peer) {
		if s.DB.Sys.QueryRow(ctx, "SELECT id FROM contacts WHERE company_id=$1 AND wa_user_id=$2 LIMIT 1", a.Company, peer).Scan(&id) == nil {
			return &id
		}
		if err := s.DB.Sys.QueryRow(ctx, "INSERT INTO contacts(company_id,name,source,wa_user_id) VALUES($1,$2,'whatsapp',$3) RETURNING id", a.Company, first(name, "WhatsApp user"), peer).Scan(&id); err != nil {
			slog.Error("contact from WhatsApp", "err", err)
			return nil
		}
		s.Emit(a.Company, "contact.created", M{"id": id, "contact_id": id, "name": name, "phone": "", "source": "whatsapp"})
		return &id
	}
	id, _, err := s.lead(ctx, a.Company, "whatsapp", leadIn{Name: first(name, peer), Phone: "+" + peer})
	if err != nil {
		return nil
	}
	return &id
}

// ── who may get offers ──

// consent switches offers on or off for everybody with this number or user ID.
func (s *Server) consent(ctx context.Context, company int64, peer string, on bool, by string) {
	sql := "UPDATE contacts SET marketing_off_at=coalesce(marketing_off_at,now()),marketing_off_by=CASE WHEN marketing_off_at IS NULL THEN $3 ELSE marketing_off_by END,marketing_on_at=NULL,marketing_on_from='' WHERE company_id=$1 AND $2<>'' AND (phone_norm=$2 OR alt_norm=$2 OR wa_user_id=$2) RETURNING id"
	if on {
		sql = "UPDATE contacts SET marketing_off_at=NULL,marketing_off_by='',marketing_on_at=now(),marketing_on_from=$3 WHERE company_id=$1 AND $2<>'' AND (phone_norm=$2 OR alt_norm=$2 OR wa_user_id=$2) RETURNING id"
	}
	var id int64
	if err := s.DB.Sys.QueryRow(ctx, sql, company, peer, by).Scan(&id); err != nil {
		if !db.NotFound(err) {
			slog.Error("consent", "err", err)
		}
		return
	}
	s.Emit(company, map[bool]string{true: "contact.opted_in", false: "contact.opted_out"}[on], M{"contact_id": id, "phone": peer, "channel": "whatsapp", "by": by})
}

func (s *Server) optedOut(ctx context.Context, company int64, peer string) (off bool) {
	s.DB.Sys.QueryRow(ctx, "SELECT exists(SELECT 1 FROM contacts WHERE company_id=$1 AND (phone_norm=$2 OR alt_norm=$2 OR wa_user_id=$2) AND marketing_off_at IS NOT NULL) OR exists(SELECT 1 FROM dnc WHERE company_id=$1 AND phone=$2)", company, peer).Scan(&off)
	return
}

var errOptedOut = conflict("This person does not want offers from you.")

// stopWord handles "STOP" and "START" from the customer.
func (s *Server) stopWord(ctx context.Context, a *metaAccount, c *conv, text string) bool {
	var stop, start []string
	var bye, hello string
	if a.Channel != "whatsapp" && !chatApp(a.Channel) || len(text) > 60 || s.DB.Sys.QueryRow(ctx, "SELECT stop_words,start_words,stop_text,start_text FROM meta_accounts WHERE id=$1", a.ID).Scan(&stop, &start, &bye, &hello) != nil {
		return false
	}
	is := func(l []string) bool {
		return slices.ContainsFunc(l, func(w string) bool { return plainText(w) != "" && plainText(w) == plainText(text) })
	}
	if a.Channel != "whatsapp" { // these people are no phone numbers, so the answer is kept with the chat
		t := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(text)), "/")
		off := t == "stop" || is(stop)
		if !off && (!is(start) || t == "start") {
			return false
		}
		var was bool
		if s.DB.Sys.QueryRow(ctx, "SELECT offers FROM chat_app_people WHERE conversation_id=$1", c.id).Scan(&was) != nil || was != off {
			return false
		}
		s.appOffers(ctx, a, c, !off)
		if say := map[bool]string{true: bye, false: hello}[off]; say != "" {
			if err := s.post(ctx, a, c, content{Text: say}, "", nil); err != nil {
				slog.Warn("opt-out answer", "err", err)
			}
		}
		return true
	}
	off := is(stop)
	if !off && (!is(start) || !s.optedOut(ctx, a.Company, c.peer)) {
		return false
	}
	s.consent(ctx, a.Company, c.peer, !off, "customer")
	if say := map[bool]string{true: bye, false: hello}[off]; say != "" {
		if err := s.post(ctx, a, c, content{Text: say}, "", nil); err != nil {
			slog.Warn("opt-out answer", "err", err)
		}
	}
	return true
}

func (s *Server) marketingSet(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		On   bool   `json:"on"`
		From string `json:"from"` // where the person agreed
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	sql := "UPDATE contacts SET marketing_off_at=now(),marketing_off_by='team',marketing_on_at=NULL,marketing_on_from='' WHERE id=$1 AND $2=$2"
	if in.On {
		if in.From = strings.TrimSpace(in.From); in.From == "" {
			return nil, badField("from", "Write where this person agreed to get offers.")
		}
		sql = "UPDATE contacts SET marketing_off_at=NULL,marketing_off_by='',marketing_on_at=now(),marketing_on_from=$2 WHERE id=$1"
	}
	err = s.agree(r.Context(), id.Company, id.because(in.From), func(tx pgx.Tx) error {
		t, err := tx.Exec(r.Context(), sql, n, cutRunes(in.From, 200))
		if err == nil && t.RowsAffected() == 0 {
			err = notFound()
		}
		return err
	})
	if err == nil {
		s.audit(r, id, map[bool]string{true: "allowed offers", false: "stopped offers"}[in.On], "contacts", n, M{"from": in.From})
		s.Emit(id.Company, map[bool]string{true: "contact.opted_in", false: "contact.opted_out"}[in.On], M{"contact_id": n, "channel": "whatsapp", "by": "team"})
		s.changed("contacts", id.Company)
	}
	return nil, err
}

func (s *Server) optOuts(r *http.Request, id *Ident) (any, error) {
	out := M{}
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if out["rows"], err = db.List(r.Context(), tx, "SELECT id,name,phone_norm AS phone,marketing_off_at,marketing_off_by FROM contacts WHERE marketing_off_at IS NOT NULL AND ($1='' OR name ILIKE '%'||$1||'%' OR phone_norm LIKE '%'||$1||'%') ORDER BY marketing_off_at DESC LIMIT 500", r.URL.Query().Get("q")); err != nil {
			return
		}
		out["totals"], err = db.One(r.Context(), tx, "SELECT count(*) FILTER (WHERE marketing_off_at IS NOT NULL) AS off,count(*) FILTER (WHERE marketing_off_at>now()-interval '30 days') AS off_30d,count(*) FILTER (WHERE marketing_on_at IS NOT NULL) AS agreed,count(*) AS contacts FROM contacts")
		return
	})
	return out, err
}

func (s *Server) consentSet(r *http.Request, id *Ident) (any, error) {
	a, err := s.ownAccount(r, id, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Stop  []string `json:"stop_words"`
		Start []string `json:"start_words"`
		Bye   string   `json:"stop_text"`
		Hello string   `json:"start_text"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if len(in.Stop) == 0 || len(in.Stop) > 30 || len(in.Start) > 30 {
		return nil, badField("stop_words", "Keep at least one word, so customers can stop your offers.")
	}
	return nil, s.tenant(r, id, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), "UPDATE meta_accounts SET stop_words=$2,start_words=$3,stop_text=$4,start_text=$5 WHERE id=$1", a.ID, in.Stop, in.Start, cutRunes(in.Bye, 1000), cutRunes(in.Hello, 1000))
		return err
	})
}

// ── numbers ──

const numberFields = "display_phone_number,verified_name,quality_rating,messaging_limit_tier,name_status,code_verification_status,status,throughput"

func (s *Server) numbers(r *http.Request, id *Ident) (any, error) {
	out := M{}
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out["rows"], err = db.List(r.Context(), tx, `SELECT a.id,a.name,a.external_id,a.enabled,a.info,a.info_at,a.last_event_at,a.rates,a.rate_currency,a.stop_words,a.start_words,a.stop_text,a.start_text,a.catalog_id,
			(SELECT count(*) FROM conversations v WHERE v.account_id=a.id AND v.blocked) AS blocked,
			(SELECT json_agg(x ORDER BY x.kind) FROM (SELECT coalesce(nullif(m.price_kind,''),'unknown') AS kind,count(*) FILTER (WHERE m.billable) AS paid,count(*) FILTER (WHERE m.billable IS FALSE) AS free,count(*) FILTER (WHERE m.billable IS NULL) AS waiting,
				round((count(*) FILTER (WHERE m.billable)*coalesce((a.rates->>coalesce(nullif(m.price_kind,''),'unknown'))::numeric,0)),2) AS cost
				FROM messages m JOIN conversations v ON v.id=m.conversation_id WHERE v.account_id=a.id AND m.direction='out' AND m.status<>'failed' AND m.created_at>=date_trunc('month',now()) GROUP BY 1) x) AS month
			FROM meta_accounts a WHERE a.channel='whatsapp' ORDER BY a.name`)
		return
	})
	return out, err
}

func (s *Server) keepInfo(ctx context.Context, a *metaAccount, info M) {
	b, _ := json.Marshal(info)
	s.DB.Sys.Exec(ctx, "UPDATE meta_accounts SET info=$2,info_at=now() WHERE id=$1", a.ID, b)
}

// numberChanged reads the state of the number again and tells the people in charge.
func (s *Server) numberChanged(ctx context.Context, via *metaAccount, what string) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT id FROM meta_accounts WHERE company_id=$1 AND channel='whatsapp' AND waba_id=$2 AND enabled", via.Company, via.WABA)
	if err != nil {
		return
	}
	l, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, n := range l {
		if a, err := s.account(ctx, "a.id=$1", n); err == nil {
			var info M
			if s.g(ctx, a.Token, "GET", a.External, url.Values{"fields": {numberFields}}, nil, &info) == nil {
				s.keepInfo(ctx, a, info)
			}
		}
	}
	s.Hub.ToPerm(via.Company, "meta.edit", "notice", M{"text": what, "kind": "error"})
	s.Emit(via.Company, "whatsapp.number_changed", M{"text": what, "account_id": via.ID})
}

func (s *Server) ratesSet(r *http.Request, id *Ident) (any, error) {
	a, err := s.ownAccount(r, id, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Rates    map[string]float64 `json:"rates"`
		Currency string             `json:"currency"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if !regexp.MustCompile(`^[A-Z]{3}$`).MatchString(in.Currency) {
		return nil, badField("currency", "Use a currency code such as USD.")
	}
	for k, v := range in.Rates {
		if !slices.Contains([]string{"marketing", "marketing_lite", "utility", "authentication", "service"}, k) || v < 0 || v > 1000 {
			return nil, badField("rates", "Enter a price of 0 or more for each kind of message.")
		}
	}
	b, _ := json.Marshal(in.Rates)
	return nil, s.tenant(r, id, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), "UPDATE meta_accounts SET rates=$2,rate_currency=$3 WHERE id=$1", a.ID, b, in.Currency)
		return err
	})
}

type waProfile struct {
	About    string   `json:"about,omitempty"`
	Address  string   `json:"address"`
	Descr    string   `json:"description"`
	Email    string   `json:"email"`
	Websites []string `json:"websites"`
	Vertical string   `json:"vertical,omitempty"`
	Picture  string   `json:"profile_picture_url,omitempty"`
	Handle   string   `json:"profile_picture_handle,omitempty"`
	Product  string   `json:"messaging_product,omitempty"`
	File     int64    `json:"file_id,omitempty"`
}

func (s *Server) waAccount(r *http.Request, id *Ident) (*metaAccount, error) {
	a, err := s.ownAccount(r, id, "id")
	if err == nil && a.Channel != "whatsapp" {
		err = bad("This works for WhatsApp numbers only.")
	}
	return a, err
}

func (s *Server) profileGet(r *http.Request, id *Ident) (any, error) {
	a, err := s.waAccount(r, id)
	if err != nil {
		return nil, err
	}
	var out struct{ Data []waProfile }
	if err = s.g(r.Context(), a.Token, "GET", a.External+"/whatsapp_business_profile", url.Values{"fields": {"about,address,description,email,profile_picture_url,websites,vertical"}}, nil, &out); err != nil {
		return nil, metaErr(err)
	}
	if len(out.Data) == 0 {
		return waProfile{}, nil
	}
	return out.Data[0], nil
}

func (s *Server) profileSet(r *http.Request, id *Ident) (any, error) {
	a, err := s.waAccount(r, id)
	if err != nil {
		return nil, err
	}
	var in waProfile
	if err = body(r, &in); err != nil {
		return nil, err
	}
	for f, x := range map[string]struct {
		v string
		n int
	}{"about": {in.About, 139}, "address": {in.Address, 256}, "description": {in.Descr, 512}, "email": {in.Email, 128}} {
		if len([]rune(x.v)) > x.n {
			return nil, badField(f, fmt.Sprintf("WhatsApp allows %d characters.", x.n))
		}
	}
	in.Websites = slices.DeleteFunc(in.Websites, func(w string) bool { return strings.TrimSpace(w) == "" })
	if len(in.Websites) > 2 || slices.ContainsFunc(in.Websites, func(w string) bool { return !strings.HasPrefix(w, "https://") && !strings.HasPrefix(w, "http://") }) {
		return nil, badField("websites", "WhatsApp allows two websites that start with https://.")
	}
	if in.File != 0 {
		f, err := s.fileOf(r.Context(), id.Company, in.File)
		if err != nil || f.kind() != "image" {
			return nil, badField("file_id", "Choose a picture.")
		}
		if in.Handle, err = s.handle_(r.Context(), a, f); err != nil {
			return nil, metaErr(err)
		}
	}
	in.File, in.Picture, in.Product = 0, "", "whatsapp"
	if err = s.g(r.Context(), a.Token, "POST", a.External+"/whatsapp_business_profile", nil, in, nil); err != nil {
		return nil, metaErr(err)
	}
	s.audit(r, id, "changed", "whatsapp_profile", a.ID, nil)
	return nil, nil
}

func (s *Server) block(r *http.Request, id *Ident) (any, error) {
	c, a, err := s.loadConv(r, id)
	if err != nil {
		return nil, err
	}
	var in struct {
		On bool `json:"on"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if a.Channel == "whatsapp" {
		method := map[bool]string{true: "POST", false: "DELETE"}[in.On]
		if err = s.g(r.Context(), a.Token, method, a.External+"/block_users", nil, M{"messaging_product": "whatsapp", "block_users": []M{{"user": c.peer}}}, nil); err != nil {
			return nil, metaErr(err)
		}
	}
	_, err = s.DB.Sys.Exec(r.Context(), "UPDATE conversations SET blocked=$2,status=CASE WHEN $2 THEN 'closed' ELSE status END,unread=0,ai_due_at=NULL WHERE id=$1", c.id, in.On)
	s.audit(r, id, map[bool]string{true: "blocked", false: "unblocked"}[in.On], "conversations", c.id, M{"name": c.name})
	s.Hub.ToPerm(id.Company, "inbox.view", "inbox", M{"id": c.id})
	return nil, err
}

// ── links ──

// chatURL is the address that opens a chat with the account.
func chatURL(channel, external, code, text string, info M) string {
	switch channel {
	case "whatsapp":
		n := regexp.MustCompile(`\D`).ReplaceAllString(fmt.Sprint(info["display_phone_number"]), "")
		if n == "" {
			return ""
		}
		u := "https://wa.me/" + n
		if text != "" {
			u += "?text=" + strings.ReplaceAll(url.QueryEscape(text), "+", "%20")
		}
		return u
	case "facebook":
		return "https://m.me/" + external + "?ref=" + code
	case "telegram":
		if u, _ := info["username"].(string); u != "" {
			return "https://t.me/" + url.PathEscape(u) + "?start=" + code
		}
	case "line": // LINE has no place for a code, so it stands in the message that is written for the customer
		if u, _ := info["username"].(string); u != "" {
			return "https://line.me/R/oaMessage/" + url.QueryEscape(u) + "/?" + strings.ReplaceAll(url.QueryEscape(first(text, "Hello")+" (#"+code+")"), "+", "%20")
		}
	case "viber":
		if u, _ := info["username"].(string); u != "" {
			return "viber://pa?chatURI=" + url.QueryEscape(u) + "&context=" + code
		}
	case "instagram":
		if u, _ := info["username"].(string); u != "" {
			return "https://ig.me/m/" + url.PathEscape(u) + "?ref=" + code
		}
	}
	return ""
}

// follow counts a click and sends the visitor on.
func (s *Server) follow(w http.ResponseWriter, r *http.Request) error {
	var kind, to, text, channel, external, code, opens string
	var info M
	err := s.DB.Sys.QueryRow(r.Context(), "SELECT l.opens,l.kind,l.url,l.text,l.code,coalesce(a.channel,''),coalesce(a.external_id,''),coalesce(a.info,'{}') FROM short_links l LEFT JOIN meta_accounts a ON a.id=l.account_id WHERE l.code=$1", r.PathValue("code")).Scan(&opens, &kind, &to, &text, &code, &channel, &external, &info)
	if err != nil {
		return notFound()
	}
	if opens == "call" && channel == "whatsapp" {
		to = strings.Split(strings.Replace(chatURL(channel, external, code, "", info), "wa.me/", "wa.me/call/", 1), "?")[0]
		if to == "" {
			return conflict("This link does not work yet. The account must be checked first.")
		}
		to += "?biz_payload=" + code
	} else if kind == "chat" {
		if to = chatURL(channel, external, code, text, info); to == "" {
			return conflict("This link does not work yet. The account must be checked first.")
		}
	}
	if u, err := url.Parse(to); err != nil || u.Scheme != "https" && u.Scheme != "http" && (u.Scheme != "viber" || channel != "viber") {
		return notFound()
	}
	// The preview robots of chat apps are not people.
	if ua := strings.ToLower(r.UserAgent()); r.Method == "GET" && !regexp.MustCompile(`bot|crawl|spider|facebookexternalhit|whatsapp/|preview`).MatchString(ua) {
		s.DB.Sys.Exec(r.Context(), "UPDATE short_links SET clicks=clicks+1,clicked_at=now() WHERE code=$1", code)
		if kind == "message" {
			s.clicked(r.Context(), code)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, to, http.StatusFound)
	return nil
}

// cameFrom remembers which chat link brought a conversation.
func (s *Server) cameFrom(ctx context.Context, a *metaAccount, conv int64, ref, text string) {
	if ref == "" && (a.Channel != "whatsapp" || text == "") {
		return
	}
	s.DB.Sys.Exec(ctx, "UPDATE conversations v SET link_id=l.id,link_at=now() FROM short_links l WHERE v.id=$1 AND l.account_id=$2 AND l.kind='chat' AND ($3<>'' AND l.code=$3 OR $3='' AND l.text<>'' AND lower(trim(l.text))=lower(trim($4)))", conv, a.ID, ref, text)
}

// whatsappReport shows what WhatsApp costs, and what forms, links and the catalogue bring.
func whatsappReport(sp span, one, list query) {
	const in = "created_at>=$1 AND created_at<$2"
	const out = "FROM messages m JOIN conversations v ON v.id=m.conversation_id JOIN meta_accounts a ON a.id=v.account_id AND a.channel='whatsapp' WHERE m.direction='out' AND m.created_at>=$1 AND m.created_at<$2"
	const kind = "coalesce(nullif(m.price_kind,''),'unknown')"
	const sums = "count(*) AS sent,count(*) FILTER (WHERE m.status IN ('delivered','read')) AS delivered,count(*) FILTER (WHERE m.status='read') AS read,count(*) FILTER (WHERE m.status='failed') AS failed,count(*) FILTER (WHERE m.billable AND m.status<>'failed') AS paid,count(*) FILTER (WHERE m.billable IS FALSE) AS free,round(coalesce(sum(CASE WHEN m.billable AND m.status<>'failed' THEN coalesce((a.rates->>" + kind + ")::numeric,0) END),0),2)::float8 AS cost"
	one("totals", "SELECT "+sums+",coalesce(max(a.rate_currency),'') AS currency,count(DISTINCT a.rate_currency) FILTER (WHERE a.rate_currency<>'')>1 AS mixed,(SELECT count(*) FROM chat_form_answers WHERE "+in+") AS forms,(SELECT count(*) FROM short_links WHERE clicked_at>=$1 AND clicked_at<$2) AS links "+out, sp.from, sp.to)
	one("orders", "SELECT count(*) AS n,count(*) FILTER (WHERE status='cancelled') AS cancelled,coalesce(sum("+inCur("amount", "currency", "$3")+") FILTER (WHERE status<>'cancelled'),0)::float8 AS amount,$3::text AS currency FROM chat_orders WHERE kind='order' AND "+in, sp.from, sp.to, sp.cur)
	list("series", "SELECT to_char(d,'YYYY-MM-DD') AS t,count(m.id) FILTER (WHERE m.billable) AS paid,count(m.id) FILTER (WHERE m.billable IS NOT TRUE) AS free FROM generate_series(($1::timestamptz AT TIME ZONE $3)::date,(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date,interval '1 day') d LEFT JOIN (SELECT m.id,m.billable,(m.created_at AT TIME ZONE $3)::date AS day "+out+") m ON m.day=d::date GROUP BY d ORDER BY d", sp.from, sp.to, sp.tz)
	list("kinds", "SELECT "+kind+" AS name,a.rate_currency AS currency,"+sums+" "+out+" GROUP BY 1,2 ORDER BY sent DESC", sp.from, sp.to)
	list("numbers", "SELECT a.name,a.info->>'quality_rating' AS quality,a.rate_currency AS currency,"+sums+" "+out+" GROUP BY a.id ORDER BY sent DESC", sp.from, sp.to)
	list("forms", "SELECT f.name,count(*) AS n FROM chat_form_answers x JOIN chat_forms f ON f.id=x.form_id WHERE x.created_at>=$1 AND x.created_at<$2 GROUP BY 1 ORDER BY 2 DESC LIMIT 8", sp.from, sp.to)
	list("links", "SELECT l.name,count(*) AS n FROM conversations v JOIN short_links l ON l.id=v.link_id WHERE v.link_at>=$1 AND v.link_at<$2 GROUP BY 1 ORDER BY 2 DESC LIMIT 8", sp.from, sp.to)
	list("products", "SELECT coalesce((SELECT p.name FROM chat_products p WHERE p.company_id=o.company_id AND p.retailer_id=i->>'id' LIMIT 1),i->>'name',i->>'id') AS name,sum(coalesce((i->>'quantity')::numeric,1))::int AS n FROM chat_orders o,jsonb_array_elements(o.items) i WHERE o.kind='order' AND o.status<>'cancelled' AND o.created_at>=$1 AND o.created_at<$2 GROUP BY 1 ORDER BY 2 DESC LIMIT 8", sp.from, sp.to)
	list("problems", "SELECT left(m.error,120) AS name,count(*) AS n "+out+" AND m.status='failed' AND m.error<>'' GROUP BY 1 ORDER BY 2 DESC LIMIT 8", sp.from, sp.to)
}
