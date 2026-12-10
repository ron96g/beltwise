// Package fanout is the fan-out step kind (ADR-0170): the branch-source registry, the collection of a fan-out step's
// newest round of branch runs and outputs, and the judge's attribution check at publish.
package fanout

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

const (
	// FindingsType is the ArtifactType a review specialist branch publishes (ADR-0170 §5).
	FindingsType = "branch-findings"
	// SummaryType is the produced input naming each branch's state for the judge (ADR-0170 §3).
	SummaryType = "fan-out-summary"
	// StaticSource is the only built-in branch source: the step's declared branches.
	StaticSource = "static"
	// DefaultMaxParallel bounds a step's concurrently running branches when it declares none.
	DefaultMaxParallel = 4
)

// Branch is one resolved branch of a fan-out step. The tier is the request (rule 17); assigning a concrete model per
// branch run is the model selector's (MM1, ADR-0188), which reads this list and never changes it.
type Branch struct {
	Name      string
	AgentRef  factoryv1.LocalRef
	SkillRefs []factoryv1.LocalRef
	ModelTier string
	Focus     string
}

// Request is what a branch source resolves branches for.
type Request struct {
	Item  *factoryv1.WorkItem
	Stage string
	Step  string
	Spec  factoryv1.FanOutSpec
}

// Source resolves a fan-out step's branches (rule 4). Only `static` exists; per-Unit or per-module sources are seams.
type Source interface {
	Branches(ctx context.Context, req Request) ([]Branch, error)
}

// Registry maps a branch-source name to its implementation.
type Registry struct{ sources map[string]Source }

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{sources: map[string]Source{}} }

// Register adds a source under name; a later registration wins.
func (r *Registry) Register(name string, s Source) { r.sources[name] = s }

// Get resolves a source name ("" is static).
func (r *Registry) Get(name string) (Source, bool) {
	if name == "" {
		name = StaticSource
	}
	s, ok := r.sources[name]
	return s, ok
}

// Default is the built-in registry: static only.
func Default() *Registry {
	r := NewRegistry()
	r.Register(StaticSource, Static{})
	return r
}

// Static returns the step's declared branches.
type Static struct{}

// Branches implements Source.
func (Static) Branches(_ context.Context, req Request) ([]Branch, error) {
	if len(req.Spec.Branches) == 0 {
		return nil, fmt.Errorf("fan-out step %q declares no branches", req.Step)
	}
	out := make([]Branch, 0, len(req.Spec.Branches))
	for _, b := range req.Spec.Branches {
		br := Branch{Name: b.Name, AgentRef: b.AgentRef, SkillRefs: b.SkillRefs, Focus: b.Focus}
		if b.Model != nil {
			br.ModelTier = b.Model.Tier
		}
		out = append(out, br)
	}
	return out, nil
}

// MaxParallel is a step's branch bound (default 4).
func MaxParallel(spec factoryv1.FanOutSpec) int {
	if spec.MaxParallel != nil && *spec.MaxParallel > 0 {
		return int(*spec.MaxParallel)
	}
	return DefaultMaxParallel
}

// MaxRunName bounds a branch run's name, leaving room for the artifact suffix appended to it (a resource name is at most
// 253 characters).
const MaxRunName = 200

// RunName is a branch run's deterministic, DNS-safe name (ADR-0170 §2): `<item>-<stage>-<step>-<branch>-r<round>`, its
// prefix shortened with a hash of the full prefix when it would exceed MaxRunName (the round suffix is kept).
func RunName(item, stage, step, branch string, round int32) string {
	prefix := dnsName(fmt.Sprintf("%s-%s-%s-%s", item, stage, step, branch))
	suffix := fmt.Sprintf("-r%d", round)
	if len(prefix)+len(suffix) > MaxRunName {
		sum := sha256.Sum256([]byte(prefix))
		prefix = strings.TrimRight(prefix[:MaxRunName-len(suffix)-9], "-") + "-" + hex.EncodeToString(sum[:4])
	}
	return prefix + suffix
}

