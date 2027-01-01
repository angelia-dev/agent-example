// Package testutil holds the fakes of the tests: Angelia's MCP tools, a model,
// gh and a git repository. It is not part of the agent.
package testutil

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// contract is api/mcp/tools.v1.json of angelia, vendored unchanged. SPEC_VERSION
// next to it names the spec release.
//
//go:embed testdata/tools.v1.json
var contract []byte

// Angelia serves the tools of the contract from memory.
type Angelia struct {
	mu sync.Mutex
	// Events are the events_since items, in seq order.
	Events []map[string]any
	// Acked is the cursor of the one consumer.
	Acked int64
	// Pages, when set, are returned by events_since in order instead of Events.
	Pages []map[string]any
	// Fail maps a tool name to the problem its calls answer with.
	Fail map[string]map[string]any
	// Calls are the tool names in call order.
	Calls []string
}

// Event builds an events_since item for a new release.
func Event(seq int64, watch, version string) map[string]any {
	return map[string]any{
		"seq":          seq,
		"ref_event_id": nil,
		"event": map[string]any{
			"specversion": "1.0",
			"type":        "dev.angelia.release.published.v1",
			"source":      "angelia://test/watches/01JBX1Z3M4N5P6Q7R8S9T0V1W2",
			"id":          EventID(seq),
			"subject":     "npm:" + watch + "@" + version,
			"data": map[string]any{
				"source": "npm", "package": watch, "version": version,
				"purl":  "pkg:npm/" + watch + "@" + version,
				"urls":  map[string]any{"release": "https://registry.example.org/" + watch, "changelog": nil, "artifact": nil, "repository": nil},
				"notes": nil,
				"watch": map[string]any{"name": watch},
			},
		},
	}
}

// EventID is the id of the event with this seq.
func EventID(seq int64) string { return fmt.Sprintf("01JC0F3K4M5N6P7Q8R9S%06d", seq) }

// Server builds an MCP server over the fake.
func (a *Angelia) Server(t testing.TB) *mcp.Server {
	var c struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(contract, &c); err != nil {
		t.Fatal(err)
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "fake-angelia", Version: "0"}, nil)
	for _, tool := range c.Tools {
		s.AddTool(&mcp.Tool{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema},
			func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return a.call(req.Params.Name, req.Params.Arguments), nil
			})
	}
	return s
}

// Transport connects a client to the fake in memory.
func (a *Angelia) Transport(t testing.TB) mcp.Transport {
	server, client := mcp.NewInMemoryTransports()
	session, err := a.Server(t).Connect(context.Background(), server, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return client
}

// HTTPHandler serves the fake as Streamable HTTP, like /mcp.
func (a *Angelia) HTTPHandler(t testing.TB) http.Handler {
	s := a.Server(t)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
}

// Called returns how often a tool was called.
func (a *Angelia) Called(name string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, c := range a.Calls {
		if c == name {
			n++
		}
	}
	return n
}

// Cursor returns the acked position.
func (a *Angelia) Cursor() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.Acked
}

func result(v any, isError bool) *mcp.CallToolResult {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return &mcp.CallToolResult{IsError: isError, Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}

func (a *Angelia) call(name string, raw json.RawMessage) *mcp.CallToolResult {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.Calls = append(a.Calls, name)
	if p := a.Fail[name]; p != nil {
		return result(p, true)
	}
	var in struct {
		Limit int   `json:"limit"`
		Seq   int64 `json:"seq"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return result(map[string]any{"status": 400, "title": "bad arguments"}, true)
	}
	switch name {
	case "events_since":
		if len(a.Pages) > 0 {
			p := a.Pages[0]
			a.Pages = a.Pages[1:]
			return result(p, false)
		}
		items, next := []map[string]any{}, a.Acked
		more := false
		for _, e := range a.Events {
			if seq := e["seq"].(int64); seq > a.Acked {
				if len(items) == in.Limit {
					more = true
					break
				}
				items, next = append(items, e), seq
			}
		}
		return result(map[string]any{"items": items, "next_after": next, "has_more": more}, false)
	case "ack_event":
		a.Acked = max(a.Acked, in.Seq)
		return result(map[string]any{"consumer": "migration-agent", "acked_seq": a.Acked}, false)
	}
	return result(map[string]any{"items": []any{}, "next_cursor": nil}, false)
}
