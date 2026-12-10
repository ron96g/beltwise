package source

import (
	"context"
	"fmt"
	"slices"
)

// MemoryResolver resolves Source definitions from an in-memory map. It is used by tests.
type MemoryResolver struct {
	Sources map[string]Source
}

// Resolve returns the named source or a clear error.
func (m *MemoryResolver) Resolve(_ context.Context, name string) (Source, error) {
	src, ok := m.Sources[name]
	if !ok {
		return Source{}, fmt.Errorf("unknown source %q", name)
	}
	return src, nil
}

// Names returns the known source names, sorted.
func (m *MemoryResolver) Names(_ context.Context) ([]string, error) {
	names := make([]string, 0, len(m.Sources))
	for name := range m.Sources {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}
