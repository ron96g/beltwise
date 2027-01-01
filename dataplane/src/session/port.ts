/**
 * The data plane's side of the boundary (ADR-0099, ADR-0080). The control plane pushes lifecycle commands and run
 * starts; it pulls events, the result and the export. The data plane has no authority: it never writes status and
 * never holds a long-lived secret. The wire contract is in ../../contracts/runtime-session.md.
 */

export const RUNTIME_PROTOCOL = 1;

export interface Seed {
  repository: string;
  commit: string;
}

/** The resolved sandbox profile a session applies (ADR-0116 §3). The control plane resolves it and delivers it here,
 *  so the data plane applies a resource rather than reading a definition (rules 19, 22). It is not lossy: it carries
 *  every field of the resolved definition. The data plane currently applies `env` (and, later, `tools`, `network` and
 *  `filesystem`). */
export interface SandboxProfile {
  /** The SandboxProfile definition's name. */
  name?: string;
  image?: string;
  /** Bounds the sandbox's CPU, memory, processes and time. */
  resources?: SandboxResources;
  /** Plain values set for every command (never secrets; ADR-0033). */
  env?: Record<string, string>;
  tools?: SandboxTool[];
  network?: SandboxNetwork;
  filesystem?: SandboxFilesystem;
  user?: string;
  /** The isolation class the pods run under (ADR-0198): gvisor (default), kata, runc. */
  isolation?: { class: string; runtimeClassName?: string };
  /** The reviewed profile accepts a runtime that cannot provide its isolation. */
  acceptWeakerIsolation?: boolean;
  /** Persistent caches the sandbox mounts (ADR-0151): the env var is set to the cache's path. */
  caches?: { name: string; env: string }[];
}

export interface SandboxResources {
  cpu?: string;
  memory?: string;
  pids?: number;
  timeout?: string;
}

export interface SandboxTool {
  name: string;
  provides?: string;
  viaType?: string;
  /** The provisioner-specific payload, a JSON object (never a base64 string). */
  with?: Record<string, unknown>;
}

export interface SandboxNetwork {
  mode?: string;
  allow?: string[];
}

export interface SandboxFilesystem {
  workspace?: string;
  rootReadOnly?: boolean;
  tmpfs?: string[];
}

export interface SessionSpec {
  namespace: string;
  workItem: string;
  seeds: Seed[];
  /** The resolved SandboxProfile to apply; absent when the repository names none. */
  profile?: SandboxProfile;
  /** Toolchain needs of the item's repositories. */
  tools: string[];
}

export type SessionStatus = "Preparing" | "Ready" | "Suspended" | "Failed";

export interface Task {
  /** The task the run executes. The system prompt is the agent's body (`agent.system`), ADR-0118 §8. */
  user: string;
}

/** The OpenCode agent the run selects (ADR-0118 §8). The data plane materializes it as `.opencode/agents/<id>.md` so
 *  OpenCode discovers it natively; the factory sets `mode`, `steps` and the allowed `tools`. */
export interface Agent {
  /** The agent's id (its metadata.name). */
  id: string;
  /** The agent's system prompt — the Agent CR's body. */
  system: string;
  mode?: "primary" | "subagent" | "all";
  steps?: number;
  /** The tool names the agent may use (its declared tools, narrowed by the factory). */
  tools?: string[];
}

/** A factory skill delivered to the run (ADR-0118 §8). The data plane writes `.opencode/skills/<id>/SKILL.md`; OpenCode
 *  advertises only the `description` and loads `instructions` just in time via the `skill` tool. */
export interface Skill {
  id: string;
  description?: string;
  instructions: string;
}

/** A stage input artifact delivered to the run (ADR-0118 §8). The data plane writes it as a file and lists it in a
 *  short index; the run's prompt carries only the index, never the content. */
export interface Input {
  type: string;
  /** Distinguishes several inputs of one type (a fan-out judge's branch outputs, ADR-0170 §1); names the file. */
  name?: string;
  description?: string;
  content: string;
}

export interface ModelEndpoint {
  baseUrl: string;
  name?: string;
}

export interface ToolEndpoint {
  /** A direct MCP endpoint base for non-sandbox callers. Inside the sandbox the factory's MCP server is reached over the
   *  control unix socket, whose path the backend mounts and passes in `FACTORY_SOCKET` — not in the job (ADR-0119 §6). */
  baseUrl: string;
}

