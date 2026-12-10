"use client";

import { Group, TextInput } from "@mantine/core";
import { useState } from "react";

import type { ItemSummary } from "../lib/api";
import { ItemsList } from "./ItemsList";

/**
 * ItemsBrowser holds the search input's state and hands the query to the presentational `ItemsList` (ADR-0106 §1). It
 * is the only client state on the items page; the list itself stays a function of its props.
 */
export function ItemsBrowser({ items }: { items: ItemSummary[] }) {
  const [query, setQuery] = useState("");
  return (
    <>
      <Group mb="md" align="center">
        <TextInput
          type="search"
          value={query}
          onChange={(event) => setQuery(event.currentTarget.value)}
          placeholder="Search items…"
          aria-label="Search items"
          w={{ base: "100%", sm: 360 }}
        />
      </Group>
      <ItemsList items={items} query={query} />
    </>
  );
}
