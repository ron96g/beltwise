// Pure helpers for the read-only Kanban board (ADR-0194): five fixed status columns derived from the item's status
// phase, so the board's width never depends on a workflow, plus the toolbar's filters.
import type { ItemSummary } from "./api";
import { filterItems } from "./view";

export type ColumnId = "queued" | "running" | "needs-you" | "blocked" | "done";

export interface BoardColumn {
  id: ColumnId;
  title: string;
  items: ItemSummary[];
  /** How many items the column holds before a cap; `items` may show fewer (Done keeps the first DONE_LIMIT in the column's order). */
  total: number;
}

export const COLUMNS: { id: ColumnId; title: string }[] = [
  { id: "queued", title: "Queued" },
  { id: "running", title: "Running" },
  { id: "needs-you", title: "Needs you" },
  { id: "blocked", title: "Blocked / Failed" },
  { id: "done", title: "Done" },
];

/** How a column is ordered (ADR-0212): most recently updated first (default) or newest created first; `?sort=`. */
export type BoardSort = "updated" | "created";

/** parseSort reads a `?sort=` value; anything unknown is the default, "updated". */
export function parseSort(value: string | null | undefined): BoardSort {
  return value === "created" ? "created" : "updated";
}

/** sortHref is the current URL with `sort` set (the default drops the parameter). */
export function sortHref(href: string, sort: BoardSort): string {
  const url = new URL(href);
  if (sort === "updated") url.searchParams.delete("sort");
  else url.searchParams.set("sort", sort);
  return url.pathname + url.search + url.hash;
}

/** sortTime is the time an item is ordered by: updatedAt (else createdAt) for "updated", createdAt for "created". */
export function sortTime(item: ItemSummary, sort: BoardSort): string {
  return (sort === "updated" ? item.updatedAt || item.createdAt : item.createdAt) ?? "";
}

/** sortItems orders items newest first by sortTime, ties by name, so the order is stable across refreshes. */
export function sortItems(items: ItemSummary[], sort: BoardSort): ItemSummary[] {
  const key = (it: ItemSummary) => Date.parse(sortTime(it, sort)) || 0;
  return [...items].sort((a, b) => key(b) - key(a) || a.name.localeCompare(b.name));
}

/** The Done column shows the newest DONE_LIMIT items and links to the items list for the rest (ADR-0194 §2). */
export const DONE_LIMIT = 20;

const BY_PHASE: Record<string, ColumnId> = {
  New: "queued",
  Waiting: "queued",
  Running: "running",
  AwaitingApproval: "needs-you",
  Blocked: "blocked",
  Failed: "blocked",
  Done: "done",
  Closed: "done",
};

/** columnFor maps a status phase to its column; an unknown or empty phase is Queued (nothing has started). */
export function columnFor(phase: string): ColumnId {
  return BY_PHASE[phase] ?? "queued";
}

export interface BoardFilter {
  query?: string;
  workflow?: string | null;
  repository?: string | null;
}

/** filterBoard narrows the items by search text, workflow and repository (null/empty = all). */
export function filterBoard(items: ItemSummary[], f: BoardFilter): ItemSummary[] {
  return filterItems(items, f.query ?? "").filter(
    (it) =>
      (!f.workflow || it.workflowRef?.name === f.workflow) &&
      (!f.repository || (it.repositoryRefs ?? []).some((r) => r.name === f.repository)),
  );
}

/** buildColumns places the items into the five columns, each ordered by `sort`, capping Done at the first DONE_LIMIT. */
export function buildColumns(items: ItemSummary[], sort: BoardSort = "updated"): BoardColumn[] {
  const sorted = sortItems(items, sort);
  return COLUMNS.map(({ id, title }) => {
    const all = sorted.filter((it) => columnFor(it.phase) === id);
    return { id, title, total: all.length, items: id === "done" ? all.slice(0, DONE_LIMIT) : all };
  });
}

/** filterOptions are the distinct workflows and repositories of the items, sorted, for the toolbar selects. */
export function filterOptions(items: ItemSummary[]): { workflows: string[]; repositories: string[] } {
  const wf = new Set<string>();
  const repos = new Set<string>();
  for (const it of items) {
    if (it.workflowRef?.name) wf.add(it.workflowRef.name);
    for (const r of it.repositoryRefs ?? []) repos.add(r.name);
  }
  return { workflows: [...wf].sort(), repositories: [...repos].sort() };
}

export type EntryState = { label: string; color: "pink" | "yellow" | "red" | "gray" } | null;

const STATE_BY_PHASE: Record<string, NonNullable<EntryState>> = {
  AwaitingApproval: { label: "Needs you", color: "pink" },
  Blocked: { label: "Blocked", color: "yellow" },
  Failed: { label: "Failed", color: "red" },
  Waiting: { label: "Waiting", color: "gray" },
};

/** entryState is the small attention badge an entry carries: only where a human should look, plus a neutral Waiting. */
export function entryState(phase: string): EntryState {
  return STATE_BY_PHASE[phase] ?? null;
}
