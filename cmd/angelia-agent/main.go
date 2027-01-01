// Command angelia-agent reads release events from Angelia over MCP and opens
// a draft migration pull request.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/angelia-dev/agent-example/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// The model client comes with sub-story 82-C. Until then no model is
	// configured and run refuses to start.
	code := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr, nil)
	stop()
	os.Exit(code)
}
