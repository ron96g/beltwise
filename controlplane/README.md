# Control plane (Go, kubebuilder)

The Go control plane: CRD types, reconcilers, webhooks, and the services the data plane calls (model proxy, tool
surface). See `../docs/architecture.md` and `../docs/adr/0099-two-plane-architecture-v2.md`.

This is a [kubebuilder](https://book.kubebuilder.io/) project (go/v4). Scaffold APIs and webhooks with `kubebuilder`;
edit the types and controllers; generate the manifests.

## Commands

```sh
make generate     # DeepCopy methods
make manifests    # CRDs (config/crd/bases) and RBAC (config/rbac)
make build        # build the manager
make vet
make test         # envtest + unit/acceptance tests (downloads envtest assets)
make run          # run the manager against the current kubeconfig
make install      # install the CRDs into the cluster
make deploy IMG=<registry>/control-plane:tag
```

Add a kind: `kubebuilder create api --group factory --version v1alpha1 --kind <Kind> --resource --controller`.
Add a webhook: `kubebuilder create webhook --group factory --version v1alpha1 --kind <Kind> --defaulting --programmatic-validation`.

## Layout

```
api/v1alpha1/           CRD types (source of truth for the schema) + zz_generated.deepcopy.go
internal/controller/    reconcilers + the envtest suite
internal/runtime/       the control plane's side of the data-plane boundary (the ports; the fake is tests-only)
cmd/main.go             the composition root (the only place that wires concrete implementations)
config/                 kustomize: crd/bases, rbac, manager, samples, webhook, default
hack/                   boilerplate
```

## Rules that bite here

- Only controllers write `status` (via the status subresource); the data plane reports (AGENTS.md rules 5, 19).
- Reconcilers are level-triggered and idempotent; no in-process waiting for a human (rule 6).
- Cross-process coordination uses `Lease`, not a bespoke lock (ADR-0099 §2).
- The fake data plane in `internal/runtime/fake.go` is for tests only; never wire it in a real deployment.

See `AGENTS.md` (repository root) for the binding rules and `../acceptance/criteria.yaml` for what must be proven.
