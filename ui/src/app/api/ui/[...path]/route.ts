// The console's same-origin proxy (ADR-0109 §3, ADR-0105, ADR-0123 §3). The browser must never fetch the control-plane
// UI API directly (it would be cross-origin and would spread the read seam), so the page tools — assistant-ui frontend
// tools and WebMCP tools, both of which run in the browser — read through this route instead. It forwards **GET** to the
// control-plane UI API server-side, so the browser stays behind the single read seam. The **write** routes — the
// feedback POST (ADR-0123 §3), the New item POST (ADR-0130 §3), the source-sync POST (ADR-0131) and the restart POST
// (ADR-0133) — are each forwarded
// to the UI listener only, and never a decide route.

import { UI_API_BASE } from "../../../../lib/api";
import { authConfig } from "../../../../lib/auth/config";
import { SESSION_COOKIE, cookieValue, getSession } from "../../../../lib/auth/session";

// Every proxy response is fresh: the UI API is the source of truth and nothing here is cacheable.
export const dynamic = "force-dynamic";

// A bound on the proxied response so a large upstream payload cannot exhaust the console's memory.
const MAX_RESPONSE_BYTES = 8 << 20; // 8 MiB

// A bound on a proxied request body (a feedback note is small).
const MAX_REQUEST_BYTES = 64 << 10; // 64 KiB

/** authFor resolves the bearer header a proxied request carries (ADR-0220 §1). In loopback mode there is none; in
 * OIDC mode a missing/expired session is a 401, never an anonymous upstream call. */
function authFor(request: Request): { headers: Record<string, string>; denied?: Response } {
  if (authConfig().mode !== "oidc") return { headers: {} };
  const session = getSession(cookieValue(request.headers.get("cookie"), SESSION_COOKIE));
  if (!session) return { headers: {}, denied: new Response("unauthenticated", { status: 401 }) };
  return { headers: { authorization: `Bearer ${session.idToken}` } };
}

/** isCollabPostPath reports whether a proxied path is the collaboration write route (ADR-0220 §2): claiming,
 * assigning or transferring ownership (`api/v1/workitems/{name}/owner`). Exactly this shape. */
export function isCollabPostPath(path: string[]): boolean {
  return path.length === 5 && path[0] === "api" && path[1] === "v1" && path[2] === "workitems" && path[4] === "owner";
}

/** upstreamURL builds the control-plane URL for a proxied path, forwarding the request's query string unchanged. */
function upstreamURL(path: string[], request: Request): URL {
  const target = new URL(`${UI_API_BASE}/${path.join("/")}`);
  for (const [key, value] of new URL(request.url).searchParams) {
    target.searchParams.append(key, value);
  }
  return target;
}

/** isFeedbackPath reports whether a proxied path is the feedback write route: `api/v1/workitems/{name}/feedback` (ADR-0123 §3). */
function isFeedbackPath(path: string[]): boolean {
  return path.length === 5 && path[0] === "api" && path[1] === "v1" && path[2] === "workitems" && path[4] === "feedback";
}

/** isCreateWorkItemPath reports whether a proxied path is the New item write route: `api/v1/workitems` (ADR-0130 §3). */
function isCreateWorkItemPath(path: string[]): boolean {
  return path.length === 3 && path[0] === "api" && path[1] === "v1" && path[2] === "workitems";
}

/** isSyncPath reports whether a proxied path is the source-sync write route: `api/v1/sources/{name}/sync` (ADR-0131). */
function isSyncPath(path: string[]): boolean {
  return path.length === 5 && path[0] === "api" && path[1] === "v1" && path[2] === "sources" && path[4] === "sync";
}

/** isRestartPath reports whether a proxied path is the restart write route: `api/v1/workitems/{name}/restart` (ADR-0133). */
function isRestartPath(path: string[]): boolean {
  return path.length === 5 && path[0] === "api" && path[1] === "v1" && path[2] === "workitems" && path[4] === "restart";
}

