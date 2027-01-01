package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/angelia-dev/agent-example/internal/testutil"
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
	for _, path := range []string{"internal/claude/", "internal/notes/", "Makefile", "scripts/", "e2e/", "go.mod", "go.sum", ".github/"} {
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

// No fixture, recorded or not, contains a string shaped like a secret.
func TestFixturesHoldNoSecret(t *testing.T) {
	transcripts := 0
	err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || !strings.Contains(filepath.ToSlash(path), "/testdata/") {
			return err
		}
		if strings.Contains(filepath.ToSlash(path), "/transcripts/") {
			transcripts++
		}
		b, err := os.ReadFile(path)
		if err == nil && testutil.SecretShaped(b) {
			t.Errorf("%s contains a string shaped like a secret", path)
		}
		return err
	})
	if err != nil || transcripts == 0 {
		t.Fatalf("%d transcripts, %v", transcripts, err)
	}
	// The samples are in two parts, so that no scanner reports this file.
	for _, sample := range [][2]string{
		{"sk-ant-", "api03-synthetic"},
		{"ghs_", "syntheticsynthetic"},
		{"github_pat_", "synthetic_synthetic"},
		{"ang_", "syntheticsynthetic"},
		{"AKIA", "SYNTHETICSYNTHET"},
		{"-----BEGIN RSA ", "PRIVATE KEY-----"},
		{"Authorization: Bearer ", "syntheticsynthetic"},
	} {
		if !testutil.SecretShaped([]byte(sample[0] + sample[1])) {
			t.Errorf("%s... is not seen as a secret", sample[0])
		}
	}
}
