// The page context Rivet receives every turn (ADR-0142 §2): where the person is and what they selected. The client
// builds it from the URL and the selection; the chat route turns it into a short system note and serves it to the
// model as `get_page_context`. Pure, so it is testable without a browser.

/** What the person is looking at. Every field is optional; an empty context means "no page known". */
export interface PageContext {
  route?: string;
  item?: string;
  phase?: string;
  stage?: string;
  run?: string;
  selection?: string;
  kind?: string;
  resource?: string;
  /** An explain thread continued from the popover: its Explanation, run and agent. */
  explanation?: string;
  agent?: string;
}

const MAX_SELECTION = 500;

/** pageContextFromLocation derives the context from a path, its query and the current text selection. */
export function pageContextFromLocation(pathname: string, search = "", selection = ""): PageContext {
  const ctx: PageContext = { route: pathname };
  const parts = pathname.split("/").filter(Boolean).map(decodeURIComponent);
  if (parts[0] === "items" && parts[1]) ctx.item = parts[1];
  if (parts[0] === "resources" && parts[1]) {
    ctx.kind = parts[1];
    if (parts[2]) ctx.resource = parts[2];
  }
  const q = new URLSearchParams(search);
  for (const key of ["phase", "stage", "run"] as const) {
    const v = q.get(key);
    if (v) ctx[key] = v;
  }
  const sel = selection.trim();
  if (sel) ctx.selection = sel.slice(0, MAX_SELECTION);
  return ctx;
}

/** sanitizePageContext keeps only known string fields, bounded — the context arrives from the browser (untrusted). */
export function sanitizePageContext(raw: unknown): PageContext {
  if (!raw || typeof raw !== "object") return {};
  const out: PageContext = {};
  for (const key of ["route", "item", "phase", "stage", "run", "selection", "kind", "resource", "explanation", "agent"] as const) {
    const v = (raw as Record<string, unknown>)[key];
    if (typeof v === "string" && v.trim()) out[key] = v.slice(0, key === "selection" ? MAX_SELECTION : 200);
  }
  return out;
}

/** contextNote is the short system note appended to Rivet's prompt for this turn. */
export function contextNote(ctx: PageContext): string {
  const lines = ["## Page context (this turn)"];
  if (!ctx.route) {
    lines.push("No page context was sent. Call get_page_context if unsure; never ask for what the page shows.");
    return lines.join("\n");
  }
  lines.push(`- route: ${ctx.route}`);
  if (ctx.item) lines.push(`- active work item: ${ctx.item} ("this item" means ${ctx.item}; call get_item("${ctx.item}") for facts)`);
  if (ctx.kind) lines.push(`- resource kind: ${ctx.kind}${ctx.resource ? `, resource: ${ctx.resource}` : ""}`);
  if (ctx.phase) lines.push(`- selected phase: ${ctx.phase}`);
  if (ctx.stage) lines.push(`- selected stage: ${ctx.stage}`);
  if (ctx.run) lines.push(`- selected run: ${ctx.run}`);
  if (ctx.selection) lines.push(`- selected text: "${ctx.selection}"`);
  if (ctx.explanation) lines.push(`- continuing a conversation with agent ${ctx.agent ?? "?"} about run ${ctx.run ?? "?"}: pass thread "${ctx.explanation}" and run "${ctx.run ?? ""}" to ask_agent for follow-ups`);
  return lines.join("\n");
}
