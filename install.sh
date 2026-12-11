#!/usr/bin/env bash
# Install BELTWISE and its generic example configuration into an isolated kind cluster, from the published GHCR
# images (ADR-0219). Works from a checkout, or fetched standalone (no git clone of this repository required):
#
#   curl -fsSL https://raw.githubusercontent.com/ron96g/beltwise/main/install.sh -o install.sh
#   chmod +x install.sh && ./install.sh
set -euo pipefail

ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
CLUSTER=${BELTWISE_CLUSTER:-beltwise}
VERSION=${BELTWISE_VERSION:-main}
CHECK_ONLY=0
GHCR_PREFIX=ghcr.io/ron96g/beltwise
REPO_RAW=https://raw.githubusercontent.com/ron96g/beltwise
REPO_SLUG=ron96g/beltwise

usage() {
  cat <<'EOF'
Usage: ./install.sh [--cluster NAME] [--version TAG] [--check]

Create or reuse a local kind cluster, install BELTWISE from the published GHCR images and its generic quickstart
definitions, and bring up the console. The operation is idempotent. No local build and, run standalone (fetched by
itself), no git clone of this repository are required.

Options:
  --cluster NAME  kind cluster name (default: beltwise; env: BELTWISE_CLUSTER)
  --version TAG   a release version (e.g. 1.2.0), or main/next (default: main; env: BELTWISE_VERSION)
  --check         Check prerequisites and render the examples without changing anything
  -h, --help      Show this help

If OPENAI_API_KEY is set, the installer creates or updates the example provider's Secret. No key is written to the
example resources or shell output.
EOF
}

