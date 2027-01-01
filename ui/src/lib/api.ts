// A typed, read-only client for the control-plane UI API (ADR-0105 §2). It reads item summaries, an item's detail and
// a run's transcript; there is no write, approve, answer or decide call. The base URL comes from FACTORY_UI_API.

/** A check's verdict, the evidence behind a gate's routing decision (mirrors WorkItem.status.lastCheck). */
export interface CheckSummary {
  name: string;
  result: string;
  evidenceRef?: string;
}

/** A reference to another definition by name (mirrors a LocalRef projection). */
export interface RefSummary {
  name: string;
}

/** A synced item's reference in its source (a GitHub issue's id and url). */
export interface ExternalRefSummary {
  id: string;
  url?: string;
}

/** One item's row in the dashboard. */
export interface ItemSummary {
  name: string;
  namespace: string;
  title: string;
  description?: string;
  context?: string;
  phase: string;
  stage: string;
  round: number;
  message: string;
  /** The outcome the previous stage reported, used by a decision gate to route. */
  lastOutcome?: string;
  sourceRef?: RefSummary;
  externalRef?: ExternalRefSummary;
  repositoryRefs?: RefSummary[];
  /** The Workflow that drives the item, so the items list can show a Workflow column. */
  workflowRef?: RefSummary;
  /** The pinned revision, what the source last reported, and whether the source moved on (ADR-0141). */
  revision?: string;
  upstream?: UpstreamState;
  outdated?: boolean;
  /** The repositories opt in to the automatic re-review (ADR-0211). */
  autoRebase?: boolean;
  /** The pull request the item opened and waits on for review feedback (ADR-0161). */
  pullRequest?: PullRequestStatus;
  /** When the item was created (RFC 3339), so the console can show a relative time. */
  createdAt?: string;
  /** When the item's status last changed (RFC 3339; the creation time when never), the board's order (ADR-0212). */
  updatedAt?: string;
  lastCheck?: CheckSummary;
  /** The phase of the item's current stage in its workflow (the board's neutral badge, ADR-0194); absent when unknown. */
  workflowPhase?: string;
  /** The one accountable human (ADR-0220 §2); absent until claimed. */
  owner?: PrincipalSnapshot;
  /** The audited ownership history, oldest first. */
  ownerHistory?: OwnershipChange[];
}

/** A human's identity as the OIDC provider asserted it (ADR-0220 §2): a snapshot, not a User kind. */
export interface PrincipalSnapshot {
  issuer: string;
  subject: string;
  email?: string;
  displayName?: string;
}

/** One audited ownership change on an item (ADR-0220 §2). */
export interface OwnershipChange {
  action: string;
  from?: PrincipalSnapshot;
  to: PrincipalSnapshot;
  actor: string;
  at?: string;
}

/** What the caller may do on an item (ADR-0220 §4). */
export interface PermissionsSummary {
  canWrite: boolean;
}

/** The pull request an item opened (ADR-0161): its number, link, branch, pushed head and last observed state. */
export interface PullRequestStatus {
  number: number;
  url?: string;
  branch?: string;
  head?: string;
  state?: string;
}

/** A run's structured outcome, taken from the (untrusted) finish payload the controller validated. */
export interface RunResultSummary {
  outcome?: string;
  summary?: string;
  questions?: string[];
}

/** One AgentRun of an item; its name is what the UI views a transcript for. */
export interface RunSummary {
  name: string;
  phase: string;
  stage: string;
  step: string;
  agentRef?: RefSummary;
  message?: string;
  result?: RunResultSummary;
  /** When the run was created (RFC 3339), so the console can show a relative time. */
  createdAt?: string;
  exportRef?: string;
  /** The artifact types the run declares, so the stage drawer and the run inspector show them. */
  inputs?: string[];
  outputs?: string[];
  /** The Unit the run implements (ADR-0114); empty for a stage-level run. */
  unit?: string;
  /** For a console ask about a run's output: the run it asks about and the question (ADR-0140 §1). */
  askAbout?: string;
  question?: string;
  /** A restart superseded this run (ADR-0133): history, ignored by the engine. */
  superseded?: boolean;
  /** What the run's export changed (ADR-0153). */
  change?: ChangeSummary;
  /** A retried Unit run's attempt number (ADR-0156). */
  attempt?: number;
  round?: string;
  /** The isolation the run's sandbox got (ADR-0198 §4): its class and the pod's RuntimeClass. */
  isolation?: { class: string; runtimeClass?: string };
}

