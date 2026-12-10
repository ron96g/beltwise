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