/** isRetryPath reports whether a proxied path is the retry write route: `api/v1/workitems/{name}/retry` (ADR-0178). */
function isRetryPath(path: string[]): boolean {
  return path.length === 5 && path[0] === "api" && path[1] === "v1" && path[2] === "workitems" && path[4] === "retry";
}

/**
 * isDecidePath reports whether a proxied path is a human's gate action (ADR-0135): `api/v1/approvals/{name}/decision`
 * or `api/v1/clarifications/{name}/answers`. Exactly these two shapes — the proxy never forwards another decide path.
 */
function isDecidePath(path: string[]): boolean {
  if (path.length !== 5 || path[0] !== "api" || path[1] !== "v1") return false;
  return (path[2] === "approvals" && path[4] === "decision") || (path[2] === "clarifications" && path[4] === "answers");
}

/**
 * isInlineFeedbackPath reports whether a proxied path is an inline-feedback write (ADR-0140): editing or deleting a draft
 * (`api/v1/feedback/{name}/edit|delete`) or submitting an item's drafts (`api/v1/workitems/{name}/feedback/submit`).
 * Asking an agent goes through the Next explain route (ADR-0144), never this proxy.
 */
function isInlineFeedbackPath(path: string[]): boolean {
  if (path[0] !== "api" || path[1] !== "v1") return false;
  if (path.length === 5 && path[2] === "feedback" && (path[4] === "edit" || path[4] === "delete")) return true;
  if (path.length === 6 && path[2] === "workitems" && path[4] === "feedback" && path[5] === "submit") return true;
  // ADR-0141: refresh one item from its source; re-review it at the source's latest revision.
  return path.length === 5 && path[2] === "workitems" && (path[4] === "refresh" || path[4] === "rebase");
}

/** isDesignExportPath reports whether a proxied path is the design export (ADR-0177): `api/v1/workitems/{name}/export.md`. */
export function isDesignExportPath(path: string[]): boolean {
  return path.length === 5 && path[0] === "api" && path[1] === "v1" && path[2] === "workitems" && path[4] === "export.md";
}

/**
 * isDiscussionPostPath reports whether a proxied path is a discussion write (ADR-0191): open
 * (`api/v1/workitems/{name}/discussion`), a turn (`api/v1/discussions/{name}/turns`), a new conversation
 * (`api/v1/discussions/{name}/reset`) or a decision on a proposed finding
 * (`api/v1/discussions/{name}/proposals/{id}/confirm|discard`). Exactly these shapes.
 */
export function isDiscussionPostPath(path: string[]): boolean {
  if (path[0] !== "api" || path[1] !== "v1" || path.some((p) => p === "")) return false;
  if (path.length === 5 && path[2] === "workitems" && path[4] === "discussion") return true;
  if (path.length === 5 && path[2] === "discussions" && (path[4] === "turns" || path[4] === "reset")) return true;
  return path.length === 7 && path[2] === "discussions" && path[4] === "proposals" && (path[6] === "confirm" || path[6] === "discard");
}

/** isDiscussionTurnPath reports whether a proxied path is a discussion turn, whose answer streams (ADR-0191). */
export function isDiscussionTurnPath(path: string[]): boolean {
  return isDiscussionPostPath(path) && path.length === 5 && path[2] === "discussions" && path[4] === "turns";
}

/** isEventsPath reports whether a proxied path is the live-updates stream: `api/v1/events` (ADR-0133 §4). */
function isEventsPath(path: string[]): boolean {
  return path.length === 3 && path[0] === "api" && path[1] === "v1" && path[2] === "events";
}

/**
 * streamEvents proxies the change stream (Server-Sent Events) without buffering it, and closes the upstream connection
 * when the browser goes away, so the browser stays behind the same-origin seam (ADR-0109 §3) for live updates too.
 */
