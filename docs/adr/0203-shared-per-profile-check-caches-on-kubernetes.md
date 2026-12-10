# ADR-0203: Shared per-profile check caches on the kubernetes backend

- **Status:** Accepted (2026-12-07, implemented by K4); §4 amended by ADR-0205
- **Date:** 2026-12-07
- **Amends:** ADR-0187 §7 (caches and toolchains as per-profile PVCs) and Resolved questions 4 and 13 (per-pod `emptyDir`)
- **Builds on:** ADR-0151 (profile caches shared by the profile's sandboxes), ADR-0154, ADR-0199 (tools from the
  profile's image), ADR-0187 (run namespace, check pods), rules 13, 18, 22

## Context

On the `kubernetes` backend every check pod gets its profile's caches (`SandboxProfile.spec.caches [{name, env}]`) as
per-pod `emptyDir`s, so every check starts cold. On kind a `make build` check took ~11 min: 4.7 min re-downloading
and compiling controller-gen, 4 min compiling every dependency for `go vet`, and parallel checks (`build`,
`focused-tests`) repeat the same work. ADR-0187 §7 already decided "per-profile PVCs `factory-cache-<profile>`" and
deferred it. This ADR fixes the concrete shape.

## Decision

1. **One claim per profile, created on demand.** `checks.CacheClaims` ensures `factory-cache-<profile>` in the run
   namespace before the check pod is created (get, else create; idempotent), labelled
   `app.kubernetes.io/managed-by: software-factory` and `factory.ai-dlc.io/cache-profile: <profile>`, **without an
   owner reference** (it outlives every check and must not be garbage-collected with one). The factory **never deletes**
   a claim; clearing a cache is an operator action (`kubectl delete pvc`). The storage class, access mode and size are
   flags: `--cache-storage-class` (empty: the cluster default), `--cache-access-mode` (`ReadWriteMany` default,
   `ReadWriteOnce` for a single-node cluster), `--cache-size` (default `20Gi`).
2. **Opt-in.** `--cache-mode=emptyDir|pvc`, default `emptyDir` (unchanged behaviour): a cluster without a provisioner
   for the requested mode would otherwise leave every check pod pending until its start timeout. The kind overlay sets
   `pvc`, `ReadWriteOnce`, class `standard` (local-path, one node). A multi-node cluster needs `ReadWriteMany` (EFS on
   EKS); `ReadWriteOnce` there pins all checks of a profile to the node that first mounted the claim.
3. **Mounted whole, writable, in the check container only.** The claim is mounted at `/cache`; each declared cache's
   env var points at `/cache/<name>` and the tool creates the directory itself (no `subPath`: a kubelet-created subPath
   directory is root-owned on hostPath-like provisioners and unwritable by the pod's non-root user). The init container
   never mounts it.
4. **Agent runs do not mount it** (amends §7 "in agent runs read-only"): runs need no build cache, and not mounting is
   strictly narrower than read-only. Discussions likewise.
5. **Tools are not on the claim** (amends §7 "read-only for tools"): on kubernetes declared tools come from the
   profile's image (ADR-0199), so no toolchain cache is mounted.
6. **Degrade, never fail.** If the claim cannot be used — a create/get error, a claim being deleted, a claim of that name
   not labelled as the profile's cache, or a lost volume — the check runs on per-pod `emptyDir` caches. The evidence
   header states which: `go-build→GOCACHE (pvc factory-cache-go-build, shared)`, `(emptyDir, not shared)` or
   `(emptyDir, not shared: shared cache unavailable: <reason>)`; after a manager restart it is derived from the pod.
   A claim that never binds (no provisioner) is not detected up front: the pod stays pending and the check fails as
   `infrastructure` at the start timeout, like any unschedulable pod.
7. **Concurrency.** Checks of one profile write the claim concurrently. Only caches that are safe for concurrent
   writers may be declared on a profile (Go's module and build caches, npm's cache are); the profile's declaration is
   the operator's assertion, as under bwrap (ADR-0151).
8. **Trust model.** A writable cache shared by every check of the same profile is the trust model ADR-0151 accepted for
   bwrap: a check can poison the cache for later checks of its profile. It is **never shared across profiles** (one
   claim per profile name) **nor across namespaces** (a claim lives in the run namespace only), never mounted in agent
   runs, and the checks' verdicts remain the factory's own exit codes.
9. **RBAC.** The run namespace's Role (`config/runs/role.yaml`) grants `get` and `create` on `persistentvolumeclaims`,
   never `delete`.

## Consequences

- The second and later checks of a profile reuse the module and build caches; the first is as slow as before.
- Cache growth is unbounded within the claim's size; a full claim fails builds until an operator clears it.
- A namespace-wide cache per profile is a deliberate, stated weakening against per-pod `emptyDir`, matching bwrap.

## Alternatives

- **subPath per cache** — rejected: root-owned subPath directories on local-path.
- **A claim per cache** — more objects, no isolation gain (same trust boundary: the profile).
- **Default `pvc`** — rejected: a cluster without RWX would stall checks until the start timeout.
