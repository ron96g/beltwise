# AGENTS.md

Binding instructions for **every** agent (AI or human) working in **beltwise**.
Read this file completely before you change anything.

> **`../software-factory` (v1) is frozen and read-only.** It is the *reference implementation*: read it to understand
> behaviour, and extract code from it deliberately — but **never edit it**. Every new feature is implemented here.
> If a task conflicts with this file or an accepted ADR, stop and propose an ADR first.

---

## 1. What we are building

The second generation of the software factory (AI-DLC as code), split into **two planes**:

- **Control plane** (Go, kubebuilder): the resource model as Kubernetes custom resources (CRDs), admission webhooks,
  reconcilers, the workflow engine, gates, the outbox, and check orchestration. It **decides and records**.
- **Data plane** (TypeScript): a per-item **session** (workspace + toolchain) and a per-run **execution** running the
  OpenCode agent loop inside an enforced sandbox. It **executes and reports**.

They meet at exactly **four interfaces** (ADR-0080 §1, ADR-0099):

1. the **run job API** (control → data), 2. the **model proxy** (data → control), 3. the **scoped tool surface**
   (data → control), 4. the **export contract** (data → control).

**Why v2 exists.** The resource model is genuinely Kubernetes-native (CRDs, watch, status subresource, admission,
leases), so the control plane is idiomatic Go; the data plane is the OpenCode runner plus sandbox, which already
exists in v1 and is *extracted*, not rewritten. This is a breaking change (new API surface, new repo).

Required reading: `docs/adr/0099-two-plane-architecture-v2.md`, `docs/architecture.md`, `docs/ai-dlc-glossary.md`,
`docs/security.md`, `docs/patterns.md`, and the inherited ADRs in `docs/adr/`.

---

## 2. Non-negotiable rules

1. **Interface first.** Define or extend a port (interface) *before* writing an implementation. In Go, the port is an
   interface in `controlplane/internal/…`; in TypeScript, a type in `dataplane/src/**/port.ts`. The boundary contract
   lives in `contracts/`.
2. **Interface Segregation Principle.** Ports stay small and role-specific. Never widen an interface because one
   implementation needs a method — add a new interface.
3. **Ports & adapters.** Core logic depends on ports, never on concrete adapters. Wiring happens **only** in a
   composition root (`controlplane/cmd/`, `dataplane/src/index.ts`).
4. **Extend through registries, not edits.** New source types, gate evaluators, checks, skill handlers, context
   providers, executors, and kinds are added by *registering* an implementation. No `switch (type)` blocks in core.
5. **Resource model everywhere.** Every persisted object is a KRM-style resource (`apiVersion/kind/metadata/spec/status`).
   Humans and sync write `spec`; **only controllers write `status`** (through the status subresource). Optimistic
   concurrency uses `resourceVersion`; ownership uses `ownerReferences`.
6. **Controllers reconcile.** Level-triggered, idempotent, keyed by deterministic names. Never wait for a human inside a
   process — use durable suspension (`Clarification` / `Approval`). Cross-process coordination uses Kubernetes `Lease`.
7. **Outbound effects go through the outbox** (`OutboxMessage` + a handler registry), never directly from a reconciler.
8. **Human in the loop.** AI proposes and humans approve. Never bypass a `human-approval` gate without an ADR or an
   `ApprovalPolicy` the gate references (ADR-0180): deterministic control-plane signals only, never an agent's say-so. Decide
   routes belong to the UI listener, never to the runtime-facing one (SEC-15/16).
9. **Auth-ready.** Auth is not implemented yet, but every API entry point must be easy to wrap with a `Principal`, and
   every resource carries `metadata.namespace`. Never add a query that cannot be scoped.
10. **Keep definitions valid.** Installation-specific definitions live in the private **manifests repository**
    (`ron96g/software-factory-manifests`, ADR-0195); run its `tools/validate.py`, `tools/definitions.py --check`,
    `tools/docs/gen.py --check` and definition tests after changing one there. Broken refs are build failures. The
    generic public examples in `examples/quickstart/` are the only definitions allowed here (ADR-0215): they must apply
    with strict validation and compile, contain no personal configuration, and are never runtime file input. This
    repository never reads the private one (no CI checkout, no test): its engine tests use the fixture in
    `controlplane/test/acceptance/testdata/definitions/`. Refresh the guide index with `python tools/docs/gen.py`
    (`--check` fails when stale).
11. **Vocabulary.** Use the terms in `docs/ai-dlc-glossary.md`. Add new terms there.
12. **Comments** are sparse and explain *why*, not *what*.
13. **MVP first.** Build only what the current item in §4 requires. Add a seam (an interface or optional field) at
    most, and note it.
14. **Everything an agent does is recorded.** Every model call, tool call, and delegation is recorded, with the
    factory's **observed** record (proxy, tool surface) kept separate from the runtime's **reported** events.
15. **All diagrams are Mermaid** (fenced `mermaid` blocks). No ASCII or box-drawing art; directory trees and inline
    `a → b → c` sequences are not diagrams.
