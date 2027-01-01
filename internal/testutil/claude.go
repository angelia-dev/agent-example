package testutil

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// Transcript is a file of testdata/transcripts.
type Transcript struct {
	Comment string  `json:"comment"`
	Replies []Reply `json:"replies"`
}

// Reply is one HTTP answer of the Messages API.
type Reply struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

// Call is a tool call of a reply.
type Call struct {
	Name  string
	Input string // JSON
}

// ToolUse is a reply with these tool calls.
func ToolUse(calls ...Call) Reply {
	content := ""
	for i, c := range calls {
		if i > 0 {
			content += ","
		}
		content += fmt.Sprintf(`{"type":"tool_use","id":"toolu_%d","name":%q,"input":%s}`, i, c.Name, c.Input)
	}
	return Message("tool_use", content, 100)
}

// Message is a reply with this stop reason, content (JSON, without the
// brackets) and number of input tokens.
func Message(stop, content string, input int) Reply {
	return Reply{http.StatusOK, json.RawMessage(fmt.Sprintf(`{"id":"msg_1","type":"message","role":"assistant","model":"m",
		"content":[%s],"stop_reason":%q,"stop_sequence":null,"usage":{"input_tokens":%d,"output_tokens":10}}`, content, stop, input))}
}

// APIError is an error reply.
func APIError(status int) Reply {
	return Reply{status, json.RawMessage(`{"type":"error","error":{"type":"some_error","message":"synthetic"}}`)}
}

// Load reads a transcript.
func Load(t testing.TB, file string) []Reply {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var tr Transcript
	if err := json.Unmarshal(b, &tr); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	return tr.Replies
}

// Request is what the fake Messages API got.
type Request struct {
	Header http.Header
	Body   string
}

// Claude is a fake Messages API that gives its replies in order.
type Claude struct {
	URL      string
	mu       sync.Mutex
	replies  []Reply
	requests []Request
}

// NewClaude starts one. A request after the last reply, or one that the API
// would refuse, fails the test.
func NewClaude(t testing.TB, replies ...Reply) *Claude {
	c := &Claude{replies: replies}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		c.requests = append(c.requests, Request{r.Header, string(b)})
		if err := checkMessages(b); err != nil {
			t.Errorf("the API would refuse this request: %v", err)
		}
		reply := APIError(http.StatusBadRequest)
		switch {
		case r.Method != http.MethodPost || r.URL.Path != "/v1/messages":
			t.Errorf("request %s %s", r.Method, r.URL)
		case len(c.replies) == 0:
			t.Error("a request after the last reply")
		default:
			reply, c.replies = c.replies[0], c.replies[1:]
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After-Ms", "1") // keeps the retries of the SDK short
		w.WriteHeader(reply.Status)
		_, _ = w.Write(reply.Body)
	}))
	t.Cleanup(srv.Close)
	c.URL = srv.URL
	return c
}

// Requests returns what the API got so far.
func (c *Claude) Requests() []Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.requests
}

// checkMessages applies two rules of the API: no text block is empty, and the
// message after a tool_use answers each id exactly once.
func checkMessages(request []byte) error {
	type block struct {
		Type      string  `json:"type"`
		Text      string  `json:"text"`
		ID        string  `json:"id"`
		ToolUseID string  `json:"tool_use_id"`
		Content   []block `json:"content"`
	}
	var body struct {
		System   []block `json:"system"`
		Messages []struct {
			Content []block `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(request, &body); err != nil {
		return err
	}
	blank := func(blocks []block) bool {
		for _, b := range blocks {
			if b.Type == "text" && strings.TrimSpace(b.Text) == "" {
				return true
			}
		}
		return false
	}
	if blank(body.System) {
		return errors.New("empty text in system")
	}
	open := map[string]bool{} // the tool_use ids of the previous message
	for i, m := range body.Messages {
		next := map[string]bool{}
		if len(m.Content) == 0 || blank(m.Content) {
			return fmt.Errorf("message %d: empty content or text", i)
		}
		for _, b := range m.Content {
			switch b.Type {
			case "tool_use":
				if next[b.ID] {
					return fmt.Errorf("message %d: tool_use %s twice", i, b.ID)
				}
				next[b.ID] = true
			case "tool_result":
				if !open[b.ToolUseID] {
					return fmt.Errorf("message %d: tool_result %s answers no open tool_use", i, b.ToolUseID)
				}
				delete(open, b.ToolUseID)
				if blank(b.Content) {
					return fmt.Errorf("message %d: empty tool_result %s", i, b.ToolUseID)
				}
			}
		}
		if len(open) > 0 {
			return fmt.Errorf("message %d: %d tool_use without a result", i, len(open))
		}
		open = next
	}
	if len(open) > 0 {
		return errors.New("the last tool_use has no result")
	}
	return nil
}

var secretShapes = regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{8,}|gh[oprsu]_[A-Za-z0-9]{16,}|github_pat_\w{16,}|` +
	`ang_[A-Za-z0-9_-]{16,}|A[KS]IA[A-Z0-9]{16}|xox[a-z]-[A-Za-z0-9-]{10,}|AIza[A-Za-z0-9_-]{30,}|` +
	`eyJ[A-Za-z0-9_-]{10,}\.eyJ|-----BEGIN [A-Z ]*PRIVATE KEY|(?i:bearer) [A-Za-z0-9._-]{16,}`)

// SecretShaped reports whether b contains a string shaped like a secret.
func SecretShaped(b []byte) bool { return secretShapes.Match(b) }
