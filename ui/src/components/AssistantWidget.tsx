"use client";

// The client wrapper for the in-site assistant (ADR-0107 §1/§3). It owns the open/closed state and the panel size,
// builds the assistant-ui runtime once (streaming through the Next chat route, which reaches the model only via the
// factory proxy), registers the page's WebMCP tools, exposes the same catalog to the chat as frontend tools, and
// renders the launcher and the panel. The open state and the panel size are persisted client-side (ADR-0111 §2), so a
// hard reload restores the panel. All the presentational parts (ChatLauncher, ChatPanel, Thread) stay separate so they
// remain pure and testable.

import { AssistantRuntimeProvider, AuiConfig, Tools, type Toolkit, type ToolDefinition } from "@assistant-ui/react";
import { lastAssistantMessageIsCompleteWithToolCalls } from "ai";
import type { JSONSchema7 } from "json-schema";
import { AssistantChatTransport, useChatRuntime } from "@assistant-ui/ai-sdk";
import { usePathname, useRouter } from "next/navigation";
import { type PointerEvent as ReactPointerEvent, useCallback, useEffect, useMemo, useRef, useState } from "react";

import {
  browserPanelStorage,
  loadPanelState,
  savePanelState,
  MIN_PANEL_HEIGHT,
  MIN_PANEL_WIDTH,
} from "../lib/chat-panel-storage";
import {
  browserThreadStorage,
  clearThreadMessages,
  loadThreadMessages,
  saveThreadMessages,
} from "../lib/chat-thread-storage";
import { PAGE_TOOL_BASE, pageToolkit, registerPageToolsInBrowser, type PageToolDeps } from "../lib/page-tools";
import { ChatLauncher } from "./ChatLauncher";
import { ChatPanel, DEFAULT_HEIGHT, DEFAULT_WIDTH } from "./ChatPanel";
import { Thread } from "./assistant-ui/thread";
import { ActionCard } from "./assistant-ui/ActionCard";
import { SubmitFeedbackCard } from "./assistant-ui/FeedbackCards";
import { ACTION_TOOLS } from "../lib/rivet/actions";
import { pageContextFromLocation } from "../lib/rivet/context";
import { CONTINUE_IN_RIVET_EVENT, explainHandoff, pageSelection, type ExplainHandoff } from "../lib/rivet/page-state";

/** Actions with a dedicated card (ADR-0148); every other action uses the generic confirm card. */
const ACTION_RENDERERS: Record<string, typeof ActionCard> = { submit_feedback: SubmitFeedbackCard as typeof ActionCard };

/** actionToolkit exposes every action as a human tool rendered as a confirm card. */
function actionToolkit(): Toolkit {
  const kit: Record<string, ToolDefinition> = {};
  for (const t of ACTION_TOOLS) {
    kit[t.name] = { type: "human", description: t.description, parameters: t.inputSchema as JSONSchema7, render: ACTION_RENDERERS[t.name] ?? ActionCard };
  }
  return kit;
}

/** currentPageContext is sent with every turn (ADR-0142 §2): the route, the open item's selection and any selected text. */
function currentPageContext() {
  const ctx = pageContextFromLocation(window.location.pathname, window.location.search, window.getSelection?.()?.toString() ?? "");
  const sel = pageSelection();
  const h = explainHandoff();
  if (h && h.item === ctx.item) Object.assign(ctx, { run: h.run, explanation: h.explanation, agent: h.agent });
  return sel.item && sel.item === ctx.item ? { ...ctx, phase: sel.phase ?? ctx.phase, stage: sel.stage ?? ctx.stage, run: sel.run ?? ctx.run } : ctx;
}

interface Size {
  width: number;
  height: number;
}

/** The panel's state before anything is persisted: closed, at its default size. */
const DEFAULT_PANEL_STATE = { open: false, width: DEFAULT_WIDTH, height: DEFAULT_HEIGHT };

/**
 * AssistantWidget mounts the assistant only after the client has hydrated. The widget reads the persisted thread from
 * browser storage (ADR-0110 §3), which the server render cannot see, so rendering it before mount would mismatch the
 * server HTML. Until mounted it renders nothing; the floating launcher is a client-only affordance.
 */
export function AssistantWidget() {
  const [mounted, setMounted] = useState(false);
  useEffect(() => setMounted(true), []);
  if (!mounted) {
    return null;
  }
  return <AssistantWidgetInner />;
}

