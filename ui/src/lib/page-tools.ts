// The dashboard's in-page tools (ADR-0107 §3). This is the single source of truth for what the assistant may do on the
// page: the same catalog is registered with WebMCP (`document.modelContext.registerTool`) and exposed to the in-site
// chat as assistant-ui frontend tools. It is pure — dependencies are injected — so it is testable without a browser.

import type { Toolkit, ToolDefinition } from "@assistant-ui/react";
import { installWebMCP } from "@w3c/webmcp-polyfill";
import type { JSONSchema7 } from "json-schema";

import { getItem, getItems, getTranscript, type ItemSummary } from "./api";
import { filterItems } from "./view";
import { pageNavigator, showQuote, type PageNavigator } from "./rivet/page-state";

/**
 * The base URL the browser page tools read through by default: the console's own same-origin read proxy (ADR-0109 §3).
 * The page tools run in the browser (assistant-ui frontend tools and WebMCP tools), so they must never fetch the
 * control-plane UI API directly; the proxy forwards to it server-side.
 */
export const PAGE_TOOL_BASE = "/api/ui";

/** The UI-API operations a page tool may call; injected so tests run without a network. */
export interface PageToolApi {
  getItems: (base?: string) => Promise<ItemSummary[]>;
  getItem: typeof getItem;
  getTranscript: typeof getTranscript;
}

/** The dependencies a page tool executes against. */
export interface PageToolDeps {
  /** The base URL reads go through; defaults to the same-origin read proxy (`PAGE_TOOL_BASE`). */
  base?: string;
  /** Navigate the dashboard (a client router); a no-op by default so the catalog stays pure. */
  navigate?: (path: string) => void;
  /** The UI-API operations; the real client by default. */
  api?: PageToolApi;
  /** The item view's navigation handles (ADR-0142 §5); the live item view's by default. */
  navigator?: () => PageNavigator | null;
  /** Scrolls the item's Action required panel into view; the DOM by default. */
  scrollToAction?: () => boolean;
}

function nav(deps: PageToolDeps): PageNavigator | null {
  return (deps.navigator ?? pageNavigator)();
}

function scrollToActionInDOM(): boolean {
  const el = typeof document !== "undefined" ? document.querySelector("[data-action-required]") : null;
  // Action required lives on the Overview tab (ADR-0190 §1).
  pageNavigator()?.selectTab?.("overview");
  if (el) setTimeout(() => el.scrollIntoView({ block: "start", behavior: "smooth" }), 50);
  return el !== null;
}

/** navTool builds one item-view navigation tool (open a phase, stage or run of the open item). */
function navTool(name: string, field: string, description: string, act: (n: PageNavigator, v: string) => boolean): PageTool {
  return {
    name,
    description,
    inputSchema: { type: "object", properties: { [field]: { type: "string", description: `The ${field}'s name.` } }, required: [field], additionalProperties: false },
    execute: (input, deps) => {
      const value = String(input[field] ?? "");
      const n = nav(deps);
      if (!n) return { error: "no work item is open; call open_item first" };
      return act(n, value) ? { shown: value } : { error: `the open item has no ${field} "${value}"` };
    },
  };
}

/** One page tool: a WebMCP/assistant-ui tool definition with its input JSON Schema and its execute. */
export interface PageTool {
  name: string;
  description: string;
  inputSchema: JSONSchema7;
  execute: (input: Record<string, unknown>, deps: PageToolDeps) => Promise<unknown> | unknown;
}

const DEFAULT_API: PageToolApi = { getItems, getItem, getTranscript };

function api(deps: PageToolDeps): PageToolApi {
  return deps.api ?? DEFAULT_API;
}

function base(deps: PageToolDeps): string {
  return deps.base ?? PAGE_TOOL_BASE;
}

/** briefItem keeps a tool result small: the fields a person or the model actually needs. */
function briefItem(item: ItemSummary): Record<string, unknown> {
  return { name: item.name, title: item.title, phase: item.phase, stage: item.stage, message: item.message };
}

/**
 * pageTools is the page-tool catalog. It lists, opens and filters items and reads an item's evidence and a run's
 * transcript. Read-only navigation: no tool approves, decides, answers a gate or publishes (ADR-0107 §5, rule 8).
 */
