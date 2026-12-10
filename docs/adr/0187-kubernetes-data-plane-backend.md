# ADR-0187: Kubernetes data-plane backend — runners as pods, runtime surface over TCP

- **Status:** Accepted (2026-12-06, implemented by K1; §5 runtime class amended by ADR-0198; §5 egress allowlist amended by ADR-0202; §7 caches amended by ADR-0203)
- **Date:** 2026-12-03
- **Delivers:** ADR-0080 §14 stage **S3** (the Kubernetes backend)
- **Builds on:** ADR-0019 (sandbox runtimes), ADR-0080 (the runtime boundary), ADR-0099 (two planes, four interfaces),
  ADR-0116 (`SandboxProfile`), ADR-0119 (the tool surface speaks MCP; stdio shim), ADR-0122/0127 (writable checkout,
  export bundle), ADR-0151 (checks: writable checkout, caches, network per profile), ADR-0154 (profile toolchains),
  ADR-0174 (one data root), `docs/security.md` (SEC-9, SEC-15/16, S0-2), rules 3, 4, 16, 17, 18, 19, 22

## Context

The only real data-plane backend is `bwrap` (`--runtime-backend=bwrap`, `selectProvider` in `controlplane/cmd/main.go`).
The control plane serves the **runtime-facing surface** — the model proxy (`/chat/completions`), the scoped tool surface
(`/mcp`) and the run-outputs query `/run/outputs` — on a **unix socket** (`--services-socket`). The bwrap backend bind-mounts that socket into a
sandbox started with `--unshare-net`; inside, a loopback shim forwards model calls to it and the stdio MCP shim
(`dataplane/src/runner/mcp-shim.mjs`) forwards MCP. Checkouts, sessions, caches and export bundles are exchanged
through the **data root** on a shared filesystem (ADR-0174). Checks (`checks.BwrapExecutor`) run the same way.

This works on one host only: the manager, every sandbox and every check must share a kernel and a filesystem. In a
cluster the manager is one pod; runs cannot scale beyond its node, a heavy run competes with the reconcilers for CPU
and memory (SEC-9), and bwrap needs user namespaces inside the manager's container, which a hardened cluster usually
denies. ADR-0080 S3 names the Kubernetes backend with kill criteria — no internet from the runtime while the proxy
works, no metadata endpoint, a run survives a factory restart by reattaching — but it was never designed.

## Decision

### 1. A runtime-facing TCP listener, never the UI listener

The manager gains a third listener, `--runtime-listen` (e.g. `:8443`), serving **exactly** the routes the services
socket serves today (`/chat/completions`, `/mcp`, `/run/outputs`, export upload §4) from the same mux builder, so the route
allowlist is one list in code with a test asserting both transports expose the same set and **no** UI, decide, write
or console route (SEC-15/16, S0-2). It is exposed by its own `Service` (`factory-runtime`), separate from the UI
Service. The unix socket stays for bwrap.

- **Auth:** every request carries the run-scoped token (unchanged); with TCP it becomes the only proof of identity, so a
  token is bound to the run **and** checked against the calling pod's identity where available (see §5, mTLS).
- **Transport:** TLS on by default (cert from a Secret or cert-manager; `secretRef` only, rule 16). **mTLS is optional**
  (`--runtime-client-ca`): a per-run client certificate is issued by the control plane and mounted into the pod as a
  projected Secret. Plain TCP is allowed only with an explicit `--runtime-insecure` for kind/dev clusters.

### 2. A runner pod per run

A new `kubernetes` provider (`backend.KubernetesProvider`, registered beside `bwrap` and `fake` — the `switch` in
`selectProvider` becomes a registry lookup as part of this change, rule 4) creates **one Pod per `AgentRun`** with a
deterministic name (`<run>-runner`), owned by the `AgentRun` (ownerReference), labelled with the run, item and
namespace. Per-session pods were considered and rejected for K1 (§Alternatives): a run is the unit of isolation and of
the token's lifetime.

The pod runs the data-plane image (`dataplane/runner.ts` + node + OpenCode, the same pinned copy ADR-0178 uses) with
the run job delivered as a mounted Secret/ConfigMap (the job is not secret, but the run token is — the token goes in a
Secret owned by the AgentRun, deleted when the run ends).

### 3. Workspace delivery without a shared filesystem

The runner needs a writable checkout of the pinned commit (ADR-0122/0127). Options:

