package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/jackc/pgx/v5"
)

// Tools for the team in the inbox, and the answers that go out by themselves.

func chatResources() {
	define(&Resource{Name: "chat_labels", Module: chatMod, Label: "Labels", One: "label", Table: "chat_labels", View: "inbox.view", Edit: "meta.edit", Order: "t.name", Empty: "Labels sort conversations, for example Complaint or Wants a quote.",
		Extra:  "(SELECT count(*) FROM conversations v WHERE t.id=ANY(v.labels) AND v.status='open') AS open_chats",
		Fields: []Field{f("name", "Name", "text").R().L(), f("color", "Colour", "enum").E("blue", "purple", "pink", "orange", "red", "grey").D("blue").R().L()},
		Remove: func(h *hook) error {
			_, err := h.Tx.Exec(h.R.Context(), "UPDATE conversations SET labels=array_remove(labels,$1::int) WHERE $1::int=ANY(labels)", h.Row)
			return err
		}})
	define(&Resource{Name: "saved_replies", Module: chatMod, Label: "Saved replies", One: "saved reply", Table: "saved_replies", View: "inbox.view", Edit: "inbox.reply", Search: []string{"title", "shortcut", "body"}, Order: "t.title", Empty: "Texts that your team sends often. In the inbox, type / to find one.",
		Extra:  "t.used",
		Fields: []Field{f("title", "Title", "text").R().L(), f("shortcut", "Shortcut", "text").L().H("Type / and this word in the inbox, for example price"), f("body", "Text", "long").R().L().H("{{name}} becomes the first name of the customer, {{agent}} your own name.")},
		Before: func(h *hook) error {
			if v, ok := h.Vals["shortcut"].(string); ok {
				h.Vals["shortcut"] = strings.TrimPrefix(strings.TrimSpace(v), "/")
				if !regexp.MustCompile(`^[\pL\pN_-]{0,40}$`).MatchString(h.str("shortcut")) {
					return badField("shortcut", "Use letters, digits, - and _ only.")
				}
			}
			return nil
		}})
	define(&Resource{Name: "media_files", Module: chatMod, Label: "Files", One: "file", Table: "media_files", View: "inbox.view", Edit: "meta.edit", NoCreate: true, Search: []string{"name"}, Order: "t.id DESC", Where: "t.library", Empty: "Pictures and videos for answers, templates and posts.",
		Extra:  "t.token,t.mime,t.size,t.created_at",
		Fields: []Field{f("name", "Name", "text").R().L()},
		Done:   func(h *hook) error { return nil }})
	define(&Resource{Name: "chat_rules", Module: chatMod, Label: "Automatic answers", One: "automatic answer", Table: "chat_rules", View: "meta.edit", Edit: "meta.edit", Search: []string{"name", "answer"}, Order: "t.kind,t.position,t.id", Empty: "Answer greetings, common words and comments by themselves.",
		Extra: "t.runs,t.last_at,t.last_error,(SELECT count(*) FROM chat_rule_runs x WHERE x.rule_id=t.id AND x.at>now()-interval '30 days') AS runs_30d,(SELECT token FROM media_files m WHERE m.id=t.file_id) AS file_token",
		Fields: []Field{f("name", "Name", "text").R().L(), f("kind", "When", "enum").E("keyword", "welcome", "away", "comment").D("keyword").O().L(), f("enabled", "On", "bool").D(true).L(), f("position", "Order", "int").D(0), f("account_ids", "Accounts", "ints").D([]int{}),
			f("words", "Words", "tags").D([]string{}).L(), f("match", "Fits when the message", "enum").E("contains", "exact", "starts").D("contains"), f("schedule_id", "Opening hours", "ref").To("schedules"), f("post_id", "Post", "text"),
			f("answer", "Answer", "long"), f("buttons", "Buttons", "tags").D([]string{}), f("link_text", "Link button", "text"), f("link_url", "Address of the link", "text"), f("file_id", "Picture", "ref").To("media_files"), f("comment_answers", "Public answers", "tags").D([]string{}),
			f("tag", "Add tag", "text"), f("label_id", "Add label", "ref").To("chat_labels"), f("assign_id", "Give to", "ref").To("users"), f("after", "Then", "enum").E("stop", "ai").D("stop")},
		Before: ruleCheck})
}

func ruleCheck(h *hook) error {
	var old struct {
		Kind, Answer, URL, Text string
		Words, Public, Buttons  []string
		Sched                   *int64
	}
	if !h.New {
		if err := h.Tx.QueryRow(h.R.Context(), "SELECT kind,answer,link_url,link_text,words,comment_answers,buttons,schedule_id FROM chat_rules WHERE id=$1", h.Row).Scan(&old.Kind, &old.Answer, &old.URL, &old.Text, &old.Words, &old.Public, &old.Buttons, &old.Sched); err != nil {
			return err
		}
	}
	text := func(k, was string) string {
		if _, ok := h.Vals[k]; ok {
			return strings.TrimSpace(h.str(k))
		}
		return was
	}
	list := func(k string, was []string) []string {
		if v, ok := h.Vals[k].(string); ok {
			was = nil
			json.Unmarshal([]byte(v), &was)
		}
		return was
	}
	kind, answer, link := first(h.str("kind"), old.Kind, "keyword"), text("answer", old.Answer), text("link_url", old.URL)
	words, public, buttons := list("words", old.Words), list("comment_answers", old.Public), list("buttons", old.Buttons)
	if kind == "keyword" && len(words) == 0 {
		return badField("words", "Add at least one word.")
	}
	if _, set := h.Vals["schedule_id"]; kind == "away" && (set && h.Vals["schedule_id"] == nil || !set && old.Sched == nil) {
		return badField("schedule_id", "Choose the opening hours.")
	}
	if answer == "" && (kind != "comment" || len(public) == 0) {
		return badField("answer", "Write the answer.")
	}
	if len([]rune(answer)) > 1000 {
		return badField("answer", "Write at most 1000 characters.")
	}
	if link != "" {
		if u, err := url.Parse(link); err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
			return badField("link_url", "Enter a full address that starts with https://.")
		}
		if text("link_text", old.Text) == "" {
			return badField("link_text", "Write the words on the link button.")
		}
		if len(buttons) > 0 {
			return badField("buttons", "Use either buttons or a link. Meta does not allow both in one message.")
		}
	}
	return buttonsOK(buttons)
}

