// Package loop handles release events one at a time and acknowledges each one
// only after it is handled: its pull request exists, or it is deliberately
// skipped. Any other failure stops the run, so the next run starts again at
// the same event. A dry run acknowledges nothing.
package loop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"

	"github.com/angelia-dev/agent-example/internal/angelia"
	"github.com/angelia-dev/agent-example/internal/guard"
	"github.com/angelia-dev/agent-example/internal/model"
	"github.com/angelia-dev/agent-example/internal/notes"
	"github.com/angelia-dev/agent-example/internal/pr"
)

// Loop is one run.
type Loop struct {
	Angelia   *angelia.Client
	Model     model.Model
	PRs       pr.Opener
	Notes     notes.GitHub
	Consumer  string
	TargetDir string
	MaxEvents int
	// DryRun acknowledges nothing and looks at one page only, because without
	// an acknowledgement the next page would be the same one.
	DryRun bool
	Log    io.Writer
}

var ulid = regexp.MustCompile(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`)

// Run handles up to MaxEvents events in seq order.
func (l *Loop) Run(ctx context.Context) error {
	acked := int64(-1) // the last position acknowledged in this run
	for handled := 0; handled < l.MaxEvents; {
		page, err := l.Angelia.EventsSince(ctx, l.Consumer, min(l.MaxEvents-handled, 100))
		if err != nil {
			return err
		}
		if len(page.Items) == 0 {
			if l.DryRun {
				_, _ = fmt.Fprintf(l.Log, "dry run: no pending event on the first page (more pages: %t)\n", page.HasMore)
				return nil
			}
			// The server scanned events that the filter leaves out. Move the
			// cursor past them, or a quiet consumer falls behind retention.
			if page.NextAfter <= acked {
				return nil
			}
			acked = page.NextAfter
			if err := l.Angelia.Ack(ctx, l.Consumer, acked); err != nil {
				return err
			}
			if !page.HasMore {
				return nil
			}
			continue
		}
		for _, r := range page.Items {
			if handled == l.MaxEvents {
				break
			}
			err := l.handle(ctx, r)
			if errors.Is(err, model.ErrBudget) {
				l.logf(r, "left for the next run: %v", err)
				return nil
			}
			if err != nil {
				return fmt.Errorf("event seq %d: %w", r.Seq, err)
			}
			handled++
			if l.DryRun {
				continue
			}
			if err := l.Angelia.Ack(ctx, l.Consumer, r.Seq); err != nil {
				return fmt.Errorf("event seq %d: %w", r.Seq, err)
			}
			acked = r.Seq
		}
		if l.DryRun {
			return nil
		}
	}
	return nil
}

func (l *Loop) logf(r angelia.Record, format string, args ...any) {
	_, _ = fmt.Fprintf(l.Log, "event seq %d: "+format+"\n", append([]any{r.Seq}, args...)...)
}

// handle returns nil when the event can be acknowledged.
func (l *Loop) handle(ctx context.Context, r angelia.Record) error {
	e := r.Event
	if e.Type != angelia.TypePublished {
		l.logf(r, "skipped: not a new release")
		return nil
	}
	if !ulid.MatchString(e.ID) {
		return errors.New("the event id is not a ULID")
	}
	name := branch(e.Data.Watch.Name, e.Data.Version)
	found, err := l.PRs.Find(ctx, name)
	if err != nil {
		return err
	}
	if found {
		l.logf(r, "skipped: its pull request already exists")
		return nil
	}

	checkout, err := l.PRs.Checkout(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if err := checkout.Close(); err != nil {
			l.logf(r, "could not remove the working copy: %v", err)
		}
	}()
	dir, err := guard.Open(checkout.Dir(), l.TargetDir)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()

	text, missing, err := l.Notes.Of(ctx, e.Data)
	if err != nil {
		return fmt.Errorf("release notes: %w", err)
	}
	if missing != "" {
		l.logf(r, "no release notes: %s", missing)
	}
	p, err := l.Model.Propose(ctx, model.Request{Event: e.Raw, Notes: text, Files: dir, Tools: model.ReadOnly(l.Angelia)})
	if u := p.Usage; u.Turns > 0 {
		l.logf(r, "model %s, %d turns, %d input tokens, %d output tokens", u.Model, u.Turns, u.InputTokens, u.OutputTokens)
	}
	if err != nil {
		return fmt.Errorf("model: %w", err)
	}
	if p.Stopped != "" {
		l.logf(r, "the model stopped early: %s", p.Stopped)
	}
	if p.Refused || len(p.Edits) == 0 {
		l.logf(r, "skipped: the model refused or proposed no edit")
		return nil
	}
	files, err := dir.Apply(p.Edits)
	if errors.Is(err, guard.ErrRejected) {
		l.logf(r, "skipped: %v", err)
		return nil
	}
	if err != nil {
		return err
	}
	if len(files) == 0 {
		l.logf(r, "skipped: no applicable change")
		return nil
	}

	subject := pr.Line(fmt.Sprintf("chore: update %s to %s", e.Data.Package, e.Data.Version))
	title := pr.Line(p.Title)
	if title == "" {
		title = subject
	}
	url, err := checkout.Open(ctx, pr.Change{
		Branch:  name,
		EventID: e.ID,
		Subject: subject,
		Title:   title,
		Body:    pr.Body(e, p.Summary, files),
		Files:   files,
	})
	if errors.Is(err, pr.ErrNoChange) {
		l.logf(r, "skipped: no applicable change once git has normalised the files")
		return nil
	}
	if err != nil {
		return err
	}
	if l.DryRun {
		l.logf(r, "dry run: nothing pushed, opened or acknowledged")
		return nil
	}
	l.logf(r, "opened %s", url)
	return nil
}
