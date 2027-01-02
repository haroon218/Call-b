package api

import (
	"context"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/golang-jwt/jwt/v5"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/safe"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// RCS is what follows SMS: the same messages app of the phone, with the name and logo of the company, pictures, buttons, and "read".
// A text goes as RCS where the phone can show it, and as SMS everywhere else, so nobody has to choose. The sender is an agent of the
// company at Google, or any other service that takes messages in the format of Google.

type rcsRich struct {
	Title   string      `json:"title,omitempty"`
	Image   string      `json:"image,omitempty"`
	Buttons []rcsButton `json:"buttons,omitempty"`
}

type rcsButton struct {
	Title string `json:"title"`
	URL   string `json:"url,omitempty"`
	Call  string `json:"call,omitempty"`
}

func (r *rcsRich) empty() bool {
	return r == nil || r.Title == "" && r.Image == "" && len(r.Buttons) == 0
}

func (r *rcsRich) check(text string) error {
	if r.empty() {
		return nil
	}
	if utf8.RuneCountInString(r.Title) > 200 {
		return badField("content", "The title has at most 200 letters.")
	}
	if r.Image != "" && !strings.HasPrefix(r.Image, "/m/") && !httpAddr.MatchString(r.Image) {
		return badField("content", "The address of the picture starts with https://")
	}
	if len(r.Buttons) > 4 {
		return badField("content", "A message has at most four buttons.")
	}
	for _, b := range r.Buttons {
		if n := utf8.RuneCountInString(strings.TrimSpace(b.Title)); n == 0 || n > 25 {
			return badField("content", "The words on a button have 1 to 25 letters.")
		}
		if b.URL != "" && !okLink.MatchString(strings.TrimSpace(b.URL)) {
			return badField("content", "The address of a button starts with https://")
		}
		if b.URL != "" && b.Call != "" {
			return badField("content", "A button opens a page or calls a number, not both.")
		}
	}
	if (r.Title != "" || r.Image != "") && utf8.RuneCountInString(text) > 2000 {
		return badField("content", "Below a picture or title, the text has at most 2000 letters.")
	}
	return nil
}

// plain adds what the buttons say to the text, for phones that only show SMS.
func (r *rcsRich) plain(text string) string {
	if r == nil {
		return text
	}
	for _, b := range r.Buttons {
		switch {
		case b.URL != "" && !strings.Contains(text, b.URL):
			text += "\n" + b.Title + ": " + b.URL
		case b.Call != "" && !strings.Contains(text, b.Call):
			text += "\n" + b.Title + ": " + b.Call
		}
	}
	return text
}

func rcsSuggest(title, payload, link, call string) M {
	t := cutRunes(strings.TrimSpace(title), 25)
	if t == "" {
		return nil
	}
	back := cutRunes(first(payload, title), 500)
	switch {
	case link != "":
		return M{"action": M{"text": t, "postbackData": back, "openUrlAction": M{"url": link}}}
	case call != "":
		return M{"action": M{"text": t, "postbackData": back, "dialAction": M{"phoneNumber": call}}}
	}
	return M{"reply": M{"text": t, "postbackData": back}}
}

// message writes it in the format of Google.
func (r *rcsRich) message(text, public string) M {
	l := []M{}
	for _, b := range r.Buttons {
		call := b.Call
		if call != "" {
			call = "+" + digitsOnly.ReplaceAllString(call, "")
		}
		if x := rcsSuggest(b.Title, b.Title, b.URL, call); x != nil {
			l = append(l, x)
		}
	}
	if r.Title == "" && r.Image == "" {
		return rcsText(text, l)
	}
	return rcsCard(r.Title, text, r.Image, public, l)
}

func rcsText(text string, l []M) M {
	m := M{"text": cutRunes(text, 3072)}
	if len(l) > 0 {
		m["suggestions"] = l[:min(len(l), 11)]
	}
	return m
}

func rcsInside(title, text, image, public string, l []M) M {
	in := M{}
	if title != "" {
		in["title"] = cutRunes(title, 200)
	}
	if text != "" {
		in["description"] = cutRunes(text, 2000)
	}
	if image != "" {
		if strings.HasPrefix(image, "/m/") {
			image = public + image
		}
		in["media"] = M{"height": "MEDIUM", "contentInfo": M{"fileUrl": image}}
	}
	if len(l) > 0 {
		in["suggestions"] = l[:min(len(l), 4)]
	}
	return in
}

func rcsCard(title, text, image, public string, l []M) M {
	m := M{"richCard": M{"standaloneCard": M{"cardOrientation": "VERTICAL", "cardContent": rcsInside(title, text, image, public, l)}}}
	if len(l) > 4 {
		m["suggestions"] = l[4:min(len(l), 15)]
	}
	return m
}

// rcsWire turns a message of the Inbox into one for RCS. Nil is nothing that SMS cannot show as well.
func rcsWire(m M, public string) M {
	b, _ := json.Marshal(m)
	var x M
	json.Unmarshal(b, &x)
	buttons := func(l []M) (out []M) {
		for _, b := range l {
			if s := rcsSuggest(txt(b["title"]), txt(b["title"]), txt(b["url"]), ""); s != nil {
				out = append(out, s)
			}
		}
		return
	}
	if q := objs(x["quick_replies"]); len(q) > 0 {
		return rcsText(txt(x["text"]), buttons(q))
	}
	at, ok := x["attachment"].(map[string]any)
	if !ok {
		return nil
	}
	p, _ := at["payload"].(map[string]any)
	if txt(at["type"]) != "template" {
		return M{"contentInfo": M{"fileUrl": txt(p["url"])}}
	}
	l := objs(p["elements"])
	switch {
	case len(l) == 0:
		return rcsText(txt(p["text"]), buttons(objs(p["buttons"])))
	case len(l) == 1:
		return rcsCard(txt(l[0]["title"]), txt(l[0]["subtitle"]), txt(l[0]["image_url"]), public, buttons(objs(l[0]["buttons"])))
	}
	cards := []M{}
	for _, e := range l[:min(len(l), 10)] {
		cards = append(cards, rcsInside(txt(e["title"]), txt(e["subtitle"]), txt(e["image_url"]), public, buttons(objs(e["buttons"]))))
	}
	return M{"richCard": M{"carouselCard": M{"cardWidth": "MEDIUM", "cardContents": cards}}}
}

// ── senders ──

type rcsSender struct {
	ID, Company              int64
	Kind, Agent, Region, Enc string
	Recipe                   string
	Wait                     int
	Hook                     string
	Name                     string
}

const rcsCols = "SELECT id,company_id,kind,agent,region,credentials_enc,recipe::text,wait_min,hook,name FROM rcs_senders "

func (s *Server) rcsSenderOf(ctx context.Context, where string, args ...any) (*rcsSender, error) {
	rows, err := s.DB.Sys.Query(ctx, rcsCols+"WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectOneRow(rows, pgx.RowToAddrOfStructByPos[rcsSender])
}

// rcsFor says which sender a text of a company goes through, if it goes as RCS at all.
func (s *Server) rcsFor(ctx context.Context, company int64, rich bool) int64 {
	var id int64
	s.DB.Sys.QueryRow(ctx, "SELECT id FROM rcs_senders WHERE company_id=$1 AND enabled AND (use='all' OR $2) ORDER BY main DESC,id LIMIT 1", company, rich).Scan(&id)
	return id
}

type googleKey struct {
	Type  string `json:"type"`
	Email string `json:"client_email"`
	Key   string `json:"private_key"`
	KeyID string `json:"private_key_id"`
	key   *rsa.PrivateKey
}

func readGoogleKey(t string) (*googleKey, error) {
	var k googleKey
	if json.Unmarshal([]byte(t), &k) != nil || k.Type != "service_account" || k.Email == "" {
		return nil, errors.New("this is not the key file of a service account")
	}
	var err error
	if k.key, err = jwt.ParseRSAPrivateKeyFromPEM([]byte(k.Key)); err != nil {
		return nil, errors.New("the private key in the file cannot be read")
	}
	return &k, nil
}

var rcsTokens struct {
	sync.Mutex
	m map[string]rcsToken
}

type rcsToken struct {
	token string
	until time.Time
}

const rcsScope = "https://www.googleapis.com/auth/rcsbusinessmessaging"

// rcsAuth gets a pass from Google, which works for an hour.
func (s *Server) rcsAuth(ctx context.Context, v *rcsSender) (string, error) {
	h := sha512.Sum512([]byte(v.Enc))
	id := string(h[:])
	rcsTokens.Lock()
	t, ok := rcsTokens.m[id]
	rcsTokens.Unlock()
	if ok && time.Until(t.until) > 2*time.Minute {
		return t.token, nil
	}
	raw, err := s.Box.Open(v.Enc)
	if err != nil {
		return "", &botErr{"Google", 401, "the key could not be read. Enter it again"}
	}
	k, err := readGoogleKey(raw)
	if err != nil {
		return "", &botErr{"Google", 401, err.Error()}
	}
	now := time.Now()
	j := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": k.Email, "scope": rcsScope, "aud": "https://oauth2.googleapis.com/token", "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
	j.Header["kid"] = k.KeyID
	signed, err := j.SignedString(k.key)
	if err != nil {
		return "", err
	}
	r, err := http.NewRequestWithContext(ctx, "POST", s.botURL("google", "https://oauth2.googleapis.com")+"/token", strings.NewReader(url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {signed}}.Encode()))
	if err != nil {
		return "", err
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := s.graph.Do(r)
	if err != nil {
		return "", &botErr{"Google", 0, "no answer"}
	}
	defer res.Body.Close()
	var out struct {
		Token string `json:"access_token"`
		In    int    `json:"expires_in"`
		Error string `json:"error"`
		Say   string `json:"error_description"`
	}
	json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&out)
	if out.Token == "" {
		return "", &botErr{"Google", map[bool]int{true: 401, false: 502}[res.StatusCode < 500], first(out.Say, out.Error, "no pass for this key")}
	}
	rcsTokens.Lock()
	if rcsTokens.m == nil {
		rcsTokens.m = map[string]rcsToken{}
	}
	rcsTokens.m[id] = rcsToken{out.Token, now.Add(time.Duration(out.In) * time.Second)}
	rcsTokens.Unlock()
	return out.Token, nil
}

// rcsCall talks to the agent at Google.
func (s *Server) rcsCall(ctx context.Context, v *rcsSender, method, path string, q url.Values, in any, out any) error {
	token, err := s.rcsAuth(ctx, v)
	if err != nil {
		return err
	}
	if q == nil {
		q = url.Values{}
	}
	q.Set("agentId", v.Agent)
	code, b, err := s.botCall(ctx, "Google", method, s.botURL("rcs", "https://"+v.Region+"-rcsbusinessmessaging.googleapis.com")+path+"?"+q.Encode(), map[string]string{"Authorization": "Bearer " + token}, in)
	if err != nil {
		return err
	}
	if code < 200 || code > 299 {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		json.Unmarshal(b, &e)
		return &botErr{"Google", code, first(e.Error.Message, http.StatusText(code))}
	}
	if out != nil && len(b) > 0 {
		json.Unmarshal(b, out)
	}
	return nil
}

func rcsCode(err error) int {
	var e *botErr
	if errors.As(err, &e) {
		return e.Code
	}
	var w *webErr
	if errors.As(err, &w) {
		return w.code
	}
	return -1
}

// rcsSay is the problem in words for the panel.
func rcsSay(err error) string {
	var e *botErr
	if !errors.As(err, &e) {
		return upper(shortErr(err))
	}
	switch e.Code {
	case 401:
		return "Google does not accept the key: " + e.Text
	case 403:
		return "The service account may not use this agent: " + e.Text
	}
	return e.App + " said: " + cutRunes(e.Text, 250)
}

// ── sending ──

type waitingRCS struct {
	ID, Company, Sender int64
	Service             *int64
	Phone, Text         string
	Rich                string
	Tries               int
	Source              string
}

// rcsTick sends what waits, and takes back what did not reach a phone in time.
func (s *Server) rcsTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `UPDATE sms SET tries=tries+1,next_at=now()+interval '5 minutes' WHERE id=ANY(ARRAY(SELECT m.id FROM sms m JOIN companies c ON c.id=m.company_id AND c.status<>'suspended' WHERE m.way='rcs' AND m.status='pending' AND m.next_at<=now() ORDER BY m.id LIMIT 60 FOR UPDATE OF m SKIP LOCKED))
		RETURNING id,company_id,coalesce(rcs_id,0),service_id,phone,text,coalesce(rich::text,''),tries,source`)
	if err != nil {
		slog.Error("rcs", "err", err)
		return
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[waitingRCS])
	if err != nil {
		slog.Error("rcs", "err", err)
		return
	}
	var wg sync.WaitGroup
	sem, seen := make(chan struct{}, 8), map[int64]bool{}
	for _, m := range list {
		seen[m.Company] = true
		sem <- struct{}{}
		wg.Go(func() { defer safe.Catch(); defer func() { <-sem }(); s.oneRCS(ctx, m) })
	}
	wg.Wait()
	// Google takes back by itself what reached nobody, and says so. When it stays silent, we do it.
	if rows, err = s.DB.Sys.Query(ctx, `SELECT m.id,m.company_id,coalesce(m.rcs_id,0),m.service_id,m.phone,m.text,coalesce(m.external_id,''),m.tries,m.source FROM sms m JOIN rcs_senders v ON v.id=m.rcs_id WHERE m.way='rcs' AND m.direction='out' AND m.status='sent' AND m.service_id IS NOT NULL AND v.wait_min>0 AND m.sent_at<now()-make_interval(mins=>v.wait_min+2) AND m.sent_at>now()-interval '3 days' LIMIT 30`); err != nil {
		slog.Error("rcs", "err", err)
		return
	}
	late, err := pgx.CollectRows(rows, pgx.RowToStructByPos[waitingRCS])
	if err != nil {
		slog.Error("rcs", "err", err)
		return
	}
	for _, m := range late {
		seen[m.Company] = true
		s.rcsLate(ctx, m, m.Rich)
	}
	for c := range seen {
		s.Hub.ToPerm(c, "outreach.view", "sms", M{})
	}
}

