import type { Export, RunResult, RunSpec, RuntimeEvent, Secrets } from "../session/port.ts";

/**
 * A runner executes one run's agent loop inside a sandbox and reports as it goes. The OpenCode host (extracted from
 * the v1 reference and reshaped) is one implementation; the factory's own tool loop is another.
 */
export interface Runner {
  /** e.g. "opencode" or "tool-loop". */
  readonly backend: string;
  run(spec: RunSpec, secrets: Secrets, report: RunReporter, context: RunContext): Promise<RunResult>;
}

/**
 * Where a run executes. The session owns the sandbox; the runner works in the session's directory, where it
 * materializes the delivered agent, skills and inputs as OpenCode configuration (ADR-0118 §8) and starts OpenCode
 * with that directory as its working directory. The runner has no authority over the session.
 */
export interface RunContext {
  /** The session directory: OpenCode's working directory, holding `.opencode/` and the input directory. */
  directory: string;
  /** OpenCode's own state directory (a cache; the transcript is the record). Defaults to `<directory>/.opencode-state`. */
  dataDir?: string;
}

/**
 * How a runner reports events — reported, untrusted data the control plane consumes. The run's export is not reported
 * here: it is a git bundle the runner writes into the session directory, which the control plane pulls (ADR-0080 §13).
 */
export interface RunReporter {
  event(event: RuntimeEvent): Promise<void>;
}

/**
 * Produces the run's export — a git bundle of the code the run produced — or `undefined` when there is nothing to
 * export. The host calls it once the run has succeeded and reports what it returns; the control plane ingests the
 * bundle (ADR-0080 §13). It has no authority: it only writes a bundle the control plane reads (rule 19).
 */
export interface Exporter {
  export(directory: string): Promise<Export | undefined>;
}
