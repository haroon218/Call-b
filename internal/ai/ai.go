// Package ai talks to AI services: Claude, and every service that speaks the "chat completions" format of OpenAI. It knows nothing about companies or conversations.
package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// Client answers with one account at one service.
type Client interface {
	Voice
	// Run asks the model and carries out the tools it wants, until it gives its final answer.
	Run(ctx context.Context, q Request) (*Result, error)
	// Models lists what the account may use.
	Models(ctx context.Context) ([]string, error)
}

type claude struct{ c anthropic.Client }

// Claude connects with the official SDK. Without an address it uses the real one.
func Claude(baseURL, key string) Client {
	o := []option.RequestOption{option.WithoutEnvironmentDefaults(), option.WithAPIKey(key), option.WithMaxRetries(2), option.WithRequestTimeout(90 * time.Second)}
	if baseURL != "" {
		o = append(o, option.WithBaseURL(baseURL))
	}
	return &claude{anthropic.NewClient(o...)}
}

// Part is a piece of a message: text, a picture, or a passage from the knowledge base that can be cited.
type Part struct {
	Text              string
	Image, Mime       string // base64
	Source, Title, ID string
}

type Turn struct {
	User  bool
	Parts []Part
}

// Tool is something the model may do. Props are JSON Schema properties; every one is required, so an optional value says "or empty" in its description.
type Tool struct {
	Name, About string
	Props       map[string]any
	Run         func(ctx context.Context, in json.RawMessage) ([]Part, error)
}

type Usage struct{ Input, Output, CacheRead, CacheWrite int64 }

type Request struct {
	Model, Effort, System string
	Turns                 []Turn
	Tools                 []Tool
	Schema                map[string]any // the answer must be JSON of this shape
	MaxTokens             int64
	MaxSteps              int
	Say                   func(text string) // gets the answer piece by piece while it is written, for a voice; marks of sources may be inside
}

type Result struct {
	Text    string
	Sources []string // IDs of the passages that the answer cites
	Used    []string // tools
	Usage   Usage
	Model   string
}

var (
	ErrRefused = errors.New("the AI declined to answer this")
	ErrCut     = errors.New("the answer was too long")
	ErrSteps   = errors.New("the AI did not come to an answer")
)

func (p Part) block() anthropic.BetaContentBlockParamUnion {
	switch {
	case p.Image != "":
		return anthropic.BetaContentBlockParamUnion{OfImage: &anthropic.BetaImageBlockParam{Source: anthropic.BetaImageBlockParamSourceUnion{OfBase64: &anthropic.BetaBase64ImageSourceParam{Data: p.Image, MediaType: anthropic.BetaBase64ImageSourceMediaType(p.Mime)}}}}
	case p.ID != "":
		return anthropic.BetaContentBlockParamUnion{OfSearchResult: p.search()}
	}
	return anthropic.NewBetaTextBlock(p.Text)
}

func (p Part) search() *anthropic.BetaSearchResultBlockParam {
	return &anthropic.BetaSearchResultBlockParam{Source: p.ID, Title: p.Title, Content: []anthropic.BetaTextBlockParam{{Text: p.Text}}, Citations: anthropic.BetaCitationsConfigParam{Enabled: anthropic.Bool(true)}}
}

func (c *claude) Run(ctx context.Context, q Request) (*Result, error) {
	out := &Result{Model: q.Model}
	if q.MaxTokens == 0 {
		q.MaxTokens = 4000
	}
	if q.MaxSteps == 0 {
		q.MaxSteps = 6
	}
	p := anthropic.BetaMessageNewParams{Model: q.Model, MaxTokens: q.MaxTokens, OutputConfig: anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffort(q.Effort)},
		System: []anthropic.BetaTextBlockParam{{Text: q.System, CacheControl: anthropic.NewBetaCacheControlEphemeralParam()}}}
	if !strings.Contains(q.Model, "haiku") { // Haiku has no fallback on the server
		p.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
		p.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}
	if q.Schema != nil {
		p.OutputConfig.Format = anthropic.BetaJSONOutputFormatParam{Schema: q.Schema}
	}
	tools := map[string]Tool{}
	for _, t := range q.Tools {
		tools[t.Name] = t
		req := []string{}
		for k := range t.Props {
			req = append(req, k)
		}
		slices.Sort(req) // the same order every time, or the cache is lost
		p.Tools = append(p.Tools, anthropic.BetaToolUnionParam{OfTool: &anthropic.BetaToolParam{Name: t.Name, Description: anthropic.String(t.About), Strict: anthropic.Bool(true),
			InputSchema: anthropic.BetaToolInputSchemaParam{Properties: t.Props, Required: req, ExtraFields: map[string]any{"additionalProperties": false}}}})
	}
	for _, t := range q.Turns {
		b := make([]anthropic.BetaContentBlockParamUnion, len(t.Parts))
		for i, x := range t.Parts {
			b[i] = x.block()
		}
		if t.User {
			p.Messages = append(p.Messages, anthropic.NewBetaUserMessage(b...))
		} else {
			p.Messages = append(p.Messages, anthropic.BetaMessageParam{OfAssistant: &anthropic.BetaAssistantMessageParam{Content: b}})
		}
	}
	retried := false
	for range q.MaxSteps {
		m, err := c.ask(ctx, p, q.Say)
		if err != nil {
			return out, plain(err)
		}
		out.Usage.Input += m.Usage.InputTokens
		out.Usage.Output += m.Usage.OutputTokens
		out.Usage.CacheRead += m.Usage.CacheReadInputTokens
		out.Usage.CacheWrite += m.Usage.CacheCreationInputTokens
		if m.Model != "" {
			out.Model = m.Model
		}
		switch m.StopReason {
		case anthropic.BetaStopReasonRefusal:
			return out, ErrRefused
		case anthropic.BetaStopReasonMaxTokens, anthropic.BetaStopReasonModelContextWindowExceeded:
			return out, ErrCut
		case anthropic.BetaStopReasonSchemaEnforcementFailed: // discard it; asking again can work
			if retried {
				return out, ErrSteps
			}
			retried = true
			continue
		case anthropic.BetaStopReasonPauseTurn:
			p.Messages = append(p.Messages, m.ToParam())
			continue
		}
		var text strings.Builder
		var calls []anthropic.BetaContentBlockParamUnion
		for _, b := range m.Content {
			switch v := b.AsAny().(type) {
			case anthropic.BetaTextBlock:
				text.WriteString(v.Text)
				for _, x := range v.Citations {
					if x.Source != "" {
						out.Sources = add(out.Sources, x.Source)
					}
				}
			case anthropic.BetaToolUseBlock:
				if m.StopReason == anthropic.BetaStopReasonToolUse {
					out.Used = add(out.Used, v.Name)
					calls = append(calls, answer(ctx, tools, v.ID, v.Name, b.Input))
				}
			}
		}
		if len(calls) == 0 {
			out.Text = strings.TrimSpace(text.String())
			return out, nil
		}
		p.Messages = append(p.Messages, m.ToParam(), anthropic.NewBetaUserMessage(calls...))
	}
	return out, ErrSteps
}

