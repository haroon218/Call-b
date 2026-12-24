package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Account is one key at a service that speaks the format of OpenAI: OpenAI itself, Gemini, Groq, DeepSeek, Mistral, OpenRouter, Azure, or a server of one's own.
type Account struct {
	Base   string // up to and with /v1
	Key    string // may be empty for an own server
	Header string // the header for the key, empty: Authorization with Bearer
	HTTP   *http.Client
}

type chat struct{ Account }

func Compatible(a Account) Client {
	a.Base = strings.TrimRight(a.Base, "/")
	return &chat{a}
}

// habits are optional parts of the format that a model refused once. They are left out from then on.
type habits struct{ noStrict, oldMax, noSchema, noEffort, zeroEffort, noStore, noPictures, noCount bool }

var known sync.Map // base|model → habits

type toolCall struct {
	ID       string `json:"id"`
	Function struct {
		Name, Arguments string
	} `json:"function"`
}

type choice struct {
	Finish  string                     `json:"finish_reason"`
	Message map[string]json.RawMessage `json:"message"`
}

type reply struct {
	Model   string   `json:"model"`
	Choices []choice `json:"choices"`
	Usage   struct {
		In     int64 `json:"prompt_tokens"`
		Out    int64 `json:"completion_tokens"`
		Detail *struct {
			Cached  int64 `json:"cached_tokens"`
			Written int64 `json:"cache_write_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

type m = map[string]any

// marks are how these models say which passage they used. They are taken out before anyone sees the text.
var marks = regexp.MustCompile(`\s*[\[【(]+\s*(?:source:?\s*)?kb:\d+(?:\s*[,;|]\s*(?:source:?\s*)?kb:\d+)*\s*[\])】]+`)
var markID = regexp.MustCompile(`kb:\d+`)

const markRule = "\n\n# Sources\nPassages of the knowledge base begin with their number, for example [[kb:12]]. When a sentence of your answer rests on a passage, write its number right after that sentence, for example [[kb:12]]. The software removes these numbers, so never explain them."

func passage(p Part) string { return "[[" + p.ID + "]] " + p.Title + "\n" + p.Text }

func (c *chat) body(q Request, h habits, msgs []m) m {
	b := m{"model": q.Model, "messages": msgs}
	if h.oldMax {
		b["max_tokens"] = q.MaxTokens
	} else {
		b["max_completion_tokens"] = q.MaxTokens
	}
	if !h.noStore {
		b["store"] = false // conversations of customers are not kept there
	}
	if q.Effort != "" && !h.noEffort {
		b["reasoning_effort"] = q.Effort
	} else if h.zeroEffort {
		b["reasoning_effort"] = "none"
	}
	tools := []m{}
	for _, t := range q.Tools {
		req := []string{}
		for k := range t.Props {
			req = append(req, k)
		}
		slices.Sort(req)
		f := m{"name": t.Name, "description": t.About, "parameters": m{"type": "object", "properties": t.Props, "required": req, "additionalProperties": false}}
		if len(t.Props) == 0 {
			f["parameters"] = m{"type": "object", "properties": m{}, "required": []string{}, "additionalProperties": false}
		}
		if !h.noStrict {
			f["strict"] = true
		}
		tools = append(tools, m{"type": "function", "function": f})
	}
	if len(tools) > 0 {
		b["tools"] = tools
	}
	if q.Schema != nil && !h.noSchema {
		b["response_format"] = m{"type": "json_schema", "json_schema": m{"name": "answer", "strict": !h.noStrict, "schema": q.Schema}}
	}
	return b
}

func (c *chat) Run(ctx context.Context, q Request) (*Result, error) {
	out := &Result{Model: q.Model}
	if q.MaxTokens == 0 {
		q.MaxTokens = 4000
	}
	if q.MaxSteps == 0 {
		q.MaxSteps = 6
	}
	key := c.Base + "|" + q.Model
	h := habits{}
	if v, ok := known.Load(key); ok {
		h = v.(habits)
	}
	tools := map[string]Tool{}
	for _, t := range q.Tools {
		tools[t.Name] = t
	}
	system := q.System
	if slices.ContainsFunc(q.Turns, func(t Turn) bool { return slices.ContainsFunc(t.Parts, func(p Part) bool { return p.ID != "" }) }) {
		system += markRule
	}
	if q.Schema != nil {
		j, _ := json.Marshal(q.Schema)
		system += "\n\nAnswer only with JSON of this schema, without any other text: " + string(j)
	}
	turns := func() []m {
		l := []m{{"role": "system", "content": system}}
		for _, t := range q.Turns {
			var text []string
			parts := []m{}
			for _, p := range t.Parts {
				switch {
				case p.Image != "" && !h.noPictures:
					parts = append(parts, m{"type": "image_url", "image_url": m{"url": "data:" + p.Mime + ";base64," + p.Image}})
				case p.Image != "":
					text = append(text, "[a picture that you cannot see]")
				case p.ID != "":
					text = append(text, passage(p))
				default:
					text = append(text, p.Text)
				}
			}
			all := strings.Join(text, "\n\n")
			if !t.User {
				l = append(l, m{"role": "assistant", "content": all})
			} else if len(parts) == 0 {
				l = append(l, m{"role": "user", "content": all})
			} else {
				l = append(l, m{"role": "user", "content": append([]m{{"type": "text", "text": all}}, parts...)})
			}
		}
		return l
	}
	msgs := turns()
	first := true
	for range q.MaxSteps {
		var r reply
		for {
			var err error
			if q.Say != nil {
				err = c.stream(ctx, c.body(q, h, msgs), h, &r, q.Say)
			} else {
				err = c.post(ctx, "/chat/completions", c.body(q, h, msgs), &r)
			}
			if err == nil {
				break
			}
			next, ok := h.without(err, q)
			if !ok {
				var e *refusal
				if errors.As(err, &e) {
					err = status(e.code, e.text)
				}
				return out, err
			}
			if next.noPictures != h.noPictures && first {
				h = next
				msgs = turns()
			}
			h = next
			known.Store(key, h)
		}
		first = false
		out.Usage.Output += r.Usage.Out
		if d := r.Usage.Detail; d != nil {
			out.Usage.CacheRead += d.Cached
			out.Usage.CacheWrite += d.Written
			r.Usage.In -= d.Cached + d.Written
		}
		out.Usage.Input += max(r.Usage.In, 0)
		if r.Model != "" {
			out.Model = r.Model
		}
		if len(r.Choices) == 0 {
			return out, &Down{"the AI service sent no answer"}
		}
		x := r.Choices[0]
		var text, no string
		var calls []toolCall
		json.Unmarshal(x.Message["content"], &text)
		json.Unmarshal(x.Message["refusal"], &no)
		json.Unmarshal(x.Message["tool_calls"], &calls)
		switch {
		case no != "" || x.Finish == "content_filter":
			return out, ErrRefused
		case x.Finish == "length":
			return out, ErrCut
		}
		if len(calls) == 0 {
			if q.Schema != nil {
				text = bare(text)
				if !json.Valid([]byte(text)) {
					return out, ErrSteps
				}
				out.Text = text
				return out, nil
			}
			for _, s := range markID.FindAllString(strings.Join(marks.FindAllString(text, -1), " "), -1) {
				out.Sources = add(out.Sources, s)
			}
			out.Text = strings.TrimSpace(marks.ReplaceAllString(thoughts.ReplaceAllString(text, ""), ""))
			return out, nil
		}
		// The calls go back exactly as they came: some services put a signature inside them.
		back := m{"role": "assistant", "content": text, "tool_calls": repaired(x.Message["tool_calls"], calls)}
		for _, k := range []string{"reasoning_content", "reasoning_details", "extra_content"} {
			if v := x.Message[k]; len(v) > 0 && string(v) != "null" {
				back[k] = v
			}
		}
		msgs = append(msgs, back)
		for _, t := range calls {
			out.Used = add(out.Used, t.Function.Name)
			in := t.Function.Arguments
			if strings.TrimSpace(in) == "" {
				in = "{}"
			}
			parts, err := use(ctx, tools, t.Function.Name, json.RawMessage(in))
			said := []string{}
			for _, p := range parts {
				if p.ID != "" {
					said = append(said, passage(p))
				} else {
					said = append(said, p.Text)
				}
			}
			if err != nil {
				said = []string{"Error: " + err.Error()}
			}
			msgs = append(msgs, m{"role": "tool", "tool_call_id": t.ID, "content": strings.Join(said, "\n\n")})
		}
	}
	return out, ErrSteps
}

// repaired empties arguments that are not a JSON object, because strict services refuse to read them again.
func repaired(raw json.RawMessage, calls []toolCall) any {
	var l []m
	broken := false
	json.Unmarshal(raw, &l)
	for i, c := range calls {
		var o m
		if json.Unmarshal([]byte(c.Function.Arguments), &o) == nil && o != nil {
			continue
		}
		if f, ok := l[i]["function"].(m); ok {
			f["arguments"], broken = "{}", true
		}
	}
	if !broken {
		return raw
	}
	return l
}

var thoughts = regexp.MustCompile(`(?s)^\s*<think>.*?</think>`) // open models on an own server write them into the answer

// bare takes JSON out of a code block.
func bare(t string) string {
	t = strings.TrimSpace(thoughts.ReplaceAllString(t, ""))
	if a, z := strings.IndexAny(t, "{["), strings.LastIndexAny(t, "}]"); a >= 0 && z > a {
		return t[a : z+1]
	}
	return t
}

type refusal struct {
	code int
	text string
}

func (e *refusal) Error() string { return e.text }

// without says what to leave out after an error that names an optional part.
func (h habits) without(err error, q Request) (habits, bool) {
	var e *refusal
	if !errors.As(err, &e) || e.code != 400 && e.code != 404 && e.code != 422 {
		return h, false
	}
	t, was := strings.ToLower(e.text), h
	has := func(l ...string) bool {
		return slices.ContainsFunc(l, func(x string) bool { return strings.Contains(t, x) })
	}
	switch {
	case has("max_completion_tokens") && !h.oldMax:
		h.oldMax = true
	case has("reasoning") && q.Effort != "" && !h.noEffort:
		h.noEffort = true
	case has("reasoning") && h.noEffort && !h.zeroEffort:
		h.zeroEffort = true
	case has("strict", "additionalproperties", "additional_properties") && !h.noStrict:
		h.noStrict = true
	case has("response_format", "json_schema") && q.Schema != nil && !h.noSchema:
		h.noSchema = true
	case has("stream_options", "include_usage") && !h.noCount:
		h.noCount = true
	case has("store") && !h.noStore:
		h.noStore = true
	case has("image", "vision", "multimodal", "content must be a string") && !h.noPictures:
		h.noPictures = true
	}
	return h, h != was
}

func (c *chat) auth(r *http.Request) {
	if c.Header != "" {
		r.Header.Set(c.Header, c.Key)
	} else if c.Key != "" {
		r.Header.Set("Authorization", "Bearer "+c.Key)
	}
}

// send makes a request, again when the service is busy, and returns the answer or a *refusal.
func (c *chat) send(ctx context.Context, method, path, kind string, body []byte, limit int64) ([]byte, http.Header, error) {
	res, err := c.open(ctx, method, path, kind, body)
	if err != nil {
		return nil, nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, limit))
	if err != nil {
		return nil, nil, &Down{"the answer of the AI service broke off"}
	}
	return b, res.Header, nil
}

// open sends a request, again when the service is busy, and gives an answer that is a success.
func (c *chat) open(ctx context.Context, method, path, kind string, body []byte) (*http.Response, error) {
	for try := 0; ; try++ {
		r, err := http.NewRequestWithContext(ctx, method, c.Base+path, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		if kind != "" {
			r.Header.Set("Content-Type", kind)
		}
		c.auth(r)
		res, err := c.HTTP.Do(r)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil || strings.Contains(err.Error(), "Client.Timeout") {
				return nil, &Down{"the AI service did not answer in time"}
			}
			return nil, &Down{"the AI service could not be reached: " + err.Error()}
		}
		if res.StatusCode/100 == 2 {
			return res, nil
		}
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		if (res.StatusCode == 429 || res.StatusCode >= 500) && try < 2 {
			select {
			case <-ctx.Done():
				return nil, &Down{"the AI service did not answer in time"}
			case <-time.After(time.Duration(try+1) * 700 * time.Millisecond):
			}
			continue
		}
		return nil, &refusal{res.StatusCode, saying(b)}
	}
}

// stream reads an answer while it is written.
func (c *chat) stream(ctx context.Context, in m, h habits, out *reply, say func(string)) error {
	in["stream"] = true
	if !h.noCount {
		in["stream_options"] = m{"include_usage": true}
	}
	j, err := json.Marshal(in)
	if err != nil {
		return err
	}
	res, err := c.open(ctx, "POST", "/chat/completions", "application/json", j)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body := io.LimitReader(res.Body, 16<<20)
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") { // it answers in one piece
		if json.NewDecoder(body).Decode(out) != nil {
			return &Down{"the AI service sent an answer that is not valid. Check its address"}
		}
		if len(out.Choices) > 0 {
			var t string
			if json.Unmarshal(out.Choices[0].Message["content"], &t); t != "" {
				say(t)
			}
		}
		return nil
	}
	type part struct {
		Index    *int   `json:"index"`
		ID       string `json:"id"`
		Function m      `json:"function"`
	}
	var text, no, finish strings.Builder
	extra := map[string]*strings.Builder{}
	details := []any{}
	calls := []m{}
	ended := false
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		d, ok := strings.CutPrefix(sc.Text(), "data:")
		if d = strings.TrimSpace(d); !ok || d == "" {
			continue
		}
		if d == "[DONE]" {
			ended = true
			break
		}
		var x struct {
			Model   string          `json:"model"`
			Usage   json.RawMessage `json:"usage"`
			Error   any             `json:"error"`
			Choices []struct {
				Delta  map[string]json.RawMessage `json:"delta"`
				Finish string                     `json:"finish_reason"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(d), &x) != nil {
			continue
		}
		if x.Error != nil {
			return &Down{"the AI service stopped: " + saying([]byte(d))}
		}
		if x.Model != "" {
			out.Model = x.Model
		}
		if len(x.Usage) > 0 && string(x.Usage) != "null" {
			json.Unmarshal(x.Usage, &out.Usage)
		}
		if len(x.Choices) == 0 {
			continue
		}
		ch := x.Choices[0]
		if ch.Finish != "" {
			finish.Reset()
			finish.WriteString(ch.Finish)
		}
		var t string
		if json.Unmarshal(ch.Delta["content"], &t); t != "" {
			text.WriteString(t)
			say(t)
		}
		t = ""
		json.Unmarshal(ch.Delta["refusal"], &t)
		no.WriteString(t)
		if t = ""; json.Unmarshal(ch.Delta["reasoning_content"], &t) == nil && t != "" {
			if extra["reasoning_content"] == nil {
				extra["reasoning_content"] = &strings.Builder{}
			}
			extra["reasoning_content"].WriteString(t)
		}
		var l []any
		json.Unmarshal(ch.Delta["reasoning_details"], &l)
		details = append(details, l...)
		var raw []m
		json.Unmarshal(ch.Delta["tool_calls"], &raw)
		for _, r := range raw {
			var p part
			b, _ := json.Marshal(r)
			json.Unmarshal(b, &p)
			at := len(calls) - 1 // without a number it belongs to the newest one, or begins another
			if p.Index != nil {
				at = *p.Index
			} else if p.ID != "" && (at < 0 || calls[at]["id"] != p.ID) {
				at = len(calls)
			}
			if at < 0 || at > 100 {
				return &Down{"the AI service sent an answer that is not valid. Check its address"}
			}
			for len(calls) <= at {
				calls = append(calls, m{"type": "function", "function": m{"name": "", "arguments": ""}})
			}
			c := calls[at]
			for k, v := range r {
				switch {
				case k == "index" || v == nil:
				case k == "function":
					f := c["function"].(m)
					name, _ := p.Function["name"].(string)
					args, _ := p.Function["arguments"].(string)
					f["name"], f["arguments"] = f["name"].(string)+name, f["arguments"].(string)+args
				case v != "":
					c[k] = v
				}
			}
		}
	}
	if err := sc.Err(); err != nil || !ended && finish.Len() == 0 {
		return &Down{"the answer of the AI service broke off"}
	}
	msg := map[string]json.RawMessage{}
	put := func(k string, v any) { msg[k], _ = json.Marshal(v) }
	put("content", text.String())
	put("refusal", no.String())
	if len(calls) > 0 {
		put("tool_calls", calls)
	}
	for k, b := range extra {
		put(k, b.String())
	}
	if len(details) > 0 {
		put("reasoning_details", details)
	}
	out.Choices = append(out.Choices[:0], choice{Message: msg, Finish: finish.String()})
	return nil
}

