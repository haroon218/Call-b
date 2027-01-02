package api

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/safe"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// Telegram: a bot of the company is one more way into the Inbox. Telegram calls our address for every message. Where it cannot
// reach us, for example on a server without HTTPS, we ask for new messages instead.

var tgToken = regexp.MustCompile(`^[0-9]{5,20}:[A-Za-z0-9_-]{20,80}$`)

var tgUpdates = []string{"message", "edited_message", "callback_query", "my_chat_member", "business_connection", "business_message", "edited_business_message"}

type tgErr struct {
	Code  int
	Text  string
	After int // seconds to wait
}

func (e *tgErr) Error() string { return e.Text }

// say puts an answer of Telegram into words that help.
func (e *tgErr) say() error {
	t := strings.ToLower(e.Text)
	switch {
	case e.Code == 401 || e.Code == 404:
		return &Err{502, "telegram", "Telegram does not know this bot any more. Get a new token from BotFather and save it.", "token"}
	case strings.Contains(t, "blocked by the user") || strings.Contains(t, "user is deactivated"):
		return &Err{409, "stopped", "This person stopped your bot in Telegram. You can write again once they start it.", ""}
	case strings.Contains(t, "chat not found"):
		return &Err{409, "stopped", "This person never started your bot, so Telegram does not deliver the message.", ""}
	case e.Code == 429:
		return &Err{429, "slow_down", fmt.Sprintf("Telegram wants us to wait %d seconds.", max(1, e.After)), ""}
	case e.Code == 0:
		return &Err{502, "telegram", "Telegram could not be reached. Try again in a moment.", ""}
	}
	return &Err{502, "telegram", "Telegram said: " + cutRunes(strings.TrimPrefix(e.Text, "Bad Request: "), 200), ""}
}

type tgFile struct {
	field, name, mime, path string
}

