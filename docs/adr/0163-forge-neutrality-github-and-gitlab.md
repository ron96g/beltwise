# ADR-0163: Forge neutrality — GitHub and GitLab behind one vocabulary

- **Status:** Accepted (direction; implementation deferred — see §5)
- **Date:** 2026-12-01
- **Builds on:** ADR-0104 (anti-corruption layer), ADR-0115 (Source/Repository CRDs), ADR-0129 (github-pr connector),
  ADR-0132 (secret key selectors), ADR-0158 (pull request context)

## Context

The factory connects to code hosts ("forges") in two places: **sources** (items to work on — issues, pull requests)
and **repositories** (git remotes the factory clones, pushes to and opens changes on). Today every forge
implementation is GitHub (`github`, `github-pr`). The core — engine, controllers, gates, outbox, console, data plane —
already depends only on vendor-neutral ports registered per source type (rule 4), so GitHub is an adapter, not an
assumption. Teams also host repositories on **GitLab** (gitlab.com and self-managed), and the factory should be able to
work on those without moving this repository or forking its workflows.

Some GitHub flavour has leaked into neutral places: names (`github-pr`, the `pullRequest`/`prReview` effects,
`pr-context`, `pr-review-report`, the `pr-review` workflow) and values (`ReviewRequest.Event`
`APPROVE | REQUEST_CHANGES | COMMENT`, `ReviewFinding.Side` `RIGHT | LEFT`).

## Decision

1. **Forge neutrality is a repository-wide requirement** (AGENTS.md rule 24). Anything that talks to a forge goes
   through a vendor-neutral port and a per-forge implementation registered by type (source type or repository host
   type). No core code, workflow, agent, skill or artifact schema may depend on a specific forge.
2. **One vocabulary.** The factory's terms are forge-neutral; each connector translates them:

   | Factory term | GitHub | GitLab |
   |---|---|---|
   | change request ("PR" in existing names) | pull request | merge request |
   | review (verdict + inline findings) | PR review + review comments | MR discussions with `position` + approve/unapprove |
   | discussion / thread (resolved, outdated) | review thread | discussion (`resolved`) |
   | CI state at a revision | check runs + commit statuses | pipelines + jobs for the SHA |
   | reply | review-thread / issue comment | discussion note |
   | pinned revision | head SHA | `diff_refs.head_sha` |
   | self-hosted API base | GitHub Enterprise `/api/v3` | self-managed `/api/v4` |

   The values in neutral types are **factory vocabulary**, not GitHub's: a review event is approve / request-changes /
   comment, a finding side is new (head) / old (base); a connector maps them.
3. **Existing names stay.** `github-pr`, `pullRequest`, `prReview`, `pr-context`, `pr-review-report` and `pr-review`
   keep their names (renaming breaks applied CRs for little gain); the glossary states that "PR" means a change request
   on any forge. A renaming with aliases needs its own ADR.
