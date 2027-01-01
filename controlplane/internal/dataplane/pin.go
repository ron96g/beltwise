// Package dataplane pins the data-plane entrypoint a local factory runs (ADR-0178 §5): the factory copies the data
// plane into its data root at startup and resolves the bwrap runner from that copy, so editing the working tree never
// changes the code a run executes. A cluster already runs the pinned image.
package dataplane

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Pin copies the directory holding runnerPath into <root>/dataplane and returns the runner's path inside the copy.
// The copy replaces any earlier one at startup; the source is never modified. An empty runnerPath stays empty (the
// fake backend needs no runner). A source directory that is already the destination is returned unchanged.
func Pin(runnerPath, root string) (string, error) {
	if strings.TrimSpace(runnerPath) == "" {
		return "", nil
	}
	absRunner, err := filepath.Abs(runnerPath)
	if err != nil {
		return "", err
	}
	src := filepath.Dir(absRunner)
	base := filepath.Base(absRunner)
	dest := filepath.Join(root, "dataplane")
	absDest, err := filepath.Abs(dest)
	if err != nil {
		return "", err
	}
	if src == absDest {
		return filepath.Join(dest, base), nil
	}
	// Refuse any nesting that would delete or copy into the source tree.
	if isWithin(dest, src) || isWithin(src, dest) {
		return "", fmt.Errorf("the data root %s and the data-plane source %s overlap; choose another --data-root", root, src)
	}
	// Copy into a fresh temp directory beside dest, then swap, so a failed copy never deletes the previous pinned copy
	// and a nested source can never be removed.
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".dataplane-pin-*")
	if err != nil {
		return "", fmt.Errorf("create the pinned data plane staging directory: %w", err)
	}
	if err := copyDir(src, tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return "", fmt.Errorf("pin the data plane from %s to %s: %w", src, dest, err)
	}
	if err := os.RemoveAll(dest); err != nil {
		_ = os.RemoveAll(tmp)
		return "", fmt.Errorf("replace the pinned data plane %s: %w", dest, err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.RemoveAll(tmp)
		return "", fmt.Errorf("install the pinned data plane %s: %w", dest, err)
	}
	return filepath.Join(dest, base), nil
}

// isWithin reports whether path is equal to or strictly inside base (both cleaned).
func isWithin(path, base string) bool {
	p, err1 := filepath.Abs(path)
	b, err2 := filepath.Abs(base)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(b, p)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// copyDir copies src's contents into dst (which exists), preserving permissions and symlinks. A `.git` directory is
// skipped; the data plane's own build/tests are copied too so the pinned copy is self-contained.
func copyDir(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == ".git" {
			continue
		}
		from := filepath.Join(src, entry.Name())
		to := filepath.Join(dst, entry.Name())
		info, err := os.Lstat(from)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(from)
			if err != nil {
				return err
			}
			if err := os.Symlink(target, to); err != nil {
				return err
			}
		case info.IsDir():
			if err := os.MkdirAll(to, info.Mode().Perm()|0o700); err != nil {
				return err
			}
			if err := copyDir(from, to); err != nil {
				return err
			}
		default:
			if err := copyFile(from, to, info.Mode().Perm()); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
