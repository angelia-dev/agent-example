// Package cli is the command line of angelia-agent.
package cli

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/angelia-dev/agent-example/internal/angelia"
	"github.com/angelia-dev/agent-example/internal/loop"
	"github.com/angelia-dev/agent-example/internal/model"
	"github.com/angelia-dev/agent-example/internal/notes"
	"github.com/angelia-dev/agent-example/internal/pr"
)

// Exit codes.
const (
	ExitOK            = 0
	ExitFailure       = 1
	ExitScope         = 2 // the token needs a wider scope
	ExitCursorExpired = 3 // the consumer fell behind retention
)

const defaultConsumer = "migration-agent"

var errUsage = errors.New(`usage:
  angelia-agent init [--server URL] [--consumer NAME] [--watch NAME]... [--start latest|earliest]
  angelia-agent run --once [--dry-run] [flags]   (angelia-agent run --help lists them)

Environment: ANGELIA_SERVER, ANGELIA_TOKEN (write scope), GH_TOKEN,
  ANTHROPIC_API_KEY, ANGELIA_AGENT_MODEL (optional)`)

// Run runs one command and returns its exit code. m is nil when no model is
// configured.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer, m model.Model) int {
	stdout, stderr = redact(stdout), redact(stderr)
	err := errUsage
	if len(args) > 0 {
		switch args[0] {
		case "init":
			err = runInit(ctx, args[1:], stdout, stderr)
		case "run":
			err = runOnce(ctx, args[1:], stdout, stderr, m)
		}
	}
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return ExitOK
	}
	_, _ = fmt.Fprintln(stderr, "angelia-agent:", err)
	var p *angelia.Problem
	if errors.As(err, &p) {
		switch {
		case p.Status == http.StatusForbidden && p.RequiredScope != "":
			return ExitScope
		case p.Status == http.StatusGone && p.OldestSeq != nil:
			return ExitCursorExpired
		}
	}
	return ExitFailure
}

// options are the flags of both commands.
type options struct{ consumer, server *string }

func flags(name string, stderr io.Writer) (*flag.FlagSet, options) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs, options{
		consumer: fs.String("consumer", defaultConsumer, "consumer name"),
		server: fs.String("server", "", "URL of Angelia; init, and run without --mcp-url,\n"+
			"need --server or ANGELIA_SERVER"),
	}
}

// serverURL is --server, or ANGELIA_SERVER.
func (o options) serverURL() (string, error) {
	if *o.server != "" {
		return *o.server, nil
	}
	if s := os.Getenv("ANGELIA_SERVER"); s != "" {
		return s, nil
	}
	return "", errors.New("set ANGELIA_SERVER or --server")
}

func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errUsage
	}
	return nil
}

func runInit(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs, o := flags("init", stderr)
	var watches []string
	fs.Func("watch", "watch to follow, repeatable (default: every watch)", func(v string) error {
		watches = append(watches, v)
		return nil
	})
	start := fs.String("start", "latest", "where a new consumer starts: latest or earliest\n(ignored when the consumer exists)")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *start != "latest" && *start != "earliest" {
		return errors.New("--start must be latest or earliest")
	}
	token := os.Getenv("ANGELIA_TOKEN")
	if token == "" {
		return errors.New("ANGELIA_TOKEN is not set")
	}
	server, err := o.serverURL()
	if err != nil {
		return err
	}
	change, err := angelia.PutConsumer(ctx, server, token, *o.consumer, *start, watches)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "consumer %s: %s\n", *o.consumer, change)
	return err
}

func runOnce(ctx context.Context, args []string, stdout, stderr io.Writer, m model.Model) error {
	fs, o := flags("run", stderr)
	once := fs.Bool("once", false, "handle the pending events and exit (required)")
	dryRun := fs.Bool("dry-run", false, "print the pull requests instead of opening them: nothing is\npushed or acknowledged (the model is still called)")
	maxEvents := fs.Int("max-events", 5, "most events to handle in this run")
	mcpURL := fs.String("mcp-url", "", "use the HTTP MCP endpoint, such as https://angelia.example.com/mcp, instead of `angelia mcp`")
	repo := fs.String("repo-dir", ".", "clone of the repository to migrate")
	target := fs.String("target-dir", "sample", "directory the model may edit, inside the repository")
	base := fs.String("base", "", "base branch of the pull requests (default: the current branch)")
	if err := parse(fs, args); err != nil {
		return err
	}
	switch {
	case !*once:
		return errors.New("run needs --once")
	case *maxEvents < 1:
		return errors.New("--max-events must be at least 1")
	case !angelia.ValidName(*o.consumer):
		return fmt.Errorf("invalid consumer name %q", *o.consumer)
	case m == nil:
		// Checked before any event is read, so nothing can be acknowledged.
		return errors.New("ANTHROPIC_API_KEY is not set, so no event is read or acknowledged")
	}

	var prs pr.Opener
	var err error
	if *dryRun {
		prs, err = pr.NewDryRun(ctx, *repo, *base, stdout)
	} else {
		prs, err = pr.NewGH(ctx, *repo, *base)
	}
	if err != nil {
		return err
	}
	var transport mcp.Transport
	if *mcpURL != "" {
		if transport, err = angelia.HTTP(*mcpURL, os.Getenv("ANGELIA_TOKEN")); err != nil {
			return err
		}
	} else {
		server, err := o.serverURL()
		if err != nil {
			return err
		}
		transport = angelia.Stdio(server, stderr)
	}
	client, err := angelia.Connect(ctx, transport)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()
	l := &loop.Loop{
		Angelia: client, Model: m, PRs: prs, Notes: notes.GitHub{Token: os.Getenv("GH_TOKEN")},
		Consumer: *o.consumer, TargetDir: *target, MaxEvents: *maxEvents, DryRun: *dryRun, Log: stderr,
	}
	return l.Run(ctx)
}

// redactor removes the secrets of the environment from everything printed, in
// case a tool or a server repeats one.
type redactor struct{ w io.Writer }

// outputs serialises the writes: the log of `angelia mcp` is copied from
// another goroutine, and stdout and stderr can be the same writer.
var outputs sync.Mutex

func redact(w io.Writer) io.Writer { return redactor{w} }

func (r redactor) Write(p []byte) (int, error) {
	out := p
	for _, name := range []string{"ANGELIA_TOKEN", "GH_TOKEN", "GITHUB_TOKEN", "ANTHROPIC_API_KEY"} {
		if v := os.Getenv(name); v != "" {
			out = bytes.ReplaceAll(out, []byte(v), []byte("[redacted]"))
		}
	}
	outputs.Lock()
	defer outputs.Unlock()
	if _, err := r.w.Write(out); err != nil {
		return 0, err
	}
	return len(p), nil
}
