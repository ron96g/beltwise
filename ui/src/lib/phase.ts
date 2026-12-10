// The phase view model (ADR-0112 §1). Pure — no React — so the phase row's statuses and the "one main artifact per
// phase" selection are unit-testable without a browser.

import type { ArtifactSummary, CheckRunSummary, ItemDetail, RunSummary } from "./api";
import { roundOf } from "./round";

/** What a workflow phase is doing now. */
export type StageStatus = "done" | "active" | "upcoming";

/** The Mantine colour of each phase status, shared by the phase row and the phase artifact card. */
export const STAGE_STATUS_COLOR: Record<StageStatus, string> = { done: "lime", active: "cyan", upcoming: "gray" };

/** One phase of the item's workflow: its name, its ordered stages and its status. */
export interface PhaseView {
  name: string;
  stages: string[];
  status: StageStatus;
}

/**
 * derivePhases marks each workflow phase from the item's current position: a phase before the item's current phase (or
 * every phase when the item is Done) is `done`, the phase holding the item's current stage is `active`, and the rest are
 * `upcoming`. A stage outside every phase (e.g. a chat stage) leaves no phase active.
 */
export function derivePhases(detail: ItemDetail): PhaseView[] {
  const phases = detail.workflow?.phases ?? [];
  const done = detail.item.phase === "Done";
  const current = phases.findIndex((phase) => phase.stages.includes(detail.item.stage));
  return phases.map((phase, index) => {
    let status: StageStatus;
    if (done || (current >= 0 && index < current)) {
      status = "done";
    } else if (index === current) {
      status = "active";
    } else {
      status = "upcoming";
    }
    return { name: phase.name, stages: phase.stages, status };
  });
}

/**
 * defaultPhase picks the phase the item view opens on: the item's current phase, else (when the item is Done or its
 * stage is outside every phase) the last phase, so a finished item opens on its final phase.
 */
export function defaultPhase(detail: ItemDetail): string | undefined {
  const phases = derivePhases(detail);
  if (phases.length === 0) {
    return undefined;
  }
  const active = phases.find((phase) => phase.status === "active");
  return (active ?? phases[phases.length - 1])?.name;
}

/** The one main artifact a phase produced (ADR-0112 §1, ADR-0113 §4). */
export interface PhaseArtifact {
  kind: "artifact" | "run" | "check" | "empty";
  /** The artifact body, rendered as Markdown. */
  markdown: string;
  /** A short label for the artifact's source (e.g. "implementation-plan · json", or "check unit-tests"). */
  source: string;
  /** The run the artifact came from, when it is a run, so the console can open its transcript. */
  runName?: string;
  /** When the artifact was produced (RFC 3339), for a relative time. */
  at?: string;
  /** The raw typed artifact, when the phase's main artifact is one, so the console can annotate it (ADR-0123). */
  artifact?: ArtifactSummary;
}

const byRound = (a: RunSummary, b: RunSummary): number =>
  roundOf(a.name) - roundOf(b.name) || a.name.localeCompare(b.name);

/** artifactMarkdown renders an artifact's body: Markdown as prose, a structured format as a fenced code block. */
function artifactMarkdown(artifact: ArtifactSummary): string {
  if (artifact.format === "markdown") {
    return artifact.content;
  }
  const lang = artifact.format === "json" || artifact.format === "yaml" ? artifact.format : "";
  return "```" + lang + "\n" + artifact.content + "\n```";
}

/** primaryArtifact is the phase's main artifact: the latest non-superseded artifact whose stage is in the phase. */
function primaryArtifact(detail: ItemDetail, stages: string[]): ArtifactSummary | undefined {
  const artifacts = (detail.artifacts ?? []).filter((artifact) => stages.includes(artifact.stage));
  const byTime = (a: ArtifactSummary, b: ArtifactSummary): number =>
    (a.createdAt ?? "").localeCompare(b.createdAt ?? "") || a.name.localeCompare(b.name);
  return [...artifacts].sort(byTime).at(-1);
}

/** primaryRun is the phase's single most important run: the last succeeded run that reported a summary, else the last
 * run that reported a summary, else the phase's latest run. Deterministic (by round, then name). */
function primaryRun(detail: ItemDetail, stages: string[]): RunSummary | undefined {
  const runs = detail.runs.filter((run) => stages.includes(run.stage));
  const withSummary = runs.filter((run) => run.result?.summary);
  const succeeded = withSummary.filter((run) => run.phase === "Succeeded");
  return [...succeeded].sort(byRound).at(-1) ?? [...withSummary].sort(byRound).at(-1) ?? [...runs].sort(byRound).at(-1);
}

/** primaryCheck is the item's check evidence: the check behind its last routing decision, else its latest check. */
function primaryCheck(detail: ItemDetail): CheckRunSummary | undefined {
  const ref = detail.item.lastCheck?.evidenceRef;
  if (ref) {
    const found = detail.checks.find((check) => check.name === ref);
    if (found) {
      return found;
    }
  }
  return detail.checks.at(-1);
}

/**
 * derivePhaseArtifact selects the phase's one main artifact: the phase's real typed artifact (the latest non-superseded
 * artifact whose stage is in the phase, ADR-0113 §4), else its primary run result (the summary as Markdown), else — for
 * a phase with no runs that is the item's current phase — the check evidence behind the item's gate. Otherwise the phase
 * has produced nothing and the view shows an explicit empty state.
 */
export function derivePhaseArtifact(detail: ItemDetail, phase: PhaseView | undefined): PhaseArtifact {
  if (!phase) {
    return { kind: "empty", markdown: "", source: "" };
  }
  // The phase's real, typed artifact wins (ADR-0113 §4).
  const artifact = primaryArtifact(detail, phase.stages);
  if (artifact) {
    return {
      kind: "artifact",
      markdown: artifactMarkdown(artifact),
      source: `${artifact.type} · ${artifact.format}`,
      runName: artifact.producedBy?.name,
      at: artifact.createdAt,
      artifact,
    };
  }
  const run = primaryRun(detail, phase.stages);
  if (run) {
    const source = `${run.agentRef?.name ?? "agent"} · ${run.step}`;
    const body = run.result?.summary ?? (run.message ? `_${run.message}_` : "_(no summary was reported)_");
    return { kind: "run", markdown: body, source, runName: run.name, at: run.createdAt };
  }
  if (phase.status === "active") {
    const check = primaryCheck(detail);
    if (check) {
      return {
        kind: "check",
        markdown: check.log?.trim() ? check.log : `check \`${check.check}\`: ${check.result ?? check.phase}`,
        source: `check ${check.check}`,
      };
    }
  }
  return { kind: "empty", markdown: "", source: "" };
}