/** One CheckRun of an item and its evidence. */
export interface CheckRunSummary {
  name: string;
  phase: string;
  check: string;
  /** The module scope a scoped check ran with (ADR-0155). */
  scope?: { mode: string; modules?: string[]; reason: string };
  commit: string;
  result?: string;
  message?: string;
  /** The workflow stage the check ran for, derived from the run whose commit it verifies (empty when unknown). */
  stage?: string;
  /** The command's exit code (-1 when it could not run). */
  exitCode?: number;
  /** The captured (clipped) stdout+stderr. */
  log?: string;
  superseded?: boolean;
}

/** One pinned code state of an item. */
export interface WorkspaceSummary {
  name: string;
  phase: string;
  repository: string;
  baseCommit?: string;
  message?: string;
}

/** A durable human decision at a gate. */
export interface ApprovalSummary {
  name: string;
  phase: string;
  stage: string;
  decision?: string;
  decidedBy?: string;
  superseded?: boolean;
  comment?: string;
  checkedCriteria?: string[];
  criteria?: string[];
  approvers?: string[];
  createdAt?: string;
  /** The approval's effective approval policies and their evaluation (ADR-0180). */
  policyRefs?: string[];
  policyEvaluated?: boolean;
  /** Why the policies are not evaluated yet (a check of the candidate still to finish). */
  policyWaiting?: string;
  policy?: ApprovalPolicyResult;
  policies?: ApprovalPolicyResult[];
}

/** One approval policy's evaluation on an Approval (ADR-0180). */
export interface ApprovalPolicyResult {
  name: string;
  generation?: number;
  mode?: string;
  passed: boolean;
  wouldApprove?: boolean;
  reason?: string;
  signals?: { name: string; result: string; reason?: string }[];
}

/** A durable question blocking an item. */
export interface ClarificationSummary {
  name: string;
  phase: string;
  stage: string;
  questions?: string[];
  answers?: string[];
  superseded?: boolean;
  answeredBy?: string;
  /** A plan's decision sheet and a human's answers (ADR-0139). */
  decisions?: DecisionQuestion[];
  decisionAnswers?: DecisionAnswerValue[];
  createdAt?: string;
}

/** One outbound effect an item enqueued. */
export interface OutboxSummary {
  name: string;
  phase: string;
  action: string;
  externalId?: string;
  attempts: number;
  message?: string;
  /** Why the last delivery attempt failed (redacted). */
  lastError?: string;
  /** What the handler returned on success. */
  result?: Record<string, unknown>;
  /** A restart superseded it (history only). */
  superseded?: boolean;
}

/** One typed artifact of an item (a phase's output, ADR-0113). Superseded artifacts are omitted by the API. */
export interface ArtifactSummary {
  name: string;
  stage: string;
  type: string;
  format: string;
  /** The artifact body; the phase view renders Markdown as prose and JSON/YAML as a code block. */
  content: string;
  /** The run that produced the artifact, when a run did. */
  producedBy?: RefSummary;
  /** When the artifact was recorded (RFC 3339), so the phase view can pick the latest. */
  createdAt?: string;
}

