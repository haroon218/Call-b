package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/textproto"
	"net/url"
	"slices"
	"strings"
)

// Services that only listen and speak. They have formats of their own, made after their official libraries.

// VoiceName is a voice that can be chosen.
type VoiceName struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Voices is a service that can list its voices.
type Voices interface {
	Voices(ctx context.Context) ([]VoiceName, error)
}

var errOnlyVoice = &Down{"this service only listens and speaks. Choose a model of another service for the answers"}

// refuse makes an error for people of an answer of the service.
func refuse(err error) error {
	var e *refusal
	if errors.As(err, &e) {
		return status(e.code, e.text)
	}
	return err
}

// tried says whether the service refused the request itself, so that it may work with less.
func tried(err error) bool {
	var e *refusal
	return errors.As(err, &e) && (e.code == 400 || e.code == 422)
}

// fallbacks tries the ways in order, and remembers for the next time which one worked.
func fallbacks[T any](key string, ways int, try func(way int) (T, error)) (T, error) {
	from := 0
	if v, ok := known.Load(key); ok {
		from = min(v.(int), ways-1)
	}
	for w := from; ; w++ {
		out, err := try(w)
		if err == nil {
			if w != from {
				known.Store(key, w)
			}
			return out, nil
		}
		if !tried(err) || w >= ways-1 {
			return out, refuse(err)
		}
	}
}

// ── Deepgram ──

type deepgram struct{ chat }

// Deepgram listens and speaks. Its voices are models: the voice of an agent takes the place of the model.
func Deepgram(a Account) Client {
	a.Base, a.Header, a.Key = strings.TrimRight(a.Base, "/"), "Authorization", "Token "+a.Key
	return &deepgram{chat{a}}
}

func (d *deepgram) Run(context.Context, Request) (*Result, error) { return nil, errOnlyVoice }

func (d *deepgram) Hear(ctx context.Context, q HearRequest) (*Heard, error) {
	// Newer models know "keyterm", older ones "keywords"; some languages are not known to a model, and not every model finds the language itself.
	type way struct{ words, lang string }
	langs := []string{"find", ""}
	if len(q.Languages) == 1 {
		langs = []string{q.Languages[0], "find", ""}
	}
	var ways []way
	for _, l := range langs {
		if len(q.Words) > 0 {
			ways = append(ways, way{"keyterm", l}, way{"keywords", l})
		}
		ways = append(ways, way{"", l})
	}
	return fallbacks(d.Base+"|hear|"+q.Model+"|"+langs[0]+"|"+map[bool]string{true: "words"}[len(q.Words) > 0], len(ways), func(i int) (*Heard, error) {
		v := url.Values{"model": {q.Model}, "smart_format": {"true"}}
		switch l := ways[i].lang; l {
		case "":
		case "find":
			v.Set("detect_language", "true")
		default:
			v.Set("language", l)
		}
		if ways[i].words != "" {
			v[ways[i].words] = q.Words
		}
		raw, _, err := d.send(ctx, "POST", "/listen?"+v.Encode(), "audio/wav", q.WAV, 8<<20)
		if err != nil {
			return nil, err
		}
		var r struct {
			Results *struct {
				Channels []struct {
					Alternatives []struct {
						Transcript string `json:"transcript"`
					} `json:"alternatives"`
				} `json:"channels"`
			} `json:"results"`
		}
		if json.Unmarshal(raw, &r) != nil || r.Results == nil {
			return nil, &Down{"the voice service sent an answer that is not valid. Check its address"}
		}
		out := &Heard{}
		if c := r.Results.Channels; len(c) > 0 && len(c[0].Alternatives) > 0 {
			out.Text = strings.TrimSpace(c[0].Alternatives[0].Transcript)
		}
		return out, nil
	})
}

func (d *deepgram) Speak(ctx context.Context, q SpeakRequest) ([]byte, error) {
	j, _ := json.Marshal(m{"text": q.Text})
	say := func(model string) ([]byte, error) {
		return d.sound(ctx, "/speak?"+url.Values{"model": {model}, "encoding": {"linear16"}, "container": {"wav"}, "sample_rate": {"16000"}}.Encode(), j)
	}
	if q.Voice != "" && q.Voice != q.Model {
		if b, err := say(q.Voice); err == nil || !tried(err) {
			return b, refuse(err)
		}
	}
	b, err := say(q.Model)
	return b, refuse(err)
}

// sound asks for speech.
func (c *chat) sound(ctx context.Context, path string, j []byte) ([]byte, error) {
	b, h, err := c.send(ctx, "POST", path, "application/json", j, 40<<20)
	if err == nil && (len(b) < 100 || strings.HasPrefix(h.Get("Content-Type"), "application/json")) {
		return nil, &Down{"the voice service sent no sound"}
	}
	return b, err
}

