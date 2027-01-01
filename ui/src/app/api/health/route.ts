// The console's health probe (ADR-0109 §3). It runs server-side and reaches the UI API from the Next server, so the
// browser never talks to the control plane directly (the single read seam, ADR-0105). The client reads this same-origin
// route to drive the header's live indicator, instead of fetching the UI API from the browser (which fails CORS).

import { UI_API_BASE } from "../../../lib/api";
import { serverAuthHeaders } from "../../../lib/server/auth";

// The probe must never be cached: it reports whether the UI API is reachable right now.
export const dynamic = "force-dynamic";

export async function GET(): Promise<Response> {
  let online = false;
  try {
    // In OIDC mode the UI listener requires the signed-in user's bearer token (ADR-0220 §1); in loopback mode this
    // adds no header.
    const res = await fetch(`${UI_API_BASE}/api/v1/workitems`, { cache: "no-store", headers: await serverAuthHeaders() });
    online = res.ok;
  } catch {
    online = false;
  }
  return Response.json({ online });
}
