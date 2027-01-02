package api

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// Two more kinds of ways into the Inbox: bots on Telegram, and own channels. An own channel is any app that has no connection of
// its own here, for example LINE, Viber or the company's own phone app: it hands us what people write and gets what we answer.

const appsMod = "chatapps"

func appResources() {
	const about = "t.account_id,t.state,t.problem,t.seen_at,t.checked_at,(SELECT count(*) FROM conversations v WHERE v.account_id=t.account_id AND v.status='open') AS open_chats,(SELECT count(*) FROM conversations v WHERE v.account_id=t.account_id AND v.created_at>now()-interval '30 days') AS chats_30d"
	gone := func(h *hook) error {
		var n, account int64
		if err := h.Tx.QueryRow(h.R.Context(), "SELECT coalesce(t.account_id,0),(SELECT count(*) FROM conversations v WHERE v.account_id=t.account_id) FROM chat_apps t WHERE t.id=$1", h.Row).Scan(&account, &n); err != nil {
			return err
		}
		if n > 0 {
			return conflict(fmt.Sprintf("%s belong to this. Switch it off instead, so they stay in the Inbox.", counted(int(n), "conversation")))
		}
		if a, err := h.S.account(h.R.Context(), "a.id=$1", account); err == nil { // the bot must not write to an address where nobody listens
			h.S.botOff(h.R.Context(), a)
		}
		if _, err := h.Tx.Exec(h.R.Context(), "UPDATE chat_apps SET account_id=NULL WHERE id=$1", h.Row); err != nil {
			return err
		}
		_, err := h.Tx.Exec(h.R.Context(), "DELETE FROM meta_accounts WHERE id=$1", account)
		return err
	}
	long := func(h *hook, key string, n int) error {
		if v, ok := h.Vals[key].(string); ok && utf8.RuneCountInString(v) > n {
			return badField(key, fmt.Sprintf("Write at most %d characters.", n))
		}
		return nil
	}
	https := func(h *hook, key string) error {
		if v := strings.TrimSpace(h.str(key)); v != "" && (!strings.HasPrefix(v, "https://") || !httpAddr.MatchString(v)) {
			return badField(key, "The address starts with https://")
		}
		return nil
	}
	define(&Resource{Name: "telegram_bots", Module: appsMod, Label: "Telegram bots", One: "Telegram bot", Table: "chat_apps", Where: "t.kind='telegram'", Put: map[string]any{"kind": "telegram"}, View: "inbox.view", Edit: "chatapps.edit", Search: []string{"name", "username"}, Order: "t.name", Empty: "Connect a bot, and what people write to it lands in your Inbox.",
		Extra: about + ",t.username,t.pull,t.business,(SELECT count(*) FROM chat_app_people p WHERE p.app_id=t.id) AS people,(SELECT count(*) FROM chat_app_people p WHERE p.app_id=t.id AND p.gone_at IS NOT NULL) AS stopped",
		Fields: []Field{f("name", "Name", "text").R().L(), f("token", "Token of the bot", "secret").H("You get it from BotFather in Telegram."), f("enabled", "On", "bool").D(true).L(),
			f("about", "Short description", "text").H("Shown on the profile of the bot and where somebody shares it."), f("greeting", "What people read before they start", "long"), f("start_text", "First answer", "long").D("Hello {{name}}! How can we help you?").H("Comes when somebody presses Start. Without it, your automatic answers and the AI begin."),
			f("ask_phone", "Ask for the phone number", "enum").E("no", "may", "first").D("may"), f("ask_text", "Words of the question", "text").D("Share your phone number, so we find your orders."), f("ask_button", "Words on the button", "text").D("Share my number"), f("ask_thanks", "Thank you", "text").D("Thank you!"),
			f("app_label", "Button beside the text field", "text"), f("app_url", "Opens this page", "text")},
		Before: func(h *hook) error {
			if v, ok := h.Vals["token"].(string); ok && v != "" && !tgToken.MatchString(strings.TrimSpace(v)) {
				return badField("token", "This is not a token. It looks like 123456789:AAE… and comes from BotFather.")
			} else if h.New && v == "" {
				return badField("token", "Enter the token of the bot.")
			} else if ok {
				h.Vals["token"] = strings.TrimSpace(v)
			}
			for k, n := range map[string]int{"about": 120, "greeting": 512, "start_text": 1000, "ask_text": 300, "ask_button": 40, "ask_thanks": 300, "app_label": 30} {
				if err := long(h, k, n); err != nil {
					return err
				}
			}
			h.together("chat_apps", "app_label", "app_url")
			if (strings.TrimSpace(h.str("app_label")) == "") != (strings.TrimSpace(h.str("app_url")) == "") {
				return badField("app_url", "The button needs words and an address.")
			}
			return https(h, "app_url")
		},
		After: appSaved, Remove: gone,
		Done: botDone})

	botResources(about, gone, long)
	define(&Resource{Name: "own_channels", Module: appsMod, Label: "Own channels", One: "own channel", Table: "chat_apps", Where: "t.kind='own'", Put: map[string]any{"kind": "own", "state": "on"}, View: "inbox.view", Edit: "chatapps.edit", Search: []string{"name"}, Order: "t.name", Empty: "Bring messages of any other app into your Inbox, and answer from there.",
		Extra:  about + ",t.fails,(SELECT count(*) FROM chat_app_people p WHERE p.app_id=t.id) AS people",
		Fields: []Field{f("name", "Name", "text").R().L().H("For example Zalo, KakaoTalk or Our app."), f("send_url", "Address that gets our answers", "text").H("We send a signed POST there for every message to a customer."), f("enabled", "On", "bool").D(true).L()},
		Before: func(h *hook) error {
			if v := strings.TrimSpace(h.str("send_url")); v != "" {
				if err := httpURL("send_url", v); err != nil {
					return err
				}
				h.Vals["send_url"] = v
			}
			return nil
		}, After: appSaved, Remove: gone})
}