func (d *deepgram) list(ctx context.Context) (hear, speak []VoiceName, err error) {
	raw, _, err := d.send(ctx, "GET", "/models", "", nil, 8<<20)
	if err != nil {
		return nil, nil, refuse(err)
	}
	type model struct {
		Name      string   `json:"name"`
		Canonical string   `json:"canonical_name"`
		Languages []string `json:"languages"`
	}
	var r struct{ STT, TTS []model }
	if json.Unmarshal(raw, &r) != nil {
		return nil, nil, &Down{"the voice service did not send a list of models"}
	}
	add := func(in []model, l *[]VoiceName) {
		for _, x := range in {
			if x.Canonical != "" && !slices.ContainsFunc(*l, func(v VoiceName) bool { return v.ID == x.Canonical }) {
				*l = append(*l, VoiceName{x.Canonical, strings.TrimSpace(x.Name + " " + strings.Join(x.Languages[:min(len(x.Languages), 3)], ", "))})
			}
		}
		slices.SortFunc(*l, func(a, b VoiceName) int { return strings.Compare(a.ID, b.ID) })
	}
	add(r.STT, &hear)
	add(r.TTS, &speak)
	return
}

func (d *deepgram) Models(ctx context.Context) ([]string, error) {
	hear, speak, err := d.list(ctx)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, x := range append(hear, speak...) {
		out = append(out, x.ID)
	}
	return out, nil
}

func (d *deepgram) Voices(ctx context.Context) ([]VoiceName, error) {
	_, l, err := d.list(ctx)
	return l, err
}

// ── ElevenLabs ──

type eleven struct{ chat }

func ElevenLabs(a Account) Client {
	a.Base, a.Header = strings.TrimRight(a.Base, "/"), "xi-api-key"
	return &eleven{chat{a}}
}

func (e *eleven) Run(context.Context, Request) (*Result, error) { return nil, errOnlyVoice }

func (e *eleven) Hear(ctx context.Context, q HearRequest) (*Heard, error) {
	return fallbacks(e.Base+"|hear|"+q.Model, 3, func(way int) (*Heard, error) { // all hints, only the language, nothing
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		w.WriteField("model_id", q.Model)
		w.WriteField("tag_audio_events", "false")
		w.WriteField("timestamps_granularity", "none")
		if len(q.Languages) == 1 && way < 2 {
			w.WriteField("language_code", q.Languages[0])
		}
		if way == 0 {
			for _, x := range q.Words {
				if len([]rune(x)) <= 50 && len(strings.Fields(x)) <= 5 {
					w.WriteField("keyterms", x)
				}
			}
		}
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", `form-data; name="file"; filename="voice.wav"`)
		h.Set("Content-Type", "audio/wav")
		p, err := w.CreatePart(h)
		if err != nil {
			return nil, err
		}
		p.Write(q.WAV)
		w.Close()
		raw, _, err := e.send(ctx, "POST", "/speech-to-text", w.FormDataContentType(), b.Bytes(), 8<<20)
		if err != nil {
			return nil, err
		}
		var r struct{ Text *string }
		if json.Unmarshal(raw, &r) != nil || r.Text == nil {
			return nil, &Down{"the voice service sent an answer that is not valid. Check its address"}
		}
		return &Heard{Text: strings.TrimSpace(*r.Text)}, nil
	})
}

func (e *eleven) Speak(ctx context.Context, q SpeakRequest) ([]byte, error) {
	if q.Voice == "" {
		return nil, &Down{"choose a voice for this model"}
	}
	j, _ := json.Marshal(m{"text": q.Text, "model_id": q.Model})
	b, err := fallbacks(e.Base+"|speak", 2, func(way int) ([]byte, error) { // not every plan has WAV
		return e.sound(ctx, "/text-to-speech/"+url.PathEscape(q.Voice)+"?output_format="+[]string{"wav_16000", "mp3_44100_128"}[way], j)
	})
	return b, err
}

func (e *eleven) Models(ctx context.Context) ([]string, error) {
	raw, _, err := e.send(ctx, "GET", "/models", "", nil, 8<<20)
	if err != nil {
		return nil, refuse(err)
	}
	var r []struct {
		ID    string `json:"model_id"`
		Speak *bool  `json:"can_do_text_to_speech"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return nil, &Down{"the voice service did not send a list of models"}
	}
	out := []string{}
	for _, x := range r {
		if x.Speak == nil || *x.Speak {
			out = append(out, x.ID)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (e *eleven) Voices(ctx context.Context) ([]VoiceName, error) {
	raw, _, err := e.send(ctx, "GET", "/voices", "", nil, 16<<20)
	if err != nil {
		return nil, refuse(err)
	}
	var r struct {
		Voices []struct {
			ID     string            `json:"voice_id"`
			Name   string            `json:"name"`
			Labels map[string]string `json:"labels"`
		}
	}
	if json.Unmarshal(raw, &r) != nil {
		return nil, &Down{"the voice service did not send a list of voices"}
	}
	out := []VoiceName{}
	for _, x := range r.Voices {
		n := x.Name
		for _, k := range []string{"gender", "accent"} {
			if x.Labels[k] != "" {
				n += ", " + x.Labels[k]
			}
		}
		out = append(out, VoiceName{x.ID, n})
	}
	return out, nil
}
