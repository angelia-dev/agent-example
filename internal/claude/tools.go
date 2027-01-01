package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/param"

	"github.com/angelia-dev/agent-example/internal/guard"
	"github.com/angelia-dev/agent-example/internal/model"
)

// Limits on what the tools return to the model.
const (
	maxRelease = 32 << 10 // the event, without its notes
	// maxResult bounds one result. A larger file could not be proposed again
	// within maxTokens anyway.
	maxResult = 48 << 10
	maxEvent  = 256 << 10 // all results of one event
)

// toolParams describes the file tools and the read-only tools of Angelia.
func toolParams(remote []model.Tool) []anthropic.ToolUnionParam {
	text := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	local := func(name, description string, properties map[string]any) anthropic.ToolUnionParam {
		return anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{
			Name:        name,
			Description: anthropic.String(description),
			InputSchema: anthropic.ToolInputSchemaParam{
				Properties:  properties,
				Required:    slices.Sorted(maps.Keys(properties)),
				ExtraFields: map[string]any{"additionalProperties": false},
			},
		}}
	}
	path := text("Path relative to the target directory, such as compose.yaml.")
	tools := []anthropic.ToolUnionParam{
		local("list_files", "List the files of the target directory, one path per line. Call this first.", map[string]any{}),
		local("read_file", "Read a text file of the target directory. If you already proposed an edit of it, this returns your version.",
			map[string]any{"path": path}),
		local("propose_edit", "Propose the full new content of a file, new or existing. A second call for the same path replaces the first. "+
			"Dotfiles and workflows are refused.",
			map[string]any{"path": path, "content": text("The complete new content of the file, not a diff.")}),
		local("finish", "End the work. Call this once, after the last edit, or without any edit when nothing needs to change.",
			map[string]any{
				"title":   text("Title of the pull request, one line of at most 100 characters."),
				"summary": text("Summary for the reviewer, in plain text."),
			}),
	}
	for _, t := range remote {
		tools = append(tools, anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{
			Name:        t.Name,
			Description: anthropic.String(t.Description),
			InputSchema: param.Override[anthropic.ToolInputSchemaParam](t.InputSchema),
		}})
	}
	return tools
}

// session is the state of the tools for one event.
type session struct {
	files    model.Files
	remote   model.Tools
	edits    map[string]string // proposed content by path
	returned int               // bytes returned to the model
	title    string
	summary  string
	finished bool
}

// proposed returns the edits, sorted by path.
func (s *session) proposed() []guard.Edit {
	var edits []guard.Edit
	for _, path := range slices.Sorted(maps.Keys(s.edits)) {
		edits = append(edits, guard.Edit{Path: path, Content: []byte(s.edits[path])})
	}
	return edits
}

// errTool is a mistake of the model. It gets the message as an error result
// and can try again.
type errTool string

func (e errTool) Error() string { return string(e) }

// run answers every tool call of one turn. An error stops the run.
func (s *session) run(ctx context.Context, content []anthropic.ContentBlockUnion) ([]anthropic.ContentBlockParamUnion, error) {
	var results []anthropic.ContentBlockParamUnion
	failed := false
	finish := -1 // the index of the finish result
	for _, block := range content {
		use, ok := block.AsAny().(anthropic.ToolUseBlock)
		if !ok {
			continue
		}
		text, err := s.call(ctx, use.Name, use.Input)
		if err == nil && s.returned+len(text) > maxEvent {
			err = errTool("the tools returned too much data for this event: finish with what you have")
		}
		var mistake errTool
		switch {
		case errors.As(err, &mistake):
			failed = true
			text = mistake.Error()
		case err != nil:
			return nil, err
		case use.Name == "finish":
			finish = len(results)
		}
		if strings.TrimSpace(text) == "" {
			text = "(empty)" // the API refuses an empty text block
		}
		s.returned += len(text)
		results = append(results, anthropic.NewToolResultBlock(use.ID, text, err != nil))
	}
	// Do not end on an edit that was refused in the same turn.
	if finish >= 0 && failed {
		s.finished = false
		id := results[finish].OfToolResult.ToolUseID
		results[finish] = anthropic.NewToolResultBlock(id, "another call of this turn failed: correct it if it matters, then call finish again", true)
	}
	return results, nil
}

func (s *session) call(ctx context.Context, name string, input json.RawMessage) (string, error) {
	switch name {
	case "list_files":
		if err := decode(input, &struct{}{}); err != nil {
			return "", err
		}
		return s.listFiles()
	case "read_file":
		var in struct{ Path *string }
		if err := decode(input, &in, &in.Path); err != nil {
			return "", err
		}
		return s.readFile(*in.Path)
	case "propose_edit":
		var in struct{ Path, Content *string }
		if err := decode(input, &in, &in.Path, &in.Content); err != nil {
			return "", err
		}
		return s.proposeEdit(*in.Path, *in.Content)
	case "finish":
		var in struct{ Title, Summary *string }
		if err := decode(input, &in, &in.Title, &in.Summary); err != nil {
			return "", err
		}
		if strings.TrimSpace(*in.Title) == "" || strings.TrimSpace(*in.Summary) == "" {
			return "", errTool("title and summary cannot be empty")
		}
		s.title, s.summary, s.finished = *in.Title, *in.Summary, true
		return "done", nil
	}
	// Angelia checks the arguments. The harness refuses any tool but the two
	// read-only ones.
	text, isError, err := s.remote.Call(ctx, name, input)
	if err != nil {
		return "", err
	}
	text = shorten(text)
	if isError {
		return "", errTool(text)
	}
	return text, nil
}

// decode reads the input of a tool. It refuses unknown fields and a field of
// required that is missing or null.
func decode(input json.RawMessage, into any, required ...**string) error {
	d := json.NewDecoder(bytes.NewReader(input))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return errTool("invalid input: " + err.Error())
	}
	for _, field := range required {
		if *field == nil {
			return errTool("invalid input: a required field is missing")
		}
	}
	return nil
}

func shorten(s string) string {
	s, more := model.Cut(s, maxResult)
	if more {
		s += "\n[cut]"
	}
	return s
}

func (s *session) listFiles() (string, error) {
	files, err := s.files.List()
	if err != nil {
		return "", err
	}
	for path := range s.edits {
		if !slices.Contains(files, path) {
			files = append(files, path)
		}
	}
	slices.Sort(files)
	return shorten(strings.Join(files, "\n")), nil
}

func (s *session) readFile(path string) (string, error) {
	content, ok := s.edits[path]
	if !ok {
		b, err := s.files.Read(path)
		if err != nil {
			return "", errTool(err.Error())
		}
		content = string(b)
	}
	// A part of a file would come back as an edit without the rest.
	if len(content) > maxResult {
		return "", errTool(fmt.Sprintf("the file is larger than %d bytes, so it cannot be migrated here", maxResult))
	}
	if !utf8.ValidString(content) {
		return "", errTool("not a text file")
	}
	return content, nil
}

func (s *session) proposeEdit(path, content string) (string, error) {
	if err := s.files.Check(path); err != nil {
		return "", errTool(err.Error())
	}
	old, again := s.edits[path]
	if !again && len(s.edits) == guard.MaxFiles {
		return "", errTool(fmt.Sprintf("at most %d files", guard.MaxFiles))
	}
	total := len(content) - len(old)
	for _, c := range s.edits {
		total += len(c)
	}
	if total > guard.MaxBytes {
		return "", errTool(fmt.Sprintf("at most %d bytes in all edits", guard.MaxBytes))
	}
	s.edits[path] = content
	return "recorded", nil
}
