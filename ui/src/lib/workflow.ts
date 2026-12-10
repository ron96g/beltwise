// The workflow-steps view model (ADR-0108 §4). Pure — no React — so the item detail's step marks are unit-testable
// without a browser.

/** What a workflow stage is doing now. */
export type StageMark = "done" | "active" | "upcoming";

/** One step of the item's workflow: the stage's name and its mark. */
export interface WorkflowStep {
  name: string;
  mark: StageMark;
}

/**
 * workflowSteps marks the item's ordered workflow stages from its current position: a stage before the current one (or
 * every stage when the item is Done) is `done`, the current stage is `active`, and the stages after it are `upcoming`.
 * When the item's current stage is not part of the workflow (e.g. a chat stage), no stage is marked active.
 */
export function workflowSteps(stages: string[], currentStage: string, phase: string): WorkflowStep[] {
  const current = stages.indexOf(currentStage);
  const done = phase === "Done";
  return stages.map((name, index) => {
    let mark: StageMark;
    if (done || index < current) {
      mark = "done";
    } else if (index === current) {
      mark = "active";
    } else {
      mark = "upcoming";
    }
    return { name, mark };
  });
}
