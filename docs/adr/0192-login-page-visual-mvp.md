# ADR-0192: The login page (visual MVP)

- **Status:** Accepted
- **Date:** 2026-12-01
- **Builds on:** ADR-0108 (Mantine console), ADR-0109 (browser acceptance tests), ADR-0130 (neon theme), rule 9
  (auth-ready, not implemented)

## Context

The console has no front door. Authentication is a later increment (rule 9), but the console should already open on a
sign-in page with a memorable first impression: a realistic star field, a supernova in the middle, a zoom into it, and
then the sign-in form. This item builds that page **visually only** — no credential check, no session, no `Principal`.

## Decision

### 1. A bare route outside the app shell

`/login` is a **bare route** (`ui/src/lib/bare-routes.ts`): `Providers` renders it without `ConnectedAppShell` and the
assistant, so the page is full-screen and makes none of the shell's UI API reads. Further full-screen pages are added to
that list, not by branching in the shell.

### 2. The scene: three.js, driven by a pure timeline

The scene uses [three.js](https://threejs.org/) (`three`, `three/addons` post-processing). Its timing lives in a pure
function (`ui/src/lib/login-timeline.ts`, `frameAt(t, reduced)`), so the phase order is unit-testable and the scene only
renders what it is told:

```mermaid
flowchart LR
  S[stars<br/>0–2.5 s: sky fades in] --> N[supernova<br/>2.5–5.5 s: progenitor brightens,<br/>detonation flash, shell expands]
  N --> Z[zoom<br/>5.5–9 s: camera flies in]
  Z --> L[login<br/>card pops up; ambient motion behind it]
```

- **Stars:** a seeded sky (same on every visit) of stellar-class colours (O–M blackbody tints), a power-law brightness,
  per-star twinkle, a Milky Way band with faint procedural dust, and a near layer that parallaxes during the zoom.
- **Supernova:** a progenitor that brightens, a flash with diffraction spikes, and a filamentary shell (simplex-noise
  fBm; oxygen-teal rim, hydrogen/sulfur filaments) that expands and slowly evolves; bloom via `UnrealBloomPass`.
- **Ambient motion** once the login is up — visible but calm: a slow orbit around the remnant, a slow dolly, the
  remnant rotating and breathing, twinkling stars, and a rare faint shooting star (full motion only).
- **Scene time** starts only after every shader is compiled (`compileAsync`) and advances by at most 1/10 s per frame,
  so a slow first compile or a stall never skips part of the intro (it plays slower instead).
- The current phase and motion are exposed as `data-phase` / `data-motion` on the scene element.
- **Skip:** a click, any key, or the *Skip intro* button jump to the end.
- **Reduced motion** (`prefers-reduced-motion: reduce`) plays a **gentle** intro rather than none: the same phases with
  the flash capped low (no bright flash), a slower and softer zoom (≈11 s), a calmer orbit and no shooting stars; the
  card fades in instead of popping. **No WebGL** (probed on a throwaway canvas so three.js never logs an error) shows
  the form at once over a CSS gradient.

### 3. The form is a stub

Email, password, *Sign in*. Submitting checks nothing, sends the credentials nowhere, and navigates to `/`; the card says
so. Nothing redirects to `/login` yet. When auth lands, its ADR replaces the submit handler with a real sign-in that
yields a `Principal` and adds the redirect.

## Consequences

- `three` (and `@types/three`) are UI dependencies, loaded only by the `/login` route's bundle.
- The page is proven in a real browser (Playwright, WebGL via the bundled Chromium) by AC-M42-1..5.
- No security property changes: the page has no authority and is not a gate on anything.

## Amendment (2027-01-01)

The shipped scene is an **orbital sunrise over an Earth-like planet** (NASA-derived day/night/cloud/ocean textures, a
ray-marched atmosphere, a sun rising over the limb, and a camera descent into a low orbit) with the phase order
`stars → sunrise → zoom → login`, rather than the supernova imagery described above. The timeline contract, the
`data-phase`/`data-motion` exposition, skip, reduced-motion and no-WebGL behaviour are unchanged; the browser criteria
AC-M42-1/3 and the page comment follow the implemented `sunrise` phase. ADR-0220 later replaces the stub sign-in submit
with real OIDC.
