// The signed-in user (ADR-0220 §4): the header's user menu reads this to show the user and the logout action. In the
// explicit loopback unauthenticated mode it reports the mode and no user.

import { NextResponse } from "next/server";

import { authConfig } from "../../../../lib/auth/oidc";
import { SESSION_COOKIE, cookieValue, getSession } from "../../../../lib/auth/session";
import { mappedPrincipal } from "../../../../lib/server/auth";

export const runtime = "nodejs";
export const dynamic = "force-dynamic";

export async function GET(request: Request): Promise<Response> {
  const config = authConfig();
  if (config.mode !== "oidc") {
    return NextResponse.json({ mode: "loopback" });
  }
  const session = getSession(cookieValue(request.headers.get("cookie"), SESSION_COOKIE));
  if (!session) return NextResponse.json({ mode: "oidc", user: null }, { status: 401 });
  // The control plane maps the raw IdP groups to internal roles (ADR-0223); groups stay for display/audit only and an
  // unavailable mapping yields no roles (fail closed).
  const mapped = await mappedPrincipal(session.idToken);
  return NextResponse.json({
    mode: "oidc",
    user: {
      subject: session.principal.subject,
      email: session.principal.email,
      displayName: session.principal.displayName,
      groups: mapped?.groups ?? session.principal.groups,
      roles: mapped?.roles ?? [],
    },
  });
}
