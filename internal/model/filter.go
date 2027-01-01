package model

import (
	"context"
	"encoding/json"
	"slices"
)

// allowed are the only MCP tools a model may see or call.
var allowed = []string{"list_watches", "latest_version"}

// ReadOnly hides every tool of t but list_watches and latest_version.
func ReadOnly(t Tools) Tools { return readOnly{t} }

type readOnly struct{ all Tools }

func (r readOnly) Tools(ctx context.Context) ([]Tool, error) {
	tools, err := r.all.Tools(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(tools, func(t Tool) bool { return !slices.Contains(allowed, t.Name) }), nil
}

// Call answers a tool_use for any other tool with an error result, without
// calling it.
func (r readOnly) Call(ctx context.Context, name string, args json.RawMessage) (string, bool, error) {
	if !slices.Contains(allowed, name) {
		return "this tool is not available", true, nil
	}
	return r.all.Call(ctx, name, args)
}