// rcsFall lets a text go as SMS after all. Without an SMS service it has failed.
func (s *Server) rcsFall(ctx context.Context, m waitingRCS, why string) {
	if m.Service != nil {
		if t, err := s.DB.Sys.Exec(ctx, "UPDATE sms SET way='sms',status='pending',fell=$2,error='',external_id='',tries=0,next_at=now(),sent_at=NULL WHERE id=$1 AND way='rcs' AND status IN ('pending','sent')", m.ID, cutRunes(why, 200)); err != nil {
			slog.Error("rcs", "err", err)
		} else if t.RowsAffected() > 0 {
			select {
			case s.smsWake <- struct{}{}:
			default:
			}
		}
		return
	}
	why = "It could not go as RCS, and there is no SMS service: " + why
	if t, err := s.DB.Sys.Exec(ctx, "UPDATE sms SET status='failed',error=$2 WHERE id=$1 AND status IN ('pending','sent')", m.ID, cutRunes(why, 300)); err == nil && t.RowsAffected() > 0 {
		s.Emit(m.Company, "sms.failed", M{"sms_id": m.ID, "phone": m.Phone})
		s.messageStatus(ctx, m.Company, "sms-"+itoa(m.ID), "failed", why)
	}
}

func (s *Server) rcsLate(ctx context.Context, m waitingRCS, ext string) {
	v, err := s.rcsSenderOf(ctx, "id=$1", m.Sender)
	if err != nil {
		return
	}
	if v.Kind == "google" {
		if err = s.rcsCall(ctx, v, "DELETE", "/v1/phones/+"+m.Phone+"/agentMessages/"+url.PathEscape(ext), nil, nil, nil); err != nil && rcsCode(err) != 404 {
			slog.Warn("rcs: take back", "company", m.Company, "err", err)
			s.DB.Sys.Exec(ctx, "UPDATE sms SET sent_at=sent_at+interval '5 minutes' WHERE id=$1", m.ID) // later again
			return
		}
	}
	s.rcsFall(ctx, m, fmt.Sprintf("It did not reach the phone within %s.", counted(v.Wait, "minute")))
}