/** One item's summary plus its children and the runs to view transcripts for. */
export interface ItemDetail {
  item: ItemSummary;
  /** The item's workflow and its ordered stage names, so the console renders the steps (ADR-0108 §4). */
  workflow?: WorkflowSummary;
  runs: RunSummary[];
  checks: CheckRunSummary[];
  workspaces: WorkspaceSummary[];
  approvals: ApprovalSummary[];
  clarifications: ClarificationSummary[];
  outbox: OutboxSummary[];
  /** The item's typed artifacts (a phase's main artifact, ADR-0113); superseded ones are omitted. */
  artifacts?: ArtifactSummary[];
  /** The item's inline notes (ADR-0123), shown on the artifact each annotates. */
  feedback?: FeedbackSummary[];
  /** What is running for the item right now, and when silence is a warning (ADR-0152). */
  activity?: ActivitySummary[];
  staleAfterSeconds?: number;
  /** The item's decided plan decisions, newest answer per id (ADR-0149). */
  decisionLedger?: DecisionLedgerEntry[];
  /** Questions asked of the item's agents (ADR-0144). */
  explanations?: ExplanationSummary[];
  /** The item's Units ledger (ADR-0114), derived from its runs, artifacts and checks. */
  units?: UnitProgress;
  /** A compact per-item summary derived from the above (ADR-0082). */
  metrics?: ItemMetrics;
  /** Each workflow stage's derived state, in workflow order (ADR-0133 §3). */
  stages?: StageStateSummary[];
  /** What submitting the item's draft notes will do, when it has any (ADR-0140 §2). */
  feedbackPlan?: FeedbackPlanSummary;
  /** The type of each listed artifact: format, description and JSON Schema (ADR-0137). */
  artifactTypes?: Record<string, ArtifactTypeSummary>;
  /** The item's failed live children and their reasons (ADR-0133 §6). */
  failures?: FailureSummary[];
  /** Whether owner assignment is enabled (false in loopback unauthenticated mode). */
  collaboration?: boolean;
  /** What the caller may do on the item (ADR-0220 §4). */
  permissions?: PermissionsSummary;
  /** The authenticated caller (absent in loopback mode). */
  principal?: PrincipalSnapshot;
  /** The item's recovery budget, history, last human stop and newest stall (ADR-0178). */
  recovery?: RecoverySummary;
}

/** One automatic recovery action the engine took (ADR-0178). */
export interface RecoveryEntrySummary {
  run?: string;
  stage?: string;
  step?: string;
  unit?: string;
  attempt?: number;
  class: string;
  reason?: string;
  action?: string;
  at?: string;
}

/** The stop that last blocked the item for a human: class, reason and resuming action (ADR-0178). */
export interface RecoveryStopSummary {
  class: string;
  reason?: string;
  action?: string;
  at?: string;
}

/** The newest stall the engine detected and handled (ADR-0178). */
export interface StallSummary {
  reason: string;
  class: string;
  action?: string;
  at?: string;
}

/** The item's recovery budget, history, last human stop and newest stall (ADR-0178). */
export interface RecoverySummary {
  used: number;
  history?: RecoveryEntrySummary[];
  lastStop?: RecoveryStopSummary;
  stall?: StallSummary;
}

/** One inline note a human left on an artifact version (ADR-0123). */
export interface FeedbackSummary {
  name: string;
  /** The Artifact the note annotates. */
  target: string;
  run?: string;
  agent?: string;
  stage?: string;
  step?: string;
  /** The passage the human selected. */
  quote?: string;
  comment: string;
  author?: string;
  submitted: boolean;
  /** draft, submitted or addressed (a succeeded, live run received it) — ADR-0140 §3. */
  state?: "draft" | "submitted" | "addressed";
  batch?: string;
  createdAt?: string;
}

/** What submitting an item's draft notes will do (ADR-0140 §2). */
export interface FeedbackPlanSummary {
  drafts: number;
  action: "reject" | "restart";
  gate?: string;
  approval?: string;
  stage: string;
  step?: string;
  summary: string;
}

/** One readiness check of a Unit and its outcome (ADR-0114). */
export interface UnitCheckSummary {
  id: string;
  outcome?: string;
}

/** One Unit of the item's manifest and its derived progress (ADR-0114). */
export interface UnitManualSummary {
  id: string;
  reviewFocus: string;
}

/** What a run's export changed: counts and paths, never content (ADR-0153). */
export interface ChangeSummary {
  files: number;
  added: number;
  deleted: number;
  paths?: string[];
}

export interface UnitSummary {
  id: string;
  title: string;
  dependsOn?: string[];
  criteria?: string[];
  /** pending, implementing, checking, ready or blocked. */
  state: string;
  checks?: UnitCheckSummary[];
  diagnostics?: string[];
  /** Human-verified obligations: verified at code review and in the PR (ADR-0153). */
  manual?: UnitManualSummary[];
  /** What the Unit's latest attempt changed (ADR-0153). */
  change?: ChangeSummary;
  /** The Unit's current attempt, its bound and the failing check of the latest attempt (ADR-0156). */
  attempt?: number;
  maxAttempts?: number;
  failedCheck?: string;
}

