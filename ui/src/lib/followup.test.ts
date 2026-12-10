import assert from "node:assert/strict";
import { test } from "node:test";

import type { ApprovalSummary, ArtifactSummary } from "./api";
import { handedOverThreads, verdictLabel } from "./followup";

const art = (name: string, type: string, content: unknown, createdAt: string): ArtifactSummary => ({
  name, stage: type === "pr-context" ? "follow-up-review" : "follow-up-review", type, format: "json", content: JSON.stringify(content), createdAt,
});
const ctx = art("c", "pr-context", { reviewThreads: [{ threadId: "502", path: "main.go", line: 2, comments: [{ url: "https://x/502" }] }] }, "2026-12-01T10:00:00Z");
const round = (name: string, at: string, threads: unknown[]) => art(name, "pr-review-report", { round: "follow-up", verdict: "accepted", threads }, at);
const ok = (at: string): ApprovalSummary => ({ name: "a" + at, phase: "Approved", stage: "follow-up-review", decision: "approve", createdAt: at });

test("AC-P2-11: the console lists the handed-over threads of approved rounds with their links", () => {
  const r1 = round("r1", "2026-12-01T10:01:00Z", [{ threadId: "502", verdict: "hand-over" }, { threadId: "503", verdict: "addressed" }]);
  assert.deepEqual(handedOverThreads({ artifacts: [ctx, r1], approvals: [ok("2026-12-01T10:02:00Z")] }), [
    { threadId: "502", path: "main.go", line: 2, url: "https://x/502", round: "r1" },
  ]);
  // Not approved yet: nothing is listed.
  assert.deepEqual(handedOverThreads({ artifacts: [ctx, r1], approvals: [] }), []);
  // A later approved round addressed it: no longer handed over.
  const r2 = round("r2", "2026-12-01T11:00:00Z", [{ threadId: "502", verdict: "addressed" }]);
  assert.deepEqual(handedOverThreads({ artifacts: [ctx, r1, r2], approvals: [ok("2026-12-01T10:02:00Z"), ok("2026-12-01T11:01:00Z")] }), []);
  assert.equal(verdictLabel("hand-over"), "handed over 👀");
});
