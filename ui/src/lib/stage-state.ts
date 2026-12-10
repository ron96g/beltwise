// The pure stage-state derivation (ADR-0112 §1). Extracted and reshaped from v1's `web/src/ui/stage-state.ts` and
// adapted to the v2 read-only API: given the item detail and a stage, it derives the stage's status, its steps and what
// the item is waiting for now. Pure — no React — so it is unit-testable without a browser.

import type { ItemDetail } from "./api";
import type { StageStatus } from "./phase";
import { blockedState } from "./blocked";
import { roundOf } from "./round";

/** One step of a stage: its name, the agent that ran it and the run's phase. */
export interface StageStep {
  name: string;
  agent: string;
  state: string;
}

/** What a stage of the item is doing now. */
export interface StageState {
  name: string;
  status: StageStatus;
  round?: number;
  steps: StageStep[];
  /** One line: what the item waits for now (the active stage only, meaningfully). */
  waitingFor: string;
}

/**
 * deriveStageState marks the stage from the item's position, lists the runs of its current round as steps, and says what
 * the item waits for now.
 */
export function deriveStageState(detail: ItemDetail, stageName: string): StageState {
  const stages = detail.workflow?.stages ?? [];
  const index = stages.indexOf(stageName);
  const current = stages.indexOf(detail.item.stage);
  const done = detail.item.phase === "Done";
  const status: StageStatus = done || (index >= 0 && index < current) ? "done" : index === current ? "active" : "upcoming";

  const runs = detail.runs.filter((run) => run.stage === stageName);
  const round =
    status === "active" ? detail.item.round : runs.length ? Math.max(...runs.map((run) => roundOf(run.name))) : undefined;
  const inRound = round === undefined ? runs : runs.filter((run) => roundOf(run.name) === round);
  const steps: StageStep[] = inRound.map((run) => ({
    name: run.step,
    agent: run.agentRef?.name ?? "agent",
    state: run.phase,
  }));

  let waitingFor: string;
  switch (detail.item.phase) {
    case "Blocked": {
      const blocked = blockedState(detail);
      waitingFor = !blocked
        ? detail.item.message || "The item is blocked."
        : blocked.cause === "clarification"
          ? "Your answer to the open clarification."
          : `${blocked.reason} ${blocked.remedy}`;
      break;
    }
    case "AwaitingApproval":
      waitingFor = "Your decision at the approval gate.";
      break;
    case "Waiting":
      waitingFor = detail.item.message || "Waiting.";
      break;
    case "Done":
      waitingFor = "The item is done.";
      break;
    case "Failed":
      waitingFor = detail.item.message || "The item failed.";
      break;
    default: {
      const working = inRound.find((run) => run.phase === "Running" || run.phase === "Pending");
      waitingFor = working
        ? `Agent ${working.agentRef?.name ?? "agent"} is working on step ${working.step}.`
        : detail.item.message || "The factory is preparing the next step.";
    }
  }
  return { name: stageName, status, round, steps, waitingFor };
}
