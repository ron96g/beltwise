// Package isolation resolves a sandbox profile's isolation class to the container runtime a pod of the kubernetes
// backend runs under (ADR-0198): a registry of classes (rule 4), the deployment's class → RuntimeClass mapping, and the
// RuntimeClasses the cluster has. A class the cluster cannot serve is refused — never downgraded — and the effective
// isolation is recorded on the run or check (ADR-0080 §11).
package isolation

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Class is one isolation class.
type Class struct {
	// Name is what a profile declares (`isolation.class`).
	Name string
	// RuntimeClass is the cluster RuntimeClass name the class maps to unless the deployment says otherwise; "" means
	// the cluster's default runtime.
	RuntimeClass string
	// Strength ranks the boundary (higher is stronger), for evidence and comparisons.
	Strength int
	// Evidence is how the class is named in evidence and status.
	Evidence string
	// NeedsWeakerAcceptance: the profile must accept weaker isolation to use the class (runc, ADR-0198 §4).
	NeedsWeakerAcceptance bool
}

// DefaultClass is the class of a profile that declares none: every workload runs under gVisor (ADR-0198 §2).
const DefaultClass = "gvisor"

// Bwrap is the class the bwrap backend records, so evidence stays comparable (ADR-0198 §5). It is not selectable on
// the kubernetes backend.
const Bwrap = "bwrap"

var (
	mu      sync.RWMutex
	classes = map[string]Class{}
)

// Register adds a class; a duplicate name is a wiring bug.
func Register(c Class) {
	mu.Lock()
	defer mu.Unlock()
	if _, dup := classes[c.Name]; dup {
		panic(fmt.Sprintf("isolation: class %q registered twice", c.Name))
	}
	classes[c.Name] = c
}

// Lookup returns a registered class.
func Lookup(name string) (Class, bool) {
	mu.RLock()
	defer mu.RUnlock()
	c, ok := classes[name]
	return c, ok
}

// Names lists the registered classes.
func Names() []string {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]string, 0, len(classes))
	for n := range classes {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func init() {
	Register(Class{Name: "runc", RuntimeClass: "", Strength: 1, Evidence: "runc (shared host kernel)", NeedsWeakerAcceptance: true})
	Register(Class{Name: "gvisor", RuntimeClass: "gvisor", Strength: 2, Evidence: "gVisor (user-space kernel)"})
	Register(Class{Name: "kata", RuntimeClass: "kata", Strength: 3, Evidence: "Kata Containers (VM)"})
}

// Effective is the isolation a pod gets: its class and the RuntimeClass it runs under ("" = the cluster's default).
type Effective struct {
	Class        string
	RuntimeClass string
	// CanaryExempt names the network-canary probes the operator exempted for this cluster (kind only, ADR-0187 §5).
	CanaryExempt []string
}

// String is the evidence form, e.g. "gvisor (RuntimeClass gvisor)".
func (e Effective) String() string {
	out := fmt.Sprintf("%s (RuntimeClass %s)", e.Class, e.RuntimeClass)
	if e.RuntimeClass == "" {
		out = e.Class + " (the cluster's default runtime)"
	}
	if len(e.CanaryExempt) > 0 {
		out += "; network canary exempt: " + strings.Join(e.CanaryExempt, ",")
	}
	return out
}

// ErrRefused marks an isolation the cluster cannot give: an infrastructure failure, never a downgrade.
var ErrRefused = errors.New("isolation refused")

// Resolver resolves a profile's isolation for this deployment.
type Resolver struct {
	// Mapping overrides a class's RuntimeClass name (--runtime-class gvisor=gvisor,kata=kata-clh).
	Mapping map[string]string
	// Available are the RuntimeClasses the cluster has (listed at startup); nil means unknown — not checked.
	Available map[string]bool
}

// Resolve gives the isolation for a profile's declared class (empty: the default) and RuntimeClass override, or a
// refusal (wrapping ErrRefused) with a readable reason.
func (r *Resolver) Resolve(class, runtimeClassOverride string, acceptWeaker bool) (Effective, error) {
	if class == "" {
		class = DefaultClass
	}
	c, ok := Lookup(class)
	if !ok || class == Bwrap {
		return Effective{}, fmt.Errorf("%w: isolation class %q is not known (want one of %s)", ErrRefused, class, strings.Join(Names(), ", "))
	}
	if c.NeedsWeakerAcceptance && !acceptWeaker {
		return Effective{}, fmt.Errorf("%w: isolation class %q shares the host kernel; the sandbox profile must set acceptWeakerIsolation: true", ErrRefused, class)
	}
	rc := c.RuntimeClass
	if m, ok := r.Mapping[class]; ok {
		rc = m
	}
	if runtimeClassOverride != "" {
		rc = runtimeClassOverride
	}
	if rc != "" && r.Available != nil && !r.Available[rc] {
		return Effective{}, fmt.Errorf("%w: isolation class %q needs RuntimeClass %q, which this cluster does not have — it is never downgraded", ErrRefused, class, rc)
	}
	return Effective{Class: class, RuntimeClass: rc}, nil
}

// Servable lists, for the log at startup, the classes this deployment can serve and the RuntimeClass each maps to.
func (r *Resolver) Servable() []string {
	var out []string
	for _, n := range Names() {
		if e, err := r.Resolve(n, "", true); err == nil {
			out = append(out, e.String())
		}
	}
	return out
}

// ParseMapping parses --runtime-class: "class=RuntimeClass" pairs separated by commas; every class must be registered.
func ParseMapping(flag string) (map[string]string, error) {
	out := map[string]string{}
	for _, pair := range strings.Split(flag, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		class, rc, ok := strings.Cut(pair, "=")
		if !ok || class == "" {
			return nil, fmt.Errorf("--runtime-class %q: want class=RuntimeClass[,class=RuntimeClass]", pair)
		}
		if _, known := Lookup(class); !known {
			return nil, fmt.Errorf("--runtime-class: isolation class %q is not known (want one of %s)", class, strings.Join(Names(), ", "))
		}
		out[class] = rc
	}
	return out, nil
}
