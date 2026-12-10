# ADR-0120: The proxy reaches a real provider; the workspace clones a remote

- **Status:** Accepted (§2 superseded in part by ADR-0134)
- **Date:** 2026-11-29
- **Extends:** ADR-0116 (the `ModelProvider`), ADR-0080 (the model proxy / run job), ADR-0102 (workspace lifecycle)
- **Supersedes:** ADR-0102 §6 (the network-clone deferral)

## Context

Two seams kept the factory from running end to end for real:

- **The model proxy had no real upstream.** `cmd/main.go` wired `proxy.FakeUpstream`, so a run's model calls never left
  the factory. ADR-0116 §2 already resolved the request's model to a concrete `(provider, model)` and left the
  `Upstream` an injectable port "the provider's `baseUrl`/`secretRef` are what a real upstream uses"; that upstream did
  not exist.
- **The workspace could not clone.** `GitPreparer` forked only from `Repository.local.path`; ADR-0102 §6 deferred
  network clone because the `bwrap` backend has no egress. A repository whose code lives only at `git.url` could not be
  materialized at all.

Both are the difference between a walking skeleton and a factory that runs. This ADR records the two decisions.

## Decision

### 1. The model proxy forwards to the real provider (rule 17, rule 16)

The `Upstream` port carries what a real provider needs: `Complete(ctx, UpstreamRequest)` where `UpstreamRequest` is the
rewritten OpenAI-shaped `Body` plus the resolved `BaseURL`, `SecretRef` and `Model`. `HTTPUpstream` POSTs the body to
`<baseUrl>/chat/completions`, authenticates with `Authorization: Bearer <key>` where the key is resolved from the
request's `secretRef` through the secret resolver, and streams the provider's response straight back (ADR-0110 §1). The
key is used only in the outbound header: it never enters a resource, the observed transcript, a log or an error. A
non-2xx provider response is a clear error (the status and a bounded snippet of the provider's own message). The
composition root wires `HTTPUpstream`; `FakeUpstream` stays for tests.

This implements ADR-0116 §2 (the tier→model mapping is a resource; the upstream is a port) and does not change it.

### 2. The workspace clones a remote repository (rule 16, rule 18)

When a `Repository` has no `local.path`, `GitPreparer` clones `git.url` (`git clone --no-checkout`) into the workspace
root and pins `workspace.baseRef` as `baseCommit`. A base ref resolves in the fresh clone either as given (a commit, a
tag or a branch) or as `origin/<ref>` for a bare branch name, so `main` and `origin/main` both work; a ref that resolves
to nothing fails clearly. When **both** a local path and a url are set, the **local path wins** — it is the faster,
egress-free path and the current behaviour, and the url stays for provenance and publication.

A private remote authenticates with the token named by `git.secretRef`. The token is resolved at clone time and passed
to git through an environment variable read by a git **credential helper** (git's documented mechanism), so it never
appears in an argument, a config value, a log or git's own output; it is never embedded in the materialized checkout
(no token in the remote url). The `Repository` port gains `GitSecretRef` (the name only), and `GitPreparer` gains a
narrow `SecretResolver` port. `gitx` gains `RunWithEnv`, which appends the credential environment without ever
including it in an error.

The clone runs in the factory process (the `bwrap` backend still has no egress for the factory's own git); a runtime
that fetches its own code remains the deferred seam of ADR-0080 §7.

## Consequences

- The factory runs for real: a model call reaches the provider configured by a `ModelProvider` CR, and an item's code
  state is materialized from the repository's remote when there is no local checkout.
- No provider key or git token is stored, logged or carried across the boundary (rule 16); the proxy and the preparer
  resolve them at the point of use.
- A deployment now needs a resolvable provider secret to answer a model call and a `git.secretRef` for a private
  remote — both are the existing `FACTORY_SECRET_<NAME>` convention.

## Alternatives considered

- **Keep the fake upstream in the composition root.** Rejected: the factory would not reach a provider; ADR-0116 §2
  already committed to a real upstream using `baseUrl`/`secretRef`.
- **Embed the git token in the clone url.** Rejected: git persists the remote url in the checkout's `.git/config`, so
  the token would leak into the workspace; the credential helper keeps it in the environment only.
- **Prefer the url over a local path.** Rejected: the local path is the faster, egress-free path and the current
  behaviour; preferring it avoids a network clone whenever a checkout exists.
- **Clone inside the runtime.** Deferred (ADR-0080 §7): the factory-side clone is the M3 seam, unchanged here.
