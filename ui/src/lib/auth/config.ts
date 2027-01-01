// The auth mode configuration without Node-only imports, so the Next middleware can read it (ADR-0220 §1). The OIDC
// helpers in oidc.ts re-export this.

export type AuthMode = "oidc" | "loopback";

export interface AuthConfig {
  mode: AuthMode;
  issuer?: string;
  clientId?: string;
  clientSecret?: string;
  redirectUri?: string;
  scopes: string;
}

export type Env = Record<string, string | undefined>;

/** authConfig resolves the console's auth mode from the environment. Without OIDC configuration the console runs in
 * the explicit loopback unauthenticated mode (single user; collaboration disabled). */
export function authConfig(env: Env = process.env): AuthConfig {
  const mode = env.FACTORY_AUTH_MODE?.trim().toLowerCase();
  const issuer = env.OIDC_ISSUER?.trim();
  const clientId = env.OIDC_CLIENT_ID?.trim();
  if (mode === "loopback") return { mode: "loopback", scopes: "openid email profile groups" };
  if (issuer && clientId) {
    return {
      mode: "oidc",
      issuer: issuer.replace(/\/+$/, ""),
      clientId,
      clientSecret: env.OIDC_CLIENT_SECRET?.trim() || undefined,
      redirectUri: env.OIDC_REDIRECT_URI?.trim() || undefined,
      scopes: env.OIDC_SCOPES?.trim() || "openid email profile",
    };
  }
  return { mode: "loopback", scopes: "openid email profile groups" };
}

/** loginDestination is where the sign-in form's submit sends the browser: the console's OIDC sign-in start when the
 * identity provider is configured, or straight into the console in the loopback unauthenticated mode (ADR-0220 §1). */
export function loginDestination(mode: AuthMode): string {
  return mode === "oidc" ? "/api/auth/login" : "/";
}

/** SESSION_COOKIE is the HttpOnly cookie carrying the server-side session id (ADR-0220 §1). */
export const SESSION_COOKIE = "sf_session";

/** PENDING_COOKIE binds an in-flight OIDC authorization request (its state) to the browser that started it (CSRF). */
export const PENDING_COOKIE = "sf_oidc_pending";

/** requestIsHTTPS reports whether the browser reached us over HTTPS, including behind a TLS-terminating proxy. */
export function requestIsHTTPS(request: Request): boolean {
  if (new URL(request.url).protocol === "https:") return true;
  const forwarded = request.headers.get("x-forwarded-proto")?.split(",")[0]?.trim().toLowerCase();
  return forwarded === "https";
}
