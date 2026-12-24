package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/ai"
	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func dup(err error) bool {
	var e *pgconn.PgError
	return errors.As(err, &e) && e.Code == "23505"
}

// aiKinds are services with a known address. The address can be changed, and "custom" is for everything else.
var aiKinds = []M{
	{"kind": "claude", "name": "Claude", "about": "Anthropic", "hint": "sk-ant-…"},
	{"kind": "openai", "name": "OpenAI", "about": "GPT models", "base_url": "https://api.openai.com/v1", "hint": "sk-…"},
	{"kind": "gemini", "name": "Google Gemini", "about": "Gemini models", "base_url": "https://generativelanguage.googleapis.com/v1beta/openai", "hint": "AIza…"},
	{"kind": "groq", "name": "Groq", "about": "Open models, very fast", "base_url": "https://api.groq.com/openai/v1", "hint": "gsk_…"},
	{"kind": "deepseek", "name": "DeepSeek", "about": "DeepSeek models", "base_url": "https://api.deepseek.com/v1", "hint": "sk-…"},
	{"kind": "mistral", "name": "Mistral", "about": "Mistral models", "base_url": "https://api.mistral.ai/v1"},
	{"kind": "openrouter", "name": "OpenRouter", "about": "Many services with one key", "base_url": "https://openrouter.ai/api/v1", "hint": "sk-or-…"},
	{"kind": "azure", "name": "Azure OpenAI", "about": "Your own resource at Microsoft", "example": "https://name.openai.azure.com/openai/v1", "key_header": "api-key"},
	{"kind": "deepgram", "name": "Deepgram", "about": "Only listens and speaks, fast enough for calls", "base_url": "https://api.deepgram.com/v1", "voice": true, "note": "A voice is a model here: add the voice you like as a model that speaks."},
	{"kind": "elevenlabs", "name": "ElevenLabs", "about": "Only listens and speaks, natural voices in many languages", "base_url": "https://api.elevenlabs.io/v1", "voice": true, "note": "The list has only models that speak. For listening, type the ID of a model yourself, for example scribe_v2."},
	{"kind": "custom", "name": "Another service or your own server", "about": "Everything that speaks the format of OpenAI", "example": "https://ai.example.com/v1"},
}

// onlyVoice says whether a service has no models that answer.
func onlyVoice(kind string) bool {
	return slices.ContainsFunc(aiKinds, func(k M) bool { return k["kind"] == kind && k["voice"] == true })
}

func (s *Server) providerRoutes() {
	both := func(method, path string, fn func(*http.Request, *Ident, int64) (any, error)) {
		s.handle(method+" /api/platform/ai/"+path, "super", func(r *http.Request, id *Ident) (any, error) { return fn(r, id, 0) })
		s.handle(method+" /api/ai/own/"+path, "ai.edit", func(r *http.Request, id *Ident) (any, error) {
			var ok bool
			if err := s.DB.Sys.QueryRow(r.Context(), "SELECT ai_own AND 'ai'=ANY(modules) FROM companies WHERE id=$1", id.Company).Scan(&ok); err != nil {
				return nil, err
			}
			if !ok {
				return nil, &Err{403, "ai_own", "The platform owner has to allow own AI accounts for your company first.", ""}
			}
			return fn(r, id, id.Company)
		})
	}
	both("GET", "providers", s.aiProviders)
	both("POST", "providers", s.aiProviderSave)
	both("DELETE", "providers/{id}", s.aiProviderDelete)
	both("GET", "providers/{id}/models", s.aiProviderModels)
	both("GET", "providers/{id}/voices", s.aiProviderVoices)
	both("POST", "models", s.aiModelSave)
	both("DELETE", "models/{id}", s.aiModelDelete)
	both("POST", "models/{id}/check", s.aiModelCheck)
	s.handle("PUT /api/ai/own/usual", "ai.edit", s.aiUsual)
}

// mine limits a query to the platform (0) or one company.
const mine = "coalesce(company_id,0)=$1"