// appSaved keeps the way into the Inbox that belongs to a bot or a channel.
func appSaved(h *hook) error {
	ctx := h.R.Context()
	if h.New {
		if _, err := h.Tx.Exec(ctx, "WITH a AS (INSERT INTO meta_accounts(company_id,channel,name,external_id,enabled,token_enc,app_secret_enc) SELECT company_id,kind,name,kind||'-'||id,enabled,token_enc,secret_enc FROM chat_apps WHERE id=$1 RETURNING id) UPDATE chat_apps SET account_id=(SELECT id FROM a) WHERE id=$1", h.Row); err != nil {
			return err
		}
	} else if _, err := h.Tx.Exec(ctx, "UPDATE meta_accounts a SET name=t.name,enabled=t.enabled,token_enc=t.token_enc,app_secret_enc=t.secret_enc FROM chat_apps t WHERE t.id=$1 AND a.id=t.account_id", h.Row); err != nil {
		return err
	}
	return nil
}

// appState notes what is wrong, and tells the people who can help.
func (s *Server) appState(ctx context.Context, account int64, problem string) {
	var company int64
	var name string
	var was string
	if s.DB.Sys.QueryRow(ctx, "UPDATE chat_apps t SET state='error',problem=$2,checked_at=now() FROM chat_apps o WHERE o.id=t.id AND t.account_id=$1 RETURNING t.company_id,t.name,o.state", account, cutRunes(problem, 300)).Scan(&company, &name, &was) != nil || was == "error" {
		return
	}
	s.Hub.ToPerm(company, "chatapps.edit", "notice", M{"text": "“" + name + "” needs help: " + problem, "kind": "error"})
	s.changed("telegram_bots", company)
	s.changed("line_accounts", company)
	s.changed("viber_accounts", company)
}

// ── people ──

type appWho struct {
	id  int64
	ask bool // now is the moment to ask for the phone number
}

