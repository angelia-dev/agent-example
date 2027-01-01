package angelia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/angelia-dev/agent-example/internal/model"
)

// callTimeout bounds one MCP request.
const callTimeout = time.Minute

// Client is an MCP session with Angelia.
type Client struct {
	session *mcp.ClientSession
}

// passed are the variables `angelia mcp` gets: what it needs to find its
// configuration, reach the server and trust it. Names that start with XDG_ or
// ANGELIA_ pass too.
var passed = []string{
	"PATH", "HOME", "TMPDIR",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY",
	"http_proxy", "https_proxy", "no_proxy", "all_proxy",
	"SSL_CERT_FILE", "SSL_CERT_DIR",
}

// Stdio starts `angelia mcp` from PATH for the instance at server. It reads
// ANGELIA_TOKEN from its environment; the token never goes on its command
// line. It gets none of the other secrets of the agent.
func Stdio(server string, logs io.Writer) mcp.Transport {
	cmd := exec.Command("angelia", "mcp") // ends when the session closes its stdin
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if slices.Contains(passed, name) || strings.HasPrefix(name, "XDG_") || strings.HasPrefix(name, "ANGELIA_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "ANGELIA_SERVER="+server) // the last one wins
	cmd.Stderr = logs
	return &mcp.CommandTransport{Command: cmd}
}

// HTTP talks to the /mcp endpoint at endpoint with the bearer token.
func HTTP(endpoint, token string) (mcp.Transport, error) {
	if _, err := checkURL(endpoint); err != nil {
		return nil, err
	}
	if token == "" {
		return nil, errors.New("ANGELIA_TOKEN is not set")
	}
	return &mcp.StreamableClientTransport{
		Endpoint:             endpoint,
		HTTPClient:           httpClient(token),
		DisableStandaloneSSE: true,
	}, nil
}

// Connect opens a session over t.
func Connect(ctx context.Context, t mcp.Transport) (*Client, error) {
	c := mcp.NewClient(&mcp.Implementation{Name: "angelia-agent", Version: "dev"}, nil)
	// The context lives as long as the session, so it has no timeout here.
	s, err := c.Connect(ctx, t, nil)
	if err != nil {
		return nil, fmt.Errorf("connect to angelia over MCP: %w", err)
	}
	return &Client{session: s}, nil
}

// Close ends the session.
func (c *Client) Close() error { return c.session.Close() }

// call runs a tool and returns its JSON text. isError means the text is a
// problem document.
func (c *Client) call(ctx context.Context, name string, args any) (text string, isError bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	res, err := c.session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return "", false, fmt.Errorf("%s: %w", name, err)
	}
	for _, content := range res.Content {
		if t, ok := content.(*mcp.TextContent); ok {
			return t.Text, res.IsError, nil
		}
	}
	return "", false, fmt.Errorf("%s: the result has no text", name)
}

func (c *Client) decode(ctx context.Context, name string, args, out any) error {
	text, isError, err := c.call(ctx, name, args)
	if err != nil {
		return err
	}
	if isError {
		return fmt.Errorf("%s: %w", name, parseProblem([]byte(text), 0))
	}
	if err := json.Unmarshal([]byte(text), out); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// EventsSince reads up to limit events after the consumer's cursor.
func (c *Client) EventsSince(ctx context.Context, consumer string, limit int) (Page, error) {
	var p Page
	err := c.decode(ctx, "events_since", map[string]any{"consumer": consumer, "limit": limit}, &p)
	return p, err
}

// Ack moves the consumer's cursor to seq.
func (c *Client) Ack(ctx context.Context, consumer string, seq int64) error {
	var out struct{}
	return c.decode(ctx, "ack_event", map[string]any{"consumer": consumer, "seq": seq}, &out)
}

// Tools lists every tool of the server. Wrap the client in model.ReadOnly
// before giving it to a model.
func (c *Client) Tools(ctx context.Context) ([]model.Tool, error) {
	var tools []model.Tool
	for t, err := range c.session.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("list tools: %w", err)
		}
		tools = append(tools, model.Tool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema})
	}
	return tools, nil
}

// Call runs a tool for the model.
func (c *Client) Call(ctx context.Context, name string, args json.RawMessage) (string, bool, error) {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	text, isError, err := c.call(ctx, name, args)
	// Bad arguments are the model's mistake, not a failure of the server.
	var rpc *jsonrpc.Error
	if errors.As(err, &rpc) && rpc.Code == jsonrpc.CodeInvalidParams {
		return rpc.Message, true, nil
	}
	return text, isError, err
}
