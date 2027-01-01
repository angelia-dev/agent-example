// Package pr opens the draft pull request of a release.
package pr

import "context"

// Label is put on every pull request of the agent. It must exist in the
// repository.
const Label = "angelia-agent"

// Opener finds and opens pull requests.
type Opener interface {
	// Find reports whether a pull request for the event already exists on
	// branch. It fails when another open pull request uses the branch.
	Find(ctx context.Context, branch, eventID string) (bool, error)
	// Checkout gives a fresh copy of the base branch.
	Checkout(ctx context.Context) (Checkout, error)
}

// Checkout is a temporary working copy.
type Checkout interface {
	// Dir is the root of the working copy.
	Dir() string
	// Open commits the files, pushes them to the branch and opens a draft
	// pull request. It returns its URL.
	Open(ctx context.Context, c Change) (string, error)
	// Close removes the working copy.
	Close() error
}

// Change is one pull request to open.
type Change struct {
	Branch  string
	EventID string
	// Subject is the first line of the commit message.
	Subject string
	Title   string
	Body    string
	// Files are the changed files, relative to the root.
	Files []string
}
