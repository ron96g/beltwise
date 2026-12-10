#!/usr/bin/env bash
# Install BELTWISE and its generic example configuration into an isolated kind cluster.
set -euo pipefail

ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
CLUSTER=${BELTWISE_CLUSTER:-beltwise}
OPEN_CONSOLE=1
CHECK_ONLY=0

usage() {
  cat <<'EOF'
Usage: ./install.sh [--cluster NAME] [--no-console] [--check]

Create or reuse a local kind cluster, build BELTWISE, install its CRDs and generic
quickstart definitions, and start the console. The operation is idempotent.

Options:
  --cluster NAME  kind cluster name (default: beltwise; env: BELTWISE_CLUSTER)
  --no-console   Install without starting the console's foreground dev server
  --check        Check prerequisites and render the examples without changing anything
  -h, --help     Show this help

If OPENAI_API_KEY is set, the installer creates or updates the example provider's
Secret. No key is written to the example resources or shell output.
EOF
}

while (($#)); do
  case "$1" in
    --cluster)
      [[ $# -ge 2 ]] || { echo "error: --cluster needs a name" >&2; exit 2; }
      CLUSTER=$2
      shift 2
      ;;
    --no-console)
      OPEN_CONSOLE=0
      shift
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

missing=()
for command_name in docker kind kubectl go node npm make curl openssl; do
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

# Building from the checkout is intentional until versioned images are published.
kubectl kustomize "$ROOT/examples/quickstart" >/dev/null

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
trap restore_context EXIT

printf '\n==> Creating or reusing kind cluster %s\n' "$CLUSTER"
make -C "$ROOT/controlplane" kind-cluster KIND_UP_CLUSTER="$CLUSTER"
restore_context

printf '\n==> Building and installing BELTWISE (the first build can take several minutes)\n'
make -C "$ROOT/controlplane" kind-up KIND_UP_CLUSTER="$CLUSTER"

printf '\n==> Applying the generic quickstart definitions\n'
kubectl --context "kind-$CLUSTER" apply -k "$ROOT/examples/quickstart"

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
Console: http://127.0.0.1:3000
Example item: kubectl --context kind-$CLUSTER apply -f $ROOT/examples/quickstart/workitem.yaml
Remove everything: $ROOT/uninstall.sh --cluster $CLUSTER
EOF

if ((OPEN_CONSOLE)); then
  printf '\n==> Starting the console; leave this terminal open and press Ctrl+C to stop it\n'
  exec make -C "$ROOT/controlplane" kind-console KIND_UP_CLUSTER="$CLUSTER"
fi
