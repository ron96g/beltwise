// A work item's base (ADR-0168): the New item form's "Based on" choice and the item header's label.
import type { WorkItemBase } from "./api";

/** The New item form's "Based on" choices; `default` means the repository's default branch (no base). */
export type BasedOn = "default" | "pullRequest" | "branch" | "commit";

/**
 * baseFromForm turns the form's choice and value into the base to submit, or an error to show. `default` has no base.
 */
export function baseFromForm(kind: BasedOn, value: string, repository: string | undefined): { base?: WorkItemBase; error?: string } {
  if (kind === "default") return {};
  const v = value.trim();
  if (!repository) return { error: "Pick the repository the base belongs to." };
  if (!v) return { error: "Enter the base." };
  switch (kind) {
    case "pullRequest": {
      const n = Number(v.replace(/^[#!]/, ""));
      if (!Number.isInteger(n) || n <= 0) return { error: "A pull request number is a positive whole number." };
      return { base: { repository, kind, pullRequest: n } };
    }
    case "branch":
      return { base: { repository, kind, branch: v } };
    case "commit":
      if (!/^[0-9a-fA-F]{7,64}$/.test(v)) return { error: "A commit is 7–64 hexadecimal characters." };
      return { base: { repository, kind, commit: v } };
  }
}

/** baseLabel is the item header's "Based on …" text. */
export function baseLabel(base: WorkItemBase): string {
  switch (base.kind) {
    case "pullRequest":
      return `Based on PR #${base.pullRequest}`;
    case "branch":
      return `Based on branch ${base.branch}`;
    default:
      return `Based on commit ${shortSHA(base.commit ?? "")}`;
  }
}

/** shortSHA is the first 7 characters of a commit. */
export function shortSHA(sha: string): string {
  return sha.slice(0, 7);
}
