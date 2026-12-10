"use client";

// The selection layer (ADR-0140 §1): selecting text in a rendered artifact opens a small popover anchored to the
// selection with two modes — **Feedback** (a draft note on the passage, submitted later with the item's other drafts as
// one batch) and **Ask** (a read-only question to the producing agent, the passage quoted; it changes nothing). Notes on
// the artifact are highlighted on their passages with the CSS Custom Highlight API, so the rendered DOM is never
// mutated. It works on every renderer (Markdown, the plan, the decisions, the review, the generic one): it reads the
// rendered text, not the source.

import {
  Button,
  Group,
  Popover,
  SegmentedControl,
  Stack,
  Text,
  Textarea,
} from "@mantine/core";
import { IconMessageQuestion, IconMessages, IconNote } from "@tabler/icons-react";
import { useRouter } from "next/navigation";
import { useEffect, useRef, useState, type ReactNode } from "react";

import type { ArtifactSummary, FeedbackSummary } from "../lib/api";
import { createDraft, explainPassage } from "../lib/api";
import { continueInRivet } from "../lib/rivet/page-state";
import { citeInDiscussion } from "../lib/discussion";
import { useItemDetail } from "./artifacts/context";
import { primary } from "./PrimaryHint";

/** The global highlight names, styled in globals.css. */
const HIGHLIGHT = {
  draft: "factory-feedback-draft",
  submitted: "factory-feedback-submitted",
} as const;

/** The event a layer dispatches when its popover opens, so the others close. */
const OPEN_EVENT = "factory:selection-open";

/** Ranges per mounted layer and kind; the global highlights are their union. */
const layers = new Map<string, { draft: Range[]; submitted: Range[] }>();

function syncHighlights() {
  const registry = (
    globalThis as { CSS?: { highlights?: Map<string, unknown> } }
  ).CSS?.highlights;
  const HighlightCtor = (
    globalThis as { Highlight?: new (...r: Range[]) => unknown }
  ).Highlight;
  if (!registry || !HighlightCtor) return;
  for (const kind of ["draft", "submitted"] as const) {
    const ranges = [...layers.values()].flatMap((l) => l[kind]);
    if (ranges.length)
      registry.set(HIGHLIGHT[kind], new HighlightCtor(...ranges));
    else registry.delete(HIGHLIGHT[kind]);
  }
}

/** findRange locates a quote in the root's rendered text (possibly across text nodes); null when it is not there. */
export function findRange(root: HTMLElement, quote: string): Range | null {
  const needle = quote.replace(/\s+/g, " ").trim();
  if (!needle) return null;
  const nodes: Text[] = [];
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  for (let n = walker.nextNode(); n; n = walker.nextNode())
    nodes.push(n as Text);
  // A whitespace-normalised view of the text, mapped back to (node, offset).
  let flat = "";
  const map: { node: Text; offset: number }[] = [];
  for (const node of nodes) {
    for (let i = 0; i < node.data.length; i++) {
      const ch = /\s/.test(node.data[i]!) ? " " : node.data[i]!;
      if (ch === " " && flat.endsWith(" ")) continue;
      flat += ch;
      map.push({ node, offset: i });
    }
  }
  const at = flat.indexOf(needle);
  if (at < 0) return null;
  const start = map[at]!;
  const end = map[at + needle.length - 1]!;
  const range = document.createRange();
  range.setStart(start.node, start.offset);
  range.setEnd(end.node, end.offset + 1);
  return range;
}

interface Selected {
  quote: string;
  left: number;
  top: number;
}

