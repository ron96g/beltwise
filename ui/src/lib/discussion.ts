// Discuss a work item (ADR-0191): the pure parts of the discussion panel — the same-origin routes, the SSE parser and
// the projection of a recorded discussion into the thread the panel shows.

export interface DiscussionFinding {
  path?: string;
  line?: number;
  startLine?: number;
  side?: string;
  severity: string;
  message: string;
  suggestion?: string;
}

export interface DiscussionProposal {
  id: string;
  artifactType: string;
  artifact: string;
  finding: DiscussionFinding;
  state: "proposed" | "confirmed" | "discarded";
  /** The conversation the proposal was made in; a pending one stays listed after a reset. */
  conversation?: number;
  addedTo?: string;
}

export interface DiscussionSummary {
  name: string;
  /** The current conversation's number; turns are its turns only (ADR-0191 §9). */
  conversation?: number;
  /** How many recorded entries earlier conversations hold (kept, not shown). */
  earlierTurns?: number;
  workItem: string;
  agent: string;
  commit?: string;
  phase: string;
  message?: string;
  /** source: reported (the runtime's turns, untrusted) or observed (the factory's markers, ADR-0213). */
  turns: { seq: number; role: string; content: string; source?: "reported" | "observed" }[];
  proposals: DiscussionProposal[];
}

export interface DiscussionEvent {
  turn?: string;
  kind: "text" | "tool-call" | "tool-result" | "note" | "end" | "error" | "status";
  text?: string;
  tool?: string;
  input?: Record<string, unknown>;
}

/** One entry of the thread the panel renders. */
export type ThreadEntry =
  | { kind: "user"; text: string }
  | { kind: "assistant"; text: string; streaming?: boolean }
  | { kind: "tool"; tool: string; input?: Record<string, unknown>; result?: string }
  | { kind: "error"; text: string }
  /** The session was relaunched and primed with this conversation's earlier turns (ADR-0213). */
  | { kind: "resumed"; replayed: number; omitted: number; commit?: string; previousCommit?: string }
  /** The record could not be read on a relaunch: the agent starts without the earlier turns (ADR-0213). */
  | { kind: "history-unavailable"; text: string };

const base = (path: string, ns?: string) => `/api/ui/api/v1/${path}${ns ? `?namespace=${encodeURIComponent(ns)}` : ""}`;

export const discussionRoutes = {
  open: (item: string, ns?: string) => base(`workitems/${encodeURIComponent(item)}/discussion`, ns),
  read: (name: string, ns?: string) => base(`discussions/${encodeURIComponent(name)}`, ns),
  turn: (name: string, ns?: string) => base(`discussions/${encodeURIComponent(name)}/turns`, ns),
  reset: (name: string, ns?: string) => base(`discussions/${encodeURIComponent(name)}/reset`, ns),
  decide: (name: string, id: string, action: "confirm" | "discard", ns?: string) =>
    base(`discussions/${encodeURIComponent(name)}/proposals/${encodeURIComponent(id)}/${action}`, ns),
};

/** parseSSE splits a buffer of Server-Sent Events into parsed events and the unfinished rest. */
export function parseSSE(buffer: string): { events: DiscussionEvent[]; rest: string } {
  const events: DiscussionEvent[] = [];
  const blocks = buffer.split("\n\n");
  const rest = blocks.pop() ?? "";
  for (const block of blocks) {
    for (const line of block.split("\n")) {
      if (!line.startsWith("data: ")) continue;
      try {
        events.push(JSON.parse(line.slice(6)) as DiscussionEvent);
      } catch {
        /* skip */
      }
    }
  }
  return { events, rest };
}

/** toolLabel names what a tool call looked at: `read foo.go (60–69)`, `grep "x"`. */
export function toolLabel(tool: string, input?: Record<string, unknown>): string {
  const path = (input?.path ?? input?.filePath) as string | undefined;
  const offset = typeof input?.offset === "number" ? input.offset : undefined;
  const limit = typeof input?.limit === "number" ? input.limit : undefined;
  if (path) {
    const range = offset !== undefined ? ` (${offset}–${offset + (limit ?? 1) - 1})` : "";
    return `${tool.replace(/^factory_/, "")} ${path}${range}`;
  }
  if (typeof input?.pattern === "string") return `${tool} "${input.pattern}"`;
  return tool.replace(/^factory_/, "");
}

