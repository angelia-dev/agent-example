package loop_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/angelia-dev/agent-example/internal/angelia"
	"github.com/angelia-dev/agent-example/internal/guard"
	"github.com/angelia-dev/agent-example/internal/loop"
	"github.com/angelia-dev/agent-example/internal/model"
	"github.com/angelia-dev/agent-example/internal/pr"
	"github.com/angelia-dev/agent-example/internal/testutil"
)

type env struct {
	fake *testutil.Angelia
	repo *testutil.Repo
	log  strings.Builder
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
		"unsafe version":   {event: testutil.Event(1, "widget", "--upload-pack=x"), log: "by hand"},
		"dots in version":  {event: testutil.Event(1, "widget", "1..2"), log: "by hand"},
		"slash in version": {event: testutil.Event(1, "widget", "release/1"), log: "by hand"},
		"unsafe watch":     {event: testutil.Event(1, "-x;y", "1.0.0"), log: "by hand"},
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
	e.repo.List(testutil.PR{Body: e.repo.Body(), State: "OPEN"})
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
	marker := "<!-- angelia-event: " + testutil.EventID(1) + " -->"
	t.Run("branch", func(t *testing.T) {
		e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
		e.repo.Git(e.repo.Dir, "push", "-q", "origin", "HEAD:refs/heads/angelia/widget/1.1.0")
		err := e.run(t, testutil.Bump(), 5)
		if err == nil || !strings.Contains(err.Error(), "not made for event") || e.fake.Cursor() != 0 {
			t.Fatalf("err = %v, acked %d", err, e.fake.Cursor())
		}
	})
	t.Run("open pull request", func(t *testing.T) {
		e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
		e.repo.List(testutil.PR{Body: "by hand", State: "OPEN", URL: "https://github.example.org/pull/9"})
		err := e.run(t, testutil.Bump(), 5)
		if err == nil || !strings.Contains(err.Error(), "pull/9") || e.fake.Cursor() != 0 || e.repo.Created() != 0 {
			t.Fatalf("err = %v, acked %d", err, e.fake.Cursor())
		}
	})
	t.Run("marker from a fork does not count", func(t *testing.T) {
		e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
		e.repo.List(testutil.PR{Body: marker, State: "OPEN", IsCrossRepository: true})
		if err := e.run(t, testutil.Bump(), 5); err != nil {
			t.Fatal(err)
		}
		if e.repo.Created() != 1 {
			t.Fatal("no pull request")
		}
	})
	t.Run("merged pull request of the event", func(t *testing.T) {
		e := newEnv(t, testutil.Event(1, "widget", "1.1.0"))
		e.repo.List(testutil.PR{Body: marker + "\nmore", State: "MERGED"})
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

// A page with nothing for this consumer still moves the cursor, or a long run
// of filtered events would be scanned again for ever.
func TestEmptyPageWithMoreIsPassed(t *testing.T) {
	e := newEnv(t)
	e.fake.Pages = []map[string]any{
		{"items": []any{}, "next_after": 500, "has_more": true},
		{"items": []any{}, "next_after": 500, "has_more": true},
	}
	if err := e.run(t, testutil.Bump(), 5); err != nil {
		t.Fatal(err)
	}
	if e.fake.Cursor() != 500 || e.fake.Called("events_since") != 2 {
		t.Fatalf("acked %d, reads %d", e.fake.Cursor(), e.fake.Called("events_since"))
	}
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
