# ADR-0198: Sandbox runtime classes — gVisor now, Kata as a registered class, never downgraded

- **Status:** Accepted (2026-12-06, implemented by K2)
- **Date:** 2026-12-05
- **Amends:** ADR-0187 §5 (resources and runtime class) and settles its open question 6
- **Builds on:** ADR-0019 (sandbox runtimes), ADR-0080 (the runtime boundary, §11 effective-versus-declared isolation,
  S3), ADR-0116 (`SandboxProfile`), ADR-0151 (checks can build), ADR-0154 (profile toolchains), ADR-0191 (discussion
  sessions), rules 4, 18, 19, 22

## Context

The only real sandbox is `bwrap` (`controlplane/internal/backend/bwrap.go`): user namespaces, `--unshare-pid`,
`--unshare-net`, read-only binds of the host's `/usr`, `/lib`, `/etc/ssl`. It shares the host kernel, needs user
namespaces inside the manager's container, and works on one host only. ADR-0187 (K1) moves runs and checks into pods and
leaves `runtimeClassName` as an optional profile field without saying which runtime the factory expects, or for which
workloads.

The factory starts four kinds of sandboxed work. They behave differently:

| Workload | Path today | Shape | Sensitive to |
|---|---|---|---|
| Agent runs (steps, fan-out branches, Unit attempts) | `backend.Provider` → `runner.ts` + OpenCode | minutes; bound by model latency; light CPU, read/grep/edit, git diff/bundle; no network | memory per sandbox (parallel branches), startup times many runs per item |
| Readiness checks | `checks.BwrapExecutor` | `go build/test`, `npm ci`: syscall-, fork- and file-I/O-heavy, writable caches, network per profile | syscall and filesystem throughput; this is where workload code runs |
| Toolchain provisioning | `backend/toolchain.go` | rare `go install`/commands writing the profile cache | network, I/O |
| Discussion sessions | `backend/discussion.go` | warm, read-only, seconds per turn after warm-up | warm-up once |

Two container runtimes integrate with Kubernetes through a `RuntimeClass` and fit the resource model with no new
factory code path: **gVisor** (`runsc`, a user-space kernel intercepting syscalls) and **Kata Containers** (a
lightweight VM per pod). Their trade-offs (published figures, to be confirmed by the benchmark below):

| | gVisor | Kata Containers |
|---|---|---|
| Boundary | user-space kernel; small host syscall surface | hardware virtualization; own guest kernel |
| Sandbox start | ~0.1–0.3 s | ~0.5–2 s (QEMU), ~0.15–0.5 s (Cloud Hypervisor/Firecracker, templating) |
| Memory overhead per pod | tens of MB | ~100–200 MB+ |
| CPU-bound work | near native | near native |
| Syscall/file I/O (builds) | noticeably slower (often 1.5–3×) | near native (virtio-fs for shared volumes) |
| Node requirements | any Linux node | `/dev/kvm`: bare metal or nested virtualization |
| kind (our acceptance clusters) | simple: `runsc` + a containerd handler | hard: KVM passthrough into the node container |
| Managed | GKE Sandbox | AKS Pod Sandboxing, OpenShift sandboxed containers |

Boot time is not the dominant cost. A run already pays node + OpenCode start; in a cluster, scheduling, image pull and
the init container's bundle fetch (ADR-0187 §3) dominate. Builds' throughput is the risk.

## Decision

### 1. Runtimes are registered isolation classes, chosen per `SandboxProfile`

`SandboxProfile.spec.isolation` (typed, optional) replaces the bare `runtimeClassName` of ADR-0187 §5:

```yaml
spec:
  isolation:
    class: gvisor          # gvisor | kata | runc (runc only with acceptWeakerIsolation)
    runtimeClassName: ""   # optional override of the cluster's RuntimeClass name for the class
```

The `kubernetes` backend resolves `class` through a registry (`isolation.Class`: name, default RuntimeClass name,
strength rank, the evidence label) — no `switch` on the class (rule 4). The manager maps class → RuntimeClass name by
flag (`--runtime-class=gvisor=gvisor,kata=kata-clh`), so a cluster's naming is deployment configuration, not a
definition. The RuntimeClass must exist and be listed at startup; the manager logs the classes it can serve.

### 2. gVisor for every workload now; Kata stays a registered class

- **Every workload defaults to `gvisor`**: agent runs, fan-out branches, discussion sessions, checks and toolchain
  provisioning. A profile without `isolation` gets `gvisor`.
- **`kata` is registered and selectable** by a profile, but no shipped profile declares it. It becomes a default only
  through a new decision backed by a benchmark on the target hardware (§6).
- The reasons (§6): on the measured hardware gVisor starts like `runc`, costs a fraction of Kata's memory per pod, and is
  not slower than Kata for builds; it runs on any node, needs no KVM, and works on kind for the acceptance suite.

### 3. The target is EKS

