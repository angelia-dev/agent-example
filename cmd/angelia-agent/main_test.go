package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/angelia-dev/agent-example/internal/cli"
	"github.com/angelia-dev/agent-example/internal/model"
)

func TestEmptyKeyStopsTheRun(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "synthetic")
	var out strings.Builder
	code := cli.Run(t.Context(), []string{"run", "--once"}, &out, &out, newModel())
	if code != cli.ExitFailure || !strings.Contains(out.String(), "ANTHROPIC_API_KEY is not set") {
		t.Errorf("code %d, %q", code, out.String())
	}
}

type noTools struct{}

func (noTools) Tools(context.Context) ([]model.Tool, error) { return nil, nil }

func (noTools) Call(context.Context, string, json.RawMessage) (string, bool, error) {
	return "", false, nil
}

type roundTrip func(*http.Request) *http.Response

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }

func TestModelFromTheEnvironment(t *testing.T) {
	network := http.DefaultTransport
	defer func() { http.DefaultTransport = network }()
	var sent struct{ Model string }
	http.DefaultTransport = roundTrip(func(r *http.Request) *http.Response {
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			t.Error(err)
		}
		w := httptest.NewRecorder()
		w.WriteHeader(http.StatusBadRequest)
		return w.Result()
	})
	t.Setenv("ANTHROPIC_API_KEY", "synthetic")
	for env, want := range map[string]string{"": "claude-opus-5-5", "claude-sonnet-5-5": "claude-sonnet-5-5"} {
		t.Setenv("ANGELIA_AGENT_MODEL", env)
		_, err := newModel().Propose(t.Context(), model.Request{Event: json.RawMessage(`{"data":{}}`), Tools: noTools{}})
		if err == nil || sent.Model != want {
			t.Errorf("ANGELIA_AGENT_MODEL=%q: model %q, %v", env, sent.Model, err)
		}
	}
}
