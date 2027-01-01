// Server-side helpers that bind the console's control-plane calls to the signed-in user's session (ADR-0220 §1): the
// session's ID token is forwarded as the bearer credential, which the control plane verifies on every request. Server
// components and route handlers call these; in loopback mode there is no session and no Authorization header.

import { cookies } from "next/headers";

import { SESSION_COOKIE, getSession } from "../auth/session";

/** sessionFromCookieValue returns the live session for a raw cookie value, if any. */
export function sessionFromCookieValue(value: string | undefined) {
  return getSession(value);
}

/** serverAuthHeaders returns the Authorization header for the current server-side session (empty in loopback mode or
 * outside a request, e.g. in a unit test). */
export async function serverAuthHeaders(): Promise<Record<string, string>> {
  try {
    const value = (await cookies()).get(SESSION_COOKIE)?.value;
    const session = getSession(value);
    return session ? { authorization: `Bearer ${session.idToken}` } : {};
  } catch {
    return {};
  }
}

/** currentSession returns the current request's live session (undefined when none or outside a request). */
export async function currentSession() {
  try {
    return getSession((await cookies()).get(SESSION_COOKIE)?.value);
  } catch {
    return undefined;
  }
}

/** mappedPrincipal asks the control plane for the verified caller's raw IdP groups and mapped internal roles
 * (ADR-0223). It fails closed: an unreachable UI API yields no roles, never the raw token groups as authority. */
export async function mappedPrincipal(idToken?: string): Promise<{ groups?: string[]; roles?: string[] } | undefined> {
  try {
    const headers = idToken ? { authorization: `Bearer ${idToken}` } : await serverAuthHeaders();
    if (!headers.authorization) return undefined;
    const base = process.env.FACTORY_UI_API ?? "http://127.0.0.1:8083";
    const res = await fetch(`${base}/api/v1/auth/me`, {
      cache: "no-store",
      headers,
      signal: AbortSignal.timeout(2000),
    });
    if (!res.ok) return undefined;
    const data = (await res.json()) as { groups?: unknown; roles?: unknown };
    const strings = (v: unknown) => (Array.isArray(v) ? v.filter((x): x is string => typeof x === "string") : undefined);
    return { groups: strings(data.groups), roles: strings(data.roles) };
  } catch {
    return undefined;
  }
}
