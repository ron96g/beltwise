// A hermetic stub of the control-plane UI API plus the model proxy (ADR-0109 §2). It serves the read-only JSON the
// console consumes, so the browser acceptance suite needs no cluster, control plane or model. It is started by
// `playwright.config.ts`'s `webServer` on a fixed port and the Next app is pointed at it with `FACTORY_UI_API`.
//
// It also answers the two surfaces the assistant needs so a browser can prove the chat streams through the route
// (AC-M8-2): `POST /api/v1/chat/sessions` (the scoped chat token) and `POST /chat/completions` (the OpenAI-compatible
// streaming proxy).

import { createServer } from "node:http";

const PORT = Number(process.env.STUB_API_PORT ?? 3199);

// One multi-phase workflow, so the item view renders a clickable phase row (AC-M13-2) and the ordered stages (AC-M9-3).
const WORKFLOW = {
  name: "factory",
  stages: ["classify", "triage", "design", "implement", "code-review", "finish"],
  phases: [
    { name: "inception", stages: ["classify", "triage"] },
    { name: "construction", stages: ["design", "implement"] },
    { name: "verification", stages: ["code-review"] },
    { name: "ship", stages: ["finish"] },
  ],
  gates: [
    { stage: "design", type: "human-approval", criteria: ["The design addresses the intent"], approvers: ["maintainer"] },
    { stage: "code-review", type: "check", criteria: ["The unit tests pass"] },
  ],
};

// The planning workflow (AC-M14-4): a planner stage, then a plan approval gate.
const PLAN_WORKFLOW = {
  name: "factory-plan",
  stages: ["plan", "implement"],
  phases: [
    { name: "planning", stages: ["plan"] },
    { name: "construction", stages: ["implement"] },
  ],
  gates: [
    { stage: "plan", type: "human-approval", criteria: ["The plan covers the intent", "The risks are stated"], approvers: ["maintainer"] },
  ],
};

// The New item form's options (ADR-0130 §3): the offered workflows (an internal one is never offered), the repositories
// and the manual source's defaults. The list deliberately omits the internal `factory-retrospective` workflow.
const NEW_ITEM_OPTIONS = {
  workflows: [{ name: "factory" }, { name: "story-refinement" }],
  repositories: [{ name: "repo-a" }],
  defaults: { workflow: "factory", repositories: ["repo-a"] },
};

// Three items: one Done (a finished run), one AwaitingApproval (a human gate) with a child of every kind so every panel
// renders (AC-M7-1, AC-M7-2), and one mid-workflow item with several phases so the phase view can be exercised
// (AC-M13-1..3).
const ITEMS = [
  {
    name: "demo-item",
    namespace: "default",
    title: "Demo item (runs to Done)",
    phase: "Done",
    stage: "finish",
    round: 1,
    message: "workflow finished",
    sourceRef: { name: "github" },
    workflowRef: { name: "factory" },
    externalRef: { id: "1", url: "https://example.test/issues/1" },
    repositoryRefs: [{ name: "repo-a" }],
    createdAt: "2026-11-28T09:00:00Z",
    description: "# Demo item\n\nA finished item.",
  },
  {
    name: "gated-item",
    namespace: "default",
    title: "Gated item (waits for approval)",
    phase: "AwaitingApproval",
    stage: "design",
    round: 1,
    message: "waiting for a human decision",
    workflowPhase: "construction",
    lastCheck: { name: "unit-tests", result: "pass", evidenceRef: "gated-item-design-r1" },
    sourceRef: { name: "github" },
    workflowRef: { name: "factory" },
    externalRef: { id: "2", url: "https://example.test/issues/2" },
    repositoryRefs: [{ name: "repo-a" }],
    createdAt: "2026-11-28T09:30:00Z",
    description: "# Gated item\n\nWaiting on a human.",
    context: "The team uses the Rover CLI.",
  },
  {
    name: "phase-item",
    namespace: "default",
    title: "Phase item (multi-phase)",
    phase: "Running",
    stage: "code-review",
    workflowPhase: "verification",
    round: 1,
    // A long message (AC-M41-1/4): the list shows its first clause on one line and the full text on hover.
    message:
      "verifying the change: mirror /var/lib/factory/mirrors/telekom/controlplane.git could not fetch refs/factory/phase-item-implement-r3 for run phase-item-verify-code-review-r1 (exit status 128) after 3 attempts; the workspace stays at the previous candidate",
    lastCheck: { name: "unit-tests", result: "pass", evidenceRef: "phase-item-verify-r1" },
    sourceRef: { name: "github" },
    workflowRef: { name: "factory" },
    externalRef: { id: "3", url: "https://example.test/issues/3" },
    repositoryRefs: [{ name: "repo-a" }],
    createdAt: "2026-11-28T10:00:00Z",
    description:
      "# Intent\n\n- make it work\n- keep it simple\n\n| key | value |\n| --- | --- |\n| scope | small |\n\n```mermaid\ngraph TD\n  A[Intent] --> B[Build]\n```",
    context: "The team uses the Rover CLI.\n\n```bash\nrover run\n```",
  },
  {
    name: "plan-item",
    namespace: "default",
    title: "Plan item (pauses at the plan gate)",
    phase: "AwaitingApproval",
    stage: "plan",
    round: 1,
    message: "waiting for a human decision",
    sourceRef: { name: "github" },
    workflowRef: { name: "factory-plan" },
    externalRef: { id: "4", url: "https://example.test/issues/4" },
    repositoryRefs: [{ name: "repo-a" }],
    createdAt: "2026-11-28T11:00:00Z",
    description: "# Plan item\n\nA planner stage, then a plan gate.",
  },
];

const DETAILS = {
  "demo-item": {
    item: ITEMS[0],
    workflow: WORKFLOW,
    runs: [
      {
        name: "demo-item-implement-r1",
        phase: "Succeeded",
        stage: "implement",
        step: "edit",
        agentRef: { name: "developer" },
        result: { outcome: "pass", summary: "## Implemented\n\n- changed a file" },
        createdAt: "2026-11-28T09:10:00Z",
      },
    ],
    checks: [],
    workspaces: [],
    approvals: [],
    clarifications: [],
    outbox: [],
  },
  "gated-item": {
    item: ITEMS[1],
    workflow: WORKFLOW,
    runs: [
      {
        name: "gated-item-implement-r1",
        phase: "Succeeded",
        stage: "implement",
        step: "edit",
        agentRef: { name: "developer" },
        result: { outcome: "pass", summary: "## Implemented the change" },
        createdAt: "2026-11-28T09:40:00Z",
      },
      { name: "gated-item-review-r1", phase: "Running", stage: "review", step: "decide", agentRef: { name: "reviewer" } },
    ],
    checks: [
      {
        name: "gated-item-design-r1",
        phase: "Succeeded",
        check: "unit-tests",
        commit: "c0ffee1234567890",
        stage: "design",
        result: "pass",
        exitCode: 0,
        log: "ok: 3 tests passed",
      },
    ],
    workspaces: [{ name: "gated-item-repo-a", phase: "Ready", repository: "repo-a", baseCommit: "aaaa111122223333" }],
    approvals: [{ name: "gated-item-approve-r1", phase: "AwaitingApproval", stage: "design" }],
    clarifications: [
      { name: "gated-item-clarify-r1", phase: "Open", stage: "plan", questions: ["Which repo should this target?"] },
    ],
    outbox: [
      {
        name: "gated-item-comment",
        phase: "Delivered",
        action: "comment",
        attempts: 1,
        externalId: "42",
        result: { url: "https://example.test/issues/2#comment", number: 42 },
      },
    ],
  },
  "phase-item": {
    item: ITEMS[2],
    workflow: WORKFLOW,
    runs: [
      {
        name: "phase-item-classify-r1",
        phase: "Succeeded",
        stage: "classify",
        step: "classify",
        agentRef: { name: "analyst" },
        result: {
          outcome: "pass",
          summary:
            "# Findings\n\n- alpha\n- beta\n\n| check | result |\n| --- | --- |\n| lint | ok |",
        },
        createdAt: "2026-11-28T10:05:00Z",
      },
      {
        name: "phase-item-implement-r1",
        phase: "Succeeded",
        stage: "implement",
        step: "edit",
        agentRef: { name: "developer" },
        result: { outcome: "pass", summary: "## Implementation\n\nThe change is in." },
        createdAt: "2026-11-28T10:15:00Z",
      },
    ],
    checks: [
      {
        name: "phase-item-verify-r1",
        phase: "Succeeded",
        check: "unit-tests",
        commit: "c0ffee1234567890",
        stage: "code-review",
        result: "pass",
        exitCode: 0,
        log: "ok: 3 tests passed",
      },
    ],
    workspaces: [],
    approvals: [],
    clarifications: [],
    outbox: [],
  },
  "plan-item": {
    item: ITEMS[3],
    workflow: PLAN_WORKFLOW,
    runs: [
      {
        name: "plan-item-plan-r1",
        phase: "Succeeded",
        stage: "plan",
        step: "plan",
        agentRef: { name: "planner" },
        result: { outcome: "pass", summary: "Planner finished." },
        createdAt: "2026-11-28T11:05:00Z",
      },
    ],
    checks: [],
    workspaces: [],
    approvals: [{ name: "plan-item-plan-r1-approval", phase: "AwaitingApproval", stage: "plan" }],
    clarifications: [],
    outbox: [],
    // The planner stage's typed output (AC-M14-3, AC-M14-4): a schema-valid implementation-plan.
    artifacts: [
      {
        name: "plan-item-plan-r1-implementation-plan",
        stage: "plan",
        type: "implementation-plan",
        format: "json",
        content: JSON.stringify({
          summary: "Implement the change.",
          risks: "Low: the change is small.",
          decisions: [
            {
              id: "scope",
              question: "How large should the change be?",
              options: ["minimal", "full"],
              recommendation: "minimal",
              rationale: "The smallest change satisfies the intent.",
              required: true,
            },
          ],
        }),
        producedBy: { name: "plan-item-plan-r1" },
        createdAt: "2026-11-28T11:06:00Z",
      },
    ],
  },
};

/** metricsFor derives the compact per-item metrics the UI API returns (ADR-0082), so the panel renders from the API. */
function metricsFor(detail) {
  const runs = detail.runs ?? [];
  const succeeded = runs.filter((r) => r.phase === "Succeeded").length;
  const failed = runs.filter((r) => r.phase === "Failed").length;
  const stages = new Set(runs.map((r) => r.stage)).size;
  const times = runs.map((r) => r.createdAt).filter(Boolean).sort();
  const durationMs = times.length >= 2 ? new Date(times.at(-1)) - new Date(times[0]) : 0;
  return {
    runs: runs.length,
    succeeded,
    failed,
    checks: (detail.checks ?? []).length,
    artifacts: (detail.artifacts ?? []).length,
    stages,
    durationMs,
  };
}

// Every detail carries an (initially empty) feedback array and a metrics summary, so the panels and the feedback notes
// render from the API (AC-M20-1, AC-M20-7). The `plan-item` exercises the Units ledger and a pre-existing note.
for (const detail of Object.values(DETAILS)) {
  detail.feedback ??= [];
  detail.metrics ??= metricsFor(detail);
}
DETAILS["plan-item"].units = {
  enabled: true,
  manifestType: "units-of-work",
  total: 2,
  ready: 1,
  units: [
    {
      id: "u1",
      title: "Add the endpoint",
      dependsOn: [],
      criteria: ["AC-1"],
      state: "ready",
      checks: [{ id: "repo-a/unit-tests", outcome: "pass" }],
    },
    {
      id: "u2",
      title: "Wire the UI",
      dependsOn: ["u1"],
      criteria: ["AC-2"],
      state: "implementing",
      checks: [{ id: "repo-a/unit-tests", outcome: "" }],
      diagnostics: ["attempt plan-item-implement-u2-r1 did not succeed"],
    },
  ],
};
DETAILS["plan-item"].feedback = [
  {
    name: "plan-item-feedback-1",
    target: "plan-item-plan-r1-implementation-plan",
    run: "plan-item-plan-r1",
    agent: "planner",
    stage: "plan",
    step: "plan",
    quote: "How large should the change be?",
    comment: "Prefer the minimal option; we can extend later.",
    author: "alice",
    submitted: true,
  },
];

const TRANSCRIPTS = {  "demo-item-implement-r1": {
    run: "demo-item-implement-r1",
    observed: [
      { seq: 1, role: "model", content: "called tier:fast" },
      { seq: 2, role: "tool:read_file", content: "read a.go" },
    ],
    reported: [{ seq: 1, role: "assistant", content: "implemented the change" }],
  },
  "gated-item-implement-r1": {
    run: "gated-item-implement-r1",
    observed: [{ seq: 1, role: "model", content: "called tier:fast" }],
    reported: [{ seq: 1, role: "assistant", content: "implemented the change" }],
  },
  "gated-item-review-r1": {
    run: "gated-item-review-r1",
    observed: [{ seq: 1, role: "model", content: "reviewing the change" }],
    reported: [{ seq: 1, role: "assistant", content: "waiting for approval" }],
  },
  "phase-item-classify-r1": {
    run: "phase-item-classify-r1",
    observed: [
      { seq: 1, role: "model", content: "called tier:fast" },
      { seq: 2, role: "tool:read_file", content: "read the issue" },
    ],
    reported: [{ seq: 1, role: "assistant", content: "classified the item" }],
  },
  "phase-item-implement-r1": {
    run: "phase-item-implement-r1",
    observed: [{ seq: 1, role: "model", content: "called tier:fast" }],
    reported: [{ seq: 1, role: "assistant", content: "implemented the change" }],
  },
  "plan-item-plan-r1": {
    run: "plan-item-plan-r1",
    observed: [{ seq: 1, role: "model", content: "called tier:reasoning" }],
    reported: [{ seq: 1, role: "assistant", content: "produced the plan" }],
  },
};