16. **Secrets are referenced, never stored.** Only `secretRef: { name, key }` (a Secret key selector, read from the referencing resource's namespace) appears in resources (ADR-0132). Values come from a
    secret resolver, are redacted everywhere, and never enter a prompt or a runtime.
17. **Providers via tiers.** Agents declare `model.tier`, never a vendor or model name; the mapping lives on the
    `ModelProvider`. Model access goes through the factory's proxy with a run-scoped token.
18. **No free-form execution on the host.** Shell, file writes, and code execution run only inside an enforced sandbox
    primitive (ADR-0019, ADR-0080). There is no unsandboxed runtime. The factory never executes workload code and never
    reads workload-controlled configuration (git config, hooks, filters, package scripts).
19. **The data plane has no authority.** It never writes `status`, never holds a long-lived secret, and never makes a
    gate, approval, or publication decision. It produces data (events, a `finish` payload, an exported commit) that the
    control plane consumes as untrusted input.
20. **Refactoring is in scope — and expected.** This is a new repository for a changed feature set and architecture, so
    do not preserve v1's hacks. When you touch code that is clearly hacky — a hand-rolled reimplementation of a platform
    primitive, a workaround kept "just in case", duplicated logic, a leaky abstraction — **refactor it as part of the
    change** and say so in the summary. Carry forward only behaviour you can justify; prefer the platform primitive
    (CRD/watch/status/Lease/ownerReferences) over a bespoke one. Code extracted from the reference implementation is a
    starting point to be reshaped, not a contract to be preserved.
21. **Proof-based verification (ADR-0100).** Every feature is specified by numbered acceptance criteria **before** it is
    implemented, and each criterion has at least one **acceptance test** that exercises the public surface and is named
    after the criterion (`AC-<item>-<n>`). The criteria live in `acceptance/criteria.yaml`; a criterion is `verified`
    only when its test exists and passes. The agent must **prove** the feature works as designed: run the acceptance
    tests and attach the evidence (command + result + the criterion mapping) to its summary. Unit tests are necessary
    but not sufficient. A feature without acceptance criteria and a passing acceptance test is **not done**.
22. **Everything is a Resource, and the factory runs in a cluster.** Every kind is a Kubernetes custom resource in group
    `factory.ai-dlc.io` — **including the definitions** (`Agent`, `Skill`, `Workflow`, `ArtifactType`, `Repository`,
    `Source`, `ModelProvider`, `SandboxProfile`, `ToolServer`, `KnowledgeSource`, …). The control plane runs **inside a
    cluster** and resolves every definition from the API server (CRs): it must **never read configuration or
    definitions from the filesystem at runtime**, and a **file-backed loader is not an acceptable seam for a kind**. The
    definitions are authored in Git and **applied as CRs**; the repository's YAML/Markdown is the source of truth to
    apply, never a runtime input. If a design seems to need a file read, **stop and ask**.
23. **v1 is a reference, not a contract — and do not assume.** Extract and reshape v1; never assume its shape, its
    file/store coupling, or a design choice must be copied. When the correct approach is ambiguous (where a definition
    comes from, how a component should be implemented, whether a read is even the right pattern), **ask the user before
    assuming** — a wrong assumption is more expensive than a question.
24. **Forge neutrality (ADR-0163).** The factory connects to repositories and items on **GitHub and GitLab** (and
    self-hosted variants) through one vendor-neutral vocabulary (change request, review, discussion, CI state at a
    revision). Anything that talks to a forge is a neutral port with a per-forge implementation **registered by source
    type or repository host type** — never a GitHub assumption in core code, workflows, agents, skills or schemas.
    Existing "PR" names stay and mean a change request on any forge. Applies to new work; retrofitting is planned (F1).

---

## 3. Repository layout

```
AGENTS.md            this file (binding)
docs/adr/            Architecture Decision Records (inherited 0001–0098 + v2 0099+)
docs/guide/          user guide (llms.txt / llms-full.txt generated by tools/docs/gen.py)
controlplane/        Go module (kubebuilder): api/v1alpha1/, internal/controller/, internal/runtime/, cmd/, config/
dataplane/           TypeScript: src/session/, src/runner/, src/proxy/, src/tools/
ui/                  Next.js: the read-only dashboard (items, item detail, transcript viewer)
contracts/           the boundary contract both planes implement
acceptance/          acceptance criteria registry (proof-based verification)
examples/            generic quickstart definitions and example runtime objects
tools/               docs generator (guide index), acceptance.py, refresh_fixture.py
```

Installation-specific **definitions** (`Agent`, `Skill`, `Workflow`, `ArtifactType`, `ModelProvider`, `SandboxProfile`,
`ApprovalPolicy`, `Repository`, `Source`, and the not-yet-applied `ToolServer`/`KnowledgeSource`) live in the separate
private **manifests repository** `ron96g/software-factory-manifests` (ADR-0195). The generic, non-personal quickstart
configuration is the exception: it lives in `examples/quickstart/` and is validated against the CRDs and workflow
compiler here (ADR-0215). All definitions are applied as CRs and resolved from the **API server** — never read from
files at runtime (rule 22). This repository's tests never read the private manifests repository; the engine's
acceptance tests use the pinned fixture `controlplane/test/acceptance/testdata/definitions/`.

**Known corrections (rule 22/23).** `Repository` (M3) and `Source` (M5) are now **definition CRDs** resolved from the
API server (C1, ADR-0115); the file-backed resolvers are gone — do not reintroduce a file-backed loader for a kind. The
remaining definition kinds (`ModelProvider`, `SandboxProfile`, `ToolServer`, `KnowledgeSource`) are still **C2**; until
then they are not wired into a runtime read.

**Local cluster.** The running factory (console at `http://localhost:7890`) is the kind cluster `factory`. Always pass
`--context kind-factory` to `kubectl` (and `kind-factory` to any tool that takes a context); never use the default
context, which points elsewhere.

---

## 4. Plan: MVP first, then increments

Build only what the current item needs. Mark an item ✅ only when its exit criteria hold **and** every one of its
acceptance criteria is `verified` in `acceptance/criteria.yaml` (rule 21, ADR-0100).

### MVP (v2.0): a walking skeleton across the boundary

Goal: prove the two-plane boundary end to end with the thinnest vertical slice — one agent, one skill, one repository.

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M1 | Walking skeleton | `AgentRun` + minimal `WorkItem` CRDs; `AgentRun` reconciler (create session → start run → poll → ingest export → write status); a data-plane runner on the `bwrap` backend (minimal tool loop; OpenCode extraction follows); model proxy + 2 tools + `finish`; run-scoped tokens; observed/reported transcripts; export ingest into a bare mirror | `kubectl apply` an `AgentRun` completes end to end; no provider key in the sandbox; observed vs reported separated; a control-plane restart reattaches; contract tests pass with fakes on both sides | ✅ |
| M2 | Workflow + gates | `Workflow` CRD + compiler; `automated`, `decision` and `human-approval` gates; `Clarification`/`Approval` CRs + controllers; the `WorkItem` engine (walks stages, creates `AgentRun`s, suspends at gates, routes by outcome) | An item flows New → gate → resume; a decision gate routes by outcome | ✅ |
| M3 | Workspace lifecycle + code tools | `Workspace` CR; session materializes the pinned code state; read-only code tools | All agents of an item see the same pinned code state | ✅ |
| M4 | Checks + verification | `CheckRun` CR + isolated execution from the exported commit; evidence | A check runs and produces evidence the gate shows | ✅ |
| M5 | Outbox + sources | `OutboxMessage` + handlers; GitHub `ItemFetcher` | Labelled issues appear as `WorkItem`s; a comment is delivered exactly once | ✅ |
| M6 | UI | Next.js dashboard, item detail, transcript viewer | The MVP goal is demonstrable end to end | ✅ |

### Increment 1 (v2.1): a real dashboard

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M7 | Dashboard | app shell + navigation; items list (search, phase badges, evidence); item detail with a panel per child kind; transcript viewer with a run selector; auto-refresh; Tailwind styling (ADR-0106) | The read-only console renders an item's stage, evidence, children and transcript legibly, and stays read-only | ✅ |
| M8 | In-site AI assistant | assistant-ui floating chat (open/close/resize); WebMCP in-page tools (official W3C libs) exposed to the chat as frontend tools; the chat loop in a Next route through the model proxy; durable agent-to-agent asks (ADR-0107) | The assistant answers in a floating chat, drives the site through its WebMCP tools, and asks a work item's agents a question | ✅ |
| M9 | v1-style console | Mantine v9 + Tabler icons (supersedes the Tailwind styling); `AppShell` with a side navbar and header status upper-right; cookie-persisted light/dark; the item detail shows the workflow steps with their status; the UI API exposes the item's ordered stages (ADR-0108) | The console matches v1 (Mantine, side navbar, header status, dark/light) and an item shows its workflow steps and status | ✅ |
| M10 | Browser acceptance tests | the console's criteria are proven by a Playwright suite in a real browser against a stub UI API (hermetic); the browser stays behind the server-side read seam; the defects it found (a client-side CORS fetch, duplicate WebMCP registration) are fixed (ADR-0109) | The console's UI criteria pass in a real browser with no console errors | ✅ |
| M11 | The assistant works | the model proxy streams the upstream response (SSE) so the chat answers; the assistant panel is resizable in both dimensions and never overlaps the header; the thread survives a page reload (ADR-0110) | The assistant answers, the panel is bigger and resizable, and the conversation survives a refresh | ✅ |
| M12 | Assistant persists across navigation | internal navigation is client-side (`next/link`) so the shell and assistant persist; the panel's open state and size are persisted client-side (ADR-0111) | Clicking a work item keeps the chat open, and the panel is restored after a hard reload | ✅ |
| M13 | Phase-centric item view | extract v1's read-only presentation (MarkdownView, badges/time, the pure stage-state derivation) and reshape the item view to a **phase-centric** one: a clickable top row of the workflow's phases, selecting a phase switches the view (including a completed one), and each phase shows **one main artifact** (its primary run result or check evidence) as Markdown — clean, not crowded; the read-only UI API exposes the phases (ADR-0112) | The item view shows the phases, lets you switch to any phase (including completed ones), and shows each phase's single main artifact | ✅ |
| M14 | Artifacts and planning | a runtime `Artifact` kind (a phase's immutable output) that **references** an `ArtifactType` **definition CRD**; the agent publishes outputs through a **`publish_artifact` tool** whose JSON Schema validation returns a structured repair error (a non-conforming or unauthorized artifact is never recorded); the UI API exposes artifacts so each phase shows its **real** main artifact; a planner stage produces a schema-valid plan and a human-approval gate approves it (ADR-0113) | A planner run produces a schema-valid plan artifact, the item pauses at the plan gate, and each phase shows its real typed artifact | ✅ |
| M15 | Units | a schema-typed `units-of-work` manifest artifact (validated: unique ids, acyclic deps, obligations, criterion coverage); the engine implements **one Unit at a time** (`AgentRun.spec.unit`, the next Unit whose deps are ready); each attempt publishes a schema-typed `unit-result` and a readiness check gates the Unit; the item leaves the stage only when every Unit is ready (ADR-0114) | The engine implements the plan's Units one at a time, each proven by its result and a readiness check, and advances only when all are ready | ✅ |

### Corrections (rule 22 — every kind is a CRD)

| # | Item | Scope | Status |
|---|---|---|---|
| C1 | Definition CRDs | migrate `Repository` (M3) and `Source` (M5) from file-backed resolvers to **definition CRDs** with Kubernetes-backed resolvers (rule 22), removing the file resolvers; the spec is **fully typed** (no spec-level `x-kubernetes-preserve-unknown-fields`; scoped open fields only on the per-vendor sub-objects `connection`/`sync.filter`/`writeBack.issues.fields`/`observability`); the `Resolver` ports are unchanged, the poller's listing capability is now the `Catalog` interface (`Names(ctx) ([]string, error)`); `--repositories-root`/`--sources-root` removed; `ArtifactType` was fixed in M14 | ✅ |
| C2 | Model providers and sandbox profiles | migrate `ModelProvider` and `SandboxProfile` to **fully-typed definition CRDs** with Kubernetes-backed resolvers (rule 22), and give each its consumer: the model proxy resolves a tier/agent to a concrete model through the `ModelProvider` (rule 17, dropping `--chat-model`), and the session resolves the repository's `sandboxRef` from the `SandboxProfile` CR and carries the resolved profile in the run job (ADR-0116). `SandboxProfile` is the sandbox definition — there is **no** `Sandbox` runtime kind for now. Process/deployment flags (bind addresses, TLS, `--leader-elect`, `--namespace`, `--github-api`, the data-plane backend paths/`--runner`/`--node`) stay flags/Helm values | ✅ |
| C3 | Tool servers and knowledge sources | migrate `ToolServer` and `KnowledgeSource` to **fully-typed definition CRDs** with Kubernetes-backed resolvers **when they gain a consumer** (MCP tool servers / external knowledge are later increments); a CRD with no reader is more than the seam rule 13 allows, so they are deferred (ADR-0116 §5); `ToolServer` gains its first consumer in **O1** (Grafana MCP, ADR-0171) and is built there; `KnowledgeSource` stays deferred | ☐ |
| C4 | The tool surface speaks MCP | serve the scoped tool surface (interface 3) as **MCP** (the official standard) instead of a bespoke HTTP shape; the factory's own tools are a `ToolServer` the factory **presents automatically** to every run (so an agent's tools all come from `toolServerRefs`); keep only the **authoritative** tools (`publish_artifact`, ask-a-human, publish, finish) and **drop the read-only code tools** in favour of OpenCode's **native** `read`/`grep`/`glob`; the factory never sets `codemode: false`, so OpenCode's Code Mode stays in effect where available; a **stdio MCP shim** over the unix socket reaches the factory (no-network sandbox). Authority unchanged (ADR-0119) | ✅ |

### Make it real (the factory reaches a provider and clones a remote)

| # | Item | Scope | Status |
|---|---|---|---|
| C5 | Real provider upstream and remote clone | the model proxy forwards to the **real provider** through an `HTTPUpstream` (the resolved provider's `baseUrl`/`secretRef`, the key resolved at the point of use, SSE pass-through; the fake stays for tests), and the workspace preparer **clones `git.url`** when there is no local path (pinning `workspace.baseRef`; authenticating a private remote with `git.secretRef`; a local path still wins). No provider key or git token is stored, logged or embedded in the workspace (ADR-0120); a provider error ends the run with the provider's message (a transient blip is retried in the pod, bounded) — never a silent wait or a step-budget burn (ADR-0125, ADR-0201) | ✅ |
| C6 | The run gets a writable checkout and exports its diff | a run gets a **writable, self-contained git checkout** of its pinned repository at the pinned commit (the read-only mount is replaced), the agent works in it, and the run's **export is that checkout's diff** (a git bundle the control plane ingests as `status.candidateCommit`); a run that changes no code exports nothing, and no factory delivery file is ever committed (ADR-0122). A **later run starts from the item's candidate commit**, not the pinned base, so a review/verify/re-implement run sees the code an earlier run produced and the loop converges (ADR-0127) | ✅ |
| C7 | The `github-pr` source connector | a `github-pr` fetcher (`source.GitHubPullRequests`, registered beside `github`) reads a repository's open pull requests, matches the source's labels client-side and pins each at its head sha (`source.Item.Revision` → `WorkItem.spec.revision` on create; a re-sync never moves a pinned revision); it shares the `github` connector's HTTP/auth helpers and registers comment and review write-back for the type (ADR-0094, ADR-0129 §3) | ✅ |
| C8 | Secrets are Kubernetes Secret key selectors | every `secretRef` (`Source.connection`, `Repository.git`, `ModelProvider`) is a typed `SecretKeySelector { name, key }` (both required, no namespace field — read from the referencing resource's namespace); the three `SecretResolver` ports take a typed `secret.Ref`; the primary adapter reads a Kubernetes Secret through the uncached API reader (`get` on `secrets` only), falling back **only on NotFound** to `FACTORY_SECRET_<NAME>_<KEY>` from the environment or an optional `--env-file` (`.env`, never overriding the real environment); the connector registry is built by a testable function proven to cover every authored Source type (ADR-0132, supersedes ADR-0015) | ✅ |
| C9 | Review findings land inline | `pr-review-report` v4: `findings[].path` is a repository-relative file path (no whitespace, leading `/`, `..` or `:line`/`#L` suffix; the location goes in `line`/`startLine`/`side`), optional for a general finding; the reviewer skills/agent say so; the `github-pr` connector reads the pull request's files and inlines only findings on commentable lines of one hunk (pure `source.ParsePatch`), moves the rest to the body under "Findings outside the diff", and falls back to a body-only review on a 422 (ADR-0136) | ✅ |
| C10 | Durable transcripts | the transcript record survives a manager restart (rule 14): ISP ports `transcript.Writer`/`Reader` (+`Store`), adapters chosen from a registry (`memory`, `sqlite` default; `postgres` a seam), sqlite on a volume (pure-Go, WAL, append-only, keyed by namespace/run/source/seq, migrations in code, bounded entries); `--transcript-store`/`--transcript-db`, a `factory-data` PVC (ADR-0145) | ✅ |
| C11 | Unit obligations are valid at planning, and some are verified by a human | `publish_artifact` validates `units-of-work` and `validation-plan` against the item's declared readiness checks with the engine's own validator (`units.BuildAllowlist` + `ParseUnitManifest`, registered per type) and returns the declared checks per repository; a planning run receives a `readiness-checks` input; an obligation has `checks` **or** `manual: {reviewFocus, review}` (cross-referenced with the validation plan's `manualReview`); manual obligations are verified at code review and in the PR — the per-Unit review was removed by C15 (ADR-0147, ADR-0153) | ✅ |
| C12 | Answered decisions stay decided | a **decision ledger** (`internal/decisions`, newest answer per id from the item's answered decision Clarifications) serves the engine, publish and the UI API (`decisionLedger`); implementation-plan v2 records decided decisions under `resolved` (verbatim + `appliedIn`) and keeps only open ones in `decisions`; a planning run gets a `decision-ledger` input; publish refuses a re-opened, paraphrased, invented or dropped decision; the engine asks only undecided ids (by id — supersedes ADR-0139's matching); an open sheet with decided decisions needs only the open ones; DecisionsView shows **Decided** above **Open** (ADR-0149) | ✅ |
| C13 | The validation plan has a schema | one canonical `validation-plan` shape (the skill's) as a versioned draft-2020-12 JSON Schema on the ArtifactType: `criteria[{id, description, checks, manualReviews?}]` (a check or a manual review), `checks`/`preflight` strings, optional `units`, `manualReview[{id, focus, criteria}]`; `manual.review` required; publish refuses a drift with the fields named and checks the references (criterion and obligation → manualReview id, review → criteria); the validator's drift tolerance is removed (the UI stays tolerant) (ADR-0150) | ✅ |
| C14 | Readiness checks can build | the check's throwaway checkout is bound **writable** (the mirror/commit is never mounted; ADR-0080 §6's intent holds), HOME/TMPDIR in tmpfs; typed `SandboxProfile.spec.caches [{name, env}]` mounted writable from `--cache-root/<profile>/<name>` and shared per profile (go-build: GOMODCACHE/GOCACHE/GOPATH, node-build: NPM_CONFIG_CACHE); network per the profile (`none` unshared; allowlist/open with `acceptWeakerIsolation` shares the host network — not enforced locally); one `backend.Apply` mapping for checks and agent runs (runs get no network); the evidence starts with the effective sandbox settings (ADR-0151) | ✅ |
| C15 | No human stop per Unit; manual obligations go to code review and the PR | a Unit is ready when its checks pass — the per-Unit review Approval, `awaiting-review` and the Action required unit review are removed (`Approval.spec.unit` deprecated; such Approvals are superseded, never decided); the factory-plan code review produces `code-review-report` v2 with `obligations[]` (met/not-met/cannot-tell + evidence), receives a `review-obligations` input and must assess every manual obligation at publish; the draft PR body has a **Reviewer checklist** (focus, criteria, AI verdict, human decisions); a run's change is summarised with `git diff --numstat` (no content) as `status.change` and shown on the Unit row and stage card (ADR-0153) | ✅ |
| C16 | Sandbox profiles provide their declared tools | a per-profile toolchain cache (`--cache-root/<profile>/tools`) mounted read-only at `/factory-tools` with `/factory-tools/bin` first on PATH in checks and runs (`backend.Apply`); tools provisioned on demand through an installer registry (`goInstall`, `command`) **inside a sandbox of the profile** (writable cache only then), idempotent by `provides` + a declaration hash, serialized per profile; failures listed in the evidence header and named in a failed CheckRun's message; validate.py checks tool declarations (ADR-0154) | ✅ |
| C17 | Readiness checks run only on the modules a change affects (auto-discovered) | a `scope` port resolves `{full, changed, none}` (`affected` removed by C34) from the changed paths and the policy, failing closed (shared/unowned/error → full; non-build only → none); modules are auto-discovered from the base commit by a detector registry (`go-modules`: ≥2 go.mod; a module without a Makefile folds into its parent; no match → single module → full); typed `moduleScope {type, sharedPaths, nonBuildPaths, extraNonBuildPaths}` (`graph` deprecated), `checks.*.scopedCommand`, `verification.minScope`, `CheckRun.spec.scopeTier`; a `scoped` check gets FACTORY_SCOPE/MODULES/MODULE_PATHS, runs `scopedCommand` when narrowed, is passed-not-applicable when nothing it builds changed; every scoped check runs the changed modules, `verification.minScope: full` widens non-readiness checks (C34); `status.scope`, the evidence header and a console scope chip (ADR-0155) | ✅ |
| C18 | One generic loop: failed checks are retried with feedback | `loop.when` is one registered signal (`outcome: <x>`, `check: failed`; `publish`/`gate` seams), `goto` optional (absent = redo the block; on a Unit stage only the failed Unit); one attempt counter (stage visits / Unit attempts `-a<n>`, superseded ignored, restart resets); a failed readiness check records a `check-failures` artifact (extractor registry, Go first; full log from the transcript store, bounded) delivered to the re-attempt, which starts from the failed attempt's commit; exhaustion of **any** loop → `Blocked` (replacing Failed) naming block, signal and last failure; `CheckRun.status.failureClass` — infrastructure (never ran / tool not provisioned) blocks without an attempt; attempt chip, Now strip attempt, stage loop badge, Action required for Blocked; `factory-plan` implement loops on `check: failed` (ADR-0156) | ✅ |
| C19 | The verifier evaluates delivered check evidence | a `check-evidence` ArtifactType (candidate commit; per check repository/check/scope/result/exit code/stage/CheckRun, extracted failures, bounded tail) built purely (`internal/evidence`) from the item's finished, live, newest-attempt CheckRuns of the candidate (`loop.NewestAttempts`, shared with the UI); a declarable input produced on demand by an input-producer registry when a run resolves its inputs (once per round, owned by the item; none → missing input, never fabricated); factory-plan `verify` declares it; verifier/verification never run builds (no `shell`), name uncovered criteria, leave manual obligations to code review (ADR-0157) | ✅ |
| C20 | Reviews see the pull request's discussion and CI | a `pr-context` ArtifactType (reviews, inline threads with resolved/outdated, conversation comments, CI check runs + commit statuses **at the pinned revision** with an aggregate state; bounded, `truncated`, redacted) produced on demand by an input producer once per round (none/failed fetch → missing input, never fabricated); a `PullRequestContextGetter` connector capability registered for `github-pr` (vendor-neutral `source.PRContext`); pending CI is recorded, never waited for; the `prReview` effect marks its posted body so later snapshots attribute it `factory`; `pr-review`'s research/review steps declare it and the skill avoids repeating raised points, names unaddressed open threads, states CI (pending ≠ passing) and tracks earlier factory findings; comments are untrusted data (ADR-0158) | ✅ |
| C21 | The verification report has a schema and reads as a document | `verification-report` becomes `format: json` with a versioned draft-2020-12 JSON Schema (`commit`, `repositories`, `outcome` (pass, partial, fail), `evidenceSummary`, `criteria[{id, description?, status, evidence, checks?, manualReviews?}]`, `gaps`), criterion `status` one of six (verified, failed, satisfied-by-inspection, awaiting-evidence, manual-review-pending, not-covered), refused at publish with the repair error; the verifier/skill state the shape; a registered console renderer (outcome badge, commit, criteria table with coloured statuses, gaps alert) and stage-card summary; legacy YAML reports still render raw; the criterion-id cross-check against the validation plan is a seam (ADR-0159) | ✅ |
| C22 | Every published Mermaid diagram parses | `publish_artifact` parses every ```` ```mermaid ```` block of **any** markdown artifact (contract or not) with Mermaid's own parser at the console's version, through a `diagram.Validator` port and a long-lived Node helper (`controlplane/mermaid-check`, pinned to `ui/package-lock.json`'s mermaid, a test asserts it); a refused block is a repair error with Mermaid's message, the diagram and the line, nothing recorded; ADR-0146's contract checks still apply; an unavailable or timed-out helper fails closed with an infrastructure error (never the heuristic); bounded input; skills/agents quote punctuated labels; the manager image is distroless/nodejs with the helper, `make run`/`run-bwrap` install it (ADR-0160) | ✅ |
| C23 | The result stays visible; a review on your own pull request still posts | once a live Approval approved a gate, the item page shows a **Result** card, unfolded, with the artifacts that gate covered (`GateSummary.reviews`, the final one first; no new field, no switch on workflow names), rendered by the M26 registry with inline feedback, and each publication's badge; a connector's refused write has a **readable first line** (the forge's error texts) and the raw response after it, the blocked message carries only that line and the stage to restart, the console derives the blocked state (`lib/blocked.ts`: open clarification / failed publication with a raw-details toggle / other) and mentions answers only when a Clarification is open; the GitHub connector posts an `APPROVE`/`REQUEST_CHANGES` review on the token user's own pull request as a **COMMENT** with the same findings and the verdict stated (pre-check `GET /user` vs the PR author, the 422 text as fallback), recording `factoryDowngrade` on the result, shown as "posted as a comment (own pull request)"; a restart from the publishing stage reuses the approved report (ADR-0165) | ✅ |
| C24 | The pull request has a real description | a schema-typed `pr-description` ArtifactType (`title`, `what`, `why`, `how`, `tests`, `risk`, `additionalContext?`; bounded; Mermaid in its fields parsed like Markdown, ADR-0160); `ship` runs `describe-change` (`release-manager` + `pull-request-description` skill) with `signal`, `spec`, `implementation-plan`, `domain-model`, a produced `change-summary` (pinned base → candidate, numstat, no content), `check-evidence`, `verification-report` and `feedback-plan`; the ship gate covers it (rejecting redoes ship); `pullRequest` (`artifactRef: pr-description`) renders What/Why/How/Tests/Risk/Additional context, then the reviewer checklist, decisions and the factory note (no artifact → the earlier body); a feedback round's publish rewrites the existing PR's title/body via a neutral `PullRequestUpdater` (GitHub `PATCH`), once per round, never a second PR (ADR-0166, amends ADR-0161) | ✅ |
| C25 | Allowed feedback bots | `Repository.spec.pullRequests.feedback.allowedBots` (typed set of forge logins, resolved into `repository.Repository.FeedbackBots`); the `pull-request-feedback` watcher counts a review/thread by a human always, by a bot only on an exact case-insensitive login match, by the factory never (`prfeedback.Counts`); absent = humans only; still one round at the human triage gate; P2's follow-up watcher unchanged (ADR-0173) | ✅ |
| C26 | One data root per cluster | a single `--data-root` (env `FACTORY_DATA_ROOT`) owns `mirrors/`, `workspaces/`, `sessions/`, `cache/`, `transcripts.db` and the services socket; the per-path flags stay as overrides, none defaults to `os.TempDir()`; in a cluster `/var/lib/factory` on `factory-data` (mirrors/workspaces/sessions now persist); locally `make run` defaults to `${XDG_STATE_HOME:-~/.local/state}/software-factory/<kube-context>`, never the checkout; roots created and checked writable at startup (fail fast, paths logged); `ingest.Locate` names the root and tells a missing root from an absent commit; `make migrate-data-root` copies old `.data/` state (ADR-0174) | ✅ |
| C27 | The signal follows the item's intent | when the item's rendered intent (title, description, context, source) differs from its newest live `signal`, the WorkItem controller creates a **new signal version** (the first stays `<item>-signal`, later ones `<item>-signal-<hash>` by content; the item generation recorded); artifacts stay immutable, older versions are history and never delivered; input resolution delivers the newest; a change restarts nothing — the console marks a stage whose runs read an older signal ("intent changed since this ran"); existing stale items heal on their next reconcile (ADR-0175, amends ADR-0121 §1) | ✅ |
| C28 | A run never finishes over an unrecorded output | `finish` is evaluated immediately (it never waits on the step's other tool calls — the wait was removed by ADR-0200); `finish` asks the factory which declared outputs are recorded and returns a missing one as a correction; a run that still ends without a declared output is an incomplete attempt — retried through the stage's loop (a Unit attempt) or `Blocked` with a readable message, never a silent wait; the tool surface records each factory tool's answer (`tool-result:<name>`: accepted/duplicate/violations/reason/error, bounded, redacted) in the observed transcript, shown in the run inspector (ADR-0176, amends ADR-0118 §2, ADR-0119) | ✅ |
| C29 | Recovery: classify, retry the smallest unit, never stall | `AgentRun.status.failureClass` beside the CheckRun's; a stop is `infrastructure` (retry the same attempt, `maxInfraRetries` default 2, no agent attempt used), `agent` (a new Unit/step attempt with an `attempt-failure` input), `work` (existing loops) or `human` (Blocked with class, reason and the resuming action — never Failed, never a silent wait); a Unit retry redoes only that Unit and its downstream Units in the dependency graph, a step retry only that step; a human **Retry** on a Unit row / failed step (`WorkItem.spec.retry {id, unit|step}`, handled once per id, UI-listener route); a per-reconcile **stall check** (nothing pending, nothing open, not terminal → classify and act; Warning event; Now strip); an item **recovery budget** (default 10) → Blocked with the history; the data plane runs from a **pinned copy** made at factory start, never the working tree (ADR-0178) | ✅ |
| C30 | The candidate only moves forward; a review loop redoes the Units it names | `recordRunExport` folds a run's export into `status.candidateCommit` only if the run started from the current candidate (its recorded start commit), so a stale export from an earlier round never resets it (monotonic within a round, tested); `code-review-report` (next version) gives each finding optional `units[]`, validated at publish against the `units-of-work` manifest; a loop into a Unit stage on another signal than the Unit's own failed check redoes the Units named by blocking findings and their downstream (all Units in order when none is named), each from the current candidate with the report as input; other Units keep their ready state, readiness judged per stage visit so a check-less Unit is redone when named (ADR-0179, amends ADR-0127 §1, ADR-0156) | ✅ |
| C31 | Re-review at latest fetches the head first | `restart.Rebaser` refreshes the item through a narrow refresh port (`Syncer.Refresh`: `ItemGetter`, else a source fetch that fails closed when the item is not listed) **before** re-pinning, then re-pins at the fresh `spec.upstream.revision` from the WorkItem the refresh wrote (its fresh resourceVersion) in the same optimistic-locked patch as the restart; order: 404 (deleted during fetch, never recreated) / no source 409 / publication in flight 409 (before any fetch) / fetch error refused with the connector's text, never falling back to the stored value (a deleted source or unlisted item is a 502 upstream failure; a write conflict is 409) / already latest 409 / conflict 409; Rivet and the console get it server-side (ADR-0186, amends ADR-0141 §3) | ✅ |
| C32 | Definitions live in their own repository | every installation-specific definition kind, the envelope schema, `validate.py`, `definitions.py`, the definition catalogs and the generated Agent/Skill CRs move to the private `ron96g/software-factory-manifests`; the factory keeps the CRDs, never reads that repository and tests the engine on a pinned fixture. ADR-0215 later allows only the generic public `examples/quickstart/` definitions, validated directly here | ✅ |
| C33 | The console shows a readable error, never Next's error page | the item detail, the resource browser, the items list and the board render a friendly not-found view for a missing resource (404) and the console's own error view (the upstream reason, a way to retry, a link back) for any other UI API failure, announced to assistive tech; the same-origin proxy keeps the upstream status and message so the console's write actions show the real reason; the error boundary tolerates a null/non-Error error (Next can pass either); acceptance criteria AC-C33-1..7 with node and Playwright tests | ✅ |
| C34 | Scoped checks run only on the changed modules | the `affected` tier, the dependents walk and the go-modules `replace` parsing are removed: every scoped check (readiness, verification, preparation) runs only the modules owning the changed paths, dependents are left to the pull request's CI; `verification.minScope: full` still widens non-readiness checks to full; `CheckRun.spec.scopeTier: affected` and `minScope: affected` stay valid (deprecated, no effect) (ADR-0206, amends ADR-0155) | ✅ |
| C35 | Mermaid diagrams in discussion replies are validated and repaired | when a discussion turn's reply ends, the manager parses its ```` ```mermaid ```` blocks with the same `diagram.Validator` as `publish_artifact` (ADR-0160, bounds included); a refused diagram gets **one** factory repair turn (`[factory]` message naming each diagram, Mermaid's message and line, asking for the corrected diagrams only) — never a loop; the corrected diagrams replace the broken blocks in the turn's `end` event and the recorded answer (the repair's text is never streamed); still broken, a failed repair or an unavailable parser → the reply is kept with a visible note ("Diagram could not be repaired/validated" + the reason), the chat never blocked; the original reply, the repair request and reply are reported, each parse observed (rule 14); authority unchanged; Rivet/Ask a seam (ADR-0208, amends ADR-0191, ADR-0160) | ✅ |
| C36 | Mermaid labels are never clipped in the console | the console lays a diagram out inside an offscreen `.sf-mermaid` in its display context (`mermaid.render` container) after `document.fonts.ready`, with an explicit `fontFamily`/`fontSize`; `.sf-mermaid` isolates labels from the prose styles (`overflow-wrap: anywhere` — the root cause — font, code, links, headings); `controlplane/mermaid-check` unchanged (ADR-0210) | ✅ |
| C37 | A moved pull request is re-reviewed automatically before the verdict | opt-in `Repository.spec.pullRequests.review {autoRebase, settleSeconds?}` (resolved into `repository.Repository`); an `AutoRebaseReconciler` re-pins a pinned source item whose `spec.upstream.revision` moved and restarts it from the first stage through the console's `Rebaser` (`RebaseTo`, one shared code path, refused while a publication is in flight) — only before the verdict (no publication delivered or in flight, no live approved Approval, not Done/Closed/Failed), after a settle window (default 2m as ADR-0164, from `upstream.updatedAt`, else `observedAt`, requeued; the Rebaser re-checks publications and approvals before the patch), once per head (`rebase-<sha>`); `RestartRequest.reason` becomes the item message and the event; a Normal `AutoRebase` event; the detail's `autoRebase` and the outdated banner announce it; it shares C31's fetch and a failed fetch warns and backs off (ADR-0211, amends ADR-0141 §3) | ✅ |
| C38 | The board lists the most recently updated items first | the WorkItem controller records `status.lastActivityAt` when phase, stage, round or message changes (bookkeeping and spec writes never count), exposed as the UI API item summary's `updatedAt` (else creation; existing items heal on their next change); each board column is ordered by it (else `createdAt`), ties by name, and the Done cap keeps the most recently updated; a toolbar **Sort** select (Recently updated / Newest) kept in `?sort=`; entries read "updated … ago" with the creation time in the tooltip; live updates re-sort (ADR-0212, amends ADR-0194 §2) | ✅ |
| C39 | A discussion survives a relaunch of its session | a relaunched warm session (idle timeout, control-plane restart, a lost host) **continues the current conversation** — only New chat (reset) starts a new one; the manager primes the new host on its next turn with the conversation's recorded history (user questions, shown answers, proposed findings and their decisions) as a typed `history` field of the serve-turns `turn` message, redacted, bounded (8 KiB per entry on a rune boundary, 48 KiB total as encoded incl. preamble, oldest dropped, counted), naming a commit change, cleared only after a successful turn; the host delivers it as untrusted data in a `[factory] resumed conversation` preamble, one JSON entry per line between `<factory-transcript>` delimiter lines (`<` escaped, tag variants removed); the record gets observed `resumed` markers (launch, replayed, omitted, commits), `session-start` per launch and `history-unavailable` when the record is unreadable, never a boundary, and the replay is not re-recorded; the console keeps the thread, shows a "Session resumed" note and a starting indicator; authority unchanged (ADR-0213, amends ADR-0191 §9) | ✅ |
| C40 | Ended pods of terminal runs and checks are reaped | the kubernetes backend's reaper also deletes a live but **terminal** AgentRun/CheckRun's pod with its token Secret and job ConfigMap (a per-kind `OwnerKind.Terminal` hook; terminal = status final, written only after the pod was consumed): succeeded pods after `--reap-succeeded-after` (10m), failed/unknown/stuck pods after `--reap-failed-after` (24h), from the pod's end else the owner's completion; a running pod or a non-terminal owner never; a gone pod's leftovers reaped; `--reap-interval` 2m, bounded per sweep, a count logged; orphan and discussion paths unchanged (ADR-0214) | ✅ |

### Increment 2 (v2.2): the real planning workflow

Goal: `factory-plan` runs end to end (ADR-0117).

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M16 | Agents and skills are definitions; context loads just in time | `Agent` and `Skill` become **fully-typed definition CRDs** (frontmatter → spec; body → `Agent.spec.prompt` / `Skill.spec.instructions`) resolved from the API server, then **materialized as OpenCode config** (`.opencode/agents`, `.opencode/skills`) so OpenCode loads them natively (ADR-0118): the agent's system prompt is the `Agent` body, the model resolves through the `ModelProvider` proxy, the factory sets permissions/tools; **skills use progressive disclosure** (only id+name+description advertised; the body loads via the `skill` tool) and the stage's **inputs are delivered as files + a short index** (never inlined); the OpenCode host is extracted, `AGENTS.md` loads natively (incl. nested, as the agent explores). The **bwrap sandbox integration** is done: the backend launches `dataplane/runner.ts` (the real host) inside the sandbox, which materializes the delivered agent/skills/inputs, reaches the model proxy through a loopback shim and the factory's tools through the stdio MCP shim, and records the result — proven by `TestAC_M16_6_RealOpenCodeHostInBwrap` (agent body = system prompt, skill loads just in time, input read on demand, schema-valid artifact published over MCP, observed + reported transcript). **Subagent isolation is done**: an exploratory step runs as an OpenCode `mode: subagent` child session (a primary launches it, only its report returns, the parent's transcript records the delegation) — `Agent.spec.mode`, the run job's `subagents[]`, and `TestAC_M16_7_SubagentIsolationInBwrap` (ADR-0118 §6). | An agent stage runs the agent's authored prompt, loads its skills and inputs **on demand** (a small prompt, no prefilled context), and produces its declared, schema-validated outputs | ✅ |
| M17 | Multi-step stages and loops | `stages[].steps[]` (`name, agentRef, skillRefs, model.tier, inputs, outputs, outcomes`) — the engine runs one `AgentRun` per step, in order; `stages[].loop { when, goto, maxAttempts }` bounded; a single-agent stage keeps working (ADR-0117 §3/§4) | A stage with multiple ordered steps runs, and a review outcome loops the item back to an earlier stage, bounded | ✅ |
| M18 | The real planning workflow | the remaining gate types (`verification-plan-review`, `verified-checks`, `unit-progress`, `verification-candidate-review`) as **registered evaluators**; gate `criteria` and **role-based** approvers; `publish` (a draft PR from the exported commit, via the outbox); **re-author `factory-plan.yaml`** to the v2 schema (ADR-0117 §5/§6) | `factory-plan` applies as a v2 `Workflow` CR and an item flows through it end to end | ✅ |
| M19 | The intent artifact and artifact-mediated stages | every work item has a **`signal` artifact** created from its intent (title, description, context, source) — the entry artifact — and the workflow's stages declare `inputs` so the stages **communicate only through artifacts** (the task stays a minimal stage instruction); a declared input the item has not produced is recorded, never silently assumed (ADR-0121) | An item's `signal` exists and the plan/design/implement stages read the upstream artifacts and produce real outputs | ✅ |

### Increment 3 (v2.3): the console

Goal: the item detail reaches v1's core, a human can steer an agent inline, and the console reads well.

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M20 | The console (item-detail core, inline feedback, polish) | the item detail is a **capability-gated panel layout** (a panel registry: planning, verification, checks, unit progress, item metrics) beside the phase row (ADR-0112 §3); a **stage drawer** (a stage's runs, inputs/outputs, gate, check evidence) and a **run inspector** (the run's agent/stage/step/phase/outcome, observed-vs-reported transcript, artifacts); the read-only UI API exposes the **Units ledger**, **metrics**, the per-check stage and the item's **feedback**; the **`Feedback`** resource (ADR-0123) with **inline feedback** — the human selects a passage, submits a note through the console's **one write route** (a POST on the UI listener only), and the engine delivers the item's **submitted** feedback to the next run of the producing stage/step as an **input file**; and a **polish** pass (Mantine surfaces, colour-coded badges, empty states, light/dark) | The item detail renders the core panels, a stage drawer and a run inspector; a submitted note reaches the next run; the console reads well in both schemes | ✅ |

### Increment 4 (v2.4): the remaining workflows

Goal: every v1 workflow has a v2 counterpart that runs (ADR-0129).

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M21 | The remaining workflows | port `story-refinement`, `pr-review`, `servicedesk` and `factory-retrospective` to the v2 `Workflow` schema; a stage's `publish` becomes a **list of registered effects** (`pullRequest`, `issue`, `prReview`, `reply`); register the last two gate types (`ticket-publication`, `retrospective-review`); `WorkItem.spec.revision` pins the revision a `pr-review` item reviews; the policy seams (`trigger`/`humanInput`/`sets`/`routes.*.block`) stay deferred (ADR-0129) | each workflow applies as a v2 `Workflow` CR and an item flows through it end to end | ✅ |

### Increment 5 (v2.5): the console, continued

Goal: the console matches v1's coverage (every kind browsable, an item creatable) and reads in a high-contrast neon
theme (ADR-0130).

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M22 | The console, continued | a **stable order** for every list the UI API returns (work items newest-first, an item's children chronological, ties by name); a **read-only resource browser** (a browsable-kind registry + `GET /api/v1/resources[/{plural}[/{name}]]`, GET-only, `managedFields` stripped, no secret) and a **navbar entry per CRD** with a live count badge, list and detail (YAML + an Agent/Skill's body); a **New item button** with `GET /api/v1/new-item-options` and `POST /api/v1/workitems` (spec-only, `sourceRef: manual`, validated, UI-listener-only); a **high-contrast neon theme**, **dark by default**, with a readable light variant (ADR-0130) | The items list is stable across refreshes; the navbar lists every kind with counts and each kind's list/detail renders; a human creates an item from the console; the console is legible in a neon theme in both schemes | ✅ |

### Increment 6 (v2.6): the console's Sync button

Goal: an operator can import a source's items on demand from the console (ADR-0131).

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M23 | The console's Sync button | a **sync route** on the UI listener (`POST /api/v1/sources/{name}/sync`) behind a narrow `SyncTrigger` port the handler depends on (ISP; `*source.Syncer` satisfies it), wired in the composition root: nil port → 503, unknown source / no fetcher → 4xx with the message, success → `{created, updated}`, non-POST → 405, **UI listener only** (SEC-15/16) — the console's **third write route**, the same class as New item (it creates new WorkItems, never decides/moves one, rule 8); the items page gains v1's **Sync menu** (the syncable sources from the resource browser, excluding `manual`/`internal`) that POSTs through the same-origin write seam and shows a Mantine notification `"{name}: {created} new, {updated} updated"`, with the proxy's POST allow-list extended by exactly that path (ADR-0131) | The console's Sync menu lists the syncable sources and clicking one triggers a sync and reports its result; a repeated sync is idempotent | ✅ |

### Increment 7 (v2.7): the console, usable

Goal: an operator can restart an item, see a phase's stages and steps, and watch it move live (ADR-0133).

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M24 | The console, usable | **Restart** ported from v1: `WorkItem.spec.restart { id, stage? }` handled exactly once per id (`status.restartHandled`), re-entering the stage (default: first) with a fresh round, labelling the restarted and later stages' runs/artifacts/checks and open approvals/clarifications `restart-superseded` (history kept; engine, gates, loop bound and Unit ledger ignore them), reviving a `Failed` item, an unknown stage → Warning event; the console's **fourth write route** `POST /api/v1/workitems/{name}/restart` behind a narrow `Restarter` port (UI listener only, spec-only, 404/400/405), with a Restart button (stage selector + confirm); a **phase → stages** view (the UI API's `stages[]`: state, gate, steps; a step opens the run inspector, a stage the stage drawer); **live updates** over SSE (`GET /api/v1/events`, an `EventStream` port fed by the manager's informer cache, proxied by the Next seam) replacing the interval refresh; **collapsible cards** with per-item fold state in `localStorage`; **failures visible** (the item's message names the failed child; the detail's `failures[]` rendered as alerts at the top, on the stage card and in the run inspector); the **data-plane backend** (`GET /api/v1/status`, a header badge — `fake` as a warning — and on the run inspector) (ADR-0133) | An item restarts from a chosen stage, its phases show their stages and steps, the console updates on a change without polling, its cards fold and remember it, a failure and its reason are impossible to miss, and the data-plane backend is always shown | ✅ |

### Increment 8 (v2.8): the human acts in the console

Goal: a human reviews and decides a gate, or answers an agent's questions, in the console (ADR-0135).

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M25 | The human acts in the console | an **Action required** panel on the item detail for an open Approval (gate, criteria checklist, approver roles, the artifacts the gate covers inline, where approve/reject send the item — `GateSummary.onApprove/onReject/reviews`) or an open Clarification (questions + answer form), an items-list badge and a header count of items that need a human; **decide routes on the UI listener only** — `POST /api/v1/approvals/{name}/decision` and `POST /api/v1/clarifications/{name}/answers` behind narrow `Decider`/`Answerer` ports, spec-only (the human-written fields), 404/400/405/409/503, a confirm dialog, the proxy allow-list extended by exactly these paths; a reject reason reaches every run that redoes the work as a `gate-decision` input; a `Principal` seam records `console (unauthenticated)` — role-based approvers are shown, not enforced, until auth (supersedes ADR-0105's "never decides", ADR-0135) | A human sees what a gate covers and approves or rejects it (with a reason that reaches the agents), or answers a clarification, from the console, and the item moves | ✅ |
| M26 | Readable artifacts | a UI **renderer registry** keyed by ArtifactType name (rule 4) with a dedicated `pr-review-report` view (verdict badge, reasoning, findings by file with severity/location/suggestion, general findings apart) and a **schema-driven generic renderer** for every other JSON artifact (labels/order/enums from the type's JSON Schema; tables, cards, Markdown), a collapsed **Raw JSON** toggle, used wherever an artifact is shown (action panel, phase, stage drawer, run inspector) with inline feedback still working; the item detail exposes `artifactTypes` (format, description, schema) read-only (ADR-0137) | A review report and any JSON artifact read as a document, never raw JSON by default | ✅ |
| M27 | Restart from a step | `WorkItem.spec.restart.step` (requires `stage`, CEL rule; the route validates it against the compiled workflow, 400 otherwise): the stage re-enters with a fresh round at that step (`status.startStep`) — its earlier steps keep their live runs/artifacts and are not re-run, the chosen and later steps and every later stage are superseded as in M24, the re-run step reads the kept artifacts; the first step or a ≤1-step stage is a stage restart, an unknown step a Warning; a step selector in the Restart dialog and **Restart from here** on step rows and in the run inspector (ADR-0138) | A late step of a multi-step stage is redone without re-running the earlier ones | ✅ |
| M28 | Planning decisions and a readable plan | a stage output with a **decision sheet** (`decisions[]`) and unresolved **required** decisions suspends the item with one decisions **Clarification** per visit (typed `spec.decisions`, annotated with the artifact) before the gate; the M25 answers route takes `{answers: [{decisionId, choice, note}]}` (validated: known, once, an option or `other`+note, required answered) behind a `DecisionAnswerer` port; answering re-runs the stage once with a `plan-decisions` input and never approves; unchanged decisions keep their answers; a **DecisionSheet** in the console; obligation ids unique **within a Unit** (a criterion may span Units); stage cards show a **per-type summary** (registry) with details folded, and the plan stage has **tabs** Decisions/Spec/Units/Validation plan; every block below the stage cards folds (phase artifact with a summary, Metrics); there is **no Planning panel** — the plan lives only in the plan stage card (which opens on its Decisions tab while decisions are open, read-only with "Answer in Action required ↑") and open decisions are answered in **Action required**; a **DecisionsView** (registered `implementation-plan` renderer) is the one visual language for reading and answering decisions, and a pre-M28 plan offers **Restart from plan** in the Decisions tab (ADR-0139) | A human decides a plan's open choices in the console and the plan is regenerated with them; a long Inception reads at a glance | ✅ |
| M29 | Select to give feedback or ask | port of v1 ADR-0071: selecting text in **any** rendered artifact opens a popover — **Feedback** (a draft `Feedback`: quote, comment, the version read, producer, author; refused on superseded output; highlighted on the passage; a sticky feedback bar with a drawer to edit/delete drafts) or **Ask (read-only)** (an M8 ask with the passage quoted, grouped under the producing run, answered in the popover and in the run inspector's "Ask this agent"); **Submit** sends the drafts as one batch through a narrow `FeedbackSubmitter` port: reject the gate the item waits at when its reject route reaches the earliest producing stage (M25 decider), else restart from that stage/step (M24/M27), unmarking the batch on failure, previewed before the click, a `FeedbackSubmitted` event; the next run of the producing stage/step receives the undelivered notes once (`status.feedback`; draft/submitted/addressed shown) (ADR-0140) | A reviewer marks passages, asks about one, and submits the notes as one decision that reaches the agent once | ✅ |
| M30 | Re-fetch an item's latest source state | every sync records the source's state in a typed `spec.upstream { revision, updatedAt, observedAt }` and **never moves** `spec.revision` (title/description follow the source as before); a per-item **refresh** route (`POST /api/v1/workitems/{name}/refresh`, narrow `ItemRefresher` port) re-fetches one item through a new optional connector `ItemGetter` (github, github-pr; else a full source sync), 404/409/405; **Re-review at latest** (`POST /api/v1/workitems/{name}/rebase`, narrow `Rebaser` port) re-pins `spec.revision` at the upstream revision and restarts from the first stage in one patch — the Workspace is re-prepared at the new head and the candidate reset — refused (409) while a publication is in flight, when already latest or without an upstream; a header **Refresh from source** button with the last-checked time, an **outdated** banner with a compare link and a confirm, and an items-list badge (ADR-0141) | A human sees that a pull request moved on and re-reviews it at its latest revision, deliberately | ✅ |

### Increment 9 (v2.9): Rivet, the assistant that can do everything

Goal: the in-site assistant answers anything about the factory and the active item, and carries out any console action
with a human confirm (ADR-0142).

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M31 | Rivet | the assistant is `Agent/rivet` (a definition CR) resolved by the chat session; every turn carries the **page context** (route, active item, selection); **server-side read tools** over the read-only UI API (kinds/resources, items, artifacts, runs/transcripts, open actions), bounded and paged; **action tools** for every console write route rendered as **confirm cards** (the human's Confirm calls the same UI-listener route; never autonomous; gate decisions stay the human's) — supersedes ADR-0107 §5 in part; extra WebMCP navigation tools (write actions are not WebMCP tools); the passage ask; real errors in the thread; tool calls recorded with the chat session; replies render as Markdown through a part-renderer registry (ADR-0142) | Rivet answers questions about resources and the item on screen, and performs a console action only after the human confirms it | ✅ |
| M32 | Rivet answers with the console's components (A2UI) | a Rivet reply may contain an **A2UI v1.0 surface**: the chat route configures the official `@a2ui/agent` with the console **catalog** (a basic set styled by the theme + console components bound **by reference**: WorkItemCard, StageList, ArtifactView, DecisionsView, ApprovalSummary, RunSummary, UnitsTable, ResourceView, Link), compiles and validates the model's output (repair on error), and the thread renders it with `@a2ui/react` via the part-renderer registry; a surface action is a registered console action through the ADR-0142 confirm path; no HTML/script (ADR-0143, Proposed) | Rivet shows the real item card, stages, decisions or approval inline, live, and a surface action goes through the same confirmed route as the console | ☐ |
| M33 | Ask an agent (explain) | an **`Explainer`** port answers a question in the voice of the agent that did a run — in the console's chat loop through the model proxy (the agent's tier, a scoped token), the agent's `spec.prompt` + a fixed **explain contract**, context = quote, artifacts, the run's inputs by name and its **observed** transcript trimmed to a budget (degrading to the artifacts when the record is unavailable), **read-only tools only** (`get_artifact`, `get_run_input`, `get_transcript_page`), streamed; every question/answer is an **`Explanation`** runtime kind owned by the item (`POST /api/v1/explanations`, `POST /api/v1/explanations/{name}/answer` once, UI listener only); the popover's Ask streams in place with **Continue in Rivet**; Rivet's `ask_agent` resolves its target from the page context and renders an **agent answer part**; the run inspector lists Explanations; the durable ask-run path is removed and ask-run artifacts labelled superseded; **Ctrl/Cmd+Enter** triggers the focused scope's primary action (ADR-0144) | An ask answers in seconds, streamed, changes nothing, and is recorded under the run | ✅ |
| M34 | Diagrams are required in designs | a typed markdown content contract on `ArtifactType` (`spec.markdown { diagrams: [{purpose, types}], requiredSections }`) enforced by `publish_artifact` through a registry of content checks (`mermaid-diagrams`, `sections`; lightweight Mermaid validation) with a structured repair error; the contract reaches the agent as output `requirements` in the run's prompt; `domain-model` requires a class/ER diagram and a sequence/flow diagram; the architect declares `logical-design` and states the requirement; the design stage summary shows the first diagram (ADR-0146) | A design without its diagrams is refused with what is missing, and a design with them renders them in the console | ✅ |
| M35 | Feedback through Rivet | `propose_feedback` (a chat-route server tool) anchors each note on a live artifact with a verbatim quote (whitespace-normalised; JSON string values) or returns a repair error; one **FeedbackProposal** card (type/stage, quote, editable comment, remove; Add as drafts / Add and submit / Cancel, `via rivet`); `submit_feedback` shows the submit preview and the drafts before Confirm; drafts appear live with **Show in page** (`show_quote`); `add_feedback` removed; Rivet's persona proposes anchored notes (ADR-0148) | The human asks Rivet to change an artifact and approves anchored notes and a previewed submit in the chat | ✅ |
| M36 | See what is happening now | the item detail's derived `activity[]` (running/queued runs and checks with start, model calls, latest activity from the transcript store; `Entry.At`) and `staleAfterSeconds` (`--stale-after`); a check's output streams while it runs (`checks.Request.Live`) into the transcript store under `CheckLogKey`, redacted and bounded, read by `GET /api/v1/checkruns/{name}/log?after=`; a **Now strip** under the header (what runs, how long, last activity, stale warning, waiting for you) with **Watch live**: the run inspector in follow mode (current tool highlighted) or a live check log with Follow (ADR-0152) | The human sees what the item is doing right now and whether it is stuck, and can watch a run or a check live | ✅ |

### Increment 10 (v2.10): pull request feedback

Goal: the factory addresses review feedback on the pull request it opened, until it is merged or closed (ADR-0161).

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M37 | The factory addresses review feedback on its pull request | one PR per item: the `pullRequest` effect pushes the candidate to `factory/<item>` (`BranchPusher`, never forced) and opens the PR once, later publishes only push; `status.pullRequest {number, url, branch, head, state, seen marks}`; a `watch` gate behaviour + watcher registry; the `pull-request-feedback` watcher (new `PullRequestStatusGetter`) starts one round per new human changes-requested review / unresolved human thread (factory-marked, bot, resolved never), merged → Done, closed → Closed (`GateRoute.close`); `factory-plan` ship → await-feedback → triage-feedback (schema-typed `feedback-plan`, human gate) → address-feedback → feedback-review → feedback-verify → ship; `prFeedbackReplies` (an `Expander`) answers each entry once (`ReviewReplyPublisher` / comment); permanent publication errors (`outbox.Permanent`) fail at once and block the item, an item is never Done before its publications are delivered; a manual item's PR opens on its repository's remote (`RepositoryHost` registry); console PR link/state and the feedback-plan rendered; opening is idempotent (find before open), reply keys carry a restart nonce; Done means published (ADR-0161, ADR-0162); a human commenting review with a body counts (neutral review verdict), a settle window (`settleSeconds`, default 2m) batches a burst into one round, and a round's seen marks are raised to the pr-context its triage read (ADR-0164) | A review on the factory's PR starts one triaged, human-approved round that updates the same PR and answers each point once; merge/close ends the item; a failed publication is visible | ✅ |

### Increment 11 (v2.11): share a design

Goal: a work item's design can be shared with colleagues who cannot reach the factory (ADR-0177).

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M38 | Export a work item's design | one Markdown document per item: metadata (source link, repositories, pinned commit, PR link, workflow, phase/stage), a table of contents, the live `signal`, the live artifacts of types marked `ArtifactType.spec.export.design` (typed, optional; initially signal, spec, implementation-plan, domain-model, units-of-work, validation-plan, verification-report, pr-description) in workflow order, the answered decisions (ledger) and submitted feedback; JSON rendered as Markdown on the server through a renderer registry keyed by type with a schema-driven fallback (never raw JSON); Mermaid kept as fenced blocks; superseded artifacts never; deterministic and bounded (cuts stated); read-only `GET /api/v1/workitems/{name}/export.md` (`text/markdown`, `<item>-design.md`) and an **Export** button in the item header; the X1 MCP tool reuses it later (seam) | A human downloads one Markdown file of an item's design that renders on GitHub/GitLab, with its decisions and feedback, and no raw JSON | ✅ |

### Increment 12 (v2.12): a readable console

Goal: an item page reads at a glance — each thing said once, the plan always one click away (ADR-0190).

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M39 | A readable item detail | a first declutter pass of the item detail only: a compact header and one status line, then **tabs** kept in `?tab=` (Overview: Action required, Result, phases and stage cards; **Plan & Design**: the newest live artifact of each `export.design` type produced before the first code-producing stage and approved at or after its stage — `artifactTypes[t].exportDesign` on the UI API; Implementation & checks: Units, verification, checks; Activity: runs, transcript, metrics, description); Rivet's `select_tab`; **newest attempt only** (grouped by the attempt-free name base like `loop.NewestAttempts`, "N earlier attempts" toggle, no sandbox header in rows, untruncated chips); **each artifact once** (Result and the stage card refer to what Action required shows); **each failure once** (one banner, children folded, no "Now in" for Failed/Blocked); items list and generic renderers later (ADR-0190) | An item page shows one tab's content, the approved plan stays reachable in any stage, retries and failures do not repeat | ✅ |
| M41 | A readable items list | the items list reads at a glance (ADR-0190 amendment): message on one line (first clause, full text in a tooltip, red on failure), unclipped phase badges and a compact labelled "needs you" icon, an evidence chip with the detail on hover, stage/workflow `nowrap`, title clamped to two lines | Every row of the items list is at most ~64 px tall, with nothing clipped and nothing lost | ✅ |

### Increment 13 (v2.13): interactive discussion

Goal: a human discusses a work item with a live agent in seconds and turns an agreed point into a review finding the factory posts (ADR-0191).

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M40 | Discuss a work item with a live agent | a **warm, read-only discussion session** per item: `dataplane/runner.ts` in a serve-turns mode (`FACTORY_MODE=discuss`, JSON lines on stdin/stdout) inside bwrap on a read-only checkout of the item's candidate (else pinned revision), no network, a discussion-scoped proxy token, the factory's MCP tools through the shim, no write/shell tool; a `discussion.Sessions` port (Open/Send/Close/State) with an in-process manager (idle timeout `--discussion-idle`, limit `--max-discussions`, 429 beyond) over a `Launcher` (bwrap, fake); a `Discussion` runtime kind (one per item, status by its controller: Warming/Ready/Idle/Failed; turns in the transcript store, reported vs observed); `Agent/discussion` + `review-discussion` skill; `propose_review_finding` validated through a finding-appender registry per ArtifactType (`pr-review-report`, `code-review-report`); confirm (UI listener) records `spec.decisions` and a new superseding report version with the finding (`raisedBy: discussion`), refused after the gate decided or the publication was enqueued; UI routes open/read/turn (SSE)/confirm/discard and the proxy allow-list; a Discuss button opening a non-modal resizable panel (streamed Markdown + Mermaid, tool-call parts, proposal cards) (ADR-0191) | A human asks the item's agent about the code and gets a streamed, evidenced answer in seconds after warm-up, and an agreed point becomes a finding in the review the factory posts | ✅ |

### Increment 14 (v2.14): the console's front door

Goal: the console opens on a sign-in page with a memorable first impression; auth itself stays later (ADR-0192).

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M42 | The login page (visual MVP) | `/login` as a **bare route** (no app shell, assistant or UI API reads); a **three.js** scene driven by a pure timeline (`frameAt`): a seeded realistic star field (stellar-class colours, Milky Way band, dust, a parallax layer), an orbital sunrise over an Earth-like planet (day/night/cloud/ocean textures, ray-marched atmosphere, the sun rising over the limb, bloom), a camera zoom into it, then the sign-in card pops up; a subtle **ambient motion** behind the login (slow orbit, breathing planet, rare shooting stars); scene time starts after shader compile and is clamped per frame; `data-phase`/`data-motion` exposed; skip by click/key/button; reduced motion plays a **gentle** intro (no bright flash, slower zoom); no WebGL shows the form at once; the form is a **stub** (checks nothing, sends nothing, enters `/`), no redirect to it yet (ADR-0192) | Opening `/login` shows the stars and the orbital sunrise, zooms in, and the login pops up; signing in enters the console | ✅ |

### Increment 15 (v2.15): the board

Goal: the factory's work reads at a glance — what runs, what needs you, what is stuck (ADR-0194).

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M43 | The Kanban board | a read-only `/board` (navbar entry) with five **fixed status columns** derived from `status.phase` (Queued: New/Waiting, Running, Needs you: AwaitingApproval, Blocked / Failed, Done: Done/Closed, newest 20) so the width never depends on a workflow; **borderless board and columns, entries as quiet cards** (title, name, neutral workflow-phase label, stage, repository, relative time; Needs you/Blocked/Failed badge with a one-line reason; Done faded); only **Running** entries get a subtle cyan flow along a thin left line (static under reduced motion); search + Workflow/Repository selects; live over the change stream, with the per-page Live toggle replaced by a pausable header status badge on every page; an entry links to the item, no drag and drop, no write route; the UI API's item summary gains a derived `workflowPhase` (ADR-0194) | Opening `/board` shows every item in its status column, running items visibly flow, and a change moves an entry live | ✅ |

### Open-source distribution

| # | Item | Scope | Status |
|---|---|---|---|
| OSS1 | A user-focused open-source distribution | Apache-2.0 and community guides; an idempotent kind installer using only generic public examples; user-only documentation for installation, the high-level Kubernetes operator/control/data-plane/OpenCode/security model, building blocks, artifacts, workflows and daily operation; agent-readable `llms.txt`/`llms-full.txt`; a GitHub Pages site with offline local search and deployment workflow. Personal manifests and low-level engineering documents stay out of the public guide (ADR-0215, ADR-0216) | ✅ |

### Increment 16 (v2.16): readable artifacts

Goal: an artifact reads like a document and a gate decision stays in view while reading (ADR-0209).

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M44 | Readable artifacts and a two-column decision card | **no nested scroll areas** for artifacts: wherever one renders (action panel, Result, stage card, phase, stage drawer, run inspector) a long one is a ~10-line faded preview with a **Read full** toggle that expands it inline at natural height (`aria-expanded`/`aria-controls`, Collapse returns to the toggle, focus/find-in-page expands it), a short one renders fully, the 480px inner scroll box removed, selection/Ask still work; an Approval's Action required is **two columns** — the covered artifacts as **tabs** (final one first) beside a **sticky** decision panel (criteria, routes, reason, Approve/Reject), stacked under ~1000px card width; **calmer typography** in `.sf-markdown` (headings in the text colour, h1 1.25/h2 1.1/h3 1rem, line-height 1.6, a 75ch prose measure; tables/code/diagrams full width); the content column grows to 1440px (amends ADR-0190, ADR-0137, ADR-0130 §4) | A long review is read without a scroll trap while the decision stays in view, in both schemes, at 1600px and 900px | ✅ |

### Increment 17 (v2.17): team collaboration

Goal: a collaboration platform — a developer owns an item and teammates read and use it (one owner and many
collaborators), proven by identity (ADR-0220, amended by ADR-0221, supersedes ADR-0056). The peer feedback threads
original to ADR-0220 §3 were removed by ADR-0221.

| # | Item | Scope | Exit criteria | Status |
|---|---|---|---|---|
| M45 | Collaboration on work items | **identity first** (ADR-0197 T1): OIDC sign-in (code + PKCE) in the console server replacing M42's stub submit while keeping its scene/timeline, session/logout/redirect; the UI listener verifies tokens and builds a `Principal {subject, email, groups}`, every route and stream scoped by `SubjectAccessReview` (shipped `factory-viewer`/`factory-operator` ClusterRoles); actor and timestamp server-attributed on every write (generic writes, Rivet, Discussion, later MCP); role-based gate approvers enforced so any collaborator with the matching approver role can decide a gate; explicit loopback-only unauthenticated mode with collaboration disabled; **one accountable owner**: `WorkItem.spec.owner` (typed principal snapshot, no `User` kind), default creator for manual items, synced items unassigned until claimed, claim/assign/transfer authorized + optimistic-locked + audited, never guessed from a source username or agent, never a Kubernetes ownerReference, ownership grants neither access nor approver roles; **collaborators** = every authenticated user with namespace access (no per-item list): read phases/artifacts/evidence/runs/transcripts, use Discussion/Rivet as themselves; a shared in-process mutex serializes ownership changes and gate decisions, and the ownership store's per-item Kubernetes `Lease` serializes ownership transfers across processes (gate decisions use the mutex and optimistic locking); console owner header with claim/assign/transfer, sign-in/logout, ownership route behind `Principal` and authorization, namespace-scoped SSE; small role-specific ports wired only in the composition root; peer feedback threads removed (ADR-0221); mentions/notifications/quorums/co-editing/forge comment sync out of scope (ADR-0220) | A signed-in user signs in through OIDC, owns or collaborates on an item, claims/transfers ownership with an audit trail, and a collaborator with a gate's approver role decides the gate while one without is refused; cross-namespace, unauthorized and machine-caller actions are refused | ✅ |

Later increments (re-planned when each starts): recovery, knowledge, issue proposals, notifications, metrics,
multi-tenant namespaces. OpenCode **Code Mode** stays enabled where available (C4, ADR-0119); if the tool surface
grows, optional progressive tool disclosure can be enabled through the `execute` action and `full_codemode` flag.

### Later: forge neutrality (ADR-0163)

| # | Item | Scope | Status |
|---|---|---|---|
| F1 | Neutral forge seams | state the factory vocabulary on the neutral types (`ReviewRequest.Event` approve / request-changes / comment, `ReviewFinding.Side` new / old) and translate per connector; key every forge-facing registry, incl. the repository-host registry, by host type; glossary: "PR" = change request on any forge; bring GitHub-shaped code from in-flight items in line; merge the GitHub PATCH helper with `postJSON` (a method-aware `doJSON`); a stable neutral `threadId` on pr-context threads (the `ThreadAcknowledger` port is P2's) | ✅ |
| F2 | GitLab support | a `gitlab` connector (issues, merge requests pinned at `diff_refs.head_sha`, MR publisher, review publisher via discussions + approve, context getter from discussions and pipelines, reply publisher) with a shared GitLab HTTP/auth helper incl. self-managed `/api/v4`; Source types `gitlab` / `gitlab-mr`; GitLab repositories with token auth registered as a repository host (`gitlab-mr`; an issue item's merge request opens through it); `--gitlab-api` + per-source `connection.url`; P2's GitLab half (award emoji `thumbsup`/`eyes`, compare API); request-changes = revoke the token user's approval + a note stating the verdict (ADR-0163 F2 note); acceptance tests against a fake GitLab server | ✅ |

### Later: approval policies (ADR-0180)

| # | Item | Scope | Status |
|---|---|---|---|
| A1 | Low-impact gates auto-approve by policy | `ApprovalPolicy` definition CRD (`mode: enforce/dry-run`, `selector`, AND-ed `rules[]`); `gate.policyRefs`, narrowed (never widened) by `Repository.spec.approvalPolicyRefs`; a signal registry evaluated by the control plane from its own records (`changed-paths` allow/deny with deny winning, `diff-size`, `checks`, `review-verdict`, `verification-outcome`, `open-decisions`, `manual-obligations`, `unit-count`); unknown/error fails closed; the Approval is always created and decided `policy:<name>` with `status.policy.signals[]`, or stays open with the reasons (dry-run records `wouldApprove`); never rejects, never answers Clarifications, never merges; console + PR checklist show the policy decision | ✅ |
| A2 | Planning gates approved by an independent assessment | ADR-0182: authority `Assessed`, approving only on gates registered `gate.Planning` (no candidate) under `trust: agent-assessment`, else restrictive; an `impact-assessor` agent + skill run per Approval with `differFrom` the producer (ADR-0181), read-only, publishing a typed `impact-assessment` (no verdict field); signals `assessed-complexity/open-questions/risk/paths/confidence`, `assessor-diversity`; ship compares predicted `plannedPaths` with the real diff ("plan scope exceeded" → human); dry-run agreement rate per policy, `audit.sampleRate` spot checks; admission warns on every agent-assessment policy; console "approved by agent assessment"; after MM1 | ☐ |

### Later: model family diversity (ADR-0181)

| # | Item | Scope | Status |
|---|---|---|---|
| MM1 | Review on a different model family | `ModelProvider.spec.models.<tier>` accepts candidates `[{model, family}]` (a string stays valid); a candidate pool across every usable provider; `model.differFrom` on steps and `model.spread: families` on fan-out (ADR-0170); a pure `modelselect.Selector` chooses once per run in the control plane (fallback + `ModelDiversityUnmet` Warning when only one family); the proxy routes the run to the chosen provider/model; `AgentRun.status.model {provider, model, family, tier, diversity}`; observed transcripts show the family; `factory-plan`/`pr-review` review, verify and judge steps set `differFrom` the implementer; fan-out (after P1, ADR-0188): `differFrom` wins over `spread` (deterministic round-robin), `raisedBy` families written by the control plane from observed runs, no branch tiers with `spread` (refused by the compiler and validate.py — CEL cost budget); one model per run, subagents share it; `differFrom` on steps only; console family chip, per-family metrics, per-type upstreams, replicas/per-tier spread/provider limits deferred | ✅ |
| MM2 | Only reachable models are selected | a `modelcatalog.Catalog` port registered per provider (`ModelProvider.spec.catalog`, first: `github-copilot` from `GET /models` `supported_endpoints`); the pool drops a candidate whose model does not support an API the proxy serves (`chat-completions`) or is not listed, with a `ModelUnreachable` Warning; cached per provider; a catalog error keeps the candidates (fail open, Warning); diversity falls back as in MM1; a listed model is also probed (one token, same identity as the proxy, cached), a refusal drops it (ADR-0189 §1–§3) | ✅ |
| MM3 | The proxy speaks the Responses API | an upstream-API registry keyed by API (`chat-completions`, `responses`); the run still speaks chat completions to the proxy; a `responses` upstream translates requests and the SSE stream (text, tool calls, finish, usage) both ways; the candidate's API from the catalog or a typed `api`; GPT and Grok usable as families; contract tests on recorded streams (ADR-0189 §4) | ✅ |
| MM4 | A fan-out runs every branch on every family | `model.spread: each-family` on a `fanOut` step (step `model.tier` required; branch tiers refused, compiler + CEL): every declared branch runs once per usable family of the tier (the MM2 pool, pool order), one AgentRun per (branch, family) named `…-<branch>-<family>-r<round>` with `spec.fanOut.family` and a pinned `modelSelection.family`; the family set resolved once per round into `status.fanOutFamilies` (recovered from the round's runs, never re-expanded mid-round); `maxParallel`/`--max-concurrent-branches` bound the expanded runs; one family (or none left after `differFrom`) → each branch once, unmet + `ModelDiversityUnmet`; best effort per branch id `<branch>@<family>`; the judge gets every expanded `branch-findings`, cites ids, and the stamper records declared branch + observed family; console branch group lists per-family runs (ADR-0207) | ✅ |

### Later: release rollout (ADR-0167, after F1/F2)

| # | Item | Scope | Status |
|---|---|---|---|
| R1 | A release opens a reviewed config change | a `github-release` source (published releases → `release-rollout` WorkItems pinned at the tag); a `DeploymentTarget` definition CRD (code repo, GitLab config repo, environment, base branch, `images[]` with file/path/format, `configPaths[]`); image tags computed by factory code through a registered image-editor registry (`yaml-path`, `kustomize-images`, `helm-values`), config proposed by an agent restricted to `configPaths[]` as a typed `config-change-proposal`; a human gate on the exact diff before anything reaches GitLab; the MR opened via the outbox (one per item, never forced) and watched with the M37 loop (merged → Done); first environment only (promotion later); fake GitHub + fake GitLab acceptance tests | ☐ |

### Later: a work item's base (ADR-0168, after F1)

| # | Item | Scope | Status |
|---|---|---|---|
| B1 | An item starts from a PR, a branch or a commit | typed, immutable `spec.base {repository, kind: pullRequest/branch/commit, …}` resolved at creation through the repository host registry into `spec.revision` (unresolvable → refused); New item **Based on** + `POST /api/v1/workitems` `base`; a `base-context` input producer (the base PR's `pr-context` + diff stats, or the branch/commit log) declared by every `factory-plan` agent stage; the item's PR is **stacked** on the base PR's branch (a branch base → that branch, a commit → default), retargeted when the base merges, forks refused; `status.base {latest, observedAt, state}`, a "base outdated" banner and a human **re-pin** (restart from the first stage, refused during publication); console "Based on PR #n"; fake GitHub acceptance tests | ☐ |

### Later: the factory as an MCP server (ADR-0169)

| # | Item | Scope | Status |
|---|---|---|---|
| X1 | Agentic clients read and ask through MCP | a human-facing MCP server on the console server (`/api/mcp`, Streamable HTTP, official SDK, loopback only, `Principal` seam `mcp (unauthenticated)`), sharing **one tool registry** with Rivet; **generic, workflow-shaped tools** (`find_item` by source URL, `get_item` with phases → stages → steps, `get_result`, `get_stage`, `list_artifacts`, `get_artifact`, `download_artifact`, runs/transcript pages, open actions) that work for every workflow (plan, design, Units, verification, reviews), bounded, paged and redacted; `ask_agent` through the M33 Explainer (read-only, recorded as an `Explanation`); resources `factory://items/…` and generic prompts (`work-with-item`, `review-with-factory`, `explain-blocker`); **no write tools** (rule 8); acceptance tests with the SDK client against the stub UI API | ☐ |

### Later: fan-out steps (ADR-0170)

| # | Item | Scope | Status |
|---|---|---|---|
| P1 | Parallel specialists joined by a judge | a `fanOut` step kind (static `branches[]` with agent, skills, tier, focus; a registered branch-source seam) whose branches all receive the step's inputs and run as parallel AgentRuns (`spec.fanOut {step, branch}`, deterministic names, read-only) bounded by the step's `maxParallel` (default 4) and a global `--max-concurrent-branches`; a typed `branch-findings` output per branch; an input mode `{type, from, all: true}`; best effort — a failed branch neither retries nor blocks, a produced `fan-out-summary` names it, no successful branch → Blocked; the judge is an ordinary step that merges, de-duplicates and ranks with `raisedBy` attribution and a `dropped` list checked at publish (`pr-review-report` v6, `code-review-report` v4; ADR-0170 implementation notes); restart from the fan-out or the judge; console branch group; first uses: `pr-review` analyze and `factory-plan` code-review with four specialists and `review-judge` | ✅ |

### Later: review follow-up rounds (ADR-0172, after F1)

| # | Item | Scope | Status |
|---|---|---|---|
| P2 | A review follows up on the author's answers, bounded | `pr-review` gains an `await-replies` watch stage (a `review-follow-up` watcher: a human reply in a factory thread or new commits, settled; merged → Done, closed → Closed, rounds bounded (default 5) → Done with the open threads named); a follow-up round gives every factory thread with a new reply one verdict — `addressed` (👍 reaction), `follow-up` (one more comment, **budget one per thread**) or `hand-over` (👀, listed for the human); the factory never resolves threads; `pr-context` carries `threadId`/`factoryComments`/`awaitingFactory`; a produced `review-delta` input; new findings only on lines changed since the last reviewed revision; budget, coverage and scope refused at `publish_artifact`; `pr-review-report` gains `round` + `threads[]`; a neutral `ThreadAcknowledger` (GitHub reactions; GitLab with F2); every round passes the human verdict gate; console lists handed-over threads; fake GitHub acceptance tests | ✅ |

### Later: follow-up approvals (ADR-0185, Proposed)

| # | Item | Scope | Status |
|---|---|---|---|
| P3 | A follow-up round approves an improved verdict | a `pr-review` follow-up round posts a review when its event differs from the factory's standing event (read from the item's delivered `publish-pr-review` outbox messages), so changes requested → `accepted` posts an approval (summary, supersedes link, marker, no inline findings, at the pinned revision) after the human gate, once per round; `accepted` with a `follow-up` thread refused at publish; the gate summary states it will approve; an `ApprovalPolicy` signal `posts-approval` fails closed; GitHub `APPROVE`, GitLab approve + note, own PR → comment (ADR-0165); fake GitHub/GitLab acceptance tests | ☐ |

### Later: agent blame (ADR-0193, Proposed)

| # | Item | Scope | Status |
|---|---|---|---|
| G1 | Line-level attribution of factory code | a pure `attribution` package derives which lines each factory commit added from the item's AgentRuns (`baseCommit` → `exportRef`) and the mirror, never from the runtime (unattributed = human/untracked); one session per run (item/stage/step/Unit/attempt/agent/model/family); a Git AI Standard v3 `authorship/3.0.0` note per factory commit under `refs/notes/ai` (no prompts, no secrets), pushed by an `attributionNotes` outbox effect through a neutral `NotesPusher` per host type (fetch, add missing notes only, never forced; `Repository.spec.attribution.notes: push/off`); read-only blame route and item totals on the UI API; PR body "Authorship" counts; console blame view linking lines to the run inspector; squash/rebase-merge re-mapping, tool-call traces and an MCP tool are seams | ☐ |

### Later: Kubernetes data plane (ADR-0187, Proposed)

| # | Item | Scope | Status |
|---|---|---|---|
| K1 | Runners and checks as pods, runtime surface over TCP | a separate runtime-facing TCP listener behind its own Service (never the UI listener; the same route allowlist as the services socket, tested; run-scoped token; TLS by default, optional mTLS); a `kubernetes` provider and check executor registered beside `bwrap`/`fake` (the backend switches become registries); one runner Pod per `AgentRun` and one Pod per `CheckRun` (deterministic names, labels + cleanup finalizer and an orphan reaper — owner references cannot cross into the run namespace, ADR-0187 Q9; token in a run-owned Secret, typed token audiences per route); discussion sessions as warm pods pulling turns over the listener; the checkout delivered by an init container from a control-plane bundle endpoint (no git credential in the pod), the export uploaded over the surface; NetworkPolicy egress to the runtime listener only (no DNS; the Service's ClusterIP via `hostAliases`), metadata endpoint blocked, a network canary before workload code, PSA restricted, `automountServiceAccountToken: false`; check tools from the profile image (ADR-0199); reattach after a restart; the shims take a URL; the manager in-cluster (image with git) under its own ServiceAccount; bwrap unchanged (ADR-0080 S3). Deferred: `runtimeClassName` (K2), per-profile RWX cache PVCs (per-pod `emptyDir` now, ADR-0187 Q4/Q13) | ✅ |
| K2 | Sandbox runtime classes | typed `SandboxProfile.spec.isolation {class, runtimeClassName}` resolved through an isolation-class registry + `--runtime-class` mapping; gVisor for every workload (runs, discussions, checks), `kata` registered and selectable but not shipped; an unavailable class refused as an `infrastructure` failure, never downgraded (`runc` only with `acceptWeakerIsolation`); `status.isolation` and the evidence header; gVisor on kind in acceptance and `runsc` on an EKS run node group; the runc/gVisor/Kata benchmark recorded in the ADR (ADR-0198). Deferred: the run node-group selector (ADR-0198 §3 — use `RuntimeClass.scheduling` meanwhile); the EKS `runsc` node setup is documented, not exercised | ✅ |
| K3 | Egress allowlist proxy for check pods | a separate HTTP CONNECT proxy `factory-egress` (own Deployment/Service, `controlplane/cmd/egress`, core in `internal/egress`) is the only pod with internet egress (443, 80 only when an entry names it; every range the proxy blocks excepted); check pods keep the default deny plus egress to the proxy (ClusterIP via `hostAliases`); a per-check `egress`-audience token is the proxy credential (`HTTPS_PROXY`/`HTTP_PROXY` via `backend.ProxyEnv`); the proxy asks the runtime route `POST /egress/authorize`, which matches the resolved profile's `network.allow` (exact host / `*.suffix`, 443 only unless a port is named; CONNECT only) and refuses IP literals and private/metadata/cluster resolutions, recording every decision in the check's observed log (bounded); grants rebuilt at startup from the egress token Secrets; tunnels bounded (idle, lifetime, per-credential cap); `allowlist` needs `--egress-proxy-url` (else refused readably), `open` stays refused; the canary also proves the proxy refuses a non-allowlisted host; runs/discussions unchanged (ADR-0202, amends ADR-0187 §5) | ✅ |
| K4 | Shared per-profile check caches | opt-in `--cache-mode=pvc`: one claim `factory-cache-<profile>` per sandbox profile in the run namespace, created on demand (idempotent, labelled, no owner, never deleted by the factory; `--cache-storage-class`, `--cache-access-mode` ReadWriteMany default / ReadWriteOnce single-node, `--cache-size`), mounted whole and writable at `/cache` in the check container only (each cache env → `/cache/<name>`), never in agent runs; an unusable claim degrades to per-pod emptyDirs with the reason in the evidence header (`(pvc factory-cache-<profile>, shared)` vs `(emptyDir, not shared)`); never across profiles or namespaces; Role `get`/`create` on PVCs; kind overlay RWO on `standard` (ADR-0203, amends ADR-0187 §7) | ✅ |
| K5 | Agent runs use the profile's toolchain image | on kubernetes the runner container runs in the resolved SandboxProfile's `image` (an ADR-0204 toolchain image), else `--runner-image` (the workspace init keeps the runner image); a profile image without the runner fails the run as `infrastructure` naming the image; runs keep no network and the profile env; with `--cache-mode=pvc` the profile's claim is mounted **read-only** at `/cache` in the runner container, a cache with typed `runAccess: scratch` gets a writable per-pod `/scratch/<name>` (GOCACHE), no claim → writable emptyDirs; `AgentRun.status.image` recorded (also on reattach); discussions and bwrap unchanged (ADR-0205, amends ADR-0199, ADR-0203 §4) | ✅ |

### Later: retrospectives (ADR-0196)

| # | Item | Scope | Status |
|---|---|---|---|
| RT1 | Retrospective MVP | a produced `retrospective-evidence` input (window default 7d, `window: <n>d` in the description; the API server + transcript store, the retrospective's own items excluded; per workflow/stage/agent rejected gates with reasons, feedback, attempts, Blocked/Failed, failed checks' failureClass, publish refusals; bounded, redacted, empty → empty sets); registered pure metrics (`internal/retro`) and `AgentRun.status.definitions` (content hash per Agent/Skill) for per-version comparison; a typed `retrospective-report` whose action items are the M28 decision sheet with a typed `expectedEffect` whose baseline the factory fills; `previousActionItems` with deterministic verdicts; `factory-retrospective` v2 implements only accepted items on the `software-factory-manifests` repository, checks, a draft PR with "Expected effects", and the M37 loop; RT2 (replay benchmark) later | ✅ |

### Later: operations triage (ADR-0171)

| # | Item | Scope | Status |
|---|---|---|---|
| O1 | Alerts start a read-only incident triage | a third, ingress listener (`POST /hooks/sources/{source}`, per-source HMAC/bearer via `secretRef`, bounded, rate-limited, spec-only); an `alertmanager` source type (Grafana webhook contact point compatible): one item per alert group, re-notifications update typed `spec.alerts`, a settle window, resolved-before-triage → Closed; an `incident-triage` workflow (produced `alert-context` and `recent-changes` inputs, an `sre` agent + skill, a typed `incident-triage` report, no remediation tools, a human gate that closes or creates a follow-up `factory-plan` item / issue); **`ToolServer`** as a fully-typed definition CRD (completes C3): HTTP MCP server URL + read-only `secretRef` + tool allowlist, proxied by the control plane with the token injected and every call recorded — first server: Grafana MCP; console alert/triage views | ☐ |
| O2 | Release items observe their rollout | `DeploymentTarget.spec.observe {window, alertSelector}`; after the MR merges, `release-rollout` enters an `observe` watch stage; alerts matching the selector during the window route to the release item and start a triage round there (with the release's diff, images and carried PRs as context); window passes quietly → Done; after R1 | ☐ |

### Later: multi-tenancy (ADR-0197, Proposed)

| # | Item | Scope | Status |
|---|---|---|---|
| T1 | OIDC identity and scoped access | delivered as part of **M45** (ADR-0220): OIDC login (code + PKCE) in the console server; the UI listener verifies tokens and builds a `Principal`; every route scoped by `SubjectAccessReview` against the target namespace (shipped `factory-viewer`/`factory-operator` ClusterRoles); Rivet and the MCP server act as the caller; approver roles enforced; run-scoped tokens unchanged | ✅ (delivered in M45) |
| T2 | A namespace per tenant, shared definitions | the manager watches labelled tenant namespaces; definitions resolve tenant-first, then the platform namespace (`--platform-namespace`), recorded on the run; secrets stay namespace-local, env fallback off with several tenants | ☐ |
| T3 | Data-plane isolation | `--data-root/<namespace>/…` for mirrors, workspaces, sessions, caches and toolchains; namespace-checked transcript reads; migration | ☐ |
| T4 | Tenant quotas | `TenantPolicy` definition kind (tokens/spend per window, concurrent runs, checks, discussions); usage counted at the model proxy; a reached limit queues or blocks with a readable reason | ☐ |
| T5 | Tenant-aware console | header tenant switcher; lists, counts, board and SSE stream filtered to the tenant; no cross-tenant event reaches the browser | ☐ |

---

## 5. Changing the plan (ADRs)

- Every change to architecture, the plan, the rules, the resource model, or the tech stack requires an ADR in
  `docs/adr/NNNN-kebab-title.md`.
- ADRs are append-only. To change a decision, write a new ADR that **supersedes** the old one and set the old one's
  status to `Superseded by ADR-NNNN`. The inherited ADRs (0001–0098) are v1's; you may supersede them but not rewrite
  them.
- Update this file (and the milestone table) in the **same change** as the ADR.

---

## 6. Harness (sub-agents & skills)

| Type | ID | Use |
|---|---|---|
| Sub-agent | `implementer` (`.opencode/agents/`, `.github/agents/`) | **Implementation work**: takes a milestone item, writes the acceptance criteria, implements behind the ports, writes the acceptance tests, runs the definition of done, marks the state, and reports the proof. Keeps the main session's context clean. |
| Sub-agent | `architecture-reviewer` (`.opencode/agents/`, `.github/agents/`) | **Required** at the end of every §4 item and for non-trivial changes. Read-only. |
| Skill | `interface-first` | Any change that adds or changes a port. |
| Skill | `add-extension` | Adding a new pluggable "type" (connector, gate, check, executor, …). |
| Skill | `add-resource-kind` | Adding a new CRD kind (Go types, markers, controller, webhook). |
| Skill | `controller-pattern` | Writing or changing a Go reconciler. |
| Skill | `dataplane-extraction` | Extracting and refactoring code from the v1 reference into the data plane. |
| Skill | `proof-based-verification` | Any feature work: acceptance criteria, acceptance tests, and the proof (ADR-0100). |

Model choice: the **implementer** uses a capable model (it writes and tests code); the **reviewer** uses a mid-tier
model. Cheap models are for easy, low-risk helpers only.

---

## 7. Definition of done (per change)

- [ ] Ports defined or updated first; ISP respected; the boundary contract in `contracts/` updated if the interface changed.
- [ ] Wiring only in the composition root.
- [ ] Go (`controlplane/`): `make manifests generate build vet test` passes (envtest included); generated manifests
      committed (`config/crd/bases`, `config/rbac`).
- [ ] TypeScript: `npx tsc --noEmit` and `node --test` pass in `dataplane/`.
- [ ] Contract tests pass with fakes on **both** sides of the boundary.
- [ ] Acceptance criteria written for the item in `acceptance/criteria.yaml`; every criterion has an acceptance test
      named `AC-<item>-<n>` that exercises the public surface and passes; the criteria touched are `verified`.
- [ ] `python tools/acceptance.py --check` passes, and the proof (command + result + criterion mapping) is in the summary.
- [ ] `python tools/docs/gen.py --check` passes; definition changes are made and validated in the manifests repository (ADR-0195):
      its `tools/validate.py`, `tools/definitions.py --check`, `tools/docs/gen.py --check`
      pass if definitions changed.
- [ ] YAML is formatted: `make -C controlplane lint-yaml` passes (google/yamlfmt, pinned; `make -C controlplane fmt-yaml` formats;
      config `.yamlfmt`, shared with the manifests repository).
- [ ] Hacky code touched by the change was refactored (rule 20).
- [ ] Docs, glossary, and ADRs updated if concepts or decisions changed; milestone status updated.
- [ ] `architecture-reviewer` run, with no blocking findings (when closing a §4 item).
