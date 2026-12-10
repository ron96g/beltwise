# Data plane (TypeScript)

The per-item **session** (workspace + toolchain) and the per-run **execution** running the OpenCode agent loop in an
enforced sandbox. It executes and reports; it has **no authority** (never writes status, never holds a long-lived
secret).

The data plane is **extracted and refactored** from the v1 reference (`../software-factory`), not rewritten — see the
`dataplane-extraction` skill.

## Bootstrap

```sh
cd dataplane
npm install
npm run typecheck     # tsc --noEmit
npm test              # node --test
```

## Layout

```
runner.ts                 the sandbox entrypoint: runs the real OpenCode host (the bwrap backend launches it)
src/session/port.ts       the data plane's side of the boundary (session + run)
src/runner/port.ts        a runner executes one run's agent loop
src/runner/opencode/      the OpenCode host: materialize the delivered agent/skills/inputs, drive a session
src/runner/mcp-shim.mjs   the stdio MCP shim that proxies the factory's tools to the control socket
src/testing/              fakes (the "fake control plane" for data-plane tests)
src/index.ts              composition root
```

## Where the code comes from

In `../software-factory/web/src/core/`:

| Concern | Reference |
|---|---|
| OpenCode host + executor | `adapters/opencode/host.ts`, `adapters/opencode/executor.ts` |
| Sandbox | `adapters/sandbox/bwrap.ts`, `adapters/runtime/bwrap.ts` |
| Model proxy | `agents/model-proxy.ts`, `adapters/model-proxy/http.ts` |
| Tool surface | `agents/run-harness.ts`, `agents/sandbox-tools.ts` |

Read it, reshape it, and refactor the hacks out (AGENTS.md rule 20). Do not copy v1's store, Next.js, or domain logic.
