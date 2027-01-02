package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/ai"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/jackc/pgx/v5"
)

// ── listening and speaking, for voice messages and phone calls ──

const voiceRate = 16000 // samples a second, 16 bit, one channel

type voiceSetup struct {
	m                *aiModel
	price            float64 // for each started minute
	currency         string
	languages, words []string
}

// voiceGate says whether the company may use speech now, and which model does it. job is "hear" or "speak".
func (s *Server) voiceGate(ctx context.Context, company int64, job string, call ...int64) (*voiceSetup, error) {
	var on, module, billing bool
	var balance float64
	var own, us *int64
	v := &voiceSetup{}
	col := map[string]string{"hear": "hear_id", "speak": "speak_id"}[job]
	if err := s.DB.Sys.QueryRow(ctx, "SELECT p.enabled,'ai'=ANY(c.modules) AND c.status<>'suspended',c.billing_on,can_use(c.id)::float8,c.billing_currency,p.voice_price::float8,c.ai_languages,c.ai_words,CASE WHEN c.ai_own THEN c.ai_"+col+" END,p."+col+" FROM companies c,ai_platform p WHERE c.id=$1", company).
		Scan(&on, &module, &billing, &balance, &v.currency, &v.price, &v.languages, &v.words, &own, &us); err != nil {
		return nil, err
	}
	if !on {
		return nil, aiOff("ai_off", "The AI is switched off for the whole platform.")
	}
	if !module {
		return nil, aiOff("ai_module", "The AI assistant is not part of your plan.")
	}
	for _, id := range []*int64{own, us} {
		if id == nil {
			continue
		}
		l, err := s.aiModels(ctx, "m.enabled AND p.enabled AND m.job=$3 AND m.id=$1 AND (m.company_id IS NULL OR m.company_id=$2)", *id, company, job)
		if err != nil {
			return nil, err
		}
		if len(l) > 0 && (l[0].Enc != "" || l[0].Kind == "custom") {
			v.m = &l[0]
			break
		}
	}
	if v.m == nil {
		return nil, aiOff("ai_voice", map[string]string{"hear": "No AI model for listening is chosen yet. The platform owner does that under AI settings.", "speak": "No AI model for speaking is chosen yet. The platform owner does that under AI settings."}[job])
	}
	if !billing || v.m.Company != nil || len(call) > 0 && call[0] != 0 {
		v.price = 0
	}
	if v.price > 0 && balance < v.price {
		return nil, aiOff("ai_balance", "The balance is used up. Top it up to use the AI again.")
	}
	return v, nil
}

// voiceRun carries out one piece of listening or speaking, and writes down what it cost.
func (s *Server) voiceRun(ctx context.Context, j aiJob, v *voiceSetup, fn func(ai.Client) (ai.Usage, float64, float64, error)) error {
	at := time.Now()
	client, err := s.aiClient(deref(v.m.Company), v.m.Kind, v.m.Base, v.m.Header, v.m.Enc)
	var u ai.Usage
	var secs, unit float64 // unit: minutes heard, or millions of characters spoken
	if err == nil {
		u, secs, unit, err = fn(client)
	}
	s.aiSeen(ctx, v.m.Provider, err, false)
	msg, price, cost := "", 0.0, 0.0
	if err != nil {
		msg = cutRunes(err.Error(), 500)
		slog.Warn("AI voice", "company", j.company, "purpose", j.purpose, "service", v.m.Name, "model", v.m.Model, "err", err)
	} else {
		price = v.price * math.Ceil(max(secs, 1)/60)
		if cost = v.m.cost(u); cost == 0 {
			cost = v.m.Unit * unit
		}
	}
	ctx = context.WithoutCancel(ctx)
	if e := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		var n int64
		if err := tx.QueryRow(ctx, "INSERT INTO ai_runs(company_id,purpose,agent_id,conversation_id,user_id,outcome,tools,ms,error,price,currency,model,input,output,cost,provider,model_id,own,seconds,call_id) VALUES($1,$2,(SELECT id FROM ai_agents WHERE id=$3),$4,$5,$6,'{}',$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19) RETURNING id",
			j.company, j.purpose, null(j.agent), null(j.conv), null(j.user), map[bool]string{true: "answered", false: "failed"}[err == nil], time.Since(at).Milliseconds(), msg, price, v.currency, v.m.Model, u.Input, u.Output, cost, v.m.Name, v.m.ID, v.m.Company != nil, secs, null(max(j.call, j.about))).Scan(&n); err != nil {
			return err
		}
		if price > 0 {
			_, err := pbx.Post(ctx, tx, pbx.Entry{Company: j.company, Kind: "ai", Amount: -price, Reference: "AI " + itoa(n), Note: map[string]string{"hear": "AI listened", "speak": "AI spoke"}[j.purpose]})
			return err
		}
		return nil
	}); e != nil {
		slog.Error("AI usage", "err", e)
	}
	return err
}