func (s *Server) aiProviders(r *http.Request, _ *Ident, co int64) (any, error) {
	ctx := r.Context()
	l, err := db.List(ctx, s.DB.Sys, "SELECT id,name,kind,base_url,key_header,enabled,key_enc<>'' OR kind='claude' AND $2 AND $1=0 AS key_set,key_enc='' AND kind='claude' AND $2 AND $1=0 AS key_from_server,checked_at,last_error FROM ai_providers WHERE "+mine+" ORDER BY id", co, s.Cfg.AIKey != "")
	if err != nil {
		return nil, err
	}
	m, err := db.List(ctx, s.DB.Sys, `SELECT m.id,m.provider_id,m.model,m.name,m.input::float8,m.output::float8,m.cache_read::float8,m.cache_write::float8,m.thinks,m.offered,m.extra::float8,m.enabled,m.job,m.unit::float8,m.voice,p.name AS provider,
		coalesce(u.answers,0) AS answers,coalesce(u.failed,0) AS failed,coalesce(u.cost,0)::float8 AS cost,coalesce(u.ms,0)::int AS ms FROM ai_models m JOIN ai_providers p ON p.id=m.provider_id
		LEFT JOIN LATERAL (SELECT count(*) FILTER (WHERE error='') AS answers,count(*) FILTER (WHERE error<>'') AS failed,sum(cost) AS cost,percentile_cont(0.5) WITHIN GROUP (ORDER BY ms) FILTER (WHERE error='') AS ms FROM ai_runs r WHERE r.model_id=m.id AND r.at>now()-interval '30 days') u ON true
		WHERE coalesce(m.company_id,0)=$1 ORDER BY m.provider_id,m.position,m.name`, co)
	if err != nil {
		return nil, err
	}
	out := M{"providers": l, "models": m, "kinds": aiKinds}
	if co != 0 {
		if out["usual"], err = db.One(ctx, s.DB.Sys, "SELECT c.ai_model_id AS model_id,c.ai_backup_id AS backup_id,c.ai_hear_id AS hear_id,c.ai_speak_id AS speak_id,p.own_price::float8 FROM companies c,ai_platform p WHERE c.id=$1", co); err != nil {
			return nil, err
		}
		for k, job := range map[string]string{"choices": "chat", "ears": "hear", "voices": "speak"} {
			if out[k], err = s.aiChoices(ctx, co, job); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// aiChoices are the models that a company may pick: its own, and those that the platform offers.
func (s *Server) aiChoices(ctx context.Context, co int64, job string) (any, error) {
	return db.List(ctx, s.DB.Sys, `SELECT m.id,m.name,CASE WHEN m.company_id IS NULL THEN '' ELSE p.name END AS provider,m.company_id IS NOT NULL AS own,CASE WHEN m.company_id IS NULL THEN m.extra ELSE 0 END::float8 AS extra
		FROM ai_models m JOIN ai_providers p ON p.id=m.provider_id AND p.enabled JOIN companies c ON c.id=$1 WHERE m.enabled AND (m.company_id=c.id AND c.ai_own OR m.company_id IS NULL AND m.offered) AND m.job=$2 ORDER BY own DESC,p.id,m.position,m.name`, co, job)
}

func (s *Server) aiMayPick(ctx context.Context, co, model int64, job string) bool {
	var ok bool
	s.DB.Sys.QueryRow(ctx, "SELECT true FROM ai_models m JOIN companies c ON c.id=$1 WHERE m.id=$2 AND (m.company_id=c.id AND c.ai_own OR m.company_id IS NULL AND m.offered) AND m.job=$3", co, model, job).Scan(&ok)
	return ok
}

func (s *Server) aiProviderSave(r *http.Request, id *Ident, co int64) (any, error) {
	var in struct {
		ID      int64   `json:"id"`
		Name    string  `json:"name"`
		Kind    string  `json:"kind"`
		Base    string  `json:"base_url"`
		Header  string  `json:"key_header"`
		Key     *string `json:"key"`
		Enabled *bool   `json:"enabled"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	in.Name, in.Base, in.Header = strings.TrimSpace(in.Name), strings.TrimRight(strings.TrimSpace(in.Base), "/"), strings.TrimSpace(in.Header)
	var was struct{ kind, base, enc string }
	if in.ID != 0 {
		if err := s.DB.Sys.QueryRow(ctx, "SELECT kind,base_url,key_enc FROM ai_providers WHERE "+mine+" AND id=$2", co, in.ID).Scan(&was.kind, &was.base, &was.enc); err != nil {
			return nil, notFound()
		}
		in.Kind = was.kind
	}
	if !slices.ContainsFunc(aiKinds, func(k M) bool { return k["kind"] == in.Kind }) {
		return nil, badField("kind", "Choose a service.")
	}
	if in.Name == "" || len([]rune(in.Name)) > 60 {
		return nil, badField("name", "Enter a name of up to 60 characters.")
	}
	if onlyVoice(in.Kind) {
		in.Header = "" // it is known
	}
	if in.Kind == "claude" {
		in.Base, in.Header = "", ""
	} else if u, err := url.Parse(in.Base); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" || u.RawQuery != "" || u.User != nil {
		return nil, badField("base_url", "Enter the full address, up to and with /v1.")
	} else if u.Scheme == "http" && co != 0 && !s.Cfg.AllowPrivateHTTP {
		return nil, badField("base_url", "The address must begin with https, so nobody can read the key on the way.")
	}
	if strings.ContainsAny(in.Header, " :\r\n") {
		return nil, badField("key_header", "Enter only the name of the header.")
	}
	enc := was.enc
	if in.Key != nil && strings.TrimSpace(*in.Key) != "" {
		enc = s.Box.Seal(strings.TrimSpace(*in.Key))
	} else if in.ID != 0 && was.enc != "" && host(was.base) != host(in.Base) {
		return nil, badField("key", "Type the key again. It is not sent to a new address by itself.")
	}
	if enc == "" && in.Kind != "custom" && !(in.Kind == "claude" && co == 0 && s.Cfg.AIKey != "") && (in.ID == 0 || in.Key != nil) {
		return nil, badField("key", "Enter the API key.")
	}
	on := in.Enabled == nil || *in.Enabled
	var err error
	if in.ID == 0 {
		err = s.DB.Sys.QueryRow(ctx, "INSERT INTO ai_providers(company_id,name,kind,base_url,key_header,key_enc,enabled) VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id", null(co), in.Name, in.Kind, in.Base, in.Header, enc, on).Scan(&in.ID)
	} else {
		_, err = s.DB.Sys.Exec(ctx, "UPDATE ai_providers SET name=$2,base_url=$3,key_header=$4,key_enc=$5,enabled=$6,last_error='' WHERE id=$1", in.ID, in.Name, in.Base, in.Header, enc, on)
	}
	if dup(err) {
		return nil, badField("name", "This name is taken.")
	}
	if err != nil {
		return nil, err
	}
	s.aiDown.Delete(in.ID)
	s.audit(r, id, "changed", "ai_providers", in.ID, M{"name": in.Name, "kind": in.Kind, "address": in.Base, "key": in.Key != nil && *in.Key != ""})
	return M{"id": in.ID}, nil
}

func host(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return u
	}
	return p.Scheme + p.Host
}

func (s *Server) aiProviderDelete(r *http.Request, id *Ident, co int64) (any, error) {
	return s.aiDelete(r, id, co, "ai_providers", "(SELECT count(*) FROM ai_platform p JOIN ai_models m ON m.id=p.model_id WHERE m.provider_id=$1)")
}

func (s *Server) aiModelDelete(r *http.Request, id *Ident, co int64) (any, error) {
	return s.aiDelete(r, id, co, "ai_models", "(SELECT count(*) FROM ai_platform WHERE model_id=$1)")
}

func (s *Server) aiDelete(r *http.Request, id *Ident, co int64, table, usual string) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var used int
	if err = s.DB.Sys.QueryRow(r.Context(), "SELECT "+usual, n).Scan(&used); err != nil {
		return nil, err
	}
	if used > 0 && co == 0 {
		return nil, conflict("The usual model is part of this. Choose another usual model first.")
	}
	t, err := s.DB.Sys.Exec(r.Context(), "DELETE FROM "+table+" WHERE "+mine+" AND id=$2", co, n)
	if err != nil {
		return nil, err
	}
	if t.RowsAffected() == 0 {
		return nil, notFound()
	}
	s.audit(r, id, "deleted", table, n, nil)
	return nil, nil
}

func (s *Server) aiModelSave(r *http.Request, id *Ident, co int64) (any, error) {
	var in struct {
		ID         int64   `json:"id"`
		Provider   int64   `json:"provider_id"`
		Model      string  `json:"model"`
		Name       string  `json:"name"`
		Input      float64 `json:"input"`
		Output     float64 `json:"output"`
		CacheRead  float64 `json:"cache_read"`
		CacheWrite float64 `json:"cache_write"`
		Extra      float64 `json:"extra"`
		Thinks     bool    `json:"thinks"`
		Offered    bool    `json:"offered"`
		Enabled    bool    `json:"enabled"`
		Job        string  `json:"job"`
		Unit       float64 `json:"unit"`
		Voice      string  `json:"voice"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.Job = first(in.Job, "chat")
	if !slices.Contains([]string{"chat", "hear", "speak"}, in.Job) {
		return nil, badField("job", "Choose what the model does.")
	}
	var kind string
	s.DB.Sys.QueryRow(r.Context(), "SELECT kind FROM ai_providers WHERE "+mine+" AND id=$2", co, in.Provider).Scan(&kind)
	if in.Job == "chat" && onlyVoice(kind) {
		return nil, badField("job", "This service only listens and speaks. Choose one of these.")
	}
	if in.Voice = strings.TrimSpace(in.Voice); in.Job == "speak" && in.Voice == "" && kind != "deepgram" || len(in.Voice) > 100 {
		return nil, badField("voice", "Enter the name of a voice, as the service writes it.")
	}
	in.Model = strings.TrimSpace(in.Model)
	if in.Model == "" || len(in.Model) > 200 || strings.ContainsAny(in.Model, " \n\t") {
		return nil, badField("model", "Enter the exact ID of the model, as the service writes it.")
	}
	in.Name = first(strings.TrimSpace(in.Name), in.Model)
	for k, v := range map[string]float64{"input": in.Input, "output": in.Output, "cache_read": in.CacheRead, "cache_write": in.CacheWrite, "extra": in.Extra, "unit": in.Unit} {
		if v < 0 || v > 99999 {
			return nil, badField(k, "Enter a price of 0 or more.")
		}
	}
	if co != 0 {
		in.Offered, in.Extra = false, 0
	}
	ctx := r.Context()
	var ok, usual bool
	if s.DB.Sys.QueryRow(ctx, "SELECT true,EXISTS (SELECT 1 FROM ai_platform WHERE model_id=$3 AND ($4<>'chat' OR NOT $5)) FROM ai_providers WHERE "+mine+" AND id=$2", co, in.Provider, in.ID, in.Job, in.Enabled).Scan(&ok, &usual); !ok {
		return nil, badField("provider_id", "Choose a service.")
	}
	if usual {
		return nil, conflict("This is the usual model. Choose another usual model first.")
	}
	var err error
	if in.ID == 0 {
		err = s.DB.Sys.QueryRow(ctx, "INSERT INTO ai_models(company_id,provider_id,model,name,input,output,cache_read,cache_write,extra,thinks,offered,enabled,job,unit,voice,position) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,(SELECT coalesce(max(position),0)+1 FROM ai_models WHERE provider_id=$2)) RETURNING id",
			null(co), in.Provider, in.Model, in.Name, in.Input, in.Output, in.CacheRead, in.CacheWrite, in.Extra, in.Thinks, in.Offered, in.Enabled, in.Job, in.Unit, in.Voice).Scan(&in.ID)
	} else {
		var t int64
		err = s.DB.Sys.QueryRow(ctx, "UPDATE ai_models SET model=$3,name=$4,input=$5,output=$6,cache_read=$7,cache_write=$8,extra=$9,thinks=$10,offered=$11,enabled=$12,job=$13,unit=$14,voice=$15 WHERE "+mine+" AND id=$2 RETURNING id",
			co, in.ID, in.Model, in.Name, in.Input, in.Output, in.CacheRead, in.CacheWrite, in.Extra, in.Thinks, in.Offered, in.Enabled, in.Job, in.Unit, in.Voice).Scan(&t)
	}
	if dup(err) {
		return nil, badField("model", "This model is in the list already.")
	}
	if db.NotFound(err) {
		return nil, notFound()
	}
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "ai_models", in.ID, M{"model": in.Model, "offered": in.Offered, "on": in.Enabled})
	return M{"id": in.ID}, nil
}

// aiProviderModels asks the service what this key may use.
func (s *Server) aiProviderModels(r *http.Request, _ *Ident, co int64) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var kind, base, header, enc string
	if err = s.DB.Sys.QueryRow(r.Context(), "SELECT kind,base_url,key_header,key_enc FROM ai_providers WHERE "+mine+" AND id=$2", co, n).Scan(&kind, &base, &header, &enc); err != nil {
		return nil, notFound()
	}
	c, err := s.aiClient(co, kind, base, header, enc)
	if err != nil {
		return nil, err
	}
	l, err := c.Models(r.Context())
	s.aiSeen(r.Context(), n, err, true)
	if err != nil {
		return nil, aiErr(err)
	}
	return l, nil
}

func (s *Server) aiProviderVoices(r *http.Request, _ *Ident, co int64) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var kind, base, header, enc string
	if err = s.DB.Sys.QueryRow(r.Context(), "SELECT kind,base_url,key_header,key_enc FROM ai_providers WHERE "+mine+" AND id=$2", co, n).Scan(&kind, &base, &header, &enc); err != nil {
		return nil, notFound()
	}
	return s.voiceNames(r.Context(), n, co, kind, base, header, enc), nil
}

// voiceNames lists the voices of a service, to choose one. Not every service has such a list, then a name is typed.
func (s *Server) voiceNames(ctx context.Context, provider, co int64, kind, base, header, enc string) []ai.VoiceName {
	type kept struct {
		at time.Time
		l  []ai.VoiceName
	}
	key := itoa(provider) + "|" + base + "|" + enc
	if v, ok := s.voices.Load(key); ok && time.Since(v.(kept).at) < 10*time.Minute {
		return v.(kept).l
	}
	l := []ai.VoiceName{}
	c, err := s.aiClient(co, kind, base, header, enc)
	if err != nil {
		return l
	}
	v, ok := c.(ai.Voices)
	if !ok {
		return l
	}
	got, err := v.Voices(ctx)
	if err != nil {
		slog.Warn("voices", "provider", provider, "err", err)
		return l
	}
	s.voices.Store(key, kept{time.Now(), got})
	return got
}

func (s *Server) aiModelCheck(r *http.Request, _ *Ident, co int64) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	l, err := s.aiModels(r.Context(), "coalesce(m.company_id,0)=$1 AND m.id=$2", co, n)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, notFound()
	}
	m, at := l[0], time.Now()
	c, err := s.aiClient(co, m.Kind, m.Base, m.Header, m.Enc)
	if err != nil {
		return nil, err
	}
	if m.Job != "chat" {
		return s.voiceCheck(r.Context(), c, &m, at)
	}
	res, err := c.Run(r.Context(), ai.Request{Model: m.Model, Effort: m.effort("low"), System: "Answer in one short sentence.", MaxTokens: 1000, Turns: []ai.Turn{{User: true, Parts: []ai.Part{{Text: "Say that the connection works."}}}}})
	s.aiSeen(r.Context(), m.Provider, err, true)
	if err != nil {
		return nil, aiErr(err)
	}
	return M{"text": res.Text, "ms": time.Since(at).Milliseconds(), "model": res.Model}, nil
}

