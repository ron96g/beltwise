# ADR-0160: Every published Mermaid diagram parses

- **Status:** Accepted; extended to discussion replies by ADR-0208
- **Amended by:** ADR-0187 Resolved question 15 — the manager image is `node:24-bookworm-slim` (pinned by digest) +
  `git`, not distroless: the kubernetes backend builds workspace bundles and ingests exports with git on the factory's
  own mirrors. It stays hardened — non-root (uid 65532), read-only root filesystem, all capabilities dropped, no
  privilege escalation (config/manager) — and the larger base is acceptable because the manager never runs workload
  code: git touches only the factory's own mirrors and bundles, every workload runs in a sandbox pod (rule 18).
  Follow-up: an image scan once CI builds images (there is no image-build job yet).
- **Date:** 2026-12-01
- **Amends:** ADR-0146 (the lightweight Mermaid validation; it ran only for types with a markdown contract)

## Context

An agent published a `pr-explanation` (markdown, no `spec.markdown` contract) whose diagram the console could not
render: `B -. human sets cp.ei.telekom.de/migration-approved-hash .-> R` → "Lexical error on line 10. Unrecognized
text." (a dotted edge label ends at its first `.`; quoting the label fixes it). ADR-0146's check is a keyword and
bracket heuristic — there is no Go Mermaid parser — and it only runs for types with a contract, so it neither caught the
grammar error nor ran on this type. "Published" must imply "renders in the console".

## Decision

1. **Every diagram of every markdown artifact is parsed.** `publish_artifact` extracts every ```` ```mermaid ```` block
   of a `format: markdown` artifact — with or without a contract — and parses it with **Mermaid's own parser, the
   version the console renders with** (`ui/package-lock.json`). A refused block is a structured repair error
   (`check: mermaid-parse`, Mermaid's message, the 1-based `diagram` and the `line` within it) and nothing is
   recorded. ADR-0146's contract checks (required diagram purposes/types, sections) still apply afterwards. Input is
   bounded (≤ 50 diagrams, ≤ 64 KiB each; beyond is a repair error, never sent to the parser).
2. **A port and a Node adapter.** `diagram.Validator { Validate(ctx, []string) ([]Error, error) }` in
   `controlplane/internal/diagram`; the `Node` adapter runs a factory-owned helper (`controlplane/mermaid-check/`:
   `check.mjs`, `mermaid` pinned exactly + `jsdom`, installed from its lockfile; `mermaid.initialize({startOnLoad:
   false, securityLevel: 'strict'})` then `mermaid.parse`). The helper is **one long-lived process**, started lazily
   and speaking JSON lines (one request per publish carrying all its diagrams): Mermaid's cold start (~2 s) is paid
   once, not per block or per publish. Requests are serialized (publishes are rare, a parse takes milliseconds). A
   timeout (`--mermaid-timeout`, default 30 s, including a cold start) or a crash stops the process; the next call
   starts a fresh one. The composition root wires it from `--mermaid-check` and `--node` (or node on PATH).
3. **Failure policy: fail closed, visibly.** When the helper cannot run (no node, crash, timeout, garbled output) a
   publish **with a diagram** returns a tool error (MCP `isError`) naming the infrastructure fault and saying nothing
   was recorded — not a repair verdict the agent would try to "fix", and never a fallback to the heuristic that would
   record an unrenderable diagram. Content without diagrams is unaffected. The manager logs at startup when no node is
   found. A fallback was rejected: it would silently reopen the defect this ADR closes.
   **Trust boundary.** The helper is factory code parsing untrusted agent output as data (jsdom without scripts,
   Mermaid `securityLevel: strict`); it never executes workload code (rule 18). It still runs with a minimal
   environment (no manager secrets, no service-account settings) and a capped V8 heap, and its stderr tail is attached
   to the infrastructure error.
4. **Version alignment is checked.** The helper pins the exact `mermaid` version; an acceptance test asserts it equals
   the console's resolved version in `ui/package-lock.json` (and the installed helper reports it), so a console upgrade
   fails the build until the helper follows.
5. **Authoring guidance.** The skills and agents that draw diagrams say: quote node and edge labels that contain
   punctuation (`. / : ( ) == --`), e.g. `A -. "label" .-> B`, `A["text (x)"]`; the repair error repeats it.
6. **Deployment.** The manager image is `distroless/nodejs` with the helper at `/mermaid-check` (installed in a Node
   build stage) and `FACTORY_NODE`/`FACTORY_MERMAID_CHECK` set; `make run`/`make run-bwrap` install the helper
   (`make mermaid-check`, `npm ci`) and pass its path. The helper has its own `go.mod` so the Go module ignores it.

```mermaid
sequenceDiagram
  participant A as Agent (sandbox)
  participant P as publish_artifact
  participant H as mermaid-check (node)
  A->>P: publish markdown with mermaid blocks
  P->>H: {id, diagrams[]} (one JSON line)
  H-->>P: {id, results[]} (ok or message + line)
  alt a block refused
    P-->>A: accepted false, mermaid-parse violations (diagram, line)
  else helper unavailable
    P-->>A: isError, nothing recorded
  else all parse
    P->>P: contract checks (ADR-0146), record Artifact
  end
```

## Consequences

- A published diagram renders in the console; an agent repairs from Mermaid's exact message.
- The manager image carries Node (~50 MB more); the helper's dependencies are pinned by its lockfile.
- ADR-0146's heuristic `Validate` stays as part of the contract check (it is cheap and names the type), but it is no
  longer the authority on whether a diagram parses.