// hear writes down what is said in a WAV of 16 kHz.
func (s *Server) hear(ctx context.Context, j aiJob, wav []byte) (string, error) {
	j.purpose = "hear"
	v, err := s.voiceGate(ctx, j.company, "hear", j.call)
	if err != nil {
		return "", err
	}
	text := ""
	err = s.voiceRun(ctx, j, v, func(c ai.Client) (ai.Usage, float64, float64, error) {
		secs := float64(len(wav)-44) / (2 * voiceRate)
		h, err := c.Hear(ctx, ai.HearRequest{Model: v.m.Model, WAV: wav, Languages: v.languages, Words: v.words})
		if err != nil {
			return ai.Usage{}, secs, 0, err
		}
		text = h.Text
		return h.Usage, secs, secs / 60, nil
	})
	return cutRunes(strings.TrimSpace(text), 8000), err
}

// speak returns a WAV of 16 kHz.
func (s *Server) speak(ctx context.Context, j aiJob, voice, manner, text string) ([]byte, error) {
	j.purpose = "speak"
	v, err := s.voiceGate(ctx, j.company, "speak", j.call)
	if err != nil {
		return nil, err
	}
	var wav []byte
	err = s.voiceRun(ctx, j, v, func(c ai.Client) (ai.Usage, float64, float64, error) {
		b, err := c.Speak(ctx, ai.SpeakRequest{Model: v.m.Model, Voice: first(voice, v.m.Voice), Text: text, Manner: manner})
		if err != nil && j.call != 0 && voice != "" && v.m.Voice != "" && voice != v.m.Voice && ctx.Err() == nil { // a voice with a wrong name must not end a call
			b, err = c.Speak(ctx, ai.SpeakRequest{Model: v.m.Model, Voice: v.m.Voice, Text: text, Manner: manner})
		}
		if err == nil {
			wav, err = sound(ctx, b, "wav")
		}
		if err != nil {
			return ai.Usage{}, 0, 0, err
		}
		return ai.Usage{}, float64(len(wav)-44) / (2 * voiceRate), float64(len([]rune(text))) / 1e6, nil
	})
	return wav, err
}

// sound changes any recording into "wav" (16 kHz for the AI), "ogg" (a WhatsApp voice message) or "m4a". Recordings longer than 10 minutes are cut.
func sound(ctx context.Context, in []byte, to string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "sy-voice-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	from, out := filepath.Join(dir, "in"), filepath.Join(dir, "out."+to)
	if err = os.WriteFile(from, in, 0o600); err != nil {
		return nil, err
	}
	how := map[string][]string{
		"wav": {"-ar", "16000", "-c:a", "pcm_s16le", "-fflags", "+bitexact"},
		"ogg": {"-ar", "48000", "-c:a", "libopus", "-b:a", "24k", "-application", "voip"},
		"m4a": {"-ar", "44100", "-c:a", "aac", "-b:a", "48k", "-movflags", "+faststart"},
	}[to]
	ctx, stop := context.WithTimeout(ctx, 40*time.Second)
	defer stop()
	args := append(append([]string{"-nostdin", "-v", "error", "-y", "-protocol_whitelist", "file", "-i", from, "-t", "600", "-vn", "-ac", "1", "-map_metadata", "-1"}, how...), out)
	if b, err := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput(); err != nil {
		slog.Warn("sound", "err", err, "out", string(b))
		return nil, errors.New("this recording could not be read")
	}
	b, err := os.ReadFile(out)
	if err == nil && len(b) < 100 {
		err = errors.New("this recording is empty")
	}
	return b, err
}