// rcsCan asks whether a phone shows RCS, at most once in a week.
func (s *Server) rcsCan(ctx context.Context, v *rcsSender, phone string) (bool, error) {
	var can bool
	if v.Kind != "google" {
		if s.DB.Sys.QueryRow(ctx, "SELECT can FROM rcs_phones WHERE company_id=$1 AND phone=$2 AND NOT can AND checked_at>now()-interval '7 days'", v.Company, phone).Scan(&can) == nil {
			return false, nil
		}
		return true, nil // other services say it with their answer
	}
	if s.DB.Sys.QueryRow(ctx, "SELECT can FROM rcs_phones WHERE company_id=$1 AND phone=$2 AND checked_at>now()-interval '7 days'", v.Company, phone).Scan(&can) == nil {
		return can, nil
	}
	err := s.rcsCall(ctx, v, "GET", "/v1/phones/+"+phone+"/capabilities", url.Values{"requestId": {uuid4()}}, nil, nil)
	if err != nil && rcsCode(err) != 404 {
		return false, err
	}
	s.rcsKnow(ctx, v.Company, phone, err == nil)
	return err == nil, nil
}

func (s *Server) rcsKnow(ctx context.Context, company int64, phone string, can bool) {
	s.DB.Sys.Exec(ctx, "INSERT INTO rcs_phones(company_id,phone,can) VALUES($1,$2,$3) ON CONFLICT (company_id,phone) DO UPDATE SET can=$3,checked_at=now()", company, phone, can)
}

