// Package guard confines the model's file reads and edits to the target
// directory.
package guard

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
)

// Limits for one event.
const (
	MaxFiles = 20
	MaxBytes = 200 << 10
	MaxPath  = 255
)

// ErrRejected marks a path or an edit that breaks a rule.
var ErrRejected = errors.New("rejected by the path guard")

// Edit is the full new content of one file, relative to the target directory.
type Edit struct {
	Path    string
	Content []byte
}

// Dir is the target directory inside a checkout.
type Dir struct {
	root   *os.Root // the checkout; os.Root never follows a link out of it
	target string
}

// Open opens the target directory of the checkout at repo. Close it when done.
func Open(repo, target string) (*Dir, error) {
	// checkPath also refuses ".", the whole repository.
	target = path.Clean(target)
	if err := checkPath(target); err != nil {
		return nil, fmt.Errorf("target directory: %w", err)
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return nil, err
	}
	d := &Dir{root: root, target: target}
	info, err := d.lstat(target)
	if err == nil && !info.IsDir() {
		err = errors.New("not a directory")
	}
	if err != nil {
		_ = root.Close()
		return nil, fmt.Errorf("target directory %s: %w", target, err)
	}
	return d, nil
}

// Close releases the directory.
func (d *Dir) Close() error { return d.root.Close() }

// checkPath refuses absolute paths, "..", dotfiles, dot directories and
// workflow directories.
func checkPath(p string) error {
	if !fs.ValidPath(p) || p == "." || len(p) > MaxPath || strings.ContainsAny(p, "\\\x00\n\r") {
		return fmt.Errorf("%w: %q is not a plain relative path", ErrRejected, p)
	}
	for _, part := range strings.Split(p, "/") {
		if strings.HasPrefix(part, ".") || strings.EqualFold(part, "workflows") {
			return fmt.Errorf("%w: %q is a dotfile or a workflow", ErrRejected, p)
		}
	}
	return nil
}

// lstat stats p (relative to the checkout) and refuses a symbolic link in any
// of its parts.
func (d *Dir) lstat(p string) (fs.FileInfo, error) {
	parts := strings.Split(p, "/")
	var info fs.FileInfo
	for i := range parts {
		var err error
		if info, err = d.root.Lstat(path.Join(parts[:i+1]...)); err != nil {
			return nil, err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: %q goes through a symbolic link", ErrRejected, p)
		}
	}
	return info, nil
}

// inGitlink reports whether a directory above p is a submodule. The checkout
// is fresh, where only a submodule that is not cloned is an empty directory.
func (d *Dir) inGitlink(p string) bool {
	for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
		if entries, err := fs.ReadDir(d.root.FS(), dir); err == nil && len(entries) == 0 {
			return true
		}
	}
	return false
}

// resolve checks a path of the model and returns it relative to the checkout.
// info is nil when the file does not exist yet.
func (d *Dir) resolve(p string) (full string, info fs.FileInfo, err error) {
	if err := checkPath(p); err != nil {
		return "", nil, err
	}
	full = path.Join(d.target, p)
	if d.inGitlink(full) {
		return "", nil, fmt.Errorf("%w: %q is in a submodule", ErrRejected, p)
	}
	info, err = d.lstat(full)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return full, nil, nil
	case errors.Is(err, ErrRejected):
		return "", nil, err
	case err != nil: // for example a file used as a directory
		return "", nil, fmt.Errorf("%w: %w", ErrRejected, err)
	case !info.Mode().IsRegular():
		return "", nil, fmt.Errorf("%w: %q is not a regular file", ErrRejected, p)
	}
	return full, info, nil
}

// List returns the regular files the model may read, sorted.
func (d *Dir) List() ([]string, error) {
	sub, err := fs.Sub(d.root.FS(), d.target)
	if err != nil {
		return nil, err
	}
	var files []string
	err = fs.WalkDir(sub, ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil || p == "." {
			return err
		}
		if checkPath(p) != nil {
			if e.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if e.Type().IsRegular() {
			files = append(files, p)
		}
		return nil
	})
	return files, err
}

// Read returns the content of one file of at most MaxBytes.
func (d *Dir) Read(p string) ([]byte, error) {
	full, info, err := d.resolve(p)
	if err != nil {
		return nil, err
	}
	if info == nil {
		return nil, fmt.Errorf("%s: %w", p, fs.ErrNotExist)
	}
	if info.Size() > MaxBytes {
		return nil, fmt.Errorf("%w: %q is larger than %d bytes", ErrRejected, p, MaxBytes)
	}
	return d.root.ReadFile(full)
}

// Check says whether a file at p could be edited. Apply checks again.
func (d *Dir) Check(p string) error {
	_, _, err := d.resolve(p)
	return err
}

// Apply checks every edit and then writes those that change a file. When one
// edit is refused, nothing is written. It returns the changed files, relative
// to the checkout and sorted.
func (d *Dir) Apply(edits []Edit) ([]string, error) {
	if len(edits) > MaxFiles {
		return nil, fmt.Errorf("%w: %d files, at most %d", ErrRejected, len(edits), MaxFiles)
	}
	total := 0
	writes := map[string]Edit{}
	var paths []string
	for _, e := range edits {
		total += len(e.Content)
		full, info, err := d.resolve(e.Path)
		if err != nil {
			return nil, err
		}
		if _, ok := writes[full]; ok {
			return nil, fmt.Errorf("%w: %q is edited twice", ErrRejected, e.Path)
		}
		writes[full] = e
		if info != nil {
			old, err := d.root.ReadFile(full)
			if err != nil {
				return nil, err
			}
			if bytes.Equal(old, e.Content) {
				continue
			}
		}
		paths = append(paths, full)
	}
	if total > MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes, at most %d", ErrRejected, total, MaxBytes)
	}
	// A new file cannot also be a directory of another new file.
	for full := range writes {
		for dir := path.Dir(full); dir != "."; dir = path.Dir(dir) {
			if _, ok := writes[dir]; ok {
				return nil, fmt.Errorf("%w: %q is both a file and a directory", ErrRejected, dir)
			}
		}
	}
	slices.Sort(paths)
	for _, full := range paths {
		if err := d.root.MkdirAll(path.Dir(full), 0o755); err != nil {
			return nil, err
		}
		// An existing file keeps its mode.
		if err := d.root.WriteFile(full, writes[full].Content, 0o644); err != nil {
			return nil, err
		}
	}
	return paths, nil
}