// soundLength says how many milliseconds a recording has.
func soundLength(ctx context.Context, path string) int64 {
	ctx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	b, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "file", "-show_entries", "format=duration", "-of", "csv=p=0", path).Output()
	if n, e := strconv.ParseFloat(strings.TrimSpace(string(b)), 64); err == nil && e == nil && n > 0 {
		return int64(n * 1000)
	}
	return 10000
}

// ── voice messages ──

var metaFile = regexp.MustCompile(`^https://[^/]*\.(fbsbx|fbcdn|cdninstagram|facebook)\.(com|net)/`)

// recording downloads the voice message that somebody sent.
func (s *Server) recording(ctx context.Context, a *metaAccount, m M) ([]byte, error) {
	var in io.ReadCloser
	mid, _ := m["id"].(string)
	link, _ := m["url"].(string)
	if keepsFiles(a.Channel) {
		f, _, err := s.webFileOf(ctx, a.Company, m)
		if err != nil {
			return nil, err
		}
		in = f
	} else if a.Channel == "telegram" {
		b, _, err := s.tgFileOf(ctx, a, mid)
		if err != nil {
			return nil, err
		}
		in = b
	} else if a.Channel == "whatsapp" && regexp.MustCompile(`^[0-9]+$`).MatchString(mid) {
		b, _, err := s.mediaOpen(ctx, a, mid)
		if err != nil {
			return nil, err
		}
		in = b
	} else if own, _ := url.Parse(s.Cfg.GraphURL); metaFile.MatchString(link) || own != nil && own.Host != "" && strings.HasPrefix(link, own.Scheme+"://"+own.Host+"/") {
		q, err := http.NewRequestWithContext(ctx, "GET", link, nil)
		if err != nil {
			return nil, err
		}
		res, err := s.graph.Do(q)
		if err != nil {
			return nil, errors.New("Meta did not send the recording")
		}
		if res.StatusCode != 200 {
			res.Body.Close()
			return nil, errors.New("Meta did not send the recording. It may be too old")
		}
		in = res.Body
	} else {
		return nil, errors.New("there is no recording")
	}
	defer in.Close()
	b, err := io.ReadAll(io.LimitReader(in, 25<<20+1))
	if err == nil && len(b) > 25<<20 {
		err = errors.New("the recording is too large")
	}
	return b, err
}

// writeOut turns a voice message into text and keeps it. It returns the text, or why there is none.
func (s *Server) writeOut(ctx context.Context, a *metaAccount, j aiJob, msg int64) (string, error) {
	done := make(chan struct{})
	if x, busy := s.hearing.LoadOrStore(msg, done); busy { // somebody else listens to it already
		select {
		case <-x.(chan struct{}):
		case <-ctx.Done():
			return "", ctx.Err()
		}
		var text, why string
		if err := s.DB.Sys.QueryRow(ctx, "SELECT heard,heard_error FROM messages WHERE id=$1 AND company_id=$2", msg, a.Company).Scan(&text, &why); err != nil {
			return "", notFound()
		}
		if text == "" && why != "" {
			return "", errors.New(why)
		}
		return text, nil
	}
	defer func() { s.hearing.Delete(msg); close(done) }()
	var text string
	var media M
	if err := s.DB.Sys.QueryRow(ctx, "SELECT heard,media FROM messages WHERE id=$1 AND company_id=$2 AND kind='audio' AND direction='in'", msg, a.Company).Scan(&text, &media); err != nil {
		return "", notFound()
	}
	if text != "" {
		return text, nil
	}
	b, err := s.recording(ctx, a, media)
	if err == nil {
		b, err = sound(ctx, b, "wav")
	}
	if err == nil {
		text, err = s.hear(ctx, j, b)
	}
	why := ""
	if err != nil {
		why = err.Error()
	} else if text == "" {
		why = "nothing was said"
	}
	if _, e := s.DB.Sys.Exec(context.WithoutCancel(ctx), "UPDATE messages SET heard=$2,heard_error=$3 WHERE id=$1", msg, text, cutRunes(why, 300)); e != nil {
		return "", e
	}
	if text != "" {
		s.DB.Sys.Exec(context.WithoutCancel(ctx), "UPDATE conversations v SET last_text=$2 WHERE id=(SELECT conversation_id FROM messages WHERE id=$1) AND last_text='[audio]' AND $1=(SELECT max(id) FROM messages m WHERE m.conversation_id=v.id)", msg, cutRunes(text, 160))
		s.Emit(a.Company, "message.heard", M{"message_id": msg, "conversation_id": j.conv, "text": text})
	}
	s.Hub.ToPerm(a.Company, "inbox.view", "inbox", M{"id": j.conv, "heard": msg})
	return text, err
}

