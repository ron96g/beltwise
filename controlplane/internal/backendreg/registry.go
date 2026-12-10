// Package backendreg is the registry of data-plane backends (AGENTS.md rule 4): the run provider and the check
// executor are chosen by --runtime-backend through registered factories, never a switch in the composition root.
package backendreg

import (
	"fmt"
	"sort"
	"strings"
)

// Registry maps a backend name to a factory of T.
type Registry[T any] struct {
	factories map[string]func() (T, error)
}

// New returns an empty registry.
func New[T any]() *Registry[T] {
	return &Registry[T]{factories: map[string]func() (T, error){}}
}

// Register adds a backend under name; the factory captures its own configuration. A duplicate name is a wiring bug.
func (r *Registry[T]) Register(name string, f func() (T, error)) {
	if _, dup := r.factories[name]; dup {
		panic(fmt.Sprintf("backendreg: backend %q registered twice", name))
	}
	r.factories[name] = f
}

// Names lists the registered backends, sorted.
func (r *Registry[T]) Names() []string {
	names := make([]string, 0, len(r.factories))
	for n := range r.factories {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Build constructs the named backend; an unknown name is refused naming the registered ones.
func (r *Registry[T]) Build(name string) (T, error) {
	f, ok := r.factories[name]
	if !ok {
		var zero T
		return zero, fmt.Errorf("unknown runtime backend %q (want %s)", name, strings.Join(r.Names(), " or "))
	}
	return f()
}
