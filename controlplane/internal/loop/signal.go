// Package loop is the one generic redo mechanism of a workflow (ADR-0156): a stage's loop fires on a signal resolved
// through a registry, redoes its block (or goes to a stage), and counts attempts in one place.
package loop

import (
	"fmt"
	"sort"
	"sync"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// Signal is one registered kind of loop condition (rule 4).
type Signal interface {
	// Kind is the `when` key (outcome, check).
	Kind() string
	// Value returns the configured value of this kind from a `when`, and whether it is set.
	Value(w *factoryv1.LoopWhenSpec) (string, bool)
	// Validate checks a configured value.
	Validate(value string) error
}

var (
	mu      sync.RWMutex
	signals = map[string]Signal{}
)

// Register adds a signal kind.
func Register(s Signal) {
	mu.Lock()
	defer mu.Unlock()
	signals[s.Kind()] = s
}

func init() {
	Register(outcome{})
	Register(check{})
}

type outcome struct{}

func (outcome) Kind() string { return "outcome" }
func (outcome) Value(w *factoryv1.LoopWhenSpec) (string, bool) {
	return w.Outcome, w.Outcome != ""
}
func (outcome) Validate(string) error { return nil }

type check struct{}

func (check) Kind() string                                   { return "check" }
func (check) Value(w *factoryv1.LoopWhenSpec) (string, bool) { return w.Check, w.Check != "" }
func (check) Validate(v string) error {
	if v != "failed" {
		return fmt.Errorf("check signal %q is not supported (failed)", v)
	}
	return nil
}

// Of resolves a loop's signal: its kind and value; an error when none or several are set or the value is invalid.
func Of(w *factoryv1.LoopWhenSpec) (kind, value string, err error) {
	if w == nil {
		return "", "", fmt.Errorf("a loop needs a when signal")
	}
	mu.RLock()
	defer mu.RUnlock()
	kinds := make([]string, 0, len(signals))
	for k := range signals {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		if v, ok := signals[k].Value(w); ok {
			if kind != "" {
				return "", "", fmt.Errorf("a loop fires on exactly one signal (%s and %s are set)", kind, k)
			}
			if err := signals[k].Validate(v); err != nil {
				return "", "", err
			}
			kind, value = k, v
		}
	}
	if kind == "" {
		return "", "", fmt.Errorf("a loop needs a when signal (one of: %v)", kinds)
	}
	return kind, value, nil
}

// Fires reports whether a stage's loop fires on a signal of kind with value.
func Fires(lp *factoryv1.StageLoopSpec, kind, value string) bool {
	if lp == nil {
		return false
	}
	k, v, err := Of(lp.When)
	return err == nil && k == kind && v == value
}

// Describe is the signal as text (for messages), e.g. "outcome changes-requested", "check failed".
func Describe(lp *factoryv1.StageLoopSpec) string {
	k, v, err := Of(lp.When)
	if err != nil {
		return "an invalid signal"
	}
	return k + " " + v
}
