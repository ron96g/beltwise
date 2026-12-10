// Rivet's server-side read tools (ADR-0142 §3): a registry (rule 4) of bounded, paged reads over the read-only UI API.
// The chat route executes them; they never write. `get` is injected so the registry is testable without a network.

import { needsHuman } from "../action";
import type { ArtifactSummary, ItemDetail, ItemSummary, Transcript } from "../api";

/** The one dependency a read tool has: a GET against the UI API that returns parsed JSON. */
export interface ReadDeps {
  get: (path: string) => Promise<unknown>;
}

export interface ReadTool {
  name: string;
  description: string;
  inputSchema: Record<string, unknown>;
  run: (input: Record<string, unknown>, deps: ReadDeps) => Promise<unknown>;
}

/** The largest serialized result a read tool returns; longer results are clipped with a marker. */
export const MAX_RESULT_CHARS = 8000;
const PAGE = 20;

const registry = new Map<string, ReadTool>();

/** registerReadTool adds a read tool; a duplicate name is a programming error. */
export function registerReadTool(tool: ReadTool): void {
  if (registry.has(tool.name)) throw new Error(`read tool ${tool.name} registered twice`);
  registry.set(tool.name, tool);
}

export function readTools(): ReadTool[] {
  return [...registry.values()];
}

/** bounded clips a result so one tool call can never flood the context. */
export function bounded(value: unknown): unknown {
  const text = JSON.stringify(value);
  if (text === undefined || text.length <= MAX_RESULT_CHARS) return value;
  return { truncated: true, text: text.slice(0, MAX_RESULT_CHARS) + "…" };
}

const enc = encodeURIComponent;
const str = (v: unknown) => (typeof v === "string" ? v : "");
const num = (v: unknown, d: number) => (typeof v === "number" && v >= 0 ? Math.floor(v) : d);
const obj = (props: Record<string, unknown>, required: string[] = []) => ({ type: "object", properties: props, required, additionalProperties: false });
const s = (description: string) => ({ type: "string", description });
const paging = { offset: { type: "integer", description: "First entry (default 0)." }, limit: { type: "integer", description: `Entries (default ${PAGE}, max 50).` } };

function page<T>(all: T[], input: Record<string, unknown>) {
  const offset = num(input.offset, 0);
  const limit = Math.min(num(input.limit, PAGE) || PAGE, 50);
  return { total: all.length, offset, entries: all.slice(offset, offset + limit) };
}

function briefItem(i: ItemSummary) {
  return { name: i.name, title: i.title, phase: i.phase, stage: i.stage, message: i.message, revision: i.revision, outdated: i.outdated, needsHuman: needsHuman(i) };
}

/** itemFacts is what get_item returns: the item, its code state (every commit, named), stages and open actions. */
export function itemFacts(d: ItemDetail) {
  const live = d.runs.filter((r) => !r.superseded);
  const candidate = [...live].reverse().find((r) => r.exportRef)?.exportRef;
  return {
    item: { ...d.item },
    code: {
      pinnedRevision: d.item.revision,
      upstreamRevision: d.item.upstream?.revision,
      outdated: d.item.outdated ?? false,
      workspaces: d.workspaces.map((w) => ({ name: w.name, repository: w.repository, baseCommit: w.baseCommit, phase: w.phase })),
      candidateCommit: candidate,
    },
    workflow: d.workflow?.name,
    stages: (d.stages ?? []).map((st) => ({ name: st.name, phase: st.phase, state: st.state, gate: st.gateType, steps: st.steps.map((x) => `${x.name}${x.run ? `→${x.run}` : ""}`) })),
    runs: live.map((r) => ({ name: r.name, stage: r.stage, step: r.step, phase: r.phase, outcome: r.result?.outcome, agent: r.agentRef?.name })),
    artifacts: (d.artifacts ?? []).map((a) => ({ name: a.name, type: a.type, stage: a.stage })),
    openActions: openActions(d),
    failures: d.failures ?? [],
  };
}

function openActions(d: ItemDetail) {
  return {
    approvals: d.approvals.filter((a) => !a.superseded && !a.decision).map((a) => ({ name: a.name, stage: a.stage, criteria: a.criteria, approvers: a.approvers })),
    clarifications: d.clarifications.filter((c) => !c.superseded && !c.answers?.length && !c.decisionAnswers?.length)
      .map((c) => ({ name: c.name, stage: c.stage, questions: c.questions, decisions: c.decisions })),
    draftFeedback: (d.feedback ?? []).filter((f) => f.state === "draft").length,
  };
}

/** artifactText renders an artifact as Markdown text: Markdown as is, JSON as a nested list. */
export function artifactText(a: ArtifactSummary): string {
  if (a.format !== "json") return a.content;
  let value: unknown;
  try {
    value = JSON.parse(a.content);
  } catch {
    return a.content;
  }
  const lines: string[] = [`# ${a.type} (${a.name})`];
  const walk = (v: unknown, indent: string, label?: string) => {
    const head = label ? `${indent}- **${label}**:` : `${indent}-`;
    if (v && typeof v === "object") {
      lines.push(head);
      for (const [k, x] of Array.isArray(v) ? v.map((x, i) => [String(i + 1), x] as const) : Object.entries(v)) walk(x, indent + "  ", k);
    } else lines.push(`${head} ${String(v)}`);
  };
  if (value && typeof value === "object" && !Array.isArray(value)) for (const [k, x] of Object.entries(value)) walk(x, "", k);
  else walk(value, "");
  return lines.join("\n");
}

