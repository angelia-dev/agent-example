package testutil

import (
	"context"

	"github.com/angelia-dev/agent-example/internal/guard"
	"github.com/angelia-dev/agent-example/internal/model"
)

// Model is a fake model.
type Model func(ctx context.Context, req model.Request) (model.Proposal, error)

// Propose implements model.Model.
func (m Model) Propose(ctx context.Context, req model.Request) (model.Proposal, error) {
	return m(ctx, req)
}

// Bump proposes a new content for compose.yaml that differs for every event.
func Bump() Model {
	return func(_ context.Context, req model.Request) (model.Proposal, error) {
		return model.Proposal{
			Title:   "chore: bump widget",
			Summary: "Bumps the pin.",
			Edits:   []guard.Edit{{Path: "compose.yaml", Content: append([]byte("# bumped for "), req.Event...)}},
		}, nil
	}
}