func buttonsOK(l []string) error {
	if len(l) > 10 {
		return badField("buttons", "Use at most 10 buttons.")
	}
	seen := map[string]bool{}
	for _, b := range l {
		if n := len([]rune(strings.TrimSpace(b))); n == 0 || n > 20 {
			return badField("buttons", "A button has 1 to 20 characters.")
		}
		if k := strings.ToLower(b); seen[k] {
			return badField("buttons", "Each button needs other words.")
		} else {
			seen[k] = true
		}
	}
	return nil
}

func (s *Server) chatRoutes() {
	h := s.handle
	h("POST /api/files", "inbox.reply|meta.edit|ads.edit|outreach.edit", s.fileUpload)
	h("POST /api/inbox/{id}/note", "inbox.reply", s.noteAdd)
	h("POST /api/inbox/{id}/typing", "inbox.reply", s.typingHint)
	h("POST /api/inbox/{id}/react", "inbox.reply", s.react)
	h("GET /api/meta/accounts/{id}/chat", "meta.edit", s.chatSetup)
	h("PUT /api/meta/accounts/{id}/chat", "meta.edit", s.chatSetupSave)
	s.public("GET /m/{token}", s.fileServe)
	s.public("GET /m/{token}/{name}", s.fileServe)
}

// ── files that Meta fetches ──

var fileTypes = map[string]int64{"image/jpeg": 8 << 20, "image/png": 8 << 20, "image/webp": 1 << 20, "video/mp4": 100 << 20, "audio/mpeg": 16 << 20, "audio/ogg": 16 << 20, "audio/mp4": 16 << 20, "audio/aac": 16 << 20, "audio/amr": 16 << 20, "application/pdf": 16 << 20, "text/plain": 16 << 20,
	"application/msword": 16 << 20, "application/vnd.openxmlformats-officedocument.wordprocessingml.document": 16 << 20, "application/vnd.ms-excel": 16 << 20, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet": 16 << 20, "application/vnd.openxmlformats-officedocument.presentationml.presentation": 16 << 20}

type mediaFile struct {
	ID    int64  `json:"id"`
	Token string `json:"token"`
	Name  string `json:"name"`
	Mime  string `json:"mime"`
	Size  int64  `json:"size"`
	URL   string `json:"url"`
}

func (f *mediaFile) kind() string {
	for _, k := range []string{"image", "audio", "video"} {
		if strings.HasPrefix(f.Mime, k+"/") {
			return k
		}
	}
	return "document"
}

func (s *Server) mediaPath(token string) string { return filepath.Join(s.Cfg.MediaDir, token) }

func (s *Server) fileURL(token string) string { return s.Cfg.PublicURL + "/m/" + token }

// takeFile reads the "file" of an upload form and keeps it.
func (s *Server) takeFile(r *http.Request, id *Ident, library bool) (*mediaFile, error) {
	r.Body = http.MaxBytesReader(nil, r.Body, 101<<20)
	f, head, err := r.FormFile("file")
	if err != nil {
		return nil, badField("file", "Choose a file of at most 100 MB.")
	}
	defer r.MultipartForm.RemoveAll()
	defer f.Close()
	start := make([]byte, 512)
	n, _ := io.ReadFull(f, start)
	real := strings.SplitN(http.DetectContentType(start[:n]), ";", 2)[0]
	mime := strings.SplitN(head.Header.Get("Content-Type"), ";", 2)[0]
	if fileTypes[real] > 0 && (strings.HasPrefix(real, "image/") || strings.HasPrefix(real, "video/") || real == "application/pdf") {
		mime = real
	}
	// A page or script must not hide behind another type.
	if max := fileTypes[mime]; max == 0 || strings.HasPrefix(mime, "image/") && mime != real || real == "text/html" {
		return nil, badField("file", "This kind of file cannot be sent. Use JPG, PNG, MP4, PDF, Word, Excel or audio.")
	} else if head.Size > max {
		return nil, badField("file", fmt.Sprintf("This file is too large. Meta allows %d MB.", max>>20))
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	name := strings.Map(func(c rune) rune {
		if c < 32 || strings.ContainsRune(`"\/<>`, c) {
			return '_'
		}
		return c
	}, cutRunes(filepath.Base(head.Filename), 150))
	m := &mediaFile{Name: name, Mime: mime, Size: head.Size}
	if err = os.MkdirAll(s.Cfg.MediaDir, 0o750); err != nil {
		return nil, err
	}
	err = s.DB.Tenant(r.Context(), id.Company, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), "INSERT INTO media_files(company_id,name,mime,size,library,user_id) VALUES($1,$2,$3,$4,$5,$6) RETURNING id,token", id.Company, m.Name, m.Mime, m.Size, library, null(id.User)).Scan(&m.ID, &m.Token); err != nil {
			return err
		}
		out, err := os.OpenFile(s.mediaPath(m.Token), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
		if err != nil {
			return err
		}
		if _, err = io.Copy(out, f); err != nil {
			out.Close()
			os.Remove(out.Name())
			return err
		}
		return out.Close()
	})
	m.URL = s.fileURL(m.Token)
	return m, err
}

