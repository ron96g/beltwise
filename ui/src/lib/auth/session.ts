// Server-side sessions for the console (ADR-0220 §1, ADR-0192): the OIDC ID token stays on the server in an opaque
// session; the browser only holds the session id in an HttpOnly cookie. A logout clears it. The store is in-memory
// (one console process); a restart simply asks the user to sign in again.

import { PENDING_COOKIE, SESSION_COOKIE } from "./config";
import { decodePrincipal, type Principal } from "./oidc";

export { PENDING_COOKIE, SESSION_COOKIE };

export interface Session {
  id: string;
  idToken: string;
  principal: Principal;
  expiresAt: number;
}

export interface PendingLogin {
  state: string;
  verifier: string;
  nonce: string;
  redirectUri: string;
  next: string;
  expiresAt: number;
}

interface Store {
  sessions: Map<string, Session>;
  pending: Map<string, PendingLogin>;
}

// Kept on globalThis so a dev-server module reload does not drop signed-in sessions or a pending login.
const g = globalThis as unknown as { __sfAuthStore?: Store };
const store: Store = (g.__sfAuthStore ??= { sessions: new Map(), pending: new Map() });

/** createSession stores a session for a verified-id-token-shaped token and returns its id. */
export function createSession(idToken: string, expiresInSeconds = 3600, now = Date.now()): Session {
  const session: Session = {
    id: randomId(),
    idToken,
    principal: decodePrincipal(idToken),
    expiresAt: now + Math.max(60, expiresInSeconds) * 1000,
  };
  store.sessions.set(session.id, session);
  return session;
}

/** getSession returns a live session for an id, or undefined when absent or expired. */
export function getSession(id: string | undefined | null, now = Date.now()): Session | undefined {
  if (!id) return undefined;
  const s = store.sessions.get(id);
  if (!s) return undefined;
  if (s.expiresAt <= now) {
    store.sessions.delete(id);
    return undefined;
  }
  return s;
}

/** deleteSession clears a session (logout). */
export function deleteSession(id: string | undefined | null): void {
  if (id) store.sessions.delete(id);
}

/** putPending records a pending authorization-code exchange by state (one-time, bounded TTL). */
export function putPending(p: Omit<PendingLogin, "expiresAt">, now = Date.now()): void {
  store.pending.set(p.state, { ...p, expiresAt: now + 10 * 60 * 1000 });
  if (store.pending.size > 1000) {
    for (const [k, v] of store.pending) if (v.expiresAt <= now) store.pending.delete(k);
  }
}

/** takePending consumes a pending login by state (it cannot be replayed). */
export function takePending(state: string, now = Date.now()): PendingLogin | undefined {
  const p = store.pending.get(state);
  store.pending.delete(state);
  if (!p || p.expiresAt <= now) return undefined;
  return p;
}

/** sessionCookie sets the HttpOnly session cookie value/options (Secure when the request is HTTPS). */
export function sessionCookieHeader(id: string, secure: boolean, maxAgeSeconds = 3600): string {
  return `${SESSION_COOKIE}=${id}; Path=/; HttpOnly; SameSite=Lax; Max-Age=${maxAgeSeconds}${secure ? "; Secure" : ""}`;
}

/** clearSessionCookieHeader expires the session cookie (logout). */
export function clearSessionCookieHeader(): string {
  return `${SESSION_COOKIE}=; Path=/; HttpOnly; SameSite=Lax; Max-Age=0`;
}

/** pendingCookieHeader binds the in-flight login's state to this browser (HttpOnly, SameSite=Lax, short TTL). */
export function pendingCookieHeader(state: string, secure: boolean): string {
  return `${PENDING_COOKIE}=${state}; Path=/api/auth; HttpOnly; SameSite=Lax; Max-Age=600${secure ? "; Secure" : ""}`;
}

/** clearPendingCookieHeader expires the pending-login binding cookie. */
export function clearPendingCookieHeader(): string {
  return `${PENDING_COOKIE}=; Path=/api/auth; HttpOnly; SameSite=Lax; Max-Age=0`;
}

/** cookieValue parses one cookie out of a Cookie header. */
export function cookieValue(cookieHeader: string | null | undefined, name: string): string | undefined {
  if (!cookieHeader) return undefined;
  for (const part of cookieHeader.split(";")) {
    const [k, ...rest] = part.trim().split("=");
    if (k === name) return decodeURIComponent(rest.join("="));
  }
  return undefined;
}

function randomId(): string {
  const bytes = new Uint8Array(32);
  globalThis.crypto.getRandomValues(bytes);
  return Buffer.from(bytes).toString("base64url");
}
