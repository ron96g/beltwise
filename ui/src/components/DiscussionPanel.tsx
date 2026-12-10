"use client";

// Discuss a work item with a live agent (ADR-0191 §7): a Discuss button and a non-modal, resizable right-hand panel
// beside the item page, so the human can keep the forge open next to it. Answers stream in and render as Markdown with
// Mermaid; tool calls are collapsible parts; a proposed finding is a card the human adds to the review or discards.

import { ActionIcon, Badge, Box, Button, Card, CloseButton, Group, Modal, ScrollArea, Select, Stack, Text, Textarea, Title, Tooltip } from "@mantine/core";
import { IconArrowsMaximize, IconArrowsMinimize, IconMessagePlus, IconMessages, IconX } from "@tabler/icons-react";
import { useCallback, useEffect, useRef, useState } from "react";

import {
  CITE_EVENT,
  applyEvent,
  composeMessage,
  discussionRoutes,
  sendOnEnter,
  visibleProposals,
  resumedNote,
  type Quote,
  parseSSE,
  threadOf,
  toolLabel,
  type DiscussionProposal,
  type DiscussionSummary,
  type ThreadEntry,
} from "../lib/discussion";
import { MarkdownView } from "./Markdown";
import { SelectionLayer } from "./SelectionLayer";

const OPEN_KEY = (item: string) => `sf-discussion-open:${item}`;
const WIDTH_KEY = "sf-discussion-width";
const MAX_KEY = "sf-discussion-maximized";
const MIN_WIDTH = 360;
const DEFAULT_WIDTH = 560;

function readWidth(): number {
  if (typeof window === "undefined") return DEFAULT_WIDTH;
  const n = Number(window.localStorage.getItem(WIDTH_KEY));
  return n >= MIN_WIDTH ? n : DEFAULT_WIDTH;
}

/** DiscussButton opens the item's discussion panel; the panel keeps itself open across the item's tabs. */
export function DiscussButton({ item, namespace }: { item: string; namespace?: string }) {
  const [open, setOpen] = useState(false);
  // Cited passages wait here while the panel opens, so a citation is never lost (ADR-0191 §8).
  const [quotes, setQuotes] = useState<Quote[]>([]);
  useEffect(() => {
    setOpen(window.localStorage.getItem(OPEN_KEY(item)) === "1");
    const onOpen = (e: Event) => {
      if ((e as CustomEvent<string>).detail === item) setOpen(true);
    };
    const onCite = (e: Event) => {
      const { item: target, quote } = (e as CustomEvent<{ item: string; quote: Quote }>).detail;
      if (target !== item) return;
      setOpen(true);
      setQuotes((qs) => (qs.some((q) => q.text === quote.text && q.source === quote.source) ? qs : [...qs, quote]));
    };
    window.addEventListener("sf-discuss", onOpen);
    window.addEventListener(CITE_EVENT, onCite);
    return () => {
      window.removeEventListener("sf-discuss", onOpen);
      window.removeEventListener(CITE_EVENT, onCite);
    };
  }, [item]);
  useEffect(() => {
    window.localStorage.setItem(OPEN_KEY(item), open ? "1" : "0");
  }, [item, open]);
  return (
    <>
      <Button size="xs" variant={open ? "filled" : "default"} leftSection={<IconMessages size={14} />} onClick={() => setOpen((o) => !o)} data-discuss-button={item}>
        Discuss
      </Button>
      {open && <DiscussionPanel item={item} namespace={namespace} quotes={quotes} onQuotes={setQuotes} onClose={() => setOpen(false)} />}
    </>
  );
}

/** openDiscussion asks the item's Discuss button to open the panel (e.g. from a review report). */
export function openDiscussion(item: string): void {
  window.dispatchEvent(new CustomEvent("sf-discuss", { detail: item }));
}

function ToolPart({ entry }: { entry: Extract<ThreadEntry, { kind: "tool" }> }) {
  return (
    <details className="sf-discussion-tool" data-tool-part={entry.tool}>
      <summary>
        <Text span size="xs" ff="monospace" c="dimmed">
          ⚙ {toolLabel(entry.tool, entry.input)}
          {entry.result === undefined ? " …" : ""}
        </Text>
      </summary>
      <Text size="xs" ff="monospace" component="pre" style={{ whiteSpace: "pre-wrap", margin: 0 }}>
        {JSON.stringify(entry.input ?? {}, null, 2)}
        {entry.result ? `\n→ ${entry.result}` : ""}
      </Text>
    </details>
  );
}

