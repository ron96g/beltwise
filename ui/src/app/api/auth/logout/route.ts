// Logout (ADR-0220 §1): clears the server-side session and expires the session cookie, then returns to /login.

import { NextResponse } from "next/server";

import { SESSION_COOKIE, clearPendingCookieHeader, clearSessionCookieHeader, cookieValue, deleteSession } from "../../../../lib/auth/session";

export const runtime = "nodejs";
export const dynamic = "force-dynamic";

async function logout(request: Request): Promise<Response> {
  deleteSession(cookieValue(request.headers.get("cookie"), SESSION_COOKIE));
  const res = NextResponse.redirect(new URL("/login", request.url), 303);
  res.headers.append("set-cookie", clearSessionCookieHeader());
  res.headers.append("set-cookie", clearPendingCookieHeader());
  return res;
}

export const GET = logout;
export const POST = logout;