// tg asks the Bot API. The token is part of the address, so an error never carries the address on.
func (s *Server) tg(ctx context.Context, token, method string, in M, out any, files ...tgFile) error {
	var b io.Reader
	typ := "application/json"
	if len(files) == 0 {
		j, err := json.Marshal(in)
		if err != nil {
			return err
		}
		b = bytes.NewReader(j)
	} else {
		r, w := io.Pipe()
		m := multipart.NewWriter(w)
		b, typ = r, m.FormDataContentType()
		go func() {
			defer safe.Catch()
			err := func() error {
				for k, v := range in {
					t, ok := v.(string)
					if !ok {
						j, err := json.Marshal(v)
						if err != nil {
							return err
						}
						t = string(j)
					}
					if err := m.WriteField(k, t); err != nil {
						return err
					}
				}
				for _, f := range files {
					o, err := os.Open(f.path)
					if err != nil {
						return err
					}
					p, err := m.CreateFormFile(f.field, f.name)
					if err == nil {
						_, err = io.Copy(p, o)
					}
					if o.Close(); err != nil {
						return err
					}
				}
				return m.Close()
			}()
			w.CloseWithError(err)
		}()
		defer r.Close()
	}
	r, err := http.NewRequestWithContext(ctx, "POST", s.Cfg.TelegramURL+"/bot"+token+"/"+method, b)
	if err != nil {
		return &tgErr{Text: "the request could not be made"}
	}
	r.Header.Set("Content-Type", typ)
	res, err := s.graph.Do(r)
	if err != nil {
		return &tgErr{Text: "Telegram could not be reached"}
	}
	defer res.Body.Close()
	var a struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Code   int             `json:"error_code"`
		Text   string          `json:"description"`
		More   struct {
			After int `json:"retry_after"`
		} `json:"parameters"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 10<<20)).Decode(&a) != nil {
		return &tgErr{Code: res.StatusCode, Text: "answered " + res.Status}
	}
	if !a.OK {
		return &tgErr{Code: cmp.Or(a.Code, res.StatusCode), Text: first(a.Text, "Telegram refused this"), After: a.More.After}
	}
	if out != nil {
		return json.Unmarshal(a.Result, out)
	}
	return nil
}

// ── sending ──

// tgButton is what a button sends back. Telegram takes at most 64 bytes, so a longer meaning is looked up again when somebody presses it.
func tgButton(payload string, i int) string {
	if len(payload) <= 64 && payload != "" && payload[0] != '#' {
		return payload
	}
	return fmt.Sprintf("#%d", i)
}

var ourFile = regexp.MustCompile(`/m/([0-9a-f]{64})(?:/|$)`)

// tgSay sends one message in the form that we use for every chat of our own.
func (s *Server) tgSay(ctx context.Context, a *metaAccount, c *conv, m M) (string, error) {
	to := M{}
	if p, ok := strings.CutPrefix(c.peer, "biz-"); ok {
		var link string
		s.DB.Sys.QueryRow(ctx, "SELECT business_id FROM chat_app_people WHERE conversation_id=$1", c.id).Scan(&link)
		if link == "" {
			return "", conflict("Your Telegram account is not connected to the bot any more.")
		}
		to["chat_id"], to["business_connection_id"] = p, link
	} else {
		to["chat_id"] = c.peer
	}
	b, _ := json.Marshal(m)
	var x M
	json.Unmarshal(b, &x)
	type step struct {
		method string
		in     M
		files  []tgFile
	}
	var steps []step
	add := func(method string, in M, files ...tgFile) {
		for k, v := range to {
			in[k] = v
		}
		steps = append(steps, step{method, in, files})
	}
	rows := func(l []M) []any { // the buttons of a card
		out := []any{}
		for i, b := range l {
			if u := txt(b["url"]); httpAddr.MatchString(u) {
				out = append(out, []M{{"text": txt(b["title"]), "url": u}})
			} else if p := txt(b["payload"]); p != "" {
				out = append(out, []M{{"text": txt(b["title"]), "callback_data": tgButton(p, i)}})
			}
		}
		return out
	}
	text := func(t string, keys []any) {
		for i, l := 0, split(t, 4000); i < len(l); i++ {
			in := M{"text": l[i]}
			if i == len(l)-1 && len(keys) > 0 {
				in["reply_markup"] = M{"inline_keyboard": keys}
			}
			if r := txt(x["reply_to"]); r != "" && i == 0 {
				in["reply_parameters"] = M{"message_id": atoi(r), "allow_sending_without_reply": true}
			}
			add("sendMessage", in)
		}
	}
	if k, ok := x["reply_markup"].(map[string]any); ok { // the button that shares the phone number
		add("sendMessage", M{"text": txt(x["text"]), "reply_markup": k})
	} else if at, ok := x["attachment"].(map[string]any); ok {
		p, _ := at["payload"].(map[string]any)
		switch txt(at["type"]) {
		case "template":
			if l := objs(p["elements"]); len(l) > 0 {
				for _, e := range l[:min(len(l), 10)] {
					t, keys := strings.TrimSpace(txt(e["title"])+"\n"+txt(e["subtitle"])), rows(objs(e["buttons"]))
					if u := txt(e["image_url"]); u != "" {
						in := M{"caption": cutRunes(t, 1000)}
						if len(keys) > 0 {
							in["reply_markup"] = M{"inline_keyboard": keys}
						}
						f, v := s.tgPart(ctx, a.Company, "photo", u)
						if in["photo"] = v; f != nil {
							add("sendPhoto", in, *f)
						} else {
							add("sendPhoto", in)
						}
						continue
					}
					text(t, keys)
				}
			} else {
				text(txt(p["text"]), rows(objs(p["buttons"])))
			}
		default:
			kind := txt(at["type"])
			method, field := "sendDocument", "document"
			f, v := s.tgPart(ctx, a.Company, "document", txt(p["url"]))
			var size int64
			if f != nil {
				if i, err := os.Stat(f.path); err == nil {
					size = i.Size()
				}
			}
			switch {
			case size > 50<<20:
				return "", badField("file", "Telegram takes files of up to 50 MB from a bot.")
			case kind == "image" && size <= 10<<20 && (f == nil || f.mime != "image/gif"):
				method, field = "sendPhoto", "photo"
			case kind == "video":
				method, field = "sendVideo", "video"
			case kind == "audio" && f != nil && strings.Contains(f.mime, "ogg"):
				method, field = "sendVoice", "voice"
			case kind == "audio":
				method, field = "sendAudio", "audio"
			}
			if f != nil {
				f.field, v = field, "attach://"+field
				add(method, M{field: v}, *f)
			} else {
				add(method, M{field: v})
			}
		}
	} else {
		keys := []any{}
		for i, q := range objs(x["quick_replies"]) {
			keys = append(keys, []M{{"text": txt(q["title"]), "callback_data": tgButton(txt(q["payload"]), i)}})
		}
		text(txt(x["text"]), keys)
	}
	var out struct {
		ID int64 `json:"message_id"`
	}
	for _, st := range steps {
		err := s.tg(ctx, a.Token, st.method, st.in, &out, st.files...)
		var e *tgErr
		if errors.As(err, &e) && e.Code == 429 && e.After > 0 && e.After <= 5 { // a short break, then once more
			time.Sleep(time.Duration(e.After) * time.Second)
			err = s.tg(ctx, a.Token, st.method, st.in, &out, st.files...)
		}
		if err != nil {
			return "", s.tgFailed(ctx, a, c, err)
		}
	}
	ext := tgExt(a.ID, c.peer, out.ID)
	return ext, s.keepSent(ctx, a, ext, m)
}

func tgExt(account int64, peer string, n int64) string {
	return fmt.Sprintf("tg-%d-%s-%d", account, peer, n)
}

// tgPart gives one of our own files as an upload, and the address of any other.
func (s *Server) tgPart(ctx context.Context, company int64, field, u string) (*tgFile, string) {
	m := ourFile.FindStringSubmatch(u)
	if m == nil {
		return nil, u
	}
	f := &tgFile{field: field, path: s.mediaPath(m[1])}
	if s.DB.Sys.QueryRow(ctx, "SELECT name,mime FROM media_files WHERE token=$1 AND company_id=$2", m[1], company).Scan(&f.name, &f.mime) != nil {
		return nil, u
	}
	if f.name = strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`"\/`, r) {
			return '_'
		}
		return r
	}, f.name); f.name == "" {
		f.name = "file"
	}
	return f, "attach://" + field
}

