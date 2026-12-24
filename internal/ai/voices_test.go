package ai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

var wave = "RIFF" + strings.Repeat("x", 200)

// serve stands in for a service, with the addresses and fields of its official library.
func serve(t *testing.T, fn func(w http.ResponseWriter, r *http.Request)) string {
	s := httptest.NewServer(http.HandlerFunc(fn))
	t.Cleanup(s.Close)
	return s.URL + "/v1/"
}

func TestDeepgram(t *testing.T) {
	var asked []string
	base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Header.Get("Authorization") != "Token secret" {
			w.WriteHeader(401)
			io.WriteString(w, `{"err_code":"INVALID_AUTH","err_msg":"Invalid credentials.","request_id":"1"}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/v1/listen":
			asked = append(asked, r.URL.RawQuery)
			if string(b) != wave || r.Header.Get("Content-Type") != "audio/wav" {
				t.Error("the sound did not arrive")
			}
			if q.Get("model") == "old" && q.Has("keyterm") || q.Get("language") == "ur" {
				w.WriteHeader(400)
				io.WriteString(w, `{"err_code":"Bad Request","err_msg":"not for this model","request_id":"1"}`)
				return
			}
			io.WriteString(w, `{"metadata":{},"results":{"channels":[{"alternatives":[{"transcript":" Hello there. ","confidence":0.9}]}]}}`)
		case "/v1/speak":
			asked = append(asked, q.Get("model"))
			if string(b) != `{"text":"Hi"}` || q.Get("container") != "wav" || q.Get("encoding") != "linear16" {
				t.Errorf("speak: %s %s", b, r.URL.RawQuery)
			}
			if !strings.HasPrefix(q.Get("model"), "aura") {
				w.WriteHeader(400)
				return
			}
			w.Header().Set("Content-Type", "audio/wav")
			io.WriteString(w, wave)
		case "/v1/models":
			io.WriteString(w, `{"stt":[{"name":"general","canonical_name":"nova-3","languages":["en","ur"]},{"name":"general","canonical_name":"nova-3"}],"tts":[{"name":"thalia","canonical_name":"aura-2-thalia-en","languages":["en"]}]}`)
		default:
			w.WriteHeader(404)
		}
	})
	ctx, d := context.Background(), Deepgram(Account{Base: base, Key: "secret", HTTP: http.DefaultClient})
	hear := func(q HearRequest) {
		t.Helper()
		q.WAV = []byte(wave)
		if h, err := d.Hear(ctx, q); err != nil || h.Text != "Hello there." {
			t.Fatalf("heard %+v, %v", h, err)
		}
	}
	hear(HearRequest{Model: "nova-3", Languages: []string{"en"}, Words: []string{"Harbor sofa", "Gulberg"}})
	if want := "keyterm=Harbor+sofa&keyterm=Gulberg&language=en&model=nova-3&smart_format=true"; asked[0] != want {
		t.Errorf("asked %s", asked[0])
	}
	asked = nil
	hear(HearRequest{Model: "old", Words: []string{"Gulberg"}})
	hear(HearRequest{Model: "old", Words: []string{"Gulberg"}})
	if len(asked) != 3 || !strings.Contains(asked[2], "keywords=Gulberg") {
		t.Errorf("it does not remember what works: %q", asked)
	}
	asked = nil
	hear(HearRequest{Model: "nova-3", Languages: []string{"ur"}})
	if l := asked[len(asked)-1]; !strings.Contains(l, "detect_language=true") {
		t.Errorf("a language that the model does not know: %q", asked)
	}
	asked = nil
	if b, err := d.Speak(ctx, SpeakRequest{Model: "aura-2-thalia-en", Voice: "coral", Text: "Hi"}); err != nil || string(b) != wave || !slices.Equal(asked, []string{"coral", "aura-2-thalia-en"}) {
		t.Errorf("a voice of another service: %v %q", err, asked)
	}
	if l, err := d.Models(ctx); err != nil || !slices.Equal(l, []string{"nova-3", "aura-2-thalia-en"}) {
		t.Errorf("models %v %v", l, err)
	}
	if l, err := d.(Voices).Voices(ctx); err != nil || len(l) != 1 || l[0] != (VoiceName{"aura-2-thalia-en", "thalia en"}) {
		t.Errorf("voices %v %v", l, err)
	}
	if _, err := d.Run(ctx, Request{}); err == nil {
		t.Error("it cannot answer")
	}
	if _, err := Deepgram(Account{Base: base, Key: "wrong", HTTP: http.DefaultClient}).Models(ctx); err == nil || !strings.Contains(err.Error(), "refused the key: Invalid credentials.") {
		t.Errorf("a wrong key: %v", err)
	}
}

func TestElevenLabs(t *testing.T) {
	var asked []string
	base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("xi-api-key") != "secret" {
			w.WriteHeader(401)
			io.WriteString(w, `{"detail":{"status":"invalid_api_key","message":"Invalid API key"}}`)
			return
		}
		switch r.URL.Path {
		case "/v1/speech-to-text":
			f, _, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				return
			}
			b, _ := io.ReadAll(f)
			asked = append(asked, r.FormValue("language_code")+strings.Join(r.MultipartForm.Value["keyterms"], ","))
			if string(b) != wave || r.FormValue("model_id") == "" {
				t.Error("the sound did not arrive")
			}
			if r.FormValue("model_id") == "scribe_v1" && r.MultipartForm.Value["keyterms"] != nil {
				w.WriteHeader(422)
				io.WriteString(w, `{"detail":[{"loc":["keyterms"],"msg":"not for this model"}]}`)
				return
			}
			io.WriteString(w, `{"language_code":"eng","language_probability":1,"text":"Hello there.","words":[]}`)
		case "/v1/text-to-speech/voice 1":
			asked = append(asked, r.URL.Query().Get("output_format"))
			if b, _ := io.ReadAll(r.Body); string(b) != `{"model_id":"eleven_flash_v2_5","text":"Hi"}` {
				t.Errorf("speak: %s", b)
			}
			if r.URL.Query().Get("output_format") == "wav_16000" {
				w.WriteHeader(400)
				return
			}
			w.Header().Set("Content-Type", "audio/mpeg")
			io.WriteString(w, wave)
		case "/v1/models":
			io.WriteString(w, `[{"model_id":"eleven_v3","can_do_text_to_speech":true},{"model_id":"eleven_english_sts_v2","can_do_text_to_speech":false}]`)
		case "/v1/voices":
			io.WriteString(w, `{"voices":[{"voice_id":"abc","name":"Sarah","labels":{"gender":"female","accent":"british","age":"young"}}]}`)
		default:
			w.WriteHeader(404)
		}
	})
	ctx, e := context.Background(), ElevenLabs(Account{Base: base, Key: "secret", HTTP: http.DefaultClient})
	for _, model := range []string{"scribe_v2", "scribe_v1"} {
		if h, err := e.Hear(ctx, HearRequest{Model: model, WAV: []byte(wave), Languages: []string{"ur"}, Words: []string{"Harbor sofa", "a name with far too many words in it"}}); err != nil || h.Text != "Hello there." {
			t.Fatalf("heard %+v, %v", h, err)
		}
	}
	if !slices.Equal(asked, []string{"urHarbor sofa", "urHarbor sofa", "ur"}) {
		t.Errorf("asked %q", asked)
	}
	asked = nil
	for range 2 {
		if b, err := e.Speak(ctx, SpeakRequest{Model: "eleven_flash_v2_5", Voice: "voice 1", Text: "Hi"}); err != nil || string(b) != wave {
			t.Errorf("speak: %v", err)
		}
	}
	if !slices.Equal(asked, []string{"wav_16000", "mp3_44100_128", "mp3_44100_128"}) {
		t.Errorf("asked %q", asked)
	}
	if _, err := e.Speak(ctx, SpeakRequest{Model: "eleven_v3", Voice: "nobody", Text: "Hi"}); err == nil {
		t.Error("a voice that is not there")
	}
	if l, err := e.Models(ctx); err != nil || !slices.Equal(l, []string{"eleven_v3"}) {
		t.Errorf("models %v %v", l, err)
	}
	if l, err := e.(Voices).Voices(ctx); err != nil || len(l) != 1 || l[0].Name != "Sarah, female, british" {
		t.Errorf("voices %v %v", l, err)
	}
	if _, err := ElevenLabs(Account{Base: base, Key: "wrong", HTTP: http.DefaultClient}).Models(ctx); err == nil || !strings.Contains(err.Error(), "Invalid API key") {
		t.Errorf("a wrong key: %v", err)
	}
}