func (s *Server) fileUpload(r *http.Request, id *Ident) (any, error) {
	m, err := s.takeFile(r, id, true)
	if err != nil {
		return nil, err
	}
	s.changed("media_files", id.Company)
	return m, nil
}

func (s *Server) fileOf(ctx context.Context, company, id int64) (*mediaFile, error) {
	m := &mediaFile{}
	err := s.DB.Sys.QueryRow(ctx, "SELECT id,token,name,mime,size FROM media_files WHERE id=$1 AND company_id=$2", id, company).Scan(&m.ID, &m.Token, &m.Name, &m.Mime, &m.Size)
	m.URL = s.fileURL(m.Token)
	return m, err
}

func (s *Server) fileServe(w http.ResponseWriter, r *http.Request) error {
	t := r.PathValue("token")
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(t) {
		return notFound()
	}
	var name, mime string
	if err := s.DB.Sys.QueryRow(r.Context(), "SELECT name,mime FROM media_files WHERE token=$1", t).Scan(&name, &mime); err != nil {
		return notFound()
	}
	f, err := os.Open(s.mediaPath(t))
	if err != nil {
		return notFound()
	}
	defer f.Close()
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "public, max-age=86400, immutable")
	if !strings.HasPrefix(mime, "image/") && !strings.HasPrefix(mime, "video/") && !strings.HasPrefix(mime, "audio/") {
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
	}
	http.ServeContent(w, r, "", time.Time{}, f)
	return nil
}

// sweepFiles deletes files on disk whose row is gone.
func (s *Server) sweepFiles(ctx context.Context) {
	l, err := os.ReadDir(s.Cfg.MediaDir)
	if err != nil {
		return
	}
	for _, e := range l {
		var ok bool
		if i, err := e.Info(); err != nil || time.Since(i.ModTime()) < time.Hour || len(e.Name()) != 64 {
			continue
		}
		if db.NotFound(s.DB.Sys.QueryRow(ctx, "SELECT true WHERE EXISTS (SELECT 1 FROM media_files WHERE token=$1) OR EXISTS (SELECT 1 FROM record_files WHERE token=$1) OR EXISTS (SELECT 1 FROM talk_messages WHERE token=$1) OR EXISTS (SELECT 1 FROM papers WHERE token=$1 OR final_token=$1) OR EXISTS (SELECT 1 FROM bin_rows WHERE was ? 'token' AND was->>'token'=$1 OR tab='papers' AND was->>'final_token'=$1)", e.Name()).Scan(&ok)) {
			os.Remove(s.mediaPath(e.Name()))
		}
	}
}

// ── what a message can carry ──

// content is one message with a text and at most one extra: buttons, a link or a file.
type content struct {
	Text    string
	Buttons []string // the customer picks one; up to 10
	Head    string   // the words on the button that opens a WhatsApp list
	Link    [2]string
	File    *mediaFile
	Voice   bool // the file is a voice message
}

func (x content) kind() string {
	if x.File != nil {
		return x.File.kind()
	}
	return "text"
}

// media is what the inbox keeps to show the message again.
func (x content) media() M {
	m := M{}
	if x.File != nil {
		m["file"], m["name"], m["mime"] = x.File.Token, x.File.Name, x.File.Mime
		if x.Voice {
			m["voice"] = true
		}
	}
	if len(x.Buttons) > 0 {
		m["buttons"] = x.Buttons
	}
	if x.Link[1] != "" {
		m["link"] = M{"text": x.Link[0], "url": x.Link[1]}
	}
	return m
}

