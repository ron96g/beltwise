"use client";

// The assistant thread, owned in this repo (ADR-0107 §1, re-skinned in ADR-0108 §5). It is built from the official
// assistant-ui primitives — the copy step the ADR calls for — and kept deliberately small: a viewport of messages, a
// tool-call fallback and a composer. It stays a self-contained styled widget (inline styles) inside the Mantine-styled
// floating panel, so re-skinning the thread itself is not coupled to the console's theme.

import { ComposerPrimitive, ErrorPrimitive, MessagePrimitive, ThreadPrimitive } from "@assistant-ui/react";
import type { FC } from "react";

import { assistantPartRenderers, registerToolPart, toolPartRenderers } from "./parts";
import { AgentAnswerPart } from "./AgentAnswerPart";
import { FeedbackProposal } from "./FeedbackCards";

registerToolPart("ask_agent", AgentAnswerPart);
registerToolPart("propose_feedback", FeedbackProposal);

/** TextPart renders a message's text, preserving the model's newlines. */
const TextPart: FC<{ text: string }> = ({ text }) => (
  <p style={{ whiteSpace: "pre-wrap", overflowWrap: "break-word", margin: 0 }}>{text}</p>
);

/** ToolPart renders a tool call the model made (e.g. open_item, ask_agent) with its state. */
const ToolPart: FC<{ toolName: string; status?: { type?: string } }> = ({ toolName, status }) => (
  <div
    style={{
      margin: "4px 0",
      border: "1px solid var(--mantine-color-default-border)",
      borderRadius: 6,
      padding: "2px 8px",
      fontSize: 12,
      color: "var(--mantine-color-dimmed)",
    }}
  >
    <span style={{ fontWeight: 500, color: "var(--mantine-color-text)" }}>{toolName}</span>
    <span> · {status?.type ?? "running"}</span>
  </div>
);

const UserMessage: FC = () => (
  <MessagePrimitive.Root
    style={{
      marginLeft: "auto",
      maxWidth: "85%",
      borderRadius: 8,
      background: "var(--mantine-color-cyan-light)",
      padding: "8px 12px",
      fontSize: 14,
    }}
  >
    <MessagePrimitive.Parts components={{ Text: TextPart }} />
  </MessagePrimitive.Root>
);

const AssistantMessage: FC = () => (
  <MessagePrimitive.Root style={{ marginRight: "auto", maxWidth: "90%", fontSize: 14 }}>
    <MessagePrimitive.Parts
      components={{
        ...assistantPartRenderers(),
        tools: { by_name: toolPartRenderers() as never, Fallback: ToolPart },
      }}
    />
    {/* The real reason a turn failed (proxy down, no model mapping, a 4xx), never a generic line (ADR-0142 §6). */}
    <MessagePrimitive.Error>
      <ErrorPrimitive.Root role="alert" data-chat-error style={{ marginTop: 6, borderRadius: 6, padding: "6px 8px", fontSize: 13, color: "var(--mantine-color-red-6)", border: "1px solid var(--mantine-color-red-6)" }}>
        <ErrorPrimitive.Message />
      </ErrorPrimitive.Root>
    </MessagePrimitive.Error>
  </MessagePrimitive.Root>
);

/**
 * Thread is the in-site assistant's conversation: a scrollable viewport, a welcome line, the messages and the
 * composer. It must render inside an assistant-ui runtime provider.
 */
export const Thread: FC = () => (
  <ThreadPrimitive.Root style={{ display: "flex", height: "100%", minHeight: 0, flexDirection: "column" }}>
    <ThreadPrimitive.Viewport
      style={{ display: "flex", minHeight: 0, flex: 1, flexDirection: "column", gap: 12, overflowY: "auto", padding: 12 }}
    >
      <ThreadPrimitive.Empty>
        <p style={{ marginTop: 8, fontSize: 14, color: "var(--mantine-color-dimmed)" }}>
          Hi, I&apos;m Rivet. Ask about this page, a work item or any factory resource. I can show you around and
          prepare console actions — nothing happens until you confirm.
        </p>
      </ThreadPrimitive.Empty>
      <ThreadPrimitive.Messages>
        {({ message }) => (message.role === "user" ? <UserMessage /> : <AssistantMessage />)}
      </ThreadPrimitive.Messages>
    </ThreadPrimitive.Viewport>
    <ComposerPrimitive.Root
      data-primary-scope
      style={{
        display: "flex",
        flexShrink: 0,
        alignItems: "flex-end",
        gap: 8,
        borderTop: "1px solid var(--mantine-color-default-border)",
        padding: 8,
      }}
    >
      <ComposerPrimitive.Input
        placeholder="Ask Rivet…"
        rows={1}
        style={{
          flex: 1,
          resize: "none",
          border: "1px solid var(--mantine-color-default-border)",
          borderRadius: 6,
          padding: "6px 8px",
          fontSize: 14,
          outline: "none",
        }}
      />
      <ComposerPrimitive.Send
        data-primary-action
        style={{
          borderRadius: 6,
          background: "var(--mantine-primary-color-filled)",
          color: "var(--mantine-color-white)",
          padding: "6px 12px",
          fontSize: 14,
          fontWeight: 500,
          border: "none",
        }}
      >
        Send
      </ComposerPrimitive.Send>
    </ComposerPrimitive.Root>
  </ThreadPrimitive.Root>
);
