package cli_test

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/angelia-dev/agent-example/internal/cli"
	"github.com/angelia-dev/agent-example/internal/model"
	"github.com/angelia-dev/agent-example/internal/testutil"
)

const token = "ang_syntheticTokenForTests"

// With FAKE_ANGELIA_MCP set, the test binary is `angelia mcp`.
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_ANGELIA_MCP") == "1" {
		fake := &testutil.Angelia{Events: []map[string]any{testutil.Event(1, "widget", "1.1.0")}}
		t := &testing.T{} // only used if the contract cannot be read
		if err := fake.Server(t).Run(context.Background(), &mcp.StdioTransport{}); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func run(t *testing.T, m model.Model, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errs strings.Builder
	code = cli.Run(t.Context(), args, &out, &errs, m)
	if all := out.String() + errs.String(); strings.Contains(all, token) || strings.Contains(all, testutil.Token) {
		t.Errorf("a token was printed:\n%s", all)
	}
	return code, out.String(), errs.String()
}

func TestInit(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/v1/consumers/migration-agent" ||
			r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request %s %s", r.Method, r.URL)
		}
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		change, status := "created", http.StatusCreated
		if len(bodies) > 1 {
			change, status = "unchanged", http.StatusOK
		}
		w.Header().Set("Angelia-Change", change)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	t.Setenv("ANGELIA_SERVER", srv.URL+"/")
	t.Setenv("ANGELIA_TOKEN", token)

	for _, want := range []string{"created", "unchanged"} {
		code, out, errs := run(t, nil, "init", "--watch", "widget", "--watch", "gadget")
		if code != cli.ExitOK || out != "consumer migration-agent: "+want+"\n" {
			t.Fatalf("code %d, out %q, err %q", code, out, errs)
		}
	}
	const body = `{"filter":{"watch":["widget","gadget"],"type":["release.published"]},"start":"latest"}`
	if bodies[0] != body || bodies[1] != body {
		t.Errorf("bodies = %q", bodies)
	}
}

