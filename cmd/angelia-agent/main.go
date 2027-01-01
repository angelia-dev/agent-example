// Command angelia-agent reads release events from Angelia over MCP and opens
// a draft migration pull request.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/angelia-dev/agent-example/internal/claude"
	"github.com/angelia-dev/agent-example/internal/cli"
	"github.com/angelia-dev/agent-example/internal/model"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr, newModel())
	stop()
	os.Exit(code)
}

// newModel returns nil without a key, and then run refuses to start.
func newModel() model.Model {
	key := os.Getenv("ANTHROPIC_API_KEY")
	if key == "" {
		return nil
	}
	return claude.New(key, os.Getenv("ANGELIA_AGENT_MODEL"))
}
