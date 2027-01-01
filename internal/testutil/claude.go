package testutil

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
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

// NewClaude starts one. A request after the last reply fails the test.
func NewClaude(t testing.TB, replies ...Reply) *Claude {
	c := &Claude{replies: replies}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		c.requests = append(c.requests, Request{r.Header, string(b)})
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

var secretShapes = regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{8,}|gh[oprsu]_[A-Za-z0-9]{16,}|github_pat_\w{16,}|` +
	`ang_[A-Za-z0-9_-]{16,}|A[KS]IA[A-Z0-9]{16}|xox[a-z]-[A-Za-z0-9-]{10,}|AIza[A-Za-z0-9_-]{30,}|` +
	`eyJ[A-Za-z0-9_-]{10,}\.eyJ|-----BEGIN [A-Z ]*PRIVATE KEY|(?i:bearer) [A-Za-z0-9._-]{16,}`)

// SecretShaped reports whether b contains a string shaped like a secret.
func SecretShaped(b []byte) bool { return secretShapes.Match(b) }