function ProposalCard({ proposal, onDecide }: { proposal: DiscussionProposal; onDecide: (p: DiscussionProposal, action: "confirm" | "discard", edit?: { severity: string; message: string }) => Promise<string | undefined> }) {
  const [severity, setSeverity] = useState(proposal.finding.severity);
  const [message, setMessage] = useState(proposal.finding.message);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const where = proposal.finding.path ? `${proposal.finding.path}${proposal.finding.line ? `:${proposal.finding.line}` : ""}` : "general";
  const decide = async (action: "confirm" | "discard") => {
    setBusy(true);
    setError(await onDecide(proposal, action, { severity, message }));
    setBusy(false);
  };
  return (
    <Card withBorder padding="sm" radius="md" data-proposal={proposal.id} data-proposal-state={proposal.state}>
      <Group justify="space-between" mb={4}>
        <Text size="sm" fw={600}>
          Proposed finding · <Text span ff="monospace" size="sm">{where}</Text>
        </Text>
        <Badge size="sm" variant="light" color={proposal.state === "confirmed" ? "green" : proposal.state === "discarded" ? "gray" : "blue"}>
          {proposal.state === "confirmed" ? "added to review" : proposal.state}
        </Badge>
      </Group>
      {proposal.state === "proposed" ? (
        <Stack gap={6}>
          <Select size="xs" data={["blocking", "non-blocking"]} value={severity} onChange={(v) => v && setSeverity(v)} aria-label="Severity" allowDeselect={false} />
          <Textarea size="xs" autosize minRows={2} value={message} onChange={(e) => setMessage(e.currentTarget.value)} aria-label="Finding message" />
          {proposal.finding.suggestion && <MarkdownView>{"```\n" + proposal.finding.suggestion + "\n```"}</MarkdownView>}
          {error && (
            <Text size="xs" c="red" data-proposal-error>
              {error}
            </Text>
          )}
          <Group gap="xs">
            <Button size="xs" loading={busy} onClick={() => void decide("confirm")} data-proposal-confirm>
              Add to review
            </Button>
            <Button size="xs" variant="default" disabled={busy} onClick={() => void decide("discard")}>
              Discard
            </Button>
          </Group>
          <Text size="xs" c="dimmed">
            Adds the finding to the {proposal.artifactType}; the factory posts it after the review gate is approved.
          </Text>
        </Stack>
      ) : (
        <Text size="sm">{proposal.finding.message}</Text>
      )}
    </Card>
  );
}