// voiceCheck tests a model for speech: it has to speak a sentence, or to write one down that the server speaks itself.
func (s *Server) voiceCheck(ctx context.Context, c ai.Client, m *aiModel, at time.Time) (any, error) {
	var b []byte
	var err error
	text := ""
	if m.Job == "speak" {
		if b, err = c.Speak(ctx, ai.SpeakRequest{Model: m.Model, Voice: m.Voice, Text: "The connection works."}); err == nil {
			_, err = sound(ctx, b, "wav")
			text = "The voice works."
		}
	} else {
		var p string
		if p, err = s.PBX.TTS.Say(ctx, 0, "en", "This is a test. The connection works."); err != nil {
			return nil, err
		}
		if b, err = os.ReadFile(p + ".wav"); err == nil {
			b, err = sound(ctx, b, "wav")
		}
		if err != nil {
			return nil, err
		}
		var h *ai.Heard
		if h, err = c.Hear(ctx, ai.HearRequest{Model: m.Model, WAV: b}); err == nil {
			text = "It understood: " + first(h.Text, "nothing")
		}
	}
	s.aiSeen(ctx, m.Provider, err, true)
	if err != nil {
		return nil, aiErr(err)
	}
	return M{"text": text, "ms": time.Since(at).Milliseconds(), "model": m.Model}, nil
}