// The read-only resource browser's data (ADR-0130 §2): one entry per browsable kind, with the resources the stub
// serves. The navbar reads the kinds' counts; a kind's list and a resource's detail read the arrays.
const RUNTIME_RESOURCES = {
  workitems: ITEMS.map((it) => ({
    apiVersion: "factory.ai-dlc.io/v1alpha1",
    kind: "WorkItem",
    metadata: { name: it.name, namespace: it.namespace, creationTimestamp: it.createdAt },
    spec: { title: it.title, sourceRef: it.sourceRef, repositoryRefs: it.repositoryRefs, workflowRef: { name: "factory" } },
    status: { phase: it.phase, stage: it.stage },
  })),
  agentruns: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "AgentRun",
      metadata: { name: "demo-item-implement-r1", namespace: "default", creationTimestamp: "2026-11-28T09:10:00Z" },
      spec: { agentRef: { name: "developer" }, stage: "implement", step: "edit" },
      status: { phase: "Succeeded" },
    },
  ],
  workspaces: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "Workspace",
      metadata: { name: "gated-item-repo-a", namespace: "default", creationTimestamp: "2026-11-28T09:35:00Z" },
      spec: { repositoryRef: { name: "repo-a" } },
      status: { phase: "Ready", baseCommit: "aaaa111122223333" },
    },
  ],
  checkruns: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "CheckRun",
      metadata: { name: "gated-item-design-r1", namespace: "default", creationTimestamp: "2026-11-28T09:45:00Z" },
      spec: { check: "unit-tests", commit: "c0ffee1234567890" },
      status: { phase: "Succeeded", result: "pass" },
    },
  ],
  artifacts: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "Artifact",
      metadata: { name: "plan-item-plan-r1-implementation-plan", namespace: "default", creationTimestamp: "2026-11-28T11:06:00Z" },
      spec: { artifactTypeRef: { name: "implementation-plan" }, stage: "plan" },
      status: {},
    },
  ],
  approvals: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "Approval",
      metadata: { name: "gated-item-approve-r1", namespace: "default", creationTimestamp: "2026-11-28T09:50:00Z" },
      spec: { stage: "design" },
      status: { phase: "AwaitingApproval" },
    },
  ],
  clarifications: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "Clarification",
      metadata: { name: "gated-item-clarify-r1", namespace: "default", creationTimestamp: "2026-11-28T09:55:00Z" },
      spec: { stage: "plan" },
      status: { phase: "Open" },
    },
  ],
  feedback: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "Feedback",
      metadata: { name: "plan-item-feedback-1", namespace: "default", creationTimestamp: "2026-11-28T11:07:00Z" },
      spec: { comment: "Prefer the minimal option.", stage: "plan" },
      status: {},
    },
  ],
  outboxmessages: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "OutboxMessage",
      metadata: { name: "gated-item-comment", namespace: "default", creationTimestamp: "2026-11-28T09:56:00Z" },
      spec: { action: "comment" },
      status: { phase: "Delivered" },
    },
  ],
};

const DEFINITION_RESOURCES = {
  approvalpolicies: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "ApprovalPolicy",
      metadata: { name: "docs-only", namespace: "default", resourceVersion: "1011" },
      spec: { mode: "dry-run", selector: { gateTypes: ["human-approval"] }, rules: [{ signal: "changed-paths", allow: ["docs/**"] }] },
    },
  ],
  workflows: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "Workflow",
      metadata: { name: "factory", namespace: "default", resourceVersion: "1001" },
      spec: { phases: WORKFLOW.phases.map((p) => ({ name: p.name, stages: p.stages.map((s) => ({ name: s })) })) },
    },
  ],
  agents: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "Agent",
      metadata: { name: "planner", namespace: "default", resourceVersion: "1002" },
      spec: { role: "Planner", prompt: "# Planner\n\nYou plan the work before anyone writes code.", tools: ["read", "grep", "glob", "publish_artifact"] },
    },
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "Agent",
      metadata: { name: "developer", namespace: "default", resourceVersion: "1003" },
      spec: { role: "Developer", prompt: "# Developer\n\nYou implement the change." },
    },
  ],
  skills: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "Skill",
      metadata: { name: "code-review", namespace: "default", resourceVersion: "1004" },
      spec: { description: "Review a diff against the intent", instructions: "# Code review\n\nCheck the diff against the intent." },
    },
  ],
  artifacttypes: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "ArtifactType",
      metadata: { name: "implementation-plan", namespace: "default", resourceVersion: "1005" },
      spec: { format: "json", description: "A plan of the work" },
    },
  ],
  rolemappings: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "RoleMapping",
      metadata: { name: "example-idp", namespace: "default", resourceVersion: "1012" },
      spec: { issuer: "https://idp.example.com/realms/factory", roles: [{ name: "tech-lead", groups: ["sso-tech-leads"] }] },
    },
  ],
};

const INTEGRATION_RESOURCES = {
  repositories: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "Repository",
      metadata: { name: "repo-a", namespace: "default", resourceVersion: "1006" },
      spec: { git: { url: "https://example.test/repo-a.git" } },
    },
  ],
  sources: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "Source",
      metadata: { name: "manual", namespace: "default", resourceVersion: "1007" },
      spec: { type: "manual" },
    },
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "Source",
      metadata: { name: "github", namespace: "default", resourceVersion: "1008" },
      spec: { type: "github", connection: { repo: "acme/widgets", secretRef: { name: "github-token" } } },
    },
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "Source",
      metadata: { name: "jira-main", namespace: "default", resourceVersion: "1011" },
      spec: { type: "jira", connection: { url: "https://acme.atlassian.net" } },
    },
  ],
  modelproviders: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "ModelProvider",
      metadata: { name: "default", namespace: "default", resourceVersion: "1009" },
      spec: { type: "openai-compatible", models: { fast: "gpt-4o-mini", reasoning: "gpt-4o" }, default: true },
    },
  ],
  sandboxprofiles: [
    {
      apiVersion: "factory.ai-dlc.io/v1alpha1",
      kind: "SandboxProfile",
      metadata: { name: "default", namespace: "default", resourceVersion: "1010" },
      spec: { image: "node:22", isolation: "container" },
    },
  ],
};

const KINDS = [
  { kind: "WorkItem", plural: "workitems", scope: "runtime" },
  { kind: "AgentRun", plural: "agentruns", scope: "runtime" },
  { kind: "Workspace", plural: "workspaces", scope: "runtime" },
  { kind: "CheckRun", plural: "checkruns", scope: "runtime" },
  { kind: "Artifact", plural: "artifacts", scope: "runtime" },
  { kind: "Approval", plural: "approvals", scope: "runtime" },
  { kind: "Clarification", plural: "clarifications", scope: "runtime" },
  { kind: "Feedback", plural: "feedback", scope: "runtime" },
  { kind: "OutboxMessage", plural: "outboxmessages", scope: "runtime" },
  { kind: "Workflow", plural: "workflows", scope: "definition" },
  { kind: "Agent", plural: "agents", scope: "definition" },
  { kind: "Skill", plural: "skills", scope: "definition" },
  { kind: "ArtifactType", plural: "artifacttypes", scope: "definition" },
  { kind: "ApprovalPolicy", plural: "approvalpolicies", scope: "definition" },
  { kind: "RoleMapping", plural: "rolemappings", scope: "definition" },
  { kind: "Repository", plural: "repositories", scope: "integration" },
  { kind: "Source", plural: "sources", scope: "integration" },
  { kind: "ModelProvider", plural: "modelproviders", scope: "integration" },
  { kind: "SandboxProfile", plural: "sandboxprofiles", scope: "integration" },
];

const RESOURCES = { ...RUNTIME_RESOURCES, ...DEFINITION_RESOURCES, ...INTEGRATION_RESOURCES };

function json(res, status, body) {
  const payload = JSON.stringify(body);
  res.writeHead(status, { "content-type": "application/json", "content-length": Buffer.byteLength(payload) });
  res.end(payload);
}
/** chatStream answers the OpenAI-compatible streaming proxy with one canned assistant message (AC-M8-2, AC-M11-1). The
 * reply is sent as several SSE chunks, so the client genuinely receives it incrementally. */