// build makes the message in the form of the channel. payload marks the buttons, so that we know what was pressed.
func (x content) build(channel, payload string) []M {
	id := func(i int) string { return fmt.Sprintf("%s:%d", first(payload, "b"), i) }
	if channel == "whatsapp" {
		if x.File != nil {
			k, m := x.File.kind(), M{"link": x.File.URL}
			if k == "document" {
				m["filename"] = x.File.Name
			}
			if x.Voice {
				m["voice"] = true
			}
			if k != "audio" && x.Text != "" && len(x.Buttons) == 0 && x.Link[1] == "" {
				m["caption"] = x.Text
				return []M{{"type": k, k: m}}
			}
			rest := x
			rest.File = nil
			if x.Text == "" {
				return []M{{"type": k, k: m}}
			}
			return append([]M{{"type": k, k: m}}, rest.build(channel, payload)...)
		}
		switch {
		case x.Link[1] != "":
			return []M{{"type": "interactive", "interactive": M{"type": "cta_url", "body": M{"text": x.Text}, "action": M{"name": "cta_url", "parameters": M{"display_text": x.Link[0], "url": x.Link[1]}}}}}
		case len(x.Buttons) > 3:
			rows := []M{}
			for i, b := range x.Buttons {
				rows = append(rows, M{"id": id(i), "title": b})
			}
			return []M{{"type": "interactive", "interactive": M{"type": "list", "body": M{"text": x.Text}, "action": M{"button": first(x.Head, "Choose"), "sections": []M{{"title": first(x.Head, "Choose"), "rows": rows}}}}}}
		case len(x.Buttons) > 0:
			l := []M{}
			for i, b := range x.Buttons {
				l = append(l, M{"type": "reply", "reply": M{"id": id(i), "title": b}})
			}
			return []M{{"type": "interactive", "interactive": M{"type": "button", "body": M{"text": x.Text}, "action": M{"buttons": l}}}}
		}
		return []M{{"type": "text", "text": M{"body": x.Text, "preview_url": strings.Contains(x.Text, "https://")}}}
	}
	out := []M{}
	if x.File != nil {
		k := x.File.kind()
		if k == "document" {
			k = "file"
		}
		out = append(out, M{"attachment": M{"type": k, "payload": M{"url": x.File.URL}}})
	}
	switch {
	case x.Text == "":
	case x.Link[1] != "":
		out = append(out, M{"attachment": M{"type": "template", "payload": M{"template_type": "button", "text": x.Text, "buttons": []M{{"type": "web_url", "title": x.Link[0], "url": x.Link[1]}}}}})
	case len(x.Buttons) > 0:
		l := []M{}
		for i, b := range x.Buttons {
			l = append(l, M{"content_type": "text", "title": b, "payload": id(i)})
		}
		out = append(out, M{"text": x.Text, "quick_replies": l})
	default:
		out = append(out, M{"text": x.Text})
	}
	return out
}

// post sends the content and keeps it in the conversation as one message.
func (s *Server) post(ctx context.Context, a *metaAccount, c *conv, x content, payload string, user any) error {
	if t := talking(ctx); t != nil && x.Link[1] == "" && x.File == nil {
		t.tell(x.Text)
	}
	if a.Channel == "phone" { // what cannot be said goes to the chat of the same number
		if talking(ctx) != nil && x.Link[1] == "" && x.File == nil {
			return nil
		}
		var err error
		if a, c, err = s.written(ctx, a.Company, c.peer); err != nil {
			return err
		}
	}
	ext := ""
	for _, m := range x.build(a.Channel, payload) {
		var err error
		if ext, err = s.say(ctx, a, c, m, user != nil); err != nil {
			return err
		}
	}
	return s.addMessage(ctx, a.Company, c.id, "out", x.kind(), x.Text, ext, x.media(), user)
}

// ── team tools ──

