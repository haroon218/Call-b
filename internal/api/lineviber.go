package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// LINE and Viber: two more apps whose people write into the Inbox. LINE leads in Japan, Thailand and Taiwan, Viber in the Philippines
// and in Eastern Europe. Both tell us about every message at an address of ours, and sign it.

// chatApp says whether a channel is one of the module "Other chat apps".
func chatApp(channel string) bool {
	return channel == "telegram" || channel == "line" || channel == "viber" || channel == "own"
}

// keepsFiles says whether files that came over a channel lie with us, so nobody has to be asked for them again.
func keepsFiles(channel string) bool {
	return channel == "web" || channel == "own" || channel == "line" || channel == "viber" || channel == "sms" // pictures by RCS
}

var botNames = map[string]string{"telegram": "Telegram", "line": "LINE", "viber": "Viber"}

type botErr struct {
	App  string
	Code int // as HTTP says it; 0 is no answer at all
	Text string
}

func (e *botErr) Error() string { return e.App + ": " + e.Text }

func (e *botErr) say() *Err {
	t := strings.ToLower(e.Text)
	switch {
	case e.Code == 401 || e.Code == 403 && strings.Contains(t, "token"):
		return &Err{502, "token", e.App + " does not accept the token any more. Get a new one and save it.", "token"}
	case e.Code == 410:
		return &Err{409, "stopped", "This person blocked you on " + e.App + ", or never added you there.", ""}
	case e.Code == 429 && strings.Contains(t, "monthly limit"):
		return &Err{409, "quota", "The messages of this month are used up in your plan at LINE. Answers within a minute stay free.", ""}
	case e.Code == 429:
		return &Err{429, "slow_down", e.App + " wants us to slow down.", ""}
	case e.Code == 0:
		return &Err{502, "app", e.App + " could not be reached. Try again in a moment.", ""}
	}
	return &Err{502, "app", e.App + " said: " + cutRunes(e.Text, 200), ""}
}

// botFailed notes that somebody blocked the company, or that the connection itself is gone.
func (s *Server) botFailed(ctx context.Context, a *metaAccount, c *conv, err error) error {
	var e *botErr
	if !errors.As(err, &e) {
		return err
	}
	said := e.say()
	if said.Code == "stopped" && c != nil {
		s.DB.Sys.Exec(ctx, "UPDATE chat_app_people SET gone_at=coalesce(gone_at,now()) WHERE conversation_id=$1", c.id)
	}
	if said.Code == "token" {
		s.appState(ctx, a.ID, said.Message)
	}
	return said
}

func (s *Server) botURL(app, real string) string {
	if t := s.Cfg.ChatTestHost; t != "" {
		return t + "/" + app
	}
	return real
}

func (s *Server) botCall(ctx context.Context, app, method, u string, head map[string]string, in any) (int, []byte, error) {
	var b io.Reader
	if in != nil {
		j, err := json.Marshal(in)
		if err != nil {
			return 0, nil, err
		}
		b = bytes.NewReader(j)
	}
	r, err := http.NewRequestWithContext(ctx, method, u, b)
	if err != nil {
		return 0, nil, &botErr{App: app, Text: "the request could not be made"}
	}
	if in != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for k, v := range head {
		r.Header.Set(k, v)
	}
	res, err := s.graph.Do(r)
	if err != nil {
		return 0, nil, &botErr{App: app, Text: "no answer"}
	}
	defer res.Body.Close()
	reply, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return 0, nil, &botErr{App: app, Text: "no answer"}
	}
	return res.StatusCode, reply, nil
}

// part is one message in our own form, taken apart: words, buttons, cards and a file.
type part struct {
	text    string
	quick   []M // {title,payload}
	buttons []M // {title,payload|url}
	cards   []M // {title,subtitle,image_url,buttons}
	kind    string
	url     string
	file    *tgFile
}

func (s *Server) partOf(ctx context.Context, company int64, m M) (p part, ext string) {
	b, _ := json.Marshal(m)
	var x M
	json.Unmarshal(b, &x)
	p.text, p.quick = txt(x["text"]), objs(x["quick_replies"])
	if at, ok := x["attachment"].(map[string]any); ok {
		l, _ := at["payload"].(map[string]any)
		if txt(at["type"]) != "template" {
			p.kind, p.url = txt(at["type"]), txt(l["url"])
			p.file, _ = s.tgPart(ctx, company, "", p.url)
		} else if p.cards = objs(l["elements"]); len(p.cards) == 0 {
			p.text, p.buttons = txt(l["text"]), objs(l["buttons"])
		}
	}
	return
}

// pressedOf finds the button that somebody pressed in what we sent: its words.
func (s *Server) pressedOf(ctx context.Context, conv int64, payload string) string {
	rows, err := s.DB.Sys.Query(ctx, "SELECT c.wire FROM messages m JOIN chat_sent c ON c.company_id=m.company_id AND c.external_id=m.external_id WHERE m.conversation_id=$1 AND m.direction='out' ORDER BY m.id DESC LIMIT 15", conv)
	if err != nil {
		return ""
	}
	l, _ := pgx.CollectRows(rows, pgx.RowTo[M])
	for _, m := range l {
		b, _ := json.Marshal(m)
		var x M
		json.Unmarshal(b, &x)
		all := objs(x["quick_replies"])
		if at, ok := x["attachment"].(map[string]any); ok {
			p, _ := at["payload"].(map[string]any)
			all = append(all, objs(p["buttons"])...)
			for _, e := range objs(p["elements"]) {
				all = append(all, objs(e["buttons"])...)
			}
		}
		for _, b := range all {
			if txt(b["payload"]) == payload {
				return txt(b["title"])
			}
		}
	}
	return ""
}

// ── LINE ──

type lineErr struct {
	Message string `json:"message"`
	Details []struct {
		Message  string `json:"message"`
		Property string `json:"property"`
	} `json:"details"`
}

