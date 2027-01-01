package pr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	authorName  = "angelia-agent"
	authorEmail = "angelia-agent@users.noreply.github.com"
	trailer     = "Angelia-Event: "
)

// GH opens pull requests with git and the gh command line. Both are run
// without a shell. gh reads GH_TOKEN from the environment, and so does git
// through gh's credential helper: the token is never on a command line, in a
// remote URL or in a git configuration file.
type GH struct {
	repo, base string
	// repoFlag names origin's repository to gh, which could otherwise pick
	// another remote. It is empty when origin is a local directory.
	repoFlag []string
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
	if err := g.checkBranch(ctx, g.base); err != nil {
		return nil, err
	}
	name, err := g.repository(ctx)
	if err != nil {
		return nil, err
	}
	if name != "" {
		g.repoFlag = []string{"--repo=" + name}
	}
	return g, nil
}

func (g *GH) checkBranch(ctx context.Context, name string) error {
	if _, err := g.git(ctx, g.repo, "check-ref-format", "refs/heads/"+name); err != nil || strings.HasPrefix(name, "-") {
		return fmt.Errorf("%q is not a branch name", name)
	}
	return nil
}

// repository returns HOST/OWNER/NAME of origin, or "" for a local directory.
func (g *GH) repository(ctx context.Context) (string, error) {
	out, err := g.git(ctx, g.repo, "remote", "get-url", "origin")
	if err != nil {
		return "", err
	}
	name, local := parseRemote(strings.TrimSpace(out))
	if local {
		// An insteadOf rule can turn a URL into a directory.
		if out, err = g.git(ctx, g.repo, "config", "--get", "remote.origin.url"); err != nil {
			return "", err
		}
		name, local = parseRemote(strings.TrimSpace(out))
	}
	if name == "" && !local {
		// The URL is not echoed: it can hold a token.
		return "", errors.New("cannot tell the repository from the URL of origin: want https://HOST/OWNER/NAME or git@HOST:OWNER/NAME")
	}
	return name, nil
}

var scpRemote = regexp.MustCompile(`^(?:[^@/]+@)?([^/:@]{2,}):(.+)$`)

// parseRemote reads an https, ssh or scp-like remote URL. local is true for a
// directory.
func parseRemote(remote string) (name string, local bool) {
	var host, path string
	switch {
	case strings.Contains(remote, "://"):
		u, err := url.Parse(remote)
		if err != nil {
			return "", false
		}
		if u.Scheme == "file" {
			return "", true
		}
		host, path = u.Hostname(), u.Path
	case scpRemote.MatchString(remote):
		m := scpRemote.FindStringSubmatch(remote)
		host, path = m[1], m[2]
	default:
		return "", true
	}
	parts := strings.Split(strings.TrimSuffix(strings.Trim(path, "/"), ".git"), "/")
	if host == "" || len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", false
	}
	return host + "/" + parts[0] + "/" + parts[1], false
}

var githubTokens = []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"}

// environ is the environment of a command: no secret it does not need. The
// GitHub token is only for the commands that talk to GitHub.
func environ(github bool) []string {
	drop := []string{"ANGELIA_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "GH_REPO"}
	switch {
	case !github:
		drop = append(drop, githubTokens...)
	case os.Getenv("GH_TOKEN") != "":
		drop = append(drop, "GITHUB_TOKEN")
	}
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(drop, name)
	})
	return append(env, "GIT_TERMINAL_PROMPT=0", "GH_PROMPT_DISABLED=1",
		"GIT_AUTHOR_NAME="+authorName, "GIT_AUTHOR_EMAIL="+authorEmail,
		"GIT_COMMITTER_NAME="+authorName, "GIT_COMMITTER_EMAIL="+authorEmail)
}

func run(ctx context.Context, env []string, dir, stdin, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: git or gh, no shell, values checked
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		return "", fmt.Errorf("%s: %w: %s", name, err, detail)
	}
	return stdout.String(), nil
}

// gitArgs are the options of every git command.
func gitArgs(args []string) []string {
	return append([]string{
		"--literal-pathspecs", // a file name is never a pattern
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
	}, args...)
}

// git runs a local git command, without the GitHub token.
func (g *GH) git(ctx context.Context, dir string, args ...string) (string, error) {
	return run(ctx, environ(false), dir, "", "git", gitArgs(args)...)
}

// remoteGit runs a git command that talks to origin.
func (g *GH) remoteGit(ctx context.Context, dir string, args ...string) (string, error) {
	return run(ctx, environ(true), dir, "", "git", gitArgs(append([]string{
		// An empty value drops the helpers configured before this one.
		"-c", "credential.helper=",
		"-c", "credential.helper=!gh auth git-credential",
	}, args...))...)
}

