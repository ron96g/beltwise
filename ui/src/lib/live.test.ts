import assert from "node:assert/strict";
import test from "node:test";

import { backoffMs, eventsPath, parseChange } from "./live.ts";

test("eventsPath filters by item through the same-origin seam", () => {
  assert.equal(eventsPath(), "/api/ui/api/v1/events");
  assert.equal(eventsPath("a b"), "/api/ui/api/v1/events?item=a%20b");
});

test("backoffMs doubles and is capped", () => {
  assert.equal(backoffMs(0), 1000);
  assert.equal(backoffMs(1), 2000);
  assert.equal(backoffMs(10), 30_000);
});

test("parseChange accepts only change notices", () => {
  assert.deepEqual(parseChange('{"type":"modified","kind":"AgentRun","name":"r","namespace":"d","item":"i"}'), {
    type: "modified",
    kind: "AgentRun",
    name: "r",
    namespace: "d",
    item: "i",
  });
  assert.equal(parseChange("{}"), null);
  assert.equal(parseChange("nope"), null);
});

test("streamItem narrows on an item page only", async () => {
  const { streamItem } = await import("./live.ts");
  assert.equal(streamItem("/items/a%20b"), "a b");
  assert.equal(streamItem("/items/x/"), "x");
  assert.equal(streamItem("/board"), undefined);
  assert.equal(streamItem("/"), undefined);
  assert.equal(streamItem(null), undefined);
});

test("headerState: offline wins, otherwise the live state", async () => {
  const { headerState, HEADER_LABELS } = await import("./live.ts");
  assert.equal(headerState(false, "live"), "offline");
  assert.equal(headerState(false, "paused"), "offline");
  assert.equal(headerState(true, "paused"), "paused");
  assert.equal(headerState(true, "connecting"), "connecting");
  assert.deepEqual(Object.values(HEADER_LABELS), ["Live", "Connecting…", "Paused", "Offline"]);
});