func (s *Server) line(ctx context.Context, token, method, path string, in, out any) error {
	head := map[string]string{"Authorization": "Bearer " + token}
	if method == "POST" && strings.HasSuffix(path, "/push") {
		head["X-Line-Retry-Key"] = uuid4()
	}
	code, b, err := s.botCall(ctx, "LINE", method, s.botURL("line", "https://api.line.me")+path, head, in)
	if err != nil {
		return err
	}
	if code < 200 || code > 299 {
		var e lineErr
		json.Unmarshal(b, &e)
		if len(e.Details) > 0 {
			e.Message += ": " + e.Details[0].Message + " (" + e.Details[0].Property + ")"
		}
		if code == 400 && strings.Contains(strings.ToLower(e.Message), "failed to send messages") { // LINE says this for people who blocked us
			code = 410
		}
		return &botErr{"LINE", code, first(e.Message, http.StatusText(code))}
	}
	if out != nil && json.Unmarshal(b, out) != nil {
		return &botErr{"LINE", 502, "the answer was not readable"}
	}
	return nil
}

func uuid4() string {
	h := secure.Hex(16)
	return h[:8] + "-" + h[8:12] + "-4" + h[13:16] + "-a" + h[17:20] + "-" + h[20:32]
}

// lineButton is an action of LINE. Words on it have at most 20 letters there, what it sends at most 300.
func lineButton(b M, most int) M {
	t := cutRunes(first(txt(b["title"]), "Open"), most)
	if u := txt(b["url"]); httpAddr.MatchString(u) {
		return M{"type": "uri", "label": t, "uri": u}
	}
	p := txt(b["payload"])
	if p == "" || len(p) > 300 {
		return nil
	}
	return M{"type": "postback", "label": t, "data": p, "displayText": cutRunes(txt(b["title"]), 300)}
}

// lineBox is a card: picture, title, words and buttons below each other.
func lineBox(title, text, image string, buttons []M) M {
	body := []M{}
	if title != "" {
		body = append(body, M{"type": "text", "text": cutRunes(title, 400), "weight": "bold", "size": "md", "wrap": true})
	}
	if text != "" {
		body = append(body, M{"type": "text", "text": cutRunes(text, 1900), "wrap": true, "size": "sm"})
	}
	if len(body) == 0 {
		body = append(body, M{"type": "text", "text": " "})
	}
	box := M{"type": "bubble", "body": M{"type": "box", "layout": "vertical", "spacing": "sm", "contents": body}}
	if strings.HasPrefix(image, "http") {
		box["hero"] = M{"type": "image", "url": image, "size": "full", "aspectRatio": "20:13", "aspectMode": "cover"}
	}
	foot := []M{}
	for i, b := range buttons {
		if a := lineButton(b, 40); a != nil && len(foot) < 10 {
			foot = append(foot, M{"type": "button", "style": map[bool]string{true: "primary", false: "secondary"}[i == 0 && len(buttons) == 1], "height": "sm", "action": a})
		}
	}
	if len(foot) > 0 {
		box["footer"] = M{"type": "box", "layout": "vertical", "spacing": "sm", "contents": foot}
	}
	return box
}

func (s *Server) lineSay(ctx context.Context, a *metaAccount, c *conv, m M) (string, error) {
	p, _ := s.partOf(ctx, a.Company, m)
	var l []M
	alt := func(t string) string { return cutRunes(first(plainLine(t), "A message for you"), 390) }
	words := func(t string) {
		for _, x := range split(t, 4900) {
			l = append(l, M{"type": "text", "text": x})
		}
	}
	switch {
	case p.kind != "":
		var size int64
		if p.file != nil {
			if i, err := os.Stat(p.file.path); err == nil {
				size = i.Size()
			}
		}
		name := "File"
		if p.file != nil {
			name = p.file.name
		}
		switch {
		case p.kind == "image" && size <= 10<<20 && (p.file == nil || p.file.mime == "image/jpeg" || p.file.mime == "image/png"):
			l = append(l, M{"type": "image", "originalContentUrl": p.url, "previewImageUrl": p.url})
		case p.kind == "audio":
			ms := int64(10000)
			if p.file != nil {
				ms = soundLength(ctx, p.file.path)
			}
			l = append(l, M{"type": "audio", "originalContentUrl": p.url, "duration": ms})
		default: // LINE takes no files and wants a picture for each video, so people get a button that opens it
			l = append(l, M{"type": "flex", "altText": alt(name), "contents": lineBox(name, "", "", []M{{"title": map[bool]string{true: "Play", false: "Open"}[p.kind == "video"], "url": p.url}})})
		}
	case len(p.cards) > 0:
		boxes := []M{}
		for _, e := range p.cards[:min(len(p.cards), 12)] {
			boxes = append(boxes, lineBox(txt(e["title"]), txt(e["subtitle"]), txt(e["image_url"]), objs(e["buttons"])))
		}
		in := M{"type": "flex", "altText": alt(txt(p.cards[0]["title"])), "contents": boxes[0]}
		if len(boxes) > 1 {
			in["contents"] = M{"type": "carousel", "contents": boxes}
		}
		l = append(l, in)
	case len(p.buttons) > 0:
		l = append(l, M{"type": "flex", "altText": alt(p.text), "contents": lineBox("", p.text, "", p.buttons)})
	default:
		words(p.text)
		items := []M{}
		for _, q := range p.quick {
			if x := lineButton(q, 20); x != nil && len(items) < 13 {
				items = append(items, M{"type": "action", "action": x})
			}
		}
		if len(items) > 0 && len(l) > 0 {
			l[len(l)-1]["quickReply"] = M{"items": items}
		}
	}
	if len(l) == 0 {
		return "", bad("There is nothing to send.")
	}
	if len(l) > 5 {
		return "", badField("text", "This is too long for LINE.")
	}
	var out struct {
		Sent []struct {
			ID string `json:"id"`
		} `json:"sentMessages"`
	}
	// An answer to what somebody just wrote is free. It works once.
	var free string
	s.DB.Sys.QueryRow(ctx, "UPDATE chat_app_people p SET reply_token='' FROM chat_app_people o WHERE o.id=p.id AND p.conversation_id=$1 AND p.reply_token<>'' RETURNING CASE WHEN o.reply_until>now() THEN o.reply_token ELSE '' END", c.id).Scan(&free)
	err := errors.New("no token")
	if free != "" {
		err = s.line(ctx, a.Token, "POST", "/v2/bot/message/reply", M{"replyToken": free, "messages": l}, &out)
	}
	if err != nil {
		if err = s.line(ctx, a.Token, "POST", "/v2/bot/message/push", M{"to": c.peer, "messages": l}, &out); err != nil {
			return "", s.botFailed(ctx, a, c, err)
		}
		s.DB.Sys.Exec(ctx, "UPDATE chat_apps SET used=used+1 WHERE account_id=$1", a.ID)
	}
	ext := "line-" + itoa(a.ID) + "-" + secure.Hex(8)
	if n := len(out.Sent); n > 0 {
		ext = "line-" + itoa(a.ID) + "-" + out.Sent[n-1].ID
	}
	return ext, s.keepSent(ctx, a, ext, m)
}