// aiUsual is what a company uses when an agent has no model of its own.
func (s *Server) aiUsual(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Model  *int64 `json:"model_id"`
		Backup *int64 `json:"backup_id"`
		Hear   *int64 `json:"hear_id"`
		Speak  *int64 `json:"speak_id"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	for f, v := range map[string]*int64{"model_id": in.Model, "backup_id": in.Backup, "hear_id": in.Hear, "speak_id": in.Speak} {
		if v != nil && !s.aiMayPick(r.Context(), id.Company, *v, first(map[string]string{"hear_id": "hear", "speak_id": "speak"}[f], "chat")) {
			return nil, badField(f, "Choose a model from the list.")
		}
	}
	if in.Backup != nil && in.Model != nil && *in.Backup == *in.Model {
		return nil, badField("backup_id", "The backup must be another model.")
	}
	_, err := s.DB.Sys.Exec(r.Context(), "UPDATE companies SET ai_model_id=$2,ai_backup_id=$3,ai_hear_id=$4,ai_speak_id=$5 WHERE id=$1", id.Company, in.Model, in.Backup, in.Hear, in.Speak)
	s.audit(r, id, "changed", "ai_usual", nil, M{"model": in.Model, "backup": in.Backup})
	return nil, err
}

// ── which model answers ──

type aiModel struct {
	ID, Provider               int64
	Company                    *int64 // the owner of the key
	Kind, Base, Header, Enc    string
	Name, Model                string
	Thinks                     bool
	In, Out, Read, Write, More float64
	Job, Voice                 string
	Unit                       float64
}

func (m *aiModel) effort(e string) string {
	if !m.Thinks {
		return ""
	}
	return e
}

func (m *aiModel) cost(u ai.Usage) float64 {
	return (float64(u.Input)*m.In + float64(u.Output)*m.Out + float64(u.CacheRead)*m.Read + float64(u.CacheWrite)*m.Write) / 1e6
}

func (s *Server) aiModels(ctx context.Context, where string, args ...any) ([]aiModel, error) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT m.id,p.id,m.company_id,p.kind,p.base_url,p.key_header,p.key_enc,p.name,m.model,m.thinks,m.input::float8,m.output::float8,m.cache_read::float8,m.cache_write::float8,m.extra::float8,m.job,m.voice,m.unit::float8 FROM ai_models m JOIN ai_providers p ON p.id=m.provider_id WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[aiModel])
}

// aiLine lists the models for one answer: the one of the agent, of the company or of the platform, and then the backup.
// A company with its own account never falls back to the account of the platform, which would cost money that nobody agreed to.
func (s *Server) aiLine(ctx context.Context, company, agent int64) ([]aiModel, error) {
	l, err := s.aiModels(ctx, `m.enabled AND p.enabled AND m.job='chat' AND m.id IN (SELECT a.model_id FROM ai_agents a WHERE a.id=$2 AND a.company_id=$1 UNION SELECT unnest(ARRAY[ai_model_id,ai_backup_id]) FROM companies WHERE id=$1 UNION SELECT unnest(ARRAY[model_id,backup_id,phone_id]) FROM ai_platform)
		AND (m.company_id IS NULL OR m.company_id=$1 AND (SELECT ai_own FROM companies WHERE id=$1))`, company, agent)
	if err != nil {
		return nil, err
	}
	var g, own, ownB, us, usB, phone *int64
	if err = s.DB.Sys.QueryRow(ctx, "SELECT (SELECT model_id FROM ai_agents WHERE id=$2 AND company_id=$1),c.ai_model_id,c.ai_backup_id,p.model_id,p.backup_id,(SELECT p.phone_id FROM ai_agents WHERE id=$2 AND company_id=$1 AND kind='phone') FROM ai_platform p LEFT JOIN companies c ON c.id=$1", company, agent).Scan(&g, &own, &ownB, &us, &usB, &phone); err != nil {
		return nil, err
	}
	pick := func(ids ...*int64) *aiModel {
		for _, id := range ids {
			for i := range l {
				if id != nil && l[i].ID == *id && (l[i].Enc != "" || l[i].Kind == "custom" || l[i].Kind == "claude" && l[i].Company == nil && s.Cfg.AIKey != "") {
					return &l[i]
				}
			}
		}
		return nil
	}
	main := pick(g, own, phone, us)
	if main == nil {
		return nil, nil
	}
	out := []aiModel{*main}
	next := pick(ownB)
	if next == nil && main.Company == nil {
		next = pick(usB)
	}
	if next != nil && next.ID != main.ID {
		out = append(out, *next)
	}
	return out, nil
}

func (s *Server) aiClient(co int64, kind, base, header, enc string) (ai.Client, error) {
	key := ""
	if kind == "claude" && co == 0 {
		key = s.Cfg.AIKey
	}
	if enc != "" {
		var err error
		if key, err = s.Box.Open(enc); err != nil {
			return nil, err
		}
	}
	if kind == "claude" {
		if key == "" {
			return nil, aiOff("ai_key", "There is no key for this AI service yet.")
		}
		return ai.Claude(s.Cfg.AIURL, key), nil
	}
	h := s.aiHTTP // the platform may have a server in its own network
	if co != 0 {
		h = s.Out.HTTP(90 * time.Second)
	}
	a := ai.Account{Base: base, Key: key, Header: header, HTTP: h}
	switch kind {
	case "deepgram":
		return ai.Deepgram(a), nil
	case "elevenlabs":
		return ai.ElevenLabs(a), nil
	}
	return ai.Compatible(a), nil
}

// aiSeen remembers a problem with a service, so the next minute goes straight to the backup, and shows it in the panel.
func (s *Server) aiSeen(ctx context.Context, provider int64, err error, checked bool) {
	ctx = context.WithoutCancel(ctx)
	msg := ""
	var d *ai.Down
	if err != nil {
		msg = cutRunes(err.Error(), 500)
	}
	if errors.As(err, &d) {
		s.aiDown.Store(provider, time.Now().Add(time.Minute))
	} else {
		s.aiDown.Delete(provider)
	}
	if errors.Is(err, ai.ErrRefused) || errors.Is(err, ai.ErrCut) || errors.Is(err, ai.ErrSteps) {
		return // about one question, not about the service
	}
	if _, e := s.DB.Sys.Exec(ctx, "UPDATE ai_providers SET last_error=$2,checked_at=CASE WHEN $3 THEN now() ELSE checked_at END WHERE id=$1 AND (last_error<>$2 OR $3)", provider, msg, checked); e != nil {
		slog.Error("AI provider", "err", e)
	}
}
