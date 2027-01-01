// Package model is the boundary between the harness and the language model.
//
// The model only reads data and proposes file contents. It never writes a
// file, runs a command or sees a token: the harness does all of that.
package model

import (
	"context"
	"encoding/json"

	"github.com/angelia-dev/agent-example/internal/guard"
)

// Model proposes the migration for one release. Sub-story 82-C implements it.
type Model interface {
	// Propose returns the edits for one release. An error means a transient
	// failure (for example a 429 or 5xx after retries): the run stops and the
	// event is not acknowledged. Refused, or no edit, means the event is
	// deliberately skipped.
	Propose(ctx context.Context, req Request) (Proposal, error)
}

// Request is what the model gets for one release.
type Request struct {
	// Event is the CloudEvents envelope as JSON. It is untrusted data.
	Event json.RawMessage
	// Files reads the target directory, and nothing else.
	Files Files
	// Tools are the read-only MCP tools.
	Tools Tools
}

// Files reads the files of the target directory. Paths are relative to it,
// with forward slashes.
type Files interface {
	List() ([]string, error)
	Read(path string) ([]byte, error)
}

// Proposal is the model's answer.
type Proposal struct {
	// Title and Summary are untrusted text for the pull request.
	Title   string
	Summary string
	Edits   []guard.Edit
	// Refused is true when the model refused the request.
	Refused bool
}

// Tool describes one tool offered to the model.
type Tool struct {
	Name        string
	Description string
	InputSchema any
}

// Tools lists and runs tools.
type Tools interface {
	Tools(ctx context.Context) ([]Tool, error)
	// Call runs a tool. result is sent back to the model as the tool_result;
	// isError marks an error result.
	Call(ctx context.Context, name string, args json.RawMessage) (result string, isError bool, err error)
}