type lineEvent struct {
	Type  string `json:"type"`
	Mode  string `json:"mode"`
	Token string `json:"replyToken"`
	ID    string `json:"webhookEventId"`
	From  struct {
		Type string `json:"type"`
		User string `json:"userId"`
	} `json:"source"`
	Message struct {
		ID, Type, Text string
		File           string   `json:"fileName"`
		Title          string   `json:"title"`
		Address        string   `json:"address"`
		Lat            float64  `json:"latitude"`
		Lng            float64  `json:"longitude"`
		Words          []string `json:"keywords"`
		Quoted         string   `json:"quotedMessageId"`
		Provider       struct {
			Type string `json:"type"`
			URL  string `json:"originalContentUrl"`
		} `json:"contentProvider"`
	} `json:"message"`
	Postback struct {
		Data string `json:"data"`
	} `json:"postback"`
	Unsend struct {
		ID string `json:"messageId"`
	} `json:"unsend"`
}

func (s *Server) lineHook(w http.ResponseWriter, r *http.Request) error {
	a, err := s.account(r.Context(), "a.public_id=$1 AND a.channel='line'", r.PathValue("public"))
	if err != nil {
		return notFound()
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 5<<20))
	if err != nil {
		return bad("This is too much.")
	}
	h := hmac.New(sha256.New, []byte(a.Secret))
	h.Write(b)
	if a.Secret == "" || !secure.Equal(r.Header.Get("X-Line-Signature"), base64.StdEncoding.EncodeToString(h.Sum(nil))) {
		return &Err{401, "bad_signature", "The signature does not match.", ""}
	}
	var in struct {
		Events []lineEvent `json:"events"`
	}
	if json.Unmarshal(b, &in) != nil {
		return bad("The request is not valid JSON.")
	}
	ctx, stop := context.WithTimeout(context.WithoutCancel(r.Context()), 50*time.Second)
	defer stop()
	s.DB.Sys.Exec(ctx, "UPDATE chat_apps SET seen_at=now() WHERE account_id=$1", a.ID)
	if a.Enabled {
		for _, e := range in.Events {
			if err = s.lineHandle(ctx, a, &e); err != nil {
				slog.Error("LINE", "account", a.ID, "err", err)
				return err
			}
		}
	}
	writeJSON(w, 200, M{})
	return nil
}

func (s *Server) lineHandle(ctx context.Context, a *metaAccount, e *lineEvent) error {
	u := e.From.User
	if e.From.Type != "user" || !ownPeer.MatchString(u) || e.Mode == "standby" { // groups are no conversations with one customer
		return nil
	}
	if e.Type == "unfollow" {
		s.appGone(ctx, a, u)
		return nil
	}
	if e.Type == "unsend" {
		var conv int64
		if s.DB.Sys.QueryRow(ctx, "UPDATE messages SET body='This message was taken back.',kind='unsupported',media='{}' WHERE company_id=$1 AND external_id=$2 RETURNING conversation_id", a.Company, "line-in-"+itoa(a.ID)+"-"+e.Unsend.ID).Scan(&conv) == nil {
			s.Hub.ToPerm(a.Company, "inbox.view", "inbox", M{"id": conv})
		}
		return nil
	}
	if e.Type != "message" && e.Type != "postback" && e.Type != "follow" {
		return nil
	}
	conv, name, err := s.botPerson(ctx, a, u, func() (M, string) {
		var p struct {
			Name string `json:"displayName"`
			Lang string `json:"language"`
		}
		s.line(ctx, a.Token, "GET", "/v2/bot/profile/"+url.PathEscape(u), nil, &p)
		return M{"lang": p.Lang}, p.Name
	})
	if err != nil {
		return err
	}
	if e.Token != "" {
		s.DB.Sys.Exec(ctx, "UPDATE chat_app_people SET reply_token=$2,reply_until=now()+interval '50 seconds' WHERE conversation_id=$1", conv, e.Token)
	}
	ext := "line-in-" + itoa(a.ID) + "-" + first(e.Message.ID, e.ID, secure.Hex(8))
	got := func(kind, text string, media M) error {
		if kind != "start" {
			s.appCame(ctx, conv, "replied_at")
		}
		if media["start"] == nil {
			if ref := lineRef.FindStringSubmatch(text); ref != nil { // the text that our link wrote for them
				media["ref"], text = ref[1], strings.TrimSpace(strings.Replace(text, ref[0], "", 1))
				if strings.HasPrefix(ref[1], "k") {
					s.appContact(ctx, a, conv, ref[1])
				}
				text = first(text, "Hello")
			}
		}
		if err := s.receive(ctx, a, "dm", u, name, "in", kind, text, ext, media, nil); err != nil {
			return err
		}
		if e.Message.Quoted != "" {
			s.DB.Sys.Exec(ctx, "UPDATE messages SET reply_to=(SELECT id FROM messages WHERE company_id=$1 AND external_id IN ($3,$4)) WHERE company_id=$1 AND external_id=$2 AND reply_to IS NULL", a.Company, ext, "line-"+itoa(a.ID)+"-"+e.Message.Quoted, "line-in-"+itoa(a.ID)+"-"+e.Message.Quoted)
		}
		return nil
	}
	m := e.Message
	switch {
	case e.Type == "follow":
		return s.receive(ctx, a, "dm", u, name, "in", "text", "Started the chat", ext, M{"start": true, "payload": "/start"}, nil)
	case e.Type == "postback":
		title := s.pressedOf(ctx, conv, e.Postback.Data)
		if title == "" {
			return nil // the message with this button is gone
		}
		return got("button", title, M{"payload": e.Postback.Data})
	case m.Type == "text":
		return got("text", m.Text, M{})
	case m.Type == "location":
		return got("location", first(strings.TrimSpace(m.Title+"\n"+m.Address), fmt.Sprintf("%f, %f", m.Lat, m.Lng)), M{"lat": m.Lat, "lng": m.Lng})
	case m.Type == "sticker":
		return got("text", "Sticker"+map[bool]string{true: ": " + strings.Join(m.Words[:min(len(m.Words), 3)], ", ")}[len(m.Words) > 0], M{})
	case slices.Contains([]string{"image", "video", "audio", "file"}, m.Type):
		get := M{"url": s.botURL("line-data", "https://api-data.line.me") + "/v2/bot/message/" + url.PathEscape(m.ID) + "/content", "Authorization": "Bearer " + a.Token}
		if m.Provider.Type == "external" {
			get = M{"url": m.Provider.URL}
		}
		kind, media := s.botFile(ctx, a, ext, m.File, get)
		return got(kind, "", media)
	}
	return got("unsupported", "This message can only be read in LINE itself.", M{})
}

