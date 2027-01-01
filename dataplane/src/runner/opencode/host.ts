import type { Output, RunResult, RunSpec, RuntimeEvent, Secrets } from "../../session/port.ts";
import type { Exporter, RunContext, RunReporter, Runner } from "../port.ts";
import { materialize, type Materialized } from "./materialize.ts";
import type { OutputLedger } from "./outputs.ts";
import type { OpenCodeRuntime, ToolSchema } from "./runtime.ts";

/**
 * The OpenCode host (ADR-0118): materializes the delivered agent, skills and inputs as OpenCode configuration in the
 * session directory, drives one OpenCode session there, records every step/tool call to the transcript (rule 14), and
 * enforces the `finish` contract. It has no authority: it never writes status and never holds a long-lived secret
 * (rule 19) — it only calls the model proxy and the tool surface with the run-scoped token.
 */
export interface OpenCodeRunnerOptions {
  /** The OpenCode runtime the host drives: the real `@opencode/sdk` host, or a test double. */
  runtime: OpenCodeRuntime;
  /** Produces the run's export (a git bundle of the code the run produced); omitted means the run exports nothing. */
  exporter?: Exporter;
  /**
   * The factory's record of the run's declared outputs, asked before `finish` is accepted (ADR-0176 §2). Omitted (a
   * test without a factory) skips the check; the control plane's backstop still holds (ADR-0176 §3).
   */
  outputs?: OutputLedger;
}

const artifactFormat = (outputs: readonly Output[], type: string): string =>
  outputs.find((o) => o.type === type)?.format ?? "markdown";

/**
 * The `finish` tool the factory offers: the single, unambiguous completion protocol (ADR-0118 §2). The agent publishes
 * each declared output with `publish_artifact` (the authority that validates and records it, ADR-0113 §3), then calls
 * `finish` **exactly once** with a summary — and its outcome when the step declares one. Artifacts are **not** required
 * in the payload: they are the fallback for a run that reports drafts, not the path. `publish_artifact` and `finish` do
 * not overlap, so an agent that does the right thing never has to duplicate its outputs.
 */
export function finishTool(outputs: readonly Output[], outcomes: readonly string[]): ToolSchema {
  const declared = outputs.length
    ? ` Publish each declared output with \`publish_artifact\` (${outputs.map((o) => `"${o.type}" (${o.format})`).join(", ")}) before you finish.`
    : "";
  const outcome = outcomes.length
    ? ` Set "outcome" to exactly one of: ${outcomes.map((o) => `"${o}"`).join(", ")}.`
    : "";
  return {
    name: "finish",
    description:
      "Finish the task: call this exactly once, when your work is done. It requires a short \"summary\"." +
      declared +
      outcome +
      " Do not list your artifacts here — publish them with `publish_artifact`. It is checked before the run ends; " +
      "if problems are found they come back as this tool's result, so correct them and call finish again.",
    parameters: {
      type: "object",
      properties: {
        summary: { type: "string", description: "A short summary of what you did." },
        outcome: {
          type: "string",
          description: outcomes.length ? `Required: one of ${outcomes.join(", ")}.` : "The run's verdict, when the task asks for one.",
        },
        artifacts: {
          type: "array",
          description: "Optional fallback drafts, only if you did not publish them with publish_artifact.",
          items: {
            type: "object",
            properties: { type: { type: "string" }, content: { type: "string" } },
            required: ["type", "content"],
          },
        },
      },
      required: outcomes.length ? ["summary", "outcome"] : ["summary"],
    },
  };
}

/** The reported artifact drafts from an accepted `finish` payload — untrusted data the control plane validates. */
function reportedArtifacts(
  finish: Record<string, unknown> | undefined,
  outputs: readonly Output[],
): RunResult["artifacts"] {
  const list = Array.isArray(finish?.artifacts) ? (finish!.artifacts as unknown[]) : [];
  return list
    .filter((a): a is { type: string; content: unknown } => !!a && typeof (a as { type?: unknown }).type === "string")
    .map((a) => ({ type: a.type, format: artifactFormat(outputs, a.type), content: String(a.content ?? "") }));
}

/** The structured outcome from an accepted `finish` payload — a non-empty string, or undefined when none was reported. */
function reportedOutcome(finish: Record<string, unknown> | undefined): string | undefined {
  const outcome = finish?.outcome;
  return typeof outcome === "string" && outcome.trim() ? outcome : undefined;
}

export class OpenCodeRunner implements Runner {
  readonly backend = "opencode";
  private readonly runtime: OpenCodeRuntime;
  private readonly exporter?: Exporter;
  private readonly outputs?: OutputLedger;

  constructor(options: OpenCodeRunnerOptions) {
    this.runtime = options.runtime;
    this.exporter = options.exporter;
    this.outputs = options.outputs;
  }

