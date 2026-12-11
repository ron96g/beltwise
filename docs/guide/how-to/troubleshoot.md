---
title: Troubleshoot an installation or item
description: Diagnose common quickstart, provider, source, sandbox, check, and console problems without exposing secrets.
---

# Troubleshoot an installation or item

## Installation

Run `./install.sh --check` first. It checks required commands, Docker access, and the generic Kustomize overlay without
changing a cluster. Rerunning `./install.sh` is safe after fixing a problem.

Inspect the local deployment:

```bash
kubectl --context kind-beltwise -n controlplane-system get pods
kubectl --context kind-beltwise -n controlplane-system logs deploy/controlplane-controller-manager
```

Do not paste tokens, private source, or unredacted provider responses into a public issue.

## Model provider

If an item cannot start model work:

- confirm the Secret exists in the ModelProvider's namespace;
- confirm `secretRef.name` and `secretRef.key` match exactly;
- confirm the provider's `baseUrl`, protocol type, and model names are valid for your account;
- check whether the provider reported an authentication, quota, or rate-limit error.

A provider failure is surfaced rather than silently retried forever. Fix the configuration or quota before restarting.

## Repository and sandbox

For clone failures, verify the URL, default branch, network path, and token permissions. For a private repository, both
the read and publication permissions may matter.

If a requested isolation class is unavailable, install and configure it or select a supported profile. BELTWISE does not
silently downgrade an isolation requirement.

## Checks

Read the CheckRun's evidence header, scope, exit code, and failure excerpt. A check runs against a particular candidate;
an old pass does not prove a newer commit. Infrastructure and missing-tool failures need environment fixes, not random
code edits.

## Source synchronization

If the Sync menu reports no new items, check the label filter and whether the items were already imported. For zero or
failed synchronization, verify the connector type, repository owner/name, instance URL, token permissions, and Secret
reference.

## Console

The console runs as a sidecar of the manager, inside the cluster — there is nothing to start or restart separately.
Open http://127.0.0.1:7890. If it does not answer, check the manager pod:

```bash
kubectl --context kind-beltwise -n controlplane-system get pods
```

The local quickstart is not an authenticated, multi-user deployment; do not expose its loopback listeners directly to
an untrusted network.

## Still stuck?

Open a public issue with the BELTWISE revision, the redacted command or resource, expected behavior, and observed error.
For a suspected vulnerability, use [private reporting](https://github.com/ron96g/beltwise/security/advisories/new)
instead.
