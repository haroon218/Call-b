package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

type metaAccount struct {
	ID, Company             int64
	Channel, External, WABA string
	Token, Secret, Verify   string
	LeadCampaign            *int64
	Enabled                 bool
}

func (s *Server) account(ctx context.Context, where string, args ...any) (*metaAccount, error) {
	a := &metaAccount{}
	var tok, sec string
	err := s.DB.Sys.QueryRow(ctx, "SELECT a.id,a.company_id,a.channel,a.external_id,a.waba_id,a.token_enc,a.app_secret_enc,a.verify_token,a.lead_campaign_id,a.enabled FROM meta_accounts a JOIN companies c ON c.id=a.company_id AND c.status<>'suspended' AND (a.channel='phone' OR (CASE a.channel WHEN 'web' THEN 'webchat' WHEN 'sms' THEN 'outreach' WHEN 'telegram' THEN 'chatapps' WHEN 'line' THEN 'chatapps' WHEN 'viber' THEN 'chatapps' WHEN 'own' THEN 'chatapps' ELSE 'meta' END)=ANY(c.modules)) WHERE "+where, args...).
		Scan(&a.ID, &a.Company, &a.Channel, &a.External, &a.WABA, &tok, &sec, &a.Verify, &a.LeadCampaign, &a.Enabled)
	if err != nil {
		return nil, err
	}
	if a.Token, err = s.Box.Open(tok); err == nil {
		a.Secret, err = s.Box.Open(sec)
	}
	return a, err
}

type graphErr struct {
	Code    int    `json:"code"`
	Sub     int    `json:"error_subcode"`
	Message string `json:"message"`
	User    string `json:"error_user_msg"`
	status  int
}

func (e *graphErr) Error() string {
	if e.User != "" {
		return "Meta: " + e.User
	}
	return "Meta: " + e.Message
}

// limited says whether Meta asked us to slow down, so the same request can be sent later.
func (e *graphErr) limited() bool {
	return slices.Contains([]int{4, 17, 32, 80007, 130429, 131048, 131056}, e.Code) || e.status >= 500
}

func metaErr(err error) error {
	var g *graphErr
	if errors.As(err, &g) {
		return &Err{502, "meta", g.Error(), ""}
	}
	return err
}

// g makes one Graph API request. body may be nil, url.Values (query) or anything that becomes JSON.
func (s *Server) g(ctx context.Context, token, method, path string, query url.Values, in, out any) error {
	var b io.Reader
	typ := ""
	switch x := in.(type) {
	case nil:
	case *upload:
		b, typ = x.body, x.typ
	default:
		j, err := json.Marshal(in)
		if err != nil {
			return err
		}
		b, typ = bytes.NewReader(j), "application/json"
	}
	u := path
	if !strings.HasPrefix(path, "http") {
		u = s.Cfg.GraphURL + "/" + s.Cfg.GraphVersion + "/" + strings.TrimPrefix(path, "/")
	}
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	r, err := http.NewRequestWithContext(ctx, method, u, b)
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer "+token)
	if u, ok := in.(*upload); ok && u.offset {
		r.Header.Set("Authorization", "OAuth "+token)
		r.Header.Set("file_offset", "0")
		r.ContentLength = u.size
	}
	if typ != "" {
		r.Header.Set("Content-Type", typ)
	}
	res, err := s.graph.Do(r)
	if err != nil {
		return &graphErr{Message: "could not be reached", status: 503}
	}
	defer res.Body.Close()
	reply, err := io.ReadAll(io.LimitReader(res.Body, 20<<20))
	if err != nil {
		return err
	}
	var e struct {
		Error *graphErr `json:"error"`
	}
	json.Unmarshal(reply, &e)
	if e.Error != nil || res.StatusCode >= 400 {
		if e.Error == nil {
			e.Error = &graphErr{Message: "answered " + res.Status}
		}
		e.Error.status = res.StatusCode
		return e.Error
	}
	if out != nil {
		return json.Unmarshal(reply, out)
	}
	return nil
}

// pages follows Meta's paging and calls each for every item.
func (s *Server) pages(ctx context.Context, token, path string, q url.Values, each func(json.RawMessage) error) error {
	for n := 0; path != "" && n < 100; n++ {
		var out struct {
			Data   []json.RawMessage `json:"data"`
			Paging struct {
				Next    string `json:"next"`
				Cursors struct{ After string }
			} `json:"paging"`
		}
		if err := s.g(ctx, token, "GET", path, q, nil, &out); err != nil {
			return err
		}
		for _, d := range out.Data {
			if err := each(d); err != nil {
				return err
			}
		}
		if out.Paging.Next == "" || out.Paging.Cursors.After == "" {
			return nil
		}
		q = maps(q)
		q.Set("after", out.Paging.Cursors.After)
	}
	return nil
}

func maps(q url.Values) url.Values {
	c := url.Values{}
	for k, v := range q {
		c[k] = v
	}
	return c
}

func (s *Server) metaRoutes() {
	h := s.handle
	h("POST /api/meta/accounts/{id}/check", "meta.edit", s.metaCheck)
	h("GET /api/meta/accounts/{id}/setup", "meta.edit", s.metaSetup)
	h("POST /api/meta/templates/{id}/submit", "meta.edit", s.templateSubmit)
	h("DELETE /api/meta/templates/{id}", "meta.edit", s.templateRemove)
	h("GET /api/meta/accounts/{id}/posts", "meta.edit", s.postList)
	h("POST /api/meta/accounts/{id}/sync-templates", "meta.edit", s.templateSync)
	h("GET /api/inbox", "inbox.view", s.inbox)
	h("GET /api/inbox/{id}", "inbox.view", s.conversation)
	h("PATCH /api/inbox/{id}", "inbox.reply", s.conversationSet)
	h("POST /api/inbox/{id}/messages", "inbox.reply", s.reply)
	h("POST /api/inbox/{id}/media", "inbox.reply", s.replyMedia)
	h("GET /api/inbox/media/{message}", "inbox.view", s.media)
	h("POST /api/inbox/start", "inbox.reply", s.startChat)
	h("POST /api/ads/accounts/{id}/sync", "ads.view", s.adsSync)
	h("POST /api/ads/accounts/{id}/campaigns", "ads.edit", s.adCreate)
	h("PATCH /api/ads/campaigns/{id}", "ads.edit", s.adUpdate)
	h("GET /api/ads/campaigns/{id}", "ads.view", s.adDetail)
	h("GET /api/ads/summary", "ads.view", s.adSummary)
	s.public("GET /hooks/meta/{public}", s.metaVerify)
	s.public("POST /hooks/meta/{public}", s.metaHook)
}

func (s *Server) ownAccount(r *http.Request, id *Ident, name string) (*metaAccount, error) {
	n, err := pathID(r, name)
	if err != nil {
		return nil, err
	}
	a, err := s.account(r.Context(), "a.id=$1 AND a.company_id=$2", n, id.Company)
	if err == nil && a.Token == "" && a.Channel != "web" && a.Channel != "sms" && a.Channel != "own" {
		err = bad("Add an access token to this account first.")
	}
	return a, err
}

// metaCheck tests the token and subscribes the account to live events.
func (s *Server) metaCheck(r *http.Request, id *Ident) (any, error) {
	a, err := s.ownAccount(r, id, "id")
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	path, fields, sub, subFields := a.External, "name", "", ""
	switch a.Channel {
	case "whatsapp":
		fields, sub = numberFields, a.WABA+"/subscribed_apps"
	case "facebook":
		sub, subFields = a.External+"/subscribed_apps", "messages,messaging_postbacks,message_deliveries,message_reads,feed,leadgen"
	case "instagram":
		fields = "username"
	case "ads":
		path, fields = "act_"+a.External, "name,currency,account_status,amount_spent"
	}
	var info M
	if err = s.g(ctx, a.Token, "GET", path, url.Values{"fields": {fields}}, nil, &info); err != nil {
		return nil, metaErr(err)
	}
	s.keepInfo(ctx, a, info)
	out := M{"info": info, "subscribed": false}
	if sub != "" {
		q := url.Values{}
		if subFields != "" {
			q.Set("subscribed_fields", subFields)
		}
		wide := url.Values{"subscribed_fields": {subFields + ",mention,ratings"}} // some apps may not have these two
		if subFields != "" && s.g(ctx, a.Token, "POST", sub, wide, nil, nil) == nil {
			out["subscribed"] = true
		} else if e := s.g(ctx, a.Token, "POST", sub, q, nil, nil); e != nil {
			out["warning"] = e.Error()
		} else {
			out["subscribed"] = true
		}
	}
	return out, nil
}

func (s *Server) metaSetup(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var pub, ver string
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), "SELECT public_id,verify_token FROM meta_accounts WHERE id=$1", n).Scan(&pub, &ver)
	})
	return M{"callback_url": s.Cfg.PublicURL + "/hooks/meta/" + pub, "verify_token": ver}, err
}

// ── templates ──

type tpl struct {
	ID, Account                                                      int64
	External, Name, Language, Category, Header, Body, Footer, Status string
	Buttons                                                          []tplButton
	Examples                                                         []string
	HeaderKind                                                       string
	File                                                             *int64
	Offer                                                            tplOffer
	Cards                                                            []tplCard
	company                                                          int64
}
type tplButton struct {
	Type  string `json:"type"`
	Text  string `json:"text"`
	URL   string `json:"url,omitempty"`
	Phone string `json:"phone_number,omitempty"`
	Code  string `json:"code,omitempty"`        // of a coupon
	Form  int64  `json:"form_id,omitempty"`     // of chat_forms
	Track bool   `json:"track,omitempty"`       // the link goes through us, so clicks are counted
	Mins  int    `json:"ttl_minutes,omitempty"` // how long a WhatsApp call button works
}

func (s *Server) template(ctx context.Context, company, id int64) (*tpl, error) {
	t := &tpl{company: company}
	err := s.DB.Sys.QueryRow(ctx, "SELECT id,account_id,external_id,name,language,category,header,body,footer,status,buttons,examples,header_kind,header_file,offer,cards FROM wa_templates WHERE id=$1 AND company_id=$2", id, company).
		Scan(&t.ID, &t.Account, &t.External, &t.Name, &t.Language, &t.Category, &t.Header, &t.Body, &t.Footer, &t.Status, &t.Buttons, &t.Examples, &t.HeaderKind, &t.File, &t.Offer, &t.Cards)
	return t, err
}

func (s *Server) templateSubmit(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	t, err := s.template(r.Context(), id.Company, n)
	if err != nil {
		return nil, err
	}
	a, err := s.account(r.Context(), "a.id=$1", t.Account)
	if err != nil {
		return nil, err
	}
	comps, err := s.review(r.Context(), a, t)
	if err != nil {
		return nil, metaErr(err)
	}
	var out struct{ ID, Status string }
	if t.External == "" {
		err = s.g(r.Context(), a.Token, "POST", a.WABA+"/message_templates", nil, M{"name": t.Name, "language": t.Language, "category": t.Category, "components": comps}, &out)
	} else {
		out.ID, out.Status = t.External, "PENDING"
		err = s.g(r.Context(), a.Token, "POST", t.External, nil, M{"components": comps}, nil)
	}
	if err != nil {
		return nil, metaErr(err)
	}
	_, err = s.DB.Sys.Exec(r.Context(), "UPDATE wa_templates SET external_id=$2,status=$3,reject_reason='' WHERE id=$1", t.ID, out.ID, first(out.Status, "PENDING"))
	s.audit(r, id, "submitted", "wa_templates", t.ID, nil)
	return M{"status": first(out.Status, "PENDING")}, err
}

