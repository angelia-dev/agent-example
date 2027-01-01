// Package loop handles release events one at a time and acknowledges each one
// only after it is handled: its pull request exists, or it is deliberately
// skipped. Any other failure stops the run, so the next run starts again at
// the same event.
package loop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/angelia-dev/agent-example/internal/angelia"
	"github.com/angelia-dev/agent-example/internal/guard"
	"github.com/angelia-dev/agent-example/internal/model"
	"github.com/angelia-dev/agent-example/internal/pr"
)

// Loop is one run.
type Loop struct {
	Angelia   *angelia.Client
	Model     model.Model
	PRs       pr.Opener
	Consumer  string
	TargetDir string
	MaxEvents int
	Log       io.Writer
}

var (
	ulid = regexp.MustCompile(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`)
	// A version is used in a branch name, so only these characters pass.
	safeVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,127}$`)
)

// branch returns angelia/<watch>/<version>, if both can be part of a branch
// name.
func branch(watch, version string) (string, bool) {
	for _, s := range []string{watch, version} {
		// git refuses "..", a final "." and a final ".lock".
		if strings.Contains(s, "..") || strings.HasSuffix(s, ".") || strings.HasSuffix(s, ".lock") {
			return "", false
		}
	}
	if !angelia.ValidName(watch) || !safeVersion.MatchString(version) {
		return "", false
	}
	return "angelia/" + watch + "/" + version, true
}

// Run handles up to MaxEvents events in seq order.
func (l *Loop) Run(ctx context.Context) error {
	scanned := int64(-1)
	for handled := 0; handled < l.MaxEvents; {
		page, err := l.Angelia.EventsSince(ctx, l.Consumer, min(l.MaxEvents-handled, 100))
		if err != nil {
			return err
		}
		if len(page.Items) == 0 {
			// The server scanned events that the filter leaves out. Without
			// this ack the next read would scan them again, for ever.
			if !page.HasMore || page.NextAfter <= scanned {
				return nil
			}
			scanned = page.NextAfter
			if err := l.Angelia.Ack(ctx, l.Consumer, page.NextAfter); err != nil {
				return err
			}
			continue
		}
		for _, r := range page.Items {
			if handled == l.MaxEvents {
				break
			}
			if err := l.handle(ctx, r); err != nil {
				return fmt.Errorf("event seq %d: %w", r.Seq, err)
			}
			if err := l.Angelia.Ack(ctx, l.Consumer, r.Seq); err != nil {
				return fmt.Errorf("event seq %d: %w", r.Seq, err)
			}
			handled++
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
	name, ok := branch(e.Data.Watch.Name, e.Data.Version)
	if !ok {
		l.logf(r, "skipped: watch %q version %q cannot be used in a branch name; handle this release by hand", e.Data.Watch.Name, e.Data.Version)
		return nil
	}
	found, err := l.PRs.Find(ctx, name, e.ID)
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

	p, err := l.Model.Propose(ctx, model.Request{Event: e.Raw, Files: dir, Tools: model.ReadOnly(l.Angelia)})
	if err != nil {
		return fmt.Errorf("model: %w", err)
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
	if err != nil {
		return err
	}
	l.logf(r, "opened %s", url)
	return nil
}
