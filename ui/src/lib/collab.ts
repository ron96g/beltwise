// Ownership console helpers (ADR-0220 §2/§4): a pure label and the same-origin write seam calls. Every write goes
// through the console's proxy to the UI listener, which checks the caller's Principal and authorization; the browser
// never reaches the control plane directly.

import type { PrincipalSnapshot } from "./api";

/** ownerLabel names an owner snapshot (email, else display name, else subject), or "Unassigned". */
export function ownerLabel(owner: PrincipalSnapshot | undefined | null): string {
  if (!owner) return "Unassigned";
  return owner.email || owner.displayName || owner.subject;
}

export interface CollabResult<T> {
  ok: boolean;
  status: number;
  data?: T;
  error?: string;
}

async function post<T>(path: string, body: unknown): Promise<CollabResult<T>> {
  let res: Response;
  try {
    res = await fetch(path, { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify(body) });
  } catch (e) {
    return { ok: false, status: 0, error: e instanceof Error ? e.message : "network error" };
  }
  const text = (await res.text()).trim();
  if (!res.ok) return { ok: false, status: res.status, error: text || `request failed (${res.status})` };
  try {
    return { ok: true, status: res.status, data: text ? (JSON.parse(text) as T) : undefined };
  } catch {
    return { ok: true, status: res.status };
  }
}

/** claimOwner claims an unassigned item for the signed-in user. */
export function claimOwner(item: string, resourceVersion?: string): Promise<CollabResult<unknown>> {
  return post(`/api/ui/api/v1/workitems/${encodeURIComponent(item)}/owner`, { action: "claim", resourceVersion });
}

/** assignOwner assigns an unassigned item to another human. */
export function assignOwner(item: string, target: { subject: string; email?: string; displayName?: string }): Promise<CollabResult<unknown>> {
  return post(`/api/ui/api/v1/workitems/${encodeURIComponent(item)}/owner`, { action: "assign", ...target });
}

/** transferOwner transfers an owned item to another human (optimistic-locked). */
export function transferOwner(
  item: string,
  target: { subject: string; email?: string; displayName?: string },
  resourceVersion?: string,
): Promise<CollabResult<unknown>> {
  return post(`/api/ui/api/v1/workitems/${encodeURIComponent(item)}/owner`, { action: "transfer", ...target, resourceVersion });
}
