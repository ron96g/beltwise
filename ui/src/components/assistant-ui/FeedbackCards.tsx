"use client";

// Feedback through Rivet (ADR-0148): a proposal of anchored notes the human edits and approves in one card, and the
// submit card that previews what submitting will do before the human confirms. Both post through the same-origin write
// seam marked `via rivet`; nothing happens without a click.

import type { ToolCallMessagePartProps } from "@assistant-ui/react";
import { useRouter } from "next/navigation";
import { useEffect, useState, type FC } from "react";

import { createDraft, fetchItem, submitDrafts, type FeedbackPlanSummary, type FeedbackSummary } from "../../lib/api";
import type { AnchoredNote, NoteProblem } from "../../lib/rivet/feedback";
import { showQuote } from "../../lib/rivet/page-state";

const box = { margin: "6px 0", border: "1px solid var(--mantine-color-yellow-6)", borderRadius: 8, padding: 8, fontSize: 13 } as const;
const btn = { marginRight: 6, padding: "2px 10px", borderRadius: 4, cursor: "pointer" } as const;
const quoteStyle = { borderLeft: "3px solid var(--mantine-color-cyan-5)", paddingLeft: 6, margin: "4px 0", fontStyle: "italic" } as const;

interface Preview {
  plan?: FeedbackPlanSummary;
  drafts: FeedbackSummary[];
}

async function loadPreview(item: string): Promise<Preview> {
  const d = await fetchItem(item);
  return { plan: d.feedbackPlan, drafts: (d.feedback ?? []).filter((f) => f.state === "draft") };
}

