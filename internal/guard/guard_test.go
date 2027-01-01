package guard_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/angelia-dev/agent-example/internal/guard"
)

// repo makes a checkout with links that lead out of the target directory.
func repo(t *testing.T) (root string, dir *guard.Dir) {
	root = t.TempDir()
	outside := t.TempDir()
	write := func(path, content string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "sample", "compose.yaml"), "old")
	write(filepath.Join(root, "sample", ".env"), "SECRET=synthetic")
	write(filepath.Join(root, "sample", "big.txt"), strings.Repeat("a", guard.MaxBytes+1))
	write(filepath.Join(root, "README.md"), "readme")
	write(filepath.Join(outside, "file"), "outside")
	write(filepath.Join(root, "sample", "sub", "f"), "f")
	for name, target := range map[string]string{
		"out":     outside,
		"outfile": filepath.Join(outside, "file"),
		"up":      "../README.md",
		"inside":  "compose.yaml",
		"dangle":  filepath.Join(outside, "new"),
		"linkdir": "sub",
	} {
		if err := os.Symlink(target, filepath.Join(root, "sample", name)); err != nil {
			t.Fatal(err)
		}
	}
	// A submodule that is not cloned is an empty directory.
	if err := os.Mkdir(filepath.Join(root, "sample", "module"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := guard.Open(root, "sample/")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dir.Close() })
	return root, dir
}

func TestRefusedPaths(t *testing.T) {
	root, dir := repo(t)
	for _, path := range []string{
		"", ".", "..", "../README.md", "a/../../README.md", "/etc/passwd", "a//b", `a\b`, "a\nb",
		".env", ".git/config", "a/.hidden", ".github/workflows/ci.yml", "workflows/ci.yml", "a/Workflows/x",
		"out/file", "out/new", "linkdir/f", "linkdir/new", "module/f", "module/a/b", "outfile", "up", "inside", "dangle", "compose.yaml/x",
		strings.Repeat("n", 300), strings.Repeat("d/", 128) + "f",
	} {
		if _, err := dir.Apply([]guard.Edit{{Path: "ok.txt"}, {Path: path, Content: []byte("x")}}); !errors.Is(err, guard.ErrRejected) {
			t.Errorf("Apply(%q) = %v, want rejected", path, err)
		}
		if _, err := dir.Read(path); !errors.Is(err, guard.ErrRejected) {
			t.Errorf("Read(%q) = %v, want rejected", path, err)
		}
	}
	// A refused edit writes nothing, not even the good ones.
	if _, err := os.Stat(filepath.Join(root, "sample", "ok.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ok.txt was written: %v", err)
	}
}

func TestLimits(t *testing.T) {
	_, dir := repo(t)
	var many []guard.Edit
	for i := range guard.MaxFiles + 1 {
		many = append(many, guard.Edit{Path: fmt.Sprintf("f%d", i)})
	}
	half := make([]byte, guard.MaxBytes/2+1)
	for name, edits := range map[string][]guard.Edit{
		"too many files":     many,
		"too many bytes":     {{Path: "a", Content: half}, {Path: "b", Content: half}},
		"twice":              {{Path: "a"}, {Path: "a"}},
		"file and directory": {{Path: "a"}, {Path: "a/b"}},
	} {
		if _, err := dir.Apply(edits); !errors.Is(err, guard.ErrRejected) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if files, err := dir.Apply(many[:guard.MaxFiles]); err != nil || len(files) != guard.MaxFiles {
		t.Errorf("%d files: %v", len(files), err)
	}
	if _, err := dir.Read("big.txt"); !errors.Is(err, guard.ErrRejected) {
		t.Errorf("big file: %v", err)
	}
}

func TestApplyReadList(t *testing.T) {
	root, dir := repo(t)
	files, err := dir.Apply([]guard.Edit{
		{Path: "new/file.yaml", Content: []byte("n")},
		{Path: "compose.yaml", Content: []byte("new")},
	})
	if err != nil || !slices.Equal(files, []string{"sample/compose.yaml", "sample/new/file.yaml"}) {
		t.Fatalf("files = %v, %v", files, err)
	}
	if files, err := dir.Apply([]guard.Edit{{Path: "compose.yaml", Content: []byte("new")}}); err != nil || len(files) != 0 {
		t.Fatalf("unchanged: %v, %v", files, err)
	}
	b, err := dir.Read("compose.yaml")
	if err != nil || string(b) != "new" {
		t.Fatalf("read %q, %v", b, err)
	}
	if _, err := dir.Read("nope"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing: %v", err)
	}
	list, err := dir.List()
	if err != nil || !slices.Equal(list, []string{"big.txt", "compose.yaml", "new/file.yaml", "sub/f"}) {
		t.Fatalf("list = %v, %v", list, err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "README.md")); string(b) != "readme" {
		t.Errorf("README changed: %q", b)
	}
}

func TestBadTargetDirectory(t *testing.T) {
	root, _ := repo(t)
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"", ".", "sample/..", "..", "../x", "/tmp", ".github", "linked", "README.md", "missing"} {
		if d, err := guard.Open(root, target); err == nil {
			_ = d.Close()
			t.Errorf("Open(%q) accepted", target)
		}
	}
	if _, err := guard.Open(filepath.Join(root, "missing"), "sample"); err == nil {
		t.Error("missing checkout accepted")
	}
}
