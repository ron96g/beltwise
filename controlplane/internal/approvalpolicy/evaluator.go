package approvalpolicy

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// EvaluatePolicy evaluates one policy against a gate (pure given the facts). The selector must match, and every rule
// must pass; an unregistered signal, unknown or error fails the rule (fail closed).
func EvaluatePolicy(ctx context.Context, p Policy, gate Gate, facts Facts, signals *Registry) Result {
	res := Result{Name: p.Name, Generation: p.Generation, Mode: p.Mode}
	if p.Mode != ModeEnforce && p.Mode != ModeDryRun {
		res.Reason = fmt.Sprintf("unknown mode %q", p.Mode)
		return res
	}
	if reason := selectorMismatch(p.Selector, gate); reason != "" {
		res.Reason = reason
		return res
	}
	if len(p.Rules) == 0 {
		res.Reason = "the policy has no rules"
		return res
	}
	for _, rule := range p.Rules {
		s, ok := signals.Get(rule.Signal)
		var r SignalResult
		if !ok {
			r = SignalResult{Name: rule.Signal, Result: Unknown, Reason: "signal is not registered"}
		} else {
			r = s.Evaluate(ctx, rule, facts)
			r.Name = rule.Signal
		}
		res.Signals = append(res.Signals, r)
		if r.Result != Pass && !r.Pending && res.Reason == "" {
			res.Reason = fmt.Sprintf("%s: %s", rule.Signal, r.Reason)
		}
	}
	if res.Reason == "" {
		for _, r := range res.Signals {
			if r.Pending {
				res.Pending = true
				res.Reason = fmt.Sprintf("%s: %s", r.Name, r.Reason)
				return res
			}
		}
	}
	// No agent output approves anything: at least one passing rule must be computed by the control plane.
	if res.Reason == "" && !anyControlPlanePass(res.Signals, signals) {
		res.Reason = "no rule computed by the control plane passed (agent-derived signals only make a policy stricter)"
	}
	res.Passed = res.Reason == ""
	return res
}

func anyControlPlanePass(results []SignalResult, signals *Registry) bool {
	for _, r := range results {
		if r.Result == Pass && signals.Authority(r.Name) == ControlPlane {
			return true
		}
	}
	return false
}

func selectorMismatch(s Selector, g Gate) string {
	in := func(list []string, v string) bool { return len(list) == 0 || slices.Contains(list, v) }
	switch {
	case !in(s.GateTypes, g.GateType):
		return fmt.Sprintf("selector does not cover gate type %s", g.GateType)
	case !in(s.Workflows, g.Workflow):
		return fmt.Sprintf("selector does not cover workflow %s", g.Workflow)
	case !in(s.Stages, g.Stage):
		return fmt.Sprintf("selector does not cover stage %s", g.Stage)
	}
	if len(s.Repositories) > 0 {
		if len(g.Repositories) == 0 {
			return "selector names repositories, the item has none"
		}
		for _, r := range g.Repositories {
			if !slices.Contains(s.Repositories, r) {
				return fmt.Sprintf("selector does not cover repository %s", r)
			}
		}
	}
	return ""
}

// Engine is the Evaluator: it resolves the gate's effective policies and evaluates them in name order; the first
// passing policy decides.
type Engine struct {
	Policies Resolver
	Signals  *Registry
	Facts    FactsSource
}

// Evaluate implements Evaluator.
func (e *Engine) Evaluate(ctx context.Context, gate Gate) Decision {
	names := slices.Clone(gate.PolicyRefs)
	sort.Strings(names)
	names = slices.Compact(names)
	facts := memoFacts(e.Facts.For(gate))
	var d Decision
	for _, n := range names {
		p, err := e.Policies.Resolve(ctx, gate.Namespace, n)
		var r Result
		if err != nil {
			r = Result{Name: n, Reason: fmt.Sprintf("policy not resolved: %v", err)}
		} else {
			r = EvaluatePolicy(ctx, p, gate, facts, e.Signals)
		}
		d.Results = append(d.Results, r)
		if r.Pending && d.Winner == nil {
			d.Pending = true
		}
		if r.Passed && d.Winner == nil && !d.Pending {
			w := r
			d.Winner = &w
		}
	}
	return d
}

// CoversEveryHumanGate reports whether a selector covers every human-decided gate type (or every gate type): such a
// policy can remove the human entirely, which is allowed but never silent (ADR-0180).
func CoversEveryHumanGate(gateTypes, humanTypes []string) bool {
	if len(gateTypes) == 0 {
		return true
	}
	for _, t := range humanTypes {
		if !slices.Contains(gateTypes, t) {
			return false
		}
	}
	return true
}

// K8sResolver resolves ApprovalPolicies from the API server (rule 22), in the Approval's namespace.
type K8sResolver struct {
	Client client.Reader
}

// Resolve implements Resolver.
func (r *K8sResolver) Resolve(ctx context.Context, ns, name string) (Policy, error) {
	var ap factoryv1.ApprovalPolicy
	if err := r.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &ap); err != nil {
		return Policy{}, fmt.Errorf("resolve approval policy %q: %w", name, err)
	}
	return FromResource(&ap), nil
}

// FromResource projects an ApprovalPolicy resource to the port value.
func FromResource(ap *factoryv1.ApprovalPolicy) Policy {
	p := Policy{Name: ap.Name, Generation: ap.Generation, Mode: string(ap.Spec.Mode), Selector: Selector{
		GateTypes: ap.Spec.Selector.GateTypes, Workflows: ap.Spec.Selector.Workflows,
		Stages: ap.Spec.Selector.Stages, Repositories: ap.Spec.Selector.Repositories,
	}}
	ptr := func(v *int32) *int {
		if v == nil {
			return nil
		}
		i := int(*v)
		return &i
	}
	for _, r := range ap.Spec.Rules {
		p.Rules = append(p.Rules, Rule{Signal: r.Signal, Allow: r.Allow, Deny: r.Deny, Require: r.Require,
			MaxLinesChanged: ptr(r.MaxLinesChanged), MaxFiles: ptr(r.MaxFiles), MaxUnits: ptr(r.MaxUnits)})
	}
	return p
}

// MemoryResolver resolves policies from a map (tests).
type MemoryResolver map[string]Policy

// Resolve implements Resolver.
func (m MemoryResolver) Resolve(_ context.Context, _, name string) (Policy, error) {
	p, ok := m[name]
	if !ok {
		return Policy{}, fmt.Errorf("unknown approval policy %q", name)
	}
	return p, nil
}
