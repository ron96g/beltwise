// Package watch is the port of the `watch` gate behaviour (ADR-0161): a gate that waits on an external state. The engine
// resolves the gate type's Watcher here and routes on the outcome it observes; it never knows what is watched (rule 4).
package watch

import (
	"context"
	"fmt"
	"sync"
	"time"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// Observation is what a Watcher saw. An empty Outcome means "keep waiting"; Message says what the item waits for.
// RequeueAfter, when set, asks for the next observation sooner than the engine's watch interval (a settle window
// ending, ADR-0164); the engine never sleeps.
type Observation struct {
	Outcome      string
	Message      string
	RequeueAfter time.Duration
}

// Watcher observes the external state a watch gate waits on. It may record what it observed on the item's status (the
// engine persists it with the routing decision, in one status write, so an observation is never acted on twice).
type Watcher interface {
	// gate is the watch gate's declaration (its routes and settle window).
	Observe(ctx context.Context, item *factoryv1.WorkItem, gate *factoryv1.GateSpec) (Observation, error)
}

// Registry maps a gate type to its Watcher.
type Registry struct {
	mu     sync.RWMutex
	byType map[string]Watcher
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{byType: map[string]Watcher{}} }

// Register adds a gate type's watcher; it panics on an empty type, a nil watcher or a duplicate.
func (r *Registry) Register(gateType string, w Watcher) {
	if gateType == "" || w == nil {
		panic("watch: Register needs a gate type and a watcher")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byType[gateType]; ok {
		panic(fmt.Sprintf("watch: duplicate watcher for gate type %q", gateType))
	}
	r.byType[gateType] = w
}

// Get returns the watcher of a gate type.
func (r *Registry) Get(gateType string) (Watcher, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	w, ok := r.byType[gateType]
	return w, ok
}