func (s *Server) templateSync(r *http.Request, id *Ident) (any, error) {
	a, err := s.ownAccount(r, id, "id")
	if err != nil {
		return nil, err
	}
	if a.Channel != "whatsapp" {
		return nil, bad("Only WhatsApp accounts have templates.")
	}
	n := 0
	err = s.pages(r.Context(), a.Token, a.WABA+"/message_templates", url.Values{"limit": {"100"}, "fields": {"id,name,language,category,status,rejected_reason,components"}}, func(raw json.RawMessage) error {
		var t struct {
			ID, Name, Language, Category, Status string
			Rejected                             string `json:"rejected_reason"`
			Components                           []struct {
				Type, Format, Text string
				Buttons            []tplButton
				Example            struct {
					Body [][]string `json:"body_text"`
				}
			}
		}
		if json.Unmarshal(raw, &t) != nil {
			return nil
		}
		head, bod, foot, btn, ex, hk := "", "", "", []tplButton{}, []string{}, "text"
		for _, c := range t.Components {
			switch strings.ToUpper(c.Type) {
			case "HEADER":
				head = c.Text
				if k := strings.ToLower(c.Format); k == "image" || k == "video" || k == "document" {
					hk = k
				}
			case "BODY":
				bod = c.Text
				if len(c.Example.Body) > 0 {
					ex = c.Example.Body[0]
				}
			case "FOOTER":
				foot = c.Text
			case "BUTTONS":
				btn = append(btn, c.Buttons...)
			case "CALL_PERMISSION_REQUEST":
				btn = append(btn, tplButton{Type: "CALL_PERMISSION", Text: "Allow calls"})
			}
		}
		if t.Rejected == "NONE" {
			t.Rejected = ""
		}
		if !slices.Contains([]string{"UTILITY", "MARKETING", "AUTHENTICATION"}, t.Category) {
			t.Category = "UTILITY"
		}
		bj, _ := json.Marshal(btn)
		_, err := s.DB.Sys.Exec(r.Context(), `INSERT INTO wa_templates(company_id,account_id,external_id,name,language,category,header,body,footer,buttons,examples,status,reject_reason,header_kind) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
			ON CONFLICT (account_id,name,language) DO UPDATE SET external_id=excluded.external_id,category=excluded.category,header=excluded.header,body=excluded.body,footer=excluded.footer,buttons=CASE WHEN wa_templates.buttons::text ~ '"(track|code|form_id)"' THEN wa_templates.buttons ELSE excluded.buttons END,header_kind=excluded.header_kind,examples=excluded.examples,status=excluded.status,reject_reason=excluded.reject_reason`,
			id.Company, a.ID, t.ID, t.Name, t.Language, t.Category, head, bod, foot, bj, ex, t.Status, t.Rejected, hk)
		if err == nil {
			n++
		}
		return err
	})
	return M{"templates": n}, metaErr(err)
}

// ── sending ──

type sent struct {
	Messages  []struct{ ID string } `json:"messages"`
	MessageID string                `json:"message_id"`
	ID        string                `json:"id"`
}

func (o *sent) id() string {
	if len(o.Messages) > 0 {
		return o.Messages[0].ID
	}
	return first(o.MessageID, o.ID)
}

// sendTpl sends an approved template and returns Meta's message ID. payloads go on quick reply buttons.
func (s *Server) sendTpl(ctx context.Context, a *metaAccount, t *tpl, to string, vars, payloads []string) (string, error) {
	if t.Status != "APPROVED" {
		return "", bad("This template is not approved by Meta yet.")
	}
	if t.Category == "MARKETING" && s.optedOut(ctx, a.Company, to) {
		return "", errOptedOut
	}
	n := TemplateVars(t.Body)
	comps, links, err := s.params(ctx, a, t, to)
	if err != nil {
		return "", err
	}
	if n > 0 {
		ps := []M{}
		for i := range n {
			v := "-" // Meta refuses empty values
			if i < len(vars) && strings.TrimSpace(vars[i]) != "" {
				v = strings.Join(strings.Fields(vars[i]), " ")
			}
			ps = append(ps, M{"type": "text", "text": v})
		}
		comps = append(comps, M{"type": "body", "parameters": ps})
	}
	q := 0
	for i, b := range t.Buttons {
		if b.Type == "QUICK_REPLY" {
			if q < len(payloads) {
				comps = append(comps, M{"type": "button", "sub_type": "quick_reply", "index": fmt.Sprint(i), "parameters": []M{{"type": "payload", "payload": payloads[q]}}})
			}
			q++
		}
	}
	var out sent
	err = s.g(ctx, a.Token, "POST", a.External+"/messages", nil, waTo(to, M{"type": "template", "template": M{"name": t.Name, "language": M{"code": t.Language}, "components": comps}}), &out)
	if len(links) > 0 {
		if err != nil {
			s.DB.Sys.Exec(ctx, "DELETE FROM short_links WHERE code=ANY($1)", links)
		} else {
			s.DB.Sys.Exec(ctx, "UPDATE short_links SET external_id=$2 WHERE code=ANY($1)", links, out.id())
		}
	}
	var g *graphErr
	if errors.As(err, &g) && g.Code == 131050 {
		s.consent(ctx, a.Company, to, false, "meta")
		return "", errOptedOut
	}
	return out.id(), err
}

// SendTemplate sends a WhatsApp template and puts it in the inbox. Call flows and automations use it.
func (s *Server) SendTemplate(ctx context.Context, company, template int64, phone string, vars []string) error {
	return s.sendTemplateTo(ctx, company, template, phone, vars, nil)
}

func (s *Server) sendOrderTemplate(ctx context.Context, company, template, order int64, phone string, vars []string) error {
	return s.sendTemplateTo(ctx, company, template, phone, vars, []string{fmt.Sprintf("order:%d:confirmed", order), fmt.Sprintf("order:%d:cancelled", order)})
}

func (s *Server) sendTemplateTo(ctx context.Context, company, template int64, phone string, vars, payloads []string) error {
	t, err := s.template(ctx, company, template)
	if err != nil {
		return errors.New("this template no longer exists")
	}
	a, err := s.account(ctx, "a.id=$1 AND a.enabled", t.Account)
	if err != nil {
		return errors.New("the WhatsApp account is switched off")
	}
	to := NormPhone(phone, s.countryOf(ctx, company))
	id, err := s.sendTpl(ctx, a, t, to, vars, payloads)
	if err != nil {
		return err
	}
	return s.logOut(ctx, a, to, "", t.fill(vars), "template", id, s.tplMedia(ctx, t), nil)
}

// media is what the inbox shows below the text of a template.
func (s *Server) tplMedia(ctx context.Context, t *tpl) M {
	m := M{"template": itoa(t.ID)}
	l := []string{}
	for _, b := range t.Buttons {
		l = append(l, first(b.Text, "Copy code"))
	}
	if len(l) > 0 {
		m["buttons"] = l
	}
	if t.HeaderKind != "text" && t.File != nil {
		if f, err := s.fileOf(ctx, t.company, *t.File); err == nil {
			m["file"], m["name"], m["mime"] = f.Token, f.Name, f.Mime
		}
	}
	return m
}

func (t *tpl) fill(vars []string) string {
	m := map[string]string{}
	for i, v := range vars {
		m[itoa(int64(i+1))] = v
	}
	return flow.Fill(t.Body, m)
}

// talk finds or makes the conversation with a person.
func (s *Server) talk(ctx context.Context, a *metaAccount, kind, peer, name string) (id int64, err error) {
	var contact *int64
	if a.Channel == "whatsapp" || a.Channel == "sms" {
		var c int64
		if s.DB.Sys.QueryRow(ctx, "SELECT id FROM (SELECT coalesce((SELECT id FROM contacts WHERE company_id=$1 AND wa_user_id=$2 ORDER BY id LIMIT 1),find_contact($1,$2)) AS id) x WHERE id IS NOT NULL", a.Company, peer).Scan(&c) == nil {
			contact = &c
		}
	}
	err = s.DB.Sys.QueryRow(ctx, `INSERT INTO conversations(company_id,account_id,kind,peer_id,peer_name,contact_id) VALUES($1,$2,$3,$4,$5,$6)
		ON CONFLICT (account_id,kind,peer_id) DO UPDATE SET peer_name=coalesce(nullif(excluded.peer_name,''),conversations.peer_name),contact_id=coalesce(conversations.contact_id,excluded.contact_id) RETURNING id`, a.Company, a.ID, kind, peer, name, contact).Scan(&id)
	return
}

func (s *Server) logOut(ctx context.Context, a *metaAccount, peer, name, text, kind, ext string, media M, user any) error {
	conv, err := s.talk(ctx, a, "dm", peer, name)
	if err != nil {
		return err
	}
	return s.addMessage(ctx, a.Company, conv, "out", kind, text, ext, media, user)
}

func (s *Server) addMessage(ctx context.Context, company, conv int64, dir, kind, text, ext string, media any, user any) error {
	mj, _ := json.Marshal(media)
	var e any
	if ext != "" {
		e = ext
	}
	tag, err := s.DB.Sys.Exec(ctx, "INSERT INTO messages(company_id,conversation_id,direction,kind,body,external_id,media,user_id,ai) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT DO NOTHING", company, conv, dir, kind, text, e, mj, user, ctx.Value(byAI{}) != nil)
	if err != nil || tag.RowsAffected() == 0 { // Meta repeats events
		return err
	}
	last := first(text, "["+kind+"]")
	if r := []rune(last); len(r) > 160 {
		last = string(r[:160])
	}
	if m, ok := media.(M); ok && dir == "in" && kind == "location" {
		s.placeFromChat(ctx, conv, m)
	}
	if dir == "in" {
		_, err = s.DB.Sys.Exec(ctx, "UPDATE conversations SET last_text=$2,last_at=now(),last_inbound_at=now(),unread=unread+1,status='open',snoozed_until=NULL,closed_at=NULL WHERE id=$1", conv, last)
	} else {
		// When a person writes, the AI leaves the conversation to them.
		_, err = s.DB.Sys.Exec(ctx, "UPDATE conversations SET last_text=$2,last_at=now(),unread=CASE WHEN $3 OR ai_state<>'handed' THEN 0 ELSE unread END,ai_state=CASE WHEN $3 AND ai_state='on' THEN 'off' ELSE ai_state END,ai_due_at=CASE WHEN $3 THEN NULL ELSE ai_due_at END,ai_draft=CASE WHEN $3 THEN '' ELSE ai_draft END WHERE id=$1", conv, last, user != nil)
	}
	if dir == "out" && user != nil && kind != "note" {
		s.chatEnd(ctx, conv, "A colleague goes on with the chat.")
	}
	s.web.tell(conv, "new")
	s.Hub.ToPerm(company, "inbox.view", "inbox", M{"id": conv, "direction": dir, "text": last})
	if dir == "in" {
		s.wrote(company, conv, last)
	}
	if dir == "out" {
		var id int64
		var channel, to, vk string
		var contact *int64
		if e := s.DB.Sys.QueryRow(ctx, "SELECT m.id,a.channel,v.peer_id,v.kind,v.contact_id FROM messages m JOIN conversations v ON v.id=m.conversation_id JOIN meta_accounts a ON a.id=v.account_id WHERE m.conversation_id=$1 AND m.direction='out' AND ($2='' OR m.external_id=$2) ORDER BY m.id DESC LIMIT 1", conv, ext).Scan(&id, &channel, &to, &vk, &contact); e == nil {
			s.Emit(company, "message.sent", M{"message_id": id, "conversation_id": conv, "contact_id": contact, "channel": channel, "kind": vk, "to": to, "text": text, "type": kind, "by_person": user != nil})
		}
	}
	return err
}

