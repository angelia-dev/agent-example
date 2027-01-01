package testutil

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGH records its arguments. A file fail-list or fail-create makes that
// command fail, and repeats the token to prove it gets redacted.
const fakeGH = `#!/bin/sh
d="$FAKE_GH_DIR"
for a in "$@"; do printf '%s\n' "$a" >>"$d/args"; done
if [ "$1 $2" = "auth git-credential" ]; then
	[ "$3" = get ] && printf 'username=x-access-token\npassword=%s\n' "$GH_TOKEN"
	exit 0
fi
if [ -f "$d/fail-$2" ]; then echo "HTTP 502 for token $GH_TOKEN" >&2; exit 1; fi
case "$1 $2" in
"pr list") if [ -f "$d/list.json" ]; then cat "$d/list.json"; else echo '[]'; fi ;;
"pr create") cat >"$d/body"; echo created >>"$d/created"; echo https://github.example.org/pull/1 ;;
*) exit 2 ;;
esac
`

// Token is the fake GH_TOKEN of the tests.
const Token = "ghs_syntheticTokenForTests"

// Repo is a clone with a sample/ directory, its bare origin and a fake gh on
// PATH.
type Repo struct {
	t                 testing.TB
	Dir, Origin, GHed string
}

// NewRepo creates one. The test cannot run in parallel: it sets variables.
func NewRepo(t *testing.T) *Repo {
	tmp := t.TempDir()
	r := &Repo{t: t, Dir: filepath.Join(tmp, "work"), Origin: filepath.Join(tmp, "origin.git"), GHed: filepath.Join(tmp, "gh")}
	bin := filepath.Join(tmp, "bin")
	r.write(filepath.Join(bin, "gh"), fakeGH, 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_GH_DIR", r.GHed)
	t.Setenv("GH_TOKEN", Token)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	if err := os.MkdirAll(r.GHed, 0o755); err != nil {
		t.Fatal(err)
	}
	r.Git(tmp, "init", "--bare", "--initial-branch=main", r.Origin)
	r.Git(tmp, "clone", r.Origin, r.Dir)
	r.write(filepath.Join(r.Dir, "sample", "compose.yaml"), "image: widget:1.0.0\n", 0o644)
	r.Git(r.Dir, "add", ".")
	r.Git(r.Dir, "-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "-m", "init")
	r.Git(r.Dir, "push", "origin", "HEAD:refs/heads/main")
	return r
}

func (r *Repo) write(path, content string, mode os.FileMode) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		r.t.Fatal(err)
	}
}

// Git runs git in dir and returns its output.
func (r *Repo) Git(dir string, args ...string) string {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

func (r *Repo) read(name string) string {
	b, err := os.ReadFile(filepath.Join(r.GHed, name))
	if err != nil && !os.IsNotExist(err) {
		r.t.Fatal(err)
	}
	return string(b)
}

// Created is the number of pull requests gh created.
func (r *Repo) Created() int { return strings.Count(r.read("created"), "created") }

// Args are all the arguments gh got, one per line.
func (r *Repo) Args() string { return r.read("args") }

// Body is the body of the last pull request.
func (r *Repo) Body() string { return r.read("body") }

// Fail makes `gh pr <command>` fail, until Heal.
func (r *Repo) Fail(command string) { r.write(filepath.Join(r.GHed, "fail-"+command), "", 0o644) }

// Heal removes the failure of command.
func (r *Repo) Heal(command string) {
	if err := os.Remove(filepath.Join(r.GHed, "fail-"+command)); err != nil {
		r.t.Fatal(err)
	}
}

// PR is a pull request gh pr list reports.
type PR struct {
	Body              string `json:"body"`
	State             string `json:"state"`
	URL               string `json:"url"`
	IsCrossRepository bool   `json:"isCrossRepository"`
}

// List sets what gh pr list reports.
func (r *Repo) List(prs ...PR) {
	b, err := json.Marshal(prs)
	if err != nil {
		r.t.Fatal(err)
	}
	r.write(filepath.Join(r.GHed, "list.json"), string(b), 0o644)
}

// RejectPushes makes the origin refuse every push, until AcceptPushes.
func (r *Repo) RejectPushes() {
	r.write(filepath.Join(r.Origin, "hooks", "pre-receive"), "#!/bin/sh\nexit 1\n", 0o755)
}

// AcceptPushes undoes RejectPushes.
func (r *Repo) AcceptPushes() {
	if err := os.Remove(filepath.Join(r.Origin, "hooks", "pre-receive")); err != nil {
		r.t.Fatal(err)
	}
}

// Branches lists the branches of the origin.
func (r *Repo) Branches() []string {
	return strings.Fields(r.Git(r.Origin, "for-each-ref", "--format=%(refname:short)", "refs/heads"))
}