func (s *Server) rcsHook(hook string) string { return s.Cfg.PublicURL + "/rcs-hook/" + hook }

func (s *Server) oneRCS(ctx context.Context, m waitingRCS) {
	v, err := s.rcsSenderOf(ctx, "id=$1 AND enabled", m.Sender)
	if err != nil {
		s.rcsFall(ctx, m, "The RCS sender is switched off.")
		return
	}
	can, err := s.rcsCan(ctx, v, m.Phone)
	if err == nil && !can {
		s.rcsFall(ctx, m, "This phone shows no RCS.")
		return
	}
	ext := "sy-" + itoa(m.ID) // the same one when we try again, so nobody gets it twice
	if err == nil {
		content := M{}
		if json.Unmarshal([]byte(m.Rich), &content) != nil || len(content) == 0 {
			content = M{"text": m.Text}
		}
		ext, err = s.rcsSend(ctx, v, m.Phone, m.Text, ext, content, map[string]string{"campaign": "PROMOTION", "code": "AUTHENTICATION"}[m.Source])
	}
	if v.Kind == "google" && rcsCode(err) == 409 { // it took the message the first time, only the answer got lost
		err = nil
	}
	switch code := rcsCode(err); {
	case err == nil:
		s.DB.Sys.Exec(ctx, "UPDATE sms SET status=CASE WHEN status='pending' THEN 'sent' ELSE status END,sent_at=now(),error='',external_id=$2 WHERE id=$1", m.ID, ext)
		s.DB.Sys.Exec(ctx, "UPDATE rcs_senders SET last_error='',last_at=now() WHERE id=$1", v.ID)
	case code == 404:
		s.rcsKnow(ctx, v.Company, m.Phone, false)
		s.rcsFall(ctx, m, "This phone shows no RCS.")
	case code >= 400 && code < 500 && code != 408 && code != 429 || m.Tries >= 3:
		slog.Warn("rcs", "company", m.Company, "err", err)
		s.DB.Sys.Exec(ctx, "UPDATE rcs_senders SET last_error=$2 WHERE id=$1", v.ID, cutRunes(rcsSay(err), 300))
		s.changed("rcs_senders", v.Company)
		s.rcsFall(ctx, m, rcsSay(err))
	default:
		s.DB.Sys.Exec(ctx, "UPDATE sms SET error=$2,next_at=now()+make_interval(secs=>$3) WHERE id=$1", m.ID, cutRunes(rcsSay(err), 300), float64(m.Tries*30))
	}
}