// ── inbox ──

const convCols = `SELECT v.id,v.kind,v.peer_id,v.peer_name,v.status,v.assignee_id,v.unread,v.last_text,v.last_at,v.last_inbound_at,v.context,v.contact_id,v.labels,v.blocked,(SELECT name FROM short_links l WHERE l.id=v.link_id) AS link,k.marketing_off_at IS NOT NULL AS no_offers,v.snoozed_until,v.rating,v.created_at,v.ai_state,v.ai_reason,v.ai_summary,v.ai_draft,v.ai_handed_at,(SELECT name FROM ai_agents g WHERE g.id=v.ai_agent_id) AS ai_agent,k.name AS contact,a.channel,a.name AS account,v.account_id,(SELECT name FROM users u WHERE u.id=v.assignee_id) AS assignee,
	(v.kind='comment' OR a.channel IN ('web','sms','own','line','viber') OR a.channel='telegram' AND v.peer_id NOT LIKE 'biz-%' OR v.last_inbound_at>now()-CASE WHEN a.channel IN ('whatsapp','telegram') THEN interval '24 hours' ELSE interval '7 days' END) IS TRUE AS can_reply,a.channel='whatsapp' AND EXISTS(SELECT 1 FROM wa_lines w WHERE w.account_id=a.id AND w.state='on') AS takes_calls,CASE WHEN v.kind='dm' AND a.channel NOT IN ('web','sms','own','line','viber') AND (a.channel<>'telegram' OR v.peer_id LIKE 'biz-%') THEN v.last_inbound_at+CASE WHEN a.channel IN ('whatsapp','telegram') THEN interval '24 hours' ELSE interval '7 days' END END AS reply_until FROM conversations v JOIN meta_accounts a ON a.id=v.account_id LEFT JOIN contacts k ON k.id=v.contact_id`

func (s *Server) inbox(r *http.Request, id *Ident) (any, error) {
	q := r.URL.Query()
	var rows, counts json.RawMessage
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		who := int64(0)
		if q.Get("mine") != "" {
			who = id.User
		}
		rows, err = db.List(r.Context(), tx, convCols+` WHERE ($1='' OR a.channel=$1) AND v.status=$2 AND ($3=0 OR v.assignee_id=$3) AND CASE $6 WHEN 'later' THEN v.snoozed_until>now() WHEN 'free' THEN v.assignee_id IS NULL AND v.snoozed_until IS NULL AND v.ai_state<>'on' WHEN 'ai' THEN v.ai_state='on' ELSE $2='closed' OR coalesce(v.snoozed_until,'-infinity')<=now() END AND ($7=0 OR $7::int=ANY(v.labels)) AND ($4='' OR v.peer_name ILIKE '%'||$4||'%' OR v.peer_id LIKE '%'||$4||'%' OR k.name ILIKE '%'||$4||'%') AND ($5='' OR v.kind=$5) ORDER BY v.last_at DESC LIMIT 100`,
			q.Get("channel"), first(q.Get("status"), "open"), who, q.Get("q"), q.Get("kind"), q.Get("show"), atoi(q.Get("label")))
		if err == nil {
			counts, err = db.List(r.Context(), tx, "SELECT a.channel,sum(v.unread) AS unread FROM conversations v JOIN meta_accounts a ON a.id=v.account_id WHERE v.status='open' GROUP BY 1")
		}
		return
	})
	return M{"rows": rows, "unread": counts}, err
}

func (s *Server) conversation(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var phone string
	if s.DB.Sys.QueryRow(r.Context(), "SELECT v.peer_id FROM conversations v JOIN meta_accounts a ON a.id=v.account_id AND a.channel='sms' WHERE v.id=$1 AND v.company_id=$2", n, id.Company).Scan(&phone) == nil {
		s.smsFill(r.Context(), id.Company, n, phone, 0)
	}
	out := M{}
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if out["conversation"], err = db.One(r.Context(), tx, convCols+" WHERE v.id=$1", n); err != nil {
			return
		}
		if out["messages"], err = db.List(r.Context(), tx, "SELECT * FROM (SELECT m.id,m.direction,m.kind,m.body,m.status,m.error,m.media,m.heard,m.heard_error,m.ai,m.sources,m.created_at,(SELECT left(x.body,120) FROM messages x WHERE x.id=m.reply_to) AS quote,(SELECT name FROM users u WHERE u.id=m.user_id) AS by FROM messages m WHERE m.conversation_id=$1 ORDER BY m.id DESC LIMIT 200) x ORDER BY id", n); err != nil {
			return
		}
		if out["visitor"], err = s.webVisitor(r.Context(), tx, n); err != nil {
			return
		}
		if out["app"], err = s.appVisitor(r.Context(), tx, n); err != nil {
			return
		}
		out["tickets"] = []any{}
		if id.Can("tickets.view") {
			if out["tickets"], err = db.List(r.Context(), tx, "SELECT t.id,"+ticketRef+" AS ref,t.subject,t.status FROM tickets t WHERE t.conversation_id=$1 AND t.merged_into IS NULL AND (t.status<>'resolved' OR t.resolved_at>now()-interval '3 days') ORDER BY t.id DESC LIMIT 5", n); err != nil {
				return
			}
		}
		_, err = tx.Exec(r.Context(), "UPDATE conversations SET unread=0 WHERE id=$1", n)
		return
	})
	return out, err
}

func (s *Server) conversationSet(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in map[string]any
	if err = body(r, &in); err != nil {
		return nil, err
	}
	closed, given := false, int64(0)
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		if v, ok := in["status"].(string); ok {
			if v != "open" && v != "closed" {
				return badField("status", "Choose open or closed.")
			}
			closed = v == "closed"
			if _, err := tx.Exec(ctx, "UPDATE conversations SET status=$2,snoozed_until=NULL,closed_at=CASE WHEN $2='closed' THEN now() END,ai_state=CASE WHEN $2='closed' THEN '' ELSE ai_state END,ai_due_at=CASE WHEN $2='closed' THEN NULL ELSE ai_due_at END,ai_reason=CASE WHEN $2='closed' THEN '' ELSE ai_reason END WHERE id=$1", n, v); err != nil {
				return err
			}
		}
		if v, ok := in["labels"].([]any); ok {
			l := []int32{}
			for _, x := range v {
				if f, ok := x.(float64); ok {
					l = append(l, int32(f))
				}
			}
			if _, err := tx.Exec(ctx, "UPDATE conversations SET labels=ARRAY(SELECT id::int FROM chat_labels WHERE id=ANY($2::int[]) ORDER BY name) WHERE id=$1", n, l); err != nil {
				return err
			}
		}
		if v, has := in["snooze"]; has {
			var at *time.Time
			if t, ok := v.(string); ok {
				x, err := time.Parse(time.RFC3339, t)
				if err != nil || x.Before(time.Now()) || time.Until(x) > 366*24*time.Hour {
					return badField("snooze", "Choose a time in the future.")
				}
				at = &x
			}
			if _, err := tx.Exec(ctx, "UPDATE conversations SET snoozed_until=$2,unread=0 WHERE id=$1", n, at); err != nil {
				return err
			}
		}
		if v, ok := in["unread"].(bool); ok && v {
			if _, err := tx.Exec(ctx, "UPDATE conversations SET unread=greatest(unread,1) WHERE id=$1", n); err != nil {
				return err
			}
		}
		for key, table := range map[string]string{"assignee_id": "users", "contact_id": "contacts"} {
			v, has := in[key]
			if !has {
				continue
			}
			var to any
			if f, ok := v.(float64); ok {
				to = int64(f)
				var ok bool
				if tx.QueryRow(ctx, "SELECT true FROM "+table+" WHERE id=$1", to).Scan(&ok); !ok {
					return badField(key, "This choice no longer exists.")
				}
			}
			if _, err := tx.Exec(ctx, "UPDATE conversations SET "+key+"=$2 WHERE id=$1", n, to); err != nil {
				return err
			}
			if u, ok := to.(int64); ok && key == "assignee_id" && u != id.User {
				given = u
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if closed {
		s.askRating(r.Context(), n)
		s.Emit(id.Company, "conversation.closed", M{"conversation_id": n, "user_id": id.User})
	}
	if given != 0 {
		s.Hub.ToUser(given, "notice", M{"text": id.Name + " gave you a conversation.", "conversation_id": n})
	}
	s.Hub.ToPerm(id.Company, "inbox.view", "inbox", M{"id": n})
	return nil, nil
}

type conv struct {
	id, account      int64
	kind, peer, name string
	contact          *int64
	lastIn           *time.Time
	context          M
	answers, tries   int
}

const convRow = "SELECT id,account_id,kind,peer_id,coalesce(nullif(peer_name,''),(SELECT name FROM contacts k WHERE k.id=contact_id),''),contact_id,last_inbound_at,context,ai_answers,ai_tries FROM conversations WHERE id=$1"

func (c *conv) scan(row pgx.Row) error {
	return row.Scan(&c.id, &c.account, &c.kind, &c.peer, &c.name, &c.contact, &c.lastIn, &c.context, &c.answers, &c.tries)
}

func (s *Server) convByID(ctx context.Context, n int64) (*conv, error) {
	c := &conv{}
	return c, c.scan(s.DB.Sys.QueryRow(ctx, convRow, n))
}

func (s *Server) loadConv(r *http.Request, id *Ident) (*conv, *metaAccount, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, nil, err
	}
	c := &conv{id: n}
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		return c.scan(tx.QueryRow(r.Context(), convRow, n))
	}); err != nil {
		return nil, nil, err
	}
	a, err := s.account(r.Context(), "a.id=$1 AND a.enabled", c.account)
	if db.NotFound(err) {
		err = conflict("This account is switched off.")
	}
	return c, a, err
}

