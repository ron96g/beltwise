package workspace

import (
	"context"
	"path/filepath"
	"sync"

	"github.com/ron96g/beltwise/controlplane/internal/pathseg"
)

// FakePreparer is an in-memory Preparer for tests: it records every request and returns a scripted or derived result.
type FakePreparer struct {
	// Root is the directory the derived Path lives under.
	Root string
	// Results overrides the derived result, keyed by repository name.
	Results map[string]Prepared
	// Err, when set, is returned by every Prepare.
	Err error
	// Hold, when non-nil, makes Prepare wait until it is closed or the context is done.
	Hold <-chan struct{}

	mu       sync.Mutex
	requests []Request
	removed  []string
}

// Prepare records the request and returns the scripted or derived result.
func (f *FakePreparer) Prepare(ctx context.Context, req Request) (Prepared, error) {
	if f.Hold != nil {
		select {
		case <-f.Hold:
		case <-ctx.Done():
			return Prepared{}, ctx.Err()
		}
	}
	f.mu.Lock()
	f.requests = append(f.requests, req)
	f.mu.Unlock()
	if f.Err != nil {
		return Prepared{}, f.Err
	}
	if p, ok := f.Results[req.Repository.Name]; ok {
		return p, nil
	}
	commit := firstNonEmpty(req.BaseRef, req.Repository.BaseRef, req.Repository.DefaultBranch,
		"0000000000000000000000000000000000000000")
	return Prepared{
		Path:       filepath.Join(f.Root, pathseg.Sanitize(req.Namespace), pathseg.Sanitize(req.WorkItem), pathseg.Sanitize(req.Repository.Name)),
		BaseCommit: commit,
		HeadCommit: commit,
	}, nil
}

// Remove records the path (the fake removes nothing).
func (f *FakePreparer) Remove(_ context.Context, path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, path)
	return nil
}

// Requests returns a copy of the recorded requests.
func (f *FakePreparer) Requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Request(nil), f.requests...)
}

// Removed returns a copy of the removed paths.
func (f *FakePreparer) Removed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.removed...)
}