/** An artifact type a run must produce, with its JSON Schema so the agent is told the required shape (ADR-0113 §5). */
export interface Output {
  type: string;
  format: string;
  /** The raw JSON Schema document; absent when the type declares none. */
  schema?: unknown;
  /** A markdown type's content contract as sentences (ADR-0146): required Mermaid diagrams and sections. */
  requirements?: string[];
}

/** The job a run executes. */
export interface RunSpec {
  protocol: number;
  namespace: string;
  /** Deterministic run name. */
  run: string;
  task: Task;
  maxSteps: number;
  ttlSeconds: number;
  model: ModelEndpoint;
  tools: ToolEndpoint;
  /** The OpenCode agent the run selects (ADR-0118 §8). */
  agent: Agent;
  /**
   * The subagents the run's agent may launch (ADR-0118 §6). Each is materialized as `.opencode/agents/<id>.md` with
   * `mode: subagent`, so the primary can delegate exploratory work to a fresh child session and only its report returns.
   */
  subagents?: Agent[];
  /** Factory skills delivered to the run (ADR-0118 §8). */
  skills?: Skill[];
  /** The stage's input artifacts, delivered as files (ADR-0118 §8). */
  inputs?: Input[];
  /**
   * The item's Repository CR names (ADR-0114 §3), so the agent can name the right repository in a readiness-check
   * identity instead of inventing one. Materialized as a file and named in the run's prompt (ADR-0121 §2).
   */
  repositories?: string[];
  /** The Unit id the run implements; absent when the run is not a Unit attempt (ADR-0114 §2). */
  unit?: string;
  /** The run may not change the code (a fan-out branch, ADR-0170 §2): its agents get no editing or shell tools. */
  readOnly?: boolean;
  /** Artifact types the run must produce, with their schemas (ADR-0113 §5). */
  outputs?: Output[];
  /**
   * The step's declared outcomes (ADR-0117 §3). When present, the run's `finish` must report one of them, so a step
   * that declares outcomes never completes with an invented verdict.
   */
  outcomes?: string[];
}

/** Delivered out of band; never serialized into the job. */
export interface Secrets {
  modelToken: string;
  toolToken: string;
}

export type RunStatus = "succeeded" | "failed";

/** What a finished run reports. `finish` is raw and UNTRUSTED. */
export interface RunResult {
  status: RunStatus;
  /**
   * Why a failed run failed (ADR-0178): `infrastructure` (the sandbox, backend or a provider failed — retry the same
   * attempt) or `agent` (the agent did not deliver — a new attempt). Absent is treated as `agent` by the control plane.
   */
  failureClass?: "infrastructure" | "agent";
  finish?: unknown;
  /**
   * The structured outcome the run reported in its accepted `finish` payload (e.g. `accept`, `pass`, `fail`). Absent
   * when the model reported none. The control plane records it as `AgentRun.status.result.outcome`, which a `decision`
   * or step gate routes on (ADR-0117 §3/§4); a step that declares outcomes but reports none stays a visible failure.
   */
  outcome?: string;
  message?: string;
  usage?: { steps: number; tokens?: number };
  /**
   * Artifacts the run produced, as untrusted drafts the control plane validates and records (ADR-0113). `type` names
   * an ArtifactType; `format` is `markdown` | `json` | `yaml` | `git-ref`; `content` is the body. The control plane
   * rejects a `json` artifact that does not conform to its type's JSON Schema.
   */
  artifacts?: { type: string; format: string; content: string }[];
}

/** An untrusted, runtime-reported transcript event. */
export interface RuntimeEvent {
  seq: number;
  role: string;
  content: string;
  meta?: Record<string, unknown>;
}

/** A git bundle the factory ingests into a bare mirror (ADR-0080 §13). */
export interface Export {
  path: string;
  ref: string;
}

export interface Run {
  /** Non-blocking: the current result and whether the run has finished. */
  poll(): Promise<{ result: RunResult; done: boolean }>;
  events(afterSeq?: number): Promise<RuntimeEvent[]>;
  export(): Promise<Export>;
  cancel(): Promise<void>;
}

/** A per-item session: long-lived and suspendable. */
export interface Session {
  status(): Promise<SessionStatus>;
  startRun(spec: RunSpec, secrets: Secrets): Promise<Run>;
  suspend(): Promise<void>;
  resume(): Promise<void>;
  dispose(): Promise<void>;
}

/** Provisions a session for an item. Implemented by the bwrap/kubernetes backends; faked in tests. */
export interface SessionProvider {
  create(spec: SessionSpec): Promise<Session>;
}
