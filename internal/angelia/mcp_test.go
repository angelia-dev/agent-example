package angelia_test

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/angelia-dev/agent-example/internal/angelia"
)

// Bad arguments of the model are an error result. Any other protocol error
// stops the run.
func TestCallWithBadArguments(t *testing.T) {
	code := int64(jsonrpc.CodeInvalidParams)
	s := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "0"}, nil)
	s.AddTool(&mcp.Tool{Name: "latest_version", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return nil, &jsonrpc.Error{Code: code, Message: "watch is required"}
		})
	server, client := mcp.NewInMemoryTransports()
	if _, err := s.Connect(t.Context(), server, nil); err != nil {
		t.Fatal(err)
	}
	c, err := angelia.Connect(t.Context(), client)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if text, isError, err := c.Call(t.Context(), "latest_version", nil); err != nil || !isError || text != "watch is required" {
		t.Errorf("%q, %v, %v", text, isError, err)
	}
	code = jsonrpc.CodeInternalError
	if _, _, err := c.Call(t.Context(), "latest_version", nil); err == nil {
		t.Error("no error")
	}
}