/** The item's Units ledger (ADR-0114), or disabled when the item has produced no manifest. */
export interface UnitProgress {
  enabled: boolean;
  manifestType?: string;
  units: UnitSummary[];
  ready: number;
  total: number;
  /** Set when the manifest exists but is invalid. */
  error?: string;
}

/** A compact per-item summary derived from what the UI API returns (ADR-0082). */
export interface ItemMetrics {
  runs: number;
  succeeded: number;
  failed: number;
  checks: number;
  artifacts: number;
  stages: number;
  /** The span from the first to the last run in milliseconds (0 when fewer than two runs). */
  durationMs?: number;
}

/** One phase of a workflow: its name and its ordered stage names (ADR-0112 §1). */
export interface WorkflowPhaseSummary {
  name: string;
  stages: string[];
}

/** The item's workflow: its name, its ordered stage names (flat), its phases and its gates (ADR-0108 §4, ADR-0112, ADR-0117 §5). */
export interface WorkflowSummary {
  name: string;
  stages: string[];
  phases: WorkflowPhaseSummary[];
  /** Each stage's gate: its type, review criteria and approvers (ADR-0117 §5). */
  gates?: GateSummary[];
}

/** One stage's gate: its type, review criteria and approvers (ADR-0117 §5). */
export interface GateSummary {
  stage: string;
  type: string;
  criteria?: string[];
  approvers?: string[];
  /** Where approve / reject send the item: a stage, or absent for the end of the workflow (ADR-0135). */
  onApprove?: string;
  onReject?: string;
  /** The artifact types the gate covers: what the human reviews. */
  reviews?: string[];
  /** The approval policies the gate references (ADR-0180). */
  policyRefs?: string[];
}

/** One recorded interaction. */
export interface TranscriptEntry {
  seq: number;
  role: string;
  content: string;
  /** When the entry was recorded (RFC 3339), when known (ADR-0152). */
  at?: string;
}

/** A run's record: the factory-observed entries and the runtime-reported events, kept separate (ADR-0080 §8). */
export interface Transcript {
  run: string;
  observed: TranscriptEntry[];
  reported: TranscriptEntry[];
}

/** The UI API's base URL; the dashboard reads it from FACTORY_UI_API. */
export const UI_API_BASE = process.env.FACTORY_UI_API ?? "http://127.0.0.1:8083";

/** The UI API answered with a non-2xx status. `status` is the upstream code and the message is the upstream body when
 * it carried one, so a caller can show why something failed instead of a bare code. */
export class ApiError extends Error {
  readonly status: number;