/** SubmitPreview shows what submitting will do and which drafts go, with the final Confirm. */
function SubmitPreview({ item, preview, onDone, onCancel }: { item: string; preview: Preview; onDone: (plan: FeedbackPlanSummary) => void; onCancel: () => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const confirm = async () => {
    setBusy(true);
    setError(null);
    try {
      onDone(await submitDrafts(item, "rivet"));
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div data-submit-preview data-primary-scope>
      <div style={{ fontWeight: 600 }} data-submit-plan>
        {preview.plan?.summary ?? "There are no draft notes to submit."}
      </div>
      <ul style={{ margin: "4px 0 6px 16px", padding: 0 }}>
        {preview.drafts.map((d) => (
          <li key={d.name} data-submit-draft={d.name}>
            {d.comment}
          </li>
        ))}
      </ul>
      {error ? <div role="alert" style={{ color: "var(--mantine-color-red-6)" }}>{error}</div> : null}
      <button type="button" style={btn} disabled={busy || !preview.plan} onClick={confirm} data-primary-action>
        Confirm submit
      </button>
      <button type="button" style={btn} disabled={busy} onClick={onCancel}>
        Cancel
      </button>
    </div>
  );
}

interface ProposalResult {
  accepted?: boolean;
  item?: string;
  notes?: AnchoredNote[];
  problems?: NoteProblem[];
}

/** FeedbackProposal renders a validated propose_feedback result: editable notes, Add as drafts / Add and submit. */
export const FeedbackProposal: FC<ToolCallMessagePartProps<Record<string, unknown>, ProposalResult>> = ({ result }) => {
  const router = useRouter();
  const [notes, setNotes] = useState<AnchoredNote[] | null>(null);
  const [state, setState] = useState<"open" | "busy" | "added" | "preview" | "submitted" | "cancelled">("open");
  const [preview, setPreview] = useState<Preview | null>(null);
  const [message, setMessage] = useState<string | null>(null);
  if (!result) return <div style={box}>Preparing feedback notes…</div>;
  if (!result.accepted || !result.item) {
    return (
      <div style={{ ...box, color: "var(--mantine-color-dimmed)" }} data-feedback-repair>
        Rivet is re-anchoring the notes ({result.problems?.map((p) => p.problem).join("; ")}).
      </div>
    );
  }
  const item = result.item;
  const list = notes ?? result.notes ?? [];
  const add = async (thenSubmit: boolean) => {
    setState("busy");
    setMessage(null);
    try {
      for (const n of list) await createDraft(item, { artifact: n.artifact, quote: n.quote, comment: n.comment }, "rivet");
      router.refresh();
      if (thenSubmit) {
        setPreview(await loadPreview(item));
        setState("preview");
      } else {
        setState("added");
      }
    } catch (e) {
      setMessage(e instanceof Error ? e.message : String(e));
      setState("open");
    }
  };
  const done = state === "added" || state === "submitted" || state === "cancelled";
  return (
    <div style={box} data-feedback-proposal data-primary-scope={state === "open" ? true : undefined}>
      <div style={{ fontWeight: 600, marginBottom: 4 }}>
        {list.length} feedback note{list.length === 1 ? "" : "s"} for {item}
      </div>
      {list.map((n, i) => (
        <div key={i} data-proposed-note={i} style={{ borderTop: i ? "1px solid var(--mantine-color-default-border)" : undefined, paddingTop: 4 }}>
          <div style={{ fontSize: 11, color: "var(--mantine-color-dimmed)" }}>
            {n.type} · stage {n.stage}
            {state === "open" ? (
              <button type="button" aria-label={`Remove note ${i + 1}`} style={{ ...btn, marginLeft: 6, padding: "0 6px" }}
                onClick={() => setNotes(list.filter((_, j) => j !== i))}>
                ×
              </button>
            ) : null}
            {done && state !== "cancelled" ? (
              <button type="button" style={{ ...btn, marginLeft: 6, padding: "0 6px" }} onClick={() => showQuote(n.stage, n.quote)} data-show-in-page>
                Show in page
              </button>
            ) : null}
          </div>
          <blockquote style={quoteStyle}>{n.quote}</blockquote>
          {state === "open" ? (
            <textarea aria-label={`Comment ${i + 1}`} value={n.comment} rows={2} style={{ width: "100%", fontSize: 12 }}
              onChange={(e) => setNotes(list.map((x, j) => (j === i ? { ...x, comment: e.target.value } : x)))} />
          ) : (
            <div>{n.comment}</div>
          )}
        </div>
      ))}
      {message ? <div role="alert" style={{ color: "var(--mantine-color-red-6)" }}>{message}</div> : null}
      {state === "open" || state === "busy" ? (
        <div style={{ marginTop: 6 }}>
          <button type="button" style={btn} disabled={state === "busy" || list.length === 0 || list.some((n) => !n.comment.trim())}
            onClick={() => add(false)} data-primary-action>
            Add as drafts
          </button>
          <button type="button" style={btn} disabled={state === "busy" || list.length === 0} onClick={() => add(true)}>
            Add and submit
          </button>
          <button type="button" style={btn} disabled={state === "busy"} onClick={() => setState("cancelled")}>
            Cancel
          </button>
        </div>
      ) : null}
      {state === "preview" && preview ? (
        <SubmitPreview item={item} preview={preview} onCancel={() => setState("added")}
          onDone={(plan) => { setMessage(null); setState("submitted"); setPreview({ ...preview, plan }); router.refresh(); }} />
      ) : null}
      {state === "added" ? <div data-proposal-state>Added as drafts — review them in the feedback bar or submit.</div> : null}
      {state === "submitted" ? <div data-proposal-state>Submitted: {preview?.plan?.summary}</div> : null}
      {state === "cancelled" ? <div data-proposal-state>Cancelled — nothing was created.</div> : null}
    </div>
  );
};

/** SubmitFeedbackCard is the submit_feedback action: it loads the preview, then the human confirms or cancels. */
export const SubmitFeedbackCard: FC<ToolCallMessagePartProps<Record<string, unknown>, unknown>> = ({ args, result, addResult }) => {
  const router = useRouter();
  const item = String(args?.item ?? "");
  const [preview, setPreview] = useState<Preview | null>(null);
  const [error, setError] = useState<string | null>(null);
  const pending = result === undefined;
  useEffect(() => {
    setPreview(null);
    setError(null);
    if (!pending || !item) return;
    let alive = true;
    loadPreview(item).then(
      (p) => {
        if (alive) setPreview(p);
      },
      (e) => {
        if (alive) setError(e instanceof Error ? e.message : String(e));
      },
    );
    return () => {
      alive = false;
    };
  }, [item, pending]);
  if (!pending) {
    const r = result as { confirmed?: boolean; summary?: string };
    return <div style={box} data-submit-card data-action-state>{r.confirmed ? `Submitted: ${r.summary ?? ""}` : "Cancelled — nothing was sent."}</div>;
  }
  return (
    <div style={box} data-submit-card>
      <div style={{ fontWeight: 600 }}>Submit the draft notes of {item}</div>
      {error ? <div role="alert">{error}</div> : null}
      {preview ? (
        <SubmitPreview item={item} preview={preview} onCancel={() => addResult({ confirmed: false, cancelled: true })}
          onDone={(plan) => { router.refresh(); addResult({ confirmed: true, summary: plan.summary }); }} />
      ) : (
        <div>Loading what submitting will do…</div>
      )}
    </div>
  );
};