func (s *Server) reply(r *http.Request, id *Ident) (any, error) {
	c, a, err := s.loadConv(r, id)
	if err != nil {
		return nil, err
	}
	var in struct {
		Text     string   `json:"text"`
		Template int64    `json:"template_id"`
		Vars     []string `json:"vars"`
		Private  bool     `json:"private"` // answer a comment with a direct message
		Buttons  []string `json:"buttons"`
		LinkText string   `json:"link_text"`
		LinkURL  string   `json:"link_url"`
		File     int64    `json:"file_id"`
		ReplyTo  int64    `json:"reply_to"`
		Products []int64  `json:"product_ids"`
		Form     int64    `json:"form_id"`
		Call     string   `json:"call_text"`    // the words on a button that calls us over WhatsApp
		CallMins int      `json:"call_minutes"` // how long it works
		CallRef  string   `json:"call_ref"`     // comes back with the call
		Saved    int64    `json:"saved_id"`     // counts how often a saved reply is used
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	in.Text = strings.TrimSpace(in.Text)
	if in.Template != 0 {
		t, err := s.template(r.Context(), id.Company, in.Template)
		if err != nil || t.Account != a.ID || c.kind != "dm" {
			return nil, badField("template_id", "Choose a template of this WhatsApp account.")
		}
		ext, err := s.sendTpl(r.Context(), a, t, c.peer, in.Vars, nil)
		if err != nil {
			if g := (*graphErr)(nil); !errors.As(err, &g) {
				err = bad(strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + ".")
			}
			return nil, metaErr(err)
		}
		return nil, s.addMessage(r.Context(), a.Company, c.id, "out", "template", t.fill(in.Vars), ext, s.tplMedia(r.Context(), t), id.User)
	}
	if c.kind == "dm" && in.Form != 0 {
		return nil, metaErr(s.sendForm(r.Context(), a, c, in.Form, in.Text, id.User))
	}
	if c.kind == "dm" && len(in.Products) > 0 {
		return nil, metaErr(s.sendProducts(r.Context(), a, c, in.Text, in.Products, id.User))
	}
	if in.Text == "" && in.File == 0 || len([]rune(in.Text)) > 4000 {
		return nil, badField("text", "Write a message of at most 4000 characters.")
	}
	ctx := r.Context()
	if in.Saved != 0 {
		s.DB.Sys.Exec(ctx, "UPDATE saved_replies SET used=used+1 WHERE id=$1 AND company_id=$2", in.Saved, id.Company)
	}
	if c.kind == "dm" && in.Call != "" {
		return nil, metaErr(s.sendCallButton(ctx, a, c, in.Text, in.Call, in.CallMins, in.CallRef, id.User))
	}
	if c.kind == "dm" && (len(in.Buttons) > 0 || in.LinkURL != "" || in.File != 0) {
		x := content{Text: in.Text, Buttons: in.Buttons}
		if err = buttonsOK(in.Buttons); err != nil {
			return nil, err
		}
		if (len(in.Buttons) > 0 || in.LinkURL != "") && (in.Text == "" || len([]rune(in.Text)) > 1000) {
			return nil, badField("text", "Write a message of at most 1000 characters.")
		}
		if in.LinkURL != "" {
			if u, err := url.Parse(in.LinkURL); err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || strings.TrimSpace(in.LinkText) == "" || len([]rune(in.LinkText)) > 20 || len(in.Buttons) > 0 {
				return nil, badField("link_url", "A link needs an address and up to 20 characters for its button.")
			}
			x.Link = [2]string{in.LinkText, in.LinkURL}
		}
		if in.File != 0 {
			if x.File, err = s.fileOf(ctx, id.Company, in.File); err != nil {
				return nil, badField("file_id", "This file no longer exists.")
			}
		}
		return nil, metaErr(s.post(ctx, a, c, x, "", id.User))
	}
	var ext string
	if c.kind == "comment" {
		var out sent
		if in.Private {
			err = s.g(ctx, a.Token, "POST", "me/messages", nil, M{"recipient": M{"comment_id": c.context["comment_id"]}, "message": M{"text": in.Text}}, &out)
		} else {
			err = s.g(ctx, a.Token, "POST", fmt.Sprint(c.context["comment_id"])+map[string]string{"facebook": "/comments", "instagram": "/replies"}[a.Channel], nil, M{"message": in.Text}, &out)
		}
		ext = out.id()
	} else {
		var about string
		if in.ReplyTo != 0 {
			s.DB.Sys.QueryRow(ctx, "SELECT coalesce(external_id,'') FROM messages WHERE id=$1 AND conversation_id=$2", in.ReplyTo, c.id).Scan(&about)
		}
		if a.Channel == "telegram" && strings.HasPrefix(about, "tg-") {
			ext, err = s.say(ctx, a, c, M{"text": in.Text, "reply_to": about[strings.LastIndex(about, "-")+1:]}, true)
		} else if a.Channel == "whatsapp" && about != "" {
			ext, err = s.say(ctx, a, c, M{"type": "text", "text": M{"body": in.Text}, "context": M{"message_id": about}}, true)
		} else {
			ext, err = s.sendText(ctx, a, c, in.Text, true)
		}
	}
	if err != nil {
		return nil, metaErr(err)
	}
	if c.kind == "comment" {
		defer s.DB.Sys.Exec(ctx, "UPDATE messages SET reply_to=(SELECT id FROM messages WHERE company_id=$1 AND external_id=$3) WHERE company_id=$1 AND external_id=$2", a.Company, ext, fmt.Sprint(c.context["comment_id"]))
	}
	if in.ReplyTo != 0 && c.kind == "dm" {
		defer s.DB.Sys.Exec(ctx, "UPDATE messages SET reply_to=$3 WHERE company_id=$1 AND external_id=$2", a.Company, ext, in.ReplyTo)
	}
	kind := "text"
	if c.kind == "comment" && in.Private {
		kind = "private_reply"
	}
	return nil, s.addMessage(ctx, a.Company, c.id, "out", kind, in.Text, ext, M{}, id.User)
}

// window says how a message may be sent now. Only a person may use the seven days of Messenger and Instagram.
func (c *conv) window(channel string, person bool) (tag string, err error) {
	age := time.Duration(math.MaxInt64)
	if c.lastIn != nil {
		age = time.Since(*c.lastIn)
	}
	switch {
	case age <= 24*time.Hour || channel == "phone" || channel == "web" || channel == "sms" || channel == "own" || channel == "line" || channel == "viber" || channel == "telegram" && !strings.HasPrefix(c.peer, "biz-"):
		return "", nil
	case channel == "telegram":
		return "", conflict("This person last wrote to your own Telegram account more than 24 hours ago. Answer in Telegram itself.")
	case channel == "whatsapp":
		return "", conflict("The customer last wrote more than 24 hours ago. Send an approved template instead.")
	case !person:
		return "", conflict("The customer last wrote more than 24 hours ago. Only a person may answer now.")
	case age > 7*24*time.Hour:
		return "", conflict("The customer last wrote more than 7 days ago. Meta does not allow a reply until they write again.")
	}
	return "HUMAN_AGENT", nil
}

// say sends one message to a person. m is the content: {"type":"text","text":…} for WhatsApp, {"text":…} for Messenger and Instagram.
func (s *Server) say(ctx context.Context, a *metaAccount, c *conv, m M, person bool) (string, error) {
	tag, err := c.window(a.Channel, person)
	if err != nil {
		return "", err
	}
	var out sent
	switch a.Channel {
	case "web":
		ext := "web-" + secure.Hex(12)
		return ext, s.keepSent(ctx, a, ext, m)
	case "sms":
		return s.saySMS(ctx, a, c, m)
	case "telegram":
		return s.tgSay(ctx, a, c, m)
	case "own":
		return s.ownSay(ctx, a, c, m)
	case "line":
		return s.lineSay(ctx, a, c, m)
	case "viber":
		return s.viberSay(ctx, a, c, m)
	}
	if a.Channel == "whatsapp" {
		err = s.g(ctx, a.Token, "POST", a.External+"/messages", nil, waTo(c.peer, m), &out)
	} else {
		b := M{"recipient": M{"id": c.peer}, "messaging_type": "RESPONSE", "message": m}
		if tag != "" {
			b["messaging_type"], b["tag"] = "MESSAGE_TAG", tag
		}
		err = s.g(ctx, a.Token, "POST", "me/messages", nil, b, &out)
	}
	return out.id(), err
}

func (s *Server) sendText(ctx context.Context, a *metaAccount, c *conv, text string, person bool) (string, error) {
	if a.Channel == "whatsapp" {
		return s.say(ctx, a, c, M{"type": "text", "text": M{"body": text}}, person)
	}
	return s.say(ctx, a, c, M{"text": text}, person)
}

type upload struct {
	body   io.Reader
	typ    string
	offset bool // the second step of Meta's file upload
	size   int64
}

// replyMedia sends a file. Meta fetches it from our address.
func (s *Server) replyMedia(r *http.Request, id *Ident) (any, error) {
	c, a, err := s.loadConv(r, id)
	if err != nil {
		return nil, err
	}
	if c.kind != "dm" {
		return nil, bad("A comment can be answered with text only.")
	}
	if _, err = c.window(a.Channel, true); err != nil {
		return nil, err
	}
	f, err := s.takeFile(r, id, false)
	if err != nil {
		return nil, err
	}
	if a.Channel == "instagram" && f.kind() == "document" && f.Mime != "application/pdf" {
		return nil, badField("file", "Instagram takes pictures, videos, audio and PDF.")
	}
	return nil, metaErr(s.post(r.Context(), a, c, content{Text: strings.TrimSpace(r.FormValue("caption")), File: f}, "", id.User))
}

// media passes a WhatsApp file through, because Meta wants the token for every download.
func (s *Server) media(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "message")
	if err != nil {
		return nil, err
	}
	var acc int64
	var m struct{ ID, Name, File, Mime string }
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), "SELECT v.account_id,m.media FROM messages m JOIN conversations v ON v.id=m.conversation_id WHERE m.id=$1", n).Scan(&acc, &m)
	}); err != nil {
		return nil, err
	}
	if m.File != "" {
		f, mime, err := s.webFileOf(r.Context(), id.Company, M{"file": m.File})
		if err != nil {
			return nil, err
		}
		return mediaReply(f, mime), nil
	}
	a, err := s.account(r.Context(), "a.id=$1", acc)
	if err == nil && a.Channel == "telegram" {
		b, mime, err := s.tgFileOf(r.Context(), a, m.ID)
		if err != nil {
			return nil, err
		}
		return mediaReply(b, first(mime, m.Mime)), nil
	}
	if err != nil || !regexp.MustCompile(`^[0-9]+$`).MatchString(m.ID) {
		return nil, notFound()
	}
	b, mime, err := s.mediaOpen(r.Context(), a, m.ID)
	if err != nil {
		return nil, metaErr(err)
	}
	return mediaReply(b, mime), nil
}

func mediaReply(b io.ReadCloser, mime string) fileReply {
	return func(w http.ResponseWriter, r *http.Request) {
		defer b.Close()
		inline := false
		for _, p := range []string{"image/jpeg", "image/png", "image/webp", "audio/", "video/"} {
			inline = inline || strings.HasPrefix(mime, p)
		}
		if !inline { // a customer's file must not run as a page here
			mime = "application/octet-stream"
			w.Header().Set("Content-Disposition", "attachment")
		}
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "private, max-age=3600")
		w.Header().Set("Content-Security-Policy", "sandbox")
		io.Copy(w, io.LimitReader(b, 100<<20))
	}
}

