// Package ai talks to Claude. It knows nothing about companies or conversations.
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

type Client struct{ c anthropic.Client }

func New(baseURL, key string) *Client {
	o := []option.RequestOption{option.WithoutEnvironmentDefaults(), option.WithAPIKey(key), option.WithMaxRetries(2), option.WithRequestTimeout(90 * time.Second)}
	if baseURL != "" {
		o = append(o, option.WithBaseURL(baseURL))
	}
	return &Client{anthropic.NewClient(o...)}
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

// Run asks the model and carries out the tools it wants, until it gives its final answer.
func (c *Client) Run(ctx context.Context, q Request) (*Result, error) {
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
		m, err := c.c.Beta.Messages.New(ctx, p)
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
					calls = append(calls, c.call(ctx, tools, v.ID, v.Name, b.Input))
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

func (c *Client) call(ctx context.Context, tools map[string]Tool, id, name string, in json.RawMessage) anthropic.BetaContentBlockParamUnion {
	t, ok := tools[name]
	if !ok {
		return anthropic.NewBetaToolResultBlock(id, "There is no such tool.", true)
	}
	parts, err := t.Run(ctx, in)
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
			return errors.New("the AI service did not answer in time")
		}
		return fmt.Errorf("the AI service could not be reached: %w", err)
	}
	switch e.StatusCode {
	case 401, 403:
		return errors.New("the AI service refused the key: " + e.Message)
	case 429:
		return errors.New("the AI service has too many requests at the moment")
	case 500, 502, 503, 529:
		return errors.New("the AI service has a problem at the moment")
	}
	return fmt.Errorf("the AI service answered %d: %s", e.StatusCode, e.Message)
}

func add(l []string, s string) []string {
	if slices.Contains(l, s) {
		return l
	}
	return append(l, s)
}
