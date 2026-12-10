"use client";

// The thread's message-part renderers (ADR-0142 §6): a registry keyed by part kind (rule 4), so a new part — e.g. an
// A2UI surface (ADR-0143, M32) — is added by registering a renderer, never by editing the thread.

import { MarkdownTextPrimitive } from "@assistant-ui/react-markdown";
import type { FC } from "react";
import remarkGfm from "remark-gfm";

import { MarkdownLink } from "../Markdown";

/** AssistantMarkdown renders the model's text as GFM Markdown with the console's `.sf-markdown` styling (the same as
 * artifacts). It is streaming-safe: the primitive re-parses the growing text, and code blocks stay plain (no Mermaid
 * rendering of a half-streamed diagram). */
export const AssistantMarkdown: FC = () => (
  <MarkdownTextPrimitive
    className="sf-markdown sf-chat-markdown"
    remarkPlugins={[remarkGfm]}
    components={{
      a: MarkdownLink,
      table: ({ children }) => (
        <div className="sf-table-wrap">
          <table>{children}</table>
        </div>
      ),
    }}
  />
);

/** The part kinds MessagePrimitive.Parts accepts (Text, Reasoning, Image, File, data, …). */
export type PartRenderers = Record<string, unknown>;

const assistantParts: PartRenderers = { Text: AssistantMarkdown };

/** registerAssistantPart adds or replaces the renderer for one part kind of an assistant message. */
export function registerAssistantPart(kind: string, renderer: unknown): void {
  assistantParts[kind] = renderer;
}

export function assistantPartRenderers(): PartRenderers {
  return { ...assistantParts };
}

const toolParts: Record<string, unknown> = {};

/** registerToolPart renders one tool's calls with a dedicated component (e.g. ask_agent → the agent's answer). */
export function registerToolPart(tool: string, renderer: unknown): void {
  toolParts[tool] = renderer;
}

export function toolPartRenderers(): Record<string, unknown> {
  return { ...toolParts };
}
