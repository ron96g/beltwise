# Skills

Reusable workflows for agents working in beltwise. Each skill is a `SKILL.md` under `skills/`.

| Skill | Use when |
|---|---|
| `interface-first` | Adding or changing a port (Go or TypeScript) or a boundary interface. |
| `add-resource-kind` | Adding a new CRD kind (Go types, markers, controller, webhook). |
| `controller-pattern` | Writing or changing a Go reconciler. |
| `add-extension` | Adding a new pluggable "type" (connector, gate, check, executor, …). |
| `dataplane-extraction` | Extracting and refactoring code from the v1 reference into the data plane. |

These are forked from v1 and rewritten for the two-plane architecture. The v1 skills are a reference only.
