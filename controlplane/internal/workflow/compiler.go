// Package workflow compiles a Workflow definition into the ordered stages an item passes through and resolves where a
// gate sends an item (ADR-0099).
package workflow

import (
	"fmt"
	"github.com/ron96g/beltwise/controlplane/internal/loop"
	"strings"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/fanout"
	"github.com/ron96g/beltwise/controlplane/internal/gate"
	"github.com/ron96g/beltwise/controlplane/internal/publish"
)

// Step is one compiled step within a stage (ADR-0117 §3).
type Step struct {
	Name      string
	AgentRef  *factoryv1.LocalRef
	SkillRefs []factoryv1.LocalRef
	// ModelTier is the tier the step requests, overriding the agent's tier (rule 17); empty when none is declared.
	ModelTier string
	Inputs    []string
	Outputs   []string
	Outcomes  []string
	// MaxSteps is the step's model-step budget (ADR-0118 §2), overriding the agent's; 0 when none is declared.
	MaxSteps int32
	// DifferFrom names the stages (or stage/step) whose runs' model families the step's runs avoid (ADR-0181 §2).
	DifferFrom []string
	// Spread assigns a fan-out step's branches round-robin over the model families (ADR-0188 §1).
	Spread bool
	// EachFamily runs every branch of a fan-out step once per model family of the step's tier (ADR-0207).
	EachFamily bool
	// FanOut, when set, runs the step as parallel branches instead of AgentRef (ADR-0170).
	FanOut *factoryv1.FanOutSpec
	// InputsFrom select every branch output of an earlier fan-out step of the stage (ADR-0170 §1).
	InputsFrom []factoryv1.StepInputSpec
}

// Stage is one compiled stage.
type Stage struct {
	Name     string
	AgentRef *factoryv1.LocalRef
	// Steps are the stage's ordered steps (ADR-0117 §3); empty for a single-agent stage.
	Steps []Step
	// Inputs are the ArtifactType names the stage consumes (ADR-0118 §4).
	Inputs []string
	// Outputs are the ArtifactType names the stage's run must produce (ADR-0113 §5).
	Outputs []string
	Gate    *factoryv1.GateSpec
	// GateBehaviour is the behaviour of the stage's gate, resolved at compile time from the gate registry (rule 4); the
	// zero value means the stage declares no gate. The engine dispatches on this, never on Gate.Type.
	GateBehaviour gate.Behaviour
	// Publish is the stage's publish effect (ADR-0117 §5); nil when the stage declares none.
	Publish *factoryv1.PublishSpec
	// Loop bounds a stage's loop (ADR-0117 §4); nil when the stage declares none.
	Loop *factoryv1.StageLoopSpec
	// Requires is the stage's input precondition (ADR-0196 §7); nil when none.
	Requires *factoryv1.StageRequirement
}

// Compiled is a workflow flattened into an ordered stage list.
type Compiled struct {
	Stages []Stage
	index  map[string]int
	// UnitStage is the stage that implements the plan's Units one at a time, or "" when the workflow declares none
	// (ADR-0114 §2).
	UnitStage string
	// UnitManifest is the ArtifactType name of the Units manifest (default "units-of-work").
	UnitManifest string
	// UnitResult is the ArtifactType name of a Unit attempt's result (default "unit-result").
	UnitResult string
	// MaxInfraRetries bounds how often an infrastructure stop retries the same attempt (ADR-0178; default 2).
	MaxInfraRetries int
	// RecoveryBudget bounds the item's automatic retries plus agent attempts (ADR-0178; default 10).
	RecoveryBudget int
}

// Recovery defaults (ADR-0178).
const (
	DefaultMaxInfraRetries = 2
	DefaultRecoveryBudget  = 10
)

// Compile flattens a workflow's phases into stages and rejects malformed definitions, resolving each gate's type and
// each publish effect's type through the built-in registries (rule 4).
func Compile(w *factoryv1.Workflow) (*Compiled, error) {
	return CompileWith(w, gate.Default(), publish.Default())
}