function AssistantWidgetInner() {
  // The panel's open state and size are persisted client-side (ADR-0111 §2) and rehydrated here; every change writes
  // them back, so a hard reload restores the panel as the person left it. Read once per mount, like the thread.
  const [panelStorage] = useState(() => browserPanelStorage());
  const [initialPanel] = useState(() => loadPanelState(panelStorage, DEFAULT_PANEL_STATE));
  const [open, setOpen] = useState(initialPanel.open);
  const [size, setSize] = useState<Size>({ width: initialPanel.width, height: initialPanel.height });
  const drag = useRef<{ x: number; y: number; size: Size } | null>(null);
  const router = useRouter();
  const pathname = usePathname();

  useEffect(() => {
    savePanelState(panelStorage, { open, width: size.width, height: size.height });
  }, [panelStorage, open, size.width, size.height]);

  // The page tools navigate the dashboard and read through the console's same-origin read proxy (they run in the
  // browser, so they must never fetch the control-plane UI API directly; ADR-0109 §3). The catalog is one source for
  // WebMCP and the chat.
  const deps = useMemo<PageToolDeps>(
    () => ({ navigate: (path) => router.push(path), base: PAGE_TOOL_BASE }),
    [router],
  );

  // A stable per-browser-session id the route forwards to the control plane, so a chat reuses one scoped token across
  // turns instead of minting a fresh one each turn (rule 14).
  const [chatSession] = useState(() => globalThis.crypto?.randomUUID?.() ?? `chat-${Date.now()}`);
  // Build the transport once: useChatRuntime clones an AssistantChatTransport per thread, but the instance itself must
  // be stable across renders.
  const [transport] = useState(
    () => new AssistantChatTransport({
        api: "/api/chat",
        headers: { "x-chat-session": chatSession },
        body: () => ({ pageContext: currentPageContext() }),
      }),
  );
  // The thread is persisted client-side and rehydrated here (ADR-0110 §3): the stored messages seed the runtime, and
  // every finished turn writes the thread back, so a refresh keeps the conversation. Both are read once per mount.
  const [storage] = useState(() => browserThreadStorage());
  const [initialMessages] = useState(() => loadThreadMessages(storage));
  const runtime = useChatRuntime({
    transport,
    messages: initialMessages,
    onFinish: ({ messages }) => saveThreadMessages(storage, messages),
    // A confirmed or cancelled action card is a tool result: continue the turn so Rivet reports it (ADR-0142 §4).
    sendAutomaticallyWhen: lastAssistantMessageIsCompleteWithToolCalls,
  });

  // Register the same catalog the chat uses as the page's WebMCP tools, so a browser agent can actuate the site. The
  // effect re-runs as the page changes, and the signal unregisters the previous registration on cleanup, so a remount
  // (or a React strict-mode double-invoke) never registers a tool twice (ADR-0109 §3).
  useEffect(() => {
    const controller = new AbortController();
    registerPageToolsInBrowser(deps, controller.signal);
    return () => controller.abort();
  }, [deps, pathname]);

  // The page tools (frontend) plus Rivet's action tools (human: a confirm card; never auto-executed, ADR-0142 §4).
  // "Continue in Rivet" (ADR-0144 §4): open the chat with the explain thread so far and a follow-up prompt.
  useEffect(() => {
    const onContinue = (e: Event) => {
      const h = (e as CustomEvent<ExplainHandoff>).detail;
      setOpen(true);
      runtime.thread.composer.setText(`Follow-up for ${h.agent} about "${h.question}": `);
    };
    window.addEventListener(CONTINUE_IN_RIVET_EVENT, onContinue);
    return () => window.removeEventListener(CONTINUE_IN_RIVET_EVENT, onContinue);
  }, [runtime]);

  const toolkit = useMemo(() => ({ ...pageToolkit(deps), ...actionToolkit() }), [deps]);
  const config = useMemo(() => AuiConfig({ tools: Tools({ toolkit }) }), [toolkit]);

  // A new chat cancels a running reply, empties the thread and forgets the persisted copy.
  const onNewChat = useCallback(() => {
    if (runtime.thread.getState().isRunning) {
      runtime.thread.cancelRun();
    }
    runtime.thread.reset();
    clearThreadMessages(storage);
  }, [runtime, storage]);

  const onResizeStart = useCallback(
    (event: ReactPointerEvent<HTMLDivElement>) => {
      event.preventDefault();
      drag.current = { x: event.clientX, y: event.clientY, size };
      const onMove = (move: PointerEvent) => {
        const start = drag.current;
        if (!start) {
          return;
        }
        // The panel is anchored bottom-right, so dragging the top-left corner left/up grows its width/height.
        setSize({
          width: Math.max(MIN_PANEL_WIDTH, start.size.width - (move.clientX - start.x)),
          height: Math.max(MIN_PANEL_HEIGHT, start.size.height - (move.clientY - start.y)),
        });
      };
      const onUp = () => {
        drag.current = null;
        window.removeEventListener("pointermove", onMove);
        window.removeEventListener("pointerup", onUp);
      };
      window.addEventListener("pointermove", onMove);
      window.addEventListener("pointerup", onUp);
    },
    [size],
  );

  // Keyboard resizing (the handle's arrow keys) adjusts the size by a delta; the drag path uses the pointer.
  const onResizeBy = useCallback((deltaWidth: number, deltaHeight: number) => {
    setSize((current) => ({
      width: Math.max(MIN_PANEL_WIDTH, current.width + deltaWidth),
      height: Math.max(MIN_PANEL_HEIGHT, current.height + deltaHeight),
    }));
  }, []);

  return (
    <AssistantRuntimeProvider runtime={runtime} config={config}>
      <ChatLauncher open={open} onToggle={() => setOpen((v) => !v)} />
      <ChatPanel
        open={open}
        onClose={() => setOpen(false)}
        onNewChat={onNewChat}
        onResizeStart={onResizeStart}
        onResizeBy={onResizeBy}
        width={size.width}
        height={size.height}
      >
        <Thread />
      </ChatPanel>
    </AssistantRuntimeProvider>
  );
}
