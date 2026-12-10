// Acceptance tests for a readable item detail (ADR-0190).
// Registry: acceptance/criteria.yaml (AC-M39-1..6).
import assert from "node:assert/strict";
import test from "node:test";
import { AppRouterContext } from "next/dist/shared/lib/app-router-context.shared-runtime";
import { createElement as h, type ReactElement } from "react";

import { ItemView } from "../../src/components/ItemView.tsx";
import { ItemPanels } from "../../src/components/ItemPanels.tsx";
import { ResultSection } from "../../src/components/ResultSection.tsx";
import { StageArtifacts } from "../../src/components/StageArtifacts.tsx";
import { FailureAlerts } from "../../src/components/FailureAlerts.tsx";
import type { ArtifactSummary, ItemDetail } from "../../src/lib/api.ts";
import { groupAttempts } from "../../src/lib/attempts.ts";
import { parseTab, tabHref } from "../../src/lib/item-tabs.ts";
import { planDesignArtifacts } from "../../src/lib/plan-design.ts";
import { pageTools } from "../../src/lib/page-tools.ts";
import { registerNavigator } from "../../src/lib/rivet/page-state.ts";
import { renderInProvider } from "./support.ts";

const router = { push() {}, replace() {}, refresh() {}, back() {}, forward() {}, prefetch() {} };
const render = (el: ReactElement) => renderInProvider(h(AppRouterContext.Provider, { value: router as never }, el));

const art = (name: string, type: string, stage: string, createdAt: string, content = `# ${type} ${name}`, producedBy?: string): ArtifactSummary => ({
  name,
  type,
  stage,
  format: "markdown",
  content,
  createdAt,
  producedBy: producedBy ? { name: producedBy } : undefined,
});

const STAGES = ["plan", "spec-review", "design", "implement", "verify", "ship"];

function base(): ItemDetail {
  return {
    item: { name: "item-1", namespace: "default", title: "Readable", phase: "Running", stage: "verify", round: 1, message: "" },
    workflow: {
      name: "factory-plan",
      stages: STAGES,
      phases: [
        { name: "inception", stages: ["plan", "spec-review", "design"] },
        { name: "construction", stages: ["implement", "verify", "ship"] },
      ],
      gates: [
        { stage: "plan", type: "verification-plan-review", reviews: ["implementation-plan", "units-of-work"] },
        { stage: "spec-review", type: "human-approval", reviews: ["review-report"] },
        { stage: "design", type: "human-approval", reviews: ["domain-model"] },
        { stage: "ship", type: "human-approval", reviews: ["pr-description"] },
      ],
    },
    runs: [{ name: "item-1-implement-u1-r1", phase: "Succeeded", stage: "implement", unit: "u1" }],
    checks: [],
    workspaces: [],
    approvals: [],
    clarifications: [],
    outbox: [],
    artifacts: [
      art("sig", "signal", "signal", "2026-01-01T00:00:00Z", "# the intent"),
      art("plan-1", "implementation-plan", "plan", "2026-01-01T00:01:00Z", "# the plan"),
      art("uow-1", "units-of-work", "plan", "2026-01-01T00:01:00Z", "# units v1"),
      art("uow-2", "units-of-work", "plan", "2026-01-01T00:02:00Z", "# units v2"),
      art("rr-1", "review-report", "spec-review", "2026-01-01T00:03:00Z", "# spec review"),
      art("dm-1", "domain-model", "design", "2026-01-01T00:04:00Z", "# the domain model"),
      art("vr-1", "verification-report", "verify", "2026-01-01T00:05:00Z", "# verified"),
      art("pd-1", "pr-description", "ship", "2026-01-01T00:06:00Z", "# the PR description"),
    ],
    artifactTypes: Object.fromEntries(
      ["signal", "implementation-plan", "units-of-work", "domain-model", "verification-report", "pr-description", "review-report"].map((t) => [
        t,
        { format: "markdown", exportDesign: t !== "review-report" },
      ]),
    ),
  } as unknown as ItemDetail;
}