  async run(spec: RunSpec, secrets: Secrets, report: RunReporter, context: RunContext): Promise<RunResult> {
    const outputs = spec.outputs ?? [];
    // The step's declared outcomes: `finish` requires one of them, so the missing verdict is never invented (ADR-0117 §3).
    const outcomes = spec.outcomes ?? [];
    // The transcript's reported entries are deduplicated by sequence, so the host assigns one monotonic sequence across
    // both its own notes and the runtime's events (rule 14).
    let seq = 0;
    const emit = (event: RuntimeEvent): Promise<void> => report.event({ ...event, seq: ++seq });
    const materialized = materialize(context.directory, spec);
    await this.note(emit, `materialized agent ${materialized.agent.id}, ${materialized.subagents.length} subagent(s), ${materialized.skills.length} skill(s) and ${materialized.inputs.length} input(s) in ${context.directory}`);

    let corrections = 0;
    let accepted: Record<string, unknown> | undefined;

    const outcome = await this.runtime.run({
      directory: context.directory,
      agent: spec.agent.id,
      prompt: materialized.prompt,
      model: { baseUrl: spec.model.baseUrl, name: spec.model.name ?? "tier:coding", token: secrets.modelToken },
      tools: { baseUrl: spec.tools.baseUrl, token: secrets.toolToken, names: spec.agent.tools ?? [] },
      finish: finishTool(outputs, outcomes),
      maxSteps: spec.maxSteps,
      report: emit,
      validateFinish: async (args) => {
        // The factory is the authority on what was recorded (rule 19): a declared output it has not recorded is a
        // correction. A `finish` in the same step as a publish is not held — the unrecorded output comes back as the
        // correction, and the agent retries once the publish landed (ADR-0176 §2; §1's in-flight wait is gone, it only
        // avoided that one extra step and could deadlock on a tool call that never completed).
        const problems = [...this.validateFinish(args, outputs, outcomes), ...(await this.unrecorded(args, outputs))];
        if (!problems.length) {
          accepted = args;
          return { accepted: true, problems };
        }
        corrections++;
        return { accepted: false, problems };
      },
    });

    if (outcome.error) {
      // A provider failure that survived the bounded in-pod retries (or was terminal at once) ends the run with the
      // provider's own message, so the item stops visibly instead of waiting (ADR-0201).
      await this.note(emit, `run failed: ${outcome.error.message}`);
      return { status: "failed", message: outcome.error.message, failureClass: outcome.error.failureClass };
    }

    if (!accepted) {
      // The run must end deterministically: at its step budget the host asked the agent to wrap up and call `finish`,
      // and it still did not — so the run fails with a message that names the cause (rule 19; never an arbitrary stop).
      const message = outcome.exhausted
        ? `run failed: the agent reached its ${outcome.steps}-step budget without calling finish (it was asked to wrap up and finish)`
        : "run failed: the run ended without calling finish";
      await this.note(emit, message);
      return { status: "failed", message, usage: { steps: outcome.steps } };
    }

    await this.note(emit, `run completed in ${outcome.steps} step(s)${corrections ? ` (${corrections} finish correction(s))` : ""}`);

    // Export the code the run produced as a git bundle, so the control plane ingests a candidate commit (ADR-0080 §13).
    // Best-effort: the run has succeeded whether or not there is anything to export. The bundle is written into the
    // session directory (the one data-in path); the control plane pulls it, so the host only records it as a note.
    if (this.exporter) {
      const bundle = await this.exporter.export(context.directory);
      if (bundle) {
        await this.note(emit, `exported the run's commit as ${bundle.path}`);
      }
    }

    return {
      status: "succeeded",
      finish: accepted,
      outcome: reportedOutcome(accepted),
      message: "run completed",
      usage: { steps: outcome.steps },
      artifacts: reportedArtifacts(accepted, outputs),
    };
  }

  /**
   * The `finish` contract the factory enforces in the loop (ADR-0118 §2): a **summary** is required, an **outcome** is
   * required only when the step declares outcomes (and must be one of them), and **artifacts are optional** — the agent
   * publishes them with `publish_artifact`, so a payload never has to duplicate them. A reported JSON draft must still
   * parse. This is a repair aid: the control plane validates a published artifact against its `ArtifactType` schema and
   * rejects a non-conforming one (rule 19, ADR-0113).
   */
  private validateFinish(args: Record<string, unknown>, outputs: readonly Output[], outcomes: readonly string[]): string[] {
    const problems: string[] = [];
    if (typeof args.summary !== "string" || !args.summary.trim()) problems.push("summary is required");
    if (outcomes.length) {
      const outcome = args.outcome;
      if (typeof outcome !== "string" || !outcome.trim()) {
        problems.push(`outcome is required and must be one of: ${outcomes.join(", ")}`);
      } else if (!outcomes.includes(outcome)) {
        problems.push(`outcome "${outcome}" is not one of: ${outcomes.join(", ")}`);
      }
    }
    const artifacts = Array.isArray(args.artifacts) ? (args.artifacts as unknown[]) : [];
    for (const artifact of artifacts) {
      if (!artifact || typeof (artifact as { type?: unknown }).type !== "string") continue;
      const output = outputs.find((o) => o.type === (artifact as { type: string }).type);
      const content = (artifact as { content?: unknown }).content;
      if (output?.format === "json" && typeof content === "string") {
        try {
          JSON.parse(content);
        } catch {
          problems.push(`artifact "${output.type}" must be valid JSON`);
        }
      }
    }
    return problems;
  }

  /**
   * The declared outputs the factory has not recorded (ADR-0176 §2): the factory is asked, never assumed (rule 19). A
   * draft reported in the payload counts — the control plane records it after the run. A factory that cannot answer is
   * a correction, never an accept.
   */
  private async unrecorded(args: Record<string, unknown>, outputs: readonly Output[]): Promise<string[]> {
    if (!this.outputs || !outputs.length) return [];
    let missing: string[];
    try {
      missing = (await this.outputs.status()).missing;
    } catch (e) {
      return [`the factory could not confirm your published outputs (${(e as Error).message}) — call finish again`];
    }
    const drafted = new Set(reportedArtifacts(args, outputs)?.map((a) => a.type));
    return missing
      .filter((type) => !drafted.has(type))
      .map((type) => `"${type}" is declared but not recorded — publish it with publish_artifact (and repair it if it was refused), then call finish again`);
  }

  private async note(emit: (event: RuntimeEvent) => Promise<void>, content: string): Promise<void> {
    await emit({ seq: 0, role: "note", content, meta: { harness: true } });
  }
}

/** Kept so the exported materializer and the host share one notion of the session layout. */
export type { Materialized };
