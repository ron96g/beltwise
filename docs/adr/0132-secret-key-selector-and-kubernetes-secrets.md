# ADR-0132: secretRef is a SecretKeySelector resolved from a Kubernetes Secret

- **Status:** Accepted
- **Date:** 2026-11-30
- **Supersedes:** ADR-0015 (secrets are referenced, never stored)
- **Extends:** ADR-0115 (definition CRDs), ADR-0116 (model providers), ADR-0120 (real upstream and remote clone)

## Context

ADR-0015 made a resource hold only `secretRef: { name }` and resolve the value through a `SecretResolver`, with
environment variables as the MVP adapter and a promised `.env` file. v2 runs in a cluster (rule 22), but its only
adapter was `source.EnvSecretResolver` (`FACTORY_SECRET_<NAME>`), `.env` was never implemented, and a bare name cannot
select one key of a Kubernetes Secret. Three narrow `SecretResolver` ports (source, proxy, workspace) each took a bare
name, and the referencing resource's namespace was lost on the way.

## Decision

### 1. `secretRef` is `{ name, key }`

Every `secretRef` in `factory.ai-dlc.io/v1alpha1` (`Source.spec.connection`, `Repository.spec.git`,
`ModelProvider.spec`) is a typed `SecretKeySelector { name, key }`, like corev1 `secretKeyRef`. **Both are required**
(`MinLength=1`), so the API server rejects a ref without a key. There is **no namespace field**: the Secret is read
from the **namespace of the referencing resource** — no cross-namespace references. Conventional keys: `token` for
connector/git/MCP tokens (`github`, `jira`, `copilot`), `api-key` for model provider keys.

### 2. Ports take a typed ref

The consumer ports keep their one-method shape (ISP) and take `secret.Ref { Namespace, Name, Key }` instead of a bare
name: `Secret(ctx, ref) (string, error)`. The resolver that maps a CR to the core type (`source.K8sResolver`,
`repository.K8sResolver`, `modelprovider.K8sResolver`) fills `Namespace` from the CR's `metadata.namespace`; every
adapter validates name and key with a clear error before reading (a ref may come from a stale definition).

### 3. Adapters (wired only in `cmd/main.go`)

- **`secret.K8sResolver`** (primary): reads the Secret through the manager's **uncached** API reader, so the control
  plane needs only `get` on core `secrets` (no list/watch, no cache of every Secret). It returns `data[key]`; a missing
  Secret keeps the API `NotFound`; a missing key is a plain error naming the Secret and key, never a value.
- **`secret.EnvResolver`** (local development): the variable `FACTORY_SECRET_<NAME>_<KEY>` (uppercased, every
  non-alphanumeric → `_`; `github`/`token` → `FACTORY_SECRET_GITHUB_TOKEN`), then an optional dotenv file
  (`--env-file`, **empty by default** — no file is read unless one is passed, so a stray `.env` baked into an image can
  never supply a secret; for local development pass `--env-file=.env`, which `make run` does when `controlplane/.env`
  exists; an explicitly named but absent file is skipped). The file **never overrides** the real process environment.
  The namespace is ignored.
- **`secret.Chain`**: the Kubernetes Secret first, falling back to env/.env **only when the Secret is NotFound** — a
  missing key, forbidden or an unreachable API server is returned as is, so a misconfigured Secret is never masked.

### 4. RBAC

A kubebuilder marker grants `get` on core `secrets` only.

### 5. Unchanged from ADR-0015

Values never enter a resource, event, artifact, transcript, log, prompt or runtime; agents never receive secrets. The
Go control plane has no value-registering redactor yet (only the outbox's bearer-token mask); the resolver never logs
or returns a value in an error, and registering resolved values with a redactor stays a seam.

## Consequences

- Definitions change shape (`key` is required): every authored definition carries it, and a CR without it is rejected.
- In a cluster, operators create ordinary Secrets (`kubectl create secret generic github --from-literal=token=…`)
  in the factory's namespace; locally, `controlplane/.env` (gitignored, see `controlplane/.env.example`) is enough.
- `source.EnvSecretResolver` is removed; one shared `secret` package backs all three ports.

## Alternatives considered

- **Keep `{ name }` and map one Secret per value**: cannot select a key, unlike every Kubernetes API. Rejected.
- **Cross-namespace refs (`namespace` field)**: lets a resource read another tenant's Secret. Rejected.
- **Cached client**: needs list/watch on every Secret in the namespace and caches values in memory. Rejected.
- **Fall back to env on every error**: masks a wrong key or a forbidden read behind a stale local value. Rejected.

## Amendment (2026-11-30, M24 review)

- `--env-file` defaults to empty (see §3); `.env.example` documents the local-dev variables.
- git's scrubbed environment (`internal/gitx`) passes the operator's proxy variables (`HTTPS_PROXY`, `HTTP_PROXY`,
  `NO_PROXY`, `ALL_PROXY` and their lower-case forms) so a clone or fetch can reach a remote from behind a corporate
  proxy. They are operator-set network routing, never workload-controlled; nothing else is inherited, and
  `GIT_ALLOW_PROTOCOL=https:ssh:file` limits git to those transports (ADR-0134).