// The scripted model behind Rivet (AC-M31-*): deterministic tool calls keyed on the last user message, so a browser
// test proves the page context, a read tool, an action card and a real error. Anything else answers the M8 greeting.
export const MODEL_REQUESTS = [];
function rivetModel(res, raw) {
  let body = {};
  try {
    body = JSON.parse(raw);
  } catch {}
  const msgs = body.messages ?? [];
  MODEL_REQUESTS.push({ system: msgs.find((m) => m.role === "system")?.content ?? "", tools: (body.tools ?? []).map((t) => t.function?.name) });
  const lastUser = [...msgs].reverse().find((m) => m.role === "user");
  const userText = typeof lastUser?.content === "string" ? lastUser.content : (lastUser?.content ?? []).map((c) => c.text ?? "").join("");
  const afterUser = msgs.slice(msgs.lastIndexOf(lastUser) + 1);
  const toolResult = afterUser.filter((m) => m.role === "tool").at(-1);
  const system = msgs.find((m) => m.role === "system")?.content ?? "";
  const active = /active work item: ([^\s(]+)/.exec(system)?.[1] ?? "";
  if (system.includes("## Explain contract")) {
    const q = /## The question\n([\s\S]*)$/.exec(userText)?.[1]?.trim() ?? "";
    const thread = /Earlier in this conversation/.test(userText) ? " (following up)" : "";
    return chatChunks(res, ["The agent ", "explains: ", q + thread]);
  }
  // Feedback through Rivet (AC-M35-*): anchored notes; a non-verbatim quote is repaired after the route's error.
  if (/change the plan/.test(userText)) {
    const bad = /badly/.test(userText);
    if (!toolResult) {
      return chatToolCall(res, "propose_feedback", { notes: [
        { artifact: `${active}-plan`, quote: bad ? "Ship every listener now" : "Ship  listeners", comment: "D2 should prefer the migration job." },
        { artifact: `${active}-report`, quote: "The model is sound, but one edge is wrong.", comment: "Too vague: name the edge." },
      ] });
    }
    const r = JSON.parse(typeof toolResult.content === "string" ? toolResult.content : toolResult.content.map((c) => c.text ?? "").join("") || "{}");
    if (r.accepted === false || r.output?.accepted === false || /accepted[\\"]*:false/.test(JSON.stringify(toolResult.content))) {
      return chatToolCall(res, "propose_feedback", { notes: [{ artifact: `${active}-plan`, quote: "Ship listeners", comment: "Re-anchored: prefer the migration job." }] });
    }
    return chatText(res, "Review the notes above and add them.");
  }
  if (/submit my feedback/.test(userText)) {
    if (!toolResult) return chatToolCall(res, "submit_feedback", { item: active });
    return chatText(res, /confirmed[\\"]*:true/.test(JSON.stringify(toolResult.content)) ? "Submitted." : "Nothing was submitted.");
  }
  if (/ask the reviewer/.test(userText)) {
    if (!toolResult) return chatToolCall(res, "ask_agent", { question: "Why is this blocking?" });
    return chatText(res, "The reviewer answered above.");
  }
  if (/model mapping/.test(userText)) {
    res.writeHead(404, { "content-type": "application/json" });
    res.end(JSON.stringify({ error: { message: "no ModelProvider maps tier fast" } }));
    return;
  }
  if (/show markdown/.test(userText)) {
    return chatText(res, "## Summary\n\n- first point\n- second point\n\n| Stage | State |\n|---|---|\n| plan | done |\n\n```ts\nconst x = 1;\n```\n\nSee [the items](/) or [GitHub](https://github.com).");
  }
  const script = [
    [/which commit/, "get_item", { name: active }, (r) => `This item is pinned at ${String(r?.code?.pinnedRevision ?? "?").slice(0, 7)}; the pull request's latest is ${String(r?.code?.upstreamRevision ?? "?").slice(0, 7)}.`],
    [/which kinds/, "list_kinds", {}, (r) => `The console browses ${Array.isArray(r) ? r.length : 0} kinds.`],
    [/restart this/, "restart_item", { item: active, stage: "design" }, (r) => (r?.confirmed ? "Restarted." : "Cancelled, nothing was sent.")],
  ];
  for (const [re, name, args, answer] of script) {
    if (!re.test(userText)) continue;
    if (!toolResult) return chatToolCall(res, name, args);
    let r = toolResult.content;
    try {
      r = JSON.parse(typeof r === "string" ? r : r.map((c) => c.text ?? "").join(""));
    } catch {}
    return chatText(res, answer(r));
  }
  chatStream(res);
}

function sse(res, delta, finish) {
  res.write(`data: ${JSON.stringify({ id: "c1", object: "chat.completion.chunk", created: 1, model: "tier:fast", choices: [{ index: 0, delta, finish_reason: finish }] })}\n\n`);
}

function chatToolCall(res, name, args) {
  res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" });
  sse(res, { role: "assistant", content: null, tool_calls: [{ index: 0, id: `call-${name}-${Date.now()}`, type: "function", function: { name, arguments: JSON.stringify(args) } }] }, null);
  sse(res, {}, "tool_calls");
  res.write("data: [DONE]\n\n");
  res.end();
}

function chatChunks(res, parts) {
  res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" });
  for (const p of parts) sse(res, { role: "assistant", content: p }, null);
  sse(res, {}, "stop");
  res.write("data: [DONE]\n\n");
  res.end();
}

function chatText(res, text) {
  res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" });
  sse(res, { role: "assistant", content: text }, null);
  sse(res, {}, "stop");
  res.write("data: [DONE]\n\n");
  res.end();
}

function chatStream(res) {
  res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" });
  const chunk = (delta, finish) =>
    `data: ${JSON.stringify({
      id: "c1",
      object: "chat.completion.chunk",
      created: 1,
      model: "tier:fast",
      choices: [{ index: 0, delta, finish_reason: finish }],
    })}\n\n`;
  res.write(chunk({ role: "assistant", content: "" }, null));
  res.write(chunk({ content: "Hello from the " }, null));
  res.write(chunk({ content: "stub model." }, null));
  res.write(chunk({}, "stop"));
  res.write("data: [DONE]\n\n");
  res.end();
}

// The phase → stages item (AC-M24-8/9): a workflow whose phases hold stages with steps, the item active in `implement`.
DETAILS["stage-item"] = {
  item: { ...ITEMS[2], name: "stage-item", title: "Stage item (phase → stages)", stage: "implement", phase: "Running", message: "implementing" },
  workflow: WORKFLOW,
  runs: [
    { name: "stage-item-design-r1", phase: "Succeeded", stage: "design", step: "design", agentRef: { name: "architect" }, result: { outcome: "pass" }, createdAt: "2026-11-28T10:01:00Z" },
    { name: "stage-item-implement-edit-r2", phase: "Succeeded", stage: "implement", step: "edit", agentRef: { name: "developer" }, result: { outcome: "pass", summary: "edited" }, createdAt: "2026-11-28T10:02:00Z" },
    { name: "stage-item-implement-test-r2", phase: "Running", stage: "implement", step: "test", agentRef: { name: "tester" }, createdAt: "2026-11-28T10:03:00Z" },
  ],
  checks: [],
  workspaces: [],
  approvals: [{ name: "stage-item-design-r1", phase: "Approved", stage: "design", decision: "approve" }],
  clarifications: [],
  outbox: [],
  stages: [
    { name: "classify", phase: "inception", state: "done", steps: [] },
    { name: "triage", phase: "inception", state: "done", steps: [] },
    { name: "design", phase: "construction", state: "done", gateType: "human-approval", gateState: "Approved", steps: [
      { name: "design", agent: "architect", run: "stage-item-design-r1", phase: "Succeeded", outcome: "pass" },
    ] },
    { name: "implement", phase: "construction", state: "active", steps: [
      { name: "edit", agent: "developer", run: "stage-item-implement-edit-r2", phase: "Succeeded", outcome: "pass" },
      { name: "test", agent: "tester", run: "stage-item-implement-test-r2", phase: "Running" },
    ] },
    { name: "code-review", phase: "verification", state: "pending", steps: [] },
    { name: "finish", phase: "ship", state: "pending", steps: [] },
  ],
};

// The live item (AC-M24-10): a test bumps it through `POST /__test/bump`, which changes its message and emits a change
// event to every SSE subscriber, so the console re-renders without polling.
let liveCounter = 0;
DETAILS["live-item"] = {
  item: { ...ITEMS[0], name: "live-item", title: "Live item", message: "live message 0" },
  workflow: WORKFLOW,
  runs: [],
  checks: [],
  workspaces: [],
  approvals: [],
  clarifications: [],
  outbox: [],
  stages: [],
};
for (const run of DETAILS["stage-item"].runs) {
  TRANSCRIPTS[run.name] = { run: run.name, observed: [], reported: [] };
}

// The failed item (AC-M24-14): its run failed with a reason only on its condition, and its workspace failed.
DETAILS["failed-item"] = {
  item: { ...ITEMS[2], name: "failed-item", title: "Failed item", stage: "design", phase: "Failed",
    message: 'agent run failed-item-design-r1 failed: no model provider maps "tier:coding"' },
  workflow: WORKFLOW,
  runs: [{ name: "failed-item-design-r1", phase: "Failed", stage: "design", step: "design", agentRef: { name: "architect" },
    message: 'no model provider maps "tier:coding"', createdAt: "2026-11-28T10:01:00Z" }],
  checks: [],
  workspaces: [{ name: "failed-item-repo-a", phase: "Failed", repository: "repo-a", message: "could not fetch the base" }],
  approvals: [],
  clarifications: [],
  outbox: [],
  stages: [
    { name: "classify", phase: "inception", state: "done", steps: [] },
    { name: "triage", phase: "inception", state: "done", steps: [] },
    { name: "design", phase: "construction", state: "failed", steps: [
      { name: "design", agent: "architect", run: "failed-item-design-r1", phase: "Failed" },
    ] },
    { name: "implement", phase: "construction", state: "pending", steps: [] },
    { name: "code-review", phase: "verification", state: "pending", steps: [] },
    { name: "finish", phase: "ship", state: "pending", steps: [] },
  ],
  failures: [
    { kind: "AgentRun", name: "failed-item-design-r1", stage: "design", message: 'no model provider maps "tier:coding"' },
    { kind: "Workspace", name: "failed-item-repo-a", message: "could not fetch the base" },
  ],
};
TRANSCRIPTS["failed-item-design-r1"] = { run: "failed-item-design-r1", observed: [], reported: [] };

// The human acts (AC-M25-6..8): pr-review-like items waiting at the review-verdict gate, and one blocked on questions.
const PR_WORKFLOW = {
  name: "pr-review",
  stages: ["analyze", "review-verdict", "publish-review"],
  phases: [{ name: "construction", stages: ["analyze", "review-verdict", "publish-review"] }],
  gates: [
    {
      stage: "review-verdict",
      type: "human-approval",
      approvers: ["tech-lead"],
      criteria: ["Findings are correct, cited and about this pull request's diff", "Ready to post as written"],
      onApprove: "publish-review",
      onReject: "analyze",
      reviews: ["research-notes", "pr-explanation", "pr-review-report"],
    },
  ],
};
function verdictItem(name) {
  return {
    item: { ...ITEMS[0], name, title: `PR review ${name}`, phase: "AwaitingApproval", stage: "review-verdict", round: 2,
      message: "waiting for a human decision", workflowRef: { name: "pr-review" } },
    workflow: PR_WORKFLOW,
    runs: [{ name: `${name}-analyze-review-change-r1`, phase: "Succeeded", stage: "analyze", step: "review-change",
      agentRef: { name: "reviewer" }, result: { outcome: "accepted" }, createdAt: "2026-11-28T10:03:00Z" }],
    checks: [],
    workspaces: [],
    approvals: [{ name: `${name}-review-verdict-r2`, phase: "Pending", stage: "review-verdict",
      criteria: PR_WORKFLOW.gates[0].criteria, approvers: ["tech-lead"] }],
    clarifications: [],
    outbox: [],
    artifacts: [
      { name: `${name}-notes`, stage: "analyze", type: "research-notes", format: "markdown", content: "## Research\n\nThe listener edge is new.", producedBy: { name: `${name}-analyze-review-change-r1` }, createdAt: "2026-11-28T10:01:00Z" },
      { name: `${name}-report`, stage: "analyze", type: "pr-review-report", format: "markdown", content: "## Verdict: accepted\n\n- the schema is consistent", producedBy: { name: `${name}-analyze-review-change-r1` }, createdAt: "2026-11-28T10:03:00Z" },
    ],
    stages: [],
  };
}
for (const name of ["verdict-approve", "verdict-reject"]) {
  DETAILS[name] = verdictItem(name);
  TRANSCRIPTS[`${name}-analyze-review-change-r1`] = { run: `${name}-analyze-review-change-r1`, observed: [], reported: [] };
}
DETAILS["ask-item"] = {
  item: { ...ITEMS[0], name: "ask-item", title: "Ask item", phase: "Blocked", stage: "classify", message: "waiting for answers" },
  workflow: WORKFLOW,
  runs: [],
  checks: [],
  workspaces: [],
  approvals: [],
  clarifications: [{ name: "ask-item-classify-r1", phase: "Open", stage: "classify", questions: ["Which repository?", "Which branch?"] }],
  outbox: [],
  stages: [],
};
const DECISIONS = [];

// The readable-artifacts item (AC-M26-*): a JSON pr-review-report (dedicated renderer) and a JSON plan rendered from
// its schema (generic renderer), both under review at the gate.
const REVIEW_REPORT = {
  verdict: "partially-accepted",
  summary: "Adds **Spectre listeners** to the control plane API.",
  rationale: "The model is sound, but one edge is wrong.",
  accepted: ["The ent schema for listeners"],
  requiredChanges: ["Fix the consumer edge"],
  findings: [
    { severity: "blocking", path: "controlplane-api/internal/files/controller.go", startLine: 51, line: 52, message: "The handler ignores the error.", suggestion: "if err != nil { return err }" },
    { severity: "non-blocking", path: "controlplane-api/internal/files/controller.go", line: 80, side: "LEFT", message: "A removed check." },
    { severity: "non-blocking", message: "Verification: AC-10..AC-13 have no test." },
  ],
};
const PLAN = { goal: "Ship listeners", risk: "medium", steps: [{ id: "u1", title: "Schema" }, { id: "u2", title: "Resolvers" }] };
const PLAN_SCHEMA = {
  type: "object",
  properties: {
    goal: { type: "string", title: "Plan goal" },
    risk: { enum: ["low", "medium", "high"], title: "Risk level" },
    steps: { type: "array", title: "Implementation steps", items: { type: "object", properties: { id: { type: "string", title: "Unit" }, title: { type: "string", title: "Title" } } } },
  },
};
DETAILS["render-item"] = {
  ...verdictItem("render-item"),
  artifacts: [
    { name: "render-item-plan", stage: "analyze", type: "implementation-plan", format: "json", content: JSON.stringify(PLAN), producedBy: { name: "render-item-analyze-review-change-r1" }, createdAt: "2026-11-28T10:02:00Z" },
    { name: "render-item-report", stage: "analyze", type: "pr-review-report", format: "json", content: JSON.stringify(REVIEW_REPORT), producedBy: { name: "render-item-analyze-review-change-r1" }, createdAt: "2026-11-28T10:03:00Z" },
  ],
  artifactTypes: {
    "pr-review-report": { format: "json", description: "The review", schema: { type: "object" } },
    "implementation-plan": { format: "json", description: "The plan", schema: PLAN_SCHEMA },
  },
};
DETAILS["render-item"].workflow = { ...PR_WORKFLOW, gates: [{ ...PR_WORKFLOW.gates[0], reviews: ["implementation-plan", "pr-review-report"] }] };
TRANSCRIPTS["render-item-analyze-review-change-r1"] = { run: "render-item-analyze-review-change-r1", observed: [], reported: [] };

// An item waiting on its pull request's feedback (AC-M37-8): the PR link and state in the header, and the triaged
// feedback-plan under review at the triage gate, rendered from its schema.
const FEEDBACK_PLAN = { pullRequest: 7, summary: "Fix the loop; decline the rename.", items: [
  { kind: "thread", id: 201, feedback: "off by one", decision: "address", reason: "valid", change: "use < in main.go" },
  { kind: "review", id: 101, feedback: "rename the package", decision: "decline", reason: "out of the approved scope" },
] };
DETAILS["pr-feedback-item"] = JSON.parse(JSON.stringify(DETAILS["render-item"]).replaceAll("render-item", "pr-feedback-item"));
{
  const det = DETAILS["pr-feedback-item"];
  det.item = { ...det.item, title: "PR feedback item", pullRequest: { number: 7, url: "https://github.example/acme/app/pull/7", branch: "factory/pr-feedback-item", state: "open" } };
  det.artifacts = [{ name: "pr-feedback-item-feedback-plan", stage: "analyze", type: "feedback-plan", format: "json", content: JSON.stringify(FEEDBACK_PLAN),
    producedBy: { name: "pr-feedback-item-analyze-review-change-r1" }, createdAt: "2026-11-28T10:02:00Z" }];
  det.artifactTypes = { "feedback-plan": { format: "json", description: "The triaged feedback", schema: { type: "object", properties: {
    pullRequest: { type: "integer" }, summary: { type: "string" },
    items: { type: "array", items: { type: "object", properties: { kind: { enum: ["thread", "review"] }, id: { type: "integer" }, feedback: { type: "string" },
      decision: { enum: ["address", "reply-only", "decline"] }, reason: { type: "string" }, change: { type: "string" } } } } } } } };
  det.workflow = { ...det.workflow, gates: [{ ...det.workflow.gates[0], reviews: ["feedback-plan"] }] };
  for (const r of det.runs) TRANSCRIPTS[r.name] ??= { run: r.name, observed: [], reported: [] };
}

// The result stays visible past the review gate (AC-C23-*): a pr-review item Done (its review posted as a comment on
// the reviewer's own pull request), one Blocked on a failed publication (no clarification open) and one publishing.
const EXPLANATION = "## What changes\n\nThe listener edge is new.\n\n```mermaid\nflowchart LR\n  A[API] --> B[Listener]\n```\n";
function resultItem(name, phase, message, outbox) {
  const run = `${name}-analyze-review-change-r1`;
  TRANSCRIPTS[run] = { run, observed: [], reported: [] };
  return {
    item: { ...ITEMS[0], name, title: `PR review ${name}`, phase, stage: "publish-review", round: 3, message, workflowRef: { name: "pr-review" } },
    workflow: PR_WORKFLOW,
    runs: [{ name: run, phase: "Succeeded", stage: "analyze", step: "review-change", agentRef: { name: "reviewer" }, result: { outcome: "partially-accepted" }, createdAt: "2026-11-28T10:03:00Z" }],
    checks: [],
    workspaces: [],
    approvals: [{ name: `${name}-review-verdict-r3`, phase: "Approved", stage: "review-verdict", decision: "approve", decidedBy: "console (unauthenticated)" }],
    clarifications: [],
    outbox,
    artifacts: [
      { name: `${name}-notes`, stage: "analyze", type: "research-notes", format: "markdown", content: "## Research\n\nNotes.", producedBy: { name: run }, createdAt: "2026-11-28T10:01:00Z" },
      { name: `${name}-explanation`, stage: "analyze", type: "pr-explanation", format: "markdown", content: EXPLANATION, producedBy: { name: run }, createdAt: "2026-11-28T10:02:00Z" },
      { name: `${name}-report`, stage: "analyze", type: "pr-review-report", format: "json", content: JSON.stringify(REVIEW_REPORT), producedBy: { name: run }, createdAt: "2026-11-28T10:03:00Z" },
    ],
    artifactTypes: { "pr-review-report": { format: "json", description: "The review", schema: { type: "object" } } },
    stages: [
      { name: "analyze", phase: "construction", state: "done", steps: [] },
      { name: "review-verdict", phase: "construction", state: "done", gateType: "human-approval", gateState: "Approved", steps: [] },
      { name: "publish-review", phase: "construction", state: phase === "Done" ? "done" : "waiting", steps: [] },
    ],
  };
}
const RAW_422 = '{"message":"Unprocessable Entity","errors":["Review Can not request changes on your own pull request"],"status":"422"}';
DETAILS["result-done"] = resultItem("result-done", "Done", "workflow complete", [
  { name: "result-done-publish-review-prreview-0", phase: "Delivered", action: "publish-pr-review", externalId: "883", attempts: 1, message: "delivered",
    result: { id: 1, state: "COMMENTED", factoryDowngrade: { requestedEvent: "REQUEST_CHANGES", postedEvent: "COMMENT", reason: "own-pull-request" } } },
]);
DETAILS["result-blocked"] = resultItem("result-blocked", "Blocked",
  'publication result-blocked-publish-review-prreview-0 (publish-pr-review) failed: GitHub refused the pull request review #883 on acme/app (HTTP 422): Review Can not request changes on your own pull request — fix the cause, then restart from "publish-review" to publish again', [
  { name: "result-blocked-publish-review-prreview-0", phase: "Failed", action: "publish-pr-review", externalId: "883", attempts: 1,
    message: "delivery failed permanently", lastError: `GitHub refused the pull request review #883 on acme/app (HTTP 422): Review Can not request changes on your own pull request\nresponse: ${RAW_422}` },
]);
// Restarted, then Blocked for another reason: the superseded publication failure is history, not the reason.
DETAILS["result-restarted"] = resultItem("result-restarted", "Blocked", "the loop on outcome rejected used all 2 attempt(s)", [
  { ...DETAILS["result-blocked"].outbox[0], name: "result-restarted-publish-review-prreview-0", superseded: true },
]);
DETAILS["result-publishing"] = resultItem("result-publishing", "Waiting", "waiting for publication result-publishing-publish-review-prreview-0 (publish-pr-review) to be delivered", [
  { name: "result-publishing-publish-review-prreview-0", phase: "Pending", action: "publish-pr-review", externalId: "883", attempts: 0 },
]);

// A copy of the stage item for the step-restart flows (AC-M27-4/5), so it can re-render without disturbing others.
DETAILS["restart-step-item"] = JSON.parse(JSON.stringify({ ...DETAILS["stage-item"], item: { ...DETAILS["stage-item"].item, name: "restart-step-item" } }));
// A second copy, so the two step-restart tests never race on one item's message.
DETAILS["restart-step-item-2"] = JSON.parse(JSON.stringify({ ...DETAILS["restart-step-item"], item: { ...DETAILS["restart-step-item"].item, name: "restart-step-item-2" } }));
for (const run of DETAILS["restart-step-item"].runs) {
  TRANSCRIPTS[run.name] = TRANSCRIPTS[run.name] ?? { run: run.name, observed: [], reported: [] };
}

// The planning item (AC-M28-6..8): factory-plan-like, blocked on the plan's decisions, with Inception artifacts.
const FP_WORKFLOW = {
  name: "factory-plan",
  stages: ["classify", "triage", "plan", "spec-review"],
  phases: [{ name: "inception", stages: ["classify", "triage", "plan", "spec-review"] }],
  gates: [],
};
const FP_PLAN = {
  summary: "Scope the cache and the watch to the factory's own objects.",
  risks: "Low.",
  decisions: [
    { id: "D1", question: "Which namespaces does the cache cover?", options: ["per-namespace", "cluster-wide"], recommendation: "per-namespace", rationale: "**Least privilege**: the manager only needs its namespace.", required: true },
    { id: "D2", question: "Add a cache-size metric?", options: ["yes", "no"], recommendation: "yes", rationale: "Observability.", required: false },
  ],
};
const FP_UNITS = { units: [
  { id: "U3", title: "Cache only own objects", dependsOn: [], criteria: ["AC7"], obligations: [{ id: "O1", description: "scope the cache", checks: ["repo/unit"] }] },
  { id: "U4", title: "Watch only own objects", dependsOn: ["U3"], criteria: ["AC7", "AC8"], obligations: [{ id: "O1", description: "scope the watch", checks: ["repo/unit"] }] },
] };
const FP_VALIDATION = { criteria: [{ id: "AC7", description: "Only own objects are cached", checks: ["repo/unit"] }], checks: ["repo/unit"], preflight: ["repo/build"] };
// The shape a live planner wrote (criterion/manual/prerequisites, manualReview {reviewFocus, review}); read the same.
const FP_VALIDATION_LIVE = { criteria: [{ criterion: "AC1", checks: ["repo/build"], manual: "manager-resources" }, { criterion: "AC2", checks: ["repo/build"] }], checks: ["repo/build"], prerequisites: ["repo/preflight"], manualReview: [{ reviewFocus: "manager-resources", review: "Confirm manager.yaml memory 512Mi/1Gi." }] };
const fpArtifact = (name, stage, type, format, content, at) => ({ name, stage, type, format, content: typeof content === "string" ? content : JSON.stringify(content), producedBy: { name: `plan-decide-item-${stage}-r1` }, createdAt: at });
DETAILS["plan-decide-item"] = {
  item: { ...ITEMS[0], name: "plan-decide-item", title: "Spectre must only cache and watch its own objects", phase: "Blocked", stage: "plan", round: 3, message: "waiting for your decisions", workflowRef: { name: "factory-plan" } },
  workflow: FP_WORKFLOW,
  runs: [],
  checks: [],
  workspaces: [],
  approvals: [],
  clarifications: [{ name: "plan-decide-item-plan-decisions-r3", phase: "Open", stage: "plan", questions: FP_PLAN.decisions.map((d) => d.question), decisions: FP_PLAN.decisions }],
  outbox: [],
  artifacts: [
    fpArtifact("pdi-class", "classify", "classification", "json", { type: "bug", priority: "P1", labels: ["controller"] }, "2026-11-28T10:00:00Z"),
    fpArtifact("pdi-triage", "triage", "triage-decision", "yaml", "outcome: accept\nrationale: The leak is real and bounded.\n", "2026-11-28T10:01:00Z"),
    fpArtifact("pdi-notes", "triage", "research-notes", "markdown", "# Research\n\nThe manager caches every namespace's objects today.\n\n- cache.go\n- watch.go\n", "2026-11-28T10:00:30Z"),
    fpArtifact("pdi-spec", "plan", "spec", "markdown", "# Spec\n\nOnly own objects are cached and watched.", "2026-11-28T10:02:00Z"),
    fpArtifact("pdi-units", "plan", "units-of-work", "json", FP_UNITS, "2026-11-28T10:02:01Z"),
    fpArtifact("pdi-validation", "plan", "validation-plan", "json", FP_VALIDATION, "2026-11-28T10:02:02Z"),
    fpArtifact("pdi-plan", "plan", "implementation-plan", "json", FP_PLAN, "2026-11-28T10:02:03Z"),
  ],
  artifactTypes: {},
  stages: [
    { name: "classify", phase: "inception", state: "done", steps: [] },
    { name: "triage", phase: "inception", state: "done", steps: [] },
    { name: "plan", phase: "inception", state: "waiting-at-gate", steps: [] },
    { name: "spec-review", phase: "inception", state: "pending", steps: [] },
  ],
};

// A read-only copy of the planning item whose decisions stay open (AC-M28-8/12), so no answering test races it.
DETAILS["plan-decide-item-2"] = JSON.parse(JSON.stringify({ ...DETAILS["plan-decide-item"], item: { ...DETAILS["plan-decide-item"].item, name: "plan-decide-item-2" } }));
DETAILS["plan-decide-item-2"].clarifications[0].name = "plan-decide-item-2-plan-decisions-r3";
DETAILS["plan-decide-item-3"] = JSON.parse(JSON.stringify({ ...DETAILS["plan-decide-item"], item: { ...DETAILS["plan-decide-item"].item, name: "plan-decide-item-3" } }));
DETAILS["plan-decide-item-3"].clarifications[0].name = "plan-decide-item-3-plan-decisions-r3";
for (const a of DETAILS["plan-decide-item-3"].artifacts) if (a.type === "validation-plan") a.content = JSON.stringify(FP_VALIDATION_LIVE);

// Decided decisions (AC-C12-5): D1 decided earlier ("other" with a note), the plan records it under `resolved`; the
// open sheet still asks D1 (an older sheet) and the new D5 — only D5 is answerable.
DETAILS["decided-item"] = JSON.parse(JSON.stringify(DETAILS["plan-decide-item"]).replaceAll("plan-decide-item", "decided-item"));
{
  const d5 = { id: "D5", question: "Roll out behind a flag?", options: ["flag", "direct"], recommendation: "flag", rationale: "Safety.", required: true };
  const plan = { ...FP_PLAN, decisions: [FP_PLAN.decisions[1], d5],
    resolved: [{ id: "D1", question: "Which namespaces does the cache cover?", choice: "other", note: "use the migration job", appliedIn: "spec AC4 and unit U3" }] };
  const det = DETAILS["decided-item"];
  det.artifacts = det.artifacts.map((a) => (a.type === "implementation-plan" ? { ...a, content: JSON.stringify(plan) } : a));
  det.clarifications = [{ name: "decided-item-plan-decisions-r31", phase: "Open", stage: "plan", questions: [FP_PLAN.decisions[0].question, d5.question],
    decisions: [FP_PLAN.decisions[0], d5] }];
  det.decisionLedger = [{ id: "D1", question: "Which namespaces does the cache cover?", choice: "other", note: "use the migration job",
    by: "console (unauthenticated)", at: "2026-11-30T10:00:00Z", clarification: "decided-item-plan-decisions-r25" }];
}

// The live-shaped spectre item (AC-M28-9..11): factory-plan, Failed at spec-review, planned before decision
// Clarifications existed — a long phase artifact, a Planning panel and 4 decisions (2 required), none answered.
const SPECTRE_PLAN = {
  summary: "Make the manager **cache and watch only its own objects**.",
  risks: "Missing RBAC for the leader-election namespace; a cache miss for objects created before the change; e2e flakiness",
  decisions: [
    { id: "D1", question: "Which namespaces does the cache cover?", options: ["per-namespace", "cluster-wide"], recommendation: "per-namespace", rationale: "**Least privilege**: the manager only needs its namespace.", required: true },
    { id: "D2", question: "How are foreign objects filtered?", options: ["label selector", "field selector"], recommendation: "label selector", rationale: "Labels are indexed.", required: true },
    { id: "D3", question: "Add a cache-size metric?", options: ["yes", "no"], recommendation: "yes", rationale: "Observability.", required: false },
    { id: "D4", question: "Document the change in the operator guide?", options: ["yes", "no"], recommendation: "yes", rationale: "Operators configure namespaces.", required: false },
  ],
};
const LONG_REVIEW = "# AI plan review\n\n" + Array.from({ length: 60 }, (_, i) => `- Finding ${i + 1}: the plan covers point ${i + 1}.`).join("\n");
DETAILS["spectre-item"] = {
  ...DETAILS["plan-decide-item"],
  item: { ...DETAILS["plan-decide-item"].item, name: "spectre-item", title: "spectre must only cache and watch its own objects", phase: "Failed", stage: "spec-review", round: 5, message: "stage \"spec-review\" exceeded its loop limit of 1 attempt(s)" },
  workflow: { ...FP_WORKFLOW, stages: ["classify", "triage", "plan", "spec-review"] },
  runs: [{ name: "spectre-item-spec-review-ai-plan-review-r5", phase: "Succeeded", stage: "spec-review", step: "ai-plan-review", agentRef: { name: "reviewer" }, result: { outcome: "changes-requested" }, createdAt: "2026-11-28T10:05:00Z" }],
  clarifications: [],
  artifacts: [
    ...DETAILS["plan-decide-item"].artifacts.filter((a) => a.type !== "implementation-plan"),
    fpArtifact("spectre-plan", "plan", "implementation-plan", "json", SPECTRE_PLAN, "2026-11-28T10:02:03Z"),
    fpArtifact("spectre-review", "spec-review", "review-report", "markdown", LONG_REVIEW, "2026-11-28T10:06:00Z"),
  ],
  stages: [
    { name: "classify", phase: "inception", state: "done", steps: [] },
    { name: "triage", phase: "inception", state: "done", steps: [] },
    { name: "plan", phase: "inception", state: "done", steps: [{ name: "produce-plan", agent: "planner", run: "spectre-item-plan-produce-plan-r3", phase: "Succeeded" }] },
    { name: "spec-review", phase: "inception", state: "failed", steps: [{ name: "ai-plan-review", agent: "reviewer", run: "spectre-item-spec-review-ai-plan-review-r5", phase: "Succeeded", outcome: "changes-requested" }] },
  ],
  metrics: { runs: 6, succeeded: 6, failed: 0, checks: 0, artifacts: 7, stages: 4 },
};
TRANSCRIPTS["spectre-item-spec-review-ai-plan-review-r5"] = { run: "spectre-item-spec-review-ai-plan-review-r5", observed: [], reported: [] };


// The inline-feedback items (AC-M29-*), each its own copy so the tests never race: a gate item (Markdown artifacts under
// review, Submit rejects the gate) and a rendered-JSON item (the review and plan renderers).
DETAILS["feedback-item"] = { ...verdictItem("feedback-item"), feedback: [] };
TRANSCRIPTS["feedback-item-analyze-review-change-r1"] = { run: "feedback-item-analyze-review-change-r1", observed: [], reported: [] };
DETAILS["render-item-2"] = JSON.parse(JSON.stringify({ ...DETAILS["render-item"], item: { ...DETAILS["render-item"].item, name: "render-item-2" } }));
DETAILS["render-item-2"].feedback = [];

/** feedbackPlanOf is what submitting an item's drafts would do (ADR-0140 §2): reject the gate the item waits at when it
 * sends the item back to the earliest producing stage (or earlier), else restart that stage. */
function feedbackPlanOf(detail) {
  const drafts = (detail.feedback ?? []).filter((f) => !f.submitted);
  if (!drafts.length) return undefined;
  const stages = detail.workflow?.stages ?? [];
  const earliest = drafts.map((d) => d.stage).filter((st) => stages.includes(st)).sort((a, b) => stages.indexOf(a) - stages.indexOf(b))[0];
  if (!earliest) return undefined;
  const gate = (detail.workflow?.gates ?? []).find((g) => g.stage === detail.item.stage);
  if (detail.item.phase === "AwaitingApproval" && gate?.onReject && stages.indexOf(gate.onReject) <= stages.indexOf(earliest)) {
    return { drafts: drafts.length, action: "reject", gate: gate.stage, stage: gate.onReject, summary: `Submit will reject gate ${gate.stage} and send the item back to ${gate.onReject}.` };
  }
  return { drafts: drafts.length, action: "restart", stage: earliest, summary: `Submit will restart stage ${earliest}.` };
}

// The outdated pull request item (AC-M30-*): pinned at bbe4e71 while the pull request's head moved to 9d0cb19.
DETAILS["outdated-item"] = {
  ...verdictItem("outdated-item"),
  feedback: [],
};
DETAILS["outdated-item"].item = {
  ...DETAILS["outdated-item"].item,
  title: "PR 887 (outdated)",
  externalRef: { id: "887", url: "https://github.com/telekom/controlplane/pull/887" },
  revision: "bbe4e71726144d191cb4ee1ab9cd09c4910ab7b9",
  upstream: { revision: "9d0cb19aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", updatedAt: "2026-11-30T14:01:00Z", observedAt: "2026-11-30T14:05:00Z" },
  outdated: true,
};
ITEMS.push(DETAILS["outdated-item"].item);
// The same item on a repository that opts in to the automatic re-review (AC-C37-6, ADR-0211); detail only.
DETAILS["auto-rebase-item"] = {
  ...DETAILS["outdated-item"],
  item: { ...DETAILS["outdated-item"].item, name: "auto-rebase-item", autoRebase: true },
};
// The Kanban board's items (AC-M43-1..6, ADR-0194): one per remaining status phase, a second repository and workflow
// for the filters, 20 more Done items so the Done column's cap shows, and `board-move` which `POST /__test/board-move`
// moves from New to Running with a change notice. They are listed only (no detail) and older than the items above.
const boardItem = (name, phase, extra = {}) => ({
  name, namespace: "default", title: `Board ${name}`, phase, stage: "plan", round: 1, message: "", sourceRef: { name: "github" },
  workflowRef: { name: "factory" }, repositoryRefs: [{ name: "repo-a" }], createdAt: "2026-11-20T09:00:00Z", ...extra,
});
ITEMS.push(
  boardItem("board-move", "New", { title: "Board mover (New, then Running)", createdAt: "2026-11-27T09:00:00Z" }),
  boardItem("board-waiting", "Waiting", { title: "Board waiting item", message: "waiting for a free slot" }),
  boardItem("board-blocked", "Blocked", { title: "Board blocked item", stage: "review-verdict", workflowRef: { name: "pr-review" },
    repositoryRefs: [{ name: "repo-b" }], workflowPhase: "construction", message: "publication failed: the forge refused the review",
    updatedAt: "2026-11-25T09:00:00Z" }),
  // Created after board-blocked but updated before it, so the two sort orders differ (AC-C38-2/3, ADR-0212).
  boardItem("board-failed", "Failed", { title: "Board failed item", stage: "implement", message: "agent run board-failed-implement-r1 failed",
    createdAt: "2026-11-21T09:00:00Z", updatedAt: "2026-11-22T09:00:00Z" }),
  boardItem("board-closed", "Closed", { title: "Board closed item", stage: "await-feedback", message: "the pull request was closed" }),
  ...Array.from({ length: 20 }, (_, i) =>
    boardItem(`board-done-${String(i + 1).padStart(2, "0")}`, "Done", { title: `Board done ${i + 1}`, stage: "ship",
      createdAt: `2026-11-1${Math.floor(i / 10)}T${String(10 + (i % 10)).padStart(2, "0")}:00:00Z` })),
);

// Rivet's page-context item (AC-M31-3): a copy the M30 re-review test never rebases (detail only, not listed).
DETAILS["rivet-item"] = { ...DETAILS["outdated-item"], item: { ...DETAILS["outdated-item"].item, name: "rivet-item" } };
TRANSCRIPTS["outdated-item-analyze-review-change-r1"] = { run: "outdated-item-analyze-review-change-r1", observed: [], reported: [] };

const DISCUSSIONS = new Map();
function send(res, status, body) {
  if (typeof body === "string") {
    res.writeHead(status, { "content-type": "text/plain" });
    return res.end(body);
  }
  return json(res, status, body);
}
function readBody(req) {
  return new Promise((resolve) => {
    let b = "";
    req.on("data", (c) => (b += c));
    req.on("end", () => resolve(b));
  });
}
const DISCUSSION_DECISIONS = [];
const DISCUSSION_TURNS = [];
const EXPLANATIONS = new Map();
const subscribers = new Set();
function emitChange(change) {
  for (const sub of subscribers) {
    if (!sub.item || sub.item === change.item) {
      sub.res.write(`event: change\ndata: ${JSON.stringify(change)}\n\n`);
    }
  }
}

// A design with diagrams (AC-M34-6): the domain-model renders its Mermaid diagrams as SVG.
DETAILS["design-item"] = JSON.parse(JSON.stringify(DETAILS["stage-item"]).replaceAll("stage-item", "design-item"));
DETAILS["design-item"].item.title = "Design item (diagrams)";
DETAILS["design-item"].artifacts = [{
  name: "design-item-design-r1-domain-model", stage: "design", type: "domain-model", format: "markdown",
  producedBy: { name: "design-item-design-r1" }, createdAt: "2026-11-28T10:01:30Z",
  content: "# Domain model\n\nThe cache is scoped to the watched namespaces.\n\n```mermaid\nclassDiagram\n  class Cache {\n    +namespaces\n  }\n  Manager --> Cache\n```\n\n```mermaid\nsequenceDiagram\n  Manager->>Cache: watch(ns)\n```\n",
}];
for (const r of DETAILS["design-item"].runs) TRANSCRIPTS[r.name] ??= { run: r.name, observed: [], reported: [] };

// A Unit implemented with a manual obligation (AC-C15-6): ready on its checks (no per-Unit review), its change
// summarised without code on the Unit row and the stage card; a stale per-Unit review is superseded (not offered).
DETAILS["unit-change-item"] = JSON.parse(JSON.stringify(DETAILS["stage-item"]).replaceAll("stage-item", "unit-change-item"));
{
  const det = DETAILS["unit-change-item"];
  Object.assign(det.item, { title: "Unit change item", phase: "Running", stage: "implement", message: "unit U2 started" });
  const change = { files: 3, added: 24, deleted: 8, paths: ["admin/config.go", "config/manager/manager.yaml", "docs/ops.md"] };
  det.runs = det.runs.filter((r) => r.stage !== "implement");
  det.runs.push({ name: "unit-change-item-implement-u1-r1", phase: "Succeeded", stage: "implement", step: "U1", unit: "U1",
    agentRef: { name: "developer" }, result: { outcome: "complete" }, createdAt: "2026-11-28T10:04:00Z", change });
  det.approvals = [{ name: "unit-change-item-implement-u1-r1-review", phase: "Pending", stage: "implement", superseded: true,
    criteria: ["U1-O1: manager.yaml resource values"], createdAt: "2026-11-28T10:06:00Z" }];
  det.units = { enabled: true, manifestType: "units-of-work", ready: 1, total: 2, units: [
    { id: "U1", title: "Scope the cache", state: "ready", checks: [{ id: "controlplane/build", outcome: "pass" }],
      manual: [{ id: "O2", reviewFocus: "manager.yaml resource values" }], change },
    { id: "U2", title: "Scope the watch", state: "pending", dependsOn: ["U1"] }] };
  for (const r of det.runs) TRANSCRIPTS[r.name] ??= { run: r.name, observed: [], reported: [] };
}

// A Unit retried after a failed readiness check, and the loop exhausted (AC-C18-*): the item is Blocked.
DETAILS["blocked-item"] = JSON.parse(JSON.stringify(DETAILS["stage-item"]).replaceAll("stage-item", "blocked-item"));
{
  const det = DETAILS["blocked-item"];
  Object.assign(det.item, { title: "Blocked item", phase: "Blocked", stage: "implement",
    message: "unit U2 of stage implement: the loop on check failed used all 3 attempt(s); last: controlplane/build failed — restart or give feedback to continue" });
  det.approvals = [];
  det.clarifications = [];
  det.units = { enabled: true, manifestType: "units-of-work", ready: 1, total: 2, units: [
    { id: "U1", title: "Scope the cache", state: "ready", attempt: 1, maxAttempts: 4, checks: [{ id: "controlplane/build", outcome: "pass" }] },
    { id: "U2", title: "Scope the watch", state: "checking", attempt: 4, maxAttempts: 4, failedCheck: "controlplane/build",
      checks: [{ id: "controlplane/build", outcome: "fail" }] }] };
  for (const st of det.stages ?? []) if (st.name === "implement") st.loop = { signal: "check failed", maxAttempts: 3, used: 3 };
  for (const r of det.runs) TRANSCRIPTS[r.name] ??= { run: r.name, observed: [], reported: [] };
}

// A verified item (AC-C21-*): a v1 verification-report (JSON) on the verify stage, and a legacy item whose report is
// the pre-ADR-0159 free-form YAML.
for (const [copy, report] of [
  ["verify-item", { format: "json", content: JSON.stringify({
    commit: "3f9c2ab7d1e0", repositories: ["controlplane"], outcome: "partial",
    evidenceSummary: "controlplane/unit-tests passed on the candidate; no check covers AC3 or AC4.",
    criteria: [
      { id: "AC1", description: "The cache watches only its namespaces", status: "verified", evidence: "controlplane/unit-tests passed (TestCacheScope)", checks: ["controlplane/unit-tests"] },
      { id: "AC2", status: "verified", evidence: "controlplane/build passed", checks: ["controlplane/build"] },
      { id: "AC3", status: "awaiting-evidence", evidence: "no check in the evidence runs the envtest suite" },
      { id: "AC4", status: "awaiting-evidence", evidence: "pending: controlplane/e2e" },
      { id: "AC5", status: "awaiting-evidence", evidence: "missing check" },
      { id: "AC6", status: "manual-review-pending", evidence: "manager.yaml values", manualReviews: ["MR1"] },
      { id: "AC7", status: "satisfied-by-inspection", evidence: "controlplane:cmd/main.go:88 sets DefaultNamespaces" },
    ],
    gaps: ["AC3 to AC5 await evidence", "AC7 is proven only by inspection"] }) }],
  ["legacy-verify-item", { format: "yaml", content: "commit: 3f9c2ab\nrepository: controlplane\noutcome: partial\nevidence_status: build passed, tests not run\ncriteria:\n  - id: AC1\n    status: unverified-execution\n    evidence: not run\ngaps:\n  - AC1 not executed\n" }],
]) {
  const det = JSON.parse(JSON.stringify(DETAILS["stage-item"]).replaceAll("stage-item", copy));
  det.item.title = copy === "verify-item" ? "Verify item" : "Legacy verify item";
  det.stages = det.stages.map((st) => (st.name === "code-review" ? { ...st, state: "done" } : st));
  det.artifacts = [{ name: `${copy}-verify-r1-verification-report`, stage: "code-review", type: "verification-report", ...report,
    producedBy: { name: `${copy}-implement-edit-r2` }, createdAt: "2026-11-28T10:05:00Z" }];
  for (const r of det.runs) TRANSCRIPTS[r.name] ??= { run: r.name, observed: [], reported: [] };
  DETAILS[copy] = det;
}

// What is happening now (AC-M36-*): a running agent run and a running readiness check whose log grows per read, plus a
// stale check (no output for 7 minutes).
DETAILS["now-item"] = JSON.parse(JSON.stringify(DETAILS["stage-item"]).replaceAll("stage-item", "now-item"));
{
  const ago = (s) => new Date(Date.now() - s * 1000).toISOString();
  const det = DETAILS["now-item"];
  det.item = { ...det.item, title: "Now item", phase: "Running", stage: "implement", message: "waiting for unit U1 readiness checks" };
  det.staleAfterSeconds = 300;
  det.activity = [
    { kind: "run", name: "now-item-implement-test-r2", agent: "tester", stage: "implement", step: "test", unit: "U1", phase: "Running", startedAt: ago(372), modelCalls: 14, lastAt: ago(20), last: "tool bash" },
    { kind: "check", name: "now-item-build", check: "controlplane/build", scope: "changed [spectre]", unit: "U1", phase: "Running", startedAt: ago(243), lastAt: ago(3), last: "output" },
    { kind: "check", name: "now-item-lint", check: "controlplane/lint", phase: "Running", startedAt: ago(600), lastAt: ago(420), last: "output" },
  ];
  det.checks = [
    { name: "now-item-build", phase: "Running", check: "build", commit: "c0ffee", stage: "implement",
      scope: { mode: "changed", modules: ["spectre"], reason: "1 changed path(s) in 1 module(s)" } },
    { name: "now-item-docs", phase: "Succeeded", check: "unit-tests", commit: "c0ffee", stage: "implement", result: "pass",
      message: "not applicable: only non-build paths changed", scope: { mode: "none", reason: "only non-build paths changed" } },
  ];
  TRANSCRIPTS["now-item-implement-test-r2"] = { run: "now-item-implement-test-r2", reported: [],
    observed: [{ seq: 1, role: "model", content: "plan the test", at: ago(60) }, { seq: 2, role: "tool:bash", content: "go test ./...", at: ago(20) }] };
}
for (const r of DETAILS["now-item"].runs) TRANSCRIPTS[r.name] ??= { run: r.name, observed: [], reported: [] };
const CHECK_LOGS = { "now-item-build": ["=== sandbox: network=host network; caches=gomod→GOMODCACHE ===\n", "go: downloading go1.26.11\n"] };

// M33 copies, so parallel workers never share state with the M25/M29 tests: an explain item and a reject-by-keyboard item.
for (const [copy, from] of [["explain-item", "render-item"], ["kbd-reject", "verdict-reject"], ["kbd-note", "render-item"], ["kbd-empty", "render-item"], ["fb-item", "render-item"], ["fb-item-2", "render-item"], ["resume-item", "render-item"]]) {
  if (DETAILS[from]) {
    DETAILS[copy] = JSON.parse(JSON.stringify(DETAILS[from]).replaceAll(from, copy));
    DETAILS[copy].feedback = [];
    // Empty records: the explain path must degrade to the artifacts (AC-M33-12).
    for (const r of DETAILS[copy].runs) TRANSCRIPTS[r.name] ??= { run: r.name, observed: [], reported: [] };
  }
}

// M39 (ADR-0190): an item past its plan, with an approved plan/design and retried checks (AC-M39-1..3).
{
  const wf = {
    name: "factory-plan",
    stages: ["plan", "spec-review", "design", "implement", "verify"],
    phases: [
      { name: "inception", stages: ["plan", "spec-review", "design"] },
      { name: "construction", stages: ["implement", "verify"] },
    ],
    gates: [
      { stage: "spec-review", type: "human-approval", reviews: ["review-report"] },
      { stage: "design", type: "human-approval", reviews: ["domain-model"] },
    ],
  };
  const art = (name, type, stage, content, at, by) => ({ name, type, stage, format: "markdown", content, createdAt: at, producedBy: by ? { name: by } : undefined });
  const log = "=== sandbox: network=none caches=go-build\nPASS ok";
  const check = (n, result, commit) => ({ name: `m39-item-implement-u1-build-r${n}`, phase: "Succeeded", check: "build", commit, result, stage: "implement", log });
  DETAILS["m39-item"] = {
    item: { ...ITEMS[2], name: "m39-item", title: "M39 readable item", stage: "verify", phase: "Running", message: "verifying" },
    workflow: wf,
    runs: [{ name: "m39-item-implement-u1-r1", phase: "Succeeded", stage: "implement", unit: "u1", createdAt: "2026-11-28T11:00:00Z" }],
    checks: [check(1, "fail", "c1"), check(2, "fail", "c2"), check(3, "passed-not-applicable", "c3")],
    workspaces: [],
    approvals: [
      { name: "m39-a1", phase: "Approved", stage: "spec-review", decision: "approve", createdAt: "2026-11-28T10:15:00Z" },
      { name: "m39-a2", phase: "Approved", stage: "design", decision: "approve", createdAt: "2026-11-28T10:25:00Z" },
    ],
    clarifications: [],
    outbox: [],
    artifacts: [
      art("m39-plan", "implementation-plan", "plan", "# The approved plan", "2026-11-28T10:00:00Z"),
      art("m39-review", "review-report", "spec-review", "# Spec review", "2026-11-28T10:10:00Z"),
      art("m39-dm", "domain-model", "design", "# The domain model", "2026-11-28T10:20:00Z"),
      art("m39-vr", "verification-report", "verify", "# Verified", "2026-11-28T11:30:00Z"),
    ],
    artifactTypes: {
      "implementation-plan": { format: "markdown", exportDesign: true },
      "review-report": { format: "markdown" },
      "domain-model": { format: "markdown", exportDesign: true },
      "verification-report": { format: "markdown", exportDesign: true },
    },
    feedback: [],
  };
  TRANSCRIPTS["m39-item-implement-u1-r1"] = { run: "m39-item-implement-u1-r1", observed: [], reported: [] };
}

// M44 (ADR-0209): a review gate covering three long Markdown artifacts (AC-M44-1..6).
{
  const para = (n) => `Paragraph ${n}: the listener edge is new, and the consumer resolves it through the schema registry before the controller reconciles the change, which keeps the readiness checks honest across every module that the change touches.`;
  const long = (title, n) =>
    [`# ${title}`, "", ...Array.from({ length: n }, (_, i) => [`## Section ${i + 1}`, "", para(i + 1), "", "- a point", "- another point", ""]).flat(),
      "| file | change |", "|---|---|", "| controller.go | handles the error |", "", "The end of " + title + "."].join("\n");
  const det = verdictItem("m44-item");
  det.artifacts = [
    { name: "m44-item-notes", stage: "analyze", type: "research-notes", format: "markdown", content: long("Research notes", 12), producedBy: { name: "m44-item-analyze-review-change-r1" }, createdAt: "2026-11-28T10:01:00Z" },
    { name: "m44-item-explain", stage: "analyze", type: "pr-explanation", format: "markdown", content: long("PR explanation", 10), producedBy: { name: "m44-item-analyze-review-change-r1" }, createdAt: "2026-11-28T10:02:00Z" },
    { name: "m44-item-report", stage: "analyze", type: "pr-review-report", format: "markdown", content: long("Review report", 14), producedBy: { name: "m44-item-analyze-review-change-r1" }, createdAt: "2026-11-28T10:03:00Z" },
  ];
  DETAILS["m44-item"] = det;
  DETAILS["m44-short"] = verdictItem("m44-short");
  const diagram = verdictItem("m44-diagram");
  diagram.artifacts[0].content = "## Flow\n\n```mermaid\nflowchart LR\n  A[\"gate.check(change)\"] --> B{\"approvedFrom(ctx)?\"}\n  B -->|yes| C[\"publish(changeRequest)\"]\n  B -->|no| D[\"reject(reason)\"]\n```\n";
  DETAILS["m44-diagram"] = diagram;
  // C36: diagrams whose labels are long, Markdown strings (backticks, bold), <br/> breaks, in three diagram types.
  const c36 = verdictItem("c36-diagram");
  c36.artifacts[0].content = [
    "## Flow", "",
    "See [the docs](https://example.com) and `inline code`.", "",
    "```mermaid",
    "flowchart TD",
    "  A[\"The reconciler resolves every definition from the API server before it starts a run\"] --> B{\"is the `Workspace` ready and pinned?\"}",
    "  B -->|yes, pinned at the base| C[\"`**publish** the artifact through the tool surface`\"]",
    "  B -->|no| D[\"wait for the session<br/>then retry<br/>with backoff (bounded)\"]",
    "  C --> E(\"`a markdown string label with *emphasis* and a long tail of words`\")",
    "  E --> F[\"edit controlplane/internal/controller/workitem_controller.go and pkg/reconcile.Reconciler\"]",
    "  F --> G[\"calls <code>publish_artifact</code> on the tool surface and <a href='https://example.com'>links</a>\"]",
    "```", "",
    "```mermaid",
    "sequenceDiagram",
    "  participant Manager as Control-plane manager",
    "  participant Runner as Data-plane runner in the sandbox",
    "  Manager->>Runner: start the run with a scoped token and the delivered inputs",
    "  Note over Manager,Runner: every model call goes through the proxy",
    "```", "",
    "```mermaid",
    "classDiagram",
    "  class WorkspacePreparer {",
    "    +Prepare(ctx context.Context, item WorkItem) error",
    "    +repositoryResolver Resolver",
    "  }",
    "  WorkspacePreparer --> Resolver : resolves the pinned repository",
    "```", "",
  ].join("\n");
  DETAILS["c36-diagram"] = c36;
  TRANSCRIPTS["m44-item-analyze-review-change-r1"] = { run: "m44-item-analyze-review-change-r1", observed: [], reported: [] };
}

const server = createServer(async (req, res) => {
  const url = new URL(req.url ?? "/", `http://${req.headers.host}`);
  const path = url.pathname;

  if (req.method === "GET" && path === "/api/v1/events") {
    res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache", connection: "keep-alive" });
    res.write("retry: 1000\nevent: ready\ndata: {}\n\n");
    const sub = { res, item: url.searchParams.get("item") ?? "" };
    subscribers.add(sub);
    const beat = setInterval(() => res.write(": heartbeat\n\n"), 5000);
    req.on("close", () => {
      clearInterval(beat);
      subscribers.delete(sub);
    });
    return;
  }
  if (req.method === "GET" && path === "/api/v1/status") {
    json(res, 200, { dataPlane: { backend: "fake" } });
    return;
  }
  if (req.method === "GET" && path === "/__test/decisions") {
    json(res, 200, DECISIONS);
    return;
  }
  if (req.method === "POST" && path.startsWith("/api/v1/approvals/") && path.endsWith("/decision")) {
    let body = "";
    req.on("data", (c) => (body += c));
    req.on("end", () => {
      const name = decodeURIComponent(path.slice("/api/v1/approvals/".length, -"/decision".length));
      const entry = Object.values(DETAILS).find((d) => d.approvals.some((a) => a.name === name));
      if (!entry) return json(res, 404, { error: "not found" });
      const approval = entry.approvals.find((a) => a.name === name);
      const input = JSON.parse(body || "{}");
      if (approval.decision) {
        res.writeHead(409, { "content-type": "text/plain" });
        return res.end("already decided");
      }
      if (input.decision === "reject" && !(input.reason ?? "").trim()) {
        res.writeHead(400, { "content-type": "text/plain" });
        return res.end("a reject requires a reason");
      }
      DECISIONS.push({ approval: name, ...input });
      const gate = entry.workflow.gates?.find((g) => g.stage === approval.stage);
      Object.assign(approval, { decision: input.decision, comment: input.reason, phase: input.decision === "approve" ? "Approved" : "Rejected", decidedBy: "console (unauthenticated)" });
      const next = input.decision === "approve" ? gate?.onApprove : gate?.onReject;
      entry.item = { ...entry.item, phase: "Running", stage: next ?? entry.item.stage, message: `moved to ${next}` };
      emitChange({ type: "modified", kind: "Approval", name, namespace: "default", item: entry.item.name });
      json(res, 200, { approval: name, decision: input.decision });
    });
    return;
  }
  if (req.method === "POST" && path.startsWith("/api/v1/clarifications/") && path.endsWith("/answers")) {
    let body = "";
    req.on("data", (c) => (body += c));
    req.on("end", () => {
      const name = decodeURIComponent(path.slice("/api/v1/clarifications/".length, -"/answers".length));
      const entry = Object.values(DETAILS).find((d) => d.clarifications.some((c) => c.name === name));
      if (!entry) return json(res, 404, { error: "not found" });
      const clarification = entry.clarifications.find((c) => c.name === name);
      const input = JSON.parse(body || "{}");
      DECISIONS.push({ clarification: name, ...input });
      const decided = (clarification.decisions ?? []).length > 0;
      Object.assign(clarification, decided ? { decisionAnswers: input.answers, phase: "Answered", answeredBy: "console (unauthenticated)" } : { answers: input.answers, phase: "Answered" });
      entry.item = { ...entry.item, phase: "Running", message: decided ? "the planner is re-running" : "answers received" };
      emitChange({ type: "modified", kind: "Clarification", name, namespace: "default", item: entry.item.name });
      json(res, 200, { clarification: name });
    });
    return;
  }
  // Inline feedback (AC-M29-*): edit/delete a draft, submit the item's drafts as one batch.
  if (req.method === "POST" && path.startsWith("/api/v1/feedback/") && (path.endsWith("/edit") || path.endsWith("/delete"))) {
    let body = "";
    req.on("data", (c) => (body += c));
    req.on("end", () => {
      const action = path.endsWith("/edit") ? "edit" : "delete";
      const name = decodeURIComponent(path.slice("/api/v1/feedback/".length, -(action.length + 1)));
      const detail = Object.values(DETAILS).find((d) => (d.feedback ?? []).some((f) => f.name === name));
      if (!detail) return json(res, 404, { error: "not found" });
      const note = detail.feedback.find((f) => f.name === name);
      if (note.submitted) {
        res.writeHead(409, { "content-type": "text/plain" });
        return res.end("only a draft note can be changed");
      }
      if (action === "delete") detail.feedback = detail.feedback.filter((f) => f.name !== name);
      else note.comment = JSON.parse(body || "{}").comment ?? note.comment;
      detail.feedbackPlan = feedbackPlanOf(detail);
      emitChange({ type: "modified", kind: "Feedback", name, namespace: "default", item: detail.item.name });
      json(res, 200, note);
    });
    return;
  }
  if (req.method === "POST" && path.startsWith("/api/v1/workitems/") && path.endsWith("/feedback/submit")) {
    req.resume();
    const name = decodeURIComponent(path.slice("/api/v1/workitems/".length, -"/feedback/submit".length));
    const detail = DETAILS[name];
    const plan = detail && feedbackPlanOf(detail);
    if (!plan) return json(res, 400, { error: "no drafts" });
    for (const f of detail.feedback) if (!f.submitted) Object.assign(f, { submitted: true, state: "submitted", batch: "batch-1" });
    DECISIONS.push({ feedbackSubmit: name, action: plan.action, stage: plan.stage });
    detail.feedbackPlan = undefined;
    detail.item = { ...detail.item, phase: "Running", message: plan.action === "reject" ? `rejected through feedback, back to ${plan.stage}` : `restarted from ${plan.stage} through feedback` };
    emitChange({ type: "modified", kind: "WorkItem", name, namespace: "default", item: name });
    json(res, 200, plan);
    return;
  }
  // Explanations (ADR-0144, AC-M29-7/AC-M33-*): the question is recorded, the Next explain loop answers via the model.
  if (req.method === "POST" && path === "/api/v1/explanations") {
    let body = "";
    req.on("data", (c) => (body += c));
    req.on("end", () => {
      const input = JSON.parse(body || "{}");
      const detail = DETAILS[input.workItem];
      if (!detail) return json(res, 404, { error: "not found" });
      const run = detail.runs.find((r) => r.name === input.run);
      if (!run) {
        res.writeHead(400, { "content-type": "text/plain" });
        return res.end("the run is not one of the item's runs");
      }
      const name = `${input.workItem}-explain-${String(EXPLANATIONS.size + 1).padStart(4, "0")}`;
      const prev = input.thread ? EXPLANATIONS.get(input.thread) : undefined;
      const ex = { name, run: run.name, agent: run.agentRef?.name ?? "agent", question: input.question, quote: input.quote, via: input.via,
        thread: input.thread, phase: "Answering", askedBy: "console (unauthenticated)", createdAt: "2026-11-30T12:00:00Z" };
      EXPLANATIONS.set(name, ex);
      (detail.explanations ??= []).push(ex);
      DECISIONS.push({ explain: name, ...input });
      json(res, 200, { name, run: run.name, agent: ex.agent, prompt: `You are ${ex.agent} (stub persona).`, tier: "fast", token: "tok-ex",
        model: "tier:fast", proxyBaseUrl: "", thread: prev ? [{ question: prev.question, answer: prev.answer ?? "" }] : [] });
    });
    return;
  }
  if (req.method === "POST" && path.startsWith("/api/v1/explanations/") && path.endsWith("/answer")) {
    let body = "";
    req.on("data", (c) => (body += c));
    req.on("end", () => {
      const ex = EXPLANATIONS.get(decodeURIComponent(path.slice("/api/v1/explanations/".length, -"/answer".length)));
      if (!ex) return json(res, 404, { error: "not found" });
      if (ex.phase !== "Answering") {
        res.writeHead(409, { "content-type": "text/plain" });
        return res.end("already answered");
      }
      const input = JSON.parse(body || "{}");
      Object.assign(ex, input.error ? { phase: "Failed", message: input.error } : { phase: "Answered", answer: input.answer }, { answeredAt: "2026-11-30T12:00:05Z" });
      emitChange({ type: "modified", kind: "Explanation", name: ex.name, namespace: "default" });
      json(res, 200, ex);
    });
    return;
  }
  // ADR-0191: discuss a work item — open, read, a streamed turn, confirm/discard a proposed finding.
  if (path.startsWith("/api/v1/workitems/") && path.endsWith("/discussion")) {
    if (req.method !== "POST") return send(res, 405, "method not allowed");
    const item = decodeURIComponent(path.slice("/api/v1/workitems/".length, -"/discussion".length));
    const name = `${item}-discussion`;
    if (!DISCUSSIONS.has(name)) DISCUSSIONS.set(name, { name, workItem: item, agent: "discussion", commit: "abc123def456", phase: "Ready", turns: [], proposals: [] });
    return send(res, 200, DISCUSSIONS.get(name));
  }
  if (path.startsWith("/api/v1/discussions/")) {
    const parts = path.slice("/api/v1/discussions/".length).split("/").map(decodeURIComponent);
    const d = DISCUSSIONS.get(parts[0]);
    if (!d) return send(res, 404, "not found");
    if (parts.length === 1 && req.method === "GET") return send(res, 200, d);
    if (parts.length === 2 && parts[1] === "turns" && req.method === "POST") {
      const { text: plain, quotes = [] } = JSON.parse((await readBody(req)) || "{}");
      const text = quotes.map((q) => `${q.text.split("\n").map((l) => `> ${l}`).join("\n")}\n>\n> — *${q.source}*\n\n`).join("") + plain;
      DISCUSSION_TURNS.push({ text: plain, quotes });
      const seq = d.turns.length;
      const answer = "`foo.go:67` **returns early**, so the eviction is skipped.\n\n```mermaid\nflowchart LR\n  A[get] --> B{hit?}\n  B -->|yes| C[return]\n```";
      d.turns.push({ seq: seq + 1, role: "user", content: text }, { seq: seq + 2, role: "tool-call", content: 'read {"filePath":"foo.go","offset":60,"limit":10}' }, { seq: seq + 3, role: "assistant", content: answer });
      if (/review/i.test(text)) d.proposals.push({ id: `p-${d.proposals.length + 1}`, artifactType: "pr-review-report", artifact: "r", state: "proposed",
        finding: { path: "foo.go", line: 67, severity: "non-blocking", message: "The early return skips the eviction." } });
      res.writeHead(200, { "content-type": "text/event-stream" });
      const ev = (e) => res.write(`data: ${JSON.stringify(e)}\n\n`);
      ev({ kind: "tool-call", tool: "read", input: { filePath: "foo.go", offset: 60, limit: 10 } });
      ev({ kind: "tool-result", tool: "read", text: "ok" });
      ev({ kind: "text", text: "`foo.go:67` **returns early**" });
      ev({ kind: "end", turn: "t1", text: answer });
      return res.end();
    }
    if (parts.length === 2 && parts[1] === "reset" && req.method === "POST") {
      d.earlierTurns = (d.earlierTurns ?? 0) + d.turns.length;
      d.turns = [];
      d.conversation = (d.conversation ?? 0) + 1;
      return send(res, 200, d);
    }
    if (parts.length === 4 && parts[1] === "proposals" && req.method === "POST") {
      const p = d.proposals.find((x) => x.id === parts[2]);
      if (!p) return send(res, 404, "no such proposal");
      if (p.state !== "proposed") return send(res, 409, "already decided");
      const body = JSON.parse((await readBody(req)) || "{}");
      if (parts[3] === "confirm") {
        if (body.message) p.finding.message = body.message;
        if (body.severity) p.finding.severity = body.severity;
        p.state = "confirmed";
        p.addedTo = "r-amend";
      } else p.state = "discarded";
      DISCUSSION_DECISIONS.push({ proposal: p.id, action: p.state, finding: p.finding });
      return send(res, 200, { proposal: p.id, action: p.state });
    }
    return send(res, 404, "not found");
  }
  if (req.method === "GET" && path === "/__test/discussion-decisions") return send(res, 200, DISCUSSION_DECISIONS);
  // ADR-0213: the control plane relaunched the session (idle timeout, restart): a resume marker, warming again.
  if (req.method === "POST" && path === "/__test/discussion-relaunch") {
    const { name } = JSON.parse((await readBody(req)) || "{}");
    const d = DISCUSSIONS.get(name);
    if (!d) return send(res, 404, "not found");
    const replayed = d.turns.filter((t) => t.role === "user" || t.role === "assistant").length;
    d.turns.push({ seq: d.turns.length + 1, role: "resumed", content: JSON.stringify({ launch: 2, conversation: d.conversation ?? 0, replayed, previousCommit: "abc123def456", commit: "fed987cba654" }) });
    d.phase = "Warming";
    return send(res, 200, d);
  }
  if (req.method === "GET" && path === "/__test/discussion-turns") return send(res, 200, DISCUSSION_TURNS);
  if (req.method === "POST" && path.startsWith("/api/v1/workitems/") && (path.endsWith("/refresh") || path.endsWith("/rebase"))) {
    req.resume();
    const action = path.endsWith("/refresh") ? "refresh" : "rebase";
    const name = decodeURIComponent(path.slice("/api/v1/workitems/".length, -(action.length + 1)));
    const detail = DETAILS[name];
    if (!detail) return json(res, 404, { error: "not found" });
    const item = detail.item;
    if (!item.externalRef) {
      res.writeHead(409, { "content-type": "text/plain" });
      return res.end("the item was not synced from a source");
    }
    DECISIONS.push({ [action]: name });
    if (action === "refresh") {
      item.upstream = { ...(item.upstream ?? {}), observedAt: new Date().toISOString() };
      return json(res, 200, { revision: item.revision, latest: item.upstream, changed: item.outdated === true });
    }
    const from = item.revision;
    detail.item = { ...item, revision: item.upstream.revision, outdated: false, phase: "Running", stage: "analyze", message: "re-reviewing at the latest revision" };
    const i = ITEMS.findIndex((x) => x.name === name);
    if (i >= 0) ITEMS[i] = detail.item;
    emitChange({ type: "modified", kind: "WorkItem", name, namespace: "default", item: name });
    return json(res, 200, { from, to: detail.item.revision, restart: "r1" });
  }
  if (req.method === "GET" && path === "/__test/model-requests") {
    return json(res, 200, MODEL_REQUESTS);
  }
  if (req.method === "POST" && path === "/__test/board-move") {
    req.resume();
    const i = ITEMS.findIndex((x) => x.name === "board-move");
    ITEMS[i] = url.searchParams.get("reset")
      ? { ...ITEMS[i], phase: "New", stage: "plan", message: "" }
      : { ...ITEMS[i], phase: "Running", stage: "implement", message: "implementing", updatedAt: new Date().toISOString() };
    emitChange({ type: "modified", kind: "WorkItem", name: "board-move", namespace: "default", item: "board-move" });
    return json(res, 200, { moved: true });
  }
  if (req.method === "POST" && path === "/__test/bump") {
    req.resume();
    liveCounter += 1;
    DETAILS["live-item"].item = { ...DETAILS["live-item"].item, message: `live message ${liveCounter}` };
    emitChange({ type: "modified", kind: "WorkItem", name: "live-item", namespace: "default", item: "live-item" });
    json(res, 200, { counter: liveCounter });
    return;
  }
  if (req.method === "POST" && path.startsWith("/api/v1/workitems/") && path.endsWith("/restart")) {
    let body = "";
    req.on("data", (c) => (body += c));
    req.on("end", () => {
      const name = decodeURIComponent(path.slice("/api/v1/workitems/".length, -"/restart".length));
      const detail = DETAILS[name];
      if (!detail) {
        json(res, 404, { error: "not found" });
        return;
      }
      const input = body ? JSON.parse(body) : {};
      const { stage, step } = input;
      if (stage && !detail.workflow.stages.includes(stage)) {
        res.writeHead(400, { "content-type": "text/plain" });
        res.end(`unknown stage "${stage}"`);
        return;
      }
      const steps = (detail.stages ?? []).find((s) => s.name === stage)?.steps.map((x) => x.name) ?? [];
      if (step && (!stage || !steps.includes(step))) {
        res.writeHead(400, { "content-type": "text/plain" });
        res.end(`unknown step "${step}"`);
        return;
      }
      DECISIONS.push({ restart: name, ...input });
      if (name === "restart-step-item" || name === "restart-step-item-2") {
        detail.item = { ...detail.item, message: `restarted at ${step ?? stage ?? "the first stage"}` };
        emitChange({ type: "modified", kind: "WorkItem", name, namespace: "default", item: name });
      }
      json(res, 202, { id: "restart-1", stage, step });
    });
    return;
  }
  if (req.method === "GET" && path === "/api/v1/workitems") {
    json(res, 200, ITEMS);
    return;
  }
  if (req.method === "GET" && path.startsWith("/api/v1/workitems/")) {
    const name = decodeURIComponent(path.slice("/api/v1/workitems/".length));
    // A failing read for the console's error view (AC-C33-3): an item name the stub answers with a 5xx.
    if (name === "server-error") {
      json(res, 500, { error: "the control plane is unavailable" });
      return;
    }
    const detail = DETAILS[name];
    if (detail) {
      json(res, 200, detail);
    } else {
      json(res, 404, { error: "not found" });
    }
    return;
  }
  if (req.method === "GET" && path.startsWith("/api/v1/checkruns/") && path.endsWith("/log")) {
    const name = decodeURIComponent(path.slice("/api/v1/checkruns/".length, -"/log".length));
    const lines = CHECK_LOGS[name];
    if (!lines) return json(res, 404, { error: "not found" });
    // Each read finds one more line of output, as a running build produces it.
    lines.push(`building module ${lines.length - 1}\n`);
    const after = Number(url.searchParams.get("after") ?? "0");
    const entries = lines.map((content, i) => ({ seq: i + 1, role: "log", content })).filter((e) => e.seq > after);
    return json(res, 200, { name, phase: "Running", entries, next: lines.length, done: false });
  }
  if (req.method === "GET" && path.startsWith("/api/v1/transcripts/")) {
    const run = decodeURIComponent(path.slice("/api/v1/transcripts/".length));
    const transcript = TRANSCRIPTS[run];
    if (transcript) {
      json(res, 200, transcript);
    } else {
      json(res, 404, { error: "not found" });
    }
    return;
  }
  if (req.method === "GET" && path === "/api/v1/resources") {
    json(res, 200, KINDS.map((k) => ({ ...k, count: (RESOURCES[k.plural] ?? []).length })));
    return;
  }
  if (req.method === "GET" && path.startsWith("/api/v1/resources/")) {
    const parts = path.slice("/api/v1/resources/".length).split("/").filter(Boolean);
    const list = RESOURCES[parts[0]];
    if (!list) {
      json(res, 404, { error: "not found" });
      return;
    }
    if (parts.length === 1) {
      json(res, 200, list);
      return;
    }
    const doc = list.find((r) => r.metadata.name === decodeURIComponent(parts[1]));
    if (!doc) {
      json(res, 404, { error: "not found" });
      return;
    }
    json(res, 200, doc);
    return;
  }
  if (req.method === "POST" && path.startsWith("/api/v1/workitems/") && path.endsWith("/feedback")) {
    const name = decodeURIComponent(path.slice("/api/v1/workitems/".length, -"/feedback".length));
    const detail = DETAILS[name];
    let body = "";
    req.on("data", (chunk) => (body += chunk));
    req.on("end", () => {
      if (!detail) {
        json(res, 404, { error: "not found" });
        return;
      }
      let parsed = {};
      try {
        parsed = JSON.parse(body || "{}");
      } catch {
        json(res, 400, { error: "invalid body" });
        return;
      }
      if (!parsed.comment || !String(parsed.comment).trim()) {
        json(res, 400, { error: "a comment is required" });
        return;
      }
      // The producing run/stage/step is derived from the annotated artifact, so the note reaches the right next run.
      const artifact = (detail.artifacts ?? []).find((a) => a.name === parsed.artifact);
      const run = artifact?.producedBy?.name;
      const runSummary = (detail.runs ?? []).find((r) => r.name === run);
      const note = {
        name: `${name}-feedback-${detail.feedback.length + 1}`,
        target: parsed.artifact,
        run,
        agent: runSummary?.agentRef?.name,
        stage: runSummary?.stage,
        step: runSummary?.step,
        quote: parsed.quote,
        comment: String(parsed.comment),
        author: parsed.author || "console (unauthenticated)",
        submitted: !parsed.draft,
        state: parsed.draft ? "draft" : "submitted",
      };
      note.stage ??= artifact?.stage;
      note.step ??= artifact?.stage;
      detail.feedback.push(note);
      detail.feedbackPlan = feedbackPlanOf(detail);
      json(res, 201, note);
    });
    return;
  }
  if (req.method === "GET" && path === "/api/v1/new-item-options") {
    json(res, 200, NEW_ITEM_OPTIONS);
    return;
  }
  if (req.method === "POST" && path === "/api/v1/workitems") {
    let body = "";
    req.on("data", (chunk) => (body += chunk));
    req.on("end", () => {
      let parsed = {};
      try {
        parsed = JSON.parse(body || "{}");
      } catch {
        json(res, 400, { error: "invalid body" });
        return;
      }
      const title = String(parsed.title ?? "").trim();
      if (!title) {
        res.writeHead(400, { "content-type": "text/plain" });
        res.end("a title is required");
        return;
      }
      if (parsed.workflowRef && !NEW_ITEM_OPTIONS.workflows.some((w) => w.name === parsed.workflowRef)) {
        res.writeHead(400, { "content-type": "text/plain" });
        res.end(`workflow "${parsed.workflowRef}" can't be used for a new item`);
        return;
      }
      const slug =
        title
          .toLowerCase()
          .replace(/[^a-z0-9]+/g, "-")
          .replace(/^-+|-+$/g, "")
          .slice(0, 40) || "item";
      const name = `${slug}-abc12`;
      const item = {
        name,
        namespace: "default",
        title,
        description: parsed.description ?? "",
        context: parsed.context ?? "",
        phase: "New",
        stage: "",
        round: 0,
        message: "",
        sourceRef: { name: "manual" },
        repositoryRefs: (parsed.repositoryRefs ?? []).map((r) => ({ name: r })),
        createdAt: new Date().toISOString(),
      };
      // The created item's detail is registered so the browser lands on its page (ADR-0130 §3). The shared list is left
      // untouched, so a concurrent test's counts stay stable.
      DETAILS[name] = {
        item,
        workflow: WORKFLOW,
        runs: [],
        checks: [],
        workspaces: [],
        approvals: [],
        clarifications: [],
        outbox: [],
        feedback: [],
        metrics: metricsFor({ runs: [], checks: [], artifacts: [] }),
      };
      json(res, 201, item);
    });
    return;
  }
  if (req.method === "POST" && path === "/api/v1/chat/sessions") {
    json(res, 200, { token: "tok-e2e", model: "tier:fast", proxyBaseUrl: "", agent: "rivet", tier: "fast", prompt: "You are Rivet (stub persona)." });
    return;
  }
  if (req.method === "POST" && path.startsWith("/api/v1/sources/") && path.endsWith("/sync")) {
    req.resume();
    const name = decodeURIComponent(path.slice("/api/v1/sources/".length, -"/sync".length));
    const src = INTEGRATION_RESOURCES.sources.find((s) => s.metadata.name === name);
    if (!src || src.spec.type === "manual" || src.spec.type === "internal") {
      res.writeHead(400, { "content-type": "text/plain" });
      res.end(`unknown source "${name}"`);
      return;
    }
    json(res, 200, { created: 2, updated: 1 });
    return;
  }
  if (req.method === "POST" && path === "/chat/completions") {
    let raw = "";
    req.on("data", (c) => (raw += c));
    req.on("end", () => rivetModel(res, raw));
    return;
  }
  json(res, 404, { error: "not found" });
});

server.listen(PORT, "127.0.0.1", () => {
  console.log(`stub UI API + model proxy listening on http://127.0.0.1:${PORT}`);
});

// The retrospective items (AC-RT1-8..13): the live report of retro-002 (a real cluster's analyst output) on the analyze
// stage — one item with its action items open in Action required, a read-only copy with them decided and earlier
// action items measured.
{
  const { readFileSync } = await import("node:fs");
  const REPORT = JSON.parse(readFileSync(new URL("./data/retrospective-report.json", import.meta.url), "utf8"));
  // The factory fills each effect's registered display at publish (ADR-0196 §3); the live report predates it.
  const DISPLAY = {
    artifactType: { label: "Refused publishes", unit: "percent", direction: "lower", sampleNoun: "publishes" },
    other: { label: "Refused publishes", unit: "perRun", unitNoun: "refusals", direction: "lower", sampleNoun: "runs" },
  };
  for (const d of REPORT.decisions) d.expectedEffect.display = DISPLAY[d.expectedEffect.scope.kind] ?? DISPLAY.other;
  const RETRO_WORKFLOW = { name: "factory-retrospective", stages: ["analyze", "implement", "ship"],
    phases: [{ name: "improvement", stages: ["analyze"] }, { name: "construction", stages: ["implement"] }, { name: "operations", stages: ["ship"] }], gates: [] };
  const retro = (name, report, extra) => ({
    item: { ...ITEMS[0], name, title: `Retrospective ${name}`, phase: "Blocked", stage: "analyze", round: 1, message: "waiting for your decisions", workflowRef: { name: "factory-retrospective" } },
    workflow: RETRO_WORKFLOW,
    runs: [{ name: `${name}-analyze-propose-r1`, phase: "Succeeded", stage: "analyze", step: "propose", agentRef: { name: "retrospective-analyst" }, createdAt: "2026-12-05T09:00:00Z" }],
    checks: [], workspaces: [], approvals: [], outbox: [], clarifications: [],
    artifacts: [{ name: `${name}-analyze-propose-r1-retrospective-report`, stage: "analyze", type: "retrospective-report", format: "json",
      content: JSON.stringify(report), producedBy: { name: `${name}-analyze-propose-r1` }, createdAt: "2026-12-05T09:01:00Z" }],
    artifactTypes: {},
    stages: [
      { name: "analyze", phase: "improvement", state: "waiting-at-gate", steps: [{ name: "propose", agent: "retrospective-analyst", run: `${name}-analyze-propose-r1`, phase: "Succeeded" }] },
      { name: "implement", phase: "construction", state: "pending", steps: [] },
      { name: "ship", phase: "operations", state: "pending", steps: [] },
    ],
    ...extra,
  });
  DETAILS["retro-item"] = retro("retro-item", REPORT, {
    clarifications: [{ name: "retro-item-analyze-decisions-r1", phase: "Open", stage: "analyze", questions: REPORT.decisions.map((d) => d.question),
      decisions: REPORT.decisions.map(({ id, question, options, recommendation, rationale, required }) => ({ id, question, options, recommendation, rationale, required })) }],
  });
  // Decided and measured: ai-1 accepted, ai-2 rejected; ai-2's effect has a low sample; earlier items with every verdict.
  const decided = JSON.parse(JSON.stringify(REPORT));
  decided.decisions[1].expectedEffect.baseline = { value: 0.5, samples: 4 };
  decided.decisions[1].expectedEffect.minSamples = 12;
  decided.resolved = decided.decisions.map((d, i) => ({ ...d, choice: i === 0 ? "accept" : "reject", appliedIn: "implement" }));
  decided.decisions = [];
  decided.previousEffects = ["improved", "regressed", "no-change", "insufficient-data", "not-applied"].map((verdict, i) => ({
    retrospective: "retro-001", actionItem: `ai-${i + 1}`, metric: "gate-rejections", scope: { kind: "stage", name: "factory-plan/spec-review" },
    display: { label: "Rejected gates", unit: "percent", direction: "lower", sampleNoun: "gate decisions" },
    baseline: { value: 0.385, samples: 26 }, target: 0.1, current: { value: [0.12, 0.5, 0.38, 0.2, 0.385][i], samples: [14, 14, 14, 3, 0][i] }, minSamples: 12, verdict }));
  DETAILS["retro-read-item"] = retro("retro-read-item", decided, {
    item: { ...ITEMS[0], name: "retro-read-item", title: "Retrospective retro-read-item", phase: "Running", stage: "implement", round: 2, message: "implementing", workflowRef: { name: "factory-retrospective" } },
    decisionLedger: [
      { id: decided.resolved[0].id, question: decided.resolved[0].question, choice: "accept", by: "console (unauthenticated)", at: "2026-12-05T10:00:00Z", clarification: "retro-read-item-analyze-decisions-r1" },
      { id: decided.resolved[1].id, question: decided.resolved[1].question, choice: "reject", by: "console (unauthenticated)", at: "2026-12-05T10:00:00Z", clarification: "retro-read-item-analyze-decisions-r1" },
    ],
  });
  DETAILS["retro-read-item"].stages[0].state = "done";
  for (const k of ["retro-item", "retro-read-item"]) for (const r of DETAILS[k].runs) TRANSCRIPTS[r.name] ??= { run: r.name, observed: [], reported: [] };
}
