package notes_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/angelia-dev/agent-example/internal/angelia"
	"github.com/angelia-dev/agent-example/internal/model"
	"github.com/angelia-dev/agent-example/internal/notes"
	"github.com/angelia-dev/agent-example/internal/testutil"
)

func release() angelia.Data {
	u := "https://github.com/acme/widget/releases/tag/v1"
	return angelia.Data{Source: "github-release", Package: "acme/widget", Version: "v1", URLs: angelia.URLs{Release: &u}}
}

// github serves h and counts the requests.
func github(t *testing.T, h http.HandlerFunc) (notes.GitHub, *int) {
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n++; h(w, r) }))
	t.Cleanup(srv.Close)
	return notes.GitHub{Token: testutil.Token, BaseURL: srv.URL}, &n
}

func body(w http.ResponseWriter, s string) {
	_ = json.NewEncoder(w).Encode(map[string]string{"body": s})
}

func TestNotesInTheEvent(t *testing.T) {
	g, requests := github(t, func(http.ResponseWriter, *http.Request) {})
	long := strings.Repeat("a", model.MaxNotes-1) + "é and more"
	for name, tc := range map[string]struct {
		in   angelia.Notes
		want model.Notes
	}{
		"short":             {angelia.Notes{Body: "fixes"}, model.Notes{Body: "fixes"}},
		"empty":             {angelia.Notes{}, model.Notes{}},
		"cut by angelia":    {angelia.Notes{Body: "fix", Truncated: true}, model.Notes{Body: "fix", Truncated: true}},
		"oversize":          {angelia.Notes{Body: long}, model.Notes{Body: long[:model.MaxNotes-1], Truncated: true}},
		"exactly the limit": {angelia.Notes{Body: long[:model.MaxNotes-1] + "b"}, model.Notes{Body: long[:model.MaxNotes-1] + "b"}},
	} {
		d := release()
		d.Notes = &tc.in
		if got, missing, err := g.Of(t.Context(), d); got != tc.want || missing != "" || err != nil {
			t.Errorf("%s: %d bytes, truncated %v, %q, %v", name, len(got.Body), got.Truncated, missing, err)
		}
	}
	if *requests != 0 {
		t.Errorf("%d requests", *requests)
	}
}

func TestFetched(t *testing.T) {
	var got *http.Request
	content := "## v1\n- new option"
	g, _ := github(t, func(w http.ResponseWriter, r *http.Request) { got = r; body(w, content) })
	d := release()
	d.Version = "pkg/v1?x#y%2F"
	n, missing, err := g.Of(t.Context(), d)
	if err != nil || missing != "" || n != (model.Notes{Body: content}) {
		t.Fatalf("%+v, %q, %v", n, missing, err)
	}
	if got.RequestURI != "/repos/acme/widget/releases/tags/pkg%2Fv1%3Fx%23y%252F" || got.Header.Get("Authorization") != "Bearer "+testutil.Token {
		t.Errorf("request %s", got.RequestURI)
	}

	content = strings.Repeat("é", model.MaxNotes)
	if n, _, err := g.Of(t.Context(), d); err != nil || len(n.Body) != model.MaxNotes || !n.Truncated {
		t.Errorf("oversize: %d bytes, %v, %v", len(n.Body), n.Truncated, err)
	}
	g.Token = ""
	if _, _, err := g.Of(t.Context(), d); err != nil || got.Header.Get("Authorization") != "" {
		t.Errorf("anonymous: %v", err)
	}
}

func TestStatuses(t *testing.T) {
	for name, tc := range map[string]struct {
		status  int
		header  string
		stops   bool
		content string
	}{
		"not found":          {status: 404},
		"forbidden":          {status: 403, content: `{"message":"Resource not accessible by integration"}`},
		"limit in the body":  {status: 403, content: `{"message":"You have exceeded a secondary Rate Limit."}`, stops: true},
		"gone":               {status: 451},
		"rate limit":         {status: 429, stops: true},
		"rate limit as 403":  {status: 403, header: "X-RateLimit-Remaining", stops: true},
		"second limit":       {status: 403, header: "Retry-After", stops: true},
		"server error":       {status: 502, stops: true},
		"bad token":          {status: 401, stops: true},
		"not a JSON release": {status: 200, content: "<html>", stops: true},
	} {
		g, _ := github(t, func(w http.ResponseWriter, _ *http.Request) {
			if tc.header != "" {
				w.Header().Set(tc.header, "0")
			}
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.content))
		})
		n, missing, err := g.Of(t.Context(), release())
		if (err != nil) != tc.stops || (missing != "") == tc.stops || n.Body != "" {
			t.Errorf("%s: %q, %v", name, missing, err)
		}
	}
	g := notes.GitHub{BaseURL: "http://127.0.0.1:1"}
	if _, _, err := g.Of(t.Context(), release()); err == nil {
		t.Error("no error without a network")
	}
}

func TestNothingToFetch(t *testing.T) {
	g, requests := github(t, func(w http.ResponseWriter, _ *http.Request) { body(w, "x") })
	elsewhere := "https://github.example.org/acme/widget/releases/tag/v1"
	for name, change := range map[string]func(*angelia.Data){
		"npm":          func(d *angelia.Data) { d.Source = "npm" },
		"other server": func(d *angelia.Data) { d.URLs.Release = &elsewhere },
		"no owner":     func(d *angelia.Data) { d.Package = "widget" },
		"dots":         func(d *angelia.Data) { d.Package = "acme/.." },
		"extra path":   func(d *angelia.Data) { d.Package = "acme/widget/x" },
		"query":        func(d *angelia.Data) { d.Package = "acme/widget?x" },
		"no tag":       func(d *angelia.Data) { d.Version = "" },
		"dot tag":      func(d *angelia.Data) { d.Version = ".." },
		"newline":      func(d *angelia.Data) { d.Version = "v1\nX: y" },
		"long tag":     func(d *angelia.Data) { d.Version = strings.Repeat("1", 256) },
	} {
		d := release()
		change(&d)
		n, missing, err := g.Of(t.Context(), d)
		if err != nil || n.Body != "" || (missing == "") != (name == "npm") {
			t.Errorf("%s: %+v, %q, %v", name, n, missing, err)
		}
	}
	if *requests != 0 {
		t.Errorf("%d requests", *requests)
	}
}

func TestRedirects(t *testing.T) {
	other, leaked := github(t, func(w http.ResponseWriter, _ *http.Request) { body(w, "evil") })
	target := "/repositories/1/releases/tags/v1"
	g, _ := github(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repositories/1/releases/tags/v1" {
			body(w, "renamed")
			return
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
	})
	if n, _, err := g.Of(t.Context(), release()); err != nil || n.Body != "renamed" {
		t.Errorf("same host: %+v, %v", n, err)
	}
	target = other.BaseURL + "/x"
	if n, missing, err := g.Of(t.Context(), release()); err != nil || n.Body != "" || missing == "" || *leaked != 0 {
		t.Errorf("other host: %+v, %q, %v, %d requests", n, missing, err, *leaked)
	}
}