func (s *Server) rcsSend(ctx context.Context, v *rcsSender, phone, text, id string, content M, about string) (string, error) {
	if v.Kind == "google" {
		in := M{"contentMessage": content, "messageTrafficType": first(about, "TRANSACTION")}
		if v.Wait > 0 {
			in["ttl"] = fmt.Sprintf("%ds", v.Wait*60)
		}
		return id, s.rcsCall(ctx, v, "POST", "/v1/phones/+"+phone+"/agentMessages", url.Values{"messageId": {id}}, in, nil)
	}
	var r smsRecipe
	json.Unmarshal([]byte(v.Recipe), &r)
	j, _ := json.Marshal(content)
	to := "+" + phone
	if r.Bare {
		to = phone
	}
	// The message is a piece of JSON, and not words in quotation marks.
	body := strings.ReplaceAll(r.Body, `"{{message}}"`, strings.ReplaceAll(string(j), "{{", "{ {"))
	x, err := s.askWeb(ctx, "the RCS service", "", v.Enc, first(r.Method, "POST"), r.URL, body, map[string]string{"to": to, "from": v.Agent, "text": text, "id": id, "hook_url": s.rcsHook(v.Hook)})
	if err != nil {
		return "", err
	}
	if r.State != "" {
		if said := strings.TrimSpace(flow.Pick(x, r.State)); !slices.ContainsFunc(r.Good, func(g string) bool { return strings.EqualFold(g, said) }) {
			return "", &webErr{code: 400, text: "the RCS service refused the message: " + cutRunes(first(said, "no reason given"), 200)}
		}
	}
	return first(cutRunes(flow.Pick(x, r.ID), 200), id), nil
}

// ── what comes back ──