| Option | Verdict |
|---|---|
| A. PVC per item (RWO), cloned once, mounted by each run | rejected for K1: RWO pins runs to one node, RWX needs a specific storage class, and a shared writable volume lets one run's leftovers reach the next run — exactly what the per-run checkout avoided |
| B. **init container fetches from the control plane** — the surface serves a git bundle of the pinned/candidate commit from the item's mirror (`GET /workspace/bundle`, run-token scoped, read-only); the init container `git clone`s it into an `emptyDir` with the ADR-0080 §13 scrubbed git environment | **chosen** |
| C. init container clones the remote directly | rejected: the pod would need the git token (rule 16, rule 19) and egress to the forge |

The control plane keeps the only mirror; the pod never holds a git credential and never reaches the forge. Delivered
agents/skills/inputs ride in the same bundle endpoint's sibling (`GET /run/materials`) or the mounted job — the run
job already carries them.

### 4. Export over the surface

At `finish` the runner `POST`s its export bundle to `/export` on the runtime listener (run token, size-bounded, one
upload per run, idempotent by run). The control plane stores it under the data root and ingests it with the existing
§13 policy (untrusted input). The data-plane `Exporter` port gets an HTTP adapter beside the file one; the export
contract (`contracts/`) gains the upload shape. A run that changes nothing uploads nothing (unchanged semantics).

### 5. Enforced isolation

- **Egress:** a `NetworkPolicy` per namespace selects runner and check pods: egress only to the `factory-runtime`
  Service's pods on the runtime port; no DNS, no other egress, no ingress. *(K1 closing: the pods reach the listener
  by the Service's ClusterIP, named `factory-runtime` in their `/etc/hosts` via `hostAliases`; the certificate carries
  that name. The cluster-DNS allow this section first allowed is gone.)* A
  profile with `network: allowlist/open` (ADR-0151) gets an additional, profile-named policy; `open` still requires
  `acceptWeakerIsolation`. *(Amended by ADR-0202: an allowlist is enforced by the `factory-egress` CONNECT proxy, the
  only pod with internet egress, which the control plane authorizes per connection; `open` stays refused.)* The CNI must enforce NetworkPolicy — the manager refuses to start the `kubernetes` backend
  unless `--assert-networkpolicy-enforced` is set by the operator (a declared, recorded assumption, not a probe).
- **Metadata endpoint:** blocked by the NetworkPolicy (`169.254.169.254/32`, `fd00:ec2::254`), and an acceptance test
  proves it.
- **Network canary** *(K1 closing; the runtime form of ADR-0080 S3)*: before any agent or check code runs, each runner,
  check and discussion pod's first init step spot-checks enforcement — connections to the internet (`1.1.1.1:443`),
  the cloud metadata endpoint (`169.254.169.254:80`), the API server's Service (`KUBERNETES_SERVICE_HOST`), the internet
  over IPv6 when the pod has an IPv6 address, and a DNS lookup must all fail. It is a **spot check of enforcement, not a
  proof of the allow-list**: it proves the policy is in force for these addresses; it retries while they succeed (a CNI that programs policy late) for
  at most `--network-canary-bound` (default 3 s), else the pod fails with the reason and the run/check/discussion fails
  as `infrastructure`. On a CNI that programs policy before the pod starts it costs one blocked attempt (~0.4 s).
  A probe can be exempted per cluster by name (`--network-canary-exempt=apiserver,ipv6`) only for a documented gap of
  its CNI: **kindnet does not apply NetworkPolicy to traffic to the node itself**, so the API server (a host-network
  endpoint behind the `kubernetes` Service) is reachable from the run namespace on kind — the canary found it; the
  kind deployment exempts that probe and the pods carry no ServiceAccount token. **Exemptions are kind-only and must
  never be set on EKS** (or any production cluster; ADR-0198 Deferred): the manager logs a startup warning naming
  them, and each pod they apply to records them — its `factory.ai-dlc.io/canary-exempt` annotation,
  `status.isolation.canaryExempt` on the AgentRun/CheckRun, and the check's evidence header. Under gVisor (ADR-0198) the canary
  passed after 1.4–3.4 s on kind.
  **Measured on kind (kindnet, which programs policy late):** in-cluster runner pods passed after 1056, 1133, 1870 and
  3144 ms (3–23 attempts); five pods probing from their first instruction at once, 1380–2372 ms; one check pod was
  still unenforced after 3105 ms and failed with the canary's reason — a real enforcement gap, not a false alarm. The
  kind deployment (`config/kind`) therefore sets `--network-canary-bound=10s`; production keeps the default with an
  enforcing-at-start CNI.
