// Unit tests for the pure relative-time helper (ADR-0112 §1).
import assert from "node:assert/strict";
import test from "node:test";

import { timeAgo } from "./time";

test("timeAgo renders a short relative time and tolerates a missing value", () => {
  const now = Date.parse("2026-11-28T12:00:00Z");
  assert.equal(timeAgo("2026-11-28T11:59:30Z", now), "30s ago");
  assert.equal(timeAgo("2026-11-28T11:55:00Z", now), "5m ago");
  assert.equal(timeAgo("2026-11-28T09:00:00Z", now), "3h ago");
  assert.equal(timeAgo("2026-11-26T12:00:00Z", now), "2d ago");
  assert.equal(timeAgo(undefined, now), "");
  assert.equal(timeAgo("not-a-date", now), "");
});
