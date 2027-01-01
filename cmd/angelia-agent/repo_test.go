package main

import (
	"os"
	"strings"
	"testing"
)

const root = "../../"

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(root + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCodeowners(t *testing.T) {
	owned := map[string]bool{}
	for _, line := range strings.Split(read(t, ".github/CODEOWNERS"), "\n") {
		if path, ok := strings.CutPrefix(line, "/"); ok {
			path = strings.Fields(path)[0]
			owned[path] = true
			if _, err := os.Stat(root + path); err != nil {
				t.Errorf("/%s does not exist", path)
			}
		}
	}
	for _, path := range []string{"Makefile", "scripts/", "e2e/", "go.mod", "go.sum", ".github/"} {
		if !owned[path] {
			t.Errorf("/%s has no owner", path)
		}
	}
}

// The cache of the e2e download is keyed on the file that pins the release.
func TestCICachesTheRelease(t *testing.T) {
	const pinned = "e2e/release_test.go"
	if !strings.Contains(read(t, pinned), "checksums") {
		t.Errorf("%s has no checksums", pinned)
	}
	ci := read(t, ".github/workflows/ci.yml")
	for _, want := range []string{"actions/cache@55cc8345863c7cc4c66a329aec7e433d2d1c52a9", "~/.cache/angelia-agent-e2e", "hashFiles('" + pinned + "')"} {
		if !strings.Contains(ci, want) {
			t.Errorf("ci.yml lacks %s", want)
		}
	}
}