The production cluster is expected to be **AWS EKS**. gVisor there needs `runsc` and its containerd handler on the run
nodes: a managed node group with a launch template (user data) or a custom AMI, or a privileged installer DaemonSet
limited to labelled run nodes; **Fargate is excluded** (no custom runtime). Run and check pods select those nodes
(`nodeSelector`/taint on the run node group, set by the backend, not by the profile). Kata on EKS would need
bare-metal instances, or instance types with nested virtualization where AWS offers it, in a separate node group;
that is out of scope until a profile needs it.

### 4. Never downgraded, always recorded

A profile asking for a class the cluster cannot serve is **refused**: the AgentRun/CheckRun fails with
`failureClass: infrastructure` and a readable reason naming the class (ADR-0178), never run under a weaker runtime.
`runc` is allowed only with `acceptWeakerIsolation: true` (as for `network: open`, ADR-0151). The effective class and
RuntimeClass are recorded in `AgentRun.status`/`CheckRun.status` (`isolation {class, runtimeClass}`) and in the check
evidence header (ADR-0080 §11), and shown in the run inspector.

### 5. bwrap

`bwrap` stays the single-host development backend until K1 runs on kind with gVisor; its retirement (and the
replacement of `make run-bwrap` by a kind-based dev loop) is a separate decision once the benchmark and K1 hold. bwrap
records its isolation as class `bwrap` so evidence stays comparable.

### 6. Startup is handled by the design, not by the runtime

- The data-plane image is pre-pulled on run nodes (a DaemonSet or the node image), pinned by digest.
- The bundle fetch (ADR-0187 §3) is shallow where the run allows it.
- A warm pool of pre-started runner pods is a **seam only** (rule 13), justified by the benchmark if at all.

### 7. The benchmark and how it is repeated