4. **Repository hosts are a registry too.** Operations on a repository's remote that are not tied to an item's source
   (opening a change request for a `manual` item, pushing a branch, reading a change request's state) resolve a
   host implementation by the repository's host type, never by assuming GitHub.

```mermaid
flowchart LR
  Core[engine · gates · outbox · console] --> Ports[neutral ports<br/>Fetcher · ChangeRequest publisher · Review publisher · Context getter · Reply publisher]
  Ports --> Reg{registries<br/>by source type / host type}
  Reg --> GH[github · github-pr]
  Reg --> GL[gitlab · gitlab-mr<br/>later]
  GH --> GHA[(GitHub API)]
  GL --> GLA[(GitLab API)]
```

## 5. Scope and timing

This ADR sets the direction and the rule; it does **not** change code now. Work already in flight (M37, ADR-0161/0162)
is not required to retrofit it; anything GitHub-shaped it introduces is brought in line by a later item. Planned
follow-ups (AGENTS.md §4, "Later"):

- **F1 — Neutral seams:** document the factory vocabulary on the neutral types, key every forge-facing registry
  (incl. the repository-host registry) by host type, glossary entry for "change request".
- **F2 — GitLab support:** a `gitlab` connector package (issues, merge requests pinned at their head, MR publisher,
  review publisher via discussions, context getter from discussions and pipelines, reply publisher), Source types
  `gitlab` / `gitlab-mr`, GitLab repositories with token auth, a shared GitLab HTTP/auth helper incl. self-managed —
  proven against a fake GitLab server with acceptance criteria.

## Consequences

- The same workflows, agents and skills work against either forge; only definitions (`Source.type`,
  `Repository.git.url`) differ.
- New forge-facing code costs a little more design (a neutral port plus a registered implementation) up front.
- GitLab support becomes an additive change: register implementations, no core edits.

## Implementation note (F1, 2026-12-02)

F1 is done. The neutral vocabulary lives in the leaf package `controlplane/internal/forge` (`ReviewEvent*`, `SideNew`/
`SideOld`, `NormalizeReviewEvent`/`NormalizeSide`, which also accept the pre-F1 GitHub spellings so queued outbox
messages and published reports still deliver); the GitHub connector alone translates them. `pr-review-report`'s
`side` accepts `new`/`old` (`RIGHT`/`LEFT` kept as deprecated aliases, no schema version bump — the change is
additive). The repository-host registry is keyed by host type (`NewRepositoryHosts` + `Register(hostType, host)`; the
target's type is the host type; a remote two types claim is a permanent error). Every GitHub write goes through one
method-aware `doJSON`. pr-context threads carry a stable string `threadId` for ADR-0172; the `ThreadAcknowledger` port
is left to P2 (rule 13). Proven by `AC-F1-1..7`.

## Implementation note (F2, 2026-12-02)

F2 is done (`controlplane/internal/source/gitlab.go`, `gitlab_mr.go`), proven by `AC-F2-1..10` against a fake GitLab
REST server. Decisions made while implementing:

- **Two source types.** `gitlab` (issues: fetch, get, notes, issue creation, service-desk replies with `internal` notes)
  and `gitlab-mr` (merge requests pinned at `diff_refs.head_sha` — the list's `sha` when the list carries no
  `diff_refs` — plus every change-request capability). Unlike GitHub, the issue type registers **no** change-request
  publisher: GitLab numbers issues and merge requests separately, so an issue's iid cannot address a merge request. An
  issue (or manual) item's merge request therefore opens through the repository host, whose host type is `gitlab-mr`.
- **Shared helper.** `source.GitLab` addresses `projects/{url-encoded path}` (nested groups), authenticates with a
  Bearer token from `connection.secretRef`, bounds every response and classifies refusals like GitHub's (a 4xx other
  than 401/408/429 is permanent). The API base is the source's `connection.url` (`/api/v4` appended when missing) for
  a self-managed instance, else the `--gitlab-api` flag (`FACTORY_GITLAB_API`, default gitlab.com); the repository
  host recognizes remotes on that flag's hostname (ports ignored: ssh and https differ).
- **Result contract.** `PullRequestPublisher`'s result carries the neutral `number`/`html_url`; the GitLab connector
  adds them to GitLab's `iid`/`web_url`, so the publish handler stays forge-neutral.
- **Review mapping.** A finding on a commentable line becomes a positioned diff discussion pinned to the merge request's
  current `diff_refs` (a context line carries both `old_line` and `new_line`; a multi-line finding is anchored on its
  last line, its range stated in the text and a suggestion uses `suggestion:-n+0`); a position GitLab refuses (400)
  moves the finding to the summary note's "Findings outside the diff". The verdict: **approve → the approve endpoint**
  (skipped when the token user already approved); **request-changes → revoke the token user's approval (unapprove) and
  post the note, which states the verdict** — GitLab's own "request changes" exists only on some tiers and versions and
  has no stable REST endpoint, so the factory does not depend on it; the note opens with "Verdict: request changes";
  **comment → the note only**. An approval GitLab refuses (401/403, 405, or a 422 saying approval is not allowed, e.g.
  self-approval) is a review downgrade (`factoryDowngrade`, reason `own-pull-request` when the token user authored the
  merge request, else `approval-refused`, labelled "approval refused" in the console), the note stating the verdict. A
  **refused revocation** (unapprove) is likewise a downgrade with reason `approval-refused` — the approval stays, the
  note states request changes — rather than a retry that can never succeed. Posting is not atomic on GitLab, so a
  redelivery reads **every** discussion page and skips discussions already present (same body), the summary note
  already present (same review marker, ending with the same summary — the verdict line or downgrade prefix may differ
  between attempts; the marker stays the note's last line, below "Findings outside the diff") and an approval already
  given. Reading the diff: a server error or transport failure is retried; a 4xx or an undecodable diff only moves the
  located findings into the note.
- **pr-context.** A non-individual discussion is a thread (`threadId` = discussion id, `id` = root note id, resolved
  when every resolvable note is; GitLab has no per-discussion "outdated", so it stays false); an individual note is
  conversation; an approval is an approve review; the factory's marked summary note is a review that attributes the
  factory's diff discussions carrying the same item marker (each inline note carries the review's marker; an
  attribution hint only, as on GitHub). Bots are `bot: true` users or access-token users (`project_N_bot…`). CI is the
  jobs of the newest pipeline for the pinned sha (a manual job never blocks; an allowed failure is neutral).
- **Replies and follow-up rounds (ADR-0172 §6).** A thread reply is a note in the discussion, addressed by the
  discussion id or by the root note id a feedback plan names. Acknowledgements are award emoji `thumbsup` / `eyes`; an
  emoji already awarded ("has already been taken") is a no-op. The review delta reads `repository/compare`.
- **Push auth.** GitLab accepts any non-empty username with an access token over HTTPS, so the existing credential
  helper (`git.secretRef`, never an argument) serves GitLab clones and branch pushes unchanged.
