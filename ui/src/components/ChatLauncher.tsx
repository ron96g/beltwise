// The bottom-right launcher for the in-site assistant (ADR-0107 §1, re-skinned with Mantine in ADR-0108 §5). It is
// presentational — props in — so it renders in tests inside a `MantineProvider`; the open/closed state and the chat
// runtime live in the client wrapper (AssistantWidget).

import { ActionIcon, Tooltip } from "@mantine/core";
import { IconMessageChatbot, IconX } from "@tabler/icons-react";

export interface ChatLauncherProps {
  /** Whether the panel is open; the launcher mirrors it (aria-expanded, icon). */
  open: boolean;
  /** Toggle the panel open or closed. */
  onToggle: () => void;
}

/**
 * ChatLauncher is the floating button in the bottom-right corner that opens the assistant. It is fixed so it is
 * reachable on every page.
 */
export function ChatLauncher({ open, onToggle }: ChatLauncherProps) {
  const label = open ? "Close assistant" : "Open assistant";
  const tip = open ? "Close Rivet" : "Ask Rivet";
  return (
    <Tooltip label={tip} withArrow position="left">
      <ActionIcon
        size={56}
        radius="xl"
        variant="filled"
        color="cyan"
        onClick={onToggle}
        aria-label={label}
        aria-expanded={open}
        aria-controls="assistant-chat-panel"
        style={{ position: "fixed", bottom: 24, right: 24, zIndex: 50, boxShadow: "var(--mantine-shadow-lg)" }}
      >
        {open ? <IconX size={22} /> : <IconMessageChatbot size={24} />}
      </ActionIcon>
    </Tooltip>
  );
}
