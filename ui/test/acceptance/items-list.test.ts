// Acceptance test for the items list (ADR-0106 §1, re-skinned with Mantine in ADR-0108 §5, ADR-0100).
// Registry: acceptance/criteria.yaml (AC-M7-1).
import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";

import { ItemsList } from "../../src/components/ItemsList.tsx";
import type { ItemSummary } from "../../src/lib/api.ts";
import { filterItems } from "../../src/lib/view.ts";
import { renderInProvider } from "./support.ts";

const items: ItemSummary[] = [
  {
    name: "item-1",
    namespace: "default",
    title: "Fix the flaky test",
    phase: "Running",
    stage: "verify",
    round: 1,
    message: "waiting for the check",
    lastCheck: { name: "unit-tests", result: "pass", evidenceRef: "item-1-verify-r1" },
  },
  {
    name: "item-2",
    namespace: "default",
    title: "Add dark mode",
    phase: "Done",
    stage: "done",
    round: 2,
    message: "shipped",
  },
];

// AC-M7-1: the items list renders every item with a phase badge and its evidence, shows an explicit empty state, and
// narrows to matching items when a search term is applied.
test("AC-M7-1: the items list renders phase badges, evidence, an empty state and a search filter", () => {
  // Every item, with its phase badge and its evidence.
  const all = renderInProvider(h(ItemsList, { items }));
  assert.match(all, /Fix the flaky test/);
  assert.match(all, /Add dark mode/);
  assert.match(all, /Running/); // phase badge
  assert.match(all, /Done/); // phase badge
  assert.match(all, /unit-tests: pass/); // the item's evidence (lastCheck)
  assert.match(all, /2 of 2 items/); // the item count

  // An explicit empty state when there are no items.
  const empty = renderInProvider(h(ItemsList, { items: [] }));
  assert.match(empty, /No work items/);

  // A search term narrows the list to matching items.
  const narrowed = renderInProvider(h(ItemsList, { items, query: "dark" }));
  assert.match(narrowed, /Add dark mode/);
  assert.doesNotMatch(narrowed, /Fix the flaky test/);
  assert.match(narrowed, /1 of 2 items/);

  // A term that matches nothing shows an explicit empty state.
  const none = renderInProvider(h(ItemsList, { items, query: "zzz" }));
  assert.match(none, /No items match/);

  // The pure predicate behind the filter.
  assert.deepEqual(
    filterItems(items, "flaky").map((i) => i.name),
    ["item-1"],
  );
  assert.deepEqual(
    filterItems(items, "verify").map((i) => i.name),
    ["item-1"],
  );
  assert.deepEqual(
    filterItems(items, "  ").map((i) => i.name),
    ["item-1", "item-2"],
  );
  assert.deepEqual(filterItems(items, "nothing").map((i) => i.name), []);
});
