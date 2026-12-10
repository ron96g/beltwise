---
apiVersion: factory.ai-dlc.io/v1alpha1
kind: Skill
metadata:
  name: verification
spec:
  description: Verify an implementation against its spec with traceable evidence.
---

# Verification

1. Read the `check-evidence` input: the factory's checks on the candidate commit (result, scope, failures, log tail).
   It is the build and test evidence; never run builds or tests yourself (no network; a local run is not evidence).
2. Map each acceptance criterion and automated obligation of the validation plan to a check (and, with read/grep, the
   test behind it) and its result. Name every criterion or obligation no evidence covers, and say if the input is
   missing.
3. Manual obligations are assessed at code review and in the pull request — don't report them as pending here.
4. Output a `verification-report` (JSON, validated at publish — repair from the error if it is refused) with this
   exact shape: `commit`, `repositories`, `outcome`, `evidenceSummary`, `criteria[{id, description?, status, evidence,
   checks?, manualReviews?}]`, `gaps[]`. No other fields.
5. **Verdict (`outcome`)**, exactly one of:
   - `pass`: every acceptance criterion is covered by a passing check in the evidence.
   - `partial`: every check in the evidence passed, but some criteria are only verified by inspection or no check covers them.
   - `fail`: a check in the evidence failed, or an acceptance criterion is violated or clearly unmet.
   Humans see it at the release gate; `evidenceSummary` gives the reasons in a few sentences.
   A criterion's `status` is exactly one of:
   - `verified`: a check in the evidence passed and covers it;
   - `failed`: a check failed, or the criterion is violated;
   - `satisfied-by-inspection`: the code meets it (cite `repo:path:line`), but no check proves it;
   - `awaiting-evidence`: its check is missing from the evidence or still pending;
   - `manual-review-pending`: the validation plan assigns it to a manual review (name it in `manualReviews`);
   - `not-covered`: nothing addresses it.
   Name every criterion that is not `verified` in `gaps` too.

```json
{
  "commit": "3f9c2ab",
  "repositories": ["controlplane"],
  "outcome": "partial",
  "evidenceSummary": "controlplane/build and controlplane/unit-tests passed on the candidate; no check covers AC3.",
  "criteria": [
    {"id": "AC1", "description": "The cache watches only its namespaces", "status": "verified",
     "evidence": "controlplane/unit-tests passed (TestCacheScope)", "checks": ["controlplane/unit-tests"]},
    {"id": "AC2", "status": "satisfied-by-inspection",
     "evidence": "`controlplane:cmd/main.go:88` sets DefaultNamespaces from --namespace"},
    {"id": "AC3", "status": "manual-review-pending", "evidence": "manager.yaml values", "manualReviews": ["MR1"]}
  ],
  "gaps": ["AC2 is proven only by inspection", "AC3 awaits manual review MR1 at code review"]
}
```
6. Verify; never repair. Do not edit the candidate workspace: any change invalidates the human-approved candidate and
   sends it back through the completeness barrier and review. Report defects for the developer instead.