// listenAll writes out the newest voice messages before the AI answers. It says whether the last message of the customer was spoken.
func (s *Server) listenAll(ctx context.Context, a *metaAccount, j aiJob) bool {
	rows, err := s.DB.Sys.Query(ctx, "SELECT id FROM (SELECT id,kind,heard,heard_error FROM messages WHERE conversation_id=$1 AND direction='in' AND created_at>now()-interval '24 hours' ORDER BY id DESC LIMIT 8) x WHERE kind='audio' AND heard='' AND heard_error='' ORDER BY id", j.conv)
	if err == nil {
		l, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
		for _, m := range l {
			s.writeOut(ctx, a, j, m)
		}
	}
	var kind string
	s.DB.Sys.QueryRow(ctx, "SELECT kind FROM messages WHERE conversation_id=$1 AND direction='in' ORDER BY id DESC LIMIT 1", j.conv).Scan(&kind)
	return kind == "audio"
}

// spoken says whether an answer is good to listen to. Addresses, lists and long texts are better to read.
func spoken(text string) bool {
	return text != "" && len([]rune(text)) <= 700 && !strings.Contains(text, "://") && !strings.Contains(text, "www.") && strings.Count(text, "\n") <= 4
}

var forEyes = regexp.MustCompile(`[*_~` + "`" + `]+|[\x{1F000}-\x{1FAFF}\x{2600}-\x{27BF}\x{FE0F}\x{200D}]`)

// aiVoice answers with a voice message. The words stay in the inbox.
func (s *Server) aiVoice(ctx context.Context, a *metaAccount, c *conv, g *agent, text string, src []byte) error {
	wav, err := s.speak(ctx, aiJob{company: a.Company, agent: g.ID, conv: c.id}, g.Voice, s.manner(g), strings.TrimSpace(forEyes.ReplaceAllString(text, "")))
	if err != nil {
		return err
	}
	to, mime := "ogg", "audio/ogg"
	if a.Channel != "whatsapp" && a.Channel != "telegram" {
		to, mime = "m4a", "audio/mp4"
	}
	b, err := sound(ctx, wav, to)
	if err != nil {
		return err
	}
	f, err := s.keepFile(ctx, a.Company, "voice."+to, mime, b)
	if err != nil {
		return err
	}
	x := content{File: f, Voice: true}
	ext, err := s.say(ctx, a, c, x.build(a.Channel, "")[0], false)
	if err != nil {
		return err
	}
	if err = s.addMessage(ctx, a.Company, c.id, "out", "audio", text, ext, x.media(), nil); err == nil {
		s.DB.Sys.Exec(ctx, "UPDATE messages SET ai=true,sources=$3 WHERE company_id=$1 AND external_id=$2", a.Company, ext, src)
	}
	return err
}

func (s *Server) manner(g *agent) string {
	m := "Speak like a " + map[string]string{"friendly": "friendly", "formal": "polite and formal", "short": "clear and brisk", "warm": "warm and patient"}[g.Tone] + " colleague of customer service, at a natural pace."
	if g.Language != "" {
		m += " The language is " + g.Language + "."
	}
	return m
}

// keepFile stores a file that the software made.
func (s *Server) keepFile(ctx context.Context, company int64, name, mime string, b []byte) (*mediaFile, error) {
	m := &mediaFile{Name: name, Mime: mime, Size: int64(len(b))}
	if err := os.MkdirAll(s.Cfg.MediaDir, 0o750); err != nil {
		return nil, err
	}
	err := s.DB.Tenant(ctx, company, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "INSERT INTO media_files(company_id,name,mime,size,library) VALUES($1,$2,$3,$4,false) RETURNING id,token", company, name, mime, m.Size).Scan(&m.ID, &m.Token); err != nil {
			return err
		}
		return os.WriteFile(s.mediaPath(m.Token), b, 0o640)
	})
	m.URL = s.fileURL(m.Token)
	return m, err
}

