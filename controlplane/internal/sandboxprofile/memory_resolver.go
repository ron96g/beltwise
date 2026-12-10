package sandboxprofile

import (
	"context"
	"fmt"
)

// MemoryResolver resolves SandboxProfile definitions from an in-memory map. It is used by tests and by the fake
// composition root (it is never wired into a real deployment).
type MemoryResolver struct {
	Profiles map[string]SandboxProfile
}

// Resolve returns the named profile or a clear error.
func (m *MemoryResolver) Resolve(_ context.Context, name string) (SandboxProfile, error) {
	sp, ok := m.Profiles[name]
	if !ok {
		return SandboxProfile{}, fmt.Errorf("unknown sandbox profile %q", name)
	}
	return sp, nil
}