// tgFailed notes that somebody stopped the bot, or that the bot itself is gone.
func (s *Server) tgFailed(ctx context.Context, a *metaAccount, c *conv, err error) error {
	var e *tgErr
	if !errors.As(err, &e) {
		return err
	}
	said := e.say().(*Err)
	if said.Code == "stopped" && c != nil {
		s.DB.Sys.Exec(ctx, "UPDATE chat_app_people SET gone_at=coalesce(gone_at,now()) WHERE conversation_id=$1", c.id)
	}
	if e.Code == 401 {
		s.appState(ctx, a.ID, said.Message)
	}
	return said
}

// ── receiving ──

type tgUser struct {
	ID       int64  `json:"id"`
	Bot      bool   `json:"is_bot"`
	First    string `json:"first_name"`
	Last     string `json:"last_name"`
	Username string `json:"username"`
	Lang     string `json:"language_code"`
}

func (u *tgUser) name() string { return first(strings.TrimSpace(u.First+" "+u.Last), u.Username) }

type tgDoc struct {
	ID   string `json:"file_id"`
	Name string `json:"file_name"`
	Mime string `json:"mime_type"`
	Size int64  `json:"file_size"`
}

type tgMessage struct {
	ID   int64 `json:"message_id"`
	Chat struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
	From      *tgUser `json:"from"`
	SenderBot *tgUser `json:"sender_business_bot"`
	Business  string  `json:"business_connection_id"`
	Text      string  `json:"text"`
	Caption   string  `json:"caption"`
	Photo     []tgDoc `json:"photo"`
	Document  *tgDoc  `json:"document"`
	Voice     *tgDoc  `json:"voice"`
	Audio     *tgDoc  `json:"audio"`
	Video     *tgDoc  `json:"video"`
	Note      *tgDoc  `json:"video_note"`
	Sticker   *struct {
		ID       string `json:"file_id"`
		Emoji    string `json:"emoji"`
		Animated bool   `json:"is_animated"`
		Video    bool   `json:"is_video"`
	} `json:"sticker"`
	Location *struct {
		Lat float64 `json:"latitude"`
		Lng float64 `json:"longitude"`
	} `json:"location"`
	Venue *struct {
		Title   string `json:"title"`
		Address string `json:"address"`
	} `json:"venue"`
	Contact *struct {
		Phone string `json:"phone_number"`
		First string `json:"first_name"`
		Last  string `json:"last_name"`
		User  int64  `json:"user_id"`
	} `json:"contact"`
	Poll    *struct{ Question string } `json:"poll"`
	ReplyTo *struct {
		ID int64 `json:"message_id"`
	} `json:"reply_to_message"`
}

type tgUpdate struct {
	ID       int64      `json:"update_id"`
	Message  *tgMessage `json:"message"`
	Edited   *tgMessage `json:"edited_message"`
	Biz      *tgMessage `json:"business_message"`
	BizEdit  *tgMessage `json:"edited_business_message"`
	Callback *struct {
		ID      string     `json:"id"`
		From    tgUser     `json:"from"`
		Data    string     `json:"data"`
		Message *tgMessage `json:"message"`
	} `json:"callback_query"`
	Member *struct {
		Chat struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		} `json:"chat"`
		New struct {
			Status string `json:"status"`
		} `json:"new_chat_member"`
	} `json:"my_chat_member"`
	Link *struct {
		ID      string `json:"id"`
		User    tgUser `json:"user"`
		Enabled bool   `json:"is_enabled"`
	} `json:"business_connection"`
}

