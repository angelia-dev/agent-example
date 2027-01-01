package loop_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/angelia-dev/agent-example/internal/angelia"
	"github.com/angelia-dev/agent-example/internal/guard"
	"github.com/angelia-dev/agent-example/internal/loop"
	"github.com/angelia-dev/agent-example/internal/model"
	"github.com/angelia-dev/agent-example/internal/notes"
	"github.com/angelia-dev/agent-example/internal/pr"
	"github.com/angelia-dev/agent-example/internal/testutil"
)

type env struct {
	fake *testutil.Angelia
	repo *testutil.Repo
	log  strings.Builder
	// github is the address of the fake GitHub API.
	github string
}

func newEnv(t *testing.T, events ...map[string]any) *env {
	return &env{fake: &testutil.Angelia{Events: events}, repo: testutil.NewRepo(t)}
}

func (e *env) run(t *testing.T, m model.Model, maxEvents int) error {
	t.Helper()
	client, err := angelia.Connect(t.Context(), e.fake.Transport(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	prs, err := pr.NewGH(t.Context(), e.repo.Dir, "")
	if err != nil {
		t.Fatal(err)
	}
	l := &loop.Loop{
		Angelia: client, Model: m, PRs: prs, Consumer: "migration-agent",
		TargetDir: "sample", MaxEvents: maxEvents, Log: &e.log,
		Notes: notes.GitHub{BaseURL: e.github},
	}
	return l.Run(t.Context())
}

func two() []map[string]any {
	return []map[string]any{testutil.Event(1, "widget", "1.1.0"), testutil.Event(2, "widget", "1.2.0")}
}

func TestAckOnlyAfterThePullRequest(t *testing.T) {
	e := newEnv(t, two()...)
	bump := testutil.Bump()
	calls := 0
	err := e.run(t, testutil.Model(func(ctx context.Context, req model.Request) (model.Proposal, error) {
		// When the model sees the second event, the first one has its pull
		// request and is acked; nothing further is.
		if calls++; calls == 2 && (e.repo.Created() != 1 || e.fake.Cursor() != 1) {
			t.Errorf("created %d, acked %d", e.repo.Created(), e.fake.Cursor())
		}
		if e.fake.Cursor() >= int64(calls) {
			t.Errorf("event %d acked before its pull request", calls)
		}
		return bump(ctx, req)
	}), 5)
	if err != nil {
		t.Fatal(err)
	}
	if e.repo.Created() != 2 || e.fake.Cursor() != 2 {
		t.Fatalf("created %d, acked %d\n%s", e.repo.Created(), e.fake.Cursor(), e.log.String())
	}
	want := []string{"angelia/widget/1.1.0", "angelia/widget/1.2.0", "main"}
	if got := e.repo.Branches(); !slices.Equal(got, want) {
		t.Fatalf("branches = %v", got)
	}
	msg := e.repo.Git(e.repo.Origin, "log", "-1", "--format=%an <%ae>%n%B", "angelia/widget/1.1.0")
	for _, line := range []string{
		"angelia-agent <angelia-agent@users.noreply.github.com>\n",
		"\nSigned-off-by: angelia-agent <angelia-agent@users.noreply.github.com>\n",
		"\nAngelia-Event: " + testutil.EventID(1) + "\n",
	} {
		if !strings.Contains(msg, line) {
			t.Errorf("commit lacks %q:\n%s", line, msg)
		}
	}
	args := e.repo.Args()
	for _, a := range []string{"--draft\n", "--label=angelia-agent\n", "--base=main\n", "--head=angelia/widget/1.1.0\n"} {
		if !strings.Contains(args, a) {
			t.Errorf("gh args lack %q", a)
		}
	}
	// The checkout of the user is untouched and no worktree is left.
	if s := e.repo.Git(e.repo.Dir, "status", "--porcelain"); s != "" {
		t.Errorf("dirty checkout: %s", s)
	}
	if w := e.repo.Git(e.repo.Dir, "worktree", "list"); strings.Count(w, "\n") != 1 {
		t.Errorf("worktrees left: %s", w)
	}
	config := e.repo.Git(e.repo.Dir, "config", "--local", "--list")
	if strings.Contains(args+config, testutil.Token) {
		t.Error("the token is in the gh arguments or the git configuration")
	}
}

func TestDeliberateSkipsAreAcked(t *testing.T) {
	proposal := func(p model.Proposal) testutil.Model {
		return func(context.Context, model.Request) (model.Proposal, error) { return p, nil }
	}
	edit := func(path, content string) model.Proposal {
		return model.Proposal{Edits: []guard.Edit{{Path: path, Content: []byte(content)}}}
	}
	yanked := testutil.Event(1, "widget", "1.1.0")
	yanked["event"].(map[string]any)["type"] = "dev.angelia.release.yanked.v1"

	for name, tc := range map[string]struct {
		event map[string]any
		m     testutil.Model
		log   string
	}{
		"refusal":          {m: proposal(model.Proposal{Refused: true, Edits: edit("a", "b").Edits}), log: "refused"},
		"no edit":          {m: proposal(model.Proposal{}), log: "no edit"},
		"no change":        {m: proposal(edit("compose.yaml", "image: widget:1.0.0\n")), log: "no applicable change"},
		"rejected edit":    {m: proposal(edit("../README.md", "x")), log: "rejected by the path guard"},
		"workflow":         {m: proposal(edit(".github/workflows/ci.yml", "x")), log: "rejected by the path guard"},
		"other event type": {event: yanked, log: "not a new release"},
	} {
		t.Run(name, func(t *testing.T) {
			ev := tc.event
			if ev == nil {
				ev = testutil.Event(1, "widget", "1.1.0")
			}
			e := newEnv(t, ev)
			if tc.m == nil {
				tc.m = func(context.Context, model.Request) (model.Proposal, error) {
					t.Error("the model was called")
					return model.Proposal{}, nil
				}
			}
			if err := e.run(t, tc.m, 5); err != nil {
				t.Fatal(err)
			}
			if e.fake.Cursor() != 1 || e.repo.Created() != 0 || len(e.repo.Branches()) != 1 {
				t.Fatalf("acked %d, created %d, branches %v", e.fake.Cursor(), e.repo.Created(), e.repo.Branches())
			}
			if !strings.Contains(e.log.String(), tc.log) {
				t.Errorf("log = %q, want %q", e.log.String(), tc.log)
			}
		})
	}
}

// A transient failure leaves this event and every later one for the next run.
func TestTransientFailuresAreNotAcked(t *testing.T) {
	problem := func(status int) map[string]any { return map[string]any{"status": status, "title": "unavailable"} }
	for name, tc := range map[string]struct {
		setup func(*env)
		m     testutil.Model
		want  string
	}{
		"api unreachable": {setup: func(e *env) { e.fake.Fail = map[string]map[string]any{"events_since": problem(502)} }, want: "502"},
		"503 on ack":      {setup: func(e *env) { e.fake.Fail = map[string]map[string]any{"ack_event": problem(503)} }, want: "503"},
		"model 429": {m: func(context.Context, model.Request) (model.Proposal, error) {
			return model.Proposal{}, errors.New("429 after retries")
		}, want: "429"},
		"git push":     {setup: func(e *env) { e.repo.RejectPushes() }, want: "git"},
		"gh pr list":   {setup: func(e *env) { e.repo.Fail("list") }, want: "gh"},
		"gh pr create": {setup: func(e *env) { e.repo.Fail("create") }, want: "gh"},
		"no target directory": {setup: func(e *env) {
			e.repo.Git(e.repo.Dir, "rm", "-r", "-q", "sample")
			e.repo.Git(e.repo.Dir, "-c", "user.name=t", "-c", "user.email=t@example.org", "commit", "-q", "-m", "rm")
			e.repo.Git(e.repo.Dir, "push", "-q", "origin", "HEAD:main")
		}, want: "target directory"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, two()...)
			if tc.setup != nil {
				tc.setup(e)
			}
			if tc.m == nil {
				tc.m = testutil.Bump()
			}
			err := e.run(t, tc.m, 5)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if e.fake.Cursor() != 0 {
				t.Fatalf("acked %d", e.fake.Cursor())
			}
			if e.repo.Created() > 1 {
				t.Fatal("the second event was handled")
			}
		})
	}
}

