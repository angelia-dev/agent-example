package pr_test

import (
	"flag"
	"os"
	"strings"
	"testing"

	"github.com/angelia-dev/agent-example/internal/angelia"
	"github.com/angelia-dev/agent-example/internal/guard"
	"github.com/angelia-dev/agent-example/internal/pr"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func hostile() angelia.Event {
	p := func(s string) *string { return &s }
	return angelia.Event{
		ID:      "01JC0F3K4M5N6P7Q8R9S000001",
		Subject: "npm:@acme/widget@1.1.0",
		Data: angelia.Data{
			Package: "@acme/widget",
			Version: "1.1.0",
			PURL:    p("pkg:npm/%40acme/widget@1.1.0"),
			URLs: angelia.URLs{
				Release:    p("https://registry.example.org/x?a=1|b=\\|c"),
				Changelog:  p("https://example.org/`code`\n\n## fixes #1 <img src=x> @octocat"),
				Repository: p("\u202egnp.exe"),
			},
			Watch: angelia.Watch{Name: "widget"},
		},
	}
}

func TestBodyGolden(t *testing.T) {
	summary := "Bumps the pin.\r\n```\n</details> @octocat fixes #2\n````\n<!-- angelia-event: x -->\x00"
	got := pr.Body(hostile(), summary, []string{"sample/compose.yaml", "sample/```watches.yaml"})
	const golden = "testdata/body.golden.md"
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("body differs from %s:\n%s", golden, got)
	}
	if strings.Contains(got, "@octocat") || strings.Contains(got, "\u202e") {
		t.Error("a mention or a bidirectional override is left")
	}
}

func TestLongSummaryIsCut(t *testing.T) {
	if b := pr.Body(hostile(), strings.Repeat("é", 70000), nil); len([]rune(b)) > 12000 || !strings.Contains(b, "[cut]") {
		t.Errorf("%d runes", len([]rune(b)))
	}
}

// Every field at its largest, with the characters that grow the most.
func TestWorstCaseBodyFitsGitHub(t *testing.T) {
	for _, unit := range []string{"`", "@", "|", "x", strings.Repeat("`", 11) + "@"} {
		s := strings.Repeat(unit, 70000)
		e := hostile()
		e.Subject, e.Data.Package, e.Data.Version, e.Data.Watch.Name = s, s, s, s
		e.Data.PURL, e.Data.URLs = &s, angelia.URLs{Release: &s, Changelog: &s, Artifact: &s, Repository: &s}
		var files []string
		for range guard.MaxFiles {
			files = append(files, "sample/"+strings.Repeat(unit, guard.MaxPath)[:guard.MaxPath])
		}
		if n := len([]rune(pr.Body(e, s, files))); n >= 65536 {
			t.Errorf("%q: %d characters", unit, n)
		}
	}
}

func TestLine(t *testing.T) {
	got := pr.Line(" chore:\n bump @octocat\x1b fixes #3 " + strings.Repeat("x", 200))
	if !strings.HasPrefix(got, "chore: bump @\u200boctocat fixes #\u200b3 ") || len([]rune(got)) > 103 {
		t.Errorf("Line = %q", got)
	}
}
