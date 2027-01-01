package pr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const (
	authorName  = "angelia-agent"
	authorEmail = "angelia-agent@users.noreply.github.com"
)

// GH opens pull requests with git and the gh command line. Both are run
// without a shell. gh reads GH_TOKEN from the environment, and so does git
// through gh's credential helper: the token is never on a command line, in a
// remote URL or in a git configuration file.
type GH struct {
	repo, base string
}

// NewGH works on the repository cloned at repo and targets the base branch,
// or the current branch when base is empty.
func NewGH(ctx context.Context, repo, base string) (*GH, error) {
	g := &GH{repo: repo, base: base}
	if base == "" {
		out, err := g.git(ctx, repo, "symbolic-ref", "--short", "HEAD")
		if err != nil {
			return nil, fmt.Errorf("find the base branch (or set --base): %w", err)
		}
		g.base = strings.TrimSpace(out)
	}
	if _, err := g.git(ctx, repo, "check-ref-format", "refs/heads/"+g.base); err != nil || strings.HasPrefix(g.base, "-") {
		return nil, fmt.Errorf("%q is not a branch name", g.base)
	}
	return g, nil
}

// run runs a command without the secrets it does not need.
func run(ctx context.Context, dir, stdin, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: git or gh, no shell, values checked
	cmd.Dir = dir
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "ANGELIA_TOKEN=") || strings.HasPrefix(kv, "ANTHROPIC_API_KEY=")
	}), "GIT_TERMINAL_PROMPT=0", "GH_PROMPT_DISABLED=1")
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func (g *GH) git(ctx context.Context, dir string, args ...string) (string, error) {
	return run(ctx, dir, "", "git", append([]string{
		"--literal-pathspecs", // a file name is never a pattern
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		// An empty value drops the helpers configured before this one.
		"-c", "credential.helper=",
		"-c", "credential.helper=!gh auth git-credential",
	}, args...)...)
}

func marker(eventID string) string { return "<!-- angelia-event: " + eventID + " -->" }

// Find looks at the pull requests of any state, so a closed or merged one is
// not opened again.
func (g *GH) Find(ctx context.Context, branch, eventID string) (bool, error) {
	out, err := run(ctx, g.repo, "", "gh", "pr", "list", "--head="+branch, "--state=all",
		"--limit=100", "--json=body,state,url,isCrossRepository")
	if err != nil {
		return false, err
	}
	var prs []struct {
		Body              string `json:"body"`
		State             string `json:"state"`
		URL               string `json:"url"`
		IsCrossRepository bool   `json:"isCrossRepository"`
	}
	if err := json.Unmarshal([]byte(out), &prs); err != nil {
		return false, fmt.Errorf("gh pr list: %w", err)
	}
	var other string
	for _, p := range prs {
		switch {
		case p.IsCrossRepository: // a fork cannot mark an event as handled
		case strings.HasPrefix(p.Body, marker(eventID)):
			return true, nil
		case p.State == "OPEN":
			other = p.URL
		}
	}
	if other != "" {
		return false, fmt.Errorf("the open pull request %s already uses the branch %s but is not for event %s; close it to continue", other, branch, eventID)
	}
	return false, nil
}

// Checkout adds a detached worktree at the tip of origin's base branch. The
// user's checkout is not touched.
func (g *GH) Checkout(ctx context.Context) (Checkout, error) {
	if _, err := g.git(ctx, g.repo, "fetch", "--no-tags", "origin", "refs/heads/"+g.base); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "angelia-agent-")
	if err != nil {
		return nil, err
	}
	w := &worktree{gh: g, tmp: tmp, dir: filepath.Join(tmp, "repo")}
	if _, err := g.git(ctx, g.repo, "worktree", "add", "--detach", w.dir, "FETCH_HEAD"); err != nil {
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	return w, nil
}

type worktree struct {
	gh       *GH
	tmp, dir string
}

func (w *worktree) Dir() string { return w.dir }

func (w *worktree) Close() error {
	// Not the run's context: clean up even when it was cancelled.
	_, err := w.gh.git(context.Background(), w.gh.repo, "worktree", "remove", "--force", w.dir)
	if rmErr := os.RemoveAll(w.tmp); err == nil {
		err = rmErr
	}
	return err
}

func (w *worktree) Open(ctx context.Context, c Change) (string, error) {
	git := func(args ...string) (string, error) { return w.gh.git(ctx, w.dir, args...) }
	if _, err := git(append([]string{"add", "--force", "--"}, c.Files...)...); err != nil {
		return "", err
	}
	trailer := "Angelia-Event: " + c.EventID
	message := fmt.Sprintf("%s\n\n%s\nSigned-off-by: %s <%s>\n", c.Subject, trailer, authorName, authorEmail)
	if _, err := git("-c", "user.name="+authorName, "-c", "user.email="+authorEmail,
		"commit", "--message="+message); err != nil {
		return "", err
	}
	ref := "refs/heads/" + c.Branch
	push := []string{"push"}
	// A run that stopped between push and `gh pr create` left the branch.
	// Replace it only if its last commit is ours, for the same event.
	remote, err := git("ls-remote", "origin", ref)
	if err != nil {
		return "", err
	}
	if sha, _, found := strings.Cut(remote, "\t"); found {
		if _, err := git("fetch", "--no-tags", "origin", ref); err != nil {
			return "", err
		}
		old, err := git("log", "-1", "--format=%B", sha)
		if err != nil {
			return "", err
		}
		if !slices.Contains(strings.Split(old, "\n"), trailer) {
			return "", fmt.Errorf("the branch %s exists and was not made for event %s; delete it to continue", c.Branch, c.EventID)
		}
		push = append(push, "--force-with-lease="+ref+":"+sha)
	}
	if _, err := git(append(push, "origin", "HEAD:"+ref)...); err != nil {
		return "", err
	}
	out, err := run(ctx, w.dir, c.Body, "gh", "pr", "create", "--draft", "--label="+Label,
		"--base="+w.gh.base, "--head="+c.Branch, "--title="+c.Title, "--body-file=-")
	return strings.TrimSpace(out), err
}