func TestCrashBetweenPullRequestAndAck(t *testing.T) {
	e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
	e.fake.Fail = map[string]map[string]any{"ack_event": {"status": 502, "title": "gone away"}}
	if err := e.run(t, testutil.Bump(), 5); err == nil {
		t.Fatal("no error")
	}
	e.fake.Fail = nil
	e.repo.List(testutil.PR{Head: "angelia/widget/1.1.0", Body: e.repo.Body(), State: "OPEN"})
	if err := e.run(t, testutil.Bump(), 5); err != nil {
		t.Fatal(err)
	}
	if e.repo.Created() != 1 || e.fake.Cursor() != 1 {
		t.Fatalf("created %d, acked %d", e.repo.Created(), e.fake.Cursor())
	}
}

// The branch was pushed but gh pr create never ran.
func TestCrashBetweenPushAndPullRequest(t *testing.T) {
	e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
	e.repo.Fail("create")
	if err := e.run(t, testutil.Bump(), 5); err == nil {
		t.Fatal("no error")
	}
	e.repo.Heal("create")
	other := func(context.Context, model.Request) (model.Proposal, error) {
		return model.Proposal{Edits: []guard.Edit{{Path: "compose.yaml", Content: []byte("image: widget:1.1.0\n")}}}, nil
	}
	if err := e.run(t, testutil.Model(other), 5); err != nil {
		t.Fatal(err)
	}
	if e.repo.Created() != 1 || e.fake.Cursor() != 1 {
		t.Fatalf("created %d, acked %d", e.repo.Created(), e.fake.Cursor())
	}
	if got := e.repo.Git(e.repo.Origin, "show", "angelia/widget/1.1.0:sample/compose.yaml"); got != "image: widget:1.1.0\n" {
		t.Fatalf("branch content %q", got)
	}
}