The harness in `tools/bench/runtime/` (a kind cluster with `runc`, `gvisor` and `kata-clh` RuntimeClasses; scenarios
for start, an agent run's file/git work without the model, a Go build, an offline `npm ci`, and 8 concurrent pods)
measured the runtimes on a developer machine (WSL2, Kata nested). Results are under *Benchmark results*. The numbers
are hardware-specific: before `kata` becomes a default for any profile, the harness runs on an EKS run node group with
the candidate instance types.

```mermaid
flowchart LR
  SP[SandboxProfile.spec.isolation.class] --> REG[isolation class registry]
  FLAG[--runtime-class mapping] --> REG
  REG -->|RuntimeClass exists| POD[Runner / check pod<br/>runtimeClassName]
  REG -->|missing| REF[Refused: infrastructure failure<br/>readable reason]
  POD --> ST[status.isolation + evidence header]
```

## Benchmark results (2026-12-05)

`tools/bench/runtime/` on one developer machine (WSL2, 24 cores; Kata nested); median of 5 runs, slowdown against
`runc`. Full report: `tools/bench/runtime/results/results-summary.md`.

| | runc | gVisor | Kata (Cloud Hypervisor) |
|---|---|---|---|
| Pod created → process finished | 2.1 s | 1.4× | 3.1× |
| 8 pods created → all running | 3.1 s | 1.0× | 1.8× |
| Agent-like file/git work, incl. pod start | 2.7 s | 1.7× | 4.9× |
| `go build ./...`, cold cache | 71 s | 1.7× | 1.4× |
| `go build ./...`, one-file change | 2.7 s | 2.3× | 3.2× |
| `npm ci` offline | 16–17 s | 1.7–1.8× | 1.2–1.5× |
| Memory per idle pod | ~5 MB | ~23 MB | ~260 MB |

Reading: gVisor starts like `runc` and costs ~10× less memory per pod than Kata; builds run ~1.7–2.3× slower than
`runc` under gVisor and Kata is only modestly faster on cold builds (slower on incremental work, where virtio-fs
dominates). One of five gVisor Go builds failed; two reruns passed (123/119 s), so it is treated as a flake to watch on EKS. The figures are
hardware-specific (nested Kata is a worst case); re-run on the EKS run node group before revisiting §2.

## Further research

- **Docker VMM** (GA 2026-12-01, Docker Desktop 4.101, <https://www.docker.com/blog/announcing-docker-vmm-ga/>): Docker's
  own VMM under Docker Desktop on macOS/Windows/Linux, with faster bind-mount and container-disk I/O (small files 2–6×,
  search 2.6–19×) and memory returned after jobs; Docker Sandboxes run on the same technology. It is a Desktop
  backend, not a Kubernetes RuntimeClass, so it does not change §2 for EKS. Worth checking for (a) the **local dev
  loop** — the benchmark host is WSL2, whose file sharing is exactly what it speeds up — and (b) whether Docker
  Sandboxes become a usable isolation class for agent runs (a separate trust model and vendor, as ADR-0187 notes for
  hosted sandboxes).

## Consequences

- Every sandbox gets a much smaller host-kernel exposure than bwrap at container-like startup and low memory, so
  fan-out stays dense.
- Builds pay gVisor's syscall/I/O overhead (about 1.6–2× `runc` here); checks are the place to revisit with Kata on
  target hardware.
- Operators need `runsc` on EKS run nodes (launch template or AMI); no KVM, no bare metal.
- `SandboxProfile` gains a typed `isolation` field (CRD change, the manifests repository's profiles updated, ADR-0195).
- The acceptance suite covers `gvisor` on kind; `kata` is covered by a registry test (selection, refusal), not run.

## Alternatives

- **Kata for checks now** — a VM boundary where workload code runs, but on the measured hardware no faster than gVisor
  for builds, ~6× the memory per pod, and on EKS it needs bare metal or nested-virtualization instances; deferred,
  kept selectable.
- **Kata everywhere** — strongest boundary, but VM overhead per fan-out branch, KVM on every node, and hard on kind.
- **Keep bwrap in pods** — needs user namespaces in pods (usually denied), shares the host kernel; rejected.
- **Firecracker/microVM service outside Kubernetes** — a second scheduler and lifecycle beside the resource model
  (rule 22's spirit); rejected.
- **Runtime chosen per workload kind by flag** — hides an isolation decision from the reviewed definitions; rejected in
  favour of the profile.

## Implementation notes (K2, 2026-12-06)

- **Shape.** `SandboxProfile.spec.isolation {class, runtimeClassName?}` (typed object; the earlier free-text
  `isolation: container` string is gone — the manifests repository's profiles change with the vendored CRD schema).
  Classes are a registry in `internal/isolation` (`gvisor` default RuntimeClass `gvisor`, strength 2; `kata` → `kata`,
  3; `runc` → the cluster's default runtime, 1, needs `acceptWeakerIsolation`); `bwrap` is the recorded class of the
  bwrap backend, not selectable on kubernetes.
- **Mapping and listing.** `--runtime-class=gvisor=gvisor[,kata=kata-clh]` (an unknown class or a malformed pair stops
  the manager at startup); the manager lists the cluster's RuntimeClasses at startup (`get`/`list` on
  `runtimeclasses`) and logs the classes it can serve.
- **Resolution** happens before anything is created, through `PodSite.Isolate` for runner, check and discussion pods:
  `runtimeClassName` and a `factory.ai-dlc.io/isolation-class` label on the pod (a reattached run reports it). A
  refusal is `isolation.ErrRefused` wrapped with `runtime.ErrInfrastructure`: the AgentRun fails with reason
  `InfrastructureFailure`, the CheckRun with `failureClass: infrastructure`, the discussion session `Failed` — each
  message names the class and the missing RuntimeClass.
- **Recorded** in `AgentRun.status.isolation` / `CheckRun.status.isolation` (`{class, runtimeClass}`), in the check
  evidence header (`=== sandbox isolation: gvisor (RuntimeClass gvisor) ===`; bwrap: `bwrap`), and in the run
  inspector (the UI API's `RunSummary.isolation`).
- **Proven on kind** (`kind-rtbench`, runsc): runner and check pods run under `gvisor` by default — inside them
  `uname -r` is `4.19.0-gvisor`; a profile asking for `kata` with no mapped RuntimeClass is refused with no pod created.
  Under gVisor the network canary still passes (kindnet; 1.4–3.4 s).
- **Not done (ask before adding):** the run node group's `nodeSelector`/toleration that §3 assigns to the backend — no
  scheduling knob was added; on a cluster where only some nodes have runsc, pods land elsewhere and fail to start
  (an infrastructure failure, not a downgrade). Kata is covered by the registry tests only, as §Consequences says.

## Upgrade note (breaking `isolation` field)

`SandboxProfile.spec.isolation` changed from a free-text string (`container`) to an object (`{class, runtimeClassName?}`).
The API server does not re-validate stored objects, so an old profile is returned unchanged and the typed client
cannot decode it: runs and checks using it fail as `infrastructure` (closed, never downgraded) until it is re-applied.
Upgrade order: apply the new CRDs, then re-apply the manifests repository's overlay with `isolation: {class: gvisor}`
on every profile (ADR-0195). `v1alpha1`, so no conversion webhook.

## Deferred

- **Run node-group selector (§3).** Not built in K2. Until it is, every node that can schedule run pods needs `runsc`,
  or the cluster's `RuntimeClass.scheduling` (`nodeSelector`/`tolerations`) carries the node selection — which keeps
  scheduling out of the factory and is the preferred route on EKS.
- **Canary exemptions are kind-only.** `--network-canary-exempt=apiserver` exists because kindnet does not police
  node-bound traffic; it must never be set on EKS (the VPC CNI policy agent enforces egress to the API endpoint).

## Milestone

**K2 — Sandbox runtime classes (after K1):** typed `SandboxProfile.spec.isolation`, the isolation class registry and
`--runtime-class` mapping, refusal of an unavailable class as an infrastructure failure, `status.isolation` on runs and
checks and in the evidence header, gVisor on kind in the acceptance suite, `runsc` on an EKS run node group (launch template), the benchmark
results recorded in this ADR.
