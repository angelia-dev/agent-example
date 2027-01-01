// Package model is the boundary between the harness and the language model.
//
// The model only reads data and proposes file contents. It never writes a
// file, runs a command or sees a token: the harness does all of that.
package model

import (
	"context"
	"encoding/json"
	"errors"
	"unicode/utf8"

	"github.com/angelia-dev/agent-example/internal/guard"
)

// ErrBudget means that earlier events used up the token budget of the run. The
// run ends normally and the next one starts at this event with a new budget.
var ErrBudget = errors.New("the token budget of this run is used up")

// Model proposes the migration for one release.
type Model interface {
	// Propose returns the edits for one release. An error stops the run and the
	// event is not acknowledged: a later run tries again. Refused, or no edit,
	// means the event is deliberately skipped. Usage is set in every case.
	Propose(ctx context.Context, req Request) (Proposal, error)
}

// Request is what the model gets for one release.
type Request struct {
	// Event is the CloudEvents envelope as JSON. It is untrusted data.
	Event json.RawMessage
	// Notes are the release notes. They are untrusted data.
	Notes Notes
	// Files reads the target directory, and nothing else.
	Files Files
	// Tools are the read-only MCP tools.
	Tools Tools
}

// MaxNotes is the most bytes of release notes a model gets.
const MaxNotes = 16384

// Notes is the text of the release notes, empty when there are none.
type Notes struct {
	Body string
	// Truncated is true when Body is only the start of the notes.
	Truncated bool
}

// Cut returns at most limit bytes of s, cut between two characters, and
// whether something was cut.
func Cut(s string, limit int) (string, bool) {
	if len(s) <= limit {
		return s, false
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit], true
}

// Files reads the files of the target directory. Paths are relative to it,
// with forward slashes.
type Files interface {
	List() ([]string, error)
	Read(path string) ([]byte, error)
	// Check says whether a file at path could be edited.
	Check(path string) error
}

// Proposal is the model's answer.
type Proposal struct {
	// Title and Summary are untrusted text for the pull request.
	Title   string
	Summary string
	Edits   []guard.Edit
	// Refused is true when the model refused the request.
	Refused bool
	// Stopped says why the model ended before it was done, or is empty.
	Stopped string
	Usage   Usage
}

// Usage is what one event cost.
type Usage struct {
	Model string
	Turns int
	// InputTokens include the tokens written to and read from the cache.
	InputTokens, OutputTokens int64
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