var lineRef = regexp.MustCompile(`\(#([A-Za-z0-9_-]{4,64})\)`)

// botPerson finds the chat of somebody. look asks the app who this is, the first time.
func (s *Server) botPerson(ctx context.Context, a *metaAccount, user string, look func() (M, string)) (conv int64, name string, err error) {
	var known bool
	s.DB.Sys.QueryRow(ctx, "SELECT v.peer_name,p.id IS NOT NULL AND v.peer_name<>'' FROM conversations v LEFT JOIN chat_app_people p ON p.conversation_id=v.id WHERE v.account_id=$1 AND v.kind='dm' AND v.peer_id=$2", a.ID, user).Scan(&name, &known)
	who := M{}
	if !known {
		if who, name = look(); who == nil {
			who = M{}
		}
	}
	name = cutRunes(line(name), 120)
	if conv, err = s.talk(ctx, a, "dm", user, name); err != nil {
		return
	}
	who["user"], who["name"] = user, name
	_, err = s.appPerson(ctx, a, conv, who)
	return
}

func (s *Server) appGone(ctx context.Context, a *metaAccount, user string) {
	var conv int64
	if s.DB.Sys.QueryRow(ctx, "UPDATE chat_app_people p SET gone_at=coalesce(p.gone_at,now()),reply_token='' FROM conversations v WHERE v.id=p.conversation_id AND v.account_id=$1 AND v.kind='dm' AND v.peer_id=$2 RETURNING v.id", a.ID, user).Scan(&conv) == nil {
		s.Hub.ToPerm(a.Company, "inbox.view", "inbox", M{"id": conv})
	}
}

// botFile fetches what somebody sent and keeps it, because the apps give files for a short time only. get is the address and the headers.
func (s *Server) botFile(ctx context.Context, a *metaAccount, ext, name string, get M) (kind string, media M) {
	gone := "This file could not be fetched. Look at it in " + botNames[a.Channel] + " itself."
	var had bool
	if s.DB.Sys.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM messages WHERE company_id=$1 AND external_id=$2)", a.Company, ext).Scan(&had); had {
		return "document", M{}
	}
	fail := func(err any) (string, M) {
		slog.Warn("file of a chat app", "account", a.ID, "err", err)
		return "document", M{"name": first(name, "file"), "lost": gone}
	}
	var mime string
	var b []byte
	for i := 0; ; i++ { // LINE prepares a video for some seconds
		r, err := http.NewRequestWithContext(ctx, "GET", txt(get["url"]), nil)
		if err != nil || r.URL.Scheme != "https" && s.Cfg.ChatTestHost == "" {
			return fail("address")
		}
		if h := txt(get["Authorization"]); h != "" {
			r.Header.Set("Authorization", h)
		}
		client := s.graph
		if h := txt(get["Authorization"]); h == "" && s.Cfg.ChatTestHost == "" { // an address that came with the message
			code, reply, err := s.Out.Get(ctx, r.URL.String(), 50<<20)
			if err != nil || code != 200 {
				return fail(err)
			}
			b = reply
			break
		}
		res, err := client.Do(r)
		if err != nil {
			return fail(err)
		}
		b, err = io.ReadAll(io.LimitReader(res.Body, 50<<20))
		res.Body.Close()
		if err != nil {
			return fail(err)
		}
		if res.StatusCode == 202 && i < 5 {
			time.Sleep(2 * time.Second)
			continue
		}
		if res.StatusCode != 200 {
			return fail(res.StatusCode)
		}
		mime = strings.SplitN(res.Header.Get("Content-Type"), ";", 2)[0]
		break
	}
	if len(b) == 0 {
		return fail("empty")
	}
	if real := strings.SplitN(http.DetectContentType(b), ";", 2)[0]; real != "application/octet-stream" && real != "text/plain" || mime == "" { // what it is counts more than what it says it is
		mime = real
	}
	if strings.HasPrefix(mime, "video/") && strings.HasSuffix(strings.ToLower(name), ".m4a") || mime == "audio/x-m4a" {
		mime = "audio/mp4"
	}
	if mime == "text/html" || mime == "image/svg+xml" {
		mime = "application/octet-stream"
	}
	name = strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`"\/<>`, r) {
			return '_'
		}
		return r
	}, cutRunes(name, 150))
	if name == "" {
		name = strings.SplitN(mime, "/", 2)[0] + first(map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "video/mp4": ".mp4", "audio/mp4": ".m4a", "audio/mpeg": ".mp3", "application/pdf": ".pdf"}[mime], "")
	}
	f, err := s.keepFile(ctx, a.Company, name, mime, b)
	if err != nil {
		return fail(err)
	}
	media = M{"file": f.Token, "mime": mime, "name": name}
	switch kind = strings.SplitN(mime, "/", 2)[0]; kind {
	case "image", "video":
	case "audio":
		media["voice"] = true
	default:
		kind = "document"
	}
	return
}

