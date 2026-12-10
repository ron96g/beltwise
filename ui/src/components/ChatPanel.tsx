// The floating assistant panel (ADR-0107 §1, re-skinned with Mantine in ADR-0108 §5; resizable in both dimensions in
// ADR-0110 §2). It is presentational — props in — so it renders in tests inside a `MantineProvider`. The panel is
// closable (the header button) and resizable (the corner handle at its top-left, which changes the width and the
// height); the client wrapper owns the size state and passes `onResizeStart`. Its height is capped so it never grows
// under the app header, and its z-index is above the header so the close control is always clickable.

import { ActionIcon, Avatar, Group, Paper, Text, Tooltip } from "@mantine/core";
import { IconBolt, IconMessagePlus, IconX } from "@tabler/icons-react";
import type { KeyboardEvent, PointerEvent as ReactPointerEvent, ReactNode } from "react";

export interface ChatPanelProps {
  /** Whether the panel is open; when false it renders nothing. */
  open: boolean;
  /** Close the panel (the header button). */
  onClose: () => void;
  /** Start a new chat: forget the current thread (the header button). Omitted → no button. */
  onNewChat?: () => void;
  /** Begin a resize drag (the corner handle). Optional so the panel renders without a drag owner. */
  onResizeStart?: (event: ReactPointerEvent<HTMLDivElement>) => void;
  /** Resize the panel by a delta (the handle's arrow keys), in pixels; positive grows. Optional. */
  onResizeBy?: (deltaWidth: number, deltaHeight: number) => void;
  /** Panel title. */
  title?: string;
  /** Panel width in pixels. */
  width?: number;
  /** Panel height in pixels; capped so the panel never grows under the app header. */
  height?: number;
  /** The chat thread. */
  children: ReactNode;
}

export const DEFAULT_WIDTH = 480;
export const DEFAULT_HEIGHT = 620;

/** The keyboard resize step, in pixels, for each arrow press on the handle. */
const KEY_RESIZE_STEP = 16;

/**
 * ChatPanel is the floating, closable, resizable surface the assistant renders in. It is anchored above the launcher
 * in the bottom-right corner so both are reachable on every page. Its top-left corner handle resizes it in **both**
 * dimensions (dragging left/up grows it, since it is bottom-right anchored; arrow keys resize it from the keyboard);
 * its height is capped so it never grows under the app header (which would intercept its controls).
 */
export function ChatPanel({
  open,
  onClose,
  onNewChat,
  onResizeStart,
  onResizeBy,
  title = "Rivet",
  width = DEFAULT_WIDTH,
  height = DEFAULT_HEIGHT,
  children,
}: ChatPanelProps) {
  if (!open) {
    return null;
  }
  // The corner handle is a 2D resize affordance, so it carries no single orientation; the arrow keys map the drag
  // direction (left/up grow, right/down shrink) to a size delta.
  const onHandleKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const deltas: Record<string, [number, number]> = {
      ArrowLeft: [KEY_RESIZE_STEP, 0],
      ArrowRight: [-KEY_RESIZE_STEP, 0],
      ArrowUp: [0, KEY_RESIZE_STEP],
      ArrowDown: [0, -KEY_RESIZE_STEP],
    };
    const delta = deltas[event.key];
    if (delta && onResizeBy) {
      event.preventDefault();
      onResizeBy(delta[0], delta[1]);
    }
  };
  return (
    <Paper
      id="assistant-chat-panel"
      aria-label="Assistant chat"
      shadow="xl"
      radius="md"
      withBorder
      style={{
        position: "fixed",
        bottom: 96,
        right: 24,
        zIndex: 300,
        width,
        height,
        maxWidth: "92vw",
        // Leave room for the app header above (52px) and the launcher below (96px), so the close control stays
        // reachable at any viewport height.
        maxHeight: "calc(100vh - 160px)",
        display: "flex",
        flexDirection: "column",
        overflow: "hidden",
      }}
    >
      <div
        role="separator"
        aria-label="Resize chat panel"
        tabIndex={0}
        onPointerDown={onResizeStart}
        onKeyDown={onHandleKeyDown}
        style={{ position: "absolute", left: 0, top: 0, width: 18, height: 18, cursor: "nwse-resize" }}
      />
      <Group
        justify="space-between"
        px="sm"
        py="xs"
        wrap="nowrap"
        style={{ flexShrink: 0, borderBottom: "1px solid var(--mantine-color-default-border)" }}
      >
        <Group gap={6} wrap="nowrap">
          <Avatar size={22} radius="xl" color="cyan" variant="filled" aria-hidden data-rivet-avatar>
            <IconBolt size={14} />
          </Avatar>
          <Text size="sm" fw={600}>
            {title}
          </Text>
        </Group>
        <Group gap={2} wrap="nowrap">
          {onNewChat ? (
            <Tooltip label="New chat" withinPortal={false}>
              <ActionIcon variant="subtle" color="gray" aria-label="New chat" onClick={onNewChat}>
                <IconMessagePlus size={16} />
              </ActionIcon>
            </Tooltip>
          ) : null}
          <ActionIcon variant="subtle" color="gray" aria-label="Close chat" onClick={onClose}>
            <IconX size={16} />
          </ActionIcon>
        </Group>
      </Group>
      <div style={{ display: "flex", flexDirection: "column", flex: 1, minHeight: 0 }}>{children}</div>
    </Paper>
  );
}
