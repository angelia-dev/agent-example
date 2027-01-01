//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/angelia-dev/agent-example/internal/cli"
	"github.com/angelia-dev/agent-example/internal/model"
	"github.com/angelia-dev/agent-example/internal/testutil"
)

// registry is an npm registry with one package. 1.1.0 appears once published
// is set.
func registry(published *atomic.Bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/widget" {
			http.NotFound(w, r)
			return
		}
		versions := `"1.0.0":{"dist":{"tarball":"http://127.0.0.1/widget-1.0.0.tgz"}}`
		times := `"1.0.0":"2026-01-01T00:00:00.000Z"`
		latest := "1.0.0"
		if published.Load() {
			versions += `,"1.1.0":{"dist":{"tarball":"http://127.0.0.1/widget-1.1.0.tgz"}}`
			times += `,"1.1.0":"2026-02-01T00:00:00.000Z"`
			latest = "1.1.0"
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"name":"widget","dist-tags":{"latest":%q},"versions":{%s},"time":{%s}}`, latest, versions, times)
	})
}

func freeAddress(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().String()
}

// start runs `angelia serve` on SQLite and returns its URL and a write token.
func start(t *testing.T, bin, registryURL string) (server, token string) {
	dir := t.TempDir()
	address := freeAddress(t)
	config := filepath.Join(dir, "angelia.yaml")
	yaml := fmt.Sprintf(`instance: {name: e2e}
listen: %s
database: {dsn: "sqlite://%s"}
http: {allow_http_hosts: [127.0.0.1], allow_networks: [127.0.0.0/8]}
sources:
  npm-fixture: {kind: npm, base_url: %q}
`, address, filepath.Join(dir, "angelia.db"), registryURL)
	if err := os.WriteFile(config, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}

	logs, err := os.Create(filepath.Join(dir, "serve.log"))
	if err != nil {
		t.Fatal(err)
	}
	serve := exec.Command(bin, "serve", "--config", config)
	serve.Stdout, serve.Stderr = logs, logs
	if err := serve.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = serve.Process.Signal(os.Interrupt)
		_ = serve.Wait()
		_ = logs.Close()
		if b, err := os.ReadFile(logs.Name()); t.Failed() && err == nil {
			t.Logf("angelia serve:\n%s", b)
		}
	})

	server = "http://" + address
	wait(t, 30*time.Second, "angelia to listen", func() bool {
		resp, err := http.Get(server + "/v1/version")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return true
	})
	out, err := exec.Command(bin, "token", "create", "--local", "--name", "e2e", "--scope", "write", "--config", config).Output()
	if err != nil {
		t.Fatalf("token create: %v", err)
	}
	return server, strings.TrimSpace(string(out))
}

func wait(t *testing.T, timeout time.Duration, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(timeout); !done(); time.Sleep(time.Second) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func api(t *testing.T, method, url, token, body string, out any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode >= 300 {
		t.Fatalf("%s %s: %s %v: %s", method, url, resp.Status, err, b)
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
}

func agent(t *testing.T, m model.Model, args ...string) string {
	t.Helper()
	var out strings.Builder
	if code := cli.Run(t.Context(), args, &out, &out, m); code != cli.ExitOK {
		t.Fatalf("angelia-agent %v: exit %d: %s", args, code, out.String())
	}
	return out.String()
}

// The watch interval is at least five minutes, so this test takes about that
// long.
func TestAgainstAngelia(t *testing.T) {
	bin := install(t, t.TempDir())
	t.Setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	// angelia mcp must not read the config file of the developer.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var published atomic.Bool
	fixtures := httptest.NewServer(registry(&published))
	t.Cleanup(fixtures.Close)
	server, token := start(t, bin, fixtures.URL)
	repo := testutil.NewRepo(t)
	t.Setenv("ANGELIA_SERVER", server)
	t.Setenv("ANGELIA_TOKEN", token)

	var watch struct {
		Status struct {
			BaselineDone bool `json:"baseline_done"`
		} `json:"status"`
	}
	api(t, http.MethodPut, server+"/v1/watches/widget", token,
		`{"source":"npm-fixture","coordinates":{"name":"widget"},"interval":"5m"}`, &watch)
	wait(t, time.Minute, "the baseline check", func() bool {
		api(t, http.MethodGet, server+"/v1/watches/widget", token, "", &watch)
		return watch.Status.BaselineDone
	})

	if out := agent(t, nil, "init", "--watch", "widget"); out != "consumer migration-agent: created\n" {
		t.Fatalf("init: %q", out)
	}
	if out := agent(t, nil, "init", "--watch", "widget"); out != "consumer migration-agent: unchanged\n" {
		t.Fatalf("second init: %q", out)
	}
	published.Store(true)
	var events struct {
		Items []struct {
			Seq int64 `json:"seq"`
		} `json:"items"`
	}
	wait(t, 7*time.Minute, "the release event", func() bool {
		api(t, http.MethodGet, server+"/v1/events?consumer=migration-agent", token, "", &events)
		return len(events.Items) > 0
	})

	run := []string{"run", "--once", "--repo-dir", repo.Dir}
	out := agent(t, testutil.Bump(), run...)
	acked := func() int64 {
		var c struct {
			AckedSeq int64 `json:"acked_seq"`
		}
		api(t, http.MethodGet, server+"/v1/consumers/migration-agent", token, "", &c)
		return c.AckedSeq
	}
	if repo.Created() != 1 || acked() != events.Items[0].Seq {
		t.Fatalf("created %d, acked %d, event %d: %s", repo.Created(), acked(), events.Items[0].Seq, out)
	}
	if !strings.Contains(repo.Body(), "` 1.1.0 `") {
		t.Errorf("body:\n%s", repo.Body())
	}

	// A second run does nothing, here over HTTP /mcp.
	agent(t, testutil.Bump(), append(run, "--mcp-url", server+"/mcp")...)
	if repo.Created() != 1 || acked() != events.Items[0].Seq {
		t.Fatalf("second run: created %d, acked %d", repo.Created(), acked())
	}
}
