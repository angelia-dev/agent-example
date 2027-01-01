//go:build live

package claude_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/angelia-dev/agent-example/internal/claude"
	"github.com/angelia-dev/agent-example/internal/testutil"
)

var record = flag.Bool("record", false, "replace testdata/transcripts/migrate.json with the answers of this run")

// TestLive runs the migration of TestMigrate with the real API.
func TestLive(t *testing.T) {
	apiKey := os.Getenv("ANTHROPIC_API_KEY")
	if apiKey == "" {
		t.Skip("ANTHROPIC_API_KEY is not set")
	}
	tr := testutil.Transcript{Comment: "Recorded from the API by make record."}
	c := claude.New(apiKey, os.Getenv("ANGELIA_AGENT_MODEL"), option.WithMiddleware(
		func(r *http.Request, next option.MiddlewareNext) (*http.Response, error) {
			resp, err := next(r)
			if err != nil || resp.StatusCode != http.StatusOK { // a retry is not part of the transcript
				return resp, err
			}
			b, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			resp.Body = io.NopCloser(bytes.NewReader(b))
			tr.Replies = append(tr.Replies, testutil.Reply{Status: resp.StatusCode, Body: b})
			return resp, err
		}))
	p, err := c.Propose(t.Context(), compose(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("usage: %+v", p.Usage)
	if p.Stopped != "" || len(p.Edits) != 1 || !strings.Contains(string(p.Edits[0].Content), "widget:1.1.0") {
		t.Fatalf("proposal = %+v", p)
	}
	if !*record {
		return
	}
	out, err := json.MarshalIndent(tr, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if testutil.SecretShaped(out) {
		t.Fatal("an answer contains a string shaped like a secret: nothing was written")
	}
	if err := os.WriteFile("testdata/transcripts/migrate.json", append(out, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}
