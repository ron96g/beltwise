#!/usr/bin/env bash
# Creates the Kubernetes Secrets the applied definitions reference, from the local .env (ADR-0132).
#
#   make kind-secrets KIND_UP_CLUSTER=factory        # reads controlplane/.env (ENV_FILE overrides)
#
# The factory resolves a secretRef {name, key} from a Secret in the referencing resource's namespace, falling back to
# FACTORY_SECRET_<NAME>_<KEY> in the process environment only when the Secret is absent (ADR-0132). In a cluster the
# Secret is what matters, so this copies the .env's values into the Secrets the Repository/Source/ModelProvider
# definitions point at. Idempotent; it creates or updates, and reports what it skipped.
set -euo pipefail

name=${1:-factory}
ctx="kind-$name"
here=$(cd "$(dirname "$0")" && pwd)
env_file=${ENV_FILE:-"$here/../../.env"}
KUBECTL=${KUBECTL:-kubectl}

if [ ! -f "$env_file" ]; then
  echo "no env file at $env_file — copy controlplane/.env.example to controlplane/.env and fill it in" >&2
  exit 1
fi

"$KUBECTL" --context "$ctx" get repositories,sources,modelproviders -A -o json | python3 "$here/secrets.py" "$env_file" "$ctx" "$KUBECTL"
