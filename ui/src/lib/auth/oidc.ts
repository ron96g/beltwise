// OIDC sign-in helpers (ADR-0220 §1, ADR-0197 T1). Pure and server-side: authorization code + PKCE (S256), the
// authorize URL, the token exchange and the Principal decoded from the ID token for display. The control plane verifies
// every token (JWKS, issuer, audience, expiry) on every request, so the console never trusts a token's claims for
// authorization — only to label the signed-in user.

import { createHash, randomBytes } from "node:crypto";

import { authConfig, type AuthConfig, type AuthMode, type Env } from "./config";

export { authConfig };
export type { AuthConfig, AuthMode, Env };

/** pkceVerifier returns a high-entropy RFC 7636 code verifier (43 chars of base64url is the minimum). */
export function pkceVerifier(): string {
  return base64url(randomBytes(32));
}

/** pkceChallenge is the S256 code challenge of a verifier. */
export function pkceChallenge(verifier: string): string {
  return base64url(createHash("sha256").update(verifier).digest());
}

/** randomState returns a high-entropy OAuth state value. */
export function randomState(): string {
  return base64url(randomBytes(24));
}

/** authorizeUrl builds the provider's authorization endpoint URL for the code flow with PKCE and a nonce. */
export function authorizeUrl(config: AuthConfig, authorizationEndpoint: string, redirectUri: string, state: string, challenge: string, nonce = ""): string {
  if (!config.issuer || !config.clientId) throw new Error("OIDC is not configured");
  const url = new URL(authorizationEndpoint);
  url.searchParams.set("response_type", "code");
  url.searchParams.set("client_id", config.clientId);
  url.searchParams.set("redirect_uri", redirectUri);
  url.searchParams.set("scope", config.scopes);
  url.searchParams.set("state", state);
  url.searchParams.set("code_challenge", challenge);
  url.searchParams.set("code_challenge_method", "S256");
  if (nonce) url.searchParams.set("nonce", nonce);
  return url.toString();
}

interface Discovery {
  authorization_endpoint?: string;
  token_endpoint?: string;
}

type Fetch = (input: string, init?: RequestInit) => Promise<Response>;

/** discover reads the issuer's discovery document (authorization and token endpoints). */
export async function discover(issuer: string, fetchImpl: Fetch = fetch): Promise<{ authorizationEndpoint: string; tokenEndpoint: string }> {
  const base = issuer.replace(/\/+$/, "");
  try {
    const res = await fetchImpl(`${base}/.well-known/openid-configuration`, { cache: "no-store" });
    if (res.ok) {
      const doc = (await res.json()) as Discovery;
      if (doc.authorization_endpoint && doc.token_endpoint) {
        return { authorizationEndpoint: doc.authorization_endpoint, tokenEndpoint: doc.token_endpoint };
      }
    }
  } catch {
    // fall through to the conventional endpoints
  }
  return { authorizationEndpoint: `${base}/authorize`, tokenEndpoint: `${base}/token` };
}

export interface TokenResponse {
  idToken: string;
  accessToken: string;
  expiresIn: number;
}

/** exchangeCode exchanges an authorization code (with its PKCE verifier) for tokens. */
export async function exchangeCode(config: AuthConfig, tokenEndpoint: string, code: string, verifier: string, redirectUri: string, fetchImpl: Fetch = fetch): Promise<TokenResponse> {
  const form = new URLSearchParams({
    grant_type: "authorization_code",
    code,
    redirect_uri: redirectUri,
    client_id: config.clientId ?? "",
    code_verifier: verifier,
  });
  if (config.clientSecret) form.set("client_secret", config.clientSecret);
  const res = await fetchImpl(tokenEndpoint, {
    method: "POST",
    headers: { "content-type": "application/x-www-form-urlencoded", accept: "application/json" },
    body: form.toString(),
    cache: "no-store",
  });
  const text = await res.text();
  if (!res.ok) throw new Error(`token endpoint answered ${res.status}: ${text.slice(0, 200)}`);
  const data = JSON.parse(text) as { id_token?: string; access_token?: string; expires_in?: number; token_type?: string };
  const idToken = data.id_token || "";
  if (!idToken) throw new Error("the token endpoint returned no id_token");
  return { idToken, accessToken: data.access_token || idToken, expiresIn: data.expires_in ?? 3600 };
}

/** Principal is the signed-in user as the console shows them (the control plane verifies tokens for authority). */
export interface Principal {
  issuer: string;
  subject: string;
  email?: string;
  displayName?: string;
  groups: string[];
}

/** tokenClaims decodes an ID token's JSON payload (shape only; the control plane verifies tokens for authority). */
export function tokenClaims(idToken: string): Record<string, unknown> {
  const parts = idToken.split(".");
  if (parts.length !== 3) throw new Error("not a JWT");
  return JSON.parse(Buffer.from(parts[1]!, "base64url").toString("utf8")) as Record<string, unknown>;
}

/** tokenNonce reads the `nonce` claim from an ID token (the value the login route sent to the provider). */
export function tokenNonce(idToken: string): string {
  const n = tokenClaims(idToken).nonce;
  return typeof n === "string" ? n : "";
}

/** decodePrincipal reads the ID token's claims for the session's display label. Unverified: authority is the control
 * plane's verification on every API call. */
export function decodePrincipal(idToken: string): Principal {
  const payload = tokenClaims(idToken);
  const groups = Array.isArray(payload.groups) ? payload.groups.filter((g): g is string => typeof g === "string") : [];
  const str = (v: unknown) => (typeof v === "string" ? v : undefined);
  return {
    issuer: str(payload.iss) ?? "",
    subject: str(payload.sub) ?? "",
    email: str(payload.email),
    displayName: str(payload.name) ?? str(payload.preferred_username),
    groups,
  };
}

/** principalLabel is the display label of a signed-in user. */
export function principalLabel(p: Pick<Principal, "email" | "displayName" | "subject">): string {
  return p.email || p.displayName || p.subject;
}

function base64url(buf: Buffer): string {
  return buf.toString("base64").replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}