  constructor(status: number, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

/** errorMessage reads a short, readable message from an error response: the plain text, or a JSON body's `error` /
 * `message` (the control plane answers either). It never throws, so an unreadable body still yields the fallback. */
async function errorMessage(res: Response, fallback: string): Promise<string> {
  try {
    const text = (await res.text()).trim();
    if (!text) return fallback;
    try {
      const parsed = JSON.parse(text) as { error?: unknown; message?: unknown };
      const named = typeof parsed.error === "string" ? parsed.error : typeof parsed.message === "string" ? parsed.message : "";
      if (named) return named;
    } catch {
      // Not JSON: the text itself is the message.
    }
    return text.length > 300 ? `${text.slice(0, 300)}…` : text;
  } catch {
    return fallback;
  }
}

async function getJSON<T>(path: string, base: string): Promise<T> {
  const res = await fetch(`${base}${path}`, { cache: "no-store" });
  if (!res.ok) {
    throw new ApiError(res.status, await errorMessage(res, `GET ${path} -> ${res.status}`));
  }
  return (await res.json()) as T;
}

/** Lists every work item in the UI API's namespace. */
export function getItems(base: string = UI_API_BASE): Promise<ItemSummary[]> {
  return getJSON<ItemSummary[]>("/api/v1/workitems", base);
}

/** Returns one item's detail with its children. */
export function getItem(name: string, base: string = UI_API_BASE): Promise<ItemDetail> {
  return getJSON<ItemDetail>(`/api/v1/workitems/${encodeURIComponent(name)}`, base);
}

/** Returns a run's transcript. */
export function getTranscript(run: string, base: string = UI_API_BASE): Promise<Transcript> {
  return getJSON<Transcript>(`/api/v1/transcripts/${encodeURIComponent(run)}`, base);
}

/** One CRD the console can browse (ADR-0130 §2): its kind, plural, scope and count in the namespace. */
export interface BrowsableKind {
  kind: string;
  plural: string;
  scope: "runtime" | "definition" | "integration";
  count: number;
}

/** A resource as the read-only browser returns it (an unstructured object; `metadata.managedFields` is stripped). */
export interface ResourceDoc {
  apiVersion: string;
  kind: string;
  metadata: {
    name: string;
    namespace?: string;
    creationTimestamp?: string;
    resourceVersion?: string;
    labels?: Record<string, string>;
    ownerReferences?: { kind: string; name: string }[];
  };
  spec?: Record<string, unknown>;
  status?: Record<string, unknown>;
}

/** Lists the browsable kinds and their counts, so the navbar shows a live badge per kind. */
export function getBrowsableKinds(base: string = UI_API_BASE): Promise<BrowsableKind[]> {
  return getJSON<BrowsableKind[]>("/api/v1/resources", base);
}

/** Lists one kind's resources (sorted by the API), so the resource browser renders a stable table. */
export function getResources(plural: string, base: string = UI_API_BASE): Promise<ResourceDoc[]> {
  return getJSON<ResourceDoc[]>(`/api/v1/resources/${encodeURIComponent(plural)}`, base);
}

/** Returns one resource as an unstructured document. */
export function getResource(plural: string, name: string, base: string = UI_API_BASE): Promise<ResourceDoc> {
  return getJSON<ResourceDoc>(`/api/v1/resources/${encodeURIComponent(plural)}/${encodeURIComponent(name)}`, base);
}

/** A note a human submits on an artifact (ADR-0123). */
export interface FeedbackInput {
  artifact: string;
  quote?: string;
  comment: string;
  author?: string;
}

/**
 * Submits an inline note on an artifact through the console's same-origin write seam (`/api/ui/...`), which forwards
 * the POST to the control-plane UI listener server-side (ADR-0123 §3). The browser never reaches the UI API directly.
 */
export async function postFeedback(item: string, input: FeedbackInput): Promise<FeedbackSummary> {
  const res = await fetch(`/api/ui/api/v1/workitems/${encodeURIComponent(item)}/feedback`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(input),
  });
  if (!res.ok) {
    throw new ApiError(res.status, await errorMessage(res, `POST feedback -> ${res.status}`));
  }
  return (await res.json()) as FeedbackSummary;
}

/** One offered workflow or repository in the New item form (ADR-0130 §3). */
export interface NewItemChoice {
  name: string;
}

/** The defaults a new item starts from: the `manual` Source's spec.defaults (ADR-0130 §3). */
export interface NewItemDefaults {
  workflow?: string;
  repositories: string[];
}

/** The New item form's data: the offered workflows, the repositories and the manual source's defaults (ADR-0130 §3). */
export interface NewItemOptions {
  workflows: NewItemChoice[];
  repositories: NewItemChoice[];
  defaults: NewItemDefaults;
}

/** The spec-only fields the console's New item form submits (ADR-0130 §3). */
export interface NewItemInput {
  title: string;
  description?: string;
  context?: string;
  workflowRef?: string;
  repositoryRefs?: string[];
  revision?: string;
}

/** Reads the New item form's options (offered workflows, repositories and defaults) from the UI API (ADR-0130 §3). */
export function getNewItemOptions(base: string = UI_API_BASE): Promise<NewItemOptions> {
  return getJSON<NewItemOptions>("/api/v1/new-item-options", base);
}

/** The result of a source sync: how many WorkItems were created and updated (ADR-0131). */
export interface SyncResult {
  created: number;
  updated: number;
}

/**
 * Triggers a source sync through the console's same-origin write seam (`/api/ui/...`), which forwards the POST to the
 * control-plane UI listener server-side (ADR-0131). The sync pulls the source's items into new WorkItems; it never
 * approves, decides or moves an existing item. The browser never reaches the UI API directly.
 */
export async function syncSource(name: string): Promise<SyncResult> {
  const res = await fetch(`/api/ui/api/v1/sources/${encodeURIComponent(name)}/sync`, { method: "POST" });
  if (!res.ok) {
    throw new ApiError(res.status, await errorMessage(res, `POST sync -> ${res.status}`));
  }
  return (await res.json()) as SyncResult;
}

/**
 * Creates a WorkItem spec through the console's same-origin write seam (`/api/ui/...`), which forwards the POST to the
 * control-plane UI listener server-side (ADR-0130 §3). A rejected create surfaces the control plane's message, so the
 * form can show it inline. The browser never reaches the UI API directly.
 */
export async function createWorkItem(input: NewItemInput): Promise<ItemSummary> {
  const res = await fetch("/api/ui/api/v1/workitems", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(input),
  });
  if (!res.ok) {
    throw new ApiError(res.status, await errorMessage(res, `POST workitems -> ${res.status}`));
  }
  return (await res.json()) as ItemSummary;
}