// lineConnect checks the token, tells LINE our address and lets it try the address.
func (s *Server) lineConnect(ctx context.Context, a *metaAccount, public string) error {
	var me struct {
		User  string `json:"userId"`
		Basic string `json:"basicId"`
		Own   string `json:"premiumId"`
		Name  string `json:"displayName"`
		Mode  string `json:"chatMode"`
	}
	if err := s.line(ctx, a.Token, "GET", "/v2/bot/info", nil, &me); err != nil {
		var e *botErr
		if errors.As(err, &e) && e.Code == 401 {
			return badField("token", "LINE does not know this token. Issue a new long-lived one in the LINE Developers Console and copy it again.")
		}
		return s.botFailed(ctx, a, nil, err)
	}
	info, _ := json.Marshal(M{"username": first(me.Own, me.Basic), "display_name": me.Name})
	if _, err := s.DB.Sys.Exec(ctx, "UPDATE meta_accounts SET external_id=$2,info=$3,info_at=now() WHERE id=$1", a.ID, me.User, info); dup(err) {
		return badField("token", "This account is connected already, here or in another company. One account can serve one Inbox.")
	} else if err != nil {
		return err
	}
	to := s.Cfg.PublicURL + "/hooks/line/" + public
	if !strings.HasPrefix(to, "https://") && s.Cfg.ChatTestHost == "" {
		return conflict("LINE can only reach an address with https://. Run Switchyard on a domain with a certificate first.")
	}
	if err := s.line(ctx, a.Token, "PUT", "/v2/bot/channel/webhook/endpoint", M{"endpoint": to}, nil); err != nil {
		return s.botFailed(ctx, a, nil, err)
	}
	var try struct {
		Success        bool `json:"success"`
		Reason, Detail string
	}
	if err := s.line(ctx, a.Token, "POST", "/v2/bot/channel/webhook/test", M{"endpoint": to}, &try); err != nil {
		return s.botFailed(ctx, a, nil, err)
	}
	if !try.Success {
		if strings.Contains(try.Detail, "401") {
			return badField("secret", "The channel secret is wrong: LINE reached us, but its signature does not fit. Copy the secret from “Basic settings” again.")
		}
		return conflict("LINE cannot reach us: " + first(try.Detail, try.Reason, "no reason given") + ".")
	}
	var use struct {
		Active bool `json:"active"`
	}
	s.line(ctx, a.Token, "GET", "/v2/bot/channel/webhook/endpoint", nil, &use)
	problem := ""
	if !use.Active {
		problem = "Switch on “Use webhook” in the LINE Developers Console under Messaging API, so that messages come here."
	} else if me.Mode == "chat" {
		problem = "In the LINE Official Account Manager, set the response mode to “Bot” under Settings, Response settings. Otherwise LINE answers by itself."
	}
	if _, err := s.DB.Sys.Exec(ctx, "UPDATE chat_apps SET username=$2,pull=false,state=CASE WHEN $3='' THEN 'on' ELSE 'error' END,problem=$3,fails=0,checked_at=now() WHERE account_id=$1", a.ID, first(me.Own, me.Basic), problem); err != nil {
		return err
	}
	s.lineQuota(ctx, a)
	return nil
}

func (s *Server) lineQuota(ctx context.Context, a *metaAccount) {
	var q struct {
		Type  string `json:"type"`
		Value int    `json:"value"`
	}
	var u struct {
		Total int `json:"totalUsage"`
	}
	if s.line(ctx, a.Token, "GET", "/v2/bot/message/quota", nil, &q) == nil && s.line(ctx, a.Token, "GET", "/v2/bot/message/quota/consumption", nil, &u) == nil {
		s.DB.Sys.Exec(ctx, "UPDATE chat_apps SET most=$2,used=$3 WHERE account_id=$1", a.ID, q.Value, u.Total)
	}
}

// ── Viber ──

func (s *Server) viber(ctx context.Context, token, method string, in M, out any) error {
	code, b, err := s.botCall(ctx, "Viber", "POST", s.botURL("viber", "https://chatapi.viber.com")+"/pa/"+method, map[string]string{"X-Viber-Auth-Token": token}, in)
	if err != nil {
		return err
	}
	var e struct {
		Status int    `json:"status"`
		Text   string `json:"status_message"`
	}
	if code != 200 || json.Unmarshal(b, &e) != nil {
		return &botErr{"Viber", max(code, 400), first(e.Text, http.StatusText(code))}
	}
	if e.Status != 0 { // Viber says "200" to everything and has numbers of its own
		n := map[int]int{1: 400, 2: 401, 5: 410, 6: 410, 8: 400, 12: 429}[e.Status]
		if n == 0 {
			n = 400
		}
		return &botErr{"Viber", n, first(e.Text, "error "+fmt.Sprint(e.Status))}
	}
	if out != nil && json.Unmarshal(b, out) != nil {
		return &botErr{"Viber", 502, "the answer was not readable"}
	}
	return nil
}

// viberKey is one button in the grid of Viber, which has six columns.
func viberKey(b M, wide int) M {
	t := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(cutRunes(txt(b["title"]), 200))
	k := M{"Columns": wide, "Rows": 1, "Text": t, "TextSize": "regular", "TextHAlign": "center", "TextVAlign": "middle", "BgColor": "#EEF1F6"}
	if u := txt(b["url"]); httpAddr.MatchString(u) {
		k["ActionType"], k["ActionBody"], k["Silent"] = "open-url", u, true
	} else if p := txt(b["payload"]); p != "" {
		k["ActionType"], k["ActionBody"] = "reply", "p:"+p
	} else {
		return nil
	}
	return k
}

