package pr

import (
	"context"
	"fmt"
	"io"
)

// DryRun prints pull requests instead of opening them. It never runs gh, never
// contacts a remote and needs no token.
type DryRun struct {
	git GH
	ref string
	out io.Writer
}

// NewDryRun works on the repository cloned at repo. It starts from the local
// base branch, or from HEAD when base is empty.
func NewDryRun(ctx context.Context, repo, base string, out io.Writer) (*DryRun, error) {
	d := &DryRun{git: GH{repo: repo}, ref: "HEAD", out: out}
	if base != "" {
		if err := d.git.checkBranch(ctx, base); err != nil {
			return nil, err
		}
		d.ref = base
	}
	return d, nil
}

// Find reports no pull request: asking GitHub would need a token.
func (d *DryRun) Find(context.Context, string) (bool, error) { return false, nil }

// Checkout adds a detached worktree of the local base.
func (d *DryRun) Checkout(ctx context.Context) (Checkout, error) {
	w, err := d.git.worktree(ctx, d.ref)
	if err != nil {
		return nil, err
	}
	return dryCheckout{w, d.out}, nil
}

type dryCheckout struct {
	*worktree
	out io.Writer
}

// Open prints the title, the body and the diff. It returns no URL.
func (d dryCheckout) Open(ctx context.Context, c Change) (string, error) {
	if err := d.stage(ctx, c.Files); err != nil {
		return "", err
	}
	diff, err := d.gh.git(ctx, d.dir, "diff", "--cached", "--no-color", "--no-ext-diff", "--no-textconv")
	if err != nil {
		return "", err
	}
	// The diff is text from the model: no escape sequence reaches the terminal.
	_, err = fmt.Fprintf(d.out, "Branch: %s\nTitle: %s\n\n%s\n%s\n", c.Branch, c.Title, c.Body, clean(diff))
	return "", err
}
