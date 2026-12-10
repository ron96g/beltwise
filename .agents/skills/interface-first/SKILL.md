---
name: interface-first
description: >-
  Mandatory workflow for adding or changing a port in beltwise: define or extend the port first (Go
  interface or TypeScript type), apply ISP, update the boundary contract, implement, wire in the composition root, test.
---

# Interface first (AGENTS.md rules 1–4, ADR-0099)

A "port" is a Go interface (`controlplane/internal/**`) or a TypeScript type (`dataplane/src/**/port.ts`). Interfaces
that cross the two planes are additionally written down in `contracts/`.

## Workflow

1. **Find the port.** Search the package you are changing, then `contracts/`, for an existing interface that expresses
   the capability.
   - If one exists and fits, implement it. Go to step 4.
   - If one *almost* fits, **don't widen it** for one implementation. Go to step 2.
2. **Design the port.**
   - One responsibility per interface. Split read/write/watch/status, and fetch/publish/read-comments.
   - Name it after the *role* (`Session`, `RunHandle`, `ItemFetcher`), not the technology (`BwrapClient`).
   - Arguments and results use model types or small DTOs defined beside the port.
   - Add a `Lookup`/`Registrar` pair when several implementations are selected by key.
   - Optional capabilities are separate interfaces plus a type assertion/guard.
3. **ISP check:** for each consumer, list the methods it actually calls. If a consumer uses fewer than all, split.
4. **If the port crosses the boundary, update `contracts/`** — direction, owner, payload, and the protocol version
   (`RUNTIME_PROTOCOL`).
5. **Implement.**
   - Go: depend on interfaces in constructors; no package imports a concrete adapter of another package.
   - TypeScript: depend on types in constructors; no `next`/`react` imports.
   - No `switch`/`if` over extension keys. Use a registry (rule 4).
6. **Register / wire** only in the composition root (`controlplane/cmd/`, `dataplane/src/index.ts`).
7. **Test** against the port with in-memory fakes. A boundary change updates the fakes on **both** sides.
8. **Verify:** `go build ./... && go test ./...` (controlplane), `npx tsc --noEmit && node --test` (dataplane),
   the manifests repository's `python tools/validate.py` if definitions changed (ADR-0195).
9. **Document:** new concept → glossary; changed decision → ADR.

## Checklist (copy into your summary)
- [ ] Port exists or was added before the implementation
- [ ] No existing port widened for a single implementation
- [ ] Consumers depend on the narrowest port
- [ ] Boundary interfaces written down in `contracts/`
- [ ] Wiring only in the composition root
- [ ] No type switches; registry used
- [ ] Tests against the port (both fakes if the boundary changed)
- [ ] go build/test, tsc/node --test, validate pass