func viberKeys(l []M) M {
	out := []M{}
	for _, b := range l {
		if k := viberKey(b, 6); k != nil && len(out) < 24 {
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return M{"Type": "keyboard", "DefaultHeight": false, "Buttons": out}
}

func (s *Server) viberSay(ctx context.Context, a *metaAccount, c *conv, m M) (string, error) {
	p, _ := s.partOf(ctx, a.Company, m)
	var sender string
	s.DB.Sys.QueryRow(ctx, "SELECT coalesce(nullif(sender,''),name) FROM chat_apps WHERE account_id=$1", a.ID).Scan(&sender)
	var l []M
	switch {
	case m["share"] != nil: // the button that shares the phone number
		l = append(l, M{"type": "text", "text": p.text, "keyboard": M{"Type": "keyboard", "DefaultHeight": false, "Buttons": []M{{"Columns": 6, "Rows": 1, "ActionType": "share-phone", "ActionBody": "phone", "Text": txt(m["share"]), "TextSize": "regular", "BgColor": "#EEF1F6"}}}})
	case p.kind != "":
		var size int64
		name := "file"
		if p.file != nil {
			name = p.file.name
			if i, err := os.Stat(p.file.path); err == nil {
				size = i.Size()
			}
		}
		switch {
		case p.kind == "image" && size <= 1<<20 && (p.file == nil || p.file.mime == "image/jpeg"):
			l = append(l, M{"type": "picture", "text": "", "media": p.url})
		case p.kind == "video" && size > 0 && size <= 26<<20:
			l = append(l, M{"type": "video", "media": p.url, "size": size})
		case size > 0 && size <= 50<<20:
			l = append(l, M{"type": "file", "media": p.url, "size": size, "file_name": cutRunes(name, 250)})
		default:
			l = append(l, M{"type": "url", "media": p.url})
		}
	case len(p.cards) > 0:
		for _, e := range p.cards[:min(len(p.cards), 6)] {
			text, keys := strings.TrimSpace(txt(e["title"])+"\n"+txt(e["subtitle"])), viberKeys(objs(e["buttons"]))
			x := M{"type": "text", "text": cutRunes(text, 6900)}
			if u := txt(e["image_url"]); u != "" {
				x = M{"type": "picture", "text": cutRunes(text, 760), "media": u}
			}
			if keys != nil {
				x["keyboard"] = keys
			}
			l = append(l, x)
		}
		if len(p.cards) > 1 { // Viber shows only the buttons of the last message, so that one gets all of them
			all := []M{}
			for _, e := range p.cards[:min(len(p.cards), 6)] {
				for _, b := range objs(e["buttons"]) {
					all = append(all, M{"title": txt(b["title"]) + ": " + cutRunes(txt(e["title"]), 60), "payload": b["payload"], "url": b["url"]})
				}
			}
			for _, x := range l {
				delete(x, "keyboard")
			}
			if keys := viberKeys(all); keys != nil {
				l[len(l)-1]["keyboard"] = keys
			}
		}
	default:
		for _, t := range split(p.text, 6900) {
			l = append(l, M{"type": "text", "text": t})
		}
		if keys := viberKeys(append(slices.Clone(p.quick), p.buttons...)); keys != nil && len(l) > 0 {
			l[len(l)-1]["keyboard"] = keys
		}
	}
	if len(l) == 0 {
		return "", bad("There is nothing to send.")
	}
	var out struct {
		Token json.Number `json:"message_token"`
	}
	for _, x := range l {
		x["receiver"], x["min_api_version"], x["sender"] = c.peer, 7, M{"name": cutRunes(sender, 28)}
		if err := s.viber(ctx, a.Token, "send_message", x, &out); err != nil {
			return "", s.botFailed(ctx, a, c, err)
		}
	}
	ext := "viber-" + out.Token.String()
	return ext, s.keepSent(ctx, a, ext, m)
}

type viberUser struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Lang string `json:"language"`
}

func (s *Server) viberHook(w http.ResponseWriter, r *http.Request) error {
	a, err := s.account(r.Context(), "a.public_id=$1 AND a.channel='viber'", r.PathValue("public"))
	if err != nil {
		return notFound()
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 5<<20))
	if err != nil {
		return bad("This is too much.")
	}
	h := hmac.New(sha256.New, []byte(a.Token))
	h.Write(b)
	if a.Token == "" || !secure.Equal(strings.ToLower(r.Header.Get("X-Viber-Content-Signature")), hex.EncodeToString(h.Sum(nil))) {
		return &Err{401, "bad_signature", "The signature does not match.", ""}
	}
	var in struct {
		Event   string      `json:"event"`
		Token   json.Number `json:"message_token"`
		UserID  string      `json:"user_id"`
		Desc    string      `json:"desc"`
		Context string      `json:"context"`
		Sub     bool        `json:"subscribed"`
		User    viberUser   `json:"user"`
		Sender  viberUser   `json:"sender"`
		Message struct {
			Type, Text, Media string
			File              string `json:"file_name"`
			Location          struct {
				Lat json.Number `json:"lat"`
				Lon json.Number `json:"lon"`
			} `json:"location"`
			Contact struct {
				Name  string `json:"name"`
				Phone string `json:"phone_number"`
			} `json:"contact"`
		} `json:"message"`
	}
	if json.Unmarshal(b, &in) != nil {
		return bad("The request is not valid JSON.")
	}
	ctx, stop := context.WithTimeout(context.WithoutCancel(r.Context()), 50*time.Second)
	defer stop()
	s.DB.Sys.Exec(ctx, "UPDATE chat_apps SET seen_at=now() WHERE account_id=$1", a.ID)
	ok := func() error { writeJSON(w, 200, M{"status": 0}); return nil }
	if !a.Enabled {
		return ok()
	}
	ext := "viber-in-" + in.Token.String()
	person := func(u viberUser) (int64, string, error) {
		return s.botPerson(ctx, a, u.ID, func() (M, string) { return M{"lang": u.Lang}, u.Name })
	}
	switch in.Event {
	case "delivered":
		s.messageStatus(ctx, a.Company, "viber-"+in.Token.String(), "delivered", "")
	case "seen":
		s.messageStatus(ctx, a.Company, "viber-"+in.Token.String(), "read", "")
	case "failed":
		s.messageStatus(ctx, a.Company, "viber-"+in.Token.String(), "failed", cutRunes(first(in.Desc, "Viber could not deliver it."), 300))
	case "unsubscribed":
		s.appGone(ctx, a, in.UserID)
	case "subscribed", "conversation_started":
		if !ownPeer.MatchString(in.User.ID) {
			break
		}
		conv, name, err := person(in.User)
		if err != nil {
			return err
		}
		media := M{"start": true, "payload": "/start"}
		if regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`).MatchString(in.Context) {
			media["ref"] = in.Context
			if strings.HasPrefix(in.Context, "k") {
				s.appContact(ctx, a, conv, in.Context)
			}
		}
		if in.Event == "subscribed" { // the chat is open already, this only makes it lasting
			return ok()
		}
		if err = s.receive(ctx, a, "dm", in.User.ID, name, "in", "text", "Started the chat", ext, media, nil); err != nil {
			return err
		}
	case "message":
		if !ownPeer.MatchString(in.Sender.ID) {
			break
		}
		conv, name, err := person(in.Sender)
		if err != nil {
			return err
		}
		m := in.Message
		kind, text, media := "text", m.Text, M{}
		switch m.Type {
		case "text":
			if p, yes := strings.CutPrefix(text, "p:"); yes { // what a button sends
				title := s.pressedOf(ctx, conv, p)
				if title == "" {
					return ok()
				}
				kind, text, media = "button", title, M{"payload": p}
			}
		case "picture", "video", "file":
			kind, media = s.botFile(ctx, a, ext, m.File, M{"url": m.Media})
		case "url":
			text = strings.TrimSpace(text + "\n" + m.Media)
		case "location":
			lat, _ := m.Location.Lat.Float64()
			lng, _ := m.Location.Lon.Float64()
			kind, text, media = "location", fmt.Sprintf("%f, %f", lat, lng), M{"lat": lat, "lng": lng}
		case "contact":
			kind, text = "contacts", strings.TrimSpace(m.Contact.Name+" "+plus(digitsOnly.ReplaceAllString(m.Contact.Phone, "")))
			// The button that shares the own number sends a card without a name. We ask for it and get it right after, but Viber does
			// not vouch for it, so the team sees the number and orders stay hidden.
			if n := NormPhone(m.Contact.Phone, s.countryOf(ctx, a.Company)); len(n) >= 7 && len(n) <= 15 {
				s.DB.Sys.Exec(ctx, "UPDATE chat_app_people SET phone=$2 WHERE conversation_id=$1 AND NOT proved AND asked_at>now()-interval '1 day'", conv, n)
			}
		case "sticker":
			text = "Sticker"
			if m.Media != "" && strings.HasPrefix(m.Media, "http") {
				kind, media = s.botFile(ctx, a, ext, "Sticker.png", M{"url": m.Media})
				text = ""
			}
		default:
			kind, text = "unsupported", "This message can only be read in Viber itself."
		}
		s.appCame(ctx, conv, "replied_at")
		if err = s.receive(ctx, a, "dm", in.Sender.ID, name, "in", kind, text, ext, media, nil); err != nil {
			return err
		}
		var ask bool
		if kind != "contacts" && s.DB.Sys.QueryRow(ctx, "SELECT t.ask_phone='first' AND p.phone='' AND p.asked_at IS NULL FROM chat_app_people p JOIN chat_apps t ON t.id=p.app_id WHERE p.conversation_id=$1", conv).Scan(&ask) == nil && ask {
			if err = s.askPhone(ctx, a, conv); err != nil {
				slog.Warn("Viber: phone number", "err", err)
			}
		}
	}
	return ok()
}

// viberConnect checks the token and tells Viber our address, which it tries at once.
func (s *Server) viberConnect(ctx context.Context, a *metaAccount, public string) error {
	var me struct {
		ID, Name, URI string
	}
	if err := s.viber(ctx, a.Token, "get_account_info", M{}, &me); err != nil {
		var e *botErr
		if errors.As(err, &e) && e.Code == 401 {
			return badField("token", "Viber does not know this token. Copy it again from the Viber Admin Panel.")
		}
		return s.botFailed(ctx, a, nil, err)
	}
	info, _ := json.Marshal(M{"username": me.URI, "display_name": me.Name})
	if _, err := s.DB.Sys.Exec(ctx, "UPDATE meta_accounts SET external_id=$2,info=$3,info_at=now() WHERE id=$1", a.ID, me.ID, info); dup(err) {
		return badField("token", "This bot is connected already, here or in another company. One bot can serve one Inbox.")
	} else if err != nil {
		return err
	}
	to := s.Cfg.PublicURL + "/hooks/viber/" + public
	if !strings.HasPrefix(to, "https://") && s.Cfg.ChatTestHost == "" {
		return conflict("Viber can only reach an address with https://. Run Switchyard on a domain with a certificate first.")
	}
	if err := s.viber(ctx, a.Token, "set_webhook", M{"url": to, "event_types": []string{"delivered", "seen", "failed", "subscribed", "unsubscribed", "conversation_started"}, "send_name": true, "send_photo": false}, nil); err != nil {
		var e *botErr
		if errors.As(err, &e) && e.Code == 400 {
			return conflict("Viber cannot reach us: " + cutRunes(e.Text, 200) + ".")
		}
		return s.botFailed(ctx, a, nil, err)
	}
	_, err := s.DB.Sys.Exec(ctx, "UPDATE chat_apps SET username=$2,pull=false,state='on',problem='',fails=0,checked_at=now() WHERE account_id=$1", a.ID, me.URI)
	return err
}

// ── both ──

// botConnect makes the connection, whatever the app.
func (s *Server) botConnect(ctx context.Context, a *metaAccount, public string) error {
	switch a.Channel {
	case "line":
		return s.lineConnect(ctx, a, public)
	case "viber":
		return s.viberConnect(ctx, a, public)
	}
	return s.tgConnect(ctx, a, public)
}

// botOff tells the app that nobody listens any more.
func (s *Server) botOff(ctx context.Context, a *metaAccount) {
	switch {
	case a.Token == "":
	case a.Channel == "telegram":
		s.tg(ctx, a.Token, "deleteWebhook", M{}, nil)
	case a.Channel == "viber":
		s.viber(ctx, a.Token, "set_webhook", M{"url": ""}, nil)
	} // LINE cannot be told. It gets "all right" from us, and nothing is kept
}

// botWatch looks once a day whether LINE and Viber still accept the token, and how many messages are left at LINE.
func (s *Server) botWatch(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT account_id FROM chat_apps WHERE kind IN ('line','viber') AND enabled AND state='on' AND checked_at<now()-interval '1 day' LIMIT 50")
	if err != nil {
		slog.Error("chat apps", "err", err)
		return
	}
	list, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, n := range list {
		a, err := s.account(ctx, "a.id=$1", n)
		if db.NotFound(err) {
			continue
		}
		if a.Channel == "line" {
			err = s.line(ctx, a.Token, "GET", "/v2/bot/info", nil, nil)
			s.lineQuota(ctx, a)
		} else {
			err = s.viber(ctx, a.Token, "get_account_info", M{}, nil)
		}
		if err != nil {
			s.botFailed(ctx, a, nil, err)
			continue
		}
		s.DB.Sys.Exec(ctx, "UPDATE chat_apps SET checked_at=now() WHERE account_id=$1", n)
	}
}

func botResources(about string, gone func(*hook) error, long func(*hook, string, int) error) {
	make := func(kind, label, one, empty string, fields []Field) {
		define(&Resource{Name: kind + "_accounts", Module: appsMod, Label: label, One: one, Table: "chat_apps", Where: "t.kind='" + kind + "'", Put: map[string]any{"kind": kind}, View: "inbox.view", Edit: "chatapps.edit", Search: []string{"name", "username"}, Order: "t.name", Empty: empty,
			Extra:  about + ",t.username,t.most,t.used,(SELECT count(*) FROM chat_app_people p WHERE p.app_id=t.id) AS people,(SELECT count(*) FROM chat_app_people p WHERE p.app_id=t.id AND p.gone_at IS NOT NULL) AS stopped",
			Fields: fields,
			Before: func(h *hook) error {
				for _, k := range []string{"token", "secret"} {
					if v, ok := h.Vals[k].(string); ok {
						h.Vals[k] = strings.TrimSpace(v)
					}
				}
				if h.New && h.str("token") == "" {
					return badField("token", "Enter the token.")
				}
				if h.New && kind == "line" && !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(h.str("secret")) {
					return badField("secret", "The channel secret has 32 letters and digits. It is under “Basic settings” of the channel.")
				}
				if utf8.RuneCountInString(h.str("sender")) > 28 {
					return badField("sender", "Viber shows at most 28 letters.")
				}
				for k, n := range map[string]int{"start_text": 1000, "ask_text": 300, "ask_button": 40, "ask_thanks": 300} {
					if err := long(h, k, n); err != nil {
						return err
					}
				}
				return nil
			},
			After: appSaved, Remove: gone, Done: botDone})
	}
	make("line", "LINE accounts", "LINE account", "Connect your LINE Official Account, and what people write there lands in your Inbox.", []Field{f("name", "Name", "text").R().L(),
		f("token", "Channel access token", "secret").H("LINE Developers Console, your channel, Messaging API: issue a long-lived one."), f("secret", "Channel secret", "secret").H("In the same place under Basic settings."), f("enabled", "On", "bool").D(true).L(),
		f("start_text", "First answer", "long").D("Hello {{name}}! How can we help you?").H("Comes when somebody adds you as a friend. Without it, your automatic answers and the AI begin.")})
	make("viber", "Viber bots", "Viber bot", "Connect your Viber bot, and what people write to it lands in your Inbox.", []Field{f("name", "Name", "text").R().L(),
		f("token", "Token of the bot", "secret").H("From the Viber Admin Panel, Edit info."), f("sender", "Name that people see", "text").H("At most 28 letters. Empty: the name above."), f("enabled", "On", "bool").D(true).L(),
		f("start_text", "First answer", "long").D("Hello {{name}}! How can we help you?").H("Comes when somebody opens the chat. Without it, your automatic answers and the AI begin."),
		f("ask_phone", "Ask for the phone number", "enum").E("no", "may", "first").D("may"), f("ask_text", "Words of the question", "text").D("Share your phone number, so we find your orders."), f("ask_button", "Words on the button", "text").D("Share my number")})
}

// botDone connects after the row is there, so a problem is shown on the page and can be tried again.
func botDone(h *hook) error {
	if h.Vals == nil {
		return nil
	}
	ctx := context.WithoutCancel(h.R.Context())
	var public string
	a, err := h.S.account(ctx, "a.id=(SELECT account_id FROM chat_apps WHERE id=$1)", h.Row)
	if err != nil {
		return err
	}
	h.S.DB.Sys.QueryRow(ctx, "SELECT public_id FROM meta_accounts WHERE id=$1", a.ID).Scan(&public)
	if _, ok := h.Vals["enabled"]; ok && !a.Enabled {
		h.S.botOff(ctx, a)
		return nil
	}
	if err = h.S.botConnect(ctx, a, public); err != nil {
		h.S.appState(ctx, a.ID, err.Error())
	}
	return nil
}