func (s *Server) tgHook(w http.ResponseWriter, r *http.Request) error {
	a, err := s.account(r.Context(), "a.public_id=$1 AND a.channel='telegram'", r.PathValue("public"))
	if err != nil {
		return notFound()
	}
	if a.Secret == "" || !secure.Equal(r.Header.Get("X-Telegram-Bot-Api-Secret-Token"), a.Secret) {
		return &Err{401, "bad_signature", "The secret does not match.", ""}
	}
	var u tgUpdate
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 5<<20)).Decode(&u) != nil {
		return bad("The request is not valid JSON.")
	}
	ctx, stop := context.WithTimeout(context.WithoutCancel(r.Context()), 50*time.Second)
	defer stop()
	if a.Enabled {
		if err = s.tgHandle(ctx, a, &u); err != nil {
			slog.Error("Telegram update", "account", a.ID, "err", err)
			return err // Telegram sends it again. What we stored is skipped then.
		}
	}
	writeJSON(w, 200, M{"ok": true})
	return nil
}

func (s *Server) tgHandle(ctx context.Context, a *metaAccount, u *tgUpdate) error {
	s.DB.Sys.Exec(ctx, "UPDATE chat_apps SET seen_at=now() WHERE account_id=$1", a.ID)
	switch {
	case u.Member != nil:
		if u.Member.Chat.Type == "private" {
			gone := u.Member.New.Status == "kicked"
			var conv int64
			if s.DB.Sys.QueryRow(ctx, "UPDATE chat_app_people p SET gone_at=CASE WHEN $3 THEN coalesce(p.gone_at,now()) END FROM conversations v WHERE v.id=p.conversation_id AND v.account_id=$1 AND v.kind='dm' AND v.peer_id=$2 RETURNING v.id", a.ID, itoa(u.Member.Chat.ID), gone).Scan(&conv) == nil {
				s.Hub.ToPerm(a.Company, "inbox.view", "inbox", M{"id": conv})
			}
		}
	case u.Link != nil:
		if u.Link.Enabled {
			s.DB.Sys.Exec(ctx, "UPDATE chat_apps SET business=true WHERE account_id=$1", a.ID)
			return nil
		}
		s.DB.Sys.Exec(ctx, "UPDATE chat_app_people p SET business_id='' FROM conversations v WHERE v.id=p.conversation_id AND v.account_id=$1 AND p.business_id=$2", a.ID, u.Link.ID)
	case u.Callback != nil:
		q := u.Callback
		s.tg(ctx, a.Token, "answerCallbackQuery", M{"callback_query_id": q.ID}, nil)
		if q.Message == nil || q.Message.Chat.Type != "private" && q.Message.Chat.Type != "" {
			return nil
		}
		m := q.Message
		peer := tgPeer(m)
		payload, title := q.Data, ""
		var wire M
		s.DB.Sys.QueryRow(ctx, "SELECT wire FROM chat_sent WHERE company_id=$1 AND external_id=$2", a.Company, tgExt(a.ID, peer, m.ID)).Scan(&wire)
		i := 0
		seek := func(l []M) {
			for _, b := range l {
				if p := txt(b["payload"]); p != "" && tgButton(p, i) == q.Data {
					payload, title = p, txt(b["title"])
				}
				i++
			}
		}
		seek(objs(wire["quick_replies"]))
		if at, ok := wire["attachment"].(map[string]any); ok && title == "" {
			p, _ := at["payload"].(map[string]any)
			i = 0
			seek(objs(p["buttons"]))
			for _, e := range objs(p["elements"]) {
				i = 0
				seek(objs(e["buttons"]))
			}
		}
		if title == "" {
			if title = payload; strings.HasPrefix(payload, "#") {
				return nil // the message with this button is gone
			}
		}
		if conv, err := s.talk(ctx, a, "dm", peer, q.From.name()); err == nil {
			s.appCame(ctx, conv, "replied_at")
		}
		return s.receive(ctx, a, "dm", peer, q.From.name(), "in", "button", title, "tgcb-"+itoa(a.ID)+"-"+q.ID, M{"payload": payload}, nil)
	case u.Edited != nil || u.BizEdit != nil:
		m := u.Edited
		if m == nil {
			m = u.BizEdit
		}
		if t := first(m.Text, m.Caption); t != "" {
			var conv int64
			if s.DB.Sys.QueryRow(ctx, "UPDATE messages SET text=$3,media=media||'{\"edited\":true}' WHERE company_id=$1 AND external_id=$2 RETURNING conversation_id", a.Company, tgExt(a.ID, tgPeer(m), m.ID), t).Scan(&conv) == nil {
				s.Hub.ToPerm(a.Company, "inbox.view", "inbox", M{"id": conv})
			}
		}
	case u.Message != nil:
		return s.tgMessage(ctx, a, u.Message)
	case u.Biz != nil:
		return s.tgMessage(ctx, a, u.Biz)
	}
	return nil
}

func tgPeer(m *tgMessage) string {
	if m.Business != "" {
		return "biz-" + itoa(m.Chat.ID)
	}
	return itoa(m.Chat.ID)
}

