# ADR-0222: GitHub App credentials

- **Status:** Accepted
- **Date:** 2026-12-11
- **Amends:** ADR-0132 (secrets are Kubernetes Secret key selectors) — a credential may now be *minted* from a
  referenced secret instead of being the secret's value
- **Builds on:** ADR-0120 (tokens resolved at the point of use, never stored in a workspace), ADR-0163 (forge
  neutrality), ADR-0165 (own pull request review downgrade)

## Context

Every forge credential today is a static token: `Source.spec.connection.secretRef` (API calls: sync, reviews, comments,
PR context, PR open/update) and `Repository.spec.git.secretRef` (clone and push). Each consumer resolves it through a
one-method `SecretResolver` (`Secret(ctx, secret.Ref) (string, error)`) and uses the value as a bearer token or as the
`x-access-token` git password (`workspace/gitpreparer.go`).

Organizations prefer a **GitHub App** over a personal access token: the permissions are set per installation, the
identity is a bot (`<app>[bot]`), and nobody's personal account carries the factory's writes. A GitHub App has no
static API token. Its **private key** signs a short-lived JWT (RS256, at most 10 minutes, `iss` = the App's client ID
or App ID), which is exchanged through `POST /app/installations/{id}/access_tokens` for an **installation access
token** (`ghs_…`) valid for one hour. The App's client secret (OAuth user flow) and webhook secret play no part.

Putting a minted token into a Secret by hand works for an hour and then silently breaks every sync and publication.

## Decision

### 1. A typed credential, either a static secret or a GitHub App

`Source.spec.connection` and `Repository.spec.git` gain an optional typed `auth`:

```yaml
auth:
  type: githubApp
  githubApp:
    clientId: Iv23li…           # or appId: "6166786"; exactly one (CEL), both are the JWT issuer
    installationId: "7890"      # optional; discovered when absent (§3)
    privateKeySecretRef: { name: o28m-reviewer, key: private-key.pem }
```

- `secretRef` stays valid and means a **static** token. `secretRef` and `auth` are mutually exclusive (CEL); neither
  means unauthenticated, as today.
- The App identifiers are not secrets and are typed fields. The private key is referenced only (rule 16), read from the
  referencing resource's namespace (ADR-0132).
- `auth.type` is an enum extended by registration; `githubApp` is the first type. GitLab has no equivalent today; the
  field is not GitHub-specific in shape, only in its first type (ADR-0163).

### 2. A credential port with a registry of providers

A new package `internal/credential` declares:

```go
// Ref is a resolved credential reference: a static secret, or a typed provider with its config.
type Ref struct {
	Namespace string
	Static    secret.Ref         // zero when a provider is set
	Type      string             // "" for static, else the registered provider type
	GitHubApp *GitHubAppRef      // set for Type == "githubApp"
}

// Tokens returns the bearer token a Ref stands for, minted when needed.
type Tokens interface {
	Token(ctx context.Context, ref Ref) (string, error)
}
```

- A registry maps `Type` to a provider (rule 4). `static` delegates to the existing `secret.Resolver`. `githubApp`
  reads the private key through the same resolver, signs the JWT, exchanges it, and **caches** the token per
  (API base, issuer, installation), refreshing it 5 minutes before `expires_at`. Concurrent callers share one mint
  (single-flight). A mint failure is an error with GitHub's message; a cached token is never served past its expiry.
- The consumers that read forge tokens (`source` connectors, `workspace` git preparer, repository host resolution in
  `source/repohost.go`, branch push) change their port from `Secret(ctx, secret.Ref)` to `Token(ctx, credential.Ref)`.
  The model provider path is unchanged (`ModelProvider.secretRef` stays a static secret).
- The resolvers (`source/k8s_resolver.go`, `repository/k8s_resolver.go`) build the `credential.Ref` from the CR;
  `Connection.SecretRef` / `Repository.GitSecretRef` become `credential.Ref`. Wiring in `cmd/` only (rule 3).
