// Package skill resolves a Skill definition to the procedure a run may load (ADR-0117 §1, ADR-0118 §3).
//
// A Skill is a definition CRD resolved from the API server (AGENTS.md rule 22). The run job carries each skill as
// `{ id, description, instructions }`; the data plane materializes it as `.opencode/skills/<id>/SKILL.md`, so OpenCode
// advertises only the description and loads the instructions just in time via the `skill` tool. The concrete adapter
// (K8sResolver) is wired only in the composition root (AGENTS.md rule 3).
package skill

import "context"

// Skill is a resolved Skill definition.
type Skill struct {
	// Name is the definition's metadata.name — the OpenCode skill id.
	Name string
	// Description is the one-line description OpenCode advertises.
	Description string
	// Instructions is the skill's body, loaded just in time (ADR-0118 §3).
	Instructions string
}

// Resolver resolves a Skill definition by name. Implementation: K8sResolver (reads the Skill CRs).
type Resolver interface {
	Resolve(ctx context.Context, name string) (Skill, error)
}
