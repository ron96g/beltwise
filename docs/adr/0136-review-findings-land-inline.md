# ADR-0136: Review findings land inline — file paths in the report, diff-aware posting

- **Status:** Accepted
- **Date:** 2026-11-30
- **Extends:** ADR-0094 §4/§5 (the `pr-review-report` and posting the review), ADR-0129 §1 (the `prReview` effect)

## Context

Live (`controlplane-pull-requests-883`), the reviewer wrote findings such as `path: "controlplane-api/internal/files/
controller.go:51-52"` (no `line`) and `path: "verification: AC-10/AC-11/AC-12/AC-13"`. The connector inlines only a
finding with `line > 0`, so every finding landed in the review body; and a finding whose line GitHub cannot resolve
would make GitHub reject (422) the whole review.

## Decision

1. **`findings[].path` is a repository-relative file path** (schema v4): no whitespace, no leading `/`, no `..`
   segment, no `:<n>` / `:<n>-<m>` / `#L<n>` suffix (RE2-compatible `pattern` + `not` patterns, so both the Go and
   Python validators enforce it). The location goes in `line`/`startLine`/`side`. **`path` is optional**: a general
   finding (a verification note, a missing test across the change) has no `path` and no `line` (`line` requires
   `path`). `publish_artifact` returns the usual structured repair error for a bad finding. The `pull-request-review`
   and `code-review` skills and the `reviewer` agent say so.
2. **The connector is diff-aware.** Before posting, `GitHub.PostReview` reads the pull request's files
   (`GET pulls/{n}/files`, paginated) and inlines a finding only when its path is in the diff and its `line` (and
   `startLine`) fall on commentable lines of one hunk of its side (RIGHT: added/context, LEFT: deleted/context —
   `source.ParsePatch`, a small pure parser). Every other located finding goes to the body under **Findings outside the
   diff** with `path:line`. If GitHub still answers 422 to the comments, the review is posted once more with every
   located finding in the body. A diff that cannot be read inlines nothing; the review is still posted.

## Consequences

- Findings on changed lines arrive as inline comments; nothing the reviewer wrote is lost, and one bad location never
  fails the review.
- Reports written against schema v3 with `file:line` paths are refused on publish and repaired by the agent.