export function pageTools(): PageTool[] {
  return [
    {
      name: "list_items",
      description: "List the factory's work items, optionally narrowed by a free-text query.",
      inputSchema: {
        type: "object",
        properties: {
          query: { type: "string", description: "A free-text filter over title, name, phase, stage and message." },
        },
        additionalProperties: false,
      },
      execute: async (input, deps) => {
        const query = typeof input.query === "string" ? input.query : "";
        const items = await api(deps).getItems(base(deps));
        const matched = filterItems(items, query);
        return { count: matched.length, items: matched.map(briefItem) };
      },
    },
    {
      name: "open_item",
      description: "Open a work item's detail page in the dashboard.",
      inputSchema: {
        type: "object",
        properties: { name: { type: "string", description: "The work item's name." } },
        required: ["name"],
        additionalProperties: false,
      },
      execute: (input, deps) => {
        const name = String(input.name ?? "");
        deps.navigate?.(`/items/${encodeURIComponent(name)}`);
        return { opened: name };
      },
    },
    {
      name: "filter_items",
      description: "Filter the items list by a free-text query and show the result.",
      inputSchema: {
        type: "object",
        properties: { query: { type: "string", description: "The filter text." } },
        required: ["query"],
        additionalProperties: false,
      },
      execute: (input, deps) => {
        const query = String(input.query ?? "");
        deps.navigate?.(`/?q=${encodeURIComponent(query)}`);
        return { filtered: query };
      },
    },
    {
      name: "get_item_evidence",
      description: "Read a work item's evidence: its last check and its checks.",
      inputSchema: {
        type: "object",
        properties: { name: { type: "string", description: "The work item's name." } },
        required: ["name"],
        additionalProperties: false,
      },
      execute: async (input, deps) => {
        const name = String(input.name ?? "");
        const detail = await api(deps).getItem(name, base(deps));
        return { name, lastCheck: detail.item.lastCheck ?? null, checks: detail.checks };
      },
    },
    {
      name: "get_transcript",
      description: "Read a run's transcript (the factory-observed record and the runtime-reported events).",
      inputSchema: {
        type: "object",
        properties: { run: { type: "string", description: "The AgentRun's name." } },
        required: ["run"],
        additionalProperties: false,
      },
      execute: (input, deps) => api(deps).getTranscript(String(input.run ?? ""), base(deps)),
    },
    // Navigation of the open item (ADR-0142 §5): show what the conversation is about. No write tool is ever here.
    navTool("select_phase", "phase", "Select a phase of the open work item (its tab in the phase row).", (n, v) => n.selectPhase(v)),
    navTool("select_tab", "tab", "Select a tab of the open work item: overview, plan (Plan & Design), implementation (Implementation & checks) or activity.", (n, v) => n.selectTab?.(v) ?? false),
    navTool("open_stage", "stage", "Open a stage of the open work item in the stage drawer.", (n, v) => n.openStage(v)),
    navTool("open_run", "run", "Open a run of the open work item in the run inspector.", (n, v) => n.openRun(v)),
    {
      name: "show_quote",
      description: "Open a stage of the open work item and scroll to a quoted passage (e.g. a drafted feedback note).",
      inputSchema: {
        type: "object",
        properties: { stage: { type: "string", description: "The stage." }, quote: { type: "string", description: "The passage." } },
        required: ["stage", "quote"],
        additionalProperties: false,
      },
      execute: (input) => (showQuote(String(input.stage ?? ""), String(input.quote ?? "")) ? { shown: input.stage } : { error: "no work item is open" }),
    },
    {
      name: "scroll_to_action",
      description: "Scroll the open work item's Action required panel (open gates, questions, decisions) into view.",
      inputSchema: { type: "object", properties: {}, additionalProperties: false },
      execute: (_input, deps) => ((deps.scrollToAction ?? scrollToActionInDOM)() ? { shown: "action required" } : { error: "nothing needs a human on this page" }),
    },
  ];
}

/** pageToolNames is the catalog's names, the contract both registrations share. */
export function pageToolNames(): string[] {
  return pageTools().map((tool) => tool.name);
}

/**
 * pageToolkit turns the catalog into assistant-ui frontend tools, so the model can call `open_item`, `list_items`, and
 * the rest. It is the same catalog the WebMCP registration uses (one source, two surfaces).
 */
export function pageToolkit(deps: PageToolDeps = {}): Toolkit {
  const toolkit: Record<string, ToolDefinition> = {};
  for (const tool of pageTools()) {
    toolkit[tool.name] = {
      type: "frontend",
      description: tool.description,
      parameters: tool.inputSchema,
      execute: (args: Record<string, unknown>) => tool.execute(args ?? {}, deps),
      renderText: { running: `${tool.name}…` },
    };
  }
  return toolkit;
}

/** The minimal WebMCP `ModelContext` shape `registerPageTools` needs (so a test can pass a fake). */export interface ModelContextLike {
  registerTool: (
    tool: { name: string; title?: string; description: string; inputSchema?: object; execute: (input: Record<string, unknown>, options: { signal: AbortSignal }) => unknown },
    options?: { signal?: AbortSignal },
  ) => void | Promise<void>;
}

/**
 * registerPageTools installs the official WebMCP polyfill and registers every catalog tool on the given model context,
 * so a browser agent (or the in-site chat) can actuate the site. The context is passed in so a test registers against
 * a fake with no DOM. It returns the catalog it registered.
 */
export function registerPageTools(modelContext: ModelContextLike, deps: PageToolDeps = {}, signal?: AbortSignal): PageTool[] {
  installWebMCP();
  const tools = pageTools();
  for (const tool of tools) {
    // A registration aborted on unmount rejects with the abort reason; that is expected and is how the page registers
    // its tools exactly once across a remount / React strict mode (ADR-0109 §3). Anything else — e.g. a duplicate name —
    // is a real failure and is left to surface.
    void Promise.resolve(
      modelContext.registerTool(
        {
          name: tool.name,
          title: tool.name,
          description: tool.description,
          inputSchema: tool.inputSchema,
          execute: (input) => tool.execute(input ?? {}, deps),
        },
        { signal },
      ),
    ).catch((error: unknown) => {
      if (signal?.aborted) {
        return;
      }
      throw error;
    });
  }
  return tools;
}

/**
 * registerPageToolsInBrowser installs the polyfill and registers the catalog on the document's model context, if the
 * page has one. It is the browser entry point a client component calls; it is a no-op outside a browser. Pass an
 * `AbortSignal` to unregister the tools when the caller unmounts, so a remount never double-registers (ADR-0109 §3).
 */
export function registerPageToolsInBrowser(deps: PageToolDeps = {}, signal?: AbortSignal): PageTool[] {
  installWebMCP();
  const ctx = typeof document !== "undefined" ? document.modelContext : undefined;
  if (!ctx) {
    return [];
  }
  return registerPageTools(ctx as unknown as ModelContextLike, deps, signal);
}