// appPerson keeps what the app says about somebody who writes. who has user, username, name, lang, business, phone and email.
func (s *Server) appPerson(ctx context.Context, a *metaAccount, conv int64, who M) (p appWho, err error) {
	g := func(k string) string { return cutRunes(txt(who[k]), 200) }
	err = s.DB.Sys.QueryRow(ctx, `INSERT INTO chat_app_people(company_id,app_id,conversation_id,user_id,username,name,lang,business_id,phone,email) SELECT $1,t.id,$3,$4,$5,$6,$7,$8,$9,$10 FROM chat_apps t WHERE t.account_id=$2
		ON CONFLICT (conversation_id) DO UPDATE SET username=coalesce(nullif(excluded.username,''),chat_app_people.username),name=coalesce(nullif(excluded.name,''),chat_app_people.name),lang=coalesce(nullif(excluded.lang,''),chat_app_people.lang),business_id=coalesce(nullif(excluded.business_id,''),chat_app_people.business_id),phone=coalesce(nullif(excluded.phone,''),chat_app_people.phone),email=coalesce(nullif(excluded.email,''),chat_app_people.email),gone_at=NULL,last_at=now()
		RETURNING id,NOT proved AND asked_at IS NULL AND (SELECT ask_phone='first' FROM chat_apps WHERE id=app_id)`, a.Company, a.ID, conv, g("user"), g("username"), g("name"), g("lang"), g("business"), g("phone"), g("email")).Scan(&p.id, &p.ask)
	return
}

// appProved takes a phone number that the app vouches for. The person is then the contact with this number.
func (s *Server) appProved(ctx context.Context, a *metaAccount, conv int64, name, phone string) error {
	if len(phone) < 7 || len(phone) > 15 {
		return nil
	}
	if _, err := s.DB.Sys.Exec(ctx, "UPDATE chat_app_people SET phone=$2,proved=true WHERE conversation_id=$1", conv, phone); err != nil {
		return err
	}
	b, _ := json.Marshal(M{"proved": M{"phone": phone}})
	var contact *int64
	if err := s.DB.Sys.QueryRow(ctx, "UPDATE conversations SET context=context||$2 WHERE id=$1 RETURNING contact_id", conv, b).Scan(&contact); err != nil {
		return err
	}
	if contact == nil {
		id, _, err := s.lead(ctx, a.Company, leadSource(a.Channel), leadIn{Name: name, Phone: "+" + phone})
		if err != nil {
			return err
		}
		_, err = s.DB.Sys.Exec(ctx, "UPDATE conversations SET contact_id=$2 WHERE id=$1 AND contact_id IS NULL", conv, id)
		return err
	}
	_, err := s.DB.Sys.Exec(ctx, "UPDATE contacts k SET phone=$2 WHERE k.id=$1 AND k.phone='' AND NOT EXISTS (SELECT 1 FROM contacts o WHERE o.company_id=k.company_id AND o.phone_norm=$3)", *contact, "+"+phone, phone)
	return err
}

// appOffers switches offers by this app on or off for one person.
func (s *Server) appOffers(ctx context.Context, a *metaAccount, c *conv, on bool) {
	t, err := s.DB.Sys.Exec(ctx, "UPDATE chat_app_people SET offers=$2 WHERE conversation_id=$1 AND offers<>$2", c.id, on)
	if err == nil && t.RowsAffected() > 0 && c.contact != nil {
		s.told(a.Company, *c.contact, a.Channel, on, "customer")
	}
	if err == nil && !on {
		s.appCame(ctx, c.id, "stopped_at")
	}
}