- The JWT's API base follows the source's GitHub API (`--github-api`, GitHub Enterprise Server: `<host>/api/v3`).

### 3. Installation discovery

With `installationId` absent, the provider looks up the installation with the App JWT: `GET /repos/{owner}/{repo}/installation`
for the connection's `repo`, else `GET /orgs/{org}/installation` from the repository URL's owner. The result is cached
with the token. Not installed → an error naming the App and the owner ("the App is not installed on …").

### 4. The token never leaves the control plane

Minted tokens follow ADR-0120: resolved at the point of use, passed to git only through the existing credential-helper
environment (`FACTORY_GIT_TOKEN`, `username=x-access-token`), never written to a workspace, resource, log, transcript
or the data plane. The private key is read only by the provider and redacted like any secret.

### 5. Identity is asked of the credential, not of `GET /user`

An installation token cannot call `GET /user` (403). The own-pull-request pre-check (ADR-0165,
`authoredByTokenUser`) therefore asks a neutral identity of the credential: a static token's identity is `GET /user`'s
login; a GitHub App's is `<slug>[bot]` from `GET /app` (with the JWT), cached. An unknown identity keeps today's
behaviour (no pre-check, the 422 text as fallback). Factory attribution keeps using the posted body's marker, never
the login, so it is unchanged.

### 6. Console and validation

The resource browser shows `auth.type` and the App identifiers, never the key. The CRD's CEL rules refuse `secretRef`
together with `auth`, a `githubApp` without exactly one of `clientId`/`appId`, and a missing `privateKeySecretRef`.

## Consequences

- An installation can run the factory as a GitHub App bot with installation-scoped permissions; nothing expires
  silently.
- The App installation must grant: Contents read/write, Pull requests read/write, Issues read/write, Checks and Commit
  statuses read, Metadata read — and be installed on every repository the factory reads or writes.
- Reviews and comments appear as `<app>[bot]`. An installation counting its own bot in
  `pullRequests.feedback.allowedBots` must not list it (the marker still excludes factory posts).
- One more moving part: a mint is an API call on the factory's critical path; the cache keeps it to about one per hour
  per installation, and a GitHub outage that blocks minting fails a publication as a transient error (outbox retry).
- Not in scope: GitHub App webhooks, user-to-server (OAuth) tokens, GitLab group/project access token rotation, and
  App credentials for `ModelProvider`.

## Implementation notes (C41)

- `internal/credential`: `Ref`, `Tokens`, `Identities`, a `Registry` (`static`, `githubApp`); the JWT is signed with the
  standard library (RS256, `iat` −60 s, `exp` +9 min); single-flight via `golang.org/x/sync/singleflight`.
- A consumer aims a ref at its API and repository with `Ref.For(apiBase, repo)`. The repository resolver derives both
  from `git.url`: `owner/name`, and the API base of the git host (github.com → `https://api.github.com`, any other
  host → `https://<host>/api/v3`, GitHub Enterprise Server); a host-less url (local, `file://`) falls back to
  `--github-api`.
- Installation discovery: `GET /repos/{owner}/{repo}/installation`, then `GET /orgs/{owner}/installation` (user-account
  installations need an explicit `installationId`).
- The static provider names no identity; the GitHub connector then keeps `GET /user` as before.
- Redaction also masks PEM private keys and signed JWTs.
- A shared mint or discovery runs detached from the first caller's context (`context.WithoutCancel` + a 30 s timeout),
  so one caller's cancellation never fails the others. A mint refused with 401/404 drops a *discovered* installation
  (rediscovered next call); a configured `installationId` is kept. A token returned already inside the refresh window
  is handed out once and never reused. GitHub's error text is redacted.
- GitLab has no minted credential: the GitLab connector (and so the `gitlab-mr` repository host) refuses a non-static
  credential with a permanent error before any request. CEL cannot tell a repository's forge from its spec, so this is
  a runtime refusal only; a GitLab Repository's clone with `auth` would fail at the mint (no GitHub API at that host).
