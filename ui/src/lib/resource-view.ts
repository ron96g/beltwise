// Pure view helpers for the resource browser (ADR-0130 §2), ported and reshaped from v1's `resources/[plural]` pages.
// They take a resource document in and return presentation-ready values: no Next, no React, no fetching.

import type { ResourceDoc } from "./api";

/** A short, kind-aware one-line summary of a resource, so the browser's table reads at a glance. */
export function resourceSummary(doc: ResourceDoc): string {
  const spec = (doc.spec ?? {}) as Record<string, any>;
  const status = (doc.status ?? {}) as Record<string, any>;
  switch (doc.kind) {
    case "WorkItem":
      return spec.title ?? "";
    case "Agent":
      return `${spec.role ?? ""}${spec.tools?.length ? ` · tools: ${spec.tools.join(", ")}` : ""}`;
    case "Skill":
    case "ArtifactType":
      return spec.description ?? "";
    case "Workflow":
      return (spec.phases ?? []).map((p: any) => `${p.name} (${p.stages?.length ?? 0})`).join(" → ");
    case "Source":
      return `${spec.type ?? ""}${spec.connection?.repo ? ` · ${spec.connection.repo}` : spec.connection?.url ? ` · ${spec.connection.url}` : ""}`;
    case "Repository":
      return spec.local?.path ? `local: ${spec.local.path}` : (spec.git?.url ?? "");
    case "ModelProvider":
      return `${spec.type ?? ""}${spec.models ? ` · ${Object.entries(spec.models).map(([t, m]) => `${t}=${m}`).join(", ")}` : ""}${spec.default ? " · default" : ""}`;
    case "SandboxProfile":
      return `${spec.image ?? ""} · isolation ${spec.isolation?.class ?? "gvisor"}`;
    case "Workspace":
      return `${spec.repositoryRef?.name ?? ""}${status.baseCommit ? ` @ ${String(status.baseCommit).slice(0, 10)}` : ""}`;
    case "AgentRun":
      return `${spec.agentRef?.name ?? ""} · ${spec.stage ?? ""}/${spec.step ?? ""}`;
    case "CheckRun":
      return `${spec.check ?? ""}${status.result ? ` · ${status.result}` : ""}`;
    case "Artifact":
      return `${spec.artifactTypeRef?.name ?? ""} · ${spec.stage ?? ""}`;
    case "Feedback":
      return spec.comment ?? "";
    case "OutboxMessage":
      return spec.action ?? "";
    default:
      return status.message ?? "";
  }
}

/** phaseOf returns a resource's lifecycle phase (`status.phase`), or "" when it has none. */
export function phaseOf(doc: ResourceDoc): string {
  const status = (doc.status ?? {}) as Record<string, unknown>;
  return typeof status.phase === "string" ? status.phase : "";
}

/** workItemOf returns the name of the WorkItem a resource belongs to, from its owner reference or spec.workItemRef. */
export function workItemOf(doc: ResourceDoc): string {
  const owner = (doc.metadata.ownerReferences ?? []).find((o) => o.kind === "WorkItem");
  if (owner) {
    return owner.name;
  }
  const spec = (doc.spec ?? {}) as Record<string, any>;
  return spec.workItemRef?.name ?? "";
}

/** bodyOf returns the authored body a resource carries, for the detail's "Prompt / body" tab (Agent/Skill). */
export function bodyOf(doc: ResourceDoc): string {
  const spec = (doc.spec ?? {}) as Record<string, any>;
  if (doc.kind === "Agent") {
    return spec.prompt ?? "";
  }
  if (doc.kind === "Skill") {
    return spec.instructions ?? "";
  }
  return "";
}
