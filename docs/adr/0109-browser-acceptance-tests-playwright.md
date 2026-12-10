# ADR-0109: Browser acceptance tests for the console (Playwright)

- **Status:** Accepted
- **Date:** 2026-11-28
- **Extends:** ADR-0100 (proof-based verification), ADR-0105/0106/0108 (the console)
- **Supersedes:** the render-only proof of the console's UI criteria (ADR-0106 §2, ADR-0108 §5)

## Context

The console's acceptance tests render components to static markup (`react-dom/server`). That proves content but not
behaviour: it cannot see a client-side fetch, a colour-scheme switch, a resize handle, or a tool registration. A first
real-browser pass (Playwright) immediately found defects the markup tests missed — a client-side cross-origin fetch to
the UI API that **fails CORS**, and **duplicate WebMCP tool registration**. The UI's acceptance criteria must be proven
in a **real browser**.

## Decision

### 1. The console's acceptance tests run in a real browser

A Playwright suite (`@playwright/test`) drives the built Next app in **Chromium** and exercises the console's public
surface. These browser specs **are** the acceptance tests for the console's criteria (AC-M6-3, AC-M7-1..4, AC-M8-1..3,
AC-M9-1..3): the registry points at the Playwright spec files. (AC-M9-4 is the UI API's own Go test, not a browser spec.) The existing render-based tests stay as fast **unit**
tests (`npm test`), not as the acceptance proof.

### 2. The harness is hermetic

`playwright.config.ts` starts, via `webServer`, (a) a small **stub UI API** (the read-only JSON the console consumes)
and (b) the **Next app** built for production and pointed at the stub (`FACTORY_UI_API`). No real cluster, control plane
or model is needed; the browser is the bundled Playwright Chromium (the system `chrome`/snap is unusable here).

### 3. The browser stays behind the single read seam

The browser must **not** fetch the control-plane UI API directly (ADR-0105). The defects this pass found are fixed here:
the console's **online/health** state is derived **server-side** (a Next route/server render), not by a client fetch; the
**page tools' reads** go through a **same-origin** Next proxy (`/api/ui/…`, GET-only, forwarded server-side), never to
the control-plane origin; the **WebMCP tools are registered once** (guarded against a double mount); a **favicon** is
added so the console loads clean.

### 4. Acceptance criteria for the layer

A criterion is `verified` when its **browser** test exists and passes, and the suite fails on any **console error** (so a
regression like the CORS fetch cannot slip through again).

### 5. Deferred (seams, not decisions)

Visual regression snapshots, cross-browser (Firefox/WebKit), accessibility (axe) and performance budgets are **deferred**.
M10 proves behaviour in one real engine.

## Consequences

- The UI criteria are proven the way a user experiences them; a client-side regression is caught.
- The suite needs a browser binary and a build step, so it is slower than the unit tests and runs in the definition of
  done, not on every save.
- The console keeps one server-side read seam (the browser never talks to the control plane directly).

## Alternatives considered

- **Keep render-only tests.** Rejected: they missed real defects.
- **Drive the real control plane + cluster.** Rejected: non-hermetic and slow; a stub API exercises the console.
- **The system Chrome.** Rejected: it is a snap stub; the bundled Playwright Chromium works.