// dnsName lowercases s and maps every character outside [a-z0-9-] to '-'.
func dnsName(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		default:
			return '-'
		}
	}, s)
}

// BranchID is one expanded branch run's id within its round (ADR-0207): the declared branch, or `<branch>@<family>`
// when an each-family fan-out pinned the run to a family. A judge cites this id in raisedBy and dropped.
func BranchID(branch, family string) string {
	if family == "" {
		return branch
	}
	return branch + "@" + family
}

// RunBranchID is a branch run's BranchID.
func RunBranchID(run *factoryv1.AgentRun) string {
	return BranchID(run.Spec.FanOut.Branch, run.Spec.FanOut.Family)
}

// Terminal reports whether a run has finished.
func Terminal(run *factoryv1.AgentRun) bool {
	return run.Status.Phase == factoryv1.RunSucceeded || run.Status.Phase == factoryv1.RunFailed
}

// Output is one branch of a fan-out step's newest round: its run, state and published artifact.
type Output struct {
	// ID is the branch run's id (BranchID): the declared branch, or `<branch>@<family>` under each-family.
	ID     string
	Branch string
	Agent  string
	Run    string
	Phase  factoryv1.RunPhase
	Reason string
	// Family is the branch run's observed model family (status.model.family; ADR-0188 §2); empty when none was chosen.
	Family   string
	Artifact *factoryv1.Artifact
}

// NewestRound returns the live branch runs of a fan-out step's newest round, ordered by branch id. A restart
// supersedes older rounds; a loop or a re-entered stage starts a newer one, so the newest live round is the one a
// judge reads.
func NewestRound(runs []factoryv1.AgentRun, item, stage, step string) []factoryv1.AgentRun {
	newest := -1
	var out []factoryv1.AgentRun
	for _, run := range runs {
		if run.Spec.WorkItemRef.Name != item || run.Spec.Stage != stage || run.Spec.FanOut == nil ||
			run.Spec.FanOut.Step != step || factoryv1.IsSuperseded(run.Labels) {
			continue
		}
		round, _ := strconv.Atoi(run.Labels[factoryv1.RunRoundLabel])
		switch {
		case round > newest:
			newest, out = round, []factoryv1.AgentRun{run}
		case round == newest:
			out = append(out, run)
		}
	}
	sort.Slice(out, func(i, j int) bool { return RunBranchID(&out[i]) < RunBranchID(&out[j]) })
	return out
}

// Collect reads a fan-out step's newest round: every branch's run and its live artifact of typ (nil when it
// published none).
func Collect(ctx context.Context, c client.Reader, namespace, item, stage, step, typ string) ([]Output, error) {
	var runs factoryv1.AgentRunList
	if err := c.List(ctx, &runs, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	var arts factoryv1.ArtifactList
	if err := c.List(ctx, &arts, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	byRun := map[string]*factoryv1.Artifact{}
	for i := range arts.Items {
		a := &arts.Items[i]
		if a.Spec.WorkItemRef.Name != item || a.Spec.ArtifactTypeRef.Name != typ || a.Spec.ProducedBy == nil || factoryv1.IsSuperseded(a.Labels) {
			continue
		}
		byRun[a.Spec.ProducedBy.Name] = a
	}
	var out []Output
	for _, run := range NewestRound(runs.Items, item, stage, step) {
		o := Output{ID: RunBranchID(&run), Branch: run.Spec.FanOut.Branch, Agent: run.Spec.AgentRef.Name, Run: run.Name, Phase: run.Status.Phase, Artifact: byRun[run.Name]}
		if run.Status.Model != nil {
			o.Family = run.Status.Model.Family
		}
		if run.Status.Phase == factoryv1.RunFailed {
			o.Reason = FailureReason(&run)
		}
		out = append(out, o)
	}
	return out, nil
}

// FailureReason is a failed run's message, else its Ready condition's.
func FailureReason(run *factoryv1.AgentRun) string {
	if run.Status.Message != "" {
		return run.Status.Message
	}
	if c := meta.FindStatusCondition(run.Status.Conditions, "Ready"); c != nil && c.Message != "" {
		return c.Message
	}
	return "failed"
}
