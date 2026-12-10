// Package retro builds a retrospective's evidence from the factory's own observed record (ADR-0196): the item's
// window of runs, gate decisions, feedback, checks and publish refusals, a table of registered metrics per scope, and
// the measured effect of earlier retrospectives' accepted action items. Pure: the caller lists the resources and reads
// the transcript store.
package retro

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// Scope kinds a metric is computed for.
const (
	ScopeAgent        = "agent"
	ScopeSkill        = "skill"
	ScopeStage        = "stage" // name: <workflow>/<stage>
	ScopeWorkflow     = "workflow"
	ScopeArtifactType = "artifactType"
)

// Scope is what a metric is measured over.
type Scope struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// Refusal is one publish_artifact call the factory refused (its observed tool result had violations).
type Refusal struct {
	Run          string   `json:"run"`
	ArtifactType string   `json:"artifactType"`
	Violations   []string `json:"violations"`
}

// Data is the observed record a retrospective reads. Publishes counts every publish_artifact call per run and type.
type Data struct {
	Items          []factoryv1.WorkItem
	Runs           []factoryv1.AgentRun
	Approvals      []factoryv1.Approval
	Feedback       []factoryv1.Feedback
	Clarifications []factoryv1.Clarification
	Checks         []factoryv1.CheckRun
	Refusals       []Refusal
	Publishes      map[string]map[string]int // run → artifact type → calls
	// Unavailable are runs whose observed record could not be read: never counted as zero refusals.
	Unavailable map[string]bool

	workflows map[string]string // item → workflow, beyond Items (set by windowing)
}

// Filter narrows the record a metric reads: resources created at or after Since; runs whose recorded version of
// the scope's agent/skill is one of OldHashes are excluded (they ran the old definition).
type Filter struct {
	Since     time.Time
	OldHashes map[string]bool
}

// Value is a metric's value over a sample.
type Value struct {
	Value   float64 `json:"value"`
	Samples int     `json:"samples"`
}

// Metric computes one value for a scope; ok is false when the metric does not apply to the scope's kind.
type Metric func(d *Data, s Scope, f Filter) (Value, bool)

// Display is how the console shows a metric (ADR-0196 §3): typed, so no component hard-codes a metric.
type Display struct {
	// Label is the human-readable name, e.g. "Refused publishes".
	Label string `json:"label"`
	// Unit formats a value: percent (a 0..1 rate), perRun (a count per run), count, seconds.
	Unit string `json:"unit"`
	// UnitNoun names what perRun/count counts, e.g. "refusals".
	UnitNoun string `json:"unitNoun,omitempty"`
	// Direction is lower or higher (which way is better); every registered metric is lower-is-better.
	Direction string `json:"direction"`
	// SampleNoun names a sample, e.g. "publishes", "runs".
	SampleNoun string `json:"sampleNoun"`
}

// Def is a registered metric: its computation and its display for a scope.
type Def struct {
	Compute Metric
	Display func(Scope) Display
}

func fixed(d Display) func(Scope) Display { return func(Scope) Display { return d } }

// Metrics is the registry of retrospective metrics (rule 4). Every metric is lower-is-better.
var Metrics = map[string]Def{
	"publish-refusals": {publishRefusals, func(s Scope) Display {
		if s.Kind == ScopeArtifactType {
			return Display{Label: "Refused publishes", Unit: "percent", Direction: "lower", SampleNoun: "publishes"}
		}
		return Display{Label: "Refused publishes", Unit: "perRun", UnitNoun: "refusals", Direction: "lower", SampleNoun: "runs"}
	}},
	"gate-rejections":   {gateRejections, fixed(Display{Label: "Rejected gates", Unit: "percent", Direction: "lower", SampleNoun: "gate decisions"})},
	"attempts-to-ready": {attemptsToReady, fixed(Display{Label: "Attempts to ready", Unit: "count", UnitNoun: "attempts", Direction: "lower", SampleNoun: "steps"})},
	"blocked-or-failed": {blockedOrFailed, fixed(Display{Label: "Blocked or failed items", Unit: "percent", Direction: "lower", SampleNoun: "items"})},
	"feedback-notes":    {feedbackNotes, fixed(Display{Label: "Feedback notes", Unit: "perRun", UnitNoun: "notes", Direction: "lower", SampleNoun: "runs"})},
	"run-duration":      {runDuration, fixed(Display{Label: "Run duration", Unit: "seconds", Direction: "lower", SampleNoun: "runs"})},
}