test("AC-M39-1: the item detail has four tabs, kept in ?tab=, and Rivet can select one", () => {
  assert.equal(parseTab("plan"), "plan");
  assert.equal(parseTab("bogus"), "overview");
  assert.equal(parseTab(undefined), "overview");
  assert.equal(tabHref("http://c/items/x?run=r1", "implementation"), "/items/x?run=r1&tab=implementation");
  assert.equal(tabHref("http://c/items/x?tab=plan", "overview"), "/items/x");

  const html = render(h(ItemView, { detail: base(), itemName: "item-1", tab: "plan" }));
  for (const label of ["Overview", "Plan &amp; Design", "Implementation &amp; checks", "Activity"]) assert.match(html, new RegExp(label));
  assert.match(html, /data-item-tab="plan"[^>]*data-active="true"|data-active="true"[^>]*data-item-tab="plan"/);

  const asked: string[] = [];
  const off = registerNavigator({ selectPhase: () => false, openStage: () => false, openRun: () => false, selectTab: (t) => (asked.push(t), true) });
  try {
    const tool = pageTools().find((t) => t.name === "select_tab");
    assert.ok(tool, "select_tab is a page tool");
    assert.deepEqual(tool!.execute({ tab: "plan" }, {} as never), { shown: "plan" });
    assert.deepEqual(asked, ["plan"]);
  } finally {
    off();
  }
});

test("AC-M39-2: Plan & Design shows the newest approved design artifacts before code, whatever the stage", () => {
  const d = base();
  assert.deepEqual(planDesignArtifacts(d), [], "nothing approved yet");
  assert.match(render(h(ItemView, { detail: d, itemName: "item-1", tab: "plan" })), /data-plan-design-empty/);

  d.approvals = [
    { name: "a0", phase: "Approved", stage: "plan", decision: "approve", createdAt: "2026-01-01T00:02:30Z" },
    { name: "a1", phase: "Approved", stage: "spec-review", decision: "approve", createdAt: "2026-01-01T00:03:30Z" },
    { name: "a2", phase: "Approved", stage: "design", decision: "approve", createdAt: "2026-01-01T00:04:30Z" },
    { name: "a3", phase: "Approved", stage: "ship", decision: "approve", createdAt: "2026-01-01T00:06:30Z" },
  ];
  d.checks = [{ name: "item-1-implement-u1-build-r1", phase: "Succeeded", check: "build", commit: "c1", result: "pass", stage: "implement" }];
  assert.deepEqual(
    planDesignArtifacts(d).map((a) => a.name),
    ["plan-1", "uow-2", "dm-1"],
    "the intent, a non-design type, later stages and an older version are left out",
  );
  const html = render(h(ItemView, { detail: d, itemName: "item-1", tab: "plan" }));
  assert.match(html, /data-plan-design-artifact="implementation-plan"/);
  assert.match(html, /data-plan-design-artifact="domain-model"/);
  assert.doesNotMatch(html, /data-plan-design-artifact="pr-description"/);

  // An approval of the plan's own gate approves the plan, not the later design.
  d.approvals = [{ name: "a0", phase: "Approved", stage: "plan", decision: "approve", createdAt: "2026-01-01T00:02:30Z" }];
  assert.deepEqual(planDesignArtifacts(d).map((a) => a.name), ["plan-1", "uow-2"]);
});

test("AC-M39-6: Plan & Design requires an approval of the artifact's own gate made after it", () => {
  const names = (d: ItemDetail) => planDesignArtifacts(d).map((a) => a.name);
  const later = { name: "a2", phase: "Approved", stage: "design", decision: "approve", createdAt: "2026-01-01T00:04:30Z" };

  const open = base();
  open.approvals = [{ name: "a0", phase: "Pending", stage: "plan", createdAt: "2026-01-01T00:02:30Z" }, later];
  assert.deepEqual(names(open), ["dm-1"], "own gate open: the plan is hidden although a later gate approved");

  const rejected = base();
  rejected.approvals = [{ name: "a0", phase: "Rejected", stage: "plan", decision: "reject", createdAt: "2026-01-01T00:02:30Z" }, later];
  assert.deepEqual(names(rejected), ["dm-1"], "own gate rejected: hidden");

  const approved = base();
  approved.approvals = [{ name: "a0", phase: "Approved", stage: "plan", decision: "approve", createdAt: "2026-01-01T00:02:30Z" }];
  assert.deepEqual(names(approved), ["plan-1", "uow-2"], "own gate approved: shown");

  const newer = base();
  newer.artifacts = [...newer.artifacts!, art("plan-2", "implementation-plan", "plan", "2026-01-01T00:07:00Z", "# plan v2 (unapproved)")];
  newer.approvals = [
    { name: "a0", phase: "Approved", stage: "plan", decision: "approve", createdAt: "2026-01-01T00:02:30Z" },
    { name: "a0b", phase: "Pending", stage: "plan", createdAt: "2026-01-01T00:07:30Z" },
  ];
  assert.deepEqual(names(newer), ["plan-1", "uow-2"], "a newer unapproved version: the approved one stays");
});