func (s *Server) rcsReport(w http.ResponseWriter, r *http.Request) error {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		return bad("This is too much.")
	}
	ctx, stop := context.WithTimeout(context.WithoutCancel(r.Context()), 50*time.Second)
	defer stop()
	v, err := s.rcsSenderOf(ctx, "hook=$1", r.PathValue("hook"))
	if err != nil {
		return notFound()
	}
	if v.Kind == "other" {
		return s.rcsOther(ctx, w, v, b)
	}
	var token string
	s.DB.Sys.QueryRow(ctx, "SELECT client_token FROM rcs_senders WHERE id=$1", v.ID).Scan(&token)
	var in struct {
		Client  string `json:"clientToken"`
		Secret  string `json:"secret"`
		Message struct {
			Data string `json:"data"`
		} `json:"message"`
	}
	if json.Unmarshal(b, &in) != nil {
		return bad("The request is not valid JSON.")
	}
	if in.Client != "" { // Google asks once whether this address is ours
		if !secure.Equal(in.Client, token) {
			return &Err{401, "bad_token", "The client token does not match.", ""}
		}
		s.DB.Sys.Exec(ctx, "UPDATE rcs_senders SET seen_at=now() WHERE id=$1", v.ID)
		s.changed("rcs_senders", v.Company)
		writeJSON(w, 200, M{"secret": in.Secret})
		return nil
	}
	data, err := base64.StdEncoding.DecodeString(in.Message.Data)
	h := hmac.New(sha512.New, []byte(token))
	h.Write(data)
	if err != nil || !secure.Equal(r.Header.Get("X-Goog-Signature"), base64.StdEncoding.EncodeToString(h.Sum(nil))) {
		return &Err{401, "bad_signature", "The signature does not match.", ""}
	}
	s.DB.Sys.Exec(ctx, "UPDATE rcs_senders SET seen_at=now() WHERE id=$1", v.ID)
	var e struct {
		From    string `json:"senderPhoneNumber"`
		Phone   string `json:"phoneNumber"`
		ID      string `json:"messageId"`
		Event   string `json:"eventType"`
		Text    string `json:"text"`
		Pressed *struct {
			Back string `json:"postbackData"`
			Text string `json:"text"`
			Type string `json:"type"`
		} `json:"suggestionResponse"`
		Location *struct {
			Lat float64 `json:"latitude"`
			Lng float64 `json:"longitude"`
		} `json:"location"`
		File *struct {
			Payload struct {
				Mime string `json:"mimeType"`
				Name string `json:"fileName"`
				URL  string `json:"fileUri"`
			} `json:"payload"`
		} `json:"userFile"`
	}
	if json.Unmarshal(data, &e) != nil {
		return bad("The message is not valid JSON.")
	}
	switch {
	case e.Event != "":
		switch e.Event {
		case "DELIVERED":
			s.rcsState(ctx, v, e.ID, "delivered", "")
		case "READ":
			s.rcsState(ctx, v, e.ID, "read", "")
		case "TTL_EXPIRATION_REVOKED":
			s.rcsState(ctx, v, e.ID, "late", "")
		case "UNSUBSCRIBE": // the button of the messages app does what the word does
			s.rcsIn(ctx, v, e.From, "STOP", e.ID, "", nil)
		case "SUBSCRIBE":
			s.rcsIn(ctx, v, e.From, "START", e.ID, "", nil)
		}
	case e.Pressed != nil:
		if e.Pressed.Type == "ACTION" || e.Pressed.Text == "" { // they opened a page or called. The short link counts the visit
			break
		}
		s.rcsIn(ctx, v, e.From, first(e.Pressed.Back, e.Pressed.Text), e.ID, "", nil)
	case e.Location != nil:
		s.rcsIn(ctx, v, e.From, fmt.Sprintf("%f, %f", e.Location.Lat, e.Location.Lng), e.ID, "location", M{"lat": e.Location.Lat, "lng": e.Location.Lng})
	case e.File != nil:
		kind, media := s.rcsFile(ctx, v.Company, e.File.Payload.Name, e.File.Payload.URL)
		s.rcsIn(ctx, v, e.From, first(e.File.Payload.Name, "A file"), e.ID, kind, media)
	case e.Text != "":
		s.rcsIn(ctx, v, e.From, e.Text, e.ID, "", nil)
	}
	writeJSON(w, 200, M{})
	return nil
}

func (s *Server) rcsFile(ctx context.Context, company int64, name, link string) (string, M) {
	a := &metaAccount{Company: company, Channel: "sms"}
	if !strings.HasPrefix(link, "https://") && s.Cfg.ChatTestHost == "" {
		return "document", M{"name": first(name, "file"), "lost": "This file could not be fetched."}
	}
	return s.botFile(ctx, a, "", name, M{"url": link})
}

// rcsOther reads the reports of another service, with the names that the panel knows.
func (s *Server) rcsOther(ctx context.Context, w http.ResponseWriter, v *rcsSender, b []byte) error {
	var r smsRecipe
	json.Unmarshal([]byte(v.Recipe), &r)
	var x any
	if json.Unmarshal(b, &x) != nil {
		return bad("The request is not valid JSON.")
	}
	pick := func(p string) string {
		for _, p := range strings.Split(p, ",") {
			if p = strings.TrimSpace(p); p != "" {
				if v := flow.Pick(x, p); v != "" {
					return v
				}
			}
		}
		return ""
	}
	s.DB.Sys.Exec(ctx, "UPDATE rcs_senders SET seen_at=now() WHERE id=$1", v.ID)
	theirs := r.In != "" && strings.EqualFold(pick(r.In), r.InIs)
	if state := pick(r.HookState); !theirs && state != "" && pick(r.HookID) != "" {
		is := func(l []string) bool {
			return slices.ContainsFunc(l, func(g string) bool { return strings.EqualFold(g, state) })
		}
		switch {
		case is(r.Read):
			s.rcsState(ctx, v, pick(r.HookID), "read", "")
		case is(r.Delivered):
			s.rcsState(ctx, v, pick(r.HookID), "delivered", "")
		case is(r.Failed):
			s.rcsState(ctx, v, pick(r.HookID), "failed", state)
		}
	} else if text, from := pick(r.Text), pick(r.From); text != "" && from != "" && (theirs || r.In == "") {
		s.rcsIn(ctx, v, from, text, pick(r.HookID), "", nil)
	}
	writeJSON(w, 200, M{})
	return nil
}