// CompileWith is Compile with explicit gate and publish registries: the composition root wires them, and a test uses
// them to prove a new gate or effect type needs no core edit. A gate type (or a publish-effect type) with no
// registered implementation is rejected here, so an unknown type never reaches the engine.
//
// A fan-out step's branch source must be registered too (ADR-0170 §1); sources defaults to the built-in registry.
func CompileWith(w *factoryv1.Workflow, gates *gate.Registry, publishes *publish.Registry, sources ...*fanout.Registry) (*Compiled, error) {
	branchSources := fanout.Default()
	if len(sources) > 0 && sources[0] != nil {
		branchSources = sources[0]
	}
	if gates == nil {
		gates = gate.Default()
	}
	if publishes == nil {
		publishes = publish.Default()
	}
	c := &Compiled{index: map[string]int{}, MaxInfraRetries: DefaultMaxInfraRetries, RecoveryBudget: DefaultRecoveryBudget}
	if rec := w.Spec.Recovery; rec != nil {
		if rec.MaxInfraRetries != nil {
			if *rec.MaxInfraRetries < 0 || *rec.MaxInfraRetries > 20 {
				return nil, fmt.Errorf("workflow %q: recovery.maxInfraRetries %d is out of range (0..20)", w.Name, *rec.MaxInfraRetries)
			}
			c.MaxInfraRetries = int(*rec.MaxInfraRetries)
		}
		if rec.Budget != nil {
			if *rec.Budget < 1 || *rec.Budget > 100 {
				return nil, fmt.Errorf("workflow %q: recovery.budget %d is out of range (1..100)", w.Name, *rec.Budget)
			}
			c.RecoveryBudget = int(*rec.Budget)
		}
	}
	for _, phase := range w.Spec.Phases {
		for _, stage := range phase.Stages {
			if stage.Name == "" {
				return nil, fmt.Errorf("workflow %q: a stage has no name", w.Name)
			}
			if _, dup := c.index[stage.Name]; dup {
				return nil, fmt.Errorf("workflow %q: duplicate stage %q", w.Name, stage.Name)
			}
			c.index[stage.Name] = len(c.Stages)
			// A stage is either single-agent (agentRef) or multi-step (steps), never both: the two would disagree on
			// what the stage runs, and the agentRef would be silently ignored. Reject it loudly rather than mis-handle it.
			if stage.AgentRef != nil && len(stage.Steps) > 0 {
				return nil, fmt.Errorf("workflow %q: stage %q declares both agentRef and steps; a stage is either single-agent or multi-step", w.Name, stage.Name)
			}
			compiled := Stage{Name: stage.Name, AgentRef: stage.AgentRef, Inputs: stage.Inputs, Outputs: stage.Outputs, Gate: stage.Gate, Publish: stage.Publish, Loop: stage.Loop, Requires: stage.Requires}
			if stage.Gate != nil {
				behaviour, ok := gates.Behaviour(stage.Gate.Type)
				if !ok {
					return nil, fmt.Errorf("workflow %q: stage %q has gate type %q, which has no registered evaluator", w.Name, stage.Name, stage.Gate.Type)
				}
				compiled.GateBehaviour = behaviour
				if len(stage.Gate.PolicyRefs) > 0 && behaviour != gate.Approval {
					return nil, fmt.Errorf("workflow %q: stage %q sets policyRefs on gate type %q; only a human-decided gate may reference approval policies", w.Name, stage.Name, stage.Gate.Type)
				}
				if stage.Gate.SettleSeconds != nil && behaviour != gate.Watch {
					return nil, fmt.Errorf("workflow %q: stage %q sets settleSeconds on gate type %q; only a watch gate settles", w.Name, stage.Name, stage.Gate.Type)
				}
			}
			// A publish effect's type must be registered, exactly like a gate type (ADR-0129 §1): a workflow never
			// reaches the engine with an effect nothing can deliver.
			if stage.Publish != nil {
				for _, eff := range stage.Publish.Effects {
					if eff.Type == "" {
						return nil, fmt.Errorf("workflow %q: stage %q has a publish effect with no type", w.Name, stage.Name)
					}
					if _, ok := publishes.Get(eff.Type); !ok {
						return nil, fmt.Errorf("workflow %q: stage %q has publish effect type %q, which has no registered implementation", w.Name, stage.Name, eff.Type)
					}
				}
			}
			steps := map[string]bool{}
			fanOuts := map[string]string{} // earlier fan-out step → its output type
			for _, step := range stage.Steps {
				if step.Name == "" {
					return nil, fmt.Errorf("workflow %q: stage %q has a step with no name", w.Name, stage.Name)
				}
				if steps[step.Name] {
					return nil, fmt.Errorf("workflow %q: stage %q has duplicate step %q", w.Name, stage.Name, step.Name)
				}
				steps[step.Name] = true
				if step.AgentRef == nil && step.FanOut == nil {
					return nil, fmt.Errorf("workflow %q: stage %q step %q has no agentRef", w.Name, stage.Name, step.Name)
				}
				if step.AgentRef != nil && step.FanOut != nil {
					return nil, fmt.Errorf("workflow %q: stage %q step %q declares both agentRef and fanOut", w.Name, stage.Name, step.Name)
				}
				if step.FanOut != nil {
					if err := checkFanOut(step, branchSources); err != nil {
						return nil, fmt.Errorf("workflow %q: stage %q step %q: %w", w.Name, stage.Name, step.Name, err)
					}
				}
				for _, in := range step.InputsFrom {
					out, ok := fanOuts[in.From]
					switch {
					case !in.All:
						return nil, fmt.Errorf("workflow %q: stage %q step %q: inputsFrom %q needs all: true", w.Name, stage.Name, step.Name, in.Type)
					case !ok:
						return nil, fmt.Errorf("workflow %q: stage %q step %q: inputsFrom names %q, which is not an earlier fan-out step of the stage", w.Name, stage.Name, step.Name, in.From)
					case out != in.Type:
						return nil, fmt.Errorf("workflow %q: stage %q step %q: inputsFrom type %q, but fan-out step %q produces %q", w.Name, stage.Name, step.Name, in.Type, in.From, out)
					}
				}
				if step.FanOut != nil {
					fanOuts[step.Name] = step.FanOut.Output
				}
				s := Step{
					Name:       step.Name,
					AgentRef:   step.AgentRef,
					SkillRefs:  step.SkillRefs,
					Inputs:     step.Inputs,
					Outputs:    step.Outputs,
					Outcomes:   step.Outcomes,
					MaxSteps:   derefInt32(step.MaxSteps),
					FanOut:     step.FanOut,
					InputsFrom: step.InputsFrom,
				}
				if step.FanOut != nil {
					s.Outputs = []string{step.FanOut.Output}
				}
				if step.Model != nil {
					s.ModelTier = step.Model.Tier
					s.DifferFrom = step.Model.DifferFrom
					s.Spread = step.Model.Spread == SpreadFamilies
					s.EachFamily = step.Model.Spread == SpreadEachFamily
					if err := checkSpread(step); err != nil {
						return nil, fmt.Errorf("workflow %q: stage %q step %q: %w", w.Name, stage.Name, step.Name, err)
					}
				}
				compiled.Steps = append(compiled.Steps, s)
			}
			c.Stages = append(c.Stages, compiled)
		}
	}
	if len(c.Stages) == 0 {
		return nil, fmt.Errorf("workflow %q has no stages", w.Name)
	}
	if err := c.checkDifferFrom(); err != nil {
		return nil, fmt.Errorf("workflow %q: %w", w.Name, err)
	}
	if ue := w.Spec.UnitExecution; ue != nil {
		i, ok := c.index[ue.Stage]
		if !ok {
			return nil, fmt.Errorf("workflow %q: unitExecution.stage %q is not a stage", w.Name, ue.Stage)
		}
		c.UnitStage = ue.Stage
		c.UnitManifest = ue.Manifest
		c.UnitResult = ue.Result
		if err := resolveUnitStage(&c.Stages[i], w.Name); err != nil {
			return nil, err
		}
	}
	if c.UnitManifest == "" {
		c.UnitManifest = "units-of-work"
	}
	if c.UnitResult == "" {
		c.UnitResult = "unit-result"
	}
	// A stage requirement names inputs and one existing destination (ADR-0196 §7).
	for _, stage := range c.Stages {
		rq := stage.Requires
		if rq == nil {
			continue
		}
		o := rq.Otherwise
		n := 0
		for _, set := range []bool{o.Next != "", o.End, o.Close} {
			if set {
				n++
			}
		}
		if len(rq.Inputs) == 0 || n != 1 {
			return nil, fmt.Errorf("workflow %q: stage %q requires inputs and exactly one of otherwise.next/end/close", w.Name, stage.Name)
		}
		if _, ok := c.index[o.Next]; o.Next != "" && !ok {
			return nil, fmt.Errorf("workflow %q: stage %q requires otherwise unknown stage %q", w.Name, stage.Name, o.Next)
		}
	}
	// A loop must return to a stage that exists (ADR-0117 §4).
	for _, stage := range c.Stages {
		if stage.Loop == nil {
			continue
		}
		if _, _, err := loop.Of(stage.Loop.When); err != nil {
			return nil, fmt.Errorf("workflow %q: stage %q: %w", w.Name, stage.Name, err)
		}
		// goto is optional (ADR-0156): absent redoes the stage itself.
		if stage.Loop.Goto != "" {
			if _, ok := c.index[stage.Loop.Goto]; !ok {
				return nil, fmt.Errorf("workflow %q: stage %q loops to unknown stage %q", w.Name, stage.Name, stage.Loop.Goto)
			}
		}
		// The CRD marks maxAttempts >= 1; the compiler re-checks it (defence in depth: a workflow can also be compiled
		// from a programmatically built object that skipped admission).
		if stage.Loop.MaxAttempts < 1 {
			return nil, fmt.Errorf("workflow %q: stage %q has a loop with maxAttempts %d, want >= 1", w.Name, stage.Name, stage.Loop.MaxAttempts)
		}
	}
	return c, nil
}

