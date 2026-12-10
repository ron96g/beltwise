# ADR-0134: The workspace preparer's source clone, ref fetch and git argument hardening

- **Status:** Accepted
- **Date:** 2026-11-30
- **Supersedes (in part):** ADR-0120 §2 ("a local path wins; otherwise clone the url") and the local-path assumption of
  ADR-0122 (a run's checkout forks from an existing local source)
- **Extends:** ADR-0102 §2 (pinned code state), ADR-0132 (the scrubbed git environment passes proxy variables)

## Context

On a real cluster the preparer met three situations ADR-0120 did not cover: a `Repository.local.path` that does not
exist yet (a fresh node or pod), a path written as `~/…` in a definition, and a pinned revision (a pull request head)
the local source has never fetched. The review of M24 also found that refs and URLs reached `git` as positional
arguments: a `WorkItem.spec.revision` of `--upload-pack=<cmd>` (writable by a human, a sync or the console) or a
`git.url` of `ext::<cmd>` would execute a command on the host — a rule 18 violation.

## Decision

1. **The factory owns its source clones.** When `local.path` is missing or an empty directory and `git.url` is set,
   the preparer clones `git.url` into it (authenticated with `git.secretRef` as in ADR-0120); a non-empty non-git
   directory is refused, never overwritten. A leading `~` is expanded to the control plane's home directory.
2. **A missing pinned ref is fetched.** When the pinned ref does not resolve in the local source and `git.url` is set,
   it is fetched from the url directly (`git fetch <url> <ref>`, never a configured remote) and pinned at `FETCH_HEAD`.
3. **Every git argument from a resource is untrusted.** A ref must not start with `-` or contain whitespace/control
   characters; a url must use `https://`, `ssh://`, scp-like ssh, `file://` or an absolute path and never a remote
   helper (`::`). Both are refused with a clear error before git runs; every ref/url is still passed after
   `--end-of-options`; `checkout` takes only a full object id (it does not accept `--end-of-options`). git itself runs
   with `GIT_ALLOW_PROTOCOL=https:ssh:file`. `WorkItem.spec.revision` and `Workspace.spec.baseRef` carry an OpenAPI
   pattern (`^[^-\x00-\x20\x7f][^\x00-\x20\x7f]*$`, max 255), so the API server rejects an option-looking value.
4. **The scrubbed git environment passes the operator's proxy variables** (ADR-0132 amendment) and nothing else.

## Consequences

- A cluster needs no pre-seeded source checkout; a pull request head is reviewable without a manual fetch.
- An untrusted ref or url can no longer be read by git as an option or run a remote helper (proven by
  `TestAC_M24_15/16`).
- The source clone lives on the control plane's disk; it is factory-owned and never the agent's working tree.