// mediaOpen downloads a WhatsApp file. The token goes to Meta only.
func (s *Server) mediaOpen(ctx context.Context, a *metaAccount, id string) (io.ReadCloser, string, error) {
	var at struct {
		URL  string
		Mime string `json:"mime_type"`
	}
	if err := s.g(ctx, a.Token, "GET", id, nil, nil, &at); err != nil {
		return nil, "", err
	}
	u, err := url.Parse(at.URL)
	own, _ := url.Parse(s.Cfg.GraphURL)
	if err != nil || u.Host != own.Host && !strings.HasSuffix(u.Hostname(), ".fbsbx.com") && !strings.HasSuffix(u.Hostname(), ".facebook.com") {
		return nil, "", notFound()
	}
	q, _ := http.NewRequestWithContext(ctx, "GET", at.URL, nil)
	q.Header.Set("Authorization", "Bearer "+a.Token)
	res, err := s.graph.Do(q)
	if err != nil {
		return nil, "", &Err{502, "meta", "Meta did not send this file.", ""}
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		return nil, "", &Err{502, "meta", "Meta did not send this file. It may be too old.", ""}
	}
	return res.Body, at.Mime, nil
}

// startChat writes first to someone, with a template.
func (s *Server) startChat(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Phone    string   `json:"phone"`
		Template int64    `json:"template_id"`
		Vars     []string `json:"vars"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	to := NormPhone(in.Phone, s.countryOf(r.Context(), id.Company))
	if len(to) < 7 {
		return nil, badField("phone", "Enter a phone number with country code.")
	}
	t, err := s.template(r.Context(), id.Company, in.Template)
	if err != nil {
		return nil, badField("template_id", "Choose a template.")
	}
	a, err := s.account(r.Context(), "a.id=$1 AND a.enabled", t.Account)
	if err != nil {
		return nil, conflict("This WhatsApp account is switched off.")
	}
	ext, err := s.sendTpl(r.Context(), a, t, to, in.Vars, nil)
	if err != nil {
		return nil, metaErr(err)
	}
	c, err := s.talk(r.Context(), a, "dm", to, "")
	if err != nil {
		return nil, err
	}
	return M{"id": c}, s.addMessage(r.Context(), a.Company, c, "out", "template", t.fill(in.Vars), ext, s.tplMedia(r.Context(), t), id.User)
}

// ── events from Meta ──

func (s *Server) metaVerify(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	a, err := s.account(r.Context(), "a.public_id=$1", r.PathValue("public"))
	if err != nil || q.Get("hub.mode") != "subscribe" || !secure.Equal(q.Get("hub.verify_token"), a.Verify) {
		return forbidden()
	}
	w.Header().Set("Content-Type", "text/plain")
	io.WriteString(w, regexp.MustCompile(`[^A-Za-z0-9_-]`).ReplaceAllString(q.Get("hub.challenge"), ""))
	return nil
}

type metaEvent struct {
	Object string `json:"object"`
	Entry  []struct {
		ID        string `json:"id"`
		Messaging []struct {
			Sender    struct{ ID string } `json:"sender"`
			Recipient struct{ ID string } `json:"recipient"`
			Message   *struct {
				MID         string                    `json:"mid"`
				Text        string                    `json:"text"`
				Echo        bool                      `json:"is_echo"`
				Referral    M                         `json:"referral"`
				Quick       *struct{ Payload string } `json:"quick_reply"`
				Attachments []struct {
					Type    string
					Payload struct{ URL, Title string }
				} `json:"attachments"`
			} `json:"message"`
			Postback *struct {
				MID, Title, Payload string
				Referral            M
			} `json:"postback"`
			Delivery *struct{ MIDs []string } `json:"delivery"`
			Read     *struct {
				MID       string
				Watermark int64
			} `json:"read"`
			Referral M `json:"referral"`
		} `json:"messaging"`
		Changes []struct {
			Field string          `json:"field"`
			Value json.RawMessage `json:"value"`
		} `json:"changes"`
	} `json:"entry"`
}

func (s *Server) metaHook(w http.ResponseWriter, r *http.Request) error {
	a, err := s.account(r.Context(), "a.public_id=$1", r.PathValue("public"))
	if err != nil {
		return err
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 5<<20))
	if err != nil {
		return &Err{413, "too_large", "The request is too large.", ""}
	}
	m := hexSig.FindStringSubmatch(r.Header.Get("X-Hub-Signature-256"))
	if a.Secret == "" || m == nil || !secure.Equal(m[2], secure.HMACHex(a.Secret, b)) {
		return &Err{401, "bad_signature", "The signature does not match the app secret.", ""}
	}
	var ev metaEvent
	if json.Unmarshal(b, &ev) != nil {
		return bad("The request is not valid JSON.")
	}
	ctx, stop := context.WithTimeout(context.WithoutCancel(r.Context()), 50*time.Second)
	defer stop()
	if err := s.metaHandle(ctx, a, &ev); err != nil {
		slog.Error("Meta event", "account", a.ID, "err", err)
		return err // Meta sends it again; everything we stored is skipped then
	}
	writeJSON(w, 200, M{"ok": true})
	return nil
}

// asset finds the account an event is about. One Meta app serves several pages and numbers of the same company.
func (s *Server) asset(ctx context.Context, via *metaAccount, channel, external string) *metaAccount {
	if via.Channel == channel && via.External == external {
		if !via.Enabled {
			return nil
		}
		return via
	}
	a, err := s.account(ctx, "a.company_id=$1 AND a.channel=$2 AND a.external_id=$3 AND a.enabled LIMIT 1", via.Company, channel, external)
	if err != nil {
		return nil
	}
	return a
}

func (s *Server) metaHandle(ctx context.Context, via *metaAccount, ev *metaEvent) error {
	s.DB.Sys.Exec(ctx, "UPDATE meta_accounts SET last_event_at=now() WHERE id=$1", via.ID)
	channel := map[string]string{"page": "facebook", "instagram": "instagram"}[ev.Object]
	for _, e := range ev.Entry {
		for _, m := range e.Messaging {
			a := s.asset(ctx, via, channel, e.ID)
			if a == nil {
				continue
			}
			if m.Delivery != nil {
				for _, id := range m.Delivery.MIDs {
					s.messageStatus(ctx, a.Company, id, "delivered", "")
				}
				continue
			}
			if m.Read != nil {
				s.DB.Sys.Exec(ctx, "UPDATE messages m SET status='read' FROM conversations v WHERE v.id=m.conversation_id AND v.account_id=$1 AND v.kind='dm' AND v.peer_id=$2 AND m.direction='out' AND m.status IN ('sent','delivered')", a.ID, m.Sender.ID)
				continue
			}
			text, mid, kind, media, dir, peer := "", "", "text", M{}, "in", m.Sender.ID
			switch {
			case m.Message != nil:
				text, mid = m.Message.Text, m.Message.MID
				if len(m.Message.Attachments) > 0 {
					more := []M{}
					for i, x := range m.Message.Attachments {
						k, d, say := attached(x.Type, x.Payload.URL, x.Payload.Title)
						if i == 0 {
							kind, media, text = k, d, first(text, say)
						} else if i < 30 {
							more = append(more, M{"kind": k, "media": d, "text": say})
						}
					}
					if len(more) > 0 {
						media["more"] = more
					}
				}
				if m.Message.Quick != nil {
					kind, media["payload"] = "button", m.Message.Quick.Payload
				}
				if m.Message.Echo { // sent from Meta's own inbox
					dir, peer = "out", m.Recipient.ID
				}
			case m.Postback != nil:
				text, mid, kind = first(m.Postback.Title, m.Postback.Payload), m.Postback.MID, "button"
				media["payload"] = m.Postback.Payload
			case m.Referral != nil: // someone who wrote before opened a link or ad
				if ref, _ := m.Referral["ref"].(string); ref != "" {
					if conv, err := s.talk(ctx, a, "dm", peer, ""); err == nil {
						s.cameFrom(ctx, a, conv, ref, "")
					}
				}
				continue
			default:
				continue
			}
			var about M
			ref := m.Referral
			if m.Message != nil && m.Message.Referral != nil {
				ref = m.Message.Referral
			} else if m.Postback != nil && m.Postback.Referral != nil {
				ref = m.Postback.Referral
			}
			if ref["ad_id"] != nil {
				ref["source_id"] = fmt.Sprint(ref["ad_id"])
				about = M{"ad": ref}
			}
			if x, _ := ref["ref"].(string); x != "" {
				media["ref"] = x
			}
			name := ""
			var known bool
			s.DB.Sys.QueryRow(ctx, "SELECT peer_name<>'' FROM conversations WHERE account_id=$1 AND kind='dm' AND peer_id=$2", a.ID, peer).Scan(&known)
			if !known {
				var p struct{ Name, First_name, Last_name, Username string }
				s.g(ctx, a.Token, "GET", peer, url.Values{"fields": {map[string]string{"facebook": "first_name,last_name", "instagram": "name,username"}[a.Channel]}}, nil, &p)
				name = first(p.Name, p.First_name+" "+p.Last_name, p.Username)
			}
			if err := s.receive(ctx, a, "dm", peer, name, dir, kind, text, mid, media, about); err != nil {
				return err
			}
		}
		for _, c := range e.Changes {
			if err := s.metaChange(ctx, via, ev.Object, e.ID, c.Field, c.Value); err != nil {
				return err
			}
		}
	}
	return nil
}

// attached turns one attachment of Messenger or Instagram into the kind we store, and into words when it is something people shared.
func attached(kind, link, title string) (string, M, string) {
	d := M{"url": link, "name": title}
	switch kind {
	case "sticker":
		d["name"] = "Sticker"
		return "image", d, ""
	case "post", "ig_post", "share", "reel", "ig_reel", "fallback":
		what := map[string]string{"reel": "Shared a reel", "ig_reel": "Shared a reel", "fallback": "Shared a link"}[kind]
		if what = first(what, "Shared a post"); title != "" {
			what += ": " + cutRunes(title, 200)
		}
		return "link", d, what
	case "story_mention":
		d["name"] = "Story"
		return kind, d, "Mentioned you in a story"
	}
	return first(kind, "file"), d, ""
}

func (s *Server) receive(ctx context.Context, a *metaAccount, kind, peer, name, dir, mkind, text, ext string, media, about M) error {
	conv, err := s.talk(ctx, a, kind, peer, name)
	if err != nil {
		return err
	}
	if about != nil {
		b, _ := json.Marshal(about)
		s.DB.Sys.Exec(ctx, "UPDATE conversations SET context=context||$2,ad_at=CASE WHEN $2::jsonb ? 'ad' THEN now() ELSE ad_at END WHERE id=$1", conv, b)
	}
	var gone bool
	if s.DB.Sys.QueryRow(ctx, "SELECT blocked FROM conversations WHERE id=$1", conv).Scan(&gone); gone && dir == "in" {
		return nil
	}
	var seen, isNew, quiet bool // quiet: the conversation was closed, so it needs somebody again
	s.DB.Sys.QueryRow(ctx, "SELECT last_inbound_at IS NULL,last_inbound_at IS NULL OR status='closed' FROM conversations WHERE id=$1", conv).Scan(&isNew, &quiet)
	if ext != "" {
		s.DB.Sys.QueryRow(ctx, "SELECT true FROM messages WHERE company_id=$1 AND external_id=$2", a.Company, ext).Scan(&seen)
	}
	more, _ := media["more"].([]M)
	delete(media, "more")
	if err = s.addMessage(ctx, a.Company, conv, dir, mkind, text, ext, media, nil); err != nil || seen {
		return err
	}
	for i, x := range more { // several pictures in one message
		m, _ := x["media"].(M)
		if err = s.addMessage(ctx, a.Company, conv, dir, fmt.Sprint(x["kind"]), fmt.Sprint(x["text"]), fmt.Sprintf("%s#%d", ext, i+2), m, nil); err != nil {
			return err
		}
	}
	if dir == "out" {
		return nil
	}
	data := M{"conversation_id": conv, "channel": a.Channel, "kind": kind, "from": peer, "name": name, "text": text, "type": mkind}
	var msg int64
	if s.DB.Sys.QueryRow(ctx, "SELECT id FROM messages WHERE conversation_id=$1 AND direction='in' AND ($2='' OR external_id=$2) ORDER BY id DESC LIMIT 1", conv, ext).Scan(&msg) == nil {
		data["message_id"] = msg
	}
	if a.Channel == "sms" {
		data["phone"] = peer
	}
	if a.Channel == "web" || a.Channel == "sms" || chatApp(a.Channel) {
		var contact *int64
		s.DB.Sys.QueryRow(ctx, "SELECT contact_id FROM conversations WHERE id=$1", conv).Scan(&contact)
		data["contact_id"] = contact
	}
	if a.Channel == "whatsapp" {
		data["phone"] = peer
		// Someone new on WhatsApp becomes a contact.
		var contact *int64
		s.DB.Sys.QueryRow(ctx, "SELECT contact_id FROM conversations WHERE id=$1", conv).Scan(&contact)
		if contact == nil {
			if contact = s.newPerson(ctx, a, peer, name); contact != nil {
				s.DB.Sys.Exec(ctx, "UPDATE conversations SET contact_id=$2 WHERE id=$1", conv, *contact)
			}
		}
		data["contact_id"] = contact
		s.DB.Sys.Exec(ctx, "UPDATE wa_recipients SET status='replied',replied_at=now(),read_at=coalesce(read_at,now()),updated_at=now() WHERE id=(SELECT id FROM wa_recipients WHERE company_id=$1 AND phone=$2 AND status IN ('sent','delivered','read') AND updated_at>now()-interval '3 days' ORDER BY id DESC LIMIT 1)", a.Company, peer)
	}
	selling := false
	if order := media["order"]; order != nil {
		selling = s.keepOrder(ctx, a, conv, media, strings.TrimSpace(fmt.Sprint(media["note"])))
	}
	if isNew || media["ref"] != nil {
		ref, _ := media["ref"].(string)
		s.cameFrom(ctx, a, conv, ref, text)
	}
	s.Emit(a.Company, "message.received", data)
	if mkind == "audio" && msg != 0 {
		var all bool
		if s.DB.Sys.QueryRow(ctx, "SELECT hear_all FROM meta_accounts WHERE id=$1", a.ID).Scan(&all); all {
			go func() {
				defer safe.Catch()

				ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
				defer stop()
				s.writeOut(ctx, a, aiJob{company: a.Company, conv: conv}, msg)
			}()
		}
	}
	if kind == "dm" && msg != 0 && (mkind == "image" || mkind == "document") {
		s.receipt(ctx, a, conv, msg)
	}
	if kind == "comment" {
		if s.autoHide(ctx, a, text, ext) {
			return nil
		}
		s.autoComment(ctx, a, conv, text, ext, fmt.Sprint(about["post_id"]))
		return nil
	}
	if mkind == "reaction" || mkind == "order" && !selling {
		return nil
	}
	if mkind == "form" || mkind == "call_answer" {
		return nil // the thank you text went out already, and an answer about calls needs none
	}
	payload, _ := media["payload"].(string)
	s.route(ctx, a, conv, text, isNew || ext != "" && about["ad"] != nil || media["ref"] != nil)
	if strings.HasPrefix(payload, "svc:") {
		if c, e := s.convByID(ctx, conv); e == nil && s.pressed(ctx, a, c, payload) {
			return nil
		}
	}
	if c, e := s.convByID(ctx, conv); e == nil && s.chatWords(ctx, a, c, text) {
		return nil
	}
	// A workflow may wait for exactly this answer. Then no rule and no AI talks in between.
	if s.chatAnswer(ctx, a.Company, "chat:"+itoa(conv), text, mkind, media) || a.Channel == "sms" && s.chatAnswer(ctx, a.Company, "sms:"+peer, text, mkind, media) {
		return nil
	}
	if run, _, asks := s.chatLive(ctx, conv); run != 0 && !asks { // a chat flow is about to answer
		return nil
	}
	if s.autoReply(ctx, a, conv, text, payload, isNew) {
		return nil
	}
	if !s.aiPlan(ctx, a, conv) && quiet {
		s.assign(ctx, a, conv)
	}
	return nil
}

var rank = map[string]int{"sent": 1, "delivered": 2, "read": 3, "failed": 4}

func (s *Server) messageStatus(ctx context.Context, company int64, ext, status, problem string) {
	n := rank[status]
	if n == 0 {
		return
	}
	var conv, msg int64
	if s.DB.Sys.QueryRow(ctx, "UPDATE messages SET status=$3,error=$4 WHERE company_id=$1 AND external_id=$2 AND direction='out' AND (CASE status WHEN 'read' THEN 3 WHEN 'delivered' THEN 2 WHEN 'failed' THEN 4 ELSE 1 END)<$5 RETURNING conversation_id,id", company, ext, status, problem, n).Scan(&conv, &msg) == nil {
		s.Hub.ToPerm(company, "inbox.view", "inbox", M{"id": conv, "status": status})
		s.Emit(company, "message.status", M{"message_id": msg, "conversation_id": conv, "status": status, "error": problem})
	}
	s.DB.Sys.Exec(ctx, "UPDATE wa_recipients SET status=$3,error=$4,read_at=CASE WHEN $3='read' THEN now() ELSE read_at END,updated_at=now() WHERE company_id=$1 AND external_id=$2 AND status<>'pending' AND (CASE status WHEN 'read' THEN 3 WHEN 'delivered' THEN 2 WHEN 'failed' THEN 4 WHEN 'replied' THEN 5 ELSE 0 END)<$5", company, ext, status, problem, n)
}

func (s *Server) metaChange(ctx context.Context, via *metaAccount, object, entry, field string, raw json.RawMessage) error {
	switch object + "/" + field {
	case "whatsapp_business_account/messages":
		return s.waMessages(ctx, via, raw)
	case "whatsapp_business_account/calls":
		return s.waCallEvent(ctx, via, raw)
	case "whatsapp_business_account/message_template_status_update":
		var v struct {
			Event, Reason string
			ID            json.Number `json:"message_template_id"`
		}
		json.Unmarshal(raw, &v)
		if v.Reason == "NONE" {
			v.Reason = ""
		}
		var name string
		if s.DB.Sys.QueryRow(ctx, "UPDATE wa_templates SET status=$3,reject_reason=$4 WHERE company_id=$1 AND external_id=$2 RETURNING name", via.Company, v.ID.String(), v.Event, v.Reason).Scan(&name) == nil {
			s.Hub.ToPerm(via.Company, "meta.edit", "notice", M{"text": "WhatsApp template " + name + ": " + strings.ToLower(v.Event)})
		}
	case "whatsapp_business_account/user_preferences":
		var v struct {
			Prefs []struct {
				WaID     string `json:"wa_id"`
				User     string `json:"user_id"`
				Category string
				Value    string
			} `json:"user_preferences"`
		}
		json.Unmarshal(raw, &v)
		for _, x := range v.Prefs {
			if x.Category == "marketing_messages" && (x.Value == "stop" || x.Value == "resume") {
				s.consent(ctx, via.Company, first(x.WaID, x.User), x.Value == "resume", "meta")
			}
		}
	case "whatsapp_business_account/phone_number_quality_update":
		var v struct {
			Number string `json:"display_phone_number"`
			Event  string
			Limit  string `json:"current_limit"`
		}
		json.Unmarshal(raw, &v)
		s.numberChanged(ctx, via, strings.TrimSpace(fmt.Sprintf("WhatsApp number %s: %s %s", v.Number, strings.ToLower(v.Event), strings.ToLower(strings.ReplaceAll(v.Limit, "_", " ")))))
	case "whatsapp_business_account/account_update":
		var v struct{ Event string }
		json.Unmarshal(raw, &v)
		s.numberChanged(ctx, via, "Meta changed your WhatsApp account: "+strings.ToLower(strings.ReplaceAll(v.Event, "_", " ")))
	case "whatsapp_business_account/template_category_update":
		var v struct {
			ID  json.Number `json:"message_template_id"`
			New string      `json:"new_category"`
		}
		json.Unmarshal(raw, &v)
		var name string
		if s.DB.Sys.QueryRow(ctx, "UPDATE wa_templates SET category=$3 WHERE company_id=$1 AND external_id=$2 AND $3 IN ('UTILITY','MARKETING','AUTHENTICATION') RETURNING name", via.Company, v.ID.String(), v.New).Scan(&name) == nil {
			s.Hub.ToPerm(via.Company, "meta.edit", "notice", M{"text": "Meta moved the template " + name + " to " + strings.ToLower(v.New) + ". The price changes with it."})
		}
	case "whatsapp_business_account/smb_message_echoes": // sent from the WhatsApp Business app on the phone
		var v struct {
			Meta struct {
				ID string `json:"phone_number_id"`
			} `json:"metadata"`
			Echoes []struct {
				To, ID, Type string
				Text         struct{ Body string }
			} `json:"message_echoes"`
		}
		json.Unmarshal(raw, &v)
		if a := s.asset(ctx, via, "whatsapp", v.Meta.ID); a != nil {
			for _, x := range v.Echoes {
				if err := s.receive(ctx, a, "dm", x.To, "", "out", first(x.Type, "text"), x.Text.Body, x.ID, M{"phone_app": true}, nil); err != nil {
					return err
				}
			}
		}
	case "page/leadgen":
		var v struct {
			Lead json.Number `json:"leadgen_id"`
			Form json.Number `json:"form_id"`
			Page json.Number `json:"page_id"`
		}
		json.Unmarshal(raw, &v)
		if a := s.asset(ctx, via, "facebook", entry); a != nil && regexp.MustCompile(`^[0-9]+$`).MatchString(v.Lead.String()) {
			return s.leadAd(ctx, a, v.Lead.String())
		}
	case "page/feed":
		var v struct {
			Item, Verb, Message string
			Comment             string                    `json:"comment_id"`
			Post                string                    `json:"post_id"`
			From                struct{ ID, Name string } `json:"from"`
		}
		json.Unmarshal(raw, &v)
		if a := s.asset(ctx, via, "facebook", entry); a != nil && v.Item == "comment" && v.Verb == "add" && v.From.ID != entry {
			return s.receive(ctx, a, "comment", first(v.From.ID, v.Comment), v.From.Name, "in", "comment", v.Message, v.Comment, M{"post_id": v.Post}, M{"comment_id": v.Comment, "post_id": v.Post})
		} else if a != nil && v.Item == "comment" && v.Verb == "remove" {
			_, err := s.DB.Sys.Exec(ctx, "UPDATE messages SET gone=true WHERE company_id=$1 AND external_id=$2", a.Company, v.Comment)
			return err
		}
	case "page/mention":
		var v struct {
			Item, Verb, Message string
			Comment             string `json:"comment_id"`
			Post                string `json:"post_id"`
			Name                string `json:"sender_name"`
		}
		json.Unmarshal(raw, &v)
		if a := s.asset(ctx, via, "facebook", entry); a != nil && v.Post != "" && v.Verb != "remove" {
			return s.mentioned(ctx, a, mention{Kind: map[bool]string{true: "comment", false: "post"}[v.Comment != ""], Media: v.Post, Comment: v.Comment, Name: v.Name, Text: v.Message})
		}
	case "page/ratings":
		if a := s.asset(ctx, via, "facebook", entry); a != nil {
			return s.pageReviews(ctx, a)
		}
	case "instagram/mentions":
		var v struct {
			Comment string `json:"comment_id"`
			Media   string `json:"media_id"`
		}
		json.Unmarshal(raw, &v)
		if a := s.asset(ctx, via, "instagram", entry); a != nil && regexp.MustCompile(`^[0-9]+$`).MatchString(v.Media) && regexp.MustCompile(`^[0-9]*$`).MatchString(v.Comment) {
			return s.igMention(ctx, a, v.Media, v.Comment)
		}
	case "instagram/comments":
		var v struct {
			ID, Text string
			From     struct{ ID, Username string } `json:"from"`
			Media    struct{ ID string }           `json:"media"`
		}
		json.Unmarshal(raw, &v)
		if a := s.asset(ctx, via, "instagram", entry); a != nil && v.From.ID != entry {
			return s.receive(ctx, a, "comment", v.From.ID, v.From.Username, "in", "comment", v.Text, v.ID, M{"post_id": v.Media.ID}, M{"comment_id": v.ID, "post_id": v.Media.ID})
		}
	}
	return nil
}

var orderPayload = regexp.MustCompile(`^order:([0-9]+):(confirmed|cancelled)$`)

func (s *Server) waMessages(ctx context.Context, via *metaAccount, raw json.RawMessage) error {
	type file struct {
		ID, Caption, Filename string
		Mime                  string `json:"mime_type"`
	}
	var v struct {
		Meta struct {
			ID string `json:"phone_number_id"`
		} `json:"metadata"`
		Contacts []struct {
			WaID    string `json:"wa_id"`
			User    string `json:"user_id"`
			Profile struct{ Name, Username string }
		}
		Messages []struct {
			From, ID, Type string
			User           string `json:"from_user_id"`
			Text           struct{ Body string }
			Button         struct{ Text, Payload string }
			Interactive    struct {
				Button struct{ ID, Title string } `json:"button_reply"`
				List   struct{ ID, Title string } `json:"list_reply"`
				Form   struct {
					Answers string `json:"response_json"`
				} `json:"nfm_reply"`
				Permit *struct {
					Response string
					Forever  bool   `json:"is_permanent"`
					Until    any    `json:"expiration_timestamp"`
					Source   string `json:"response_source"`
				} `json:"call_permission_reply"`
			}
			Image, Audio, Video, Document, Sticker *file
			Location                               *struct {
				Latitude, Longitude float64
				Name, Address       string
			}
			Reaction *struct{ Emoji string }
			Order    *struct {
				Text  string
				Items []cartItem `json:"product_items"`
			}
			System *struct {
				Body, Type string
				New        string `json:"wa_id"`
				NewID      string `json:"new_wa_id"`
			}
			Contacts []struct {
				Name struct {
					Formatted string `json:"formatted_name"`
				}
				Phones []struct{ Phone string }
			}
			Context *struct {
				ID      string
				Product *struct {
					Retailer string `json:"product_retailer_id"`
				} `json:"referred_product"`
			}
			Referral M
		}
		Statuses []struct {
			ID, Status string
			Errors     []struct {
				Code           int
				Title, Message string
			}
			To      string `json:"recipient_id"`
			Pricing *struct {
				Billable *bool
				Category string
				Type     string
			}
		}
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	a := s.asset(ctx, via, "whatsapp", v.Meta.ID)
	if a == nil {
		return nil
	}
	for _, x := range v.Statuses {
		p := ""
		if len(x.Errors) > 0 {
			p = first(x.Errors[0].Message, x.Errors[0].Title)
			switch x.Errors[0].Code {
			case 131050:
				s.consent(ctx, a.Company, x.To, false, "meta")
				p = "This person stopped offers from you in WhatsApp."
			case 131066: // from March 2027; before that it came as 131049
				p = "WhatsApp held this offer back because people did not like this template, or because of its price limit. Improve the text before you send it again."
			case 131049:
				p = "WhatsApp limits how many offers a person gets. Try again after a day or more."
				s.tryLater(ctx, a.Company, x.ID, p)
			}
		}
		if x.Pricing != nil {
			paid := x.Pricing.Billable
			if paid == nil && x.Pricing.Type != "" {
				b := x.Pricing.Type == "regular"
				paid = &b
			}
			s.DB.Sys.Exec(ctx, "UPDATE messages SET price_kind=$3,billable=coalesce($4,billable) WHERE company_id=$1 AND external_id=$2", a.Company, x.ID, strings.ToLower(x.Pricing.Category), paid)
		}
		s.messageStatus(ctx, a.Company, x.ID, x.Status, p)
	}
	for _, m := range v.Messages {
		name := ""
		for _, c := range v.Contacts {
			if c.WaID != "" && c.WaID == m.From || c.User != "" && c.User == m.User || len(v.Contacts) == 1 {
				name, m.User = first(c.Profile.Name, c.Profile.Username), first(m.User, c.User)
			}
		}
		peer := s.waPeer(ctx, a, m.From, m.User)
		if peer == "" {
			continue
		}
		if m.System != nil { // the customer changed the number
			if to := first(m.System.NewID, m.System.New); to != "" && to != peer {
				s.DB.Sys.Exec(ctx, "UPDATE conversations SET peer_id=$3 WHERE account_id=$1 AND kind='dm' AND peer_id=$2 AND NOT EXISTS (SELECT 1 FROM conversations x WHERE x.account_id=$1 AND x.kind='dm' AND x.peer_id=$3)", a.ID, peer, to)
			}
			continue
		}
		text, media, kind := m.Text.Body, M{}, m.Type
		var answers M
		var form *chatForm
		switch m.Type {
		case "button":
			text = m.Button.Text
			if p := orderPayload.FindStringSubmatch(m.Button.Payload); p != nil {
				var ok bool // only the customer of that order may decide, and only while it is open
				if s.DB.Sys.QueryRow(ctx, "SELECT true FROM orders WHERE id=$1::text::bigint AND company_id=$2 AND phone=$3 AND status IN ('pending','no_answer','review')", p[1], a.Company, m.From).Scan(&ok); ok && s.PBX != nil {
					s.PBX.DecideOrder(atoi(p[1]), p[2], "whatsapp")
				}
			}
		case "interactive":
			text, kind = first(m.Interactive.Button.Title, m.Interactive.List.Title), "button"
			media["payload"] = first(m.Interactive.Button.ID, m.Interactive.List.ID)
			if m.Interactive.Form.Answers != "" {
				kind, media = "form", M{}
				text, form, answers = s.answered(ctx, a, m.Interactive.Form.Answers)
			}
			if p := m.Interactive.Permit; p != nil { // may we call this customer?
				kind = "call_answer"
				text, media = s.permitReply(ctx, a, peer, p.Response, p.Source, p.Forever, p.Until)
			}
		case "order":
			if m.Order != nil {
				t, rows, sum, cur := s.cart(ctx, a, m.Order.Items)
				text = strings.TrimSpace(t + "\n" + m.Order.Text)
				media = M{"order": rows, "amount": sum, "currency": cur, "note": m.Order.Text}
			}
		case "contacts":
			l := []string{}
			for _, c := range m.Contacts {
				t := c.Name.Formatted
				for _, p := range c.Phones {
					t += " " + p.Phone
				}
				l = append(l, t)
			}
			text = strings.Join(l, "\n")
		case "unsupported":
			text = "This message can only be read in WhatsApp itself."
		case "location":
			if m.Location != nil {
				text = first(m.Location.Name, m.Location.Address, fmt.Sprintf("%f, %f", m.Location.Latitude, m.Location.Longitude))
				media = M{"lat": m.Location.Latitude, "lng": m.Location.Longitude}
			}
		case "reaction":
			if m.Reaction != nil {
				text = m.Reaction.Emoji
			}
		}
		for _, f := range []*file{m.Image, m.Audio, m.Video, m.Document, m.Sticker} {
			if f != nil {
				text, media = f.Caption, M{"id": f.ID, "mime": f.Mime, "name": f.Filename}
			}
		}
		var about M
		if m.Context != nil && m.Context.Product != nil {
			var name string
			s.DB.Sys.QueryRow(ctx, "SELECT name FROM chat_products WHERE account_id=$1 AND retailer_id=$2", a.ID, m.Context.Product.Retailer).Scan(&name)
			media["product"], media["product_id"] = first(name, m.Context.Product.Retailer), m.Context.Product.Retailer
		}
		if m.Referral != nil { // the chat began with a click on an ad
			about = M{"ad": m.Referral}
		}
		if err := s.receive(ctx, a, "dm", peer, name, "in", kind, text, m.ID, media, about); err != nil {
			return err
		}
		if m.User != "" {
			s.DB.Sys.Exec(ctx, "UPDATE conversations SET peer_user=$3 WHERE account_id=$1 AND kind='dm' AND peer_id=$2 AND peer_user=''", a.ID, peer, m.User)
			s.DB.Sys.Exec(ctx, "UPDATE contacts SET wa_user_id=$3 WHERE company_id=$1 AND wa_user_id='' AND id=(SELECT contact_id FROM conversations WHERE account_id=$4 AND kind='dm' AND peer_id=$2)", a.Company, peer, m.User, a.ID)
		}
		if m.Context != nil && m.Context.ID != "" {
			s.DB.Sys.Exec(ctx, "UPDATE messages SET reply_to=(SELECT id FROM messages WHERE company_id=$1 AND external_id=$3) WHERE company_id=$1 AND external_id=$2 AND reply_to IS NULL", a.Company, m.ID, m.Context.ID)
		}
		if form != nil {
			s.formDone(ctx, a, peer, m.ID, form, answers)
		}
	}
	return nil
}

// leadAd reads a new entry of a lead form and hands it to the CRM and the dialer.
// ── ads ──

// Meta sends budgets in the smallest unit of the currency. These have none smaller.
var wholeCurrency = []string{"CLP", "COP", "CRC", "HUF", "ISK", "IDR", "JPY", "KRW", "PYG", "TWD", "VND"}

func minor(currency string) float64 {
	if slices.Contains(wholeCurrency, currency) {
		return 1
	}
	return 100
}

func (s *Server) adsTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT id FROM meta_accounts WHERE channel='ads' AND enabled AND token_enc<>''")
	if err != nil {
		return
	}
	ids, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, id := range ids {
		if a, err := s.account(ctx, "a.id=$1", id); err == nil {
			if _, err = s.syncAds(ctx, a); err != nil {
				slog.Warn("ad sync", "account", id, "err", err)
			}
			s.syncAudiences(ctx, a)
		}
	}
	s.ruleTick(ctx)
}

func (s *Server) adsSync(r *http.Request, id *Ident) (any, error) {
	a, err := s.ownAccount(r, id, "id")
	if err != nil {
		return nil, err
	}
	if a.Channel != "ads" {
		return nil, bad("This is not an ad account.")
	}
	n, err := s.syncAds(r.Context(), a)
	if err == nil {
		s.ruleTick(r.Context())
	}
	return M{"campaigns": n}, metaErr(err)
}

func (s *Server) syncAds(ctx context.Context, a *metaAccount) (n int, err error) {
	var acc struct{ Currency string }
	if err = s.g(ctx, a.Token, "GET", "act_"+a.External, url.Values{"fields": {"currency"}}, nil, &acc); err != nil {
		return
	}
	money := func(v string) any {
		if v == "" || v == "0" {
			return nil
		}
		return num(v) / minor(acc.Currency)
	}
	ids := map[string]int64{}
	err = s.pages(ctx, a.Token, "act_"+a.External+"/campaigns", url.Values{"limit": {"200"}, "fields": {"id,name,objective,status,effective_status,daily_budget,lifetime_budget"}}, func(raw json.RawMessage) error {
		var c struct {
			ID, Name, Objective, Status string
			Effective                   string `json:"effective_status"`
			Daily                       string `json:"daily_budget"`
			Life                        string `json:"lifetime_budget"`
		}
		if json.Unmarshal(raw, &c) != nil {
			return nil
		}
		var id int64
		err := s.DB.Sys.QueryRow(ctx, `INSERT INTO ad_campaigns(company_id,account_id,external_id,name,objective,status,effective_status,daily_budget,lifetime_budget,currency) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
			ON CONFLICT (account_id,external_id) DO UPDATE SET name=excluded.name,objective=excluded.objective,status=excluded.status,effective_status=excluded.effective_status,daily_budget=excluded.daily_budget,lifetime_budget=excluded.lifetime_budget,currency=excluded.currency,synced_at=now() RETURNING id`,
			a.Company, a.ID, c.ID, c.Name, c.Objective, c.Status, c.Effective, money(c.Daily), money(c.Life), acc.Currency).Scan(&id)
		ids[c.ID] = id
		n++
		return err
	})
	if err != nil {
		return
	}
	// Chats and leads name the ad they came from, so we keep which campaign it belongs to.
	if err = s.pages(ctx, a.Token, "act_"+a.External+"/ads", url.Values{"limit": {"200"}, "fields": {"id,name,campaign_id,effective_status,creative{thumbnail_url}"}}, func(raw json.RawMessage) error {
		var x struct {
			ID, Name string
			Campaign string `json:"campaign_id"`
			Status   string `json:"effective_status"`
			Creative struct {
				Picture string `json:"thumbnail_url"`
			}
		}
		if json.Unmarshal(raw, &x) != nil || ids[x.Campaign] == 0 {
			return nil
		}
		_, err := s.DB.Sys.Exec(ctx, "INSERT INTO ad_items(company_id,ad_campaign_id,external_id,name,status,picture) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT (ad_campaign_id,external_id) DO UPDATE SET name=excluded.name,status=excluded.status,picture=excluded.picture,synced_at=now()", a.Company, ids[x.Campaign], x.ID, x.Name, x.Status, x.Creative.Picture)
		return err
	}); err != nil {
		return
	}
	err = s.pages(ctx, a.Token, "act_"+a.External+"/insights", url.Values{"level": {"campaign"}, "time_increment": {"1"}, "date_preset": {"last_30d"}, "limit": {"500"}, "fields": {"campaign_id,impressions,reach,clicks,spend,actions"}}, func(raw json.RawMessage) error {
		var i struct {
			Campaign                          string `json:"campaign_id"`
			Date                              string `json:"date_start"`
			Impressions, Reach, Clicks, Spend string
			Actions                           []struct {
				Type  string `json:"action_type"`
				Value string `json:"value"`
			}
		}
		if json.Unmarshal(raw, &i) != nil || ids[i.Campaign] == 0 {
			return nil
		}
		act := map[string]int64{}
		for _, x := range i.Actions {
			act[x.Type] = int64(num(x.Value))
		}
		_, err := s.DB.Sys.Exec(ctx, `INSERT INTO ad_insights(company_id,ad_campaign_id,day,impressions,reach,clicks,spend,leads,messages,purchases) VALUES($1,$2,$3::text::date,$4,$5,$6,$7,$8,$9,$10)
			ON CONFLICT (ad_campaign_id,day) DO UPDATE SET impressions=excluded.impressions,reach=excluded.reach,clicks=excluded.clicks,spend=excluded.spend,leads=excluded.leads,messages=excluded.messages,purchases=excluded.purchases`,
			a.Company, ids[i.Campaign], i.Date, atoi(i.Impressions), atoi(i.Reach), atoi(i.Clicks), num(i.Spend), act["lead"], act["onsite_conversion.messaging_conversation_started_7d"], act["purchase"])
		return err
	})
	return
}

func (s *Server) ownAd(r *http.Request, id *Ident) (n int64, ext, currency string, a *metaAccount, err error) {
	if n, err = pathID(r, "id"); err != nil {
		return
	}
	var acc int64
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), "SELECT external_id,currency,account_id FROM ad_campaigns WHERE id=$1", n).Scan(&ext, &currency, &acc)
	}); err == nil {
		a, err = s.account(r.Context(), "a.id=$1", acc)
	}
	return
}

func (s *Server) adUpdate(r *http.Request, id *Ident) (any, error) {
	n, ext, cur, a, err := s.ownAd(r, id)
	if err != nil {
		return nil, err
	}
	var in struct {
		Status string   `json:"status"`
		Daily  *float64 `json:"daily_budget"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	m := M{}
	if in.Status != "" {
		if in.Status != "ACTIVE" && in.Status != "PAUSED" {
			return nil, badField("status", "Choose ACTIVE or PAUSED.")
		}
		m["status"] = in.Status
	}
	if in.Daily != nil {
		if *in.Daily <= 0 || *in.Daily > 1e9 {
			return nil, badField("daily_budget", "Enter an amount above 0.")
		}
		m["daily_budget"] = int64(math.Round(*in.Daily * minor(cur)))
	}
	if len(m) == 0 {
		return nil, bad("There is nothing to change.")
	}
	if err = s.g(r.Context(), a.Token, "POST", ext, nil, m, nil); err != nil {
		return nil, metaErr(err)
	}
	_, err = s.DB.Sys.Exec(r.Context(), "UPDATE ad_campaigns SET status=coalesce(nullif($2,''),status),effective_status=coalesce(nullif($2,''),effective_status),daily_budget=coalesce($3,daily_budget) WHERE id=$1", n, in.Status, in.Daily)
	s.audit(r, id, "changed", "ad_campaigns", n, m)
	return nil, err
}

