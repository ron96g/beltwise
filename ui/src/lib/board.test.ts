// Unit tests for the Kanban board's pure helpers (ADR-0194).
import assert from "node:assert/strict";
import test from "node:test";

import type { ItemSummary } from "./api";
import { DONE_LIMIT, buildColumns, entryState, columnFor, filterBoard, filterOptions, parseSort, sortHref } from "./board";

const item = (name: string, phase: string, extra: Partial<ItemSummary> = {}): ItemSummary => ({
  name, namespace: "default", title: name, phase, stage: "s", round: 1, message: "", ...extra,
});

test("columnFor maps every status phase to its fixed column", () => {
  assert.deepEqual(
    ["New", "Waiting", "Running", "AwaitingApproval", "Blocked", "Failed", "Done", "Closed", ""].map(columnFor),
    ["queued", "queued", "running", "needs-you", "blocked", "blocked", "done", "done", "queued"],
  );
});

test("buildColumns keeps five columns in order and caps Done", () => {
  const done = Array.from({ length: DONE_LIMIT + 3 }, (_, i) => item(`d${i}`, i % 2 ? "Closed" : "Done"));
  const cols = buildColumns([item("r", "Running"), item("q", "New"), ...done, item("f", "Failed")]);
  assert.deepEqual(cols.map((c) => c.title), ["Queued", "Running", "Needs you", "Blocked / Failed", "Done"]);
  const d = cols[4]!;
  assert.equal(d.total, DONE_LIMIT + 3);
  assert.equal(d.items.length, DONE_LIMIT);
  assert.equal(d.items[0]!.name, "d0");
  assert.equal(cols[3]!.items[0]!.name, "f");
  assert.equal(cols[2]!.total, 0);
});

test("filterBoard narrows by search, workflow and repository", () => {
  const items = [
    item("a", "Running", { title: "Alpha", workflowRef: { name: "w1" }, repositoryRefs: [{ name: "r1" }] }),
    item("b", "Done", { title: "Beta", workflowRef: { name: "w2" }, repositoryRefs: [{ name: "r2" }, { name: "r1" }] }),
  ];
  assert.deepEqual(filterBoard(items, {}).map((i) => i.name), ["a", "b"]);
  assert.deepEqual(filterBoard(items, { query: "beta" }).map((i) => i.name), ["b"]);
  assert.deepEqual(filterBoard(items, { workflow: "w1" }).map((i) => i.name), ["a"]);
  assert.deepEqual(filterBoard(items, { repository: "r1" }).map((i) => i.name), ["a", "b"]);
  assert.deepEqual(filterBoard(items, { repository: "r2", workflow: "w1" }), []);
  assert.deepEqual(filterOptions(items), { workflows: ["w1", "w2"], repositories: ["r1", "r2"] });
});

test("entryState badges only attention states and a neutral Waiting", () => {
  assert.equal(entryState("AwaitingApproval")?.color, "pink");
  assert.equal(entryState("Blocked")?.color, "yellow");
  assert.equal(entryState("Failed")?.color, "red");
  assert.equal(entryState("Waiting")?.color, "gray");
  assert.equal(entryState("Running"), null);
  assert.equal(entryState("Done"), null);
});

test("AC-C38-2: buildColumns orders each column by updatedAt (else createdAt), newest first, ties by name", () => {
  const cols = buildColumns([
    item("old-touched", "Running", { createdAt: "2026-01-01T00:00:00Z", updatedAt: "2026-03-01T00:00:00Z" }),
    item("new-idle", "Running", { createdAt: "2026-02-01T00:00:00Z", updatedAt: "2026-02-01T00:00:00Z" }),
    item("no-update", "Running", { createdAt: "2026-02-15T00:00:00Z" }),
    item("tie-b", "Running", { createdAt: "2026-01-01T00:00:00Z", updatedAt: "2026-01-05T00:00:00Z" }),
    item("tie-a", "Running", { createdAt: "2026-01-02T00:00:00Z", updatedAt: "2026-01-05T00:00:00Z" }),
  ]);
  assert.deepEqual(cols[1]!.items.map((i) => i.name), ["old-touched", "no-update", "new-idle", "tie-a", "tie-b"]);
  const created = buildColumns(cols[1]!.items, "created");
  assert.deepEqual(created[1]!.items.map((i) => i.name), ["no-update", "new-idle", "tie-a", "old-touched", "tie-b"]);
});

test("the Done cap keeps the most recently updated items", () => {
  const done = Array.from({ length: DONE_LIMIT + 2 }, (_, i) =>
    item(`d${String(i).padStart(2, "0")}`, "Done", { createdAt: "2026-01-01T00:00:00Z", updatedAt: `2026-02-01T00:${String(i).padStart(2, "0")}:00Z` }));
  const d = buildColumns(done)[4]!;
  assert.equal(d.items[0]!.name, `d${DONE_LIMIT + 1}`);
  assert.ok(!d.items.some((i) => i.name === "d00" || i.name === "d01"));
});

test("parseSort and sortHref keep the sort in ?sort= (the default drops it)", () => {
  assert.equal(parseSort(null), "updated");
  assert.equal(parseSort("bogus"), "updated");
  assert.equal(parseSort("created"), "created");
  assert.equal(sortHref("http://x/board?q=1", "created"), "/board?q=1&sort=created");
  assert.equal(sortHref("http://x/board?sort=created", "updated"), "/board");
});