export function DiscussionPanel({
  item,
  namespace,
  quotes = [],
  onQuotes = () => {},
  onClose,
}: {
  item: string;
  namespace?: string;
  quotes?: Quote[];
  onQuotes?: (q: Quote[]) => void;
  onClose: () => void;
}) {
  const [summary, setSummary] = useState<DiscussionSummary>();
  const [thread, setThread] = useState<ThreadEntry[]>([]);
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [status, setStatus] = useState<string>();
  const [error, setError] = useState<string>();
  const [width, setWidth] = useState(DEFAULT_WIDTH);
  const viewport = useRef<HTMLDivElement>(null);
  const [maximized, setMaximized] = useState(false);
  const [navRight, setNavRight] = useState(0);
  const [confirmReset, setConfirmReset] = useState(false);

  useEffect(() => {
    setWidth(readWidth());
    setMaximized(window.localStorage.getItem(MAX_KEY) === "1");
  }, []);
  // Maximized covers the content area right of the navbar; the navbar and the header stay visible.
  useEffect(() => {
    if (!maximized) return;
    const measure = () => setNavRight(document.querySelector(".mantine-AppShell-navbar")?.getBoundingClientRect().right ?? 0);
    measure();
    window.addEventListener("resize", measure);
    return () => window.removeEventListener("resize", measure);
  }, [maximized]);
  const toggleMaximized = () => {
    setMaximized((m) => {
      window.localStorage.setItem(MAX_KEY, m ? "0" : "1");
      return !m;
    });
  };
  // Side by side, not on top: the page reflows into the space left of the panel while it is open.
  useEffect(() => {
    if (maximized) return;
    const body = document.body;
    const prev = body.style.paddingRight;
    body.style.paddingRight = `${width}px`;
    return () => {
      body.style.paddingRight = prev;
    };
  }, [width, maximized]);

  const refresh = useCallback(
    async (name: string) => {
      const res = await fetch(discussionRoutes.read(name, namespace), { cache: "no-store" });
      if (res.ok) setSummary((await res.json()) as DiscussionSummary);
    },
    [namespace],
  );

  useEffect(() => {
    let cancelled = false;
    void (async () => {
      const res = await fetch(discussionRoutes.open(item, namespace), { method: "POST" });
      if (cancelled) return;
      if (!res.ok) {
        setError(await res.text());
        return;
      }
      const s = (await res.json()) as DiscussionSummary;
      setSummary(s);
      setThread(threadOf(s.turns));
    })();
    return () => {
      cancelled = true;
    };
  }, [item, namespace]);

  useEffect(() => {
    viewport.current?.scrollTo({ top: viewport.current.scrollHeight });
  }, [thread, summary?.proposals.length]);

  const send = async () => {
    const question = text.trim();
    if (!question || !summary || busy) return;
    const cited = quotes;
    setText("");
    onQuotes([]);
    setBusy(true);
    setError(undefined);
    setThread((t) => [...t, { kind: "user", text: composeMessage(question, cited) }]);
    try {
      const res = await fetch(discussionRoutes.turn(summary.name, namespace), {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ text: question, quotes: cited }),
      });
      if (!res.ok || !res.body) {
        const failure = (await res.text()) || `the turn failed (${res.status})`;
        setThread((t) => [...t, { kind: "error", text: failure }]);
        return;
      }
      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let buffer = "";
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        const parsed = parseSSE(buffer + decoder.decode(value, { stream: true }));
        buffer = parsed.rest;
        for (const e of parsed.events) {
          if (e.kind === "status") setStatus(e.text);
          else {
            setStatus(undefined);
            setThread((t) => applyEvent(t, e));
          }
        }
      }
    } finally {
      setStatus(undefined);
      setBusy(false);
      await refresh(summary.name);
    }
  };

  // A new conversation in the same warm host: nothing is relaunched or deleted (ADR-0191 §9).
  const reset = async () => {
    setConfirmReset(false);
    if (!summary) return;
    const res = await fetch(discussionRoutes.reset(summary.name, namespace), { method: "POST" });
    if (!res.ok) {
      setError(await res.text());
      return;
    }
    setSummary((await res.json()) as DiscussionSummary);
    setThread([]);
  };

  const decide = async (p: DiscussionProposal, action: "confirm" | "discard", edit?: { severity: string; message: string }) => {
    if (!summary) return "no discussion";
    const res = await fetch(discussionRoutes.decide(summary.name, p.id, action, namespace), {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: action === "confirm" ? JSON.stringify(edit ?? {}) : "{}",
    });
    if (!res.ok) {
      const body = await res.text();
      try {
        return (JSON.parse(body) as { violations?: string[] }).violations?.join("; ") ?? body;
      } catch {
        return body;
      }
    }
    await refresh(summary.name);
    return undefined;
  };

  const startResize = (e: React.PointerEvent) => {
    e.preventDefault();
    const startX = e.clientX;
    const startW = width;
    const move = (ev: PointerEvent) => {
      const next = Math.max(MIN_WIDTH, Math.min(window.innerWidth - 200, startW + (startX - ev.clientX)));
      setWidth(next);
      window.localStorage.setItem(WIDTH_KEY, String(next));
    };
    const up = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
  };

  const phase = status === "warming" ? "Warming up" : summary?.phase ?? "Opening";
  return (
    <Box
      component="aside"
      aria-label="Discussion"
      data-discussion-panel={item}
      data-maximized={maximized ? "true" : "false"}
      style={{
        position: "fixed",
        top: 60,
        right: 0,
        bottom: 0,
        ...(maximized ? { left: navRight } : { width }),
        zIndex: 150,
        display: "flex",
        flexDirection: "column",
        background: "var(--mantine-color-body)",
        borderLeft: "1px solid var(--mantine-color-default-border)",
        boxShadow: "-4px 0 16px rgba(0,0,0,0.15)",
      }}
    >
      {maximized ? null : <Box
        onPointerDown={startResize}
        data-discussion-resize
        role="separator"
        aria-orientation="vertical"
        style={{ position: "absolute", left: -4, top: 0, bottom: 0, width: 8, cursor: "ew-resize", zIndex: 2, touchAction: "none" }}
      />}
      <Group justify="space-between" p="sm" style={{ borderBottom: "1px solid var(--mantine-color-default-border)" }}>
        <Stack gap={0}>
          <Title order={5}>Discuss {item}</Title>
          <Text size="xs" c="dimmed" ff="monospace">
            {summary?.agent ?? "discussion"}
            {summary?.commit ? ` @ ${summary.commit.slice(0, 12)}` : ""}
          </Text>
        </Stack>
        <Group gap="xs">
          <Badge size="sm" variant="light" color={phase === "Ready" ? "green" : phase === "Failed" ? "red" : "yellow"} data-discussion-phase>
            {phase}
          </Badge>
          <Tooltip label="New conversation (the session stays warm)">
            <ActionIcon variant="subtle" aria-label="New conversation" onClick={() => setConfirmReset(true)} disabled={!summary} data-discussion-reset>
              <IconMessagePlus size={16} />
            </ActionIcon>
          </Tooltip>
          <ActionIcon
            variant="subtle"
            aria-label={maximized ? "Restore discussion" : "Maximize discussion"}
            onClick={toggleMaximized}
            data-discussion-maximize
          >
            {maximized ? <IconArrowsMinimize size={16} /> : <IconArrowsMaximize size={16} />}
          </ActionIcon>
          <CloseButton aria-label="Close discussion" onClick={onClose} />
        </Group>
      </Group>
      <Modal opened={confirmReset} onClose={() => setConfirmReset(false)} title="Start a new conversation?" zIndex={400} centered>
        <Text size="sm" mb="md">
          The agent forgets this conversation; the warm session, its checkout and the record stay. Pending proposed findings
          stay listed.
        </Text>
        <Group justify="flex-end">
          <Button variant="default" size="xs" onClick={() => setConfirmReset(false)}>
            Cancel
          </Button>
          <Button size="xs" onClick={() => void reset()} data-discussion-reset-confirm>
            New conversation
          </Button>
        </Group>
      </Modal>
      <ScrollArea style={{ flex: 1 }} viewportRef={viewport} p="sm">
        <Stack gap="sm">
          {summary?.earlierTurns ? (
            <Text size="xs" c="dimmed" data-earlier-conversations>
              {summary.earlierTurns} earlier messages are in previous conversations (kept in the record).
            </Text>
          ) : null}
          {thread.length === 0 && (
            <Text size="sm" c="dimmed">
              Ask why something was done, whether another option is better, or tell the agent to check a line. It reads the
              item's code (read-only) and artifacts. Ask it to add a point to the review and it proposes a finding for you to
              confirm.
            </Text>
          )}
          {thread.map((entry, i) =>
            entry.kind === "user" ? (
              <Card key={i} padding="xs" radius="md" bg="var(--mantine-color-default-hover)" data-thread-user>
                <MarkdownView>{entry.text}</MarkdownView>
              </Card>
            ) : entry.kind === "assistant" ? (
              <Box key={i} data-thread-assistant>
                <SelectionLayer cite={{ item, source: "discussion answer" }}>
                  <MarkdownView>{entry.text}</MarkdownView>
                </SelectionLayer>
              </Box>
            ) : entry.kind === "tool" ? (
              <ToolPart key={i} entry={entry} />
            ) : entry.kind === "history-unavailable" ? (
              <Text key={i} size="xs" c="dimmed" ta="center" title={entry.text} data-thread-history-unavailable>
                Earlier history could not be loaded — the agent starts without it.
              </Text>
            ) : entry.kind === "resumed" ? (
              <Text key={i} size="xs" c="dimmed" ta="center" data-thread-resumed>
                {resumedNote(entry)}
              </Text>
            ) : (
              <Text key={i} size="sm" c="red" data-thread-error>
                {entry.text}
              </Text>
            ),
          )}
          {thread.length > 0 && phase.startsWith("Warming") && (
            <Text size="xs" c="dimmed" ta="center" data-discussion-resuming>
              Starting the session — the conversation continues where it stopped.
            </Text>
          )}
          {(summary ? visibleProposals(summary) : []).map((p) => (
            <ProposalCard key={p.id} proposal={p} onDecide={decide} />
          ))}
          {error && (
            <Text size="sm" c="red">
              {error}
            </Text>
          )}
        </Stack>
      </ScrollArea>
      <Stack gap={6} p="sm" style={{ borderTop: "1px solid var(--mantine-color-default-border)" }}>
        {quotes.length ? (
          <Stack gap={4}>
            {quotes.map((q, i) => (
              <Group key={i} gap={4} wrap="nowrap" align="flex-start" data-quote-chip>
                <Text size="xs" lineClamp={2} style={{ flex: 1, borderLeft: "3px solid var(--mantine-color-cyan-5)", paddingLeft: 6, fontStyle: "italic" }}>
                  {q.text}
                  <Text span size="xs" c="dimmed" fs="normal">
                    {" "}— {q.source}
                  </Text>
                </Text>
                <ActionIcon size="xs" variant="subtle" aria-label="Remove quote" onClick={() => onQuotes(quotes.filter((_, j) => j !== i))}>
                  <IconX size={12} />
                </ActionIcon>
              </Group>
            ))}
          </Stack>
        ) : null}
        <Textarea
          autosize
          minRows={2}
          maxRows={8}
          placeholder="Why was it done like that? · Check foo.go line 67 · Is XYZ better?"
          value={text}
          onChange={(e) => setText(e.currentTarget.value)}
          onKeyDown={(e) => {
            if (sendOnEnter({ key: e.key, shiftKey: e.shiftKey, isComposing: e.nativeEvent.isComposing })) {
              e.preventDefault();
              void send();
            }
          }}
          aria-label="Your message"
          data-discussion-input
        />
        <Group justify="space-between">
          <Text size="xs" c="dimmed">
            Enter to send · Shift+Enter for a new line · select text to quote it
          </Text>
          <Button size="xs" onClick={() => void send()} loading={busy} disabled={!summary || !text.trim()} data-discussion-send>
            Send
          </Button>
        </Group>
      </Stack>
    </Box>
  );
}