func (s *Server) rcsState(ctx context.Context, v *rcsSender, ext, state, why string) {
	var m waitingRCS
	if s.DB.Sys.QueryRow(ctx, "SELECT id,company_id,rcs_id,service_id,phone FROM sms WHERE rcs_id=$1 AND external_id=$2 AND way='rcs' AND direction='out'", v.ID, ext).Scan(&m.ID, &m.Company, &m.Sender, &m.Service, &m.Phone) != nil {
		return
	}
	defer s.Hub.ToPerm(m.Company, "outreach.view", "sms", M{})
	switch state {
	case "late":
		s.rcsFall(ctx, m, fmt.Sprintf("It did not reach the phone within %s.", counted(v.Wait, "minute")))
		return
	case "failed":
		s.rcsKnow(ctx, v.Company, m.Phone, false)
		s.rcsFall(ctx, m, "The RCS service says: "+cutRunes(why, 150))
		return
	}
	var first bool
	if s.DB.Sys.QueryRow(ctx, "UPDATE sms m SET status='delivered',delivered_at=coalesce(m.delivered_at,now()),read_at=CASE WHEN $2 THEN coalesce(m.read_at,now()) ELSE m.read_at END FROM sms o WHERE o.id=m.id AND m.id=$1 RETURNING o.status<>'delivered'", m.ID, state == "read").Scan(&first) != nil {
		return
	}
	if first {
		s.Emit(m.Company, "sms.delivered", M{"sms_id": m.ID, "phone": m.Phone})
	}
	if state == "read" {
		s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET opened_at=coalesce(opened_at,now()) WHERE id=(SELECT person_id FROM sms WHERE id=$1)", m.ID)
	}
	s.messageStatus(ctx, m.Company, "sms-"+itoa(m.ID), state, "")
}

func (s *Server) rcsIn(ctx context.Context, v *rcsSender, from, text, ext, kind string, media M) {
	s.textIn(ctx, inText{Company: v.Company, Sender: v.ID, From: from, Text: text, Ext: ext, Kind: kind, Media: media})
}

// ── the panel ──

func rcsResources() {
	define(&Resource{Name: "rcs_senders", Module: smsMod, Label: "RCS senders", One: "RCS sender", Table: "rcs_senders", View: "outreach.edit", Edit: "outreach.edit", Order: "t.main DESC,t.name", Empty: "Connect your RCS agent, and texts arrive with your name, pictures and buttons. Phones without RCS get an SMS.",
		Extra: "t.last_error,t.last_at,t.seen_at,(t.credentials_enc<>'') AS ready,(SELECT count(*) FROM sms m WHERE m.rcs_id=t.id AND m.way='rcs' AND m.direction='out' AND m.created_at>now()-interval '30 days') AS sent_30d,(SELECT count(*) FROM sms m WHERE m.rcs_id=t.id AND m.way='sms' AND m.direction='out' AND m.created_at>now()-interval '30 days') AS fell_30d",
		Fields: []Field{f("name", "Name", "text").R().L(), f("kind", "Connection", "enum").E("google", "other").D("google").O().L(), f("enabled", "On", "bool").D(true).L(), f("main", "Main sender", "bool").D(false).L(),
			f("agent", "Agent", "text").R().H("The ID of your agent, for example northwind_ab12cd_agent."), f("region", "Region", "enum").E("asia", "europe", "us").D("asia").When("kind=google").H("Where the agent was made."),
			f("credentials", "Key", "secret").H("Google: the whole key file of the service account. Other services: the headers they want, one in each line."), f("recipe", "Request", "json").D(map[string]any{}),
			f("use", "Use it for", "enum").E("all", "rich").D("all").H("Every text, or only texts with a picture or buttons."), f("wait_min", "Minutes until SMS takes over", "int").D(10).B(0, 1440).H("When the phone is off or has no internet. 0: it waits for RCS.")},
		Before: func(h *hook) error {
			kind := h.str("kind")
			if !h.New {
				if err := h.Tx.QueryRow(h.R.Context(), "SELECT kind FROM rcs_senders WHERE id=$1", h.Row).Scan(&kind); err != nil {
					return err
				}
			}
			key := strings.TrimSpace(h.str("credentials"))
			if h.New && key == "" {
				return badField("credentials", "Enter the key.")
			}
			if kind == "google" && key != "" {
				if _, err := readGoogleKey(key); err != nil {
					return badField("credentials", upper(err.Error())+". Copy the whole file, with the brackets { }.")
				}
			}
			if v := strings.TrimSpace(h.str("agent")); v != "" {
				v = strings.TrimSuffix(strings.TrimPrefix(v, "brands/"), "@rbm.goog")
				if kind == "google" && !regexp.MustCompile(`^[A-Za-z0-9_/-]{3,200}$`).MatchString(v) {
					return badField("agent", "This is not the ID of an agent.")
				}
				h.Vals["agent"] = v[strings.LastIndex(v, "/")+1:]
			}
			if h.str("main") == "true" {
				_, err := h.Tx.Exec(h.R.Context(), "UPDATE rcs_senders SET main=false WHERE main AND company_id=$1 AND id<>$2", h.ID.Company, h.Row)
				return err
			}
			return nil
		},
		After: func(h *hook) error {
			var b []byte
			var kind string
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT recipe::text,kind FROM rcs_senders WHERE id=$1", h.Row).Scan(&b, &kind); err != nil || kind == "google" {
				return err
			}
			var r smsRecipe
			if json.Unmarshal(b, &r) != nil {
				return badField("recipe", "The request is not valid.")
			}
			if !strings.Contains(r.Body, `"{{message}}"`) {
				return badField("recipe", `Put "{{message}}" into what is sent. The card with its buttons goes there.`)
			}
			r.Body = strings.Replace(r.Body, `"{{message}}"`, `"{{text}}"`, 1)
			return r.check()
		}})
}