// resolveUnitStage resolves a Unit stage's delivery onto its compiled stage (ADR-0114 §2, ADR-0117 §3). A Unit stage is
// implemented by its agent, which it may declare directly (agentRef) or on its single step — the step that implements
// each Unit. The compiled stage carries the resolved agent, so every Unit run has one (M16). The step's declared inputs
// and outputs are adopted when the stage declares none, so each Unit run delivers the same context a step run would. A
// Unit stage whose agent cannot be resolved is rejected here, at compile time, never left to fail at run time.
func resolveUnitStage(stage *Stage, workflowName string) error {
	if stage.AgentRef != nil {
		return nil
	}
	switch len(stage.Steps) {
	case 0:
		return fmt.Errorf("workflow %q: unit stage %q declares neither agentRef nor steps, so its Units have no agent to run", workflowName, stage.Name)
	case 1:
		step := stage.Steps[0]
		if step.FanOut != nil {
			return fmt.Errorf("workflow %q: unit stage %q cannot be a fan-out step", workflowName, stage.Name)
		}
		stage.AgentRef = step.AgentRef
		if len(stage.Inputs) == 0 {
			stage.Inputs = step.Inputs
		}
		if len(stage.Outputs) == 0 {
			stage.Outputs = step.Outputs
		}
		return nil
	default:
		return fmt.Errorf("workflow %q: unit stage %q declares %d steps; a unit stage is implemented by one agent, so it must declare agentRef or exactly one step", workflowName, stage.Name, len(stage.Steps))
	}
}

