package controller

// DefaultMaxSteps is the factory's default model-step budget for an agent run (ADR-0118 §2). A planner-shaped step
// (research plus several schema-typed outputs) needs more than a short budget; this is deliberately generous, and a
// stage step (`StageStepSpec.maxSteps`) or an agent (`AgentSpec.maxSteps`) can override it. The budget is the hard
// bound the data plane enforces: the run ends at it with a final wrap-up turn, never runs past it.
const DefaultMaxSteps int32 = 80

// runBudget resolves a run's model-step budget: the step's explicit budget wins, then the agent's own budget, then the
// factory default (ADR-0118 §2). Zero means "unset" on either input.
func runBudget(stepBudget, agentBudget int32) int32 {
	if stepBudget > 0 {
		return stepBudget
	}
	if agentBudget > 0 {
		return agentBudget
	}
	return DefaultMaxSteps
}
