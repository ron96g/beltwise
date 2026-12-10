"use client";

// A confirm card for one of Rivet's action tools (ADR-0142 §4). The model only proposes the action; nothing is sent
// until the human clicks Confirm, which posts exactly the shown request through the same-origin write seam. Edit lets
// the human change the arguments first; Cancel sends nothing and tells the model so.

import type { ToolCallMessagePartProps } from "@assistant-ui/react";
import { useState, type FC } from "react";

import { actionTool, confirmAction } from "../../lib/rivet/actions";

const box = {
  margin: "6px 0",
  border: "1px solid var(--mantine-color-orange-6)",
  borderRadius: 8,
  padding: 8,
  fontSize: 13,
} as const;
const btn = { marginRight: 6, padding: "2px 10px", borderRadius: 4, cursor: "pointer" } as const;

export const ActionCard: FC<ToolCallMessagePartProps<Record<string, unknown>, unknown>> = ({ toolName, args, result, addResult }) => {
  const tool = actionTool(toolName);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(() => JSON.stringify(args ?? {}, null, 2));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  if (!tool) return null;
  let input: Record<string, unknown> = args ?? {};
  if (editing) {
    try {
      input = JSON.parse(draft) as Record<string, unknown>;
    } catch {
      /* shown invalid below */
    }
  }
  const req = tool.request(input);
  const done = result !== undefined;
  const confirm = async () => {
    setBusy(true);
    setError(null);
    try {
      const out = await confirmAction(toolName, input);
      addResult({ confirmed: true, request: req.path, result: out });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div style={box} data-action-card={toolName} data-primary-scope role="group" aria-label={`Action: ${tool.summary(input)}`}>
      <div style={{ fontWeight: 600 }}>{tool.summary(input)}</div>
      <div style={{ fontFamily: "monospace", fontSize: 11, color: "var(--mantine-color-dimmed)" }}>POST {req.path}</div>
      {editing && !done ? (
        <textarea aria-label="Action arguments" value={draft} onChange={(e) => setDraft(e.target.value)} rows={5} style={{ width: "100%", fontFamily: "monospace", fontSize: 11 }} />
      ) : null}
      {error ? <div role="alert" style={{ color: "var(--mantine-color-red-6)" }} data-action-error>{error}</div> : null}
      {done ? (
        <div data-action-state>{(result as { confirmed?: boolean })?.confirmed ? "Confirmed — done." : "Cancelled — nothing was sent."}</div>
      ) : (
        <div style={{ marginTop: 6 }}>
          <button type="button" style={btn} disabled={busy} onClick={confirm} data-primary-action>Confirm</button>
          <button type="button" style={btn} disabled={busy} onClick={() => setEditing((v) => !v)}>{editing ? "Done editing" : "Edit"}</button>
          <button type="button" style={btn} disabled={busy} onClick={() => addResult({ confirmed: false, cancelled: true })}>Cancel</button>
        </div>
      )}
    </div>
  );
};
