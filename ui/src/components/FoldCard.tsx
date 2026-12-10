"use client";

import { ActionIcon, Card, Collapse, Group } from "@mantine/core";
import { IconChevronDown, IconChevronRight } from "@tabler/icons-react";
import { useEffect, useState, type ReactNode } from "react";

import { foldKey, readFold, writeFold } from "../lib/fold";

/**
 * useFold is a card's open state, persisted in localStorage per item and card (ADR-0133 §5). The first render uses the
 * default (so the server and client agree), then the stored choice is applied.
 */
export function useFold(item: string | undefined, card: string, defaultOpen: boolean): [boolean, () => void] {
  const key = item ? foldKey(item, card) : undefined;
  const [open, setOpen] = useState(defaultOpen);
  useEffect(() => {
    if (key) setOpen(readFold(window.localStorage, key, defaultOpen));
  }, [key, defaultOpen]);
  // A "show this card" request (e.g. a link to the plan stage's details) opens it and remembers that (ADR-0139 §3).
  useEffect(() => {
    const onOpen = (e: Event) => {
      const d = (e as CustomEvent<{ item?: string; card: string }>).detail;
      if (d?.card === card && (d.item === undefined || d.item === item)) {
        setOpen(true);
        if (key) writeFold(window.localStorage, key, true);
      }
    };
    window.addEventListener(OPEN_CARD_EVENT, onOpen);
    return () => window.removeEventListener(OPEN_CARD_EVENT, onOpen);
  }, [card, item, key]);
  const toggle = () =>
    setOpen((value) => {
      if (key) writeFold(window.localStorage, key, !value);
      return !value;
    });
  return [open, toggle];
}

/** OPEN_CARD_EVENT asks a foldable card (by its card key) to open. */
export const OPEN_CARD_EVENT = "factory:open-card";

/** openCards opens the given cards of an item (each by its card key). */
export function openCards(item: string, ...cards: string[]): void {
  for (const card of cards) window.dispatchEvent(new CustomEvent(OPEN_CARD_EVENT, { detail: { item, card } }));
}

/** FoldToggle is the chevron button that folds or expands a card. */
export function FoldToggle({ open, label, onToggle }: { open: boolean; label: string; onToggle: () => void }) {
  return (
    <ActionIcon
      variant="subtle"
      color="gray"
      size="sm"
      onClick={onToggle}
      aria-expanded={open}
      aria-label={`${open ? "Fold" : "Expand"} ${label}`}
    >
      {open ? <IconChevronDown size={16} /> : <IconChevronRight size={16} />}
    </ActionIcon>
  );
}

/**
 * FoldCard is a card whose body folds (ADR-0133 §5): a header (title + right-hand content) with a fold toggle, and a
 * body that collapses. `item` + `card` key the persisted state; without `item` the state is local only.
 */
export function FoldCard({
  item,
  card,
  label,
  header,
  right,
  defaultOpen = true,
  children,
  mb,
  summary,
  summaryOnlyFolded = false,
  cardProps,
}: {
  item?: string;
  card: string;
  label: string;
  header: ReactNode;
  right?: ReactNode;
  defaultOpen?: boolean;
  children: ReactNode;
  mb?: string;
  /** Shown under the header whether the card is folded or not (ADR-0139 §3). */
  summary?: ReactNode;
  /** Show the summary only while folded (when the body repeats it). */
  summaryOnlyFolded?: boolean;
  /** Extra attributes for the card root (an id, a role). */
  cardProps?: Record<string, string | undefined>;
}) {
  const [open, toggle] = useFold(item, card, defaultOpen);
  return (
    <Card mb={mb} data-card={card} data-open={open} id={`card-${card}`} {...cardProps}>
      <Group justify="space-between" wrap="nowrap" gap="xs">
        <Group gap={6} wrap="nowrap" style={{ minWidth: 0, flex: 1 }}>
          <FoldToggle open={open} label={label} onToggle={toggle} />
          {header}
        </Group>
        {right}
      </Group>
      {summary && !(summaryOnlyFolded && open) ? <div style={{ paddingTop: 6, paddingLeft: 34 }}>{summary}</div> : null}
      <Collapse expanded={open} transitionDuration={0}>
        <div style={{ paddingTop: "var(--mantine-spacing-sm)" }}>{children}</div>
      </Collapse>
    </Card>
  );
}