// saying finds the words in an error, which every service wraps in its own way.
func saying(b []byte) string {
	var v any
	if json.Unmarshal(b, &v) == nil {
		if l, ok := v.([]any); ok && len(l) > 0 {
			v = l[0]
		}
		if o, ok := v.(m); ok {
			for _, k := range []string{"error", "message", "detail", "err_msg"} {
				switch x := o[k].(type) {
				case string:
					return x
				case m:
					if t, ok := x["message"].(string); ok {
						if p, ok := x["param"].(string); ok && p != "" {
							t += " (" + p + ")"
						}
						return t
					}
				}
			}
		}
	}
	t := strings.TrimSpace(string(b))
	if len(t) > 300 {
		t = strings.ToValidUTF8(t[:300], "")
	}
	return t
}

func (c *chat) post(ctx context.Context, path string, in, out any) error {
	j, err := json.Marshal(in)
	if err != nil {
		return err
	}
	b, _, err := c.send(ctx, "POST", path, "application/json", j, 8<<20)
	if err != nil {
		return err
	}
	if json.Unmarshal(b, out) != nil {
		return &Down{"the AI service sent an answer that is not valid. Check its address"}
	}
	return nil
}

func (c *chat) Models(ctx context.Context) ([]string, error) {
	b, _, err := c.send(ctx, "GET", "/models", "", nil, 8<<20)
	if err != nil {
		var e *refusal
		if errors.As(err, &e) {
			err = status(e.code, e.text)
		}
		return nil, err
	}
	var r struct {
		Data []struct{ ID string }
	}
	if json.Unmarshal(b, &r) != nil {
		return nil, fmt.Errorf("the AI service did not send a list of models")
	}
	out := []string{}
	for _, x := range r.Data {
		out = append(out, strings.TrimPrefix(x.ID, "models/"))
	}
	slices.Sort(out)
	return out, nil
}
