// Package claude implements model.Model with the Claude Messages API.
package claude

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/angelia-dev/agent-example/internal/model"
)

// DefaultModel is used when ANGELIA_AGENT_MODEL is not set.
const DefaultModel = anthropic.ModelClaudeOpus5_5

// Limits.
const (
	maxTurns  = 20    // requests for one event
	maxTokens = 16000 // output of one request, thinking included
	// maxRunTokens bounds the input and output tokens of all events of a run.
	// It is checked before each request, so the last one can go over it.
	maxRunTokens = 1_000_000
)

// Client is a model.Model for one run. Use it from one goroutine.
type Client struct {
	api   anthropic.Client
	model string
	spent int64 // tokens used in this run
}

// New returns a client for the key. An empty name means DefaultModel. opts are
// for tests.
//
// The SDK reads nothing from the environment. Otherwise it would also take
// other credentials, extra headers, and the address that gets the key
// (ANTHROPIC_BASE_URL).
func New(key, name string, opts ...option.RequestOption) *Client {
	if name == "" {
		name = DefaultModel
	}
	opts = append([]option.RequestOption{
		option.WithoutEnvironmentDefaults(),
		option.WithAPIKey(key),
		// A redirect would send the key and the conversation elsewhere.
		option.WithHTTPClient(&http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}),
	}, opts...)
	return &Client{api: anthropic.NewClient(opts...), model: name}
}

// Propose runs the tool loop for one event.
func (c *Client) Propose(ctx context.Context, req model.Request) (model.Proposal, error) {
	p := model.Proposal{Usage: model.Usage{Model: c.model}}
	remote, err := req.Tools.Tools(ctx)
	if err != nil {
		return p, err
	}
	prompt, err := userPrompt(req)
	if errors.Is(err, errTooLarge) {
		p.Stopped = err.Error() // on every run, so skip the event
		return p, nil
	}
	if err != nil {
		return p, err
	}
	// Thinking and effort keep the defaults of the model, so that any model
	// name works.
	params := anthropic.MessageNewParams{
		Model:        c.model,
		MaxTokens:    maxTokens,
		System:       []anthropic.TextBlockParam{{Text: systemPrompt}},
		Tools:        toolParams(remote),
		Messages:     []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(prompt))},
		CacheControl: anthropic.NewCacheControlEphemeralParam(), // each turn reads the previous ones from the cache
	}
	s := &session{files: req.Files, remote: req.Tools, edits: map[string]string{}}
	first := c.spent == 0
	for !s.finished && p.Stopped == "" {
		if c.spent >= maxRunTokens {
			if !first {
				return p, model.ErrBudget
			}
			// This event had the whole budget. Another run would not do better.
			p.Stopped = "it reached the token cap of the run"
			break
		}
		if p.Usage.Turns == maxTurns {
			p.Stopped = fmt.Sprintf("it reached the cap of %d turns", maxTurns)
			break
		}
		resp, err := c.api.Messages.New(ctx, params)
		if err != nil {
			return p, c.explain(err)
		}
		c.count(&p.Usage, resp.Usage)

		switch resp.StopReason {
		case anthropic.StopReasonToolUse:
			results, err := s.run(ctx, resp.Content)
			if err != nil {
				return p, err
			}
			if len(results) == 0 {
				return p, errors.New("the Claude API sent a tool_use stop without a tool call")
			}
			params.Messages = append(params.Messages, replay(resp), anthropic.NewUserMessage(results...))
		case anthropic.StopReasonRefusal:
			p.Refused = true
			p.Stopped = fmt.Sprintf("refusal, category %q", resp.StopDetails.Category)
			return p, nil
		case "":
			return p, errors.New("the answer is not a message of the Claude API")
		default:
			// end_turn without finish, max_tokens and anything new. A tool call in
			// such an answer can be cut short, so none is run.
			p.Stopped = "stop reason " + string(resp.StopReason)
		}
	}
	p.Title, p.Summary, p.Edits = s.title, s.summary, s.proposed()
	if p.Stopped != "" {
		p.Summary = "The model stopped before it finished: " + p.Stopped + ". This change can be incomplete."
	}
	return p, nil
}

// replay returns the answer as the next message of the conversation. The API
// can send an empty text block but refuses to get one back.
func replay(resp *anthropic.Message) anthropic.MessageParam {
	m := resp.ToParam()
	m.OfAssistant.Content = slices.DeleteFunc(m.OfAssistant.Content, func(b anthropic.ContentBlockParamUnion) bool {
		return b.OfText != nil && strings.TrimSpace(b.OfText.Text) == ""
	})
	return m
}

func (c *Client) count(u *model.Usage, got anthropic.Usage) {
	input := got.InputTokens + got.CacheCreationInputTokens + got.CacheReadInputTokens
	u.Turns++
	u.InputTokens += input
	u.OutputTokens += got.OutputTokens
	c.spent += input + got.OutputTokens
}

// explain says what to do about a failed request. Every failure stops the run
// without an ack; the SDK has already retried those that can pass.
func (c *Client) explain(err error) error {
	var api *anthropic.Error
	if !errors.As(err, &api) {
		return fmt.Errorf("no answer from the Claude API, try again later: %w", err)
	}
	hint := ""
	switch code := api.StatusCode; {
	case code == http.StatusRequestTimeout, code == http.StatusConflict, code == http.StatusTooManyRequests, code >= 500:
		return fmt.Errorf("the Claude API is not available, try again later: %w", err)
	case code == http.StatusUnauthorized:
		hint = ": check ANTHROPIC_API_KEY"
	case code == http.StatusNotFound:
		hint = fmt.Sprintf(": check the model name %q (ANGELIA_AGENT_MODEL)", c.model)
	}
	return fmt.Errorf("the Claude API refused the request and every run will fail until this is fixed%s: %w", hint, err)
}