/** A stage's state as the phase → stages view shows it (ADR-0133 §3). */
export type StageStateName = "pending" | "active" | "waiting-at-gate" | "done" | "failed" | "superseded";

/** One step of a stage and its latest live run. */
export interface StepStateSummary {
  name: string;
  agent?: string;
  run?: string;
  phase?: string;
  outcome?: string;
  /** A fan-out step's parallel branches (ADR-0170 §6). */
  branches?: BranchStateSummary[];
}

/** One branch of a fan-out step: its newest live run, state, finding count and failure reason (ADR-0170 §6). */
export interface BranchStateSummary {
  name: string;
  agent?: string;
  run?: string;
  phase?: string;
  findings?: number;
  message?: string;
  /** An each-family branch's runs of its newest round, one per model family (ADR-0207). */
  runs?: BranchRunSummary[];
}

/** One model family's run of an each-family fan-out branch (ADR-0207). */
export interface BranchRunSummary {
  family: string;
  run: string;
  phase?: string;
  findings?: number;
  message?: string;
}

/** One workflow stage's derived state (ADR-0133 §3). */
export interface StageStateSummary {
  name: string;
  phase: string;
  state: StageStateName;
  gateType?: string;
  gateState?: string;
  steps: StepStateSummary[];
  /** The stage's loop: its signal, bound and the redos used (ADR-0156). */
  loop?: { signal: string; maxAttempts: number; used: number };
  /** A run of the stage read an older version of the item's intent (ADR-0175); derived by the UI API. */
  intentChanged?: boolean;
}

/** The restart route's answer: the server-generated restart id (ADR-0133). */
export interface RestartResult {
  id: string;
  stage?: string;
}

/**
 * Requests a restart of a work item from a stage (empty: the first stage) through the console's same-origin write seam
 * (`/api/ui/...`), which forwards the POST to the control-plane UI listener (ADR-0133). It writes only the item's
 * `spec.restart`; the engine handles it.
 */
export interface RetryResult {
  id: string;
  unit?: string;
  step?: string;
}

/**
 * Requests a retry of one Unit (and its downstream Units) or one failed step (ADR-0178 §2) through the same-origin
 * write seam (`/api/ui/api/v1/workitems/{name}/retry`); the route writes only `spec.retry` and the engine handles it.
 */
export async function retryItem(name: string, target: { unit?: string; step?: string }): Promise<RetryResult> {
  const res = await fetch(`/api/ui/api/v1/workitems/${encodeURIComponent(name)}/retry`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(target),
  });
  if (!res.ok) {
    throw new ApiError(res.status, await errorMessage(res, `POST retry -> ${res.status}`));
  }
  return (await res.json()) as RetryResult;
}

export async function restartItem(name: string, stage?: string, step?: string): Promise<RestartResult> {
  const res = await fetch(`/api/ui/api/v1/workitems/${encodeURIComponent(name)}/restart`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(stage ? (step ? { stage, step } : { stage }) : {}),
  });
  if (!res.ok) {
    throw new ApiError(res.status, await errorMessage(res, `POST restart -> ${res.status}`));
  }
  return (await res.json()) as RestartResult;
}

/** A failed child of an item and its reason (ADR-0133 §6); `stage` is absent for a Workspace. */
export interface FailureSummary {
  kind: string;
  name: string;
  stage?: string;
  message: string;
}