func (s *Server) noteAdd(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Text  string  `json:"text"`
		Users []int64 `json:"users"` // who gets a notice
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if in.Text = strings.TrimSpace(in.Text); in.Text == "" || len([]rune(in.Text)) > 4000 || len(in.Users) > 20 {
		return nil, badField("text", "Write a note of at most 4000 characters.")
	}
	var who string
	tell := []int64{}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		if err := tx.QueryRow(ctx, "SELECT coalesce(nullif(v.peer_name,''),k.name,v.peer_id) FROM conversations v LEFT JOIN contacts k ON k.id=v.contact_id WHERE v.id=$1", n).Scan(&who); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO messages(company_id,conversation_id,direction,kind,body,status,user_id) VALUES($1,$2,'note','note',$3,'',$4)", id.Company, n, in.Text, id.User); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "SELECT id FROM users WHERE id=ANY($1) AND status='active' AND id<>$2", in.Users, id.User)
		if err == nil {
			tell, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, u := range tell {
		s.Hub.ToUser(u, "notice", M{"text": id.Name + " mentioned you in the conversation with " + who + ": " + cutRunes(in.Text, 120), "conversation_id": n})
	}
	s.Hub.ToPerm(id.Company, "inbox.view", "inbox", M{"id": n})
	return nil, nil
}

// typingHint shows the customer and the colleagues that someone is writing.
func (s *Server) typingHint(r *http.Request, id *Ident) (any, error) {
	c, a, err := s.loadConv(r, id)
	if err != nil {
		return nil, err
	}
	s.Hub.ToPerm(id.Company, "inbox.view", "inbox.typing", M{"id": c.id, "user_id": id.User, "name": id.Name})
	if _, err := c.window(a.Channel, false); err == nil && c.kind == "dm" && s.limits.ok(fmt.Sprintf("typing:%d", c.id), 1, 15*time.Second) {
		s.typing(r.Context(), a, c)
	}
	return nil, nil
}

func (s *Server) react(r *http.Request, id *Ident) (any, error) {
	c, a, err := s.loadConv(r, id)
	if err != nil {
		return nil, err
	}
	var in struct {
		Message int64  `json:"message_id"`
		Emoji   string `json:"emoji"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if a.Channel != "whatsapp" && a.Channel != "telegram" || c.kind != "dm" {
		return nil, bad("Reactions can be sent on WhatsApp and Telegram only.")
	}
	if len([]rune(in.Emoji)) == 0 || len([]rune(in.Emoji)) > 8 {
		return nil, badField("emoji", "Choose an emoji.")
	}
	var ext string
	if err = s.DB.Sys.QueryRow(r.Context(), "SELECT coalesce(external_id,'') FROM messages WHERE id=$1 AND conversation_id=$2 AND direction='in'", in.Message, c.id).Scan(&ext); err != nil || ext == "" {
		return nil, notFound()
	}
	if a.Channel == "telegram" {
		if err = s.tgReact(r.Context(), a, c, ext, in.Emoji); err != nil {
			return nil, err
		}
	} else if _, err = s.say(r.Context(), a, c, M{"type": "reaction", "reaction": M{"message_id": ext, "emoji": in.Emoji}}, true); err != nil {
		return nil, metaErr(err)
	}
	_, err = s.DB.Sys.Exec(r.Context(), "UPDATE messages SET media=media||jsonb_build_object('reaction',$2::text) WHERE id=$1", in.Message, in.Emoji)
	s.Hub.ToPerm(id.Company, "inbox.view", "inbox", M{"id": c.id})
	return nil, err
}

// assign gives a new conversation to the person with the fewest open ones. People who are signed in come first.
func (s *Server) assign(ctx context.Context, a *metaAccount, conv int64) {
	var mode string
	var users []int64
	if s.DB.Sys.QueryRow(ctx, "SELECT assign_mode,assign_users::bigint[] FROM meta_accounts WHERE id=$1", a.ID).Scan(&mode, &users) != nil || mode == "none" {
		return
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT u.id FROM users u WHERE u.company_id=$1 AND u.status='active' AND u.client_id IS NULL AND u.id=ANY($2) ORDER BY (SELECT count(*) FROM conversations v WHERE v.assignee_id=u.id AND v.status='open'),(SELECT max(v.last_at) FROM conversations v WHERE v.assignee_id=u.id) NULLS FIRST,u.id", a.Company, users)
	if err != nil {
		return
	}
	l, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil || len(l) == 0 {
		return
	}
	who := l[0]
	if i := slices.IndexFunc(l, s.Hub.Online); i >= 0 {
		who = l[i]
	}
	var name string
	if s.DB.Sys.QueryRow(ctx, "UPDATE conversations SET assignee_id=$2 WHERE id=$1 AND assignee_id IS NULL RETURNING coalesce(nullif(peer_name,''),peer_id)", conv, who).Scan(&name) == nil {
		s.Hub.ToUser(who, "notice", M{"text": name + " wrote. The conversation is yours.", "conversation_id": conv})
	}
}

// ── answers that go out by themselves ──

type rule struct {
	ID                        int64
	Kind, Match, Post, Answer string
	Words, Buttons            []string
	LinkText, LinkURL         string
	File, Form                *int64
	Public                    []string
	Tag                       string
	Label, Assign             *int64
	After                     string
	Zone                      *string
	Weekly                    map[string][][2]string
	Holidays                  []string
}

func (s *Server) rules(ctx context.Context, a *metaAccount, kinds ...string) []rule {
	rows, err := s.DB.Sys.Query(ctx, `SELECT r.id,r.kind,r.match,r.post_id,r.answer,r.words,r.buttons,r.link_text,r.link_url,r.file_id,r.form_id,r.comment_answers,r.tag,r.label_id,r.assign_id,r.after,coalesce(nullif(h.timezone,''),(SELECT timezone FROM companies WHERE id=r.company_id)),coalesce(h.weekly,'{}'),coalesce(special_days(h),'[]')
		FROM chat_rules r LEFT JOIN schedules h ON h.id=r.schedule_id WHERE r.company_id=$1 AND r.enabled AND (cardinality(r.account_ids)=0 OR $2::int=ANY(r.account_ids)) AND r.kind=ANY($3) ORDER BY r.position,r.id`, a.Company, a.ID, kinds)
	if err != nil {
		slog.Error("automatic answers", "err", err)
		return nil
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[rule])
	if err != nil {
		slog.Error("automatic answers", "err", err)
	}
	return l
}

var notWord = regexp.MustCompile(`[^\pL\pN\pM]+`)

func plainText(s string) string {
	return strings.TrimSpace(notWord.ReplaceAllString(strings.ToLower(s), " "))
}

// fits says whether one of the words of the rule is in the text. Words count as whole words.
func (r *rule) fits(text string) bool {
	t := plainText(text)
	for _, w := range r.Words {
		if w = plainText(w); w == "" {
			continue
		}
		switch r.Match {
		case "exact":
			if t == w {
				return true
			}
		case "starts":
			if strings.HasPrefix(t+" ", w+" ") {
				return true
			}
		default:
			if strings.Contains(" "+t+" ", " "+w+" ") {
				return true
			}
		}
	}
	return false
}

func (s *Server) content(ctx context.Context, company int64, r *rule, name string) content {
	x := content{Text: fillName(r.Answer, name), Buttons: r.Buttons, Link: [2]string{r.LinkText, r.LinkURL}}
	if r.File != nil {
		if f, err := s.fileOf(ctx, company, *r.File); err == nil {
			x.File = f
		}
	}
	return x
}

func fillName(text, name string) string {
	return flow.Fill(text, map[string]string{"name": first(strings.SplitN(strings.TrimSpace(name), " ", 2)[0], "there"), "full_name": name})
}

// ran keeps what a rule did.
func (s *Server) ran(ctx context.Context, a *metaAccount, r *rule, conv int64, post string, err error) {
	msg := ""
	if err != nil {
		msg = cutRunes(err.Error(), 300)
		slog.Warn("automatic answer", "rule", r.ID, "err", err)
	} else {
		s.DB.Sys.Exec(ctx, "INSERT INTO chat_rule_runs(company_id,rule_id,conversation_id,post_id) VALUES($1,$2,$3,$4)", a.Company, r.ID, conv, post)
	}
	s.DB.Sys.Exec(ctx, "UPDATE chat_rules SET runs=runs+CASE WHEN $2='' THEN 1 ELSE 0 END,last_at=now(),last_error=$2 WHERE id=$1", r.ID, msg)
	if r.Tag != "" {
		s.DB.Sys.Exec(ctx, "UPDATE contacts SET tags=array_append(tags,$2) WHERE id=(SELECT contact_id FROM conversations WHERE id=$1) AND NOT $2=ANY(tags)", conv, r.Tag)
	}
	if r.Label != nil {
		s.DB.Sys.Exec(ctx, "UPDATE conversations SET labels=array_append(labels,$2::int) WHERE id=$1 AND NOT $2::int=ANY(labels)", conv, *r.Label)
	}
	if r.Assign != nil {
		s.DB.Sys.Exec(ctx, "UPDATE conversations SET assignee_id=$2 WHERE id=$1 AND assignee_id IS NULL", conv, *r.Assign)
	}
}

type chatMenu struct {
	Greeting string `json:"greeting"`
	Starters []struct {
		Q string `json:"q"`
		A string `json:"a"`
	} `json:"starters"`
	Items []struct {
		Title string `json:"title"`
		URL   string `json:"url"`
		A     string `json:"a"`
	} `json:"items"`
}

// autoReply answers a direct message without a person or the AI. done means that nobody else has to answer now.
func (s *Server) autoReply(ctx context.Context, a *metaAccount, conv int64, text, payload string, isNew bool) (done bool) {
	c, err := s.convByID(ctx, conv)
	if err != nil {
		return false
	}
	var person bool // a colleague is in the conversation
	var raw chatMenu
	if s.DB.Sys.QueryRow(ctx, "SELECT v.ai_state IN ('off','handed') OR v.assignee_id IS NOT NULL AND EXISTS (SELECT 1 FROM messages m WHERE m.conversation_id=v.id AND m.direction='out' AND m.user_id IS NOT NULL AND m.created_at>now()-interval '12 hours'),a.menu FROM conversations v JOIN meta_accounts a ON a.id=v.account_id WHERE v.id=$1", conv).Scan(&person, &raw) != nil {
		return false
	}
	if m := regexp.MustCompile(`^rate:([1-5])$`).FindStringSubmatch(payload); m != nil {
		var thanks string
		s.DB.Sys.QueryRow(ctx, "UPDATE conversations v SET rating=$2,rated_at=now(),status='closed',unread=0 FROM meta_accounts a WHERE a.id=v.account_id AND v.id=$1 RETURNING a.rating_thanks", conv, atoi(m[1])).Scan(&thanks)
		if thanks != "" {
			s.post(ctx, a, c, content{Text: thanks}, "", nil)
		}
		s.Emit(a.Company, "conversation.rated", M{"conversation_id": conv, "contact_id": c.contact, "channel": a.Channel, "rating": atoi(m[1])})
		return true
	}
	if s.stopWord(ctx, a, c, text) {
		return true
	}
	if payload == "/start" && !person && s.chatFlow(ctx, a, c, text, true, false) {
		s.appOffers(ctx, a, c, true)
		return true
	}
	if payload == "/start" {
		s.appOffers(ctx, a, c, true) // whoever starts the bot again wants to hear from us
		l := []string{}
		for _, x := range raw.Starters {
			l = append(l, x.Q)
		}
		if s.tgStarted(ctx, a, c, l) {
			return true
		}
	}
	// Menus and conversation starters.
	answer := ""
	for i, x := range raw.Starters {
		if payload == fmt.Sprintf("start:%d", i) || payload == "" && plainText(text) != "" && plainText(text) == plainText(x.Q) {
			answer = x.A
		}
	}
	for i, x := range raw.Items {
		if payload == fmt.Sprintf("menu:%d", i) || (a.Channel == "whatsapp" || a.Channel == "telegram") && strings.EqualFold(strings.TrimSpace(text), "/"+command(x.Title)) {
			answer = first(x.A, x.URL)
		}
	}
	if answer != "" {
		if err := s.post(ctx, a, c, content{Text: fillName(answer, c.name)}, "", nil); err != nil {
			slog.Warn("chat menu", "err", err)
			return false
		}
		return true
	}
	if !person && !strings.HasPrefix(payload, "rule:") && s.chatFlow(ctx, a, c, text, isNew, true) {
		return true
	}
	for _, r := range s.rules(ctx, a, "keyword") {
		if !r.fits(text) {
			continue
		}
		var err error
		if r.Form != nil && a.Channel == "whatsapp" {
			err = s.sendForm(ctx, a, c, *r.Form, fillName(r.Answer, c.name), nil)
		} else {
			err = s.post(ctx, a, c, s.content(ctx, a.Company, &r, c.name), fmt.Sprintf("rule:%d", r.ID), nil)
		}
		s.ran(ctx, a, &r, conv, "", err)
		if err == nil {
			return r.After != "ai"
		}
		return false
	}
	if person || strings.HasPrefix(payload, "rule:") {
		return false
	}
	if s.chatFlow(ctx, a, c, text, isNew, false) {
		return true
	}
	ai := s.agentFor(ctx, a.Company, a.ID)
	answers := ai != nil && ai.Mode == "answer"
	for _, r := range s.rules(ctx, a, "welcome", "away") {
		switch {
		case answers: // the AI greets and works at night by itself
			continue
		case r.Kind == "welcome" && !isNew:
			continue
		case r.Kind == "away":
			var ok bool
			if r.Zone == nil || pbx.IsOpen(time.Now(), *r.Zone, r.Weekly, r.Holidays) {
				continue
			}
			if s.DB.Sys.QueryRow(ctx, "UPDATE conversations SET away_at=now() WHERE id=$1 AND (away_at IS NULL OR away_at<now()-interval '12 hours') RETURNING true", conv).Scan(&ok); !ok {
				continue
			}
		}
		s.ran(ctx, a, &r, conv, "", s.post(ctx, a, c, s.content(ctx, a.Company, &r, c.name), fmt.Sprintf("rule:%d", r.ID), nil))
	}
	return false
}

// autoComment answers a comment in public, and writes to the person once for each post.
func (s *Server) autoComment(ctx context.Context, a *metaAccount, conv int64, text, comment, post string) {
	c, err := s.convByID(ctx, conv)
	if err != nil {
		return
	}
	for _, r := range s.rules(ctx, a, "comment") {
		if r.Post != "" && r.Post != post && !strings.HasSuffix(post, "_"+r.Post) || len(r.Words) > 0 && !r.fits(text) {
			continue
		}
		var seen bool
		s.DB.Sys.QueryRow(ctx, "SELECT exists(SELECT 1 FROM chat_rule_runs WHERE rule_id=$1 AND conversation_id=$2 AND post_id=$3)", r.ID, conv, post).Scan(&seen)
		if seen {
			return
		}
		var out sent
		if len(r.Public) > 0 { // other words each time, so it does not look like a machine
			t := fillName(r.Public[rand.IntN(len(r.Public))], c.name)
			if err = s.g(ctx, a.Token, "POST", comment+map[string]string{"facebook": "/comments", "instagram": "/replies"}[a.Channel], nil, M{"message": t}, &out); err == nil {
				err = s.addMessage(ctx, a.Company, conv, "out", "comment", t, out.id(), M{}, nil)
			}
		}
		if x := s.content(ctx, a.Company, &r, c.name); err == nil && x.Text != "" {
			// Meta takes one message for a comment, so a picture has to wait for the answer.
			x.File = nil
			m := x.build(a.Channel, fmt.Sprintf("rule:%d", r.ID))[0]
			out = sent{}
			if err = s.g(ctx, a.Token, "POST", "me/messages", nil, M{"recipient": M{"comment_id": comment}, "message": m}, &out); err == nil {
				err = s.addMessage(ctx, a.Company, conv, "out", "private_reply", x.Text, out.id(), x.media(), nil)
			}
		}
		s.DB.Sys.Exec(ctx, "UPDATE messages SET reply_to=(SELECT id FROM messages WHERE company_id=$1 AND external_id=$2) WHERE conversation_id=$3 AND direction='out' AND reply_to IS NULL AND created_at>now()-interval '1 minute'", a.Company, comment, conv)
		s.ran(ctx, a, &r, conv, post, err)
		return
	}
}

// ── one account: who gets chats, rating, menus ──

func (s *Server) chatSetup(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var out json.RawMessage
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out, err = db.One(r.Context(), tx, "SELECT id,name,channel,assign_mode,assign_users,rating_on,rating_text,rating_thanks,menu,hear_all FROM meta_accounts WHERE id=$1 AND channel<>'ads'", n)
		return
	})
	return out, err
}

func command(title string) string {
	return strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(title), "_"), "_")
}

func (s *Server) chatSetupSave(r *http.Request, id *Ident) (any, error) {
	a, err := s.ownAccount(r, id, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Mode   string   `json:"assign_mode"`
		Users  []int    `json:"assign_users"`
		Rating bool     `json:"rating_on"`
		Ask    string   `json:"rating_text"`
		Thanks string   `json:"rating_thanks"`
		Menu   chatMenu `json:"menu"`
		Hear   *bool    `json:"hear_all"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if in.Mode != "none" && in.Mode != "least" {
		return nil, badField("assign_mode", "Choose who gets new conversations.")
	}
	if in.Mode == "least" && len(in.Users) == 0 {
		return nil, badField("assign_users", "Choose at least one person.")
	}
	if in.Rating && (strings.TrimSpace(in.Ask) == "" || len([]rune(in.Ask)) > 600) {
		return nil, badField("rating_text", "Write the question.")
	}
	m := in.Menu
	max := 4
	if len(m.Starters) > max || len(m.Items) > 5 {
		return nil, badField("menu", "Meta allows 4 questions and 5 menu entries.")
	}
	for _, x := range m.Starters {
		if n := len([]rune(strings.TrimSpace(x.Q))); n == 0 || n > 80 {
			return nil, badField("menu", "Each question has 1 to 80 characters.")
		}
	}
	for _, x := range m.Items {
		if n := len([]rune(strings.TrimSpace(x.Title))); n == 0 || n > 30 || command(x.Title) == "" && (a.Channel == "whatsapp" || a.Channel == "telegram") {
			return nil, badField("menu", "Each menu entry has 1 to 30 characters, with Latin letters on WhatsApp and Telegram.")
		}
		if x.URL != "" && !strings.HasPrefix(x.URL, "https://") {
			return nil, badField("menu", "Addresses in the menu start with https://.")
		}
		if x.URL == "" && x.A == "" {
			return nil, badField("menu", "Each menu entry needs an answer or an address.")
		}
	}
	ctx := r.Context()
	mj, _ := json.Marshal(m)
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "UPDATE meta_accounts SET assign_mode=$2,assign_users=$3,rating_on=$4,rating_text=$5,rating_thanks=$6,menu=$7,hear_all=coalesce($8,hear_all) WHERE id=$1", a.ID, in.Mode, in.Users, in.Rating, in.Ask, in.Thanks, mj, in.Hear)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "chat_setup", a.ID, nil)
	return nil, metaErr(s.pushMenu(ctx, a, m))
}