// MetricNames are the registered metrics, sorted.
func MetricNames() []string {
	out := make([]string, 0, len(Metrics))
	for n := range Metrics {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func (d *Data) workflowOf(item string) string {
	if wf, ok := d.workflows[item]; ok {
		return wf
	}
	for _, i := range d.Items {
		if i.Name == item && i.Spec.WorkflowRef != nil {
			return i.Spec.WorkflowRef.Name
		}
	}
	return ""
}

// runSkills are the skills a run was delivered (recorded versions, else the requested refs).
func runSkills(r *factoryv1.AgentRun) []string {
	var out []string
	for _, d := range r.Status.Definitions {
		if d.Kind == "Skill" {
			out = append(out, d.Name)
		}
	}
	if len(out) == 0 {
		for _, s := range r.Spec.SkillRefs {
			out = append(out, s.Name)
		}
	}
	return out
}

// runMatches reports whether a run belongs to an agent, skill or stage scope.
func (d *Data) runMatches(r *factoryv1.AgentRun, s Scope) bool {
	switch s.Kind {
	case ScopeAgent:
		return r.Spec.AgentRef.Name == s.Name
	case ScopeSkill:
		for _, n := range runSkills(r) {
			if n == s.Name {
				return true
			}
		}
	case ScopeStage:
		return d.workflowOf(r.Spec.WorkItemRef.Name)+"/"+r.Spec.Stage == s.Name
	case ScopeWorkflow:
		return d.workflowOf(r.Spec.WorkItemRef.Name) == s.Name
	}
	return false
}

// runPasses applies the filter: created since, and not run on an old version of the scope's definition.
func runPasses(r *factoryv1.AgentRun, f Filter) bool {
	if r.CreationTimestamp.Time.Before(f.Since) {
		return false
	}
	for _, v := range r.Status.Definitions {
		if f.OldHashes[v.Hash] {
			return false
		}
	}
	return true
}

func (d *Data) scopedRuns(s Scope, f Filter) []*factoryv1.AgentRun {
	var out []*factoryv1.AgentRun
	for i := range d.Runs {
		r := &d.Runs[i]
		if d.runMatches(r, s) && runPasses(r, f) {
			out = append(out, r)
		}
	}
	return out
}

// publishRefusals: refused publish_artifact calls per run (agent/skill/stage), or per call of the type (artifactType).
func publishRefusals(d *Data, s Scope, f Filter) (Value, bool) {
	refused := map[string]int{}
	byType := map[string]int{}
	for _, x := range d.Refusals {
		refused[x.Run]++
		if x.ArtifactType == s.Name {
			byType[x.Run]++
		}
	}
	if s.Kind == ScopeArtifactType {
		calls, n := 0, 0
		for i := range d.Runs {
			r := &d.Runs[i]
			if !runPasses(r, f) || d.Unavailable[r.Name] {
				continue
			}
			calls += d.Publishes[r.Name][s.Name]
			n += byType[r.Name]
		}
		return ratio(n, calls), true
	}
	if s.Kind == ScopeWorkflow {
		return Value{}, false
	}
	n, samples := 0, 0
	for _, r := range d.scopedRuns(s, f) {
		if d.Unavailable[r.Name] {
			continue
		}
		n += refused[r.Name]
		samples++
	}
	return ratio(n, samples), true
}

// gateRejections: rejected decided gates over decided gates (stage/workflow).
func gateRejections(d *Data, s Scope, f Filter) (Value, bool) {
	if s.Kind != ScopeStage && s.Kind != ScopeWorkflow {
		return Value{}, false
	}
	decided, rejected := 0, 0
	for _, a := range d.Approvals {
		if a.Spec.Decision == "" || a.CreationTimestamp.Time.Before(f.Since) || factoryv1.IsSuperseded(a.Labels) {
			continue
		}
		wf := a.Spec.Workflow
		if wf == "" {
			wf = d.workflowOf(a.Spec.WorkItemRef.Name)
		}
		if (s.Kind == ScopeWorkflow && wf != s.Name) || (s.Kind == ScopeStage && wf+"/"+a.Spec.Stage != s.Name) {
			continue
		}
		decided++
		if a.Spec.Decision == "reject" {
			rejected++
		}
	}
	return ratio(rejected, decided), true
}

// attemptKey groups the runs that are attempts at the same work: item, stage, step, Unit.
func attemptKey(r *factoryv1.AgentRun) string {
	return strings.Join([]string{r.Spec.WorkItemRef.Name, r.Spec.Stage, r.Spec.Step, r.Spec.Unit}, "/")
}

// attemptsToReady: runs per (item, stage, step, Unit) — 1 is a first-time success (agent/skill/stage/workflow).
func attemptsToReady(d *Data, s Scope, f Filter) (Value, bool) {
	if s.Kind == ScopeArtifactType {
		return Value{}, false
	}
	groups := map[string]int{}
	runs := 0
	for _, r := range d.scopedRuns(s, f) {
		groups[attemptKey(r)]++
		runs++
	}
	return ratio(runs, len(groups)), true
}

// blockedOrFailed: items of the workflow that are Blocked or Failed, over its items.
func blockedOrFailed(d *Data, s Scope, f Filter) (Value, bool) {
	if s.Kind != ScopeWorkflow {
		return Value{}, false
	}
	n, bad := 0, 0
	for _, i := range d.Items {
		if i.Spec.WorkflowRef == nil || i.Spec.WorkflowRef.Name != s.Name || i.CreationTimestamp.Time.Before(f.Since) {
			continue
		}
		n++
		if i.Status.Phase == "Blocked" || i.Status.Phase == "Failed" {
			bad++
		}
	}
	return ratio(bad, n), true
}

// feedbackNotes: submitted human feedback notes per run of the producing agent/stage.
func feedbackNotes(d *Data, s Scope, f Filter) (Value, bool) {
	if s.Kind != ScopeAgent && s.Kind != ScopeStage {
		return Value{}, false
	}
	runs := d.scopedRuns(s, f)
	names := map[string]bool{}
	for _, r := range runs {
		names[r.Name] = true
	}
	n := 0
	for _, fb := range d.Feedback {
		if fb.Spec.Submitted && names[fb.Spec.ProducedBy.Run] {
			n++
		}
	}
	return ratio(n, len(runs)), true
}

// runDuration: seconds from a finished run's creation to its last condition transition (the cost seam: tokens later).
func runDuration(d *Data, s Scope, f Filter) (Value, bool) {
	if s.Kind == ScopeArtifactType {
		return Value{}, false
	}
	total, n := 0.0, 0
	for _, r := range d.scopedRuns(s, f) {
		if r.Status.Phase != factoryv1.RunSucceeded && r.Status.Phase != factoryv1.RunFailed {
			continue
		}
		var end time.Time
		for _, c := range r.Status.Conditions {
			if c.LastTransitionTime.After(end) {
				end = c.LastTransitionTime.Time
			}
		}
		if end.IsZero() {
			continue
		}
		total += end.Sub(r.CreationTimestamp.Time).Seconds()
		n++
	}
	if n == 0 {
		return Value{}, true
	}
	return Value{Value: round(total / float64(n)), Samples: n}, true
}

func ratio(n, d int) Value {
	if d == 0 {
		return Value{}
	}
	return Value{Value: round(float64(n) / float64(d)), Samples: d}
}

func round(v float64) float64 { return float64(int64(v*1000+0.5)) / 1000 }

// ParseRefusals reads a run's observed publish_artifact calls: every call per type, and each refused one (a
// `tool-result:publish_artifact` answer with violations) paired with the preceding `tool:publish_artifact` call.
func ParseRefusals(run string, roles, contents []string) (calls map[string]int, refusals []Refusal) {
	calls = map[string]int{}
	typ := ""
	for i, role := range roles {
		switch role {
		case "tool:publish_artifact":
			var in struct {
				ArtifactType string `json:"artifactType"`
			}
			_ = json.Unmarshal([]byte(contents[i]), &in)
			typ = in.ArtifactType
			calls[typ]++
		case "tool-result:publish_artifact":
			var out struct {
				Accepted   *bool `json:"accepted"`
				Violations []any `json:"violations"`
			}
			if json.Unmarshal([]byte(contents[i]), &out) != nil || len(out.Violations) == 0 {
				continue
			}
			r := Refusal{Run: run, ArtifactType: typ}
			for _, v := range out.Violations {
				if s, ok := v.(string); ok {
					r.Violations = append(r.Violations, clip(s, 300))
				} else {
					b, _ := json.Marshal(v)
					r.Violations = append(r.Violations, clip(string(b), 300))
				}
				if len(r.Violations) == 5 {
					break
				}
			}
			refusals = append(refusals, r)
		}
	}
	return calls, refusals
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