/** The console's principal until auth exists (ADR-0135 §4). */
export const CONSOLE_PRINCIPAL = "console (unauthenticated)";

async function postJSON(path: string, body: unknown): Promise<unknown> {
  const res = await fetch(path, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) {
    throw new ApiError(res.status, await errorMessage(res, `POST ${path} -> ${res.status}`));
  }
  return res.json();
}

/** Decides an Approval through the same-origin write seam (ADR-0135); a reject requires a reason. */
export function decideApproval(
  name: string,
  decision: "approve" | "reject",
  reason: string | undefined,
  criteria: string[],
): Promise<unknown> {
  return postJSON(`/api/ui/api/v1/approvals/${encodeURIComponent(name)}/decision`, { decision, reason, criteria });
}

/** Answers a Clarification (one non-empty answer per question) through the same-origin write seam (ADR-0135). */
export function answerClarification(name: string, answers: string[]): Promise<unknown> {
  return postJSON(`/api/ui/api/v1/clarifications/${encodeURIComponent(name)}/answers`, { answers });
}

/** The read-only view of an ArtifactType the console renders with (ADR-0137). */
export interface ArtifactTypeSummary {
  format: string;
  description?: string;
  schema?: unknown;
  /** The type belongs to the item's design (ADR-0177); the Plan & Design tab shows it (ADR-0190). */
  exportDesign?: boolean;
}

/** One decision of a plan's decision sheet (ADR-0139). */
export interface DecisionQuestion {
  id: string;
  question: string;
  options: string[];
  recommendation?: string;
  rationale?: string;
  required?: boolean;
}

/** A human's answer to one decision: one of its options, or "other" with a note. */
export interface DecisionAnswerValue {
  decisionId: string;
  choice?: string;
  note?: string;
}

/** Answers a decision sheet through the same-origin write seam (ADR-0139). */
export function answerDecisions(name: string, answers: DecisionAnswerValue[]): Promise<unknown> {
  return postJSON(`/api/ui/api/v1/clarifications/${encodeURIComponent(name)}/answers`, { answers });
}

async function postOrThrow(path: string, body: unknown, via?: "rivet"): Promise<Response> {
  // `via: "rivet"` marks a write the assistant prepared and the human confirmed (ADR-0142 §4).
  const headers: Record<string, string> = { "content-type": "application/json", ...(via ? { "x-factory-via": via } : {}) };
  const res = await fetch(path, { method: "POST", headers, body: JSON.stringify(body) });
  if (!res.ok) {
    throw new ApiError(res.status, await errorMessage(res, `POST ${path} -> ${res.status}`));
  }
  return res;
}

/** Creates a draft note on a selected passage (ADR-0140 §1). */
export async function createDraft(item: string, input: { artifact: string; quote: string; comment: string }, via?: "rivet"): Promise<FeedbackSummary> {
  const res = await postOrThrow(`/api/ui/api/v1/workitems/${encodeURIComponent(item)}/feedback`, { ...input, draft: true }, via);
  return (await res.json()) as FeedbackSummary;
}

/** Edits or deletes a draft note (drafts only). */
export async function changeDraft(name: string, action: "edit" | "delete", comment?: string): Promise<void> {
  await postOrThrow(`/api/ui/api/v1/feedback/${encodeURIComponent(name)}/${action}`, comment !== undefined ? { comment } : {});
}

/** Submits the item's drafts as one batch (ADR-0140 §2). */
export async function submitDrafts(item: string, via?: "rivet"): Promise<FeedbackPlanSummary> {
  const res = await postOrThrow(`/api/ui/api/v1/workitems/${encodeURIComponent(item)}/feedback/submit`, {}, via);
  return (await res.json()) as FeedbackPlanSummary;
}

/** One question asked of an agent about its run and the answer (ADR-0144 §3). */
export interface ExplanationSummary {
  name: string;
  run: string;
  agent: string;
  question: string;
  quote?: string;
  answer?: string;
  phase?: string;
  message?: string;
  askedBy?: string;
  via: string;
  thread?: string;
  createdAt?: string;
  answeredAt?: string;
}