// pushMenu puts the menus into the chat window at Meta.
func (s *Server) pushMenu(ctx context.Context, a *metaAccount, m chatMenu) error {
	if a.Channel == "telegram" {
		return s.tgLook(ctx, a)
	}
	if a.Channel == "web" || a.Channel == "sms" || chatApp(a.Channel) { // nothing to tell anybody
		s.webCache.Clear()
		return nil
	}
	if a.Channel == "whatsapp" {
		p, c := []string{}, []M{}
		for _, x := range m.Starters {
			p = append(p, x.Q)
		}
		for _, x := range m.Items {
			c = append(c, M{"command_name": command(x.Title), "command_description": x.Title})
		}
		return s.g(ctx, a.Token, "POST", a.External+"/conversational_automation", nil, M{"prompts": p, "commands": c}, nil)
	}
	set, drop := M{}, []string{}
	ice, items := []M{}, []M{}
	for i, x := range m.Starters {
		ice = append(ice, M{"question": x.Q, "payload": fmt.Sprintf("start:%d", i)})
	}
	for i, x := range m.Items {
		if x.URL != "" {
			items = append(items, M{"type": "web_url", "title": x.Title, "url": x.URL})
		} else {
			items = append(items, M{"type": "postback", "title": x.Title, "payload": fmt.Sprintf("menu:%d", i)})
		}
	}
	if len(ice) > 0 {
		set["ice_breakers"] = []M{{"locale": "default", "call_to_actions": ice}}
	} else {
		drop = append(drop, "ice_breakers")
	}
	if len(items) > 0 {
		set["persistent_menu"] = []M{{"locale": "default", "composer_input_disabled": false, "call_to_actions": items}}
	} else {
		drop = append(drop, "persistent_menu")
	}
	if a.Channel == "facebook" {
		set["get_started"] = M{"payload": "get_started"} // Messenger wants it before a menu
		if m.Greeting != "" {
			set["greeting"] = []M{{"locale": "default", "text": cutRunes(m.Greeting, 160)}}
		}
	}
	q := url.Values{"platform": {map[string]string{"facebook": "messenger", "instagram": "instagram"}[a.Channel]}}
	if len(drop) > 0 {
		if err := s.g(ctx, a.Token, "DELETE", "me/messenger_profile", q, M{"fields": drop}, nil); err != nil {
			return err
		}
	}
	if len(set) == 0 {
		return nil
	}
	return s.g(ctx, a.Token, "POST", "me/messenger_profile", q, set, nil)
}

