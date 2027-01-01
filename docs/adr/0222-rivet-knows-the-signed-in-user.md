# ADR-0222: Rivet knows the signed-in user in its page context

- **Status:** Accepted — amended by ADR-0223 (the viewer carries mapped internal `roles` beside raw `groups`; the prompt note matches roles against gate approver roles)
- **Date:** 2027-01-01
- **Amends:** ADR-0142 §2 (page context)
- **Builds on:** ADR-0220 (OIDC identity, `Principal`), ADR-0221 (collaboration keeps identity and owner, no peer threads)

## Context

Rivet receives a sanitized client-built page context (route, active item, phase/stage/run, selection) and can call
`get_page_context`. After ADR-0220 the console knows the signed-in user from the server-side OIDC session, so the
assistant could be more helpful — answering who is signed in, whether a gate's approver role matches the user's groups,
or whose item it is — but the page context did not carry the identity. The page context is untrusted browser input, so
identity must never be taken from it.

## Decision

The chat route enriches the **sanitized** page context with the verified session principal, server-side:
`viewer { subject, email?, displayName?, groups? }` (bounded). `sanitizePageContext` deliberately ignores any
client-supplied `viewer`; in loopback unauthenticated mode there is no session, so `viewer` is absent. The enriched
context is used for Rivet's system note (the signed-in user plus the reminder that authority is enforced server-side)
and returned by `get_page_context` (tool description updated). No token or secret is exposed; `groups` are
informational, and the UI listener's `SubjectAccessReview`, approver checks and owner checks remain authoritative.

## Consequences

- Rivet can accurately answer identity/permission questions and tailor guidance (e.g. "only a tech-lead can approve
  this gate; you are Bob") without guessing from the item.
- No new authority and no trusted client identity: the browser still only sends the page's location/selection, and a
  forged `viewer` in the request body is dropped.
- Proven by AC-M45-12 (`ui/test/acceptance/rivet.test.ts`).
