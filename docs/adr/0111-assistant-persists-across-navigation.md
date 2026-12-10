# ADR-0111: The assistant persists across navigation

- **Status:** Accepted
- **Date:** 2026-11-28
- **Extends:** ADR-0107 (the in-site assistant), ADR-0110 (the assistant works), ADR-0105/0108 (the console)

## Context

Opening a work item (or switching a run) closes the assistant: the console's internal links are plain `<a>`/`Anchor`
elements, so every click is a **full page load** that remounts the shell and the assistant, and the panel's open state
is component state (`useState`). A person reading an item loses their conversation. The assistant must stay open while
they move around the console.

## Decision

### 1. Internal navigation is client-side

The console's internal links use **Next.js client-side routing** (`next/link`) instead of plain anchors, so the
`AppShell` — and the assistant mounted in it — **persist across navigation**. External links stay anchors.

### 2. The panel's open state and size are persisted

The assistant's **open/closed state** and **panel size** are persisted **client-side** (browser storage), alongside the
thread (ADR-0110 §3), so even a **hard reload** restores the panel as the person left it. Persistence is bounded,
validated and SSR-guarded, exactly like the thread.

### 3. No new authority

This is presentation only: the assistant still queries and asks, and never approves, decides or answers a gate (rule 8).

## Consequences

- A person can keep the assistant open while they open items and runs; the conversation is not lost.
- Navigation is faster (no full reloads), and the shell does not flicker.
- The client-side persistence seam is the same one that a future server-side conversation store replaces (ADR-0107 §6).

## Alternatives considered

- **Only persist the open state (keep full reloads).** Rejected: full reloads still remount and lose the runtime; client
  routing is the correct behaviour and also removes the reload cost.
- **Server-side state.** Deferred: the console is client-side and unauthenticated in the MVP.