// appVisitor is what the team sees next to such a conversation.
func (s *Server) appVisitor(ctx context.Context, tx pgx.Tx, conv int64) (json.RawMessage, error) {
	b, err := db.List(ctx, tx, `SELECT p.name,p.username,p.lang,p.phone,p.email,p.proved,p.offers,p.gone_at,p.asked_at,p.first_at,p.last_at,p.business_id<>'' AS business,t.kind,t.name AS app,t.ask_phone<>'no' AND (t.kind='telegram' OR t.kind='viber' AND p.phone='') AND NOT p.proved AND p.gone_at IS NULL AND v.peer_id NOT LIKE 'biz-%' AS may_ask
		FROM chat_app_people p JOIN chat_apps t ON t.id=p.app_id JOIN conversations v ON v.id=p.conversation_id WHERE p.conversation_id=$1`, conv)
	if err != nil || len(b) < 3 {
		return nil, err
	}
	var l []json.RawMessage
	if err = json.Unmarshal(b, &l); err != nil {
		return nil, err
	}
	return l[0], nil
}

// ── own channels ──

func (s *Server) ownSecret(app int64) string {
	return "whsec_" + hex.EncodeToString(s.Box.Derive("own-channel:" + itoa(app)))[:48]
}

// ownSay hands a message to the other app. It answers at once, so the team sees right away when something is wrong there.
func (s *Server) ownSay(ctx context.Context, a *metaAccount, c *conv, m M) (string, error) {
	var app int64
	var to string
	if err := s.DB.Sys.QueryRow(ctx, "SELECT id,send_url FROM chat_apps WHERE account_id=$1", a.ID).Scan(&app, &to); err != nil {
		return "", err
	}
	if to == "" {
		return "", conflict("This channel has no address for answers yet. An administrator adds it under Own channels.")
	}
	b, _ := json.Marshal(m)
	var x M
	json.Unmarshal(b, &x)
	ext := "own-" + secure.Hex(12)
	out := M{"id": ext, "event": "message", "channel_id": app, "conversation_id": c.id, "contact_id": c.contact, "to": c.peer, "name": c.name, "text": txt(x["text"]), "created_at": time.Now().UTC().Format(time.RFC3339)}
	btn := func(l []M) []M {
		r := []M{}
		for _, b := range l {
			r = append(r, M{"title": txt(b["title"]), "payload": txt(b["payload"]), "url": txt(b["url"])})
		}
		return r
	}
	if l := objs(x["quick_replies"]); len(l) > 0 {
		out["buttons"] = btn(l)
	}
	if at, ok := x["attachment"].(map[string]any); ok {
		p, _ := at["payload"].(map[string]any)
		if txt(at["type"]) != "template" {
			f := M{"kind": txt(at["type"]), "url": txt(p["url"])}
			if own, _ := s.tgPart(ctx, a.Company, "", txt(p["url"])); own != nil {
				f["name"], f["mime"] = own.name, own.mime
			}
			out["file"] = f
		} else if l := objs(p["elements"]); len(l) > 0 {
			cards := []M{}
			for _, e := range l {
				cards = append(cards, M{"title": txt(e["title"]), "text": txt(e["subtitle"]), "image_url": txt(e["image_url"]), "buttons": btn(objs(e["buttons"]))})
			}
			out["cards"] = cards
		} else {
			out["text"], out["buttons"] = txt(p["text"]), btn(objs(p["buttons"]))
		}
	}
	code, reply, err := s.ownPost(ctx, app, to, out)
	if err != nil || code < 200 || code > 299 {
		why := "It answered with an error (" + fmt.Sprint(code) + ")."
		if err != nil {
			why = "It could not be reached."
		}
		var e struct{ Error string }
		if json.Unmarshal(reply, &e) == nil && e.Error != "" {
			why = "It said: " + cutRunes(plainLine(e.Error), 200)
		}
		var n int
		s.DB.Sys.QueryRow(ctx, "UPDATE chat_apps SET fails=fails+1 WHERE id=$1 RETURNING fails", app).Scan(&n)
		if n == 5 { // one refused message is about that message, five in a row are about the channel
			s.appState(ctx, a.ID, "The address for answers does not work. "+why)
		}
		return "", &Err{502, "channel", "The app of this channel did not take the message. " + why, ""}
	}
	s.DB.Sys.Exec(ctx, "UPDATE chat_apps SET fails=0,state='on',problem='' WHERE id=$1 AND (fails>0 OR state<>'on')", app)
	return ext, s.keepSent(ctx, a, ext, m)
}