func (s *Server) tgMessage(ctx context.Context, a *metaAccount, m *tgMessage) error {
	if m.Chat.Type != "private" || m.From == nil || m.From.Bot || m.SenderBot != nil { // groups are not conversations with a customer
		return nil
	}
	peer, name, dir := tgPeer(m), m.From.name(), "in"
	if m.Business != "" && m.From.ID != m.Chat.ID { // somebody of the team answered in Telegram itself
		name, dir = "", "out"
	}
	text, kind, media := m.Text, "text", M{}
	file := func(k string, f *tgDoc, mime, name string) {
		kind, text, media = k, m.Caption, M{"id": f.ID, "mime": first(f.Mime, mime), "name": first(f.Name, name)}
		if f.Size > 20<<20 { // a bot cannot fetch more
			media["big"] = true
		}
	}
	switch {
	case len(m.Photo) > 0:
		file("image", &m.Photo[len(m.Photo)-1], "image/jpeg", "")
	case m.Voice != nil:
		file("audio", m.Voice, "audio/ogg", "voice.ogg")
		media["voice"] = true
	case m.Audio != nil:
		file("audio", m.Audio, "audio/mpeg", "audio.mp3")
	case m.Video != nil:
		file("video", m.Video, "video/mp4", "video.mp4")
	case m.Note != nil:
		file("video", m.Note, "video/mp4", "video.mp4")
	case m.Document != nil:
		file("document", m.Document, "", "file")
		if strings.HasPrefix(m.Document.Mime, "image/") && m.Document.Mime != "image/svg+xml" {
			kind = "image"
		}
	case m.Sticker != nil:
		if kind, text = "text", first(m.Sticker.Emoji, "Sticker"); !m.Sticker.Animated && !m.Sticker.Video {
			kind, text, media = "image", "", M{"id": m.Sticker.ID, "mime": "image/webp", "name": "Sticker"}
		}
	case m.Location != nil:
		kind, text, media = "location", fmt.Sprintf("%f, %f", m.Location.Lat, m.Location.Lng), M{"lat": m.Location.Lat, "lng": m.Location.Lng}
		if m.Venue != nil {
			text = strings.TrimSpace(m.Venue.Title + "\n" + m.Venue.Address)
		}
	case m.Contact != nil:
		kind, text = "contacts", strings.TrimSpace(m.Contact.First+" "+m.Contact.Last+" "+plus(digitsOnly.ReplaceAllString(m.Contact.Phone, "")))
	case m.Poll != nil:
		kind, text = "unsupported", "Poll: "+m.Poll.Question
	case text == "":
		kind, text = "unsupported", "This message can only be read in Telegram itself."
	}
	start := ""
	if rest, ok := strings.CutPrefix(m.Text, "/start"); ok && dir == "in" && (rest == "" || rest[0] == ' ') {
		if start = strings.TrimSpace(rest); start != "" && regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`).MatchString(start) {
			media["ref"] = start
		}
		media["start"], media["payload"], text = true, "/start", "Started the chat"
	}
	conv, err := s.talk(ctx, a, "dm", peer, name)
	if err != nil {
		return err
	}
	person, err := s.appPerson(ctx, a, conv, M{"user": itoa(m.Chat.ID), "username": map[bool]string{true: m.From.Username}[dir == "in"], "name": name, "lang": map[bool]string{true: m.From.Lang}[dir == "in"], "business": m.Business})
	if err != nil {
		return err
	}
	if media["start"] != nil && strings.HasPrefix(start, "k") { // the link of one contact, sent to them alone
		s.appContact(ctx, a, conv, start)
	}
	ext := tgExt(a.ID, peer, m.ID)
	if m.Contact != nil && m.Contact.User == m.From.ID && dir == "in" && m.Business == "" { // their own number, and Telegram vouches for it
		media["own"] = true
		if err = s.appProved(ctx, a, conv, name, digitsOnly.ReplaceAllString(m.Contact.Phone, "")); err != nil {
			return err
		}
		var thanks string
		s.DB.Sys.QueryRow(ctx, "SELECT ask_thanks FROM chat_apps WHERE account_id=$1", a.ID).Scan(&thanks)
		var had bool
		if s.DB.Sys.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM messages WHERE company_id=$1 AND external_id=$2)", a.Company, ext).Scan(&had); !had { // the big button goes away with this answer
			var out struct {
				ID int64 `json:"message_id"`
			}
			thanks = first(thanks, "Thank you!")
			if s.tg(ctx, a.Token, "sendMessage", M{"chat_id": peer, "text": thanks, "reply_markup": M{"remove_keyboard": true}}, &out) == nil {
				defer s.addMessage(ctx, a.Company, conv, "out", "text", thanks, tgExt(a.ID, peer, out.ID), M{}, nil)
			}
		}
	}
	if err = s.receive(ctx, a, "dm", peer, name, dir, kind, text, ext, media, nil); err != nil {
		return err
	}
	if dir == "in" && media["start"] == nil && !strings.HasPrefix(text, "/") {
		s.appCame(ctx, conv, "replied_at")
	}
	if m.ReplyTo != nil {
		s.DB.Sys.Exec(ctx, "UPDATE messages SET reply_to=(SELECT id FROM messages WHERE company_id=$1 AND external_id=$3) WHERE company_id=$1 AND external_id=$2 AND reply_to IS NULL", a.Company, ext, tgExt(a.ID, peer, m.ReplyTo.ID))
	}
	if dir == "in" && person.ask && m.Business == "" && kind != "contacts" && media["start"] == nil {
		return s.askPhone(ctx, a, conv)
	}
	return nil
}

// tgStarted answers the button Start: the words of the company with the questions that people often have.
func (s *Server) tgStarted(ctx context.Context, a *metaAccount, c *conv, starters []string) bool {
	var hello string
	if s.DB.Sys.QueryRow(ctx, "SELECT start_text FROM chat_apps WHERE account_id=$1", a.ID).Scan(&hello) != nil || hello == "" {
		return false
	}
	if len(starters) > 10 {
		starters = starters[:10]
	}
	if err := s.post(ctx, a, c, content{Text: fillName(hello, c.name), Buttons: starters}, "start", nil); err != nil {
		slog.Warn("Telegram start", "err", err)
		return false
	}
	var ask string
	if s.DB.Sys.QueryRow(ctx, "SELECT t.ask_phone FROM chat_apps t JOIN chat_app_people p ON p.app_id=t.id AND NOT p.proved AND p.asked_at IS NULL WHERE p.conversation_id=$1", c.id).Scan(&ask); ask == "first" {
		s.askPhone(ctx, a, c.id)
	}
	return true
}

// askPhone shows the button that shares the phone number.
func (s *Server) askPhone(ctx context.Context, a *metaAccount, conv int64) error {
	c, err := s.convByID(ctx, conv)
	if err != nil {
		return err
	}
	if a.Channel != "telegram" && a.Channel != "viber" || strings.HasPrefix(c.peer, "biz-") {
		return conflict("Only people who write to your bot on Telegram or Viber can share their number with a button.")
	}
	var t, b string
	if err = s.DB.Sys.QueryRow(ctx, "SELECT ask_text,ask_button FROM chat_apps WHERE account_id=$1", a.ID).Scan(&t, &b); err != nil {
		return err
	}
	t = fillName(first(t, "Share your phone number, so we find your orders."), c.name)
	in := M{"text": t, "share": first(b, "Share my number")}
	if a.Channel == "telegram" {
		in = M{"text": t, "reply_markup": M{"keyboard": [][]M{{{"text": first(b, "Share my number"), "request_contact": true}}}, "resize_keyboard": true, "one_time_keyboard": true}}
	}
	ext, err := s.say(ctx, a, c, in, true)
	if err != nil {
		return err
	}
	s.DB.Sys.Exec(ctx, "UPDATE chat_app_people SET asked_at=now() WHERE conversation_id=$1", conv)
	return s.addMessage(ctx, a.Company, conv, "out", "text", t, ext, M{"asks": "phone"}, nil)
}

// tgFileOf downloads what somebody sent. Telegram takes the token in the address, so only we can do it.
func (s *Server) tgFileOf(ctx context.Context, a *metaAccount, id string) (io.ReadCloser, string, error) {
	var f struct {
		Path string `json:"file_path"`
	}
	if id == "" || len(id) > 300 {
		return nil, "", notFound()
	}
	if err := s.tg(ctx, a.Token, "getFile", M{"file_id": id}, &f); err != nil {
		var e *tgErr
		if errors.As(err, &e) && strings.Contains(strings.ToLower(e.Text), "too big") {
			return nil, "", &Err{502, "telegram", "Telegram gives a bot files of up to 20 MB. Look at this one in Telegram itself.", ""}
		}
		return nil, "", s.tgFailed(ctx, a, nil, err)
	}
	if f.Path == "" || strings.Contains(f.Path, "..") {
		return nil, "", notFound()
	}
	q, err := http.NewRequestWithContext(ctx, "GET", s.Cfg.TelegramURL+"/file/bot"+a.Token+"/"+(&url.URL{Path: f.Path}).EscapedPath(), nil)
	if err != nil {
		return nil, "", notFound()
	}
	res, err := s.graph.Do(q)
	if err != nil {
		return nil, "", &Err{502, "telegram", "Telegram did not send this file.", ""}
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		return nil, "", &Err{502, "telegram", "Telegram did not send this file. It may be too old.", ""}
	}
	return res.Body, map[string]string{".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".webp": "image/webp", ".oga": "audio/ogg", ".ogg": "audio/ogg", ".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".mp4": "video/mp4", ".pdf": "application/pdf"}[strings.ToLower(path.Ext(f.Path))], nil
}

// The reactions that Telegram allows.
var tgEmoji = strings.Fields("👍 👎 ❤ 🔥 🥰 👏 😁 🤔 🤯 😱 🤬 😢 🎉 🤩 🤮 💩 🙏 👌 🕊 🤡 🥱 🥴 😍 🐳 💯 🤣 ⚡ 🏆 💔 🤨 😐 😈 😴 😭 🤓 👀 🙈 😇 😨 🤝 🤗 🫡 🎅 🎄 💅 🆒 💘 🦄 😘 😎 😡")

func (s *Server) tgReact(ctx context.Context, a *metaAccount, c *conv, ext, emoji string) error {
	e := strings.ReplaceAll(emoji, "\uFE0F", "")
	if !slices.Contains(tgEmoji, e) {
		return badField("emoji", "Telegram does not take this emoji as a reaction.")
	}
	i := strings.LastIndex(ext, "-")
	if !strings.HasPrefix(ext, "tg-") || strings.HasPrefix(c.peer, "biz-") {
		return bad("Telegram does not take a reaction here.")
	}
	return s.tgFailed(ctx, a, c, s.tg(ctx, a.Token, "setMessageReaction", M{"chat_id": c.peer, "message_id": atoi(ext[i+1:]), "reaction": []M{{"type": "emoji", "emoji": e}}}, nil))
}

// ── the bot itself ──

// tgConnect checks the token, tells Telegram where to send messages, and sets up how the bot looks.
func (s *Server) tgConnect(ctx context.Context, a *metaAccount, public string) error {
	var me struct {
		ID       int64  `json:"id"`
		First    string `json:"first_name"`
		Username string `json:"username"`
		Business bool   `json:"can_connect_to_business"`
	}
	if err := s.tg(ctx, a.Token, "getMe", M{}, &me); err != nil {
		var e *tgErr
		if errors.As(err, &e) {
			if e.Code == 401 || e.Code == 404 {
				return badField("token", "Telegram does not know this token. Copy it again from BotFather.")
			}
			return e.say()
		}
		return err
	}
	if a.Secret == "" {
		a.Secret = secure.Hex(32)
	}
	info, _ := json.Marshal(M{"username": me.Username, "display_name": me.First, "business": me.Business})
	_, err := s.DB.Sys.Exec(ctx, "UPDATE meta_accounts SET external_id=$2,app_secret_enc=$3,info=$4,info_at=now() WHERE id=$1", a.ID, itoa(me.ID), s.Box.Seal(a.Secret), info)
	if dup(err) {
		return badField("token", "This bot is connected already, here or in another company. One bot can serve one Inbox.")
	} else if err != nil {
		return err
	}
	pull := false
	err = s.tg(ctx, a.Token, "setWebhook", M{"url": s.Cfg.PublicURL + "/hooks/telegram/" + public, "secret_token": a.Secret, "allowed_updates": tgUpdates, "max_connections": 20}, nil)
	var e *tgErr
	if errors.As(err, &e) && e.Code == 400 { // no HTTPS, or an address that only we know
		pull = true
		err = s.tg(ctx, a.Token, "deleteWebhook", M{}, nil)
	}
	if err != nil {
		if errors.As(err, &e) {
			return e.say()
		}
		return err
	}
	if _, err = s.DB.Sys.Exec(ctx, "UPDATE chat_apps SET username=$2,pull=$3,state='on',problem='',fails=0,checked_at=now() WHERE account_id=$1", a.ID, me.Username, pull); err != nil {
		return err
	}
	return s.tgLook(ctx, a)
}

// tgLook sets the words that people see before they start the bot, the menu and the button beside the text field.
func (s *Server) tgLook(ctx context.Context, a *metaAccount) error {
	var about, greeting, label, link string
	var menu chatMenu
	if err := s.DB.Sys.QueryRow(ctx, "SELECT t.about,t.greeting,t.app_label,t.app_url,a.menu FROM chat_apps t JOIN meta_accounts a ON a.id=t.account_id WHERE a.id=$1", a.ID).Scan(&about, &greeting, &label, &link, &menu); err != nil {
		return err
	}
	button := M{"type": "default"}
	if label != "" && link != "" {
		button = M{"type": "web_app", "text": label, "web_app": M{"url": link}}
	}
	cmds := []M{{"command": "start", "description": "Start"}}
	for _, x := range menu.Items {
		if c := command(x.Title); c != "" && c != "start" && c != "stop" {
			cmds = append(cmds, M{"command": c, "description": cutRunes(x.Title, 250)})
		}
	}
	cmds = append(cmds, M{"command": "stop", "description": "No more offers"})
	for _, x := range []struct {
		method string
		in     M
	}{{"setMyShortDescription", M{"short_description": about}}, {"setMyDescription", M{"description": greeting}}, {"setMyCommands", M{"commands": cmds}}, {"setChatMenuButton", M{"menu_button": button}}} {
		if err := s.tg(ctx, a.Token, x.method, x.in, nil); err != nil {
			var e *tgErr
			if errors.As(err, &e) {
				return e.say()
			}
			return err
		}
	}
	return nil
}

// tgPull asks for new messages where Telegram cannot reach us.
func (s *Server) tgPull(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT t.account_id,t.next_update FROM chat_apps t JOIN companies c ON c.id=t.company_id AND c.status<>'suspended' AND 'chatapps'=ANY(c.modules) WHERE t.kind='telegram' AND t.pull AND t.enabled AND t.state='on'")
	if err != nil {
		slog.Error("Telegram", "err", err)
		return
	}
	type bot struct{ Account, Next int64 }
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[bot])
	if err != nil {
		slog.Error("Telegram", "err", err)
		return
	}
	for _, b := range list {
		if _, busy := s.tgBusy.LoadOrStore(b.Account, true); busy {
			continue
		}
		go func() {
			defer safe.Catch()
			defer s.tgBusy.Delete(b.Account)
			a, err := s.account(ctx, "a.id=$1 AND a.enabled", b.Account)
			if err != nil {
				return
			}
			var l []json.RawMessage
			if err = s.tg(ctx, a.Token, "getUpdates", M{"offset": b.Next, "timeout": 20, "allowed_updates": tgUpdates}, &l); err != nil {
				s.tgFailed(ctx, a, nil, err)
				return
			}
			for _, raw := range l {
				var u tgUpdate
				if json.Unmarshal(raw, &u) != nil {
					var id struct {
						ID int64 `json:"update_id"`
					}
					json.Unmarshal(raw, &id)
					u = tgUpdate{ID: id.ID}
				}
				if err := s.tgHandle(ctx, a, &u); err != nil {
					slog.Error("Telegram update", "account", a.ID, "err", err)
				}
				s.DB.Sys.Exec(ctx, "UPDATE chat_apps SET next_update=greatest(next_update,$2) WHERE account_id=$1", a.ID, u.ID+1)
			}
		}()
	}
}

// tgWatch looks once a day whether a bot still works.
func (s *Server) tgWatch(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT account_id FROM chat_apps WHERE kind='telegram' AND enabled AND state='on' AND checked_at<now()-interval '1 day' LIMIT 50")
	if err != nil {
		slog.Error("Telegram", "err", err)
		return
	}
	list, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, n := range list {
		a, err := s.account(ctx, "a.id=$1", n)
		if db.NotFound(err) {
			continue
		}
		var me struct{ Username string }
		if err = s.tg(ctx, a.Token, "getMe", M{}, &me); err == nil {
			s.DB.Sys.Exec(ctx, "UPDATE chat_apps SET checked_at=now(),username=$2 WHERE account_id=$1", n, me.Username)
			continue
		}
		s.tgFailed(ctx, a, nil, err)
	}
}

// ── a link for one contact ──

// contactCode opens the bot for one known contact, so their messages land at the right person.
func (s *Server) contactCode(company, contact int64) string {
	h := sha256.Sum256(append(s.Box.Derive("telegram-contact"), []byte(fmt.Sprintf("%d %d", company, contact))...))
	return "k" + itoa(contact) + "-" + hex.EncodeToString(h[:])[:20]
}

// appLinks are the addresses that open each bot for one contact.
func (s *Server) appLinks(ctx context.Context, company, contact int64) ([]M, error) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT kind,name,username FROM chat_apps WHERE company_id=$1 AND kind<>'own' AND enabled AND state='on' AND username<>'' ORDER BY kind<>'telegram',kind,id", company)
	if err != nil {
		return nil, err
	}
	out := []M{}
	var app, name, user string
	_, err = pgx.ForEachRow(rows, []any{&app, &name, &user}, func() error {
		out = append(out, M{"app": app, "name": name, "url": chatURL(app, "", s.contactCode(company, contact), "", M{"username": user})})
		return nil
	})
	return out, err
}

func (s *Server) appContact(ctx context.Context, a *metaAccount, conv int64, code string) {
	n, _, _ := strings.Cut(code[1:], "-")
	id := atoi(n)
	if id == 0 || !secure.Equal(code, s.contactCode(a.Company, id)) {
		return
	}
	s.DB.Sys.Exec(ctx, "UPDATE conversations SET contact_id=k.id FROM contacts k WHERE conversations.id=$1 AND conversations.contact_id IS NULL AND k.id=$2 AND k.company_id=$3", conv, id, a.Company)
}