func (g *GH) gh(ctx context.Context, dir, stdin string, args ...string) (string, error) {
	return run(ctx, environ(true), dir, stdin, "gh", append(args, g.repoFlag...)...)
}

const markerStart = "<!-- angelia-event: "

func marker(eventID string) string { return markerStart + eventID + " -->" }

// Find looks at the pull requests of any state, so a closed or merged one is
// not opened again. The same release can be emitted again under a new event
// id, so any pull request of the agent on the branch counts.
func (g *GH) Find(ctx context.Context, branch string) (bool, error) {
	out, err := g.gh(ctx, g.repo, "", "pr", "list", "--head="+branch, "--state=all",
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
		case strings.HasPrefix(p.Body, markerStart):
			return true, nil
		case p.State == "OPEN":
			other = p.URL
		}
	}
	if other != "" {
		return false, fmt.Errorf("the open pull request %s already uses the branch %s but was not opened by this agent; close it to continue", other, branch)
	}
	return false, nil
}

// baseRef holds the fetched base branch. FETCH_HEAD is shared with whatever
// else fetches in the repository.
const baseRef = "refs/angelia-agent/base"

// Checkout adds a detached worktree at the tip of origin's base branch. The
// user's checkout is not touched.
func (g *GH) Checkout(ctx context.Context) (Checkout, error) {
	if _, err := g.remoteGit(ctx, g.repo, "fetch", "--no-tags", "--no-write-fetch-head", "origin", "+refs/heads/"+g.base+":"+baseRef); err != nil {
		return nil, err
	}
	return g.worktree(ctx, baseRef)
}

// worktree adds a detached worktree of ref in a new temporary directory.
func (g *GH) worktree(ctx context.Context, ref string) (*worktree, error) {
	tmp, err := os.MkdirTemp("", "angelia-agent-")
	if err != nil {
		return nil, err
	}
	w := &worktree{gh: g, tmp: tmp, dir: filepath.Join(tmp, "repo")}
	if _, err := g.git(ctx, g.repo, "worktree", "add", "--detach", w.dir, ref); err != nil {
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

// stage adds the files to the index, or returns ErrNoChange.
func (w *worktree) stage(ctx context.Context, files []string) error {
	if _, err := w.gh.git(ctx, w.dir, append([]string{"add", "--force", "--"}, files...)...); err != nil {
		return err
	}
	// Exit status 0 means that nothing is staged.
	var exit *exec.ExitError
	switch _, err := w.gh.git(ctx, w.dir, "diff", "--cached", "--quiet"); {
	case err == nil:
		return ErrNoChange
	case !errors.As(err, &exit) || exit.ExitCode() != 1:
		return err
	}
	return nil
}

func (w *worktree) Open(ctx context.Context, c Change) (string, error) {
	git := func(args ...string) (string, error) { return w.gh.git(ctx, w.dir, args...) }
	remoteGit := func(args ...string) (string, error) { return w.gh.remoteGit(ctx, w.dir, args...) }
	if err := w.stage(ctx, c.Files); err != nil {
		return "", err
	}
	message := fmt.Sprintf("%s\n\n%s%s\nSigned-off-by: %s <%s>\n", c.Subject, trailer, c.EventID, authorName, authorEmail)
	if _, err := git("commit", "--message="+message); err != nil {
		return "", err
	}
	ref := "refs/heads/" + c.Branch
	push := []string{"push"}
	// A run that stopped between push and `gh pr create` left the branch.
	// Replace it only if its last commit is one of the agent.
	remote, err := remoteGit("ls-remote", "origin", ref)
	if err != nil {
		return "", err
	}
	if sha, _, found := strings.Cut(remote, "\t"); found {
		if _, err := remoteGit("fetch", "--no-tags", "--no-write-fetch-head", "origin", ref); err != nil {
			return "", err
		}
		old, err := git("log", "-1", "--format=%B", sha)
		if err != nil {
			return "", err
		}
		if !strings.Contains(old, "\n"+trailer) {
			return "", fmt.Errorf("the branch %s exists and was not made by this agent; delete it to continue", c.Branch)
		}
		push = append(push, "--force-with-lease="+ref+":"+sha)
	}
	if _, err := remoteGit(append(push, "origin", "HEAD:"+ref)...); err != nil {
		return "", err
	}
	create := []string{"pr", "create", "--draft", "--base=" + w.gh.base, "--head=" + c.Branch, "--title=" + c.Title, "--body-file=-"}
	out, err := w.gh.gh(ctx, w.dir, c.Body, append(create, "--label="+Label)...)
	if err != nil {
		// A repository without the label must not block the queue.
		out, err = w.gh.gh(ctx, w.dir, c.Body, create...)
	}
	return strings.TrimSpace(out), err
}
