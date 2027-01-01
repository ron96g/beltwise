// The console's front door (ADR-0220 §1): in OIDC mode an unauthenticated request is redirected to /login (pages) or
// answered 401 (API routes). The session's validity is checked server-side by every route/proxy; this middleware only
// keeps unauthenticated navigation off the console pages. In loopback unauthenticated mode nothing is redirected.

import { NextResponse, type NextRequest } from "next/server";

import { SESSION_COOKIE, authConfig } from "./lib/auth/config";

const PUBLIC_PREFIXES = ["/login", "/api/auth", "/api/health", "/_next/", "/icon.svg", "/favicon.ico"];

export function middleware(request: NextRequest) {
  if (authConfig().mode !== "oidc") return NextResponse.next();
  const { pathname } = request.nextUrl;
  if (PUBLIC_PREFIXES.some((p) => pathname === p || pathname.startsWith(p))) return NextResponse.next();
  const hasSession = Boolean(request.cookies.get(SESSION_COOKIE)?.value);
  if (hasSession) return NextResponse.next();
  if (pathname.startsWith("/api/")) {
    return NextResponse.json({ error: "unauthenticated" }, { status: 401 });
  }
  const target = request.nextUrl.clone();
  target.pathname = "/login";
  target.search = "";
  return NextResponse.redirect(target);
}

export const config = {
  matcher: ["/((?!_next/static|_next/image).*)"],
};
