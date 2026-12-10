---
name: dataplane-extraction
description: >-
  How to extract and refactor data-plane code from the v1 reference implementation (../software-factory) into
  dataplane/. Use when building the session, the runner, the model proxy or the tool surface. Refactoring is expected;
  preserving v1's hacks is not.
---

# Data-plane extraction (AGENTS.md rule 20, ADR-0099, ADR-0080)

The data plane is **extracted** from the v1 reference, not rewritten from scratch — and not copied verbatim. v1's
implementation is a starting point to be reshaped for the new boundary.

## Where the code is

In `../software-factory/web/src/core/`:

| Concern | Reference path |
|---|---|
| OpenCode host + executor | `adapters/opencode/host.ts`, `adapters/opencode/executor.ts` |
| Agent-runtime port + job types | `ports/agent-runtime.ts`, `agents/agent-runtime-executor.ts` |
| Sandbox | `adapters/sandbox/bwrap.ts`, `adapters/runtime/bwrap.ts` |
| Model proxy | `agents/model-proxy.ts`, `adapters/model-proxy/http.ts`, `adapters/model-proxy/tokens.ts` |
| Tool surface / harness | `agents/run-harness.ts`, `agents/sandbox-tools.ts`, `agents/recorded-tool-turns.ts` |
| Toolchain | `adapters/toolchain/toolchain.ts` |
| Transcript types | `ports/transcripts.ts`, `transcripts/*` |

## How to extract

1. **Start from the port.** Write (or copy) the TypeScript port in `dataplane/src/**/port.ts` first. The v1 port
   (`AgentRuntime`, `RuntimeJob`, `RuntimeEvent`, `RuntimeExporter`) is the reference for the shape.
2. **Reshape to the session model.** v1 is per-run; v2 adds a per-item **session** above it. Split the code: what
   provisions the workspace + toolchain belongs to the session; what runs one loop belongs to the execution.
3. **Refactor while you move.**
   - Replace hand-rolled primitives with the real thing (git via the sandbox, not bespoke plumbing).
   - Delete workarounds kept "just in case" unless a test justifies them.
   - Remove v1 coupling: no `factory.ts`, no store, no Next.js, no domain logic. The data plane depends only on its own
     ports, the sandbox, and the boundary contract.
   - Prefer clarity over a faithful port.
4. **Keep the guarantees** (ADR-0080): per-run isolation, no long-lived secret, no `status` writes, the model proxy and
   tool surface are the only reachable destinations, outputs are data.
5. **Test locally.** A data-plane unit test runs a run against a fake control plane (proxy + tool surface) and asserts
   events, result and export.
6. **Say what you refactored** in the summary, and why.

## Checklist (copy into your summary)
- [ ] Port written first; v1 used as reference, not copied blind
- [ ] Session vs execution split respected
- [ ] No store/Next.js/domain coupling; no `status` writes
- [ ] Hand-rolled primitives replaced with platform primitives where possible
- [ ] Refactorings called out in the summary
- [ ] Unit test against a fake control plane
