---
name: add-resource-kind
description: >-
  Checklist for adding a new CRD kind in beltwise (definition or runtime, e.g. Conversation, Squad, ToolServer).
  Uses the kubebuilder workflow: create api, Go types + markers, controller-gen, controller, webhook, envtest, glossary, ADR.
---

# Add a resource kind (AGENTS.md rules 5, 10; ADR-0099, inherited ADR-0002)

A kind is a Go type in `controlplane/api/v1alpha1/`, a generated CRD under `controlplane/config/crd/bases/`, a
controller in `controlplane/internal/controller/`, and — if it has invariants the schema cannot express — a webhook.
Follow the [kubebuilder book](https://book.kubebuilder.io/): scaffold with `kubebuilder`, edit the types, generate.

## Steps

1. **Decide definition vs runtime.**
   - *Definition* (authored in Git, `spec` from humans): Agent, Skill, Workflow, ArtifactType, Source, Repository,
     ModelProvider, SandboxProfile, KnowledgeSource, ToolServer.
   - *Runtime* (created by the system, `status` by controllers): WorkItem, AgentRun, Workspace, CheckRun, Clarification,
     Approval, OutboxMessage, Conversation, Event, …
2. **Scaffold** (from `controlplane/`):
   ```sh
   kubebuilder create api --group factory --version v1alpha1 --kind <Kind> --resource --controller
   ```
   This creates `api/v1alpha1/<kind>_types.go`, `internal/controller/<kind>_controller.go`, a sample under
   `config/samples/`, and registers the controller in `cmd/main.go`.
3. **Define the types** in `api/v1alpha1/<kind>_types.go`:
   - `<Kind>Spec` and `<Kind>Status`; the envelope (`TypeMeta`/`ObjectMeta`/`Spec`/`Status`) is already scaffolded.
   - Markers for validation and CEL: `+kubebuilder:validation:Minimum`, `…:Pattern`, `…:MaxItems`,
     `+kubebuilder:validation:XValidation:rule="…",message="…"`, `+kubebuilder:pruning:PreserveUnknownFields`,
     `+kubebuilder:validation:Enum=…`.
   - Doc comments become the CRD `description` (what `kubectl explain` shows) — write them.
   - A free-form field needs an explicit pruning marker, never an untyped `map[string]any` by accident.
4. **Generate and commit**: `make generate` (DeepCopy) and `make manifests` →
   `config/crd/bases/<plural>.factory.ai-dlc.io.yaml` and `config/rbac/role.yaml`. A drift check fails when stale.
5. **Controller** for runtime kinds: see the `controller-pattern` skill. A definition kind usually needs no controller
   (the factory reads it); it may need a **webhook** for defaulting/cross-field validation.
6. **Webhook** if the schema cannot express an invariant (from `controlplane/`):
   ```sh
   kubebuilder create webhook --group factory --version v1alpha1 --kind <Kind> --defaulting --programmatic-validation
   ```
   Configuration lives under `config/webhook/`.
7. **Admission in code** for anything the webhook cannot see (e.g. reference resolution across the loaded definitions):
   register a validator; do not duplicate semantic validation in the webhook.
8. **Tests:** the generated envtest suite (`internal/controller/suite_test.go`) applies `config/crd/bases`; add valid and
   invalid samples, an admit/deny case for the webhook, and a controller test.
9. **Docs:** add the term to `docs/ai-dlc-glossary.md`; if the kind changes the resource model, write an ADR and update
   `AGENTS.md`.

## Checklist (copy into your summary)
- [ ] Definition vs runtime decided
- [ ] Scaffolded with `kubebuilder create api`; types defined with markers and doc comments
- [ ] `make generate manifests` run; `config/crd/bases` and `config/rbac` committed
- [ ] Controller (runtime) and/or webhook (definition) as needed
- [ ] Semantic validation left to the control plane, not duplicated in the webhook
- [ ] envtest + controller tests
- [ ] Glossary + ADR + AGENTS.md updated