- **Pod hardening:** `automountServiceAccountToken: false`, a dedicated ServiceAccount with no RBAC, the namespace
  labelled `pod-security.kubernetes.io/enforce: restricted`, `runAsNonRoot`, read-only root filesystem, all
  capabilities dropped, `seccompProfile: RuntimeDefault`, no host paths.
- **Resources and runtime class:** `SandboxProfile` gains typed optional `resources {requests, limits}`,
  `runtimeClassName` (gVisor/Kata) and `activeDeadlineSeconds`; the backend records effective-versus-declared isolation
  in run/check status (ADR-0080 §11). A profile asking for a runtime class the cluster lacks is refused, not downgraded.

### 6. Checks as pods

`checks.KubernetesExecutor` (beside `BwrapExecutor`, selected by the same registry) runs each `CheckRun` as a Pod (or a
`Job` with `backoffLimit: 0`) from the exported commit delivered as in §3, the profile toolchain and caches from §7,
the same NetworkPolicy and hardening, the log streamed back to the transcript store (ADR-0152) by the control plane
reading the pod log, and the exit code as the result. It never mounts the mirror.

### 7. Caches and toolchains

Per-profile caches (ADR-0151) and tools (ADR-0154) become per-profile PVCs (`factory-cache-<profile>`), mounted
read-only for tools and writable for caches in checks; in agent runs read-only. RWX is required to share them across
nodes; without RWX, caches degrade to `emptyDir` (slower, still correct) — recorded in the evidence header. *(Amended by ADR-0203: opt-in `--cache-mode=pvc`, the claim mounted whole at `/cache`
in check containers only — not in agent runs — and tools from the profile's image, not the claim.)*

### 8. Restart reattach

Pods are the durable state: the reconciler finds the run's pod by its deterministic name and owner, so a manager
restart reattaches (S3 kill criterion). Liveness of the run is the pod phase plus the reported events; a pod that
disappeared without an export is an `infrastructure` failure (ADR-0178). The run token outlives a manager restart
because it is validated against the AgentRun, not in-memory state.

### 9. The shim points at TCP

`mcp-shim.mjs` and the model loopback shim take a URL (`FACTORY_RUNTIME_URL`, `https://factory-runtime…`) instead of a
socket path, plus the CA/client cert paths; the socket remains the bwrap transport. One transport abstraction in the
runner, two adapters.

### 10. What stays for bwrap

`bwrap` remains the local and single-host backend (`make run-bwrap`), with the unix socket, the shared data root and
the bwrap check executor. Nothing about it changes except selection through the registry. `fake` stays for tests.

```mermaid
flowchart LR
  subgraph cp[Manager pod]
    R[Reconcilers] --> P[KubernetesProvider]
    RT[Runtime listener<br/>TLS, run token<br/>/chat/completions /mcp /run/outputs<br/>/workspace/bundle /export]
    UI[UI listener]
    M[(Data root:<br/>mirrors, transcripts)]
    RT --- M
  end
  P -- creates --> RP
  subgraph ns[Run namespace · PSA restricted · NetworkPolicy]
    RP[Runner pod<br/>init: fetch bundle<br/>main: runner + OpenCode<br/>no SA token]
    CP[Check pod]
  end
  RP -- only allowed egress --> RT
  CP -- only allowed egress --> RT
  RP -. blocked .-> X[Internet / metadata]
  RT -- provider key --> LLM[Model provider]
```

```mermaid
sequenceDiagram
  participant C as AgentRun controller
  participant K as API server
  participant P as Runner pod
  participant S as Runtime listener
  C->>K: create token Secret + Pod (owned by AgentRun)
  P->>S: GET /workspace/bundle (run token)
  S-->>P: git bundle of the start commit
  P->>S: /chat/completions, /mcp (run token)
  P->>S: POST /export (bundle)
  P-->>K: exit 0
  C->>K: observe pod Succeeded, ingest export, write status
  C->>K: delete token Secret
```

## Consequences

- The factory runs in a real cluster with runs spread across nodes and isolated by the platform's primitives; ADR-0080
  S3's kill criteria become acceptance tests.
- The runtime surface becomes network-reachable, so its allowlist and token checks carry all the weight: one route
  list for both transports, TLS by default, mTLS available.
- Workspace and export move over HTTP: more bytes through the manager, bounded by the existing limits; large
  repositories cost a bundle per run (mitigated later by a shallow/partial bundle or a cache).
- New operational prerequisites: an enforcing CNI, optionally a RuntimeClass and an RWX storage class.
- `selectProvider`/`selectCheckExecutor` switches are replaced by registries (rule 4 refactor, rule 20).

## Alternatives

- **Keep the unix socket with a node-local DaemonSet relay** — preserves one-host semantics per node but adds a
  privileged relay and still needs a shared filesystem; rejected.
- **Expose the surface on the UI listener behind auth** — violates SEC-15/16 and S0-2; rejected.
- **Runner pod per session (item)** — fewer clones, but a long-lived pod carries state and tokens across runs and
  agents; rejected for K1, may return as an optimization with a per-run exec.
- **Agent sandbox via an external service (e.g. a hosted sandbox)** — a different trust model and vendor; out of scope.
- **PVC per item / direct clone in the pod** — see §3.

## Resolved questions (2026-12-05)

1. **TLS + run token** is enough for K1; mTLS stays optional.
2. Runner and check pods live in a **dedicated run namespace** (`--run-namespace`, e.g. `factory-runs`), PSA restricted,
   one NetworkPolicy set; tenancy (ADR-0197) separates by labels there until T3 says otherwise. **Deployed (slice 5)**
   by `config/runs`: the namespace with `pod-security.kubernetes.io/enforce: restricted`, the `factory-runner`
   ServiceAccount (no Role, no token automount), the manager's Role + RoleBinding (pods, Secrets, ConfigMaps:
   get/list/create/delete; pods/log: get), `default-deny` both ways and one egress allow from the factory's pods to the
   manager's runtime port (8443) and cluster DNS — no ipBlock, so no internet and no metadata endpoint. The manager side
   is the `config/kubernetes-backend` component (the `factory-runtime` Service, TLS from Secret `factory-runtime-tls`,
   the flags); cert-manager is not a dependency, so the TLS Secret and the CA Secret `factory-runtime-ca` in the run
   namespace are the operator's. A periodic **orphan reaper** removes the backend's pods/Secrets/ConfigMaps whose
   AgentRun, CheckRun or Discussion (by UID) is gone; anything with a live or unknown owner is kept.