/** Asks the agent that produced a passage (ADR-0144 §4): the answer streams through `onText`; read-only. */
export async function explainPassage(
  input: { workItem: string; run: string; quote?: string; question: string; thread?: string },
  onText: (soFar: string) => void,
): Promise<{ explanation: string; agent: string; run: string; answer: string }> {
  const res = await fetch("/api/explain", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify(input) });
  if (!res.ok || !res.body) throw new ApiError(res.status, await errorMessage(res, `ask -> ${res.status}`));
  const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
  let answer = "";
  for (;;) {
    const { value, done } = await reader.read();
    if (done) break;
    answer += value;
    onText(answer);
  }
  return { explanation: res.headers.get("x-explanation") ?? "", agent: res.headers.get("x-agent") ?? "", run: res.headers.get("x-run") ?? input.run, answer };
}

/** What the source last reported for an item (ADR-0141). */
export interface UpstreamState {
  revision?: string;
  updatedAt?: string;
  observedAt?: string;
}

/** Re-fetches one item from its source (ADR-0141 §2); the pinned revision never moves. */
export async function refreshFromSource(item: string): Promise<{ revision: string; latest?: UpstreamState; changed: boolean }> {
  const res = await postOrThrow(`/api/ui/api/v1/workitems/${encodeURIComponent(item)}/refresh`, {});
  return (await res.json()) as { revision: string; latest?: UpstreamState; changed: boolean };
}

/** Re-pins the item at the source's latest revision and restarts it from its first stage (ADR-0141 §3). */
export async function reReviewAtLatest(item: string): Promise<{ from: string; to: string }> {
  const res = await postOrThrow(`/api/ui/api/v1/workitems/${encodeURIComponent(item)}/rebase`, {});
  return (await res.json()) as { from: string; to: string };
}

/** compareURL is the GitHub compare view between two revisions of a pull request's repository, when derivable. */
export function compareURL(prURL: string | undefined, from: string, to: string): string | undefined {
  const m = prURL ? /^(https:\/\/[^/]+\/[^/]+\/[^/]+)\/pull\/\d+/.exec(prURL) : null;
  return m ? `${m[1]}/compare/${from}...${to}` : undefined;
}

/** Reads an item's detail through the same-origin read proxy (client side). */
export async function fetchItem(item: string): Promise<ItemDetail> {
  const res = await fetch(`/api/ui/api/v1/workitems/${encodeURIComponent(item)}`, { cache: "no-store" });
  if (!res.ok) throw new ApiError(res.status, await errorMessage(res, `GET item -> ${res.status}`));
  return (await res.json()) as ItemDetail;
}

/** One decided plan decision (ADR-0149 §1). */
export interface DecisionLedgerEntry {
  id: string;
  question: string;
  choice: string;
  note?: string;
  by?: string;
  at?: string;
  clarification: string;
}

/** A plan's record of a decided decision and where it applies it (ADR-0149 §2). */
export interface ResolvedDecision {
  id: string;
  question: string;
  choice: string;
  note?: string;
  appliedIn?: string;
}

/** One thing running (or queued) for an item right now (ADR-0152). */
export interface ActivitySummary {
  kind: "run" | "check";
  name: string;
  agent?: string;
  stage?: string;
  step?: string;
  unit?: string;
  check?: string;
  phase: string;
  startedAt?: string;
  modelCalls?: number;
  /** A scoped check's scope, e.g. "changed [spectre]" (ADR-0155). */
  scope?: string;
  lastAt?: string;
  last?: string;
  /** A retried Unit run's attempt number (ADR-0156). */
  attempt?: number;
}

/** A page of a running check's live output (ADR-0152). */
export interface CheckLogPage {
  name: string;
  phase: string;
  entries: TranscriptEntry[];
  next: number;
  done: boolean;
}

/** Reads a check's live output after a sequence number, through the same-origin read proxy. */
export async function fetchCheckLog(name: string, after = 0): Promise<CheckLogPage> {
  const res = await fetch(`/api/ui/api/v1/checkruns/${encodeURIComponent(name)}/log?after=${after}`, { cache: "no-store" });
  if (!res.ok) throw new ApiError(res.status, await errorMessage(res, `GET check log -> ${res.status}`));
  return (await res.json()) as CheckLogPage;
}