func (s *Server) rcsRoutes() {
	s.public("POST /rcs-hook/{hook}", s.rcsReport)
	h := s.handle
	of := func(r *http.Request, id *Ident) (*rcsSender, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		if !id.moduleOn(smsMod) {
			return nil, forbidden()
		}
		return s.rcsSenderOf(r.Context(), "id=$1 AND company_id=$2", n, id.Company)
	}
	// Who can show RCS, for one number, and a message to try it.
	h("POST /api/rcs-senders/{id}/test", "outreach.edit", func(r *http.Request, id *Ident) (any, error) {
		v, err := of(r, id)
		if err != nil {
			return nil, err
		}
		var in struct{ Phone string }
		if err = body(r, &in); err != nil {
			return nil, err
		}
		phone := NormPhone(in.Phone, s.countryOf(r.Context(), id.Company))
		if len(phone) < 7 || len(phone) > 15 {
			return nil, badField("phone", "Enter your phone number with the country code.")
		}
		if !s.limits.ok("rcstest:"+itoa(id.User), 20, 10*time.Minute) {
			return nil, &Err{429, "slow_down", "That were many tests. Wait some minutes.", ""}
		}
		s.DB.Sys.Exec(r.Context(), "DELETE FROM rcs_phones WHERE company_id=$1 AND phone=$2", id.Company, phone) // a test asks anew
		can, err := s.rcsCan(r.Context(), v, phone)
		if err == nil && !can {
			return M{"can": false, "text": "The key works. This phone shows no RCS, or is not a test device of your agent yet."}, nil
		}
		if err == nil {
			co := s.site(id.Company)
			_, err = s.rcsSend(r.Context(), v, phone, "This is a test.", "test-"+secure.Hex(10), (&rcsRich{Title: "It works", Buttons: []rcsButton{{Title: "Great"}, {Title: "Open our page", URL: co}}}).message("This is how your texts look with RCS.", s.Cfg.PublicURL), "")
		}
		if rcsCode(err) == 404 {
			return M{"can": false, "text": "The key works. This phone shows no RCS, or is not a test device of your agent yet."}, nil
		}
		if err != nil {
			s.DB.Sys.Exec(r.Context(), "UPDATE rcs_senders SET last_error=$2 WHERE id=$1", v.ID, cutRunes(rcsSay(err), 300))
			s.changed("rcs_senders", id.Company)
			return nil, conflict(strings.TrimSuffix(rcsSay(err), ".") + ".")
		}
		s.DB.Sys.Exec(r.Context(), "UPDATE rcs_senders SET last_error='',last_at=now() WHERE id=$1", v.ID)
		s.changed("rcs_senders", id.Company)
		return M{"can": true, "text": "Sent. Look at your phone."}, nil
	})
	h("GET /api/rcs-senders/{id}/setup", "outreach.edit", func(r *http.Request, id *Ident) (any, error) {
		v, err := of(r, id)
		if err != nil {
			return nil, err
		}
		var token string
		s.DB.Sys.QueryRow(r.Context(), "SELECT client_token FROM rcs_senders WHERE id=$1", v.ID).Scan(&token)
		return M{"url": s.rcsHook(v.Hook), "client_token": token}, nil
	})
}