async function streamEvents(path: string[], request: Request, auth: Record<string, string>): Promise<Response> {
  let upstream: Response;
  try {
    upstream = await fetch(upstreamURL(path, request), {
      method: "GET",
      cache: "no-store",
      redirect: "error",
      headers: { accept: "text/event-stream", ...auth },
      signal: request.signal,
    });
  } catch {
    return new Response("upstream unavailable", { status: 502 });
  }
  if (!upstream.ok || !upstream.body) {
    return new Response(await upstream.text(), { status: upstream.ok ? 502 : upstream.status });
  }
  return new Response(upstream.body, {
    status: 200,
    headers: { "content-type": "text/event-stream", "cache-control": "no-cache, no-transform", "x-accel-buffering": "no" },
  });
}

export async function GET(request: Request, context: { params: Promise<{ path: string[] }> }): Promise<Response> {
  const { path } = await context.params;
  if (path.length === 0) {
    return new Response("not found", { status: 404 });
  }
  const auth = authFor(request);
  if (auth.denied) return auth.denied;
  if (isEventsPath(path)) {
    return streamEvents(path, request, auth.headers);
  }

  let upstream: Response;
  try {
    upstream = await fetch(upstreamURL(path, request), { method: "GET", cache: "no-store", redirect: "error", headers: auth.headers });
  } catch {
    return new Response("upstream unavailable", { status: 502 });
  }

  const declared = Number(upstream.headers.get("content-length") ?? "0");
  if (declared > MAX_RESPONSE_BYTES) {
    return new Response("upstream response too large", { status: 502 });
  }
  const body = await upstream.arrayBuffer();
  if (body.byteLength > MAX_RESPONSE_BYTES) {
    return new Response("upstream response too large", { status: 502 });
  }

  const headers: Record<string, string> = { "content-type": upstream.headers.get("content-type") ?? "application/json" };
  // The design export is a download: only its own path carries the upstream filename (ADR-0177).
  const disposition = upstream.headers.get("content-disposition");
  if (disposition && isDesignExportPath(path)) headers["content-disposition"] = disposition;
  return new Response(body, { status: upstream.status, headers });
}

// POST forwards only the console's write routes — the feedback route (ADR-0123 §3), the New item route (ADR-0130 §3),
// the source-sync route (ADR-0131), the restart route (ADR-0133), a human's gate decision/answers (ADR-0135) and the
// inline-feedback routes (ADR-0140). Any other POST is 404, so the console can never become a decide/approve back
// door.
export async function POST(request: Request, context: { params: Promise<{ path: string[] }> }): Promise<Response> {
  const { path } = await context.params;
  if (!isFeedbackPath(path) && !isCreateWorkItemPath(path) && !isSyncPath(path) && !isRestartPath(path) && !isRetryPath(path) && !isCollabPostPath(path) && !isDecidePath(path) && !isInlineFeedbackPath(path) && !isDiscussionPostPath(path)) {
    return new Response("not found", { status: 404 });
  }
  const auth = authFor(request);
  if (auth.denied) return auth.denied;
  const body = await request.arrayBuffer();
  if (body.byteLength > MAX_REQUEST_BYTES) {
    return new Response("request body too large", { status: 413 });
  }

  let upstream: Response;
  try {
    upstream = await fetch(upstreamURL(path, request), {
      method: "POST",
      headers: {
        "content-type": request.headers.get("content-type") ?? "application/json",
        ...auth.headers,
        // ADR-0142 §4: an action Rivet prepared and the human confirmed; only the known marker is forwarded.
        ...(request.headers.get("x-factory-via") === "rivet" ? { "x-factory-via": "rivet" } : {}),
      },
      body,
      cache: "no-store",
      redirect: "error",
    });
  } catch {
    return new Response("upstream unavailable", { status: 502 });
  }
  // A discussion turn streams its answer (Server-Sent Events): pass it through unbuffered (ADR-0191).
  if (isDiscussionTurnPath(path) && upstream.ok && upstream.body) {
    return new Response(upstream.body, {
      status: 200,
      headers: { "content-type": "text/event-stream", "cache-control": "no-cache, no-transform", "x-accel-buffering": "no" },
    });
  }
  const responseBody = await upstream.arrayBuffer();
  return new Response(responseBody, {
    status: upstream.status,
    headers: { "content-type": upstream.headers.get("content-type") ?? "application/json" },
  });
}