// askRating sends the question about our help after a person closed the conversation.
func (s *Server) askRating(ctx context.Context, conv int64) {
	c, err := s.convByID(ctx, conv)
	if err != nil || c.kind != "dm" {
		return
	}
	var on, person bool
	var ask string
	if s.DB.Sys.QueryRow(ctx, "SELECT a.rating_on,a.rating_text,EXISTS (SELECT 1 FROM messages m WHERE m.conversation_id=v.id AND m.direction='out' AND (m.user_id IS NOT NULL OR m.ai) AND m.created_at>now()-interval '24 hours') FROM conversations v JOIN meta_accounts a ON a.id=v.account_id WHERE v.id=$1 AND (v.rated_at IS NULL OR v.rated_at<now()-interval '7 days')", conv).Scan(&on, &ask, &person) != nil || !on || !person {
		return
	}
	a, err := s.account(ctx, "a.id=$1 AND a.enabled", c.account)
	if err != nil {
		return
	}
	if _, err = c.window(a.Channel, false); err != nil {
		return
	}
	x := content{Text: ask, Buttons: []string{"Very good", "Okay", "Not good"}}
	ext := ""
	for _, m := range x.rating(a.Channel) {
		if ext, err = s.say(ctx, a, c, m, false); err != nil {
			slog.Warn("rating", "err", err)
			return
		}
	}
	if err = s.addMessage(ctx, a.Company, c.id, "out", "text", x.Text, ext, x.media(), nil); err != nil {
		slog.Warn("rating", "err", err)
	}
}

// rating is the content with payloads that carry the points.
func (x content) rating(channel string) []M {
	l := x.build(channel, "rate")
	for _, m := range l {
		b, _ := json.Marshal(m)
		t := strings.NewReplacer(`"rate:0"`, `"rate:5"`, `"rate:1"`, `"rate:3"`, `"rate:2"`, `"rate:1"`).Replace(string(b))
		clear(m)
		json.Unmarshal([]byte(t), &m)
	}
	return l
}
