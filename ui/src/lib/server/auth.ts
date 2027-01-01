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