func TestInitErrors(t *testing.T) {
	status, body := http.StatusForbidden, `{"status":403,"required_scope":"write","title":"Forbidden"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		// A server that repeats the token is redacted.
		_, _ = io.WriteString(w, strings.Replace(body, "TOKEN", token, 1))
	}))
	defer srv.Close()
	t.Setenv("ANGELIA_SERVER", srv.URL)
	t.Setenv("ANGELIA_TOKEN", token)
	if code, _, errs := run(t, nil, "init"); code != cli.ExitScope || !strings.Contains(errs, "the token needs the write scope") {
		t.Errorf("403: %d %q", code, errs)
	}
	status, body = http.StatusBadGateway, "bad gateway for TOKEN"
	if code, _, errs := run(t, nil, "init"); code != cli.ExitFailure || !strings.Contains(errs, "[redacted]") {
		t.Errorf("502: %d %q", code, errs)
	}
	for _, args := range [][]string{{"init", "--watch", "Bad Name"}, {"init", "--consumer", "../x"}, {"init", "extra"}, {"nope"}, {}} {
		if code, _, _ := run(t, nil, args...); code != cli.ExitFailure {
			t.Errorf("%v: code %d", args, code)
		}
	}
	for _, server := range []string{"http://angelia.example.org", "http://user:pw@127.0.0.1:1", "ftp://x", "://"} {
		t.Setenv("ANGELIA_SERVER", server)
		if code, _, errs := run(t, nil, "init"); code != cli.ExitFailure || strings.Contains(errs, "pw") {
			t.Errorf("%s: %d %q", server, code, errs)
		}
	}
	t.Setenv("ANGELIA_TOKEN", "")
	if code, _, errs := run(t, nil, "init"); code != cli.ExitFailure || !strings.Contains(errs, "ANGELIA_TOKEN") {
		t.Errorf("no token: %d %q", code, errs)
	}
}

// A redirect would send the bearer token to another address.
func TestRedirectsAreNotFollowed(t *testing.T) {
	followed := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed++ }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	t.Setenv("ANGELIA_TOKEN", token)
	t.Setenv("ANGELIA_SERVER", "")
	if code, _, errs := run(t, nil, "init", "--server", srv.URL); code != cli.ExitFailure {
		t.Errorf("init: %d %q", code, errs)
	}
	repo := testutil.NewRepo(t)
	if code, _, errs := run(t, testutil.Bump(), "run", "--once", "--repo-dir", repo.Dir, "--mcp-url", srv.URL); code != cli.ExitFailure {
		t.Errorf("run: %d %q", code, errs)
	}
	if followed != 0 {
		t.Errorf("%d requests followed a redirect", followed)
	}
}

func TestServerIsRequired(t *testing.T) {
	repo := testutil.NewRepo(t)
	t.Setenv("ANGELIA_TOKEN", token)
	t.Setenv("ANGELIA_SERVER", "")
	for _, args := range [][]string{{"init"}, {"run", "--once", "--repo-dir", repo.Dir}} {
		if code, _, errs := run(t, testutil.Bump(), args...); code != cli.ExitFailure || !strings.Contains(errs, "ANGELIA_SERVER or --server") {
			t.Errorf("%v: %d %q", args, code, errs)
		}
	}
	if code, _, errs := run(t, nil, "init", "--help"); code != cli.ExitOK || !strings.Contains(errs, "ANGELIA_SERVER") {
		t.Errorf("help: %d %q", code, errs)
	}
}

func TestDefaultMaxEventsIsFive(t *testing.T) {
	fake := &testutil.Angelia{}
	for i := range 7 {
		fake.Events = append(fake.Events, testutil.Event(int64(i+1), "widget", "1.1."+strconv.Itoa(i)))
	}
	repo, args := serve(t, fake)
	if code, _, errs := run(t, testutil.Bump(), args...); code != cli.ExitOK || fake.Cursor() != 5 || repo.Created() != 5 {
		t.Fatalf("code %d, acked %d: %q", code, fake.Cursor(), errs)
	}
}

// A clone of a local directory has no GitHub repository to name.
func TestLocalOrigin(t *testing.T) {
	fake := &testutil.Angelia{Events: []map[string]any{testutil.Event(1, "widget", "1.1.0")}}
	repo, args := serve(t, fake)
	repo.Git(repo.Dir, "remote", "set-url", "origin", repo.Origin)
	repo.SetGHRepo("")
	if code, _, errs := run(t, testutil.Bump(), args...); code != cli.ExitOK || repo.Created() != 1 {
		t.Fatalf("code %d: %q", code, errs)
	}
	repo.Git(repo.Dir, "remote", "set-url", "origin", "https://gitlab.example.org/a/b/c.git")
	if code, _, errs := run(t, testutil.Bump(), args...); code != cli.ExitFailure || !strings.Contains(errs, "cannot tell the repository") {
		t.Errorf("code %d: %q", code, errs)
	}
}

func TestRunWithoutModelNeverReadsOrAcks(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests++ }))
	defer srv.Close()
	t.Setenv("ANGELIA_TOKEN", token)
	code, _, errs := run(t, nil, "run", "--once", "--mcp-url", srv.URL)
	if code != cli.ExitFailure || !strings.Contains(errs, "ANTHROPIC_API_KEY is not set") || requests != 0 {
		t.Errorf("code %d, requests %d, %q", code, requests, errs)
	}
}

func TestRunFlags(t *testing.T) {
	repo := testutil.NewRepo(t)
	for _, args := range [][]string{
		{"run"},
		{"run", "--once", "--max-events", "0"},
		{"run", "--once", "--consumer", "A B"},
		{"run", "--once", "--nope"},
		{"run", "--once", "--repo-dir", t.TempDir()},
		{"run", "--once", "--repo-dir", repo.Dir, "--base", "-x"},
		{"run", "--once", "--repo-dir", repo.Dir, "--mcp-url", "http://angelia.example.org/mcp"},
		{"run", "--once", "--repo-dir", repo.Dir, "--mcp-url", "http://127.0.0.1:1/mcp"},
	} {
		t.Setenv("ANGELIA_TOKEN", token)
		if code, _, errs := run(t, testutil.Bump(), args...); code != cli.ExitFailure {
			t.Errorf("%v: %d %q", args, code, errs)
		}
	}
	t.Setenv("ANGELIA_TOKEN", "")
	if code, _, errs := run(t, testutil.Bump(), "run", "--once", "--repo-dir", repo.Dir, "--mcp-url", "http://127.0.0.1:1/mcp"); code != cli.ExitFailure || !strings.Contains(errs, "ANGELIA_TOKEN") {
		t.Errorf("no token: %d %q", code, errs)
	}
	if code, _, _ := run(t, testutil.Bump(), "run", "--help"); code != cli.ExitOK {
		t.Error("--help")
	}
}

// serve runs the fake as /mcp and returns a repository and the run command.
func serve(t *testing.T, fake *testutil.Angelia) (*testutil.Repo, []string) {
	repo := testutil.NewRepo(t)
	handler := fake.HTTPHandler(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("ANGELIA_TOKEN", token)
	return repo, []string{"run", "--once", "--repo-dir", repo.Dir, "--mcp-url", srv.URL + "/mcp"}
}

func TestRunOverHTTP(t *testing.T) {
	fake := &testutil.Angelia{Events: []map[string]any{testutil.Event(1, "widget", "1.1.0")}}
	repo, args := serve(t, fake)
	code, _, errs := run(t, testutil.Bump(), args...)
	if code != cli.ExitOK || fake.Cursor() != 1 || repo.Created() != 1 {
		t.Fatalf("code %d, acked %d, %q", code, fake.Cursor(), errs)
	}
}

func TestExitCodes(t *testing.T) {
	for name, tc := range map[string]struct {
		tool    string
		problem map[string]any
		code    int
		want    string
	}{
		"cursor expired": {"events_since", map[string]any{"status": 410, "oldest_seq": 42}, cli.ExitCursorExpired, "oldest_seq=42"},
		"missing scope":  {"ack_event", map[string]any{"status": 403, "required_scope": "write"}, cli.ExitScope, "the token needs the write scope"},
		"unreachable":    {"events_since", map[string]any{"status": 502, "title": "api-unreachable"}, cli.ExitFailure, "api-unreachable"},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &testutil.Angelia{
				Events: []map[string]any{testutil.Event(1, "widget", "1.1.0")},
				Fail:   map[string]map[string]any{tc.tool: tc.problem},
			}
			_, args := serve(t, fake)
			code, _, errs := run(t, testutil.Bump(), args...)
			if code != tc.code || !strings.Contains(errs, tc.want) {
				t.Fatalf("code %d, want %d: %q", code, tc.code, errs)
			}
			if fake.Cursor() != 0 {
				t.Fatalf("acked %d", fake.Cursor())
			}
			if tc.tool == "events_since" && fake.Called("ack_event") != 0 {
				t.Fatal("ack_event was called")
			}
		})
	}
}

// By default the agent starts `angelia mcp` from PATH. The token goes through
// the environment, and GH_TOKEN does not go at all.
func TestRunOverStdio(t *testing.T) {
	repo := testutil.NewRepo(t)
	bin, record := t.TempDir(), filepath.Join(t.TempDir(), "record")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho \"args=$*\" >'" + record + "'\nenv >>'" + record +
		"'\necho \"log with $ANGELIA_TOKEN\" >&2\nFAKE_ANGELIA_MCP=1 exec '" + exe + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "angelia"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ANGELIA_TOKEN", token)
	t.Setenv("ANGELIA_SERVER", "https://angelia.example.org")
	t.Setenv("XDG_CONFIG_HOME", bin)
	t.Setenv("HTTPS_PROXY", "http://proxy.example.org")
	for _, name := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "GITHUB_TOKEN", "UNRELATED"} {
		t.Setenv(name, "synthetic")
	}
	code, _, errs := run(t, testutil.Bump(), "run", "--once", "--repo-dir", repo.Dir, "--server", "https://other.example.org")
	if code != cli.ExitOK || repo.Created() != 1 {
		t.Fatalf("code %d: %q", code, errs)
	}
	// The log of angelia mcp is passed on, without the token.
	if !strings.Contains(errs, "log with [redacted]") {
		t.Errorf("stderr = %q", errs)
	}
	got, err := os.ReadFile(record)
	if err != nil || !strings.HasPrefix(string(got), "args=mcp\n") {
		t.Fatalf("record %q, %v", got, err)
	}
	for _, want := range []string{
		"ANGELIA_TOKEN=" + token, "ANGELIA_SERVER=https://other.example.org",
		"XDG_CONFIG_HOME=" + bin, "HTTPS_PROXY=http://proxy.example.org", "PATH=", "HOME=",
	} {
		if !strings.Contains(string(got), "\n"+want) {
			t.Errorf("angelia mcp lacks %s", want)
		}
	}
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "UNRELATED"} {
		if strings.Contains(string(got), "\n"+name+"=") {
			t.Errorf("angelia mcp got %s", name)
		}
	}
}

// Over HTTPS (here plain HTTP on loopback) git gets GH_TOKEN from gh's
// credential helper, never from a command line or a configuration file.
func TestGitUsesTheCredentialHelper(t *testing.T) {
	var mu sync.Mutex
	var passwords []string
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if auth, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Basic "); ok {
			b, _ := base64.StdEncoding.DecodeString(auth)
			passwords = append(passwords, string(b))
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer origin.Close()
	fake := &testutil.Angelia{Events: []map[string]any{testutil.Event(1, "widget", "1.1.0")}}
	repo, args := serve(t, fake)
	repo.Git(repo.Dir, "remote", "set-url", "origin", origin.URL+"/acme/repo.git")
	repo.SetGHRepo("127.0.0.1/acme/repo")

	code, _, errs := run(t, testutil.Bump(), args...)
	if code != cli.ExitFailure || fake.Cursor() != 0 {
		t.Fatalf("code %d, acked %d: %q", code, fake.Cursor(), errs)
	}
	if len(passwords) == 0 || passwords[0] != "x-access-token:"+testutil.Token {
		t.Errorf("credentials = %q", passwords)
	}
	config := repo.Git(repo.Dir, "config", "--local", "--list")
	if strings.Contains(config+repo.Args(), testutil.Token) {
		t.Error("the token is in the git configuration or in gh's arguments")
	}
}

// An error that repeats the API key is redacted.
func TestTheModelKeyIsNeverPrinted(t *testing.T) {
	const key = "synthetic-anthropic-key"
	t.Setenv("ANTHROPIC_API_KEY", key)
	_, args := serve(t, &testutil.Angelia{Events: []map[string]any{testutil.Event(1, "widget", "1.1.0")}})
	code, _, errs := run(t, testutil.Model(func(context.Context, model.Request) (model.Proposal, error) {
		return model.Proposal{}, errors.New("401 for " + key)
	}), args...)
	if code != cli.ExitFailure || strings.Contains(errs, key) || !strings.Contains(errs, "401 for [redacted]") {
		t.Errorf("code %d, %q", code, errs)
	}
}

// transport sends the requests for api.github.com to a handler, and the others
// to the network.
type transport struct {
	network http.RoundTripper
	github  http.HandlerFunc
}

func (tr transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "api.github.com" {
		return tr.network.RoundTrip(r)
	}
	w := httptest.NewRecorder()
	tr.github(w, r)
	return w.Result(), nil
}

func TestReleaseNotesAreReadWithGHToken(t *testing.T) {
	ev := testutil.Event(1, "widget", "1.1.0")
	data := ev["event"].(map[string]any)["data"].(map[string]any)
	data["source"], data["package"], data["urls"] = "github-release", "acme/widget", nil
	_, args := serve(t, &testutil.Angelia{Events: []map[string]any{ev}})
	network := http.DefaultTransport
	defer func() { http.DefaultTransport = network }()
	auth := ""
	http.DefaultTransport = transport{network, func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_, _ = io.WriteString(w, `{"body":"new option"}`)
	}}
	code, _, errs := run(t, testutil.Model(func(ctx context.Context, req model.Request) (model.Proposal, error) {
		if req.Notes.Body != "new option" {
			t.Errorf("notes = %+v", req.Notes)
		}
		return testutil.Bump()(ctx, req)
	}), args...)
	if code != cli.ExitOK || auth != "Bearer "+testutil.Token {
		t.Errorf("code %d, token sent: %v, %q", code, auth != "", errs)
	}
}

// A dry run runs no gh command, contacts no remote, needs no GH_TOKEN and never
// acknowledges, so the same events are still there afterwards.
func TestDryRun(t *testing.T) {
	fake := &testutil.Angelia{Events: []map[string]any{
		testutil.Event(1, "widget", "1.1.0"),
		testutil.Event(2, "widget", "1.2.0"),
	}}
	repo, args := serve(t, fake)
	repo.Git(repo.Dir, "remote", "set-url", "origin", "https://unreachable.invalid/acme/repo.git")
	t.Setenv("GH_TOKEN", "")
	branches := repo.Branches()
	for range 2 {
		code, out, errs := run(t, testutil.Bump(), append(args, "--dry-run")...)
		if code != cli.ExitOK {
			t.Fatalf("code %d: %q", code, errs)
		}
		for _, want := range []string{
			"Branch: angelia/widget/1.1.0\n", "Branch: angelia/widget/1.2.0\n", "Title: ",
			"<!-- angelia-event: " + testutil.EventID(1), "diff --git a/sample/", "\n+",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("output lacks %q:\n%s", want, out)
			}
		}
		if !strings.Contains(errs, "dry run: nothing pushed") {
			t.Errorf("stderr = %q", errs)
		}
	}
	if fake.Called("ack_event") != 0 || repo.Created() != 0 || repo.Args() != "" {
		t.Errorf("acks %d, pull requests %d, gh %q", fake.Called("ack_event"), repo.Created(), repo.Args())
	}
	if got := repo.Branches(); !slices.Equal(got, branches) {
		t.Errorf("origin has branches %v, had %v", got, branches)
	}
	if got := repo.Git(repo.Dir, "worktree", "list"); strings.Count(got, "\n") > 1 || repo.Git(repo.Dir, "status", "--porcelain") != "" {
		t.Errorf("the clone changed: %q", got)
	}
}

func TestDryRunWithoutEventsNeverAcks(t *testing.T) {
	fake := &testutil.Angelia{}
	_, args := serve(t, fake)
	code, out, errs := run(t, testutil.Bump(), append(args, "--dry-run", "--base", "main")...)
	if code != cli.ExitOK || out != "" || !strings.Contains(errs, "no pending event") || fake.Called("ack_event") != 0 {
		t.Errorf("code %d, out %q, err %q", code, out, errs)
	}
	if code, _, errs := run(t, testutil.Bump(), append(args, "--dry-run", "--base", "-x")...); code != cli.ExitFailure {
		t.Errorf("bad base: %d %q", code, errs)
	}
}

func TestInitStart(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		w.Header().Set("Angelia-Change", "created")
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	t.Setenv("ANGELIA_SERVER", srv.URL)
	t.Setenv("ANGELIA_TOKEN", token)
	if code, _, errs := run(t, nil, "init", "--start", "earliest"); code != cli.ExitOK {
		t.Fatalf("code %d: %q", code, errs)
	}
	if code, _, errs := run(t, nil, "init", "--start", "now"); code != cli.ExitFailure || !strings.Contains(errs, "latest or earliest") {
		t.Errorf("code %d: %q", code, errs)
	}
	if len(bodies) != 1 || bodies[0] != `{"filter":{"type":["release.published"]},"start":"earliest"}` {
		t.Errorf("bodies = %q", bodies)
	}
}