func TestSomeoneElsesBranchOrPullRequest(t *testing.T) {
	const head = "angelia/widget/1.1.0"
	marker := "<!-- angelia-event: " + testutil.EventID(1) + " -->"
	t.Run("branch", func(t *testing.T) {
		e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
		e.repo.Git(e.repo.Dir, "push", "-q", "origin", "HEAD:refs/heads/angelia/widget/1.1.0")
		err := e.run(t, testutil.Bump(), 5)
		if err == nil || !strings.Contains(err.Error(), "not made by this agent") || e.fake.Cursor() != 0 {
			t.Fatalf("err = %v, acked %d", err, e.fake.Cursor())
		}
	})
	t.Run("open pull request", func(t *testing.T) {
		e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
		e.repo.List(testutil.PR{Head: head, Body: "by hand", State: "OPEN", URL: "https://github.example.org/pull/9"})
		err := e.run(t, testutil.Bump(), 5)
		if err == nil || !strings.Contains(err.Error(), "pull/9") || e.fake.Cursor() != 0 || e.repo.Created() != 0 {
			t.Fatalf("err = %v, acked %d", err, e.fake.Cursor())
		}
	})
	t.Run("marker from a fork does not count", func(t *testing.T) {
		e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
		e.repo.List(testutil.PR{Head: head, Body: marker, State: "OPEN", IsCrossRepository: true})
		if err := e.run(t, testutil.Bump(), 5); err != nil {
			t.Fatal(err)
		}
		if e.repo.Created() != 1 {
			t.Fatal("no pull request")
		}
	})
	t.Run("merged pull request of the event", func(t *testing.T) {
		e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
		e.repo.List(testutil.PR{Head: head, Body: marker + "\nmore", State: "MERGED"})
		if err := e.run(t, testutil.Bump(), 5); err != nil {
			t.Fatal(err)
		}
		if e.repo.Created() != 0 || e.fake.Cursor() != 1 {
			t.Fatalf("created %d, acked %d", e.repo.Created(), e.fake.Cursor())
		}
	})
}

func TestMaxEventsAndSeqOrder(t *testing.T) {
	e := newEnv(t, append(two(), testutil.Event(3, "widget", "1.3.0"))...)
	var seen []string
	bump := testutil.Bump()
	m := testutil.Model(func(ctx context.Context, req model.Request) (model.Proposal, error) {
		seen = append(seen, string(req.Event))
		return bump(ctx, req)
	})
	if err := e.run(t, m, 2); err != nil {
		t.Fatal(err)
	}
	if e.fake.Cursor() != 2 || len(seen) != 2 || !strings.Contains(seen[0], testutil.EventID(1)) {
		t.Fatalf("acked %d, seen %d", e.fake.Cursor(), len(seen))
	}
}