const TOOLS: ReadTool[] = [
  {
    name: "list_kinds",
    description: "List the factory's resource kinds the console browses (Workflows, Agents, Skills, Sources, …) with counts.",
    inputSchema: obj({}),
    run: async (_i, { get }) => get("/api/v1/resources"),
  },
  {
    name: "list_resources",
    description: "List the resources of one kind by its plural (e.g. agents, workflows, sources): names only, paged.",
    inputSchema: obj({ plural: s("The kind's plural, from list_kinds."), ...paging }, ["plural"]),
    run: async (i, { get }) => {
      const all = (await get(`/api/v1/resources/${enc(str(i.plural))}`)) as { metadata?: { name?: string } }[];
      return page(all.map((r) => r.metadata?.name), i);
    },
  },
  {
    name: "get_resource",
    description: "Read one resource (its spec and status) by plural and name.",
    inputSchema: obj({ plural: s("The kind's plural."), name: s("The resource name.") }, ["plural", "name"]),
    run: async (i, { get }) => get(`/api/v1/resources/${enc(str(i.plural))}/${enc(str(i.name))}`),
  },
  {
    name: "list_items",
    description: "List work items (newest first), optionally filtered by a search term over name/title/stage/phase; paged.",
    inputSchema: obj({ query: s("Optional search term."), ...paging }),
    run: async (i, { get }) => {
      const q = str(i.query).toLowerCase();
      const all = ((await get("/api/v1/workitems")) as ItemSummary[]).filter((x) =>
        !q || [x.name, x.title, x.stage, x.phase].some((f) => (f ?? "").toLowerCase().includes(q)));
      return page(all.map(briefItem), i);
    },
  },
  {
    name: "get_item",
    description: "Read one work item: its pinned revision, the source's latest revision, workspace base commits, candidate commit, stages, runs, artifacts and open actions.",
    inputSchema: obj({ name: s("The work item's name (the active item from the page context).") }, ["name"]),
    run: async (i, { get }) => itemFacts((await get(`/api/v1/workitems/${enc(str(i.name))}`)) as ItemDetail),
  },
  {
    name: "get_artifact",
    description: "Read one of an item's artifacts as Markdown text (by artifact name, or the latest of a type).",
    inputSchema: obj({ item: s("The work item."), name: s("The artifact name."), type: s("Or: the artifact type (latest one).") }, ["item"]),
    run: async (i, { get }) => {
      const d = (await get(`/api/v1/workitems/${enc(str(i.item))}`)) as ItemDetail;
      const all = d.artifacts ?? [];
      const a = str(i.name) ? all.find((x) => x.name === i.name) : [...all].reverse().find((x) => x.type === i.type);
      if (!a) return { error: `no such artifact on ${str(i.item)}`, available: all.map((x) => x.name) };
      return { name: a.name, type: a.type, stage: a.stage, producedBy: a.producedBy?.name, markdown: artifactText(a) };
    },
  },
  {
    name: "get_run",
    description: "Read one run of an item: agent, stage, step, phase, outcome, summary, inputs and outputs.",
    inputSchema: obj({ item: s("The work item."), run: s("The run name.") }, ["item", "run"]),
    run: async (i, { get }) => {
      const d = (await get(`/api/v1/workitems/${enc(str(i.item))}`)) as ItemDetail;
      return d.runs.find((r) => r.name === i.run) ?? { error: `no run ${str(i.run)}`, runs: d.runs.map((r) => r.name) };
    },
  },
  {
    name: "get_transcript",
    description: "Read a run's transcript, paged: the factory-observed entries and the runtime-reported events, kept separate.",
    inputSchema: obj({ run: s("The run name."), ...paging }, ["run"]),
    run: async (i, { get }) => {
      const t = (await get(`/api/v1/transcripts/${enc(str(i.run))}`)) as Transcript;
      return { run: t.run, observed: page(t.observed ?? [], i), reported: page(t.reported ?? [], i) };
    },
  },
  {
    name: "get_open_actions",
    description: "What needs a human: an item's open approvals, clarifications/decisions and draft feedback; without an item, the items that need a human.",
    inputSchema: obj({ item: s("Optional work item.") }),
    run: async (i, { get }) => {
      if (str(i.item)) return openActions((await get(`/api/v1/workitems/${enc(str(i.item))}`)) as ItemDetail);
      return ((await get("/api/v1/workitems")) as ItemSummary[]).filter(needsHuman).map(briefItem);
    },
  },
];
for (const t of TOOLS) registerReadTool(t);

/** runReadTool executes a registered read tool and bounds its result; an error becomes a result the model can read. */
export async function runReadTool(name: string, input: Record<string, unknown>, deps: ReadDeps): Promise<unknown> {
  const tool = registry.get(name);
  if (!tool) return { error: `unknown read tool ${name}` };
  try {
    return bounded(await tool.run(input ?? {}, deps));
  } catch (e) {
    return { error: e instanceof Error ? e.message : String(e) };
  }
}
