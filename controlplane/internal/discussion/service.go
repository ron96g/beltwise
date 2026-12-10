package discussion

import (
	"context"
	"fmt"
	"sort"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	"github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/skill"
)

// DefaultTier is the model tier a discussion agent that declares none uses.
const DefaultTier = "coding"

// Bounds on what a session is delivered (the item's artifacts as inputs).
const (
	maxInputs       = 40
	maxInputContent = 256 << 10
)

// writeTools are withheld from a discussion agent whatever it declares: the session reads, never writes (ADR-0191 §1).
var writeTools = map[string]bool{"edit": true, "write": true, "patch": true, "multiedit": true, "apply_patch": true, "bash": true, "shell": true}

// Service opens a Discussion's session: it builds the Spec from the resources (the agent, its skills, the item's live
// artifacts as inputs, the code state) and hands it to the Sessions it wraps. It is what the UI routes depend on.
type Service struct {
	Sessions Sessions
	Client   client.Reader
	Agents   agent.Resolver
	Skills   skill.Resolver
	// Mirror locates the factory mirror holding the item's candidate commit (ADR-0127). Optional.
	Mirror ingest.Locator
}

// Open builds the session spec for d and opens it.
func (s *Service) Open(ctx context.Context, d *factoryv1.Discussion) (State, error) {
	spec, err := s.Spec(ctx, d)
	if err != nil {
		return State{}, err
	}
	return s.Sessions.Open(ctx, spec)
}

// Send implements the routes' turn.
func (s *Service) Send(ctx context.Context, key Key, msg Message) (<-chan Event, error) {
	return s.Sessions.Send(ctx, key, msg)
}

// Reset starts a new conversation (ADR-0191 §9).
func (s *Service) Reset(ctx context.Context, key Key) (int, error) { return s.Sessions.Reset(ctx, key) }

// State reports a discussion's session state.
func (s *Service) State(key Key) State { return s.Sessions.State(key) }

// Spec builds what a session of d needs.
func (s *Service) Spec(ctx context.Context, d *factoryv1.Discussion) (Spec, error) {
	ns := d.Namespace
	var item factoryv1.WorkItem
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: d.Spec.WorkItemRef.Name}, &item); err != nil {
		return Spec{}, fmt.Errorf("the discussion's item %q: %w", d.Spec.WorkItemRef.Name, err)
	}
	spec := Spec{Key: Key{Namespace: ns, Name: d.Name}, WorkItem: item.Name, Model: "tier:" + DefaultTier, Commit: d.Spec.Commit}
	for _, dec := range d.Spec.Decisions {
		if spec.Decisions == nil {
			spec.Decisions = map[string]string{}
		}
		spec.Decisions[dec.Proposal] = dec.Action
	}
	if s.Agents == nil {
		return Spec{}, fmt.Errorf("no agent resolver configured")
	}
	a, err := s.Agents.Resolve(ctx, d.Spec.AgentRef.Name)
	if err != nil {
		return Spec{}, fmt.Errorf("resolve the discussion agent %q: %w", d.Spec.AgentRef.Name, err)
	}
	var tools []string
	for _, t := range a.Tools {
		if !writeTools[t] {
			tools = append(tools, t)
		}
	}
	steps := int(a.MaxSteps)
	if steps == 0 {
		steps = 40
	}
	spec.Agent = runtime.Agent{ID: a.Name, System: a.Prompt, Mode: "primary", Steps: steps, Tools: tools}
	if a.ModelTier != "" {
		spec.Model = "tier:" + a.ModelTier
	}
	for _, ref := range a.SkillRefs {
		if s.Skills == nil {
			break
		}
		sk, err := s.Skills.Resolve(ctx, ref)
		if err != nil {
			return Spec{}, fmt.Errorf("resolve skill %q of the discussion agent: %w", ref, err)
		}
		spec.Skills = append(spec.Skills, runtime.Skill{ID: sk.Name, Description: sk.Description, Instructions: sk.Instructions})
	}
	if spec.Inputs, err = s.inputs(ctx, &item); err != nil {
		return Spec{}, err
	}
	if spec.Seeds, err = s.seeds(ctx, &item, d.Spec.Commit); err != nil {
		return Spec{}, err
	}
	for _, seed := range spec.Seeds {
		spec.Repositories = append(spec.Repositories, seed.Repository)
	}
	return spec, nil
}

// inputs are the item's live artifacts, newest first per type (and fan-out branch), bounded.
func (s *Service) inputs(ctx context.Context, item *factoryv1.WorkItem) ([]runtime.Input, error) {
	var list factoryv1.ArtifactList
	if err := s.Client.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return nil, err
	}
	live := make([]factoryv1.Artifact, 0, len(list.Items))
	for _, a := range list.Items {
		if a.Spec.WorkItemRef.Name == item.Name && !factoryv1.IsSuperseded(a.Labels) {
			live = append(live, a)
		}
	}
	sort.SliceStable(live, func(i, j int) bool {
		return live[j].CreationTimestamp.Before(&live[i].CreationTimestamp)
	})
	seen := map[string]bool{}
	var out []runtime.Input
	for _, a := range live {
		typ := a.Spec.ArtifactTypeRef.Name
		name := typ
		if b := a.Labels[factoryv1.ArtifactBranchLabel]; b != "" {
			name = typ + "-" + b
		}
		if u := a.Labels[factoryv1.ArtifactUnitLabel]; u != "" {
			name = typ + "-" + u
		}
		if seen[name] || len(out) >= maxInputs {
			continue
		}
		seen[name] = true
		content := a.Spec.Content
		if len(content) > maxInputContent {
			content = content[:maxInputContent]
		}
		in := runtime.Input{Type: typ, Description: fmt.Sprintf("the item's %s (stage %s, artifact %s)", typ, a.Spec.Stage, a.Name), Content: content}
		if name != typ {
			in.Name = name
		}
		out = append(out, in)
	}
	return out, nil
}

// seeds are the item's repositories at the discussion's commit: the primary repository's checkout comes from the
// factory mirror when the commit is the item's candidate, else from the item's workspace at its pinned base.
func (s *Service) seeds(ctx context.Context, item *factoryv1.WorkItem, commit string) ([]runtime.Seed, error) {
	var list factoryv1.WorkspaceList
	if err := s.Client.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return nil, err
	}
	var out []runtime.Seed
	for _, w := range list.Items {
		if w.Spec.WorkItemRef.Name != item.Name || w.Status.Path == "" {
			continue
		}
		out = append(out, runtime.Seed{Repository: w.Spec.RepositoryRef.Name, Commit: w.Status.BaseCommit, Path: w.Status.Path})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Repository < out[j].Repository })
	if len(out) == 0 || commit == "" {
		return out, nil
	}
	if commit == item.Status.CandidateCommit && s.Mirror != nil {
		mirror, err := s.Mirror.Locate(ctx, commit)
		if err != nil {
			return nil, fmt.Errorf("locate the mirror holding the candidate %s: %w", commit, err)
		}
		out[0].Path = mirror
	}
	out[0].Commit = commit
	return out, nil
}
