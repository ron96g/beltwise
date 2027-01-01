// OIDC sign-in callback (ADR-0220 §1): it validates the state against the pending login, exchanges the authorization
// code with the PKCE verifier, keeps the ID token in a server-side session and sets the HttpOnly session cookie.

import { NextResponse } from "next/server";

import { PENDING_COOKIE, requestIsHTTPS } from "../../../../lib/auth/config";
import { authConfig, discover, exchangeCode, tokenNonce } from "../../../../lib/auth/oidc";
import { clearPendingCookieHeader, cookieValue, createSession, sessionCookieHeader, takePending } from "../../../../lib/auth/session";

export const runtime = "nodejs";
export const dynamic = "force-dynamic";

export async function GET(request: Request): Promise<Response> {
  const config = authConfig();
  const url = new URL(request.url);
  if (config.mode !== "oidc" || !config.issuer || !config.clientId) {
    return NextResponse.redirect(new URL("/", url));
  }
  const loginError = (code: string) => NextResponse.redirect(new URL(`/login?error=${encodeURIComponent(code)}`, url));
  if (url.searchParams.get("error")) return loginError("provider");
  const code = url.searchParams.get("code") ?? "";
  const state = url.searchParams.get("state") ?? "";
  // CSRF: the state must match the HttpOnly pending cookie set when THIS browser started the flow, and the pending
  // login it names must still be live and one-time.
  const bound = cookieValue(request.headers.get("cookie"), PENDING_COOKIE);
  const pending = state && bound === state ? takePending(state) : undefined;
  const clearPending = clearPendingCookieHeader();
  if (!code || !pending) {
    const res = loginError("state");
    res.headers.append("set-cookie", clearPending);
    return res;
  }
  try {
    const { tokenEndpoint } = await discover(config.issuer);
    const tokens = await exchangeCode(config, tokenEndpoint, code, pending.verifier, pending.redirectUri);
    // Replay/ID-token binding: the ID token's nonce must be the one this login sent to the provider.
    if (pending.nonce && tokenNonce(tokens.idToken) !== pending.nonce) {
      const res = loginError("nonce");
      res.headers.append("set-cookie", clearPending);
      return res;
    }
    const session = createSession(tokens.idToken, tokens.expiresIn);
    const res = NextResponse.redirect(new URL(pending.next || "/", url));
    res.headers.append("set-cookie", sessionCookieHeader(session.id, requestIsHTTPS(request)));
    res.headers.append("set-cookie", clearPending);
    return res;
  } catch {
    const res = loginError("exchange");
    res.headers.append("set-cookie", clearPending);
    return res;
  }
}
