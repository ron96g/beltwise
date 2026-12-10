---
name: add-extension
description: >-
  Recipes for adding a pluggable implementation to the beltwise core: source connector, gate evaluator,
  gate check, skill handler, context provider, agent executor, LLM client, code search, workspace provider, outbox
  handler. Use whenever you add a new "type" of something.
---

# Add an extension (AGENTS.md rule 4)

Core logic must not grow `switch (type)` blocks. A new "type" of something is a **registered implementation** of a port.

## Recipe

1. **Find the registry and the port.** Each extension point has a port and a registry keyed by a string
   (`type`, `kind`, action name). Search the package and `contracts/` first.
2. **Implement the port** in the matching folder. Depend on other ports, never on concrete adapters.
3. **Register it** in the composition root (`controlplane/cmd/`, `dataplane/src/index.ts`) — the one place that knows
   concrete implementations.
4. **No type switches in core.** If you reach for one, the registry is the fix.
5. **Test the implementation** against the port with fakes.
6. **Document** the new type in the glossary (and an ADR if it changes a decision).

## Known extension points

| Point | Port | Registry key |
|---|---|---|
| Source connector | `ItemFetcher` / `CommentPublisher` / `CommentReader` / `IssueCreator` | `Source.spec.type` |
| Gate evaluator | `GateEvaluator` | `Gate.spec.type` |
| Gate check | `GateCheck` / `ArtifactCheck` | check name |
| Outbox handler | `OutboxHandler` | `OutboxMessage.spec.action` |
| Skill handler | `SkillHandler` | skill name |
| Context provider | `ContextProvider` | provider name |
| Agent executor | `AgentExecutor` | executor name |
| Model client | `LLMClientFactory` | `ModelProvider.spec.type` |
| Code search | `CodeSearch` | `Repository.index.type` |
| Workspace provider | `WorkspaceProvider` | backend name |
| Knowledge search | `KnowledgeSourceSearch` | `KnowledgeSource.spec.type` |
| Tool provisioner | `ToolProvisioner` | `SandboxProfile.spec.tools[].via.type` |
| Data-plane session/run backend | `RuntimeSession` / `AgentRuntime` | backend name (`bwrap`, `kubernetes`) |

## Checklist (copy into your summary)
- [ ] Port + registry identified (or added, per `interface-first`)
- [ ] Implementation depends only on ports
- [ ] Registered in the composition root
- [ ] No type switch in core
- [ ] Tested against the port
- [ ] Glossary/ADR updated