// inboxHear is the button "Write out" under a voice message.
func (s *Server) inboxHear(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var acc, conv int64
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), "SELECT v.account_id,v.id FROM messages m JOIN conversations v ON v.id=m.conversation_id WHERE m.id=$1", n).Scan(&acc, &conv)
	}); err != nil {
		return nil, err
	}
	a, err := s.account(r.Context(), "a.id=$1", acc)
	if err != nil {
		return nil, notFound()
	}
	t, err := s.writeOut(r.Context(), a, aiJob{company: id.Company, conv: conv, user: id.User}, n)
	if err != nil {
		return nil, aiErr(err)
	}
	if t == "" {
		return nil, bad("Nothing is said in this recording.")
	}
	return M{"text": t}, nil
}

// ── settings ──

var isoLang = regexp.MustCompile(`^[a-z]{2}$`)

func (s *Server) voiceGet(r *http.Request, id *Ident) (any, error) {
	out, err := M{}, error(nil)
	ctx := r.Context()
	var l, w []string
	if err = s.DB.Sys.QueryRow(ctx, "SELECT ai_languages,ai_words FROM companies WHERE id=$1", id.Company).Scan(&l, &w); err != nil {
		return nil, err
	}
	out["languages"], out["words"] = l, w
	for _, job := range []string{"hear", "speak"} {
		_, err := s.voiceGate(ctx, id.Company, job)
		out[job] = err == nil
		var e *Err
		if errors.As(err, &e) {
			out[job+"_why"] = e.Message
		} else if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Server) voiceSet(r *http.Request, id *Ident) (any, error) {
	var in struct{ Languages, Words []string }
	if err := body(r, &in); err != nil {
		return nil, err
	}
	l, w := []string{}, []string{}
	for _, x := range in.Languages {
		if x = strings.ToLower(strings.TrimSpace(x)); !isoLang.MatchString(x) {
			return nil, badField("languages", "Use the two letters of a language, for example en or ur.")
		} else if !slices.Contains(l, x) {
			l = append(l, x)
		}
	}
	for _, x := range in.Words {
		if x = strings.TrimSpace(x); x != "" && len([]rune(x)) <= 60 && !slices.Contains(w, x) {
			w = append(w, x)
		}
	}
	if len(l) > 8 || len(w) > 100 {
		return nil, bad("Choose up to 8 languages and 100 words.")
	}
	_, err := s.DB.Sys.Exec(r.Context(), "UPDATE companies SET ai_languages=$2,ai_words=$3 WHERE id=$1", id.Company, l, w)
	s.audit(r, id, "changed", "ai_voice", nil, M{"languages": l, "words": len(w)})
	return nil, err
}

// voiceTry speaks a sentence, to choose a voice.
func (s *Server) voiceTry(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Voice string `json:"voice"`
		Text  string `json:"text"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if in.Text = strings.TrimSpace(in.Text); in.Text == "" || len([]rune(in.Text)) > 300 || len(in.Voice) > 100 {
		return nil, badField("text", "Write a sentence of up to 300 characters.")
	}
	wav, err := s.speak(r.Context(), aiJob{company: id.Company, user: id.User}, in.Voice, "", in.Text)
	if err != nil {
		return nil, aiErr(err)
	}
	return fileReply(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/wav")
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(wav))
	}), nil
}

func (s *Server) voiceRoutes() {
	s.handle("GET /api/ai/voice", "ai.edit", s.voiceGet)
	s.handle("PUT /api/ai/voice", "ai.edit", s.voiceSet)
	s.handle("GET /api/ai/voice/names", "ai.edit", func(r *http.Request, id *Ident) (any, error) {
		v, err := s.voiceGate(r.Context(), id.Company, "speak", 1) // a price is no reason to hide the voices
		if err != nil {
			return []ai.VoiceName{}, nil
		}
		return s.voiceNames(r.Context(), v.m.Provider, deref(v.m.Company), v.m.Kind, v.m.Base, v.m.Header, v.m.Enc), nil
	})
	s.handle("POST /api/ai/voice/try", "ai.edit", s.voiceTry)
	s.handle("POST /api/messages/hear/{id}", "ai.use", s.inboxHear)
}

func voiceText(m said) string {
	switch {
	case m.Dir == "out":
		return m.Body
	case m.Heard != "":
		return "[voice message, written down by software, single words may be wrong] " + m.Heard
	}
	return fmt.Sprintf("[a voice message that you could not listen to: %s. Say so in one short sentence and ask the customer to write, or hand over.]", first(m.Fault, "there is no text of it"))
}