func plainLine(t string) string { return strings.Join(strings.Fields(t), " ") }

func (s *Server) ownPost(ctx context.Context, app int64, to string, in M) (int, []byte, error) {
	b, _ := json.Marshal(in)
	ctx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	return s.Out.Do(ctx, "POST", to, []flow.Header{{Name: "X-Switchyard-Event", Value: txt(in["event"])}, {Name: "X-Switchyard-Signature", Value: Signature(s.ownSecret(app), time.Now().Unix(), b)}}, string(b))
}

var ownPeer = regexp.MustCompile(`^[^\s\x00-\x1f]{1,150}$`)

// ownTake is how the other app hands us a message.
func (s *Server) ownTake(r *http.Request, k *apiKey) (any, error) {
	ctx := r.Context()
	var in struct {
		From    string `json:"from"`
		Name    string `json:"name"`
		Phone   string `json:"phone"`
		Email   string `json:"email"`
		Checked bool   `json:"phone_checked"`
		Lang    string `json:"language"`
		ID      string `json:"id"`
		Text    string `json:"text"`
		Payload string `json:"payload"`
		File    string `json:"file_url"`
		Out     bool   `json:"from_team"` // somebody answered in the other app itself
	}
	a, app, err := s.ownChannel(r, k)
	if err != nil {
		return nil, err
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	in.Text, in.From = strings.TrimSpace(in.Text), strings.TrimSpace(in.From)
	switch {
	case !ownPeer.MatchString(in.From):
		return nil, badField("from", "Send who writes: the ID of this person in your app, without spaces, at most 150 characters.")
	case in.Text == "" && in.File == "" && in.Payload == "":
		return nil, badField("text", "Send a text or a file.")
	case utf8.RuneCountInString(in.Text) > 4000:
		return nil, badField("text", "Send at most 4000 characters.")
	case len(in.ID) > 200:
		return nil, badField("id", "Use at most 200 characters.")
	case in.Email != "" && !goodMail(in.Email):
		return nil, badField("email", "This is not an email address.")
	}
	phone := ""
	if in.Phone != "" {
		if phone = NormPhone(in.Phone, s.countryOf(ctx, k.Company)); len(phone) < 7 || len(phone) > 15 {
			return nil, badField("phone", "This is not a phone number.")
		}
	}
	ext := "own-in-" + itoa(app) + "-" + first(in.ID, secure.Hex(12))
	kind, media := "text", M{}
	var had bool
	s.DB.Sys.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM messages WHERE company_id=$1 AND external_id=$2)", k.Company, ext).Scan(&had)
	if in.File != "" && !had {
		if err = httpURL("file_url", in.File); err != nil {
			return nil, err
		}
		code, b, err := s.Out.Get(ctx, in.File, 20<<20)
		if err != nil || code != 200 || len(b) == 0 {
			return nil, badField("file_url", "This file could not be fetched. It must open without signing in and have at most 20 MB.")
		}
		mime := strings.SplitN(http.DetectContentType(b), ";", 2)[0]
		name := strings.Map(func(r rune) rune {
			if r < ' ' || strings.ContainsRune(`"\/<>`, r) {
				return '_'
			}
			return r
		}, cutRunes(path.Base(strings.SplitN(in.File, "?", 2)[0]), 150))
		if mime == "application/octet-stream" || mime == "text/plain" {
			mime = first(map[string]string{".m4a": "audio/mp4", ".mp3": "audio/mpeg", ".ogg": "audio/ogg", ".oga": "audio/ogg"}[strings.ToLower(path.Ext(name))], mime)
		}
		if mime == "application/ogg" {
			mime = "audio/ogg"
		}
		if mime == "text/html" || mime == "image/svg+xml" {
			return nil, badField("file_url", "A web page cannot be sent as a file.")
		}
		f, err := s.keepFile(ctx, k.Company, name, mime, b)
		if err != nil {
			return nil, err
		}
		media = M{"file": f.Token, "mime": mime, "name": name}
		switch kind = strings.SplitN(mime, "/", 2)[0]; kind {
		case "image", "video", "audio":
		default:
			kind = "document"
		}
	}
	if in.Payload != "" {
		kind, media["payload"] = "button", cutRunes(in.Payload, 500)
		in.Text = first(in.Text, in.Payload)
	}
	conv, err := s.talk(ctx, a, "dm", in.From, cutRunes(line(in.Name), 120))
	if err != nil {
		return nil, err
	}
	if _, err = s.appPerson(ctx, a, conv, M{"user": in.From, "name": line(in.Name), "phone": phone, "email": strings.ToLower(in.Email), "lang": in.Lang}); err != nil {
		return nil, err
	}
	if in.Checked && phone != "" {
		if err = s.appProved(ctx, a, conv, line(in.Name), phone); err != nil {
			return nil, err
		}
	}
	s.DB.Sys.Exec(ctx, "UPDATE chat_apps SET seen_at=now() WHERE id=$1", app)
	if err = s.receive(ctx, a, "dm", in.From, cutRunes(line(in.Name), 120), map[bool]string{true: "out", false: "in"}[in.Out], kind, in.Text, ext, media, nil); err != nil {
		return nil, err
	}
	var id int64
	s.DB.Sys.QueryRow(ctx, "SELECT id FROM messages WHERE company_id=$1 AND external_id=$2", k.Company, ext).Scan(&id)
	return M{"conversation_id": conv, "message_id": id, "again": had}, nil
}