// ask sends one request. With say set, the text is passed on while it arrives.
func (c *claude) ask(ctx context.Context, p anthropic.BetaMessageNewParams, say func(string)) (*anthropic.BetaMessage, error) {
	if say == nil {
		return c.c.Beta.Messages.New(ctx, p)
	}
	st := c.c.Beta.Messages.NewStreaming(ctx, p)
	defer st.Close()
	m := &anthropic.BetaMessage{}
	for st.Next() {
		ev := st.Current()
		if err := m.Accumulate(ev); err != nil {
			return nil, err
		}
		if d, ok := ev.AsAny().(anthropic.BetaRawContentBlockDeltaEvent); ok {
			if t, ok := d.Delta.AsAny().(anthropic.BetaTextDelta); ok && t.Text != "" {
				say(t.Text)
			}
		}
	}
	if err := st.Err(); err != nil {
		return nil, err
	}
	if m.StopReason == "" {
		return nil, &Down{"the answer of the AI service broke off"}
	}
	return m, nil
}

func (c *claude) Models(ctx context.Context) ([]string, error) {
	out := []string{}
	l := c.c.Models.ListAutoPaging(ctx, anthropic.ModelListParams{})
	for l.Next() {
		out = append(out, l.Current().ID)
	}
	if l.Err() != nil {
		return nil, plain(l.Err())
	}
	return out, nil
}

// use carries out a tool. A mistake of the model is told to the model, so it can try again.
func use(ctx context.Context, tools map[string]Tool, name string, in json.RawMessage) ([]Part, error) {
	t, ok := tools[name]
	if !ok {
		return nil, errors.New("There is no such tool.")
	}
	var given map[string]any
	if json.Unmarshal(in, &given) != nil {
		return nil, errors.New("The input is not a JSON object.")
	}
	for k := range t.Props {
		if _, ok := given[k]; !ok {
			return nil, fmt.Errorf("The value %q is missing. Give every value, empty when it is not known.", k)
		}
	}
	return t.Run(ctx, in)
}

func answer(ctx context.Context, tools map[string]Tool, id, name string, in json.RawMessage) anthropic.BetaContentBlockParamUnion {
	parts, err := use(ctx, tools, name, in)
	if err != nil {
		return anthropic.NewBetaToolResultBlock(id, err.Error(), true)
	}
	r := &anthropic.BetaToolResultBlockParam{ToolUseID: id}
	for _, x := range parts {
		u := anthropic.BetaToolResultBlockParamContentUnion{OfText: &anthropic.BetaTextBlockParam{Text: x.Text}}
		if x.ID != "" {
			u = anthropic.BetaToolResultBlockParamContentUnion{OfSearchResult: x.search()}
		}
		r.Content = append(r.Content, u)
	}
	return anthropic.BetaContentBlockParamUnion{OfToolResult: r}
}

// plain turns an error of the API into words for the person who runs the platform.
func plain(err error) error {
	var e *anthropic.Error
	if !errors.As(err, &e) {
		if errors.Is(err, context.DeadlineExceeded) {
			return &Down{"the AI service did not answer in time"}
		}
		return &Down{"the AI service could not be reached: " + err.Error()}
	}
	return status(e.StatusCode, e.Message)
}

// Down is a problem of the service or the account, not of the question. Another service can answer.
type Down struct{ Text string }

func (e *Down) Error() string { return e.Text }

func status(code int, msg string) error {
	switch {
	case code == 401 || code == 403:
		return &Down{"the AI service refused the key: " + msg}
	case code == 402:
		return &Down{"the account at the AI service has no credit left: " + msg}
	case code == 404:
		return &Down{"the AI service does not know this model or address: " + msg}
	case code == 429:
		return &Down{"the AI service has too many requests at the moment"}
	case code >= 500:
		return &Down{"the AI service has a problem at the moment"}
	}
	return fmt.Errorf("the AI service answered %d: %s", code, msg)
}

func add(l []string, s string) []string {
	if slices.Contains(l, s) {
		return l
	}
	return append(l, s)
}
