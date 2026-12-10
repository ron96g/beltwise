// Package sandboxprofile resolves a SandboxProfile definition to the sandbox it describes (ADR-0116 §1/§3).
//
// A SandboxProfile is a definition CRD resolved from the API server (AGENTS.md rule 22). The session resolves the
// profile named by a repository's `sandboxRef` and carries the resolved profile in the run job, so the data plane
// applies a resource rather than re-reading config. The concrete adapter (K8sResolver) is wired only in the
// composition root (AGENTS.md rule 3).
package sandboxprofile

import "context"

// SandboxProfile is a resolved SandboxProfile definition: where agents may run commands and write code.
type SandboxProfile struct {
	// Name is the definition's metadata.name.
	Name string
	// Image is the container image the sandbox runs.
	Image string
	// Resources bounds the sandbox's CPU, memory, processes and time.
	Resources Resources
	// Network is what the sandbox may reach.
	Network Network
	// Filesystem is how the sandbox's filesystem is laid out.
	Filesystem Filesystem
	// User is the sandbox's user.
	User string
	// Isolation is the profile's isolation class (ADR-0198); zero means the default (gvisor).
	Isolation Isolation
	// Env are plain values set for every command (never secrets; ADR-0033).
	Env map[string]string
	// Tools are the binaries the profile promises the sandbox provides (ADR-0088).
	Tools []Tool
	// AcceptWeakerIsolation records that the reviewed profile accepts a runtime that cannot provide its isolation.
	AcceptWeakerIsolation bool
	// Caches are the profile's persistent, writable caches (ADR-0151).
	Caches []Cache
}

// Cache is one persistent cache: its directory name and the env var set to its path in the sandbox.
type Cache struct {
	Name string
	Env  string
	// RunAccess is readOnly (default) or scratch: how an agent run sees the cache (ADR-0205).
	RunAccess string
}

// Resources bounds a sandbox's resources.
type Resources struct {
	CPU     string
	Memory  string
	Pids    int
	Timeout string
}

// Network is what a sandbox may reach.
type Network struct {
	Mode  string
	Allow []string
}

// Filesystem is how a sandbox's filesystem is laid out.
type Filesystem struct {
	Workspace    string
	RootReadOnly bool
	Tmpfs        []string
}

// Tool is one binary a profile promises the sandbox provides (ADR-0088).
type Tool struct {
	Name     string
	Provides string
	ViaType  string
	// With is the provisioner-specific payload, kept verbatim (its shape depends on ViaType).
	With []byte
}

// Resolver resolves a SandboxProfile definition by name. Implementations: K8sResolver (from the API server, the
// definition CRD), and a memory resolver in tests.
type Resolver interface {
	Resolve(ctx context.Context, name string) (SandboxProfile, error)
}

// Isolation is a profile's declared isolation class and optional RuntimeClass override (ADR-0198 §1).
type Isolation struct {
	Class            string
	RuntimeClassName string
}
