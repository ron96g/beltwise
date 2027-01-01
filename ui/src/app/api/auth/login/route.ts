// OIDC sign-in start (ADR-0220 §1, ADR-0197 T1): it generates the PKCE verifier and state, remembers them server-side
// for the callback, and redirects the browser to the provider's authorization endpoint (authorization code + S256).

import { NextResponse } from "next/server";

import { requestIsHTTPS } from "../../../../lib/auth/config";
import { authConfig, authorizeUrl, discover, pkceChallenge, pkceVerifier, randomState } from "../../../../lib/auth/oidc";
import { pendingCookieHeader, putPending } from "../../../../lib/auth/session";

export const runtime = "nodejs";
export const dynamic = "force-dynamic";

export async function GET(request: Request): Promise<Response> {
  const config = authConfig();
  const url = new URL(request.url);
  if (config.mode !== "oidc" || !config.issuer || !config.clientId) {
    // Loopback unauthenticated mode: there is no identity provider; sign-in enters the console as before.
    return NextResponse.redirect(new URL("/", url));
  }
  const redirectUri = config.redirectUri || `${url.origin}/api/auth/callback`;
  const state = randomState();
  const verifier = pkceVerifier();
  const challenge = pkceChallenge(verifier);
  const nonce = randomState();
  putPending({ state, verifier, nonce, redirectUri, next: safeNext(url.searchParams.get("next")) });
  const { authorizationEndpoint } = await discover(config.issuer);
  const res = NextResponse.redirect(authorizeUrl(config, authorizationEndpoint, redirectUri, state, challenge, nonce));
  // CSRF binding: the state is tied to this browser via an HttpOnly cookie the callback must echo.
  res.headers.append("set-cookie", pendingCookieHeader(state, requestIsHTTPS(request)));
  return res;
}

/** safeNext only allows a single-leading-slash local path (no protocol-relative, backslash or control characters). */
export function safeNext(next: string | null): string {
  if (!next || /[\x00-\x1f\x7f\\]/.test(next) || !next.startsWith("/") || next.startsWith("//")) return "/";
  return next;
}
