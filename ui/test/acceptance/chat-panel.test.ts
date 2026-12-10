// Acceptance test for the floating chat panel (ADR-0107 §1, re-skinned with Mantine in ADR-0108 §5, ADR-0100).
// Registry: acceptance/criteria.yaml (AC-M8-1).
import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";

import { AppShell } from "../../src/components/AppShell.tsx";
import { ChatLauncher } from "../../src/components/ChatLauncher.tsx";
import { ChatPanel } from "../../src/components/ChatPanel.tsx";
import { renderInProvider } from "./support.ts";

// AC-M8-1: the dashboard mounts a floating chat panel, opened from a button in the bottom-right corner, that can be
// closed and resized.
test("AC-M8-1: the launcher opens a closable, resizable floating chat panel anchored bottom-right", () => {
  // The launcher: a fixed button in the bottom-right corner, closed state.
  const closedLauncher = renderInProvider(h(ChatLauncher, { open: false, onToggle: () => {} }));
  assert.match(closedLauncher, /position:fixed/);
  assert.match(closedLauncher, /bottom:24px/);
  assert.match(closedLauncher, /right:24px/);
  assert.match(closedLauncher, /Open assistant/); // aria-label
  assert.match(closedLauncher, /aria-expanded="false"/);
  assert.match(closedLauncher, /aria-controls="assistant-chat-panel"/);

  // The launcher mirrors the open state.
  const openLauncher = renderInProvider(h(ChatLauncher, { open: true, onToggle: () => {} }));
  assert.match(openLauncher, /Close assistant/);
  assert.match(openLauncher, /aria-expanded="true"/);

  // Closed: the panel renders nothing (no panel id).
  const closedPanel = renderInProvider(h(ChatPanel, { open: false, onClose: () => {}, children: "thread" }));
  assert.doesNotMatch(closedPanel, /assistant-chat-panel/);

  // Open: a floating panel with a title, a close control, a resize affordance and the thread.
  const openPanel = renderInProvider(h(ChatPanel, { open: true, onClose: () => {}, children: "thread body" }));
  assert.match(openPanel, /Assistant chat/); // aria-label / title
  assert.match(openPanel, /Close chat/); // the close control
  assert.match(openPanel, /Resize chat panel/); // the resize affordance
  assert.match(openPanel, /thread body/); // the thread renders inside
  assert.match(openPanel, /position:fixed/); // floating above the launcher
  assert.match(openPanel, /bottom:96px/); // above the launcher
  assert.match(openPanel, /right:24px/); // bottom-right
  assert.match(openPanel, /id="assistant-chat-panel"/);

  // The shell mounts the assistant on every page (the slot), while staying presentational.
  const shell = renderInProvider(h(AppShell, { children: "page body", assistant: "LAUNCHER" }));
  assert.match(shell, /page body/);
  assert.match(shell, /LAUNCHER/);
});
