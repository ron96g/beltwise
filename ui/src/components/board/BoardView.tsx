"use client";

import { Group, ScrollArea, Select, Text, TextInput, Title } from "@mantine/core";
import { useMemo, useState, type ReactNode } from "react";

import type { ItemSummary } from "../../lib/api";
import { DONE_LIMIT, buildColumns, filterBoard, filterOptions, parseSort, sortHref, type BoardSort } from "../../lib/board";
import { AnchorLink } from "../AppLink";
import { BoardEntry } from "./BoardEntry";
import classes from "./board.module.css";

/**
 * BoardView is the read-only Kanban board (ADR-0194): a search and neutral Workflow/Repository selects narrow five fixed
 * status columns, each ordered by the sort select (kept in `?sort=`, ADR-0212). It never writes; the live control re-runs
 * the page's server read on a change (ADR-0133 §4), and the columns re-sort from the fresh items.
 */
export function BoardView({ items, actions, sort: initialSort }: { items: ItemSummary[]; actions?: ReactNode; sort?: string }) {
  const [sort, setSortState] = useState<BoardSort>(() => parseSort(initialSort));
  const setSort = (next: BoardSort) => {
    setSortState(next);
    if (typeof window !== "undefined") window.history.replaceState(window.history.state, "", sortHref(window.location.href, next));
  };
  const [query, setQuery] = useState("");
  const [workflow, setWorkflow] = useState<string | null>(null);
  const [repository, setRepository] = useState<string | null>(null);
  const options = useMemo(() => filterOptions(items), [items]);
  const columns = useMemo(
    () => buildColumns(filterBoard(items, { query, workflow, repository }), sort),
    [items, query, workflow, repository, sort],
  );
  return (
    <>
      <Group mb="md" align="center" justify="space-between">
        <Group align="center">
          <TextInput
            type="search"
            value={query}
            onChange={(event) => setQuery(event.currentTarget.value)}
            placeholder="Search items…"
            aria-label="Search items"
            w={{ base: "100%", sm: 280 }}
          />
          <Select
            aria-label="Workflow"
            placeholder="All workflows"
            data={[{ value: "", label: "All workflows" }, ...options.workflows.map((w) => ({ value: w, label: w }))]}
            value={workflow ?? ""}
            onChange={(v) => setWorkflow(v || null)}
            allowDeselect={false}
            w={200}
          />
          <Select
            aria-label="Repository"
            placeholder="All repositories"
            data={[{ value: "", label: "All repositories" }, ...options.repositories.map((r) => ({ value: r, label: r }))]}
            value={repository ?? ""}
            onChange={(v) => setRepository(v || null)}
            allowDeselect={false}
            w={200}
          />
          <Select
            aria-label="Sort"
            data={[
              { value: "updated", label: "Recently updated" },
              { value: "created", label: "Newest" },
            ]}
            value={sort}
            onChange={(v) => setSort(parseSort(v))}
            allowDeselect={false}
            w={180}
          />
        </Group>
        {actions}
      </Group>
      <ScrollArea type="auto" offsetScrollbars>
        <Group align="flex-start" wrap="nowrap" gap="md">
          {columns.map((col) => (
            <section key={col.id} className={classes.column} data-board-column={col.id}>
              <Group justify="space-between" mb="xs" px={8} wrap="nowrap">
                <Title order={2} size="h5">
                  {col.title}
                </Title>
                <Text size="sm" c="dimmed" data-column-count aria-label={`${col.total} ${col.title}`}>
                  {col.total}
                </Text>
              </Group>
              <div className={classes.list}>
                {col.items.length === 0 ? (
                  <Text size="xs" c="dimmed" ta="center" py="md">
                    Nothing here
                  </Text>
                ) : (
                  col.items.map((item) => <BoardEntry key={item.name} item={item} sort={sort} />)
                )}
                {col.id === "done" && col.total > DONE_LIMIT ? (
                  <AnchorLink href="/" size="xs" ta="center" py="xs" data-done-more>
                    Showing the {sort === "updated" ? "most recently updated" : "newest"} {DONE_LIMIT} of {col.total} — all items →
                  </AnchorLink>
                ) : null}
              </div>
            </section>
          ))}
        </Group>
      </ScrollArea>
    </>
  );
}