test("AC-M39-3: only the newest attempt of each check and verification artifact shows, the rest behind a toggle", () => {
  const d = base();
  const log = "=== sandbox: network=none caches=go-build\n=== tools: gotestsum\nPASS ok";
  d.checks = [
    { name: "item-1-implement-u1-build-r1", phase: "Failed", check: "build", commit: "c1", result: "fail", stage: "implement", log },
    { name: "item-1-implement-u1-build-r2", phase: "Succeeded", check: "build", commit: "c2", result: "pass", stage: "implement", log },
    { name: "item-1-implement-u1-build-r3", phase: "Succeeded", check: "build", commit: "c3", result: "passed-not-applicable", stage: "implement", log },
    { name: "item-1-implement-u2-unit-tests-r1", phase: "Succeeded", check: "unit-tests", commit: "c3", result: "pass", stage: "implement", log },
  ];
  d.artifacts = [
    art("ur-1", "unit-result", "implement", "2026-01-01T00:01:00Z", "# u1 attempt 1", "item-1-implement-u1-r1-a1"),
    art("ur-2", "unit-result", "implement", "2026-01-01T00:02:00Z", "# u1 attempt 2", "item-1-implement-u1-r1-a2"),
    art("vr-1", "verification-report", "verify", "2026-01-01T00:03:00Z", "# report r1", "item-1-verify-r1"),
    art("vr-2", "verification-report", "verify", "2026-01-01T00:04:00Z", "# report r2", "item-1-verify-r2"),
  ];
  const groups = groupAttempts(d.checks, (c) => c.name);
  assert.equal(groups.length, 2);
  assert.equal(groups[0]!.newest.name, "item-1-implement-u1-build-r3");
  assert.equal(groups[0]!.earlier.length, 2);

  const html = render(h(ItemPanels, { detail: d, only: ["verification", "checks"] }));
  assert.match(html, /data-check-row="item-1-implement-u1-build-r3"/);
  assert.doesNotMatch(html, /data-check-row="item-1-implement-u1-build-r1"/);
  assert.match(html, /Show 2 earlier attempts/);
  assert.doesNotMatch(html, /=== sandbox/);
  assert.match(html, /PASS ok/);
  assert.match(html, /passed-not-applicable/);
  assert.match(html, /text-overflow:clip/);
  assert.match(html, /u1 attempt 2/);
  assert.doesNotMatch(html, /u1 attempt 1/);
  assert.match(html, /report r2/);
  assert.doesNotMatch(html, /report r1/);
  assert.match(html, /Show 1 earlier attempt</);
});

test("AC-M39-4: an artifact Action required renders is a reference in Result and skipped in the stage card", () => {
  const d = base();
  d.item = { ...d.item, phase: "AwaitingApproval", stage: "ship" };
  d.approvals = [
    { name: "a-old", phase: "Approved", stage: "ship", decision: "approve" },
    { name: "a-new", phase: "AwaitingApproval", stage: "ship" },
  ];
  const result = render(h(ResultSection, { detail: d, onOpenRun: () => {} }));
  assert.match(result, /data-result-reference="pd-1"/);
  assert.doesNotMatch(result, /the PR description/);

  const stage = render(h(StageArtifacts, { stage: "ship", detail: d }));
  assert.match(stage, /data-stage-artifacts-elsewhere="ship"/);
  assert.doesNotMatch(stage, /the PR description/);
});

test("AC-M39-5: a failed item says its failure once, with the related failures folded", () => {
  const d = base();
  const message = "agent run item-1-implement-u1-r1 failed: model unavailable";
  d.item = { ...d.item, phase: "Failed", stage: "implement", message };
  d.failures = [
    { kind: "AgentRun", name: "item-1-implement-u1-r1", stage: "implement", message: "model unavailable" },
    { kind: "CheckRun", name: "item-1-implement-u1-build-r1", stage: "implement", message: "exit 1" },
  ];
  const html = render(h(ItemView, { detail: d, itemName: "item-1" }));
  assert.equal(html.split(message).length - 1, 1, "the message appears once");
  assert.match(html, /Show 2 related failures/);
  assert.doesNotMatch(html, /data-failure="item-1-implement-u1-r1"/, "children are folded");
  assert.doesNotMatch(html, /data-now-in/);

  const alerts = render(h(FailureAlerts, { item: d.item, failures: d.failures }));
  assert.equal((alerts.match(/role="alert"/g) ?? []).length, 1, "one banner");
});
