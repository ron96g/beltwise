import assert from "node:assert/strict";
import { test } from "node:test";
import { parse as parseYAML } from "yaml";

import { asVerificationReport, codeRefs, reportSummary } from "./verification-report.ts";

const report = {
  commit: "3f9c2ab",
  outcome: "partial",
  evidenceSummary: "s",
  criteria: [
    { id: "AC1", status: "verified", evidence: "e" },
    { id: "AC2", status: "verified", evidence: "e" },
    { id: "AC3", status: "awaiting-evidence", evidence: "e" },
    { id: "AC4", status: "awaiting-evidence", evidence: "e" },
    { id: "AC5", status: "awaiting-evidence", evidence: "e" },
    { id: "AC6", status: "manual-review-pending", evidence: "e" },
  ],
  gaps: [],
};

// AC-C21-4 (pure part): the stage-card summary counts the criteria by status; a legacy YAML report is not a v1 report,
// so the console falls back to its generic summary and raw rendering.
test("AC-C21-4: the verification-report summary and legacy tolerance", () => {
  const r = asVerificationReport(report);
  assert.ok(r);
  assert.equal(reportSummary(r), "2/6 verified · 3 awaiting evidence · 1 manual");
  const legacy = parseYAML("commit: abc\nrepository: cp\noutcome: partial\nevidence_status: text\ncriteria:\n  - id: AC1\n    status: unverified-execution\n    evidence: x\ngaps: [a]\n");
  assert.equal(asVerificationReport(legacy), undefined);
  assert.equal(asVerificationReport("free text"), undefined);
  assert.equal(asVerificationReport(null), undefined);
  assert.equal(codeRefs("see controlplane:cmd/main.go:88 and `a.go:1`"), "see `controlplane:cmd/main.go:88` and `a.go:1`");
});