// checkFanOut rejects a malformed fan-out step: no output, an unregistered branch source, outcomes or outputs on the
// step (branches report none; the output is fanOut.output), and a static list with no, unnamed or duplicate branches.
func checkFanOut(step factoryv1.StageStepSpec, sources *fanout.Registry) error {
	fo := step.FanOut
	if fo.Output == "" {
		return fmt.Errorf("fanOut has no output")
	}
	if _, ok := sources.Get(fo.Source); !ok {
		return fmt.Errorf("fanOut source %q has no registered implementation", fo.Source)
	}
	if len(step.Outcomes) > 0 || len(step.Outputs) > 0 {
		return fmt.Errorf("a fan-out step declares no outcomes or outputs (its branches publish fanOut.output)")
	}
	if fo.Source != "" && fo.Source != fanout.StaticSource {
		return nil
	}
	if len(fo.Branches) == 0 {
		return fmt.Errorf("a static fan-out declares no branches")
	}
	seen := map[string]bool{}
	for _, b := range fo.Branches {
		if b.Name == "" || b.AgentRef.Name == "" {
			return fmt.Errorf("every branch needs a name and an agentRef")
		}
		if seen[b.Name] {
			return fmt.Errorf("duplicate branch %q", b.Name)
		}
		seen[b.Name] = true
	}
	return nil
}

// IsUnitStage reports whether name is the workflow's Unit-implementing stage (ADR-0114 §2).
func (c *Compiled) IsUnitStage(name string) bool {
	return c.UnitStage != "" && c.UnitStage == name
}

// derefInt32 returns an optional int32's value, or 0 when it is unset (0 means "unset" to the engine's budget resolver).
func derefInt32(v *int32) int32 {
	if v == nil {
		return 0
	}
	return *v
}

// First returns the first stage name.
func (c *Compiled) First() string { return c.Stages[0].Name }

// Get returns a stage by name.
func (c *Compiled) Get(name string) (Stage, bool) {
	i, ok := c.index[name]
	if !ok {
		return Stage{}, false
	}
	return c.Stages[i], true
}

// Next returns the stage declared after name.
func (c *Compiled) Next(name string) (string, bool) {
	i, ok := c.index[name]
	if !ok || i+1 >= len(c.Stages) {
		return "", false
	}
	return c.Stages[i+1].Name, true
}