while (($#)); do
  case "$1" in
    --cluster)
      [[ $# -ge 2 ]] || { echo "error: --cluster needs a name" >&2; exit 2; }
      CLUSTER=$2
      shift 2
      ;;
    --version)
      [[ $# -ge 2 ]] || { echo "error: --version needs a tag" >&2; exit 2; }
      VERSION=$2
      shift 2
      ;;
    --check)
      CHECK_ONLY=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

[[ $CLUSTER =~ ^[a-z0-9]([-a-z0-9]*[a-z0-9])?$ ]] || {
  echo "error: cluster name must contain only lowercase letters, digits, and hyphens" >&2
  exit 2
}

# main/next are themselves both a git ref and an image tag; a release version (e.g. 1.2.0 or v1.2.0) maps to the git
# tag vX.Y.Z and the matching image tag X.Y.Z (images.yml strips the v, release.yml/ADR-0217).
case "$VERSION" in
  main|next) REF=$VERSION; IMAGE_TAG=$VERSION ;;
  v*) REF=$VERSION; IMAGE_TAG=${VERSION#v} ;;
  *) REF="v$VERSION"; IMAGE_TAG=$VERSION ;;
esac

missing=()
for command_name in docker kind kubectl git curl openssl; do
  command -v "$command_name" >/dev/null 2>&1 || missing+=("$command_name")
done
if ((${#missing[@]})); then
  printf 'error: missing required command(s): %s\n' "${missing[*]}" >&2
  echo "Install the prerequisites listed at https://ron96g.github.io/beltwise/guide/getting-started/ and retry." >&2
  exit 1
fi

if ! docker info >/dev/null 2>&1; then
  echo "error: Docker is installed but its daemon is not reachable. Start Docker and retry." >&2
  exit 1
fi

missing_devices=()
for device in /dev/kvm /dev/vhost-vsock /dev/vhost-net; do
  [[ -e $device ]] || missing_devices+=("$device")
done
if ((${#missing_devices[@]})); then
  printf 'error: the gVisor quickstart needs device(s): %s\n' "${missing_devices[*]}" >&2
  echo "Use a Linux host with KVM/vhost access; the installer never downgrades the requested isolation." >&2
  exit 1
fi

# A checkout is used when present (faster, offline-capable); otherwise the few pieces this script needs — two small,
# self-contained bash scripts, and the kustomize bases kubectl's own kustomize fetches straight from GitHub — are
# resolved remotely at $REF, so running this one file is enough.
CLEANUP=()
cleanup() {
  for path in "${CLEANUP[@]:-}"; do
    [[ -n $path ]] && rm -rf "$path"
  done
  return 0
}
trap cleanup EXIT

if [[ -f $ROOT/controlplane/hack/kind/cluster.sh ]]; then
  HACK_DIR="$ROOT/controlplane/hack/kind"
  QUICKSTART_DIR="$ROOT/examples/quickstart"
  RELEASE_BASE="$ROOT/controlplane/config/release"
  RUNS_DIR="$ROOT/controlplane/config/runs"
else
  echo "==> No local checkout found; fetching the installer's helper scripts from $REF"
  HACK_DIR=$(mktemp -d)
  CLEANUP+=("$HACK_DIR")
  for f in cluster.sh up.sh; do
    curl -fsSL "$REPO_RAW/$REF/controlplane/hack/kind/$f" -o "$HACK_DIR/$f"
  done
  chmod +x "$HACK_DIR"/*.sh
  QUICKSTART_DIR="github.com/$REPO_SLUG/examples/quickstart?ref=$REF"
  RELEASE_BASE="github.com/$REPO_SLUG/controlplane/config/release?ref=$REF"
  RUNS_DIR="github.com/$REPO_SLUG/controlplane/config/runs?ref=$REF"
fi

kubectl kustomize "$QUICKSTART_DIR" >/dev/null

if ((CHECK_ONLY)); then
  echo "BELTWISE quickstart checks passed. No cluster or local files were changed."
  exit 0
fi

ORIGINAL_CONTEXT=$(kubectl config current-context 2>/dev/null || true)
restore_context() {
  if [[ -n $ORIGINAL_CONTEXT ]]; then
    kubectl config use-context "$ORIGINAL_CONTEXT" >/dev/null 2>&1 || true
  else
    kubectl config unset current-context >/dev/null 2>&1 || true
  fi
}
# `kind create cluster` otherwise switches the user's current kubectl context.
trap 'cleanup; restore_context' EXIT

printf '\n==> Creating or reusing kind cluster %s\n' "$CLUSTER"
"$HACK_DIR/cluster.sh" "$CLUSTER"
restore_context

printf '\n==> Installing BELTWISE %s (published images; no local build)\n' "$VERSION"
# An ephemeral overlay retags config/release's images and runner pods to $IMAGE_TAG without editing any tracked file
# (the wrapper is a no-op when IMAGE_TAG is the already-committed default, main). A local base must be relative:
# kustomize refuses an absolute resource path.
OVERLAY=$(mktemp -d)
CLEANUP+=("$OVERLAY")
case "$RELEASE_BASE" in
  /*) RELEASE_BASE=$(realpath --relative-to="$OVERLAY" "$RELEASE_BASE") ;;
esac
cat >"$OVERLAY/runner_image.yaml" <<EOF
apiVersion: apps/v1
kind: Deployment
metadata:
  name: controller-manager
spec:
  template:
    spec:
      containers:
        - name: manager
          env:
            - name: RUNNER_IMAGE
              value: $GHCR_PREFIX-runner:$IMAGE_TAG
EOF
cat >"$OVERLAY/kustomization.yaml" <<EOF
resources:
  - $RELEASE_BASE
images:
  - name: $GHCR_PREFIX-manager
    newTag: $IMAGE_TAG
  - name: $GHCR_PREFIX-console
    newTag: $IMAGE_TAG
patches:
  - path: runner_image.yaml
    target:
      kind: Deployment
      name: controller-manager
EOF
FACTORY_KUSTOMIZE_DIR="$OVERLAY" FACTORY_RUNS_DIR="$RUNS_DIR" "$HACK_DIR/up.sh" "$CLUSTER"

printf '\n==> Applying the generic quickstart definitions\n'
kubectl --context "kind-$CLUSTER" apply -k "$QUICKSTART_DIR"

if [[ -n ${OPENAI_API_KEY:-} ]]; then
  printf '\n==> Configuring the example OpenAI-compatible provider\n'
  printf '%s' "$OPENAI_API_KEY" | kubectl --context "kind-$CLUSTER" create secret generic openai \
    --from-file=api-key=/dev/stdin \
    --dry-run=client -o yaml | kubectl --context "kind-$CLUSTER" apply -f -
else
  cat <<'EOF'

No OPENAI_API_KEY was found. BELTWISE and the console are installed, but the example
agent cannot call a model yet. Before creating the example WorkItem, either set
OPENAI_API_KEY and rerun ./install.sh, or configure a different ModelProvider.
EOF
fi

cat <<EOF

BELTWISE is ready in context kind-$CLUSTER.
Console: http://127.0.0.1:7890 (a sidecar of the manager; already running, no extra process to start)
Example item: kubectl --context kind-$CLUSTER apply -f examples/quickstart/workitem.yaml
  (or: kubectl --context kind-$CLUSTER apply -k "$QUICKSTART_DIR")
Remove everything: ./uninstall.sh --cluster $CLUSTER
EOF