func (s *Server) ownChannel(r *http.Request, k *apiKey) (*metaAccount, int64, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, 0, err
	}
	a, err := s.account(r.Context(), "a.id=(SELECT account_id FROM chat_apps WHERE id=$1 AND kind='own') AND a.company_id=$2", n, k.Company)
	if err != nil {
		return nil, 0, notFound()
	}
	if !a.Enabled {
		return nil, 0, conflict("This channel is switched off.")
	}
	return a, n, nil
}

func (s *Server) appRoutes() {
	s.public("POST /hooks/telegram/{public}", s.tgHook)
	s.public("POST /hooks/line/{public}", s.lineHook)
	s.public("POST /hooks/viber/{public}", s.viberHook)
	h := s.handle
	// Try again, and say what the bot looks like now.
	check := func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var account int64
		var public string
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), "SELECT a.id,a.public_id FROM chat_apps t JOIN meta_accounts a ON a.id=t.account_id WHERE t.id=$1 AND t.kind<>'own'", n).Scan(&account, &public)
		}); err != nil {
			return nil, err
		}
		a, err := s.account(r.Context(), "a.id=$1", account)
		if err != nil {
			return nil, err
		}
		if !a.Enabled {
			return nil, conflict("Switch this on first.")
		}
		if err = s.botConnect(r.Context(), a, public); err != nil {
			s.appState(r.Context(), a.ID, err.Error())
			return nil, err
		}
		var hook struct {
			Waiting int    `json:"pending_update_count"`
			Problem string `json:"last_error_message"`
		}
		if a.Channel != "telegram" {
			s.changed(a.Channel+"_accounts", id.Company)
			return M{"waiting": 0, "problem": ""}, nil
		}
		s.tg(r.Context(), a.Token, "getWebhookInfo", M{}, &hook)
		s.changed("telegram_bots", id.Company)
		return M{"waiting": hook.Waiting, "problem": hook.Problem}, nil
	}
	h("POST /api/telegram-bots/{id}/check", "chatapps.edit", check)
	h("POST /api/chat-bots/{id}/check", "chatapps.edit", check)
	// The bots that can send campaigns.
	h("GET /api/chat-bots", "outreach.view|chatapps.edit", func(r *http.Request, id *Ident) (any, error) {
		var b json.RawMessage
		err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
			b, err = db.List(r.Context(), tx, "SELECT t.id,t.kind,t.name,t.enabled,t.state,t.most,t.used,(SELECT count(*) FROM chat_app_people p WHERE p.app_id=t.id AND p.gone_at IS NULL AND p.offers) AS people FROM chat_apps t WHERE t.kind<>'own' ORDER BY t.kind,t.name")
			return
		})
		return M{"rows": b}, err
	})
	h("GET /api/own-channels/{id}/setup", "chatapps.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), "SELECT id FROM chat_apps WHERE id=$1 AND kind='own'", n).Scan(&n)
		}); err != nil {
			return nil, err
		}
		base := fmt.Sprintf("%s/v1/channels/%d", s.Cfg.PublicURL, n)
		return M{"url": base + "/messages", "status_url": base + "/status", "secret": s.ownSecret(n)}, nil
	})
	h("POST /api/own-channels/{id}/test", "chatapps.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var to string
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), "SELECT send_url FROM chat_apps WHERE id=$1 AND kind='own'", n).Scan(&to)
		}); err != nil {
			return nil, err
		}
		if to == "" {
			return nil, badField("send_url", "Add the address first.")
		}
		if !s.limits.ok("owntest:"+itoa(id.User), 20, 10*time.Minute) {
			return nil, &Err{429, "slow_down", "That were many tests. Wait some minutes.", ""}
		}
		code, reply, err := s.ownPost(r.Context(), n, to, M{"event": "test", "channel_id": n, "text": "This is a test."})
		if err != nil {
			return M{"ok": false, "code": 0, "reply": "The address could not be reached."}, nil
		}
		ok := code >= 200 && code < 300
		if ok {
			s.DB.Sys.Exec(r.Context(), "UPDATE chat_apps SET fails=0,state='on',problem='',checked_at=now() WHERE id=$1 AND company_id=$2", n, id.Company)
			s.changed("own_channels", id.Company)
		}
		return M{"ok": ok, "code": code, "reply": cutRunes(strings.ToValidUTF8(string(reply), ""), 300)}, nil
	})
	h("POST /api/inbox/{id}/ask-phone", "inbox.reply", func(r *http.Request, id *Ident) (any, error) {
		c, a, err := s.loadConv(r, id)
		if err != nil {
			return nil, err
		}
		if !s.limits.ok(fmt.Sprintf("askphone:%d", c.id), 2, 10*time.Minute) {
			return nil, &Err{429, "slow_down", "You asked a moment ago. Give this person some time.", ""}
		}
		return nil, s.askPhone(r.Context(), a, c.id)
	})
	h("GET /api/contacts/{id}/telegram", "contacts.view", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), "SELECT id FROM contacts WHERE id=$1", n).Scan(&n)
		}); err != nil {
			return nil, err
		}
		if !id.moduleOn(appsMod) {
			return M{"url": "", "links": []M{}}, nil
		}
		l, err := s.appLinks(r.Context(), id.Company, n)
		url := ""
		for _, x := range l {
			if x["app"] == "telegram" && url == "" {
				url = txt(x["url"])
			}
		}
		return M{"url": url, "links": l}, err
	})
	s.v1("POST /v1/channels/{id}/messages", "messages", s.ownTake)
	s.v1("GET /v1/channels", "messages", func(r *http.Request, k *apiKey) (any, error) {
		var b json.RawMessage
		err := s.DB.Tenant(r.Context(), k.Company, func(tx pgx.Tx) (err error) {
			b, err = db.List(r.Context(), tx, "SELECT t.id,t.kind,t.name,t.username,t.enabled,t.state FROM chat_apps t ORDER BY t.id")
			return
		})
		return M{"channels": b}, err
	})
	// What became of a message in the other app.
	s.v1("POST /v1/channels/{id}/status", "messages", func(r *http.Request, k *apiKey) (any, error) {
		var in struct{ ID, Status, Error string }
		if _, _, err := s.ownChannel(r, k); err != nil {
			return nil, err
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if !slices.Contains([]string{"delivered", "read", "failed"}, in.Status) {
			return nil, badField("status", "Choose delivered, read or failed.")
		}
		var ok bool
		if !strings.HasPrefix(in.ID, "own-") || s.DB.Sys.QueryRow(r.Context(), "SELECT true FROM messages WHERE company_id=$1 AND external_id=$2 AND direction='out'", k.Company, in.ID).Scan(&ok) != nil {
			return nil, notFound()
		}
		s.messageStatus(r.Context(), k.Company, in.ID, in.Status, cutRunes(in.Error, 300))
		return M{"ok": true}, nil
	})
}

