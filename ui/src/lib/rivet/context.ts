// The page context Rivet receives every turn (ADR-0142 §2): where the person is and what they selected. The client
// builds it from the URL and the selection; the chat route turns it into a short system note and serves it to the
// model as `get_page_context`. Pure, so it is testable without a browser.

/** PageViewer is the signed-in user as the server sees them (ADR-0222, ADR-0223): always derived from the console
 * session and the control plane's RoleMapping, never from a client-supplied page context. */
export interface PageViewer {
  subject: string;
  email?: string;
  displayName?: string;
  /** Raw IdP group names, for display/audit only — never authority (ADR-0223). */
  groups?: string[];
  /** Internal roles mapped from the IdP groups; the roles matched against gate approver roles (ADR-0223). */
  roles?: string[];
}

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
  /** The signed-in user (server-derived; absent in loopback unauthenticated mode). Never taken from the browser. */
  viewer?: PageViewer;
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

/** viewerOf builds the page view's viewer from a verified session principal and its mapped roles, or undefined when
 * there is none. */
export function viewerOf(
  principal?: { subject?: string; email?: string; displayName?: string; groups?: string[]; roles?: string[] } | null,
): PageViewer | undefined {
  if (!principal?.subject) return undefined;
  const viewer: PageViewer = { subject: principal.subject.slice(0, 200) };
  if (principal.email) viewer.email = principal.email.slice(0, 200);
  if (principal.displayName) viewer.displayName = principal.displayName.slice(0, 200);
  if (principal.groups?.length) viewer.groups = principal.groups.slice(0, 50).map((g) => g.slice(0, 200));
  if (principal.roles) viewer.roles = principal.roles.slice(0, 50).map((r) => r.slice(0, 200));
  return viewer;
}

/** withPageViewer enriches a sanitized page context with the server-derived signed-in user (ADR-0222, ADR-0223). It is
 * additive and leaves the client-supplied context untouched otherwise; no session means no viewer (loopback mode). */
export function withPageViewer(
  ctx: PageContext,
  principal?: { subject?: string; email?: string; displayName?: string; groups?: string[]; roles?: string[] } | null,
): PageContext {
  const viewer = viewerOf(principal);
  return viewer ? { ...ctx, viewer } : ctx;
}

/** sanitizePageContext keeps only known string fields, bounded — the context arrives from the browser (untrusted).
 * It deliberately ignores `viewer`: the signed-in identity comes from the server session (ADR-0222). */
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
  } else {
    lines.push(`- route: ${ctx.route}`);
  }
  if (ctx.item) lines.push(`- active work item: ${ctx.item} ("this item" means ${ctx.item}; call get_item("${ctx.item}") for facts)`);
  if (ctx.kind) lines.push(`- resource kind: ${ctx.kind}${ctx.resource ? `, resource: ${ctx.resource}` : ""}`);
  if (ctx.phase) lines.push(`- selected phase: ${ctx.phase}`);
  if (ctx.stage) lines.push(`- selected stage: ${ctx.stage}`);
  if (ctx.run) lines.push(`- selected run: ${ctx.run}`);
  if (ctx.selection) lines.push(`- selected text: "${ctx.selection}"`);
  if (ctx.explanation) lines.push(`- continuing a conversation with agent ${ctx.agent ?? "?"} about run ${ctx.run ?? "?"}: pass thread "${ctx.explanation}" and run "${ctx.run ?? ""}" to ask_agent for follow-ups`);
  if (ctx.viewer) {
    const label = ctx.viewer.displayName || ctx.viewer.email || ctx.viewer.subject;
    const roles = ctx.viewer.roles ? (ctx.viewer.roles.length ? ctx.viewer.roles.join(", ") : "none") : "";
    const details = [
      `subject: ${ctx.viewer.subject}`,
      ctx.viewer.email ? `email: ${ctx.viewer.email}` : "",
      roles ? `roles: ${roles}` : "",
      ctx.viewer.groups?.length ? `groups: ${ctx.viewer.groups.join(", ")}` : "",
    ].filter(Boolean);
    lines.push(`- signed-in user: ${label} (${details.join(", ")})`);
    lines.push("  Use the signed-in user to answer who is signed in and whether their roles match a gate's approver roles (raw IdP groups are informational only); authority is still enforced server-side when they act.");
  } else {
    lines.push("- signed-in user: none (loopback unauthenticated mode; collaboration is disabled)");
  }
  return lines.join("\n");
}
