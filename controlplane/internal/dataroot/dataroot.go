// Package dataroot derives the factory's on-disk state paths from one data root (ADR-0174). Only the composition
// root uses it; core packages receive the resolved paths.
package dataroot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// DefaultRoot is the in-cluster data root: the factory-data volume's mount.
const DefaultRoot = "/var/lib/factory"

// Overrides are the per-path flags; an empty field takes its default under the root.
type Overrides struct {
	Mirrors, Workspaces, Sessions, Cache, TranscriptDB, Socket string
}

// Paths is the resolved layout.
type Paths struct {
	Root, Mirrors, Workspaces, Sessions, Cache, TranscriptDB, Socket string
}

// Resolve derives every state path from root, letting a non-empty override win.
func Resolve(root string, o Overrides) Paths {
	if root == "" {
		root = DefaultRoot
	}
	pick := func(override, name string) string {
		if override != "" {
			return override
		}
		return filepath.Join(root, name)
	}
	return Paths{
		Root:         root,
		Mirrors:      pick(o.Mirrors, "mirrors"),
		Workspaces:   pick(o.Workspaces, "workspaces"),
		Sessions:     pick(o.Sessions, "sessions"),
		Cache:        pick(o.Cache, "cache"),
		TranscriptDB: pick(o.TranscriptDB, "transcripts.db"),
		Socket:       pick(o.Socket, "factory-services.sock"),
	}
}

// MaxSocketPath is the longest usable unix socket path: sun_path is 108 bytes including the terminating NUL.
const MaxSocketPath = 107

// WithServicesSocket keeps the services socket only when it is used: set explicitly, or needed by the data-plane
// backend (bwrap). Otherwise Socket is empty and nothing is opened (the fake backend and the cluster cannot reach it).
// A kept path longer than the unix limit is a startup error naming the path.
func (p Paths) WithServicesSocket(explicit, needed bool) (Paths, error) {
	if !explicit && !needed {
		p.Socket = ""
		return p, nil
	}
	if len(p.Socket) > MaxSocketPath {
		return p, fmt.Errorf("services socket path %s is %d bytes, over the unix socket limit of %d (108 with the terminator): "+
			"use a shorter --data-root or set --services-socket", p.Socket, len(p.Socket), MaxSocketPath)
	}
	return p, nil
}

// Dirs are the directories Ensure creates: the root, the state directories, and the parents of the files.
func (p Paths) Dirs() []string {
	dirs := []string{p.Root, p.Mirrors, p.Workspaces, p.Sessions, p.Cache, filepath.Dir(p.TranscriptDB)}
	if p.Socket != "" {
		dirs = append(dirs, filepath.Dir(p.Socket))
	}
	return dirs
}

// Ensure creates every directory (0700) and proves it writable, so a broken state location stops startup instead of
// surfacing later as a blocked item. The error names the path.
func Ensure(p Paths) error {
	var errs []error
	seen := map[string]bool{}
	for _, dir := range p.Dirs() {
		if seen[dir] {
			continue
		}
		seen[dir] = true
		if err := os.MkdirAll(dir, 0o700); err != nil {
			errs = append(errs, fmt.Errorf("factory data directory %s cannot be created: %w", dir, err))
			continue
		}
		f, err := os.CreateTemp(dir, ".write-check-*")
		if err != nil {
			errs = append(errs, fmt.Errorf("factory data directory %s is not writable: %w", dir, err))
			continue
		}
		name := f.Name()
		_ = f.Close()
		_ = os.Remove(name)
	}
	return errors.Join(errs...)
}