// adCreate makes a new campaign. It starts paused, so nothing is spent by accident.
func (s *Server) adCreate(r *http.Request, id *Ident) (any, error) {
	a, err := s.ownAccount(r, id, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Name      string  `json:"name"`
		Objective string  `json:"objective"`
		Daily     float64 `json:"daily_budget"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Name) == "" {
		return nil, badField("name", "Name is required.")
	}
	if !slices.Contains([]string{"OUTCOME_LEADS", "OUTCOME_ENGAGEMENT", "OUTCOME_SALES", "OUTCOME_TRAFFIC", "OUTCOME_AWARENESS"}, in.Objective) {
		return nil, badField("objective", "Choose a goal.")
	}
	var acc struct{ Currency string }
	if err = s.g(r.Context(), a.Token, "GET", "act_"+a.External, url.Values{"fields": {"currency"}}, nil, &acc); err != nil {
		return nil, metaErr(err)
	}
	m := M{"name": in.Name, "objective": in.Objective, "status": "PAUSED", "special_ad_categories": []string{}}
	if in.Daily > 0 {
		m["daily_budget"], m["bid_strategy"] = int64(math.Round(in.Daily*minor(acc.Currency))), "LOWEST_COST_WITHOUT_CAP"
	} else {
		m["is_adset_budget_sharing_enabled"] = false
	}
	if err = s.g(r.Context(), a.Token, "POST", "act_"+a.External+"/campaigns", nil, m, nil); err != nil {
		return nil, metaErr(err)
	}
	s.audit(r, id, "created", "ad_campaigns", in.Name, nil)
	n, err := s.syncAds(r.Context(), a)
	return M{"campaigns": n}, metaErr(err)
}

func (s *Server) adDetail(r *http.Request, id *Ident) (any, error) {
	n, ext, _, a, err := s.ownAd(r, id)
	if err != nil {
		return nil, err
	}
	out := M{}
	if out["days"], err = db.List(r.Context(), s.DB.Sys, "SELECT day,impressions,reach,clicks,spend,leads,messages,purchases FROM ad_insights WHERE ad_campaign_id=$1 ORDER BY day", n); err != nil {
		return nil, err
	}
	for k, f := range map[string]string{"adsets": "id,name,status,effective_status,daily_budget,optimization_goal,destination_type", "ads": "id,name,adset_id,status,effective_status,issues_info,creative{thumbnail_url,title,body},insights.date_preset(last_30d){spend,impressions,clicks,actions}"} {
		list := []json.RawMessage{}
		if e := s.pages(r.Context(), a.Token, ext+"/"+k, url.Values{"fields": {f}, "limit": {"50"}}, func(m json.RawMessage) error { list = append(list, m); return nil }); e != nil {
			out["warning"] = e.Error()
		}
		out[k] = list
	}
	return out, nil
}

func (s *Server) adSummary(r *http.Request, id *Ident) (any, error) {
	out := M{}
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		if out["days"], err = db.List(ctx, tx, "SELECT to_char(d,'YYYY-MM-DD') AS t,coalesce(sum(i.spend),0) AS spend,coalesce(sum(i.leads+i.messages),0) AS results FROM generate_series(current_date-29,current_date,interval '1 day') d LEFT JOIN ad_insights i ON i.day=d::date GROUP BY d ORDER BY d"); err != nil {
			return
		}
		// What the advertising brought in: leads that became customers.
		out["leads"], err = db.One(ctx, tx, "SELECT count(*) AS leads,count(*) FILTER (WHERE status='customer') AS customers,count(*) FILTER (WHERE EXISTS (SELECT 1 FROM calls c WHERE c.contact_id=k.id AND c.connected_at IS NOT NULL)) AS reached,(SELECT max(currency) FROM ad_campaigns) AS currency FROM contacts k WHERE source='leadads' AND created_at>now()-interval '30 days'")
		return
	})
	return out, err
}
