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
	// Without a key there is no model, and run refuses to start.
	var m model.Model
	if key := os.Getenv("ANTHROPIC_API_KEY"); key != "" {
		m = claude.New(key, os.Getenv("ANGELIA_AGENT_MODEL"))
	}
	code := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr, m)
	stop()
	os.Exit(code)
}
