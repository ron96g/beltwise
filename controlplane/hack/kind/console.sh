#!/usr/bin/env bash
# Runs the console (ui/) against the factory on a kind cluster: forwards the manager's UI API to the host and starts
# the Next dev server with FACTORY_UI_API pointing at it.
#
#   make kind-console KIND_UP_CLUSTER=factory
set -euo pipefail

name=${1:-factory}
ctx="kind-$name"
ns=controlplane-system
port=${UI_PORT:-8083}
KUBECTL=${KUBECTL:-kubectl}
root=$(cd "$(dirname "$0")/../../.." && pwd)

"$KUBECTL" --context "$ctx" -n "$ns" port-forward deploy/controlplane-controller-manager "$port:$port" >/dev/null 2>&1 &
pf=$!
# A port-forward dies with the pod it picked, and a rollout replaces the manager's pod: reconnect instead of leaving
# every read to fail with a 502 until the console is restarted by hand.
( while :; do
    sleep 2
    kill -0 "$pf" 2>/dev/null || {
      "$KUBECTL" --context "$ctx" -n "$ns" port-forward deploy/controlplane-controller-manager "$port:$port" >/dev/null 2>&1 &
      pf=$!
    }
  done ) &
watcher=$!
trap 'kill $pf $watcher 2>/dev/null || true' EXIT

echo "waiting for the UI API on 127.0.0.1:$port (via $ctx)"
for _ in $(seq 1 30); do
  curl -sf -o /dev/null "http://127.0.0.1:$port/api/v1/status" && break
  sleep 1
done
if ! curl -sf -o /dev/null "http://127.0.0.1:$port/api/v1/status"; then
  echo "the UI API did not answer; is the manager running? (kubectl --context $ctx -n $ns get pods)" >&2
  exit 1
fi

[ -d "$root/ui/node_modules" ] || (cd "$root/ui" && npm install)
echo "UI API is up; starting the console on http://127.0.0.1:3000"
cd "$root/ui"
FACTORY_UI_API="http://127.0.0.1:$port" exec npm run dev
