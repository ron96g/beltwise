---
name: proof-based-verification
description: >-
  Mandatory workflow for proving a feature works as designed (ADR-0100, AGENTS.md rule 21): write numbered acceptance
  criteria first, add an acceptance test per criterion, run them, and attach the proof to your summary.
---

# Proof-based verification (ADR-0100, AGENTS.md rule 21)

A feature is done when it is **proven**, not when it compiles.

## Workflow

1. **Write the criteria first** in `acceptance/criteria.yaml`, as `AC-<item>-<n>` (e.g. `AC-M1-3`). One testable
   statement about observable behaviour each. Prefer the user-visible outcome over the implementation.
2. **Add an acceptance test per criterion**, exercising the public surface:
   - Go: `controlplane/test/acceptance/`, `func TestAC_M1_3_…`
   - TypeScript: `dataplane/test/acceptance/`, `test("AC-M1-3: …")`
   - Boundary: a cross-plane test that drives the real control plane against the real data plane.
   The test must name the criterion; the checker looks for the id in the file.
3. **Implement** until the acceptance tests pass. Unit tests are welcome but not a substitute.
4. **Run and prove:**
   ```sh
   cd controlplane && go test ./test/acceptance/...
   cd dataplane && npm test
   python tools/acceptance.py --check
   ```
5. **Mark the criterion `verified`** in the registry — only when its test passes.
6. **Attach the proof** to your summary: the command, its result, and the criterion → test mapping. For example:
   ```
   AC-M1-1: go test ./test/acceptance/... → ok (TestAC_M1_1_AgentRunStartsOnSession)
   ```

## Rules

- Unit tests are necessary but not sufficient; they assert the implementation, not the design.
- `pending` is honest; `verified` requires a passing test.
- Never delete a criterion; move it `pending` → `verified`.
- A milestone closes with `python tools/acceptance.py --strict` (no pending criteria).

## Checklist (copy into your summary)
- [ ] Criteria written before the implementation
- [ ] One acceptance test per criterion, named after it
- [ ] Acceptance tests exercise the public surface
- [ ] `tools/acceptance.py --check` passes; touched criteria are `verified`
- [ ] Proof (command + result + mapping) in the summary