/** applyEvent folds one streamed event into the thread. */
export function applyEvent(thread: ThreadEntry[], e: DiscussionEvent): ThreadEntry[] {
  const out = [...thread];
  const last = out[out.length - 1];
  switch (e.kind) {
    case "text":
      if (last?.kind === "assistant" && last.streaming) out[out.length - 1] = { ...last, text: last.text + (e.text ?? "") };
      else out.push({ kind: "assistant", text: e.text ?? "", streaming: true });
      break;
    case "tool-call":
      if (last?.kind === "assistant" && last.streaming && !last.text.trim()) out.pop();
      out.push({ kind: "tool", tool: e.tool ?? "tool", input: e.input });
      break;
    case "tool-result": {
      for (let i = out.length - 1; i >= 0; i--) {
        const t = out[i];
        if (t?.kind === "tool" && t.result === undefined) {
          out[i] = { ...t, result: e.text ?? "" };
          break;
        }
      }
      break;
    }
    case "end": {
      // The end carries the full answer: it replaces the streamed text of this turn.
      let i = out.length - 1;
      while (i >= 0 && out[i]?.kind !== "user") i--;
      const tail = out.slice(i + 1).filter((t) => t.kind !== "assistant");
      out.splice(i + 1, out.length, ...tail, { kind: "assistant", text: e.text ?? "" });
      break;
    }
    case "error":
      out.push({ kind: "error", text: e.text ?? "the turn failed" });
      break;
  }
  return out;
}

/** threadOf projects a recorded discussion (reported entries) into the thread. */
export function threadOf(turns: DiscussionSummary["turns"]): ThreadEntry[] {
  const out: ThreadEntry[] = [];
  for (const t of turns) {
    if (t.role === "user") out.push({ kind: "user", text: t.content });
    else if (t.role === "assistant") out.push({ kind: "assistant", text: t.content });
    else if (t.role === "error") out.push({ kind: "error", text: t.content });
    else if (t.role === "history-unavailable") out.push({ kind: "history-unavailable", text: t.content });
    else if (t.role === "resumed") {
      let m: { replayed?: number; omitted?: number; commit?: string; previousCommit?: string } = {};
      try {
        m = JSON.parse(t.content);
      } catch {
        /* an unreadable marker still marks the resume */
      }
      out.push({ kind: "resumed", replayed: m.replayed ?? 0, omitted: m.omitted ?? 0, commit: m.commit, previousCommit: m.previousCommit });
    }
    else if (t.role === "tool-call") {
      const space = t.content.indexOf(" ");
      const tool = space > 0 ? t.content.slice(0, space) : t.content;
      let input: Record<string, unknown> | undefined;
      try {
        input = space > 0 ? JSON.parse(t.content.slice(space + 1)) : undefined;
      } catch {
        input = undefined;
      }
      out.push({ kind: "tool", tool, input, result: "" });
    }
  }
  return out;
}

/** resumedNote is the line the thread shows where a relaunched session was primed with the conversation. */
export function resumedNote(e: Extract<ThreadEntry, { kind: "resumed" }>): string {
  let out = `Session resumed — the agent was given the ${e.replayed} earlier messages of this conversation`;
  if (e.omitted) out += ` (${e.omitted} oldest left out)`;
  out += ".";
  if (e.previousCommit && e.commit && e.previousCommit !== e.commit)
    out += ` The code moved from ${e.previousCommit.slice(0, 12)} to ${e.commit.slice(0, 12)}.`;
  return out;
}

/** A passage cited in a turn, with where it came from (ADR-0191 §8). */
export interface Quote {
  text: string;
  source: string;
}

/** composeMessage renders a turn as the agent reads it and the record keeps it (the control plane's discussion.Compose). */
export function composeMessage(text: string, quotes: Quote[]): string {
  let out = "";
  for (const q of quotes) {
    for (const line of q.text.trim().split("\n")) out += `> ${line}\n`;
    if (q.source) out += `>\n> — *${q.source}*\n`;
    out += "\n";
  }
  return out + text;
}

/** The event the selection popover sends to cite a passage in the item's discussion. */
export const CITE_EVENT = "sf-discuss-cite";

/** citeInDiscussion opens the item's discussion panel with the passage attached as a quote. */
export function citeInDiscussion(item: string, quote: Quote): void {
  window.dispatchEvent(new CustomEvent(CITE_EVENT, { detail: { item, quote } }));
}

/** visibleProposals are the ones the panel lists: the current conversation's, and every earlier one still pending. */
export function visibleProposals(s: Pick<DiscussionSummary, "proposals" | "conversation">): DiscussionProposal[] {
  return s.proposals.filter((p) => (p.conversation ?? 0) === (s.conversation ?? 0) || p.state === "proposed");
}

/** sendOnEnter: Enter sends, Shift+Enter is a newline, Ctrl/Cmd+Enter also sends; composing text never sends. */
export function sendOnEnter(e: { key: string; shiftKey: boolean; isComposing?: boolean }): boolean {
  return e.key === "Enter" && !e.shiftKey && !e.isComposing;
}
