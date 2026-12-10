#!/usr/bin/env bash
# Remove only the kind cluster created for the BELTWISE quickstart.
set -euo pipefail

CLUSTER=${BELTWISE_CLUSTER:-beltwise}
while (($#)); do
  case "$1" in
    --cluster)
      [[ $# -ge 2 ]] || { echo "error: --cluster needs a name" >&2; exit 2; }
      CLUSTER=$2
      shift 2
      ;;
    -h|--help)
      echo "Usage: ./uninstall.sh [--cluster NAME]"
      exit 0
      ;;
    *)
      echo "error: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

[[ $CLUSTER =~ ^[a-z0-9]([-a-z0-9]*[a-z0-9])?$ ]] || {
  echo "error: invalid cluster name" >&2
  exit 2
}
command -v kind >/dev/null 2>&1 || { echo "error: kind is required" >&2; exit 1; }

if kind get clusters | grep -qx "$CLUSTER"; then
  kind delete cluster --name "$CLUSTER"
  echo "Removed BELTWISE kind cluster $CLUSTER."
else
  echo "BELTWISE kind cluster $CLUSTER does not exist; nothing to remove."
fi
