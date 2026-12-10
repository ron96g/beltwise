// Rivet's action tools (ADR-0142 §4): one per console write route. Each is a human-in-the-loop tool — the model only
// proposes it; the thread renders a confirm card, and only the human's Confirm sends exactly `request(input)` through
// the console's same-origin write seam (the UI listener). Never auto-executed, never registered with WebMCP. Pure, so
// the mapping is testable.

export interface ActionRequest {
  /** The UI-API path (without the `/api/ui` proxy prefix). */
  path: string;
  body: unknown;
}

export interface ActionTool {
  name: string;
  description: string;
  inputSchema: Record<string, unknown>;
  /** What the card says will happen. */
  summary: (input: Record<string, unknown>) => string;
  request: (input: Record<string, unknown>) => ActionRequest;
}

const enc = encodeURIComponent;
const str = (v: unknown) => (typeof v === "string" ? v : "");
const s = (description: string) => ({ type: "string", description });
const obj = (props: Record<string, unknown>, required: string[]) => ({ type: "object", properties: props, required, additionalProperties: false });
const strs = (description: string) => ({ type: "array", items: { type: "string" }, description });

export const ACTION_TOOLS: ActionTool[] = [
  {
    name: "restart_item",
    description: "Propose restarting a work item from a stage (default: the first) or a step of a multi-step stage.",
    inputSchema: obj({ item: s("The work item."), stage: s("Optional stage."), step: s("Optional step (needs stage).") }, ["item"]),
    summary: (i) => `Restart ${str(i.item)} from ${str(i.stage) ? `stage ${str(i.stage)}${str(i.step) ? `, step ${str(i.step)}` : ""}` : "the first stage"}`,
    request: (i) => ({ path: `/api/v1/workitems/${enc(str(i.item))}/restart`, body: str(i.stage) ? (str(i.step) ? { stage: i.stage, step: i.step } : { stage: i.stage }) : {} }),
  },
  {
    name: "sync_source",
    description: "Propose syncing a source now (imports its labelled issues / pull requests as work items).",
    inputSchema: obj({ source: s("The Source name.") }, ["source"]),
    summary: (i) => `Sync source ${str(i.source)}`,
    request: (i) => ({ path: `/api/v1/sources/${enc(str(i.source))}/sync`, body: {} }),
  },
  {
    name: "create_item",
    description: "Propose creating a new manual work item.",
    inputSchema: obj({ title: s("Title."), description: s("Description."), workflowRef: s("Workflow name."), repositoryRefs: strs("Repository names.") }, ["title"]),
    summary: (i) => `Create work item "${str(i.title)}"${str(i.workflowRef) ? ` on workflow ${str(i.workflowRef)}` : ""}`,
    request: (i) => ({ path: "/api/v1/workitems", body: i }),
  },
  {
    name: "refresh_item",
    description: "Propose re-fetching a work item's latest state from its source (never moves the pinned revision).",
    inputSchema: obj({ item: s("The work item.") }, ["item"]),
    summary: (i) => `Refresh ${str(i.item)} from its source`,
    request: (i) => ({ path: `/api/v1/workitems/${enc(str(i.item))}/refresh`, body: {} }),
  },
  {
    name: "rereview_item",
    description: "Propose re-reviewing a work item at the source's latest revision (re-pins and restarts from the first stage; the current review is superseded).",
    inputSchema: obj({ item: s("The work item.") }, ["item"]),
    summary: (i) => `Re-review ${str(i.item)} at the latest revision (the current review is superseded)`,
    request: (i) => ({ path: `/api/v1/workitems/${enc(str(i.item))}/rebase`, body: {} }),
  },
  {
    name: "submit_feedback",
    description: "Propose submitting an item's draft notes as one batch; the card shows what submitting will do (reject the gate or restart a stage) and the drafts before the human confirms.",
    inputSchema: obj({ item: s("The work item.") }, ["item"]),
    summary: (i) => `Submit the draft notes of ${str(i.item)}`,
    request: (i) => ({ path: `/api/v1/workitems/${enc(str(i.item))}/feedback/submit`, body: {} }),
  },
  {
    name: "answer_clarification",
    description: "Propose answers to an agent's questions (one answer per question).",
    inputSchema: obj({ clarification: s("The Clarification name."), answers: strs("One answer per question, in order.") }, ["clarification", "answers"]),
    summary: (i) => `Answer ${str(i.clarification)}`,
    request: (i) => ({ path: `/api/v1/clarifications/${enc(str(i.clarification))}/answers`, body: { answers: i.answers } }),
  },
  {
    name: "answer_decisions",
    description: "Propose answers to a plan's decision sheet.",
    inputSchema: obj({
      clarification: s("The decisions Clarification name."),
      answers: { type: "array", items: { type: "object", properties: { decisionId: s("Decision id."), choice: s("An option, or other."), note: s("Note.") }, required: ["decisionId"] } },
    }, ["clarification", "answers"]),
    summary: (i) => `Answer the decisions of ${str(i.clarification)}`,
    request: (i) => ({ path: `/api/v1/clarifications/${enc(str(i.clarification))}/answers`, body: { answers: i.answers } }),
  },
  {
    name: "decide_approval",
    description: "Prepare a gate decision for the human (approve, or reject with a reason). The human decides by confirming.",
    inputSchema: obj({ approval: s("The Approval name."), decision: { type: "string", enum: ["approve", "reject"] }, reason: s("Required to reject."), criteria: strs("The criteria checked.") }, ["approval", "decision"]),
    summary: (i) => `${str(i.decision) === "reject" ? "Reject" : "Approve"} gate ${str(i.approval)}${str(i.reason) ? ` — "${str(i.reason)}"` : ""}`,
    request: (i) => ({ path: `/api/v1/approvals/${enc(str(i.approval))}/decision`, body: { decision: i.decision, reason: i.reason, criteria: i.criteria ?? [] } }),
  },
];

export const ACTION_TOOL_NAMES = ACTION_TOOLS.map((t) => t.name);

export function actionTool(name: string): ActionTool | undefined {
  return ACTION_TOOLS.find((t) => t.name === name);
}

/** The header marking a write the assistant prepared and the human confirmed (the Go `ui.ViaHeader`). */
export const VIA_HEADER = "x-factory-via";

/** confirmAction sends the confirmed action through the same-origin write seam; a 4xx/5xx surfaces its message. */
export async function confirmAction(name: string, input: Record<string, unknown>, fetchImpl: typeof fetch = fetch): Promise<unknown> {
  const tool = actionTool(name);
  if (!tool) throw new Error(`unknown action ${name}`);
  const { path, body } = tool.request(input);
  const res = await fetchImpl(`/api/ui${path}`, {
    method: "POST",
    headers: { "content-type": "application/json", [VIA_HEADER]: "rivet" },
    body: JSON.stringify(body),
  });
  const text = (await res.text()).trim();
  if (!res.ok) throw new Error(text || `POST ${path} -> ${res.status}`);
  try {
    return text ? JSON.parse(text) : {};
  } catch {
    return { ok: true };
  }
}
