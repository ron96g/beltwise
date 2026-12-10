// Package agent resolves an Agent definition to the persona a run selects (ADR-0117 §1, ADR-0118 §2).
//
// An Agent is a definition CRD resolved from the API server (AGENTS.md rule 22). At an agent stage the engine resolves
// the stage's `agentRef` to this value, so the run job carries the agent's system prompt (its body), its declared tools
// and its model tier; the data plane materializes the agent as OpenCode config (ADR-0118 §1/§8). The concrete adapter
// (K8sResolver) is wired only in the composition root (AGENTS.md rule 3).
package agent

import "context"

// Agent is a resolved Agent definition.
type Agent struct {
	// Name is the definition's metadata.name — the OpenCode agent id.
	Name string
	// Role is the agent's human-readable role.
	Role string
	// ModelTier is the model tier the agent requests; empty when the agent declares none.
	ModelTier string
	// SkillRefs are the skills the agent may use (the run delivers them as OpenCode config; ADR-0118 §3).
	SkillRefs []string
	// Tools are the tool names the agent may use.
	Tools []string
	// Mode is how the agent may run: `primary` (default), `subagent` or `all` (ADR-0118 §6). A `subagent`/`all` agent
	// is delivered to a run as a launchable subagent.
	Mode string
	// MaxSteps is the agent's model-step budget (ADR-0118 §2); 0 when the agent declares none (the factory default or
	// the step's own budget then applies).
	MaxSteps int32
	// HumanCounterpart is the human role that validates the agent's output; empty when the agent declares none.
	HumanCounterpart string
	// Prompt is the agent's system prompt: the Agent CR's body (ADR-0118 §2).
	Prompt string
}

// Resolver resolves an Agent definition by name. Implementation: K8sResolver (reads the Agent CRs).
type Resolver interface {
	Resolve(ctx context.Context, name string) (Agent, error)
}

// Catalog is the capability a run needs to deliver the subagents its agent may launch: list the Agent definitions
// (ISP, AGENTS.md rule 1). `List` is deliberately not part of the Resolver port — only the run delivery lists agents.
type Catalog interface {
	Resolver
	List(ctx context.Context) ([]Agent, error)
}
