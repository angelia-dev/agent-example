package testutil

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// fakeEnv names the secrets a command got.
const fakeEnv = `${ANGELIA_TOKEN:+angelia }${ANTHROPIC_API_KEY:+anthropic }${ANTHROPIC_AUTH_TOKEN:+anthropic-auth }${GH_TOKEN:+gh }${GITHUB_TOKEN:+github }${GH_REPO:+ghrepo}`

// fakeGH records its arguments and environment. It accepts only the
// repository in the file repo, and filters by --head and --state like gh. A
// file fail-list or fail-create makes that command fail, and repeats the token
// to prove it gets redacted. With a file no-label the repository has no label.
const fakeGH = `#!/bin/sh
d="$FAKE_GH_DIR"
for a in "$@"; do printf '%s\n' "$a" >>"$d/args"; done
echo "$1 $2: ` + fakeEnv + `" >>"$d/env"
if [ "$1 $2" = "auth git-credential" ]; then
	[ "$3" = get ] && printf 'username=x-access-token\npassword=%s\n' "$GH_TOKEN"
	exit 0
fi
repo= head= state=open label=
for a in "$@"; do
	case "$a" in
	--repo=*) repo=${a#--repo=} ;;
	--head=*) head=${a#--head=} ;;
	--state=*) state=${a#--state=} ;;
	--label=*) label=1 ;;
	esac
done
want=
[ -f "$d/repo" ] && want=$(cat "$d/repo")
if [ "$repo" != "$want" ]; then echo "wrong repository '$repo'" >&2; exit 1; fi
if [ -f "$d/fail-$2" ]; then echo "HTTP 502 for token $GH_TOKEN" >&2; exit 1; fi
case "$1 $2" in
"pr list")
	sep=
	printf '['
	for f in "$d"/prs/*; do
		[ -f "$f" ] || continue
		{ read -r h; read -r s; read -r j; } <"$f"
		[ -z "$head" ] || [ "$h" = "$head" ] || continue
		[ "$state" = all ] || [ "$s" = "$(echo "$state" | tr a-z A-Z)" ] || continue
		printf '%s%s' "$sep" "$j"
		sep=,
	done
	echo ']'
	;;
"pr create")
	if [ -n "$label" ] && [ -f "$d/no-label" ]; then echo "could not add label: not found" >&2; exit 1; fi
	cat >"$d/body"
	echo created >>"$d/created"
	echo https://github.example.org/pull/1
	;;
*) exit 2 ;;
esac
`

// fakeGit records the subcommand and environment, runs the file before-push
// before a push, and then is git.
const fakeGit = `#!/bin/sh
sub= skip=
for a in "$@"; do
	if [ -n "$skip" ]; then skip=; continue; fi
	case "$a" in
	-c) skip=1 ;;
	-*) ;;
	*) sub=$a; break ;;
	esac
done
echo "$sub: ` + fakeEnv + `" >>"$FAKE_GH_DIR/git-env"
if [ "$sub" = push ] && [ -f "$FAKE_GH_DIR/before-push" ]; then . "$FAKE_GH_DIR/before-push"; fi
`

// GHRepo is the repository origin points to, as gh names it.
const GHRepo = "github.example.org/acme/widget"

// Token is the fake GH_TOKEN of the tests.
const Token = "ghs_syntheticTokenForTests"

// Repo is a clone with a sample/ directory, its bare origin, a fake gh and a
// recording git on PATH. origin's URL is an https one that git rewrites to the
// bare repository.
type Repo struct {
	t                      testing.TB
	Dir, Origin, GHed, git string
}

// NewRepo creates one. The test cannot run in parallel: it sets variables.
func NewRepo(t *testing.T) *Repo {
	tmp := t.TempDir()
	r := &Repo{t: t, Dir: filepath.Join(tmp, "work"), Origin: filepath.Join(tmp, "origin.git"), GHed: filepath.Join(tmp, "gh")}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	r.git = git
	bin := filepath.Join(tmp, "bin")
	r.write(filepath.Join(bin, "gh"), fakeGH, 0o755)
	r.write(filepath.Join(bin, "git"), fakeGit+"exec '"+git+"' \"$@\"\n", 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_GH_DIR", r.GHed)
	t.Setenv("GH_TOKEN", Token)
	const remote = "https://" + GHRepo + ".git"
	config := filepath.Join(tmp, "gitconfig")
	r.write(config, "[url \""+r.Origin+"\"]\n\tinsteadOf = "+remote+"\n", 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", config)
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
	r.Git(r.Dir, "remote", "set-url", "origin", remote)
	r.SetGHRepo(GHRepo)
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
	cmd := exec.Command(r.git, args...)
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

// SetGHRepo changes the repository gh accepts. Empty means that no --repo is
// expected.
func (r *Repo) SetGHRepo(name string) { r.write(filepath.Join(r.GHed, "repo"), name, 0o644) }

// NoLabel removes the label from the repository.
func (r *Repo) NoLabel() { r.write(filepath.Join(r.GHed, "no-label"), "", 0o644) }

// BeforePush runs the shell commands before every push of the agent. $git is
// the real git.
func (r *Repo) BeforePush(script string) {
	r.write(filepath.Join(r.GHed, "before-push"), "git='"+r.git+"'\n"+script+"\n", 0o644)
}

// GHEnv lists "command subcommand: secrets" of each gh call.
func (r *Repo) GHEnv() []string { return lines(r.read("env")) }

// GitEnv lists "subcommand: secrets" of each git call of the agent.
func (r *Repo) GitEnv() []string { return lines(r.read("git-env")) }

func lines(s string) []string { return strings.Split(strings.TrimSuffix(s, "\n"), "\n") }

// PR is a pull request of the repository.
type PR struct {
	Head              string `json:"-"`
	Body              string `json:"body"`
	State             string `json:"state"`
	URL               string `json:"url"`
	IsCrossRepository bool   `json:"isCrossRepository"`
}

// List sets the pull requests gh pr list knows.
func (r *Repo) List(prs ...PR) {
	for i, p := range prs {
		b, err := json.Marshal(p)
		if err != nil {
			r.t.Fatal(err)
		}
		r.write(filepath.Join(r.GHed, "prs", strconv.Itoa(i)), p.Head+"\n"+p.State+"\n"+string(b)+"\n", 0o644)
	}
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
