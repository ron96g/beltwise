"use client";

// The agent answer part (ADR-0144 §4): an ask_agent result is shown as the agent's own answer — its name, a link to
// the run it explains, and the answer verbatim (Markdown) — distinct from Rivet's text, which may only summarise it.

import type { ToolCallMessagePartProps } from "@assistant-ui/react";
import Link from "next/link";
import type { FC } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";

import { MarkdownLink } from "../Markdown";

interface AskResult {
  agent?: string;
  run?: string;
  workItem?: string;
  answer?: string;
  error?: string;
}

export const AgentAnswerPart: FC<ToolCallMessagePartProps<Record<string, unknown>, AskResult>> = ({ args, result }) => {
  const r = result;
  return (
    <div
      data-agent-answer={r?.agent ?? ""}
      style={{ margin: "6px 0", borderLeft: "3px solid var(--mantine-color-violet-5)", paddingLeft: 8, fontSize: 13 }}
    >
      <div style={{ fontWeight: 600 }}>
        {r?.agent ? `${r.agent} answers` : "Asking the agent…"}
        {r?.run && r.workItem ? (
          <>
            {" · "}
            <Link href={`/items/${encodeURIComponent(r.workItem)}?run=${encodeURIComponent(r.run)}`} data-agent-answer-run>
              {r.run}
            </Link>
          </>
        ) : null}
      </div>
      <div style={{ color: "var(--mantine-color-dimmed)", fontSize: 12 }}>Q: {String(args?.question ?? "")}</div>
      {r?.error ? (
        <div role="alert" style={{ color: "var(--mantine-color-red-6)" }}>{r.error}</div>
      ) : r?.answer ? (
        <div className="sf-markdown sf-chat-markdown">
          <ReactMarkdown remarkPlugins={[remarkGfm]} components={{ a: MarkdownLink }}>
            {r.answer}
          </ReactMarkdown>
        </div>
      ) : null}
    </div>
  );
};