export function SelectionLayer({
  artifact,
  cite,
  children,
}: {
  /** The rendered artifact: Feedback and Ask apply to it. */
  artifact?: ArtifactSummary;
  /** Cite-only: text that is not an artifact (a discussion answer) can only be cited in the discussion (ADR-0191 §8). */
  cite?: { item: string; source: string };
  children: ReactNode;
}) {
  const detail = useItemDetail();
  const router = useRouter();
  const rootRef = useRef<HTMLDivElement>(null);
  const layerId = useRef(`${artifact?.name ?? "cite"}:${Math.random()}`);
  const [selected, setSelected] = useState<Selected | null>(null);
  const [mode, setMode] = useState<"feedback" | "ask">("feedback");
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [answer, setAnswer] = useState<string | null>(null);
  const notes: FeedbackSummary[] = (detail?.feedback ?? []).filter(
    (f) => !!artifact && f.target === artifact.name,
  );
  const run = detail?.runs.find((r) => r.name === artifact?.producedBy?.name);

  // Highlight the notes' passages (draft and submitted apart) on the rendered artifact.
  const notesKey = notes
    .map(
      (n) =>
        `${n.name}:${n.state ?? (n.submitted ? "submitted" : "draft")}:${n.quote ?? ""}`,
    )
    .join("|");
  useEffect(() => {
    const root = rootRef.current;
    if (!root) return;
    const key = `${artifact?.name ?? "cite"}:${Math.random()}`;
    const entry = { draft: [] as Range[], submitted: [] as Range[] };
    for (const n of notes) {
      const range = n.quote ? findRange(root, n.quote) : null;
      if (range) (n.submitted ? entry.submitted : entry.draft).push(range);
    }
    layers.set(key, entry);
    syncHighlights();
    return () => {
      layers.delete(key);
      syncHighlights();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [artifact?.name, notesKey]);

  const onSelect = () => {
    const sel = window.getSelection();
    const quote = sel?.toString().trim() ?? "";
    const root = rootRef.current;
    if (!sel || quote.length < 2 || !root || !root.contains(sel.anchorNode))
      return;
    const rect = sel.getRangeAt(0).getBoundingClientRect();
    const box = root.getBoundingClientRect();
    setSelected({
      quote,
      left: rect.left - box.left + rect.width / 2,
      top: rect.bottom - box.top,
    });
    setText("");
    setError(null);
    setAnswer(null);
  };

  const close = () => setSelected(null);
  useEffect(() => {
    const onOpen = (e: Event) => {
      if ((e as CustomEvent<string>).detail !== layerId.current) setSelected(null);
    };
    window.addEventListener(OPEN_EVENT, onOpen);
    return () => window.removeEventListener(OPEN_EVENT, onOpen);
  }, []);

  const addNote = async () => {
    if (!detail || !selected || !artifact) return;
    setBusy(true);
    setError(null);
    try {
      await createDraft(detail.item.name, {
        artifact: artifact.name,
        quote: selected.quote,
        comment: text.trim(),
      });
      window.getSelection()?.removeAllRanges();
      close();
      router.refresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  // The answer streams in place (ADR-0144 §4); a follow-up carries the previous explanation as its thread.
  const [lastExplanation, setLastExplanation] = useState<{ name: string; agent: string; question: string; answer: string } | null>(null);
  const ask = async () => {
    if (!detail || !selected || !run) return;
    setBusy(true);
    setError(null);
    setAnswer("");
    const question = text.trim();
    try {
      const res = await explainPassage(
        { workItem: detail.item.name, run: run.name, quote: selected.quote, question, thread: lastExplanation?.name },
        (soFar) => setAnswer(soFar),
      );
      setLastExplanation({ name: res.explanation, agent: res.agent, question, answer: res.answer });
      setText("");
      router.refresh();
    } catch (e) {
      setAnswer(null);
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  // Only a recorded artifact of the item can be annotated or asked about (not, e.g., a run's summary); other text can
  // only be cited in the discussion.
  const annotatable = !!detail && !!artifact && !!detail.artifacts?.some((a) => a.name === artifact.name);
  const citeTo = annotatable ? { item: detail!.item.name, source: `${artifact!.name} (${artifact!.type})` } : cite;
  if (!annotatable && !cite) return <>{children}</>;
  const askInDiscussion = () => {
    if (!citeTo || !selected) return;
    citeInDiscussion(citeTo.item, { text: selected.quote, source: citeTo.source });
    window.getSelection()?.removeAllRanges();
    close();
  };
  return (
    <div
      ref={rootRef}
      style={{ position: "relative" }}
      data-annotatable={artifact?.name ?? citeTo?.source}
      onMouseUp={onSelect}
      onKeyUp={(e) => e.shiftKey && onSelect()}
    >
      {children}
      {selected !== null ? (
        <Popover
          opened
          hideDetached={false}
          onChange={(o) => !o && close()}
          position="bottom"
          withArrow
          shadow="md"
          width={360}
          trapFocus={false}
        >
          <Popover.Target>
            <span
              aria-hidden
              style={{
                position: "absolute",
                left: selected?.left ?? 0,
                top: selected?.top ?? 0,
                width: 1,
                height: 1,
                pointerEvents: "none",
              }}
            />
          </Popover.Target>
          <Popover.Dropdown
            data-selection-popover
            data-primary-scope
            data-feedback-form="true"
            onMouseUp={(e) => e.stopPropagation()}
          >
            <Stack gap="xs">
              <Button
                size="xs"
                variant="light"
                leftSection={<IconMessages size={14} />}
                onClick={askInDiscussion}
                data-cite-discussion
              >
                Ask in discussion
              </Button>
              {annotatable ? (
              <SegmentedControl
                size="xs"
                value={mode}
                onChange={(v) => {
                  setMode(v as "feedback" | "ask");
                  setAnswer(null);
                  setError(null);
                }}
                data={[
                  { value: "feedback", label: "Feedback" },
                  { value: "ask", label: "Ask (read-only)", disabled: !run },
                ]}
              />
              ) : null}
              <Text
                size="sm"
                lineClamp={3}
                data-feedback-quote={selected?.quote}
                style={{
                  borderLeft: "3px solid var(--mantine-color-cyan-5)",
                  paddingLeft: 8,
                  fontStyle: "italic",
                }}
              >
                {selected?.quote}
              </Text>
              {!annotatable ? null : mode === "feedback" ? (
                <>
                  <Textarea
                    autosize
                    minRows={2}
                    maxRows={6}
                    label="Your note"
                    placeholder="What should the agent change here?"
                    value={text}
                    onChange={(e) => setText(e.currentTarget.value)}
                  />
                  <Text size="xs" c="dimmed">
                    A draft: it reaches the agent when you submit your feedback.
                  </Text>
                  <Group justify="flex-end" gap="xs">
                    <Button variant="default" size="xs" onClick={close}>
                      Cancel
                    </Button>
                    <Button
                      size="xs"
                      leftSection={<IconNote size={14} />}
                      loading={busy}
                      disabled={!text.trim()}
                      {...primary()}
                      onClick={addNote}
                    >
                      Add note
                    </Button>
                  </Group>
                </>
              ) : (
                <>
                  <Textarea
                    autosize
                    minRows={2}
                    maxRows={6}
                    label={`Ask ${run?.agentRef?.name ?? "the agent"} about this passage`}
                    value={text}
                    onChange={(e) => setText(e.currentTarget.value)}
                  />
                  {answer !== null ? (
                    <Text
                      size="sm"
                      data-ask-answer
                      style={{ whiteSpace: "pre-wrap" }}
                    >
                      {answer}
                    </Text>
                  ) : null}
                  <Group justify="flex-end" gap="xs">
                    {lastExplanation && detail && run ? (
                      <Button
                        variant="subtle"
                        size="xs"
                        data-continue-in-rivet
                        onClick={() => {
                          continueInRivet({ item: detail.item.name, run: run.name, agent: lastExplanation.agent, explanation: lastExplanation.name,
                            quote: selected?.quote, question: lastExplanation.question, answer: lastExplanation.answer });
                          close();
                        }}
                      >
                        Continue in Rivet
                      </Button>
                    ) : null}
                    <Button variant="default" size="xs" onClick={close}>
                      Close
                    </Button>
                    <Button
                      size="xs"
                      leftSection={<IconMessageQuestion size={14} />}
                      loading={busy}
                      disabled={!text.trim()}
                      {...primary()}
                      onClick={ask}
                    >
                      Ask
                    </Button>
                  </Group>
                </>
              )}
              {error ? (
                <Text size="xs" c="red">
                  {error}
                </Text>
              ) : null}
            </Stack>
          </Popover.Dropdown>
        </Popover>
      ) : null}
    </div>
  );
}
