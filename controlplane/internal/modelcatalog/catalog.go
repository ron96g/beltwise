// Package modelcatalog answers, per ModelProvider, which APIs each of its models supports (ADR-0189 §1), so the
// candidate pool keeps only models the model proxy can call. Implementations are registered by name and selected by
// the provider's `spec.catalog` (rule 4); the registry and its cache are wired in the composition root (rule 3).
package modelcatalog

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/ron96g/beltwise/controlplane/internal/modelprovider"
)

// API is a model API a provider serves.
type API string

const (
	ChatCompletions API = "chat-completions"
	Responses       API = "responses"
	Messages        API = "messages"
)

// Catalog lists, for one provider, each offered model and the APIs it supports.
type Catalog interface {
	APIs(ctx context.Context, p modelprovider.ModelProvider) (map[string][]API, error)
}

// Prober checks that the provider actually serves a listed model to the factory's identity (ADR-0189 §2): a listing
// alone is not sufficient. An *Unreachable error drops the candidate; any other error keeps it (fail open).
type Prober interface {
	Probe(ctx context.Context, p modelprovider.ModelProvider, model string, api API) error
}

// Unreachable is a provider's refusal of a model, with the first line of its answer (redacted).
type Unreachable struct{ Detail string }

func (u *Unreachable) Error() string { return "model unreachable: " + u.Detail }

// ErrNoCatalog is returned for a provider that names no catalog: its models are unknown, so kept silently.
var ErrNoCatalog = errors.New("no model catalog")

// ErrUnregistered is returned for a provider naming a catalog nobody registered: a misconfiguration, surfaced as a
// catalog error (its candidates are kept).
var ErrUnregistered = errors.New("model catalog is not registered")

const (
	// DefaultTTL is how long a provider's catalog answer (or a probe verdict) is reused.
	DefaultTTL = 10 * time.Minute
	// DefaultErrorTTL is how long a failure is reused, so an outage does not cost a timeout per reconcile.
	DefaultErrorTTL = time.Minute
)

// Registry selects a Catalog (and optional Prober) by the provider's catalog name and caches each answer, with one
// call in flight per key.
type Registry struct {
	Catalogs map[string]Catalog
	// Probers are the catalogs that also probe each listed model; a catalog without one is trusted by its listing.
	Probers map[string]Prober
	// TTL and ErrorTTL are the cache lifetimes; zero means the defaults.
	TTL, ErrorTTL time.Duration
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	mu      sync.Mutex
	entries map[string]entry
	flight  singleflight.Group
}

type entry struct {
	apis map[string][]API
	err  error
	at   time.Time
}

func (r *Registry) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Registry) fresh(e entry) bool {
	ttl, errTTL := r.TTL, r.ErrorTTL
	if ttl == 0 {
		ttl = DefaultTTL
	}
	if errTTL == 0 {
		errTTL = DefaultErrorTTL
	}
	var u *Unreachable
	if e.err != nil && !errors.As(e.err, &u) {
		ttl = errTTL
	}
	return r.now().Sub(e.at) < ttl
}

// cached returns key's fresh entry or computes it once (single flight) and stores it.
func (r *Registry) cached(key string, load func() (map[string][]API, error)) (map[string][]API, error) {
	r.mu.Lock()
	if e, ok := r.entries[key]; ok && r.fresh(e) {
		r.mu.Unlock()
		return e.apis, e.err
	}
	r.mu.Unlock()
	v, err, _ := r.flight.Do(key, func() (any, error) {
		apis, err := load()
		r.mu.Lock()
		if r.entries == nil {
			r.entries = map[string]entry{}
		}
		r.entries[key] = entry{apis: apis, err: err, at: r.now()}
		r.mu.Unlock()
		return apis, err
	})
	apis, _ := v.(map[string][]API)
	return apis, err
}

// cacheKey covers what an answer depends on, so an edited provider is asked again.
func cacheKey(p modelprovider.ModelProvider) string {
	return p.Name + "|" + p.Catalog + "|" + p.BaseURL + "|" + p.SecretRef.String()
}

// APIs implements Catalog through the provider's registered catalog.
func (r *Registry) APIs(ctx context.Context, p modelprovider.ModelProvider) (map[string][]API, error) {
	if p.Catalog == "" {
		return nil, ErrNoCatalog
	}
	cat, ok := r.Catalogs[p.Catalog]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnregistered, p.Catalog)
	}
	return r.cached("apis|"+cacheKey(p), func() (map[string][]API, error) { return cat.APIs(ctx, p) })
}

// Probe implements Prober through the provider's registered prober; no prober means reachable.
func (r *Registry) Probe(ctx context.Context, p modelprovider.ModelProvider, model string, api API) error {
	pr, ok := r.Probers[p.Catalog]
	if p.Catalog == "" || !ok {
		return nil
	}
	_, err := r.cached("probe|"+cacheKey(p)+"|"+model+"|"+string(api), func() (map[string][]API, error) { return nil, pr.Probe(ctx, p, model, api) })
	return err
}
