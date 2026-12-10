---
title: Getting started
description: Install BELTWISE on a local kind cluster, configure a model, create your first work item, and approve its result.
---

# Getting started

This guide installs a small, generic **guided review** factory. Its agent reads a repository and your request, publishes
a `project-brief`, and waits for your approval. Nothing is published to GitHub or GitLab by this example.

## Prerequisites

The quickstart currently targets **Linux** with:

- Docker with a running daemon
- kind and kubectl
- Go, Node.js 22+, npm, and make
- curl and OpenSSL
- KVM and vhost devices (`/dev/kvm`, `/dev/vhost-vsock`, `/dev/vhost-net`) for the default gVisor isolation
- enough disk and memory to build two container images and run a local Kubernetes cluster

The installer builds BELTWISE from your checkout; versioned prebuilt images can simplify this further in a future
release.

## 1. Clone and install

```bash
git clone https://github.com/ron96g/beltwise.git
cd beltwise
./install.sh
```

The installer is idempotent: rerun it safely after changing configuration or adding a model key. It creates or reuses a
kind cluster named `beltwise`, builds and deploys the factory, applies `examples/quickstart/`, and starts the console on
**http://127.0.0.1:3000**. Every kubectl operation targets that cluster explicitly, and the installer preserves your
original current context. Leave the console terminal open while using it.

Useful variations:

```bash
./install.sh --check                 # check prerequisites; change nothing
./install.sh --no-console            # install without starting the foreground console
./install.sh --cluster my-factory    # use a different isolated cluster name
make -C controlplane kind-console KIND_UP_CLUSTER=beltwise  # start the console later
```

## 2. Configure a model

The generic example includes an OpenAI-compatible `ModelProvider`. To use it, set your key before running the installer:

```bash
export OPENAI_API_KEY='your-key'
./install.sh
```

The installer creates or updates a Kubernetes Secret named `openai`; it never prints the key or writes it into the
example resources. To create the Secret without rerunning the whole installation:

```bash
printf '%s' "$OPENAI_API_KEY" | kubectl --context kind-beltwise create secret generic openai \
  --from-file=api-key=/dev/stdin \
  --dry-run=client -o yaml | kubectl --context kind-beltwise apply -f -
```

To use another provider or model, edit `examples/quickstart/model-provider.yaml` before applying it. Agents request the
`reasoning`, `coding`, or `fast` **tier**, not a vendor-specific model; the provider maps that tier to a real model.
See [Building blocks](building-blocks.md#modelprovider).

## 3. Create your first work item

Only after configuring the provider:

```bash
kubectl --context kind-beltwise apply -f examples/quickstart/workitem.yaml
```

Or open the console and choose **New item**. The example asks for a concise explanation of BELTWISE and one small,
grounded improvement. The work item uses the `guided-review` workflow and the public `beltwise` repository.

The example WorkItem is deliberately **not** installed automatically: BELTWISE should never start model usage merely
because you installed it.

## 4. Review the result

Open **http://127.0.0.1:3000** and select `understand-beltwise`. You can:

- watch the `brief` stage and its agent run;
- inspect the inputs and observed activity;
- read the typed `project-brief` artifact;
- approve it to finish the item, or reject it with feedback to produce a revised brief.

An agent proposes; a human approves. The quickstart has no publication effect, so approving it cannot open a pull
request, post a review, or modify your source repository.

## 5. Make it yours

Copy the generic resources into a configuration repository for your own installation, then:

1. point `repository.yaml` at your repository;
2. choose your models and sandbox profile;
3. adapt the agent's prompt and skill;
4. add artifact types, stages, and gates;
5. apply your resources with `kubectl apply -k <your-overlay>`.

Your configuration can remain private. BELTWISE resolves the applied resources from Kubernetes, not from files at
runtime. Continue with [Building blocks](building-blocks.md), [Artifacts](artifacts.md), and
[Workflows](workflows.md).

## Stop or remove the quickstart

Stop the console with **Ctrl+C**. To delete only the quickstart cluster:

```bash
./uninstall.sh
```

For a differently named cluster, use `./uninstall.sh --cluster my-factory`.

## Troubleshooting

- **Docker daemon is not reachable:** start Docker and rerun `./install.sh`.
- **A prerequisite is missing:** the installer names every missing command. `./install.sh --check` performs no changes.
- **The item waits for a model:** confirm the Secret name/key matches `spec.secretRef`, then check the provider's model
  names and endpoint.
- **The console is not running:** use the `kind-console` command above.
- **Something went wrong during installation:** rerun the installer; the cluster creation, deployment, Secret, and
  resource apply steps are safe to repeat.
