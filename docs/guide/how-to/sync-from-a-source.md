---
title: Connect and sync a source
description: Import labelled GitHub or GitLab issues and change requests into BELTWISE with explicit workflow and repository defaults.
---

# Connect and sync a source

## 1. Create the Source

Follow the [Source example](../building-blocks.md#source). Choose the connector, repository, label filter, polling
interval, and the Workflow and Repository defaults imported items inherit.

Use a Kubernetes Secret for the token and keep the initial Source read-only:

```yaml
spec:
  type: github
  connection:
    repo: your-org/your-repo
    secretRef: {name: github, key: token}
  sync:
    mode: poll
    pollInterval: 10m
    filter: {labels: [beltwise]}
  defaults:
    workflowRef: {name: guided-review}
    repositoryRefs: [{name: beltwise}]
```

Use `github-pr` for pull requests, `gitlab` for GitLab issues, and `gitlab-mr` for merge requests. For self-managed
GitLab, also set `connection.url` to the instance base URL.

## 2. Create the token Secret

```bash
printf '%s' "$GITHUB_TOKEN" | kubectl create secret generic github --from-file=token=/dev/stdin \
  --dry-run=client -o yaml | kubectl apply -f -
```

Use the minimum permissions needed to read the selected items. Add write permissions only when you enable a specific
write-back or publication feature.

### Or authenticate as a GitHub App

Instead of a personal token, a GitHub Source or Repository can act as a GitHub App. BELTWISE signs a short-lived JWT
with the App's private key and exchanges it for an installation token, which it caches and renews before it expires.
Store only the private key:

```bash
kubectl create secret generic my-app --from-file=private-key.pem=./my-app.private-key.pem
```

Replace `secretRef` with `auth` (the two are mutually exclusive):

```yaml
  connection:
    repo: your-org/your-repo
    auth:
      type: githubApp
      githubApp:
        clientId: Iv23liExample          # or appId: "123456" — exactly one
        installationId: "7890"           # optional; discovered from the repository or organization
        privateKeySecretRef: {name: my-app, key: private-key.pem}
```

The same `auth` block works under a Repository's `spec.git` for cloning and pushing. Install the App on every
repository BELTWISE reads or writes, with these repository permissions: **Contents** read/write, **Pull requests**
read/write, **Issues** read/write, **Checks** read, **Commit statuses** read and **Metadata** read. Reviews and comments
then appear as `<app-slug>[bot]`; do not list that bot in `pullRequests.feedback.allowedBots`. If the App is not
installed where it is used, the sync or publication fails with a message naming the App and the owner.

## 3. Apply and synchronize

```bash
kubectl apply -f source.yaml
```

Then choose **Sync** in the console and select the Source. The result reports `created` and `updated` counts. Polling
also runs at the configured interval, and repeated syncs are idempotent.

Only items matching the filter are imported. `manual` and `internal` Sources do not appear in the Sync menu.

## Control writes separately

- `sync.bidirectional: true` permits clarification comments and human answers at the source.
- `writeBack.issues` permits approved issue creation.
- `writeBack.pullRequestReviews` lists review events the factory may post after approval.
- Publication effects in a Workflow determine what is actually published.

A Source permission alone does not publish anything; the Workflow and its gates still control the action.

## Handle a moving change request

An imported pull or merge request stays pinned to its original head. Re-sync records newer upstream state without moving
the review underneath you. Use **Refresh from source** to check now and **Re-review at latest** to pin the newer head
and restart deliberately.