// Route resolves where an outcome sends the item from a stage. A matching route wins; otherwise a stage with no gate,
// an automated gate (or the unit barrier), or a check gate with nothing to run advances to the next declared stage, and
// anything else ends the item.
func (c *Compiled) Route(stageName, outcome string) (next string, end bool) {
	stage, ok := c.Get(stageName)
	if !ok {
		return "", true
	}
	if stage.Gate != nil {
		if route, ok := stage.Gate.Routes[outcome]; ok {
			if route.End || route.Next == "" {
				return "", true
			}
			return route.Next, false
		}
		if !passThrough(stage) {
			return "", true
		}
	}
	if next, ok := c.Next(stageName); ok {
		return next, false
	}
	return "", true
}

// passThrough reports whether a gate with no matching route advances to the next declared stage rather than ending the
// item. An automated gate and the unit barrier advance; a check gate with no named check has nothing to run, so it
// advances too; a decision, a human-approval-like or a named check gate ends the item when it declares no route.
func passThrough(stage Stage) bool {
	switch stage.GateBehaviour {
	case gate.Automated, gate.UnitBarrier:
		return true
	case gate.Check:
		return stage.Gate == nil || stage.Gate.Check == ""
	default:
		return false
	}
}

// RejectRoute resolves where a rejected human-approval gate sends the item.
func (c *Compiled) RejectRoute(stageName string) (next string, end bool) {
	stage, ok := c.Get(stageName)
	if !ok || stage.Gate == nil || stage.Gate.OnReject == nil || stage.Gate.OnReject.End {
		return "", true
	}
	return stage.Gate.OnReject.Next, false
}

// DeclaredRoute returns only the route a stage's gate explicitly declares for an outcome, with ok=false when the gate
// declares none. It lets a `check` gate apply its own default (pass advances, fail fails the item) instead of the
// end-the-item fallback of Route.
func (c *Compiled) DeclaredRoute(stageName, outcome string) (next string, end bool, ok bool) {
	stage, found := c.Get(stageName)
	if !found || stage.Gate == nil {
		return "", false, false
	}
	route, declared := stage.Gate.Routes[outcome]
	if !declared {
		return "", false, false
	}
	if route.End || route.Next == "" {
		return "", true, true
	}
	return route.Next, false, true
}

// Closes reports whether a stage's gate declares the outcome's route as closing the item (Closed, not Done, ADR-0161).
func (c *Compiled) Closes(stageName, outcome string) bool {
	stage, ok := c.Get(stageName)
	if !ok || stage.Gate == nil {
		return false
	}
	return stage.Gate.Routes[outcome].Close
}

// SpreadFamilies spreads a fan-out step's branches over the model families (ADR-0181 §4).
const SpreadFamilies = "families"

// SpreadEachFamily runs every branch of a fan-out step once per model family (ADR-0207).
const SpreadEachFamily = "each-family"

// checkSpread refuses a spread on a step that is not a fan-out, or with a branch-level tier (ADR-0188 §3).
func checkSpread(step factoryv1.StageStepSpec) error {
	if step.Model.Spread == "" {
		return nil
	}
	if step.Model.Spread != SpreadFamilies && step.Model.Spread != SpreadEachFamily {
		return fmt.Errorf("model.spread %q is not supported (families, each-family)", step.Model.Spread)
	}
	if step.FanOut == nil {
		return fmt.Errorf("model.spread is only for a fan-out step")
	}
	if step.Model.Spread == SpreadEachFamily && step.Model.Tier == "" {
		return fmt.Errorf("model.spread each-family needs the step's model.tier (the pool it expands over)")
	}
	for _, b := range step.FanOut.Branches {
		if b.Model != nil && b.Model.Tier != "" {
			return fmt.Errorf("branch %q declares model.tier, which model.spread does not allow (one tier, one pool)", b.Name)
		}
	}
	return nil
}

// checkDifferFrom refuses a differFrom that names no stage, or no step of the named stage.
func (c *Compiled) checkDifferFrom() error {
	for _, st := range c.Stages {
		for _, step := range st.Steps {
			for _, ref := range step.DifferFrom {
				stage, sub, _ := strings.Cut(ref, "/")
				i, ok := c.index[stage]
				if !ok {
					return fmt.Errorf("stage %q step %q: model.differFrom %q names no stage", st.Name, step.Name, ref)
				}
				if sub == "" {
					continue
				}
				found := false
				for _, s := range c.Stages[i].Steps {
					found = found || s.Name == sub
				}
				if !found {
					return fmt.Errorf("stage %q step %q: model.differFrom %q names no step of stage %q", st.Name, step.Name, ref, stage)
				}
			}
		}
	}
	return nil
}