3. NetworkPolicy enforcement is an **operator assertion** (`--assert-networkpolicy-enforced`, required to start the
   kubernetes backend) **and checked by every pod** (the network canary, §5). The kind acceptance cluster
   (`kind-rtbench`) runs kindnet, which enforces NetworkPolicy through nftables + NFQUEUE (kube-network-policies) —
   proven by the in-cluster suite — but programs it about 1–2.4 s after a pod starts; the canary waits that out. The
   factory's pods need **no DNS**: egress is the runtime listener's port only, reached by ClusterIP under a
   `hostAliases` name. Production should use a CNI that programs policy before the pod starts (Calico, Cilium; on EKS
   the VPC CNI's network policy agent or Calico).
4. Without an RWX storage class (on EKS: EFS), caches **degrade to `emptyDir`**, recorded in the evidence.
5. Open (decided with the release process).
6. Settled by ADR-0198: gVisor for every workload.
7. **Discussion sessions** (ADR-0191) are in scope: a warm discussion runs as a pod in the run namespace like a runner
   (read-only checkout, discussion-scoped token). **Turns reach it through the runtime listener, pulled by the pod**
   (egress only; no `pods/attach`, decided in K1 slice 4): `GET /discussion/turns?after=<n>` long-polls the next
   control line (turn or close; asking again with the same `n` returns the same line, so a turn is never lost or run
   twice; `410` when the session closed) and `POST /discussion/events {from, messages}` appends the host's protocol
   lines in sequence (idempotent on retry; bounded: 8 MiB per batch, 4 MiB per line, 16 MiB unread). On the manager
   side a `discussion.Relay` per discussion turns these into the host's stdin/stdout for the unchanged `StreamHost`, so
   the `Sessions` port, the UI routes, the SSE stream, the Discussion controller and the record (reported only, rule 14)
   are unchanged; in the data plane one turn-channel abstraction has a stdio adapter (bwrap) and an HTTP adapter (pod).
   A restarted control plane **recovers** running discussion pods as Ready sessions (token re-adopted with its
   remaining lifetime and audience; the relay adopts the pod's sequence numbers, so the pod never sees a turn twice)
   and leaves them running on a graceful stop; the idle timeout and `--max-discussions` apply to recovered sessions.
   **Recovery semantics:** a turn the previous control plane sent but never got answered is recorded as failed
   (`control plane restarted`), so the console never shows it pending; a discussion pod that is not running (ended,
   being deleted) or whose token cannot be re-adopted is **reaped** (pod, Secret, ConfigMap, files) with a
   `HostReaped` Warning on its Discussion; a Recover error is logged and leaves the rest to the orphan reaper. A pod
   that ended, vanished or cannot start fails the session with the reason. Close deletes the pod, Secret, job ConfigMap
   and files. The discussion's config (agent, skills, inputs) is written by a second init step into the session, which
   the runner mounts **read-only** — only OpenCode's state directory (`.opencode-state`) and `/tmp` are writable. The
   long poll is bounded by the server (25 s), never by the pod.
8. Slice 1 settled the listener's flags: `--runtime-listen`, `--runtime-tls-cert`, `--runtime-tls-key`,
   `--runtime-client-ca` (optional mTLS), `--runtime-insecure` (env `FACTORY_RUNTIME_*`).

9. **Cleanup without cross-namespace owner references** (K1 slice 2): the run namespace differs from the AgentRun's,
   so the runner pod, its token Secret and its job ConfigMap carry run/UID/item/namespace labels and are removed by the
   AgentRun's existing cleanup finalizer (`RunReclaimer`), which holds the AgentRun until the pod is gone; the token
   Secret is deleted (and the token revoked by the controller) as soon as the run's result is accepted.
10. **Report channel** (K1 slice 2): the runner **posts** its events (`POST /run/events`, batched, bounded, append-only
    and idempotent by `seq`) and its result (`POST /run/result`, once: same bytes 200, different 409; bounded) to
    run-token-scoped routes on the runtime listener, in the shared allowlist and never on the UI listener. The control
    plane enforces the order export → result → end: a result that says it exported is refused (412) until the export is
    stored, and nothing is accepted after the result — **the result seals the export**: no upload after it, and a
    result that states `"export": "none"` has no export even if a bundle was uploaded. The result is untrusted input (parsed like bwrap's
    `result.json`); the events stay reported (rule 14). The pod log is diagnostics only (a bounded tail in an
    infrastructure failure). The workload in the pod can post as the runner — the same trust domain as bwrap, where it
    can write the run directory; the token only bounds *which run* it speaks for. A terminal pod without an accepted
    result is `infrastructure` after a bounded grace (`backend.DefaultTerminalGrace`, 30 s), a vanished one at once, and a backend API error backs off
    with a Warning instead of failing the run (ADR-0178: never stall).
11. **Token durability and trust root** (K1 slice 2): §8's "validated against the AgentRun" is implemented by
    re-adopting the token from the run's token Secret on reattach (an `Adopter` port on the issuer) for its
    **remaining** lifetime only (issued-at/expires-at annotations on the Secret; an expired token is not revived).
    The trust root is the run namespace's Secrets: **only the manager may write Secrets there**.
12. **The run namespace's RBAC** (K1 slices 2, 5): no longer generated. The manager's rights in the run namespace are
    the Role in `config/runs`, applied with the run namespace (an overlay setting `namespace:` serves another one — every
    object there belongs to it), so the `--run-namespace` restriction is **lifted**; the generated ClusterRole grants no
    pod right and no Secret write.

13. **Checks as pods** (K1 slice 3, §6/§7): `checks.KubernetesExecutor` runs one Pod per CheckRun (`<check>-check`)
    from the same `PodSite` as runner pods (hardening, token Secret, adoption, cleanup by labels + a CheckRun finalizer
    with a `ReclaimFailed` Warning while the pod lingers). It is a **poller**: the CheckRun controller requeues every 2 s
    while the check runs, so no reconcile worker is held for a check; the log follower lives in the executor between
    polls and a restart reattaches. The candidate commit reaches the pod as a workspace bundle fetched by the init
    container with a single-use **check token** (Q14); the check container gets **no token**. Until the NetworkPolicy
    slice a profile asking for network other than `none` is **refused**. A pod pending longer than
    `checks.DefaultStartTimeout` (10 min, measured from the pod's creation) is an infrastructure failure. Declared tools
    come from the **profile's image** (ADR-0199); a profile without an image reports them not provisioned. **Regression
    against ADR-0151 (deferred):** caches are per-pod `emptyDir`s, so the per-profile cache sharing ADR-0151 gives checks
    under bwrap does not exist on kubernetes — every check starts cold (stated in the evidence: `emptyDir, not shared`);
    restoring it needs an RWX storage class (EFS on EKS) and a per-profile PVC — done by K4 (ADR-0203). The pod log is the check's
    evidence and live log (factory-observed); the exit code is the verdict.
14. **Token audiences** (K1 slices 3–4): every token carries an audience (`tokens.Audience`: `run`, `check`, `chat`,
    `explain`, `discussion`; typed constants, a new one is added to the route matrix, never a switch). A token
    **without an audience admits no route** (fails closed). The shared mux guards each route by
    `services.RouteAudiences` — unknown token 401, wrong audience 403, before the handler — and **refuses to build
    without the verifier**; every route in `services.Routes` must have an entry (tested).

    | Route | run | check | chat | explain | discussion |
    |---|---|---|---|---|---|
    | `/v1/chat/completions`, `/chat/completions` (model proxy) | ✓ | 403 | ✓ | ✓ | ✓ |
    | `/mcp` | ✓ | 403 | 403 | 403 | ✓ |
    | `/run/outputs`, `/run/events`, `/run/result`, `/export` | ✓ | 403 | 403 | 403 | 403 |
    | `/workspace/bundle` | ✓ | ✓ (single use) | 403 | 403 | ✓ |
    | `/discussion/turns`, `/discussion/events` | 403 | 403 | 403 | 403 | ✓ |

    A check token is **single use**: revoked as soon as its bundle was served, and its Secret deleted (with the token
    revoked again) once the init container succeeded, so a restart cannot re-adopt it. A token Secret records its
    audience; adoption keeps it.

15. **The manager image and the in-cluster deployment are K1's closing criterion.** The manager runs git (the
    workspace bundles, the export ingest, the mirrors) and node (the Mermaid helper, ADR-0160), so its image is the
    `node:24-bookworm-slim` pinned by digest plus `git` instead of `distroless/nodejs` (amends ADR-0160 §6), hardened in
    the Deployment (non-root uid 65532, read-only root filesystem, all capabilities dropped, no privilege escalation);
    it never runs workload code (rule 18). Follow-up: an image scan when CI builds images.
    K1 is done when the real-cluster suite passes with the manager **deployed in the cluster under its own
    ServiceAccount** (config/kind = config/default + config/kubernetes-backend; config/runs' Role) — no cluster-admin in
    the factory's path. The runtime listener is `:9443` (the metrics endpoint holds `:8443`). The out-of-cluster dev
    mode of slice 5 was dropped: it needed a host allow in the run namespace's policy.
    The manager's root filesystem is read-only, so it needs a writable `/tmp` (`emptyDir`): without it every git
    operation that needs a temp file — a clone, a bundle, an ingest — fails with "read-only file system". `HOME` is the
    persistent data root (`/var/lib/factory`), not the image's `/tmp`, so any `~/…` path resolves under it.
    The definitions no longer name a `local.path`: a repository is always cloned from `git.url` (the factory pulls from
    origin and owns the checkout), because a path on a machine is neither portable to a cluster nor meaningful there.

## Original open questions


1. Is mTLS required (not optional) in K1, or is TLS + run token enough until auth lands?
2. Runner/check pods in the item's namespace or a dedicated run namespace (simpler NetworkPolicy and PSA)?
3. Should the manager probe NetworkPolicy enforcement at startup (a canary pod) instead of an operator assertion flag?
4. Caches without RWX: accept `emptyDir` degradation, or require RWX for the `kubernetes` backend?
5. Should the data-plane image be built and versioned with the manager (one release), or pinned by the profile?
6. Is a gVisor/Kata `runtimeClassName` required for profiles that run untrusted builds, or always optional?

## Milestone

**K1 — Kubernetes data-plane backend:** the runtime listener over TLS (same allowlist as the socket, tested), a
`kubernetes` provider and check executor selected through registries, a runner pod per run and a pod per check
(deterministic names, owner references), workspace delivery by an init container from a control-plane bundle endpoint,
export upload over the surface, NetworkPolicy egress to the runtime listener only, metadata blocked, PSA restricted,
no ServiceAccount token, typed `SandboxProfile` resources/runtimeClassName, per-profile cache PVCs, reattach after a
restart, the shims on a URL; acceptance tests on a kind cluster with an enforcing CNI (ADR-0080 S3 kill criteria).