// ── report ──

func appReport(sp span, one, list query, grid func(cols, table, at, where string) string) {
	const chats = " FROM conversations v JOIN meta_accounts a ON a.id=v.account_id AND a.channel IN ('telegram','line','viber','own') LEFT JOIN chat_app_people p ON p.conversation_id=v.id "
	const when = " WHERE v.created_at>=$1 AND v.created_at<$2 "
	const answer = "(SELECT min(m.created_at) FROM messages m WHERE m.conversation_id=v.id AND m.direction='out' AND (m.user_id IS NOT NULL OR m.ai))"
	const sums = "count(*) AS chats,count(*) FILTER (WHERE " + answer + " IS NULL) AS missed,coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM " + answer + "-v.created_at)),0)::int AS wait,count(*) FILTER (WHERE v.contact_id IS NOT NULL) AS contacts,count(*) FILTER (WHERE p.proved) AS numbers,count(*) FILTER (WHERE EXISTS (SELECT 1 FROM chat_orders o WHERE o.conversation_id=v.id)) AS orders,count(*) FILTER (WHERE p.gone_at IS NOT NULL) AS stopped,round(avg(v.rating),1)::float8 AS stars"
	one("totals", "SELECT "+sums+",count(*) FILTER (WHERE NOT p.offers) AS no_offers"+chats+when, sp.from, sp.to)
	list("series", grid("count(x.id) AS chats", "conversations", "created_at", " AND x.account_id IN (SELECT id FROM meta_accounts WHERE channel IN ('telegram','line','viber','own'))"), sp.from, sp.to, sp.tz)
	list("apps", "SELECT a.name,a.channel,"+sums+",(SELECT count(*) FROM messages m JOIN conversations c ON c.id=m.conversation_id WHERE c.account_id=a.id AND m.created_at>=$1 AND m.created_at<$2) AS messages"+chats+when+"GROUP BY a.id ORDER BY chats DESC", sp.from, sp.to)
	list("people", "SELECT u.name,count(DISTINCT v.id) AS chats,count(m.id) AS messages,round(avg(v.rating) FILTER (WHERE v.assignee_id=u.id),1)::float8 AS stars FROM messages m JOIN users u ON u.id=m.user_id JOIN conversations v ON v.id=m.conversation_id JOIN meta_accounts a ON a.id=v.account_id AND a.channel IN ('telegram','line','viber','own') WHERE m.direction='out' AND m.created_at>=$1 AND m.created_at<$2 GROUP BY u.id ORDER BY chats DESC,u.name LIMIT 50", sp.from, sp.to)
	list("links", "SELECT l.name,count(*) AS n FROM conversations v JOIN short_links l ON l.id=v.link_id JOIN meta_accounts a ON a.id=v.account_id AND a.channel IN ('telegram','line','viber') WHERE v.link_at>=$1 AND v.link_at<$2 GROUP BY 1 ORDER BY 2 DESC LIMIT 10", sp.from, sp.to)
}
