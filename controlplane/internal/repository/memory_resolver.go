package repository

import (
	"context"
	"fmt"
)

// MemoryResolver resolves Repository definitions from an in-memory map. It is used by tests and by the fake
// composition root (it is never wired into a real deployment).
type MemoryResolver struct {
	Repos map[string]Repository
}

// Resolve returns the named repository or a clear error.
func (m *MemoryResolver) Resolve(_ context.Context, name string) (Repository, error) {
	repo, ok := m.Repos[name]
	if !ok {
		return Repository{}, fmt.Errorf("unknown repository %q", name)
	}
	return repo, nil
}