// A page with nothing for this consumer still moves the cursor, or a quiet
// consumer falls behind retention.
func TestEmptyPagesAreAcked(t *testing.T) {
	empty := func(next int64, more bool) map[string]any {
		return map[string]any{"items": []any{}, "next_after": next, "has_more": more}
	}
	for name, tc := range map[string]struct {
		pages []map[string]any
		acked int64
		reads int
	}{
		"nothing more":   {[]map[string]any{empty(500, false)}, 500, 1},
		"more to scan":   {[]map[string]any{empty(500, true), empty(900, false)}, 900, 2},
		"no progress":    {[]map[string]any{empty(500, true), empty(500, true)}, 500, 2},
		"after an event": {[]map[string]any{{"items": []any{testutil.Event(1, "widget", "1.1.0")}, "next_after": 1, "has_more": true}, empty(700, false)}, 700, 2},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.fake.Pages = tc.pages
			if err := e.run(t, testutil.Bump(), 5); err != nil {
				t.Fatal(err)
			}
			if e.fake.Cursor() != tc.acked || e.fake.Called("events_since") != tc.reads {
				t.Fatalf("acked %d, reads %d", e.fake.Cursor(), e.fake.Called("events_since"))
			}
		})
	}
}

// git stores LF for a text file, so an edit of the line endings alone leaves
// nothing to commit.
func TestEditThatGitNormalisesAwayIsSkipped(t *testing.T) {
	e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
	if err := os.WriteFile(filepath.Join(e.repo.Dir, ".gitattributes"), []byte("* text=auto\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.commit(t)
	m := testutil.Model(func(context.Context, model.Request) (model.Proposal, error) {
		return model.Proposal{Edits: []guard.Edit{{Path: "compose.yaml", Content: []byte("image: widget:1.0.0\r\n")}}}, nil
	})
	if err := e.run(t, m, 5); err != nil {
		t.Fatal(err)
	}
	if e.fake.Cursor() != 1 || e.repo.Created() != 0 || len(e.repo.Branches()) != 1 {
		t.Fatalf("acked %d, created %d", e.fake.Cursor(), e.repo.Created())
	}
}

// The same release under a new event id is not opened twice and does not
// block the queue.
func TestSameReleaseUnderANewEventID(t *testing.T) {
	old := "<!-- angelia-event: " + testutil.EventID(99) + " -->\n"
	for _, state := range []string{"OPEN", "CLOSED", "MERGED"} {
		t.Run(state, func(t *testing.T) {
			e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
			e.repo.List(testutil.PR{Head: "angelia/widget/1.1.0", Body: old, State: state})
			if err := e.run(t, testutil.Bump(), 5); err != nil {
				t.Fatal(err)
			}
			if e.fake.Cursor() != 1 || e.repo.Created() != 0 {
				t.Fatalf("acked %d, created %d", e.fake.Cursor(), e.repo.Created())
			}
		})
	}
	t.Run("branch left without a pull request", func(t *testing.T) {
		e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
		e.repo.Fail("create")
		if err := e.run(t, testutil.Bump(), 5); err == nil {
			t.Fatal("no error")
		}
		e.repo.Heal("create")
		again := testutil.Event(1, "widget", "1.1.0")
		again["event"].(map[string]any)["id"] = testutil.EventID(2)
		e.fake.Events = []map[string]any{again}
		if err := e.run(t, testutil.Bump(), 5); err != nil {
			t.Fatal(err)
		}
		if e.repo.Created() != 1 || e.fake.Cursor() != 1 {
			t.Fatalf("created %d, acked %d", e.repo.Created(), e.fake.Cursor())
		}
	})
}

func TestAMarkerLaterInTheBodyDoesNotCount(t *testing.T) {
	e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
	body := "by hand\n<!-- angelia-event: " + testutil.EventID(1) + " -->"
	e.repo.List(testutil.PR{Head: "angelia/widget/1.1.0", Body: body, State: "OPEN", URL: "https://github.example.org/pull/9"})
	if err := e.run(t, testutil.Bump(), 5); err == nil || e.fake.Cursor() != 0 {
		t.Fatalf("err = %v, acked %d", err, e.fake.Cursor())
	}
}

// Another release's pull request is not this one.
func TestAPullRequestOnAnotherBranchDoesNotCount(t *testing.T) {
	e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
	e.repo.List(testutil.PR{Head: "angelia/widget/1.0.5", Body: "<!-- angelia-event: x -->", State: "OPEN"})
	if err := e.run(t, testutil.Bump(), 5); err != nil || e.repo.Created() != 1 {
		t.Fatalf("err = %v, created %d", err, e.repo.Created())
	}
}

func TestVersionsThatCannotBeInABranchName(t *testing.T) {
	versions := []string{"release/1", "release@1", "release-1", "pkg@1.0.0", "1..2", "--upload-pack=x", "1.0.lock", "1.0.", strings.Repeat("9", 200)}
	var events []map[string]any
	for i, v := range versions {
		events = append(events, testutil.Event(int64(i+1), "widget", v))
	}
	events = append(events, testutil.Event(100, "-x;y", "1.0.0"))
	e := newEnv(t, events...)
	if err := e.run(t, testutil.Bump(), len(events)); err != nil {
		t.Fatal(err)
	}
	branches := e.repo.Branches() // git accepted every name
	if e.repo.Created() != len(events) || len(branches) != len(events)+1 || e.fake.Cursor() != 100 {
		t.Fatalf("created %d, acked %d, branches %v", e.repo.Created(), e.fake.Cursor(), branches)
	}
	if !slices.Contains(branches, "angelia/widget/release-1") {
		t.Errorf("an ordinary version keeps its name: %v", branches)
	}
	for _, b := range branches {
		if strings.Contains(b, "release") && b != "angelia/widget/release-1" && !regexp.MustCompile(`^angelia/widget/release-1-[0-9a-f]{8}$`).MatchString(b) {
			t.Errorf("branch %q", b)
		}
	}
	// The title and the body show the raw version.
	args := e.repo.Args()
	if !strings.Contains(args, "--title=chore: bump widget\n") || !strings.Contains(e.repo.Body(), "` 1.0.0 `") {
		t.Error("title or body")
	}
	if !strings.Contains(e.repo.Git(e.repo.Origin, "log", "--all", "--format=%s"), "chore: update widget to release/1\n") {
		t.Error("the commit subject does not show the raw version")
	}
}

func TestMissingLabelDoesNotBlock(t *testing.T) {
	e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
	e.repo.NoLabel()
	if err := e.run(t, testutil.Bump(), 5); err != nil {
		t.Fatal(err)
	}
	if e.repo.Created() != 1 || e.fake.Cursor() != 1 {
		t.Fatalf("created %d, acked %d", e.repo.Created(), e.fake.Cursor())
	}
}

// A branch that moves between the look and the push is not overwritten.
func TestPushHasALease(t *testing.T) {
	e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
	e.repo.Fail("create")
	if err := e.run(t, testutil.Bump(), 5); err == nil {
		t.Fatal("no error")
	}
	e.repo.Heal("create")
	e.repo.BeforePush(`"$git" --git-dir='` + e.repo.Origin + `' update-ref refs/heads/angelia/widget/1.1.0 main`)
	other := testutil.Model(func(context.Context, model.Request) (model.Proposal, error) {
		return model.Proposal{Edits: []guard.Edit{{Path: "compose.yaml", Content: []byte("other\n")}}}, nil
	})
	if err := e.run(t, other, 5); err == nil || e.fake.Cursor() != 0 {
		t.Fatalf("err = %v, acked %d", err, e.fake.Cursor())
	}
	if got := e.repo.Git(e.repo.Origin, "rev-parse", "angelia/widget/1.1.0"); got != e.repo.Git(e.repo.Origin, "rev-parse", "main") {
		t.Error("the moved branch was overwritten")
	}
}

// The branch starts from origin's base, fetched into a private ref: neither
// the local HEAD nor FETCH_HEAD takes part.
func TestWorktreeComesFromTheFetchedBase(t *testing.T) {
	e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
	e.commit(t)
	ahead := e.repo.Git(e.repo.Origin, "rev-parse", "main")
	e.repo.Git(e.repo.Dir, "reset", "-q", "--hard", "HEAD~1")
	fetchHead := filepath.Join(e.repo.Dir, ".git", "FETCH_HEAD")
	if err := os.WriteFile(fetchHead, []byte("untouched\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.run(t, testutil.Bump(), 5); err != nil {
		t.Fatal(err)
	}
	if got := e.repo.Git(e.repo.Origin, "rev-parse", "angelia/widget/1.1.0~1"); got != ahead {
		t.Errorf("parent %s, want %s", got, ahead)
	}
	if b, err := os.ReadFile(fetchHead); err != nil || string(b) != "untouched\n" {
		t.Errorf("FETCH_HEAD = %q, %v", b, err)
	}
}

// Only the commands that talk to GitHub get a GitHub token, and none gets the
// other secrets. The author does not come from the user's environment.
func TestSecretsAndIdentityOfGitAndGH(t *testing.T) {
	e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
	for _, name := range []string{"ANGELIA_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "GITHUB_TOKEN", "GH_REPO", "GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(name, "synthetic")
	}
	if err := e.run(t, testutil.Bump(), 5); err != nil {
		t.Fatal(err)
	}
	remote := []string{"fetch", "ls-remote", "push"}
	seen := map[string]bool{}
	for _, line := range e.repo.GitEnv() {
		sub, secrets, _ := strings.Cut(line, ": ")
		seen[sub] = true
		want := ""
		if slices.Contains(remote, sub) {
			want = "gh "
		}
		if secrets != want {
			t.Errorf("git %s got %q, want %q", sub, secrets, want)
		}
	}
	for _, sub := range append(remote, "worktree", "add", "commit") {
		if !seen[sub] {
			t.Errorf("git %s was not recorded", sub)
		}
	}
	for _, line := range e.repo.GHEnv() {
		if !strings.HasSuffix(line, ": gh ") {
			t.Errorf("gh: %q", line)
		}
	}
	if got := e.repo.Git(e.repo.Origin, "log", "-1", "--format=%an %cn", "angelia/widget/1.1.0"); got != "angelia-agent angelia-agent\n" {
		t.Errorf("author and committer = %q", got)
	}
}

func TestHooksDoNotRun(t *testing.T) {
	e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
	ran := filepath.Join(t.TempDir(), "ran")
	for _, hook := range []string{"pre-commit", "commit-msg", "post-checkout", "pre-push"} {
		script := "#!/bin/sh\necho " + hook + " >>'" + ran + "'\n"
		if err := os.WriteFile(filepath.Join(e.repo.Dir, ".git", "hooks", hook), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.run(t, testutil.Bump(), 5); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(ran); err == nil {
		t.Errorf("hooks ran: %s", b)
	}
}

func TestTitleAndSubjectAreMadeSafe(t *testing.T) {
	ev := testutil.Event(1, "widget", "1.1.0")
	ev["event"].(map[string]any)["data"].(map[string]any)["package"] = "@octocat fixes #1"
	e := newEnv(t, ev)
	m := testutil.Model(func(ctx context.Context, req model.Request) (model.Proposal, error) {
		p, err := testutil.Bump()(ctx, req)
		p.Title = "bump @octocat\nfixes #2"
		return p, err
	})
	if err := e.run(t, m, 5); err != nil {
		t.Fatal(err)
	}
	if args := e.repo.Args(); !strings.Contains(args, "--title=bump @\u200boctocat fixes #\u200b2\n") {
		t.Errorf("args = %q", args)
	}
	if got := e.repo.Git(e.repo.Origin, "log", "-1", "--format=%s", "angelia/widget/1.1.0"); got != "chore: update @\u200boctocat fixes #\u200b1 to 1.1.0\n" {
		t.Errorf("subject = %q", got)
	}
}

// commit commits what is in the clone and pushes it to origin's main.
func (e *env) commit(t *testing.T) {
	t.Helper()
	e.repo.Git(e.repo.Dir, "add", "-A")
	e.repo.Git(e.repo.Dir, "-c", "user.name=t", "-c", "user.email=t@example.org", "commit", "-q", "--allow-empty", "-m", "more")
	e.repo.Git(e.repo.Dir, "push", "-q", "origin", "HEAD:main")
}

func TestBadEventIDStopsTheRun(t *testing.T) {
	ev := testutil.Event(1, "widget", "1.1.0")
	ev["event"].(map[string]any)["id"] = "--> x"
	e := newEnv(t, ev)
	if err := e.run(t, testutil.Bump(), 5); err == nil || e.fake.Cursor() != 0 {
		t.Fatalf("err = %v, acked %d", err, e.fake.Cursor())
	}
}

// The model sees two tools, and a call of any other one is an error result
// that never reaches the server.
func TestModelSeesOnlyReadOnlyTools(t *testing.T) {
	e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
	m := testutil.Model(func(ctx context.Context, req model.Request) (model.Proposal, error) {
		tools, err := req.Tools.Tools(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range tools {
			names = append(names, tool.Name)
		}
		slices.Sort(names)
		if !slices.Equal(names, []string{"latest_version", "list_watches"}) {
			t.Errorf("tools = %v", names)
		}
		for _, name := range []string{"add_watch", "ack_event", "events_since"} {
			_, isError, err := req.Tools.Call(ctx, name, []byte(`{"consumer":"migration-agent","seq":99}`))
			if err != nil || !isError {
				t.Errorf("%s: isError %v, err %v", name, isError, err)
			}
		}
		if _, isError, err := req.Tools.Call(ctx, "list_watches", nil); err != nil || isError {
			t.Errorf("list_watches: isError %v, err %v", isError, err)
		}
		files, err := req.Files.List()
		if err != nil || !slices.Equal(files, []string{"compose.yaml"}) {
			t.Errorf("files = %v, %v", files, err)
		}
		return model.Proposal{}, nil
	})
	if err := e.run(t, m, 5); err != nil {
		t.Fatal(err)
	}
	if e.fake.Called("add_watch") != 0 || e.fake.Called("ack_event") != 1 || e.fake.Called("events_since") != 2 {
		t.Fatalf("calls = %v", e.fake.Calls)
	}
}

// Each event logs its cost, also when it fails.
func TestUsageIsLogged(t *testing.T) {
	for _, fail := range []error{nil, errors.New("429 after retries")} {
		e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
		err := e.run(t, testutil.Model(func(context.Context, model.Request) (model.Proposal, error) {
			return model.Proposal{Stopped: "stop reason max_tokens", Usage: model.Usage{Model: "m", Turns: 3, InputTokens: 1200, OutputTokens: 34}}, fail
		}), 5)
		if !errors.Is(err, fail) {
			t.Fatal(err)
		}
		if log := e.log.String(); !strings.Contains(log, "event seq 1: model m, 3 turns, 1200 input tokens, 34 output tokens\n") ||
			(fail == nil) != strings.Contains(log, "the model stopped early: stop reason max_tokens\n") {
			t.Errorf("log = %q", log)
		}
	}
}

// A used budget ends the run like --max-events: no error, and the event stays
// for the next run.
func TestBudgetEndsTheRun(t *testing.T) {
	e := newEnv(t, two()...)
	bump := testutil.Bump()
	calls := 0
	err := e.run(t, testutil.Model(func(ctx context.Context, req model.Request) (model.Proposal, error) {
		if calls++; calls == 2 {
			return model.Proposal{}, model.ErrBudget
		}
		return bump(ctx, req)
	}), 5)
	if err != nil || e.fake.Cursor() != 1 || e.repo.Created() != 1 || !strings.Contains(e.log.String(), "event seq 2: left for the next run") {
		t.Fatalf("err %v, acked %d, created %d\n%s", err, e.fake.Cursor(), e.repo.Created(), e.log.String())
	}
}

func TestReleaseNotesReachTheModel(t *testing.T) {
	status := http.StatusOK
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"body":"new option"}`))
	}))
	defer github.Close()
	for _, tc := range []struct {
		status int
		notes  string
		acked  int64
		log    string
	}{
		{http.StatusOK, "new option", 1, "opened"},
		{http.StatusNotFound, "", 1, "no release notes: GitHub answered 404"},
		{http.StatusBadGateway, "", 0, ""},
	} {
		status = tc.status
		ev := testutil.Event(1, "widget", "1.1.0")
		data := ev["event"].(map[string]any)["data"].(map[string]any)
		data["source"], data["package"], data["urls"] = "github-release", "acme/widget", nil
		e := newEnv(t, ev)
		e.github = github.URL
		err := e.run(t, testutil.Model(func(ctx context.Context, req model.Request) (model.Proposal, error) {
			if req.Notes.Body != tc.notes {
				t.Errorf("%d: notes = %+v", tc.status, req.Notes)
			}
			return testutil.Bump()(ctx, req)
		}), 5)
		if (err == nil) != (tc.acked == 1) || e.fake.Cursor() != tc.acked || !strings.Contains(e.log.String(), tc.log) {
			t.Errorf("%d: err %v, acked %d, log %q", tc.status, err, e.fake.Cursor(), e.log.String())
		}
	}
}
