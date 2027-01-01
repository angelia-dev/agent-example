// Package notes finds the release notes of an event. The harness does this, so
// the model never fetches a URL.
package notes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/angelia-dev/agent-example/internal/angelia"
	"github.com/angelia-dev/agent-example/internal/model"
)

const (
	timeout = 30 * time.Second
	maxBody = 8 << 20 // a release also lists its assets
)

// GitHub reads release notes from the GitHub REST API.
type GitHub struct {
	// Token is GH_TOKEN. Without it the requests are anonymous.
	Token string
	// BaseURL is for tests. Empty means https://api.github.com, and no flag or
	// variable changes that: the token goes there.
	BaseURL string
}

// Of returns the notes in the event. When it has none and the source is
// github-release, it asks GitHub. missing says why notes that were asked for
// are not there; the event is handled without them. An error is a failure that
// a later run may not have.
func (g GitHub) Of(ctx context.Context, d angelia.Data) (n model.Notes, missing string, err error) {
	if d.Notes != nil {
		return cut(d.Notes.Body, d.Notes.Truncated), "", nil
	}
	if d.Source != "github-release" {
		return n, "", nil
	}
	// A GitHub Enterprise server has the same source kind. The repository of
	// that name on github.com could belong to anyone.
	if d.URLs.Release != nil && !strings.HasPrefix(*d.URLs.Release, "https://github.com/") {
		return n, "the release is not on github.com", nil
	}
	path, ok := releasePath(d.Package, d.Version)
	if !ok {
		return n, "the repository or the tag has an unexpected form", nil
	}
	return g.fetch(ctx, path)
}

func cut(s string, truncated bool) model.Notes {
	body, more := model.Cut(strings.ToValidUTF8(s, "\uFFFD"), model.MaxNotes)
	return model.Notes{Body: body, Truncated: truncated || more}
}

var (
	repository = regexp.MustCompile(`^([A-Za-z0-9_-]{1,39})/([A-Za-z0-9._-]{1,100})$`)
	badTag     = regexp.MustCompile(`[\x00-\x20\x7f\\]|\.\.|^\.?$`)
)

// releasePath returns the path of the release with this tag.
func releasePath(repo, tag string) (string, bool) {
	m := repository.FindStringSubmatch(repo)
	if m == nil || m[2] == "." || m[2] == ".." || len(tag) > 255 || badTag.MatchString(tag) {
		return "", false
	}
	return "/repos/" + m[1] + "/" + m[2] + "/releases/tags/" + url.PathEscape(tag), true
}

func (g GitHub) fetch(ctx context.Context, path string) (n model.Notes, missing string, err error) {
	base := g.BaseURL
	if base == "" {
		base = "https://api.github.com"
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return n, "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "angelia-agent")
	if g.Token != "" {
		req.Header.Set("Authorization", "Bearer "+g.Token)
	}
	client := &http.Client{CheckRedirect: sameHost}
	resp, err := client.Do(req)
	if err != nil {
		return n, "", err
	}
	defer func() { _ = resp.Body.Close() }()

	h := resp.Header
	// GitHub answers 403 as well as 429 to a client over its rate limit.
	// The headers do not always say so, but then the message does.
	limited := resp.StatusCode == http.StatusTooManyRequests
	if resp.StatusCode == http.StatusForbidden {
		b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if err != nil {
			return n, "", err
		}
		limited = h.Get("Retry-After") != "" || h.Get("X-RateLimit-Remaining") == "0" ||
			strings.Contains(strings.ToLower(string(b)), "rate limit")
	}
	switch {
	case resp.StatusCode == http.StatusOK:
	case limited, resp.StatusCode >= http.StatusInternalServerError:
		// This passes. The release gets one pull request, so wait for its notes.
		return n, "", fmt.Errorf("GitHub answered %s", resp.Status)
	case resp.StatusCode == http.StatusUnauthorized:
		// The pull request would fail too.
		return n, "", errors.New("GitHub refused GH_TOKEN (401)")
	default:
		// A later run would get the same answer: go on without notes.
		return n, "GitHub answered " + resp.Status, nil
	}
	var release struct {
		Body string `json:"body"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&release); err != nil {
		return n, "", fmt.Errorf("read the release: %w", err)
	}
	return cut(release.Body, false), "", nil
}

// sameHost follows a redirect only on the same host, which GitHub sends for a
// renamed repository. The token goes nowhere else.
func sameHost(next *http.Request, via []*http.Request) error {
	first := via[0].URL
	if len(via) > 3 || next.URL.Scheme != first.Scheme || next.URL.Host != first.Host {
		return http.ErrUseLastResponse
	}
	return nil
}
