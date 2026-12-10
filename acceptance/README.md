# Acceptance criteria (proof-based verification)

Every feature is specified by numbered acceptance criteria and proven by named acceptance tests. This is the strategy
of [ADR-0100](../docs/adr/0100-proof-based-verification.md) and rule 21 in `AGENTS.md`.

## The loop

1. **Write the criteria first** in [`criteria.yaml`](criteria.yaml) as `AC-<item>-<n>` — one testable statement about
   observable behaviour each.
2. **Write one acceptance test per criterion**, exercising the **public surface** and named after the criterion:
   - Go: `controlplane/test/acceptance/…_test.go`, `func TestAC_M1_1_…`
   - TypeScript: `dataplane/test/acceptance/…test.ts`, `test("AC-M1-1: …")`
   - Boundary: a cross-plane test that drives the real control plane against the real data plane.
3. **Mark it `verified`** only when the test exists and passes. `pending` is honest and allowed.
4. **Prove it.** Run the acceptance tests and put the evidence — the command, its result, and the criterion mapping —
   into your summary.

## Check

```sh
python tools/acceptance.py --check     # validate the registry (CI)
python tools/acceptance.py --strict    # a `done` milestone must have no pending criteria
```

The checker fails when a `verified` criterion names a missing test, a test does not name its criterion, or a test names
a criterion that is not in the registry.

## Rules

- Unit tests are necessary but **not sufficient**; they assert the implementation, not the design.
- A criterion is never deleted; it moves `pending` → `verified`.
- A feature without a passing acceptance test is **not done**.
