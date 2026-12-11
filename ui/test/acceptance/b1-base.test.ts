// Acceptance tests for a work item's base in the console (ADR-0168 §2/§6).
// Registry: acceptance/criteria.yaml (AC-B1-8).
import assert from "node:assert/strict";
import test from "node:test";
import { AppRouterContext } from "next/dist/shared/lib/app-router-context.shared-runtime";
import { createElement as h, type ReactElement } from "react";

import { ItemLineage } from "../../src/components/ItemLineage.tsx";
import { basePreviewPath, type ItemSummary } from "../../src/lib/api.ts";
import { baseFromForm, baseLabel } from "../../src/lib/base.ts";
import { renderInProvider } from "./support.ts";

const router = { push() {}, replace() {}, refresh() {}, back() {}, forward() {}, prefetch() {} };
const render = (el: ReactElement) => renderInProvider(h(AppRouterContext.Provider, { value: router as never }, el));

const item = (over: Partial<ItemSummary>): ItemSummary => ({ name: "i", namespace: "default", title: "t", phase: "Running", stage: "plan", round: 1, message: "", ...over });

test("AC-B1-8: the New item form's Based on builds the base, previews it live, and the header shows the base with the pinned SHA", () => {
  assert.deepEqual(baseFromForm("default", "", "app"), {});
  assert.deepEqual(baseFromForm("pullRequest", "#12", "app"), { base: { repository: "app", kind: "pullRequest", pullRequest: 12 } });
  assert.deepEqual(baseFromForm("branch", " feat/x ", "app"), { base: { repository: "app", kind: "branch", branch: "feat/x" } });
  assert.deepEqual(baseFromForm("commit", "abc1234", "app"), { base: { repository: "app", kind: "commit", commit: "abc1234" } });
  assert.match(baseFromForm("pullRequest", "x", "app").error ?? "", /positive whole number/);
  assert.match(baseFromForm("commit", "zz", "app").error ?? "", /hexadecimal/);
  assert.match(baseFromForm("branch", "x", undefined).error ?? "", /repository/);
  assert.equal(
    basePreviewPath({ repository: "app", kind: "pullRequest", pullRequest: 12 }),
    "/api/ui/api/v1/base-preview?repository=app&kind=pullRequest&pullRequest=12",
  );

  assert.equal(baseLabel({ repository: "app", kind: "pullRequest", pullRequest: 12 }), "Based on PR #12");
  assert.equal(baseLabel({ repository: "app", kind: "branch", branch: "feat/x" }), "Based on branch feat/x");
  const sha = "1111111222222233333334444444555555566666";
  const html = render(h(ItemLineage, { item: item({ base: { repository: "app", kind: "pullRequest", pullRequest: 12 }, revision: sha }), followUps: [] }));
  assert.match(html, /Based on PR #12/);
  assert.match(html, /@ 1111111/);
  assert.doesNotMatch(render(h(ItemLineage, { item: item({}), followUps: [] })), /data-item-lineage/);
});
